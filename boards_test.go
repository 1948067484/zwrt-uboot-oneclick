package main

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestMatchG7615AV5(t *testing.T) {
	p := DeviceProbe{
		Compat:  []string{"zte,g7615av5", "zte,zxhn-g7615av5", "zte,zx279133"},
		DTModel: "ZTE ZXHN G7615AV5",
		Arch:    "aarch64",
		ProcMTD: "dev:    size   erasesize  name\nmtd0: 00300000 00020000 \"boot\"\nmtd1: 02000000 00020000 \"ubi\"\n",
	}
	det, err := MatchBoard(p)
	if err != nil {
		t.Fatal(err)
	}
	if det.Board.Slug != "g7615av5" {
		t.Fatalf("got %s", det.Board.Slug)
	}
	if err := ValidateDetection(det); err != nil {
		t.Fatal(err)
	}
	if det.BootPart != "mtd0 (boot)" || det.BootPartSize != 3*1024*1024 {
		t.Fatalf("boot part %+v", det)
	}
}

func TestMatchSG350HSizeMismatch(t *testing.T) {
	p := DeviceProbe{
		Compat:  []string{"star,sg350h", "zte,sg351-sg350-v1.1", "zte,zx279133"},
		DTModel: "STAR SG350H",
		Arch:    "aarch64",
		ProcMTD: "mtd0: 00300000 00020000 \"boot\"\n",
	}
	det, err := MatchBoard(p)
	if err != nil {
		t.Fatal(err)
	}
	if det.Board.Slug != "sg350h" {
		t.Fatalf("got %s", det.Board.Slug)
	}
	if err := ValidateDetection(det); err == nil {
		t.Fatalf("expected boot size mismatch, got nil")
	}
}

func TestAmbiguousHX5WithoutModel(t *testing.T) {
	p := DeviceProbe{Compat: []string{"zte,hx5-fm1pro", "zte,zx279132"}, Arch: "aarch64"}
	if _, err := MatchBoard(p); err == nil || !strings.Contains(err.Error(), "歧义") {
		t.Fatalf("expected ambiguity, got %v", err)
	}
}

func TestHX5VariantsResolvedByModel(t *testing.T) {
	p1 := DeviceProbe{Compat: []string{"zte,hx5-fm1pro", "zte,zx279132"}, DTModel: "ZTE ZXHN HX5-FM1Pro", Arch: "aarch64"}
	d1, err := MatchBoard(p1)
	if err != nil {
		t.Fatal(err)
	}
	if d1.Board.Slug != "zte_hx5_fm1pro" {
		t.Fatalf("p1 got %s", d1.Board.Slug)
	}
	p2 := DeviceProbe{Compat: []string{"zte,hx5-fm1pro", "zte,zx279132"}, DTModel: "CMCC FTTR HX5-FM1Pro (vid=155)", Arch: "aarch64"}
	d2, err := MatchBoard(p2)
	if err != nil {
		t.Fatal(err)
	}
	if d2.Board.Slug != "g7615" {
		t.Fatalf("p2 got %s", d2.Board.Slug)
	}
}

func TestModelFallbackFromStock(t *testing.T) {
	p := DeviceProbe{
		Compat:  []string{"zte,zx279133"},
		DTModel: "ZTE ZXHN F7005MV3",
		Arch:    "aarch64",
		ProcMTD: "mtd0: 00300000 00020000 \"u-boot\"\n",
	}
	det, err := MatchBoard(p)
	if err != nil {
		t.Fatal(err)
	}
	if det.Board.Slug != "f7005mv3" {
		t.Fatalf("got %s reason=%s", det.Board.Slug, det.MatchReason)
	}
	if err := ValidateDetection(det); err != nil {
		t.Fatal(err)
	}
}

func TestInstallAssetsEmbedded(t *testing.T) {
	for _, b := range boards {
		h, n, err := installerSHA256(b.Slug)
		if err != nil || n < 500000 || len(h) != 64 {
			t.Fatalf("asset for %s invalid: err=%v size=%d hash=%q", b.Slug, err, n, h)
		}
	}
}

