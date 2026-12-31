{{if not .Sota}}{{if eq .Lang "ja"}}ID で状態・基準・進捗を確認。full で完全なメモと履歴。ID 不明は task_list。
{{else if eq .Lang "en"}}Read task state, criteria and progress. Use full for notes and history. Find IDs with task_list.
{{end}}{{end}}id="a", view="full" (default summary)
ids=["a","b"] compact, no view

```json
{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "id": {"type": "string"},
    "ids": {"type": "array", "items": {"type": "string"}, "maxItems": 20},
    "view": {"type": "string", "enum": ["summary", "full"]}
  }
}
```
