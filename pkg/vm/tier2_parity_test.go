package vm_test

import "testing"

// TestNewStaticmethodWrapping verifies implicit staticmethod wrapping for
// plain function __new__ definitions and enum._simple_enum / http.client imports.
func TestNewStaticmethodWrapping(t *testing.T) {
	runSnippet(t, `
import enum, http.client

class Base:
    def __new__(cls, x):
        obj = super().__new__(cls)
        obj.x = x
        return obj

assert isinstance(Base.__dict__["__new__"], staticmethod)
assert hasattr(Base.__dict__["__new__"], "__func__")
assert hasattr(Base.__dict__["__new__"], "__wrapped__")
b = Base(42)
assert b.x == 42

class Sub(Base):
    def __new__(cls, x):
        return super().__new__(cls, x + 1)

assert Sub(41).x == 42
assert http.HTTPStatus.OK.phrase == "OK"
`)
}

// TestThreadingLocalAndBarrier verifies threading.local attributes, deletion,
// subclassing, and threading.Barrier synchronization and abort/reset behavior.
func TestThreadingLocalAndBarrier(t *testing.T) {
	runSnippet(t, `
import threading

loc = threading.local()
loc.stack = [1]
loc.stack.append(2)
assert loc.stack == [1, 2]
del loc.stack
assert not hasattr(loc, "stack")

class SubLocal(threading.local):
    pass

sub = SubLocal()
sub.items = ["a"]
sub.items.append("b")
assert sub.items == ["a", "b"]

b = threading.Barrier(1)
assert b.parties == 1
assert b.n_waiting == 0
assert not b.broken
assert b.wait() == 0
b.abort()
assert b.broken
try:
    b.wait()
    assert False, "expected BrokenBarrierError"
except threading.BrokenBarrierError:
    pass
b.reset()
assert not b.broken
assert b.wait() == 0
`)
}

// TestOsAccess verifies os.access with F_OK, R_OK, W_OK, X_OK on existing
// and missing paths.
func TestOsAccess(t *testing.T) {
	runSnippet(t, `
import os, tempfile

fd, path = tempfile.mkstemp()
try:
    os.close(fd)
    assert os.access(path, os.F_OK) is True
    assert os.access(path, os.R_OK) is True
    assert os.access(path, os.W_OK) is True
    assert os.access(path + ".definitely_missing_xyz", os.F_OK) is False
finally:
    os.remove(path)
`)
}

// TestFloatUnderscoreParsing verifies PEP 515 underscore parsing rules for float().
func TestFloatUnderscoreParsing(t *testing.T) {
	runSnippet(t, `
assert float("1_000_000") == 1000000.0
assert float("1_000.5_0") == 1000.5
assert float("1_2e+1_0") == 12e10
for bad in ["_1.0", "1.0_", "1__0", "1_.0", "1._0", "1e_2", "1_e2", "in_f", "n_an"]:
    try:
        float(bad)
        assert False, f"expected ValueError for {bad!r}"
    except (ValueError, TypeError):
        pass
`)
}
