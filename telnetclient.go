package main

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	telnetIAC  = 255
	telnetDONT = 254
	telnetDO   = 253
	telnetWONT = 252
	telnetWILL = 251
	telnetSB   = 250
	telnetSE   = 240
	telnetECHO = 1
	telnetSGA  = 3
)

var ansiSeqRe = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]|\x1b[@-_]")

// telnetDevice 通过一个持久 Telnet shell 会话执行命令，适配 deviceClient 接口。
type telnetDevice struct {
	conn net.Conn

	writeMu   sync.Mutex
	execMu    sync.Mutex
	closeOnce sync.Once

	mu      sync.Mutex
	buf     []byte
	readErr error
	done    chan struct{}
	notify  chan struct{}
}

func newTelnetDevice(conn net.Conn) *telnetDevice {
	t := &telnetDevice{
		conn:   conn,
		done:   make(chan struct{}),
		notify: make(chan struct{}, 1),
	}
	go t.readLoop()
	return t
}

func dialTelnet(conf SSHConf) (deviceClient, error) {
	addr := net.JoinHostPort(conf.Host, conf.Port)
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("Telnet 连接 %s 失败：%w", addr, err)
	}
	t := newTelnetDevice(conn)
	if err := t.login(conf); err != nil {
		_ = t.close()
		return nil, fmt.Errorf("Telnet 登录失败：%w", err)
	}
	return t, nil
}

func (t *telnetDevice) readLoop() {
	raw := make([]byte, 4096)
	// 状态机：0=普通数据，1=收到 IAC，2=收到选项命令，3=SB 子协商，4=SB 中收到 IAC
	state := 0
	var verb byte
	for {
		n, err := t.conn.Read(raw)
		if n > 0 {
			out := make([]byte, 0, n)
			for _, b := range raw[:n] {
				switch state {
				case 0:
					if b == telnetIAC {
						state = 1
					} else {
						out = append(out, b)
					}
				case 1:
					switch b {
					case telnetIAC:
						out = append(out, telnetIAC)
						state = 0
					case telnetWILL, telnetWONT, telnetDO, telnetDONT:
						verb = b
						state = 2
					case telnetSB:
						state = 3
					default:
						state = 0
					}
				case 2:
					t.handleNegotiation(verb, b)
					state = 0
				case 3:
					if b == telnetIAC {
						state = 4
					}
				case 4:
					if b == telnetSE {
						state = 0
					} else if b != telnetIAC {
						state = 3
					}
				}
			}
			if len(out) > 0 {
				t.appendData(out)
			}
		}
		if err != nil {
			t.mu.Lock()
			t.readErr = err
			t.mu.Unlock()
			close(t.done)
			return
		}
	}
}

func (t *telnetDevice) handleNegotiation(verb, opt byte) {
	switch verb {
	case telnetDO:
		if opt == telnetSGA {
			t.writeTelnetReply(telnetWILL, opt)
		} else {
			t.writeTelnetReply(telnetWONT, opt)
		}
	case telnetWILL:
		if opt == telnetECHO || opt == telnetSGA {
			t.writeTelnetReply(telnetDO, opt)
		} else {
			t.writeTelnetReply(telnetDONT, opt)
		}
	}
}

func (t *telnetDevice) writeTelnetReply(a, b byte) {
	_ = t.writeBytes([]byte{telnetIAC, a, b})
}

func (t *telnetDevice) appendData(p []byte) {
	t.mu.Lock()
	t.buf = append(t.buf, p...)
	t.mu.Unlock()
	select {
	case t.notify <- struct{}{}:
	default:
	}
}

func (t *telnetDevice) writeBytes(p []byte) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	_ = t.conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	for len(p) > 0 {
		n, err := t.conn.Write(p)
		if err != nil {
			return err
		}
		p = p[n:]
	}
	return nil
}

func (t *telnetDevice) writeString(s string) error {
	return t.writeBytes([]byte(s))
}

func (t *telnetDevice) bufLen() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.buf)
}

func (t *telnetDevice) waitFor(start int, timeout time.Duration, check func([]byte) bool) ([]byte, bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		t.mu.Lock()
		var seg []byte
		if start < len(t.buf) {
			seg = append([]byte(nil), t.buf[start:]...)
		}
		rerr := t.readErr
		t.mu.Unlock()
		if check(seg) {
			return seg, true, nil
		}
		if rerr != nil {
			return seg, false, fmt.Errorf("连接已断开：%v", rerr)
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return seg, false, nil
		}
		timer := time.NewTimer(remaining)
		select {
		case <-t.notify:
			stopTimer(timer)
		case <-t.done:
			stopTimer(timer)
		case <-timer.C:
			return seg, false, nil
		}
	}
}

func stopTimer(t *time.Timer) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}

