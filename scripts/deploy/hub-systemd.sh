#!/bin/bash
# Install the existing hub unit using the same resolved root as the deployed binary (Linux: systemd user service;
# Mac: restart the launchd agent that already runs it). personad hub setup (server/internal/hub/setupservice)
# writes the same units: keep the two in step.
#
# The program the hub's service runs stays the one it runs (docs/server/server.md "Programs"): <root>/bin/persona-hub
# (`persona-hub run`) once its owner switched to it, else personad (`personad hub`). This script never switches an
# install from one to the other.
set -euo pipefail
# unit_program <unit file>: the program a systemd unit runs, read as systemd reads it and as the hub's self-update does
# (unitPrograms in server/internal/hub/selfupdate_services.go; scripts/test/test_hub_switch_deploy.py runs both over
# one table): the last ExecStart in [Service] (key and value trimmed), the drop-ins' after the unit's, an empty one
# resetting it; its first word unquoted, with %h, %% and $$ replaced, resolved through symlinks; "" when that is not an
# absolute path. With SPLIT_HUB set, an ExecStart that names a persona-hub other than that one fails: the unit is left
# for its owner. `hub-systemd.sh --unit-program <file>` runs only this.
unit_program() {
  SERVICE_FILE="$1" python3 - <<'PY'
import glob, os, re, sys
service, home = os.environ['SERVICE_FILE'], os.path.expanduser('~')
def program(value):
    """The first word of an ExecStart value, unquoted, with the specifiers systemd replaces in a path."""
    value = value.lstrip('-@:+!')
    if value[:1] in ('"', "'"):
        word, i = [], 1
        while i < len(value) and value[i] != value[0]:
            if value[i] == '\\' and i + 1 < len(value):
                i += 1
            word.append(value[i])
            i += 1
        word = ''.join(word)
    else:
        word = value.split()[0] if value.split() else ''
    return re.sub(r'%%|%h|\$\$', lambda m: {'%%': '%', '%h': home, '$$': '$'}[m.group()], word)
start = ''
for path in [service] + sorted(glob.glob(glob.escape(service) + '.d/*.conf')):
    try:
        text = open(path).read()
    except OSError:
        continue
    section = ''
    for line in text.replace('\\\n', ' ').splitlines():
        line = line.strip()
        if line.startswith('['):
            section = line
            continue
        key, sep, value = line.partition('=')
        if sep and section == '[Service]' and key.strip() == 'ExecStart':
            start = value.strip()  # empty resets it
word = program(start)
runs = os.path.realpath(word) if word.startswith('/') else ''
split = os.environ.get('SPLIT_HUB')
if split and runs != os.path.realpath(split) and re.search('(^|[\\s/"\'=])persona-hub($|[\\s"\';])', start):
    sys.exit('hub: ' + os.path.basename(service) + ' runs ' + start + ', a persona-hub other than ' + split
             + ': the unit is left as it is; point its ExecStart at ' + split + ' (or at personad hub) and deploy again')
print(runs)
PY
}
if [ "${1:-}" = --unit-program ]; then
  unit_program "$2"
  exit
fi
ALLOW_CLIENT_INCOMPAT="${PERSONA_DEPLOY_ALLOW_CLIENT_INCOMPAT:-0}"
case "$ALLOW_CLIENT_INCOMPAT" in
  "" | 0) ALLOW_CLIENT_INCOMPAT=0 ;;
  1) ;;
  *) echo "PERSONA_DEPLOY_ALLOW_CLIENT_INCOMPAT must be 0 or 1" >&2; exit 2 ;;
esac
if [ -z "${_PERSONA_HUB_UNIT:-}" ]; then
  _env=$(python3 "$(dirname "${BASH_SOURCE[0]}")/../persona_identity.py" --shell --service hub --prepare) || exit $?
  eval "$_env"; unset _env
fi
ROOT="$_PERSONA_STATE_DIR"
BIN="${_PERSONA_HUB_CANONICAL_BIN:-$_PERSONA_HUB_BIN}"
if [ ! -x "$BIN" ] && [ -x "$_PERSONA_HUB_BIN" ]; then
  BIN="$_PERSONA_HUB_BIN"
fi
UNIT="${_PERSONA_HUB_CANONICAL_UNIT:-$_PERSONA_HUB_UNIT}"
LEGACY_UNIT="${_PERSONA_HUB_LEGACY_UNIT:-}"
if [ -z "$LEGACY_UNIT" ] && [ "$_PERSONA_HUB_UNIT" != "$UNIT" ]; then
  LEGACY_UNIT="$_PERSONA_HUB_UNIT"
