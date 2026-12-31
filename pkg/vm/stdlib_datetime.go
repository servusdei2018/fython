package vm

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/servusdei2018/fython/pkg/val"
)

var (
	datetimeTypesOnce sync.Once
	timedeltaType     *val.PyType
	tzinfoType        *val.PyType
	timezoneType      *val.PyType
	dateType          *val.PyType
	timeType          *val.PyType
	datetimeType      *val.PyType

	utcTimezoneVal val.Value
)

type pyTimeDelta struct {
	inst         val.PyInstance
	days         int64
	seconds      int64
	microseconds int64
}

type pyTimezone struct {
	inst   val.PyInstance
	offset int64 // in seconds
	usec   int64 // sub-second microseconds
	name   string
	named  bool // whether an explicit name was given
}

// tzOffsetMicros returns the total UTC offset in microseconds.
func tzOffsetMicros(t *pyTimezone) int64 {
	return t.offset*1000000 + t.usec
}

type pyDate struct {
	inst  val.PyInstance
	year  int
	month int
	day   int
}

type pyTime struct {
	inst        val.PyInstance
	hour        int
	minute      int
	second      int
	microsecond int
	tzinfo      val.Value
	fold        int
}

type pyDateTime struct {
	inst        val.PyInstance
	year        int
	month       int
	day         int
	hour        int
	minute      int
	second      int
	microsecond int
	tzinfo      val.Value
	fold        int
}

func normTimeDelta(d, s, us int64) (int64, int64, int64) {
	totalUs := (d*86400+s)*1000000 + us
	totalSec := totalUs / 1000000
	remUs := totalUs % 1000000
	if remUs < 0 {
		remUs += 1000000
		totalSec--
	}
	days := totalSec / 86400
	remSec := totalSec % 86400
	if remSec < 0 {
		remSec += 86400
		days--
	}
	return days, remSec, remUs
}

// checkDateArgs validates calendar fields with exact CPython messages.
func checkDateArgs(ctx *val.ExecContext, year, month, day int) bool {
	if year < 1 || year > 9999 {
		ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("year must be in %d..%d, not %d", 1, 9999, year)))
		return false
	}
	if month < 1 || month > 12 {
		ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("month must be in 1..12, not %d", month)))
		return false
	}
	dim := isoDaysInMonth(year, month)
	if day < 1 || day > dim {
		ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("day %d must be in range 1..%d for month %d in year %d", day, dim, month, year)))
		return false
	}
	return true
}

// checkTimeArgs validates clock fields with exact CPython messages.
func checkTimeArgs(ctx *val.ExecContext, h, m, s, us, fold int) bool {
	if h < 0 || h > 23 {
		ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("hour must be in 0..23, not %d", h)))
		return false
	}
	if m < 0 || m > 59 {
		ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("minute must be in 0..59, not %d", m)))
		return false
	}
	if s < 0 || s > 59 {
		ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("second must be in 0..59, not %d", s)))
		return false
	}
	if us < 0 || us > 999999 {
		ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("microsecond must be in 0..999999, not %d", us)))
		return false
	}
	if fold != 0 && fold != 1 {
		ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("fold must be either 0 or 1, not %d", fold)))
		return false
	}
	return true
}

// dtIntArg reads an integer constructor argument (supporting __index__).
func dtIntArg(ctx *val.ExecContext, v val.Value, what string) (int64, bool) {
	n, ok := intOf(ctx, v)
	if !ok {
		if v.IsFloat64() {
			ctx.Raise(val.NewException(val.TypeErrorType, "'float' object cannot be interpreted as an integer"))
		} else {
			ctx.Raise(val.NewException(val.TypeErrorType, "'"+typeNameOf(v)+"' object cannot be interpreted as an integer"))
		}
		return 0, false
	}
	return n, true
}

// checkTzinfo validates a tzinfo argument (None or tzinfo subclass).
func checkTzinfo(ctx *val.ExecContext, tz val.Value) bool {
	if tz.IsNone() {
		return true
	}
	if tz.Type() == tzinfoType || val.IsSubclass(tz.Type(), tzinfoType) {
		return true
	}
	ctx.Raise(val.NewException(val.TypeErrorType, "tzinfo argument must be None or of a tzinfo subclass, not type '"+typeNameOf(tz)+"'"))
	return false
}

// checkTimezoneOffsetUs validates a utcoffset/dst result range in micros.
func checkTimezoneOffsetUs(ctx *val.ExecContext, us int64, repr string) bool {
	if us <= -86400000000 || us >= 86400000000 {
		ctx.Raise(val.NewException(val.ValueErrorType, "offset must be a timedelta strictly between -timedelta(hours=24) and timedelta(hours=24), not "+repr))
		return false
	}
	return true
}

// ---- aware datetime/time comparison (PEP 495) ----------------------------

// dtLikeFields extracts comparable fields from a datetime value.
// Exact-type instances use the fast path; subclasses use attributes.
func dtLikeFields(ctx *val.ExecContext, v val.Value) (y, mo, d, h, mi, s, us, fold int, tz val.Value, ok bool) {
	if v.Type() == datetimeType {
		dt := (*pyDateTime)(val.AsPointer(v))
		return dt.year, dt.month, dt.day, dt.hour, dt.minute, dt.second, dt.microsecond, dt.fold, dt.tzinfo, true
	}
	get := func(name string) (int64, bool) {
		a := val.GetAttrCtx(ctx, v, val.InternString(name))
		if ctx.HasException() {
			return 0, false
		}
		return intOf(ctx, a)
	}
	var f [8]int64
	names := []string{"year", "month", "day", "hour", "minute", "second", "microsecond", "fold"}
	for i, name := range names {
		n, ok := get(name)
		if !ok {
			if i == 7 {
				ctx.ClearException()
				f[7] = 0
				break
			}
			return 0, 0, 0, 0, 0, 0, 0, 0, val.NoneVal(), false
		}
		f[i] = n
	}
	tz = val.GetAttrCtx(ctx, v, val.InternString("tzinfo"))
	if ctx.HasException() {
		return 0, 0, 0, 0, 0, 0, 0, 0, val.NoneVal(), false
	}
	return int(f[0]), int(f[1]), int(f[2]), int(f[3]), int(f[4]), int(f[5]), int(f[6]), int(f[7]), tz, true
}

// tmLikeFields extracts comparable fields from a time value.
func tmLikeFields(ctx *val.ExecContext, v val.Value) (h, mi, s, us, fold int, tz val.Value, ok bool) {
	if v.Type() == timeType {
		tm := (*pyTime)(val.AsPointer(v))
		return tm.hour, tm.minute, tm.second, tm.microsecond, tm.fold, tm.tzinfo, true
	}
	get := func(name string) (int64, bool) {
		a := val.GetAttrCtx(ctx, v, val.InternString(name))
		if ctx.HasException() {
			return 0, false
		}
		return intOf(ctx, a)
	}
	var f [5]int64
	names := []string{"hour", "minute", "second", "microsecond", "fold"}
	for i, name := range names {
		n, ok := get(name)
		if !ok {
			if i == 4 {
				ctx.ClearException()
				f[4] = 0
				break
			}
			return 0, 0, 0, 0, 0, val.NoneVal(), false
		}
		f[i] = n
	}
	tz = val.GetAttrCtx(ctx, v, val.InternString("tzinfo"))
	if ctx.HasException() {
		return 0, 0, 0, 0, 0, val.NoneVal(), false
	}
	return int(f[0]), int(f[1]), int(f[2]), int(f[3]), int(f[4]), tz, true
}

// dtTzinfoOf returns the tzinfo of a datetime value (exact or subclass).
func dtTzinfoOf(ctx *val.ExecContext, v val.Value) val.Value {
	if v.Type() == datetimeType {
		return (*pyDateTime)(val.AsPointer(v)).tzinfo
	}
	tz := val.GetAttrCtx(ctx, v, val.InternString("tzinfo"))
	if ctx.HasException() {
		ctx.ClearException()
		return val.NoneVal()
	}
	return tz
}

// isDateTimeValue reports whether v is a datetime (including subclasses).
func isDateTimeValue(v val.Value) bool {
	t := v.Type()
	if t == datetimeType {
		return true
	}
	if t == nil {
		return false
	}
	return val.IsSubclass(t, datetimeType)
}

// isTimeValue reports whether v is a time (including subclasses, excluding datetime).
func isTimeValue(v val.Value) bool {
	t := v.Type()
	if t == timeType {
		return true
	}
	if t == nil {
		return false
	}
	return val.IsSubclass(t, timeType) && !val.IsSubclass(t, datetimeType)
}

// flipFoldVeto implements CPython's pep495_eq_exception: it calls
// tz.utcoffset with the fold bit flipped; the veto triggers when the
// flipped offset differs from the actual one (ambiguous wall time).
func flipFoldVeto(ctx *val.ExecContext, tz val.Value, y, mo, d, h, mi, s, us, fold int, actualOff int64) (bool, bool) {
	flipped := newDateTimeVal(y, mo, d, h, mi, s, us, tz, fold^1)
	off, offNone, ok := callTzOffset(ctx, tz, flipped)
	if !ok {
		return false, false
	}
	if offNone {
		return false, true
	}
	return off != actualOff, true
}

// pep495Veto returns true when a cross-tzinfo equality that tested equal
// must report not-equal (either side is fold-ambiguous at its wall time).
func pep495Veto(ctx *val.ExecContext, atz val.Value, ay, amo, ad, ah, ami, as_, aus, afold int, aoff int64, btz val.Value, by, bmo, bd, bh, bmi, bs, bus, bfold int, boff int64) (bool, bool) {
	if v, ok := flipFoldVeto(ctx, atz, ay, amo, ad, ah, ami, as_, aus, afold, aoff); !ok {
		return false, false
	} else if v {
		return true, true
	}
	if v, ok := flipFoldVeto(ctx, btz, by, bmo, bd, bh, bmi, bs, bus, bfold, boff); !ok {
		return false, false
	} else if v {
		return true, true
	}
	return false, true
}

// cmpOpResult evaluates an ordering/equality opcode on diff (-1/0/+1).
// op: 0 ==, 1 !=, 2 <, 3 <=, 4 >, 5 >=.
func cmpOpResult(op int, diff int64) bool {
	switch op {
	case 0:
		return diff == 0
	case 1:
		return diff != 0
	case 2:
		return diff < 0
	case 3:
		return diff <= 0
	case 4:
		return diff > 0
	default:
		return diff >= 0
	}
}

// wallDiffMicros compares two wall clocks; returns -1, 0 or +1.
func wallDiffMicros(ay, amo, ad, ah, ami, as_, aus, by, bmo, bd, bh, bmi, bs, bus int) int64 {
	au := wallFieldsMicros(ay, amo, ad, ah, ami, as_, aus)
	bu := wallFieldsMicros(by, bmo, bd, bh, bmi, bs, bus)
	switch {
	case au < bu:
		return -1
	case au > bu:
		return 1
	default:
		return 0
	}
}

// datetimeCompare implements PEP 495 datetime comparison.
// op: 0 ==, 1 !=, 2 <, 3 <=, 4 >, 5 >=.
// Returns (result, notImplemented, ok).
func datetimeCompare(ctx *val.ExecContext, av, bv val.Value, op int) (bool, bool, bool) {
	if !isDateTimeValue(bv) {
		return false, true, true
	}
	ay, amo, ad, ah, ami, as_, aus, afold, atz, ok := dtLikeFields(ctx, av)
	if !ok {
		return false, false, false
	}
	by, bmo, bd, bh, bmi, bs, bus, bfold, btz, ok := dtLikeFields(ctx, bv)
	if !ok {
		return false, false, false
	}
	if tzIdentical(atz, btz) {
		return cmpOpResult(op, wallDiffMicros(ay, amo, ad, ah, ami, as_, aus, by, bmo, bd, bh, bmi, bs, bus)), false, true
	}
	aoff, anone, ok := callTzOffset(ctx, atz, av)
	if !ok {
		return false, false, false
	}
	boff, bnone, ok := callTzOffset(ctx, btz, bv)
	if !ok {
		return false, false, false
	}
	if anone != bnone {
		if op == 0 {
			return false, false, true
		}
		if op == 1 {
			return true, false, true
		}
		ctx.Raise(val.NewException(val.TypeErrorType, "can't compare offset-naive and offset-aware datetimes"))
		return false, false, false
	}
	var diff int64
	switch {
	case anone && bnone, aoff == boff:
		diff = wallDiffMicros(ay, amo, ad, ah, ami, as_, aus, by, bmo, bd, bh, bmi, bs, bus)
	default:
		au := wallFieldsMicros(ay, amo, ad, ah, ami, as_, aus) - aoff
		bu := wallFieldsMicros(by, bmo, bd, bh, bmi, bs, bus) - boff
		switch {
		case au < bu:
			diff = -1
		case au > bu:
			diff = 1
		}
	}
	if (op == 0 || op == 1) && diff == 0 {
		veto, ok := pep495Veto(ctx, atz, ay, amo, ad, ah, ami, as_, aus, afold, aoff, btz, by, bmo, bd, bh, bmi, bs, bus, bfold, boff)
		if !ok {
			return false, false, false
		}
		if veto {
			diff = 1
		}
	}
	return cmpOpResult(op, diff), false, true
}

// datetimeHash implements PEP 495 hashing: naive hashes the wall clock,
// aware hashes the UTC instant computed with fold forced to 0.
func datetimeHash(ctx *val.ExecContext, v val.Value) (int64, bool) {
	y, mo, d, h, mi, s, us, fold, tz, ok := dtLikeFields(ctx, v)
	if !ok {
		return 0, false
	}
	wallUS := wallFieldsMicros(y, mo, d, h, mi, s, us)
	if tzIdentical(tz, val.NoneVal()) {
		return val.HashInt64(wallUS), true
	}
	fold0 := newDateTimeVal(y, mo, d, h, mi, s, us, tz, 0)
	_ = fold
	off, offNone, ok := callTzOffset(ctx, tz, fold0)
	if !ok {
		return 0, false
	}
	if offNone {
		return val.HashInt64(wallUS), true
	}
	return val.HashInt64(wallUS - off), true
}

// timeCompare implements time comparison (PEP 495 without the fold veto).
// op: 0 ==, 1 !=, 2 <, 3 <=, 4 >, 5 >=.
func timeCompare(ctx *val.ExecContext, av, bv val.Value, op int) (bool, bool, bool) {
	if !isTimeValue(bv) {
		return false, true, true
	}
	ah, ami, as_, aus, _, atz, ok := tmLikeFields(ctx, av)
	if !ok {
		return false, false, false
	}
	bh, bmi, bs, bus, _, btz, ok := tmLikeFields(ctx, bv)
	if !ok {
		return false, false, false
	}
	if tzIdentical(atz, btz) {
		return cmpOpResult(op, wallDiffMicros(1, 1, 1, ah, ami, as_, aus, 1, 1, 1, bh, bmi, bs, bus)), false, true
	}
	aoff, anone, ok := callTzOffsetTime(ctx, atz)
	if !ok {
		return false, false, false
	}
	boff, bnone, ok := callTzOffsetTime(ctx, btz)
	if !ok {
		return false, false, false
	}
	if anone != bnone {
		if op == 0 {
			return false, false, true
		}
		if op == 1 {
			return true, false, true
		}
		ctx.Raise(val.NewException(val.TypeErrorType, "can't compare offset-naive and offset-aware times"))
		return false, false, false
	}
	var diff int64
	au := wallFieldsMicros(1, 1, 1, ah, ami, as_, aus)
	bu := wallFieldsMicros(1, 1, 1, bh, bmi, bs, bus)
	switch {
	case anone && bnone, aoff == boff:
		diff = wallDiffMicros(1, 1, 1, ah, ami, as_, aus, 1, 1, 1, bh, bmi, bs, bus)
	default:
		au -= aoff
		bu -= boff
		switch {
		case au < bu:
			diff = -1
		case au > bu:
			diff = 1
		}
	}
	return cmpOpResult(op, diff), false, true
}

// timeHash hashes wall clock for naive, UTC instant (fold 0) for aware.
func timeHash(ctx *val.ExecContext, v val.Value) (int64, bool) {
	h, mi, s, us, _, tz, ok := tmLikeFields(ctx, v)
	if !ok {
		return 0, false
	}
	wallUS := wallFieldsMicros(1, 1, 1, h, mi, s, us)
	if tzIdentical(tz, val.NoneVal()) {
		return val.HashInt64(wallUS), true
	}
	off, offNone, ok := callTzOffsetTime(ctx, tz)
	if !ok {
		return 0, false
	}
	if offNone {
		return val.HashInt64(wallUS), true
	}
	return val.HashInt64(wallUS - off), true
}

// callTzOffsetTime calls tz.utcoffset(None) for time values.
func callTzOffsetTime(ctx *val.ExecContext, tz val.Value) (int64, bool, bool) {
	if tz.IsNone() {
		return 0, true, true
	}
	if tz.Type() == timezoneType {
		return tzOffsetMicros((*pyTimezone)(val.AsPointer(tz))), false, true
	}
	return tzDeltaMicros(ctx, tz, "utcoffset", val.NoneVal())
}

// callTzName calls tz.tzname(dtVal) with validation (None or str).
func callTzName(ctx *val.ExecContext, tz, dtVal val.Value) (string, bool, bool) {
	if tz.IsNone() {
		return "", true, true
	}
	if tz.Type() == timezoneType {
		t := (*pyTimezone)(val.AsPointer(tz))
		if t.named {
			return t.name, false, true
		}
		us := tzOffsetMicros(t)
		if us == 0 {
			return "UTC", false, true
		}
		sign := "+"
		if us < 0 {
			sign = "-"
			us = -us
		}
		h := us / 3600000000
		m := (us % 3600000000) / 60000000
		sec := (us % 60000000) / 1000000
		if sec == 0 {
			return fmt.Sprintf("UTC%s%02d:%02d", sign, h, m), false, true
		}
		return fmt.Sprintf("UTC%s%02d:%02d:%02d", sign, h, m, sec), false, true
	}
	r, ok := tzCallMethod(ctx, tz, "tzname", dtVal)
	if !ok {
		return "", false, false
	}
	if r.IsNone() {
		return "", true, true
	}
	if !r.IsAnyString() {
		ctx.Raise(val.NewException(val.TypeErrorType, "tzinfo.tzname() must return None or a string, not '"+typeNameOf(r)+"'"))
		return "", false, false
	}
	return r.AsString(), false, true
}

// localOffsetForWall resolves the system-local UTC offset (micros) for a
// wall time, with era-side selection by fold (same rule as ZoneInfo).
func localOffsetForWall(wallUS int64, fold int) (int64, string, bool) {
	wallSec := wallUS / 1000000
	loc := time.Local
	at := func(ts int64) (int64, string) {
		t := time.Unix(ts, 0).In(loc)
		_, off := t.Zone()
		name, _ := t.Zone()
		return int64(off) * 1000000, name
	}
	seen := make(map[int64]bool)
	var offs []int64
	for _, p := range []int64{wallSec - 86400, wallSec, wallSec + 86400} {
		o, _ := at(p)
		if !seen[o] {
			seen[o] = true
			offs = append(offs, o)
		}
	}
	if len(offs) == 1 {
		o, name := at(wallSec - offs[0]/1000000)
		_ = o
		return offs[0], name, true
	}
	// Ambiguous/nonexistent: find bracketing transition by scanning.
	minTS := wallSec - offs[0]/1000000
	for _, o := range offs[1:] {
		if ts := wallSec - o/1000000; ts < minTS {
			minTS = ts
		}
	}
	// Scan forward from minTS for the offset change (bounded: 2 days).
	T := int64(1 << 62)
	prev, _ := at(minTS - 1)
	for t := minTS; t < minTS+2*86400; t += 1799 {
		o, _ := at(t)
		if o != prev {
			// Binary search exact transition.
			lo, hi := t-1799, t
			for lo+1 < hi {
				mid := (lo + hi) / 2
				mo, _ := at(mid)
				if mo == prev {
					lo = mid
				} else {
					hi = mid
				}
			}
			T = hi
			break
		}
	}
	if T == int64(1<<62) {
		o, name := at(wallSec - offs[0]/1000000)
		_ = o
		return offs[0], name, true
	}
	if fold == 0 {
		o, name := at(T - 1)
		return o, name, true
	}
	o, name := at(T)
	return o, name, true
}

// localOffsetForInstant resolves the local offset/abbr for a UTC instant (micros).
func localOffsetForInstant(instantUS int64) (int64, string) {
	ts := instantUS / 1000000
	t := time.Unix(ts, 0).In(time.Local)
	_, off := t.Zone()
	name, _ := t.Zone()
	// One fixpoint iteration for transitions within the offset window.
	t2 := time.Unix(ts+int64(off), 0).In(time.Local)
	_, off2 := t2.Zone()
	if off2 == off {
		return int64(off) * 1000000, name
	}
	name2, _ := t2.Zone()
	return int64(off2) * 1000000, name2
}

