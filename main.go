package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"golang.org/x/crypto/ssh"
)

const appVersion = "v1.0.24"

type App struct {
	mw *walk.MainWindow

	connMode    string
	telnetStock bool

	addrEdit       *walk.LineEdit
	portEdit       *walk.LineEdit
	userEdit       *walk.LineEdit
	passEdit       *walk.LineEdit
	noPassCB       *walk.CheckBox
	btnSSH         *walk.PushButton
	btnTelnet      *walk.PushButton
	connHint       *walk.TextLabel
	manualBoardCB  *walk.ComboBox
	manualBoardIdx int
	lastBoardSlug  string

	btnLocalInstaller    *walk.PushButton
	btnRemoteInstaller   *walk.PushButton
	btnBuiltinInstaller  *walk.PushButton
	installerSourceLabel *walk.TextLabel
	customModeCB         *walk.CheckBox

	statusLabel *walk.TextLabel
	detailLabel *walk.TextLabel
	progressBar *walk.ProgressBar
	logEdit     *walk.TextEdit

	downloadBackupCB *walk.CheckBox
	rebootCB         *walk.CheckBox

	btnTransfer   *walk.PushButton
	btnDetect     *walk.PushButton
	btnOneClick   *walk.PushButton
	btnStockFlash *walk.PushButton
	btnCheck      *walk.PushButton
	btnUninstall  *walk.PushButton
	btnModels     *walk.PushButton

	busy bool
}

var (
	colGreen  = walk.RGB(20, 130, 60)
	colRed    = walk.RGB(190, 40, 40)
	colOrange = walk.RGB(190, 110, 20)
	colGray   = walk.RGB(90, 100, 110)
	colBlue   = walk.RGB(25, 85, 160)
)

func main() {
	a := &App{connMode: connModeSSH}
	title := fmt.Sprintf("ZWRT U-Boot 一键刷机工具 · Telnet HF3 修复版（%s · %s）", buildCommit, appVersion)
	err := MainWindow{
		AssignTo: &a.mw,
		Title:    title,
		MinSize:  Size{Width: 1000, Height: 760},
		Size:     Size{Width: 1120, Height: 850},
		Layout: VBox{
			Margins: Margins{Left: 14, Top: 12, Right: 14, Bottom: 12},
			Spacing: 9,
		},
		Children: []Widget{
			Composite{
				Layout: HBox{MarginsZero: true, Spacing: 8},
				Children: []Widget{
					TextLabel{
						Text:      "ZWRT U-Boot 一键刷机工具",
						Font:      Font{Family: "Microsoft YaHei UI", PointSize: 15, Bold: true},
						TextColor: colBlue,
					},
					TextLabel{
						Text:      fmt.Sprintf("HF3  ·  %d 款机型  ·  传输校验", len(boards)),
						Font:      Font{Family: "Microsoft YaHei UI", PointSize: 10},
						TextColor: colGray,
					},
				},
			},
			TextLabel{
				Text:      fmt.Sprintf("内嵌 zwrt-uboot %s 全部 %d 款安装器；支持 SSH/Telnet、本地/远程安装器切换、无密码登录与原厂固件强刷模式，自动校验机型与 boot 分区后刷入 Slot B → Slot A → Env。", buildCommit, len(boards)),
				TextColor: colGray,
				MinSize:   Size{Width: 920},
			},
			GroupBox{
				Title:  "1. 连接路由器",
				Layout: VBox{Spacing: 6},
				Children: []Widget{
					Composite{
						Layout: HBox{MarginsZero: true, Spacing: 8},
						Children: []Widget{
							Label{Text: "连接方式:"},
							PushButton{
								AssignTo:  &a.btnSSH,
								Text:      "● SSH（加密）",
								MinSize:   Size{Width: 130, Height: 30},
								OnClicked: a.onSelectSSH,
							},
							PushButton{
								AssignTo:  &a.btnTelnet,
								Text:      "Telnet（明文）",
								MinSize:   Size{Width: 130, Height: 30},
								OnClicked: a.onSelectTelnet,
							},
							CheckBox{
								AssignTo:         &a.noPassCB,
								Text:             "无密码登录",
								OnCheckedChanged: a.onNoPassChanged,
							},
							PushButton{
								AssignTo:  &a.btnTransfer,
								Text:      "仅测试上传",
								MinSize:   Size{Width: 125, Height: 30},
								OnClicked: a.onTransfer,
							},
							TextLabel{
								AssignTo:  &a.connHint,
								Text:      "当前：SSH（端口 22，加密）",
								TextColor: colGray,
							},
						},
					},
					Composite{
						Layout: Grid{Columns: 8, Spacing: 6, MarginsZero: true},
						Children: []Widget{
							Label{Text: "设备 IP:"},
							LineEdit{AssignTo: &a.addrEdit, Text: "192.168.1.1", MinSize: Size{Width: 150}},
							Label{Text: "端口:"},
							LineEdit{AssignTo: &a.portEdit, Text: "22", MinSize: Size{Width: 70}},
							Label{Text: "用户名:"},
							LineEdit{AssignTo: &a.userEdit, Text: "root", MinSize: Size{Width: 100}},
							Label{Text: "密码:"},
							LineEdit{AssignTo: &a.passEdit, PasswordMode: true, MinSize: Size{Width: 150}},
						},
					},
					Composite{
						Layout: HBox{MarginsZero: true, Spacing: 8},
						Children: []Widget{
							Label{Text: "原厂固件模式机型:"},
							ComboBox{
								AssignTo:              &a.manualBoardCB,
								Model:                 manualBoardItems(),
								CurrentIndex:          0,
								OnCurrentIndexChanged: a.onManualBoardChanged,
								MinSize:               Size{Width: 420},
							},
							TextLabel{
								Text:      "Telnet 确认为原厂固件时必须手动选择；其它情况可保持“自动识别”。",
								TextColor: colGray,
							},
						},
					},
				},
			},
			GroupBox{
				Title:  "2. 安装器来源（默认使用内置，可临时覆盖）",
				Layout: VBox{Spacing: 6},
				Children: []Widget{
					Composite{
						Layout: HBox{MarginsZero: true, Spacing: 8},
						Children: []Widget{
							PushButton{
								AssignTo:  &a.btnLocalInstaller,
								Text:      "选择本地安装器…",
								MinSize:   Size{Width: 145, Height: 30},
								OnClicked: a.onChooseLocalInstaller,
							},
							PushButton{
								AssignTo:  &a.btnRemoteInstaller,
								Text:      "远程获取最新安装器",
								MinSize:   Size{Width: 170, Height: 30},
								OnClicked: a.onFetchRemoteInstaller,
							},
							PushButton{
								AssignTo:  &a.btnBuiltinInstaller,
								Text:      "恢复内置安装器",
								MinSize:   Size{Width: 130, Height: 30},
								OnClicked: a.onUseBuiltinInstaller,
							},
							TextLabel{
								AssignTo:  &a.installerSourceLabel,
								Text:      fmt.Sprintf("当前：内置 zwrt-uboot %s（%d 款机型）", buildCommit, len(boards)),
								TextColor: colGray,
								MinSize:   Size{Width: 420},
							},
						},
					},
					CheckBox{
						AssignTo: &a.customModeCB,
						Text:     "自定义安装器模式（未知机型）",
					},
					TextLabel{
						Text:      "本地选择：选取已下载的 ARM64 单文件安装器；远程获取：按目标机型从 GitHub 最新 Release 下载并校验 SHA256SUMS，仅影响本次运行。未知机型请选择本地安装器并勾选“自定义安装器模式”：将强制 --force-board，仍由安装器 --check 校验 boot 布局与分区后才允许刷写。",
						TextColor: colGray,
						MinSize:   Size{Width: 920},
					},
				},
			},
			Composite{
				Layout: HBox{MarginsZero: true, Spacing: 8},
				Children: []Widget{
					PushButton{
						AssignTo:  &a.btnDetect,
						Text:      "自动检测型号",
						MinSize:   Size{Width: 130, Height: 36},
						OnClicked: a.onDetect,
					},
					PushButton{
						AssignTo:  &a.btnOneClick,
						Text:      "一键刷入 U-Boot",
						MinSize:   Size{Width: 160, Height: 36},
						OnClicked: a.onOneClick,
					},
					PushButton{
						AssignTo:  &a.btnStockFlash,
						Text:      "原厂固件刷 U-Boot",
						MinSize:   Size{Width: 170, Height: 36},
						OnClicked: a.onStockFlash,
					},
					PushButton{
						AssignTo:  &a.btnCheck,
						Text:      "仅做只读体检 (--check)",
						MinSize:   Size{Width: 175, Height: 36},
						OnClicked: a.onCheckOnly,
					},
					PushButton{
						AssignTo:  &a.btnUninstall,
						Text:      "卸载 / 还原原厂",
						MinSize:   Size{Width: 145, Height: 36},
						OnClicked: a.onUninstall,
					},
					PushButton{
						AssignTo:  &a.btnModels,
						Text:      "支持机型",
						MinSize:   Size{Width: 95, Height: 36},
						OnClicked: a.onModels,
					},
				},
			},
			GroupBox{
				Title:  "3. 设备校验与刷写状态",
				Layout: VBox{Spacing: 5},
				Children: []Widget{
					TextLabel{
						AssignTo:  &a.statusLabel,
						Text:      "等待连接设备…",
						Font:      Font{Family: "Microsoft YaHei UI", PointSize: 10, Bold: true},
						TextColor: colGray,
					},
					TextLabel{
						AssignTo:  &a.detailLabel,
						Text:      "未检测。点击“自动检测型号”或直接点击“一键刷入 U-Boot”。",
						TextColor: colGray,
						MinSize:   Size{Width: 920},
					},
					Composite{
						Layout: HBox{MarginsZero: true, Spacing: 12},
						Children: []Widget{
							ProgressBar{
								AssignTo:      &a.progressBar,
								MinValue:      0,
								MaxValue:      100,
								Value:         0,
								MinSize:       Size{Height: 18},
								StretchFactor: 1,
							},
							CheckBox{
								AssignTo: &a.downloadBackupCB,
								Text:     "刷写后下载原厂备份到电脑",
								Checked:  true,
							},
							CheckBox{
								AssignTo: &a.rebootCB,
								Text:     "刷写成功后自动重启",
								Checked:  false,
							},
						},
					},
				},
			},
			GroupBox{
				Title:         "4. 运行日志",
				StretchFactor: 1,
				Layout:        VBox{},
				Children: []Widget{
					TextEdit{
						AssignTo:      &a.logEdit,
						ReadOnly:      true,
						VScroll:       true,
						Font:          Font{Family: "Consolas", PointSize: 9},
						MinSize:       Size{Height: 260},
						StretchFactor: 1,
					},
				},
			},
			TextLabel{
				Text:      "⚠ 刷机有风险：请保持路由器供电稳定并使用有线连接。工具不会改动原厂 Stage-1/Stage-2，且默认不自动重启设备。",
				TextColor: colRed,
				MinSize:   Size{Width: 920},
			},
			TextLabel{
				Text:      "特别致谢：禹城西 — 提供原厂上传思路",
				TextColor: colGray,
				MinSize:   Size{Width: 920},
			},
		},
	}.Create()
	if err != nil {
		panic(err)
	}
	a.logf("ZWRT U-Boot 一键刷机工具已启动（%s），内嵌构建 %s，共加载 %d 款机型安装器。", appVersion, buildCommit, len(boards))
	a.logf("安装器来源：内置 zwrt-uboot %s；可在“安装器来源”选择本地文件或远程获取最新 Release 安装器。", buildCommit)
	a.logf("未知机型：先点击“选择本地安装器…”并勾选“自定义安装器模式”，工具将强制 --force-board，仍由安装器 --check 校验分区与布局。")
	a.updateInstallerSourceUI()
	a.logf("特别致谢：禹城西（提供原厂上传思路）。")
	a.logf("HF3 非官方修复版。先选择 Telnet 并点击「仅测试上传」。这个测试只用 /tmp，不执行安装器、不写分区、不重启。")
	a.logf("切换到 Telnet 时会询问是否为原厂固件；选“是”后必须手动选择“原厂固件模式机型”，并执行原厂固件刷 U-Boot。")
	a.logf("Telnet 使用 admin 等普通账号登录后会自动执行 su - 提权；若 su 提示密码，将使用填写的登录密码。")
	func() {
		defer func() {
			if r := recover(); r != nil {
				path := writeCrashLog("主界面", r)
				_ = walk.MsgBox(a.mw, "程序异常（已拦截）", stripNUL(fmt.Sprintf("主界面发生异常：%v\n\n日志：\n%s", r, path)), walk.MsgBoxOK|walk.MsgBoxIconError)
			}
		}()
		a.mw.Run()
	}()
}

