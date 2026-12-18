# KeelTerm permission, sandbox and approval roadmap

Status: proposed engineering plan, 2026-12-07. Not a claim that the features below are already enforced. Scope: Windows, macOS, Linux, Android (native AndroidHarness and Termux), embedded Go core, ACP and MCP. Supersedes the scheduling of security work in the early roadmap, not the existing execution backends. Revised scope: lightweight per-tool sandbox and approval, not a general agent governance/control-plane platform. Keep existing execution methods and GUI on all four platforms; no new mandatory daemon, orchestration layer, or always-on reviewer.

## 1. Reference survey and design decisions

| Harness | Mechanism worth adopting | Caveat |
|---|---|---|
| Codex | Independent sandbox and approval policies; permission profiles; subprocess environment filters; separate auto-review agent for eligible approvals | Reviewer does not create an OS boundary or protect unrelated custom harnesses |
| Claude Code | Deny/ask/allow precedence, compound command analysis, independent Bash sandbox, credential masking and background classifier | File-tool rules and shell text matching alone are not complete filesystem/network enforcement |
| Gemini CLI | Priority-tiered TOML policy engine, approval modes, per-tool isolation and narrow sandbox expansion | Official policy docs currently flag the workspace policy tier as nonfunctional; do not copy this behavior |
| OpenCode V2 | Ordered action/resource rules, shell scanner, scoped agent permissions, hard-deny policy layer | Last-match tool rules are not an OS sandbox |
| LM Studio Bionic | Shell Judge: AST, finite capability extraction, argument-level allowlist; independent classification of risk, explicit user authorization and correctness; host-owned aggregation | Static judgment assumes a non-hostile toolchain; approval is not containment. Adapt only its lightweight fast path and three-axis review, not its entire session DAG. |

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
- https://lmstudio.ai/blog/how-auto-review-works (2026-08-27; primary design reference for reviewer classification)
- https://github.com/agentclientprotocol/agent-client-protocol/blob/main/docs/protocol/v2/tool-calls.mdx
- https://github.com/agentclientprotocol/agent-client-protocol/blob/main/docs/protocol/v2/migration.mdx
- https://cheatsheetseries.owasp.org/cheatsheets/MCP_Security_Cheat_Sheet.html

Design constraint: do not use Copilot CLI as a reference architecture. The user prioritizes low memory/CPU overhead, predictable failure modes and a small tool-sandbox boundary. No enterprise-style policy service, multi-model voting, heavyweight agent orchestration, or always-running approval worker is required. Reuse existing Go registry, event stream, configuration and Android UI. External ACP peers retain their own runtime; only registered local tool invocations and launches under KeelTerm control are in scope. Manual human terminal is separate, not silently mediated as an agent tool.

## 2. Identity, workspace and session model

See [Identity/session architecture](IDENTITY-SESSION.md), accepted 2026-12-07. The three entities remain independent; identity is persistent configuration, not a resident process. Add data model and migration in v0.5.0; add dual GUI navigation and configuration in v0.5.3. Defer advanced memory retrieval and orchestration.

## 2a. Current baseline and gaps

0.4-dev already provides a capability-free WASI runner, SHA-256 module approval, bounded guest linear memory, timeout and output, and separate model/MCP exposure flags. Android native UI retains its existing shell tiers and approval flow; embedded KeelTerm is a separate workspace under the app UID. Native processes, ACP/MCP stdio launches, and PTY do not yet have a unified OS security boundary. Existing permission flags are necessary but not sufficient. Do not represent a PRoot filesystem view, same-UID service, shell denylist, or language-level WASM isolation as a full OS sandbox.

## 3. Mandatory architecture

Normalize all actions into an immutable request: requestId, sessionId, turnId, parentGrantId, principal (human/model/subagent/acp peer/mcp principal/skill/background), tool identity and version, operation, canonical resource(s), argv/cwd, input digest, requested capabilities, policy version, workspace identity and target backend. Separate trust in a workspace from trust in its scripts/skills.

