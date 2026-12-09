//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	ctrlServerEdit    = 101
	ctrlConnectBtn    = 102
	ctrlDisconnectBtn = 103
	ctrlReauthBtn     = 104
	ctrlUpdateBtn     = 105
	ctrlStatusLabel   = 106
	ctrlDevTitle      = 107
	ctrlDevList       = 108
	ctrlLogTitle      = 109
	ctrlLogEdit       = 110
	ctrlDashboardBtn  = 111

	maxLogLines = 600
)

var globalApp *BridgeApp

// BridgeApp 协调 Windows 原生可视化窗口、本机 ADB 扫描、浏览器自动授权、WS 反向长连接与自动更新。
type BridgeApp struct {
	version    string
	hostname   string
	configPath string

	cfgMu sync.RWMutex
	cfg   BridgeConfig

	rootCtx    context.Context
	rootCancel context.CancelFunc

	connMu     sync.Mutex
	connCancel context.CancelFunc
	connecting bool

	updateMu       sync.Mutex
	checkingUpdate bool

	// Win32 控件句柄（仅在主 UI 线程访问）
	hwnd          uintptr
	hIcon         uintptr
	hIconSmall    uintptr
	iconsOwned    bool
	tray          *TrayIcon
	trayHintShown bool
	fontUI        uintptr
	fontBold      uintptr
	fontMono      uintptr
	hServerLabel  uintptr
	hServerEdit   uintptr
	hConnectBtn   uintptr
	hDisconnBtn   uintptr
	hReauthBtn    uintptr
	hDashboardBtn uintptr
	hUpdateBtn    uintptr
	hStatusLabel  uintptr
	hDevTitle    uintptr
	hDevList     uintptr
	hLogTitle    uintptr
	hLogEdit     uintptr

	uiQueueMu sync.Mutex
	uiQueue   []func()
	logLines  []string
}

func runGUI(cfg BridgeConfig, configPath, version string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	enableHighDPI()
	initCommonControls()

	hostname, _ := os.Hostname()
	if strings.TrimSpace(hostname) == "" {
		hostname = "Windows-PC"
	}

	rootCtx, rootCancel := context.WithCancel(context.Background())
	app := &BridgeApp{
		version:    version,
		hostname:   hostname,
		configPath: configPath,
		cfg:        cfg,
		rootCtx:    rootCtx,
		rootCancel: rootCancel,
	}
	globalApp = app

	if err := app.createMainWindow(); err != nil {
		rootCancel()
		return err
	}

	app.startBackgroundWorkers()

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	app.stopConnection()
	if app.tray != nil {
		app.tray.Remove()
	}
	rootCancel()
	app.cleanupFonts()
	CleanupOldUpdateFiles()
	return nil
}

func (a *BridgeApp) createMainWindow() error {
	hInst := getModuleHandle()
	className := utf16Ptr("TapMindBridgeMainWindow")

	hCursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	hIconBig, hIconSm, owned := loadAppIcons()
	a.hIcon = hIconBig
	a.hIconSmall = hIconSm
	a.iconsOwned = owned

	wc := wndClassExW{
		Size:       uint32(unsafe.Sizeof(wndClassExW{})),
		WndProc:    syscall.NewCallback(bridgeWndProc),
		Instance:   hInst,
		Icon:       hIconBig,
		Cursor:     hCursor,
		Background: colorBtnFace + 1,
		ClassName:  className,
		IconSm:     hIconSm,
	}
	if atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		return fmt.Errorf("注册窗口类失败: %w", err)
	}

	// 左上角标题固定展示工具名称与版本号，方便一眼核对版本
	title := fmt.Sprintf("TapMind Bridge v%s", a.version)
	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16Ptr(title))),
		wsOverlappedWindow|wsVisible,
		cwUseDefault, cwUseDefault,
		980, 640,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("创建主窗口失败: %w", err)
	}
	a.hwnd = hwnd
	_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconBig, hIconBig)
	_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, hIconSm)

	a.fontUI = createFont(-14, fwNormal, "Microsoft YaHei UI")
	a.fontBold = createFont(-14, fwSemiBold, "Microsoft YaHei UI")
	a.fontMono = createFont(-13, fwNormal, "Consolas")

	a.createControls(hInst)
	a.layoutControls()

	a.tray = NewTrayIcon(a.hwnd, a.hIconSmall, fmt.Sprintf("TapMind Bridge v%s - 未连接", a.version))

	_, _, _ = procShowWindow.Call(hwnd, swShow)
	_, _, _ = procUpdateWindow.Call(hwnd)
	return nil
}

