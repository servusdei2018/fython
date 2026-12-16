package pyast

import "testing"

func TestStep26EvalTrailingTokensRejected(t *testing.T) {
	for _, src := range []string{"False )", "1+1 2", "mit)"} {
		if _, err := Parse([]byte(src), ModeEval); err == nil {
			t.Errorf("Parse(%q, eval) succeeded, want SyntaxError", src)
		}
	}
	for _, src := range []string{"1 + 1", "\n1 + 1\n\n"} {
		if _, err := Parse([]byte(src), ModeEval); err != nil {
			t.Errorf("Parse(%q, eval) = %v, want success", src, err)
		}
	}
}

func TestStep26TruncatedEscapesRejected(t *testing.T) {
	for _, src := range []string{`"\x"`, `"\u12"`, `"\U00110000"`, `b"\x"`} {
		if _, err := Parse([]byte(src), ModeEval); err == nil {
			t.Errorf("Parse(%q) succeeded, want SyntaxError", src)
		}
	}
}