func (t *telnetDevice) login(conf SSHConf) error {
	waitPrompt := func(start int, timeout time.Duration) ([]byte, bool, error) {
		return t.waitFor(start, timeout, func(b []byte) bool {
			s := string(b)
			return containsLoginPrompt(s) || looksLikeShellPrompt(s) || loginFailed(s)
		})
	}

	start := t.bufLen()
	seg, ok, err := waitPrompt(start, 8*time.Second)
	if err != nil {
		return err
	}
	if !ok {
		// 某些 telnetd 需要客户端先发送一次换行才显示提示符。
		start = t.bufLen()
		if err := t.writeString("\n"); err != nil {
			return err
		}
		seg, ok, err = waitPrompt(start, 3*time.Second)
		if err != nil {
			return err
		}
	}
	if !ok {
		if len(seg) == 0 {
			return errors.New("等待登录提示超时，连接可能不是 Telnet 服务")
		}
		return fmt.Errorf("未识别到登录提示：%s", tailText(seg, 160))
	}
	if loginFailed(string(seg)) {
		return fmt.Errorf("登录被拒绝：%s", tailText(seg, 160))
	}
	if looksLikeShellPrompt(string(seg)) && !containsLoginPrompt(string(seg)) {
		if err := t.setupShell(); err != nil {
			return err
		}
		return t.ensureRoot(conf)
	}

	// 发送账号（支持默认 root 或手动填写的任意账号）。
	userStart := t.bufLen()
	if err := t.writeString(conf.User + "\n"); err != nil {
		return err
	}
	seg, ok, err = t.waitFor(userStart, 8*time.Second, func(b []byte) bool {
		s := string(b)
		return containsPasswordPrompt(s) || looksLikeShellPrompt(s) || loginFailed(s)
	})
	if err != nil {
		return err
	}
	if loginFailed(string(seg)) {
		return fmt.Errorf("账号被拒绝：%s", tailText(seg, 160))
	}
	if containsPasswordPrompt(string(seg)) {
		// 密码允许为空：无密码设备会直接回车，服务端仍可进入 shell。
		passStart := t.bufLen()
		if err := t.writeString(conf.Password + "\n"); err != nil {
			return err
		}
		seg, _, err = t.waitFor(passStart, 8*time.Second, func(b []byte) bool {
			s := string(b)
			return loginFailed(s) || looksLikeShellPrompt(s)
		})
		if err != nil {
			return err
		}
		if loginFailed(string(seg)) {
			return fmt.Errorf("密码校验失败：%s", tailText(seg, 160))
		}
	} else if !looksLikeShellPrompt(string(seg)) {
		// 无密码 telnetd 可能直接进入 shell，也可能再次显示 login:。
		if containsLoginPrompt(string(seg)) {
			return fmt.Errorf("账号校验未通过：%s", tailText(seg, 160))
		}
		if !ok {
			return fmt.Errorf("等待密码提示或 shell 超时：%s", tailText(seg, 160))
		}
	}
	if err := t.setupShell(); err != nil {
		return err
	}
	return t.ensureRoot(conf)
}

// uidCheckScript 优先使用 id -u；若设备精简掉 id 命令或 -u 不受支持，
// 则用纯 shell 内建 read 读取 /proc/self/status 的 Uid 行，避免已经是 root 却误触发 su。
const uidCheckScript = `__zwrt_uid="$(id -u 2>/dev/null)"
case "$__zwrt_uid" in
  ''|*[!0-9]*)
    while read -r __zwrt_k __zwrt_v __zwrt_rest; do
      if [ "$__zwrt_k" = "Uid:" ]; then __zwrt_uid="$__zwrt_v"; break; fi
    done < /proc/self/status
    ;;
esac
echo "$__zwrt_uid"`

func currentUID(t *telnetDevice) (string, error) {
	out, _, err := t.runCmd(uidCheckScript, 6*time.Second)
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	last := ""
	for i := len(lines) - 1; i >= 0; i-- {
		v := strings.TrimSpace(lines[i])
		if v == "" {
			continue
		}
		if last == "" {
			last = v
		}
		// 某些原厂固件无法关闭 tty 回显，或 /proc/self/status 的内容被一并输出；
		// 因此优先接受独立的数字 UID，其次接受 "Uid: 0 ..." 这样的状态行，忽略其他噪声。
		if strings.Trim(v, "0123456789") == "" {
			return v, nil
		}
		fields := strings.Fields(v)
		if len(fields) >= 2 && strings.EqualFold(fields[0], "Uid:") && strings.Trim(fields[1], "0123456789") == "" {
			return fields[1], nil
		}
	}
	if last != "" {
		return "", fmt.Errorf("无法解析 UID 输出：%q", last)
	}
	return "", nil
}

