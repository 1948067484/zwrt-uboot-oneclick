package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

type SSHConf struct {
	Host     string
	Port     string
	User     string
	Password string
}

func dialSSH(c SSHConf) (*ssh.Client, error) {
	auths := []ssh.AuthMethod{}
	if c.Password != "" {
		auths = append(auths, ssh.Password(c.Password))
	} else {
		auths = append(auths, ssh.Password(""))
	}
	auths = append(auths, ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
		ans := make([]string, len(questions))
		for i := range questions {
			ans[i] = c.Password
		}
		return ans, nil
	}))
	cfg := &ssh.ClientConfig{
		User:            c.User,
		Auth:            auths,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         10 * time.Second,
		HostKeyAlgorithms: []string{
			"ssh-ed25519",
			"ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521",
			"rsa-sha2-512", "rsa-sha2-256", "ssh-rsa",
		},
		Config: ssh.Config{
			KeyExchanges: []string{
				"curve25519-sha256", "curve25519-sha256@libssh.org",
				"ecdh-sha2-nistp256", "ecdh-sha2-nistp384", "ecdh-sha2-nistp521",
				"diffie-hellman-group-exchange-sha256",
				"diffie-hellman-group14-sha256",
				"diffie-hellman-group14-sha1",
				"diffie-hellman-group1-sha1",
			},
			Ciphers: []string{
				"chacha20-poly1305@openssh.com",
				"aes128-ctr", "aes192-ctr", "aes256-ctr",
				"aes128-cbc", "3des-cbc",
			},
		},
	}
	addr := net.JoinHostPort(c.Host, c.Port)
	client, err := ssh.Dial("tcp", addr, cfg)
	if err != nil {
		return nil, fmt.Errorf("SSH 连接 %s 失败：%w", addr, err)
	}
	return client, nil
}

// sshDevice 将 *ssh.Client 适配为统一的 deviceClient。
type sshDevice struct {
	client *ssh.Client
}

func newSSHDevice(c *ssh.Client) *sshDevice {
	return &sshDevice{client: c}
}

func (d *sshDevice) runCmd(cmd string, timeout time.Duration) (string, int, error) {
	return runCmd(d.client, cmd, timeout)
}

func (d *sshDevice) runStream(cmd string, timeout time.Duration, onLine func(string)) (string, int, error) {
	return runStream(d.client, cmd, timeout, onLine)
}

func (d *sshDevice) uploadFile(remotePath string, data []byte, timeout time.Duration) error {
	return uploadFileSSH(d.client, remotePath, data, timeout)
}

func (d *sshDevice) downloadFile(remotePath string, timeout time.Duration) ([]byte, error) {
	out, stderr, err := runBinaryCmd(d.client, "cat "+shellQuote(remotePath), timeout)
	if err != nil {
		return nil, fmt.Errorf("下载备份失败：%w；%s", err, strings.TrimSpace(stderr))
	}
	return out, nil
}

func (d *sshDevice) close() error {
	return d.client.Close()
}

func runCmd(c *ssh.Client, cmd string, timeout time.Duration) (string, int, error) {
	sess, err := c.NewSession()
	if err != nil {
		return "", -1, err
	}
	defer sess.Close()
	var buf bytes.Buffer
	sess.Stdout = &buf
	sess.Stderr = &buf
	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case err := <-done:
		if err == nil {
			return buf.String(), 0, nil
		}
		var ee *ssh.ExitError
		if errors.As(err, &ee) {
			return buf.String(), ee.ExitStatus(), nil
		}
		return buf.String(), -1, err
	case <-time.After(timeout):
		_ = sess.Close()
		return buf.String(), -1, fmt.Errorf("命令执行超时（%s）：%s", timeout, cmd)
	}
}

func runBinaryCmd(c *ssh.Client, cmd string, timeout time.Duration) ([]byte, string, error) {
	sess, err := c.NewSession()
	if err != nil {
		return nil, "", err
	}
	defer sess.Close()
	var out bytes.Buffer
	var errBuf bytes.Buffer
	sess.Stdout = &out
	sess.Stderr = &errBuf
	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case err := <-done:
		if err != nil {
			return out.Bytes(), errBuf.String(), err
		}
		return out.Bytes(), errBuf.String(), nil
	case <-time.After(timeout):
		_ = sess.Close()
		return out.Bytes(), errBuf.String(), fmt.Errorf("命令执行超时（%s）", timeout)
	}
}

type lineWriter struct {
	mu   sync.Mutex
	rest bytes.Buffer
	all  bytes.Buffer
	cb   func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.all.Write(p)
	w.rest.Write(p)
	for {
		b := w.rest.Bytes()
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(b[:i]), "\r")
		w.rest.Next(i + 1)
		if w.cb != nil {
			w.cb(line)
		}
	}
	return len(p), nil
}

