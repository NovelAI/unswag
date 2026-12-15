// Package modload maps import paths to directories without running the go
// command. It reads go.work, go.mod, vendor/modules.txt and the module cache
// layout directly, and falls back to `go list -find`, once per import path,
// for anything it cannot place.
package modload

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"go/version"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// Module is a module whose source is on disk.
type Module struct {
	Path string
	Dir  string
}

// Loader resolves import paths to directories.
type Loader struct {
	// Main holds the module containing the start directory.
	Main Module
	// Workspace modules, including Main. Without go.work, only Main.
	mods []Module
	// replace maps module path (and optionally path@version) to a directory
	// or a module version.
	replace  map[string]module.Version
	require  map[string]string // module path -> selected version
	vendor   map[string]bool   // module paths listed in vendor/modules.txt
	modcache string

	mu     sync.Mutex
	cache  map[string]string
	goroot string
	// GoCommands counts runs of the go command: `go list -find` for a path
	// the locator cannot place, and `go env GOROOT` for a standard-library
	// type slopapi does not know.
	GoCommands int
}

// New finds the module (and workspace, if any) containing dir.
func New(dir string) (*Loader, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	l := &Loader{
		replace: map[string]module.Version{},
		require: map[string]string{},
		cache:   map[string]string{},
	}
	modPath, err := findUp(dir, "go.mod")
	if err != nil {
		return nil, err
	}
	mainMod, err := l.readMod(modPath)
	if err != nil {
		return nil, err
	}
	l.Main = mainMod
	workPath := ""
	switch gowork := os.Getenv("GOWORK"); gowork {
	case "off":
	case "":
		workPath, _ = findUp(dir, "go.work")
	default:
		workPath = gowork
	}
	if workPath != "" {
		if err := l.readWork(workPath); err != nil {
			return nil, err
		}
	} else {
		l.mods = []Module{mainMod}
		l.readVendor(filepath.Join(mainMod.Dir, "vendor", "modules.txt"))
	}
	l.modcache = modCache()
	return l, nil
}

// checkGo reports an error when a go.mod or go.work declares a Go version
// newer than the one slopapi was built with. Such a build may not parse the
// code or its build tags, may format doc comments differently from gofmt,
// and documents its own Go version's encoding/json rules, so it stops
// rather than write a document that may be wrong. A development build of
// Go is not checked.
func checkGo(file, v string) error {
	built := version.Lang(runtime.Version())
	want := version.Lang("go" + v)
	if built == "" || want == "" || version.Compare(want, built) <= 0 {
		return nil
	}
	return fmt.Errorf("%s: go %s is newer than the Go this slopapi was built with (%s); rebuild slopapi with Go %s or newer", file, v, runtime.Version(), strings.TrimPrefix(want, "go"))
}

// CheckGoVersion finds the go.mod for dir, parses it strictly, and reports
// an error when it cannot be read or declares a Go version newer than
// slopapi's (see checkGo). Without a go.mod it reports nothing.
func CheckGoVersion(dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	path, err := findUp(dir, "go.mod")
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	f, err := modfile.Parse(path, data, nil)
	if err != nil {
		return err
	}
	if f.Go != nil {
		return checkGo(path, f.Go.Version)
	}
	return nil
}

func findUp(dir, name string) (string, error) {
	for d := dir; ; {
		p := filepath.Join(d, name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", fmt.Errorf("no %s found in %s or any parent", name, dir)
		}
		d = parent
	}
}

func (l *Loader) readMod(path string) (Module, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Module{}, err
	}
	// Every go.mod read here belongs to a main or workspace module, so
	// parse it strictly: ParseLax drops replace and exclude directives.
	f, err := modfile.Parse(path, data, nil)
	if err != nil {
		return Module{}, err
	}
	if f.Module == nil {
		return Module{}, fmt.Errorf("%s: no module directive", path)
	}
	if f.Go != nil {
		if err := checkGo(path, f.Go.Version); err != nil {
			return Module{}, err
		}
	}
	dir := filepath.Dir(path)
	for _, r := range f.Require {
		if v, ok := l.require[r.Mod.Path]; !ok || semver.Compare(r.Mod.Version, v) > 0 {
			l.require[r.Mod.Path] = r.Mod.Version
		}
	}
	for _, r := range f.Replace {
		l.addReplace(dir, r, false)
	}
	return Module{Path: f.Module.Mod.Path, Dir: dir}, nil
}

