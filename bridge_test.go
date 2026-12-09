package main

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hashicorp/yamux"
)

func TestNormalizeServerAndBuildWSURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://tapmind.adesk.com/", "https://tapmind.adesk.com"},
		{"https://tapmind.adesk.com/devices", "https://tapmind.adesk.com"},
		{"wss://tapmind.adesk.com/ws/bridge", "https://tapmind.adesk.com"},
		{"192.168.1.20:8080", "http://192.168.1.20:8080"},
	}
	for _, tc := range cases {
		got, err := NormalizeServerBaseURL(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("NormalizeServerBaseURL(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}

	wsURL, err := BuildBridgeWSURL("https://tapmind.adesk.com", "MY-PC", "0.1.0")
	if err != nil {
		t.Fatalf("BuildBridgeWSURL 失败: %v", err)
	}
	if !strings.HasPrefix(wsURL, "wss://tapmind.adesk.com/ws/bridge?") || !strings.Contains(wsURL, "host=MY-PC") || !strings.Contains(wsURL, "version=0.1.0") {
		t.Fatalf("生成的 WS 地址不符合预期: %s", wsURL)
	}

	defCfg := LoadConfig(t.TempDir() + "/not-exists.json")
	if defCfg.ServerURL != "https://tapmind.mysonow.com" {
		t.Fatalf("默认服务器地址不符: got=%q want=%q", defCfg.ServerURL, "https://tapmind.mysonow.com")
	}
}

func TestParseADBDevicesOutput(t *testing.T) {
	raw := `List of devices attached
R5CR123456A            device product:o1q model:SM_G9910 device:o1q transport_id:1
77889900               unauthorized usb:1-2 transport_id:2
192.168.1.88:5555      device product:houji model:23127PN0CC device:houji transport_id:3
`
	devs := ParseADBDevicesOutput(raw)
	if len(devs) != 3 {
		t.Fatalf("期望解析出 3 台设备，实际 %d: %+v", len(devs), devs)
	}
	if devs[0].Serial != "R5CR123456A" || devs[0].Model != "SM_G9910" || devs[0].Transport != "USB" || devs[0].StateLabel() != "已授权（就绪）" {
		t.Fatalf("第 1 台设备解析异常: %+v", devs[0])
	}
	if devs[1].State != "unauthorized" || !strings.Contains(devs[1].StateLabel(), "未授权") {
		t.Fatalf("第 2 台未授权设备解析异常: %+v", devs[1])
	}
	if devs[2].Transport != "WiFi" {
		t.Fatalf("第 3 台 WiFi 设备识别异常: %+v", devs[2])
	}
}

func TestCompareSemverAndPickLatestRelease(t *testing.T) {
	if CompareSemver("0.1.0", "0.1.1") >= 0 {
		t.Fatalf("期望 0.1.0 < 0.1.1")
	}
	if CompareSemver("bridge-v0.2.0", "v0.1.9") <= 0 {
		t.Fatalf("期望 bridge-v0.2.0 > v0.1.9")
	}
	if CompareSemver("0.1.0", "v0.1.0") != 0 {
		t.Fatalf("期望 0.1.0 == v0.1.0")
	}

	items := []giteaReleaseDTO{
		{TagName: "v0.18.6", Name: "服务端发布"},
		{
			TagName: "bridge-v0.1.0",
			Assets: []struct {
				Name               string `json:"name"`
				Size               int64  `json:"size"`
				BrowserDownloadURL string `json:"browser_download_url"`
			}{{Name: "tapmind-bridge-windows-amd64.exe", Size: 5000000, BrowserDownloadURL: "https://example/v0.1.0.exe"}},
		},
		{
			TagName: "bridge-v0.2.1",
			Assets: []struct {
				Name               string `json:"name"`
				Size               int64  `json:"size"`
				BrowserDownloadURL string `json:"browser_download_url"`
			}{{Name: "tapmind-bridge-windows-amd64.exe", Size: 5200000, BrowserDownloadURL: "https://example/v0.2.1.exe"}},
		},
		{
			TagName: "bridge-v0.3.0",
			Draft:   true,
			Assets: []struct {
				Name               string `json:"name"`
				Size               int64  `json:"size"`
				BrowserDownloadURL string `json:"browser_download_url"`
			}{{Name: "tapmind-bridge-windows-amd64.exe", Size: 5300000, BrowserDownloadURL: "https://example/v0.3.0.exe"}},
		},
	}
	best := pickLatestBridgeRelease(items, "")
	if best == nil || best.Version != "0.2.1" || best.DownloadURL != "https://example/v0.2.1.exe" {
		t.Fatalf("筛选最新正式版本异常: %+v", best)
	}

	sum := ParseChecksumForAsset("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef  tapmind-bridge-windows-amd64.exe\n", "tapmind-bridge-windows-amd64.exe")
	if len(sum) != 64 {
		t.Fatalf("校验和解析失败: %q", sum)
	}
}

func TestTunnelRunnerForwardsADBAndHandlesUnauthorized(t *testing.T) {
	// 1. 模拟本机 ADB Server
	mockADB, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("启动模拟 ADB 失败: %v", err)
	}
	defer mockADB.Close()
	go func() {
		for {
			c, err := mockADB.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 256)
				n, err := conn.Read(buf)
				if err != nil {
					return
				}
				_, _ = conn.Write([]byte("ADB:" + string(buf[:n])))
			}(c)
		}
	}()

	// 2. 模拟 TapMind 服务端 /ws/bridge：验证 Bearer Token 并在连入后发起一条 yamux 流
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	gotReply := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer valid-tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		cfg := yamux.DefaultConfig()
		cfg.LogOutput = io.Discard
		muxCli, err := yamux.Client(newWSNetConn(ws), cfg)
		if err != nil {
			return
		}
		defer muxCli.Close()
		stream, err := muxCli.OpenStream()
		if err != nil {
			return
		}
		defer stream.Close()
		_, _ = stream.Write([]byte("host:version"))
		reply, _ := io.ReadAll(stream)
		gotReply <- string(reply)
		<-r.Context().Done()
	}))
	defer srv.Close()

	// 3. 验证有效 Token 能跑通反向转发
	ctx, cancel := context.WithCancel(context.Background())
	runner := NewTunnelRunner(BridgeConfig{
		ServerURL: srv.URL,
		Token:     "valid-tok",
		Username:  "安酱",
		ADBTarget: mockADB.Addr().String(),
	}, "TEST-PC", "0.1.0", TunnelCallbacks{})
	go runner.Run(ctx)

	select {
	case reply := <-gotReply:
		if reply != "ADB:host:version" {
			t.Fatalf("反向隧道转发回显异常: %q", reply)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("等待反向隧道转发超时")
	}
	cancel()

	// 4. 验证无效 Token 收到 401 后立即触发 OnAuthInvalid 而不是死循环重连
	var authInvalid atomic.Bool
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	runner2 := NewTunnelRunner(BridgeConfig{
		ServerURL: srv.URL,
		Token:     "bad-tok",
		ADBTarget: mockADB.Addr().String(),
	}, "TEST-PC", "0.1.0", TunnelCallbacks{
		OnAuthInvalid: func() { authInvalid.Store(true) },
	})
	runner2.Run(ctx2)
	if !authInvalid.Load() {
		t.Fatalf("无效令牌未触发 OnAuthInvalid 回调")
	}
}

