package capi

import (
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// PyTuple_Pack is provided via shim conversion: Go signature (n, arrPtr) where arr is array of PyObject*.
func PyTuple_Pack(n int64, arr unsafe.Pointer) unsafe.Pointer {
	if n < 0 {
		pyErrSetValueError("negative tuple size")
		return nil
	}
	if n == 0 {
		return val.ArenaToStub(val.EmptyTupleVal())
	}
	if arr == nil {
		pyErrSetTypeError("PyTuple_Pack called with NULL array")
		return nil
	}
	items := make([]val.Value, n)
	for i := range n {
		ptr := *(*unsafe.Pointer)(unsafe.Add(arr, int(i)*8))
		if ptr == nil {
			pyErrSetTypeError("PyTuple_Pack got NULL object")
			return nil
		}
		items[i] = val.ArenaFromStub(ptr)
	}
	return val.ArenaToStub(val.NewTupleVal(items...))
}

func PyTuple_New(size int64) unsafe.Pointer {
	if size < 0 {
		pyErrSetValueError("negative size")
		return nil
	}
	if size == 0 {
		return val.ArenaToStub(val.EmptyTupleVal())
	}
	items := make([]val.Value, size)
	for i := range items {
		items[i] = val.NoneVal()
	}
	return val.ArenaToStub(val.NewTupleVal(items...))
}

func PyTuple_GetItem(o unsafe.Pointer, idx int64) unsafe.Pointer {
	if o == nil {
		pyErrSetTypeError("PyTuple_GetItem called with NULL")
		return nil
	}
	v := val.ArenaFromStub(o)
	if !v.IsTuple() {
		pyErrSetTypeError("PyTuple_GetItem argument must be tuple")
		return nil
	}
	items := v.AsTuple().Items
	if idx < 0 || idx >= int64(len(items)) {
		if CurrentContext() != nil {
			CurrentContext().Raise(val.NewIndexError("tuple index out of range"))
		} else {
			pyErrSetTypeError("tuple index out of range")
		}
		return nil
	}
	return val.ArenaBorrowStub(items[idx])
}

func PyTuple_SetItem(o unsafe.Pointer, idx int64, item unsafe.Pointer) int32 {
	if o == nil || item == nil {
		pyErrSetTypeError("PyTuple_SetItem called with NULL")
		return -1
	}
	v := val.ArenaFromStub(o)
	if !v.IsTuple() {
		pyErrSetTypeError("PyTuple_SetItem argument must be tuple")
		return -1
	}
	items := v.AsTuple().Items
	if idx < 0 || idx >= int64(len(items)) {
		CurrentContext().Raise(val.NewIndexError("tuple assignment index out of range"))
		return -1
	}
	old := items[idx]
	newVal := val.ArenaFromStub(item)
	items[idx] = newVal
	val.ArenaOwnReplace(v, old, newVal)
	// Steals reference: transfer item ownership into compact tuple ob_item[idx].
	val.ArenaTupleSetItemStub(o, int(idx), item)
	if val.ArenaTypeFromShadow(item) == nil {
		_Py_DecRef(item)
	}
	return 0
}

func PyTuple_Size(o unsafe.Pointer) int64 {
	if o == nil {
		pyErrSetTypeError("PyTuple_Size called with NULL")
		return -1
	}
	v := val.ArenaFromStub(o)
	if !v.IsTuple() {
		pyErrSetTypeError("PyTuple_Size argument must be tuple")
		return -1
	}
	return int64(len(v.AsTuple().Items))
}

func PyTuple_GetSlice(o unsafe.Pointer, low, high int64) unsafe.Pointer {
	if o == nil {
		pyErrSetTypeError("PyTuple_GetSlice called with NULL")
		return nil
	}
	v := val.ArenaFromStub(o)
	if !v.IsTuple() {
		pyErrSetTypeError("PyTuple_GetSlice argument must be tuple")
		return nil
	}
	items := v.AsTuple().Items
	n := int64(len(items))
	if low < 0 {
		low = 0
	}
	if low > n {
		low = n
	}
	if high < low {
		high = low
	}
	if high > n {
		high = n
	}
	if low == 0 && high == n {
		return val.ArenaToStub(v)
	}
	if low == high {
		return val.ArenaToStub(val.EmptyTupleVal())
	}
	sliced := make([]val.Value, high-low)
	copy(sliced, items[low:high])
	return val.ArenaToStub(val.NewTupleVal(sliced...))
}

// List
func PyList_New(size int64) unsafe.Pointer {
	if size < 0 {
		pyErrSetValueError("negative size")
		return nil
	}
	items := make([]val.Value, size)
	for i := range items {
		items[i] = val.NoneVal()
	}
	return val.ArenaToStub(val.NewListVal(items...))
}
func PyList_Append(o unsafe.Pointer, item unsafe.Pointer) int32 {
	if o == nil || item == nil {
		pyErrSetTypeError("PyList_Append called with NULL")
		return -1
	}
	v := val.ArenaFromStub(o)
	if !v.IsList() {
		pyErrSetTypeError("PyList_Append argument must be list")
		return -1
	}
	v.AsList().Append(val.ArenaFromStub(item))
	return 0
}
func PyList_GetItem(o unsafe.Pointer, idx int64) unsafe.Pointer {
	if o == nil {
		pyErrSetTypeError("PyList_GetItem called with NULL")
		return nil
	}
	v := val.ArenaFromStub(o)
	if !v.IsList() {
		pyErrSetTypeError("PyList_GetItem argument must be list")
		return nil
	}
	got, ok := v.AsList().Get(int(idx))
	if !ok {
		CurrentContext().Raise(val.NewIndexError("list index out of range"))
		return nil
	}
	return val.ArenaBorrowStub(got)
}
func PyList_SetItem(o unsafe.Pointer, idx int64, item unsafe.Pointer) int32 {
	if o == nil || item == nil {
		pyErrSetTypeError("PyList_SetItem called with NULL")
		return -1
	}
	v := val.ArenaFromStub(o)
	if !v.IsList() {
		pyErrSetTypeError("PyList_SetItem argument must be list")
		return -1
	}
	if !v.AsList().Set(int(idx), val.ArenaFromStub(item)) {
		if val.ArenaTypeFromShadow(item) == nil {
			_Py_DecRef(item)
		}
		CurrentContext().Raise(val.NewIndexError("list assignment index out of range"))
		return -1
	}
	if val.ArenaTypeFromShadow(item) == nil {
		_Py_DecRef(item)
	}
	return 0
}
func PyList_Size(o unsafe.Pointer) int64 {
	if o == nil {
		pyErrSetTypeError("PyList_Size called with NULL")
		return -1
	}
	v := val.ArenaFromStub(o)
	if !v.IsList() {
		pyErrSetTypeError("PyList_Size argument must be list")
		return -1
	}
	return int64(v.AsList().Len())
}

// Dict
func PyDict_New() unsafe.Pointer {
	return val.ArenaToStub(val.NewDictVal(8))
}

// PyDictProxy_New returns a read-only proxy backed by the original dictionary.
func PyDictProxy_New(dict unsafe.Pointer) unsafe.Pointer {
	if dict == nil {
		pyErrSetTypeError("PyDictProxy_New called with NULL")
		return nil
	}
	value := val.ArenaFromStub(dict)
	if !value.IsDict() {
		pyErrSetTypeError("PyDictProxy_New argument must be dict")
		return nil
	}
	return val.ArenaToStub(val.NewMappingProxyVal(value))
}

func PyDict_SetItemString(o unsafe.Pointer, key unsafe.Pointer, valPtr unsafe.Pointer) int32 {
	if o == nil || key == nil || valPtr == nil {
		pyErrSetTypeError("PyDict_SetItemString called with NULL")
		return -1
	}
	v := val.ArenaFromStub(o)
	if !v.IsDict() {
		pyErrSetTypeError("PyDict_SetItemString argument must be dict")
		return -1
	}
	k := GoString(key)
	valObj := val.ArenaFromStub(valPtr)
	val.ArenaOwnActivate(v)
	v.AsDict().Set(val.NewStringVal(k), valObj)
	val.ArenaSyncDictLen(o)
	return 0
}
func PyDict_GetItemString(o unsafe.Pointer, key unsafe.Pointer) unsafe.Pointer {
	if o == nil || key == nil {
		return nil
	}
	v := val.ArenaFromStub(o)
	if !v.IsDict() {
		return nil
	}
	k := GoString(key)
	got, ok := v.AsDict().Get(val.NewStringVal(k))
	if !ok {
		return nil
	}
	return val.ArenaBorrowStub(got)
}
func PyDict_SetItem(o unsafe.Pointer, key unsafe.Pointer, valPtr unsafe.Pointer) int32 {
	if o == nil || key == nil || valPtr == nil {
		pyErrSetTypeError("PyDict_SetItem called with NULL")
		return -1
	}
	v := val.ArenaFromStub(o)
	if !v.IsDict() {
		pyErrSetTypeError("PyDict_SetItem argument must be dict")
		return -1
	}
	valObj := val.ArenaFromStub(valPtr)
	val.ArenaOwnActivate(v)
	v.AsDict().Set(val.ArenaFromStub(key), valObj)
	val.ArenaSyncDictLen(o)
	return 0
}
func PyDict_GetItemWithError(o unsafe.Pointer, key unsafe.Pointer) unsafe.Pointer {
	if o == nil || key == nil {
		pyErrSetTypeError("PyDict_GetItemWithError called with NULL")
		return nil
	}
	v := val.ArenaFromStub(o)
	if !v.IsDict() {
		pyErrSetTypeError("PyDict_GetItemWithError argument must be dict")
		return nil
	}
	got, ok := v.AsDict().Get(val.ArenaFromStub(key))
	if !ok {
		return nil
	}
	return val.ArenaBorrowStub(got)
}

func PyDict_GetItem(o unsafe.Pointer, key unsafe.Pointer) unsafe.Pointer {
	if o == nil || key == nil {
		return nil
	}
	v := val.ArenaFromStub(o)
	if !v.IsDict() {
		return nil
	}
	got, ok := v.AsDict().Get(val.ArenaFromStub(key))
	if !ok {
		return nil
	}
	return val.ArenaBorrowStub(got)
}

func PyList_Reverse(o unsafe.Pointer) int32 {
	if o == nil {
		pyErrSetTypeError("PyList_Reverse called with NULL")
		return -1
	}
	v := val.ArenaFromStub(o)
	if !v.IsList() {
		pyErrSetTypeError("PyList_Reverse argument must be list")
		return -1
	}
	l := v.AsList()
	l.ReverseItems()
	val.ArenaReverseListStub(o)
	return 0
}

func PyMapping_Keys(o unsafe.Pointer) unsafe.Pointer {
	if o == nil {
		pyErrSetTypeError("PyMapping_Keys called with NULL")
		return nil
	}
	v := val.ArenaFromStub(o)
	if v.IsDict() {
		items := v.AsDict().Items()
		out := make([]val.Value, len(items))
		for i, it := range items {
			out[i] = it.Key
		}
		return val.ArenaToStub(val.NewListVal(out...))
	}
	ctx := CurrentContext()
	if ctx != nil {
		m := val.GetAttrCtx(ctx, v, val.InternString("keys"))
		if !ctx.HasException() {
			res := ctx.Call(m, nil, nil)
			if !ctx.HasException() {
				out := ctx.Call(val.TypeVal(val.ListType), []val.Value{res}, nil)
				if !ctx.HasException() {
					return val.ArenaToStub(out)
				}
			}
		}
	}
	return nil
}

func PyMapping_Values(o unsafe.Pointer) unsafe.Pointer {
	if o == nil {
		pyErrSetTypeError("PyMapping_Values called with NULL")
		return nil
	}
	v := val.ArenaFromStub(o)
	if v.IsDict() {
		items := v.AsDict().Items()
		out := make([]val.Value, len(items))
		for i, it := range items {
			out[i] = it.Value
		}
		return val.ArenaToStub(val.NewListVal(out...))
	}
	ctx := CurrentContext()
	if ctx != nil {
		m := val.GetAttrCtx(ctx, v, val.InternString("values"))
		if !ctx.HasException() {
			res := ctx.Call(m, nil, nil)
			if !ctx.HasException() {
				out := ctx.Call(val.TypeVal(val.ListType), []val.Value{res}, nil)
				if !ctx.HasException() {
					return val.ArenaToStub(out)
				}
			}
		}
	}
	return nil
}

func PyObject_CallObject(callable unsafe.Pointer, args unsafe.Pointer) unsafe.Pointer {
	return PyObject_Call(callable, args, nil)
}

func PyArg_ValidateKeywordArguments(kw unsafe.Pointer) int32 {
	if kw == nil {
		pyErrSetTypeError("keywords must be dict")
		return 0
	}
	v := val.ArenaFromStub(kw)
	if !v.IsDict() {
		pyErrSetTypeError("keywords must be dict")
		return 0
	}
	for _, it := range v.AsDict().Items() {
		if !it.Key.IsAnyString() {
			pyErrSetTypeError("keywords must be strings")
			return 0
		}
	}
	return 1
}

// PyDict_Pop implements CPython 3.13+ PyDict_Pop:
// returns 1 if key existed (storing a new ref in *result if non-NULL),
// 0 if missing (storing NULL in *result if non-NULL), or -1 on error.
func PyDict_Pop(dictPtr, keyPtr, resultPtr unsafe.Pointer) int32 {
	if resultPtr != nil {
		storeCPtr(resultPtr, nil)
	}
	if dictPtr == nil || keyPtr == nil {
		pyErrSetTypeError("PyDict_Pop called with NULL")
		return -1
	}
	v := val.ArenaFromStub(dictPtr)
	if !v.IsDict() {
		pyErrSetTypeError("PyDict_Pop argument must be dict")
		return -1
	}
	d := v.AsDict()
	k := val.ArenaFromStub(keyPtr)
	got, ok := d.Get(k)
	if !ok {
		return 0
	}
	var resultStub unsafe.Pointer
	if resultPtr != nil {
		resultStub = val.ArenaToStub(got)
	}
	d.Delete(k)
	val.ArenaSyncDictLen(dictPtr)
	if resultPtr != nil {
		storeCPtr(resultPtr, resultStub)
	}
	return 1
}

// PyDict_SetDefault returns a borrowed reference to mp[key], inserting defaultobj if absent.
func PyDict_SetDefault(mpPtr, keyPtr, defPtr unsafe.Pointer) unsafe.Pointer {
	if mpPtr == nil || keyPtr == nil || defPtr == nil {
		pyErrSetTypeError("PyDict_SetDefault called with NULL")
		return nil
	}
	v := val.ArenaFromStub(mpPtr)
	if !v.IsDict() {
		pyErrSetTypeError("PyDict_SetDefault argument must be dict")
		return nil
	}
	d := v.AsDict()
	k := val.ArenaFromStub(keyPtr)
	if got, ok := d.Get(k); ok {
		return val.ArenaBorrowStub(got)
	}
	defVal := val.ArenaFromStub(defPtr)
	val.ArenaOwnActivate(v)
	d.Set(k, defVal)
	val.ArenaSyncDictLen(mpPtr)
	return val.ArenaBorrowStub(defVal)
}

// PyDict_SetDefaultRef returns 1 if key existed, 0 if inserted, -1 on error,
// storing a new reference in *result when result is non-NULL.
func PyDict_SetDefaultRef(mpPtr, keyPtr, defPtr, resultPtr unsafe.Pointer) int32 {
	if resultPtr != nil {
		storeCPtr(resultPtr, nil)
	}
	if mpPtr == nil || keyPtr == nil || defPtr == nil {
		pyErrSetTypeError("PyDict_SetDefaultRef called with NULL")
		return -1
	}
	v := val.ArenaFromStub(mpPtr)
	if !v.IsDict() {
		pyErrSetTypeError("PyDict_SetDefaultRef argument must be dict")
		return -1
	}
	d := v.AsDict()
	k := val.ArenaFromStub(keyPtr)
	if got, ok := d.Get(k); ok {
		if resultPtr != nil {
			if got.IsType() {
				if sh := val.ArenaShadowType(got.AsType()); sh != nil {
					storeCPtr(resultPtr, sh)
					return 1
				}
			}
			storeCPtr(resultPtr, val.ArenaToStub(got))
		}
		return 1
	}
	defVal := val.ArenaFromStub(defPtr)
	val.ArenaOwnActivate(v)
	d.Set(k, defVal)
	val.ArenaSyncDictLen(mpPtr)
	if resultPtr != nil {
		if defVal.IsType() {
			if sh := val.ArenaShadowType(defVal.AsType()); sh != nil {
				storeCPtr(resultPtr, sh)
				return 0
			}
		}
		storeCPtr(resultPtr, val.ArenaToStub(defVal))
	}
	return 0
}

// PyDict_GetItemKnownHash returns a borrowed reference without setting an exception.
func PyDict_GetItemKnownHash(mpPtr, keyPtr unsafe.Pointer, _ int64) unsafe.Pointer {
	return PyDict_GetItem(mpPtr, keyPtr)
}
func PyDict_Next(o unsafe.Pointer, pos unsafe.Pointer, keyPtr unsafe.Pointer, valPtr unsafe.Pointer) int32 {
	if o == nil || pos == nil {
		pyErrSetTypeError("PyDict_Next called with NULL")
		return 0
	}
	v := val.ArenaFromStub(o)
	if !v.IsDict() {
		pyErrSetTypeError("PyDict_Next argument must be dict")
		return 0
	}
	p := (*int64)(pos)
	idx := int(*p)
	d := v.AsDict()
	it, nextIdx, ok := d.ItemAt(idx)
	if !ok {
		*p = int64(nextIdx)
		return 0
	}
	*p = int64(nextIdx)
	if keyPtr != nil {
		storeCPtr(keyPtr, val.ArenaBorrowStub(it.Key))
	}
	if valPtr != nil {
		storeCPtr(valPtr, val.ArenaBorrowStub(it.Value))
	}
	return 1
}

// Callables
func PyObject_Call(callable unsafe.Pointer, args unsafe.Pointer, kwargs unsafe.Pointer) unsafe.Pointer {
	if callable == nil {
		pyErrSetTypeError("PyObject_Call called with NULL callable")
		return nil
	}
	ChargeNative(nil)
	defer CheckLimitsContext(nil)
	ctx := CurrentContext()
	syncErrorFromTstate()
	fn := val.ArenaFromStub(callable)
	var argVals []val.Value
	if args != nil {
		av := val.ArenaFromStub(args)
		if !av.IsTuple() {
			pyErrSetTypeError("PyObject_Call args must be tuple")
			return nil
		}
		argVals = av.AsTuple().Items
	}
	var kwNames []val.Value
	var kwVals []val.Value
	if kwargs != nil {
		kv := val.ArenaFromStub(kwargs)
		if !kv.IsDict() {
			pyErrSetTypeError("PyObject_Call kwargs must be dict")
			return nil
		}
		// Extract keywords as (kwnames, values) pairs for ctx.Call API
		// ctx.Call expects args slice + kwnames slice where kwnames length = len(kw) and values are appended after args?
		// Check val.ExecContext.Call semantics: In type.go Call(), args []Value, kwnames []Value where kwnames are names,
		// and values are trailing in args? Let's inspect: In Call(), it copies args to stack and passes kwnames separately.
		// VMM discards? Actually builtin funcs receive args includes kwargs values appended? Need to see how VM calls.
		// For our bridge, construct combined args: positional + kw values, kwnames = keys.
		items := kv.AsDict().Items()
		for _, it := range items {
			kwNames = append(kwNames, it.Key)
			kwVals = append(kwVals, it.Value)
		}
		argVals = append(argVals, kwVals...)
	}
	// Invoke via ctx.Call; catch Python panic to convert to C error (return NULL)
	var result val.Value
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		if ctx == nil {
			// Fallback: try calling builtin directly
			if fn.IsBuiltinFunc() {
				result = fn.AsBuiltinFunc().Fn(nil, fn, argVals, kwNames)
			} else if tpCall := fn.Type().Slots.TpCall; tpCall != nil {
				result = tpCall(nil, fn, argVals, kwNames)
			} else {
				pyErrSetTypeError("object is not callable")
				return
			}
		} else {
			result = ctx.Call(fn, argVals, kwNames)
			if ctx.HasException() {
				// Error indicator set; return NULL
				return
			}
		}
	}()
	if recovered != nil {
		// Panic carries Value exception or Go error string? fython panics with Value or string "TypeError: ..."
		// Convert to ctx error.
		if ev, ok := recovered.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetString(val.RuntimeErrorType, "PyObject_Call failed")
			// Preserve panic string for debugging? If string, use it.
			if s, ok := recovered.(string); ok {
				pyErrSetString(val.RuntimeErrorType, s)
			}
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		return nil
	}
	return val.ArenaToStub(result)
}

