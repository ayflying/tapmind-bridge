package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const bridgeTagPrefix = "bridge-v"

// ReleaseInfo 描述一个可更新的 Gitea Bridge 发布版本。
type ReleaseInfo struct {
	Tag          string
	Version      string
	Name         string
	Notes        string
	ReleaseURL   string
	AssetName    string
	AssetSize    int64
	SHA256       string
	DownloadURL  string
	AuthHeader   string // 下载安装包所需的鉴权头（直连 Gitea 或走服务端代理）
	FromServer   bool
}

type giteaReleaseDTO struct {
	TagName    string `json:"tag_name"`
	Name       string `json:"name"`
	Body       string `json:"body"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	HTMLURL    string `json:"html_url"`
	Assets     []struct {
		Name               string `json:"name"`
		Size               int64  `json:"size"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// CleanupOldUpdateFiles 在程序启动与退出时清理同目录残留的更新备份与临时文件（.old/.tmp/.part 及临时截图）。
func CleanupOldUpdateFiles() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	_ = os.Remove(exe + ".old")
	_ = os.Remove(exe + ".download.tmp")
	_ = os.Remove(exe + ".zip.tmp")
	cleanupTempFilesInDir(filepath.Dir(exe))
}

// cleanupTempFilesInDir 仅清理与 tapmind-bridge 相关的临时文件，绝不误删用户其他文件。
func cleanupTempFilesInDir(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		lower := strings.ToLower(name)
		if !strings.HasPrefix(lower, "tapmind-bridge") {
			continue
		}
		isTemp := strings.HasSuffix(lower, ".old") ||
			strings.HasSuffix(lower, ".tmp") ||
			strings.HasSuffix(lower, ".part") ||
			strings.HasSuffix(lower, ".png") ||
			strings.HasSuffix(lower, ".jpg") ||
			strings.HasSuffix(lower, ".jpeg")
		if isTemp {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func isGitHubReleaseBase(baseURL string) bool {
	u := strings.ToLower(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	return u == "https://github.com" || u == "http://github.com" || u == "https://api.github.com"
}

func buildReleasesAPIURL(baseURL, repo string) (apiURL string, isGitHub bool) {
	cleanRepo := strings.Trim(strings.TrimSpace(repo), "/")
	if isGitHubReleaseBase(baseURL) {
		return fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=20", cleanRepo), true
	}
	return fmt.Sprintf("%s/api/v1/repos/%s/releases?limit=20", strings.TrimRight(strings.TrimSpace(baseURL), "/"), cleanRepo), false
}

func extractBridgeReleaseVersion(tag string) (string, bool) {
	t := strings.TrimSpace(tag)
	switch {
	case strings.HasPrefix(t, bridgeTagPrefix):
		v := strings.TrimPrefix(t, bridgeTagPrefix)
		return v, v != ""
	case strings.HasPrefix(t, "v") && len(t) > 1 && t[1] >= '0' && t[1] <= '9':
		return strings.TrimPrefix(t, "v"), true
	default:
		return "", false
	}
}

// CheckLatestRelease 检查是否存在新版本：
// 公开 GitHub 发布源优先匿名直连（免登录/免令牌），失败时若已授权连接则回退走服务端代理；
// 自定义私有 Gitea 源且已授权连接时优先走服务端代理，未授权遇 401/403/404 时给出清晰提示。
func CheckLatestRelease(ctx context.Context, cfg BridgeConfig) (*ReleaseInfo, error) {
	if isGitHubReleaseBase(cfg.GiteaBaseURL) {
		rel, directErr := fetchReleaseFromGitea(ctx, cfg)
		if directErr == nil && rel != nil {
			return rel, nil
		}
		if cfg.ServerURL != "" && cfg.Token != "" {
			if srvRel, srvErr := fetchReleaseFromServer(ctx, cfg); srvErr == nil && srvRel != nil {
				return srvRel, nil
			}
		}
		return rel, directErr
	}

	if cfg.ServerURL != "" && cfg.Token != "" {
		srvRel, srvErr := fetchReleaseFromServer(ctx, cfg)
		if srvErr == nil && srvRel != nil {
			return srvRel, nil
		}
		if directRel, directErr := fetchReleaseFromGitea(ctx, cfg); directErr == nil && directRel != nil {
			return directRel, nil
		}
		if srvErr != nil {
			return nil, srvErr
		}
		return nil, nil
	}

	rel, directErr := fetchReleaseFromGitea(ctx, cfg)
	if directErr == nil {
		return rel, nil
	}
	if cfg.GiteaToken == "" && (strings.Contains(directErr.Error(), "HTTP 404") ||
		strings.Contains(directErr.Error(), "HTTP 401") ||
		strings.Contains(directErr.Error(), "HTTP 403")) {
		return nil, fmt.Errorf("当前发布仓库无匿名访问权限（%s），请先点击「连接」完成账号授权后再检查更新", directErr.Error())
	}
	return nil, directErr
}

func fetchReleaseFromGitea(ctx context.Context, cfg BridgeConfig) (*ReleaseInfo, error) {
	apiURL, isGH := buildReleasesAPIURL(cfg.GiteaBaseURL, cfg.GiteaRepo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "TapMind-Bridge")
	if isGH {
		req.Header.Set("Accept", "application/vnd.github+json")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	authHeader := ""
	if cfg.GiteaToken != "" {
		if isGH {
			authHeader = "Bearer " + cfg.GiteaToken
		} else {
			authHeader = "token " + cfg.GiteaToken
		}
		req.Header.Set("Authorization", authHeader)
	}
	cli := &http.Client{Timeout: 15 * time.Second}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, fmt.Errorf("访问发布页失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("发布页接口返回 HTTP %d", resp.StatusCode)
	}

	var items []giteaReleaseDTO
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		return nil, fmt.Errorf("解析发布列表失败: %w", err)
	}

	rel := pickLatestBridgeRelease(items, authHeader)
	if rel == nil {
		return nil, nil
	}
	// 若同次发布包含 checksums.txt，拉取校验值
	for _, item := range items {
		if item.TagName != rel.Tag {
			continue
		}
		for _, a := range item.Assets {
			lower := strings.ToLower(a.Name)
			if lower == "checksums.txt" || strings.HasSuffix(lower, ".sha256") {
				rel.SHA256 = fetchRemoteChecksum(ctx, a.BrowserDownloadURL, authHeader, rel.AssetName)
				break
			}
		}
		break
	}
	return rel, nil
}

func pickLatestBridgeRelease(items []giteaReleaseDTO, authHeader string) *ReleaseInfo {
	var best *ReleaseInfo
	for _, item := range items {
		if item.Draft || item.Prerelease {
			continue
		}
		ver, ok := extractBridgeReleaseVersion(item.TagName)
		if !ok {
			continue
		}
		var (
			assetName string
			assetSize int64
			assetURL  string
			pickedZip bool
		)
		for _, a := range item.Assets {
			lower := strings.ToLower(a.Name)
			switch {
			case strings.HasSuffix(lower, ".zip") && strings.Contains(lower, "bridge"):
				assetName = a.Name
				assetSize = a.Size
				assetURL = a.BrowserDownloadURL
				pickedZip = true
			case !pickedZip && strings.HasSuffix(lower, ".exe") && strings.Contains(lower, "bridge"):
				assetName = a.Name
				assetSize = a.Size
				assetURL = a.BrowserDownloadURL
			}
		}
		if assetURL == "" {
			continue
		}
		cand := &ReleaseInfo{
			Tag:         item.TagName,
			Version:     ver,
			Name:        item.Name,
			Notes:       item.Body,
			ReleaseURL:  item.HTMLURL,
			AssetName:   assetName,
			AssetSize:   assetSize,
			DownloadURL: assetURL,
			AuthHeader:  authHeader,
		}
		if best == nil || CompareSemver(best.Version, cand.Version) < 0 {
			best = cand
		}
	}
	return best
}

func fetchReleaseFromServer(ctx context.Context, cfg BridgeConfig) (*ReleaseInfo, error) {
	base, err := NormalizeServerBaseURL(cfg.ServerURL)
	if err != nil || base == "" {
		return nil, fmt.Errorf("未配置有效服务器地址")
	}
	apiURL := base + "/api/bridge/release/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	authHeader := "Bearer " + cfg.Token
	req.Header.Set("Authorization", authHeader)

	cli := &http.Client{Timeout: 15 * time.Second}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var env struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Tag         string `json:"tag"`
			Version     string `json:"version"`
			Name        string `json:"name"`
			Notes       string `json:"notes"`
			ReleaseURL  string `json:"releaseUrl"`
			AssetName   string `json:"assetName"`
			AssetSize   int64  `json:"assetSize"`
			SHA256      string `json:"sha256"`
			DownloadURL string `json:"downloadUrl"`
		} `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&env)
	if resp.StatusCode != http.StatusOK {
		if msg := strings.TrimSpace(env.Message); msg != "" {
			return nil, fmt.Errorf("服务端检查更新失败: %s", msg)
		}
		return nil, fmt.Errorf("服务端更新接口返回 HTTP %d", resp.StatusCode)
	}
	if env.Code != 0 || env.Data.Version == "" || env.Data.DownloadURL == "" {
		return nil, fmt.Errorf("服务端未返回有效发布信息: %s", env.Message)
	}
	dlURL := env.Data.DownloadURL
	if strings.HasPrefix(dlURL, "/") {
		dlURL = base + dlURL
	}
	return &ReleaseInfo{
		Tag:         env.Data.Tag,
		Version:     env.Data.Version,
		Name:        env.Data.Name,
		Notes:       env.Data.Notes,
		ReleaseURL:  env.Data.ReleaseURL,
		AssetName:   env.Data.AssetName,
		AssetSize:   env.Data.AssetSize,
		SHA256:      env.Data.SHA256,
		DownloadURL: dlURL,
		AuthHeader:  authHeader,
		FromServer:  true,
	}, nil
}

func fetchRemoteChecksum(ctx context.Context, checksumURL, authHeader, assetName string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return ""
	}
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	cli := &http.Client{Timeout: 10 * time.Second}
	resp, err := cli.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		return ""
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return ""
	}
	return ParseChecksumForAsset(string(body), assetName)
}

// ParseChecksumForAsset 从 sha256sum 格式文本中提取指定文件名的 64 位 SHA256 摘要。
func ParseChecksumForAsset(text, assetName string) string {
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == assetName && len(fields[0]) == 64 {
			return strings.ToLower(fields[0])
		}
	}
	return ""
}

// CompareSemver 比较两个语义化版本号（允许带 v 或 bridge-v 前缀）：
// 返回 -1 表示 a < b，0 表示相等，1 表示 a > b。
func CompareSemver(a, b string) int {
	pa := parseSemverParts(a)
	pb := parseSemverParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func parseSemverParts(raw string) [3]int {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, bridgeTagPrefix)
	s = strings.TrimPrefix(s, "v")
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	var out [3]int
	for i := 0; i < 3 && i < len(parts); i++ {
		n, _ := strconv.Atoi(parts[i])
		out[i] = n
	}
	return out
}

// DownloadAndApplyUpdate 下载新版本、校验 SHA256、原地替换正在运行的 .exe 并拉起新进程。
func DownloadAndApplyUpdate(ctx context.Context, rel *ReleaseInfo, logf func(string, ...interface{})) error {
	if rel == nil || rel.DownloadURL == "" {
		return fmt.Errorf("缺少更新包下载地址")
	}
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("定位当前程序路径失败: %w", err)
	}
	exePath, _ = filepath.EvalSymlinks(exePath)

	tmpPath := exePath + ".download.tmp"
	zipTmpPath := exePath + ".zip.tmp"
	oldPath := exePath + ".old"
	_ = os.Remove(tmpPath)
	_ = os.Remove(zipTmpPath)
	keepTmp := false
	defer func() {
		_ = os.Remove(zipTmpPath)
		if !keepTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if logf != nil {
		logf("正在下载新版本 v%s (%s)...", rel.Version, rel.AssetName)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.DownloadURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "TapMind-Bridge")
	if rel.AuthHeader != "" {
		req.Header.Set("Authorization", rel.AuthHeader)
	}
	cli := &http.Client{Timeout: 5 * time.Minute}
	resp, err := cli.Do(req)
	if err != nil {
		return fmt.Errorf("下载更新包失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载更新包返回 HTTP %d", resp.StatusCode)
	}

	isZipAsset := strings.HasSuffix(strings.ToLower(rel.AssetName), ".zip")
	dlTarget := tmpPath
	if isZipAsset {
		dlTarget = zipTmpPath
	}

	outFile, err := os.OpenFile(dlTarget, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("创建临时更新文件失败: %w", err)
	}
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(outFile, hasher), resp.Body)
	closeErr := outFile.Close()
	if copyErr != nil {
		return fmt.Errorf("写入更新包失败: %w", copyErr)
	}
	if closeErr != nil {
		return closeErr
	}
	if written < 1024*100 {
		return fmt.Errorf("下载文件体积异常偏小（%d 字节），已取消替换", written)
	}

	gotHash := hex.EncodeToString(hasher.Sum(nil))
	if rel.SHA256 != "" && !strings.EqualFold(gotHash, rel.SHA256) {
		return fmt.Errorf("安装包 SHA256 校验失败（期望 %s，实际 %s）", rel.SHA256, gotHash)
	}

	if isZipAsset {
		if logf != nil {
			logf("压缩包下载完成（%.2f MB），校验通过，正在解压...", float64(written)/(1024*1024))
		}
		if err := extractBridgeExeFromZip(zipTmpPath, tmpPath); err != nil {
			return fmt.Errorf("解压更新包失败: %w", err)
		}
		_ = os.Remove(zipTmpPath)
	} else if logf != nil {
		logf("下载完成（%.2f MB），校验通过，正在替换并重启...", float64(written)/(1024*1024))
	}

	// Windows 允许重命名正在运行的 .exe，借此安全完成原地无感替换
	_ = os.Remove(oldPath)
	if err := os.Rename(exePath, oldPath); err != nil {
		return fmt.Errorf("备份当前程序失败: %w", err)
	}
	if err := os.Rename(tmpPath, exePath); err != nil {
		// 发生异常立即回滚
		_ = os.Rename(oldPath, exePath)
		return fmt.Errorf("写入新版本程序失败: %w", err)
	}
	keepTmp = true

	// 启动新版本进程前先释放单实例互斥锁，避免新进程误判为重复启动；若拉起失败则恢复锁
	releaseSingleInstanceLock()
	cmd := exec.Command(exePath, os.Args[1:]...)
	if err := cmd.Start(); err != nil {
		_ = acquireSingleInstanceLock()
		return fmt.Errorf("新版本已就绪但自动重启失败，请手动重新打开程序: %w", err)
	}
	return nil
}

// extractBridgeExeFromZip 从发布压缩包中提取主程序 .exe 到目标路径（限制解压上限防止异常压缩炸弹）。
func extractBridgeExeFromZip(zipPath, destExePath string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	var target *zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		lower := strings.ToLower(filepath.Base(f.Name))
		if strings.HasSuffix(lower, ".exe") {
			target = f
			if strings.Contains(lower, "bridge") {
				break
			}
		}
	}
	if target == nil {
		return fmt.Errorf("压缩包中未找到可执行的 .exe 程序")
	}

	rc, err := target.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	out, err := os.OpenFile(destExePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	const maxExeBytes = 128 * 1024 * 1024
	n, copyErr := io.Copy(out, io.LimitReader(rc, maxExeBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(destExePath)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(destExePath)
		return closeErr
	}
	if n > maxExeBytes || n < 1024*100 {
		_ = os.Remove(destExePath)
		return fmt.Errorf("解压出的程序体积异常（%d 字节）", n)
	}
	return nil
}
