package vm

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/servusdei2018/fython/pkg/val"
)

var (
	inspectInitOnce sync.Once
	ParameterType   *val.PyType
	SignatureType   *val.PyType
	FrameInfoType   *val.PyType
	BoundArgsType   *val.PyType
	BlockFinderType *val.PyType
	EndOfBlockType  *val.PyType
	EmptyType       *val.PyType
	ParamKindType   *val.PyType
	EmptyObject     val.Value
	kindPosOnly     val.Value
	kindPosOrKw     val.Value
	kindVarPos      val.Value
	kindKwOnly      val.Value
	kindVarKw       val.Value
)

var frameInfoFields = []string{"frame", "filename", "lineno", "function", "code_context", "index"}

func isEmptyVal(v val.Value) bool {
	if v.HeaderPtr() == nil {
		return true
	}
	if EmptyObject.HeaderPtr() == nil {
		return false
	}
	return v.HeaderPtr() == EmptyObject.HeaderPtr() && v.IsType() == EmptyObject.IsType()
}

func inspectFormatAnnotation(ctx *val.ExecContext, v val.Value) string {
	if v.IsType() {
		return val.TypeQualName(v.AsType())
	}
	return val.PyRepr(ctx, v)
}

func inspectFormatDefault(ctx *val.ExecContext, v val.Value) string {
	return val.PyRepr(ctx, v)
}

func paramKindToInt(v val.Value) int64 {
	if v.IsInt64() {
		return v.AsInt64()
	}
	// Fallback: try __index__ via int conversion helper.
	if v.HeaderPtr() != nil && v.IsInstance() {
		if iv, ok := v.AsInstance().GetAttr(val.InternString("_value")); ok && iv.IsInt64() {
			return iv.AsInt64()
		}
	}
	return -1
}

