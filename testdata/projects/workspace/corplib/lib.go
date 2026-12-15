// Package lib has a module path without a dot, reached through a replace.
package lib

// Thing comes from a dotless module.
type Thing struct {
	Corp bool `json:"corp"`
}
