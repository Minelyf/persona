package extmgr

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/server/internal/builtinext"
	"github.com/nwverse/persona/server/internal/moduleswitch"
)

const volcHost = "openspeech.bytedance.com"

func needsVolcModule(t *testing.T) builtinext.StandardExtension {
	t.Helper()
	for _, program := range builtinext.StandardExtensions(moduleswitch.Set{}) {
		if program.Module == volcSpeechID {
			return program
		}
	}
	t.Skip("the volc module is not in this build")
	return builtinext.StandardExtension{}
}

// Without its module, or with it switched off in the `modules` setting the manager started with, the extension is not
// there: nothing registers it, nothing names it a transcription, and the assistant's settings tool knows no meetings
// switch of it.
func TestNoVolcWithoutItsModule(t *testing.T) {
	h := newTestManager(t)
	if _, ok := builtinext.LookupProgram(volcSpeechID); ok { // built in: switched off at run time
		h.SyncModules(moduleswitch.Off("volc"))
	}
	h.store = newExtensionStore()
	startTestExtensions(t, h)
	if p := h.extensions.reg.Get("volc"); p != nil {
		t.Fatalf("%+v", p.Record)
	}
	if h.IsTranscriptionContribution("volc/volc") {
		t.Fatal("the extension is named without its module")
	}
}

func volcInput(h *Manager, run bool) json.RawMessage {
	in, _ := h.extensions.voiceSources(context.Background(), run)
	return in.Volc
}
