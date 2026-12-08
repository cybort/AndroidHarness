# Android 原生 UI 复用设计 · KeelTerm 0.3-dev

## 结论与边界
首选 muzhou07/DroidAgent (MIT)，备选 Sanuu7/AndroidHarness (MIT)，OAssist (MIT) 用于研究 Android native tools。Droy (AGPL-3.0-only) 仅作架构参考。依据公开 README/AGENTS 与架构描述；未在容器内 checkout、编译、fork 或修改上游项目。网络 DNS 与 Android SDK/NDK 缺失。适配器为独立原创示例，不宣称是上游可直接合并的 PR。需在固定 commit 上审计源文件、MIT 版权声明及第三方 NOTICE。

来源（2026-12-07 检索）：
- https://github.com/muzhou07/DroidAgent
- https://github.com/muzhou07/DroidAgent/blob/main/AGENTS.md
- https://github.com/Sanuu7/AndroidHarness
- https://github.com/outsidepro-arts/OAssist
- https://github.com/moonoops/Droy
- https://developer.android.com/privacy-and-security/security-best-practices

## 复用矩阵
| 模块（README 中的逻辑路径） | 操作 |
|---|---|
| app/ui/chat | 复用消息、composer、tool card、approval sheet；用 Core event reducer 替换原 Agent 状态 |
| app/ui/markdown | 保留渲染、代码高亮；按 messageId 累积流式文本 |
| app/ui/drawer | 保留 workspace/session 列表，数据源改成 GET /api/state |
| app/ui/settings | 复用页面结构，配置 schema 换成 KeelTerm；增加 ACP、MCP 白名单和 Skills |
| app/ui/files, ui/workspace | 保留 Android SAF / 文件 UI；SAF URI 不得假装是 POSIX cwd |
| app/ui/terminal | 保留视图层；需验证能否接受外部 PTY 字节流；否则先用 WebView xterm |
| app/data AgentRunner | 替换 KeelRepository，服务拥有运行时生命周期 |
| app/data SQLite | 停止双写，会话唯一真源为 Go；迁移单独工具 |
| agent/llm, agent/agent, agent/mcp | 移除原 Agent Loop 与协议运行时，不运行第二套逻辑 |
| agent/workspace, agent/shell | 选择性保留 SAF、Termux RUN_COMMAND 执行能力；需要执行器桥接，不等同于 Go 本地 exec |

## 三个集成阶段
A. 最低风险：DroidAgent Compose + Termux 内的 KeelTerm core（手动启动），地址仅 127.0.0.1，Bearer token 在本机安全保存，不通过外部 intent 明文分享。验证会话、流式、审批、工具卡和终端。
B. JNI：`android-bridge/build-android.sh` 用 NDK 构建 `libkeelterm.so` 与 `libkeel_jni.so`，复制到 app/src/main/jniLibs/<ABI>；原生库提供 KeelStart/KeelStop/KeelFree。NativeCore.kt 和 CoreClient.kt 接入 Service/ViewModel。C ABI 在 Linux 以 ctypes 验证，Android NDK 构建尚未验证。NativeCore.start 在 Service IO 调度器调用，返回本地随机端口和随机 token；不要写 logcat。Kotlin 使用 OkHttp，当前示例使用 HTTP/SSE，后续可用 Binder/Unix socket 缩小信任边界。应用需要 INTERNET 权限并仅对 127.0.0.1 明文 HTTP 作精确 network-security-config 例外。
C. Android 原生执行器：Service 生命周期与用户可见通知；Keystore 解密密钥后经受控 JNI secret resolver 提供给 Go（当前环境变量方案不能直接复用到 APK，resolver 尚未实现）。SAF 文档用 ContentResolver 提供 file read/write；不把 content:// 传给 os.Stat。Termux RUN_COMMAND 需用户显式授权，Termux 的私有目录不可由普通 app 直接读取。若复用 Android 平台工具，应定义 PlatformExecutor 接口与权限审批，Go 与 Kotlin 通过 typed request/result 交换，不允许模型任意发 Intent。独立 APK 内不能把可写目录中的下载程序直接 exec；实际外部 ACP CLI 需 Termux/受信远程执行器。Android NDK 不提供通用可链接系统 SQLite API，后续引入经过审计的 SQLite amalgamation 或支持 Android 的纯 Go SQLite 驱动。当前桥接采用 JSON。

## 接口契约
- `GET /api/state`: sessions, config, skills, tools, permissions, storage
- `GET /api/session?id=...`: 初始 snapshot
- `GET /api/events?id=...&cursor=N`: SSE `event: update`; JSON `{id,cursor,next,events,busy,title}`。初次读 snapshot 后以 events.length 开始；重连从 next 继续。若 cursor 与当前数量不同，刷新 snapshot；不能仅依靠 Last-Event-ID。
- `POST /api/new`, `/prompt`, `/cancel`, `/rename`, `/delete`, `/permission`, `/config`, `/tool`：字段见 web/app.js；鉴权为 Bearer token。`GET /api/events` 无 id 提供全局状态变更提示。
- `POST /api/terminal/start {id:sessionId}` -> `{id:terminalId}`；`GET /api/terminal/output?id=...&cursor=N` -> base64 data, next, lost, done, exit；`POST /api/terminal/input {id,data:base64}`，`resize {id,cols,rows}`，`close {id}`。terminalId 不等于 sessionId。超出 1 MiB ring buffer 将标记 lost；重新同步显示。
- `POST /api/mcp/operation`: `{server,operation:'inspect'|'tools/call'|'resources/read'|'prompts/get',id?,name?,arguments?,uri?}`。

## 验收
固定 upstream commit 后建立 `:keel-bridge` 模块，逐屏迁移。JDK17+、Android SDK、NDK 真机测试：ARM64、x86_64 emulator；旋转屏幕/前后台切换、长任务 cancellation、权限申请、会话恢复、UTF-8/SSE 分片、Termux 启动、SAF read/write；只允许一个 Core writer；验证授权和撤销；检查所有开源声明。若 SDK/NDK 不可用不能声称 APK 可运行。
