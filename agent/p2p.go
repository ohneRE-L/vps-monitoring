package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"server-monitor/shared"
)

// generateEphemeralTLSCert creates an in-memory self-signed TLS certificate and returns its SHA-256 fingerprint.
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
	fp := hex.EncodeToString(sum[:])

	cert := tls.Certificate{
		Certificate: [][]byte{derBytes},
		PrivateKey:  priv,
	}
	return cert, fp, nil
}

// StartP2PReceiver opens a one-shot TLS listener on an ephemeral port, verifies the session token,
// receives the file stream directly from the source agent, and verifies SHA-256 integrity.
func StartP2PReceiver(req shared.P2PListenRequest, advertisedIP string, reportFn func(shared.P2PStatusUpdate)) shared.P2PListenReady {
	if isProtectedPath(req.TargetPath) {
		return shared.P2PListenReady{
			TransferID: req.TransferID,
			Error:      fmt.Sprintf("refused: %s is a protected system path", filepath.Clean(req.TargetPath)),
		}
	}

	cert, fp, err := generateEphemeralTLSCert()
	if err != nil {
		return shared.P2PListenReady{TransferID: req.TransferID, Error: err.Error()}
	}

	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
	}
	ln, err := tls.Listen("tcp", "0.0.0.0:0", tlsCfg)
	if err != nil {
		return shared.P2PListenReady{TransferID: req.TransferID, Error: err.Error()}
	}

	_, port, _ := net.SplitHostPort(ln.Addr().String())
	if advertisedIP == "" {
		advertisedIP = "127.0.0.1"
	}
	listenAddr := net.JoinHostPort(advertisedIP, port)

	go func() {
		defer ln.Close()
		connCh := make(chan net.Conn, 1)
		go func() {
			c, acceptErr := ln.Accept()
			if acceptErr == nil {
				connCh <- c
			}
		}()

		var conn net.Conn
		select {
		case conn = <-connCh:
		case <-time.After(60 * time.Second):
			reportFn(shared.P2PStatusUpdate{
				TransferID: req.TransferID,
				Status:     "failed",
				Error:      "timeout waiting for source agent connection",
			})
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Minute))

		reader := bufio.NewReader(conn)
		authLine, err := reader.ReadString('\n')
		if err != nil || strings.TrimSpace(authLine) != req.Token {
			reportFn(shared.P2PStatusUpdate{
				TransferID: req.TransferID,
				Status:     "failed",
				Error:      "unauthorized P2P session token",
			})
			return
		}

		expectedHashLine, err := reader.ReadString('\n')
		if err != nil {
			reportFn(shared.P2PStatusUpdate{
				TransferID: req.TransferID,
				Status:     "failed",
				Error:      "failed to read expected SHA-256 header",
			})
			return
		}
		expectedHash := strings.TrimSpace(expectedHashLine)

		cleanTarget := filepath.Clean(req.TargetPath)
		if err := os.MkdirAll(filepath.Dir(cleanTarget), 0755); err != nil {
			reportFn(shared.P2PStatusUpdate{
				TransferID: req.TransferID,
				Status:     "failed",
				Error:      err.Error(),
			})
			return
		}

		f, err := os.Create(cleanTarget)
		if err != nil {
			reportFn(shared.P2PStatusUpdate{
				TransferID: req.TransferID,
				Status:     "failed",
				Error:      err.Error(),
			})
			return
		}

		hasher := sha256.New()
		written, copyErr := io.Copy(io.MultiWriter(f, hasher), reader)
		closeErr := f.Close()
		if copyErr != nil || closeErr != nil {
			errMsg := ""
			if copyErr != nil {
				errMsg = copyErr.Error()
			} else {
				errMsg = closeErr.Error()
			}
			reportFn(shared.P2PStatusUpdate{
				TransferID: req.TransferID,
				Status:     "failed",
				Error:      errMsg,
			})
			return
		}

		actualHash := hex.EncodeToString(hasher.Sum(nil))
		if actualHash != expectedHash {
			_ = os.Remove(cleanTarget)
			reportFn(shared.P2PStatusUpdate{
				TransferID: req.TransferID,
				Status:     "failed",
				FileSize:   written,
				SHA256:     actualHash,
				Error:      fmt.Sprintf("SHA-256 mismatch: expected %s got %s", expectedHash, actualHash),
			})
			return
		}

		_, _ = conn.Write([]byte("OK\n"))
		reportFn(shared.P2PStatusUpdate{
			TransferID: req.TransferID,
			Status:     "completed",
			FileSize:   written,
			SHA256:     actualHash,
		})
	}()

	return shared.P2PListenReady{
		TransferID: req.TransferID,
		ListenAddr: listenAddr,
		CertSHA256: fp,
	}
}

// ExecuteP2PSend connects directly to the target agent over TLS, verifies its certificate fingerprint,
// and streams the source file with SHA-256 verification.
func ExecuteP2PSend(req shared.P2PSendRequest, reportFn func(shared.P2PStatusUpdate)) {
	cleanSrc := filepath.Clean(req.SourcePath)
	f, err := os.Open(cleanSrc)
	if err != nil {
		reportFn(shared.P2PStatusUpdate{
			TransferID: req.TransferID,
			Status:     "failed",
			Error:      err.Error(),
		})
		return
	}
	defer f.Close()

	hasher := sha256.New()
	size, err := io.Copy(hasher, f)
	if err != nil {
		reportFn(shared.P2PStatusUpdate{
			TransferID: req.TransferID,
			Status:     "failed",
			Error:      err.Error(),
		})
		return
	}
	srcHash := hex.EncodeToString(hasher.Sum(nil))
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		reportFn(shared.P2PStatusUpdate{
			TransferID: req.TransferID,
			Status:     "failed",
			Error:      err.Error(),
		})
		return
	}

	tlsCfg := &tls.Config{
		InsecureSkipVerify: true, // Verified manually via pinned CertSHA256 below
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

	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 15 * time.Second}, "tcp", req.TargetAddr, tlsCfg)
	if err != nil {
		reportFn(shared.P2PStatusUpdate{
			TransferID: req.TransferID,
			Status:     "failed",
			Error:      err.Error(),
		})
		return
	}
	defer conn.Close()

	reportFn(shared.P2PStatusUpdate{
		TransferID: req.TransferID,
		Status:     "transferring",
		FileSize:   size,
		SHA256:     srcHash,
	})

	if _, err := fmt.Fprintf(conn, "%s\n%s\n", req.Token, srcHash); err != nil {
		reportFn(shared.P2PStatusUpdate{
			TransferID: req.TransferID,
			Status:     "failed",
			Error:      err.Error(),
		})
		return
	}
	if _, err := io.Copy(conn, f); err != nil {
		reportFn(shared.P2PStatusUpdate{
			TransferID: req.TransferID,
			Status:     "failed",
			Error:      err.Error(),
		})
		return
	}
	_ = conn.CloseWrite()
}
