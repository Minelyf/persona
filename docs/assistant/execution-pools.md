# Execution pools

An **execution pool** bundles member computers, one or more ordered `ExecutionSpec` candidates (`runtime`, `channel`,
`model`, `effort`, optional `launcher` alias, `speed`, and `permission_mode`), and an optional concurrency cap behind
one stable pool ID. It builds directly on [Execution spec](execution-spec.md) (`proto.ExecutionSpec`, managed
channels, and `execDecl.judge`).

Server code: `server/internal/proto/execpool.go` (contract), `server/internal/assistant/execution_pools.go` (storage,
ledger, and lazy legacy auto-migration), `execution_pools_resolve.go` (cross-machine resolver, sticky affinity, and
`task_plan` hook), `execution_pools_routes.go` (HTTP routes).

## Kinds and membership

- `kind: "node"` (default): stateful execution pool running Agent sessions on computers.
  - `member_mode: "auto_matching"` (default when `machines` is empty): dynamically includes every known computer that
    can run at least one non-blocked candidate of the pool.
  - `member_mode: "explicit"`: restricts scheduling to `machines` in declared order.
- `kind: "api"`: stateless direct-API inference pool without machine session affinity.

## Lazy legacy auto-migration

Existing Persona installations adopt execution pools automatically without destructive database migrations or seed
rows (preserving the empty-table invariant for `db.CopyTables`):

- **Active `model_profiles` tiers** are lazily synthesized on read as `kind: "node"`, `member_mode: "auto_matching"`,
  `source: "legacy_tier"` pools (`legacy_ref: "tier:<name>"`), keeping their candidates, aliases, and descriptions.
- **Configured direct-API `model_config.*` purposes** (`kb`, `inbox.triage`, `agent.delegate`, `translate`) are lazily
  synthesized as `kind: "api"`, `source: "legacy_purpose"` pools (`legacy_ref: "purpose:<id>"`).
- **Materialize-on-Write**: saving a pool with `PUT /api/v1/execution/pools/{id}` stores it in `execution.pools` with
  `materialized: true` while preserving `legacy_ref` and never mutating `model_profiles` or `model_config.*`. Older
  clients reading or editing legacy model profiles and purposes continue working unchanged. Deleting a materialized
  pool that had a `legacy_ref` cleanly reverts to the live synthesized legacy view.
- **Undoable ledger**: every save, delete, or rollback records a rollback point (up to 10) in `execution.pools.ledger`
  and never stops running sessions.

## Resolution and sticky affinity

`POST /api/v1/execution/pools/resolve` evaluates `(machine, candidate)` pairs across eligible machines using
`execDecl.resolve` and `candidateHeadroomAt`, ranking viable (non-blocked) options deterministically:

1. Online computers ahead of offline ones.
2. Healthy or unknown quota headroom ahead of known exhausted (`H <= 0`) candidates.
3. `sticky_machine` hit when online, allowed, non-blocked, and not quota-exhausted (for retries and continuations).
4. Combination verdict quality (`allowed` before `notice`, native before bridged).
5. Declared candidate order, then higher known headroom, then machine ID.

A candidate that names a `launcher` starts under that launcher and no other: the runtime and channel it leaves out
are the launcher's, and one it names must be the launcher's own. A save refuses a candidate that disagrees with its
launcher, and a launcher that no longer exists, or no longer agrees, blocks the candidate (the pool's next one is
tried). A project route that names a zone
or computers holds while nothing is there: the project then resolves to no computer, never to the rest of the pool.

`PlanTask.Pool` (`task_plan`) and `agent_start.pool` optionally name a pool ID or alias. When set, Persona resolves
the target computer and launch defaults from the pool, while explicit `launcher`, `model`, `effort`, `speed`, and
`permission` on the task still win. A `machine` the task names is where it runs: the pool chooses what runs there and
refuses a computer that is not one of its own; without one, the previous todo's machine (`continues`) is the
`sticky_machine` preference. A pool's task stays on the computer the pool chose (`machine_policy` is `fixed`): the load
and health detours choose among every computer, so a full computer queues the task instead. A candidate's
`permission_mode` becomes the mode the start asks for, the one the plan card shows; a continuation does not replace
it with its predecessor's. `agent_start` follows the same rules: the pool sees the start's directory (a project route
matches it) and the start stays on the pool's computer when its launcher fails the health check there. Pools with
`max_concurrent_tasks > 0` also enforce their concurrency cap through the admission gate (`withPoolLimit`), queueing
saturated plan tasks until a slot frees up. Tasks that omit `pool` behave unchanged.

## Default pool slots

Three top-level slots simplify day-to-day selection (`GET /api/v1/execution/pools` -> `default_slots`, updated via
`PUT /api/v1/execution/pools/slots`):

- `chat` (node pool) stands in front of `model_config.assistant`.
- `background` (API or node pool) stands in front of `model_config.kb`, `inbox.triage`, `agent.delegate`, and
  `translate`.
- `agent` (node pool) stands in front of `model_config.agent.new`.

