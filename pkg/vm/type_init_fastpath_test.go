package vm_test

import "testing"

// TestTypeInitFastPathSelfBinding exercises the OP_CALL_TYPE_INIT inline
// fast path (which hands the fresh instance to pushFrameFast's type-init
// branch) over many iterations so the call-site cache is warm, verifying that
// self is bound to the freshly allocated instance for every call.
func TestTypeInitFastPathSelfBinding(t *testing.T) {
	eng, v := runPySource(t, `
class Counter:
    made = 0

    def __init__(self):
        Counter.made += 1
        self.n = Counter.made

last = None
seen = 0
for i in range(2000):
    c = Counter()
    assert c.n == i + 1, "self not bound to the fresh instance"
    last = c
    seen += 1

assert Counter.made == 2000
assert last.n == 2000
assert seen == 2000

class Point:
    def __init__(self, x, y):
        self.x = x
        self.y = y

total = 0
for i in range(2000):
    p = Point(i, i + 1)
    total += p.x + p.y
assert total == sum(2 * i + 1 for i in range(2000))
`)
	defer eng.ReleaseVM(v)
}

// TestTypeInitFastPathOrdering verifies the type-init ordering guarantees: a
// no-arg class with no __init__ still yields a usable instance, __init__
// returning non-None raises TypeError, and explicit __new__/__init__ pairs on
// primitive subclasses behave like the slow path.
func TestTypeInitFastPathOrdering(t *testing.T) {
	eng, v := runPySource(t, `
class Plain:
    pass

objs = [Plain() for _ in range(500)]
assert all(isinstance(o, Plain) for o in objs)
assert len({id(o) for o in objs}) == 500

class IntBox(int):
    def __new__(cls, val):
        return super().__new__(cls, val)

    def __init__(self, val):
        self.tag = val * 2

for i in range(500):
    b = IntBox(i)
    assert b == i
    assert b.tag == i * 2
    assert isinstance(b, IntBox)

class StrBox(str):
    __slots__ = ("mark",)

    def __init__(self, text):
        self.mark = text + "!"

for i in range(200):
    s = StrBox("v%d" % i)
    assert s == "v%d" % i
    assert s.mark == "v%d!" % i
`)
	defer eng.ReleaseVM(v)
}

// TestTypeInitInitReturningNonNoneRaises verifies that an __init__ returning a
// non-None value aborts construction with a TypeError on the type-init path.
func TestTypeInitInitReturningNonNoneRaises(t *testing.T) {
	_, v := runPy(t, `
class BadInit:
    def __init__(self):
        return 5

results = []
for _ in range(50):
    results.append(BadInit())
`)
	exc := v.UnhandledException()
	if exc.IsNone() {
		t.Fatal("expected TypeError from __init__ returning non-None, got none")
	}
	if got := exc.Type().Name; got != "TypeError" {
		t.Fatalf("unhandled exception type = %q, want TypeError", got)
	}
}
