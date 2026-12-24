# KeelTerm 0.5.3-preview · 跨平台 GUI / Identity / 工具沙箱 / AndroidHarness

**开发预览，不是正式协议认证版本。** 在 v0.1 原始源码基础上实现 Go 核心、内嵌 Web GUI、ACP 双向协议和 MCP 工具网关的增量升级。原 v0.1 README 保存在 `docs/README-v01.md`。Android 原生方案见 `docs/ANDROID-INTEGRATION.md`。

## 0.5.3-preview 新增功能与权限说明
- Identity × Workspace × Session：身份及工作区配置、工作区默认身份、会话固定提示词快照，空闲本地会话派生与显式接管、两种导航视图。旧会话可读。外部 ACP 身份配置不保证映射；高级记忆、任意 Checkpoint 和 Consult 尚未实现。
- **全局原生执行选项**：设置 → 权限 / 沙箱 → 允许原有原生执行器。默认关闭；`sandbox.trustedNative=true` 后恢复已注册 native 工具原有 argv/Shell 语义及最小环境变量继承。模型/MCP 的独立工具权限仍有效。`shellAllow` 可选限制 native Shell；Linux 隔离 Shell 必须经过 AST Judge。原生执行没有宿主文件/网络隔离，不得声称路径授权能约束它。WASI 和 linux-bwrap 不会自动退回 native；受信 ACP/MCP stdio 另设 `trustedPeers`，MCP HTTP 另设 `allowRemoteMcp`。用户手动 PTY 和 AndroidHarness 原有原生聊天执行器保留，不是 Go 工具沙箱管理的对象。
- Go 工具库：Linux openat2 文件代理（读取及新建，不覆盖、不删除）、单次/会话/精确路径/显式父目录递归授权；路径授权默认七天，按 workspace、identity、operation、origin、root inode、policy revision 绑定，撤销及有限审计。路径对象按调用时重新解析，尚未实现长期目标文件 inode pinning 或跨平台原生文件代理。仅受控工具，不等同于 OS 沙箱。
- HTTPS GET 代理：精确域名白名单、公网地址检查、DNS pin、无跳转/代理/查询字符串/凭据，单次人工批准，64 KiB 输出。不是任意 native 网络代理。WASI 可按已批准文件构造只读内存快照，暂不支持写回。
- POSIX Shell Judge：mvdan/sh v3.12.0，精确字面 argv 规则、拒绝未知/动态 Shell 语法，不是完整能力提取器。Linux bubblewrap 实验性后端只挂载系统工具链、临时目录，无宿主工作区/网络，执行失败即拒绝。Linux 其他安全增强、Windows/macOS/Android native OS 隔离、资源/进程树控制仍待完善。未实测的后端不标为完成。
- GUI 审批队列、路径授权/撤销、状态/审计。三维 Reviewer 仍在 v0.6 路线图，当前仅确定性错误及纠错提示。Android 嵌入共享 GUI 提供相同选项；原 AndroidHarness 原生工具不共享 Go 权限库（待适配）。

## 0.4-dev 功能（保留）
- 桌面 Web GUI 增加 WASI 模块导入、SHA-256 验证、独立启用/模型/MCP 权限，工具按后端展示。导入默认禁用，无自动提权。
- wazero 1.12.0 Interpreter，WASI Preview 1；每次执行新 Runtime，默认不挂载文件系统、不传宿主环境、无网络或宿主命令接口。64 MiB 线性内存、30 秒超时、2 并发、8 MiB 模块、64 KiB 输入、stdout/stderr 各 128 KiB。不是 OS 沙箱或整个进程内存上限。旧 native 工具、PTY、ACP 子进程、MCP stdio 继续作为受信执行方式。
- 桌面、Termux 和 Android APK 的嵌入核心使用同一份源代码。AndroidHarness 原生 WASI 工具入口与嵌入 KeelTerm 独立工作区是两个入口，原有聊天不会迁移或双写。Go core 位于 :keelcore 私有进程，独立数据库；该进程仍是应用 UID，并非 isolatedProcess。原生 UI 未完全替换为 KeelTerm 数据层。
- Fork: https://github.com/cybort/AndroidHarness/tree/keelterm/integration-wazero 。Android 编译使用 `./gradlew :app:assembleDebug -PkeelWazero=true -PkeelCore=true`，ARM64/x86-64。关闭嵌入工作区将停止核心；不是常驻前台服务。Android APK 不对外暴露 ACP stdio；Android Termux 二进制支持 ACP stdio。嵌入核心的 MCP 仍为认证 loopback HTTP。

## 运行
- 解压对应平台二进制，Linux/macOS/Termux 先 `chmod +x <binary>`，Windows 直接运行 `.exe`。
- 推荐 Linux x86-64 使用 `keelterm-linux-amd64-sqlite`（需要系统 libsqlite3）；其它无 CGO 跨编译二进制使用 JSON 后端。
- `./keelterm --data ./keel-data --port 8765 --no-open gui`，复制 stderr 打印的完整本地 URL，含临时 GUI token。`--port 0` 使用随机端口。GUI、API 和 HTTP MCP 都只绑定 loopback。不要暴露给公网。
- `./keelterm --data ./keel-data acp`、`./keelterm --data ./keel-data mcp`，stdio 模式不启动 GUI。GUI/ACP 使用不同会话 namespace。MCP mode 不写会话。
- Android 二进制是 Termux 运行形式，不是 APK；放到 Termux 私有目录。Windows ConPTY 需要 Windows 10 1809+。

