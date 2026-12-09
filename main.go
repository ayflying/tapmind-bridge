package main

import (
	_ "embed"
	"flag"
	"fmt"
	"os"
	"strings"
)

//go:embed VERSION
var embeddedVersion string

// version 可在发布编译时通过 -ldflags "-X main.version=x.y.z" 覆盖；未覆盖时默认读取内嵌 VERSION 文件。
var version = ""

func effectiveVersion() string {
	v := strings.TrimSpace(version)
	if v == "" {
		v = strings.TrimSpace(embeddedVersion)
	}
	v = strings.TrimPrefix(v, "v")
	if v == "" {
		return "0.1.0"
	}
	return v
}

func main() {
	serverFlag := flag.String("server", "", "TapMind 服务器地址（默认 https://tapmind.mysonow.com）")
	tokenFlag := flag.String("token", "", "可选：直接指定桥接授权令牌（留空则通过浏览器自动授权）")
	adbFlag := flag.String("adb", "", "可选：指定本机 adb.exe 路径")
	targetFlag := flag.String("target", "", "可选：本机 ADB Server 地址（默认 127.0.0.1:5037）")
	giteaTokenFlag := flag.String("gitea-token", "", "可选：访问私有 Gitea 发布页的只读令牌")
	showVersion := flag.Bool("version", false, "输出当前版本号并退出")
	flag.Parse()

	ver := effectiveVersion()
	if *showVersion {
		fmt.Printf("TapMind Bridge v%s\n", ver)
		return
	}

	// 单实例保护：防止用户重复双击打开多个桥接客户端，在服务端互相踢下线引发循环断连
	if !acquireSingleInstanceLock() {
		return
	}
	defer releaseSingleInstanceLock()

	// 启动时自动清理上次自更新遗留的 .old 文件
	CleanupOldUpdateFiles()

	cfgPath := DefaultConfigPath()
	cfg := LoadConfig(cfgPath)

	changed := false
	if s := strings.TrimSpace(*serverFlag); s != "" {
		if norm, err := NormalizeServerBaseURL(s); err == nil && norm != "" {
			if cfg.ServerURL != norm {
				cfg.ServerURL = norm
				changed = true
			}
		}
	}
	if t := strings.TrimSpace(*tokenFlag); t != "" {
		cfg.Token = t
		changed = true
	}
	if a := strings.TrimSpace(*adbFlag); a != "" {
		cfg.ADBBin = a
		changed = true
	}
	if tg := strings.TrimSpace(*targetFlag); tg != "" {
		cfg.ADBTarget = tg
		changed = true
	}
	if gt := strings.TrimSpace(*giteaTokenFlag); gt != "" {
		cfg.GiteaToken = gt
		changed = true
	}
	cfg.Normalize()
	if changed {
		_ = SaveConfig(cfgPath, cfg)
	}

	if err := runGUI(cfg, cfgPath, ver); err != nil {
		fmt.Fprintf(os.Stderr, "[TapMind-Bridge] 启动失败: %v\n", err)
		os.Exit(1)
	}
}
