package vm

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/servusdei2018/fython/pkg/val"
)

var (
	localZoneMu     sync.RWMutex
	fythonLocalZone *time.Location
)

// currentLocalLocation returns the active local timezone for Fython's time
// module without mutating Go's process-global time.Local (safe under -race).
func currentLocalLocation() *time.Location {
	localZoneMu.RLock()
	loc := fythonLocalZone
	localZoneMu.RUnlock()
	if loc != nil {
		return loc
	}
	return time.Local
}

// refreshLocalLocation reloads the timezone from $TZ (falling back to
// time.Local when unset or unrecognized) under localZoneMu.
func refreshLocalLocation() *time.Location {
	var loc *time.Location
	if tz, ok := os.LookupEnv("TZ"); ok {
		tzName := strings.TrimPrefix(tz, ":")
		switch tzName {
		case "", "UTC", "GMT", "UTC0", "GMT0":
			loc = time.UTC
		default:
			if loaded, err := time.LoadLocation(tzName); err == nil {
				loc = loaded
			}
		}
	}
	if loc == nil {
		loc = time.Local
	}
	localZoneMu.Lock()
	fythonLocalZone = loc
	localZoneMu.Unlock()
	return loc
}

var startTime = time.Now()

var (
	structTimeType *val.PyType
	structTimeOnce sync.Once
)

var structTimeFields = [...]string{
	"tm_year", "tm_mon", "tm_mday", "tm_hour", "tm_min",
	"tm_sec", "tm_wday", "tm_yday", "tm_isdst",
}

// initStructTimeType creates time.struct_time as a tuple subclass.
// Instances are *val.PyTuple values with Header.Type retargeted, so
// isinstance(st, tuple), indexing, slicing, unpacking, equality and
// -race checkptr behavior are natively tuple-correct. Named fields
// live in the tuple Attrs dict (same pattern as sys.version_info).
func initStructTimeType() {
	structTimeOnce.Do(func() {
		t := val.MustNewType("struct_time", []*val.PyType{val.TupleType}, nil)
		t.Dict.Set(val.InternString("__module__"), val.InternString("time"))
		t.Dict.Set(val.InternString("n_fields"), val.Int64Val(11))
		t.Dict.Set(val.InternString("n_sequence_fields"), val.Int64Val(9))
		t.Dict.Set(val.InternString("n_unnamed_fields"), val.Int64Val(0))
		t.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.NewStringVal(structTimeRepr(args[0]))
		}))
		t.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			pa := posArgs(args, kwnames)
			start := 0
			if len(pa) > 0 && pa[0].IsType() {
				start = 1
			}
			if len(pa)-start < 1 || len(pa)-start > 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, fmt.Sprintf("structseq() takes at most 2 arguments (%d given)", len(pa)-start)))
				return val.NoneVal()
			}
			items := val.ExtractIterableItems(ctx, pa[start])
			if ctx.HasException() {
				return val.NoneVal()
			}
			if len(items) != 9 {
				ctx.Raise(val.NewException(val.TypeErrorType, fmt.Sprintf("time.struct_time() takes an at least 9-sequence (%d-sequence given)", len(items))))
				return val.NoneVal()
			}
			vals9 := make([]int64, 9)
			for i, it := range items {
				n, ok := intOf(ctx, it)
				if !ok {
					ctx.Raise(val.NewException(val.TypeErrorType, "time.struct_time() members must be integers"))
					return val.NoneVal()
				}
				vals9[i] = n
			}
			zone, gmtoff := val.NoneVal(), val.NoneVal()
			setExtra := false
			if len(pa)-start > 1 {
				dv := pa[start+1]
				if !dv.IsNone() && !dv.IsDict() {
					ctx.Raise(val.NewException(val.TypeErrorType, "time.struct_time() dict argument must be a dict"))
					return val.NoneVal()
				}
				if dv.IsDict() {
					setExtra = true
					if zv, ok := dv.AsDict().Get(val.InternString("tm_zone")); ok {
						if !zv.IsNone() {
							if !zv.IsAnyString() {
								ctx.Raise(val.NewException(val.TypeErrorType, "tm_zone must be a string"))
								return val.NoneVal()
							}
							zone = val.NewStringVal(zv.AsString())
						}
					}
					if gv, ok := dv.AsDict().Get(val.InternString("tm_gmtoff")); ok {
						if !gv.IsNone() {
							n, ok := intOf(ctx, gv)
							if !ok {
								ctx.Raise(val.NewException(val.TypeErrorType, "tm_gmtoff must be an integer"))
								return val.NoneVal()
							}
							gmtoff = val.Int64Val(n)
						}
					}
				}
			}
			return newStructTimeVal(vals9, zone, gmtoff, setExtra)
		}
		t.InvalidateVersion()
		structTimeType = t
	})
}

