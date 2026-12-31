package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"server-monitor/shared"
)

type AgentClient struct {
	serverURL  string
	agentUID   string
	agentToken string
	listenIP   string
	interval   time.Duration
	collector  *Collector
	traffic    *trafficMeter
	ring       *RingBuffer
	sendCh     chan shared.Envelope
	wakeup     chan struct{}
	retry      *shared.TelemetryPayload
	dropped    uint64
	// Progress can be coalesced. Terminal outcomes survive queue pressure
	// and reconnects until the server confirms the database write.
	p2pMu           sync.Mutex
	reservedReplies int
	fileInFlight    bool
	progress        map[int64]shared.P2PStatusUpdate
	pending         map[int64]shared.P2PStatusUpdate
	unsaved         map[int64]struct{}
	writeRetry      *time.Timer
	retryP2P        chan struct{}
	resultDir       string
	// Keep recent receiver outcomes for explicit status queries.
	received   [64]shared.P2PStatusUpdate
	nextResult int
}

func NewAgentClient(serverURL, agentUID, agentToken, listenIP string, interval time.Duration) *AgentClient {
	return &AgentClient{
		serverURL:  serverURL,
		agentUID:   agentUID,
		agentToken: agentToken,
		listenIP:   listenIP,
		interval:   interval,
		collector:  NewCollector(),
		traffic:    newTrafficMeter(),
		ring:       NewRingBuffer(512),
		sendCh:     make(chan shared.Envelope, 64),
		wakeup:     make(chan struct{}, 1),
		progress:   make(map[int64]shared.P2PStatusUpdate),
		pending:    make(map[int64]shared.P2PStatusUpdate),
		unsaved:    make(map[int64]struct{}),
		retryP2P:   make(chan struct{}, 1),
	}
}

func (a *AgentClient) Run(ctx context.Context) error {
	if a.interval <= 0 || a.interval > 20*time.Second {
		return fmt.Errorf("интервал сбора должен быть больше нуля и не превышать 20 секунд")
	}
	if err := a.restoreResults(); err != nil {
		return err
	}
	if err := recoverDirSwaps(a.resultDir); err != nil {
		return fmt.Errorf("recover P2P directories: %w", err)
	}
	stopTraffic := a.traffic.start(ctx)
	defer stopTraffic()

	// Goroutine 1: Metrics collection on drift-free time.Ticker
	go a.collectLoop(ctx)

	// Goroutine 2: WebSocket connection & reconnect loop
	backoff := time.Second
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		err := a.connectAndServe(ctx)
		if err != nil {
			log.Printf("[agent] connection closed: %v (reconnecting in %s)", err, backoff)
		}

		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
			if backoff < 30*time.Second {
				backoff *= 2
			}
		}
	}
}

func (a *AgentClient) collectLoop(ctx context.Context) {
	ticker := time.NewTicker(a.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			payload := a.collector.Collect()
			payload.BufferedSamples = a.ring.Len()
			payload.DroppedSamples = a.dropped
			if evicted := a.ring.Push(payload); evicted != nil {
				a.dropped++
				a.collector.Release(evicted)
			}
			select {
			case a.wakeup <- struct{}{}:
			default:
			}
		}
	}
}

