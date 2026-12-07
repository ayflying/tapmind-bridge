//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

const (
	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo = 0x00000001

	mfString    = 0x00000000
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020
	tpmReturnCmd   = 0x0100

	trayMenuShow      = 2001
	trayMenuUpdate    = 2002
	trayMenuExit      = 2003
	trayMenuDashboard = 2004
)

// notifyIconDataW 严格对应 Win64 shellapi.h 的 NOTIFYICONDATAW（976 字节）。
type notifyIconDataW struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UTimeout         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

// TrayIcon 管理系统右下角托盘图标、提示文案与右键菜单。
type TrayIcon struct {
	hwnd             uintptr
	icon             uintptr
	uid              uint32
	tooltip          string
	taskbarCreatedId uint32
	added            bool
}

// NewTrayIcon 注册任务栏重建通知并在系统托盘创建图标。
func NewTrayIcon(hwnd, icon uintptr, tooltip string) *TrayIcon {
	t := &TrayIcon{
		hwnd:    hwnd,
		icon:    icon,
		uid:     1,
		tooltip: tooltip,
	}
	msgID, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(utf16Ptr("TaskbarCreated"))))
	t.taskbarCreatedId = uint32(msgID)
	t.Add()
	return t
}

// TaskbarCreatedMsg 返回 Explorer 重启后广播的 TaskbarCreated 消息编号，用于自动恢复托盘图标。
func (t *TrayIcon) TaskbarCreatedMsg() uint32 {
	if t == nil {
		return 0
	}
	return t.taskbarCreatedId
}

// Add 在系统托盘区添加图标（支持在任务栏重启后幂等重建）。
func (t *TrayIcon) Add() {
	if t == nil || t.hwnd == 0 {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = t.hwnd
	nid.UID = t.uid
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = wmAppTray
	nid.HIcon = t.icon
	copyUTF16Fixed(nid.SzTip[:], t.tooltip)
	ret, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	if ret != 0 {
		t.added = true
	}
}

// SetTooltip 动态更新托盘图标鼠标悬停提示文本。
func (t *TrayIcon) SetTooltip(tip string) {
	if t == nil || t.hwnd == 0 {
		return
	}
	t.tooltip = tip
	if !t.added {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = t.hwnd
	nid.UID = t.uid
	nid.UFlags = nifTip
	copyUTF16Fixed(nid.SzTip[:], tip)
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

// ShowBalloon 在隐藏到托盘时展示一次性轻量气球提示。
func (t *TrayIcon) ShowBalloon(title, text string) {
	if t == nil || t.hwnd == 0 || !t.added {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = t.hwnd
	nid.UID = t.uid
	nid.UFlags = nifInfo
	nid.DwInfoFlags = niifInfo
	copyUTF16Fixed(nid.SzInfoTitle[:], title)
	copyUTF16Fixed(nid.SzInfo[:], text)
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

// Remove 彻底退出前移除系统托盘图标，避免留下失效幽灵图标。
func (t *TrayIcon) Remove() {
	if t == nil || t.hwnd == 0 || !t.added {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = t.hwnd
	nid.UID = t.uid
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	t.added = false
}

// ShowContextMenu 在鼠标当前位置弹出托盘右键菜单，返回用户选中的菜单命令 ID。
func (t *TrayIcon) ShowContextMenu() uint32 {
	if t == nil || t.hwnd == 0 {
		return 0
	}
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return 0
	}
	defer procDestroyMenu.Call(menu)

	_, _, _ = procAppendMenuW.Call(menu, mfString, trayMenuShow, uintptr(unsafe.Pointer(utf16Ptr("显示主窗口"))))
	_, _, _ = procAppendMenuW.Call(menu, mfString, trayMenuDashboard, uintptr(unsafe.Pointer(utf16Ptr("打开仪表盘"))))
	_, _, _ = procAppendMenuW.Call(menu, mfString, trayMenuUpdate, uintptr(unsafe.Pointer(utf16Ptr("检查更新"))))
	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(menu, mfString, trayMenuExit, uintptr(unsafe.Pointer(utf16Ptr("彻底退出"))))

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	// Win32 规范：弹出托盘菜单前需先置前宿主窗口，否则点击外部区域菜单不会自动收起
	_, _, _ = procSetForegroundWindow.Call(t.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(
		menu,
		tpmRightButton|tpmBottomAlign|tpmReturnCmd,
		uintptr(pt.X),
		uintptr(pt.Y),
		0,
		t.hwnd,
		0,
	)
	_, _, _ = procPostMessageW.Call(t.hwnd, 0, 0, 0)
	return uint32(cmd)
}

func copyUTF16Fixed(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	u16, err := syscall.UTF16FromString(s)
	if err != nil {
		return
	}
	if len(u16) >= len(dst) {
		copy(dst[:len(dst)-1], u16[:len(dst)-1])
		dst[len(dst)-1] = 0
		return
	}
	copy(dst, u16)
}
