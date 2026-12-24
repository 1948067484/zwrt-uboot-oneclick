package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	"github.com/lxn/walk"
)

func writeCrashLog(where string, r interface{}) string {
	dir, err := exeDir()
	if err != nil {
		dir = os.TempDir()
	}
	text := fmt.Sprintf("time: %s\nwhere: %s\npanic: %v\n\n%s",
		time.Now().Format("2006-01-02 15:04:05"), where, r, debug.Stack())
	path := filepath.Join(dir, "zwrt-flasher-crash.log")
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		path = filepath.Join(os.TempDir(), "zwrt-flasher-crash.log")
		_ = os.WriteFile(path, []byte(text), 0644)
	}
	return path
}

func (a *App) recoverUI(where string) {
	if r := recover(); r != nil {
		path := writeCrashLog(where, r)
		a.busy = false
		if a.mw != nil {
			walk.MsgBox(a.mw, "程序异常（已拦截）",
				stripNUL(fmt.Sprintf("操作发生异常，程序未退出。\n\n位置：%s\n错误：%v\n\n错误日志：\n%s\n\n请把该日志发给助手继续定位。", where, r, path)),
				walk.MsgBoxOK|walk.MsgBoxIconError)
		}
	}
}

// traceStage 把关键阶段追加写入 zwrt-flasher-trace.log，用于排查原生崩溃（不依赖 panic）。
func traceStage(stage string) {
	dir, err := exeDir()
	if err != nil {
		dir = os.TempDir()
	}
	path := filepath.Join(dir, "zwrt-flasher-trace.log")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "%s %s\n", time.Now().Format("2006-01-02 15:04:05.000"), stage)
}
