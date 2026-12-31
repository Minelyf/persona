/* Pure ArkTS-strict wire type declarations matching ./Wire.ts (`persona-core-typegen`). */

export type Action =
  | { readonly kind: "open_chat"; readonly chat: string; readonly snapshot: ChatSnapshot }
  | { readonly kind: "close_chat"; readonly chat: string }
  | { readonly kind: "chat"; readonly chat: string; readonly event: ChatEvent }
  | { readonly kind: "wire_payload"; readonly chat: string; readonly payload: Payload }
  | { readonly kind: "continue_fill"; readonly chat: string }
  | { readonly kind: "hub_changed"; readonly chat: string }
  | { readonly kind: "ack"; readonly chat: string; readonly seq: number }
  | { readonly kind: "add_scope"; readonly id: string; readonly path: string }
  | { readonly kind: "remove_scope"; readonly id: string }
  | { readonly kind: "open_chat_stored"; readonly chat: string }
  | { readonly kind: "save_launch"; readonly scope: string; readonly snapshot: LaunchSnapshot }
  | { readonly kind: "restore_launch"; readonly scope: string }
  | { readonly kind: "tick"; readonly now_unix: number }
  | { readonly kind: "flush_storage" };

export type ChatEvent =
  | { readonly kind: "latest"; readonly batch: WireBatch }
  | { readonly kind: "pushed"; readonly batch: WireBatch }
  | { readonly kind: "after"; readonly batch: WireBatch }
  | { readonly kind: "reloaded"; readonly items_json: string; readonly history: string | null; readonly to_seq: number | null; readonly committed_to_seq: number | null; readonly has_more: boolean }
  | { readonly kind: "older"; readonly items_json: string; readonly has_more: boolean }
  | { readonly kind: "range"; readonly fold_id: string | null; readonly items_json: string; readonly more: boolean }
  | { readonly kind: "reconnected" }
  | { readonly kind: "load_older" }
  | { readonly kind: "open_fold"; readonly fold_id: string }
  | { readonly kind: "fill_failed" }
  | { readonly kind: "older_failed" }
  | { readonly kind: "range_failed"; readonly fold_id: string | null };

export interface ChatPatch {
  readonly version: number;
  readonly covered: number;
  readonly history: string | null;
  readonly has_more: boolean | null;
  readonly loaded_once: boolean;
  readonly verified: boolean;
  readonly acked: number | null;
  readonly ops: ListOp[];
}

export interface ChatSnapshot {
  readonly items_json: string;
  readonly history: string | null;
  readonly covered: number;
  readonly has_more: boolean | null;
  readonly loaded_once: boolean;
}

export interface Config {
}

export interface CoreConfig {
  readonly scopes: StorageScope[];
}

export type Effect =
  | { readonly kind: "fetch"; readonly chat: string; readonly request: Request }
  | { readonly kind: "rejected"; readonly reason: string };

export interface LaunchPatch {
  readonly version: number;
  readonly snapshot: LaunchSnapshot | null;
}

export interface LaunchSnapshot {
  readonly machines_json: string;
  readonly sessions_json: string;
  readonly interactions_json: string;
  readonly assistant_json: string | null;
  readonly managers_json: string | null;
  readonly default_manager: string | null;
  readonly picked_json: string | null;
  readonly picked_manager: string | null;
  readonly saved_at_unix: number;
}

export type ListOp =
  | { readonly kind: "remove"; readonly index: number }
  | { readonly kind: "insert"; readonly index: number; readonly id: string; readonly json: string }
  | { readonly kind: "update"; readonly index: number; readonly id: string; readonly json: string };

export type Payload =
  | { readonly kind: "latest"; readonly body: string }
  | { readonly kind: "newer"; readonly body: string }
  | { readonly kind: "reloaded"; readonly body: string }
  | { readonly kind: "older"; readonly body: string }
  | { readonly kind: "range"; readonly fold_id: string | null; readonly body: string }
  | { readonly kind: "frame"; readonly body: string };

export type Request =
  | { readonly kind: "fetch_after"; readonly after_seq: number }
  | { readonly kind: "fetch_latest"; readonly fold_work: boolean }
  | { readonly kind: "subscribe"; readonly since_seq: number | null; readonly fold_work: boolean }
  | { readonly kind: "fetch_older"; readonly before_seq: number; readonly fold_work: boolean }
  | { readonly kind: "fetch_range"; readonly fold_id: string | null; readonly from_seq: number; readonly through_seq: number };

