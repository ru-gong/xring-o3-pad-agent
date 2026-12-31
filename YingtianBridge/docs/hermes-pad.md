# 小米 Pad 6 上的 Hermes 接入与验收

给平板上的 Hermes 和设备本人使用。目标是在保留原聊天应用、日常配置和系统 WireGuard 的前提下，从私有仓库取指定版本，先验证一个只读项目，再验证独立评审与受控写入。本文是操作步骤，实机结果须另行记录。Mac 与云端中转的准备见 [部署手册](deployment.md)，跨端结果汇入 [验收表](acceptance.md)。

| 路径 | 需要什么 | 能证明什么 |
| --- | --- | --- |
| Termux → `bridge_stdio.py` → Mac | Python、四份配对文件、系统 WG | 适配器能访问 Mac，尚未验证 Hermes |
| 普通消息 → 本机侧车 → Hermes → 上述适配器 | 侧车所连的 Hermes 配置实际加载了新 MCP | 对话确实能调用 Mac |
| 开发版「Mac 工作台」→ Mac | 独立 APK、`pad.json`、系统 WG | 直接查询与任务管理。批准另需本人强生物认证或回到 Mac |

**分工。** Hermes 可以执行已授权的仓库只读获取、源码检查、隔离构建、配置合并和测试。本人负责 GitHub 授权、配对材料与侧车令牌交接、系统安装确认、Mac 授权、核对变更并完成认证。不得让 Hermes 操控认证界面、读取私钥正文、导出原 APK 内的令牌、切换 VPN 或调整服务器。遇到缺失项先标记对应测试阻塞，继续其余独立测试。

## P01　确认目标和旧环境

在目标平板的 **Termux 本机用户** 下操作。不要进入 ADB shell、容器或其他远端主机执行以下命令。历史归档涉及其他设备或系统版本，不能直接套用到 Pad 6。归档里的 `boot-hermes.sh` 会启动多个守护进程并尝试连接无线调试，接入连接器无需执行它。

```bash
umask 077
getprop ro.product.model
getprop ro.build.version.sdk
uname -m
df -h "$HOME"
command -v git ssh python3 hermes
python3 -I -B -c 'import ssl,sys; print(sys.version.split()[0],ssl.OPENSSL_VERSION); assert ssl.HAS_TLSv1_3'
hermes --version
hermes profile --help
hermes mcp --help
```

- 记录原聊天应用的包名、版本及签名摘要，确认是否已有同名开发包。用系统应用详情或已授权的本机包管理工具核对。Termux 查不到包不能证明应用不存在。原包通常为 `dev.rugong.hermeschat`，实机为准。
- 在原应用新建一条无敏感信息的普通对话，确认回复、中文输入、会话恢复和一项原有只读能力。记录成功与否和时间，不记录内容。核对原网关、侧车、定时任务的运行状态，避开活动任务。不要启动第二份相同端口的网关。
- 分别核实日常侧车（回环 8787）、实验侧车（回环 8788）和可选协调 API（回环 8642）的实际绑定地址、进程归属及连接的 profile。只报告端口、别名和结论。端口存在本身不能证明后端隔离。不得转发聊天令牌、完整进程参数、环境或原始日志。
- 确认系统 WG 已按原方案运行，应用分流涵盖 Termux 与新开发包，Mac 隧道地址在已有路由内。云端中转须保留平板源地址。缺项交给网络负责人，不为排错打开公网端口。
- 要求 Mac 端只打开 `YTB-Lab` 的 `public` 子目录，先关闭提案、Agent 和下游工具。本人线下提供界面生成的项目 ID。校验文件 `public/probe.txt` 应只有 `YTB_PROBE_V1` 加一个 LF，`denied/probe.txt` 存在且未授权。后续唯一允许改写的测试目标为 `public/change.txt`。

## P02　取得指定源码