fi
SPLIT_HUB="$ROOT/bin/persona-hub"
# The programs a deploy replaces besides personad: a hub run as persona-hub goes back on all of them (switch_or_restart).
SPLIT_PROGRAMS=(persona-hub persona-manager)
# put_back <program>: its .prev back in place, through a symlink to the file it names (an install under the former name
# keeps personad as a link to that file), so that every name of it runs the old build again. Non-zero when it could not
# (callers test it, so set -e does not stop it on the way).
put_back() {
  local file
  file=$(python3 -c 'import os, sys; print(os.path.realpath(sys.argv[1]))' "$1") && [ -n "$file" ] || return 1
  cp -p "$1.prev" "$file.new" && mv "$file.new" "$file"
}
# use_split_hub: the service runs this root's persona-hub, so the deploy switches to it and the unit keeps it.
use_split_hub() {
  if [ ! -x "$SPLIT_HUB" ]; then
    echo "hub: the hub's service runs $SPLIT_HUB, which is not there: deploy it, or rerun personad hub setup" >&2
    exit 1
  fi
  BIN="$SPLIT_HUB"
}
# switched: what the switch left running. A resident node (its socket node-attach.sock, node/attach.go) keeps this
# machine's chats; without one the hub ran this machine's node itself, and the switch replaced it, stopping the
# assistant's chats on it (docs/operations/hub-restart.md "Chats not interrupted: hosting by the resident node").
switched() {
  if [ -S "$ROOT/node-attach.sock" ]; then
    echo "hub: switched to the new binary (blue-green, nothing restarted)"
  else
    echo "hub: switched to the new binary (blue-green); no resident node here, so any assistant chat running on this" \
      "machine stopped with its node (scripts/deploy/node-launchd.sh install keeps them across switches)"
  fi
}
# Blue-green (docs/operations/hub-restart.md "Blue-green switching: the hub's edge"): the running hub's edge starts the new binary next to the one serving
# and switches once it is up, nothing restarts. It returns 0 once switched; 1 (no edge here, or one older than the new
# binary's protocol: `hub switch` exits 3; or a binary that cannot run it) to have the caller restart the service;
# it exits the script when the new binary did not come up (exit 1: the hub serves on the old one, back in place, or
# the message names each program whose old build could not be put back).
switch_or_restart() {
  local prev=() allow=() rc=0 name failed=()
  [ -x "$ROOT/bin/${BIN##*/}.prev" ] && prev=(--prev "$ROOT/bin/${BIN##*/}.prev")
  [ "$ALLOW_CLIENT_INCOMPAT" = 1 ] && allow=(--allow-client-incompat)
  if [ "$BIN" = "$SPLIT_HUB" ] && [ ${#prev[@]} -eq 0 ]; then
    # Nothing to go back to: a failed switch would leave the old persona-hub serving beside the new personad and
    # persona-manager. A restart runs the build that is on disk.
    echo "hub: no $SPLIT_HUB.prev to go back to if the switch fails (deploy.sh keeps one): restarting the service"
    return 1
  fi
  # The program given, not hub switch's default: the deploy says which one the hub runs.
  "$BIN" hub switch --binary "$BIN" --timeout 8m ${prev[@]+"${prev[@]}"} ${allow[@]+"${allow[@]}"} || rc=$?
  case $rc in
    0) switched; return 0 ;;
    1) ;;
    3) echo "hub: no edge to switch on (hub switch: exit $rc): restarting the service"; return 1 ;;
    *)
      if [ "$ALLOW_CLIENT_INCOMPAT" = 1 ]; then
        echo "hub: switch failed unexpectedly with --allow-client-incompat (hub switch: exit $rc)" >&2
      else
        echo "hub: no edge to switch on (hub switch: exit $rc): restarting the service"
        return 1
      fi ;;
  esac
  if [ ${#prev[@]} -gt 0 ]; then
    put_back "$BIN" || failed+=("$BIN")
    if [ "$BIN" = "$SPLIT_HUB" ]; then
      # The hub runs as persona-hub, which starts persona-manager beside it and goes by personad for updates:
      # the old build of each goes back with it (deploy.sh kept a .prev of each it replaced).
      for name in "${_PERSONA_HUB_BIN##*/}" "${SPLIT_PROGRAMS[@]}"; do
        [ "$ROOT/bin/$name" != "$BIN" ] && [ -x "$ROOT/bin/$name.prev" ] || continue
        put_back "$ROOT/bin/$name" || failed+=("$ROOT/bin/$name")
      done
    fi
    if [ ${#failed[@]} -gt 0 ]; then
      printf 'hub: the new binary did not take over; the old one serves on, but could not put the old build back for %s (still the new build: copy its .prev over it)\n' "${failed[*]}" >&2
    else
      echo "hub: the new binary did not take over; the old one serves on and is back in place" >&2
    fi
  else
    echo "hub: the new binary did not take over; the old one serves on" >&2
  fi
  exit 1
}
if [ "$(uname -s)" = Darwin ] && ! command -v systemctl >/dev/null 2>&1; then
  # A Mac hub runs under a launchd agent the user set up (no systemd): restart the one whose program is this root's
  # personad with "hub", or its persona-hub (through ~/.persona or another path to it, whichever the agent names).
  # A former hub launchd label is smoothly migrated to com.persona.hub while preserving its program path (for macOS TCC)
  # and custom EnvironmentVariables.
  found=$(python3 - <<'PY'
import glob, os, plistlib
bin_dir = os.path.join(os.environ['PERSONA_HOME'], 'bin')
personad, split = (os.path.realpath(os.path.join(bin_dir, name)) for name in ('personad', 'persona-hub'))
for path in sorted(glob.glob(os.path.expanduser('~/Library/LaunchAgents/*.plist'))):
    try:
        with open(path, 'rb') as f:
            job = plistlib.load(f)
    except Exception:
        continue
    # launchd runs Program when there is one, with ProgramArguments as its argv; else ProgramArguments[0].
    argv = job.get('ProgramArguments') or []
    run = job.get('Program') or (argv[0] if argv else '')
    program, args = (os.path.realpath(os.path.expanduser(run)) if run else ''), argv[1:]
    if program == personad and args[:1] == ['hub']:
        print('personad\t' + job.get('Label', '') + '\t' + path)
        break
    # persona-hub runs the hub with no arguments, "run", or personad's "hub [run]".
    if program == split and args in ([], ['run'], ['hub'], ['hub', 'run']):
        print('persona-hub\t' + job.get('Label', '') + '\t' + path)
        break
PY
)
  kind=${found%%$'\t'*}
  rest=${found#*$'\t'}
  label=${rest%%$'\t'*}
  plist_path=${rest#*$'\t'}
  if [ -z "$found" ] || [ -z "$label" ]; then
    echo "hub: no launchd agent in ~/Library/LaunchAgents runs $ROOT/bin/personad hub or $SPLIT_HUB; restart the hub yourself" >&2
    exit 1
  fi
  [ "$kind" != persona-hub ] || use_split_hub
  CANONICAL_LABEL="${_PERSONA_HUB_CANONICAL_LABEL:-com.persona.hub}"
  LEGACY_LABEL="${_PERSONA_HUB_LEGACY_LABEL:-}"
  if [ -n "$LEGACY_LABEL" ] && [ "$label" = "$LEGACY_LABEL" ]; then
    CANONICAL_PLIST="$HOME/Library/LaunchAgents/$CANONICAL_LABEL.plist"
    if [ -e "$CANONICAL_PLIST" ] || [ -L "$CANONICAL_PLIST" ]; then
      echo "hub: both launchd agents exist ($CANONICAL_LABEL and $LEGACY_LABEL); remove the inactive duplicate explicitly" >&2
      exit 1
    fi
    DOMAIN="gui/$(id -u)"
    python3 - "$plist_path" "$CANONICAL_PLIST" "$CANONICAL_LABEL" "$ROOT" "${_PERSONA_LEGACY_PREFIX:-}" <<'PY'
import os, plistlib, sys
src, dst, canonical_label, root, legacy_prefix = sys.argv[1:6]
with open(src, 'rb') as f:
    job = plistlib.load(f)
job['Label'] = canonical_label
env = dict(job.get('EnvironmentVariables') or {})
if legacy_prefix:
    for suffix in ('HOME', 'HUB_EDGE', 'HUB_SOCKET', 'SPLIT_PROGRAMS', 'LOCAL_NODE'):
        old_key = legacy_prefix + suffix
        new_key = 'PERSONA_' + suffix
        if old_key in env:
            if new_key not in env:
                env[new_key] = env[old_key]
            del env[old_key]
env['PERSONA_HOME'] = root
job['EnvironmentVariables'] = env
tmp = dst + '.migrate-new'
with open(tmp, 'wb') as f:
    plistlib.dump(job, f)
os.replace(tmp, dst)
PY
    launchctl bootout "$DOMAIN/$LEGACY_LABEL" 2>/dev/null || true
    if ! launchctl bootstrap "$DOMAIN" "$CANONICAL_PLIST"; then
      rm -f "$CANONICAL_PLIST"
      launchctl bootstrap "$DOMAIN" "$plist_path" 2>/dev/null || true
      echo "hub: failed to migrate launchd agent $LEGACY_LABEL to $CANONICAL_LABEL; restored $LEGACY_LABEL" >&2
      exit 1
    fi
    rm -f "$plist_path"
    echo "hub: migrated launchd agent $LEGACY_LABEL -> $CANONICAL_LABEL"
    exit 0
  fi
  switch_or_restart && exit 0
  launchctl kickstart -k "gui/$(id -u)/$label"
  echo "hub: restarted launchd agent $label"
  exit 0
fi
# The listening sockets belong to $UNIT.socket (socket activation, docs/operations/hub-restart.md "Zero gap: systemd socket activation"): restarting the
# hub never closes the port, connections made meanwhile wait for the next process instead of being refused.
# PERSONA_HUB_SOCKET=0 goes back to the hub listening itself (the rollback): the socket unit is removed.
UNIT_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
SOCKET_FILE="$UNIT_DIR/$UNIT.socket"
SERVICE_FILE="$UNIT_DIR/$UNIT.service"
SOURCE_SERVICE_FILE="$SERVICE_FILE"
if [ -n "$LEGACY_UNIT" ]; then
  SOURCE_SERVICE_FILE="$UNIT_DIR/$LEGACY_UNIT.service"
fi
socket_before=$(cat "$SOCKET_FILE" 2>/dev/null || true)
service_before=$(cat "$SERVICE_FILE" "$SERVICE_FILE.d/90-persona-compat.conf" 2>/dev/null || true)
# The program the unit runs now (unit_program): persona-hub stays persona-hub; an ExecStart naming another persona-hub
# stops the deploy here, before the unit is rewritten.
runs=$(SPLIT_HUB="$SPLIT_HUB" unit_program "$SOURCE_SERVICE_FILE") || exit 1
if [ -n "$runs" ] && [ "$runs" = "$(python3 -c 'import os, sys; print(os.path.realpath(sys.argv[1]))' "$SPLIT_HUB")" ]; then
  use_split_hub
fi
PERSONA_HUB_SOCKET="${PERSONA_HUB_SOCKET:-1}" _PERSONA_HUB_RUNS="$BIN" _PERSONA_HUB_TARGET_UNIT="$UNIT" _PERSONA_HUB_MIGRATE_FROM="$LEGACY_UNIT" python3 - <<'PY'
import glob, json, os, re, shlex, shutil, subprocess
from pathlib import Path
root = os.environ['PERSONA_HOME']
unit_name = os.environ['_PERSONA_HUB_TARGET_UNIT']
legacy_unit = os.environ.get('_PERSONA_HUB_MIGRATE_FROM', '')
binary = os.environ['_PERSONA_HUB_RUNS']
# personad runs the hub as `personad hub`, persona-hub (the hub's own program) as `persona-hub run`.
split = os.path.basename(binary) == 'persona-hub'
command = ' run' if split else ' hub'
description = 'Persona hub (persona-hub)' if split else 'Persona hub (personad)'
legacy_prefix = os.environ.get('_PERSONA_LEGACY_PREFIX', '')
legacy_home = os.environ.get('_PERSONA_LEGACY_HOME_KEY', '')
legacy_edge = os.environ.get('_PERSONA_LEGACY_EDGE_KEY', '')
legacy_daemon_bin = os.environ.get('_PERSONA_LEGACY_DAEMON_BIN', '')
legacy_link_bin = os.environ.get('_PERSONA_LEGACY_LINK_BIN', '')
known_env_suffixes = ('HOME', 'HUB_EDGE', 'HUB_SOCKET', 'SPLIT_PROGRAMS', 'LOCAL_NODE', 'NODE_PREVENT_IDLE_SLEEP')
def systemd_major():
    try:
        out = subprocess.check_output(['systemctl', '--version'], text=True, stderr=subprocess.DEVNULL, timeout=2)
        parts = out.splitlines()[0].split() if out.splitlines() else []
        if len(parts) >= 2 and parts[0] == 'systemd':
            return int(parts[1])
    except Exception:
        pass
    return 0
sd_major = systemd_major()
protect = (
    (['OOMPolicy=continue'] if (sd_major == 0 or sd_major >= 243) else [])
    + ['MemoryLow=1536M', 'CPUWeight=1000', 'IOWeight=1000', 'OOMScoreAdjust=100']
)
def quote(value):
    return '"' + value.replace('\\', '\\\\').replace('"', '\\"').replace('%', '%%') + '"'
def stream(addr):
    # hub.json's Go address as a ListenStream: ":18660" (every address) is just the port for systemd.
    return addr[1:] if addr.startswith(':') else addr
def replace_unit_token(text, old_token, new_token):
    return re.sub(r'(?<![A-Za-z0-9_.@-])' + re.escape(old_token) + r'(?![A-Za-z0-9_.@-])', new_token, text)
def rewrite_unit_refs(text, old_base, new_base):
    if not old_base or old_base == new_base:
        return text
    text = replace_unit_token(text, old_base + '.socket', new_base + '.socket')
    text = replace_unit_token(text, old_base + '.service', new_base + '.service')
    return text
def scrub_legacy_service_text(text, old_base, new_base):
    text = rewrite_unit_refs(text, old_base, new_base)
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
try:
    cfg = json.loads((Path(root) / 'hub.json').read_text())
except (OSError, ValueError):
    cfg = {}
listens = [cfg.get('listen') or ':18660']
if (cfg.get('public') or {}).get('tls_listen'):
    listens.append(cfg['public']['tls_listen'])
use_socket = os.environ['PERSONA_HUB_SOCKET'] != '0'
unit_dir = Path(os.environ.get('XDG_CONFIG_HOME') or str(Path.home() / '.config')) / 'systemd/user'
# PERSONA_HUB_EDGE=0 runs the hub without its edge (docs/operations/hub-restart.md "Blue-green switching: the hub's edge"): what was given once stays in the unit
# across deploys until it is given again (PERSONA_HUB_EDGE=1 goes back to the edge).
edge = os.environ.get('PERSONA_HUB_EDGE')
if edge is None:
    read_unit = legacy_unit or unit_name
    service_path = unit_dir / (read_unit + '.service')
    edge_keys = tuple(k for k in ('PERSONA_HUB_EDGE', legacy_edge) if k)
    values, unset = {}, []
    for path in [str(service_path)] + sorted(glob.glob(glob.escape(str(service_path)) + '.d/*.conf')):
        try:
            lines = Path(path).read_text().splitlines()
        except OSError:
            continue
        section, continued = '', ''
        for raw_line in lines:
            line = raw_line.strip()
            if not line or line.startswith(('#', ';')):
                continue
            line = continued + line
            if line.endswith('\\'):
                continued = line[:-1] + ' '
                continue
            continued = ''
            if line.startswith('['):
                section = line
                continue
            if section != '[Service]':
                continue
            setting, sep, text = line.partition('=')
            setting = setting.strip()
            if not sep or setting not in ('Environment', 'UnsetEnvironment'):
                continue
            try:
                entries = shlex.split(text)
            except ValueError:
                continue
            if setting == 'UnsetEnvironment':
                if not entries:
                    unset.clear()
                unset.extend(entries)
                continue
            if not entries:
                values.clear()
            for entry in entries:
                k, eq, v = entry.partition('=')
                if eq and k in edge_keys:
                    values[k] = v
    for entry in unset:
        k, eq, v = entry.partition('=')
        if k in values and (not eq or values[k] == v):
            del values[k]
    edge = values.get('PERSONA_HUB_EDGE', values.get(legacy_edge, ''))
# Keep an explicit enabling value in an upgrade drop-in so it overrides an older disabling value.
unit_dir.mkdir(parents=True, exist_ok=True)
unit = [
    '[Unit]', 'Description=' + description, 'After=network-online.target',
]
if use_socket:
    unit += ['Wants=' + unit_name + '.socket', 'After=' + unit_name + '.socket']
unit += [
    '', '[Service]',
    'ExecStart=' + quote(binary).replace('$', '$$') + command,
    'Restart=always', 'RestartSec=3', 'TimeoutStopSec=20',
    *protect,
    'Environment=' + quote('PERSONA_HOME=' + root),
    'Environment=PATH=%h/.local/bin:%h/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin',
    *(['Environment=' + quote('PERSONA_HUB_EDGE=' + edge)] if edge else []), '',
    '[Install]', 'WantedBy=default.target', '',
]
service = unit_dir / (unit_name + '.service')
if legacy_unit:
    old_service = unit_dir / (legacy_unit + '.service')
    old_dropin_dir = unit_dir / (legacy_unit + '.service.d')
    new_dropin_dir = unit_dir / (unit_name + '.service.d')
    if old_dropin_dir.is_dir():
        new_dropin_dir.mkdir(parents=True, exist_ok=True)
        for conf in sorted(old_dropin_dir.glob('*.conf')):
            target_conf = new_dropin_dir / conf.name
            if conf.name == '90-persona-compat.conf':
                continue
            if not target_conf.exists():
                target_conf.write_text(scrub_legacy_service_text(conf.read_text(), legacy_unit, unit_name))
                os.chmod(target_conf, conf.stat().st_mode & 0o777)
    if old_service.exists():
        # Preserve operator custom lines (EnvironmentFile, credentials, extra settings) from the legacy unit while
        # scrubbing legacy unit references, known service env names and daemon binary paths, then applying canonical
        # ExecStart/Environment via 90-persona-compat.conf.
        old_text = scrub_legacy_service_text(old_service.read_text(), legacy_unit, unit_name)
        service.write_text(old_text)
        os.chmod(service, old_service.stat().st_mode & 0o777)
        dropin = new_dropin_dir / '90-persona-compat.conf'
        dropin.parent.mkdir(parents=True, exist_ok=True)
        dropin.write_text('\n'.join([
            '[Service]', 'ExecStart=',
            'ExecStart=' + quote(binary).replace('$', '$$') + command,
            *protect,
            'Environment=' + quote('PERSONA_HOME=' + root),
            *(['Environment=' + quote('PERSONA_HUB_EDGE=' + edge)] if edge else []), '',
        ]))
    else:
        service.write_text('\n'.join(unit))
elif service.exists() and service.read_text() != '\n'.join(unit):
    # Preserve operator EnvironmentFile, drop-ins, credentials and other service settings,
    # while scrubbing any residual legacy service env keys / binary paths left by an earlier migration.
    existing_text = service.read_text()
    legacy_candidates = [name for name in os.environ.get('_PERSONA_HUB_LEGACY_UNITS', '').split() if name and name != unit_name]
    scrubbed_text = existing_text
    if legacy_candidates:
        for old_base in legacy_candidates:
            scrubbed_text = scrub_legacy_service_text(scrubbed_text, old_base, unit_name)
    else:
        scrubbed_text = scrub_legacy_service_text(scrubbed_text, '', unit_name)
    if scrubbed_text != existing_text:
        mode = service.lstat().st_mode & 0o777
        service.write_text(scrubbed_text)
        os.chmod(service, mode)
    dropin_dir = service.with_name(service.name + '.d')
    if dropin_dir.is_dir():
        for conf in sorted(dropin_dir.glob('*.conf')):
            if conf.name == '90-persona-compat.conf':
                continue
            conf_text = conf.read_text()
            conf_scrubbed = conf_text
            if legacy_candidates:
                for old_base in legacy_candidates:
                    conf_scrubbed = scrub_legacy_service_text(conf_scrubbed, old_base, unit_name)
            else:
                conf_scrubbed = scrub_legacy_service_text(conf_scrubbed, '', unit_name)
            if conf_scrubbed != conf_text:
                mode = conf.lstat().st_mode & 0o777
                conf.write_text(conf_scrubbed)
                os.chmod(conf, mode)
    dropin = dropin_dir / '90-persona-compat.conf'
    dropin.parent.mkdir(parents=True, exist_ok=True)
    dropin.write_text('\n'.join([
        '[Service]', 'ExecStart=',
        'ExecStart=' + quote(binary).replace('$', '$$') + command,
        *protect,
        'Environment=' + quote('PERSONA_HOME=' + root),
        *(['Environment=' + quote('PERSONA_HUB_EDGE=' + edge)] if edge else []), '',
    ]))
else:
    service.write_text('\n'.join(unit))
socket = unit_dir / (unit_name + '.socket')
if use_socket:
    socket.write_text('\n'.join([
        '[Unit]', "Description=Persona hub's listening sockets (docs/operations/hub-restart.md)", '', '[Socket]',
        *['ListenStream=' + stream(a) for a in listens],
        # An address-bound listener (personad hub setup binds TLS to the LAN address) comes up even while that
        # address is gone (DHCP) instead of failing the socket and the plaintext port with it. Same as hub/setupservice.
        'Backlog=4096', 'NoDelay=true', *(['FreeBind=true'] if any(not a.startswith(':') for a in listens) else []),
        'Service=' + unit_name + '.service', '',
        '[Install]', 'WantedBy=sockets.target', '',
    ]))
elif socket.exists():
    socket.unlink()
PY
socket_after=$(cat "$SOCKET_FILE" 2>/dev/null || true)
service_after=$(cat "$SERVICE_FILE" "$SERVICE_FILE.d/90-persona-compat.conf" 2>/dev/null || true)
if [ -n "$LEGACY_UNIT" ]; then
  # Legacy hub unit migration: stop and disable the old socket+service first so the listening port is released cleanly,
  # then start the canonical unit. On failure, roll back to the preserved legacy unit files and restart them.
  old_socket_was_active=0
  if systemctl --user is-active --quiet "$LEGACY_UNIT.socket" 2>/dev/null; then
    old_socket_was_active=1
  fi
  # Remove any stale alias symlinks before daemon-reload; real legacy unit files stay on disk until rollback is no longer needed.
  rollback_legacy_hub() {
    systemctl --user disable --now "$UNIT.socket" "$UNIT.service" >/dev/null 2>&1 || true
    rm -f "$SERVICE_FILE" "$SOCKET_FILE"
    rm -rf "$SERVICE_FILE.d"
    systemctl --user daemon-reload >/dev/null 2>&1 || true
    systemctl --user enable "$LEGACY_UNIT.service" >/dev/null 2>&1 || true
    if [ "$old_socket_was_active" = 1 ] && [ -f "$UNIT_DIR/$LEGACY_UNIT.socket" ]; then
      systemctl --user enable "$LEGACY_UNIT.socket" >/dev/null 2>&1 || true
      systemctl --user start "$LEGACY_UNIT.socket" >/dev/null 2>&1 || true
    fi
    systemctl --user start "$LEGACY_UNIT.service" >/dev/null 2>&1 || true
    echo "hub: failed to migrate $LEGACY_UNIT -> $UNIT; rolled back to $LEGACY_UNIT" >&2
    exit 1
  }
  systemctl --user disable --now "$LEGACY_UNIT.socket" "$LEGACY_UNIT.service" >/dev/null 2>&1 || \
    systemctl --user stop "$LEGACY_UNIT.socket" "$LEGACY_UNIT.service" >/dev/null 2>&1 || true
  systemctl --user daemon-reload || rollback_legacy_hub
  systemctl --user enable "$UNIT.service" >/dev/null 2>&1 || rollback_legacy_hub
  if [ -n "$socket_after" ]; then
    systemctl --user enable "$UNIT.socket" >/dev/null 2>&1 || rollback_legacy_hub
    systemctl --user start "$UNIT.socket" || rollback_legacy_hub
  fi
  systemctl --user start "$UNIT.service" || rollback_legacy_hub
  systemctl --user is-active "$UNIT.service" || rollback_legacy_hub
  rm -f "$UNIT_DIR/$LEGACY_UNIT.service" "$UNIT_DIR/$LEGACY_UNIT.socket"
  rm -rf "$UNIT_DIR/$LEGACY_UNIT.service.d"
  # After canonical activation succeeds, update any sibling user units in UNIT_DIR that reference the legacy unit/socket
  # in systemd dependency directives (e.g. After=/Wants=/Requires=) without leaving conflicting alias symlinks behind.
  _REWRITE_DIR="$UNIT_DIR" _REWRITE_OLD="$LEGACY_UNIT" _REWRITE_NEW="$UNIT" python3 - <<'PY'
import os, re
from pathlib import Path
unit_dir = Path(os.environ['_REWRITE_DIR'])
old_base, new_base = os.environ['_REWRITE_OLD'], os.environ['_REWRITE_NEW']
skip = {old_base + '.service', new_base + '.service'}
dep_key = re.compile(r'^(\s*(?:After|Before|Wants|Requires|BindsTo|PartOf|Requisite|Upholds|Conflicts|Service)\s*=)(.*)$')
def replace_unit_token(val, old_token, new_token):
    return re.sub(r'(?<![A-Za-z0-9_.@-])' + re.escape(old_token) + r'(?![A-Za-z0-9_.@-])', new_token, val)
def rewrite_deps(text):
    out = []
    for line in text.splitlines(keepends=True):
        m = dep_key.match(line)
        if m:
            val = replace_unit_token(m.group(2), old_base + '.socket', new_base + '.socket')
            val = replace_unit_token(val, old_base + '.service', new_base + '.service')
            line = m.group(1) + val + (line[len(m.group(0)):])
        out.append(line)
    return ''.join(out)
for other in sorted(unit_dir.glob('*.service')):
    if other.name in skip or other.is_symlink():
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
  echo "hub: migrated systemd service $LEGACY_UNIT.service -> $UNIT.service"
  exit 0
fi
# Self-heal legacy alias symlinks left behind by earlier migrations (only remove symlinks pointing to the canonical unit/socket,
# never independent files) and rewrite sibling *.service dependency directives before daemon-reload.
_HEAL_DIR="$UNIT_DIR" _HEAL_CANONICAL="$UNIT" _HEAL_LEGACY_LIST="${_PERSONA_HUB_LEGACY_UNITS:-}" python3 - <<'PY'
import os, re
from pathlib import Path
unit_dir = Path(os.environ['_HEAL_DIR'])
canonical = os.environ['_HEAL_CANONICAL']
legacy_bases = [name for name in os.environ.get('_HEAL_LEGACY_LIST', '').split() if name and name != canonical]
canon_svc = unit_dir / (canonical + '.service')
canon_sock = unit_dir / (canonical + '.socket')
dep_key = re.compile(r'^(\s*(?:After|Before|Wants|Requires|BindsTo|PartOf|Requisite|Upholds|Conflicts|Service)\s*=)(.*)$')
def replace_unit_token(val, old_token, new_token):
    return re.sub(r'(?<![A-Za-z0-9_.@-])' + re.escape(old_token) + r'(?![A-Za-z0-9_.@-])', new_token, val)
def is_alias_symlink(path, target):
    if not path.is_symlink() or not target.exists():
        return False
    try:
        return os.path.samefile(path, target)
    except OSError:
        return False
healed = []
for old_base in legacy_bases:
    old_svc = unit_dir / (old_base + '.service')
    old_sock = unit_dir / (old_base + '.socket')
    removed = False
    if is_alias_symlink(old_svc, canon_svc):
        old_svc.unlink()
        removed = True
    if is_alias_symlink(old_sock, canon_sock):
        old_sock.unlink()
        removed = True
    if removed:
        healed.append(old_base)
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
                    val = replace_unit_token(val, old_base + '.socket', canonical + '.socket')
                    val = replace_unit_token(val, old_base + '.service', canonical + '.service')
                line = m.group(1) + val + line[len(m.group(0)):]
            out.append(line)
        updated = ''.join(out)
        if updated != text:
            other.write_text(updated)
            os.chmod(other, mode)
    print(f"hub: cleaned legacy alias symlinks for {', '.join(healed)} -> {canonical}")
PY
systemctl --user daemon-reload
systemctl --user enable "$UNIT" >/dev/null 2>&1
# The units as they were and the hub running: switch to the new binary instead of restarting.
if [ "$socket_before" = "$socket_after" ] && [ "$service_before" = "$service_after" ] && systemctl --user is-active --quiet "$UNIT"; then
  if switch_or_restart; then
    systemctl --user is-active "$UNIT"
    exit 0
  fi
fi
if [ -z "$socket_after" ]; then
  # Rolling back (or never used): the hub listens itself again once the socket lets go of the port.
  if systemctl --user is-active --quiet $UNIT.socket 2>/dev/null || [ -n "$socket_before" ]; then
    systemctl --user stop "$UNIT"
    systemctl --user disable --now $UNIT.socket >/dev/null 2>&1 || true
    systemctl --user start "$UNIT"
  else
    systemctl --user restart "$UNIT"
  fi
elif ! systemctl --user is-active --quiet $UNIT.socket || [ "$socket_before" != "$socket_after" ]; then
  # First time, or other addresses: the running hub holds the port itself; one stop to hand it to the socket.
  # Both in one stop: stopping the service alone while the socket listens lets the next connection start it again
  # on the old socket, and the socket then cannot start while it runs (seen 2026-11-08: the socket left inactive).
  systemctl --user stop $UNIT.socket "$UNIT"
  systemctl --user enable $UNIT.socket >/dev/null 2>&1
  systemctl --user start $UNIT.socket
  systemctl --user start "$UNIT"
else
  systemctl --user restart "$UNIT" # the socket keeps listening: nothing is refused meanwhile
fi
systemctl --user is-active "$UNIT"
