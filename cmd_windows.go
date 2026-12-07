//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// hideConsoleWindow 阻止 Windows GUI 进程拉起 adb 等子命令时闪烁黑色命令行窗口。
func hideConsoleWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}

// openSystemBrowser 使用系统默认浏览器打开授权页或发布页链接。
func openSystemBrowser(targetURL string) error {
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL)
	hideConsoleWindow(cmd)
	return cmd.Start()
}