func (w *lineWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.rest.Len() > 0 {
		line := strings.TrimRight(w.rest.String(), "\r")
		w.rest.Reset()
		if w.cb != nil && line != "" {
			w.cb(line)
		}
	}
}

func (w *lineWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.all.String()
}

func runStream(c *ssh.Client, cmd string, timeout time.Duration, onLine func(string)) (string, int, error) {
	sess, err := c.NewSession()
	if err != nil {
		return "", -1, err
	}
	defer sess.Close()
	lw := &lineWriter{cb: onLine}
	sess.Stdout = lw
	sess.Stderr = lw
	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case err := <-done:
		lw.Flush()
		if err == nil {
			return lw.String(), 0, nil
		}
		var ee *ssh.ExitError
		if errors.As(err, &ee) {
			return lw.String(), ee.ExitStatus(), nil
		}
		return lw.String(), -1, err
	case <-time.After(timeout):
		_ = sess.Close()
		lw.Flush()
		return lw.String(), -1, fmt.Errorf("命令执行超时（%s）", timeout)
	}
}

func uploadFileSSH(c *ssh.Client, remotePath string, data []byte, timeout time.Duration) error {
	sess, err := c.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	sess.Stdin = bytes.NewReader(data)
	var buf bytes.Buffer
	sess.Stdout = &buf
	sess.Stderr = &buf
	done := make(chan error, 1)
	go func() { done <- sess.Run("cat > '" + remotePath + "'") }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("上传失败：%w；%s", err, strings.TrimSpace(buf.String()))
		}
		return nil
	case <-time.After(timeout):
		_ = sess.Close()
		return fmt.Errorf("上传超时（%s）", timeout)
	}
}

func fetchProbe(c deviceClient, logf func(string, ...interface{})) (*DeviceProbe, error) {
	p := &DeviceProbe{}
	cmdAndLog := func(label, cmd string, timeout time.Duration) string {
		out, _, err := c.runCmd(cmd, timeout)
		if err != nil {
			logf("读取 %s 失败：%v", label, err)
			return ""
		}
		return out
	}
	rawCompat := cmdAndLog("device-tree compatible", "cat /proc/device-tree/compatible 2>/dev/null || cat /sys/firmware/devicetree/base/compatible 2>/dev/null", 15*time.Second)
	p.Compat = splitNulNewline(rawCompat)
	p.CompatRaw = stripNUL(rawCompat)
	p.DTModel = cleanDeviceText(cmdAndLog("device-tree model", "cat /proc/device-tree/model 2>/dev/null || cat /sys/firmware/devicetree/base/model 2>/dev/null", 15*time.Second))
	p.SysModel = cleanDeviceText(cmdAndLog("/tmp/sysinfo/model", "cat /tmp/sysinfo/model 2>/dev/null", 15*time.Second))
	p.SysBoardName = cleanDeviceText(cmdAndLog("/tmp/sysinfo/board_name", "cat /tmp/sysinfo/board_name 2>/dev/null", 15*time.Second))
	p.OpenWrtRelease = cleanDeviceText(cmdWithRetry(c, logf, "读取 /etc/openwrt_release", "cat /etc/openwrt_release 2>/dev/null", 15*time.Second, 3))
	p.OSRelease = cleanDeviceText(cmdWithRetry(c, logf, "读取 /etc/os-release", "cat /etc/os-release 2>/dev/null || cat /usr/lib/os-release 2>/dev/null", 15*time.Second, 3))
	p.ProcMTD = stripNUL(cmdAndLog("/proc/mtd", "cat /proc/mtd 2>/dev/null", 15*time.Second))
	p.Arch = fetchArchitecture(c, logf)

	ubus := cmdAndLog("ubus system board", "ubus call system board 2>/dev/null", 15*time.Second)
	if strings.TrimSpace(ubus) != "" {
		var obj map[string]interface{}
		if json.Unmarshal([]byte(ubus), &obj) == nil {
			if s, ok := obj["board_name"].(string); ok {
				p.UbusBoard = cleanDeviceText(s)
			}
			if s, ok := obj["model"].(string); ok {
				p.UbusModel = cleanDeviceText(s)
			}
			if arr, ok := obj["compatible"].([]interface{}); ok {
				for _, v := range arr {
					if s, ok := v.(string); ok {
						p.UbusCompatible = append(p.UbusCompatible, cleanDeviceText(s))
					}
				}
			}
		}
	}
	return p, nil
}