func PyObject_CallNoArgs(callable unsafe.Pointer) unsafe.Pointer {
	return PyObject_Call(callable, nil, nil)
}

func PyObject_Vectorcall(callable unsafe.Pointer, args unsafe.Pointer, nargsf int64, kwnames unsafe.Pointer) unsafe.Pointer {
	if callable == nil {
		pyErrSetTypeError("PyObject_Vectorcall called with NULL")
		return nil
	}
	ChargeNative(nil)
	defer CheckLimitsContext(nil)
	nargs := int(uint64(nargsf) &^ pyVectorcallArgumentsOffset)
	var names []val.Value
	if kwnames != nil {
		kv := val.ArenaFromStub(kwnames)
		if kv.IsTuple() {
			names = kv.AsTuple().Items
		}
	}
	total := nargs + len(names)
	var stackBuf [8]val.Value
	var argVals []val.Value
	if args != nil && total > 0 {
		if total <= len(stackBuf) {
			argVals = stackBuf[:total]
		} else {
			argVals = make([]val.Value, total)
		}
		for i := range total {
			ptr := *(*unsafe.Pointer)(unsafe.Add(args, i*8))
			argVals[i] = val.ArenaFromStub(ptr)
		}
	}
	ctx := CurrentContext()
	syncErrorFromTstate()
	fn := val.ArenaFromStub(callable)
	var result val.Value
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		result = ctx.Call(fn, argVals, names)
	}()
	if recovered != nil {
		if ev, ok := recovered.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetString(val.RuntimeErrorType, "Vectorcall failed")
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		return nil
	}
	return val.ArenaToStub(result)
}