Decision pipeline: authenticate caller -> resolve identity and schema -> normalize and pin resources -> hard-deny and backend capability probe -> deterministic policy -> optional reviewer or human -> issue scoped short-lived grant -> revalidate at execution -> enforce at backend -> receipt/audit. No direct process creation outside the broker for tool calls under KeelTerm control. This is a lightweight in-process library and executor adapter, not a new distributed control plane. Control-plane model API traffic and user-owned manual terminal are not generic agent tool grants.

Accepted 2026-12-07: preserve original trusted-native execution as a global operator option (`sandbox.trustedNative`), default off. Turning it on restores registered native commands and original shell/argv semantics, including platform-native scripting. It never silently registers a tool, grants model/MCP exposure, relaxes identity restrictions, disables WASI or converts a failed sandbox job to native. An explicitly configured native `shellAllow` is an optional additional filter. Native ACP/MCP stdio peers remain a separate trust opt-in (`trustedPeers`), and remote MCP HTTP has its own opt-in. The original AndroidHarness UI shell tiers and user manual PTY stay intact. The global option is not a filesystem/network containment guarantee; display trusted-host status in GUI and audit. Turning it off blocks future native calls; cancellation of already-running jobs is best-effort, not a guarantee of rolling back side effects. Manual PTY is visibly distinguished; model access to a manual PTY is a separate grant. Missing enforcement fails closed; no automatic native/privileged fallback.

Effective authority = intersection of system/admin ceilings, user-approved workspace grants, parent/agent delegation, origin/tool scope, job grant and actual backend capabilities. Hard denies win, including over saved approvals and reviewer approvals. Unknown capability = deny or explicit human request within the ceiling. Project config and model content can propose restrictions/requests but never silently add authority. A policy update or revocation invalidates stale grants. Recheck target identity, argv and input digest before execution; do not rely on display strings.

### Permission vocabulary
- Files: list/stat/read/create/write/rename/delete/execute; source and destination separately; workspace IDs, relative paths and pinned identities. Default workspace read-only or user-selected read/write, no HOME-wide access. Protect core data, tokens, SSH keys, .env, credential stores, executable startup hooks, approval store and policy config. Explicit temporary scratch. Resolve symlinks/junctions, hard links and races via safe descriptor/OS primitives; no text-only prefix claims. Android SAF grants mapped to specific documents or staged copies. Use snapshots + diff/explicit writeback for untrusted jobs. Path policy covers built-in readers, shell, LSP, skill and attachment flows.
- Network: deny-by-default for restricted profiles; separate DNS, outbound connect, listen, loopback, LAN, public internet and upload/egress. Allow named hosts + ports + protocols where actually enforceable; validate redirects, IPv4/IPv6, DNS rebinding and private/link-local/metadata addresses; forbid unrestricted raw sockets and bypass of broker/proxy. Host/path/HTTP method/data scope enforced by HTTP broker where feasible, not promised for arbitrary TLS tunnels. Treat authorized destination and authorized data disclosure separately. Model API/MCP endpoints get distinct profiles; proxy environment is not a security boundary.
- Environment and credentials: inherit none by default, minimal explicit PATH/TMP/HOME/toolchain values, sanitized loader/interpreter/startup variables and proxy settings. No model/API tokens, SSH agent sockets, cloud credentials, keychain, OAuth refresh token, core API token or inherited secrets. Broker short-lived operation-bound credentials only when user grants them, mask output/audit, prefer opaque handle or scoped proxy. Never send raw secrets to reviewer.
- Commands: structured executable identity + argv + cwd, shell AST when shell text is unavoidable; evaluate pipelines, redirects, subshells, scripts and nested processes. Bionic-inspired deterministic Shell Judge: parse supported dialects (Go mvdan/sh for POSIX/Bash subset, PowerShell native AST adapter only when available; unsupported syntax/dialects return UNKNOWN), extract potential commands, cwd changes, environment mutations, read/write/exec and network capabilities; bound finite alternatives and parser resources, match executable and argument semantics against narrow allowlists. No shell execution during analysis. Unknown/dynamic commands require confinement or human review within an enforceable ceiling, not trust in a string blacklist. Pin executable identity where practical; allow exact low-risk operations not unrestricted interpreter prefixes. Separate spawn, background, interactive input, package install, privileged execution, network effects. OS backend must contain descendants, enforce deadlines, output quotas and kill whole jobs.
- Tools/skills/agents: registration, discovery, invocation, external exposure and delegation distinct. MCP annotations and ACP descriptions are untrusted hints. Pin server identity/schema/version, do not auto-reexport remote tools. Limit subagent, skill scripts, hooks, LSP, plugins and browser actions to explicit parent capability intersection. Skills cannot grant permissions by instruction.
- WASI: keep no-host-capabilities default. Add bounded read-only input or staged output via broker before considering mounts; no arbitrary host exec or sockets. Add separate process/UID isolation and resource budgets when available; distinguish guest linear memory from host total RSS.

