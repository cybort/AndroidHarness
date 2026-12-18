# Scheduled prompts and context retention

A schedule belongs to one local session. The authenticated operator sets its prompt and interval. Scheduled work never becomes user evidence or model-authorized configuration. Keep the foreground transcript proportional to meaningful changes, even after days of polling.

| Priority | Scope | Acceptance |
|---|---|---|
| P0 S1 | Persistent interval jobs, coalescing, pause, cancellation, restart | Reserve before inference. Pause unknown outcomes. No burst on restart. |
| P0 S2–S4 | Ephemeral inference, terminal context_commit, checkpoint overwrite, result deduplication | Repeated discard/checkpoint leaves messages, events and reviewer cursor unchanged. Persist published context and job outcome together. |
| P1 S5 | Operator-defined read-only probes, transitions, changes, composite conditions | False conditions make zero model calls. Failed probes do not consume transitions. |
| P1 S6 | Live session and permission checks, collaboration events and reviewer isolation | No ambient execution tools, grant expansion or user impersonation. Reject stale work after rewind or reconfiguration. |
| P2 S7 | Stable inference prefix, bounded background work and adaptive retry | Preserve provider cache eligibility. Measure model calls, skipped probes, delay and foreground interference. |

## Execution contract

The shared GUI service owns the scheduler. It does not wake a suspended device or run in standalone ACP/MCP processes. JSON stores assume a single writer. SQLite checks session revisions. Stop and restart retain job state. After interruption inspect the job before resuming. A fork never copies jobs. A configuration, history generation or identity change invalidates existing bindings. Recreate affected jobs.

Only the authenticated GUI can create, pause, resume, run now or remove jobs. A forced run still respects all policy checks. No overlapping calls for the same job. A due tick while unavailable coalesces. Each inference receives the operator prompt and latest checkpoint in a fresh request, with no foreground messages, skills or general tool registry. Only context_commit is available. It terminates the run locally without a second completion. Plain text, malformed calls and extra calls never publish. This requires a tool-capable OpenAI-compatible endpoint.

| Mode | Durable effect |
|---|---|
| discard | Keep only scheduling metadata. |
| checkpoint | Replace the bounded JSON state, with no conversation event. |
| summary | Append one attributed assistant report. |
| full | Append the bounded task input and report as one attributed assistant message. Never replay synthetic tool calls or reasoning. |
| escalate | Append the report, notify in the session and pause for operator review. |

Identical consecutive publications are suppressed. Notification means a visible session event. No external push. The user can inspect counters and the last status in the scheduler. No general side-effecting tools are enabled. Future write-capable adapters must keep separate receipts and reviewer cursors and fence replays before they can be enabled.
