# KeelTerm 执行隔离设计（拟实施，非当前安全保证）

## 威胁模型
模型输出、Skill、外部 MCP/ACP 内容、项目脚本均可能不可信。App 内持有模型密钥、会话历史、MCP/ACP 注册信息。任意子进程若与 core 同 UID，就可能访问这些文件/进程环境。工作目录、denylist、审批、timeout 不是 OS 安全边界。

## 建议执行器
- 默认 `restricted`: Android Jetpack JavaScriptEngine 或 WASM/WASI（如 wazero interpreter），无网络、无默认 host 文件系统，只能经有限输入输出；可配置内存、deadline、输出上限，宿主函数不得隐含 shell/file/network 能力。AndroidHarness 上游已有受限 JavaScript 插件运行时，可评估复用。
- `isolated-local`: android:isolatedProcess=true, exported=false 的 Binder service，按任务隔离（API 29+ bindIsolatedService 可命名实例），输入通过受控 FD/bytes，不能直接读取 core 私有目录或继承应用权限。服务只运行预置解释器或 WASM，不承诺普通 Linux CLI。无权限不等于无法攻击：限制 Binder 代理操作、资源和返回值。不要给服务 core 的 HTTP token。
- `workspace-cli`: 专用执行器 APK/UID 或独立 Termux 环境，可用 PRoot 提供 Linux rootfs。仅共享用户选中的工作区副本；不同 UID 保护主应用私有数据，但不能保护执行器本身的数据。PRoot 不提供 PID/network/IPC/cgroup/seccomp 强隔离，不能承诺不可信代码安全。Android 10+ 的 W^X 仍限制可写目录中的 native exec。
- `remote-isolated`: 强隔离 Linux CLI 优先选择受管理的远程 Linux sandbox，如 rootless container + seccomp + namespaces/cgroups（更高风险选 gVisor/Firecracker）；执行节点独立密钥、每任务工作区、默认无网络/白名单，PTY/ACP/MCP 全部在执行节点内。服务端检查实际 isolation level，不信客户端自报。SSH 普通主机不等于 sandbox。
- `trusted-host` / `privileged`: 已批准的本机/Termux shell，Shizuku、ADB、root 独立分支。默认关闭，禁止 sandbox 不可用时自动 fallback。用户可见审批须绑定具体能力与工作区，不由模型自行切换。
- `vm-local`: QEMU TCG 可运行 Linux guest（性能、存储、续航代价高，不能声明天然无漏洞）。AVF/Microdroid 依赖设备和系统受限 API，普通第三方 APK 不作为默认路径。

## 统一契约（拟）
`ExecutionRequest` 包含 job ID, session ID, origin (model/gui/mcp/acp), workspace capability ID, executor profile ID, executable ID / argv, stdin handle, deadline, max output, resource policy。profile 由用户/管理端注册，不由模型指定隔离降级、宿主路径、环境变量或权限。`ExecutionReceipt` 记录实际执行器、实际隔离等级、批准项、退出码、截断、超时/取消。`Executor` 接口包括 probe, start, stream, cancel, resize, close。PTY、MCP stdio、ACP stdio 不能绕过该接口；HTTP MCP 另设网络代理策略。无法提供请求隔离等级即 SANDBOX_UNAVAILABLE。

## 文件与秘密
默认 snapshot workspace，不 bind 整个 HOME；有限只读输入 + 独立可写输出；由 broker 检查路径、符号链接、竞态/FD、大小与文件类型；产出以 diff 供用户应用。使用 descriptor-based 检查或服务端隔离挂载，不只字符串前缀。SAF 仅显式 URI grants。禁止继承环境密钥、OAuth token、SSH agent 和 core API token。网络关闭要在实际执行边界落实，不由 shell denylist 声称。执行器能向 core 发起的 RPC 仅允许任务 scoped 能力，禁止 config/注册/其它 session。

## 安全验收
拒绝未授权宿主路径、symlink race、core database/token 读取、网络出站、fork bomb、无限循环、超大 stdout、子进程残留；取消后清理整棵 job；外部 MCP/ACP 注入不能绕过路由；设备不支持时明确拒绝；Termux/PRoot 标记 compatibility only。审计实际 UID/SELinux、guest/host 通路、FD、Binder transaction size 与权限。未通过实机测试不标记安全沙箱已完成。

