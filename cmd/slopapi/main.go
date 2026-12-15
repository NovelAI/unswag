// Command slopapi generates OpenAPI 3.1 specs, static docs and Go clients
// from swag-style annotations.
package main

import (
	"os"
	"runtime/debug"

	"github.com/novelai/slopapi/internal/cli"
)

func main() {
	// slopapi runs for tens of milliseconds and allocates a lot; collecting
	// less often saves more time than the extra memory costs. GOGC in the
	// environment still wins.
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(400)
	}
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
