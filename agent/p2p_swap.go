package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"server-monitor/shared"
)

func swapDirAtomically(stage, target string, replace bool, stateDir string) error {
	fileChanges.Lock()
	defer fileChanges.Unlock()
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return os.Rename(stage, target)
	}
	if err != nil {
		return err
	}
	if !replace || !info.IsDir() {
		return errors.New("Путь назначения уже существует")
	}
	// On Linux, the old tree moves to stage and the caller cleans it up.
	if exchanged, err := exchangeDirs(stage, target); err != nil || exchanged {
		return err
	}
	return replaceWithBackup(stage, target, stateDir)
}

// The journal lives outside the managed files. The backup name is derived
// from the unique staging directory, so recovery never accepts an arbitrary
// backup path from a journal entry.
type dirSwap struct {
	Target string
	Stage  string
}

func (s dirSwap) backup() string { return s.Stage + "-old" }

func (s dirSwap) journal(stateDir string) string {
	return filepath.Join(stateDir, filepath.Base(s.Stage)+".swap")
}

func (s dirSwap) save(stateDir string) error {
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(stateDir, ".swap-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(s)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), s.journal(stateDir)); err != nil {
		return err
	}
	return syncDir(stateDir)
}

func replaceWithBackup(stage, target, stateDir string) error {
	s := dirSwap{Target: target, Stage: stage}
	if err := s.save(stateDir); err != nil {
		return err
	}
	if err := os.Rename(target, s.backup()); err != nil {
		_ = os.Remove(s.journal(stateDir))
		return err
	}
	err := syncDir(filepath.Dir(target))
	if err == nil {
		err = os.Rename(stage, target)
	}
	if err != nil {
		if rollbackErr := os.Rename(s.backup(), target); rollbackErr != nil {
			return fmt.Errorf("замена %s: %w, восстановление из %s: %v", target, err, s.backup(), rollbackErr)
		}
	}
	if cleanupErr := s.finish(stateDir); cleanupErr != nil {
		// The target is already published or restored. Keep the journal
		// for startup recovery rather than reporting a failed publication.
		log.Printf("[p2p] cleanup %s: %v", target, cleanupErr)
	}
	return err
}

func (s dirSwap) finish(stateDir string) error {
	if err := syncDir(filepath.Dir(s.Target)); err != nil {
		return err
	}
	if err := os.RemoveAll(s.backup()); err != nil {
		return err
	}
	if err := os.Remove(s.journal(stateDir)); err != nil {
		return err
	}
	return syncDir(stateDir)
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
			s.journal(stateDir) != path {
			return fmt.Errorf("invalid directory swap: %s", path)
		}
		info, err := os.Lstat(s.Target)
		if errors.Is(err, os.ErrNotExist) {
			// Interrupted between renames: restore the verified old tree.
			if err := os.Rename(s.backup(), s.Target); err != nil {
				return fmt.Errorf("restore %s from %s: %w", s.Target, s.backup(), err)
			}
		} else if err != nil {
			return err
		} else if !info.IsDir() {
			return fmt.Errorf("unexpected replacement at %s", s.Target)
		}
		if err := os.RemoveAll(s.Stage); err != nil {
			return err
		}
		if err := s.finish(stateDir); err != nil {
			return err
		}
	}
	return nil
}
