package capi

import (
	"fmt"
	"math"
	"math/big"
	"strings"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// CPython rich comparison opcodes (object.h).
const (
	pyLT = 0
	pyLE = 1
	pyEQ = 2
	pyNE = 3
	pyGT = 4
	pyGE = 5
)

// Py_TPFLAGS_IMMUTABLETYPE (object.h).
const pyTPFlagsImmutableType uint64 = 1 << 8

// PyException_GetCause returns a new reference to the exception's __cause__, or NULL.
func PyException_GetCause(ex unsafe.Pointer) unsafe.Pointer {
	if ex == nil {
		return nil
	}
	v := val.ArenaFromStub(ex)
	if v.IsInstance() {
		if cause, ok := v.AsInstance().GetAttr(val.InternString("__cause__")); ok && !cause.IsNone() {
			return val.ArenaToStub(cause)
		}
	}
	return nil
}

// PyException_SetCause sets the exception's __cause__ (stealing cause ref).
func PyException_SetCause(ex unsafe.Pointer, cause unsafe.Pointer) {
	if ex == nil {
		return
	}
	v := val.ArenaFromStub(ex)
	if !v.IsInstance() {
		return
	}
	if cause == nil {
		v.AsInstance().SetAttr(val.InternString("__cause__"), val.NoneVal())
		return
	}
	v.AsInstance().SetAttr(val.InternString("__cause__"), val.ArenaFromStub(cause))
}

// PyException_SetTraceback sets the exception's __traceback__.
func PyException_SetTraceback(ex unsafe.Pointer, tb unsafe.Pointer) int32 {
	if ex == nil {
		pyErrSetTypeError("PyException_SetTraceback called with NULL")
		return -1
	}
	v := val.ArenaFromStub(ex)
	if !v.IsInstance() {
		return 0
	}
	if tb == nil {
		v.AsInstance().SetAttr(val.InternString("__traceback__"), val.NoneVal())
		return 0
	}
	v.AsInstance().SetAttr(val.InternString("__traceback__"), val.ArenaFromStub(tb))
	return 0
}

func collectIterable(ctx *val.ExecContext, v val.Value) ([]val.Value, bool) {
	var items []val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		switch {
		case v.IsList():
			lst := v.AsList()
			n := lst.Len()
			items = make([]val.Value, n)
			for i := range n {
				items[i], _ = lst.Get(i)
			}
		case v.IsTuple():
			src := v.AsTuple().Items
			items = make([]val.Value, len(src))
			copy(items, src)
		default:
			if v.IsIter() || v.IsDict() || v.IsDictView() || v.IsSet() || v.IsFrozenSet() || v.IsString() || v.IsBytes() || v.IsByteArray() || v.Kind() == val.KindRange {
				itVal := val.NewIterVal(v)
				if itVal.Kind() == val.KindIter {
					it := itVal.AsIter()
					for {
						el, ok := it.Next()
						if !ok {
							break
						}
						items = append(items, el)
					}
					break
				}
			}
			if t := v.Type(); t != nil {
				if fn, _, ok := t.LookupMRO(val.InternString("__iter__")); ok {
					iterObj := ctx.Invoke1(fn, v)
					if ctx != nil && ctx.HasException() {
						return
					}
					if iterObj.Kind() == val.KindIter {
						it := iterObj.AsIter()
						for {
							el, ok2 := it.Next()
							if !ok2 {
								break
							}
							items = append(items, el)
						}
					} else if itType := iterObj.Type(); itType != nil {
						if nextFn, _, okNext := itType.LookupMRO(val.DunderNext); okNext {
							for {
								el := ctx.Invoke1(nextFn, iterObj)
								if ctx != nil && ctx.HasException() {
									if tp := ctx.ActiveException.Type(); tp != nil && val.IsSubclass(tp, val.StopIterationType) {
										ctx.ClearException()
									}
									return
								}
								items = append(items, el)
							}
						} else {
							pyErrSetTypeError("iter() returned non-iterator")
						}
					} else {
						pyErrSetTypeError("iter() returned non-iterator")
					}
				} else {
					pyErrSetTypeError("object is not iterable")
				}
			}
		}
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetTypeError("object is not iterable")
		}
		return nil, false
	}
	if ctx != nil && ctx.HasException() {
		return nil, false
	}
	return items, true
}

// PyFrozenSet_New creates a frozenset from an iterable (or empty frozenset if NULL).
func PyFrozenSet_New(iterable unsafe.Pointer) unsafe.Pointer {
	ctx := CurrentContext()
	if iterable == nil {
		return val.ArenaToStub(val.NewUniqueEmptyFrozenSet())
	}
	items, ok := collectIterable(ctx, val.ArenaFromStub(iterable))
	if !ok {
		return nil
	}
	fs, ok2 := val.NewFrozenSetValChecked(ctx, val.FrozenSetType, items...)
	if !ok2 {
		return nil
	}
	return val.ArenaToStub(fs)
}

// PyImport_ImportModule imports a module by C string name.
func PyImport_ImportModule(namePtr unsafe.Pointer) unsafe.Pointer {
	if namePtr == nil {
		pyErrSetTypeError("PyImport_ImportModule called with NULL")
		return nil
	}
	nameStub := PyUnicode_FromString(namePtr)
	if nameStub == nil {
		return nil
	}
	defer _Py_DecRef(nameStub)
	return PyImport_Import(nameStub)
}

// PyLong_FromUnsignedLong converts a C unsigned long to a Python int.
func PyLong_FromUnsignedLong(v uint64) unsafe.Pointer {
	if v <= uint64(math.MaxInt64) {
		return val.ArenaToStub(val.Int64Val(int64(v)))
	}
	return val.ArenaToStub(val.NewBigIntVal(new(big.Int).SetUint64(v)))
}

// PyLong_FromVoidPtr converts a pointer to a Python int.
func PyLong_FromVoidPtr(p unsafe.Pointer) unsafe.Pointer {
	return PyLong_FromUnsignedLong(uint64(uintptr(p)))
}

func runBinaryOp(aPtr, bPtr unsafe.Pointer, op string) unsafe.Pointer {
	if aPtr == nil || bPtr == nil {
		pyErrSetTypeError("NULL operand in numeric operation")
		return nil
	}
	ctx := CurrentContext()
	a := val.ArenaFromStub(aPtr)
	b := val.ArenaFromStub(bPtr)
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		switch op {
		case "+":
			res = val.AddCtx(ctx, a, b)
		case "%":
			res = val.ModCtx(ctx, a, b)
		case "&":
			res = val.BitAnd(ctx, a, b)
		case "//":
			res = val.FloorDivCtx(ctx, a, b)
		case "/":
			res = val.TrueDivCtx(ctx, a, b)
		case "*":
			res = val.MulCtx(ctx, a, b)
		case "iadd":
			res = val.NotImplementedVal()
			if ctx != nil {
				if method, _, ok := a.Type().LookupMRO(val.DunderIAdd); ok {
					res = ctx.Invoke2(method, a, b)
				}
			}
			if (ctx == nil || !ctx.HasException()) && res.IsNotImplemented() {
				res = val.AddCtx(ctx, a, b)
			}
		case "imul":
			res = val.NotImplementedVal()
			if ctx != nil {
				if method, _, ok := a.Type().LookupMRO(val.DunderIMul); ok {
					res = ctx.Invoke2(method, a, b)
				}
			}
			if (ctx == nil || !ctx.HasException()) && res.IsNotImplemented() {
				res = val.MulCtx(ctx, a, b)
			}
		}
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetTypeError("numeric operation failed")
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		return nil
	}
	if HasError() {
		return nil
	}
	return val.ArenaToStub(res)
}

// PyNumber_And implements a & b.
func PyNumber_And(a, b unsafe.Pointer) unsafe.Pointer { return runBinaryOp(a, b, "&") }

// PyNumber_FloorDivide implements a // b.
func PyNumber_FloorDivide(a, b unsafe.Pointer) unsafe.Pointer { return runBinaryOp(a, b, "//") }

// PyNumber_Multiply implements a * b.
func PyNumber_Multiply(a, b unsafe.Pointer) unsafe.Pointer { return runBinaryOp(a, b, "*") }

// PyNumber_Add implements a + b.
func PyNumber_Add(a, b unsafe.Pointer) unsafe.Pointer { return runBinaryOp(a, b, "+") }

// PyNumber_InPlaceMultiply implements a *= b.
func PyNumber_InPlaceMultiply(a, b unsafe.Pointer) unsafe.Pointer { return runBinaryOp(a, b, "imul") }

// PyNumber_Power implements pow(a, b, c).
func PyNumber_Power(aPtr, bPtr, cPtr unsafe.Pointer) unsafe.Pointer {
	if aPtr == nil || bPtr == nil {
		pyErrSetTypeError("NULL operand in PyNumber_Power")
		return nil
	}
	ctx := CurrentContext()
	a := val.ArenaFromStub(aPtr)
	b := val.ArenaFromStub(bPtr)
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		if cPtr != nil {
			c := val.ArenaFromStub(cPtr)
			if !c.IsNone() {
				var ba, bb, bc *big.Int
				switch {
				case a.IsInt64():
					ba = big.NewInt(a.AsInt64())
				case a.Kind() == val.KindBigInt:
					ba = new(big.Int).Set(&a.AsBigInt().Val)
				}
				switch {
				case b.IsInt64():
					bb = big.NewInt(b.AsInt64())
				case b.Kind() == val.KindBigInt:
					bb = new(big.Int).Set(&b.AsBigInt().Val)
				}
				switch {
				case c.IsInt64():
					bc = big.NewInt(c.AsInt64())
				case c.Kind() == val.KindBigInt:
					bc = new(big.Int).Set(&c.AsBigInt().Val)
				}
				if ba != nil && bb != nil && bc != nil && bc.Sign() != 0 {
					out := new(big.Int).Exp(ba, bb, bc)
					if out.IsInt64() {
						res = val.Int64Val(out.Int64())
					} else {
						res = val.NewBigIntVal(out)
					}
					return
				}
				pyErrSetTypeError("pow() 3rd argument requires integer operands")
				return
			}
		}
		res = val.PowCtx(ctx, a, b)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetTypeError("pow failed")
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		return nil
	}
	if HasError() {
		return nil
	}
	return val.ArenaToStub(res)
}

// PyObject_DelItem implements del o[k].
func PyObject_DelItem(oPtr, kPtr unsafe.Pointer) int32 {
	if oPtr == nil || kPtr == nil {
		pyErrSetTypeError("PyObject_DelItem called with NULL")
		return -1
	}
	ctx := CurrentContext()
	o := val.ArenaFromStub(oPtr)
	k := val.ArenaFromStub(kPtr)
	if o.IsDict() && o.Type() == val.DictType {
		if !o.AsDict().Delete(k) {
			pyErrSetString(val.KeyErrorType, k.String())
			return -1
		}
		return 0
	}
	t := o.Type()
	if t == nil {
		pyErrSetTypeError("object does not support item deletion")
		return -1
	}
	fn, _, ok := t.LookupMRO(val.InternString("__delitem__"))
	if !ok {
		pyErrSetTypeError("object does not support item deletion")
		return -1
	}
	var rec any
	func() {
		defer func() { rec = recover() }()
		_ = ctx.Invoke2(fn, o, k)
	}()
	if rec != nil {
		if ev, ok2 := rec.(val.Value); ok2 {
			SetError(ev)
		} else {
			pyErrSetTypeError("item deletion failed")
		}
		return -1
	}
	if ctx != nil && ctx.HasException() {
		return -1
	}
	return 0
}

// PyObject_GetItem implements o[k].
func PyObject_GetItem(oPtr, kPtr unsafe.Pointer) unsafe.Pointer {
	if oPtr == nil || kPtr == nil {
		pyErrSetTypeError("PyObject_GetItem called with NULL")
		return nil
	}
	ctx := CurrentContext()
	o := val.ArenaFromStub(oPtr)
	k := val.ArenaFromStub(kPtr)
	if o.IsDict() && o.Type() == val.DictType {
		got, ok := o.AsDict().Get(k)
		if !ok {
			pyErrSetString(val.KeyErrorType, k.String())
			return nil
		}
		return val.ArenaToStub(got)
	}
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		res = val.GetItemCtx(ctx, o, k)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetTypeError("object is not subscriptable")
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		return nil
	}
	if HasError() {
		return nil
	}
	return val.ArenaToStub(res)
}

// PySeqIter_New creates a sequence iterator that calls __getitem__/sq_item with
// increasing integer indices, matching CPython's PySeqIter_New. It must not
// delegate to PyObject_GetIter, which would recurse through tp_iter.
func PySeqIter_New(sequence unsafe.Pointer) unsafe.Pointer {
	if sequence == nil {
		pyErrSetTypeError("PySeqIter_New called with NULL")
		return nil
	}
	ctx := CurrentContext()
	o := val.ArenaFromStub(sequence)
	it := val.NewSeqIterForce(ctx, o)
	if it.IsNone() {
		pyErrSetTypeError("PySeqIter_New: object is not iterable")
		return nil
	}
	return val.ArenaToStub(it)
}

