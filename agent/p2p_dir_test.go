package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"server-monitor/shared"
)

func TestP2PDirectoryAndAnyPath(t *testing.T) {
	base := t.TempDir()
	t.Setenv("AGENT_STATE_DIR", filepath.Join(base, "state"))
	srcDir := filepath.Join(base, "src")
	dstDir := filepath.Join(base, "dst")
	if err := os.MkdirAll(filepath.Join(srcDir, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "root.txt"), []byte("hello root"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "nested", "a.bin"), []byte("nested-data-123"), 0644); err != nil {
		t.Fatal(err)
	}

	// Absolute path must be refused without AllowAnyPath.
	if ready := StartP2PReceiver(shared.P2PListenRequest{TransferID: 1, TargetPath: dstDir, Token: "tok"}, "127.0.0.1", func(shared.P2PStatusUpdate) {}); ready.Error == "" {
		t.Fatal("expected absolute path to be rejected without AllowAnyPath")
	}

	// Transfer full directory with AllowAnyPath=true.
	recvDone := make(chan shared.P2PStatusUpdate, 4)
	ready := StartP2PReceiver(shared.P2PListenRequest{
		TransferID:   2,
		TargetPath:   dstDir,
		Token:        "tok2",
		AllowAnyPath: true,
	}, "127.0.0.1", func(st shared.P2PStatusUpdate) { recvDone <- st })
	if ready.Error != "" {
		t.Fatalf("listen failed: %s", ready.Error)
	}
	sendDone := make(chan shared.P2PStatusUpdate, 8)
	ExecuteP2PSend(shared.P2PSendRequest{
		TransferID:   2,
		SourcePath:   srcDir,
		TargetAddr:   ready.ListenAddr,
		Token:        "tok2",
		CertSHA256:   ready.CertSHA256,
		AllowAnyPath: true,
	}, func(st shared.P2PStatusUpdate) { sendDone <- st })

	select {
	case st := <-recvDone:
		if st.Status != "completed" || st.EntryType != "dir" {
			t.Fatalf("unexpected receiver status: %+v", st)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for receiver")
	}
	got, err := os.ReadFile(filepath.Join(dstDir, "nested", "a.bin"))
	if err != nil || string(got) != "nested-data-123" {
		t.Fatalf("unexpected transferred file: %q err=%v", got, err)
	}

	// Existing directory must not be overwritten without Replace=true.
	exists := StartP2PReceiver(shared.P2PListenRequest{
		TransferID:   3,
		TargetPath:   dstDir,
		Token:        "tok3",
		AllowAnyPath: true,
	}, "127.0.0.1", func(shared.P2PStatusUpdate) {})
	if !exists.Exists {
		t.Fatalf("expected Exists=true for existing directory, got %+v", exists)
	}

	// Overwrite with Replace=true succeeds cleanly and replaces contents.
	if err := os.WriteFile(filepath.Join(srcDir, "root.txt"), []byte("updated-root"), 0644); err != nil {
		t.Fatal(err)
	}
	recvReplace := make(chan shared.P2PStatusUpdate, 4)
	readyReplace := StartP2PReceiver(shared.P2PListenRequest{
		TransferID:   4,
		TargetPath:   dstDir,
		Token:        "tok4",
		AllowAnyPath: true,
		Replace:      true,
	}, "127.0.0.1", func(st shared.P2PStatusUpdate) { recvReplace <- st })
	if readyReplace.Error != "" {
		t.Fatalf("replace listen failed: %s", readyReplace.Error)
	}
	ExecuteP2PSend(shared.P2PSendRequest{
		TransferID:   4,
		SourcePath:   srcDir,
		TargetAddr:   readyReplace.ListenAddr,
		Token:        "tok4",
		CertSHA256:   readyReplace.CertSHA256,
		AllowAnyPath: true,
	}, func(shared.P2PStatusUpdate) {})
	select {
	case st := <-recvReplace:
		if st.Status != "completed" {
			t.Fatalf("unexpected replace status: %+v", st)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for replace")
	}
	got2, err := os.ReadFile(filepath.Join(dstDir, "root.txt"))
	if err != nil || string(got2) != "updated-root" {
		t.Fatalf("expected updated-root, got %q err=%v", got2, err)
	}
}

func TestP2PDirectoryRecovery(t *testing.T) {
	// Exit the child without running any defers at the two points where
	// a non-atomic filesystem can leave a journal behind.
	if phase := os.Getenv("TEST_P2P_SWAP_PHASE"); phase != "" {
		client := NewAgentClient("", "receiver", "test", "", time.Second)
		if err := client.restoreResults(); err != nil {
			t.Fatal(err)
		}
		base := os.Getenv("AGENT_STATE_DIR")
		s := dirSwap{Target: filepath.Join(base, "target"), Stage: filepath.Join(base, ".infrapulse-dir-test")}
		state := client.resultDir
		if phase == "published" {
			state = filepath.Join(base, "p2p-swaps")
			s.Outbox = filepath.Base(client.resultDir)
			s.Result = &shared.P2PStatusUpdate{TransferID: 81, Status: "completed", EntryType: "dir", FileSize: 3, BytesTransferred: 3}
		}
		if err := s.save(state); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(s.Target, s.backup()); err != nil {
			t.Fatal(err)
		}
		if phase == "published" {
			if err := os.Rename(s.Stage, s.Target); err != nil {
				t.Fatal(err)
			}
		}
		os.Exit(23)
	}
	for _, phase := range []string{"interrupted", "published", "recreated"} {
		t.Run(phase, func(t *testing.T) {
			base := t.TempDir()
			t.Setenv("AGENT_STATE_DIR", base)
			s := dirSwap{Target: filepath.Join(base, "target"), Stage: filepath.Join(base, ".infrapulse-dir-test")}
			for dir, contents := range map[string]string{s.Target: "old", s.Stage: "new"} {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "data"), []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			child := exec.Command(os.Args[0], "-test.run=^TestP2PDirectoryRecovery$")
			child.Env = append(os.Environ(), "TEST_P2P_SWAP_PHASE="+phase)
			if output, err := child.CombinedOutput(); child.ProcessState == nil || child.ProcessState.ExitCode() != 23 {
				t.Fatalf("child did not reach %s: %v %s", phase, err, output)
			}
			client := NewAgentClient("", "receiver", "test", "", time.Second)
			if err := client.restoreResults(); err != nil {
				t.Fatal(err)
			}
			legacyJournal := s.journal(client.resultDir)
			if phase == "interrupted" {
				client.serverURL = "ws://localhost:8091/ws/agent"
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if phase == "recreated" {
				if err := os.Mkdir(s.Target, 0700); err != nil {
					t.Fatal(err)
				}
				if err := client.Run(ctx); err == nil {
					t.Fatal("expected a recovery conflict")
				}
				for dir, want := range map[string]string{s.backup(): "old", s.Stage: "new"} {
					if data, err := os.ReadFile(filepath.Join(dir, "data")); err != nil || string(data) != want {
						t.Fatalf("lost %s: %q, %v", dir, data, err)
					}
				}
				if _, err := os.Stat(legacyJournal); err != nil {
					t.Fatal(err)
				}
				return
			}
			if err := client.Run(ctx); err != nil {
				t.Fatal(err)
			}
			want := "old"
			if phase == "published" {
				want = "new"
				if client.pending[81].Status != "completed" {
					t.Fatal("published directory lost its result")
				}
			}
			if data, err := os.ReadFile(filepath.Join(s.Target, "data")); err != nil || string(data) != want {
				t.Fatalf("expected %s, got %q: %v", want, data, err)
			}
			for _, path := range []string{legacyJournal, s.journal(filepath.Join(base, "p2p-swaps")), s.backup(), s.Stage} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("leftover %s: %v", path, err)
				}
			}
		})
	}
}

func TestP2PReceiverCancelAndReplay(t *testing.T) {
	client := NewAgentClient("", "", "", "127.0.0.1", time.Second)
	path := filepath.Join(t.TempDir(), "backup")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	client.handleServerMessage(shared.Envelope{Type: shared.MsgP2PListen, Payload: shared.P2PListenRequest{
		TransferID: 11, TargetPath: path, Token: "token", AllowAnyPath: true, Replace: true,
	}})
	ready := (<-client.sendCh).Payload.(shared.P2PListenReady)
	if ready.Error != "" {
		t.Fatal(ready.Error)
	}
	cancel := shared.Envelope{Type: shared.MsgP2PCancel, Payload: shared.P2PCancelRequest{TransferID: 11}}
	for i := 0; i < 2; i++ {
		client.handleServerMessage(cancel)
		select {
		case env := <-client.sendCh:
			st := env.Payload.(shared.P2PStatusUpdate)
			if st.Status != "cancelled" || st.TransferID != 11 {
				t.Fatal(st)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("missing cancellation result")
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "old" {
		t.Fatalf("backup changed: %q (%v)", data, err)
	}
}

func TestP2PResultReconnect(t *testing.T) {
	t.Setenv("AGENT_STATE_DIR", t.TempDir())
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	frames := make(chan shared.P2PStatusUpdate, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, http.Header{"X-P2P-Status-Ack": {"1"}})
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
		var hello shared.Envelope
		var result struct {
			Type    shared.MessageType     `json:"type"`
			Payload shared.P2PStatusUpdate `json:"payload"`
		}
		if conn.ReadJSON(&hello) != nil || conn.ReadJSON(&result) != nil || result.Type != shared.MsgP2PStatus {
			t.Error("missing terminal result")
			return
		}
		frames <- result.Payload
		if len(frames) == 2 {
			// Only the second connection acknowledges the result.
			_ = conn.WriteJSON(shared.Envelope{Type: shared.MsgP2PStatusAck,
				Payload: shared.P2PStatusAck{TransferID: result.Payload.TransferID, Status: result.Payload.Status}})
		}
	}))
	defer server.Close()
	url := "ws" + strings.TrimPrefix(server.URL, "http")
	start := func(uid string) *AgentClient {
		t.Helper()
		c := NewAgentClient(url, uid, "test", "127.0.0.1", time.Second)
		if err := c.restoreResults(); err != nil {
			t.Fatal(err)
		}
		return c
	}
	client := start("receiver")
	want := shared.P2PStatusUpdate{TransferID: 42, Status: "completed", FileSize: 8}
	client.reportP2P(want)
	_ = client.connectAndServe(ctx)
	if len(start("other").pending) != 0 {
		t.Fatal("result was shared with another agent")
	}
	client = start("receiver")
	if client.pending[want.TransferID] != want {
		t.Fatal("result lost after restart before acknowledgement")
	}
	_ = client.connectAndServe(ctx)
	if len(frames) != 2 || <-frames != want || <-frames != want {
		t.Fatal("terminal result was not replayed")
	}
	if len(start("receiver").pending) != 0 {
		t.Fatal("acknowledged result still pending")
	}
}

func TestP2PConflictAcknowledgement(t *testing.T) {
	t.Setenv("AGENT_STATE_DIR", t.TempDir())
	client := NewAgentClient("", "", "", "127.0.0.1", time.Second)
	if err := client.restoreResults(); err != nil {
		t.Fatal(err)
	}
	client.reportP2P(shared.P2PStatusUpdate{TransferID: 13, Status: "failed"})
	ack := shared.P2PStatusAck{TransferID: 13, Status: "completed", Outcome: "conflict", Reported: "cancelled"}
	client.handleServerMessage(shared.Envelope{Type: shared.MsgP2PStatusAck, Payload: ack})
	path := filepath.Join(client.resultDir, resultName(13))
	if _, err := os.Stat(path); err != nil || len(client.pending) != 1 {
		t.Fatal("acknowledgement cleared a different report")
	}
	ack.Reported = "failed"
	client.handleServerMessage(shared.Envelope{Type: shared.MsgP2PStatusAck, Payload: ack})
	if _, err := os.Stat(path); !os.IsNotExist(err) || len(client.pending) != 0 {
		t.Fatal("processed conflict was not retired")
	}
}

func TestP2PWriteRetryWithoutConnection(t *testing.T) {
	t.Setenv("AGENT_STATE_DIR", t.TempDir())
	client := NewAgentClient("", "receiver", "test", "127.0.0.1", time.Second)
	if err := client.restoreResults(); err != nil {
		t.Fatal(err)
	}
	// Temporarily hide the storage directory without changing the configured path.
	hidden := client.resultDir + ".offline"
	if err := os.Rename(client.resultDir, hidden); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{81, 82} {
		client.reportP2P(shared.P2PStatusUpdate{TransferID: id, Status: "completed", FileSize: 8})
	}
	client.handleServerMessage(shared.Envelope{Type: shared.MsgP2PStatusAck, Payload: shared.P2PStatusAck{
		TransferID: 82, Status: "completed", Outcome: "saved",
	}})
	if err := os.Rename(hidden, client.resultDir); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		client.p2pMu.Lock()
		done := client.writeRetry == nil
		client.p2pMu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("disk retry did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	restarted := NewAgentClient("", "receiver", "test", "127.0.0.1", time.Second)
	if err := restarted.restoreResults(); err != nil {
		t.Fatal(err)
	}
	if len(restarted.pending) != 1 || restarted.pending[81].Status != "completed" {
		t.Fatalf("unexpected results after restart: %+v", restarted.pending)
	}
}

func TestP2PMissingTransferReply(t *testing.T) {
	t.Setenv("AGENT_STATE_DIR", t.TempDir())
	client := NewAgentClient("", "receiver", "test", "127.0.0.1", time.Second)
	if err := client.restoreResults(); err != nil {
		t.Fatal(err)
	}
	client.reportP2P(shared.P2PStatusUpdate{TransferID: 71, Status: "completed"})
	<-client.sendCh
	ack := shared.P2PStatusAck{TransferID: 71, Outcome: "missing", Reported: "failed"}
	client.handleServerMessage(shared.Envelope{Type: shared.MsgP2PStatusAck, Payload: ack})
	if len(client.pending) != 1 {
		t.Fatal("reply for a different report removed the result")
	}
	ack.Reported = "completed"
	client.handleServerMessage(shared.Envelope{Type: shared.MsgP2PStatusAck, Payload: ack})
	client.handleServerMessage(shared.Envelope{Type: shared.MsgP2PStatusQuery, Payload: shared.P2PTransferRef{TransferID: 71}})
	if len(client.pending) != 0 || len(client.sendCh) != 0 {
		t.Fatal("deleted transfer was queued again")
	}
	if _, err := os.Stat(filepath.Join(client.resultDir, resultName(71))); !os.IsNotExist(err) {
		t.Fatalf("deleted transfer still on disk: %v", err)
	}
}