// PyVectorcall_Call calls a vectorcall-capable object with a tuple and keyword
// dictionary. Objects without vectorcall support get a TypeError.
func PyVectorcall_Call(callable unsafe.Pointer, tuple unsafe.Pointer, dict unsafe.Pointer) unsafe.Pointer {
	if callable == nil {
		pyErrSetTypeError("PyVectorcall_Call called with NULL callable")
		return nil
	}
	fn := val.ArenaFromStub(callable)
	supported := fn.IsBuiltinFunc()
	if fn.Type() != nil && fn.Type().Slots.TpCall != nil {
		supported = true
	}
	if !supported {
		name := "object"
		if fn.Type() != nil {
			name = fn.Type().Name
		}
		pyErrSetTypeError("'" + name + "' object does not support vectorcall")
		return nil
	}

	var positional []val.Value
	if tuple != nil {
		tv := val.ArenaFromStub(tuple)
		if !tv.IsTuple() {
			pyErrSetTypeError("PyVectorcall_Call argument list must be a tuple")
			return nil
		}
		positional = tv.AsTuple().Items
	}
	var keywords []val.Value
	var keywordValues []val.Value
	if dict != nil {
		dv := val.ArenaFromStub(dict)
		if !dv.IsDict() {
			pyErrSetTypeError("PyVectorcall_Call kwargs must be a dict")
			return nil
		}
		for _, item := range dv.AsDict().Items() {
			keywords = append(keywords, item.Key)
			keywordValues = append(keywordValues, item.Value)
		}
	}

	total := len(positional) + len(keywordValues)
	argPtrs := make([]uintptr, total)
	for i, item := range positional {
		argPtrs[i] = cPtrAddr(val.ArenaToStub(item))
	}
	for i, item := range keywordValues {
		argPtrs[len(positional)+i] = cPtrAddr(val.ArenaToStub(item))
	}
	// PyObject_Vectorcall borrows the argument pointers during the call.
	// ToStub can allocate temporary stubs for unboxed values; release them here.
	defer func() {
		for _, arg := range argPtrs {
			_Py_DecRef(cAddrPtr(arg))
		}
	}()
	var namesStub unsafe.Pointer
	if len(keywords) > 0 {
		namesStub = val.ArenaToStub(val.NewTupleVal(keywords...))
		defer _Py_DecRef(namesStub)
	}
	var argsPtr unsafe.Pointer
	if total > 0 {
		argsPtr = unsafe.Pointer(&argPtrs[0])
	}
	if fn.Type() != nil {
		if shadow := val.ArenaShadowType(fn.Type()); shadow != nil {
			if vcOffset := *(*int64)(unsafe.Add(shadow, 56)); vcOffset > 0 {
				vcPtr := *(*unsafe.Pointer)(unsafe.Add(callable, vcOffset))
				if vcPtr != nil {
					ctx := CurrentContext()
					rel := AcquireGIL(ctx)
					res := cCallFastCallKw(vcPtr, callable, argsPtr, int64(len(positional)), namesStub)
					rel()
					if res == nil {
						pullErrorFromTstate(ctx)
						if ctx == nil || !ctx.HasException() {
							pyErrSetString(val.SystemErrorType, fn.Type().Name+".__call__ returned NULL without setting an exception")
						}
						return nil
					}
					syncErrorFromTstate()
					return res
				}
				if vectorcallCallAddr != 0 && uintptr(*(*unsafe.Pointer)(unsafe.Add(shadow, 128))) == vectorcallCallAddr {
					pyErrSetTypeError(fn.Type().Name + " object has no vectorcall function")
					return nil
				}
			}
		}
	}
	return PyObject_Vectorcall(callable, argsPtr, int64(len(positional)), namesStub)
}

