Switch Assistant chats' runtime/channel/model (or launcher); preview unless confirmed. Busy chats switch at turn end. Returns a batch ID: `restore_batch_id` restores it, `batch_id` reads status.{{template "shared/mcp_language" .}}

```json
{
  "type": "object",
  "properties": {
    "conversation_ids": {
      "type": "array",
      "items": {"type": "string"},
      "minItems": 1,
      "maxItems": 50,
      "uniqueItems": true
    },
    "machine_id": {"type": "string"},
    "runtime": {"type": "string"},
    "channel": {"type": "string"},
    "launcher": {"type": "string"},
    "model": {"type": "string"},
    "effort": {"type": "string"},
    "permission_mode": {"type": "string"},
    "preview": {"type": "boolean"},
    "restore_batch_id": {"type": "string"},
    "batch_id": {"type": "string"}
  }
}
```
