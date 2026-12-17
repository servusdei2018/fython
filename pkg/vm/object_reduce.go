package vm

import (
	"strconv"
	"sync"

	"github.com/servusdei2018/fython/pkg/val"
)

var objectReduceOnce sync.Once

func lookupUserMethod(tp *val.PyType, name val.Value) (val.Value, bool) {
	if tp == nil {
		return val.Value{}, false
	}
	fn, owner, ok := tp.LookupMRO(name)
	if !ok || owner == nil || owner == val.ObjectType || fn.HeaderPtr() == nil || fn.IsNone() || fn.IsUnbound() {
		return val.Value{}, false
	}
	return fn, true
}

func copyDictEntries(src *val.PyDict) val.Value {
	if src == nil || src.Len() == 0 {
		return val.NoneVal()
	}
	out := val.NewDictVal(src.Len()).AsDict()
	for _, e := range src.ActiveEntries() {
		if e.Key.IsUnbound() {
			continue
		}
		out.Set(e.Key, e.Value)
	}
	if out.Len() == 0 {
		return val.NoneVal()
	}
	return val.DictVal(out)
}

func containerSubclassAttrs(obj val.Value) val.Value {
	var attrs *val.PyDict
	switch obj.Kind() {
	case val.KindList:
		attrs = obj.AsList().Attrs
	case val.KindDict:
		attrs = obj.AsDict().Attrs
	case val.KindTuple:
		attrs = obj.AsTuple().Attrs
	}
	return copyDictEntries(attrs)
}

func instanceAttrsState(inst *val.PyInstance, skipPrim bool, primName val.Value) val.Value {
	if inst == nil || inst.Shape == nil {
		return val.NoneVal()
	}
	var d *val.PyDict
	for _, a := range inst.Shape.Attrs {
		if skipPrim && a.Name == primName {
			continue
		}
		v, ok := inst.GetSlot(a.Index)
		if !ok || v.IsUnbound() {
			continue
		}
		if d == nil {
			d = val.NewDictVal(len(inst.Shape.Attrs)).AsDict()
		}
		d.Set(a.Name, v)
	}
	if d == nil || d.Len() == 0 {
		return val.NoneVal()
	}
	return val.DictVal(d)
}