// ensureRoot 适用于原厂固件只开放普通账号（如 admin）的机型。
// 登录后若当前不是 uid 0，会尝试 su - 的常见路径；若出现密码提示则使用登录密码，
// 提权成功后重新初始化 shell，确保后续安装器命令以 root 执行。
func (t *telnetDevice) ensureRoot(conf SSHConf) error {
	uid, uidErr := currentUID(t)
	if uidErr == nil && uid == "0" {
		return nil
	}

	// 当前普通用户 shell 的 PS1 已在 setupShell 中清空；给 su - 后的新登录 shell
	// 留一个可识别的默认提示符（若 /etc/profile 自行设置 PS1 则以其为准）。
	if _, _, err := t.runCmd("PS1='# '; export PS1", 5*time.Second); err != nil {
		return fmt.Errorf("准备 su - 提权环境失败：%w", err)
	}

	candidates := []string{"su -", "/bin/su -", "/usr/bin/su -", "/sbin/su -", "/usr/sbin/su -", "busybox su -"}
	var tried []string
	var lastErr error
	for _, cmd := range candidates {
		err := t.trySu(conf, cmd)
		if err == nil {
			return nil
		}
		lastErr = err
		tried = append(tried, cmd)
		if !strings.Contains(strings.ToLower(err.Error()), "not found") && !strings.Contains(strings.ToLower(err.Error()), "command not found") {
			return fmt.Errorf("%s 提权失败：%w", cmd, err)
		}
	}
	if uidErr != nil {
		return fmt.Errorf("当前用户权限判定失败（%v），且未找到可用 su 命令（已尝试：%s）：%v", uidErr, strings.Join(tried, "、"), lastErr)
	}
	return fmt.Errorf("当前 uid=%s，未找到可用 su 命令（已尝试：%s）；请确认设备上的 su 路径", uid, strings.Join(tried, "、"))
}

func (t *telnetDevice) trySu(conf SSHConf, suCmd string) error {
	start := t.bufLen()
	if err := t.writeString(suCmd + "\n"); err != nil {
		return err
	}
	seg, ok, err := t.waitFor(start, 8*time.Second, func(b []byte) bool {
		s := string(b)
		return suFailed(s) || containsPasswordPrompt(s) || looksLikeShellPrompt(s)
	})
	if err != nil {
		return fmt.Errorf("执行 %s 失败：%w", suCmd, err)
	}
	if suFailed(string(seg)) {
		return fmt.Errorf("%s", tailText(seg, 160))
	}
	if !ok {
		return fmt.Errorf("执行 %s 后未识别到密码提示或 root shell：%s", suCmd, tailText(seg, 160))
	}
	if containsPasswordPrompt(string(seg)) {
		passStart := t.bufLen()
		if err := t.writeString(conf.Password + "\n"); err != nil {
			return err
		}
		seg, ok, err = t.waitFor(passStart, 8*time.Second, func(b []byte) bool {
			s := string(b)
			return suFailed(s) || looksLikeShellPrompt(s)
		})
		if err != nil {
			return fmt.Errorf("提交 %s 密码失败：%w", suCmd, err)
		}
		if suFailed(string(seg)) {
			return fmt.Errorf("密码校验失败：%s", tailText(seg, 160))
		}
		if !ok {
			return fmt.Errorf("%s 密码提交后未进入 root shell：%s", suCmd, tailText(seg, 160))
		}
	}
	if err := t.setupShell(); err != nil {
		return fmt.Errorf("%s 提权后初始化 shell 失败：%w", suCmd, err)
	}
	uid, err := currentUID(t)
	if err != nil {
		return fmt.Errorf("%s 提权后检查 uid 失败：%w", suCmd, err)
	}
	if uid != "0" {
		return fmt.Errorf("%s 执行后仍未获得 root 权限（uid=%q）", suCmd, uid)
	}
	return nil
}

