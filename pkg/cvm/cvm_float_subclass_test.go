//go:build cvm && cgo

package cvm

import "testing"

func TestFloatSubclassOpsZeroLeak(t *testing.T) {
	v := NewVM()

	execPy(t, v, `
class SubFloat(float):
    pass

x = SubFloat(3.5)
assert repr(x) == "3.5", repr(x)
assert str(x) == "3.5", str(x)
assert float(x) == 3.5
assert x.real == 3.5
assert x + 1.0 == 4.5
assert 1.0 + x == 4.5
assert isinstance(x, float)
assert isinstance(x, SubFloat)

bad_err = False
try:
    SubFloat("not-a-float")
except ValueError:
    bad_err = True
assert bad_err
`)

	v.Close()
	if lo := v.LiveObjects(); lo != 0 {
		t.Fatalf("LiveObjects() = %d, want 0", lo)
	}
	if lh := v.LiveGoHandles(); lh != 0 {
		t.Fatalf("LiveGoHandles() = %d, want 0", lh)
	}
}
