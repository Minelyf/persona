package invokehttp

// Test accessors for the external test package; production keeps Target's fields unexported.
func TargetID(t Target) string          { return t.id }
func TargetRawRest(t Target) string     { return t.rawRest }
func TargetDecodedRest(t Target) string { return t.decodedRest }
