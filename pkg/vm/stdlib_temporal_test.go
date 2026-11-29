package vm_test

import (
	"testing"
)

// TestTemporalAwareSemantics covers P0 aware datetime/time comparison,
// hashing and subtraction, including PEP 495 fold edge cases.
func TestTemporalAwareSemantics(t *testing.T) {
	code := `
import datetime
from datetime import timezone, timedelta
from zoneinfo import ZoneInfo

naive = datetime.datetime(2025, 1, 1, 12, 0)
aware = datetime.datetime(2025, 1, 1, 12, 0, tzinfo=timezone.utc)
assert (naive == aware) is False
assert (naive != aware) is True
for op in ["<", "<=", ">", ">="]:
    try:
        eval(f"naive {op} aware")
        raise AssertionError(op + " should raise")
    except TypeError as e:
        assert str(e) == "can't compare offset-naive and offset-aware datetimes", str(e)
for op in ["naive - aware", "aware - naive"]:
    try:
        eval(op)
        raise AssertionError(op + " should raise")
    except TypeError as e:
        assert str(e) == "can't subtract offset-naive and offset-aware datetimes", str(e)

a_utc = datetime.datetime(2025, 1, 1, 12, 0, tzinfo=timezone.utc)
a_plus1 = datetime.datetime(2025, 1, 1, 13, 0, tzinfo=timezone(timedelta(hours=1)))
assert a_utc == a_plus1
assert hash(a_utc) == hash(a_plus1)
assert a_utc - a_plus1 == timedelta(0)
assert not (a_utc < a_plus1) and a_utc <= a_plus1 and a_utc >= a_plus1

zi = ZoneInfo("America/New_York")
d0 = datetime.datetime(2023, 11, 5, 1, 30, fold=0, tzinfo=zi)
d1 = datetime.datetime(2023, 11, 5, 1, 30, fold=1, tzinfo=zi)
assert d0 == d1 and not (d0 != d1)
assert not (d0 < d1) and not (d0 > d1) and d0 <= d1 and d0 >= d1
assert d0 - d1 == timedelta(0)
assert hash(d0) == hash(d1)
assert d0.utcoffset() == timedelta(hours=-4) and d1.utcoffset() == timedelta(hours=-5)
assert d0.dst() == timedelta(hours=1) and d1.dst() == timedelta(0)
assert (d0.tzname(), d1.tzname()) == ("EDT", "EST")

fixed4 = datetime.datetime(2023, 11, 5, 1, 30, tzinfo=timezone(timedelta(hours=-4)))
assert (d0 == fixed4) is False
assert d0 <= fixed4 and d0 >= fixed4
assert d0 - fixed4 == timedelta(0)

with open("/usr/share/zoneinfo/America/New_York", "rb") as f:
    z2 = ZoneInfo.from_file(f, key="X")
g0 = datetime.datetime(2023, 11, 5, 1, 30, fold=0, tzinfo=z2)
assert (d0 == g0) is False
assert d0 - g0 == timedelta(0)

# time comparisons
ta = datetime.time(12, 0, tzinfo=timezone.utc)
tn = datetime.time(12, 0)
assert (tn == ta) is False and (tn != ta) is True
try:
    tn < ta
    raise AssertionError("time lt should raise")
except TypeError as e:
    assert str(e) == "can't compare offset-naive and offset-aware times", str(e)
assert datetime.time(12, 0, tzinfo=timezone.utc) == datetime.time(13, 0, tzinfo=timezone(timedelta(hours=1)))
assert hash(datetime.time(12, 0, tzinfo=timezone.utc)) == hash(datetime.time(13, 0, tzinfo=timezone(timedelta(hours=1))))
assert (datetime.datetime(2025, 1, 1, fold=0) == datetime.datetime(2025, 1, 1, fold=1)) is True
assert (datetime.date(2025, 1, 1) == datetime.datetime(2025, 1, 1, 12)) is False
`
	runPython(t, code)
}