func manualBoardItems() []string {
	items := []string{"自动识别（推荐）"}
	for _, b := range boards {
		items = append(items, fmt.Sprintf("%s — %s", b.Slug, b.Model))
	}
	return items
}

func (a *App) onManualBoardChanged() {
	if a.manualBoardCB == nil {
		a.manualBoardIdx = 0
		return
	}
	idx := a.manualBoardCB.CurrentIndex()
	if idx < 0 || idx > len(boards) {
		idx = 0
	}
	a.manualBoardIdx = idx
}

func (a *App) selectedManualBoardIndex() int {
	if a.manualBoardCB != nil {
		idx := resolveManualBoardIndex(a.manualBoardCB.CurrentIndex(), a.manualBoardCB.Text())
		if idx >= 0 {
			a.manualBoardIdx = idx
			return idx
		}
	}
	if a.manualBoardIdx < 0 || a.manualBoardIdx > len(boards) {
		return 0
	}
	return a.manualBoardIdx
}

func (a *App) customModeEnabled() bool {
	return a.customModeCB != nil && a.customModeCB.Checked()
}

func (a *App) updateInstallerSourceUI() {
	if a.installerSourceLabel == nil {
		return
	}
	sel, _, ok := getActiveInstaller()
	if !ok {
		_ = a.installerSourceLabel.SetText(fmt.Sprintf("当前：内置 zwrt-uboot %s（%d 款机型）", buildCommit, len(boards)))
		return
	}
	shortHash := sel.SHA256
	if len(shortHash) > 12 {
		shortHash = shortHash[:12] + "…"
	}
	if sel.Kind == installerKindRemote {
		_ = a.installerSourceLabel.SetText(fmt.Sprintf("当前：远程 %s · %s（%d 字节，%s）", sel.ReleaseTag, sel.DisplayName, sel.Size, shortHash))
		return
	}
	scope := ""
	if sel.BoardSlug != "" {
		scope = " · 机型 " + sel.BoardSlug
	}
	_ = a.installerSourceLabel.SetText(fmt.Sprintf("当前：本地 %s%s（%d 字节，%s）", sel.DisplayName, scope, sel.Size, shortHash))
}

func (a *App) remoteTargetSlug() string {
	if idx := a.selectedManualBoardIndex(); idx > 0 && idx <= len(boards) {
		return boards[idx-1].Slug
	}
	return a.lastBoardSlug
}

