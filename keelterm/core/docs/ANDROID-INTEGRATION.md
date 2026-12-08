# AndroidHarness 原生 UI 集成契约 · KeelTerm 0.3-dev

已选定 Sanuu7/AndroidHarness（MIT）。DroidAgent 旧评估仅保留为归档，不再作为实施目标。KeelTerm 作为唯一会话、模型、Skill、MCP/ACP 运行时；AndroidHarness 保留 Compose 界面和 Android 特有执行能力。当前提供独立 Kotlin 适配器，不是已合并的上游补丁。GitHub clone 失败（DNS），缺少 Android SDK/NDK；不能验证具体 upstream commit、Gradle 构建或 APK。

## 上游模块定位与迁移
依据 https://github.com/Sanuu7/AndroidHarness/blob/main/repowiki/70-security-model-and-approvals.md 和 FEATURES.md：

| 上游组件 | 集成处理 |
|---|---|
| ChatScreen / ActionCards / ApprovalCard | 保留 Compose 展示与交互；从 Go 事件转换为 UI 模型 |
| RunManager | 保留生命周期、会话选择与 UI state；替换 AgentEngine 调用与 pending approval 来源 |
| AgentEngine / AgentEvent | 不再运行原模型循环；KeelTermRepository 连接 SSE，事件映射到上游可展示类型 |
| RememberedGrants / ShellPolicy | 可保留 UI 和配置迁移参考；不得作为新核心的唯一安全边界；不跨 session/后端重用旧 grant |
| KeyStoreManager | 保留本机秘密管理；新增受控 secret resolver（未实现）；禁止将 token 写到 logcat |
| Workspace / SAF / 文件 Diff | 保留文件浏览、编辑、审批、变更审阅；SAF URI 通过 broker，不能当作 POSIX cwd |
| Terminal UI | 保留终端视图，绑定核心 PTY bytes/input/resize；是否能注入外部 PTY 需实际检查 |
| Shizuku / ADB / Root / Termux | 作为显式选择的独立执行器；默认不授权高权限，不自动降级或提权 |
| 上游 MCP、模型 provider、会话存储 | 不双跑、不双写；待迁移，KeelTerm 为唯一真源 |

## 三阶段实施
1. 固定上游 commit 并保留 MIT/LICENSE/第三方 NOTICE；将 android-bridge/*.kt 加入独立 Gradle module。先通过 Termux 中的 core 验证 UI 数据通路，token 仅本机存储。`AndroidHarnessRepository` 封装 session snapshot/SSE、全局 state、会话动作、ACP approval、PTY bytes。上游当前具体数据类映射仍待完成。
2. 将 RunManager 的 AgentEngine 生命周期替换为 Service 持有的 repository，Compose 只观察 StateFlow。事件：user/assistant、assistant_chunk/reasoning_chunk、tool_start/tool_end、acp_update、error。实际事件名见核心 emit 调用；流式 chunk 与最终消息去重。权限申请使用 GET state.permissions 的 request id 与原样 optionId，拒绝使用空 option；不自行产生 Always 权限。后台执行需要符合 target SDK 的前台服务策略。
3. NDK: android-bridge/build-android.sh 编译 libkeelterm.so 与 libkeel_jni.so，复制到 jniLibs/<ABI>。NativeCore.open 在 IO dispatcher 调用；Service 管理单实例与 shutdown。C ABI Linux smoke 已验证，Android 未验证。Android 需要 INTERNET 权限及仅允许 127.0.0.1 的 cleartext 例外。正式版考虑 Binder/UDS、SQLite amalgamation、Keystore resolver。不要把任意命令执行放入持有 API 密钥的 app 进程。

## API
- GET /api/state: sessions/config/skills/tools/permissions/storage；GET /api/events (无 id) 监听全局 revision。
- GET /api/session?id=...: snapshot；GET /api/events?id=...&cursor=N: SSE `{id,cursor,next,events,busy,title}`，断线从 next 继续；cursor 不一致需刷新 snapshot。没有自动重发 prompt。
- POST /api/new, /prompt, /cancel, /rename, /delete, /permission, /config, /tool，见 web/app.js。Bearer GUI token；不要与 MCP token 混用。
- POST /api/terminal/start {id:sessionId} -> {id:terminalId}; GET /api/terminal/output?id=...&cursor=N -> data (base64), next, lost, done, exit; POST input {id,data}, resize {id,cols,rows}, close {id}。不要将终端 ID 与 session ID 混淆。lost 时重置终端显示，不能宣称完整回放。
- POST /api/mcp/operation: inspect/tools/call/resources/read/prompts/get。

## 验收
固定 upstream commit 后编译 debug APK；ARM64 真机、x86_64 模拟器、屏幕旋转、后台恢复、SSE UTF-8/断流、审批过期/撤销、PTY 输入/尺寸/丢包、SAF 文件授权；拒绝未批准执行器。当前 AndroidHarnessRepository.kt 及 JNI 只为接入代码，未通过 Android 构建。详见 EXECUTION-SANDBOX.md。