// newStructTimeVal builds a time.struct_time from 9 field values.
// tm_zone/tm_gmtoff are always present (defaulting to None).
func newStructTimeVal(vals9 []int64, zone, gmtoff val.Value, setExtra bool) val.Value {
	initStructTimeType()
	items := make([]val.Value, 9)
	for i, n := range vals9 {
		items[i] = val.Int64Val(n)
	}
	tup := val.NewTupleVal(items...)
	pt := tup.AsTuple()
	pt.Header.Type = structTimeType
	attrs := val.NewDictVal(16).AsDict()
	for i, name := range structTimeFields {
		attrs.Set(val.InternString(name), val.Int64Val(vals9[i]))
	}
	if !setExtra {
		zone, gmtoff = val.NoneVal(), val.NoneVal()
	}
	attrs.Set(val.InternString("tm_zone"), zone)
	attrs.Set(val.InternString("tm_gmtoff"), gmtoff)
	pt.Attrs = attrs
	return tup
}

func structTimeRepr(v val.Value) string {
	var b strings.Builder
	b.WriteString("time.struct_time(")
	tup := v.AsTuple()
	get := func(i int) int64 {
		if i < len(tup.Items) && tup.Items[i].IsInt64() {
			return tup.Items[i].AsInt64()
		}
		return 0
	}
	for i, name := range structTimeFields {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(name + "=" + itoa(int(get(i))))
	}
	b.WriteString(")")
	return b.String()
}

