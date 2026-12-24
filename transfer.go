package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"
)

func (t *telnetDevice) note(f string, args ...interface{}) {
	if t.transferLog != nil {
		t.transferLog(f, args...)
	}
}
func (t *telnetDevice) checked(cmd string, timeout time.Duration) (string, error) {
	out, rc, err := t.execFramed(cmd, timeout, nil)
	if err != nil {
		return "", err
	}
	if rc != 0 {
		return "", fmt.Errorf("远端返回 %d，%s", rc, tailText([]byte(out), 180))
	}
	return strings.TrimSpace(out), nil
}
func (t *telnetDevice) hashProgram() (string, error) {
	for _, prog := range []string{"sha256sum", "busybox sha256sum", "/bin/busybox sha256sum"} {
		out, err := t.checked("printf abc | "+prog+" 2>/dev/null", 8*time.Second)
		if err == nil && firstField(out) == fmt.Sprintf("%x", sha256.Sum256([]byte("abc"))) {
			return prog, nil
		}
	}
	return "", errors.New("未找到可用的 sha256sum，无法校验，已停止")
}
func firstField(s string) string {
	f := strings.Fields(s)
	if len(f) == 0 {
		return ""
	}
	return strings.ToLower(f[0])
}
func (t *telnetDevice) verifyFile(hash, q string, data []byte, timeout time.Duration) error {
	out, err := t.checked("wc -c < "+q+" &&\n"+hash+" < "+q, timeout)
	if err != nil {
		return fmt.Errorf("读取文件长度和 SHA256 失败：%w", err)
	}
	f := strings.Fields(out)
	if len(f) < 2 || f[0] != strconv.Itoa(len(data)) {
		return fmt.Errorf("文件长度不符，预期 %d，输出 %.110s", len(data), out)
	}
	want := fmt.Sprintf("%x", sha256.Sum256(data))
	if !strings.EqualFold(f[1], want) {
		return fmt.Errorf("SHA256 不符，实际 %.64s，预期 %s", f[1], want)
	}
	return nil
}

// Private directory for this transfer. Test mode never promotes or executes the file.
func (t *telnetDevice) uploadFile(remote string, data []byte, timeout time.Duration) error {
	return t.transfer(remote, data, timeout, false)
}
func (t *telnetDevice) transfer(remote string, data []byte, timeout time.Duration, test bool) (result error) {
	t.execMu.Lock()
	defer t.execMu.Unlock()
	if len(data) == 0 || !strings.HasPrefix(remote, "/tmp/") || path.Clean(remote) != remote || strings.ContainsAny(remote, "\x00\r\n") {
		return errors.New("拒绝空文件或异常的临时路径")
	}
	hash, err := t.hashProgram()
	if err != nil {
		return err
	}
	dir := path.Dir(remote) + "/.zwrt-" + randomToken()
	q := shellQuote(dir)
	if _, err = t.checked("(umask 077; mkdir "+q+")", 10*time.Second); err != nil {
		return fmt.Errorf("创建传输临时目录失败：%w", err)
	}
	defer func() {
		// Only remove our two files and empty directory, never a pre-existing destination.
		if _, e := t.checked("rm -f "+q+"/p "+q+"/w && rmdir "+q, 10*time.Second); e != nil {
			t.note("临时目录清理未确认：%s", dir)
			if result == nil {
				result = fmt.Errorf("临时目录清理未确认：%s", dir)
			}
		}
	}()
	// Test the exact wire, redirections and decoder with all 256 byte values.
	// A console echo is not evidence of a working binary decoder.
	probe := make([]byte, 256)
	for i := range probe {
		probe[i] = byte(i)
	}
	t.note("开始 256 字节自检（00–FF），校验工具 %s。", hash)
	ok := false
	failedFamily := ""
	attempts := 0
	for _, mode := range wireModes {
		if mode.encoding == failedFamily {
			continue
		}
		run := func(payload []byte, progress bool) (error, bool) {
			if e := t.sendLines(q, payload, mode.encoding, progress); e != nil {
				return e, true
			}
			if mode.decode != "" {
				// Keep commands short, even on stock consoles that wrap input.
				_, rc, e := t.execFramed(mode.decode+" < "+q+"/w > "+q+"/p", timeout, nil)
				if e != nil {
					return e, true
				}
				if rc != 0 {
					return fmt.Errorf("转换命令返回 %d", rc), false
				}
			}
			return t.verifyFile(hash, q+"/p", payload, timeout), false
		}
		e, broken := run(probe, false)
		if broken {
			return fmt.Errorf("%s 自检中断：%w", mode.name, e)
		}
		if e != nil {
			t.note("自检未通过 [%s] %v", mode.name, e)
			continue
		}
		t.note("自检通过 [%s]，正在传输 %d 字节。", mode.name, len(data))
		attempts++
		e, broken = run(data, true)
		if e == nil {
			ok = true
			break
		}
		if broken || attempts >= 2 {
			return fmt.Errorf("%s 上传中断：%w", mode.name, e)
		}
		t.note("完整文件校验失败 [%s] %v。丢弃副本，改用另一种编码。", mode.name, e)
		failedFamily = mode.encoding
		if _, e := t.checked("rm -f "+q+"/w "+q+"/p", 10*time.Second); e != nil {
			return e
		}
	}
	if !ok {
		return errors.New("没有传输方式通过长度和 SHA256 校验，请查看上面的分项结果")
	}
	if !test {
		dst := shellQuote(remote)
		if _, e := t.checked("[ ! -d "+dst+" ] && [ ! -L "+dst+" ] && mv -f "+q+"/p "+dst, timeout); e != nil {
			return fmt.Errorf("提交已校验文件失败：%w", e)
		}
		if e := t.verifyFile(hash, dst, data, timeout); e != nil {
			return e
		}
	}
	t.note("传输校验通过：%d 字节，SHA256=%x", len(data), sha256.Sum256(data))
	return nil
}