// PyObject_GetIter implements iter(o).
func PyObject_GetIter(oPtr unsafe.Pointer) unsafe.Pointer {
	if oPtr == nil {
		pyErrSetTypeError("PyObject_GetIter called with NULL")
		return nil
	}
	ctx := CurrentContext()
	o := val.ArenaFromStub(oPtr)
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		if t := o.Type(); t != nil {
			if fn, _, ok := t.LookupMRO(val.InternString("__iter__")); ok {
				res = ctx.Invoke1(fn, o)
				return
			}
			if o.IsNone() || o.IsBool() || o.IsInt64() || o.IsBigInt() || o.IsFloat64() || o.IsComplex() {
				pyErrSetTypeError("'" + t.Name + "' object is not iterable")
				return
			}
		}
		res = val.NewIterVal(o)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetTypeError("object is not iterable")
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		return nil
	}
	if HasError() {
		return nil
	}
	if rt := res.Type(); rt != nil {
		populateShadowTypeCallbacks(rt)
	}
	return val.ArenaToStub(res)
}

// PyObject_Hash implements hash(o).
func PyObject_Hash(oPtr unsafe.Pointer) int64 {
	if oPtr == nil {
		pyErrSetTypeError("PyObject_Hash called with NULL")
		return -1
	}
	ctx := CurrentContext()
	o := val.ArenaFromStub(oPtr)
	var h int64
	var rec any
	func() {
		defer func() { rec = recover() }()
		switch {
		case o.IsInt64():
			h = val.HashInt64(o.AsInt64())
		case o.IsBool():
			if o.AsBool() {
				h = 1
			} else {
				h = 0
			}
		case o.Kind() == val.KindBigInt:
			h = val.HashBigInt(&o.AsBigInt().Val)
		case o.IsFloat64():
			h = val.HashDouble(o.AsFloat64())
		case o.IsAnyString():
			h = int64(val.HashString(o.AsString()))
		case o.IsBytes():
			h = int64(val.HashBytes(o.AsBytes().Data))
		default:
			if t := o.Type(); t != nil {
				if fn, _, ok := t.LookupMRO(val.InternString("__hash__")); ok {
					hv := ctx.Invoke1(fn, o)
					if ctx != nil && ctx.HasException() {
						return
					}
					if hv.IsInt64() {
						h = hv.AsInt64()
						return
					}
				}
			}
			h = int64(val.HashValue(o))
		}
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetTypeError("unhashable type")
		}
		return -1
	}
	if ctx != nil && ctx.HasException() {
		return -1
	}
	if h == -1 {
		h = -2
	}
	return h
}

func resolveTypeArg(p unsafe.Pointer) *val.PyType {
	if p == nil {
		return nil
	}
	if t := val.ArenaTypeFromShadow(p); t != nil {
		return t
	}
	v := val.ArenaFromStub(p)
	if v.IsType() {
		return v.AsType()
	}
	return nil
}

func valTruthy(ctx *val.ExecContext, v val.Value) bool {
	switch {
	case v.IsBool():
		return v.AsBool()
	case v.IsNone():
		return false
	case v.IsInt64():
		return v.AsInt64() != 0
	case v.IsFloat64():
		return v.AsFloat64() != 0
	case v.IsAnyString():
		return v.StringByteLen() > 0
	case v.IsList():
		return len(v.AsList().Items) > 0
	case v.IsTuple():
		return len(v.AsTuple().Items) > 0
	case v.IsDict():
		return v.AsDict().Len() > 0
	case v.IsSet():
		return v.AsSet().Len() > 0
	default:
		if ctx != nil {
			if t := v.Type(); t != nil {
				if fn, _, ok := t.LookupMRO(val.InternString("__bool__")); ok {
					r := ctx.Invoke1(fn, v)
					if !ctx.HasException() && r.IsBool() {
						return r.AsBool()
					}
				} else if fn, _, ok := t.LookupMRO(val.InternString("__len__")); ok {
					r := ctx.Invoke1(fn, v)
					if !ctx.HasException() && r.IsInt64() {
						return r.AsInt64() != 0
					}
				}
			}
		}
		return true
	}
}

func iterNextVal(ctx *val.ExecContext, it val.Value) (val.Value, bool) {
	if it.Kind() == val.KindIter {
		return it.AsIter().Next()
	}
	if ctx != nil {
		if t := it.Type(); t != nil {
			if fn, _, ok := t.LookupMRO(val.InternString("__next__")); ok {
				next := ctx.Invoke1(fn, it)
				if ctx.HasException() {
					exc := ErrOccurred()
					if exc.IsInstance() && val.IsSubclass(exc.Type(), val.StopIterationType) {
						ctx.ClearException()
						return val.NoneVal(), false
					}
					return val.NoneVal(), false
				}
				return next, true
			}
		}
	}
	return val.NoneVal(), false
}

func callTypeCheckDunder(ctx *val.ExecContext, fn, target, arg val.Value) val.Value {
	if !fn.IsFunction() && !fn.IsBuiltinFunc() {
		bound := val.BindDunder(ctx, fn, target)
		if ctx != nil && ctx.HasException() {
			return val.BoolVal(false)
		}
		return ctx.Call(bound, []val.Value{arg}, nil)
	}
	return ctx.Call(fn, []val.Value{target, arg}, nil)
}

func isInstanceRecursive(ctx *val.ExecContext, inst val.Value, instType *val.PyType, cls val.Value) int32 {
	if cls.IsType() {
		t := cls.AsType()
		if instType != nil && val.IsSubclass(instType, t) {
			return 1
		}
		if t.Header.Type != nil && t.Header.Type != val.TypeType && ctx != nil {
			if fn, _, ok := t.Header.Type.LookupMRO(val.InternString("__instancecheck__")); ok {
				var res val.Value
				var rec any
				func() {
					defer func() { rec = recover() }()
					res = callTypeCheckDunder(ctx, fn, cls, inst)
				}()
				if rec != nil {
					if ev, ok := rec.(val.Value); ok {
						SetError(ev)
					} else {
						pyErrSetTypeError("__instancecheck__ failed")
					}
					return -1
				}
				if ctx.HasException() {
					return -1
				}
				if valTruthy(ctx, res) {
					return 1
				}
				return 0
			}
		}
		return 0
	}
	if cls.IsTuple() {
		for _, el := range cls.AsTuple().Items {
			r := isInstanceRecursive(ctx, inst, instType, el)
			if r != 0 {
				return r
			}
		}
		return 0
	}
	if ct := cls.Type(); ct != nil {
		if ct.Name == "UnionType" || ct.Name == "Union" {
			if ctx != nil {
				var args val.Value
				var rec any
				func() {
					defer func() { rec = recover() }()
					args = val.GetAttrCtx(ctx, cls, val.InternString("__args__"))
				}()
				if rec == nil && !ctx.HasException() && args.IsTuple() {
					return isInstanceRecursive(ctx, inst, instType, args)
				}
				if ctx.HasException() {
					ctx.ClearException()
				}
			}
		}
		if ct.Name == "GenericAlias" {
			pyErrSetTypeError("isinstance() argument 2 cannot be a parameterized generic")
			return -1
		}
		if ctx != nil {
			if fn, _, ok := ct.LookupMRO(val.InternString("__instancecheck__")); ok {
				var res val.Value
				var rec any
				func() {
					defer func() { rec = recover() }()
					res = callTypeCheckDunder(ctx, fn, cls, inst)
				}()
				if rec != nil {
					if ev, ok := rec.(val.Value); ok {
						SetError(ev)
					} else {
						pyErrSetTypeError("__instancecheck__ failed")
					}
					return -1
				}
				if ctx.HasException() {
					return -1
				}
				if valTruthy(ctx, res) {
					return 1
				}
				return 0
			}
		}
	}
	pyErrSetTypeError("isinstance() arg 2 must be a type, a tuple of types, or a union")
	return -1
}

// PyObject_IsInstance implements isinstance(inst, cls).
func PyObject_IsInstance(instPtr, clsPtr unsafe.Pointer) int32 {
	if instPtr == nil || clsPtr == nil {
		pyErrSetTypeError("PyObject_IsInstance called with NULL")
		return -1
	}
	inst := val.ArenaFromStub(instPtr)
	instType := inst.Type()
	ctx := CurrentContext()
	if t := resolveTypeArg(clsPtr); t != nil {
		return isInstanceRecursive(ctx, inst, instType, val.TypeVal(t))
	}
	return isInstanceRecursive(ctx, inst, instType, val.ArenaFromStub(clsPtr))
}

func isSubclassRecursive(ctx *val.ExecContext, derived *val.PyType, cls val.Value) int32 {
	if cls.IsType() {
		t := cls.AsType()
		if val.IsSubclass(derived, t) {
			return 1
		}
		if t.Header.Type != nil && t.Header.Type != val.TypeType && ctx != nil {
			if fn, _, ok := t.Header.Type.LookupMRO(val.InternString("__subclasscheck__")); ok {
				var res val.Value
				var rec any
				func() {
					defer func() { rec = recover() }()
					res = callTypeCheckDunder(ctx, fn, cls, val.TypeVal(derived))
				}()
				if rec != nil {
					if ev, ok := rec.(val.Value); ok {
						SetError(ev)
					} else {
						pyErrSetTypeError("__subclasscheck__ failed")
					}
					return -1
				}
				if ctx.HasException() {
					return -1
				}
				if valTruthy(ctx, res) {
					return 1
				}
				return 0
			}
		}
		return 0
	}
	if cls.IsTuple() {
		for _, el := range cls.AsTuple().Items {
			r := isSubclassRecursive(ctx, derived, el)
			if r != 0 {
				return r
			}
		}
		return 0
	}
	if ct := cls.Type(); ct != nil {
		if ct.Name == "UnionType" || ct.Name == "Union" {
			if ctx != nil {
				var args val.Value
				var rec any
				func() {
					defer func() { rec = recover() }()
					args = val.GetAttrCtx(ctx, cls, val.InternString("__args__"))
				}()
				if rec == nil && !ctx.HasException() && args.IsTuple() {
					return isSubclassRecursive(ctx, derived, args)
				}
				if ctx.HasException() {
					ctx.ClearException()
				}
			}
		}
		if ct.Name == "GenericAlias" {
			pyErrSetTypeError("issubclass() argument 2 cannot be a parameterized generic")
			return -1
		}
		if ctx != nil {
			if fn, _, ok := ct.LookupMRO(val.InternString("__subclasscheck__")); ok {
				var res val.Value
				var rec any
				func() {
					defer func() { rec = recover() }()
					res = callTypeCheckDunder(ctx, fn, cls, val.TypeVal(derived))
				}()
				if rec != nil {
					if ev, ok := rec.(val.Value); ok {
						SetError(ev)
					} else {
						pyErrSetTypeError("__subclasscheck__ failed")
					}
					return -1
				}
				if ctx.HasException() {
					return -1
				}
				if valTruthy(ctx, res) {
					return 1
				}
				return 0
			}
		}
	}
	pyErrSetTypeError("issubclass() arg 2 must be a class, a tuple of classes, or a union")
	return -1
}

// PyObject_IsSubclass implements issubclass(derived, cls).
func PyObject_IsSubclass(derivedPtr, clsPtr unsafe.Pointer) int32 {
	if derivedPtr == nil || clsPtr == nil {
		pyErrSetTypeError("PyObject_IsSubclass called with NULL")
		return -1
	}
	derived := resolveTypeArg(derivedPtr)
	if derived == nil {
		pyErrSetTypeError("issubclass() arg 1 must be a class")
		return -1
	}
	ctx := CurrentContext()
	if t := resolveTypeArg(clsPtr); t != nil {
		return isSubclassRecursive(ctx, derived, val.TypeVal(t))
	}
	return isSubclassRecursive(ctx, derived, val.ArenaFromStub(clsPtr))
}

// PyObject_IsTrue implements bool(o) returning 1, 0, or -1 on error.
func PyObject_IsTrue(oPtr unsafe.Pointer) int32 {
	if oPtr == nil {
		return 0
	}
	o := val.ArenaFromStub(oPtr)
	if o.IsBool() {
		if o.AsBool() {
			return 1
		}
		return 0
	}
	if o.IsNone() {
		return 0
	}
	if o.IsInt64() {
		if o.AsInt64() != 0 {
			return 1
		}
		return 0
	}
	if o.IsFloat64() {
		if o.AsFloat64() != 0 {
			return 1
		}
		return 0
	}
	if o.IsAnyString() {
		if o.StringByteLen() > 0 {
			return 1
		}
		return 0
	}
	if o.IsList() {
		if o.AsList().Len() > 0 {
			return 1
		}
		return 0
	}
	if o.IsTuple() {
		if len(o.AsTuple().Items) > 0 {
			return 1
		}
		return 0
	}
	if o.IsDict() {
		if o.AsDict().Len() > 0 {
			return 1
		}
		return 0
	}
	if o.IsBytes() {
		if len(o.AsBytes().Data) > 0 {
			return 1
		}
		return 0
	}
	if o.IsByteArray() {
		if len(o.AsByteArray().Bytes()) > 0 {
			return 1
		}
		return 0
	}
	if o.IsSet() {
		if o.AsSet().Len() > 0 {
			return 1
		}
		return 0
	}
	ctx := CurrentContext()
	if o.IsTruthyCtx(ctx) {
		return 1
	}
	if ctx != nil && ctx.HasException() {
		return -1
	}
	return 0
}

