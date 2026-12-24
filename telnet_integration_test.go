//go:build !windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type mockTelnetServer struct {
	ln       net.Listener
	user     string
	password string
	shimDir  string
	noAuth   bool
}

func startMockTelnetServer(t *testing.T, user, password, shimDir string, noAuth bool) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &mockTelnetServer{ln: ln, user: user, password: password, shimDir: shimDir, noAuth: noAuth}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go srv.handle(conn)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String()
}

func readTelnetLine(conn net.Conn) string {
	var b bytes.Buffer
	buf := make([]byte, 1)
	for {
		n, err := conn.Read(buf)
		if err != nil || n == 0 {
			break
		}
		if buf[0] == '\n' {
			break
		}
		if buf[0] != '\r' {
			b.WriteByte(buf[0])
		}
	}
	return b.String()
}

func (s *mockTelnetServer) handle(conn net.Conn) {
	defer conn.Close()
	_, _ = io.WriteString(conn, "\r\nMock ZTE telnetd\r\n")
	if !s.noAuth {
		for {
			_, _ = io.WriteString(conn, "login: ")
			gotUser := readTelnetLine(conn)
			_, _ = io.WriteString(conn, "Password: ")
			gotPass := readTelnetLine(conn)
			if gotUser == s.user && gotPass == s.password {
				break
			}
			_, _ = io.WriteString(conn, "\r\nLogin incorrect\r\n")
		}
		_, _ = io.WriteString(conn, "\r\n")
	}
	s.attachShell(conn)
}

func (s *mockTelnetServer) attachShell(conn net.Conn) {
	ptmx, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		return
	}
	defer ptmx.Close()
	if err := unix.IoctlSetPointerInt(int(ptmx.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		return
	}
	ptn, err := unix.IoctlGetInt(int(ptmx.Fd()), unix.TIOCGPTN)
	if err != nil {
		return
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", ptn), os.O_RDWR, 0)
	if err != nil {
		return
	}

	envFile := filepath.Join(s.shimDir, "shell.env")
	mockRoot, ps1 := "1", "root@ZWRT:~# "
	if s.user != "" && s.user != "root" {
		mockRoot, ps1 = "0", "admin@ZWRT:~$ "
	}
	_ = os.WriteFile(envFile, []byte("PS1='"+ps1+"'\n"), 0644)
	cmd := exec.Command("/bin/sh", "-i")
	cmd.Env = []string{
		"PATH=" + s.shimDir + ":/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=/tmp",
		"TERM=dumb",
		"ENV=" + envFile,
		"PS1=" + ps1,
		"ZWRT_MOCK_ROOT=" + mockRoot,
	}
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		return
	}
	_ = slave.Close()
	go func() {
		_, _ = io.Copy(conn, ptmx)
	}()
	_, _ = io.Copy(ptmx, conn)
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
}