func initDateTimeExtraMethods() {
	// datetime.utcoffset/dst/tzname
	datetimeType.Dict.Set(val.InternString("utcoffset"), val.NewBuiltinFuncVal("utcoffset", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		_, _, _, _, _, _, _, _, tz, ok := dtLikeFields(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		off, offNone, ok := callTzOffset(ctx, tz, args[0])
		if !ok {
			return val.NoneVal()
		}
		if offNone {
			return val.NoneVal()
		}
		return newTimeDeltaVal(0, 0, off)
	}))
	datetimeType.Dict.Set(val.InternString("dst"), val.NewBuiltinFuncVal("dst", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		_, _, _, _, _, _, _, _, tz, ok := dtLikeFields(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		off, offNone, ok := callTzDst(ctx, tz, args[0])
		if !ok {
			return val.NoneVal()
		}
		if offNone {
			return val.NoneVal()
		}
		return newTimeDeltaVal(0, 0, off)
	}))
	datetimeType.Dict.Set(val.InternString("tzname"), val.NewBuiltinFuncVal("tzname", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		_, _, _, _, _, _, _, _, tz, ok := dtLikeFields(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		name, isNone, ok := callTzName(ctx, tz, args[0])
		if !ok {
			return val.NoneVal()
		}
		if isNone {
			return val.NoneVal()
		}
		return val.NewStringVal(name)
	}))
	datetimeType.Dict.Set(val.InternString("astimezone"), val.NewBuiltinFuncVal("astimezone", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		tz := val.NoneVal()
		if len(pa) > 1 {
			tz = pa[1]
		} else if v, ok := kwArg(args, kwnames, "tz"); ok {
			tz = v
		}
		y, mo, d, h, mi, s, us, fold, selfTz, ok := dtLikeFields(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		wallUS := wallFieldsMicros(y, mo, d, h, mi, s, us)
		var instant int64
		if tzIdentical(selfTz, val.NoneVal()) {
			// Naive: the instant is wall minus the local offset.
			off, _, _ := localOffsetForWall(wallUS, fold)
			instant = wallUS - off
		} else {
			off, offNone, ok := callTzOffset(ctx, selfTz, args[0])
			if !ok {
				return val.NoneVal()
			}
			if offNone {
				off2, _, _ := localOffsetForWall(wallUS, fold)
				instant = wallUS - off2
			} else {
				instant = wallUS - off
			}
		}
		var target val.Value
		if tz.IsNone() {
			off, abbr := localOffsetForInstant(instant)
			target = newTimezoneVal(off/1000000, off%1000000, abbr, true)
		} else {
			if !checkTzinfo(ctx, tz) {
				return val.NoneVal()
			}
			// Same tzinfo object: return self unchanged.
			if tzIdentical(selfTz, tz) {
				return args[0]
			}
			target = tz
		}
		uy, umo, ud, uh, umi, us_, uus := wallMicrosToFields(instant)
		tmp := newDateTimeVal(uy, umo, ud, uh, umi, us_, uus, target, 0)
		m := val.GetAttrCtx(ctx, target, val.InternString("fromutc"))
		if ctx.HasException() {
			return val.NoneVal()
		}
		return ctx.Invoke1(m, tmp)
	}))
	// time.utcoffset/dst/tzname
	timeType.Dict.Set(val.InternString("utcoffset"), val.NewBuiltinFuncVal("utcoffset", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		_, _, _, _, _, tz, ok := tmLikeFields(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		off, offNone, ok := callTzOffsetTime(ctx, tz)
		if !ok {
			return val.NoneVal()
		}
		if offNone {
			return val.NoneVal()
		}
		return newTimeDeltaVal(0, 0, off)
	}))
	timeType.Dict.Set(val.InternString("dst"), val.NewBuiltinFuncVal("dst", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		_, _, _, _, _, tz, ok := tmLikeFields(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if tz.IsNone() {
			return val.NoneVal()
		}
		if tz.Type() == timezoneType {
			return val.NoneVal()
		}
		off, offNone, ok := tzDeltaMicros(ctx, tz, "dst", val.NoneVal())
		if !ok {
			return val.NoneVal()
		}
		if offNone {
			return val.NoneVal()
		}
		return newTimeDeltaVal(0, 0, off)
	}))
	timeType.Dict.Set(val.InternString("tzname"), val.NewBuiltinFuncVal("tzname", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		_, _, _, _, _, tz, ok := tmLikeFields(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		name, isNone, ok := callTzName(ctx, tz, val.NoneVal())
		if !ok {
			return val.NoneVal()
		}
		if isNone {
			return val.NoneVal()
		}
		return val.NewStringVal(name)
	}))
	datetimeType.InvalidateVersion()
	timeType.InvalidateVersion()
}

func newTimeDeltaVal(days, seconds, microseconds int64) val.Value {
	d, s, us := normTimeDelta(days, seconds, microseconds)
	return newTimeDeltaRaw(d, s, us)
}

func newTimeDeltaForType(cls *val.PyType, days, seconds, microseconds int64) val.Value {
	d, s, us := normTimeDelta(days, seconds, microseconds)
	return allocTimeDelta(cls, d, s, us)
}

// allocTimeDelta builds a timedelta with the native Go payload layout for cls.
// Subclasses share this layout via PyType.InstanceAlloc / __new__.
func allocTimeDelta(cls *val.PyType, days, seconds, microseconds int64) val.Value {
	td := &pyTimeDelta{
		days:         days,
		seconds:      seconds,
		microseconds: microseconds,
	}
	val.InitInstanceWithType(cls, &td.inst)
	return val.ObjectVal(&td.inst.Header)
}

// newTimeDeltaRaw builds a timedelta without normalization (inputs must
// already satisfy 0 <= seconds < 86400 and 0 <= microseconds < 1000000).
func newTimeDeltaRaw(days, seconds, microseconds int64) val.Value {
	return allocTimeDelta(timedeltaType, days, seconds, microseconds)
}

func allocTimezone(cls *val.PyType, offsetSeconds, usec int64, name string, named bool) val.Value {
	tz := &pyTimezone{
		offset: offsetSeconds,
		usec:   usec,
		name:   name,
		named:  named,
	}
	val.InitInstanceWithType(cls, &tz.inst)
	return val.ObjectVal(&tz.inst.Header)
}

func newTimezoneVal(offsetSeconds, usec int64, name string, named bool) val.Value {
	return allocTimezone(timezoneType, offsetSeconds, usec, name, named)
}

// newTimezoneFromOffset builds a timezone, returning the UTC singleton for
// an unnamed zero offset (matching CPython).
func newTimezoneFromOffset(offsetSeconds, usec int64, name string, named bool) val.Value {
	if !named && offsetSeconds == 0 && usec == 0 {
		return utcTimezoneVal
	}
	return newTimezoneVal(offsetSeconds, usec, name, named)
}

func allocDate(cls *val.PyType, year, month, day int) val.Value {
	d := &pyDate{
		year:  year,
		month: month,
		day:   day,
	}
	val.InitInstanceWithType(cls, &d.inst)
	return val.ObjectVal(&d.inst.Header)
}

func newDateVal(year, month, day int) val.Value {
	return allocDate(dateType, year, month, day)
}

func allocTime(cls *val.PyType, hour, min, sec, us int, tz val.Value, fold int) val.Value {
	if tz.IsNone() {
		tz = val.NoneVal()
	}
	t := &pyTime{
		hour:        hour,
		minute:      min,
		second:      sec,
		microsecond: us,
		tzinfo:      tz,
		fold:        fold,
	}
	val.InitInstanceWithType(cls, &t.inst)
	return val.ObjectVal(&t.inst.Header)
}

func newTimeVal(hour, min, sec, us int, tz val.Value, fold int) val.Value {
	return allocTime(timeType, hour, min, sec, us, tz, fold)
}

func allocDateTime(cls *val.PyType, year, month, day, hour, min, sec, us int, tz val.Value, fold int) val.Value {
	if tz.IsNone() {
		tz = val.NoneVal()
	}
	dt := &pyDateTime{
		year:        year,
		month:       month,
		day:         day,
		hour:        hour,
		minute:      min,
		second:      sec,
		microsecond: us,
		tzinfo:      tz,
		fold:        fold,
	}
	val.InitInstanceWithType(cls, &dt.inst)
	return val.ObjectVal(&dt.inst.Header)
}

func newDateTimeVal(year, month, day, hour, min, sec, us int, tz val.Value, fold int) val.Value {
	return allocDateTime(datetimeType, year, month, day, hour, min, sec, us, tz, fold)
}

// dtReprTypeName returns the CPython tp_name-style repr prefix: the builtin's
// module-qualified name for exact instances, or the subclass short name.
func dtReprTypeName(tp, base *val.PyType, baseName string) string {
	if tp == nil || tp == base {
		return baseName
	}
	return tp.Name
}

// dtGetterProp registers a read-only attribute descriptor backed by the native
// payload, so subclasses inherit payload fields through normal MRO lookup.
func dtGetterProp(name string, get func(v val.Value) val.Value) val.Value {
	return val.NewPropertyVal(val.NewBuiltinFuncVal(name, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "descriptor '"+name+"' requires an object"))
			return val.NoneVal()
		}
		return get(args[0])
	}), val.NoneVal(), val.NoneVal())
}

func initDatetimeTypes() {
	datetimeTypesOnce.Do(func() {
		initTzinfoType()
		initTimezoneType()
		initTimeDeltaType()
		initDateType()
		initTimeType()
		initDateTimeType()
		val.ShadowDateTimePacker = packShadowDateTime
		val.DateTimeNewHook = newDateTimeSubclass
	})
}

func newDateTimeSubclass(ctx *val.ExecContext, cls *val.PyType, args []val.Value, kwnames []val.Value) (val.Value, bool) {
	if cls == nil {
		return val.NoneVal(), false
	}
	if cls == datetimeType || val.IsSubclass(cls, datetimeType) {
		y, mo, d, h, mi, s, us, tz, fold, ok := parseDateTimeArgs(ctx, args, kwnames)
		if !ok {
			return val.NoneVal(), false
		}
		return allocDateTime(cls, y, mo, d, h, mi, s, us, tz, fold), true
	}
	if cls == timeType || val.IsSubclass(cls, timeType) {
		h, m, s, us, tz, fold, ok := parseTimeArgs(ctx, args, kwnames)
		if !ok {
			return val.NoneVal(), false
		}
		return allocTime(cls, h, m, s, us, tz, fold), true
	}
	if cls == dateType || val.IsSubclass(cls, dateType) {
		y, m, d, ok := parseDateArgs(ctx, args, kwnames)
		if !ok {
			return val.NoneVal(), false
		}
		return allocDate(cls, y, m, d), true
	}
	if cls == timedeltaType || val.IsSubclass(cls, timedeltaType) {
		d, s, us := parseTimeDeltaArgs(args, kwnames)
		return newTimeDeltaForType(cls, d, s, us), true
	}
	return val.NoneVal(), false
}

func packShadowDateTime(v val.Value) (uint8, [12]byte, byte, val.Value) {
	var data [12]byte
	tp := v.Type()
	if tp == nil || !v.IsInstance() {
		return 0, data, 0, val.NoneVal()
	}
	if tp == datetimeType || val.IsSubclass(tp, datetimeType) {
		dt := (*pyDateTime)(val.AsPointer(v))
		data[0] = byte(dt.year >> 8)
		data[1] = byte(dt.year & 0xFF)
		data[2] = byte(dt.month)
		data[3] = byte(dt.day)
		data[4] = byte(dt.hour)
		data[5] = byte(dt.minute)
		data[6] = byte(dt.second)
		data[7] = byte(dt.microsecond >> 16)
		data[8] = byte((dt.microsecond >> 8) & 0xFF)
		data[9] = byte(dt.microsecond & 0xFF)
		return 3, data, byte(dt.fold), dt.tzinfo
	}
	if tp == timeType || val.IsSubclass(tp, timeType) {
		t := (*pyTime)(val.AsPointer(v))
		data[0] = byte(t.hour)
		data[1] = byte(t.minute)
		data[2] = byte(t.second)
		data[3] = byte(t.microsecond >> 16)
		data[4] = byte((t.microsecond >> 8) & 0xFF)
		data[5] = byte(t.microsecond & 0xFF)
		return 2, data, byte(t.fold), t.tzinfo
	}
	if tp == dateType || val.IsSubclass(tp, dateType) {
		d := (*pyDate)(val.AsPointer(v))
		data[0] = byte(d.year >> 8)
		data[1] = byte(d.year & 0xFF)
		data[2] = byte(d.month)
		data[3] = byte(d.day)
		return 1, data, 0, val.NoneVal()
	}
	if tp == timedeltaType || val.IsSubclass(tp, timedeltaType) {
		td := (*pyTimeDelta)(val.AsPointer(v))
		d := int32(td.days)
		s := int32(td.seconds)
		us := int32(td.microseconds)
		data[0], data[1], data[2], data[3] = byte(d), byte(d>>8), byte(d>>16), byte(d>>24)
		data[4], data[5], data[6], data[7] = byte(s), byte(s>>8), byte(s>>16), byte(s>>24)
		data[8], data[9], data[10], data[11] = byte(us), byte(us>>8), byte(us>>16), byte(us>>24)
		return 4, data, 0, val.NoneVal()
	}
	return 0, data, 0, val.NoneVal()
}

func initTzinfoType() {
	tzinfoType = val.MustNewType("tzinfo", []*val.PyType{val.ObjectType}, nil)
	tzinfoType.Basicsize = 16
	tzinfoType.Flags |= val.FlagForbidDynamicAttrs
	tzinfoType.Dict.Set(val.InternString("__module__"), val.InternString("datetime"))

	// Base implementations return None (naive) per CPython semantics.
	tzinfoType.Dict.Set(val.InternString("utcoffset"), val.NewBuiltinFuncVal("utcoffset", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))
	tzinfoType.Dict.Set(val.InternString("dst"), val.NewBuiltinFuncVal("dst", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))
	tzinfoType.Dict.Set(val.InternString("tzname"), val.NewBuiltinFuncVal("tzname", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))
	// Generic fromutc conversion (CPython tzinfo.fromutc algorithm).
	// Resolves via the runtime utcoffset/dst overrides of self.
	tzinfoType.Dict.Set(val.InternString("fromutc"), val.NewBuiltinFuncVal("fromutc", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "fromutc: argument must be a datetime"))
			return val.NoneVal()
		}
		self := pa[0]
		dt := pa[1]
		if !isDateTimeValue(dt) {
			ctx.Raise(val.NewException(val.TypeErrorType, "fromutc: argument must be a datetime"))
			return val.NoneVal()
		}
		selfTz := dtTzinfoOf(ctx, dt)
		if !tzIdentical(selfTz, self) {
			ctx.Raise(val.NewException(val.ValueErrorType, "fromutc: dt.tzinfo is not self"))
			return val.NoneVal()
		}
		off, offNone, ok := callTzOffset(ctx, self, dt)
		if !ok {
			return val.NoneVal()
		}
		if offNone {
			ctx.Raise(val.NewException(val.ValueErrorType, "fromutc: non-None utcoffset() result required"))
			return val.NoneVal()
		}
		d, dNone, ok := callTzDst(ctx, self, dt)
		if !ok {
			return val.NoneVal()
		}
		if dNone {
			ctx.Raise(val.NewException(val.ValueErrorType, "fromutc: non-None dst() result required"))
			return val.NoneVal()
		}
		res := dt
		if delta := off - d; delta != 0 {
			res = datetimeType.Slots.NbAdd(ctx, dt, newTimeDeltaVal(0, 0, delta))
			if ctx.HasException() {
				return val.NoneVal()
			}
			d2, d2None, ok := callTzDst(ctx, self, res)
			if !ok {
				return val.NoneVal()
			}
			if d2None {
				ctx.Raise(val.NewException(val.ValueErrorType, "fromutc: tz.dst() gave inconsistent results; cannot convert"))
				return val.NoneVal()
			}
			_ = d2
			d = d2
		}
		if d != 0 {
			res = datetimeType.Slots.NbAdd(ctx, res, newTimeDeltaVal(0, 0, d))
			if ctx.HasException() {
				return val.NoneVal()
			}
		}
		return res
	}))
	tzinfoType.InvalidateVersion()
}

// tzIdentical reports tzinfo identity (None equals None).
func tzIdentical(a, b val.Value) bool {
	if a.IsNone() && b.IsNone() {
		return true
	}
	if a.IsNone() || b.IsNone() {
		return false
	}
	return val.AsPointer(a) == val.AsPointer(b)
}

// tzCallMethod invokes tz.<name>(arg) and returns the raw result.
// Fast paths avoid callbacks for builtin fixed-offset timezones.
func tzCallMethod(ctx *val.ExecContext, tz val.Value, name string, arg val.Value) (val.Value, bool) {
	m := val.GetAttrCtx(ctx, tz, val.InternString(name))
	if ctx.HasException() {
		return val.NoneVal(), false
	}
	r := ctx.Invoke1(m, arg)
	if ctx.HasException() {
		return val.NoneVal(), false
	}
	return r, true
}

// tzDeltaMicros validates a utcoffset/dst result: None or a timedelta
// strictly between -24h and +24h. Returns micros and isNone.
func tzDeltaMicros(ctx *val.ExecContext, tz val.Value, method string, arg val.Value) (int64, bool, bool) {
	r, ok := tzCallMethod(ctx, tz, method, arg)
	if !ok {
		return 0, false, false
	}
	if r.IsNone() {
		return 0, true, true
	}
	if !val.IsSubclass(r.Type(), timedeltaType) {
		ctx.Raise(val.NewException(val.TypeErrorType, "tzinfo."+method+"() must return None or timedelta, not '"+typeNameOf(r)+"'"))
		return 0, false, false
	}
	td := (*pyTimeDelta)(val.AsPointer(r))
	us := (td.days*86400+td.seconds)*1000000 + td.microseconds
	if us <= -86400000000 || us >= 86400000000 {
		ctx.Raise(val.NewException(val.ValueErrorType, "offset must be a timedelta strictly between -timedelta(hours=24) and timedelta(hours=24), not "+val.PyRepr(ctx, r)))
		return 0, false, false
	}
	return us, false, true
}

// callTzOffset calls tz.utcoffset(dtVal) with validation. None tz means naive.
func callTzOffset(ctx *val.ExecContext, tz, dtVal val.Value) (int64, bool, bool) {
	if tz.IsNone() {
		return 0, true, true
	}
	if tz.Type() == timezoneType {
		return tzOffsetMicros((*pyTimezone)(val.AsPointer(tz))), false, true
	}
	return tzDeltaMicros(ctx, tz, "utcoffset", dtVal)
}

// callTzDst calls tz.dst(dtVal) with validation. None tz means naive.
func callTzDst(ctx *val.ExecContext, tz, dtVal val.Value) (int64, bool, bool) {
	if tz.IsNone() {
		return 0, true, true
	}
	if tz.Type() == timezoneType {
		return 0, false, true
	}
	return tzDeltaMicros(ctx, tz, "dst", dtVal)
}

func parseTimezoneArgs(ctx *val.ExecContext, args, kwnames []val.Value) (offsetSec, offsetUsec int64, name string, nameGiven, ok bool) {
	pa := posArgs(args, kwnames)
	if len(pa) < 1 {
		ctx.Raise(val.NewException(val.TypeErrorType, "timezone() missing required argument 'offset' (pos 1)"))
		return 0, 0, "", false, false
	}
	if len(pa) > 2 {
		ctx.Raise(val.NewException(val.TypeErrorType, "timezone() takes at most 2 arguments ("+itoa(len(pa))+" given)"))
		return 0, 0, "", false, false
	}
	offsetArg := pa[0]
	if !val.IsSubclass(offsetArg.Type(), timedeltaType) {
		ctx.Raise(val.NewException(val.TypeErrorType, "timezone() argument 'offset' must be datetime.timedelta, not "+typeNameOf(offsetArg)))
		return 0, 0, "", false, false
	}
	td := (*pyTimeDelta)(val.AsPointer(offsetArg))
	us := (td.days*86400 + td.seconds) * 1000000
	us += td.microseconds
	if !checkTimezoneOffsetUs(ctx, us, val.PyRepr(ctx, offsetArg)) {
		return 0, 0, "", false, false
	}
	offsetSec = td.days*86400 + td.seconds
	offsetUsec = td.microseconds
	if len(pa) > 1 {
		nv := pa[1]
		nameGiven = true
		if !nv.IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "timezone() argument 'name' must be str, not "+typeNameOf(nv)))
			return 0, 0, "", false, false
		}
		name = nv.AsString()
	}
	if v, ok := kwArg(args, kwnames, "offset"); ok {
		if !val.IsSubclass(v.Type(), timedeltaType) {
			ctx.Raise(val.NewException(val.TypeErrorType, "timezone() argument 'offset' must be datetime.timedelta, not "+typeNameOf(v)))
			return 0, 0, "", false, false
		}
		td2 := (*pyTimeDelta)(val.AsPointer(v))
		us2 := (td2.days*86400 + td2.seconds) * 1000000
		us2 += td2.microseconds
		if !checkTimezoneOffsetUs(ctx, us2, val.PyRepr(ctx, v)) {
			return 0, 0, "", false, false
		}
		offsetSec = td2.days*86400 + td2.seconds
		offsetUsec = td2.microseconds
	}
	if v, ok := kwArg(args, kwnames, "name"); ok {
		nameGiven = true
		if !v.IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "timezone() argument 'name' must be str, not "+typeNameOf(v)))
			return 0, 0, "", false, false
		}
		name = v.AsString()
	}
	return offsetSec, offsetUsec, name, nameGiven, true
}