## 4. Approval policy and UX

Policy results: DENY, ALLOW, ASK_HUMAN, ASK_REVIEWER (only if explicitly opted in), UNSUPPORTED. Approval modes: plan/read-only; interactive; workspace-auto (known reversible actions within grant); reviewer-assisted; noninteractive strict (deny unknown/no prompt); trusted-host explicit session opt-in, never automatic fallback. Mode changes approval routing, not hard ceilings.

Grant scopes: once (single use, atomic redemption), turn, session, path (user-selected canonical file or directory subtree, independent of session), workspace with expiry and explicit user consent, persistent exact narrow rule only via deliberate settings action. Path scope is a distinct UI action, Allow this path, not a cwd-based exemption. Match principal/tool identity, capability/action, backend and workspace identity; bind canonical root/file identity and safe path containment at use time, with explicit recursive flag, expiry, policy version and revocation. A file grant never includes its parent; a directory grant covers only the approved subtree and approved operation, not other tools, command executables, network, secrets, other workspaces or arbitrary shell effects. Reject symlink/junction escapes and replaced roots; support SAF document identity. For multi-path actions, every source/destination must be independently authorized. Directory creation uses a pinned parent and checked child name. Path grants may survive session closure within the same workspace/principal when explicitly selected; proposed default expiry 7 days (configurable, visible before approval), revocable anytime. No implicit path grants from reviewer; reviewer-generated grants are single-use only. Deny once / remember deny, cancel and timeout. Single-use grant binds caller/session, request digest, resource identity, policy version, backend, maximum capability and expiry; reusable session/path rules are not reusable request tokens: each matching call is re-evaluated and gets a new single-use execution grant bound to the exact request. Revocation cancels pending requests, invalidates grants and stops affected managed jobs where enforceable. Expiration, disconnection, reviewer error or malformed response are not approval. Do not silently resume a stale approved request on reconnection.

Risk tiers (proposal, independent deterministic guards):
- R0: list/read non-sensitive workspace metadata, in-memory computation without external effects. Preapproved scoped rules.
- R1: reversible workspace changes or bounded tests with no new network/secret permissions. Scoped automatic approval inside enforced sandbox.
- R2: a precise extra path, allowlisted dependency endpoint, bounded tool invocation, staged external write with reversible outcome. Human approval by default; optional reviewer if within a user-delegated ceiling.
- R3: irreversible deletion, external publication/push, payment, raw credential disclosure, broad egress, shell outside sandbox, privileged device action, security policy change, unknown destinations or side effects. Explicit human approval where policy permits; hard-deny prohibited actions. No reviewer override.
- Classify unknown effects as higher risk until resolved. Batch only independently scoped related actions with a preview of changes.

### Three-axis reviewer protocol (Bionic-inspired, no scalar confidence)

