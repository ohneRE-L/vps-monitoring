package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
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
	// Retain the last receiver outcomes for cancellation retries after reconnect.
	receivedMu sync.Mutex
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
	}
}

func (a *AgentClient) Run(ctx context.Context) {
	stopTraffic := a.traffic.start(ctx)
	defer stopTraffic()

	// Goroutine 1: Metrics collection on drift-free time.Ticker
	go a.collectLoop(ctx)

	// Goroutine 2: WebSocket connection & reconnect loop
	backoff := time.Second
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		err := a.connectAndServe(ctx)
		if err != nil {
			log.Printf("[agent] connection closed: %v (reconnecting in %s)", err, backoff)
		}

		select {
		case <-ctx.Done():
			return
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

	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}
	conn, response, err := dialer.DialContext(ctx, a.serverURL, header)
	if err != nil {
		return err
	}
	defer conn.Close()

	acknowledge := response.Header.Get("X-Telemetry-Ack") == "1"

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
			// Register transfers in WebSocket order so a following cancellation
			// cannot race ahead of the worker that handles the transfer.
			switch env.Type {
			case shared.MsgP2PListen, shared.MsgP2PSend, shared.MsgP2PCancel:
				a.handleServerMessage(env)
			default:
				go a.handleServerMessage(env)
			}
		}
	}()

	// One writer and one FIFO for all samples. Retain the in-flight
	// sample across reconnects until the server confirms the insert.
	var awaiting string
	var deadline <-chan time.Time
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
		case <-a.wakeup:
		case env := <-a.sendCh:
			if p, ok := env.Payload.(*shared.TelemetryPayload); ok {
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

func (a *AgentClient) sendNonBlocking(env shared.Envelope) {
	select {
	case a.sendCh <- env:
	default:
		log.Printf("[agent] sendCh full, dropping response %s", env.Type)
	}
}

func (a *AgentClient) handleServerMessage(env shared.Envelope) {
	b, _ := json.Marshal(env.Payload)

	switch env.Type {
	case shared.MsgGetTraffic:
		period, _ := env.Payload.(string)
		a.sendNonBlocking(shared.Envelope{
			Type: shared.MsgTrafficResult, RequestID: env.RequestID,
			Payload: a.traffic.snapshot(time.Now(), shared.TrafficWindow(period)),
		})

	case shared.MsgExecCommand:
		var req shared.ExecCommandRequest
		if err := json.Unmarshal(b, &req); err != nil {
			return
		}
		res := ExecCommand(req)
		a.sendNonBlocking(shared.Envelope{
			Type:      shared.MsgCommandResult,
			RequestID: env.RequestID,
			Payload:   res,
		})

	case shared.MsgFileOp:
		var req shared.FileOpRequest
		if err := json.Unmarshal(b, &req); err != nil {
			return
		}
		res := HandleFileOp(req)
		a.sendNonBlocking(shared.Envelope{
			Type:      shared.MsgFileResult,
			RequestID: env.RequestID,
			Payload:   res,
		})

	case shared.MsgP2PListen:
		var req shared.P2PListenRequest
		if err := json.Unmarshal(b, &req); err != nil {
			return
		}
		ready := StartP2PReceiver(req, a.listenIP, func(st shared.P2PStatusUpdate) {
			a.receivedMu.Lock()
			a.received[a.nextResult] = st
			a.nextResult = (a.nextResult + 1) % len(a.received)
			a.receivedMu.Unlock()
			a.sendNonBlocking(shared.Envelope{
				Type:    shared.MsgP2PStatus,
				Payload: st,
			})
		})
		a.sendNonBlocking(shared.Envelope{
			Type:      shared.MsgP2PListenReady,
			RequestID: env.RequestID,
			Payload:   ready,
		})

	case shared.MsgP2PSend:
		var req shared.P2PSendRequest
		if err := json.Unmarshal(b, &req); err != nil {
			return
		}
		ctx, done := registerP2P("send", req.TransferID)
		go func() {
			defer done()
			executeP2PSend(ctx, req, func(st shared.P2PStatusUpdate) {
				a.sendNonBlocking(shared.Envelope{
					Type:    shared.MsgP2PStatus,
					Payload: st,
				})
			})
		}()

	case shared.MsgP2PCancel:
		var req shared.P2PCancelRequest
		if err := json.Unmarshal(b, &req); err != nil {
			return
		}
		CancelP2P(req.TransferID)
		a.receivedMu.Lock()
		defer a.receivedMu.Unlock()
		for _, st := range a.received {
			if st.TransferID == req.TransferID && st.Status != "" {
				a.sendNonBlocking(shared.Envelope{Type: shared.MsgP2PStatus, Payload: st})
				break
			}
		}
	}
}
