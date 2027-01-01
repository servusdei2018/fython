package capi

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

// Slot IDs from CPython slots_generated.h (3.15).
const (
	slot_mp_subscript               = 5
	slot_nb_absolute                = 6
	slot_nb_add                     = 7
	slot_nb_and                     = 8
	slot_nb_bool                    = 9
	slot_nb_divmod                  = 10
	slot_nb_float                   = 11
	slot_nb_floor_divide            = 12
	slot_nb_index                   = 13
	slot_nb_inplace_add             = 14
	slot_nb_inplace_and             = 15
	slot_nb_inplace_floor_divide    = 16
	slot_nb_inplace_lshift          = 17
	slot_nb_inplace_multiply        = 18
	slot_nb_inplace_or              = 19
	slot_nb_inplace_power           = 20
	slot_nb_inplace_remainder       = 21
	slot_nb_inplace_rshift          = 22
	slot_nb_inplace_subtract        = 23
	slot_nb_inplace_true_divide     = 24
	slot_nb_inplace_xor             = 25
	slot_nb_int                     = 26
	slot_nb_invert                  = 27
	slot_nb_lshift                  = 28
	slot_nb_multiply                = 29
	slot_nb_negative                = 30
	slot_nb_or                      = 31
	slot_nb_positive                = 32
	slot_nb_power                   = 33
	slot_nb_remainder               = 34
	slot_nb_rshift                  = 35
	slot_nb_subtract                = 36
	slot_nb_true_divide             = 37
	slot_nb_xor                     = 38
	slot_sq_ass_item                = 39
	slot_sq_concat                  = 40
	slot_sq_contains                = 41
	slot_sq_inplace_concat          = 42
	slot_sq_inplace_repeat          = 43
	slot_sq_item                    = 44
	slot_sq_length                  = 45
	slot_sq_repeat                  = 46
	slot_tp_alloc                   = 47
	slot_tp_base                    = 48
	slot_tp_bases                   = 49
	slot_tp_call                    = 50
	slot_tp_clear                   = 51
	slot_tp_dealloc                 = 52
	slot_tp_del                     = 53
	slot_tp_descr_get               = 54
	slot_tp_descr_set               = 55
	slot_tp_doc                     = 56
	slot_tp_getattr                 = 57
	slot_tp_getattro                = 58
	slot_tp_hash                    = 59
	slot_tp_init                    = 60
	slot_tp_iter                    = 62
	slot_tp_iternext                = 63
	slot_tp_methods                 = 64
	slot_tp_new                     = 65
	slot_tp_repr                    = 66
	slot_tp_richcompare             = 67
	slot_tp_setattr                 = 68
	slot_tp_setattro                = 69
	slot_tp_str                     = 70
	slot_tp_members                 = 72
	slot_tp_getset                  = 73
	slot_tp_free                    = 74
	slot_nb_matrix_multiply         = 75
	slot_nb_inplace_matrix_multiply = 76
	slot_bf_getbuffer               = 88
	slot_bf_releasebuffer           = 89
	slot_mp_ass_subscript           = 90
	slot_mp_length                  = 91
	slot_slot_subslots              = 92
	slot_tp_slots                   = 93
	slot_tp_name                    = 95
	slot_tp_basicsize               = 96
	slot_tp_extra_basicsize         = 97
	slot_tp_itemsize                = 98
	slot_tp_flags                   = 99
	slot_mod_multiple_interpreters  = 86
	slot_mod_gil                    = 87
	slot_mod_state_size             = 102
)

// PEP 820 / CPython 3.15 PySlot flags (slots.h).
const (
	pySlotFlagOptional uint16 = 0x0001
	pySlotFlagStatic   uint16 = 0x0002
	pySlotFlagIntptr   uint16 = 0x0004
)

// typeSlotEntry describes one PEP 820 slot.
//
// pfunc holds a real pointer. Integer slots carry an integer instead, and that
// integer is kept in ival: storing a small integer in a pointer field would
// make the garbage collector reject the frame.
type typeSlotEntry = struct {
	id    int32
	pfunc unsafe.Pointer
	ival  uintptr
}

// slotIsInteger reports whether a PEP 820 slot id carries an integer in its
// data word rather than a pointer. CPython's _PySlot_get_dtype classifies
// these as SIZE/UINT64. The sl_flags PySlot_INTPTR bit marks data slots
// generally (including pointer slots such as tp_name and tp_slots), so it
// cannot be used to distinguish integers from pointers.
func slotIsInteger(id int32) bool {
	switch id {
	case slot_tp_basicsize, slot_tp_itemsize, slot_tp_extra_basicsize, slot_tp_flags,
		slot_mod_multiple_interpreters, slot_mod_gil, slot_mod_state_size:
		return true
	}
	return false
}

// readPySlots reads a PEP 820 PySlot array ({uint16 sl_id, uint16 sl_flags,
// uint32 sl_reserved, void *sl_ptr}), terminating on sl_id == 0 and recursing
// into Py_slot_subslots (92, allowing NULL sl_ptr) and Py_tp_slots (93).
func readPySlots(p unsafe.Pointer) []typeSlotEntry {
	var out []typeSlotEntry
	appendPySlots(p, 0, &out)
	return out
}

func appendPySlots(p unsafe.Pointer, depth int, out *[]typeSlotEntry) {
	if p == nil || depth > 8 {
		return
	}
	for i := range 512 {
		addr := unsafe.Add(p, i*16)
		id := *(*uint16)(addr)
		if id == 0 {
			return
		}
		flags := *(*uint16)(unsafe.Add(addr, 2))
		id32 := int32(id)
		// Read the raw slot word as an integer first. Only convert it to a
		// pointer for slots that carry a pointer; integer slots must never
		// pass through an unsafe.Pointer local or field, or the collector
		// would reject the frame.
		raw := *(*uintptr)(unsafe.Add(addr, 8))
		if slotIsInteger(id32) {
			*out = append(*out, typeSlotEntry{id: id32, ival: raw})
			continue
		}
		pfunc := cAddrPtr(raw)
		switch id32 {
		case slot_slot_subslots, slot_tp_slots:
			// Py_slot_subslots allows NULL sl_ptr (no-op); recurse otherwise.
			if pfunc != nil {
				appendPySlots(pfunc, depth+1, out)
			}
		default:
			_ = flags & (pySlotFlagOptional | pySlotFlagStatic)
			*out = append(*out, typeSlotEntry{id: id32, pfunc: pfunc})
		}
	}
}

// PyType_Spec layout: name@0, basicsize int32 @8, itemsize int32 @12, flags u32 @16, slots@24.
func readTypeSpec(spec unsafe.Pointer) (name string, basicsize, itemsize int, flags uint32, slotsPtr unsafe.Pointer) {
	if spec == nil {
		return
	}
	namePtr := *(*unsafe.Pointer)(spec)
	if namePtr != nil {
		name = GoString(namePtr)
	}
	basicsize = int(*(*int32)(unsafe.Add(spec, 8)))
	itemsize = int(*(*int32)(unsafe.Add(spec, 12)))
	flags = *(*uint32)(unsafe.Add(spec, 16))
	slotsPtr = *(*unsafe.Pointer)(unsafe.Add(spec, 24))
	return
}

func readSlotArray(p unsafe.Pointer) []typeSlotEntry {
	var out []typeSlotEntry
	for i := range 256 {
		addr := unsafe.Add(p, i*16)
		id := *(*int32)(addr)
		if id == 0 {
			break
		}
		// Read the raw slot word as an integer first. Only convert it to a
		// pointer for slots that carry a pointer; integer slots must never
		// pass through an unsafe.Pointer local or field, or the collector
		// would reject the frame.
		raw := *(*uintptr)(unsafe.Add(addr, 8))
		if slotIsInteger(id) {
			out = append(out, typeSlotEntry{id: id, ival: raw})
			continue
		}
		out = append(out, typeSlotEntry{id: id, pfunc: cAddrPtr(raw)})
	}
	return out
}

// init registers the GC finalizer and shadow type initialization hooks.
func init() {
	val.ShadowTypeInitHook = populateShadowTypeCallbacks
	val.ShadowTypeSlotsHook = populateShadowTypeSlotsOnly
	val.CDeallocHook = func(v val.Value) {
		if v.HeaderPtr() == nil || v.Kind() != val.KindNative {
			return
		}
		ci := v.AsCInstance()
		if ci == nil || ci.DeallocCalled {
			return
		}
		ci.DeallocCalled = true
		t := v.Type()
		if t == nil || t.Native == nil || t.Native.CDealloc == nil {
			return
		}
		func() {
			defer func() { _ = recover() }()
			stub := val.ArenaBorrowStub(v)
			// Acquire GIL for C callback.
			rel := AcquireGIL(nil)
			defer rel()
			cCallPtr1Void(t.Native.CDealloc, stub)
		}()
	}
}

// --- generic C-call helpers (GIL + exception handling) ---

func callCBinary(ctx *val.ExecContext, cptr unsafe.Pointer, a, b val.Value) val.Value {
	rel := AcquireGIL(ctx)
	defer rel()
	// direct Cgo call helper (or nocgo fallback)
	aStub := val.ArenaToStub(a)
	bStub := val.ArenaToStub(b)
	defer _Py_DecRef(aStub)
	defer _Py_DecRef(bStub)
	var result unsafe.Pointer
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		result = cCallPtr2(cptr, aStub, bStub)
	}()
	if recovered != nil {
		if ev, ok := recovered.(val.Value); ok {
			SetError(ev)
		}
		return val.NoneVal()
	}
	if result == nil {
		pullErrorFromTstate(ctx)
		if CurrentContext() != nil && CurrentContext().HasException() {
			return val.NoneVal()
		}
		if b.Type() != nil && b.Type().Name != "" {
			// Returning NotImplemented is correct for binaryfunc fallback (e.g. __add__).
			return val.NotImplementedVal()
		}
		return val.NotImplementedVal()
	}
	syncErrorFromTstate()
	return finishCResult(result, nil)
}

func callCUnary(ctx *val.ExecContext, cptr unsafe.Pointer, a val.Value) val.Value {
	rel := AcquireGIL(ctx)
	defer rel()
	// direct Cgo call helper (or nocgo fallback)
	aStub := val.ArenaToStub(a)
	defer _Py_DecRef(aStub)
	var result unsafe.Pointer
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		result = cCallPtr1(cptr, aStub)
	}()
	if recovered != nil {
		if ev, ok := recovered.(val.Value); ok {
			SetError(ev)
		}
		return val.NoneVal()
	}
	if result == nil {
		pullErrorFromTstate(ctx)
		if CurrentContext() != nil && CurrentContext().HasException() {
			return val.NoneVal()
		}
		return val.NoneVal()
	}
	syncErrorFromTstate()
	return finishCResult(result, nil)
}

func callCUnaryNewRef(ctx *val.ExecContext, cptr unsafe.Pointer, a val.Value) val.Value {
	rel := AcquireGIL(ctx)
	defer rel()
	aStub := val.ArenaToStub(a)
	defer _Py_DecRef(aStub)
	var result unsafe.Pointer
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		result = cCallPtr1(cptr, aStub)
	}()
	if recovered != nil {
		if ev, ok := recovered.(val.Value); ok {
			SetError(ev)
		}
		return val.NoneVal()
	}
	if result == nil {
		pullErrorFromTstate(ctx)
		return val.NoneVal()
	}
	syncErrorFromTstate()
	v := val.ArenaFromStub(result)
	if v.Kind() != val.KindNative && val.ArenaTypeFromShadow(result) == nil {
		_Py_DecRef(result)
	}
	return v
}

func callCBinaryForOp(ctx *val.ExecContext, cptr unsafe.Pointer, a, b val.Value, op int) val.Value {
	rel := AcquireGIL(ctx)
	defer rel()
	// direct Cgo call helper (or nocgo fallback)
	aStub := val.ArenaToStub(a)
	bStub := val.ArenaToStub(b)
	defer _Py_DecRef(aStub)
	defer _Py_DecRef(bStub)
	var result unsafe.Pointer
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		result = cCallPtr2I32RetPtr(cptr, aStub, bStub, int32(op))
	}()
	if recovered != nil {
		return val.NoneVal()
	}
	if result == nil {
		pullErrorFromTstate(ctx)
		if CurrentContext() != nil && CurrentContext().HasException() {
			return val.NoneVal()
		}
		return val.NotImplementedVal()
	}
	syncErrorFromTstate()
	return finishCResult(result, nil)
}

// WrapPyCMethod creates a builtin function for a type method (binds self as args[0]).
func WrapPyCMethod(cfn unsafe.Pointer, flags int32, selfVal val.Value, namePtr unsafe.Pointer) val.Value {
	return wrapPyCMethodInternal(cfn, flags, namePtr)
}

func wrapPyCMethodInternal(cfn unsafe.Pointer, flags int32, namePtr unsafe.Pointer) val.Value {
	name := "cmeth"
	if namePtr != nil {
		name = GoString(namePtr)
	}
	cAddr := cfn

	wrapper := func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		var selfVal val.Value
		var callArgs []val.Value
		var selfStub unsafe.Pointer
		if flags&METH_STATIC != 0 {
			callArgs = args
		} else {
			if len(args) == 0 {
				if ctx != nil && ctx.HasException() {
					return val.NoneVal()
				}
				return val.NoneVal()
			}
			selfVal = args[0]
			callArgs = args[1:]
			selfStub = val.ArenaBorrowStub(selfVal)
		}
		rel := AcquireGIL(ctx)
		defer rel()
		var resultStub unsafe.Pointer
		var tempStubs []uintptr
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			if cAddr == nil {
				return
			}
			switch {
			case flags&METH_FASTCALL != 0 && flags&METH_KEYWORDS != 0:
				resultStub, tempStubs = invokeFastCallKeywordsPtr(cAddr, selfStub, callArgs, kwnames)
			case flags&METH_FASTCALL != 0:
				resultStub = invokeFastCallPtr(cAddr, selfStub, callArgs)
			case flags&METH_KEYWORDS != 0:
				resultStub, tempStubs = invokeVarargsKeywordsPtr(cAddr, selfStub, callArgs, kwnames)
			case flags&METH_NOARGS != 0:
				resultStub = cCallPtr2(cAddr, selfStub, val.ArenaBorrowStub(val.NoneVal()))
			case flags&METH_O != 0:
				if len(callArgs) != 1 {
					CurrentContext().Raise(val.NewTypeError("expected exactly 1 argument"))
					return
				}
				resultStub = cCallPtr2(cAddr, selfStub, val.ArenaBorrowStub(callArgs[0]))
			default:
				resultStub, tempStubs = invokeVarargsPtr(cAddr, selfStub, callArgs)
			}
		}()
		if recovered != nil {
			releaseTempStubs(tempStubs)
			if ev, ok := recovered.(val.Value); ok {
				SetError(ev)
			} else {
				pyErrSetString(val.RuntimeErrorType, "C method raised")
			}
			return val.NoneVal()
		}
		if resultStub == nil {
			releaseTempStubs(tempStubs)
			if CurrentContext() != nil && CurrentContext().HasException() {
				return val.NoneVal()
			}
			pyErrSetString(val.RuntimeErrorType, "C method returned NULL")
			return val.NoneVal()
		}
		syncErrorFromTstate()
		return finishCResult(resultStub, tempStubs)
	}
	return val.NewBuiltinFuncVal(name, wrapper)
}

// member type sizes (LP64).
const (
	memberT_SHORT          = 0
	memberT_INT            = 1
	memberT_LONG           = 2
	memberT_FLOAT          = 3
	memberT_DOUBLE         = 4
	memberT_STRING         = 5
	memberT_OBJECT         = 6
	memberT_OBJECT_EX      = 16
	memberT_LONGLONG       = 17
	memberT_ULONGLONG      = 18
	memberT_PYSSIZET       = 19
	memberT_CHAR           = 7
	memberT_BYTE           = 8
	memberT_UBYTE          = 9
	memberT_USHORT         = 10
	memberT_UINT           = 11
	memberT_ULONG          = 12
	memberT_STRING_INPLACE = 13
	memberT_BOOL           = 14
)

func memberBase(self val.Value) unsafe.Pointer {
	if self.IsType() {
		return val.ArenaShadowType(self.AsType())
	}
	ci := self.AsCInstance()
	if ci == nil || ci.ArenaPtr == 0 {
		// Lazy alloc (should not happen via tp_new, but safe).
		_ = val.AllocCInstanceStub(self)
		ci = self.AsCInstance()
	}
	return cAddrPtr(ci.ArenaPtr)
}

