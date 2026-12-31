#[path = "../../../tests/sync_replay.rs"]
mod sync_replay;

use std::sync::{Arc, Barrier, OnceLock, Weak, mpsc};
use std::time::Duration;

use persona_core_runtime::wire::{self, SyncCommand, SyncInput, SyncReply, sync};
use persona_core_runtime::{Host, Runtime};

struct NoCallbacks;
impl Host for NoCallbacks {
    fn changed(&self, _: u64) {
        panic!("unexpected chat wake")
    }
    fn run(&self, _: &[u8]) {
        panic!("unexpected chat effect")
    }
}

fn start(features: &str) -> Vec<u8> {
    wire::encode(&SyncCommand::Start {
        features: features.into(),
    })
}

fn step(now: u64, input: SyncInput, inspect: bool) -> Vec<u8> {
    wire::encode(&SyncCommand::Step { now, input, inspect })
}

#[test]
fn all_sync_steps_through_worker() {
    sync_replay::replay(|| {
        let runtime = Runtime::new(Arc::new(NoCallbacks));
        move |command| runtime.sync(command)
    });
}

#[test]
fn compact_and_inspected_replies_agree_across_invalid_inputs_and_independent_groups() {
    let a = Runtime::new(Arc::new(NoCallbacks));
    let b = Runtime::new(Arc::new(NoCallbacks));
    assert!(a.sync(step(0, SyncInput::Foreground, true)).is_none());
    assert!(a.sync(start("a")).is_some());
    assert!(b.sync(start("b")).is_some());
    let mut model = sync::SyncDriver::new("a".into());
    let config = sync::Config {
        hub: u64::MAX,
        credential: 42,
    };
    // Bounded mixed sequence: the optional snapshot must not affect decisions or queue order.
    for i in 1..=96 {
        let input = match i % 6 {
            1 => SyncInput::Connect { config },
            2 => SyncInput::WakePush,
            3 => SyncInput::NetworkPath { up: i % 4 == 1 },
            4 => SyncInput::Background,
            5 => SyncInput::Foreground,
            _ => SyncInput::Tick {
                timer: model.state().timers[0],
            },
        };
        let now = i * 5_000;
        let inspect = i % 5 == 0;
        let bytes = step(now, input.clone(), inspect);
        for end in 0..bytes.len() {
            assert!(a.sync(bytes[..end].to_vec()).is_none());
        }
        let reply: SyncReply = wire::decode(&a.sync(bytes).unwrap()).unwrap();
        assert_eq!(reply.actions, model.step(now, input));
        assert_eq!(reply.state.as_ref(), inspect.then(|| model.state()));
        assert!(a.sync(step(now - 1, SyncInput::Background, true)).is_none());
    }
    let reply: SyncReply = wire::decode(&b.sync(step(0, SyncInput::Connect { config }, true)).unwrap()).unwrap();
    assert_eq!(
        reply.actions,
        sync::SyncDriver::new("b".into()).step(0, SyncInput::Connect { config })
    );
    assert_eq!(reply.state.unwrap().generation, 1);
    assert_eq!(b.sync(step(0, SyncInput::EnsureConnected, false)), Some(vec![0; 9]));
}

#[test]
fn malformed_numbers_utf8_and_lengths_cannot_start_or_advance_a_group() {
    let runtime = Runtime::new(Arc::new(NoCallbacks));
    let mut invalid = start("x");
    *invalid.last_mut().unwrap() = 0xff;
    assert!(runtime.sync(invalid).is_none());
    let mut impossible = start("");
    impossible[4..].copy_from_slice(&u64::MAX.to_le_bytes());
    assert!(runtime.sync(impossible).is_none());
    assert!(runtime.sync(start("valid")).is_some());
    let failure = SyncInput::SocketFailed {
        generation: 1,
        close_code: None,
        http_status: None,
        closed_quiet: false,
        jitter: sync::Jitter::try_from(0.5).unwrap(),
    };
    for invalid in [-0.1, 1.0, f64::INFINITY, f64::NAN] {
        let mut bytes = step(10, failure.clone(), true);
        let end = bytes.len() - 1; // jitter immediately precedes the inspection flag.
        bytes[end - 8..end].copy_from_slice(&invalid.to_le_bytes());
        assert!(runtime.sync(bytes).is_none());
    }
    assert_eq!(runtime.sync(step(0, SyncInput::Foreground, false)), Some(vec![0; 9]));
}

#[test]
fn a_worker_cannot_wait_for_its_own_reply() {
    struct Reenter(OnceLock<Weak<Runtime>>, mpsc::Sender<bool>);
    impl Host for Reenter {
        fn run(&self, _: &[u8]) {
            let runtime = self.0.get().unwrap().upgrade().unwrap();
            self.1.send(runtime.sync(start("nested")).is_none()).unwrap();
        }
    }
    let (tx, rx) = mpsc::channel();
    let host = Arc::new(Reenter(OnceLock::new(), tx));
    let runtime = Arc::new(Runtime::new(host.clone()));
    host.0.set(Arc::downgrade(&runtime)).unwrap();
    assert!(runtime.dispatch(&[0xff])); // Rejected via the worker's run callback.
    assert!(rx.recv_timeout(Duration::from_secs(5)).unwrap());
    assert!(runtime.sync(start("outer")).is_some());
}

#[test]
fn concurrent_shutdown_answers_or_rejects_each_call() {
    for _ in 0..16 {
        let runtime = Arc::new(Runtime::new(Arc::new(NoCallbacks)));
        let barrier = Arc::new(Barrier::new(2));
        let (tx, rx) = mpsc::channel();
        let client = runtime.clone();
        let ready = barrier.clone();
        let caller = std::thread::spawn(move || {
            ready.wait();
            tx.send(client.sync(start("race"))).unwrap();
        });
        barrier.wait();
        runtime.shutdown();
        if let Some(bytes) = rx.recv_timeout(Duration::from_secs(5)).unwrap() {
            assert!(wire::decode::<SyncReply>(&bytes).unwrap().state.is_some());
        }
        caller.join().unwrap();
        assert!(runtime.sync(start("later")).is_none());
    }
}
