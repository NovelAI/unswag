// Package cli implements the unswag command line.
package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/novelai/unswag/internal/annot"
)

const usage = `usage: unswag <command> [flags]

commands:
  gen      generate openapi.json and static docs from annotations
  fmt      format annotation comments (swag fmt layout)
  client   generate a Go client from openapi.json
  migrate  rewrite swag annotations to unswag's strict grammar

Run 'unswag <command> -h' for the flags of a command.
`

// Run executes the CLI and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	cmds := map[string]func([]string, io.Writer, io.Writer) error{
		"gen":     runGen,
		"fmt":     runFmt,
		"client":  runClient,
		"migrate": runMigrate,
	}
	cmd, ok := cmds[args[0]]
	if !ok {
		if args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
			fmt.Fprint(stdout, usage)
			return 0
		}
		fmt.Fprintf(stderr, "unswag: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
	if err := cmd(args[1:], stdout, stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		var exit exitError
		if errors.As(err, &exit) {
			return int(exit)
		}
		printErr(stderr, err)
		return 1
	}
	return 0
}

type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit %d", int(e)) }

func printErr(w io.Writer, err error) {
	var ds annot.Diags
	if errors.As(err, &ds) {
		for _, d := range ds {
			fmt.Fprintln(w, printable(relDiag(d)))
		}
		return
	}
	fmt.Fprintf(w, "unswag: %s\n", printable(err.Error()))
}

// printable shows control characters other than newline and tab as Go
// escapes. Errors quote names from documents written by others, and an
// escape sequence among them would otherwise reach the terminal.
func printable(s string) string {
	if !strings.ContainsFunc(s, isHidden) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if isHidden(r) {
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isHidden(r rune) bool {
	return r != '\n' && r != '\t' && (unicode.IsControl(r) || r == '\u2028' || r == '\u2029')
}

func relDiag(d annot.Diag) string {
	if d.Pos.Filename != "" {
		if wd, err := os.Getwd(); err == nil {
			if rel, err := filepath.Rel(wd, d.Pos.Filename); err == nil && !strings.HasPrefix(rel, "..") {
				d.Pos.Filename = rel
			}
		}
	}
	if !d.Pos.IsValid() && d.Pos.Filename == "" {
		return d.Msg
	}
	return d.Error()
}

// pkgName returns pkg, or the base name of the output directory out.
func pkgName(pkg, out string) (string, error) {
	if pkg != "" {
		return pkg, nil
	}
	abs, err := filepath.Abs(out)
	return filepath.Base(abs), err
}

// writeIfChanged writes data to path unless the file already holds it.
func writeIfChanged(path string, data []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

type timer struct {
	w     io.Writer
	on    bool
	start time.Time
}

func newTimer(w io.Writer, on bool) *timer { return &timer{w: w, on: on, start: time.Now()} }

func (t *timer) phase(name string, d time.Duration) {
	if t.on {
		fmt.Fprintf(t.w, "%-8s %8.2fms\n", name, float64(d.Microseconds())/1000)
	}
}

func (t *timer) total() { t.phase("total", time.Since(t.start)) }

func startProfile(path string) (func(), error) {
	if path == "" {
		return func() {}, nil
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		f.Close()
		return nil, err
	}
	return func() { pprof.StopCPUProfile(); f.Close() }, nil
}

type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error {
	for p := range strings.SplitSeq(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			*l = append(*l, p)
		}
	}
	return nil
}
