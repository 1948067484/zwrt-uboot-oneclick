//go:build !windows

package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func wireTest(t *testing.T, ash bool, shim map[string]string) *telnetDevice {
	t.Helper()
	dir := makeShimDir(t, true)
	shim["stty"] = "exit 1"
	shim["busybox"] = "exit 1"
	for name, body := range shim {
		if e := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0755); e != nil {
			t.Fatal(e)
		}
	}
	if ash {
		bb := os.Getenv("TEST_BUSYBOX")
		if bb == "" {
			t.Skip("TEST_BUSYBOX not provided")
		}
		if e := os.WriteFile(filepath.Join(dir, "use-ash"), []byte(bb), 0600); e != nil {
			t.Fatal(e)
		}
	}
	addr := startMockTelnetServer(t, "root", "test", dir, false)
	host, port, _ := net.SplitHostPort(addr)
	dev, e := dialTelnet(SSHConf{Host: host, Port: port, User: "root", Password: "test"})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { dev.close() })
	return dev.(*telnetDevice)
}
func TestHF2StockEcho(t *testing.T) {
	for _, ash := range []bool{false, true} {
		t.Run(fmt.Sprintf("ash_%v", ash), func(t *testing.T) {
			c := wireTest(t, ash, map[string]string{})
			cmd := "cat /proc/device-tree/compatible 2>/dev/null || cat /sys/firmware/devicetree/base/compatible 2>/dev/null"
			for _, pair := range [][2]string{{cmd, "zte,133"}, {"printf 'ZTE 133'", "ZTE 133"}, {"uname -m", "aarch64"}, {"printf 'a\\nb\\n'; printf c", "a\nb\nc"}, {"printf 'repeat me'", "repeat me"}} {
				got, rc, e := c.runCmd(pair[0], 6*time.Second)
				if e != nil || rc != 0 || stripNUL(got) != pair[1] {
					t.Fatalf("%q rc=%d %v", got, rc, e)
				}
			}
		})
	}
}
func TestHF2ExactG7615AV5(t *testing.T) {
	data, e := installerBytes("g7615av5")
	if e != nil || len(data) != 925600 || fmt.Sprintf("%x", sha256.Sum256(data)) != "e95042160aa4e75872e33ef4d2a1b4aa9e266206e91eae6f54e1c1a48aa2301b" {
		t.Fatal("wrong installer")
	}
	for _, tc := range []struct {
		label, base string
		ash, probe  bool
	}{
		{"regular", "", false, false}, {"missing-decoder", "exit 127", false, false},
		{"late-decode-failure", `x=$(cat); if [ "${#x}" -le 400 ];then printf '%s' "$x" | /usr/bin/base64 -d;exit $?;fi;exit 1`, false, true},
		{"empty-output", `x=$(cat); if [ "${#x}" -le 400 ];then printf '%s' "$x"|/usr/bin/base64 -d;fi; exit 0`, false, true},
		{"ash-standard", "", true, true}, {"ash-octal", "exit 127", true, true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			shim := map[string]string{}
			if tc.base != "" {
				shim["base64"] = tc.base
			}
			if tc.label == "ash-octal" {
				shim["awk"] = "exit 127"
				shim["xxd"] = "exit 127"
			}
			c := wireTest(t, tc.ash, shim)
			logs := ""
			c.transferLog = func(f string, a ...interface{}) { logs += fmt.Sprintf(f, a...) + "\n" }
			dir := t.TempDir()
			dest := filepath.Join(dir, "probe")
			orig := []byte("existing file")
			if err := os.WriteFile(dest, orig, 0600); err != nil {
				t.Fatal(err)
			}
			if e := c.transfer(dest, data, 20*time.Second, tc.probe); e != nil {
				t.Fatalf("%v %s", e, logs)
			}
			want := data
			if tc.probe {
				want = orig
			}
			got, e := os.ReadFile(dest)
			if e != nil || !bytes.Equal(got, want) {
				t.Fatal("file mismatch")
			}
			paths, e := os.ReadDir(dir)
			if e != nil || len(paths) != 1 {
				t.Fatal("temporary files not removed")
			}
			if (tc.label == "late-decode-failure" || tc.label == "empty-output") && !strings.Contains(logs, "完整文件校验失败") {
				t.Fatal(logs)
			}
			if tc.base != "" && !(strings.Contains(logs, "十六进制]，正在传输") || strings.Contains(logs, "八进制]，正在传输")) {
				t.Fatal(logs)
			}
			if !strings.Contains(logs, "e9504216") {
				t.Fatal(logs)
			}
			t.Log(logs)
		})
	}
}
func TestHF2NoHashNoUpload(t *testing.T) {
	c := wireTest(t, false, map[string]string{"sha256sum": "exit 1"})
	dir := t.TempDir()
	err := c.uploadFile(filepath.Join(dir, "a"), []byte("sample"), 3*time.Second)
	if err == nil || !strings.Contains(err.Error(), "sha256sum") {
		t.Fatal(err)
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 0 {
		t.Fatal("unexpected remote file")
	}
}
func TestHF2WrongHashKeepsOld(t *testing.T) {
	c := wireTest(t, false, map[string]string{"sha256sum": "if [ \"$(wc -c)\" = 3 ];then printf abc | /usr/bin/sha256sum;else printf wrong;fi"})
	dest := filepath.Join(t.TempDir(), "old")
	if e := os.WriteFile(dest, []byte("old"), 0600); e != nil {
		t.Fatal(e)
	}
	err := c.uploadFile(dest, []byte("1234567"), 5*time.Second)
	got, _ := os.ReadFile(dest)
	if err == nil || !strings.Contains(err.Error(), "SHA256") || string(got) != "old" {
		t.Fatal(err, string(got))
	}
}
func TestHF2NoBase64Backup(t *testing.T) {
	c := wireTest(t, false, map[string]string{"base64": "exit 127"})
	data := bytes.Repeat([]byte{0, 1, 2, 255, 9, 0}, 10000)
	p := filepath.Join(t.TempDir(), "testbackup")
	if e := os.WriteFile(p, data, 0600); e != nil {
		t.Fatal(e)
	}
	got, err := c.downloadFile(p, 10*time.Second)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal(err, len(got))
	}
}
func TestHF3NoBase64OrOctal(t *testing.T) {
	bb := os.Getenv("TEST_BUSYBOX")
	if bb == "" {
		t.Skip("BusyBox required")
	}
	for _, codec := range []string{"awk", "xxd"} {
		t.Run(codec, func(t *testing.T) {
			shim := map[string]string{"base64": "exit 127", "xxd": "exit 127", "awk": "exit 127"}
			shim[codec] = "exec " + shellQuote(bb) + " " + codec + " \"$@\""
			c := wireTest(t, true, shim)
			logs := ""
			c.transferLog = func(f string, a ...interface{}) { logs += fmt.Sprintf(f, a...) + "\n" }
			data, e := installerBytes("g7615av5")
			if e != nil {
				t.Fatal(e)
			}
			dest := filepath.Join(t.TempDir(), "file")
			if e = c.uploadFile(dest, data, 20*time.Second); e != nil {
				t.Fatal(e, logs)
			}
			got, e := os.ReadFile(dest)
			if e != nil || !bytes.Equal(got, data) || !strings.Contains(logs, "自检通过 ["+codec+" 十六进制]") || strings.Contains(logs, "八进制") {
				t.Fatal(e, logs)
			}
			t.Log(logs)
		})
	}
}

func TestHF3ProbeRejectsDroppedNUL(t *testing.T) {
	c := wireTest(t, false, map[string]string{"base64": "exit 127", "xxd": "exit 127", "awk": `/usr/bin/awk "$@" | tr -d '\000'`})
	logs := ""
	c.transferLog = func(f string, a ...interface{}) { logs += fmt.Sprintf(f, a...) + "\n" }
	dest := filepath.Join(t.TempDir(), "file")
	if e := c.transfer(dest, []byte{0, 255, 0, 1}, 5*time.Second, true); e != nil {
		t.Fatal(e, logs)
	}
	if !strings.Contains(logs, "自检未通过 [awk 十六进制] 文件长度不符") || !strings.Contains(logs, "自检通过 [printf 三位八进制]") {
		t.Fatal(logs)
	}
	if _, e := os.Stat(dest); !os.IsNotExist(e) {
		t.Fatal("unexpected file")
	}
	t.Log(logs)
}
