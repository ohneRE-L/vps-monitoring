package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"server-monitor/backend/auth"
	"server-monitor/backend/db"
	"server-monitor/backend/workers"
	"server-monitor/backend/ws"
	"server-monitor/shared"
)

func TestIncidentAndSession(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	const secret = "local integration test secret"
	if err := db.MigrateAndSeed(ctx, pool, "../../migrations/001_init.sql", db.SeedConfig{AdminPassword: "local-test-only", LocalToken: db.DemoToken}); err != nil {
		t.Fatal(err)
	}
	clients := ws.NewClientHub()
	gateway := &workers.GatewayConfig{}
	worker := workers.NewMonitorWorker(pool, clients, gateway)
	hub := ws.NewAgentHub(pool, clients, worker.TriggerAlert, true)
	worker.SetTelemetrySource(hub.LatestTelemetry)
	s := NewServer(pool, hub, clients, gateway, worker, secret, false)
	token := ""
	call := func(fn http.HandlerFunc, id, body string, code int) []byte {
		t.Helper()
		req := httptest.NewRequest("POST", "/", strings.NewReader(body))
		req.SetPathValue("id", id)
		w := httptest.NewRecorder()
		if token == "" {
			fn(w, req)
		} else {
			req.Header.Set("Authorization", "Bearer "+token)
			auth.Middleware(secret, pool)(fn).ServeHTTP(w, req)
		}
		if w.Code != code {
			t.Fatalf("expected %d, received %d (%s)", code, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	var login struct{ Token string }
	if err := json.Unmarshal(call(s.HandleLogin, "", `{"username":"admin","password":"local-test-only"}`, 200), &login); err != nil {
		t.Fatal(err)
	}
	token = login.Token
	call(s.HandleUpdateGateway, "", `{"telegram_bot_token":"fixture"}`, 200)
	call(s.HandleUpdateGateway, "", `{"smtp_host":"localhost"}`, 200)
	if strings.Contains(string(call(s.HandleGetGateway, "", "", 200)), "fixture") {
		t.Fatal("token exposed")
	}
	loaded := &workers.GatewayConfig{}
	if err := loaded.Load(ctx, pool, secret); err != nil {
		t.Fatal(err)
	}
	if tok, _, host, _ := loaded.Get(); tok != "fixture" || host != "localhost" {
		t.Fatal("settings not restored")
	}
	call(s.HandleRules, "1", `{"metric":"cpu","threshold":80,"delay_sec":0,"recovery":60}`, 200)
	ended := make(chan struct{})
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(ended)
		hub.HandleWS()(w, r)
	}))
	defer agent.Close()
	headers := http.Header{"X-Agent-Uid": {"vps-local-01"}, "X-Agent-Token": {db.DemoToken}}
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(agent.URL, "http"), headers)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { conn.Close(); <-ended }()
	waitConnected(t, hub, true)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	sample := shared.TelemetryPayload{Timestamp: time.Now(), CPUPercent: 94, TopProcesses: []shared.ProcessInfo{{Name: "fixture", PID: 5}}}
	send := func() {
		t.Helper()
		err := conn.WriteJSON(shared.Envelope{Type: shared.MsgTelemetry, RequestID: "sample", Payload: sample})
		if err != nil {
			t.Fatal(err)
		}
		var ack shared.Envelope
		if err = conn.ReadJSON(&ack); err != nil || ack.Type != shared.MsgServerAck {
			t.Fatal("missing ack", err)
		}
	}
	send()
	send()
	var id int
	if err := pool.QueryRow(ctx, `SELECT id FROM alerts WHERE rule_name='high_cpu'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	key := strconv.Itoa(id)
	call(s.HandleAckAlert, key, "", 200)
	sample.Timestamp = sample.Timestamp.Add(time.Second)
	sample.CPUPercent = 75
	sample.TopProcesses = nil
	send()
	var incident struct {
		Status         string
		AcknowledgedBy string     `json:"acknowledged_by"`
		ResolvedAt     *time.Time `json:"resolved_at"`
		History        []shared.TelemetryPayload
		Snapshot       struct{ Telemetry shared.TelemetryPayload }
	}
	read := func() {
		t.Helper()
		if err := json.Unmarshal(call(s.HandleIncident, key, "", 200), &incident); err != nil {
			t.Fatal(err)
		}
	}
	read()
	if incident.Status != "acknowledged" || incident.AcknowledgedBy != "admin" || len(incident.History) != 2 || len(incident.Snapshot.Telemetry.TopProcesses) != 1 {
		t.Fatal("incorrect snapshot or duplicate")
	}
	sample.Timestamp = sample.Timestamp.Add(time.Second)
	sample.CPUPercent = 60
	send()
	read()
	if incident.Status != "resolved" || incident.ResolvedAt == nil {
		t.Fatal("missing recovery")
	}
	// A persisted but unfinished peak can arrive after a newer healthy sample.
	peak := time.Now().UTC().Add(-40 * time.Second)
	if _, err := pool.Exec(ctx, `INSERT INTO metrics(server_id, recorded_at, sample_id, cpu_percent, processed)
		VALUES(1,$1,$2,98,false)`, peak, peak.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	sample.Timestamp, sample.CPUPercent = peak, 98
	send()
	send()
	sample.Timestamp = peak.Add(-time.Second)
	send()
	var events, unfinished int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM alerts WHERE rule_name='high_cpu' AND status='resolved'),
		(SELECT count(*) FROM metrics WHERE NOT processed)`).Scan(&events, &unfinished); err != nil || events != 2 || unfinished != 0 {
		t.Fatalf("historical replay: incidents=%d unfinished=%d (%v)", events, unfinished, err)
	}
	if latest, ok := hub.LatestTelemetry(1); !ok || latest.CPUPercent != 60 {
		t.Fatal("old sample replaced live telemetry")
	}
	// Requests to the same agent must remain correlated even when replies
	// arrive in the opposite order.
	replies := make(chan bool, 3)
	for _, command := range []string{"a", "b", "c"} {
		go func() {
			resp, err := hub.SendRequest(ctx, 1, shared.Envelope{Type: shared.MsgExecCommand, Payload: command}, 3*time.Second)
			replies <- err == nil && resp.Payload == command
		}()
	}
	var requests [3]shared.Envelope
	for i := range requests {
		if err := conn.ReadJSON(&requests[i]); err != nil {
			t.Fatal(err)
		}
	}
	for i := len(requests) - 1; i >= 0; i-- {
		requests[i].Type = shared.MsgCommandResult
		if err := conn.WriteJSON(requests[i]); err != nil {
			t.Fatal(err)
		}
	}
	for range requests {
		if !<-replies {
			t.Fatal("lost or misrouted reply")
		}
	}
	call(s.HandleUpdateUser, "1", `{"is_active":false}`, 409)
	call(s.HandleUpdateUser, "1", `{"role":"Viewer"}`, 409)
	call(s.HandleMe, "", "", 200)
	call(s.HandleCreateUser, "", `{"username":"backup","password":"backup-test-only","role":"Administrator"}`, 201)
	call(s.HandleUpdateUser, "1", `{"is_active":false}`, 200)
	call(s.HandleMe, "", "", 401)
}

