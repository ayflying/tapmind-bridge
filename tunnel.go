package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hashicorp/yamux"
)

var errTunnelUnauthorized = errors.New("授权令牌已失效，请重新授权")

// TunnelCallbacks 汇总反向隧道运行期间向界面同步的状态与日志回调。
type TunnelCallbacks struct {
	OnState       func(state string)
	OnLog         func(format string, args ...interface{})
	OnAuthInvalid func()
}

// TunnelRunner 维护一条持续保活的反向 WebSocket 长连接与 yamux 本地 ADB 转发循环。
type TunnelRunner struct {
	serverURL string
	token     string
	username  string
	hostname  string
	version   string
	adbTarget string
	adbBin    string
	cb        TunnelCallbacks

	mu          sync.Mutex
	activeWS    *websocket.Conn
	activeMux   *yamux.Session
	streamCount atomic.Int64
}

// NewTunnelRunner 创建反向长连接隧道运行器。
func NewTunnelRunner(cfg BridgeConfig, hostname, version string, cb TunnelCallbacks) *TunnelRunner {
	return &TunnelRunner{
		serverURL: cfg.ServerURL,
		token:     cfg.Token,
		username:  cfg.Username,
		hostname:  hostname,
		version:   version,
		adbTarget: cfg.ADBTarget,
		adbBin:    ResolveADBBin(cfg.ADBBin),
		cb:        cb,
	}
}

// Run 持续保持 WebSocket 反向长连接直到 ctx 取消或服务端返回 401 鉴权失败。
func (r *TunnelRunner) Run(ctx context.Context) {
	wsURL, err := BuildBridgeWSURL(r.serverURL, r.hostname, r.version)
	if err != nil {
		r.logf("无法构建长连接地址: %v", err)
		r.setState("连接参数错误")
		return
	}

	// 监听 ctx 取消以立即打断正在阻塞的 WS / yamux 会话
	go func() {
		<-ctx.Done()
		r.closeActive()
	}()

	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			r.setState("未连接")
			return
		}
		r.setState("正在连接服务器...")
		r.logf("正在建立 WebSocket 长连接: %s", wsURL)

		connectedAt, err := r.connectAndServeOnce(ctx, wsURL)
		if ctx.Err() != nil {
			r.setState("已断开")
			r.logf("长连接已手动断开")
			return
		}
		if errors.Is(err, errTunnelUnauthorized) {
			r.setState("授权已失效")
			r.logf("服务端拒绝接入（401）：授权令牌无效或已停用，需要重新授权")
			if r.cb.OnAuthInvalid != nil {
				r.cb.OnAuthInvalid()
			}
			return
		}

		// 若稳定连接超过 30 秒再断线，重置退避时间以便快速重连
		if !connectedAt.IsZero() && time.Since(connectedAt) > 30*time.Second {
			backoff = 2 * time.Second
		}
		r.logf("长连接中断: %v，将在 %v 后自动重连", err, backoff)
		r.setState(fmt.Sprintf("断线重连中 (%ds)...", int(backoff.Seconds())))

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			r.setState("已断开")
			return
		case <-timer.C:
		}
		backoff *= 2
		if backoff > 15*time.Second {
			backoff = 15 * time.Second
		}
	}
}

func (r *TunnelRunner) connectAndServeOnce(ctx context.Context, wsURL string) (time.Time, error) {
	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
		ReadBufferSize:   32 * 1024,
		WriteBufferSize:  32 * 1024,
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+r.token)

	ws, resp, err := dialer.DialContext(ctx, wsURL, header)
	if err != nil {
		if resp != nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				return time.Time{}, errTunnelUnauthorized
			}
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			msg := strings.TrimSpace(string(body))
			if msg != "" {
				return time.Time{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
			}
			return time.Time{}, fmt.Errorf("HTTP %d: %w", resp.StatusCode, err)
		}
		return time.Time{}, err
	}

	yamuxCfg := yamux.DefaultConfig()
	yamuxCfg.EnableKeepAlive = true
	yamuxCfg.KeepAliveInterval = 20 * time.Second
	yamuxCfg.ConnectionWriteTimeout = 15 * time.Second
	yamuxCfg.LogOutput = io.Discard

	muxSrv, err := yamux.Server(newWSNetConn(ws), yamuxCfg)
	if err != nil {
		_ = ws.Close()
		return time.Time{}, fmt.Errorf("启动多路复用隧道失败: %w", err)
	}

	r.mu.Lock()
	r.activeWS = ws
	r.activeMux = muxSrv
	r.mu.Unlock()
	defer r.closeActive()

	connectedAt := time.Now()
	label := "已连接"
	if r.username != "" {
		label = fmt.Sprintf("已连接（%s）", r.username)
	}
	r.setState(label)
	r.logf("WebSocket 反向长连接已就绪，开始转发本机 ADB (%s)", r.adbTarget)

	for {
		stream, err := muxSrv.AcceptStream()
		if err != nil {
			return connectedAt, err
		}
		go r.handleADBStream(ctx, stream)
	}
}

func (r *TunnelRunner) handleADBStream(ctx context.Context, stream net.Conn) {
	defer stream.Close()
	r.streamCount.Add(1)

	upstream, err := net.DialTimeout("tcp", r.adbTarget, 4*time.Second)
	if err != nil {
		// 本机 ADB Server 若被意外关闭，尝试拉起一次再重拨
		_ = EnsureLocalADB(ctx, r.adbBin)
		upstream, err = net.DialTimeout("tcp", r.adbTarget, 4*time.Second)
		if err != nil {
			r.logf("转发失败：无法连接本机 ADB Server(%s): %v", r.adbTarget, err)
			return
		}
	}
	defer upstream.Close()

	var wg sync.WaitGroup
	wg.Add(2)
	copyDir := func(dst io.Writer, src io.Reader, closer func()) {
		defer wg.Done()
		_, _ = io.Copy(dst, src)
		if closer != nil {
			closer()
		}
	}
	go copyDir(upstream, stream, func() {
		if tcp, ok := upstream.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
	})
	go copyDir(stream, upstream, func() { _ = stream.Close() })
	wg.Wait()
}

func (r *TunnelRunner) closeActive() {
	r.mu.Lock()
	mux := r.activeMux
	ws := r.activeWS
	r.activeMux = nil
	r.activeWS = nil
	r.mu.Unlock()
	if mux != nil {
		_ = mux.Close()
	}
	if ws != nil {
		_ = ws.Close()
	}
}

func (r *TunnelRunner) setState(state string) {
	if r.cb.OnState != nil {
		r.cb.OnState(state)
	}
}

func (r *TunnelRunner) logf(format string, args ...interface{}) {
	if r.cb.OnLog != nil {
		r.cb.OnLog(format, args...)
	}
}
