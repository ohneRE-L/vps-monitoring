package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"server-monitor/shared"
)

// Keep the outbox outside the file manager's root. Transfer IDs are unique
// only within one server, and multiple agents can share a machine.
func agentStateDir() (string, error) {
	base := os.Getenv("AGENT_STATE_DIR")
	if base == "" {
		base = os.Getenv("STATE_DIRECTORY")
	}
	if base == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(config, "InfraPulse")
	}
	if !filepath.IsAbs(base) {
		return "", fmt.Errorf("agent state directory must be absolute")
	}
	return base, nil
}

func (a *AgentClient) restoreResults() error {
	base, err := agentStateDir()
	if err != nil {
		return err
	}
	identity := sha256.Sum256([]byte(a.serverURL + "\x00" + a.agentUID + "\x00" + a.agentToken))
	a.resultDir = filepath.Join(base, "p2p-results", fmt.Sprintf("%x", identity))
	if err := os.MkdirAll(a.resultDir, 0700); err != nil {
		return err
	}
	entries, err := os.ReadDir(a.resultDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(a.resultDir, entry.Name()))
		if err != nil {
			return err
		}
		var st shared.P2PStatusUpdate
		if json.Unmarshal(data, &st) != nil || st.TransferID <= 0 || entry.Name() != resultName(st.TransferID) ||
			(st.Status != "completed" && st.Status != "failed" && st.Status != "cancelled") {
			log.Printf("[p2p] invalid result file %s", entry.Name())
			continue
		}
		a.pending[st.TransferID] = st
		a.rememberResult(st)
	}
	return nil
}

func resultName(id int64) string {
	return strconv.FormatInt(id, 10) + ".json"
}

// Called with p2pMu held. A socket retry and a disk retry are independent.
func (a *AgentClient) savePending(st shared.P2PStatusUpdate) {
	id := st.TransferID
	if err := a.persistResult(st); err != nil {
		if _, failed := a.unsaved[id]; !failed {
			log.Printf("[p2p] persist result %d: %v", id, err)
		}
		a.unsaved[id] = struct{}{}
		if a.writeRetry == nil {
			a.writeRetry = time.AfterFunc(time.Second, a.retryPendingWrites)
		}
		return
	}
	delete(a.unsaved, id)
}

func (a *AgentClient) retryPendingWrites() {
	a.p2pMu.Lock()
	defer a.p2pMu.Unlock()
	// Recheck the live queue under the same lock as acknowledgements. A
	// result acknowledged during the delay must never be recreated.
	for id := range a.unsaved {
		a.savePending(a.pending[id])
	}
	if len(a.unsaved) == 0 {
		a.writeRetry = nil
	} else {
		a.writeRetry.Reset(10 * time.Second)
	}
}

func (a *AgentClient) persistResult(st shared.P2PStatusUpdate) error {
	return writeState(filepath.Join(a.resultDir, resultName(st.TransferID)), st)
}

func writeState(path string, value any) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(value)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDir(dir)
}

// Linux requires syncing the directory to make the rename durable.
func syncDir(path string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
