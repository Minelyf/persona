#!/bin/bash
# Run on a machine (a Mac in its login session, or Linux) to keep a resident personad node there (docs/server/server.md "Persistent node"):
#   ./scripts/deploy/node-launchd.sh install    # Mac: launchd agent com.persona.node; Linux: systemd user service persona-node;
#                                        # started at login / boot, restarted whenever it exits
#   ./scripts/deploy/node-launchd.sh restart    # after a new binary, now (ends the assistant's running conversations)
#   ./scripts/deploy/node-launchd.sh restart-idle  # after a new binary (deploy.sh does this): once no conversation is
#                                        # busy (SIGHUP to the node only; docs/operations/hub-restart.md "Chats not interrupted: hosting by the resident node")
#   ./scripts/deploy/node-launchd.sh uninstall  # back to the hub starting the node over ssh
# The hub keeps connecting over ssh as before; `personad node --stdio` relays to this node when it's running, so what
# the node starts runs in the login session and can read the login keychain. Set up for tailcat
# (`personad node tailcat init`), the resident node is also how the hub reaches the machine when ssh cannot.
set -euo pipefail
if [ -z "${_PERSONA_NODE_UNIT:-}" ]; then
  _env=$(python3 "$(dirname "${BASH_SOURCE[0]}")/../persona_identity.py" --shell --service node) || exit $?
  eval "$_env"; unset _env
fi
ROOT="$_PERSONA_STATE_DIR"
BIN="${_PERSONA_NODE_CANONICAL_BIN:-$_PERSONA_NODE_BIN}"
if [ ! -x "$BIN" ] && [ -x "$_PERSONA_NODE_BIN" ]; then
  BIN="$_PERSONA_NODE_BIN"
fi
xml_escape() {
  # Not ${value//&/...}: bash 3.2 (macOS /bin/bash) and 5.2 (patsub_replacement) read & and \ in the replacement differently.
  printf '%s' "$1" | LC_ALL=C sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g'
}
systemd_quote() {
  local value="$1"
  value="${value//\\/\\\\}"; value="${value//\"/\\\"}"; value="${value//%/%%}"
  printf '"%s"' "$value"
}

