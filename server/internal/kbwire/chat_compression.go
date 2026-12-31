package kbwire

// ChatDigest is the derived content a chat compressor can propose for a window.
type ChatDigest struct {
	Summary    string               `json:"summary"`
	OneLine    string               `json:"one_line"`
	Importance string               `json:"importance"`
	Relevance  int                  `json:"relevance"`
	Tags       []string             `json:"tags"`
	Projects   []ChatProjectMention `json:"projects"`
	People     []ChatPersonNote     `json:"people"`
}

// ChatProjectKind classifies a project mentioned in a compressed chat digest ("short" or "long").
// Unknown values keep their raw string on JSON round-trips and report Valid() == false.
type ChatProjectKind string

const (
	ChatProjectKindShort ChatProjectKind = "short"
	ChatProjectKindLong  ChatProjectKind = "long"
)

// Valid reports whether k is one of the known ChatProjectKind values.
func (k ChatProjectKind) Valid() bool {
	return k == ChatProjectKindShort || k == ChatProjectKindLong
}

// ChatProjectRole is the owner's role in a mentioned project as extracted by chat compression.
type ChatProjectRole string

type ChatProjectMention struct {
	Name    string          `json:"name"`
	Kind    ChatProjectKind `json:"kind"`
	Aliases []string        `json:"aliases"`
	Update  string          `json:"update"`
	MyRole  ChatProjectRole `json:"my_role"`
}

type ChatPersonNote struct {
	Name string `json:"name"`
	Note string `json:"note"`
}
