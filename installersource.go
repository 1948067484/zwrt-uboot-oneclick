package main

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	installerKindLocal   = "local"
	installerKindRemote  = "remote"
	latestReleaseAPIURL  = "https://api.github.com/repos/1948067484/zwrt-uboot/releases/latest"
	maxInstallerBytes    = 64 << 20
	maxReleaseJSONBytes  = 4 << 20
	maxChecksumsBytes    = 1 << 20
	installerHTTPTimeout = 90 * time.Second
)

// InstallerSelection describes the installer currently chosen by the user.
// Kind is empty when the per-board embedded installer is active.
type InstallerSelection struct {
	Kind        string
	Path        string
	DisplayName string
	BoardSlug   string
	ReleaseTag  string
	ReleaseURL  string
	PublishedAt time.Time
	SHA256      string
	Size        int
}

type activeInstallerState struct {
	selection InstallerSelection
	data      []byte
}

var (
	activeInstallerMu sync.RWMutex
	activeInstaller   *activeInstallerState
	tagUnsafeChars    = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

// RemoteInstallerResult describes a downloaded release installer.
type RemoteInstallerResult struct {
	Slug        string
	ReleaseTag  string
	ReleaseName string
	PublishedAt time.Time
	AssetName   string
	AssetURL    string
	LocalPath   string
	SHA256      string
	Size        int
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	PublishedAt time.Time     `json:"published_at"`
	Assets      []githubAsset `json:"assets"`
}

func installerDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// validateInstallerImage checks that data is a Linux ARM64 ELF executable,
// which is the format produced by zwrt-uboot's build_installer.sh.
func validateInstallerImage(data []byte) error {
	if len(data) < 64 {
		return fmt.Errorf("安装器文件过小（%d 字节），不是有效的 ARM64 ELF 安装器", len(data))
	}
	if len(data) > maxInstallerBytes {
		return fmt.Errorf("安装器文件过大（%d 字节，上限 %d 字节）", len(data), maxInstallerBytes)
	}
	if !bytes.Equal(data[:4], []byte{0x7f, 'E', 'L', 'F'}) {
		return errors.New("安装器不是 ELF 可执行文件（文件头缺少 ELF 标识）")
	}
	if elf.Class(data[4]) != elf.ELFCLASS64 {
		return errors.New("安装器不是 64 位 ELF 可执行文件")
	}
	if elf.Data(data[5]) != elf.ELFDATA2LSB {
		return errors.New("安装器不是小端 ELF 可执行文件")
	}
	machine := elf.Machine(binary.LittleEndian.Uint16(data[18:20]))
	if machine != elf.EM_AARCH64 {
		return fmt.Errorf("安装器架构不是 ARM64（e_machine=%v），拒绝使用", machine)
	}
	return nil
}

// loadLocalInstaller reads and validates a user-selected installer file.
func loadLocalInstaller(filePath string) ([]byte, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return nil, fmt.Errorf("读取本地安装器失败：%w", err)
	}
	if info.IsDir() {
		return nil, errors.New("选择的是文件夹，请选择单文件安装器")
	}
	if info.Size() <= 0 {
		return nil, errors.New("本地安装器文件为空")
	}
	if info.Size() > maxInstallerBytes {
		return nil, fmt.Errorf("本地安装器过大（%d 字节，上限 %d 字节）", info.Size(), maxInstallerBytes)
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("读取本地安装器失败：%w", err)
	}
	if err := validateInstallerImage(data); err != nil {
		return nil, err
	}
	return data, nil
}

func inferBoardSlugFromInstallerName(filePath string) string {
	base := filepath.Base(filePath)
	const prefix = "zwrt-uboot-install-"
	if !strings.HasPrefix(base, prefix) {
		return ""
	}
	slug := strings.TrimPrefix(base, prefix)
	if _, ok := boardBySlug[slug]; ok {
		return slug
	}
	return ""
}

