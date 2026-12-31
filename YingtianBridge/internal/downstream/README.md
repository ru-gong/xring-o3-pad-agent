# Mac 端下游 MCP 客户端

平板只连接 `yingtian-bridge`。本包供 Mac 授权服务使用，网络侧不得直接接受 `Service`、`Rule`、地址、凭据或程序路径。

## 本机发现与目录检查

- `DiscoverProject(root)` 只解析项目根下的 `.mcp.json` 中的 `mcpServers`、`.vscode/mcp.json` 中的 `servers` 和 `.codex/config.toml` 中的 `mcp_servers`。JSON 需符合严格格式。每个文件上限 256 KiB，最多合并 128 个合法服务名。忽略链接及受保护服务。同名声明以明确停用为先。这个管理命令只返回项目建议名称和脱敏提示，经本机管道提供给 Mac。项目声明不能设定命令、地址、工具规则或凭据。平板不能调用此命令。

- `Discover(home)` 由 Mac 管理员手动触发，只解析 Codex 全局服务登记和 Antigravity 两个工具目录。输出名称、来源、协议和源配置启用状态。结果不包含参数、环境变量、URL 或密钥。Antigravity 目录表示曾发现服务，无法据此确认在线、协议或启用状态。未自动启动任何服务。
- `Manager.Tools` 会真正连接 HTTPS 服务或启动本机受信程序，供管理员核对定义。手动导入服务需重新填写独立地址或程序及参数。通过工具目录添加规则时保存 SHA-256 定义摘要，每次执行前重读列表核验；手动输入且未填摘要的规则没有定义变化保护。校验工具定义无法证明下游程序没有副作用，仍要核对实现与授权范围。

## 项目授权

先登记服务，再在项目里选择该服务。要给两个项目不同的数据范围，分别创建独立的服务 ID 与规则。相同服务 ID 的规则在它绑定的各项目间相同。没有规则时远端无权调用工具。

以下使用虚构服务说明固定范围。地址与目标批次仅用于说明，无法连接。

```json
{
  "id": "example-lab",
  "kind": "http",
  "url": "https://example.invalid/mcp",
  "profile": "generic",
  "timeoutSeconds": 25,
  "rules": [
    {"tool":"lookup", "mode":"read", "params":["query"], "fixed":{"project":"LAB-01"}},
    {"tool":"edit_note", "mode":"write", "params":["text"], "fixed":{"record":"LAB-01"}}
  ]
}
```

`params` 是允许来自调用者的动态参数名，仅允许标量。默认空列表。目录、账号、聊天对象等必须由 Mac 使用 `fixed` 给定，不允许调用者覆盖。此策略不能替代下游原有的鉴权和业务校验。固定参数会进入评审差异，禁止放密钥。写操作在上层创建变更提案，完成评审和本人确认后，只有 Mac 本地执行器才可以调用 `Manager.Call(...,"write")`。本包不自行签发批准。收到未知结果不得自动重放。

## 隔离和已知限制

