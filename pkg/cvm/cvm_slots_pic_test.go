//go:build cvm && cgo

package cvm

import (
	"testing"
)

func TestSlotsAttributePICAndDescriptorSemantics(t *testing.T) {
	src := `
class Base:
    __slots__ = ("a",)
    def __init__(self, a):
        self.a = a

class Child(Base):
    __slots__ = ("b",)
    def __init__(self, a, b):
        self.a = a
        self.b = b

class Left:
    __slots__ = ("left",)

class Right:
    __slots__ = ("right",)

class Both(Left, Right):
    __slots__ = ("both",)
    def __init__(self):
        self.left = 1
        self.right = 2
        self.both = 3

class Custom:
    __slots__ = ("c",)
    def __setattr__(self, name, value):
        object.__setattr__(self, name, value + 1)

class WithDict:
    __slots__ = ("d", "__dict__")
    def __init__(self):
        self.d = 1
        self.extra = 2

total = 0
for i in range(400):
    o = Child(i, i + 1)
    o.a = o.a + 10
    o.b = o.b + 20
    total += o.a + o.b
    getattr(o, "a")
    object.__setattr__(o, "b", o.b + 1)
    total += o.b
    del o.b
    try:
        o.b
        total += 1000000
    except AttributeError:
        pass
    o.b = 7
    total += o.b

both = Both()
both.left = 11
both.right = 22
both.both = 33
total += both.left + both.right + both.both

custom = Custom()
custom.c = 5
total += custom.c

wd = WithDict()
wd.d = 9
wd.extra = 4
total += wd.d + wd.extra

# Class mutation must invalidate cached slot descriptors.
mut = Child(1, 2)
mut.b = 5
Child.b = property(lambda self: 42)
total += mut.b
try:
    mut.b = 9
    total += 1000000
except AttributeError:
    pass

res = total
`
	v := NewVM()
	_ = execPy(t, v, src)
	h, ok := v.GetGlobal("res")
	if !ok {
		t.Fatal("missing res global")
	}
	res := h.ToGo()
	h.Release()
	// 400 * ((i+10)+(i+1+20)+2) = 400*((i+10)+(i+21)+2); extra terms:
	// b incremented by object.__setattr__ before deletion can be recomputed:
	// sum over i: (i+10) + (i+21) + 1000000? no; operation order:
	// total += (i+10)+(i+21) then total += (i+21)+1 (b after object.__setattr__
	// doesn't mutate o.b? object.__setattr__ does set b to o.b+1) then +7.
	// Compute expected directly.
	want := int64(0)
	for i := int64(0); i < 400; i++ {
		a := i + 10
		b := i + 21
		want += a + b
		b++
		want += b
		want += 7
	}
	want += 11 + 22 + 33
	want += 5 + 1
	want += 9 + 4
	want += 42
	if res != want {
		t.Fatalf("res = %#v, want %d", res, want)
	}
	v.Close()
	if v.LiveObjects() != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", v.LiveObjects())
	}
	if v.LiveGoHandles() != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", v.LiveGoHandles())
	}
}