func suFailed(s string) bool {
	low := strings.ToLower(s)
	if strings.Contains(low, "not found") {
		return true
	}
	for _, needle := range []string{
		"su: incorrect password",
		"su: authentication failure",
		"authentication failure",
		"su: must be suid",
		"su: permission denied",
		"su: unknown user",
		"su: no such user",
		"su: command not found",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

func (t *telnetDevice) setupShell() error {
	// 关闭回显并清空提示符，便于后续命令帧稳定解析。
	// 原厂固件可能没有单独的 stty 命令，但 BusyBox 内置了 stty applet，需要兜底尝试。
	_, _, err := t.runCmd("stty -echo 2>/dev/null || busybox stty -echo 2>/dev/null || /bin/busybox stty -echo 2>/dev/null; export TERM=dumb; export PS1=''; export PS2=''; true", 10*time.Second)
	if err != nil {
		t.mu.Lock()
		tail := tailText(t.buf, 200)
		t.mu.Unlock()
		return fmt.Errorf("未能进入可用的 shell（%v）；最后输出：%s", err, tail)
	}
	return nil
}

func containsLoginPrompt(s string) bool {
	low := strings.ToLower(s)
	return strings.Contains(low, "login:") || strings.Contains(low, "username:") || strings.Contains(low, "user name:")
}

func containsPasswordPrompt(s string) bool {
	return strings.Contains(strings.ToLower(s), "password:")
}

func loginFailed(s string) bool {
	low := strings.ToLower(s)
	return strings.Contains(low, "login incorrect") ||
		strings.Contains(low, "authentication failed") ||
		strings.Contains(low, "login failed") ||
		strings.Contains(low, "invalid password") ||
		strings.Contains(low, "incorrect password") ||
		strings.Contains(low, "access denied")
}

func looksLikeShellPrompt(s string) bool {
	tail := strings.TrimRight(s, " \t\r\n")
	if tail == "" {
		return false
	}
	last := tail[len(tail)-1]
	return last == '#' || last == '$'
}

func tailText(b []byte, n int) string {
	s := normalizeTerminalOutput(string(b))
	if len(s) > n {
		s = s[len(s)-n:]
	}
	return strings.TrimSpace(s)
}

func randomToken() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return strconv.FormatInt(time.Now().UnixNano(), 16)
}

func normalizeTerminalOutput(s string) string {
	s = ansiSeqRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	// 去掉 telnet 终端常见的退格覆盖痕迹。
	s = stripBackspaces(s)
	return strings.Trim(s, "\n")
}

func stripBackspaces(s string) string {
	if !strings.ContainsRune(s, '\b') {
		return s
	}
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r == '\b' {
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			continue
		}
		out = append(out, r)
	}
	return string(out)
}

func (t *telnetDevice) execFramed(cmd string, timeout time.Duration, onLine func(string)) (string, int, error) {
	tok := randomToken()
	begMarker := "__ZWRT_" + tok + "_BEG__"
	endPrefix := "__ZWRT_" + tok + "_END_"
	parse := func(b []byte) (string, int, bool) {
		bi := bytes.Index(b, []byte(begMarker))
		if bi < 0 {
			return "", 0, false
		}
		after := b[bi+len(begMarker):]
		ei := bytes.Index(after, []byte(endPrefix))
		if ei < 0 {
			return "", 0, false
		}
		tail := after[ei+len(endPrefix):]
		ci := bytes.Index(tail, []byte("__"))
		if ci < 0 {
			return "", 0, false
		}
		rcStr := string(tail[:ci])
		if rcStr == "" || strings.Trim(rcStr, "0123456789") != "" {
			return "", 0, false
		}
		rc, err := strconv.Atoi(rcStr)
		if err != nil {
			return "", 0, false
		}
		return string(after[:ei]), rc, true
	}

	start := t.bufLen()
	var sb strings.Builder
	sb.WriteString("printf '\\137\\137ZWRT_" + tok + "_BEG\\137\\137\\n'\n")
	sb.WriteString("{\n")
	sb.WriteString(cmd)
	if !strings.HasSuffix(cmd, "\n") {
		sb.WriteString("\n")
	}
	sb.WriteString("}\n")
	sb.WriteString("__zwrt_rc=$?\n")
	sb.WriteString("printf '\\137\\137ZWRT_" + tok + "_END_%s\\137\\137\\n' \"$__zwrt_rc\"\n")
	if err := t.writeString(sb.String()); err != nil {
		return "", -1, err
	}

	seg, ok, err := t.waitFor(start, timeout, func(b []byte) bool {
		_, _, good := parse(b)
		return good
	})
	if err != nil {
		return normalizeTerminalOutput(string(seg)), -1, err
	}
	if !ok {
		return normalizeTerminalOutput(string(seg)), -1, fmt.Errorf("Telnet 命令执行超时（%s）：%s", timeout, shortCommand(cmd))
	}
	out, code, good := parse(seg)
	if !good {
		return "", -1, errors.New("Telnet 命令帧解析失败")
	}
	out = stripEchoedInput(normalizeTerminalOutput(out), sb.String())
	if onLine != nil {
		if out != "" {
			for _, line := range strings.Split(out, "\n") {
				onLine(line)
			}
		}
	}
	return out, code, nil
}

