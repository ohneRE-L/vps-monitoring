package shared

import (
	"io/fs"
	"path"
	"regexp"
	"strings"
)

// Relative paths are portable between agents. os.Root enforces the boundary
// on the host when resolving directories and symbolic links.
func FilePathAllowed(name string) bool {
	return fs.ValidPath(name) && !strings.ContainsAny(name, "\\:\x00") &&
		!strings.HasPrefix(name, ".infrapulse-") && !strings.Contains(name, "/.infrapulse-")
}

// IsAnyAbsolutePath detects Unix, Windows drive, or UNC absolute paths regardless of server OS.
func IsAnyAbsolutePath(p string) bool {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\\\") {
		return true
	}
	return len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) &&
		p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

func isBlockedP2PAbsPath(p string) bool {
	norm := strings.ToLower(strings.ReplaceAll(p, "\\", "/"))
	norm = path.Clean(norm)
	if norm == "/" || norm == "." || strings.HasPrefix(norm, "/proc/") || norm == "/proc" ||
		strings.HasPrefix(norm, "/sys/") || norm == "/sys" ||
		strings.HasPrefix(norm, "/dev/") || norm == "/dev" {
		return true
	}
	// Reject bare drive roots like "c:/" or "c:"
	if len(norm) >= 2 && norm[1] == ':' && (len(norm) == 2 || norm[2:] == "/") {
		return true
	}
	return false
}

func P2PPathAllowed(p string, allowAny bool) bool {
	if p == "" || strings.ContainsAny(p, "\x00\r\n") ||
		strings.HasPrefix(p, ".infrapulse-") || strings.Contains(p, "/.infrapulse-") || strings.Contains(p, "\\.infrapulse-") {
		return false
	}
	if IsAnyAbsolutePath(p) {
		return allowAny && !isBlockedP2PAbsPath(p)
	}
	return p != "." && FilePathAllowed(p)
}

var serviceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.@-]{0,127}$`)

func ValidServiceName(name string) bool { return serviceName.MatchString(name) }

// Only these exact argument combinations can run without a shell.
func Diagnostic(command string) []string {
	fields := strings.Fields(command)
	switch strings.Join(fields, " ") {
	case "df", "df -h", "free", "free -m", "uptime", "ps", "ps aux", "uname", "uname -a",
		"whoami", "hostname", "tasklist", "netstat -an":
		return fields
	}
	if len(fields) == 3 && fields[0] == "systemctl" && (fields[1] == "status" || fields[1] == "is-active") && ValidServiceName(fields[2]) {
		return []string{"systemctl", "--no-pager", fields[1], "--", fields[2]}
	}
	return nil
}
