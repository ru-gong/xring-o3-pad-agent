# 玄戒 O3 随身自进化 AI 计算机 × YingtianBridge 零信任桌面连接器：全景技术架构与实现全解

> **架构版本**：Dual-End Panorama `v1.1`（端侧免 Root 自进化闭环 + 跨网零信任桌面资产与评审网关）  
> **端侧基线**：Xiaomi Pad 9 Pro Max（`M367FC` / `yingtian`，玄戒 O3 十核 Arm C1 SME2，16GB RAM + 512GB，`2272×3408 @ 400dpi`，澎湃 OS 4 / Android 17 / Linux 6.18）  
> **桌面基线**：Apple Silicon Mac（macOS 14+，`YingtianBridge v1.1`：SwiftUI 原生控制面 + Go 1.26 核心数据面 + 内嵌用户态 WireGuard & TLS 1.3 mTLS）

---

## 一、系统端到端全景拓扑

整套基础设施由**上篇「端侧免 Root 双权限域自进化系统」**与**下篇「桌面零信任资产沙箱与独立评审网关」**两大部分组成，通过**嵌入式 WireGuard + TLS 1.3 双向证书认证（mTLS）**在任意移动 5G 热点或异地网络下组成闭环：

```mermaid
flowchart TB
    subgraph Pad["📱 端侧：玄戒 O3 平板（免 Root 双权限域闭环）"]
        subgraph PadUser["Termux Linux 用户态 (非特权域)"]
            UI["Pad Chat 原生客户端 & 中文增强 Web 面板 (:9119)"]
            SC["C′ 双隔离侧车<br/>:8787 日常纯净对话 ｜ :8788 跨端桥接专道 (ytb-lab)"]
            BRAIN["Hermes Agent 常驻大脑<br/>hermes-gw 定时网关 + 多会话 SQLite 持久记忆"]
            EVO["现场造工具自进化引擎<br/>clang (C) + javac/d8 (DEX) + Curator 技能沉淀"]
            CTL["pad_ctl.py + boot-hermes.sh<br/>-68% 紧凑读屏 / 本机十核 RapidOCR / 256线程 TLS 回环发现 / 防冻结自愈"]
            STDIO["bridge_stdio.py<br/>平板唯一受控 MCP 桥接出口 + 6 类分层连接诊断"]
        end

        subgraph PadShell["Android Shell 特权态 (UID 2000 · 经 127.0.0.1 动态 TLS 回环驱动)"]
            VD["vd.jar (VDisplay.java, 367 行纯反射)<br/>2272×3408 后台虚拟分身屏 + 按屏导树 + ImageReader 内存截图"]
            DARK["微光暗屏保活 & 5.5s 零明文 PIN 解锁<br/>0.0017 微光唤醒锁 + SystemUI 相对偏移树坐标解算"]
            KBP["kb_proxy (330 行 C) + pin_shortcut.sh<br/>EVIOCGRAB + uinput 前台感知 Alt↔⌘ 互换 & 防澎湃吞快捷键"]
        end
    end

    subgraph Tunnel["🔐 跨网零信任加密链路（移动 5G / 异地外网直连）"]
        PWG["平板系统级 WireGuard<br/>+ Keystore 硬件 P-256 审批密钥"]
        RELAY["云端最小 ACL WireGuard 中转<br/>仅单虚拟 IP + 单端口转发 · 零业务解密 · Mac 零公网监听"]
        MWG["Mac 进程内 Userspace WireGuard<br/>wireguard-go + gvisor/netstack（零改 macOS 系统路由/DNS）<br/>+ TLS 1.3 mTLS 双向证书锁定"]
    end

    subgraph Mac["💻 桌面资产侧：Mac 玄戒连接器 (YingtianBridge v1.1)"]
        CTRL["SwiftUI 原生控制面<br/>Touch ID 门禁 + Keychain AES-GCM (policy.enc) + 匿名 stdio 管道"]
        SANDBOX["A · 项目文件安全沙箱<br/>openat + O_NOFOLLOW + 目录 inode 锁定<br/>Fstatat 5万级大目录稳定排序(草稿后置)/offset分页 + 2MiB 分段读"]
        QUICK["B · 零凭据泄露只读快捷绑定<br/>1) 岗位记忆：Go 直连 Postgres READ ONLY + 分级脱敏 + 4文件指纹缓存<br/>2) IM 只读：sandbox-exec 禁网禁写 + 单 talker 锁定 + 60s 热进程池<br/>3) 企业 SCM：独立 PKCE OAuth + 内存热刷新 + 单轮 TLS Keep-Alive"]
        ANALYZE["C · 隔离上下文多文件独立分析<br/>临时 HOME / 无工具 API 请求 · 支持 4 文件 (256KiB) 联合研判"]
        REVIEW["提案 → 独立 Agent 审查 → 本人生物拍板 → CAS 回读落盘<br/>Mac Touch ID 或平板硬件 P-256 签名 · 讨论/改策略自动作废旧批准"]
    end

    UI --> SC --> BRAIN
    BRAIN <--> EVO
    BRAIN --> CTL
    CTL <-->|"127.0.0.1 TLS 回环"| VD & DARK & KBP
    BRAIN --> STDIO --> PWG
    UI -.->|"硬件生物签名审批"| PWG
    PWG <--> RELAY <--> MWG
    CTRL ==>|"匿名管道下发签名策略"| MWG
    MWG -->|"/mcp 受控请求"| SANDBOX & QUICK & ANALYZE & REVIEW
    MWG -->|"/device 签名核验"| REVIEW
    REVIEW -->|"基线 Hash CAS 校验回读写入"| SANDBOX
```