// PyObject_RichCompareBool compares two objects and returns 1 (true), 0 (false), or -1 (error).
func PyObject_RichCompareBool(aPtr, bPtr unsafe.Pointer, op int32) int32 {
	if aPtr == nil || bPtr == nil {
		pyErrSetTypeError("PyObject_RichCompareBool called with NULL")
		return -1
	}
	res := PyObject_RichCompare(aPtr, bPtr, op)
	if res == nil {
		return -1
	}
	truth := PyObject_IsTrue(res)
	_Py_DecRef(res)
	return truth
}

// PyObject_RichCompare implements rich comparison returning a new reference.
func PyObject_RichCompare(aPtr, bPtr unsafe.Pointer, op int32) unsafe.Pointer {
	if aPtr == nil || bPtr == nil {
		pyErrSetTypeError("PyObject_RichCompare called with NULL")
		return nil
	}
	var cmpOp uint8
	switch op {
	case pyLT:
		cmpOp = val.CmpLT
	case pyLE:
		cmpOp = val.CmpLTE
	case pyEQ:
		cmpOp = val.CmpEQ
	case pyNE:
		cmpOp = val.CmpNEQ
	case pyGT:
		cmpOp = val.CmpGT
	case pyGE:
		cmpOp = val.CmpGTE
	default:
		pyErrSetString(val.SystemErrorType, fmt.Sprintf("invalid rich compare op %d", op))
		return nil
	}
	ctx := CurrentContext()
	a := val.ArenaFromStub(aPtr)
	b := val.ArenaFromStub(bPtr)
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		res = val.RichCompare(ctx, a, b, cmpOp)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetTypeError("comparison failed")
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		return nil
	}
	if HasError() {
		return nil
	}
	return val.ArenaToStub(res)
}

// PyObject_Size implements len(o).
func PyObject_Size(oPtr unsafe.Pointer) int64 {
	if oPtr == nil {
		pyErrSetTypeError("PyObject_Size called with NULL")
		return -1
	}
	ctx := CurrentContext()
	o := val.ArenaFromStub(oPtr)
	var n int64
	var rec any
	func() {
		defer func() { rec = recover() }()
		res := val.BuiltinLen(ctx, val.NoneVal(), []val.Value{o}, nil)
		if res.IsInt64() {
			n = res.AsInt64()
		}
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetTypeError("object has no len()")
		}
		return -1
	}
	if ctx != nil && ctx.HasException() {
		return -1
	}
	return n
}

// PySequence_Check reports whether o supports the sequence protocol.
func PySequence_Check(oPtr unsafe.Pointer) int32 {
	if oPtr == nil {
		return 0
	}
	o := val.ArenaFromStub(oPtr)
	if o.IsDict() {
		return 0
	}
	switch {
	case o.IsTuple(), o.IsList(), o.IsAnyString(), o.IsBytes(), o.IsByteArray(), o.IsMemoryView():
		return 1
	}
	if t := o.Type(); t != nil {
		if _, _, ok := t.LookupMRO(val.InternString("__getitem__")); ok {
			return 1
		}
	}
	return 0
}

// PySequence_Contains implements ob in seq returning 1, 0, or -1 on error.
func PySequence_Contains(seqPtr, obPtr unsafe.Pointer) int32 {
	if seqPtr == nil || obPtr == nil {
		pyErrSetTypeError("PySequence_Contains called with NULL")
		return -1
	}
	ctx := CurrentContext()
	seq := val.ArenaFromStub(seqPtr)
	ob := val.ArenaFromStub(obPtr)
	if found, ok := val.ContainsSeqOrStrFast(ob, seq); ok {
		if found {
			return 1
		}
		return 0
	}
	if seq.IsDict() {
		if _, ok := seq.AsDict().Get(ob); ok {
			return 1
		}
		return 0
	}
	if seq.IsSet() {
		if seq.AsSet().Contains(ob) {
			return 1
		}
		return 0
	}
	if tp := seq.Type(); tp != nil {
		if fn, _, ok := tp.LookupMRO(val.DunderContains); ok && !fn.IsNone() {
			var res val.Value
			var rec any
			func() {
				defer func() { rec = recover() }()
				res = ctx.Call(fn, []val.Value{seq, ob}, nil)
			}()
			if rec != nil {
				if ev, isVal := rec.(val.Value); isVal {
					if ctx != nil {
						ctx.Raise(ev)
					}
					return -1
				}
				panic(rec)
			}
			if ctx != nil && ctx.HasException() {
				return -1
			}
			if valTruthy(ctx, res) {
				return 1
			}
			return 0
		}
	}
	items, ok := collectIterable(ctx, seq)
	if !ok {
		return -1
	}
	for _, it := range items {
		eq := val.RichCompare(ctx, it, ob, val.CmpEQ)
		if ctx != nil && ctx.HasException() {
			return -1
		}
		if eq.IsBool() && eq.AsBool() {
			return 1
		}
	}
	return 0
}

// PySequence_GetSlice implements seq[i1:i2].
func PySequence_GetSlice(oPtr unsafe.Pointer, i1, i2 int64) unsafe.Pointer {
	if oPtr == nil {
		pyErrSetTypeError("PySequence_GetSlice called with NULL")
		return nil
	}
	ctx := CurrentContext()
	o := val.ArenaFromStub(oPtr)
	sl := val.NewSliceVal(val.Int64Val(i1), val.Int64Val(i2), val.NoneVal())
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		res = val.GetItemCtx(ctx, o, sl)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetTypeError("sequence slicing failed")
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		return nil
	}
	if HasError() {
		return nil
	}
	return val.ArenaToStub(res)
}

// PySequence_Size implements len(seq).
func PySequence_Size(oPtr unsafe.Pointer) int64 {
	return PyObject_Size(oPtr)
}

// PySet_Add implements set.add(key).
func PySet_Add(setPtr, keyPtr unsafe.Pointer) int32 {
	if setPtr == nil || keyPtr == nil {
		pyErrSetTypeError("PySet_Add called with NULL")
		return -1
	}
	s := val.ArenaFromStub(setPtr)
	if !s.IsSet() {
		pyErrSetTypeError("PySet_Add argument must be set")
		return -1
	}
	if s.AsSet().IsEmptyFrozenSetSingleton() {
		pyErrSetTypeError("PySet_Add cannot mutate shared empty frozenset")
		return -1
	}
	k := val.ArenaFromStub(keyPtr)
	val.ArenaOwnActivate(s)
	var rec any
	func() {
		defer func() { rec = recover() }()
		s.AsSet().Add(k)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetTypeError("unhashable type")
		}
		return -1
	}
	return 0
}

// PySlice_AdjustIndices normalizes slice indices for a sequence of given length.
func PySlice_AdjustIndices(length int64, startPtr, stopPtr unsafe.Pointer, step int64) int64 {
	start := *(*int64)(startPtr)
	stop := *(*int64)(stopPtr)
	if step == 0 {
		pyErrSetValueError("slice step cannot be zero")
		return 0
	}
	if step > 0 {
		if start < 0 {
			start += length
			if start < 0 {
				start = 0
			}
		} else if start >= length {
			start = length
		}
		if stop < 0 {
			stop += length
			if stop < 0 {
				stop = 0
			}
		} else if stop >= length {
			stop = length
		}
		*(*int64)(startPtr) = start
		*(*int64)(stopPtr) = stop
		if stop <= start {
			return 0
		}
		return (stop-start-1)/step + 1
	}
	if start < 0 {
		start += length
		if start < -1 {
			start = -1
		}
	} else if start >= length {
		start = length - 1
	}
	if stop < 0 {
		stop += length
		if stop < -1 {
			stop = -1
		}
	} else if stop >= length {
		stop = length - 1
	}
	*(*int64)(startPtr) = start
	*(*int64)(stopPtr) = stop
	if start <= stop {
		return 0
	}
	return (stop-start+1)/step + 1
}

// PySlice_Unpack unpacks a slice object into (start, stop, step).
func PySlice_Unpack(slicePtr, startPtr, stopPtr, stepPtr unsafe.Pointer) int32 {
	if slicePtr == nil {
		pyErrSetTypeError("PySlice_Unpack called with NULL")
		return -1
	}
	v := val.ArenaFromStub(slicePtr)
	if v.Kind() != val.KindSlice {
		pyErrSetTypeError("PySlice_Unpack argument must be slice")
		return -1
	}
	sl := v.AsSlice()
	var step int64 = 1
	if !sl.Step.IsNone() {
		if sl.Step.IsInt64() {
			step = sl.Step.AsInt64()
		} else {
			pyErrSetTypeError("slice indices must be integers or None")
			return -1
		}
		if step == 0 {
			pyErrSetValueError("slice step cannot be zero")
			return -1
		}
	}
	var start int64
	switch {
	case sl.Start.IsNone():
		if step < 0 {
			start = math.MaxInt64
		} else {
			start = 0
		}
	case sl.Start.IsInt64():
		start = sl.Start.AsInt64()
	default:
		pyErrSetTypeError("slice indices must be integers or None")
		return -1
	}
	var stop int64
	switch {
	case sl.Stop.IsNone():
		if step < 0 {
			stop = math.MinInt64
		} else {
			stop = math.MaxInt64
		}
	case sl.Stop.IsInt64():
		stop = sl.Stop.AsInt64()
	default:
		pyErrSetTypeError("slice indices must be integers or None")
		return -1
	}
	if startPtr != nil {
		*(*int64)(startPtr) = start
	}
	if stopPtr != nil {
		*(*int64)(stopPtr) = stop
	}
	if stepPtr != nil {
		*(*int64)(stepPtr) = step
	}
	return 0
}

// PyCallable_Check reports whether o is callable.
func PyCallable_Check(oPtr unsafe.Pointer) int32 {
	if oPtr == nil {
		return 0
	}
	o := val.ArenaFromStub(oPtr)
	if val.IsCallable(o) {
		return 1
	}
	return 0
}

// PyErr_NoMemory sets MemoryError and returns NULL.
func PyErr_NoMemory() unsafe.Pointer {
	pyErrSetString(val.MemoryErrorType, "out of memory")
	return nil
}

// PyList_AsTuple returns a new tuple containing list elements.
func PyList_AsTuple(vPtr unsafe.Pointer) unsafe.Pointer {
	if vPtr == nil {
		pyErrSetTypeError("PyList_AsTuple called with NULL")
		return nil
	}
	v := val.ArenaFromStub(vPtr)
	if !v.IsList() {
		pyErrSetTypeError("PyList_AsTuple argument must be list")
		return nil
	}
	lst := v.AsList()
	n := lst.Len()
	items := make([]val.Value, n)
	for i := range n {
		items[i], _ = lst.Get(i)
	}
	return val.ArenaToStub(val.NewTupleVal(items...))
}

// PyModule_Add adds value to module under name (steals reference to value).
func PyModule_Add(modPtr, namePtr, valPtr unsafe.Pointer) int32 {
	if valPtr == nil {
		return -1
	}
	rc := PyModule_AddObject(modPtr, namePtr, valPtr)
	if rc != 0 {
		_Py_DecRef(valPtr)
	}
	return rc
}

// PyUnicode_AsUTF8String encodes unicode to UTF-8 bytes.
func PyUnicode_AsUTF8String(uPtr unsafe.Pointer) unsafe.Pointer {
	if uPtr == nil {
		pyErrSetTypeError("PyUnicode_AsUTF8String called with NULL")
		return nil
	}
	v := val.ArenaFromStub(uPtr)
	if !v.IsAnyString() {
		pyErrSetTypeError("PyUnicode_AsUTF8String argument must be str")
		return nil
	}
	return val.ArenaToStub(val.NewBytesVal([]byte(v.AsString())))
}

// PyUnicode_FromEncodedObject decodes a bytes-like object to str.
func PyUnicode_FromEncodedObject(objPtr, encPtr, errPtr unsafe.Pointer) unsafe.Pointer {
	if objPtr == nil {
		pyErrSetTypeError("PyUnicode_FromEncodedObject called with NULL")
		return nil
	}
	v := val.ArenaFromStub(objPtr)
	if v.IsAnyString() {
		pyErrSetTypeError("decoding str is not supported")
		return nil
	}
	_ = encPtr
	_ = errPtr
	var data []byte
	switch {
	case v.IsBytes():
		data = v.AsBytes().Data
	case v.IsByteArray():
		data = v.AsByteArray().Bytes()
	case v.IsMemoryView():
		data = v.AsMemoryView().Bytes()
	default:
		pyErrSetTypeError("argument must be bytes-like")
		return nil
	}
	return val.ArenaToStub(val.NewStringVal(string(data)))
}

// --- Group 2: strong-ref, buffer/view, compact unicode, variadic calls ---