func (e *Engine) createTimeModule() val.Value {
	modVal := val.NewModuleVal("time", "")
	mod := modVal.AsModule()

	mod.Dict.Set(val.InternString("time"), val.NewBuiltinFuncVal("time", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		now := time.Now()
		sec := float64(now.UnixNano()) / 1e9
		return val.Float64Val(sec)
	}))

	mod.Dict.Set(val.InternString("time_ns"), val.NewBuiltinFuncVal("time_ns", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.Int64Val(time.Now().UnixNano())
	}))

	mod.Dict.Set(val.InternString("sleep"), val.NewBuiltinFuncVal("sleep", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "sleep() takes exactly one argument"))
			return val.NoneVal()
		}
		secs, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if secs > 0 {
			d := time.Duration(secs * float64(time.Second))
			if vm, ok := ctx.VM.(*VM); ok && vm.engine.signals.owner.Load() == vm {
				vm.sleepInterruptibly(d)
			} else {
				time.Sleep(d)
			}
		}
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("monotonic"), val.NewBuiltinFuncVal("monotonic", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		elapsed := time.Since(startTime)
		return val.Float64Val(elapsed.Seconds())
	}))

	mod.Dict.Set(val.InternString("monotonic_ns"), val.NewBuiltinFuncVal("monotonic_ns", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		elapsed := time.Since(startTime)
		return val.Int64Val(elapsed.Nanoseconds())
	}))

	mod.Dict.Set(val.InternString("perf_counter"), val.NewBuiltinFuncVal("perf_counter", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		elapsed := time.Since(startTime)
		return val.Float64Val(elapsed.Seconds())
	}))

	mod.Dict.Set(val.InternString("perf_counter_ns"), val.NewBuiltinFuncVal("perf_counter_ns", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		elapsed := time.Since(startTime)
		return val.Int64Val(elapsed.Nanoseconds())
	}))

	parseTimeArg := func(ctx *val.ExecContext, args []val.Value) (time.Time, bool) {
		if len(args) == 0 || args[0].IsNone() {
			return time.Now(), true
		}
		secs, ok := toFloat(ctx, args[0])
		if !ok {
			return time.Time{}, false
		}
		secInt := int64(secs)
		nsec := int64((secs - float64(secInt)) * 1e9)
		return time.Unix(secInt, nsec), true
	}

	timeToStructTime := func(t time.Time) val.Value {
		yday := t.YearDay()
		wday := int(t.Weekday()-1+7) % 7 // Monday = 0
		isdst := int64(0)
		loc := t.Location()
		if loc != time.UTC {
			_, offJan := time.Date(t.Year(), time.January, 1, 0, 0, 0, 0, loc).Zone()
			_, offJul := time.Date(t.Year(), time.July, 1, 0, 0, 0, 0, loc).Zone()
			_, offNow := t.Zone()
			stdOff := min(offJan, offJul)
			if offNow != stdOff {
				isdst = 1
			}
		}
		vals9 := []int64{
			int64(t.Year()), int64(t.Month()), int64(t.Day()),
			int64(t.Hour()), int64(t.Minute()), int64(t.Second()),
			int64(wday), int64(yday), isdst,
		}
		name, off := t.Zone()
		return newStructTimeVal(vals9, val.NewStringVal(name), val.Int64Val(int64(off)), true)
	}

	mod.Dict.Set(val.InternString("localtime"), val.NewModuleFuncVal("localtime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		t, ok := parseTimeArg(ctx, args)
		if !ok {
			return val.NoneVal()
		}
		return timeToStructTime(t.In(currentLocalLocation()))
	}))

	mod.Dict.Set(val.InternString("gmtime"), val.NewModuleFuncVal("gmtime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		t, ok := parseTimeArg(ctx, args)
		if !ok {
			return val.NoneVal()
		}
		return timeToStructTime(t.UTC())
	}))

	mod.Dict.Set(val.InternString("strftime"), val.NewModuleFuncVal("strftime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		idx := 0
		if len(pa) > 0 && pa[0].IsType() {
			idx = 1
		}
		if len(pa)-idx < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "strftime() takes at least 1 argument"))
			return val.NoneVal()
		}
		if !pa[idx].IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "strftime() argument 1 must be str"))
			return val.NoneVal()
		}
		format := pa[idx].AsString()
		var vals []int64
		if len(pa)-idx >= 2 {
			tup := pa[idx+1]
			if tup.IsTuple() {
				for _, it := range tup.AsTuple().Items {
					if it.IsInt64() {
						vals = append(vals, it.AsInt64())
					} else {
						vals = append(vals, 0)
					}
				}
			}
		}
		if len(vals) < 9 {
			now := time.Now()
			vals = []int64{int64(now.Year()), int64(now.Month()), int64(now.Day()), int64(now.Hour()), int64(now.Minute()), int64(now.Second()), 0, 0, 0}
		}
		year, mon, day := int(vals[0]), int(vals[1]), int(vals[2])
		hour, min, sec := int(vals[3]), int(vals[4]), int(vals[5])
		var sb strings.Builder
		for i := 0; i < len(format); i++ {
			if format[i] != '%' || i+1 >= len(format) {
				sb.WriteByte(format[i])
				continue
			}
			i++
			switch format[i] {
			case 'Y':
				fmt.Fprintf(&sb, "%04d", year)
			case 'm':
				fmt.Fprintf(&sb, "%02d", mon)
			case 'd':
				fmt.Fprintf(&sb, "%02d", day)
			case 'H':
				fmt.Fprintf(&sb, "%02d", hour)
			case 'M':
				fmt.Fprintf(&sb, "%02d", min)
			case 'S':
				fmt.Fprintf(&sb, "%02d", sec)
			case '%':
				sb.WriteByte('%')
			default:
				sb.WriteByte('%')
				sb.WriteByte(format[i])
			}
		}
		return val.NewStringVal(sb.String())
	}))

	mod.Dict.Set(val.InternString("strptime"), val.NewBuiltinFuncVal("strptime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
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
		t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
		w := (int(t.Weekday()) + 6) % 7
		isdst := int64(f.tzIdx)
		vals9 := []int64{int64(y), int64(mo), int64(d), int64(f.hour), int64(f.minute), int64(f.second), int64(w), int64(t.YearDay()), isdst}
		zone, gmtoff := val.NoneVal(), val.NoneVal()
		if f.hasTzname {
			zone = val.NewStringVal(f.tzname)
		}
		if f.gmtoff != nil {
			gmtoff = val.Int64Val(*f.gmtoff)
		}
		return newStructTimeVal(vals9, zone, gmtoff, true)
	}))

	// readTimeFields extracts the nine integer fields of a struct_time / tuple.
	readTimeFields := func(ctx *val.ExecContext, v val.Value) ([]int64, bool) {
		items := val.ExtractIterableItems(ctx, v)
		if ctx.HasException() {
			return nil, false
		}
		if len(items) != 9 {
			ctx.Raise(val.NewException(val.TypeErrorType, "Tuple or struct_time argument required"))
			return nil, false
		}
		out := make([]int64, 9)
		for i := range out {
			n, ok := intOf(ctx, items[i])
			if !ok {
				ctx.Raise(val.NewException(val.TypeErrorType, "time tuple members must be integers"))
				return nil, false
			}
			out[i] = n
		}
		return out, true
	}

	mod.Dict.Set(val.InternString("mktime"), val.NewBuiltinFuncVal("mktime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) != 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "mktime() takes exactly one argument"))
			return val.NoneVal()
		}
		f, ok := readTimeFields(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		loc := currentLocalLocation()
		t := time.Date(int(f[0]), time.Month(f[1]), int(f[2]), int(f[3]), int(f[4]), int(f[5]), 0, loc)
		return val.Float64Val(float64(t.Unix()) + float64(t.Nanosecond())/1e9)
	}))

	mod.Dict.Set(val.InternString("asctime"), val.NewBuiltinFuncVal("asctime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		var f []int64
		if len(args) > 0 && !args[0].IsNone() {
			var ok bool
			f, ok = readTimeFields(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			if f[1] < 1 || f[1] > 12 {
				ctx.Raise(val.NewValueError("month out of range"))
				return val.NoneVal()
			}
			if f[2] < 1 || f[2] > 31 {
				ctx.Raise(val.NewValueError("day of month out of range"))
				return val.NoneVal()
			}
			if f[3] < 0 || f[3] > 23 {
				ctx.Raise(val.NewValueError("hour out of range"))
				return val.NoneVal()
			}
			if f[4] < 0 || f[4] > 59 {
				ctx.Raise(val.NewValueError("minute out of range"))
				return val.NoneVal()
			}
			if f[5] < 0 || f[5] > 61 {
				ctx.Raise(val.NewValueError("seconds out of range"))
				return val.NoneVal()
			}
			if f[6] < 0 || f[6] > 6 {
				ctx.Raise(val.NewValueError("day of week out of range"))
				return val.NoneVal()
			}
		} else {
			f = localTimeFields(time.Now().In(currentLocalLocation()))
		}
		return val.NewStringVal(formatASCIITime(f))
	}))

	mod.Dict.Set(val.InternString("ctime"), val.NewBuiltinFuncVal("ctime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		loc := currentLocalLocation()
		t := time.Now().In(loc)
		if len(args) > 0 && !args[0].IsNone() {
			secs, ok := toFloat(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			secInt := int64(secs)
			t = time.Unix(secInt, int64((secs-float64(secInt))*1e9)).In(loc)
		}
		return val.NewStringVal(formatASCIITime(localTimeFields(t)))
	}))

	// tzset() reloads the timezone from $TZ into Fython's synchronized local
	// timezone state without mutating Go's global time.Local (safe under -race).
	mod.Dict.Set(val.InternString("tzset"), val.NewBuiltinFuncVal("tzset", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		loc := refreshLocalLocation()
		now := time.Now().In(loc)
		jan := time.Date(now.Year(), time.January, 1, 0, 0, 0, 0, loc)
		jul := time.Date(now.Year(), time.July, 1, 0, 0, 0, 0, loc)
		janName, janOff := jan.Zone()
		julName, julOff := jul.Zone()
		stdName, stdOff, dstName, dstOff, hasDST := janName, janOff, julName, julOff, 0
		if janOff != julOff {
			hasDST = 1
			if julOff < janOff {
				stdName, stdOff, dstName, dstOff = julName, julOff, janName, janOff
			}
		} else {
			dstName, dstOff = stdName, stdOff
		}
		mod.Dict.Set(val.InternString("timezone"), val.Int64Val(int64(-stdOff)))
		mod.Dict.Set(val.InternString("altzone"), val.Int64Val(int64(-dstOff)))
		mod.Dict.Set(val.InternString("daylight"), val.Int64Val(int64(hasDST)))
		mod.Dict.Set(val.InternString("tzname"), val.NewTupleVal(val.NewStringVal(stdName), val.NewStringVal(dstName)))
		return val.NoneVal()
	}))

	initStructTimeType()
	mod.Dict.Set(val.InternString("struct_time"), val.TypeVal(structTimeType))

	return modVal
}

