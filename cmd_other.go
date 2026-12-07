//go:build !windows

package main

import (
	"fmt"
	"os/exec"
)

func hideConsoleWindow(cmd *exec.Cmd) {}

func openSystemBrowser(targetURL string) error {
	return fmt.Errorf("当前系统不支持自动打开浏览器，请手动访问: %s", targetURL)
}
