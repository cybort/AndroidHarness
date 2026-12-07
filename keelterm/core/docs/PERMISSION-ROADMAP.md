# KeelTerm permission, sandbox and approval roadmap

Status: proposed engineering plan, 2026-12-07. Not a claim that the features below are already enforced. Scope: Windows, macOS, Linux, Android (native AndroidHarness and Termux), embedded Go core, ACP and MCP. Supersedes the scheduling of security work in the early roadmap, not the existing execution backends.

## 1. Reference survey and design decisions

| Harness | Mechanism worth adopting | Caveat |
|---|---|---|
| Codex | Independent sandbox and approval policies; permission profiles; subprocess environment filters; separate auto-review agent for eligible approvals | Reviewer does not create an OS boundary or protect unrelated custom harnesses |
| Claude Code | Deny/ask/allow precedence, compound command analysis, independent Bash sandbox, credential masking and background classifier | File-tool rules and shell text matching alone are not complete filesystem/network enforcement |
| Gemini CLI | Priority-tiered TOML policy engine, approval modes, per-tool isolation and narrow sandbox expansion | Official policy docs currently flag the workspace policy tier as nonfunctional; do not copy this behavior |
| OpenCode V2 | Ordered action/resource rules, shell scanner, scoped agent permissions, hard-deny policy layer | Last-match tool rules are not an OS sandbox |
| GitHub Copilot CLI | Deny-by-default filesystem policy, toolchain read-only grants, separate local network and credentials, sandbox local MCP/LSP, model-assisted review | Built-in file tools enforce rules in-process; remote MCP effects are outside local OS enforcement |

Sources (official documentation, checked 2026-12-07):
- https://learn.chatgpt.com/docs/agent-approvals-security
- https://learn.chatgpt.com/docs/sandboxing/auto-review
- https://learn.chatgpt.com/docs/config-file/config-reference
- https://learn.chatgpt.com/docs/cyber-safety/recommended-configuration
- https://code.claude.com/docs/en/permissions
- https://code.claude.com/docs/en/sandboxing
- https://claude.com/resources/articles/enterprise-guide-to-securing-coding-agents
- https://github.com/google-gemini/gemini-cli/blob/main/docs/reference/policy-engine.md
- https://github.com/google-gemini/gemini-cli/blob/main/docs/cli/sandbox.md
- https://opencode.ai/docs/permissions/
- https://docs.github.com/en/copilot/concepts/security-governance-and-network-settings/understanding-local-sandboxing
- https://docs.github.com/en/copilot/how-tos/cloud-and-local-sandboxes/configuring-local-sandbox-settings
- https://docs.github.com/en/copilot/how-tos/copilot-cli/use-copilot-cli/overview
- https://github.com/agentclientprotocol/agent-client-protocol/blob/main/docs/protocol/v2/tool-calls.mdx
- https://github.com/agentclientprotocol/agent-client-protocol/blob/main/docs/protocol/v2/migration.mdx
- https://cheatsheetseries.owasp.org/cheatsheets/MCP_Security_Cheat_Sheet.html

## 2. Current baseline and gaps

0.4-dev already provides a capability-free WASI runner, SHA-256 module approval, bounded guest linear memory, timeout and output, and separate model/MCP exposure flags. Android native UI retains its existing shell tiers and approval flow; embedded KeelTerm is a separate workspace under the app UID. Native processes, ACP/MCP stdio launches, and PTY do not yet have a unified OS security boundary. Existing permission flags are necessary but not sufficient. Do not represent a PRoot filesystem view, same-UID service, shell denylist, or language-level WASM isolation as a full OS sandbox.

## 3. Mandatory architecture

Normalize all actions into an immutable request: requestId, sessionId, turnId, parentGrantId, principal (human/model/subagent/acp peer/mcp principal/skill/background), tool identity and version, operation, canonical resource(s), argv/cwd, input digest, requested capabilities, policy version, workspace identity and target backend. Separate trust in a workspace from trust in its scripts/skills.

Decision pipeline: authenticate caller -> resolve identity and schema -> normalize and pin resources -> hard-deny and backend capability probe -> deterministic policy -> optional reviewer or human -> issue scoped short-lived grant -> revalidate at execution -> enforce at backend -> receipt/audit. No direct process creation outside the broker for agent-originated operations. Manual PTY is visibly distinguished; model access to a manual PTY is a separate grant. Missing enforcement fails closed; no automatic native/privileged fallback.

