package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"server-monitor/shared"
)

var protectedPaths = []string{
	"/", "/bin", "/boot", "/dev", "/etc", "/lib", "/lib64",
	"/proc", "/root", "/sbin", "/sys", "/usr", "/var",
	"C:\\", "C:\\Windows", "C:\\Windows\\System32",
}

func isProtectedPath(p string) bool {
	cleaned := filepath.Clean(p)
	for _, prot := range protectedPaths {
		if strings.EqualFold(cleaned, filepath.Clean(prot)) {
			return true
		}
	}
	return false
}

// ExecCommand runs a shell command with timeout and captures stdout/stderr.
func ExecCommand(req shared.ExecCommandRequest) shared.ExecCommandResult {
	timeout := time.Duration(req.TimeoutSec) * time.Second
	if timeout <= 0 || timeout > 120*time.Second {
		timeout = 30 * time.Second
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", "chcp 65001 >nul && "+req.Command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", req.Command)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err := cmd.Run()
	dur := time.Since(start).Milliseconds()

	res := shared.ExecCommandResult{
		Stdout:     stdout.String(),
		Stderr:     stderr.String(),
		DurationMs: dur,
	}

	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
			res.Error = err.Error()
		}
	}
	return res
}

// HandleFileOp performs file manager operations with system path protection.
func HandleFileOp(req shared.FileOpRequest) shared.FileOpResult {
	if req.Path == "" {
		if runtime.GOOS == "windows" {
			req.Path = "C:\\"
		} else {
			req.Path = "/"
		}
	}
	cleanPath := filepath.Clean(req.Path)

	switch req.Op {
	case "list":
		entries, err := os.ReadDir(cleanPath)
		if err != nil {
			return shared.FileOpResult{OK: false, Error: err.Error()}
		}
		out := make([]shared.FileEntry, 0, len(entries))
		for _, e := range entries {
			info, err := e.Info()
			if err != nil {
				continue
			}
			out = append(out, shared.FileEntry{
				Name:    e.Name(),
				Path:    filepath.Join(cleanPath, e.Name()),
				IsDir:   e.IsDir(),
				Size:    info.Size(),
				Mode:    info.Mode().String(),
				ModTime: info.ModTime().UTC(),
			})
		}
		return shared.FileOpResult{OK: true, Entries: out}

	case "read":
		info, err := os.Stat(cleanPath)
		if err != nil {
			return shared.FileOpResult{OK: false, Error: err.Error()}
		}
		if info.Size() > 10*1024*1024 {
			return shared.FileOpResult{OK: false, Error: "file exceeds 10MB direct download limit; use Agent-to-Agent transfer"}
		}
		data, err := os.ReadFile(cleanPath)
		if err != nil {
			return shared.FileOpResult{OK: false, Error: err.Error()}
		}
		return shared.FileOpResult{
			OK:      true,
			DataB64: base64.StdEncoding.EncodeToString(data),
		}

	case "write":
		if isProtectedPath(cleanPath) {
			return shared.FileOpResult{OK: false, Error: fmt.Sprintf("refused: %s is a protected system path", cleanPath)}
		}
		data, err := base64.StdEncoding.DecodeString(req.DataB64)
		if err != nil {
			return shared.FileOpResult{OK: false, Error: "invalid base64 payload"}
		}
		if err := os.WriteFile(cleanPath, data, 0644); err != nil {
			return shared.FileOpResult{OK: false, Error: err.Error()}
		}
		return shared.FileOpResult{OK: true}

	case "mkdir":
		if err := os.MkdirAll(cleanPath, 0755); err != nil {
			return shared.FileOpResult{OK: false, Error: err.Error()}
		}
		return shared.FileOpResult{OK: true}

	case "delete":
		if isProtectedPath(cleanPath) {
			return shared.FileOpResult{OK: false, Error: fmt.Sprintf("refused: cannot delete protected system path %s", cleanPath)}
		}
		if err := os.RemoveAll(cleanPath); err != nil {
			return shared.FileOpResult{OK: false, Error: err.Error()}
		}
		return shared.FileOpResult{OK: true}

	case "rename":
		if isProtectedPath(cleanPath) || req.NewPath == "" || isProtectedPath(req.NewPath) {
			return shared.FileOpResult{OK: false, Error: "refused: protected system path or empty target"}
		}
		if err := os.Rename(cleanPath, filepath.Clean(req.NewPath)); err != nil {
			return shared.FileOpResult{OK: false, Error: err.Error()}
		}
		return shared.FileOpResult{OK: true}

	default:
		return shared.FileOpResult{OK: false, Error: "unsupported file operation: " + req.Op}
	}
}
