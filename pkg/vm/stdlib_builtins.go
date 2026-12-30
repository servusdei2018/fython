package vm

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/servusdei2018/fython/pkg/val"
)

var setReduceOnce sync.Once

// installSetReduce adds CPython-compatible __reduce__ to the Go-native set
// type (frozenset already has one in pkg/val). Without it copy.deepcopy(set)
// took object.__reduce_ex__ and reconstructed an empty set.
func installSetReduce() {
	setReduceOnce.Do(func() {
		val.SetType.Dict.Set(val.InternString("__reduce__"), val.NewBuiltinFuncVal("__reduce__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 || !args[0].IsSet() {
				ctx.Raise(val.NewException(val.TypeErrorType, "descriptor '__reduce__' of 'set' object needs an argument"))
				return val.NoneVal()
			}
			items := args[0].AsSet().Items()
			list := val.NewListVal(items...)
			return val.NewTupleVal(val.TypeVal(args[0].Type()), val.NewTupleVal(list), val.NoneVal())
		}))
		val.SetType.InvalidateVersion()
	})
}

var bytesPredOnce sync.Once

func installBytesPredicates() {
	bytesPredOnce.Do(func() {
		for _, tp := range []*val.PyType{val.BytesType, val.ByteArrayType} {
			for _, name := range []string{"isdigit", "isalpha", "isalnum", "isspace"} {
				pred := name
				tp.Dict.Set(val.InternString(pred), val.NewBuiltinFuncVal(pred, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
					if len(args) < 1 {
						ctx.Raise(val.NewException(val.TypeErrorType, "descriptor '"+pred+"' needs an argument"))
						return val.NoneVal()
					}
					var data []byte
					switch {
					case args[0].IsBytes():
						data = args[0].AsBytes().Data
					case args[0].IsByteArray():
						data = args[0].AsByteArray().Data
					default:
						return val.BoolVal(false)
					}
					if len(data) == 0 {
						return val.BoolVal(false)
					}
					for _, c := range data {
						ok := false
						switch pred {
						case "isdigit":
							ok = c >= '0' && c <= '9'
						case "isalpha":
							ok = (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
						case "isalnum":
							ok = (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
						case "isspace":
							ok = c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
						}
						if !ok {
							return val.BoolVal(false)
						}
					}
					return val.BoolVal(true)
				}))
			}
			tp.InvalidateVersion()
		}
	})
}

// populateAllBuiltins registers all 71 standard Python 3.14 builtins and exceptions into dict.
func isPowIntLike(v val.Value) bool {
	return v.IsInt64() || v.IsBool() || v.Type() == val.BigIntType
}

var systemExitInitOnce sync.Once

func normalizeExitCodeValue(code val.Value) val.Value {
	if code.IsInstance() && code.Type() != nil && (code.Type().Flags&val.FlagIsIntSub) != 0 {
		if prim, ok := code.AsInstance().GetAttr(val.InternString("\x00prim")); ok && prim.IsInt64() {
			return prim
		}
	}
	return code
}

// installSystemExitCodeNormalize keeps SystemExit.code comparable with plain
// integer exit statuses for CLI consumers when an int subclass is raised.
func installSystemExitCodeNormalize() {
	systemExitInitOnce.Do(func() {
		initName := val.InternString("__init__")
		codeName := val.InternString("code")
		orig, ok := val.SystemExitType.Dict.Get(initName)
		if !ok || orig.HeaderPtr() == nil || !orig.IsBuiltinFunc() {
			return
		}
		base := orig
		val.SystemExitType.Dict.Set(initName, val.NewBuiltinFuncVal("SystemExit.__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			res := base.AsBuiltinFunc().Fn(ctx, base, args, kwnames)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if len(args) >= 2 {
				code := args[1]
				if norm := normalizeExitCodeValue(code); norm.HeaderPtr() != nil {
					if args[0].IsInstance() {
						args[0].AsInstance().SetAttr(codeName, norm)
					}
				}
			}
			return res
		}))
		val.SystemExitType.SyncDunderSlots()
	})
}