func (a *BridgeApp) createControls(hInst uintptr) {
	createChild := func(exStyle uint32, cls, text string, style uint32, id uintptr) uintptr {
		h, _, _ := procCreateWindowExW.Call(
			uintptr(exStyle),
			uintptr(unsafe.Pointer(utf16Ptr(cls))),
			uintptr(unsafe.Pointer(utf16Ptr(text))),
			uintptr(wsChild|wsVisible|style),
			0, 0, 10, 10,
			a.hwnd, id, hInst, 0,
		)
		return h
	}

	a.hServerLabel = createChild(0, "STATIC", "服务器：", ssLeft|ssCenterImage, 0)
	a.hServerEdit = createChild(wsExClientEdge, "EDIT", a.cfg.ServerURL, esLeft|esAutoHScroll|wsTabStop, ctrlServerEdit)
	a.hConnectBtn = createChild(0, "BUTTON", "连接", bsDefPushButton|wsTabStop, ctrlConnectBtn)
	a.hDisconnBtn = createChild(0, "BUTTON", "断开", bsPushButton|wsTabStop, ctrlDisconnectBtn)
	a.hReauthBtn = createChild(0, "BUTTON", "重新授权", bsPushButton|wsTabStop, ctrlReauthBtn)
	a.hDashboardBtn = createChild(0, "BUTTON", "打开仪表盘", bsPushButton|wsTabStop, ctrlDashboardBtn)
	a.hUpdateBtn = createChild(0, "BUTTON", "检查更新", bsPushButton|wsTabStop, ctrlUpdateBtn)
	a.hStatusLabel = createChild(0, "STATIC", "连接状态：未连接（输入 TapMind 服务地址后点击连接将自动通过浏览器完成账号授权）", ssLeft|ssCenterImage|ssEndEllipsis, ctrlStatusLabel)

	a.hDevTitle = createChild(0, "STATIC", "已连接的本机手机（0 台）", ssLeft|ssCenterImage, ctrlDevTitle)
	a.hDevList = createChild(wsExClientEdge, "SysListView32", "", lvsReport|lvsSingleSel|lvsShowSelAlways|wsTabStop, ctrlDevList)
	_, _, _ = procSendMessageW.Call(a.hDevList, lvmSetExtendedStyle, 0, lvsExFullRowSelect|lvsExGridLines|lvsExDoubleBuffer)
	lvInsertColumn(a.hDevList, 0, 190, "序列号")
	lvInsertColumn(a.hDevList, 1, 160, "机型")
	lvInsertColumn(a.hDevList, 2, 230, "状态")
	lvInsertColumn(a.hDevList, 3, 85, "通道")
	lvInsertColumn(a.hDevList, 4, 150, "设备代号")

	a.hLogTitle = createChild(0, "STATIC", "执行日志", ssLeft|ssCenterImage, ctrlLogTitle)
	a.hLogEdit = createChild(wsExClientEdge, "EDIT", "", esMultiline|esReadOnly|esAutoVScroll|wsVScroll|wsTabStop, ctrlLogEdit)
	_, _, _ = procSendMessageW.Call(a.hLogEdit, emSetLimitText, 512*1024, 0)

	for _, h := range []uintptr{
		a.hServerLabel, a.hServerEdit, a.hConnectBtn, a.hDisconnBtn,
		a.hReauthBtn, a.hDashboardBtn, a.hUpdateBtn, a.hStatusLabel, a.hDevList,
	} {
		setControlFont(h, a.fontUI)
	}
	setControlFont(a.hDevTitle, a.fontBold)
	setControlFont(a.hLogTitle, a.fontBold)
	setControlFont(a.hLogEdit, a.fontMono)

	enableWindow(a.hDisconnBtn, false)
}

