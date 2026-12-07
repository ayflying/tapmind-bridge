package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