func PyObject_GetAttrString(o unsafe.Pointer, name unsafe.Pointer) unsafe.Pointer {
	if o == nil || name == nil {
		pyErrSetTypeError("PyObject_GetAttrString called with NULL")
		return nil
	}
	ctx := CurrentContext()
	syncErrorFromTstate()
	v := val.ArenaFromStub(o)
	attrName := GoString(name)
	var res val.Value
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		res = val.GetAttrCtx(ctx, v, val.NewStringVal(attrName))
	}()
	if recovered != nil {
		if ev, ok := recovered.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetString(val.AttributeErrorType, "attribute error")
		}
		return nil
	}
	if ctx != nil && ctx.HasException() {
		if v.IsModule() && val.IsInstance(ctx.ActiveException, val.AttributeErrorType) {
			if getattrFn, ok := v.AsModule().Dict.Get(val.InternString("__getattr__")); ok && !getattrFn.IsNone() {
				ctx.ClearException()
				res = ctx.Invoke1(getattrFn, val.NewStringVal(attrName))
				if ctx.HasException() {
					return nil
				}
				st := val.ArenaToStub(res)
				syncMethodStub(st, res)
				return st
			}
		}
		return nil
	}
	st := val.ArenaToStub(res)
	syncMethodStub(st, res)
	return st
}