## 已实现
- OpenAI-compatible SSE：正文、reasoning_content、工具参数增量、JSON 响应回退、断流检测；最多 12 轮工具调用。旧工具 registry/Skills 保留。
- 认证 SSE 事件：全局变更通知 + session cursor 增量，断开重连。GUI fallback 每 5 秒刷新。
- Linux/Android/macOS PTY 与 Windows ConPTY 后端；xterm.js/FitAddon 显示、键盘、输入、resize、1 MiB ring buffer。终端为用户手动操作，不自动暴露给模型或 MCP。仅 Linux PTY 运行实测，其它目标仅交叉编译。
- SQLite WAL + 单独 session row JSON payload，事务更新修改过的会话；首次读取旧 JSON 导入并保留原文件，SQLite 存在时无 SQLite 构建拒绝回退防止读旧数据。SQLite 尚未将 events/messages 拆成独立索引表，不适合宣称高规模事件仓库。单数据目录只启动一个 GUI writer；不支持多 writer 合并。
- MCP Client：stdio 和 2025-era Streamable HTTP (JSON/SSE)，初始化、session id、版本 header、分页 tools/list、tools/call；GUI 检查资源/模板/Prompts、读取资源与获取 Prompt。每次模型 turn 独立创建 client、发现工具、结束关闭；没有后台订阅、legacy HTTP+SSE、OAuth、sampling/elicitation/roots 与 2026-07-28 stateless 协议支持。MCP Server 仍提供 2025-era tools/list & tools/call，stdio 可取消并发请求。所有外部服务器必须显式注册，HTTP 限 HTTPS 或 loopback。
- ACP v1 默认；v2 Preview 可选，双向 initialize，v2 prompt acceptance 与 idle state 分离，消息 ID、FIFO held prompt、cancel/close、list/resume、历史重放；idempotency key 仅连接中保留；v2 不支持全套 subagent UI、多客户端 attach、后台工作、额外目录、非文本内容、auth/config options。ACP 客户端未广告 v1 FS/terminal 执行能力，远程 agent 应有自身执行环境。未通过官方 ACP TCK，网络不可达；`scripts/tck.sh` 提供复测入口。ACP 服务的 inbound MCP 仅匹配本地已批准的 registry，不接受任意 command/env/headers。
- Android 嵌入 C ABI：`KeelStart`, `KeelStop`, `KeelFree`，Linux c-shared + ctypes 实测；JNI C 和 Kotlin CoreClient 示例、NDK 构建脚本，未在 Android SDK/NDK 实测。Android 原生目标为 Sanuu7/AndroidHarness 的 cybort Fork，独立 JNI 与 ToolRegistry 已在 Fork 开发分支集成，嵌入工作区通过私有 Service 启动，完整设备/协议测试以 CI 实际状态为准。WASI 能力隔离已实现；尚未实现 OS 级隔离。

## 配置例子
`config.json` 由 GUI 管理。模型默认 `http://127.0.0.1:1234/v1`，实际模型 ID 填 `model.name`，key 读取环境变量 `model.keyEnv`。

```json
{
  "name": "external-agent",
  "command": "/path/to/agent-acp",
  "args": [],
  "connectLocalMcp": true,
  "protocolVersion": 2
}
```
`protocolVersion:2` 为 Preview opt-in，缺省为 1。

```json
{
  "name": "fixture",
  "transport": "stdio",
  "command": "python3",
  "args": ["/absolute/path/examples/mock-mcp.py"],
  "enabled": true,
  "allowModel": true,
  "allowAcp": false,
  "tools": ["echo"]
}
```
MCP HTTP 改为 `transport:"http"`, `url:"https://.../mcp"`, `keyEnv:"MY_MCP_TOKEN"`。工具别名 `mcp_fixture_echo`。`allowModel` 自动进入本地模型工具列表；`allowAcp` 允许外部 ACP Agent 客户端提交精确匹配的 server 定义；`tools` 默认为空（拒绝全部），`["*"]` 才允许全部。不自动把导入的 MCP 工具外显到 KeelTerm MCP Server。stdio MCP 启动的是用户信任的本地程序，非操作系统级沙箱。不要注册不可信程序。

