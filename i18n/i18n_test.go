package i18n

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

func TestEnglishIsTheDefault(t *testing.T) {
	Set("")
	if got := T("Back"); got != "Back" {
		t.Fatalf("English shows the message as written, got %q", got)
	}
	Set("ko")
	defer Set(English)
	if got := T("Back"); got != "돌아가기" {
		t.Fatalf("Korean shows the translation, got %q", got)
	}
	if got := T("not in the catalog"); got != "not in the catalog" {
		t.Fatalf("a missing translation falls back to English, got %q", got)
	}
	if got := F("%d more", 3); got != "3개 더" {
		t.Fatalf("F fills in the translation, got %q", got)
	}
}

func TestParse(t *testing.T) {
	for in, want := range map[string]string{"ko": Korean, "Korean": Korean, "한국어": Korean, "EN": English, "english": English} {
		if got, ok := Parse(in); !ok || got != want {
			t.Errorf("Parse(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	if _, ok := Parse("klingon"); ok {
		t.Error("an unsupported language must not parse")
	}
}

var verb = regexp.MustCompile(`%(\[\d+\])?[-+#0]*\d*(\.\d+)?[a-zA-Z]`)

// verbs lists a format's verbs, in argument order.
func verbs(s string) []string {
	s = strings.ReplaceAll(s, "%%", "")
	found := verb.FindAllString(s, -1)
	sort.SliceStable(found, func(i, j int) bool { return argIndex(found[i], i) < argIndex(found[j], j) })
	out := make([]string, len(found))
	for i, v := range found {
		out[i] = v[len(v)-1:]
	}
	return out
}

func argIndex(v string, pos int) int {
	if strings.HasPrefix(v, "%[") {
		n, _ := strconv.Atoi(v[2:strings.Index(v, "]")])
		return n - 1
	}
	return pos
}

// A translation takes the same arguments as the English message.
func TestTranslationsKeepTheVerbs(t *testing.T) {
	for en, ko := range ko {
		if a, b := strings.Join(verbs(en), ","), strings.Join(verbs(ko), ","); a != b {
			t.Errorf("%q has verbs %s but its translation %q has %s", en, a, ko, b)
		}
	}
}

// Every message the code wraps in T or F with a literal has a Korean
// translation, and no Korean text is left in the code outside the catalog.
func TestEveryMessageIsTranslated(t *testing.T) {
	fset := token.NewFileSet()
	root := ".."
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); name == ".git" || name == "i18n" || name == "assets" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		keep := map[int]bool{}
		for _, cg := range f.Comments {
			for _, c := range cg.List {
				if strings.Contains(c.Text, "i18n:keep") {
					keep[fset.Position(c.Pos()).Line] = true
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.BasicLit:
				if n.Kind == token.STRING && hasHangul(n.Value) && !keep[fset.Position(n.Pos()).Line] {
					t.Errorf("%s: Korean text in code — wrap the English in i18n.T and put this in ko.go", fset.Position(n.Pos()))
				}
			case *ast.CallExpr:
				sel, ok := n.Fun.(*ast.SelectorExpr)
				if !ok || len(n.Args) == 0 {
					return true
				}
				if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "i18n" || (sel.Sel.Name != "T" && sel.Sel.Name != "F") {
					return true
				}
				if s, ok := constString(n.Args[0]); ok {
					if _, found := ko[s]; !found {
						t.Errorf("%s: no Korean for %q", fset.Position(n.Pos()), s)
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// constString evaluates a string literal or a + of them.
func constString(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(e.Value)
		return s, err == nil
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		a, ok1 := constString(e.X)
		b, ok2 := constString(e.Y)
		return a + b, ok1 && ok2
	case *ast.ParenExpr:
		return constString(e.X)
	}
	return "", false
}

func hasHangul(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}
