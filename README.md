# 玄戒 O3 平板常驻 Agent 与 macOS 受控连接器

[English](README.en.md) · [架构与实现细节](ARCHITECTURE_AND_IMPLEMENTATION.md) · [连接器使用说明](YingtianBridge/README.md) · [项目展示摘要](SHOWCASE.md)

这是一套把「免 Root 安卓平板常驻 Agent」和「macOS 本地代码与工具受控网关」串起来的个人工程实践。仓库开源了全部实现源码与脱敏配置，方便参考或按需拆解复用。

## 这个项目实现了什么

1. **平板后台常驻控屏，不和人抢主屏：** 在未解锁、未 Root 的小米平板 9 Pro Max（玄戒 O3）上常驻运行 `Hermes Agent`，开辟一块独立的 `2272×3408` 后台虚拟屏操作安卓应用——前台主屏照常看视频、开会或打字，后台虚拟屏独立点按查资料，两块屏互不抢焦点。日常读精简控件树（省约 68% 上下文），小程序和图片调平板本机 OCR；支持微光暗屏保活、重启或换网后自动扫描本机端口重连无线调试、按坐标点 PIN 解锁，遇到支付或密码黑屏页自动停手；遇到系统限制可以直接用平板里的 `clang` / `javac+d8` 现场编译底层小工具挂上去（例如外接键盘远控 Mac 时，仅在远控窗口前台自动互换 `Alt` 与 `⌘`）。
2. **在外用手机热点安全读取 Mac 上的代码与本地业务数据：** 平板通过加密隧道连接家里或办公桌上的 Mac，按显式勾选的子目录读取和检索桌面代码仓（支持 5 万项级大目录稳定翻页与 `2 MiB` 分段读），同时支持只读查询 Mac 本机的 PostgreSQL 岗位记忆库、指定单个微信群/联系人的聊天记录、以及企业 SCM 系统的物料与 BOM——不需要给 Mac 开公网端口，也不会把桌面日常 Agent 的登录凭据或全量聊天库暴露给平板。
3. **平板提修改提案、桌面独立模型审查、本人按指纹写盘：** 平板侧没有任何直接写 Mac 文件或执行任意命令的接口。要改代码或调写工具只能提交提案（Patch），由 Mac 上隔离上下文的独立模型先审一遍差异，最后必须由本人在 Mac 按 Touch ID（或在平板按指纹走硬件密钥签名）确认一次，核对基线 `SHA-256` 无并发冲突后才落盘。

## 跑通全套需要什么（复现门槛核对）

这套系统横跨了端侧硬件、自建网络和桌面既有工具链，**并不是 `git clone` 下来就能一键跑通全功能的独立小脚本**。动手前可以先对照下面的清单评估和自己环境的差距：

| 依赖项 | 具体要求与用途 | 没有它能跑什么 |
| --- | --- | --- |
| **1. 安卓平板**<br>*(平板端必配)* | 实测为小米平板 9 Pro Max（玄戒 O3 / 澎湃 OS 4 / Android 17，免 Root）。需装 `Termux`、系统 `WireGuard` App，开启「开发者选项 → 无线调试」完成一次本机 `127.0.0.1` 配对，并为 `Hermes Agent` 配置可用的大模型 API Key。 | 其他安卓平板或手机理论可参考移植，但锁屏视图层级、虚拟屏隐藏反射签名及厂商后台冻结策略需要自己重新适配。 |
| **2. WireGuard 云中转服务器**<br>*(跨外网/手机热点必配)* | 一台带公网 UDP 端口的 Linux 服务器，运行标准 `WireGuard`。你需要有服务器 root 权限，手动添加 Mac 对端公钥、单 IP 路由以及防火墙单端口转发规则（需保留平板虚拟源 IP，不能对隧道内流量做伪装 NAT）。服务器本身不需要安装本仓库任何代码。 | 如果你**只在平板本机玩常驻控屏、虚拟屏和键盘代理**（只用 [`pad_snapshot/`](pad_snapshot/)），完全不需要服务器和 Mac；如果平板与 Mac 已有现成直通的私网 WG 路由，也不用另建中转。 |
| **3. Apple Silicon Mac**<br>*(跨端连接器必配)* | 运行 `macOS 14+`，装有 Xcode（Swift 6.3+）、Go 1.26+ 和 Python 3，用于编译运行菜单栏管理端 `YingtianBridge.app` 并托管你要开放的本地代码项目。若开启「独立分析」与「代码提案审查」，还需配置独立的模型 API Key 或本机 Codex CLI。 | 没有 Mac 时，`YingtianBridge/` 无法运行，仅可单独使用平板端 [`pad_snapshot/`](pad_snapshot/)。 |
| **4. 电脑上既有的本地 MCP 与数据源**<br>*(按需选配，非强制)* | **本仓库不包含微信数据库解密/抓取器、岗位记忆建库程序或 ERP 后端。** 快捷绑定只是给 Mac 上**原本就已经装好跑通**的本地服务套一层只读沙箱：①「岗位记忆」依赖本机已部署对应 schema 的 PostgreSQL 索引库；②「微信只读」依赖本机已配置好受支持的只读微信 MCP 网关；③「SCM 只读」依赖你有支持 OAuth 2.0 PKCE 的企业 SCM HTTPS MCP 地址与账号。 | **完全没有这些 MCP 也不影响主流程**：把项目工具留空，依然可以完整使用跨网读代码、查 Git 差异、独立模型分析以及「平板提 Patch → 独立评审 → Touch ID / 指纹确认写盘」。 |

