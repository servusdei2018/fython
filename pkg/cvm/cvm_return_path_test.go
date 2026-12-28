//go:build cvm && cgo

package cvm

import "testing"

// TestCvmReturnPathNoExceptionGuardZeroLeak exercises the cold return path
// (refcount-1 object locals, closure cells, generator return, return from an
// active exception handler, and the no-exception guard) and verifies teardown
// leaves no live CVM objects or Go handles behind.
func TestCvmReturnPathNoExceptionGuardZeroLeak(t *testing.T) {
	v := NewVM()
	execPy(t, v, `
def ret_str(n):
    s = "local-" + str(n)
    return len(s)

def ret_many():
    a = "alpha"
    b = "beta"
    c = (1, 2)
    return a + b

def make_closure(k):
    def inner(n):
        return n + k
    return inner

def ret_with_exc():
    try:
        raise ValueError("boom")
    except ValueError as e:
        return str(e)

def ret_in_finally():
    try:
        return 11
    finally:
        pass

def gen(n):
    s = "g" * n
    yield len(s)
    return len(s) + 1

def raise_or_return(i):
    try:
        if i % 2:
            raise ValueError("odd")
        return "even"
    except ValueError:
        return "caught"

r1 = ret_str(3)
r2 = ret_many()
cl = make_closure(7)
r3 = cl(5)
r4 = ret_with_exc()
r5 = ret_in_finally()
g = gen(3)
r6 = next(g)
try:
    next(g)
except StopIteration as e:
    r7 = e.value
r8 = ret_str(4)
acc = 0
for i in range(200):
    acc += ret_str(i)
    acc += len(raise_or_return(i))
`)

	check := func(name string, want any) {
		t.Helper()
		h, ok := v.GetGlobal(name)
		if !ok {
			t.Fatalf("missing global %s", name)
		}
		defer h.Release()
		if got := h.ToGo(); got != want {
			t.Fatalf("global %s = %#v (%T), want %#v (%T)", name, got, got, want, want)
		}
	}
	check("r1", int64(7))
	check("r2", "alphabeta")
	check("r3", int64(12))
	check("r4", "boom")
	check("r5", int64(11))
	check("r6", int64(3))
	check("r7", int64(4))
	check("r8", int64(7))
	check("acc", int64(2690))

	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}
