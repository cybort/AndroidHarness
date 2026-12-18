# Lightweight customizable collaboration framework

Accepted additional workstream proposal, 2026-12-11. Existing 0.5.3-preview remains the baseline; finish tool-sandbox platform gates and the three-axis Bionic reviewer independently. No resident agent, mandatory message broker, shared model context, Python/JS workflow engine or distributed control plane. Collaboration is opt-in per workspace and room. Identity remains configuration; each participant binds an actual session and independently authorized executor. The user's manual and trusted-native options remain intact.

## Research and primitive distinctions

| Reference | Adopt | Avoid |
|---|---|---|
| OpenAI Agents SDK | Agent-as-tool (caller owns reply) vs handoff (reply ownership transfers), filtered context | assuming full transcript or credentials must transfer |
| Claude Code Agent Teams / cross-session messaging | mailbox, shared dependency task list, direct peer messages | spawning agents automatically, full-team token cost and shared file conflicts |
| AutoGen AgentChat | round robin / selector / swarm, explicit termination | infinite open-ended chat and shared transcript by default |
| LangGraph | typed graph edges, fan-out/join, state reducers, interrupt/checkpoint | requiring a full graph runtime for direct messages |
| Microsoft Agent Framework | sequential/concurrent/handoff/group-chat templates | mandatory heavyweight orchestration runtime |
| A2A | messages, task lifecycle, artifacts, context correlation | assuming remote task completion proves local permissions or delivery guarantees |
| ACP v1/v2 | drive existing local/remote harness session, updates, cancellation; v2 accepted vs idle | treating acceptance as completion; inventing agent-to-agent mailbox in ACP |

Primary references checked 2026-12-11:
- https://developers.openai.com/api/docs/guides/agents/orchestration
- https://code.claude.com/docs/en/agent-teams
- https://microsoft.github.io/autogen/stable/user-guide/agentchat-user-guide/tutorial/teams.html
- https://microsoft.github.io/autogen/stable/user-guide/agentchat-user-guide/swarm.html
- https://langchain-ai.github.io/langgraph/concepts/multi_agent/
- https://learn.microsoft.com/en-us/agent-framework/workflows/orchestrations/
- https://a2a-protocol.org/latest/topics/life-of-a-task/
- https://a2a-protocol.org/v0.3.0/specification/
- https://github.com/agentclientprotocol/agent-client-protocol/blob/main/docs/protocol/v1/overview.mdx
- https://github.com/agentclientprotocol/agent-client-protocol/blob/main/docs/protocol/v2/overview.mdx

## Primitives

Message: direct, multicast (expand to authorized individual routes), or reply; durable mailbox; no model invocation, no system/user-role escalation. Prompt: an explicit request to schedule a recipient turn; queued (default, wait for user/explicit scheduling rule) or immediate (only explicit opt-in edge, accepted budget and idle target; if busy retain queue, never interrupt by default). Preserve actual sender as agent, not user. For ACP prompt that only accepts user-message semantics, use a clearly attributed envelope plus explicit operator-approved adapter policy or refuse; no invented user approval. Delivery/acceptance/completion separate. Side chat to main chat follows the same contract; immediate is explicit auto-submit, not just displaying a message.
Delegate/consult: child task with inputs, deadline, result contract and correlation; parent retains reply/control, may await result asynchronously or continue. Handoff: offer then accept/reject/expire; transfer task ownership or foreground reply ownership (explicit distinct scopes); never implicitly copy permissions or destroy sender session. Session identity takeover is a different existing operation. Taskboard: shared structured tasks, dependencies, revision-CAS claim, owner, lease/heartbeat when active, blocked/running/review/done/failed/cancelled, priority, evidence and artifact references. Agent reports are not verified success. Artifact: typed reference/hash/provenance/media and share grant, not arbitrary local path. Signal/event: bounded status notification, state trigger or cancellation; non-executing default. Shared state: namespace-specific typed keys and deterministic reducers, not writable shared system prompt. Human: approve, steer, pause, reassign, resolve conflicts and terminate.

## Composable topology and scheduling

