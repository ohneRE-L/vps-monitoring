package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"server-monitor/shared"
)

type dirSwap struct {
	Target string
	Stage  string
	New    bool                    `json:",omitempty"`
	Outbox string                  `json:",omitempty"`
	Result *shared.P2PStatusUpdate `json:",omitempty"`
}

func (s dirSwap) backup() string { return s.Stage + "-old" }

func (s dirSwap) journal(stateDir string) string {
	return filepath.Join(stateDir, filepath.Base(s.Stage)+".swap")
}

// The marker moves with the verified tree, including on RENAME_EXCHANGE.
func (s dirSwap) marker(dir string) string {
	return filepath.Join(dir, filepath.Base(s.Stage)+".published")
}

func (s dirSwap) save(stateDir string) error {
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return err
	}
	if err := os.WriteFile(s.marker(s.Stage), nil, 0600); err != nil {
		return err
	}
	if err := syncDir(s.Stage); err != nil {
		return err
	}
	return writeState(s.journal(stateDir), s)
}

func swapDirAtomically(stage, target string, replace bool, outbox string, result shared.P2PStatusUpdate) error {
	fileChanges.Lock()
	defer fileChanges.Unlock()
	info, err := os.Lstat(target)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = os.RemoveAll(stage)
		return err
	}
	if exists && (!replace || !info.IsDir()) {
		_ = os.RemoveAll(stage)
		return errors.New("Путь назначения уже существует")
	}
	base, err := agentStateDir()
	if err != nil {
		_ = os.RemoveAll(stage)
		return err
	}
	stateDir := filepath.Join(base, "p2p-swaps")
	s := dirSwap{Target: target, Stage: stage, New: !exists}
	if outbox != "" {
		s.Outbox = filepath.Base(outbox)
		s.Result = &result
	}
	if err := s.save(stateDir); err != nil {
		_ = os.RemoveAll(stage)
		return err
	}

	if exists {
		exchanged, err := exchangeDirs(stage, target)
		if err != nil {
			return s.abort(stateDir, err)
		}
		if exchanged {
			s.published(stateDir)
			return nil
		}
		if err := os.Rename(target, s.backup()); err != nil {
			return s.abort(stateDir, err)
		}
		err = syncDir(filepath.Dir(target))
		if err != nil {
			return s.rollback(stateDir, err)
		}
	}
	if err := os.Rename(stage, target); err != nil {
		if exists {
			return s.rollback(stateDir, err)
		}
		return s.abort(stateDir, err)
	}
	s.published(stateDir)
	return nil
}

func (s dirSwap) abort(stateDir string, cause error) error {
	if err := os.RemoveAll(s.Stage); err != nil {
		return errors.Join(cause, err)
	}
	if err := os.Remove(s.journal(stateDir)); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

func (s dirSwap) rollback(stateDir string, cause error) error {
	if _, err := os.Lstat(s.Target); !errors.Is(err, os.ErrNotExist) {
		return errors.Join(cause, s.conflict(stateDir))
	}
	if err := os.Rename(s.backup(), s.Target); err != nil {
		return fmt.Errorf("замена %s: %w, восстановление из %s: %v", s.Target, cause, s.backup(), err)
	}
	return s.abort(stateDir, cause)
}

func (s dirSwap) conflict(stateDir string) error {
	return fmt.Errorf("конфликт восстановления P2P: цель %s, подготовленный каталог %s, резервная копия %s, журнал %s",
		s.Target, s.Stage, s.backup(), s.journal(stateDir))
}

func (s dirSwap) published(stateDir string) {
	if err := s.finish(stateDir); err != nil {
		// Publication succeeded. Leave the journal for recovery if persistence failed.
		log.Printf("[p2p] cleanup %s: %v", s.Target, err)
	}
}

func (s dirSwap) finish(stateDir string) error {
	if _, err := os.Lstat(s.marker(s.Target)); err != nil {
		return s.conflict(stateDir)
	}
	// An exchange leaves the old tree at Stage. A fallback leaves it at
	// backup. Seeing both means the paths have changed outside the agent.
	if _, err := os.Lstat(s.Stage); err == nil {
		if _, err := os.Lstat(s.backup()); !errors.Is(err, os.ErrNotExist) {
			return s.conflict(stateDir)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := syncDir(filepath.Dir(s.Target)); err != nil {
		return err
	}
	if s.Result != nil {
		outbox := filepath.Join(filepath.Dir(stateDir), "p2p-results", s.Outbox)
		if err := writeState(filepath.Join(outbox, resultName(s.Result.TransferID)), s.Result); err != nil {
			return err
		}
	}
	for _, path := range []string{s.Stage, s.backup()} {
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	if err := os.Remove(s.journal(stateDir)); err != nil {
		return err
	}
	if err := syncDir(stateDir); err != nil {
		return err
	}
	return os.Remove(s.marker(s.Target))
}

func recoverLocalSwaps() error {
	base, err := agentStateDir()
	if err != nil {
		return err
	}
	if err := recoverDirSwaps(filepath.Join(base, "p2p-swaps")); err != nil {
		return err
	}
	// Older agents kept journals under a hash of the URL and credentials.
	legacy := filepath.Join(base, "p2p-results")
	dirs, err := os.ReadDir(legacy)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if dir.IsDir() && validOutbox(dir.Name()) {
			if err := recoverDirSwaps(filepath.Join(legacy, dir.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func validOutbox(name string) bool {
	b, err := hex.DecodeString(name)
	return err == nil && len(b) == 32
}

func recoverDirSwaps(stateDir string) error {
	fileChanges.Lock()
	defer fileChanges.Unlock()
	entries, err := os.ReadDir(stateDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".swap") {
			continue
		}
		path := filepath.Join(stateDir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var s dirSwap
		if json.Unmarshal(data, &s) != nil || !filepath.IsAbs(s.Target) || !shared.P2PPathAllowed(s.Target, true) ||
			filepath.Dir(s.Target) != filepath.Dir(s.Stage) || !strings.HasPrefix(filepath.Base(s.Stage), ".infrapulse-dir-") ||
			s.journal(stateDir) != path || (s.Result != nil && (!validOutbox(s.Outbox) || s.Result.TransferID <= 0 ||
			s.Result.Status != "completed" || s.Result.EntryType != "dir")) {
			return fmt.Errorf("invalid directory swap: %s", path)
		}
		if err := s.recover(stateDir); err != nil {
			return err
		}
	}
	return nil
}

func (s dirSwap) recover(stateDir string) error {
	info, err := os.Lstat(s.Target)
	if errors.Is(err, os.ErrNotExist) {
		if s.New {
			if _, err := os.Lstat(s.marker(s.Stage)); err != nil {
				return s.conflict(stateDir)
			}
			return s.abort(stateDir, nil)
		}
		if err := os.Rename(s.backup(), s.Target); err != nil {
			return fmt.Errorf("restore %s from %s: %w", s.Target, s.backup(), err)
		}
	} else if err != nil {
		return err
	} else if !info.IsDir() {
		return s.conflict(stateDir)
	} else if _, err := os.Lstat(s.marker(s.Target)); err == nil {
		return s.finish(stateDir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else if _, err := os.Lstat(s.marker(s.Stage)); err != nil {
		// The target could be a different directory and Stage the only
		// remaining original after an exchange.
		return s.conflict(stateDir)
	}
	// Without a publication marker, never discard an existing backup.
	if _, err := os.Lstat(s.backup()); !errors.Is(err, os.ErrNotExist) {
		return s.conflict(stateDir)
	}
	return s.abort(stateDir, nil)
}
