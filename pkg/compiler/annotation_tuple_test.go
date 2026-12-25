package compiler

import (
	"testing"
)

func TestAnnotationStringTupleFormatting(t *testing.T) {
	cases := []struct {
		ann  string
		want string
	}{
		{"()", "()"},
		{"(int,)", "(int,)"},
		{"(int, str)", "(int, str)"},
		{"T[()]", "T[()]"},
		{"T[(a,)]", "T[a,]"},
		{"T[a, b]", "T[a, b]"},
		{"T[(), int]", "T[(), int]"},
		{"T[(a, b), c]", "T[(a, b), c]"},
		{"Callable[[], None]", "Callable[[], None]"},
		{"Union[Tuple[()], List[Any]]", "Union[Tuple[()], List[Any]]"},
	}

	for _, tc := range cases {
		src := "def f() -> " + tc.ann + ":\n    pass\n"
		arena := NewASTArena(64)
		p := NewParser([]byte(src), arena)
		stmts, err := p.ParseModule()
		if err != nil {
			t.Fatalf("parse %q: %v", src, err)
		}
		if len(stmts) != 1 {
			t.Fatalf("parse %q: expected 1 stmt, got %d", src, len(stmts))
		}
		stmt := arena.GetStmt(stmts[0])
		if stmt == nil || stmt.Kind != StmtKindFuncDef {
			t.Fatalf("parse %q: expected FuncDef, got %#v", src, stmt)
		}
		fnDef := &arena.FuncDefs[stmt.Extra]
		c := &Compiler{
			src:   []byte(src),
			arena: arena,
		}
		got := c.annotationString(fnDef.Returns)
		if got != tc.want {
			t.Errorf("%q: annotationString = %q, want %q", tc.ann, got, tc.want)
		}
	}
}
