"""An open plan's start presentation reason and legacy compatibility variant (#17853, #18546)."""
import os

HELP = ("MOCK_PLAN_START_REASON=<reason>|legacy  With MOCK_TASKS=1: an open plan's start projection uses this reason "
        "(start_authorization by default); legacy omits the field like an older hub (#17853)")


def register(d):
    d.help(HELP)
    reason = os.environ.get("MOCK_PLAN_START_REASON", "")
    if reason:
        d.hub.PLAN_START_REASON = reason
