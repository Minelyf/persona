{{- if eq .Lang "en" -}}
Delivery requires a live result with evidence from the deployed environment. Share measured results such as a command and its output, a screenshot, a deployed version, or an API response. Follow repository rules and get any required owner approval for merge, deployment, activation, or outbound messages. For supervised work, record the delivery PR and any current wait with `report_to_supervisor` using `delivery_pr` and `wait_state`.
{{- else if eq .Lang "ja" -}}
納品には、本番環境への反映と実測結果が必要です。コマンドとその出力、スクリーンショット、反映済みのバージョン、API の応答などを報告してください。リポジトリのルールに従い、マージ、デプロイ、有効化、外部への送信に承認が必要な場合は、オーナーの承認を得てください。監督付きのタスクでは、`report_to_supervisor` の `delivery_pr` と `wait_state` に納品用 PR と現在の待機内容を記録してください。
{{- else -}}
交付需要上线并实测。请附上真实环境的读数，例如命令和输出、截图、线上版本号或接口返回。遵守仓库规则，合并、部署、启用或对外发消息需要用户批准时，请先获得批准。受督办的任务请用 `report_to_supervisor` 的 `delivery_pr` 和 `wait_state` 记录交付 PR 和当前等待事项。
{{- end -}}