func (vm *VM) populateAllBuiltins(d *val.PyDict) {
	installSetReduce()
	installObjectGetStateReduce()
	installSystemExitCodeNormalize()
	installUnicodeDecodeErrorStr()
	installBytesPredicates()
	installSurrogateCodecMethods()
	// Constants
	d.Set(val.InternString("True"), val.BoolVal(true))
	d.Set(val.InternString("False"), val.BoolVal(false))
	d.Set(val.InternString("None"), val.NoneVal())
	d.Set(val.InternString("NotImplemented"), val.NotImplementedVal())
	d.Set(val.InternString("Ellipsis"), val.EllipsisVal())
	d.Set(val.InternString("__debug__"), val.BoolVal(true))

	// Standard Types
	d.Set(val.InternString("int"), val.TypeVal(val.IntType))
	d.Set(val.InternString("float"), val.TypeVal(val.FloatType))
	d.Set(val.InternString("complex"), val.TypeVal(val.ComplexType))
	d.Set(val.InternString("str"), val.TypeVal(val.StrType))
	d.Set(val.InternString("list"), val.TypeVal(val.ListType))
	d.Set(val.InternString("dict"), val.TypeVal(val.DictType))
	d.Set(val.InternString("bool"), val.TypeVal(val.BoolType))
	d.Set(val.InternString("tuple"), val.TypeVal(val.TupleType))
	d.Set(val.InternString("object"), val.TypeVal(val.ObjectType))
	d.Set(val.InternString("bytes"), val.TypeVal(val.BytesType))
	d.Set(val.InternString("bytearray"), val.TypeVal(val.ByteArrayType))
	d.Set(val.InternString("memoryview"), val.TypeVal(val.MemoryViewType))
	d.Set(val.InternString("slice"), val.TypeVal(val.SliceType))
	d.Set(val.InternString("type"), val.TypeVal(val.TypeType))
	d.Set(val.InternString("set"), val.TypeVal(val.SetType))
	d.Set(val.InternString("frozenset"), val.TypeVal(val.FrozenSetType))
	d.Set(val.InternString("frozendict"), val.TypeVal(val.FrozenDictType))
	d.Set(val.InternString("sentinel"), val.TypeVal(val.SentinelType))
	d.Set(val.InternString("classmethod"), val.TypeVal(val.ClassMethodType))
	d.Set(val.InternString("staticmethod"), val.TypeVal(val.StaticMethodType))
	d.Set(val.InternString("property"), val.TypeVal(val.PropertyType))

	// PEP 695 Type Parameters
	d.Set(val.InternString("TypeVar"), val.NewBuiltinFuncVal("TypeVar", builtinTypeVarCall))
	d.Set(val.InternString("TypeVarTuple"), val.TypeVal(val.TypeVarTupleType))
	d.Set(val.InternString("ParamSpec"), val.TypeVal(val.ParamSpecType))
	d.Set(val.InternString("TypeAliasType"), val.TypeVal(val.TypeAliasTypeType))

	// Exception Hierarchy
	d.Set(val.InternString("BaseException"), val.TypeVal(val.BaseExceptionType))
	d.Set(val.InternString("Exception"), val.TypeVal(val.ExceptionType))
	d.Set(val.InternString("TypeError"), val.TypeVal(val.TypeErrorType))
	d.Set(val.InternString("ValueError"), val.TypeVal(val.ValueErrorType))
	d.Set(val.InternString("KeyError"), val.TypeVal(val.KeyErrorType))
	d.Set(val.InternString("IndexError"), val.TypeVal(val.IndexErrorType))
	d.Set(val.InternString("ZeroDivisionError"), val.TypeVal(val.ZeroDivisionErrorType))
	d.Set(val.InternString("NameError"), val.TypeVal(val.NameErrorType))
	d.Set(val.InternString("AttributeError"), val.TypeVal(val.AttributeErrorType))
	d.Set(val.InternString("RuntimeError"), val.TypeVal(val.RuntimeErrorType))
	d.Set(val.InternString("StopIteration"), val.TypeVal(val.StopIterationType))
	d.Set(val.InternString("StopAsyncIteration"), val.TypeVal(val.StopAsyncIterationType))
	d.Set(val.InternString("GeneratorExit"), val.TypeVal(val.GeneratorExitType))
	d.Set(val.InternString("ImportError"), val.TypeVal(val.ImportErrorType))
	d.Set(val.InternString("ModuleNotFoundError"), val.TypeVal(val.ModuleNotFoundErrorType))
	d.Set(val.InternString("BufferError"), val.TypeVal(val.BufferErrorType))
	d.Set(val.InternString("ReferenceError"), val.TypeVal(val.ReferenceErrorType))
	d.Set(val.InternString("AssertionError"), val.TypeVal(val.AssertionErrorType))
	d.Set(val.InternString("BaseExceptionGroup"), val.TypeVal(val.BaseExceptionGroupType))
	d.Set(val.InternString("ExceptionGroup"), val.TypeVal(val.ExceptionGroupType))
	d.Set(val.InternString("ArithmeticError"), val.TypeVal(val.ArithmeticErrorType))
	d.Set(val.InternString("FloatingPointError"), val.TypeVal(val.FloatingPointErrorType))
	d.Set(val.InternString("OverflowError"), val.TypeVal(val.OverflowErrorType))
	d.Set(val.InternString("LookupError"), val.TypeVal(val.LookupErrorType))
	d.Set(val.InternString("OSError"), val.TypeVal(val.OSErrorType))
	d.Set(val.InternString("IOError"), val.TypeVal(val.IOErrorType))
	d.Set(val.InternString("EnvironmentError"), val.TypeVal(val.EnvironmentErrorType))
	d.Set(val.InternString("FileNotFoundError"), val.TypeVal(val.FileNotFoundErrorType))
	d.Set(val.InternString("PermissionError"), val.TypeVal(val.PermissionErrorType))
	d.Set(val.InternString("FileExistsError"), val.TypeVal(val.FileExistsErrorType))
	d.Set(val.InternString("IsADirectoryError"), val.TypeVal(val.IsADirectoryErrorType))
	d.Set(val.InternString("NotADirectoryError"), val.TypeVal(val.NotADirectoryErrorType))
	d.Set(val.InternString("InterruptedError"), val.TypeVal(val.InterruptedErrorType))
	d.Set(val.InternString("ProcessLookupError"), val.TypeVal(val.ProcessLookupErrorType))
	d.Set(val.InternString("TimeoutError"), val.TypeVal(val.TimeoutErrorType))
	d.Set(val.InternString("ConnectionError"), val.TypeVal(val.ConnectionErrorType))
	d.Set(val.InternString("BrokenPipeError"), val.TypeVal(val.BrokenPipeErrorType))
	d.Set(val.InternString("ConnectionAbortedError"), val.TypeVal(val.ConnectionAbortedErrorType))
	d.Set(val.InternString("ConnectionRefusedError"), val.TypeVal(val.ConnectionRefusedErrorType))
	d.Set(val.InternString("ConnectionResetError"), val.TypeVal(val.ConnectionResetErrorType))
	d.Set(val.InternString("BlockingIOError"), val.TypeVal(val.BlockingIOErrorType))
	d.Set(val.InternString("ChildProcessError"), val.TypeVal(val.ChildProcessErrorType))
	d.Set(val.InternString("UnboundLocalError"), val.TypeVal(val.UnboundLocalErrorType))
	d.Set(val.InternString("NotImplementedError"), val.TypeVal(val.NotImplementedErrorType))
	d.Set(val.InternString("RecursionError"), val.TypeVal(val.RecursionErrorType))
	d.Set(val.InternString("SyntaxError"), val.TypeVal(val.SyntaxErrorType))
	d.Set(val.InternString("_IncompleteInputError"), val.TypeVal(val.IncompleteInputErrorType))
	d.Set(val.InternString("IndentationError"), val.TypeVal(val.IndentationErrorType))
	d.Set(val.InternString("TabError"), val.TypeVal(val.TabErrorType))
	d.Set(val.InternString("SystemError"), val.TypeVal(val.SystemErrorType))
	d.Set(val.InternString("SystemExit"), val.TypeVal(val.SystemExitType))
	d.Set(val.InternString("KeyboardInterrupt"), val.TypeVal(val.KeyboardInterruptType))
	d.Set(val.InternString("EOFError"), val.TypeVal(val.EOFErrorType))
	d.Set(val.InternString("MemoryError"), val.TypeVal(val.MemoryErrorType))
	d.Set(val.InternString("UnicodeError"), val.TypeVal(val.UnicodeErrorType))
	d.Set(val.InternString("UnicodeDecodeError"), val.TypeVal(val.UnicodeDecodeErrorType))
	d.Set(val.InternString("UnicodeEncodeError"), val.TypeVal(val.UnicodeEncodeErrorType))
	d.Set(val.InternString("UnicodeTranslateError"), val.TypeVal(val.UnicodeTranslateErrorType))

	// Warnings
	d.Set(val.InternString("Warning"), val.TypeVal(val.WarningType))
	d.Set(val.InternString("UserWarning"), val.TypeVal(val.UserWarningType))
	d.Set(val.InternString("DeprecationWarning"), val.TypeVal(val.DeprecationWarningType))
	d.Set(val.InternString("PendingDeprecationWarning"), val.TypeVal(val.PendingDeprecationWarningType))
	d.Set(val.InternString("SyntaxWarning"), val.TypeVal(val.SyntaxWarningType))
	d.Set(val.InternString("RuntimeWarning"), val.TypeVal(val.RuntimeWarningType))
	d.Set(val.InternString("FutureWarning"), val.TypeVal(val.FutureWarningType))
	d.Set(val.InternString("ImportWarning"), val.TypeVal(val.ImportWarningType))
	d.Set(val.InternString("UnicodeWarning"), val.TypeVal(val.UnicodeWarningType))
	d.Set(val.InternString("BytesWarning"), val.TypeVal(val.BytesWarningType))
	d.Set(val.InternString("ResourceWarning"), val.TypeVal(val.ResourceWarningType))
	d.Set(val.InternString("EncodingWarning"), val.TypeVal(val.EncodingWarningType))

	// Builtin Functions
	d.Set(val.InternString("abs"), val.BuiltinAbsVal)

	// len
	d.Set(val.InternString("len"), val.NewModuleFuncVal("len", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			return val.RaiseTypeError(ctx, "len() takes exactly one argument")
		}
		a := args[0]
		if a.IsList() {
			return val.Int64Val(int64(len(a.AsList().Items)))
		}
		if a.IsTuple() {
			return val.Int64Val(int64(len(a.AsTuple().Items)))
		}
		if a.IsDict() {
			return val.Int64Val(int64(a.AsDict().Len()))
		}
		if a.IsAnyString() {
			return val.Int64Val(int64(wtf8StringLen(a.AsString())))
		}
		if a.IsBytes() {
			return val.Int64Val(int64(len(a.AsBytes().Data)))
		}
		if a.IsByteArray() {
			return val.Int64Val(int64(len(a.AsByteArray().Data)))
		}
		if a.IsMemoryView() {
			return val.Int64Val(int64(len(a.AsMemoryView().Buf)))
		}
		if a.IsSet() {
			return val.Int64Val(int64(a.AsSet().Len()))
		}
		if a.IsMappingProxy() {
			mp := a.AsMappingProxy()
			if mp.Mapping.IsDict() {
				return val.Int64Val(int64(mp.Mapping.AsDict().Len()))
			}
		}
		if sqLen := a.Type().Slots.SqLen; sqLen != nil {
			return val.Int64Val(sqLen(ctx, a))
		}
		return val.RaiseTypeError(ctx, "object of type '"+a.Type().Name+"' has no len()")
	}))

	// print(*args, sep=" ", end="\n", file=None, flush=False)
	d.Set(val.InternString("print"), val.NewBuiltinFuncVal("print", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		sep := " "
		end := "\n"
		file := val.NoneVal()
		if len(kwnames) > 0 {
			kwStart := len(args) - len(kwnames)
			for i, kn := range kwnames {
				v := args[kwStart+i]
				switch kn.AsString() {
				case "sep":
					if v.IsAnyString() {
						sep = v.AsString()
					} else if !v.IsNone() {
						return val.RaiseTypeError(ctx, "sep must be None or a string, not "+typeNameOf(v))
					}
				case "end":
					if v.IsAnyString() {
						end = v.AsString()
					} else if !v.IsNone() {
						return val.RaiseTypeError(ctx, "end must be None or a string, not "+typeNameOf(v))
					}
				case "file":
					file = v
				case "flush":
				default:
					return val.RaiseTypeError(ctx, "print() got an unexpected keyword argument '"+kn.AsString()+"'")
				}
			}
			args = args[:kwStart]
		}
		var sb strings.Builder
		for i, arg := range args {
			if i > 0 {
				sb.WriteString(sep)
			}
			sb.WriteString(pyStrInContext(ctx, arg))
		}
		sb.WriteString(end)
		if !file.IsNone() {
			write := val.GetAttrCtx(ctx, file, nameWrite)
			ctx.Invoke1(write, val.NewStringVal(sb.String()))
			return val.NoneVal()
		}
		if ctx != nil && ctx.VM != nil {
			if vmInstance, ok := ctx.VM.(*VM); ok {
				if sysVal, ok := vmInstance.modules.Get(nameSys); ok && sysVal.IsModule() {
					if stdoutVal, ok := sysVal.AsModule().Dict.Get(nameStdout); ok && !stdoutVal.IsNone() {
						write := val.GetAttrCtx(ctx, stdoutVal, nameWrite)
						ctx.Invoke1(write, val.NewStringVal(sb.String()))
						return val.NoneVal()
					}
				}
			}
		}
		fmt.Print(sb.String())
		return val.NoneVal()
	}))

	for _, t := range []*val.PyType{val.ListType, val.TupleType, val.DictType, val.DictKeysType, val.DictValuesType, val.DictItemsType, val.SetType, val.FrozenSetType, val.BytesType, val.ByteArrayType, val.MappingProxyType} {
		val.InstallNativeRepr(t)
	}

	// dict.fromkeys(iterable, value=None)
	val.DictType.Dict.Set(val.InternString("fromkeys"), val.NewClassMethodVal(val.NewBuiltinFuncVal("fromkeys", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		args = posArgs(args, kwnames)
		if len(args) < 2 || len(args) > 3 {
			return val.RaiseTypeError(ctx, "fromkeys expected 1 or 2 arguments")
		}
		fill := val.NoneVal()
		if len(args) == 3 {
			fill = args[2]
		}
		it := iterFor(ctx, args[1])
		if it == nil {
			return val.NoneVal()
		}
		if args[0].IsType() && args[0].AsType() == val.DictType {
			capHint := 4
			if n, ok := val.ListLenHint(args[1]); ok && n > capHint && n <= 1<<20 {
				capHint = n
			}
			out := val.NewDictVal(capHint)
			d := out.AsDict()
			for {
				k, ok := it.Next()
				if !ok {
					return out
				}
				d.Set(k, fill)
			}
		}
		out := ctx.Invoke0(args[0])
		if ctx != nil && ctx.HasException() {
			return val.NoneVal()
		}
		for {
			k, ok := it.Next()
			if !ok {
				return out
			}
			val.SetItemCtx(ctx, out, k, fill)
			if ctx != nil && ctx.HasException() {
				return val.NoneVal()
			}
		}
	})))
	val.DictType.InvalidateVersion()

	// isinstance & issubclass
	d.Set(val.InternString("isinstance"), val.NewBuiltinFuncVal("isinstance", builtinIsInstance))
	d.Set(val.InternString("issubclass"), val.NewBuiltinFuncVal("issubclass", builtinIsSubclass))

	// callable
	d.Set(val.InternString("callable"), val.NewBuiltinFuncVal("callable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "callable() takes exactly one argument")
		}
		return val.BoolVal(val.IsCallable(args[0]))
	}))

	// iter(object[, sentinel])
	d.Set(val.InternString("iter"), val.NewBuiltinFuncVal("iter", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "iter() expected at least 1 argument, got 0")
		}
		if len(args) == 1 {
			obj := args[0]
			if obj.IsIter() {
				return obj
			}
			if tpIter := obj.Type().Slots.TpIter; tpIter != nil {
				return tpIter(ctx, obj)
			}
			return newIterCheckedCtx(ctx, obj)
		}
		fn := args[0]
		sentinel := args[1]
		exhausted := false
		return val.NewIterValWithNext(func() (val.Value, bool) {
			if exhausted {
				return val.NoneVal(), false
			}
			res := ctx.Call(fn, nil, nil)
			if val.RichCompare(ctx, res, sentinel, val.CmpEQ).IsTruthy() {
				exhausted = true
				return val.NoneVal(), false
			}
			return res, true
		})
	}))

	// next(iterator[, default])
	d.Set(val.InternString("next"), val.NewBuiltinFuncVal("next", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "next() expected at least 1 argument, got 0")
		}
		it := args[0]
		hasDefault := len(args) > 1
		var defVal val.Value
		if hasDefault {
			defVal = args[1]
		}

		if it.IsIter() {
			if nextVal, ok := it.AsIter().NextCtx(ctx); ok {
				return nextVal
			}
			if ctx != nil && ctx.HasException() {
				if val.IsInstance(ctx.ActiveException, val.StopIterationType) {
					ctx.ClearException()
				} else {
					return val.NoneVal()
				}
			}
			if hasDefault {
				return defVal
			}
			return val.RaiseStopIteration(ctx, val.NoneVal())
		}

		if tpIterNext := it.Type().Slots.TpIterNext; tpIterNext != nil {
			nextVal, status := tpIterNext(ctx, it)
			if status == val.IterYielded {
				return nextVal
			}
			if status == val.IterExhausted {
				if hasDefault {
					return defVal
				}
				return val.RaiseStopIteration(ctx, val.NoneVal())
			}
			if status == val.IterError {
				if ctx != nil && ctx.HasException() {
					if val.IsInstance(ctx.ActiveException, val.StopIterationType) && hasDefault {
						ctx.ClearException()
						return defVal
					}
					return val.NoneVal()
				}
			}
			return nextVal
		}

		if nextMeth, _, ok := it.Type().LookupMRO(nameNext); ok {
			nextVal := ctx.Invoke1(nextMeth, it)
			if ctx != nil && ctx.HasException() {
				if val.IsInstance(ctx.ActiveException, val.StopIterationType) {
					if hasDefault {
						ctx.ClearException()
						return defVal
					}
				}
				return val.NoneVal()
			}
			return nextVal
		}

		if hasDefault {
			return defVal
		}
		return val.RaiseTypeError(ctx, "'"+it.Type().Name+"' object is not an iterator")
	}))

	// aiter(async_iterable)
	d.Set(val.InternString("aiter"), val.NewBuiltinFuncVal("aiter", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) != 1 {
			return val.RaiseTypeError(ctx, fmt.Sprintf("aiter() takes exactly one argument (%d given)", len(args)))
		}
		obj := args[0]
		tp := obj.Type()
		fn, _, ok := tp.LookupMRO(nameAIter)
		if !ok || fn.IsNone() || fn.HeaderPtr() == nil {
			return val.RaiseTypeError(ctx, "'"+tp.Name+"' object is not an async iterable")
		}
		return ctx.Invoke1(fn, obj)
	}))

	// anext(async_iterator[, default])
	d.Set(val.InternString("anext"), val.NewBuiltinFuncVal("anext", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "anext expected at least 1 argument, got 0")
		}
		if len(args) > 2 {
			return val.RaiseTypeError(ctx, fmt.Sprintf("anext expected at most 2 arguments, got %d", len(args)))
		}
		it := args[0]
		tp := it.Type()
		fn, _, ok := tp.LookupMRO(nameANext)
		if !ok || fn.IsNone() || fn.HeaderPtr() == nil {
			return val.RaiseTypeError(ctx, "'"+tp.Name+"' object is not an async iterator")
		}
		aw := ctx.Invoke1(fn, it)
		if ctx != nil && ctx.HasException() {
			return val.NoneVal()
		}
		if len(args) == 1 {
			return aw
		}
		// Convert custom __await__ objects to their iterator for _anext_awaitable.
		if !aw.IsCoroutine() && !aw.IsFuture() && !aw.IsTask() && !val.IsAsyncGenASend(aw) && !val.IsAsyncGenAThrow(aw) {
			awTp := aw.Type()
			if awFn, _, hasAwait := awTp.LookupMRO(nameAwait); hasAwait && !awFn.IsNone() && awFn.HeaderPtr() != nil {
				aw = ctx.Invoke1(awFn, aw)
				if ctx != nil && ctx.HasException() {
					return val.NoneVal()
				}
			} else if awTp.Slots.TpIterNext == nil {
				return val.RaiseTypeError(ctx, "'anext' received an invalid object from __anext__: "+awTp.Name)
			}
		}
		return newANextAwaitableVal(aw, args[1])
	}))

	// hasattr, getattr, setattr, delattr
	d.Set(val.InternString("getattr"), val.NewBuiltinFuncVal("getattr", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewTypeError("getattr(): not enough arguments"))
			return val.NoneVal()
		}
		obj := args[0]
		hasDefault := len(args) > 2
		defVal := val.NoneVal()
		if hasDefault {
			defVal = args[2]
		}
		interned := val.InternValue(args[1])
		res, ok := val.LookupAttrOptional(ctx, obj, interned)
		if ctx != nil && ctx.HasException() {
			return val.NoneVal()
		}
		recordGetAttrCall(obj, interned, ok, hasDefault)
		if ok {
			return res
		}
		if hasDefault {
			return defVal
		}
		ctx.Raise(val.NewLazyAttributeErrorCtx(ctx, obj.Type(), interned))
		return val.NoneVal()
	}))

	d.Set(val.InternString("hasattr"), val.NewBuiltinFuncVal("hasattr", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewTypeError("hasattr(): not enough arguments"))
			return val.NoneVal()
		}
		interned := val.InternValue(args[1])
		ok := val.HasAttrFast(ctx, args[0], interned)
		if ctx != nil && ctx.HasException() {
			return val.NoneVal()
		}
		recordHasAttrCall(args[0], interned, ok)
		return val.BoolVal(ok)
	}))

	d.Set(val.InternString("setattr"), val.NewBuiltinFuncVal("setattr", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 3 {
			return val.RaiseTypeError(ctx, "setattr(): not enough arguments")
		}
		val.SetAttrCtx(ctx, args[0], val.InternValue(args[1]), args[2])
		return val.NoneVal()
	}))

	d.Set(val.InternString("delattr"), val.NewBuiltinFuncVal("delattr", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			return val.RaiseTypeError(ctx, "delattr(): not enough arguments")
		}
		val.DelAttrCtx(ctx, args[0], val.InternValue(args[1]))
		return val.NoneVal()
	}))

	// id & hash
	d.Set(val.InternString("id"), val.NewBuiltinFuncVal("id", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "id() takes exactly one argument")
		}
		return val.Int64Val(val.IdentityID(args[0]))
	}))

	d.Set(val.InternString("hash"), val.NewBuiltinFuncVal("hash", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "hash() takes exactly one argument")
		}
		obj := args[0]
		if obj.IsInt64() {
			return val.Int64Val(val.HashInt64(obj.AsInt64()))
		}
		if obj.IsBool() {
			if obj.AsBool() {
				return val.Int64Val(1)
			}
			return val.Int64Val(0)
		}
		if obj.Kind() == val.KindBigInt {
			return val.Int64Val(val.HashBigInt(&obj.AsBigInt().Val))
		}
		if obj.IsFloat64() {
			return val.Int64Val(val.HashDouble(obj.AsFloat64()))
		}
		if obj.Kind() == val.KindComplex {
			c := obj.AsComplex()
			return val.Int64Val(val.HashComplex(c.Real, c.Imag))
		}
		if obj.IsAnyString() || obj.IsNone() || obj.IsBytes() {
			return val.Int64Val(int64(val.HashValue(obj)))
		}
		if obj.IsTuple() && obj.Type() == val.TupleType {
			h, exc, ok := val.TryHashValue(ctx, obj)
			if !ok {
				ctx.Raise(exc)
				return val.NoneVal()
			}
			return val.Int64Val(int64(h))
		}
		if obj.IsSet() && obj.Type() == val.FrozenSetType {
			return val.Int64Val(int64(val.HashValue(obj)))
		}
		tp := obj.Type()
		if hashFn, owner, ok := tp.LookupMRO(nameHash); ok {
			if hashFn.IsNone() {
				return val.RaiseTypeError(ctx, "unhashable type: '"+tp.Name+"'")
			}
			if owner != val.ObjectType {
				res := ctx.Invoke1(hashFn, obj)
				if ctx.HasException() {
					return val.NoneVal()
				}
				if res.IsInt64() {
					return val.Int64Val(val.HashInt64(res.AsInt64()))
				}
				if res.IsBool() {
					if res.AsBool() {
						return val.Int64Val(1)
					}
					return val.Int64Val(0)
				}
				if res.Kind() == val.KindBigInt {
					return val.Int64Val(val.HashBigInt(&res.AsBigInt().Val))
				}
				if res.IsInstance() {
					inst := res.AsInstance()
					if inst.Header.Type != nil && (inst.Header.Type.Flags&val.FlagIsIntSub) != 0 && len(inst.Slots) > 0 {
						inner := inst.Slots[0]
						if inner.IsInt64() {
							return val.Int64Val(val.HashInt64(inner.AsInt64()))
						}
						if inner.IsBool() {
							if inner.AsBool() {
								return val.Int64Val(1)
							}
							return val.Int64Val(0)
						}
						if inner.Kind() == val.KindBigInt {
							return val.Int64Val(val.HashBigInt(&inner.AsBigInt().Val))
						}
					}
				}
				return val.RaiseTypeError(ctx, "__hash__ method should return an integer")
			}
		}
		if obj.IsTuple() {
			h, exc, ok := val.TryHashValue(ctx, obj)
			if !ok {
				ctx.Raise(exc)
				return val.NoneVal()
			}
			return val.Int64Val(int64(h))
		}
		if obj.IsList() || obj.IsDict() || (obj.IsSet() && !obj.IsFrozenSet()) || obj.IsByteArray() {
			return val.RaiseTypeError(ctx, "unhashable type: '"+tp.Name+"'")
		}
		return val.Int64Val(int64(val.ObjectIdentityHash(obj)))
	}))

	// repr & ascii
	d.Set(val.InternString("repr"), val.NewBuiltinFuncVal("repr", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "repr() takes exactly one argument")
		}
		return val.NewStringVal(pyReprInContext(ctx, args[0]))
	}))

	d.Set(val.InternString("ascii"), val.NewBuiltinFuncVal("ascii", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "ascii() takes exactly one argument")
		}
		if args[0].IsAnyString() {
			r := args[0].AsString()
			var sb strings.Builder
			for i := 0; i < len(r); {
				run, sz := wtf8DecodeRuneAt(r, i)
				i += sz
				switch {
				case run < 128 && unicode.IsPrint(run):
					sb.WriteRune(run)
				case run <= 0xFF:
					fmt.Fprintf(&sb, "\\x%02x", run)
				case run <= 0xFFFF:
					fmt.Fprintf(&sb, "\\u%04x", run)
				default:
					fmt.Fprintf(&sb, "\\U%08x", run)
				}
			}
			return val.NewStringVal(sb.String())
		}
		r := args[0].String()
		var sb strings.Builder
		for _, runeVal := range r {
			switch {
			case runeVal < 128 && unicode.IsPrint(runeVal):
				sb.WriteRune(runeVal)
			case runeVal <= 0xFF:
				fmt.Fprintf(&sb, "\\x%02x", runeVal)
			case runeVal <= 0xFFFF:
				fmt.Fprintf(&sb, "\\u%04x", runeVal)
			default:
				fmt.Fprintf(&sb, "\\U%08x", runeVal)
			}
		}
		return val.NewStringVal(sb.String())
	}))

	// format
	d.Set(val.InternString("format"), val.NewBuiltinFuncVal("format", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "format() takes at least 1 argument")
		}
		obj := args[0]
		if formatFn, _, ok := obj.Type().LookupMRO(nameFormat); ok {
			spec := val.NewStringVal("")
			if len(args) > 1 {
				spec = args[1]
			}
			return ctx.Invoke2(formatFn, obj, spec)
		}
		return val.NewStringVal(obj.String())
	}))

	getBuiltinIter := func(ctx *val.ExecContext, o val.Value) *val.PyIter {
		if o.IsIter() {
			return o.AsIter()
		}
		return iterFor(ctx, o)
	}

	// all & any
	d.Set(val.InternString("all"), val.NewBuiltinFuncVal("all", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "all() takes exactly one argument")
		}
		arg := args[0]
		if arg.IsGenerator() {
			gen := arg.AsGenerator()
			for {
				v, status := gen.Send(ctx, val.NoneVal())
				if status == val.IterExhausted || status == val.IterError {
					if ctx != nil && ctx.HasException() {
						return val.NoneVal()
					}
					return val.BoolVal(true)
				}
				if !v.IsTruthy() {
					return val.BoolVal(false)
				}
			}
		}
		if arg.IsList() {
			for _, item := range arg.AsList().Items {
				if !item.IsTruthy() {
					return val.BoolVal(false)
				}
			}
			return val.BoolVal(true)
		}
		if arg.IsTuple() {
			for _, item := range arg.AsTuple().Items {
				if !item.IsTruthy() {
					return val.BoolVal(false)
				}
			}
			return val.BoolVal(true)
		}
		it := getBuiltinIter(ctx, arg)
		if it == nil {
			return val.NoneVal()
		}
		for {
			item, ok := it.Next()
			if !ok {
				break
			}
			if !item.IsTruthy() {
				return val.BoolVal(false)
			}
		}
		return val.BoolVal(true)
	}))

	d.Set(val.InternString("any"), val.NewBuiltinFuncVal("any", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "any() takes exactly one argument")
		}
		arg := args[0]
		if arg.IsGenerator() {
			gen := arg.AsGenerator()
			for {
				v, status := gen.Send(ctx, val.NoneVal())
				if status == val.IterExhausted || status == val.IterError {
					if ctx != nil && ctx.HasException() {
						return val.NoneVal()
					}
					return val.BoolVal(false)
				}
				if v.IsTruthy() {
					return val.BoolVal(true)
				}
			}
		}
		if arg.IsList() {
			for _, item := range arg.AsList().Items {
				if item.IsTruthy() {
					return val.BoolVal(true)
				}
			}
			return val.BoolVal(false)
		}
		if arg.IsTuple() {
			for _, item := range arg.AsTuple().Items {
				if item.IsTruthy() {
					return val.BoolVal(true)
				}
			}
			return val.BoolVal(false)
		}
		it := getBuiltinIter(ctx, arg)
		if it == nil {
			return val.NoneVal()
		}
		for {
			item, ok := it.Next()
			if !ok {
				break
			}
			if item.IsTruthy() {
				return val.BoolVal(true)
			}
		}
		return val.BoolVal(false)
	}))

	// min, max, sum
	d.Set(val.InternString("sum"), val.NewBuiltinFuncVal("sum", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "sum() takes at least 1 argument")
		}
		start := val.Int64Val(0)
		if len(args) > 1 {
			start = args[1]
		}
		total := start
		arg := args[0]
		if arg.IsGenerator() {
			gen := arg.AsGenerator()
			for {
				item, status := gen.Send(ctx, val.NoneVal())
				if status == val.IterExhausted || status == val.IterError {
					if ctx != nil && ctx.HasException() {
						return val.NoneVal()
					}
					return total
				}
				total = val.AddCtx(ctx, total, item)
				if ctx != nil && ctx.HasException() {
					return val.NoneVal()
				}
			}
		}
		if arg.IsList() {
			for _, item := range arg.AsList().Items {
				total = val.AddCtx(ctx, total, item)
				if ctx != nil && ctx.HasException() {
					return val.NoneVal()
				}
			}
			return total
		}
		if arg.IsTuple() {
			for _, item := range arg.AsTuple().Items {
				total = val.AddCtx(ctx, total, item)
				if ctx != nil && ctx.HasException() {
					return val.NoneVal()
				}
			}
			return total
		}
		it := iterFor(ctx, arg)
		if it == nil {
			return val.NoneVal()
		}
		for {
			item, ok := it.Next()
			if !ok {
				break
			}
			total = val.AddCtx(ctx, total, item)
			if ctx != nil && ctx.HasException() {
				return val.NoneVal()
			}
		}
		return total
	}))

	minMax := func(name string, op uint8) val.Value {
		return val.NewBuiltinFuncVal(name, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			pos := posArgs(args, kwnames)
			keyFn, hasKey := kwArg(args, kwnames, "key")
			if hasKey && keyFn.IsNone() {
				hasKey = false
			}
			defVal, hasDef := kwArg(args, kwnames, "default")
			for _, kn := range kwnames {
				if n := kn.AsString(); n != "key" && n != "default" {
					return val.RaiseTypeError(ctx, name+"() got an unexpected keyword argument '"+n+"'")
				}
			}
			if len(pos) == 0 {
				return val.RaiseTypeError(ctx, name+" expected at least 1 argument, got 0")
			}
			var buf [8]val.Value
			var items []val.Value
			if len(pos) == 1 {
				arg := pos[0]
				switch {
				case arg.IsList():
					items = arg.AsList().Items
				case arg.IsTuple():
					items = arg.AsTuple().Items
				case arg.IsGenerator():
					gen := arg.AsGenerator()
					items = buf[:0]
					for {
						v, status := gen.Send(ctx, val.NoneVal())
						if status == val.IterExhausted || status == val.IterError {
							if ctx != nil && ctx.HasException() {
								return val.NoneVal()
							}
							break
						}
						items = append(items, v)
					}
				default:
					it := iterFor(ctx, arg)
					if it == nil {
						return val.NoneVal()
					}
					items = buf[:0]
					for {
						v, ok := it.Next()
						if !ok {
							break
						}
						items = append(items, v)
					}
				}
			} else {
				if hasDef {
					return val.RaiseTypeError(ctx, "Cannot specify a default for "+name+"() with multiple positional arguments")
				}
				items = pos
			}
			if len(items) == 0 {
				if hasDef {
					return defVal
				}
				return val.RaiseValueError(ctx, name+"() iterable argument is empty")
			}
			keyOf := func(v val.Value) val.Value {
				if hasKey {
					return ctx.Call(keyFn, []val.Value{v}, nil)
				}
				return v
			}
			best := items[0]
			bestKey := keyOf(best)
			for _, item := range items[1:] {
				k := keyOf(item)
				if val.RichCompare(ctx, k, bestKey, op).IsTruthy() {
					best, bestKey = item, k
				}
			}
			return best
		})
	}
	d.Set(val.InternString("min"), minMax("min", val.CmpLT))
	d.Set(val.InternString("max"), minMax("max", val.CmpGT))

	// enumerate & zip & reversed & sorted
	d.Set(val.InternString("enumerate"), val.NewBuiltinFuncVal("enumerate", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		posCount := len(args) - len(kwnames)
		var iterableVal val.Value
		hasIterable := false
		var startVal val.Value
		hasStart := false
		if posCount > 2 {
			return val.RaiseTypeError(ctx, "enumerate() takes at most 2 arguments")
		}
		if posCount >= 1 {
			iterableVal = args[0]
			hasIterable = true
		}
		if posCount == 2 {
			startVal = args[1]
			hasStart = true
		}
		for i, kn := range kwnames {
			v := args[posCount+i]
			switch kn.AsString() {
			case "iterable":
				if hasIterable {
					return val.RaiseTypeError(ctx, "argument for enumerate() given by name ('iterable') and position (1)")
				}
				iterableVal = v
				hasIterable = true
			case "start":
				if hasStart {
					return val.RaiseTypeError(ctx, "argument for enumerate() given by name ('start') and position (2)")
				}
				startVal = v
				hasStart = true
			default:
				return val.RaiseTypeError(ctx, "'"+kn.AsString()+"' is an invalid keyword argument for enumerate()")
			}
		}
		if !hasIterable {
			return val.RaiseTypeError(ctx, "enumerate() missing required argument 'iterable'")
		}
		it := iterFor(ctx, iterableVal)
		if it == nil {
			return val.NoneVal()
		}
		if hasStart {
			if startVal.IsBigInt() {
				return val.NewEnumerateBigIterVal(val.ObjectVal(&it.Header), startVal)
			}
			if startVal.IsInt64() {
				return val.NewEnumerateIterVal(val.ObjectVal(&it.Header), startVal.AsInt64())
			}
			if startVal.IsBool() {
				if startVal.AsBool() {
					return val.NewEnumerateIterVal(val.ObjectVal(&it.Header), 1)
				}
				return val.NewEnumerateIterVal(val.ObjectVal(&it.Header), 0)
			}
			return val.RaiseTypeError(ctx, "'"+startVal.Type().Name+"' object cannot be interpreted as an integer")
		}
		return val.NewEnumerateIterVal(val.ObjectVal(&it.Header), 0)
	}))

	d.Set(val.InternString("zip"), val.NewBuiltinFuncVal("zip", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		strict := false
		if len(kwnames) > 0 {
			kwStart := len(args) - len(kwnames)
			for i, kn := range kwnames {
				if kn.AsString() != "strict" {
					return val.RaiseTypeError(ctx, "zip() got an unexpected keyword argument '"+kn.AsString()+"'")
				}
				strict = args[kwStart+i].IsTruthy()
			}
			args = args[:kwStart]
		}
		if len(args) == 0 {
			return val.NewIterVal(val.NewListVal())
		}
		subs := make([]val.Value, len(args))
		for i, a := range args {
			it := iterFor(ctx, a)
			if it == nil {
				return val.NoneVal()
			}
			subs[i] = val.ObjectVal(&it.Header)
		}
		return val.NewZipIterVal(subs, strict)
	}))

	d.Set(val.InternString("reversed"), val.NewBuiltinFuncVal("reversed", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "reversed() takes exactly one argument")
		}
		a := args[0]
		if a.IsList() {
			items := a.AsList().Items
			rev := make([]val.Value, len(items))
			for i, v := range items {
				rev[len(items)-1-i] = v
			}
			return val.NewIterVal(val.NewListVal(rev...))
		}
		if a.IsTuple() {
			items := a.AsTuple().Items
			rev := make([]val.Value, len(items))
			for i, v := range items {
				rev[len(items)-1-i] = v
			}
			return val.NewIterVal(val.NewTupleVal(rev...))
		}
		if tp := a.Type(); tp != nil {
			if revFn, _, ok := tp.LookupMRO(val.InternString("__reversed__")); ok && !revFn.IsNone() {
				return ctx.Invoke1(revFn, a)
			}
		}
		return val.RaiseTypeError(ctx, "object is not reversible")
	}))

	d.Set(val.InternString("sorted"), val.NewBuiltinFuncVal("sorted", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "sorted() takes at least 1 argument")
		}
		arg := args[0]
		var items []val.Value
		switch {
		case arg.IsList():
			src := arg.AsList().Items
			items = make([]val.Value, len(src))
			copy(items, src)
		case arg.IsTuple():
			src := arg.AsTuple().Items
			items = make([]val.Value, len(src))
			copy(items, src)
		case arg.IsGenerator():
			gen := arg.AsGenerator()
			for {
				v, status := gen.Send(ctx, val.NoneVal())
				if status == val.IterExhausted || status == val.IterError {
					if ctx != nil && ctx.HasException() {
						return val.NoneVal()
					}
					break
				}
				items = append(items, v)
			}
		default:
			it := iterFor(ctx, arg)
			if it == nil {
				return val.NoneVal()
			}
			for {
				v, ok := it.Next()
				if !ok {
					break
				}
				items = append(items, v)
			}
		}
		var keyFunc val.Value
		reverse := false
		if len(kwnames) > 0 {
			kwStart := len(args) - len(kwnames)
			for i, kn := range kwnames {
				if kn.AsString() == "reverse" {
					reverse = args[kwStart+i].IsTruthy()
				} else if kn.AsString() == "key" {
					keyFunc = args[kwStart+i]
				}
			}
		}

		if !val.SortValues(ctx, items, keyFunc, reverse) {
			return val.NoneVal()
		}
		return val.NewListVal(items...)
	}))

	// map & filter
	d.Set(val.InternString("map"), val.NewBuiltinFuncVal("map", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			return val.RaiseTypeError(ctx, "map() must have at least two arguments")
		}
		fn := args[0]
		if len(args) == 2 {
			it := iterFor(ctx, args[1])
			if it == nil {
				return val.NoneVal()
			}
			var results []val.Value
			for {
				item, ok := it.Next()
				if !ok {
					break
				}
				results = append(results, ctx.Invoke1(fn, item))
				if ctx != nil && ctx.HasException() {
					return val.NoneVal()
				}
			}
			return val.NewIterVal(val.NewListVal(results...))
		}

		// Multiple iterables
		iters := make([]*val.PyIter, len(args)-1)
		for i := 1; i < len(args); i++ {
			it := iterFor(ctx, args[i])
			if it == nil {
				return val.NoneVal()
			}
			iters[i-1] = it
		}
		var results []val.Value
		callArgs := make([]val.Value, len(iters))
		for {
			exhausted := false
			for i := range iters {
				item, ok := iters[i].Next()
				if !ok {
					exhausted = true
					break
				}
				callArgs[i] = item
			}
			if exhausted {
				break
			}
			results = append(results, ctx.Call(fn, callArgs, nil))
			if ctx != nil && ctx.HasException() {
				return val.NoneVal()
			}
		}
		return val.NewIterVal(val.NewListVal(results...))
	}))

	d.Set(val.InternString("filter"), val.NewBuiltinFuncVal("filter", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			return val.RaiseTypeError(ctx, "filter expected 2 arguments")
		}
		fn := args[0]
		it := iterFor(ctx, args[1])
		if it == nil {
			return val.NoneVal()
		}
		var results []val.Value
		for {
			item, ok := it.Next()
			if !ok {
				break
			}
			if fn.IsNone() {
				if item.IsTruthy() {
					results = append(results, item)
				}
			} else {
				res := ctx.Invoke1(fn, item)
				if ctx != nil && ctx.HasException() {
					return val.NoneVal()
				}
				if res.IsTruthy() {
					results = append(results, item)
				}
			}
		}
		return val.NewIterVal(val.NewListVal(results...))
	}))

	// numbers: bin, hex, oct, ord, chr, divmod, round, pow
	d.Set(val.InternString("bin"), val.NewBuiltinFuncVal("bin", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "bin() takes exactly one argument")
		}
		if val.IsAnyInt(args[0]) {
			bi := val.ToBigInt(args[0])
			if bi.Sign() < 0 {
				return val.NewStringVal("-0b" + new(big.Int).Abs(bi).Text(2))
			}
			return val.NewStringVal("0b" + bi.Text(2))
		}
		return val.NewStringVal(fmt.Sprintf("%#b", args[0].AsInt64()))
	}))

	d.Set(val.InternString("hex"), val.NewBuiltinFuncVal("hex", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "hex() takes exactly one argument")
		}
		if val.IsAnyInt(args[0]) {
			bi := val.ToBigInt(args[0])
			if bi.Sign() < 0 {
				return val.NewStringVal("-0x" + new(big.Int).Abs(bi).Text(16))
			}
			return val.NewStringVal("0x" + bi.Text(16))
		}
		return val.NewStringVal(fmt.Sprintf("%#x", args[0].AsInt64()))
	}))

	d.Set(val.InternString("oct"), val.NewBuiltinFuncVal("oct", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "oct() takes exactly one argument")
		}
		if val.IsAnyInt(args[0]) {
			bi := val.ToBigInt(args[0])
			if bi.Sign() < 0 {
				return val.NewStringVal("-0o" + new(big.Int).Abs(bi).Text(8))
			}
			return val.NewStringVal("0o" + bi.Text(8))
		}
		return val.NewStringVal(fmt.Sprintf("%#o", args[0].AsInt64()))
	}))

	d.Set(val.InternString("chr"), val.NewBuiltinFuncVal("chr", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "chr() takes exactly one argument")
		}
		return val.NewStringVal(wtf8FromCodePoint(args[0].AsInt64()))
	}))

	d.Set(val.InternString("ord"), val.NewBuiltinFuncVal("ord", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "ord() takes exactly one argument")
		}
		a := args[0]
		switch {
		case a.IsAnyString():
			s := a.AsString()
			n := wtf8RuneCount(s)
			if n != 1 {
				return val.RaiseTypeError(ctx, "ord() expected a character, but string of length "+strconv.Itoa(n)+" found")
			}
			r, _ := wtf8DecodeRuneAt(s, 0)
			return val.Int64Val(int64(r))
		case a.IsBytes():
			b := a.AsBytes().Data
			if len(b) != 1 {
				return val.RaiseTypeError(ctx, "ord() expected a character, but string of length "+strconv.Itoa(len(b))+" found")
			}
			return val.Int64Val(int64(b[0]))
		case a.IsByteArray():
			if bv, ok := val.ByteArraySingleByte(a); ok {
				return val.Int64Val(int64(bv))
			}
			return val.RaiseTypeError(ctx, "ord() expected a character, but string of length "+strconv.Itoa(val.ByteArrayLen(a))+" found")
		default:
			s := a.AsString()
			n := wtf8RuneCount(s)
			if n != 1 {
				return val.RaiseTypeError(ctx, "ord() expected a character, but string of length "+strconv.Itoa(n)+" found")
			}
			r, _ := wtf8DecodeRuneAt(s, 0)
			return val.Int64Val(int64(r))
		}
	}))

	d.Set(val.InternString("divmod"), val.NewBuiltinFuncVal("divmod", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			return val.RaiseTypeError(ctx, "divmod expected 2 arguments")
		}
		a := args[0]
		b := args[1]
		// Fast path: both operands are numeric primitives (int/bool/BigInt/float).
		if isNumericPrim(a) && isNumericPrim(b) {
			return divmodFloorMod(ctx, a, b)
		}
		// Standard data-model dispatch, mirroring CPython's binary-op protocol:
		// when b is a strict subclass of a and overloads __rdivmod__, b's
		// reflected method runs first; then a.__divmod__(b); then b.__rdivmod__(a);
		// and finally // + % as a fallback for native types that only implement
		// those (e.g. timedelta).
		if ctx != nil {
			aType := a.Type()
			bType := b.Type()
			isStrictSub := aType != bType && val.IsSubclass(bType, aType)
			bRev, _, bHas := bType.LookupMRO(val.DunderRDivMod)
			triedReflected := false
			if isStrictSub && bHas {
				aRev, _, aHas := aType.LookupMRO(val.DunderRDivMod)
				if !aHas || aRev != bRev {
					triedReflected = true
					if res := ctx.Invoke2(bRev, b, a); !res.IsNotImplemented() {
						return res
					}
				}
			}
			if fn, _, ok := aType.LookupMRO(dunderDivmod); ok {
				if res := ctx.Invoke2(fn, a, b); !res.IsNotImplemented() {
					return res
				}
			}
			if bHas && !triedReflected {
				if res := ctx.Invoke2(bRev, b, a); !res.IsNotImplemented() {
					return res
				}
			}
		}
		return divmodFloorMod(ctx, a, b)
	}))

	d.Set(val.InternString("pow"), val.NewBuiltinFuncVal("pow", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			return val.RaiseTypeError(ctx, "pow expected at least 2 arguments")
		}
		if len(args) > 2 && !args[2].IsNone() {
			// Three-argument pow: fast path for ints, otherwise delegate to __pow__ with mod.
			if isPowIntLike(args[0]) && isPowIntLike(args[1]) && isPowIntLike(args[2]) {
				base := val.ToBigInt(args[0])
				exp := val.ToBigInt(args[1])
				mod := val.ToBigInt(args[2])
				if mod.Sign() == 0 {
					return val.RaiseValueError(ctx, "pow() 3rd argument cannot be 0")
				}

				res := new(big.Int).Exp(base, exp, mod)
				if res.IsInt64() {
					return val.Int64Val(res.Int64())
				}
				return val.NewBigIntVal(res)
			}
			if fn, _, ok := args[0].Type().LookupMRO(val.InternString("__pow__")); ok {
				res := ctx.Invoke3(fn, args[0], args[1], args[2])
				if !res.IsNotImplemented() {
					return res
				}
			}
			return val.RaiseTypeError(ctx, "pow() 3rd argument not allowed unless all arguments are integers")
		}
		return val.PowCtx(ctx, args[0], args[1])
	}))

	d.Set(val.InternString("round"), val.NewBuiltinFuncVal("round", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "round() takes at least 1 argument")
		}
		// Generic __round__ delegation (covers Decimal and other numeric types).
		if fn, _, ok := args[0].Type().LookupMRO(val.InternString("__round__")); ok {
			// Avoid infinite recursion for int/float which also have __round__? Prefer native fast path below for those?
			// Only delegate when type is not int/bool/float/BigInt.
			t := args[0].Type()
			if t != val.IntType && t != val.BigIntType && t != val.FloatType && t != val.BoolType {
				var res val.Value
				if len(args) == 1 {
					res = ctx.Invoke1(fn, args[0])
				} else {
					res = ctx.Invoke2(fn, args[0], args[1])
				}
				if !res.IsNotImplemented() && !ctx.HasException() {
					return res
				}
				if ctx.HasException() {
					return val.NoneVal()
				}
			}
		}
		num := args[0]
		digits := int64(0)
		if len(args) > 1 && args[1].IsInt64() {
			digits = args[1].AsInt64()
		}
		f := float64(0)
		if num.IsFloat64() {
			f = num.AsFloat64()
		} else if num.IsInt64() {
			if len(args) == 1 {
				return num
			}
			f = float64(num.AsInt64())
		}
		if digits == 0 && len(args) == 1 {
			return val.Int64Val(int64(math.Round(f)))
		}
		pow := math.Pow(10, float64(digits))
		rounded := math.Round(f*pow) / pow
		return val.Float64Val(rounded)
	}))

	// vars
	d.Set(val.InternString("vars"), val.NewBuiltinFuncVal("vars", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		vmInstance := ctx.VM.(*VM)
		if len(args) == 0 {
			frameIdx := vmInstance.activeFrameIdx
			if frameIdx >= 0 && frameIdx < len(vmInstance.frames) {
				fVal := vmInstance.materializeFrame(frameIdx)
				if fVal.IsFrame() {
					f := fVal.AsFrame()
					if !f.LocalsProxy.IsNone() {
						return f.LocalsProxy
					}
					proxy := &val.PyLocalsProxy{Frame: f}
					f.LocalsProxy = val.NewLocalsProxyVal(proxy)
					return f.LocalsProxy
				}
			}
			return val.DictVal(vmInstance.globals)
		}
		obj := args[0]
		if obj.IsModule() {
			return val.DictVal(obj.AsModule().Dict)
		}
		if obj.IsType() {
			return val.NewMappingProxyVal(val.DictVal(obj.AsType().Dict))
		}
		if obj.IsInstance() {
			inst := obj.AsInstance()
			if inst.Shape != nil && inst.Shape.Type != nil && (inst.Shape.Type.Flags&val.FlagForbidDynamicAttrs) != 0 {
				if ctx != nil {
					ctx.Raise(val.NewTypeError("vars() argument must have __dict__ attribute"))
					return val.NoneVal()
				}
				ctx.Raise(val.NewException(val.TypeErrorType, "vars() argument must have __dict__ attribute"))
				return val.NoneVal()
			}
			if inst.Shape == nil {
				return val.NewDictVal(0)
			}
			return val.NewInstanceDictProxy(inst)
		}
		if obj.IsDict() || obj.IsList() {
			if d := val.GetAttrCtx(ctx, obj, nameDunderDict); d.IsDict() {
				return d
			}
		}
		if ctx != nil {
			ctx.Raise(val.NewTypeError("vars() argument must have __dict__ attribute"))
			return val.NoneVal()
		}
		ctx.Raise(val.NewException(val.TypeErrorType, "vars() argument must have __dict__ attribute"))
		return val.NoneVal()
	}))

	// Dynamic compile, eval, exec
	d.Set(val.InternString("compile"), val.NewBuiltinFuncVal("compile", builtinCompile))

	d.Set(val.InternString("eval"), val.NewBuiltinFuncVal("eval", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		npos := len(args) - len(kwnames)
		if npos < 1 && len(args) < 1 {
			return val.RaiseTypeError(ctx, "eval() takes at least 1 argument")
		}
		var expr val.Value
		globalsVal := val.NoneVal()
		localsVal := val.NoneVal()
		closureVal := val.NoneVal()

		if npos >= 1 {
			expr = args[0]
		}
		if npos >= 2 {
			globalsVal = args[1]
		}
		if npos >= 3 {
			localsVal = args[2]
		}
		if npos >= 4 {
			closureVal = args[3]
		}
		for i, kn := range kwnames {
			argV := args[npos+i]
			switch kn.AsString() {
			case "source", "expression":
				expr = argV
			case "globals":
				globalsVal = argV
			case "locals":
				localsVal = argV
			case "closure":
				closureVal = argV
			}
		}

		vmInstance := ctx.VM.(*VM)
		var co *CodeObject

		switch {
		case expr.Kind() == val.KindCode:
			co = AsCodeObject(expr)
		case expr.IsAnyString() || expr.IsBytes() || expr.IsByteArray() || expr.IsMemoryView():
			srcBytes, _, derr := decodePythonSourceValue(expr)
			if derr != nil {
				return val.RaiseException(ctx, val.SyntaxErrorType, derr.Error())
			}
			compiled, err := vmInstance.engine.CompileDynamic(srcBytes, "<string>", 1)
			if err != nil {
				return val.RaiseException(ctx, val.SyntaxErrorType, err.Error())
			}
			co = compiled
		default:
			return val.RaiseTypeError(ctx, "eval() arg 1 must be a string, bytes or code object")
		}

		var globalsDict *val.PyDict
		switch {
		case globalsVal.IsNone():
			globalsDict = vmInstance.currentGlobals()
			if localsVal.IsNone() {
				localsVal = vmInstance.currentLocalsVal()
			}
		case globalsVal.IsDict():
			globalsDict = globalsVal.AsDict()
			if localsVal.IsNone() {
				localsVal = globalsVal
			}
		default:
			return val.RaiseTypeError(ctx, "globals must be a dict")
		}

		if _, ok := globalsDict.Get(nameDunderBuiltins); !ok {
			if builtinsMod, ok := vmInstance.modules.Get(nameBuiltins); ok {
				globalsDict.Set(nameDunderBuiltins, builtinsMod)
			} else {
				globalsDict.Set(nameDunderBuiltins, val.DictVal(vmInstance.builtins))
			}
		}

		var cells []val.Value
		if !closureVal.IsNone() && closureVal.IsTuple() {
			cells = closureVal.AsTuple().Items
		}

		res := vmInstance.runNestedCode(co, globalsDict, localsVal, cells)
		if !vmInstance.unhandledException.IsNone() && vmInstance.unhandledException.HeaderPtr() != nil {
			exc := vmInstance.unhandledException
			vmInstance.unhandledException = val.NoneVal()
			return val.RaiseExceptionVal(ctx, exc)
		}
		return res
	}))

	d.Set(val.InternString("exec"), val.NewBuiltinFuncVal("exec", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		npos := len(args) - len(kwnames)
		if npos < 1 && len(args) < 1 {
			return val.RaiseTypeError(ctx, "exec() takes at least 1 argument")
		}
		var codeObj val.Value
		globalsVal := val.NoneVal()
		localsVal := val.NoneVal()
		closureVal := val.NoneVal()

		if npos >= 1 {
			codeObj = args[0]
		}
		if npos >= 2 {
			globalsVal = args[1]
		}
		if npos >= 3 {
			localsVal = args[2]
		}
		if npos >= 4 {
			closureVal = args[3]
		}
		for i, kn := range kwnames {
			argV := args[npos+i]
			switch kn.AsString() {
			case "source", "code":
				codeObj = argV
			case "globals":
				globalsVal = argV
			case "locals":
				localsVal = argV
			case "closure":
				closureVal = argV
			}
		}

		vmInstance := ctx.VM.(*VM)
		var co *CodeObject

		switch {
		case codeObj.Kind() == val.KindCode:
			co = AsCodeObject(codeObj)
		case codeObj.IsAnyString() || codeObj.IsBytes() || codeObj.IsByteArray() || codeObj.IsMemoryView():
			srcBytes, _, derr := decodePythonSourceValue(codeObj)
			if derr != nil {
				return val.RaiseException(ctx, val.SyntaxErrorType, derr.Error())
			}
			compiled, err := vmInstance.engine.CompileDynamic(srcBytes, "<string>", 0)
			if err != nil {
				return val.RaiseException(ctx, val.SyntaxErrorType, err.Error())
			}
			co = compiled
		default:
			return val.RaiseTypeError(ctx, "exec() arg 1 must be a string, bytes or code object")
		}

		var globalsDict *val.PyDict
		switch {
		case globalsVal.IsNone():
			globalsDict = vmInstance.currentGlobals()
			if localsVal.IsNone() {
				localsVal = vmInstance.currentLocalsVal()
			}
		case globalsVal.IsDict():
			globalsDict = globalsVal.AsDict()
			if localsVal.IsNone() {
				localsVal = globalsVal
			}
		default:
			return val.RaiseTypeError(ctx, "globals must be a dict")
		}

		if _, ok := globalsDict.Get(nameDunderBuiltins); !ok {
			if builtinsMod, ok := vmInstance.modules.Get(nameBuiltins); ok {
				globalsDict.Set(nameDunderBuiltins, builtinsMod)
			} else {
				globalsDict.Set(nameDunderBuiltins, val.DictVal(vmInstance.builtins))
			}
		}

		var cells []val.Value
		if !closureVal.IsNone() && closureVal.IsTuple() {
			cells = closureVal.AsTuple().Items
		}

		vmInstance.runNestedCode(co, globalsDict, localsVal, cells)
		if !vmInstance.unhandledException.IsNone() && vmInstance.unhandledException.HeaderPtr() != nil {
			exc := vmInstance.unhandledException
			vmInstance.unhandledException = val.NoneVal()
			return val.RaiseExceptionVal(ctx, exc)
		}
		return val.NoneVal()
	}))

	// __import__
	d.Set(val.InternString("__import__"), val.NewBuiltinFuncVal("__import__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.RaiseTypeError(ctx, "__import__() takes at least 1 argument")
		}
		pa := posArgs(args, kwnames)
		name := args[0].AsString()
		if len(pa) > 0 {
			name = pa[0].AsString()
		}
		level := 0
		var callerGlobals *val.PyDict
		var fromList []string
		parseFromList := func(v val.Value) {
			if v.IsList() {
				for _, item := range v.AsList().Items {
					if item.IsAnyString() {
						fromList = append(fromList, item.AsString())
					}
				}
			} else if v.IsTuple() {
				for _, item := range v.AsTuple().Items {
					if item.IsAnyString() {
						fromList = append(fromList, item.AsString())
					}
				}
			}
		}

		if len(pa) > 1 && pa[1].IsDict() {
			callerGlobals = pa[1].AsDict()
		}
		if len(pa) > 3 {
			parseFromList(pa[3])
		}
		if len(pa) > 4 && pa[4].IsInt64() {
			level = int(pa[4].AsInt64())
		}
		// Keyword overrides.
		if v, ok := kwArg(args, kwnames, "globals"); ok && v.IsDict() {
			callerGlobals = v.AsDict()
		}
		if v, ok := kwArg(args, kwnames, "fromlist"); ok && !v.IsNone() {
			fromList = nil
			parseFromList(v)
		}
		if v, ok := kwArg(args, kwnames, "level"); ok && v.IsInt64() {
			level = int(v.AsInt64())
		}
		// Also support 'locals' kw (ignored, but must not confuse positional parsing).
		// Note: 'locals' is args[2], no effect on import.

		vmInstance := ctx.VM.(*VM)
		returnLeaf := len(fromList) > 0
		modVal, err := vmInstance.ImportModule(name, level, returnLeaf, callerGlobals)
		if !vmInstance.unhandledException.IsNone() && vmInstance.unhandledException.HeaderPtr() != nil {
			exc := vmInstance.unhandledException
			vmInstance.unhandledException = val.NoneVal()
			return val.RaiseExceptionVal(ctx, exc)
		}
		if err != nil {
			return val.RaiseExceptionVal(ctx, panicToPyException(err))
		}

		if len(fromList) > 0 {
			for _, sym := range fromList {
				_, _ = vmInstance.ImportFrom(modVal, sym, callerGlobals)
				if !vmInstance.unhandledException.IsNone() && vmInstance.unhandledException.HeaderPtr() != nil {
					exc := vmInstance.unhandledException
					vmInstance.unhandledException = val.NoneVal()
					return val.RaiseExceptionVal(ctx, exc)
				}
			}
		}

		return modVal
	}))

	// breakpoint & help
	d.Set(val.InternString("breakpoint"), val.NewBuiltinFuncVal("breakpoint", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))

	d.Set(val.InternString("help"), val.NewBuiltinFuncVal("help", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			docVal, _ := vmGetAttrSafe(ctx, args[0], "__doc__")
			if docVal.IsAnyString() {
				fmt.Println(docVal.AsString())
			}
		}
		return val.NoneVal()
	}))

	d.Set(val.InternString("input"), val.NewBuiltinFuncVal("input", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		prompt := ""
		if len(args) > 0 {
			prompt = args[0].String()
		}
		if vmInstance, ok := ctx.VM.(*VM); ok && vmInstance.engine.inputHook != nil {
			line, err := vmInstance.engine.inputHook(prompt)
			if err != nil {
				return val.RaiseException(ctx, val.EOFErrorType, "EOF when reading a line")
			}
			return val.NewStringVal(line)
		}
		if prompt != "" {
			fmt.Print(prompt)
		}
		var line string
		_, _ = fmt.Scanln(&line)
		return val.NewStringVal(line)
	}))
}