// PyByteArray_AsString returns a pointer to the bytearray's NUL-terminated buffer.
func PyByteArray_AsString(oPtr unsafe.Pointer) unsafe.Pointer {
	if oPtr == nil {
		pyErrSetTypeError("PyByteArray_AsString called with NULL")
		return nil
	}
	v := val.ArenaFromStub(oPtr)
	if !v.IsByteArray() {
		pyErrSetTypeError("expected bytearray object")
		return nil
	}
	return val.ArenaStubUTF8(oPtr)
}

// PyByteArray_Size returns len(bytearray).
func PyByteArray_Size(oPtr unsafe.Pointer) int64 {
	if oPtr == nil {
		pyErrSetTypeError("PyByteArray_Size called with NULL")
		return -1
	}
	v := val.ArenaFromStub(oPtr)
	if !v.IsByteArray() {
		pyErrSetTypeError("expected bytearray object")
		return -1
	}
	return int64(len(v.AsByteArray().Bytes()))
}

// PyDict_GetItemRef returns 1 (found, strong ref), 0 (not found), or -1 (error).
func PyDict_GetItemRef(dPtr, kPtr, resultPtr unsafe.Pointer) int32 {
	if resultPtr != nil {
		storeCPtr(resultPtr, nil)
	}
	if dPtr == nil || kPtr == nil {
		pyErrSetTypeError("PyDict_GetItemRef called with NULL")
		return -1
	}
	d := val.ArenaFromStub(dPtr)
	if !d.IsDict() {
		pyErrSetTypeError("PyDict_GetItemRef argument must be dict")
		return -1
	}
	k := val.ArenaFromStub(kPtr)
	got, ok := d.AsDict().Get(k)
	if !ok {
		return 0
	}
	if resultPtr != nil {
		storeCPtr(resultPtr, val.ArenaToStub(got))
	}
	return 1
}

// PyIter_NextItem returns 1 (next item, strong ref), 0 (exhausted), or -1 (error).
func PyIter_NextItem(iterPtr, itemPtr unsafe.Pointer) int32 {
	if itemPtr != nil {
		storeCPtr(itemPtr, nil)
	}
	if iterPtr == nil {
		pyErrSetTypeError("PyIter_NextItem called with NULL")
		return -1
	}
	ctx := CurrentContext()
	it := val.ArenaFromStub(iterPtr)
	var next val.Value
	var ok bool
	var rec any
	func() {
		defer func() { rec = recover() }()
		if it.Kind() == val.KindIter {
			next, ok = it.AsIter().Next()
			return
		}
		if t := it.Type(); t != nil {
			if fn, _, found := t.LookupMRO(val.InternString("__next__")); found {
				next = ctx.Invoke1(fn, it)
				if ctx != nil && ctx.HasException() {
					return
				}
				ok = true
				return
			}
		}
		pyErrSetTypeError("object is not an iterator")
	}()
	if rec != nil {
		if ev, isVal := rec.(val.Value); isVal {
			if ev.Type() == val.StopIterationType || (ev.IsInstance() && val.IsSubclass(ev.Type(), val.StopIterationType)) {
				return 0
			}
			SetError(ev)
		} else {
			pyErrSetTypeError("iterator error")
		}
		return -1
	}
	if ctx != nil && ctx.HasException() {
		ev := ctx.ActiveException
		if ev.Type() == val.StopIterationType || (ev.IsInstance() && val.IsSubclass(ev.Type(), val.StopIterationType)) {
			ctx.ClearException()
			return 0
		}
		return -1
	}
	if !ok {
		return 0
	}
	if itemPtr != nil {
		storeCPtr(itemPtr, val.ArenaToStub(next))
	}
	return 1
}

// PyList_GetItemRef returns a strong reference to list[idx], or NULL with an
// exception set when idx is out of range or the argument is not a list.
//
// The return type matches CPython 3.14+ (PyObject *PyList_GetItemRef(PyObject
// *, Py_ssize_t)). The pre-3.14 out-parameter form is not compatible with
// extensions built against 3.14/3.15 headers.
func PyList_GetItemRef(listPtr unsafe.Pointer, idx int64) unsafe.Pointer {
	if listPtr == nil {
		pyErrSetTypeError("PyList_GetItemRef called with NULL")
		return nil
	}
	v := val.ArenaFromStub(listPtr)
	if !v.IsList() {
		pyErrSetTypeError("PyList_GetItemRef argument must be list")
		return nil
	}
	got, ok := v.AsList().Get(int(idx))
	if !ok {
		if CurrentContext() != nil {
			CurrentContext().Raise(val.NewIndexError("list index out of range"))
		} else {
			pyErrSetString(val.IndexErrorType, "list index out of range")
		}
		return nil
	}
	return val.ArenaToStub(got)
}

// PyMemoryView_FromMemory creates a memoryview wrapping a raw C buffer pointer.
// flags follows CPython's PyBUF_READ (0x100) / PyBUF_WRITE (0x200).
func PyMemoryView_FromMemory(mem unsafe.Pointer, size int64, flags int32) unsafe.Pointer {
	if size < 0 {
		pyErrSetString(val.ValueErrorType, "PyMemoryView_FromMemory(): size must be non-negative")
		return nil
	}
	if mem == nil && size > 0 {
		pyErrSetString(val.ValueErrorType, "PyMemoryView_FromMemory(): mem cannot be NULL when size > 0")
		return nil
	}
	var data []byte
	if size > 0 {
		data = unsafe.Slice((*byte)(mem), int(size))
	}
	readOnly := (flags & 0x200) == 0 // PyBUF_WRITE == 0x200
	mv := val.NewForeignMemoryViewVal(data, int(size), 1, readOnly, nil)
	return val.ArenaToStub(mv)
}

// PyByteArray_Resize resizes a bytearray in place.
func PyByteArray_Resize(baPtr unsafe.Pointer, newLen int64) int32 {
	if baPtr == nil {
		pyErrSetTypeError("PyByteArray_Resize called with NULL")
		return -1
	}
	if newLen < 0 {
		pyErrSetString(val.ValueErrorType, "PyByteArray_Resize(): length must be non-negative")
		return -1
	}
	v := val.ArenaFromStub(baPtr)
	if !v.IsByteArray() {
		pyErrSetTypeError("PyByteArray_Resize argument must be bytearray")
		return -1
	}
	ba := v.AsByteArray()
	cur := len(ba.Bytes())
	n := int(newLen)
	if n < cur {
		ba.SetBytes(ba.Bytes()[:n])
	} else if n > cur {
		if cap(ba.Bytes()) >= n+1 {
			ba.SetBytes(ba.Bytes()[:n])
			clear(ba.Bytes()[cur:n])
		} else {
			nb := make([]byte, n, n+1)
			copy(nb, ba.Bytes())
			ba.SetBytes(nb)
		}
	}
	if cap(ba.Bytes()) > n {
		ba.Bytes()[:n+1][n] = 0
	}
	val.ArenaSyncByteArrayStub(baPtr)
	return 0
}

// PyType_GetModuleByDef walks tp's MRO and returns the borrowed module stub
// associated with a type whose creating module matches def.
func PyType_GetModuleByDef(tpPtr, defPtr unsafe.Pointer) unsafe.Pointer {
	if tpPtr == nil {
		pyErrSetTypeError("PyType_GetModuleByDef called with NULL type")
		return nil
	}
	t := val.ArenaTypeFromShadow(tpPtr)
	if t == nil {
		if v := val.ArenaFromStub(tpPtr); v.IsType() {
			t = v.AsType()
		}
	}
	if t == nil {
		pyErrSetTypeError("PyType_GetModuleByDef argument must be a type")
		return nil
	}
	for _, m := range t.MRO {
		if modStub := lookupTypeModule(m); modStub != nil {
			mv := val.ArenaFromStub(modStub)
			if mv.IsModule() && lookupModDef(mv.AsModule()) == defPtr {
				return modStub
			}
		}
	}
	pyErrSetTypeError("PyType_GetModuleByDef: type '" + t.Name + "' has no associated module matching def")
	return nil
}

// PyMemoryView_FromObject creates a memoryview wrapping a bytes-like or
// buffer-protocol object.
func PyMemoryView_FromObject(basePtr unsafe.Pointer) unsafe.Pointer {
	if basePtr == nil {
		pyErrSetTypeError("PyMemoryView_FromObject called with NULL")
		return nil
	}
	v := val.ArenaFromStub(basePtr)
	switch {
	case v.IsMemoryView():
		return val.ArenaToStub(v)
	case v.IsBytes(), v.IsByteArray():
		return val.ArenaToStub(val.NewMemoryViewVal(v))
	default:
		var mv val.Value
		var rec any
		func() {
			defer func() { rec = recover() }()
			mv = val.NewMemoryViewVal(v)
		}()
		if rec != nil {
			if ev, ok := rec.(val.Value); ok {
				SetError(ev)
				return nil
			}
			msg := fmt.Sprint(rec)
			switch {
			case strings.HasPrefix(msg, "BufferError: "):
				pyErrSetString(val.BufferErrorType, strings.TrimPrefix(msg, "BufferError: "))
			case strings.HasPrefix(msg, "TypeError: "):
				pyErrSetTypeError(strings.TrimPrefix(msg, "TypeError: "))
			default:
				pyErrSetTypeError("memoryview: a bytes-like object is required")
			}
			return nil
		}
		if mv.IsMemoryView() {
			return val.ArenaToStub(mv)
		}
		pyErrSetTypeError("memoryview: a bytes-like object is required")
		return nil
	}
}

// PyMemoryView_GetContiguous returns a contiguous memoryview for obj.
// buffertype matches CPython's PyBUF_READ (0x100) / PyBUF_WRITE (0x200).
func PyMemoryView_GetContiguous(basePtr unsafe.Pointer, buffertype int32, order byte) unsafe.Pointer {
	if basePtr == nil {
		pyErrSetTypeError("PyMemoryView_GetContiguous called with NULL")
		return nil
	}
	v := val.ArenaFromStub(basePtr)
	if v.IsMemoryView() {
		mv := v.AsMemoryView()
		if mv != nil {
			if buffertype == 0x200 && mv.ReadOnly {
				pyErrSetString(val.TypeErrorType, "underlying buffer is not writable")
				return nil
			}
			// If already contiguous, return a new ref to the memoryview.
			if mv.NDim <= 1 {
				return val.ArenaToStub(v)
			}
		}
		// Copy non-contiguous view into contiguous bytes.
		cp, err := mv.ContiguousBytes(buffertype == 0x200)
		if err != nil {
			pyErrSetString(val.TypeErrorType, err.Error())
			return nil
		}
		return val.ArenaToStub(val.NewMemoryViewVal(val.NewBytesVal(cp)))
	}
	if v.IsBytes() || v.IsByteArray() {
		if buffertype == 0x200 && v.IsBytes() {
			pyErrSetString(val.TypeErrorType, "underlying buffer is not writable")
			return nil
		}
		return val.ArenaToStub(val.NewMemoryViewVal(v))
	}
	pyErrSetTypeError("memoryview: a bytes-like object is required")
	return nil
}

// PyUnicode_New allocates a writable CPython 3.15 compact PyASCIIObject/PyCompactUnicodeObject.
func PyUnicode_New(size int64, maxchar uint32) unsafe.Pointer {
	if size < 0 {
		pyErrSetValueError("negative string size")
		return nil
	}
	if maxchar > 0x10ffff {
		pyErrSetValueError("character not in range(0x110000)")
		return nil
	}
	return val.ArenaAllocUnicodeBuffer(int(size), maxchar)
}

func unpackBuildArgsToValues(argsPtr unsafe.Pointer, count uint64) []val.Value {
	if argsPtr == nil || count == 0 {
		return nil
	}
	out := make([]val.Value, count)
	for i := range count {
		base := unsafe.Add(argsPtr, int(i)*32)
		tag := *(*int32)(base)
		bits := *(*uint64)(unsafe.Add(base, 8))
		ptr := *(*unsafe.Pointer)(unsafe.Add(base, 16))
		dbl := *(*float64)(unsafe.Add(base, 24))
		switch tag {
		case 0: // BA_INT
			out[i] = val.Int64Val(int64(bits))
		case 1: // BA_UINT
			if bits <= uint64(math.MaxInt64) {
				out[i] = val.Int64Val(int64(bits))
			} else {
				out[i] = val.NewBigIntVal(new(big.Int).SetUint64(bits))
			}
		case 2: // BA_DOUBLE
			out[i] = val.Float64Val(dbl)
		case 3: // BA_OBJ
			if ptr == nil {
				out[i] = val.NoneVal()
			} else {
				out[i] = val.ArenaFromStub(ptr)
			}
		case 4: // BA_STR
			out[i] = val.NewStringVal(GoString(ptr))
		default:
			out[i] = val.NoneVal()
		}
	}
	return out
}