---

仓库包含两部分源码与脱敏配置：
- **[pad_snapshot/](pad_snapshot/)**：平板端运行环境快照、无障碍与虚拟屏控制脚本（`pad_ctl.py`），以及在平板本机编译挂载的 Java 虚拟屏服务（`VDisplay.java` → `vd.jar`）和 C 键盘代理（`kb_proxy.c`）。
- **[YingtianBridge/](YingtianBridge/)**：macOS 菜单栏管理端（SwiftUI）、进程内用户态 WireGuard 与双向 TLS 1.3 核心服务（Go）、平板侧受控 MCP 适配器（Python）及独立包名的 `Pad Chat` 调试客户端扩展（Kotlin）。

![全景架构图](玄戒O3_平板自进化Agent架构图.png)

*矢量原图：[玄戒O3_平板自进化Agent架构图.svg](玄戒O3_平板自进化Agent架构图.svg)*

## 主要功能

- **平板双权限域运行（免 Root）：** Termux 用户空间运行 `Hermes Agent`、`:9119` 网页控制台和本地 `RapidOCR`；通过 `127.0.0.1` 无线调试 TLS 回环连接 `shell (UID 2000)`，承载虚拟屏、暗屏唤醒锁与内核 `uinput` 键盘代理。
- **后台独立虚拟分身屏：** 通过零 SDK 反射调用 Android 17 `DisplayManager` 创建 `2272×3408` 后台虚拟屏（`HermesVD`），自带 `ImageReader` 内存帧截图与独立线程按屏导树。主屏正常使用，后台虚拟屏独立操作目标应用，互不抢焦点。
- **控件树压缩与本机 OCR 兜底：** 默认剔除无语义布局壳，单屏结构化文本通常从约 `21 KB` 压到 `6.8 KB`；遇到小程序画布或聊天图片气泡，按节点边界裁切后调用平板本机 `ONNX Runtime + RapidOCR` 识图。遇到 `FLAG_SECURE`（支付或密码页）直接停止并交由人工处理。
- **本机编译扩展与防冻结自愈：** 平板 Termux 内置 `clang`、`javac` 和 `d8`，可在设备端直接修改和重编译底层辅助工具。`boot-hermes.sh` 支持 256 线程并发扫描回环 TLS 端口自动重连 `adbd`，并配合 `TermuxService` 唤醒锁与后台网络白名单规避澎湃 `Aurogon`（`BpfNetMaps`）对后台回环及隧道流量的拦截。
- **外接键盘远控键位动态切换：** `pin_shortcut.sh` 监听亮屏事件防止系统重置快捷键拦截开关；`kb_proxy` 通过 `EVIOCGRAB` + `/dev/uinput` 接管原装物理键盘，仅在远控桌面应用（`com.netease.uuremote`）处于前台时互换 `Alt` 与 `Meta (Win)`，切回平板应用立即恢复，无需改动 Mac 本机修饰键设置。
- **跨网受控访问 Mac 项目与工具（`YingtianBridge`）：** 平板走系统 WireGuard，经云端中转单端口转发至 Mac 应用进程内嵌的 `wireguard-go + gvisor/netstack`（不安装系统 VPN，不改 macOS 路由与 DNS），内层强制双向 TLS 1.3 证书校验。移动热点下跨网握手约 `220 ms`，常规文件与工具读取约 `110–190 ms`。
- **只读快捷绑定与变更人工确认：** 代码目录采用 `openat + O_NOFOLLOW` 句柄锁定防软硬链接越界，支持 `50,000` 项级大目录稳定排序分页（`draft_*` 草稿后置）与 `2 MiB` 分段读取；支持按项目只读绑定本机 PostgreSQL 岗位记忆、`sandbox-exec` 禁网禁写单会话微信检索（带 `60s` 热进程池）及独立 OAuth PKCE 的 SCM 查询，不复制宿主 Agent 登录凭据。MCP 层无直接写文件接口，所有变更须先提交提案、经桌面独立模型审查，最后由本人在 Mac 通过 Touch ID 或在平板通过 Android Keystore 硬件 P-256 生物签名确认，并在落盘前核对基线 `SHA-256`（CAS）。

