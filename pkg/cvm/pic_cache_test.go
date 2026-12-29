//go:build cvm && cgo

package cvm

import "testing"

// TestPropertyPICGetterCacheZeroLeak exercises the CVM_IC_PROPERTY PIC getter
// cache across the quickened LOAD_FAST_ATTR_PROP path, the cold attr readers,
// non-function property getters (NULL cached_getter fallback), and type
// mutation invalidation, then verifies the VM releases every object and Go
// handle on Close.
func TestPropertyPICGetterCacheZeroLeak(t *testing.T) {
	src := `
class Box:
    def __init__(self, v):
        self._v = v

    @property
    def value(self):
        return self._v + 1

    @property
    def doubled(self):
        return self._v * 2

class CallableGetter:
    def __call__(self, obj):
        return obj._v + 100

class WithCallable:
    def __init__(self, v):
        self._v = v

    p = property(CallableGetter())

class Sub(Box):
    @property
    def value(self):
        return self._v + 10

class Mut:
    def __init__(self, v):
        self._v = v

    p = property(lambda self: self._v + 1)

class SlowProp:
    def __init__(self, v):
        self._v = v

    @property
    def p(self, extra=0):
        return self._v + extra

class Setter:
    def __init__(self, v):
        self._v = v

    @property
    def x(self):
        return self._v

    @x.setter
    def x(self, val):
        self._v = val

total = 0
for i in range(200):
    b = Box(i)
    total += b.value + b.doubled
    s = Sub(i)
    total += s.value
    w = WithCallable(i)
    total += w.p

# Generic OP_LOAD_ATTR / slow-path readers.
total += Box(1).value
total += Sub(2).value
total += getattr(Box(3), "value")

# Property getter with defaults falls back from the fast property handler.
sp = SlowProp(7)
total += sp.p

# Type mutation must invalidate the cached property getter.
m = Mut(5)
total += m.p
Mut.p = property(lambda self: self._v + 1000)
total += m.p
Mut.p = 7
total += m.p

st = Setter(1)
st.x = 42
total += st.x

res = total
`
	v := NewVM()
	_ = execPy(t, v, src)
	h, ok := v.GetGlobal("res")
	if !ok {
		v.Close()
		t.Fatal("missing res global")
	}
	res := h.ToGo()
	h.Release()

	// 200 * ((i+1) + 2i) + 200 * (i+10) + 200 * (i+100)
	// + Box(1).value(2) + Sub(2).value(12) + getattr(Box(3), "value")(4)
	// + SlowProp(7).p(7) + Mut(5).p(6) + Mut.p(1005) + Mut.p(7) + Setter.x(42)
	want := int64(0)
	for i := int64(0); i < 200; i++ {
		want += (i + 1) + 2*i
		want += i + 10
		want += i + 100
	}
	want += 2 + 12 + 4 + 7 + 6 + 1005 + 7 + 42
	if res != want {
		v.Close()
		t.Fatalf("res = %#v, want %d", res, want)
	}

	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}

// TestMethodPICCodePointerCacheZeroLeak exercises the CVM_METHOD_IC_FUNC and
// CVM_METHOD_IC_DICT_FUNC method PIC paths (including the cached code pointer
// and its NULL fallback), type mutation invalidation, and zero-leak Close.
func TestMethodPICCodePointerCacheZeroLeak(t *testing.T) {
	src := `
class Slotted:
    __slots__ = ("_v",)

    def __init__(self, v):
        self._v = v

    def add(self, x):
        return self._v + x

    def mul(self, x):
        return self._v * x

class Sub(Slotted):
    def add(self, x):
        return self._v + x + 1

class WithDict:
    def __init__(self, v):
        self._v = v

    def get(self, x):
        return self._v - x

class Mut:
    def __init__(self, v):
        self._v = v

    def f(self, x):
        return self._v + x

total = 0
for i in range(200):
    b = Slotted(i)
    total += b.add(1) + b.mul(2)
    s = Sub(i)
    total += s.add(3)
    w = WithDict(i)
    total += w.get(4)

m = Mut(5)
total += m.f(1)
Mut.f = lambda self, x: self._v + x + 1000
total += m.f(1)

res = total
`
	v := NewVM()
	_ = execPy(t, v, src)
	h, ok := v.GetGlobal("res")
	if !ok {
		v.Close()
		t.Fatal("missing res global")
	}
	res := h.ToGo()
	h.Release()

	// 200 * ((i+1) + 2i) + 200 * (i+4) + 200 * (i-4) + 6 + 1006
	want := int64(0)
	for i := int64(0); i < 200; i++ {
		want += (i + 1) + 2*i
		want += i + 4
		want += i - 4
	}
	want += 6 + 1006
	if res != want {
		v.Close()
		t.Fatalf("res = %#v, want %d", res, want)
	}

	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}
