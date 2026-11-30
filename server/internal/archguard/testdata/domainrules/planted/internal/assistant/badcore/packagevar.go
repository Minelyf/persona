package badcore

var cache int // core-package-var

// LegacyParser models a pre-rules core type exposed via a package variable. The zero LegacyParser is idle.
type LegacyParser struct{ legacyParser Words }

// ParseNote parses a note via the receiver.
func (p LegacyParser) ParseNote() LegacyParser { return p }

// RestoreNote restores a note via the receiver.
func (p LegacyParser) RestoreNote() LegacyParser { return p }

// Describe is a regular domain method, not a Parse or Restore entry point.
func (p LegacyParser) Describe() bool { return false }

// DefaultParser is package-level state offering Parse/Restore methods (#15088).
var DefaultParser LegacyParser // core-package-var