func initTimezoneType() {
	timezoneType = val.MustNewType("timezone", []*val.PyType{tzinfoType}, nil)
	timezoneType.Basicsize = 32
	timezoneType.Flags |= val.FlagForbidDynamicAttrs
	timezoneType.Dict.Set(val.InternString("__module__"), val.InternString("datetime"))
	timezoneType.InstanceAlloc = func(cls *val.PyType) val.Value {
		return allocTimezone(cls, 0, 0, "", false)
	}

	timezoneType.Dict.Set(val.DunderNew, val.NewBuiltinFuncVal("timezone.__new__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			ctx.Raise(val.NewException(val.TypeErrorType, "timezone.__new__(X): X is not a type object"))
			return val.NoneVal()
		}
		cls := args[0].AsType()
		if cls != timezoneType && !val.IsSubclass(cls, timezoneType) {
			ctx.Raise(val.NewException(val.TypeErrorType, cls.Name+" is not a subtype of timezone"))
			return val.NoneVal()
		}
		offSec, offUsec, name, nameGiven, ok := parseTimezoneArgs(ctx, args[1:], kwnames)
		if !ok {
			return val.NoneVal()
		}
		if cls == timezoneType && !nameGiven && offSec == 0 && offUsec == 0 {
			return utcTimezoneVal
		}
		return allocTimezone(cls, offSec, offUsec, name, nameGiven)
	}))

	timezoneType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if callable.IsType() {
			offSec, offUsec, name, nameGiven, ok := parseTimezoneArgs(ctx, args, kwnames)
			if !ok {
				return val.NoneVal()
			}
			if !nameGiven && offSec == 0 && offUsec == 0 {
				return utcTimezoneVal
			}
			return allocTimezone(callable.AsType(), offSec, offUsec, name, nameGiven)
		}
		ctx.Raise(val.NewException(val.TypeErrorType, "timezone objects are not callable"))
		return val.NoneVal()
	}

	timezoneType.Dict.Set(val.InternString("utcoffset"), val.NewBuiltinFuncVal("utcoffset", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		tz := (*pyTimezone)(val.AsPointer(args[0]))
		return newTimeDeltaVal(0, 0, tzOffsetMicros(tz))
	}))

	timezoneType.Dict.Set(val.InternString("tzname"), val.NewBuiltinFuncVal("tzname", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		tz := (*pyTimezone)(val.AsPointer(args[0]))
		if tz.named {
			return val.NewStringVal(tz.name)
		}
		us := tzOffsetMicros(tz)
		if us == 0 {
			return val.NewStringVal("UTC")
		}
		sign := "+"
		if us < 0 {
			sign = "-"
			us = -us
		}
		h := us / 3600000000
		m := (us % 3600000000) / 60000000
		sec := (us % 60000000) / 1000000
		if sec == 0 {
			return val.NewStringVal(fmt.Sprintf("UTC%s%02d:%02d", sign, h, m))
		}
		return val.NewStringVal(fmt.Sprintf("UTC%s%02d:%02d:%02d", sign, h, m, sec))
	}))

	timezoneType.Dict.Set(val.InternString("dst"), val.NewBuiltinFuncVal("dst", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))

	timezoneType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		tz := (*pyTimezone)(val.AsPointer(args[0]))
		if tzOffsetMicros(tz) == 0 && (tz.name == "" || tz.name == "UTC") {
			return val.NewStringVal("datetime.timezone.utc")
		}
		td := newTimeDeltaVal(0, 0, tzOffsetMicros(tz))
		if tz.name != "" {
			return val.NewStringVal(fmt.Sprintf("datetime.timezone(%s, %q)", val.PyRepr(ctx, td), tz.name))
		}
		return val.NewStringVal(fmt.Sprintf("datetime.timezone(%s)", val.PyRepr(ctx, td)))
	}))

	timezoneType.Dict.Set(val.InternString("__str__"), val.NewBuiltinFuncVal("__str__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		tz := (*pyTimezone)(val.AsPointer(args[0]))
		if tz.named {
			return val.NewStringVal(tz.name)
		}
		us := tzOffsetMicros(tz)
		if us == 0 {
			return val.NewStringVal("UTC")
		}
		sign := "+"
		if us < 0 {
			sign = "-"
			us = -us
		}
		h := us / 3600000000
		m := (us % 3600000000) / 60000000
		sec := (us % 60000000) / 1000000
		if sec == 0 {
			return val.NewStringVal(fmt.Sprintf("UTC%s%02d:%02d", sign, h, m))
		}
		return val.NewStringVal(fmt.Sprintf("UTC%s%02d:%02d:%02d", sign, h, m, sec))
	}))

	utcTimezoneVal = newTimezoneVal(0, 0, "UTC", true)
	timezoneType.Dict.Set(val.InternString("utc"), utcTimezoneVal)
	timezoneType.InvalidateVersion()
}

func parseTimeDeltaArgs(args, kwnames []val.Value) (d, s, us int64) {
	var ms, min, h, w int64
	pa := posArgs(args, kwnames)
	if len(pa) > 0 && pa[0].IsInt64() {
		d = pa[0].AsInt64()
	}
	if len(pa) > 1 && pa[1].IsInt64() {
		s = pa[1].AsInt64()
	}
	if len(pa) > 2 && pa[2].IsInt64() {
		us = pa[2].AsInt64()
	}
	if len(pa) > 3 && pa[3].IsInt64() {
		ms = pa[3].AsInt64()
	}
	if len(pa) > 4 && pa[4].IsInt64() {
		min = pa[4].AsInt64()
	}
	if len(pa) > 5 && pa[5].IsInt64() {
		h = pa[5].AsInt64()
	}
	if len(pa) > 6 && pa[6].IsInt64() {
		w = pa[6].AsInt64()
	}
	if v, ok := kwArg(args, kwnames, "days"); ok && v.IsInt64() {
		d = v.AsInt64()
	}
	if v, ok := kwArg(args, kwnames, "seconds"); ok && v.IsInt64() {
		s = v.AsInt64()
	}
	if v, ok := kwArg(args, kwnames, "microseconds"); ok && v.IsInt64() {
		us = v.AsInt64()
	}
	if v, ok := kwArg(args, kwnames, "milliseconds"); ok && v.IsInt64() {
		ms = v.AsInt64()
	}
	if v, ok := kwArg(args, kwnames, "minutes"); ok && v.IsInt64() {
		min = v.AsInt64()
	}
	if v, ok := kwArg(args, kwnames, "hours"); ok && v.IsInt64() {
		h = v.AsInt64()
	}
	if v, ok := kwArg(args, kwnames, "weeks"); ok && v.IsInt64() {
		w = v.AsInt64()
	}
	d += w * 7
	s += h*3600 + min*60
	us += ms * 1000
	return d, s, us
}

func initTimeDeltaType() {
	timedeltaType = val.MustNewType("timedelta", []*val.PyType{val.ObjectType}, nil)
	timedeltaType.Basicsize = 40
	timedeltaType.Flags |= val.FlagForbidDynamicAttrs
	timedeltaType.Dict.Set(val.InternString("__module__"), val.InternString("datetime"))
	timedeltaType.InstanceAlloc = func(cls *val.PyType) val.Value {
		return allocTimeDelta(cls, 0, 0, 0)
	}
	timedeltaType.Dict.Set(val.DunderNew, val.NewBuiltinFuncVal("timedelta.__new__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			ctx.Raise(val.NewException(val.TypeErrorType, "timedelta.__new__(X): X is not a type object"))
			return val.NoneVal()
		}
		cls := args[0].AsType()
		if cls != timedeltaType && !val.IsSubclass(cls, timedeltaType) {
			ctx.Raise(val.NewException(val.TypeErrorType, cls.Name+" is not a subtype of timedelta"))
			return val.NoneVal()
		}
		d, s, us := parseTimeDeltaArgs(args[1:], kwnames)
		return newTimeDeltaForType(cls, d, s, us)
	}))

	timedeltaType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if callable.IsType() {
			d, s, us := parseTimeDeltaArgs(args, kwnames)
			return newTimeDeltaForType(callable.AsType(), d, s, us)
		}
		ctx.Raise(val.NewException(val.TypeErrorType, "timedelta objects are not callable"))
		return val.NoneVal()
	}

	timedeltaType.Slots.TpGetAttr = func(ctx *val.ExecContext, obj, name val.Value) val.Value {
		td := (*pyTimeDelta)(val.AsPointer(obj))
		switch name.AsString() {
		case "days":
			return val.Int64Val(td.days)
		case "seconds":
			return val.Int64Val(td.seconds)
		case "microseconds":
			return val.Int64Val(td.microseconds)
		}
		return val.ObjectGetAttr(ctx, obj, name)
	}
	timedeltaType.Dict.Set(val.InternString("days"), dtGetterProp("days", func(v val.Value) val.Value {
		return val.Int64Val((*pyTimeDelta)(val.AsPointer(v)).days)
	}))
	timedeltaType.Dict.Set(val.InternString("seconds"), dtGetterProp("seconds", func(v val.Value) val.Value {
		return val.Int64Val((*pyTimeDelta)(val.AsPointer(v)).seconds)
	}))
	timedeltaType.Dict.Set(val.InternString("microseconds"), dtGetterProp("microseconds", func(v val.Value) val.Value {
		return val.Int64Val((*pyTimeDelta)(val.AsPointer(v)).microseconds)
	}))

	timedeltaType.Dict.Set(val.InternString("total_seconds"), val.NewBuiltinFuncVal("total_seconds", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		td := (*pyTimeDelta)(val.AsPointer(args[0]))
		sec := float64(td.days)*86400.0 + float64(td.seconds) + float64(td.microseconds)/1e6
		return val.Float64Val(sec)
	}))

	timedeltaType.Slots.NbAdd = func(ctx *val.ExecContext, a, b val.Value) val.Value {
		if val.IsSubclass(a.Type(), timedeltaType) && val.IsSubclass(b.Type(), timedeltaType) {
			t1 := (*pyTimeDelta)(val.AsPointer(a))
			t2 := (*pyTimeDelta)(val.AsPointer(b))
			return newTimeDeltaVal(t1.days+t2.days, t1.seconds+t2.seconds, t1.microseconds+t2.microseconds)
		}
		return val.NotImplementedVal()
	}

	timedeltaType.Slots.NbSub = func(ctx *val.ExecContext, a, b val.Value) val.Value {
		if val.IsSubclass(a.Type(), timedeltaType) && val.IsSubclass(b.Type(), timedeltaType) {
			t1 := (*pyTimeDelta)(val.AsPointer(a))
			t2 := (*pyTimeDelta)(val.AsPointer(b))
			return newTimeDeltaVal(t1.days-t2.days, t1.seconds-t2.seconds, t1.microseconds-t2.microseconds)
		}
		return val.NotImplementedVal()
	}

	// NOTE: Slots.NbMul is (re)assigned after InvalidateVersion below: the
	// Dict __mul__ entry causes syncDunderSlots to install a left-operand
	// trampoline that breaks reflected int*timedelta.

	timedeltaType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		td := (*pyTimeDelta)(val.AsPointer(args[0]))
		name := dtReprTypeName(args[0].Type(), timedeltaType, "datetime.timedelta")
		parts := []string{}
		if td.days != 0 {
			parts = append(parts, fmt.Sprintf("days=%d", td.days))
		}
		if td.seconds != 0 {
			parts = append(parts, fmt.Sprintf("seconds=%d", td.seconds))
		}
		if td.microseconds != 0 {
			parts = append(parts, fmt.Sprintf("microseconds=%d", td.microseconds))
		}
		if len(parts) == 0 {
			return val.NewStringVal(name + "(0)")
		}
		return val.NewStringVal(name + "(" + strings.Join(parts, ", ") + ")")
	}))

	timedeltaType.Dict.Set(val.InternString("__str__"), val.NewBuiltinFuncVal("__str__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		td := (*pyTimeDelta)(val.AsPointer(args[0]))
		h := td.seconds / 3600
		m := (td.seconds % 3600) / 60
		s := td.seconds % 60
		dayStr := ""
		switch {
		case td.days == 1:
			dayStr = "1 day, "
		case td.days == -1:
			dayStr = "-1 day, "
		case td.days != 0:
			dayStr = fmt.Sprintf("%d days, ", td.days)
		}
		if td.microseconds != 0 {
			return val.NewStringVal(fmt.Sprintf("%s%d:%02d:%02d.%06d", dayStr, h, m, s, td.microseconds))
		}
		return val.NewStringVal(fmt.Sprintf("%s%d:%02d:%02d", dayStr, h, m, s))
	}))

	timedeltaType.Dict.Set(val.InternString("__eq__"), val.NewBuiltinFuncVal("__eq__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !val.IsSubclass(args[1].Type(), timedeltaType) {
			return val.NotImplementedVal()
		}
		t1 := (*pyTimeDelta)(val.AsPointer(args[0]))
		t2 := (*pyTimeDelta)(val.AsPointer(args[1]))
		return val.BoolVal(t1.days == t2.days && t1.seconds == t2.seconds && t1.microseconds == t2.microseconds)
	}))

	timedeltaType.Dict.Set(val.InternString("__lt__"), val.NewBuiltinFuncVal("__lt__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !val.IsSubclass(args[1].Type(), timedeltaType) {
			ctx.Raise(val.NewException(val.TypeErrorType, "'<' not supported between instances of 'timedelta' and '"+args[1].Type().Name+"'"))
			return val.NoneVal()
		}
		t1 := (*pyTimeDelta)(val.AsPointer(args[0]))
		t2 := (*pyTimeDelta)(val.AsPointer(args[1]))
		us1 := (t1.days*86400+t1.seconds)*1000000 + t1.microseconds
		us2 := (t2.days*86400+t2.seconds)*1000000 + t2.microseconds
		return val.BoolVal(us1 < us2)
	}))

	timedeltaType.Dict.Set(val.InternString("__le__"), val.NewBuiltinFuncVal("__le__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !val.IsSubclass(args[1].Type(), timedeltaType) {
			ctx.Raise(val.NewException(val.TypeErrorType, "'<=' not supported between instances of 'timedelta' and '"+args[1].Type().Name+"'"))
			return val.NoneVal()
		}
		t1 := (*pyTimeDelta)(val.AsPointer(args[0]))
		t2 := (*pyTimeDelta)(val.AsPointer(args[1]))
		us1 := (t1.days*86400+t1.seconds)*1000000 + t1.microseconds
		us2 := (t2.days*86400+t2.seconds)*1000000 + t2.microseconds
		return val.BoolVal(us1 <= us2)
	}))

	timedeltaType.Dict.Set(val.InternString("__gt__"), val.NewBuiltinFuncVal("__gt__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !val.IsSubclass(args[1].Type(), timedeltaType) {
			ctx.Raise(val.NewException(val.TypeErrorType, "'>' not supported between instances of 'timedelta' and '"+args[1].Type().Name+"'"))
			return val.NoneVal()
		}
		t1 := (*pyTimeDelta)(val.AsPointer(args[0]))
		t2 := (*pyTimeDelta)(val.AsPointer(args[1]))
		us1 := (t1.days*86400+t1.seconds)*1000000 + t1.microseconds
		us2 := (t2.days*86400+t2.seconds)*1000000 + t2.microseconds
		return val.BoolVal(us1 > us2)
	}))

	timedeltaType.Dict.Set(val.InternString("__ge__"), val.NewBuiltinFuncVal("__ge__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !val.IsSubclass(args[1].Type(), timedeltaType) {
			ctx.Raise(val.NewException(val.TypeErrorType, "'>=' not supported between instances of 'timedelta' and '"+args[1].Type().Name+"'"))
			return val.NoneVal()
		}
		t1 := (*pyTimeDelta)(val.AsPointer(args[0]))
		t2 := (*pyTimeDelta)(val.AsPointer(args[1]))
		us1 := (t1.days*86400+t1.seconds)*1000000 + t1.microseconds
		us2 := (t2.days*86400+t2.seconds)*1000000 + t2.microseconds
		return val.BoolVal(us1 >= us2)
	}))

	timedeltaType.Dict.Set(val.InternString("__hash__"), val.NewBuiltinFuncVal("__hash__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		td := (*pyTimeDelta)(val.AsPointer(args[0]))
		// CPython hashes the (days, seconds, microseconds) tuple.
		tmp := val.NewTupleVal(val.Int64Val(td.days), val.Int64Val(td.seconds), val.Int64Val(td.microseconds))
		return val.Int64Val(int64(val.HashValue(tmp)))
	}))

	timedeltaType.Dict.Set(val.InternString("min"), newTimeDeltaRaw(-999999999, 0, 0))
	timedeltaType.Dict.Set(val.InternString("max"), newTimeDeltaRaw(999999999, 24*3600-1, 999999))
	timedeltaType.Dict.Set(val.InternString("resolution"), newTimeDeltaRaw(0, 0, 1))

	timedeltaType.Dict.Set(val.InternString("__reduce__"), val.NewBuiltinFuncVal("__reduce__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		td := (*pyTimeDelta)(val.AsPointer(args[0]))
		return val.NewTupleVal(
			val.TypeVal(args[0].Type()),
			val.NewTupleVal(val.Int64Val(td.days), val.Int64Val(td.seconds), val.Int64Val(td.microseconds)),
		)
	}))

	// __bool__: zero timedelta is falsy.
	timedeltaType.Dict.Set(val.InternString("__bool__"), val.NewBuiltinFuncVal("__bool__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		td := (*pyTimeDelta)(val.AsPointer(args[0]))
		return val.BoolVal(td.days != 0 || td.seconds != 0 || td.microseconds != 0)
	}))

	// Expose slot-backed dunders for hasattr parity.
	// Both orders are accepted so subclass/reflected dispatch stays correct.
	timedeltaMul := func(ctx *val.ExecContext, a, b val.Value) val.Value {
		tdVal, other := a, b
		if !val.IsSubclass(a.Type(), timedeltaType) {
			if !val.IsSubclass(b.Type(), timedeltaType) {
				return val.NotImplementedVal()
			}
			tdVal, other = b, a
		}
		td := (*pyTimeDelta)(val.AsPointer(tdVal))
		if other.IsInt64() || other.IsBool() {
			n := other.AsInt64()
			return newTimeDeltaVal(td.days*n, td.seconds*n, td.microseconds*n)
		}
		if other.IsFloat64() {
			f := other.AsFloat64()
			totalSec := (float64(td.days)*86400.0 + float64(td.seconds) + float64(td.microseconds)/1e6) * f
			rounded := int64(math.RoundToEven(totalSec * 1000000))
			return newTimeDeltaVal(0, 0, rounded)
		}
		return val.NotImplementedVal()
	}
	timedeltaType.Dict.Set(val.InternString("__mul__"), val.NewBuiltinFuncVal("__mul__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return timedeltaMul(ctx, args[0], args[1])
	}))
	timedeltaType.Dict.Set(val.InternString("__rmul__"), val.NewBuiltinFuncVal("__rmul__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return timedeltaMul(ctx, args[0], args[1])
	}))

	timedeltaType.Dict.Set(val.InternString("__truediv__"), val.NewBuiltinFuncVal("__truediv__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !val.IsSubclass(args[0].Type(), timedeltaType) {
			return val.NotImplementedVal()
		}
		if val.IsSubclass(args[1].Type(), timedeltaType) {
			t1 := (*pyTimeDelta)(val.AsPointer(args[0]))
			t2 := (*pyTimeDelta)(val.AsPointer(args[1]))
			a := float64(t1.days)*86400.0 + float64(t1.seconds) + float64(t1.microseconds)/1e6
			b := float64(t2.days)*86400.0 + float64(t2.seconds) + float64(t2.microseconds)/1e6
			if b == 0 {
				ctx.Raise(val.NewException(val.ZeroDivisionErrorType, "division by zero"))
				return val.NoneVal()
			}
			return val.Float64Val(a / b)
		}
		if args[1].IsInt64() || args[1].IsBool() {
			n := args[1].AsInt64()
			if n == 0 {
				ctx.Raise(val.NewException(val.ZeroDivisionErrorType, "division by zero"))
				return val.NoneVal()
			}
			t1 := (*pyTimeDelta)(val.AsPointer(args[0]))
			totalUs := float64((t1.days*86400+t1.seconds))*1000000 + float64(t1.microseconds)
			return newTimeDeltaVal(0, 0, int64(math.RoundToEven(totalUs/float64(n))))
		}
		if args[1].IsFloat64() {
			f := args[1].AsFloat64()
			if f == 0 {
				ctx.Raise(val.NewException(val.ZeroDivisionErrorType, "division by zero"))
				return val.NoneVal()
			}
			t1 := (*pyTimeDelta)(val.AsPointer(args[0]))
			totalSec := float64(t1.days)*86400.0 + float64(t1.seconds) + float64(t1.microseconds)/1e6
			return newTimeDeltaVal(0, 0, int64(math.RoundToEven(totalSec/f*1000000)))
		}
		return val.NotImplementedVal()
	}))

	timedeltaType.Dict.Set(val.InternString("__floordiv__"), val.NewBuiltinFuncVal("__floordiv__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !val.IsSubclass(args[0].Type(), timedeltaType) {
			return val.NotImplementedVal()
		}
		t1 := (*pyTimeDelta)(val.AsPointer(args[0]))
		a := (t1.days*86400+t1.seconds)*1000000 + t1.microseconds
		if val.IsSubclass(args[1].Type(), timedeltaType) {
			t2 := (*pyTimeDelta)(val.AsPointer(args[1]))
			b := (t2.days*86400+t2.seconds)*1000000 + t2.microseconds
			if b == 0 {
				ctx.Raise(val.NewException(val.ZeroDivisionErrorType, "division by zero"))
				return val.NoneVal()
			}
			q := a / b
			if (a < 0) != (b < 0) && a%b != 0 {
				q--
			}
			return val.Int64Val(q)
		}
		if args[1].IsInt64() || args[1].IsBool() {
			n := args[1].AsInt64()
			if n == 0 {
				ctx.Raise(val.NewException(val.ZeroDivisionErrorType, "division by zero"))
				return val.NoneVal()
			}
			// Floor-divide micros by integer: result is a timedelta.
			q := a / n
			if (a < 0) != (n < 0) && a%n != 0 {
				q--
			}
			return newTimeDeltaVal(0, 0, q)
		}
		if args[1].IsFloat64() {
			f := args[1].AsFloat64()
			if f == 0 {
				ctx.Raise(val.NewException(val.ZeroDivisionErrorType, "division by zero"))
				return val.NoneVal()
			}
			return newTimeDeltaVal(0, 0, int64(math.Floor(float64(a)/f)))
		}
		return val.NotImplementedVal()
	}))

	timedeltaType.Dict.Set(val.InternString("__mod__"), val.NewBuiltinFuncVal("__mod__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !val.IsSubclass(args[0].Type(), timedeltaType) || !val.IsSubclass(args[1].Type(), timedeltaType) {
			return val.NotImplementedVal()
		}
		t1 := (*pyTimeDelta)(val.AsPointer(args[0]))
		t2 := (*pyTimeDelta)(val.AsPointer(args[1]))
		a := (t1.days*86400+t1.seconds)*1000000 + t1.microseconds
		b := (t2.days*86400+t2.seconds)*1000000 + t2.microseconds
		if b == 0 {
			ctx.Raise(val.NewException(val.ZeroDivisionErrorType, "division by zero"))
			return val.NoneVal()
		}
		r := a % b
		if r != 0 && (r < 0) != (b < 0) {
			r += b
		}
		return newTimeDeltaVal(0, 0, r)
	}))

	timedeltaType.Dict.Set(val.InternString("__divmod__"), val.NewBuiltinFuncVal("__divmod__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !val.IsSubclass(args[0].Type(), timedeltaType) || !val.IsSubclass(args[1].Type(), timedeltaType) {
			return val.NotImplementedVal()
		}
		t1 := (*pyTimeDelta)(val.AsPointer(args[0]))
		t2 := (*pyTimeDelta)(val.AsPointer(args[1]))
		a := (t1.days*86400+t1.seconds)*1000000 + t1.microseconds
		b := (t2.days*86400+t2.seconds)*1000000 + t2.microseconds
		if b == 0 {
			ctx.Raise(val.NewException(val.ZeroDivisionErrorType, "division by zero"))
			return val.NoneVal()
		}
		q := a / b
		r := a % b
		if r != 0 && (r < 0) != (b < 0) {
			r += b
			q--
		}
		return val.NewTupleVal(val.Int64Val(q), newTimeDeltaVal(0, 0, r))
	}))

	timedeltaType.Dict.Set(val.InternString("__neg__"), val.NewBuiltinFuncVal("__neg__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !val.IsSubclass(args[0].Type(), timedeltaType) {
			return val.NotImplementedVal()
		}
		td := (*pyTimeDelta)(val.AsPointer(args[0]))
		return newTimeDeltaVal(-td.days, -td.seconds, -td.microseconds)
	}))

	timedeltaType.Dict.Set(val.InternString("__pos__"), val.NewBuiltinFuncVal("__pos__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !val.IsSubclass(args[0].Type(), timedeltaType) {
			return val.NotImplementedVal()
		}
		td := (*pyTimeDelta)(val.AsPointer(args[0]))
		return newTimeDeltaVal(td.days, td.seconds, td.microseconds)
	}))

	timedeltaType.Dict.Set(val.InternString("__abs__"), val.NewBuiltinFuncVal("__abs__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !val.IsSubclass(args[0].Type(), timedeltaType) {
			return val.NotImplementedVal()
		}
		td := (*pyTimeDelta)(val.AsPointer(args[0]))
		if td.days < 0 || (td.days == 0 && (td.seconds < 0 || (td.seconds == 0 && td.microseconds < 0))) {
			return newTimeDeltaVal(-td.days, -td.seconds, -td.microseconds)
		}
		return newTimeDeltaVal(td.days, td.seconds, td.microseconds)
	}))

	timedeltaType.InvalidateVersion()
	// syncDunderSlots redirects Slots.NbMul through the Dict __mul__
	// trampoline (dispatched on the left operand), which breaks reflected
	// int*timedelta. Restore the order-tolerant slot after the sync.
	timedeltaType.Slots.NbMul = func(ctx *val.ExecContext, a, b val.Value) val.Value {
		return timedeltaMul(ctx, a, b)
	}
}

