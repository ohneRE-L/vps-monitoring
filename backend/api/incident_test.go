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
	agent := httptest.NewServer(hub.HandleWS())
	defer agent.Close()
	headers := http.Header{"X-Agent-Uid": {"vps-local-01"}, "X-Agent-Token": {db.DemoToken}}
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(agent.URL, "http"), headers)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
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
	if _, err := pool.Exec(ctx, `UPDATE servers SET created_at=now()-interval '1 hour' WHERE id=1`); err != nil {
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

	// Availability calculation.
	avRW := call("GET", "/api/servers/1/availability?days=7", "1", "")
	if avRW.Code != 200 {
		t.Fatalf("availability: %d %s", avRW.Code, avRW.Body.String())
	}
	var av struct {
		OutageCount int     `json:"outage_count"`
		DowntimeSec int64   `json:"downtime_sec"`
		Uptime      float64 `json:"uptime_percent"`
	}
	if json.Unmarshal(avRW.Body.Bytes(), &av) != nil || av.OutageCount != 2 || av.DowntimeSec < 29 || av.DowntimeSec > 31 || av.Uptime >= 100 {
		t.Fatalf("unexpected availability: %s", avRW.Body.String())
	}

	// Cancel transfer and reject second cancel.
	if r := call("POST", "/api/transfers/cancel", strconv.FormatInt(trID, 10), ""); r.Code != 200 {
		t.Fatalf("cancel transfer: %d %s", r.Code, r.Body.String())
	}
	if r := call("POST", "/api/transfers/cancel", strconv.FormatInt(trID, 10), ""); r.Code != 409 {
		t.Fatalf("expected 409 on double cancel: %d", r.Code)
	}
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
}