func makeMemberProperty(typ int, offset int64, flags int32, doc string) val.Value {
	getter := func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			panic("TypeError: member descriptor missing self")
		}
		self := args[0]
		base := memberBase(self)
		addr := unsafe.Add(base, offset)
		switch typ {
		case memberT_BOOL:
			return val.BoolVal(*(*byte)(addr) != 0)
		case memberT_BYTE:
			return val.Int64Val(int64(int8(*(*byte)(addr))))
		case memberT_UBYTE:
			return val.Int64Val(int64(*(*byte)(addr)))
		case memberT_CHAR:
			return val.NewStringVal(string(rune(*(*byte)(addr))))
		case memberT_SHORT:
			return val.Int64Val(int64(*(*int16)(addr)))
		case memberT_USHORT:
			return val.Int64Val(int64(*(*uint16)(addr)))
		case memberT_INT:
			return val.Int64Val(int64(*(*int32)(addr)))
		case memberT_UINT:
			return val.Int64Val(int64(*(*uint32)(addr)))
		case memberT_LONG, memberT_PYSSIZET:
			return val.Int64Val(*(*int64)(addr))
		case memberT_ULONG, memberT_ULONGLONG, memberT_LONGLONG:
			return val.Int64Val(*(*int64)(addr))
		case memberT_FLOAT:
			return val.Float64Val(float64(*(*float32)(addr)))
		case memberT_DOUBLE:
			return val.Float64Val(*(*float64)(addr))
		case memberT_STRING:
			p := *(*unsafe.Pointer)(addr)
			if p == nil {
				return val.NoneVal()
			}
			return val.NewStringVal(GoString(p))
		case memberT_OBJECT, memberT_OBJECT_EX:
			ob := *(*unsafe.Pointer)(addr)
			if ob == nil {
				return val.NoneVal()
			}
			return val.ArenaFromStub(ob)
		default:
			for _, size := range []int{8, 4, 2, 1} {
				_ = size
			}
			return val.Int64Val(*(*int64)(addr))
		}
	}
	setter := val.NoneVal()
	if flags&1 == 0 { // not READONLY
		setter = val.NewBuiltinFuncVal("set", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				panic("TypeError: member setter missing value")
			}
			self := args[0]
			v := args[1]
			base := memberBase(self)
			addr := unsafe.Add(base, offset)
			switch typ {
			case memberT_BOOL:
				*(*byte)(addr) = 1
				if !v.IsTruthy() {
					*(*byte)(addr) = 0
				}
			case memberT_BYTE:
				*(*byte)(addr) = byte(int8(v.AsInt64()))
			case memberT_UBYTE:
				*(*byte)(addr) = byte(v.AsInt64())
			case memberT_CHAR:
				if v.IsAnyString() && len(v.AsString()) == 1 {
					*(*byte)(addr) = v.AsString()[0]
				} else {
					*(*byte)(addr) = byte(v.AsInt64())
				}
			case memberT_SHORT:
				*(*int16)(addr) = int16(v.AsInt64())
			case memberT_USHORT:
				*(*uint16)(addr) = uint16(v.AsInt64())
			case memberT_INT:
				*(*int32)(addr) = int32(v.AsInt64())
			case memberT_UINT:
				*(*uint32)(addr) = uint32(v.AsInt64())
			case memberT_LONG, memberT_PYSSIZET:
				*(*int64)(addr) = v.AsInt64()
			case memberT_ULONG, memberT_ULONGLONG, memberT_LONGLONG:
				*(*int64)(addr) = v.AsInt64()
			case memberT_FLOAT:
				*(*float32)(addr) = float32(v.AsFloat64())
			case memberT_DOUBLE:
				*(*float64)(addr) = v.AsFloat64()
			case memberT_STRING:
				// Store NUL-terminated copy in payload if inplace, else allocate? For char* field, copy via PyMem? Simplistic: leak Go bytes.
				// Keep a per-instance cache would be needed; for MVP, store bytes in a Go global map keyed by base+offset.
				storeCString(base, offset, v.AsString())
			case memberT_OBJECT, memberT_OBJECT_EX:
				old := *(*unsafe.Pointer)(addr)
				if old != nil {
					// DECREF old (balance: C owns it, so DECREF via refcount)
					*(*int64)(old)--
					rc := *(*int64)(old)
					if rc == 0 {
						_Py_Dealloc(old)
					}
				}
				if v.IsNone() || v.HeaderPtr() == nil {
					storeCPtr(addr, nil)
				} else {
					storeCPtr(addr, val.ArenaToStub(v))
				}
			}
			return val.NoneVal()
		})
	}
	return val.NewPropertyValOfType(val.MemberDescriptorType, val.NewBuiltinFuncVal("get", getter), setter, val.NoneVal())
}

var cstrMu sync.Mutex
var cstrStore = make(map[uintptr]map[int64][]byte)

func storeCString(base unsafe.Pointer, offset int64, s string) {
	cstrMu.Lock()
	defer cstrMu.Unlock()
	baseKey := cPtrAddr(base)
	if cstrStore[baseKey] == nil {
		cstrStore[baseKey] = make(map[int64][]byte)
	}
	b := append([]byte(s), 0)
	cstrStore[baseKey][offset] = b
	storeCPtr(unsafe.Add(base, offset), unsafe.Pointer(&b[0]))
}

func makeGetSetProperty(getPtr, setPtr, closure unsafe.Pointer, doc string) val.Value {
	getter := val.NoneVal()
	if getPtr != nil {
		cAddr := getPtr
		clos := closure
		getter = val.NewBuiltinFuncVal("get", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			self := args[0]
			selfStub := val.ArenaBorrowStub(self)
			rel := AcquireGIL(ctx)
			defer rel()
			var res unsafe.Pointer
			func() {
				defer func() { _ = recover() }()
				res = cCallPtr2(cAddr, selfStub, clos)
			}()
			if res == nil {
				if CurrentContext() != nil && CurrentContext().HasException() {
					return val.NoneVal()
				}
				return val.NoneVal()
			}
			return finishCResult(res, nil)
		})
	}
	setter := val.NoneVal()
	if setPtr != nil {
		cAddr := setPtr
		clos := closure
		setter = val.NewBuiltinFuncVal("set", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			self := args[0]
			v := args[1]
			selfStub := val.ArenaBorrowStub(self)
			vStub := val.ArenaBorrowStub(v) // nil -> NULL? setter expects PyObject* may be NULL for del; handle None as NULL? CPython passes NULL for del. Our Value None -> NULL would be better. If v is Unbound, pass NULL.
			if v.IsUnbound() {
				vStub = nil
			}
			rel := AcquireGIL(ctx)
			defer rel()
			var ret int32
			func() {
				defer func() { _ = recover() }()
				ret = cCallPtr3I32(cAddr, selfStub, vStub, clos)
			}()
			if ret < 0 {
				return val.NoneVal()
			}
			return val.NoneVal()
		})
	}
	return val.NewPropertyValOfType(val.GetSetDescriptorType, getter, setter, val.NoneVal())
}

// PyType_FromSpec creates a heap type from a PyType_Spec.
func PyType_FromSpec(spec unsafe.Pointer) unsafe.Pointer {
	return PyType_FromSpecWithBases(spec, nil)
}

// PyType_FromSpecWithBases creates a heap type with explicit bases tuple.
func PyType_FromSpecWithBases(spec unsafe.Pointer, bases unsafe.Pointer) unsafe.Pointer {
	if spec == nil {
		pyErrSetString(val.RuntimeErrorType, "PyType_FromSpec called with NULL spec")
		return nil
	}
	name, basicsize, itemsize, flags, slotsPtr := readTypeSpec(spec)
	_ = flags
	if name == "" {
		name = "CType"
	}
	// Collect slots.
	slots := readSlotArray(slotsPtr)
	// Bases: from bases tuple if given, else Py_tp_base slot, else object.
	basesVal := val.NoneVal()
	if bases != nil {
		basesVal = val.ArenaFromStub(bases)
	}
	var baseTypes []*val.PyType
	// Find base slot first.
	for _, s := range slots {
		if s.id == slot_tp_base && s.pfunc != nil {
			if bt := val.ArenaTypeFromShadow(s.pfunc); bt != nil {
				baseTypes = []*val.PyType{bt}
			} else {
				// May be a type stub Value.
				v := val.ArenaFromStub(s.pfunc)
				if v.IsType() {
					baseTypes = []*val.PyType{v.AsType()}
				}
			}
		}
		if s.id == slot_tp_bases && s.pfunc != nil {
			v := val.ArenaFromStub(s.pfunc)
			if v.IsTuple() {
				for _, it := range v.AsTuple().Items {
					if it.IsType() {
						baseTypes = append(baseTypes, it.AsType())
					}
				}
			}
		}
	}
	if len(baseTypes) == 0 && bases != nil {
		if bt := val.ArenaTypeFromShadow(bases); bt != nil {
			baseTypes = []*val.PyType{bt}
		} else if basesVal.IsType() {
			baseTypes = []*val.PyType{basesVal.AsType()}
		} else if basesVal.IsTuple() {
			for _, it := range basesVal.AsTuple().Items {
				if it.IsType() {
					baseTypes = append(baseTypes, it.AsType())
				}
			}
		}
	}
	if len(baseTypes) == 0 {
		if val.ObjectType != nil {
			baseTypes = []*val.PyType{val.ObjectType}
		}
	}
	dict := val.NewDictVal(16).AsDict()
	// Defer MRO: create type first so descriptors can capture it.
	t, err := val.NewType(name, baseTypes, dict)
	if err != nil {
		pyErrSetString(val.RuntimeErrorType, "PyType_FromSpec: "+err.Error())
		return nil
	}
	t.Flags |= val.FlagHeapType
	switch {
	case basicsize < 0:
		// PEP 697 relative basicsize: inline type data follows base basicsize (aligned to 8).
		baseSize := 16
		for _, b := range baseTypes {
			if b != nil && b.Basicsize > baseSize {
				baseSize = b.Basicsize
			}
		}
		alignedBase := (baseSize + 7) &^ 7
		totalSize := alignedBase + (-basicsize)
		t.Basicsize = totalSize
		t.Flags |= val.FlagHasCExtBase
		val.ArenaSetTypeDataOffset(t, alignedBase)
	case basicsize > 0:
		t.Basicsize = basicsize
		if basicsize > 16 {
			t.Flags |= val.FlagHasCExtBase
		}
	case len(baseTypes) > 0 && baseTypes[0] != nil:
		if baseTypes[0] == val.TypeType {
			t.Basicsize = 944
			if itemsize == 0 {
				itemsize = 40
			}
			t.Flags |= val.FlagHasCExtBase
		} else if baseTypes[0].Basicsize > 0 {
			t.Basicsize = baseTypes[0].Basicsize
			if t.Basicsize > 16 {
				t.Flags |= val.FlagHasCExtBase
			}
		}
	}
	if itemsize > 0 {
		t.Itemsize = itemsize
	} else if len(baseTypes) > 0 && baseTypes[0] != nil && baseTypes[0].Itemsize > 0 {
		t.Itemsize = baseTypes[0].Itemsize
	}
	t.Native = &val.NativeTypeInfo{}
	// Populate from slots.
	applySlotsToType(t, slots)
	// Derive __module__ and short __name__ from dotted tp_name when not explicitly set.
	if dot := strings.LastIndexByte(t.Name, '.'); dot > 0 {
		if _, hasMod := t.Dict.Get(val.InternString("__module__")); !hasMod {
			t.Dict.Set(val.InternString("__module__"), val.InternString(t.Name[:dot]))
		}
		t.Name = t.Name[dot+1:]
		t.QualName = t.Name
	}
	// Ensure shadow fields for C interop (tp_alloc/new/init/dealloc in block).
	populateShadowTypeCallbacks(t)
	t.InvalidateVersion()
	if shadow := val.ArenaShadowType(t); shadow != nil {
		return shadow
	}
	return val.ArenaToStub(val.TypeVal(t))
}

var (
	typeModuleMu  sync.RWMutex
	typeModuleMap = make(map[*val.PyType]uintptr)
	modDefMu      sync.RWMutex
	modDefMap     = make(map[*val.PyModule]uintptr)
)

func cPtrAddr(p unsafe.Pointer) uintptr { return uintptr(p) }

func cAddrPtr(u uintptr) unsafe.Pointer {
	if u == 0 {
		return nil
	}
	return *(*unsafe.Pointer)(unsafe.Pointer(&u))
}

func recordTypeModule(t *val.PyType, modStub unsafe.Pointer) {
	if t == nil || modStub == nil {
		return
	}
	typeModuleMu.Lock()
	typeModuleMap[t] = cPtrAddr(modStub)
	typeModuleMu.Unlock()
}

func lookupTypeModule(t *val.PyType) unsafe.Pointer {
	if t == nil {
		return nil
	}
	typeModuleMu.RLock()
	p := typeModuleMap[t]
	typeModuleMu.RUnlock()
	return cAddrPtr(p)
}

func recordModDef(m *val.PyModule, defPtr unsafe.Pointer) {
	if m == nil || defPtr == nil {
		return
	}
	modDefMu.Lock()
	modDefMap[m] = cPtrAddr(defPtr)
	modDefMu.Unlock()
}

func lookupModDef(m *val.PyModule) unsafe.Pointer {
	if m == nil {
		return nil
	}
	modDefMu.RLock()
	p := modDefMap[m]
	modDefMu.RUnlock()
	return cAddrPtr(p)
}

// PyType_FromModuleAndSpec creates a heap type and adds it to module.
// Per CPython 3.9+/3.15, the 3rd argument is `bases` (a type, tuple of types, or NULL).
func PyType_FromModuleAndSpec(module unsafe.Pointer, spec unsafe.Pointer, bases unsafe.Pointer) unsafe.Pointer {
	if spec == nil {
		pyErrSetString(val.RuntimeErrorType, "PyType_FromModuleAndSpec called with NULL spec")
		return nil
	}
	tStub := PyType_FromSpecWithBases(spec, bases)
	if tStub == nil {
		return nil
	}
	t := val.ArenaTypeFromShadow(tStub)
	if t == nil {
		tVal := val.ArenaFromStub(tStub)
		if tVal.IsType() {
			t = tVal.AsType()
		}
	}
	if t == nil {
		return tStub
	}
	// If bases was actually a dict (legacy caller), merge extra attrs.
	if bases != nil && val.ArenaTypeFromShadow(bases) == nil {
		if dv := val.ArenaFromStub(bases); dv.IsDict() {
			for _, it := range dv.AsDict().Items() {
				t.SetAttr(it.Key, it.Value)
			}
		}
	}
	// If module given, register type in its dict under short name (last component).
	if module != nil {
		recordTypeModule(t, module)
		mv := val.ArenaFromStub(module)
		if mv.IsModule() {
			mod := mv.AsModule()
			// Skip module prefix after last '.'
			short := t.Name
			for i := len(short) - 1; i >= 0; i-- {
				if short[i] == '.' {
					short = short[i+1:]
					break
				}
			}
			mod.Dict.Set(val.InternString(short), val.TypeVal(t))
		}
	}
	// Populate shadow type callbacks again (after extra dict merges).
	populateShadowTypeCallbacks(t)
	t.InvalidateVersion()
	if shadow := val.ArenaShadowType(t); shadow != nil {
		return shadow
	}
	return val.ArenaToStub(val.TypeVal(t))
}

