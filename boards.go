package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

//go:embed assets/boards.json
var boardsJSON []byte

//go:embed assets/installers/zwrt-uboot-install-*
var installerFS embed.FS

const buildCommit = "165827ec"
const embeddedCommitTime = "2026-12-25T15:23:45+08:00"

type Board struct {
	Slug           string   `json:"slug"`
	RawModel       string   `json:"raw_model"`
	OpenWrtDevice  string   `json:"openwrt_device"`
	Model          string   `json:"model"`
	CoversVariants []string `json:"covers_variants"`
	Compatibles    []string `json:"compatibles"`
	Soc            string   `json:"soc"`
	SocTag         string   `json:"soc_tag"`
	IsZX279132     int      `json:"is_zx279132"`
	Mtd1Size       int64    `json:"mtd1_size"`
	StockEnvSize   int64    `json:"stock_env_size"`
	BannerName     string   `json:"banner_name"`
}

type BoardManifest struct {
	Boards []Board `json:"boards"`
}

var (
	boards        []Board
	boardBySlug   = map[string]Board{}
	genericCompat = map[string]bool{
		"zte,zx279133":       true,
		"zte,zx279132":       true,
		"zte,zx279133-probe": true,
		"zte,zx279132-probe": true,
	}
	tokenRe = regexp.MustCompile(`[a-z0-9]+`)
	mtdRe   = regexp.MustCompile(`(?m)^\s*(mtd\d+):\s+([0-9a-fA-F]+)\s+([0-9a-fA-F]+)\s+"([^"]+)"`)
)

func init() {
	var m BoardManifest
	if err := json.Unmarshal(boardsJSON, &m); err != nil {
		panic("解析内嵌机型清单失败: " + err.Error())
	}
	boards = m.Boards
	sort.Slice(boards, func(i, j int) bool { return boards[i].Slug < boards[j].Slug })
	for _, b := range boards {
		boardBySlug[b.Slug] = b
	}
}

func installerBytes(slug string) ([]byte, error) {
	if _, ok := boardBySlug[slug]; !ok {
		return nil, fmt.Errorf("未知机型: %s", slug)
	}
	return fs.ReadFile(installerFS, "assets/installers/zwrt-uboot-install-"+slug)
}

func installerSHA256(slug string) (string, int, error) {
	data, err := installerBytes(slug)
	if err != nil {
		return "", 0, err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), len(data), nil
}

type DeviceProbe struct {
	CompatRaw      string
	Compat         []string
	DTModel        string
	SysModel       string
	SysBoardName   string
	UbusBoard      string
	UbusModel      string
	UbusCompatible []string
	OpenWrtRelease string
	OSRelease      string
	ProcMTD        string
	Arch           string
}

type Detection struct {
	Board         Board
	Probe         DeviceProbe
	MatchReason   string
	BootPart      string
	BootPartSize  int64
	FlashAllowed  bool
	BlockReason   string
	Warning       string
	InstallerHash string
	InstallerSize int
	Custom        bool
}

// stripNUL removes NUL bytes from device output. Windows GUI text APIs reject
// strings containing NUL (syscall.UTF16FromString panics), while procfs and
// sysfs files such as /proc/device-tree/model are NUL-terminated.
func stripNUL(s string) string {
	if strings.IndexByte(s, 0) < 0 {
		return s
	}
	return strings.ReplaceAll(s, "\x00", "")
}

func cleanDeviceText(s string) string {
	return strings.TrimSpace(stripNUL(s))
}

