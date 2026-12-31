"""A rented computer that went offline, for the fake hub (docs/design/machine-cloud-ops.md "Start and reconnect").

MOCK_MACHINE_CLOUD=1 with MOCK_MACHINE_ALERTS=1 links the fleet's offline computer (`nas`, here "Cloud Studio") to an
instance of a made-up cloud provider and answers the cloud routes. No provider is ever asked. GET /mock/machine_cloud
takes `scenario` (which also starts over) and `speed` (seconds each phase lasts), and answers the requests received:

  ok              start, running, online (the default)
  no_capacity     the first start is refused with 503 capacity, the next one works
  lost            the server starts, but the answer is 504: nothing follows the start, and only Reconnect brings it back
  lost_late       the same, and the provider still says "off" for a while
  slow            the hub stops waiting (a failed recovery) while the server still starts; Reconnect brings it back
  falls_back      the start is accepted, the server begins to start and is off again; the next start works
  gone            the server was deleted
  missing         the provider can't find the server
  not_installed   no installed extension offers the provider: the hub's code is the same as for missing
  never_connects  the instance runs but the computer stays offline; its next Reconnect brings it online
  unknown         the provider cannot tell the instance's state
  provider_off    the extension is switched off

A start of a server that is not off is refused, as the hub does. What the hub words is read from its own localization
in the request's language; what the provider words is what the Lightning AI adapter of extensions/cloud-hosts writes
(English or Chinese, as the extension has it).
"""
import json
import os
import threading
import time
from datetime import datetime, timezone
from pathlib import Path
from urllib.parse import parse_qs, urlparse

ON = os.environ.get("MOCK_MACHINE_CLOUD") == "1"
MID = "nas"
SCENARIOS = ("ok", "no_capacity", "lost", "lost_late", "slow", "falls_back", "gone", "missing", "not_installed", "never_connects", "unknown", "provider_off")
PROVIDER = {"extension": "cloud-hosts", "id": "lightning", "name": "Lightning AI", "vendor": "lightning"}
BINDING = {"machine_id": MID, "extension": "cloud-hosts", "provider": "lightning", "account": "default",
           "instance": "example-teamspace/example-studio", "bound_at": "2026-12-01T00:00:00Z",
           "provider_name": "Lightning AI", "vendor": "lightning", "display_name": "example-studio"}
LOCALES = Path(__file__).resolve().parents[2] / "server/internal/i18n/locales"

# The Lightning AI adapter's words, copied from its tests (TestDetail, TestStartFailsAfterItWasAccepted).
ALERT = "No machines of this type are free"
STOPPED_EN = ["Without Persona Link in ~/.lightning_studio/on_start.sh, it may use credits and stay offline",
              "Saved machine cpu-4, may start on the default one (price not reported)"]
STOPPED_ZH = ["没把 Persona Link 写进 ~/.lightning_studio/on_start.sh 时，开机可能花了额度却仍然离线",
              "保存的机型 cpu-4，实际可能用默认机型（价格未报告）"]
RUNNING_EN = ["Persona Link does not come back by itself after a restart: start it in ~/.lightning_studio/on_start.sh",
              "Machine cpu-4 (price not reported)"]
RUNNING_ZH = ["重启后 Persona Link 不会自己回来：把它写进 ~/.lightning_studio/on_start.sh", "机型 cpu-4（价格未报告）"]
CREDITS_EN = ["Balance reported: 11.5", "next free credits 2027-01-01", "storage used 6.2 GB (10.0 GB free)"]
CREDITS_ZH = ["报告的余额：11.5", "下次赠送额度 2027-01-01", "已用存储 6.2 GB（免费 10.0 GB）"]

_lock = threading.Lock()
_state = {}


def _now():
    return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")


def _reset(scenario="ok", speed=2.0):
    _state.update(scenario=scenario, speed=speed, started=None, starts=0, reconnects=0, ended=None, requests=[])