---

## 二、上篇：端侧免 Root 双权限域与七大自进化子系统（`pad_snapshot/`）

在不解锁、不刷机、不破坏移动支付与 DRM 安全基线的前提下，平板端通过 **Termux 用户空间** 与 **`127.0.0.1` 本机无线调试特权回环（`UID 2000`）** 协同工作。面对 Android 17 与澎湃 OS 4 的底层限制，Agent 利用本机编译工具链完成了 **七大核心子系统** 的工程破壁与自主演化（详见 [pad_snapshot/skills/pad-control/SKILL.md](./pad_snapshot/skills/pad-control/SKILL.md)）。

### 1. 零配置本机无线 ADB 回环自发现（摆脱局域网 IP 与随机端口漂移）
- **核心痛点**：外出移动办公频繁切换 Wi-Fi / 手机热点导致局域网 IP 不断变化；澎湃 OS 每次重启或网络切换后，无线调试监听端口均在 `1024..65535` 内随机重分配；同时 Termux 构建的 `adb` 不支持 `adb mdns` 自动发现。
- **工程实现**（见 [pad_ctl.py](./pad_snapshot/skills/pad-control/scripts/pad_ctl.py) 与 [boot-hermes.sh](./pad_snapshot/boot-hermes.sh)）：
  1. **纯本机回环通信**：直接针对 `127.0.0.1` 完成首次无线调试配对（TLS 证书永久有效），彻底解耦外部 Wi-Fi 路由器隔离策略与局域网 IP 变化。
  2. **256 线程并发端口扫描 + TLS `ClientHello` 预筛**：当检测到无在线回环 transport 时，`discover_loopback_adb()` 用 256 个并发线程在 `0.6s` 超时内扫出本机所有开放 TCP 端口，剔除固定服务端口（`5037`/`8022`/`8787`/`8788`/`9119`）后发起原生 TLS 握手探测——凡返回 `WRONG_VERSION_NUMBER` 的明文端口直接跳过，仅对真正的 TLS `adbd` 端口执行 `adb connect` 并自动清理历史 `offline` 连接（全程约 15 秒）。

### 2. 零 SDK 纯反射 Java 3K 虚拟分身屏与按屏控件树引擎（`VDisplay.java` → `vd.jar`）
- **核心痛点**：
  1. 系统 `uiautomator dump` 仅能导出全局唯一的“焦点活动窗口”，双屏并存时主屏与虚拟屏互相抢焦点导致抓错屏，且与其他持有 `UiAutomation` 的进程冲突报错（exit `137`）；
  2. Android 17 移除了旧版无父图层 `SurfaceControl` 建屏接口与 `DisplayControl` 隐藏类，系统 `screencap -d <虚拟屏ID>` 直接报 `Display Id not valid`；
  3. 平板 Termux 环境内没有 Android 官方 SDK 的 `android.jar`。
