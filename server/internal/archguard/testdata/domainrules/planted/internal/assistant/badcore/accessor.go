package badcore

// Note is a note on a card. The zero Note is no note.
type Note struct {
	title Words
	body  Words
}

// Title hands the title out.
func (n Note) Title() Words { return n.title } // core-accessor

// NoteTitle is a domain service in name only: it hands the title out.
func NoteTitle(n Note) Words { return n.title } // core-accessor

// NewWordsOf is a constructor in name only: it hands the body out.
func NewWordsOf(n Note) Words { return n.body } // core-accessor

// ID names the note by its title, which is no identity: an ID is the package's own <X>ID type or a shared kernel's.
func (n Note) ID() Words { return n.title } // core-accessor

// NoteBuilder builds a note. The zero NoteBuilder is an empty note.
type NoteBuilder struct{ noteBuilder Note }

// Build hands the builder's title out instead of an outcome of a note.
func (b NoteBuilder) Build() Words { return b.noteBuilder.title } // core-accessor

// NoteTitleTemp hands the title out via a local variable.
func NoteTitleTemp(n Note) Words { // core-accessor
	t := n.title
	return t
}

// NoteTitleNamed hands the title out via a named return.
func NoteTitleNamed(n Note) (t Words) { // core-accessor
	t = n.title
	return
}

// NoteTitleBranch hands a field out on every branch of an if.
func NoteTitleBranch(a, b Note) Words { // core-accessor
	if a == b {
		return a.title
	}
	return b.body
}

// NoteTitleSwitch hands a field out via a branch assignment.
func NoteTitleSwitch(a, b Note) Words { // core-accessor
	var out Words
	if a == b {
		out = a.title
	} else {
		out = b.body
	}
	return out
}

// NoteTitleConvert hands the title out through a type conversion.
func NoteTitleConvert(n Note) Words { // core-accessor
	return Words(n.title)
}

func forwardWords(w Words) Words { return w }

// NoteTitleForward hands the title out through a forwarding helper call.
func NoteTitleForward(n Note) Words { // core-accessor
	return forwardWords(n.title)
}

func (n Note) titleHelper() Words { return n.title }

// NoteTitleMethodCall hands the title out through an unexported getter method.
func NoteTitleMethodCall(n Note) Words { // core-accessor
	return n.titleHelper()
}

func hasWords(w Words) bool { return w != (Words{}) }

// HasTitle is a legitimate predicate, not a getter.
func (n Note) HasTitle() bool {
	return hasWords(n.title)
}

// RewrittenTitle overwrites the local variable with a non-field value, so it is not a direct getter.
func RewrittenTitle(n Note) Words {
	var zero Words
	t := n.title
	t = zero
	return t
}
