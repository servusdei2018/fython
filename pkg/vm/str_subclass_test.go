package vm_test

import "testing"

func TestStrSubclassOpsAndDynamicClassIsInstance(t *testing.T) {
	runPySource(t, `
import gc

class SafeStr(str):
    def __add__(self, other):
        if isinstance(other, str):
            return self.__class__(super().__add__("[" + other + "]"))
        return NotImplemented
    def __radd__(self, other):
        if isinstance(other, str):
            return self.__class__(super().__add__("<" + other + ">"))
        return NotImplemented
    def __mul__(self, n):
        return self.__class__(super().__mul__(n))
    def __rmul__(self, n):
        return self.__class__(super().__mul__(n))
    def __mod__(self, other):
        return self.__class__(super().__mod__("{" + str(other) + "}"))

s = SafeStr("a")
assert type(s + "b") is SafeStr and (s + "b") == "a[b]"
assert type("x" + s) is SafeStr and ("x" + s) == "a<x>"
assert type(s * 3) is SafeStr and (s * 3) == "aaa"
assert type(3 * s) is SafeStr and (3 * s) == "aaa"
t = SafeStr("hi %s")
assert type(t % "you") is SafeStr and (t % "you") == "hi {you}"

class Proxy:
    def __init__(self, v):
        self._v = v
    @property
    def __class__(self):
        return self._v.__class__

p = Proxy("hello")
assert isinstance(p, str)
assert isinstance(gc.get_objects(), list)
`)
}