func applySlotsToType(t *val.PyType, slots []typeSlotEntry) {
	for _, s := range slots {
		switch s.id {
		case slot_tp_methods:
			if s.pfunc != nil {
				addMethodsToType(t, s.pfunc)
			}
		case slot_tp_members:
			if s.pfunc != nil {
				addMembersToType(t, s.pfunc)
			}
		case slot_tp_getset:
			if s.pfunc != nil {
				addGetSetsToType(t, s.pfunc)
			}
		case slot_tp_doc:
			if s.pfunc != nil {
				t.SetAttr(val.InternString("__doc__"), val.NewStringVal(GoString(s.pfunc)))
			}
		case slot_tp_dealloc:
			t.Native.CDealloc = s.pfunc
			cptr := s.pfunc
			t.Slots.TpDealloc = func(ctx *val.ExecContext, v val.Value) {
				_ = cptr
				_ = ctx
			}
		case slot_tp_new:
			t.Native.CNew = s.pfunc
			installCNew(t, s.pfunc)
		case slot_tp_init:
			t.Native.CInit = s.pfunc
			if s.pfunc != nil {
				installCInit(t, s.pfunc)
			}
		case slot_tp_alloc:
			// Handled by GenericAlloc wrapper; do not clobber t.Native.CNew.
		case slot_tp_call:
			cptr := s.pfunc
			var callFn func(ctx *val.ExecContext, self val.Value, args []val.Value, kwnames []val.Value) val.Value
			if vectorcallCallAddr != 0 && uintptr(cptr) == vectorcallCallAddr {
				callFn = makeVectorcallSlotCallFn(t, nil)
			} else {
				callFn = func(ctx *val.ExecContext, self val.Value, args []val.Value, kwnames []val.Value) val.Value {
					// ternaryfunc: (callable, args_tuple, kwargs_dict)
					selfStub := val.ArenaBorrowStub(self)
					posArgs := args
					var kwStub unsafe.Pointer
					if len(kwnames) > 0 {
						nkw := len(kwnames)
						npos := max(len(args)-nkw, 0)
						posArgs = args[:npos]
						kwDict := val.NewDictVal(nkw).AsDict()
						for i, kn := range kwnames {
							if npos+i < len(args) {
								kwDict.Set(kn, args[npos+i])
							}
						}
						kwStub = val.ArenaToStub(val.DictVal(kwDict))
					}
					tupVal := val.NewTupleVal(posArgs...)
					tupStub := val.ArenaToStub(tupVal)
					rel := AcquireGIL(ctx)
					defer rel()
					var res unsafe.Pointer
					func() {
						defer func() { _ = recover() }()
						res = cCallPtr3(cptr, selfStub, tupStub, kwStub)
					}()
					if res == nil {
						pullErrorFromTstate(ctx)
						if ctx == nil || !ctx.HasException() {
							pyErrSetString(val.SystemErrorType, t.Name+".__call__ returned NULL without setting an exception")
						}
						return val.NoneVal()
					}
					syncErrorFromTstate()
					return finishCResult(res, nil)
				}
			}
			t.Slots.TpCall = callFn
			t.Dict.Set(val.InternString("__call__"), val.NewBuiltinFuncVal(t.Name+".__call__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) == 0 {
					return val.NoneVal()
				}
				return callFn(ctx, args[0], args[1:], kwnames)
			}))
		case slot_tp_repr:
			cptr := s.pfunc
			t.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal(t.Name+".__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCUnary(ctx, cptr, args[0])
			}))
		case slot_tp_str:
			cptr := s.pfunc
			t.Dict.Set(val.InternString("__str__"), val.NewBuiltinFuncVal(t.Name+".__str__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCUnary(ctx, cptr, args[0])
			}))
		case slot_tp_hash:
			cptr := s.pfunc
			t.Dict.Set(val.InternString("__hash__"), val.NewBuiltinFuncVal(t.Name+".__hash__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				rel := AcquireGIL(ctx)
				defer rel()
				stub := val.ArenaBorrowStub(args[0])
				var h int64
				func() {
					defer func() { _ = recover() }()
					h = cCallPtr1I64(cptr, stub)
				}()
				if h == -1 {
					pullErrorFromTstate(ctx)
				}
				if CurrentContext() != nil && CurrentContext().HasException() {
					return val.NoneVal()
				}
				return val.Int64Val(h)
			}))
		case slot_tp_richcompare:
			cptr := s.pfunc
			installRichCompare(t, cptr)
		case slot_tp_iter:
			cptr := s.pfunc
			t.Slots.TpIter = func(ctx *val.ExecContext, o val.Value) val.Value {
				return callCUnary(ctx, cptr, o)
			}
			t.Dict.Set(val.InternString("__iter__"), val.NewBuiltinFuncVal(t.Name+".__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCUnary(ctx, cptr, args[0])
			}))
		case slot_tp_iternext:
			cptr := s.pfunc
			iterNextFn := func(ctx *val.ExecContext, o val.Value) (val.Value, val.IterStatus) {
				rel := AcquireGIL(ctx)
				defer rel()
				aStub := val.ArenaBorrowStub(o)
				var result unsafe.Pointer
				var recovered any
				func() {
					defer func() { recovered = recover() }()
					result = cCallPtr1(cptr, aStub)
				}()
				if recovered != nil {
					if ev, ok := recovered.(val.Value); ok {
						if val.IsInstance(ev, val.StopIterationType) {
							return val.NoneVal(), val.IterExhausted
						}
						SetError(ev)
						return val.NoneVal(), val.IterError
					}
					return val.NoneVal(), val.IterError
				}
				if result == nil {
					pullErrorFromTstate(ctx)
					cur := CurrentContext()
					if cur != nil && cur.HasException() {
						exc := cur.ActiveException
						cur.ClearException()
						if val.IsInstance(exc, val.StopIterationType) {
							return val.NoneVal(), val.IterExhausted
						}
						cur.Raise(exc)
						return val.NoneVal(), val.IterError
					}
					return val.NoneVal(), val.IterExhausted
				}
				syncErrorFromTstate()
				return finishCResult(result, nil), val.IterYielded
			}
			t.Slots.TpIterNext = iterNextFn
			t.Dict.Set(val.InternString("__next__"), val.NewBuiltinFuncVal(t.Name+".__next__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				v, st := iterNextFn(ctx, args[0])
				if st == val.IterExhausted {
					if ctx != nil {
						ctx.Raise(val.NewStopIteration(val.NoneVal()))
					}
					return val.NoneVal()
				}
				if st == val.IterError {
					return val.NoneVal()
				}
				return v
			}))
		case slot_tp_getattro:
			cptr := s.pfunc
			if cptr != nil && uintptr(cptr) != genericGetAttrAddr {
				t.Slots.TpGetAttr = func(ctx *val.ExecContext, obj, name val.Value) val.Value {
					// getattrofunc: (obj, name_obj) -> obj
					rel := AcquireGIL(ctx)
					defer rel()
					activeGetAttrStack = append(activeGetAttrStack, activeGetAttrFrame{obj: obj, name: name})
					defer func() { activeGetAttrStack = activeGetAttrStack[:len(activeGetAttrStack)-1] }()
					return callCBinary(ctx, cptr, obj, name)
				}
			}
		case slot_tp_setattro:
			cptr := s.pfunc
			t.Slots.TpSetAttr = func(ctx *val.ExecContext, obj, name, value val.Value) val.Value {
				rel := AcquireGIL(ctx)
				defer rel()
				res := cCallPtr3I32(cptr, val.ArenaBorrowStub(obj), val.ArenaBorrowStub(name), val.ArenaBorrowStub(value))
				if res < 0 {
					return val.NoneVal()
				}
				return val.NoneVal()
			}
		case slot_tp_descr_get:
			cptr := s.pfunc
			t.Dict.Set(val.InternString("__get__"), val.NewBuiltinFuncVal(t.Name+".__get__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) < 2 {
					return val.NoneVal()
				}
				var owner val.Value
				if len(args) >= 3 {
					owner = args[2]
				}
				rel := AcquireGIL(ctx)
				defer rel()
				_ = cptr
				var objStub, ownerStub unsafe.Pointer
				if !args[1].IsNone() {
					objStub = val.ArenaBorrowStub(args[1])
				}
				if !owner.IsNone() {
					ownerStub = val.ArenaBorrowStub(owner)
				}
				var res unsafe.Pointer
				func() {
					defer func() { _ = recover() }()
					res = cCallPtr3(cptr, val.ArenaBorrowStub(args[0]), objStub, ownerStub)
				}()
				if res == nil {
					if ctx != nil && ctx.HasException() {
						return val.NoneVal()
					}
					return args[0]
				}
				return finishCResult(res, nil)
			}))
		case slot_tp_descr_set:
			_ = s.pfunc
		case slot_nb_add:
			cptr := s.pfunc
			_ = cptr
			t.Slots.NbAdd = func(ctx *val.ExecContext, a, b val.Value) val.Value { return callCBinary(ctx, cptr, a, b) }
			t.Dict.Set(val.InternString("__add__"), val.NewBuiltinFuncVal(t.Name+".__add__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCBinary(ctx, cptr, args[0], args[1])
			}))
		case slot_nb_subtract:
			cptr := s.pfunc
			t.Slots.NbSub = func(ctx *val.ExecContext, a, b val.Value) val.Value { return callCBinary(ctx, cptr, a, b) }
			t.Dict.Set(val.InternString("__sub__"), val.NewBuiltinFuncVal(t.Name+".__sub__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCBinary(ctx, cptr, args[0], args[1])
			}))
		case slot_nb_multiply:
			cptr := s.pfunc
			t.Slots.NbMul = func(ctx *val.ExecContext, a, b val.Value) val.Value { return callCBinary(ctx, cptr, a, b) }
			t.Dict.Set(val.InternString("__mul__"), val.NewBuiltinFuncVal(t.Name+".__mul__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCBinary(ctx, cptr, args[0], args[1])
			}))
		case slot_nb_absolute:
			cptr := s.pfunc
			t.Slots.NbAbs = func(ctx *val.ExecContext, a val.Value) val.Value { return callCUnary(ctx, cptr, a) }
			t.Dict.Set(val.InternString("__abs__"), val.NewBuiltinFuncVal(t.Name+".__abs__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCUnary(ctx, cptr, args[0])
			}))
		case slot_nb_power:
			cptr := s.pfunc
			t.Dict.Set(val.InternString("__pow__"), val.NewBuiltinFuncVal(t.Name+".__pow__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				mod := val.NoneVal()
				if len(args) >= 3 && args[2].HeaderPtr() != nil {
					mod = args[2]
				}
				return callCTernaryPow(ctx, cptr, args[0], args[1], mod)
			}))
			t.Dict.Set(val.InternString("__rpow__"), val.NewBuiltinFuncVal(t.Name+".__rpow__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				mod := val.NoneVal()
				if len(args) >= 3 && args[2].HeaderPtr() != nil {
					mod = args[2]
				}
				return callCTernaryPow(ctx, cptr, args[1], args[0], mod)
			}))
		case slot_nb_inplace_power:
			cptr := s.pfunc
			t.Dict.Set(val.InternString("__ipow__"), val.NewBuiltinFuncVal(t.Name+".__ipow__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				mod := val.NoneVal()
				if len(args) >= 3 && args[2].HeaderPtr() != nil {
					mod = args[2]
				}
				return callCTernaryPow(ctx, cptr, args[0], args[1], mod)
			}))
		case slot_nb_bool:
			cptr := s.pfunc
			t.Dict.Set(val.InternString("__bool__"), val.NewBuiltinFuncVal(t.Name+".__bool__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				rel := AcquireGIL(ctx)
				defer rel()
				res := cCallPtr1I32(cptr, val.ArenaBorrowStub(args[0]))
				return val.BoolVal(res != 0)
			}))
		case slot_sq_length:
			cptr := s.pfunc
			lenFn := func(ctx *val.ExecContext, a val.Value) int64 {
				rel := AcquireGIL(ctx)
				defer rel()
				return cCallPtr1I64(cptr, val.ArenaBorrowStub(a))
			}
			t.Slots.SqLen = lenFn
			t.Dict.Set(val.InternString("__len__"), val.NewBuiltinFuncVal(t.Name+".__len__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return val.Int64Val(lenFn(ctx, args[0]))
			}))
		case slot_sq_item:
			cptr := s.pfunc
			// ssizeargfunc: (obj, idx)
			itemFn := func(ctx *val.ExecContext, a, b val.Value) val.Value {
				rel := AcquireGIL(ctx)
				defer rel()
				res := cCallPtrI64Ptr(cptr, val.ArenaBorrowStub(a), b.AsInt64())
				if res == nil {
					pullErrorFromTstate(ctx)
					if ctx == nil || !ctx.HasException() {
						pyErrSetString(val.SystemErrorType, t.Name+".__call__ returned NULL without setting an exception")
					}
					return val.NoneVal()
				}
				syncErrorFromTstate()
				return finishCResult(res, nil)
			}
			t.Slots.SqItem = itemFn
			t.Dict.Set(val.InternString("__getitem__"), val.NewBuiltinFuncVal(t.Name+".__getitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				// __getitem__ takes (self, index) but C sq_item takes ssize; handle both slice/int by multiplexing via MpSubscript if present.
				return itemFn(ctx, args[0], args[1])
			}))
		case slot_sq_ass_item:
			cptr := s.pfunc
			assItemFn := func(ctx *val.ExecContext, a, b, c val.Value) val.Value {
				rel := AcquireGIL(ctx)
				defer rel()
				var vStub unsafe.Pointer
				if !c.IsNone() && c.HeaderPtr() != nil {
					vStub = val.ArenaBorrowStub(c)
				}
				ret := cCallPtrI64PtrI32(cptr, val.ArenaBorrowStub(a), b.AsInt64(), vStub)
				if ret < 0 {
					return val.NoneVal()
				}
				return val.NoneVal()
			}
			t.Slots.SqAssItem = assItemFn
			t.Dict.Set(val.InternString("__setitem__"), val.NewBuiltinFuncVal(t.Name+".__setitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				assItemFn(ctx, args[0], args[1], args[2])
				return val.NoneVal()
			}))
		case slot_sq_concat:
			cptr := s.pfunc
			t.Dict.Set(val.InternString("__concat__"), val.NewBuiltinFuncVal(t.Name+".sq_concat", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCBinary(ctx, cptr, args[0], args[1])
			}))
		case slot_sq_inplace_concat:
			cptr := s.pfunc
			t.Dict.Set(val.InternString("__iadd__"), val.NewBuiltinFuncVal(t.Name+".__iadd__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCBinary(ctx, cptr, args[0], args[1])
			}))
		case slot_sq_contains:
			cptr := s.pfunc
			t.Dict.Set(val.InternString("__contains__"), val.NewBuiltinFuncVal(t.Name+".__contains__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				rel := AcquireGIL(ctx)
				defer rel()
				res := cCallPtr2I32(cptr, val.ArenaBorrowStub(args[0]), val.ArenaBorrowStub(args[1]))
				if res < 0 {
					pullErrorFromTstate(ctx)
					return val.BoolVal(false)
				}
				syncErrorFromTstate()
				return val.BoolVal(res != 0)
			}))
		case slot_mp_subscript:
			cptr := s.pfunc
			t.Native.CMpSubscript = cptr
			t.Slots.MpSubscript = func(ctx *val.ExecContext, a, b val.Value) val.Value { return callCBinary(ctx, cptr, a, b) }
			t.Dict.Set(val.InternString("__getitem__"), val.NewBuiltinFuncVal(t.Name+".__getitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCBinary(ctx, cptr, args[0], args[1])
			}))
		case slot_mp_ass_subscript:
			cptr := s.pfunc
			t.Native.CMpAssSubscript = cptr
			assSubFn := func(ctx *val.ExecContext, a, b, c val.Value) val.Value {
				rel := AcquireGIL(ctx)
				defer rel()
				var vStub unsafe.Pointer
				if !c.IsNone() && c.HeaderPtr() != nil {
					vStub = val.ArenaBorrowStub(c)
				}
				ret := cCallPtr3I32(cptr, val.ArenaBorrowStub(a), val.ArenaBorrowStub(b), vStub)
				if ret < 0 {
					return val.NoneVal()
				}
				return val.NoneVal()
			}
			t.Slots.MpAssSubscript = assSubFn
			t.Dict.Set(val.InternString("__setitem__"), val.NewBuiltinFuncVal(t.Name+".__setitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				assSubFn(ctx, args[0], args[1], args[2])
				return val.NoneVal()
			}))
		case slot_mp_length:
			cptr := s.pfunc
			t.Native.CMpLength = cptr
			lenFn := func(ctx *val.ExecContext, a val.Value) int64 {
				rel := AcquireGIL(ctx)
				defer rel()
				return cCallPtr1I64(cptr, val.ArenaBorrowStub(a))
			}
			t.Slots.SqLen = lenFn
			t.Dict.Set(val.InternString("__len__"), val.NewBuiltinFuncVal(t.Name+".__len__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return val.Int64Val(lenFn(ctx, args[0]))
			}))
		case slot_bf_getbuffer:
			cptr := s.pfunc
			t.Native.AsBuffer = cptr
			t.Slots.TpAsBuffer = makeCBufferSlot(cptr, t.Native)
		case slot_bf_releasebuffer:
			// stored; actual release is called via bufferPin path in PyObject_GetBuffer.
			// For Go-side TpAsBuffer, Release is embedded in PyBuffer.
		case slot_slot_subslots:
			if s.pfunc != nil {
				nested := readPySlots(s.pfunc)
				applySlotsToType(t, nested)
			}
		case slot_tp_slots:
			if s.pfunc != nil {
				nested := readPySlots(s.pfunc)
				applySlotsToType(t, nested)
			}
		case slot_tp_name:
			if s.pfunc != nil {
				t.Name = GoString(s.pfunc)
			}
		case slot_tp_basicsize:
			if s.ival != 0 || s.pfunc != nil {
				bs := int(int64(s.ival))
				if bs == 0 && s.pfunc != nil {
					bs = int(int64(uintptr(s.pfunc)))
				}
				if bs < 0 {
					baseSize := 16
					for _, b := range t.Bases {
						if b != nil && b.Basicsize > baseSize {
							baseSize = b.Basicsize
						}
					}
					alignedBase := (baseSize + 7) &^ 7
					t.Basicsize = alignedBase + (-bs)
					t.Flags |= val.FlagHasCExtBase
					val.ArenaSetTypeDataOffset(t, alignedBase)
				} else if bs > 0 {
					t.Basicsize = bs
					if bs > 16 {
						t.Flags |= val.FlagHasCExtBase
					}
				}
			}
		case slot_tp_extra_basicsize:
			if s.ival != 0 || s.pfunc != nil {
				extra := int(int64(s.ival))
				if extra == 0 && s.pfunc != nil {
					extra = int(int64(uintptr(s.pfunc)))
				}
				if extra > 0 {
					baseSize := 16
					for _, b := range t.Bases {
						if b != nil && b.Basicsize > baseSize {
							baseSize = b.Basicsize
						}
					}
					alignedBase := (baseSize + 7) &^ 7
					t.Basicsize = alignedBase + extra
					t.Flags |= val.FlagHasCExtBase
					val.ArenaSetTypeDataOffset(t, alignedBase)
				}
			}
		case slot_tp_itemsize:
			if s.ival != 0 || s.pfunc != nil {
				is := int(int64(s.ival))
				if is == 0 && s.pfunc != nil {
					is = int(int64(uintptr(s.pfunc)))
				}
				t.Itemsize = is
			}
		case slot_tp_flags:
			_ = s.pfunc
		case slot_nb_matrix_multiply:
			cptr := s.pfunc
			t.Dict.Set(val.InternString("__matmul__"), val.NewBuiltinFuncVal(t.Name+".__matmul__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCBinary(ctx, cptr, args[0], args[1])
			}))
		}
	}
}

