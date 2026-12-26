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