func (a *AgentClient) connectAndServe(ctx context.Context) error {
	header := http.Header{}
	header.Set("X-Agent-UID", a.agentUID)
	header.Set("X-Agent-Token", a.agentToken)
	header.Set("X-Agent-Traffic", "1")
	header.Set("X-Agent-Protocol", "2")
	header.Set("X-Agent-P2P-Dir", "1")
	header.Set("X-Agent-P2P-Ack", "1")

	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}
	conn, response, err := dialer.DialContext(ctx, a.serverURL, header)
	if err != nil {
		return err
	}
	defer conn.Close()

	acknowledge := response.Header.Get("X-Telemetry-Ack") == "1"
	p2pAck := response.Header.Get("X-P2P-Status-Ack") == "1"

	// Send AgentHello
	hello := a.collector.HostInfo()
	hello.AgentUID = a.agentUID
	hello.ListenIP = a.listenIP
	if err := conn.WriteJSON(shared.Envelope{
		Type:    shared.MsgAgentHello,
		Payload: hello,
	}); err != nil {
		return err
	}

	log.Printf("[agent] connected to %s as %s", a.serverURL, a.agentUID)

	errCh := make(chan error, 1)
	acks := make(chan string, 1)
	busy := make(chan shared.Envelope)
	session, cancel := context.WithCancel(ctx)
	defer cancel()
	// Reader loop (commands, file manager ops, P2P directives)
	go func() {
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				errCh <- err
				return
			}
			var env shared.Envelope
			if err := json.Unmarshal(raw, &env); err != nil {
				continue
			}
			if env.Type == shared.MsgServerAck {
				select {
				case acks <- env.RequestID:
				default:
				}
				continue
			}
			if !a.handleServerMessage(env) {
				// Backpressure the reader without starting another worker.
				select {
				case busy <- shared.Envelope{Type: shared.MsgRequestBusy, RequestID: env.RequestID}:
				case <-session.Done():
					return
				}
			}
		}
	}()

	// One writer and one FIFO for all samples. Retain the in-flight
	// sample across reconnects until the server confirms the insert.
	var awaiting string
	var deadline <-chan time.Time
	retry := time.NewTicker(10 * time.Second)
	defer retry.Stop()
	if err := a.resendResults(conn, p2pAck); err != nil {
		return err
	}
	for {
		if a.retry == nil && a.ring.Len() > 0 && len(a.sendCh) == 0 {
			a.retry, _ = a.ring.Pop()
		}
		if a.retry != nil && awaiting == "" {
			id := a.retry.Timestamp.UTC().Format(time.RFC3339Nano)
			env := shared.Envelope{Type: shared.MsgTelemetry, Payload: a.retry}
			if acknowledge {
				env.RequestID = id
			}
			if err := writeAgentFrame(conn, env); err != nil {
				return err
			}
			if acknowledge {
				awaiting = id
				deadline = time.After(20 * time.Second)
			} else {
				a.collector.Release(a.retry)
				a.retry = nil
			}
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case err := <-errCh:
			return err
		case <-deadline:
			return context.DeadlineExceeded
		case id := <-acks:
			if id == awaiting && a.retry != nil {
				a.collector.Release(a.retry)
				a.retry = nil
				awaiting = ""
				deadline = nil
			}
		case <-retry.C:
			if p2pAck {
				if err := a.resendResults(conn, true); err != nil {
					return err
				}
			}
		case <-a.retryP2P:
			if err := a.resendResults(conn, p2pAck); err != nil {
				return err
			}
		case <-a.wakeup:
			a.p2pMu.Lock()
			progress := a.progress
			a.progress = make(map[int64]shared.P2PStatusUpdate)
			a.p2pMu.Unlock()
			for _, st := range progress {
				if err := writeAgentFrame(conn, shared.Envelope{Type: shared.MsgP2PStatus, Payload: st}); err != nil {
					return err
				}
			}
		case env := <-busy:
			if err := writeAgentFrame(conn, env); err != nil {
				return err
			}
		case env := <-a.sendCh:
			if env.Type == shared.MsgFileResult {
				a.p2pMu.Lock()
				a.fileInFlight = false
				a.p2pMu.Unlock()
			}
			if st, ok := env.Payload.(shared.P2PStatusUpdate); ok && st.Status != "transferring" {
				if err := a.writeResult(conn, st, p2pAck); err != nil {
					return err
				}
			} else if p, ok := env.Payload.(*shared.TelemetryPayload); ok {
				if err := writeAgentFrame(conn, env); err != nil {
					a.retry = p
					return err
				}
				a.collector.Release(p)
			} else if err := writeAgentFrame(conn, env); err != nil {
				return err
			}
		}
	}
}

