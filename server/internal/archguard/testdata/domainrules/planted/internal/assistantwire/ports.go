package assistantwire

import (
	"context"
	r "io"
	"io/fs"
	"time"

	"github.com/nwverse/persona/server/internal/textlib"
)

// Settings keeps a module's settings. Its method takes any value, so what an adapter writes into it reaches whoever
// handed it over.
type Settings interface {
	PutSetting(ctx context.Context, key string, v any) error
}

// TitleSource looks a session's title up. Its method returns raw text.
type TitleSource interface {
	Title(ref SessionRef) string
}

// RowSink takes the Needs you rows one at a time. Its method takes a contract and returns an error.
type RowSink interface {
	Put(row NeedsYouRow) error
}

// Hooks is what a caller is told through. Its callback takes raw text.
type Hooks struct {
	OnWhy func(why string)
}

// Lookup finds a word by its key, as raw text.
type Lookup func(key string) string

// Documents is a connector with documents. Its method returns a contract's interface, whose own method takes raw text.
type Documents interface {
	Titles() TitleLookup
}

// TitleLookup looks a document's title up by its link.
type TitleLookup interface {
	DocTitle(url string) string
}

// Opener opens a title lookup: what the lookup it returns is called with reaches whoever handed the opener over.
type Opener func() TitleLookup

// RowSource hands out where rows go. The sink it returns takes only a contract.
type RowSource interface {
	Rows() RowSink
}

// FileTree holds a standard-library fs.FS interface inside a contract struct.
type FileTree struct {
	Root fs.FS
}

// AliasedUpload holds an io.Reader referenced through a local import alias.
type AliasedUpload struct {
	Body r.Reader
}

// TextEnvelope holds an interface declared in another in-tree non-contract package.
type TextEnvelope struct {
	Out textlib.Sink
}

// Timestamped is a plain-data contract struct holding a stdlib value type (time.Time).
type Timestamped struct {
	At time.Time
}

// AnyPayload holds an exported any field inside a contract struct.
type AnyPayload struct {
	Payload any
}

// ExtraBag holds an exported map whose value is an empty interface inside a contract struct.
type ExtraBag struct {
	Extra map[string]interface{}
}

// OpaqueNote holds only plain exported data; an unexported any field is unreachable from an adapter.
type OpaqueNote struct {
	Label  string
	hidden any
}