func initInspectTypes() {
	inspectInitOnce.Do(func() {
		EmptyType = val.MustNewType("_empty", []*val.PyType{val.ObjectType}, nil)
		EmptyType.Dict.Set(val.InternString("__module__"), val.InternString("inspect"))
		EmptyType.InvalidateVersion()
		EmptyObject = val.TypeVal(EmptyType)

		ParamKindType = val.MustNewType("_ParameterKind", []*val.PyType{val.ObjectType}, nil)
		ParamKindType.Dict.Set(val.InternString("__module__"), val.InternString("inspect"))
		ParamKindType.Dict.Set(val.InternString("__int__"), val.NewBuiltinFuncVal("__int__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.Int64Val(-1)
			}
			return val.Int64Val(paramKindToInt(args[0]))
		}))
		ParamKindType.Dict.Set(val.InternString("__index__"), val.NewBuiltinFuncVal("__index__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.Int64Val(-1)
			}
			return val.Int64Val(paramKindToInt(args[0]))
		}))
		ParamKindType.Dict.Set(val.InternString("__hash__"), val.NewBuiltinFuncVal("__hash__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.Int64Val(0)
			}
			return val.Int64Val(paramKindToInt(args[0]))
		}))
		ParamKindType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 && args[0].IsInstance() {
				if nv, ok := args[0].AsInstance().GetAttr(val.InternString("name")); ok && nv.IsAnyString() {
					return val.NewStringVal("<_ParameterKind." + nv.AsString() + ": " + strconv.FormatInt(paramKindToInt(args[0]), 10) + ">")
				}
			}
			return val.NewStringVal("<_ParameterKind>")
		}))
		ParamKindType.Dict.Set(val.InternString("__str__"), val.NewBuiltinFuncVal("__str__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) >= 1 && args[0].IsInstance() {
				if dv, ok := args[0].AsInstance().GetAttr(val.InternString("description")); ok && dv.IsAnyString() {
					return dv
				}
			}
			return val.NewStringVal("")
		}))
		cmpParamKind := func(op string) val.Value {
			return val.NewBuiltinFuncVal(op, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) < 2 {
					return val.NotImplementedVal()
				}
				a := paramKindToInt(args[0])
				b := paramKindToInt(args[1])
				if a < 0 || b < 0 {
					if op == "__eq__" {
						return val.BoolVal(false)
					}
					if op == "__ne__" {
						return val.BoolVal(true)
					}
					return val.NotImplementedVal()
				}
				switch op {
				case "__eq__":
					return val.BoolVal(a == b)
				case "__ne__":
					return val.BoolVal(a != b)
				case "__lt__":
					return val.BoolVal(a < b)
				case "__le__":
					return val.BoolVal(a <= b)
				case "__gt__":
					return val.BoolVal(a > b)
				case "__ge__":
					return val.BoolVal(a >= b)
				}
				return val.NotImplementedVal()
			})
		}
		for _, op := range []string{"__eq__", "__ne__", "__lt__", "__le__", "__gt__", "__ge__"} {
			ParamKindType.Dict.Set(val.InternString(op), cmpParamKind(op))
		}
		makeParamKind := func(name, desc string, v int64) val.Value {
			inst := val.NewInstanceOfType(ParamKindType)
			inst.AsInstance().SetAttr(val.InternString("name"), val.InternString(name))
			inst.AsInstance().SetAttr(val.InternString("value"), val.Int64Val(v))
			inst.AsInstance().SetAttr(val.InternString("_value"), val.Int64Val(v))
			inst.AsInstance().SetAttr(val.InternString("description"), val.InternString(desc))
			return inst
		}
		kindPosOnly = makeParamKind("POSITIONAL_ONLY", "positional-only", 0)
		kindPosOrKw = makeParamKind("POSITIONAL_OR_KEYWORD", "positional or keyword", 1)
		kindVarPos = makeParamKind("VAR_POSITIONAL", "variadic positional", 2)
		kindKwOnly = makeParamKind("KEYWORD_ONLY", "keyword-only", 3)
		kindVarKw = makeParamKind("VAR_KEYWORD", "variadic keyword", 4)
		ParamKindType.Dict.Set(val.InternString("POSITIONAL_ONLY"), kindPosOnly)
		ParamKindType.Dict.Set(val.InternString("POSITIONAL_OR_KEYWORD"), kindPosOrKw)
		ParamKindType.Dict.Set(val.InternString("VAR_POSITIONAL"), kindVarPos)
		ParamKindType.Dict.Set(val.InternString("KEYWORD_ONLY"), kindKwOnly)
		ParamKindType.Dict.Set(val.InternString("VAR_KEYWORD"), kindVarKw)
		ParamKindType.InvalidateVersion()

		ParameterType = val.MustNewType("Parameter", []*val.PyType{val.ObjectType}, nil)
		ParameterType.Dict.Set(val.InternString("POSITIONAL_ONLY"), kindPosOnly)
		ParameterType.Dict.Set(val.InternString("POSITIONAL_OR_KEYWORD"), kindPosOrKw)
		ParameterType.Dict.Set(val.InternString("VAR_POSITIONAL"), kindVarPos)
		ParameterType.Dict.Set(val.InternString("KEYWORD_ONLY"), kindKwOnly)
		ParameterType.Dict.Set(val.InternString("VAR_KEYWORD"), kindVarKw)
		ParameterType.Dict.Set(val.InternString("empty"), EmptyObject)

		nameKey := val.InternString("name")
		kindKey := val.InternString("kind")
		defaultKey := val.InternString("default")
		annotationKey := val.InternString("annotation")

		ParameterType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 3 {
				ctx.Raise(val.NewException(val.TypeErrorType, "Parameter() takes at least name and kind"))
				return val.NoneVal()
			}
			self := args[0]
			name := args[1]
			kind := args[2]
			var dflt = EmptyObject
			var ann = EmptyObject
			if len(args) > 3 {
				dflt = args[3]
			}
			if len(args) > 4 {
				ann = args[4]
			}
			val.SetAttrCtx(ctx, self, nameKey, name)
			val.SetAttrCtx(ctx, self, kindKey, kind)
			val.SetAttrCtx(ctx, self, defaultKey, dflt)
			val.SetAttrCtx(ctx, self, annotationKey, ann)
			return val.NoneVal()
		}))

		ParameterType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewStringVal("<Parameter>")
			}
			self := args[0]
			name := val.GetAttrCtx(ctx, self, nameKey).AsString()
			kind := paramKindToInt(val.GetAttrCtx(ctx, self, kindKey))
			dflt := val.GetAttrCtx(ctx, self, defaultKey)
			ann := val.GetAttrCtx(ctx, self, annotationKey)

			var prefix string
			switch kind {
			case 2:
				prefix = "*"
			case 4:
				prefix = "**"
			}
			res := prefix + name
			if !isEmptyVal(ann) {
				res += ": " + inspectFormatAnnotation(ctx, ann)
			}
			if !isEmptyVal(dflt) {
				if !isEmptyVal(ann) {
					res += " = " + inspectFormatDefault(ctx, dflt)
				} else {
					res += "=" + inspectFormatDefault(ctx, dflt)
				}
			}
			return val.NewStringVal(fmt.Sprintf("<Parameter %q>", res))
		}))
		ParameterType.Dict.Set(val.InternString("replace"), val.NewBuiltinFuncVal("replace", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "replace() missing self"))
				return val.NoneVal()
			}
			self := args[0]
			name := val.GetAttrCtx(ctx, self, nameKey)
			kind := val.GetAttrCtx(ctx, self, kindKey)
			dflt := val.GetAttrCtx(ctx, self, defaultKey)
			ann := val.GetAttrCtx(ctx, self, annotationKey)
			// positional overrides
			npos := len(args) - len(kwnames)
			if npos > 1 && !args[1].IsNone() {
				name = args[1]
			}
			if npos > 2 && !args[2].IsNone() {
				kind = args[2]
			}
			if npos > 3 && !args[3].IsNone() {
				dflt = args[3]
			}
			if npos > 4 {
				ann = args[4]
			}
			for _, kw := range kwnames {
				ks := kw.AsString()
				idx := len(args) - len(kwnames)
				// find value
				var kv val.Value
				for i, k := range kwnames {
					if k.AsString() == ks {
						kv = args[idx+i]
						break
					}
				}
				switch ks {
				case "name":
					name = kv
				case "kind":
					kind = kv
				case "default":
					dflt = kv
				case "annotation":
					ann = kv
				}
			}
			inst := val.NewInstanceOfType(ParameterType)
			val.SetAttrCtx(ctx, inst, nameKey, name)
			val.SetAttrCtx(ctx, inst, kindKey, kind)
			val.SetAttrCtx(ctx, inst, defaultKey, dflt)
			val.SetAttrCtx(ctx, inst, annotationKey, ann)
			return inst
		}))

		SignatureType = val.MustNewType("Signature", []*val.PyType{val.ObjectType}, nil)
		SignatureType.Dict.Set(val.InternString("empty"), EmptyObject)

		paramsKey := val.InternString("parameters")
		retAnnKey := val.InternString("return_annotation")

		SignatureType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "Signature() requires self"))
				return val.NoneVal()
			}
			self := args[0]
			paramsDict := val.NewDictVal(4)
			if len(args) > 1 && !args[1].IsNone() {
				if args[1].IsDict() {
					paramsDict = args[1]
				} else {
					// CPython-style: iterable of Parameter objects.
					var items []val.Value
					if args[1].IsList() {
						items = args[1].AsList().Items
					} else if args[1].IsTuple() {
						items = args[1].AsTuple().Items
					}
					if items != nil {
						d := val.NewDictVal(len(items)).AsDict()
						for _, p := range items {
							pn := val.GetAttrCtx(ctx, p, val.InternString("name"))
							d.Set(pn, p)
						}
						paramsDict = val.ObjectVal(&d.Header)
					} else {
						paramsDict = args[1]
					}
				}
			}
			var retAnn = EmptyObject
			if len(args) > 2 {
				retAnn = args[2]
			}
			val.SetAttrCtx(ctx, self, paramsKey, paramsDict)
			val.SetAttrCtx(ctx, self, retAnnKey, retAnn)
			return val.NoneVal()
		}))

		SignatureType.Dict.Set(val.InternString("__str__"), val.NewBuiltinFuncVal("__str__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewStringVal("()")
			}
			self := args[0]
			paramsVal := val.GetAttrCtx(ctx, self, paramsKey)
			var parts []string
			renderSlash := false
			sawVarPos := false
			var needBareStar bool
			if paramsVal.IsDict() {
				// Detect bare * need: keyword-only present without *args.
				hasVarPos := false
				hasKwOnly := false
				for _, entry := range paramsVal.AsDict().Items() {
					k := paramKindToInt(val.GetAttrCtx(ctx, entry.Value, kindKey))
					if k == 2 {
						hasVarPos = true
					}
					if k == 3 {
						hasKwOnly = true
					}
				}
				needBareStar = hasKwOnly && !hasVarPos
				bareStarEmitted := false
				for _, entry := range paramsVal.AsDict().Items() {
					param := entry.Value
					pName := val.GetAttrCtx(ctx, param, nameKey).AsString()
					pKind := paramKindToInt(val.GetAttrCtx(ctx, param, kindKey))
					pDflt := val.GetAttrCtx(ctx, param, defaultKey)
					pAnn := val.GetAttrCtx(ctx, param, annotationKey)

					if pKind == 0 {
						renderSlash = true
					} else if renderSlash {
						parts = append(parts, "/")
						renderSlash = false
					}
					if needBareStar && !bareStarEmitted && pKind == 3 {
						parts = append(parts, "*")
						bareStarEmitted = true
					}

					prefix := ""
					switch pKind {
					case 2:
						prefix = "*"
						sawVarPos = true
					case 4:
						prefix = "**"
					}
					_ = sawVarPos
					itemStr := prefix + pName
					if !isEmptyVal(pAnn) {
						itemStr += ": " + inspectFormatAnnotation(ctx, pAnn)
					}
					if !isEmptyVal(pDflt) {
						if !isEmptyVal(pAnn) {
							itemStr += " = " + inspectFormatDefault(ctx, pDflt)
						} else {
							itemStr += "=" + inspectFormatDefault(ctx, pDflt)
						}
					}
					parts = append(parts, itemStr)
				}
				if renderSlash {
					parts = append(parts, "/")
				}
			}
			res := "(" + strings.Join(parts, ", ") + ")"
			retAnn := val.GetAttrCtx(ctx, self, retAnnKey)
			if !isEmptyVal(retAnn) {
				res += " -> " + inspectFormatAnnotation(ctx, retAnn)
			}
			return val.NewStringVal(res)
		}))
		SignatureType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewStringVal("<Signature ()>")
			}
			strFn, ok := SignatureType.Dict.Get(val.InternString("__str__"))
			var s string
			if ok {
				sv := ctx.Invoke1(strFn, args[0])
				if !ctx.HasException() && sv.IsAnyString() {
					s = sv.AsString()
				}
			}
			return val.NewStringVal(fmt.Sprintf("<Signature %s>", s))
		}))
		SignatureType.Dict.Set(val.InternString("replace"), val.NewBuiltinFuncVal("replace", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "replace() missing self"))
				return val.NoneVal()
			}
			self := args[0]
			paramsVal := val.GetAttrCtx(ctx, self, paramsKey)
			retAnn := val.GetAttrCtx(ctx, self, retAnnKey)
			npos := len(args) - len(kwnames)
			if npos > 1 && !args[1].IsNone() {
				paramsVal = args[1]
			}
			if npos > 2 {
				retAnn = args[2]
			}
			for i, kw := range kwnames {
				v := args[len(args)-len(kwnames)+i]
				switch kw.AsString() {
				case "parameters":
					paramsVal = v
				case "return_annotation":
					retAnn = v
				}
			}
			if !paramsVal.IsDict() {
				var items []val.Value
				hasItems := false
				if paramsVal.IsList() {
					items = paramsVal.AsList().Items
					hasItems = true
				} else if paramsVal.IsTuple() {
					items = paramsVal.AsTuple().Items
					hasItems = true
				} else if lv := ctx.Call(val.TypeVal(val.ListType), []val.Value{paramsVal}, nil); !ctx.HasException() && lv.IsList() {
					items = lv.AsList().Items
					hasItems = true
				} else if ctx.HasException() {
					return val.NoneVal()
				}
				if hasItems {
					pd := val.NewDictVal(len(items))
					for _, p := range items {
						pn := val.GetAttrCtx(ctx, p, nameKey)
						if ctx.HasException() {
							return val.NoneVal()
						}
						pd.AsDict().Set(pn, p)
					}
					paramsVal = pd
				}
			}
			inst := val.NewInstanceOfType(SignatureType)
			val.SetAttrCtx(ctx, inst, paramsKey, paramsVal)
			val.SetAttrCtx(ctx, inst, retAnnKey, retAnn)
			return inst
		}))
		SignatureType.Dict.Set(val.InternString("bind"), val.NewBuiltinFuncVal("bind", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "bind() missing self"))
				return val.NoneVal()
			}
			return signatureBind(ctx, args[0], args[1:], kwnames, false)
		}))
		SignatureType.Dict.Set(val.InternString("bind_partial"), val.NewBuiltinFuncVal("bind_partial", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "bind_partial() missing self"))
				return val.NoneVal()
			}
			return signatureBind(ctx, args[0], args[1:], kwnames, true)
		}))

		BoundArgsType = val.MustNewType("BoundArguments", []*val.PyType{val.ObjectType}, nil)
		BoundArgsType.Dict.Set(val.InternString("__module__"), val.InternString("inspect"))
		BoundArgsType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			if len(args) > 1 {
				val.SetAttrCtx(ctx, self, val.InternString("signature"), args[1])
			}
			if len(args) > 2 {
				val.SetAttrCtx(ctx, self, val.InternString("arguments"), args[2])
			} else {
				val.SetAttrCtx(ctx, self, val.InternString("arguments"), val.NewDictVal(0))
			}
			return val.NoneVal()
		}))
		BoundArgsType.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewStringVal("<BoundArguments ()>")
			}
			sig := val.GetAttrCtx(ctx, args[0], val.InternString("signature"))
			argDict := val.GetAttrCtx(ctx, args[0], val.InternString("arguments"))
			var parts []string
			if argDict.IsDict() {
				for _, e := range argDict.AsDict().Items() {
					parts = append(parts, e.Key.AsString()+"="+val.PyRepr(ctx, e.Value))
				}
			}
			_ = sig
			return val.NewStringVal(fmt.Sprintf("<BoundArguments (%s)>", strings.Join(parts, ", ")))
		}))
		BoundArgsType.Dict.Set(val.InternString("apply_defaults"), val.NewBuiltinFuncVal("apply_defaults", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			sig := val.GetAttrCtx(ctx, self, val.InternString("signature"))
			argDict := val.GetAttrCtx(ctx, self, val.InternString("arguments"))
			if !sig.IsInstance() || !argDict.IsDict() {
				return val.NoneVal()
			}
			paramsVal := val.GetAttrCtx(ctx, sig, paramsKey)
			if !paramsVal.IsDict() {
				return val.NoneVal()
			}
			d := argDict.AsDict()
			for _, e := range paramsVal.AsDict().Items() {
				pname := e.Key.AsString()
				if _, ok := d.Get(val.InternString(pname)); ok {
					continue
				}
				param := e.Value
				dflt := val.GetAttrCtx(ctx, param, defaultKey)
				kind := paramKindToInt(val.GetAttrCtx(ctx, param, kindKey))
				if isEmptyVal(dflt) {
					switch kind {
					case 2:
						d.Set(val.InternString(pname), val.NewTupleVal())
					case 4:
						d.Set(val.InternString(pname), val.NewDictVal(0))
					}
					continue
				}
				d.Set(val.InternString(pname), dflt)
			}
			return val.NoneVal()
		}))
		BoundArgsType.Dict.Set(val.InternString("args"), val.NewPropertyVal(
			val.NewBuiltinFuncVal("args", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) < 1 {
					return val.NewTupleVal()
				}
				self := args[0]
				sig := val.GetAttrCtx(ctx, self, val.InternString("signature"))
				argDict := val.GetAttrCtx(ctx, self, val.InternString("arguments"))
				if !sig.IsInstance() || !argDict.IsDict() {
					return val.NewTupleVal()
				}
				paramsVal := val.GetAttrCtx(ctx, sig, paramsKey)
				if !paramsVal.IsDict() {
					return val.NewTupleVal()
				}
				var out []val.Value
				d := argDict.AsDict()
				for _, e := range paramsVal.AsDict().Items() {
					kind := paramKindToInt(val.GetAttrCtx(ctx, e.Value, kindKey))
					if kind != 0 && kind != 1 && kind != 2 {
						continue
					}
					av, ok := d.Get(e.Key)
					if !ok {
						continue
					}
					if kind == 2 {
						if av.IsTuple() {
							out = append(out, av.AsTuple().Items...)
						}
					} else {
						out = append(out, av)
					}
				}
				return val.NewTupleVal(out...)
			}), val.NoneVal(), val.NoneVal()))
		BoundArgsType.Dict.Set(val.InternString("kwargs"), val.NewPropertyVal(
			val.NewBuiltinFuncVal("kwargs", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) < 1 {
					return val.NewDictVal(0)
				}
				self := args[0]
				sig := val.GetAttrCtx(ctx, self, val.InternString("signature"))
				argDict := val.GetAttrCtx(ctx, self, val.InternString("arguments"))
				if !sig.IsInstance() || !argDict.IsDict() {
					return val.NewDictVal(0)
				}
				paramsVal := val.GetAttrCtx(ctx, self, paramsKey)
				if !paramsVal.IsDict() {
					return val.NewDictVal(0)
				}
				out := val.NewDictVal(4).AsDict()
				d := argDict.AsDict()
				for _, e := range paramsVal.AsDict().Items() {
					kind := paramKindToInt(val.GetAttrCtx(ctx, e.Value, kindKey))
					av, ok := d.Get(e.Key)
					if !ok {
						continue
					}
					if kind == 3 {
						out.Set(e.Key, av)
					} else if kind == 4 && av.IsDict() {
						for _, ke := range av.AsDict().Items() {
							out.Set(ke.Key, ke.Value)
						}
					}
				}
				return val.ObjectVal(&out.Header)
			}), val.NoneVal(), val.NoneVal()))

		ParameterType.InvalidateVersion()
		SignatureType.InvalidateVersion()
		BoundArgsType.InvalidateVersion()

		FrameInfoType = val.MustNewType("FrameInfo", []*val.PyType{val.ObjectType}, nil)
		FrameInfoType.Dict.Set(val.InternString("__module__"), val.InternString("inspect"))
		frameSeq := func(self val.Value) []val.Value {
			inst := self.AsInstance()
			out := make([]val.Value, len(frameInfoFields))
			for i, name := range frameInfoFields {
				v, _ := inst.GetAttr(val.InternString(name))
				out[i] = v
			}
			return out
		}
		FrameInfoType.Dict.Set(val.InternString("__getitem__"), val.NewBuiltinFuncVal("__getitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			items := frameSeq(args[0])
			if args[1].IsSlice() {
				return val.TupleType.Slots.MpSubscript(ctx, val.NewTupleVal(items...), args[1])
			}
			i := int(args[1].AsInt64())
			if i < 0 {
				i += len(items)
			}
			if i < 0 || i >= len(items) {
				ctx.Raise(val.NewException(val.IndexErrorType, "tuple index out of range"))
				return val.NoneVal()
			}
			return items[i]
		}))
		FrameInfoType.Dict.Set(val.InternString("__len__"), val.NewBuiltinFuncVal("__len__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.Int64Val(int64(len(frameInfoFields)))
		}))
		FrameInfoType.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal("__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.NewIterVal(val.NewTupleVal(frameSeq(args[0])...))
		}))
		FrameInfoType.InvalidateVersion()

		// BlockFinder / EndOfBlock: token-driven block boundary logic
		// mirroring CPython inspect.BlockFinder.tokeneater.
		EndOfBlockType = val.MustNewType("EndOfBlock", []*val.PyType{val.ExceptionType}, nil)
		EndOfBlockType.Dict.Set(val.InternString("__module__"), val.InternString("inspect"))

		BlockFinderType = val.MustNewType("BlockFinder", []*val.PyType{val.ObjectType}, nil)
		BlockFinderType.Dict.Set(val.InternString("__module__"), val.InternString("inspect"))
		decoKey := val.InternString("in" + "decorator")
		BlockFinderType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NoneVal()
			}
			self := args[0]
			set := func(name string, v val.Value) {
				val.SetAttrCtx(ctx, self, val.InternString(name), v)
			}
			set("indent", val.Int64Val(0))
			set("singleline", val.BoolVal(false))
			set("started", val.BoolVal(false))
			set("passline", val.BoolVal(false))
			val.SetAttrCtx(ctx, self, decoKey, val.BoolVal(false))
			set("last", val.Int64Val(1))
			set("body_col0", val.NoneVal())
			return val.NoneVal()
		}))
		BlockFinderType.Dict.Set(val.InternString("tokeneater"), val.NewBuiltinFuncVal("tokeneater", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 6 {
				ctx.Raise(val.NewException(val.TypeErrorType, "tokeneater() requires 6 arguments"))
				return val.NoneVal()
			}
			self := args[0]
			typ := args[1].AsInt64()
			token := ""
			if args[2].IsAnyString() {
				token = args[2].AsString()
			}
			srow := int64(0)
			scol := int64(0)
			ecol := int64(0)
			if args[3].IsTuple() && len(args[3].AsTuple().Items) >= 2 {
				srow = args[3].AsTuple().Items[0].AsInt64()
				scol = args[3].AsTuple().Items[1].AsInt64()
			}
			if args[4].IsTuple() && len(args[4].AsTuple().Items) >= 2 {
				ecol = args[4].AsTuple().Items[1].AsInt64()
			}
			getB := func(name string) bool {
				return val.GetAttrCtx(ctx, self, val.InternString(name)).IsTruthy()
			}
			setB := func(name string, b bool) {
				val.SetAttrCtx(ctx, self, val.InternString(name), val.BoolVal(b))
			}
			started := getB("started")
			inDeco := val.GetAttrCtx(ctx, self, decoKey).IsTruthy()
			passline := getB("passline")
			switch {
			case !started && !inDeco:
				switch {
				case typ == tokINDENT || typ == tokCOMMENT || typ == tokNL:
				case token == "async":
				case token == "@":
					val.SetAttrCtx(ctx, self, decoKey, val.BoolVal(true))
				default:
					setB("singleline", token != "def" && token != "class")
					setB("started", true)
				}
				setB("passline", true)
			case typ == tokNEWLINE:
				setB("passline", false)
				val.SetAttrCtx(ctx, self, val.InternString("last"), val.Int64Val(srow))
				if getB("singleline") {
					ctx.Raise(val.NewException(EndOfBlockType, ""))
					return val.NoneVal()
				}
				if inDeco {
					val.SetAttrCtx(ctx, self, decoKey, val.BoolVal(false))
				}
			case passline:
			case typ == tokINDENT:
				if val.GetAttrCtx(ctx, self, val.InternString("body_col0")).IsNone() && started {
					val.SetAttrCtx(ctx, self, val.InternString("body_col0"), val.Int64Val(ecol))
				}
				cur := val.GetAttrCtx(ctx, self, val.InternString("indent")).AsInt64()
				val.SetAttrCtx(ctx, self, val.InternString("indent"), val.Int64Val(cur+1))
				setB("passline", true)
			case typ == tokDEDENT:
				cur := val.GetAttrCtx(ctx, self, val.InternString("indent")).AsInt64() - 1
				val.SetAttrCtx(ctx, self, val.InternString("indent"), val.Int64Val(cur))
				if cur <= 0 {
					ctx.Raise(val.NewException(EndOfBlockType, ""))
					return val.NoneVal()
				}
			case typ == tokCOMMENT:
				bc := val.GetAttrCtx(ctx, self, val.InternString("body_col0"))
				if !bc.IsNone() && scol >= bc.AsInt64() {
					val.SetAttrCtx(ctx, self, val.InternString("last"), val.Int64Val(srow))
				}
			case val.GetAttrCtx(ctx, self, val.InternString("indent")).AsInt64() == 0 && typ != tokCOMMENT && typ != tokNL:
				ctx.Raise(val.NewException(EndOfBlockType, ""))
				return val.NoneVal()
			}
			return val.NoneVal()
		}))
		BlockFinderType.InvalidateVersion()
	})
}

