<p align="center">
  <img src="docs/images/logo.svg" width="120" height="120" alt="Calabi">
</p>

<h1 align="center">Calabi</h1>

<p align="center">
  <img alt="Go" src="https://img.shields.io/badge/Go-1.25+-00ADD8?style=flat-square&logo=go&logoColor=white">
  <img alt="WireGuard" src="https://img.shields.io/badge/WireGuard-mesh-88171A?style=flat-square&logo=wireguard&logoColor=white">
  <img alt="Platforms" src="https://img.shields.io/badge/Linux%20%C2%B7%20macOS%20%C2%B7%20Windows-amd64%20%C2%B7%20arm64%20%C2%B7%20armv7-4c8bf5?style=flat-square">
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/License-Apache%202.0-3da639?style=flat-square"></a>
  <a href="https://github.com/calabinet/calabi/releases"><img alt="Release" src="https://img.shields.io/github/v/release/calabinet/calabi?style=flat-square&color=22d3ee&label=release"></a>
</p>

<p align="center">
  <a href="#发布产物以及怎么自己验证它"><img alt="可复现构建"
     src="https://img.shields.io/badge/%E5%8F%AF%E5%A4%8D%E7%8E%B0%E6%9E%84%E5%BB%BA-%E6%AF%8F%E4%B8%AA%E7%89%88%E6%9C%AC%E9%83%BD%E8%83%BD%E8%87%AA%E5%B7%B1%E9%87%8D%E7%BC%96%E4%B8%80%E9%81%8D-22d3ee?style=for-the-badge&labelColor=0e1630"></a>
</p>

<p align="center"><b>自托管的开发联调端点与私有 WireGuard 组网</b></p>

<p align="center">
  <a href="README.md">English</a> | 中文
</p>

---

## Calabi 是什么？

Calabi 做两件事，都跑在你自己的服务器上：

- **端点**——给正在开发的服务一个 HTTPS（或 TCP/UDP）地址，用来接 webhook、调 OAuth
  回调、给人看预览和演示。把 `calabi-edge` 放在你自己的一台主机上，`calabi`
  客户端向它发起**一条**出站 TLS + yamux 连接，边缘节点把请求顺着这条连接转回你
  笔记本上的服务。**拿到地址的人都能调用它**，除非你加了访问控制。
- **组网（Mesh）**——把你自己的机器连成一张私有 WireGuard 网络，每台拿一个稳定的
  `100.64.0.0/10` 地址。设备之间能直连就直连，连不上时走你自己跑的中继。
  **只有你的机器能访问。**

```
  ENDPOINTS — 请求送到本地服务        MESH — 机器之间私下互访

  callers                                      laptop ─────────────┐
     │                                            │  direct (UDP)  │
     ▼                                            │  when it can   │
 ┌──────────────┐                                 ▼                │
 │  calabi-edge │  your edge host              ┌────────┐          │
 └──────┬───────┘                              │ no path│          │
        │ TLS + yamux                          └────────┘          ▼
        │ (client dialed OUT)                      │            server
        ▼                                          ▼         (another network)
 ┌──────────────┐                          ┌───────────────┐
 │    calabi    │ ──► 127.0.0.1:8080       │  calabi-edge  │  relay: ciphertext
 └──────────────┘                          │  role: mesh   │  only, never decrypts
   your laptop                             └───────────────┘

              calabi-coord — 每台设备的身份
```

- 左边：`calabi-edge` 接收发往端点地址的请求，`calabi` 从你的机器拨出一条
  TLS + yamux 连接，请求顺着它回到 `127.0.0.1:8080`。
- 右边：两台设备能直连就直连（UDP）；连不上就走 `role: mesh` 的
  `calabi-edge` 中继——它只转密文，永远不解密。
- `calabi-coord` 是每台设备的身份：谁入了网、边缘节点在哪、每台设备的组网地址、谁可以访问谁。

两种模式都不需要在你的机器上开任何入站端口：连接都是客户端拨出去的。

`calabi-coord` 和 `calabi-edge` 合起来就是你的服务器。设备用邀请入网一次，从此端点和组网都能用；
组网可以在某台设备上关掉，它的端点照常运行。

