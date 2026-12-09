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
	serverURL   string
	agentUID    string
	agentToken  string
	listenIP    string
	interval    time.Duration
	collector   *Collector
	ring        *RingBuffer
	sendCh      chan shared.Envelope
	writeMu     sync.Mutex
	conn        *websocket.Conn
}

func NewAgentClient(serverURL, agentUID, agentToken, listenIP string, interval time.Duration) *AgentClient {
	return &AgentClient{
		serverURL:  serverURL,
		agentUID:   agentUID,
		agentToken: agentToken,
		listenIP:   listenIP,
		interval:   interval,
		collector:  NewCollector(),
		ring:       NewRingBuffer(512),
		sendCh:     make(chan shared.Envelope, 64),
	}
}

func (a *AgentClient) Run(ctx context.Context) {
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
			env := shared.Envelope{
				Type:    shared.MsgTelemetry,
				Payload: payload,
			}
			// Non-blocking send: if channel is full / disconnected, store in RingBuffer
			select {
			case a.sendCh <- env:
			default:
				if evicted := a.ring.Push(payload); evicted != nil {
					a.collector.Release(evicted)
				}
			}
		}
	}
}

func (a *AgentClient) connectAndServe(ctx context.Context) error {
	header := http.Header{}
	header.Set("X-Agent-UID", a.agentUID)
	header.Set("X-Agent-Token", a.agentToken)

	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}
	conn, _, err := dialer.DialContext(ctx, a.serverURL, header)
	if err != nil {
		return err
	}
	defer conn.Close()

	a.writeMu.Lock()
	a.conn = conn
	a.writeMu.Unlock()

	defer func() {
		a.writeMu.Lock()
		a.conn = nil
		a.writeMu.Unlock()
	}()

	// Send AgentHello
	hello := a.collector.HostInfo()
	hello.AgentUID = a.agentUID
	hello.ListenIP = a.listenIP
	if err := a.writeJSON(shared.Envelope{
		Type:    shared.MsgAgentHello,
		Payload: hello,
	}); err != nil {
		return err
	}

	log.Printf("[agent] connected to %s as %s", a.serverURL, a.agentUID)

	// Flush RingBuffer frames accumulated during disconnect
	for {
		buffered, ok := a.ring.Pop()
		if !ok {
			break
		}
		err := a.writeJSON(shared.Envelope{
			Type:    shared.MsgTelemetry,
			Payload: buffered,
		})
		a.collector.Release(buffered)
		if err != nil {
			return err
		}
	}

	// Writer goroutine
	errCh := make(chan error, 2)
	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		for {
			select {
			case <-subCtx.Done():
				return
			case env := <-a.sendCh:
				err := a.writeJSON(env)
				if p, ok := env.Payload.(*shared.TelemetryPayload); ok {
					a.collector.Release(p)
				}
				if err != nil {
					errCh <- err
					return
				}
			}
		}
	}()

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
			go a.handleServerMessage(env)
		}
	}()

	select {
	case <-ctx.Done():
		return nil
	case err := <-errCh:
		return err
	}
}

func (a *AgentClient) writeJSON(env shared.Envelope) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	if a.conn == nil {
		return websocket.ErrCloseSent
	}
	_ = a.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return a.conn.WriteJSON(env)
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
		ExecuteP2PSend(req, func(st shared.P2PStatusUpdate) {
			a.sendNonBlocking(shared.Envelope{
				Type:    shared.MsgP2PStatus,
				Payload: st,
			})
		})
	}
}
