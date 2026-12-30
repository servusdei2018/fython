//go:build cvm && cgo

package cvm

import "testing"

// TestDateTimeSubclassSemanticsZeroLeak exercises timedelta/date/time/datetime
// subclass layout and CPython 3.15 semantic parity: repr naming, arithmetic
// result types, mod/divmod, comparison/hash, copy/pickle, custom __new__,
// __slots__/__dict__ behavior, and base-class __dict__ prohibition.
func TestDateTimeSubclassSemanticsZeroLeak(t *testing.T) {
	v := NewVM()
	execPy(t, v, `
import copy
import pickle
import datetime

td = datetime.timedelta
d = datetime.date
dt = datetime.datetime
tm = datetime.time

class TD(td):
    pass

x = TD(days=1, seconds=2)
assert (x.days, x.seconds, x.microseconds) == (1, 2, 0)
assert isinstance(x, TD) and isinstance(x, td) and issubclass(TD, td)
assert repr(x) == "TD(days=1, seconds=2)"
assert repr(TD(0)) == "TD(0)"
assert str(x) == "1 day, 0:00:02"
assert x == td(days=1, seconds=2) and x != td(days=2)
assert x < td(days=2) and x <= td(days=1, seconds=2)
assert x > td(days=1) and x >= td(days=1, seconds=2)
assert TD(days=1) < x and TD(days=2) > x
assert hash(x) == hash(td(days=1, seconds=2))
assert bool(x) and not bool(TD(0))
assert type(x + x) is td and x + x == td(days=2, seconds=4)
assert type(x - td(days=1)) is td
assert type(x * 2) is td and type(2 * x) is td
assert type(-x) is td and type(+x) is td
assert type(abs(x)) is td and type(abs(-x)) is td
assert type(x / 2) is td
assert type(x // 2) is td
assert type(x % td(days=1)) is td and x % td(days=1) == td(seconds=2)
q, r = divmod(x, td(days=1))
assert type(q) is int and type(r) is td and (q, r) == (1, td(seconds=2))
q, r = divmod(td(5), td(-2))
assert (q, r) == (-3, td(days=-1)) and type(r) is td
assert td(5) % td(-2) == td(days=-1)
for op in (copy.copy, copy.deepcopy, lambda z: pickle.loads(pickle.dumps(z))):
    y = op(x)
    assert type(y) is TD and y == x

x.tag = "v"
assert x.tag == "v" and dict(x.__dict__) == {"tag": "v"}
del x.tag
assert not hasattr(x, "tag")

class TDSlots(td):
    __slots__ = ("tag",)
    def __new__(cls, days=0, tag="z"):
        self = super().__new__(cls, days=days)
        self.tag = tag
        return self

s = TDSlots(3, "hi")
assert (s.tag, s.days, type(s).__name__, hasattr(s, "__dict__")) == ("hi", 3, "TDSlots", False)
try:
    s.other = 1
    raise AssertionError("slotted timedelta accepted dynamic attr")
except AttributeError:
    pass

class TDNew(td):
    def __new__(cls, days=0, tag="z"):
        self = super().__new__(cls, days=days)
        self.tag = tag
        return self

n = TDNew(3, "hi")
assert (n.tag, n.days, type(n).__name__, hasattr(n, "__dict__")) == ("hi", 3, "TDNew", True)

class TDInit(td):
    def __init__(self, days=0):
        self.tag = "i"

i = TDInit(3)
assert (i.tag, i.days, type(i).__name__) == ("i", 3, "TDInit")

class D(d):
    pass

y = D(2020, 1, 2)
assert (y.year, y.month, y.day) == (2020, 1, 2)
assert repr(y) == "D(2020, 1, 2)" and str(y) == "2020-01-02"
assert y + td(days=1) == d(2020, 1, 3) and type(y + td(days=1)) is D
assert td(days=1) + y == d(2020, 1, 3) and type(td(days=1) + y) is D
assert y - td(days=1) == d(2020, 1, 1) and type(y - td(days=1)) is D
assert y - D(2020, 1, 1) == td(days=1) and type(y - D(2020, 1, 1)) is td
assert y == d(2020, 1, 2) and d(2020, 1, 2) == y
assert y < d(2020, 1, 3) and D(2020, 1, 1) < y
assert hash(y) == hash(d(2020, 1, 2))
assert type(y.replace(year=2021)) is D
y.tag = "v"
assert y.tag == "v"

class DSlots(d):
    __slots__ = ("tag",)
    def __new__(cls, y, m, dd, tag="z"):
        self = super().__new__(cls, y, m, dd)
        self.tag = tag
        return self

ds = DSlots(2020, 1, 2, "hi")
assert (ds.tag, ds.year, type(ds).__name__, hasattr(ds, "__dict__")) == ("hi", 2020, "DSlots", False)
try:
    ds.other = 1
    raise AssertionError("slotted date accepted dynamic attr")
except AttributeError:
    pass

class DT(dt):
    pass

z = DT(2020, 1, 2, 3, 4, 5)
assert (z.year, z.month, z.day, z.hour, z.minute, z.second, z.microsecond, z.fold) == (2020, 1, 2, 3, 4, 5, 0, 0)
assert repr(z) == "DT(2020, 1, 2, 3, 4, 5)"
assert str(z) == "2020-01-02 03:04:05"
assert z + td(days=1) == dt(2020, 1, 3, 3, 4, 5) and type(z + td(days=1)) is DT
assert td(days=1) + z == dt(2020, 1, 3, 3, 4, 5) and type(td(days=1) + z) is DT
assert z - td(days=1) == dt(2020, 1, 1, 3, 4, 5) and type(z - td(days=1)) is DT
assert type(z - DT(2020, 1, 1)) is td
assert type(z.date()) is d and type(z.time()) is tm
assert z == dt(2020, 1, 2, 3, 4, 5) and z < dt(2020, 1, 3)
assert hash(z) == hash(dt(2020, 1, 2, 3, 4, 5))
assert type(z.replace(year=2021)) is DT
z.tag = "v"
assert z.tag == "v"

class DTSlots(dt):
    __slots__ = ("tag",)
    def __new__(cls, y, m, dd, tag="z"):
        self = super().__new__(cls, y, m, dd)
        self.tag = tag
        return self

dts = DTSlots(2020, 1, 2, "hi")
assert (dts.tag, dts.year, type(dts).__name__, hasattr(dts, "__dict__")) == ("hi", 2020, "DTSlots", False)
try:
    dts.other = 1
    raise AssertionError("slotted datetime accepted dynamic attr")
except AttributeError:
    pass

class TM(tm):
    pass

w = TM(3, 4, 5)
assert (w.hour, w.minute, w.second, w.microsecond, w.fold) == (3, 4, 5, 0, 0)
assert repr(w) == "TM(3, 4, 5)" and str(w) == "03:04:05"
assert w == tm(3, 4, 5) and w < tm(4, 5, 6)
assert hash(w) == hash(tm(3, 4, 5))
assert type(w.replace(hour=1)) is TM
w.tag = "v"
assert w.tag == "v"

class TMSlots(tm):
    __slots__ = ("tag",)
    def __new__(cls, h=0, tag="z"):
        self = super().__new__(cls, h)
        self.tag = tag
        return self

tms = TMSlots(3, "hi")
assert (tms.tag, tms.hour, type(tms).__name__, hasattr(tms, "__dict__")) == ("hi", 3, "TMSlots", False)
try:
    tms.other = 1
    raise AssertionError("slotted time accepted dynamic attr")
except AttributeError:
    pass

for base, args in [(td, (1,)), (d, (2020, 1, 2)), (dt, (2020, 1, 2)), (tm, (3,)), (datetime.tzinfo, ()), (datetime.timezone, (td(0),))]:
    b = base(*args)
    assert not hasattr(b, "__dict__"), base.__name__
    try:
        setattr(b, "x", 1)
        raise AssertionError(base.__name__ + " accepted setattr")
    except AttributeError:
        pass

class TDSubOffset(td):
    pass

class TZ(datetime.tzinfo):
    def utcoffset(self, dtv):
        return TDSubOffset(hours=2)
    def dst(self, dtv):
        return td(0)
    def tzname(self, dtv):
        return "TZ"

aware = dt(2020, 1, 2, tzinfo=TZ())
assert aware.utcoffset() == td(hours=2)
assert str(aware).endswith("+02:00")

class Outer:
    class Inner(d):
        pass

assert repr(Outer.Inner(2020, 1, 2)) == "Inner(2020, 1, 2)"
`)
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}