// cmdWithRetry 对偶尔被 SSH 服务返回空输出的读取命令做有限重试。
func cmdWithRetry(c deviceClient, logf func(string, ...interface{}), label, cmd string, timeout time.Duration, attempts int) string {
	for i := 0; i < attempts; i++ {
		out, _, err := c.runCmd(cmd, timeout)
		if err != nil {
			logf("读取 %s 失败：%v", label, err)
		} else if cleanDeviceText(out) != "" {
			return out
		}
		if i+1 < attempts {
			time.Sleep(150 * time.Millisecond)
		}
	}
	return ""
}

// fetchArchitecture 读取 CPU 架构。部分 ZTE 原厂固件的 SSH 服务偶发返回空的
// uname -m 输出（同一设备重试即恢复），这里做多次重试，并用 /bin/uname、BusyBox
// uname 以及完整 uname -a 作为兜底，避免把偶发空输出误判成不支持的原厂固件。
func fetchArchitecture(c deviceClient, logf func(string, ...interface{})) string {
	commands := []string{
		"uname -m 2>/dev/null",
		"/bin/uname -m 2>/dev/null",
		"busybox uname -m 2>/dev/null",
		"uname -a 2>/dev/null",
	}
	for attempt := 0; attempt < 3; attempt++ {
		for _, cmd := range commands {
			out, _, err := c.runCmd(cmd, 10*time.Second)
			if err != nil {
				logf("读取 uname -m 失败，重试中：%v", err)
				continue
			}
			if arch := normalizeArchOutput(out); arch != "" {
				return arch
			}
		}
		// 部分 ZTE 原厂固件的 uname applet 会返回空输出（uname -m / uname -a 均无效），
		// 改读 /proc/cpuinfo；ARM64 常见 "CPU architecture: 8" 或 "AArch64"。
		if out, _, err := c.runCmd("cat /proc/cpuinfo 2>/dev/null", 10*time.Second); err == nil {
			if arch := normalizeCpuInfoArch(out); arch != "" {
				logf("uname 无输出，已从 /proc/cpuinfo 识别 CPU 架构：%s", arch)
				return arch
			}
		}
		// 最后兜底：直接读取 ELF 头的 e_machine 字段，不依赖任何 uname / procfs。
		for _, cmd := range []string{
			"od -An -tx1 -N 20 /bin/busybox 2>/dev/null",
			"busybox od -An -tx1 -N 20 /bin/busybox 2>/dev/null",
			"od -An -tx1 -N 20 /bin/sh 2>/dev/null",
		} {
			if out, _, err := c.runCmd(cmd, 10*time.Second); err == nil {
				if arch := archFromELFHeaderHex(out); arch != "" {
					logf("uname 无输出，已从 ELF 头识别 CPU 架构：%s", arch)
					return arch
				}
			}
		}
		if attempt < 2 {
			time.Sleep(200 * time.Millisecond)
		}
	}
	return ""
}

var cpuArchLineRe = regexp.MustCompile(`(?mi)^\s*cpu architecture\s*:\s*([0-9]+)\s*$`)

func normalizeCpuInfoArch(out string) string {
	s := cleanDeviceText(out)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	switch {
	case strings.Contains(low, "aarch64"), strings.Contains(low, "arm64"), strings.Contains(low, "armv8"):
		return "aarch64"
	case strings.Contains(low, "armv7"):
		return "armv7l"
	case strings.Contains(low, "armv6"):
		return "armv6l"
	case strings.Contains(low, "x86_64"), strings.Contains(low, "amd64"):
		return "x86_64"
	case strings.Contains(low, "riscv64"):
		return "riscv64"
	}
	if m := cpuArchLineRe.FindStringSubmatch(s); len(m) == 2 {
		switch m[1] {
		case "8":
			return "aarch64"
		case "7":
			return "armv7l"
		case "6":
			return "armv6l"
		}
	}
	return ""
}

// archFromELFHeaderHex 解析 `od -An -tx1 -N 20` 的前 20 字节 ELF 头。
// 原厂固件可能没有可用的 uname，但 /bin/busybox 必然是目标架构的 ELF。
func archFromELFHeaderHex(out string) string {
	fields := strings.Fields(cleanDeviceText(out))
	if len(fields) < 20 {
		return ""
	}
	raw := make([]byte, 20)
	for i := 0; i < 20; i++ {
		if len(fields[i]) != 2 {
			return ""
		}
		v, err := strconv.ParseUint(fields[i], 16, 8)
		if err != nil {
			return ""
		}
		raw[i] = byte(v)
	}
	if raw[0] != 0x7f || raw[1] != 'E' || raw[2] != 'L' || raw[3] != 'F' {
		return ""
	}
	var machine uint16
	switch raw[5] {
	case 1: // little endian
		machine = uint16(raw[18]) | uint16(raw[19])<<8
	case 2: // big endian
		machine = uint16(raw[18])<<8 | uint16(raw[19])
	default:
		return ""
	}
	switch machine {
	case 183: // EM_AARCH64
		return "aarch64"
	case 40: // EM_ARM
		return "arm"
	case 62: // EM_X86_64
		return "x86_64"
	case 3: // EM_386
		return "i386"
	case 243: // EM_RISCV
		return "riscv64"
	case 8: // EM_MIPS
		return "mips"
	}
	return ""
}

