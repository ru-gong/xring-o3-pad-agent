# Grok Bot 交接手册 · 云端服务器 WireGuard 中转

先读[部署总控](deployment.md)，完成后按[通用验收](acceptance.md)回报。Grok Bot 只负责云端中转指定实例上**现有 WG 的单个新增 Mac 对端、必要的主机路由和最小访问规则**。从 Mac 项目目录读取本文，所有服务器命令只在经授权的目标 Linux 网络命名空间内执行。未进入相应变更阶段时停在只读预检。本文没有记录任何线上实例、密钥或已完成的变更。

目标路径为平板系统 WG → 云端已有 WG 接口 → Mac 连接器内嵌 WG → 双向 TLS 1.3。平板向 Mac 虚拟地址的同一 TCP 端口发起 `POST /mcp` 和 `POST /device`。中转只做三层转发，无需安装连接器、终止 TLS、配置反代或开放第二个端口。不要改动 Mac、Pad、已有对端、SSH 管理入口或用户项目。禁止重建、重启 WG，禁止清空规则、开放全网段或将服务端口映射至公网。

## G01 · 对齐范围和参数

通过总控指定的受控渠道核对下表。尖括号均为待替换字段，不能直接运行。真实值只在受权操作会话使用。不得索取 WG 私钥、PSK 原文、SSH 私钥、云凭据、配对包、客户端证书密钥、签名密钥或项目内容。不得将配置、命令输出或密钥写回项目、聊天、截图、工单和命令历史。

| 字段 | 来源与用途 |
| --- | --- |
| 实例别名、地域、变更窗口、既有管理入口及回退负责人 | 总控核对云端中转实例、账号及带外恢复路径。记录变更编号 `<CHANGE_ID>` |
| `<WG_IF>`、管理器、配置来源、路由表 `<RT_TABLE>`、防火墙管理方式 | 中转本机核对实际名称及管理归属。不可假定 wg0、main 或防火墙后端 |
| `<HUB_ENDPOINT>`、`<HUB_PUB>` | 中转交给 Mac 负责人的现有可达域名或 IP 加 UDP 端口、接口公钥。IPv6 端点加方括号。若有已有公网映射，区分公网端口和本机监听端口 |
| `<PAD_IP>`、`<PAD_PUB>` | 平板负责人确认现有 WG 单地址和对端公钥或可核验指纹。仅提供指纹时，由中转核对后代入完整公钥。确认 Termux 和 Pad Chat 都经过系统 WG |
| `<MAC_IP>`、`<MAC_PUB>` | 共同选定尚未占用且已被 Pad 现有分流覆盖的私网地址。Mac 负责人在应用内生成独立 WG 密钥，仅交付公钥。不得使用 TLS 证书或平板审批公钥代替 |
| `<MCP_PORT>`、MTU、保活秒数、是否要求额外 PSK | 确认 Mac 实际值。界面默认 TCP 8443、MTU 1280、保活 25 秒。Go 核心收到 MTU 0 才用 1380。此流程不交接 PSK，如组织要求 PSK，交由既有密钥托管流程处理，未就绪暂停 |

选定一个地址族。Mac 和 Pad 必须为不同单地址，优先沿用已有 RFC 1918 IPv4，IPv6 使用 ULA。Mac 地址也决定 TLS 证书的 IP SAN。不要使用 `100.64.0.0/10`、公网地址或测试样例代替。Mac 应用的 `address` 对应 MAC_IP，`clientIP` 对应 PAD_IP，`peerPublicKey` 对应 HUB_PUB，`endpoint` 对应 HUB_ENDPOINT，`port` 对应 MCP_PORT。参数以 [Mac 界面](../mac/Sources/YingtianBridge/Models.swift)、[隧道校验](../internal/tunnel/config.go)、[配对校验](../internal/transport/tls.go)和[平板地址校验](../pad/native/app/src/main/kotlin/dev/rugong/hermeschat/BridgeProtocol.kt)为准。

## G02 · 只读确认接口、地址与现有业务

在已授权的服务器会话执行。第一组变量只放已核对的非密参数。IPv6 时将 `-4`、`32` 同时换为 `-6`、`128`。示例按已有管理员会话编写。没有权限时回报缺项，不安装工具。

```sh
set +x
umask 077
WG_IF='<WG_IF>'
MAC_IP='<MAC_IP>'
PAD_IP='<PAD_IP>'
MAC_PUB='<MAC_PUB>'
PAD_PUB='<PAD_PUB>'
RT_TABLE='<RT_TABLE>'
AF=-4
HOST_BITS=32
MAC_CIDR="${MAC_IP}/${HOST_BITS}"

wg show interfaces
wg show "$WG_IF" public-key
wg show "$WG_IF" listen-port
ip -brief address show dev "$WG_IF"
wg show "$WG_IF" allowed-ips | awk -v m="$MAC_PUB" -v p="$PAD_PUB" '
  $1==m {print "MAC",substr($0,index($0,$2))}
  $1==p {print "PAD",substr($0,index($0,$2))}'
```