func setActiveLocalInstaller(filePath string, data []byte) (InstallerSelection, error) {
	if err := validateInstallerImage(data); err != nil {
		return InstallerSelection{}, err
	}
	sel := InstallerSelection{
		Kind:        installerKindLocal,
		Path:        filePath,
		DisplayName: filepath.Base(filePath),
		BoardSlug:   inferBoardSlugFromInstallerName(filePath),
		SHA256:      installerDigest(data),
		Size:        len(data),
	}
	activeInstallerMu.Lock()
	activeInstaller = &activeInstallerState{selection: sel, data: data}
	activeInstallerMu.Unlock()
	return sel, nil
}

func setActiveRemoteInstaller(res *RemoteInstallerResult, data []byte) (InstallerSelection, error) {
	if res == nil {
		return InstallerSelection{}, errors.New("远程安装器结果为空")
	}
	if err := validateInstallerImage(data); err != nil {
		return InstallerSelection{}, err
	}
	if got := installerDigest(data); !strings.EqualFold(got, res.SHA256) {
		return InstallerSelection{}, fmt.Errorf("远程安装器 SHA256 不一致：got=%s want=%s", got, res.SHA256)
	}
	sel := InstallerSelection{
		Kind:        installerKindRemote,
		Path:        res.LocalPath,
		DisplayName: res.AssetName,
		BoardSlug:   res.Slug,
		ReleaseTag:  res.ReleaseTag,
		ReleaseURL:  res.AssetURL,
		PublishedAt: res.PublishedAt,
		SHA256:      res.SHA256,
		Size:        len(data),
	}
	activeInstallerMu.Lock()
	activeInstaller = &activeInstallerState{selection: sel, data: data}
	activeInstallerMu.Unlock()
	return sel, nil
}

func clearActiveInstaller() {
	activeInstallerMu.Lock()
	activeInstaller = nil
	activeInstallerMu.Unlock()
}

func getActiveInstaller() (InstallerSelection, []byte, bool) {
	activeInstallerMu.RLock()
	defer activeInstallerMu.RUnlock()
	if activeInstaller == nil {
		return InstallerSelection{}, nil, false
	}
	return activeInstaller.selection, activeInstaller.data, true
}

func validateInstallerSelectionForBoard(slug string) error {
	sel, _, ok := getActiveInstaller()
	if !ok || sel.BoardSlug == "" || sel.BoardSlug == slug {
		return nil
	}
	return fmt.Errorf("当前选择的安装器对应机型 %s（%s），但目标设备识别为 %s；请选择对应机型的本地/远程安装器，或点击“恢复内置安装器”", sel.BoardSlug, sel.DisplayName, slug)
}

// installerBytesForSlug returns the active override when compatible, otherwise
// the embedded installer for slug.
func installerBytesForSlug(slug string) ([]byte, error) {
	if slug == customBoardSlug {
		sel, data, ok := getActiveInstaller()
		if !ok || sel.Kind != installerKindLocal {
			return nil, errors.New("自定义安装器模式未启用：请先选择本地 ARM64 安装器")
		}
		return data, nil
	}
	if _, ok := boardBySlug[slug]; !ok {
		return nil, fmt.Errorf("未知机型: %s", slug)
	}
	sel, data, ok := getActiveInstaller()
	if !ok {
		return installerBytes(slug)
	}
	if sel.BoardSlug != "" && sel.BoardSlug != slug {
		return nil, fmt.Errorf("当前选择的安装器对应机型 %s（%s），但目标设备识别为 %s；请选择对应机型的本地/远程安装器，或点击“恢复内置安装器”", sel.BoardSlug, sel.DisplayName, slug)
	}
	return data, nil
}

// installerBytesForTest returns the active override without enforcing a board
// slug match; used by “仅测试上传” which explicitly does not identify a board.
func installerBytesForTest(slug string) ([]byte, error) {
	if _, data, ok := getActiveInstaller(); ok {
		return data, nil
	}
	return installerBytes(slug)
}

