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

Identical consecutive publications are suppressed. Reports create session events. notify=true and escalate also request an in-app toast on refresh. No external push. The user can inspect counters and the last status in the scheduler. No general side-effecting tools are enabled. Future write-capable adapters must keep separate receipts and reviewer cursors and fence replays before they can be enabled.

## Conditional probes

In the GUI, open 定时任务 on a local session. Edit the JSON and explicitly confirm the recurring read and disclosure of selected fields to the session model. The authenticated HTTP equivalent is POST /api/schedule with id (session), action (create/list/now/pause/resume/remove), job (job ID for controls), and spec plus approveProbe=true for a new probe. Pause cancels the running request. Remove forgets the schedule; existing publications and audits remain.

~~~json
{
  "seconds": 300,
  "prompt": "Report the conclusion. Escalate a failure for operator review.",
  "probe": {
    "tool": "sandbox_https_get",
    "url": "https://api.github.com/repos/OWNER/REPO/actions/runs/RUN_ID",
    "fields": ["status", "conclusion"]
  },
  "condition": {"op": "eq", "field": "status", "value": "completed"}
}
~~~

Enable restricted HTTPS GET and allowlist the exact hostname first. Use a public JSON object within 64 KiB. No credentials, redirects or query strings. Each job authorizes its exact URL until removal or invalidation. Pick at most 12 dotted object fields, together at most 8 KiB. A selected object includes all of its children. Configure only trusted sources. Replace the example URL placeholders before use.

For an existing task, use a probe such as {"tool":"collab_task","room":"room","task":"build","fields":["state"],"onEvent":true} and condition {"op":"transition","field":"state","from":"claimed","value":"done"}. The caller needs a pinned room membership with allowAgentTools, identity access to collab_orchestrate and visibility of the task. Fields are limited to state, owner, revision. Task operations can bring the next check forward. The interval remains a fallback, and intermediate changes may coalesce.

Conditions use op and field. eq/ne/gt/lt take value, exists checks key presence, changed/hash_changed compare canonical JSON hashes, transition takes from and value, stable_for takes a duration in seconds measured from the first unchanged sample. Combine with all/any and children. A missing field fails a leaf. A change or transition requires a prior sample. Only a new match or changed selected data wakes inference. Errors and cancellations preserve the last successful sample. Only hashes, times, a match flag and bounded counters persist for observations. A published full report includes the projected input.

## Background budget

Set maxSeconds to a ceiling at least as long as seconds to double the interval on repeated unchanged skips, discards, duplicates and errors. Omit it for fixed intervals. A meaningful change resets the delay. timeoutSeconds defaults to 90 and is capped at 300. maxCalls optionally caps model attempts for the whole job, including failures and cancellations. A spent budget requires a new job. Inference requests cap output at 2048 tokens. Choose explicit caps for paid endpoints.

There is one background slot per GUI service. Foreground and collaboration turns take priority and cancel active background requests on a best-effort basis. An upstream endpoint may continue computing after cancellation. The fixed instructions, schema and task precede the mutable checkpoint and observations. This permits provider-managed prefix reuse. No provider-specific KV handles, main-session cache sharing or cache-hit guarantee. The GUI shows run counts, skipped probes, last duration and non-streamed provider token metrics. Missing cached_tokens means unknown. No full transcript, tool arguments or scheduler results are fed to the file reviewer.

## Verification

Run go test -race -run '^TestScheduled' . from keelterm/core. Fixtures exercise 144 silent turns, restart and cancellation, a real authenticated local GUI timer, task events, failed-edge recovery, no inference for unmatched conditions, preemption, budgets and delayed delivery. Network-policy tests use validation and local fixtures, without a live third-party account.