- **工程实现**（见 [VDisplay.java](./pad_snapshot/skills/pad-control/scripts/VDisplay.java) 与 [virtual-display-and-dark-mode.md](./pad_snapshot/skills/pad-control/references/virtual-display-and-dark-mode.md)）：
  - **纯反射本机编译**：367 行 Java 零外部依赖，全部通过反射调用系统隐藏 API，直接在平板上用 `javac --release 8` + `d8 --min-api 29` 编译为 `9.8KB` 的 [vd.jar](./pad_snapshot/skills/pad-control/scripts/vd.jar)，交由 `app_process` 在 `UID 2000` 下运行。
  - **独立线程按屏精准导树（`VDisplay dump <displayId>`）**：
    - 开辟专用 `HandlerThread` 调用 `UiAutomation.connect(FLAG_DONT_SUPPRESS_ACCESSIBILITY_SERVICES)`（既避开 `app_process` 主线程不跑 `Looper.loop()` 引发的 `AccessibilityInteractionClient` 同线程消息死锁，又不挤掉已开启的系统无障碍白名单服务）；
    - 遍历 `getWindows()` 严格按 `getDisplayId() == targetDisplay` 过滤节点，并结合 `dumpsys accessibility` 校验 `getRootInActiveWindow()` 补齐 Android 17 过滤的虚拟屏窗口与锁屏层；若虚拟屏失焦则自动轻点虚拟屏左上角 `(10, 40)` 夺回焦点重读，结束时显式 `System.exit(0)`。
  - **内置 `ImageReader` 内存帧截图的 3K 虚拟屏（`VDisplay create HermesVD 2272 3408 400`）**：
    - 先切换至 `com.android.shell` 包上下文通过 `UID 2000` 权限校验，再用 `PUBLIC | SHOULD_SHOW_SYSTEM_DECORATIONS | TRUSTED | OWN_DISPLAY_GROUP | ALWAYS_UNLOCKED` 五项特权标志创建独立虚拟屏；
    - 绑定 `ImageReader (RGBA_8888)` 实时缓存最新帧，收到 `/data/local/tmp/vd_shot` 信号时自动剥离 `rowStride` 对齐填充并原子落盘 `/data/local/tmp/vd_frame.png`。

### 3. 高压缩比端云混合感知管线（单屏节省 68% Token + 本机十核 RapidOCR）
- **工程实现**（见 [pad_ctl.py](./pad_snapshot/skills/pad-control/scripts/pad_ctl.py)）：
  - **语义紧凑裁剪（`--compact --brief`）**：剥离无文本、无描述的 `FrameLayout`/`ViewGroup` 布局空壳，仅保留语义文本节点、交互控件及 `≤400×400` 的小型可点击图标，输出紧凑元组 `[id, cls, text|desc, cx, cy, "C"]`，**实测复杂页面单屏体积从 `21KB` 压至 `6.8KB`（直降 68% Token）**。
  - **多级降级与防死循环保护**：对即时通讯等复杂自绘列表保留防 `clickable` 失真规则；遇到小程序 Canvas、H5 或图片消息气泡时，直接调用玄戒 O3 十核 CPU 原生运行的 `ONNX Runtime + RapidOCR` 进行局部裁切百毫秒级中文识图；内置连续 3 步 `screen_hash` 不变自动切换策略，以及遇到支付/密码保护页（`FLAG_SECURE`）立即停机交由人类接管的安全熔断机制。

