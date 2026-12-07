# TapMind Bridge

TapMind Windows USB 桥接客户端（公开下载与自动更新仓库，由 GitHub Actions 自动编译并压缩发布）。

## 主要功能
- Windows 原生可视化界面：展示本机已插入的 USB 手机与实时执行日志，内嵌多尺寸应用图标与系统托盘常驻。
- 反向 WebSocket 长连接隧道：客户端主动连接 TapMind 服务端（默认 `https://tapmind.mysonow.com`），免公网 IP，点击「连接」即可自动通过浏览器完成账号授权。
- 一键打开仪表盘：顶部按钮与托盘右键菜单均支持一键在浏览器打开 TapMind 工作台首页。
- ZIP 压缩包发布与自动更新：由 GitHub Actions 编译并最高级压缩为 `tapmind-bridge-windows-amd64.zip` 发布，客户端自动下载、校验 SHA256、解压并原地替换重启。

## 下载使用
前往 [Releases 页面](https://github.com/ayflying/tapmind-bridge/releases) 下载最新版 `tapmind-bridge-windows-amd64.zip`，解压后直接运行 `tapmind-bridge-windows-amd64.exe` 即可。
