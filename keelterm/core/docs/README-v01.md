# KeelTerm 0.1.0

极简、本地优先的 GUI Agent Harness。Go 标准库核心，内嵌响应式 Web GUI；单文件可执行程序同时提供 GUI、ACP Agent 和 MCP Server 三种模式。

## 快速开始

下载对应架构的可执行文件。Linux/macOS/Android 在运行前执行 `chmod +x 文件名`。

```sh
./keelterm-linux-amd64
./keelterm-darwin-arm64
```

Windows 在 PowerShell 或 cmd 中运行：

```powershell
.\keelterm-windows-amd64.exe
```

程序仅绑定 `127.0.0.1:8765`，自动尝试打开默认浏览器。如果没有打开，复制 stderr 打印的完整 GUI URL（包括一次性启动令牌 fragment）。不要将该链接分享给他人。`--port 0` 使用动态端口；`--no-open` 禁止自动打开。所有 flag 必须放在子命令前。

Android：安装可信来源的 Termux，使用私有目录，不要在 `/sdcard` 中直接执行程序。例如将下载文件移入 Termux home：

```sh
termux-setup-storage
cp ~/storage/downloads/keelterm-android-arm64 ~/keelterm
chmod 700 ~/keelterm
~/keelterm --no-open gui
```

将终端输出 URL 打开到本机浏览器。Android ARM64 已交叉编译，未进行真机测试。CLI Harness 需要能够在 Termux/Android 运行；不兼容的桌面二进制不可直接执行。Android 后台限制可能暂停或杀死进程；退出 GUI 浏览器不一定停止本地服务。此版没有独立 APK，也不提供 Android 原生系统权限桥。

## 模型

在「配置 / 工具 / ACP」→「模型」填写 OpenAI-compatible Chat Completions 接口。例如 LM Studio：

```json
{"baseUrl":"http://127.0.0.1:1234/v1","name":"实际加载的模型 ID","keyEnv":"KEELTERM_MODEL_KEY"}
```

模型必须支持 tools/function calling。密钥通过启动程序时的环境变量传递，不写入 config。模型请求发送到配置的端点，若为远程端点，历史、选定 Skill 与工具输出也会发送过去。使用可信服务。

## Tools

「工具」配置为 JSON 数组。每个工具独立选择 GUI、模型和 MCP 可用性：`enabled` 是总开关、`allowModel` 是模型权限、`exposeMcp` 是 MCP 权限。内置只读 `platform_info` 在三个通道可用。以下示例需要本机安装 Git：

```json
[
  {"name":"git_status","description":"Read git status","command":"git","args":["status","--short"],"inputSchema":{"type":"object","properties":{},"additionalProperties":false},"enabled":true,"allowModel":true,"exposeMcp":false,"timeoutSeconds":15}
]
```

带参数：`args` 中 `{{name}}` 被替换为 JSON 参数，保持独立 argv，程序不会自动调用 shell。支持基本的 string/boolean/number/integer、required、enum，拒绝未知属性；不是完整 JSON Schema 验证器。不要注册 shell、解释器、允许任意路径或能执行外部命令的程序给不可信调用方。建议使用绝对命令路径及受限、只读 wrapper。命令继承当前用户的操作系统权限；工作目录不是沙箱，子孙进程也未保证完整清理。对模型或 MCP 的显式注册授权属于预授权，不会每次再提示。手动 GUI 调用有确认框。工具输出有上限，执行时间默认 30 秒、最长配置 300 秒。

## Skills

在配置 `skillDirs` 填写目录的绝对路径，例如 `~/...` 请展开为完整路径。将 `examples/skills/review` 复制到一个根目录，创建会话时选择 Skill。读取 `SKILL.md` 的 name、description 和 Markdown 主体；仅注入明确选中的正文，不自动执行 scripts/，不自动读取引用文件，未实现完整 YAML 解析与渐进式资源读取。Skill 对 ACP 子 Harness 作为附加文本发送，不能自动安装到外部 Harness。只加载可信 Skill。

## ACP 双向连接（v1 / stdio）

### KeelTerm 作为 Client

「ACP」配置为数组；`command` 指向支持 ACP v1 的真正的可执行程序，不是任意交互式 CLI。下面是可复现的 mock，用于验证连通性（需要 Python）：

```json
[{"name":"mock","command":"python3","args":["/absolute/path/examples/mock-acp.py"],"connectLocalMcp":false}]
```

在新建会话选择 `mock`，发送任意文本。其他 Harness 依其 ACP 适配器的文档填写准确启动命令及参数。`connectLocalMcp: true` 将 KeelTerm 的 stdio MCP 服务作为 `mcpServers` 传给对端。ACP agent 能力协商、session/new、session/load、session/prompt、session/cancel、session/update 和权限选项选择已实现。每个会话一个子进程；断线后仅支持对端宣告 loadSession 时重连。权限请求可在 GUI 选择对端提供的选项，2 分钟未选择则取消。ACP 进程继承启动环境，必须信任所注册的 Harness。客户端未宣告 fs/terminal 能力，也未实现登录和完整会话配置 API。