func builtinIsInstance(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.RaiseTypeError(ctx, "isinstance expected 2 arguments")
	}
	return val.BoolVal(checkIsInstance(ctx, args[0], args[1]))
}

func spoofedInstanceClass(ctx *val.ExecContext, obj val.Value) (*val.PyType, bool) {
	if !obj.IsInstance() {
		return nil, false
	}
	if spoofedCls, ok := obj.AsInstance().GetAttr(nameClass); ok && spoofedCls.IsType() {
		return spoofedCls.AsType(), true
	}
	desc, _, ok := obj.Type().LookupMRO(nameClass)
	if !ok {
		return nil, false
	}
	if desc.IsProperty() {
		p := desc.AsProperty()
		if val.IsCallable(p.FGet) {
			spoofedCls := ctx.Invoke1(p.FGet, obj)
			if ctx.HasException() {
				ctx.ClearException()
				return nil, false
			}
			if spoofedCls.IsType() {
				return spoofedCls.AsType(), true
			}
		}
		return nil, false
	}
	if getFn, _, hasGet := desc.Type().LookupMRO(val.DunderGet); hasGet && val.IsCallable(getFn) {
		spoofedCls := ctx.Invoke3(getFn, desc, obj, val.TypeVal(obj.Type()))
		if ctx.HasException() {
			ctx.ClearException()
			return nil, false
		}
		if spoofedCls.IsType() {
			return spoofedCls.AsType(), true
		}
	}
	return nil, false
}