func (a *BridgeApp) layoutControls() {
	if a.hwnd == 0 {
		return
	}
	var rc rect
	_, _, _ = procGetClientRect.Call(a.hwnd, uintptr(unsafe.Pointer(&rc)))
	w := rc.Right - rc.Left
	h := rc.Bottom - rc.Top
	if w < 300 || h < 240 {
		return
	}

	const pad int32 = 12
	const gap int32 = 8
	const rowH int32 = 28

	// 第 1 行：服务器地址 + 操作按钮
	y := pad
	labelW := int32(60)
	btnConnW := int32(64)
	btnDiscW := int32(64)
	btnAuthW := int32(78)
	btnDashW := int32(92)
	btnUpdW := int32(78)
	rightButtonsW := btnConnW + btnDiscW + btnAuthW + btnDashW + btnUpdW + gap*5
	editW := w - pad*2 - labelW - rightButtonsW - gap
	if editW < 140 {
		editW = 140
	}

	x := pad
	moveWindow(a.hServerLabel, x, y, labelW, rowH)
	x += labelW
	moveWindow(a.hServerEdit, x, y, editW, rowH)
	x += editW + gap
	moveWindow(a.hConnectBtn, x, y, btnConnW, rowH)
	x += btnConnW + gap
	moveWindow(a.hDisconnBtn, x, y, btnDiscW, rowH)
	x += btnDiscW + gap
	moveWindow(a.hReauthBtn, x, y, btnAuthW, rowH)
	x += btnAuthW + gap
	moveWindow(a.hDashboardBtn, x, y, btnDashW, rowH)
	x += btnDashW + gap
	moveWindow(a.hUpdateBtn, x, y, btnUpdW, rowH)

	// 第 2 行：连接状态提示
	y += rowH + 6
	moveWindow(a.hStatusLabel, pad, y, w-pad*2, 22)

	// 剩余区域按 上（手机列表 44%）/ 下（执行日志 56%）分配
	y += 26
	remain := h - y - pad
	if remain < 160 {
		remain = 160
	}
	titleH := int32(22)
	sectionGap := int32(10)
	contentH := remain - titleH*2 - sectionGap - 8
	if contentH < 80 {
		contentH = 80
	}
	devH := int32(float64(contentH) * 0.44)
	if devH < 90 {
		devH = 90
	}
	logH := contentH - devH
	if logH < 90 {
		logH = 90
	}

	moveWindow(a.hDevTitle, pad, y, w-pad*2, titleH)
	y += titleH + 4
	moveWindow(a.hDevList, pad, y, w-pad*2, devH)
	a.resizeDeviceColumns(w - pad*2 - 24)

	y += devH + sectionGap
	moveWindow(a.hLogTitle, pad, y, w-pad*2, titleH)
	y += titleH + 4
	moveWindow(a.hLogEdit, pad, y, w-pad*2, logH)
}

func (a *BridgeApp) resizeDeviceColumns(totalW int32) {
	if totalW < 400 || a.hDevList == 0 {
		return
	}
	c0 := totalW * 24 / 100
	c1 := totalW * 20 / 100
	c2 := totalW * 30 / 100
	c3 := totalW * 10 / 100
	c4 := totalW - c0 - c1 - c2 - c3
	lvSetColumnWidth(a.hDevList, 0, c0)
	lvSetColumnWidth(a.hDevList, 1, c1)
	lvSetColumnWidth(a.hDevList, 2, c2)
	lvSetColumnWidth(a.hDevList, 3, c3)
	lvSetColumnWidth(a.hDevList, 4, c4)
}

func (a *BridgeApp) postUI(fn func()) {
	a.uiQueueMu.Lock()
	a.uiQueue = append(a.uiQueue, fn)
	a.uiQueueMu.Unlock()
	if a.hwnd != 0 {
		_, _, _ = procPostMessageW.Call(a.hwnd, wmAppUIUpdate, 0, 0)
	}
}

func (a *BridgeApp) drainUIQueue() {
	a.uiQueueMu.Lock()
	tasks := a.uiQueue
	a.uiQueue = nil
	a.uiQueueMu.Unlock()
	for _, fn := range tasks {
		fn()
	}
}

func (a *BridgeApp) logf(format string, args ...interface{}) {
	ts := time.Now().Format("15:04:05")
	line := fmt.Sprintf("[%s] %s", ts, fmt.Sprintf(format, args...))
	a.postUI(func() {
		a.logLines = append(a.logLines, line)
		if len(a.logLines) > maxLogLines {
			a.logLines = a.logLines[len(a.logLines)-maxLogLines:]
		}
		fullText := strings.Join(a.logLines, "\r\n")
		setWindowText(a.hLogEdit, fullText)
		n, _, _ := procGetWindowTextLengthW.Call(a.hLogEdit)
		_, _, _ = procSendMessageW.Call(a.hLogEdit, emSetSel, n, n)
		_, _, _ = procSendMessageW.Call(a.hLogEdit, emScrollCaret, 0, 0)
	})
}