func parseDateArgs(ctx *val.ExecContext, args, kwnames []val.Value) (y, m, d int, ok bool) {
	pa := posArgs(args, kwnames)
	if len(pa) == 1 && len(kwnames) == 0 && pa[0].IsBytes() && len(pa[0].AsBytes().Data) == 4 {
		b := pa[0].AsBytes().Data
		y = int(b[0])<<8 | int(b[1])
		m, d = int(b[2]), int(b[3])
		if !checkDateArgs(ctx, y, m, d) {
			return 0, 0, 0, false
		}
		return y, m, d, true
	}
	get := func(idx int, name string, def int64) (int, bool) {
		if idx < len(pa) {
			n, ok := dtIntArg(ctx, pa[idx], name)
			if !ok {
				return 0, false
			}
			return int(n), true
		}
		if v, ok := kwArg(args, kwnames, name); ok {
			n, ok := dtIntArg(ctx, v, name)
			if !ok {
				return 0, false
			}
			return int(n), true
		}
		return int(def), true
	}
	y, ok = get(0, "year", 0)
	if !ok {
		return 0, 0, 0, false
	}
	m, ok = get(1, "month", 0)
	if !ok {
		return 0, 0, 0, false
	}
	d, ok = get(2, "day", 0)
	if !ok {
		return 0, 0, 0, false
	}
	if len(pa)+len(kwnames) < 3 {
		ctx.Raise(val.NewException(val.TypeErrorType, "date() takes 3 arguments (year, month, day)"))
		return 0, 0, 0, false
	}
	if !checkDateArgs(ctx, y, m, d) {
		return 0, 0, 0, false
	}
	return y, m, d, true
}

func initDateType() {
	dateType = val.MustNewType("date", []*val.PyType{val.ObjectType}, nil)
	dateType.Basicsize = 32
	dateType.Flags |= val.FlagForbidDynamicAttrs
	dateType.Dict.Set(val.InternString("__module__"), val.InternString("datetime"))
	dateType.InstanceAlloc = func(cls *val.PyType) val.Value {
		return allocDate(cls, 0, 0, 0)
	}
	dateType.Dict.Set(val.DunderNew, val.NewBuiltinFuncVal("date.__new__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			ctx.Raise(val.NewException(val.TypeErrorType, "date.__new__(X): X is not a type object"))
			return val.NoneVal()
		}
		cls := args[0].AsType()
		if cls != dateType && !val.IsSubclass(cls, dateType) {
			ctx.Raise(val.NewException(val.TypeErrorType, cls.Name+" is not a subtype of date"))
			return val.NoneVal()
		}
		y, m, d, ok := parseDateArgs(ctx, args[1:], kwnames)
		if !ok {
			return val.NoneVal()
		}
		return allocDate(cls, y, m, d)
	}))

	dateType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if callable.IsType() {
			y, m, d, ok := parseDateArgs(ctx, args, kwnames)
			if !ok {
				return val.NoneVal()
			}
			return allocDate(callable.AsType(), y, m, d)
		}
		ctx.Raise(val.NewException(val.TypeErrorType, "date objects are not callable"))
		return val.NoneVal()
	}

	dateType.Slots.TpGetAttr = func(ctx *val.ExecContext, obj, name val.Value) val.Value {
		d := (*pyDate)(val.AsPointer(obj))
		switch name.AsString() {
		case "year":
			return val.Int64Val(int64(d.year))
		case "month":
			return val.Int64Val(int64(d.month))
		case "day":
			return val.Int64Val(int64(d.day))
		}
		return val.ObjectGetAttr(ctx, obj, name)
	}
	dateType.Dict.Set(val.InternString("year"), dtGetterProp("year", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyDate)(val.AsPointer(v)).year))
	}))
	dateType.Dict.Set(val.InternString("month"), dtGetterProp("month", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyDate)(val.AsPointer(v)).month))
	}))
	dateType.Dict.Set(val.InternString("day"), dtGetterProp("day", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyDate)(val.AsPointer(v)).day))
	}))

	dateType.Dict.Set(val.InternString("today"), val.NewBuiltinFuncVal("today", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		now := time.Now()
		return newDateVal(now.Year(), int(now.Month()), now.Day())
	}))

	dateType.Dict.Set(val.InternString("fromtimestamp"), val.NewBuiltinFuncVal("fromtimestamp", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		idx := 0
		if len(pa) > 0 && pa[0].IsType() {
			idx = 1
		}
		if len(pa)-idx != 1 || len(kwnames) != 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "date.fromtimestamp() takes exactly one argument"))
			return val.NoneVal()
		}
		tv := pa[idx]
		var ts float64
		switch {
		case tv.IsInt64():
			ts = float64(tv.AsInt64())
		case tv.IsFloat64():
			ts = tv.AsFloat64()
		default:
			ctx.Raise(val.NewException(val.TypeErrorType, "fromtimestamp() argument must be a number"))
			return val.NoneVal()
		}
		sec := int64(ts)
		nsec := int64((ts - float64(sec)) * 1e9)
		t := time.Unix(sec, nsec).In(time.Local)
		return newDateVal(t.Year(), int(t.Month()), t.Day())
	}))

	dateType.Dict.Set(val.InternString("fromisoformat"), val.NewBuiltinFuncVal("fromisoformat", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		s := ""
		if len(args) > 1 {
			if !args[1].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "fromisoformat() argument must be str"))
				return val.NoneVal()
			}
			s = args[1].AsString()
		}
		y, mo, d, ok := parseIsoDateOnly(s)
		if !ok {
			ctx.Raise(val.NewException(val.ValueErrorType, "Invalid isoformat string: '"+s+"'"))
			return val.NoneVal()
		}
		if !checkDateArgs(ctx, y, mo, d) {
			return val.NoneVal()
		}
		return newDateVal(y, mo, d)
	}))

	dateType.Dict.Set(val.InternString("isoformat"), val.NewBuiltinFuncVal("isoformat", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		d := (*pyDate)(val.AsPointer(args[0]))
		return val.NewStringVal(fmt.Sprintf("%04d-%02d-%02d", d.year, d.month, d.day))
	}))

	dateType.Dict.Set(val.InternString("weekday"), val.NewBuiltinFuncVal("weekday", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		d := (*pyDate)(val.AsPointer(args[0]))
		t := time.Date(d.year, time.Month(d.month), d.day, 0, 0, 0, 0, time.UTC)
		// Go Sunday = 0, Python Monday = 0
		w := (int(t.Weekday()) + 6) % 7
		return val.Int64Val(int64(w))
	}))

	dateType.Dict.Set(val.InternString("isoweekday"), val.NewBuiltinFuncVal("isoweekday", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		d := (*pyDate)(val.AsPointer(args[0]))
		t := time.Date(d.year, time.Month(d.month), d.day, 0, 0, 0, 0, time.UTC)
		w := (int(t.Weekday())+6)%7 + 1
		return val.Int64Val(int64(w))
	}))

	dateType.Dict.Set(val.InternString("replace"), val.NewBuiltinFuncVal("replace", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		d := (*pyDate)(val.AsPointer(args[0]))
		y, m, day := d.year, d.month, d.day
		if v, ok := kwArg(args, kwnames, "year"); ok {
			n, ok := dtIntArg(ctx, v, "year")
			if !ok {
				return val.NoneVal()
			}
			y = int(n)
		}
		if v, ok := kwArg(args, kwnames, "month"); ok {
			n, ok := dtIntArg(ctx, v, "month")
			if !ok {
				return val.NoneVal()
			}
			m = int(n)
		}
		if v, ok := kwArg(args, kwnames, "day"); ok {
			n, ok := dtIntArg(ctx, v, "day")
			if !ok {
				return val.NoneVal()
			}
			day = int(n)
		}
		if !checkDateArgs(ctx, y, m, day) {
			return val.NoneVal()
		}
		return allocDate(args[0].Type(), y, m, day)
	}))

	dateType.Dict.Set(val.InternString("isocalendar"), val.NewBuiltinFuncVal("isocalendar", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		d := (*pyDate)(val.AsPointer(args[0]))
		iy, iw, id := isoCalendar(d.year, d.month, d.day)
		return newIsoCalendarDate(iy, iw, id)
	}))

	dateType.Dict.Set(val.InternString("fromordinal"), val.NewBuiltinFuncVal("fromordinal", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		idx := 0
		if len(pa) > 0 && pa[0].IsType() {
			idx = 1
		}
		if len(pa)-idx < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "fromordinal() takes exactly 1 argument"))
			return val.NoneVal()
		}
		n, ok := intOf(ctx, pa[idx])
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "'"+typeNameOf(pa[idx])+"' object cannot be interpreted as an integer"))
			return val.NoneVal()
		}
		if n < 1 || n > 3652059 {
			ctx.Raise(val.NewException(val.ValueErrorType, "ordinal must be in range [1, 3652059]"))
			return val.NoneVal()
		}
		y, m, d := ordinalToYmd(n)
		return newDateVal(y, m, d)
	}))

	dateType.Dict.Set(val.InternString("toordinal"), val.NewBuiltinFuncVal("toordinal", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		d := (*pyDate)(val.AsPointer(args[0]))
		return val.Int64Val(ymdToOrdinal(d.year, d.month, d.day))
	}))

	dateType.Dict.Set(val.InternString("min"), newDateVal(1, 1, 1))
	dateType.Dict.Set(val.InternString("max"), newDateVal(9999, 12, 31))
	dateType.Dict.Set(val.InternString("resolution"), newTimeDeltaVal(1, 0, 0))

	dateType.Dict.Set(val.InternString("timetuple"), val.NewBuiltinFuncVal("timetuple", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		d := (*pyDate)(val.AsPointer(args[0]))
		t := time.Date(d.year, time.Month(d.month), d.day, 0, 0, 0, 0, time.UTC)
		w := (int(t.Weekday()) + 6) % 7
		yday := t.YearDay()
		return newStructTimeVal([]int64{
			int64(d.year), int64(d.month), int64(d.day),
			0, 0, 0,
			int64(w), int64(yday), -1,
		}, val.NoneVal(), val.NoneVal(), true)
	}))

	dateType.Dict.Set(val.InternString("ctime"), val.NewBuiltinFuncVal("ctime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		d := (*pyDate)(val.AsPointer(args[0]))
		t := time.Date(d.year, time.Month(d.month), d.day, 0, 0, 0, 0, time.UTC)
		return val.NewStringVal(t.Format("Mon Jan _2 15:04:05 2006"))
	}))

	dateType.Dict.Set(val.InternString("strftime"), val.NewBuiltinFuncVal("strftime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "strftime() requires a format string"))
			return val.NoneVal()
		}
		d := (*pyDate)(val.AsPointer(args[0]))
		t := time.Date(d.year, time.Month(d.month), d.day, 0, 0, 0, 0, time.UTC)
		wallUS := wallFieldsMicros(d.year, d.month, d.day, 0, 0, 0, 0)
		off, _, _ := localOffsetForWall(wallUS, 0)
		fctx := strftimeCtx{instant: wallUS - off, hasInst: true}
		return val.NewStringVal(pythonStrftime(t, 0, fctx, args[1].AsString()))
	}))

	dateType.Slots.NbAdd = func(ctx *val.ExecContext, a, b val.Value) val.Value {
		if val.IsSubclass(a.Type(), dateType) && !isDateTimeValue(a) && val.IsSubclass(b.Type(), timedeltaType) {
			d := (*pyDate)(val.AsPointer(a))
			td := (*pyTimeDelta)(val.AsPointer(b))
			t := time.Date(d.year, time.Month(d.month), d.day, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(td.days))
			return allocDate(a.Type(), t.Year(), int(t.Month()), t.Day())
		}
		return val.NotImplementedVal()
	}

	dateType.Slots.NbSub = func(ctx *val.ExecContext, a, b val.Value) val.Value {
		if val.IsSubclass(a.Type(), dateType) && !isDateTimeValue(a) && val.IsSubclass(b.Type(), timedeltaType) {
			d := (*pyDate)(val.AsPointer(a))
			td := (*pyTimeDelta)(val.AsPointer(b))
			t := time.Date(d.year, time.Month(d.month), d.day, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(-td.days))
			return allocDate(a.Type(), t.Year(), int(t.Month()), t.Day())
		}
		if val.IsSubclass(a.Type(), dateType) && !isDateTimeValue(a) &&
			val.IsSubclass(b.Type(), dateType) && !isDateTimeValue(b) {
			d1 := (*pyDate)(val.AsPointer(a))
			d2 := (*pyDate)(val.AsPointer(b))
			t1 := time.Date(d1.year, time.Month(d1.month), d1.day, 0, 0, 0, 0, time.UTC)
			t2 := time.Date(d2.year, time.Month(d2.month), d2.day, 0, 0, 0, 0, time.UTC)
			days := int64(t1.Sub(t2).Hours() / 24)
			return newTimeDeltaVal(days, 0, 0)
		}
		return val.NotImplementedVal()
	}

	dateType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		d := (*pyDate)(val.AsPointer(args[0]))
		name := dtReprTypeName(args[0].Type(), dateType, "datetime.date")
		return val.NewStringVal(fmt.Sprintf("%s(%d, %d, %d)", name, d.year, d.month, d.day))
	}))

	dateType.Dict.Set(val.InternString("__reduce__"), val.NewBuiltinFuncVal("__reduce__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		d := (*pyDate)(val.AsPointer(args[0]))
		b := val.NewBytesVal([]byte{byte(d.year >> 8), byte(d.year & 0xFF), byte(d.month), byte(d.day)})
		return val.NewTupleVal(val.TypeVal(args[0].Type()), val.NewTupleVal(b))
	}))

	dateType.Dict.Set(val.InternString("__str__"), val.NewBuiltinFuncVal("__str__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		d := (*pyDate)(val.AsPointer(args[0]))
		return val.NewStringVal(fmt.Sprintf("%04d-%02d-%02d", d.year, d.month, d.day))
	}))

	dateType.Dict.Set(val.InternString("__eq__"), val.NewBuiltinFuncVal("__eq__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if isDateTimeValue(args[1]) {
			return val.NotImplementedVal()
		}
		if !val.IsSubclass(args[1].Type(), dateType) {
			return val.NotImplementedVal()
		}
		d1 := (*pyDate)(val.AsPointer(args[0]))
		d2 := (*pyDate)(val.AsPointer(args[1]))
		return val.BoolVal(d1.year == d2.year && d1.month == d2.month && d1.day == d2.day)
	}))

	dateType.Dict.Set(val.InternString("__ne__"), val.NewBuiltinFuncVal("__ne__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if isDateTimeValue(args[1]) {
			return val.NotImplementedVal()
		}
		if !val.IsSubclass(args[1].Type(), dateType) {
			return val.NotImplementedVal()
		}
		d1 := (*pyDate)(val.AsPointer(args[0]))
		d2 := (*pyDate)(val.AsPointer(args[1]))
		return val.BoolVal(d1.year != d2.year || d1.month != d2.month || d1.day != d2.day)
	}))

	dateCmp := func(ctx *val.ExecContext, args []val.Value, op string, test func(d1, d2 *pyDate) bool) val.Value {
		if isDateTimeValue(args[1]) || !val.IsSubclass(args[1].Type(), dateType) {
			ctx.Raise(val.NewException(val.TypeErrorType, "'"+op+"' not supported between instances of 'date' and '"+args[1].Type().Name+"'"))
			return val.NoneVal()
		}
		d1 := (*pyDate)(val.AsPointer(args[0]))
		d2 := (*pyDate)(val.AsPointer(args[1]))
		return val.BoolVal(test(d1, d2))
	}
	dateType.Dict.Set(val.InternString("__lt__"), val.NewBuiltinFuncVal("__lt__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return dateCmp(ctx, args, "<", func(d1, d2 *pyDate) bool {
			if d1.year != d2.year {
				return d1.year < d2.year
			}
			if d1.month != d2.month {
				return d1.month < d2.month
			}
			return d1.day < d2.day
		})
	}))
	dateType.Dict.Set(val.InternString("__le__"), val.NewBuiltinFuncVal("__le__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return dateCmp(ctx, args, "<=", func(d1, d2 *pyDate) bool {
			if d1.year != d2.year {
				return d1.year < d2.year
			}
			if d1.month != d2.month {
				return d1.month < d2.month
			}
			return d1.day <= d2.day
		})
	}))
	dateType.Dict.Set(val.InternString("__gt__"), val.NewBuiltinFuncVal("__gt__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return dateCmp(ctx, args, ">", func(d1, d2 *pyDate) bool {
			if d1.year != d2.year {
				return d1.year > d2.year
			}
			if d1.month != d2.month {
				return d1.month > d2.month
			}
			return d1.day > d2.day
		})
	}))
	dateType.Dict.Set(val.InternString("__ge__"), val.NewBuiltinFuncVal("__ge__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return dateCmp(ctx, args, ">=", func(d1, d2 *pyDate) bool {
			if d1.year != d2.year {
				return d1.year > d2.year
			}
			if d1.month != d2.month {
				return d1.month > d2.month
			}
			return d1.day >= d2.day
		})
	}))

	dateType.Dict.Set(val.InternString("__hash__"), val.NewBuiltinFuncVal("__hash__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		d := (*pyDate)(val.AsPointer(args[0]))
		return val.Int64Val(int64(d.year*10000 + d.month*100 + d.day))
	}))

	dateType.Dict.Set(val.InternString("__radd__"), val.NewBuiltinFuncVal("__radd__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return dateType.Slots.NbAdd(ctx, args[0], args[1])
	}))

	dateType.InvalidateVersion()
}

func parseTimeArgs(ctx *val.ExecContext, args, kwnames []val.Value) (h, m, s, us int, tz val.Value, fold int, ok bool) {
	tz = val.NoneVal()
	pa := posArgs(args, kwnames)
	if len(pa) > 0 && pa[0].IsBytes() && len(pa[0].AsBytes().Data) == 6 {
		b := pa[0].AsBytes().Data
		h, m, s = int(b[0]), int(b[1]), int(b[2])
		us = int(b[3])<<16 | int(b[4])<<8 | int(b[5])
		if len(pa) > 1 {
			tz = pa[1]
		}
		if len(pa) > 2 {
			n, ok := dtIntArg(ctx, pa[2], "fold")
			if !ok {
				return 0, 0, 0, 0, tz, 0, false
			}
			fold = int(n)
		}
		if !checkTimeArgs(ctx, h, m, s, us, fold) || !checkTzinfo(ctx, tz) {
			return 0, 0, 0, 0, tz, 0, false
		}
		return h, m, s, us, tz, fold, true
	}
	get := func(idx int, name string) (int, bool) {
		if idx < len(pa) {
			n, ok := dtIntArg(ctx, pa[idx], name)
			if !ok {
				return 0, false
			}
			return int(n), true
		}
		if v, ok := kwArg(args, kwnames, name); ok {
			n, ok := dtIntArg(ctx, v, name)
			if !ok {
				return 0, false
			}
			return int(n), true
		}
		return 0, true
	}
	if h, ok = get(0, "hour"); !ok {
		return 0, 0, 0, 0, tz, 0, false
	}
	if m, ok = get(1, "minute"); !ok {
		return 0, 0, 0, 0, tz, 0, false
	}
	if s, ok = get(2, "second"); !ok {
		return 0, 0, 0, 0, tz, 0, false
	}
	if us, ok = get(3, "microsecond"); !ok {
		return 0, 0, 0, 0, tz, 0, false
	}
	if len(pa) > 4 {
		tz = pa[4]
	}
	if v, ok := kwArg(args, kwnames, "tzinfo"); ok {
		tz = v
	}
	if v, ok := kwArg(args, kwnames, "fold"); ok {
		n, ok := dtIntArg(ctx, v, "fold")
		if !ok {
			return 0, 0, 0, 0, tz, 0, false
		}
		fold = int(n)
	}
	if !checkTimeArgs(ctx, h, m, s, us, fold) {
		return 0, 0, 0, 0, tz, 0, false
	}
	if !checkTzinfo(ctx, tz) {
		return 0, 0, 0, 0, tz, 0, false
	}
	return h, m, s, us, tz, fold, true
}

