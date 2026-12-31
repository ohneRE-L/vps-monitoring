package main

import (
	"archive/tar"
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"server-monitor/shared"
)

var (
	activeP2PMu sync.Mutex
	activeP2P   = map[string]context.CancelFunc{}
)

func registerP2P(role string, id int64) (context.Context, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	key := fmt.Sprintf("%s:%d", role, id)
	activeP2PMu.Lock()
	activeP2P[key] = cancel
	activeP2PMu.Unlock()
	return ctx, func() {
		cancel()
		activeP2PMu.Lock()
		delete(activeP2P, key)
		activeP2PMu.Unlock()
	}
}

func CancelP2P(id int64) {
	activeP2PMu.Lock()
	defer activeP2PMu.Unlock()
	for _, role := range []string{"recv", "send"} {
		if cancel, ok := activeP2P[fmt.Sprintf("%s:%d", role, id)]; ok {
			cancel()
		}
	}
}

// Bound inactivity rather than total transfer time. Keep the deadline on
// the socket itself so TLS handshakes and stalled writes are covered too.
type idleConn struct {
	net.Conn
	timeout time.Duration
}

func (c idleConn) Read(p []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

func (c idleConn) Write(p []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}

type progressReader struct {
	r      io.Reader
	sent   int64
	last   time.Time
	report func(int64)
}

func (p *progressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if n > 0 {
		p.sent += int64(n)
		if now := time.Now(); now.Sub(p.last) >= 500*time.Millisecond {
			p.last = now
			p.report(p.sent)
		}
	}
	return n, err
}

type progressWriter struct {
	ctx     context.Context
	w       io.Writer
	sent    int64
	last    time.Time
	report  func(int64)
	prepare io.Writer
}

func (p *progressWriter) Write(buf []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.w.Write(buf)
	if n > 0 {
		p.sent += int64(n)
		interval := 500 * time.Millisecond
		if p.prepare != nil {
			interval = 15 * time.Second
		}
		if now := time.Now(); now.Sub(p.last) >= interval {
			p.last = now
			if p.prepare != nil {
				if _, err := p.prepare.Write([]byte("\n")); err != nil {
					return n, err
				}
			}
			p.report(p.sent)
		}
	}
	return n, err
}

func resolveP2PPath(p string, allowAny bool) (string, bool, error) {
	if allowAny && os.Getenv("AGENT_P2P_DISABLE_ANY_PATH") == "1" {
		return "", false, errors.New("Произвольные пути отключены на агенте")
	}
	if !shared.P2PPathAllowed(p, allowAny) {
		return "", false, errors.New("Недопустимый путь")
	}
	if shared.IsAnyAbsolutePath(p) {
		return filepath.Clean(p), true, nil
	}
	return p, false, nil
}

func generateEphemeralTLSCert() (tls.Certificate, string, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, "", err
	}
	tmpl := x509.Certificate{
		SerialNumber: serial,
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(30 * time.Minute),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	derBytes, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	sum := sha256.Sum256(derBytes)
	return tls.Certificate{Certificate: [][]byte{derBytes}, PrivateKey: priv}, hex.EncodeToString(sum[:]), nil
}

func writeDirTar(ctx context.Context, rootDir string, out io.Writer) error {
	tw := tar.NewWriter(out)
	var walk func(absDir, relDir string) error
	walk = func(absDir, relDir string) error {
		entries, err := os.ReadDir(absDir) // sorted deterministically by name
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := entry.Name()
			if strings.HasPrefix(name, ".infrapulse-") {
				continue
			}
			full := filepath.Join(absDir, name)
			rel := name
			if relDir != "" {
				rel = relDir + "/" + name
			}
			info, err := os.Lstat(full)
			if err != nil {
				return err
			}
			if info.IsDir() {
				hdr := &tar.Header{
					Name:     rel + "/",
					Mode:     int64(info.Mode().Perm()),
					Typeflag: tar.TypeDir,
					ModTime:  info.ModTime().UTC().Truncate(time.Second),
				}
				if err := tw.WriteHeader(hdr); err != nil {
					return err
				}
				if err := walk(full, rel); err != nil {
					return err
				}
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			hdr := &tar.Header{
				Name:     rel,
				Mode:     int64(info.Mode().Perm()),
				Size:     info.Size(),
				Typeflag: tar.TypeReg,
				ModTime:  info.ModTime().UTC().Truncate(time.Second),
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			f, err := os.Open(full)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(tw, io.LimitReader(f, info.Size()))
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
		return nil
	}
	if err := walk(rootDir, ""); err != nil {
		_ = tw.Close()
		return err
	}
	return tw.Close()
}

func storeAbsFile(targetPath string, src io.Reader, replace bool, verify func(int64) error) error {
	parent := filepath.Dir(targetPath)
	tmpFile, err := os.CreateTemp(parent, ".infrapulse-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)
	written, err := io.Copy(tmpFile, src)
	if err == nil && verify != nil {
		err = verify(written)
	}
	if err == nil {
		err = tmpFile.Sync()
	}
	closeErr := tmpFile.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	fileChanges.Lock()
	defer fileChanges.Unlock()
	if replace {
		return os.Rename(tmpPath, targetPath)
	}
	return os.Link(tmpPath, targetPath)
}

func storeDirTar(ctx context.Context, targetPath string, src io.Reader, replace bool, verify func(int64) error, outbox string, result shared.P2PStatusUpdate) error {
	parent := filepath.Dir(targetPath)
	tmpDir, err := os.MkdirTemp(parent, ".infrapulse-dir-*")
	if err != nil {
		return err
	}
	defer func() {
		if tmpDir != "" {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	root, err := os.OpenRoot(tmpDir)
	if err != nil {
		return err
	}
	defer root.Close()

	var totalWritten int64
	tr := tar.NewReader(&countingReader{ctx: ctx, r: src, total: &totalWritten})
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		clean := strings.TrimSuffix(path.Clean(strings.ReplaceAll(hdr.Name, "\\", "/")), "/")
		if clean == "" || clean == "." {
			continue
		}
		if !shared.FilePathAllowed(clean) {
			return errors.New("Недопустимый путь внутри архива")
		}
		mode := os.FileMode(hdr.Mode).Perm()
		switch hdr.Typeflag {
		case tar.TypeDir:
			if mode == 0 {
				mode = 0755
			}
			if err := root.MkdirAll(clean, mode); err != nil {
				return err
			}
		case tar.TypeReg:
			if p := path.Dir(clean); p != "." {
				if err := root.MkdirAll(p, 0755); err != nil {
					return err
				}
			}
			if mode == 0 {
				mode = 0644
			}
			f, err := root.OpenFile(clean, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(f, tr)
			syncErr := f.Sync()
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if syncErr != nil {
				return syncErr
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return errors.New("Архив содержит неподдерживаемый тип записи")
		}
	}
	// Drain trailing tar padding / extra byte check so SHA-256 covers exact wire bytes.
	tail, err := io.Copy(io.Discard, src)
	if err != nil {
		return err
	}
	totalWritten += tail
	if verify != nil {
		if err := verify(totalWritten); err != nil {
			return err
		}
	}
	_ = root.Close()
	// Once publication begins, only the journal may decide which tree is safe to remove.
	stage := tmpDir
	tmpDir = ""
	return swapDirAtomically(stage, targetPath, replace, outbox, result)
}

type countingReader struct {
	ctx   context.Context
	r     io.Reader
	total *int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(p)
	*c.total += int64(n)
	return n, err
}

func absFromRelative(rel string) (string, error) {
	dir, err := filesDir()
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	// Verify every parent component inside filesDir is not a symlink.
	parts := strings.Split(rel, "/")
	cur := ""
	for _, seg := range parts {
		if cur == "" {
			cur = seg
		} else {
			cur += "/" + seg
		}
		info, err := root.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("Символические ссылки запрещены в рабочем каталоге")
		}
	}
	return filepath.Join(dir, filepath.FromSlash(rel)), nil
}

// StartP2PReceiver opens a one-shot TLS 1.3 listener, verifies token and SHA-256,
// and atomically publishes either a single regular file or a directory archive.
func StartP2PReceiver(req shared.P2PListenRequest, advertisedIP string, reportFn func(shared.P2PStatusUpdate)) shared.P2PListenReady {
	return startP2PReceiver(req, advertisedIP, reportFn, "")
}

func startP2PReceiver(req shared.P2PListenRequest, advertisedIP string, reportFn func(shared.P2PStatusUpdate), outbox string) shared.P2PListenReady {
	if req.Replace && outbox == "" {
		base, err := agentStateDir()
		if err != nil {
			return shared.P2PListenReady{TransferID: req.TransferID, Error: err.Error()}
		}
		if err := recoverDirSwaps(filepath.Join(base, "p2p-swaps")); err != nil {
			return shared.P2PListenReady{TransferID: req.TransferID, Error: err.Error()}
		}
	}
	resolved, isAbs, err := resolveP2PPath(req.TargetPath, req.AllowAnyPath)
	if err != nil {
		return shared.P2PListenReady{TransferID: req.TransferID, Error: err.Error()}
	}
	targetAbs := resolved
	if !isAbs {
		targetAbs, err = absFromRelative(resolved)
		if err != nil {
			return shared.P2PListenReady{TransferID: req.TransferID, Error: err.Error()}
		}
	}

	info, err := os.Lstat(targetAbs)
	if err == nil {
		if !info.Mode().IsRegular() && !info.IsDir() {
			return shared.P2PListenReady{TransferID: req.TransferID, Error: "Путь занят неподдерживаемым объектом или ссылкой"}
		}
		if !req.Replace {
			return shared.P2PListenReady{TransferID: req.TransferID, Exists: true, Error: "Файл или папка уже существует"}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return shared.P2PListenReady{TransferID: req.TransferID, Error: err.Error()}
	}

	cert, fp, err := generateEphemeralTLSCert()
	if err != nil {
		return shared.P2PListenReady{TransferID: req.TransferID, Error: err.Error()}
	}
	tlsCfg := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13}
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4zero})
	if err != nil {
		return shared.P2PListenReady{TransferID: req.TransferID, Error: err.Error()}
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	if advertisedIP == "" {
		advertisedIP = "127.0.0.1"
	}
	listenAddr := net.JoinHostPort(advertisedIP, port)

	ctx, done := registerP2P("recv", req.TransferID)
	// Once the target has been published, even a concurrent cancel must
	// report completion. Only a failed receive can acknowledge cancellation.
	report := reportFn
	reportFn = func(st shared.P2PStatusUpdate) {
		if st.Status == "failed" && ctx.Err() != nil {
			st.Status = "cancelled"
			st.Error = ""
		}
		report(st)
	}
	go func() {
		defer done()
		defer ln.Close()
		stopLn := context.AfterFunc(ctx, func() { _ = ln.Close() })
		defer stopLn()
		_ = ln.SetDeadline(time.Now().Add(60 * time.Second))
		raw, err := ln.Accept()
		if err != nil {
			reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", Error: "Источник не подключился"})
			return
		}
		conn := tls.Server(idleConn{Conn: raw, timeout: 2 * time.Minute}, tlsCfg)
		defer conn.Close()
		stopConn := context.AfterFunc(ctx, func() { _ = conn.Close() })
		defer stopConn()

		reader := bufio.NewReader(conn)
		authLine, err := reader.ReadSlice('\n')
		if err != nil || strings.TrimSpace(string(authLine)) != req.Token {
			reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", Error: "unauthorized P2P session token"})
			return
		}
		expectedHashLine, err := reader.ReadSlice('\n')
		// Authenticated preparation heartbeats precede the hash. A legacy
		// sender still writes the hash immediately after the token.
		for err == nil && len(expectedHashLine) == 1 {
			expectedHashLine, err = reader.ReadSlice('\n')
		}
		if err != nil {
			reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", Error: "failed to read expected SHA-256 header"})
			return
		}
		expectedHash := strings.TrimSpace(string(expectedHashLine))
		sizeLine, err := reader.ReadSlice('\n')
		size, parseErr := strconv.ParseInt(strings.TrimSpace(string(sizeLine)), 10, 64)
		if err != nil || parseErr != nil || size < 0 || size == 1<<63-1 || len(expectedHash) != 64 {
			reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", Error: "Некорректный заголовок файла"})
			return
		}
		kindLine, err := reader.ReadSlice('\n')
		kind := strings.TrimSpace(string(kindLine))
		if err != nil || (kind != "file" && kind != "dir") {
			reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", Error: "Некорректный тип передачи"})
			return
		}

		// Re-check destination symlink safety before creating parent directories.
		if !isAbs {
			if _, err := absFromRelative(resolved); err != nil {
				reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", Error: err.Error()})
				return
			}
			if parent := path.Dir(resolved); parent != "." {
				root, err := filesRoot()
				if err != nil {
					reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", Error: err.Error()})
					return
				}
				err = root.MkdirAll(parent, 0700)
				_ = root.Close()
				if err != nil {
					reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", Error: err.Error()})
					return
				}
			}
		} else if err := os.MkdirAll(filepath.Dir(targetAbs), 0755); err != nil {
			reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", Error: err.Error()})
			return
		}

		hasher := sha256.New()
		result := shared.P2PStatusUpdate{
			TransferID: req.TransferID, Status: "completed", EntryType: kind,
			FileSize: size, BytesTransferred: size, SHA256: expectedHash,
		}
		limited := io.TeeReader(io.LimitReader(reader, size+1), hasher)
		verify := func(written int64) error {
			if ctx.Err() != nil {
				return errors.New("Передача отменена")
			}
			if written != size || hex.EncodeToString(hasher.Sum(nil)) != expectedHash {
				return errors.New("Размер или SHA-256 данных не совпадает")
			}
			return nil
		}

		if kind == "dir" {
			if info, statErr := os.Lstat(targetAbs); statErr == nil && !info.IsDir() {
				reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", EntryType: kind, Error: "Путь назначения уже занят файлом"})
				return
			}
			err = storeDirTar(ctx, targetAbs, limited, req.Replace, verify, outbox, result)
		} else {
			if info, statErr := os.Lstat(targetAbs); statErr == nil && info.IsDir() {
				reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", EntryType: kind, Error: "Путь назначения уже занят каталогом"})
				return
			}
			if !isAbs {
				root, openErr := filesRoot()
				if openErr != nil {
					err = openErr
				} else {
					err = storeFile(root, resolved, limited, req.Replace, verify)
					_ = root.Close()
				}
			} else {
				err = storeAbsFile(targetAbs, limited, req.Replace, verify)
			}
		}
		if err != nil {
			reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", EntryType: kind, Error: err.Error()})
			return
		}

		reportFn(result)
		_, _ = conn.Write([]byte("OK\n"))
	}()

	return shared.P2PListenReady{TransferID: req.TransferID, ListenAddr: listenAddr, CertSHA256: fp, SupportsPreparation: true}
}

// ExecuteP2PSend connects directly to the target agent over TLS 1.3, verifies certificate pin,
// and streams either a regular file or a deterministic POSIX tar stream for a directory.
func ExecuteP2PSend(req shared.P2PSendRequest, reportFn func(shared.P2PStatusUpdate)) {
	ctx, done := registerP2P("send", req.TransferID)
	defer done()
	executeP2PSend(ctx, req, reportFn)
}

func executeP2PSend(ctx context.Context, req shared.P2PSendRequest, reportFn func(shared.P2PStatusUpdate)) {
	if ctx.Err() != nil {
		reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", Error: "Передача отменена"})
		return
	}
	resolved, isAbs, err := resolveP2PPath(req.SourcePath, req.AllowAnyPath)
	if err != nil {
		reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", Error: err.Error()})
		return
	}
	srcAbs := resolved
	if !isAbs {
		srcAbs, err = absFromRelative(resolved)
		if err != nil {
			reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", Error: err.Error()})
			return
		}
	}
	info, err := os.Lstat(srcAbs)
	if err != nil {
		reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", Error: err.Error()})
		return
	}
	if !info.Mode().IsRegular() && !info.IsDir() {
		reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", Error: "Ожидается обычный файл или каталог"})
		return
	}

	kind := "file"
	if info.IsDir() {
		kind = "dir"
	}

	tlsCfg := &tls.Config{
		InsecureSkipVerify: true, // Verified via pinned CertSHA256 below
		MinVersion:         tls.VersionTLS13,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return fmt.Errorf("missing peer certificate")
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if hex.EncodeToString(sum[:]) != req.CertSHA256 {
				return fmt.Errorf("TLS certificate fingerprint mismatch")
			}
			return nil
		},
	}

	dialer := &net.Dialer{Timeout: 15 * time.Second}
	tlsConn, err := (&tls.Dialer{NetDialer: dialer, Config: tlsCfg}).DialContext(ctx, "tcp", req.TargetAddr)
	if err != nil {
		msg := err.Error()
		if ctx.Err() != nil {
			msg = "Передача отменена"
		}
		reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", EntryType: kind, Error: msg})
		return
	}
	conn := idleConn{Conn: tlsConn, timeout: 2 * time.Minute}
	defer conn.Close()
	stopConn := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopConn()

	// Dial before reading the source, so a slow checksum cannot exhaust
	// the listener's accept deadline. Send pulses only to capable peers.
	if _, err := fmt.Fprintf(conn, "%s\n", req.Token); err != nil {
		reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", EntryType: kind, Error: err.Error()})
		return
	}
	hasher := sha256.New()
	cw := &progressWriter{ctx: ctx, w: hasher, last: time.Now(), report: func(int64) {
		reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "transferring", EntryType: kind, Preparing: true})
	}}
	if req.SupportsPreparation {
		cw.prepare = conn
	}
	if info.IsDir() {
		err = writeDirTar(ctx, srcAbs, cw)
	} else {
		var f *os.File
		f, err = os.Open(srcAbs)
		if err == nil {
			_, err = io.Copy(cw, f)
			_ = f.Close()
		}
	}
	if err != nil {
		reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", EntryType: kind, Error: err.Error()})
		return
	}
	size := cw.sent
	srcHash := hex.EncodeToString(hasher.Sum(nil))
	reportFn(shared.P2PStatusUpdate{
		TransferID: req.TransferID,
		Status:     "transferring",
		EntryType:  kind,
		FileSize:   size,
		SHA256:     srcHash,
	})
	if _, err := fmt.Fprintf(conn, "%s\n%d\n%s\n", srcHash, size, kind); err != nil {
		reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", EntryType: kind, Error: err.Error()})
		return
	}

	reportProgress := func(sent int64) {
		reportFn(shared.P2PStatusUpdate{
			TransferID:       req.TransferID,
			Status:           "transferring",
			EntryType:        kind,
			FileSize:         size,
			BytesTransferred: sent,
			SHA256:           srcHash,
		})
	}
	var sent int64
	if kind == "dir" {
		pw := &progressWriter{ctx: ctx, w: conn, last: time.Now(), report: reportProgress}
		err = writeDirTar(ctx, srcAbs, pw)
		sent = pw.sent
	} else {
		f, openErr := os.Open(srcAbs)
		if openErr != nil {
			err = openErr
		} else {
			pr := &progressReader{r: &countingReader{ctx: ctx, r: f, total: new(int64)}, last: time.Now(), report: reportProgress}
			sent, err = io.Copy(conn, pr)
			_ = f.Close()
		}
	}
	if err != nil {
		msg := err.Error()
		if ctx.Err() != nil {
			msg = "Передача отменена"
		}
		reportFn(shared.P2PStatusUpdate{TransferID: req.TransferID, Status: "failed", EntryType: kind, Error: msg})
		return
	}
	if sent > 0 {
		reportProgress(sent)
	}
	if tc, ok := tlsConn.(*tls.Conn); ok {
		_ = tc.CloseWrite()
	}
}