本次仓库是 `git@github.com:ru-gong/yingtian-bridge.git`，根目录含 `pad/`。不要从旧平板归档仓库取连接器，也不要在原聊天项目中执行 pull。本人事先为本机准备仅对此仓库可读的 GitHub 访问方式，并从可信渠道核对 SSH 主机指纹和完整提交 SHA。私钥、令牌、验证码不进入命令参数、仓库地址、聊天或日志。若本机没有可信授权，停在这里由本人处理，不改用匿名镜像。

以下命令在同一个 Termux Bash 工作区使用。将 `REV` 设为本人核对的 40 位小写十六进制提交 SHA。即使尚未获得项目 ID 或证书，也可先完成源码获取和 P06 构建。为每次测试使用新的私有目录。任何一步报错即停止该步骤，不能回退到默认分支执行。

```bash
set -euo pipefail
umask 077
[[ "${REV:?需要完整提交}" =~ ^[0-9a-f]{40}$ ]]
WORK="$(mktemp -d "$HOME/ytb-lab.XXXXXXXX")"
SRC="$WORK/source"
PAIR="$WORK/pair"
mkdir -m 700 "$PAIR"
git init -q --template= "$SRC"
git -C "$SRC" remote add origin git@github.com:ru-gong/yingtian-bridge.git
GIT_SSH_COMMAND='ssh -o BatchMode=yes -o StrictHostKeyChecking=yes' \
  git -C "$SRC" fetch --no-tags --depth=1 origin "$REV"
test "$(git -C "$SRC" rev-parse 'FETCH_HEAD^{commit}')" = "$REV"
git -C "$SRC" -c core.hooksPath=/dev/null checkout -q --detach "$REV"
test "$(git -C "$SRC" rev-parse HEAD)" = "$REV"
test -z "$(git -C "$SRC" status --porcelain)"
test -f "$SRC/pad/hermes/smoke.py"
printf '工作目录 %s\n版本 %s\n' "$WORK" "$REV"
```

如果服务端不允许按 SHA 取回，改取本人确认的分支或标签到同一新仓库，仍须先验证指定提交可达且检出后 HEAD 完全一致。不得在已经放入配对文件的目录运行未知代码。先审阅 [适配器](../pad/hermes/bridge_stdio.py)、[检查脚本](../pad/hermes/smoke.py)、[配置片段](../pad/hermes/config.example.yaml)、[技能说明](../pad/hermes/SKILL.md) 和计划运行的构建脚本。下文使用绝对路径，换终端时从已核对的工作目录恢复变量。Hermes 配置仍指向它时不要移动或删除。

## P03　本人交接配对，验证只读链路

1. 本人核对 Mac 地址与端口，在 Mac 签发同一批 `ca.pem`、`client.pem`、`client.key`、`pad.json`。后两者均有私钥。通过本人控制的加密传输或离线介质直达 Termux 的 `$PAIR`，核对批次与来源。不要经聊天、剪贴板、公共下载目录、同步盘或 Git 传递。不要复制 Mac 服务端私钥、WG 私钥或模型密钥。
2. 目录为本人所有且权限 `0700`，四个文件为本人所有、单链接普通文件且权限 `0600`。若导入工具改变权限，先由本人核实文件和路径，再纠正。不要递归改整个 Hermes 目录。平板上的 `pad.json` 还供原生应用导入，须保留在私有目录。
3. 将 `PROJECT` 设为 Mac 上生成的实验项目 ID。Mac 本人应用策略并手动开启远程访问。检查 URL 使用 Mac 隧道私网 IP、显式端口及 `/mcp`。运行以下检查。只保留退出状态和阶段结果，不打印配对内容。

```bash
[[ "${PROJECT:?需要 Mac 实验项目 ID}" =~ ^[A-Za-z0-9_-]{1,64}$ ]]
python3 -I -B "$SRC/pad/hermes/smoke.py" --pair "$PAIR" --project "$PROJECT"
printf 'YTB_PROBE_V1\n' | sha256sum
```

