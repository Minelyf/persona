package assistantwire

const MachineHandoffRoute = "POST /api/v1/assistant/machine-handoffs"
const MachineHandoffFeedKind = "machine_handoff"

func init() { Routes = append(Routes, MachineHandoffRoute) }
