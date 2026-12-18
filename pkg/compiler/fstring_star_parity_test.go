package compiler

import "testing"

func TestFStringRawBackslashAndBraceParity(t *testing.T) {
	src := `
x = 7
_s_la = "A"
raw_regex = rf'[a-zA-Z_]\w*(?:\.[a-zA-Z_]\w*)*(?={_s_la}*[({{"\'])'
raw_quote = rf'foo\'bar{x}'
nonraw_quote = f'foo\'bar{x}'
escaped_raw = rf'\{{1+1}}'
escaped_nonraw = f'{{1+1}}'
multi = rf'''line {x}
next \{x * 2}'''
nested = f"nested {'x' + 'y'}"
`
	_, v := runPython(t, src)
	checkGlobalString(t, v, "raw_regex", `[a-zA-Z_]\w*(?:\.[a-zA-Z_]\w*)*(?=A*[({"\'`+"])")
	checkGlobalString(t, v, "raw_quote", `foo\'bar7`)
	checkGlobalString(t, v, "nonraw_quote", `foo'bar7`)
	checkGlobalString(t, v, "escaped_raw", `\{1+1}`)
	checkGlobalString(t, v, "escaped_nonraw", `{1+1}`)
	checkGlobalString(t, v, "multi", "line 7\nnext \\14")
	checkGlobalString(t, v, "nested", `nested xy`)
}

func TestStarredExpressionPrecedenceParity(t *testing.T) {
	src := `
a = [1, 2]
n = 3
list_mul = [*a, *[None] * n]
list_add = [*[1, 2] + [3]]
tuple_mul = (*a, *[None] * n)
set_mul = {*a, *[None] * n}
def f(*args):
    return args
call_mul = f(*[1, 2] * 2)
head, *mid, tail = [1, 2, 3, 4]
ok_list = list_mul == [1, 2, None, None, None]
ok_list_add = list_add == [1, 2, 3]
ok_tuple = tuple_mul == (1, 2, None, None, None)
ok_set = set_mul == {1, 2, None}
ok_call = call_mul == (1, 2, 1, 2)
ok_assign = head == 1 and mid == [2, 3] and tail == 4
`
	_, v := runPython(t, src)
	for _, name := range []string{"ok_list", "ok_list_add", "ok_tuple", "ok_set", "ok_call", "ok_assign"} {
		checkGlobalBool(t, v, name, true)
	}
}

func TestStarredExpressionPrecedenceRejectsInvalidForms(t *testing.T) {
	bad := []string{
		`x = [*a or b]`,
		`x = [*a if c else b]`,
		`x = [*a := b]`,
		`f(*a := b)`,
		`a, *b * n = x`,
		`for *a * n, b in x: pass`,
		`*a = x`,
	}
	for _, src := range bad {
		if _, err := CompileString(src); err == nil {
			t.Errorf("CompileString(%q) succeeded, want SyntaxError", src)
		}
	}
}
