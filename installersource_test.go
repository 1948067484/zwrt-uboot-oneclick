package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalInstallerOverrideAndValidation(t *testing.T) {
	defer clearActiveInstaller()
	data, err := installerBytes("g7615av5")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateInstallerImage(data); err != nil {
		t.Fatalf("embedded installer should validate: %v", err)
	}
	if err := validateInstallerImage([]byte("#!/bin/sh\necho hi\n")); err == nil {
		t.Fatal("script must not be accepted as ARM64 installer")
	}

	dir := t.TempDir()
	localPath := filepath.Join(dir, "zwrt-uboot-install-g7615av5")
	if err := os.WriteFile(localPath, data, 0644); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadLocalInstaller(localPath)
	if err != nil || len(loaded) != len(data) {
		t.Fatalf("loadLocalInstaller err=%v size=%d", err, len(loaded))
	}
	sel, err := setActiveLocalInstaller(localPath, loaded)
	if err != nil {
		t.Fatal(err)
	}
	if sel.Kind != installerKindLocal || sel.BoardSlug != "g7615av5" || sel.Size != len(data) || len(sel.SHA256) != 64 {
		t.Fatalf("unexpected selection: %+v", sel)
	}
	if got, err := installerBytesForSlug("g7615av5"); err != nil || len(got) != len(data) {
		t.Fatalf("same board override err=%v size=%d", err, len(got))
	}
	if _, err := installerBytesForSlug("sg350h"); err == nil || !strings.Contains(err.Error(), "对应机型 g7615av5") {
		t.Fatalf("cross-board local override must be rejected, got %v", err)
	}
	if err := validateInstallerSelectionForBoard("sg350h"); err == nil {
		t.Fatal("validateInstallerSelectionForBoard should reject mismatch")
	}
	if got, err := installerBytesForTest("sg350h"); err != nil || len(got) != len(data) {
		t.Fatalf("upload-only test should still get selected file, err=%v size=%d", err, len(got))
	}
	if label := installerSourceLabel("g7615av5"); !strings.Contains(label, "本地安装器") {
		t.Fatalf("unexpected label: %s", label)
	}
	clearActiveInstaller()
	embedded, err := installerBytesForSlug("g7615av5")
	if err != nil || len(embedded) != len(data) {
		t.Fatalf("revert to embedded failed: err=%v", err)
	}
}

func TestFetchLatestRemoteInstallerSuccess(t *testing.T) {
	defer clearActiveInstaller()
	data, err := installerBytes("g7615av5")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api":
			rel := githubRelease{
				TagName:     "zwrt-uboot-2027.01-test",
				Name:        "Test U-Boot Release",
				PublishedAt: time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC),
				Assets: []githubAsset{
					{Name: "zwrt-uboot-install-g7615av5", BrowserDownloadURL: srv.URL + "/asset", Size: int64(len(data))},
					{Name: "SHA256SUMS", BrowserDownloadURL: srv.URL + "/SHA256SUMS", Size: 100},
				},
			}
			_ = json.NewEncoder(w).Encode(rel)
		case "/SHA256SUMS":
			_, _ = w.Write([]byte(hash + "  ./installers/zwrt-uboot-install-g7615av5\n"))
		case "/asset":
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	minTime := time.Date(2026, 12, 25, 15, 23, 45, 0, time.UTC)
	res, got, err := fetchLatestRemoteInstaller("g7615av5", t.TempDir(), minTime, srv.URL+"/api", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(data) || res.SHA256 != hash || res.Size != len(data) || res.ReleaseTag != "zwrt-uboot-2027.01-test" {
		t.Fatalf("unexpected result: %+v size=%d", res, len(got))
	}
	saved, err := os.ReadFile(res.LocalPath)
	if err != nil || len(saved) != len(data) {
		t.Fatalf("cached file err=%v size=%d", err, len(saved))
	}
	if !strings.Contains(res.LocalPath, filepath.Join("zwrt-uboot-2027.01-test", "zwrt-uboot-install-g7615av5")) {
		t.Fatalf("unexpected cache path: %s", res.LocalPath)
	}
	if _, err := setActiveRemoteInstaller(res, got); err != nil {
		t.Fatal(err)
	}
	if label := installerSourceLabel("g7615av5"); !strings.Contains(label, "远程 Release zwrt-uboot-2027.01-test") {
		t.Fatalf("unexpected label: %s", label)
	}
	if _, err := installerBytesForSlug("sg350h"); err == nil {
		t.Fatal("remote g7615av5 installer must not be used for sg350h")
	}
}

func TestFetchLatestRemoteInstallerRejectsStaleRelease(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel := githubRelease{
			TagName:     "zwrt-uboot-old",
			PublishedAt: time.Date(2026, 12, 24, 5, 0, 0, 0, time.UTC),
			Assets:      []githubAsset{{Name: "zwrt-uboot-install-g7615av5", BrowserDownloadURL: srv.URL + "/asset"}},
		}
		_ = json.NewEncoder(w).Encode(rel)
	}))
	defer srv.Close()
	minTime := time.Date(2026, 12, 25, 7, 23, 45, 0, time.UTC)
	_, _, err := fetchLatestRemoteInstaller("g7615av5", t.TempDir(), minTime, srv.URL+"/api", srv.Client())
	if err == nil || !strings.Contains(err.Error(), "早于当前内置构建时间") || !strings.Contains(err.Error(), "已保留当前安装器") {
		t.Fatalf("expected stale-release rejection, got %v", err)
	}
}

