package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ADBDevice 描述一台插入本机或已通过本机 ADB 识别的手机。
type ADBDevice struct {
	Serial    string
	State     string
	Model     string
	Product   string
	Device    string
	Transport string // USB / WiFi
}

// StateLabel 将 ADB 原始状态转换为面向用户的中文可读状态。
func (d ADBDevice) StateLabel() string {
	switch d.State {
	case "device":
		return "已授权（就绪）"
	case "unauthorized":
		return "未授权（请在手机点击允许 USB 调试）"
	case "offline":
		return "离线"
	case "recovery":
		return "恢复模式"
	case "sideload":
		return "线刷模式"
	case "authorizing":
		return "授权中"
	default:
		if d.State == "" {
			return "未知"
		}
		return d.State
	}
}

// ResolveADBBin 按优先级定位可用的 adb 可执行文件：配置路径 → PATH → 程序同目录 → Android SDK 默认目录。
func ResolveADBBin(configured string) string {
	configured = strings.TrimSpace(configured)
	if configured != "" {
		if path, err := exec.LookPath(configured); err == nil {
			return path
		}
		if _, err := os.Stat(configured); err == nil {
			return configured
		}
	}
	if path, err := exec.LookPath("adb"); err == nil {
		return path
	}
	candidates := make([]string, 0, 4)
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "adb.exe"),
			filepath.Join(dir, "platform-tools", "adb.exe"),
		)
	}
	if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
		candidates = append(candidates, filepath.Join(localApp, "Android", "Sdk", "platform-tools", "adb.exe"))
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if configured != "" {
		return configured
	}
	return "adb"
}

// EnsureLocalADB 启动本机 ADB 守护进程，确保 127.0.0.1:5037 处于监听状态。
func EnsureLocalADB(ctx context.Context, adbBin string) error {
	runCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, adbBin, "start-server")
	hideConsoleWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%v (%s)", err, msg)
		}
		return err
	}
	return nil
}

// QueryADBDevices 调用本机 adb devices -l 并解析设备列表。
func QueryADBDevices(ctx context.Context, adbBin string) ([]ADBDevice, error) {
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, adbBin, "devices", "-l")
	hideConsoleWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return nil, fmt.Errorf("%v (%s)", err, msg)
		}
		return nil, err
	}
	return ParseADBDevicesOutput(string(out)), nil
}

// ParseADBDevicesOutput 解析 `adb devices -l` 标准输出，保留序列号、状态、机型、设备代号与连接方式。
func ParseADBDevicesOutput(out string) []ADBDevice {
	lines := strings.Split(out, "\n")
	list := make([]ADBDevice, 0)
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		dev := ADBDevice{
			Serial:    fields[0],
			State:     fields[1],
			Transport: "USB",
		}
		if strings.Contains(dev.Serial, ":") || strings.Contains(dev.Serial, "._adb-tls-") || strings.Contains(dev.Serial, "_tcp") {
			dev.Transport = "WiFi"
		}
		for _, f := range fields[2:] {
			switch {
			case strings.HasPrefix(f, "model:"):
				dev.Model = strings.TrimPrefix(f, "model:")
			case strings.HasPrefix(f, "product:"):
				dev.Product = strings.TrimPrefix(f, "product:")
			case strings.HasPrefix(f, "device:"):
				dev.Device = strings.TrimPrefix(f, "device:")
			}
		}
		list = append(list, dev)
	}
	return list
}

// DevicesSignature 为设备列表生成轻量指纹，用于判断是否有插拔或授权状态变化。
func DevicesSignature(list []ADBDevice) string {
	var b strings.Builder
	for _, d := range list {
		b.WriteString(d.Serial)
		b.WriteByte('|')
		b.WriteString(d.State)
		b.WriteByte('|')
		b.WriteString(d.Model)
		b.WriteByte('|')
		b.WriteString(d.Transport)
		b.WriteByte('\n')
	}
	return b.String()
}

// MDNSService 描述本机 ADB mDNS 引擎在局域网扫描到的无线调试服务。
type MDNSService struct {
	Instance    string
	ServiceType string
	Address     string
	Kind        string // connect / pairing
}