func (a *BridgeApp) setStatus(text string) {
	a.postUI(func() {
		setWindowText(a.hStatusLabel, "连接状态："+text)
		if a.tray != nil {
			a.tray.SetTooltip(fmt.Sprintf("TapMind Bridge v%s - %s", a.version, text))
		}
	})
}

func (a *BridgeApp) updateDeviceList(devs []ADBDevice) {
	cp := append([]ADBDevice(nil), devs...)
	a.postUI(func() {
		lvClear(a.hDevList)
		usbCount := 0
		wifiCount := 0
		for i, d := range cp {
			if d.Transport == "WiFi" {
				wifiCount++
			} else {
				usbCount++
			}
			model := d.Model
			if model == "" {
				model = "-"
			}
			devCode := d.Device
			if devCode == "" {
				devCode = d.Product
			}
			if devCode == "" {
				devCode = "-"
			}
			lvAddRow(a.hDevList, int32(i), d.Serial, model, d.StateLabel(), d.Transport, devCode)
		}
		if len(cp) == 0 {
			setWindowText(a.hDevTitle, "已连接的本机手机（0 台）")
		} else {
			setWindowText(a.hDevTitle, fmt.Sprintf("已连接的本机手机（USB %d 台 / WiFi %d 台）", usbCount, wifiCount))
		}
	})
}

func (a *BridgeApp) setConnectButtons(active bool) {
	a.postUI(func() {
		enableWindow(a.hServerEdit, !active)
		enableWindow(a.hConnectBtn, !active)
		enableWindow(a.hDisconnBtn, active)
	})
}

func (a *BridgeApp) startBackgroundWorkers() {
	a.logf("TapMind Bridge v%s 已启动（本机名：%s）", a.version, a.hostname)

	// 1. 启动本机 ADB Server 并持续监控 USB 手机插拔
	go a.watchLocalADB()

	// 2. 若已保存服务器地址和授权令牌，自动发起 WebSocket 长连接
	a.cfgMu.RLock()
	autoServer := a.cfg.ServerURL
	autoToken := a.cfg.Token
	a.cfgMu.RUnlock()
	if autoServer != "" && autoToken != "" {
		a.logf("检测到已保存的授权配置，正在自动连接 %s ...", autoServer)
		a.beginConnect(false)
	} else if autoServer != "" {
		a.logf("已加载服务器地址 %s，点击「连接」将自动通过浏览器完成账号授权", autoServer)
	} else {
		a.logf("请在顶部输入 TapMind 服务器地址后点击「连接」")
	}

	// 3. 启动 3 秒后检查一次更新，之后每 6 小时检查一次
	go func() {
		select {
		case <-time.After(3 * time.Second):
			a.triggerUpdateCheck(false)
		case <-a.rootCtx.Done():
			return
		}
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				a.triggerUpdateCheck(false)
			case <-a.rootCtx.Done():
				return
			}
		}
	}()
}