func installRichCompare(t *val.PyType, cptr unsafe.Pointer) {
	ops := map[string]int{
		"__lt__": 0, "__le__": 1, "__eq__": 2, "__ne__": 3, "__gt__": 4, "__ge__": 5,
	}
	for name, op := range ops {
		o := op
		t.Dict.Set(val.InternString(name), val.NewBuiltinFuncVal(t.Name+"."+name, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return callCBinaryForOp(ctx, cptr, args[0], args[1], o)
		}))
	}
}

func installCNew(t *val.PyType, cptr unsafe.Pointer) {
	// __new__ builtin: __new__(cls, args, kwargs) -> instance
	__new__ := val.NewBuiltinFuncVal(t.Name+".__new__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			panic("TypeError: __new__() missing type")
		}
		clsVal := args[0]
		cls := clsVal.AsType()
		// If cls is a Python subclass of t, allocate subclass instance (still C payload via MRO check in NewInstanceOfType).
		populateShadowTypeCallbacks(cls)
		if cptr != nil {
			// Call C tp_new(type, args_tuple, kwargs_dict). type here is cls shadow.
			typeStub := val.ArenaShadowType(cls)
			posArgs := args[1:]
			tupVal := val.NewTupleVal(posArgs...)
			tupStub := val.ArenaToStub(tupVal)
			var kwStub unsafe.Pointer
			if len(kwnames) > 0 {
				kwDict := val.NewDictVal(len(kwnames)).AsDict()
				nkw := len(kwnames)
				npos := len(args) - 1 - nkw
				if npos >= 0 {
					kwVals := args[1+npos:]
					posArgs = args[1 : 1+npos]
					tupVal = val.NewTupleVal(posArgs...)
					tupStub = val.ArenaToStub(tupVal)
					for i, kn := range kwnames {
						kwDict.Set(kn, kwVals[i])
					}
				}
				kwStub = val.ArenaToStub(val.DictVal(kwDict))
			}
			rel := AcquireGIL(ctx)
			defer rel()
			var res unsafe.Pointer
			var panicVal any
			func() {
				defer func() { panicVal = recover() }()
				res = cCallPtr3(cptr, typeStub, tupStub, kwStub)
			}()
			if res == nil {
				pullErrorFromTstate(ctx)
				if CurrentContext() != nil && CurrentContext().HasException() {
					return val.NoneVal()
				}
				if panicVal != nil {
					pyErrSetString(val.RuntimeErrorType, fmt.Sprintf("tp_new panicked: %v", panicVal))
					return val.NoneVal()
				}
				pyErrSetString(val.RuntimeErrorType, "tp_new returned NULL")
				return val.NoneVal()
			}
			rv := val.ArenaFromStub(res)
			syncErrorFromTstate()
			return rv
		}
		inst := val.NewInstanceOfType(cls)
		instStub := val.AllocCInstanceStub(inst)
		if stubType := val.ArenaShadowType(cls); stubType != nil {
			storeCPtr(unsafe.Add(instStub, 8), stubType)
		}
		return inst
	})
	__new__.AsBuiltinFunc().NoBind = true
	t.Dict.Set(val.InternString("__new__"), __new__)
	// Also wire dunderNew cache via sync.
}

func installCInit(t *val.PyType, cptr unsafe.Pointer) {
	if t == nil || cptr == nil {
		return
	}
	initFn := val.NewBuiltinFuncVal(t.Name+".__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		self := args[0]
		posArgs := args[1:]
		selfStub := val.ArenaBorrowStub(self)
		tupVal := val.NewTupleVal(posArgs...)
		tupStub := val.ArenaToStub(tupVal)
		var kwStub unsafe.Pointer
		if len(kwnames) > 0 {
			nkw := len(kwnames)
			npos := len(posArgs) - nkw
			kwDict := val.NewDictVal(nkw).AsDict()
			var kwVals []val.Value
			if npos >= 0 {
				kwVals = posArgs[npos:]
				posArgs = posArgs[:npos]
				tupVal = val.NewTupleVal(posArgs...)
				tupStub = val.ArenaToStub(tupVal)
				for i, kn := range kwnames {
					kwDict.Set(kn, kwVals[i])
				}
			}
			kwStub = val.ArenaToStub(val.DictVal(kwDict))
		}
		rel := AcquireGIL(ctx)
		defer rel()
		var ret int32
		func() {
			defer func() { _ = recover() }()
			ret = cCallPtr3I32(cptr, selfStub, tupStub, kwStub)
		}()
		if ret < 0 {
			pullErrorFromTstate(ctx)
			if ctx != nil && !ctx.HasException() {
				ctx.Raise(val.NewException(val.SystemErrorType, t.Name+".__init__ returned -1 without setting an exception"))
			}
			return val.NoneVal()
		}
		// Cython 3.3 may catch and clear tstate->current_exception inline
		// without calling PyErr_Clear; reconcile Go's copy without wiping a
		// live tstate->current_exception set before __init__ returned 0.
		syncErrorFromTstate()
		return val.NoneVal()
	})
	t.Dict.Set(val.InternString("__init__"), initFn)
}

func addMethodsToType(t *val.PyType, methodsPtr unsafe.Pointer) {
	// PyMethodDef: name@0, meth@8, flags int @16, doc@24; 32 bytes each.
	for i := range 512 {
		addr := unsafe.Add(methodsPtr, i*32)
		namePtr := *(*unsafe.Pointer)(addr)
		if namePtr == nil {
			break
		}
		name := GoString(namePtr)
		meth := *(*unsafe.Pointer)(unsafe.Add(addr, 8))
		flags := *(*int32)(unsafe.Add(addr, 16))
		docPtr := *(*unsafe.Pointer)(unsafe.Add(addr, 24))
		_ = docPtr
		if meth == nil {
			continue
		}
		fn := WrapPyCMethod(meth, flags, val.NoneVal(), namePtr)
		if flags&METH_STATIC != 0 {
			fn = val.NewStaticMethodVal(fn)
		} else if flags&METH_CLASS != 0 {
			fn = val.NewBuiltinClassMethodVal(fn)
		}
		t.Dict.Set(val.InternString(name), fn)
	}
}

func addMembersToType(t *val.PyType, membersPtr unsafe.Pointer) {
	// PyMemberDef: name@0, type int @8, offset ssize @16, flags int @24, doc@32; 40 bytes.
	for i := range 512 {
		addr := unsafe.Add(membersPtr, i*40)
		namePtr := *(*unsafe.Pointer)(addr)
		if namePtr == nil {
			break
		}
		name := GoString(namePtr)
		typ := *(*int32)(unsafe.Add(addr, 8))
		offset := *(*int64)(unsafe.Add(addr, 16))
		flags := *(*int32)(unsafe.Add(addr, 24))
		if name == "__vectorcalloffset__" && typ == 19 && offset > 0 {
			if shadow := val.ArenaShadowType(t); shadow != nil {
				*(*int64)(unsafe.Add(shadow, 56)) = offset
			}
		}
		t.Dict.Set(val.InternString(name), makeMemberProperty(int(typ), offset, flags, ""))
	}
}

func addGetSetsToType(t *val.PyType, getsetPtr unsafe.Pointer) {
	// PyGetSetDef: name@0, get@8, set@16, doc@24, closure@32; 40 bytes.
	for i := range 512 {
		addr := unsafe.Add(getsetPtr, i*40)
		namePtr := *(*unsafe.Pointer)(addr)
		if namePtr == nil {
			break
		}
		name := GoString(namePtr)
		getPtr := *(*unsafe.Pointer)(unsafe.Add(addr, 8))
		setPtr := *(*unsafe.Pointer)(unsafe.Add(addr, 16))
		closure := *(*unsafe.Pointer)(unsafe.Add(addr, 32))
		t.Dict.Set(val.InternString(name), makeGetSetProperty(getPtr, setPtr, closure, ""))
	}
}

// PyType_Ready handles static PyTypeObject inits (as opposed to FromSpec heap types).
func PyType_Ready(t unsafe.Pointer) int32 {
	if t == nil {
		return -1
	}
	if val.ArenaTypeFromShadow(t) != nil {
		return 0
	}
	// Parse static type object fields (offsets per cpython/object.h).
	namePtr := *(*unsafe.Pointer)(unsafe.Add(t, 24))
	name := ""
	if namePtr != nil {
		name = GoString(namePtr)
	}
	basicsize := 16
	itemsize := 0
	if v := *(*int64)(unsafe.Add(t, 32)); v > 0 {
		basicsize = int(v)
	}
	if v := *(*int64)(unsafe.Add(t, 40)); v > 0 {
		itemsize = int(v)
	}
	// tp_bases @336 takes priority over tp_base @256 (matching CPython's type_ready_set_bases).
	var baseTypes []*val.PyType
	if basesPtr := *(*unsafe.Pointer)(unsafe.Add(t, 336)); basesPtr != nil {
		bv := val.ArenaFromStub(basesPtr)
		if bv.IsTuple() {
			for _, item := range bv.AsTuple().Items {
				if item.IsType() {
					baseTypes = append(baseTypes, item.AsType())
				}
			}
		}
	}
	// Fall back to tp_base @256 when tp_bases is nil or yields no bases.
	if len(baseTypes) == 0 {
		basePtr := *(*unsafe.Pointer)(unsafe.Add(t, 256))
		if basePtr != nil && basePtr != t {
			bt := val.ArenaTypeFromShadow(basePtr)
			if bt == nil {
				if PyType_Ready(basePtr) == 0 {
					bt = val.ArenaTypeFromShadow(basePtr)
				}
			}
			if bt != nil {
				baseTypes = []*val.PyType{bt}
			} else if v := val.ArenaFromStub(basePtr); v.IsType() {
				baseTypes = []*val.PyType{v.AsType()}
			}
		}
	}
	if len(baseTypes) == 0 {
		if val.ObjectType != nil {
			baseTypes = []*val.PyType{val.ObjectType}
		}
	}
	dict := val.NewDictVal(16).AsDict()
	metaType := val.TypeType
	if metaPtr := *(*unsafe.Pointer)(unsafe.Add(t, 8)); metaPtr != nil && metaPtr != t {
		if mt := val.ArenaTypeFromShadow(metaPtr); mt != nil {
			metaType = mt
		}
	}
	gt, err := val.NewTypeWithMeta(name, baseTypes, dict, metaType)
	if err != nil {
		pyErrSetString(val.RuntimeErrorType, "PyType_Ready: "+err.Error())
		return -1
	}
	gt.Basicsize = basicsize
	if basicsize > 16 {
		gt.Flags |= val.FlagHasCExtBase
	}
	gt.Itemsize = itemsize
	gt.Native = &val.NativeTypeInfo{}
	// Derive __module__ and short __name__ from dotted tp_name when present.
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		gt.Dict.Set(val.InternString("__module__"), val.InternString(name[:dot]))
		gt.Name = name[dot+1:]
		gt.QualName = name[dot+1:]
	}
	// tp_doc @176
	if docP := *(*unsafe.Pointer)(unsafe.Add(t, 176)); docP != nil {
		gt.SetAttr(val.InternString("__doc__"), val.NewStringVal(GoString(docP)))
	}
	// tp_dealloc @48
	if dealloc := *(*unsafe.Pointer)(unsafe.Add(t, 48)); dealloc != nil {
		gt.Native.CDealloc = dealloc
	}
	// tp_new @312
	if np := *(*unsafe.Pointer)(unsafe.Add(t, 312)); np != nil {
		gt.Native.CNew = np
		installCNew(gt, np)
	}
	// tp_init @296
	if ip := *(*unsafe.Pointer)(unsafe.Add(t, 296)); ip != nil {
		gt.Native.CInit = ip
		installCInit(gt, ip)
	} else {
		for _, bt := range gt.MRO[1:] {
			if bt != nil && bt.Native != nil && bt.Native.CInit != nil {
				gt.Native.CInit = bt.Native.CInit
				storeCPtr(unsafe.Add(t, 296), bt.Native.CInit)
				installCInit(gt, bt.Native.CInit)
				break
			}
		}
	}
	// tp_call @128
	if cp := *(*unsafe.Pointer)(unsafe.Add(t, 128)); cp != nil {
		cptr := cp
		gt.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			selfStub := val.ArenaBorrowStub(callable)
			posArgs := args
			var kwStub unsafe.Pointer
			if len(kwnames) > 0 {
				nkw := len(kwnames)
				npos := max(len(args)-nkw, 0)
				posArgs = args[:npos]
				kwDict := val.NewDictVal(nkw).AsDict()
				for i, kn := range kwnames {
					if npos+i < len(args) {
						kwDict.Set(kn, args[npos+i])
					}
				}
				kwStub = val.ArenaToStub(val.DictVal(kwDict))
			}
			tupStub := val.ArenaToStub(val.NewTupleVal(posArgs...))
			rel := AcquireGIL(ctx)
			defer rel()
			res := cCallPtr3(cptr, selfStub, tupStub, kwStub)
			if res == nil {
				if ctx == nil || !ctx.HasException() {
					pyErrSetString(val.SystemErrorType, gt.Name+".__call__ returned NULL without setting an exception")
				}
				return val.NoneVal()
			}
			syncErrorFromTstate()
			return finishCResult(res, nil)
		}
	}
	// tp_repr @88, tp_str @136, tp_hash @120, tp_richcompare @200, tp_iter @216, tp_iternext @224
	applyStaticMethodSlots(gt, t)
	// tp_descr_get @272
	if dg := *(*unsafe.Pointer)(unsafe.Add(t, 272)); dg != nil {
		cptr := dg
		gt.Dict.Set(val.InternString("__get__"), val.NewBuiltinFuncVal(gt.Name+".__get__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				return val.NoneVal()
			}
			var owner val.Value
			if len(args) >= 3 {
				owner = args[2]
			}
			rel := AcquireGIL(ctx)
			defer rel()
			_ = cptr
			var objStub, ownerStub unsafe.Pointer
			if !args[1].IsNone() {
				objStub = val.ArenaBorrowStub(args[1])
			}
			if !owner.IsNone() {
				ownerStub = val.ArenaBorrowStub(owner)
			}
			var res unsafe.Pointer
			func() {
				defer func() { _ = recover() }()
				res = cCallPtr3(cptr, val.ArenaBorrowStub(args[0]), objStub, ownerStub)
			}()
			if res == nil {
				pullErrorFromTstate(ctx)
				return val.NoneVal()
			}
			syncErrorFromTstate()
			return finishCResult(res, nil)
		}))
	}
	// tp_methods @232, tp_members @240, tp_getset @248
	if mp := *(*unsafe.Pointer)(unsafe.Add(t, 232)); mp != nil {
		addMethodsToType(gt, mp)
	}
	if mp := *(*unsafe.Pointer)(unsafe.Add(t, 240)); mp != nil {
		addMembersToType(gt, mp)
	}
	if mp := *(*unsafe.Pointer)(unsafe.Add(t, 248)); mp != nil {
		addGetSetsToType(gt, mp)
	}
	// tp_as_number @96, tp_as_sequence @104, tp_as_mapping @112, tp_as_buffer @160
	applyStaticNumberSequenceMapping(gt, t)
	// tp_getattro @144, tp_setattro @152
	if gp := *(*unsafe.Pointer)(unsafe.Add(t, 144)); gp != nil && uintptr(gp) != genericGetAttrAddr {
		gt.Slots.TpGetAttr = func(ctx *val.ExecContext, obj, name val.Value) val.Value {
			rel := AcquireGIL(ctx)
			defer rel()
			activeGetAttrStack = append(activeGetAttrStack, activeGetAttrFrame{obj: obj, name: name})
			defer func() { activeGetAttrStack = activeGetAttrStack[:len(activeGetAttrStack)-1] }()
			return callCBinary(ctx, gp, obj, name)
		}
	} else if len(baseTypes) > 0 && baseTypes[0] != nil && baseTypes[0].Slots.TpGetAttr != nil {
		gt.Slots.TpGetAttr = baseTypes[0].Slots.TpGetAttr
	}
	if sp := *(*unsafe.Pointer)(unsafe.Add(t, 152)); sp != nil && uintptr(sp) != genericSetAttrAddr {
		gt.Slots.TpSetAttr = func(ctx *val.ExecContext, obj, name, value val.Value) val.Value {
			rel := AcquireGIL(ctx)
			defer rel()
			cCallPtr3I32(sp, val.ArenaBorrowStub(obj), val.ArenaBorrowStub(name), val.ArenaBorrowStub(value))
			return val.NoneVal()
		}
	} else if len(baseTypes) > 0 && baseTypes[0] != nil && baseTypes[0].Slots.TpSetAttr != nil {
		gt.Slots.TpSetAttr = baseTypes[0].Slots.TpSetAttr
	}
	if len(baseTypes) > 0 && baseTypes[0] != nil {
		b := baseTypes[0]
		if gt.Slots.TpCall == nil && b.Slots.TpCall != nil {
			inheritCall := b.Native != nil
			if !inheritCall && b.Dict != nil {
				_, inheritCall = b.Dict.Get(val.DunderCall)
			}
			if inheritCall {
				gt.Slots.TpCall = b.Slots.TpCall
			}
		}
		if gt.Slots.TpIter == nil && b.Slots.TpIter != nil {
			gt.Slots.TpIter = b.Slots.TpIter
		}
		if gt.Slots.TpIterNext == nil && b.Slots.TpIterNext != nil {
			gt.Slots.TpIterNext = b.Slots.TpIterNext
		}
		if gt.Slots.SqLen == nil && b.Slots.SqLen != nil {
			gt.Slots.SqLen = b.Slots.SqLen
		}
		if gt.Slots.SqItem == nil && b.Slots.SqItem != nil {
			gt.Slots.SqItem = b.Slots.SqItem
		}
	}
	// tp_dict @264 (extra dict to merge)
	if dp := *(*unsafe.Pointer)(unsafe.Add(t, 264)); dp != nil {
		dv := val.ArenaFromStub(dp)
		if dv.IsDict() {
			for _, it := range dv.AsDict().Items() {
				gt.SetAttr(it.Key, it.Value)
			}
		}
	}
	val.AliasShadowType(val.GetDefaultArena(), gt, t)
	populateTypeMetaFields(gt, t)
	populateShadowTypeCallbacks(gt)
	gt.InvalidateVersion()
	return 0
}

