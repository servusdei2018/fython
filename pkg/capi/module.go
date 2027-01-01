package capi

import (
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// PyModuleDef_Init: in CPython it sets up module def; for fython just returns the def pointer.
func PyModuleDef_Init(def unsafe.Pointer) unsafe.Pointer {
	if def == nil {
		pyErrSetTypeError("PyModuleDef_Init called with NULL")
		return nil
	}
	// Validate mt_name? Nothing to do.
	return def
}

// ModuleState for multi-phase state size: allocate state buffer via Go heap and keep alive.
// Map mod stub -> state pointer (Go slice backing array or mmap? Use Go []byte pinned via map).
var modStates = map[uintptr][]byte{}

// PyModule_Create2: single-phase legacy init. def is PyModuleDef*, state is int (ignored for fython state size handling).
func PyModule_Create2(def unsafe.Pointer, _ int32) unsafe.Pointer {
	if def == nil {
		pyErrSetTypeError("PyModule_Create2 called with NULL")
		return nil
	}
	name, doc, size, methods, slots, _ := ReadModuleDef(def)
	if name == "" {
		name = "unnamed"
	}
	modVal := val.NewModuleVal(name, "")
	mod := modVal.AsModule()
	recordModDef(mod, def)
	if doc != "" {
		mod.Dict.Set(val.InternString("__doc__"), val.NewStringVal(doc))
	}
	// Allocate state if size > 0
	if size > 0 {
		// Allocate zeroed buffer; keep in modStates map keyed by module stub (to be filled after ToStub?? Need pointer)
		// We'll allocate after ToStub returns stub, but we need state pointer before return. Allocate Go buffer now, attach after.
		buf := make([]byte, size)
		// store temporarily; will bind to stub below
		stub := val.ArenaToStub(modVal)
		modStates[cPtrAddr(stub)] = buf
		// Also need to handle m_methods/m_slots for single-phase Create2 in Python 3.15: PyModule_Create2 ignores m_methods? Actually single-phase legacy: methods are added via PyModule_AddObject inside PyInit, not via def? But some single-phase modules set def.m_methods.
		// Process methods if present.
		if methods != nil {
			addMethodsFromDef(modVal, mod, methods)
		}
		if slots != nil {
			// Slots may contain Py_mod_create/exec etc for hybrid? Ignore for single-phase Create2 (Create triggers exec if PyInit does?).
			// But for compatibility, process slots create/exec if present.
			handleSlots(modVal, mod, slots)
		}
		return stub
	}
	stub := val.ArenaToStub(modVal)
	if methods != nil {
		addMethodsFromDef(modVal, mod, methods)
	}
	if slots != nil {
		handleSlots(modVal, mod, slots)
	}
	return stub
}

// addMethodsFromDef parses PyMethodDef array terminated by ml_name==NULL.
func addMethodsFromDef(modVal val.Value, mod *val.PyModule, methods unsafe.Pointer) {
	// PyMethodDef size 32: name(0), meth(8), flags int32(16), doc(24)
	const stride = 32
	for i := 0; ; i++ {
		entry := unsafe.Add(methods, i*stride)
		namePtr := *(*unsafe.Pointer)(entry)
		if namePtr == nil {
			break
		}
		methPtr := *(*unsafe.Pointer)(unsafe.Add(entry, 8))
		flags := *(*int32)(unsafe.Add(entry, 16))
		// doc at 24 not needed beyond setting __doc__?
		fnVal := WrapPyCFunction(methPtr, flags, modVal, namePtr)
		name := GoString(namePtr)
		mod.Dict.Set(val.InternString(name), fnVal)
	}
}

// handleSlots processes PyModuleDef_Slot array for Py_mod_create/exec.
func handleSlots(modVal val.Value, mod *val.PyModule, slots unsafe.Pointer) {
	for i := range 16 {
		slotAddr := unsafe.Add(slots, i*16)
		slotID := *(*int32)(slotAddr)
		valPtr := *(*unsafe.Pointer)(unsafe.Add(slotAddr, 8))
		if slotID == 0 {
			break
		}
		// Slot 1=create, 2=exec (non-limited), 84/85 for limited ATF? Check slots_generated: Py_mod_create 84 limited, 1 full.
		if slotID == 1 || slotID == 84 {
			// Py_mod_create: PyObject* (*)(PyModuleDef*, void* state?) Actually signature: PyObject* (*create)(PyModuleDef*, void*)? In 3.13, Py_mod_create is `PyObject* (*)(PyModuleDef*, void*)`. Call it to create module.
			// For fython, we already have modVal; call create to potentially return new module? If create returns non-NULL, use it.
			if valPtr != nil {
				_ = valPtr
			}
		}
		if slotID == 2 || slotID == 85 {
			// Py_mod_exec: int (*)(PyModuleDef*, void* module)
			// Defer to exec_slots registry for loader.
			RegisterExecSlot(modVal, valPtr)
		}
	}
}

// Exec slots registry for multi-phase: loader will run these after PyModuleDef_Init returns module.
var execSlots = map[unsafe.Pointer]unsafe.Pointer{} // module Value(ptr) -> exec fn ptr

func RegisterExecSlot(modVal val.Value, execFn unsafe.Pointer) {
	// Use stub pointer as key? ModVal ptr is header. Store by modVal.HeaderPtr().
	execSlots[unsafe.Pointer(modVal.HeaderPtr())] = execFn
}
func GetExecSlot(modVal val.Value) unsafe.Pointer {
	return execSlots[unsafe.Pointer(modVal.HeaderPtr())]
}

// For loader to run exec slots after creating module via PyModuleDef_Init (multi-phase).
func RunExecSlot(modVal val.Value) bool {
	fn := GetExecSlot(modVal)
	if fn == nil {
		return true
	}
	// Signature: int (*)(PyModuleDef*, void* module)
	// We need def pointer — stored alongside? For now, need to store def too.
	// Caller (loader) should register def+exec; this helper expects loader to have stored def.
	// Fallback: if no def, just call with nil def.
	// We don't have def here; loader will call with proper def via RunExecSlotWithDef.
	return true
}
func RunExecSlotWithDef(modVal val.Value, def unsafe.Pointer) bool {
	fn := GetExecSlot(modVal)
	if fn == nil {
		return true
	}
	modStub := val.ArenaBorrowStub(modVal)
	ret := cCallPtr2I32(fn, def, modStub)
	return ret == 0
}

func PyModule_AddObject(m unsafe.Pointer, name unsafe.Pointer, obj unsafe.Pointer) int32 {
	if m == nil || name == nil || obj == nil {
		pyErrSetTypeError("PyModule_AddObject called with NULL")
		return -1
	}
	modVal := val.ArenaFromStub(m)
	if !modVal.IsModule() {
		pyErrSetTypeError("PyModule_AddObject argument must be module")
		return -1
	}
	key := GoString(name)
	val.ArenaOwnActivate(val.DictVal(modVal.AsModule().Dict))
	// Steals reference. Static PyTypeObject* pointers live in typeReverse, not handleTable.
	if t := val.ArenaTypeFromShadow(obj); t != nil {
		modVal.AsModule().Dict.Set(val.InternString(key), val.TypeVal(t))
		return 0
	}
	objVal := val.ArenaFromStub(obj)
	modVal.AsModule().Dict.Set(val.InternString(key), objVal)
	_Py_DecRef(obj)
	return 0
}
func PyModule_AddObjectRef(m unsafe.Pointer, name unsafe.Pointer, obj unsafe.Pointer) int32 {
	// Non-stealing: same as AddObject but we need to incref? Our Value is borrowed; adding to dict keeps it alive via dict's Value copy (Go heap). No refcount change needed because Go GC handles Value lifetime, and handle table keeps stub separate? But object was created via ArenaToStub with refcnt=1; if we just store Value in dict without incref, stub refcnt stays 1 (owned by caller). When caller DECREFs stub to 0, handle table cleared, but dict still holds Value copy (Go heap object still alive via dict). Next ToStub for that Value would recreate stub (different address). That's okay but identity changes. For AddObjectRef, we should incref to keep stub alive as long as module holds it.
	// Implement incref: get stub, increment refcnt.
	if m == nil || name == nil || obj == nil {
		pyErrSetTypeError("PyModule_AddObjectRef called with NULL")
		return -1
	}
	modVal := val.ArenaFromStub(m)
	if !modVal.IsModule() {
		pyErrSetTypeError("PyModule_AddObjectRef argument must be module")
		return -1
	}
	key := GoString(name)
	val.ArenaOwnActivate(val.DictVal(modVal.AsModule().Dict))
	if t := val.ArenaTypeFromShadow(obj); t != nil {
		modVal.AsModule().Dict.Set(val.InternString(key), val.TypeVal(t))
		return 0
	}
	modVal.AsModule().Dict.Set(val.InternString(key), val.ArenaFromStub(obj))
	return 0
}
func PyModule_AddIntConstant(m unsafe.Pointer, name unsafe.Pointer, v int64) int32 {
	if m == nil || name == nil {
		pyErrSetTypeError("PyModule_AddIntConstant called with NULL")
		return -1
	}
	modVal := val.ArenaFromStub(m)
	if !modVal.IsModule() {
		pyErrSetTypeError("PyModule_AddIntConstant argument must be module")
		return -1
	}
	key := GoString(name)
	modVal.AsModule().Dict.Set(val.InternString(key), val.Int64Val(v))
	return 0
}
func PyModule_AddStringConstant(m unsafe.Pointer, name unsafe.Pointer, v unsafe.Pointer) int32 {
	if m == nil || name == nil || v == nil {
		pyErrSetTypeError("PyModule_AddStringConstant called with NULL")
		return -1
	}
	modVal := val.ArenaFromStub(m)
	if !modVal.IsModule() {
		pyErrSetTypeError("PyModule_AddStringConstant argument must be module")
		return -1
	}
	key := GoString(name)
	valStr := GoString(v)
	modVal.AsModule().Dict.Set(val.InternString(key), val.NewStringVal(valStr))
	return 0
}
func PyModule_GetState(m unsafe.Pointer) unsafe.Pointer {
	if m == nil {
		return nil
	}
	if buf, ok := modStates[cPtrAddr(m)]; ok {
		if len(buf) == 0 {
			return nil
		}
		return unsafe.Pointer(&buf[0])
	}
	return nil
}

// Capsule
var (
	capsuleType     *val.PyType
	capsuleTypeOnce sync.Once
)

func getCapsuleType() *val.PyType {
	capsuleTypeOnce.Do(func() {
		t := val.MustNewType("PyCapsule", []*val.PyType{val.ObjectType}, nil)
		t.CExtBasicsize = 64
		capsuleType = t
	})
	return capsuleType
}

func PyCapsule_New(ptr unsafe.Pointer, name unsafe.Pointer, dtor unsafe.Pointer) unsafe.Pointer {
	capsVal := val.NewInstanceOfType(getCapsuleType())
	capsStub := val.ArenaToStub(capsVal)
	hasName := name != nil
	capsuleName := ""
	if hasName {
		capsuleName = GoString(name)
	}
	inst := capsVal.AsInstance()
	// Store capsule metadata on the object itself so it survives copied stubs
	// (CVM bridge round-trips, stub recreation after C DECREF, etc.).
	inst.SetAttr(val.InternString("__capsule_name__"), val.NewStringVal(capsuleName))
	inst.SetAttr(val.InternString("__capsule_has_name__"), val.BoolVal(hasName))
	inst.SetAttr(val.InternString("__capsule_ptr__"), val.Int64Val(int64(uintptr(ptr))))
	inst.SetAttr(val.InternString("__capsule_dtor__"), val.Int64Val(int64(uintptr(dtor))))
	inst.SetAttr(val.InternString("__capsule_ctx__"), val.Int64Val(0))
	SetCapsuleWithName(capsStub, ptr, dtor, capsuleName, hasName)
	if hasName && capsuleName != "" {
		// Register the capsule under its C name so PyCapsule_Import can resolve
		// it without a module-attribute round-trip (which copies values across
		// the CVM bridge and can lose mutations). Removed again on dealloc.
		RegisterCapsuleByName(capsuleName, capsStub)
	}
	return capsStub
}
func PyCapsule_GetPointer(caps unsafe.Pointer, name unsafe.Pointer) unsafe.Pointer {
	if caps == nil {
		pyErrSetTypeError("PyCapsule_GetPointer called with NULL")
		return nil
	}
	info, ok := GetCapsuleInfo(caps)
	if !ok {
		pyErrSetTypeError("PyCapsule_GetPointer called with invalid capsule")
		return nil
	}
	if name == nil {
		if info.hasName {
			pyErrSetValueError("PyCapsule_GetPointer called with incorrect name")
			return nil
		}
	} else if !info.hasName || info.name != GoString(name) {
		pyErrSetValueError("PyCapsule_GetPointer called with incorrect name")
		return nil
	}
	return cAddrPtr(info.ptr)
}

// PyCapsule_Import implements CPython's
//
//	void *PyCapsule_Import(const char *name, int no_inherit)
//
// It resolves "module.attr", fetches the attribute (which must be a capsule) and
// returns the capsule's inner pointer — not the capsule object.
func PyCapsule_Import(name unsafe.Pointer, noInst int32) unsafe.Pointer {
	if name == nil {
		pyErrSetTypeError("PyCapsule_Import called with NULL")
		return nil
	}
	_ = noInst
	nameStr := GoString(name)
	if nameStr == "datetime.datetime_CAPI" {
		if ptr := ensureDateTimeCAPI(); ptr != nil {
			return ptr
		}
	}
	// Direct registry hit: a C extension registered the dotted name explicitly.
	if v, ok := capsuleByName[nameStr]; ok {
		if info, ok := capsuleInfoFromValue(v); ok {
			return cAddrPtr(info.ptr)
		}
	}
	// CPython semantics: split into module + attribute, import the module, fetch
	// the attribute capsule, and hand back its inner pointer. The module and
	// attribute names are passed as object stubs so no C string has to be built.
	if dot := strings.LastIndexByte(nameStr, '.'); dot > 0 {
		modName := nameStr[:dot]
		attr := nameStr[dot+1:]
		modNameStub := val.ArenaToStub(val.NewStringVal(modName))
		modStub := PyImport_Import(modNameStub)
		_Py_DecRef(modNameStub)
		if modStub != nil {
			attrNameStub := val.ArenaToStub(val.NewStringVal(attr))
			attrStub := PyObject_GetAttr(modStub, attrNameStub)
			_Py_DecRef(attrNameStub)
			_Py_DecRef(modStub)
			if attrStub != nil {
				if ptr, _, ok := GetCapsule(attrStub); ok {
					_Py_DecRef(attrStub)
					return ptr
				}
				_Py_DecRef(attrStub)
				pyErrSetTypeError("PyCapsule_Import: \"" + nameStr + "\" is not a capsule")
				return nil
			}
		}
		if !HasError() {
			pyErrSetString(val.ImportErrorType, "PyCapsule_Import could not import \""+nameStr+"\"")
		}
		return nil
	}
	pyErrSetString(val.ImportErrorType, "PyCapsule_Import could not import \""+nameStr+"\"")
	return nil
}

// pyDateTimeCAPI matches CPython 3.15 Include/datetime.h PyDateTime_CAPI (15 pointers).
type pyDateTimeCAPI struct {
	DateType                      uintptr
	DateTimeType                  uintptr
	TimeType                      uintptr
	DeltaType                     uintptr
	TZInfoType                    uintptr
	TimeZoneUTC                   uintptr
	DateFromDate                  uintptr
	DateTimeFromDateAndTime       uintptr
	TimeFromTime                  uintptr
	DeltaFromDelta                uintptr
	TimeZoneFromTimeZone          uintptr
	DateTimeFromTimestamp         uintptr
	DateFromTimestamp             uintptr
	DateTimeFromDateAndTimeAndFld uintptr
	TimeFromTimeAndFold           uintptr
}

var (
	dtCAPIMu     sync.Mutex
	dtCAPIPtr    unsafe.Pointer
	dtCAPIPinner runtime.Pinner
	dtDateCls    val.Value
	dtDTCls      val.Value
	dtTimeCls    val.Value
	dtDeltaCls   val.Value
	dtTZCls      val.Value
)

func dtCallCtor(tpPtr unsafe.Pointer, fallback val.Value, args []val.Value, kwNames []val.Value) unsafe.Pointer {
	ctx := CurrentContext()
	if ctx == nil {
		pyErrSetString(val.RuntimeErrorType, "datetime C-API called without context")
		return nil
	}
	var cls val.Value
	if t := resolveTypeArg(tpPtr); t != nil {
		cls = val.TypeVal(t)
	} else {
		cls = fallback
	}
	var res val.Value
	var rec any
	func() {
		defer func() { rec = recover() }()
		res = ctx.Call(cls, args, kwNames)
	}()
	if rec != nil {
		if ev, ok := rec.(val.Value); ok {
			SetError(ev)
		} else {
			pyErrSetString(val.RuntimeErrorType, "datetime constructor failed")
		}
		return nil
	}
	if ctx.HasException() {
		return nil
	}
	return val.ArenaToStub(res)
}

func dtDateFromDate(y, m, d int32, tp unsafe.Pointer) unsafe.Pointer {
	return dtCallCtor(tp, dtDateCls, []val.Value{val.Int64Val(int64(y)), val.Int64Val(int64(m)), val.Int64Val(int64(d))}, nil)
}

func dtDateTimeFromDateAndTime(y, m, d, hour, minute, sec, us int32, tz, tp unsafe.Pointer) unsafe.Pointer {
	tzVal := val.NoneVal()
	if tz != nil {
		tzVal = val.ArenaFromStub(tz)
	}
	return dtCallCtor(tp, dtDTCls, []val.Value{
		val.Int64Val(int64(y)), val.Int64Val(int64(m)), val.Int64Val(int64(d)),
		val.Int64Val(int64(hour)), val.Int64Val(int64(minute)), val.Int64Val(int64(sec)),
		val.Int64Val(int64(us)), tzVal,
	}, nil)
}

func dtTimeFromTime(hour, minute, sec, us int32, tz, tp unsafe.Pointer) unsafe.Pointer {
	tzVal := val.NoneVal()
	if tz != nil {
		tzVal = val.ArenaFromStub(tz)
	}
	return dtCallCtor(tp, dtTimeCls, []val.Value{
		val.Int64Val(int64(hour)), val.Int64Val(int64(minute)), val.Int64Val(int64(sec)),
		val.Int64Val(int64(us)), tzVal,
	}, nil)
}

func dtDeltaFromDelta(days, secs, usecs, norm int32, tp unsafe.Pointer) unsafe.Pointer {
	_ = norm
	return dtCallCtor(tp, dtDeltaCls, []val.Value{
		val.Int64Val(int64(days)), val.Int64Val(int64(secs)), val.Int64Val(int64(usecs)),
	}, nil)
}

func dtTimeZoneFromTimeZone(offset, name unsafe.Pointer) unsafe.Pointer {
	args := []val.Value{val.ArenaFromStub(offset)}
	if name != nil {
		args = append(args, val.ArenaFromStub(name))
	}
	return dtCallCtor(nil, dtTZCls, args, nil)
}

func dtDateTimeFromTimestamp(cls, args, kwds unsafe.Pointer) unsafe.Pointer {
	ctx := CurrentContext()
	if ctx == nil {
		return nil
	}
	cVal := dtDTCls
	if t := resolveTypeArg(cls); t != nil {
		cVal = val.TypeVal(t)
	}
	fn := val.GetAttrCtx(ctx, cVal, val.InternString("fromtimestamp"))
	if ctx.HasException() {
		return nil
	}
	var callArgs []val.Value
	if args != nil {
		av := val.ArenaFromStub(args)
		if av.IsTuple() {
			callArgs = append(callArgs, av.AsTuple().Items...)
		}
	}
	var kwNames []val.Value
	if kwds != nil {
		kv := val.ArenaFromStub(kwds)
		if kv.IsDict() {
			for _, it := range kv.AsDict().Items() {
				kwNames = append(kwNames, it.Key)
				callArgs = append(callArgs, it.Value)
			}
		}
	}
	res := ctx.Call(fn, callArgs, kwNames)
	if ctx.HasException() {
		return nil
	}
	return val.ArenaToStub(res)
}

func dtDateFromTimestamp(cls, args unsafe.Pointer) unsafe.Pointer {
	ctx := CurrentContext()
	if ctx == nil {
		return nil
	}
	cVal := dtDateCls
	if t := resolveTypeArg(cls); t != nil {
		cVal = val.TypeVal(t)
	}
	fn := val.GetAttrCtx(ctx, cVal, val.InternString("fromtimestamp"))
	if ctx.HasException() {
		return nil
	}
	var callArgs []val.Value
	if args != nil {
		av := val.ArenaFromStub(args)
		if av.IsTuple() {
			callArgs = append(callArgs, av.AsTuple().Items...)
		}
	}
	res := ctx.Call(fn, callArgs, nil)
	if ctx.HasException() {
		return nil
	}
	return val.ArenaToStub(res)
}

func dtDateTimeFromDateAndTimeAndFold(y, m, d, hour, minute, sec, us int32, tz unsafe.Pointer, fold int32, tp unsafe.Pointer) unsafe.Pointer {
	tzVal := val.NoneVal()
	if tz != nil {
		tzVal = val.ArenaFromStub(tz)
	}
	return dtCallCtor(tp, dtDTCls, []val.Value{
		val.Int64Val(int64(y)), val.Int64Val(int64(m)), val.Int64Val(int64(d)),
		val.Int64Val(int64(hour)), val.Int64Val(int64(minute)), val.Int64Val(int64(sec)),
		val.Int64Val(int64(us)), tzVal, val.Int64Val(int64(fold)),
	}, []val.Value{val.InternString("fold")})
}

func dtTimeFromTimeAndFold(hour, minute, sec, us int32, tz unsafe.Pointer, fold int32, tp unsafe.Pointer) unsafe.Pointer {
	tzVal := val.NoneVal()
	if tz != nil {
		tzVal = val.ArenaFromStub(tz)
	}
	return dtCallCtor(tp, dtTimeCls, []val.Value{
		val.Int64Val(int64(hour)), val.Int64Val(int64(minute)), val.Int64Val(int64(sec)),
		val.Int64Val(int64(us)), tzVal, val.Int64Val(int64(fold)),
	}, []val.Value{val.InternString("fold")})
}

func ensureDateTimeCAPI() unsafe.Pointer {
	dtCAPIMu.Lock()
	defer dtCAPIMu.Unlock()
	if dtCAPIPtr != nil {
		return dtCAPIPtr
	}
	ctx := CurrentContext()
	if ctx == nil {
		return nil
	}
	modNameStub := val.ArenaToStub(val.NewStringVal("datetime"))
	modStub := PyImport_Import(modNameStub)
	_Py_DecRef(modNameStub)
	if modStub == nil {
		return nil
	}
	dtMod := val.ArenaFromStub(modStub)
	_Py_DecRef(modStub)

	getA := func(name string) val.Value {
		v := val.GetAttrCtx(ctx, dtMod, val.InternString(name))
		if ctx.HasException() {
			ctx.ClearException()
			return val.NoneVal()
		}
		return v
	}
	dtDateCls = getA("date")
	dtDTCls = getA("datetime")
	dtTimeCls = getA("time")
	dtDeltaCls = getA("timedelta")
	tzInfoCls := getA("tzinfo")
	dtTZCls = getA("timezone")
	var utcVal val.Value
	if !dtTZCls.IsNone() {
		utcVal = val.GetAttrCtx(ctx, dtTZCls, val.InternString("utc"))
		if ctx.HasException() {
			ctx.ClearException()
			utcVal = val.NoneVal()
		}
	}
	toTypePtr := func(v val.Value, basicsize int) unsafe.Pointer {
		if v.IsType() {
			tp := v.AsType()
			// Preserve mirror-type identity: writing tp.Basicsize would flip
			// FlagHasCExtBase on pure-CVM mirror types (see cvm_bridge.go).
			if basicsize > tp.CExtBasicsize {
				tp.CExtBasicsize = basicsize
			}
			p := val.ArenaShadowType(tp)
			if p != nil && basicsize > 0 {
				*(*int64)(unsafe.Add(p, 32)) = int64(basicsize)
			}
			return p
		}
		return val.ArenaBorrowStub(v)
	}
	dateFromDate, dtFromDT, timeFromTime, deltaFromDelta, tzFromTZ, dtFromTS, dateFromTS, dtFromDTFold, timeFromTimeFold := initDateTimeCAPICallbackPtrs()
	c := &pyDateTimeCAPI{
		DateType:                      cPtrAddr(toTypePtr(dtDateCls, 32)),
		DateTimeType:                  cPtrAddr(toTypePtr(dtDTCls, 48)),
		TimeType:                      cPtrAddr(toTypePtr(dtTimeCls, 40)),
		DeltaType:                     cPtrAddr(toTypePtr(dtDeltaCls, 40)),
		TZInfoType:                    cPtrAddr(toTypePtr(tzInfoCls, 0)),
		TimeZoneUTC:                   cPtrAddr(val.ArenaBorrowStub(utcVal)),
		DateFromDate:                  dateFromDate,
		DateTimeFromDateAndTime:       dtFromDT,
		TimeFromTime:                  timeFromTime,
		DeltaFromDelta:                deltaFromDelta,
		TimeZoneFromTimeZone:          tzFromTZ,
		DateTimeFromTimestamp:         dtFromTS,
		DateFromTimestamp:             dateFromTS,
		DateTimeFromDateAndTimeAndFld: dtFromDTFold,
		TimeFromTimeAndFold:           timeFromTimeFold,
	}
	dtCAPIPinner.Pin(c)
	dtCAPIPtr = unsafe.Pointer(c)
	return dtCAPIPtr
}

// capsule name registry for Import
var capsuleByName = make(map[string]val.Value)

func RegisterCapsuleByName(name string, stub unsafe.Pointer) {
	v := val.ArenaFromStub(stub)
	capsuleMu.Lock()
	capsuleByName[name] = v
	capsuleMu.Unlock()
}

// UnregisterCapsule removes the names and stub entry for this capsule. An
// alternate stub for the same object stays registered.
func UnregisterCapsule(stub unsafe.Pointer) {
	var obj uintptr
	var v val.Value
	if stub != nil {
		v = val.ArenaFromStub(stub)
		if v.HeaderPtr() != nil {
			obj = uintptr(unsafe.Pointer(v.HeaderPtr()))
		}
	}
	capsuleMu.Lock()
	if v.HeaderPtr() != nil {
		for name, cv := range capsuleByName {
			if cv.HeaderPtr() == v.HeaderPtr() {
				delete(capsuleByName, name)
			}
		}
	}
	delete(capsules, cPtrAddr(stub))
	if obj != 0 {
		delete(capsulesByObj, obj)
	}
	capsuleMu.Unlock()
}