func TestStockForceModeCommands(t *testing.T) {
	remote := "/tmp/zwrt-uboot-install-f7005mv3"
	if got := installerCheckCommand(remote, true); !strings.Contains(got, "--check") || !strings.Contains(got, "--force-board") {
		t.Fatalf("check command missing force-board: %s", got)
	}
	if got := installerFlashCommand(remote, true, false); !strings.Contains(got, "--flash") || !strings.Contains(got, "--force-board") {
		t.Fatalf("flash command missing force-board: %s", got)
	}
	if got := installerFlashCommand(remote, false, false); strings.Contains(got, "--force-board") {
		t.Fatalf("normal flash must not force-board: %s", got)
	}
	if got := installerFlashCommand(remote, true, true); !strings.Contains(got, "--force-bootzpon") {
		t.Fatalf("flash command missing force-bootzpon: %s", got)
	}
	p := DeviceProbe{
		Compat:  []string{"zte,133"},
		DTModel: "ZTE ZXHN F7005MV3",
		Arch:    "aarch64",
		ProcMTD: "mtd0: 00300000 00020000 \"boot\"\n",
	}
	det := detectionForBoard(boardBySlug["f7005mv3"], p, "manual")
	if err := ValidateDetection(det); err != nil {
		t.Fatal(err)
	}
	if !IsStockFirmware(p) {
		t.Fatalf("expected stock firmware without openwrt_release")
	}
	if err := validateStockForceMode(det); err != nil {
		t.Fatal(err)
	}
	p.ProcMTD = "mtd0: 02000000 00020000 \"boot\"\n"
	det = detectionForBoard(boardBySlug["f7005mv3"], p, "manual")
	if err := ValidateDetection(det); err == nil {
		t.Fatalf("expected boot size mismatch")
	}
}

func TestCleanDeviceTextStripsNUL(t *testing.T) {
	if got := cleanDeviceText("ZTE ZXHN G7615AV5\x00"); got != "ZTE ZXHN G7615AV5" {
		t.Fatalf("cleanDeviceText got %q", got)
	}
}

type fakeNULProbeClient struct{}

func (fakeNULProbeClient) runCmd(cmd string, timeout time.Duration) (string, int, error) {
	switch {
	case strings.Contains(cmd, "device-tree/compatible"):
		return "zte,g7615av5\x00zte,zxhn-g7615av5\x00zte,zx279133\x00", 0, nil
	case strings.Contains(cmd, "device-tree/model"):
		return "ZTE ZXHN G7615AV5\x00", 0, nil
	case strings.Contains(cmd, "/tmp/sysinfo/model"):
		return "ZTE ZXHN G7615AV5\x00", 0, nil
	case strings.Contains(cmd, "/tmp/sysinfo/board_name"):
		return "zte,g7615av5\x00", 0, nil
	case strings.Contains(cmd, "uname -m"):
		return "aarch64\x00", 0, nil
	default:
		return "", 0, nil
	}
}

func (fakeNULProbeClient) runStream(cmd string, timeout time.Duration, onLine func(string)) (string, int, error) {
	return "", 0, nil
}
func (fakeNULProbeClient) uploadFile(remotePath string, data []byte, timeout time.Duration) error {
	return nil
}
func (fakeNULProbeClient) downloadFile(remotePath string, timeout time.Duration) ([]byte, error) {
	return nil, nil
}
func (fakeNULProbeClient) close() error { return nil }

func TestFetchProbeStripsNUL(t *testing.T) {
	p, err := fetchProbe(fakeNULProbeClient{}, func(string, ...interface{}) {})
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{
		"CompatRaw":      p.CompatRaw,
		"DTModel":        p.DTModel,
		"SysModel":       p.SysModel,
		"SysBoardName":   p.SysBoardName,
		"OpenWrtRelease": p.OpenWrtRelease,
		"ProcMTD":        p.ProcMTD,
		"Arch":           p.Arch,
		"UbusBoard":      p.UbusBoard,
		"UbusModel":      p.UbusModel,
	}
	for name, v := range values {
		if strings.IndexByte(v, 0) >= 0 {
			t.Fatalf("%s still contains NUL: %q", name, v)
		}
	}
	for _, v := range p.Compat {
		if strings.IndexByte(v, 0) >= 0 {
			t.Fatalf("Compat contains NUL: %q", v)
		}
	}
	if p.DTModel != "ZTE ZXHN G7615AV5" || p.Arch != "aarch64" || len(p.Compat) != 3 {
		t.Fatalf("unexpected probe: %+v", p)
	}
}

