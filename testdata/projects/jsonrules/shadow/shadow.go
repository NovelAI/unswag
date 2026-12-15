// Package shadow declares types named like predeclared ones.
package shadow

// byte is a string here, so a []byte field is an array of strings.
type byte string

// int is a struct here, so ",string" does not apply.
type int struct {
	B bool `json:"b"`
}

// Holder uses the package's byte and int.
type Holder struct {
	B     byte   `json:"b"`
	Bytes []byte `json:"bytes"`
	N     int    `json:"n,string"`
}
