package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

//go:embed ui/index.html
var indexHTML string

// uiForm is the snapshot of the connection / option form sent by the web UI.
type uiForm struct {
	Addr           string `json:"addr"`
	Port           string `json:"port"`
	User           string `json:"user"`
	Pass           string `json:"pass"`
	NoPass         bool   `json:"noPass"`
	ManualIdx      int    `json:"manualIdx"`
	CustomMode     bool   `json:"customMode"`
	DownloadBackup bool   `json:"downloadBackup"`
	Reboot         bool   `json:"reboot"`
}

type rpcRequest struct {
	Action   string  `json:"action"`
	Form     *uiForm `json:"form"`
	Filename string  `json:"filename"`
	Data     string  `json:"data"`
	DialogID int     `json:"dialogId"`
	Choice   string  `json:"choice"`
	Diag     string  `json:"diag"`
}

type uiState struct {
	Addr            string `json:"addr"`
	Port            string `json:"port"`
	User            string `json:"user"`
	Pass            string `json:"pass"`
	NoPass          bool   `json:"noPass"`
	PassReadOnly    bool   `json:"passReadOnly"`
	ConnMode        string `json:"connMode"`
	ConnHint        string `json:"connHint"`
	TelnetStock     bool   `json:"telnetStock"`
	ManualIdx       int    `json:"manualIdx"`
	CustomMode      bool   `json:"customMode"`
	DownloadBackup  bool   `json:"downloadBackup"`
	Reboot          bool   `json:"reboot"`
	InstallerSource string `json:"installerSource"`
	Status          string `json:"status"`
	Detail          string `json:"detail"`
	StatusKind      string `json:"statusKind"`
	DetailKind      string `json:"detailKind"`
	Progress        int    `json:"progress"`
	Busy            bool   `json:"busy"`
}

type uiButton struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Primary bool   `json:"primary,omitempty"`
	Tone    string `json:"tone,omitempty"`
}

type boardInfo struct {
	Slug   string `json:"slug"`
	Model  string `json:"model"`
	Soc    string `json:"soc"`
	Mtd1KB int64  `json:"mtd1KB"`
}

type webUI struct {
	w   webview2.WebView
	app *App

	mu      sync.Mutex
	state   uiState
	logs    []string
	ready   bool
	nextDlg int
	dialogs map[int]chan string
}

const (
	uiDesignW = 1200
	uiDesignH = 880
)

// initWindowsUI enables per-monitor DPI awareness and dark app mode before any
// window is created. On Windows 10 the DWM dark-titlebar attribute alone is not
// enough: uxtheme's undocumented SetPreferredAppMode(ForceDark) is also needed.
func initWindowsUI() {
	user32 := windows.NewLazySystemDLL("user32.dll")
	if p := user32.NewProc("SetProcessDpiAwarenessContext"); p.Find() == nil {
		_, _, _ = p.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2
	} else if p := user32.NewProc("SetProcessDPIAware"); p.Find() == nil {
		_, _, _ = p.Call()
	}
	ux := windows.NewLazySystemDLL("uxtheme.dll")
	if err := ux.Load(); err == nil {
		gpa := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcAddress")
		// ordinal 135: SetPreferredAppMode(ForceDark=2), ordinal 136: FlushMenuThemes
		if addr, _, _ := gpa.Call(ux.Handle(), 135); addr != 0 {
			_, _, _ = syscall.SyscallN(addr, 2)
			if flush, _, _ := gpa.Call(ux.Handle(), 136); flush != 0 {
				_, _, _ = syscall.SyscallN(flush)
			}
		}
	}
}

type winRect struct {
	Left, Top, Right, Bottom int32
}

func systemDPI() int {
	user32 := windows.NewLazySystemDLL("user32.dll")
	if p := user32.NewProc("GetDpiForSystem"); p.Find() == nil {
		if r, _, _ := p.Call(); r != 0 {
			return int(r)
		}
	}
	hdc, _, _ := user32.NewProc("GetDC").Call(0)
	if hdc != 0 {
		dpi, _, _ := windows.NewLazySystemDLL("gdi32.dll").NewProc("GetDeviceCaps").Call(hdc, 88) // LOGPIXELSX
		_, _, _ = user32.NewProc("ReleaseDC").Call(0, hdc)
		if dpi != 0 {
			return int(dpi)
		}
	}
	return 96
}

