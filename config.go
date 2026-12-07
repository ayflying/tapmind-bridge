package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	defaultServerURL    = "https://tapmind.mysonow.com"
	defaultADBTarget    = "127.0.0.1:5037"
	defaultGiteaBaseURL = "https://github.com"
	defaultGiteaRepo    = "ayflying/tapmind-bridge"
	legacyPrivateGitea  = "https://gitea.adesk.com"
	legacyPrivateRepo   = "esm/tapmind"
	configFileName      = "tapmind-bridge.json"
)

// BridgeConfig 保存桥接工具的本地持久化配置（存放在可执行文件同目录，绿色便携）。
type BridgeConfig struct {
	ServerURL    string `json:"serverUrl"`
	Token        string `json:"token"`
	Username     string `json:"username"`
	ADBBin       string `json:"adbBin,omitempty"`
	ADBTarget    string `json:"adbTarget,omitempty"`
	GiteaBaseURL string `json:"giteaBaseUrl,omitempty"`
	GiteaRepo    string `json:"giteaRepo,omitempty"`
	GiteaToken   string `json:"giteaToken,omitempty"`
}

// DefaultConfigPath 返回同目录配置文件路径。
func DefaultConfigPath() string {
	exe, err := os.Executable()
	if err != nil {
		return configFileName
	}
	return filepath.Join(filepath.Dir(exe), configFileName)
}

// LoadConfig 读取本地配置并补齐安全默认值。
func LoadConfig(path string) BridgeConfig {
	cfg := BridgeConfig{
		ServerURL:    defaultServerURL,
		ADBTarget:    defaultADBTarget,
		GiteaBaseURL: defaultGiteaBaseURL,
		GiteaRepo:    defaultGiteaRepo,
	}
	raw, err := os.ReadFile(path)
	if err == nil {
		_ = json.Unmarshal(raw, &cfg)
	}
	cfg.Normalize()
	return cfg
}

// SaveConfig 将当前配置以可读 JSON 格式原子落盘，失败时立即清理临时文件不留残留。
func SaveConfig(path string, cfg BridgeConfig) error {
	cfg.Normalize()
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Normalize 规范化所有配置项并填充默认值。
func (c *BridgeConfig) Normalize() {
	if norm, err := NormalizeServerBaseURL(c.ServerURL); err == nil {
		c.ServerURL = norm
	} else {
		c.ServerURL = strings.TrimSpace(c.ServerURL)
	}
	if c.ServerURL == "" {
		c.ServerURL = defaultServerURL
	}
	c.Token = strings.TrimSpace(c.Token)
	c.Username = strings.TrimSpace(c.Username)
	c.ADBBin = strings.TrimSpace(c.ADBBin)
	c.ADBTarget = strings.TrimSpace(c.ADBTarget)
	if c.ADBTarget == "" {
		c.ADBTarget = defaultADBTarget
	}
	c.GiteaBaseURL = strings.TrimRight(strings.TrimSpace(c.GiteaBaseURL), "/")
	c.GiteaRepo = strings.Trim(strings.TrimSpace(c.GiteaRepo), "/")
	c.GiteaToken = strings.TrimSpace(c.GiteaToken)
	// 自动将早期版本残留的无令牌私有 Gitea 默认源迁移到公开 GitHub 发布仓库，确保免登录自动更新可用
	if strings.EqualFold(c.GiteaBaseURL, legacyPrivateGitea) && strings.EqualFold(c.GiteaRepo, legacyPrivateRepo) && c.GiteaToken == "" {
		c.GiteaBaseURL = defaultGiteaBaseURL
		c.GiteaRepo = defaultGiteaRepo
	}
	if c.GiteaBaseURL == "" {
		c.GiteaBaseURL = defaultGiteaBaseURL
	}
	if c.GiteaRepo == "" {
		c.GiteaRepo = defaultGiteaRepo
	}
}

// NormalizeServerBaseURL 将用户输入的服务器地址统一规范为不带尾部斜杠的 http(s)://host[:port] 基地址。
// 兼容直接粘贴 http://、https://、ws://、wss:// 或纯 host:port。
func NormalizeServerBaseURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("服务器地址格式无效: %s", raw)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "ws":
		scheme = "http"
	case "wss":
		scheme = "https"
	case "http", "https":
	default:
		return "", fmt.Errorf("不支持的协议: %s", u.Scheme)
	}
	path := strings.TrimRight(u.Path, "/")
	// 若用户误贴了 /ws/bridge 或 /devices 等子路径，自动裁剪回站点根路径
	for _, suffix := range []string{"/ws/bridge", "/bridge/authorize", "/devices", "/dashboard", "/projects"} {
		if strings.HasSuffix(path, suffix) {
			path = strings.TrimSuffix(path, suffix)
			break
		}
	}
	return fmt.Sprintf("%s://%s%s", scheme, u.Host, path), nil
}

// BuildBridgeWSURL 根据规范化后的服务器基地址拼装反向 WebSocket 隧道地址。
func BuildBridgeWSURL(serverBase, hostname, clientVersion string) (string, error) {
	base, err := NormalizeServerBaseURL(serverBase)
	if err != nil || base == "" {
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("请先填写 TapMind 服务器地址")
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/ws/bridge"
	q := u.Query()
	if strings.TrimSpace(hostname) != "" {
		q.Set("host", strings.TrimSpace(hostname))
	}
	if strings.TrimSpace(clientVersion) != "" {
		q.Set("version", strings.TrimSpace(clientVersion))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}
