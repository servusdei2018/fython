package val

import (
	"testing"
)

func TestContainerFormatQuotesStrings(t *testing.T) {
	cases := []struct {
		name string
		val  Value
		want string
	}{
		{
			name: "list",
			val:  NewListVal(NewStringVal("hello"), NewStringVal("world")),
			want: "['hello', 'world']",
		},
		{
			name: "tuple",
			val:  NewTupleVal(NewStringVal("a"), Int64Val(1)),
			want: "('a', 1)",
		},
		{
			name: "dict",
			val: func() Value {
				d := NewDictVal(2)
				d.AsDict().Set(NewStringVal("x"), Int64Val(3))
				d.AsDict().Set(NewStringVal("y"), NewStringVal("z"))
				return d
			}(),
			want: "{'x': 3, 'y': 'z'}",
		},
		{
			name: "frozenset",
			val:  NewFrozenSetVal(NewStringVal("k")),
			want: "frozenset({'k'})",
		},
	}

	arena := NewShadowArena()
	h0, c0, r0 := arena.LiveCounts()

	var ctx ExecContext
	for _, tc := range cases {
		if got := FormatValueCtx(&ctx, tc.val, "", 0).AsString(); got != tc.want {
			t.Errorf("FormatValueCtx(%s) = %q, want %q", tc.name, got, tc.want)
		}
		if got := PyFormat(&ctx, tc.val, ""); got != tc.want {
			t.Errorf("PyFormat(%s) = %q, want %q", tc.name, got, tc.want)
		}
		if ctx.HasException() {
			t.Fatalf("%s raised unexpected exception: %v", tc.name, ctx.ActiveException)
		}
	}

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("shadow arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
