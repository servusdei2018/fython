package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestFrameLocalsReadsGeneratorStack(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	runPySource(t, `
import sys

def capture(a, b=1, c=2, d=3):
    snap = locals().copy()
    f = sys._getframe()
    assert snap["a"] == a and snap["b"] == b and snap["c"] == c and snap["d"] == d, snap
    assert f.f_locals["a"] == a and f.f_locals["b"] == b, dict(f.f_locals)
    return snap["a"] + snap["b"] + snap["c"] + snap["d"]

def caller(x):
    return capture(x)

# Direct call baseline
assert caller(10) == 16

# Called from generator expression (private generator stack)
total = sum(caller(i) for i in (10, 20, 30))
assert total == (16 + 26 + 36), total

# Called from explicit generator function
def gen():
    for i in (1, 2):
        yield caller(i)

assert list(gen()) == [7, 8]
`)

	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("frame locals generator stack leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
