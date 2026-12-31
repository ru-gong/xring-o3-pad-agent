# 玄戒连接器 · Yingtian Bridge

开发版 1.1.0-dev。在 Mac 上逐个开放项目和 MCP 工具，供平板端 Hermes 使用。Mac 在应用进程内运行 WireGuard，平板继续使用系统级 WireGuard，云端中转节点继续负责三层转发。本目录包含客户端、Mac 服务、策略引擎、评审和测试。没有服务器安装脚本。

开发版 Pad Chat 0.4.2 使用 [C′ 隔离方案](docs/hermes-pad.md)。日常侧车保留 8787，实验侧车固定在回环 8788，只有 `ytb-lab` 加载 Mac MCP。升级前请先核实旧配置已撤出默认 profile。

**从这里接手** · [部署总控与交接顺序](docs/deployment.md) · [代码要求](docs/requirements.md) · [三端验收与回报模板](docs/acceptance.md)

| 谁执行 | 对应任务书 | 本轮目标 |
| --- | --- | --- |
| 平板 Hermes | [P01–P12 平板部署与测试](docs/hermes-pad.md) | 从本私有仓库取固定提交，部署专用 MCP，验证独立 APK、普通聊天和原版回归 |
| Grok Bot | [G01–G10 云端中转服务器与 WG](docs/grok-wg.md) | 从 Mac 项目目录读取同一版本，按现网增量配置，验证路由、ACL 与回退 |
| Mac 负责人、设备本人 | [M 系列准备与 J 系列联合验收](docs/acceptance.md) | 准备配对、合成项目、工具与审批，核对前后结果 |

本仓库记录源码与隔离验证，实际部署状态以各端同版本的交接记录为准。先记录 [开发验证基线](docs/验证报告.md)，再单独填写实机结果。仓库不包含应用签名私钥、设备凭据或生产配置。

## 日常使用

1. 在 Mac「项目」中点「导入项目…」，用下拉菜单选择子目录，点「添加此目录」。也可手动补充相对路径。新项目初始关闭，文件范围为空。
2. 在「只读快捷绑定」选岗位记忆、微信或 SCM。只使用这三类工具时，文件范围可留空，保留自动选择、关闭分析与提案并清空评审规则。其他工具查看「项目关联的 MCP」。导入时只把符合条件的同名只读服务勾进草稿。其余已登记服务可核对清单后批量绑定，未登记服务需完成一次独立配置。打开所需项目，认证应用后核对工作台，再单独开启远程访问。
3. 平板打开原有 WG，在「Hermes · 玄戒开发版」新建对话，点「Mac」→「项目与模式」→「连接并刷新项目」。选择项目和模式，按需勾选「只用于下一条普通消息」，点「在 Hermes 对话中使用」。工作台也能直接核对资料。
4. 变更只提交提案。在 Mac「评审中心」核对差异、规则和独立意见，讨论或修订会使旧批准失效。本人只确认一次。断网先查原任务和回执。
5. 完成后立即断开。临时策略在**退出应用**后恢复常用策略，关闭窗口会保留菜单栏进程。正式项目逐个授权。详见 [Mac 使用说明](mac/README.md) 和 [平板故障排查](pad/hermes/README.md)。

## 链路

```text
Pad Chat 普通对话 → 平板本机侧车 → Hermes → yingtian-bridge（stdio）
                                                │
Pad Chat 的 Mac 工作台 ──────────────────────────┤
                                                ↓
            平板系统 WG → 云端现有 WG 中转 → Mac App 内嵌 WG
                                                ↓
           TLS 1.3 双向证书验证 → /mcp   或   /device
                                   ↓            ↓
                   项目白名单与工具授权       本人签名验证
                                   ↓            ↓
          项目文件    MCP 工具    独立分析    提案队列
                                                     ↓
                             独立评审 → 本人批准 → 受控执行 → 回执
```

Mac 的管理通道走应用与子进程之间的匿名管道。没有向局域网提供 TCP 管理接口。WG 内只监听一个虚拟 IP 和端口，限制来源为指定平板的 WG 地址。中转节点可见通信元数据，业务内容由端到端 TLS 保护。Mac 不接管系统路由、DNS 或其他应用流量。开启 SCM 单独授权时会另开一个短时本机回环回调端口。

## 操作和授权