## 目录结构

```text
.
├── README.md                                 # 中文说明
├── README.en.md                              # 英文说明
├── ARCHITECTURE_AND_IMPLEMENTATION.md        # 平板端与连接器实现细节、踩坑记录
├── SHOWCASE.md                               # 场景说明与功能概览
├── 玄戒O3_平板自进化Agent架构图.svg / .png     # 双端架构框图
├── LICENSE                                   # Apache-2.0 许可证
│
├── pad_snapshot/                             # 平板端脚本、设备侧工具源码与脱敏配置
│   ├── boot-hermes.sh                        # 零参数回环 TLS 端口扫描重连与守护拉起脚本
│   ├── bashrc / AGENTS.md                    # Termux 启动环境与设备控屏约束
│   ├── config/                               # 脱敏后的 Hermes 配置与长期记忆示例
│   ├── patches/ChatPage.tsx.patch            # Web 控制台中文输入法 keyCode=229 修复与原生输入栏补丁
│   └── skills/pad-control/
│       ├── SKILL.md                          # 控屏操作规范
│       ├── references/                       # 回环守护、虚拟屏/暗屏、远控键盘三份技术笔记
│       └── scripts/
│           ├── pad_ctl.py                    # 回环发现、压缩读屏、RapidOCR 调度、暗屏与锁屏坐标解锁
│           ├── VDisplay.java / vd.jar        # 纯反射虚拟屏、按屏 UiAutomation 导树与内存帧截图
│           ├── kb_proxy.c                    # EVIOCGRAB + uinput 前台感知键盘修饰键代理
│           └── pin_shortcut.sh               # 亮屏事件驱动防快捷键拦截重置脚本
│
└── YingtianBridge/                           # macOS 受控连接器与平板桥接端 (v1.1)
    ├── README.md                             # 连接器配置、配对、授权与日常操作步骤
    ├── cmd/bridge/                           # Go 核心子进程（由 macOS 管理端通过匿名管道托管）
    ├── cmd/role-search/                      # 离线岗位资料 JSON 快照只读检索程序
    ├── internal/tunnel/                      # 用户态 WireGuard 与平板源虚拟 IP 校验
    ├── internal/transport/                   # 双向 TLS 1.3、MCP 接口路由与 /device 硬件签名核验
    ├── internal/core/                        # openat 文件沙箱、大目录稳定分页、多文件独立分析与提案状态机
    ├── internal/downstream/                  # Seatbelt 微信单会话只读沙箱+热池、SCM 独立 PKCE OAuth 客户端
    ├── internal/rolememory/                  # 本机 PostgreSQL 只读事务岗位记忆查询与配置文件指纹缓存
    ├── mac/                                  # macOS 14+ SwiftUI 菜单栏应用、项目/工具白名单与评审中心
    ├── pad/hermes/                           # 平板单一 MCP 入口 bridge_stdio.py、分层诊断与工具目录契约
    ├── pad/native/                           # 独立包名 Pad Chat 客户端扩展（C′ 双侧车隔离与 Keystore 审批）
    ├── scripts/                              # 校验脚本 check.sh、平板原子部署与回滚脚本 pad-deploy.sh
    └── docs/                                 # 部署交接、数据安全边界、v1.1 协议契约与联合验收表
```

## 平板端常用操作

首次使用需在平板系统「开发者选项 → 无线调试」中对 `127.0.0.1` 完成一次配对（后续重启或换网无需重配），并为 Termux 开启通知权限、关闭后台省电限制。

