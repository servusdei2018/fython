package vm

import (
	"crypto/subtle"
	"strings"
	"sync"

	"github.com/servusdei2018/fython/pkg/val"
)

type pyItemGetter struct {
	inst  val.PyInstance
	items []val.Value
}

type pyAttrGetter struct {
	inst  val.PyInstance
	attrs []string
}

type pyMethodCaller struct {
	inst    val.PyInstance
	name    string
	args    []val.Value
	kwnames []val.Value
}

var (
	itemgetterType    *val.PyType
	attrgetterType    *val.PyType
	methodcallerType  *val.PyType
	operatorTypesOnce sync.Once
)

func initOperatorTypes() {
	operatorTypesOnce.Do(func() {
		itemgetterType = val.MustNewType("itemgetter", []*val.PyType{val.ObjectType}, nil)
		itemgetterType.Dict.Set(val.InternString("__module__"), val.InternString("operator"))
		itemgetterType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if callable.IsType() {
				if len(args) == 0 {
					ctx.Raise(val.NewException(val.TypeErrorType, "itemgetter needs at least 1 item"))
					return val.NoneVal()
				}
				ig := &pyItemGetter{
					inst: val.PyInstance{
						Header: val.ObjectHeader{Kind: val.KindInstance, Type: itemgetterType},
						Shape:  itemgetterType.RootShape,
					},
					items: append([]val.Value(nil), args...),
				}
				return val.ObjectVal(&ig.inst.Header)
			}
			self := callable
			if self.IsBuiltinFunc() && len(args) > 0 {
				self = args[0]
				args = args[1:]
			}
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "expected 1 argument"))
				return val.NoneVal()
			}
			ig := (*pyItemGetter)(val.AsPointer(self))
			if len(ig.items) == 1 {
				return val.GetItemCtx(ctx, args[0], ig.items[0])
			}
			var buf [4]val.Value
			var res []val.Value
			if len(ig.items) <= len(buf) {
				res = buf[:len(ig.items)]
			} else {
				res = make([]val.Value, len(ig.items))
			}
			for i, it := range ig.items {
				res[i] = val.GetItemCtx(ctx, args[0], it)
			}
			return val.NewTupleFromSlice(res)
		}
		itemgetterType.Dict.Set(val.InternString("__call__"), val.NewBuiltinFuncVal("__call__", itemgetterType.Slots.TpCall))

		attrgetterType = val.MustNewType("attrgetter", []*val.PyType{val.ObjectType}, nil)
		attrgetterType.Dict.Set(val.InternString("__module__"), val.InternString("operator"))
		attrgetterType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if callable.IsType() {
				if len(args) == 0 {
					ctx.Raise(val.NewException(val.TypeErrorType, "attrgetter needs at least 1 attribute"))
					return val.NoneVal()
				}
				attrs := make([]string, len(args))
				for i, a := range args {
					attrs[i] = a.AsString()
				}
				ag := &pyAttrGetter{
					inst: val.PyInstance{
						Header: val.ObjectHeader{Kind: val.KindInstance, Type: attrgetterType},
						Shape:  attrgetterType.RootShape,
					},
					attrs: attrs,
				}
				return val.ObjectVal(&ag.inst.Header)
			}
			self := callable
			if self.IsBuiltinFunc() && len(args) > 0 {
				self = args[0]
				args = args[1:]
			}
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "expected 1 argument"))
				return val.NoneVal()
			}
			ag := (*pyAttrGetter)(val.AsPointer(self))
			resolveAttr := func(subCtx *val.ExecContext, obj val.Value, attr string) val.Value {
				parts := strings.Split(attr, ".")
				curr := obj
				for _, p := range parts {
					v, ok := vmGetAttrSafe(subCtx, curr, p)
					if !ok {
						if subCtx != nil && subCtx.HasException() {
							return val.NoneVal()
						}
						subCtx.Raise(val.NewException(val.AttributeErrorType, "'"+curr.Type().Name+"' object has no attribute '"+p+"'"))
						return val.NoneVal()
					}
					curr = v
				}
				return curr
			}
			if len(ag.attrs) == 1 {
				return resolveAttr(ctx, args[0], ag.attrs[0])
			}
			res := make([]val.Value, len(ag.attrs))
			for i, at := range ag.attrs {
				res[i] = resolveAttr(ctx, args[0], at)
			}
			return val.NewTupleVal(res...)
		}
		attrgetterType.Dict.Set(val.InternString("__call__"), val.NewBuiltinFuncVal("__call__", attrgetterType.Slots.TpCall))

		methodcallerType = val.MustNewType("methodcaller", []*val.PyType{val.ObjectType}, nil)
		methodcallerType.Dict.Set(val.InternString("__module__"), val.InternString("operator"))
		methodcallerType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if callable.IsType() {
				if len(args) == 0 {
					ctx.Raise(val.NewException(val.TypeErrorType, "methodcaller needs a method name"))
					return val.NoneVal()
				}
				mc := &pyMethodCaller{
					inst: val.PyInstance{
						Header: val.ObjectHeader{Kind: val.KindInstance, Type: methodcallerType},
						Shape:  methodcallerType.RootShape,
					},
					name:    args[0].AsString(),
					args:    append([]val.Value(nil), args[1:]...),
					kwnames: append([]val.Value(nil), kwnames...),
				}
				return val.ObjectVal(&mc.inst.Header)
			}
			self := callable
			if self.IsBuiltinFunc() && len(args) > 0 {
				self = args[0]
				args = args[1:]
			}
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "expected 1 argument"))
				return val.NoneVal()
			}
			mc := (*pyMethodCaller)(val.AsPointer(self))
			method, ok := vmGetAttrSafe(ctx, args[0], mc.name)
			if !ok {
				if ctx != nil && ctx.HasException() {
					return val.NoneVal()
				}
				ctx.Raise(val.NewException(val.AttributeErrorType, "'"+args[0].Type().Name+"' object has no attribute '"+mc.name+"'"))
				return val.NoneVal()
			}
			return ctx.Call(method, mc.args, mc.kwnames)
		}
		methodcallerType.Dict.Set(val.InternString("__call__"), val.NewBuiltinFuncVal("__call__", methodcallerType.Slots.TpCall))
	})
}

