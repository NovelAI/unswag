// Package uuid stands in for github.com/gofrs/uuid/v5: a major version
// suffix on a module slopapi knows.
package uuid

// UUID is 16 bytes, written as text.
type UUID [16]byte

// MarshalText writes the canonical form.
func (u UUID) MarshalText() ([]byte, error) {
	return []byte("00000000-0000-0000-0000-000000000000"), nil
}
