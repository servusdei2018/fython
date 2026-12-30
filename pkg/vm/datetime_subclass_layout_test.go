package vm_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

func runDateTimeSubclassZeroLeak(t *testing.T, src string) {
	t.Helper()
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	engine := vm.NewEngine()
	engine.SetCompileHook(compiler.CompileSource)
	v := engine.AcquireVM()
	v.SetGlobal("__name__", val.NewStringVal("__main__"))
	v.RunCode(co)
	if exc := v.UnhandledException(); !exc.IsNone() && exc.HeaderPtr() != nil {
		msg := v.FormatException(exc)
		engine.ReleaseVM(v)
		t.Fatalf("python exception:\n%s\n%s", msg, src)
	}
	engine.ReleaseVM(v)

	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestDateTimeSubclassLayoutAndSemantics(t *testing.T) {
	runDateTimeSubclassZeroLeak(t, `
import copy
import datetime

td = datetime.timedelta
d = datetime.date
dt = datetime.datetime
tm = datetime.time

# ---- timedelta subclass: payload layout, dict, slots, custom __new__ ----
class TD(td):
    pass

x = TD(days=1, seconds=2)
assert type(x).__name__ == "TD"
assert isinstance(x, TD) and isinstance(x, td)
assert issubclass(TD, td)
assert (x.days, x.seconds, x.microseconds) == (1, 2, 0)
assert str(x) == "1 day, 0:00:02"
assert repr(x) == "TD(days=1, seconds=2)"
assert repr(TD(0)) == "TD(0)"
assert bool(x) and not bool(TD(0))
assert hash(x) == hash(td(days=1, seconds=2))
assert x == td(days=1, seconds=2) and td(days=1, seconds=2) == x
assert x != td(days=2)
assert x < td(days=2) and x <= td(days=1, seconds=2)
assert x > td(days=1) and x >= td(days=1, seconds=2)
assert x == TD(days=1, seconds=2)
assert TD(days=1) < x and TD(days=1) <= x
assert TD(days=2) > x and TD(days=2) >= x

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
s.tag = "updated"
assert s.tag == "updated"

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

# Arithmetic returns base timedelta per CPython.
assert type(x + x) is td and x + x == td(days=2, seconds=4)
assert type(td(days=1) + x) is td
assert type(x - td(days=1)) is td
assert type(x * 2) is td and x * 2 == td(days=2, seconds=4)
assert type(2 * x) is td and 2 * x == td(days=2, seconds=4)
assert type(-x) is td and -x == -td(days=1, seconds=2)
assert type(+x) is td and +x == x
assert type(abs(-x)) is td and abs(-x) == x
assert type(abs(x)) is td and abs(x) == x
assert type(x / 2) is td and x / 2 == td(days=1, seconds=2) / 2
assert type(x // 2) is td and x // 2 == td(days=1, seconds=2) // 2
assert type(x % td(days=1)) is td and x % td(days=1) == td(seconds=2)
q, r = divmod(x, td(days=1))
assert type(q) is int and type(r) is td and (q, r) == (1, td(seconds=2))
assert x // td(hours=12) == 2 and type(x // td(hours=12)) is int
assert td(days=1) / td(hours=12) == 2.0
assert x / td(days=1) == 1 + 2 / 86400

for op in (copy.copy, copy.deepcopy, lambda v: type(v)(*v.__reduce__()[1])):
    y = op(x)
    assert type(y) is TD and y == x

# ---- date subclass: arithmetic preserves subclass, comparisons/hash ----
class D(d):
    pass

y = D(2020, 1, 2)
assert (y.year, y.month, y.day) == (2020, 1, 2)
assert type(y).__name__ == "D"
assert isinstance(y, D) and isinstance(y, d) and issubclass(D, d)
assert str(y) == "2020-01-02"
assert repr(y) == "D(2020, 1, 2)"
assert y + td(days=1) == d(2020, 1, 3) and type(y + td(days=1)) is D
assert td(days=1) + y == d(2020, 1, 3) and type(td(days=1) + y) is D
assert y - td(days=1) == d(2020, 1, 1) and type(y - td(days=1)) is D
assert y - D(2020, 1, 1) == td(days=1) and type(y - D(2020, 1, 1)) is td
assert y == d(2020, 1, 2) and d(2020, 1, 2) == y
assert y != d(2020, 1, 3)
assert y < d(2020, 1, 3) and y <= d(2020, 1, 2)
assert y > d(2020, 1, 1) and y >= d(2020, 1, 2)
assert y == D(2020, 1, 2) and D(2020, 1, 1) < y
assert hash(y) == hash(d(2020, 1, 2))
assert type(y.replace(year=2021)) is D and y.replace(year=2021) == d(2021, 1, 2)
assert type(D(*y.__reduce__()[1])) is D

y.tag = "v"
assert y.tag == "v" and dict(y.__dict__) == {"tag": "v"}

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

class DNew(d):
    def __new__(cls, y, m, dd, tag="z"):
        self = super().__new__(cls, y, m, dd)
        self.tag = tag
        return self

dn = DNew(2020, 1, 2, "hi")
assert (dn.tag, dn.year, type(dn).__name__, hasattr(dn, "__dict__")) == ("hi", 2020, "DNew", True)

# ---- datetime subclass ----
class DT(dt):
    pass

z = DT(2020, 1, 2, 3, 4, 5)
assert (z.year, z.month, z.day, z.hour, z.minute, z.second, z.microsecond, z.fold) == (2020, 1, 2, 3, 4, 5, 0, 0)
assert z.tzinfo is None
assert type(z).__name__ == "DT"
assert isinstance(z, DT) and isinstance(z, dt) and issubclass(DT, dt)
assert str(z) == "2020-01-02 03:04:05"
assert repr(z) == "DT(2020, 1, 2, 3, 4, 5)"
assert z + td(days=1) == dt(2020, 1, 3, 3, 4, 5) and type(z + td(days=1)) is DT
assert td(days=1) + z == dt(2020, 1, 3, 3, 4, 5) and type(td(days=1) + z) is DT
assert z - td(days=1) == dt(2020, 1, 1, 3, 4, 5) and type(z - td(days=1)) is DT
assert z - DT(2020, 1, 1) == td(days=1, hours=3, minutes=4, seconds=5)
assert type(z - DT(2020, 1, 1)) is td
assert type(z.date()) is d and type(z.time()) is tm
assert z == dt(2020, 1, 2, 3, 4, 5) and dt(2020, 1, 2, 3, 4, 5) == z
assert z != dt(2020, 1, 3)
assert z < dt(2020, 1, 3) and z <= dt(2020, 1, 2, 3, 4, 5)
assert z > dt(2020, 1, 1) and z >= dt(2020, 1, 2, 3, 4, 5)
assert z == DT(2020, 1, 2, 3, 4, 5) and DT(2020, 1, 1) < z
assert hash(z) == hash(dt(2020, 1, 2, 3, 4, 5))
assert type(z.replace(year=2021)) is DT and z.replace(year=2021) == dt(2021, 1, 2, 3, 4, 5)
assert type(DT(*z.__reduce__()[1])) is DT

z.tag = "v"
assert z.tag == "v" and dict(z.__dict__) == {"tag": "v"}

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

class DTNew(dt):
    def __new__(cls, y, m, dd, tag="z"):
        self = super().__new__(cls, y, m, dd)
        self.tag = tag
        return self

dtn = DTNew(2020, 1, 2, "hi")
assert (dtn.tag, dtn.year, type(dtn).__name__, hasattr(dtn, "__dict__")) == ("hi", 2020, "DTNew", True)

# ---- time subclass ----
class TM(tm):
    pass

w = TM(3, 4, 5)
assert (w.hour, w.minute, w.second, w.microsecond, w.fold) == (3, 4, 5, 0, 0)
assert w.tzinfo is None
assert type(w).__name__ == "TM"
assert isinstance(w, TM) and isinstance(w, tm) and issubclass(TM, tm)
assert str(w) == "03:04:05"
assert repr(w) == "TM(3, 4, 5)"
assert w == tm(3, 4, 5) and tm(3, 4, 5) == w
assert w != tm(4, 5, 6)
assert w < tm(4, 5, 6) and w <= tm(3, 4, 5)
assert w > tm(1, 2, 3) and w >= tm(3, 4, 5)
assert w == TM(3, 4, 5) and TM(1, 2, 3) < w
assert hash(w) == hash(tm(3, 4, 5))
assert type(w.replace(hour=1)) is TM and w.replace(hour=1) == tm(1, 4, 5)
assert type(TM(*w.__reduce__()[1])) is TM

w.tag = "v"
assert w.tag == "v" and dict(w.__dict__) == {"tag": "v"}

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

class TMNew(tm):
    def __new__(cls, h=0, tag="z"):
        self = super().__new__(cls, h)
        self.tag = tag
        return self

tmn = TMNew(3, "hi")
assert (tmn.tag, tmn.hour, type(tmn).__name__, hasattr(tmn, "__dict__")) == ("hi", 3, "TMNew", True)

# ---- base datetime types have no instance __dict__ ----
for base, args in [(td, (1,)), (d, (2020, 1, 2)), (dt, (2020, 1, 2)), (tm, (3,)), (datetime.tzinfo, ()), (datetime.timezone, (td(0),))]:
    b = base(*args)
    assert not hasattr(b, "__dict__"), base.__name__
    try:
        setattr(b, "x", 1)
        raise AssertionError(base.__name__ + " accepted setattr")
    except AttributeError:
        pass
    try:
        vars(b)
        raise AssertionError(base.__name__ + " accepted vars()")
    except TypeError:
        pass

# ---- tzinfo subclass returning a timedelta subclass offset ----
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
assert aware.utcoffset().total_seconds() == 7200.0
assert str(aware).endswith("+02:00")

# ---- base reduce/pickle roundtrips ----
for base, args in [(td, (1, 2, 3)), (d, (2020, 1, 2)), (dt, (2020, 1, 2, 3, 4, 5)), (tm, (3, 4, 5))]:
    b = base(*args)
    rb = base(*b.__reduce__()[1])
    assert rb == b and type(rb) is base
    assert copy.deepcopy(b) == b
`)
}

func TestDateTimeSubclassHashAndReprWithDict(t *testing.T) {
	runDateTimeSubclassZeroLeak(t, `
import datetime

class TD(datetime.timedelta):
    pass

class D(datetime.date):
    pass

class DT(datetime.datetime):
    pass

class TM(datetime.time):
    pass

# Subclass repr uses the short class name even when it lives in a nested scope.
class Outer:
    class Inner(datetime.date):
        pass

assert repr(Outer.Inner(2020, 1, 2)) == "Inner(2020, 1, 2)"

# Dynamic attributes coexist with payload fields without corrupting them.
for cls, args, attr, want in [
    (TD, (1, 2), "days", 1),
    (D, (2020, 1, 2), "year", 2020),
    (DT, (2020, 1, 2, 3, 4, 5), "hour", 3),
    (TM, (3, 4, 5), "minute", 4),
]:
    obj = cls(*args)
    obj.extra = "kept"
    assert obj.extra == "kept"
    assert getattr(obj, attr) == want
    assert type(obj).__name__ == cls.__name__
`)
}