func initTimeType() {
	timeType = val.MustNewType("time", []*val.PyType{val.ObjectType}, nil)
	timeType.Basicsize = 40
	timeType.Flags |= val.FlagForbidDynamicAttrs
	timeType.Dict.Set(val.InternString("__module__"), val.InternString("datetime"))
	timeType.InstanceAlloc = func(cls *val.PyType) val.Value {
		return allocTime(cls, 0, 0, 0, 0, val.NoneVal(), 0)
	}
	timeType.Dict.Set(val.DunderNew, val.NewBuiltinFuncVal("time.__new__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			ctx.Raise(val.NewException(val.TypeErrorType, "time.__new__(X): X is not a type object"))
			return val.NoneVal()
		}
		cls := args[0].AsType()
		if cls != timeType && !val.IsSubclass(cls, timeType) {
			ctx.Raise(val.NewException(val.TypeErrorType, cls.Name+" is not a subtype of time"))
			return val.NoneVal()
		}
		h, m, s, us, tz, fold, ok := parseTimeArgs(ctx, args[1:], kwnames)
		if !ok {
			return val.NoneVal()
		}
		return allocTime(cls, h, m, s, us, tz, fold)
	}))

	timeType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if callable.IsType() {
			h, m, s, us, tz, fold, ok := parseTimeArgs(ctx, args, kwnames)
			if !ok {
				return val.NoneVal()
			}
			return allocTime(callable.AsType(), h, m, s, us, tz, fold)
		}
		ctx.Raise(val.NewException(val.TypeErrorType, "time objects are not callable"))
		return val.NoneVal()
	}

	timeType.Slots.TpGetAttr = func(ctx *val.ExecContext, obj, name val.Value) val.Value {
		tm := (*pyTime)(val.AsPointer(obj))
		switch name.AsString() {
		case "hour":
			return val.Int64Val(int64(tm.hour))
		case "minute":
			return val.Int64Val(int64(tm.minute))
		case "second":
			return val.Int64Val(int64(tm.second))
		case "microsecond":
			return val.Int64Val(int64(tm.microsecond))
		case "tzinfo":
			return tm.tzinfo
		case "fold":
			return val.Int64Val(int64(tm.fold))
		}
		return val.ObjectGetAttr(ctx, obj, name)
	}
	timeType.Dict.Set(val.InternString("hour"), dtGetterProp("hour", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyTime)(val.AsPointer(v)).hour))
	}))
	timeType.Dict.Set(val.InternString("minute"), dtGetterProp("minute", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyTime)(val.AsPointer(v)).minute))
	}))
	timeType.Dict.Set(val.InternString("second"), dtGetterProp("second", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyTime)(val.AsPointer(v)).second))
	}))
	timeType.Dict.Set(val.InternString("microsecond"), dtGetterProp("microsecond", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyTime)(val.AsPointer(v)).microsecond))
	}))
	timeType.Dict.Set(val.InternString("tzinfo"), dtGetterProp("tzinfo", func(v val.Value) val.Value {
		return (*pyTime)(val.AsPointer(v)).tzinfo
	}))
	timeType.Dict.Set(val.InternString("fold"), dtGetterProp("fold", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyTime)(val.AsPointer(v)).fold))
	}))

	timeType.Dict.Set(val.InternString("isoformat"), val.NewBuiltinFuncVal("isoformat", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		tm := (*pyTime)(val.AsPointer(args[0]))
		pa := posArgs(args, kwnames)
		timespec := "auto"
		if len(pa) > 1 {
			timespec = pa[1].AsString()
		}
		if v, ok := kwArg(args, kwnames, "timespec"); ok {
			timespec = v.AsString()
		}
		res := formatTimeISO(tm.hour, tm.minute, tm.second, tm.microsecond, timespec)
		if res == "" {
			ctx.Raise(val.NewException(val.ValueErrorType, "Unknown timespec value"))
			return val.NoneVal()
		}
		if !tm.tzinfo.IsNone() {
			off, offNone, ok := callTzOffsetTime(ctx, tm.tzinfo)
			if !ok {
				return val.NoneVal()
			}
			if !offNone {
				res += formatOffsetISO(off)
			}
		}
		return val.NewStringVal(res)
	}))

	timeType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		tm := (*pyTime)(val.AsPointer(args[0]))
		var parts []string
		switch {
		case tm.microsecond != 0:
			parts = []string{fmt.Sprintf("%d, %d, %d, %d", tm.hour, tm.minute, tm.second, tm.microsecond)}
		case tm.second != 0:
			parts = []string{fmt.Sprintf("%d, %d, %d", tm.hour, tm.minute, tm.second)}
		default:
			parts = []string{fmt.Sprintf("%d, %d", tm.hour, tm.minute)}
		}
		if !tm.tzinfo.IsNone() {
			parts = append(parts, "tzinfo="+val.PyRepr(ctx, tm.tzinfo))
		}
		if tm.fold != 0 {
			parts = append(parts, fmt.Sprintf("fold=%d", tm.fold))
		}
		name := dtReprTypeName(args[0].Type(), timeType, "datetime.time")
		return val.NewStringVal(name + "(" + strings.Join(parts, ", ") + ")")
	}))

	timeType.Dict.Set(val.InternString("__eq__"), val.NewBuiltinFuncVal("__eq__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		r, ni, ok := timeCompare(ctx, args[0], args[1], 0)
		if !ok {
			return val.NoneVal()
		}
		if ni {
			return val.NotImplementedVal()
		}
		return val.BoolVal(r)
	}))

	timeType.Dict.Set(val.InternString("__ne__"), val.NewBuiltinFuncVal("__ne__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		r, ni, ok := timeCompare(ctx, args[0], args[1], 1)
		if !ok {
			return val.NoneVal()
		}
		if ni {
			return val.NotImplementedVal()
		}
		return val.BoolVal(r)
	}))

	timeType.Dict.Set(val.InternString("__lt__"), val.NewBuiltinFuncVal("__lt__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		r, ni, ok := timeCompare(ctx, args[0], args[1], 2)
		if !ok {
			return val.NoneVal()
		}
		if ni {
			return val.NotImplementedVal()
		}
		return val.BoolVal(r)
	}))

	timeType.Dict.Set(val.InternString("__le__"), val.NewBuiltinFuncVal("__le__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		r, ni, ok := timeCompare(ctx, args[0], args[1], 3)
		if !ok {
			return val.NoneVal()
		}
		if ni {
			return val.NotImplementedVal()
		}
		return val.BoolVal(r)
	}))

	timeType.Dict.Set(val.InternString("__gt__"), val.NewBuiltinFuncVal("__gt__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		r, ni, ok := timeCompare(ctx, args[0], args[1], 4)
		if !ok {
			return val.NoneVal()
		}
		if ni {
			return val.NotImplementedVal()
		}
		return val.BoolVal(r)
	}))

	timeType.Dict.Set(val.InternString("__ge__"), val.NewBuiltinFuncVal("__ge__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		r, ni, ok := timeCompare(ctx, args[0], args[1], 5)
		if !ok {
			return val.NoneVal()
		}
		if ni {
			return val.NotImplementedVal()
		}
		return val.BoolVal(r)
	}))

	timeType.Dict.Set(val.InternString("__hash__"), val.NewBuiltinFuncVal("__hash__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		h, ok := timeHash(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		return val.Int64Val(h)
	}))

	timeType.Dict.Set(val.InternString("min"), newTimeVal(0, 0, 0, 0, val.NoneVal(), 0))
	timeType.Dict.Set(val.InternString("max"), newTimeVal(23, 59, 59, 999999, val.NoneVal(), 0))
	timeType.Dict.Set(val.InternString("resolution"), newTimeDeltaRaw(0, 0, 1))

	timeType.Dict.Set(val.InternString("replace"), val.NewBuiltinFuncVal("replace", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		tm := (*pyTime)(val.AsPointer(args[0]))
		h, m, s, us := tm.hour, tm.minute, tm.second, tm.microsecond
		tz := tm.tzinfo
		fold := tm.fold
		repl := func(name string, cur int) (int, bool) {
			if v, ok := kwArg(args, kwnames, name); ok {
				n, ok := dtIntArg(ctx, v, name)
				if !ok {
					return 0, false
				}
				return int(n), true
			}
			return cur, true
		}
		var ok bool
		if h, ok = repl("hour", h); !ok {
			return val.NoneVal()
		}
		if m, ok = repl("minute", m); !ok {
			return val.NoneVal()
		}
		if s, ok = repl("second", s); !ok {
			return val.NoneVal()
		}
		if us, ok = repl("microsecond", us); !ok {
			return val.NoneVal()
		}
		if v, ok := kwArg(args, kwnames, "tzinfo"); ok {
			tz = v
		}
		if v, ok := kwArg(args, kwnames, "fold"); ok {
			n, ok := dtIntArg(ctx, v, "fold")
			if !ok {
				return val.NoneVal()
			}
			fold = int(n)
		}
		if !checkTimeArgs(ctx, h, m, s, us, fold) {
			return val.NoneVal()
		}
		if !checkTzinfo(ctx, tz) {
			return val.NoneVal()
		}
		return allocTime(args[0].Type(), h, m, s, us, tz, fold)
	}))

	timeType.Dict.Set(val.InternString("__reduce__"), val.NewBuiltinFuncVal("__reduce__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		tm := (*pyTime)(val.AsPointer(args[0]))
		b := val.NewBytesVal([]byte{byte(tm.hour), byte(tm.minute), byte(tm.second),
			byte(tm.microsecond >> 16), byte(tm.microsecond >> 8), byte(tm.microsecond)})
		tp := args[0].Type()
		if tm.tzinfo.IsNone() {
			return val.NewTupleVal(val.TypeVal(tp), val.NewTupleVal(b))
		}
		return val.NewTupleVal(val.TypeVal(tp), val.NewTupleVal(b, tm.tzinfo))
	}))

	timeType.Dict.Set(val.InternString("__str__"), val.NewBuiltinFuncVal("__str__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		tm := (*pyTime)(val.AsPointer(args[0]))
		res := formatTimeISO(tm.hour, tm.minute, tm.second, tm.microsecond, "auto")
		if !tm.tzinfo.IsNone() {
			off, offNone, ok := callTzOffsetTime(ctx, tm.tzinfo)
			if !ok {
				return val.NoneVal()
			}
			if !offNone {
				res += formatOffsetISO(off)
			}
		}
		return val.NewStringVal(res)
	}))

	timeType.InvalidateVersion()
}

func parseDateTimeArgs(ctx *val.ExecContext, args, kwnames []val.Value) (y, mo, d, h, mi, s, us int, tz val.Value, fold int, ok bool) {
	tz = val.NoneVal()
	pa := posArgs(args, kwnames)
	if len(pa) > 0 && pa[0].IsBytes() && len(pa[0].AsBytes().Data) == 10 {
		b := pa[0].AsBytes().Data
		y = int(b[0])<<8 | int(b[1])
		mo, d = int(b[2]), int(b[3])
		h, mi, s = int(b[4]), int(b[5]), int(b[6])
		us = int(b[7])<<16 | int(b[8])<<8 | int(b[9])
		if len(pa) > 1 {
			tz = pa[1]
		}
		if len(pa) > 2 {
			n, ok := dtIntArg(ctx, pa[2], "fold")
			if !ok {
				return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
			}
			fold = int(n)
		}
		if !checkDateArgs(ctx, y, mo, d) {
			return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
		}
		if !checkTimeArgs(ctx, h, mi, s, us, fold) {
			return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
		}
		if !checkTzinfo(ctx, tz) {
			return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
		}
		return y, mo, d, h, mi, s, us, tz, fold, true
	}
	get := func(idx int, name string) (int, bool) {
		if idx < len(pa) {
			n, ok := dtIntArg(ctx, pa[idx], name)
			if !ok {
				return 0, false
			}
			return int(n), true
		}
		if v, ok := kwArg(args, kwnames, name); ok {
			n, ok := dtIntArg(ctx, v, name)
			if !ok {
				return 0, false
			}
			return int(n), true
		}
		return 0, true
	}
	if y, ok = get(0, "year"); !ok {
		return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
	}
	if mo, ok = get(1, "month"); !ok {
		return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
	}
	if d, ok = get(2, "day"); !ok {
		return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
	}
	if h, ok = get(3, "hour"); !ok {
		return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
	}
	if mi, ok = get(4, "minute"); !ok {
		return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
	}
	if s, ok = get(5, "second"); !ok {
		return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
	}
	if us, ok = get(6, "microsecond"); !ok {
		return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
	}
	if len(pa) > 7 {
		tz = pa[7]
	}
	if v, ok := kwArg(args, kwnames, "tzinfo"); ok {
		tz = v
	}
	if v, ok := kwArg(args, kwnames, "fold"); ok {
		n, ok := dtIntArg(ctx, v, "fold")
		if !ok {
			return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
		}
		fold = int(n)
	}
	if !checkDateArgs(ctx, y, mo, d) {
		return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
	}
	if !checkTimeArgs(ctx, h, mi, s, us, fold) {
		return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
	}
	if !checkTzinfo(ctx, tz) {
		return 0, 0, 0, 0, 0, 0, 0, tz, 0, false
	}
	return y, mo, d, h, mi, s, us, tz, fold, true
}