func workArea() (int, int, int, int) {
	user32 := windows.NewLazySystemDLL("user32.dll")
	var rc winRect
	r, _, _ := user32.NewProc("SystemParametersInfoW").Call(0x0030, 0, uintptr(unsafe.Pointer(&rc)), 0) // SPI_GETWORKAREA
	if r != 0 && rc.Right > rc.Left && rc.Bottom > rc.Top {
		return int(rc.Left), int(rc.Top), int(rc.Right), int(rc.Bottom)
	}
	sw, _, _ := user32.NewProc("GetSystemMetrics").Call(0)
	sh, _, _ := user32.NewProc("GetSystemMetrics").Call(1)
	return 0, 0, int(sw), int(sh)
}

// windowGeometry returns an outer window rectangle that gives the web UI its
// 1200x880 design viewport when the screen allows, and otherwise fits the work
// area (the page scales itself down with CSS transform in fitUI()).
func windowGeometry() (int, int, int, int) {
	dpi := systemDPI()
	scale := float64(dpi) / 96.0
	// The window is borderless, so the outer size equals the web viewport.
	wantW := int(math.Round(uiDesignW * scale))
	wantH := int(math.Round(uiDesignH * scale))
	l, t, r, b := workArea()
	if r <= l || b <= t {
		return 0, 0, wantW, wantH
	}
	workW, workH := r-l, b-t
	margin := int(math.Round(8 * scale))
	maxW, maxH := workW-2*margin, workH-2*margin
	w, h := wantW, wantH
	if w > maxW {
		w = maxW
	}
	if h > maxH {
		h = maxH
	}
	x := l + (workW-w)/2
	y := t + (workH-h)/2
	return x, y, w, h
}

// makeFrameless turns the standard overlapped window created by go-webview2
// into a borderless popup with a taskbar button. The page draws its own dark
// title bar (logo, version chip, minimize/close), avoiding the white Windows 10
// caption and matching the reference UI.
func makeFrameless(p unsafe.Pointer) {
	hwnd := uintptr(p)
	if hwnd == 0 {
		return
	}
	user32 := windows.NewLazySystemDLL("user32.dll")
	get := user32.NewProc("GetWindowLongPtrW")
	set := user32.NewProc("SetWindowLongPtrW")
	const (
		gwlStyle        = ^uintptr(15) // -16
		gwlExStyle      = ^uintptr(19) // -20
		wsPopup         = 0x80000000
		wsCaption       = 0x00C00000
		wsBorder        = 0x00800000
		wsThickFrame    = 0x00040000
		wsMaximizeBox   = 0x00010000
		wsMinimizeBox   = 0x00020000
		wsSysMenu       = 0x00080000
		wsExAppWindow   = 0x00040000
		wsExToolWindow  = 0x00000080
		swpFrameChanged = 0x0020
	)
	style, _, _ := get.Call(hwnd, gwlStyle)
	style = (style &^ (wsCaption | wsBorder | wsThickFrame | wsMaximizeBox)) | wsPopup | wsMinimizeBox | wsSysMenu
	_, _, _ = set.Call(hwnd, gwlStyle, style)
	ex, _, _ := get.Call(hwnd, gwlExStyle)
	ex = (ex &^ wsExToolWindow) | wsExAppWindow
	_, _, _ = set.Call(hwnd, gwlExStyle, ex)
	_, _, _ = user32.NewProc("SetWindowPos").Call(
		hwnd, 0, 0, 0, 0, 0, swpFrameChanged|0x0002|0x0001|0x0004|0x0010)
}

func setWindowPos(p unsafe.Pointer, x, y, w, h int) {
	hwnd := uintptr(p)
	if hwnd == 0 {
		return
	}
	const swpNoZOrder, swpNoActivate = 0x0004, 0x0010
	_, _, _ = windows.NewLazySystemDLL("user32.dll").NewProc("SetWindowPos").Call(
		hwnd, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoZOrder|swpNoActivate)
}

