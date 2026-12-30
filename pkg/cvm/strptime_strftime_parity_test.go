//go:build cvm && cgo

package cvm

import "testing"

// TestStrptimeStrftimeParityZeroLeak verifies embedded _strptime,
// datetime.strptime, time.strptime round-trips and error handling, as well as
// cross-platform zero-padded %Y/%C/%F/%G strftime output for years < 1000.
func TestStrptimeStrftimeParityZeroLeak(t *testing.T) {
	v := NewVM()
	execPy(t, v, `
import _strptime
import datetime
import time

dt = datetime.datetime.strptime("2026-12-30", "%Y-%m-%d")
assert dt == datetime.datetime(2026, 12, 30, 0, 0)

dt = datetime.datetime.strptime("2026-12-30 14:35:09", "%Y-%m-%d %H:%M:%S")
assert dt == datetime.datetime(2026, 12, 30, 14, 35, 9)

dt = datetime.datetime.strptime("30 Dec 2026 02:35 PM", "%d %b %Y %I:%M %p")
assert dt == datetime.datetime(2026, 12, 30, 14, 35)

dt = datetime.datetime.strptime("2026-12-30T14:35:09.123456+02:00", "%Y-%m-%dT%H:%M:%S.%f%z")
assert dt == datetime.datetime(2026, 12, 30, 14, 35, 9, 123456, tzinfo=datetime.timezone(datetime.timedelta(hours=2)))
assert dt.strftime("%Y-%m-%dT%H:%M:%S.%f%z") == "2026-12-30T14:35:09.123456+0200"

ts = time.strptime("2026-12-30", "%Y-%m-%d")
assert tuple(ts) == (2026, 12, 30, 0, 0, 0, 2, 364, -1)

ts = time.strptime("Wed Dec 30 14:35:09 2026", "%a %b %d %H:%M:%S %Y")
assert tuple(ts) == (2026, 12, 30, 14, 35, 9, 2, 364, -1)

try:
    datetime.datetime.strptime("2026-02-29", "%Y-%m-%d")
    raise AssertionError("invalid leap date did not raise ValueError")
except ValueError:
    pass

try:
    time.strptime("not-a-date", "%Y-%m-%d")
    raise AssertionError("invalid time.strptime input did not raise ValueError")
except ValueError:
    pass

assert datetime.date(1, 1, 2).strftime("%Y|%C|%F|%G") == "0001|00|0001-01-02|0001"
assert datetime.date(42, 3, 4).strftime("%Y|%C|%F|%G") == "0042|00|0042-03-04|0042"
assert datetime.date(999, 1, 2).strftime("%Y|%C|%F|%G") == "0999|09|0999-01-02|0999"
assert datetime.datetime(1, 1, 1, 12, 30, 0).strftime("%Y|%C|%F|%G") == "0001|00|0001-01-01|0001"
assert datetime.datetime(42, 12, 31, 0, 0, 0).strftime("%Y|%C|%F|%G") == "0042|00|0042-12-31|0043"
assert datetime.datetime(999, 1, 2, 3, 4, 5).strftime("%Y|%C|%F|%G") == "0999|09|0999-01-02|0999"
assert datetime.datetime(2019, 12, 29).strftime("%Y|%C|%F|%G") == "2019|20|2019-12-29|2019"
assert datetime.datetime(2021, 1, 1).strftime("%Y|%C|%F|%G") == "2021|20|2021-01-01|2020"
assert datetime.datetime(1000, 1, 1).strftime("%Y|%C|%F|%G") == "1000|10|1000-01-01|1000"
`)
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}