// PyObject_CallMethod invokes obj.name(*args) after shim unpacks va_list on arm64.
func PyObject_CallMethod(objPtr, namePtr, formatPtr, argsPtr unsafe.Pointer, count uint64) unsafe.Pointer {
	_ = formatPtr
	if objPtr == nil || namePtr == nil {
		pyErrSetTypeError("PyObject_CallMethod called with NULL")
		return nil
	}
	attrStub := PyObject_GetAttrString(objPtr, namePtr)
	if attrStub == nil {
		return nil
	}
	defer _Py_DecRef(attrStub)
	argVals := unpackBuildArgsToValues(argsPtr, count)
	return invokeCallableValues(attrStub, argVals)
}

// PyObject_CallMethodObjArgs invokes obj.name(args...) after shim collects NULL-terminated array.
func PyObject_CallMethodObjArgs(objPtr, nameObjPtr unsafe.Pointer, count int64, arrPtr unsafe.Pointer) unsafe.Pointer {
	if objPtr == nil || nameObjPtr == nil {
		pyErrSetTypeError("PyObject_CallMethodObjArgs called with NULL")
		return nil
	}
	attrStub := PyObject_GetAttr(objPtr, nameObjPtr)
	if attrStub == nil {
		return nil
	}
	defer _Py_DecRef(attrStub)
	var argVals []val.Value
	if count > 0 && arrPtr != nil {
		argVals = make([]val.Value, count)
		for i := range count {
			p := *(*unsafe.Pointer)(unsafe.Add(arrPtr, int(i)*8))
			argVals[i] = val.ArenaFromStub(p)
		}
	}
	return invokeCallableValues(attrStub, argVals)
}

// PyObject_CallFunction invokes callable(*args) after shim unpacks va_list on arm64.
func PyObject_CallFunction(callablePtr, formatPtr, argsPtr unsafe.Pointer, count uint64) unsafe.Pointer {
	_ = formatPtr
	if callablePtr == nil {
		pyErrSetTypeError("PyObject_CallFunction called with NULL")
		return nil
	}
	argVals := unpackBuildArgsToValues(argsPtr, count)
	return invokeCallableValues(callablePtr, argVals)
}

func invokeCallableValues(callablePtr unsafe.Pointer, argVals []val.Value) unsafe.Pointer {
	ctx := CurrentContext()
	syncErrorFromTstate()
	fn := val.ArenaFromStub(callablePtr)
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		if ctx == nil {
			if fn.IsBuiltinFunc() {
				res = fn.AsBuiltinFunc().Fn(nil, fn, argVals, nil)
			} else if tpCall := fn.Type().Slots.TpCall; tpCall != nil {
				res = tpCall(nil, fn, argVals, nil)
			} else {
				pyErrSetTypeError("object is not callable")
			}
			return
		}
		res = ctx.Call(fn, argVals, nil)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetString(val.RuntimeErrorType, "callable invocation failed")
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		return nil
	}
	if HasError() {
		return nil
	}
	return val.ArenaToStub(res)
}

// --- Group 3: heap types, inline type data, generic alias ---

// PyObject_GenericGetDict returns a strong ref to obj's __dict__.
func PyObject_GenericGetDict(objPtr, context unsafe.Pointer) unsafe.Pointer {
	_ = context
	if objPtr == nil {
		pyErrSetTypeError("PyObject_GenericGetDict called with NULL")
		return nil
	}
	v := val.ArenaFromStub(objPtr)
	if v.IsModule() {
		return val.ArenaToStub(val.DictVal(v.AsModule().Dict))
	}
	if v.IsCInstance() {
		ci := v.AsCInstance()
		if ci.Dict == nil {
			ci.Dict = val.NewDictVal(4).AsDict()
		}
		return val.ArenaToStub(val.DictVal(ci.Dict))
	}
	if v.IsInstance() {
		ctx := CurrentContext()
		var res val.Value
		var rec any
		func() {
			defer func() { rec = recover() }()
			res = val.GetAttrCtx(ctx, v, val.InternString("__dict__"))
		}()
		if rec == nil && (ctx == nil || !ctx.HasException()) && res.IsDict() {
			return val.ArenaToStub(res)
		}
		if ctx != nil && ctx.HasException() {
			ctx.ClearException()
		}
		inst := v.AsInstance()
		d := val.NewDictVal(4).AsDict()
		if inst.Shape != nil {
			for _, attr := range inst.Shape.Attrs {
				if sv, ok := inst.GetSlot(attr.Index); ok {
					d.Set(attr.Name, sv)
				}
			}
		}
		return val.ArenaToStub(val.DictVal(d))
	}
	pyErrSetString(val.AttributeErrorType, "object has no attribute '__dict__'")
	return nil
}

// PyObject_GenericSetDict replaces obj's __dict__.
func PyObject_GenericSetDict(objPtr, valPtr, context unsafe.Pointer) int32 {
	_ = context
	if objPtr == nil || valPtr == nil {
		pyErrSetTypeError("PyObject_GenericSetDict called with NULL")
		return -1
	}
	obj := val.ArenaFromStub(objPtr)
	dv := val.ArenaFromStub(valPtr)
	if !dv.IsDict() {
		pyErrSetTypeError("__dict__ must be set to a dictionary")
		return -1
	}
	if obj.IsModule() {
		obj.AsModule().Dict = dv.AsDict()
		return 0
	}
	if obj.IsCInstance() {
		obj.AsCInstance().Dict = dv.AsDict()
		return 0
	}
	if obj.IsInstance() {
		inst := obj.AsInstance()
		for _, it := range dv.AsDict().Items() {
			inst.SetAttr(it.Key, it.Value)
		}
		return 0
	}
	pyErrSetString(val.AttributeErrorType, "object has no attribute '__dict__'")
	return -1
}

// PyObject_GetTypeData returns a pointer to cls's PEP 697 inline instance data.
func PyObject_GetTypeData(objPtr, clsPtr unsafe.Pointer) unsafe.Pointer {
	if objPtr == nil || clsPtr == nil {
		pyErrSetTypeError("PyObject_GetTypeData called with NULL")
		return nil
	}
	t := resolveTypeArg(clsPtr)
	if t == nil {
		pyErrSetTypeError("PyObject_GetTypeData cls must be a type")
		return nil
	}
	off := val.ArenaTypeDataOffset(t)
	if off <= 0 {
		off = 16
	}
	return unsafe.Add(objPtr, off)
}

// PyObject_GetTypeData_DuringGC returns a pointer to cls's inline instance data during GC.
func PyObject_GetTypeData_DuringGC(objPtr, clsPtr unsafe.Pointer) unsafe.Pointer {
	return PyObject_GetTypeData(objPtr, clsPtr)
}

// PyType_Freeze marks a type immutable (PEP 639 / 3.14+).
func PyType_Freeze(typePtr unsafe.Pointer) int32 {
	if typePtr == nil {
		pyErrSetTypeError("PyType_Freeze called with NULL")
		return -1
	}
	flagsPtr := (*uint64)(unsafe.Add(typePtr, 168))
	*flagsPtr |= pyTPFlagsImmutableType
	return 0
}

// PyType_FromSlots creates a heap type from a PEP 820 / 3.15 PySlot array.
func PyType_FromSlots(slotsPtr unsafe.Pointer) unsafe.Pointer {
	if slotsPtr == nil {
		pyErrSetTypeError("PyType_FromSlots called with NULL slots")
		return nil
	}
	pySlots := readPySlots(slotsPtr)
	name := "CType"
	basicsize := 0
	extraBasicsize := 0
	itemsize := 0
	var baseTypes []*val.PyType
	slots := make([]typeSlotEntry, 0, len(pySlots))
	for _, s := range pySlots {
		slots = append(slots, s)
		switch s.id {
		case slot_tp_name:
			if s.pfunc != nil {
				name = GoString(s.pfunc)
			}
		case slot_tp_basicsize:
			basicsize = int(int64(s.ival))
			if basicsize == 0 && s.pfunc != nil {
				basicsize = int(int64(uintptr(s.pfunc)))
			}
		case slot_tp_extra_basicsize:
			extraBasicsize = int(int64(s.ival))
			if extraBasicsize == 0 && s.pfunc != nil {
				extraBasicsize = int(int64(uintptr(s.pfunc)))
			}
		case slot_tp_itemsize:
			itemsize = int(int64(s.ival))
			if itemsize == 0 && s.pfunc != nil {
				itemsize = int(int64(uintptr(s.pfunc)))
			}
		case slot_tp_base:
			if bt := resolveTypeArg(s.pfunc); bt != nil {
				baseTypes = []*val.PyType{bt}
			}
		case slot_tp_bases:
			if s.pfunc != nil {
				bv := val.ArenaFromStub(s.pfunc)
				if bv.IsTuple() {
					for _, it := range bv.AsTuple().Items {
						if it.IsType() {
							baseTypes = append(baseTypes, it.AsType())
						}
					}
				}
			}
		}
	}
	if len(baseTypes) == 0 && val.ObjectType != nil {
		baseTypes = []*val.PyType{val.ObjectType}
	}
	dict := val.NewDictVal(16).AsDict()
	t, err := val.NewType(name, baseTypes, dict)
	if err != nil {
		pyErrSetString(val.RuntimeErrorType, "PyType_FromSlots: "+err.Error())
		return nil
	}
	t.Flags |= val.FlagHeapType
	switch {
	case extraBasicsize > 0:
		baseSize := 16
		for _, b := range baseTypes {
			if b != nil && b.Basicsize > baseSize {
				baseSize = b.Basicsize
			}
		}
		alignedBase := (baseSize + 7) &^ 7
		t.Basicsize = alignedBase + extraBasicsize
		t.Flags |= val.FlagHasCExtBase
		val.ArenaSetTypeDataOffset(t, alignedBase)
	case basicsize < 0:
		baseSize := 16
		for _, b := range baseTypes {
			if b != nil && b.Basicsize > baseSize {
				baseSize = b.Basicsize
			}
		}
		alignedBase := (baseSize + 7) &^ 7
		t.Basicsize = alignedBase + (-basicsize)
		t.Flags |= val.FlagHasCExtBase
		val.ArenaSetTypeDataOffset(t, alignedBase)
	case basicsize > 0:
		t.Basicsize = basicsize
		if basicsize > 16 {
			t.Flags |= val.FlagHasCExtBase
		}
	}
	if itemsize > 0 {
		t.Itemsize = itemsize
	}
	t.Native = &val.NativeTypeInfo{}
	applySlotsToType(t, slots)
	populateShadowTypeCallbacks(t)
	t.InvalidateVersion()
	return val.ArenaToStub(val.TypeVal(t))
}

// Py_GenericAlias creates a generic alias object (origin[args]).
func Py_GenericAlias(originPtr, argsPtr unsafe.Pointer) unsafe.Pointer {
	if originPtr == nil || argsPtr == nil {
		pyErrSetTypeError("Py_GenericAlias called with NULL")
		return nil
	}
	origin := val.ArenaFromStub(originPtr)
	args := val.ArenaFromStub(argsPtr)
	ctx := CurrentContext()
	// Construct via types.GenericAlias(origin, args) when available so even
	// custom C types that delegate __class_getitem__ -> Py_GenericAlias get a
	// real GenericAlias without infinite recursion.
	if ctx != nil {
		var res val.Value
		var rec any
		func() {
			defer func() { rec = recover() }()
			typesName := []byte("types\x00")
			tmPtr := PyImport_ImportModule(unsafe.Pointer(&typesName[0]))
			if tmPtr != nil {
				typesMod := val.ArenaFromStub(tmPtr)
				_Py_DecRef(tmPtr)
				gaCls := val.GetAttrCtx(ctx, typesMod, val.InternString("GenericAlias"))
				if !gaCls.IsNone() && !ctx.HasException() {
					res = ctx.Call(gaCls, []val.Value{origin, args}, nil)
				}
			}
		}()
		if rec == nil && !ctx.HasException() && !res.IsNone() {
			return val.ArenaToStub(res)
		}
		if ctx.HasException() {
			ctx.ClearException()
		}
	}
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		res = val.GetItemCtx(ctx, origin, args)
	}()
	if rec == nil && (ctx == nil || !ctx.HasException()) && !res.IsNone() {
		return val.ArenaToStub(res)
	}
	if ctx != nil && ctx.HasException() {
		ctx.ClearException()
	}
	ns := val.NewDictVal(4).AsDict()
	ns.Set(val.InternString("__origin__"), origin)
	ns.Set(val.InternString("__args__"), args)
	return val.ArenaToStub(val.DictVal(ns))
}

// --- CPython 3.15 extended C-API handlers (slots 173..203) ---

func PyDict_Clear(mpPtr unsafe.Pointer) {
	if mpPtr == nil {
		return
	}
	v := val.ArenaFromStub(mpPtr)
	if v.IsDict() {
		v.AsDict().Clear()
	}
}

func PyDict_Contains(mpPtr, keyPtr unsafe.Pointer) int32 {
	if mpPtr == nil || keyPtr == nil {
		pyErrSetTypeError("PyDict_Contains called with NULL")
		return -1
	}
	v := val.ArenaFromStub(mpPtr)
	if !v.IsDict() {
		pyErrSetTypeError("PyDict_Contains expects dict")
		return -1
	}
	k := val.ArenaFromStub(keyPtr)
	if _, ok := v.AsDict().Get(k); ok {
		return 1
	}
	return 0
}