func uiDebug(format string, args ...any) {
	if os.Getenv("ZWRT_UI_DEBUG") == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(os.TempDir(), "zwrt-ui-debug.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "%s %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
}

func newWebUI(title string) (*webUI, error) {
	initWindowsUI()
	x, y, winW, winH := windowGeometry()
	uiDebug("window geometry: x=%d y=%d w=%d h=%d dpi=%d", x, y, winW, winH, systemDPI())
	dataPath := ""
	if base, err := os.UserCacheDir(); err == nil && base != "" {
		dataPath = filepath.Join(base, "ZWRT-U-Boot-OneClick", "WebView2")
		_ = os.MkdirAll(dataPath, 0755)
	}
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		AutoFocus: true,
		DataPath:  dataPath,
		WindowOptions: webview2.WindowOptions{
			Title:  title,
			Width:  uint(winW),
			Height: uint(winH),
			IconId: 2,
			Center: true,
		},
	})
	if w == nil {
		return nil, fmt.Errorf("无法创建 WebView2 窗口（请确认系统已安装 Microsoft Edge WebView2 Runtime）")
	}
	makeFrameless(w.Window())
	setWindowPos(w.Window(), x, y, winW, winH)
	applyDarkWindow(w.Window())

	u := &webUI{
		w:       w,
		logs:    make([]string, 0, 256),
		dialogs: map[int]chan string{},
		state: uiState{
			Addr:           "192.168.1.1",
			Port:           "22",
			User:           "root",
			ConnMode:       connModeSSH,
			ConnHint:       "当前：SSH（端口 22，加密）",
			DownloadBackup: true,
			Status:         "等待连接设备…",
			Detail:         "未检测。点击“自动检测型号”或直接点击“一键刷入 U-Boot”。",
			StatusKind:     "gray",
			DetailKind:     "gray",
		},
	}
	if err := w.Bind("goCall", u.onCall); err != nil {
		w.Destroy()
		return nil, fmt.Errorf("初始化界面通信失败：%w", err)
	}
	w.SetHtml(indexHTML)
	go func() {
		// 窗口刚创建时 DWM 属性可能尚未生效，再补几次。
		for _, wait := range []time.Duration{120 * time.Millisecond, 400 * time.Millisecond, 900 * time.Millisecond} {
			time.Sleep(wait)
			w.Dispatch(func() { applyDarkWindow(w.Window()) })
		}
	}()
	return u, nil
}

func applyDarkWindow(p unsafe.Pointer) {
	hwnd := uintptr(p)
	if hwnd == 0 {
		return
	}
	proc := windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
	dark := int32(1)
	_, _, _ = proc.Call(hwnd, 20, uintptr(unsafe.Pointer(&dark)), 4) // DWMWA_USE_IMMERSIVE_DARK_MODE (Win10 2004+)
	_, _, _ = proc.Call(hwnd, 19, uintptr(unsafe.Pointer(&dark)), 4) // fallback for older Win10
	caption := uint32(0x00170f0b)                                    // COLORREF 0x00BBGGRR ≈ #0b0f17
	_, _, _ = proc.Call(hwnd, 35, uintptr(unsafe.Pointer(&caption)), 4)
	textColor := uint32(0x00f2ebdf)
	_, _, _ = proc.Call(hwnd, 36, uintptr(unsafe.Pointer(&textColor)), 4)
	corner := int32(2) // DWMWCP_ROUND
	_, _, _ = proc.Call(hwnd, 33, uintptr(unsafe.Pointer(&corner)), 4)
}

func boardInfoList() []boardInfo {
	out := make([]boardInfo, 0, len(boards))
	for _, b := range boards {
		out = append(out, boardInfo{Slug: b.Slug, Model: b.Model, Soc: b.Soc, Mtd1KB: b.Mtd1Size / 1024})
	}
	return out
}

func (u *webUI) Run() {
	u.w.Run()
}

func (u *webUI) Destroy() {
	if u.w != nil {
		u.w.Destroy()
	}
}