func makeVectorcallSlotCallFn(gt *val.PyType, shadowType unsafe.Pointer) func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	return func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		rel := AcquireGIL(ctx)
		defer rel()
		shadow := val.ArenaShadowType(gt)
		if shadow == nil {
			shadow = shadowType
		}
		var vcOffset int64
		if shadow != nil {
			vcOffset = *(*int64)(unsafe.Add(shadow, 56))
		}
		selfStub := val.ArenaBorrowStub(callable)
		if vcOffset <= 0 || selfStub == nil {
			pyErrSetTypeError(gt.Name + " object has no vectorcall slot")
			return val.NoneVal()
		}
		vcPtr := *(*unsafe.Pointer)(unsafe.Add(selfStub, vcOffset))
		if vcPtr == nil {
			pyErrSetTypeError(gt.Name + " object has no vectorcall function")
			return val.NoneVal()
		}
		nkw := len(kwnames)
		npos := len(args) - nkw
		if npos < 0 {
			npos = len(args)
			nkw = 0
		}
		var stackBuf [8]uintptr
		var stubs []uintptr
		if len(args) <= len(stackBuf) {
			stubs = stackBuf[:len(args)]
		} else {
			stubs = make([]uintptr, len(args))
		}
		for i, a := range args {
			stubs[i] = cPtrAddr(val.ArenaBorrowStub(a))
		}
		var arrPtr unsafe.Pointer
		if len(stubs) > 0 {
			arrPtr = unsafe.Pointer(&stubs[0])
		}
		var kwTupleStub unsafe.Pointer
		var tempStubs []uintptr
		if nkw > 0 {
			tup := val.NewTupleVal(kwnames...)
			kwTupleStub = val.ArenaToStub(tup)
			tempStubs = []uintptr{cPtrAddr(kwTupleStub)}
		}
		res := cCallFastCallKw(vcPtr, selfStub, arrPtr, int64(npos), kwTupleStub)
		if res == nil {
			releaseTempStubs(tempStubs)
			pullErrorFromTstate(ctx)
			if ctx == nil || !ctx.HasException() {
				pyErrSetString(val.SystemErrorType, gt.Name+".__call__ returned NULL without setting an exception")
			}
			return val.NoneVal()
		}
		syncErrorFromTstate()
		return finishCResult(res, tempStubs)
	}
}

func applyStaticMethodSlots(gt *val.PyType, t unsafe.Pointer) {
	if cp := *(*unsafe.Pointer)(unsafe.Add(t, 88)); cp != nil {
		cptr := cp
		gt.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal(gt.Name+".__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return callCUnary(ctx, cptr, args[0])
		}))
	}
	if cp := *(*unsafe.Pointer)(unsafe.Add(t, 128)); cp != nil {
		cptr := cp
		var callFn func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value
		if vectorcallCallAddr != 0 && uintptr(cptr) == vectorcallCallAddr {
			callFn = makeVectorcallSlotCallFn(gt, t)
		} else {
			callFn = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				rel := AcquireGIL(ctx)
				defer rel()
				var npos int
				var kwDict val.Value
				if len(kwnames) > 0 {
					npos = len(args) - len(kwnames)
					d := val.NewDictVal(len(kwnames)).AsDict()
					for i, kw := range kwnames {
						d.Set(kw, args[npos+i])
					}
					kwDict = val.DictVal(d)
				} else {
					npos = len(args)
				}
				tup := val.NewTupleFromSlice(args[:npos])
				tupStub := val.ArenaBorrowStub(tup)
				var kwStub unsafe.Pointer
				if kwDict.IsDict() {
					kwStub = val.ArenaBorrowStub(kwDict)
				}
				res := cCallPtr3(cptr, val.ArenaBorrowStub(callable), tupStub, kwStub)
				if res == nil {
					pullErrorFromTstate(ctx)
					if ctx == nil || !ctx.HasException() {
						pyErrSetString(val.SystemErrorType, gt.Name+".__call__ returned NULL without setting an exception")
					}
					return val.NoneVal()
				}
				syncErrorFromTstate()
				return finishCResult(res, nil)
			}
		}
		gt.Slots.TpCall = callFn
		gt.Dict.Set(val.DunderCall, val.NewBuiltinFuncVal(gt.Name+".__call__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) == 0 {
				return val.RaiseTypeError(ctx, "__call__ missing self")
			}
			return callFn(ctx, args[0], args[1:], kwnames)
		}))
	}
	if cp := *(*unsafe.Pointer)(unsafe.Add(t, 136)); cp != nil {
		cptr := cp
		gt.Dict.Set(val.InternString("__str__"), val.NewBuiltinFuncVal(gt.Name+".__str__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return callCUnary(ctx, cptr, args[0])
		}))
	}
	if cp := *(*unsafe.Pointer)(unsafe.Add(t, 120)); cp != nil {
		cptr := cp
		gt.Dict.Set(val.InternString("__hash__"), val.NewBuiltinFuncVal(gt.Name+".__hash__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			rel := AcquireGIL(ctx)
			defer rel()
			h := cCallPtr1I64(cptr, val.ArenaBorrowStub(args[0]))
			if h == -1 {
				pullErrorFromTstate(ctx)
			}
			if ctx != nil && ctx.HasException() {
				return val.NoneVal()
			}
			return val.Int64Val(h)
		}))
	}
	if cp := *(*unsafe.Pointer)(unsafe.Add(t, 200)); cp != nil {
		installRichCompare(gt, cp)
	}
	if cp := *(*unsafe.Pointer)(unsafe.Add(t, 216)); cp != nil {
		cptr := cp
		iterFn := func(ctx *val.ExecContext, o val.Value) val.Value { return callCUnary(ctx, cptr, o) }
		gt.Slots.TpIter = iterFn
		gt.Dict.Set(val.DunderIter, val.NewBuiltinFuncVal(gt.Name+".__iter__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) == 0 {
				return val.RaiseTypeError(ctx, "__iter__ missing self")
			}
			return iterFn(ctx, args[0])
		}))
	}
	if cp := *(*unsafe.Pointer)(unsafe.Add(t, 224)); cp != nil {
		cptr := cp
		nextFn := func(ctx *val.ExecContext, o val.Value) (val.Value, val.IterStatus) {
			rel := AcquireGIL(ctx)
			defer rel()
			aStub := val.ArenaBorrowStub(o)
			var result unsafe.Pointer
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				result = cCallPtr1(cptr, aStub)
			}()
			if recovered != nil {
				if ev, ok := recovered.(val.Value); ok {
					if val.IsInstance(ev, val.StopIterationType) {
						return val.NoneVal(), val.IterExhausted
					}
					SetError(ev)
					return val.NoneVal(), val.IterError
				}
				return val.NoneVal(), val.IterError
			}
			if result == nil {
				pullErrorFromTstate(ctx)
				cur := CurrentContext()
				if cur != nil && cur.HasException() {
					exc := cur.ActiveException
					cur.ClearException()
					if val.IsInstance(exc, val.StopIterationType) {
						return val.NoneVal(), val.IterExhausted
					}
					cur.Raise(exc)
					return val.NoneVal(), val.IterError
				}
				// CPython tp_iternext contract: NULL with no exception set means exhausted.
				return val.NoneVal(), val.IterExhausted
			}
			syncErrorFromTstate()
			return finishCResult(result, nil), val.IterYielded
		}
		gt.Slots.TpIterNext = nextFn
		gt.Dict.Set(val.DunderNext, val.NewBuiltinFuncVal(gt.Name+".__next__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) == 0 {
				return val.RaiseTypeError(ctx, "__next__ missing self")
			}
			v, st := nextFn(ctx, args[0])
			if st == val.IterExhausted {
				ctx.Raise(val.NewException(val.StopIterationType, ""))
				return val.NoneVal()
			}
			return v
		}))
	}
}

func applyStaticNumberSequenceMapping(gt *val.PyType, t unsafe.Pointer) {
	numPtr := *(*unsafe.Pointer)(unsafe.Add(t, 96))
	if numPtr != nil {
		// offsets in 8-byte words.
		applyNumberMethods(gt, numPtr)
	}
	seqPtr := *(*unsafe.Pointer)(unsafe.Add(t, 104))
	if seqPtr != nil {
		applySequenceMethods(gt, seqPtr)
	}
	mapPtr := *(*unsafe.Pointer)(unsafe.Add(t, 112))
	if mapPtr != nil {
		applyMappingMethods(gt, mapPtr)
	}
	bufPtr := *(*unsafe.Pointer)(unsafe.Add(t, 160))
	if bufPtr != nil {
		getPtr := *(*unsafe.Pointer)(bufPtr)
		if getPtr != nil {
			gt.Native.AsBuffer = getPtr
			releasePtr := *(*unsafe.Pointer)(unsafe.Add(bufPtr, 8))
			_ = releasePtr
			gt.Slots.TpAsBuffer = makeCBufferSlot(getPtr, gt.Native)
		}
	}
}

// callCTernaryPow invokes a C nb_power / nb_inplace_power ternaryfunc, passing
// a non-NULL Py_None stub when the modulus argument is omitted or None (matching CPython).
func callCTernaryPow(ctx *val.ExecContext, cptr unsafe.Pointer, a, b, c val.Value) val.Value {
	rel := AcquireGIL(ctx)
	defer rel()
	aStub := val.ArenaToStub(a)
	bStub := val.ArenaToStub(b)
	cStub := val.ArenaToStub(c)
	defer _Py_DecRef(aStub)
	defer _Py_DecRef(bStub)
	defer _Py_DecRef(cStub)
	res := cCallPtr3(cptr, aStub, bStub, cStub)
	if res == nil {
		pullErrorFromTstate(ctx)
		return val.NoneVal()
	}
	syncErrorFromTstate()
	return finishCResult(res, nil)
}

