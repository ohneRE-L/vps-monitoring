package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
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
		base := filepath.Clean(prot)
		if strings.EqualFold(cleaned, base) {
			return true
		}
		if base != string(filepath.Separator) && base != "C:\\" && base != filepath.Clean("/var") && strings.HasPrefix(strings.ToLower(cleaned), strings.ToLower(base)+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// Drain the entire pipe even after reaching the cap, so a verbose command
// can finish normally and its real exit status is preserved.
type commandOutput struct {
	buf       bytes.Buffer
	truncated bool
}

func (out *commandOutput) Write(p []byte) (int, error) {
	const limit = 256 * 1024
	n := min(len(p), limit-out.buf.Len())
	out.buf.Write(p[:n])
	out.truncated = out.truncated || n < len(p)
	return len(p), nil
}

func (out *commandOutput) String() string {
	if out.truncated {
		return out.buf.String() + "\n[Вывод ограничен 256 КиБ]"
	}
	return out.buf.String()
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
	if args := shared.Diagnostic(req.Command); args != nil && (req.Role == "Administrator" || req.Role == "Operator" || req.Role == "monitor") {
		cmd = exec.CommandContext(ctx, args[0], args[1:]...)
	} else if args := managedService(req); args != nil {
		cmd = exec.CommandContext(ctx, "systemctl", args...)
	} else if req.Role == "Administrator" && req.Confirmed && os.Getenv("AGENT_ALLOW_SHELL") == "1" && os.Geteuid() != 0 {
		if runtime.GOOS == "windows" {
			cmd = exec.CommandContext(ctx, "cmd", "/C", req.Command)
		} else {
			cmd = exec.CommandContext(ctx, "/bin/sh", "-c", req.Command)
		}
	} else {
		return shared.ExecCommandResult{ExitCode: -1, Error: "Команда запрещена политикой агента"}
	}
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	if runtime.GOOS == "windows" {
		cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot"), "PATH=" + filepath.Join(os.Getenv("SystemRoot"), "System32")}
	}
	cmd.WaitDelay = 2 * time.Second

	var stdout, stderr commandOutput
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

func managedService(req shared.ExecCommandRequest) []string {
	if runtime.GOOS != "linux" || req.Role != "Administrator" || !req.Confirmed || os.Geteuid() == 0 {
		return nil
	}
	fields := strings.Fields(req.Command)
	if len(fields) != 3 || fields[0] != "systemctl" || !shared.ValidServiceName(fields[2]) {
		return nil
	}
	if fields[1] != "start" && fields[1] != "stop" && fields[1] != "restart" {
		return nil
	}
	for _, name := range strings.Split(os.Getenv("AGENT_MANAGED_SERVICES"), ",") {
		if strings.TrimSpace(name) == fields[2] {
			return []string{"--no-pager", "--no-ask-password", fields[1], "--", fields[2]}
		}
	}
	return nil
}

func filesDir() (string, error) {
	dir := os.Getenv("AGENT_FILES_DIR")
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(base, "InfraPulse", "files")
	}
	if !filepath.IsAbs(dir) || isProtectedPath(dir) {
		return "", errors.New("invalid agent files directory")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return dir, nil
}

func filesRoot() (*os.Root, error) {
	dir, err := filesDir()
	if err != nil {
		return nil, err
	}
	return os.OpenRoot(dir)
}

const downloadLimit = 10 * 1024 * 1024

func HandleFileOp(req shared.FileOpRequest) shared.FileOpResult {
	if !shared.FilePathAllowed(req.Path) || (req.Op != "list" && req.Path == ".") ||
		(req.Op == "rename" && (!shared.FilePathAllowed(req.NewPath) || req.NewPath == ".")) {
		return shared.FileOpResult{Error: "Недопустимый путь"}
	}
	root, err := filesRoot()
	if err != nil {
		return shared.FileOpResult{Error: err.Error()}
	}
	defer root.Close()
	fail := func(err error) shared.FileOpResult { return shared.FileOpResult{Error: err.Error()} }
	switch req.Op {
	case "list":
		dir, err := root.Open(req.Path)
		if err != nil {
			return fail(err)
		}
		defer dir.Close()
		entries, err := dir.ReadDir(-1)
		if err != nil {
			return fail(err)
		}
		out := make([]shared.FileEntry, 0, len(entries))
		for _, entry := range entries {
			name := entry.Name()
			if !shared.FilePathAllowed(name) || strings.HasPrefix(name, ".infrapulse-") {
				continue
			}
			path := name
			if req.Path != "." {
				path = req.Path + "/" + name
			}
			info, err := root.Lstat(path)
			if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
				continue
			}
			out = append(out, shared.FileEntry{Name: name, Path: path, IsDir: info.IsDir(), Size: info.Size(), Mode: info.Mode().String(), ModTime: info.ModTime().UTC()})
		}
		return shared.FileOpResult{OK: true, Entries: out}
	case "read":
		f, err := openRegular(root, req.Path)
		if err != nil {
			return fail(err)
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, downloadLimit+1))
		if err != nil {
			return fail(err)
		}
		if len(data) > downloadLimit {
			return shared.FileOpResult{Error: "Для файлов больше 10 МиБ используйте P2P"}
		}
		return shared.FileOpResult{OK: true, DataB64: base64.StdEncoding.EncodeToString(data)}
	case "write":
		if len(req.DataB64) > base64.StdEncoding.EncodedLen(downloadLimit) {
			return shared.FileOpResult{Error: "Файл больше 10 МиБ"}
		}
		data, err := base64.StdEncoding.DecodeString(req.DataB64)
		if err != nil {
			return fail(err)
		}
		if len(data) > downloadLimit {
			return shared.FileOpResult{Error: "Файл больше 10 МиБ"}
		}
		err = storeFile(root, req.Path, bytes.NewReader(data), false, nil)
	case "mkdir":
		err = root.Mkdir(req.Path, 0700)
	case "delete":
		err = root.Remove(req.Path)
	case "rename":
		fileChanges.Lock()
		defer fileChanges.Unlock()
		if _, err := root.Lstat(req.NewPath); !errors.Is(err, os.ErrNotExist) {
			return shared.FileOpResult{Error: "Путь назначения уже занят или недоступен"}
		}
		err = root.Rename(req.Path, req.NewPath)
	default:
		return shared.FileOpResult{Error: "Неизвестная операция"}
	}
	if err != nil {
		return fail(err)
	}
	return shared.FileOpResult{OK: true}
}
