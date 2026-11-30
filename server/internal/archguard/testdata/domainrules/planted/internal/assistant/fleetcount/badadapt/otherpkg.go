package badadapt

import (
	"github.com/nwverse/persona/server/internal/assistant/fleetcount"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

// Tree hands out a contract struct carrying a standard-library fs.FS interface.
func Tree(w fleetcount.Why) assistantwire.FileTree { // adapter-exported-result
	_ = WhyWord(w)
	return assistantwire.FileTree{}
}

// UploadAliased hands out a contract struct carrying an aliased io.Reader interface.
func UploadAliased(w fleetcount.Why) assistantwire.AliasedUpload { // adapter-exported-result
	_ = WhyWord(w)
	return assistantwire.AliasedUpload{}
}

// TextOut passes the reason into an interface from an in-tree non-contract package held by a contract struct.
func TextOut(w fleetcount.Why, env assistantwire.TextEnvelope) { // adapter-exported-result
	env.Out.Put(WhyWord(w))
}

// Stamped returns plain data holding time.Time, as an adapter may.
func Stamped(w fleetcount.Why, t assistantwire.Timestamped) assistantwire.Timestamped {
	_ = WhyWord(w)
	return t
}