if [ "$(uname -s)" = Linux ]; then
  CANONICAL_BASE="${_PERSONA_NODE_CANONICAL_UNIT:-persona-node}"
  LEGACY_BASE="${_PERSONA_NODE_LEGACY_UNIT:-}"
  if [ -z "$LEGACY_BASE" ] && [ "$_PERSONA_NODE_UNIT" != "$CANONICAL_BASE" ]; then
    LEGACY_BASE="$_PERSONA_NODE_UNIT"
  fi
  UNIT="$_PERSONA_NODE_UNIT.service"
  CANONICAL_UNIT="$CANONICAL_BASE.service"
  UNIT_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
  UNIT_FILE="$UNIT_DIR/$UNIT"
  CANONICAL_FILE="$UNIT_DIR/$CANONICAL_UNIT"
  heal_linux_node() {
      [ -f "$CANONICAL_FILE" ] || return 0
      _HEAL_CHANGED=$(_HEAL_DIR="$UNIT_DIR" _HEAL_CANONICAL="$CANONICAL_BASE" _HEAL_LEGACY_LIST="${_PERSONA_NODE_LEGACY_UNITS:-}" python3 - <<'PY'
import os, re, shlex
from pathlib import Path
unit_dir = Path(os.environ['_HEAL_DIR'])
canonical = os.environ['_HEAL_CANONICAL']
legacy_bases = [name for name in os.environ.get('_HEAL_LEGACY_LIST', '').split() if name and name != canonical]
canon_svc = unit_dir / (canonical + '.service')
legacy_prefix = os.environ.get('_PERSONA_LEGACY_PREFIX', '')
legacy_daemon_bin = os.environ.get('_PERSONA_LEGACY_DAEMON_BIN', '')
legacy_link_bin = os.environ.get('_PERSONA_LEGACY_LINK_BIN', '')
known_env_suffixes = ('HOME', 'HUB_EDGE', 'HUB_SOCKET', 'SPLIT_PROGRAMS', 'LOCAL_NODE', 'NODE_PREVENT_IDLE_SLEEP')
dep_key = re.compile(r'^(\s*(?:After|Before|Wants|Requires|BindsTo|PartOf|Requisite|Upholds|Conflicts|Service)\s*=)(.*)$')
def replace_unit_token(val, old_token, new_token):
    return re.sub(r'(?<![A-Za-z0-9_.@-])' + re.escape(old_token) + r'(?![A-Za-z0-9_.@-])', new_token, val)
def scrub(text):
    for old_base in legacy_bases:
        text = replace_unit_token(text, old_base + '.service', canonical + '.service')
    env_pairs = [(legacy_prefix + s, 'PERSONA_' + s) for s in known_env_suffixes] if legacy_prefix else []
    bin_pairs = []
    if legacy_daemon_bin:
        bin_pairs.append((legacy_daemon_bin, 'personad'))
    if legacy_link_bin:
        bin_pairs.append((legacy_link_bin, 'persona-link'))
    present_canonical = set()
    lines = text.splitlines(keepends=True)
    for raw in lines:
        stripped = raw.strip()
        key, sep, val = stripped.partition('=')
        if sep and key.strip() == 'Environment':
            for _, new_k in env_pairs:
                if re.search(r'(?:^|[\s"\'])' + re.escape(new_k) + r'=', val):
                    present_canonical.add(new_k)
    out = []
    section = ''
    for raw in lines:
        stripped = raw.strip()
        if stripped.startswith('['):
            section = stripped
            out.append(raw)
            continue
        if section == '[Service]' and '=' in stripped and not stripped.startswith(('#', ';')):
            nl = '\r\n' if raw.endswith('\r\n') else ('\n' if raw.endswith('\n') else '')
            body = raw[:-len(nl)] if nl else raw
            kpart, _, vpart = body.partition('=')
            kname = kpart.strip()
            if kname == 'Environment' and env_pairs:
                drop_line = False
                for old_k, new_k in env_pairs:
                    if re.search(r'(?:^|[\s"\'])' + re.escape(old_k) + r'=', vpart):
                        try:
                            entries = shlex.split(vpart)
                        except ValueError:
                            entries = []
                        if len(entries) == 1 and entries[0].startswith(old_k + '=') and new_k in present_canonical:
                            drop_line = True
                            break
                        vpart = re.sub(r'(^|[\s"\'])' + re.escape(old_k) + r'(?==)', lambda m, nk=new_k: m.group(1) + nk, vpart)
                        present_canonical.add(new_k)
                if drop_line:
                    continue
                raw = kpart + '=' + vpart + nl
            elif kname == 'ExecStart' and bin_pairs:
                for old_b, new_b in bin_pairs:
                    vpart = re.sub(r'(/bin/)' + re.escape(old_b) + r'(?=[\s"\']|$)', r'\1' + new_b, vpart)
                raw = kpart + '=' + vpart + nl
        out.append(raw)
    return ''.join(out)
changed = False
if canon_svc.is_file() and not canon_svc.is_symlink():
    orig = canon_svc.read_text()
    updated = scrub(orig)
    if updated != orig:
        mode = canon_svc.lstat().st_mode & 0o777
        canon_svc.write_text(updated)
        os.chmod(canon_svc, mode)
        changed = True
dropin_dir = canon_svc.with_name(canon_svc.name + '.d')
if dropin_dir.is_dir():
    for conf in sorted(dropin_dir.glob('*.conf')):
        if conf.name == '90-persona-compat.conf' or conf.is_symlink():
            continue
        orig = conf.read_text()
        updated = scrub(orig)
        if updated != orig:
            mode = conf.lstat().st_mode & 0o777
            conf.write_text(updated)
            os.chmod(conf, mode)
            changed = True
healed = []
for old_base in legacy_bases:
    old_svc = unit_dir / (old_base + '.service')
    if old_svc.is_symlink():
        try:
            if os.path.samefile(old_svc, canon_svc):
                old_svc.unlink()
                healed.append(old_base)
                changed = True
        except OSError:
            pass
if healed:
    skip = {canonical + '.service'} | {b + '.service' for b in healed}
    for other in sorted(unit_dir.glob('*.service')):
        if other.name in skip or other.is_symlink():
            continue
        try:
            mode = other.lstat().st_mode & 0o777
            text = other.read_text()
        except OSError:
            continue
        out = []
        for line in text.splitlines(keepends=True):
            m = dep_key.match(line)
            if m:
                val = m.group(2)
                for old_base in healed:
                    val = replace_unit_token(val, old_base + '.service', canonical + '.service')
                line = m.group(1) + val + line[len(m.group(0)):]
            out.append(line)
        updated = ''.join(out)
        if updated != text:
            other.write_text(updated)
            os.chmod(other, mode)
if changed:
    print('1')
PY
)
      if [ "$_HEAL_CHANGED" = 1 ]; then
        systemctl --user daemon-reload >/dev/null 2>&1 || true
      fi
  }
  install_linux_node() {
      [ -x "$BIN" ] || { echo "no $BIN: deploy this machine first (scripts/deploy/deploy.sh)" >&2; exit 1; }
      mkdir -p "$UNIT_DIR" "$ROOT"
      # OOMPolicy= exists for services from systemd 243; omit on older releases.
      OOM_POLICY_LINE="OOMPolicy=continue"
      _sd_ver=$(systemctl --version 2>/dev/null | awk 'NR==1 && $1=="systemd" { print $2 }' || true)
      if [ -n "$_sd_ver" ] && [ "$_sd_ver" -gt 0 ] 2>/dev/null && [ "$_sd_ver" -lt 243 ]; then
        OOM_POLICY_LINE=""
      fi
      if [ -n "$LEGACY_BASE" ]; then
        LEGACY_UNIT="$LEGACY_BASE.service"
        LEGACY_FILE="$UNIT_DIR/$LEGACY_UNIT"
        # Preserve legacy unit content and custom drop-ins (*.service.d/*.conf) into persona-node.service,
        # scrub legacy unit references, known service env names, and daemon binary paths, and apply canonical
        # ExecStart/Environment via 90-persona-compat.conf.
        _MIGRATE_SRC="$LEGACY_FILE" _MIGRATE_DST="$CANONICAL_FILE" _MIGRATE_OLD="$LEGACY_BASE" _MIGRATE_NEW="$CANONICAL_BASE" python3 - <<'PY'
import os, re, shlex
from pathlib import Path
src = Path(os.environ['_MIGRATE_SRC'])
dst = Path(os.environ['_MIGRATE_DST'])
old_base = os.environ['_MIGRATE_OLD']
new_base = os.environ['_MIGRATE_NEW']
legacy_prefix = os.environ.get('_PERSONA_LEGACY_PREFIX', '')
legacy_daemon_bin = os.environ.get('_PERSONA_LEGACY_DAEMON_BIN', '')
legacy_link_bin = os.environ.get('_PERSONA_LEGACY_LINK_BIN', '')
known_env_suffixes = ('HOME', 'HUB_EDGE', 'HUB_SOCKET', 'SPLIT_PROGRAMS', 'LOCAL_NODE', 'NODE_PREVENT_IDLE_SLEEP')
def replace_unit_token(text, old_token, new_token):
    return re.sub(r'(?<![A-Za-z0-9_.@-])' + re.escape(old_token) + r'(?![A-Za-z0-9_.@-])', new_token, text)
def scrub(text):
    text = replace_unit_token(text, old_base + '.service', new_base + '.service')
    env_pairs = [(legacy_prefix + s, 'PERSONA_' + s) for s in known_env_suffixes] if legacy_prefix else []
    bin_pairs = []
    if legacy_daemon_bin:
        bin_pairs.append((legacy_daemon_bin, 'personad'))
    if legacy_link_bin:
        bin_pairs.append((legacy_link_bin, 'persona-link'))
    present_canonical = set()
    lines = text.splitlines(keepends=True)
    for raw in lines:
        stripped = raw.strip()
        key, sep, val = stripped.partition('=')
        if sep and key.strip() == 'Environment':
            for _, new_k in env_pairs:
                if re.search(r'(?:^|[\s"\'])' + re.escape(new_k) + r'=', val):
                    present_canonical.add(new_k)
    out = []
    section = ''
    for raw in lines:
        stripped = raw.strip()
        if stripped.startswith('['):
            section = stripped
            out.append(raw)
            continue
        if section == '[Service]' and '=' in stripped and not stripped.startswith(('#', ';')):
            nl = '\r\n' if raw.endswith('\r\n') else ('\n' if raw.endswith('\n') else '')
            body = raw[:-len(nl)] if nl else raw
            kpart, _, vpart = body.partition('=')
            kname = kpart.strip()
            if kname == 'Environment' and env_pairs:
                drop_line = False
                for old_k, new_k in env_pairs:
                    if re.search(r'(?:^|[\s"\'])' + re.escape(old_k) + r'=', vpart):
                        try:
                            entries = shlex.split(vpart)
                        except ValueError:
                            entries = []
                        if len(entries) == 1 and entries[0].startswith(old_k + '=') and new_k in present_canonical:
                            drop_line = True
                            break
                        vpart = re.sub(r'(^|[\s"\'])' + re.escape(old_k) + r'(?==)', lambda m, nk=new_k: m.group(1) + nk, vpart)
                        present_canonical.add(new_k)
                if drop_line:
                    continue
                raw = kpart + '=' + vpart + nl
            elif kname == 'ExecStart' and bin_pairs:
                for old_b, new_b in bin_pairs:
                    vpart = re.sub(r'(/bin/)' + re.escape(old_b) + r'(?=[\s"\']|$)', r'\1' + new_b, vpart)
                raw = kpart + '=' + vpart + nl
        out.append(raw)
    return ''.join(out)
old_d = src.with_name(src.name + '.d')
new_d = dst.with_name(dst.name + '.d')
if old_d.is_dir():
    new_d.mkdir(parents=True, exist_ok=True)
    for conf in sorted(old_d.glob('*.conf')):
        if conf.name == '90-persona-compat.conf':
            continue
        target = new_d / conf.name
        if not target.exists():
            target.write_text(scrub(conf.read_text()))
            os.chmod(target, conf.stat().st_mode & 0o777)
if src.exists():
    dst.write_text(scrub(src.read_text()))
    os.chmod(dst, src.stat().st_mode & 0o777)
PY
        TARGET_FILE="$CANONICAL_FILE.d/90-persona-compat.conf"
        mkdir -p "$(dirname "$TARGET_FILE")"
        cat > "$TARGET_FILE" <<UN
[Service]
ExecStart=
ExecStart=$(systemd_quote "${BIN//\$/\$\$}") node --attach
Environment=$(systemd_quote "PERSONA_HOME=$ROOT")
# The same PATH as the hub's unit (hub-systemd.sh): the node finds herdr, claude and the rest where a hub-started one did.
Environment=PATH=%h/.local/bin:%h/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin
Restart=always
RestartSec=10
${OOM_POLICY_LINE:+$OOM_POLICY_LINE
}MemoryLow=512M
CPUWeight=1000
IOWeight=1000
OOMScoreAdjust=100
StandardError=append:${ROOT//%/%%}/node-attach.log
UN
        if [ ! -f "$CANONICAL_FILE" ]; then
          cat > "$CANONICAL_FILE" <<UN
[Unit]
Description=Persona resident node (docs/server/server.md)
After=network-online.target

[Service]
ExecStart=
ExecStart=$(systemd_quote "${BIN//\$/\$\$}") node --attach
Environment=$(systemd_quote "PERSONA_HOME=$ROOT")
# The same PATH as the hub's unit (hub-systemd.sh): the node finds herdr, claude and the rest where a hub-started one did.
Environment=PATH=%h/.local/bin:%h/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin
Restart=always
RestartSec=10
${OOM_POLICY_LINE:+$OOM_POLICY_LINE
}MemoryLow=512M
CPUWeight=1000
IOWeight=1000
OOMScoreAdjust=100
StandardError=append:${ROOT//%/%%}/node-attach.log

[Install]
WantedBy=default.target
UN
          rm -f "$TARGET_FILE"
        fi
        rollback_legacy_node() {
          systemctl --user disable --now "$CANONICAL_UNIT" >/dev/null 2>&1 || true
          rm -f "$CANONICAL_FILE"
          rm -rf "$CANONICAL_FILE.d"
          systemctl --user daemon-reload >/dev/null 2>&1 || true
          systemctl --user enable --now "$LEGACY_UNIT" >/dev/null 2>&1 || true
          echo "node: failed to migrate $LEGACY_UNIT -> $CANONICAL_UNIT; rolled back to $LEGACY_UNIT" >&2
          exit 1
        }
        systemctl --user disable --now "$LEGACY_UNIT" >/dev/null 2>&1 || \
          systemctl --user stop "$LEGACY_UNIT" >/dev/null 2>&1 || true
        systemctl --user daemon-reload || rollback_legacy_node
        systemctl --user enable --now "$CANONICAL_UNIT" || rollback_legacy_node
        rm -f "$LEGACY_FILE"
        rm -rf "$LEGACY_FILE.d"
        # After canonical activation succeeds, rewrite sibling user units referencing the legacy node unit
        # (e.g. After=<legacy>.service) to the canonical unit without leaving a legacy symlink behind.
        _REWRITE_DIR="$UNIT_DIR" _REWRITE_OLD="$LEGACY_UNIT" _REWRITE_NEW="$CANONICAL_UNIT" python3 - <<'PY'
import os, re
from pathlib import Path
unit_dir = Path(os.environ['_REWRITE_DIR'])
old_unit, new_unit = os.environ['_REWRITE_OLD'], os.environ['_REWRITE_NEW']
dep_key = re.compile(r'^(\s*(?:After|Before|Wants|Requires|BindsTo|PartOf|Requisite|Upholds|Conflicts|Service)\s*=)(.*)$')
def replace_unit_token(val, old_token, new_token):
    return re.sub(r'(?<![A-Za-z0-9_.@-])' + re.escape(old_token) + r'(?![A-Za-z0-9_.@-])', new_token, val)
def rewrite_deps(text):
    out = []
    for line in text.splitlines(keepends=True):
        m = dep_key.match(line)
        if m:
            line = m.group(1) + replace_unit_token(m.group(2), old_unit, new_unit) + line[len(m.group(0)):]
        out.append(line)
    return ''.join(out)
for other in sorted(unit_dir.glob('*.service')):
    if other.name in (old_unit, new_unit) or other.is_symlink():
        continue
    try:
        mode = other.lstat().st_mode & 0o777
        text = other.read_text()
    except OSError:
        continue
    updated = rewrite_deps(text)
    if updated != text:
        other.write_text(updated)
        os.chmod(other, mode)
PY
        systemctl --user daemon-reload >/dev/null 2>&1 || true
        # Without linger the user's services stop when the last session ends (and do not start at boot).
        loginctl show-user "$(id -un)" -p Linger 2>/dev/null | grep -q yes ||
          echo "note: run 'sudo loginctl enable-linger $(id -un)' so it keeps running with nobody logged in" >&2
        echo "migrated $LEGACY_UNIT -> $CANONICAL_UNIT"
        echo "installed $CANONICAL_UNIT"
        return 0
      fi
      if [ -f "$CANONICAL_FILE" ]; then
        # Self-heal residual legacy alias symlinks and legacy env/binary references before refreshing the compat drop-in.
        heal_linux_node
        # Preserve an existing unit file (operator EnvironmentFile, credentials) via a pure [Service] drop-in.
        TARGET_FILE="$CANONICAL_FILE.d/90-persona-compat.conf"
        mkdir -p "$(dirname "$TARGET_FILE")"
        cat > "$TARGET_FILE" <<UN
[Service]
ExecStart=
ExecStart=$(systemd_quote "${BIN//\$/\$\$}") node --attach
Environment=$(systemd_quote "PERSONA_HOME=$ROOT")
# The same PATH as the hub's unit (hub-systemd.sh): the node finds herdr, claude and the rest where a hub-started one did.
Environment=PATH=%h/.local/bin:%h/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin
Restart=always
RestartSec=10
${OOM_POLICY_LINE:+$OOM_POLICY_LINE
}MemoryLow=512M
CPUWeight=1000
IOWeight=1000
OOMScoreAdjust=100
StandardError=append:${ROOT//%/%%}/node-attach.log
UN
      else
        cat > "$CANONICAL_FILE" <<UN
[Unit]
Description=Persona resident node (docs/server/server.md)
After=network-online.target

[Service]
ExecStart=
ExecStart=$(systemd_quote "${BIN//\$/\$\$}") node --attach
Environment=$(systemd_quote "PERSONA_HOME=$ROOT")
# The same PATH as the hub's unit (hub-systemd.sh): the node finds herdr, claude and the rest where a hub-started one did.
Environment=PATH=%h/.local/bin:%h/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin
Restart=always
RestartSec=10
${OOM_POLICY_LINE:+$OOM_POLICY_LINE
}MemoryLow=512M
CPUWeight=1000
IOWeight=1000
OOMScoreAdjust=100
StandardError=append:${ROOT//%/%%}/node-attach.log

[Install]
WantedBy=default.target
UN
      fi
      systemctl --user daemon-reload
      systemctl --user enable --now "$CANONICAL_UNIT"
      # Without linger the user's services stop when the last session ends (and do not start at boot).
      loginctl show-user "$(id -un)" -p Linger 2>/dev/null | grep -q yes ||
        echo "note: run 'sudo loginctl enable-linger $(id -un)' so it keeps running with nobody logged in" >&2
      echo "installed $CANONICAL_UNIT"
  }
  case "${1:-install}" in
    install)
      install_linux_node ;;
    restart)
      if [ -n "$LEGACY_BASE" ] && [ -x "$BIN" ]; then
        install_linux_node
      elif systemctl --user is-enabled "$UNIT" >/dev/null 2>&1; then
        heal_linux_node
        systemctl --user restart "$UNIT" && echo "restarted $UNIT"
      fi ;;
    restart-idle)
      # The node only: a signal to the whole unit would reach the conversations' claude processes too.
      # --kill-who=: systemd before 252 knows no other name (--kill-whom= is 252's), and later ones still read it.
      if [ -z "$LEGACY_BASE" ]; then
        heal_linux_node
      fi
      if systemctl --user is-active --quiet "$UNIT"; then
        systemctl --user kill -s HUP --kill-who=main "$UNIT" && echo "$UNIT restarts once no conversation is busy"
        if [ -n "$LEGACY_BASE" ]; then
          echo "note: $UNIT is active under a legacy service name; run 'scripts/deploy/node-launchd.sh restart' (or 'install') when idle to migrate to $CANONICAL_UNIT" >&2
        fi
      elif [ -n "$LEGACY_BASE" ] && [ -x "$BIN" ]; then
        install_linux_node
      fi ;;
    uninstall)
      systemctl --user disable --now "$UNIT" 2>/dev/null || true
      # Also clean any compatibility alias symlinks pointing to this unit file so uninstall leaves no dangling link.
      for candidate in "$UNIT_DIR"/*.service; do
        [ -L "$candidate" ] || continue
        if [ "$candidate" -ef "$UNIT_FILE" ]; then
          rm -f "$candidate"
        fi
      done
      rm -f "$UNIT_FILE" "$UNIT_FILE.d/90-persona-compat.conf" "$ROOT/node-attach.sock"
      rmdir "$UNIT_FILE.d" 2>/dev/null || true
      systemctl --user daemon-reload 2>/dev/null || true
      echo "removed $UNIT" ;;
    *) echo "usage: $0 [install|restart|restart-idle|uninstall]" >&2; exit 2 ;;
  esac
  exit 0
fi

CANONICAL_LABEL="${_PERSONA_NODE_CANONICAL_LABEL:-com.persona.node}"
LEGACY_LABEL="${_PERSONA_NODE_LEGACY_LABEL:-}"
if [ -z "$LEGACY_LABEL" ] && [ "$_PERSONA_NODE_LABEL" != "$CANONICAL_LABEL" ]; then
  LEGACY_LABEL="$_PERSONA_NODE_LABEL"
fi
LABEL="$_PERSONA_NODE_LABEL"
PLIST="$HOME/Library/LaunchAgents/$LABEL.plist"
CANONICAL_PLIST="$HOME/Library/LaunchAgents/$CANONICAL_LABEL.plist"
# ProcessType Interactive: without it launchd throttles the node and the claude it starts like a background job, and
# claude may not start in time (#5944). It grants no privacy (TCC) permission. `personad node doctor --fix` adds it to
# a plist written before.
DOMAIN="gui/$(id -u)"
install_darwin_node() {
    [ -x "$BIN" ] || { echo "no $BIN: deploy this machine first (scripts/deploy/deploy.sh)" >&2; exit 1; }
    mkdir -p "$HOME/Library/LaunchAgents" "$ROOT"
    cat > "$CANONICAL_PLIST.new" <<PL
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>$CANONICAL_LABEL</string>
  <key>ProgramArguments</key><array><string>$(xml_escape "$BIN")</string><string>node</string><string>--attach</string></array>
  <key>EnvironmentVariables</key><dict>
    <key>PERSONA_HOME</key><string>$(xml_escape "$ROOT")</string>
  </dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>10</integer>
  <key>ProcessType</key><string>Interactive</string>
  <key>StandardErrorPath</key><string>$(xml_escape "$ROOT/node-attach.log")</string>
</dict></plist>
PL
    python3 - "$CANONICAL_PLIST" "$PLIST" "${_PERSONA_LEGACY_PREFIX:-}" <<'PY'
import os, plistlib, sys
target_path, source_path, legacy_prefix = sys.argv[1:4]
with open(target_path + '.new', 'rb') as source:
    updated = plistlib.load(source)
existing_path = source_path if os.path.exists(source_path) else target_path
if os.path.exists(existing_path):
    with open(existing_path, 'rb') as source:
        original = plistlib.load(source)
    values = dict(original.get('EnvironmentVariables') or {})
    if legacy_prefix:
        for suffix in ('HOME', 'NODE_PREVENT_IDLE_SLEEP', 'HUB_EDGE', 'HUB_SOCKET', 'SPLIT_PROGRAMS', 'LOCAL_NODE'):
            old_k = legacy_prefix + suffix
            new_k = 'PERSONA_' + suffix
            if old_k in values:
                if new_k not in values:
                    values[new_k] = values[old_k]
                del values[old_k]
    values.update(updated['EnvironmentVariables'])
    original.update(updated)
    original['EnvironmentVariables'] = values
    updated = original
key = 'PERSONA_NODE_PREVENT_IDLE_SLEEP'
if key in os.environ:
    mode = os.environ[key]
    if mode not in ('0', '1'):
        raise SystemExit(f'{key} must be 0 or 1')
    updated['EnvironmentVariables'][key] = mode
with open(target_path + '.new', 'wb') as target:
    plistlib.dump(updated, target)
os.replace(target_path + '.new', target_path)
PY
    if [ -n "$LEGACY_LABEL" ]; then
      launchctl bootout "$DOMAIN/$LEGACY_LABEL" 2>/dev/null || true
      if ! launchctl bootstrap "$DOMAIN" "$CANONICAL_PLIST"; then
        rm -f "$CANONICAL_PLIST"
        launchctl bootstrap "$DOMAIN" "$PLIST" 2>/dev/null || true
        echo "node: failed to migrate $LEGACY_LABEL -> $CANONICAL_LABEL; rolled back to $LEGACY_LABEL" >&2
        exit 1
      fi
      rm -f "$PLIST"
      echo "migrated $LEGACY_LABEL -> $CANONICAL_LABEL"
      echo "installed $CANONICAL_LABEL"
    else
      launchctl bootout "$DOMAIN/$CANONICAL_LABEL" 2>/dev/null || true
      launchctl bootstrap "$DOMAIN" "$CANONICAL_PLIST"
      echo "installed $CANONICAL_LABEL"
    fi
}
case "${1:-install}" in
  install)
    install_darwin_node ;;
  restart)
    if [ -n "$LEGACY_LABEL" ] && [ -x "$BIN" ]; then
      install_darwin_node
    elif launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1; then
      launchctl kickstart -k "$DOMAIN/$LABEL" && echo "restarted $LABEL"
    fi ;;
  restart-idle)
    if launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1; then
      launchctl kill SIGHUP "$DOMAIN/$LABEL" && echo "$LABEL restarts once no conversation is busy"
      if [ -n "$LEGACY_LABEL" ]; then
        echo "note: $LABEL is active under a legacy launchd label; run 'scripts/deploy/node-launchd.sh restart' (or 'install') when idle to migrate to $CANONICAL_LABEL" >&2
      fi
    elif [ -n "$LEGACY_LABEL" ] && [ -x "$BIN" ]; then
      install_darwin_node
    fi ;;
  uninstall)
    launchctl bootout "$DOMAIN/$LABEL" 2>/dev/null || true
    rm -f "$PLIST" "$ROOT/node-attach.sock"
    echo "removed $LABEL" ;;
  *) echo "usage: $0 [install|restart|restart-idle|uninstall]" >&2; exit 2 ;;
esac
