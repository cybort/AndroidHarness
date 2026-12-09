# KeelTerm Android integration — stage 1: wazero

This opt-in branch adds a WASI Preview 1 tool backend to the existing AndroidHarness registry. It does not replace the original AgentEngine or ShellTierRouter. The full standalone KeelTerm session/ACP/MCP runtime is not embedded by this stage.

## Build and test

Install Go 1.25 or newer, JDK 21, the Android SDK and pinned NDK 27.2.12479018. Set ANDROID_HOME. On a network-enabled build host:

```sh
cd keelterm/wasm
go mod download
GOOS=wasip1 GOARCH=wasm go build -o /tmp/keel-guest.wasm ./testdata/guest
KEEL_WASI_FIXTURE=/tmp/keel-guest.wasm go test -mod=mod -race -v ./...
go vet -mod=mod ./...
cd ../..
./gradlew :app:testDebugUnitTest :app:assembleDebug -PkeelWazero=true
```

Android Settings > Environment: import a local .wasm, review its SHA-256, explicitly approve. The agent can discover approved hashes using wasm_list and call wasm_run with module_sha256, args (optional), and stdin (optional). Modules never obtain a workspace mount, host environment, network grants, shell, or privileged fallback. Existing AndroidHarness approval policies still apply. Revocation prevents later calls but is not a guarantee of termination of an already-started job.

Limits: 8 MiB module, 64 MiB guest linear memory, 30-second execution deadline, 64 KiB total input, 128 KiB each stdout/stderr, two active jobs. These are not OS process memory or CPU quotas. Parsing/compilation and runtime vulnerabilities remain part of the threat model. The same process and app UID are shared with AndroidHarness. Do not equate this with IsolatedService or a VM. Privileged/native tools run under their existing, separate policies.

The APK integration is opt-in (github distribution, arm64-v8a and x86_64). Unsupported builds fail closed. No APK/device validation is asserted before CI/device results exist. Direct MCP server export, ACP client/server, full KeelTerm UI session backend, independent UID and workspace capability broker are subsequent integration tasks.

## Security roadmap
See [shared permission and approval roadmap](core/docs/PERMISSION-ROADMAP.md) for the next security milestones, including Android native-tool parity, desktop sandboxing, ACP/MCP and opt-in reviewer-assisted approvals. These are planned capabilities, not current security guarantees.

## Shared core 0.5.3-preview

See [core README](core/README.md) and [identity/session design](core/docs/IDENTITY-SESSION.md). The shared embedded Web GUI includes Identity/Workspace/Session configuration, file/HTTPS/WASI controls, approvals, and global trusted-native execution (`sandbox.trustedNative`, disabled until enabled by the operator). Original AndroidHarness shell/terminal remains separate and unchanged; the upstream native tool registry is not yet unified with the shared Go policy. Build with both `-PkeelWazero=true -PkeelCore=true`.

### Android workspace folders (SAF)

In the embedded KeelTerm workspace, register a named workspace, then open the
native **Folders** menu and choose a directory for that workspace. Start a
session with that workspace selected and enable the file tools in KeelTerm.
Android folder access and KeelTerm's per-tool approvals are separate. Selecting
a replacement folder requires fresh KeelTerm approval; **Disconnect** removes
the association for that workspace without revoking package-wide Android
permission that another workspace or feature may still use.

The broker supports workspace-relative reads and creation of new files up to
64 KiB, not overwrite, whole-tree export, or a POSIX path for Git and shells.
Directory lookups use projected DocumentsContract queries and byte transfers
use a provider descriptor directly. Read-only grants and providers without
creation support remain read-only. A provider can refuse a particular name,
and cancellation or a provider write failure can leave an empty or partial
new document. Names that Android's file-system provider predictably rewrites
are rejected before creation. If a provider unexpectedly chooses a different
name, KeelTerm writes no content and warns that an empty document may remain;
it does not delete a document whose ownership it cannot verify. There is no
automatic import, sync or fallback to native path access. Termux standalone is
not the APK and does not have this broker.