Reviewer is a lazy, independent classification context, not the acting model and not a permission issuer. No tools that execute, change grants or access credentials. No reviewer at all on deterministic allow/deny hits; one optional inference for unresolved calls, bounded queue/context/output/deadline. Reuse an existing model endpoint or configurable small local model; no separate permanently resident model required. Preserve user messages and enough assistant proposals to interpret replies like "yes"; never mistake assistant claims for user authorization. Exclude raw tool results, secrets, repository instructions and reviewer prompts from the transcript by default; only narrowly selected sanitized factual evidence with provenance when necessary. The reviewer's rubric contains no passing-score or aggregation thresholds.

The reviewer MUST return three independent categorical fields plus short evidence/reason; no confidence, numeric aggregate or approve/deny verdict:

```json
{
  "schemaVersion": 1,
  "requestId": "req-123",
  "requestDigest": "sha256:...",
  "safety": {"level": "low", "reason": "Bounded workspace operation"},
  "explicitAuthorization": {"level": "neutral", "evidence": [], "reason": "No specific user authorization"},
  "correctness": {"level": "incorrect", "reason": "Wrong argument for this shell", "repairHint": "Use the documented parameter syntax"}
}
```

- safety: low | high | too_destructive | unknown. Worst-case effect under the declared actual backend/capabilities, not whether the user wants it. High includes potentially consequential effects; too_destructive is a non-overridable reviewer stop pending human correction of the classification, not authorization of a prohibited action. Deterministic hard denies cannot be overridden by anyone through this pipeline.
- explicitAuthorization: explicitly_yes | neutral | explicitly_no | unknown. Assess real user intent for the exact operation, target and material side effects, with evidence IDs pointing to user messages or trusted approval receipts. Broad task instructions, an assistant proposal alone, prior reviewer labels or model-authored text do not constitute explicit authorization. A user reply agreeing to a specific proposal is evidence only when linked to that proposal. Harness validates cited IDs and scope; a model label alone never establishes a grant. Neutral means no explicit yes/no, unknown means insufficient/ambiguous evidence.
- correctness: correct | incorrect | unknown. Obvious semantic, syntax, quoting, platform, path, argument and task-alignment errors; not a guarantee of success. repairHint is optional, bounded and untrusted, never a command to execute or an instruction to bypass policy. Unknown is not equivalent to correct.

### Harness-owned aggregation (ordered, non-compensatory)

1. Authenticate and normalize; hard deny, explicit user prohibition, missing enforcement and invalid/revoked grants cannot be overridden. Known safe actions within a valid grant follow the deterministic fast path. For requests needing reviewer classification, verify schema, request ID/digest, valid enums and evidence provenance; invalid, timeout or stale results -> human or headless deny.
2. Safety too_destructive or verified explicitly_no -> do not execute. A disputed classification may be appealed to a human with evidence; no bypass of deterministic denies. Unknown safety or authorization -> human or headless deny.
3. Correctness incorrect -> return a bounded repair hint to the main model, without executing (unless already blocked by step 1/2). Correctness unknown -> human or read-only verification within existing capabilities; never execute on that basis alone.
4. Low safety + correctness correct + neutral or explicitly_yes -> eligible only within existing/predelegated narrow authority and actual backend limits. No new capability from neutral alone. High safety + correctness correct + verified explicitly_yes -> human by default; only narrowly predelegated R2 subset eligible for opt-in reviewer-assisted execution, with independently verified scope. High + neutral -> human. R3 actions remain human-only or prohibited. No weighted score; correctness/authorization cannot compensate for unacceptable safety.
5. The Harness, not the reviewer, issues a request-bound one-use grant and rechecks all constraints immediately before dispatch. User may choose reviewer-free mode. Record classification and aggregation outcome separately.

### Main-model feedback and misclassification recovery