func PyDict_Copy(mpPtr unsafe.Pointer) unsafe.Pointer {
	if mpPtr == nil {
		pyErrSetTypeError("PyDict_Copy called with NULL")
		return nil
	}
	v := val.ArenaFromStub(mpPtr)
	if !v.IsDict() {
		pyErrSetTypeError("PyDict_Copy expects dict")
		return nil
	}
	return val.ArenaToStub(val.DictVal(v.AsDict().Copy()))
}

func PyDict_DelItem(mpPtr, keyPtr unsafe.Pointer) int32 {
	if mpPtr == nil || keyPtr == nil {
		pyErrSetTypeError("PyDict_DelItem called with NULL")
		return -1
	}
	v := val.ArenaFromStub(mpPtr)
	if !v.IsDict() {
		pyErrSetTypeError("PyDict_DelItem expects dict")
		return -1
	}
	k := val.ArenaFromStub(keyPtr)
	if !v.AsDict().Delete(k) {
		pyErrSetString(val.KeyErrorType, fmt.Sprintf("%v", k))
		return -1
	}
	return 0
}

func PyDict_Keys(mpPtr unsafe.Pointer) unsafe.Pointer {
	if mpPtr == nil {
		pyErrSetTypeError("PyDict_Keys called with NULL")
		return nil
	}
	v := val.ArenaFromStub(mpPtr)
	if !v.IsDict() {
		pyErrSetTypeError("PyDict_Keys expects dict")
		return nil
	}
	return val.ArenaToStub(val.NewListVal(v.AsDict().Keys()...))
}

func PyDict_Update(mpPtr, otherPtr unsafe.Pointer) int32 {
	if mpPtr == nil || otherPtr == nil {
		pyErrSetTypeError("PyDict_Update called with NULL")
		return -1
	}
	v := val.ArenaFromStub(mpPtr)
	if !v.IsDict() {
		pyErrSetTypeError("PyDict_Update expects dict")
		return -1
	}
	d := v.AsDict()
	val.ArenaOwnActivate(v)
	other := val.ArenaFromStub(otherPtr)
	if other.IsDict() {
		for _, it := range other.AsDict().Items() {
			d.Set(it.Key, it.Value)
		}
		return 0
	}
	ctx := CurrentContext()
	if ctx != nil {
		var rec any
		func() {
			defer func() { rec = recover() }()
			if keysFn, ok := getAttrNoErr(ctx, other, "keys"); ok {
				ks := ctx.Call(keysFn, nil, nil)
				if ctx.HasException() {
					return
				}
				it := val.NewIterVal(ks)
				for {
					k, more := iterNextVal(ctx, it)
					if ctx.HasException() || !more {
						return
					}
					valItem := val.GetItemCtx(ctx, other, k)
					if ctx.HasException() {
						return
					}
					d.Set(k, valItem)
				}
			}
			it := val.NewIterVal(other)
			for {
				pair, more := iterNextVal(ctx, it)
				if ctx.HasException() || !more {
					return
				}
				pit := val.NewIterVal(pair)
				k, ok1 := iterNextVal(ctx, pit)
				vItem, ok2 := iterNextVal(ctx, pit)
				if ctx.HasException() || !ok1 || !ok2 {
					pyErrSetValueError("dictionary update sequence element has wrong length")
					return
				}
				d.Set(k, vItem)
			}
		}()
		if rec != nil {
			if ev, ok := rec.(val.Value); ok {
				SetError(ev)
			} else {
				pyErrSetTypeError("PyDict_Update failed")
			}
			return -1
		}
		if ctx.HasException() || HasError() {
			return -1
		}
		return 0
	}
	pyErrSetTypeError("PyDict_Update requires mapping or iterable")
	return -1
}

// PyDict_Merge merges another mapping into dict. When override is false,
// existing destination keys are preserved.
func PyDict_Merge(dictPtr, otherPtr unsafe.Pointer, override int32) int32 {
	if dictPtr == nil || otherPtr == nil {
		pyErrSetTypeError("PyDict_Merge called with NULL")
		return -1
	}
	destination := val.ArenaFromStub(dictPtr)
	if !destination.IsDict() {
		pyErrSetTypeError("PyDict_Merge expects dict")
		return -1
	}
	if override != 0 {
		rc := PyDict_Update(dictPtr, otherPtr)
		val.ArenaSyncDictLen(dictPtr)
		return rc
	}

	source := val.ArenaFromStub(otherPtr)
	val.ArenaOwnActivate(destination)
	if source.IsDict() {
		for _, item := range source.AsDict().Items() {
			if _, exists := destination.AsDict().Get(item.Key); !exists {
				destination.AsDict().Set(item.Key, item.Value)
			}
		}
		val.ArenaSyncDictLen(dictPtr)
		return 0
	}

	// Build a temporary dict so mappings and iterables use PyDict_Update, then
	// copy only keys missing from the destination.
	temporary := PyDict_New()
	defer _Py_DecRef(temporary)
	if rc := PyDict_Update(temporary, otherPtr); rc != 0 {
		return -1
	}
	temporaryValue := val.ArenaFromStub(temporary)
	for _, item := range temporaryValue.AsDict().Items() {
		if _, exists := destination.AsDict().Get(item.Key); !exists {
			destination.AsDict().Set(item.Key, item.Value)
		}
	}
	val.ArenaSyncDictLen(dictPtr)
	return 0
}

func getAttrNoErr(ctx *val.ExecContext, obj val.Value, name string) (val.Value, bool) {
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		res = val.GetAttrCtx(ctx, obj, val.InternString(name))
	}()
	if rec != nil {
		return val.NoneVal(), false
	}
	if ctx != nil && ctx.HasException() {
		ctx.ClearException()
		return val.NoneVal(), false
	}
	return res, true
}

func PyFrozenDict_New(iterPtr unsafe.Pointer) unsafe.Pointer {
	ctx := CurrentContext()
	if iterPtr == nil {
		var res val.Value
		if ctx != nil {
			res = ctx.Call(val.TypeVal(val.FrozenDictType), nil, nil)
		} else {
			res = val.NewDictVal(0)
		}
		return val.ArenaToStub(res)
	}
	arg := val.ArenaFromStub(iterPtr)
	if ctx != nil {
		var res val.Value
		var rec any
		func() {
			defer func() { rec = recover() }()
			res = ctx.Call(val.TypeVal(val.FrozenDictType), []val.Value{arg}, nil)
		}()
		if rec != nil {
			if ev, ok := rec.(val.Value); ok {
				SetError(ev)
			} else {
				pyErrSetTypeError("frozendict() failed")
			}
			return nil
		}
		if ctx.HasException() {
			return nil
		}
		return val.ArenaToStub(res)
	}
	if arg.IsDict() {
		return val.ArenaToStub(val.DictVal(arg.AsDict().Copy()))
	}
	return val.ArenaToStub(val.NewDictVal(0))
}

func PyMapping_Items(oPtr unsafe.Pointer) unsafe.Pointer {
	if oPtr == nil {
		pyErrSetTypeError("PyMapping_Items called with NULL")
		return nil
	}
	o := val.ArenaFromStub(oPtr)
	if o.IsDict() {
		items := o.AsDict().Items()
		out := make([]val.Value, len(items))
		for i, it := range items {
			out[i] = val.NewTupleVal(it.Key, it.Value)
		}
		return val.ArenaToStub(val.NewListVal(out...))
	}
	ctx := CurrentContext()
	if ctx != nil {
		var res val.Value
		var rec any
		func() {
			defer func() { rec = recover() }()
			itemsFn := val.GetAttrCtx(ctx, o, val.InternString("items"))
			if ctx.HasException() {
				return
			}
			iv := ctx.Call(itemsFn, nil, nil)
			if ctx.HasException() {
				return
			}
			res = ctx.Call(val.TypeVal(val.ListType), []val.Value{iv}, nil)
		}()
		if rec != nil {
			if ev, ok := rec.(val.Value); ok {
				SetError(ev)
			} else {
				pyErrSetTypeError("PyMapping_Items failed")
			}
			return nil
		}
		if ctx.HasException() {
			return nil
		}
		return val.ArenaToStub(res)
	}
	pyErrSetTypeError("object is not a mapping")
	return nil
}

func PySet_New(iterPtr unsafe.Pointer) unsafe.Pointer {
	if iterPtr == nil {
		return val.ArenaToStub(val.NewSetVal())
	}
	arg := val.ArenaFromStub(iterPtr)
	ctx := CurrentContext()
	var items []val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		switch {
		case arg.IsList():
			items = arg.AsList().Items
		case arg.IsTuple():
			items = arg.AsTuple().Items
		case arg.IsSet():
			items = arg.AsSet().Items()
		default:
			if ctx != nil {
				it := val.NewIterVal(arg)
				for {
					el, more := iterNextVal(ctx, it)
					if ctx.HasException() || !more {
						return
					}
					items = append(items, el)
				}
			}
		}
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetTypeError("object is not iterable")
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		return nil
	}
	return val.ArenaToStub(val.NewSetVal(items...))
}

func PySet_Contains(setPtr, keyPtr unsafe.Pointer) int32 {
	if setPtr == nil || keyPtr == nil {
		pyErrSetTypeError("PySet_Contains called with NULL")
		return -1
	}
	s := val.ArenaFromStub(setPtr)
	if !s.IsSet() {
		pyErrSetTypeError("PySet_Contains expects set or frozenset")
		return -1
	}
	k := val.ArenaFromStub(keyPtr)
	if s.AsSet().Contains(k) {
		return 1
	}
	return 0
}

func PyList_GetSlice(listPtr unsafe.Pointer, low, high int64) unsafe.Pointer {
	if listPtr == nil {
		pyErrSetTypeError("PyList_GetSlice called with NULL")
		return nil
	}
	v := val.ArenaFromStub(listPtr)
	if !v.IsList() {
		pyErrSetTypeError("PyList_GetSlice expects list")
		return nil
	}
	items := v.AsList().Items
	n := int64(len(items))
	if low < 0 {
		low = 0
	} else if low > n {
		low = n
	}
	if high < low {
		high = low
	} else if high > n {
		high = n
	}
	out := make([]val.Value, int(high-low))
	copy(out, items[low:high])
	return val.ArenaToStub(val.NewListVal(out...))
}

func PyIter_Check(oPtr unsafe.Pointer) int32 {
	if oPtr == nil {
		return 0
	}
	o := val.ArenaFromStub(oPtr)
	if t := o.Type(); t != nil {
		if t.Slots.TpIterNext != nil {
			return 1
		}
		if _, _, ok := t.LookupMRO(val.InternString("__next__")); ok {
			return 1
		}
	}
	return 0
}

func PyNumber_Remainder(aPtr, bPtr unsafe.Pointer) unsafe.Pointer {
	return runBinaryOp(aPtr, bPtr, "%")
}

func PyNumber_TrueDivide(aPtr, bPtr unsafe.Pointer) unsafe.Pointer {
	return runBinaryOp(aPtr, bPtr, "/")
}

func PyObject_CallOneArg(funcPtr, argPtr unsafe.Pointer) unsafe.Pointer {
	if funcPtr == nil || argPtr == nil {
		pyErrSetTypeError("PyObject_CallOneArg called with NULL")
		return nil
	}
	ChargeNative(nil)
	defer CheckLimitsContext(nil)
	ctx := CurrentContext()
	fn := val.ArenaFromStub(funcPtr)
	var argsBuf [1]val.Value
	argsBuf[0] = val.ArenaFromStub(argPtr)
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		res = ctx.Call(fn, argsBuf[:], nil)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetString(val.RuntimeErrorType, "CallOneArg failed")
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		return nil
	}
	return val.ArenaToStub(res)
}

func PyObject_VectorcallDict(callablePtr unsafe.Pointer, argsPtr unsafe.Pointer, nargsf uint64, kwargsPtr unsafe.Pointer) unsafe.Pointer {
	if callablePtr == nil {
		pyErrSetTypeError("PyObject_VectorcallDict called with NULL")
		return nil
	}
	ChargeNative(nil)
	defer CheckLimitsContext(nil)
	nargs := int(nargsf &^ pyVectorcallArgumentsOffset)
	var kwDict *val.PyDict
	nkw := 0
	if kwargsPtr != nil {
		kv := val.ArenaFromStub(kwargsPtr)
		if !kv.IsDict() {
			pyErrSetTypeError("kwargs must be a dict")
			return nil
		}
		kwDict = kv.AsDict()
		nkw = kwDict.Len()
	}
	total := nargs + nkw
	var stackArgs [8]val.Value
	var argVals []val.Value
	if total > 0 {
		if total <= len(stackArgs) {
			argVals = stackArgs[:total]
		} else {
			argVals = make([]val.Value, total)
		}
		if argsPtr != nil {
			for i := range nargs {
				ptr := *(*unsafe.Pointer)(unsafe.Add(argsPtr, i*8))
				argVals[i] = val.ArenaFromStub(ptr)
			}
		}
	}
	var stackNames [8]val.Value
	var kwNames []val.Value
	if kwDict != nil && nkw > 0 {
		if nkw <= len(stackNames) {
			kwNames = stackNames[:0]
		} else {
			kwNames = make([]val.Value, 0, nkw)
		}
		idx := nargs
		for _, it := range kwDict.Items() {
			kwNames = append(kwNames, it.Key)
			argVals[idx] = it.Value
			idx++
		}
	}
	ctx := CurrentContext()
	syncErrorFromTstate()
	fn := val.ArenaFromStub(callablePtr)
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		res = ctx.Call(fn, argVals, kwNames)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetString(val.RuntimeErrorType, "VectorcallDict failed")
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		return nil
	}
	return val.ArenaToStub(res)
}