func makeShimDir(t *testing.T, stock bool) string {
	t.Helper()
	dir := t.TempDir()
	compat := `printf 'zte,g7615av5\0zte,zxhn-g7615av5\0zte,zx279133\0'`
	dtModel := `printf 'ZTE ZXHN G7615AV5\0'`
	release := `printf "DISTRIB_ID='ImmortalWrt'\nDISTRIB_DEVICE='zte_g7615av5'\n"`
	sysModel := `printf 'ZTE ZXHN G7615AV5\n'`
	sysBoard := `printf 'zte,g7615av5\n'`
	ubusSh := `#!/bin/sh
printf '{"board_name":"zte,g7615av5","model":"ZTE ZXHN G7615AV5","compatible":["zte,g7615av5","zte,zxhn-g7615av5","zte,zx279133"]}\n'
`
	if stock {
		compat = `printf 'zte,133\0'`
		dtModel = `printf 'ZTE ZXHN F7005MV3\0'`
		release = `true`
		sysModel = `true`
		sysBoard = `true`
		ubusSh = "#!/bin/sh\ntrue\n"
	}
	catSh := `#!/bin/sh
case "$*" in
  *device-tree/compatible*) ` + compat + ` ;;
  *device-tree/model*) ` + dtModel + ` ;;
  */tmp/sysinfo/model*) ` + sysModel + ` ;;
  */tmp/sysinfo/board_name*) ` + sysBoard + ` ;;
  */etc/openwrt_release*) ` + release + ` ;;
  */proc/mtd*) printf 'dev:    size   erasesize  name\nmtd0: 00300000 00020000 "boot"\nmtd1: 02000000 00020000 "ubi"\n' ;;
  *) exec /bin/cat "$@" ;;
esac
`
	unameSh := `#!/bin/sh
if [ "$1" = "-m" ]; then echo aarch64; else exec /bin/uname "$@"; fi
`
	idSh := `#!/bin/sh
if [ "$ZWRT_MOCK_ROOT" = "0" ]; then echo 1000; else echo 0; fi
`
	suSh := `#!/bin/sh
if [ "$ZWRT_MOCK_ROOT" = "1" ]; then exec /bin/sh -i; fi
printf 'Password: '
IFS= read -r __zwrt_pw
if [ "$__zwrt_pw" = "secret" ]; then
  printf '\n'
  export ZWRT_MOCK_ROOT=1
  export PS1='root@ZWRT:~# '
  exec /bin/sh -i
fi
echo 'su: incorrect password'
exit 1
`
	for name, body := range map[string]string{"cat": catSh, "uname": unameSh, "ubus": ubusSh, "id": idSh, "su": suSh} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestTelnetFullWorkflowWithPassword(t *testing.T) {
	shim := makeShimDir(t, false)
	t.Setenv("PATH", shim+":"+os.Getenv("PATH"))
	addr := startMockTelnetServer(t, "root", "secret", shim, false)
	host, port, _ := net.SplitHostPort(addr)

	c, err := dialTelnet(SSHConf{Host: host, Port: port, User: "root", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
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
	if st, err := os.Stat(remoteInstallerPath(det.Board.Slug)); err != nil || st.Size() < 500000 {
		t.Fatalf("uploaded installer missing/small: %v", err)
	}

	out, code, err := c.runStream("printf '[CHECK PASS]\\n'; false", 10*time.Second, func(string) {})
	if err != nil || code != 1 || !strings.Contains(out, "[CHECK PASS]") {
		t.Fatalf("runStream failed: code=%d err=%v out=%q", code, err, out)
	}

	backup := bytes.Repeat([]byte{0x5a, 0x00, 0xff, 0x13}, 4096)
	bpath := "/tmp/zwrt-telnet-test-backup.bin"
	if err := os.WriteFile(bpath, backup, 0644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(bpath) })
	data, err := c.downloadFile(bpath, 20*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	sumWant := sha256.Sum256(backup)
	sumGot := sha256.Sum256(data)
	if hex.EncodeToString(sumWant[:]) != hex.EncodeToString(sumGot[:]) {
		t.Fatalf("download mismatch: want %d bytes, got %d bytes", len(backup), len(data))
	}
}

func TestTelnetPasswordlessLogin(t *testing.T) {
	shim := makeShimDir(t, false)
	addr := startMockTelnetServer(t, "root", "", shim, false)
	host, port, _ := net.SplitHostPort(addr)
	c, err := dialTelnet(SSHConf{Host: host, Port: port, User: "root", Password: ""})
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	out, code, err := c.runCmd("echo no-pass-ok", 10*time.Second)
	if err != nil || code != 0 || !strings.Contains(out, "no-pass-ok") {
		t.Fatalf("passwordless run failed: code=%d err=%v out=%q", code, err, out)
	}
}

func TestTelnetAutoLoginNoPrompt(t *testing.T) {
	shim := makeShimDir(t, false)
	addr := startMockTelnetServer(t, "", "", shim, true)
	host, port, _ := net.SplitHostPort(addr)
	c, err := dialTelnet(SSHConf{Host: host, Port: port, User: "root", Password: ""})
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	out, code, err := c.runCmd("echo auto-login-ok", 10*time.Second)
	if err != nil || code != 0 || !strings.Contains(out, "auto-login-ok") {
		t.Fatalf("auto login failed: code=%d err=%v out=%q", code, err, out)
	}
}

func TestStockFirmwareF7005MV3ForceMode(t *testing.T) {
	shim := makeShimDir(t, true)
	t.Setenv("PATH", shim+":"+os.Getenv("PATH"))
	addr := startMockTelnetServer(t, "root", "secret", shim, false)
	host, port, _ := net.SplitHostPort(addr)
	c, err := dialTelnet(SSHConf{Host: host, Port: port, User: "root", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	det, err := detectDevice(c, func(string, ...interface{}) {})
	if err != nil {
		t.Fatal(err)
	}
	if det.Board.Slug != "f7005mv3" {
		t.Fatalf("stock detect got %s", det.Board.Slug)
	}
	if !IsStockFirmware(det.Probe) {
		t.Fatalf("expected stock firmware")
	}
	if err := validateStockForceMode(det); err != nil {
		t.Fatal(err)
	}
}

func TestTelnetNegotiationReply(t *testing.T) {
	c1, c2 := net.Pipe()
	dev := newTelnetDevice(c1)
	defer dev.close()
	go func() {
		_, _ = c2.Write([]byte{telnetIAC, telnetWILL, telnetECHO})
	}()
	buf := make([]byte, 3)
	_ = c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(c2, buf); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf, []byte{telnetIAC, telnetDO, telnetECHO}) {
		t.Fatalf("unexpected negotiation reply: %v", buf)
	}
	_ = c2.Close()
}

func TestTelnetAdminAutoSuRoot(t *testing.T) {
	shim := makeShimDir(t, true)
	t.Setenv("PATH", shim+":"+os.Getenv("PATH"))
	addr := startMockTelnetServer(t, "admin", "secret", shim, false)
	host, port, _ := net.SplitHostPort(addr)
	c, err := dialTelnet(SSHConf{Host: host, Port: port, User: "admin", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	out, code, err := c.runCmd("id -u", 10*time.Second)
	if err != nil || code != 0 || strings.TrimSpace(out) != "0" {
		t.Fatalf("expected root after su -, code=%d err=%v out=%q", code, err, out)
	}
	det, err := detectDevice(c, func(string, ...interface{}) {})
	if err != nil {
		t.Fatal(err)
	}
	if det.Board.Slug != "f7005mv3" {
		t.Fatalf("stock detect got %s", det.Board.Slug)
	}
}

func TestTelnetAdminWrongSuPassword(t *testing.T) {
	shim := makeShimDir(t, true)
	addr := startMockTelnetServer(t, "admin", "secret", shim, false)
	host, port, _ := net.SplitHostPort(addr)
	c, err := dialTelnet(SSHConf{Host: host, Port: port, User: "admin", Password: "wrong"})
	if err == nil {
		c.close()
		t.Fatal("expected login failure")
	}
	if !strings.Contains(err.Error(), "密码校验失败") && !strings.Contains(err.Error(), "登录失败") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// 部分 ZTE 原厂固件既没有独立的 stty，也没有 BusyBox 的 stty applet，tty 回显无法关闭。
// 此场景下仍应正确识别 root 登录，不能被回显的 printf 命令帧污染 UID 输出。
func TestTelnetRootWithEchoOnAndNoStty(t *testing.T) {
	shim := makeShimDir(t, true)
	for name, body := range map[string]string{"stty": "#!/bin/sh\nexit 1\n", "busybox": "#!/bin/sh\nexit 1\n"} {
		if err := os.WriteFile(filepath.Join(shim, name), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	addr := startMockTelnetServer(t, "root", "secret", shim, false)
	host, port, _ := net.SplitHostPort(addr)
	c, err := dialTelnet(SSHConf{Host: host, Port: port, User: "root", Password: "secret"})
	if err != nil {
		t.Fatalf("dial with echo on failed: %v", err)
	}
	defer c.close()
	out, code, err := c.runCmd("echo echo-on-ok", 10*time.Second)
	if err != nil || code != 0 || strings.TrimSpace(out) != "echo-on-ok" {
		t.Fatalf("echo-on run failed: code=%d err=%v out=%q", code, err, out)
	}
	det, err := detectDevice(c, func(string, ...interface{}) {})
	if err != nil {
		t.Fatal(err)
	}
	if det.Board.Slug != "f7005mv3" {
		t.Fatalf("stock detect got %s", det.Board.Slug)
	}
}

// admin 登录后需要 su - 提权的原厂设备在回显无法关闭时也应成功进入 root。
func TestTelnetAdminAutoSuWithEchoOnAndNoStty(t *testing.T) {
	shim := makeShimDir(t, true)
	for name, body := range map[string]string{"stty": "#!/bin/sh\nexit 1\n", "busybox": "#!/bin/sh\nexit 1\n"} {
		if err := os.WriteFile(filepath.Join(shim, name), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	addr := startMockTelnetServer(t, "admin", "secret", shim, false)
	host, port, _ := net.SplitHostPort(addr)
	c, err := dialTelnet(SSHConf{Host: host, Port: port, User: "admin", Password: "secret"})
	if err != nil {
		t.Fatalf("admin dial with echo on failed: %v", err)
	}
	defer c.close()
	out, code, err := c.runCmd("id -u", 10*time.Second)
	if err != nil || code != 0 || strings.TrimSpace(out) != "0" {
		t.Fatalf("expected root after su - with echo on, code=%d err=%v out=%q", code, err, out)
	}
}

// 回显无法关闭且 tty 输入较慢时，安装器上传必须逐行确认并完整落盘，
// 不能因回显中的成功标记误判，也不能留下 0 字节文件。
func TestTelnetUploadWithEchoOnAndNoStty(t *testing.T) {
	shim := makeShimDir(t, false)
	for name, body := range map[string]string{"stty": "#!/bin/sh\nexit 1\n", "busybox": "#!/bin/sh\nexit 1\n"} {
		if err := os.WriteFile(filepath.Join(shim, name), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	addr := startMockTelnetServer(t, "root", "secret", shim, false)
	host, port, _ := net.SplitHostPort(addr)
	c, err := dialTelnet(SSHConf{Host: host, Port: port, User: "root", Password: "secret"})
	if err != nil {
		t.Fatalf("dial with echo on failed: %v", err)
	}
	defer c.close()
	data := make([]byte, 300000)
	for i := range data {
		data[i] = byte((i*37 + 11) % 251)
	}
	remote := filepath.Join(t.TempDir(), "installer.bin")
	if err := c.uploadFile(remote, data, 60*time.Second); err != nil {
		t.Fatalf("upload with echo on failed: %v", err)
	}
	got, err := os.ReadFile(remote)
	if err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(data)
	gotSum := sha256.Sum256(got)
	if len(got) != len(data) || gotSum != wantSum {
		t.Fatalf("uploaded data mismatch: size=%d want=%d sha=%x want=%x", len(got), len(data), gotSum, wantSum)
	}
}

// ZWRT 默认 BusyBox 里 base64 / stty 均未启用；此时应自动回退到
// gzip + POSIX printf 八进制脚本上传，并保证字节级一致。
func TestTelnetUploadFallsBackWithoutBase64(t *testing.T) {
	shim := makeShimDir(t, false)
	for name, body := range map[string]string{
		"stty":    "#!/bin/sh\nexit 1\n",
		"base64":  "#!/bin/sh\nexit 1\n",
		"busybox": "#!/bin/sh\nexit 1\n",
	} {
		if err := os.WriteFile(filepath.Join(shim, name), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	addr := startMockTelnetServer(t, "root", "secret", shim, false)
	host, port, _ := net.SplitHostPort(addr)
	c, err := dialTelnet(SSHConf{Host: host, Port: port, User: "root", Password: "secret"})
	if err != nil {
		t.Fatalf("dial with echo on failed: %v", err)
	}
	defer c.close()
	data := make([]byte, 310000)
	for i := range data {
		data[i] = byte((i*53 + 7) % 256)
	}
	remote := filepath.Join(t.TempDir(), "installer.bin")
	if err := c.uploadFile(remote, data, 60*time.Second); err != nil {
		t.Fatalf("fallback upload without base64 failed: %v", err)
	}
	got, err := os.ReadFile(remote)
	if err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(data)
	gotSum := sha256.Sum256(got)
	if len(got) != len(data) || gotSum != wantSum {
		t.Fatalf("uploaded data mismatch: size=%d want=%d sha=%x want=%x", len(got), len(data), gotSum, wantSum)
	}
}

// 部分原厂固件既无 base64 也无 gzip/gunzip：应回退到逐行 POSIX printf 八进制直写，
// 不依赖任何解码器，并保证字节级一致。
func TestTelnetUploadFallsBackWithoutBase64AndGzip(t *testing.T) {
	shim := makeShimDir(t, false)
	for name, body := range map[string]string{
		"stty":    "#!/bin/sh\nexit 1\n",
		"base64":  "#!/bin/sh\nexit 1\n",
		"gzip":    "#!/bin/sh\nexit 1\n",
		"gunzip":  "#!/bin/sh\nexit 1\n",
		"busybox": "#!/bin/sh\nexit 1\n",
	} {
		if err := os.WriteFile(filepath.Join(shim, name), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	addr := startMockTelnetServer(t, "root", "secret", shim, false)
	host, port, _ := net.SplitHostPort(addr)
	c, err := dialTelnet(SSHConf{Host: host, Port: port, User: "root", Password: "secret"})
	if err != nil {
		t.Fatalf("dial with echo on failed: %v", err)
	}
	defer c.close()
	data := make([]byte, 120000)
	for i := range data {
		data[i] = byte((i*53 + 7) % 256)
	}
	remote := filepath.Join(t.TempDir(), "installer.bin")
	if err := c.uploadFile(remote, data, 60*time.Second); err != nil {
		t.Fatalf("octal fallback upload without base64/gzip failed: %v", err)
	}
	got, err := os.ReadFile(remote)
	if err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(data)
	gotSum := sha256.Sum256(got)
	if len(got) != len(data) || gotSum != wantSum {
		t.Fatalf("uploaded data mismatch: size=%d want=%d sha=%x want=%x", len(got), len(data), gotSum, wantSum)
	}
}
