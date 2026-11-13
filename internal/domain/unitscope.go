package domain

// UnitScope puts a unit of the units server into a mission scope (the
// scopes catalog). A unit has at most one; without one it is in the implicit
// Global scope.
type UnitScope struct {
	ID      string
	UnitID  string
	ScopeID string
	Meta
}
