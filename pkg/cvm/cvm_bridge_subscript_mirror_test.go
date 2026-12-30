//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestBridgeSubscriptMirrorAndCmath(t *testing.T) {
	v := NewVM()

	// Exercise cmath through CVM bridge including custom __complex__, __float__,
	// __index__ coercions and keyword-only isclose arguments.
	execPy(t, v, `
import cmath
import math

class OnlyComplex:
    def __complex__(self):
        return 3 + 4j

class OnlyFloat:
    def __float__(self):
        return 4.0

class OnlyIndex:
    def __index__(self):
        return 4

assert cmath.sqrt(OnlyComplex()) == (2 + 1j)
assert cmath.sqrt(OnlyFloat()) == (2 + 0j)
assert cmath.sqrt(OnlyIndex()) == (2 + 0j)
assert cmath.isclose(1 + 1e-10j, 1 + 0j, rel_tol=1e-9, abs_tol=0.0)
assert math.isclose(cmath.polar(complex(math.inf, math.inf))[1], math.pi / 4)

class BaseForm:
    def __init__(self, fn):
        self._fn = fn
    def __getitem__(self, key):
        return self._fn(key)

class SubForm(BaseForm):
    def __getitem__(self, key):
        if not isinstance(key, tuple):
            key = (key,)
        return self._fn(*key)

form = SubForm(lambda *args: ("form", args))
assert form[1] == ("form", (1,))
assert form[1, 2] == ("form", (1, 2))
`)

	// Verify mirror subscript via Go val.GetItemCtx directly.
	h, ok := v.GetGlobal("form")
	if !ok {
		t.Fatal("global 'form' not found")
	}
	goForm := v.cvmValToGoVal(h.val, nil)
	h.Release()
	_, ctx := v.ensureGoHost()
	res := val.GetItemCtx(ctx, goForm, val.Int64Val(7))
	if ctx.HasException() {
		t.Fatalf("GetItemCtx raised exception: %v", ctx.ActiveException)
	}
	if !res.IsTuple() {
		t.Fatalf("GetItemCtx returned %v, want tuple", res)
	}
	v.Close()
	if lo, lh := v.LiveObjects(), v.LiveGoHandles(); lo != 0 || lh != 0 {
		t.Fatalf("leak detected after Close: LiveObjects=%d LiveGoHandles=%d", lo, lh)
	}
}