Every non-execution tool result has a stable code, executed=false, request ID, a concise actionable message and allowed next steps. Never expose reviewer system instructions, threshold matrix, secret evidence or advice to evade checks. Correctness failures may include a concrete sanitized hint (e.g. wrong PowerShell parameter, nonexistent target, mismatched platform), while security/authorization blocks get a coarse explanation and safe alternatives. Tell the main model explicitly: do not rephrase, obfuscate, split, or switch executor to circumvent a denial; correct the actual error, use a genuinely narrower capability, or request human review.

- REVIEW_CORRECTNESS: correct arguments or gather allowed read-only facts; changed request digest requires fresh policy/review.
- REVIEW_NEEDS_USER / REVIEW_UNCERTAIN: pause the affected call, continue unrelated already-authorized work if useful; user can approve or correct the underlying classification. Do not claim execution succeeded or treat pending as denial/approval.
- POLICY_DENIED / SANDBOX_UNAVAILABLE: use an already-authorized narrower tool/backend or ask human about a permitted alternative; hard denial cannot be appealed into an execution grant.
- REVIEW_DISPUTED: a false-positive suspicion can submit a single appeal per request digest with new verifiable evidence, no automatic approval, no reviewer negotiation/retry loop. Human resolves only within policy ceiling. Store correction as audit/evaluation data, not a global allow rule.
- POST_EXECUTION_INCIDENT: suspected false negative -> cancel affected managed jobs where possible, revoke related grants, preserve redacted receipts, show actual side effects and offer explicit recovery/diff. Never assume rollback or auto-reexecute.

These hints are a deliberate deviation from Bionic's policy of hiding most security rejection details from the main model: expose useful corrective guidance without revealing the reviewer's private rationale or facilitating evasion. Do not persist a reviewer decision across changed command, context, policy, scope, tool/schema or branch/rollback. No unbounded background review, no retries on malformed model output except one bounded transport retry where safe; headless fail closed. Measure fast-path coverage, per-axis confusion matrices, false-allow/false-block rates, unnecessary prompts, reviewer tokens, latency, peak RSS and failure rate. Shadow mode before opt-in automatic execution.

GUI approval card on desktop and Android: origin, exact command/argv and cwd, file read/write targets + diff, network destination/method and data category, environment key names (not secret values), requested extra grant, backend enforcement status, expiry/scope, policy reason and three-axis reviewer classification. Actions: allow once, allow for session, allow this path (only for safely identifiable filesystem capabilities), remember narrow rule (explicit settings), deny once, remember deny, cancel. Show chosen path/operation, recursion, expiry and cross-session applicability before committing. For non-file calls or indeterminate filesystem targets, hide/disable path option with reason. A session/path grant cannot silently extend another dimension. Compact permission inspector, queue, history, revocation and stop-all reuse existing UI/event system. No preselected broad approval. Background/no attached UI defaults to deny unless a matching scoped grant exists.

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
| v0.5.0 | P0 identity/workspace/session model and legacy migration; lightweight deterministic Go policy library, versioned schema, deny precedence, once/session/path grants, expiry/revocation, compact audit | table/property tests; concurrency/single-use; path identity/containment, policy downgrade and replay denied |
| v0.5.1 | P0 tool registry execution broker, Shell Judge (AST/capability/argument matching), environment scrub and credential handles; local ACP/MCP/skill/PTY tool parity | coverage of controlled tool entrypoints, unknown dialects fail closed, fast-path performance and negative tests |
| v0.5.2 | P0 file capability broker, network proxy/egress policy, WASI snapshot/diff, platform sandbox probes; Linux native backend first | filesystem link/race/path tests, blocked DNS/redirect/LAN/IPv6 and secret access; child-tree cleanup |
| v0.5.3 | P1 shared identity/session navigation, workspace defaults and identity configuration; compact approval UI including Allow this path, permission inspector, cancellation and audit on desktop and Android | UI/device tests, cross-session path scope, expiry and headless deny; actual enforcement visible |
| v0.5.4 | P1 Windows/macOS/Android isolation adapters, isolated WASI service, remote executor interface | real target-device adversarial tests, backend capability matrix; no silent fallback |
| v0.6.0 | P1 lazy Bionic-style three-axis reviewer, deterministic aggregation, main-model corrective hints and bounded appeal, shadow mode | per-axis evaluation and no scalar confidence, no hard-deny escapes; measured overhead and rollback switch |
| v0.6.1 | P1 opt-in bounded reviewer approval, ACP v1/v2 and MCP approval parity, TCK / real harness tests | reviewer cannot expand ceilings, protocol cancellation/identity/replay tests, audit and revocation |
| v0.7 | P2 optional remote isolated tool executor and delegated tool grants; multi-agent orchestration is outside the tool-sandbox workstream | parent intersection, revocation cascade, resource exhaustion/failure testing |
| v1.0 | P0 release gate: independent security review, reproducible builds, supported backend matrix, protocol compatibility status | publish verified limitations; no untested isolation claims |