// emitEvent queues an event to the page. Events emitted before the page reports
// "ready" are dropped because the init snapshot already carries state and logs.
func (u *webUI) emitEvent(ev map[string]any) {
	u.mu.Lock()
	ready := u.ready
	u.mu.Unlock()
	if !ready {
		return
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	payload := string(b)
	u.w.Dispatch(func() {
		u.w.Eval("window.__hostEmit && window.__hostEmit(" + payload + ")")
	})
}

func (u *webUI) emitStateLocked() {
	s := u.state
	go u.emitEvent(map[string]any{"type": "state", "state": s})
}

func (u *webUI) onCall(_, payload string) (string, error) {
	var req rpcRequest
	if err := json.Unmarshal([]byte(payload), &req); err != nil {
		return "", err
	}
	if req.Action == "diag" {
		uiDebug("page diag: %s", req.Diag)
		return "ok", nil
	}
	if hwnd := uintptr(u.w.Window()); hwnd != 0 {
		user32 := windows.NewLazySystemDLL("user32.dll")
		switch req.Action {
		case "winMin":
			_, _, _ = user32.NewProc("ShowWindow").Call(hwnd, 6) // SW_MINIMIZE
			return "ok", nil
		case "winClose":
			_, _, _ = user32.NewProc("PostMessageW").Call(hwnd, 0x0010, 0, 0) // WM_CLOSE
			return "ok", nil
		case "winDrag":
			_, _, _ = user32.NewProc("ReleaseCapture").Call()
			_, _, _ = user32.NewProc("PostMessageW").Call(hwnd, 0x00A1, 2, 0) // WM_NCLBUTTONDOWN, HTCAPTION
			return "ok", nil
		}
	}
	uiDebug("action: %s", req.Action)
	switch req.Action {
	case "ready":
		u.mu.Lock()
		if req.Form != nil {
			u.applyFormLocked(*req.Form)
		}
		u.ready = true
		state := u.state
		logs := append([]string(nil), u.logs...)
		u.mu.Unlock()
		initEv := map[string]any{
			"type":        "init",
			"state":       state,
			"logs":        logs,
			"boards":      boardInfoList(),
			"version":     appVersion,
			"buildCommit": buildCommit,
		}
		b, _ := json.Marshal(initEv)
		u.w.Dispatch(func() {
			u.w.Eval("window.__hostEmit && window.__hostEmit(" + string(b) + ")")
		})
		return "ok", nil
	case "form":
		if req.Form != nil {
			u.mu.Lock()
			u.applyFormLocked(*req.Form)
			u.mu.Unlock()
		}
		return "ok", nil
	case "dialogResult":
		u.resolveDialog(req.DialogID, req.Choice)
		return "ok", nil
	}

	u.mu.Lock()
	if req.Form != nil {
		u.applyFormLocked(*req.Form)
	}
	u.mu.Unlock()

	// Bind callbacks run on the WebView UI thread: never block here.
	go func() {
		a := u.app
		if a == nil {
			return
		}
		switch req.Action {
		case "selectSSH":
			a.onSelectSSH()
		case "selectTelnet":
			a.onSelectTelnet()
		case "noPass":
			a.onNoPassChanged()
		case "transfer":
			a.onTransfer()
		case "detect":
			a.onDetect()
		case "oneClick":
			a.onOneClick()
		case "stockFlash":
			a.onStockFlash()
		case "checkOnly":
			a.onCheckOnly()
		case "uninstall":
			a.onUninstall()
		case "localInstaller":
			a.onLocalInstallerData(req.Filename, req.Data)
		case "remoteInstaller":
			a.onFetchRemoteInstaller()
		case "builtinInstaller":
			a.onUseBuiltinInstaller()
		case "models":
			a.onModels()
		}
	}()
	return "ok", nil
}

func (u *webUI) applyFormLocked(f uiForm) {
	u.state.Addr = f.Addr
	u.state.Port = f.Port
	u.state.User = f.User
	u.state.Pass = f.Pass
	u.state.NoPass = f.NoPass
	if f.ManualIdx < 0 || f.ManualIdx > len(boards) {
		f.ManualIdx = 0
	}
	u.state.ManualIdx = f.ManualIdx
	u.state.CustomMode = f.CustomMode
	u.state.DownloadBackup = f.DownloadBackup
	u.state.Reboot = f.Reboot
}

// ---- getters ----

func (u *webUI) Addr() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state.Addr
}

func (u *webUI) Port() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state.Port
}

func (u *webUI) User() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state.User
}

func (u *webUI) Pass() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state.Pass
}

func (u *webUI) NoPass() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state.NoPass
}

func (u *webUI) ManualIdx() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state.ManualIdx
}

func (u *webUI) CustomMode() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state.CustomMode
}