func TestConfirmationBinding(t *testing.T) {
	s := &Server{}
	token, err := auth.IssueToken("test", 1, "admin", "Administrator")
	if err != nil {
		t.Fatal(err)
	}
	request := func(id int, code string) (bool, string) {
		r := httptest.NewRequest("POST", "/", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		var accepted bool
		auth.Middleware("test")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			accepted = s.confirmations.check(w, r, id, "operation", code)
		})).ServeHTTP(w, r)
		var data struct{ Confirmation string }
		_ = json.Unmarshal(w.Body.Bytes(), &data)
		return accepted, data.Confirmation
	}
	_, code := request(1, "")
	if ok, _ := request(2, code); ok {
		t.Fatal("accepted another node")
	}
	_, code = request(1, "")
	if ok, _ := request(1, code); !ok {
		t.Fatal("rejected valid confirmation")
	}
	if ok, _ := request(1, code); ok {
		t.Fatal("accepted used confirmation")
	}
}

func TestAuditAvailabilityAndCancel(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	const secret = "local integration test secret"
	if err := db.MigrateAndSeed(ctx, pool, "../../migrations/001_init.sql", db.SeedConfig{AdminPassword: "local-test-only", LocalToken: db.DemoToken}); err != nil {
		t.Fatal(err)
	}
	clients := ws.NewClientHub()
	gateway := &workers.GatewayConfig{}
	worker := workers.NewMonitorWorker(pool, clients, gateway)
	hub := ws.NewAgentHub(pool, clients, worker.TriggerAlert, true)
	s := NewServer(pool, hub, clients, gateway, worker, secret, false)

	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"username":"admin","password":"local-test-only"}`))
	w := httptest.NewRecorder()
	s.HandleLogin(w, req)
	var login struct{ Token string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &login) != nil {
		t.Fatalf("login failed: %d %s", w.Code, w.Body.String())
	}
	call := func(method, url, id, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+login.Token)
		if id != "" {
			r.SetPathValue("id", id)
		}
		rw := httptest.NewRecorder()
		switch {
		case strings.HasPrefix(url, "/api/audit-logs"):
			auth.Middleware(secret, pool)(http.HandlerFunc(s.HandleListAuditLogs)).ServeHTTP(rw, r)
		case strings.HasPrefix(url, "/api/servers/"):
			auth.Middleware(secret, pool)(http.HandlerFunc(s.HandleAvailability)).ServeHTTP(rw, r)
		case url == "/api/transfers":
			auth.Middleware(secret, pool)(http.HandlerFunc(s.HandleStartTransfer)).ServeHTTP(rw, r)
		case strings.HasPrefix(url, "/api/transfers/"):
			auth.Middleware(secret, pool)(http.HandlerFunc(s.HandleCancelTransfer)).ServeHTTP(rw, r)
		}
		return rw
	}

	// Seed an audit entry with a formula prefix and an offline outage.
	if _, err := pool.Exec(ctx, `INSERT INTO audit_logs(username,action,target_name,details,result,ip_address)
		VALUES('admin','cmd_exec','=evil()','diag','error','127.0.0.1')`); err != nil {
		t.Fatal(err)
	}
	// Backdate server creation and seed overlapping offline outages (merged downtime = 30s).
	if _, err := pool.Exec(ctx, `UPDATE servers SET created_at=now()-interval '1 hour' WHERE id=1;
		INSERT INTO metrics(server_id, recorded_at) VALUES (1,now()-interval '1 hour')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO alerts(server_id,severity,rule_name,message,status,created_at,resolved_at) VALUES
		(1,'critical','agent_offline','down 1','resolved',now()-interval '40 seconds',now()-interval '20 seconds'),
		(1,'critical','agent_offline','down 2','resolved',now()-interval '30 seconds',now()-interval '10 seconds')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO servers(name,ip_address) VALUES('node-2','10.0.0.2')`); err != nil {
		t.Fatal(err)
	}
	var trID int64
	if err := pool.QueryRow(ctx, `INSERT INTO file_transfers(source_server_id,target_server_id,source_path,target_path,status,bytes_transferred)
		VALUES(1,2,'a','b','transferring',512) RETURNING id`).Scan(&trID); err != nil {
		t.Fatal(err)
	}

	// Filtered paged audit.
	rw := call("GET", "/api/audit-logs?page=1&q=evil&result=error", "", "")
	if rw.Code != 200 {
		t.Fatalf("audit filter: %d %s", rw.Code, rw.Body.String())
	}
	var auditPage struct {
		Total int64
		Items []struct{ Action string }
	}
	if json.Unmarshal(rw.Body.Bytes(), &auditPage) != nil || auditPage.Total != 1 || auditPage.Items[0].Action != "cmd_exec" {
		t.Fatalf("unexpected audit page: %s", rw.Body.String())
	}

	// CSV formula neutralization.
	csvRW := call("GET", "/api/audit-logs?format=csv&q=evil", "", "")
	if csvRW.Code != 200 || !strings.Contains(csvRW.Body.String(), "'=evil()") {
		t.Fatalf("unexpected csv export: %d %s", csvRW.Code, csvRW.Body.String())
	}

	// A refused transfer and its audit entry must be committed together.
	if r := call("POST", "/api/transfers", "", `{"source_server_id":1,"target_server_id":2,"source_path":"a","target_path":"b"}`); r.Code != 502 {
		t.Fatal(r.Body.String())
	}
	var recorded bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM file_transfers ft JOIN audit_logs a
		ON a.details='№'||ft.id||' · '||ft.error_message
		WHERE ft.status='failed' AND a.action='p2p_transfer' AND a.result='error' AND a.username='admin')`).Scan(&recorded); err != nil || !recorded {
		t.Fatalf("missing audit for rejected dispatch: %v", err)
	}

	// Availability calculation.
	if _, err := pool.Exec(ctx, `UPDATE servers SET created_at=now()-interval '15 days' WHERE id=2;
		INSERT INTO metrics(server_id, recorded_at) VALUES (2,now()-interval '10 days');
		INSERT INTO alerts(server_id,rule_name,message,created_at,resolved_at) VALUES
		(2,'check_99','fixture',now()-interval '1 hour',now()-interval '30 minutes')`); err != nil {
		t.Fatal(err)
	}
	for _, days := range []string{"7", "30"} {
		r := call("GET", "/api/servers/2/availability?days="+days, "2", "")
		var report map[string]any
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &report) != nil {
			t.Fatal(r.Body.String())
		}
		if days == "7" {
			for _, field := range []string{"uptime_percent", "downtime_sec", "longest_outage_sec"} {
				if value, ok := report[field]; !ok || value != nil {
					t.Fatalf("unobserved server: %s=%v", field, value)
				}
			}
			if report["unknown_sec"] != float64(7*86400) {
				t.Fatal(r.Body.String())
			}
		} else {
			unknown, ok := report["unknown_sec"].(float64)
			if report["uptime_percent"] != float64(100) || !ok || unknown < 15*86400-30 {
				t.Fatal(r.Body.String())
			}
		}
		if report["check_outage_count"] != float64(1) {
			t.Fatal("external check failures must remain visible without agent measurements")
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO metrics(server_id, recorded_at) VALUES (2,now())`); err != nil {
		t.Fatal(err)
	}
	if r := call("GET", "/api/servers/2/availability?days=7", "2", ""); !strings.Contains(r.Body.String(), `"check_outage_count":1`) {
		t.Fatal(r.Body.String())
	}
	avRW := call("GET", "/api/servers/1/availability?days=7", "1", "")
	if avRW.Code != 200 {
		t.Fatalf("availability: %d %s", avRW.Code, avRW.Body.String())
	}
	var av struct {
		OutageCount int     `json:"outage_count"`
		DowntimeSec int64   `json:"downtime_sec"`
		LongestSec  int64   `json:"longest_outage_sec"`
		UnknownSec  int64   `json:"unknown_sec"`
		Uptime      float64 `json:"uptime_percent"`
	}
	if json.Unmarshal(avRW.Body.Bytes(), &av) != nil || av.OutageCount != 2 || av.DowntimeSec != 30 || av.LongestSec != 30 || av.UnknownSec < 3540 || av.Uptime != 50 {
		t.Fatalf("unexpected availability: %s", avRW.Body.String())
	}

	// A stale transfer remains cancellable before and after a restart.
	if _, err := pool.Exec(ctx, `UPDATE file_transfers SET last_progress_at=now()-interval '3 minutes' WHERE id=$1`, trID); err != nil {
		t.Fatal(err)
	}
	checkCancel := func(want bool) {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/transfers", nil)
		r.Header.Set("Authorization", "Bearer "+login.Token)
		w := httptest.NewRecorder()
		auth.Middleware(secret, pool)(http.HandlerFunc(s.HandleListTransfers)).ServeHTTP(w, r)
		var transfers []struct {
			ID        int64  `json:"id"`
			Status    string `json:"status"`
			CanCancel bool   `json:"can_cancel"`
		}
		if json.Unmarshal(w.Body.Bytes(), &transfers) != nil {
			t.Fatalf("unexpected cancel permission: %s", w.Body.String())
		}
		for _, tr := range transfers {
			if tr.ID == trID && tr.CanCancel == want && (!want || tr.Status == "result_unknown") {
				return
			}
		}
		t.Fatalf("unexpected cancel permission for transfer %d: %s", trID, w.Body.String())
	}
	checkCancel(true)
	if err := db.MigrateAndSeed(ctx, pool, "../../migrations/001_init.sql", db.SeedConfig{AdminPassword: "local-test-only", LocalToken: db.DemoToken}); err != nil {
		t.Fatal(err)
	}
	checkCancel(true)
	// Cancel transfer and reject second cancel.
	if r := call("POST", "/api/transfers/cancel", strconv.FormatInt(trID, 10), ""); r.Code != 202 || !strings.Contains(r.Body.String(), "cancel_unknown") {
		t.Fatalf("cancel transfer: %d %s", r.Code, r.Body.String())
	}
	if r := call("POST", "/api/transfers/cancel", strconv.FormatInt(trID, 10), ""); r.Code != 409 {
		t.Fatalf("expected 409 on double cancel: %d", r.Code)
	}
	checkCancel(false)
}

func TestTransferApprovalWorkflow(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	const secret = "local integration test secret"
	if err := db.MigrateAndSeed(ctx, pool, "../../migrations/001_init.sql", db.SeedConfig{AdminPassword: "local-test-only", LocalToken: db.DemoToken}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO servers(name,ip_address) VALUES('node-2','10.0.0.2')`); err != nil {
		t.Fatal(err)
	}
	opHash, _ := auth.HashPassword("op-test-only")
	var opID int
	if err := pool.QueryRow(ctx, `INSERT INTO users(username,password_hash,role_id) SELECT 'op',$1,id FROM roles WHERE name='Operator' RETURNING id`, opHash).Scan(&opID); err != nil {
		t.Fatal(err)
	}
	clients := ws.NewClientHub()
	gateway := &workers.GatewayConfig{}
	worker := workers.NewMonitorWorker(pool, clients, gateway)
	hub := ws.NewAgentHub(pool, clients, worker.TriggerAlert, true)
	s := NewServer(pool, hub, clients, gateway, worker, secret, true)

	login := func(u, p string) string {
		r := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"username":"`+u+`","password":"`+p+`"}`))
		rw := httptest.NewRecorder()
		s.HandleLogin(rw, r)
		var resp struct{ Token string }
		if rw.Code != 200 || json.Unmarshal(rw.Body.Bytes(), &resp) != nil {
			t.Fatalf("login %s failed: %d %s", u, rw.Code, rw.Body.String())
		}
		return resp.Token
	}
	adminTok := login("admin", "local-test-only")
	opTok := login("op", "op-test-only")

	do := func(tok string, fn http.HandlerFunc, method, id, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tok)
		if id != "" {
			r.SetPathValue("id", id)
		}
		rw := httptest.NewRecorder()
		auth.Middleware(secret, pool)(fn).ServeHTTP(rw, r)
		return rw
	}

	// Operator requests an arbitrary directory transfer -> awaiting_approval, never dispatched.
	rw := do(opTok, s.HandleStartTransfer, "POST", "", `{"source_server_id":1,"target_server_id":2,"source_path":"/var/www/site","target_path":"/opt/backups/site"}`)
	if rw.Code != 202 {
		t.Fatalf("operator request: %d %s", rw.Code, rw.Body.String())
	}
	var created struct {
		TransferID int64  `json:"transfer_id"`
		Status     string `json:"status"`
	}
	if json.Unmarshal(rw.Body.Bytes(), &created) != nil || created.Status != "awaiting_approval" {
		t.Fatalf("expected awaiting_approval, got %s", rw.Body.String())
	}
	// Operator cannot approve their own request.
	if r := do(opTok, auth.RequireRoles("Administrator")(http.HandlerFunc(s.HandleApproveTransfer)).ServeHTTP, "POST", strconv.FormatInt(created.TransferID, 10), `{}`); r.Code != 403 {
		t.Fatalf("expected 403 for operator approve, got %d", r.Code)
	}
	// Admin rejects the request cleanly.
	if r := do(adminTok, s.HandleRejectTransfer, "POST", strconv.FormatInt(created.TransferID, 10), `{"reason":"not now"}`); r.Code != 200 {
		t.Fatalf("admin reject: %d %s", r.Code, r.Body.String())
	}
	var st, reason string
	if err := pool.QueryRow(ctx, `SELECT status, rejection_reason FROM file_transfers WHERE id=$1`, created.TransferID).Scan(&st, &reason); err != nil {
		t.Fatal(err)
	}
	if st != "rejected" || reason != "not now" {
		t.Fatalf("unexpected status=%q reason=%q", st, reason)
	}
	// Blocked root path rejected immediately even for admin.
	if r := do(adminTok, s.HandleStartTransfer, "POST", "", `{"source_server_id":1,"target_server_id":2,"source_path":"/","target_path":"/tmp/x"}`); r.Code != 400 {
		t.Fatalf("expected 400 for root path, got %d", r.Code)
	}

	// Drive the real request/response path with two local WebSocket peers.
	if _, err := pool.Exec(ctx, `INSERT INTO agents(server_id,agent_uid,token_hash) VALUES (2,'test-destination',$1)`, db.HashToken(db.DemoToken)); err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{}, 2)
	agentServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { closed <- struct{}{} }()
		hub.HandleWS()(w, r)
	}))
	defer agentServer.Close()
	connect := func(uid string, acknowledge bool) *websocket.Conn {
		t.Helper()
		headers := http.Header{}
		headers.Set("X-Agent-UID", uid)
		headers.Set("X-Agent-Token", db.DemoToken)
		headers.Set("X-Agent-Protocol", "2")
		headers.Set("X-Agent-P2P-Dir", "1")
		if acknowledge {
			headers.Set("X-Agent-P2P-Ack", "1")
		}
		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(agentServer.URL, "http"), headers)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		return conn
	}
	src, dst := connect("vps-local-01", false), connect("test-destination", false)
	defer func() {
		if src != nil {
			src.Close()
			<-closed
		}
		dst.Close()
		<-closed
	}()
	for i := 0; i < 100 && (!hub.IsConnected(1) || !hub.IsConnected(2)); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !hub.IsConnected(1) || !hub.IsConnected(2) {
		t.Fatal("test agents not connected")
	}
	read := func(c *websocket.Conn, kind shared.MessageType) shared.Envelope {
		t.Helper()
		var msg shared.Envelope
		if err := c.ReadJSON(&msg); err != nil || msg.Type != kind {
			t.Fatalf("expected %s, got %s (%v)", kind, msg.Type, err)
		}
		return msg
	}
	request := `{"source_server_id":1,"target_server_id":2,"source_path":"source","target_path":"copy","replace":true}`
	challenge := func(w *httptest.ResponseRecorder) string {
		t.Helper()
		var response struct{ Confirmation string }
		if w.Code != 409 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Confirmation == "" {
			t.Fatalf("expected replacement challenge, got %d", w.Code)
		}
		return response.Confirmation
	}
	verifyCount := func(want int) {
		t.Helper()
		var count int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM file_transfers`).Scan(&count); err != nil || count != want {
			t.Fatalf("expected %d transfers, got %d (%v)", want, count, err)
		}
	}
	start := func(fn http.HandlerFunc, id, body string) <-chan *httptest.ResponseRecorder {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- do(adminTok, fn, "POST", id, body) }()
		return done
	}
	listen := func(replace bool) (int64, string) {
		t.Helper()
		msg := read(dst, shared.MsgP2PListen)
		var req shared.P2PListenRequest
		data, _ := json.Marshal(msg.Payload)
		if json.Unmarshal(data, &req) != nil || req.Replace != replace || req.TransferID <= 0 {
			t.Fatal("wrong listener request")
		}
		return req.TransferID, msg.RequestID
	}
	ready := func(id int64, requestID string, exists bool) {
		t.Helper()
		result := shared.P2PListenReady{TransferID: id, ListenAddr: "127.0.0.1:12345", CertSHA256: "fixture", Exists: exists}
		if exists {
			result.Error = "already exists"
		}
		if err := dst.WriteJSON(shared.Envelope{Type: shared.MsgP2PListenReady, RequestID: requestID, Payload: result}); err != nil {
			t.Fatal(err)
		}
	}
	directToken := challenge(do(adminTok, s.HandleStartTransfer, "POST", "", request))
	verifyCount(1)
	directBody := strings.TrimSuffix(request, "}") + `,"confirmation":"` + directToken + `"}`
	done := start(s.HandleStartTransfer, "", directBody)
	id, reqID := listen(true)
	ready(id, reqID, false)
	if response := <-done; response.Code != 202 {
		t.Fatal(response.Body.String())
	}
	read(src, shared.MsgP2PSend)
	verifyCount(2)
	if r := do(adminTok, s.HandleStartTransfer, "POST", "", directBody); r.Code != 409 {
		t.Fatal("confirmation replay accepted")
	}
	verifyCount(2)

	for _, explicit := range []bool{true, false} {
		body := strings.Replace(request, "true", strconv.FormatBool(explicit), 1)
		r := do(opTok, s.HandleStartTransfer, "POST", "", body)
		if r.Code != 202 || json.Unmarshal(r.Body.Bytes(), &created) != nil {
			t.Fatal("operator request failed")
		}
		key := strconv.FormatInt(created.TransferID, 10)
		var token string
		if explicit {
			token = challenge(do(adminTok, s.HandleApproveTransfer, "POST", key, `{"replace":true}`))
		} else {
			done = start(s.HandleApproveTransfer, key, `{"replace":false}`)
			id, reqID = listen(false)
			ready(id, reqID, true)
			token = challenge(<-done)
		}
		done = start(s.HandleApproveTransfer, key, `{"replace":true,"confirmation":"`+token+`"}`)
		id, reqID = listen(true)
		if id != created.TransferID {
			t.Fatal("approval changed transfer ID")
		}
		ready(id, reqID, false)
		if response := <-done; response.Code != 202 {
			t.Fatalf("approval failed: %d", response.Code)
		}
		read(src, shared.MsgP2PSend)
	}
	verifyCount(4)

	// The cancellation must win even if the listener sends a late success.
	done = start(s.HandleStartTransfer, "", strings.Replace(request, "true", "false", 1))
	id, reqID = listen(false)
	key := strconv.FormatInt(id, 10)
	if r := do(adminTok, s.HandleCancelTransfer, "POST", key, ""); r.Code != 200 {
		t.Fatal(r.Code)
	}
	read(src, shared.MsgP2PCancel)
	read(dst, shared.MsgP2PCancel)
	ready(id, reqID, false)
	if response := <-done; response.Code != 409 {
		t.Fatalf("late listener response: %d", response.Code)
	}
	if err := pool.QueryRow(ctx, `SELECT status,error_message FROM file_transfers WHERE id=$1`, id).Scan(&st, &reason); err != nil || st != "cancelled" || reason != "" {
		t.Fatalf("cancellation overwritten: %s %s", st, reason)
	}
	// A new command is a deterministic barrier for the source connection.
	if err := hub.SendOneWay(1, shared.Envelope{Type: shared.MsgGetTraffic}); err != nil {
		t.Fatal(err)
	}
	read(src, shared.MsgGetTraffic)

	// The sender cannot decide whether the receiver published the file.
	for _, outcome := range []string{"completed", "cancelled"} {
		var active int64
		if err := pool.QueryRow(ctx, `INSERT INTO file_transfers(source_server_id,target_server_id,source_path,target_path,status)
			VALUES (1,2,'a','b','transferring') RETURNING id`).Scan(&active); err != nil {
			t.Fatal(err)
		}
		r := do(adminTok, s.HandleCancelTransfer, "POST", strconv.FormatInt(active, 10), "")
		if r.Code != 202 || !strings.Contains(r.Body.String(), "cancel_requested") {
			t.Fatal(r.Body.String())
		}
		read(src, shared.MsgP2PCancel)
		read(dst, shared.MsgP2PCancel)
		if outcome == "completed" {
			// A lost receiver connection leaves the outcome open until it reconnects.
			dst.Close()
			<-closed
			if err := pool.QueryRow(ctx, `SELECT status FROM file_transfers WHERE id=$1`, active).Scan(&st); err != nil || st != "cancel_unknown" {
				t.Fatalf("receiver disconnected: %s (%v)", st, err)
			}
			dst = connect("test-destination", false)
			retry := read(dst, shared.MsgP2PCancel)
			var req shared.P2PCancelRequest
			data, _ := json.Marshal(retry.Payload)
			if json.Unmarshal(data, &req) != nil || req.TransferID != active {
				t.Fatalf("unexpected retry: %s", data)
			}
		}
		for _, update := range []struct {
			conn   *websocket.Conn
			status string
		}{{src, "failed"}, {dst, outcome}} {
			if err := update.conn.WriteJSON(shared.Envelope{Type: shared.MsgP2PStatus, Payload: shared.P2PStatusUpdate{
				TransferID: active, Status: update.status, FileSize: 8, BytesTransferred: 8,
			}}); err != nil {
				t.Fatal(err)
			}
		}
		for i := 0; i < 100; i++ {
			if err := pool.QueryRow(ctx, `SELECT status FROM file_transfers WHERE id=$1`, active).Scan(&st); err != nil {
				t.Fatal(err)
			}
			if st == outcome {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if st != outcome {
			t.Fatalf("expected %s, got %s", outcome, st)
		}
		list := do(adminTok, s.HandleListTransfers, "GET", "", "")
		var transfers []struct {
			ID              int64  `json:"id"`
			Status          string `json:"status"`
			CancelRequested bool   `json:"cancel_requested"`
		}
		if list.Code != 200 || json.Unmarshal(list.Body.Bytes(), &transfers) != nil || len(transfers) == 0 ||
			transfers[0].ID != active || transfers[0].Status != outcome || !transfers[0].CancelRequested {
			t.Fatalf("unexpected transfer history: %s", list.Body.String())
		}
		var successes int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='p2p_cancel' AND result='success' AND details='№'||$1::bigint`, active).Scan(&successes); err != nil || (successes == 1) != (outcome == "cancelled") {
			t.Fatalf("incorrect cancellation audit for %s: %d (%v)", outcome, successes, err)
		}
	}

	// Reconnect after a restart. The receiver can replay a completed transfer
	// without starting another copy or generating duplicate audit entries.
	dst.Close()
	<-closed
	if err := db.MigrateAndSeed(ctx, pool, "../../migrations/001_init.sql", db.SeedConfig{AdminPassword: "local-test-only", LocalToken: db.DemoToken}); err != nil {
		t.Fatal(err)
	}
	dst = connect("test-destination", true)
	var queries [3]shared.P2PTransferRef
	for i := range queries {
		query := read(dst, shared.MsgP2PStatusQuery)
		data, _ := json.Marshal(query.Payload)
		if json.Unmarshal(data, &queries[i]) != nil || queries[i].TransferID == 0 {
			t.Fatalf("unexpected status query: %s", data)
		}
	}
	for _, ref := range queries {
		result := shared.P2PStatusUpdate{TransferID: ref.TransferID, Status: "completed", FileSize: 8, BytesTransferred: 8}
		for retry := 0; retry < 2; retry++ {
			if err := dst.WriteJSON(shared.Envelope{Type: shared.MsgP2PStatus, Payload: result}); err != nil {
				t.Fatal(err)
			}
			ack := read(dst, shared.MsgP2PStatusAck)
			var confirmed shared.P2PStatusAck
			data, _ := json.Marshal(ack.Payload)
			if json.Unmarshal(data, &confirmed) != nil || confirmed.TransferID != ref.TransferID || confirmed.Status != "completed" {
				t.Fatalf("unexpected acknowledgement: %s", data)
			}
		}
		var count int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='p2p_transfer' AND result='success' AND details='№'||$1::bigint`, ref.TransferID).Scan(&count); err != nil || count != 1 {
			t.Fatalf("duplicate or missing terminal audit: %d (%v)", count, err)
		}
	}

	src.Close()
	<-closed
	src = connect("vps-local-01", true)
	report := func(conn *websocket.Conn, update shared.P2PStatusUpdate, status, outcome string) {
		t.Helper()
		if err := conn.WriteJSON(shared.Envelope{Type: shared.MsgP2PStatus, Payload: update}); err != nil {
			t.Fatal(err)
		}
		if update.Status == "transferring" {
			return
		}
		var ack shared.P2PStatusAck
		data, _ := json.Marshal(read(conn, shared.MsgP2PStatusAck).Payload)
		if json.Unmarshal(data, &ack) != nil || ack.TransferID != update.TransferID ||
			ack.Status != status || ack.Outcome != outcome || ack.Reported != update.Status {
			t.Fatalf("unexpected status acknowledgement: %s", data)
		}
	}
	for _, senderFirst := range []bool{true, false} {
		var transfer int64
		if err := pool.QueryRow(ctx, `INSERT INTO file_transfers(source_server_id,target_server_id,source_path,target_path,status,
			file_size,bytes_transferred,last_progress_at) VALUES (1,2,'a','b','result_unknown',1000,600,now()-interval '3 minutes')
			RETURNING id`).Scan(&transfer); err != nil {
			t.Fatal(err)
		}
		failed := shared.P2PStatusUpdate{TransferID: transfer, Status: "failed", Error: "connection lost"}
		completed := shared.P2PStatusUpdate{TransferID: transfer, Status: "completed", FileSize: 1000, BytesTransferred: 1000}
		if senderFirst {
			report(src, failed, "failed", "saved")
			report(dst, completed, "completed", "conflict")
		} else {
			report(dst, completed, "completed", "saved")
			report(src, failed, "completed", "conflict")
			report(src, failed, "completed", "conflict")
		}
		read(dst, shared.MsgP2PStatusQuery)
		report(dst, completed, "completed", "duplicate")
		var conflicts, successes int
		var received int64
		if err := pool.QueryRow(ctx, `SELECT status, error_message, bytes_transferred,
			(SELECT count(*) FROM audit_logs WHERE action='p2p_conflict' AND details LIKE '№'||ft.id||' · %'),
			(SELECT count(*) FROM audit_logs WHERE action='p2p_transfer' AND result='success' AND details='№'||ft.id)
			FROM file_transfers ft WHERE id=$1`, transfer).Scan(&st, &reason, &received, &conflicts, &successes); err != nil ||
			st != "completed" || reason != "" || received != 1000 || conflicts != 1 || successes != 1 {
			t.Fatalf("incorrect conflict resolution: %s %s %d %d %d (%v)", st, reason, received, conflicts, successes, err)
		}
	}

	var stalled int64
	if err := pool.QueryRow(ctx, `INSERT INTO file_transfers(source_server_id,target_server_id,source_path,target_path,status,
		file_size,bytes_transferred,last_progress_at) VALUES (1,2,'a','b','result_unknown',1000,600,now()-interval '3 minutes')
		RETURNING id`).Scan(&stalled); err != nil {
		t.Fatal(err)
	}
	for _, bytes := range []int64{400, 600, 700} {
		report(src, shared.P2PStatusUpdate{TransferID: stalled, Status: "transferring", FileSize: 1000, BytesTransferred: bytes}, "", "")
		// A terminal message on the same connection provides an ordering barrier.
		report(src, shared.P2PStatusUpdate{TransferID: queries[0].TransferID, Status: "failed"}, "completed", "conflict")
		var stored int64
		var fresh bool
		if err := pool.QueryRow(ctx, `SELECT status, bytes_transferred, last_progress_at>now()-interval '10 seconds'
			FROM file_transfers WHERE id=$1`, stalled).Scan(&st, &stored, &fresh); err != nil {
			t.Fatal(err)
		}
		if bytes <= 600 && (st != "result_unknown" || fresh || stored != 600) ||
			bytes > 600 && (st != "transferring" || !fresh || stored != bytes) {
			t.Fatalf("progress %d: status=%s bytes=%d fresh=%t", bytes, st, stored, fresh)
		}
	}

	// Cascading deletion of a peer removes the transfer. Replays must be
	// retired without inventing a saved status or a successful audit entry.
	// Only the first of the three conflicting reports above triggers a query.
	// A late sender abort for a cancelled transfer is ignored without a conflict.
	report(src, shared.P2PStatusUpdate{TransferID: id, Status: "failed"}, "cancelled", "ignored")
	read(dst, shared.MsgP2PStatusQuery)
	src.Close()
	<-closed
	src = nil
	if _, err := pool.Exec(ctx, `DELETE FROM servers WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	report(dst, shared.P2PStatusUpdate{TransferID: stalled, Status: "completed", FileSize: 1000, BytesTransferred: 1000}, "", "missing")
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='p2p_transfer' AND details='№'||$1::bigint`, stalled).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unexpected audit for deleted transfer: %d (%v)", count, err)
	}
}