func PyObject_Dir(oPtr unsafe.Pointer) unsafe.Pointer {
	if oPtr == nil {
		return val.ArenaToStub(val.NewListVal())
	}
	o := val.ArenaFromStub(oPtr)
	seen := make(map[string]struct{})
	addDict := func(d *val.PyDict) {
		if d == nil {
			return
		}
		for _, it := range d.Items() {
			if it.Key.IsAnyString() {
				seen[it.Key.AsString()] = struct{}{}
			}
		}
	}
	switch {
	case o.IsModule():
		addDict(o.AsModule().Dict)
	case o.IsType():
		for _, base := range o.AsType().MRO {
			addDict(base.Dict)
		}
	case o.IsInstance():
		if dp := val.NewInstanceDictProxy(o.AsInstance()); dp.IsDict() {
			addDict(dp.AsDict())
		}
		if t := o.Type(); t != nil {
			for _, base := range t.MRO {
				addDict(base.Dict)
			}
		}
	default:
		if t := o.Type(); t != nil {
			for _, base := range t.MRO {
				addDict(base.Dict)
			}
		}
	}
	out := make([]val.Value, 0, len(seen))
	for k := range seen {
		out = append(out, val.NewStringVal(k))
	}
	return val.ArenaToStub(val.NewListVal(out...))
}

func PyObject_GenericSetAttr(oPtr, namePtr, valPtr unsafe.Pointer) int32 {
	return PyObject_SetAttr(oPtr, namePtr, valPtr)
}

// PyObject_GetOptionalAttr implements CPython 3.13+ PyObject_GetOptionalAttr:
// returns 1 and sets *result (new ref) if found; 0 and *result = NULL if missing;
// -1 and *result = NULL on non-AttributeError exception.
func PyObject_GetOptionalAttr(oPtr, namePtr unsafe.Pointer, resultPtr unsafe.Pointer) int32 {
	if resultPtr != nil {
		storeCPtr(resultPtr, nil)
	}
	if oPtr == nil || namePtr == nil {
		pyErrSetTypeError("PyObject_GetOptionalAttr called with NULL")
		return -1
	}
	o := val.ArenaFromStub(oPtr)
	name := val.ArenaFromStub(namePtr)
	if !name.IsAnyString() {
		pyErrSetTypeError("attribute name must be string")
		return -1
	}
	ctx := CurrentContext()
	syncErrorFromTstate()
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		res = val.GetAttrCtx(ctx, o, val.InternString(name.AsString()))
	}()
	tryModuleGetAttr := func() int32 {
		if !o.IsModule() {
			return 0
		}
		getattrFn, ok := o.AsModule().Dict.Get(val.InternString("__getattr__"))
		if !ok || getattrFn.IsNone() {
			return 0
		}
		if ctx != nil && ctx.HasException() {
			ctx.ClearException()
		}
		var mres val.Value
		var mrec any
		func() {
			defer func() { mrec = recover() }()
			mres = ctx.Invoke1(getattrFn, val.InternString(name.AsString()))
		}()
		if mrec != nil {
			if ev, ok := mrec.(val.Value); ok {
				if ev.IsInstance() && val.IsSubclass(ev.Type(), val.AttributeErrorType) {
					return 0
				}
				SetError(ev)
				return -1
			}
			pyErrSetString(val.AttributeErrorType, "attribute error")
			return 0
		}
		if ctx != nil && ctx.HasException() {
			exc := ErrOccurred()
			if exc.IsInstance() && val.IsSubclass(exc.Type(), val.AttributeErrorType) {
				ctx.ClearException()
				return 0
			}
			return -1
		}
		if resultPtr != nil {
			st := val.ArenaToStub(mres)
			syncMethodStub(st, mres)
			storeCPtr(resultPtr, st)
		}
		return 1
	}
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			if ev.IsInstance() && val.IsSubclass(ev.Type(), val.AttributeErrorType) {
				return tryModuleGetAttr()
			}
			SetError(ev)
			return -1
		}
		return tryModuleGetAttr()
	}
	if ctx != nil && ctx.HasException() {
		exc := ErrOccurred()
		if exc.IsInstance() && val.IsSubclass(exc.Type(), val.AttributeErrorType) {
			ctx.ClearException()
			return tryModuleGetAttr()
		}
		return -1
	}
	if resultPtr != nil {
		st := val.ArenaToStub(res)
		syncMethodStub(st, res)
		storeCPtr(resultPtr, st)
	}
	return 1
}

// PyObject_HasAttrWithError returns 1 if attr exists, 0 if missing, -1 on error.
func PyObject_HasAttrWithError(oPtr, namePtr unsafe.Pointer) int32 {
	var out unsafe.Pointer
	rc := PyObject_GetOptionalAttr(oPtr, namePtr, unsafe.Pointer(&out))
	if rc == 1 && out != nil {
		_Py_DecRef(out)
	}
	return rc
}

func PyObject_LengthHint(oPtr unsafe.Pointer, defaultVal int64) int64 {
	if oPtr == nil {
		return defaultVal
	}
	o := val.ArenaFromStub(oPtr)
	switch {
	case o.IsList():
		return int64(len(o.AsList().Items))
	case o.IsTuple():
		return int64(len(o.AsTuple().Items))
	case o.IsDict():
		return int64(o.AsDict().Len())
	case o.IsSet():
		return int64(o.AsSet().Len())
	case o.IsAnyString():
		return int64(len([]rune(o.AsString())))
	case o.IsBytes():
		return int64(len(o.AsBytes().Data))
	}
	ctx := CurrentContext()
	if ctx != nil {
		if fn, ok := getAttrNoErr(ctx, o, "__length_hint__"); ok {
			var res val.Value
			var rec any
			func() {
				defer func() { rec = recover() }()
				res = ctx.Call(fn, nil, nil)
			}()
			if rec == nil && !ctx.HasException() && res.IsInt64() && res.AsInt64() >= 0 {
				return res.AsInt64()
			}
			if ctx.HasException() {
				ctx.ClearException()
			}
		}
	}
	return defaultVal
}

// PyUnstable_Object_IsUniqueReferencedTemporary returns 0 because the runtime
// cannot prove that an object is a unique top-frame temporary.
func PyUnstable_Object_IsUniqueReferencedTemporary(op unsafe.Pointer) int32 {
	_ = op
	return 0
}

func PyObject_Init(opPtr, tpPtr unsafe.Pointer) unsafe.Pointer {
	if opPtr == nil {
		return nil
	}
	*(*int64)(opPtr) = 1
	if tpPtr != nil {
		storeCPtr(unsafe.Add(opPtr, 8), tpPtr)
	}
	var tp *val.PyType
	if tpPtr != nil {
		tp = val.ArenaTypeFromShadow(tpPtr)
		if tp == nil {
			if v := val.ArenaFromStub(tpPtr); v.IsType() {
				tp = v.AsType()
			}
		}
	}
	if tp != nil {
		val.RegisterExternalStub(opPtr, tp)
	}
	return opPtr
}

func PyType_GenericAlloc(tpPtr unsafe.Pointer, nitems int64) unsafe.Pointer {
	return goTpAlloc(tpPtr, nitems)
}

func Py_GetConstant(constantID uint32) unsafe.Pointer {
	p := Py_GetConstantBorrowed(constantID)
	if p != nil {
		_Py_IncRef(p)
	}
	return p
}

func PyObject_HasAttr(oPtr, namePtr unsafe.Pointer) int32 {
	rc := PyObject_HasAttrWithError(oPtr, namePtr)
	if rc < 0 {
		PyErr_Clear()
		return 0
	}
	return rc
}

func PyType_GetDict(tpPtr unsafe.Pointer) unsafe.Pointer {
	if tpPtr == nil {
		pyErrSetTypeError("PyType_GetDict called with NULL")
		return nil
	}
	gt := val.ArenaTypeFromShadow(tpPtr)
	if gt == nil {
		v := val.ArenaFromStub(tpPtr)
		if v.IsType() {
			gt = v.AsType()
		}
	}
	if gt == nil || gt.Dict == nil {
		pyErrSetTypeError("PyType_GetDict expects a type object")
		return nil
	}
	return val.ArenaToStub(val.ObjectVal(&gt.Dict.Header))
}

func Py_HashBuffer(ptr unsafe.Pointer, length int64) int64 {
	if length <= 0 || ptr == nil {
		return 0
	}
	data := unsafe.Slice((*byte)(ptr), int(length))
	var h uint64 = 14695981039346656037
	for _, b := range data {
		h ^= uint64(b)
		h *= 1099511628211
	}
	res := int64(h)
	if res == -1 {
		return -2
	}
	return res
}

var (
	pyImportModulesFallback = val.NewDictVal(16)
	pyModuleNameCache       = map[uintptr][]byte{}
)

func PyImport_GetModuleDict() unsafe.Pointer {
	sysStub := PyImport_ImportModule(unsafe.Pointer(&sysCStr[0]))
	if sysStub != nil {
		modsStub := PyObject_GetAttrString(sysStub, unsafe.Pointer(&modulesCStr[0]))
		_Py_DecRef(sysStub)
		if modsStub != nil {
			v := val.ArenaFromStub(modsStub)
			_Py_DecRef(modsStub)
			if v.IsDict() {
				return val.ArenaBorrowStub(v)
			}
		}
	}
	PyErr_Clear()
	return val.ArenaBorrowStub(pyImportModulesFallback)
}

var (
	sysCStr     = []byte{'s', 'y', 's', 0}
	modulesCStr = []byte{'m', 'o', 'd', 'u', 'l', 'e', 's', 0}
)

func PyImport_GetModule(namePtr unsafe.Pointer) unsafe.Pointer {
	if namePtr == nil {
		return nil
	}
	mods := PyImport_GetModuleDict()
	if mods == nil {
		return nil
	}
	got := PyDict_GetItem(mods, namePtr)
	if got == nil {
		return nil
	}
	return val.ArenaToStub(val.ArenaFromStub(got))
}

func PyImport_AddModuleRef(namePtr unsafe.Pointer) unsafe.Pointer {
	if namePtr == nil {
		pyErrSetTypeError("PyImport_AddModuleRef called with NULL")
		return nil
	}
	nameObj := PyUnicode_FromString(namePtr)
	if nameObj == nil {
		return nil
	}
	defer _Py_DecRef(nameObj)
	if existing := PyImport_GetModule(nameObj); existing != nil {
		return existing
	}
	if GoString(namePtr) == "builtins" {
		if bmod := PyImport_Import(nameObj); bmod != nil {
			if mods := PyImport_GetModuleDict(); mods != nil {
				PyDict_SetItem(mods, nameObj, bmod)
			}
			return bmod
		}
		PyErr_Clear()
	}
	mod := PyModule_NewObject(nameObj)
	if mod == nil {
		return nil
	}
	mods := PyImport_GetModuleDict()
	if mods != nil {
		PyDict_SetItem(mods, nameObj, mod)
	}
	return mod
}

