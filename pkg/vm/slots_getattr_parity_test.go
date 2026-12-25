package vm_test

import "testing"

func TestSlotsMemberDescrGetAttrFallback(t *testing.T) {
	runSnippet(t, `
class SlotsFallback:
    __slots__ = ("ref",)
    def __getattr__(self, key):
        if key == "ref":
            return "computed_ref"
        raise AttributeError(key)

s = SlotsFallback()
assert s.ref == "computed_ref"
s.ref = "explicit_ref"
assert s.ref == "explicit_ref"

class CustomDataDescr:
    def __get__(self, obj, owner):
        raise ValueError("boom")
    def __set__(self, obj, val):
        pass

class WithCustomDescr:
    val = CustomDataDescr()
    def __getattr__(self, key):
        return "fallback"

try:
    _ = WithCustomDescr().val
    raise AssertionError("expected ValueError")
except ValueError as e:
    assert str(e) == "boom"
`)
}