// ExtractMDNSInstance 从 Android 11+ mDNS 设备序列号中提取稳定实例名（如 adb-R96T7004P2W-KrZVJY）。
func ExtractMDNSInstance(serial string) string {
	s := strings.TrimSpace(serial)
	if idx := strings.Index(s, "._adb-tls-"); idx > 0 {
		return s[:idx]
	}
	return ""
}

// isHostPortAddr 判断给定序列号是否为 host:port 形式的 WiFi ADB 地址。
func isHostPortAddr(serial string) bool {
	s := strings.TrimSpace(serial)
	if s == "" || strings.Contains(s, "._adb-tls-") {
		return false
	}
	h, p, err := net.SplitHostPort(s)
	return err == nil && strings.TrimSpace(h) != "" && strings.TrimSpace(p) != ""
}

// ParseMDNSServicesOutput 解析 `adb mdns services` 输出，提取无线调试连接与配对广播。
func ParseMDNSServicesOutput(out string) []MDNSService {
	lines := strings.Split(out, "\n")
	list := make([]MDNSService, 0)
	seen := make(map[string]struct{})
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "List of") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		instance := fields[0]
		svcType := fields[1]
		addr := fields[len(fields)-1]
		if !isHostPortAddr(addr) {
			continue
		}
		kind := ""
		switch {
		case strings.Contains(svcType, "_adb-tls-connect"):
			kind = "connect"
		case strings.Contains(svcType, "_adb-tls-pairing"):
			kind = "pairing"
		default:
			continue
		}
		key := kind + "|" + instance + "|" + addr
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		list = append(list, MDNSService{
			Instance:    instance,
			ServiceType: svcType,
			Address:     addr,
			Kind:        kind,
		})
	}
	return list
}

// QueryMDNSServices 调用本机 `adb mdns services` 扫描局域网内的无线调试设备。
func QueryMDNSServices(ctx context.Context, adbBin string) ([]MDNSService, error) {
	runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, adbBin, "mdns", "services")
	hideConsoleWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return nil, fmt.Errorf("%v (%s)", err, msg)
		}
		return nil, err
	}
	return ParseMDNSServicesOutput(string(out)), nil
}

// ConnectADBDevice 调用本机 `adb connect <addr>` 连接或恢复指定局域网 WiFi 手机。
func ConnectADBDevice(ctx context.Context, adbBin, addr string) (string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", fmt.Errorf("空设备地址")
	}
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, adbBin, "connect", addr)
	hideConsoleWindow(cmd)
	out, err := cmd.CombinedOutput()
	msg := strings.TrimSpace(string(out))
	lower := strings.ToLower(msg)
	if err != nil || strings.Contains(lower, "failed to connect") || strings.Contains(lower, "cannot connect") || strings.Contains(lower, "unable to connect") || strings.Contains(lower, "refused") {
		if msg != "" {
			return msg, fmt.Errorf("%s", msg)
		}
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("连接 %s 失败", addr)
	}
	return msg, nil
}

// WifiReconnectTarget 表示本机桥接端计划自动连接或恢复的一台 WiFi 手机目标。
type WifiReconnectTarget struct {
	Key      string // 冷却去重键（mDNS 实例名或 ip:port）
	Address  string // 实际 `adb connect` 目标 ip:port
	Instance string // 可选 mDNS 实例名
	Reason   string // mdns / offline
}

// WifiKeepaliveScanner 协助局域网 WiFi 设备保活：
// - 记住本机曾稳定在线的 WiFi 地址，掉线或变为 offline 时自动重连；
// - 结合 `adb mdns services` 扫描到的 `_adb-tls-connect` 广播自动发现/跟进随机端口变化；
// - 已在线或未授权设备不重复连接；对未配对/不可达目标自动退避冷却避免刷屏或打扰他人设备。
type WifiKeepaliveScanner struct {
	mu            sync.Mutex
	knownHostPort map[string]struct{}
	cooldownUntil map[string]time.Time
	okCooldown    time.Duration
	failCooldown  time.Duration
}