## 构建和测试
Go 1.25+；wazero 和 mvdan/sh 版本由 wazero.mod / wazero.sum 固定。离线包内包含 vendor 源码；在 GitHub fork 源码中运行 `go mod download -modfile=wazero.mod` 后用 `-mod=readonly`（没有 vendor）。无 wazero 的兼容构建必须显式 `-mod=mod` 并不使用 `wazero` tag。
```sh
go test -modfile=wazero.mod -mod=vendor -tags 'sqlite wazero' -race ./...
go vet -modfile=wazero.mod -mod=vendor -tags 'sqlite wazero' ./...
# Linux/macOS 等安装 sqlite3 development lib + C compiler 后
CGO_ENABLED=1 go build -modfile=wazero.mod -mod=vendor -tags 'sqlite wazero' -o keelterm .
# 所有 7 个架构（JSON 会话存储），默认包含 wazero
./build.sh
# 嵌入 ABI Linux smoke
CGO_ENABLED=1 go build -modfile=wazero.mod -mod=vendor -tags 'sqlite androidbridge wazero' -buildmode=c-shared -o libkeelterm.so .
```
SQLite 构建需要系统头文件与链接库，Windows/macOS/Android 的 SQLite 链接尚未实测。浏览器实测被环境策略 `ERR_BLOCKED_BY_ADMINISTRATOR` 拒绝，JS 语法、HTTP API、真实 Linux PTY 和 protocol fixtures 已测试。终端前端使用本地 Playwright 包中随 trace viewer 分发的独立 xterm.js/FitAddon bundle；原 MIT 声明保存在 web/XTERM-LICENSE.txt，准确上游版本未从 bundle 元数据识别，正式发布前应固定版本并审计依赖。

## Protocol references
- ACP v1/v2 migration: https://github.com/agentclientprotocol/agent-client-protocol/blob/main/docs/protocol/v2/migration.mdx
- ACP TCK: https://github.com/agentclientprotocol/acp-tck
- MCP 2025-11-25: https://modelcontextprotocol.io/specification/2025-11-25
- MCP 2026-07-28: https://modelcontextprotocol.io/specification/2026-07-28

## 安全与限制
模型、外部 ACP、MCP 都是受信配置，原生工具执行无 OS 沙箱；不要把本机授权交给不可信 endpoint 或程序。没有完整进程树隔离、真实商业 Harness 验证、设备运行验证或正式兼容性认证。GUI/C ABI 不等同于已完成 Android APK。数据目录备份后再升级；SQLite 的 legacy JSON 是导入快照不是实时备份。

## 后续路线图
[Identity / Workspace / Session](docs/IDENTITY-SESSION.md) · [Permission roadmap](docs/PERMISSION-ROADMAP.md)（GitHub Fork 开发分支中的完整文档）。

## Optional collaboration workstream
See [collaboration roadmap](docs/COLLABORATION-ROADMAP.md) and [example definition](examples/collaboration/code-review.json). The experimental `collab` package records bounded routing intents and taskboard state; it is not yet a running multi-agent scheduler, persistence or GUI integration. Existing single-session operation is unchanged.

### Collaboration C2-C4 preview

Shared GUI supports room-bound messaging, queued/immediate inference-only delegation, task leases and handoff, static DAG workflows, pause/recovery and scoped MCP/A2A adapters. A participant must explicitly opt in to `allowAgentTools` to see `collab_orchestrate`; use operation JSON `{"kind":"list"}` with room empty to discover routes. ACP dispatch is operator-confirmed only. See the collaboration roadmap for implemented subset and limitations. Automatic local consultations intentionally have no tools and do not inherit user history or authority.

### MCP direct protocol and ACP session history

Direct MCP imports and the GUI MCP operations support Streamable HTTP and
stdio servers using MCP 2026-07-28, as well as the existing initialize-based
2025 revisions. Discovery is read-only; legacy fallback precedes tool calls,
and a failed or incomplete call is never reissued automatically. Interactive
MCP continuations and Tasks are not negotiated. Android's separate native
AndroidHarness MCP client and ACP-tunneled MCP are not upgraded by this bridge.

ACP connections own the local sessions they attach to until close or disconnect.
Tool results admitted under a stale session or registry context are suppressed.
ACP v2 preview advertises rewind on a before-user-message cursor only when the
client provides `capabilities.session.rewind`. Rewinding stops foreground work,
drops queued prompts, and removes later conversation history, not files,
commands, network effects, or prior collaboration journal records. A session
with independent active collaboration that it started must drain that work
before rewind can proceed. V1 does not expose rewind.

## Scheduled prompts

See [the P0–P2 roadmap and execution contract](docs/SCHEDULED-PROMPTS.md).

## 回合末尾的回复预测

桌面和 Android 嵌入式 KeelTerm 的本地模型会话默认开启「预测」。在输入框上方点击开关可关闭，偏好保存在 KeelTerm 数据目录，重开或改变回环端口后仍有效。每次成功回答后，后台向本回合使用的模型额外请求一次，旧兼容接口限 768 tokens，支持新参数的模型限 2048 completion tokens（含推理），30 秒超时。外部 ACP 会话、定时任务和手动工具执行不触发预测。

预测请求仅携带最近最多 20 条用户与助手消息的文本，合计最多 12000 个字符，单条最多 8000 个字符。模型按未解决事项和目标生成 1–6 个候选，程序再比对历史文本和候选目标。语义判断依赖模型，较早的同义内容仍可能漏检。请求失败或没有合格项时隐藏候选。

点击候选只填入草稿，确认后再发送。已有草稿时隐藏候选。预测没有工具权限，不进入会话历史、派生副本或持久化存储。