func (a *BridgeApp) watchLocalADB() {
	a.cfgMu.RLock()
	adbBin := ResolveADBBin(a.cfg.ADBBin)
	a.cfgMu.RUnlock()

	a.logf("正在检查本机 ADB 工具: %s", adbBin)
	if err := EnsureLocalADB(a.rootCtx, adbBin); err != nil {
		a.logf("启动本机 ADB 失败（请确认已安装 platform-tools 或把 adb.exe 放到同目录）: %v", err)
	} else {
		a.logf("本机 ADB Server 已就绪")
	}

	var lastSig string
	lastErrReported := false
	wifiScanner := NewWifiKeepaliveScanner()
	var lastWifiScan time.Time

	healWifi := func(devs []ADBDevice) bool {
		mdnsSvcs, _ := QueryMDNSServices(a.rootCtx, adbBin)
		now := time.Now()
		targets := wifiScanner.PlanReconnects(now, devs, mdnsSvcs)
		if len(targets) == 0 {
			return false
		}
		reconnected := false
		for _, tgt := range targets {
			if a.rootCtx.Err() != nil {
				break
			}
			_, err := ConnectADBDevice(a.rootCtx, adbBin, tgt.Address)
			wifiScanner.RecordAttempt(tgt.Key, err == nil, time.Now())
			if err == nil {
				reconnected = true
				if tgt.Instance != "" {
					a.logf("[WiFi 保活] 已自动连接局域网设备: %s (%s)", tgt.Instance, tgt.Address)
				} else {
					a.logf("[WiFi 保活] 已自动重连设备: %s", tgt.Address)
				}
			}
		}
		return reconnected
	}

	scanOnce := func() {
		devs, err := QueryADBDevices(a.rootCtx, adbBin)
		if err != nil {
			if !lastErrReported {
				a.logf("扫描本机手机失败: %v", err)
				lastErrReported = true
			}
			return
		}
		lastErrReported = false

		hasOfflineWifi := false
		for _, d := range devs {
			if d.Transport == "WiFi" && d.State == "offline" {
				hasOfflineWifi = true
				break
			}
		}
		if hasOfflineWifi || time.Since(lastWifiScan) >= 15*time.Second {
			lastWifiScan = time.Now()
			if healWifi(devs) {
				if refreshed, rerr := QueryADBDevices(a.rootCtx, adbBin); rerr == nil {
					devs = refreshed
				}
			}
		}

		sig := DevicesSignature(devs)
		if sig != lastSig {
			lastSig = sig
			a.updateDeviceList(devs)
			if len(devs) == 0 {
				a.logf("当前未检测到已连接的 USB / WiFi 手机")
			} else {
				summary := make([]string, 0, len(devs))
				for _, d := range devs {
					name := d.Serial
					if d.Model != "" {
						name += "(" + d.Model + ")"
					}
					summary = append(summary, fmt.Sprintf("%s[%s]", name, d.State))
				}
				a.logf("检测到设备变更（共 %d 台）：%s", len(devs), strings.Join(summary, "，"))
			}
		}
	}

	scanOnce()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			scanOnce()
		case <-a.rootCtx.Done():
			return
		}
	}
}

func (a *BridgeApp) beginConnect(forceReauth bool) {
	serverInput := strings.TrimSpace(getWindowText(a.hServerEdit))
	normServer, err := NormalizeServerBaseURL(serverInput)
	if err != nil {
		a.logf("服务器地址格式错误: %v", err)
		showMessageBox(a.hwnd, "TapMind Bridge", err.Error(), mbOK|mbIconWarn)
		return
	}
	if normServer == "" {
		showMessageBox(a.hwnd, "TapMind Bridge", "请先输入 TapMind 服务器地址（默认 https://tapmind.mysonow.com）。", mbOK|mbIconWarn)
		return
	}
	setWindowText(a.hServerEdit, normServer)

	a.stopConnection()

	a.cfgMu.Lock()
	if a.cfg.ServerURL != normServer {
		// 更换服务器时清除旧服务器令牌，自动触发新服务器授权
		a.cfg.ServerURL = normServer
		a.cfg.Token = ""
		a.cfg.Username = ""
	}
	if forceReauth {
		a.cfg.Token = ""
		a.cfg.Username = ""
	}
	cfgSnapshot := a.cfg
	_ = SaveConfig(a.configPath, cfgSnapshot)
	a.cfgMu.Unlock()

	connCtx, connCancel := context.WithCancel(a.rootCtx)
	a.connMu.Lock()
	a.connCancel = connCancel
	a.connecting = true
	a.connMu.Unlock()
	a.setConnectButtons(true)

	go func() {
		defer func() {
			a.connMu.Lock()
			if a.connCancel != nil {
				a.connecting = false
			}
			a.connMu.Unlock()
			a.setConnectButtons(false)
		}()

		if cfgSnapshot.Token == "" {
			a.setStatus("等待浏览器自动授权...")
			res, err := AuthorizeViaBrowser(connCtx, cfgSnapshot.ServerURL, a.hostname, a.version, a.logf)
			if err != nil {
				a.logf("自动授权未完成: %v", err)
				a.setStatus("未授权")
				return
			}
			a.cfgMu.Lock()
			a.cfg.Token = res.Token
			a.cfg.Username = res.Username
			cfgSnapshot = a.cfg
			_ = SaveConfig(a.configPath, cfgSnapshot)
			a.cfgMu.Unlock()
			a.logf("账号「%s」自动授权成功，令牌已保存", res.Username)
		}

		runner := NewTunnelRunner(cfgSnapshot, a.hostname, a.version, TunnelCallbacks{
			OnState: a.setStatus,
			OnLog:   a.logf,
			OnAuthInvalid: func() {
				a.cfgMu.Lock()
				a.cfg.Token = ""
				_ = SaveConfig(a.configPath, a.cfg)
				a.cfgMu.Unlock()
				a.postUI(func() {
					showMessageBox(a.hwnd, "TapMind Bridge", "当前授权令牌已失效或账号已停用，请点击「连接」重新完成浏览器授权。", mbOK|mbIconWarn)
				})
			},
		})
		runner.Run(connCtx)
	}()
}