## 来源
- AndroidHarness security: https://github.com/Sanuu7/AndroidHarness/blob/main/SECURITY.md
- AndroidHarness plugin runtime: https://github.com/Sanuu7/AndroidHarness/blob/main/docs/configuration/plugin-manager.md
- Android isolated service: https://developer.android.com/guide/topics/manifest/service-element
- Android app sandbox: https://source.android.com/docs/security/app-sandbox
- Android W^X: https://developer.android.com/about/versions/10/behavior-changes-10
- JS/Wasm: https://developer.android.com/develop/ui/views/layout/webapps/jsengine ; https://wazero.io/docs/
- PRoot: https://github.com/termux/proot-distro
- AVF: https://source.android.com/docs/core/virtualization ; https://android.googlesource.com/platform/packages/modules/Virtualization/+/refs/tags/android-security-15.0.0_r18/java/framework/README.md

## 后续路线图
统一权限模型、动态授权、独立 reviewer、跨平台强制执行及验收门槛见 [PERMISSION-ROADMAP.md](PERMISSION-ROADMAP.md)。该文档补充本设计的实施顺序与审批约束。

## Local programmatic tool calling

Enable `sandbox.programmaticToolCalling` in Sandbox settings (default off).
Select `run_program` in the GUI or let the local model call it. The following
program reads a log once and creates a report with matching lines. Enable
file tools and use a workspace with a supported file broker.

```json
{
  "steps": [
    {"tool":"workspace_read", "args":{"path":"build.log"}, "contains":"ERROR"},
    {"tool":"workspace_create", "args":{"path":"errors.txt"}, "from":{"content":1}}
  ]
}
```

For a command pipeline, register two isolated tools, for example a WASI
tool named `list_targets` that prints one target per line and a linux-bwrap
tool named `inspect_target` accepting a string argument named `target`.

```json
{
  "steps": [
    {"tool":"list_targets", "contains":"release-"},
    {"tool":"inspect_target", "from":{"target":1}, "each":"target", "contains":"FAIL"}
  ]
}
```

- `args` supplies literals. `from` copies a previous result verbatim into a
  string argument using 1-based step numbers. Dynamic values cannot select
  tools. Treat outputs as untrusted input, especially command options.
- `each` iterates over nonempty LF or CRLF lines of one reference. An empty
  list makes zero calls. Results join with LF. `contains` filters output
  lines by a case-sensitive literal before the next step.
- Only the final result becomes a tool reply. The program itself is visible
  in the conversation. Approvals can display resolved arguments. Each child
  has a separate redacted audit entry and must be permitted for the originating
  session and channel. Model calls still require AllowModel for registered tools.
- The interpreter has no host I/O instructions. It can call platform_info,
  file and HTTPS brokers, WASI and linux-bwrap through their existing policies.
  Registered native tools require trustedNative and run directly on the host.
  MCP, collaboration and recursion are excluded. Each command runs in its own
  process or WASI instance. There is no shared shell state.
- Limits are 32 KiB of compact JSON, 16 steps and 16 calls total, three minutes
  including approvals, 128 KiB per expanded argument object, 256 KiB cumulative
  raw output and 64 KiB final output. Errors stop execution. Previously completed
  writes persist. Inspect the audit and workspace before retrying.

[Copilot's design](https://github.blog/changelog/2026-12-10-programmatic-tool-calling-in-github-copilot/)
runs restricted JavaScript. KeelTerm uses a bounded JSON interpreter to keep the
Go core dependency-free for orchestration. JavaScript programs cannot be pasted
directly into this tool.

### Native command chains

Enable both `sandbox.programmaticToolCalling` and `sandbox.trustedNative`.
Existing enabled native registrations are eligible, including tools with
an omitted backend. The model needs `allowModel` on every registered step.
The GUI uses GUI permissions. Identity restrictions apply to both the program
and its children. Native tools have host access, including the session's
working directory. They may share files, but changes to cwd and environment
do not propagate between processes.

For example, on Linux register these two entries in `tools` after checking
the executable paths. The first prints a literal string and the second
counts its characters using a separate argv entry.

```json
[
  {"name":"literal","backend":"native","command":"/usr/bin/printf",
   "args":["%s","{{text}}"],"enabled":true,"allowModel":true,
   "inputSchema":{"type":"object","required":["text"],"properties":{"text":{"type":"string"}}}},
  {"name":"length","backend":"native","command":"/usr/bin/expr",
   "args":["length","{{text}}"],"enabled":true,"allowModel":true,
   "inputSchema":{"type":"object","required":["text"],"properties":{"text":{"type":"string"}}}}
]
```

Call `run_program` with the following arguments to get `8` and a newline.

```json
{"steps":[
  {"tool":"literal","args":{"text":"KeelTerm"}},
  {"tool":"length","from":{"text":1}}
]}
```

Native and bubblewrap commands supply stdout only in a program. Trailing
newlines are preserved. A nonzero exit stops the chain. Use fixed executables
and separate argument slots. Never interpolate untrusted results into shell
source or interpreter code. Existing shellAllow checks still apply.