1. Mac 通过菜单栏打开「设备与网络」，填写独立的 Mac WG 地址、对端公钥及端点、平板 WG 地址。首次手动运行后远程访问默认关闭。中转必须认可 Mac 对端、允许相应路由并保留平板源地址，平板的系统 WG 还需覆盖 Mac 虚拟地址。实际部署前须核对这些前提。仅显示中转握手不能证明平板可达。
2. 打开「项目」并逐项选择授权范围。新项目需明确选择目录。旧版保存的整项目授权保持有效，添加子目录后改为只开放列表中的目录。禁止导入整个主目录、文稿目录或互相包含的项目。
3. 已有项目可点「识别关联 MCP」后查看「绑定全部关联…」，也可用「沿用其他项目…」批量选取。只绑定配置了工具规则的服务。访问下游工具目录和实际调用可能消耗额度并产生对方日志。共享服务使用相同规则，要分离数据范围请分别配置。
4. 在「Agent」配置受信任的可执行文件，或清空该字段并填写模型名和连接器专用 API Key。Codex 走临时 HOME 和独立进程，Responses 走无工具的独立请求。自定义程序协议见 [评审与数据边界](docs/评审与数据边界.md)。不会续接已有桌面 Agent 的正式对话。
5. 在 Mac 签发配对材料并应用策略。Mac 仅保存服务端私钥和客户端公钥证书。导出的四个文件含平板端明文私钥，须私密交付、妥善清理。平板接入方式见 [Hermes 端说明](pad/hermes/README.md)。如需平板本人批准，另由 Pad Chat 使用 Android Keystore 生成审批密钥，将公钥当面核对并在 Mac 登记。未登记或强生物认证不可用时由 Mac 本人确认。
6. 配置经本机认证并应用后，再手动开启远程访问。修改授权后须应用才生效。菜单栏的「立即断开远程访问」可切断远端入口。已经发给下游的动作可能仍有结果，断开后需核对回执。

### 工作模式

| 平板选择 | 可做的事 | Mac 实际约束 |
| --- | --- | --- |
| 自动选择 | Hermes 按需组合已授权能力 | 每次调用重新验证 |
| 项目文件 | 目录、文本、搜索、Git 状态与差异、文件提案 | 项目目录白名单，单个 UTF-8 文件至多 128 KiB，修改需双重确认 |
| MCP 工具 | 查看已授权能力、查询、提交工具变更提案 | 项目绑定、工具和参数规则，变更需双重确认 |
| 独立分析 | 向独立任务提问、追问，可附一份授权文件 | 按项目开启，只提供给定材料、可选规则和本次上下文 |

平板可指定下一条消息或本会话。恢复或切换对话会清空选择。这个选择是对 Hermes 的工作指令，Mac 会检查单次请求所报的模式。客户端仍可以为另一次调用另选模式或已开放的项目。要硬性限制范围，请在 Mac 仅开启对应项目、目录和工具。MCP 没有直接批准、启动 WG、改策略或任意命令执行工具。

### 开发与复验

- [mac/](mac/README.md) 是 macOS 14+ SwiftUI 工作台、菜单栏、项目、工具和评审中心。
- [cmd/bridge/](cmd/bridge/main.go) 是 Go 子进程。[internal/tunnel/](internal/tunnel/README.md) 是用户态 WG，[internal/transport/](internal/transport/mcp.go) 是 MCP 与签名接口，[internal/core/](internal/core/actions.go) 执行项目授权与提案状态机。
- [internal/downstream/](internal/downstream/README.md) 支持独立 HTTPS 和 stdio 客户端、受限的 SCM 与微信策略。[岗位记忆](internal/rolememory/README.md) 可独立只读查询本机已生效资料。[cmd/role-search/](cmd/role-search/README.md) 仅检索经授权的岗位资料快照。
- [pad/native/](pad/native/app/src/main/kotlin/dev/rugong/hermeschat/BridgeSheet.kt) 基于 [ru-gong/yingtian-pad-agent 的平板源码](https://github.com/ru-gong/yingtian-pad-agent/tree/e748a9a707dd1b847cce9f76bad015367ad6d1c1) 独立开发。调试包名为 `dev.rugong.hermeschat.bridge.dev`，不复用已装应用私有数据。保留上层原归档。
- [pad/hermes/](pad/hermes/README.md) 含新的单一 MCP 入口、配置片段和 Hermes 使用说明。无需在服务器另跑 MCP。

复验环境为 Apple Silicon、Xcode 和 Swift 6.3.3、Go 1.26.5、Python 3、JDK 17、Gradle 8.11.1、Android SDK 36、Build Tools 35.0.0。准备已有工具链，设置 `JAVA_HOME`、`ANDROID_HOME` 和指向 Gradle 可执行文件的 `GRADLE_BIN`。在本目录运行下列命令即可重跑测试、构建及打包。首次构建可能从依赖仓库取包。脚本没有安装、配对或发布动作。

```sh
bash scripts/check.sh
```

构建产物在 `build/` 中，包含 Mac 应用压缩包、独立包名的 Pad Chat 调试 APK、Hermes 适配器、完整源码压缩包和 SHA-256 清单。Mac 包仅本机 ad hoc 签名，未做发行公证。Android 包仅供开发验证。
