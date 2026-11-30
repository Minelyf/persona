Answer a routed card as supervisor/internal reviewer, including routed internal assistant cards; never your own or a non-routed assistant card. Use wake-up IDs; maintenance session_id may be empty. Prefer answer_items; never send legacy answers too. Each item's exact question takes options: one offered label for single-choice, several for multi-select, or one terminal label/number. Permissions/plans use allow and reason. Your answer becomes a task decision. Secrets/forms, outward messages, spending, irreversible and trust/Bypass approvals need the owner (ask_escalate for task cards).{{template "shared/mcp_language" .}}

```json
{
  "type": "object",
  "required": ["machine", "session_id", "interaction_id"],
  "properties": {
    "machine": {
      "type": "string",
      "description": "id/name from agents_list"
    },
    "session_id": {
      "type": "string",
      "description": "session id or first 8 characters"
    },
    "interaction_id": {
      "type": "string",
      "description": "waiting interaction id from agents_list"
    },
    "answer_items": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["question", "options"],
        "additionalProperties": false,
        "properties": {
          "question": { "type": "string" },
          "options": {
            "type": "array",
            "minItems": 1,
            "items": { "type": "string" }
          }
        }
      }
    },
    "answers": {
      "type": "object",
      "description": "legacy question→label(s); never with answer_items"
    },
    "allow": {
      "type": "boolean",
      "description": "permission/plan: true allows/approves, false denies"
    },
    "reason": {
      "type": "string",
      "description": "why; kept with the task decision"
    }
  }
}
```