func PyObject_SetAttrString(o unsafe.Pointer, name unsafe.Pointer, valPtr unsafe.Pointer) int32 {
	if o == nil || name == nil || valPtr == nil {
		pyErrSetTypeError("PyObject_SetAttrString called with NULL")
		return -1
	}
	ctx := CurrentContext()
	syncErrorFromTstate()
	v := val.ArenaFromStub(o)
	attrName := GoString(name)
	newVal := val.ArenaFromStub(valPtr)
	val.ArenaOwnActivate(v)
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		val.SetAttrCtx(ctx, v, val.NewStringVal(attrName), newVal)
	}()
	if recovered != nil {
		if ev, ok := recovered.(val.Value); ok {
			SetError(ev)
		}
		return -1
	}
	if ctx != nil && ctx.HasException() {
		return -1
	}
	return 0
}

func PyMapping_GetItemString(oPtr, keyPtr unsafe.Pointer) unsafe.Pointer {
	if oPtr == nil || keyPtr == nil {
		pyErrSetTypeError("PyMapping_GetItemString called with NULL")
		return nil
	}
	kStub := PyUnicode_FromString(keyPtr)
	if kStub == nil {
		return nil
	}
	res := PyObject_GetItem(oPtr, kStub)
	_Py_DecRef(kStub)
	return res
}

func PyDict_NewPresized(minused int64) unsafe.Pointer {
	_ = minused
	return PyDict_New()
}

func PyDict_SetItemKnownHashLockHeld(mp, key, item unsafe.Pointer, hash int64) int32 {
	_ = hash
	return PyDict_SetItem(mp, key, item)
}
