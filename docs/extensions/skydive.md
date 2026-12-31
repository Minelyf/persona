# Skydive real-time co-pilot

Skydive is the optional real-time co-pilot layer over the unified Computer Use base. It adds screen-frame input,
typed function calling and tool results, voice barge-in and physical-input preemption, and an explicit
Co-pilot / Autopilot / Emergency Stop state machine to the voice extension, the hub control plane and the
clients. It is opt-in and hidden by default.

## Module isolation and control channel

The voice module (`server/internal/modules/voice`) never imports `server/internal/modules/computer-use`. Control
tools go through the hub HTTP API and the extension manager's thin seam into the existing `ControlBatch` channel:

1. The model calls `skydive_control` with a typed `ControlBatch` and its `approval_revision`, `lease_epoch` and
   `tree_revision`.
2. The voice extension validates the batch locally and posts it to
   `POST /api/v1/machines/{mid}/skydive/batch` (extension scope `agents.control`).
3. The extension manager (`server/internal/extmgr/skydive`) checks the state machine bindings, the node capability
   bits and the protected-app policy, then calls the existing `computer.call` `batch` path on the `persona_native`
   backend.
4. The node's native control kernel re-checks the lease epoch, approval revision, tree revision, protected apps and
   HID arbiter before every step.

The channel preserves these boundaries fail-closed:

- **Bindings**: a batch whose `lease_epoch` or `approval_revision` does not match the active lease is refused with
  `stale_lease_epoch` or `stale_approval_revision`; nothing is retried or replayed.
- **Protected apps**: a batch naming a protected or vault app is refused with `protected_app` on both the voice and
  hub sides; there is no fallback to another backend.
- **Secrets**: `ControlBatch` requests carry no secret material. Any `op://`, `secret://` or `onepassword:` marker
  in batch text is refused with `secret_plaintext_refused`; secret fills stay on the existing zero-plaintext fill
  ticket path.

## Model-neutral wire interfaces

The voice module defines optional interfaces alongside `quietContextWire`, `heardWire` and `typedWire`:

- `VideoInputWire`: adaptive screen-frame input. `VideoInput` enforces size, dimension, format and rate caps and
  uses a bounded drop-oldest queue; backpressure steps the adaptive frame rate down toward its floor and a quiet
  interval steps it back up.
- `FunctionCallingWire` / `ToolResultWire`: strongly typed function calls and results. `evToolCall` also carries
  the typed `FunctionCall` form.
- `InterruptionWire`: voice barge-in, physical HID `human_preempted` and Emergency Stop cancellation frames.
- `ModeWire`: `skydive.Mode` is a named string type with the closed set `copilot`, `autopilot` and
  `emergency_stop`; no wire field uses a bare `string` enum.

Provider adapters are added in the agreed order:

1. **OpenAI Realtime GA** (`realtimeWire`): full frame codec for screen images, function calls and tool results,
   interruption cancellation and mode updates.
2. **Volcengine Seed Realtime** (`volcWire`): explicit capability negotiation in `session.create` only when the
   call opts in, so ordinary audio sessions keep their exact frame shape.
3. **Gemini Live** (`geminiLiveWire`): incremental adapter hook with capability bits; it is not a selectable
   dialect yet.
4. **Fake wire** (`fakeWire`): end-to-end tests exercise the full loop without a provider.

## State machine

The shared state machine lives in `server/internal/skydive` and is safe for concurrent use:

- **Co-pilot** (`running`): assistive mode; the model may propose batches, but no batch executes outside
  Autopilot. The owner stays in the loop.
- **Autopilot** (`running`): requires an active, unrevoked lease; control batches execute and instructions may be
  queued while running. Lease epochs increase monotonically.
- **Emergency Stop** (`stopped`): latches fail-closed. It immediately revokes the active lease, cancels every
  in-flight control call and batch, drops queued instructions and interrupts the model turn. Only an explicit
  owner reset leaves the stopped state.
- **Human preemption**: when the native HID arbiter reports `human_preempted`, Autopilot downgrades immediately to
  paused Co-pilot, the active lease is revoked, in-flight work is cancelled within the 50 ms path and queued
  instructions are dropped with zero replay.
- **Owner reset**: `POST /api/v1/skydive/reset` is full-credentials only (an extension token cannot call it). It
  clears the human preemption and Emergency Stop latches back to running Co-pilot, never straight to Autopilot,
  increments the state generation and raises the lease floor so old batch bindings cannot replay. Entering
  Autopilot again still requires a fresh lease with a newer epoch.

The hub control plane exposes `GET /api/v1/skydive/state`, `POST /api/v1/skydive/mode`,
`POST /api/v1/skydive/emergency-stop` and the owner-only `POST /api/v1/skydive/reset`; the voice extension mirrors
the state locally so Emergency Stop and human preemption cancel in-flight work and interrupt the upstream model
turn at once. Machine identifiers are validated (1-128 characters of letters, digits, dot, underscore, colon, at
or dash), and reading the state of an unknown machine returns the safe default without creating a controller entry.

## Capability negotiation and rolling upgrades

- `nodeproto.PersonaSkydiveV1` (`persona_skydive_v1`) is optional, additive and never required. It is not in the
  default `Announced` list; a node announces it only when explicitly enabled (`PERSONA_SKYDIVE=1`).
- An old node omits the capability and keeps the existing `cua`/`lcu` path. An old hub ignores the capability and
  the new routes. The node protocol stays version 2 with minimum 1.
- Skydive UI is hidden by default on Web and Desktop. The Web entry requires both an explicit local opt-in
  (`persona.skydive.optin = "1"`) and a hub-reported `available` capability. The Desktop overlay is off until
  explicitly enabled.

## Web and Desktop entry points

- **Web** (`web/src/views/machines/SkydiveSection.tsx`): default-hidden co-pilot entry, mode status and Emergency
  Stop control rendered in the machine page's computer section. It disables Autopilot when no active lease and
  approval revision exist, shows request errors instead of swallowing them, never shows Stopped optimistically on a
  failed Emergency Stop (it keeps the retry entry and polls the hub's real state), and offers an explicit Owner
  Reset while paused or stopped. Visible strings ship in `en`, `zh-Hans` and `ja`.
- **Desktop** (`desktop/src/skydive-overlay.ts`, instantiated by `desktop/src/main.ts`): transparent,
  always-on-top `BrowserWindow` configured with `transparent: true`, `alwaysOnTop: true` and
  `setIgnoreMouseEvents(true, { forward: true })`. The overlay is off until the owner opts in through the local
  `skydive` preference, and shows only while the foreground Hub page reports an active, available state. Only the
  Emergency Stop action region accepts clicks; overlay IPC accepts only its own window's live main frame and valid
  payloads, and page IPC accepts only the foreground Hub main frame with plain-object validation. The overlay hides
  and cleans up on did-navigate, render-process-gone, window close, quit and sign-out. Overlay words ship in `en`,
  `zh-Hans` and `ja`.

## Security checklist

- Voice never imports the computer-use module and never receives or logs secret plaintext.
- Every batch is statically validated and bound to the active lease epoch and approval revision.
- Protected apps and vault apps fail closed at the voice, hub and node boundaries.
- Emergency Stop and human preemption cancel in-flight work synchronously and never replay dropped instructions.
- Owner reset requires full credentials, returns to Co-pilot only, increments the generation and requires a fresh
  lease before Autopilot can resume.
- The overlay is click-through by default and exposes only mode state and the Emergency Stop action.