func initDateTimeType() {
	datetimeType = val.MustNewType("datetime", []*val.PyType{dateType}, nil)
	datetimeType.Basicsize = 48
	datetimeType.Flags |= val.FlagForbidDynamicAttrs
	datetimeType.Dict.Set(val.InternString("__module__"), val.InternString("datetime"))
	datetimeType.InstanceAlloc = func(cls *val.PyType) val.Value {
		return allocDateTime(cls, 0, 0, 0, 0, 0, 0, 0, val.NoneVal(), 0)
	}
	datetimeType.Dict.Set(val.DunderNew, val.NewBuiltinFuncVal("datetime.__new__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			ctx.Raise(val.NewException(val.TypeErrorType, "datetime.__new__(X): X is not a type object"))
			return val.NoneVal()
		}
		cls := args[0].AsType()
		if cls != datetimeType && !val.IsSubclass(cls, datetimeType) {
			ctx.Raise(val.NewException(val.TypeErrorType, cls.Name+" is not a subtype of datetime"))
			return val.NoneVal()
		}
		y, mo, d, h, mi, s, us, tz, fold, ok := parseDateTimeArgs(ctx, args[1:], kwnames)
		if !ok {
			return val.NoneVal()
		}
		return allocDateTime(cls, y, mo, d, h, mi, s, us, tz, fold)
	}))

	datetimeType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if callable.IsType() {
			y, mo, d, h, mi, s, us, tz, fold, ok := parseDateTimeArgs(ctx, args, kwnames)
			if !ok {
				return val.NoneVal()
			}
			return allocDateTime(callable.AsType(), y, mo, d, h, mi, s, us, tz, fold)
		}
		ctx.Raise(val.NewException(val.TypeErrorType, "datetime objects are not callable"))
		return val.NoneVal()
	}

	datetimeType.Slots.TpGetAttr = func(ctx *val.ExecContext, obj, name val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(obj))
		switch name.AsString() {
		case "year":
			return val.Int64Val(int64(dt.year))
		case "month":
			return val.Int64Val(int64(dt.month))
		case "day":
			return val.Int64Val(int64(dt.day))
		case "hour":
			return val.Int64Val(int64(dt.hour))
		case "minute":
			return val.Int64Val(int64(dt.minute))
		case "second":
			return val.Int64Val(int64(dt.second))
		case "microsecond":
			return val.Int64Val(int64(dt.microsecond))
		case "tzinfo":
			return dt.tzinfo
		case "fold":
			return val.Int64Val(int64(dt.fold))
		}
		return val.ObjectGetAttr(ctx, obj, name)
	}
	datetimeType.Dict.Set(val.InternString("year"), dtGetterProp("year", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyDateTime)(val.AsPointer(v)).year))
	}))
	datetimeType.Dict.Set(val.InternString("month"), dtGetterProp("month", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyDateTime)(val.AsPointer(v)).month))
	}))
	datetimeType.Dict.Set(val.InternString("day"), dtGetterProp("day", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyDateTime)(val.AsPointer(v)).day))
	}))
	datetimeType.Dict.Set(val.InternString("hour"), dtGetterProp("hour", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyDateTime)(val.AsPointer(v)).hour))
	}))
	datetimeType.Dict.Set(val.InternString("minute"), dtGetterProp("minute", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyDateTime)(val.AsPointer(v)).minute))
	}))
	datetimeType.Dict.Set(val.InternString("second"), dtGetterProp("second", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyDateTime)(val.AsPointer(v)).second))
	}))
	datetimeType.Dict.Set(val.InternString("microsecond"), dtGetterProp("microsecond", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyDateTime)(val.AsPointer(v)).microsecond))
	}))
	datetimeType.Dict.Set(val.InternString("tzinfo"), dtGetterProp("tzinfo", func(v val.Value) val.Value {
		return (*pyDateTime)(val.AsPointer(v)).tzinfo
	}))
	datetimeType.Dict.Set(val.InternString("fold"), dtGetterProp("fold", func(v val.Value) val.Value {
		return val.Int64Val(int64((*pyDateTime)(val.AsPointer(v)).fold))
	}))

	datetimeType.Dict.Set(val.InternString("now"), val.NewBuiltinFuncVal("now", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		tz := val.NoneVal()
		pa := posArgs(args, kwnames)
		if len(pa) > 0 {
			if pa[0].IsType() && len(pa) > 1 {
				tz = pa[1]
			} else if !pa[0].IsType() {
				tz = pa[0]
			}
		} else if v, ok := kwArg(args, kwnames, "tz"); ok {
			tz = v
		}
		if !tz.IsNone() && !checkTzinfo(ctx, tz) {
			return val.NoneVal()
		}
		now := time.Now().UTC()
		utcUS := now.Unix()*1000000 + int64(now.Nanosecond())/1000
		if tz.IsNone() {
			loc := now.In(time.Local)
			return newDateTimeVal(loc.Year(), int(loc.Month()), loc.Day(), loc.Hour(), loc.Minute(), loc.Second(), loc.Nanosecond()/1000, val.NoneVal(), 0)
		}
		uy, umo, ud, uh, umi, us, uus := wallMicrosToFields(utcUS)
		tmp := newDateTimeVal(uy, umo, ud, uh, umi, us, uus, tz, 0)
		m := val.GetAttrCtx(ctx, tz, val.InternString("fromutc"))
		if ctx.HasException() {
			return val.NoneVal()
		}
		return ctx.Invoke1(m, tmp)
	}))

	datetimeType.Dict.Set(val.InternString("utcnow"), val.NewBuiltinFuncVal("utcnow", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		now := time.Now().UTC()
		return newDateTimeVal(now.Year(), int(now.Month()), now.Day(), now.Hour(), now.Minute(), now.Second(), now.Nanosecond()/1000, val.NoneVal(), 0)
	}))

	datetimeType.Dict.Set(val.InternString("fromtimestamp"), val.NewBuiltinFuncVal("fromtimestamp", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		var ts float64
		pa := posArgs(args, kwnames)
		tsArgIdx := 0
		if len(pa) > 0 && pa[0].IsType() {
			tsArgIdx = 1
		}
		if len(pa) > tsArgIdx {
			tv2 := pa[tsArgIdx]
			switch {
			case tv2.IsInt64():
				ts = float64(tv2.AsInt64())
			case tv2.IsFloat64():
				ts = float64(tv2.AsFloat64())
			case !tv2.IsNone():
				n, ok := intOf(ctx, tv2)
				if !ok {
					ctx.Raise(val.NewException(val.TypeErrorType, "fromtimestamp() argument must be a number"))
					return val.NoneVal()
				}
				ts = float64(n)
			}
		}
		tz := val.NoneVal()
		if len(pa) > tsArgIdx+1 {
			tz = pa[tsArgIdx+1]
		} else if v, ok := kwArg(args, kwnames, "tz"); ok {
			tz = v
		}
		if !tz.IsNone() && !checkTzinfo(ctx, tz) {
			return val.NoneVal()
		}
		sec := int64(ts)
		frac := ts - float64(sec)
		if frac < 0 {
			frac++
			sec--
		}
		utcUS := sec*1000000 + int64(frac*1e6)
		if tz.IsNone() {
			t := time.Unix(sec, int64(frac*1e9)).In(time.Local)
			return newDateTimeVal(t.Year(), int(t.Month()), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond()/1000, val.NoneVal(), 0)
		}
		uy, umo, ud, uh, umi, us, uus := wallMicrosToFields(utcUS)
		tmp := newDateTimeVal(uy, umo, ud, uh, umi, us, uus, tz, 0)
		m := val.GetAttrCtx(ctx, tz, val.InternString("fromutc"))
		if ctx.HasException() {
			return val.NoneVal()
		}
		return ctx.Invoke1(m, tmp)
	}))

	datetimeType.Dict.Set(val.InternString("fromisoformat"), val.NewBuiltinFuncVal("fromisoformat", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		s := ""
		pa := posArgs(args, kwnames)
		if len(pa) == 1 {
			if !pa[0].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "fromisoformat() argument must be str"))
				return val.NoneVal()
			}
			s = pa[0].AsString()
		} else if len(pa) > 1 {
			if !pa[1].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "fromisoformat() argument must be str"))
				return val.NoneVal()
			}
			s = pa[1].AsString()
		}
		if dt, ok := fastParseIsoStandard(ctx, s); ok {
			return dt
		}
		if ctx.HasException() {
			return val.NoneVal()
		}
		y, mo, d, h, mi, sec, us, tzPresent, tzOffU, tzUsecU, tzNeg, ok := parseDateTimeIsoFields(s)
		if !ok {
			ctx.Raise(val.NewException(val.ValueErrorType, "Invalid isoformat string: '"+s+"'"))
			return val.NoneVal()
		}
		tzOff, tzUsec := tzOffU, tzUsecU
		if tzNeg {
			tzOff, tzUsec = -tzOff, -tzUsec
		}
		if tzPresent {
			if !checkTimeArgs(ctx, int(tzOffU/3600), int((tzOffU%3600)/60), int(tzOffU%60), int(tzUsecU), 0) {
				return val.NoneVal()
			}
		}
		if h == 24 {
			if mi != 0 || sec != 0 || us != 0 {
				ctx.Raise(val.NewException(val.ValueErrorType, "minute, second, and microsecond must be 0 when hour is 24"))
				return val.NoneVal()
			}
			h = 0
			d++
			if d > isoDaysInMonth(y, mo) {
				d = 1
				mo++
				if mo > 12 {
					mo = 1
					y++
				}
			}
		}
		if !checkDateArgs(ctx, y, mo, d) {
			return val.NoneVal()
		}
		if !checkTimeArgs(ctx, h, mi, sec, us, 0) {
			return val.NoneVal()
		}
		tz := val.NoneVal()
		if tzPresent {
			tz = newTimezoneFromOffset(tzOff, tzUsec, "", false)
		}
		return newDateTimeVal(y, mo, d, h, mi, sec, us, tz, 0)
	}))

	datetimeType.Dict.Set(val.InternString("combine"), val.NewBuiltinFuncVal("combine", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "combine() requires date and time arguments"))
			return val.NoneVal()
		}
		dVal := pa[0]
		tVal := pa[1]
		if pa[0].IsType() && len(pa) >= 3 {
			dVal = pa[1]
			tVal = pa[2]
		}
		var y, m, day, h, min, sec, us, fold int
		var tz val.Value
		if val.IsSubclass(dVal.Type(), dateType) {
			d := (*pyDate)(val.AsPointer(dVal))
			y, m, day = d.year, d.month, d.day
		} else {
			ctx.Raise(val.NewException(val.TypeErrorType, "combine() argument 'date' must be datetime.date, not "+typeNameOf(dVal)))
			return val.NoneVal()
		}
		if val.IsSubclass(tVal.Type(), timeType) {
			tm := (*pyTime)(val.AsPointer(tVal))
			h, min, sec, us = tm.hour, tm.minute, tm.second, tm.microsecond
			tz = tm.tzinfo
			fold = tm.fold
		} else {
			ctx.Raise(val.NewException(val.TypeErrorType, "combine() argument 'time' must be datetime.time, not "+typeNameOf(tVal)))
			return val.NoneVal()
		}
		if len(pa) > 3 {
			tz = pa[3]
		} else if v, ok := kwArg(args, kwnames, "tzinfo"); ok {
			tz = v
		}
		if !checkTzinfo(ctx, tz) {
			return val.NoneVal()
		}
		return newDateTimeVal(y, m, day, h, min, sec, us, tz, fold)
	}))

	datetimeType.Dict.Set(val.InternString("date"), val.NewBuiltinFuncVal("date", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		return newDateVal(dt.year, dt.month, dt.day)
	}))

	datetimeType.Dict.Set(val.InternString("time"), val.NewBuiltinFuncVal("time", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		return newTimeVal(dt.hour, dt.minute, dt.second, dt.microsecond, val.NoneVal(), dt.fold)
	}))

	datetimeType.Dict.Set(val.InternString("timetz"), val.NewBuiltinFuncVal("timetz", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		return newTimeVal(dt.hour, dt.minute, dt.second, dt.microsecond, dt.tzinfo, dt.fold)
	}))

	datetimeType.Dict.Set(val.InternString("isoformat"), val.NewBuiltinFuncVal("isoformat", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		pa := posArgs(args, kwnames)
		sep := "T"
		timespec := "auto"
		if len(pa) > 1 && pa[1].IsAnyString() {
			sep = pa[1].AsString()
		}
		if len(pa) > 2 && pa[2].IsAnyString() {
			timespec = pa[2].AsString()
		}
		if v, ok := kwArg(args, kwnames, "sep"); ok {
			if !v.IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "sep must be a string"))
				return val.NoneVal()
			}
			sep = v.AsString()
		}
		if v, ok := kwArg(args, kwnames, "timespec"); ok {
			if !v.IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "timespec must be a string"))
				return val.NoneVal()
			}
			timespec = v.AsString()
		}
		tpart := formatTimeISO(dt.hour, dt.minute, dt.second, dt.microsecond, timespec)
		if tpart == "" {
			ctx.Raise(val.NewException(val.ValueErrorType, "Unknown timespec value"))
			return val.NoneVal()
		}
		res := fmt.Sprintf("%04d-%02d-%02d%s%s", dt.year, dt.month, dt.day, sep, tpart)
		if !dt.tzinfo.IsNone() {
			off, offNone, ok := callTzOffset(ctx, dt.tzinfo, args[0])
			if !ok {
				return val.NoneVal()
			}
			if !offNone {
				res += formatOffsetISO(off)
			}
		}
		return val.NewStringVal(res)
	}))

	datetimeType.Dict.Set(val.InternString("ctime"), val.NewBuiltinFuncVal("ctime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		d := (*pyDateTime)(val.AsPointer(args[0]))
		t := time.Date(d.year, time.Month(d.month), d.day, d.hour, d.minute, d.second, 0, time.UTC)
		return val.NewStringVal(t.Format("Mon Jan _2 15:04:05 2006"))
	}))

	datetimeType.Dict.Set(val.InternString("strftime"), val.NewBuiltinFuncVal("strftime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "strftime() requires a format string"))
			return val.NoneVal()
		}
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		t := time.Date(dt.year, time.Month(dt.month), dt.day, dt.hour, dt.minute, dt.second, dt.microsecond*1000, time.UTC)
		var fctx strftimeCtx
		if !dt.tzinfo.IsNone() {
			off, offNone, ok := callTzOffset(ctx, dt.tzinfo, args[0])
			if !ok {
				return val.NoneVal()
			}
			if !offNone {
				name, _, ok := callTzName(ctx, dt.tzinfo, args[0])
				if !ok {
					return val.NoneVal()
				}
				wallUS := wallFieldsMicros(dt.year, dt.month, dt.day, dt.hour, dt.minute, dt.second, dt.microsecond)
				fctx = strftimeCtx{offUs: off, hasOff: true, tzname: name, instant: wallUS - off, hasInst: true}
			}
		}
		if !fctx.hasInst {
			wallUS := wallFieldsMicros(dt.year, dt.month, dt.day, dt.hour, dt.minute, dt.second, dt.microsecond)
			off, _, _ := localOffsetForWall(wallUS, dt.fold)
			fctx.instant = wallUS - off
			fctx.hasInst = true
		}
		return val.NewStringVal(pythonStrftime(t, dt.microsecond, fctx, args[1].AsString()))
	}))

	timeType.Dict.Set(val.InternString("strftime"), val.NewBuiltinFuncVal("strftime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "strftime() requires a format string"))
			return val.NoneVal()
		}
		tm := (*pyTime)(val.AsPointer(args[0]))
		t := time.Date(1900, time.January, 1, tm.hour, tm.minute, tm.second, tm.microsecond*1000, time.UTC)
		var fctx strftimeCtx
		if !tm.tzinfo.IsNone() {
			off, offNone, ok := callTzOffsetTime(ctx, tm.tzinfo)
			if !ok {
				return val.NoneVal()
			}
			if !offNone {
				name, _, ok := callTzName(ctx, tm.tzinfo, val.NoneVal())
				if !ok {
					return val.NoneVal()
				}
				wallUS := wallFieldsMicros(1900, 1, 1, tm.hour, tm.minute, tm.second, tm.microsecond)
				fctx = strftimeCtx{offUs: off, hasOff: true, tzname: name, instant: wallUS - off, hasInst: true}
			}
		}
		if !fctx.hasInst {
			wallUS := wallFieldsMicros(1900, 1, 1, tm.hour, tm.minute, tm.second, tm.microsecond)
			off, _, _ := localOffsetForWall(wallUS, tm.fold)
			fctx.instant = wallUS - off
			fctx.hasInst = true
		}
		return val.NewStringVal(pythonStrftime(t, tm.microsecond, fctx, args[1].AsString()))
	}))

	datetimeType.Dict.Set(val.InternString("isocalendar"), val.NewBuiltinFuncVal("isocalendar", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		iy, iw, id := isoCalendar(dt.year, dt.month, dt.day)
		return newIsoCalendarDate(iy, iw, id)
	}))

	datetimeType.Dict.Set(val.InternString("fromordinal"), val.NewBuiltinFuncVal("fromordinal", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		idx := 0
		if len(pa) > 0 && pa[0].IsType() {
			idx = 1
		}
		if len(pa)-idx < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "fromordinal() takes exactly 1 argument"))
			return val.NoneVal()
		}
		n, ok := intOf(ctx, pa[idx])
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "'"+typeNameOf(pa[idx])+"' object cannot be interpreted as an integer"))
			return val.NoneVal()
		}
		if n < 1 || n > 3652059 {
			ctx.Raise(val.NewException(val.ValueErrorType, "ordinal must be in range [1, 3652059]"))
			return val.NoneVal()
		}
		y, m, d := ordinalToYmd(n)
		return newDateTimeVal(y, m, d, 0, 0, 0, 0, val.NoneVal(), 0)
	}))

	datetimeType.Dict.Set(val.InternString("toordinal"), val.NewBuiltinFuncVal("toordinal", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		return val.Int64Val(ymdToOrdinal(dt.year, dt.month, dt.day))
	}))

	datetimeType.Dict.Set(val.InternString("min"), newDateTimeVal(1, 1, 1, 0, 0, 0, 0, val.NoneVal(), 0))
	datetimeType.Dict.Set(val.InternString("max"), newDateTimeVal(9999, 12, 31, 23, 59, 59, 999999, val.NoneVal(), 0))
	datetimeType.Dict.Set(val.InternString("resolution"), newTimeDeltaVal(0, 0, 1))

	datetimeType.Dict.Set(val.InternString("strptime"), val.NewBuiltinFuncVal("strptime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		idx := 0
		if len(pa) > 0 && pa[0].IsType() {
			idx = 1
		}
		var dateStr, format string
		if len(pa)-idx > 0 {
			if !pa[idx].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "strptime() argument 1 must be str, not "+typeNameOf(pa[idx])))
				return val.NoneVal()
			}
			dateStr = pa[idx].AsString()
		}
		if len(pa)-idx > 1 {
			if !pa[idx+1].IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "strptime() argument 2 must be str, not "+typeNameOf(pa[idx+1])))
				return val.NoneVal()
			}
			format = pa[idx+1].AsString()
		} else {
			format = "%a %b %d %H:%M:%S %Y"
		}
		if v, ok := kwArg(args, kwnames, "format"); ok {
			if !v.IsAnyString() {
				ctx.Raise(val.NewException(val.TypeErrorType, "strptime() argument 2 must be str, not "+typeNameOf(v)))
				return val.NoneVal()
			}
			format = v.AsString()
		}
		f, err := parseStrptimeFields(dateStr, format)
		if err != nil {
			ctx.Raise(val.NewException(val.ValueErrorType, err.Error()))
			return val.NoneVal()
		}
		y, mo, d, err := resolveStrptimeFields(f)
		if err != nil {
			ctx.Raise(val.NewException(val.ValueErrorType, err.Error()))
			return val.NoneVal()
		}
		if !checkDateArgs(ctx, y, mo, d) {
			return val.NoneVal()
		}
		if !checkTimeArgs(ctx, f.hour, f.minute, f.second, f.microsecond, 0) {
			return val.NoneVal()
		}
		tz := val.NoneVal()
		if f.gmtoff != nil {
			off := *f.gmtoff
			if !checkTimezoneOffsetUs(ctx, off*1000000+f.gmtoffUs, format) {
				return val.NoneVal()
			}
			var name string
			if f.hasTzname {
				name = f.tzname
			}
			if f.hasTzname {
				tz = newTimezoneFromOffset(off, f.gmtoffUs, name, true)
			} else {
				tz = newTimezoneFromOffset(off, f.gmtoffUs, "", false)
			}
		}
		return newDateTimeVal(y, mo, d, f.hour, f.minute, f.second, f.microsecond, tz, 0)
	}))

	datetimeType.Dict.Set(val.InternString("timetuple"), val.NewBuiltinFuncVal("timetuple", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		t := time.Date(dt.year, time.Month(dt.month), dt.day, 0, 0, 0, 0, time.UTC)
		w := (int(t.Weekday()) + 6) % 7
		yday := t.YearDay()
		return newStructTimeVal([]int64{
			int64(dt.year), int64(dt.month), int64(dt.day),
			int64(dt.hour), int64(dt.minute), int64(dt.second),
			int64(w), int64(yday), -1,
		}, val.NoneVal(), val.NoneVal(), true)
	}))

	datetimeType.Dict.Set(val.InternString("utctimetuple"), val.NewBuiltinFuncVal("utctimetuple", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		y, mo, d, h, mi, s := dt.year, dt.month, dt.day, dt.hour, dt.minute, dt.second
		if !dt.tzinfo.IsNone() {
			off, offNone, ok := callTzOffset(ctx, dt.tzinfo, args[0])
			if !ok {
				return val.NoneVal()
			}
			if !offNone {
				wallUS := wallFieldsMicros(y, mo, d, h, mi, s, dt.microsecond)
				utcUS := wallUS - off
				y, mo, d, h, mi, s, _ = wallMicrosToFields(utcUS)
			}
		}
		t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
		w := (int(t.Weekday()) + 6) % 7
		yday := t.YearDay()
		return newStructTimeVal([]int64{
			int64(y), int64(mo), int64(d),
			int64(h), int64(mi), int64(s),
			int64(w), int64(yday), 0,
		}, val.NoneVal(), val.NoneVal(), true)
	}))

	datetimeType.Dict.Set(val.InternString("timestamp"), val.NewBuiltinFuncVal("timestamp", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		wallUS := wallFieldsMicros(dt.year, dt.month, dt.day, dt.hour, dt.minute, dt.second, dt.microsecond)
		var tsUS int64
		if dt.tzinfo.IsNone() {
			// Naive: interpreted in the local timezone.
			off, _, _ := localOffsetForWall(wallUS, dt.fold)
			tsUS = wallUS - off
		} else {
			off, offNone, ok := callTzOffset(ctx, dt.tzinfo, args[0])
			if !ok {
				return val.NoneVal()
			}
			if offNone {
				off2, _, _ := localOffsetForWall(wallUS, dt.fold)
				tsUS = wallUS - off2
			} else {
				tsUS = wallUS - off
			}
		}
		return val.Float64Val(float64(tsUS) / 1e6)
	}))

	datetimeType.Dict.Set(val.InternString("weekday"), val.NewBuiltinFuncVal("weekday", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		t := time.Date(dt.year, time.Month(dt.month), dt.day, 0, 0, 0, 0, time.UTC)
		w := (int(t.Weekday()) + 6) % 7
		return val.Int64Val(int64(w))
	}))

	datetimeType.Dict.Set(val.InternString("isoweekday"), val.NewBuiltinFuncVal("isoweekday", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		t := time.Date(dt.year, time.Month(dt.month), dt.day, 0, 0, 0, 0, time.UTC)
		w := (int(t.Weekday())+6)%7 + 1
		return val.Int64Val(int64(w))
	}))

	datetimeType.Dict.Set(val.InternString("replace"), val.NewBuiltinFuncVal("replace", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		y, m, d := dt.year, dt.month, dt.day
		h, min, s, us := dt.hour, dt.minute, dt.second, dt.microsecond
		tz := dt.tzinfo
		fold := dt.fold
		repl := func(name string, cur int) (int, bool) {
			if v, ok := kwArg(args, kwnames, name); ok {
				n, ok := dtIntArg(ctx, v, name)
				if !ok {
					return 0, false
				}
				return int(n), true
			}
			return cur, true
		}
		var ok bool
		if y, ok = repl("year", y); !ok {
			return val.NoneVal()
		}
		if m, ok = repl("month", m); !ok {
			return val.NoneVal()
		}
		if d, ok = repl("day", d); !ok {
			return val.NoneVal()
		}
		if h, ok = repl("hour", h); !ok {
			return val.NoneVal()
		}
		if min, ok = repl("minute", min); !ok {
			return val.NoneVal()
		}
		if s, ok = repl("second", s); !ok {
			return val.NoneVal()
		}
		if us, ok = repl("microsecond", us); !ok {
			return val.NoneVal()
		}
		if v, ok := kwArg(args, kwnames, "tzinfo"); ok {
			tz = v
		}
		if v, ok := kwArg(args, kwnames, "fold"); ok {
			n, ok := dtIntArg(ctx, v, "fold")
			if !ok {
				return val.NoneVal()
			}
			fold = int(n)
		}
		if !checkDateArgs(ctx, y, m, d) {
			return val.NoneVal()
		}
		if !checkTimeArgs(ctx, h, min, s, us, fold) {
			return val.NoneVal()
		}
		if !checkTzinfo(ctx, tz) {
			return val.NoneVal()
		}
		return allocDateTime(args[0].Type(), y, m, d, h, min, s, us, tz, fold)
	}))

	datetimeType.Slots.NbAdd = func(ctx *val.ExecContext, a, b val.Value) val.Value {
		if val.IsSubclass(a.Type(), datetimeType) && val.IsSubclass(b.Type(), timedeltaType) {
			dt := (*pyDateTime)(val.AsPointer(a))
			td := (*pyTimeDelta)(val.AsPointer(b))
			t := time.Date(dt.year, time.Month(dt.month), dt.day, dt.hour, dt.minute, dt.second, dt.microsecond*1000, time.UTC)
			dur := time.Duration(td.days)*24*time.Hour + time.Duration(td.seconds)*time.Second + time.Duration(td.microseconds)*time.Microsecond
			t = t.Add(dur)
			return allocDateTime(a.Type(), t.Year(), int(t.Month()), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond()/1000, dt.tzinfo, dt.fold)
		}
		return val.NotImplementedVal()
	}

	datetimeType.Slots.NbSub = func(ctx *val.ExecContext, a, b val.Value) val.Value {
		if val.IsSubclass(a.Type(), datetimeType) && val.IsSubclass(b.Type(), timedeltaType) {
			dt := (*pyDateTime)(val.AsPointer(a))
			td := (*pyTimeDelta)(val.AsPointer(b))
			t := time.Date(dt.year, time.Month(dt.month), dt.day, dt.hour, dt.minute, dt.second, dt.microsecond*1000, time.UTC)
			dur := time.Duration(td.days)*24*time.Hour + time.Duration(td.seconds)*time.Second + time.Duration(td.microseconds)*time.Microsecond
			t = t.Add(-dur)
			return allocDateTime(a.Type(), t.Year(), int(t.Month()), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond()/1000, dt.tzinfo, dt.fold)
		}
		if isDateTimeValue(a) && isDateTimeValue(b) {
			ay, amo, ad, ah, ami, as_, aus, _, atz, ok := dtLikeFields(ctx, a)
			if !ok {
				return val.NoneVal()
			}
			by, bmo, bd, bh, bmi, bs, bus, _, btz, ok := dtLikeFields(ctx, b)
			if !ok {
				return val.NoneVal()
			}
			au := wallFieldsMicros(ay, amo, ad, ah, ami, as_, aus)
			bu := wallFieldsMicros(by, bmo, bd, bh, bmi, bs, bus)
			if !tzIdentical(atz, btz) {
				aoff, anone, ok := callTzOffset(ctx, atz, a)
				if !ok {
					return val.NoneVal()
				}
				boff, bnone, ok := callTzOffset(ctx, btz, b)
				if !ok {
					return val.NoneVal()
				}
				if anone != bnone {
					ctx.Raise(val.NewException(val.TypeErrorType, "can't subtract offset-naive and offset-aware datetimes"))
					return val.NoneVal()
				}
				if !anone && !bnone && aoff == boff {
					// Same offsets: plain wall difference.
				} else if !anone && !bnone {
					au -= aoff
					bu -= boff
				}
			}
			dus := au - bu
			return newTimeDeltaVal(0, 0, dus)
		}
		return val.NotImplementedVal()
	}

	datetimeType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		parts := []string{fmt.Sprintf("%d, %d, %d, %d, %d", dt.year, dt.month, dt.day, dt.hour, dt.minute)}
		if dt.second != 0 || dt.microsecond != 0 {
			parts = append(parts, strconv.Itoa(dt.second))
		}
		if dt.microsecond != 0 {
			parts = append(parts, strconv.Itoa(dt.microsecond))
		}
		if !dt.tzinfo.IsNone() {
			parts = append(parts, "tzinfo="+val.PyRepr(ctx, dt.tzinfo))
		}
		if dt.fold != 0 {
			parts = append(parts, fmt.Sprintf("fold=%d", dt.fold))
		}
		name := dtReprTypeName(args[0].Type(), datetimeType, "datetime.datetime")
		return val.NewStringVal(name + "(" + strings.Join(parts, ", ") + ")")
	}))

	datetimeType.Dict.Set(val.InternString("__reduce__"), val.NewBuiltinFuncVal("__reduce__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		b := val.NewBytesVal([]byte{
			byte(dt.year >> 8), byte(dt.year & 0xFF), byte(dt.month), byte(dt.day),
			byte(dt.hour), byte(dt.minute), byte(dt.second),
			byte(dt.microsecond >> 16), byte((dt.microsecond >> 8) & 0xFF), byte(dt.microsecond & 0xFF),
		})
		tp := args[0].Type()
		if dt.tzinfo.IsNone() {
			return val.NewTupleVal(val.TypeVal(tp), val.NewTupleVal(b))
		}
		return val.NewTupleVal(val.TypeVal(tp), val.NewTupleVal(b, dt.tzinfo))
	}))

	datetimeType.Dict.Set(val.InternString("__str__"), val.NewBuiltinFuncVal("__str__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		dt := (*pyDateTime)(val.AsPointer(args[0]))
		res := fmt.Sprintf("%04d-%02d-%02d %02d:%02d:%02d", dt.year, dt.month, dt.day, dt.hour, dt.minute, dt.second)
		if dt.microsecond != 0 {
			res += fmt.Sprintf(".%06d", dt.microsecond)
		}
		if !dt.tzinfo.IsNone() {
			off, offNone, ok := callTzOffset(ctx, dt.tzinfo, args[0])
			if !ok {
				return val.NoneVal()
			}
			if !offNone {
				res += formatOffsetISO(off)
			}
		}
		return val.NewStringVal(res)
	}))

	datetimeType.Dict.Set(val.InternString("__eq__"), val.NewBuiltinFuncVal("__eq__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		r, ni, ok := datetimeCompare(ctx, args[0], args[1], 0)
		if !ok {
			return val.NoneVal()
		}
		if ni {
			return val.NotImplementedVal()
		}
		return val.BoolVal(r)
	}))

	datetimeType.Dict.Set(val.InternString("__ne__"), val.NewBuiltinFuncVal("__ne__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		r, ni, ok := datetimeCompare(ctx, args[0], args[1], 1)
		if !ok {
			return val.NoneVal()
		}
		if ni {
			return val.NotImplementedVal()
		}
		return val.BoolVal(r)
	}))

	datetimeType.Dict.Set(val.InternString("__lt__"), val.NewBuiltinFuncVal("__lt__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		r, ni, ok := datetimeCompare(ctx, args[0], args[1], 2)
		if !ok {
			return val.NoneVal()
		}
		if ni {
			return val.NotImplementedVal()
		}
		return val.BoolVal(r)
	}))

	datetimeType.Dict.Set(val.InternString("__le__"), val.NewBuiltinFuncVal("__le__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		r, ni, ok := datetimeCompare(ctx, args[0], args[1], 3)
		if !ok {
			return val.NoneVal()
		}
		if ni {
			return val.NotImplementedVal()
		}
		return val.BoolVal(r)
	}))

	datetimeType.Dict.Set(val.InternString("__gt__"), val.NewBuiltinFuncVal("__gt__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		r, ni, ok := datetimeCompare(ctx, args[0], args[1], 4)
		if !ok {
			return val.NoneVal()
		}
		if ni {
			return val.NotImplementedVal()
		}
		return val.BoolVal(r)
	}))

	datetimeType.Dict.Set(val.InternString("__ge__"), val.NewBuiltinFuncVal("__ge__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		r, ni, ok := datetimeCompare(ctx, args[0], args[1], 5)
		if !ok {
			return val.NoneVal()
		}
		if ni {
			return val.NotImplementedVal()
		}
		return val.BoolVal(r)
	}))

	datetimeType.Dict.Set(val.InternString("__hash__"), val.NewBuiltinFuncVal("__hash__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		h, ok := datetimeHash(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		return val.Int64Val(h)
	}))

	datetimeType.Dict.Set(val.InternString("__radd__"), val.NewBuiltinFuncVal("__radd__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return datetimeType.Slots.NbAdd(ctx, args[0], args[1])
	}))

	initDateTimeExtraMethods()

	datetimeType.InvalidateVersion()
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// isoParseDigits parses exactly count ASCII digits at pos.
func isoParseDigits(s string, pos, count int, v *int) bool {
	if pos+count > len(s) {
		return false
	}
	n := 0
	for i := range count {
		c := s[pos+i]
		if c < '0' || c > '9' {
			return false
		}
		n = n*10 + int(c-'0')
	}
	*v = n
	return true
}