func invokeTypeCheckDunder(ctx *val.ExecContext, fn, target, arg val.Value) val.Value {
	if !fn.IsFunction() && !fn.IsBuiltinFunc() {
		bound := val.BindDunder(ctx, fn, target)
		if ctx != nil && ctx.HasException() {
			return val.BoolVal(false)
		}
		return ctx.Invoke1(bound, arg)
	}
	return ctx.Invoke2(fn, target, arg)
}

func checkIsInstance(ctx *val.ExecContext, obj, target val.Value) bool {
	if target.IsType() {
		tp := target.AsType()
		meta := tp.Header.Type
		if meta == nil || meta == val.TypeType {
			if obj.Type() == tp || val.IsSubclass(obj.Type(), tp) {
				return true
			}
			if spoofed, ok := spoofedInstanceClass(ctx, obj); ok {
				return val.IsSubclass(spoofed, tp)
			}
			return false
		}
	}
	if target.IsTuple() {
		for _, item := range target.AsTuple().Items {
			if checkIsInstance(ctx, obj, item) {
				return true
			}
		}
		return false
	}
	targetType := target.Type()
	if fn, _, ok := targetType.LookupMRO(nameInstanceCheck); ok {
		res := invokeTypeCheckDunder(ctx, fn, target, obj)
		return res.IsTruthy()
	}
	if target.IsType() {
		if val.IsSubclass(obj.Type(), target.AsType()) {
			return true
		}
		if spoofed, ok := spoofedInstanceClass(ctx, obj); ok {
			return val.IsSubclass(spoofed, target.AsType())
		}
		return false
	}
	return false
}

