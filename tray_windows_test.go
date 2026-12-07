//go:build windows

package main

import (
	"testing"
	"unsafe"
)

func TestNotifyIconDataWLayout(t *testing.T) {
	// Win64 下 shellapi.h 的 NOTIFYICONDATAW 严格为 976 字节，防止字段对齐错位导致托盘图标无法注册
	if unsafe.Sizeof(uintptr(0)) == 8 {
		got := unsafe.Sizeof(notifyIconDataW{})
		if got != 976 {
			t.Fatalf("Win64 notifyIconDataW 结构体大小异常: got=%d want=976", got)
		}
	}
}