// installerSourceLabel returns a human-readable description of the active
// installer for logs and confirmation prompts.
func installerSourceLabel(slug string) string {
	sel, _, ok := getActiveInstaller()
	if !ok {
		return "内嵌安装器 zwrt-uboot-install-" + slug
	}
	if sel.Kind == installerKindLocal {
		return fmt.Sprintf("本地安装器 %s", sel.DisplayName)
	}
	return fmt.Sprintf("远程 Release %s 安装器 %s", sel.ReleaseTag, sel.DisplayName)
}

func sanitizeCachePart(s string) string {
	s = strings.TrimSpace(s)
	s = tagUnsafeChars.ReplaceAllString(s, "_")
	s = strings.Trim(s, "._")
	if s == "" {
		s = "latest"
	}
	return s
}

func httpGetBytes(client *http.Client, url string, maxBytes int64, accept string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "zwrt-uboot-oneclick")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		hint := ""
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
			hint = "（GitHub API 可能已触发匿名访问限流，请稍后再试）"
		}
		return nil, fmt.Errorf("HTTP %d%s：%s", resp.StatusCode, hint, strings.TrimSpace(string(body)))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("远程响应超过上限（%d 字节）", maxBytes)
	}
	return data, nil
}

func parseChecksumForAsset(checksums, assetName string) (string, error) {
	for _, line := range strings.Split(checksums, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != 64 {
			continue
		}
		if _, err := hex.DecodeString(sum); err != nil {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if path.Base(strings.ReplaceAll(name, "\\", "/")) != assetName {
			continue
		}
		return sum, nil
	}
	return "", fmt.Errorf("SHA256SUMS 中未找到 %s 的校验值", assetName)
}

// fetchLatestRemoteInstaller fetches the latest GitHub Release for the
// configured U-Boot repository, verifies SHA256SUMS and the ARM64 ELF format,
// then stores the installer under cacheRoot/<release-tag>/. If minPublishedAt
// is non-zero, a release published earlier than it is rejected so an embedded
// newer build is not silently downgraded.
func fetchLatestRemoteInstaller(slug, cacheRoot string, minPublishedAt time.Time, apiURL string, client *http.Client) (*RemoteInstallerResult, []byte, error) {
	if _, ok := boardBySlug[slug]; !ok {
		return nil, nil, fmt.Errorf("未知机型: %s", slug)
	}
	if strings.TrimSpace(cacheRoot) == "" {
		return nil, nil, errors.New("远程安装器缓存目录为空")
	}
	if strings.TrimSpace(apiURL) == "" {
		apiURL = latestReleaseAPIURL
	}
	if client == nil {
		client = &http.Client{Timeout: installerHTTPTimeout}
	}

	raw, err := httpGetBytes(client, apiURL, maxReleaseJSONBytes, "application/vnd.github+json")
	if err != nil {
		return nil, nil, fmt.Errorf("查询 GitHub 最新 Release 失败：%w", err)
	}
	var rel githubRelease
	if err := json.Unmarshal(raw, &rel); err != nil {
		return nil, nil, fmt.Errorf("解析 GitHub Release 信息失败：%w", err)
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return nil, nil, errors.New("GitHub Release 返回内容缺少 tag_name")
	}
	if rel.PublishedAt.IsZero() {
		return nil, nil, fmt.Errorf("Release %s 缺少发布时间，无法判断是否比内置构建更新", rel.TagName)
	}
	if !minPublishedAt.IsZero() && rel.PublishedAt.Before(minPublishedAt) {
		return nil, nil, fmt.Errorf("远程最新 Release %s 发布于 %s，早于当前内置构建时间 %s，没有更新的远程安装器；已保留当前安装器", rel.TagName, rel.PublishedAt.Local().Format("2006-01-02 15:04:05 MST"), minPublishedAt.Local().Format("2006-01-02 15:04:05 MST"))
	}

	assetName := "zwrt-uboot-install-" + slug
	var asset, sumsAsset *githubAsset
	for i := range rel.Assets {
		a := &rel.Assets[i]
		if a.Name == assetName {
			asset = a
		}
		if strings.EqualFold(a.Name, "SHA256SUMS") {
			sumsAsset = a
		}
	}
	if asset == nil {
		return nil, nil, fmt.Errorf("最新 Release %s 未包含机型 %s 的安装器 %s", rel.TagName, slug, assetName)
	}
	if asset.BrowserDownloadURL == "" {
		return nil, nil, fmt.Errorf("Release %s 中的 %s 缺少下载地址", rel.TagName, assetName)
	}
	if asset.Size > maxInstallerBytes {
		return nil, nil, fmt.Errorf("远程安装器声明大小 %d 字节超过上限 %d 字节", asset.Size, maxInstallerBytes)
	}
	if sumsAsset == nil || sumsAsset.BrowserDownloadURL == "" {
		return nil, nil, fmt.Errorf("最新 Release %s 缺少 SHA256SUMS，无法校验安装器完整性", rel.TagName)
	}

	sumsRaw, err := httpGetBytes(client, sumsAsset.BrowserDownloadURL, maxChecksumsBytes, "")
	if err != nil {
		return nil, nil, fmt.Errorf("下载 SHA256SUMS 失败：%w", err)
	}
	wantHash, err := parseChecksumForAsset(string(sumsRaw), assetName)
	if err != nil {
		return nil, nil, fmt.Errorf("Release %s：%w", rel.TagName, err)
	}

	data, err := httpGetBytes(client, asset.BrowserDownloadURL, maxInstallerBytes, "application/octet-stream")
	if err != nil {
		return nil, nil, fmt.Errorf("下载远程安装器 %s 失败：%w", assetName, err)
	}
	if asset.Size > 0 && int64(len(data)) != asset.Size {
		return nil, nil, fmt.Errorf("远程安装器大小不一致：got=%d want=%d", len(data), asset.Size)
	}
	gotHash := installerDigest(data)
	if !strings.EqualFold(gotHash, wantHash) {
		return nil, nil, fmt.Errorf("远程安装器 SHA256 不一致：got=%s want=%s", gotHash, wantHash)
	}
	if err := validateInstallerImage(data); err != nil {
		return nil, nil, fmt.Errorf("下载的远程安装器校验失败：%w", err)
	}

	dir := filepath.Join(cacheRoot, sanitizeCachePart(rel.TagName))
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, nil, fmt.Errorf("创建远程安装器缓存目录失败：%w", err)
	}
	localPath := filepath.Join(dir, assetName)
	tmp, err := os.CreateTemp(dir, ".downloading-*")
	if err != nil {
		return nil, nil, fmt.Errorf("创建临时文件失败：%w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("写入远程安装器缓存失败：%w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("同步远程安装器缓存失败：%w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return nil, nil, fmt.Errorf("关闭远程安装器缓存失败：%w", err)
	}
	_ = os.Chmod(tmpName, 0755)
	// Windows os.Rename cannot replace an existing destination file.
	if err := os.Remove(localPath); err != nil && !os.IsNotExist(err) {
		_ = os.Remove(tmpName)
		return nil, nil, fmt.Errorf("替换旧缓存失败：%w", err)
	}
	if err := os.Rename(tmpName, localPath); err != nil {
		_ = os.Remove(tmpName)
		return nil, nil, fmt.Errorf("保存远程安装器缓存失败：%w", err)
	}

	name := rel.Name
	if strings.TrimSpace(name) == "" {
		name = rel.TagName
	}
	return &RemoteInstallerResult{
		Slug:        slug,
		ReleaseTag:  rel.TagName,
		ReleaseName: name,
		PublishedAt: rel.PublishedAt,
		AssetName:   assetName,
		AssetURL:    asset.BrowserDownloadURL,
		LocalPath:   localPath,
		SHA256:      gotHash,
		Size:        len(data),
	}, data, nil
}