func TestFetchLatestRemoteInstallerChecksumMismatch(t *testing.T) {
	data, err := installerBytes("g7615av5")
	if err != nil {
		t.Fatal(err)
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api":
			rel := githubRelease{
				TagName:     "zwrt-uboot-bad",
				PublishedAt: time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC),
				Assets: []githubAsset{
					{Name: "zwrt-uboot-install-g7615av5", BrowserDownloadURL: srv.URL + "/asset", Size: int64(len(data))},
					{Name: "SHA256SUMS", BrowserDownloadURL: srv.URL + "/SHA256SUMS"},
				},
			}
			_ = json.NewEncoder(w).Encode(rel)
		case "/SHA256SUMS":
			_, _ = w.Write([]byte(strings.Repeat("0", 64) + "  zwrt-uboot-install-g7615av5\n"))
		case "/asset":
			_, _ = w.Write(data)
		}
	}))
	defer srv.Close()
	_, _, err = fetchLatestRemoteInstaller("g7615av5", t.TempDir(), time.Time{}, srv.URL+"/api", srv.Client())
	if err == nil || !strings.Contains(err.Error(), "SHA256 不一致") {
		t.Fatalf("expected checksum mismatch, got %v", err)
	}
}

func TestParseChecksumForAsset(t *testing.T) {
	h := strings.Repeat("a", 64)
	got, err := parseChecksumForAsset("ignored\n"+h+"  *./installers/zwrt-uboot-install-g100\n", "zwrt-uboot-install-g100")
	if err != nil || got != h {
		t.Fatalf("got %q err=%v", got, err)
	}
	if _, err := parseChecksumForAsset(h+"  zwrt-uboot-install-sg350h\n", "zwrt-uboot-install-g100"); err == nil {
		t.Fatal("missing asset should error")
	}
}

type fakeUnknownBoardClient struct{}

func (fakeUnknownBoardClient) runCmd(cmd string, timeout time.Duration) (string, int, error) {
	switch {
	case strings.Contains(cmd, "device-tree/compatible"):
		return "acme,unknown-board-x1\x00zte,zx279133\x00", 0, nil
	case strings.Contains(cmd, "device-tree/model"):
		return "ACME Unknown Board X1\x00", 0, nil
	case strings.Contains(cmd, "/tmp/sysinfo/model"):
		return "ACME Unknown Board X1\x00", 0, nil
	case strings.Contains(cmd, "/tmp/sysinfo/board_name"):
		return "acme,unknown-board-x1\x00", 0, nil
	case strings.Contains(cmd, "/etc/openwrt_release"):
		return "DISTRIB_ID='ZWRT'\n", 0, nil
	case strings.Contains(cmd, "/etc/os-release"):
		return "ID=\"zwrt\"\n", 0, nil
	case strings.Contains(cmd, "/proc/mtd"):
		return "dev:    size   erasesize  name\nmtd0: 00300000 00020000 \"boot\"\nmtd1: 01000000 00020000 \"ubi\"\n", 0, nil
	case strings.Contains(cmd, "uname"):
		return "aarch64\x00", 0, nil
	default:
		return "", 0, nil
	}
}

func (fakeUnknownBoardClient) runStream(cmd string, timeout time.Duration, onLine func(string)) (string, int, error) {
	return "", 0, nil
}
func (fakeUnknownBoardClient) uploadFile(remotePath string, data []byte, timeout time.Duration) error {
	return nil
}
func (fakeUnknownBoardClient) downloadFile(remotePath string, timeout time.Duration) ([]byte, error) {
	return nil, nil
}
func (fakeUnknownBoardClient) close() error { return nil }

func TestCustomInstallerUnknownBoardMode(t *testing.T) {
	defer clearActiveInstaller()
	data, err := installerBytes("g7615av5")
	if err != nil {
		t.Fatal(err)
	}
	localPath := filepath.Join(t.TempDir(), "zwrt-uboot-install-acme-board-x1")
	if err := os.WriteFile(localPath, data, 0644); err != nil {
		t.Fatal(err)
	}
	sel, err := setActiveLocalInstaller(localPath, data)
	if err != nil {
		t.Fatal(err)
	}
	if sel.BoardSlug != "" {
		t.Fatalf("unknown filename should not map to a known board, got %q", sel.BoardSlug)
	}
	if _, err := detectDevice(fakeUnknownBoardClient{}, func(string, ...interface{}) {}); err == nil {
		t.Fatal("unknown board must be rejected when custom mode is disabled")
	}
	det, err := detectDeviceWithCustom(fakeUnknownBoardClient{}, func(string, ...interface{}) {}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !det.Custom || det.Board.Slug != customBoardSlug || det.Board.Model != "ACME Unknown Board X1" {
		t.Fatalf("unexpected custom detection: %+v", det)
	}
	if det.BootPart != "mtd0 (boot)" || det.BootPartSize != 3*1024*1024 || det.Board.Mtd1Size != 0 {
		t.Fatalf("unexpected custom boot info: %+v", det)
	}
	if err := validateStockForceMode(det); err != nil {
		t.Fatalf("custom detection should pass force-mode precheck: %v", err)
	}
	got, err := installerBytesForSlug(customBoardSlug)
	if err != nil || len(got) != len(data) {
		t.Fatalf("custom installer bytes err=%v size=%d", err, len(got))
	}
	if cmd := installerCheckCommand(remoteInstallerPath(customBoardSlug), true); !strings.Contains(cmd, "--check") || !strings.Contains(cmd, "--force-board") {
		t.Fatalf("unexpected custom check command: %s", cmd)
	}
	if cmd := installerFlashCommand(remoteInstallerPath(customBoardSlug), true, false); !strings.Contains(cmd, "--flash") || !strings.Contains(cmd, "--force-board") {
		t.Fatalf("unexpected custom flash command: %s", cmd)
	}
}