func TestCleanupTempFilesInDir(t *testing.T) {
	dir := t.TempDir()
	shouldDelete := []string{
		"tapmind-bridge-windows-amd64.exe.old",
		"tapmind-bridge-windows-amd64.exe.download.tmp",
		"tapmind-bridge.json.tmp",
		"tapmind-bridge-capture-1.png",
		"tapmind-bridge-frame.jpg",
	}
	shouldKeep := []string{
		"tapmind-bridge.json",
		"tapmind-bridge-windows-amd64.exe",
		"user-photo.png",
	}
	for _, name := range append(shouldDelete, shouldKeep...) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatalf("创建测试文件失败: %v", err)
		}
	}

	cleanupTempFilesInDir(dir)

	for _, name := range shouldDelete {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("临时文件未被清理: %s", name)
		}
	}
	for _, name := range shouldKeep {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("应保留的文件被误删: %s", name)
		}
	}
}

func TestRenderAuthHTMLButtonsAndEscape(t *testing.T) {
	page := renderAuthHTML("TapMind Bridge 授权成功", "已为账号「安阳」完成授权", "https://tapmind.mysonow.com/", true)
	for _, want := range []string{
		`href="https://tapmind.mysonow.com/"`,
		`>进入首页</a>`,
		`onclick="tryClose()"`,
		`>关闭页面</button>`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("授权成功页缺少关键元素 %q", want)
		}
	}
}

