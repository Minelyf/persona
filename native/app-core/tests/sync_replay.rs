//! The same independent JSON oracle drives the runtime and C entry point. Only bytes cross either boundary.

use std::path::Path;

use persona_core_runtime::wire::{self, SyncCommand, SyncInput, SyncReply};
use serde::Deserialize;
use serde_json::{Value, json};

#[derive(Deserialize)]
struct Event {
    now: u64,
    #[serde(flatten)]
    input: SyncInput,
}

pub fn replay<F: Fn(Vec<u8>) -> Option<Vec<u8>>>(make: impl Fn() -> F) {
    let root = Path::new(env!("CARGO_MANIFEST_DIR")).join("../../../../spec/fixtures/sync-driver");
    let mut total = (0, 0);
    for topic in ["event_cursor", "lifecycle", "reconnect_backoff"] {
        let fixture: Value =
            serde_json::from_slice(&std::fs::read(root.join(format!("{topic}.json"))).unwrap()).unwrap();
        assert_eq!(fixture["version"], 1);
        for case in fixture["cases"].as_array().unwrap() {
            let name = case["name"].as_str().unwrap();
            let input = &case["input"];
            let events = input["events"].as_array().unwrap();
            let expected = case["expected"].as_array().unwrap();
            assert_eq!(events.len(), expected.len(), "{name}");
            let call = make();
            let send = |command| {
                let bytes = call(wire::encode(&command)).unwrap_or_else(|| panic!("{name}: rejected {command:?}"));
                let reply: SyncReply = wire::decode(&bytes).unwrap();
                serde_json::to_value(reply).unwrap()
            };
            let start = SyncCommand::Start {
                features: input["features"].as_str().unwrap().to_owned(),
            };
            assert!(call(vec![0xff; 4]).is_none());
            assert_eq!(
                send(start.clone()),
                json!({"state":input["initial"], "actions":[]}),
                "{name}"
            );
            assert!(call(wire::encode(&start)).is_none());
            for (i, (event, expected)) in events.iter().zip(expected).enumerate() {
                let Event { now, input } = serde_json::from_value(event.clone()).unwrap();
                let command = SyncCommand::Step {
                    now,
                    input,
                    inspect: true,
                };
                // Even a valid prefix followed by garbage must not advance time, state or ticket ids.
                let mut trailing = wire::encode(&command);
                trailing.push(0);
                assert!(call(trailing).is_none());
                let actual = send(command);
                assert_eq!(&actual, expected, "{name} step {}", i + 1);
                if name == "resumed_stream_and_replay" && i == 0 {
                    let mut wrong = expected.clone();
                    wrong["actions"].as_array_mut().unwrap().swap(0, 1);
                    assert_ne!(actual, wrong);
                    let mut wrong = expected.clone();
                    wrong["state"]["generation"] = json!(0);
                    assert_ne!(actual, wrong);
                }
                total.1 += 1;
            }
            total.0 += 1;
        }
    }
    assert_eq!(total, (11, 124));
}
