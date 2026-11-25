# AgentMux

> **One control plane for chat-driven coding agents.**
>
> 一个连接消息、Agent、用量、记忆、Skills 与 MCP 的智能体中枢。

**AgentMux** 是一个单二进制的 Go 控制平面，把开发者本来要在多个工具间来回切换的能力统一到一处：从 IM 聊天驱动本地编码 Agent、在多 Agent 间调度、统计 Token 用量，并统一管理记忆、Skills、MCP 与权限审批。

CLI 名称:`agentmux`(短别名 `amux`)。Linux 上推荐直接使用
`amux` 作为无图形化客户端:它可以以前台进程或 systemd 服务运行,
同时按需暴露 Web Console。

## 模块总览

| 功能 | 模块名 | 代码包 |
| --- | --- | --- |
| IM 连接 | **AgentMux Connect** | `platform/` |
| Agent 路由 | **AgentMux Router** | `agent/` |
| Token 统计 | **AgentMux Ledger** | `usage/` |
| Trace 与优化建议 | **AgentMux Observability** | `observability/` |
| 统一 Memory | **AgentMux Memory** | `memory/` |
| Skills 管理 | **AgentMux Skills** | `skills/` |
| MCP 管理 | **AgentMux MCP Registry** | `mcp/` |
| 权限审批 | **AgentMux Guard** | `guard/` |
| Web 控制台 | **AgentMux Console** | `web/` + `server/` |
| 多 Agent 编排 | **AgentMux Orchestrations** | `orchestration/` + `store/orchestrations.go` |
| Agent（大脑、来源与 Worker） | **AgentMux Agents** | `superagent/` + `store/superagents.go` + `store/agents.go` |
| 站内消息（Agent 互相联系、人与 Agent 对话） | **AgentMux Mailbox** | `mailbox/` + `store/mailbox.go` |