func (l *Loader) addReplace(base string, r *modfile.Replace, override bool) {
	key := r.Old.Path
	if r.Old.Version != "" {
		key += "@" + r.Old.Version
	}
	if _, exists := l.replace[key]; exists && !override {
		return
	}
	to := r.New
	if to.Version == "" && !filepath.IsAbs(to.Path) {
		to.Path = filepath.Join(base, to.Path)
	}
	l.replace[key] = to
}

func (l *Loader) readWork(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	wf, err := modfile.ParseWork(path, data, nil)
	if err != nil {
		return err
	}
	if wf.Go != nil {
		if err := checkGo(path, wf.Go.Version); err != nil {
			return err
		}
	}
	base := filepath.Dir(path)
	// go.work replaces win over go.mod replaces.
	for _, r := range wf.Replace {
		l.addReplace(base, r, true)
	}
	for _, u := range wf.Use {
		dir := u.Path
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(base, dir)
		}
		m, err := l.readMod(filepath.Join(dir, "go.mod"))
		if err != nil {
			return err
		}
		l.mods = append(l.mods, m)
	}
	return nil
}

func (l *Loader) readVendor(path string) {
	// The go command uses vendor/ unless -mod=mod or -mod=readonly says
	// otherwise, in GOFLAGS or in the go env -w file.
	flags := os.Getenv("GOFLAGS")
	if flags == "" {
		flags = goEnvFile("GOFLAGS")
	}
	if strings.Contains(flags, "-mod=mod") || strings.Contains(flags, "-mod=readonly") {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	l.vendor = map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) >= 2 && f[0] == "#" {
			l.vendor[f[1]] = true
		}
	}
}

func modCache() string {
	if v := os.Getenv("GOMODCACHE"); v != "" {
		return v
	}
	if v := goEnvFile("GOMODCACHE"); v != "" {
		return v
	}
	gopath := os.Getenv("GOPATH")
	if gopath == "" {
		gopath = goEnvFile("GOPATH")
	}
	if gopath == "" {
		home, _ := os.UserHomeDir()
		gopath = filepath.Join(home, "go")
	}
	return filepath.Join(filepath.SplitList(gopath)[0], "pkg", "mod")
}

// goEnvFile reads a key from the file written by `go env -w`.
func goEnvFile(key string) string {
	path := os.Getenv("GOENV")
	if path == "off" {
		return ""
	}
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return ""
		}
		path = filepath.Join(dir, "go", "env")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), key+"="); ok {
			return v
		}
	}
	return ""
}

// IsStd reports whether path looks like a standard library import path.
func IsStd(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	return !strings.Contains(first, ".")
}

// Dir returns the directory holding the package with the given import path.
func (l *Loader) Dir(path string) (string, error) {
	l.mu.Lock()
	if d, ok := l.cache[path]; ok {
		l.mu.Unlock()
		return d, nil
	}
	l.mu.Unlock()
	d, err := l.locate(path)
	if err != nil {
		return "", err
	}
	l.mu.Lock()
	l.cache[path] = d
	l.mu.Unlock()
	return d, nil
}

func (l *Loader) locate(path string) (string, error) {
	// Workspace modules, then required modules, then the standard library:
	// module paths need not contain a dot, so the "no dot means std" rule
	// only applies to paths that no module claims.
	// A directory under a workspace module that has its own go.mod is a
	// nested module, which the go command loads at the required version.
	if m, ok := longest(path, l.mods, func(m Module) string { return m.Path }); ok {
		if d := join(m.Dir, path, m.Path); !nestedModule(m.Dir, d) {
			return checkDir(d, path)
		}
	}
	modPath, ok := longestKey(path, l.require)
	if !ok {
		if IsStd(path) {
			root, err := l.goRoot()
			if err != nil {
				return "", err
			}
			return checkDir(filepath.Join(root, "src", filepath.FromSlash(path)), path)
		}
		return l.goList(path)
	}
	version := l.require[modPath]
	// In vendor mode the go command reads vendor/ even for replaced modules.
	if l.vendor[modPath] {
		return checkDir(filepath.Join(l.Main.Dir, "vendor", filepath.FromSlash(path)), path)
	}
	if to, ok := l.replace[modPath+"@"+version]; ok {
		return l.replaced(to, path, modPath)
	}
	if to, ok := l.replace[modPath]; ok {
		return l.replaced(to, path, modPath)
	}
	modDir, err := l.cacheDir(module.Version{Path: modPath, Version: version})
	if err != nil {
		return "", err
	}
	d := join(modDir, path, modPath)
	if _, err := os.Stat(d); err != nil {
		return l.goList(path)
	}
	return d, nil
}