### 这个仓库里有什么

数据面：`calabi` 客户端、`calabi-edge` 数据节点、`calabi-coord` 协调器，以及可选的 `calabi-manager` 网页管理台。
在自己的机器上跑端点和组网所需要的东西，这里都有。自建时不需要账号，也不连我们的任何服务。

<p align="center">
  <img src="docs/images/manager-mesh.zh-CN.png" width="800" alt="Calabi Manager — 组网管理页面">
  <br>
  <sub><code>calabi-manager</code> —— 自建服务器的可选网页管理台：一屏查看组网概览，管理设备、子网与服务审批、端点和邀请。</sub>
</p>

桌面版、Android 与 OpenWrt 客户端分别在 [calabi-desktop](https://github.com/calabinet/calabi-desktop)、[calabi-android](https://github.com/calabinet/calabi-android) 和 [calabi-openwrt](https://github.com/calabinet/calabi-openwrt) 维护，各自使用独立版本和 Release。

---

## 核心组件

| 组件 | 是什么 | 跑在哪 |
|---|---|---|
| `calabi` | 客户端——开端点、加入组网、提供本地 Web 控制台 | 你的笔记本、服务器、树莓派 |
| `calabi-edge` | 数据面。`role: tunnel` 接收发往端点的请求；`role: mesh` 是组网中继 + STUN 探测；`role: both` 两者都做 | 你的设备和调用方都能连到的主机 |
| `calabi-coord` | 协调器——每台设备的身份：邀请、设备登记、地址分配；告诉设备边缘节点在哪、签发边缘节点认的凭证 | 一台你的设备能连到的主机 |
| `calabi-manager` | 可选浏览器管理台，管理设备、路由审批、服务、端点和邀请 | 与协调器部署在同一主机 |

四个程序都是纯 Go、`CGO_ENABLED=0`、无运行时依赖。`calabi-coord` 和 `calabi-edge` 合起来是你的
服务器，客户端跑在每台设备上。

---

## 你的服务器

- **邀请**——`calabi-coord invite`（或在 `calabi-manager` 的「邀请」页）生成一条 `calabi://join` 链接、一个二维码，以及等价的
  `calabi join` 命令行。默认一份邀请放进一台设备，24 小时内有效。
- **入网就是登录**——协调器告诉设备边缘节点在哪，并签发边缘节点放它进来所认的凭证。
  凭证有效期一小时，设备自己续。
- **设备**——可通过 `calabi-coord device list | approve | disable | enable | delete` 或 `calabi-manager` 管理设备。
  停用或删除的设备，协调器立刻拒绝；边缘节点在它的凭证到期时拒绝，最长一小时。
- **端点和流量集中在一处**——每个入网的守护进程把自己的端点报给协调器；协调器有数据库时
  按小时记下它们的流量，保留 92 天。手机、本地控制台和 `calabi-manager` 都能查看。

## 网页管理台（`calabi-manager`）

`calabi-manager` 是与 `calabi-coord` 配套的可选单二进制网页管理台，可在浏览器中完成自建服务器的日常运维：

- **组网概览与运行状态**——一屏查看在线设备、已批准子网、已确认服务及可达性状态、待审批提醒，以及端点运行概况和本月流量。
- **设备管理**——审批新入网设备、重命名、编辑 `tag:*` 标签、单独停用或恢复组网连接、停用/恢复或删除整台设备，以及审核出口设备授权。
- **子网与主机替身审批**——配合 `CALABI_COORD_SELFHOST_ROUTE_POLICY=managed`，逐条批准或撤销设备声明的局域网子网路由；当多地局域网网段冲突时，可按单台主机审批固定替身地址（`/32`）。
- **组网服务管理**——确认或取消确认设备声明的内部服务并查看可达性探测结果，也可由管理员直接添加和删除服务记录。
- **端点管理与权限控制**——查看全网设备上报的端点列表与近 30 天流量、清理离线残留记录，支持全局开关、单设备最大端点数限制，以及按设备禁止或恢复端点发布。
- **邀请与二维码**——在网页端生成一次性、限次或可复用的入网邀请（可设有效期和预设标签），一键复制加入链接或命令、移动端扫码入网，并可随时撤销。
- **审批策略与账号安全**——持久化配置「新设备入网需审批」「自动批准普通子网路由」和替身地址池预算；支持在网页内修改管理员密码及注销其他浏览器会话。

## 端点

- **HTTP / HTTPS / TCP / UDP**——Web 应用和 API、webhook 接收端、数据库或消息队列，任何跑在
  TCP/UDP 上的东西。
- **单条多路复用连接**——每个客户端只保持一条出站 TLS + yamux 会话，你这边
  不用开任何端口。
- **自定义域名 + HTTPS**——把 DNS 指到你的边缘节点，就能把端点绑到
  `app.example.com`；HTTPS 也可以由边缘终止。
- **按端点的访问控制**——任意端点都能配 IP 黑白名单；HTTP 端点还支持 HTTP Basic
  认证、OAuth（Google / GitHub）、请求头注入与删除、限速。Basic 认证的密码在
  本地就用 bcrypt 哈希过，明文不会离开你的机器。
- **一个守护进程**——一台设备的所有端点在一个进程里、断线自动重连，可以在控制台里建，
  也可以从 YAML 文件读，还能装成开机自启的系统服务（Windows 服务 / systemd / launchd）。

## 组网

- **WireGuard**——每台设备自己生成密钥。`calabi-coord` 拿不到私钥，也看不到你的流量。
- **能直连就直连**——设备找到彼此的地址后直接连接；连不上时，流量走中继。
- **中继是你自己的**——`calabi-edge` 配 `role: mesh`（或 `both`，`deploy/server` 就是这么跑的）。
  它在设备之间转发加密后的包，没有任何能解密的代码。中继可以只跑一台，也可以在多个地区各跑一台。
- **稳定地址**——每台设备拿到一个 `100.64.0.0/10` 地址，换网络也不变，
  各平台都可用。
- **每台设备一个开关**——`calabi mesh down`（或在控制台里）让设备退出组网，端点照常运行；
  `calabi mesh up` 再加回来。
- **自建组网访问**——已入网设备默认全互通，路由发布可由管理员单独审批；组网 ACL 和连接审计为平台版能力。
- **子网路由与出口设备**——把某台设备背后的局域网共享给整个组网，或者让一台设备的流量经你自己网络里的一台机器出去，留在你管的网络后面。
  Linux 设备可以共享子网、当出口设备，转发自动配好；各平台的设备都能使用它们。
- **按天区分直连与中继**——本地控制台把组网流量分成「直连」和「中继」两条统计，
  你能直接看到到底有多少流量真的需要中继。

### 文件传送与远程访问

- **组网设备之间传文件**。从「组网 → 文件传送」发起。接收设备开启文件接收，并确认传送请求。
- **协助组网内的其他用户**。从设备菜单选择「协助对方」。Windows 被协助方先同意查看屏幕，再按需单独授权键鼠控制。
- **远程登录自己的 Windows 桌面**。从设备菜单选择「远程登录」。Windows 和 macOS 桌面客户端支持在 RDP 会话中双向复制文件。
- **打开 Linux SSH 终端**。从同一个设备菜单登录，在会话的「文件」面板中通过 SFTP 管理文件。

操作步骤、平台要求以及自建和 calabi.net 组网的适用范围见[文件传送与远程访问指南](docs/mesh-file-and-remote-access.zh-CN.md)。

## 本地控制台

守护进程运行时会在 **`http://127.0.0.1:7400`** 提供一个 Web 控制台：端点列表和
实时流量、请求检查器（可一键重放）、组网对端及其当前传输路径、日志，以及直接在
浏览器里新建 / 编辑 / 删除端点。它只通过 loopback 和本地守护进程通信。机器连你自己的
服务器也在这里：粘贴邀请即可，不用手写配置文件。入网后，它还显示你服务器上的所有端点和本月流量。
界面支持 10 种语言。

---

## Calabi 仓库导航

<!-- &#8288; 防止 GitHub 渲染表格时把短列折成一字一行。 -->
| 仓&#8288;库 | 提&#8288;供&#8288;内&#8288;容 |
|---|---|
| **[calabi](https://github.com/calabinet/calabi)** | 核心 CLI/守护进程（`calabi`）、边缘节点（`calabi-edge`）、协调器（`calabi-coord`）、自建管理台（`calabi-manager`）与本地 Web 控制台（本仓） |
| **[calabi-desktop](https://github.com/calabinet/calabi-desktop)** | Windows 与 macOS 原生桌面客户端（系统托盘、系统服务、RDP、SSH/SFTP、文件传送） |
| **[calabi-android](https://github.com/calabinet/calabi-android)** | Android 原生客户端（组网、文件传送、移动端 RDP 远程桌面） |
| **[calabi-openwrt](https://github.com/calabinet/calabi-openwrt)** | OpenWrt 软件包与 LuCI 管理界面（组网、子网路由、本地服务接入） |

各客户端仓库独立发版，并将共享核心锁定到完整的公开提交；核心的移动接口仍在本仓维护。

### [Calabi Desktop](https://github.com/calabinet/calabi-desktop)

Windows（x64）与 macOS（Universal）原生桌面客户端。支持将守护进程安装为开机自启系统服务与系统托盘、内置本地 Web 控制台，并提供原生 Windows RDP 远程桌面、Linux SSH/SFTP 终端与组网文件传送。

<p align="center">
  <a href="https://github.com/calabinet/calabi-desktop"><img src="https://raw.githubusercontent.com/calabinet/calabi-desktop/main/apps/client-desktop/docs/images/self-hosted-mesh-dark.png" width="760" alt="Calabi Desktop 深色主题自建组网界面（含远程访问入口）"></a>
  <br>
  <sub>Calabi Desktop —— 深色主题下的自建组网界面与远程访问入口。</sub>
</p>

### [Calabi for Android](https://github.com/calabinet/calabi-android)

Android 8.0+（`arm64-v8a`）原生客户端，不依赖 Google Play 服务。支持应用内扫描邀请二维码入网、WireGuard 私有组网、子网路由与出口设备切换、组网文件传送，以及原生移动端 Windows RDP 远程桌面。

<p align="center">
  <a href="https://github.com/calabinet/calabi-android"><img src="https://raw.githubusercontent.com/calabinet/calabi-android/main/apps/client-android/docs/images/android-showcase.png" width="760" alt="Calabi for Android 界面一览：WireGuard 组网设备、原生移动端 RDP 与组网文件传送"></a>
  <br>
  <sub>Calabi for Android —— WireGuard 组网设备列表、原生移动端 RDP 与组网文件传送界面。</sub>
</p>

### [Calabi for OpenWrt](https://github.com/calabinet/calabi-openwrt)

面向 OpenWrt 23.05、24.10 与 25.12（`x86_64`）路由器的软件包（`calabi` 与 `luci-app-calabi`），集成 `procd` 服务与 `fw4` 防火墙规则。可在 LuCI 界面中直接配置组网、通告局域网子网路由、接入本地服务与执行按需网络诊断。

<p align="center">
  <a href="https://github.com/calabinet/calabi-openwrt"><img src="https://raw.githubusercontent.com/calabinet/calabi-openwrt/main/docs/images/openwrt-argon-overview.png" width="760" alt="OpenWrt Argon 主题下的 Calabi LuCI 概览页"></a>
  <br>
  <sub>Calabi for OpenWrt —— OpenWrt Argon 主题下的原生 LuCI 概览页。</sub>
</p>

---

## 编译

需要 Go 1.25+。

```bash
make build          # → bin/calabi, bin/calabi-edge, bin/calabi-coord, bin/calabi-manager
```

Linux/macOS 也可以直接编：

```bash
( cd apps/client       && go build -o calabi       ./cmd/calabi )
( cd apps/calabi-edge  && go build -o calabi-edge  ./cmd/calabi-edge )
( cd apps/calabi-coord && go build -o calabi-coord ./cmd/calabi-coord )
( cd apps/calabi-manager && go build -o calabi-manager ./cmd/calabi-manager )
```

`make build` 在 Windows 上会自动加 `.exe`。交叉编译：
`GOOS=windows GOARCH=amd64 go build -o bin/calabi-edge.exe ./apps/calabi-edge/cmd/calabi-edge`。

Windows 上在仓库根目录使用 PowerShell 7 的构建保护入口：

```powershell
pwsh -NoProfile -File scripts/dev/build.ps1 go build -o bin/calabi.exe ./apps/client/cmd/calabi
pwsh -NoProfile -File scripts/dev/build.ps1 go build -o bin/calabi-edge.exe ./apps/calabi-edge/cmd/calabi-edge
pwsh -NoProfile -File scripts/dev/build.ps1 go build -o bin/calabi-coord.exe ./apps/calabi-coord/cmd/calabi-coord
pwsh -NoProfile -File scripts/dev/build.ps1 go build -o bin/calabi-manager.exe ./apps/calabi-manager/cmd/calabi-manager
```

每个版本提供四个程序的现成二进制，各 7 个平台（`calabi-manager` 从 2.13.0 起），也各有
Docker 镜像：`calabinet/calabi`、`calabinet/calabi-edge`、`calabinet/calabi-coord`、`calabinet/calabi-manager`。它们都从这个仓库
编译，见[下文](#发布产物以及怎么自己验证它)。

---

## 五分钟上手 —— 你自己的服务器

`calabi-coord` 和 `calabi-edge` 合起来就是你的服务器。在一台有外部 IP、装了 Docker Compose（或 `podman compose`）的 Linux 机器上，
[`deploy/server`](deploy/server) 用一份 `.env` 把两者一起跑起来：

```bash
cd deploy/server
cp .env.example .env     # 填 CALABI_PUBLIC_HOST、CALABI_ADMIN_TOKEN；要 HTTP 端点再填 CALABI_TUNNEL_DOMAIN
docker compose up -d

# 给每台设备一份邀请：一条 calabi://join 链接和一个二维码
docker compose exec coord calabi-coord invite --note laptop
```

开放 7012 和 7443（设备）、80 和 443（HTTP 端点）、20000–20999 tcp/udp（TCP、UDP 端点）、3340 和 3478/udp（组网中继）。

然后在每台设备上——Android App 则扫二维码：

```bash
calabi join "calabi://join?…"    # 入网就是登录：端点和组网现在都能用了
calabi http 8080                 # → https://u000001.<你的 CALABI_TUNNEL_DOMAIN>
ping 100.64.0.2                  # 另一台设备，走 WireGuard
```

入网后，客户端的守护进程就在运行。在它的控制台 `http://127.0.0.1:7400` 里可以新建端点、开关组网；组网关着时端点照常。
不用抄 token，也不用确认边缘节点的证书：两者都由协调器提供。

如需启用 `calabi-manager` 网页管理台，在 `.env` 中加入 `COMPOSE_PROFILES=manager` 和 `CALABI_COORD_SELFHOST_ROUTE_POLICY=managed`，然后初始化管理员密码：

```bash
docker compose up -d
docker compose exec manager calabi-manager init-admin
```

`calabi-manager` 默认监听 `127.0.0.1:9510`，可通过 SSH 端口转发、HTTPS 反向代理或绑定受信任的局域网地址访问。

**完整文档**——不用 Docker 直接跑程序、协调器/边缘节点/管理台的每一项设置、按端点的安全策略、用配置文件自动入网的
服务器和批量设备、`:7400` 控制台、子网路由和出口设备：见
**[docs/self-hosting.zh-CN.md](docs/self-hosting.zh-CN.md)**（英文版：[self-hosting.md](docs/self-hosting.md)）。

---

## 发布产物，以及怎么自己验证它

每个版本都发布在本仓库的 [GitHub Releases](https://github.com/calabinet/calabi/releases)
和 `download.calabi.net`，两边的文件完全一样。

**官方二进制就是从本仓库编出来的。** 每个版本都附一份 `build-manifest.json`，写明 commit、Go 版本、编译参数，
以及唯一一个来自本仓库之外的输入：平台的 edge-CA 根证书，一张公开证书，原文附在 manifest 里。
重编所有发布的二进制并比对：

```bash
curl -fsSLO https://download.calabi.net/latest/build-manifest.json
bash scripts/verify-reproducible-build.sh build-manifest.json
```

脚本按 manifest 里的 commit 克隆本仓库，重编每个二进制并比对哈希。它需要 manifest 里写的 Go 版本，会先检查这一点。

它比对的是二进制，不是压缩包（[为什么](#为什么比对二进制而不是压缩包)）。下载的压缩包用 `SHA256SUMS` 校验。

**manifest 没覆盖的**：Docker 镜像层，以及直接提交进本仓库的本地控制台前端包和 `wintun.dll`。对应二进制或源码仍由 manifest 的公开提交固定。

桌面安装包和 Android APK 在各自产品仓独立发布，使用各自的版本、校验和与来源记录；APK 签名证书的核对方法见 [Android 仓](https://github.com/calabinet/calabi-android)。

---

## 常见用法

- 让 webhook、OAuth 回调打到你笔记本上的服务做联调。
- 把还在改的开发服务临时分享给同事或客户看。
- 通过组网私下访问你自己的家庭实验室、NAS、树莓派。
- 通过组网访问你自己机器上的 SSH、数据库端口。
- 把分散在几个云上的机器连成一张扁平的私有网络，不用去打通 VPC 对等连接。
- 用 Android 手机通过你自己的组网、或 calabi.net 的组网访问自己的机器。

## 常见问题

### 为什么比对二进制而不是压缩包？

压缩包不可复现：tar、gzip 和 zip 都会记录文件时间，同一个二进制打两次包，压缩包的哈希就不同。
`SHA256SUMS` 回答「下载的文件完整吗」，manifest 回答「里面的二进制是不是从这份源码编出来的」。

### 为什么 Android APK 不可复现？

它的 Go 核心里记着编译时所在的目录，同一个 commit 换个目录编，得到的库就不一样。

## 参与贡献

欢迎给边缘节点、客户端、协调器、`calabi-manager` 和本地控制台提 issue 和补丁。桌面、Android 与 OpenWrt 的改动请提交到对应客户端仓库。每个 commit 都要带
**DCO** 签名（开发者原创声明），不需要签 CLA：

```bash
git commit -s -m "your message"
```

- **[CONTRIBUTING.md](CONTRIBUTING.md)**——这里收什么改动，以及一个 PR 怎么进到发布的二进制里。
- **[DEVELOPMENT.md](DEVELOPMENT.md)**——在一台机器上把这些程序编出来跑通，不需要账号，也不需要外部地址。
- **[SECURITY.md](SECURITY.md)**——怎么报告安全漏洞。走私下渠道，别开 issue。

每个 PR 上，CI 都会在 Linux、macOS 和 Windows 上构建、检查并跑测试，也会检查签名。

## 致谢

Calabi 的实现离不开众多优秀开源项目的支持，在此向以下项目及社区致谢：

- **[WireGuard](https://www.wireguard.com/)**（[wireguard-go](https://git.zx2c4.com/wireguard-go) 与 [Wintun](https://www.wintun.net/)）—— 组网端到端加密传输与 Windows 虚拟网卡驱动
- **[HashiCorp yamux](https://github.com/hashicorp/yamux)** —— 端点单条出站 TLS 连接的多路复用
- **[gRPC](https://grpc.io/)** 与 **[Protocol Buffers](https://protobuf.dev/)** —— 节点与协调器间的 RPC 通信与协议定义
- **[SQLite](https://www.sqlite.org/)**（经 [modernc.org/sqlite](https://gitlab.com/cznic/sqlite)）—— `calabi-coord` 纯 Go 嵌入式存储
- **[Prometheus](https://prometheus.io/)**（[client_golang](https://github.com/prometheus/client_golang)）—— 指标采集与可观测性
- **[React](https://react.dev/)**、**[Ant Design](https://ant.design/)**、**[Vite](https://vite.dev/)**、**[Recharts](https://recharts.org/)** 与 **[xterm.js](https://xtermjs.org/)** —— 本地 Web 控制台界面

## 许可证

按 [LICENSE](LICENSE)（Apache-2.0）开源。