### KeelTerm 作为 Agent

```sh
/path/to/keelterm --data /absolute/path/data acp
```

在支持 ACP 的客户端注册上述命令。读取同一个 `config.json`，独立使用 `acp-sessions.json`，本地模型完成 prompt 及工具调用，并通过 session/update 报告消息与工具状态；支持 load/cancel。外部客户端不应传入非空 mcpServers：首版不实现 ACP Agent 侧外部 MCP 消费。文本 prompt only；不支持 ACP v2、图片、终端代理、认证协商、官方 TCK 全覆盖。ACP 模式与 GUI 模式不共享活动会话或事件。修改 GUI 配置后应重启现有 ACP Agent 进程使配置生效。

## MCP 工具外显

### stdio

典型客户端配置（实际配置键依客户端为准）：

```json
{"mcpServers":{"keelterm":{"command":"/absolute/path/keelterm","args":["--data","/absolute/path/data","mcp"]}}}
```

### HTTP

启动 GUI 后 endpoint 默认为 `http://127.0.0.1:8765/mcp`，使用 `Authorization: Bearer <mcpToken>`。令牌在 GUI 的 MCP 配置中查看或修改，空字符串关闭 HTTP MCP。不要开放到公网；无远程认证/TLS。HTTP 为兼容 2025-11-25 的无会话 JSON POST 模式，支持 initialize、ping、tools/list、tools/call，通知返回 202，不实现 SSE/订阅/2026-07-28 新协议的完整语义。stdio 支持 2025-03-26、2025-06-18、2025-11-25 初始化协商，未实现取消通知和完整生命周期校验。每次 MCP 请求读取磁盘工具配置，因此暴露规则变动可立即生效；MCP 工具工作目录是 data 目录（不是 GUI 会话目录）。

## 数据与安全

默认配置目录由 Go `os.UserConfigDir` 决定（Windows APPDATA、Linux XDG_CONFIG_HOME 或 ~/.config、macOS ~/Library/Application Support；Android 视 Termux 环境而定）。`--data` 可显式指定。config.json 存注册表；sessions.json 和 acp-sessions.json 存历史。历史明文保存在本机，不提供加密或数据库级事务，不建议多个 GUI/ACP Agent 实例并发写同一数据目录。日志可能含敏感工具输出。界面 API 使用独立每次启动随机令牌，HTTP MCP 使用配置令牌；Host/Origin 检查、CSP、默认 loopback。stdin/stdout MCP/ACP 以能启动该进程的本机用户权限为信任边界。非可信工作负载应另加 OS 沙箱、最小权限和审计。不要将未经审核的命令暴露给模型或 MCP。

## 构建和测试

Go 1.22+（本次使用 1.23.2）。无运行时 Go 依赖。`go build .`；Linux/macOS shell 可运行 `./build.sh` 编译七个目标。Windows 可用 `go build -o keelterm.exe .`。测试：`go test -race -v ./...`、`go vet ./...`、`node --check web/app.js`。测试 fixture 需要 Linux 的 echo 命令和 Python 3；Windows 真机测试尚未完成。

本次验证：Linux amd64 下 6 项 Go 测试通过（工具白名单、mock 模型调用、持久化、Skill、ACP Agent 初始化和新建会话、权限选择、ACP Client 子进程与重连，部分在同一测试中）；Linux 本地 API smoke test 通过，GUI 静态资源、会话创建与工具执行、MCP HTTP/stdio 和 ACP stdio 初始化/新建会话通过。容器 Chromium 策略阻止 loopback 导航，无法完成浏览器端视觉与交互验证。所有七个二进制交叉编译成功，非 Linux-amd64 目标未真机运行。未接入实际商业 Harness/模型端点，未运行官方 ACP TCK，不能声称完整协议认证。

## 官方参考

- ACP v1: https://agentclientprotocol.com/protocol/v1/initialization
- ACP sessions: https://agentclientprotocol.com/protocol/v1/session-setup
- ACP prompt: https://agentclientprotocol.com/protocol/v1/prompt-turn
- ACP TCK: https://github.com/agentclientprotocol/acp-tck
- MCP 2025-11-25: https://modelcontextprotocol.io/specification/2025-11-25
- Agent Skills: https://agentskills.io/specification

## 后续方向

真正的 PTY/ConPTY 终端、原生桌面 WebView/Android APK、SQLite 和增量事件流、模型 SSE 流式生成、完整 JSON Schema/YAML、ACP Agent 侧 MCP client、ACP v2 适配和官方 TCK、MCP 最新版本及安全的远端桥接。当前不是生产级通用执行沙箱。
