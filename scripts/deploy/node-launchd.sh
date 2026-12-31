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
  case "${1:-install}" in
    install)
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
        # rewrite references to the legacy unit name, and apply canonical ExecStart/Environment via 90-persona-compat.conf.
        _MIGRATE_SRC="$LEGACY_FILE" _MIGRATE_DST="$CANONICAL_FILE" _MIGRATE_OLD="$LEGACY_BASE" _MIGRATE_NEW="$CANONICAL_BASE" python3 - <<'PY'
import os
from pathlib import Path
src = Path(os.environ['_MIGRATE_SRC'])
dst = Path(os.environ['_MIGRATE_DST'])
old_base = os.environ['_MIGRATE_OLD']
new_base = os.environ['_MIGRATE_NEW']
def rewrite(text):
    return text.replace(old_base + '.service', new_base + '.service')
old_d = src.with_name(src.name + '.d')
new_d = dst.with_name(dst.name + '.d')
if old_d.is_dir():
    new_d.mkdir(parents=True, exist_ok=True)
    for conf in sorted(old_d.glob('*.conf')):
        if conf.name == '90-persona-compat.conf':
            continue
        target = new_d / conf.name
        if not target.exists():
            target.write_text(rewrite(conf.read_text()))
if src.exists():
    dst.write_text(rewrite(src.read_text()))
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
        ln -s "$CANONICAL_UNIT" "$LEGACY_FILE"
        systemctl --user daemon-reload >/dev/null 2>&1 || true
        # Without linger the user's services stop when the last session ends (and do not start at boot).
        loginctl show-user "$(id -un)" -p Linger 2>/dev/null | grep -q yes ||
          echo "note: run 'sudo loginctl enable-linger $(id -un)' so it keeps running with nobody logged in" >&2
        echo "migrated $LEGACY_UNIT -> $CANONICAL_UNIT"
        echo "installed $CANONICAL_UNIT"
        exit 0
      fi
      if [ -f "$CANONICAL_FILE" ]; then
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
      echo "installed $CANONICAL_UNIT" ;;
    restart)
      if systemctl --user is-enabled "$UNIT" >/dev/null 2>&1; then systemctl --user restart "$UNIT" && echo "restarted $UNIT"; fi ;;
    restart-idle)
      # The node only: a signal to the whole unit would reach the conversations' claude processes too.
      # --kill-who=: systemd before 252 knows no other name (--kill-whom= is 252's), and later ones still read it.
      if systemctl --user is-active --quiet "$UNIT"; then
        systemctl --user kill -s HUP --kill-who=main "$UNIT" && echo "$UNIT restarts once no conversation is busy"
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
case "${1:-install}" in
  install)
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
    python3 - "$CANONICAL_PLIST" "$PLIST" "${_PERSONA_LEGACY_HOME_KEY:-}" <<'PY'
import os, plistlib, sys
target_path, source_path, legacy_home = sys.argv[1:4]
with open(target_path + '.new', 'rb') as source:
    updated = plistlib.load(source)
existing_path = source_path if os.path.exists(source_path) else target_path
if os.path.exists(existing_path):
    with open(existing_path, 'rb') as source:
        original = plistlib.load(source)
    values = dict(original.get('EnvironmentVariables') or {})
    if legacy_home and legacy_home in values:
        del values[legacy_home]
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
    fi ;;
  restart)
    if launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1; then launchctl kickstart -k "$DOMAIN/$LABEL" && echo "restarted $LABEL"; fi ;;
  restart-idle)
    if launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1; then launchctl kill SIGHUP "$DOMAIN/$LABEL" && echo "$LABEL restarts once no conversation is busy"; fi ;;
  uninstall)
    launchctl bootout "$DOMAIN/$LABEL" 2>/dev/null || true
    rm -f "$PLIST" "$ROOT/node-attach.sock"
    echo "removed $LABEL" ;;
  *) echo "usage: $0 [install|restart|restart-idle|uninstall]" >&2; exit 2 ;;
esac