type wireMode struct{ name, encoding, decode string }

// No dynamic shell expression is constructed from received data. awk reads
// hexadecimal text as data. A probe catches implementations dropping NUL.
const hexReader = " 'BEGIN{h=\"0123456789abcdef\"}\n{for(i=1;i<length($0);i+=2)\nprintf \"%c\",16*(index(h,substr($0,i,1))-1)+index(h,substr($0,i+1,1))-1}'"

var wireModes = []wireMode{
	{"base64 -d", "base64", "base64 -d"},
	{"busybox base64", "base64", "busybox base64 -d"},
	{"/bin/busybox base64", "base64", "/bin/busybox base64 -d"},
	{"xxd 十六进制", "hex", "xxd -r -p"},
	{"busybox xxd 十六进制", "hex", "busybox xxd -r -p"},
	{"awk 十六进制", "hex", "LC_ALL=C awk" + hexReader},
	{"busybox awk 十六进制", "hex", "LC_ALL=C busybox awk" + hexReader},
	{"printf 三位八进制", "octal", ""},
	{"printf %b 八进制", "octal-b", ""},
}

// The receiver is parsed before ready. Acknowledgements include a fresh token
// and sequence number, and follow successful writes. No received data is evaluated.
func (t *telnetDevice) sendLines(dir string, data []byte, encoding string, progress bool) error {
	tok := randomToken()
	dst := dir + "/w"
	writeLine := "printf '%s\\n' \"${z_l#:}\" >&3 || z_bad=1"
	width := 200
	var wire string
	switch encoding {
	case "base64":
		wire = base64.StdEncoding.EncodeToString(data)
	case "hex":
		wire = hex.EncodeToString(data)
	case "octal", "octal-b":
		dst = dir + "/p"
		// Only octal digits and backslashes are permitted in a format string.
		writeLine = "z_v=${z_l#:}\ncase \"$z_v\" in *[!0-7\\\\]*) z_bad=1;; *) printf \"$z_v\" >&3 || z_bad=1;; esac"
		if encoding == "octal-b" {
			writeLine = "printf '%b' \"${z_l#:}\" >&3 || z_bad=1"
		}
		seq := make([]byte, 0, len(data)*5)
		for _, b := range data {
			seq = append(seq, '\\')
			if encoding == "octal-b" {
				seq = append(seq, '0')
			}
			seq = append(seq, '0'+(b>>6), '0'+((b>>3)&7), '0'+(b&7))
		}
		wire = string(seq)
	default:
		return errors.New("未知传输格式")
	}
	// Each group of four data lines is followed by a delimiter; delay the ACK until then.
	// ':' is outside all wire alphabets and also prevents a line from starting with a shell option.
	script := "{\nif exec 3>" + dst + "; then\n" +
		"z_n=0\nz_bad=0\nz_cr=$(printf '\\r')\n" +
		"printf '\\137Z" + tok + "R_\\n'\n" +
		"while IFS= read -r z_l; do\n" +
		"z_l=${z_l%\"$z_cr\"}\n" +
		"case \"$z_l\" in\n" +
		"!" + tok + ") break;;\n" +
		"@" + tok + ") z_n=$((z_n+1)); printf '\\137Z" + tok + "A%s.%s_\\n' \"$z_n\" \"$z_bad\";;\n" +
		":*) " + writeLine + ";;\n" +
		"'') :;;\n*) z_bad=1;;\nesac\ndone\n" +
		"exec 3>&-\nprintf '\\137Z" + tok + "D_\\n'\n" +
		"else\nprintf '\\137Z" + tok + "F_\\n'\nfi\n}\n"
	prefix := "_Z" + tok
	exchange := func(payload, expect string) error {
		start := t.bufLen()
		if err := t.writeString(payload); err != nil {
			return err
		}
		badAck := strings.HasSuffix(expect, ".0_")
		fail := []byte(prefix + strings.TrimSuffix(expect, "0_") + "1_")
		seg, ok, err := t.waitFor(start, 15*time.Second, func(buf []byte) bool {
			return bytes.Contains(buf, []byte(prefix+expect)) || bytes.Contains(buf, []byte(prefix+"F_")) ||
				(badAck && bytes.Contains(buf, fail))
		})
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("等待唯一确认超时，已停止发送")
		}
		if !bytes.Contains(seg, []byte(prefix+expect)) {
			return errors.New("设备写入临时文件失败，请检查 /tmp 空间和权限")
		}
		return nil
	}
	if err := exchange(script, "R_"); err != nil {
		_ = t.close()
		return fmt.Errorf("启动接收器失败：%w", err)
	}
	last := 0
	for pos, block := 0, 1; pos < len(wire); block++ {
		var packet strings.Builder
		for j := 0; j < 4 && pos < len(wire); j++ {
			end := min(pos+width, len(wire))
			packet.WriteString(":")
			packet.WriteString(wire[pos:end])
			packet.WriteByte('\n')
			pos = end
		}
		packet.WriteString("@" + tok + "\n")
		if err := exchange(packet.String(), "A"+strconv.Itoa(block)+".0_"); err != nil {
			_ = t.close()
			return fmt.Errorf("第 %d 批传输失败：%w", block, err)
		}
		pc := pos * 100 / len(wire)
		if pc >= last+5 || pc == 100 {
			last = pc
			if progress && t.transferProgress != nil {
				t.transferProgress(pc)
			}
		}
	}
	if err := exchange("!"+tok+"\n", "D_"); err != nil {
		_ = t.close()
		return fmt.Errorf("结束传输失败：%w", err)
	}
	return nil
}

// A device without base64 can still return a boot backup using byte-wise hex.
func (t *telnetDevice) downloadFile(remote string, timeout time.Duration) ([]byte, error) {
	t.execMu.Lock()
	defer t.execMu.Unlock()
	hash, err := t.hashProgram()
	if err != nil {
		return nil, err
	}
	q := shellQuote(remote)
	for _, prog := range []string{"base64", "busybox base64", "od -An -v -tx1", "hexdump -v -e '1/1 \"%02x\"'"} {
		s, e := t.checked(prog+" < "+q, timeout)
		if e != nil || s == "" {
			continue
		}
		raw := strings.Join(strings.Fields(s), "")
		var data []byte
		if strings.Contains(prog, "base64") {
			data, e = base64.StdEncoding.DecodeString(raw)
		} else {
			data, e = hex.DecodeString(raw)
		}
		if e == nil && len(data) > 0 && t.verifyFile(hash, q, data, timeout) == nil {
			return data, nil
		}
	}
	return nil, errors.New("备份下载或 SHA256 校验失败，未保存未经确认的数据")
}
