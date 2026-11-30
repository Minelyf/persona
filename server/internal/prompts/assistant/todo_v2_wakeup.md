{{- if eq .Kind "blockers_unblocked" -}}
  {{- if eq .Lang "en" -}}All blockers on this to-do cleared. Check what can move forward.{{with .BlockerPRs}} Related upstream PRs include {{join . ", "}}.{{end}}
  {{- else if eq .Lang "ja" -}}このタスクのブロッカーはすべて解消しました。次に進められる作業を確認してください。{{with .BlockerPRs}} 関連する上流の PR は {{join . "、"}} です。{{end}}
  {{- else -}}此待办的阻塞已全部解除。请确认接下来可以推进哪些工作。{{with .BlockerPRs}} 相关上游 PR 有 {{join . "、"}}。{{end}}
  {{- end -}}
{{- else if eq .Kind "write_conflict" -}}
  {{- if eq .Lang "en" -}}The declared write scope overlaps with {{.PeerTitle}} ({{.PeerID}}) at {{join .Overlaps ", "}}. Coordinate the work so the overlapping changes run in sequence.
  {{- else if eq .Lang "ja" -}}宣言された書き込み範囲が {{.PeerTitle}}（{{.PeerID}}）と {{join .Overlaps "、"}} で重複しています。重複する変更を順番に進められるよう調整してください。
  {{- else -}}声明的写入范围与「{{.PeerTitle}}」（{{.PeerID}}）在 {{join .Overlaps "、"}} 重叠。请协调相关修改按顺序进行。
  {{- end -}}
{{- end -}}