func builtinIsSubclass(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 2 {
		return val.RaiseTypeError(ctx, "issubclass expected 2 arguments")
	}
	return val.BoolVal(checkIsSubclass(ctx, args[0], args[1]))
}

func checkIsSubclass(ctx *val.ExecContext, cls, target val.Value) bool {
	if target.IsTuple() {
		for _, item := range target.AsTuple().Items {
			if checkIsSubclass(ctx, cls, item) {
				return true
			}
		}
		return false
	}
	targetType := target.Type()
	if fn, _, ok := targetType.LookupMRO(nameSubclassCheck); ok {
		res := invokeTypeCheckDunder(ctx, fn, target, cls)
		return res.IsTruthy()
	}
	if !cls.IsType() {
		val.RaiseTypeError(ctx, "issubclass() arg 1 must be a class")
		return false
	}
	if target.IsType() {
		return val.IsSubclass(cls.AsType(), target.AsType())
	}
	return false
}

func vmGetAttrSafe(ctx *val.ExecContext, obj val.Value, name string) (res val.Value, ok bool) {
	return vmGetAttrSafeVal(ctx, obj, val.InternString(name))
}

func vmGetAttrSafeVal(ctx *val.ExecContext, obj, name val.Value) (val.Value, bool) {
	interned := val.InternValue(name)
	v, found := val.LookupAttrOptional(ctx, obj, interned)
	if !found {
		return val.NoneVal(), false
	}
	if ctx != nil && ctx.HasException() {
		if val.IsInstance(ctx.ActiveException, val.AttributeErrorType) {
			ctx.ClearException()
			return val.NoneVal(), false
		}
		return val.NoneVal(), false
	}
	return v, true
}