Effective authority = intersection of system/admin ceilings, user-approved workspace grants, parent/agent delegation, origin/tool scope, job grant and actual backend capabilities. Hard denies win, including over saved approvals and reviewer approvals. Unknown capability = deny or explicit human request within the ceiling. Project config and model content can propose restrictions/requests but never silently add authority. A policy update or revocation invalidates stale grants. Recheck target identity, argv and input digest before execution; do not rely on display strings.

### Permission vocabulary
- Files: list/stat/read/create/write/rename/delete/execute; source and destination separately; workspace IDs, relative paths and pinned identities. Default workspace read-only or user-selected read/write, no HOME-wide access. Protect core data, tokens, SSH keys, .env, credential stores, executable startup hooks, approval store and policy config. Explicit temporary scratch. Resolve symlinks/junctions, hard links and races via safe descriptor/OS primitives; no text-only prefix claims. Android SAF grants mapped to specific documents or staged copies. Use snapshots + diff/explicit writeback for untrusted jobs. Path policy covers built-in readers, shell, LSP, skill and attachment flows.
- Network: deny-by-default for restricted profiles; separate DNS, outbound connect, listen, loopback, LAN, public internet and upload/egress. Allow named hosts + ports + protocols where actually enforceable; validate redirects, IPv4/IPv6, DNS rebinding and private/link-local/metadata addresses; forbid unrestricted raw sockets and bypass of broker/proxy. Host/path/HTTP method/data scope enforced by HTTP broker where feasible, not promised for arbitrary TLS tunnels. Treat authorized destination and authorized data disclosure separately. Model API/MCP endpoints get distinct profiles; proxy environment is not a security boundary.
- Environment and credentials: inherit none by default, minimal explicit PATH/TMP/HOME/toolchain values, sanitized loader/interpreter/startup variables and proxy settings. No model/API tokens, SSH agent sockets, cloud credentials, keychain, OAuth refresh token, core API token or inherited secrets. Broker short-lived operation-bound credentials only when user grants them, mask output/audit, prefer opaque handle or scoped proxy. Never send raw secrets to reviewer.
- Commands: structured executable identity + argv + cwd, shell AST when shell text is unavoidable; evaluate pipelines, redirects, subshells, scripts and nested processes. Unknown/dynamic commands require confinement or denial, not trust in a string blacklist. Pin executable identity where practical; allow exact low-risk operations not unrestricted interpreter prefixes. Separate spawn, background, interactive input, package install, privileged execution, network effects. OS backend must contain descendants, enforce deadlines, output quotas and kill whole jobs.
- Tools/skills/agents: registration, discovery, invocation, external exposure and delegation distinct. MCP annotations and ACP descriptions are untrusted hints. Pin server identity/schema/version, do not auto-reexport remote tools. Limit subagent, skill scripts, hooks, LSP, plugins and browser actions to explicit parent capability intersection. Skills cannot grant permissions by instruction.
- WASI: keep no-host-capabilities default. Add bounded read-only input or staged output via broker before considering mounts; no arbitrary host exec or sockets. Add separate process/UID isolation and resource budgets when available; distinguish guest linear memory from host total RSS.

## 4. Approval policy and UX

Policy results: DENY, ALLOW, ASK_HUMAN, ASK_REVIEWER (only if explicitly opted in), UNSUPPORTED. Approval modes: plan/read-only; interactive; workspace-auto (known reversible actions within grant); reviewer-assisted; noninteractive strict (deny unknown/no prompt); trusted-host explicit session opt-in, never automatic fallback. Mode changes approval routing, not hard ceilings.

Grant scopes: once (single use, atomic redemption), turn, session, workspace with expiry and explicit user consent, persistent exact narrow rule only via deliberate settings action. Deny once / remember deny, cancel and timeout. Grant binds caller/session, request digest, resource identity, policy version, backend, maximum capability and expiry. Revocation cancels pending requests, invalidates grants and stops affected managed jobs where enforceable. Expiration, disconnection, reviewer error or malformed response are not approval. Do not silently resume a stale approved request on reconnection.

