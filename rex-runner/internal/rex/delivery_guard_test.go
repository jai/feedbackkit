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

// Text reaches a tab only through submitInbox, which checks the agent and its input box first. Check command literals
// as well as wrappers.
func TestOnlySubmitInboxTypesIntoATab(t *testing.T) {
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
			in := ""
			if fn != nil {
				in = file.Name.Name + "." + fn.Name.Name
			}
			for n := range ast.Preorder(decl) {
				switch v := n.(type) {
				case *ast.SelectorExpr:
					if (v.Sel.Name == "Paste" || v.Sel.Name == "PressEnter" || v.Sel.Name == "UndoExit") && in != "main.submitInbox" {
						t.Errorf("%s: %s outside submitInbox", fset.Position(v.Pos()), v.Sel.Name)
					}
				case *ast.BasicLit:
					if v.Kind != token.STRING {
						continue
					}
					s, _ := strconv.Unquote(v.Value)
					allowed := s == "send-key" && (in == "rex.DismissDialog" || in == "rex.PressEnter" || in == "rex.UndoExit") || s == "block.event" && in == "rex.Paste"
					if (s == "send" || s == "send-key" || s == "block.event") && !allowed {
						t.Errorf("%s: direct %q in %s", fset.Position(v.Pos()), s, in)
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