func installObjectGetStateReduce() {
	objectReduceOnce.Do(func() {
		reduceExName := val.InternString("__reduce_ex__")
		getStateName := val.InternString("__getstate__")
		reduceName := val.InternString("__reduce__")
		getNewArgsName := val.InternString("__getnewargs__")
		getNewArgsExName := val.InternString("__getnewargs_ex__")
		primName := val.InternString("\x00prim")
		orig, ok := val.ObjectType.Dict.Get(reduceExName)
		if !ok || orig.HeaderPtr() == nil || !orig.IsBuiltinFunc() {
			return
		}
		base := orig
		val.ObjectType.Dict.Set(reduceExName, val.NewBuiltinFuncVal("object.__reduce_ex__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 || args[0].Type() == nil {
				return base.AsBuiltinFunc().Fn(ctx, base, args, kwnames)
			}
			self := args[0]
			tp := self.Type()
			if _, customReduce := lookupUserMethod(tp, reduceName); customReduce {
				return base.AsBuiltinFunc().Fn(ctx, base, args, kwnames)
			}

			var customState val.Value
			hasCustomState := false
			if fn, ok := lookupUserMethod(tp, getStateName); ok {
				customState = ctx.Invoke1(fn, self)
				if ctx.HasException() {
					return val.NoneVal()
				}
				hasCustomState = true
			}

			var extraArgs []val.Value
			hasExtraArgs := false
			if fn, ok := lookupUserMethod(tp, getNewArgsExName); ok {
				r := ctx.Invoke1(fn, self)
				if ctx.HasException() {
					return val.NoneVal()
				}
				if r.IsTuple() && len(r.AsTuple().Items) == 2 {
					argsVal := r.AsTuple().Items[0]
					kwargsVal := r.AsTuple().Items[1]
					emptyKwargs := kwargsVal.IsNone() || (kwargsVal.IsDict() && kwargsVal.AsDict().Len() == 0)
					if argsVal.IsTuple() && emptyKwargs {
						extraArgs = append([]val.Value(nil), argsVal.AsTuple().Items...)
						hasExtraArgs = true
					}
				}
			} else if fn, ok := lookupUserMethod(tp, getNewArgsName); ok {
				r := ctx.Invoke1(fn, self)
				if ctx.HasException() {
					return val.NoneVal()
				}
				if r.IsTuple() {
					extraArgs = append([]val.Value(nil), r.AsTuple().Items...)
					hasExtraArgs = true
				}
			}

			baseRes := base.AsBuiltinFunc().Fn(ctx, base, args, kwnames)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if !baseRes.IsTuple() || len(baseRes.AsTuple().Items) < 2 {
				return baseRes
			}
			baseItems := baseRes.AsTuple().Items
			newObjFn := baseItems[0]
			baseArgs := baseItems[1]

			primVal := val.UnboundVal()
			hasPrim := false
			if self.IsInstance() {
				if pv, ok := self.AsInstance().GetAttr(primName); ok && !pv.IsUnbound() {
					primVal = pv
					hasPrim = true
				}
			}
			isListSub := self.Kind() == val.KindList && tp != val.ListType
			isDictSub := self.Kind() == val.KindDict && tp != val.DictType
			isTupleSub := self.Kind() == val.KindTuple && tp != val.TupleType
			special := hasPrim || isListSub || isDictSub || isTupleSub
			if !special {
				if !hasCustomState && !hasExtraArgs {
					return baseRes
				}
				argsTuple := baseArgs
				if hasExtraArgs {
					items := make([]val.Value, 0, 1+len(extraArgs))
					items = append(items, val.TypeVal(tp))
					items = append(items, extraArgs...)
					argsTuple = val.NewTupleVal(items...)
				}
				stateVal := val.NoneVal()
				if len(baseItems) >= 3 {
					stateVal = baseItems[2]
				}
				if hasCustomState {
					stateVal = customState
				}
				return val.NewTupleVal(newObjFn, argsTuple, stateVal)
			}

			var stateVal val.Value
			switch {
			case hasCustomState:
				stateVal = customState
			case hasPrim:
				stateVal = instanceAttrsState(self.AsInstance(), true, primName)
			default:
				stateVal = containerSubclassAttrs(self)
			}

			var argsTuple val.Value
			switch {
			case hasExtraArgs:
				items := make([]val.Value, 0, 1+len(extraArgs))
				items = append(items, val.TypeVal(tp))
				items = append(items, extraArgs...)
				argsTuple = val.NewTupleVal(items...)
			case hasPrim:
				argsTuple = val.NewTupleVal(val.TypeVal(tp), primVal)
			case isTupleSub:
				items := append([]val.Value(nil), self.AsTuple().Items...)
				argsTuple = val.NewTupleVal(val.TypeVal(tp), val.NewTupleVal(items...))
			default:
				argsTuple = val.NewTupleVal(val.TypeVal(tp))
			}

			var listItems val.Value
			var dictItems val.Value
			if isListSub {
				items := append([]val.Value(nil), self.AsList().Items...)
				listItems = val.NewListVal(items...)
			} else if isDictSub {
				entries := self.AsDict().ActiveEntries()
				pairs := make([]val.Value, 0, len(entries))
				for _, e := range entries {
					if e.Key.IsUnbound() {
						continue
					}
					pairs = append(pairs, val.NewTupleVal(e.Key, e.Value))
				}
				dictItems = val.NewListVal(pairs...)
			}

			if listItems.HeaderPtr() != nil || dictItems.HeaderPtr() != nil {
				li := val.NoneVal()
				if listItems.HeaderPtr() != nil {
					li = listItems
				}
				di := val.NoneVal()
				if dictItems.HeaderPtr() != nil {
					di = dictItems
				}
				return val.NewTupleVal(newObjFn, argsTuple, stateVal, li, di)
			}
			return val.NewTupleVal(newObjFn, argsTuple, stateVal)
		}))
	})
}

var unicodeDecodeStrOnce sync.Once

func installUnicodeDecodeErrorStr() {
	unicodeDecodeStrOnce.Do(func() {
		strName := val.InternString("__str__")
		encName := val.InternString("encoding")
		reasonName := val.InternString("reason")
		startName := val.InternString("start")
		endName := val.InternString("end")
		objName := val.InternString("object")
		val.UnicodeDecodeErrorType.Dict.Set(strName, val.NewBuiltinFuncVal("UnicodeDecodeError.__str__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 || !args[0].IsInstance() {
				return val.NewStringVal("")
			}
			inst := args[0].AsInstance()
			enc := "ascii"
			if v, ok := inst.GetAttr(encName); ok && v.IsAnyString() {
				enc = v.AsString()
			}
			reason := "ordinal not in range(128)"
			if v, ok := inst.GetAttr(reasonName); ok && v.IsAnyString() {
				reason = v.AsString()
			}
			start := int64(0)
			if v, ok := inst.GetAttr(startName); ok && v.IsInt64() {
				start = v.AsInt64()
			}
			end := start
			if v, ok := inst.GetAttr(endName); ok && v.IsInt64() {
				end = v.AsInt64()
			}
			var data []byte
			if v, ok := inst.GetAttr(objName); ok {
				switch {
				case v.IsBytes():
					data = v.AsBytes().Data
				case v.IsByteArray():
					data = v.AsByteArray().Data
				case v.IsMemoryView():
					data = v.AsMemoryView().Buf
				}
			}
			if end-start > 1 {
				return val.NewStringVal("'" + enc + "' codec can't decode bytes in position " + strconv.FormatInt(start, 10) + "-" + strconv.FormatInt(end-1, 10) + ": " + reason)
			}
			var b byte
			if start >= 0 && start < int64(len(data)) {
				b = data[start]
			}
			return val.NewStringVal("'" + enc + "' codec can't decode byte 0x" + hexByte(b) + " in position " + strconv.FormatInt(start, 10) + ": " + reason)
		}))
		val.UnicodeDecodeErrorType.SyncDunderSlots()
	})
}

func hexByte(b byte) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[b>>4], digits[b&0xf]})
}
