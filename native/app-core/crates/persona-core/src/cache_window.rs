//! Apple's `ChatCache.tail(_:turns: 2)` over reducer items. Metadata is only a projection; it never replaces the
//! original JSON. See `spec/fixtures/cache-window/README.md` for the independent reference and the size policy.

use std::{borrow::Cow, collections::HashMap, sync::Arc};

use crate::item::{Item, Raw};
use crate::transport::seen::{Seen, keyed};
use crate::turns::{leading_context_stripped, protects_user, supervision_template};

pub const MAX_CHAT_BYTES: usize = 6 << 20;

keyed! {
    struct WindowFields<'a> {
        queued = "queued": Seen<bool>,
        wake = "wake": Seen<bool>,
        injected = "injected": Raw<'a>,
        client = "client_msg_id": Seen<Cow<'a, str>>,
        from = "from": Seen<Cow<'a, str>>,
        text = "text": Seen<Cow<'a, str>>,
        tool = "tool_name": Seen<Cow<'a, str>>,
        task = "task": Raw<'a>,
    }
}

keyed! {
    struct Task<'a> {
        kind = "kind": Seen<Cow<'a, str>>,
        call = "tool_use_id": Seen<Cow<'a, str>>,
    }
}

impl WindowFields<'_> {
    fn injected(&self) -> bool {
        let text = match &self.text {
            Seen::Value(value) => value.as_ref(),
            _ => "",
        };
        if protects_user(text) {
            return false;
        }
        if self.injected.0.is_some_and(|v| v.get().starts_with('{')) {
            return true;
        }
        !matches!(self.client, Seen::Value(_)) && !matches!(self.from, Seen::Value(_)) && automatic_prompt(text)
    }
}

/// The unmarked, older-hub forms in `Injected.compute`. These literals match protocol data, not display text.
fn automatic_prompt(text: &str) -> bool {
    let text = leading_context_stripped(text);
    let (head, body) = text.split_once('\n').unwrap_or((text, ""));
    if supervision_template(text) || head.starts_with("⚠️ 运行你的 node 刚重启过") {
        return true;
    }
    if let Some(rest) = head.strip_prefix("🔔 任务「") {
        return body.contains("这是 Persona 的任务通知")
            && rest.match_indices('」').any(|(i, delimiter)| {
                let suffix = &rest[i + delimiter.len()..];
                i > 0
                    && ["做完了", "在等用户", "被模型服务出错打断了", "没开起来"]
                        .iter()
                        .any(|state| {
                            suffix.strip_prefix(state).is_some_and(|tail| {
                                tail.is_empty()
                                    || tail
                                        .strip_prefix('（')
                                        .and_then(|s| s.strip_suffix('）'))
                                        .is_some_and(|s| !s.is_empty())
                            })
                        })
            });
    }
    if let Some(rest) = head.strip_prefix("⏰（Persona 叫醒你，第 ") {
        return rest
            .split_once(" 次）你上一轮停下时说在等「")
            .is_some_and(|(n, wait)| !n.is_empty() && n.bytes().all(|b| b.is_ascii_digit()) && wait.contains('」'));
    }
    head.strip_prefix("⏰ ")
        .and_then(|s| s.strip_suffix('）'))
        .is_some_and(|s| {
            s.rsplit_once('（').is_some_and(|(title, reason)| {
                !title.is_empty()
                    && (matches!(reason, "你之前安排的跟进" | "定时任务")
                        || reason
                            .strip_prefix("定时任务，每 ")
                            .is_some_and(|s| !s.is_empty() && !s.contains('）')))
            })
        })
}