func normalizeArchOutput(out string) string {
	s := cleanDeviceText(out)
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if last == "" {
		return ""
	}
	low := strings.ToLower(last)
	for _, arch := range []string{"aarch64", "arm64", "x86_64", "i686", "i386", "riscv64", "armv7l", "armv6l", "arm", "mips64el", "mips64", "mipsel", "mips"} {
		if strings.Contains(low, arch) {
			return arch
		}
	}
	// uname -m 的正常输出本身就是一个短架构名（例如 arm64）；完整 uname -a 无法识别
	// 架构关键字时不返回整行，防止把无关文本当成可用的架构结果。
	if !strings.ContainsAny(last, " \t:") {
		return last
	}
	return ""
}

func detectDevice(c deviceClient, logf func(string, ...interface{})) (*Detection, error) {
	return detectDeviceWithCustom(c, logf, false)
}

func detectDeviceWithCustom(c deviceClient, logf func(string, ...interface{}), allowCustom bool) (*Detection, error) {
	p, err := fetchProbe(c, logf)
	if err != nil {
		return nil, err
	}
	det, err := MatchBoard(*p)
	if err != nil {
		if allowCustom && (strings.Contains(err.Error(), "未匹配") || strings.Contains(err.Error(), "歧义")) {
			custom, cerr := customDetection(p)
			if cerr != nil {
				return nil, fmt.Errorf("%v\n\n%v", err, cerr)
			}
			if verr := ValidateDetection(custom); verr != nil {
				return nil, verr
			}
			return custom, nil
		}
		return nil, err
	}
	if err := ValidateDetection(det); err != nil {
		return nil, err
	}
	if err := validateInstallerSelectionForBoard(det.Board.Slug); err != nil {
		return nil, err
	}
	return det, nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

var backupPathRe = regexp.MustCompile(`(?:->|Backup[^/]*?)\s*(/tmp/zwrt-boot-backup-[^\s,;]+)`)

func remoteInstallerPath(slug string) string {
	return "/tmp/zwrt-uboot-install-" + slug
}

func uploadAndVerifyInstaller(c deviceClient, slug string, logf func(string, ...interface{})) ([]byte, string, error) {
	data, err := installerBytesForSlug(slug)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(data)
	wantHash := hex.EncodeToString(sum[:])
	remote := remoteInstallerPath(slug)
	logf("上传安装器：%s（%d 字节）-> %s", installerSourceLabel(slug), len(data), remote)
	if t, ok := c.(*telnetDevice); ok {
		t.transferLog = logf
		if err := t.uploadFile(remote, data, 45*time.Second); err != nil {
			return nil, "", err
		}
		// transfer() already re-read the final file using a tested SHA256 utility.
		if _, rc, e := c.runCmd("chmod 755 "+shellQuote(remote), 10*time.Second); e != nil || rc != 0 {
			return nil, "", fmt.Errorf("设置安装器权限失败（rc=%d）：%v", rc, e)
		}
		logf("远端安装器 SHA256 校验通过：%s", wantHash)
		return data, wantHash, nil
	}
	if err := c.uploadFile(remote, data, 45*time.Second); err != nil {
		return nil, "", err
	}
	out, _, err := c.runCmd("chmod 755 "+shellQuote(remote)+" && sha256sum "+shellQuote(remote)+" 2>/dev/null | awk '{print $1}'", 20*time.Second)
	if err != nil {
		return nil, "", err
	}
	got := strings.TrimSpace(out)
	if got != "" {
		if !strings.EqualFold(got, wantHash) {
			return nil, "", fmt.Errorf("远端安装器 SHA256 不一致：got=%s want=%s", got, wantHash)
		}
		logf("远端安装器 SHA256 校验通过：%s", wantHash)
	} else {
		szOut, _, _ := c.runCmd("wc -c < "+shellQuote(remote)+" 2>/dev/null | tr -d ' '", 15*time.Second)
		if strings.TrimSpace(szOut) != fmt.Sprintf("%d", len(data)) {
			return nil, "", fmt.Errorf("远端安装器大小校验失败：got=%q want=%d", strings.TrimSpace(szOut), len(data))
		}
		logf("远端无 sha256sum，已通过字节数校验：%d 字节", len(data))
	}
	return data, wantHash, nil
}

func ensureMtdRW(c deviceClient, logf func(string, ...interface{})) (bool, string) {
	script := `PARAM=/sys/module/mtd_rw/parameters/i_want_a_brick
if [ "$(cat $PARAM 2>/dev/null)" != "Y" ]; then
  for m in /lib/modules/$(uname -r)/mtd-rw.ko /tmp/mtd-rw.ko mtd-rw.ko; do
    if [ -f "$m" ]; then
      insmod "$m" i_want_a_brick=1 2>&1
      [ "$(cat $PARAM 2>/dev/null)" = "Y" ] && break
    fi
  done
fi
if [ "$(cat $PARAM 2>/dev/null)" != "Y" ]; then
  for m in $(find /lib/modules -name 'mtd-rw.ko*' 2>/dev/null); do
    insmod "$m" i_want_a_brick=1 2>&1
    [ "$(cat $PARAM 2>/dev/null)" = "Y" ] && break
  done
fi
printf 'I_WANT_A_BRICK='; cat $PARAM 2>/dev/null || echo MISSING`
	out, _, err := c.runCmd(script, 30*time.Second)
	if err != nil {
		logf("加载 mtd-rw 失败：%v", err)
		return false, out
	}
	out = strings.TrimSpace(out)
	logf("%s", out)
	return strings.Contains(out, "I_WANT_A_BRICK=Y") || strings.Contains(out, "I_WANT_A_BRICK=1"), out
}

// ensureMtdRWWithLocalUpload 优先加载设备自带模块；若失败，自动上传 EXE 同目录的
// mtd-rw.ko（如存在）或工具箱内置的 7.3.10 模块。
func ensureMtdRWWithLocalUpload(c deviceClient, logf func(string, ...interface{})) (bool, string) {
	ok, out := ensureMtdRW(c, logf)
	if ok {
		return ok, out
	}
	data, source := chooseMtdRW(c, logf)
	if len(data) == 0 {
		return ok, out
	}
	sum := sha256.Sum256(data)
	logf("设备上未找到可用 mtd-rw.ko，上传%s mtd-rw.ko 到 /tmp/mtd-rw.ko（%d 字节，SHA256=%s）…", source, len(data), hex.EncodeToString(sum[:]))
	if err := c.uploadFile("/tmp/mtd-rw.ko", data, 45*time.Second); err != nil {
		logf("上传 mtd-rw.ko 失败：%v", err)
		return ok, out
	}
	return ensureMtdRW(c, logf)
}

func parseBackupPath(output string) string {
	m := backupPathRe.FindStringSubmatch(output)
	if len(m) >= 2 {
		return m[1]
	}
	return ""
}

func downloadBackupToPC(c deviceClient, det *Detection, flashOutput string, logf func(string, ...interface{})) (string, error) {
	path := parseBackupPath(flashOutput)
	if path == "" {
		out, _, _ := c.runCmd("ls -1t /tmp/zwrt-boot-backup-*.bin 2>/dev/null | head -n 1", 15*time.Second)
		path = strings.TrimSpace(out)
	}
	if path == "" {
		return "", errors.New("未在设备上找到 /tmp/zwrt-boot-backup-*.bin 备份文件")
	}
	logf("下载设备备份：%s", path)
	data, err := c.downloadFile(path, 120*time.Second)
	if err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", errors.New("下载的备份文件为空")
	}
	dir, err := exeDir()
	if err != nil {
		return "", err
	}
	backupDir := filepath.Join(dir, "backups")
	if err := os.MkdirAll(backupDir, 0755); err != nil {
		return "", err
	}
	name := fmt.Sprintf("zwrt-boot-backup-%s-%s.bin", det.Board.Slug, time.Now().Format("20060102-150405"))
	local := filepath.Join(backupDir, name)
	if err := os.WriteFile(local, data, 0644); err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	logf("备份已保存：%s（%d 字节，SHA256=%s）", local, len(data), hex.EncodeToString(sum[:]))
	return local, nil
}

func exeDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return os.Getwd()
	}
	return filepath.Dir(exe), nil
}

func rebootDevice(c deviceClient) error {
	_, _, err := c.runCmd("sync; reboot", 10*time.Second)
	return err
}

func drainReader(r io.Reader) string {
	b, _ := io.ReadAll(r)
	return string(b)
}