// isoSepPos locates the date/time separator (mirrors CPython's
// _find_isoformat_datetime_separator). Returns -1 when indeterminate.
func isoSepPos(s string) int {
	n := len(s)
	if n < 7 {
		return -1
	}
	if n == 7 {
		return 7
	}
	if s[4] == '-' {
		if s[5] == 'W' {
			if n < 8 {
				return -1
			}
			if n > 8 && s[8] == '-' {
				if n == 9 {
					return -1
				}
				if n > 10 && isDigit(s[10]) {
					return 8
				}
				return 10
			}
			return 8
		}
		return 10
	}
	if s[4] == 'W' {
		i := 7
		for i < n && isDigit(s[i]) {
			i++
		}
		if i < 9 {
			return i
		}
		if i%2 == 0 {
			return 7
		}
		return 8
	}
	return 8
}

// isoParseDate parses the date half [0, length). Port of CPython's
// parse_isoformat_date (no range checks; construction validates).
func isoParseDate(s string, length int, y, m, d *int) bool {
	if length < 4 {
		return false
	}
	if !isoParseDigits(s, 0, 4, y) {
		return false
	}
	pos := 4
	usesSep := false
	if pos < length && s[pos] == '-' {
		usesSep = true
		pos++
	}
	if pos < length && s[pos] == 'W' {
		pos++
		week, day := 0, 0
		if !isoParseDigits(s, pos, 2, &week) {
			return false
		}
		pos += 2
		if pos < length {
			if usesSep {
				if pos >= length || s[pos] != '-' {
					return false
				}
				pos++
			}
			if !isoParseDigits(s, pos, 1, &day) {
				return false
			}
			pos++
		} else {
			day = 1
		}
		if pos != length {
			return false
		}
		if !isoWeekValid(*y, week, day) {
			return false
		}
		yy, mm, dd := isoWeekToYmd(*y, week, day)
		*y, *m, *d = yy, mm, dd
		return true
	}
	if !isoParseDigits(s, pos, 2, m) {
		return false
	}
	pos += 2
	if usesSep {
		if pos >= length || s[pos] != '-' {
			return false
		}
		pos++
	}
	if !isoParseDigits(s, pos, 2, d) {
		return false
	}
	pos += 2
	return pos == length
}

// isoParseHMS parses [HH[:MM[:SS[.ffffff]]]] with CPython's leniency.
// Returns the position after the parsed time and whether junk trailed.
func isoParseHMS(s string, h, mi, sec, us *int) (int, bool, bool) {
	*h, *mi, *sec, *us = 0, 0, 0, 0
	n := len(s)
	pos := 0
	hasSep := false
	for i := range 3 {
		var v int
		if !isoParseDigits(s, pos, 2, &v) {
			return 0, false, false
		}
		pos += 2
		switch i {
		case 0:
			*h = v
		case 1:
			*mi = v
		default:
			*sec = v
		}
		var c byte
		if pos < n {
			c = s[pos]
			pos++
		}
		if i == 0 {
			hasSep = (c == ':')
		}
		if c == '.' || c == ',' {
			if i < 2 {
				return 0, false, false
			}
			if pos >= n {
				return 0, false, false
			}
			scale := 100000
			for pos < n && isDigit(s[pos]) {
				if scale > 0 {
					*us += int(s[pos]-'0') * scale
					scale /= 10
				}
				pos++
			}
			break
		}
		if pos >= n {
			return pos, c != 0, true
		}
		if hasSep && c == ':' {
			if i == 2 {
				return 0, false, false
			}
			continue
		}
		if !hasSep {
			pos--
		} else {
			return 0, false, false
		}
		if pos >= n {
			break
		}
	}
	return pos, false, true
}

// isoParseTz parses a trailing Z or ±HH:MM[:SS[.ffffff]] offset.
// Returns (present, seconds, micros, negative, ok).
func isoParseTz(s string) (bool, int64, int64, bool, bool) {
	if s == "Z" {
		return true, 0, 0, false, true
	}
	if len(s) < 1 || (s[0] != '+' && s[0] != '-') {
		return false, 0, 0, false, false
	}
	neg := s[0] == '-'
	var th, tm, ts, tus int
	body := s[1:]
	op, trailing, ok := isoParseHMS(body, &th, &tm, &ts, &tus)
	if !ok || trailing || op != len(body) {
		return false, 0, 0, false, false
	}
	off := int64(th*3600 + tm*60 + ts)
	return true, off, int64(tus), neg, true
}

// isoParseTimePart parses the time half starting at pos.
// Returns (tzPresent, tzSecondsUnsigned, tzMicrosUnsigned, negative, ok).
func isoParseTimePart(s string, pos int, h, mi, sec, us *int) (bool, int64, int64, bool, bool) {
	rest := s[pos:]
	tzpos := -1
	for i := range rest {
		if rest[i] == 'Z' || rest[i] == '+' || rest[i] == '-' {
			tzpos = i
			break
		}
	}
	var seg string
	if tzpos < 0 {
		seg = rest
	} else {
		seg = rest[:tzpos]
	}
	p, trailing, ok := isoParseHMS(seg, h, mi, sec, us)
	if !ok || p != len(seg) || trailing {
		return false, 0, 0, false, false
	}
	if tzpos < 0 {
		return false, 0, 0, false, true
	}
	present, off, tus, neg, ok := isoParseTz(rest[tzpos:])
	if !ok {
		return false, 0, 0, false, false
	}
	return present, off, tus, neg, true
}

// isoWeekValid reports whether ISO week/day resolve (CPython iso_to_ymd rules).
func isoWeekValid(isoYear, isoWeek, isoDay int) bool {
	if isoWeek <= 0 || isoWeek > 53 {
		return false
	}
	if isoWeek == 53 {
		fw := civilWeekday(isoYear, 1, 1) // Mon=0
		if fw != 3 && (fw != 2 || !isLeapYear(isoYear)) {
			return false
		}
	}
	if isoDay <= 0 || isoDay >= 8 {
		return false
	}
	return true
}

func isLeapYear(y int) bool {
	return (y%4 == 0 && y%100 != 0) || y%400 == 0
}

func isoDaysInMonth(y, m int) int {
	switch m {
	case 1, 3, 5, 7, 8, 10, 12:
		return 31
	case 4, 6, 9, 11:
		return 30
	case 2:
		if isLeapYear(y) {
			return 29
		}
		return 28
	default:
		return 0
	}
}

// fastParseIsoStandard parses the common YYYY-MM-DD[T| |t]HH:MM[:SS[.ffffff]]
// [Z|±HH:MM|±HHMM] shape inline (no helper calls). Returns (zero, false)
// when the input is not that shape (caller falls back to the full parser);
// a raised exception with (zero, true) signals hard failure... instead the
// convention is: (val, true) parsed, (NoneVal, false) fall through, with any
// pending exception propagated by the caller.
func fastParseIsoStandard(ctx *val.ExecContext, s string) (val.Value, bool) {
	n := len(s)
	if n < 16 || s[4] != '-' || s[7] != '-' {
		return val.NoneVal(), false
	}
	sep := s[10]
	if sep != 'T' && sep != ' ' && sep != 't' {
		return val.NoneVal(), false
	}
	if s[13] != ':' {
		return val.NoneVal(), false
	}
	d2 := func(i int) (int, bool) {
		a, b := s[i]-'0', s[i+1]-'0'
		if a > 9 || b > 9 {
			return 0, false
		}
		return int(a)*10 + int(b), true
	}
	d4 := func(i int) (int, bool) {
		a, b, c, d := s[i]-'0', s[i+1]-'0', s[i+2]-'0', s[i+3]-'0'
		if a > 9 || b > 9 || c > 9 || d > 9 {
			return 0, false
		}
		return int(a)*1000 + int(b)*100 + int(c)*10 + int(d), true
	}
	y, ok := d4(0)
	if !ok {
		return val.NoneVal(), false
	}
	mo, ok := d2(5)
	if !ok {
		return val.NoneVal(), false
	}
	dd, ok := d2(8)
	if !ok {
		return val.NoneVal(), false
	}
	h, ok := d2(11)
	if !ok {
		return val.NoneVal(), false
	}
	mi, ok := d2(14)
	if !ok {
		return val.NoneVal(), false
	}
	pos := 16
	sec, us := 0, 0
	if pos < n && s[pos] == ':' {
		if pos+3 > n {
			return val.NoneVal(), false
		}
		var ok bool
		sec, ok = d2(pos + 1)
		if !ok {
			return val.NoneVal(), false
		}
		pos += 3
		if pos < n && (s[pos] == '.' || s[pos] == ',') {
			pos++
			fracStart := pos
			scale := 100000
			for pos < n && s[pos] >= '0' && s[pos] <= '9' {
				if scale > 0 {
					us += int(s[pos]-'0') * scale
					scale /= 10
				}
				pos++
			}
			if pos == fracStart {
				return val.NoneVal(), false
			}
		}
	}
	tz := val.NoneVal()
	if pos < n {
		c := s[pos]
		switch c {
		case 'Z':
			if pos+1 != n {
				return val.NoneVal(), false
			}
			tz = newTimezoneFromOffset(0, 0, "", false)
		case '+', '-':
			sign := int64(1)
			if c == '-' {
				sign = -1
			}
			rem := n - (pos + 1)
			var tzH, tzM int
			switch {
			case rem == 5 && s[pos+3] == ':':
				var ok1, ok2 bool
				tzH, ok1 = d2(pos + 1)
				tzM, ok2 = d2(pos + 4)
				if !ok1 || !ok2 {
					return val.NoneVal(), false
				}
			case rem == 4:
				var ok1, ok2 bool
				tzH, ok1 = d2(pos + 1)
				tzM, ok2 = d2(pos + 3)
				if !ok1 || !ok2 {
					return val.NoneVal(), false
				}
			case rem == 2:
				var ok1 bool
				tzH, ok1 = d2(pos + 1)
				if !ok1 {
					return val.NoneVal(), false
				}
			default:
				return val.NoneVal(), false
			}
			if !checkTimeArgs(ctx, tzH, tzM, 0, 0, 0) {
				return val.NoneVal(), true
			}
			tz = newTimezoneFromOffset(sign*int64(tzH*3600+tzM*60), 0, "", false)
		default:
			return val.NoneVal(), false
		}
	}
	if h == 24 {
		if mi != 0 || sec != 0 || us != 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "minute, second, and microsecond must be 0 when hour is 24"))
			return val.NoneVal(), true
		}
		h = 0
		dd++
		if dd > isoDaysInMonth(y, mo) {
			dd = 1
			mo++
			if mo > 12 {
				mo = 1
				y++
			}
		}
	}
	if !checkDateArgs(ctx, y, mo, dd) {
		return val.NoneVal(), true
	}
	if !checkTimeArgs(ctx, h, mi, sec, us, 0) {
		return val.NoneVal(), true
	}
	return newDateTimeVal(y, mo, dd, h, mi, sec, us, tz, 0), true
}

// parseDateTimeIsoFields parses a full ISO-8601 datetime string.
// Returns (y, mo, d, h, mi, sec, us, tzPresent, tzOffUnsigned, tzUsecUnsigned,
// tzNegative, ok). Structural failures set ok=false; range errors are left
// for the caller (matching CPython's field-specific messages).
func parseDateTimeIsoFields(s string) (int, int, int, int, int, int, int, bool, int64, int64, bool, bool) {
	if len(s) < 7 {
		return 0, 0, 0, 0, 0, 0, 0, false, 0, 0, false, false
	}
	sep := isoSepPos(s)
	if sep < 0 || sep > len(s) {
		return 0, 0, 0, 0, 0, 0, 0, false, 0, 0, false, false
	}
	var y, mo, d int
	if !isoParseDate(s, sep, &y, &mo, &d) {
		return 0, 0, 0, 0, 0, 0, 0, false, 0, 0, false, false
	}
	var h, mi, sec, us int
	if sep == len(s) {
		return y, mo, d, 0, 0, 0, 0, false, 0, 0, false, true
	}
	// Consume exactly one separator (multi-byte aware like CPython).
	tpos := sep + 1
	if sep < len(s) && s[sep]&0x80 != 0 {
		switch s[sep] & 0xF0 {
		case 0xE0:
			tpos = sep + 3
		case 0xF0:
			tpos = sep + 4
		default:
			tpos = sep + 2
		}
	}
	if tpos > len(s) {
		return 0, 0, 0, 0, 0, 0, 0, false, 0, 0, false, false
	}
	tzPresent, tzOff, tzUsec, tzNeg, ok := isoParseTimePart(s, tpos, &h, &mi, &sec, &us)
	if !ok {
		return 0, 0, 0, 0, 0, 0, 0, false, 0, 0, false, false
	}
	return y, mo, d, h, mi, sec, us, tzPresent, tzOff, tzUsec, tzNeg, true
}

// parseIsoDateOnly parses a date-only ISO string (rejecting time parts).
func parseIsoDateOnly(s string) (int, int, int, bool) {
	if len(s) < 7 {
		return 0, 0, 0, false
	}
	sep := isoSepPos(s)
	if sep < 0 || sep != len(s) {
		return 0, 0, 0, false
	}
	var y, mo, d int
	if !isoParseDate(s, sep, &y, &mo, &d) {
		return 0, 0, 0, false
	}
	return y, mo, d, true
}

// strftimeCtx carries tz-aware formatting inputs.
type strftimeCtx struct {
	offUs   int64
	hasOff  bool
	tzname  string
	instant int64 // UTC micros of the instant (for %s); valid when hasInstant
	hasInst bool
}

func pythonStrftime(t time.Time, us int, fctx strftimeCtx, format string) string {
	var buf strings.Builder
	isoY, isoW, _ := isoCalendar(t.Year(), int(t.Month()), t.Day())
	jan1 := time.Date(t.Year(), time.January, 1, 0, 0, 0, 0, time.UTC)
	jan1Mon0 := (int(jan1.Weekday()) + 6) % 7
	jan1Sun0 := (jan1Mon0 + 1) % 7
	yday := t.YearDay()
	weekU := 0
	{
		firstSunday := 1 + (7-jan1Sun0)%7
		if yday >= firstSunday {
			weekU = (yday-firstSunday)/7 + 1
		}
	}
	weekW := 0
	{
		firstMonday := 1 + (7-jan1Mon0)%7
		if yday >= firstMonday {
			weekW = (yday-firstMonday)/7 + 1
		}
	}
	for i := 0; i < len(format); i++ {
		if format[i] == '%' && i+1 < len(format) {
			i++
			switch format[i] {
			case '%':
				buf.WriteByte('%')
			case 'Y':
				fmt.Fprintf(&buf, "%04d", t.Year())
			case 'y':
				fmt.Fprintf(&buf, "%02d", t.Year()%100)
			case 'G':
				fmt.Fprintf(&buf, "%04d", isoY)
			case 'g':
				fmt.Fprintf(&buf, "%02d", isoY%100)
			case 'V':
				fmt.Fprintf(&buf, "%02d", isoW)
			case 'm':
				fmt.Fprintf(&buf, "%02d", int(t.Month()))
			case 'B':
				buf.WriteString(t.Month().String())
			case 'b', 'h':
				buf.WriteString(t.Month().String()[:3])
			case 'd':
				fmt.Fprintf(&buf, "%02d", t.Day())
			case 'e':
				fmt.Fprintf(&buf, "%2d", t.Day())
			case 'H':
				fmt.Fprintf(&buf, "%02d", t.Hour())
			case 'I':
				h := t.Hour() % 12
				if h == 0 {
					h = 12
				}
				fmt.Fprintf(&buf, "%02d", h)
			case 'p':
				if t.Hour() < 12 {
					buf.WriteString("AM")
				} else {
					buf.WriteString("PM")
				}
			case 'M':
				fmt.Fprintf(&buf, "%02d", t.Minute())
			case 'S':
				fmt.Fprintf(&buf, "%02d", t.Second())
			case 'f':
				fmt.Fprintf(&buf, "%06d", us)
			case 's':
				if fctx.hasInst {
					fmt.Fprintf(&buf, "%d", fctx.instant/1000000)
				} else {
					fmt.Fprintf(&buf, "%d", t.Unix())
				}
			case 'z':
				if fctx.hasOff {
					off := fctx.offUs / 1000000
					sign := "+"
					if off < 0 {
						sign = "-"
						off = -off
					}
					fmt.Fprintf(&buf, "%s%02d%02d", sign, off/3600, (off%3600)/60)
				}
			case 'Z':
				if fctx.hasOff {
					buf.WriteString(fctx.tzname)
				}
			case 'j':
				fmt.Fprintf(&buf, "%03d", t.YearDay())
			case 'w':
				buf.WriteString(strconv.Itoa(int(t.Weekday())))
			case 'U':
				fmt.Fprintf(&buf, "%02d", weekU)
			case 'W':
				fmt.Fprintf(&buf, "%02d", weekW)
			case 'C':
				fmt.Fprintf(&buf, "%02d", t.Year()/100)
			case 'u':
				w := (int(t.Weekday())+6)%7 + 1
				buf.WriteString(strconv.Itoa(w))
			case 'a':
				buf.WriteString(t.Weekday().String()[:3])
			case 'A':
				buf.WriteString(t.Weekday().String())
			case 'c':
				fmt.Fprintf(&buf, "%s %s %2d %02d:%02d:%02d %04d", t.Weekday().String()[:3], t.Month().String()[:3], t.Day(), t.Hour(), t.Minute(), t.Second(), t.Year())
			case 'x':
				fmt.Fprintf(&buf, "%02d/%02d/%02d", int(t.Month()), t.Day(), t.Year()%100)
			case 'X':
				fmt.Fprintf(&buf, "%02d:%02d:%02d", t.Hour(), t.Minute(), t.Second())
			case 'D':
				fmt.Fprintf(&buf, "%02d/%02d/%02d", int(t.Month()), t.Day(), t.Year()%100)
			case 'F':
				fmt.Fprintf(&buf, "%04d-%02d-%02d", t.Year(), int(t.Month()), t.Day())
			case 'T':
				fmt.Fprintf(&buf, "%02d:%02d:%02d", t.Hour(), t.Minute(), t.Second())
			case 'R':
				fmt.Fprintf(&buf, "%02d:%02d", t.Hour(), t.Minute())
			case 'n':
				buf.WriteByte('\n')
			case 't':
				buf.WriteByte('\t')
			default:
				buf.WriteByte('%')
				buf.WriteByte(format[i])
			}
		} else {
			buf.WriteByte(format[i])
		}
	}
	return buf.String()
}

// ---- calendar helpers (ISO week dates, ordinals) -------------------------

var (
	isoCalendarDateType *val.PyType
	isoCalendarOnce     sync.Once
)

func initIsoCalendarDateType() {
	isoCalendarOnce.Do(func() {
		t := val.MustNewType("IsoCalendarDate", []*val.PyType{val.TupleType}, nil)
		t.Dict.Set(val.InternString("__module__"), val.InternString("datetime"))
		t.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			tup := args[0].AsTuple()
			y, w, d := int64(0), int64(0), int64(0)
			if len(tup.Items) > 0 && tup.Items[0].IsInt64() {
				y = tup.Items[0].AsInt64()
			}
			if len(tup.Items) > 1 && tup.Items[1].IsInt64() {
				w = tup.Items[1].AsInt64()
			}
			if len(tup.Items) > 2 && tup.Items[2].IsInt64() {
				d = tup.Items[2].AsInt64()
			}
			return val.NewStringVal(fmt.Sprintf("datetime.IsoCalendarDate(year=%d, week=%d, weekday=%d)", y, w, d))
		}))
		t.InvalidateVersion()
		isoCalendarDateType = t
	})
}

