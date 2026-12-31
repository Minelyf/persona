//! The real queue, reducer and files. No timers, sleeps, private data or generated expected snapshots.

use std::fs;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{Arc, Barrier, Mutex};
use std::time::Duration;

use persona_core::cache_format::{self, Kind};
use persona_core_runtime::wire::{
    self, Action, ChatEvent, ChatPatch, ChatSnapshot, Config, CoreConfig, Effect, LaunchPatch, LaunchSnapshot, ListOp,
    Payload, Request, StorageScope, WireBatch,
};
use persona_core_runtime::{Host, Runtime};
use serde_json::Value;

const CHAT: &str = "machine/session";
const CHAT_FILE: &str = "chats/machine__session.bin";
const LAUNCH: &str = "snapshot.bin";
const RAW: &str = r#"{ "id":"first", "id":false, "seq":1,"seq":9, "role":"user","kind":"text", "text":"a b" }"#;

struct Sandbox(PathBuf);

impl Sandbox {
    fn new() -> Self {
        static NEXT: AtomicUsize = AtomicUsize::new(0);
        let root = std::env::temp_dir().join(format!(
            "persona-store-{}-{}",
            std::process::id(),
            NEXT.fetch_add(1, Ordering::Relaxed)
        ));
        fs::create_dir(&root).unwrap();
        Self(root)
    }

    fn path(&self, name: &str) -> PathBuf {
        self.0.join(name)
    }

    fn runtime(&self) -> Runtime {
        let config = CoreConfig {
            scopes: vec![StorageScope {
                id: String::new(),
                path: self.0.to_str().unwrap().into(),
            }],
        };
        Runtime::with_config(Arc::new(Recorder::default()), config)
    }
}

impl Drop for Sandbox {
    fn drop(&mut self) {
        fs::remove_dir_all(&self.0).unwrap();
    }
}

#[derive(Default)]
struct Recorder {
    events: Mutex<Vec<Result<u64, Effect>>>,
}

impl Host for Recorder {
    fn changed(&self, version: u64) {
        self.events.lock().unwrap().push(Ok(version));
    }
    fn run(&self, bytes: &[u8]) {
        self.events.lock().unwrap().push(Err(wire::decode(bytes).unwrap()));
    }
}

fn send(rt: &Runtime, action: Action) {
    assert!(rt.dispatch_owned(wire::encode(&action)));
}

fn settle(rt: &Runtime) {
    assert!(rt.flush(Duration::from_secs(10)));
}

fn add(rt: &Runtime, id: &str, path: &Path) {
    send(
        rt,
        Action::AddScope {
            id: id.into(),
            path: path.to_str().unwrap().into(),
        },
    );
}