func (e *Engine) createOperatorModule() val.Value {
	modVal := val.NewModuleVal("_operator", "")
	mod := modVal.AsModule()

	set := func(name string, fn val.VectorcallFunc) {
		mod.Dict.Set(val.InternString(name), val.NewModuleFuncVal(name, fn))
	}

	// Arithmetic
	set("add", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.AddCtx(ctx, args[0], args[1])
	})
	set("sub", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.SubCtx(ctx, args[0], args[1])
	})
	set("mul", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.MulCtx(ctx, args[0], args[1])
	})
	set("matmul", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.MatMul(ctx, args[0], args[1])
	})
	set("truediv", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.TrueDivCtx(ctx, args[0], args[1])
	})
	set("floordiv", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.FloorDivCtx(ctx, args[0], args[1])
	})
	set("mod", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.ModCtx(ctx, args[0], args[1])
	})
	set("pow", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.PowCtx(ctx, args[0], args[1])
	})
	set("neg", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.SubCtx(ctx, val.Int64Val(0), args[0])
	})
	set("pos", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return args[0]
	})
	mod.Dict.Set(val.InternString("abs"), val.BuiltinAbsVal)

	// Bitwise
	mod.Dict.Set(val.InternString("and_"), val.NewBuiltinFuncVal("and_", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BitAnd(ctx, args[0], args[1])
	}))
	mod.Dict.Set(val.InternString("or_"), val.NewBuiltinFuncVal("or_", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BitOr(ctx, args[0], args[1])
	}))
	mod.Dict.Set(val.InternString("xor"), val.NewBuiltinFuncVal("xor", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BitXor(ctx, args[0], args[1])
	}))
	mod.Dict.Set(val.InternString("invert"), val.NewBuiltinFuncVal("invert", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.Invert(ctx, args[0])
	}))
	mod.Dict.Set(val.InternString("inv"), mod.Dict.Entries[len(mod.Dict.Entries)-1].Value)
	mod.Dict.Set(val.InternString("lshift"), val.NewBuiltinFuncVal("lshift", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.LShift(ctx, args[0], args[1])
	}))
	mod.Dict.Set(val.InternString("rshift"), val.NewBuiltinFuncVal("rshift", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.RShift(ctx, args[0], args[1])
	}))

	// Truth / Logic
	mod.Dict.Set(val.InternString("not_"), val.NewBuiltinFuncVal("not_", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(!args[0].IsTruthy())
	}))
	mod.Dict.Set(val.InternString("truth"), val.NewBuiltinFuncVal("truth", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(args[0].IsTruthy())
	}))
	mod.Dict.Set(val.InternString("is_"), val.NewBuiltinFuncVal("is_", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(args[0].HeaderPtr() == args[1].HeaderPtr())
	}))
	mod.Dict.Set(val.InternString("is_not"), val.NewBuiltinFuncVal("is_not", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(args[0].HeaderPtr() != args[1].HeaderPtr())
	}))
	mod.Dict.Set(val.InternString("is_none"), val.NewBuiltinFuncVal("is_none", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(args[0].IsNone())
	}))
	mod.Dict.Set(val.InternString("is_not_none"), val.NewBuiltinFuncVal("is_not_none", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(!args[0].IsNone())
	}))

	// Comparisons
	mod.Dict.Set(val.InternString("eq"), val.NewBuiltinFuncVal("eq", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.RichCompare(ctx, args[0], args[1], val.CmpEQ)
	}))
	mod.Dict.Set(val.InternString("ne"), val.NewBuiltinFuncVal("ne", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.RichCompare(ctx, args[0], args[1], val.CmpNEQ)
	}))
	mod.Dict.Set(val.InternString("lt"), val.NewBuiltinFuncVal("lt", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.RichCompare(ctx, args[0], args[1], val.CmpLT)
	}))
	mod.Dict.Set(val.InternString("le"), val.NewBuiltinFuncVal("le", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.RichCompare(ctx, args[0], args[1], val.CmpLTE)
	}))
	mod.Dict.Set(val.InternString("gt"), val.NewBuiltinFuncVal("gt", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.RichCompare(ctx, args[0], args[1], val.CmpGT)
	}))
	mod.Dict.Set(val.InternString("ge"), val.NewBuiltinFuncVal("ge", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.RichCompare(ctx, args[0], args[1], val.CmpGTE)
	}))

	// Sequence / Mapping
	mod.Dict.Set(val.InternString("getitem"), val.NewBuiltinFuncVal("getitem", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.GetItemCtx(ctx, args[0], args[1])
	}))
	mod.Dict.Set(val.InternString("setitem"), val.NewBuiltinFuncVal("setitem", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		val.SetItemCtx(ctx, args[0], args[1], args[2])
		return val.NoneVal()
	}))
	mod.Dict.Set(val.InternString("delitem"), val.NewBuiltinFuncVal("delitem", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if args[0].IsDict() {
			args[0].AsDict().Delete(args[1])
			return val.NoneVal()
		}
		if delFn, _, ok := args[0].Type().LookupMRO(nameDelitem); ok {
			return ctx.Invoke2(delFn, args[0], args[1])
		}
		ctx.Raise(val.NewException(val.TypeErrorType, "'delitem' unsupported on type"+args[0].Type().Name))
		return val.NoneVal()
	}))
	mod.Dict.Set(val.InternString("concat"), val.NewBuiltinFuncVal("concat", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.AddCtx(ctx, args[0], args[1])
	}))
	mod.Dict.Set(val.InternString("contains"), val.NewBuiltinFuncVal("contains", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		it := iterFor(ctx, args[0])
		for {
			v, ok := it.Next()
			if !ok {
				break
			}
			if val.RichCompare(ctx, v, args[1], val.CmpEQ).IsTruthy() {
				return val.BoolVal(true)
			}
		}
		return val.BoolVal(false)
	}))
	mod.Dict.Set(val.InternString("countOf"), val.NewBuiltinFuncVal("countOf", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		it := iterFor(ctx, args[0])
		count := int64(0)
		for {
			v, ok := it.Next()
			if !ok {
				break
			}
			if val.RichCompare(ctx, v, args[1], val.CmpEQ).IsTruthy() {
				count++
			}
		}
		return val.Int64Val(count)
	}))
	mod.Dict.Set(val.InternString("indexOf"), val.NewBuiltinFuncVal("indexOf", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		it := iterFor(ctx, args[0])
		idx := int64(0)
		for {
			v, ok := it.Next()
			if !ok {
				break
			}
			if val.RichCompare(ctx, v, args[1], val.CmpEQ).IsTruthy() {
				return val.Int64Val(idx)
			}
			idx++
		}
		ctx.Raise(val.NewException(val.ValueErrorType, "sequence.index(x): x not in sequence"))
		return val.NoneVal()
	}))

	// In-place operations: try the in-place dunder first, falling back to the
	// corresponding binary operation, and expose each under its own CPython name.
	inplaceOps := []struct {
		name   string
		dunder string
		src    string
	}{
		{"iadd", "__iadd__", "add"},
		{"isub", "__isub__", "sub"},
		{"imul", "__imul__", "mul"},
		{"imatmul", "__imatmul__", "matmul"},
		{"itruediv", "__itruediv__", "truediv"},
		{"ifloordiv", "__ifloordiv__", "floordiv"},
		{"imod", "__imod__", "mod"},
		{"ipow", "__ipow__", "pow"},
		{"iand", "__iand__", "and_"},
		{"ior", "__ior__", "or_"},
		{"ixor", "__ixor__", "xor"},
		{"ilshift", "__ilshift__", "lshift"},
		{"irshift", "__irshift__", "rshift"},
		{"iconcat", "__iconcat__", "concat"},
	}
	for _, spec := range inplaceOps {
		opName := spec.name
		dunderKey := val.InternString(spec.dunder)
		fallbackFn, _ := mod.Dict.Get(val.InternString(spec.src))
		fn := val.NewBuiltinFuncVal(opName, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, opName+" expected 2 arguments"))
				return val.NoneVal()
			}
			if tp := args[0].Type(); tp != nil {
				if m, _, ok := tp.LookupMRO(dunderKey); ok {
					res := ctx.Invoke2(m, args[0], args[1])
					if ctx.HasException() {
						return val.NoneVal()
					}
					if !res.IsNotImplemented() {
						return res
					}
				}
			}
			return ctx.Invoke2(fallbackFn, args[0], args[1])
		})
		mod.Dict.Set(val.InternString(opName), fn)
	}

	// CPython dunder aliases (operator.__add__, operator.__matmul__, etc.).
	dunderAliases := map[string]string{
		"abs": "abs", "add": "add", "and": "and_", "concat": "concat",
		"contains": "contains", "delitem": "delitem", "eq": "eq",
		"floordiv": "floordiv", "ge": "ge", "getitem": "getitem",
		"gt": "gt", "iadd": "iadd", "iand": "iand", "iconcat": "iconcat",
		"ifloordiv": "ifloordiv", "ilshift": "ilshift", "imatmul": "imatmul",
		"imod": "imod", "imul": "imul", "index": "index", "inv": "inv",
		"invert": "invert", "ior": "ior", "ipow": "ipow", "irshift": "irshift",
		"isub": "isub", "itruediv": "itruediv", "ixor": "ixor", "le": "le",
		"lshift": "lshift", "lt": "lt", "matmul": "matmul", "mod": "mod",
		"mul": "mul", "ne": "ne", "neg": "neg", "not": "not_", "or": "or_",
		"pos": "pos", "pow": "pow", "rshift": "rshift", "setitem": "setitem",
		"sub": "sub", "truediv": "truediv", "xor": "xor",
	}
	for dunder, src := range dunderAliases {
		if fn, ok := mod.Dict.Get(val.InternString(src)); ok {
			mod.Dict.Set(val.InternString("__"+dunder+"__"), fn)
		}
	}

	// index & length_hint
	mod.Dict.Set(val.InternString("index"), val.NewBuiltinFuncVal("index", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if args[0].IsInt64() {
			return args[0]
		}
		if idxFn, _, ok := args[0].Type().LookupMRO(nameIndex); ok {
			return ctx.Invoke1(idxFn, args[0])
		}
		ctx.Raise(val.NewException(val.TypeErrorType, "'index' expected integer"))
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("length_hint"), val.NewBuiltinFuncVal("length_hint", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || len(args) > 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "length_hint expected 1 or 2 arguments"))
			return val.NoneVal()
		}
		defVal := int64(0)
		if len(args) > 1 {
			switch {
			case args[1].IsInt64():
				defVal = args[1].AsInt64()
			case args[1].IsBool():
				if args[1].AsBool() {
					defVal = 1
				}
			default:
				ctx.Raise(val.NewException(val.TypeErrorType, "'"+args[1].Type().Name+"' object cannot be interpreted as an integer"))
				return val.NoneVal()
			}
		}
		obj := args[0]
		tp := obj.Type()
		if tp != nil && tp.Slots.SqLen != nil && !obj.IsInstance() {
			return val.Int64Val(tp.Slots.SqLen(ctx, obj))
		}
		if fn, _, ok := tp.LookupMRO(val.DunderLen); ok {
			res := ctx.Invoke1(fn, obj)
			if ctx.HasException() {
				if !ctx.ActiveException.IsNone() && val.IsSubclass(ctx.ActiveException.Type(), val.TypeErrorType) {
					ctx.ClearException()
				} else {
					return val.NoneVal()
				}
			} else if res.IsInt64() {
				return res
			}
		}
		if fn, _, ok := tp.LookupMRO(val.InternString("__length_hint__")); ok {
			res := ctx.Invoke1(fn, obj)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if res.IsNotImplemented() {
				return val.Int64Val(defVal)
			}
			if res.IsInt64() {
				if res.AsInt64() < 0 {
					ctx.Raise(val.NewException(val.ValueErrorType, "__length_hint__() should return >= 0"))
					return val.NoneVal()
				}
				return res
			}
			if res.IsBool() {
				if res.AsBool() {
					return val.Int64Val(1)
				}
				return val.Int64Val(0)
			}
			ctx.Raise(val.NewException(val.TypeErrorType, "__length_hint__ must be an integer, not "+res.Type().Name))
			return val.NoneVal()
		}
		return val.Int64Val(defVal)
	}))

	// _compare_digest(a, b)
	mod.Dict.Set(val.InternString("_compare_digest"), val.NewBuiltinFuncVal("_compare_digest", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		var b1, b2 []byte
		if args[0].IsAnyString() {
			b1 = []byte(args[0].AsString())
		} else if args[0].IsBytes() {
			b1 = args[0].AsBytes().Data
		}
		if args[1].IsAnyString() {
			b2 = []byte(args[1].AsString())
		} else if args[1].IsBytes() {
			b2 = args[1].AsBytes().Data
		}
		return val.BoolVal(subtle.ConstantTimeCompare(b1, b2) == 1)
	}))

	// itemgetter, attrgetter, methodcaller
	initOperatorTypes()
	mod.Dict.Set(val.InternString("itemgetter"), val.TypeVal(itemgetterType))
	mod.Dict.Set(val.InternString("attrgetter"), val.TypeVal(attrgetterType))
	mod.Dict.Set(val.InternString("methodcaller"), val.TypeVal(methodcallerType))

	// call(obj, *args, **kwargs)
	mod.Dict.Set(val.InternString("call"), val.NewBuiltinFuncVal("call", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "call() takes at least 1 argument"))
			return val.NoneVal()
		}
		return ctx.Call(args[0], args[1:], kwnames)
	}))

	return modVal
}
