Run one typed ControlBatch on the co-pilot computer through the hub's Skydive gate. Use it only when the call negotiated the Skydive co-pilot channel and a control lease is active. Always pass the batch's approval_revision, lease_epoch and tree_revision exactly as granted; never invent, lower or omit them. Protected apps and secret references are refused fail-closed: never put passwords or op:// references in batch text, and never retry a refused batch automatically.{{template "shared/mcp_language" .}}

```json
{
  "type": "object",
  "required": ["machine_id", "batch"],
  "properties": {
    "machine_id": {"type": "string"},
    "session_id": {"type": "string"},
    "conversation": {"type": "string"},
    "app": {"type": "string"},
    "batch": {
      "type": "object",
      "required": ["approval_revision", "lease_epoch", "tree_revision", "total_timeout_ms", "steps"],
      "properties": {
        "approval_revision": {"type": "integer"},
        "lease_epoch": {"type": "integer"},
        "tree_revision": {"type": "integer"},
        "total_timeout_ms": {"type": "integer"},
        "steps": {"type": "array", "items": {"type": "object"}}
      }
    }
  }
}
```
