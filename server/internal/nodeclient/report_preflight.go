package nodeclient

import (
	"bytes"
	"encoding/json"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

// preflightWorkerReportArgs checks the argument shapes the node can verify without hub task
// state, before a report is spooled into the local outbox. The hub stays authoritative for
// criterion number bounds, observed PR heads, machine linkage and artifact paths.
func preflightWorkerReportArgs(args json.RawMessage) error {
	if len(bytes.TrimSpace(args)) == 0 {
		return nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(args, &object); err == nil && object == nil {
		// JSON null: keep the historical direct-send path.
		return nil
	}
	a, err := assistantwire.DecodeWorkerReport(args)
	if err != nil {
		return assistantwire.FormatWorkerReportArgsError(err)
	}
	return assistantwire.PreflightWorkerReport(a)
}

func invalidReportResult(err error) proto.ToolResult {
	return proto.ErrorResult(proto.ToolErrorInvalidArguments, "report_to_supervisor was not queued or sent: "+err.Error()+"\nCorrect the arguments and call report_to_supervisor again without --op-id.", 0)
}

func preflightReportResult(err error) []byte {
	line, _ := json.Marshal(invalidReportResult(err))
	return line
}
