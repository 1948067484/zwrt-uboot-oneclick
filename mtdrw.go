package main

import (
	"bytes"
	_ "embed"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 内嵌与 ZWRT 当前 7.3.10 内核匹配的解锁模块；如果设备自带模块或 EXE 同目录
// 提供了 mtd-rw.ko，会优先使用设备自带或用户提供的版本。
//
//go:embed assets/mtd-rw.ko
var embeddedMtdRW []byte

// embeddedMtdRWKernel 从 .modinfo 的 vermagic 字段读取该模块要求的内核版本。
func embeddedMtdRWKernel() string {
	const key = "vermagic="
	idx := bytes.Index(embeddedMtdRW, []byte(key))
	if idx < 0 {
		return ""
	}
	rest := embeddedMtdRW[idx+len(key):]
	if end := bytes.IndexAny(rest, "\x00\n"); end >= 0 {
		rest = rest[:end]
	}
	fields := strings.Fields(string(rest))
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// chooseMtdRW 选择要上传到设备的 mtd-rw.ko：优先 EXE 同目录覆盖文件，否则使用
// 内置模块；内置模块内嵌的内核版本与设备 uname -r 不一致时跳过，避免把不匹配
// 的模块传给原厂内核。
func chooseMtdRW(c deviceClient, logf func(string, ...interface{})) ([]byte, string) {
	if dir, err := exeDir(); err == nil {
		if data, err := os.ReadFile(filepath.Join(dir, "mtd-rw.ko")); err == nil && len(data) > 0 {
			return data, "EXE 同目录"
		}
	}
	if len(embeddedMtdRW) == 0 {
		return nil, ""
	}
	want := embeddedMtdRWKernel()
	out, _, _ := c.runCmd("uname -r 2>/dev/null || cat /proc/sys/kernel/osrelease 2>/dev/null", 10*time.Second)
	lines := strings.Split(strings.TrimSpace(stripNUL(out)), "\n")
	kernel := strings.TrimSpace(lines[len(lines)-1])
	if kernel != "" && want != "" && kernel != want {
		logf("内置 mtd-rw.ko 适用于内核 %s，设备当前内核为 %s，已跳过内置模块；可在 EXE 同目录放置匹配的 mtd-rw.ko", want, kernel)
		return nil, ""
	}
	if want != "" {
		logf("选用内置 mtd-rw.ko（适用于内核 %s）", want)
	}
	return embeddedMtdRW, "内置"
}
