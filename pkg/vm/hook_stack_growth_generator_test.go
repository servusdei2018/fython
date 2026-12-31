package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestHookStackGrowthPreservesGeneratorLocals(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	runPySource(t, `
def make_deep_getter():
    ns = {}
    body = "def deep(self):\n    r = 0\n" + ("    r += 0\n" * 160) + "    return r + 42\n"
    exec(body, ns)
    return ns["deep"]

DEEP_GETTER = make_deep_getter()

class Box:
    @property
    def outer(self):
        return self.inner

    inner = property(DEEP_GETTER)

def read_box(label):
    a = "A"
    b = "B"
    c = "C"
    box = Box()
    got = box.outer
    assert label == "HELLO" and a == "A" and b == "B" and c == "C", (label, a, b, c, got)
    return got

def gen_single():
    yield read_box("HELLO")

assert next(gen_single()) == 42

# Exercise a generator expression driving repeated nested property accesses.
items = [Box(), Box(), Box(), Box()]
total = sum(x.outer for x in items)
assert total == 42 * len(items), total
`)

	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("hook stack growth leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
