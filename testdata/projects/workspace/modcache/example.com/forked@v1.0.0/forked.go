// Package forked is the upstream copy in the module cache, which the
// replace in svc/go.mod must hide.
package forked

// Value comes from upstream.
type Value struct {
	FromUpstream bool `json:"fromUpstream"`
}
