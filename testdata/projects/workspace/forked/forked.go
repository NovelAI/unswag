// Package forked is the local fork that a go.mod replace selects.
package forked

// Value comes from the fork.
type Value struct {
	FromFork bool `json:"fromFork"`
}
