# 代码需求与接口约定

## 目标和范围

在不把整台 Mac 加入平板可访问局域网的前提下，让 Hermes 查询指定项目、调用单独开放的 MCP 和请求独立分析。变更以提案进入 Mac，先独立评审，再由本人确认，最后由受控执行器完成。正常浏览不把临时分析写进项目、已有 Agent 的记忆或正式会话。

当前实现以一台 Mac、一台已配对平板、一个已有 WG 中转为边界。Mac 运行时需在线且未睡眠。没有远程桌面、SSH 操作入口、通用终端、任意代理、全盘文件服务或云端项目副本。正式 Agent 会话不接受远程接管。临时分析使用独立上下文，有效范围为本次输入、可选授权文件、项目规则和本次任务历史。已有岗位资料可用[独立只读索引查询](../internal/rolememory/README.md)或离线快照。

## 需求、源码与验收映射

| 编号 | 必须保持的行为 | 负责代码 | 最低验证 |
| --- | --- | --- | --- |
| R01 | 默认远程关闭。管理操作只走匿名管道。配置异常后不继续使用旧权限。本人可立即断开 | [SwiftUI](../mac/Sources/YingtianBridge/Dashboard.swift)、[管理子进程](../cmd/bridge/main.go) | M01、M04、J07 |
| R02 | 用户态 WG 仅监听内层单 IP 与单端口，来源只允许指定平板。不得建立系统隧道或改写主机默认路由 | [隧道](../internal/tunnel/tunnel.go)、[校验](../internal/tunnel/config.go) | G01–G10、本机三节点测试 |
| R03 | 平板沿用系统 WG。端到端双向 TLS 1.3，证书绑定 Mac IP，服务端另核对配对叶证书。WG 中转不持有应用密钥 | [证书](../internal/transport/tls.go)、[Python 适配器](../pad/hermes/bridge_stdio.py) | P03、G08–G09、J01 |
| R04 | Hermes 只新增一项 MCP。工作台直接调用同一受控服务。聊天与本机侧车连接单独验证 | [配置示例](../pad/hermes/config.example.yaml)、[聊天路由](../pad/native/app/src/main/kotlin/dev/rugong/hermeschat/ChatController.kt)、[工作台](../pad/native/app/src/main/kotlin/dev/rugong/hermeschat/BridgeSheet.kt) | P04–P08、J02 |
| R05 | 项目逐个导入。已启用、路径范围、文件身份和单次模式均合法才允许读取。受限 Git 视图不运行仓库脚本 | [文件](../internal/core/files.go)、[Git](../internal/core/git.go) | J01–J03、目录替换及链接测试 |
| R06 | 导入时识别关联名称或手动发现，服务、工具、允许参数、固定参数和读写模式均显式授权。独立初始化、超时和队列，拒绝权限外调用 | [下游策略](../internal/downstream/policy.go)、[会话](../internal/downstream/client.go)、[岗位快照](../cmd/role-search/README.md) | M05、J04、模拟 HTTPS 和 stdio |
| R07 | 独立分析和评审不复用正式工作目录、会话或用户环境中的 API Key。评审不具备执行权 | [模型](../internal/core/model.go)、[评审界面](../mac/Sources/YingtianBridge/WorkPage.swift) | M06、J05–J06 |
| R08 | 所有变更先评审，后本人确认。拒绝过期、已使用、内容错配、权限变化和规则变更。写入后须回读或留待核实 | [状态机](../internal/core/actions.go)、[加密记录](../internal/core/engine.go)、[平板审批](../pad/native/app/src/main/kotlin/dev/rugong/hermeschat/Bridge.kt) | P09–P10、J06–J07 |
| R09 | 只交付源码和脱敏测试数据。开发包独立包名、独立签名，无内置侧车凭据。令牌和设备密钥不进入构建或仓库 | [Termux 构建](../pad/native/build.sh)、[Gradle](../pad/native/app/build.gradle.kts)、[本机打包](../scripts/package.sh) | P06–P07、J08 |

## 网络与协议

1. [Hermes 适配器](../pad/hermes/README.md) 从标准输入按行读取 JSON-RPC 2.0。启用 `--local-catalog` 时由平板本地应答初始化、ping 和固定目录，不缓存任何项目数据。每次业务调用经已有 WG 路由向同一 Mac 私网地址发一个 HTTPS POST，不走代理，不自动重放。正式使用的四份配对材料要来自同一批次。探测请求 `server/discover` 在本地返回 `-32601`，通知不回包。适配器使用 15 秒连接超时，发送请求后切到 125 秒读超时。Hermes 配置的 `timeout` 为 130 秒，外层超时可能先于读超时。模型分析或评审返回任务 ID 后另行查询。
2. [Mac MCP 服务](../internal/transport/mcp.go) 只接受 `/mcp` 和 `/device`。无认证、浏览器 Origin、查询串、错误请求类型或超限请求会拒绝。MCP 实现为供专用客户端使用的无状态工具子集，支持初始化、通知、ping、工具枚举与调用，不提供资源订阅或任意回调。协商版本包括 2025-03-26、2025-06-18、2025-11-25。
3. `/device` 仅面向独立审批界面，支持 challenge 与 signed。持有平板 mTLS 凭据的进程可能访问该路径，执行仍必须持有已在 Mac 登记的独立签名密钥并给出有效签名。没有在 Hermes 工具目录中提供批准、配置或撤销网络的管理方法。
4. 中转仅保留平板源地址转发，按[网络手册](grok-wg.md)维护路由与 ACL。不要更改协议栈以接受 NAT 后的服务器地址。Mac 的 WG 公钥、TLS 设备证书和审批公钥不得互相替代。