// stripEchoedInput 移除远程 tty 回显出来的命令输入行。
// 原厂 Telnet 环境可能缺少 stty（或 stty -echo 不生效），命令本身会混在输出里；
// 命令帧的标记使用转义字节生成，不会与回显的 printf 源码冲突，因此只需按整行匹配剔除。
func stripEchoedInput(out, sent string) string {
	echoed := make(map[string]bool)
	for _, line := range strings.Split(sent, "\n") {
		line = strings.TrimRight(line, "\r")
		if line != "" {
			echoed[line] = true
		}
	}
	if len(echoed) == 0 {
		return out
	}
	lines := strings.Split(out, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if echoed[line] {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if echoed[trimmed] {
			continue
		}
		// 首次 setupShell 前可能带有 "# " 或 "$ " 提示符前缀。
		if len(trimmed) > 2 && (strings.HasPrefix(trimmed, "# ") || strings.HasPrefix(trimmed, "$ ")) && echoed[trimmed[2:]] {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func shortCommand(cmd string) string {
	line := strings.TrimSpace(cmd)
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	if len(line) > 80 {
		line = line[:80] + "…"
	}
	return line
}

func (t *telnetDevice) runCmd(cmd string, timeout time.Duration) (string, int, error) {
	t.execMu.Lock()
	defer t.execMu.Unlock()
	return t.execFramed(cmd, timeout, nil)
}

func (t *telnetDevice) runStream(cmd string, timeout time.Duration, onLine func(string)) (string, int, error) {
	t.execMu.Lock()
	defer t.execMu.Unlock()
	return t.execFramed(cmd, timeout, onLine)
}

func (t *telnetDevice) hasBase64() bool {
	tok := randomToken()
	okMarker := "__ZWRT_" + tok + "_B64OK__"
	cmd := "if base64 </dev/null >/dev/null 2>&1 || busybox base64 </dev/null >/dev/null 2>&1; then\n" +
		"  printf '\\137\\137ZWRT_" + tok + "_B64OK\\137\\137\\n'\n" +
		"else\n" +
		"  printf '\\137\\137ZWRT_" + tok + "_B64NO\\137\\137\\n'\n" +
		"fi"
	out, code, err := t.runCmd(cmd, 10*time.Second)
	return err == nil && code == 0 && strings.Contains(out, okMarker)
}

func (t *telnetDevice) hasGzip() bool {
	tok := randomToken()
	okMarker := "__ZWRT_" + tok + "_GZOK__"
	cmd := "if gzip --help >/dev/null 2>&1 || busybox gzip --help >/dev/null 2>&1 || busybox gunzip --help >/dev/null 2>&1; then\n" +
		"  printf '\\137\\137ZWRT_" + tok + "_GZOK\\137\\137\\n'\n" +
		"else\n" +
		"  printf '\\137\\137ZWRT_" + tok + "_GZNO\\137\\137\\n'\n" +
		"fi"
	out, code, err := t.runCmd(cmd, 10*time.Second)
	return err == nil && code == 0 && strings.Contains(out, okMarker)
}

func (t *telnetDevice) uploadFile(remotePath string, data []byte, timeout time.Duration) error {
	if !t.hasBase64() {
		if t.hasGzip() {
			return t.uploadFileGzipScript(remotePath, data, timeout)
		}
		// 部分原厂固件既没有 base64，也没有 gzip/gunzip：
		// 直接把字节转成 POSIX printf 八进制命令逐行上传，不再依赖任何解码器。
		return t.uploadFileOctalScript(remotePath, data, timeout)
	}
	t.execMu.Lock()
	defer t.execMu.Unlock()
	return t.uploadFileBase64Locked(remotePath, data, timeout)
}

func (t *telnetDevice) writeUploadLine(line string) error {
	lineStart := t.bufLen()
	if err := t.writeString(line + "\n"); err != nil {
		return err
	}
	seg, ok, err := t.waitFor(lineStart, 15*time.Second, func(b []byte) bool {
		return bytes.IndexByte(b, '@') >= 0
	})
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("Telnet 上传等待远端确认超时：%s", tailText(seg, 160))
	}
	return nil
}

func (t *telnetDevice) uploadFileBase64Locked(remotePath string, data []byte, timeout time.Duration) error {
	tok := randomToken()
	readyMarker := "__ZWRT_" + tok + "_UPREADY__"
	rxMarker := "__ZWRT_" + tok + "_UPRX__"
	endLine := "__ZWRT_" + tok + "_UPEND__"
	b64Path := remotePath + ".b64"
	qRemote := shellQuote(remotePath)
	qB64 := shellQuote(b64Path)

	// 阶段 1：启动逐行接收循环。注意脚本必须在 done 处结束，
	// 后续 base64 数据不能和循环后的命令一起预发送，否则会被 while read 吃掉。
	var sb strings.Builder
	sb.WriteString("stty -echo 2>/dev/null\n")
	sb.WriteString("rm -f " + qB64 + "\n")
	sb.WriteString(": > " + qB64 + "\n")
	sb.WriteString("printf '\\137\\137ZWRT_" + tok + "_UPREADY\\137\\137\\n'\n")
	sb.WriteString("while IFS= read -r __zwrt_line; do\n")
	sb.WriteString("  if [ \"$__zwrt_line\" = \"" + endLine + "\" ]; then\n")
	sb.WriteString("    printf '\\137\\137ZWRT_" + tok + "_UPRX\\137\\137\\n'\n")
	sb.WriteString("    break\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  printf '%s\\n' \"$__zwrt_line\" >> " + qB64 + "\n")
	// 每写入一行回一个不在 base64 字母表中的 '@'，由发送端逐行等待确认，
	// 避免路由器 tty 输入缓冲较慢时大批量数据被丢字节（回显开启时更明显）。
	sb.WriteString("  printf '@'\n")
	sb.WriteString("done\n")

	start := t.bufLen()
	if err := t.writeString(sb.String()); err != nil {
		return err
	}
	seg, ok, err := t.waitFor(start, 15*time.Second, func(b []byte) bool {
		return bytes.Contains(b, []byte(readyMarker))
	})
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("Telnet 上传初始化超时：%s", tailText(seg, 160))
	}

	// 阶段 2：发送 base64 数据（512 字符一行，逐行等待远端落盘确认）。
	encoded := base64.StdEncoding.EncodeToString(data)
	const lineWidth = 512
	for i := 0; i < len(encoded); i += lineWidth {
		end := i + lineWidth
		if end > len(encoded) {
			end = len(encoded)
		}
		if err := t.writeUploadLine(encoded[i:end]); err != nil {
			return err
		}
	}

	// 阶段 3：等待远端逐行落盘完成。
	rxStart := t.bufLen()
	if err := t.writeString(endLine + "\n"); err != nil {
		return err
	}
	seg, ok, err = t.waitFor(rxStart, timeout, func(b []byte) bool {
		return bytes.Contains(b, []byte(rxMarker))
	})
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("Telnet 上传超时（%d 字节）：%s", len(data), tailText(seg, 160))
	}

	// 阶段 4：base64 解码到目标路径并校验字节数。
	// 结果标记通过转义字节输出，避免 tty 回显命令源码时误命中成功标记。
	okMarker := "__ZWRT_" + tok + "_UPLOAD_OK__"
	sizeErrMarker := "__ZWRT_" + tok + "_UPLOAD_SIZE_ERR__"
	decodeErrMarker := "__ZWRT_" + tok + "_UPLOAD_DECODE_ERR__"
	decodeCmd := "if (base64 -d < " + qB64 + " > " + qRemote + " 2>/dev/null) || (busybox base64 -d < " + qB64 + " > " + qRemote + " 2>/dev/null); then\n" +
		"  rm -f " + qB64 + "\n" +
		"  chmod 755 " + qRemote + "\n" +
		"  __zwrt_sz=$(wc -c < " + qRemote + " 2>/dev/null | tr -d ' ')\n" +
		"  if [ \"$__zwrt_sz\" = \"" + strconv.Itoa(len(data)) + "\" ]; then\n" +
		"    printf '\\137\\137ZWRT_" + tok + "_UPLOAD_OK\\137\\137\\n'\n" +
		"  else\n" +
		"    printf '\\137\\137ZWRT_" + tok + "_UPLOAD_SIZE_ERR\\137\\137 got=%s want=" + strconv.Itoa(len(data)) + "\\n' \"$__zwrt_sz\"\n" +
		"  fi\n" +
		"else\n" +
		"  rm -f " + qB64 + "\n" +
		"  printf '\\137\\137ZWRT_" + tok + "_UPLOAD_DECODE_ERR\\137\\137\\n'\n" +
		"fi\n"
	decOut, decCode, err := t.execFramed(decodeCmd, timeout, nil)
	if err != nil {
		return fmt.Errorf("Telnet 解码安装器失败：%w", err)
	}
	if strings.Contains(decOut, sizeErrMarker) {
		return fmt.Errorf("Telnet 上传字节数校验失败：%s", strings.TrimSpace(decOut))
	}
	if strings.Contains(decOut, decodeErrMarker) {
		return fmt.Errorf("Telnet base64 解码失败：%s", strings.TrimSpace(decOut))
	}
	if decCode != 0 || !strings.Contains(decOut, okMarker) {
		return fmt.Errorf("Telnet 解码安装器失败（exit=%d）：%s", decCode, strings.TrimSpace(decOut))
	}
	return nil
}

// uploadFileOctalScript 用于既无 base64 又无 gzip/gunzip 的原厂固件：
// 在远端启动逐行 read 循环，每行十六进制样式之外的纯 POSIX printf %b
// 八进制负载由循环内建 printf 直接追加到目标文件；循环内不回显交互提示符，
// 以 '@' 作逐行确认，避免 root@host 提示符里的 '@' 造成假确认。
func (t *telnetDevice) uploadFileOctalScript(remotePath string, data []byte, timeout time.Duration) error {
	t.execMu.Lock()
	defer t.execMu.Unlock()

	tok := randomToken()
	readyMarker := "__ZWRT_" + tok + "_UPREADY__"
	rxMarker := "__ZWRT_" + tok + "_UPRX__"
	endLine := "__ZWRT_" + tok + "_UPEND__"
	qRemote := shellQuote(remotePath)

	var sb strings.Builder
	sb.WriteString("stty -echo 2>/dev/null\n")
	sb.WriteString("rm -f " + qRemote + "\n")
	sb.WriteString(": > " + qRemote + "\n")
	sb.WriteString("printf '\\137\\137ZWRT_" + tok + "_UPREADY\\137\\137\\n'\n")
	sb.WriteString("while IFS= read -r __zwrt_line; do\n")
	sb.WriteString("  if [ \"$__zwrt_line\" = \"" + endLine + "\" ]; then\n")
	sb.WriteString("    printf '\\137\\137ZWRT_" + tok + "_UPRX\\137\\137\\n'\n")
	sb.WriteString("    break\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  printf '%b' \"$__zwrt_line\" >> " + qRemote + "\n")
	sb.WriteString("  printf '@'\n")
	sb.WriteString("done\n")

	start := t.bufLen()
	if err := t.writeString(sb.String()); err != nil {
		return err
	}
	seg, ok, err := t.waitFor(start, 15*time.Second, func(b []byte) bool {
		return bytes.Contains(b, []byte(readyMarker))
	})
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("Telnet 原始字节上传初始化超时：%s", tailText(seg, 160))
	}

	const chunkBytes = 384
	for i := 0; i < len(data); i += chunkBytes {
		end := i + chunkBytes
		if end > len(data) {
			end = len(data)
		}
		var line strings.Builder
		for _, b := range data[i:end] {
			fmt.Fprintf(&line, "\\0%03o", b)
		}
		if err := t.writeUploadLine(line.String()); err != nil {
			return fmt.Errorf("Telnet 原始字节上传在第 %d/%d 字节失败：%w", i, len(data), err)
		}
	}

	rxStart := t.bufLen()
	if err := t.writeString(endLine + "\n"); err != nil {
		return err
	}
	seg, ok, err = t.waitFor(rxStart, timeout, func(b []byte) bool {
		return bytes.Contains(b, []byte(rxMarker))
	})
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("Telnet 原始字节上传结束确认超时（%d 字节）：%s", len(data), tailText(seg, 160))
	}

	okMarker := "__ZWRT_" + tok + "_UPLOAD_OK__"
	sizeErrMarker := "__ZWRT_" + tok + "_UPLOAD_SIZE_ERR__"
	verifyCmd := "chmod 755 " + qRemote + "\n" +
		"__zwrt_sz=$(wc -c < " + qRemote + " 2>/dev/null | tr -d ' ')\n" +
		"if [ \"$__zwrt_sz\" = \"" + strconv.Itoa(len(data)) + "\" ]; then\n" +
		"  printf '\\137\\137ZWRT_" + tok + "_UPLOAD_OK\\137\\137\\n'\n" +
		"else\n" +
		"  printf '\\137\\137ZWRT_" + tok + "_UPLOAD_SIZE_ERR\\137\\137 got=%s want=" + strconv.Itoa(len(data)) + "\\n' \"$__zwrt_sz\"\n" +
		"fi\n"
	out, code, err := t.execFramed(verifyCmd, timeout, nil)
	if err != nil {
		return fmt.Errorf("Telnet 原始字节上传校验失败：%w", err)
	}
	if strings.Contains(out, sizeErrMarker) {
		return fmt.Errorf("Telnet 原始字节上传字节数不一致：%s", strings.TrimSpace(out))
	}
	if code != 0 || !strings.Contains(out, okMarker) {
		return fmt.Errorf("Telnet 原始字节上传失败（exit=%d）：%s", code, strings.TrimSpace(out))
	}
	return nil
}

