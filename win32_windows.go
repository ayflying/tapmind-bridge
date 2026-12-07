//go:build windows

package main

import (
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modGdi32    = windows.NewLazySystemDLL("gdi32.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modComctl32 = windows.NewLazySystemDLL("comctl32.dll")
	modShcore   = windows.NewLazySystemDLL("shcore.dll")
	modShell32  = windows.NewLazySystemDLL("shell32.dll")

	procRegisterClassExW        = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW         = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW          = modUser32.NewProc("DefWindowProcW")
	procDestroyWindow           = modUser32.NewProc("DestroyWindow")
	procShowWindow              = modUser32.NewProc("ShowWindow")
	procUpdateWindow            = modUser32.NewProc("UpdateWindow")
	procSetForegroundWindow     = modUser32.NewProc("SetForegroundWindow")
	procGetMessageW             = modUser32.NewProc("GetMessageW")
	procTranslateMessage        = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW        = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage         = modUser32.NewProc("PostQuitMessage")
	procPostMessageW            = modUser32.NewProc("PostMessageW")
	procSendMessageW            = modUser32.NewProc("SendMessageW")
	procMoveWindow              = modUser32.NewProc("MoveWindow")
	procGetClientRect           = modUser32.NewProc("GetClientRect")
	procGetWindowTextLengthW    = modUser32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW          = modUser32.NewProc("GetWindowTextW")
	procSetWindowTextW          = modUser32.NewProc("SetWindowTextW")
	procEnableWindow            = modUser32.NewProc("EnableWindow")
	procLoadCursorW             = modUser32.NewProc("LoadCursorW")
	procLoadIconW               = modUser32.NewProc("LoadIconW")
	procDestroyIcon             = modUser32.NewProc("DestroyIcon")
	procMessageBoxW             = modUser32.NewProc("MessageBoxW")
	procCreatePopupMenu         = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW             = modUser32.NewProc("AppendMenuW")
	procTrackPopupMenu          = modUser32.NewProc("TrackPopupMenu")
	procDestroyMenu             = modUser32.NewProc("DestroyMenu")
	procGetCursorPos            = modUser32.NewProc("GetCursorPos")
	procRegisterWindowMessageW  = modUser32.NewProc("RegisterWindowMessageW")
	procSetProcessDPIAware      = modUser32.NewProc("SetProcessDPIAware")
	procSetProcessDpiAwareness  = modShcore.NewProc("SetProcessDpiAwareness")
	procGetModuleHandleW        = modKernel32.NewProc("GetModuleHandleW")
	procCreateFontW             = modGdi32.NewProc("CreateFontW")
	procDeleteObject            = modGdi32.NewProc("DeleteObject")
	procInitCommonControlsEx    = modComctl32.NewProc("InitCommonControlsEx")
	procShellNotifyIconW        = modShell32.NewProc("Shell_NotifyIconW")
	procExtractIconExW          = modShell32.NewProc("ExtractIconExW")
)

const (
	wsOverlappedWindow = 0x00CF0000
	wsVisible          = 0x10000000
	wsChild            = 0x40000000
	wsTabStop          = 0x00010000
	wsVScroll          = 0x00200000
	wsHScroll          = 0x00100000
	wsBorder           = 0x00800000
	wsExClientEdge     = 0x00000200

	esLeft        = 0x0000
	esMultiline   = 0x0004
	esAutoVScroll = 0x0040
	esAutoHScroll = 0x0080
	esReadOnly    = 0x0800

	bsPushButton    = 0x00000000
	bsDefPushButton = 0x00000001

	ssLeft         = 0x00000000
	ssCenterImage  = 0x00000200
	ssEndEllipsis  = 0x0000C000

	lvsReport        = 0x0001
	lvsSingleSel     = 0x0004
	lvsShowSelAlways = 0x0008

	lvsExFullRowSelect = 0x00000020
	lvsExGridLines     = 0x00000001
	lvsExDoubleBuffer  = 0x00010000

	lvcfFmt     = 0x0001
	lvcfWidth   = 0x0002
	lvcfText    = 0x0004
	lvcfSubItem = 0x0008
	lvcfmtLeft  = 0x0000

	lvifText = 0x0001

	lvmFirst               = 0x1000
	lvmDeleteAllItems      = lvmFirst + 9
	lvmSetExtendedStyle    = lvmFirst + 54
	lvmInsertItemW         = lvmFirst + 77
	lvmInsertColumnW       = lvmFirst + 97
	lvmSetItemTextW        = lvmFirst + 116
	lvmSetColumnWidth      = lvmFirst + 30

	wmDestroy         = 0x0002
	wmSize            = 0x0005
	wmSetFont         = 0x0030
	wmSetIcon         = 0x0080
	wmClose           = 0x0010
	iconSmall         = 0
	iconBig           = 1
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	wmCommand         = 0x0111
	wmGetMinMax       = 0x0024
	wmLButtonUp       = 0x0202
	wmLButtonDblClk   = 0x0203
	wmRButtonUp       = 0x0205
	wmContextMenu     = 0x007B
	wmApp             = 0x8000
	wmAppUIUpdate     = wmApp + 1
	wmAppTray         = wmApp + 2

	emSetSel        = 0x00B1
	emReplaceSel    = 0x00C2
	emScrollCaret   = 0x00B7
	emSetLimitText  = 0x00C5

	swHide        = 0
	swShow        = 5
	swRestore     = 9
	colorBtnFace  = 15
	idcArrow      = 32512
	idiApp        = 32512
	cwUseDefault  = 0x80000000
	iccListView   = 0x00000001
	iccStandard   = 0x00004000

	mbYesNo       = 0x00000004
	mbOK          = 0x00000000
	mbIconInfo    = 0x00000040
	mbIconWarn    = 0x00000030
	idYes         = 6

	fwNormal      = 400
	fwSemiBold    = 600
	defaultCharSet = 1
	cleartypeQual = 5
)

type point struct {
	X int32
	Y int32
}

type rect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type minMaxInfo struct {
	Reserved     point
	MaxSize      point
	MaxPosition  point
	MinTrackSize point
	MaxTrackSize point
}

type wndClassExW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	Private uint32
}