func writeAgentFrame(conn *websocket.Conn, env shared.Envelope) error {
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return conn.WriteJSON(env)
}

func (a *AgentClient) reportP2P(st shared.P2PStatusUpdate) {
	a.p2pMu.Lock()
	defer a.p2pMu.Unlock()
	if st.Status == "transferring" {
		a.progress[st.TransferID] = st
		select {
		case a.wakeup <- struct{}{}:
		default:
		}
		return
	}
	delete(a.progress, st.TransferID)
	a.rememberResult(st)
	a.queueResult(st)
}

func (a *AgentClient) rememberResult(st shared.P2PStatusUpdate) {
	a.received[a.nextResult] = st
	a.nextResult = (a.nextResult + 1) % len(a.received)
}

// Called with p2pMu held. The channel is a fast path, never the sole copy.
func (a *AgentClient) queueResult(st shared.P2PStatusUpdate) {
	_, unsaved := a.unsaved[st.TransferID]
	if a.resultDir != "" && (unsaved || a.pending[st.TransferID] != st) {
		a.savePending(st)
	}
	a.pending[st.TransferID] = st
	env := shared.Envelope{Type: shared.MsgP2PStatus, Payload: st}
	if a.reservedReplies > 0 && len(a.sendCh)+a.reservedReplies >= cap(a.sendCh) {
		a.wakeResultRetry()
		return
	}
	select {
	case a.sendCh <- env:
		return
	default:
	}
	// Only replace obsolete progress. Preserve unrelated command replies.
	select {
	case old := <-a.sendCh:
		if progress, ok := old.Payload.(shared.P2PStatusUpdate); !ok || progress.Status != "transferring" {
			a.sendCh <- old
		}
	default:
	}
	select {
	case a.sendCh <- env:
	default:
		a.wakeResultRetry()
	}
}

func (a *AgentClient) wakeResultRetry() {
	select {
	case a.retryP2P <- struct{}{}:
	default:
	}
}

func (a *AgentClient) resendResults(conn *websocket.Conn, acknowledge bool) error {
	a.p2pMu.Lock()
	results := make([]shared.P2PStatusUpdate, 0, len(a.pending))
	for _, st := range a.pending {
		if _, unsaved := a.unsaved[st.TransferID]; unsaved {
			a.savePending(st)
		}
		results = append(results, st)
	}
	a.p2pMu.Unlock()
	for _, st := range results {
		if err := a.writeResult(conn, st, acknowledge); err != nil {
			return err
		}
	}
	return nil
}

func (a *AgentClient) writeResult(conn *websocket.Conn, st shared.P2PStatusUpdate, acknowledge bool) error {
	if err := writeAgentFrame(conn, shared.Envelope{Type: shared.MsgP2PStatus, Payload: st}); err != nil {
		return err
	}
	// A successful socket write is never sufficient to delete a disk record.
	if !acknowledge && a.resultDir == "" {
		a.ackResult(st.TransferID, st.Status, false)
	}
	return nil
}

func (a *AgentClient) ackResult(id int64, status string, missing bool) {
	a.p2pMu.Lock()
	defer a.p2pMu.Unlock()
	if st, ok := a.pending[id]; ok && st.Status == status {
		delete(a.unsaved, id)
		if a.resultDir != "" {
			err := os.Remove(filepath.Join(a.resultDir, resultName(id)))
			if err != nil && !os.IsNotExist(err) {
				log.Printf("[p2p] remove confirmed result %d: %v", id, err)
				return
			}
		}
		delete(a.pending, id)
		if missing {
			for i, cached := range a.received {
				if cached.TransferID == id {
					a.received[i] = shared.P2PStatusUpdate{}
				}
			}
		}
	}
}

