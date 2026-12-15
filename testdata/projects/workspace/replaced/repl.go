// Package repl is reached through a go.work replace directive.
package repl

// Item comes from a replaced module.
type Item struct {
	SKU string `json:"sku"`
}
