# TabBridge visual canvas (protocol 1)

KeelTerm's local OpenAI-compatible model loop can maintain a persistent browser
image reference, reconstructing TabBridge PNG keyframes, dirty rectangles and
motion-copy updates. **Persistent means across tool calls and sequential
session turns while the volatile reference lives, not browser data on disk.**

## Set up

1. Install [TabBridge](https://github.com/cybort/TabBridge) with visual canvas
   protocol 1 support and pair the browser extension. Explicitly share a tab
   and allow screenshots/streaming as appropriate in TabBridge. KeelTerm
   never starts a browser stream, shares a tab, or grants browser permissions
   automatically.
2. In KeelTerm's MCP Client settings, register the trusted TabBridge server,
   explicitly allow its transport in Sandbox settings, allow the required
   tools, and add `"visualCanvas": true`:

   ```json
   {
     "name": "tabbridge",
     "transport": "stdio",
     "command": "python3",
     "args": ["/absolute/path/to/TabBridge/server.py"],
     "enabled": true,
     "allowModel": true,
     "allowAcp": false,
     "visualCanvas": true,
     "tools": ["browser_visual", "browser_ocr", "browser_stream", "browser_mouse", "browser_key", "browser_batch", "browser_release"]
   }
   ```

   Use the actual TabBridge install/launch command rather than the example if
   they differ. Enable only the tools you want the agent to use. The existing
   identity/workspace/tool allowlists continue to apply.
3. Configure a **vision-capable OpenAI-compatible Chat Completions model**
   accepting `image_url` with PNG data URLs and tool messages. Enabling
   `visualCanvas` explicitly authorizes sending the captured image to that
   configured model endpoint. For confidential pages, choose an appropriate
   local endpoint. The feature is off by default; no screenshot/image is
   uploaded by the adapter when disabled. A rejected image request is reported
   without retrying or dumping its error body.
4. Ask the model to observe the shared viewport with `browser_visual`. You may
   request a region or lower `max_width`; `source=latest/next` requires an
   already authorized and active capture stream. Local OCR is a separate tool
   from TabBridge, scoped to the verified frame and view. A matching live OCR result retains that same image in the next request. Textual OCR is not a replacement
   for the verified image. Do not assume every visually detected control is
   clickable or permission to act.

## Negotiation and reconstruction

The adapter requires both the explicit per-server flag and
`browser_visual.inputSchema.properties.canvas_protocol` advertising constant
or enumerated integer 1. It injects `canvas_protocol=1`, `motion=true`
and the reference ID managed by KeelTerm; model-supplied base identifiers are
not used. A missing reference requests a full frame. The producer must return
`visual_protocol=1`, an opaque UUID `view_id`, UUID `frame`, `base`,
`size`, `viewport`, `region`, `format=png`, and lowercase
`pixel_sha256` (SHA-256 of opaque row-major RGB bytes of the complete target
canvas). A view changes across navigation, revocation, capture restart, or
incompatible geometry. Full frames cover the whole canvas and have null base.

All copy source rectangles are read from the immutable preceding frame, then
ordered image patches are written to the candidate canvas. Before publishing,
the adapter validates the view/base/frame transition, metadata/geometry, PNG
dimensions and opacity, complete block count, pixel hash, and live session
tool context. A corrupt or stale update is rejected atomically; the reference
is discarded and the next explicit call requests a full frame. No automatic
tool replay occurs. An unchanged result must refer to the same frame and hash
and contain no image blocks.

Bounds: 4,000,000 canvas pixels, each dimension at most 4,096; 12 PNG patches,
64 copies; 5 MiB total compressed PNG input and 5 MiB composed PNG output; 32
KiB header; two concurrent visual decodes. At most eight retained canvases
and 64 MiB of raw + wire-image data globally, with a two-minute expiry.
The receiver's bounds cannot raise the producer's smaller limits.

## Context and privacy

Normal tool results remain text messages associated with their original tool
call ID. The compact verified geometry/identity/stability metadata is stored
as text. Encoded patches and screenshot pixels are **never** stored by the
canvas adapter in durable history, events, audit results, reply prediction,
reviewer windows, or a fork. One current image is provided in the live
inference wire request as an explicitly labelled untrusted tool observation
using OpenAI's user-message image content part (not a real user instruction).
No historical image array or base64 tool delta is accumulated in model
context. A new turn starts without a wire image until a fresh observation.

The memory reference is scoped to the local session, registered server,
history revision, tool binding, policy and TabBridge view/frame. Other-session
or operator actions invalidate references; release/stream restart, cancellation,
rewind, configuration changes, deletion, observed disconnect/error and shutdown clear their
applicable references. A new action drops the current wire image so the model
cannot mistake it for the resulting screen. TabBridge's live checks and view
identity guard externally changed or revoked tabs on the next capture. An
image already delivered to the configured model cannot be recalled; the
snapshot is not proof of current page state. Do not rely on a cached image
as authorization to click.

Only the local Chat Completions loop negotiates this adapter. Legacy MCP tool
calls, manual MCP inspection, remote ACP agents and non-canvas screenshot tools
retain their existing semantics; they do not gain implied visual permissions.

## Session-owned stdio browser sharing

For an opted-in stdio server whose allowed `browser_visual` advertises
canvas protocol 1, KeelTerm retains the MCP child after a successful local
turn that actually invoked an authorized tool (discovery alone does not keep a new child) so the existing TabBridge browser grant and producer reference survive
the next turn. The user does **not** need to pair again on that same live
process; the next model request still has no image until the next authorized
visual capture. At most four such children exist and each expires after ten
minutes from the last completed authorized tool call; discovery and text-only turns do not renew or suspend this deadline. The image reference is independently bounded to two minutes.
Ordinary MCP clients and non-stdio servers continue their existing lifecycles.

The child is exclusive to its session and registry/history/identity binding:
another session or operator configured for the same server is refused rather than sharing
the grant or evicting the owner. Non-retained and manual visual stdio children also reserve the server atomically. In KeelTerm's current session, click
**Release canvas** (释放画布) to close the lease immediately without a model
request, or explicitly call `browser_release` through the agent. A busy release
cancels the local turn. Cancellation, failure, configuration change, rewind,
identity takeover, delete, ACP detach, observed process exit and shutdown
also close the applicable child and discard its reference; a new process
requires a fresh browser share. GUI manual MCP operations do not attach to
an existing model-owned child. For HTTP servers, releasing the local reference
does not revoke a separately controlled remote server; use its own controls.

POSIX visual MCP processes have an isolated process group; Windows uses a
kill-on-close Job Object (assignment must succeed before admitting MCP
requests). KeelTerm closes the child's stdin and terminates the owned
group/job on release and transport EOF before reaping the leader, including
descendants with redirected output. A misbehaving descendant keeping the
MCP stdout open can delay EOF; explicit release, transport failure and idle
expiry still terminate the group. The Windows implementation is
cross-compiled, not verified on a Windows browser/device. Visual stdio initialization/discovery are bounded to 15 seconds and tool calls to 120 seconds, including blocked pipe writes; a timeout terminates the child/group. No failed/stale tools are automatically replayed. An authenticated
operator can always stop the session, release the canvas, or use the browser's
own revoke control. A snapshot already sent to the configured endpoint
cannot be withdrawn.