func PyImport_ImportModuleLevelObject(namePtr, globalsPtr, localsPtr, fromlistPtr unsafe.Pointer, level int32) unsafe.Pointer {
	_ = localsPtr
	if namePtr == nil {
		pyErrSetTypeError("PyImport_ImportModuleLevelObject called with NULL")
		return nil
	}
	if level < 0 {
		pyErrSetValueError("level must be >= 0")
		return nil
	}
	nv := val.ArenaFromStub(namePtr)
	if !nv.IsAnyString() {
		pyErrSetTypeError("module name must be a string")
		return nil
	}
	nameStr := nv.AsString()
	fullName := nameStr
	if level > 0 {
		var pkg string
		if globalsPtr != nil {
			gv := val.ArenaFromStub(globalsPtr)
			if gv.IsDict() {
				if pv, ok := gv.AsDict().Get(val.InternString("__package__")); ok && pv.IsAnyString() && pv.AsString() != "" {
					pkg = pv.AsString()
				} else if nm, ok := gv.AsDict().Get(val.InternString("__name__")); ok && nm.IsAnyString() {
					n := nm.AsString()
					if idx := strings.LastIndexByte(n, '.'); idx >= 0 {
						pkg = n[:idx]
					} else if n != "" {
						// Fallback for multi-phase Cython modules whose PyModuleDef.m_name
						// is a short leaf name (e.g. "parser") while sys.modules holds the
						// full dotted name ("httptools.parser.parser").
						modsPtr := PyImport_GetModuleDict()
						if modsPtr != nil {
							mv := val.ArenaFromStub(modsPtr)
							if mv.IsDict() {
								suffix := "." + n
								for _, it := range mv.AsDict().Items() {
									if it.Key.IsAnyString() && strings.HasSuffix(it.Key.AsString(), suffix) {
										k := it.Key.AsString()
										if it.Value.IsModule() {
											if _, isPkg := it.Value.AsModule().Dict.Get(val.InternString("__path__")); isPkg {
												pkg = k
												break
											}
										}
										pkg = k[:strings.LastIndexByte(k, '.')]
										break
									}
								}
							}
						}
					}
				}
			}
		}
		if pkg == "" {
			pyErrSetString(val.ImportErrorType, "attempted relative import with no known parent package")
			return nil
		}
		parts := strings.Split(pkg, ".")
		if int(level)-1 > len(parts) {
			pyErrSetString(val.ImportErrorType, "attempted relative import beyond top-level package")
			return nil
		}
		base := strings.Join(parts[:len(parts)-(int(level)-1)], ".")
		if nameStr != "" {
			fullName = base + "." + nameStr
		} else {
			fullName = base
		}
	}
	fullStub := val.ArenaToStub(val.NewStringVal(fullName))
	defer _Py_DecRef(fullStub)
	leafMod := PyImport_Import(fullStub)
	if leafMod == nil {
		return nil
	}

	var fromItems []val.Value
	if fromlistPtr != nil {
		fv := val.ArenaFromStub(fromlistPtr)
		if !fv.IsNone() {
			switch {
			case fv.IsTuple():
				fromItems = fv.AsTuple().Items
			case fv.IsList():
				fromItems = fv.AsList().Items
			}
		}
	}
	if len(fromItems) > 0 {
		mv := val.ArenaFromStub(leafMod)
		var modDict *val.PyDict
		isPkg := false
		if mv.IsModule() {
			modDict = mv.AsModule().Dict
			_, isPkg = modDict.Get(val.InternString("__path__"))
		}
		if isPkg {
			for _, item := range fromItems {
				if !item.IsAnyString() {
					continue
				}
				attr := item.AsString()
				if attr == "" || attr == "*" {
					continue
				}
				if modDict != nil {
					if _, ok := modDict.Get(val.InternString(attr)); ok {
						continue
					}
				}
				subName := fullName + "." + attr
				subStub := val.ArenaToStub(val.NewStringVal(subName))
				subMod := PyImport_Import(subStub)
				_Py_DecRef(subStub)
				if subMod != nil {
					if modDict != nil {
						modDict.Set(val.InternString(attr), val.ArenaFromStub(subMod))
					}
					_Py_DecRef(subMod)
				} else {
					PyErr_Clear()
				}
			}
		}
		return leafMod
	}

	if level == 0 {
		if dot := strings.IndexByte(fullName, '.'); dot >= 0 {
			topName := fullName[:dot]
			topStub := val.ArenaToStub(val.NewStringVal(topName))
			defer _Py_DecRef(topStub)
			topMod := PyImport_Import(topStub)
			if topMod != nil {
				_Py_DecRef(leafMod)
				return topMod
			}
			PyErr_Clear()
		}
	}
	return leafMod
}

func syncMethodStub(stub unsafe.Pointer, v val.Value) {
	if stub == nil || v.Kind() != val.KindBoundMethod {
		return
	}
	bm := v.AsBoundMethod()
	if bm == nil {
		return
	}
	if val.BoundMethodType.Basicsize < 48 {
		val.BoundMethodType.Basicsize = 48
	}
	// Only write im_func/im_self when the stub has a custom payload (prefix
	// holds the handle, leaving offsets +16 and +24 free for PyMethodObject).
	if *(*unsafe.Pointer)(unsafe.Add(stub, 16)) == nil && !bm.Func.IsNone() {
		storeCPtr(unsafe.Add(stub, 16), val.ArenaToStub(bm.Func))
	}
	if *(*unsafe.Pointer)(unsafe.Add(stub, 24)) == nil && !bm.Self.IsNone() {
		storeCPtr(unsafe.Add(stub, 24), val.ArenaToStub(bm.Self))
	}
}

func PyMethod_New(funcPtr, selfPtr unsafe.Pointer) unsafe.Pointer {
	if funcPtr == nil || selfPtr == nil {
		pyErrSetTypeError("PyMethod_New called with NULL")
		return nil
	}
	if val.BoundMethodType.Basicsize < 48 {
		val.BoundMethodType.Basicsize = 48
	}
	fn := val.ArenaFromStub(funcPtr)
	self := val.ArenaFromStub(selfPtr)
	stub := val.ArenaToStub(val.NewBoundMethodVal(self, fn))
	// Populate CPython PyMethodObject fields (im_func @ +16, im_self @ +24)
	// so inline PyMethod_GET_FUNCTION / PyMethod_GET_SELF read valid pointers.
	storeCPtr(unsafe.Add(stub, 16), funcPtr)
	storeCPtr(unsafe.Add(stub, 24), selfPtr)
	return stub
}

func PyModule_GetName(modPtr unsafe.Pointer) unsafe.Pointer {
	if modPtr == nil {
		pyErrSetTypeError("PyModule_GetName called with NULL")
		return nil
	}
	nameObj := PyModule_GetNameObject(modPtr)
	if nameObj == nil {
		return nil
	}
	defer _Py_DecRef(nameObj)
	v := val.ArenaFromStub(nameObj)
	if !v.IsAnyString() {
		return nil
	}
	s := v.AsString()
	b := append([]byte(s), 0)
	pyModuleNameCache[cPtrAddr(modPtr)] = b
	shimTypeNamePinner.Pin(&b[0])
	return unsafe.Pointer(&b[0])
}

func PyModule_NewObject(namePtr unsafe.Pointer) unsafe.Pointer {
	if namePtr == nil {
		pyErrSetTypeError("PyModule_NewObject called with NULL")
		return nil
	}
	v := val.ArenaFromStub(namePtr)
	if !v.IsAnyString() {
		pyErrSetTypeError("PyModule_NewObject argument must be str")
		return nil
	}
	return val.ArenaToStub(val.NewModuleVal(v.AsString(), ""))
}

func PyNumber_InPlaceAdd(aPtr, bPtr unsafe.Pointer) unsafe.Pointer {
	if aPtr == nil || bPtr == nil {
		pyErrSetTypeError("PyNumber_InPlaceAdd called with NULL")
		return nil
	}
	return runBinaryOp(aPtr, bPtr, "iadd")
}

func PyObject_ClearManagedDict(objPtr unsafe.Pointer) {
	if objPtr == nil {
		return
	}
	dStub := PyObject_GenericGetDict(objPtr, nil)
	if dStub == nil {
		PyErr_Clear()
		return
	}
	defer _Py_DecRef(dStub)
	dv := val.ArenaFromStub(dStub)
	if dv.IsDict() {
		dv.AsDict().Clear()
	}
}

func PyObject_VisitManagedDict(_ unsafe.Pointer, _ unsafe.Pointer, _ unsafe.Pointer) int32 {
	return 0
}

func PyObject_GetDictPtr(objPtr unsafe.Pointer) unsafe.Pointer {
	if objPtr == nil {
		return nil
	}
	tp := *(*unsafe.Pointer)(unsafe.Add(objPtr, 8))
	if tp == nil {
		return nil
	}
	const tpDictOffset = 288 // offsetof(PyTypeObject, tp_dictoffset) on CPython 3.15
	dictOff := *(*int64)(unsafe.Add(tp, tpDictOffset))
	if dictOff > 0 {
		return unsafe.Add(objPtr, int(dictOff))
	}
	return nil
}

func PyType_FromMetaclass(metaclassPtr, modulePtr, specPtr, basesPtr unsafe.Pointer) unsafe.Pointer {
	var res unsafe.Pointer
	switch {
	case basesPtr != nil:
		res = PyType_FromSpecWithBases(specPtr, basesPtr)
	case modulePtr != nil:
		res = PyType_FromModuleAndSpec(modulePtr, specPtr, nil)
	default:
		res = PyType_FromSpec(specPtr)
	}
	if res == nil {
		return nil
	}
	if metaclassPtr != nil {
		storeCPtr(unsafe.Add(res, 8), metaclassPtr)
	} else if *(*unsafe.Pointer)(unsafe.Add(res, 8)) == nil {
		if mt := val.ArenaShadowType(val.TypeType); mt != nil {
			storeCPtr(unsafe.Add(res, 8), mt)
		}
	}
	t := val.ArenaTypeFromShadow(res)
	if t == nil {
		if v := val.ArenaFromStub(res); v.IsType() {
			t = v.AsType()
		}
	}
	if t != nil && metaclassPtr != nil {
		if mt := val.ArenaTypeFromShadow(metaclassPtr); mt != nil {
			t.Header.Type = mt
		} else if mv := val.ArenaFromStub(metaclassPtr); mv.IsType() {
			t.Header.Type = mv.AsType()
		}
	}
	if t != nil && modulePtr != nil {
		recordTypeModule(t, modulePtr)
	}
	if t != nil {
		// When both basesPtr and modulePtr were supplied, PyType_FromSpecWithBases
		// did not register the type on modulePtr's dict; do so now.
		if basesPtr != nil && modulePtr != nil {
			mv := val.ArenaFromStub(modulePtr)
			if mv.IsModule() {
				short := t.Name
				for i := len(short) - 1; i >= 0; i-- {
					if short[i] == '.' {
						short = short[i+1:]
						break
					}
				}
				mv.AsModule().Dict.Set(val.InternString(short), val.TypeVal(t))
			}
		}
		if *(*int64)(unsafe.Add(res, 32)) == 0 && t.Basicsize > 0 {
			*(*int64)(unsafe.Add(res, 32)) = int64(t.Basicsize)
		}
		if *(*int64)(unsafe.Add(res, 40)) == 0 && t.Itemsize > 0 {
			*(*int64)(unsafe.Add(res, 40)) = int64(t.Itemsize)
		}
		populateTypeMetaFields(t, res)
	}
	return res
}

// MirrorTypeLookupHook allows the CVM bridge to supply borrowed-ref lookups
// for CVM-defined attributes (including dunders and dynamically added class
// attributes) on mirrored subclass types during PyType_Lookup.
var MirrorTypeLookupHook func(tp *val.PyType, name val.Value) (val.Value, bool)

func PyType_Lookup(tpPtr, namePtr unsafe.Pointer) unsafe.Pointer {
	if tpPtr == nil || namePtr == nil {
		return nil
	}
	tp := val.ArenaTypeFromShadow(tpPtr)
	if tp == nil {
		v := val.ArenaFromStub(tpPtr)
		if v.IsType() {
			tp = v.AsType()
		}
	}
	if tp == nil {
		return nil
	}
	name := val.ArenaFromStub(namePtr)
	if !name.IsAnyString() {
		return nil
	}
	nameVal := val.InternString(name.AsString())
	if MirrorTypeLookupHook != nil {
		mro := tp.MRO
		if len(mro) == 0 {
			mro = []*val.PyType{tp}
		}
		for _, base := range mro {
			if base == nil {
				continue
			}
			if got, ok := MirrorTypeLookupHook(base, nameVal); ok {
				return val.ArenaBorrowStub(got)
			}
			if base.Dict != nil {
				if got, ok := base.Dict.Get(nameVal); ok {
					return val.ArenaBorrowStub(got)
				}
			}
		}
		return nil
	}
	if got, _, ok := tp.LookupMRO(nameVal); ok {
		return val.ArenaBorrowStub(got)
	}
	return nil
}

func PyObject_Format(objPtr, specPtr unsafe.Pointer) unsafe.Pointer {
	if objPtr == nil {
		pyErrSetTypeError("PyObject_Format called with NULL")
		return nil
	}
	spec := ""
	if specPtr != nil {
		sv := val.ArenaFromStub(specPtr)
		if !sv.IsAnyString() {
			pyErrSetTypeError("format() argument 2 must be str")
			return nil
		}
		spec = sv.AsString()
	}
	if spec == "" {
		return PyObject_Str(objPtr)
	}
	ctx := CurrentContext()
	obj := val.ArenaFromStub(objPtr)
	if fn, _, ok := obj.Type().LookupMRO(val.InternString("__format__")); ok {
		var res val.Value
		var rec any
		func() {
			defer func() { rec = recover() }()
			res = ctx.Call(fn, []val.Value{obj, val.NewStringVal(spec)}, nil)
		}()
		if rec != nil {
			if ev, ok := rec.(val.Value); ok {
				SetError(ev)
			} else {
				pyErrSetTypeError("__format__ failed")
			}
			return nil
		}
		if ctx != nil && ctx.HasException() {
			return nil
		}
		return val.ArenaToStub(res)
	}
	return PyObject_Str(objPtr)
}

func PyUnicode_Format(fmtPtr, argsPtr unsafe.Pointer) unsafe.Pointer {
	if fmtPtr == nil || argsPtr == nil {
		pyErrSetTypeError("PyUnicode_Format called with NULL")
		return nil
	}
	return runBinaryOp(fmtPtr, argsPtr, "%")
}