func applyNumberMethods(gt *val.PyType, num unsafe.Pointer) {
	get := func(idx int) unsafe.Pointer {
		return *(*unsafe.Pointer)(unsafe.Add(num, idx*8))
	}
	if p := get(8); p != nil {
		cptr := p
		gt.Slots.NbAbs = func(ctx *val.ExecContext, a val.Value) val.Value { return callCUnary(ctx, cptr, a) }
		gt.Dict.Set(val.InternString("__abs__"), val.NewBuiltinFuncVal(gt.Name+".__abs__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return callCUnary(ctx, cptr, args[0])
		}))
	}
	if p := get(9); p != nil {
		cptr := p
		gt.Dict.Set(val.InternString("__bool__"), val.NewBuiltinFuncVal(gt.Name+".__bool__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			rel := AcquireGIL(ctx)
			defer rel()
			aStub := val.ArenaToStub(args[0])
			defer _Py_DecRef(aStub)
			r := cCallPtr1I32(cptr, aStub)
			return val.BoolVal(r != 0)
		}))
	}
	if p := get(19); p != nil { // nb_inplace_add
		cptr := p
		if _, exists := gt.Dict.Get(val.InternString("__iadd__")); !exists {
			gt.Dict.Set(val.InternString("__iadd__"), val.NewBuiltinFuncVal(gt.Name+".__iadd__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCBinary(ctx, cptr, args[0], args[1])
			}))
		}
	}
	setBinPair := func(idx int, fwd, rev string) {
		if p := get(idx); p != nil {
			cptr := p
			gt.Dict.Set(val.InternString(fwd), val.NewBuiltinFuncVal(gt.Name+"."+fwd, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCBinary(ctx, cptr, args[0], args[1])
			}))
			if rev != "" {
				gt.Dict.Set(val.InternString(rev), val.NewBuiltinFuncVal(gt.Name+"."+rev, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
					return callCBinary(ctx, cptr, args[1], args[0])
				}))
			}
		}
	}
	setBin := func(idx int, name string) { setBinPair(idx, name, "") }
	setUn := func(idx int, name string) {
		if p := get(idx); p != nil {
			cptr := p
			gt.Dict.Set(val.InternString(name), val.NewBuiltinFuncVal(gt.Name+"."+name, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCUnary(ctx, cptr, args[0])
			}))
		}
	}
	setBinPair(0, "__add__", "__radd__")
	setBinPair(1, "__sub__", "__rsub__")
	setBinPair(2, "__mul__", "__rmul__")
	setBinPair(3, "__mod__", "__rmod__")
	setBinPair(4, "__divmod__", "__rdivmod__")
	setBinPair(11, "__lshift__", "__rlshift__")
	setBinPair(12, "__rshift__", "__rrshift__")
	setBinPair(13, "__and__", "__rand__")
	setBinPair(14, "__xor__", "__rxor__")
	setBinPair(15, "__or__", "__ror__")
	setBinPair(29, "__floordiv__", "__rfloordiv__")
	setBinPair(30, "__truediv__", "__rtruediv__")
	setBinPair(34, "__matmul__", "__rmatmul__")
	setBin(20, "__isub__")
	setBin(21, "__imul__")
	setBin(22, "__imod__")
	setBin(24, "__ilshift__")
	setBin(25, "__irshift__")
	setBin(26, "__iand__")
	setBin(27, "__ixor__")
	setBin(28, "__ior__")
	setBin(31, "__ifloordiv__")
	setBin(32, "__itruediv__")
	setBin(35, "__imatmul__")
	setUn(6, "__neg__")
	setUn(7, "__pos__")
	setUn(10, "__invert__")
	if p := get(5); p != nil { // nb_power
		cptr := p
		gt.Dict.Set(val.InternString("__pow__"), val.NewBuiltinFuncVal(gt.Name+".__pow__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			mod := val.NoneVal()
			if len(args) >= 3 && args[2].HeaderPtr() != nil {
				mod = args[2]
			}
			return callCTernaryPow(ctx, cptr, args[0], args[1], mod)
		}))
	}
	if p := get(5); p != nil { // nb_power reflected
		cptr := p
		gt.Dict.Set(val.InternString("__rpow__"), val.NewBuiltinFuncVal(gt.Name+".__rpow__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			mod := val.NoneVal()
			if len(args) >= 3 && args[2].HeaderPtr() != nil {
				mod = args[2]
			}
			return callCTernaryPow(ctx, cptr, args[1], args[0], mod)
		}))
	}
	if p := get(23); p != nil { // nb_inplace_power
		cptr := p
		gt.Dict.Set(val.InternString("__ipow__"), val.NewBuiltinFuncVal(gt.Name+".__ipow__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			mod := val.NoneVal()
			if len(args) >= 3 && args[2].HeaderPtr() != nil {
				mod = args[2]
			}
			return callCTernaryPow(ctx, cptr, args[0], args[1], mod)
		}))
	}
	if p := get(16); p != nil { // nb_int
		cptr := p
		gt.Dict.Set(val.InternString("__int__"), val.NewBuiltinFuncVal(gt.Name+".__int__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) == 0 {
				return val.NoneVal()
			}
			return callCUnaryNewRef(ctx, cptr, args[0])
		}))
	}
	if p := get(33); p != nil { // nb_index
		cptr := p
		gt.Dict.Set(val.InternString("__index__"), val.NewBuiltinFuncVal(gt.Name+".__index__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) == 0 {
				return val.NoneVal()
			}
			return callCUnaryNewRef(ctx, cptr, args[0])
		}))
	}
	if p := get(18); p != nil { // nb_float
		cptr := p
		gt.Dict.Set(val.InternString("__float__"), val.NewBuiltinFuncVal(gt.Name+".__float__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) == 0 {
				return val.NoneVal()
			}
			return callCUnaryNewRef(ctx, cptr, args[0])
		}))
	}
}

func applySequenceMethods(gt *val.PyType, seq unsafe.Pointer) {
	get := func(idx int) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Add(seq, idx*8)) }
	if p := get(0); p != nil { // sq_length
		cptr := p
		sqLen := func(ctx *val.ExecContext, a val.Value) int64 {
			rel := AcquireGIL(ctx)
			defer rel()
			aStub := val.ArenaToStub(a)
			defer _Py_DecRef(aStub)
			res := cCallPtr1I64(cptr, aStub)
			if res < 0 {
				pullErrorFromTstate(ctx)
				return -1
			}
			syncErrorFromTstate()
			return res
		}
		gt.Slots.SqLen = sqLen
		gt.Dict.Set(val.InternString("__len__"), val.NewBuiltinFuncVal(gt.Name+".__len__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.Int64Val(sqLen(ctx, args[0]))
		}))
	}
	if p := get(3); p != nil { // sq_item
		cptr := p
		sqItem := func(ctx *val.ExecContext, a, b val.Value) val.Value {
			rel := AcquireGIL(ctx)
			defer rel()
			aStub := val.ArenaToStub(a)
			defer _Py_DecRef(aStub)
			r := cCallPtrI64Ptr(cptr, aStub, b.AsInt64())
			if r == nil {
				pullErrorFromTstate(ctx)
				if ctx == nil || !ctx.HasException() {
					pyErrSetString(val.SystemErrorType, gt.Name+".__getitem__ returned NULL without setting an exception")
				}
				return val.NoneVal()
			}
			syncErrorFromTstate()
			return finishCResult(r, nil)
		}
		gt.Slots.SqItem = sqItem
		if _, exists := gt.Dict.Get(val.DunderGetItem); !exists {
			gt.Dict.Set(val.DunderGetItem, val.NewBuiltinFuncVal(gt.Name+".__getitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return sqItem(ctx, args[0], args[1])
			}))
		}
	}
	if p := get(5); p != nil { // sq_ass_item
		cptr := p
		sqAssItem := func(ctx *val.ExecContext, a, b, c val.Value) val.Value {
			rel := AcquireGIL(ctx)
			defer rel()
			aStub := val.ArenaToStub(a)
			defer _Py_DecRef(aStub)
			var vs unsafe.Pointer
			if !c.IsNone() && c.HeaderPtr() != nil {
				vs = val.ArenaToStub(c)
				defer _Py_DecRef(vs)
			}
			ret := cCallPtrI64PtrI32(cptr, aStub, b.AsInt64(), vs)
			if ret < 0 {
				pullErrorFromTstate(ctx)
				return val.NoneVal()
			}
			syncErrorFromTstate()
			return val.NoneVal()
		}
		gt.Slots.SqAssItem = sqAssItem
		if _, exists := gt.Dict.Get(val.DunderSetItem); !exists {
			gt.Dict.Set(val.DunderSetItem, val.NewBuiltinFuncVal(gt.Name+".__setitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				sqAssItem(ctx, args[0], args[1], args[2])
				return val.NoneVal()
			}))
		}
	}
	if p := get(1); p != nil { // sq_concat
		cptr := p
		gt.Dict.Set(val.InternString("__concat__"), val.NewBuiltinFuncVal(gt.Name+".sq_concat", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return callCBinary(ctx, cptr, args[0], args[1])
		}))
	}
	if p := get(8); p != nil { // sq_inplace_concat
		cptr := p
		if _, exists := gt.Dict.Get(val.InternString("__iadd__")); !exists {
			gt.Dict.Set(val.InternString("__iadd__"), val.NewBuiltinFuncVal(gt.Name+".__iadd__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				return callCBinary(ctx, cptr, args[0], args[1])
			}))
		}
	}
	if p := get(7); p != nil { // sq_contains
		cptr := p
		gt.Dict.Set(val.InternString("__contains__"), val.NewBuiltinFuncVal(gt.Name+".__contains__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			rel := AcquireGIL(ctx)
			defer rel()
			aStub := val.ArenaToStub(args[0])
			bStub := val.ArenaToStub(args[1])
			defer _Py_DecRef(aStub)
			defer _Py_DecRef(bStub)
			r := cCallPtr2I32(cptr, aStub, bStub)
			if r < 0 {
				pullErrorFromTstate(ctx)
				return val.BoolVal(false)
			}
			syncErrorFromTstate()
			return val.BoolVal(r != 0)
		}))
	}
}

func applyMappingMethods(gt *val.PyType, mp unsafe.Pointer) {
	get := func(idx int) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Add(mp, idx*8)) }
	if p := get(0); p != nil {
		cptr := p
		gt.Native.CMpLength = cptr
		gt.Slots.SqLen = func(ctx *val.ExecContext, a val.Value) int64 {
			rel := AcquireGIL(ctx)
			defer rel()
			return cCallPtr1I64(cptr, val.ArenaBorrowStub(a))
		}
	}
	if p := get(1); p != nil {
		cptr := p
		gt.Native.CMpSubscript = cptr
		gt.Slots.MpSubscript = func(ctx *val.ExecContext, a, b val.Value) val.Value { return callCBinary(ctx, cptr, a, b) }
		gt.Dict.Set(val.InternString("__getitem__"), val.NewBuiltinFuncVal(gt.Name+".__getitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return callCBinary(ctx, cptr, args[0], args[1])
		}))
	}
	if p := get(2); p != nil {
		cptr := p
		gt.Native.CMpAssSubscript = cptr
		mpAss := func(ctx *val.ExecContext, a, b, c val.Value) val.Value {
			rel := AcquireGIL(ctx)
			defer rel()
			aStub := val.ArenaToStub(a)
			bStub := val.ArenaToStub(b)
			defer _Py_DecRef(aStub)
			defer _Py_DecRef(bStub)
			var vs unsafe.Pointer
			if c != (val.Value{}) {
				vs = val.ArenaToStub(c)
				defer _Py_DecRef(vs)
			}
			cCallPtr3I32(cptr, aStub, bStub, vs)
			return val.NoneVal()
		}
		gt.Slots.MpAssSubscript = mpAss
		gt.Dict.Set(val.InternString("__setitem__"), val.NewBuiltinFuncVal(gt.Name+".__setitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			mpAss(ctx, args[0], args[1], args[2])
			return val.NoneVal()
		}))
		gt.Dict.Set(val.InternString("__delitem__"), val.NewBuiltinFuncVal(gt.Name+".__delitem__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			mpAss(ctx, args[0], args[1], val.Value{})
			return val.NoneVal()
		}))
	}
}

var (
	typeNewCallbacks       sync.Map // *val.PyType -> uintptr per-owner tp_new callback
	genericTpCallbacksOnce sync.Once
	genericTpAllocCb       uintptr
	genericTpFreeCb        uintptr
	genericTpNewCb         uintptr
	genericTpInitCb        uintptr
	genericTpDeallocCb     uintptr
	genericTpReprCb        uintptr
	genericTpStrCb         uintptr
	genericTpHashCb        uintptr
	genericTpIterNextCb    uintptr
	genericTpDescrGetCb    uintptr
)

// tpNewCallbackFor returns a tp_new callback that enforces CPython's subtype
// rule for builtin base types: calling Base.tp_new(cls, ...) must reject cls
// that is not a subclass of Base. A shared generic callback cannot know which
// base type's slot was invoked, so non-heap Go builtin types get a per-type
// closure capturing the owner type.
func tpNewCallbackFor(t *val.PyType) uintptr {
	if t == nil || t.Native != nil || (t.Flags&val.FlagHeapType) != 0 {
		return genericTpNewCb
	}
	if cb, ok := typeNewCallbacks.Load(t); ok {
		return cb.(uintptr)
	}
	owner := t
	cb := dynload.NewCallback(func(typ, args, kwargs unsafe.Pointer) unsafe.Pointer {
		requested := val.ArenaTypeFromShadow(typ)
		if requested == nil {
			if v := val.ArenaFromStub(typ); v.IsType() {
				requested = v.AsType()
			}
		}
		if requested == nil || !val.IsSubclass(requested, owner) {
			name := "?"
			if requested != nil {
				name = requested.Name
			}
			pyErrSetString(val.TypeErrorType, owner.Name+".__new__("+name+"): "+name+" is not a subtype of "+owner.Name)
			return nil
		}
		return goTpNew(typ, args, kwargs)
	})
	actual, _ := typeNewCallbacks.LoadOrStore(t, cb)
	return actual.(uintptr)
}

func ensureGenericTpCallbacks() {
	genericTpCallbacksOnce.Do(func() {
		genericTpAllocCb,
			genericTpFreeCb,
			genericTpNewCb,
			genericTpInitCb,
			genericTpDeallocCb,
			genericTpReprCb,
			genericTpStrCb,
			genericTpHashCb,
			genericTpIterNextCb,
			genericTpDescrGetCb = initGenericTpCallbackPtrs()
		val.ShadowDefaultTpAlloc.Store(genericTpAllocCb)
		val.ShadowDefaultTpFree.Store(genericTpFreeCb)
		val.ShadowDefaultTpNew.Store(genericTpNewCb)
		val.ShadowDefaultTpInit.Store(genericTpInitCb)
		val.ShadowDefaultTpDealloc.Store(genericTpDeallocCb)
	})
}

func goTpIterNext(iter unsafe.Pointer) unsafe.Pointer {
	var item unsafe.Pointer
	if PyIter_NextItem(iter, unsafe.Pointer(&item)) == 1 {
		return item
	}
	return nil
}

var (
	shadowMpSubscriptOnce sync.Once
	shadowMpSubscriptTbl  unsafe.Pointer
)

func ensureShadowMpSubscriptTable() unsafe.Pointer {
	shadowMpSubscriptOnce.Do(func() {
		tbl := val.ArenaAllocBytes(24)
		mpSub := dynload.NewCallback(PyObject_GetItem)
		*(*uintptr)(unsafe.Add(tbl, 8)) = mpSub
		shadowMpSubscriptTbl = tbl
	})
	return shadowMpSubscriptTbl
}

func populateShadowTypeSlotsOnly(t *val.PyType) {
	blk := val.ArenaShadowType(t)
	if blk == nil {
		return
	}
	populateShadowTypeSlotPtrs(t, blk)
}

func populateShadowTypeCallbacks(t *val.PyType) {
	blk := val.ArenaShadowType(t)
	if blk == nil {
		return
	}
	populateShadowTypeSlotPtrs(t, blk)
	populateTypeMetaFields(t, blk)
}

func populateShadowTypeSlotPtrs(t *val.PyType, blk unsafe.Pointer) {
	ensureGenericTpCallbacks()
	// Ensure tp_alloc/tp_free/tp_new/tp_init/tp_dealloc/tp_repr/tp_str in shadow block point at Go callbacks.
	// Offsets: tp_alloc 304, tp_free 320, tp_new 312, tp_init 296, tp_dealloc 48, tp_repr 88, tp_str 136.
	// Only set if currently nil (preserve C-provided values).
	setIfNil := func(off int, cb uintptr) {
		if *(*uintptr)(unsafe.Add(blk, off)) == 0 {
			*(*uintptr)(unsafe.Add(blk, off)) = cb
		}
	}
	setIfNil(304, genericTpAllocCb)
	setIfNil(88, genericTpReprCb)
	setIfNil(120, genericTpHashCb)
	setIfNil(136, genericTpStrCb)
	setIfNil(320, genericTpFreeCb)
	if curNew := *(*uintptr)(unsafe.Add(blk, 312)); curNew == 0 || curNew == genericTpNewCb {
		var inhNew unsafe.Pointer
		if t.Native != nil && t.Native.CNew != nil {
			inhNew = t.Native.CNew
		} else {
			for _, b := range t.MRO[1:] {
				if b != nil && b.Native != nil && b.Native.CNew != nil {
					inhNew = b.Native.CNew
					break
				}
			}
		}
		if inhNew != nil {
			storeCPtr(unsafe.Add(blk, 312), inhNew)
		}
	}
	setIfNil(312, tpNewCallbackFor(t))
	if curInit := *(*uintptr)(unsafe.Add(blk, 296)); curInit == 0 || curInit == genericTpInitCb {
		var inhInit unsafe.Pointer
		if t.Native != nil && t.Native.CInit != nil {
			inhInit = t.Native.CInit
		} else if _, hasPyInit := t.Dict.Get(val.DunderInit); !hasPyInit {
			for _, b := range t.MRO[1:] {
				if b != nil && b.Native != nil && b.Native.CInit != nil {
					inhInit = b.Native.CInit
					break
				}
			}
		}
		if inhInit != nil {
			storeCPtr(unsafe.Add(blk, 296), inhInit)
		}
	}
	setIfNil(296, genericTpInitCb)
	setIfNil(48, genericTpDeallocCb)
	if t == val.FunctionType || t == val.BuiltinFuncType || t.Dict != nil {
		hasGet := t == val.FunctionType || t == val.BuiltinFuncType
		if !hasGet && t.Dict != nil {
			_, hasGet = t.Dict.Get(val.InternString("__get__"))
		}
		if hasGet {
			setIfNil(272, genericTpDescrGetCb)
		}
	}
	if t.Slots.TpIterNext != nil || t == val.IterType {
		setIfNil(224, genericTpIterNextCb)
	} else if t.Dict != nil {
		if _, ok := t.Dict.Get(val.InternString("__next__")); ok {
			setIfNil(224, genericTpIterNextCb)
		}
	}
	if *(*unsafe.Pointer)(unsafe.Add(blk, 112)) == nil {
		hasGetItem := t.Slots.MpSubscript != nil
		if !hasGetItem {
			_, _, hasGetItem = t.LookupMRO(val.DunderGetItem)
		}
		if hasGetItem {
			storeCPtr(unsafe.Add(blk, 112), ensureShadowMpSubscriptTable())
		}
	}
	if *(*unsafe.Pointer)(unsafe.Add(blk, 8)) == nil {
		if mt := val.ArenaShadowType(val.TypeType); mt != nil && t != val.TypeType {
			storeCPtr(unsafe.Add(blk, 8), mt)
		}
	}
	// Use the Go type's layout and any explicit C size, even below the shadow
	// default. Otherwise retain the existing builtin values.
	existingBS := int(*(*int64)(unsafe.Add(blk, 32)))
	eff, hasExplicit := val.ExplicitTypeBasicsize(t)
	if !hasExplicit {
		eff = existingBS
	}
	if t == val.TypeType && eff < 944 {
		eff = 944
	}
	if eff < 16 {
		eff = 16
	}
	*(*int64)(unsafe.Add(blk, 32)) = int64(eff)
	existingIS := int(*(*int64)(unsafe.Add(blk, 40)))
	item := t.Itemsize
	if t == val.TypeType && item == 0 {
		item = 40
	}
	if item < existingIS {
		item = existingIS
	}
	*(*int64)(unsafe.Add(blk, 40)) = int64(item)
}

