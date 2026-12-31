//! A scope is a host-selected directory, not a path assembled from an untrusted chat or scope ID. Only the
//! worker owns it. A directory lease also fences a second runtime while the first one finishes shutting down.

use std::fs::{self, File};
use std::io::{self, ErrorKind, Read, Write};
use std::path::{Path, PathBuf};

use persona_core::cache_format::{self, Kind};
use serde::{Deserialize, Serialize};

use super::ledger::Ledger;
use crate::wire;

const MANIFEST: &str = "manifest.json";
pub(super) const LAUNCH: &str = "snapshot.bin";
const ENVELOPE_VERSION: u32 = 1;
// Bound allocations on restore even for a sparse or damaged cache. This is not the image fallback threshold.
const MAX_READ: u64 = 64 << 20;
// v1: raw JSON, two questions with referenced launches, committed cursors and one image fallback.
const CONTENT_VERSION: u32 = 1;

#[derive(Deserialize, Serialize)]
struct Manifest {
    scope: String,
    envelope_version: u32,
    content_version: u32,
    created_by: String,
}

pub(super) struct Disk {
    id: String,
    root: PathBuf,
    lease: File,
    pub ledger: Ledger,
}

fn foreign() -> io::Error {
    ErrorKind::InvalidData.into()
}

/// Never follow a symlink in the cache layout, including a left-over temporary file.
fn regular(path: &Path) -> io::Result<bool> {
    match path.symlink_metadata() {
        Ok(meta) if meta.is_file() => Ok(true),
        Ok(_) => Err(foreign()),
        Err(e) if e.kind() == ErrorKind::NotFound => Ok(false),
        Err(e) => Err(e),
    }
}

fn directory(path: &Path) -> io::Result<File> {
    if !path.symlink_metadata()?.is_dir() {
        return Err(foreign());
    }
    File::open(path)
}

fn manifest(path: &Path, id: &str) -> io::Result<Option<Manifest>> {
    if !regular(path)? {
        return Ok(None);
    }
    let mut bytes = Vec::new();
    File::open(path)?.take(64 * 1024 + 1).read_to_end(&mut bytes)?;
    if bytes.len() > 64 * 1024 {
        return Err(foreign());
    }
    let manifest: Manifest = serde_json::from_slice(&bytes).map_err(|_| foreign())?;
    if manifest.scope != id
        || manifest.envelope_version != ENVELOPE_VERSION
        || manifest.content_version > CONTENT_VERSION
    {
        return Err(foreign());
    }
    Ok(Some(manifest))
}

fn remove_file(path: &Path) -> io::Result<()> {
    if regular(path)? {
        fs::remove_file(path)?;
    }
    Ok(())
}

/// The target remains untouched until all bytes have reached the temporary file and it has been synced.
fn atomic(path: &Path, header: &[u8], payload: &[u8]) -> io::Result<()> {
    let parent = directory(path.parent().ok_or_else(foreign)?)?;
    regular(path)?;
    let tmp = path.with_added_extension("tmp");
    // The exclusive lease makes a regular leftover ours, even after a failed cleanup in this process.
    remove_file(&tmp)?;
    let mut file = File::create_new(&tmp)?;
    let result = (|| {
        file.write_all(header)?;
        file.write_all(payload)?;
        file.sync_all()?;
        drop(file);
        fs::rename(&tmp, path)?;
        parent.sync_all()
    })();
    if result.is_err() {
        let _ = fs::remove_file(tmp);
    }
    result
}

fn chat_name(name: &str) -> bool {
    name.strip_suffix(".bin").is_some_and(|stem| {
        stem.contains("__")
            && stem
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'_' | b'-'))
    })
}