// Reserve a reply before starting any work. All producers use p2pMu, so
// terminal transfer reports cannot consume a reserved slot.
func (a *AgentClient) reserveReply(file bool) bool {
	a.p2pMu.Lock()
	defer a.p2pMu.Unlock()
	if a.reservedReplies >= 4 || len(a.sendCh)+a.reservedReplies >= cap(a.sendCh) || (file && a.fileInFlight) {
		return false
	}
	// A single result can hold a full Base64-encoded download. Do not
	// queue multiple downloads while a slow connection drains the first.
	if file {
		a.fileInFlight = true
	}
	a.reservedReplies++
	return true
}

func (a *AgentClient) reply(env shared.Envelope) {
	a.p2pMu.Lock()
	defer a.p2pMu.Unlock()
	a.reservedReplies--
	a.sendCh <- env
}

func (a *AgentClient) sendNonBlocking(env shared.Envelope) bool {
	if !a.reserveReply(false) {
		return false
	}
	a.reply(env)
	return true
}

func (a *AgentClient) handleServerMessage(env shared.Envelope) bool {
	b, _ := json.Marshal(env.Payload)
	switch env.Type {
	case shared.MsgGetTraffic:
		period, _ := env.Payload.(string)
		return a.sendNonBlocking(shared.Envelope{
			Type: shared.MsgTrafficResult, RequestID: env.RequestID,
			Payload: a.traffic.snapshot(time.Now(), shared.TrafficWindow(period)),
		})

	case shared.MsgExecCommand:
		var req shared.ExecCommandRequest
		if json.Unmarshal(b, &req) != nil || !a.reserveReply(false) {
			return false
		}
		go func() {
			a.reply(shared.Envelope{Type: shared.MsgCommandResult, RequestID: env.RequestID, Payload: ExecCommand(req)})
		}()

	case shared.MsgFileOp:
		var req shared.FileOpRequest
		if json.Unmarshal(b, &req) != nil || !a.reserveReply(true) {
			return false
		}
		go func() {
			a.reply(shared.Envelope{Type: shared.MsgFileResult, RequestID: env.RequestID, Payload: HandleFileOp(req)})
		}()

	case shared.MsgP2PListen:
		var req shared.P2PListenRequest
		if json.Unmarshal(b, &req) != nil || !a.reserveReply(false) {
			return false
		}
		// Register the receiver before processing a following cancellation.
		ready := startP2PReceiver(req, a.listenIP, a.reportP2P, a.resultDir)
		a.reply(shared.Envelope{
			Type:      shared.MsgP2PListenReady,
			RequestID: env.RequestID,
			Payload:   ready,
		})

	case shared.MsgP2PSend:
		var req shared.P2PSendRequest
		if err := json.Unmarshal(b, &req); err != nil {
			return true
		}
		ctx, done := registerP2P("send", req.TransferID)
		go func() {
			defer done()
			executeP2PSend(ctx, req, a.reportP2P)
		}()

	case shared.MsgP2PStatusAck:
		var ack shared.P2PStatusAck
		if json.Unmarshal(b, &ack) != nil {
			return true
		}
		switch ack.Outcome {
		case "conflict", "ignored", "missing":
			// The server recorded a different outcome. Retire only the
			// report it explicitly processed, never another queued result.
			a.ackResult(ack.TransferID, ack.Reported, ack.Outcome == "missing")
		case "", "saved", "duplicate":
			a.ackResult(ack.TransferID, ack.Status, false)
		}
	case shared.MsgP2PCancel, shared.MsgP2PStatusQuery:
		var req shared.P2PTransferRef
		if err := json.Unmarshal(b, &req); err != nil {
			return true
		}
		if env.Type == shared.MsgP2PCancel {
			CancelP2P(req.TransferID)
		}
		a.p2pMu.Lock()
		defer a.p2pMu.Unlock()
		if st, ok := a.pending[req.TransferID]; ok {
			a.queueResult(st)
			return true
		}
		for _, st := range a.received {
			if st.TransferID == req.TransferID && st.Status != "" {
				a.queueResult(st)
				break
			}
		}
	}
	return true
}