```bash
# 自动扫描 127.0.0.1 动态 TLS 端口连接 adbd，拉起网关、面板与键盘守护
~/boot-hermes.sh

# 读取当前主屏精简控件树；加 --display vd 读取后台虚拟屏
/data/data/com.termux/files/usr/bin/python3 ~/.hermes/skills/pad-control/scripts/pad_ctl.py inspect --compact --brief

# 创建后台 2272x3408 虚拟屏并在虚拟屏内打开链接、读树、关闭
/data/data/com.termux/files/usr/bin/python3 ~/.hermes/skills/pad-control/scripts/pad_ctl.py vd
/data/data/com.termux/files/usr/bin/python3 ~/.hermes/skills/pad-control/scripts/pad_ctl.py intent --display vd --uri "https://example.com"
/data/data/com.termux/files/usr/bin/python3 ~/.hermes/skills/pad-control/scripts/pad_ctl.py inspect --display vd --compact --brief
/data/data/com.termux/files/usr/bin/python3 ~/.hermes/skills/pad-control/scripts/pad_ctl.py vd-off

# 微光暗屏保活（保持唤醒锁并压低背光）与恢复原亮度
/data/data/com.termux/files/usr/bin/python3 ~/.hermes/skills/pad-control/scripts/pad_ctl.py dark
/data/data/com.termux/files/usr/bin/python3 ~/.hermes/skills/pad-control/scripts/pad_ctl.py undark

# 在平板 Termux 本机重新编译 C 键盘代理与 Java 虚拟屏包
cd ~/.hermes/skills/pad-control/scripts
clang -O2 -o kb_proxy kb_proxy.c
javac -Xlint:-options --release 8 VDisplay.java
d8 --output vd.jar --min-api 29 VDisplay.class 'VDisplay$Callable.class'
```

如果需要自动解锁，由设备本人在平板本地创建 `0600` 权限的 `~/.hermes/secrets/pad_pin`；未配置或单次点击未解开时脚本直接返回 `HUMAN_REQUIRED`，不会重试。

## 连接器构建与测试（`YingtianBridge`）

复验环境为 Apple Silicon Mac（macOS 14+）、Xcode / Swift 6.3+、Go 1.26+、Python 3。构建 Android 调试 APK 另需 JDK 17、Gradle 8.11+ 与 Android SDK。

```bash
cd YingtianBridge

# 运行 Go 竞态测试（如本机装有 PostgreSQL，可传入 YTB_TEST_POSTGRES_BIN 跑真实只读事务测试）
go test -race -count=1 ./...

# 运行 macOS 管理端 Swift 测试与 Python 适配器/部署脚本测试
(cd mac && swift test --scratch-path ../build/swift)
python3 -I -B scripts/test_bridge_stdio.py
python3 -I -B scripts/test_pad_deploy.py
python3 -I -B scripts/check_handoff.py

# 构建本机 ad-hoc 签名的 YingtianBridge.app（产物位于 YingtianBridge/build/）
bash mac/build.sh
```

完整的三端（平板、云端 WireGuard 中转、Mac 管理端）配对、C′ 双侧车隔离（日常 `:8787` / 桥接 `:8788`）及快捷工具绑定步骤见 [YingtianBridge/README.md](YingtianBridge/README.md) 与 [YingtianBridge/mac/README.md](YingtianBridge/mac/README.md)。

## 已知边界与注意事项

- **单机适配与系统差异：** 平板端脚本针对 Xiaomi Pad 9 Pro Max（澎湃 OS 4 / Android 17）实测编写。不同品牌或 Android 版本的 `SystemUI` 锁屏视图层级、`DisplayManager` 隐藏反射签名和后台省电策略存在差异，迁移到其他机型前需先用只读命令核对。
- **权限与进程隔离边界：** 平板侧 `ytb-lab`（`:8788`）虽与日常对话（`:8787`）分离了侧车端口、令牌与配置，但两者仍运行在同一 Termux Android UID 下，不等同于操作系统多用户隔离。Mac 端开发构建采用本机 ad-hoc 签名，未做 Apple Developer ID 公证，亦未开启 macOS App Sandbox；文件访问白名单由 Go 核心通过 `openat` 实施，stdio 下游子进程通过 macOS `sandbox-exec` 限制网络与写入。
- **不包含任何运行凭据：** 仓库不提供 WireGuard 配置、TLS 配对私钥、应用签名密钥、岗位数据库或现成服务端安装脚本。中转节点只需在既有 WireGuard 上按最小 ACL 转发单个虚拟 IP 与端口，无需安装本仓库代码。
- **合规使用：** 无障碍读屏、虚拟输入与跨网桥接能力仅限设备所有人对自有设备及明确授权的目录与服务使用。

## 许可证

本项目源码与文档采用 [Apache License 2.0](LICENSE) 发布。