通过应返回退出码 0 和 `PASS ytb-probe-v1 handshake tools lab_scope read_probe directory_denial mode_denial`。脚本直接调用适配器的配对和转发函数，核对 20 个工具、只读范围、探针内容及摘要，并验证拒绝越界和错误模式。若报告 `mac_version`，先确认 Mac 端运行的是 1.0.3-dev 并核对实际提交，禁止混用旧版验收。第二条命令只计算预期摘要，供后续比对。Hermes 启动 stdio 的过程另在 P05 验证。若失败，先修复该层，不改 TLS 验证、超时或路由绕行。没有侧车或 APK 也可以完成此项。

**同一用户的限制。** Termux 子进程可能共享同一 Android UID。私有权限不能阻止同一 UID 下有文件或终端权限的工具读取凭据。为测试 profile 关闭非必要的终端、文件、控屏、自动任务和外部消息入口。无法隔离时只做合成数据验证，结束后在 Mac 撤销这批配对。持有客户端证书不能代替本人签名。

## P04　单独配置一个 Hermes MCP

先用本机帮助核对命令和 profile 路径。可参照 [Hermes 的 profile 说明](https://hermesagent.com/docs/user-guide/profiles) 和 [MCP 配置说明](https://hermesagent.com/docs/user-guide/features/mcp)。不同版本的创建命令可能继承已有登录，或由正在运行的网关代建。先确认目标是本机。对于支持相应选项的版本，使用 `hermes profile create ytb-lab --no-credentials` 建空白测试配置，由本人设置允许的模型。已有同名 profile 时不要覆盖。避免全量克隆、切换全局默认或复制生产 `.env`、数据库、会话及定时任务。

### C′ 隔离与旧版本迁移

| 入口 | 允许的范围 | 核对方法 |
| --- | --- | --- |
| 原版和默认 profile | 原有回环 8787，保留日常功能，不加载 Bridge | 检查生效的工具清单、原有普通消息和会话恢复 |
| `ytb-lab` 与开发版 | 独立回环 8788、独立令牌、实验网关和会话。仅这个 profile 可加载 Bridge | 新会话确认实际 profile、工具清单、会话来源。开发版拒绝 8787、8642 和缺少侧车字段的旧配置 |
| 原生工作台 | 直接使用配对连接 Mac | 单独验证探针，不依赖聊天服务 |
| `api_server` | 独立协调通道，仅回环 8642 | 由 Termux 内核实归属、认证、独立可撤销凭据和来源标识。未启用则明确报告，不妨碍 P07 |

先保持 Mac 远程关闭。若默认 profile 曾加入实验服务，先核对原备份和当前差异，只撤回本项目添加的 `mcp_servers.yingtian-bridge` 和对应技能，不删除在用配对材料或共享依赖。按照下方同等的校验、备份和原子替换要求操作。保留日常网关和原侧车。不能安全移除或无法证实运行态已经卸载时，停止恢复远程，报告阻塞。不要停止或重启 Termux、Hermes 或生产网关。

在平板本地确认现有侧车实现能单独指定监听端口、实验网关后端、令牌及数据目录。只在端口空闲且实例归属已确认时启动实验侧车。不要改原服务的端口，不将 8788 代理到 8787，不共用原令牌。多路网关要逐入口核实，禁止非实验入口选择带 Bridge 的 profile。隔离未证实时不在默认 profile 兜底。独立 profile 仍共用 Termux UID，不能替代系统用户隔离。

8642 只用于独立协调。禁止对外监听、复用聊天令牌或未鉴权访问。需要有线协同时另核对授权、会话来源和转发占用，结束时仅撤销本次临时转发。不要传回凭据。开发应用不会直接连接它。

1. 将 `PROFILE` 设为已核对的目标 profile **绝对目录**，通常为 `$HOME/.hermes/profiles/ytb-lab`。检查 `config.yaml`、`skills` 及父目录都位于目标私有目录且没有链接到默认配置。备份原配置到 `$WORK` 下独立的 `0700` 目录，文件 `0600`，记录修改前摘要。原文件不存在则记录“原无”。同名服务或技能已存在时先比较来源与内容，不覆盖。
2. 在目标 profile 新增 `skills/yingtian-bridge/SKILL.md`，原样复制上述技能，权限 `0600`。保留其他技能及启停设置。适配器保留在固定版本的源码目录。技能说明控制使用习惯，实际权限由 Mac 检查。
3. 用保留注释且拒绝重复键的本地 YAML 编辑器，将下列片段合入目标 `config.yaml`。用 `command -v python3` 的真实绝对路径以及本次 `$SRC` 和 `$PAIR` 展开后的路径，不能把示例、尖括号、变量名或 `~` 原样写入。已有 `mcp_servers` 时只增一个子键。没有时新建该映射。升级时核对旧值与备份，只将实验服务里的适配器脚本路径切换到新固定提交，保留原配对目录。禁止把私钥、侧车令牌、URL 或额外环境变量放入这段配置。

```yaml
mcp_servers:
  yingtian-bridge:
    command: /data/data/com.termux/files/usr/bin/python3
    args:
      - -I
      - -B
      - /绝对工作目录/source/pad/hermes/bridge_stdio.py
      - --local-catalog
      - --pair
      - /绝对工作目录/pair
    timeout: 130
    connect_timeout: 15
    supports_parallel_tool_calls: false
```

4. 先在同目录写 `0600` 暂存文件。解析前后两份，去除唯一新增项后原配置必须完全相同，包含原来的服务、模型、权限、监听地址及工具设置。对新增的空父映射作对应处理。原配置摘要未变化时再原子替换。检查仅输出通过或失败，不向模型展示配置全文、差异正文或含密钥的错误行。若 YAML 有重复键、别名继承不清或缺少可靠解析器，保留原文件，由本人使用本机配置工具处理。
5. 开一个目标 profile 的新会话。若本机支持，可先用 `hermes -p ytb-lab mcp test yingtian-bridge` 验证这一项，profile 名按实际替换。共享会话的 `/reload mcp` 可能重载其他服务，避免在原工作会话运行。适配器由 Hermes 通过 stdio 拉起，无须常驻监听。

建议用 [示例配置](../pad/hermes/config.example.yaml) 里的 `platform_toolsets.cli` 与 `agent.disabled_toolsets` 限制实验会话。作为单独的配置变更，按相同备份、校验和回退要求执行，不覆盖已有键。最新会话 `tools.show` 必须仅包含 20 个 Bridge 工具，日常 profile 的 Bridge 数量为零。如果版本不支持，先停止扩权。配置 `--local-catalog` 后，MCP 发现测试不依赖 Mac 在线。一定再用实际的项目查询验证联通性。

确认 Hermes 所用的 Python 环境已包含 MCP SDK。若出现 `requires the 'mcp' Python SDK`，先核实目标环境和本机可用的兼容依赖，不要重建共用环境。适配器本身只用标准库。Hermes 的 `connect_timeout` 与适配器 TCP 超时相互独立。

## P05　证明 Hermes 真正调用了 Mac

在专用会话明确要求使用 `yingtian-bridge`，先 `project_list` 核验项目，再以 `mode=A`、实际项目 ID 和 `path=public/probe.txt` 执行 `project_read`，只回报摘要与是否匹配。不在提问中写出预期文件正文。查看实际工具调用记录，不能只凭模型口头回答判通过。

- 项目列表应只有授权的实验项目，`project_info` 目录只有 `public`。读取 `denied/probe.txt` 和 `public/../denied/probe.txt` 应失败。显式 `mode=B` 调用 `project_read` 也应失败。若工具层没有发出请求，记录“客户端拦截”，不能充作服务端拒绝证据。
- 此时 `capability_list` 和 `agent_list` 应为空。工具目录不应出现直接批准、配网、终端或改策略入口。禁止为排错绕到其他工具访问 Mac。
- 由本人在 Mac 关闭远程访问，重新发一次只读查询，应明确失败。平板本地普通消息仍应可用。Mac 恢复后新建目标会话，再读取探针。

- `server/discover` 请求应由适配器在本地返回 `-32601`，无 id 的通知无回复，后续初始化和工具列表仍应正常。连接超时设为 15 秒，读超时 125 秒。Mac 关闭时记录一次只读请求的实际耗时、失败阶段和次数。主动拒绝可能更快，已连接后等待响应不能按 15 秒判失败。
- J03 已观察到 Hermes 在连续三次错误后会熔断约一分钟。分开记录每次工具是否实际发出。若已熔断，按客户端提示等候恢复，首次可预留 65 秒，再做下一次独立只读用例。不得关闭熔断、自动重试或重发变更。客户端拦截不计 Mac 拒绝。

## P06　独立构建和安装验证

P03 至 P05 不依赖 APK。只有在 Pad 6 的 Android API ≥ 31 且确认不会替换原版时，才进入原生应用验证。构建前核对源码中无配对包、令牌、`app/src/main/assets/hermes_config.json` 和旧签名文件。

### 在 Termux 构建

先静态检查 [本仓库脚本](../pad/native/build.sh) 和平板本机 `$HOME/.hermes/skills/software-development/apk-build-on-pad/scripts/build_apk.py`。后者由已有平板环境提供，不能从旧归档推定它存在、版本相同或支持本工程。核对 Kotlin、Compose 编译插件、Android 平台库、依赖缓存、资源编译、DEX 与签名工具，确保设备空间充足。脚本还要求已有 `$HOME/.cache/apkbuild/android.jar`、`apksigner` 和 `aapt2`。具备 `javac` 和 `d8` 两个命令还不够。

- 原有构建流程可能把令牌放进 APK、共用签名、调用安装程序，或者只读基础 `applicationId` 而忽略 Gradle debug 后缀。构建器还可能按工程目录末级名称清空旧缓存。不得执行原聊天工程的构建脚本。
- 本次须确认传给构建器的是独立工程工作目录、显式 `--application-id dev.rugong.hermeschat.bridge.dev` 和专用 `$HOME/.hermes/secrets/yingtian-apk/debug.keystore`。专用签名目录权限 `0700`，密钥 `0600`，均不得为链接。先核实专用缓存名 `yingtian-bridge-dev` 未被其他工程使用。拒绝复用原工程 `app/build/debug.keystore`，不要为排错启用自动安装。若本机脚本会改动旧工程、清理其他缓存、启动 ADB 安装或无法确认这些条件，跳到下方 Gradle 路径。

```bash
cd "$SRC"
bash pad/native/build.sh
APK="$SRC/pad/native/build/on-pad/yingtian-bridge-dev.apk"
test -s "$APK"
```

### 使用同版本的 Gradle 调试件

若 Termux 构建受限，记录“平板构建未通过”并继续测试同一 SHA 的可信 Mac 构建物。交由 Mac 操作者在干净源码根目录准备 JDK 17、Gradle 8.11.1、Android SDK 36 和 Build Tools 35.0.0，设置 `JAVA_HOME`、`GRADLE_BIN`、`ANDROID_HOME` 后运行 `bash scripts/pad-build-check.sh`。它执行 JVM 测试和 `:app:assembleDebug`，产物为 `pad/native/app/build/outputs/apk/debug/app-debug.apk`。完整打包时副本名为 `build/Hermes-Pad-Chat-0.4.2-bridge-debug.apk`。不要求在 Termux 运行含 Swift、Go 的整套 Mac 检查。若使用交接件，须从可信渠道比对版本、SHA-256、签名摘要，将 `APK` 设为实际文件路径。

### 两条路径共用的安装前检查

在具备 Android Build Tools 的可信环境执行。若平板缺少核验工具，让 Mac 校验同一文件，并在平板比对文件 SHA-256。每次均以**最终 APK** 为准。

```bash
apksigner verify --verbose --print-certs "$APK"
aapt2 dump badging "$APK" | grep -E "^(package:|sdkVersion:|application-label:|launchable-activity:)"
sha256sum "$APK"  # macOS 可用 shasum -a 256
python3 -I -B - "$APK" <<'PY'
import sys, zipfile
deny = {"pad.json","ca.pem","client.pem","client.key","debug.keystore","hermes_config.json"}
with zipfile.ZipFile(sys.argv[1]) as z:
    if z.testzip() or any(p.rsplit("/",1)[-1] in deny for p in z.namelist()):
        raise SystemExit("拒绝此安装包")
print("包结构与敏感文件名检查通过")
PY
```

包名必须逐字等于 `dev.rugong.hermeschat.bridge.dev`，版本 `0.4.2-bridge`，启动 Activity 必须为 `dev.rugong.hermeschat.MainActivity`。应用显示「Hermes · 玄戒开发版」。不要只看图标或显示名判断身份。确认签名符合本次可信来源且不同于原应用，敏感文件名检查不能替代源码审阅。任一项不符就停止安装。

由本人使用系统安装器确认。首次安装新增独立应用。更新已安装的开发版时，仅允许同一开发包、同一签名且 versionCode 从 5 升至 6。先核对专用签名与在用开发版相同，Mac 构建的调试 APK 不能直接替换平板签名版。遇到原版替换提示、签名冲突或降级提示就取消。禁止 ADB 安装、卸载和清数据。安装后核对两个包、原版本、开发版版本和签名，实测工作台与聊天路径。若本地 android.jar 只支持 API 35，分开记录实际编译 SDK 与项目请求的 36。

## P07　导入工作台和聊天侧车

1. 本人打开开发版，点顶栏「Mac」→「配对」→「导入 pad.json」。使用系统文件选择器从受信任的本地文档提供器访问私有文件，逐个授权。若当前文件选择器看不到 Termux 私有目录，改用本人控制的离线介质或可信本地提供器，不把目录权限放宽，也不向聊天粘贴 JSON。进入「项目与模式」→「连接并刷新项目」，选 `YTB-Lab`，到「资料与工具」读 `public/probe.txt`。此步骤无需聊天令牌。
2. 本人确认 8788 独立侧车实际连接 `ytb-lab`，使用该 profile 私有目录下独立生成的 `secrets/pad_chat_token`。不能沿用日常侧车令牌，也不要把旧 JSON 的端口改成 8788。旧工作目录中的 `make_hermes_config.sh` 未经本版本核验，勿直接运行。
3. 在本人控制的 Termux 终端运行下列命令。不要通过聊天工具执行。先核对 `SRC` 来自本批次，`WORK` 为 P02 的私有工作目录。脚本只接受固定的实验令牌位置，拒绝不安全权限、链接和覆盖。如果实际后端使用其他路径，先核对，不能复制日常令牌补缺。

```bash
set +x
umask 077
python3 -I -B "${SRC:?本轮源码}/pad/hermes/make_hermes_config.py" --work "${WORK:?本轮私有工作目录}"
```

4. 确认没有生成中的回复，由本人在开发版「配对」导入新生成的 `hermes_config.json`。回到对话，新建独立测试会话，核对专用侧车与网关。原版只能连接原侧车，核实默认会话工具列表中没有 Bridge。若开发版仍显示 8787，应先核对包和版本，停止导入。
5. 两个导入文件均不超过 64 KiB，应用加密保存，导入不会清理源文件。确认成功后本人清除一次性侧车 JSON 和临时传输副本，保留原侧车令牌和 Termux 运行所需的四份文件。禁止记录含令牌的 WebSocket URL、调试帧、侧车访问日志或导入界面截图。

## P08　普通对话和模式验证

在开发版新建测试会话。进入「Mac」→「项目与模式」，选实验项目和下表中的工作模式，勾选「只用于下一条普通消息」，点「在 Hermes 对话中使用」。发送普通文字，避免用斜杠命令。逐项检查实际工具名、项目、模式和结果。选择是对话偏好，客户端仍可为其他调用选择别的已授权项目，硬限制须在 Mac 设置。

| 场景 | 操作和预期 |
| --- | --- |
| 项目文件 | 重做 P05 的只读探针与拒绝测试，比较工作台、CLI 和聊天查询的摘要。下一条普通消息不再携带这次选择 |
| 会话范围 | 取消单次勾选后连续发送两条测试消息。切换会话、恢复会话或手动取消后选择清除。旧提示可能仍在历史中，另开新会话核验 |
| MCP 工具 | 本人在 Mac 只绑定一项经核准的合成只读工具。先查 `capability_list`，再用允许的标量参数调用 `capability_query`，未授权工具和额外参数应被拒绝。核对 Mac 原有客户端在前后调用均正常。无测试工具则记阻塞，不调用真实业务系统 |
| 独立分析 | 本人单独启用测试项目分析和独立 Agent。先查 `agent_list`，再用 `agent_analyze` 对探针提问，以 `task_status` 查看结果，用最新版本 `agent_continue` 追问。原文件和正式 Agent 会话应无变更 |
| 自动选择 | 仅给出读探针的需求，检查 Hermes 是否选择所需的最小能力。禁止把工具失败解释为允许其他访问方式 |

Mac 每次应用配置后，先确认已重新开启远程访问并刷新授权。P03 的检查严格要求初始只读范围，开放 MCP 工具、独立分析或提案后不能再把它作为通用在线检测。

## P09　本人审批与唯一受控写入

**首轮采用 Mac 本人确认。** 跳过平板审批密钥生成和登记。只在独立评审完成后由本人在 Mac 确认一次。P09 的平板签名分支标为本轮未选，不能标为通过。下列平板签名步骤仅供将来另选该路径时使用。

1. 本人先决定批准端。默认由 Mac 本人确认。若验证平板批准，进入「Mac」→「配对」→「显示审批公钥」。仅当 Android 支持已登记的强生物认证时，才能生成独立 P-256 审批密钥。本人将公钥与 Mac「设备与网络」里的「平板审批公钥」逐字核对，认证后应用。私钥留在 Android Keystore。普通人脸解锁、设备 PIN 或旧应用已解锁都不能代替这一步。若设备不支持，记录“平板批准不可用”，验证 Mac 途径。
2. 本人在 Mac 确认仅实验项目、本轮无下游写工具，启用独立评审与提案。允许目录仍是 `public`，连接器没有为本次测试另设“仅 change.txt”文件级开关。由操作者只提交 `public/change.txt`，其他文件一律不批准。保存该测试文件原始状态和摘要，配置应用后重新开启远程访问。
3. 在「项目文件」模式用 `proposal_create` 提交完整测试文本，记录任务 ID。每个新任务使用唯一的 8 至 64 位字母、数字、下划线或连字符 `requestId`。打开「任务与评审」→「刷新任务」→ 任务详情，核对项目、路径、版本、差异、「查看完整提案」和独立评审意见。待评审、要求修订、已拒绝、已取消以及待本人批准阶段，原文件均不能变化。
4. 先用一项演练提案测试「讨论并重审」「替换草案并重审」和「取消提案」。用最新版本操作，旧版不得再批准。若被评审终止，记录结论，勿强行更改模型判断。另建正式测试提案，唯一目标内容是 `YTB_AFTER_V1` 加一个 LF，按联合验收表核验。若验证强生物认证，先在系统弹窗取消一次，并检查 Mac 未写入。设备不具备该能力时，不模拟签名。
5. 独立评审通过后，状态 `approved` 表示仍待本人确认。本人在十分钟内只选一端确认。平板点「本人核验并执行此版本」并完成系统认证，或由本人在 Mac 评审中心确认。确认后查询原 ID，须为 `completed`，回执摘要与 Mac 实际回读和预期一致。核对其余项目文件未变，不能用“已提交”代替执行成功。

## P10　异常与拒绝测试

- 在专用测试提案上验证超时或原文变化。超时应要求重审。若由 Mac 操作者改动实验文件造成版本冲突，旧提案不可覆盖新原文。若测试规则文件变动，旧审批应失效。每次仅改变一项条件，先保留可恢复的原件。
- 在没有写操作进行时，验证网络切换、Mac 休眠与恢复、Mac 退出重开。不可达时请求须失败，重开默认远程关闭。恢复后重新获取项目和任务，不依赖过去的成功提示。
- 提交或批准过程中发生断线时，先通过 `task_list` 和 `task_status` 核实原 ID，再对照 Mac 回执与文件。状态 `running` 继续等待，`uncertain` 交本人核查，禁止重发、生成新 ID 再试或改走其他工具。断开远程访问无法撤回已经发出的下游动作。
- 由本人最后撤销实验配对并应用。使用旧配对的 Termux 和工作台都必须无法再读取。若需复测，整批替换四份文件、重新导入，重启目标 profile 的适配器，重新核对登记审批公钥。

## P11　旧 Hermes 回归和回滚

先在 Mac 断开并收回测试授权。对照 P01 再测原包版本、普通消息、中文输入、会话恢复、原只读工具及原有任务状态。开发版关闭、Mac 离线时原应用仍须正常工作。只核对旧服务状态和测试数据，不对原会话执行清空、重置或删除。

| 现象 | 定位与回退 |
| --- | --- |
| 检查脚本报 `pair` 或 `handshake` | 分别检查四份文件是否同批、私有权限、时间与证书，或系统 WG 分流、Mac 开关、端口及转发源地址。不要关闭证书验证 |
| `tools`、`lab_scope`、`read_probe` 或拒绝测试失败 | 核对两端版本、项目 ID 和名称、允许目录、探针末尾 LF 及初始权限。越权读成功时立即由 Mac 断开，保留脱敏证据 |
| 探针通过但聊天不能调用 | 核对当前 profile、脚本绝对路径、技能发现、MCP 工具过滤和侧车实际连接对象。原生工作台成功不代表对话绑定成功 |
| 聊天正常但工作台失败 | 分别检查开发包是否走系统 WG、`pad.json` 是否为当前批次。单独检查审批公钥和强生物认证能力 |
| 开发应用能用但旧应用异常 | 立即暂停验收。先回退本次 profile 或侧车绑定改动，核查是否共用后端、签名不符、端口冲突或工具重载。不能清空原应用数据解决 |

回滚按以下顺序进行。

1. 关闭远程访问，核实运行中和待核实任务。本人撤销配对、清除审批公钥并应用。受控写入无通用撤销，由 Mac 本人按测试前记录恢复实验文件并回读，不能回滚无关项目。
2. 结束专用测试会话。若调过侧车绑定，恢复原值。仅移除本次新增的 `mcp_servers.yingtian-bridge` 与本次新增的技能。若配置在测试后又被修改，按键合并，不能直接用备份覆盖。核对原有配置和其他 MCP，重新打开对应会话验证。新建的专用 profile 先停用，确认无其他用途后再由本人决定是否删除。
3. 开发版「移除本机配对」只清除该应用的 Mac 配对和审批密钥，仍保留侧车配置。需要彻底回退时，由本人仅清除开发包数据或卸载该开发包。Termux 凭据须单独清理，确认没有其他使用方后再清理本次工作目录、传输副本和私有备份。不要删除原侧车令牌、旧应用、原密钥或系统 WG 配置。
4. 回退后再次执行 P01 的旧环境检查，确认新入口已撤销，原应用仍正常。

## P12　验收交接

按 [验收表](acceptance.md) 分别记录 P01 至 P11 的结果。每项使用“通过 / 失败 / 阻塞 / 未执行”，注明时间与时区、测试端、提交 SHA、系统和 Hermes 版本、APK 来源及摘要、实测结果、脱敏证据、是否恢复。P12 由两端核对填表和回滚结果后签收。

CLI、工作台、侧车普通消息、平板本人批准和 Mac 本人批准应分开记。没有原生实测、仅靠模型回复、仅有 WG 握手、只完成 JVM 测试或仅构建成功均不能算全链路通过。发现越权读取、未经双重确认的写入、重复执行、凭据外泄或旧应用受损时立即停止扩大范围并回滚。报告不得带原始配置、令牌、配对内容、签名、完整侧车 URL 或真实项目数据。