type flakyArchClient struct {
	unameMCalls int
	failCount   int
	unameAOut   string
}

func (c *flakyArchClient) runCmd(cmd string, timeout time.Duration) (string, int, error) {
	if cmd == "uname -m 2>/dev/null" {
		c.unameMCalls++
		if c.unameMCalls <= c.failCount {
			return "", 1, nil
		}
		return "aarch64\n", 0, nil
	}
	if strings.Contains(cmd, "uname -a") {
		return c.unameAOut, 0, nil
	}
	if strings.Contains(cmd, "uname -m") {
		return "", 1, nil
	}
	return fakeNULProbeClient{}.runCmd(cmd, timeout)
}
func (c *flakyArchClient) runStream(cmd string, timeout time.Duration, onLine func(string)) (string, int, error) {
	return "", 0, nil
}
func (c *flakyArchClient) uploadFile(remotePath string, data []byte, timeout time.Duration) error {
	return nil
}
func (c *flakyArchClient) downloadFile(remotePath string, timeout time.Duration) ([]byte, error) {
	return nil, nil
}
func (c *flakyArchClient) close() error { return nil }

func TestFetchProbeRetriesTransientEmptyUname(t *testing.T) {
	c := &flakyArchClient{failCount: 2}
	p, err := fetchProbe(c, func(string, ...interface{}) {})
	if err != nil {
		t.Fatal(err)
	}
	if p.Arch != "aarch64" {
		t.Fatalf("expected retry to recover aarch64, got %q", p.Arch)
	}
	if c.unameMCalls != 3 {
		t.Fatalf("expected 3 uname -m attempts, got %d", c.unameMCalls)
	}
}

func TestFetchProbeFallsBackToUnameAll(t *testing.T) {
	c := &flakyArchClient{failCount: 100, unameAOut: "Linux ZTE 4.19.90 #1 SMP PREEMPT aarch64 GNU/Linux\n"}
	p, err := fetchProbe(c, func(string, ...interface{}) {})
	if err != nil {
		t.Fatal(err)
	}
	if p.Arch != "aarch64" {
		t.Fatalf("expected uname -a fallback aarch64, got %q", p.Arch)
	}
}