type initCommonControlsExStruct struct {
	Size uint32
	ICC  uint32
}

type lvColumnW struct {
	Mask       uint32
	Fmt        int32
	Cx         int32
	Text       *uint16
	CchTextMax int32
	SubItem    int32
	Image      int32
	Order      int32
	CxMin      int32
	CxDefault  int32
	CxIdeal    int32
}

type lvItemW struct {
	Mask       uint32
	Item       int32
	SubItem    int32
	State      uint32
	StateMask  uint32
	Text       *uint16
	CchTextMax int32
	Image      int32
	LParam     uintptr
	Indent     int32
	GroupID    int32
	Columns    uint32
	PuColumns  uintptr
	PiColFmt   uintptr
	Group      int32
}

func utf16Ptr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func enableHighDPI() {
	if procSetProcessDpiAwareness.Find() == nil {
		// PROCESS_PER_MONITOR_DPI_AWARE = 2
		_, _, _ = procSetProcessDpiAwareness.Call(2)
		return
	}
	if procSetProcessDPIAware.Find() == nil {
		_, _, _ = procSetProcessDPIAware.Call()
	}
}

func initCommonControls() {
	ic := initCommonControlsExStruct{
		Size: uint32(unsafe.Sizeof(initCommonControlsExStruct{})),
		ICC:  iccListView | iccStandard,
	}
	_, _, _ = procInitCommonControlsEx.Call(uintptr(unsafe.Pointer(&ic)))
}

func getModuleHandle() uintptr {
	h, _, _ := procGetModuleHandleW.Call(0)
	return h
}

func createFont(height int32, weight int32, face string) uintptr {
	h, _, _ := procCreateFontW.Call(
		uintptr(height),
		0, 0, 0,
		uintptr(weight),
		0, 0, 0,
		defaultCharSet,
		0, 0,
		cleartypeQual,
		0,
		uintptr(unsafe.Pointer(utf16Ptr(face))),
	)
	return h
}