- 每个 MCP 会话独立初始化，每次调用重读工具列表并只执行一项。按管理器和服务 ID 串行。微信档案在同一管理器内共享一条队列。超时包含排队，默认 25 秒，最长 120 秒。目录上限 16 页、512 个工具和 2 MiB。参数上限 64 KiB。单条响应上限 2 MiB。仅返回文本及结构化结果，不转发服务器请求、回调、附件、资源读取、模型采样或执行界面。签名令牌字段和反射的原始 Token 会触发拒绝，但不保证识别任意格式编码的敏感内容。
- HTTPS 每次调用创建独立客户端，仅在本次调用内复用连接，清理会话后关闭空闲连接。无代理、Cookie Jar 或跳转。仅向登记地址发送连接器独立 Bearer。指定 `caPem` 时仅信任该 CA，保留主机名验证。支持 [MCP 协商及 Streamable HTTP](https://modelcontextprotocol.io/specification/2025-11-25/basic/transports)（POST 的 JSON 或 SSE 响应），发起 2025-11-25 协商，兼容 2025-06-18、2025-03-26 及 2024-11-05 格式的初始化。不支持依赖旧式 SSE GET 通道或仅支持新无握手规范的服务。
- stdio 仅启动管理员登记的绝对程序路径，不通过 shell。每个进程使用独立临时目录、最小环境和子进程组，结束时只回收自己启动的进程组及临时目录。macOS 上强制使用系统自带的 sandbox-exec，禁止网络、Apple Events、其他进程信号和临时目录外的文件写入。仅额外允许写 /dev/null 与微信专用审计目录。系统缺少该程序、配置失败或其他平台时拒绝启动，不提供放宽开关。**仅运行已审核的本机程序**。此策略不构成文件读取白名单，程序仍可能读取同一 macOS 用户可访问的数据。sandbox-exec 属旧接口，目标系统升级后应重新验证。依赖真实用户 HOME、外部工作目录写入能力、代理或联网的工具需要独立适配。联网服务请选择独立 HTTPS 配置。禁止将凭据写在参数或路径中。
- 只有微信 stdio 可以复用进程。每个管理器最多保留一个，空闲 60 秒后回收。服务 ID、来源摘要、命令、参数或审计路径变化时先清理旧进程。快捷绑定每次复核本机来源，热会话重新核对工具定义。调用异常、取消、超时或管理器重置时回收进程组和临时目录。
- 微信只允许 `local-wechat-readonly` 的受限消息查询及网关状态检查。消息类调用要求固定一个非空的 `chat` 或 `talker`。后端的严格只读标志保留，元数据审计隔离到用户配置目录下的 `YingtianBridge/Audit/Wechat/read.jsonl`。需要使用已获许可、能在独立环境工作的本机网关。不读取真实聊天做兼容性自检。不得回退至客户端界面。
- SCM 仅允许 `scm_get_current_capabilities`、`scm_search_materials`、`scm_get_bom_context`、`scm_get_material_context`、`scm_list_business_objects` 和 `scm_describe_operation`。查询仍会有 SCM 自身审计和配额。拒绝 `scm_get_operation_plan`，它可能修改过期草稿。拒绝直接调用 SCM 准备和提交工具，业务侧确认不能由通用代理替代。
- 不直接接入正式岗位记忆服务（`*-agent-memory`）、运行时脚本工具、全局操作或桌面控制。岗位资料可用 [独立只读索引](../rolememory/README.md) 或 [离线岗位检索](../../cmd/role-search/README.md)。不冒用固定会话 ID，无自动回填、标已读或企业记忆写入。
- 下游在服务端仍可能共享 CPU、数据库、审计、额度或业务记录。不要把独立进程和会话当作数据库隔离。真实业务开放前需验证各服务的并行稳定性及后续 Mac 调用。

## 独立 SCM OAuth

只在 Mac 本机显式发起。SCM URL 必须是 `https://host[:port]/mcp`，仅信任同源保护资源与授权服务元数据、注册、授权和令牌端点。注册标准 public native client，要求 PKCE S256 和随机单次 state。授权回调必须精确匹配 `http://127.0.0.1:<port>/callback` 或 IPv6 loopback 等价地址。优先使用只读 scope。服务端策略必须允许指定回调。

1. `BeginOAuth` 接收已验证的地址和本地回调。ClientID 为空时，向该 SCM 服务动态注册一个独立客户端，这一步会在 SCM 产生登记。后续保留新 ClientID 和对应回调，勿填写其他工具的凭据。
2. 通过用户自己的会话完成同意流程。`Complete` 校验完整回调，十分钟内仅允许交换一次。返回的令牌对由 Mac 管理层独立管理。禁止将令牌交给 Hermes。
3. `Refresh` 只对连接器自己的授权执行一次轮换。管理层需对该授权串行操作并替换旧令牌。遇到不明结果、保存失败或授权失效时重新授权，不重放旧令牌。

## 离线测试

在模块根执行 `go test -race ./internal/downstream ./cmd/role-search ./internal/transport`。测试用临时 JSON、测试进程、回环 HTTPS 和动态证书完成，不需要公网、已有 MCP 服务、真实 OAuth 令牌、业务账号或系统级 VPN。

## 快捷配置

Mac 管理管道的 memory_roles、memory_preset、wechat_choices、wechat_preset、scm_preset、scm_rules 和 scm_* 授权命令不在平板 MCP 目录。项目只向平板列出已绑定服务、查询名、可用参数和可选显示名。岗位和微信的服务标识绑定项目及固定范围，阻止其他项目沿用。快捷服务不参加导入预选或批量沿用。

- memory_search 为连接器内部只读适配器。拒绝启动原正式服务或转发原始调用。参数仅 query 与 limit。
- 微信按本机全局登记及固定环境启动沙箱进程，复核程序、策略、账号配置元数据和工具摘要。Mac 会话查询只用会话索引。平板仅有 wechat_search_messages 和 wechat_search_with_context，固定 talker，允许 keyword、after、before、limit。结果剔除原始标识，逐项及嵌套上下文核对会话，不转发原始文本镜像。
- SCM 快捷服务只认全局 scm-local 的 HTTPS /mcp 端点。独立 read 授权，与上面的人工配置白名单相比移除 scm_get_current_capabilities，限制标量参数，对目录取交集并锁定摘要。服务停用、地址或定义改变时拒绝调用。授权、配额与审计仍由 SCM 管理。
