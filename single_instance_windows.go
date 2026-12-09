//go:build windows

package main

import (
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	singleInstanceMutexName = "Local\\TapMindBridgeSingleInstance"
	mainWindowClassName     = "TapMindBridgeMainWindow"
	activateMessageName     = "TapMindBridgeActivateExisting"
)

var (
	procCreateMutexW             = modKernel32.NewProc("CreateMutexW")
	procFindWindowW              = modUser32.NewProc("FindWindowW")
	procGetWindowThreadProcessId = modUser32.NewProc("GetWindowThreadProcessId")
	procAllowSetForegroundWindow = modUser32.NewProc("AllowSetForegroundWindow")
	procBringWindowToTop         = modUser32.NewProc("BringWindowToTop")
	procIsIconic                 = modUser32.NewProc("IsIconic")

	singleInstMu     sync.Mutex
	singleInstHandle windows.Handle

	activateMsgOnce sync.Once
	activateMsgID   uint32
)

func activateExistingWindowMsg() uint32 {
	activateMsgOnce.Do(func() {
		msgPtr, err := windows.UTF16PtrFromString(activateMessageName)
		if err != nil {
			return
		}
		ret, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(msgPtr)))
		activateMsgID = uint32(ret)
	})
	return activateMsgID
}

// acquireSingleInstanceLock 使用 Windows 命名互斥锁保证同一用户会话内仅运行一个 TapMind Bridge 实例；
// 若已有实例在运行，自动唤起并置顶已有主窗口后返回 false，避免重复开启第二个进程互相踢下线。
func acquireSingleInstanceLock() bool {
	return acquireNamedMutex(singleInstanceMutexName, true)
}

func acquireNamedMutex(mutexName string, activateExisting bool) bool {
	singleInstMu.Lock()
	if singleInstHandle != 0 {
		singleInstMu.Unlock()
		return true
	}
	namePtr, err := windows.UTF16PtrFromString(mutexName)
	if err != nil {
		singleInstMu.Unlock()
		return true
	}
	h, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(namePtr)))
	if h == 0 {
		singleInstMu.Unlock()
		return true
	}
	if callErr == windows.ERROR_ALREADY_EXISTS {
		_ = windows.CloseHandle(windows.Handle(h))
		singleInstMu.Unlock()
		if activateExisting {
			bringExistingBridgeWindowToFront()
		}
		return false
	}
	singleInstHandle = windows.Handle(h)
	singleInstMu.Unlock()
	return true
}

// releaseSingleInstanceLock 释放单实例互斥锁（退出时或自更新拉起新进程前调用）。
func releaseSingleInstanceLock() {
	singleInstMu.Lock()
	h := singleInstHandle
	singleInstHandle = 0
	singleInstMu.Unlock()
	if h != 0 {
		_ = windows.CloseHandle(h)
	}
}

func bringExistingBridgeWindowToFront() {
	classPtr, err := windows.UTF16PtrFromString(mainWindowClassName)
	if err != nil {
		return
	}

	// 若前一个实例刚启动正在创建窗口，短暂等待其注册完成
	var hwnd uintptr
	for i := 0; i < 10; i++ {
		hwnd, _, _ = procFindWindowW.Call(uintptr(unsafe.Pointer(classPtr)), 0)
		if hwnd != 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if hwnd == 0 {
		return
	}

	var existingPID uint32
	_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&existingPID)))
	if existingPID != 0 {
		_, _, _ = procAllowSetForegroundWindow.Call(uintptr(existingPID))
	}

	// 优先发送自定义激活消息由原进程主 UI 线程执行 showFromTray（兼容最小化到托盘态）
	if msg := activateExistingWindowMsg(); msg != 0 {
		_, _, _ = procPostMessageW.Call(hwnd, uintptr(msg), 0, 0)
	}
	showAndFocusWindow(hwnd)
}

func showAndFocusWindow(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	_, _, _ = procShowWindow.Call(hwnd, swShow)
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		_, _, _ = procShowWindow.Call(hwnd, swRestore)
	}
	_, _, _ = procBringWindowToTop.Call(hwnd)
	_, _, _ = procSetForegroundWindow.Call(hwnd)
}