任一查询报错不得把空结果视为公钥可用。以上筛选只核对两个对端。还要在服务器本地用地址分配台账和 `wg show "$WG_IF" allowed-ips` 核对**全部**现有前缀，结果只回报冲突与否。确认 Pad 源地址唯一归属已核验对端，MAC_IP 未落入其他对端的任何授权前缀，未被主机、VPC、容器、其他隧道或保留地址占用。公钥已登记且地址完全一致时按现状复核，跳过新增，禁止重复追加。公钥复用、地址冲突、Pad 未覆盖目标或无法确认身份时停止。不要使用 `wg showconf`、`wg show ... dump`、全量导出和包含私钥或 PSK 的查询。[WireGuard 对端选择及源地址校验](https://www.wireguard.com/)与[wg 命令手册](https://git.zx2c4.com/wireguard-tools/plain/src/man/wg.8)说明了前缀与公钥的绑定和各输出字段。

## G03 · 只读确认路由、转发和安全组

```sh
ip "$AF" rule show
ip "$AF" route show table "$RT_TABLE"
ip "$AF" route get "$MAC_IP" from "$PAD_IP" iif "$WG_IF"
ip "$AF" route get "$PAD_IP" from "$MAC_IP" iif "$WG_IF"
sysctl -n net.ipv4.ip_forward
sysctl -n net.ipv6.conf.all.forwarding
```

- 按所选地址族判断转发是否已启用。核对接口级转发、策略路由、反向路径检查、同接口转发限制和已有 NAT。用[路由查询](https://man7.org/linux/man-pages/man8/ip-route.8.html)核对双向真实查表路径，必要时计入已有标记。缺少目标主机路由可按 G05 补齐。若目标指向其他业务路由、转发停用或需调整全局内核参数，先停止并报总控。[Linux 内核文档](https://docs.kernel.org/networking/ip-sysctl.html)说明切换 IPv4 转发可能重置其他参数。
- 仅用现场管理器检查有效 INPUT、OUTPUT、FORWARD、NAT、规则顺序、连接跟踪和流量卸载。原生 nftables 可在受控终端查看 `nft -a list ruleset`，仅记录相关链名、顺序、计数和基线编号。确认两个方向均不经源或目的地址转换，尤其排除同接口转发上的 MASQUERADE。存在覆盖全部 WG 的 NAT 时，只能在原管理器的对应链中设计该流的精确豁免，未核准豁免前不要启用对端。
- 只读核对云平台安全组、主机公网策略及已有端口映射。沿用现有 WG UDP 入口。不得添加公网 TCP 8443 或实际 MCP 端口、放宽 UDP 来源或增加公网映射。若已有来源限制不覆盖 Mac 出口，记录阻塞并回总控。遵循云主机安全组最小权限原则。
- 记录已有 Pad 正常业务的脱敏基线、管理通道可用性、变更前配置版本、相关路由和 ACL 的归属。提前写好仅撤销本次增量的逆向清单。无稳定配置来源、无回退入口或有并行变更时停止。

## G04 · 先落实最小访问规则

确认进入变更窗口后，先在原防火墙管理器里处理限定到 MAC_IP 的流量，再添加 peer。下表只针对本次专用地址。所有无关流量继续原策略。

| 方向 | 限制 |
| --- | --- |
| PAD_IP → MAC_IP | 进出均为 WG_IF，仅 TCP 目的 MCP_PORT，允许平板发起的 SYN 和该连接后续已建立流量 |
| MAC_IP → PAD_IP | 进出均为 WG_IF，仅 TCP 源 MCP_PORT、连接跟踪确认是已建立会话的应答方向 |
| 其他涉及 MAC_IP 的转发 | 拒绝，包括其他 peer、其他端口、Mac 主动发起、通向 VPC 和互联网 |
| 中转主机自身与 MAC_IP | 拒绝内侧主机访问。现有外层加密 UDP 和管理流量不受影响 |

以下仅适用于已有 **原生 nftables、inet 表、同一 WG 接口、IPv4、连接跟踪启用** 的场景。表名、链名和插入锚点均须替换。选在必需的安全检查之后、现有宽泛放行和默认拒绝之前，避免被已有同网段放行、ESTABLISHED 快速路径或流量卸载绕过。没有合适锚点时在原管理器实现等价策略。IPv6 将地址匹配的 `ip` 换为 `ip6`。若由 firewalld、iptables、面板或配置系统管理，沿用该管理器，不叠加第二套后端。

```nft
create chain inet <TABLE> ytb_mac
add rule inet <TABLE> ytb_mac iifname "<WG_IF>" oifname "<WG_IF>" ip saddr <PAD_IP> ip daddr <MAC_IP> tcp dport <MCP_PORT> ct direction original ct state new tcp flags & (syn | fin | rst | ack) == syn counter accept
add rule inet <TABLE> ytb_mac iifname "<WG_IF>" oifname "<WG_IF>" ip saddr <PAD_IP> ip daddr <MAC_IP> tcp dport <MCP_PORT> ct direction original ct state established counter accept
add rule inet <TABLE> ytb_mac iifname "<WG_IF>" oifname "<WG_IF>" ip saddr <MAC_IP> ip daddr <PAD_IP> tcp sport <MCP_PORT> ct direction reply ct state established counter accept
add rule inet <TABLE> ytb_mac counter drop
insert rule inet <TABLE> <FWD> handle <FWD_ANCHOR> ip daddr <MAC_IP> counter jump ytb_mac comment "ytb-<CHANGE_ID>-to"
insert rule inet <TABLE> <FWD> handle <FWD_ANCHOR> ip saddr <MAC_IP> counter jump ytb_mac comment "ytb-<CHANGE_ID>-from"
insert rule inet <TABLE> <IN> handle <IN_ANCHOR> iifname "<WG_IF>" ip saddr <MAC_IP> counter drop comment "ytb-<CHANGE_ID>-in"
insert rule inet <TABLE> <OUT> handle <OUT_ANCHOR> oifname "<WG_IF>" ip daddr <MAC_IP> counter drop comment "ytb-<CHANGE_ID>-out"
```

确保专用链名未占用。只在服务器管理器的受保护暂存区生成不含密钥的增量，先用 `nft -c -f <增量文件>` 检查，再用 `nft -f <增量文件>` 单批次应用。应用前重核锚点，应用后回读新增规则及实际 handle，核对所有 hook 和计数。一个链的 accept 仍可能被后续链拒绝。语法、锚点和规则顺序以[现场版本与 Netfilter 手册](https://netfilter.org/projects/nftables/manpage.html)为准。不要将运行时 handle 当作持久标识。

## G05 · 单个对端和精确主机路由

确认访问规则已生效且地址无冲突。交给现有配置管理器的唯一 WG 增量如下。IPv6 将前缀改为 /128。保留原接口及 Pad 对端，禁止复制整份 wg 配置。

```ini
[Peer]
PublicKey = <MAC_PUB>
AllowedIPs = <MAC_IP>/32
```

中转从 Mac 主动握手学习外层地址，无需给该对端写死 Mac 的公网 Endpoint。不要把 PAD_IP 放进这个新对端。Mac 连接器已将其唯一中转 peer 的内侧允许地址收窄到 PAD_IP，另有 TCP 来源校验，参见[实现](../internal/tunnel/tunnel.go)。保留 Mac 主动保活，[官方说明](https://www.wireguard.com/quickstart/)解释了 NAT 映射与保活间隔。

如现场采用独立运行时更新，只有在公钥确属全新、未使用额外 PSK、原管理器允许、且未自动下发时，才执行第一行。第二行仅供缺失专用路由且确认需手工添加时单独执行。已有正确的 WG 直连或主机路由直接复用。

```sh
wg set "$WG_IF" peer "$MAC_PUB" allowed-ips "$MAC_CIDR"
ip "$AF" route add "$MAC_CIDR" dev "$WG_IF" table "$RT_TABLE"
```

禁止 `route replace`、覆盖已有 peer 的 AllowedIPs 或改动默认路由。再次执行 G02、G03，两个方向必须从 WG_IF 进入并由 WG_IF 发出。遇到 `File exists`、管理器自动覆盖或意外差异立即停止并核对，禁止盲目重试。

## G06 · 持久化与恢复顺序

仅通过已识别的权威配置源持久化本次新增对象，确保每次加载时访问控制先于对端开放，路由只由一个管理器维护。受保护配置维持 root 或既有专用服务账户所有、目录 0700、文件 0600 或等效权限。只记录新增对象、版本及句柄，不复制含秘密的配置，不运行全量保存。使用 wg-quick 时特别核对 `SaveConfig` 和 `Table`，前者可在关闭时回写覆盖改动，后者影响路由自动创建，详见[官方手册](https://git.zx2c4.com/wireguard-tools/tree/src/man/wg-quick.8)。不能安全地增量持久化时撤销本次运行时变更。核对管理器预览与实际运行态一致。不得以重启、停服或强制重载测试持久化，未做重启验证须据实标注。

## G07–G10 · 联合验收

端侧操作由对应负责人按[通用验收](acceptance.md)执行，Grok Bot 只观察服务器。无已授权的负向测试来源时标为未执行并说明原因，不新建多余 peer，不扫描公网。每项分别记录通过、失败、阻塞或未执行。G01–G06 的通过判据依次为参数无缺项、身份与地址无冲突、现网核查无阻塞、访问规则生效、双向路由与对端归属一致、运行态与持久化一致。

| 编号 | 操作与通过判据 |
| --- | --- |
| G07 握手 | Mac 负责人启动连接器，平板现有 WG 在线。分别确认两端与中转近期有握手、收发计数增长，原有 Pad 业务与管理入口正常。仅见握手不能判定业务可达 |
| G08 正向 | Pad 以配对证书执行 MCP 初始化、工具列表和授权临时项目只读查询。确认双向放行计数增长，Mac 看到的来源为 PAD_IP，MCP 回读摘要与临时样本一致。系统 WG 网络切换后再次验证。不要用 ping 或云端直接访问代替 |
| G09 反向 | 已获授权的另一现有 peer 访问 MAC_IP 的服务端口、Pad 访问一个预先约定的非服务端口，均应失败且对应拒绝计数增加。若请求未抵达中转则无法证明 ACL 生效。Pad 缺少或使用错误配对证书时 TLS 拒绝，不能得到项目内容。核对公网无新增服务入口、MAC_IP 无主动出站通道 |
| G10 回归 | 比对既有 peer、路由、ACL、NAT 和安全组无无关变化。确认原业务正常，Mac 负责人关闭连接器后读请求不可用，重新开启后按 G08 复测。审批签名链由端侧在隔离项目单独验收，服务器不接收审批材料 |

只在服务器本地聚合指定两端的计数，前后做差。不要回传完整输出、网络抓包或其他设备信息。

```sh
wg show "$WG_IF" latest-handshakes | awk -v m="$MAC_PUB" -v p="$PAD_PUB" '$1==m||$1==p {print ($1==m?"Mac":"Pad"),$2}'
wg show "$WG_IF" transfer | awk -v m="$MAC_PUB" -v p="$PAD_PUB" '$1==m||$1==p {print ($1==m?"Mac":"Pad"),$2,$3}'
```

本地[验证报告](验证报告.md)中的 [TestLocalRelayMTLS](../internal/tunnel/tunnel_test.go) 和 [TestLocalBridgeWGToMCP](../internal/tunnel/bridge_test.go)使用临时密钥、回环 UDP 和模拟中转。它们验证了三节点链路、握手恢复、错误来源、双向 TLS、MCP、评审和签名防重放，未验证实际 ECS 的防火墙、分流、NAT 或持久化。

## 异常停止与撤销

出现非预期可达、源地址改写、已有对端失联、控制通道异常、授权撤回或无法恢复持久配置，立即停止扩权并隔离本次增量。握手失败时先核对端点、公钥和已有 UDP 路径。握手正常但业务失败时分层核对路由、ACL 计数、NAT、TLS 和应用授权。不得关闭防火墙、降低证书验证、扩大 AllowedIPs 或自动重发写请求。

1. 保留拒绝规则，暂停本次增量的自动重新下发。先从权威配置和运行态撤下本次新增 Mac 对端，再撤本次专用路由。确认属于本次新建才可分别使用下列命令，预存对象不得删除。
   ```sh
   wg set "$WG_IF" peer "$MAC_PUB" remove
   ip "$AF" route del "$MAC_CIDR" dev "$WG_IF" table "$RT_TABLE"
   ```
2. 确认新对端不可达后，在原管理器中按变更编号及回读后的实际 handle 精确撤销本次新增的四条入口规则、专用链内规则和空链，再撤本次特定 NAT 豁免。同步撤销持久化增量。禁止清空表、全量恢复旧配置或影响并发无关变更。
3. 重跑 G02、G03，核对原有 Pad 业务、管理入口和其余 peer 基线。撤销失败时保留隔离并立即报告实际残留、影响和负责人。

## 脱敏回报模板

```text
变更编号 / 中转实例别名 / UTC+8 时间 / 执行人
G01–G10 逐项状态、时间、阻塞原因、下一责任人
对端增量数量 / 主机路由新增或复用 / 地址族 / 源地址保留
放行和拒绝计数差 / 两端握手距今秒数 / 收发增量
公网入口变更数量 / 既有业务回归结果 / 配置版本一致性
持久化核对方式 / 未实测项 / 回退是否执行、结果与残留
```

仅报告别名、计数和结论。真实端点、公钥、地址与端口通过 G01 的指定渠道单独交付。确认、审批和发布状态以部署总控为准。