### 4. 微光暗屏保活（`dark` / `undark`）与 5.5 秒零明文 PIN 拟人解锁（`unlock`）
- **核心痛点**：物理息屏会导致系统深度休眠并暂停虚拟屏全部应用；而澎湃 OS 安全锁屏同时具备**丢弃一切软硬件键盘注入、无障碍树隐藏数字键、`FLAG_SECURE` 截屏全黑、中部慢滑不弹密码盘、10 秒无触控重锁** 5 道封锁。
- **工程实现**（见 [pad_ctl.py](./pad_snapshot/skills/pad-control/scripts/pad_ctl.py)）：
  - **微光暗屏不休眠**：保存原亮度后启动 `VDisplay power off` 持有 `SCREEN_BRIGHT_WAKE_LOCK`，并将面板亮度压至最低微光（`0.0017`），满足夜间与长任务期间持续在线运行。
  - **SystemUI 相对偏移树解算开锁**：PIN 仅存于 Termux 私有隔离文件 `~/.hermes/secrets/pad_pin`（`0600`，连 `adb shell` 均不可读，绝不进入提示词、命令行参数或日志）；唤醒屏幕并从底边 `250ms` 快滑唤出 `mBouncerVisible=true` 后，直接解析 `dumpsys activity service com.android.systemui` 中 `keyguard_bouncer_container` 视图树，用缩进栈逐层累加父容器 `left/top` 相对偏移算出 `key0..key9` 精确像素中心，逐位拟人点击（实测 `5.5s` 一次开锁）；若单次未解开立即终止并返回 `HUMAN_REQUIRED`，严防触发系统重试锁定。

### 5. 前台感知内核级实体键盘动态代理（`kb_proxy.c` + `pin_shortcut.sh`）
- **核心痛点**：平板接原装磁吸键盘通过远程桌面 App（如 `com.netease.uuremote`）远控一台平时也独立使用的 Mac 时，澎湃 `MiuiKeyboardManager` 每次亮屏 300ms 后都会强行将 `is_custom_shortcut_effective` 重置为 `1` 吞掉 `Win` / `Alt+Tab`；且平板键盘空格两侧的 `Alt` 与 macOS 的 `⌘ Command` 键位相反（不能修改 Mac 本机修饰键以免影响 Mac 独立使用）。
- **工程实现**（见 [kb_proxy.c](./pad_snapshot/skills/pad-control/scripts/kb_proxy.c)、[pin_shortcut.sh](./pad_snapshot/skills/pad-control/scripts/pin_shortcut.sh) 与 [remote-control-keyboard.md](./pad_snapshot/skills/pad-control/references/remote-control-keyboard.md)）：
  - `pin_shortcut.sh` 事件驱动订阅 `MiuiKeyboardManager:I` 日志，捕获亮屏事件后自动将快捷键拦截开关钉回 `0`（零轮询耗电）。
  - 330 行原生 C 编写的 `kb_proxy` 以 `O_RDONLY | O_NONBLOCK` + `ioctl(EVIOCGRAB, 1)` 独占物理键盘输入（避开 `/dev/input` 写权限 SELinux 限制），通过 `/dev/uinput` 完整克隆虚拟同名键盘，并实时监听 `wm_set_resumed_activity` 前台切换事件——**仅当远控 Mac 应用处于前台时毫秒级互换 `Alt ↔ Meta(Win)`**，切回任意平板应用瞬间恢复原生键位；同时通过 `inotify` 监听 `/data/local/tmp/kb_type` 提供不留命令行痕迹的硬件级打字通道。

### 6. Termux 原生构建链修复与 Web 控制台中文输入补丁
- 针对 Termux `termux-exec` 通过 `/system/bin/linker64` 引导导致 Node 构建脚本误判 `process.execPath` 的崩溃，补齐了构建入口修正与原生 `esbuild` 绑定；并将 `ChatPage.tsx` 拦截中文输入法 `keyCode=229` 的监听器由捕获阶段改为冒泡阶段，增设底部原生 HTML 中文输入栏与快捷指令条（见 [ChatPage.tsx.patch](./pad_snapshot/patches/ChatPage.tsx.patch)）。

