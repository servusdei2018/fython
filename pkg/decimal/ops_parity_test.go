package decimal

import "testing"

// TestNilContextExactOps guards the regression where Rem passes a nil context
// to Mul/Add for unrounded intermediates: the uint128 fast path must treat a
// nil context as "exact, no rounding" instead of dereferencing it.
func TestNilContextExactOps(t *testing.T) {
	seven, _ := Parse("7")
	four, _ := Parse("4")
	if r, sigs := Rem(seven, four, nil); sigs != 0 || r.ToString(true) != "3" {
		t.Fatalf("Rem(7,4,nil) = %s/%b, want 3/0", r.ToString(true), sigs)
	}
	if r, _ := Mul(seven, four, nil); r.ToString(true) != "28" {
		t.Fatalf("Mul(7,4,nil) = %s, want 28", r.ToString(true))
	}
	if r, _ := Add(seven, four, nil); r.ToString(true) != "11" {
		t.Fatalf("Add(7,4,nil) = %s, want 11", r.ToString(true))
	}
	if r, _ := Sub(seven, four, nil); r.ToString(true) != "3" {
		t.Fatalf("Sub(7,4,nil) = %s, want 3", r.ToString(true))
	}
}

// TestDivideIntegerTruncates verifies GDA divide-integer: // truncates toward
// zero and % takes the sign of the dividend, matching CPython 3.15.2.
func TestDivideIntegerTruncates(t *testing.T) {
	ctx := DefaultContext()
	cases := []struct{ a, b, q, r string }{
		{"7", "4", "1", "3"},
		{"-7", "4", "-1", "-3"},
		{"7", "-4", "-1", "3"},
		{"-7", "-4", "1", "-3"},
	}
	for _, c := range cases {
		a, _ := Parse(c.a)
		b, _ := Parse(c.b)
		q, _ := FloorDiv(a, b, &ctx)
		if q.ToString(true) != c.q {
			t.Fatalf("%s // %s = %s, want %s", c.a, c.b, q.ToString(true), c.q)
		}
		r, _ := Rem(a, b, &ctx)
		if r.ToString(true) != c.r {
			t.Fatalf("%s %% %s = %s, want %s", c.a, c.b, r.ToString(true), c.r)
		}
		qq, rr, _ := DivMod(a, b, &ctx)
		if qq.ToString(true) != c.q || rr.ToString(true) != c.r {
			t.Fatalf("DivMod(%s,%s) = (%s,%s), want (%s,%s)",
				c.a, c.b, qq.ToString(true), rr.ToString(true), c.q, c.r)
		}
	}
}
