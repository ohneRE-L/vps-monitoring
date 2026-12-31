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

	"server-monitor/shared"
)

// Keep the outbox outside the file manager's root. Transfer IDs are unique
// only within one server, and multiple agents can share a machine.
func (a *AgentClient) restoreResults() error {
	base := os.Getenv("AGENT_STATE_DIR")
	if base == "" {
		base = os.Getenv("STATE_DIRECTORY")
	}
	if base == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		base = filepath.Join(config, "InfraPulse")
	}
	if !filepath.IsAbs(base) {
		return fmt.Errorf("agent state directory must be absolute")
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

func (a *AgentClient) persistResult(st shared.P2PStatusUpdate) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(a.resultDir, ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), filepath.Join(a.resultDir, resultName(st.TransferID))); err != nil {
		return err
	}
	// Linux requires syncing the directory to make the rename durable.
	if runtime.GOOS == "linux" {
		dir, err := os.Open(a.resultDir)
		if err != nil {
			return err
		}
		defer dir.Close()
		return dir.Sync()
	}
	return nil
}