### 7. 澎湃 OS `Aurogon` eBPF 后台冻结破壁与冷启动幂等自愈架构
- **实机深坑根因**：平板重启且 Termux 退至后台后，不仅缺乏开机自启钩子，澎湃 OS 内置的 `Aurogon` 省电冻结子系统还会通过内核 `BpfNetMaps`（`AUROGON_MATCH` 规则）直接丢弃后台 UID 的网络数据包——**甚至连 `127.0.0.1` 本机回环 TCP 握手都会触发 `TimeoutError`**；同时 `hermes-gw` 冷启动加载期间（约 20 秒）已存在旧 `gateway.sock` 文件，导致桥接侧车 `:8788` 首次 `attach()` 因 `"gateway starting: not ready"` 提前退出。
- **系统级加固方案**：
  1. **清除 `AUROGON_MATCH` 网络封锁**：授予 Termux `POST_NOTIFICATIONS` 权限以激活前台常驻 `TermuxService` WakeLock，并通过特权回环幂等写入 `appops`、`deviceidle whitelist` 与 `cmd netpolicy add restrict-background-whitelist`，确保息屏/后台状态下回环与 WireGuard 隧道零丢包。
  2. **启动编排解耦与健康轮询重试**：重构启动脚本，在扫描无线调试回环前优先拉起 `hermes-gw`、`hermes-web`、日常侧车（`:8787`）与跨端桥接侧车（`:8788`），并为 `:8788` 增加后台 `/health` 存活校验重试循环，彻底消除冷启动竞态。
  3. **双入口幂等自恢复**：在 `~/.bashrc` 中加入 `flock` 文件锁保护的非阻塞健康探针，同时预置 `~/.termux/boot/start-hermes.sh` 自启钩子，实现打开终端或开机解锁后全套服务无感自愈。

---

## 三、下篇：跨网零信任桌面资产与评审网关（`YingtianBridge v1.1`）

当端侧 Agent 需要查阅桌面工作站上的大型工程代码库、历史业务决策记忆、本地即时通讯上下文或企业供应链（SCM/ERP）数据时，直接开启 SSH 端口映射或共享桌面 Agent 全量权限会带来严重的安全风险。`YingtianBridge`（见 [YingtianBridge/README.md](./YingtianBridge/README.md)）为此构建了一套**「网络隐身、进程隔离、沙箱只读、变更三权分立」**的桌面连接器。

### 1. 控制面与数据面物理分离（SwiftUI + Keychain AES-GCM + Go 匿名管道）
- **零本地管理端口暴露**：macOS 原生菜单栏与管理工作台（`mac/`）负责配置项目目录、MCP 绑定规则与人工评审界面，仅通过父子进程之间的**匿名 `stdio` 管道**向 Go 核心子进程（`cmd/bridge/`）下发经认证的运行策略，不在本机回环或局域网开启任何管理 TCP 端口。
- **硬件级配置加密存储**：所有授权策略、配对公钥指纹与提案审计日志均使用存储在 macOS Keychain 中的主密钥进行 **AES-GCM** 加密落盘（`policy.enc`）；修改策略必须通过本机验证并显式应用，退出应用后临时授权自动回退至基线策略。
- **平板侧 `C′` 双侧车隔离**：平板日常聊天继续走纯净的 `:8787` 侧车（完全不加载任何桌面工具）；仅独立包名的开发工作台与 `:8788` 隔离侧车（`ytb-lab` profile）挂载唯一的受控桥接入口 `bridge_stdio.py`，从根源杜绝日常闲聊误触桌面资产。

### 2. 进程内用户态 WireGuard + TLS 1.3 mTLS 双层零信任隧道
- **Mac 零公网暴露、零系统路由侵入**：
  - 平板使用系统级 WireGuard 接入云端中转节点；云端中转节点配置**最小 ACL**，仅允许配对平板的单一虚拟 IP 访问 Mac 虚拟 IP 的单一端口（如 `TCP 8443`）。
  - Mac 应用在自身进程内通过 `wireguard-go` + `gvisor/netstack`（`internal/tunnel/`）直接终结 WireGuard 隧道——**无需安装 macOS 系统内核扩展或系统 VPN Profile，完全不接管 Mac 的默认路由、DNS 或其他应用流量**，点击「立即断开远程访问」即可在用户态瞬时销毁套接字。
