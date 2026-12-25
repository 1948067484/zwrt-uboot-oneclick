package main

import (
	"fmt"
	"strings"
	"time"
)

const (
	connModeSSH    = "ssh"
	connModeTelnet = "telnet"
)

func connModeName(mode string) string {
	if mode == connModeTelnet {
		return "Telnet"
	}
	return "SSH"
}

// deviceClient 抽象 SSH 与 Telnet 两种连接方式，业务层只依赖这套接口。
type deviceClient interface {
	runCmd(cmd string, timeout time.Duration) (string, int, error)
	runStream(cmd string, timeout time.Duration, onLine func(string)) (string, int, error)
	uploadFile(remotePath string, data []byte, timeout time.Duration) error
	downloadFile(remotePath string, timeout time.Duration) ([]byte, error)
	close() error
}

func dialDevice(conf SSHConf, mode string) (deviceClient, error) {
	if mode == connModeTelnet {
		return dialTelnet(conf)
	}
	c, err := dialSSH(conf)
	if err != nil {
		return nil, err
	}
	return newSSHDevice(c), nil
}

func installerCheckCommand(remote string, forceBoard bool) string {
	cmd := shellQuote(remote) + " --check"
	if forceBoard {
		cmd += " --force-board"
	}
	return cmd
}

func installerFlashCommand(remote string, forceBoard, forceBootzpon bool) string {
	cmd := shellQuote(remote) + " --flash"
	if forceBoard {
		cmd += " --force-board"
	}
	if forceBootzpon {
		cmd += " --force-bootzpon"
	}
	return cmd
}

// installerFlashSucceeded 兼容两种安装器成功输出：
// 普通分支为 "[4/4] DONE! ZWRT U-Boot installed safely (...)"；
// 原厂 bootzpon hook 分支为 "[4/4] DONE! ZWRT U-Boot + 22B bootzpon hook + env ... installed!"，
// 该分支不会再打印 "installed safely"，不能只匹配后一种文案。
func installerFlashSucceeded(out string, code int) bool {
	if code != 0 || !strings.Contains(out, "[4/4] DONE!") {
		return false
	}
	if strings.Contains(out, "ZWRT U-Boot installed safely") {
		return true
	}
	return strings.Contains(out, "ZWRT U-Boot + 22B bootzpon hook") &&
		strings.Contains(out, "installed!")
}

// installerUninstallSucceeded 同样兼容普通与 bootzpon hook 两种原厂引导恢复文案。
func installerUninstallSucceeded(out string, code int) bool {
	if code != 0 || !strings.Contains(out, "[4/4] DONE!") {
		return false
	}
	if !strings.Contains(out, "ZWRT U-Boot uninstalled and original") {
		return false
	}
	return strings.Contains(out, "bootcmd restored") ||
		strings.Contains(out, "Stage-2 bootzpon + env restored")
}

// bootIsReadOnly 仅依据安装器报告的 MTD 可写状态判断是否需要解锁。
// --check 的结束语固定包含 "(read-only mode, 0 bytes written)"（表示只读体检），
// 不能把其中的 "read-only" 当作分区只读；原厂固件通常 rw=YES，不需要加载 mtd-rw。
func bootIsReadOnly(out string) bool {
	return strings.Contains(out, "rw=NO") || strings.Contains(out, "[READ-ONLY MTD]")
}

func validateStockForceMode(det *Detection) error {
	if det == nil {
		return fmt.Errorf("缺少检测结果")
	}
	if !det.FlashAllowed {
		if det.BlockReason != "" {
			return fmt.Errorf("%s", det.BlockReason)
		}
		return fmt.Errorf("当前机型不允许刷入")
	}
	arch := det.Probe.Arch
	if arch == "" {
		return fmt.Errorf("原厂强刷模式需要确认 CPU 架构，但 uname -m 未返回结果")
	}
	if det.BootPart == "" || det.BootPartSize <= 0 {
		return fmt.Errorf("原厂强刷模式必须确认 boot/u-boot 分区与大小，未从 /proc/mtd 找到可靠 boot 分区，拒绝继续")
	}
	if det.Board.Mtd1Size > 0 && det.BootPartSize != det.Board.Mtd1Size {
		return fmt.Errorf("boot 分区大小不匹配：设备 %d KiB，机型 %s 期望 %d KiB",
			det.BootPartSize/1024, det.Board.Slug, det.Board.Mtd1Size/1024)
	}
	return nil
}