func (u *webUI) DownloadBackup() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state.DownloadBackup
}

func (u *webUI) Reboot() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state.Reboot
}

// ---- state mutators pushed to the page ----

func (u *webUI) SetPort(p string) {
	u.mu.Lock()
	u.state.Port = p
	s := u.state
	u.mu.Unlock()
	u.emitEvent(map[string]any{"type": "state", "state": s})
}

func (u *webUI) SetPass(p string) {
	u.mu.Lock()
	u.state.Pass = p
	s := u.state
	u.mu.Unlock()
	u.emitEvent(map[string]any{"type": "state", "state": s})
}

func (u *webUI) SetPassReadOnly(ro bool) {
	u.mu.Lock()
	u.state.PassReadOnly = ro
	s := u.state
	u.mu.Unlock()
	u.emitEvent(map[string]any{"type": "state", "state": s})
}

func (u *webUI) SetConn(mode string, stock bool, hint string) {
	u.mu.Lock()
	u.state.ConnMode = mode
	u.state.TelnetStock = stock
	u.state.ConnHint = hint
	s := u.state
	u.mu.Unlock()
	u.emitEvent(map[string]any{"type": "state", "state": s})
}

func (u *webUI) SetInstallerSource(text string) {
	u.mu.Lock()
	u.state.InstallerSource = text
	u.mu.Unlock()
	u.emitEvent(map[string]any{"type": "installer", "text": text})
}

func (u *webUI) Log(line string) {
	line = stripNUL(line)
	u.mu.Lock()
	u.logs = append(u.logs, line)
	if len(u.logs) > 4000 {
		u.logs = u.logs[len(u.logs)-4000:]
	}
	u.mu.Unlock()
	u.emitEvent(map[string]any{"type": "log", "line": line})
}

func (u *webUI) SetStatus(text, kind string) {
	text = stripNUL(text)
	u.mu.Lock()
	u.state.Status = text
	u.state.StatusKind = kind
	u.mu.Unlock()
	u.emitEvent(map[string]any{"type": "status", "text": text, "kind": kind})
}

func (u *webUI) SetDetail(text, kind string) {
	text = stripNUL(text)
	u.mu.Lock()
	u.state.Detail = text
	u.state.DetailKind = kind
	u.mu.Unlock()
	u.emitEvent(map[string]any{"type": "detail", "text": text, "kind": kind})
}

func (u *webUI) SetProgress(v int) {
	if v < 0 {
		v = 0
	}
	if v > 100 {
		v = 100
	}
	u.mu.Lock()
	u.state.Progress = v
	u.mu.Unlock()
	u.emitEvent(map[string]any{"type": "progress", "value": v})
}

func (u *webUI) SetBusy(busy bool) {
	u.mu.Lock()
	u.state.Busy = busy
	u.mu.Unlock()
	u.emitEvent(map[string]any{"type": "busy", "busy": busy})
}

// ---- modal dialogs ----

func (u *webUI) Dialog(title, body, kind string, buttons []uiButton) string {
	id := 0
	ch := make(chan string, 1)
	u.mu.Lock()
	u.nextDlg++
	id = u.nextDlg
	u.dialogs[id] = ch
	u.mu.Unlock()
	u.emitEvent(map[string]any{
		"type":    "dialog",
		"id":      id,
		"title":   title,
		"body":    body,
		"kind":    kind,
		"buttons": buttons,
	})
	choice := <-ch
	u.mu.Lock()
	delete(u.dialogs, id)
	u.mu.Unlock()
	return choice
}

func (u *webUI) Alert(title, body, kind string) {
	u.Dialog(title, body, kind, []uiButton{{ID: "ok", Label: "知道了", Primary: true}})
}

func (u *webUI) Confirm(title, body string, danger bool) bool {
	tone := ""
	if danger {
		tone = "danger"
	}
	choice := u.Dialog(title, body, "question", []uiButton{
		{ID: "cancel", Label: "取消"},
		{ID: "ok", Label: "确认继续", Primary: true, Tone: tone},
	})
	return choice == "ok"
}

func (u *webUI) resolveDialog(id int, choice string) {
	u.mu.Lock()
	ch := u.dialogs[id]
	u.mu.Unlock()
	if ch != nil {
		select {
		case ch <- choice:
		default:
		}
	}
}