func setControlFont(hwnd, font uintptr) {
	if hwnd != 0 && font != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetFont, font, 1)
	}
}

func getWindowText(hwnd uintptr) string {
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	_, _, _ = procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), n+1)
	return syscall.UTF16ToString(buf)
}

func setWindowText(hwnd uintptr, text string) {
	_, _, _ = procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(utf16Ptr(text))))
}

func enableWindow(hwnd uintptr, enabled bool) {
	v := uintptr(0)
	if enabled {
		v = 1
	}
	_, _, _ = procEnableWindow.Call(hwnd, v)
}

func moveWindow(hwnd uintptr, x, y, w, h int32) {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	_, _, _ = procMoveWindow.Call(hwnd, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 1)
}

func showMessageBox(owner uintptr, title, text string, flags uintptr) int32 {
	ret, _, _ := procMessageBoxW.Call(
		owner,
		uintptr(unsafe.Pointer(utf16Ptr(text))),
		uintptr(unsafe.Pointer(utf16Ptr(title))),
		flags,
	)
	return int32(ret)
}

func lvInsertColumn(hwnd uintptr, idx int32, width int32, title string) {
	col := lvColumnW{
		Mask:    lvcfFmt | lvcfWidth | lvcfText | lvcfSubItem,
		Fmt:     lvcfmtLeft,
		Cx:      width,
		Text:    utf16Ptr(title),
		SubItem: idx,
	}
	_, _, _ = procSendMessageW.Call(hwnd, lvmInsertColumnW, uintptr(idx), uintptr(unsafe.Pointer(&col)))
}

func lvSetColumnWidth(hwnd uintptr, idx int32, width int32) {
	_, _, _ = procSendMessageW.Call(hwnd, lvmSetColumnWidth, uintptr(idx), uintptr(width))
}

func lvClear(hwnd uintptr) {
	_, _, _ = procSendMessageW.Call(hwnd, lvmDeleteAllItems, 0, 0)
}

func lvAddRow(hwnd uintptr, row int32, cols ...string) {
	if len(cols) == 0 {
		return
	}
	item := lvItemW{
		Mask: lvifText,
		Item: row,
		Text: utf16Ptr(cols[0]),
	}
	_, _, _ = procSendMessageW.Call(hwnd, lvmInsertItemW, 0, uintptr(unsafe.Pointer(&item)))
	for i := 1; i < len(cols); i++ {
		sub := lvItemW{
			Mask:    lvifText,
			Item:    row,
			SubItem: int32(i),
			Text:    utf16Ptr(cols[i]),
		}
		_, _, _ = procSendMessageW.Call(hwnd, lvmSetItemTextW, uintptr(row), uintptr(unsafe.Pointer(&sub)))
	}
}

// loadAppIcons 从当前可执行文件内嵌的 Windows PE 图标资源读取大/小图标句柄（用于任务栏、窗口标题栏与系统托盘）；
// 若运行在无 PE 资源图标的测试二进制下，则回退系统默认应用图标。
func loadAppIcons() (bigIcon, smallIcon uintptr, owned bool) {
	if exePath, err := os.Executable(); err == nil && exePath != "" {
		var large, small uintptr
		ret, _, _ := procExtractIconExW.Call(
			uintptr(unsafe.Pointer(utf16Ptr(exePath))),
			0,
			uintptr(unsafe.Pointer(&large)),
			uintptr(unsafe.Pointer(&small)),
			1,
		)
		if ret > 0 && (large != 0 || small != 0) {
			if large == 0 {
				large = small
			}
			if small == 0 {
				small = large
			}
			return large, small, true
		}
	}
	def, _, _ := procLoadIconW.Call(0, idiApp)
	return def, def, false
}

func destroyAppIcons(bigIcon, smallIcon uintptr, owned bool) {
	if !owned {
		return
	}
	if bigIcon != 0 {
		_, _, _ = procDestroyIcon.Call(bigIcon)
	}
	if smallIcon != 0 && smallIcon != bigIcon {
		_, _, _ = procDestroyIcon.Call(smallIcon)
	}
}
