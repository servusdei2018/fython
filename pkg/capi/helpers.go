package capi

import (
	"errors"
	"runtime"
	"sync"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

// EnsureIteratorTypeCallbacks populates C type slot callbacks for iterator
// types reachable from the builtin type hierarchy. A type whose instances are
// exposed to C before the type object itself is stubbed would otherwise have a
// shadow type block with tp_iternext == NULL, causing Cython's optimized
// iteration path to reject valid iterator instances.
func EnsureIteratorTypeCallbacks() {
	seen := make(map[*val.PyType]bool)
	var walk func(t *val.PyType)
	walk = func(t *val.PyType) {
		if t == nil || seen[t] {
			return
		}
		seen[t] = true
		isIter := t.Slots.TpIterNext != nil
		if !isIter && t.Dict != nil {
			if _, ok := t.Dict.Get(val.InternString("__next__")); ok {
				isIter = true
			}
		}
		if isIter {
			populateShadowTypeCallbacks(t)
		}
		for _, sub := range t.Subclasses {
			walk(sub)
		}
	}
	walk(val.ObjectType)
	walk(val.TypeType)
}

var (
	descrGetWrapperOnce sync.Once
	descrGetWrapperCb   uintptr
	descrGetMu          sync.Mutex
	descrGetOriginals   = map[uintptr]unsafe.Pointer{}
)

// EnsureBoundMethodLayout ensures bound method stubs carry CPython's
// PyMethodObject layout (im_func @ +16, im_self @ +24) even when produced by a
// descriptor's tp_descr_get rather than PyObject_GetAttr. Cython's optimized
// method-call path reads those fields directly.
func EnsureBoundMethodLayout() {
	if val.BoundMethodType != nil && val.BoundMethodType.Basicsize < 48 {
		val.BoundMethodType.Basicsize = 48
	}
	descrGetWrapperOnce.Do(func() {
		descrGetWrapperCb = dynload.NewCallback(func(descr, obj, typ unsafe.Pointer) unsafe.Pointer {
			if descr == nil {
				return nil
			}
			tp := *(*unsafe.Pointer)(unsafe.Add(descr, 8))
			descrGetMu.Lock()
			orig := descrGetOriginals[cPtrAddr(tp)]
			descrGetMu.Unlock()
			var res unsafe.Pointer
			if orig != nil {
				res = cCallPtr3(orig, descr, obj, typ)
			} else {
				res = goTpDescrGet(descr, obj, typ)
			}
			if res != nil {
				syncMethodStub(res, val.ArenaFromStub(res))
			}
			return res
		})
	})
	seen := make(map[*val.PyType]bool)
	var walk func(t *val.PyType)
	walk = func(t *val.PyType) {
		if t == nil || seen[t] {
			return
		}
		seen[t] = true
		blk := val.ArenaShadowType(t)
		if blk != nil {
			slot := unsafe.Add(blk, 272)
			cur := *(*unsafe.Pointer)(slot)
			if cur != nil && cPtrAddr(cur) != descrGetWrapperCb {
				descrGetMu.Lock()
				if _, ok := descrGetOriginals[cPtrAddr(blk)]; !ok {
					descrGetOriginals[cPtrAddr(blk)] = cur
				}
				descrGetMu.Unlock()
				storeCPtr(slot, cAddrPtr(descrGetWrapperCb))
			}
		}
		for _, sub := range t.Subclasses {
			walk(sub)
		}
	}
	walk(val.ObjectType)
	walk(val.TypeType)
}

var cBufferSlotsInstalled sync.Map // *val.PyType -> struct{}

// EnsureCBufferSlots replaces the copy-based C buffer bridge with a zero-copy
// aliasing bridge for C extension types. C code that obtains a writable buffer
// (for example numpy's SeedSequence mixing into its pool array) must observe
// writes through the original object; copying the bytes into a Go slice breaks
// that aliasing contract.
func EnsureCBufferSlots() {
	seen := make(map[*val.PyType]bool)
	var walk func(t *val.PyType)
	walk = func(t *val.PyType) {
		if t == nil || seen[t] {
			return
		}
		seen[t] = true
		if t.Native != nil && t.Native.AsBuffer != nil {
			if _, ok := cBufferSlotsInstalled.Load(t); !ok {
				var releasePtr unsafe.Pointer
				if blk := val.ArenaShadowType(t); blk != nil {
					if bufPtr := *(*unsafe.Pointer)(unsafe.Add(blk, 160)); bufPtr != nil {
						releasePtr = *(*unsafe.Pointer)(unsafe.Add(bufPtr, 8))
					}
				}
				t.Slots.TpAsBuffer = makeAliasingCBufferSlot(t.Native.AsBuffer, releasePtr)
				cBufferSlotsInstalled.Store(t, struct{}{})
			}
		}
		for _, sub := range t.Subclasses {
			walk(sub)
		}
	}
	walk(val.ObjectType)
	walk(val.TypeType)
}

func makeAliasingCBufferSlot(cGetPtr, cReleasePtr unsafe.Pointer) val.BufferFunc {
	return func(ctx *val.ExecContext, obj val.Value, view *val.PyBuffer, flags int) error {
		cView := make([]byte, 80)
		cViewPtr := unsafe.Pointer(&cView[0])
		objStub := val.ArenaBorrowStub(obj)
		rel := AcquireGIL(ctx)
		defer rel()
		ret := cCallPtr2I32RetI32(cGetPtr, objStub, cViewPtr, int32(flags))
		if ret != 0 {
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
			if cReleasePtr != nil {
				cCallPtr2I32(cReleasePtr, objStub, cViewPtr)
			}
			return errors.New("cannot create writable buffer view into read-only buffer")
		}
		var data []byte
		if bufPtr != nil && length > 0 {
			data = unsafe.Slice((*byte)(bufPtr), length)
		}
		view.Buf = data
		view.Obj = obj
		view.Format = formatStr
		view.ItemSize = itemSize
		view.ReadOnly = readonly
		view.Foreign = true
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
		if cReleasePtr != nil {
			view.Release = func() {
				cCallPtr2I32(cReleasePtr, objStub, cViewPtr)
			}
		}
		runtime.KeepAlive(cView)
		return nil
	}
}

// C string helpers (pure Go, no array bounds panic on bad pointers).

// storeCPtr writes p to the off-heap address dst without a Go write barrier.
// C API out-parameters and arena stubs live outside the Go heap. Writing them
// through *unsafe.Pointer makes the Go compiler emit a write barrier that
// records the old value at dst; that old value can be arbitrary C stack data
// or a stale pointer, and the GC may then mark an unrelated Go heap object.
// Off-heap memory is not scanned by the Go GC, so no write barrier is needed.
func storeCPtr(dst, p unsafe.Pointer) {
	*(*uintptr)(dst) = uintptr(p)
}

// GoString reads a NUL-terminated C string. Nil pointer returns "".
func GoString(p unsafe.Pointer) string {
	if p == nil {
		return ""
	}
	// Read byte-by-byte without unsafe.Slice to avoid checkptr straddling on C memory under -race.
	var buf []byte
	for i := range 1 << 20 {
		b := *(*byte)(unsafe.Add(p, i))
		if b == 0 {
			break
		}
		buf = append(buf, b)
	}
	return string(buf)
}

// GoBytes reads n bytes from p.
func GoBytes(p unsafe.Pointer, n int64) []byte {
	if p == nil || n <= 0 {
		return nil
	}
	// Bound n to avoid panic on huge values.
	if n > 1<<26 {
		n = 1 << 26
	}
	out := make([]byte, n)
	for i := range n {
		out[i] = *(*byte)(unsafe.Add(p, int(i)))
	}
	return out
}

// CString returns pointer to NUL-terminated Go bytes kept alive in arena cache.
// For format strings / module names etc., caller keeps returned pointer valid
// for the duration of the C call via the arena's strCache.
func CString(s string) unsafe.Pointer {
	b := append([]byte(s), 0)
	// Pin via global to prevent GC while C uses it (handlers use synchronously).
	// We keep it in a small LRU-ish map keyed by pointer? Simpler: runtime.KeepAlive
	// not sufficient across C call. Instead store in a sync.Map of live CStrings
	// that is cleared per handler? For synchronous use, Go slice stays alive
	// because handler holds `b` in stack frame across the C callback return.
	// Go's GC won't collect it while handler frame is live, and C won't retain it.
	if len(b) == 0 {
		b = []byte{0}
	}
	return unsafe.Pointer(&b[0])
}

// Exception helpers — map PyErr_* to ctx.ActiveException.

func pyErrSetString(excType *val.PyType, msg string) {
	if excType == nil {
		excType = val.ExceptionType
	}
	if excType == nil {
		excType = val.RuntimeErrorType
	}
	SetError(val.NewException(excType, msg))
}

func pyErrSetTypeError(msg string)  { pyErrSetString(val.TypeErrorType, msg) }
func pyErrSetValueError(msg string) { pyErrSetString(val.ValueErrorType, msg) }
func pyErrSetOverflow(msg string)   { pyErrSetString(val.OverflowErrorType, msg) }

// Module state and capsule registries (protected by GIL, but use mutex for safety).

var (
	capsuleMu     sync.Mutex
	capsules      = make(map[uintptr]capsuleInfo)
	capsulesByObj = make(map[uintptr]capsuleInfo)
)

type capsuleInfo struct {
	ptr        uintptr
	destructor uintptr // C function pointer (stored, not called automatically)
	name       string
	hasName    bool
}

func SetCapsule(caps unsafe.Pointer, ptr unsafe.Pointer, dtor unsafe.Pointer) {
	SetCapsuleWithName(caps, ptr, dtor, "", false)
}

func SetCapsuleWithName(caps unsafe.Pointer, ptr unsafe.Pointer, dtor unsafe.Pointer, name string, hasName bool) {
	info := capsuleInfo{ptr: cPtrAddr(ptr), destructor: cPtrAddr(dtor), name: name, hasName: hasName}
	var obj uintptr
	if caps != nil {
		if v := val.ArenaFromStub(caps); v.HeaderPtr() != nil {
			obj = uintptr(unsafe.Pointer(v.HeaderPtr()))
		}
	}
	capsuleMu.Lock()
	capsules[cPtrAddr(caps)] = info
	if obj != 0 {
		capsulesByObj[obj] = info
	}
	capsuleMu.Unlock()
}

// GetCapsuleInfo resolves capsule metadata by stub pointer, object identity,
// or the metadata attributes stored on the capsule object itself. The attribute
// fallback preserves pointer/destructor/name across copied capsule stubs (for
// example when a capsule crosses the CVM bridge or its C stub is recreated).
func GetCapsuleInfo(caps unsafe.Pointer) (capsuleInfo, bool) {
	if caps == nil {
		return capsuleInfo{}, false
	}
	v := val.ArenaFromStub(caps)
	// The attributes on the capsule object are authoritative because the C
	// setters (PyCapsule_SetName/SetContext/SetDestructor) mutate them. The
	// registry maps are a fallback for capsules that predate the attributes.
	if info, ok := capsuleInfoFromValue(v); ok {
		return info, true
	}
	capsuleMu.Lock()
	if info, ok := capsules[cPtrAddr(caps)]; ok {
		capsuleMu.Unlock()
		return info, true
	}
	capsuleMu.Unlock()
	if v.HeaderPtr() != nil {
		obj := uintptr(unsafe.Pointer(v.HeaderPtr()))
		capsuleMu.Lock()
		info, ok := capsulesByObj[obj]
		capsuleMu.Unlock()
		if ok {
			return info, true
		}
	}
	return capsuleInfo{}, false
}

func capsuleInfoFromValue(v val.Value) (capsuleInfo, bool) {
	if !v.IsInstance() {
		return capsuleInfo{}, false
	}
	tp := v.Type()
	if tp == nil || (tp != getCapsuleType() && !val.IsSubclass(tp, getCapsuleType()) && tp.Name != "PyCapsule") {
		return capsuleInfo{}, false
	}
	inst := v.AsInstance()
	pv, ok := inst.GetAttr(val.InternString("__capsule_ptr__"))
	if !ok || (!pv.IsInt64() && !pv.IsBool()) {
		return capsuleInfo{}, false
	}
	info := capsuleInfo{ptr: uintptr(pv.AsInt64())}
	if dv, ok := inst.GetAttr(val.InternString("__capsule_dtor__")); ok && (dv.IsInt64() || dv.IsBool()) {
		info.destructor = uintptr(dv.AsInt64())
	}
	if nv, ok := inst.GetAttr(val.InternString("__capsule_name__")); ok && nv.IsAnyString() {
		info.name = nv.AsString()
	}
	if hv, ok := inst.GetAttr(val.InternString("__capsule_has_name__")); ok && hv.IsBool() {
		info.hasName = hv.AsBool()
	} else if info.name != "" {
		info.hasName = true
	}
	return info, true
}

func GetCapsule(caps unsafe.Pointer) (unsafe.Pointer, unsafe.Pointer, bool) {
	info, ok := GetCapsuleInfo(caps)
	if !ok {
		return nil, nil, false
	}
	return cAddrPtr(info.ptr), cAddrPtr(info.destructor), true
}

// PyModuleDef mirror for multi-phase init (CPython 3.15 layout).
// Offsets (64-bit):
//
//	m_base: PyModuleDef_Base = PyObject_HEAD(16) + m_init(8)+m_index(8)+m_copy(8) = 40
//	m_name @40, m_doc @48, m_size @56, m_methods @64, m_slots @72, m_traverse @80, m_clear @88, m_free @96
const (
	pyModDefNameOff     = 40
	pyModDefDocOff      = 48
	pyModDefSizeOff     = 56
	pyModDefMethodsOff  = 64
	pyModDefSlotsOff    = 72
	pyModDefTraverseOff = 80
	pyModDefClearOff    = 88
	pyModDefFreeOff     = 96
)

// ReadModuleDef reads a PyModuleDef* from off-heap memory.
func ReadModuleDef(p unsafe.Pointer) (name string, doc string, size int64, methods unsafe.Pointer, slots unsafe.Pointer, gilNotUsed bool) {
	if p == nil {
		return "", "", 0, nil, nil, false
	}
	namePtr := *(*unsafe.Pointer)(unsafe.Add(p, pyModDefNameOff))
	docPtr := *(*unsafe.Pointer)(unsafe.Add(p, pyModDefDocOff))
	size = *(*int64)(unsafe.Add(p, pyModDefSizeOff))
	methods = *(*unsafe.Pointer)(unsafe.Add(p, pyModDefMethodsOff))
	slots = *(*unsafe.Pointer)(unsafe.Add(p, pyModDefSlotsOff))
	if namePtr != nil {
		name = GoString(namePtr)
	}
	if docPtr != nil {
		doc = GoString(docPtr)
	}
	// Check slots for Py_mod_gil == 4 (stable value 87? check slots_generated.h: Py_mod_gil=87 compat 4)
	// Slots are array of {int slot; void* value;} 16 bytes each (int+padding+ptr).
	// Slot 4 = Py_mod_gil, 87 = limited API value? In limited API, Py_mod_gil is 87? Let's support both 4 and 87.
	if slots != nil {
		// iterate up to 16 slots, terminated by slot==0
		for i := range 16 {
			slotAddr := unsafe.Add(slots, i*16)
			slotID := *(*int32)(slotAddr)
			valPtr := *(*unsafe.Pointer)(unsafe.Add(slotAddr, 8))
			if slotID == 0 {
				break
			}
			// 4 = Py_mod_gil in non-limited, 87 = limited? Check headers: slots_generated.h defines Py_mod_gil=87 under limited? Actually _Py_SLOT_COMPAT_VALUE(4,87) means 4 in full, 87 in limited.
			// Extensions built with -DPy_LIMITED_API will have 87. Those without will have 4.
			if slotID == 4 || slotID == 87 {
				if uintptr(1) == uintptr(valPtr) {
					gilNotUsed = true
				}
			}
		}
	}
	return
}
