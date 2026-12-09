//go:build windows

package main

import (
	"fmt"
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestSingleInstanceMutexBlocksSecondInstance(t *testing.T) {
	testMutex := fmt.Sprintf("Local\\TapMindBridgeTestSingleInstance_%d", os.Getpid())

	// 确保测试开始前未持锁
	releaseSingleInstanceLock()
	defer releaseSingleInstanceLock()

	// 第一个实例成功获取互斥锁
	if !acquireNamedMutex(testMutex, false) {
		t.Fatalf("首个实例应成功获取单实例互斥锁")
	}

	// 模拟第二个进程尝试创建同名互斥锁，必须返回 ERROR_ALREADY_EXISTS
	namePtr, err := windows.UTF16PtrFromString(testMutex)
	if err != nil {
		t.Fatalf("UTF16PtrFromString 失败: %v", err)
	}
	h, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(namePtr)))
	if h == 0 {
		t.Fatalf("CreateMutexW 返回空句柄")
	}
	if callErr != windows.ERROR_ALREADY_EXISTS {
		_ = windows.CloseHandle(windows.Handle(h))
		t.Fatalf("第二个实例应检测到 ERROR_ALREADY_EXISTS，实际 err=%v", callErr)
	}

	// 释放首个实例锁并关闭测试句柄后，可重新获取（模拟自更新重启）
	_ = windows.CloseHandle(windows.Handle(h))
	releaseSingleInstanceLock()
	if !acquireNamedMutex(testMutex, false) {
		t.Fatalf("释放锁后新实例应可重新获取互斥锁")
	}
}