/// Retain complete, committed lines only. A fold that straddles the watermark also rolls back the cursor,
/// including when its retained plan starts earlier than its own sequence. This can expose another crossing fold.
pub fn committed(items: &[Arc<Item>], mut covered: i64) -> (&[Arc<Item>], i64) {
    loop {
        let mut next = covered;
        for item in items {
            if let Some(fold) = &item.fold
                && item.fold_start() <= covered
                && fold.through_seq.max(item.seq) > covered
            {
                next = next.min(item.fold_start().saturating_sub(1).max(0));
            }
        }
        if next == covered {
            let end = items
                .iter()
                .position(|item| item.seq > covered || item.fold.as_ref().is_some_and(|f| f.through_seq > covered))
                .unwrap_or(items.len());
            return (&items[..end], covered);
        }
        covered = next;
    }
}

/// A contiguous suffix, not just the selected questions and reports. Walking reports in reverse includes
/// dependencies in any exchange pulled back into the window by a later report.
pub fn tail(items: &[Arc<Item>]) -> &[Arc<Item>] {
    let (mut start, mut last_question, mut launch_input) = (0, 0, 0);
    let mut launches = HashMap::new();
    let mut reports = Vec::new();
    for (index, item) in items.iter().enumerate() {
        // Legacy positional cache items have no additional fields. Use the same first-key reader as Item for
        // objects, even for fields (such as `task`) not needed by continuity.
        let fields: WindowFields<'_> = serde_json::from_str(item.json()).unwrap_or_default();
        if item.role == "user" && !matches!(fields.queued, Seen::Value(true)) {
            if item.kind == "text" && !fields.injected() {
                launch_input = index;
                if !matches!(fields.wake, Seen::Value(true)) {
                    start = last_question;
                    last_question = index;
                }
            } else if item.kind == "image" && item.tool_use_id.is_none() {
                launch_input = index;
            }
        }
        if item.kind == "tool_use"
            && matches!(fields.tool, Seen::Value(ref name) if matches!(name.as_ref(), "Task" | "Agent"))
            && let Some(call) = item.tool_use_id.as_deref()
        {
            launches.insert(call, launch_input);
        }
        if let Some(raw) = fields.task.0
            && let Ok(task) = serde_json::from_str::<Task<'_>>(raw.get())
            && matches!(task.kind, Seen::Value(ref kind) if kind == "agent")
            && let Some(call) = item
                .tool_use_id
                .as_deref()
                .map(Cow::Borrowed)
                .or_else(|| task.call.optional("tool_use_id").ok().flatten())
        {
            reports.push((index, call));
        }
    }
    for (index, call) in reports.into_iter().rev() {
        if index < start {
            break;
        }
        if let Some(&launch) = launches.get(call.as_ref()) {
            start = start.min(launch);
        }
    }
    while start > 0 && items[start - 1].seq == items[start].seq {
        start -= 1;
    }
    &items[start..]
}

/// Raw records cannot be redacted and reserialized without altering repeated keys. Decline a whole candidate
/// instead of making a gap or persisting a private extension view. Only the disk path uses this check.
pub fn may_persist(window: &[Arc<Item>]) -> bool {
    window.iter().all(|item| {
        let raw = item.json();
        // Check all copies (including escaped keys), not just the one the renderer sees. Older positional
        // records have no text or tool views outside their optional fold.
        if !raw.contains("\\u") && !raw.contains("tool_views") && !raw.contains("```") && !raw.contains("~~~") {
            return true;
        }
        if raw.starts_with('[') {
            return public_view(raw, 0);
        }
        all_fields(raw, |name, value| match name {
            "tool_views" | "fold" => public_view(value, 0),
            "text" if item.role == "assistant" && value.starts_with('"') => {
                serde_json::from_str::<String>(value).is_ok_and(|text| public_cards(&text))
            }
            _ => true,
        })
    })
}