func (l *Loader) replaced(to module.Version, path, modPath string) (string, error) {
	if to.Version == "" {
		return checkDir(join(to.Path, path, modPath), path)
	}
	modDir, err := l.cacheDir(to)
	if err != nil {
		return "", err
	}
	return checkDir(join(modDir, path, modPath), path)
}

// cacheDir returns the module cache directory of a module version.
func (l *Loader) cacheDir(m module.Version) (string, error) {
	esc, err := module.EscapePath(m.Path)
	if err != nil {
		return "", err
	}
	escV, err := module.EscapeVersion(m.Version)
	if err != nil {
		return "", err
	}
	return filepath.Join(l.modcache, filepath.FromSlash(esc)+"@"+escV), nil
}

// nestedModule reports whether dir, inside the module at root, belongs to a
// module of its own: a go.mod between dir and root.
func nestedModule(root, dir string) bool {
	for d := dir; d != root && len(d) > len(root); d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return true
		}
	}
	return false
}

func join(modDir, path, modPath string) string {
	rel := strings.TrimPrefix(strings.TrimPrefix(path, modPath), "/")
	return filepath.Join(modDir, filepath.FromSlash(rel))
}

func checkDir(d, path string) (string, error) {
	if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("package %s: directory %s not found", path, d)
	}
	return d, nil
}

func within(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func longest[T any](path string, items []T, key func(T) string) (T, bool) {
	var best T
	found := false
	for _, it := range items {
		k := key(it)
		if within(path, k) && (!found || len(k) > len(key(best))) {
			best, found = it, true
		}
	}
	return best, found
}

func longestKey(path string, m map[string]string) (string, bool) {
	best := ""
	for k := range m {
		if within(path, k) && len(k) > len(best) {
			best = k
		}
	}
	return best, best != ""
}

func (l *Loader) goRoot() (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.goroot != "" {
		return l.goroot, nil
	}
	if v := os.Getenv("GOROOT"); v != "" {
		l.goroot = v
		return v, nil
	}
	l.GoCommands++
	cmd := exec.Command("go", "env", "GOROOT")
	cmd.Dir = l.Main.Dir
	out, err := cmd.Output()
	if err != nil {
		if root := runtime.GOROOT(); root != "" { //nolint:staticcheck // last resort
			l.goroot = root
			return root, nil
		}
		return "", fmt.Errorf("go env GOROOT: %w", err)
	}
	l.goroot = strings.TrimSpace(string(out))
	return l.goroot, nil
}

func (l *Loader) goList(path string) (string, error) {
	l.mu.Lock()
	l.GoCommands++
	l.mu.Unlock()
	cmd := exec.Command("go", "list", "-find", "-f", "{{.Dir}}", path)
	cmd.Dir = l.Main.Dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	d := strings.TrimSpace(string(out))
	if d == "" {
		return "", fmt.Errorf("package %s: go list found no directory", path)
	}
	return d, nil
}

// ImportPath returns the import path of a directory inside one of the
// workspace modules.
func (l *Loader) ImportPath(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	var m Module
	ok := false
	for _, c := range l.mods {
		if rel, err := filepath.Rel(c.Dir, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) &&
			(!ok || len(c.Dir) > len(m.Dir)) {
			m, ok = c, true
		}
	}
	if !ok {
		return "", fmt.Errorf("%s is not inside a module", dir)
	}
	rel, err := filepath.Rel(m.Dir, dir)
	if err != nil {
		return "", err
	}
	if rel == "." {
		return m.Path, nil
	}
	return m.Path + "/" + filepath.ToSlash(rel), nil
}