A declarative CollaborationDefinition is separate from identity/session/tool configuration: version, room, workspace, participant roles mapped by operator to existing session IDs, directed per-kind edges, trigger/delivery policy, task visibility, budgets, stop conditions, context sharing rules. Host validates every session's live workspace/identity and membership; model can propose a graph but never install it, enable immediate or add privileges. Built-ins are templates over the same primitives: direct peer/side-chat, manager-worker, pipeline, fan-out/join (bounded parallel), reviewer loop (bounded retries), taskboard self-claim, round-robin, swarm handoff. No execution of arbitrary user-provided graph scripts in host process. Future custom reducers/rules may use declarative predicates or separately authorized WASI modules with no ambient permissions. Graphs may have bounded cycles; task dependencies are acyclic. Dynamic participants require operator approval and capacity limits. Default manual/queued mode, concurrency 1; user can set per-model/endpoint limits (prefill/decode contention), max active sessions, steps, depth, fan-out, prompt count, bytes/tokens, deadline and cost if provider reports it. No infinite retry or automatic resume of unknown side effects. Idle rooms use no inference or worker; scheduling reuses existing turn lifecycle.

## Runtime architecture

Authenticated host -> room router + typed event journal -> inbox / taskboard / optional scheduler -> existing local or ACP session adapter -> existing tool policy/broker. All agent-originated operations pass live identity restrictions and tool authorization; route authority is not tool authority. No cross-workspace content by default; explicit recipient-scoped sharing; do not inject full history, raw secrets, reviewer hidden rationale or system prompt. Keep origin (user/agent/tool), immutable ID, sequence, correlation, causation, room/workspace/session, config revision, expiry. Same identity can participate through multiple distinct sessions. Use short context capsules: objective, selected evidence/source, constraints, expected outputs, references. Review/consult should use separate context, not replace parent history. Persist journal and task transitions transactionally using existing storage or per-room store; durable outbox, dedup by stable ID + exact request fingerprint, cursors/ack, lease fencing token and revision CAS; crash recovery marks unknown runs interrupted and asks before replaying side-effectful operations. At-least-once delivery with dedup, not exactly-once execution. File editing across workers uses explicit disjoint path ownership or worktrees + review/merge (coordination lock is not filesystem security). Cancel propagates by actual dependency/ownership, not broadcast to unrelated sessions; route revocation invalidates pending work. No shared API token exposed to agents.

## Adapters and UI

Local adapter uses existing session begin/run/end with atomic idle reservation; keep agent-origin context distinct from user. ACP v1 completion via stop reason; v2 accepted vs idle distinction, map remote IDs and preserve external restrictions; absent capability -> explicit unsupported, no fake handoff. MCP optional scoped coordination tools (list inbox, send, propose prompt, task read/claim/finish, artifact ref) only under authenticated room/session principal, no global GUI token or broad re-export. A2A optional later adapter with Agent Card allowlist, negotiated version, task/context IDs, cancel and streamed/polled updates; external artifacts validated; remote effects unverified. Reviewer role remains classification-only; it cannot gain collaboration execution rights from identity or room.
Shared Web GUI on Windows/Linux/macOS/Android embedded: Rooms tab, participant/session graph or form, inbox, taskboard, timeline, side chat main-chat target, queued/immediate indication, per-room budget, pause/stop, grant and audit status. JSON import/export and preview diff, safe validation, no model-authorized config changes. Native AndroidHarness UI parity separately, do not claim native chat routing through shared Go until verified.

## Implementation and milestones

Current added foundation: dependency-free Go package collab with immutable copied routing links, validated bounded room definitions, directed per-kind routes, explicit immediate Prompt intent permission, idempotent message IDs, recipient inbox/cursor, in-memory task creation/dependency checks, atomic revision-CAS claim/finish and participant-local task reads, example JSON and unit tests. It records routing intents only. Does not persist, dispatch turns, accept handoffs, expose tools/API, bind to actual sessions, enforce tool sandbox, implement leases or GUI. Host must authenticate participant, verify live workspace/session membership, and enforce data-sharing policy before use. Do not expose this library directly to model/MCP as an authority. Code is experimental, no version release or runtime enablement.

| Milestone | Work and release gate |
|---|---|
| C0 (foundation, parallel to 0.5.4) | typed room definition and in-memory primitives; unit/race tests, denied routes, message idempotency, task CAS and budgets |
| C1 (after 0.5.4 tool boundary) | actual session membership, config revisions, durable journal/outbox, inbox GUI + manual Prompt, room isolation, crash/revocation tests |
| C2 (0.6.x after reviewer/policy integration) | queued/immediate dispatch with atomic per-session reservation, delegate/result, offer/accept handoff, taskboard leases/fencing, user pause/cancel and budget scheduler; no prompt loops or authority escalation |
| C3 (0.7 collaboration preview) | configurable templates + declarative DAG/fan-out/join/review/round-robin/swarm, bounded dynamic routing, artifact sharing, file conflict coordination, four-platform GUI and performance testing |
| C4 (0.7.x interoperability) | ACP adapters (v1/v2), scoped MCP coordination tools, optional A2A adapter, version negotiation and integration fixtures/real harness tests |