- **端到端 mTLS 1.3 与 6 类分层故障诊断**：
  - 云端中转节点仅转发加密流量，无任何业务解密能力；隧道内部强制执行 **TLS 1.3 双向证书验证（mTLS）**，Mac 仅持有服务端私钥与已锁定平板客户端证书，严格校验源虚拟 IP 与证书指纹。
  - 平板桥接器 `bridge_stdio.py` 内置 **6 类确定性分层诊断**（`wg_offline` / `relay_unreachable` / `mac_offline` / `tls_rejected` / `unauthorized_tool` / `downstream_timeout`），脱敏拦截一切底层堆栈与私钥片段，同时让用户一眼定位网络或授权环节状态。
  - **5G 热点跨网实测延迟**：在平板连接手机 5G 移动热点的真实外网环境下，端到端 mTLS 1.3 握手耗时约 `224ms`，跨网文件读取耗时 `~188ms`，越界路径拦截响应仅 `~100ms`。

### 3. `openat` + `O_NOFOLLOW` 文件安全沙箱与 50,000 级大目录稳定分页引擎
- **防软硬链接穿透与目录逃逸**（`internal/core/files.go`）：
  - 新导入项目默认关闭且开放目录为空，必须按子目录显式勾选白名单（严禁导入用户主目录、文稿根目录或互相嵌套的项目）。
  - 一切文件读取与提案落盘均在底层基于锚定目录句柄使用 `openat` + `O_NOFOLLOW` 逐级打开并锁定目录 `inode`，彻底阻断符号链接（Symlink）跳转、`..` 路径回溯与 TOCTOU 竞态替换攻击。
  - 内置高危凭据扫描器（自动识别并拦截 `PRIVATE KEY`、数据库连接串、Bearer/OAuth Token 等敏感文本读取与 Git Diff 外泄）。
- **5 万级大目录确定性排序与分段读取（`v1.1` 核心升级）**：
  - `project_tree` 与 `project_search` 采用轻量级 `Fstatat` 元数据读取，单目录支撑高达 **50,000 项条目**而无超时抖动；
  - 统一执行**「普通目录/文件优先、`draft_*` 草稿项自动后置、同级按字典序确定性排列」**的稳定排序策略，并提供 `offset` / `nextOffset` / `total` 无损游标分页；
  - `project_read_file` 支持最大 `2MiB` UTF-8 源码/文档按行区间或字节偏移分段流式检阅。

### 4. 零宿主凭据共享的三大「只读快捷绑定」（Quick Bindings）
为了在不暴露桌面 Agent（如 Codex / Claude / Antigravity）原始高权限配置与登录态的前提下，安全复用本机核心业务上下文，`YingtianBridge v1.1` 专门设计了三套**内核/协议级收权**的只读快捷适配器：

1. **岗位记忆直连（Enterprise Role Memory · `internal/rolememory/`）**
   - **架构取舍**：严禁将宿主具有写入、建候选与刷库能力的原始记忆 MCP 直接暴露给远端；连接器仅从本机登记配置中提取只读连接参数，由 Go 原生驱动在 **`READ ONLY` 数据库事务**下直连本机 PostgreSQL，仅检索已正式生效的业务背景、历史决策、变更影响与相似案例。
   - **性能与安全加固**：内置正则硬凭据阻断与敏感字段分级脱敏；同时对本机 4 份来源配置文件的 `mtime/size/inode` 建立 **stat 指纹内存缓存**，配置未变时直接命中内存连接池，彻底消除每次工具调用重复解析 TOML/JSON 的开销。
2. **本地 IM / 微信单会话只读沙箱（Seatbelt Sandbox + Warm Pool · `internal/downstream/wechat_quick.go` & `wechat_pool.go`）**
   - **OS 级铁笼隔离**：在 macOS 上通过 `sandbox-exec`（Seatbelt）拉起只读聊天检索子进程，**内核级强制禁止一切网络访问（防数据外传）、禁止文件系统写入、清空继承环境变量**，仅放行最小运行时可执行文件与只读数据库路径。
   - **单会话 `talker` 硬锁定**：每个项目绑定时必须明确指定唯一关联的群聊或联系人 `talker` ID；网关层自动屏蔽全局群列表搜索工具，并在每次检索消息或时间线时**由服务端强行覆写 `talker` 参数**，从协议根源杜绝跨群窥探。
   - **60 秒热进程池（`v1.1` 升级）**：针对沙箱子进程冷启动开销，按项目与配置指纹维护 `60s` 空闲存活的已初始化 MCP 进程热池，连续追问同一项目群聊上下文时延迟直降一个数量级，且在策略变更或断开远程访问时瞬时销毁全部热进程。
