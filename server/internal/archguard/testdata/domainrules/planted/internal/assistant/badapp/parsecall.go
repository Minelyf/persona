package badapp

import (
	"github.com/nwverse/persona/server/internal/agentref"
	"github.com/nwverse/persona/server/internal/assistant/badcore"
)

func ref(machine, session string) bool {
	return agentref.ParseRef(machine, session).IsOk() // out-parse-call
}

type localParser struct{}

func (localParser) ParseNote() {}

func pkgVarCalls() {
	_ = badcore.DefaultParser.ParseNote()      // out-parse-call
	_ = (&badcore.DefaultParser).RestoreNote() // out-parse-call
	p := badcore.DefaultParser
	_ = p.ParseNote()                                         // out-parse-call
	_ = badcore.LegacyParser.ParseNote(badcore.DefaultParser) // out-parse-call
	_ = badcore.DefaultParser.Describe()
	var q any = badcore.DefaultParser
	q = localParser{}
	q.(localParser).ParseNote()
}
