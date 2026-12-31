//! Single-group connection decisions, separate from the chat patch and callback streams.

use std::panic::{AssertUnwindSafe, catch_unwind};
use std::sync::mpsc::{SyncSender, sync_channel};

use persona_core::sync::SyncDriver;

use crate::wire::{self, SyncCommand, SyncReply};
use crate::{Message, Runtime, lock};

impl Runtime {
    /// Submit one encoded SyncCommand and wait for its own SyncReply. For a serial host executor,
    /// never a UI thread or a worker callback. No host callback, timer or chat wake is emitted here.
    /// A close racing the send either lets the worker reply or drops the queued sender on shutdown.
    pub fn sync(&self, command: Vec<u8>) -> Option<Vec<u8>> {
        if self.shutdown_requested() || lock(&self.worker).as_ref()?.thread().id() == std::thread::current().id() {
            return None;
        }
        let (reply, result) = sync_channel(1);
        self.sender
            .send(Message::Sync(Box::new(Call { command, reply })))
            .ok()?;
        result.recv().ok()?
    }
}

pub(super) struct Call {
    command: Vec<u8>,
    reply: SyncSender<Option<Vec<u8>>>,
}

impl Call {
    pub(super) fn run(self, group: &mut Option<Group>) {
        let result = catch_unwind(AssertUnwindSafe(|| Group::apply(group, &self.command)));
        let _ = self.reply.send(result.unwrap_or(None));
    }
}

pub(super) struct Group {
    driver: SyncDriver,
    now: u64,
}

impl Group {
    fn apply(group: &mut Option<Self>, bytes: &[u8]) -> Option<Vec<u8>> {
        // Decode and validate the entire command before touching the driver. No caller-supplied
        // state is accepted. Borrow the state for inspection instead of cloning the timer queue.
        let reply = match wire::decode(bytes).ok()? {
            SyncCommand::Start { features } if group.is_none() => {
                let group = group.insert(Self {
                    driver: SyncDriver::new(features),
                    now: 0,
                });
                SyncReply {
                    state: Some(group.driver.state()),
                    actions: Vec::new(),
                }
            }
            SyncCommand::Start { .. } => return None,
            SyncCommand::Step { now, input, inspect } => {
                let group = group.as_mut()?;
                if now < group.now {
                    return None;
                }
                let actions = group.driver.step(now, input);
                group.now = now;
                SyncReply {
                    state: inspect.then(|| group.driver.state()),
                    actions,
                }
            }
        };
        Some(wire::encode(&reply))
    }
}