// localTimeFields returns the nine struct_time fields of t in its own location.
func localTimeFields(t time.Time) []int64 {
	wday := (int(t.Weekday()) + 6) % 7 // Monday = 0
	_, offset := t.Zone()
	isdst := int64(0)
	if loc := t.Location(); loc != time.UTC {
		_, jan := time.Date(t.Year(), time.January, 1, 0, 0, 0, 0, loc).Zone()
		_, jul := time.Date(t.Year(), time.July, 1, 0, 0, 0, 0, loc).Zone()
		if offset != min(jan, jul) {
			isdst = 1
		}
	}
	return []int64{
		int64(t.Year()), int64(t.Month()), int64(t.Day()),
		int64(t.Hour()), int64(t.Minute()), int64(t.Second()),
		int64(wday), int64(t.YearDay()), isdst,
	}
}

var asciiWdayNames = [...]string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}
var asciiMonNames = [...]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}

// formatASCIITime renders the nine-field tuple as CPython's asctime string,
// e.g. "Sun Jun 20 23:21:05 1993" (day space-padded to two columns).
func formatASCIITime(f []int64) string {
	wday := int(f[6]) % 7
	if wday < 0 {
		wday += 7
	}
	mon := int(f[1]) - 1
	monName := "???"
	if mon >= 0 && mon < len(asciiMonNames) {
		monName = asciiMonNames[mon]
	}
	return fmt.Sprintf("%s %s %2d %02d:%02d:%02d %04d",
		asciiWdayNames[wday], monName, f[2], f[3], f[4], f[5], f[0])
}
