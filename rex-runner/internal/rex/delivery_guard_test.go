package rex

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// All inbox text goes over pager-hub target-exec. Only the watchdog can
// dismiss a dialog with Escape. Check command literals as well as wrappers.
func TestNoDirectRexDelivery(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			fn, _ := decl.(*ast.FuncDecl)
			for n := range ast.Preorder(decl) {
				switch v := n.(type) {
				case *ast.Ident:
					switch v.Name {
					case "SendText", "SendPrompt", "SendKey":
						t.Errorf("%s: use pager-hub for inbox delivery instead of %s", fset.Position(v.Pos()), v.Name)
					}
				case *ast.BasicLit:
					if v.Kind != token.STRING {
						continue
					}
					s, _ := strconv.Unquote(v.Value)
					if s == "send-key" && file.Name.Name == "rex" && fn != nil && fn.Name.Name == "DismissDialog" {
						continue
					}
					if s == "send" || s == "send-key" || s == "block.event" {
						t.Errorf("%s: direct %q bypasses pager-hub", fset.Position(v.Pos()), s)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
