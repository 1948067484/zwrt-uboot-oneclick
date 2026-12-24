package main

import (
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
	if got := installerFlashCommand(remote, true); !strings.Contains(got, "--flash") || !strings.Contains(got, "--force-board") {
		t.Fatalf("flash command missing force-board: %s", got)
	}
	if got := installerFlashCommand(remote, false); strings.Contains(got, "--force-board") {
		t.Fatalf("normal flash must not force-board: %s", got)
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