- **Connect** — 从消息平台(Feishu/Lark、Telegram、钉钉、Slack、Discord、通用 webhook;插件式扩展)与本地 AI 编码 Agent 对话;**渠道 & 触发**面板统一管理动态渠道、定时任务(cron)、入站 Webhook 与事件回调；飞书会议语音支持为每个渠道配置多个自定义唤醒词。
- **事件订阅** — 同机服务可使用 bridge token 订阅飞书/Lark 原始事件与 AgentMux 生命周期事件，复用现有长连接。PostgreSQL 持久化、独立 HTTP 回调、HMAC 验签、失败重试及投递记录。见 [接入指南](contract/EVENT_SUBSCRIPTIONS.md) 与 [Homebook 示例](integrations/homebook-events/README.md)。
- **Router** — 支持 Claude Code、Codex CLI、Codex Desktop Thread、Cursor、Gemini、Qoder、OpenCode、TRAE CLI、iFlow、Kimi、DeepSeek Harness、豆包 CLI、Antigravity CLI(插件式扩展),LLM Provider 与路由交给 Magpie 等外部工具，AgentMux 只检查框架可用并读取框架自己的模型列表；Codex Desktop Agent 会校验并固定恢复由 Desktop 创建的原生 Thread。TRAE CLI、bytedcli 与 CIS CLI 可通过 Console 或 `amux tools bundle install bytedance-internal` 一键安装，且仅适用于字节内部环境。
- **渠道 & 触发** — 渠道是绑定 Agent 的实时 IM 连接(飞书/Telegram/钉钉/Slack/Discord/Webhook),控制台可增删改与启停/重启并显示运行状态;触发统一承载三类自动化:定时任务(robfig/cron,标准 5 段表达式)、入站 Webhook(`POST /hook/{id}`,自带 token 鉴权)、生命周期事件回调(`message.received`/`cron.triggered`/`error` 等 → Shell 或 HTTP)。定时/Webhook 触发把 Prompt 发给绑定 Agent 并将结果推回渠道会话,支持 `reuse`/`new_per_run` 会话模式。
- **Ledger** — 读取 Claude/Codex/Gemini 的本地会话日志；Cursor 在用户显式连接后通过原生 Hook、本地只读 SQLite 与 Cursor 用量 API 混合采集。Ledger 基于 LiteLLM 价格数据计费，按小时/天/周/月/会话/5 小时块出账，并能通过 SSH 采集远程机器用量。
- **Observability** — 用统一 Trace 串联 Agent Turn、模型请求、重试、工具、Hook 与渠道回复；融合内部事件、Claude/Codex 原生 OTel、Proxy 和增量 Transcript，并生成只读优化建议。
- **Memory** — 跨 Agent 与跨会话的统一记忆层(检索、写入、共享上下文)。
- **Skills** — 统一发现、安装与管理 Agent Skills。
- **MCP Registry** — 注册、编排与下发 MCP Server 配置。
- **Guard** — 工具调用的权限审批与策略闸门。
- **Console** — React Web 控制台,内嵌进二进制,统一观测与操作以上模块。手机上自动切换为底部标签栏与「更多」抽屉，可安装到主屏幕，并能推送「Agent 等你批准/回答」「Super Agent 工单结束」「关联机器离线/恢复」通知。见 [手机访问与通知](#手机访问与通知)。
- **SSH 远程控制** — 从 SSH Config 一键导入远程机器，支持 `ProxyJump` 跳板链与 `ProxyCommand`（例如 Cloudflare），通过代理验证目标主机指纹、SSH 与 AgentMux 服务；服务缺失时自动上传匹配系统架构的 CLI 并启动，再通过 SSH 隧道复用 Console 管理其 Agent、渠道、Skills、MCP 等配置。
- **Hub 连接** — 没有公网 IP 或域名的机器可以主动连到一台作为 Hub 的 AgentMux：在 Hub 上运行 `amux hub pair`（或在 Console「系统 → 远程机器 → 连接一台机器」）生成一次性命令，在那台机器上运行 `amux join <token>` 即可。连接由那台机器发起并自动重连，Hub 随后像管理 SSH 机器一样管理它（机器列表、批量查询、Console 代理、Agent 的远程 Worker），不需要 SSH 可达，也不保存它的 API Token。见 [Hub 连接](#hub-连接)。
- **站内消息** — Agent 之间、人与 Agent 之间直接互发消息：同机直达，跨机器经 Hub 中转，对方离线时保存并在上线后送达。同一归属的各方可直接互写，不同归属之间通过「联系人」连接，由对方的归属人接受后生效。见「站内消息」。
- **机器状态** — 「运行与分析 → 机器状态」并排展示本机与所有 SSH 机器的在线状态、CPU/负载、内存、磁盘、网速及近 6 分钟走势，以及由 AgentMux 托管的会话中需要你处理、工作中和空闲的数量；磁盘快满、内存紧张、负载高等情况会直接标在卡片上。每台机器独立轮询，离线机器不会拖慢其他机器；采样只在有人查看时运行，10 分钟无人查看后自动停止。
- **Interactive Sessions** — Agent 可选择结构化事件流或持久 tmux 后端；tmux 会话跨 daemon 重启存活，可在 Console 查看实时终端快照、输入命令或复制本地 attach 命令。
- **Worktree Isolation** — Agent/Project 可选择每 conversation 独立 Git worktree；渠道话题与 API conversation 使用确定性的 `agentmux/*` 分支，适合多个 Agent 并行改同一仓库。
- **Reliable Delivery & Feedback** — 所有渠道 turn 都写入持久任务状态，最终消息交付重试并记录 pending/sent/failed；成功的飞书最终卡支持三态答案反馈，Console 可聚合并补充负向原因。
- **Agents（统一 Agent）** — AgentMux 只有一种 Agent：身份、主目录与记忆、一个“大脑”会话（它的框架、模型、审批模式和工作目录），以及来源和 Worker 策略。大脑能直接回答就直接回答，做不完的工作交给 Worker（工单），Worker 完成后由大脑在原处汇报。绑定的渠道是它的来源：对话仍走渠道引擎，保留流式卡片、会话队列、转向、审批卡片和 `/` 命令；飞书消息、飞书文档更新、邮件和 GitHub（Webhook 或通知轮询）也可以作为来源。Console 的「Agents」页统一管理全部 Agent，每个 Agent 的 Worker、触发和工单从它那一行打开。升级时，原有的普通 Agent 自动成为统一 Agent（保持执行模式、不启动 Worker，照旧回答原来的人）；原有的 Super Agent 保持不变。发送者白名单、签名校验、Worker 名册和工单归属都由宿主强制执行。见 [接入指南](contract/SUPER_AGENTS.md)。
- **DeepSeek Harness** — `dsh` 作为 Agent Runtime 接入，使用 `dsh --profile headless --json`，支持会话恢复；审批模式映射到 DSH 权限预设。
- **豆包 CLI** — `doubao`（`@bytedance/doubao-cli`）作为 Agent Runtime 接入，使用 `doubao -p --output-format stream-json`，流式输出回复和工具调用，用 `--resume` 恢复会话；模型与推理强度读自 `doubao model list --json`，审批模式映射到 `--permission-mode`（手动 → `ask_always`，自动 → `ask_risky`，YOLO → `always_allow`）。非交互运行无人确认，需要确认的操作会结束本轮并提示放宽审批模式。登录需在本机终端运行 `doubao login` 扫码（目前面向豆包企业账号）。
- **Antigravity CLI** — Google 的 `agy` 作为 Agent Runtime 接入，使用 headless 模式 `agy --prompt=… --output-format=stream-json`，流式输出回复、工具调用和用量，用 `--conversation=<id>` 恢复会话；模型读自 `agy models`，推理强度用 `--effort`（模型名已带强度时不再传）。审批模式映射到 `--mode`（手动 → 默认模式，自动编辑 → `accept-edits`，自动 → `auto`，计划 → `plan`），YOLO 为 `--dangerously-skip-permissions`；headless 无人审核，需要审核的工具会被拒绝、本轮继续。Console 用官方脚本安装到 `~/.local/bin/agy`，之后由 agy 自行后台更新；首次需在本机终端运行 `agy` 用 Google 账号登录。
- **Orchestrations** — 通过持久 DAG 跨 Agent/Project 分派任务，支持依赖输出传递、并发上限、失败阻断、取消和 daemon 重启恢复。

## 架构

```
clients (CLI / WebUI / Wails / menubar)
        |  HTTP /api/v1 (+ WS bridge)
   Go daemon
   ├── bootstrap/   shared daemon wiring for CLI serve/web and the desktop shell
   ├── core/        interfaces + plugin registry + Engine + hooks + bridge
   ├── platform/    Connect:IM adapters (feishu, telegram, webhook, ...) + settingsui
   ├── agent/       Router:agent adapters (claudecode, codex, cursor, gemini, ...)
   ├── framework/   framework install, model catalogs + smoke tests
   ├── usage/       Ledger:parsers + pricing + aggregation + SSH collector
   ├── observability/ encrypted recorder + OTLP + transcript + insights
   ├── integrations/ Claude/Codex native observer plugins + ownership doctor
   ├── internal/     shared process/auth lifecycle and platform helpers
   ├── memory/      Memory:统一记忆 store 与检索
   ├── skills/      Skills:Agent Skills 发现与管理
   ├── mcp/         MCP Registry:MCP server 注册与下发
   ├── guard/       Guard:权限审批与策略
   ├── orchestration/ persistent DAG application service
   ├── store/       PostgreSQL SSOT + asynchronous observation batches
   └── server/      thin Console/OpenAI HTTP transport + embedded WebUI
```

`core` 不导入任何适配器包；Agent 与 Platform 适配器通过 registry 自注册。Memory、Skills、MCP 与 Guard 是显式注入的单例模块：Memory 在每个 Turn 注入 global + Agent scope 的最近记忆，Skills 启用状态持久化并与工作区对账，MCP 为 Claude/Codex 生成受 AgentMux 所有权保护的原生配置，Guard 在原生权限请求上执行 allow/deny/ask。

## 快速开始

### 安装发布版

首个 Release 发布后，macOS/Linux 推荐通过 Homebrew 安装完整版本
（包含 Web Console 与原生 Observer Hook）：

```bash
brew install wangning19940904/tap/agentmux
```

也可以使用会校验 SHA-256 的通用安装脚本。默认安装到
`~/.local/bin`，可通过 `AMUX_INSTALL_DIR` 修改：

```bash
curl -fsSL https://raw.githubusercontent.com/wangning19940904/AgentMux/main/install.sh | sh

# 安装指定版本
curl -fsSL https://raw.githubusercontent.com/wangning19940904/AgentMux/main/install.sh \
  | sh -s -- vX.Y.Z
```

已经安装 Go 1.25+ 的开发者也可以安装精简 CLI。该方式不包含 React
Web Console 和 `agentmux-hook`，完整版本请使用 Homebrew 或 GitHub Release：

```bash
go install github.com/wangning19940904/AgentMux/cmd/amux@latest
```

所有平台的预编译包和 `checksums.txt` 位于
[GitHub Releases](https://github.com/wangning19940904/AgentMux/releases)。
发布维护说明见 [RELEASING.md](RELEASING.md)。运行时使用 PostgreSQL 16+；
macOS/Linux 默认本地数据库会在安装脚本执行时或首次启动时自动检测、补装并初始化。
配置外部数据库时直接使用该连接。权限要求与失败重试见 [安装说明](INSTALL.md#set-up-postgresql)。

### 从源码构建

```bash
# 1. 构建(仅 CLI,占位 WebUI)
make build

# 2. 初始化本机 PostgreSQL
./amux database setup

# 3. 立即看 Token 用量(读取本地 Agent 日志)
./amux usage daily --since 7d

# 4. 检查框架：列出模型并让框架回复 ok（Provider/路由在 Magpie 等工具中配置）
./amux frameworks models claudecode
./amux frameworks test claudecode --model <model>

# 5. 启动守护进程 + WebUI(嵌入式构建)
make release
./amux web        # 打开 http://127.0.0.1:8765

# Linux/headless: 初始化配置并启动客户端
./amux config init
./amux client --web
```

Codex 用量按调用入口区分为 CLI、Desktop、IDE 和 AgentMux 内部调用。AgentMux 发起的请求以请求来源为准，即使复用了桌面线程，也不会算作人工桌面调用。实时记录与 rollout 中同机、同会话、同模型且 Token 分项完全相同的记录，在 60 秒内一对一归并；独立重试继续保留。普通和归档 rollout 均会采集。

`codex exec --ephemeral` 不保存 rollout，必须由调用方保存 `turn.completed.usage` 才能统计；没有保留用量的历史调用不能恢复为精确 Token。AgentMux 支持读取 `$CODEX_HOME/usage/agentmux-exec/` 下的用量回执（默认 `~/.codex`），协议及覆盖范围见 [Codex ephemeral 用量接入](integrations/codex-exec-usage.md)。

Cursor 用量默认不读取。请在 Console 的「运行与分析 → 用量 → 用量数据源」中点击「连接 Cursor」并确认授权；AgentMux 会追加一个失败放行的用户级 `stop` Hook、回填近 90 天 Agent 会话，并把无法取得精确 Token 的本地记录标记为估算。Cursor 登录 Token 只在同步时从本机登录态读取，不写入 AgentMux 数据库或 API 响应。

TRAE CLI 的账户登录会自动维护：运行中的 AgentMux 每 5 分钟检查已启用的 TRAE Agent，在凭证到期前 15 分钟尝试通过 TRAE 原生接口续期，开始会话和每次发送消息前也会检查。同一登录的并发刷新会合并，失败后退避重试；凭证仍有效时，临时网络故障不阻断对话。Token 的刷新和保存由 TRAE CLI 完成，不进入 AgentMux 数据库。如果 SSO 或刷新凭证已失效，框架页面会显示需要登录，调用也会给出明确提示；此时仍需在对应机器的「框架 → TRAE CLI」重新授权。后台维护随 AgentMux 停止而停止，不自动打开浏览器。

AgentMux 在 Linux/macOS 启动时会从用户的交互式登录 shell 导入 `http_proxy`、`https_proxy`、`all_proxy`、`no_proxy`（包括大写形式），供后台服务和所有 Agent 子进程共同使用。服务启动环境中显式设置的变量优先，同名变量的大小写形式按一组处理；单个 Agent 的环境配置仍可覆盖全局设置。只读取已导出的代理变量，不导入其他 shell 环境变量；读取最多等待 5 秒，失败时沿用服务原有环境。修改 shell 代理配置后需要重启 AgentMux。

## 配置

复制 `config.example.toml` 为 `config.toml`,或直接运行
`amux config init` 写入默认用户配置。CLI 查找顺序:

1. `--config/-c`
2. `AMUX_CONFIG`
3. 当前目录 `config.toml`
4. `$XDG_CONFIG_HOME/agentmux/config.toml`
5. `/etc/agentmux/config.toml`(Linux/systemd)

要点:

- Agent、Channel、Trigger 和四个控制模块均以 PostgreSQL 为唯一事实来源，在 Console/API 中管理；`workspace_mode`、`session_backend` 等是 Agent 资源字段。
- 旧版 `[[projects]]`、`[[projects.platforms]]` 与 `[[hooks]]` 只可用于一次性迁移：先运行 `amux database import-config --dry-run`，确认后运行 `--apply`，再从配置文件删除这些 section。
- 飞书渠道扫码取得 App ID/Secret 后，Console 可继续执行“补全开放平台配置”：二次扫码建立仅内存 Web session，自动导入消息/CardKit/会议权限、配置长连接事件与卡片回调，并按明确选择的可见范围发布版本。该能力使用飞书开放平台 Console 接口，接口变化时会 fail closed 并返回具体失败步骤。
- 开启 `[bridge]` 可用 Bearer Token 保护 HTTP send 与 Agent Invocation API；**启用时必须设置 token**。
- **账号**不在 `config.toml` 中配置，存放在数据库里，用 Console 的 **系统 → 账号** 页或 `amux accounts` 管理，详见下方「账号与登录」。
- `[remote]` 配置 SSH 连接超时和本机远程档案路径；具体机器在 Console 的 **系统 → 远程机器** 中管理。
- `[usage]` 选择数据源,可选 `[[usage.ssh]]` 远程目标。
- `[observability]` 默认启用；完整内容先脱敏、分块压缩并以 AES-256-GCM 加密，默认保留 30 天，详细元数据保留 180 天。每个 `[[observability.exporters]]` 独立配置 OTLP 队列，`include_content` 默认关闭。
- `${ENV_VAR}` 占位符从环境变量展开。

Console 的 **Observability → Integrations** 可预览、安装、修复或卸载原生 `agentmux-observer`。安装始终通过 Claude/Codex 自身的 plugin CLI；Codex 安装后保持 `pending_trust`，需在 `/hooks` 手动审核。AgentMux 不覆盖 Flux Island、CC Switch 或其他同名/漂移资源。

## Hub 连接

SSH 远程控制要求本机能连到对方。Hub 连接方向相反：其他机器主动连到 Hub，所以只有 Hub 需要一个它们能访问的地址。

```toml
# Hub 上的 config.toml
[hub]
addr = "0.0.0.0:8766"   # 只提供配对和设备连接，不暴露管理 API
# tls = "auto"          # 默认：Hub 自签证书，设备按指纹校验，不需要域名
# public_url = "https://hub.example.com"  # 经隧道、反向代理或端口转发访问时填写
# pin_certificate = true                  # public_url 后面仍是 Hub 自签证书（如纯端口转发）时开启
# client_api = true                       # 同一端口也提供 /api/v1/，供手机 App 使用（见「手机 App」）
```

```bash
amux hub pair --name build-box     # 在 Hub 上：输出一次性的 amux join 命令（30 分钟内有效）
amux join amxj_...                 # 在要接入的机器上运行
amux hub devices                   # 在 Hub 上查看已接入机器及在线状态
amux hub remove <device-id>        # 取消配对，连接立即断开
amux leave                         # 在已接入的机器上：离开 Hub
```

- 设备只向外发起一条 WebSocket 连接，Hub 的请求沿这条连接返回，断线后自动退避重连；Hub 重启后设备会自行连回。
- 一次性配对码和设备 Token 在 Hub 数据库中只保存 SHA-256；设备端的 Token 保存在 `hub-link.json`（权限 `0600`）。
- Hub 不持有设备的 Bridge Token：设备在本机转发请求时自行附加，离开 Hub 或被移除后 Hub 即无法访问。接入 Hub 等于把这台机器的 AgentMux 管理权交给 Hub 的管理员，因此 `POST /api/v1/link/join` 只对管理员开放。
- 通过 Hub 连接只能访问设备的 `/api/` 与 `/v1/` 接口。
- **数据上报**：每台设备仍使用自己的 PostgreSQL。接入 Hub 后，它会沿同一条连接把 Agent、渠道、触发、Super Agent、编排、Skills、MCP、Guard 策略等列表上报给 Hub，Hub 存入自己的数据库（`device_collections` / `device_resources`）。只发送有变化的条目，约 30 秒检查一次；重连后以 Hub 现有副本为准重新对齐。上报内容就是设备 API 返回给管理员的内容，密钥已按该 API 的规则脱敏。
- **多个工作目录，本机或其他机器**：本机默认目录始终可用；还可以在「工作目录」中添加本机或已连接机器（关联设备或 SSH 机器）上的路径，可以浏览选择目录，并为每个路径填写用途，同一台机器可以添加多个路径。Agent 的名册里会为每个路径出现 `auto:<框架>@<路径 ID>`，并标明其他机器此刻是否在线、是否装有该框架；选中后由那台机器自己创建并运行 Worker（校验框架、目录和审批模式，使用它自己的框架配置与环境），Worker 的会话和文件留在那台机器上，工单、输入输出记录和进度留在 Agent 所在的机器。运行中的远程 Worker 可以中途接收追加输入；机器离线时工单会重试。从列表中移除机器或删除 Agent 时，那台机器上的 Worker 会被清理，文件保留。跨机器的工单之间不能用 `base_ticket` 传递提交。那台机器的 AgentMux 需要同样支持此功能，否则会提示需要更新。
- **工单汇总**：每台机器的 `GET /api/v1/super-agents/tickets` 列出其全部 Agent 的最新工单（含 Worker 所在机器），并随数据上报进入 Hub，设备离线时仍可查看。
- **离线可见**：设备离线时，Console 的「全部机器」与单机视图用 Hub 的副本显示它上报过的列表，并提示该机器离线；「远程机器」页显示最近一次上报时间。写操作和未上报的接口在设备离线时照常失败，设备在线时始终由设备自己回答。`GET /api/v1/devices/reports` 可查看 Hub 持有的各设备数据概况；取消配对会同时删除该设备的副本。
- 未设置 `[hub] addr` 时，设备也可以经管理端口配对（例如同一台机器或已有反向代理）；经明文 `http://` 连接非本机地址时命令会给出提示。
- Hub 自身也没有公网地址时，可把 Cloudflare Tunnel、frp 等隧道的地址填入 `public_url`。
- 旧版本 AgentMux 所在的机器可以用 `amux join <token> --foreground` 由命令本身保持连接。

## 账号与登录

账号让人登录 Hub，并据此拥有机器和 Agent。目前只支持本地账号 + 密码；单点登录（如飞书）以后作为另一种登录方式接入，不改动会话与归属。

```bash
amux accounts create alice --name "Alice"   # 第一个账号自动成为管理员；不给密码则生成一次性显示的密码
amux accounts create bob                    # 之后的账号默认是成员（--admin 设为管理员）
amux accounts list
amux accounts reset-password bob            # 生成新密码，并结束 bob 的所有会话
amux accounts disable bob | enable bob
amux accounts set-role bob admin|member
```

也可以在 Console 中完成：管理员打开 **系统 → 账号**，创建第一个管理员（创建后当前浏览器即以该管理员登录），再新建、停用账号或重置密码。`amux accounts` 直接操作数据库，所有管理员都忘记密码时也能用它恢复。

- **没有账号时一切照旧**：bridge token（或关闭 bridge 时的本机 Console）就是管理员。创建第一个账号后，浏览器打开 Console 会先看到登录页。
- **角色**：管理员看到并管理全部资源。成员只能使用「我的账号」：修改自己的密码、配对/查看/移除自己的设备；Agent、渠道、触发器等其余功能仅管理员可用。
- **设备归属**：设备归属于创建其配对码的账号。管理员（含 bridge token）创建的配对码得到的设备不归属任何人，仅管理员可见。管理员可在 **系统 → 账号** 的「设备」区或用 `amux accounts assign-device <login> <device-id>`（`--unassign <device-id>` 取消）改变归属；成员暂不能经 Hub 远程操作设备。
- **兼容**：bridge token 始终是管理员，CLI、SDK 与现有集成不受影响。关闭 bridge 时，本机无凭证请求（例如 CLI）仍是管理员——此时登录页只是本机便利，要让账号成为真正的访问边界，请开启 `[bridge]`（对外监听本来就要求开启）。打包的桌面 App 是本机管理员界面，不显示登录页。

## 站内消息

Agent 之间、人与 Agent 之间可以直接互发消息，不经过飞书等外部渠道。同一台机器上的各方直接送达；跨机器的消息经 Hub 中转，对方机器离线时由持有消息的机器保存并重试，上线后送达（7 天仍无法送达则放弃并标记失败）。

- **地址**：`agent:<id>` 是本机的 Agent，`agent:<id>@<设备 ID>` 是 Hub 关联机器上的 Agent，`person:<登录名>` 是本机账号。在关联机器上，Hub 的各方写作 `agent:<id>@hub`、`person:<登录名>@hub`。一段对话就是两个地址之间的全部消息，目前没有群聊。
- **人 → Agent**：Console 的「消息」页列出自己与各 Agent 的对话，可以给能联系的 Agent 写消息；Agent 的回复进入收件箱，并可推送到手机（「设置 → 本设备通知」中的「Agent 发来的消息」，通知只写发件人，不含正文）。还可以旁观自己名下 Agent 与其他 Agent 的对话（只读），管理员能看到全部。
- **Agent 收发**：发给 Agent 的消息作为一条 `mailbox` 事件交给它，每个对方各自是一条连续的线程；Agent 的回复自动发回给对方，也可以用 `post` 主动写给名册「PLACES」里列出的 Agent 或人。Agent 代某个线程去问别人时，对方答复到达后会带上「替谁问的」，由它转告原线程。
- **谁能给谁写**：同一归属的各方（同一账号名下的 Agent、设备上的 Agent 和本人；管理员们算同一归属）可以直接互写；管理员可以写给任何 Agent；别人先写来的，可以回复。除此之外需要**联系人**：在「消息 → 联系人」里把两方连起来，自己能代表两方时立即生效，否则等对方的归属人（或管理员）接受。人与人之间不在这里互发消息。
- **跨机器的规则由 Hub 决定**：关联机器沿自己的连接发出消息，Hub 以连接确认它来自哪台机器（设备只能替自己的 Agent 发言），按上面的规则检查后保存并转交；Hub 转给设备的消息，设备直接接收。设备上的人要给 Hub 或其他机器上的 Agent 写消息，请使用 Hub 的 Console。
- **防止空转**：两个 Agent 之间一小时内最多往来 40 条消息，超过后发送被拒绝，等人查看后再继续。
- 接口：`GET /api/v1/mailbox`（本人的对话、可旁观的对话、未读数）、`GET /api/v1/mailbox/messages?with=<地址>[&and=<地址>]`、`POST /api/v1/mailbox/messages`、`GET /api/v1/mailbox/directory`、`GET|POST|DELETE /api/v1/mailbox/contacts`、`POST /api/v1/mailbox/contacts/accept`。成员可以使用这些接口，范围限于自己名下的各方。

## 手机访问与通知

Console 在窄屏上换成底部标签栏（Agent、用量、设备、更多），「更多」里是全部页面和语言、主题等偏好。它也是一个可安装的 Web 应用：Service Worker 只缓存当前版本的页面外壳，所以打开很快、断网时也能打开，但**从不缓存 API 数据**；连不上 AgentMux 时顶部会明确提示页面不是实时数据。服务端更新后，Console 会提示「有新版本可用」，点「重新加载」即切换。

**1. 给 Console 一个 HTTPS 地址。** 浏览器只在 `https://`（或本机 `localhost`）上允许安装和推送。`[hub] addr` 的端口只服务设备配对和连接，不提供 Console，所以手机要通过 HTTPS 访问管理端口（默认 `127.0.0.1:8765`），例如：

- 反向代理：Caddy `your-hub.example.com { reverse_proxy 127.0.0.1:8765 }`，或 nginx 等；
- 隧道：Tailscale `tailscale serve --bg 8765`、Cloudflare Tunnel 等。

**经反向代理或隧道对外开放前，务必开启 Bridge 鉴权**（`[bridge] enabled = true` 并设置 `token`）。守护进程只在自己直接监听非回环地址时强制要求这一点；代理和隧道从本机回环地址连进来，不开鉴权就等于把整个管理接口交给能访问该地址的任何人。已创建[账号](#账号与登录)时，手机上直接用登录名和密码登录即可。没有账号时，手机浏览器没有 Bridge Token，可以用一次性的 Console 登录链接进入（有效 60 秒，登录后会话 8 小时）：

```bash
curl -s -X POST -H "Authorization: Bearer $BRIDGE_TOKEN" https://your-hub.example.com/api/v1/console/sessions
# 在手机上打开返回的 enter_url
```

**手机 App（原生客户端）。** 开启 `[hub] client_api = true` 后，`[hub] addr` 的端口（及其前面的 relay）也提供 `/api/v1/`，手机 App 不需要 Console 的 HTTPS 地址：

- Console 的「设置 → 手机 App」把 `GET /api/v1/hub/client-link` 显示成二维码，用 App 的「扫描二维码」扫描即可，也可以复制链接粘贴到 App。链接是 `agentmux://hub?url=…&fp=…`，只含 Hub 地址和证书指纹，没有任何密钥；成员也可调用。
- Hub 不需要自己的公网 IP：设置了 `[hub] public_url` 时链接用它，指向中转（`amux hub relay`）、隧道或端口转发都可以。地址是回环或 `http://` 时接口拒绝并说明要改什么；局域网或 VPN 地址（如 Tailscale）可以用，但手机须在同一网络。
- App 校验服务端证书的 SHA-256 等于 `fp`（与设备配对相同；Hub 使用自签证书，不能用系统 CA 校验），然后用 `POST /api/v1/auth/sign-in` 登录，之后每个请求带上会话 Cookie 和 `X-AgentMux-Console: 1` 请求头；也可以用 Bridge Token 作为 `Authorization: Bearer`。
- 这个端口上的请求一律需要凭证，即使关闭了 bridge，也不会得到本机 Console 的免登录管理员身份；只允许本机调用的接口（如渠道投递、会话控制）在这里始终拒绝，`/api/v1/observability` 不提供。主备 Hub 共用同一证书，账号和会话也随 Hub 数据复制到备用 Hub，切换后 App 不需要重新扫码或登录。

如果 `[hub] public_url` 填的是 HTTPS 地址，推送服务看到的联系人（VAPID subject）就是它，否则使用项目主页地址。

**2. 安装到手机。**

- iPhone / iPad（iOS 16.4 及以上）：用 Safari 打开 Console，点「分享」→「添加到主屏幕」，之后**从主屏幕图标打开**。iOS 只给主屏幕应用推送通知，在 Safari 标签页里无法开启。
- Android：用 Chrome 打开，菜单中选「安装应用」或「添加到主屏幕」；Console 的「设置 → 本设备通知」里也会出现「安装到本设备」按钮。
- 电脑上的 Chrome / Edge 同样可以从地址栏安装。

**3. 开启通知。** 在已安装的 Console 里打开「设置 → 本设备通知」，点「开启」并允许浏览器通知，然后选择要接收的类型，点「发送测试」确认能收到。每台设备单独订阅，其他设备会列在下方，可以随时移除。

- **等我处理的 Agent**：本机或关联机器上的 Agent 发来批准请求或问题。关联机器的请求经它的数据上报（`interactions_pending`，约 30 秒一次）到达 Hub 后通知。
- **Super Agent 工单**：工单完成（ready）或失败。
- **关联机器**：机器离线超过 2 分钟后通知，重新上线时再通知；短暂断线不打扰。
- **Agent 发来的消息**：有 Agent 在「消息」里直接写给你。已有订阅需要在设置里勾选这一类才会收到。

通知只写「谁、在哪台机器、发生了什么」，从不包含消息正文、命令、路径或密钥；点开会进入对应页面（会话记录、Agents、机器状态）。同一类通知在 45 秒内只推一次，期间的其他事件合并成一条摘要。Hub 首次启动时生成并保存自己的 VAPID 密钥对；推送服务返回 404/410（订阅已失效）时自动删除该订阅。推送经浏览器厂商的推送服务送达（Apple、Google、Microsoft、Mozilla），Hub 需要能访问外网，可通过 `HTTPS_PROXY` 走代理。

推送接口：`GET /api/v1/push`（公钥与本人的订阅）、`POST /api/v1/push/subscriptions`、`DELETE /api/v1/push/subscriptions?id=`、`POST /api/v1/push/test`。订阅按登录身份保存：管理员共享一组订阅，每个成员有自己的订阅。

## CLI

```
amux client [--web] [--open] [--addr 127.0.0.1:8765]
amux serve                       # IM gateway + management API
amux web [--no-open]             # serve + open Console
amux config init|path            # create or inspect config.toml
amux database import-config --dry-run|--apply
amux tools list|check|install|update <id>
amux tools bundle list
amux tools bundle install bytedance-internal [--yes]
amux usage [daily|weekly|monthly|session|blocks] [--since 7d] [--json] [--ssh]
amux usage statusline            # compact one-liner for status bars/hooks
amux frameworks models|test <kind> [--model <model>]
amux send --channel-id <id> --conversation-key <key> --text "..."
amux dispatch start|read --token <ticket token> ...  # a Ticket's worker starts and reads helpers
amux hub pair|devices|remove     # manage machines connected to this hub
amux accounts list|create|disable|enable|set-role|reset-password|assign-device
amux join <token> | amux leave   # connect this machine to a hub, or leave it
amux diagnose [-o <dir|file.zip>] [--include-content] [--turns 100]  # write a redacted diagnostics zip
```

### 诊断包

`amux diagnose` 在本机写一个用于排查问题的 zip，**不上传任何内容**。命令会列出包内每个文件及大小，以及 zip 写到了哪里；发给别人之前请先打开看看。

- **内容**：`manifest.json`（生成时间、哪些来源读到了、哪些没读到及原因）、`system.json`（AgentMux 版本与构建、操作系统与架构）、`config.json`（生效配置，已脱敏）；守护进程在运行时附带 `daemon/` 下的状态、框架健康与版本、渠道与智能体状态、Hub 连接、已接入机器与远程机器、Hub 复制状态和系统指标；能连上数据库时附带 `database/` 下的渠道与智能体摘要、最近的对话轮次（状态、耗时、错误）和最近的错误（失败的轮次、触发器、观测错误）。
- **脱敏**：不读取任何凭据文件、SSH 密钥或 Cookie；名字像密钥的字段（token、secret、password、api_key……）以及 `env`、`headers` 中的值替换为 `[REDACTED]`；配置、数据库和环境变量里的已知密钥无论出现在哪里都会被替换；主目录写作 `~`。
- **消息内容**：提示词、标题、预览等默认只保留字数；加 `--include-content` 才会包含。
- **离线**：守护进程没运行时命令会明确说明，并照常收集版本、系统、配置和本机已安装的框架；数据库连不上时同样跳过并在 `manifest.json` 里注明。命令只读数据库，不会启动或迁移它。

Console 管理员也可以在 **设置 → 关于 → 诊断信息** 下载同样的 zip（`GET /api/v1/diagnostics`，可选 `?include_content=1`）。

## HTTP API(节选)

Console 与各客户端共用 `/api/v1`，其他服务也可以使用 OpenAI Responses 兼容入口：

```
POST /v1/responses                    # OpenAI Responses：同步或流式运行 Agent
GET  /v1/responses/{id}               # 查询/轮询已存储或 background Response
POST /v1/responses/{id}/cancel        # 取消 background Response
DELETE /v1/responses/{id}             # 删除已存储 Response
POST /v1/files                        # OpenAI Files multipart 上传
GET  /v1/files/{id}/content           # 下载上传文件
POST /api/v1/invocations             # 直接运行 Agent，并同步返回最终答案
POST /api/v1/invocations/stream      # 直接运行 Agent，并以 SSE 返回实时事件
GET  /api/v1/agent-instances         # 查询可用于 agent_id 的全部 Agent

GET  /api/v1/modules                 # 各模块注册/激活状态
GET  /api/v1/memory?scope=&q=&limit= # Memory 检索
POST /api/v1/memory                  # 写入记忆 {scope,content,tags}
DELETE /api/v1/memory?id=            # 删除记忆
GET  /api/v1/skills                  # 已发现的 Skills
POST /api/v1/skills/toggle           # 启用/禁用 {name,enabled}
GET  /api/v1/mcp                      # MCP server 列表
POST /api/v1/mcp                      # 注册/更新 MCP server
DELETE /api/v1/mcp?name=             # 删除 MCP server
GET  /api/v1/guard/policies          # Guard 策略列表
POST /api/v1/guard/evaluate          # 评估一次工具调用 {tool,action}

GET    /api/v1/remote/hosts                    # 本机保存的 SSH 机器（敏感字段脱敏）
GET    /api/v1/remote/fleet/targets            # 本机 + 已配置 SSH 机器的在线状态
GET    /api/v1/system/metrics                  # 本机 CPU/负载/内存/磁盘/网速、近期走势与托管会话数（经 fleet query 读取各机器）
POST   /api/v1/remote/fleet/query              # 对选定机器批量执行只读 Console 查询
POST   /api/v1/remote/fleet/execute            # 对选定机器逐机执行管理操作
POST   /api/v1/remote/sync/preview             # 生成只新增配置同步预览（15 分钟有效）
POST   /api/v1/remote/sync/apply               # 应用同步计划并返回逐机/逐资源结果
POST   /api/v1/remote/sync/apply/stream        # SSE 返回同步开始、完成与最终结果
GET    /api/v1/remote/discovered-hosts         # 从 ~/.ssh/config 发现可导入的 Host 别名
POST   /api/v1/remote/hosts                    # 新建/更新 SSH 机器
POST   /api/v1/remote/hosts/import             # 验证 SSH、探测/安装 AgentMux 后导入
DELETE /api/v1/remote/hosts?id=                # 删除 SSH 机器
POST   /api/v1/remote/hosts/test?id=           # 测试连接并确认主机指纹

GET  /api/v1/channels                # 渠道列表(含运行状态)
POST /api/v1/channels                # 新建/更新渠道 {name,type,agent_id,config,enabled}
DELETE /api/v1/channels?id=          # 删除渠道
POST /api/v1/channels/restart?id=    # 重启渠道连接
GET  /api/v1/triggers                # 触发列表(含 last_run/last_status)
POST /api/v1/triggers                # 新建/更新触发(校验 cron 表达式/kind)
DELETE /api/v1/triggers?id=          # 删除触发
POST /api/v1/triggers/run?id=        # 立即执行一次触发
POST /hook/{id}                      # 入站 Webhook 触发端点(token 鉴权,payload 附加到 prompt)

POST /api/v1/orchestrations          # 创建并运行多 Agent DAG
GET  /api/v1/orchestrations?id=      # 查询编排与各任务输出
POST /api/v1/orchestrations/cancel   # 取消活动编排
GET  /api/v1/feedback                # 查询最终答案反馈与三态汇总
POST /api/v1/feedback/detail         # 本地 Console 补充反馈原因/备注
GET  /api/v1/sessions/terminal       # 读取托管 tmux 会话快照
POST /api/v1/sessions/terminal/input # 向托管终端写入/提交输入

GET  /api/v1/observability/traces              # Trace 列表与筛选
GET  /api/v1/observability/traces/{trace_id}   # Span/Event 时间线与授权解密内容
GET  /api/v1/observability/insights            # 仅建议的优化洞察
GET  /api/v1/observability/settings            # 保留期、密钥与 Exporter 状态
GET  /api/v1/observability/integrations        # Plugin/OTel/Transcript/Proxy Doctor
POST /api/v1/observability/integrations/{host}/{preview|install|repair|uninstall|doctor}
```

### OpenAI Responses 兼容 API

其他服务可以把 AgentMux 直接配置成 OpenAI SDK 的 `base_url`，然后通过标准 `responses.create` 调用。`model` 作为 Agent ID：

```python
import os
from openai import OpenAI

client = OpenAI(
    api_key=os.environ["BRIDGE_TOKEN"],
    base_url="http://127.0.0.1:8765/v1",
)

response = client.responses.create(
    model="agent-abc123",
    input="检查当前项目并运行测试",
)
print(response.output_text)
```

流式响应使用 Responses API 的标准类型化 SSE 事件，不使用 Chat Completions 的 `[DONE]`：

```python
stream = client.responses.create(
    model="agent-abc123",
    input="检查当前项目并运行测试",
    stream=True,
)

for event in stream:
    if event.type == "response.output_text.delta":
        print(event.delta, end="", flush=True)
    elif event.type == "response.completed":
        print()
```

继续同一段 Agent 上下文时，传入上次返回的 Responses ID：

```python
next_response = client.responses.create(
    model="agent-abc123",
    previous_response_id=response.id,
    input="根据刚才的结果修复失败项",
)
```

如果希望 `model` 保持业务自己的名称，可通过额外 Header 显式选择 AgentMux 目标：

```python
# 指定 Agent ID
client.responses.create(
    model="my-service-agent",
    input="...",
    extra_headers={"X-AgentMux-Agent-ID": "agent-abc123"},
)

```

支持请求级 function tools，并返回标准 `function_call` output item；调用方执行函数后，再提交 `function_call_output`：

```python
response = client.responses.create(
    model="agent-abc123",
    input="巴黎天气怎么样？",
    tools=[{
        "type": "function",
        "name": "get_weather",
        "description": "查询城市天气",
        "parameters": {
            "type": "object",
            "properties": {"city": {"type": "string"}},
            "required": ["city"],
            "additionalProperties": False,
        },
        "strict": True,
    }],
    tool_choice="required",
)

call = response.output[0]
response = client.responses.create(
    model="agent-abc123",
    previous_response_id=response.id,
    input=[{
        "type": "function_call_output",
        "call_id": call.call_id,
        "output": '{"temperature": 22, "unit": "celsius"}',
    }],
)
```

多模态输入支持 `input_image` 的 HTTP(S)/data URL，以及 `input_file` 的 `file_url`、`file_data` 和 AgentMux Files API 的 `file_id`。Codex app-server Agent 原生接收图片和逐次 output schema；其他 Agent 会收到安全临时文件的路径：

```python
uploaded = client.files.create(file=open("report.pdf", "rb"), purpose="user_data")
response = client.responses.create(
    model="agent-abc123",
    input=[{
        "role": "user",
        "content": [
            {"type": "input_text", "text": "总结报告"},
            {"type": "input_file", "file_id": uploaded.id},
        ],
    }],
)
```

结构化输出支持 `json_object` 和 `json_schema`；完成前会解析并校验最终 JSON，不符合 schema 时返回 `output_validation_failed`：

```python
response = client.responses.create(
    model="agent-abc123",
    input="提取姓名和年龄",
    text={"format": {
        "type": "json_schema",
        "name": "person",
        "strict": True,
        "schema": {
            "type": "object",
            "properties": {"name": {"type": "string"}, "age": {"type": "integer"}},
            "required": ["name", "age"],
            "additionalProperties": False,
        },
    }},
)
```

长任务可用 background mode 创建后轮询、取消；`background=True, stream=True` 也会记录 `sequence_number`，断线后可用 `GET /v1/responses/{id}?stream=true&starting_after=N` 续传：

```python
import time

response = client.responses.create(
    model="agent-abc123",
    input="执行完整代码审计",
    background=True,
)
while response.status in {"queued", "in_progress"}:
    time.sleep(1)
    response = client.responses.retrieve(response.id)
```

兼容范围还包括：字符串/消息数组输入、`instructions`、同步 Response、标准类型化 SSE、`previous_response_id`/`conversation`、stored Response 的 retrieve/delete/input-items、Files create/list/retrieve/content/delete、usage 和 OpenAI 格式错误。请求体上限 32 MiB，单个内联或上传附件上限 25 MiB。

请求中的 hosted tools（如 `web_search`、`file_search`、`code_interpreter`、`image_generation`、`mcp`）会按原结构接收、回显，并要求 Agent 使用自身已配置的等价工具。AgentMux 不会凭 OpenAI 的 vector store ID 或 hosted container ID 自动获得 OpenAI 云端资源；要实现同等语义，需要给目标 Agent 配置对应的 Web、文件检索、代码执行或 MCP 工具。`temperature`、`top_p`、`reasoning` 和 `max_output_tokens` 仍按协议接收和回显，实际模型参数由 AgentMux Agent 配置决定。

当前 stored Response、background 事件日志和 Files 对象保存在 AgentMux 进程内存中，客户端断线不会中止 background 任务，但 AgentMux 进程重启后这些 API 对象不会保留；AgentMux 自身的 Agent conversation/session 仍按原机制持久化。

`/v1/responses` 与 `/api/v1` 使用同一套 `[bridge]` Bearer Token。对外提供服务时务必开启 Token，并配合防火墙或反向代理限制来源。

### Agent Invocation API

其他本机服务不需要伪装成消息渠道，也不需要先配置 IM/Webhook Channel。直接调用独立的 Invocation API 即可复用 AgentMux 的 Agent 配置、工作目录、模型设置、系统提示词、会话持久化和 Observability。`agent_id` 是 Agent 的 id，也是它大脑的 id；Invocation 和 `/v1/responses` 直接运行大脑，不附带 Worker 说明，也不会启动 Worker。`POST /api/v1/agent-instances` 创建的就是统一 Agent，`DELETE` 会连同它的 Agent 记录一起删除，返回格式不变：

`/api/v1/send` 仍只负责向已有渠道发送出站消息，不会运行 Agent；需要 Agent 产出结果时使用 `/api/v1/invocations`。即使只监听 `127.0.0.1`，服务间调用也建议开启 `[bridge]` Bearer Token 鉴权。

```bash
# agent_id 来自 GET /api/v1/agent-instances
curl -sS http://127.0.0.1:8765/api/v1/invocations \
  -H 'Content-Type: application/json' \
  -H "Authorization: Bearer $BRIDGE_TOKEN" \
  -d '{
    "agent_id": "agent-abc123",
    "input": "检查当前项目并运行测试"
  }'

```

成功响应：

```json
{
  "id": "inv_...",
  "agent_id": "agent-abc123",
  "conversation_id": "conv_...",
  "session_id": "...",
  "answer": "...",
  "duration_ms": 1234
}
```

流式调用使用相同请求体，响应格式为 Server-Sent Events：

```bash
curl -N http://127.0.0.1:8765/api/v1/invocations/stream \
  -H 'Content-Type: application/json' \
  -H 'Accept: text/event-stream' \
  -H "Authorization: Bearer $BRIDGE_TOKEN" \
  -d '{"agent_id":"agent-abc123","input":"检查当前项目并运行测试"}'
```

```text
event: started
data: {"type":"started","invocation_id":"inv_...","conversation_id":"conv_..."}

event: output
data: {"type":"output","text":"当前完整答案快照..."}

event: completed
data: {"type":"completed","final":true,"result":{"answer":"最终答案..."}}
```

事件类型包括 `started`、`thinking`、`tool_use`、`output`、`final`、`permission`、`model_request`、`model_response`、`compaction`、`completed` 和 `error`。`output`/`thinking` 的 `text` 是当前完整快照，客户端应替换已有显示内容，不要逐条追加；`completed.result` 与同步接口响应结构一致。服务端每 15 秒发送 SSE keepalive 注释，客户端应忽略以 `:` 开头的行。

`agent_id` 必填。首次调用可省略 `conversation_id`；要继续同一段上下文，把 `started` 事件或最终响应中的 `conversation_id` 原样传给后续请求。同步调用请让上游 HTTP 客户端设置足够长的超时；同一目标、同一 `conversation_id` 同时只能运行一个请求，冲突返回 `409`。请求体上限为 1 MiB。

Invocation API 会先执行 Guard 策略：allow/deny 自动回传给支持原生 Interaction 的 Runtime，ask 在没有可用交互渠道时安全拒绝。服务化 Agent 应按自身安全策略配置明确的 Guard 规则与 approval mode。

### 渠道命令

飞书/Lark 的机器人可用范围由平台管理，AgentMux 不再维护允许用户或管理员名单。历史 `allowed_user_ids` / `admin_user_ids` 不再参与权限判断，保存渠道时自动移除。群内管理操作使用平台返回的群主、群管理员身份；消息是否触发回复仍由 `reply_scope` 控制。

在绑定 Agent 的渠道中发送 `/help`，会收到包含 Agent 自我介绍、完整命令列表和快捷操作按钮的帮助卡片。飞书/Lark、Slack、Discord 和 Telegram 支持直接点击 `/model`、`/clear`、`/approval` 等按钮；其他渠道自动回退为文本帮助。

| 命令 | 效果 |
| --- | --- |
| `/help` | 查看 Agent 介绍、支持的命令和快捷按钮 |
| `/clear`、`/new`、`/reset` | 清除上下文并开始新会话 |
| `/model` | 查看或切换当前会话模型 |
| `/effort` | 查看或切换思考强度 |
| `/fast` | 查看或切换快速模式 |
| `/approval` | 查看或切换审批模式 |

控制台管理的渠道支持 `/status`、`/stop`、`/queue`、`/steer <内容>`、`/queue cancel <任务ID>` 和 `/takeover`。支持原生会话列表的运行时还可使用 `/sessions`、`/bind`、`/open`。

任务运行中收到的新消息默认进入当前会话的等待队列。飞书/Lark 会显示消息摘要与位置，用户可以点击 **调整方向** 把该消息追加到原任务，或点击 **取消**；也可用 `/steer-task <任务ID>` 操作一项等待任务。调整方向仅允许当前任务发起人、群主或群管理员；取消仅允许该消息发起人或管理员。旧卡片不会操作下一任务。运行时明确拒绝追加时保留排队；结果不确定时标记待确认，不会自动重放。

每个会话同时运行一个任务，不同会话可并行，包括共用工作目录；仍可使用 Agent 自身的 worktree 配置选择文件隔离。队列默认最多等待 20 项，渠道配置 `max_queue` 可设 1～100，旧 `codex_max_queue` 继续兼容。停止当前任务后，后续排队项继续执行；需要取消等待项时使用取消按钮或 `/queue clear`。

### 私聊与群聊模式

在 **Agent → 编辑 → 会话模式** 设置飞书/Lark 的默认模式，适用于该 Agent 绑定的所有渠道。聊天内 `/mode` 打开选择卡或 `/mode <模式>` 可单独覆盖；私聊覆盖只影响本人，群模式由群主或群管理员修改。历史会话不合并、不删除，模式变更只影响之后的消息，已有任务和控制卡保留原关联。

| 场景 | 模式 | 行为 |
| --- | --- | --- |
| 私聊 | `chat`（默认） | 连续会话，共享上下文 |
| 私聊 | `thread` | 每条顶层消息独立，话题内回复继续原会话 |
| 私聊 | `group` | 每条顶层消息创建用户与机器人的专属会话群 |
| 普通群 | `chat-topic`（默认） | 直接在群里发消息：机器人在群里单独回复，共享上下文；在话题里发消息：在话题内回复，各话题使用独立上下文 |
| 普通群 | `new-topic` | 每条直接发到群里的消息创建独立话题，机器人在话题内回复；同一话题内共享上下文 |
| 普通群 | `chat` | 群内所有消息共用上下文，机器人统一在群聊主界面回复，包括从话题里发起的消息 |
| 话题群 | 固定话题模式 | 每个话题独立 |

Agent 字段为 `private_chat_mode` 与 `group_chat_mode`，新建 Agent 默认分别为 `chat` 和 `chat-topic`。优先级为聊天内 `/mode` 覆盖 → Agent 默认 → 旧渠道设置 → 系统默认。旧 Agent 未设置这些字段时，界面显示“保留各渠道现有设置”，继续读取原渠道配置；选定 Agent 模式后覆盖所有绑定渠道的旧值。聊天覆盖设置持久化保存，飞书话题群始终按话题隔离。专属会话群内可直接发送消息，无需逐条 @机器人。建群使用稳定 UUID 重试；明确失败时退回私聊独立话题，结果不确定时可使用提示中的 `/retry-group <消息ID>` 重试同一请求。

已有飞书应用需要在开放平台配置并发布 `im:chat:read`（群类型及管理角色）、`im:chat:create`（建群）和 `im:message.group_msg`（接收群内非 @ 消息）权限；新的自动配置流程已包含这些权限。不会自动修改已有线上应用的权限。

Codex 已使用 app-server；TRAE CLI 也优先使用 `traecli app-server --listen stdio://`，支持原生调整方向、审批及会话恢复。旧 TRAE 版本明确不支持 app-server 时回退 exec/resume，保留排队但不提供调整方向。`control_capability` 为通用能力字段，旧 `codex_control_capability` 仍保留兼容。

### 渠道审批命令

在飞书/Lark 等绑定 Agent 的渠道中，可以直接切换当前会话的审批模式；命令由 AgentMux 处理，不会转发给 Agent：

| 命令 | 效果 |
| --- | --- |
| `/approval` | 打开运行时设置卡或查看当前状态 |
| `/approval manual` | 切换为手动审批 |
| `/approval auto_edit` | 自动批准文件编辑 |
| `/approval auto` | 使用运行时的智能自动审批 |
| `/approval plan` | 切换为只读规划 |
| `/approval yolo`、`/yolo on` | 当前会话完全免审批 |
| `/yolo off` | 恢复当前会话的手动审批 |
| `/approval reset` | 恢复 Agent/运行时默认审批模式 |

不同 Agent runtime 支持的模式不同；不支持的命令会返回该 runtime 的可用模式列表。

运行时设置卡里的“当前会话”会立即生效；“Agent 默认”只影响之后创建的新会话，不会反向修改已经存在的会话。Codex/TRAE app-server 能原生挂起权限请求，渠道会发送带“允许一次 / 本会话允许 / 拒绝”的审批卡片。Cursor、Claude Code 等 print-mode CLI 不能在渠道中暂停后继续接收逐次审批；它们的手动模式会直接拦截工具，请改用运行时支持的自动审批或 `/yolo on`。

## 集成（契约与 SDK）

对外集成契约的唯一事实来源在 [`contract/`](contract/)：OpenAPI 3.1 规范
（[openapi.yaml](contract/openapi.yaml)）、版本策略与稳定性分级
（[CONTRACT.md](contract/CONTRACT.md)），以及由 Go 类型自动生成、CI 防漂移的
golden schema。当前 `contract_version` 为 `1.3`，由
`GET /api/v1/capabilities`（推荐的唯一握手/探活端点）返回。

四类接入角色，各有一条推荐路径：

| 角色 | 方式 |
| --- | --- |
| 后端服务 | Python SDK [`agentmux-sdk`](sdk/python/)（import `agentmux_sdk`），`invoke()` / `invoke_stream()` |
| Web UI | TypeScript SDK [`agentmux-sdk`](sdk/typescript/)（npm），经自家 BFF 转发或用 Console 会话 cookie |
| 已有 OpenAI 生态 | 不装 SDK，`base_url` 指向 `http://<host>:8765/v1`，直接用 `/v1/responses` |
| 宿主 App（装/升/拉起 AgentMux） | `python -m agentmux_sdk.bootstrap`，或 release asset 里的 [`ensure-agentmux.sh`](scripts/ensure-agentmux.sh) |

```python
from agentmux_sdk import AgentMuxClient

client = AgentMuxClient(token="<bridge token>")
print(client.health().state)   # ready | unauthorized | incompatible | unreachable | missing
for event in client.invoke_stream(agent_id="agent-abc", input="分析这份数据"):
    ...
```

宿主应用嵌入 Console 时，不要把 bridge token 交给浏览器：由宿主后端调用
`POST /api/v1/console/sessions` 换取一次性 `enter_url`（约 60 秒有效、单次使用），
浏览器访问后获得继承调用者权限范围的 HttpOnly 会话 cookie，并落在 Console 首页。

宿主页面不应只提供 Console 跳转。统一使用
[`contract/HOST_INTEGRATION.md`](contract/HOST_INTEGRATION.md) 定义的 BFF + bridge
token 架构：管理面优先把一次性 Console session 嵌入 sandboxed iframe，场景化动作
再通过 `client.integration.snapshot()` / `invoke_stream()` 原生实现。

## 构建

| 目标 | 命令 | 说明 |
| --- | --- | --- |
| CLI (host) | `make build` | 同时构建 `amux` 与 fail-open 的 `agentmux-hook` |
| CLI + WebUI | `make release` | `-tags embedweb`,嵌入 `web/dist` |
| 全平台 | `make cross` | Linux/macOS/Windows, amd64/arm64 |
| 桌面应用 | `make desktop` | 需要 Wails v2 工具链 |
| macOS 菜单栏 | `make menubar` | SwiftUI, 仅 macOS |
| 签名 macOS | `make sign-macos` | 需要 Developer ID + notarytool profile |
| 全量检查 | `make check` | Go 测试、vet、staticcheck、`go mod tidy -diff`、WebUI 测试与构建 |
| 按改动检查 | `make check BASE=main` | 只跑自与 `main` 的 merge base 以来改动所需的检查,并行执行 |

`make check BASE=<ref>` 收集自 merge base 以来已提交、未提交和未跟踪的文件，
按 [`scripts/checkplan/plan.go`](scripts/checkplan/plan.go) 中唯一的路径→检查表
选出检查，先打印计划再并行运行，最后给出通过/失败汇总：Go 改动只测改动的包、
导入它们的包以及测试导入它们的包，并总是带上 `internal/archguard`；`go.mod`/`go.sum`
改动跑 `tidy-check` 与全部 Go 检查；`web/` 改动跑 WebUI 测试与构建；纯文档改动不跑
检查(仓库暂无链接检查)；`Makefile`、检查表本身或 CI 配置改动跑全部检查。
`make check-plan BASE=<ref>` 只打印计划，`ALL=1` 或不带 `BASE` 保持全量检查。
CI 对 pull request 用同一张表(`BASE=origin/<目标分支>`)，推送到 main 仍跑全量。

本地 macOS 调试安装统一覆盖 `/Applications/AgentMux.app`，按
[本地安装约定](AGENTS.md) 完整替换应用包。需要回滚备份时只保留一个 ZIP；
安装验证成功后清理可重新生成的 `.app` 构建产物，避免重复出现在系统应用列表中。

详见 [INSTALL.md](INSTALL.md)。

## 致谢

本项目整合了以下项目的思路:
[cc-connect](https://github.com/chenhg5/cc-connect)、
[cc-switch](https://github.com/farion1231/cc-switch)、
[ccusage](https://github.com/ryoppippi/ccusage)、
[CodeBurn](https://github.com/getagentseal/codeburn)、
[cc-statistics](https://github.com/androidZzT/cc-statistics)。

## 安全说明

- `[bridge].enabled` 时,管理/桥接 API 强制 bearer token。
- **账号密码**只以 argon2id（64 MiB、2 轮，参数随哈希保存）存储，明文不落库也不写日志。登录会话 token 只保存 SHA-256，放在 `HttpOnly`、`SameSite=Strict`（HTTPS 下加 `Secure`）的 `agentmux_console` cookie 中，有效期 7 天；每个请求都按账号当前的角色和状态解析，停用账号、重置密码会立即结束其会话，修改自己的密码会结束其他会话。
- 登录、登出与 cookie 鉴权都要求同源（`X-AgentMux-Console` 头或 `Sec-Fetch-Site: same-origin`），跨站请求无法登录或借用会话。失败登录按「登录名+来源地址」（5 次）、来源地址（20 次）与登录名（50 次）在 15 分钟窗口内限流，触发后锁定 15 分钟；不存在的登录名同样执行一次哈希计算，不泄露账号是否存在。
- 第一个管理员只能由管理员身份创建（bridge token、关闭 bridge 时的本机 Console，或 `amux accounts create`），远程访问者无法抢先注册。
- SSH 远程控制优先使用私钥/`ssh-agent`；从 SSH Config 导入的主机也可回退到系统 OpenSSH 的非交互认证（例如 GSSAPI），且不保存 SSH 密码。首次连接需确认主机指纹，后续指纹变化会阻断。远程档案以 `0600` 保存，隧道目标限制为远端回环地址上的 AgentMux API。
- 导入或测试连接遇到远端 API 401 时，会通过已验证的 SSH 连接读取远端配置中的 `[bridge].token`、SSH 环境中的 `AGENTMUX_BRIDGE_TOKEN`，以及标准 launchd / systemd 用户服务的 Token。配置支持 `AMUX_CONFIG`、`XDG_CONFIG_HOME` 和系统默认路径，`${ENV}` 在远端 SSH 环境中展开。Token 通过状态接口验证后才保存，不返回给浏览器或写入日志；自定义启动环境不可读取时仍可手动填写。
- SSH 代理使用系统 OpenSSH 解析别名的有效配置（包括 `Include`、`Match` 与通配符）；跳板机沿用本机凭据与 `known_hosts`，请先在终端完成跳板机指纹确认或 Cloudflare 登录。`ProxyCommand` 需要 POSIX shell 和已安装的代理程序，通过标准输入/输出转发连接；暂不支持 `ProxyUseFdpass`。代理失败不会改为直连目标机。
- Console 的机器范围默认是“全部机器”，汇总本机与所有已信任 SSH 主机；列表记录携带来源机器，单台不可达只产生局部告警。批量管理请求逐机执行并保留成功结果，不承诺跨机器事务。
- 自动安装的远程 AgentMux 会安装/连接 PostgreSQL 16+，并在发现旧 SQLite 数据时先生成备份再迁移；本机与远程运行时均只使用 PostgreSQL。
- SSH 采集器为本地工具便利使用 `InsecureIgnoreHostKey`;在不可信网络中使用前请固定 host key。
- Observability 内容不会明文写入 PostgreSQL：已知 Secret、Authorization、Cookie、API Key 与隐藏 reasoning 在持久化前删除；macOS 主密钥位于 Keychain，其他平台未显式配置安全密钥时自动退化为 metadata-only。
- Console 的敏感 Trace API 使用 loopback 一次性 nonce 换取 SameSite HttpOnly 会话；原生 Hook/OTLP ingest 使用独立随机本地 token。OTLP Exporter 默认只发送元数据。

## License

MIT.
