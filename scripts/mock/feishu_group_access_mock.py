"""Lark bot group access policy and fixtures (#16848, #18546)."""
import copy
import os

HELP = ("MOCK_BOT_GROUP=allowlist|absent  Lark bot group access (Settings › Connectors › Lark Bot › Group Access, "
        "#16848): allowlist preloads one recent request and one tool; absent returns 404 like an older hub")
ROUTE = "/api/v1/bots/feishu/group-access"


def seed(paired, mode):
    """Initial group-access document at revision 3, with optional allowlist fixtures."""
    state = {
        "revision": 3,
        "paired": paired,
        "policy": {"mode": "owner_only", "allowed_users": [], "allowed_chats": [],
                   "blocked_users": [], "blocked_chats": [], "guest_tools": [], "per_chat_hourly": 20},
        "available_tools": [],
        "recent_requests": [],
        "limits": {"list_max": 200, "guest_tools_max": 8, "per_chat_hourly_min": 1,
                   "per_chat_hourly_max": 120, "per_chat_hourly_default": 20},
    }
    if mode == "allowlist":
        state["policy"] = {
            "mode": "allowlist",
            "allowed_users": [{"open_id": "ou_example1", "name": "Teammate A"}],
            "allowed_chats": [{"chat_id": "oc_example1", "name": "Project group"}],
            "blocked_users": [],
            "blocked_chats": [],
            "guest_tools": ["wiki_search"],
            "per_chat_hourly": 20,
        }
        state["available_tools"] = [{"name": "wiki_search", "connector": "Wiki"}]
        state["recent_requests"] = [{"open_id": "ou_example2", "name": "Teammate B", "chat_id": "oc_example1",
                                     "chat_name": "Project group", "at": 1795000000}]
    return state


def register(d):
    d.help(HELP)
    mode = os.environ.get("MOCK_BOT_GROUP", "")
    hub = d.hub

    def paired():
        return hub.FEISHU_BOT.get("owner") is not None

    state = seed(paired(), mode)

    def get_group_access(h, req):
        if mode == "absent":
            return h.send_json({"error": "not found"}, 404)
        return h.send_json(copy.deepcopy(state))

    def put_group_access(h, req):
        if mode == "absent":
            return h.send_json({"error": "not found"}, 404)
        body = req.json()
        if body.get("revision") != state["revision"]:
            return h.send_json({"code": "group_access_conflict", "error": "changed elsewhere"}, 409)
        policy = copy.deepcopy(body.get("policy") or {})
        for key in ("allowed_users", "allowed_chats", "blocked_users", "blocked_chats", "guest_tools"):
            policy.setdefault(key, [])
        state["policy"] = policy
        state["revision"] += 1
        return h.send_json(copy.deepcopy(state))

    def reset():
        state.clear()
        state.update(seed(paired(), mode))

    d.route("GET", ROUTE, get_group_access)
    d.route("PUT", ROUTE, put_group_access)
    d.on_reset(reset)
