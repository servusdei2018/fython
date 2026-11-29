package vm

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/servusdei2018/fython/pkg/val"
)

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

	mod.Dict.Set(val.InternString("localtime"), val.NewBuiltinFuncVal("localtime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		t, ok := parseTimeArg(ctx, args)
		if !ok {
			return val.NoneVal()
		}
		return timeToStructTime(t.Local())
	}))

	mod.Dict.Set(val.InternString("gmtime"), val.NewBuiltinFuncVal("gmtime", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		t, ok := parseTimeArg(ctx, args)
		if !ok {
			return val.NoneVal()
		}
		return timeToStructTime(t.UTC())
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

	initStructTimeType()
	mod.Dict.Set(val.InternString("struct_time"), val.TypeVal(structTimeType))

	return modVal
}
