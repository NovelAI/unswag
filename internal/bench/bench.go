// Package bench writes synthetic annotated modules for benchmarks.
package bench

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Corpus describes the size of a synthetic module.
type Corpus struct {
	Packages        int // handler packages, each with its own models package
	RoutesPerPkg    int
	SchemasPerPkg   int
	FieldsPerSchema int
}

// Default is the size the CI ceilings are measured on: 100 routes and 500
// schemas.
var Default = Corpus{Packages: 10, RoutesPerPkg: 10, SchemasPerPkg: 50, FieldsPerSchema: 8}

// Write creates the module in dir.
func Write(dir string, c Corpus) error {
	files := map[string]string{
		"go.mod":  "module example.com/bench\n\ngo 1.27\n",
		"main.go": "// Package main is a synthetic API.\npackage main\n\n//\t@title\t\tBench\n//\t@version\t1\n\nfunc main() {}\n",
	}
	for p := range c.Packages {
		var m strings.Builder
		fmt.Fprintf(&m, "// Package models%d holds models.\npackage models%d\n\nimport \"time\"\n\n", p, p)
		for s := range c.SchemasPerPkg {
			fmt.Fprintf(&m, "// Model%d is model %d.\ntype Model%d struct {\n", s, s, s)
			for f := range c.FieldsPerSchema {
				var typ string
				switch f % 6 {
				case 0:
					typ = "string"
				case 1:
					typ = "int64"
				case 2:
					typ = "*time.Time"
				case 3:
					typ = "[]string"
				case 4:
					typ = fmt.Sprintf("*Model%d", (s+1)%c.SchemasPerPkg) // reference chain covers every model
				case 5:
					typ = "map[string]float64"
				}
				fmt.Fprintf(&m, "\t// Field%d is a field.\n\tField%d %s `json:\"field%d,omitempty\" validate:\"max=10\"`\n", f, f, typ, f)
			}
			m.WriteString("}\n\n")
		}
		files[fmt.Sprintf("models%d/models.go", p)] = m.String()

		var h strings.Builder
		fmt.Fprintf(&h, "// Package api%d holds handlers.\npackage api%d\n\nimport (\n\t\"net/http\"\n\n\tmodels \"example.com/bench/models%d\"\n)\n\n", p, p, p)
		for r := range c.RoutesPerPkg {
			name := fmt.Sprintf("P%dOp%d", p, r)
			fmt.Fprintf(&h, "// %s godoc\n//\n//\t@Summary\tOperation %d\n//\t@Tags\t\tapi%d\n//\t@Param\t\tid\tpath\t\tstring\t\t\ttrue\t\"ID\"\n//\t@Param\t\tq\tquery\t\tint\t\t\t\tfalse\t\"Q\"\n//\t@Param\t\tbody\tbody\t\tmodels.Model%d\ttrue\t\"Body\"\n//\t@Success\t200\t{object}\tmodels.Model%d\n//\t@Failure\t400\t{object}\tmodels.Model0\n//\t@Router\t\t/api%d/op%d/{id} [post]\nfunc %s(w http.ResponseWriter, r *http.Request) {}\n\n",
				name, r, p, r%c.SchemasPerPkg, (r+1)%c.SchemasPerPkg, p, r, name)
		}
		files[fmt.Sprintf("api%d/api.go", p)] = h.String()
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}