func (a *BridgeApp) stopConnection() {
	a.connMu.Lock()
	cancel := a.connCancel
	a.connCancel = nil
	a.connecting = false
	a.connMu.Unlock()
	if cancel != nil {
		cancel()
	}
	a.setConnectButtons(false)
}

func (a *BridgeApp) triggerUpdateCheck(manual bool) {
	a.updateMu.Lock()
	if a.checkingUpdate {
		a.updateMu.Unlock()
		return
	}
	a.checkingUpdate = true
	a.updateMu.Unlock()

	go func() {
		defer func() {
			a.updateMu.Lock()
			a.checkingUpdate = false
			a.updateMu.Unlock()
		}()

		a.cfgMu.RLock()
		cfg := a.cfg
		a.cfgMu.RUnlock()

		if manual {
			a.logf("正在从 %s/%s 检查新版本...", cfg.GiteaBaseURL, cfg.GiteaRepo)
		}
		rel, err := CheckLatestRelease(a.rootCtx, cfg)
		if err != nil {
			if manual {
				a.logf("检查更新失败: %v", err)
				a.postUI(func() {
					showMessageBox(a.hwnd, "检查更新", fmt.Sprintf("检查更新失败：%v", err), mbOK|mbIconWarn)
				})
			}
			return
		}
		if rel == nil || CompareSemver(a.version, rel.Version) >= 0 {
			if manual {
				a.logf("当前已是最新版本 v%s", a.version)
				a.postUI(func() {
					showMessageBox(a.hwnd, "检查更新", fmt.Sprintf("当前版本 v%s 已是最新版本。", a.version), mbOK|mbIconInfo)
				})
			}
			return
		}

		a.logf("发现新版本 v%s（当前 v%s），等待确认更新", rel.Version, a.version)
		a.postUI(func() {
			notes := strings.TrimSpace(rel.Notes)
			if len(notes) > 360 {
				notes = notes[:360] + "..."
			}
			msg := fmt.Sprintf("发现 TapMind Bridge 新版本 v%s（当前 v%s）。\n\n是否立即下载更新并自动重启？", rel.Version, a.version)
			if notes != "" {
				msg += "\n\n更新说明：\n" + notes
			}
			if showMessageBox(a.hwnd, "发现新版本", msg, mbYesNo|mbIconInfo) == idYes {
				go a.performUpdate(rel)
			}
		})
	}()
}

func (a *BridgeApp) performUpdate(rel *ReleaseInfo) {
	a.stopConnection()
	a.setStatus(fmt.Sprintf("正在更新至 v%s...", rel.Version))
	if err := DownloadAndApplyUpdate(a.rootCtx, rel, a.logf); err != nil {
		a.logf("自动更新失败: %v", err)
		a.setStatus("更新失败")
		a.postUI(func() {
			showMessageBox(a.hwnd, "自动更新失败", err.Error(), mbOK|mbIconWarn)
		})
		return
	}
	a.logf("新版本已启动，当前旧进程即将退出...")
	a.postUI(func() {
		a.exitApp()
	})
}

func (a *BridgeApp) hideToTray() {
	if a.hwnd == 0 {
		return
	}
	_, _, _ = procShowWindow.Call(a.hwnd, swHide)
	a.logf("窗口已隐藏到系统托盘继续在后台运行，右键托盘图标可彻底退出")
	if a.tray != nil && !a.trayHintShown {
		a.trayHintShown = true
		a.tray.ShowBalloon(
			fmt.Sprintf("TapMind Bridge v%s", a.version),
			"程序已最小化到系统托盘并保持后台连接，右键托盘图标可彻底退出。",
		)
	}
}

func (a *BridgeApp) showFromTray() {
	if a.hwnd == 0 {
		return
	}
	showAndFocusWindow(a.hwnd)
}