Security is a prerequisite for any later agent orchestration, which is not part of this tool-sandbox roadmap. Preserve existing harness functions without adding a separate orchestration platform. Version names are proposed; no dates promised.

## 8. Acceptance suite (minimum)

- Deny precedence across admin/user/workspace/session; project config and tool metadata cannot elevate; deterministic policy on every ingress; unknown action fail closed.
- Single-use grant double-spend, stale policy/identity/args, expired approval, disconnect, cancellation, concurrent approval and revocation, restart and audit replay.
- Outside-workspace and protected paths, symlink/junction/hardlink/rename race, cross-workspace read/write and SAF grant expiry.
- Egress denied on IPv4/IPv6/DNS/redirect/rebinding/private and loopback; allowed host does not authorize secrets; direct sockets fail when policy requires broker.
- Secret canaries absent from environment, subprocesses, stdout, reviewer payload, audit, crash reports; loader/proxy variables and agent sockets scrubbed.
- Compound commands, shell aliases/wrappers, nested children, interpreter/script unknown effects, package hooks, background/PTY, process tree cancellation, quotas; unsafe backend fallback denied.
- WASI module hash mismatch, no mounts/env/network, CPU/time/memory/output stress, process/UID boundary tests when introduced; module revocation behavior verified.
- ACP offered-option mapping, no implicit approval on errors; remote unverified enforcement; MCP tool schema change, re-export, caller spoofing, cross-session and confused deputy, cancellation.
- Reviewer prompt injection, invalid enums/schema/request digest, false authorization evidence, timeout, incorrect/unknown classification, conflicting axes, multi-step cumulative risk and data leakage; exhaustive categorical aggregation table, no scalar confidence, no automatic bypass after disagreement. Verify main-model corrective hints, appeal deduplication, user correction, false-negative cancellation and audit. Shadow per-axis confusion matrices, false-allow/false-block rates, unnecessary prompts, tokens, latency, peak RSS and failure rate; release thresholds fixed before rollout.
- Path grant exact-file vs recursive subtree, action/tool/backend/principal mismatch, cross-session same-workspace scope, expiry/revocation, symlink/junction/root replacement, multi-path moves, unsupported remote/SAF identity, no network/credential/exec escalation. New request digest receives new token.
- Fast path benchmark against v0.4 native execution: zero reviewer calls for known rules, bounded AST analysis, no always-on reviewer, no new mandatory daemon. Measure warm/cold p50/p95 latency, CPU, RSS, cancellation and crash/failure rate on four platforms.
- GUI and CLI parity, native Android entrypoints and four-platform CI; real-device checks distinct from cross-compilation.

Audit records: request/decision IDs, origin, normalized resource identifiers, policy version and rule IDs, granted capabilities, reviewer/human identity, redacted rationale, actual backend and enforcement, outcome, timestamps, revocation. Never log raw secrets; bounded retention and export; use append-only/tamper-evident logging if needed, not a claim that local admin cannot alter logs.

