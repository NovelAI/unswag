package cli

import (
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"testing"
	"time"

	"github.com/novelai/slopapi/internal/bench"
)

func corpus(tb testing.TB) (dir, spec string) {
	tb.Helper()
	dir = tb.TempDir()
	if err := bench.Write(dir, bench.Default); err != nil {
		tb.Fatal(err)
	}
	spec = filepath.Join(dir, "docs", "openapi.json")
	return dir, spec
}

func run(tb testing.TB, args ...string) {
	tb.Helper()
	if code := Run(args, io.Discard, io.Discard); code != 0 {
		tb.Fatalf("slopapi %v: exit %d", args, code)
	}
}

// BenchmarkGen measures `slopapi gen` (spec and docs) on 100 routes and
// 500 schemas.
func BenchmarkGen(b *testing.B) {
	dir, _ := corpus(b)
	out := filepath.Join(dir, "docs")
	for b.Loop() {
		run(b, "gen", "-d", dir, "-o", out)
	}
}

// BenchmarkClient measures `slopapi client` on the same corpus's spec.
func BenchmarkClient(b *testing.B) {
	dir, spec := corpus(b)
	run(b, "gen", "-d", dir, "-o", filepath.Join(dir, "docs"))
	out := filepath.Join(dir, "client", "benchclient")
	for b.Loop() {
		run(b, "client", "-spec", spec, "-o", out)
	}
}

// TestPerformanceCeiling fails when the median of five runs exceeds a fixed
// ceiling: 300ms for gen and 150ms for client, against about 55ms and 25ms
// on a laptop and seconds for swag and go-swagger. Set SLOPAPI_PERF=1 to run.
func TestPerformanceCeiling(t *testing.T) {
	if os.Getenv("SLOPAPI_PERF") == "" {
		t.Skip("set SLOPAPI_PERF=1 to check performance ceilings")
	}
	// Match the GC setting of cmd/slopapi.
	defer debug.SetGCPercent(debug.SetGCPercent(400))
	dir, spec := corpus(t)
	docs := filepath.Join(dir, "docs")
	client := filepath.Join(dir, "client", "benchclient")
	median := func(f func()) time.Duration {
		var ds []time.Duration
		for range 5 {
			t0 := time.Now()
			f()
			ds = append(ds, time.Since(t0))
		}
		slices.Sort(ds)
		return ds[2]
	}
	genTime := median(func() { run(t, "gen", "-d", dir, "-o", docs) })
	clientTime := median(func() { run(t, "client", "-spec", spec, "-o", client) })
	t.Logf("gen %v, client %v (100 routes, 500 schemas)", genTime, clientTime)
	if genTime > 300*time.Millisecond {
		t.Errorf("gen median %v exceeds the 300ms ceiling", genTime)
	}
	if clientTime > 150*time.Millisecond {
		t.Errorf("client median %v exceeds the 150ms ceiling", clientTime)
	}
	for _, f := range []string{"client.go", "models.go", "operations.go"} {
		gofmtClean(t, f, read(t, filepath.Join(client, f)))
	}
	goTest(t, dir, "./client/...")
}