fn launch(text: &str) -> LaunchSnapshot {
    LaunchSnapshot {
        machines_json: "[{}]".into(),
        sessions_json: format!(r#"[ {{"session":{{"id":"{text}","id":2}}}} ]"#),
        interactions_json: "[]".into(),
        assistant_json: Some("{}".into()),
        managers_json: Some("[]".into()),
        default_manager: Some("a".into()),
        picked_json: Some(" null ".into()),
        picked_manager: None,
        saved_at_unix: 100,
    }
}

fn save(rt: &Runtime, scope: &str, text: &str) {
    send(
        rt,
        Action::SaveLaunch {
            scope: scope.into(),
            snapshot: launch(text),
        },
    );
}

fn tick(rt: &Runtime, now_unix: i64) {
    send(rt, Action::Tick { now_unix });
    settle(rt);
}

fn flush(rt: &Runtime) {
    send(rt, Action::FlushStorage);
    settle(rt);
}

fn restore(rt: &Runtime, scope: &str) -> Option<LaunchSnapshot> {
    send(rt, Action::RestoreLaunch { scope: scope.into() });
    settle(rt);
    let patch: LaunchPatch = wire::decode(&rt.drain_launch(scope)).unwrap();
    assert_ne!(patch.version, 0);
    assert_eq!(
        wire::decode::<LaunchPatch>(&rt.drain_launch(scope)).unwrap(),
        LaunchPatch::default()
    );
    patch.snapshot
}

fn open(rt: &Runtime, chat: &str) -> ChatPatch {
    send(rt, Action::OpenChatStored { chat: chat.into() });
    settle(rt);
    let patch: ChatPatch = wire::decode(&rt.drain(chat)).unwrap();
    assert_ne!(patch.version, 0);
    assert!(!patch.verified);
    patch
}

fn close(rt: &Runtime, chat: &str) {
    send(rt, Action::CloseChat { chat: chat.into() });
}

fn latest(rt: &Runtime, chat: &str, json: &str, to: i64, committed: Option<i64>) {
    send(
        rt,
        Action::Chat {
            chat: chat.into(),
            event: ChatEvent::Latest {
                batch: WireBatch {
                    items_json: json.into(),
                    history: Some("history".into()),
                    has_more: Some(false),
                    to_seq: Some(to),
                    committed_to_seq: committed,
                    ..Default::default()
                },
            },
        },
    );
}

fn seed(rt: &Runtime, chat: &str) {
    open(rt, chat);
    latest(rt, chat, &format!("[{RAW}]"), 1, None);
    close(rt, chat);
    settle(rt);
}

fn envelope(kind: Kind, payload: &[u8]) -> Vec<u8> {
    [cache_format::encode_header(kind, payload).as_slice(), payload].concat()
}

#[test]
fn private_cards_and_tool_views_are_live_but_never_written_to_disk() {
    let dir = Sandbox::new();
    let rt = dir.runtime();
    for raw in [
        r#"{"id":"a","seq":1,"kind":"tool_result","tool_views":[{"sections":[{"no_cache":true}]}]}"#,
        r#"{"id":"a","seq":1,"kind":"tool_result","tool_views":[],"tool_views":[{"no_cache":true,"no_cache":false}]}"#,
        r#"{"id":"a","seq":1,"kind":"fold","fold":{"through_seq":1,"tool_views":[{"view":{"copy":{"sensitive":true}}}]}}"#,
        r#"{"id":"a","seq":1,"kind":"text","role":"assistant","text":"```persona-view\n{\"no_cache\":true}\n```"}"#,
        r#"{"id":"a","seq":1,"kind":"text","role":"assistant","text":"~~~Persona-Card\n{"}"#,
    ] {
        open(&rt, CHAT);
        latest(&rt, CHAT, &format!("[{raw}]"), 1, None);
        settle(&rt);
        let patch: ChatPatch = wire::decode(&rt.drain(CHAT)).unwrap();
        assert!(matches!(&patch.ops[..], [ListOp::Insert { json, .. }] if json == raw));
        assert!(!dir.path(CHAT_FILE).exists());
    }
    let public = r#"{"id":"a","seq":1,"role":"assistant","text":"```persona-view\n{\"no_cache\":false}\n```"}"#;
    latest(&rt, CHAT, &format!("[{public}]"), 1, None);
    settle(&rt);
    assert!(matches!(&open(&rt, CHAT).ops[..], [ListOp::Insert { json, .. }] if json == public));
}

#[test]
fn additive_wire_and_first_cached_patch_before_subscribe() {
    assert!(wire::encode(&Config::default()).is_empty());
    assert_eq!(CoreConfig::from_bytes(&[]).unwrap(), CoreConfig::default());
    assert!(CoreConfig::from_bytes(&[0]).is_err());
    let empty = Action::OpenChat {
        chat: String::new(),
        snapshot: ChatSnapshot::default(),
    };
    assert_eq!(wire::encode(&empty), vec![0; 31]);
    assert_eq!(
        &wire::encode(&Action::Ack {
            chat: "".into(),
            seq: 1
        })[..4],
        &6_u32.to_le_bytes()
    );
    let dir = Sandbox::new();
    let rt = dir.runtime();
    assert!(open(&rt, CHAT).ops.is_empty());
    assert!(!dir.path(CHAT_FILE).exists());
    send(
        &rt,
        Action::WirePayload {
            chat: CHAT.into(),
            payload: Payload::Latest {
                body: format!(r#"{{"items":[{RAW}],"history":"history","has_more":false,"to_seq":1}}"#),
            },
        },
    );
    settle(&rt);
    let bytes = fs::read(dir.path(CHAT_FILE)).unwrap();
    let payload = cache_format::decode(Kind::Chat, &bytes).unwrap();
    let snap: ChatSnapshot = wire::decode(payload).unwrap();
    assert_eq!(snap.items_json, format!("[{RAW}]"));
    drop(rt);

    let host = Arc::new(Recorder::default());
    let rt = Runtime::new(host.clone());
    add(&rt, "", &dir.0);
    let patch = open(&rt, CHAT);
    assert_eq!(
        patch.ops,
        [ListOp::Insert {
            index: 0,
            id: "first".into(),
            json: RAW.into()
        }]
    );
    assert_eq!(
        (patch.covered, patch.has_more, patch.loaded_once),
        (1, Some(false), true)
    );
    send(
        &rt,
        Action::Chat {
            chat: CHAT.into(),
            event: ChatEvent::Reconnected,
        },
    );
    settle(&rt);
    assert_eq!(
        *host.events.lock().unwrap(),
        [
            Ok(patch.version),
            Err(Effect::Fetch {
                chat: CHAT.into(),
                request: Request::Subscribe {
                    since_seq: Some(1),
                    fold_work: true
                }
            })
        ]
    );
    // Empty caller snapshots are still empty, even when the worker could read a populated file.
    close(&rt, CHAT);
    send(
        &rt,
        Action::OpenChat {
            chat: CHAT.into(),
            snapshot: ChatSnapshot::default(),
        },
    );
    settle(&rt);
    assert!(wire::decode::<ChatPatch>(&rt.drain(CHAT)).unwrap().ops.is_empty());
    assert_eq!(fs::read(dir.path(CHAT_FILE)).unwrap(), bytes);
}

#[test]
fn only_complete_committed_lines_advance_the_cache_and_a_watermark_only_change_is_saved() {
    let dir = Sandbox::new();
    let rt = dir.runtime();
    open(&rt, CHAT);
    let batch = r#"[{"id":"stable","seq":1},{"id":"projected","seq":2}]"#;
    latest(&rt, CHAT, batch, 2, Some(1));
    settle(&rt);
    let read = || {
        let bytes = fs::read(dir.path(CHAT_FILE)).unwrap();
        wire::decode::<ChatSnapshot>(cache_format::decode(Kind::Chat, &bytes).unwrap()).unwrap()
    };
    assert_eq!(read().covered, 1);
    assert!(!read().items_json.contains("projected"));
    latest(&rt, CHAT, batch, 2, Some(2));
    settle(&rt);
    let durable = read();
    assert_eq!(durable.covered, 2);
    assert_eq!(durable.items_json, batch);
    send(
        &rt,
        Action::Chat {
            chat: CHAT.into(),
            event: ChatEvent::Pushed {
                batch: WireBatch {
                    items_json: r#"[{"id":"future","seq":9}]"#.into(),
                    from_seq: Some(8),
                    to_seq: Some(9),
                    ..Default::default()
                },
            },
        },
    );
    flush(&rt);
    assert!(!wire::decode::<ChatPatch>(&rt.drain(CHAT)).unwrap().verified);
    assert_eq!(read(), durable);
}

#[test]
fn crash_cleanup_preserves_the_last_renamed_files_and_other_names() {
    let dir = Sandbox::new();
    fs::write(dir.path("manifest.json.tmp"), "interrupted").unwrap();
    {
        let rt = dir.runtime();
        seed(&rt, CHAT);
        save(&rt, "", "one");
        flush(&rt);
    }
    let temps = [
        "manifest.json.tmp",
        "snapshot.bin.tmp",
        "chats/machine__session.bin.tmp",
        "chats/a__b.bin.tmp",
    ];
    for name in temps.into_iter().chain(["other.tmp", "chats/unrelated.tmp"]) {
        fs::write(dir.path(name), b"partial").unwrap();
    }
    let rt = dir.runtime();
    assert_eq!(restore(&rt, ""), Some(launch("one")));
    assert_eq!(open(&rt, CHAT).ops.len(), 1);
    for name in temps {
        assert!(!dir.path(name).exists(), "{name}");
    }
    for name in ["other.tmp", "chats/unrelated.tmp"] {
        assert_eq!(fs::read(dir.path(name)).unwrap(), b"partial");
    }
    // A failed replacement leaves both the target and the latest pending snapshot available for retry.
    fs::create_dir(dir.path("snapshot.bin.tmp")).unwrap();
    save(&rt, "", "two");
    flush(&rt);
    assert_eq!(restore(&rt, ""), Some(launch("one")));
    fs::remove_dir(dir.path("snapshot.bin.tmp")).unwrap();
    flush(&rt);
    assert_eq!(restore(&rt, ""), Some(launch("two")));
}

#[test]
fn magic_crc_kind_bincode_and_item_faults_preserve_one_copy_until_success() {
    let dir = Sandbox::new();
    let rt = dir.runtime();
    seed(&rt, CHAT);
    let path = dir.path(CHAT_FILE);
    let quarantine = path.with_added_extension("corrupt-1");
    let good = fs::read(&path).unwrap();
    let mut magic = good.clone();
    magic[0] ^= 1;
    let mut crc = good.clone();
    *crc.last_mut().unwrap() ^= 1;
    let invalid_items = ChatSnapshot {
        items_json: r#"[{"id":false}]"#.into(),
        ..Default::default()
    };
    for bad in [
        magic,
        crc,
        good[..5].to_vec(),
        envelope(Kind::Launch, &[]),
        envelope(Kind::Chat, &[0xff; 13]),
        envelope(Kind::Chat, &wire::encode(&invalid_items)),
    ] {
        fs::write(&path, &bad).unwrap();
        assert!(open(&rt, CHAT).ops.is_empty());
        assert!(!path.exists());
        assert_eq!(fs::read(&quarantine).unwrap(), bad);
        assert_eq!(fs::read_dir(dir.path("chats")).unwrap().count(), 1);
    }
    seed(&rt, CHAT);
    assert_eq!(fs::read(&path).unwrap(), good);
    assert!(!quarantine.exists());
    save(&rt, "", "saved");
    flush(&rt);
    let launch_path = dir.path(LAUNCH);
    let mut damaged = fs::read(&launch_path).unwrap();
    damaged[9] ^= 1;
    fs::write(&launch_path, &damaged).unwrap();
    assert_eq!(restore(&rt, ""), None);
    let quarantine = launch_path.with_added_extension("corrupt-1");
    assert_eq!(fs::read(&quarantine).unwrap(), damaged);
    save(&rt, "", "recovered");
    flush(&rt);
    assert_eq!(restore(&rt, ""), Some(launch("recovered")));
    assert!(!quarantine.exists());
}

#[test]
fn partial_mismatched_and_newer_directories_are_not_adopted_but_content_versions_are_disposable() {
    for fault in [
        "absent",
        "invalid",
        "scope",
        "envelope_version",
        "newer_content",
        "content_version",
    ] {
        let dir = Sandbox::new();
        {
            let rt = dir.runtime();
            seed(&rt, CHAT);
            save(&rt, "", "old");
            flush(&rt);
        }
        let manifest = dir.path("manifest.json");
        let mut value: Value = serde_json::from_slice(&fs::read(&manifest).unwrap()).unwrap();
        assert_eq!(value["scope"], "");
        assert_eq!(value["envelope_version"], 1);
        assert_eq!(value["content_version"], 1);
        assert!(value["created_by"].is_string());
        match fault {
            "absent" => fs::remove_file(&manifest).unwrap(),
            "invalid" => fs::write(&manifest, b"{").unwrap(),
            _ => {
                match fault {
                    "newer_content" => value["content_version"] = 2.into(),
                    "content_version" => value["content_version"] = 0.into(),
                    "scope" => value["scope"] = "other".into(),
                    _ => value[fault] = 2.into(),
                }
                fs::write(&manifest, value.to_string()).unwrap();
            }
        }
        let before = fs::read(&manifest).ok();
        let launch_bytes = fs::read(dir.path(LAUNCH)).unwrap();
        let tail = fs::read(dir.path(CHAT_FILE)).unwrap();
        fs::write(dir.path("snapshot.bin.tmp"), b"partial").unwrap();
        let rt = dir.runtime();
        assert_eq!(restore(&rt, ""), None, "{fault}");
        assert!(open(&rt, CHAT).ops.is_empty());
        if fault == "content_version" {
            assert!(!dir.path(LAUNCH).exists() && !dir.path(CHAT_FILE).exists());
            save(&rt, "", "refetched");
            flush(&rt);
            assert_eq!(restore(&rt, ""), Some(launch("refetched")));
        } else {
            save(&rt, "", "wrong");
            latest(&rt, CHAT, "[]", 10, None);
            flush(&rt);
            assert_eq!(fs::read(&manifest).ok(), before);
            assert_eq!(fs::read(dir.path(LAUNCH)).unwrap(), launch_bytes);
            assert_eq!(fs::read(dir.path(CHAT_FILE)).unwrap(), tail);
            assert_eq!(fs::read(dir.path("snapshot.bin.tmp")).unwrap(), b"partial");
        }
    }
}

#[test]
fn first_tick_not_a_stale_snapshot_anchors_the_first_save() {
    let dir = Sandbox::new();
    let rt = dir.runtime();
    save(&rt, "", "queued");
    tick(&rt, 10_000);
    tick(&rt, 10_001);
    assert!(!dir.path(LAUNCH).exists());
    tick(&rt, 10_002);
    assert_eq!(restore(&rt, "").unwrap().saved_at_unix, 10_002);
}

#[test]
fn a_failed_cleanup_does_not_turn_a_committed_launch_into_a_retry_loop() {
    let dir = Sandbox::new();
    let rt = dir.runtime();
    tick(&rt, 100);
    fs::create_dir(dir.path("snapshot.bin.corrupt-1")).unwrap();
    fs::write(dir.path("snapshot.bin.tmp"), b"earlier failed cleanup").unwrap();
    save(&rt, "", "saved");
    tick(&rt, 102);
    let bytes = fs::read(dir.path(LAUNCH)).unwrap();
    save(&rt, "", "later");
    tick(&rt, 105);
    assert_eq!(fs::read(dir.path(LAUNCH)).unwrap(), bytes);
    tick(&rt, 162);
    assert_eq!(restore(&rt, "").unwrap().sessions_json, launch("later").sessions_json);
}

#[test]
fn a_verified_but_uncacheable_replacement_never_replays_stale_or_falsely_empty_history() {
    let dir = Sandbox::new();
    let rt = dir.runtime();
    for (items, committed) in [
        (r#"[{"id":"synthetic","seq":1}]"#, Some(0)),
        (r#"[{"id":"private","seq":1,"tool_views":[{"no_cache":true}]}]"#, None),
    ] {
        seed(&rt, CHAT);
        assert_eq!(open(&rt, CHAT).ops.len(), 1);
        send(
            &rt,
            Action::Chat {
                chat: CHAT.into(),
                event: ChatEvent::Latest {
                    batch: WireBatch {
                        items_json: items.into(),
                        history: Some("new".into()),
                        to_seq: Some(1),
                        committed_to_seq: committed,
                        has_more: Some(false),
                        ..Default::default()
                    },
                },
            },
        );
        flush(&rt);
        assert!(!dir.path(CHAT_FILE).exists());
        let cold = open(&rt, CHAT);
        assert!(!cold.loaded_once && cold.ops.is_empty() && cold.history.is_none());
    }
}

#[test]
fn caller_snapshot_replaces_an_undrained_stored_miss_even_without_an_available_directory() {
    let dir = Sandbox::new();
    let rt = dir.runtime();
    for chat in ["missing|m/s".to_owned(), format!("machine/{}", "Z".repeat(128))] {
        send(&rt, Action::OpenChatStored { chat: chat.clone() });
        latest(&rt, &chat, &format!("[{RAW}]"), 1, None);
        send(
            &rt,
            Action::OpenChat {
                chat: chat.clone(),
                snapshot: ChatSnapshot {
                    items_json: r#"[{"id":"caller"}]"#.into(),
                    ..Default::default()
                },
            },
        );
        flush(&rt);
        let patch: ChatPatch = wire::decode(&rt.drain(&chat)).unwrap();
        assert!(matches!(&patch.ops[..], [ListOp::Insert { id, index: 0, .. }] if id == "caller"));
        assert_eq!(patch.covered, 0);
    }
    assert_eq!(fs::read_dir(dir.path("chats")).unwrap().count(), 0);
}

#[test]
fn bounded_reopens_do_not_mix_pending_lists_cursors_or_failed_writes() {
    for mask in 0..16 {
        let dir = Sandbox::new();
        let rt = dir.runtime();
        open(&rt, CHAT);
        let tmp = dir.path(CHAT_FILE).with_added_extension("tmp");
        if mask & 1 != 0 {
            fs::create_dir(&tmp).unwrap();
        }
        latest(&rt, CHAT, &format!("[{RAW}]"), 1, None);
        if mask & 2 != 0 {
            settle(&rt);
        }
        if mask & 4 != 0 {
            close(&rt, CHAT);
        }
        let replacement = if mask & 8 != 0 {
            r#"[{"id":"manual","seq":2}]"#
        } else {
            "[]"
        };
        send(
            &rt,
            Action::OpenChat {
                chat: CHAT.into(),
                snapshot: ChatSnapshot {
                    items_json: replacement.into(),
                    ..Default::default()
                },
            },
        );
        settle(&rt);
        let patch: ChatPatch = wire::decode(&rt.drain(CHAT)).unwrap();
        assert_eq!(patch.ops.len(), usize::from(mask & 8 != 0));
        assert!(
            patch
                .ops
                .iter()
                .all(|op| matches!(op, ListOp::Insert { id, index: 0, .. } if id == "manual"))
        );
        if mask & 1 != 0 {
            fs::remove_dir(tmp).unwrap();
        }
        flush(&rt);
        let stored = open(&rt, CHAT);
        assert_eq!(stored.ops.len(), usize::from(mask & 1 == 0));
        assert!(
            stored
                .ops
                .iter()
                .all(|op| matches!(op, ListOp::Insert { id, .. } if id == "first"))
        );
    }
}

#[test]
fn per_scope_throttle_is_leading_not_trailing_and_a_flush_resets_the_gap() {
    let dir = Sandbox::new();
    let rt = Runtime::new(Arc::new(Recorder::default()));
    add(&rt, "a", &dir.path("a"));
    add(&rt, "b", &dir.path("b"));
    let hit = |id, text, time| {
        assert_eq!(
            restore(&rt, id),
            Some(LaunchSnapshot {
                saved_at_unix: time,
                ..launch(text)
            })
        )
    };
    tick(&rt, 100);
    save(&rt, "a", "old");
    tick(&rt, 101);
    save(&rt, "a", "first");
    save(&rt, "b", "independent");
    assert_eq!(restore(&rt, "a"), None);
    tick(&rt, 102);
    hit("a", "first", 102);
    assert_eq!(restore(&rt, "b"), None);
    tick(&rt, 103);
    hit("b", "independent", 103);
    save(&rt, "a", "discard");
    tick(&rt, 161);
    save(&rt, "a", "second");
    hit("a", "first", 102);
    tick(&rt, 162);
    hit("a", "second", 162);
    tick(&rt, 300);
    save(&rt, "a", "quiet");
    tick(&rt, 301);
    hit("a", "second", 162);
    tick(&rt, 302);
    hit("a", "quiet", 302);
    tick(&rt, 303);
    save(&rt, "a", "background");
    flush(&rt);
    hit("a", "background", 303);
    save(&rt, "a", "after");
    tick(&rt, 362);
    hit("a", "background", 303);
    tick(&rt, 363);
    hit("a", "after", 363);
}

#[test]
fn removal_fences_pending_writes_patches_and_live_sessions_without_erasing_another_scope() {
    let dir = Sandbox::new();
    let host = Arc::new(Recorder::default());
    let rt = Runtime::new(host.clone());
    let id = "opaque|pair/generation";
    let chat = format!("{id}|{CHAT}");
    add(&rt, id, &dir.path("a"));
    add(&rt, "", &dir.path("b"));
    seed(&rt, &chat);
    seed(&rt, CHAT);
    save(&rt, id, "before");
    save(&rt, "", "default");
    flush(&rt);
    let before = fs::read(dir.path("a").join(CHAT_FILE)).unwrap();
    send(&rt, Action::OpenChatStored { chat: chat.clone() });
    send(&rt, Action::RestoreLaunch { scope: id.into() });
    save(&rt, id, "pending");
    send(&rt, Action::RemoveScope { id: id.into() });
    save(&rt, id, "late");
    latest(&rt, &chat, "[]", 77, None);
    flush(&rt);
    assert_eq!(rt.drain_launch(id), wire::encode(&LaunchPatch::default()));
    assert_eq!(rt.drain(&chat), wire::encode(&ChatPatch::default()));
    assert_eq!(restore(&rt, id), None);
    assert_eq!(restore(&rt, ""), Some(launch("default")));
    assert_eq!(open(&rt, CHAT).ops.len(), 1);
    add(&rt, id, &dir.path("a"));
    assert_eq!(restore(&rt, id), Some(launch("before")));
    assert_eq!(fs::read(dir.path("a").join(CHAT_FILE)).unwrap(), before);
    assert!(
        host.events
            .lock()
            .unwrap()
            .iter()
            .any(|event| matches!(event, Err(Effect::Rejected { .. })))
    );
}

#[test]
fn names_are_confined_unambiguous_and_a_second_writer_cannot_clean_live_temps() {
    let dir = Sandbox::new();
    let rt = dir.runtime();
    let keys = [
        "a__/b",
        "a/__b",
        "a/b",
        "a/B",
        "a/-x-42",
        "a/../../test",
        "a/a_b",
        "a/a.b",
        "a_/b",
        "a/_b",
    ];
    for (i, chat) in keys.iter().enumerate() {
        assert!(open(&rt, chat).ops.is_empty());
        latest(&rt, chat, &format!(r#"[{{"id":"{i}","seq":1}}]"#), 1, None);
        close(&rt, chat);
    }
    settle(&rt);
    assert_eq!(fs::read_dir(dir.path("chats")).unwrap().count(), keys.len());
    for (i, chat) in keys.iter().enumerate() {
        assert!(matches!(&open(&rt, chat).ops[..], [ListOp::Insert { id, .. }] if *id == i.to_string()));
    }
    fs::write(dir.path("snapshot.bin.tmp"), b"in flight").unwrap();
    let other = dir.runtime();
    assert!(open(&other, "a/b").ops.is_empty());
    assert_eq!(fs::read(dir.path("snapshot.bin.tmp")).unwrap(), b"in flight");
    drop(rt);
    add(&other, "", &dir.0);
    assert_eq!(open(&other, "a/b").ops.len(), 1);
    assert!(!dir.path("snapshot.bin.tmp").exists());
}

#[test]
fn concurrent_producers_and_a_disk_reader_never_observe_torn_bytes() {
    let dir = Sandbox::new();
    let rt = dir.runtime();
    save(&rt, "", "initial");
    flush(&rt);
    let barrier = Barrier::new(5);
    std::thread::scope(|threads| {
        for i in 0..4 {
            let (rt, barrier) = (&rt, &barrier);
            threads.spawn(move || {
                let chat = format!("machine/s{i}");
                barrier.wait();
                seed(rt, &chat);
                for turn in 0..8 {
                    save(rt, "", &format!("{i}-{turn}"));
                    send(rt, Action::FlushStorage);
                }
            });
        }
        barrier.wait();
        for _ in 0..128 {
            let bytes = fs::read(dir.path(LAUNCH)).unwrap();
            let value = wire::decode::<LaunchSnapshot>(cache_format::decode(Kind::Launch, &bytes).unwrap()).unwrap();
            assert_eq!(value.machines_json, "[{}]");
        }
    });
    settle(&rt);
    drop(rt);
    let rt = dir.runtime();
    for i in 0..4 {
        assert_eq!(open(&rt, &format!("machine/s{i}")).ops.len(), 1);
    }
    assert!(restore(&rt, "").unwrap().sessions_json.contains("-7"));
}

#[test]
fn last_verified_state_survives_a_gap_in_the_same_worker_batch() {
    use std::sync::mpsc::{SyncSender, sync_channel};
    struct HoldFirstWake(Barrier, SyncSender<()>);
    impl Host for HoldFirstWake {
        fn run(&self, _: &[u8]) {}
        fn changed(&self, version: u64) {
            if version == 1 {
                self.1.send(()).unwrap();
                self.0.wait();
            }
        }
    }
    let dir = Sandbox::new();
    let (sender, received) = sync_channel(1);
    let host = Arc::new(HoldFirstWake(Barrier::new(2), sender));
    let rt = Runtime::new(host.clone());
    add(&rt, "", &dir.0);
    send(&rt, Action::OpenChatStored { chat: CHAT.into() });
    received.recv_timeout(Duration::from_secs(5)).unwrap();
    latest(&rt, CHAT, r#"[{"id":"complete","seq":1}]"#, 1, None);
    send(
        &rt,
        Action::Chat {
            chat: CHAT.into(),
            event: ChatEvent::Pushed {
                batch: WireBatch {
                    items_json: r#"[{"id":"future","seq":4}]"#.into(),
                    from_seq: Some(3),
                    to_seq: Some(4),
                    ..Default::default()
                },
            },
        },
    );
    host.0.wait();
    settle(&rt);
    let patch = open(&rt, CHAT);
    assert_eq!(patch.covered, 1);
    assert!(matches!(&patch.ops[..], [ListOp::Insert { id, .. }] if id == "complete"));
}

#[test]
fn oversized_launch_is_not_allocated_and_a_failed_chat_write_can_be_flushed_again() {
    let dir = Sandbox::new();
    let rt = dir.runtime();
    settle(&rt);
    let file = fs::File::create_new(dir.path(LAUNCH)).unwrap();
    file.set_len((64 << 20) + 1).unwrap();
    assert_eq!(restore(&rt, ""), None);
    assert_eq!(
        fs::metadata(dir.path("snapshot.bin.corrupt-1")).unwrap().len(),
        (64 << 20) + 1
    );
    save(&rt, "", "new");
    flush(&rt);
    assert!(!dir.path("snapshot.bin.corrupt-1").exists());
    open(&rt, CHAT);
    let tmp = dir.path(CHAT_FILE).with_added_extension("tmp");
    fs::create_dir(&tmp).unwrap();
    latest(&rt, CHAT, &format!("[{RAW}]"), 1, None);
    settle(&rt);
    assert!(!dir.path(CHAT_FILE).exists());
    fs::remove_dir(tmp).unwrap();
    flush(&rt);
    assert_eq!(open(&rt, CHAT).ops.len(), 1);
}

#[test]
fn active_scope_survives_purge_but_does_not_adopt_a_replacement_directory() {
    let dir = Sandbox::new();
    let rt = dir.runtime();
    seed(&rt, CHAT);
    fs::remove_dir_all(dir.path("chats")).unwrap();
    assert!(open(&rt, CHAT).ops.is_empty());
    fs::remove_dir_all(&dir.0).unwrap();
    latest(&rt, CHAT, &format!("[{RAW}]"), 1, None);
    save(&rt, "", "new");
    flush(&rt);
    assert_eq!(open(&rt, CHAT).ops.len(), 1);
    assert_eq!(restore(&rt, ""), Some(launch("new")));
    fs::remove_dir_all(&dir.0).unwrap();
    fs::create_dir(&dir.0).unwrap();
    fs::write(dir.path(LAUNCH), b"foreign").unwrap();
    assert_eq!(restore(&rt, ""), None);
    save(&rt, "", "late");
    flush(&rt);
    assert_eq!(fs::read(dir.path(LAUNCH)).unwrap(), b"foreign");
    assert!(!dir.path("manifest.json").exists());
}

#[cfg(unix)]
#[test]
fn symlinks_cannot_redirect_reads_replacements_or_orphan_cleanup() {
    use std::os::unix::fs::symlink;
    let dir = Sandbox::new();
    let other = Sandbox::new();
    fs::write(other.path("record"), b"not cache data").unwrap();
    let rt = dir.runtime();
    settle(&rt);
    symlink(other.path("record"), dir.path(LAUNCH)).unwrap();
    assert_eq!(restore(&rt, ""), None);
    save(&rt, "", "no");
    flush(&rt);
    assert!(dir.path(LAUNCH).is_symlink());
    fs::remove_dir(dir.path("chats")).unwrap();
    symlink(&other.0, dir.path("chats")).unwrap();
    fs::write(other.path("machine__session.bin.tmp"), b"keep").unwrap();
    seed(&rt, CHAT);
    drop(rt);
    let rt = dir.runtime();
    settle(&rt);
    assert_eq!(fs::read(other.path("record")).unwrap(), b"not cache data");
    assert_eq!(fs::read(other.path("machine__session.bin.tmp")).unwrap(), b"keep");
    assert_eq!(fs::read_dir(&other.0).unwrap().count(), 2);
}

/// Linux host reference only. Same warm-up and sample counts as the JNI boundary harness; no pass/fail time
/// threshold. Input construction, initial worker creation and chat close are outside the measured spans.
#[test]
#[ignore = "opt-in release host benchmark; run with --ignored --nocapture"]
fn storage_cost() {
    use std::time::Instant;
    assert!(!std::hint::black_box(cfg!(debug_assertions)), "use --release");
    const WARMUP: usize = 100;
    const SAMPLES: usize = 1000;
    let dir = Sandbox::new();
    let rt = dir.runtime();
    let mut value = launch("sample");
    value.sessions_json = serde_json::to_string(
        &(0..230)
            .map(|i| serde_json::json!({"session":{"id":i,"title":"x".repeat(1660)}}))
            .collect::<Vec<_>>(),
    )
    .unwrap();
    let save = wire::encode(&Action::SaveLaunch {
        scope: String::new(),
        snapshot: value.clone(),
    });
    let force = wire::encode(&Action::FlushStorage);
    let restore = wire::encode(&Action::RestoreLaunch { scope: String::new() });
    let items = serde_json::to_string(&(1..=128).map(|i| serde_json::json!({"id":i.to_string(),"seq":i,"role":"assistant","kind":"text","text":"x".repeat(256)})).collect::<Vec<_>>()).unwrap();
    open(&rt, CHAT);
    latest(&rt, CHAT, &items, 128, None);
    close(&rt, CHAT);
    settle(&rt);
    let mut timings = [Vec::new(), Vec::new(), Vec::new()];
    for i in 0..WARMUP + SAMPLES {
        let start = Instant::now();
        assert!(rt.dispatch(&save) && rt.dispatch(&force));
        settle(&rt);
        let write = start.elapsed();
        let start = Instant::now();
        assert!(rt.dispatch(&restore));
        settle(&rt);
        let result: LaunchPatch = wire::decode(&rt.drain_launch("")).unwrap();
        let read = start.elapsed();
        assert_eq!(result.snapshot.as_ref(), Some(&value));
        let start = Instant::now();
        let patch = open(&rt, CHAT);
        let chat_read = start.elapsed();
        assert_eq!(patch.ops.len(), 128);
        close(&rt, CHAT);
        settle(&rt);
        if i >= WARMUP {
            for (samples, time) in timings.iter_mut().zip([write, read, chat_read]) {
                samples.push(time.as_nanos());
            }
        }
    }
    println!(
        "launch={} bytes; chat={} bytes; warmup={WARMUP}; samples={SAMPLES}",
        fs::metadata(dir.path(LAUNCH)).unwrap().len(),
        fs::metadata(dir.path(CHAT_FILE)).unwrap().len()
    );
    for (label, mut ns) in ["launch_save_flush", "launch_restore_drain", "chat_open_drain"]
        .into_iter()
        .zip(timings)
    {
        ns.sort_unstable();
        println!("{label} ns p50={} p99={} max={}", ns[499], ns[989], ns[999]);
    }
}

#[test]
fn actual_files_over_32_mib_evict_least_recent_unpinned_chats_but_never_launch() {
    let dir = Sandbox::new();
    let rt = dir.runtime();
    save(&rt, "", "exempt");
    flush(&rt);
    let data = format!(r#"[{{"id":"a","seq":1,"text":"{}"}}]"#, "t".repeat(4 << 20));
    for i in 0..7 {
        let chat = format!("m/{i}");
        open(&rt, &chat);
        latest(&rt, &chat, &data, 1, None);
        close(&rt, &chat);
    }
    // Make the oldest file more recent than 1 and 2. Its new order must survive a process restart.
    assert_eq!(open(&rt, "m/0").ops.len(), 1);
    drop(rt);
    let rt = dir.runtime();
    assert_eq!(open(&rt, "m/1").ops.len(), 1);
    for i in 0..7 {
        if i != 1 {
            open(&rt, &format!("m/{i}"));
        }
    }
    open(&rt, "m/7");
    latest(&rt, "m/7", &data, 1, None);
    flush(&rt);
    let total = || {
        fs::read_dir(dir.path("chats"))
            .unwrap()
            .map(|e| e.unwrap().metadata().unwrap().len())
            .sum::<u64>()
    };
    assert!(total() > 32 << 20, "all eight chats are pinned");
    close(&rt, "m/6");
    settle(&rt);
    assert!(!dir.path("chats/m__6.bin").exists());
    assert!(total() <= 32 << 20);
    assert_eq!(restore(&rt, ""), Some(launch("exempt")));
    for i in 0..8 {
        close(&rt, &format!("m/{i}"));
    }
    open(&rt, "m/1");
    close(&rt, "m/1");
    drop(rt);
    let rt = dir.runtime();
    open(&rt, "m/0"); // Pin the least recently used chat. The next candidate is 2, not the recently read 1.
    open(&rt, "m/8");
    latest(&rt, "m/8", &data, 1, None);
    flush(&rt);
    assert!(!dir.path("chats/m__2.bin").exists());
    for i in [0, 1, 3, 4, 5, 7, 8] {
        assert!(dir.path(&format!("chats/m__{i}.bin")).exists());
    }
    assert!(total() <= 32 << 20);
}