// adaptNativeIter wraps any non-KindIter value exposing TpIterNext in a
// checkptr-safe KindIter adapter. It covers both self-returning iterators
// (TpIter returns self, e.g. _tee) and separate KindNative iterator
// instances, avoiding unsafe *val.PyIter casts on KindNative headers.
func adaptNativeIter(ctx *val.ExecContext, o val.Value) (*val.PyIter, bool) {
	if o.IsIter() {
		return o.AsIter(), true
	}
	tp := o.Type()
	if tp == nil || tp.Slots.TpIterNext == nil {
		return nil, false
	}
	nextFn := tp.Slots.TpIterNext
	obj := o
	return val.NewIterValWithNext(func() (val.Value, bool) {
		v, status := nextFn(ctx, obj)
		if status == val.IterYielded {
			return v, true
		}
		if status == val.IterError && ctx != nil && ctx.HasException() && val.IsInstance(ctx.ActiveException, val.StopIterationType) {
			ctx.ClearException()
		}
		return val.NoneVal(), false
	}).AsIter(), true
}

// iterFor returns a *val.PyIter over any Python iterable, honouring the
// __iter__/__next__ protocol for user-defined and native iterator objects.
func iterFor(ctx *val.ExecContext, o val.Value) *val.PyIter {
	if o.IsIter() {
		return o.AsIter()
	}
	if !o.IsGenerator() {
		if tpIter := o.Type().Slots.TpIter; tpIter != nil {
			res := tpIter(ctx, o)
			if ctx != nil && ctx.HasException() {
				return nil
			}
			if !res.IsGenerator() {
				if it, ok := adaptNativeIter(ctx, res); ok {
					return it
				}
			}
			o = res
		} else if iterFn, _, ok := o.Type().LookupMRO(nameIter); ok && !iterFn.IsNone() && !isPrimitiveIterable(o) {
			var res val.Value
			if !iterFn.IsFunction() && !iterFn.IsBuiltinFunc() {
				bound := val.BindDunder(ctx, iterFn, o)
				if ctx != nil && ctx.HasException() {
					return nil
				}
				res = ctx.Invoke0(bound)
			} else {
				res = ctx.Invoke1(iterFn, o)
			}
			if ctx != nil && ctx.HasException() {
				return nil
			}
			if !res.IsGenerator() {
				if it, ok := adaptNativeIter(ctx, res); ok {
					return it
				}
			}
			o = res
		}
	}
	if it, ok := adaptNativeIter(ctx, o); ok && !o.IsGenerator() {
		// o itself is a native iterator (e.g. KindNative with TpIterNext):
		// use the adapter directly and skip NewIterVal to stay checkptr-safe.
		// Generators keep the dedicated IterKindGenerator path below.
		if o.Kind() == val.KindNative {
			return it
		}
	}
	it := val.NewIterVal(o).AsIter()
	if it.Kind != val.IterKindInvalid {
		return it
	}
	tp := o.Type()
	if nextFn := tp.Slots.TpIterNext; nextFn != nil {
		return val.NewIterValWithNext(func() (val.Value, bool) {
			v, status := nextFn(ctx, o)
			if status == val.IterYielded {
				return v, true
			}
			if status == val.IterError && ctx.HasException() && val.IsInstance(ctx.ActiveException, val.StopIterationType) {
				ctx.ClearException()
			}
			return val.NoneVal(), false
		}).AsIter()
	}
	if nextFn, _, ok := tp.LookupMRO(nameNext); ok {
		if !nextFn.IsFunction() && !nextFn.IsBuiltinFunc() {
			bound := val.BindDunder(ctx, nextFn, o)
			if ctx != nil && ctx.HasException() {
				return nil
			}
			return val.NewIterValWithNext(func() (val.Value, bool) {
				v := ctx.Invoke0(bound)
				if ctx != nil && ctx.HasException() {
					if val.IsInstance(ctx.ActiveException, val.StopIterationType) {
						ctx.ClearException()
					}
					return val.NoneVal(), false
				}
				return v, true
			}).AsIter()
		}
		return val.NewIterValWithNext(func() (val.Value, bool) {
			v := ctx.Invoke1(nextFn, o)
			if ctx != nil && ctx.HasException() {
				if val.IsInstance(ctx.ActiveException, val.StopIterationType) {
					ctx.ClearException()
				}
				return val.NoneVal(), false
			}
			return v, true
		}).AsIter()
	}
	if seq := val.NewSeqIter(ctx, o); seq.IsIter() {
		return seq.AsIter()
	}
	val.RaiseTypeError(ctx, "'"+tp.Name+"' object is not iterable")
	return nil
}