Risk tiers (proposal, independent deterministic guards):
- R0: list/read non-sensitive workspace metadata, in-memory computation without external effects. Preapproved scoped rules.
- R1: reversible workspace changes or bounded tests with no new network/secret permissions. Scoped automatic approval inside enforced sandbox.
- R2: a precise extra path, allowlisted dependency endpoint, bounded tool invocation, staged external write with reversible outcome. Human approval by default; optional reviewer if within a user-delegated ceiling.
- R3: irreversible deletion, external publication/push, payment, raw credential disclosure, broad egress, shell outside sandbox, privileged device action, security policy change, unknown destinations or side effects. Explicit human approval where policy permits; hard-deny prohibited actions. No reviewer override.
- Classify unknown effects as higher risk until resolved. Batch only independently scoped related actions with a preview of changes.

Reviewer is an isolated advisory principal, not the acting model, cannot execute tools, grant itself access, modify policy or see credentials. Input: trusted user intent, normalized immutable request, requested delta, relevant policy, sanitized evidence and provenance; repository/tool content is untrusted data. Structured output: approve/deny/escalate, reason, risk, assumptions, confidence. Deterministic broker validates output and policy; reviewer may only approve a subset within predelegated R2 ceiling. Never escalate privileges. Timeouts/disagreement/uncertainty route to human or deny in unattended mode. Add shadow mode, adversarial evaluation and human disagreement metrics before opt-in enforcement. Support configurable local or remote reviewer models; sending review context to a remote model requires separate data policy.

GUI approval card on desktop and Android: origin, exact command/argv and cwd, file read/write targets + diff, network destination/method and data category, environment key names (not secret values), requested extra grant, backend enforcement status, expiry/scope, policy reason and reviewer rationale. Actions: allow once, allow for session, remember narrow rule (explicit), deny once, remember deny, cancel. Show effective permission inspector with rule provenance, approval queue, history, revocation and stop-all. No preselected broad approval. Background/no attached UI defaults to deny unless a matching scoped grant exists.

## 5. Protocol routing

ACP v1: normalize session/request_permission, offered option IDs, FS/terminal client methods if advertised; v2: subject-based permission requests, cancellation and session lifecycle, no assumption of removed client FS/terminal capabilities. Map allow_once/allow_always/reject_once/reject_always to local exact scopes and only return an option actually offered; if peer's always semantics cannot be bounded, offer once or reject. Reject/cancel/disconnect never authorizes. Launch external agent inside the actual approved boundary: remote or external ACP may not ask for every action and cannot be constrained by a UI alone. Display remote enforcement as unverified unless independently established.

MCP ingress: authenticate principal, validate request/schema, list only explicitly exposed tools, authorize each invocation separately, prevent cross-session confused deputy, propagate cancellation. MCP egress: register server explicitly; constrain stdio process before initialization; HTTPS/loopback HTTP network policy; tool-level scopes, server identity/version and schema changes invalidate grants. Remote side effects need explicit user authorization and remain remote trust boundary. Do not trust readOnlyHint/destructiveHint annotations. Do not pass broad ambient credentials to remote servers. Prevent token passthrough. Apply policy to resources/prompts/sampling/elicitation when implemented. No cross-protocol permission amplification.

## 6. Platform enforcement roadmap

| Target | Planned native boundary | Fallback policy |
|---|---|---|
| Linux | bubblewrap namespaces, seccomp, private mount tree, network namespace, cgroups v2 where available | Probe kernel/host policy; refuse unsupported strong profiles |
| macOS | evaluate maintained Seatbelt-based helper and signed App Sandbox/XPC design; use VM/remote for strong arbitrary CLI isolation if unavailable | sandbox-exec legacy/deprecated; do not promise long-term support or identical Linux semantics |
| Windows | evaluate AppContainer/restricted token + ACL, Job Object and network controls; WSL2 Linux backend for Linux CLI; VM/remote for higher assurance | Job Object alone is resource/lifecycle control, not a filesystem sandbox; unsupported profile denied |
| Android | isolatedProcess Binder service for WASI, bounded FD/bytes; independent executor APK or remote Linux for arbitrary CLI; preserve app UID/Termux/PRoot/Shizuku/ADB/root as explicitly trusted tiers | no automatic tier upgrade; app UID and PRoot are not strong isolation |

All platforms share request schema, policy evaluator, grants, audit events, reviewer protocol and GUI semantics. Backends advertise supported/enforced capabilities and refuse unsupported profiles. Android's upstream native tools must pass the same contract (Kotlin bridge or broker), not merely the embedded Web GUI. Do not claim identical security where OS enforcement differs.

