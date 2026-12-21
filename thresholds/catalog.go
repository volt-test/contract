package thresholds

// Unit is a unit a value may carry.
type Unit struct {
	// Name is the canonical spelling.
	Name string
	// Spellings are all the accepted spellings, Name first.
	Spellings []string
}

// Operators returns the comparison operators, in the order to offer them.
func Operators() []string {
	return []string{"<", "<=", ">", ">=", "=="}
}

// Units returns the units a value of kind k may carry, which match ignoring
// ASCII case only, and whether one is required.
func Units(k Kind) (units []Unit, required bool) {
	unit := func(name string, others ...string) Unit {
		return Unit{Name: name, Spellings: append([]string{name}, others...)}
	}
	switch k {
	case KindDuration:
		// The micro sign and the Greek small mu.
		return []Unit{unit("us", "\u00b5s", "\u03bcs"), unit("ms"), unit("s"), unit("m")}, true
	case KindSize:
		// No unit means bytes.
		return []Unit{unit("b"), unit("kb"), unit("mb"), unit("gb"), unit("kib"), unit("mib"), unit("gib")}, false
	case KindRate:
		return []Unit{unit("%")}, true
	}
	return nil, false
}