func TestCheckLatestReleasePrefersServerAndSurfacesReason(t *testing.T) {
	giteaMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer giteaMock.Close()

	// 1. 未连接授权时访问私有 Gitea 404 应提示先点击连接授权
	_, err := CheckLatestRelease(context.Background(), BridgeConfig{
		ServerURL:    "https://tapmind.mysonow.com",
		GiteaBaseURL: giteaMock.URL,
		GiteaRepo:    "esm/tapmind",
	})
	if err == nil || !strings.Contains(err.Error(), "请先点击「连接」") {
		t.Fatalf("未授权 404 提示不明确: %v", err)
	}

	// 2. 已授权时应优先走服务端代理并透传服务端真实报错
	srvMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"code":502,"message":"私有仓库需配置 TAPMIND_GITEA_TOKEN"}`))
	}))
	defer srvMock.Close()
	_, err = CheckLatestRelease(context.Background(), BridgeConfig{
		ServerURL:    srvMock.URL,
		Token:        "tok123",
		GiteaBaseURL: giteaMock.URL,
		GiteaRepo:    "esm/tapmind",
	})
	if err == nil || !strings.Contains(err.Error(), "TAPMIND_GITEA_TOKEN") {
		t.Fatalf("服务端真实报错未透传: %v", err)
	}
}

func TestGitHubReleaseMigrationAndTagParsing(t *testing.T) {
	cfg := BridgeConfig{
		GiteaBaseURL: "https://gitea.adesk.com",
		GiteaRepo:    "esm/tapmind",
	}
	cfg.Normalize()
	if cfg.GiteaBaseURL != "https://github.com" || cfg.GiteaRepo != "ayflying/tapmind-bridge" {
		t.Fatalf("历史私有 Gitea 配置未自动迁移到 GitHub 公开库: %s / %s", cfg.GiteaBaseURL, cfg.GiteaRepo)
	}

	apiURL, isGH := buildReleasesAPIURL("https://github.com", "ayflying/tapmind-bridge")
	if !isGH || apiURL != "https://api.github.com/repos/ayflying/tapmind-bridge/releases?per_page=20" {
		t.Fatalf("GitHub Releases API 构造错误: isGH=%v url=%s", isGH, apiURL)
	}

	if v, ok := extractBridgeReleaseVersion("v0.1.4"); !ok || v != "0.1.4" {
		t.Fatalf("解析 v0.1.4 失败: ok=%v v=%s", ok, v)
	}
	if v, ok := extractBridgeReleaseVersion("bridge-v0.1.4"); !ok || v != "0.1.4" {
		t.Fatalf("解析 bridge-v0.1.4 失败: ok=%v v=%s", ok, v)
	}
}

func TestPickZipAssetAndExtractExe(t *testing.T) {
	items := []giteaReleaseDTO{
		{
			TagName: "v0.1.5",
			Name:    "TapMind Bridge v0.1.5",
			Assets: []struct {
				Name               string `json:"name"`
				Size               int64  `json:"size"`
				BrowserDownloadURL string `json:"browser_download_url"`
			}{
				{Name: "tapmind-bridge-windows-amd64.exe", Size: 7500000, BrowserDownloadURL: "https://example.com/app.exe"},
				{Name: "tapmind-bridge-windows-amd64.zip", Size: 2900000, BrowserDownloadURL: "https://example.com/app.zip"},
			},
		},
	}
	rel := pickLatestBridgeRelease(items, "")
	if rel == nil || rel.AssetName != "tapmind-bridge-windows-amd64.zip" {
		t.Fatalf("应优先选择 zip 压缩包资产，实际=%+v", rel)
	}

	dir := t.TempDir()
	zipPath := filepath.Join(dir, "pkg.zip")
	payload := bytes.Repeat([]byte("MZ-TAPMIND-BRIDGE"), 10000) // ~170KB > 100KB 下限
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fw, err := zw.Create("tapmind-bridge-windows-amd64.exe")
	if err != nil {
		t.Fatalf("创建 zip 条目失败: %v", err)
	}
	if _, err := fw.Write(payload); err != nil {
		t.Fatalf("写入 zip 条目失败: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("关闭 zip 失败: %v", err)
	}
	if err := os.WriteFile(zipPath, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("落盘测试 zip 失败: %v", err)
	}

	destExe := filepath.Join(dir, "out.exe")
	if err := extractBridgeExeFromZip(zipPath, destExe); err != nil {
		t.Fatalf("extractBridgeExeFromZip 失败: %v", err)
	}
	got, err := os.ReadFile(destExe)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("解压出的 exe 内容不匹配: err=%v len=%d", err, len(got))
	}
}

func TestParseMDNSServicesOutputAndWifiKeepaliveScanner(t *testing.T) {
	raw := `List of discovered mdns services