impl Disk {
    pub fn open(id: String, root: PathBuf) -> io::Result<Self> {
        if !root.is_absolute()
            || root.file_name().is_none()
            || root.components().any(|part| part == std::path::Component::ParentDir)
            || id.len() > 4096
        {
            return Err(foreign());
        }
        fs::create_dir_all(&root)?;
        let lease = directory(&root)?;
        lease.try_lock()?;
        let path = root.join(MANIFEST);
        let old = manifest(&path, &id)?;
        // The only recoverable pre-manifest crash is the first manifest write. Never adopt even an empty
        // chats/ folder or clean anyone else's temporary files without proving ownership first.
        if old.is_none() {
            for entry in fs::read_dir(&root)? {
                if entry?.file_name() != "manifest.json.tmp" {
                    return Err(foreign());
                }
            }
        }
        remove_file(&path.with_added_extension("tmp"))?;
        let invalidate = old.as_ref().is_some_and(|m| m.content_version != CONTENT_VERSION);
        let mut disk = Self {
            id,
            root,
            lease,
            ledger: Ledger::default(),
        };
        if old.is_some() {
            remove_file(&disk.root.join("snapshot.bin.tmp"))?;
            if invalidate {
                remove_file(&disk.root.join(LAUNCH))?;
            }
            disk.scan_chats(invalidate)?;
        }
        // Publish the new version last: interruption during invalidation must repeat the drop, not expose old bytes.
        if old.is_none() || invalidate {
            let bytes = serde_json::to_vec(&Manifest {
                scope: disk.id.clone(),
                envelope_version: ENVELOPE_VERSION,
                content_version: CONTENT_VERSION,
                created_by: env!("CARGO_PKG_VERSION").to_owned(),
            })?;
            atomic(&path, &[], &bytes)?;
        }
        disk.ensure_chats()?;
        disk.evict()?;
        Ok(disk)
    }

    fn ensure_chats(&mut self) -> io::Result<()> {
        let chats = self.root.join("chats");
        match fs::create_dir(&chats) {
            Ok(()) => {
                self.ledger.purged();
                self.lease.sync_all()
            }
            Err(e) if e.kind() == ErrorKind::AlreadyExists => directory(&chats).map(drop),
            Err(e) => Err(e),
        }
    }

    /// Build the ledger once, not once per frame or write. A purged cache directory is a cold start.
    fn scan_chats(&mut self, invalidate: bool) -> io::Result<()> {
        let chats = self.root.join("chats");
        let dir = match directory(&chats) {
            Err(e) if e.kind() == ErrorKind::NotFound => return Ok(()),
            dir => dir?,
        };
        for entry in fs::read_dir(chats)? {
            let entry = entry?;
            if !entry.file_type()?.is_file() {
                continue;
            }
            let Ok(name) = entry.file_name().into_string() else {
                continue;
            };
            if name.strip_suffix(".tmp").is_some_and(chat_name) || (invalidate && chat_name(&name)) {
                fs::remove_file(entry.path())?;
            } else if chat_name(&name) {
                self.ledger.load(name, &entry.metadata()?);
            }
        }
        if invalidate {
            dir.sync_all()?;
        }
        Ok(())
    }

    pub fn owns(&self, path: &str) -> bool {
        self.root == Path::new(path) && self.check_owner().is_ok()
    }

    fn check_owner(&self) -> io::Result<()> {
        let meta = self.root.symlink_metadata()?;
        if !meta.is_dir() {
            return Err(foreign());
        }
        #[cfg(unix)]
        {
            use std::os::unix::fs::MetadataExt;
            let leased = self.lease.metadata()?;
            if (leased.dev(), leased.ino()) != (meta.dev(), meta.ino()) {
                return Err(foreign());
            }
        }
        let current = manifest(&self.root.join(MANIFEST), &self.id)?.ok_or_else(foreign)?;
        if current.content_version != CONTENT_VERSION {
            return Err(foreign());
        }
        Ok(())
    }

    fn prepare(&mut self, kind: Kind) -> io::Result<()> {
        // The OS can purge a live Caches directory. Only recreate a missing root, never adopt a replacement
        // or an existing directory that lost its manifest. RemoveScope drops this lease and all queued work.
        if !self.root.try_exists()? {
            let mut fresh = Self::open(self.id.clone(), self.root.clone())?;
            fresh.ledger.pins = std::mem::take(&mut self.ledger.pins);
            *self = fresh;
        }
        self.check_owner()?;
        if kind == Kind::Chat {
            self.ensure_chats()?;
        }
        Ok(())
    }