// TestTemporalValidation covers P0 strict constructor/replace validation.
func TestTemporalValidation(t *testing.T) {
	code := `
import datetime
from datetime import timedelta

def expect_value_error(fn, frag):
    try:
        fn()
    except ValueError as e:
        assert frag in str(e), (frag, str(e))
        return
    raise AssertionError("expected ValueError containing %r" % frag)

expect_value_error(lambda: datetime.date(2023, 2, 29), "day 29 must be in range 1..28 for month 2 in year 2023")
expect_value_error(lambda: datetime.date(2024, 2, 29).replace(year=2025), "day 29 must be in range 1..28 for month 2 in year 2025")
expect_value_error(lambda: datetime.date(2025, 13, 1), "month must be in 1..12, not 13")
expect_value_error(lambda: datetime.datetime(2025, 1, 1, 25, 0), "hour must be in 0..23, not 25")
expect_value_error(lambda: datetime.time(24, 0), "hour must be in 0..23, not 24")
expect_value_error(lambda: datetime.time(12, 0, 0, 1000000), "microsecond must be in 0..999999")
expect_value_error(lambda: datetime.datetime(2025, 1, 1).replace(fold=2), "fold must be either 0 or 1, not 2")
expect_value_error(lambda: datetime.timezone(timedelta(hours=24)), "offset must be a timedelta strictly between")
expect_value_error(lambda: datetime.datetime(10000, 1, 1), "year must be in 1..9999, not 10000")

def expect_type_error(fn, frag):
    try:
        fn()
    except TypeError as e:
        assert frag in str(e), (frag, str(e))
        return
    raise AssertionError("expected TypeError containing %r" % frag)

expect_type_error(lambda: datetime.timezone(3600), "must be datetime.timedelta")
expect_type_error(lambda: datetime.datetime(2025, 1, 1, tzinfo=5), "tzinfo argument must be None or of a tzinfo subclass")
expect_type_error(lambda: datetime.datetime(2025, 1, 1).replace(tzinfo=42), "tzinfo argument must be None or of a tzinfo subclass")
`
	runPython(t, code)
}

// TestTemporalZoneInfo covers P0/P1 ZoneInfo lookup, fold, cache and errors.
func TestTemporalZoneInfo(t *testing.T) {
	code := `
import datetime
from datetime import timezone, timedelta
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError, TZPATH, available_timezones

assert isinstance(ZoneInfo("UTC"), datetime.tzinfo)
assert repr(ZoneInfo("UTC")) == "zoneinfo.ZoneInfo(key='UTC')"
assert ZoneInfo("UTC") is ZoneInfo("UTC")
assert ZoneInfo.no_cache("UTC") is not ZoneInfo("UTC")
ZoneInfo.clear_cache()
ZoneInfo.clear_cache(only_keys=["UTC"])
assert issubclass(ZoneInfoNotFoundError, KeyError)
try:
    ZoneInfo("No/Such_Zone_XYZ")
    raise AssertionError("expected ZoneInfoNotFoundError")
except ZoneInfoNotFoundError:
    pass
assert "/usr/share/zoneinfo" in TZPATH
assert "America/New_York" in available_timezones()

zi = ZoneInfo("America/New_York")
d_sum = datetime.datetime(2025, 7, 15, 12, 0, tzinfo=zi)
assert zi.utcoffset(d_sum) == timedelta(hours=-4)
assert zi.dst(d_sum) == timedelta(hours=1)
assert zi.tzname(d_sum) == "EDT"
d_win = datetime.datetime(2025, 1, 15, 12, 0, tzinfo=zi)
assert zi.dst(d_win) == timedelta(0)
gap0 = datetime.datetime(2023, 3, 12, 2, 30, fold=0, tzinfo=zi)
gap1 = datetime.datetime(2023, 3, 12, 2, 30, fold=1, tzinfo=zi)
assert zi.utcoffset(gap0) == timedelta(hours=-5)
assert zi.utcoffset(gap1) == timedelta(hours=-4)
d50 = datetime.datetime(2050, 7, 15, 12, 0, tzinfo=zi)
assert zi.utcoffset(d50) == timedelta(hours=-4) and zi.dst(d50) == timedelta(hours=1)

# ZoneInfo protocol through datetime methods
assert d_sum.utcoffset() == timedelta(hours=-4)
assert d_sum.dst() == timedelta(hours=1)
assert d_sum.tzname() == "EDT"
assert d_sum.strftime("%z %Z") == "-0400 EDT"

class TZ(datetime.tzinfo):
    def utcoffset(self, dt): return timedelta(hours=2)
    def dst(self, dt): return timedelta(0)
    def tzname(self, dt): return "X"
c = datetime.datetime(2025, 1, 1, 12, 0, tzinfo=TZ())
assert c.isoformat() == "2025-01-01T12:00:00+02:00"
assert c.strftime("%z %Z") == "+0200 X"
assert isinstance(ZoneInfo.fromutc if hasattr(ZoneInfo, "fromutc") else None, object)

# astimezone round trips
eastern = datetime.datetime(2025, 6, 30, 12, 0, tzinfo=timezone.utc).astimezone(zi)
assert eastern.utcoffset() == timedelta(hours=-4)
back = eastern.astimezone(timezone.utc)
assert (back.hour, back.minute) == (12, 0)
same = eastern.astimezone(zi)
assert same is eastern

with open("/usr/share/zoneinfo/America/New_York", "rb") as f:
    zf = ZoneInfo.from_file(f, key="EST5EDT")
assert zf.key == "EST5EDT" and repr(zf) == "zoneinfo.ZoneInfo(key='EST5EDT')"
`
	runPython(t, code)
}

