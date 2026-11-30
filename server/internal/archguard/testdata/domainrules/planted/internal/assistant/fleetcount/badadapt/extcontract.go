package badadapt

import (
	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/assistant/fleetcount"
)

// TitleRules hands the reason out as another module's contract struct whose Fold field returns raw text.
func TitleRules(w fleetcount.Why) wire.AgentPageTitleRules { // adapter-exported-result
	return wire.AgentPageTitleRules{
		Fold: func(string) string { return WhyWord(w) },
	}
}

// FoldWhy passes the reason into a callback held by another module's contract struct.
func FoldWhy(w fleetcount.Why, r wire.AgentPageTitleRules) { // adapter-exported-result
	if r.Fold != nil {
		_ = r.Fold(WhyWord(w))
	}
}

// PageSummary returns plain data from another module's contract, as an adapter may.
func PageSummary(w fleetcount.Why, s wire.AgentPageSummary) wire.AgentPageSummary {
	s.Title = WhyWord(w)
	return s
}