func (a *BridgeApp) exitApp() {
	a.stopConnection()
	if a.tray != nil {
		a.tray.Remove()
	}
	CleanupOldUpdateFiles()
	if a.hwnd != 0 {
		_, _, _ = procDestroyWindow.Call(a.hwnd)
	}
}

func (a *BridgeApp) openDashboard() {
	raw := strings.TrimSpace(getWindowText(a.hServerEdit))
	if raw == "" {
		a.cfgMu.RLock()
		raw = strings.TrimSpace(a.cfg.ServerURL)
		a.cfgMu.RUnlock()
	}
	base, err := NormalizeServerBaseURL(raw)
	if err != nil || base == "" {
		msg := "请先输入有效的 TapMind 服务器地址"
		if err != nil {
			msg = "服务器地址格式无效：" + err.Error()
		}
		a.logf("打开仪表盘失败: %s", msg)
		showMessageBox(a.hwnd, "打开仪表盘", msg, mbOK|mbIconWarn)
		return
	}
	target := base + "/"
	a.logf("正在打开 TapMind 仪表盘: %s", target)
	if err := openSystemBrowser(target); err != nil {
		a.logf("打开浏览器失败: %v", err)
		showMessageBox(a.hwnd, "打开仪表盘", "无法启动系统默认浏览器："+err.Error(), mbOK|mbIconWarn)
	}
}

func (a *BridgeApp) handleTrayEvent(lParam uintptr) {
	ev := uint32(lParam & 0xFFFF)
	switch ev {
	case wmLButtonUp, wmLButtonDblClk:
		a.showFromTray()
	case wmRButtonUp, wmContextMenu:
		if a.tray == nil {
			return
		}
		switch a.tray.ShowContextMenu() {
		case trayMenuShow:
			a.showFromTray()
		case trayMenuDashboard:
			a.openDashboard()
		case trayMenuUpdate:
			a.showFromTray()
			a.triggerUpdateCheck(true)
		case trayMenuExit:
			a.exitApp()
		}
	}
}

func (a *BridgeApp) cleanupFonts() {
	for _, f := range []uintptr{a.fontUI, a.fontBold, a.fontMono} {
		if f != 0 {
			_, _, _ = procDeleteObject.Call(f)
		}
	}
	destroyAppIcons(a.hIcon, a.hIconSmall, a.iconsOwned)
	a.hIcon = 0
	a.hIconSmall = 0
	a.iconsOwned = false
}

func bridgeWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	app := globalApp
	if app != nil {
		if actMsg := activateExistingWindowMsg(); actMsg != 0 && msg == actMsg {
			app.showFromTray()
			app.logf("检测到重复启动请求，已自动显示当前主窗口")
			return 0
		}
		if app.tray != nil {
			if tbMsg := app.tray.TaskbarCreatedMsg(); tbMsg != 0 && msg == tbMsg {
				app.tray.Add()
				return 0
			}
		}
	}
	switch msg {
	case wmSize:
		if app != nil {
			app.layoutControls()
		}
		return 0
	case wmGetMinMax:
		mmi := (*minMaxInfo)(unsafe.Pointer(lParam))
		mmi.MinTrackSize.X = 760
		mmi.MinTrackSize.Y = 460
		return 0
	case wmAppUIUpdate:
		if app != nil {
			app.drainUIQueue()
		}
		return 0
	case wmAppTray:
		if app != nil {
			app.handleTrayEvent(lParam)
		}
		return 0
	case wmCommand:
		if app != nil {
			ctrlID := uint16(wParam & 0xFFFF)
			switch ctrlID {
			case ctrlConnectBtn:
				app.beginConnect(false)
			case ctrlDisconnectBtn:
				app.stopConnection()
				app.setStatus("已手动断开")
			case ctrlReauthBtn:
				app.beginConnect(true)
			case ctrlDashboardBtn:
				app.openDashboard()
			case ctrlUpdateBtn:
				app.triggerUpdateCheck(true)
			}
		}
		return 0
	case wmClose:
		// 点击右上角关闭按钮仅隐藏到系统托盘，仅允许在托盘右键菜单中彻底退出
		if app != nil {
			app.hideToTray()
		}
		return 0
	case wmQueryEndSession:
		return 1
	case wmEndSession:
		if wParam != 0 && app != nil {
			app.exitApp()
		}
		return 0
	case wmDestroy:
		if app != nil && app.tray != nil {
			app.tray.Remove()
		}
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}