// NewWifiKeepaliveScanner 创建桥接端 WiFi 扫描与保活规划器。
func NewWifiKeepaliveScanner() *WifiKeepaliveScanner {
	return &WifiKeepaliveScanner{
		knownHostPort: make(map[string]struct{}),
		cooldownUntil: make(map[string]time.Time),
		okCooldown:    25 * time.Second,
		failCooldown:  5 * time.Minute,
	}
}

// PlanReconnects 根据当前本机设备列表与 mDNS 扫描结果，规划本次需要尝试重连/发现的 WiFi 目标。
func (s *WifiKeepaliveScanner) PlanReconnects(now time.Time, devices []ADBDevice, mdnsServices []MDNSService) []WifiReconnectTarget {
	s.mu.Lock()
	defer s.mu.Unlock()

	onlineSerials := make(map[string]bool)
	onlineInstances := make(map[string]bool)
	unauthorizedSet := make(map[string]bool)
	offlineHostPorts := make([]string, 0)

	for _, d := range devices {
		if d.Transport != "WiFi" {
			continue
		}
		inst := ExtractMDNSInstance(d.Serial)
		switch d.State {
		case "device":
			onlineSerials[d.Serial] = true
			if inst != "" {
				onlineInstances[inst] = true
			}
			if isHostPortAddr(d.Serial) {
				s.knownHostPort[d.Serial] = struct{}{}
			}
		case "unauthorized", "authorizing":
			unauthorizedSet[d.Serial] = true
			if inst != "" {
				unauthorizedSet[inst] = true
			}
		case "offline":
			if isHostPortAddr(d.Serial) {
				offlineHostPorts = append(offlineHostPorts, d.Serial)
				s.knownHostPort[d.Serial] = struct{}{}
			}
		}
	}

	targets := make([]WifiReconnectTarget, 0)
	plannedAddr := make(map[string]bool)
	canAttempt := func(key string) bool {
		if until, ok := s.cooldownUntil[key]; ok && now.Before(until) {
			return false
		}
		return true
	}

	// 1. 优先通过 mDNS 扫描结果发现或恢复掉线的无线调试设备（自动跟踪端口变更）
	for _, svc := range mdnsServices {
		if svc.Kind != "connect" || svc.Address == "" {
			continue
		}
		if onlineSerials[svc.Address] || (svc.Instance != "" && onlineInstances[svc.Instance]) {
			continue
		}
		if unauthorizedSet[svc.Address] || (svc.Instance != "" && unauthorizedSet[svc.Instance]) {
			continue
		}
		key := svc.Instance
		if key == "" {
			key = svc.Address
		}
		if plannedAddr[svc.Address] || !canAttempt(key) {
			continue
		}
		plannedAddr[svc.Address] = true
		targets = append(targets, WifiReconnectTarget{
			Key:      key,
			Address:  svc.Address,
			Instance: svc.Instance,
			Reason:   "mdns",
		})
	}

	// 2. 兜底恢复当前 offline 或曾在线但掉线的固定 IP:端口 WiFi 设备
	candidates := make([]string, 0, len(offlineHostPorts)+len(s.knownHostPort))
	candidates = append(candidates, offlineHostPorts...)
	for addr := range s.knownHostPort {
		candidates = append(candidates, addr)
	}
	for _, addr := range candidates {
		if onlineSerials[addr] || unauthorizedSet[addr] || plannedAddr[addr] {
			continue
		}
		if !canAttempt(addr) {
			continue
		}
		plannedAddr[addr] = true
		targets = append(targets, WifiReconnectTarget{
			Key:     addr,
			Address: addr,
			Reason:  "offline",
		})
	}

	return targets
}

// RecordAttempt 记录一次自动重连结果，设置相应冷却窗口。
func (s *WifiKeepaliveScanner) RecordAttempt(key string, ok bool, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ok {
		s.cooldownUntil[key] = now.Add(s.okCooldown)
	} else {
		s.cooldownUntil[key] = now.Add(s.failCooldown)
	}
}