3. **企业 SCM / ERP 独立 OAuth 只读网关（PKCE + Hot Refresh + Keep-Alive · `internal/downstream/scm_quick.go`）**
   - **独立身份凭据**：连接器绝不读取或复制宿主本地 SCM CLI 的登录 Token，而是通过短时本机回环回调端口独立发起 **OAuth 2.0 + PKCE** 本人授权，仅开放料号、产品、BOM 与业务差异只读查询工具（严禁开放提交变更与技术附件导出）。
   - **内存热轮换与连接复用（`v1.1` 升级）**：支持 Access/Refresh Token 在运行时内存与 Keychain 加密存储间原子热刷新，无需重启远程访问；并在单次请求执行周期内开启受控 HTTPS `TLS Keep-Alive` 连接池复用，大幅降低连续多步 BOM 穿透查询的跨网握手耗时。

### 5. 提案、独立评审与本人生物签名拍板闭环（三权分立状态机）
在 `YingtianBridge` 中，**MCP 协议层没有任何“直接写文件”、“直接批准提案”、“修改策略”或“执行任意 Shell 命令”的接口**。一切状态变更严格遵循四步状态机（`internal/core/actions.go`）：

1. **提交提案（Propose）**：平板 Agent 只能调用 `propose_file_change`（支持整文件替换或基于上下文锚点的局部 `Patch`）或受控工具变更提案，系统记录目标文件的基线 `SHA-256` 与完整结构化 Diff。
2. **独立模型多文件审查（Independent Review）**：桌面连接器启动一个**与平板对话完全隔离**的独立评审进程（例如使用临时空 `HOME` 的独立 CLI 进程或无工具的纯 Responses API 请求，绝不续接桌面已有会话），结合项目评审规则与至多 **4 份关联授权文件（总计 `256KiB`）** 对 Diff 进行独立风险审计。**任何后续补充讨论、提案修订、项目目录调整或规则变更，都会立即使已有的批准状态自动作废。**
3. **本人强生物核验拍板（Biometric Approval）**：必须由设备主人亲自确认一次——既可在 Mac「评审中心」通过 **Touch ID** 拍板，也可在平板 `Pad Chat` 上调起 **Android Keystore 硬件级 P-256 私钥（强制绑定强生物识别）** 对提案摘要签名并送达 `/device` 接口核验（一次性防重放令牌 + 严格过期窗口）。
4. **原子 CAS 落盘与写后回读（Execute & Verify）**：执行写入前再次比对磁盘当前文件的 `SHA-256` 是否与提案基线一致（`Compare-And-Swap`，防止审批期间文件被本地编辑器并发修改造成误覆盖），通过 `openat` 原子写入后立即回读校验摘要并生成不可篡改的执行回执。

---

## 四、实战沉淀的核心工程铁律速查

1. **`UiAutomation` 单实例互斥铁律（平板端）**：当后台虚拟屏守护 `vd.jar` 常驻运行时，系统 `UiAutomation` 通道已被其持有，此时绝不可混调系统命令行 `uiautomator dump`（会立即因句柄冲突被杀并返回 exit `137`）；无论抓主屏（`0`）还是虚拟屏（`<vd_id>`），统一调用 `VDisplay dump <displayId>`。
2. **`app_process` 线程死锁铁律（平板端）**：在 `app_process` 中调用 `ActivityThread.systemMain()` 前必须先 `Looper.prepareMainLooper()`，但 `UiAutomation` 抓树逻辑**必须**投递至独立 `HandlerThread`（否则 `AccessibilityInteractionClient` 检测到主 Looper 同线程投递却无 `Looper.loop()` 将永久挂死），且执行完毕须显式 `System.exit(0)`。
3. **严禁 `pkill -f` 自杀式清理（平板端）**：Agent 外层 Shell 包装命令包含完整匹配模式串，`pkill -f <pattern>` 会误杀当前执行会话自身；且 Android `mksh` 默认忽略 `SIGTERM`，必须按 `UID=shell` 精确筛选 PID 后发送 `kill -9`。
4. **高危宿主工具硬黑名单铁律（桌面连接器）**：凡具备任意代码解释执行、桌面 GUI 操控或跨代理调度的宿主本地 MCP（如 `node_repl`、`computer-use`、`agy-powertools_external` 等），在连接器策略层一律硬编码列为 `受保护，不开放执行或控制权限`，即使本机发现也禁止勾选绑定。
5. **平板桥接适配器原子发布铁律（跨端运维）**：更新平板侧桥接脚本与 `22` 项工具契约（`tool_catalog.json`）时，统一通过 [scripts/pad-deploy.sh](./YingtianBridge/scripts/pad-deploy.sh) 解包至 `~/yingtian-bridge/releases/<version>/`，在校验 `CATALOG_SHA256` 与 `bridge_stdio.py --selftest` 通过后再原子切换 `current` 符号链接，确保任何异常均可一键秒级回滚。

