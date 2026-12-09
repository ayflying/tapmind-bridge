//go:build !windows

package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"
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

	// 后台周期扫描局域网 WiFi 无线调试设备并自动重连保活
	go func() {
		scanner := NewWifiKeepaliveScanner()
		runScan := func() {
			devs, err := QueryADBDevices(ctx, adbBin)
			if err != nil {
				return
			}
			mdnsSvcs, _ := QueryMDNSServices(ctx, adbBin)
			for _, tgt := range scanner.PlanReconnects(time.Now(), devs, mdnsSvcs) {
				if ctx.Err() != nil {
					return
				}
				_, connErr := ConnectADBDevice(ctx, adbBin, tgt.Address)
				scanner.RecordAttempt(tgt.Key, connErr == nil, time.Now())
				if connErr == nil {
					log.Printf("[TapMind-Bridge] [WiFi 保活] 已自动连接设备: %s (%s)", tgt.Key, tgt.Address)
				}
			}
		}
		runScan()
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				runScan()
			case <-ctx.Done():
				return
			}
		}
	}()

	runner := NewTunnelRunner(cfg, hostname, version, TunnelCallbacks{
		OnState: func(state string) { log.Printf("[TapMind-Bridge v%s] 状态: %s", version, state) },
		OnLog:   func(format string, args ...interface{}) { log.Printf("[TapMind-Bridge] "+format, args...) },
	})
	runner.Run(ctx)
	return nil
}