C milestones are independent workstream labels; proposed release placement, not a reschedule of Bionic reviewer or existing security gates. Tests: sender spoof, invalid session/workspace, unauthorized kinds/immediate, duplicate/changed ID, lost ack/restart, busy-session race, duplicate task claim/expired lease, dependency cycle, handoff rejection/timeout, no context/authority transfer, cancellation and repeated side effects, graph cycles/budget, per-recipient artifact scope, prompt injection/user attribution, model endpoint overload and prefill/decode contention. Report p50/p95 route latency, memory per room, total model turns/tokens and recovery. Benchmark single-session baseline (collaboration disabled, zero additional model calls).

## C1 preview checkpoint

Adds bounded per-room atomic JSON journal with validated replay, write-before-publish, persistent dedup and task transitions; registered workspace/session binding checked on each operator call; authenticated GUI-only room creation, inbox paging, queued message and taskboard operations. A copied Prompt remains a draft until the human explicitly sends it. Immediate rejected at host boundary, no scheduler or agent-facing tools. Single writer, O(n) replay per mutation, 16 MiB per room / 32 rooms, no lease or fsync of parent directory guarantee, no automatic recovery of corrupt files. Room becomes unavailable if a participant session or identity disappears or workspace root changes. No runtime action on restart. Native AndroidHarness chat remains separate. These are incremental C1 features, not C1/C2 acceptance completion.


## C2-C4 implementation checkpoint (2026-12-12)

- C2.1: persistent reservation and results, queued operator dispatch, explicit immediate route with bounded in-process queue drained when sessions finish. No restart replay. One active collaboration inference per App, 5-minute pending expiry, 3-minute turn deadline. Automatic local workers use independent inference-only context (no tools, MCP, history or user authority); ordinary user turns remain independent.
- C2.2: delegate/consult returns a durable run ID and recipient result; sender can poll via collab_orchestrate. C2.3: task handoff offer/accept/reject with task revision fencing; does not yet transfer foreground conversation reply ownership. C2.4: five-minute task lease, renewal, voluntary release, expiry -> interrupted, cancel and explicit operator requeue. Task result is self-reported, not proof of side effects; managed cancellation is best-effort.
- C3: configurable static DAG with bounded nodes, dependency result capsules, cancellation, persisted run records. Sequential topological execution (fan-out/join dependencies, not parallel workers); dynamic loops/swarm/round-robin templates, artifact-file sharing and multi-worker worktrees remain later. Room pause persists and invalidates pending/active work and scoped credentials.
- C4: operator-confirmed dispatch to existing trusted ACP v1/v2 sessions using existing remote lifecycle; external peer tool isolation unverified. Independent room/session-scoped loopback MCP endpoint and text-only A2A 0.3 JSON-RPC task subset (message/send, tasks/get, tasks/cancel). Explicit participant opt-ins allowMcp/allowA2a, separate ephemeral 30-minute bearer, no global MCP token; no public agent cards, stream/push, remote A2A client or protocol certification. Scope revoke cancels managed work, expiry blocks subsequent actions. Existing ACP stdio and global MCP remain unchanged.
- Agent orchestration tool: collab_orchestrate, advertised to a local model only when its live identity permits it and an operator-created room explicitly allows allowAgentTools for its pinned participant. Operations list/view/send/task transitions/workflow/cancel. Scoped MCP exposes only this tool. No arbitrary room creation, permission changes, arbitrary command execution, or untrusted sender identity. Legacy unpinned rooms remain operator-only; recreate to opt in. Handoff changes task ownership, not authority.
- Validation: unit/race and integration fixtures are in core/collab and core/collaboration_test.go; CI status is independent of this implementation checkpoint. Native AndroidHarness collaboration UI remains separate; shared embedded Web GUI receives this functionality. No release certification claim.

### C3 bounded templates

Room JSON accepts workflow template "pipeline" (one pass), "round_robin" (at least two steps), or "review" (two distinct recipients). Set rounds to a fixed positive count, default one. See examples/collaboration/code-review.json. Each step receives the original input and its predecessor's untrusted result, including across rounds. Templates cannot specify dependsOn. Omit template and rounds for a custom DAG. The operator approves this data flow when configuring the room. Execution stays serial, with at most 16 expanded steps, ordinary route checks, prompt/message budgets, and no automatic retries. Review is advisory, without tool permissions. Start via the existing workflow operation in the Rooms UI or collab_orchestrate.

## Scheduled work

See [S1–S7](SCHEDULED-PROMPTS.md) for background execution and context retention.