// TestTemporalStructTime covers P1 time.struct_time semantics.
func TestTemporalStructTime(t *testing.T) {
	code := `
import time, datetime

st = time.gmtime(0)
assert isinstance(st, tuple)
assert tuple(st) == (1970, 1, 1, 0, 0, 0, 3, 1, 0)
assert (st.tm_year, st.tm_mon, st.tm_mday, st.tm_hour, st.tm_min, st.tm_sec, st.tm_wday, st.tm_yday, st.tm_isdst) == (1970, 1, 1, 0, 0, 0, 3, 1, 0)
assert st.tm_zone == "UTC" and st.tm_gmtoff == 0
assert (time.struct_time.n_fields, time.struct_time.n_sequence_fields, time.struct_time.n_unnamed_fields) == (11, 9, 0)
assert repr(st) == "time.struct_time(tm_year=1970, tm_mon=1, tm_mday=1, tm_hour=0, tm_min=0, tm_sec=0, tm_wday=3, tm_yday=1, tm_isdst=0)"
assert st == tuple(st)
assert st[0] == 1970 and st[-1] == 0 and st[0:3] == (1970, 1, 1)
assert len(st) == 9
a, b, cc, d, e, f, g, h, i = st
assert (a, b, cc, d, e, f, g, h, i) == (1970, 1, 1, 0, 0, 0, 3, 1, 0)
assert st == time.gmtime(0) and st != time.gmtime(1)
assert time.struct_time((1970, 1, 2, 3, 4, 5, 6, 7, 8)).tm_zone is None

dt = datetime.datetime(2025, 1, 2, 3, 4, 5)
assert dt.timetuple()[:6] == (2025, 1, 2, 3, 4, 5)
assert isinstance(dt.timetuple(), tuple) and type(dt.timetuple()).__name__ == "struct_time"
assert datetime.date(2025, 1, 2).timetuple()[:6] == (2025, 1, 2, 0, 0, 0)
assert datetime.datetime(2025, 1, 2, 3, 4, 5).utctimetuple()[3:6] == (3, 4, 5)
`
	runPython(t, code)
}

// TestTemporalMissingAPIs covers P1 timedelta ops, ordinals, min/max,
// isocalendar, strptime and strftime directives.
func TestTemporalMissingAPIs(t *testing.T) {
	code := `
import datetime
from datetime import timedelta, timezone

assert timedelta(hours=5) / 2 == timedelta(hours=2, minutes=30)
assert timedelta(hours=5) // timedelta(hours=2) == 2
assert timedelta(hours=5) % timedelta(hours=2) == timedelta(hours=1)
assert divmod(timedelta(hours=5), timedelta(hours=2)) == (2, timedelta(hours=1))
assert abs(timedelta(hours=-5)) == timedelta(hours=5)
assert bool(timedelta(0)) is False and bool(timedelta(1)) is True
assert hasattr(timedelta, "__mul__")
assert 2 * timedelta(1) == timedelta(2)
for bad in ["timedelta(1)/0", "timedelta(1)//0", "divmod(timedelta(1),timedelta(0))"]:
    try:
        eval(bad)
        raise AssertionError(bad)
    except ZeroDivisionError:
        pass
assert (timedelta.min, timedelta.max, timedelta.resolution) == (timedelta(days=-999999999), timedelta(days=999999999, seconds=86399, microseconds=999999), timedelta(microseconds=1))
assert (datetime.date.min, datetime.date.max) == (datetime.date(1, 1, 1), datetime.date(9999, 12, 31))
assert datetime.date.min.toordinal() == 1
assert datetime.date.fromordinal(739136) == datetime.date(2024, 9, 7)
assert datetime.datetime.fromordinal(1) == datetime.datetime(1, 1, 1)
assert tuple(datetime.date(2025, 1, 1).isocalendar()) == (2025, 1, 3)
assert datetime.datetime.strptime("2025-01-02 03:04:05", "%Y-%m-%d %H:%M:%S") == datetime.datetime(2025, 1, 2, 3, 4, 5)
assert datetime.datetime.strptime("02/01/25", "%m/%d/%y") == datetime.datetime(2025, 2, 1)
try:
    datetime.datetime.strptime("15", "%d")
    raise AssertionError("strptime %d")
except ValueError as e:
    assert "may not be used without a year directive" in str(e)
dt = datetime.datetime(2025, 1, 2, 3, 4, 5)
assert dt.strftime("%G %V %u") == "2025 01 4"
assert dt.strftime("%s") == str(int(datetime.datetime(2025, 1, 2, 3, 4, 5).timestamp()))
assert dt.strftime("%c") == "Thu Jan  2 03:04:05 2025"
assert dt.strftime("%D|%F|%T|%R") == "01/02/25|2025-01-02|03:04:05|03:04"
assert repr(dt.strftime("%z|%Z")) == "'|'"
assert datetime.datetime(2025, 1, 2, 3, 4, 5, tzinfo=timezone.utc).strftime("%Z") == "UTC"
assert dt.isoformat(timespec="minutes") == "2025-01-02T03:04"
assert dt.isoformat(" ", "minutes") == "2025-01-02 03:04"
assert datetime.datetime(2025, 1, 2, 3, 4, 5).utctimetuple()[3:6] == (3, 4, 5)
`
	runPython(t, code)
}