export interface StorageScope {
  readonly id: string;
  readonly path: string;
}

export type SyncCommand =
  | { readonly kind: "start"; readonly features: string }
  | { readonly kind: "step"; readonly now: number; readonly input: SyncInput; readonly inspect: boolean };

export interface SyncConfig {
  readonly hub: number;
  readonly credential: number;
}

export interface SyncCursor {
  readonly stream: string;
  readonly seq: number;
}

export interface SyncDrop {
  readonly origin: number;
  readonly since: number;
  readonly restart: boolean;
  readonly fast_tries: number;
  readonly tries: number;
  readonly grace_over: boolean;
}

export type SyncEffect =
  | { readonly kind: "open_socket"; readonly generation: number; readonly config: SyncConfig; readonly query: string[][] }
  | { readonly kind: "close_socket"; readonly generation: number; readonly code: number }
  | { readonly kind: "send_ws"; readonly generation: number; readonly message: SyncMessage }
  | { readonly kind: "did_connect"; readonly generation: number; readonly refetch: boolean }
  | { readonly kind: "ping"; readonly generation: number }
  | { readonly kind: "schedule"; readonly timer: SyncTimer }
  | { readonly kind: "cancel_timer"; readonly timer: SyncTimer }
  | { readonly kind: "show_phase"; readonly phase: SyncPhase };

export type SyncFrameKind =
  | { readonly kind: "hello" }
  | { readonly kind: "broadcast" }
  | { readonly kind: "restarting" }
  | { readonly kind: "private_extension" };

export interface SyncFrameMeta {
  readonly kind: SyncFrameKind;
  readonly stream: string | null;
  readonly seq: number | null;
  readonly resumed: boolean;
}

export type SyncInput =
  | { readonly kind: "connect"; readonly config: SyncConfig }
  | { readonly kind: "renew_credential"; readonly old: number; readonly new: number }
  | { readonly kind: "foreground" }
  | { readonly kind: "background" }
  | { readonly kind: "wake_push" }
  | { readonly kind: "ensure_connected" }
  | { readonly kind: "reconnect_now" }
  | { readonly kind: "network_path"; readonly up: boolean }
  | { readonly kind: "frame"; readonly generation: number; readonly meta: SyncFrameMeta }
  | { readonly kind: "socket_health"; readonly generation: number; readonly stalled: boolean }
  | { readonly kind: "socket_failed"; readonly generation: number; readonly close_code: number | null; readonly http_status: number | null; readonly closed_quiet: boolean; readonly jitter: number }
  | { readonly kind: "tick"; readonly timer: SyncTimer };

export type SyncMessage =
  | { readonly kind: "client_hello" };

export type SyncPhase =
  | { readonly kind: "online" }
  | { readonly kind: "waiting" }
  | { readonly kind: "connecting" }
  | { readonly kind: "rejected" };

export interface SyncReply {
  readonly state: SyncState | null;
  readonly actions: SyncEffect[];
}

export type SyncSocket =
  | { readonly kind: "idle" }
  | { readonly kind: "connecting" }
  | { readonly kind: "connected" }
  | { readonly kind: "failed" };

export interface SyncState {
  readonly config: SyncConfig | null;
  readonly socket: SyncSocket;
  readonly generation: number;
  readonly cursor: SyncCursor | null;
  readonly resumed: boolean;
  readonly stalled: boolean;
  readonly rejected: boolean;
  readonly restart_notice: boolean;
  readonly backoff_ms: number;
  readonly drop: SyncDrop | null;
  readonly background: boolean;
  readonly suspended: boolean;
  readonly network_up: boolean;
  readonly shown: SyncPhase;
  readonly timer_serial: number;
  readonly timers: SyncTimer[];
}

export interface SyncTimer {
  readonly kind: SyncTimerKind;
  readonly id: number;
  readonly at: number;
}

export type SyncTimerKind =
  | { readonly kind: "reconnect" }
  | { readonly kind: "grace" }
  | { readonly kind: "phase" }
  | { readonly kind: "suspend" };

export interface WireBatch {
  readonly items_json: string;
  readonly history: string | null;
  readonly from_seq: number | null;
  readonly to_seq: number | null;
  readonly committed_to_seq: number | null;
  readonly backlog: boolean;
  readonly has_more: boolean | null;
  readonly more_after: boolean;
}
