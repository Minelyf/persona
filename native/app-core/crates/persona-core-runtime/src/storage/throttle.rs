//! `StateCache.swift`'s Throttle(first: 2s, gap: 60s). No timer, clock read or gap shared by different scopes.

use crate::wire::LaunchSnapshot;

#[derive(Default)]
pub(super) struct Throttle {
    pending: Option<(Option<i64>, LaunchSnapshot)>,
    last_write: Option<i64>,
}

fn deadline(now: i64, last_write: Option<i64>) -> i64 {
    let first = now.saturating_add(2);
    last_write.map_or(first, |last| first.max(last.saturating_add(60)))
}

impl Throttle {
    pub fn save(&mut self, clock: Option<i64>, snapshot: LaunchSnapshot) {
        if let Some((_, latest)) = &mut self.pending {
            *latest = snapshot;
            return;
        }
        // A snapshot can be older than the request. Only ticks establish time, never restored metadata.
        let due = clock.map(|now| deadline(now, self.last_write));
        self.pending = Some((due, snapshot));
    }

    pub fn ready(&mut self, now: Option<i64>, force: bool) -> Option<&LaunchSnapshot> {
        let (due, snapshot) = self.pending.as_mut()?;
        if !force {
            let now = now?;
            if now < *due.get_or_insert_with(|| deadline(now, self.last_write)) {
                return None;
            }
        }
        if let Some(now) = now {
            snapshot.saved_at_unix = now;
        }
        Some(snapshot)
    }

    /// Do not lose a pending snapshot on an interrupted write. The next tick or flush can retry it.
    pub fn saved(&mut self) {
        if let Some((_, snapshot)) = self.pending.take() {
            self.last_write = Some(snapshot.saved_at_unix);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn bounded_traces_match_a_remaining_delay_model() {
        // The oracle counts elapsed seconds rather than computing absolute deadlines. Enumerate bursts,
        // quiet gaps, background flushes and unsuccessful writes, including replacements before the deadline.
        for mut trace in 0..6usize.pow(6) {
            let mut throttle = Throttle::default();
            let (mut now, mut gap) = (100, 0_i64);
            let mut pending: Option<(i64, String)> = None;
            for step in 0..6 {
                let action = trace % 6;
                trace /= 6;
                if action == 0 {
                    let text = step.to_string();
                    throttle.save(
                        Some(now),
                        LaunchSnapshot {
                            sessions_json: text.clone(),
                            ..Default::default()
                        },
                    );
                    pending.get_or_insert((gap.max(2), String::new())).1 = text;
                    continue;
                }
                let elapsed = [0, 1, 2, 59, 0, 60][action];
                now += elapsed;
                gap = (gap - elapsed).max(0);
                if let Some((delay, _)) = &mut pending {
                    *delay -= elapsed;
                }
                let force = action == 4;
                let expected = pending.as_ref().filter(|(delay, _)| *delay <= 0 || force);
                let got = throttle.ready(Some(now), force);
                assert_eq!(
                    got.map(|s| (&s.sessions_json, s.saved_at_unix)),
                    expected.map(|(_, text)| (text, now))
                );
                if got.is_some() && action != 5 {
                    gap = 60;
                    pending = None;
                    throttle.saved();
                }
            }
        }
    }
}
