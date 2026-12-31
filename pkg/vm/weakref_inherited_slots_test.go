package vm_test

import "testing"

func TestWeakrefInheritedAcrossSlottedSubclass(t *testing.T) {
	src := `
import weakref

class Base:
    pass

class EmptySlotsSub(Base):
    __slots__ = ()

class NamedSlotsSub(Base):
    __slots__ = ("x",)

class DeepSlotsSub(EmptySlotsSub):
    __slots__ = ("y",)

b = EmptySlotsSub()
rb = weakref.ref(b)
assert rb() is b

n = NamedSlotsSub()
n.x = 42
rn = weakref.ref(n)
assert rn() is n

d = DeepSlotsSub()
d.x = 1
d.y = 2
rd = weakref.ref(d)
assert rd() is d

# Slotted class directly inheriting from object remains non-weakrefable.
class DirectSlotted:
    __slots__ = ()

try:
    weakref.ref(DirectSlotted())
    raise AssertionError("DirectSlotted should not be weakrefable")
except TypeError:
    pass

# Slotted subclass of slotted base remains non-weakrefable.
class SlottedChild(DirectSlotted):
    __slots__ = ("z",)

try:
    weakref.ref(SlottedChild())
    raise AssertionError("SlottedChild should not be weakrefable")
except TypeError:
    pass

# Slotted subclass of non-weakrefable builtin remains non-weakrefable.
class IntSlotted(int):
    __slots__ = ()

try:
    weakref.ref(IntSlotted(7))
    raise AssertionError("IntSlotted should not be weakrefable")
except TypeError:
    pass

ok = True
`
	_, v := runIntrospectPy(t, src)
	defer v.Engine().ReleaseVM(v)
	if !weakParityGetBool(t, v, "ok") {
		t.Fatalf("inherited weakrefability test failed")
	}
}
