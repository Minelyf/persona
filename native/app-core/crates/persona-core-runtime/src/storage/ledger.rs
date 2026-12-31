//! Exact on-disk sizes and access order. The filesystem modification time persists recency across restarts;
//! the worker advances it on reads too, even on a filesystem with coarser timestamps than two successive opens.

use std::collections::{HashMap, HashSet};
use std::fs::{File, Metadata};
use std::io;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

const BUDGET: u64 = 32 << 20;

#[derive(Default)]
pub(super) struct Ledger {
    entries: HashMap<String, (u64, SystemTime)>,
    pub pins: HashSet<String>,
    total: u64,
    newest: Option<SystemTime>,
}

impl Ledger {
    fn insert(&mut self, name: String, size: u64, access: SystemTime) {
        self.newest = Some(self.newest.map_or(access, |last| access.max(last)));
        if let Some((old, _)) = self.entries.insert(name, (size, access)) {
            self.total -= old;
        }
        self.total += size;
    }

    pub fn load(&mut self, name: String, meta: &Metadata) {
        self.insert(name, meta.len(), meta.modified().unwrap_or(UNIX_EPOCH));
    }

    pub fn touch(&mut self, name: &str, file: &File) -> io::Result<()> {
        let meta = file.metadata()?;
        let modified = meta.modified().unwrap_or(UNIX_EPOCH);
        let access = match self.newest {
            Some(last) if last >= modified => last.checked_add(Duration::from_millis(1)).unwrap_or(last),
            _ => modified,
        };
        if access != modified {
            // A platform without writable timestamps can still use the exact in-memory order this launch.
            let _ = file.set_modified(access);
        }
        self.insert(name.to_owned(), meta.len(), access);
        Ok(())
    }

    pub fn remove(&mut self, name: &str) {
        if let Some((size, _)) = self.entries.remove(name) {
            self.total -= size;
        }
    }

    pub fn purged(&mut self) {
        *self = Self {
            pins: std::mem::take(&mut self.pins),
            ..Default::default()
        };
    }

    pub fn over_budget(&self) -> bool {
        self.total > BUDGET
    }

    /// Only sort when over budget. If every remaining chat is visible, retry when the next pin drops.
    pub fn candidates(&self) -> Vec<String> {
        let mut candidates: Vec<_> = self
            .entries
            .iter()
            .filter(|(name, _)| !self.pins.contains(*name))
            .map(|(name, (_, time))| (*time, name.clone()))
            .collect();
        candidates.sort_unstable();
        candidates.into_iter().map(|(_, name)| name).collect()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn bounded_updates_match_an_ordered_list_including_pins_replacements_and_deletes() {
        for mut seed in 1..=64_u32 {
            let mut ledger = Ledger::default();
            let mut model = Vec::<(String, u64, bool)>::new();
            for step in 1..=256 {
                seed = seed.wrapping_mul(1664525).wrapping_add(1013904223);
                let name = ((seed >> 16) % 8).to_string();
                let at = model.iter().position(|row| row.0 == name);
                match (seed % 5, at) {
                    (0, Some(i)) => {
                        model[i].2 = !model[i].2;
                        if model[i].2 {
                            ledger.pins.insert(name);
                        } else {
                            ledger.pins.remove(&name);
                        }
                    }
                    (1, Some(i)) => {
                        model.remove(i);
                        ledger.pins.remove(&name);
                        ledger.remove(&name);
                    }
                    _ => {
                        let pinned = at.is_some_and(|i| model.remove(i).2);
                        let size = u64::from(seed % 10 + 1) << 20;
                        ledger.insert(name.clone(), size, UNIX_EPOCH + Duration::from_secs(step));
                        model.push((name, size, pinned));
                    }
                }
                assert_eq!(
                    ledger.over_budget(),
                    model.iter().map(|row| row.1).sum::<u64>() > 32 << 20
                );
                let order: Vec<_> = model.iter().filter(|row| !row.2).map(|row| row.0.clone()).collect();
                assert_eq!(ledger.candidates(), order);
            }
        }
    }
}