func splitNulNewline(raw string) []string {
	f := func(r rune) bool { return r == 0 || r == '\n' || r == '\r' }
	parts := strings.FieldsFunc(raw, f)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func tokens(s string) []string {
	return tokenRe.FindAllString(strings.ToLower(s), -1)
}

func stripParen(s string) string {
	if i := strings.IndexAny(s, "("); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

func containsSeq(hay, needle []string) bool {
	if len(needle) == 0 || len(needle) > len(hay) {
		return false
	}
	for i := 0; i+len(needle) <= len(hay); i++ {
		ok := true
		for j := range needle {
			if hay[i+j] != needle[j] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func probeModelTexts(p DeviceProbe) []string {
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	add(p.DTModel)
	add(p.SysModel)
	add(p.SysBoardName)
	add(p.UbusBoard)
	add(p.UbusModel)
	add(p.OpenWrtRelease)
	return out
}

func modelMatchScore(b Board, texts []string) (int, string) {
	best := 0
	bestWhy := ""
	variants := append([]string{b.Model}, b.CoversVariants...)
	for _, text := range texts {
		dt := tokens(text)
		for _, v := range variants {
			vt := tokens(stripParen(v))
			if len(vt) >= 2 && containsSeq(dt, vt) {
				if 70 > best {
					best, bestWhy = 70, "model:"+v
				}
			}
		}
		if best == 70 {
			continue
		}
		aliases := []string{b.RawModel, strings.ReplaceAll(b.Slug, "_", " ")}
		for _, a := range aliases {
			at := tokens(a)
			if len(at) == 0 {
				continue
			}
			if len(at) == 1 && !strings.ContainsAny(at[0], "0123456789") {
				continue
			}
			if containsSeq(dt, at) && 60 > best {
				best, bestWhy = 60, "alias:"+a
			}
		}
	}
	return best, bestWhy
}

// resolveManualBoardIndex 以控件当前选择为准，并支持按显示文本反查，
// 避免缓存索引未随下拉框更新时误走“自动识别”分支。
func resolveManualBoardIndex(currentIndex int, text string) int {
	text = strings.TrimSpace(text)
	if text != "" {
		if strings.HasPrefix(text, "自动识别") {
			return 0
		}
		for i, b := range boards {
			if text == fmt.Sprintf("%s — %s", b.Slug, b.Model) {
				return i + 1
			}
		}
	}
	if currentIndex >= 0 && currentIndex <= len(boards) {
		return currentIndex
	}
	return -1
}

func MatchBoard(p DeviceProbe) (*Detection, error) {
	compatSet := map[string]bool{}
	for _, c := range p.Compat {
		compatSet[strings.ToLower(strings.TrimSpace(c))] = true
	}
	for _, c := range p.UbusCompatible {
		compatSet[strings.ToLower(strings.TrimSpace(c))] = true
	}
	texts := probeModelTexts(p)

	type scored struct {
		b     Board
		score int
		why   []string
	}
	var all []scored
	for _, b := range boards {
		score := 0
		var why []string
		for _, c := range b.Compatibles {
			lc := strings.ToLower(c)
			if !compatSet[lc] {
				continue
			}
			switch {
			case genericCompat[lc]:
				score += 1
				why = append(why, "compat:"+lc)
			case lc == "zte,hx5-fm1pro":
				score += 50
				why = append(why, "compat:"+lc)
			default:
				score += 100
				why = append(why, "compat:"+lc)
			}
		}
		ms, mw := modelMatchScore(b, texts)
		score += ms
		if mw != "" {
			why = append(why, mw)
		}
		if score > 0 {
			all = append(all, scored{b: b, score: score, why: why})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].score == all[j].score {
			return all[i].b.Slug < all[j].b.Slug
		}
		return all[i].score > all[j].score
	})
	if len(all) > 1 && all[0].score == all[1].score && all[0].score >= 50 {
		var names []string
		for _, x := range all {
			if x.score == all[0].score {
				names = append(names, x.b.Slug+"("+x.b.Model+")")
			}
		}
		return nil, fmt.Errorf("设备型号存在歧义，无法自动确定：%s", strings.Join(names, " / "))
	}
	if len(all) == 0 || all[0].score < 60 {
		if det := matchStockGenericPlatform(p); det != nil {
			return det, nil
		}
		return nil, errors.New("未匹配到受支持的 ZWRT 机型（需要明确的 compatible 或设备 model 信息）")
	}
	win := all[0]
	return detectionForBoard(win.b, p, strings.Join(win.why, " + ")), nil
}

const customBoardSlug = "custom"

func customBoardModel(p DeviceProbe) string {
	for _, s := range []string{p.DTModel, p.SysModel, p.UbusModel, p.SysBoardName} {
		if s = strings.TrimSpace(stripNUL(s)); s != "" {
			return s
		}
	}
	return "未知机型"
}

// customDetection 为未匹配内置机型的设备构造“自定义安装器”检测结果。
// 仅当用户显式勾选并选择了本地 ARM64 安装器时使用；分区布局与写入安全
// 完全交给安装器自身的 --check --force-board 审计，工具不再按内置机型表预判。
func customDetection(p *DeviceProbe) (*Detection, error) {
	sel, data, ok := getActiveInstaller()
	if !ok || sel.Kind != installerKindLocal {
		return nil, errors.New("自定义安装器模式需要先在“安装器来源”点击“选择本地安装器…”选择本地 ARM64 安装器")
	}
	model := customBoardModel(*p)
	b := Board{
		Slug:     customBoardSlug,
		RawModel: model,
		Model:    model,
		Soc:      "未知（自定义安装器）",
	}
	det := &Detection{
		Board:         b,
		Probe:         *p,
		MatchReason:   "未匹配内置机型，显式启用自定义上传安装器（强制 --force-board）",
		FlashAllowed:  true,
		Custom:        true,
		InstallerHash: sel.SHA256,
		InstallerSize: len(data),
	}
	return det, nil
}

// matchStockGenericPlatform 识别原厂 G7615 V1 的通用 DT 型号 `ZTE 132S`。
// 该型号本身不足以区分机型，因此同时要求 mtd1(u-boot)=3072 KiB 且具备
// G7615 V1 原厂完整分区布局，避免仅凭通用型号误刷其他设备。
func matchStockGenericPlatform(p DeviceProbe) *Detection {
	if !strings.EqualFold(strings.TrimSpace(p.DTModel), "ZTE 132S") {
		return nil
	}
	parts := ParseProcMtd(p.ProcMTD)
	if len(parts) == 0 {
		return nil
	}
	names := map[string]bool{}
	bootOK := false
	for _, part := range parts {
		name := strings.ToLower(strings.TrimSpace(part.Name))
		names[name] = true
		if name == "u-boot" && part.Size == 3145728 {
			bootOK = true
		}
	}
	if !bootOK {
		return nil
	}
	for _, required := range []string{"others", "parameter tags", "wlan", "usercfg", "framework", "framework1", "dbus", "kernel1", "kernel2", "plugin_data", "rootfs1", "rootfs2"} {
		if !names[required] {
			return nil
		}
	}
	b, ok := boardBySlug["g7615"]
	if !ok {
		return nil
	}
	return detectionForBoard(b, p, "原厂 DT model ZTE 132S + G7615 V1 分区布局（u-boot 3072 KiB）")
}

// detectionForBoard 在自动匹配失败（例如原厂固件 DT compatible 为通用值）时，
// 允许使用手动指定的机型构造同样的校验结果，后续仍会严格校验架构与 boot 分区大小。
func detectionForBoard(b Board, p DeviceProbe, reason string) *Detection {
	det := &Detection{
		Board:        b,
		Probe:        p,
		MatchReason:  reason,
		FlashAllowed: true,
	}
	det.InstallerHash, det.InstallerSize, _ = installerSHA256(b.Slug)
	if b.Slug == "g100s_17n3" {
		det.FlashAllowed = false
		det.BlockReason = "G100S-17N3 默认锁死 mtd1 写入，仅开放 TTL 纯内存测试，不支持一键刷入"
	}
	return det
}

// IsStockFirmware 判断设备当前是否运行原厂固件（而不是 ZWRT/OpenWrt）。
// ZWRT 的 /etc/openwrt_release 内容为 DISTRIB_ID='ZWRT'，不含 "openwrt" 字样；
// /etc/os-release 则为 ID="zwrt"、PRETTY_NAME="ZWRT ..."。两者任一存在都应视为 ZWRT 固件。
func IsStockFirmware(p DeviceProbe) bool {
	s := strings.ToLower(strings.TrimSpace(p.OpenWrtRelease + "\n" + p.OSRelease))
	if s == "" {
		return true
	}
	for _, marker := range []string{"openwrt", "immortalwrt", "zwrt", "distrib_id='zwrt'", "id=\"zwrt\"", "name=\"zwrt\""} {
		if strings.Contains(s, marker) {
			return false
		}
	}
	return true
}

func SystemTypeLabel(p DeviceProbe) string {
	if IsStockFirmware(p) {
		return "原厂固件（未检测到 ZWRT / OpenWrt release）"
	}
	if strings.Contains(strings.ToLower(p.OpenWrtRelease+"\n"+p.OSRelease), "zwrt") {
		return "ZWRT 固件"
	}
	return "ImmortalWrt / OpenWrt 固件"
}

type MtdPart struct {
	Dev   string
	Size  int64
	Erase int64
	Name  string
}

func ParseProcMtd(txt string) []MtdPart {
	var out []MtdPart
	for _, m := range mtdRe.FindAllStringSubmatch(txt, -1) {
		sz, e1 := strconv.ParseInt(m[2], 16, 64)
		er, e2 := strconv.ParseInt(m[3], 16, 64)
		if e1 != nil || e2 != nil {
			continue
		}
		out = append(out, MtdPart{Dev: m[1], Size: sz, Erase: er, Name: m[4]})
	}
	return out
}

func isBootPartName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.TrimSuffix(n, "@0")
	if strings.Contains(n, "env") {
		return false
	}
	switch n {
	case "boot", "uboot", "u-boot", "u_boot", "bootloader", "boot0", "boot_a", "uboot1", "uboot_a", "u-boot0":
		return true
	}
	return false
}

func ValidateDetection(det *Detection) error {
	p := det.Probe
	if p.Arch != "" && !strings.Contains(strings.ToLower(p.Arch), "aarch64") && !strings.Contains(strings.ToLower(p.Arch), "arm64") {
		return fmt.Errorf("设备架构不是 ARM64（uname -m = %q），拒绝操作", p.Arch)
	}
	parts := ParseProcMtd(p.ProcMTD)
	var bootParts []MtdPart
	for _, part := range parts {
		if isBootPartName(part.Name) {
			bootParts = append(bootParts, part)
		}
	}
	if len(bootParts) > 0 {
		bp := bootParts[0]
		for _, candidate := range bootParts {
			if strings.ToLower(candidate.Name) == "boot" {
				bp = candidate
				break
			}
		}
		det.BootPart = bp.Dev + " (" + bp.Name + ")"
		det.BootPartSize = bp.Size
		if det.Board.Mtd1Size > 0 && bp.Size != det.Board.Mtd1Size {
			return fmt.Errorf("boot 分区大小校验失败：设备 %s = %d KiB，但机型 %s 期望 %d KiB，已拒绝操作",
				bp.Name, bp.Size/1024, det.Board.Slug, det.Board.Mtd1Size/1024)
		}
	} else {
		det.Warning = "未能从 /proc/mtd 定位 boot/u-boot 分区，将由安装器内置逻辑进行分区校验"
	}
	if !det.FlashAllowed && det.BlockReason == "" {
		det.BlockReason = "当前机型被标记为不可刷写"
	}
	return nil
}

func DownloadBackupEnabled() bool { return true }