adb-R96T7004P2W-KrZVJY	_adb-tls-connect._tcp	192.168.50.159:37961
adb-DROP999-abc	_adb-tls-connect._tcp	192.168.50.188:41200
adb-PAIR-xyz	_adb-tls-pairing._tcp	192.168.50.199:37111
`
	svcs := ParseMDNSServicesOutput(raw)
	if len(svcs) != 3 {
		t.Fatalf("期望解析出 3 条 mDNS 服务，实际 %d: %+v", len(svcs), svcs)
	}
	if svcs[0].Kind != "connect" || svcs[0].Instance != "adb-R96T7004P2W-KrZVJY" || svcs[0].Address != "192.168.50.159:37961" {
		t.Fatalf("第 1 条 mDNS 解析异常: %+v", svcs[0])
	}
	if svcs[2].Kind != "pairing" {
		t.Fatalf("第 3 条应为 pairing: %+v", svcs[2])
	}

	scanner := NewWifiKeepaliveScanner()
	now := time.Now()
	// 场景 1：R96T 已在线、DROP999 尚未连上、192.168.50.231:5555 offline、192.168.50.240:5555 unauthorized
	devs := []ADBDevice{
		{Serial: "adb-R96T7004P2W-KrZVJY._adb-tls-connect._tcp", State: "device", Transport: "WiFi"},
		{Serial: "192.168.50.231:5555", State: "offline", Transport: "WiFi"},
		{Serial: "192.168.50.240:5555", State: "unauthorized", Transport: "WiFi"},
	}
	plan := scanner.PlanReconnects(now, devs, svcs)
	if len(plan) != 2 {
		t.Fatalf("期望规划 2 个待重连目标（跳过已在线与未授权），实际 %d: %+v", len(plan), plan)
	}
	if plan[0].Address != "192.168.50.188:41200" || plan[0].Reason != "mdns" {
		t.Fatalf("第 1 个目标应为 mDNS 发现的 DROP999，实际: %+v", plan[0])
	}
	if plan[1].Address != "192.168.50.231:5555" || plan[1].Reason != "offline" {
		t.Fatalf("第 2 个目标应为 offline 的固定端口设备，实际: %+v", plan[1])
	}

	// 场景 2：记录 DROP999 连接失败（如同事未配对设备），冷却期内不应再次尝试
	scanner.RecordAttempt(plan[0].Key, false, now)
	scanner.RecordAttempt(plan[1].Key, true, now)
	plan2 := scanner.PlanReconnects(now.Add(10*time.Second), devs, svcs)
	if len(plan2) != 0 {
		t.Fatalf("冷却期内不应重复尝试，实际: %+v", plan2)
	}

	// 场景 3：30 秒后成功冷却已过（25s），offline 固定端口可重试；失败冷却（5m）未过，DROP999 仍被跳过
	plan3 := scanner.PlanReconnects(now.Add(30*time.Second), devs, svcs)
	if len(plan3) != 1 || plan3[0].Address != "192.168.50.231:5555" {
		t.Fatalf("期望仅重试固定端口设备，实际: %+v", plan3)
	}
}