// uploadFileGzipScript 用于 BusyBox 未启用 base64（如 ZWRT 默认配置）的设备：
// 把 gzip 压缩后的数据转成 POSIX shell printf 八进制转义脚本，逐行流控上传后
// 用 sh 执行脚本还原 .gz，再用内置 gzip 解压为安装器并校验字节数。
func (t *telnetDevice) uploadFileGzipScript(remotePath string, data []byte, timeout time.Duration) error {
	var gzBuf bytes.Buffer
	zw := gzip.NewWriter(&gzBuf)
	if _, err := zw.Write(data); err != nil {
		return fmt.Errorf("压缩安装器失败：%w", err)
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("压缩安装器失败：%w", err)
	}
	payload := gzBuf.Bytes()

	t.execMu.Lock()
	defer t.execMu.Unlock()

	tok := randomToken()
	readyMarker := "__ZWRT_" + tok + "_UPREADY__"
	rxMarker := "__ZWRT_" + tok + "_UPRX__"
	endLine := "__ZWRT_" + tok + "_UPEND__"
	scriptPath := remotePath + ".gen.sh"
	gzPath := remotePath + ".gz"
	qRemote := shellQuote(remotePath)
	qScript := shellQuote(scriptPath)
	qGz := shellQuote(gzPath)

	var sb strings.Builder
	sb.WriteString("stty -echo 2>/dev/null\n")
	sb.WriteString("rm -f " + qScript + " " + qGz + "\n")
	sb.WriteString(": > " + qScript + "\n")
	sb.WriteString("printf '\\137\\137ZWRT_" + tok + "_UPREADY\\137\\137\\n'\n")
	sb.WriteString("while IFS= read -r __zwrt_line; do\n")
	sb.WriteString("  if [ \"$__zwrt_line\" = \"" + endLine + "\" ]; then\n")
	sb.WriteString("    printf '\\137\\137ZWRT_" + tok + "_UPRX\\137\\137\\n'\n")
	sb.WriteString("    break\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  printf '%s\\n' \"$__zwrt_line\" >> " + qScript + "\n")
	sb.WriteString("  printf '@'\n")
	sb.WriteString("done\n")

	start := t.bufLen()
	if err := t.writeString(sb.String()); err != nil {
		return err
	}
	seg, ok, err := t.waitFor(start, 15*time.Second, func(b []byte) bool {
		return bytes.Contains(b, []byte(readyMarker))
	})
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("Telnet 上传初始化超时：%s", tailText(seg, 160))
	}

	const chunkBytes = 256
	for i := 0; i < len(payload); i += chunkBytes {
		end := i + chunkBytes
		if end > len(payload) {
			end = len(payload)
		}
		var line strings.Builder
		line.WriteString("printf '%b' '")
		for _, b := range payload[i:end] {
			fmt.Fprintf(&line, "\\0%03o", b)
		}
		line.WriteString("' >> ")
		line.WriteString(qGz)
		if err := t.writeUploadLine(line.String()); err != nil {
			return err
		}
	}

	rxStart := t.bufLen()
	if err := t.writeString(endLine + "\n"); err != nil {
		return err
	}
	seg, ok, err = t.waitFor(rxStart, timeout, func(b []byte) bool {
		return bytes.Contains(b, []byte(rxMarker))
	})
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("Telnet 上传超时（%d 字节压缩数据）：%s", len(payload), tailText(seg, 160))
	}

	okMarker := "__ZWRT_" + tok + "_UPLOAD_OK__"
	sizeErrMarker := "__ZWRT_" + tok + "_UPLOAD_SIZE_ERR__"
	decodeErrMarker := "__ZWRT_" + tok + "_UPLOAD_DECODE_ERR__"
	decodeCmd := "if sh " + qScript + " 2>/dev/null && { gzip -dc < " + qGz + " > " + qRemote + " 2>/dev/null || busybox gzip -dc < " + qGz + " > " + qRemote + " 2>/dev/null || busybox gunzip -c < " + qGz + " > " + qRemote + " 2>/dev/null; }; then\n" +
		"  rm -f " + qScript + " " + qGz + "\n" +
		"  chmod 755 " + qRemote + "\n" +
		"  __zwrt_sz=$(wc -c < " + qRemote + " 2>/dev/null | tr -d ' ')\n" +
		"  if [ \"$__zwrt_sz\" = \"" + strconv.Itoa(len(data)) + "\" ]; then\n" +
		"    printf '\\137\\137ZWRT_" + tok + "_UPLOAD_OK\\137\\137\\n'\n" +
		"  else\n" +
		"    printf '\\137\\137ZWRT_" + tok + "_UPLOAD_SIZE_ERR\\137\\137 got=%s want=" + strconv.Itoa(len(data)) + "\\n' \"$__zwrt_sz\"\n" +
		"  fi\n" +
		"else\n" +
		"  rm -f " + qScript + " " + qGz + "\n" +
		"  printf '\\137\\137ZWRT_" + tok + "_UPLOAD_DECODE_ERR\\137\\137\\n'\n" +
		"fi\n"
	decOut, decCode, err := t.execFramed(decodeCmd, timeout, nil)
	if err != nil {
		return fmt.Errorf("Telnet 解压安装器失败：%w", err)
	}
	if strings.Contains(decOut, sizeErrMarker) {
		return fmt.Errorf("Telnet 上传字节数校验失败：%s", strings.TrimSpace(decOut))
	}
	if strings.Contains(decOut, decodeErrMarker) {
		return fmt.Errorf("Telnet gzip 解压失败（设备缺少 base64/gzip 或脚本执行失败）：%s", strings.TrimSpace(decOut))
	}
	if decCode != 0 || !strings.Contains(decOut, okMarker) {
		return fmt.Errorf("Telnet 解压安装器失败（exit=%d）：%s", decCode, strings.TrimSpace(decOut))
	}
	return nil
}

func (t *telnetDevice) downloadFile(remotePath string, timeout time.Duration) ([]byte, error) {
	out, code, err := t.runCmd("base64 "+shellQuote(remotePath), timeout)
	if err != nil {
		return nil, fmt.Errorf("下载备份失败：%w", err)
	}
	if code != 0 {
		return nil, fmt.Errorf("下载备份失败（base64 exit=%d）：%s", code, strings.TrimSpace(out))
	}
	cleaned := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		}
		return r
	}, out)
	data, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil, fmt.Errorf("备份 base64 解码失败：%w", err)
	}
	return data, nil
}

func (t *telnetDevice) close() error {
	var err error
	t.closeOnce.Do(func() {
		err = t.conn.Close()
	})
	return err
}