---

## 五、核心源码与文档索引

| 子系统 | 关键路径 | 说明 |
| --- | --- | --- |
| **端侧控屏与自愈主引擎** | [pad_snapshot/skills/pad-control/scripts/pad_ctl.py](./pad_snapshot/skills/pad-control/scripts/pad_ctl.py) | 256 并发 TLS 回环发现、`-68%` 压缩读屏、RapidOCR 调度、暗屏编排与 5.5s PIN 解锁 |
| **端侧纯反射 3K 虚拟屏** | [pad_snapshot/skills/pad-control/scripts/VDisplay.java](./pad_snapshot/skills/pad-control/scripts/VDisplay.java) | 零 SDK 反射驱动 Android 17 虚拟屏、按屏导树与 `ImageReader` 内存帧截图 |
| **端侧内核级键盘动态代理** | [pad_snapshot/skills/pad-control/scripts/kb_proxy.c](./pad_snapshot/skills/pad-control/scripts/kb_proxy.c) | `EVIOCGRAB` + `uinput` 克隆键盘、前台感知 `Alt ↔ ⌘` 互换与 `kb_type` 无痕打字 |
| **端侧一键自愈与技能手册** | [pad_snapshot/boot-hermes.sh](./pad_snapshot/boot-hermes.sh) · [SKILL.md](./pad_snapshot/skills/pad-control/SKILL.md) | 零参数回环重连脚本及经 20+ 轮实战沉淀的控屏规范与三篇专题参考文档 |
| **连接器用户态 WG 隧道** | [YingtianBridge/internal/tunnel/](./YingtianBridge/internal/tunnel) | `wireguard-go` + `gvisor/netstack` 进程内隧道终结与平板虚拟源 IP 门禁 |
| **连接器 mTLS 与 MCP 传输** | [YingtianBridge/internal/transport/mcp.go](./YingtianBridge/internal/transport/mcp.go) | TLS 1.3 双向证书校验、22 项受控 MCP 接口路由与 `/device` 硬件签名核验 |
| **连接器文件沙箱与提案机** | [YingtianBridge/internal/core/](./YingtianBridge/internal/core) | `openat`/`O_NOFOLLOW` 沙箱、5 万级大目录稳定分页、多文件独立分析与 `CAS` 提案闭环 |
| **连接器只读快捷绑定** | [YingtianBridge/internal/rolememory/](./YingtianBridge/internal/rolememory) · [internal/downstream/](./YingtianBridge/internal/downstream) | Postgres 只读事务岗位记忆、Seatbelt 单群微信只读沙箱+60s热池、SCM 独立 PKCE OAuth |
| **连接器 macOS 原生工作台** | [YingtianBridge/mac/Sources/YingtianBridge/](./YingtianBridge/mac/Sources/YingtianBridge) | SwiftUI 菜单栏控制面、项目/子目录白名单、快捷绑定向导与独立评审中心 |
| **平板桥接器与原生客户端** | [YingtianBridge/pad/hermes/](./YingtianBridge/pad/hermes) · [pad/native/](./YingtianBridge/pad/native) | `bridge_stdio.py` 6 类分层诊断、`C′` 双侧车隔离路由与 Keystore P-256 生物签名审批 |