_reset()


def install(machines, kind="link"):
    """`kind`: how Persona reaches the computer, by its own Persona Link or at an address (ssh)."""
    m = next(m for m in machines if m["id"] == MID)
    m.update(name="Cloud Studio", kind=kind, online=False, error_code="link_offline",
             error="waiting for this computer's Persona Link to connect")
    m.pop("ssh_host", None)
    if kind == "ssh":
        m.update(ssh_host=MID, error_code="timeout", error="ssh: connect to host nas port 22: Operation timed out")


def _hub(lang, key):
    """The hub's own sentence, as the owner reads it."""
    words = json.loads((LOCALES / lang / "hub-extension_cloud.json").read_text(encoding="utf-8"))
    return words[key].format(name="Lightning AI", machine="Cloud Studio")


def _lang(h):
    want = (h.headers.get("Accept-Language") or "en").lower()
    return "zh-Hans" if want.startswith("zh") else "ja" if want.startswith("ja") else "en"


def _detail(state, lang):
    """The adapter's state_detail (extensions/cloud-hosts/internal/lightning)."""
    zh = lang == "zh-Hans"
    fell = _state["scenario"] == "falls_back" and _state["starts"] == 1
    if state == "stopped":
        first = [("Lightning 报告：" if zh else "Lightning reports: ") + ALERT] if fell else ["闲置后自动休眠" if zh else "Went to sleep after being idle"]
        first += STOPPED_ZH if zh else STOPPED_EN
    elif state in ("starting", "running"):
        first = (RUNNING_ZH if zh else RUNNING_EN)[state == "starting":]
    else:
        return ""
    return " · ".join(first + (CREDITS_ZH if zh else CREDITS_EN))


def _phase(lang="en"):
    """(instance state, recovery) now, from the time since the start."""
    s = _state
    if s["scenario"] == "gone":
        return "terminated", None
    if s["scenario"] == "unknown":
        return "unknown", None
    if s["started"] is None:
        return "stopped", None
    gone = time.time() - s["started"]
    rec = {"phase": "starting", "started_at": s["started_at"]}
    if s["scenario"] == "falls_back" and s["starts"] == 1:
        return ("starting" if gone < s["speed"] else "stopped"), rec
    if s["scenario"] == "lost_late":
        return ("stopped" if gone < s["speed"] else "starting" if gone < 2 * s["speed"] else "running"), None
    if s["scenario"] == "lost":
        return ("starting" if gone < s["speed"] else "running"), None
    if s["scenario"] == "slow" and gone >= s["speed"]:
        return ("starting" if gone < 2.5 * s["speed"] else "running"), dict(rec, phase="failed", error=_hub(lang, "recovery_start_timeout"))
    if gone < s["speed"]:
        return "starting", rec
    if gone < 2 * s["speed"]:
        return "running", dict(rec, phase="reconnecting")
    if s["scenario"] == "never_connects":
        return "running", dict(rec, phase="failed", error=_hub(lang, "recovery_offline"))
    return "running", dict(rec, phase="done")


def _machine(lang="en"):
    state, recovery = _phase(lang)
    binding = dict(BINDING, state=state)
    if _state["scenario"] == "provider_off":
        return {"bound": True, "binding": dict(BINDING), "problem": {
            "extension": "cloud-hosts", "provider": "lightning", "provider_name": "Lightning AI", "code": "provider_off",
            "error": _hub(lang, "provider_off")}}
    if _state["scenario"] in ("missing", "not_installed"):
        return {"bound": True, "binding": dict(BINDING), "problem": {
            "extension": "cloud-hosts", "provider": "lightning", "provider_name": "Lightning AI", "code": "not_found",
            "error": _hub(lang, "not_found" if _state["scenario"] == "missing" else "no_provider")}}
    detail = _detail(state, lang)
    actions = {"stopped": ["start"], "running": ["stop"], "starting": ["stop"]}.get(state, [])
    out = {"bound": True, "binding": binding, "host": {
        **{k: BINDING[k] for k in ("extension", "provider", "provider_name", "vendor", "machine_id")},
        "instance": {"account": BINDING["account"], "id": BINDING["instance"], "display_name": BINDING["display_name"],
                     "state": state, "state_detail": detail, **({} if state == "stopped" else {"spec": {"size": "cpu-4"}}),
                     "console_url": "https://lightning.ai/", "observed_at": _now()},
        "actions": [{"action": a, "safety": "confirm"} for a in actions]
        + [{"action": "sync_ip", "safety": "read"}, {"action": "console", "safety": "read"}]}}
    if recovery:
        out["recovery"] = recovery
    return out


