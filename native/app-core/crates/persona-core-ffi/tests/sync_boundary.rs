#[path = "../../../tests/sync_replay.rs"]
mod sync_replay;

use persona_core::{
    PersonaCore, PersonaCoreHost, persona_core_bytes_free, persona_core_free, persona_core_new, persona_core_sync,
};
use persona_core_runtime::wire::{self, SyncCommand};

fn create() -> *mut PersonaCore {
    let host = PersonaCoreHost {
        context: std::ptr::null_mut(),
        changed: None,
        run: None,
        release: None,
    };
    let core = unsafe { persona_core_new(host, std::ptr::null(), 0) };
    assert!(!core.is_null());
    core
}

fn call(core: *mut PersonaCore, command: &[u8]) -> Option<Vec<u8>> {
    let bytes = unsafe { persona_core_sync(core, command.as_ptr(), command.len()) };
    let result = if bytes.data.is_null() {
        assert_eq!((bytes.length, bytes.capacity), (0, 0));
        None
    } else {
        Some(unsafe { std::slice::from_raw_parts(bytes.data, bytes.length) }.to_vec())
    };
    unsafe { persona_core_bytes_free(bytes) };
    result
}

struct OwnedCore(*mut PersonaCore);
impl OwnedCore {
    fn send(&self, command: Vec<u8>) -> Option<Vec<u8>> {
        call(self.0, &command)
    }
}

impl Drop for OwnedCore {
    fn drop(&mut self) {
        unsafe { persona_core_free(self.0) };
    }
}

#[test]
fn all_sync_steps_through_c() {
    sync_replay::replay(|| {
        let core = OwnedCore(create());
        move |bytes| core.send(bytes)
    });
}

#[test]
fn closed_null_and_truncated_calls_fail_empty() {
    let core = create();
    let start = wire::encode(&SyncCommand::Start {
        features: "a\0b".into(),
    });
    for end in 0..start.len() {
        assert!(call(core, &start[..end]).is_none());
    }
    assert!(call(core, &start).is_some());
    unsafe { persona_core_free(core) };
    assert!(call(core, &start).is_none());
    assert!(call(std::ptr::null_mut(), &start).is_none());
}