func TestNormalizeArchOutput(t *testing.T) {
	cases := map[string]string{
		"aarch64\n":                        "aarch64",
		"arm64\x00":                        "arm64",
		"Linux ZTE 5.10 aarch64 GNU/Linux": "aarch64",
		"x86_64\n":                         "x86_64",
		"garbage with spaces without arch": "",
	}
	for in, want := range cases {
		if got := normalizeArchOutput(in); got != want {
			t.Fatalf("normalizeArchOutput(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsStockFirmwareRecognizesZWRTRelease(t *testing.T) {
	p := DeviceProbe{OpenWrtRelease: "DISTRIB_ID='ZWRT'\nDISTRIB_RELEASE='25.12-SNAPSHOT'\nDISTRIB_DESCRIPTION='ZWRT 25.12-SNAPSHOT r0-e7de2b0'\n"}
	if IsStockFirmware(p) {
		t.Fatalf("ZWRT openwrt_release was misclassified as stock: %q", p.OpenWrtRelease)
	}
	if SystemTypeLabel(p) != "ZWRT 固件" {
		t.Fatalf("unexpected ZWRT label: %q", SystemTypeLabel(p))
	}
}

func TestIsStockFirmwareRecognizesOSReleaseFallback(t *testing.T) {
	p := DeviceProbe{OSRelease: "NAME=\"ZWRT\"\nID=\"zwrt\"\nPRETTY_NAME=\"ZWRT 25.12-SNAPSHOT\"\n"}
	if IsStockFirmware(p) {
		t.Fatalf("ZWRT os-release fallback was misclassified as stock")
	}
	if !IsStockFirmware(DeviceProbe{}) {
		t.Fatalf("empty release should be treated as stock")
	}
}

func TestEmbeddedMtdRWModule(t *testing.T) {
	if len(embeddedMtdRW) < 2000 {
		t.Fatalf("embedded mtd-rw.ko too small: %d", len(embeddedMtdRW))
	}
	if got := embeddedMtdRWKernel(); got != "7.3.10" {
		t.Fatalf("embedded mtd-rw.ko vermagic kernel = %q, want 7.3.10", got)
	}
	sum := sha256.Sum256(embeddedMtdRW)
	want := "e93efa27afb677c564bdf9a53cbdc1aedfbb3e942ed100a141aab62f25faa4c4"
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("embedded mtd-rw.ko sha256 = %s, want %s", got, want)
	}
	ef, err := elf.NewFile(bytes.NewReader(embeddedMtdRW))
	if err != nil {
		t.Fatal(err)
	}
	sec := ef.Section(".gnu.linkonce.this_module")
	if sec == nil || sec.Size != 0x2c0 {
		t.Fatalf("embedded mtd-rw.ko struct module section = %v, want size 0x2c0 (matches SG350H 7.3.10 kernel modules)", sec)
	}
}

type kernelProbeClient struct {
	kernel string
}

func (c kernelProbeClient) runCmd(cmd string, timeout time.Duration) (string, int, error) {
	if strings.Contains(cmd, "uname -r") {
		return c.kernel + "\n", 0, nil
	}
	return fakeNULProbeClient{}.runCmd(cmd, timeout)
}
func (c kernelProbeClient) runStream(cmd string, timeout time.Duration, onLine func(string)) (string, int, error) {
	return "", 0, nil
}
func (c kernelProbeClient) uploadFile(remotePath string, data []byte, timeout time.Duration) error {
	return nil
}
func (c kernelProbeClient) downloadFile(remotePath string, timeout time.Duration) ([]byte, error) {
	return nil, nil
}
func (c kernelProbeClient) close() error { return nil }

func TestChooseMtdRWMatchesKernel(t *testing.T) {
	data, source := chooseMtdRW(kernelProbeClient{kernel: "7.3.10"}, func(string, ...interface{}) {})
	if len(data) == 0 || source != "内置" {
		t.Fatalf("expected embedded module for 7.3.10, got len=%d source=%q", len(data), source)
	}
	var logs []string
	data, source = chooseMtdRW(kernelProbeClient{kernel: "5.4.0"}, func(f string, a ...interface{}) {
		logs = append(logs, fmt.Sprintf(f, a...))
	})
	if len(data) != 0 || source != "" {
		t.Fatalf("expected embedded module skipped for 5.4.0, got len=%d source=%q", len(data), source)
	}
	if len(logs) == 0 || !strings.Contains(logs[0], "5.4.0") {
		t.Fatalf("expected mismatch log, got %v", logs)
	}
}

func TestLatestInstallerAssetsImported(t *testing.T) {
	want := map[string]string{
		"sg350h": "da69ff54f9d4f8b8fffec6d580bdc9da3fd7b9d1eb3b7fe44cb9f45ba6ff7ad9",
		"sg651h": "940a529c828f5d4d0498aee4aa7d7ff96def3e8e4fd4d95139b76875d23c3e6e",
		"g100":   "5636cb989223c0ce1ca3c0d701b85808c487c664ac063d94cbd13c2bb0a7e99c",
	}
	for slug, hash := range want {
		got, _, err := installerSHA256(slug)
		if err != nil || got != hash {
			t.Fatalf("installer %s hash = %q err=%v, want %q", slug, got, err, hash)
		}
	}
}

func TestBootReadOnlyDetectionIgnoresAuditModeText(t *testing.T) {
	stockPass := "Target MTD : /dev/mtd0 (name='boot', size=2048 KiB, rw=YES, bad_blks=0)\n[CHECK PASS] Audit succeeded cleanly (read-only mode, 0 bytes written).\n"
	if bootIsReadOnly(stockPass) {
		t.Fatalf("rw=YES + audit 'read-only mode' must not trigger mtd-rw unlock")
	}
	zwrtLocked := "Target MTD : /dev/mtd0 (name='boot', size=2048 KiB, rw=NO(read-only), bad_blks=0)\n[CHECK PASS] Audit succeeded cleanly (read-only mode, 0 bytes written).\n[READ-ONLY MTD] /dev/mtd0 ('boot') is locked read-only by the running kernel.\n"
	if !bootIsReadOnly(zwrtLocked) {
		t.Fatalf("rw=NO must trigger mtd-rw unlock")
	}
}

type brokenUnameStockClient struct {
	cpuInfo string
	elfHex  string
}

func (c brokenUnameStockClient) runCmd(cmd string, timeout time.Duration) (string, int, error) {
	switch {
	case strings.Contains(cmd, "uname"):
		return "", 0, nil
	case strings.Contains(cmd, "/proc/cpuinfo"):
		return c.cpuInfo, 0, nil
	case strings.Contains(cmd, "od -An -tx1"):
		return c.elfHex, 0, nil
	default:
		return fakeNULProbeClient{}.runCmd(cmd, timeout)
	}
}
func (c brokenUnameStockClient) runStream(cmd string, timeout time.Duration, onLine func(string)) (string, int, error) {
	return "", 0, nil
}
func (c brokenUnameStockClient) uploadFile(remotePath string, data []byte, timeout time.Duration) error {
	return nil
}
func (c brokenUnameStockClient) downloadFile(remotePath string, timeout time.Duration) ([]byte, error) {
	return nil, nil
}
func (c brokenUnameStockClient) close() error { return nil }

func TestFetchProbeFallsBackToProcCpuInfoWhenUnameEmpty(t *testing.T) {
	c := brokenUnameStockClient{cpuInfo: "processor : 0\nBogoMIPS : 50.00\nCPU implementer : 0x41\nCPU architecture: 8\nCPU part : 0xd03\n"}
	p, err := fetchProbe(c, func(string, ...interface{}) {})
	if err != nil {
		t.Fatal(err)
	}
	if p.Arch != "aarch64" {
		t.Fatalf("expected cpuinfo CPU architecture 8 => aarch64, got %q", p.Arch)
	}
}

func TestFetchProbeFallsBackToELFHeaderWhenUnameAndCpuInfoEmpty(t *testing.T) {
	// AArch64 little-endian ELF header: 7f 45 4c 46 02 01 01 00 ... e_machine=0x00b7 at offset 18.
	c := brokenUnameStockClient{elfHex: "7f 45 4c 46 02 01 01 00 00 00 00 00 00 00 00 00 02 00 b7 00"}
	p, err := fetchProbe(c, func(string, ...interface{}) {})
	if err != nil {
		t.Fatal(err)
	}
	if p.Arch != "aarch64" {
		t.Fatalf("expected ELF e_machine 183 => aarch64, got %q", p.Arch)
	}
}

func TestStockG7615V1BrokenUnameManualModePasses(t *testing.T) {
	c := brokenUnameStockClient{
		cpuInfo: "processor : 0\nCPU architecture: 8\n",
	}
	p, err := fetchProbe(c, func(string, ...interface{}) {})
	if err != nil {
		t.Fatal(err)
	}
	p.DTModel = "ZTE 132S"
	p.ProcMTD = "mtd0: 10000000 00020000 \"whole flash\"\nmtd1: 00300000 00020000 \"u-boot\"\n"
	det := detectionForBoard(boardBySlug["g7615"], *p, "手动指定（原厂固件模式）")
	if err := ValidateDetection(det); err != nil {
		t.Fatal(err)
	}
	if det.BootPart != "mtd1 (u-boot)" || det.BootPartSize != 3145728 {
		t.Fatalf("unexpected boot part: %q %d", det.BootPart, det.BootPartSize)
	}
	if err := validateStockForceMode(det); err != nil {
		t.Fatalf("stock G7615 V1 should pass: %v", err)
	}
}

func TestResolveManualBoardIndexPrefersDisplayedSelection(t *testing.T) {
	var g7615Idx int
	for i, b := range boards {
		if b.Slug == "g7615" {
			g7615Idx = i + 1
			break
		}
	}
	if g7615Idx == 0 {
		t.Fatal("g7615 board missing")
	}
	g7615 := boards[g7615Idx-1]
	label := g7615.Slug + " — " + g7615.Model

	if got := resolveManualBoardIndex(0, label); got != g7615Idx {
		t.Fatalf("stale index 0 with displayed %q should resolve to %d, got %d", label, g7615Idx, got)
	}
	if got := resolveManualBoardIndex(-1, label); got != g7615Idx {
		t.Fatalf("text fallback failed: got %d, want %d", got, g7615Idx)
	}
	if got := resolveManualBoardIndex(g7615Idx, "自动识别（推荐）"); got != 0 {
		t.Fatalf("auto label should resolve to 0, got %d", got)
	}
	if got := resolveManualBoardIndex(g7615Idx, ""); got != g7615Idx {
		t.Fatalf("empty text should fall back to current index, got %d", got)
	}
}

func TestStockG7615V1Zte132SAutoMatches(t *testing.T) {
	p := DeviceProbe{
		DTModel: "ZTE 132S",
		Arch:    "aarch64",
		ProcMTD: `dev:    size   erasesize  name
mtd0: 10000000 00020000 "whole flash"
mtd1: 00300000 00020000 "u-boot"
mtd2: 00200000 00020000 "others"
mtd3: 00400000 00020000 "parameter tags"
mtd4: 00400000 00020000 "wlan"
mtd5: 00800000 00020000 "usercfg"
mtd6: 01000000 00020000 "framework"
mtd7: 01000000 00020000 "framework1"
mtd8: 00200000 00020000 "dbus"
mtd9: 03000000 00020000 "kernel1"
mtd10: 03000000 00020000 "kernel2"
mtd11: 06800000 00020000 "plugin_data"
mtd12: 02420000 00020000 "rootfs1"
mtd13: 02b20000 00020000 "rootfs2"`,
	}
	det, err := MatchBoard(p)
	if err != nil {
		t.Fatalf("ZTE 132S G7615 V1 stock layout should auto match: %v", err)
	}
	if det.Board.Slug != "g7615" {
		t.Fatalf("got %s, want g7615", det.Board.Slug)
	}
	if err := ValidateDetection(det); err != nil {
		t.Fatal(err)
	}
	if err := validateStockForceMode(det); err != nil {
		t.Fatal(err)
	}
	p.DTModel = "ZTE 132S"
	p.ProcMTD = "mtd0: 10000000 00020000 \"whole flash\"\nmtd1: 00300000 00020000 \"u-boot\"\n"
	if _, err := MatchBoard(p); err == nil {
		t.Fatal("generic ZTE 132S without full G7615 V1 layout must not auto match")
	}
}

func TestInstallerSuccessMarkers(t *testing.T) {
	normalFlash := "[3/4] Full-partition read-back verification...\n" +
		"  [OK] 100% byte-for-byte verified (1024 KiB, sha256=abc)\n\n" +
		"[4/4] DONE! ZWRT U-Boot installed safely (recovery WebUI: http://192.168.1.1).\n"
	hookFlash := "[3/4] Full-partition read-back verification...\n" +
		"  [OK] 100% byte-for-byte verified (1024 KiB, sha256=abc)\n\n" +
		"[4/4] DONE! ZWRT U-Boot + 22B bootzpon hook + env (ub_a/ub_b/o/bootdelay=3) installed!\n" +
		"      Next reboot boots directly into ZWRT U-Boot (WebUI: http://192.168.1.1).\n"

	if !installerFlashSucceeded(normalFlash, 0) {
		t.Fatal("normal flash success output rejected")
	}
	if !installerFlashSucceeded(hookFlash, 0) {
		t.Fatal("bootzpon hook flash success output rejected")
	}
	if installerFlashSucceeded(hookFlash, 1) {
		t.Fatal("non-zero exit must fail")
	}
	if installerFlashSucceeded("[1/4] Writing...\n", 0) {
		t.Fatal("missing DONE marker must fail")
	}

	normalUninstall := "[4/4] DONE! ZWRT U-Boot uninstalled and original bootcmd restored.\n"
	hookUninstall := "[4/4] DONE! ZWRT U-Boot uninstalled and original Stage-2 bootzpon + env restored.\n"
	if !installerUninstallSucceeded(normalUninstall, 0) {
		t.Fatal("normal uninstall success output rejected")
	}
	if !installerUninstallSucceeded(hookUninstall, 0) {
		t.Fatal("bootzpon hook uninstall success output rejected")
	}
	if installerUninstallSucceeded(hookUninstall, 1) {
		t.Fatal("non-zero exit must fail for uninstall")
	}
	if installerUninstallSucceeded("[4/4] DONE! unknown output\n", 0) {
		t.Fatal("unknown uninstall DONE text must fail")
	}
}