func newIsoCalendarDate(year, week, weekday int64) val.Value {
	initIsoCalendarDateType()
	tup := val.NewTupleVal(val.Int64Val(year), val.Int64Val(week), val.Int64Val(weekday))
	pt := tup.AsTuple()
	pt.Header.Type = isoCalendarDateType
	attrs := val.NewDictVal(4).AsDict()
	attrs.Set(val.InternString("year"), val.Int64Val(year))
	attrs.Set(val.InternString("week"), val.Int64Val(week))
	attrs.Set(val.InternString("weekday"), val.Int64Val(weekday))
	pt.Attrs = attrs
	return tup
}

// ymdToOrdinal converts a civil date to a proleptic ordinal (1 == 0001-01-01).
func ymdToOrdinal(y, m, d int) int64 {
	return daysFromCivil(y, m, d) + 719162 + 1
}

// ordinalToYmd converts an ordinal back to civil fields.
func ordinalToYmd(ord int64) (int, int, int) {
	return daysToCivil(ord - 719162 - 1)
}

// isoCalendar computes (isoYear, isoWeek, isoWeekday) for a civil date.
func isoCalendar(y, m, d int) (int64, int64, int64) {
	ord := ymdToOrdinal(y, m, d)
	weekday := (ord+6)%7 + 1 // Mon=1..Sun=7
	// The Thursday of this week determines the ISO year.
	thursdayOrd := ord + (4 - weekday)
	ty, _, _ := ordinalToYmd(thursdayOrd)
	// Monday of ISO week 1 = Monday of the week containing Jan 4.
	jan4 := ymdToOrdinal(ty, 1, 4)
	jan4Wday := (jan4+6)%7 + 1
	week1Mon := jan4 - (jan4Wday - 1)
	week := (ord-week1Mon)/7 + 1
	return int64(ty), week, weekday
}

// formatTimeISO renders HH:MM:SS[.ffffff] truncated per timespec.
func formatTimeISO(h, m, s, us int, timespec string) string {
	switch timespec {
	case "hours":
		return fmt.Sprintf("%02d", h)
	case "minutes":
		return fmt.Sprintf("%02d:%02d", h, m)
	case "seconds":
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	case "milliseconds":
		return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, s, us/1000)
	case "microseconds":
		return fmt.Sprintf("%02d:%02d:%02d.%06d", h, m, s, us)
	case "auto":
		if us == 0 {
			return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
		}
		return fmt.Sprintf("%02d:%02d:%02d.%06d", h, m, s, us)
	default:
		return ""
	}
}

// formatOffsetISO renders +HH:MM[:SS] from offset micros.
func formatOffsetISO(offUs int64) string {
	if offUs == 0 {
		return "+00:00"
	}
	sign := "+"
	off := offUs / 1000000
	if offUs < 0 {
		sign = "-"
		off = -off
	}
	h := off / 3600
	m := (off % 3600) / 60
	s := off % 60
	if s == 0 {
		return fmt.Sprintf("%s%02d:%02d", sign, h, m)
	}
	return fmt.Sprintf("%s%02d:%02d:%02d", sign, h, m, s)
}

// ---- strptime ------------------------------------------------------------

var strptimeMonthFull = []string{"january", "february", "march", "april", "may", "june", "july", "august", "september", "october", "november", "december"}
var strptimeMonthAbbr = []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
var strptimeWeekdayFull = []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}
var strptimeWeekdayAbbr = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

func strptimeAlt(s string) string {
	var b strings.Builder
	for i := range s {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
		} else {
			b.WriteByte('\\')
			b.WriteByte(c)
		}
	}
	return b.String()
}

func strptimeJoinNames(names []string) string {
	cp := append([]string(nil), names...)
	sort.Slice(cp, func(i, j int) bool { return len(cp[i]) > len(cp[j]) })
	esc := make([]string, len(cp))
	for i, n := range cp {
		esc[i] = strptimeAlt(n)
	}
	return strings.Join(esc, "|")
}

// strptimePattern translates a strptime format to a regex with named groups.
func strptimePattern(format string) (string, error) {
	var b strings.Builder
	b.WriteString("(?i)")
	i := 0
	for i < len(format) {
		c := format[i]
		if c != '%' {
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v' {
				b.WriteString("\\s+")
				for i < len(format) && (format[i] == ' ' || format[i] == '\t' || format[i] == '\n' || format[i] == '\r' || format[i] == '\f' || format[i] == '\v') {
					i++
				}
				continue
			}
			if strings.ContainsRune(`\.^$*+?(){}[]|`, rune(c)) {
				b.WriteByte('\\')
			}
			b.WriteByte(c)
			i++
			continue
		}
		i++
		if i >= len(format) {
			return "", errors.New("stray % in format")
		}
		// Skip flags/width like %04d extensions (glibc): [-_0^#]*[0-9]*
		for i < len(format) && (format[i] == '-' || format[i] == '_' || format[i] == '0' || format[i] == '^' || format[i] == '#' || (format[i] >= '0' && format[i] <= '9')) {
			i++
		}
		if i >= len(format) {
			return "", errors.New("stray % in format")
		}
		d := format[i]
		i++
		var part string
		switch d {
		case 'd':
			part = `(?P<d>3[0-1]|[1-2][0-9]|0[1-9]|[1-9]| [1-9])`
		case 'f':
			part = `(?P<f>[0-9]{1,6})`
		case 'H', 'k':
			part = `(?P<H>2[0-3]|[0-1][0-9]|[0-9]| [0-9])`
		case 'I', 'l':
			part = `(?P<I>1[0-2]|0[1-9]|[1-9]| [1-9])`
		case 'G':
			part = `(?P<G>[0-9]{4})`
		case 'j':
			part = `(?P<j>36[0-6]|3[0-5][0-9]|[1-2][0-9][0-9]|0[1-9][0-9]|00[1-9]|[1-9][0-9]|0[1-9]|[1-9])`
		case 'm':
			part = `(?P<m>1[0-2]|0[1-9]|[1-9])`
		case 'M':
			part = `(?P<M>[0-5][0-9]|[0-9])`
		case 'S':
			part = `(?P<S>6[0-1]|[0-5][0-9]|[0-9])`
		case 'U':
			part = `(?P<U>5[0-3]|[0-4][0-9]|[0-9])`
		case 'W':
			part = `(?P<W>5[0-3]|[0-4][0-9]|[0-9])`
		case 'w':
			part = `(?P<w>[0-6])`
		case 'u':
			part = `(?P<u>[1-7])`
		case 'V':
			part = `(?P<V>5[0-3]|0[1-9]|[1-4][0-9]|[0-9])`
		case 'y':
			part = `(?P<y>[0-9][0-9])`
		case 'Y':
			part = `(?P<Y>[0-9]{4})`
		case 'z':
			part = `(?P<z>([+-][0-9][0-9]:?[0-5][0-9](:?[0-5][0-9](\.[0-9]{1,6})?)?)|(?i:Z))?`
		case 'A':
			part = `(?P<A>` + strptimeJoinNames(strptimeWeekdayFull) + `)`
		case 'a':
			part = `(?P<a>` + strptimeJoinNames(strptimeWeekdayAbbr) + `)`
		case 'B':
			part = `(?P<B>` + strptimeJoinNames(strptimeMonthFull) + `)`
		case 'b', 'h':
			part = `(?P<b>` + strptimeJoinNames(strptimeMonthAbbr) + `)`
		case 'p':
			part = `(?P<p>AM|PM|am|pm)`
		case 'Z':
			part = `(?P<Z>UTC|GMT|UT|[A-Za-z_]+(?:/[A-Za-z_]+)?)`
		case 'n', 't':
			part = `\s*`
		case '%':
			part = `%`
		case 'c':
			sub, err := strptimePattern("%a %b %d %H:%M:%S %Y")
			if err != nil {
				return "", err
			}
			part = `(?:` + sub[4:] + `)`
		case 'x':
			sub, err := strptimePattern("%m/%d/%y")
			if err != nil {
				return "", err
			}
			part = `(?:` + sub[4:] + `)`
		case 'X':
			sub, err := strptimePattern("%H:%M:%S")
			if err != nil {
				return "", err
			}
			part = `(?:` + sub[4:] + `)`
		case 'D':
			sub, err := strptimePattern("%m/%d/%y")
			if err != nil {
				return "", err
			}
			part = `(?:` + sub[4:] + `)`
		case 'F':
			sub, err := strptimePattern("%Y-%m-%d")
			if err != nil {
				return "", err
			}
			part = `(?:` + sub[4:] + `)`
		case 'T':
			sub, err := strptimePattern("%H:%M:%S")
			if err != nil {
				return "", err
			}
			part = `(?:` + sub[4:] + `)`
		case 'R':
			sub, err := strptimePattern("%H:%M")
			if err != nil {
				return "", err
			}
			part = `(?:` + sub[4:] + `)`
		case 'r':
			sub, err := strptimePattern("%I:%M:%S %p")
			if err != nil {
				return "", err
			}
			part = `(?:` + sub[4:] + `)`
		case 'e':
			part = `(?P<d>3[0-1]|[1-2][0-9]|0[1-9]|[1-9]| [1-9])`
		case 'C', 'O', 'P':
			return "", fmt.Errorf("'%s' is a bad directive", string([]byte{d}))
		default:
			return "", fmt.Errorf("'%s' is a bad directive in format '%s'", string([]byte{d}), format)
		}
		b.WriteString(part)
	}
	return b.String(), nil
}

// CPython-exact strptime messages (trailing periods are required).
const (
	strptimeDayNoYear = "Day of month directive '%d' may not be used without a year directive. Parsing dates involving a day of month without a year is ambiguous and fails to parse leap day. Add a year to the input and format. See https://github.com/python/cpython/issues/70647."
	strptimeJWithG    = "Day of the year directive '%j' is not compatible with ISO year directive '%G'. Use '%Y' instead."
	strptimeGNeedVW   = "ISO year directive '%G' must be used with the ISO week directive '%V' and a weekday directive ('%A', '%a', '%w', or '%u')."
	strptimeVNeedG    = "ISO week directive '%V' must be used with the ISO year directive '%G' and a weekday directive ('%A', '%a', '%w', or '%u')."
	strptimeVWithY    = "ISO week directive '%V' is incompatible with the year directive '%Y'. Use the ISO year '%G' instead."
)

// strptimeFields holds interpreted strptime results.
type strptimeFields struct {
	year, month, day     int
	hour, minute, second int
	microsecond          int
	weekday              int // Mon=0..Sun=6, -1 unknown
	hasY, hasG, hasJ     bool
	julian               int
	hasUW                bool
	weekOfYear           int
	weekStartMon         bool
	hasV                 bool
	isoYear, isoWeek     int
	tzIdx                int // -1 unknown, 0 no-saving, 1 saving
	gmtoff               *int64
	gmtoffUs             int64
	tzname               string
	hasTzname            bool
}

// localZoneNameSets returns lowercased (standard, dst) local zone name sets.
func localZoneNameSets() (map[string]bool, map[string]bool) {
	std, dst := map[string]bool{}, map[string]bool{}
	now := time.Now()
	loc := now.Location()
	n0, o0 := time.Date(now.Year(), time.January, 1, 0, 0, 0, 0, loc).Zone()
	n1, o1 := time.Date(now.Year(), time.July, 1, 0, 0, 0, 0, loc).Zone()
	switch {
	case o0 == o1:
		std[strings.ToLower(n0)] = true
	case o0 < o1:
		std[strings.ToLower(n0)] = true
		dst[strings.ToLower(n1)] = true
	default:
		std[strings.ToLower(n1)] = true
		dst[strings.ToLower(n0)] = true
	}
	return std, dst
}

// parseStrptimeFields parses s with format into fields (mirrors _strptime).
func parseStrptimeFields(s, format string) (*strptimeFields, error) {
	pat, err := strptimePattern(format)
	if err != nil {
		return nil, err
	}
	re, err := regexp.Compile(`^(?:` + pat + `)`)
	if err != nil {
		return nil, err
	}
	m := re.FindStringSubmatch(s)
	if m == nil {
		return nil, fmt.Errorf("time data '%s' does not match format '%s'", s, format)
	}
	if len(m[0]) != len(s) {
		return nil, fmt.Errorf("unconverted data remains: %s", s[len(m[0]):])
	}
	names := re.SubexpNames()
	get := func(name string) string {
		for i, n := range names {
			if n == name && i < len(m) {
				return m[i]
			}
		}
		return ""
	}
	f := &strptimeFields{month: 1, day: 1, weekday: -1, tzIdx: -1}
	if v := get("B"); v != "" {
		for i, n := range strptimeMonthFull {
			if n == strings.ToLower(v) {
				f.month = i + 1
				break
			}
		}
	} else if v := get("b"); v != "" {
		for i, n := range strptimeMonthAbbr {
			if n == strings.ToLower(v) {
				f.month = i + 1
				break
			}
		}
	}
	if v := get("G"); v != "" {
		n, _ := strconv.Atoi(v)
		f.isoYear = n
		f.hasG = true
	}
	if v := get("Y"); v != "" {
		n, _ := strconv.Atoi(v)
		f.year = n
		f.hasY = true
	}
	if v := get("y"); v != "" {
		n, _ := strconv.Atoi(v)
		if n <= 68 {
			n += 2000
		} else {
			n += 1900
		}
		f.year = n
		f.hasY = true
	}
	if v := get("m"); v != "" {
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		f.month = n
	}
	if v := get("d"); v != "" {
		if !f.hasY && !f.hasG {
			return nil, errors.New(strptimeDayNoYear) //nolint:staticcheck // CPython-exact message ends with a period.
		}
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		f.day = n
	}
	if v := get("H"); v != "" {
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		f.hour = n
	}
	if v := get("I"); v != "" {
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		f.hour = n
		ampm := strings.ToLower(get("p"))
		if ampm == "pm" {
			if f.hour != 12 {
				f.hour += 12
			}
		} else {
			if f.hour == 12 {
				f.hour = 0
			}
		}
	}
	if v := get("M"); v != "" {
		n, _ := strconv.Atoi(v)
		f.minute = n
	}
	if v := get("S"); v != "" {
		n, _ := strconv.Atoi(v)
		f.second = n
	}
	if v := get("f"); v != "" {
		vv := v
		for len(vv) < 6 {
			vv += "0"
		}
		n, _ := strconv.Atoi(vv)
		f.microsecond = n
	}
	if v := get("A"); v != "" {
		for i, n := range strptimeWeekdayFull {
			if n == strings.ToLower(v) {
				f.weekday = i
				break
			}
		}
	} else if v := get("a"); v != "" {
		for i, n := range strptimeWeekdayAbbr {
			if n == strings.ToLower(v) {
				f.weekday = i
				break
			}
		}
	} else if v := get("w"); v != "" {
		n, _ := strconv.Atoi(v)
		if n == 0 {
			f.weekday = 6
		} else {
			f.weekday = n - 1
		}
	} else if v := get("u"); v != "" {
		n, _ := strconv.Atoi(v)
		f.weekday = n - 1
	}
	if v := get("j"); v != "" {
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		f.julian = n
		f.hasJ = true
	}
	if v := get("U"); v != "" {
		n, _ := strconv.Atoi(v)
		f.weekOfYear = n
		f.weekStartMon = false
		f.hasUW = true
	} else if v := get("W"); v != "" {
		n, _ := strconv.Atoi(v)
		f.weekOfYear = n
		f.weekStartMon = true
		f.hasUW = true
	}
	if v := get("V"); v != "" {
		n, _ := strconv.Atoi(v)
		f.isoWeek = n
		f.hasV = true
	}
	if v := get("z"); v != "" {
		z := v
		if strings.EqualFold(z, "Z") {
			zero := int64(0)
			f.gmtoff = &zero
		} else {
			zz := z
			if len(zz) > 3 && zz[3] == ':' {
				zz = zz[:3] + zz[4:]
				if len(zz) > 5 {
					if zz[5] != ':' {
						return nil, fmt.Errorf("inconsistent use of : in %s", z)
					}
					zz = zz[:5] + zz[6:]
				}
			}
			hh, _ := strconv.Atoi(zz[1:3])
			mm, _ := strconv.Atoi(zz[3:5])
			ss := 0
			if len(zz) > 5 {
				ss, _ = strconv.Atoi(zz[5:7])
			}
			off := int64(hh*3600 + mm*60 + ss)
			frac := ""
			if k := strings.IndexByte(zz, '.'); k >= 0 {
				frac = zz[k+1:]
				for len(frac) < 6 {
					frac += "0"
				}
			}
			fus := int64(0)
			if frac != "" {
				fus, _ = strconv.ParseInt(frac[:6], 10, 64)
			}
			if zz[0] == '-' {
				off = -off
				fus = -fus
			}
			f.gmtoff = &off
			f.gmtoffUs = fus
		}
	}
	if v := get("Z"); v != "" {
		std, dst := localZoneNameSets()
		lv := strings.ToLower(v)
		known := lv == "utc" || lv == "gmt" || lv == "ut" || std[lv] || dst[lv]
		if !known {
			return nil, fmt.Errorf("time data '%s' does not match format '%s'", s, format)
		}
		f.tzname = v
		f.hasTzname = true
		switch {
		case lv == "utc" || lv == "gmt" || lv == "ut":
			f.tzIdx = 0
		case std[lv]:
			f.tzIdx = 0
		case dst[lv]:
			f.tzIdx = 1
		}
	}
	return f, nil
}

// calcJulianFromWeekday mirrors _calc_julian_from_U_or_W.
func calcJulianFromWeekday(year, weekOfYear, weekday int, weekStartsMon bool) int {
	firstWeekday := civilWeekday(year, 1, 1)
	dayOfWeek := weekday
	if !weekStartsMon {
		firstWeekday = (firstWeekday + 1) % 7
		dayOfWeek = (dayOfWeek + 1) % 7
	}
	week0Len := (7 - firstWeekday) % 7
	if weekOfYear == 0 {
		return 1 + dayOfWeek - firstWeekday
	}
	daysToWeek := week0Len + 7*(weekOfYear-1)
	return 1 + daysToWeek + dayOfWeek
}

// resolveStrptimeFields converts fields to a civil date (mirrors _strptime).
func resolveStrptimeFields(f *strptimeFields) (int, int, int, error) {
	if f.hasG {
		if f.hasJ {
			return 0, 0, 0, errors.New(strptimeJWithG) //nolint:staticcheck // CPython-exact message ends with a period.
		}
		if !f.hasV || f.weekday < 0 {
			return 0, 0, 0, errors.New(strptimeGNeedVW) //nolint:staticcheck // CPython-exact message ends with a period.
		}
	} else if f.hasV {
		if !f.hasY || f.weekday < 0 {
			return 0, 0, 0, errors.New(strptimeVNeedG) //nolint:staticcheck // CPython-exact message ends with a period.
		}
		return 0, 0, 0, errors.New(strptimeVWithY) //nolint:staticcheck // CPython-exact message ends with a period.
	}
	year := 1900
	leapFix := false
	if f.hasY {
		year = f.year
	} else if f.month == 2 && f.day == 29 {
		year = 1904
		leapFix = true
	}
	month, day := f.month, f.day
	julian := 0
	if f.hasJ {
		julian = f.julian
	}
	if julian == 0 && f.weekday >= 0 {
		if f.hasUW {
			julian = calcJulianFromWeekday(year, f.weekOfYear, f.weekday, f.weekStartMon)
		} else if f.hasG && f.hasV {
			ty, tm, td := isoWeekToYmd(f.isoYear, f.isoWeek, f.weekday+1)
			year, month, day = ty, tm, td
		}
		if julian != 0 && julian <= 0 {
			year--
			if isLeapYear(year) {
				julian += 366
			} else {
				julian += 365
			}
		}
	}
	if julian != 0 {
		y, m, d := ordinalToYmd(ymdToOrdinal(year, 1, 1) + int64(julian) - 1)
		year, month, day = y, m, d
	}
	if leapFix {
		year = 1900
	}
	return year, month, day, nil
}

// isoWeekToYmd converts ISO (year, week, weekday 1..7 Mon..Sun) to civil.
func isoWeekToYmd(isoYear, isoWeek, isoDay int) (int, int, int) {
	day1 := isoWeek1Monday(isoYear)
	return daysToCivil(int64(day1) + int64((isoWeek-1)*7+isoDay-1))
}

// isoWeek1Monday returns days-since-epoch of Monday of ISO week 1.
func isoWeek1Monday(year int) int {
	firstDay := int(daysFromCivil(year, 1, 1)) + 719162 + 1 // ordinal of Jan 1
	firstWeekday := (firstDay+6)%7 + 1                      // Mon=1..Sun=7
	week1Mon := firstDay - (firstWeekday - 1)
	if firstWeekday > 4 { // Jan 1 is Fri/Sat/Sun... wait: week 1 has the first Thursday
		// ISO: week 1 contains Jan 4; if Jan 1 is Fri/Sat/Sun, week 1 starts next Monday
		week1Mon += 7
	}
	return int(int64(week1Mon) - 719162 - 1)
}

func (e *Engine) createDateTimeModule() val.Value {
	initDatetimeTypes()
	modVal := val.NewModuleVal("_datetime", "Accelerated datetime C-extension")
	mod := modVal.AsModule()

	mod.Dict.Set(val.InternString("MINYEAR"), val.Int64Val(1))
	mod.Dict.Set(val.InternString("MAXYEAR"), val.Int64Val(9999))
	mod.Dict.Set(val.InternString("UTC"), utcTimezoneVal)

	mod.Dict.Set(val.InternString("tzinfo"), val.TypeVal(tzinfoType))
	mod.Dict.Set(val.InternString("timezone"), val.TypeVal(timezoneType))
	mod.Dict.Set(val.InternString("timedelta"), val.TypeVal(timedeltaType))
	mod.Dict.Set(val.InternString("date"), val.TypeVal(dateType))
	mod.Dict.Set(val.InternString("time"), val.TypeVal(timeType))
	mod.Dict.Set(val.InternString("datetime"), val.TypeVal(datetimeType))

	return modVal
}
