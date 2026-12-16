package compiler

import (
	"strings"
	"testing"
)

// Eval-mode input must be consumed completely: trailing unmatched tokens are
// a SyntaxError, matching CPython compile(..., "eval").
func TestStep26EvalTrailingTokensRejected(t *testing.T) {
	for _, src := range []string{"False )", "mit)", "1+1 2", "1+1;", "x y"} {
		if _, err := CompileSourceMode([]byte(src), "", ModeEval); err == nil {
			t.Errorf("compile(%q, eval) succeeded, want SyntaxError", src)
		}
	}
	// CPython calls out unmatched closers specifically.
	_, err := CompileSourceMode([]byte("False )"), "", ModeEval)
	if err == nil || !strings.Contains(err.Error(), "unmatched ')'") {
		t.Errorf("unmatched paren error = %v, want unmatched ')'", err)
	}
}

func TestStep26EvalAcceptedForms(t *testing.T) {
	for _, src := range []string{"1 + 1", "1 + 1\n", "1 + 1\n\n", "\n1 + 1", "(1 + 1)", "  # note\n1 + 1", "'a' 'b'"} {
		if _, err := CompileSourceMode([]byte(src), "", ModeEval); err != nil {
			t.Errorf("compile(%q, eval) = %v, want success", src, err)
		}
	}
}

func TestStep26EvalLeadingIndentIsIndentationError(t *testing.T) {
	_, err := CompileSourceMode([]byte(" 1 + 1"), "", ModeEval)
	if err == nil || !strings.HasPrefix(err.Error(), "IndentationError:") {
		t.Errorf("leading indent error = %v, want IndentationError", err)
	}
	_, err = CompileSourceMode([]byte(" 1 + 1"), "", ModeSingle)
	if err == nil || !strings.HasPrefix(err.Error(), "IndentationError:") {
		t.Errorf("single-mode leading indent error = %v, want IndentationError", err)
	}
}

// Truncated or illegal hex escapes in string/bytes literals are compile-time
// SyntaxErrors in CPython, not literal backslash sequences.
func TestStep26TruncatedEscapesRejected(t *testing.T) {
	for _, src := range []string{
		`"\x"`, `"\x1"`, `"\xg1"`, `"\u12"`, `"\u12zz"`, `"\U00110000"`, `"\U0011000"`,
		`b"\x"`, `b"\x1"`, `x = "\x"`, `f"\x"`,
	} {
		if _, err := CompileString(src); err == nil {
			t.Errorf("compile(%q) succeeded, want SyntaxError", src)
		}
	}
	_, err := CompileString(`"\x"`)
	if err == nil || !strings.Contains(err.Error(), `truncated \xXX escape`) {
		t.Errorf("truncated \\x error = %v, want truncated \\xXX escape", err)
	}
	_, err = CompileString(`"\U00110000"`)
	if err == nil || !strings.Contains(err.Error(), "illegal Unicode character") {
		t.Errorf("illegal \\U error = %v, want illegal Unicode character", err)
	}
}

// The exception path of a with statement must hand __exit__ the real
// traceback object (exc.__traceback__), as CPython does.
func TestStep26WithExitReceivesTraceback(t *testing.T) {
	src := `
seen = []
class CM:
    def __enter__(self):
        return self
    def __exit__(self, et, ev, tb):
        seen.append((et.__name__ if et else None, tb.tb_lineno if tb else None, tb.tb_frame.f_code.co_name if tb else None))
        return False
try:
    with CM():
        raise ValueError("boom")
except ValueError:
    pass
`
	_, v := runPython(t, src)
	seenVal, ok := v.GetGlobal("seen")
	if !ok || !seenVal.IsList() || len(seenVal.AsList().Items) != 1 {
		t.Fatalf("seen = %v, want one entry", seenVal)
	}
	entry := seenVal.AsList().Items[0].AsTuple().Items
	if entry[0].AsString() != "ValueError" || entry[1].AsInt64() != 11 || entry[2].AsString() != "<module>" {
		t.Fatalf("seen entry = %v, want (ValueError, 11, <module>)", entry)
	}
}

func TestStep26ValidEscapesStillCompile(t *testing.T) {
	for _, src := range []string{
		`"\x41"`, `"\u00e9"`, `"\U0001F600"`, `"\ud800"`, `"\ud83d\ude00"`,
		`b"\x41"`, `b"\u12"`, `b"\U00110000"`, `"\n\t\\"`, `r"\x"`,
	} {
		if _, err := CompileString(src); err != nil {
			t.Errorf("compile(%q) = %v, want success", src, err)
		}
	}
}
