//go:build !windows

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type mockSSH struct {
	mu       sync.Mutex
	uploaded []byte
	backup   []byte
}

func (m *mockSSH) handleExec(ch ssh.Channel, cmd string) {
	if strings.Contains(cmd, "cat > '") {
		data, _ := io.ReadAll(ch)
		m.mu.Lock()
		m.uploaded = data
		m.mu.Unlock()
		return
	}
	write := func(s string) { _, _ = io.WriteString(ch, s) }
	switch {
	case strings.Contains(cmd, "device-tree/compatible"):
		_, _ = ch.Write([]byte("zte,g7615av5\x00zte,zxhn-g7615av5\x00zte,zx279133\x00"))
	case strings.Contains(cmd, "device-tree/model"):
		write("ZTE ZXHN G7615AV5\x00")
	case strings.Contains(cmd, "/tmp/sysinfo/model"):
		write("ZTE ZXHN G7615AV5\n")
	case strings.Contains(cmd, "/tmp/sysinfo/board_name"):
		write("zte,g7615av5\n")
	case strings.Contains(cmd, "/etc/openwrt_release"):
		write("DISTRIB_ID='ImmortalWrt'\nDISTRIB_DEVICE='zte_g7615av5'\n")
	case strings.Contains(cmd, "/proc/mtd"):
		write("dev:    size   erasesize  name\nmtd0: 00300000 00020000 \"boot\"\nmtd1: 02000000 00020000 \"ubi\"\n")
	case strings.Contains(cmd, "uname -m"):
		write("aarch64\n")
	case strings.Contains(cmd, "ubus call system board"):
		write(`{"board_name":"zte,g7615av5","model":"ZTE ZXHN G7615AV5","compatible":["zte,g7615av5","zte,zxhn-g7615av5","zte,zx279133"]}`)
	case strings.Contains(cmd, "sha256sum"):
		m.mu.Lock()
		sum := sha256.Sum256(m.uploaded)
		m.mu.Unlock()
		write(hex.EncodeToString(sum[:]) + "\n")
	case strings.Contains(cmd, "wc -c"):
		m.mu.Lock()
		write(fmt.Sprintf("%d\n", len(m.uploaded)))
		m.mu.Unlock()
	case strings.Contains(cmd, "--check"):
		write("=== ZWRT Single-Binary U-Boot Installer (g7615av5 / zx279133) ===\nTarget MTD : /dev/mtd0 (name='boot', size=3072 KiB, rw=YES, bad_blks=0)\n[CHECK PASS] Audit succeeded cleanly (read-only mode, 0 bytes written).\n")
	case strings.Contains(cmd, "--flash"):
		write("[1/4] Writing & verifying full boot backup -> /tmp/zwrt-boot-backup-g7615av5-999.bin ...\n[4/4] DONE! ZWRT U-Boot installed safely (recovery WebUI: http://192.168.1.1).\n")
	case strings.Contains(cmd, "ls -1t /tmp/zwrt-boot-backup"):
		write("/tmp/zwrt-boot-backup-g7615av5-999.bin\n")
	case strings.Contains(cmd, "cat '/tmp/zwrt-boot-backup"):
		_, _ = ch.Write(m.backup)
	case strings.Contains(cmd, "--uninstall"):
		write("[4/4] DONE! ZWRT U-Boot uninstalled and original bootcmd restored.\n")
	case strings.Contains(cmd, "mtd_rw/parameters") || strings.Contains(cmd, "insmod"):
		write("I_WANT_A_BRICK=Y\n")
	default:
		// unknown command: succeed empty
	}
}

func startMockSSH(t *testing.T) (string, *mockSSH) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	_ = pub
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "root" && string(pass) == "secret" {
				return nil, nil
			}
			return nil, fmt.Errorf("bad auth")
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := &mockSSH{backup: bytes.Repeat([]byte{0x5a}, 4096)}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				sconn, chans, reqs, err := ssh.NewServerConn(conn, cfg)
				if err != nil {
					return
				}
				defer sconn.Close()
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					if newCh.ChannelType() != "session" {
						_ = newCh.Reject(ssh.UnknownChannelType, "no")
						continue
					}
					ch, reqs2, err := newCh.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range reqs2 {
							if req.Type != "exec" {
								_ = req.Reply(false, nil)
								continue
							}
							var pl struct{ Command string }
							if err := ssh.Unmarshal(req.Payload, &pl); err != nil {
								_ = req.Reply(false, nil)
								return
							}
							_ = req.Reply(true, nil)
							m.handleExec(ch, pl.Command)
							_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
							return
						}
					}()
				}
			}()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String(), m
}

func TestSSHFullWorkflow(t *testing.T) {
	addr, mock := startMockSSH(t)
	host, port, _ := net.SplitHostPort(addr)
	raw, err := dialSSH(SSHConf{Host: host, Port: port, User: "root", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	c := newSSHDevice(raw)
	defer c.close()
	det, err := detectDevice(c, func(string, ...interface{}) {})
	if err != nil {
		t.Fatal(err)
	}
	if det.Board.Slug != "g7615av5" {
		t.Fatalf("detected %s", det.Board.Slug)
	}
	if err := ValidateDetection(det); err != nil {
		t.Fatal(err)
	}
	if _, _, err := uploadAndVerifyInstaller(c, det.Board.Slug, func(string, ...interface{}) {}); err != nil {
		t.Fatal(err)
	}
	if len(mock.uploaded) < 500000 {
		t.Fatalf("uploaded too small: %d", len(mock.uploaded))
	}
	remote := remoteInstallerPath(det.Board.Slug)
	out, code, err := c.runStream(shellQuote(remote)+" --check", 10*time.Second, func(string) {})
	if err != nil || code != 0 || !strings.Contains(out, "[CHECK PASS]") {
		t.Fatalf("check failed: code=%d err=%v out=%q", code, err, out)
	}
	out, code, err = c.runStream(shellQuote(remote)+" --flash", 10*time.Second, func(string) {})
	if err != nil || code != 0 || !strings.Contains(out, "DONE! ZWRT U-Boot installed safely") {
		t.Fatalf("flash failed: %v %d %q", err, code, out)
	}
	if p := parseBackupPath(out); p != "/tmp/zwrt-boot-backup-g7615av5-999.bin" {
		t.Fatalf("backup path parsed %q", p)
	}
	data, err := c.downloadFile("/tmp/zwrt-boot-backup-g7615av5-999.bin", 10*time.Second)
	if err != nil || !bytes.Equal(data, mock.backup) {
		t.Fatalf("backup download mismatch err=%v len=%d", err, len(data))
	}
}
