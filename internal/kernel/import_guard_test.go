package kernel_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestNoImportOfATDD guards the lower layers: no Go file (tests included)
// under internal/kernel or internal/diagrams may import internal/atdd. The
// ATDD runner sits above them, so such an import is a back-edge that blocks
// extracting the runner (#222).
func TestNoImportOfATDD(t *testing.T) {
	t.Parallel()
	const banned = "github.com/optivem/gh-optivem/internal/atdd"
	fset := token.NewFileSet()
	for _, root := range []string{".", filepath.Join("..", "diagrams")} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			af, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, imp := range af.Imports {
				p, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					return err
				}
				if p == banned || strings.HasPrefix(p, banned+"/") {
					t.Errorf("%s imports %q: internal/kernel and internal/diagrams must not depend on internal/atdd", path, p)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
}