/// Visit every key, including repeats, without constructing a last-value-wins JSON object.
fn all_fields(raw: &str, allowed: impl Fn(&str, &str) -> bool) -> bool {
    use serde::de::{Deserializer, MapAccess, Visitor};
    struct Check<F>(F);
    impl<'de, F: Fn(&str, &str) -> bool> Visitor<'de> for Check<F> {
        type Value = bool;
        fn expecting(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
            f.write_str("a cacheable object")
        }
        fn visit_map<A: MapAccess<'de>>(self, mut map: A) -> Result<bool, A::Error> {
            while let Some((key, value)) = map.next_entry::<String, &serde_json::value::RawValue>()? {
                if !(self.0)(&key, value.get()) {
                    return Ok(false);
                }
            }
            Ok(true)
        }
    }
    serde_json::Deserializer::from_str(raw)
        .deserialize_map(Check(allowed))
        .unwrap_or(false)
}

/// The input is one validated JSON value. Do not recurse unboundedly on opaque host data.
fn public_view(raw: &str, depth: u8) -> bool {
    if depth > 64 {
        return false;
    }
    match raw.as_bytes().first() {
        Some(b'[') => serde_json::from_str::<Vec<&serde_json::value::RawValue>>(raw)
            .is_ok_and(|list| list.iter().all(|v| public_view(v.get(), depth + 1))),
        Some(b'{') => all_fields(raw, |name, value| {
            if name == "no_cache" && value == "true" {
                return false;
            }
            if name == "copy"
                && value.starts_with('{')
                && !all_fields(value, |key, v| key != "sensitive" || v != "true")
            {
                return false;
            }
            public_view(value, depth + 1)
        }),
        _ => true,
    }
}

fn public_cards(text: &str) -> bool {
    use crate::apple_text::trim_whitespaces;
    let mut lines = text.split(['\n', '\r', '\u{b}', '\u{c}', '\u{0085}', '\u{2028}', '\u{2029}']);
    while let Some(line) = lines.next() {
        let opening = line.trim_start_matches(' ');
        if line.len() - opening.len() > 3 {
            continue;
        }
        let Some(ch @ ('`' | '~')) = opening.chars().next() else {
            continue;
        };
        let run = opening.chars().take_while(|c| *c == ch).count();
        let info = trim_whitespaces(&opening[run..]);
        if run < 3 || (ch == '`' && info.contains('`')) {
            continue;
        }
        let lang = info.split([' ', '\t']).next().unwrap_or_default();
        let is_card = lang.eq_ignore_ascii_case("persona-view") || lang.eq_ignore_ascii_case("persona-card");
        let mut body = String::new();
        // Track ordinary code fences too: a Markdown example of a card is not an actual view.
        loop {
            let Some(line) = lines.next() else { return !is_card };
            let closing = line.trim_start_matches(' ');
            let trimmed = trim_whitespaces(closing);
            if line.len() - closing.len() <= 3 && trimmed.len() >= run && trimmed.chars().all(|c| c == ch) {
                break;
            }
            if is_card {
                body.push_str(line);
                body.push('\n');
            }
        }
        if !is_card {
            continue;
        }
        let Ok(view) = serde_json::from_str::<&serde_json::value::RawValue>(&body) else {
            return false;
        };
        if !public_view(view.get(), 0) {
            return false;
        }
    }
    true
}

/// `overhead` is the encoded file size excluding the contents of the items string. Compute the size before
/// copying large images. Drop image items once, and never truncate the remaining text or re-encode an item.
pub fn items_json(window: &[Arc<Item>], overhead: usize) -> String {
    let length = window.iter().map(|i| i.json().len()).sum::<usize>() + window.len().saturating_sub(1) + 2;
    let drop_images = length.saturating_add(overhead) > MAX_CHAT_BYTES;
    let capacity = if drop_images {
        window
            .iter()
            .filter(|i| i.kind != "image")
            .map(|i| i.json().len() + 1)
            .sum::<usize>()
            + 2
    } else {
        length
    };
    let mut json = String::with_capacity(capacity);
    json.push('[');
    for item in window {
        if drop_images && item.kind == "image" {
            continue;
        }
        if json.len() > 1 {
            json.push(',');
        }
        json.push_str(item.json());
    }
    json.push(']');
    json
}
