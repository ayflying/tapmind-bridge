//go:build !windows

package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
)

func runGUI(cfg BridgeConfig, _ string, version string) error {
	if cfg.ServerURL == "" || cfg.Token == "" {
		return fmt.Errorf("非 Windows 环境仅支持命令行模式，请传入 -server 与 -token")
	}
	hostname, _ := os.Hostname()
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	adbBin := ResolveADBBin(cfg.ADBBin)
	_ = EnsureLocalADB(ctx, adbBin)
	runner := NewTunnelRunner(cfg, hostname, version, TunnelCallbacks{
		OnState: func(state string) { log.Printf("[TapMind-Bridge v%s] 状态: %s", version, state) },
		OnLog:   func(format string, args ...interface{}) { log.Printf("[TapMind-Bridge] "+format, args...) },
	})
	runner.Run(ctx)
	return nil
}