The `model_config.*` records, not the slots, decide what runs, so a slot that changes writes its pool's first
candidate into its purposes. The update is partial: the body names only the slots to change (`{"agent":"review"}`),
a slot left out keeps its value, and `""` clears one. A slot named with the pool it already shows (`GET` infers one
for a slot nobody set) is kept without touching its purposes, so a client that sends back what it was shown overwrites
nothing the owner configured. Each record keeps what the purpose has of its own (its permission mode, the main chat's
Claude profile) and takes the pool's provider, model and effort, on a provider the hub can call (an API pool's channel
becomes a direct API or Messages launcher it keeps, never one only another protocol's runtime speaks to; a candidate
that names a launcher is written as that launcher or not at all). It is validated as
`PATCH /api/v1/model-config/purposes/{id}` validates it, a purpose the hub calls itself must end up callable, and the
slots and the records are written together or not at all. A purpose that cannot run on the pool refuses the change.

Editing a pool afterwards does not rewrite the purposes of a slot that names it: choose the slot again (another pool,
then back) to apply the pool's new first candidate.

## Network device topology and extensions

- **Device Topology (`GET / PUT /api/v1/execution/topology`)** models pure infrastructure: network zones/groups
  (`zones`, e.g., `corp-lan`, `personal-mac`) and their member physical machines (which each expose machine-local L1
  runtimes and native logins).
- **Per-machine directory resolution & `POST /api/v1/sessions` routing**:
  - `POST /api/v1/execution/pools/resolve` accepts optional `allowed_machines` and `machine_dirs` (`map[machine]dir`)
    so callers and workspace extensions can resolve the selected machine's local working directory (`resolved_cwd`)
    without Core storing project or board concepts.
  - `POST /api/v1/sessions` natively accepts `pool` (allowing `machine_id` to be omitted), `allowed_machines`,
    `machine_dirs`, `sticky_machine`, and optional initial `parent` and `links[]`. The pool is the request's
    manager's (the one it names, an extension's own, else the default). Core resolves the target machine, launcher,
    model, effort, speed, permission mode, and `cwd` before launching on the node; `machine_id` is a hard constraint
    and `sticky_machine` a preference.
  - `parent` and `links[]` only add links, each under an id the manager mints, so a start never replaces a link.
    They take the role the graph's own writes take (a full device or an extension) and are kept together or not at
    all. The session runs either way: when they could not be kept, the answer carries `links_error` and the caller
    attaches them again through `/api/v1/entities/links`.
- **Peer Entity Graph (`GET/PUT/DELETE /api/v1/entities/resources` and `/api/v1/entities/links`)**:
  - Live `session:<machine>/<session>` nodes, peer `resource:<id>` nodes (`pr`, `issue`, `doc`, `branch`, `commit`,
    `link`, `note`), and extension-owned `ext:<namespace>/<id>` nodes are equal-class peers linked freely via typed
    edges (`parent`, `produced`, `references`, `fixes`, `continues`, `relates`) with cycle protection on `parent`.
  - Feature flags `execution_pools` and `entity_links` announce both capabilities, and extension tokens with
    `assistant.start_defaults` / `machines.read` / `agents.read` / `agents.control` scopes can read pools, resolve
    targets, and manage peer links.
  - The graph names sessions by id and carries notes about them, so its reads follow the session lists' rule
    (`docs/extensions/extensions.md`, "Never shown to extensions"): a token that is not a full device's is not shown a
    link with an end in a session hidden from it (a conversation by its own categories, another session by its
    space, one its computer does not list always), nor, in either list, a resource only such links name. Resources and links carry no owner: any token that may write the graph may replace or delete
    any of them.
- On managed gateway channels, per-model `edges` restrict which runtimes may execute a given model even when a pool
  route leaves `runtime` empty for late per-machine selection.

## Routes

| Route | Purpose |
| --- | --- |
| `GET /api/v1/execution/pools` | All effective pools (materialized and lazily synthesized) with readiness, active tasks, slots, default slots, and rollback points |
| `GET /api/v1/execution/pools/{id}` | One pool by ID or alias |
| `PUT /api/v1/execution/pools/slots` | Set the default pool slots the body names (`chat`, `background`, `agent`; full role) and put each changed slot's `model_config.*` purposes on its pool |
| `PUT /api/v1/execution/pools/{id}` | Create, update, or materialize a pool (full role, optional `revision` check returning 409 on conflict); `slots`, `rollback` and `resolve` are no pool's ID |
| `DELETE /api/v1/execution/pools/{id}?revision=` | Delete a materialized pool (full role, 409 on stale revision) |
| `POST /api/v1/execution/pools/rollback` | Restore a rollback point (`{revision?}`, newest if omitted; full role) |
| `POST /api/v1/execution/pools/resolve` | Resolve a pool request (`pool`, `project?`, `sticky_machine?`, `allowed_machines?`, `machine_dirs?`, `spec_override?`) with `resolved_cwd` and diagnostics |
| `GET /api/v1/execution/topology` | Read network topology zones and legacy project routes |
| `PUT /api/v1/execution/topology` | Update network topology zones (full role, 409 on stale revision) |
| `GET /api/v1/entities/resources` | List peer resource entities (`?kind=`, `?uri=`, `?q=`) |
| `PUT / DELETE /api/v1/entities/resources/{id}` | Upsert or delete a peer resource entity (deleting removes dangling links); `status` is empty or one of `open`, `draft`, `merged`, `closed`, `done`, anything else is a 400 |
| `GET /api/v1/entities/links` | Query peer entity links (`?node=`, `?from=`, `?to=`, `?relation=`) with referenced resources inline |
| `PUT / DELETE /api/v1/entities/links/{id}` | Create, update, or delete a typed link between any two peer entities (`parent` enforces acyclicity) |