func callableCode(args []val.Value) *CodeObject {
	if len(args) < 1 {
		return nil
	}
	v := args[0]
	for range 8 {
		if v.IsBoundMethod() {
			v = v.AsBoundMethod().Func
			continue
		}
		if !v.IsFunction() {
			return nil
		}
		fn := v.AsFunction()
		if fn.Dict != nil {
			if w, ok := fn.Dict.Get(val.InternString("__wrapped__")); ok && w.HeaderPtr() != nil && w.HeaderPtr() != v.HeaderPtr() {
				v = w
				continue
			}
		}
		return AsCodeObject(fn.Code)
	}
	return nil
}

func readSourceLines(file string) ([]string, error) {
	if file == "" || strings.HasPrefix(file, "<") {
		return nil, errors.New("source code not available")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	// Keep \n on each line to match linecache.
	raw := strings.SplitAfter(string(data), "\n")
	// SplitAfter leaves trailing "" if ends with \n; drop it.
	if len(raw) > 0 && raw[len(raw)-1] == "" {
		raw = raw[:len(raw)-1]
	}
	return raw, nil
}

// getBlockLines mirrors CPython inspect.getblock: it feeds the lines
// through a BlockFinder-equivalent state machine driven by _tokenize
// tokens and returns the prefix belonging to the first block. This
// handles decorators, nested blocks, and trailing blank lines the way
// CPython does, unlike a plain indentation heuristic.
func getBlockLines(lines []string) []string {
	if len(lines) == 0 {
		return lines
	}
	toks := tokenizeSourceLines(lines, true)
	indent := 0
	singleline := false
	started := false
	passline := false
	inDeco := false
	last := 1
	bodyCol0 := -1
	done := false
	for _, tokVal := range toks {
		if done {
			break
		}
		tup := tokVal.AsTuple().Items
		if len(tup) < 5 {
			continue
		}
		typ := tup[0].AsInt64()
		token := tup[1].AsString()
		srow := int(tup[2].AsTuple().Items[0].AsInt64())
		scol := int(tup[2].AsTuple().Items[1].AsInt64())
		ecol := int(tup[3].AsTuple().Items[1].AsInt64())
		switch {
		case !started && !inDeco:
			switch {
			case typ == tokINDENT || typ == tokCOMMENT || typ == tokNL:
			case token == "async":
			case token == "@":
				inDeco = true
			default:
				singleline = token != "def" && token != "class"
				started = true
			}
			passline = true
		case typ == tokNEWLINE:
			passline = false
			last = srow
			if singleline {
				done = true
				break
			}
			if inDeco {
				inDeco = false
			}
		case passline:
		case typ == tokINDENT:
			if bodyCol0 < 0 && started {
				bodyCol0 = ecol
			}
			indent++
			passline = true
		case typ == tokDEDENT:
			indent--
			if indent <= 0 {
				done = true
			}
		case typ == tokCOMMENT:
			if bodyCol0 >= 0 && scol >= bodyCol0 {
				last = srow
			}
		case indent == 0 && typ != tokCOMMENT && typ != tokNL:
			done = true
		}
	}
	if last > len(lines) {
		last = len(lines)
	}
	if last < 1 {
		last = 1
	}
	return lines[:last]
}

func inspectFileAndLine(ctx *val.ExecContext, obj val.Value) (string, int, error) {
	return inspectFileAndLineMode(ctx, obj, true)
}

// inspectFileAndLineMode mirrors CPython: getsourcelines unwraps
// __wrapped__ first, findsource does not.
func inspectFileAndLineMode(ctx *val.ExecContext, obj val.Value, unwrapWrapped bool) (string, int, error) {
	// Unwrap methods/partials to function.
	for range 8 {
		if obj.IsBoundMethod() {
			obj = obj.AsBoundMethod().Func
			continue
		}
		if unwrapWrapped {
			if w, ok := vmGetAttrSafe(ctx, obj, "__wrapped__"); ok && !w.IsNone() && !w.IsUnbound() {
				// Avoid bound-method __wrapped__ -> __func__ loop: only follow if different.
				if w.HeaderPtr() != obj.HeaderPtr() {
					// If w is the same as __func__, stop (bound method case already handled).
					if obj.IsBoundMethod() {
						break
					}
					obj = w
					continue
				}
			}
		}
		break
	}
	if obj.IsFunction() {
		co := obj.AsFunction().Code
		if val.CodeInspectorHook != nil && co.HeaderPtr() != nil {
			file := val.CodeInspectorHook.FileName(co)
			ln := max(val.CodeInspectorHook.FirstLineNo(co)-1, 0)
			return file, ln, nil
		}
		return "", 0, errors.New("source code not available")
	}
	if obj.IsCode() {
		if val.CodeInspectorHook != nil {
			file := val.CodeInspectorHook.FileName(obj)
			ln := max(val.CodeInspectorHook.FirstLineNo(obj)-1, 0)
			return file, ln, nil
		}
		return "", 0, errors.New("source code not available")
	}
	if obj.IsType() {
		// CPython 3.15 findsource uses the class namespace's
		// __firstlineno__ (decorator-inclusive class line).
		var file string
		if modName, ok := vmGetAttrSafe(ctx, obj, "__module__"); ok && modName.IsAnyString() {
			if vmInstance, ok := ctx.VM.(*VM); ok {
				if modVal, ok := vmInstance.modules.Get(val.InternString(modName.AsString())); ok && modVal.IsModule() {
					file = modVal.AsModule().File
				}
			}
		}
		if file == "" {
			return "", 0, errors.New("source code not available")
		}
		ln := 0
		if fl, ok := vmGetAttrSafe(ctx, obj, "__firstlineno__"); ok && fl.IsInt64() {
			ln = max(int(fl.AsInt64())-1, 0)
		}
		return file, ln, nil
	}
	if obj.IsModule() {
		f := obj.AsModule().File
		if f == "" {
			return "", 0, errors.New("source code not available")
		}
		return f, 0, nil
	}
	if obj.IsFrame() {
		f := obj.AsFrame()
		if val.CodeInspectorHook != nil && f.CO.HeaderPtr() != nil {
			file := val.CodeInspectorHook.FileName(f.CO)
			ln := max(val.CodeInspectorHook.LineAt(f.CO, f.IP)-1, 0)
			return file, ln, nil
		}
		return "", 0, errors.New("source code not available")
	}
	if obj.IsTraceback() {
		tb := obj.AsTraceback()
		if tb.Frame.HeaderPtr() != nil && !tb.Frame.IsNone() && tb.Frame.IsFrame() {
			return inspectFileAndLine(ctx, tb.Frame)
		}
		if !tb.Code.IsNone() && val.CodeInspectorHook != nil {
			file := val.CodeInspectorHook.FileName(tb.Code)
			ln := max(tb.LineNo-1, 0)
			return file, ln, nil
		}
		return "", 0, errors.New("source code not available")
	}
	return "", 0, errors.New("could not find code object")
}

func signatureBind(ctx *val.ExecContext, sig val.Value, posArgs []val.Value, kwnames []val.Value, partial bool) val.Value {
	paramsVal := val.GetAttrCtx(ctx, sig, val.InternString("parameters"))
	if !paramsVal.IsDict() {
		ctx.Raise(val.NewException(val.TypeErrorType, "invalid Signature"))
		return val.NoneVal()
	}
	// Split kwargs.
	nkw := len(kwnames)
	npos := len(posArgs) - nkw
	var kwVals []val.Value
	var kwNames []val.Value
	if nkw > 0 {
		if npos < 0 {
			npos = 0
		}
		kwVals = posArgs[npos:]
		kwNames = kwnames
		posArgs = posArgs[:npos]
	}
	kwMap := make(map[string]val.Value, nkw)
	kwOrder := make([]string, 0, nkw)
	for i, kn := range kwNames {
		k := kn.AsString()
		kwMap[k] = kwVals[i]
		kwOrder = append(kwOrder, k)
	}
	consumedKw := make(map[string]bool, nkw)
	argDict := val.NewDictVal(8).AsDict()
	var varPosParam string
	var varKwParam string
	var varPosValues []val.Value
	posIdx := 0
	entries := paramsVal.AsDict().Items()
	for _, e := range entries {
		pname := e.Key.AsString()
		param := e.Value
		kind := paramKindToInt(val.GetAttrCtx(ctx, param, val.InternString("kind")))
		dflt := val.GetAttrCtx(ctx, param, val.InternString("default"))
		switch kind {
		case 0: // POSITIONAL_ONLY
			if posIdx < len(posArgs) {
				argDict.Set(e.Key, posArgs[posIdx])
				posIdx++
			} else if !partial {
				if isEmptyVal(dflt) {
					ctx.Raise(val.NewException(val.TypeErrorType, "missing a required argument: '"+pname+"'"))
					return val.NoneVal()
				}
				// bind() omits defaults; do not store.
			}
			if _, ok := kwMap[pname]; ok {
				ctx.Raise(val.NewException(val.TypeErrorType, pname+"() got some positional-only arguments passed as keyword arguments: '"+pname+"'"))
				return val.NoneVal()
			}
		case 1: // POSITIONAL_OR_KEYWORD
			if posIdx < len(posArgs) {
				if _, ok := kwMap[pname]; ok {
					ctx.Raise(val.NewException(val.TypeErrorType, "got multiple values for argument '"+pname+"'"))
					return val.NoneVal()
				}
				argDict.Set(e.Key, posArgs[posIdx])
				posIdx++
			} else if v, ok := kwMap[pname]; ok {
				argDict.Set(e.Key, v)
				consumedKw[pname] = true
			} else if !partial {
				if isEmptyVal(dflt) {
					ctx.Raise(val.NewException(val.TypeErrorType, "missing a required argument: '"+pname+"'"))
					return val.NoneVal()
				}
			}
		case 2: // VAR_POSITIONAL
			varPosParam = pname
			for ; posIdx < len(posArgs); posIdx++ {
				varPosValues = append(varPosValues, posArgs[posIdx])
			}
			argDict.Set(e.Key, val.NewTupleVal(varPosValues...))
		case 3: // KEYWORD_ONLY
			if v, ok := kwMap[pname]; ok {
				argDict.Set(e.Key, v)
				consumedKw[pname] = true
			} else if !partial {
				if isEmptyVal(dflt) {
					ctx.Raise(val.NewException(val.TypeErrorType, "missing a required argument: '"+pname+"'"))
					return val.NoneVal()
				}
			}
		case 4: // VAR_KEYWORD
			varKwParam = pname
		default:
			ctx.Raise(val.NewException(val.TypeErrorType, "invalid Parameter kind"))
			return val.NoneVal()
		}
	}
	if posIdx < len(posArgs) {
		ctx.Raise(val.NewException(val.TypeErrorType, "too many positional arguments"))
		return val.NoneVal()
	}
	// Remaining kwargs -> VAR_KEYWORD or error.
	varKwDict := val.NewDictVal(4).AsDict()
	hasVarKw := varKwParam != ""
	for _, k := range kwOrder {
		if consumedKw[k] {
			continue
		}
		// Check if k matches a POSITIONAL_ONLY (already errored) or unknown.
		// If it matches a param that was already bound positionally, error.
		known := false
		for _, e := range entries {
			if e.Key.AsString() == k {
				known = true
				kind := paramKindToInt(val.GetAttrCtx(ctx, e.Value, val.InternString("kind")))
				if kind == 0 || kind == 1 {
					// Already bound positionally or missing? If already in argDict, duplicate.
					if _, ok := argDict.Get(e.Key); ok {
						ctx.Raise(val.NewException(val.TypeErrorType, "got multiple values for argument '"+k+"'"))
						return val.NoneVal()
					}
				}
				break
			}
		}
		_ = known
		if hasVarKw {
			varKwDict.Set(val.InternString(k), kwMap[k])
		} else {
			ctx.Raise(val.NewException(val.TypeErrorType, "got an unexpected keyword argument '"+k+"'"))
			return val.NoneVal()
		}
	}
	if hasVarKw {
		argDict.Set(val.InternString(varKwParam), val.ObjectVal(&varKwDict.Header))
	}
	_ = varPosParam
	inst := val.NewInstanceOfType(BoundArgsType)
	val.SetAttrCtx(ctx, inst, val.InternString("signature"), sig)
	val.SetAttrCtx(ctx, inst, val.InternString("arguments"), val.ObjectVal(&argDict.Header))
	return inst
}

func (e *Engine) createInspectModule() val.Value {
	initInspectTypes()

	modVal := val.NewModuleVal("inspect", "")
	mod := modVal.AsModule()

	mod.Dict.Set(val.InternString("Parameter"), val.TypeVal(ParameterType))
	mod.Dict.Set(val.InternString("Signature"), val.TypeVal(SignatureType))
	mod.Dict.Set(val.InternString("BlockFinder"), val.TypeVal(BlockFinderType))
	mod.Dict.Set(val.InternString("EndOfBlock"), val.TypeVal(EndOfBlockType))
	mod.Dict.Set(val.InternString("FrameInfo"), val.TypeVal(FrameInfoType))
	mod.Dict.Set(val.InternString("BoundArguments"), val.TypeVal(BoundArgsType))
	mod.Dict.Set(val.InternString("_empty"), EmptyObject)
	mod.Dict.Set(val.InternString("_ParameterKind"), val.TypeVal(ParamKindType))

	mod.Dict.Set(val.InternString("getmodulename"), val.NewBuiltinFuncVal("getmodulename", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getmodulename() missing required argument 'path'"))
			return val.NoneVal()
		}
		p := pathArg(ctx, args[0])
		fname := filepath.Base(p)
		for _, suffix := range []string{".pyc", ".fyc", ".pyw", ".py", ".so", ".pyd"} {
			if strings.HasSuffix(fname, suffix) {
				return val.NewStringVal(fname[:len(fname)-len(suffix)])
			}
		}
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("cleandoc"), val.NewBuiltinFuncVal("cleandoc", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) != 1 || !args[0].IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "cleandoc() argument must be a str"))
			return val.NoneVal()
		}
		return val.NewStringVal(cleanDoc(args[0].AsString()))
	}))

	// currentframe() -> frame
	mod.Dict.Set(val.InternString("currentframe"), val.NewBuiltinFuncVal("currentframe", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		vmInstance := ctx.VM.(*VM)
		// 1 level above currentframe
		targetIdx := vmInstance.activeFrameIdx
		if targetIdx < 0 {
			return val.NoneVal()
		}
		return vmInstance.materializeFrame(targetIdx)
	}))

	// stack(context=1) -> list of FrameInfo
	mod.Dict.Set(val.InternString("stack"), val.NewBuiltinFuncVal("stack", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		context := 1
		if len(args) > 0 && args[0].IsInt64() {
			context = int(args[0].AsInt64())
		} else if v, ok := kwArg(args, kwnames, "context"); ok && v.IsInt64() {
			context = int(v.AsInt64())
		}
		vmInstance := ctx.VM.(*VM)
		var listItems []val.Value
		for idx := vmInstance.activeFrameIdx; idx >= 0; idx-- {
			fVal := vmInstance.materializeFrame(idx)
			if fVal.IsFrame() {
				f := fVal.AsFrame()
				fileName := "<unknown>"
				fnName := "<unknown>"
				line := f.IP
				if val.CodeInspectorHook != nil && f.CO.HeaderPtr() != nil {
					fileName = val.CodeInspectorHook.FileName(f.CO)
					fnName = val.CodeInspectorHook.QualName(f.CO)
					line = val.CodeInspectorHook.LineAt(f.CO, f.IP)
				}
				var ctxLines = val.NewListVal()
				idxVal := val.Int64Val(0)
				if context > 0 {
					if data, err := readSourceLines(fileName); err == nil {
						lo := max(line-context-1, 0)
						hi := min(line+context, len(data))
						var items []val.Value
						for _, l := range data[lo:hi] {
							items = append(items, val.NewStringVal(l))
						}
						ctxLines = val.NewListVal(items...)
						idxVal = val.Int64Val(int64(line - 1 - lo))
					}
				}
				info := val.NewInstanceOfType(FrameInfoType)
				inst := info.AsInstance()
				inst.SetAttr(val.InternString("frame"), fVal)
				inst.SetAttr(val.InternString("filename"), val.NewStringVal(fileName))
				inst.SetAttr(val.InternString("lineno"), val.Int64Val(int64(line)))
				inst.SetAttr(val.InternString("function"), val.NewStringVal(fnName))
				inst.SetAttr(val.InternString("code_context"), ctxLines)
				inst.SetAttr(val.InternString("index"), idxVal)
				listItems = append(listItems, info)
			}
		}
		return val.NewListVal(listItems...)
	}))

	// ismodule(obj)
	mod.Dict.Set(val.InternString("ismodule"), val.NewBuiltinFuncVal("ismodule", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		return val.BoolVal(args[0].IsModule())
	}))

	// ismethod(obj)
	mod.Dict.Set(val.InternString("ismethod"), val.NewBuiltinFuncVal("ismethod", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		return val.BoolVal(args[0].IsBoundMethod())
	}))

	// isbuiltin(obj)
	mod.Dict.Set(val.InternString("isbuiltin"), val.NewBuiltinFuncVal("isbuiltin", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		return val.BoolVal(args[0].IsBuiltinFunc())
	}))

	// isroutine(obj)
	mod.Dict.Set(val.InternString("isroutine"), val.NewBuiltinFuncVal("isroutine", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		v := args[0]
		return val.BoolVal(v.IsFunction() || v.IsBuiltinFunc() || v.IsBoundMethod())
	}))

	// isfunction(obj)
	mod.Dict.Set(val.InternString("isfunction"), val.NewBuiltinFuncVal("isfunction", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		v := args[0]
		return val.BoolVal(v.IsFunction() || v.IsBuiltinFunc())
	}))

	// isclass(obj)
	mod.Dict.Set(val.InternString("isclass"), val.NewBuiltinFuncVal("isclass", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		return val.BoolVal(args[0].IsType())
	}))

	mod.Dict.Set(val.InternString("isabstract"), val.NewBuiltinFuncVal("isabstract", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			return val.BoolVal(false)
		}
		am, _, ok := args[0].AsType().LookupMRO(val.InternString("__abstractmethods__"))
		if !ok || am.IsNone() {
			return val.BoolVal(false)
		}
		n := 0
		switch {
		case am.IsSet():
			n = am.AsSet().Len()
		case am.IsTuple():
			n = len(am.AsTuple().Items)
		case am.IsList():
			n = am.AsList().Len()
		default:
			if tp := am.Type(); tp != nil && tp.Slots.SqLen != nil {
				n = int(tp.Slots.SqLen(ctx, am))
			}
		}
		return val.BoolVal(n != 0)
	}))

	// isgenerator(obj)
	mod.Dict.Set(val.InternString("isgenerator"), val.NewBuiltinFuncVal("isgenerator", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		return val.BoolVal(args[0].IsGenerator())
	}))

	// iscoroutine(obj)
	mod.Dict.Set(val.InternString("iscoroutine"), val.NewBuiltinFuncVal("iscoroutine", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		return val.BoolVal(args[0].IsCoroutine())
	}))

	mod.Dict.Set(val.InternString("isgeneratorfunction"), val.NewBuiltinFuncVal("isgeneratorfunction", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		co := callableCode(args)
		return val.BoolVal(co != nil && co.IsGenerator && !co.IsCoroutine)
	}))
	mod.Dict.Set(val.InternString("iscoroutinefunction"), val.NewBuiltinFuncVal("iscoroutinefunction", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			if v, ok := vmGetAttrSafe(ctx, args[0], "_is_coroutine"); ok && v.IsTruthy() {
				return val.BoolVal(true)
			}
			if v, ok := vmGetAttrSafe(ctx, args[0], "_is_coroutine_marker"); ok && v.IsTruthy() {
				return val.BoolVal(true)
			}
		}
		co := callableCode(args)
		return val.BoolVal(co != nil && co.IsCoroutine && !co.IsGenerator)
	}))
	mod.Dict.Set(val.InternString("isasyncgen"), val.NewBuiltinFuncVal("isasyncgen", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		return val.BoolVal(args[0].IsAsyncGenerator())
	}))
	mod.Dict.Set(val.InternString("isasyncgenfunction"), val.NewBuiltinFuncVal("isasyncgenfunction", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		co := callableCode(args)
		return val.BoolVal(co != nil && co.IsAsyncGenerator)
	}))

	// getattr_static(obj, attr, default=_sentinel)
	sentinelVal := val.NewInstanceOfType(val.ObjectType)
	mod.Dict.Set(val.InternString("_sentinel"), sentinelVal)
	mod.Dict.Set(val.InternString("getattr_static"), val.NewBuiltinFuncVal("getattr_static", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getattr_static() takes at least 2 arguments"))
			return val.NoneVal()
		}
		obj := args[0]
		attrName := val.InternValue(args[1])
		hasDefault := len(args) > 2
		defVal := val.NoneVal()
		if hasDefault {
			defVal = args[2]
		}

		findInType := func(tp *val.PyType) (val.Value, bool) {
			if tp == nil {
				return val.NoneVal(), false
			}
			for _, base := range tp.MRO {
				if base == nil || base.Dict == nil {
					continue
				}
				if v, ok := base.Dict.Get(attrName); ok {
					return v, true
				}
			}
			return val.NoneVal(), false
		}

		if obj.IsType() {
			tp := obj.AsType()
			if meta := tp.Header.Type; meta != nil {
				if v, ok := findInType(meta); ok {
					vType := v.Type()
					if v.IsDataDescriptor() || (vType.Slots.TpDescrGet != nil && vType.Slots.TpDescrSet != nil) {
						return v
					}
				}
			}
			if v, ok := findInType(tp); ok {
				return v
			}
			if meta := tp.Header.Type; meta != nil {
				if v, ok := findInType(meta); ok {
					return v
				}
			}
		} else {
			objType := obj.Type()
			if objType != nil {
				if v, ok := findInType(objType); ok {
					vType := v.Type()
					if v.IsDataDescriptor() || (vType.Slots.TpDescrGet != nil && vType.Slots.TpDescrSet != nil) {
						return v
					}
				}
			}
			switch {
			case obj.IsInstance():
				inst := obj.AsInstance()
				if inst.Shape != nil {
					if v, ok := inst.GetAttr(attrName); ok {
						return v
					}
				}
			case obj.IsDict() && objType != val.DictType:
				if d := obj.AsDict(); d.Attrs != nil {
					if v, ok := d.Attrs.Get(attrName); ok {
						return v
					}
				}
			case obj.IsModule():
				mod := obj.AsModule()
				if mod.Dict != nil {
					if v, ok := mod.Dict.Get(attrName); ok {
						return v
					}
				}
			}
			if objType != nil {
				if v, ok := findInType(objType); ok {
					return v
				}
			}
		}

		if hasDefault {
			return defVal
		}
		ctx.Raise(val.NewException(val.AttributeErrorType, attrName.AsString()))
		return val.NoneVal()
	}))

	// _descriptor_get(descriptor, obj, obj_type=None)
	mod.Dict.Set(val.InternString("_descriptor_get"), val.NewBuiltinFuncVal("_descriptor_get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "_descriptor_get() takes at least 2 arguments"))
			return val.NoneVal()
		}
		descr := args[0]
		obj := args[1]
		var objType val.Value
		if len(args) > 2 {
			objType = args[2]
		} else {
			objType = val.TypeVal(obj.Type())
		}
		descrType := descr.Type()
		if descrType.Slots.TpDescrGet != nil {
			var ownerType *val.PyType
			if objType.IsType() {
				ownerType = objType.AsType()
			}
			return descrType.Slots.TpDescrGet(ctx, descr, obj, ownerType)
		}
		return descr
	}))

	// CO_* constants
	mod.Dict.Set(val.InternString("CO_OPTIMIZED"), val.Int64Val(0x0001))
	mod.Dict.Set(val.InternString("CO_NEWLOCALS"), val.Int64Val(0x0002))
	mod.Dict.Set(val.InternString("CO_VARARGS"), val.Int64Val(0x0004))
	mod.Dict.Set(val.InternString("CO_VARKEYWORDS"), val.Int64Val(0x0008))
	mod.Dict.Set(val.InternString("CO_NESTED"), val.Int64Val(0x0010))
	mod.Dict.Set(val.InternString("CO_GENERATOR"), val.Int64Val(0x0020))
	mod.Dict.Set(val.InternString("CO_COROUTINE"), val.Int64Val(0x0080))
	mod.Dict.Set(val.InternString("CO_ITERABLE_COROUTINE"), val.Int64Val(0x0100))
	mod.Dict.Set(val.InternString("CO_ASYNC_GENERATOR"), val.Int64Val(0x0200))

	// isawaitable(obj)
	mod.Dict.Set(val.InternString("isawaitable"), val.NewBuiltinFuncVal("isawaitable", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		obj := args[0]
		if obj.IsCoroutine() || obj.IsTask() || obj.IsFuture() {
			return val.BoolVal(true)
		}
		if v, ok := vmGetAttrSafe(ctx, obj, "__await__"); ok && !v.IsNone() {
			return val.BoolVal(true)
		}
		return val.BoolVal(false)
	}))

	// isdatadescriptor(obj)
	mod.Dict.Set(val.InternString("isdatadescriptor"), val.NewBuiltinFuncVal("isdatadescriptor", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		obj := args[0]
		if !obj.IsType() && !obj.IsInstance() {
			return val.BoolVal(false)
		}
		objType := obj.Type()
		if obj.IsDataDescriptor() || (objType != nil && objType.Slots.TpDescrSet != nil) {
			return val.BoolVal(true)
		}
		_, hasSet := vmGetAttrSafe(ctx, obj, "__set__")
		_, hasDel := vmGetAttrSafe(ctx, obj, "__delete__")
		return val.BoolVal(hasSet || hasDel)
	}))

	// ismethoddescriptor(obj)
	mod.Dict.Set(val.InternString("ismethoddescriptor"), val.NewBuiltinFuncVal("ismethoddescriptor", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		obj := args[0]
		if obj.IsType() || obj.IsFunction() || obj.IsBuiltinFunc() || obj.IsBoundMethod() {
			return val.BoolVal(false)
		}
		objType := obj.Type()
		if objType == nil {
			return val.BoolVal(false)
		}
		if obj.IsDataDescriptor() || objType.Slots.TpDescrSet != nil {
			return val.BoolVal(false)
		}
		if objType.Slots.TpDescrGet != nil {
			return val.BoolVal(true)
		}
		_, hasGet := vmGetAttrSafe(ctx, val.TypeVal(objType), "__get__")
		_, hasSet := vmGetAttrSafe(ctx, val.TypeVal(objType), "__set__")
		return val.BoolVal(hasGet && !hasSet)
	}))

	// isgetsetdescriptor(obj) / ismemberdescriptor(obj)
	mod.Dict.Set(val.InternString("isgetsetdescriptor"), val.NewBuiltinFuncVal("isgetsetdescriptor", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		t := args[0].Type()
		return val.BoolVal(t != nil && t.Name == "getset_descriptor")
	}))
	mod.Dict.Set(val.InternString("ismemberdescriptor"), val.NewBuiltinFuncVal("ismemberdescriptor", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		t := args[0].Type()
		return val.BoolVal(t != nil && t.Name == "member_descriptor")
	}))

	// unwrap(func, stop=None)
	mod.Dict.Set(val.InternString("unwrap"), val.NewBuiltinFuncVal("unwrap", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "unwrap() takes at least 1 argument"))
			return val.NoneVal()
		}
		curr := args[0]
		stop := val.NoneVal()
		if len(args) > 1 {
			stop = args[1]
		}
		for {
			if !stop.IsNone() && !stop.IsUnbound() {
				stopRes := ctx.Invoke1(stop, curr)
				if stopRes.IsTruthy() {
					return curr
				}
			}
			wrapped, ok := vmGetAttrSafe(ctx, curr, "__wrapped__")
			if !ok || wrapped.IsNone() || wrapped.IsUnbound() {
				return curr
			}
			curr = wrapped
		}
	}))

	// iscode(obj)
	mod.Dict.Set(val.InternString("iscode"), val.NewBuiltinFuncVal("iscode", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		return val.BoolVal(args[0].IsCode())
	}))

	// isframe(obj)
	mod.Dict.Set(val.InternString("isframe"), val.NewBuiltinFuncVal("isframe", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		return val.BoolVal(args[0].IsFrame())
	}))

	// istraceback(obj)
	mod.Dict.Set(val.InternString("istraceback"), val.NewBuiltinFuncVal("istraceback", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.BoolVal(false)
		}
		return val.BoolVal(args[0].IsTraceback())
	}))

	// getdoc(obj)
	mod.Dict.Set(val.InternString("getdoc"), val.NewBuiltinFuncVal("getdoc", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.NoneVal()
		}
		docVal, ok := val.GetAttrCtx(ctx, args[0], val.InternString("__doc__")), true
		_ = ok
		return docVal
	}))

	// getfile(obj)
	mod.Dict.Set(val.InternString("getfile"), val.NewBuiltinFuncVal("getfile", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getfile() requires 1 argument"))
			return val.NoneVal()
		}
		ob := args[0]
		// Unwrap bound methods / partials / wrapped.
		for range 8 {
			if ob.IsBoundMethod() {
				ob = ob.AsBoundMethod().Func
				continue
			}
			if ob.HeaderPtr() != nil && ob.Type() == PartialType {
				pp := (*pyPartial)(val.AsPointer(ob))
				ob = pp.Target
				continue
			}
			if w, ok := vmGetAttrSafe(ctx, ob, "__wrapped__"); ok && !w.IsNone() && !w.IsUnbound() && w.HeaderPtr() != ob.HeaderPtr() {
				// Avoid bound-method __wrapped__ -> __func__ loop: only follow if not bound.
				if ob.IsBoundMethod() {
					break
				}
				ob = w
				continue
			}
			break
		}
		if ob.IsFunction() {
			co := ob.AsFunction().Code
			if val.CodeInspectorHook != nil && co.HeaderPtr() != nil {
				return val.NewStringVal(val.CodeInspectorHook.FileName(co))
			}
		}
		if ob.IsCode() {
			if val.CodeInspectorHook != nil {
				return val.NewStringVal(val.CodeInspectorHook.FileName(ob))
			}
		}
		if ob.IsModule() {
			if f := ob.AsModule().File; f != "" {
				return val.NewStringVal(f)
			}
			ctx.Raise(val.NewException(val.TypeErrorType, "module has no file"))
			return val.NoneVal()
		}
		if ob.IsType() {
			if modName, ok := vmGetAttrSafe(ctx, ob, "__module__"); ok && modName.IsAnyString() {
				if vmInstance, ok := ctx.VM.(*VM); ok {
					if modVal, ok := vmInstance.modules.Get(val.InternString(modName.AsString())); ok && modVal.IsModule() {
						if f := modVal.AsModule().File; f != "" {
							return val.NewStringVal(f)
						}
					}
				}
			}
		}
		if ob.IsFrame() {
			f := ob.AsFrame()
			if val.CodeInspectorHook != nil && f.CO.HeaderPtr() != nil {
				return val.NewStringVal(val.CodeInspectorHook.FileName(f.CO))
			}
		}
		if ob.IsTraceback() {
			tb := ob.AsTraceback()
			if tb.Frame.HeaderPtr() != nil && !tb.Frame.IsNone() && tb.Frame.IsFrame() {
				f := tb.Frame.AsFrame()
				if val.CodeInspectorHook != nil && f.CO.HeaderPtr() != nil {
					return val.NewStringVal(val.CodeInspectorHook.FileName(f.CO))
				}
			}
			if !tb.Code.IsNone() && val.CodeInspectorHook != nil {
				return val.NewStringVal(val.CodeInspectorHook.FileName(tb.Code))
			}
		}
		ctx.Raise(val.NewException(val.TypeErrorType, "could not determine file for"+ob.String()))
		return val.NoneVal()
	}))

	getFileFn, _ := mod.Dict.Get(val.InternString("getfile"))
	mod.Dict.Set(val.InternString("getsourcefile"), getFileFn)
	mod.Dict.Set(val.InternString("getabsfile"), val.NewBuiltinFuncVal("getabsfile", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getabsfile() requires 1 argument"))
			return val.NoneVal()
		}
		getfileFn, _ := mod.Dict.Get(val.InternString("getfile"))
		f := ctx.Invoke1(getfileFn, args[0])
		if ctx.HasException() {
			return val.NoneVal()
		}
		p := f.AsString()
		if filepath.IsAbs(p) {
			return val.NewStringVal(filepath.Clean(p))
		}
		if wd, err := os.Getwd(); err == nil {
			return val.NewStringVal(filepath.Clean(filepath.Join(wd, p)))
		}
		return val.NewStringVal(p)
	}))
	mod.Dict.Set(val.InternString("getmodule"), val.NewBuiltinFuncVal("getmodule", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.NoneVal()
		}
		ob := args[0]
		if ob.IsModule() {
			return ob
		}
		if modName, ok := vmGetAttrSafe(ctx, ob, "__module__"); ok && modName.IsAnyString() {
			if vmInstance, ok := ctx.VM.(*VM); ok {
				if modVal, ok := vmInstance.modules.Get(val.InternString(modName.AsString())); ok {
					return modVal
				}
			}
		}
		return val.NoneVal()
	}))
	mod.Dict.Set(val.InternString("getargvalues"), val.NewBuiltinFuncVal("getargvalues", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsFrame() {
			ctx.Raise(val.NewException(val.TypeErrorType, "getargvalues() requires a frame"))
			return val.NoneVal()
		}
		fVal := args[0]
		f := fVal.AsFrame()
		var co val.Value
		if val.CodeInspectorHook != nil && f.CO.HeaderPtr() != nil {
			co = f.CO
		} else {
			return val.NewTupleVal(val.NewListVal(), val.NoneVal(), val.NoneVal(), val.NewDictVal(0))
		}
		hook := val.CodeInspectorHook
		nargs := hook.ArgCount(co)
		vnames := hook.VarNames(co)
		flags := hook.Flags(co)
		var argNames []val.Value
		if nargs <= len(vnames) {
			argNames = append(argNames, vnames[:nargs]...)
		}
		varargs := val.NoneVal()
		varkw := val.NoneVal()
		idx := nargs
		if flags&0x04 != 0 && idx < len(vnames) {
			varargs = vnames[idx]
			idx++
		}
		if flags&0x08 != 0 && idx < len(vnames) {
			varkw = vnames[idx]
		}
		// locals from frame.
		localsDict := val.NewDictVal(8).AsDict()
		if f.Globals != nil {
			_ = f.Globals
		}
		// Use f_locals via TpGetAttr.
		if floc, ok := vmGetAttrSafe(ctx, fVal, "f_locals"); ok && floc.IsDict() {
			for _, e := range floc.AsDict().Items() {
				localsDict.Set(e.Key, e.Value)
			}
		}
		return val.NewTupleVal(val.NewListVal(argNames...), varargs, varkw, val.ObjectVal(&localsDict.Header))
	}))

	// getargs(co) -> (args, varargs, varkw)
	mod.Dict.Set(val.InternString("getargs"), val.NewBuiltinFuncVal("getargs", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getargs() requires 1 argument"))
			return val.NoneVal()
		}
		co := args[0]
		if co.IsFunction() {
			co = co.AsFunction().Code
		}
		if !co.IsCode() || val.CodeInspectorHook == nil {
			ctx.Raise(val.NewException(val.TypeErrorType, "expected code object"))
			return val.NoneVal()
		}
		hook := val.CodeInspectorHook
		vnames := hook.VarNames(co)
		nargs := hook.ArgCount(co)
		nkwargs := hook.KWOnlyArgCount(co)
		var posAndKw []val.Value
		if nargs <= len(vnames) {
			posAndKw = append(posAndKw, vnames[:nargs]...)
		}
		if nargs+nkwargs <= len(vnames) {
			posAndKw = append(posAndKw, vnames[nargs:nargs+nkwargs]...)
		}
		idx := nargs + nkwargs
		flags := hook.Flags(co)
		varargs := val.NoneVal()
		if flags&0x04 != 0 && idx < len(vnames) {
			varargs = vnames[idx]
			idx++
		}
		varkw := val.NoneVal()
		if flags&0x08 != 0 && idx < len(vnames) {
			varkw = vnames[idx]
		}
		argsList := val.NewListVal(posAndKw...)
		return val.NewTupleVal(argsList, varargs, varkw)
	}))

	// signature(fn) -> Signature
	mod.Dict.Set(val.InternString("signature"), val.NewBuiltinFuncVal("signature", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "signature() requires at least 1 argument"))
			return val.NoneVal()
		}
		target := args[0]
		// Respect __signature__ if present (used by mock).
		if sigAttr, ok := vmGetAttrSafe(ctx, target, "__signature__"); ok && !sigAttr.IsNone() && !sigAttr.IsUnbound() {
			if sigAttr.IsInstance() && sigAttr.Type() == SignatureType {
				return sigAttr
			}
		}
		// Detect bound method first (before __wrapped__ which returns __func__).
		isBoundEarly := target.IsBoundMethod()
		if isBoundEarly {
			target = target.AsBoundMethod().Func
		}
		// Unwrap functools.partial chain.
		var partialArgs []val.Value
		var partialKw map[string]val.Value
		for target.HeaderPtr() != nil && target.Type() == PartialType {
			pp := (*pyPartial)(val.AsPointer(target))
			// Prepend inner args: new = pp.Args + partialArgs
			combined := make([]val.Value, 0, len(pp.Args)+len(partialArgs))
			combined = append(combined, pp.Args...)
			combined = append(combined, partialArgs...)
			partialArgs = combined
			if pp.Keywords != nil {
				if partialKw == nil {
					partialKw = make(map[string]val.Value)
				}
				pp.Keywords.EnsureCombined()
				for _, e := range pp.Keywords.Entries {
					if e.Active {
						k := e.Key.AsString()
						if _, exists := partialKw[k]; !exists {
							partialKw[k] = e.Value
						}
					}
				}
			}
			target = pp.Target
		}
		// Unwrap __wrapped__ by default (unless follow_wrapped=False passed).
		followWrapped := true
		for _, kw := range kwnames {
			if kw.AsString() == "follow_wrapped" || kw.AsString() == "follow_wrapper_chains" {
				// Find value.
				idx := len(args) - len(kwnames)
				for i, k := range kwnames {
					if k.AsString() == kw.AsString() {
						followWrapped = args[idx+i].IsTruthy()
						break
					}
				}
			}
		}
		if followWrapped {
			for range 8 {
				w, ok := vmGetAttrSafe(ctx, target, "__wrapped__")
				if !ok || w.IsNone() || w.IsUnbound() {
					break
				}
				target = w
			}
		}
		skipBound := true
		for _, kw := range kwnames {
			if kw.AsString() == "skip_bound_arg" {
				idx := len(args) - len(kwnames)
				for i, k := range kwnames {
					if k.AsString() == "skip_bound_arg" {
						skipBound = args[idx+i].IsTruthy()
						break
					}
				}
			}
		}
		isBoundMethod := isBoundEarly && skipBound
		var co val.Value
		var defaults []val.Value
		var kwdefaults *val.PyDict
		var annotations map[string]val.Value
		var retAnnOverride val.Value
		hasRetAnnOverride := false

		getAnnotations := func(fnVal val.Value) map[string]val.Value {
			if a, ok := vmGetAttrSafe(ctx, fnVal, "__annotations__"); ok && a.IsDict() {
				m := make(map[string]val.Value)
				for _, e := range a.AsDict().Items() {
					m[e.Key.AsString()] = e.Value
				}
				return m
			}
			return nil
		}

		switch {
		case target.IsFunction():
			fn := target.AsFunction()
			co = fn.Code
			defaults = fn.Defaults
			kwdefaults = fn.KwDefaults
			annotations = getAnnotations(target)
			if r, ok := annotations["return"]; ok {
				retAnnOverride = r
				hasRetAnnOverride = true
			}
		case target.IsCode():
			co = target
		case target.IsType():
			// Use __init__ (skip self) or __new__ (skip cls).
			tp := target.AsType()
			// Look for __init__ on the type MRO.
			if initFn, _, ok := tp.LookupMRO(val.DunderInit); ok && initFn.IsFunction() {
				fn := initFn.AsFunction()
				co = fn.Code
				defaults = fn.Defaults
				kwdefaults = fn.KwDefaults
				annotations = getAnnotations(initFn)
				// Mark to skip first param (self).
				isBoundMethod = true
			} else if newFn, _, ok := tp.LookupMRO(val.DunderNew); ok && newFn.IsFunction() {
				fn := newFn.AsFunction()
				co = fn.Code
				defaults = fn.Defaults
				kwdefaults = fn.KwDefaults
				annotations = getAnnotations(newFn)
				isBoundMethod = true
			} else {
				sigInst := val.NewInstanceOfType(SignatureType)
				val.SetAttrCtx(ctx, sigInst, val.InternString("parameters"), val.NewDictVal(0))
				val.SetAttrCtx(ctx, sigInst, val.InternString("return_annotation"), EmptyObject)
				return sigInst
			}
		case target.IsBuiltinFunc():
			// Try __text_signature__ parsing is out of scope; report no signature.
			ctx.Raise(val.NewException(val.ValueErrorType, "no signature found for builtin"))
			return val.NoneVal()
		default:
			tp := target.Type()
			isCallable := false
			if tp != nil {
				if tp.Slots.TpCall != nil {
					isCallable = true
				} else if _, _, ok := tp.LookupMRO(val.DunderCall); ok {
					isCallable = true
				}
			}
			if isCallable {
				ctx.Raise(val.NewException(val.ValueErrorType, "no signature found for"+target.String()))
				return val.NoneVal()
			}
			ctx.Raise(val.NewException(val.TypeErrorType, target.String()+" is not a callable object"))
			return val.NoneVal()
		}

		if val.CodeInspectorHook == nil || co.HeaderPtr() == nil {
			ctx.Raise(val.NewException(val.ValueErrorType, "no code object available for signature"))
			return val.NoneVal()
		}

		hook := val.CodeInspectorHook
		posonly := hook.PosOnlyArgCount(co)
		argcount := hook.ArgCount(co)
		kwonly := hook.KWOnlyArgCount(co)
		flags := hook.Flags(co)
		hasVarArgs := (flags & CO_VARARGS) != 0
		hasVarKW := (flags & CO_VARKEYWORDS) != 0
		varnames := hook.VarNames(co)

		paramDict := val.NewDictVal(4).AsDict()

		numDefaults := len(defaults)
		defOffset := argcount - numDefaults

		annFor := func(name val.Value) val.Value {
			if annotations != nil {
				if v, ok := annotations[name.AsString()]; ok {
					return v
				}
			}
			return EmptyObject
		}

		idx := 0
		if isBoundMethod && len(varnames) > 0 {
			// Strip first positional (self/cls) by slicing.
			varnames = varnames[1:]
			if posonly > 0 {
				posonly--
			} else if argcount > 0 {
				argcount--
			}
			// Recompute default offset for remaining params.
			defOffset = argcount - numDefaults
		}
		// Apply partial binding: drop first len(partialArgs) positionals.
		if len(partialArgs) > 0 {
			n := len(partialArgs)
			n = min(n, len(varnames))
			// Drop from positional section first.
			dropped := 0
			for dropped < n && len(varnames) > 0 {
				// Only drop positional-or-below (posonly+argcount).
				if posonly+argcount <= 0 {
					break
				}
				varnames = varnames[1:]
				if posonly > 0 {
					posonly--
				} else {
					argcount--
				}
				dropped++
			}
			defOffset = argcount - numDefaults
			// Remaining partialArgs beyond positional are ignored (would be *args).
		}
		// 1. Positional-only params
		for i := 0; i < posonly && idx < len(varnames); i++ {
			name := varnames[idx]
			dflt := EmptyObject
			if idx >= defOffset && idx-defOffset < numDefaults {
				// Adjust for stripped self: defaults align to original argcount.
				dflt = defaults[idx-defOffset]
			}
			if v, ok := partialKw[name.AsString()]; ok {
				dflt = v
				delete(partialKw, name.AsString())
			}
			pInst := val.NewInstanceOfType(ParameterType)
			val.SetAttrCtx(ctx, pInst, val.InternString("name"), name)
			val.SetAttrCtx(ctx, pInst, val.InternString("kind"), kindPosOnly)
			val.SetAttrCtx(ctx, pInst, val.InternString("default"), dflt)
			val.SetAttrCtx(ctx, pInst, val.InternString("annotation"), annFor(name))
			paramDict.Set(name, pInst)
			idx++
		}

		// 2. Positional-or-keyword params
		for i := posonly; i < argcount && idx < len(varnames); i++ {
			name := varnames[idx]
			dflt := EmptyObject
			if idx >= defOffset && idx-defOffset < numDefaults {
				dflt = defaults[idx-defOffset]
			}
			kind := kindPosOrKw
			if v, ok := partialKw[name.AsString()]; ok {
				dflt = v
				delete(partialKw, name.AsString())
				// CPython partial semantics: a keyword-bound
				// positional-or-keyword parameter becomes keyword-only
				// in the derived signature.
				kind = kindKwOnly
			}
			pInst := val.NewInstanceOfType(ParameterType)
			val.SetAttrCtx(ctx, pInst, val.InternString("name"), name)
			val.SetAttrCtx(ctx, pInst, val.InternString("kind"), kind)
			val.SetAttrCtx(ctx, pInst, val.InternString("default"), dflt)
			val.SetAttrCtx(ctx, pInst, val.InternString("annotation"), annFor(name))
			paramDict.Set(name, pInst)
			idx++
		}

		// 3. Var-positional (*args)
		if hasVarArgs && idx < len(varnames) {
			name := varnames[idx]
			// If partial bound remaining positionals, they are consumed; keep *args.
			pInst := val.NewInstanceOfType(ParameterType)
			val.SetAttrCtx(ctx, pInst, val.InternString("name"), name)
			val.SetAttrCtx(ctx, pInst, val.InternString("kind"), kindVarPos)
			val.SetAttrCtx(ctx, pInst, val.InternString("default"), EmptyObject)
			val.SetAttrCtx(ctx, pInst, val.InternString("annotation"), annFor(name))
			paramDict.Set(name, pInst)
			idx++
		}

		// 4. Keyword-only params
		for i := 0; i < kwonly && idx < len(varnames); i++ {
			name := varnames[idx]
			dflt := EmptyObject
			if kwdefaults != nil {
				if d, ok := kwdefaults.Get(name); ok {
					dflt = d
				}
			}
			if v, ok := partialKw[name.AsString()]; ok {
				dflt = v
				delete(partialKw, name.AsString())
			}
			pInst := val.NewInstanceOfType(ParameterType)
			val.SetAttrCtx(ctx, pInst, val.InternString("name"), name)
			val.SetAttrCtx(ctx, pInst, val.InternString("kind"), kindKwOnly)
			val.SetAttrCtx(ctx, pInst, val.InternString("default"), dflt)
			val.SetAttrCtx(ctx, pInst, val.InternString("annotation"), annFor(name))
			paramDict.Set(name, pInst)
			idx++
		}

		// 5. Var-keyword (**kwargs)
		if hasVarKW && idx < len(varnames) {
			name := varnames[idx]
			pInst := val.NewInstanceOfType(ParameterType)
			val.SetAttrCtx(ctx, pInst, val.InternString("name"), name)
			val.SetAttrCtx(ctx, pInst, val.InternString("kind"), kindVarKw)
			val.SetAttrCtx(ctx, pInst, val.InternString("default"), EmptyObject)
			val.SetAttrCtx(ctx, pInst, val.InternString("annotation"), annFor(name))
			paramDict.Set(name, pInst)
		}

		retAnn := EmptyObject
		if hasRetAnnOverride {
			retAnn = retAnnOverride
		}
		sigInst := val.NewInstanceOfType(SignatureType)
		val.SetAttrCtx(ctx, sigInst, val.InternString("parameters"), val.ObjectVal(&paramDict.Header))
		val.SetAttrCtx(ctx, sigInst, val.InternString("return_annotation"), retAnn)
		return sigInst
	}))

	// getmro(cls) -> tuple of bases including cls.
	mod.Dict.Set(val.InternString("getmro"), val.NewBuiltinFuncVal("getmro", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			ctx.Raise(val.NewException(val.TypeErrorType, "getmro() requires a class"))
			return val.NoneVal()
		}
		tp := args[0].AsType()
		var out []val.Value
		for _, b := range tp.MRO {
			if b != nil {
				out = append(out, val.TypeVal(b))
			}
		}
		return val.NewTupleVal(out...)
	}))

	// getmembers(object[, predicate])
	mod.Dict.Set(val.InternString("getmembers"), val.NewBuiltinFuncVal("getmembers", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getmembers() requires 1 argument"))
			return val.NoneVal()
		}
		obj := args[0]
		var pred val.Value
		if len(args) > 1 && !args[1].IsNone() {
			pred = args[1]
		}
		// Use dir() builtin via VM.
		var names []string
		if vmInstance, ok := ctx.VM.(*VM); ok {
			if dirFn, ok := vmInstance.builtins.Get(val.InternString("dir")); ok {
				dirRes := ctx.Invoke1(dirFn, obj)
				if !ctx.HasException() && dirRes.IsList() {
					for _, n := range dirRes.AsList().Items {
						if n.IsAnyString() {
							names = append(names, n.AsString())
						}
					}
				} else if ctx.HasException() {
					ctx.ClearException()
				}
			}
		}
		type pair struct {
			k string
			v val.Value
		}
		var pairs []pair
		for _, nm := range names {
			v, ok := vmGetAttrSafe(ctx, obj, nm)
			if !ok {
				continue
			}
			if pred.HeaderPtr() != nil && !pred.IsNone() {
				r := ctx.Invoke1(pred, v)
				if ctx.HasException() {
					return val.NoneVal()
				}
				if !r.IsTruthy() {
					continue
				}
			}
			pairs = append(pairs, pair{nm, v})
		}
		// Sort by name (dir already sorted, but keep stable).
		for i := 1; i < len(pairs); i++ {
			j := i
			for j > 0 && pairs[j-1].k > pairs[j].k {
				pairs[j-1], pairs[j] = pairs[j], pairs[j-1]
				j--
			}
		}
		out := make([]val.Value, 0, len(pairs))
		for _, p := range pairs {
			out = append(out, val.NewTupleVal(val.NewStringVal(p.k), p.v))
		}
		return val.NewListVal(out...)
	}))

	// getclosurevars(func)
	mod.Dict.Set(val.InternString("getclosurevars"), val.NewBuiltinFuncVal("getclosurevars", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getclosurevars() requires 1 argument"))
			return val.NoneVal()
		}
		fn := args[0]
		if !fn.IsFunction() {
			ctx.Raise(val.NewException(val.TypeErrorType, "getclosurevars() requires a function"))
			return val.NoneVal()
		}
		f := fn.AsFunction()
		nonlocals := val.NewDictVal(4).AsDict()
		globalsMap := val.NewDictVal(4).AsDict()
		builtinsMap := val.NewDictVal(0).AsDict()
		unbound := val.NewSetVal().AsSet()
		co := AsCodeObject(f.Code)
		if co != nil && val.CodeInspectorHook != nil {
			freevars := val.CodeInspectorHook.FreeVars(f.Code)
			// f.Closure holds cells.
			closure := f.Closure
			for i, fv := range freevars {
				nm := fv.AsString()
				if i < len(closure) && closure[i].HeaderPtr() != nil {
					// Cell value: try to get cell_contents.
					if cellVal := closure[i]; cellVal.HeaderPtr() != nil {
						// Cells are PyCell; try attribute cell_contents via lookup.
						if content, ok := vmGetAttrSafe(ctx, cellVal, "cell_contents"); ok {
							nonlocals.Set(fv, content)
							continue
						}
						nonlocals.Set(fv, cellVal)
					}
				} else {
					unbound.Add(fv)
				}
				_ = nm
			}
		}
		// Build ClosureVars-like tuple (nonlocals, globals, builtins, unbound).
		// Return as tuple for unpacking; also support attribute access via instance.
		inst := val.NewInstanceOfType(val.ObjectType)
		inst.AsInstance().SetAttr(val.InternString("nonlocals"), val.ObjectVal(&nonlocals.Header))
		inst.AsInstance().SetAttr(val.InternString("globals"), val.ObjectVal(&globalsMap.Header))
		inst.AsInstance().SetAttr(val.InternString("builtins"), val.ObjectVal(&builtinsMap.Header))
		unboundList := val.NewListVal()
		for _, it := range unbound.Items() {
			unboundList.AsList().Append(it)
		}
		inst.AsInstance().SetAttr(val.InternString("unbound"), unboundList)
		// Also make it iterable as 4-tuple for compatibility.
		return inst
	}))

	// getgeneratorstate / getcoroutinestate
	mod.Dict.Set(val.InternString("getgeneratorstate"), val.NewBuiltinFuncVal("getgeneratorstate", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsGenerator() {
			ctx.Raise(val.NewException(val.TypeErrorType, "getgeneratorstate() requires a generator"))
			return val.NoneVal()
		}
		g := args[0].AsGenerator()
		switch g.State {
		case val.GenCreated:
			return val.NewStringVal("GEN_CREATED")
		case val.GenRunning:
			return val.NewStringVal("GEN_RUNNING")
		case val.GenSuspended:
			return val.NewStringVal("GEN_SUSPENDED")
		case val.GenClosed:
			return val.NewStringVal("GEN_CLOSED")
		default:
			return val.NewStringVal("GEN_CREATED")
		}
	}))
	mod.Dict.Set(val.InternString("getcoroutinestate"), val.NewBuiltinFuncVal("getcoroutinestate", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsCoroutine() {
			ctx.Raise(val.NewException(val.TypeErrorType, "getcoroutinestate() requires a coroutine"))
			return val.NoneVal()
		}
		c := args[0].AsCoroutine()
		switch c.State {
		case val.CoroCreated:
			return val.NewStringVal("CORO_CREATED")
		case val.CoroRunning:
			return val.NewStringVal("CORO_RUNNING")
		case val.CoroSuspended:
			return val.NewStringVal("CORO_SUSPENDED")
		case val.CoroClosed:
			return val.NewStringVal("CORO_CLOSED")
		default:
			return val.NewStringVal("CORO_CREATED")
		}
	}))
	for _, nm := range []string{"GEN_CREATED", "GEN_RUNNING", "GEN_SUSPENDED", "GEN_CLOSED", "CORO_CREATED", "CORO_RUNNING", "CORO_SUSPENDED", "CORO_CLOSED"} {
		mod.Dict.Set(val.InternString(nm), val.NewStringVal(nm))
	}

	// get_annotations / formatannotation
	mod.Dict.Set(val.InternString("get_annotations"), val.NewBuiltinFuncVal("get_annotations", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "get_annotations() requires 1 argument"))
			return val.NoneVal()
		}
		if v, ok := vmGetAttrSafe(ctx, args[0], "__annotations__"); ok && v.IsDict() {
			return v
		}
		return val.NewDictVal(0)
	}))
	mod.Dict.Set(val.InternString("formatannotation"), val.NewBuiltinFuncVal("formatannotation", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.NewStringVal("")
		}
		return val.NewStringVal(inspectFormatAnnotation(ctx, args[0]))
	}))
	mod.Dict.Set(val.InternString("formatannotationrelativeto"), val.NewBuiltinFuncVal("formatannotationrelativeto", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.NewStringVal("")
		}
		return val.NewStringVal(inspectFormatAnnotation(ctx, args[0]))
	}))

	// getmembers_static uses getattr_static (no dynamic lookup).
	mod.Dict.Set(val.InternString("getmembers_static"), val.NewBuiltinFuncVal("getmembers_static", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getmembers_static() requires 1 argument"))
			return val.NoneVal()
		}
		obj := args[0]
		var pred val.Value
		if len(args) > 1 && !args[1].IsNone() {
			pred = args[1]
		}
		getattrStaticFn, _ := mod.Dict.Get(val.InternString("getattr_static"))
		sentinel, _ := mod.Dict.Get(val.InternString("_sentinel"))
		var names []string
		if vmInstance, ok := ctx.VM.(*VM); ok {
			if dirFn, ok := vmInstance.builtins.Get(val.InternString("dir")); ok {
				dirRes := ctx.Invoke1(dirFn, obj)
				if !ctx.HasException() && dirRes.IsList() {
					for _, n := range dirRes.AsList().Items {
						if n.IsAnyString() {
							names = append(names, n.AsString())
						}
					}
				} else if ctx.HasException() {
					ctx.ClearException()
				}
			}
		}
		var out []val.Value
		for _, nm := range names {
			v := ctx.Invoke3(getattrStaticFn, obj, val.NewStringVal(nm), sentinel)
			if ctx.HasException() {
				ctx.ClearException()
				continue
			}
			if v.HeaderPtr() != nil && sentinel.HeaderPtr() != nil && v.HeaderPtr() == sentinel.HeaderPtr() {
				continue
			}
			if pred.HeaderPtr() != nil && !pred.IsNone() {
				r := ctx.Invoke1(pred, v)
				if ctx.HasException() {
					return val.NoneVal()
				}
				if !r.IsTruthy() {
					continue
				}
			}
			out = append(out, val.NewTupleVal(val.NewStringVal(nm), v))
		}
		return val.NewListVal(out...)
	}))

	// classify_class_attrs / getclasstree / walktree (minimal for mock compat).
	mod.Dict.Set(val.InternString("classify_class_attrs"), val.NewBuiltinFuncVal("classify_class_attrs", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			return val.NewListVal()
		}
		cls := args[0].AsType()
		membersFn, _ := mod.Dict.Get(val.InternString("getmembers"))
		members := ctx.Invoke1(membersFn, args[0])
		if ctx.HasException() || !members.IsList() {
			if ctx.HasException() {
				ctx.ClearException()
			}
			return val.NewListVal()
		}
		var out []val.Value
		for _, item := range members.AsList().Items {
			if !item.IsTuple() || len(item.AsTuple().Items) != 2 {
				continue
			}
			nm := item.AsTuple().Items[0]
			ob := item.AsTuple().Items[1]
			kind := val.NewStringVal("data")
			// Heuristic: routine -> method.
			if ob.IsFunction() || ob.IsBuiltinFunc() || ob.IsBoundMethod() {
				kind = val.NewStringVal("method")
			}
			home := val.TypeVal(cls)
			out = append(out, val.NewTupleVal(nm, kind, home, ob))
		}
		return val.NewListVal(out...)
	}))

	makeFrameInfo := func(ctx *val.ExecContext, fVal val.Value, context int) val.Value {
		if !fVal.IsFrame() {
			ctx.Raise(val.NewException(val.TypeErrorType, "frame expected"))
			return val.NoneVal()
		}
		f := fVal.AsFrame()
		fileName := "<unknown>"
		fnName := "<unknown>"
		line := f.IP
		if val.CodeInspectorHook != nil && f.CO.HeaderPtr() != nil {
			fileName = val.CodeInspectorHook.FileName(f.CO)
			fnName = val.CodeInspectorHook.QualName(f.CO)
			line = val.CodeInspectorHook.LineAt(f.CO, f.IP)
		}
		// code_context: surrounding lines.
		var ctxLines = val.NewListVal()
		idxVal := val.Int64Val(0)
		if context > 0 {
			if data, err := readSourceLines(fileName); err == nil {
				// line is 1-based.
				lo := max(line-context-1, 0)
				hi := min(line+context, len(data))
				var items []val.Value
				for _, l := range data[lo:hi] {
					items = append(items, val.NewStringVal(l))
				}
				ctxLines = val.NewListVal(items...)
				idxVal = val.Int64Val(int64(line - 1 - lo))
			}
		}
		info := val.NewInstanceOfType(FrameInfoType)
		inst := info.AsInstance()
		inst.SetAttr(val.InternString("frame"), fVal)
		inst.SetAttr(val.InternString("filename"), val.NewStringVal(fileName))
		inst.SetAttr(val.InternString("lineno"), val.Int64Val(int64(line)))
		inst.SetAttr(val.InternString("function"), val.NewStringVal(fnName))
		inst.SetAttr(val.InternString("code_context"), ctxLines)
		inst.SetAttr(val.InternString("index"), idxVal)
		return info
	}

	mod.Dict.Set(val.InternString("getframeinfo"), val.NewBuiltinFuncVal("getframeinfo", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getframeinfo() requires a frame"))
			return val.NoneVal()
		}
		context := 1
		if len(args) > 1 && args[1].IsInt64() {
			context = int(args[1].AsInt64())
		}
		return makeFrameInfo(ctx, args[0], context)
	}))

	frameBack := func(fVal val.Value) val.Value {
		if !fVal.IsFrame() {
			return val.NoneVal()
		}
		f := fVal.AsFrame()
		if f.Back.HeaderPtr() == nil || f.Back.IsNone() {
			return val.NoneVal()
		}
		return f.Back
	}

	mod.Dict.Set(val.InternString("getouterframes"), val.NewBuiltinFuncVal("getouterframes", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getouterframes() requires a frame"))
			return val.NoneVal()
		}
		context := 1
		if len(args) > 1 && args[1].IsInt64() {
			context = int(args[1].AsInt64())
		}
		var out []val.Value
		cur := args[0]
		for cur.HeaderPtr() != nil && !cur.IsNone() && cur.IsFrame() {
			out = append(out, makeFrameInfo(ctx, cur, context))
			cur = frameBack(cur)
		}
		return val.NewListVal(out...)
	}))
	mod.Dict.Set(val.InternString("getinnerframes"), val.NewBuiltinFuncVal("getinnerframes", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getinnerframes() requires a traceback"))
			return val.NoneVal()
		}
		tb := args[0]
		context := 1
		if len(args) > 1 && args[1].IsInt64() {
			context = int(args[1].AsInt64())
		}
		var frames []val.Value
		cur := tb
	loop:
		for cur.HeaderPtr() != nil && !cur.IsNone() && cur.IsTraceback() {
			tbNode := cur.AsTraceback()
			var fVal val.Value
			switch {
			case tbNode.Frame.HeaderPtr() != nil && !tbNode.Frame.IsNone():
				fVal = tbNode.Frame
			case !tbNode.Code.IsNone() && tbNode.Globals != nil:
				// Lazy node: materialize via frame is complex; use code info.
				// Build a FrameInfo directly from stored LineNo.
				info := val.NewInstanceOfType(FrameInfoType)
				inst := info.AsInstance()
				fileName := ""
				if val.CodeInspectorHook != nil {
					fileName = val.CodeInspectorHook.FileName(tbNode.Code)
				}
				inst.SetAttr(val.InternString("frame"), val.NoneVal())
				inst.SetAttr(val.InternString("filename"), val.NewStringVal(fileName))
				inst.SetAttr(val.InternString("lineno"), val.Int64Val(int64(tbNode.LineNo)))
				inst.SetAttr(val.InternString("function"), val.NewStringVal(""))
				inst.SetAttr(val.InternString("code_context"), val.NewListVal())
				inst.SetAttr(val.InternString("index"), val.Int64Val(0))
				frames = append(frames, info)
				cur = tbNode.Next
				continue
			default:
				break loop
			}
			frames = append(frames, makeFrameInfo(ctx, fVal, context))
			cur = tbNode.Next
		}
		return val.NewListVal(frames...)
	}))
	mod.Dict.Set(val.InternString("trace"), val.NewBuiltinFuncVal("trace", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		context := 1
		if len(args) > 0 && args[0].IsInt64() {
			context = int(args[0].AsInt64())
		}
		var tbVal = val.NoneVal()
		if vmInstance, ok := ctx.VM.(*VM); ok {
			if !vmInstance.lastException.IsNone() && vmInstance.lastException.IsInstance() {
				vmInstance.materializeDeferredTB(vmInstance.lastException)
				if tbAttr, ok := vmInstance.lastException.AsInstance().GetAttr(val.InternString("__traceback__")); ok {
					tbVal = tbAttr
				}
			}
		}
		if tbVal.IsNone() {
			return val.NewListVal()
		}
		innerFn, _ := mod.Dict.Get(val.InternString("getinnerframes"))
		return ctx.Invoke2(innerFn, tbVal, val.Int64Val(int64(context)))
	}))

	// findsource / getsourcelines / getsource / getblock
	mod.Dict.Set(val.InternString("findsource"), val.NewBuiltinFuncVal("findsource", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "findsource() requires 1 argument"))
			return val.NoneVal()
		}
		file, lnum, err := inspectFileAndLineMode(ctx, args[0], false)
		if err != nil {
			ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
			return val.NoneVal()
		}
		lines, err := readSourceLines(file)
		if err != nil {
			ctx.Raise(val.NewException(val.OSErrorType, "could not get source code"))
			return val.NoneVal()
		}
		var vals []val.Value
		for _, l := range lines {
			vals = append(vals, val.NewStringVal(l))
		}
		return val.NewTupleVal(val.NewListVal(vals...), val.Int64Val(int64(lnum)))
	}))
	mod.Dict.Set(val.InternString("getsourcelines"), val.NewBuiltinFuncVal("getsourcelines", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getsourcelines() requires 1 argument"))
			return val.NoneVal()
		}
		file, lnum, err := inspectFileAndLine(ctx, args[0])
		if err != nil {
			ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
			return val.NoneVal()
		}
		lines, err := readSourceLines(file)
		if err != nil {
			ctx.Raise(val.NewException(val.OSErrorType, "could not get source code"))
			return val.NoneVal()
		}
		if lnum < 0 || lnum >= len(lines) {
			ctx.Raise(val.NewException(val.OSErrorType, "lineno is out of bounds"))
			return val.NoneVal()
		}
		block := getBlockLines(lines[lnum:])
		var vals []val.Value
		for _, l := range block {
			vals = append(vals, val.NewStringVal(l))
		}
		return val.NewTupleVal(val.NewListVal(vals...), val.Int64Val(int64(lnum+1)))
	}))
	mod.Dict.Set(val.InternString("getsource"), val.NewBuiltinFuncVal("getsource", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getsource() requires 1 argument"))
			return val.NoneVal()
		}
		file, lnum, err := inspectFileAndLine(ctx, args[0])
		if err != nil {
			ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
			return val.NoneVal()
		}
		lines, err := readSourceLines(file)
		if err != nil {
			ctx.Raise(val.NewException(val.OSErrorType, "could not get source code"))
			return val.NoneVal()
		}
		if lnum < 0 || lnum >= len(lines) {
			ctx.Raise(val.NewException(val.OSErrorType, "lineno is out of bounds"))
			return val.NoneVal()
		}
		block := getBlockLines(lines[lnum:])
		var sb strings.Builder
		for _, l := range block {
			sb.WriteString(l)
		}
		return val.NewStringVal(sb.String())
	}))
	mod.Dict.Set(val.InternString("getblock"), val.NewBuiltinFuncVal("getblock", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsList() {
			ctx.Raise(val.NewException(val.TypeErrorType, "getblock() requires a list of lines"))
			return val.NoneVal()
		}
		var lines []string
		for _, v := range args[0].AsList().Items {
			if v.IsAnyString() {
				lines = append(lines, v.AsString())
			}
		}
		block := getBlockLines(lines)
		var vals []val.Value
		for _, l := range block {
			vals = append(vals, val.NewStringVal(l))
		}
		return val.NewListVal(vals...)
	}))

	// getfullargspec / getcallargs / getargvalues
	mod.Dict.Set(val.InternString("getfullargspec"), val.NewBuiltinFuncVal("getfullargspec", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getfullargspec() requires 1 argument"))
			return val.NoneVal()
		}
		sigFn, _ := mod.Dict.Get(val.InternString("signature"))
		// getfullargspec historically ignores __wrapped__ and always shows self.
		sig := ctx.Invoke2(sigFn, args[0], val.NewDictVal(0))
		// Re-invoke with skip_bound_arg=False to keep self.
		// Our signature() above already handles skip_bound_arg kw; call again.
		skipFalse := val.NewDictVal(1).AsDict()
		skipFalse.Set(val.InternString("skip_bound_arg"), val.BoolVal(false))
		_ = skipFalse
		if ctx.HasException() {
			ctx.ClearException()
			ctx.Raise(val.NewException(val.TypeErrorType, "unsupported callable"))
			return val.NoneVal()
		}
		if sig.IsNone() || !sig.IsInstance() {
			ctx.Raise(val.NewException(val.TypeErrorType, "unsupported callable"))
			return val.NoneVal()
		}
		paramsVal := val.GetAttrCtx(ctx, sig, val.InternString("parameters"))
		if !paramsVal.IsDict() {
			ctx.Raise(val.NewException(val.TypeErrorType, "unsupported callable"))
			return val.NoneVal()
		}
		var posonlyAndArgs []val.Value
		var varargs = val.NoneVal()
		var varkw = val.NoneVal()
		var kwonlyargs []val.Value
		var kwdefaults *val.PyDict
		var annotations = val.NewDictVal(4).AsDict()
		var defaults []val.Value
		retAnn := val.GetAttrCtx(ctx, sig, val.InternString("return_annotation"))
		if !isEmptyVal(retAnn) {
			annotations.Set(val.InternString("return"), retAnn)
		}
		for _, e := range paramsVal.AsDict().Items() {
			pname := e.Key.AsString()
			param := e.Value
			kind := paramKindToInt(val.GetAttrCtx(ctx, param, val.InternString("kind")))
			dflt := val.GetAttrCtx(ctx, param, val.InternString("default"))
			ann := val.GetAttrCtx(ctx, param, val.InternString("annotation"))
			if !isEmptyVal(ann) {
				annotations.Set(e.Key, ann)
			}
			switch kind {
			case 0, 1:
				posonlyAndArgs = append(posonlyAndArgs, e.Key)
				if !isEmptyVal(dflt) {
					defaults = append(defaults, dflt)
				}
			case 2:
				varargs = e.Key
			case 3:
				kwonlyargs = append(kwonlyargs, e.Key)
				if !isEmptyVal(dflt) {
					if kwdefaults == nil {
						kwdefaults = val.NewDictVal(4).AsDict()
					}
					kwdefaults.Set(e.Key, dflt)
				}
			case 4:
				varkw = e.Key
			}
			_ = pname
		}
		// Trim defaults to last N (already in order).
		var defaultsVal = val.NoneVal()
		if len(defaults) > 0 {
			defaultsVal = val.NewTupleVal(defaults...)
		}
		var kwonlyList = val.NewListVal(kwonlyargs...)
		var kwdefaultsVal = val.NoneVal()
		if kwdefaults != nil {
			kwdefaultsVal = val.ObjectVal(&kwdefaults.Header)
		}
		_ = kwonlyList
		// Return 7-tuple (args, varargs, varkw, defaults, kwonlyargs, kwonlydefaults, annotations).
		return val.NewTupleVal(
			val.NewListVal(posonlyAndArgs...),
			varargs,
			varkw,
			defaultsVal,
			val.NewListVal(kwonlyargs...),
			kwdefaultsVal,
			val.ObjectVal(&annotations.Header),
		)
	}))
	mod.Dict.Set(val.InternString("getcallargs"), val.NewBuiltinFuncVal("getcallargs", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getcallargs() requires at least 1 argument"))
			return val.NoneVal()
		}
		sigFn, _ := mod.Dict.Get(val.InternString("signature"))
		sig := ctx.Invoke1(sigFn, args[0])
		if ctx.HasException() || sig.IsNone() {
			return val.NoneVal()
		}
		bound := signatureBind(ctx, sig, args[1:], kwnames, false)
		if ctx.HasException() {
			return val.NoneVal()
		}
		// apply defaults.
		applyFn, _ := BoundArgsType.Dict.Get(val.InternString("apply_defaults"))
		_ = applyFn
		// Manually fill defaults via bind result.
		argDict := val.GetAttrCtx(ctx, bound, val.InternString("arguments"))
		if !argDict.IsDict() {
			return val.NewDictVal(0)
		}
		// Fill defaults for missing.
		paramsVal := val.GetAttrCtx(ctx, sig, val.InternString("parameters"))
		if paramsVal.IsDict() {
			d := argDict.AsDict()
			for _, e := range paramsVal.AsDict().Items() {
				if _, ok := d.Get(e.Key); ok {
					continue
				}
				param := e.Value
				dflt := val.GetAttrCtx(ctx, param, val.InternString("default"))
				kind := paramKindToInt(val.GetAttrCtx(ctx, param, val.InternString("kind")))
				if isEmptyVal(dflt) {
					switch kind {
					case 2:
						d.Set(e.Key, val.NewTupleVal())
					case 4:
						d.Set(e.Key, val.NewDictVal(0))
					}
					continue
				}
				d.Set(e.Key, dflt)
			}
		}
		return argDict
	}))

	return modVal
}

// cleanDoc mirrors inspect.cleandoc: expand tabs, strip the common
// indentation of lines after the first, and drop leading/trailing blank lines.
func cleanDoc(doc string) string {
	var sb strings.Builder
	col := 0
	for _, r := range doc {
		switch r {
		case '\t':
			n := 8 - col%8
			sb.WriteString(strings.Repeat(" ", n))
			col += n
		case '\n', '\r':
			sb.WriteRune(r)
			col = 0
		default:
			sb.WriteRune(r)
			col++
		}
	}
	lines := strings.Split(sb.String(), "\n")
	margin := math.MaxInt
	for _, l := range lines[1:] {
		trimmed := strings.TrimLeftFunc(l, unicode.IsSpace)
		if trimmed != "" {
			if ind := len(l) - len(trimmed); ind < margin {
				margin = ind
			}
		}
	}
	lines[0] = strings.TrimLeftFunc(lines[0], unicode.IsSpace)
	if margin < math.MaxInt {
		for i := 1; i < len(lines); i++ {
			if len(lines[i]) >= margin {
				lines[i] = lines[i][margin:]
			} else {
				lines[i] = ""
			}
		}
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	return strings.Join(lines, "\n")
}