func isPrimitiveIterable(o val.Value) bool {
	return o.IsList() || o.IsTuple() || o.IsDict() || o.IsSet() || o.IsRange() || o.IsHeapRange() || o.IsAnyString()
}

// dunderDivmod is the forward data-model slot name for divmod(). pkg/val only
// pre-interns the reflected spelling (val.DunderRDivMod), so intern the forward
// one here; both are shared interned strings.
var dunderDivmod = val.InternString("__divmod__")

// isNumericPrim reports whether v is an int, bool, BigInt, or float primitive,
// which use the direct // + % divmod path.
func isNumericPrim(v val.Value) bool {
	return v.IsBool() || v.IsInt64() || v.IsFloat64() || v.Type() == val.BigIntType
}

// divmodFloorMod computes (a // b, a % b) for primitive operands and as the
// fallback for native types that only implement __floordiv__/__mod__.
func divmodFloorMod(ctx *val.ExecContext, a, b val.Value) val.Value {
	q := val.FloorDivCtx(ctx, a, b)
	if ctx != nil && ctx.HasException() {
		return val.NoneVal()
	}
	r := val.ModCtx(ctx, a, b)
	if ctx != nil && ctx.HasException() {
		return val.NoneVal()
	}
	return val.NewTupleVal(q, r)
}