const pyTPFlagsReady uint64 = 1 << 12           // Py_TPFLAGS_READY (0x1000)
const pyTPFlagsBaseExcSubclass uint64 = 1 << 30 // Py_TPFLAGS_BASE_EXC_SUBCLASS (0x40000000)
const pyTPFlagsTypeSubclass uint64 = 1 << 31    // Py_TPFLAGS_TYPE_SUBCLASS (0x80000000)

func populateTypeMetaFields(t *val.PyType, blk unsafe.Pointer) {
	if t == nil || blk == nil {
		return
	}
	// tp_dict @264
	if *(*unsafe.Pointer)(unsafe.Add(blk, 264)) == nil && t.Dict != nil {
		storeCPtr(unsafe.Add(blk, 264), val.ArenaBorrowStub(val.ObjectVal(&t.Dict.Header)))
	}
	// tp_base @256
	if *(*unsafe.Pointer)(unsafe.Add(blk, 256)) == nil && len(t.Bases) > 0 && t.Bases[0] != nil {
		storeCPtr(unsafe.Add(blk, 256), val.ArenaShadowType(t.Bases[0]))
	}
	// tp_bases @336
	if *(*unsafe.Pointer)(unsafe.Add(blk, 336)) == nil {
		var baseVals []val.Value
		for _, b := range t.Bases {
			if b != nil {
				baseVals = append(baseVals, val.TypeVal(b))
			}
		}
		if len(baseVals) == 0 && t != val.ObjectType && val.ObjectType != nil {
			baseVals = []val.Value{val.TypeVal(val.ObjectType)}
		}
		storeCPtr(unsafe.Add(blk, 336), val.ArenaBorrowStub(val.NewTupleVal(baseVals...)))
	}
	// tp_base @256
	if *(*unsafe.Pointer)(unsafe.Add(blk, 256)) == nil && t != val.ObjectType {
		var base *val.PyType
		if len(t.Bases) > 0 && t.Bases[0] != nil {
			base = t.Bases[0]
		} else if val.ObjectType != nil {
			base = val.ObjectType
		}
		if base != nil {
			storeCPtr(unsafe.Add(blk, 256), val.ArenaShadowType(base))
		}
	}
	// tp_mro @344
	if *(*unsafe.Pointer)(unsafe.Add(blk, 344)) == nil {
		var mroVals []val.Value
		for _, m := range t.MRO {
			if m != nil {
				mroVals = append(mroVals, val.TypeVal(m))
			}
		}
		if len(mroVals) == 0 {
			mroVals = []val.Value{val.TypeVal(t)}
		}
		storeCPtr(unsafe.Add(blk, 344), val.ArenaBorrowStub(val.NewTupleVal(mroVals...)))
	}
	// tp_flags @168: ensure Py_TPFLAGS_READY and propagate subclass flags.
	flags := *(*uint64)(unsafe.Add(blk, 168)) | pyTPFlagsReady
	if t == val.BaseExceptionType || slices.Contains(t.MRO, val.BaseExceptionType) {
		flags |= pyTPFlagsBaseExcSubclass
	}
	if t == val.TypeType || slices.Contains(t.MRO, val.TypeType) {
		flags |= pyTPFlagsTypeSubclass
	}
	*(*uint64)(unsafe.Add(blk, 168)) = flags
}

func goTpDescrGet(descr, obj, typ unsafe.Pointer) unsafe.Pointer {
	if descr == nil {
		return nil
	}
	d := val.ArenaFromStub(descr)
	var o, tp val.Value
	if obj != nil {
		o = val.ArenaFromStub(obj)
	} else {
		o = val.NoneVal()
	}
	if typ != nil {
		tp = val.ArenaFromStub(typ)
	} else {
		tp = val.NoneVal()
	}
	if d.IsFunction() || d.IsBuiltinFunc() || d.Type() == val.FunctionType || d.Type() == val.BuiltinFuncType {
		if obj == nil {
			return val.ArenaToStub(d)
		}
		return val.ArenaToStub(val.NewBoundMethodVal(o, d))
	}
	if d.Type() != nil && d.Type().Dict != nil {
		if getFn, ok := d.Type().Dict.Get(val.InternString("__get__")); ok {
			if ctx := CurrentContext(); ctx != nil {
				res := ctx.Call(getFn, []val.Value{d, o, tp}, nil)
				if ctx.HasException() {
					return nil
				}
				return val.ArenaToStub(res)
			}
		}
	}
	return val.ArenaToStub(d)
}

func goTpAlloc(typ unsafe.Pointer, nitems int64) unsafe.Pointer {
	if typ == nil {
		return nil
	}
	t := val.ArenaTypeFromShadow(typ)
	if t == nil {
		if v := val.ArenaFromStub(typ); v.IsType() {
			t = v.AsType()
		}
	}
	if t == nil {
		if PyType_Ready(typ) == 0 {
			t = val.ArenaTypeFromShadow(typ)
		}
	}
	if t == nil {
		return nil
	}
	// Allocate a new instance; for heap types this allocates the arena payload eagerly.
	// For C types with Python subclass, NewInstanceOfType returns PyCInstance.
	v := val.NewInstanceOfType(t)
	if nitems > 0 {
		return val.AllocCInstanceVarStub(v, nitems)
	}
	return val.AllocCInstanceStub(v)
}

func goTpFree(p unsafe.Pointer) {
	if p == nil {
		return
	}
	// Free is called by tp_dealloc after C cleanup; arena block is append-only so leak the block.
	// Still clear reverse mapping so a subsequent FromStub on the stale pointer does not alias.
	// No-op: actual handle freeing happens in _Py_Dealloc path.
}

func goTpNew(typ unsafe.Pointer, args, kwargs unsafe.Pointer) unsafe.Pointer {
	// Generic new: allocate instance without calling __init__.
	t := val.ArenaTypeFromShadow(typ)
	if t == nil {
		return nil
	}
	if t == val.StrType || val.IsSubclass(t, val.StrType) {
		s := ""
		if args != nil {
			av := val.ArenaFromStub(args)
			if av.IsTuple() && len(av.AsTuple().Items) > 0 {
				arg0 := av.AsTuple().Items[0]
				if arg0.IsAnyString() {
					s = arg0.AsString()
				} else if sp := PyObject_Str(val.ArenaBorrowStub(arg0)); sp != nil {
					sv := val.ArenaFromStub(sp)
					if sv.IsAnyString() {
						s = sv.AsString()
					}
					_Py_DecRef(sp)
				}
			}
		}
		if t == val.StrType {
			return val.ArenaToStub(val.NewStringVal(s))
		}
		return val.ArenaAllocUnicodeSubclassStub(t, s)
	}
	if t == val.FloatType || val.IsSubclass(t, val.FloatType) {
		if kwargs != nil {
			kv := val.ArenaFromStub(kwargs)
			if kv.IsDict() && kv.AsDict().Len() > 0 {
				pyErrSetTypeError("float() takes no keyword arguments")
				return nil
			}
		}
		f := 0.0
		if args != nil {
			av := val.ArenaFromStub(args)
			if !av.IsTuple() {
				pyErrSetTypeError("float() argument list must be a tuple")
				return nil
			}
			items := av.AsTuple().Items
			if len(items) > 1 {
				pyErrSetTypeError("float expected at most 1 argument")
				return nil
			}
			if len(items) == 1 {
				arg0 := items[0]
				switch {
				case arg0.IsFloat64():
					f = arg0.AsFloat64()
				case arg0.IsInt64() || arg0.IsBool():
					f = float64(arg0.AsInt64())
				case arg0.IsAnyString():
					parsed, err := parseFloatString(arg0.AsString())
					if err != nil {
						pyErrSetValueError("could not convert string to float: " + arg0.AsString())
						return nil
					}
					f = parsed
				default:
					argStub := val.ArenaToStub(arg0)
					if argStub == nil {
						return nil
					}
					PyFloat_AsDoublePtr(argStub, unsafe.Pointer(&f))
					_Py_DecRef(argStub)
					if HasError() {
						return nil
					}
				}
			}
		}
		if t == val.FloatType {
			return val.ArenaToStub(val.Float64Val(f))
		}
		return val.ArenaAllocFloatSubclassStub(t, f)
	}
	if val.DateTimeNewHook != nil && val.IsDateTimeSubclass(t) {
		ctx := CurrentContext()
		var argVals []val.Value
		if args != nil {
			av := val.ArenaFromStub(args)
			if av.IsTuple() {
				argVals = av.AsTuple().Items
			}
		}
		var kwnames []val.Value
		if kwargs != nil {
			kv := val.ArenaFromStub(kwargs)
			if kv.IsDict() {
				d := kv.AsDict()
				if n := d.Len(); n > 0 {
					pos := make([]val.Value, len(argVals), len(argVals)+n)
					copy(pos, argVals)
					kwnames = make([]val.Value, 0, n)
					for _, it := range d.Items() {
						kwnames = append(kwnames, it.Key)
						pos = append(pos, it.Value)
					}
					argVals = pos
				}
			}
		}
		res, ok := val.DateTimeNewHook(ctx, t, argVals, kwnames)
		if ctx != nil && ctx.HasException() {
			SetError(ctx.ActiveException)
			ctx.ClearException()
			return nil
		}
		if ok {
			return val.ArenaToStub(res)
		}
	}
	v := val.NewInstanceOfType(t)
	return val.AllocCInstanceStub(v)
}

func parseFloatString(s string) (float64, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0, errors.New("empty string")
	}
	return strconv.ParseFloat(trimmed, 64)
}

func goTpInit(self, args, kwargs unsafe.Pointer) int32 {
	// Generic init: no-op success.
	return 0
}

func goTpDealloc(self unsafe.Pointer) {
	if self == nil {
		return
	}
	v := val.ArenaFromStub(self)
	if v.HeaderPtr() != nil {
		if t := v.Type(); t != nil && t.Native != nil && t.Native.CDealloc != nil {
			cptr := t.Native.CDealloc
			// direct Cgo call helper
			// Avoid infinite recursion if C dealloc calls Py_XDECREF(self) -> _Py_Dealloc -> goTpDealloc.
			// Mark guard via DeallocCalled check in CDeallocHook; here just call directly.
			func() {
				defer func() { _ = recover() }()
				cCallPtr1Void(cptr, self)
			}()
		}
	}
	// Free payload: arena block is leaked (append-only); _Py_Dealloc path also frees handle.
}

// --- Buffer C-API (PEP 3118 bridging) ---

type bufferPin struct {
	pinner     *val.PinnerState
	shape      []int64
	strides    []int64
	suboffsets []int64
	format     []byte // NUL-terminated
	bufPtr     uintptr
	// Off-heap Py_buffer for C-buffer providers (kept alive until Release).
	cView    []byte
	cViewPtr uintptr
	objStub  uintptr
	// Off-heap metadata block (format/shape/strides/suboffsets) exposed to C.
	offheap     uintptr
	offheapSize int
	id          uintptr
	// keepAlive holds a Go value that owns the exported storage, for example
	// the memoryview returned by a PEP 688 __buffer__ hook. It is dropped when
	// the view is released.
	keepAlive val.Value
	// release runs the provider's release hook when the view is released.
	release func()
}

var (
	bufMu        sync.Mutex
	liveBuffers  = make(map[uintptr]*bufferPin)
	nextBufferID atomic.Uintptr
)

func allocBufferMetadata(format string, shape, strides, suboffsets []int64) (off unsafe.Pointer, size int, fmtPtr, shapePtr, stridesPtr, subPtr unsafe.Pointer) {
	fmtBytes := append([]byte(format), 0)
	fmtLen := (len(fmtBytes) + 7) &^ 7
	shapeLen := len(shape) * 8
	stridesLen := len(strides) * 8
	subLen := len(suboffsets) * 8
	size = fmtLen + shapeLen + stridesLen + subLen
	if size == 0 {
		size = 8
	}
	off = val.AllocOffHeap(size)
	buf := unsafe.Slice((*byte)(off), size)
	copy(buf, fmtBytes)
	fmtPtr = off
	if len(shape) > 0 {
		shapePtr = unsafe.Add(off, fmtLen)
		copy(unsafe.Slice((*int64)(shapePtr), len(shape)), shape)
	}
	if len(strides) > 0 {
		stridesPtr = unsafe.Add(off, fmtLen+shapeLen)
		copy(unsafe.Slice((*int64)(stridesPtr), len(strides)), strides)
	}
	if len(suboffsets) > 0 {
		subPtr = unsafe.Add(off, fmtLen+shapeLen+stridesLen)
		copy(unsafe.Slice((*int64)(subPtr), len(suboffsets)), suboffsets)
	}
	return
}

// PyObject_GetBuffer marshals Go PyBuffer to C Py_buffer (80 bytes, stable ABI).
func PyObject_GetBuffer(obj unsafe.Pointer, view unsafe.Pointer, flags int32) int32 {
	if obj == nil || view == nil {
		pyErrSetString(val.RuntimeErrorType, "PyObject_GetBuffer called with NULL")
		return -1
	}
	v := val.ArenaFromStub(obj)
	tp := v.Type()
	if tp == nil {
		pyErrSetString(val.TypeErrorType, "object does not support buffer protocol")
		return -1
	}
	// PEP 688: a type may define __buffer__ to expose a buffer that differs
	// from the object's own storage. CPython consults the hook before the
	// buffer protocol slots.
	if handled, rc := getBufferViaBufferHook(v, view, int(flags)); handled {
		return rc
	}
	if tp.Slots.TpAsBuffer == nil {
		pyErrSetString(val.TypeErrorType, "object does not support buffer protocol: "+tp.Name)
		return -1
	}
	var pybuf val.PyBuffer
	if err := tp.Slots.TpAsBuffer(nil, v, &pybuf, int(flags)); err != nil {
		pyErrSetString(val.BufferErrorType, err.Error())
		return -1
	}
	return publishBuffer(v, val.Value{}, &pybuf, view, int(flags))
}

