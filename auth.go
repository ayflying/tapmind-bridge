package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// AuthResult 保存浏览器自动授权回调返回的专属桥接令牌与账号名称。
type AuthResult struct {
	Token    string
	Username string
}

// AuthorizeViaBrowser 在本机随机端口启动一次性回调服务，并打开系统默认浏览器访问 TapMind 授权页完成自动授权。
func AuthorizeViaBrowser(ctx context.Context, serverBase, hostname, clientVer string, logf func(string, ...interface{})) (AuthResult, error) {
	base, err := NormalizeServerBaseURL(serverBase)
	if err != nil || base == "" {
		if err != nil {
			return AuthResult{}, err
		}
		return AuthResult{}, fmt.Errorf("请先填写 TapMind 服务器地址")
	}

	stateBuf := make([]byte, 16)
	if _, err := rand.Read(stateBuf); err != nil {
		return AuthResult{}, fmt.Errorf("生成授权校验码失败: %w", err)
	}
	expectedState := hex.EncodeToString(stateBuf)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return AuthResult{}, fmt.Errorf("启动本地授权回调端口失败: %w", err)
	}
	defer ln.Close()

	callbackURL := fmt.Sprintf("http://%s/callback", ln.Addr().String())
	authURL, err := url.Parse(base + "/bridge/authorize")
	if err != nil {
		return AuthResult{}, err
	}
	q := authURL.Query()
	q.Set("callback", callbackURL)
	q.Set("state", expectedState)
	if strings.TrimSpace(hostname) != "" {
		q.Set("host", strings.TrimSpace(hostname))
	}
	if strings.TrimSpace(clientVer) != "" {
		q.Set("ver", strings.TrimSpace(clientVer))
	}
	authURL.RawQuery = q.Encode()

	resultCh := make(chan AuthResult, 1)
	var once sync.Once

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		gotState := strings.TrimSpace(r.URL.Query().Get("state"))
		token := strings.TrimSpace(r.URL.Query().Get("token"))
		user := strings.TrimSpace(r.URL.Query().Get("user"))
		if gotState != expectedState || token == "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(renderAuthHTML("授权校验失败", "回调参数无效或已过期，请回到 TapMind Bridge 重新点击连接。", base+"/", false)))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		display := user
		if display == "" {
			display = "当前账号"
		}
		_, _ = w.Write([]byte(renderAuthHTML("TapMind Bridge 授权成功", "已为账号「"+display+"」完成自动授权并建立长连接，现在可以进入首页或关闭此浏览器标签页。", base+"/", true)))
		once.Do(func() {
			resultCh <- AuthResult{Token: token, Username: user}
		})
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	if logf != nil {
		logf("正在打开浏览器进行自动授权: %s", base+"/bridge/authorize")
	}
	if err := openSystemBrowser(authURL.String()); err != nil {
		if logf != nil {
			logf("自动打开浏览器失败: %v", err)
		}
		return AuthResult{}, err
	}

	timer := time.NewTimer(3 * time.Minute)
	defer timer.Stop()

	select {
	case res := <-resultCh:
		return res, nil
	case <-timer.C:
		return AuthResult{}, fmt.Errorf("等待浏览器授权超时（3 分钟），请重试")
	case <-ctx.Done():
		return AuthResult{}, fmt.Errorf("已取消浏览器授权")
	}
}

func renderAuthHTML(title, desc, homeURL string, success bool) string {
	safeTitle := html.EscapeString(title)
	safeDesc := html.EscapeString(desc)
	safeHome := html.EscapeString(strings.TrimSpace(homeURL))
	titleColor := "#4ade80"
	if !success {
		titleColor = "#f87171"
	}
	homeBtn := ""
	if safeHome != "" {
		homeBtn = fmt.Sprintf(`<a class="btn primary" href="%s">进入首页</a>`, safeHome)
	}
	return fmt.Sprintf(`<!doctype html>
<html lang="zh-CN">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title>
<style>
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;padding:20px;background:#0f172a;color:#e2e8f0;font-family:"Microsoft YaHei UI",system-ui,sans-serif;}
.box{width:100%%;max-width:440px;padding:28px 32px;border-radius:14px;background:#1e293b;border:1px solid rgba(148,163,184,.25);box-shadow:0 18px 40px rgba(0,0,0,.28);text-align:center;}
h2{margin:0 0 12px;font-size:20px;color:%s;}
p{margin:0;font-size:14px;line-height:1.65;color:#cbd5e1;}
.actions{margin-top:22px;display:flex;gap:12px;justify-content:center;flex-wrap:wrap;}
.btn{display:inline-flex;align-items:center;justify-content:center;min-width:116px;padding:9px 18px;border-radius:8px;border:1px solid rgba(148,163,184,.35);background:transparent;color:#e2e8f0;font-size:14px;text-decoration:none;cursor:pointer;transition:background .15s,border-color .15s;}
.btn:hover{background:rgba(148,163,184,.14);border-color:rgba(148,163,184,.55);}
.btn.primary{background:#2563eb;border-color:#2563eb;color:#fff;}
.btn.primary:hover{background:#1d4ed8;border-color:#1d4ed8;}
.hint{margin-top:14px;font-size:12px;color:#94a3b8;display:none;}
</style></head>
<body><div class="box">
<h2>%s</h2>
<p>%s</p>
<div class="actions">%s<button class="btn" type="button" onclick="tryClose()">关闭页面</button></div>
<p id="close-hint" class="hint">浏览器限制脚本自动关闭标签页，请按 Ctrl+W 或直接点击标签页 × 关闭。</p>
</div>
<script>
function tryClose(){
  window.open('','_self');
  window.close();
  setTimeout(function(){
    var el=document.getElementById('close-hint');
    if(el){el.style.display='block';}
  },200);
}
</script>
</body></html>`, safeTitle, titleColor, safeTitle, safeDesc, homeBtn)
}