## MCP 工具清单

下表为 20 项。以运行时 `tools/list` 的 `inputSchema` 为准。每个工具均可带可选 `mode`，值为 `auto`、`A`、`B`、`C`。除 `project_list` 外均需 `project`，使用 Mac 界面生成的 ID。下表省略这两个通用字段。不要添加未声明字段。单次模式由调用方声明，Mac 权限才是不能被调用方扩大的范围。

| 工具 | 其余必填字段 | 作用和可选项 |
| --- | --- | --- |
| project_list | 无 | 已启用项目，不返回本机绝对根路径 |
| project_info | 无 | 授权目录、默认模式、分析和提案状态 |
| project_tree | 无 | A，一层目录，可选 path、limit |
| project_read | path | A，UTF-8 文本和 SHA-256 |
| project_search | query | A，可选 path、limit，有扫描上限 |
| project_git_status | 无 | A，授权范围内已跟踪文本相对暂存区的变化 |
| project_diff | path | A，单文件对暂存区差异 |
| capability_list | 无 | 已开放的服务、工具、读写级别和动态参数，可选 scope 为本人确认的平板显示名 |
| capability_query | service、tool、arguments | B，仅已授权的读调用 |
| capability_propose | service、tool、arguments、requestId | B，创建工具变更提案，可选 title |
| agent_list | 无 | 已开放的临时分析能力 |
| agent_analyze | text、requestId | C，新任务，可选一个 path |
| agent_continue | id、version、text | C，追问已完成的分析 |
| proposal_create | path、content、requestId | A，完整目标文本，可选 title |
| proposal_revise | id、version、text | 完整替换草案或工具参数的 JSON 文本，重新评审 |
| review_discuss | id、version、text | 补充意见并重审 |
| review_request | id、version | 请求重新评审 |
| task_list | 无 | 当前项目的任务摘要 |
| task_status | id | 查询完整详情。不要传 version |
| task_cancel | id、version | 取消可取消的任务，不能反向撤销已发送的写操作 |

工具成功时解析 `result.content[0].text` 内的 JSON。先检查 HTTP 状态、JSON-RPC 错误和 `result.isError`，不能只看 HTTP 200。新任务标识为 8–64 位字母、数字、下划线或连字符。在同一作用域内查询原任务，网络状态不明时禁止换标识重试。变更请求必须等待独立评审和本人确认，`approved` 表示等待本人，`completed` 才是执行器报告完成，`uncertain` 必须停下核实。详见[状态规则与残余风险](评审与数据边界.md)。

## 修改与测试门槛

- 变更工具名、参数、协议或审批签名时同步修改 Go、Python、Kotlin、相关 Swift 界面、[共享签名样本](../pad/native/app/src/test/resources/approval.json) 和验收脚本。只改提示词不能替代服务端检查。
- 改权限或增加一个下游工具时同时写正向、越权、定义漂移或副作用拒绝测试。服务共享的额度、日志、工作目录、锁和业务数据库需要单独核验。禁止直接转发正式 Agent 记忆写入或业务侧确认。见[下游限制](../internal/downstream/README.md)。
- 改变写入路径必须复测并发确认、原文或规则变化、过期、重复请求、断线、进程恢复及未确认结果。禁止用自动重试修复未知写入结果。改动网络栈需在本机运行三节点回环竞态测试，再按 G 系列实测。
- 在 Mac 运行 `bash scripts/check.sh`。不可将本地开发测试等同于设备验收。平板只执行 P 任务及协同用例，服务器只执行 G 任务及必要的协同观察。设备专用参数、密钥和交接证据不进入仓库。

平台约定可查 [Android 应用 ID 与命名空间](https://developer.android.com/build/configure-app-module)、[Android Keystore](https://developer.android.com/privacy-and-security/keystore) 和 [WireGuard 对端路由](https://www.wireguard.com/)。


## R06 只读快捷工具验收

M05、J04 额外检查本机入口、目录和受控查询。仅给合成项目绑定单一岗位或会话。验证仅授权项目能看到显示名，管理命令、内部标识、查询范围变更、定义漂移及写提案均被拒绝。无目录时只有已绑定的快捷只读服务可以启用，禁止读取文件、Git、任务内容、独立分析或写入。SCM 验证独立授权、五类白名单及服务切换拒绝。微信验证消息和嵌套上下文都属于锁定范围。岗位记忆应以私有临时 PostgreSQL 用例复核只读事务和检索日志无新增。运行完整脚本时指定可信 PostgreSQL 18 的 `YTB_TEST_POSTGRES_BIN` 或使用默认 Homebrew 位置。