func (a *App) onChooseLocalInstaller() {
	if a.busy {
		return
	}
	dlg := new(walk.FileDialog)
	dlg.Title = "选择本地 ZWRT U-Boot 安装器"
	dlg.Filter = "ZWRT U-Boot 安装器 (zwrt-uboot-install-*)|zwrt-uboot-install-*|ELF 安装器 (*.bin;*.run)|*.bin;*.run|所有文件 (*.*)|*.*"
	dlg.FilterIndex = 1
	accepted, err := dlg.ShowOpen(a.mw)
	if err != nil {
		a.showMsg("选择文件失败", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	if !accepted || strings.TrimSpace(dlg.FilePath) == "" {
		return
	}
	data, err := loadLocalInstaller(dlg.FilePath)
	if err != nil {
		a.showMsg("本地安装器无效", dlg.FilePath+"\n\n"+err.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
		return
	}
	sel, err := setActiveLocalInstaller(dlg.FilePath, data)
	if err != nil {
		a.showMsg("本地安装器无效", err.Error(), walk.MsgBoxOK|walk.MsgBoxIconWarning)
		return
	}
	a.updateInstallerSourceUI()
	a.logf("")
	a.logf("已选择本地安装器：%s（%d 字节，SHA256=%s）", sel.Path, sel.Size, sel.SHA256)
	if sel.BoardSlug != "" {
		a.logf("安装器文件名对应机型：%s；实际刷写前仍会由安装器 --check 校验设备。", sel.BoardSlug)
	} else {
		a.logf("文件名未包含已知机型标识；未知机型可勾选“自定义安装器模式”，由安装器自身 --check 防误刷校验。")
	}
	a.setStatus("已选择本地安装器："+sel.DisplayName, colBlue)
	a.setDetail(fmt.Sprintf("本地覆盖仅影响本次运行；SHA256=%s", sel.SHA256), colGray)
}

func (a *App) onUseBuiltinInstaller() {
	if a.busy {
		return
	}
	wasOverride := func() bool { _, _, ok := getActiveInstaller(); return ok }()
	clearActiveInstaller()
	a.updateInstallerSourceUI()
	if wasOverride {
		a.logf("")
		a.logf("已恢复使用内置安装器（zwrt-uboot %s，共 %d 款机型）。", buildCommit, len(boards))
	}
	a.setStatus("已恢复内置安装器", colBlue)
	a.setDetail(fmt.Sprintf("内置 zwrt-uboot %s，共 %d 款机型安装器。", buildCommit, len(boards)), colGray)
}

func (a *App) onFetchRemoteInstaller() {
	if a.busy {
		return
	}
	slug := a.remoteTargetSlug()
	if slug == "" {
		walk.MsgBox(a.mw, "请先指定目标机型", "远程获取安装器需要知道目标机型。\n\n请先点击“自动检测型号”，或在“原厂固件模式机型”下拉框选择机型后再试。", walk.MsgBoxOK|walk.MsgBoxIconInformation)
		return
	}
	buildTime, err := time.Parse(time.RFC3339, embeddedCommitTime)
	if err != nil {
		walk.MsgBox(a.mw, "内置构建时间无效", stripNUL(err.Error()), walk.MsgBoxOK|walk.MsgBoxIconError)
		return
	}
	a.startTask(func() {
		a.setStatus("正在查询 GitHub 最新 Release…", colBlue)
		a.setDetail("目标机型："+slug, colGray)
		a.logf("")
		a.logf("=== 远程获取最新安装器：%s ===", slug)
		dir, err := exeDir()
		if err != nil {
			a.failTask("定位程序目录失败", err)
			return
		}
		cacheRoot := filepath.Join(dir, "installers")
		res, data, err := fetchLatestRemoteInstaller(slug, cacheRoot, buildTime, latestReleaseAPIURL, nil)
		if err != nil {
			a.failTask("远程获取安装器失败", err)
			return
		}
		if _, err := setActiveRemoteInstaller(res, data); err != nil {
			a.failTask("启用远程安装器失败", err)
			return
		}
		a.runOnUI(a.updateInstallerSourceUI)
		a.logf("远程安装器已下载并启用：%s（%d 字节）", res.AssetName, res.Size)
		a.logf("Release       : %s（%s）", res.ReleaseTag, res.PublishedAt.Local().Format("2006-01-02 15:04:05 MST"))
		a.logf("远程地址      : %s", res.AssetURL)
		a.logf("本地缓存      : %s", res.LocalPath)
		a.logf("SHA256        : %s（已与 Release SHA256SUMS 核对）", res.SHA256)
		a.setProgress(100)
		a.setStatus("远程安装器已启用："+res.AssetName, colGreen)
		a.setDetail(fmt.Sprintf("Release %s；缓存于 %s；仅影响本次运行。", res.ReleaseTag, res.LocalPath), colGray)
		a.showMsg("远程安装器已获取", fmt.Sprintf("Release：%s\n机型：%s\n安装器：%s（%d 字节）\nSHA256：%s\n\n本地缓存：\n%s\n\nSHA256 已与 Release 的 SHA256SUMS 核对通过，已设为本次运行的安装器。", res.ReleaseTag, slug, res.AssetName, res.Size, res.SHA256, res.LocalPath), walk.MsgBoxOK|walk.MsgBoxIconInformation)
	})
}

func (a *App) onSelectSSH() {
	a.telnetStock = false
	a.selectConnMode(connModeSSH)
}

func (a *App) onSelectTelnet() {
	if a.busy {
		return
	}
	ret := 0
	msg := "当前设备是否运行原厂固件？\n\n" +
		"是：按原厂固件流程处理，不自动猜测机型；必须先在“原厂固件模式机型”下拉框手动选择机型，然后执行“原厂固件刷 U-Boot”。\n" +
		"否：当前运行 ZWRT / OpenWrt 固件，继续使用“一键刷入 U-Boot”自动检测流程。\n" +
		"取消：不切换为 Telnet。"
	ret = walk.MsgBox(a.mw, "Telnet 连接确认：是否原厂固件？", stripNUL(msg), walk.MsgBoxYesNoCancel|walk.MsgBoxIconQuestion)
	switch ret {
	case walk.DlgCmdYes:
		a.telnetStock = true
		a.selectConnMode(connModeTelnet)
		a.updateConnModeUI()
		a.logf("")
		a.logf("Telnet 连接确认：原厂固件。不会自动识别机型，请从“原厂固件模式机型”下拉框手动选择机型。")
		idx := a.selectedManualBoardIndex()
		if route := resolveTelnetStockRoute(a.telnetStock, idx); route == telnetStockRouteNeedManualBoard {
			a.setStatus("原厂固件模式：请先手动选择机型", colOrange)
			a.setDetail("在“原厂固件模式机型”下拉框选择机型后，点击“原厂固件刷 U-Boot”；此时点击“一键刷入 U-Boot”也会转原厂刷写流程，但不会自动猜测机型。", colOrange)
			a.showMsg("请手动选择机型", "你已确认当前是原厂固件。\n\n请先在“原厂固件模式机型”下拉框手动选择与设备完全一致的机型，然后点击“原厂固件刷 U-Boot”按钮。\n\n原厂固件模式下工具不会自动猜测机型。", walk.MsgBoxOK|walk.MsgBoxIconWarning)
		} else {
			b := boards[idx-1]
			a.setStatus("原厂固件模式：已选择 "+b.Model, colBlue)
			a.setDetail("已手动选择机型 "+b.Slug+"；点击“一键刷入 U-Boot”将执行“原厂固件刷 U-Boot”流程，也可直接点击“原厂固件刷 U-Boot”。", colGray)
		}
	case walk.DlgCmdNo:
		a.telnetStock = false
		a.selectConnMode(connModeTelnet)
		a.updateConnModeUI()
		a.logf("")
		a.logf("Telnet 连接确认：非原厂固件（ZWRT / OpenWrt），继续使用自动检测流程。")
	default:
		a.logf("用户取消切换为 Telnet（未确认是否原厂固件）。")
	}
}

func (a *App) selectConnMode(mode string) {
	if a.busy || a.connMode == mode {
		return
	}
	port := strings.TrimSpace(a.portEdit.Text())
	if mode == connModeTelnet {
		if port == "" || port == "22" {
			_ = a.portEdit.SetText("23")
		}
	} else {
		if port == "" || port == "23" {
			_ = a.portEdit.SetText("22")
		}
	}
	a.connMode = mode
	a.updateConnModeUI()
}

func (a *App) updateConnModeUI() {
	if a.connMode == connModeTelnet {
		_ = a.btnSSH.SetText("SSH（加密）")
		_ = a.btnTelnet.SetText("● Telnet（明文）")
		hint := "当前：Telnet（端口 23，明文，仅限可信局域网）"
		if a.telnetStock {
			hint = "当前：Telnet · 原厂固件（需手动选择机型）"
		}
		_ = a.connHint.SetText(hint)
	} else {
		_ = a.btnSSH.SetText("● SSH（加密）")
		_ = a.btnTelnet.SetText("Telnet（明文）")
		_ = a.connHint.SetText("当前：SSH（端口 22，加密）")
	}
}

func (a *App) onNoPassChanged() {
	if a.noPassCB.Checked() {
		_ = a.passEdit.SetText("")
		_ = a.passEdit.SetReadOnly(true)
	} else {
		_ = a.passEdit.SetReadOnly(false)
	}
}

func (a *App) logf(format string, args ...interface{}) {
	line := stripNUL(fmt.Sprintf(format, args...))
	if a.mw == nil || a.logEdit == nil {
		return
	}
	a.mw.Synchronize(func() {
		a.logEdit.AppendText(stripNUL(line) + "\r\n")
	})
}

func (a *App) setStatus(text string, col walk.Color) {
	text = stripNUL(text)
	a.mw.Synchronize(func() {
		_ = a.statusLabel.SetText(stripNUL(text))
		a.statusLabel.SetTextColor(col)
	})
}

func (a *App) setDetail(text string, col walk.Color) {
	text = stripNUL(text)
	a.mw.Synchronize(func() {
		_ = a.detailLabel.SetText(stripNUL(text))
		a.detailLabel.SetTextColor(col)
	})
}

func (a *App) setProgress(v int) {
	if v < 0 {
		v = 0
	}
	if v > 100 {
		v = 100
	}
	a.mw.Synchronize(func() {
		a.progressBar.SetValue(v)
	})
}

func (a *App) runOnUI(fn func()) {
	done := make(chan struct{})
	a.mw.Synchronize(func() {
		fn()
		close(done)
	})
	<-done
}

func (a *App) showMsg(title, body string, style walk.MsgBoxStyle) {
	title = stripNUL(title)
	body = stripNUL(body)
	a.runOnUI(func() {
		walk.MsgBox(a.mw, stripNUL(title), stripNUL(body), style)
	})
}

func (a *App) readConf() (SSHConf, error) {
	pass := ""
	if a.noPassCB == nil || !a.noPassCB.Checked() {
		pass = a.passEdit.Text()
	}
	conf := SSHConf{
		Host:     strings.TrimSpace(a.addrEdit.Text()),
		Port:     strings.TrimSpace(a.portEdit.Text()),
		User:     strings.TrimSpace(a.userEdit.Text()),
		Password: pass,
	}
	modeName := connModeName(a.connMode)
	if conf.Host == "" {
		return conf, fmt.Errorf("请填写设备 IP 地址")
	}
	if conf.User == "" {
		return conf, fmt.Errorf("请填写 %s 用户名", modeName)
	}
	p, err := strconv.Atoi(conf.Port)
	if err != nil || p < 1 || p > 65535 {
		return conf, fmt.Errorf("%s 端口无效：%s", modeName, conf.Port)
	}
	return conf, nil
}

func (a *App) startTask(fn func()) {
	if a.busy {
		return
	}
	a.busy = true
	a.progressBar.SetValue(0)
	btns := []*walk.PushButton{a.btnDetect, a.btnTransfer, a.btnOneClick, a.btnStockFlash, a.btnCheck, a.btnUninstall, a.btnModels, a.btnSSH, a.btnTelnet, a.btnLocalInstaller, a.btnRemoteInstaller, a.btnBuiltinInstaller}
	for _, b := range btns {
		if b != nil {
			b.SetEnabled(false)
		}
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				path := writeCrashLog("后台任务", r)
				a.logf("[严重错误] 后台任务异常（已拦截）：%v；日志：%s", r, path)
				a.setStatus("后台任务异常（已拦截）", colRed)
				a.setDetail(fmt.Sprintf("错误：%v；日志：%s", r, path), colRed)
				a.showMsg("程序异常（已拦截）", fmt.Sprintf("后台任务发生异常，程序未退出。\n\n错误：%v\n\n日志：\n%s\n\n请把该日志发给助手继续定位。", r, path), walk.MsgBoxOK|walk.MsgBoxIconError)
			}
			a.mw.Synchronize(func() {
				a.busy = false
				for _, b := range btns {
					if b != nil {
						b.SetEnabled(true)
					}
				}
			})
		}()
		fn()
	}()
}

func (a *App) failTask(title string, err error) {
	traceStage("task failed: " + title + ": " + strings.ReplaceAll(err.Error(), "\n", " | "))
	a.logf("[失败] %s：%v", title, err)
	a.setStatus("失败："+title, colRed)
	a.setDetail(fmt.Sprintf("%v", err), colRed)
	a.showMsg("操作失败", title+"\n\n"+err.Error(), walk.MsgBoxOK|walk.MsgBoxIconError)
}

func (a *App) logDetection(det *Detection) {
	p := det.Probe
	if !det.Custom {
		a.runOnUI(func() { a.lastBoardSlug = det.Board.Slug })
	}
	a.logf("=== 设备型号自动校验 ===")
	if len(p.Compat) > 0 {
		a.logf("DT compatible : %s", strings.Join(p.Compat, " | "))
	} else {
		a.logf("DT compatible : （未读到）")
	}
	if p.DTModel != "" {
		a.logf("DT model      : %s", p.DTModel)
	}
	if p.SysModel != "" {
		a.logf("sysinfo model : %s", p.SysModel)
	}
	if p.SysBoardName != "" {
		a.logf("sysinfo board : %s", p.SysBoardName)
	}
	if p.UbusModel != "" || p.UbusBoard != "" {
		a.logf("ubus board    : %s %s", p.UbusBoard, p.UbusModel)
	}
	a.logf("架构          : %s", p.Arch)
	a.logf("系统类型      : %s", SystemTypeLabel(p))
	a.logf("匹配结果      : %s（slug=%s，SoC=%s）", det.Board.Model, det.Board.Slug, det.Board.Soc)
	a.logf("匹配依据      : %s", det.MatchReason)
	if det.BootPart != "" {
		if det.Board.Mtd1Size > 0 {
			a.logf("boot 分区     : %s，%d KiB（机型期望 %d KiB，校验一致）", det.BootPart, det.BootPartSize/1024, det.Board.Mtd1Size/1024)
		} else {
			a.logf("boot 分区     : %s，%d KiB（自定义模式不预校验大小，由安装器 --check 校验）", det.BootPart, det.BootPartSize/1024)
		}
	} else if det.Warning != "" {
		a.logf("提示          : %s", det.Warning)
	}
	if data, e := installerBytesForSlug(det.Board.Slug); e != nil {
		a.logf("安装器        : 不可用（%v）", e)
	} else {
		a.logf("安装器        : %s（%d 字节，SHA256=%s）", installerSourceLabel(det.Board.Slug), len(data), installerDigest(data))
	}
	if det.BlockReason != "" {
		a.logf("刷写限制      : %s", det.BlockReason)
	}
	if det.Custom {
		a.logf("自定义模式    : 已启用 --force-board；安装器 --check 仍会审计 MTD 布局、擦除块与 boot 镜像规则。")
	}
}

func (a *App) updateDetailSuccess(det *Detection) {
	if det.Custom {
		a.setStatus("未知机型 · 自定义安装器模式："+det.Board.Model, colOrange)
		a.setDetail("未匹配内置机型；将使用本地安装器并强制 --force-board，仅由安装器只读体检 --check 校验 boot 布局与分区。", colOrange)
		return
	}
	status := fmt.Sprintf("型号校验通过：%s（%s / %s）", det.Board.Model, det.Board.Slug, det.Board.Soc)
	detail := fmt.Sprintf("匹配依据：%s；boot 分区：%s", det.MatchReason, det.BootPart)
	if det.BootPart == "" {
		detail = fmt.Sprintf("匹配依据：%s；%s", det.MatchReason, det.Warning)
	}
	if IsStockFirmware(det.Probe) {
		detail += "；检测到原厂固件，刷写时将自动启用 --force-board 原厂强刷模式"
	}
	if !det.FlashAllowed {
		a.setStatus("型号已识别，但不允许一键刷入："+det.Board.Model, colOrange)
		a.setDetail(det.BlockReason, colOrange)
		return
	}
	a.setStatus(status, colGreen)
	a.setDetail(detail, colGray)
}

func (a *App) onTransfer() {
	defer a.recoverUI("仅测试上传")
	if a.connMode != connModeTelnet {
		walk.MsgBox(a.mw, "仅测试上传", "请先选择 Telnet。此测试只验证 Telnet 传输。", walk.MsgBoxOK|walk.MsgBoxIconInformation)
		return
	}
	conf, err := a.readConf()
	if err != nil {
		walk.MsgBox(a.mw, "输入有误", stripNUL(err.Error()), walk.MsgBoxOK|walk.MsgBoxIconWarning)
		return
	}
	slug := "g7615av5"
	if i := a.selectedManualBoardIndex(); i > 0 && i <= len(boards) {
		slug = boards[i-1].Slug
	}
	a.startTask(func() {
		traceStage("transfer: upload test start " + appVersion + " slug=" + slug)
		a.setStatus("仅测试上传 · 不执行安装器", colBlue)
		a.setDetail("连接 Telnet，准备临时文件…", colGray)
		data, e := installerBytesForTest(slug)
		if e != nil {
			a.failTask("读取安装器失败", e)
			return
		}
		a.logf("=== 仅测试上传 · %s:%s · 样本 %s（%s），%d 字节（不认定机型） ===", conf.Host, conf.Port, slug, installerSourceLabel(slug), len(data))
		c, e := dialTelnet(conf)
		if e != nil {
			a.failTask("Telnet 连接失败", e)
			return
		}
		defer c.close()
		t := c.(*telnetDevice)
		t.transferLog = a.logf
		t.transferProgress = func(p int) {
			a.setProgress(p * 95 / 100)
			a.setDetail(fmt.Sprintf("传输 %d%% · 等待字节数和 SHA256 校验", p), colBlue)
		}
		if e = t.transfer("/tmp/sample", data, 45*time.Second, true); e != nil {
			a.failTask("上传测试失败", e)
			return
		}
		a.setProgress(100)
		a.setStatus("上传测试通过 · 未刷写", colGreen)
		a.setDetail("长度及 SHA256 一致，临时文件已清理。尚未验证设备型号或刷写兼容性。", colGray)
		traceStage("transfer: upload test PASS " + appVersion + " slug=" + slug)
		a.logf("[UPLOAD TEST PASS] 上传测试通过，临时文件已清理。未执行安装器、加载模块或写入引导分区。")
	})
}

func (a *App) onDetect() {
	defer a.recoverUI("自动检测型号")
	conf, err := a.readConf()
	if err != nil {
		walk.MsgBox(a.mw, "输入有误", stripNUL(err.Error()), walk.MsgBoxOK|walk.MsgBoxIconWarning)
		return
	}
	mode := a.connMode
	modeName := connModeName(mode)
	allowCustom := a.customModeEnabled()
	a.startTask(func() {
		a.setStatus("正在连接并自动检测设备…", colBlue)
		a.setDetail(modeName+" 连接中…", colGray)
		a.logf("")
		a.logf("=== 连接 %s:%s（%s，用户 %s）===", conf.Host, conf.Port, modeName, conf.User)
		c, err := dialDevice(conf, mode)
		if err != nil {
			a.failTask(modeName+" 连接失败", err)
			return
		}
		defer c.close()
		a.logf("%s 连接成功，读取设备信息…", modeName)
		det, err := detectDeviceWithCustom(c, a.logf, allowCustom)
		if err != nil {
			if strings.Contains(err.Error(), "未匹配") || strings.Contains(err.Error(), "歧义") {
				err = fmt.Errorf("%v\n\n若设备运行原厂固件，请在上方“原厂固件模式机型”下拉框手动指定机型后点击“原厂固件刷 U-Boot”；若为未知机型，请先“选择本地安装器…”并勾选“自定义安装器模式”。", err)
			}
			a.failTask("设备型号自动校验失败", err)
			return
		}
		a.logDetection(det)
		a.updateDetailSuccess(det)
		if det.FlashAllowed {
			a.setProgress(10)
		}
	})
}

func (a *App) confirmFlash(det *Detection, forceBoard bool) bool {
	extra := ""
	title := "确认刷入 ZWRT U-Boot"
	var msg string
	if det.Custom {
		title = "确认自定义安装器刷入"
		msg = fmt.Sprintf("设备：%s\n机型标识：自定义安装器（未匹配内置支持机型）\n匹配依据：%s\n安装器：%s\n\n⚠ 这是一个未识别机型，将强制附加 --force-board（跳过 DT compatible 校验）。\n安装器仍会执行 --check 只读体检与 boot 分区/擦除块/镜像布局校验，校验不通过会停止。\n\n请务必确认该本地安装器确实对应当前设备硬件与 Flash 布局，否则可能变砖。\n\n即将执行：\n1. 上传并校验安装器 SHA256\n2. 只读体检 --check --force-board\n3. 仅在 boot 只读时自动加载 mtd-rw\n4. 刷写 Slot B → Slot A → Env，并逐字节回读校验\n5. 自动把原厂引导备份下载到电脑（如已勾选）\n\n确认继续吗？", det.Board.Model, det.MatchReason, installerSourceLabel(det.Board.Slug))
	} else {
		if forceBoard {
			extra = "\n⚠ 检测到原厂固件：将启用原厂强刷模式（--force-board），已核验 ARM64 架构、机型与 boot 分区大小。\n"
		}
		msg = fmt.Sprintf("检测到设备：%s\n机型标识：%s / %s\n匹配依据：%s%s\n即将使用 %s 执行：\n1. 上传并校验安装器 SHA256\n2. 只读体检 --check\n3. 仅在 boot 只读（ZWRT）时自动加载 mtd-rw（内置 7.3.10 模块）\n4. 刷写 Slot B → Slot A → Env，并逐字节回读校验\n5. 自动把原厂引导备份下载到电脑（如已勾选）\n\n刷机存在风险，且刷写完成后默认不会自动重启。\n确认继续一键刷入吗？",
			det.Board.Model, det.Board.Slug, det.Board.Soc, det.MatchReason, extra, installerSourceLabel(det.Board.Slug))
	}
	var ret int
	a.runOnUI(func() {
		ret = walk.MsgBox(a.mw, title, stripNUL(msg), walk.MsgBoxYesNo|walk.MsgBoxIconQuestion)
	})
	return ret == walk.DlgCmdYes
}

func (a *App) uploadAndCheck(c deviceClient, det *Detection, forceBoard bool, logf func(string, ...interface{})) (string, error) {
	_, _, err := uploadAndVerifyInstaller(c, det.Board.Slug, logf)
	if err != nil {
		return "", err
	}
	remote := remoteInstallerPath(det.Board.Slug)
	checkCmd := installerCheckCommand(remote, forceBoard)
	a.setProgress(35)
	logf("执行只读体检：%s", checkCmd)
	out, code, err := c.runStream(checkCmd, 120*time.Second, func(line string) {
		logf("  %s", line)
	})
	if err != nil {
		return out, err
	}
	if code != 0 || !strings.Contains(out, "[CHECK PASS]") {
		return out, fmt.Errorf("只读体检未通过（exit=%d）", code)
	}
	if bootIsReadOnly(out) {
		logf("检测到 boot 分区只读（rw=NO），尝试自动加载 mtd-rw 解锁…")
		ok, _ := ensureMtdRWWithLocalUpload(c, logf)
		if !ok {
			return out, fmt.Errorf("boot 分区只读，设备上未找到可用 mtd-rw.ko，工具箱内置模块也不匹配当前内核（内置模块适用于 %s；请把与当前内核完全匹配的 mtd-rw.ko 放到 EXE 同目录或设备 /tmp/mtd-rw.ko 后重试）", embeddedMtdRWKernel())
		}
		logf("mtd-rw 已加载，重新执行只读体检…")
		out, code, err = c.runStream(checkCmd, 120*time.Second, func(line string) {
			logf("  %s", line)
		})
		if err != nil {
			return out, err
		}
		if code != 0 || !strings.Contains(out, "[CHECK PASS]") {
			return out, fmt.Errorf("解锁后只读体检仍未通过（exit=%d）", code)
		}
		if bootIsReadOnly(out) {
			return out, fmt.Errorf("mtd-rw 解锁后 boot 分区仍然为只读，已停止刷写")
		}
	}
	traceStage("stock: upload and check PASS force=" + fmt.Sprintf("%v", forceBoard))
	return out, nil
}

func (a *App) performFlash(c deviceClient, det *Detection, forceBoard, wantBackup, wantReboot bool) {
	a.setStatus("正在上传安装器并执行只读体检…", colBlue)
	a.setProgress(20)
	checkOut, err := a.uploadAndCheck(c, det, forceBoard, a.logf)
	if err != nil {
		a.failTask("只读体检失败，已停止刷写", err)
		return
	}
	forceBootzpon := strings.Contains(checkOut, "bootzpon=1")
	if forceBootzpon {
		traceStage("stock: bootzpon gate detected, requesting --force-bootzpon confirmation")
		msg := fmt.Sprintf("检测到原厂 Stage-2 包含 bootzpon（安装器默认 FAIL-CLOSED 拒绝刷写）。\n\n设备：%s（%s）\n安装器将附加 --force-bootzpon 继续刷写。\n\n这表示原厂 bootcmd 可能在进入新 U-Boot 前被 bootzpon 拦截；仅当你已确认当前设备型号、分区布局与备份无误后再继续。\n\n确认继续刷写吗？", det.Board.Model, det.Board.Slug)
		var ret int
		a.runOnUI(func() {
			ret = walk.MsgBox(a.mw, "确认 --force-bootzpon", stripNUL(msg), walk.MsgBoxYesNo|walk.MsgBoxIconWarning)
		})
		traceStage(fmt.Sprintf("stock: bootzpon confirm result=%d", ret))
		if ret != walk.DlgCmdYes {
			a.logf("用户取消：原厂 Stage-2 含 bootzpon，未执行写入。")
			a.setStatus("已取消刷写（bootzpon 门禁）", colOrange)
			a.setDetail("未对设备做任何修改。", colGray)
			return
		}
		a.logf("已确认：继续刷写并附加 --force-bootzpon。")
	}
	a.setProgress(60)
	a.setStatus("只读体检通过，正在刷入 ZWRT U-Boot…", colBlue)
	a.setDetail("正在写入 Slot B → Slot A → Env 并回读校验，请勿断电…", colOrange)
	remote := remoteInstallerPath(det.Board.Slug)
	flashCmd := installerFlashCommand(remote, forceBoard, forceBootzpon)
	logf := func(line string) { a.logf("  %s", line) }
	flashOut, code, err := c.runStream(flashCmd, 300*time.Second, logf)
	if err != nil {
		a.failTask("刷写命令执行异常", err)
		return
	}
	if !installerFlashSucceeded(flashOut, code) {
		a.failTask("刷写失败或回读校验未通过", fmt.Errorf("安装器返回 exit=%d，未检测到成功 DONE 标记", code))
		return
	}
	traceStage(fmt.Sprintf("stock: flash DONE marker ok exit=%d", code))
	a.setProgress(85)
	var backupLocal string
	if wantBackup {
		a.setStatus("刷写成功，正在下载原厂引导备份…", colBlue)
		backupLocal, err = downloadBackupToPC(c, det, flashOut, a.logf)
		if err != nil {
			a.logf("[警告] 刷写成功，但备份下载失败：%v（请稍后手动拉取 /tmp/zwrt-boot-backup-*.bin）", err)
		}
	}
	a.setProgress(100)
	if wantReboot {
		a.logf("按勾选设置执行重启…")
		if err := rebootDevice(c); err != nil {
			a.logf("重启命令已发出（连接断开属正常现象）：%v", err)
		}
	}
	modeNote := ""
	if forceBoard {
		modeNote = "\n刷写模式：原厂固件模式（--force-board）"
	}
	msg := fmt.Sprintf("设备：%s（%s）\nZWRT U-Boot 已成功刷入并通过全分区回读校验。%s\n\n恢复 WebUI：http://192.168.1.1", det.Board.Model, det.Board.Slug, modeNote)
	if backupLocal != "" {
		msg += "\n原厂引导备份已保存到电脑：\n" + backupLocal
	} else if wantBackup {
		msg += "\n注意：备份自动下载失败，请从设备 /tmp 手动拉取 zwrt-boot-backup-*.bin"
	}
	if !wantReboot {
		msg += "\n\n设备尚未重启，请自行确认后重启。"
	}
	traceStage(fmt.Sprintf("stock: performFlash SUCCESS slug=%s backup=%q reboot=%v", det.Board.Slug, backupLocal, wantReboot))
	a.setStatus("刷写成功："+det.Board.Model, colGreen)
	a.setDetail("ZWRT U-Boot 安装完成，Slot B / Slot A / Env 与全分区回读校验均通过。", colGreen)
	a.showMsg("刷写成功", msg, walk.MsgBoxOK|walk.MsgBoxIconInformation)
}

func (a *App) onOneClick() {
	defer a.recoverUI("一键刷入 U-Boot")
	conf, err := a.readConf()
	if err != nil {
		walk.MsgBox(a.mw, "输入有误", stripNUL(err.Error()), walk.MsgBoxOK|walk.MsgBoxIconWarning)
		return
	}
	if a.connMode == connModeTelnet && a.telnetStock {
		if a.customModeEnabled() {
			a.logf("一键刷入：已启用自定义安装器模式，跳过手动选择机型，转入原厂固件刷 U-Boot 自定义流程。")
			a.onStockFlash()
			return
		}
		idx := a.selectedManualBoardIndex()
		switch resolveTelnetStockRoute(true, idx) {
		case telnetStockRouteNeedManualBoard:
			a.logf("一键刷入被拦截：Telnet 已确认原厂固件，但尚未手动选择“原厂固件模式机型”。")
			a.setStatus("原厂固件模式：请先手动选择机型", colOrange)
			a.setDetail("原厂固件模式不会自动猜测机型；请选择机型后点击“原厂固件刷 U-Boot”。", colOrange)
			a.showMsg("请先手动选择机型", "你已确认当前是原厂固件，但“原厂固件模式机型”仍是“自动识别（推荐）”。\n\n请先在“原厂固件模式机型”下拉框手动选择与设备完全一致的机型，然后点击“原厂固件刷 U-Boot”按钮。\n\n原厂固件模式下工具不会自动猜测机型，也不会继续自动检测流程。", walk.MsgBoxOK|walk.MsgBoxIconWarning)
			return
		case telnetStockRouteStockFlash:
			b := boards[idx-1]
			a.logf("一键刷入转入原厂流程：已手动选择机型 %s（%s），执行“原厂固件刷 U-Boot”。", b.Model, b.Slug)
			a.onStockFlash()
			return
		}
	}
	mode := a.connMode
	modeName := connModeName(mode)
	wantBackup := a.downloadBackupCB.Checked()
	wantReboot := a.rebootCB.Checked()
	allowCustom := a.customModeEnabled()

	a.startTask(func() {
		a.setStatus("正在连接并自动检测设备…", colBlue)
		a.setDetail(modeName+" 连接中…", colGray)
		a.logf("")
		a.logf("=== 一键刷入流程：连接 %s:%s（%s） ===", conf.Host, conf.Port, modeName)
		c, err := dialDevice(conf, mode)
		if err != nil {
			a.failTask(modeName+" 连接失败", err)
			return
		}
		defer c.close()
		det, err := detectDeviceWithCustom(c, a.logf, allowCustom)
		if err != nil {
			a.failTask("设备型号自动校验失败", err)
			return
		}
		a.logDetection(det)
		a.updateDetailSuccess(det)
		if !det.FlashAllowed {
			a.failTask("当前机型不允许一键刷入", fmt.Errorf("%s", det.BlockReason))
			return
		}
		forceBoard := IsStockFirmware(det.Probe) || det.Custom
		if forceBoard {
			if err := validateStockForceMode(det); err != nil {
				a.failTask("强刷前置校验失败", err)
				return
			}
			if det.Custom {
				a.logf("未知机型自定义安装器模式：强制启用 --force-board；ARM64 与 boot 分区已确认，布局由安装器 --check 校验。")
			} else {
				a.logf("检测到原厂固件：自动启用原厂强刷模式（--force-board）；ARM64、机型与 boot 分区大小已校验。")
			}
		}
		if !a.confirmFlash(det, forceBoard) {
			a.logf("用户取消刷入。")
			a.setStatus("已取消刷入", colOrange)
			a.setDetail("未对设备做任何修改。", colGray)
			return
		}
		a.performFlash(c, det, forceBoard, wantBackup, wantReboot)
	})
}

func (a *App) onStockFlash() {
	traceStage("stock: button clicked " + appVersion)
	defer a.recoverUI("原厂固件刷 U-Boot")
	conf, err := a.readConf()
	if err != nil {
		walk.MsgBox(a.mw, "输入有误", stripNUL(err.Error()), walk.MsgBoxOK|walk.MsgBoxIconWarning)
		return
	}
	mode := a.connMode
	modeName := connModeName(mode)
	manualIdx := a.selectedManualBoardIndex()
	wantBackup := a.downloadBackupCB.Checked()
	wantReboot := a.rebootCB.Checked()
	allowCustom := a.customModeEnabled()
	traceStage(fmt.Sprintf("stock: conf ok mode=%s manualIdx=%d custom=%v", modeName, manualIdx, allowCustom))

	a.startTask(func() {
		traceStage("stock: goroutine started")
		a.setStatus("正在连接原厂固件设备…", colBlue)
		a.setDetail(modeName+" 连接中…", colGray)
		a.logf("")
		a.logf("=== 原厂固件刷 U-Boot：连接 %s:%s（%s） ===", conf.Host, conf.Port, modeName)
		c, err := dialDevice(conf, mode)
		if err != nil {
			traceStage("stock: dial failed: " + err.Error())
			a.failTask(modeName+" 连接失败", err)
			return
		}
		defer c.close()
		traceStage("stock: dial ok")

		p, err := fetchProbe(c, a.logf)
		if err != nil {
			traceStage("stock: probe failed: " + err.Error())
			a.failTask("读取原厂设备信息失败", err)
			return
		}
		traceStage("stock: probe ok")
		a.logf("DT compatible : %s", strings.Join(p.Compat, " | "))
		if p.DTModel != "" {
			a.logf("DT model      : %s", p.DTModel)
		}
		if p.SysModel != "" {
			a.logf("sysinfo model : %s", p.SysModel)
		}
		a.logf("架构          : %s", p.Arch)
		a.logf("系统类型      : %s", SystemTypeLabel(*p))

		var det *Detection
		if allowCustom {
			det, err = customDetection(p)
			if err != nil {
				a.failTask("自定义安装器模式不可用", err)
				return
			}
			if err := ValidateDetection(det); err != nil {
				a.failTask("设备校验失败", err)
				return
			}
			a.logf("已启用自定义安装器模式：忽略内置机型匹配与下拉框选择，使用本地安装器并强制 --force-board。")
		} else if manualIdx > 0 {
			b := boards[manualIdx-1]
			det = detectionForBoard(b, *p, "手动指定（原厂固件模式）")
			if err := ValidateDetection(det); err != nil {
				a.failTask("设备校验失败", err)
				return
			}
			a.logf("采用手动指定机型：%s（%s）", b.Model, b.Slug)
			if auto, e := MatchBoard(*p); e == nil && auto.Board.Slug != b.Slug {
				a.logf("提示：自动识别结果为 %s，已被手动指定 %s 覆盖。", auto.Board.Slug, b.Slug)
			}
		} else {
			det, err = MatchBoard(*p)
			if err != nil {
				traceStage("stock: auto match failed: " + err.Error())
				a.failTask("原厂机型自动识别失败", fmt.Errorf("%v\n\n请在上方“原厂固件模式机型”下拉框手动选择正确机型后重试；若为未知机型，请先“选择本地安装器…”并勾选“自定义安装器模式”。", err))
				return
			}
			if err := ValidateDetection(det); err != nil {
				a.failTask("设备校验失败", err)
				return
			}
		}
		traceStage("stock: detection ok slug=" + det.Board.Slug)
		if !det.Custom {
			if err := validateInstallerSelectionForBoard(det.Board.Slug); err != nil {
				a.failTask("安装器来源与机型不匹配", err)
				return
			}
		}
		a.logDetection(det)
		a.updateDetailSuccess(det)
		if err := validateStockForceMode(det); err != nil {
			a.failTask("强刷前置校验失败", err)
			return
		}

		stockLine := "系统类型：原厂固件 → 启用 --force-board 原厂强刷模式"
		if !IsStockFirmware(*p) {
			stockLine = "⚠ 当前系统不是原厂固件（" + SystemTypeLabel(*p) + "），仍将强制使用 --force-board 模式"
		}
		var msg string
		if det.Custom {
			stockLine = "自定义安装器模式 → 强制 --force-board，仍由安装器 --check 校验分区与布局"
			msg = fmt.Sprintf("确认使用自定义安装器刷入 ZWRT U-Boot？\n\n设备：%s\n%s\n匹配依据：%s\n安装器：%s\nboot 分区：%s，%d KiB（自定义模式不预校验大小）\n\n⚠ 未匹配内置支持机型，将跳过 DT compatible 校验（--force-board）。\n请务必确认该本地安装器确实对应当前设备硬件与 Flash 布局；安装器 --check 不通过会停止。\n\n确认继续吗？",
				det.Board.Model, stockLine, det.MatchReason, installerSourceLabel(det.Board.Slug), det.BootPart, det.BootPartSize/1024)
		} else {
			msg = fmt.Sprintf("确认使用原厂固件模式刷入 ZWRT U-Boot？\n\n设备：%s（%s）\n%s\n匹配依据：%s\nboot 分区：%s，%d KiB（期望 %d KiB）\n\n原厂固件的 DT compatible 通常与 ZWRT 不同，安装器会使用 --force-board；请务必确认机型与 boot 分区大小完全一致。\n\n确认继续吗？",
				det.Board.Model, det.Board.Slug, stockLine, det.MatchReason, det.BootPart, det.BootPartSize/1024, det.Board.Mtd1Size/1024)
		}
		var ret int
		traceStage("stock: showing confirm dialog")
		a.runOnUI(func() {
			traceStage("stock: confirm dialog on UI thread")
			title := "确认原厂固件刷 U-Boot"
			if det.Custom {
				title = "确认自定义安装器刷入"
			}
			ret = walk.MsgBox(a.mw, title, stripNUL(msg), walk.MsgBoxYesNo|walk.MsgBoxIconWarning)
		})
		traceStage(fmt.Sprintf("stock: confirm result=%d", ret))
		if ret != walk.DlgCmdYes {
			a.logf("用户取消原厂刷写。")
			a.setStatus("已取消原厂刷写", colOrange)
			a.setDetail("未对设备做任何修改。", colGray)
			return
		}
		traceStage("stock: starting performFlash")
		a.performFlash(c, det, true, wantBackup, wantReboot)
		traceStage("stock: performFlash returned")
	})
}

func (a *App) onCheckOnly() {
	defer a.recoverUI("只读体检")
	conf, err := a.readConf()
	if err != nil {
		walk.MsgBox(a.mw, "输入有误", stripNUL(err.Error()), walk.MsgBoxOK|walk.MsgBoxIconWarning)
		return
	}
	mode := a.connMode
	modeName := connModeName(mode)
	allowCustom := a.customModeEnabled()
	a.startTask(func() {
		a.setStatus("正在连接并执行只读体检…", colBlue)
		a.logf("")
		a.logf("=== 只读体检：连接 %s:%s（%s） ===", conf.Host, conf.Port, modeName)
		c, err := dialDevice(conf, mode)
		if err != nil {
			a.failTask(modeName+" 连接失败", err)
			return
		}
		defer c.close()
		det, err := detectDeviceWithCustom(c, a.logf, allowCustom)
		if err != nil {
			a.failTask("设备型号自动校验失败", err)
			return
		}
		a.logDetection(det)
		a.updateDetailSuccess(det)
		forceBoard := IsStockFirmware(det.Probe) || det.Custom
		if forceBoard {
			if err := validateStockForceMode(det); err != nil {
				a.failTask("强刷前置校验失败", err)
				return
			}
			if det.Custom {
				a.logf("未知机型自定义安装器模式：只读体检将使用 --check --force-board。")
			} else {
				a.logf("检测到原厂固件：只读体检将使用 --force-board。")
			}
		}
		if _, err := a.uploadAndCheck(c, det, forceBoard, a.logf); err != nil {
			a.failTask("只读体检失败", err)
			return
		}
		a.setProgress(100)
		a.setStatus("只读体检通过："+det.Board.Model, colGreen)
		a.setDetail("--check 已通过，0 字节写入 Flash；可以继续点击“一键刷入 U-Boot”。", colGreen)
		a.showMsg("只读体检通过", fmt.Sprintf("设备：%s（%s）\n安装器只读体检通过，未写入任何 Flash 数据。", det.Board.Model, det.Board.Slug), walk.MsgBoxOK|walk.MsgBoxIconInformation)
	})
}

func (a *App) onUninstall() {
	defer a.recoverUI("卸载/还原原厂")
	conf, err := a.readConf()
	if err != nil {
		walk.MsgBox(a.mw, "输入有误", stripNUL(err.Error()), walk.MsgBoxOK|walk.MsgBoxIconWarning)
		return
	}
	mode := a.connMode
	modeName := connModeName(mode)
	allowCustom := a.customModeEnabled()
	a.startTask(func() {
		a.setStatus("正在连接并检测设备…", colBlue)
		a.logf("")
		a.logf("=== 卸载/还原原厂引导：连接 %s:%s（%s） ===", conf.Host, conf.Port, modeName)
		c, err := dialDevice(conf, mode)
		if err != nil {
			a.failTask(modeName+" 连接失败", err)
			return
		}
		defer c.close()
		det, err := detectDeviceWithCustom(c, a.logf, allowCustom)
		if err != nil {
			a.failTask("设备型号自动校验失败", err)
			return
		}
		a.logDetection(det)
		a.updateDetailSuccess(det)
		if IsStockFirmware(det.Probe) {
			a.failTask("无需卸载", fmt.Errorf("设备当前运行原厂固件，未安装 ZWRT U-Boot，无需执行卸载/还原"))
			return
		}
		var ret int
		a.runOnUI(func() {
			ret = walk.MsgBox(a.mw, "确认卸载", stripNUL(fmt.Sprintf("设备：%s（%s）\n\n将擦除 Slot A/B 并还原原厂 bootcmd，保留原厂 Env 与配置池。\n确认继续吗？", det.Board.Model, det.Board.Slug)), walk.MsgBoxYesNo|walk.MsgBoxIconWarning)
		})
		if ret != walk.DlgCmdYes {
			a.logf("用户取消卸载。")
			return
		}
		if _, _, err := uploadAndVerifyInstaller(c, det.Board.Slug, a.logf); err != nil {
			a.failTask("安装器上传失败", err)
			return
		}
		if allow, _ := ensureMtdRWWithLocalUpload(c, a.logf); !allow {
			a.logf("提示：未能自动确认 mtd-rw 已加载，尝试继续执行卸载…")
		}
		remote := remoteInstallerPath(det.Board.Slug)
		uninstallCmd := shellQuote(remote) + " --uninstall"
		if det.Custom {
			uninstallCmd += " --force-board"
			a.logf("自定义安装器模式：卸载命令附加 --force-board。")
		}
		out, code, err := c.runStream(uninstallCmd, 180*time.Second, func(line string) {
			a.logf("  %s", line)
		})
		if err != nil {
			a.failTask("卸载命令执行异常", err)
			return
		}
		if !installerUninstallSucceeded(out, code) {
			a.failTask("卸载/还原失败", fmt.Errorf("安装器返回 exit=%d，未检测到成功 DONE 标记", code))
			return
		}
		a.setProgress(100)
		a.setStatus("卸载/还原成功："+det.Board.Model, colGreen)
		a.setDetail("Slot A/B 已擦除，原厂 bootcmd 已恢复。", colGreen)
		a.showMsg("卸载/还原成功", "ZWRT U-Boot 已卸载，原厂 bootcmd 已恢复。请自行重启设备。", walk.MsgBoxOK|walk.MsgBoxIconInformation)
	})
}

func (a *App) onModels() {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("内嵌 zwrt-uboot %s 全部 %d 款机型：\n\n", buildCommit, len(boards)))
	for i, b := range boards {
		sb.WriteString(fmt.Sprintf("%2d. %-18s %-32s [%s]\n", i+1, b.Slug, b.Model, b.Soc))
	}
	sb.WriteString("\n自动校验依据：/proc/device-tree/compatible、DT model、/tmp/sysinfo/model、ubus system board、/proc/mtd。\n仅 g100s_17n3 默认不允许一键刷入（仅 TTL 纯内存测试）。\n未知机型：选择本地 ARM64 安装器并勾选“自定义安装器模式”，强制 --force-board，仍由安装器 --check 校验布局。")
	walk.MsgBox(a.mw, "支持的 ZWRT U-Boot 机型", stripNUL(sb.String()), walk.MsgBoxOK|walk.MsgBoxIconInformation)
}

var _ *ssh.Client