    fn path(&self, kind: Kind, name: &str) -> PathBuf {
        match kind {
            Kind::Launch => self.root.join(LAUNCH),
            Kind::Chat => self.root.join("chats").join(name),
        }
    }

    pub fn write(&mut self, kind: Kind, name: &str, value: &impl Serialize) -> io::Result<()> {
        self.prepare(kind)?;
        let path = self.path(kind, name);
        let size = bincode::serialized_size(value).map_err(|_| foreign())?;
        if size > MAX_READ - cache_format::HEADER_LEN as u64 {
            return Err(foreign());
        }
        let bytes = wire::encode(value);
        atomic(&path, &cache_format::encode_header(kind, &bytes), &bytes)?;
        // The replacement is durable. Housekeeping failure must not undo the throttle or retry this write.
        if kind == Kind::Chat {
            if File::open(&path)
                .and_then(|file| self.ledger.touch(name, &file))
                .is_err()
            {
                super::diagnostic("chat accounting");
            }
            if self.evict().is_err() {
                super::diagnostic("eviction");
            }
        }
        if remove_file(&path.with_added_extension("corrupt-1")).is_err() {
            super::diagnostic("quarantine cleanup");
        }
        Ok(())
    }

    /// A verified replacement with no committed data or an uncacheable view invalidates an older history.
    pub fn discard_chat(&mut self, name: &str) -> io::Result<()> {
        self.prepare(Kind::Chat)?;
        let path = self.path(Kind::Chat, name);
        if regular(&path)? {
            fs::remove_file(path)?;
            directory(&self.root.join("chats"))?.sync_all()?;
        }
        self.ledger.remove(name);
        Ok(())
    }

    /// A bad envelope, bincode value or item list takes the same quarantine path. An OS error is not evidence
    /// of corruption (for example before device unlock). Only the kind and a fixed code may reach diagnostics.
    pub fn read<T>(
        &mut self,
        kind: Kind,
        name: &str,
        parse: impl FnOnce(&[u8]) -> Result<T, &'static str>,
    ) -> io::Result<Option<T>> {
        self.prepare(kind)?;
        let path = self.path(kind, name);
        if !regular(&path)? {
            self.ledger.remove(name);
            return Ok(None);
        }
        let file = File::open(&path)?;
        let size = file.metadata()?.len();
        let mut bytes = Vec::new();
        let decoded = if size > MAX_READ {
            Err("oversized")
        } else {
            (&file).take(MAX_READ + 1).read_to_end(&mut bytes)?;
            cache_format::decode(kind, &bytes)
                .map_err(|fault| match fault {
                    cache_format::Fault::Magic => "magic",
                    cache_format::Fault::Kind => "kind",
                    cache_format::Fault::Truncated => "truncated",
                    cache_format::Fault::Checksum => "checksum",
                })
                .and_then(parse)
        };
        match decoded {
            Ok(value) => {
                if kind == Kind::Chat {
                    self.ledger.touch(name, &file)?;
                }
                Ok(Some(value))
            }
            Err(code) => {
                let _ = writeln!(io::stderr(), "cache {kind:?}: {code}");
                // A single replaceable slot per target bounds repeated failures, even across launches.
                let quarantine = path.with_added_extension("corrupt-1");
                regular(&quarantine)?;
                fs::rename(&path, quarantine)?;
                self.ledger.remove(name);
                directory(path.parent().ok_or_else(foreign)?)?.sync_all()?;
                Ok(None)
            }
        }
    }

    pub fn evict(&mut self) -> io::Result<()> {
        if !self.ledger.over_budget() {
            return Ok(());
        }
        self.check_owner()?;
        let dir = directory(&self.root.join("chats"))?;
        for name in self.ledger.candidates() {
            if !self.ledger.over_budget() {
                break;
            }
            remove_file(&self.path(Kind::Chat, &name))?;
            self.ledger.remove(&name);
        }
        dir.sync_all()
    }
}
