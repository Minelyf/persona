Switch the Skydive co-pilot mode on a computer. Use copilot for assistive control, autopilot only with an active control lease, and emergency_stop to immediately revoke the lease, cancel in-flight control work and stop the co-pilot. Never call emergency_stop without the owner's clear request.{{template "shared/mcp_language" .}}

```json
{
  "type": "object",
  "required": ["machine_id", "mode"],
  "properties": {
    "machine_id": {"type": "string"},
    "mode": {"type": "string", "enum": ["copilot", "autopilot", "emergency_stop"]},
    "lease_epoch": {"type": "integer"},
    "approval_revision": {"type": "integer"},
    "reason": {"type": "string"}
  }
}
```
