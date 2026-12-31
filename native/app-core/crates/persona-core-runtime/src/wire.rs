//! What crosses the boundary between the core and a client, encoded with bincode. The clients' codecs are generated
//! from these types by persona-core-typegen; change them and regenerate.

use serde::{Deserialize, Serialize};

pub use persona_core::Item;
pub use persona_core::continuity::Request;
pub use persona_core::sync::{self, State as SyncState, SyncEffect, SyncInput};

/// One hub group per runtime. Start once; close the runtime to discard it. `now` is a
/// nondecreasing millisecond offset supplied by the host. Inspection is opt-in, not a per-frame cost.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub enum SyncCommand {
    Start { features: String },
    Step { now: u64, input: SyncInput, inspect: bool },
}

/// Start returns the fresh state and no actions. A step always returns its ordered actions, even
/// when empty; only an inspected step includes the full post-step state (including pending tickets).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct SyncReply<S = SyncState> {
    pub state: Option<S>,
    pub actions: Vec<SyncEffect>,
}

/// The original zero-byte config. Existing hosts start with no disk access.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct Config {}

/// Optional creation-time alternative to `Config` followed by `AddScope` actions.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct CoreConfig {
    pub scopes: Vec<StorageScope>,
}

impl CoreConfig {
    pub fn from_bytes(bytes: &[u8]) -> Result<Self, String> {
        if bytes.is_empty() {
            Ok(Self::default())
        } else {
            decode(bytes)
        }
    }
}

/// `path` is the complete sandbox cache directory for this opaque ID, not a path derived from the ID.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct StorageScope {
    pub id: String,
    pub path: String,
}

/// Host-owned JSON. In particular, the sessions array keeps the host's native envelopes intact.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct LaunchSnapshot {
    pub machines_json: String,
    pub sessions_json: String,
    pub interactions_json: String,
    pub assistant_json: Option<String>,
    pub managers_json: Option<String>,
    pub default_manager: Option<String>,
    pub picked_json: Option<String>,
    pub picked_manager: Option<String>,
    pub saved_at_unix: i64,
}

/// Drained separately from chat patches. A nonzero version with no snapshot is a completed cache miss.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct LaunchPatch {
    pub version: u64,
    pub snapshot: Option<LaunchSnapshot>,
}

/// Into the core, through `dispatch`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub enum Action {
    /// Starts a chat from what the client had cached.
    OpenChat {
        chat: String,
        snapshot: ChatSnapshot,
    },
    CloseChat {
        chat: String,
    },
    Chat {
        chat: String,
        event: ChatEvent,
    },
    /// A hub payload as the transport received it: an HTTP page or a WebSocket frame, decoded once, in the core
    /// (docs/plans/plan-rust-core.md, decision 2). `chat` routes it to the open chat; a `Payload::Frame` also
    /// carries its own `machine_id` and `session_id`, checked against it.
    WirePayload {
        chat: String,
        payload: Payload,
    },
    /// Continue a chat's immediate fill, without waiting on a timer.
    ContinueFill {
        chat: String,
    },
    /// The hub signalled that this chat changed (a rev move or a wake), so settle as if a gap were found, as
    /// iOS's `settle(.fill)` does.
    HubChanged {
        chat: String,
    },
    /// A sequence number the host can attach to an action, echoed in the next patch so an applied no-op is
    /// distinguishable from one still pending (#7448).
    Ack {
        chat: String,
        seq: u64,
    },
    // Append only: the discriminants of existing actions are part of the bincode contract.
    AddScope {
        id: String,
        path: String,
    },
    RemoveScope {
        id: String,
    },
    /// `scope|machine/session`, or `machine/session` for the empty scope ID.
    OpenChatStored {
        chat: String,
    },
    SaveLaunch {
        scope: String,
        snapshot: LaunchSnapshot,
    },
    RestoreLaunch {
        scope: String,
    },
    Tick {
        now_unix: i64,
    },
    FlushStorage,
}

/// A chat's cached state. `items_json` is a JSON array of the hub's items.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ChatSnapshot {
    pub items_json: String,
    pub history: Option<String>,
    pub covered: i64,
    pub has_more: Option<bool>,
    pub loaded_once: bool,
}

/// A batch of items as a response or a push carries it. `items_json` is a JSON array of the hub's items.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct WireBatch {
    pub items_json: String,
    pub history: Option<String>,
    pub from_seq: Option<i64>,
    pub to_seq: Option<i64>,
    pub committed_to_seq: Option<i64>,
    pub backlog: bool,
    pub has_more: Option<bool>,
    pub more_after: bool,
}

