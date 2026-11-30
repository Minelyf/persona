package badseam

import "slices"

func (n LoopName) TempText() string { // core-accessor
	s := n.name
	return s
}

func (n LoopName) NamedText() (s string) { // core-accessor
	s = n.name
	return
}

func (k RouteKey) BranchText(preferKind bool) string { // core-accessor
	if preferKind {
		return k.kind
	}
	return k.id
}

func (n LoopName) ConvertText() string { // core-accessor
	return string(n.name)
}

func (r *Registry) ClonedLoops() []LoopName { // core-accessor
	return slices.Clone(r.loops)
}

func (n LoopName) getName() string { return n.name }

func (n LoopName) DelegatedText() string { // core-accessor
	return n.getName()
}

func (n LoopName) ReassignedText() string {
	s := n.name
	s = "fixed"
	return s
}