def _set_online(machines, push, online):
    m = next(m for m in machines if m["id"] == MID)
    if m["online"] == online:
        return
    m["online"] = online
    if online:
        m.pop("error", None)
        m.pop("error_code", None)
    else:
        m.update(error_code="link_offline", error="waiting for this computer's Persona Link to connect")
    push()


def route(h, method, machines, push):
    """Answers the cloud routes and this mock's own; True when it did."""
    if not ON:
        return False
    url = urlparse(h.path)
    p = url.path
    lang = _lang(h)
    with _lock:
        if p == "/mock/machine_cloud":
            q = parse_qs(url.query)
            if "scenario" in q:
                if q["scenario"][0] not in SCENARIOS:
                    h.send_json({"error": "unknown scenario"}, 400)
                    return True
                _reset(q["scenario"][0], float(q.get("speed", ["2"])[0]))
                install(machines, q.get("kind", ["link"])[0])
                _set_online(machines, push, False)
            h.send_json({"scenario": _state["scenario"], "requests": _state["requests"], "reconnects": _state["reconnects"]})
            return True
        if p == "/api/v1/extensions/-/cloud" and method == "GET":
            h.send_json({"providers": [] if _state["scenario"] == "not_installed" else [PROVIDER]})
            return True
        if p == "/api/v1/extensions/-/cloud/bindings" and method == "GET":
            h.send_json({"bindings": [_machine()["binding"]]})
            return True
        if p == "/api/v1/extensions/-/cloud/instances" and method == "GET":
            h.send_json({"hosts": [], "problems": []})
            return True
        if p == "/api/v1/machines/%s/reconnect" % MID and method == "POST":
            _state["reconnects"] += 1
            if _phase()[0] == "running" and _state["reconnects"] >= 1:
                threading.Timer(1.5, lambda: _set_online(machines, push, True)).start()
            h.send_json({"ok": True})
            return True
        if p == "/api/v1/machines/%s/cloud" % MID and method == "GET":
            out = _machine(lang)
            if out.get("recovery", {}).get("phase") == "done":
                _set_online(machines, push, True)
            h.send_json(out)
            return True
        if p == "/api/v1/machines/%s/cloud/actions" % MID and method == "POST":
            req = json.loads(h.last_body or b"{}")
            _state["requests"].append(req)
            if req.get("action") != "start" or not req.get("confirm") or _phase()[0] != "stopped":
                h.send_json({"error": _hub(lang, "unsupported"), "code": "unsupported"}, 422)
                return True
            _state["starts"] += 1
            if _state["scenario"] == "no_capacity" and _state["starts"] == 1:
                h.send_json({"error": _hub(lang, "capacity"), "code": "capacity", "detail": "Lightning AI: " + ALERT}, 503)
                return True
            _state.update(started=time.time(), started_at=_now())
            if _state["scenario"] in ("lost", "lost_late"):
                h.send_json({"error": _hub(lang, "deadline"), "code": "deadline"}, 504)
                return True
            out = _machine(lang)
            h.send_json({"status": "accepted", "host": out["host"], "recovery": out["recovery"]}, 202)
            return True
    return False
