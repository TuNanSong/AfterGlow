# AfterGlow 下载与试用

[下载 v0.3.4](https://github.com/TuNanSong/AfterGlow/releases/tag/v0.3.4) · [项目首页](https://github.com/TuNanSong/AfterGlow)

## 先选一个文件

| 想做什么 | 下载文件 |
| --- | --- |
| 不安装，只想看看收信人会读到什么 | `AfterGlow-Practice.html` |
| 在 Apple 芯片的 Mac 上运行网站 | `AfterGlow-0.3.4-macOS-arm64.zip` |
| 在 Intel 芯片的 Mac 上运行网站 | `AfterGlow-0.3.4-macOS-x86_64.zip` |
| 在 Linux 服务器上运行网站 | `AfterGlow-0.3.4-linux-x86_64.tar.gz` 或 `AfterGlow-0.3.4-linux-arm64.tar.gz` |
| 让 Apple 芯片的 Mac 连接已有实例 | `AfterGlow-Companion-darwin-arm64.tar.gz` |
| 自己编译、用 Docker 部署 | 发布页底部的 Source code |

Mac 用户可以在「关于本机」查看芯片。Linux 用户可运行 `uname -m`，其中 `aarch64` 对应 arm64。

## 拆一封样信

下载单文件样信，用浏览器打开，点「拆开样信」，再试着回复暗号。这封信使用虚构内容，可以断网阅读，无需账号，也不会发邮件。

## 在本机试用网站

1. 下载系统对应的压缩包，与发布页的 `SHA256SUMS.txt` 核对后完整解压。macOS 可运行 `shasum -a 256 文件名`，Linux 可运行 `sha256sum 文件名`。
2. 在解压目录里打开终端。macOS 运行 `./Start-Demo.command`，Linux 运行 `./start-demo.sh`。macOS 下载版没有经过 Apple 公证，如系统阻止运行，推荐按照项目首页的步骤从源码构建。
3. 在浏览器访问 `http://127.0.0.1:18083/`。第一次开通时复制终端刚生成的一次性开通码。若端口被占用，可在运行命令前加 `AFTERGLOW_DEMO_PORT=18084`，并访问相应端口。
4. 使用虚构内容试写、试读、指定收件人。按 Control+C 退出。每次启动使用独立的临时数据库，演示数据可能被系统清理。演示仅监听本机，邮件进入模拟信箱。请勿用于正式托付或对外提供服务。

## 使用 Mac 伴侣

菜单栏应用适用于 Apple 芯片、macOS 13 及以上。它连接已有的 AfterGlow 服务，负责本机报平安和授权范围内的交接动作。应用版本沿用 0.3.0，服务端版本为 0.3.4。此包为本机临时签名测试版，未经过 Apple 公证。也可以在安装完整 Xcode 和 Go 后运行 `make build-macos-companion`。

两个 Mac 网站压缩包都附带 `afterglow-companion` 和 `afterglow-mcp` 命令行程序。请先对照网站的设备引导核对权限，使用虚构数据试跑，确认范围后再决定是否启用实际执行。首次试用无需开启任何清理权限。

## 正式使用

正式站点请阅读[部署步骤](https://github.com/TuNanSong/AfterGlow#快速启动)、[安全边界](https://github.com/TuNanSong/AfterGlow/blob/main/SECURITY.md)和[备份恢复说明](https://github.com/TuNanSong/AfterGlow/blob/main/docs/RELEASE-0.3.1.md)。使用独立的正式数据目录，配置自己的发信服务，保管好恢复卡、撤回卡和备份。演示启动脚本不负责生产部署。
