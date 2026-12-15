package resolve

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// PackageDirs lists directories under root that contain non-test Go files,
// skipping vendor, testdata, hidden and underscore directories, and nested
// modules.
func PackageDirs(root string) ([]string, error) {
	var dirs []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		name := d.Name()
		if p != root {
			if name == "vendor" || name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
				return filepath.SkipDir
			}
		}
		ents, err := os.ReadDir(p)
		if err != nil {
			return err
		}
		for _, e := range ents {
			n := e.Name()
			if !e.IsDir() && strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
				dirs = append(dirs, p)
				break
			}
		}
		return nil
	})
	return dirs, err
}

type nameIndex struct {
	once  sync.Once
	byPkg map[string][]string
	err   error
}

// FindByName returns the packages in the main module whose package name is
// name. swag resolves `pkg.Type` in annotations this way even when the
// annotated file does not import pkg, so slopapi does the same as a
// fallback.
func (r *Resolver) FindByName(name string) ([]*Package, error) {
	idx := &r.names
	idx.once.Do(func() {
		idx.byPkg = map[string][]string{}
		dirs, err := PackageDirs(r.Loader.Main.Dir)
		if err != nil {
			idx.err = err
			return
		}
		for _, d := range dirs {
			if name := r.packageName(d); name != "" {
				idx.byPkg[name] = append(idx.byPkg[name], d)
			}
		}
	})
	if idx.err != nil {
		return nil, idx.err
	}
	var out []*Package
	for _, d := range idx.byPkg[name] {
		p, err := r.LoadDir(d)
		if err == nil && p.Name == name {
			out = append(out, p)
		}
	}
	return out, nil
}