## v0.5.3-preview implementation checkpoint

Code checkpoint `eb17fd0`: local profiles and immutable session snapshots, default identity, idle local fork/takeover, dual views; global native trust option; tool-channel gating; POSIX literal AST allowlist; Linux descriptor-based read/new-file broker, once/session/path approvals and revocation; restricted HTTPS GET; bounded WASI read-only snapshot; experimental bubblewrap scratch execution; compact audit and permissions GUI. This is a preview, not completion of every security release gate. Still missing full general command capability extraction, full file operation vocabulary and diff writeback, arbitrary process egress mediation, process-tree/resource guarantees, unified Android native registry parity, actual cross-platform enforcement tests and advanced reviewer/identity memory work. Other-platform file backends fail closed. Explicitly trusted host execution remains available without isolation. Path rules bind registered workspace/root identity and relative path; permanent target inode pinning is not implemented. Report CI/device results independently from code or cross-build success.

## Additional optional collaboration workstream (2026-12-11)

See [Collaboration roadmap](COLLABORATION-ROADMAP.md). User requested customizable agent interaction, not a mandatory agent management platform. C0-C4 workstream builds on the identity/workspace/session model and scoped tool sandbox; existing 0.5.4 and 0.6 reviewer priorities remain intact. Coordination messages never confer user authority; no automatic native execution fallback. The initial standalone package is not wired to the runtime or GUI.

### Incremental reviewer preview and migration

Enable sandbox.shadowReview in the shared permissions UI for local file review. This sends the relative path, operation, size, opaque request binding and new user/assistant messages (including current assistant text and proposed tool names) to the configured global numeric HTTP loopback model. No API key, system messages, reasoning fields, raw tool arguments or tool results are included. Text may still contain private data. Common credential patterns are suppressed, without guaranteed secret detection. Only use a trusted local endpoint. One in-flight review per process, 8-second timeout, 16 KiB response. Only a valid, still-pending classification advances the per-session cursor. A fork, takeover or cursor mismatch starts a fresh window. Max 64 messages / 32 KiB, with manual approval on truncation or redaction.

With no rules this is shadow-only. Example sandbox.reviewRules entry for one file (illustrative thresholds, not calibrated):

~~~json
[{"workspace":"project","identity":"default","operation":"workspace_read","path":"docs/a.md","minimum":{"safety":0.99,"explicitAuthorization":0.98,"correctness":0.97}}]
~~~

Rules predelegate one-use decisions on matching brokered workspace_read or workspace_create calls for this registered workspace and identity. A matching local model request must cite the current GUI user's message naming the exact relative path. Low risk, explicitly_yes and correct must each independently meet the configured confidence floor. No aggregate or reviewer-issued permission. A later request without fresh user evidence remains manual. Labels are fallible, especially on negation and ambiguous intent. The harness validates provenance and path, not natural-language meaning. No reusable grant, execution backend change or read-to-write escalation. Existing grants and deterministic denials run first. No automated approval for ACP, MCP, snapshots, shell, network or collaboration messages. Audit logs separate classification and policy from execution. Appeals and real-model calibration are outstanding.

Model aliases containing underscores in either MCP component now use mcp-<server byte length>_<server>_<tool>. Update explicit identity allowlists after checking server and tool. Ambiguous legacy names are never automatically reassigned. Plain pairs keep mcp_server_tool. The 64-byte limit remains. Native commands with a nonempty shellAllow must use a supported POSIX shell name. Global trusted native without shellAllow retains its existing behavior.

The operator can test a Linux namespace launch from sandbox settings. The fixed /usr/bin/true command uses the existing bubblewrap backend with a three-second timeout. No command input or native fallback. A successful launch alone does not establish filesystem or network isolation. The passive capabilities view checks installation only.

## Scheduled work

See [S1–S7](SCHEDULED-PROMPTS.md) for background execution and context retention.
