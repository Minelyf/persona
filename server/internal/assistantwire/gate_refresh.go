package assistantwire

import "github.com/nwverse/persona/server/internal/buswire"

// MethodAssistantLarkInvalidate tells the assistant to invalidate assistant command-gate caches on its connected nodes.
// The same optional method is used from the assistant to each node. Older peers answer unknown method and keep their
// existing lazy refresh behavior.
const MethodAssistantLarkInvalidate = "assistant.lark.invalidate"

var AssistantLarkInvalidateMethod = buswire.Method[buswire.None, buswire.None]{Name: MethodAssistantLarkInvalidate}