/// A hub payload exactly as the transport received it, routed by the client the way `Action::Chat` is routed: the
/// variant says which request it answers (or that it is a pushed frame), so the core never guesses from the body's
/// shape. Decoded once, in the core, on the worker (`persona_core::transport`); `dispatch` only queues the bytes.
/// `body` is the response body or frame as received, a JSON document. As with `WireBatch.items_json`, it is a string
/// because the protocol's payloads are UTF-8 JSON, which keeps the boundary free of a byte-buffer type.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub enum Payload {
    /// The first page a chat is opened with, not an answer to `Request::FetchLatest` (`Session::received`).
    Latest { body: String },
    /// An answer to `Request::FetchAfter` (`Session::after`).
    Newer { body: String },
    /// An answer to `Request::FetchLatest` (`Session::reload`).
    Reloaded { body: String },
    /// An answer to `Request::FetchOlder` (`Session::older`).
    Older { body: String },
    /// An answer to `Request::FetchRange` (`Session::range`). `fold_id` names which opening it answers; `None`
    /// answers the single opening, as the older callers meant.
    Range {
        #[serde(default)]
        fold_id: Option<String>,
        body: String,
    },
    /// A WebSocket frame. A frame of another type is ignored, and one the decoder refuses is dropped, as iOS's
    /// `ServerEvent.decode` returns nil for it; neither is an error.
    Frame { body: String },
}

/// What happened to one chat.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub enum ChatEvent {
    /// The latest page (always a backlog).
    Latest {
        batch: WireBatch,
    },
    /// A WebSocket push or a subscription's catch-up.
    Pushed {
        batch: WireBatch,
    },
    /// A catch-up page the core asked for (`Request::FetchAfter`).
    After {
        batch: WireBatch,
    },
    /// The latest page fetched instead of filling (`Request::FetchLatest`).
    Reloaded {
        items_json: String,
        history: Option<String>,
        to_seq: Option<i64>,
        committed_to_seq: Option<i64>,
        has_more: bool,
    },
    /// An older page (`Request::FetchOlder`).
    Older {
        items_json: String,
        has_more: bool,
    },
    /// A page of an opened fold (`Request::FetchRange`). `fold_id` names which opening it answers; `None` keeps
    /// the older single-fold meaning, which answers whichever fold is opening.
    Range {
        #[serde(default)]
        fold_id: Option<String>,
        items_json: String,
        more: bool,
    },
    Reconnected,
    LoadOlder,
    OpenFold {
        fold_id: String,
    },
    /// A catch-up or reload failed or was cancelled.
    FillFailed,
    /// An older page failed or was cancelled.
    OlderFailed,
    /// A fold's page failed or was cancelled.
    RangeFailed {
        #[serde(default)]
        fold_id: Option<String>,
    },
}

/// Out of the core, through the client's `run` callback.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub enum Effect {
    /// A request for the client to send.
    Fetch { chat: String, request: Request },
    /// An action the core could not use. A bug in the client or the core; never shown to the user as is.
    Rejected { reason: String },
}

/// What changed in one chat since the last `drain`, built by the worker.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ChatPatch {
    /// Grows with every change; the same version means nothing changed.
    pub version: u64,
    pub covered: i64,
    pub history: Option<String>,
    pub has_more: Option<bool>,
    pub loaded_once: bool,
    /// Whether the chat's items are known complete: the last batch left no gap, and it was a backlog or the chat
    /// was already verified. The core owns this rule so no client re-derives it from the reducer (#7448).
    #[serde(default)]
    pub verified: bool,
    /// The highest `Action::Ack` sequence number applied so far, or `None` before any. A host can use it to tell an
    /// applied no-op from a pending action.
    #[serde(default)]
    pub acked: Option<u64>,
    /// Applied in order to the list the client already has.
    pub ops: Vec<ListOp>,
}

/// One change to a chat's list, keyed so lists keep their identities.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub enum ListOp {
    Remove {
        index: u32,
    },
    /// `json` is the hub's item exactly as received.
    Insert {
        index: u32,
        id: String,
        json: String,
    },
    /// A repeated id has a new full item, as in iOS's `ChatStore.merge`.
    Update {
        index: u32,
        id: String,
        json: String,
    },
}

pub fn encode<T: Serialize>(value: &T) -> Vec<u8> {
    bincode::serialize(value).expect("wire types always encode")
}

/// Decodes bytes from a client. Lengths inside cannot claim more than the bytes given, so a malformed message
/// cannot make the core allocate beyond its size.
pub fn decode<'a, T: Deserialize<'a>>(bytes: &'a [u8]) -> Result<T, String> {
    use bincode::Options;
    bincode::DefaultOptions::new()
        .with_fixint_encoding()
        .with_limit(bytes.len() as u64)
        .deserialize(bytes)
        .map_err(|e| e.to_string())
}