// getBufferViaBufferHook implements the PEP 688 __buffer__ protocol. It
// reports whether the hook was consulted and used.
func getBufferViaBufferHook(obj val.Value, view unsafe.Pointer, flags int) (bool, int32) {
	ctx := CurrentContext()
	if ctx == nil {
		return false, 0
	}
	tp := obj.Type()
	if tp == nil {
		return false, 0
	}
	name := val.InternString("__buffer__")
	// Special lookup: only a type may define __buffer__, so an instance
	// attribute of the same name must not shadow it.
	hook, ok := val.LookupAttrOptional(ctx, val.TypeVal(tp), name)
	if !ok || hook.IsNone() {
		// The class may live on the far side of a bridge, where the type is
		// only a mirror and the type-level lookup cannot see the hook. Fall
		// back to the instance, whose attribute lookup is forwarded.
		hook, ok = val.LookupAttrOptional(ctx, obj, name)
		if !ok || hook.IsNone() {
			return false, 0
		}
	}
	// Call through the instance so the method is bound exactly the way a
	// Python-level call would bind it.
	bound, ok := val.LookupAttrOptional(ctx, obj, name)
	if !ok || bound.IsNone() {
		bound = hook
	}
	var result val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		result = ctx.Call(bound, []val.Value{val.Int64Val(int64(flags))}, nil)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetString(val.RuntimeErrorType, "__buffer__ call failed")
		}
		return true, -1
	}
	if ctx.HasException() {
		return true, -1
	}
	if !result.IsMemoryView() {
		pyErrSetString(val.TypeErrorType, "__buffer__ returned non-memoryview object")
		return true, -1
	}
	var pybuf val.PyBuffer
	if err := result.AsMemoryView().GetBuffer(ctx, &pybuf, flags); err != nil {
		pyErrSetString(val.BufferErrorType, err.Error())
		return true, -1
	}
	// The memoryview produced by __buffer__ owns the exported storage, so it
	// has to stay alive until the C side releases the view.
	return true, publishBuffer(obj, result, &pybuf, view, flags)
}

// publishBuffer writes a Go buffer view into the C Py_buffer and registers the
// view so that PyBuffer_Release can undo it. keepAlive, when it is not the
// zero value, owns the exported storage and is dropped on release.
func publishBuffer(owner val.Value, keepAlive val.Value, pybuf *val.PyBuffer, view unsafe.Pointer, flags int) int32 {
	pin := &bufferPin{
		pinner:    &val.PinnerState{},
		bufPtr:    0,
		objStub:   cPtrAddr(val.ArenaToStub(owner)), // owned ref; released on PyBuffer_Release
		keepAlive: keepAlive,
		release:   pybuf.Release,
	}
	if len(pybuf.Buf) > 0 {
		// A foreign buffer aliases storage outside the Go heap. The Go
		// runtime refuses to pin a non-Go pointer, so such a buffer is left
		// unpinned and kept alive by its owner reference instead.
		if !pybuf.Foreign {
			pin.pinner.Pin(pybuf.Buf)
		}
		pin.bufPtr = cPtrAddr(unsafe.Pointer(&pybuf.Buf[0]))
	}
	// Prepare format C string.
	fmtStr := pybuf.Format
	if fmtStr == "" {
		fmtStr = "B"
	}
	pin.format = append([]byte(fmtStr), 0)
	ndim := pybuf.NDim
	if ndim == 0 {
		ndim = 1
		if pybuf.ItemSize == 0 {
			pin.shape = []int64{int64(len(pybuf.Buf))}
		} else {
			pin.shape = []int64{int64(len(pybuf.Buf) / max(pybuf.ItemSize, 1))}
		}
		pin.strides = []int64{int64(max(pybuf.ItemSize, 1))}
	} else {
		pin.shape = make([]int64, ndim)
		for i := 0; i < ndim && i < len(pybuf.Shape); i++ {
			pin.shape[i] = int64(pybuf.Shape[i])
		}
		pin.strides = make([]int64, ndim)
		for i := 0; i < ndim && i < len(pybuf.Strides); i++ {
			pin.strides[i] = int64(pybuf.Strides[i])
		}
		if len(pybuf.Suboffsets) > 0 {
			pin.suboffsets = make([]int64, ndim)
			for i := 0; i < ndim && i < len(pybuf.Suboffsets); i++ {
				pin.suboffsets[i] = int64(pybuf.Suboffsets[i])
			}
		}
	}
	itemSize := pybuf.ItemSize
	if itemSize == 0 {
		if sz, err := val.FormatSize(fmtStr); err == nil && sz > 0 {
			itemSize = sz
		} else {
			itemSize = 1
		}
	}
	// len = total bytes = product(shape)*itemSize (ndim>0) else len(Buf).
	total := int64(len(pybuf.Buf))
	if ndim > 0 && len(pin.shape) > 0 {
		prod := int64(1)
		for _, d := range pin.shape {
			prod *= d
		}
		total = prod * int64(itemSize)
	}
	readonly := 0
	if pybuf.ReadOnly {
		readonly = 1
	}
	if (flags & val.PyBUF_ND) == 0 {
		pin.shape = nil
	}
	if (flags & val.PyBUF_STRIDES) != val.PyBUF_STRIDES {
		pin.strides = nil
	}
	if (flags & val.PyBUF_INDIRECT) != val.PyBUF_INDIRECT {
		pin.suboffsets = nil
	}
	if (flags & val.PyBUF_FORMAT) == 0 {
		fmtStr = ""
		pin.format = nil
	}
	off, offSize, fmtPtr, shapePtr, stridesPtr, suboffsetsPtr := allocBufferMetadata(fmtStr, pin.shape, pin.strides, pin.suboffsets)
	if (flags & val.PyBUF_FORMAT) == 0 {
		fmtPtr = nil
	}
	pin.offheap = cPtrAddr(off)
	pin.offheapSize = offSize
	pin.id = nextBufferID.Add(1)
	// Write C Py_buffer @ view.
	storeCPtr(unsafe.Add(view, 0), cAddrPtr(pin.bufPtr))
	storeCPtr(unsafe.Add(view, 8), cAddrPtr(pin.objStub))
	*(*int64)(unsafe.Add(view, 16)) = total
	*(*int64)(unsafe.Add(view, 24)) = int64(itemSize)
	*(*int32)(unsafe.Add(view, 32)) = int32(readonly)
	*(*int32)(unsafe.Add(view, 36)) = int32(ndim)
	storeCPtr(unsafe.Add(view, 40), fmtPtr)
	storeCPtr(unsafe.Add(view, 48), shapePtr)
	storeCPtr(unsafe.Add(view, 56), stridesPtr)
	storeCPtr(unsafe.Add(view, 64), suboffsetsPtr)
	*(*uintptr)(unsafe.Add(view, 72)) = pin.id
	bufMu.Lock()
	liveBuffers[pin.id] = pin
	bufMu.Unlock()
	return 0
}

// PyBuffer_Release releases a view obtained via PyObject_GetBuffer.
func PyBuffer_Release(view unsafe.Pointer) {
	if view == nil {
		return
	}
	internal := *(*uintptr)(unsafe.Add(view, 72))
	objStub := *(*unsafe.Pointer)(unsafe.Add(view, 8))
	if internal == 0 {
		return
	}
	bufMu.Lock()
	pin, ok := liveBuffers[internal]
	if ok {
		delete(liveBuffers, internal)
	}
	bufMu.Unlock()
	if ok && pin != nil {
		if pin.pinner != nil {
			pin.pinner.Unpin()
		}
		if pin.offheap != 0 {
			val.FreeOffHeap(cAddrPtr(pin.offheap), pin.offheapSize)
			pin.offheap = 0
		}
		// Run the provider's release hook. It drops the reference that keeps
		// a foreign buffer's owner alive and is safe to run more than once.
		if pin.release != nil {
			pin.release()
			pin.release = nil
		}
		// Drop the keep-alive reference so the exported storage can be
		// collected once the view is gone.
		pin.keepAlive = val.Value{}
	}
	// DECREF obj (balances the ToStub new ref in GetBuffer).
	if objStub != nil {
		rc := *(*int64)(objStub)
		if rc < val.ImmortalRefcnt && rc > 0 {
			rc--
			*(*int64)(objStub) = rc
			if rc == 0 {
				_Py_Dealloc(objStub)
			}
		}
	}
}

func PyObject_CheckBuffer(obj unsafe.Pointer) int32 {
	if obj == nil {
		return 0
	}
	v := val.ArenaFromStub(obj)
	if tp := v.Type(); tp != nil && tp.Slots.TpAsBuffer != nil {
		return 1
	}
	return 0
}

func PyBuffer_SizeFromFormat(format unsafe.Pointer) int64 {
	if format == nil {
		return -1
	}
	s := GoString(format)
	if s == "" {
		return 1
	}
	// Handle count prefix: "4B" -> 4, "16s" -> 16.
	idx := 0
	for idx < len(s) && s[idx] >= '0' && s[idx] <= '9' {
		idx++
	}
	count := int64(1)
	if idx > 0 {
		var n int64
		for _, c := range s[:idx] {
			n = n*10 + int64(c-'0')
		}
		count = n
	}
	rest := s[idx:]
	sz, err := val.FormatSize(rest)
	if err != nil {
		return -1
	}
	if rest == "s" {
		return count
	}
	return int64(sz) * count
}

func PyBuffer_FillContiguousStrides(ndims int32, shape, strides unsafe.Pointer, itemsize int32, order byte) {
	if ndims <= 0 || shape == nil || strides == nil {
		return
	}
	shapeGo := make([]int, ndims)
	stridePtr := unsafe.Add(strides, 0)
	for i := range ndims {
		shapeGo[i] = int(*(*int64)(unsafe.Add(shape, int(i)*8)))
	}
	var s []int
	if order == 'F' || order == 'f' {
		s = val.FContiguousStrides(shapeGo, int(itemsize))
	} else {
		s = val.CContiguousStrides(shapeGo, int(itemsize))
	}
	for i := range int(ndims) {
		*(*int64)(unsafe.Add(stridePtr, i*8)) = int64(s[i])
	}
}

func PyBuffer_FillInfo(view, o, buf unsafe.Pointer, length int64, readonly int32, flags int32) int32 {
	if view == nil {
		return -1
	}
	// Fill as contiguous unsigned bytes (like PyBuffer_FillInfo).
	storeCPtr(unsafe.Add(view, 0), buf)
	storeCPtr(unsafe.Add(view, 8), o)
	*(*int64)(unsafe.Add(view, 16)) = length
	*(*int64)(unsafe.Add(view, 24)) = 1
	*(*int32)(unsafe.Add(view, 32)) = readonly
	*(*int32)(unsafe.Add(view, 36)) = 1
	shape := []int64{length}
	strides := []int64{1}
	off, offSize, fmtPtr, shapePtr, stridesPtr, _ := allocBufferMetadata("B", shape, strides, nil)
	pin := &bufferPin{offheap: cPtrAddr(off), offheapSize: offSize, id: nextBufferID.Add(1)}
	storeCPtr(unsafe.Add(view, 40), fmtPtr)
	storeCPtr(unsafe.Add(view, 48), shapePtr)
	storeCPtr(unsafe.Add(view, 56), stridesPtr)
	storeCPtr(unsafe.Add(view, 64), nil)
	*(*uintptr)(unsafe.Add(view, 72)) = pin.id
	bufMu.Lock()
	liveBuffers[pin.id] = pin
	bufMu.Unlock()
	return 0
}

func PyBuffer_IsContiguous(view unsafe.Pointer, order byte) int32 {
	if view == nil {
		return 0
	}
	suboffsetsPtr := *(*unsafe.Pointer)(unsafe.Add(view, 64))
	if suboffsetsPtr != nil {
		return 0
	}
	shapePtr := *(*unsafe.Pointer)(unsafe.Add(view, 48))
	stridesPtr := *(*unsafe.Pointer)(unsafe.Add(view, 56))
	itemsize := *(*int64)(unsafe.Add(view, 24))
	ndim := *(*int32)(unsafe.Add(view, 36))
	if ndim <= 0 {
		return 1
	}
	if stridesPtr == nil {
		if order == 'F' || order == 'f' {
			if ndim <= 1 {
				return 1
			}
			return 0
		}
		if order == 'C' || order == 'c' || order == 'A' || order == 'a' {
			return 1
		}
		return 0
	}
	if shapePtr == nil {
		return 0
	}
	shape := make([]int, ndim)
	strides := make([]int, ndim)
	for i := range ndim {
		shape[i] = int(*(*int64)(unsafe.Add(shapePtr, int(i)*8)))
		strides[i] = int(*(*int64)(unsafe.Add(stridesPtr, int(i)*8)))
	}
	var ok bool
	if order == 'F' || order == 'f' {
		ok = val.IsFContiguous(shape, strides, int(itemsize))
	} else {
		// 'C' (default), 'A' accepts either.
		if order == 'A' || order == 'a' {
			ok = val.IsCContiguous(shape, strides, int(itemsize)) || val.IsFContiguous(shape, strides, int(itemsize))
		} else {
			ok = val.IsCContiguous(shape, strides, int(itemsize))
		}
	}
	if ok {
		return 1
	}
	return 0
}

// makeCBufferSlot bridges a C bf_getbuffer to Go TpAsBuffer (copy semantics, then pin).
func makeCBufferSlot(cGetPtr unsafe.Pointer, native *val.NativeTypeInfo) val.BufferFunc {
	return func(ctx *val.ExecContext, obj val.Value, view *val.PyBuffer, flags int) error {
		// Allocate 80B off-heap Py_buffer.
		cView := make([]byte, 80)
		cViewPtr := unsafe.Pointer(&cView[0])
		objStub := val.ArenaBorrowStub(obj)
		rel := AcquireGIL(ctx)
		defer rel()
		ret := cCallPtr2I32RetI32(cGetPtr, objStub, cViewPtr, int32(flags))
		if ret != 0 {
			if CurrentContext() != nil && CurrentContext().HasException() {
				return errors.New("c bf_getbuffer failed")
			}
			return errors.New("c bf_getbuffer failed")
		}
		bufPtr := *(*unsafe.Pointer)(unsafe.Add(cViewPtr, 0))
		length := int(*(*int64)(unsafe.Add(cViewPtr, 16)))
		itemSize := int(*(*int64)(unsafe.Add(cViewPtr, 24)))
		readonly := *(*int32)(unsafe.Add(cViewPtr, 32)) != 0
		ndim := int(*(*int32)(unsafe.Add(cViewPtr, 36)))
		fmtPtr := *(*unsafe.Pointer)(unsafe.Add(cViewPtr, 40))
		shapePtr := *(*unsafe.Pointer)(unsafe.Add(cViewPtr, 48))
		stridesPtr := *(*unsafe.Pointer)(unsafe.Add(cViewPtr, 56))
		formatStr := "B"
		if fmtPtr != nil {
			formatStr = GoString(fmtPtr)
		}
		if itemSize == 0 {
			if sz, err := val.FormatSize(formatStr); err == nil {
				itemSize = sz
			} else {
				itemSize = 1
			}
		}
		if readonly && (flags&val.PyBUF_WRITABLE) != 0 {
			return errors.New("cannot create writable buffer view into read-only buffer")
		}
		// Copy bytes (C may point at static or heap memory we cannot pin safely across Release).
		var data []byte
		if bufPtr != nil && length > 0 {
			data = make([]byte, length)
			for i := range length {
				data[i] = *(*byte)(unsafe.Add(bufPtr, i))
			}
		}
		view.Buf = data
		view.Obj = obj
		view.Format = formatStr
		view.ItemSize = itemSize
		view.ReadOnly = readonly
		if ndim <= 0 {
			view.NDim = 1
			if itemSize > 0 {
				view.Shape = []int{len(data) / itemSize}
			} else {
				view.Shape = []int{len(data)}
			}
			view.Strides = val.CContiguousStrides(view.Shape, itemSize)
		} else {
			view.NDim = ndim
			view.Shape = make([]int, ndim)
			view.Strides = make([]int, ndim)
			for i := range ndim {
				if shapePtr != nil {
					view.Shape[i] = int(*(*int64)(unsafe.Add(shapePtr, i*8)))
				}
				if stridesPtr != nil {
					view.Strides[i] = int(*(*int64)(unsafe.Add(stridesPtr, i*8)))
				}
			}
		}
		// Keep cView alive until Release.
		pin := &bufferPin{cView: cView, cViewPtr: cPtrAddr(cViewPtr), bufPtr: cPtrAddr(bufPtr)}
		view.Release = func() {
			// Release callback is stored separately (Py_bf_releasebuffer). We do not have it here;
			// the common case releases in-place copy view.
			_ = pin
			_ = native
		}
		runtime.KeepAlive(pin)
		return nil
	}
}