## 7. Milestones in dependency order

| Milestone | Priority / deliverable | Release gate |
|---|---|---|
| v0.4.x | P0 inventory all execution paths, stabilize current four-platform builds, threat model, schema and tests; no new unsafe defaults | existing native and WASI tests, no accidental privilege expansion, documented gaps |
| v0.5.0 | P0 deterministic Go policy engine, versioned schema, deny precedence, scoped grant store, expiry/revocation, structured audit | table/property tests; concurrency/single-use; policy downgrade and replay denied |
| v0.5.1 | P0 route every model/ACP/MCP/skill/PTY delegated operation through execution broker; environment scrub and credential handles; Android native ToolRegistry parity | coverage matrix of actual entrypoints, negative tests for alternate routes; fail-closed unsupported backend |
| v0.5.2 | P0 file capability broker, network proxy/egress policy, WASI snapshot/diff, platform sandbox probes; Linux native backend first | filesystem link/race/path tests, blocked DNS/redirect/LAN/IPv6 and secret access; child-tree cleanup |
| v0.5.3 | P1 permission inspector, approval queue, exact scoped grants, cancellation and audit UI across desktop and Android | UI/device tests and headless deny; rules and receipts explain actual enforcement |
| v0.5.4 | P1 Windows/macOS/Android isolation adapters, isolated WASI service, remote executor interface | real target-device adversarial tests, backend capability matrix; no silent fallback |
| v0.6.0 | P1 reviewer agent shadow mode, sanitized review context, evaluation corpus and metrics | no hard-deny escapes, human-only cases never auto-approved; measured error/latency and rollback switch |
| v0.6.1 | P1 opt-in bounded reviewer approval, ACP v1/v2 and MCP approval parity, TCK / real harness tests | reviewer cannot expand ceilings, protocol cancellation/identity/replay tests, audit and revocation |
| v0.7 | P2 multi-agent delegation, background jobs, per-agent budgets, remote isolated execution | parent intersection, revocation cascade, resource exhaustion/failure testing |
| v1.0 | P0 release gate: independent security review, reproducible builds, supported backend matrix, protocol compatibility status | publish verified limitations; no untested isolation claims |

Security is a prerequisite for broad multi-agent orchestration, not a post-1.0 feature. Version names are proposed; no dates promised.

## 8. Acceptance suite (minimum)

- Deny precedence across admin/user/workspace/session; project config and tool metadata cannot elevate; deterministic policy on every ingress; unknown action fail closed.
- Single-use grant double-spend, stale policy/identity/args, expired approval, disconnect, cancellation, concurrent approval and revocation, restart and audit replay.
- Outside-workspace and protected paths, symlink/junction/hardlink/rename race, cross-workspace read/write and SAF grant expiry.
- Egress denied on IPv4/IPv6/DNS/redirect/rebinding/private and loopback; allowed host does not authorize secrets; direct sockets fail when policy requires broker.
- Secret canaries absent from environment, subprocesses, stdout, reviewer payload, audit, crash reports; loader/proxy variables and agent sockets scrubbed.
- Compound commands, shell aliases/wrappers, nested children, interpreter/script unknown effects, package hooks, background/PTY, process tree cancellation, quotas; unsafe backend fallback denied.
- WASI module hash mismatch, no mounts/env/network, CPU/time/memory/output stress, process/UID boundary tests when introduced; module revocation behavior verified.
- ACP offered-option mapping, no implicit approval on errors; remote unverified enforcement; MCP tool schema change, re-export, caller spoofing, cross-session and confused deputy, cancellation.
- Reviewer prompt injection in repo/tool output, malformed JSON, timeout, model failure, unsafe approval, multi-step cumulative risk and data leakage; shadow precision/false-approval rate by risk, unnecessary human prompts, latency, cost; thresholds fixed before rollout.
- GUI and CLI parity, native Android entrypoints and four-platform CI; real-device checks distinct from cross-compilation.

Audit records: request/decision IDs, origin, normalized resource identifiers, policy version and rule IDs, granted capabilities, reviewer/human identity, redacted rationale, actual backend and enforcement, outcome, timestamps, revocation. Never log raw secrets; bounded retention and export; use append-only/tamper-evident logging if needed, not a claim that local admin cannot alter logs.
