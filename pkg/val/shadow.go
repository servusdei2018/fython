package val

import (
	"maps"
	"math"
	"math/big"
	"sync"
	"sync/atomic"
	"unsafe"
)

// Shadow PyObject arena — off-heap 32-byte stubs bridging C PyObject* layout
// to fython's 16-byte Value representation.
//
// Layout (spec §2.2):
//
//	struct PyObjectStub {
//	  ssize_t       ob_refcnt;   // 0
//	  PyTypeObject* ob_type;     // 8
//	  uint64_t      handle_idx;  // 16
//	  uint64_t      flags_data;  // 24
//	}
const (
	StubSize       = 32
	StubOffRefcnt  = 0
	StubOffType    = 8
	StubOffHandle  = 16
	StubOffFlags   = 24
	ImmortalRefcnt = int64(1) << 30
	TypeBlockSize  = 1024
	// CustomPayloadPrefixSize is the off-heap prefix before a C instance's PyObject*.
	// Layout: [handle uint64][magic uint64][PyObject basicsize bytes].
	CustomPayloadPrefixSize = 16
	CustomPayloadMagic      = uint64(0x46595453313233) // "FyTS123"
)

type arenaPage struct {
	base uintptr
	size int
	next int
}

// stubLoc stores an off-heap stub's page and offset without putting a Go
// pointer in the freelist slices.
type stubLoc struct {
	page uint32
	off  uint32
}

type typePage struct {
	base uintptr
	size int
	next int
}

// ptrAddr converts an off-heap pointer to an integer address for storage in
// Go maps, slices, and structs. Off-heap mmap addresses must never be stored
// in Go pointer-typed memory: the GC write barrier treats them as Go heap
// pointers and can report a bad pointer or a free object when an address
// happens to fall inside a Go heap span.
func ptrAddr(p unsafe.Pointer) uintptr { return uintptr(p) }

// addrPtr converts a stored off-heap address back to a pointer. The
// indirection through a local uintptr keeps go vet's unsafeptr check clean.
func addrPtr(u uintptr) unsafe.Pointer {
	if u == 0 {
		return nil
	}
	return *(*unsafe.Pointer)(unsafe.Pointer(&u))
}

// storeOffHeapPtr writes p to the off-heap address dst without a Go write
// barrier. Arena stubs and C buffers are not scanned by the Go GC; a write
// barrier on them records the old off-heap value and can mark unrelated Go
// heap objects when that value is stale.
func storeOffHeapPtr(dst, p unsafe.Pointer) {
	*(*uintptr)(dst) = uintptr(p)
}

func arenaBytes(base uintptr, size int) []byte {
	if size <= 0 {
		return nil
	}
	return unsafe.Slice((*byte)(addrPtr(base)), size)
}

func errString(err error) string {
	if err == nil {
		return "mmap returned null"
	}
	return err.Error()
}

func (a *ShadowArena) reverseStub(v Value) (unsafe.Pointer, bool) {
	u, ok := a.reverse[v]
	if !ok {
		return nil, false
	}
	return addrPtr(u), true
}

func (a *ShadowArena) setReverse(v Value, p unsafe.Pointer) {
	a.reverse[v] = ptrAddr(p)
}

// CDeallocHook is invoked when a C instance's off-heap stub is deallocated
// (refcount 0 from C) or when Go GC collects it (AddCleanup). capi sets this
// to bridge to the C tp_dealloc slot. val never imports capi (avoids cycle).
var CDeallocHook func(v Value)

// ShadowTypeInitHook is registered by capi to populate C type slot callbacks
// (tp_new, tp_init, tp_basicsize, metadata) when a new shadow type block is allocated.
var ShadowTypeInitHook func(t *PyType)

// ShadowTypeSlotsHook is registered by capi to populate only the C function-pointer
// slots (tp_as_mapping, tp_repr, tp_str, etc.) when an instance of a previously
// unshadowed type is first shadowed, without allocating metadata stubs.
var ShadowTypeSlotsHook func(t *PyType)

// Default CPython PyTypeObject callbacks registered by capi so lazily shadowed
// pure-Python classes expose valid tp_alloc/tp_free/tp_new/tp_init/tp_dealloc
// pointers to C/Rust extensions (e.g., pydantic_core).
var (
	ShadowDefaultTpAlloc   atomic.Uintptr
	ShadowDefaultTpFree    atomic.Uintptr
	ShadowDefaultTpNew     atomic.Uintptr
	ShadowDefaultTpInit    atomic.Uintptr
	ShadowDefaultTpDealloc atomic.Uintptr
)

// customStubInfo consolidates per-custom-stub metadata (allocation size,
// handle index, and compact-stub kind) into a single map entry so each stub
// allocation performs one map write instead of three.
type customStubInfo struct {
	size    int
	handle  uint64
	kind    uint8
	subKind uint8
}

// ShadowArena holds handle table + reverse identity maps + freelist.
type ShadowArena struct {
	mu            sync.Mutex
	pages         []arenaPage
	freeStubs     []stubLoc
	handleTable   []Value
	freeHandles   []uint64
	reverse       map[Value]uintptr
	typeMap       map[*PyType]uintptr
	typeSlotsDone map[*PyType]struct{}
	typeReverse   map[uintptr]*PyType
	typeNames     map[uintptr][]byte
	strCache      map[uintptr][]byte
	typePages     []typePage
	freeTypeBlk   []uintptr
	immortalDone  bool
	immortalStubs map[Value]uintptr
	boolTrueStub  uintptr
	boolFalseStub uintptr
	// Custom (tp_basicsize > 16) allocation: side map keyed by returned PyObject* base.
	customPages     []arenaPage
	customStubs     map[uintptr]customStubInfo // base -> size/handle/kind
	listMirrorReady map[uintptr]struct{}
	customPinners   map[uintptr]*PinnerState
	typeDataOffsets map[*PyType]int
	// Deferred stub free list keeps non-custom PyObject* addresses unique
	// during a C-API call (matching CPython pointer-identity semantics).
	deferFreeDepth    int
	deferredFreeStubs []stubLoc
	scopeLists        []uintptr
	// Cached shadow type blocks for hot builtin types (avoids typeMap lookup per stub).
	strTypeBlk   uintptr
	bytesTypeBlk uintptr
	tupleTypeBlk uintptr
	listTypeBlk  uintptr
	dictTypeBlk  uintptr
	intTypeBlk   uintptr
	floatTypeBlk uintptr
	// Go-side ownership ledger: owner header address -> retained child refs.
	ledger         map[uintptr]*ownerLedger
	visibleOwners  sync.Map // owner header address -> weak.Pointer[ObjectHeader]
	pendingDealloc []uintptr
}

func (a *ShadowArena) cacheBuiltinTypeBlkLocked(t *PyType, blk unsafe.Pointer) {
	switch t {
	case StrType:
		a.strTypeBlk = ptrAddr(blk)
	case BytesType:
		a.bytesTypeBlk = ptrAddr(blk)
	case TupleType:
		a.tupleTypeBlk = ptrAddr(blk)
	case ListType:
		a.listTypeBlk = ptrAddr(blk)
	case DictType:
		a.dictTypeBlk = ptrAddr(blk)
	case IntType:
		a.intTypeBlk = ptrAddr(blk)
	case FloatType:
		a.floatTypeBlk = ptrAddr(blk)
	}
}

const (
	customKindNone       uint8 = 0
	customKindUnicode    uint8 = 1
	customKindTuple      uint8 = 2
	customKindList       uint8 = 3
	customKindFloat      uint8 = 4
	customKindBytes      uint8 = 5
	customKindLong       uint8 = 6
	customKindDict       uint8 = 7
	customKindMemoryView uint8 = 8
	customKindDateTime   uint8 = 9
	customKindByteArray  uint8 = 10
	customKindSlice      uint8 = 11
	customKindComplex    uint8 = 12
)

// ShadowDateTimePacker extracts CPython PyDateTime_Date/Time/DateTime/Delta
// fields from native datetime instances so C extensions reading datetime.h
// structs directly observe exact field bytes.
// kind: 0 = not datetime/timedelta, 1 = date, 2 = time, 3 = datetime, 4 = timedelta.
var ShadowDateTimePacker func(v Value) (kind uint8, data [12]byte, fold byte, tz Value)

// DateTimeNewHook constructs initialized datetime.date, datetime.time,
// datetime.datetime, or datetime.timedelta subclass instances from tp_new.
var DateTimeNewHook func(ctx *ExecContext, tp *PyType, args []Value, kwnames []Value) (Value, bool)

func dateTimeTypeKind(tp *PyType) uint8 {
	if tp == nil {
		return 0
	}
	mro := tp.MRO
	if len(mro) == 0 {
		mro = []*PyType{tp}
	}
	for _, base := range mro {
		if base == nil {
			continue
		}
		var k uint8
		switch base.Name {
		case "date":
			k = 1
		case "time":
			k = 2
		case "datetime":
			k = 3
		case "timedelta":
			k = 4
		default:
			continue
		}
		if base.Dict != nil {
			if mod, ok := base.Dict.Get(InternString("__module__")); ok && mod.IsAnyString() && mod.AsString() == "datetime" {
				return k
			}
		}
	}
	return 0
}

// IsDateTimeSubclass reports whether tp is datetime.date, datetime.time,
// datetime.datetime, datetime.timedelta, or a subclass thereof.
func IsDateTimeSubclass(tp *PyType) bool {
	return dateTimeTypeKind(tp) != 0
}

func isDateTimeInstance(v Value) uint8 {
	if !v.IsInstance() {
		return 0
	}
	return dateTimeTypeKind(v.Type())
}

func dtReadAttr(v Value, tp *PyType, name string) (Value, bool) {
	key := InternString(name)
	if val, ok := v.AsInstance().GetAttr(key); ok {
		return val, true
	}
	if tp.Slots.TpGetAttr != nil {
		res := tp.Slots.TpGetAttr(nil, v, key)
		if res.ptr != nil || res.num != 0 {
			return res, true
		}
	}
	return NoneVal(), false
}

func dtReadInt(v Value, tp *PyType, pub string) int {
	if r, ok := dtReadAttr(v, tp, pub); ok && r.IsInt64() {
		return int(r.AsInt64())
	}
	return 0
}

func extractDateTimeFields(v Value) (uint8, [12]byte, byte, Value) {
	if ShadowDateTimePacker != nil {
		if k, d, f, tz := ShadowDateTimePacker(v); k != 0 {
			return k, d, f, tz
		}
	}
	k := isDateTimeInstance(v)
	var data [12]byte
	if k == 0 {
		return 0, data, 0, NoneVal()
	}
	tp := v.Type()
	switch k {
	case 1:
		y := dtReadInt(v, tp, "year")
		m := dtReadInt(v, tp, "month")
		d := dtReadInt(v, tp, "day")
		data[0], data[1], data[2], data[3] = byte(y>>8), byte(y&0xFF), byte(m), byte(d)
		return 1, data, 0, NoneVal()
	case 2:
		h := dtReadInt(v, tp, "hour")
		mi := dtReadInt(v, tp, "minute")
		s := dtReadInt(v, tp, "second")
		us := dtReadInt(v, tp, "microsecond")
		fold := byte(dtReadInt(v, tp, "fold"))
		tz, _ := dtReadAttr(v, tp, "tzinfo")
		data[0], data[1], data[2] = byte(h), byte(mi), byte(s)
		data[3], data[4], data[5] = byte(us>>16), byte((us>>8)&0xFF), byte(us&0xFF)
		return 2, data, fold, tz
	case 3:
		y := dtReadInt(v, tp, "year")
		m := dtReadInt(v, tp, "month")
		d := dtReadInt(v, tp, "day")
		h := dtReadInt(v, tp, "hour")
		mi := dtReadInt(v, tp, "minute")
		s := dtReadInt(v, tp, "second")
		us := dtReadInt(v, tp, "microsecond")
		fold := byte(dtReadInt(v, tp, "fold"))
		tz, _ := dtReadAttr(v, tp, "tzinfo")
		data[0], data[1], data[2], data[3] = byte(y>>8), byte(y&0xFF), byte(m), byte(d)
		data[4], data[5], data[6] = byte(h), byte(mi), byte(s)
		data[7], data[8], data[9] = byte(us>>16), byte((us>>8)&0xFF), byte(us&0xFF)
		return 3, data, fold, tz
	case 4:
		days := int32(dtReadInt(v, tp, "days"))
		secs := int32(dtReadInt(v, tp, "seconds"))
		us := int32(dtReadInt(v, tp, "microseconds"))
		data[0], data[1], data[2], data[3] = byte(days), byte(days>>8), byte(days>>16), byte(days>>24)
		data[4], data[5], data[6], data[7] = byte(secs), byte(secs>>8), byte(secs>>16), byte(secs>>24)
		data[8], data[9], data[10], data[11] = byte(us), byte(us>>8), byte(us>>16), byte(us>>24)
		return 4, data, 0, NoneVal()
	}
	return 0, data, 0, NoneVal()
}

const (
	pyBytesSizeOff = 0x10
	pyBytesHashOff = 0x18
	pyBytesDataOff = 0x20
)

const (
	// CPython 3.15 arm64 compact unicode offsets.
	pyUnicodeLenOff       = 0x10
	pyUnicodeHashOff      = 0x18
	pyUnicodeStateOff     = 0x20
	pyASCIIObjectSize     = 0x28
	pyCompactUnicodeSize  = 0x38
	pyUnicodeStateCompact = 1 << 5
	pyUnicodeStateASCII   = 1 << 6
	pyUnicodeKindShift    = 2
	pyUnicodeKindMask     = 0x7
	pyTupleSizeOff        = 0x10
	pyTupleHashOff        = 0x18
	pyTupleItemsOff       = 0x20
	pyListSizeOff         = 0x10
	pyListItemsPtrOff     = 0x18
	pyListAllocatedOff    = 0x20
	pyByteArraySizeOff    = 0x10
	pyByteArrayAllocOff   = 0x18
	pyByteArrayBytesOff   = 0x20
	pyByteArrayStartOff   = 0x28
	pyByteArrayExportsOff = 0x30
	pyByteArrayStructSize = 0x40
	pySliceStartOff       = 0x10
	pySliceStopOff        = 0x18
	pySliceStepOff        = 0x20
	pySliceStructSize     = 0x28
)

var (
	defaultArena     *ShadowArena
	defaultArenaOnce sync.Once
)

func GetDefaultArena() *ShadowArena {
	defaultArenaOnce.Do(func() {
		defaultArena = NewShadowArena()
	})
	return defaultArena
}

func NewShadowArena() *ShadowArena {
	a := &ShadowArena{
		handleTable:     make([]Value, 0, 1024),
		reverse:         make(map[Value]uintptr),
		typeMap:         make(map[*PyType]uintptr),
		typeReverse:     make(map[uintptr]*PyType),
		typeNames:       make(map[uintptr][]byte),
		strCache:        make(map[uintptr][]byte),
		customStubs:     make(map[uintptr]customStubInfo),
		listMirrorReady: make(map[uintptr]struct{}),
		customPinners:   make(map[uintptr]*PinnerState),
		typeDataOffsets: make(map[*PyType]int),
		ledger:          make(map[uintptr]*ownerLedger),
	}
	return a
}

// allocCustomBytesLocked allocates zeroed off-heap bytes from customPages, aligned to 8.
func (a *ShadowArena) allocCustomBytesLocked(size int) unsafe.Pointer {
	total := max((size+7)&^7, 8)
	if len(a.customPages) == 0 || a.customPages[len(a.customPages)-1].next+total > a.customPages[len(a.customPages)-1].size {
		capSize := 256 * 1024
		if total > capSize {
			capSize = (total + 4095) &^ 4095
		}
		base, err := arenaMmap(capSize)
		if err != nil || base == 0 {
			panic("val: shadow custom mmap failed: " + errString(err))
		}
		a.customPages = append(a.customPages, arenaPage{base: base, size: capSize, next: 0})
	}
	pg := &a.customPages[len(a.customPages)-1]
	base := addrPtr(pg.base + uintptr(pg.next))
	pg.next += total
	clear(arenaBytes(pg.base, pg.size)[pg.next-total : pg.next])
	return base
}

// allocCustomBytesNoZeroLocked allocates aligned off-heap bytes from customPages
// without clearing the payload. Callers must initialize all bytes they expose.
func (a *ShadowArena) allocCustomBytesNoZeroLocked(size int) unsafe.Pointer {
	total := max((size+7)&^7, 8)
	if len(a.customPages) == 0 || a.customPages[len(a.customPages)-1].next+total > a.customPages[len(a.customPages)-1].size {
		capSize := 256 * 1024
		if total > capSize {
			capSize = (total + 4095) &^ 4095
		}
		base, err := arenaMmap(capSize)
		if err != nil || base == 0 {
			panic("val: shadow custom mmap failed: " + errString(err))
		}
		a.customPages = append(a.customPages, arenaPage{base: base, size: capSize, next: 0})
	}
	pg := &a.customPages[len(a.customPages)-1]
	base := addrPtr(pg.base + uintptr(pg.next))
	pg.next += total
	return base
}

// allocUnicodeRawLocked allocates a CPython 3.15 compact PyASCIIObject/PyCompactUnicodeObject.
func (a *ShadowArena) allocUnicodeRawLocked(length int, maxchar uint32) (unsafe.Pointer, int) {
	if length < 0 {
		length = 0
	}
	var kind int
	isASCII := false
	hdrSize := pyCompactUnicodeSize
	switch {
	case maxchar <= 0x7f:
		kind = 1
		isASCII = true
		hdrSize = pyASCIIObjectSize
	case maxchar <= 0xff:
		kind = 1
	case maxchar <= 0xffff:
		kind = 2
	default:
		kind = 4
	}
	payload := (length + 1) * kind
	total := (hdrSize + payload + 7) &^ 7
	stub := a.allocCustomBytesNoZeroLocked(total)
	clear(unsafe.Slice((*byte)(stub), hdrSize))
	clear(unsafe.Slice((*byte)(unsafe.Add(stub, hdrSize+length*kind)), kind))
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), addrPtr(a.strTypeBlk))
	if a.strTypeBlk == 0 {
		storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(StrType))
	}
	*(*int64)(unsafe.Add(stub, pyUnicodeLenOff)) = int64(length)
	*(*int64)(unsafe.Add(stub, pyUnicodeHashOff)) = -1
	state := uint32(kind<<pyUnicodeKindShift) | pyUnicodeStateCompact
	if isASCII {
		state |= pyUnicodeStateASCII
	}
	*(*uint32)(unsafe.Add(stub, pyUnicodeStateOff)) = state
	return stub, total
}

func setUnicodeStubHash(stub unsafe.Pointer, s string) {
	h := int64(HashString(s))
	if h == -1 {
		h = -2
	}
	*(*int64)(unsafe.Add(stub, pyUnicodeHashOff)) = h
}

func (a *ShadowArena) allocCompactUnicodeLocked(v Value) unsafe.Pointer {
	s := v.AsString()
	var maxchar uint32
	length := 0
	isASCII := true
	for i := range len(s) {
		if s[i] >= 0x80 {
			isASCII = false
			break
		}
	}
	if isASCII {
		length = len(s)
		maxchar = 0x7f
	} else {
		for _, r := range s {
			length++
			if uint32(r) > maxchar {
				maxchar = uint32(r)
			}
		}
	}
	stub, total := a.allocUnicodeRawLocked(length, maxchar)
	if isASCII {
		if len(s) > 0 {
			copy(unsafe.Slice((*byte)(unsafe.Add(stub, pyASCIIObjectSize)), len(s)), s)
		}
	} else {
		kind := 1
		if maxchar > 0xffff {
			kind = 4
		} else if maxchar > 0xff {
			kind = 2
		}
		idx := 0
		for _, r := range s {
			off := pyCompactUnicodeSize + idx*kind
			switch kind {
			case 1:
				*(*byte)(unsafe.Add(stub, off)) = byte(r)
			case 2:
				*(*uint16)(unsafe.Add(stub, off)) = uint16(r)
			case 4:
				*(*uint32)(unsafe.Add(stub, off)) = uint32(r)
			}
			idx++
		}
	}
	setUnicodeStubHash(stub, s)
	hidx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{size: total, handle: hidx, kind: customKindUnicode}
	a.setReverse(v, stub)
	return stub
}

func readCompactUnicode(stub unsafe.Pointer) string {
	length := int(*(*int64)(unsafe.Add(stub, pyUnicodeLenOff)))
	if length <= 0 {
		return ""
	}
	state := *(*uint32)(unsafe.Add(stub, pyUnicodeStateOff))
	kind := int((state >> pyUnicodeKindShift) & pyUnicodeKindMask)
	isCompact := (state & pyUnicodeStateCompact) != 0
	isASCII := (state & pyUnicodeStateASCII) != 0
	var data unsafe.Pointer
	switch {
	case !isCompact:
		data = *(*unsafe.Pointer)(unsafe.Add(stub, pyCompactUnicodeSize))
	case isASCII:
		data = unsafe.Add(stub, pyASCIIObjectSize)
	default:
		data = unsafe.Add(stub, pyCompactUnicodeSize)
	}
	if data == nil {
		return ""
	}
	if kind == 1 && isASCII {
		return string(unsafe.Slice((*byte)(data), length))
	}
	runes := make([]rune, length)
	switch kind {
	case 1:
		for i := range length {
			runes[i] = rune(*(*byte)(unsafe.Add(data, i)))
		}
	case 2:
		for i := range length {
			runes[i] = rune(*(*uint16)(unsafe.Add(data, i*2)))
		}
	case 4:
		for i := range length {
			runes[i] = rune(*(*uint32)(unsafe.Add(data, i*4)))
		}
	default:
		return ""
	}
	return string(runes)
}

func (a *ShadowArena) allocCompactBytesLocked(v Value) unsafe.Pointer {
	data := v.AsBytes().Data
	total := (pyBytesDataOff + len(data) + 1 + 7) &^ 7
	stub := a.allocCustomBytesLocked(total)
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), addrPtr(a.bytesTypeBlk))
	if a.bytesTypeBlk == 0 {
		storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(BytesType))
	}
	*(*int64)(unsafe.Add(stub, pyBytesSizeOff)) = int64(len(data))
	*(*int64)(unsafe.Add(stub, pyBytesHashOff)) = -1
	if len(data) > 0 {
		copy(unsafe.Slice((*byte)(unsafe.Add(stub, pyBytesDataOff)), len(data)), data)
	}
	*(*byte)(unsafe.Add(stub, pyBytesDataOff+len(data))) = 0
	hidx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{size: total, handle: hidx, kind: customKindBytes}
	a.setReverse(v, stub)
	return stub
}

func (a *ShadowArena) syncByteArrayStubLocked(stub unsafe.Pointer, ba *PyByteArray) unsafe.Pointer {
	ba.mu.Lock()
	n := len(ba.Bytes())
	if cap(ba.Bytes()) <= n {
		nb := make([]byte, n, n+1)
		copy(nb, ba.Bytes())
		ba.SetBytes(nb)
	}
	nb := ba.Bytes()[:n+1]
	nb[n] = 0
	c := cap(ba.Bytes())
	ba.mu.Unlock()
	if ps, ok := a.customPinners[uintptr(stub)]; ok {
		ps.Unpin()
	} else {
		a.customPinners[uintptr(stub)] = &PinnerState{}
	}
	a.customPinners[uintptr(stub)].Pin(nb)
	ptr := unsafe.Pointer(&nb[0])
	a.strCache[uintptr(stub)] = nb
	*(*int64)(unsafe.Add(stub, pyByteArraySizeOff)) = int64(n)
	*(*int64)(unsafe.Add(stub, pyByteArrayAllocOff)) = int64(c)
	storeOffHeapPtr(unsafe.Add(stub, pyByteArrayBytesOff), ptr)
	storeOffHeapPtr(unsafe.Add(stub, pyByteArrayStartOff), ptr)
	return ptr
}

func (a *ShadowArena) allocCompactByteArrayLocked(v Value) unsafe.Pointer {
	stub := a.allocCustomBytesLocked(pyByteArrayStructSize)
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(ByteArrayType))
	*(*int64)(unsafe.Add(stub, pyByteArrayExportsOff)) = 0
	hidx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{size: pyByteArrayStructSize, handle: hidx, kind: customKindByteArray}
	a.setReverse(v, stub)
	a.syncByteArrayStubLocked(stub, v.AsByteArray())
	return stub
}

// ArenaSyncByteArrayStub updates ob_size, ob_alloc, ob_bytes, and ob_start
// from the live Go bytearray.
func ArenaSyncByteArrayStub(stub unsafe.Pointer) {
	if stub == nil {
		return
	}
	a := GetDefaultArena()
	a.mu.Lock()
	defer a.mu.Unlock()
	if info, ok := a.customStubs[uintptr(stub)]; ok && info.kind == customKindByteArray && info.handle < uint64(len(a.handleTable)) {
		v := a.handleTable[info.handle]
		if v.IsByteArray() {
			a.syncByteArrayStubLocked(stub, v.AsByteArray())
		}
	}
}

// ResizeBytesStub implements _PyBytes_Resize on a compact bytes stub.
// Shrinking or keeping the same length mutates the stub in place; growing
// allocates a fresh compact stub and returns it so the caller can replace *pv
// and DECREF the old stub.
func (a *ShadowArena) ResizeBytesStub(p unsafe.Pointer, newSize int) (unsafe.Pointer, bool) {
	if p == nil || newSize < 0 {
		return nil, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	info, ok := a.customStubs[uintptr(p)]
	if !ok || info.kind != customKindBytes || info.handle >= uint64(len(a.handleTable)) {
		return nil, false
	}
	v := a.handleTable[info.handle]
	if !v.IsBytes() {
		return nil, false
	}
	oldSize := int(*(*int64)(unsafe.Add(p, pyBytesSizeOff)))
	bs := v.AsBytes()
	if newSize <= oldSize {
		*(*int64)(unsafe.Add(p, pyBytesSizeOff)) = int64(newSize)
		*(*int64)(unsafe.Add(p, pyBytesHashOff)) = -1
		*(*byte)(unsafe.Add(p, pyBytesDataOff+newSize)) = 0
		if newSize == 0 {
			bs.Data = nil
		} else {
			if cap(bs.Data) >= newSize {
				bs.Data = bs.Data[:newSize]
			} else {
				bs.Data = make([]byte, newSize)
			}
			copy(bs.Data, unsafe.Slice((*byte)(unsafe.Add(p, pyBytesDataOff)), newSize))
		}
		return p, true
	}
	nb := make([]byte, newSize)
	if oldSize > 0 {
		copy(nb, unsafe.Slice((*byte)(unsafe.Add(p, pyBytesDataOff)), oldSize))
	}
	nv := NewBytesVal(nb)
	np := a.allocCompactBytesLocked(nv)
	return np, true
}

func ArenaResizeBytesStub(p unsafe.Pointer, newSize int) (unsafe.Pointer, bool) {
	return GetDefaultArena().ResizeBytesStub(p, newSize)
}

func (a *ShadowArena) allocCompactFloatLocked(v Value) unsafe.Pointer {
	const total = 24
	stub := a.allocCustomBytesLocked(total)
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(FloatType))
	*(*float64)(unsafe.Add(stub, 16)) = v.AsFloat64()
	hidx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{size: total, handle: hidx, kind: customKindFloat}
	a.setReverse(v, stub)
	return stub
}

// allocCompactComplexLocked lays out a CPython 3.15 PyComplexObject (32 bytes):
//
//	@0  ob_refcnt (8)
//	@8  ob_type   (8)
//	@16 cval.real (8, float64)
//	@24 cval.imag (8, float64)
func (a *ShadowArena) allocCompactComplexLocked(v Value) unsafe.Pointer {
	const total = 32
	stub := a.allocCustomBytesLocked(total)
	*stubRefcnt(stub) = 1
	tp := v.Type()
	if tp == nil {
		tp = ComplexType
	}
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(tp))
	c := v.AsComplex()
	*(*float64)(unsafe.Add(stub, 16)) = c.Real
	*(*float64)(unsafe.Add(stub, 24)) = c.Imag
	hidx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{size: total, handle: hidx, kind: customKindComplex}
	a.setReverse(v, stub)
	return stub
}

// allocCompactLongLocked lays out a CPython 3.12-3.15 PyLongObject:
//
//	@0  ob_refcnt (8)
//	@8  ob_type   (8)
//	@16 lv_tag    (8): (ndigits << 3) | sign_bits (0=pos, 1=zero, 2=neg)
//	@24 ob_digit  (4 * max(ndigits, 1)): little-endian base-2^30 digits
func (a *ShadowArena) allocCompactLongLocked(v Value) unsafe.Pointer {
	var stackDigits [4]uint32
	var digits []uint32
	var signBits uint64
	if v.IsInt64() {
		iv := v.AsInt64()
		if iv == 0 {
			signBits = 1
		} else {
			var mag uint64
			if iv < 0 {
				signBits = 2
				mag = uint64(-iv)
			} else {
				signBits = 0
				mag = uint64(iv)
			}
			n := 0
			for mag > 0 {
				stackDigits[n] = uint32(mag & ((1 << 30) - 1))
				mag >>= 30
				n++
			}
			digits = stackDigits[:n]
		}
	} else {
		bi := &v.AsBigInt().Val
		s := bi.Sign()
		if s == 0 {
			signBits = 1
		} else {
			if s < 0 {
				signBits = 2
			}
			tmp := new(big.Int).Abs(bi)
			mask := big.NewInt((1 << 30) - 1)
			rem := new(big.Int)
			for tmp.Sign() > 0 {
				rem.And(tmp, mask)
				digits = append(digits, uint32(rem.Uint64()))
				tmp.Rsh(tmp, 30)
			}
		}
	}
	slots := max(len(digits), 1)
	total := (24 + slots*4 + 7) &^ 7
	stub := a.allocCustomBytesLocked(total)
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(IntType))
	*(*uint64)(unsafe.Add(stub, 16)) = (uint64(len(digits)) << 3) | signBits
	for i, d := range digits {
		*(*uint32)(unsafe.Add(stub, 24+i*4)) = d
	}
	hidx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{size: total, handle: hidx, kind: customKindLong}
	a.setReverse(v, stub)
	return stub
}

// allocCompactDictLocked lays out a CPython 3.15 PyDictObject header with
// ma_used at offset 16 so extensions reading PyDict_GET_SIZE / ma_used directly
// see the exact dictionary length instead of an arena handle index.
func (a *ShadowArena) allocCompactDictLocked(v Value, length int) unsafe.Pointer {
	const total = 48
	stub := a.allocCustomBytesLocked(total)
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(DictType))
	*(*int64)(unsafe.Add(stub, 16)) = int64(length)
	hidx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{size: total, handle: hidx, kind: customKindDict}
	a.setReverse(v, stub)
	return stub
}

// SyncDictLen refreshes ma_used @16 on a compact dict stub after mutation.
func (a *ShadowArena) SyncDictLen(p unsafe.Pointer) {
	if p == nil {
		return
	}
	a.mu.Lock()
	if info, ok := a.customStubs[uintptr(p)]; ok && info.kind == customKindDict && info.handle < uint64(len(a.handleTable)) {
		if v := a.handleTable[info.handle]; v.IsDict() {
			*(*int64)(unsafe.Add(p, 16)) = int64(v.AsDict().Len())
		}
	}
	a.mu.Unlock()
}

func ArenaSyncDictLen(p unsafe.Pointer) {
	GetDefaultArena().SyncDictLen(p)
}

// allocCompactMemoryViewLocked lays out a CPython 3.15 PyMemoryViewObject with
// an inline Py_buffer at offset 56 so PyMemoryView_GET_BUFFER reads the exact
// backing pointer, length, shape, strides, and readonly flag.
func (a *ShadowArena) allocCompactMemoryViewLocked(v Value) unsafe.Pointer {
	const total = 160
	mv := v.AsMemoryView()
	stub := a.allocCustomBytesLocked(total)
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(MemoryViewType))
	*(*int64)(unsafe.Add(stub, 16)) = int64(len(mv.Bytes()))
	*(*int64)(unsafe.Add(stub, 32)) = -1 // hash
	var flags int32
	if mv.released {
		flags = 1 // _Py_MEMORYVIEW_RELEASED
	} else {
		flags = 2 // _Py_MEMORYVIEW_C
	}
	*(*int32)(unsafe.Add(stub, 40)) = flags
	var bufPtr unsafe.Pointer
	if len(mv.Bytes()) > 0 && !mv.released {
		if !mv.Foreign {
			ps := &PinnerState{}
			ps.Pin(mv.Bytes())
			a.customPinners[uintptr(stub)] = ps
		}
		bufPtr = unsafe.Pointer(&mv.Bytes()[0])
	}
	itemSize := max(mv.ItemSize, 1)
	ndim := max(mv.NDim, 1)
	var ro int32
	if mv.ReadOnly {
		ro = 1
	}
	// Inline shape[0] @136, strides[0] @144, format @152.
	*(*int64)(unsafe.Add(stub, 136)) = int64(mv.Dim(0))
	stride0 := mv.Stride(0)
	if stride0 == 0 {
		stride0 = itemSize
	}
	*(*int64)(unsafe.Add(stub, 144)) = int64(stride0)
	fmtStr := mv.Format
	if fmtStr == "" || len(fmtStr) > 7 {
		fmtStr = "B"
	}
	fmtBuf := unsafe.Slice((*byte)(unsafe.Add(stub, 152)), 8)
	copy(fmtBuf, fmtStr)
	fmtBuf[len(fmtStr)] = 0

	// Py_buffer view @56 (80 bytes).
	storeOffHeapPtr(unsafe.Add(stub, 56), bufPtr)
	storeOffHeapPtr(unsafe.Add(stub, 64), stub)
	*(*int64)(unsafe.Add(stub, 72)) = int64(len(mv.Bytes()))
	*(*int64)(unsafe.Add(stub, 80)) = int64(itemSize)
	*(*int32)(unsafe.Add(stub, 88)) = ro
	*(*int32)(unsafe.Add(stub, 92)) = int32(ndim)
	storeOffHeapPtr(unsafe.Add(stub, 96), unsafe.Add(stub, 152))
	storeOffHeapPtr(unsafe.Add(stub, 104), unsafe.Add(stub, 136))
	storeOffHeapPtr(unsafe.Add(stub, 112), unsafe.Add(stub, 144))

	hidx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{size: total, handle: hidx, kind: customKindMemoryView}
	a.setReverse(v, stub)
	return stub
}

// allocCompactDateTimeLocked lays out a CPython 3.15 PyDateTime_Date,
// PyDateTime_Time, PyDateTime_DateTime, or PyDateTime_Delta header.
// When tzStub is non-nil (time/datetime with tzinfo), ownership of tzStub is
// transferred to the allocated stub and released in DeallocStub.
func (a *ShadowArena) allocCompactDateTimeLocked(v Value, dtKind uint8, data [12]byte, fold byte, tzStub unsafe.Pointer) unsafe.Pointer {
	minSize := 48
	if dtKind == 4 {
		minSize = 40
	}
	total := max(minSize, effectiveBasicsize(v.Type()))
	stub := a.allocCustomBytesLocked(total)
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(v.Type()))
	*(*int64)(unsafe.Add(stub, 16)) = -1 // hashcode
	switch dtKind {
	case 1: // date: 4 bytes @25
		copy(unsafe.Slice((*byte)(unsafe.Add(stub, 25)), 4), data[:4])
	case 2: // time: 6 bytes @25, fold @31, tzinfo @32
		if tzStub != nil {
			*(*byte)(unsafe.Add(stub, 24)) = 1
		}
		copy(unsafe.Slice((*byte)(unsafe.Add(stub, 25)), 6), data[:6])
		*(*byte)(unsafe.Add(stub, 31)) = fold
		if tzStub != nil {
			storeOffHeapPtr(unsafe.Add(stub, 32), tzStub)
		}
	case 3: // datetime: 10 bytes @25, fold @35, tzinfo @40
		if tzStub != nil {
			*(*byte)(unsafe.Add(stub, 24)) = 1
		}
		copy(unsafe.Slice((*byte)(unsafe.Add(stub, 25)), 10), data[:10])
		*(*byte)(unsafe.Add(stub, 35)) = fold
		if tzStub != nil {
			storeOffHeapPtr(unsafe.Add(stub, 40), tzStub)
		}
	case 4: // timedelta: days @24, seconds @28, microseconds @32
		copy(unsafe.Slice((*byte)(unsafe.Add(stub, 24)), 12), data[:12])
	}
	hidx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{size: total, handle: hidx, kind: customKindDateTime, subKind: dtKind}
	a.setReverse(v, stub)
	return stub
}

func sliceFieldOrNone(v Value) Value {
	if v.ptr == nil {
		return NoneVal()
	}
	return v
}

func (a *ShadowArena) decrefStub(p unsafe.Pointer) {
	if p == nil {
		return
	}
	a.mu.Lock()
	rc := *stubRefcnt(p)
	if rc >= ImmortalRefcnt || rc <= 0 {
		a.mu.Unlock()
		return
	}
	rc--
	*stubRefcnt(p) = rc
	a.mu.Unlock()
	if rc == 0 {
		a.DeallocStub(p)
	}
}

// allocCompactSliceLocked lays out a CPython 3.15 PySliceObject (40 bytes):
//
//	@0x00 ob_refcnt (8)
//	@0x08 ob_type   (8)
//	@0x10 start     (8, strong ref)
//	@0x18 stop      (8, strong ref)
//	@0x20 step      (8, strong ref)
func (a *ShadowArena) allocCompactSliceLocked(v Value, startStub, stopStub, stepStub unsafe.Pointer) unsafe.Pointer {
	stub := a.allocCustomBytesLocked(pySliceStructSize)
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(SliceType))
	storeOffHeapPtr(unsafe.Add(stub, pySliceStartOff), startStub)
	storeOffHeapPtr(unsafe.Add(stub, pySliceStopOff), stopStub)
	storeOffHeapPtr(unsafe.Add(stub, pySliceStepOff), stepStub)
	hidx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{size: pySliceStructSize, handle: hidx, kind: customKindSlice}
	a.setReverse(v, stub)
	return stub
}

func (a *ShadowArena) borrowStubNoLockCheck(v Value) unsafe.Pointer {
	if v.ptr == nil {
		return nil
	}
	if v.IsType() {
		return a.shadowTypeLocked(v.AsType())
	}
	if stub, ok := a.reverseStub(v); ok {
		if a.customStubs[uintptr(stub)].kind == customKindDict && v.IsDict() {
			*(*int64)(unsafe.Add(stub, 16)) = int64(v.AsDict().Len())
		}
		return stub
	}
	if v.IsMemoryView() {
		return a.allocCompactMemoryViewLocked(v)
	}
	if v.Kind() == KindSlice {
		sl := v.AsSlice()
		s0, s1, s2 := sliceFieldOrNone(sl.Start), sliceFieldOrNone(sl.Stop), sliceFieldOrNone(sl.Step)
		a.mu.Unlock()
		startStub := a.toStubRaw(s0)
		stopStub := a.toStubRaw(s1)
		stepStub := a.toStubRaw(s2)
		a.mu.Lock()
		if stub, ok := a.reverseStub(v); ok {
			a.mu.Unlock()
			a.decrefStub(startStub)
			a.decrefStub(stopStub)
			a.decrefStub(stepStub)
			a.mu.Lock()
			return stub
		}
		return a.allocCompactSliceLocked(v, startStub, stopStub, stepStub)
	}
	if isDateTimeInstance(v) != 0 {
		a.mu.Unlock()
		dtKind, data, fold, tz := extractDateTimeFields(v)
		var tzStub unsafe.Pointer
		if (dtKind == 2 || dtKind == 3) && tz.ptr != nil && !tz.IsNone() {
			tzStub = a.toStubRaw(tz)
		}
		a.mu.Lock()
		if stub, ok := a.reverseStub(v); ok {
			a.mu.Unlock()
			a.decrefStub(tzStub)
			a.mu.Lock()
			return stub
		}
		if dtKind != 0 {
			return a.allocCompactDateTimeLocked(v, dtKind, data, fold, tzStub)
		}
		if tzStub != nil {
			a.mu.Unlock()
			a.decrefStub(tzStub)
			a.mu.Lock()
		}
	}
	if v.IsInt64() || v.Kind() == KindBigInt {
		return a.allocCompactLongLocked(v)
	}
	if v.IsFloat64() {
		return a.allocCompactFloatLocked(v)
	}
	if v.IsComplex() {
		return a.allocCompactComplexLocked(v)
	}
	if v.IsBytes() && v.Type() == BytesType {
		return a.allocCompactBytesLocked(v)
	}
	if v.IsAnyString() {
		return a.allocCompactUnicodeLocked(v)
	}
	if needsCustomLocked(v) {
		stub := a.allocCustomLocked(v)
		a.setReverse(v, stub)
		return stub
	}
	stub := a.allocStubLocked()
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(v.Type()))
	idx := a.allocHandleLocked(v)
	*stubHandle(stub) = idx
	a.setReverse(v, stub)
	return stub
}

func (a *ShadowArena) allocCompactTupleLocked(v Value, items []Value) unsafe.Pointer {
	total := (pyTupleItemsOff + len(items)*8 + 7) &^ 7
	stub := a.allocCustomBytesLocked(total)
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), addrPtr(a.tupleTypeBlk))
	if a.tupleTypeBlk == 0 {
		storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(TupleType))
	}
	*(*int64)(unsafe.Add(stub, pyTupleSizeOff)) = int64(len(items))
	*(*int64)(unsafe.Add(stub, pyTupleHashOff)) = -1
	hidx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{size: total, handle: hidx, kind: customKindTuple}
	a.setReverse(v, stub)
	return stub
}

func (a *ShadowArena) allocCompactListLocked(v Value, items []Value) unsafe.Pointer {
	n := len(items)
	total := 40
	stub := a.allocCustomBytesLocked(total)
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), addrPtr(a.listTypeBlk))
	if a.listTypeBlk == 0 {
		storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(ListType))
	}
	*(*int64)(unsafe.Add(stub, pyListSizeOff)) = int64(n)
	*(*int64)(unsafe.Add(stub, pyListAllocatedOff)) = int64(n)
	if n > 0 {
		itemsBuf := a.allocCustomBytesLocked(n * 8)
		storeOffHeapPtr(unsafe.Add(stub, pyListItemsPtrOff), itemsBuf)
	}
	hidx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{size: total, handle: hidx, kind: customKindList}
	a.setReverse(v, stub)
	if a.deferFreeDepth > 0 {
		a.scopeLists = append(a.scopeLists, ptrAddr(stub))
	}
	return stub
}

func (a *ShadowArena) syncListFromStubLocked(stub unsafe.Pointer, v Value) {
	if !v.IsList() {
		return
	}
	if _, ok := a.listMirrorReady[uintptr(stub)]; !ok {
		return
	}
	n := int(*(*int64)(unsafe.Add(stub, pyListSizeOff)))
	if n < 0 {
		return
	}
	lst := v.AsList()
	itemsPtr := *(*unsafe.Pointer)(unsafe.Add(stub, pyListItemsPtrOff))
	newItems := make([]Value, 0, n)
	if n > 0 && itemsPtr != nil {
		for i := range n {
			elPtr := *(*unsafe.Pointer)(unsafe.Add(itemsPtr, i*8))
			if elPtr == nil {
				newItems = append(newItems, NoneVal())
				continue
			}
			newItems = append(newItems, a.fromStubLocked(elPtr))
		}
	}
	lst.mu.Lock()
	if cap(lst.Items) < len(newItems) {
		grown := make([]Value, len(newItems))
		copy(grown, newItems)
		lst.Items = grown
	} else {
		lst.Items = lst.Items[:len(newItems)]
		copy(lst.Items, newItems)
	}
	lst.mu.Unlock()
	desired := make(map[Value]int, len(newItems))
	for _, it := range newItems {
		if isImmortalValue(it) || it.IsType() {
			continue
		}
		desired[it]++
	}
	a.reconcileOwnerLocked(v, desired)
}

// syncListFromStubValue mirrors direct C writes into PyListObject.ob_item back
// into the Go list without holding the arena lock. It is used when a list stub
// is deallocated.
func (a *ShadowArena) syncListFromStubValue(stub unsafe.Pointer, v Value, mirrorReady bool) {
	if !v.IsList() || !mirrorReady {
		return
	}
	n := int(*(*int64)(unsafe.Add(stub, pyListSizeOff)))
	if n < 0 {
		return
	}
	itemsPtr := *(*unsafe.Pointer)(unsafe.Add(stub, pyListItemsPtrOff))
	newItems := make([]Value, 0, n)
	if n > 0 && itemsPtr != nil {
		for i := range n {
			elPtr := *(*unsafe.Pointer)(unsafe.Add(itemsPtr, i*8))
			if elPtr == nil {
				newItems = append(newItems, NoneVal())
				continue
			}
			newItems = append(newItems, a.FromStub(elPtr))
		}
	}
	lst := v.AsList()
	lst.mu.Lock()
	if cap(lst.Items) < len(newItems) {
		grown := make([]Value, len(newItems))
		copy(grown, newItems)
		lst.Items = grown
	} else {
		lst.Items = lst.Items[:len(newItems)]
		copy(lst.Items, newItems)
	}
	lst.mu.Unlock()
}

func (a *ShadowArena) isNormalStubPointerLocked(p unsafe.Pointer) bool {
	addr := uintptr(p)
	for i := range a.pages {
		pg := &a.pages[i]
		if addr >= pg.base && addr < pg.base+uintptr(pg.size) {
			return true
		}
	}
	return false
}

func (a *ShadowArena) isArenaPointerLocked(p unsafe.Pointer) bool {
	addr := uintptr(p)
	for i := range a.pages {
		pg := &a.pages[i]
		if addr >= pg.base && addr < pg.base+uintptr(pg.size) {
			return true
		}
	}
	for i := range a.customPages {
		pg := &a.customPages[i]
		if addr >= pg.base && addr < pg.base+uintptr(pg.size) {
			return true
		}
	}
	for i := range a.typePages {
		pg := &a.typePages[i]
		if addr >= pg.base && addr < pg.base+uintptr(pg.size) {
			return true
		}
	}
	return false
}

// registerExternalObjectLocked wraps an arbitrary C PyObject* whose ob_type
// resolves to a known shadow type. This covers static or C-malloc'd objects
// that were never allocated through the arena.
func (a *ShadowArena) registerExternalObjectLocked(p unsafe.Pointer) Value {
	tp := a.typeReverse[uintptr(stubTypePtr(p))]
	if tp == nil {
		return NoneVal()
	}
	v := NewCInstanceVal(tp)
	v.AsCInstance().ArenaPtr = ptrAddr(p)
	idx := a.allocHandleLocked(v)
	a.customStubs[uintptr(p)] = customStubInfo{handle: idx, kind: customKindNone}
	a.setReverse(v, p)
	return v
}

func (a *ShadowArena) fromStubLocked(p unsafe.Pointer) Value {
	if p == nil {
		return NoneVal()
	}
	if a.boolTrueStub != 0 {
		addr := uintptr(p)
		if addr == a.boolTrueStub {
			return BoolVal(true)
		}
		if addr == a.boolFalseStub {
			return BoolVal(false)
		}
	}
	if info, ok := a.customStubs[uintptr(p)]; ok {
		if info.handle >= uint64(len(a.handleTable)) {
			return NoneVal()
		}
		idx := info.handle
		v := a.handleTable[idx]
		switch info.kind {
		case customKindUnicode:
			if v.IsNone() {
				s := readCompactUnicode(p)
				setUnicodeStubHash(p, s)
				v = NewStringVal(s)
				a.handleTable[idx] = v
				a.setReverse(v, p)
			}
		case customKindBytes:
			if v.IsBytes() {
				if dst := v.AsBytes().Data; len(dst) > 0 {
					copy(dst, unsafe.Slice((*byte)(unsafe.Add(p, pyBytesDataOff)), len(dst)))
				}
			}
		case customKindList:
			a.syncListFromStubLocked(p, v)
		case customKindTuple:
			if v.IsTuple() {
				items := v.AsTuple().Items
				n := min(int(*(*int64)(unsafe.Add(p, pyTupleSizeOff))), len(items))
				for i := range n {
					if items[i].IsNone() {
						elPtr := *(*unsafe.Pointer)(unsafe.Add(p, pyTupleItemsOff+i*8))
						if elPtr != nil {
							items[i] = a.fromStubLocked(elPtr)
						}
					}
				}
			}
		default:
			if v.IsCInstance() && v.Type() != nil && IsSubclass(v.Type(), StrType) &&
				info.size >= pyCompactUnicodeSize+8+CustomPayloadPrefixSize {
				state := *(*uint32)(unsafe.Add(p, pyUnicodeStateOff))
				kind := (state >> pyUnicodeKindShift) & pyUnicodeKindMask
				ulen := *(*int64)(unsafe.Add(p, pyUnicodeLenOff))
				utf8Len := *(*int64)(unsafe.Add(p, pyASCIIObjectSize))
				utf8Ptr := *(*unsafe.Pointer)(unsafe.Add(p, 0x30))
				dataPtr := *(*unsafe.Pointer)(unsafe.Add(p, pyCompactUnicodeSize))
				isASCII := (state & pyUnicodeStateASCII) != 0
				validASCII := isASCII && kind == 1 && utf8Len == ulen && utf8Ptr == dataPtr
				validNonASCII := !isASCII && (kind == 1 || kind == 2 || kind == 4) &&
					((utf8Ptr == nil && utf8Len == 0) || (utf8Ptr != nil && utf8Len >= ulen))
				if (state&pyUnicodeStateCompact) == 0 && (state&^uint32(0xFF)) == 0 &&
					ulen >= 0 && dataPtr != nil && (validASCII || validNonASCII) {
					s := readCompactUnicode(p)
					setUnicodeStubHash(p, s)
					obj := &PyString{
						Header: ObjectHeader{Kind: KindString, Type: v.Type()},
						Data:   s,
					}
					delete(a.reverse, v)
					v = Value{num: 0, ptr: &obj.Header}
					a.handleTable[idx] = v
					a.setReverse(v, p)
				}
			}
		}
		return v
	}
	if t, ok := a.typeReverse[uintptr(p)]; ok {
		return TypeVal(t)
	}
	if !a.isArenaPointerLocked(p) {
		return a.registerExternalObjectLocked(p)
	}
	idx := *stubHandle(p)
	if idx >= uint64(len(a.handleTable)) {
		return NoneVal()
	}
	if a.handleTable[idx].IsUnbound() {
		return NoneVal()
	}
	return a.handleTable[idx]
}

func stubRefcnt(p unsafe.Pointer) *int64 {
	return (*int64)(p)
}
func stubTypePtr(p unsafe.Pointer) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Add(p, StubOffType))
}
func stubHandle(p unsafe.Pointer) *uint64 {
	return (*uint64)(unsafe.Add(p, StubOffHandle))
}
func stubFlags(p unsafe.Pointer) *uint64 {
	return (*uint64)(unsafe.Add(p, StubOffFlags))
}

func (a *ShadowArena) stubPtrLocked(loc stubLoc) unsafe.Pointer {
	return addrPtr(a.pages[loc.page].base + uintptr(loc.off))
}

func (a *ShadowArena) stubLocLocked(p unsafe.Pointer) stubLoc {
	addr := uintptr(p)
	for i := len(a.pages) - 1; i >= 0; i-- {
		pg := &a.pages[i]
		if addr >= pg.base && addr < pg.base+uintptr(pg.size) {
			return stubLoc{page: uint32(i), off: uint32(addr - pg.base)}
		}
	}
	panic("val: shadow stub pointer not found in arena pages")
}

// allocStubLocked pops or mmaps a new stub. Caller holds mu.
func (a *ShadowArena) allocStubLocked() unsafe.Pointer {
	if len(a.freeStubs) > 0 {
		loc := a.freeStubs[len(a.freeStubs)-1]
		a.freeStubs = a.freeStubs[:len(a.freeStubs)-1]
		p := a.stubPtrLocked(loc)
		*stubRefcnt(p) = 1
		storeOffHeapPtr(unsafe.Add(p, StubOffType), nil)
		*stubHandle(p) = 0
		*stubFlags(p) = 0
		return p
	}
	if len(a.pages) == 0 || a.pages[len(a.pages)-1].next+StubSize > a.pages[len(a.pages)-1].size {
		base, err := arenaMmap(64 * 1024)
		if err != nil || base == 0 {
			panic("val: shadow arena mmap failed: " + errString(err))
		}
		a.pages = append(a.pages, arenaPage{base: base, size: 64 * 1024, next: 0})
	}
	pg := &a.pages[len(a.pages)-1]
	p := addrPtr(pg.base + uintptr(pg.next))
	pg.next += StubSize
	*stubRefcnt(p) = 1
	storeOffHeapPtr(unsafe.Add(p, StubOffType), nil)
	*stubHandle(p) = 0
	*stubFlags(p) = 0
	return p
}

// needsCustomLocked reports whether v's type requires a tp_basicsize payload stub (prefix).
func needsCustomLocked(v Value) bool {
	tp := v.Type()
	if tp == nil {
		return false
	}
	return effectiveBasicsize(tp) > 16
}

// allocCustomLocked allocates a variable-size payload stub for tp_basicsize > 16.
// Layout: [16B prefix: handle u64][magic u64][PyObject basicsize bytes].
// Caller holds mu. Returns the PyObject* base (after prefix). Handle stored in map.
func effectiveBasicsize(tp *PyType) int {
	if tp == nil {
		return 16
	}
	best := max(tp.Basicsize, tp.CExtBasicsize)
	for _, b := range tp.MRO {
		if b == nil {
			continue
		}
		best = max(best, b.Basicsize, b.CExtBasicsize)
	}
	return max(best, 16)
}

// ExplicitTypeBasicsize returns the largest explicit size in t's MRO. The
// boolean is false when the type only has shadow defaults.
func ExplicitTypeBasicsize(t *PyType) (int, bool) {
	if t == nil {
		return 0, false
	}
	best := 0
	found := false
	consider := func(cur *PyType) {
		if cur == nil {
			return
		}
		if cur.Basicsize > 0 || cur.CExtBasicsize > 0 {
			found = true
			best = max(best, cur.Basicsize, cur.CExtBasicsize)
		}
	}
	consider(t)
	for _, b := range t.MRO {
		consider(b)
	}
	return best, found
}

func effectiveItemsize(tp *PyType) int {
	if tp == nil {
		return 0
	}
	best := max(tp.Itemsize, tp.CExtItemsize)
	for _, b := range tp.MRO {
		if b == nil {
			continue
		}
		best = max(best, b.Itemsize, b.CExtItemsize)
	}
	return max(best, 0)
}

// ToVarStub returns a PyObject* for v, allocating variable-sized C payload
// (basicsize + nitems * itemsize) when nitems > 0 and itemsize > 0.
func (a *ShadowArena) ToVarStub(v Value, nitems int64) unsafe.Pointer {
	if nitems <= 0 {
		return a.ToStub(v)
	}
	arenaOwnershipActive.Store(true)
	a.mu.Lock()
	if !needsCustomLocked(v) && effectiveItemsize(v.Type()) <= 0 {
		a.mu.Unlock()
		return a.ToStub(v)
	}
	stub := a.allocCustomVarLocked(v, nitems)
	a.mu.Unlock()
	a.activateOwner(v)
	return stub
}

func (a *ShadowArena) allocCustomLocked(v Value) unsafe.Pointer {
	return a.allocCustomVarLocked(v, 0)
}

func (a *ShadowArena) allocCustomVarLocked(v Value, nitems int64) unsafe.Pointer {
	tp := v.Type()
	basicsize := max(effectiveBasicsize(tp), 16)
	itemsize := effectiveItemsize(tp)
	extra := 0
	if nitems > 0 {
		if itemsize > 0 {
			extra = int(nitems) * itemsize
		} else {
			extra = int(nitems) * 8
		}
	}
	// Align total to 8 for Go/C ABI.
	total := basicsize + extra + CustomPayloadPrefixSize
	if total%8 != 0 {
		total += 8 - (total % 8)
	}
	// Allocate from customPages (append-only; freed blocks leak as holes — acceptable for MVP,
	// sizes are small and process lifetime is bounded; alternatively reuse via free list).
	if len(a.customPages) == 0 || a.customPages[len(a.customPages)-1].next+total > a.customPages[len(a.customPages)-1].size {
		pgSz := max(256*1024, total)
		base, err := arenaMmap(pgSz)
		if err != nil || base == 0 {
			panic("val: shadow custom mmap failed: " + errString(err))
		}
		a.customPages = append(a.customPages, arenaPage{base: base, size: pgSz, next: 0})
	}
	pg := &a.customPages[len(a.customPages)-1]
	off := pg.next
	base := addrPtr(pg.base + uintptr(off))
	pg.next += total
	// Zero the whole block incl. payload (C expects zeroed tp_alloc memory).
	clear(arenaBytes(pg.base, pg.size)[off : off+total])
	stub := unsafe.Add(base, CustomPayloadPrefixSize)
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(v.Type()))
	if nitems > 0 || itemsize > 0 {
		if basicsize >= 24 {
			*(*int64)(unsafe.Add(stub, 16)) = nitems
		}
	}
	idx := a.allocHandleLocked(v)
	*(*uint64)(base) = idx
	*(*uint64)(unsafe.Add(base, 8)) = CustomPayloadMagic
	// Keep size + handle in side map for FromStub/Dealloc (C may overwrite bytes 16..).
	a.customStubs[uintptr(stub)] = customStubInfo{size: total, handle: idx}
	a.setReverse(v, stub)
	if v.ptr != nil && v.ptr.Kind == KindNative {
		// Remember arena base on the Go object for tp_dealloc access.
		v.AsCInstance().ArenaPtr = ptrAddr(stub)
	}
	if v.ptr != nil && v.ptr.Kind == KindBuiltinFunc {
		bf := v.AsBuiltinFunc()
		if bf.ML == 0 {
			ml := a.allocCustomBytesLocked(32)
			nameBuf := a.allocCustomBytesLocked(len(bf.Name) + 1)
			copy(unsafe.Slice((*byte)(nameBuf), len(bf.Name)), bf.Name)
			*(*byte)(unsafe.Add(nameBuf, len(bf.Name))) = 0
			storeOffHeapPtr(ml, nameBuf)
			var tramp unsafe.Pointer
			if fallback := builtinFuncMLPtr.Load(); fallback != nil {
				tramp = *(*unsafe.Pointer)(unsafe.Add(unsafe.Pointer(fallback), 8))
			}
			storeOffHeapPtr(unsafe.Add(ml, 8), tramp)
			*(*int32)(unsafe.Add(ml, 16)) = 0x0001 | 0x0002
			storeOffHeapPtr(unsafe.Add(ml, 24), nil)
			bf.ML = ptrAddr(ml)
		}
		storeOffHeapPtr(unsafe.Add(stub, 16), addrPtr(bf.ML))
		storeOffHeapPtr(unsafe.Add(stub, 24), stub)
	}
	return stub
}

// AllocCInstanceVarStub is implemented in shape.go; RegisterExternalStub
// registers a C-malloc'd PyObject* (from PyObject_Malloc + PyObject_Init)
// so ArenaFromStub and ArenaBorrowStub round-trip it as a PyCInstance.
func (a *ShadowArena) RegisterExternalStub(stub unsafe.Pointer, tp *PyType) Value {
	if stub == nil {
		return NoneVal()
	}
	arenaOwnershipActive.Store(true)
	a.mu.Lock()
	defer a.mu.Unlock()
	if info, ok := a.customStubs[uintptr(stub)]; ok && info.handle < uint64(len(a.handleTable)) {
		return a.handleTable[info.handle]
	}
	if tp == nil {
		tp = ObjectType
	}
	v := NewCInstanceVal(tp)
	v.AsCInstance().ArenaPtr = ptrAddr(stub)
	idx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{handle: idx}
	a.setReverse(v, stub)
	return v
}

// RegisterExternalStub registers a C-malloc'd PyObject* in the default arena.
func RegisterExternalStub(stub unsafe.Pointer, tp *PyType) Value {
	return GetDefaultArena().RegisterExternalStub(stub, tp)
}

var builtinFuncMLPtr atomic.Pointer[byte]

// SetBuiltinFuncMLPtr registers the C shim's fallback PyMethodDef pointer
// populated on PyCFunctionObject shadow stubs (offset +16).
func SetBuiltinFuncMLPtr(p unsafe.Pointer) {
	builtinFuncMLPtr.Store((*byte)(p))
}

func (a *ShadowArena) allocHandleLocked(v Value) uint64 {
	if len(a.freeHandles) > 0 {
		idx := a.freeHandles[len(a.freeHandles)-1]
		a.freeHandles = a.freeHandles[:len(a.freeHandles)-1]
		a.handleTable[idx] = v
		return idx
	}
	idx := uint64(len(a.handleTable))
	a.handleTable = append(a.handleTable, v)
	return idx
}

// initBoolLongHeader initializes CPython 3.12-3.15 PyLongObject fields on an
// immortal PyBoolObject stub so lv_tag (@+16) and ob_digit[0] (@+24) match
// int(1) for True and int(0) for False.
func initBoolLongHeader(stub unsafe.Pointer, b bool) {
	if b {
		*(*uint64)(unsafe.Add(stub, 16)) = 1 << 3 // ndigits=1, sign=0 (positive)
		*(*uint32)(unsafe.Add(stub, 24)) = 1
	} else {
		*(*uint64)(unsafe.Add(stub, 16)) = 1 // ndigits=0, sign=1 (_PyLong_SIGN_ZERO)
		*(*uint32)(unsafe.Add(stub, 24)) = 0
	}
}

// ensureImmortalsLocked creates immortal singletons. Caller holds mu.
func (a *ShadowArena) ensureImmortalsLocked() {
	if a.immortalDone {
		return
	}
	a.immortalDone = true
	a.immortalStubs = make(map[Value]uintptr)
	immortals := []Value{
		NoneVal(),
		BoolVal(true),
		BoolVal(false),
		NotImplementedVal(),
		EllipsisVal(),
	}
	for _, v := range immortals {
		stub := a.allocStubLocked()
		*stubRefcnt(stub) = ImmortalRefcnt
		idx := a.allocHandleLocked(v)
		if v.IsBool() {
			initBoolLongHeader(stub, v.AsBool())
			if v.AsBool() {
				a.boolTrueStub = ptrAddr(stub)
			} else {
				a.boolFalseStub = ptrAddr(stub)
			}
		} else {
			*stubHandle(stub) = idx
		}
		// type pointer set below after type map ready
		a.setReverse(v, stub)
		a.immortalStubs[v] = ptrAddr(stub)
	}
}

func (a *ShadowArena) shadowTypeLocked(t *PyType) unsafe.Pointer {
	if t == nil {
		return nil
	}
	if p, ok := a.typeMap[t]; ok {
		return addrPtr(p)
	}
	// allocate block
	var blk unsafe.Pointer
	if len(a.freeTypeBlk) > 0 {
		blk = addrPtr(a.freeTypeBlk[len(a.freeTypeBlk)-1])
		a.freeTypeBlk = a.freeTypeBlk[:len(a.freeTypeBlk)-1]
	} else {
		if len(a.typePages) == 0 || a.typePages[len(a.typePages)-1].next+TypeBlockSize > a.typePages[len(a.typePages)-1].size {
			base, err := arenaMmap(64 * 1024)
			if err != nil || base == 0 {
				panic("val: shadow type mmap failed: " + errString(err))
			}
			a.typePages = append(a.typePages, typePage{base: base, size: 64 * 1024, next: 0})
		}
		pg := &a.typePages[len(a.typePages)-1]
		blk = addrPtr(pg.base + uintptr(pg.next))
		pg.next += TypeBlockSize
		clear(arenaBytes(pg.base, pg.size)[pg.next-TypeBlockSize : pg.next])
	}
	// refcnt immortal
	*(*int64)(blk) = ImmortalRefcnt
	// ob_type: point to the type's actual metaclass shadow block so direct
	// Py_TYPE(cls) reads match CPython (e.g. custom metaclasses like EnumType).
	meta := t.Header.Type
	if meta == nil {
		meta = TypeType
	}
	switch meta {
	case nil, t:
		storeOffHeapPtr(unsafe.Add(blk, 8), blk)
	default:
		if mt, ok := a.typeMap[meta]; ok {
			storeOffHeapPtr(unsafe.Add(blk, 8), addrPtr(mt))
		} else {
			// Temporarily register current t to break any metaclass cycle,
			// then create the metaclass shadow block and write it back.
			a.typeMap[t] = ptrAddr(blk)
			a.typeReverse[uintptr(blk)] = t
			mt := a.shadowTypeLocked(meta)
			storeOffHeapPtr(unsafe.Add(blk, 8), mt)
		}
	}
	// tp_name at offset 24 (after PyVarObject: refcnt8+type8+size8).
	// Allocate NUL-terminated name bytes in mmap memory so no unpinned Go
	// pointer is stored in non-Go arena memory (GOEXPERIMENT=cgocheck2).
	nameLen := len(t.Name) + 1
	if len(a.customPages) == 0 || a.customPages[len(a.customPages)-1].next+nameLen > a.customPages[len(a.customPages)-1].size {
		base, err := arenaMmap(256 * 1024)
		if err != nil || base == 0 {
			panic("val: shadow type name mmap failed: " + errString(err))
		}
		a.customPages = append(a.customPages, arenaPage{base: base, size: 256 * 1024, next: 0})
	}
	npg := &a.customPages[len(a.customPages)-1]
	nptr := addrPtr(npg.base + uintptr(npg.next))
	ndata := arenaBytes(npg.base, npg.size)
	copy(ndata[npg.next:npg.next+len(t.Name)], t.Name)
	ndata[npg.next+len(t.Name)] = 0
	npg.next += (nameLen + 7) &^ 7
	storeOffHeapPtr(unsafe.Add(blk, 24), nptr)
	// tp_basicsize at 32: plausible size per kind
	bs := int64(32)
	is := int64(0)
	switch t.Name {
	case "str", "bytes", "bytearray":
		bs = 64
	case "int", "bool", "float", "complex":
		bs = 32
	case "list", "dict", "tuple", "set":
		bs = 64
	case "method", "builtin_function_or_method":
		bs = 48
	case "module":
		bs = 64
	case "type":
		bs = 944
		is = 40
	}
	if explicit, ok := ExplicitTypeBasicsize(t); ok {
		// Preserve the explicit C layout even when it is smaller than the shadow
		// default. Internal allocation still uses effectiveBasicsize's minimum.
		bs = int64(max(explicit, 16))
	}
	if t == TypeType && bs < 944 {
		bs = 944
	}
	*(*int64)(unsafe.Add(blk, 32)) = bs
	// tp_flags @168 for FastSubclass checks; propagate from MRO bases so int subclasses pass PyLong_Check.
	var cflags uint64
	for _, b := range t.MRO {
		switch b {
		case IntType, BoolType:
			cflags |= 1 << 24
		case ListType:
			cflags |= 1 << 25
		case TupleType:
			cflags |= 1 << 26
		case BytesType, ByteArrayType:
			cflags |= 1 << 27
		case StrType:
			cflags |= 1 << 28
		case DictType:
			cflags |= 1 << 29
		case BaseExceptionType:
			cflags |= 1 << 30
		case TypeType:
			cflags |= 1 << 31
		}
	}
	// Self case when MRO not yet built (early init: t itself is builtin).
	switch t {
	case IntType, BoolType:
		cflags |= 1 << 24
	case ListType:
		cflags |= 1 << 25
	case TupleType:
		cflags |= 1 << 26
	case BytesType, ByteArrayType:
		cflags |= 1 << 27
	case StrType:
		cflags |= 1 << 28
	case DictType:
		cflags |= 1 << 29
	case BaseExceptionType:
		cflags |= 1 << 30
	case TypeType:
		cflags |= 1 << 31
	}
	cflags |= 1 << 10
	*(*uint64)(unsafe.Add(blk, 168)) = cflags
	// tp_itemsize at 40
	*(*int64)(unsafe.Add(blk, 40)) = is
	if cb := ShadowDefaultTpDealloc.Load(); cb != 0 {
		*(*uintptr)(unsafe.Add(blk, 48)) = cb
	}
	if cb := ShadowDefaultTpInit.Load(); cb != 0 {
		*(*uintptr)(unsafe.Add(blk, 296)) = cb
	}
	if cb := ShadowDefaultTpAlloc.Load(); cb != 0 {
		*(*uintptr)(unsafe.Add(blk, 304)) = cb
	}
	if cb := ShadowDefaultTpNew.Load(); cb != 0 {
		*(*uintptr)(unsafe.Add(blk, 312)) = cb
	}
	if cb := ShadowDefaultTpFree.Load(); cb != 0 {
		*(*uintptr)(unsafe.Add(blk, 320)) = cb
	}
	a.typeMap[t] = ptrAddr(blk)
	a.typeReverse[uintptr(blk)] = t
	if t != ObjectType && len(t.Bases) > 0 {
		// Mirror CPython's solid-base choice: prefer the first base with a C
		// layout so inline tp_base walks reach C-extension ancestors.
		base := t.Bases[0]
		for _, b := range t.Bases {
			if b != nil && (b.Flags&FlagHasCExtBase) != 0 {
				base = b
				break
			}
		}
		if base != nil {
			storeOffHeapPtr(unsafe.Add(blk, 256), a.shadowTypeLocked(base))
		}
	}
	if len(t.MRO) > 1 {
		mroBlks := make([]uintptr, 0, len(t.MRO))
		for _, m := range t.MRO {
			if m != nil {
				mroBlks = append(mroBlks, ptrAddr(a.shadowTypeLocked(m)))
			}
		}
		if len(mroBlks) > 0 {
			// Allocate immortal compact PyTupleObject directly from customPages
			// so shadow type metadata never perturbs LiveCounts() or handleTable.
			sz := (pyTupleItemsOff + len(mroBlks)*8 + 7) &^ 7
			if len(a.customPages) == 0 || a.customPages[len(a.customPages)-1].next+sz > a.customPages[len(a.customPages)-1].size {
				pgSz := max(256*1024, sz)
				base, err := arenaMmap(pgSz)
				if err != nil || base == 0 {
					panic("val: shadow tp_mro mmap failed: " + errString(err))
				}
				a.customPages = append(a.customPages, arenaPage{base: base, size: pgSz, next: 0})
			}
			mpg := &a.customPages[len(a.customPages)-1]
			mroStub := addrPtr(mpg.base + uintptr(mpg.next))
			mpg.next += sz
			clear(arenaBytes(mpg.base, mpg.size)[mpg.next-sz : mpg.next])
			*stubRefcnt(mroStub) = ImmortalRefcnt
			if TupleType != nil {
				storeOffHeapPtr(unsafe.Add(mroStub, StubOffType), a.shadowTypeLocked(TupleType))
			}
			*(*int64)(unsafe.Add(mroStub, pyTupleSizeOff)) = int64(len(mroBlks))
			for i, mb := range mroBlks {
				storeOffHeapPtr(unsafe.Add(mroStub, pyTupleItemsOff+i*8), addrPtr(mb))
			}
			storeOffHeapPtr(unsafe.Add(blk, 344), mroStub)
		}
	}
	a.cacheBuiltinTypeBlkLocked(t, blk)
	return blk
}

// toStubRaw creates or increments a stub for v without activating owner
// hydration. Callers that expose the stub to C must call activateOwner.
func (a *ShadowArena) toStubRaw(v Value) unsafe.Pointer {
	if v.ptr == nil {
		return nil
	}
	arenaOwnershipActive.Store(true)
	a.mu.Lock()
	a.ensureImmortalsLocked()
	if v.IsType() {
		t := v.AsType()
		blkAddr, existed := a.typeMap[t]
		blk := addrPtr(blkAddr)
		if !existed {
			blk = a.shadowTypeLocked(t)
			if a.typeSlotsDone == nil {
				a.typeSlotsDone = make(map[*PyType]struct{})
			}
			a.typeSlotsDone[t] = struct{}{}
		}
		a.mu.Unlock()
		if !existed && ShadowTypeInitHook != nil {
			ShadowTypeInitHook(t)
		}
		return blk
	}
	if stub, ok := a.reverseStub(v); ok {
		rc := *stubRefcnt(stub)
		if rc < ImmortalRefcnt {
			*stubRefcnt(stub) = rc + 1
		}
		a.mu.Unlock()
		return stub
	}
	a.mu.Unlock()

	var listItems []Value
	var tupleItems []Value
	dictLen := 0
	switch v.Kind() {
	case KindList:
		listItems = snapshotListItems(v)
	case KindTuple:
		tupleItems = snapshotTupleItems(v)
	case KindDict:
		if v.Type() == DictType {
			dictLen = v.AsDict().Len()
		}
	}

	a.mu.Lock()
	if stub, ok := a.reverseStub(v); ok {
		rc := *stubRefcnt(stub)
		if rc < ImmortalRefcnt {
			*stubRefcnt(stub) = rc + 1
		}
		a.mu.Unlock()
		return stub
	}
	if v.IsInt64() || v.Kind() == KindBigInt {
		stub := a.allocCompactLongLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsFloat64() {
		stub := a.allocCompactFloatLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsComplex() {
		stub := a.allocCompactComplexLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsBytes() && v.Type() == BytesType {
		stub := a.allocCompactBytesLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsByteArray() && v.Type() == ByteArrayType {
		stub := a.allocCompactByteArrayLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsAnyString() && v.Type() == StrType {
		stub := a.allocCompactUnicodeLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsTuple() {
		stub := a.allocCompactTupleLocked(v, tupleItems)
		a.mu.Unlock()
		return stub
	}
	if v.IsList() {
		stub := a.allocCompactListLocked(v, listItems)
		a.mu.Unlock()
		return stub
	}
	if v.IsDict() && v.Type() == DictType {
		stub := a.allocCompactDictLocked(v, dictLen)
		a.mu.Unlock()
		return stub
	}
	if v.IsMemoryView() {
		stub := a.allocCompactMemoryViewLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.Kind() == KindSlice {
		sl := v.AsSlice()
		s0, s1, s2 := sliceFieldOrNone(sl.Start), sliceFieldOrNone(sl.Stop), sliceFieldOrNone(sl.Step)
		a.mu.Unlock()
		startStub := a.toStubRaw(s0)
		stopStub := a.toStubRaw(s1)
		stepStub := a.toStubRaw(s2)
		a.mu.Lock()
		if stub, ok := a.reverseStub(v); ok {
			rc := *stubRefcnt(stub)
			if rc < ImmortalRefcnt {
				*stubRefcnt(stub) = rc + 1
			}
			a.mu.Unlock()
			a.decrefStub(startStub)
			a.decrefStub(stopStub)
			a.decrefStub(stepStub)
			return stub
		}
		stub := a.allocCompactSliceLocked(v, startStub, stopStub, stepStub)
		a.mu.Unlock()
		return stub
	}
	if isDateTimeInstance(v) != 0 {
		a.mu.Unlock()
		dtKind, data, fold, tz := extractDateTimeFields(v)
		var tzStub unsafe.Pointer
		if (dtKind == 2 || dtKind == 3) && tz.ptr != nil && !tz.IsNone() {
			tzStub = a.toStubRaw(tz)
		}
		a.mu.Lock()
		if stub, ok := a.reverseStub(v); ok {
			rc := *stubRefcnt(stub)
			if rc < ImmortalRefcnt {
				*stubRefcnt(stub) = rc + 1
			}
			a.mu.Unlock()
			a.decrefStub(tzStub)
			return stub
		}
		if dtKind != 0 {
			stub := a.allocCompactDateTimeLocked(v, dtKind, data, fold, tzStub)
			a.mu.Unlock()
			return stub
		}
		if tzStub != nil {
			a.mu.Unlock()
			a.decrefStub(tzStub)
			a.mu.Lock()
		}
	}
	if needsCustomLocked(v) {
		stub := a.allocCustomLocked(v)
		a.setReverse(v, stub)
		a.mu.Unlock()
		return stub
	}
	vt := v.Type()
	typeBlk := a.shadowTypeLocked(vt)
	_, slotsDone := a.typeSlotsDone[vt]
	if !slotsDone {
		if a.typeSlotsDone == nil {
			a.typeSlotsDone = make(map[*PyType]struct{})
		}
		a.typeSlotsDone[vt] = struct{}{}
	}
	stub := a.allocStubLocked()
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), typeBlk)
	idx := a.allocHandleLocked(v)
	*stubHandle(stub) = idx
	a.setReverse(v, stub)
	a.mu.Unlock()
	if !slotsDone && ShadowTypeSlotsHook != nil {
		ShadowTypeSlotsHook(vt)
	}
	return stub
}

// ToStub returns PyObject* for v with new reference (refcnt inc).
func (a *ShadowArena) ToStub(v Value) unsafe.Pointer {
	stub := a.toStubRaw(v)
	if stub != nil {
		a.activateOwner(v)
	}
	return stub
}

func (a *ShadowArena) toBorrowRaw(v Value) unsafe.Pointer {
	if v.ptr == nil {
		return nil
	}
	arenaOwnershipActive.Store(true)
	a.mu.Lock()
	a.ensureImmortalsLocked()
	if v.IsType() {
		t := v.AsType()
		blkAddr, existed := a.typeMap[t]
		blk := addrPtr(blkAddr)
		if !existed {
			blk = a.shadowTypeLocked(t)
			if a.typeSlotsDone == nil {
				a.typeSlotsDone = make(map[*PyType]struct{})
			}
			a.typeSlotsDone[t] = struct{}{}
		}
		a.mu.Unlock()
		if !existed && ShadowTypeInitHook != nil {
			ShadowTypeInitHook(t)
		}
		return blk
	}
	if stub, ok := a.reverseStub(v); ok {
		a.mu.Unlock()
		return stub
	}
	a.mu.Unlock()

	var listItems []Value
	var tupleItems []Value
	dictLen := 0
	switch v.Kind() {
	case KindList:
		listItems = snapshotListItems(v)
	case KindTuple:
		tupleItems = snapshotTupleItems(v)
	case KindDict:
		if v.Type() == DictType {
			dictLen = v.AsDict().Len()
		}
	}

	a.mu.Lock()
	a.ensureImmortalsLocked()
	if v.IsType() {
		t := v.AsType()
		blkAddr, existed := a.typeMap[t]
		blk := addrPtr(blkAddr)
		if !existed {
			blk = a.shadowTypeLocked(t)
			if a.typeSlotsDone == nil {
				a.typeSlotsDone = make(map[*PyType]struct{})
			}
			a.typeSlotsDone[t] = struct{}{}
		}
		a.mu.Unlock()
		if !existed && ShadowTypeInitHook != nil {
			ShadowTypeInitHook(t)
		}
		return blk
	}
	if stub, ok := a.reverseStub(v); ok {
		a.mu.Unlock()
		return stub
	}
	if v.IsInt64() || v.Kind() == KindBigInt {
		stub := a.allocCompactLongLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsFloat64() {
		stub := a.allocCompactFloatLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsComplex() {
		stub := a.allocCompactComplexLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsBytes() && v.Type() == BytesType {
		stub := a.allocCompactBytesLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsByteArray() && v.Type() == ByteArrayType {
		stub := a.allocCompactByteArrayLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsAnyString() && v.Type() == StrType {
		stub := a.allocCompactUnicodeLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsTuple() {
		stub := a.allocCompactTupleLocked(v, tupleItems)
		a.mu.Unlock()
		return stub
	}
	if v.IsList() {
		stub := a.allocCompactListLocked(v, listItems)
		a.mu.Unlock()
		return stub
	}
	if v.IsDict() && v.Type() == DictType {
		stub := a.allocCompactDictLocked(v, dictLen)
		a.mu.Unlock()
		return stub
	}
	if v.IsMemoryView() {
		stub := a.allocCompactMemoryViewLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.Kind() == KindSlice {
		sl := v.AsSlice()
		s0, s1, s2 := sliceFieldOrNone(sl.Start), sliceFieldOrNone(sl.Stop), sliceFieldOrNone(sl.Step)
		a.mu.Unlock()
		startStub := a.toStubRaw(s0)
		stopStub := a.toStubRaw(s1)
		stepStub := a.toStubRaw(s2)
		a.mu.Lock()
		if stub, ok := a.reverseStub(v); ok {
			a.mu.Unlock()
			a.decrefStub(startStub)
			a.decrefStub(stopStub)
			a.decrefStub(stepStub)
			return stub
		}
		stub := a.allocCompactSliceLocked(v, startStub, stopStub, stepStub)
		a.mu.Unlock()
		return stub
	}
	if isDateTimeInstance(v) != 0 {
		a.mu.Unlock()
		dtKind, data, fold, tz := extractDateTimeFields(v)
		var tzStub unsafe.Pointer
		if (dtKind == 2 || dtKind == 3) && tz.ptr != nil && !tz.IsNone() {
			tzStub = a.toStubRaw(tz)
		}
		a.mu.Lock()
		if stub, ok := a.reverseStub(v); ok {
			a.mu.Unlock()
			a.decrefStub(tzStub)
			return stub
		}
		if dtKind != 0 {
			stub := a.allocCompactDateTimeLocked(v, dtKind, data, fold, tzStub)
			a.mu.Unlock()
			return stub
		}
		if tzStub != nil {
			a.mu.Unlock()
			a.decrefStub(tzStub)
			a.mu.Lock()
		}
	}
	if needsCustomLocked(v) {
		stub := a.allocCustomLocked(v)
		a.setReverse(v, stub)
		a.mu.Unlock()
		return stub
	}
	vt := v.Type()
	typeBlk := a.shadowTypeLocked(vt)
	_, slotsDone := a.typeSlotsDone[vt]
	if !slotsDone {
		if a.typeSlotsDone == nil {
			a.typeSlotsDone = make(map[*PyType]struct{})
		}
		a.typeSlotsDone[vt] = struct{}{}
	}
	stub := a.allocStubLocked()
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), typeBlk)
	idx := a.allocHandleLocked(v)
	*stubHandle(stub) = idx
	a.setReverse(v, stub)
	a.mu.Unlock()
	if !slotsDone && ShadowTypeSlotsHook != nil {
		ShadowTypeSlotsHook(vt)
	}
	return stub
}

// BorrowStub returns PyObject* without inc ref (borrowed).
func (a *ShadowArena) BorrowStub(v Value) unsafe.Pointer {
	if v.ptr == nil {
		return nil
	}
	stub := a.toBorrowRaw(v)
	if stub != nil {
		if v.Kind() == KindList || v.Kind() == KindTuple {
			a.activateOwner(v)
		}
	}
	return stub
}

// FromStub returns Value for PyObject*.
func (a *ShadowArena) FromStub(p unsafe.Pointer) Value {
	if p == nil {
		return NoneVal()
	}
	a.mu.Lock()
	v := a.fromStubLocked(p)
	a.mu.Unlock()
	a.drainPendingDealloc()
	return v
}

// IsImmortal reports whether stub is immortal.
func (a *ShadowArena) IsImmortal(p unsafe.Pointer) bool {
	if p == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return *stubRefcnt(p) >= ImmortalRefcnt
}

const stubFlagDeferredFree uint64 = 1

// BeginCScope defers freeing non-custom stubs until the matching EndCScope so
// PyObject* pointer identity cannot collide during a C-API traversal.
func (a *ShadowArena) BeginCScope() {
	a.mu.Lock()
	a.deferFreeDepth++
	a.mu.Unlock()
}

// EndCScope releases any deferred stubs whose refcount is still zero.
func (a *ShadowArena) EndCScope() {
	a.mu.Lock()
	if a.deferFreeDepth > 0 {
		a.deferFreeDepth--
	}
	if a.deferFreeDepth > 0 {
		a.mu.Unlock()
		return
	}
	if len(a.scopeLists) > 0 {
		lists := a.scopeLists
		a.scopeLists = a.scopeLists[:0]
		for _, lp := range lists {
			if info, ok := a.customStubs[lp]; ok && info.kind == customKindList && info.handle < uint64(len(a.handleTable)) {
				a.syncListFromStubLocked(addrPtr(lp), a.handleTable[info.handle])
			}
		}
	}
	var freedOwners []Value
	if len(a.deferredFreeStubs) > 0 {
		pending := a.deferredFreeStubs
		a.deferredFreeStubs = a.deferredFreeStubs[:0]
		for _, loc := range pending {
			p := a.stubPtrLocked(loc)
			flags := *stubFlags(p) &^ stubFlagDeferredFree
			*stubFlags(p) = flags
			if *stubRefcnt(p) != 0 {
				continue
			}
			idx := *stubHandle(p)
			var v Value
			if idx < uint64(len(a.handleTable)) {
				v = a.handleTable[idx]
				a.handleTable[idx] = UnboundVal()
				a.freeHandles = append(a.freeHandles, idx)
			}
			if v.ptr != nil || v.num != 0 {
				delete(a.reverse, v)
			}
			delete(a.strCache, uintptr(p))
			*stubRefcnt(p) = 0
			storeOffHeapPtr(unsafe.Add(p, StubOffType), nil)
			*stubHandle(p) = 0
			*stubFlags(p) = 0
			a.freeStubs = append(a.freeStubs, loc)
			if isOwnerKind(v.Kind()) {
				freedOwners = append(freedOwners, v)
			}
		}
	}
	a.mu.Unlock()
	for _, v := range freedOwners {
		a.OwnDeactivate(v)
	}
	a.drainPendingDealloc()
}

// DeallocStub is called by _Py_Dealloc when refcnt hits 0.
func (a *ShadowArena) DeallocStub(p unsafe.Pointer) {
	if p == nil {
		return
	}
	a.mu.Lock()
	rc := *stubRefcnt(p)
	if rc >= ImmortalRefcnt {
		a.mu.Unlock()
		return
	}
	if rc != 0 {
		a.mu.Unlock()
		return
	}
	// Resolve handle (custom side map first; C may have overwritten offset 16).
	var idx uint64
	var info customStubInfo
	isCustom := false
	if h, ok := a.customStubs[uintptr(p)]; ok {
		info = h
		idx = h.handle
		isCustom = true
	} else {
		idx = *stubHandle(p)
	}
	if !isCustom && !a.isNormalStubPointerLocked(p) {
		// Already-freed custom stub, type block, or external object: never
		// treat it as a normal arena stub (would panic while holding a.mu).
		a.mu.Unlock()
		return
	}
	if !isCustom && a.deferFreeDepth > 0 {
		if (*stubFlags(p) & stubFlagDeferredFree) == 0 {
			*stubFlags(p) |= stubFlagDeferredFree
			a.deferredFreeStubs = append(a.deferredFreeStubs, a.stubLocLocked(p))
		}
		var dv Value
		if idx < uint64(len(a.handleTable)) {
			dv = a.handleTable[idx]
		}
		a.mu.Unlock()
		if isOwnerKind(dv.Kind()) {
			a.OwnDeactivate(dv)
		}
		return
	}
	var v Value
	if idx < uint64(len(a.handleTable)) {
		v = a.handleTable[idx]
		a.handleTable[idx] = UnboundVal()
		a.freeHandles = append(a.freeHandles, idx)
	}
	if isCustom {
		kind := info.kind
		var sliceStart, sliceStop, sliceStep unsafe.Pointer
		if kind == customKindSlice {
			sliceStart = *(*unsafe.Pointer)(unsafe.Add(p, pySliceStartOff))
			sliceStop = *(*unsafe.Pointer)(unsafe.Add(p, pySliceStopOff))
			sliceStep = *(*unsafe.Pointer)(unsafe.Add(p, pySliceStepOff))
			storeOffHeapPtr(unsafe.Add(p, pySliceStartOff), nil)
			storeOffHeapPtr(unsafe.Add(p, pySliceStopOff), nil)
			storeOffHeapPtr(unsafe.Add(p, pySliceStepOff), nil)
		}
		var dtTz unsafe.Pointer
		if kind == customKindDateTime && *(*byte)(unsafe.Add(p, 24)) != 0 {
			switch info.subKind {
			case 2:
				dtTz = *(*unsafe.Pointer)(unsafe.Add(p, 32))
				*(*byte)(unsafe.Add(p, 24)) = 0
				storeOffHeapPtr(unsafe.Add(p, 32), nil)
			case 3:
				dtTz = *(*unsafe.Pointer)(unsafe.Add(p, 40))
				*(*byte)(unsafe.Add(p, 24)) = 0
				storeOffHeapPtr(unsafe.Add(p, 40), nil)
			}
		}
		if kind == customKindByteArray {
			*(*int64)(unsafe.Add(p, pyByteArraySizeOff)) = 0
			*(*int64)(unsafe.Add(p, pyByteArrayAllocOff)) = 0
			storeOffHeapPtr(unsafe.Add(p, pyByteArrayBytesOff), nil)
			storeOffHeapPtr(unsafe.Add(p, pyByteArrayStartOff), nil)
		}
		if ps, ok := a.customPinners[uintptr(p)]; ok {
			ps.Unpin()
			delete(a.customPinners, uintptr(p))
		}
		_, mirrorReady := a.listMirrorReady[uintptr(p)]
		delete(a.customStubs, uintptr(p))
		delete(a.listMirrorReady, uintptr(p))
		delete(a.reverse, v)
		delete(a.strCache, uintptr(p))
		if v.ptr != nil && v.ptr.Kind == KindNative {
			ci := v.AsCInstance()
			if ci != nil && !ci.DeallocCalled {
				ci.DeallocCalled = true
			}
		}
		hook := CDeallocHook
		a.mu.Unlock()
		if kind == customKindSlice {
			a.decrefStub(sliceStart)
			a.decrefStub(sliceStop)
			a.decrefStub(sliceStep)
		}
		if dtTz != nil {
			a.decrefStub(dtTz)
		}
		if kind == customKindList {
			a.syncListFromStubValue(p, v, mirrorReady)
			storeOffHeapPtr(unsafe.Add(p, pyListItemsPtrOff), nil)
			*(*int64)(unsafe.Add(p, pyListSizeOff)) = 0
			*(*int64)(unsafe.Add(p, pyListAllocatedOff)) = 0
		}
		if isOwnerKind(v.Kind()) {
			a.OwnDeactivate(v)
		}
		if kind == customKindNone && hook != nil && v.ptr != nil {
			hook(v)
		}
		return
	}
	// Non-custom path: lock still held from top (no re-acquire). Release at end.
	if v.ptr != nil || v.num != 0 {
		delete(a.reverse, v)
	}
	if ps, ok := a.customPinners[uintptr(p)]; ok {
		ps.Unpin()
		delete(a.customPinners, uintptr(p))
	}
	delete(a.strCache, uintptr(p))
	*stubRefcnt(p) = 0
	storeOffHeapPtr(unsafe.Add(p, StubOffType), nil)
	*stubHandle(p) = 0
	*stubFlags(p) = 0
	a.freeStubs = append(a.freeStubs, a.stubLocLocked(p))
	a.mu.Unlock()
	if isOwnerKind(v.Kind()) {
		a.OwnDeactivate(v)
	}
}

// ShadowType returns PyTypeObject* for t.
func (a *ShadowArena) ShadowType(t *PyType) unsafe.Pointer {
	if t == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.shadowTypeLocked(t)
}

// TypeFromShadow returns *PyType for shadow type ptr.
func (a *ShadowArena) TypeFromShadow(p unsafe.Pointer) *PyType {
	if p == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.typeReverse[uintptr(p)]
}

func (a *ShadowArena) pinStrCacheLocked(p unsafe.Pointer, b []byte) {
	ps, ok := a.customPinners[uintptr(p)]
	if !ok {
		ps = &PinnerState{}
		a.customPinners[uintptr(p)] = ps
	} else {
		ps.Unpin()
	}
	ps.Pin(b)
}

// StubUTF8 returns cached NUL-terminated pointer for string/bytes Value behind stub.
// Allocates on first use, keeps Go slice alive in strCache.
func (a *ShadowArena) StubUTF8(p unsafe.Pointer) unsafe.Pointer {
	if p == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	info, isCustom := a.customStubs[uintptr(p)]
	if b, ok := a.strCache[uintptr(p)]; ok {
		if len(b) == 0 {
			return nil
		}
		// Refresh a cached bytearray buffer after either Python or C resizes it.
		var vCheck Value
		if isCustom {
			if info.handle < uint64(len(a.handleTable)) && info.kind != customKindBytes {
				vCheck = a.handleTable[info.handle]
			}
		} else if idx := *stubHandle(p); idx < uint64(len(a.handleTable)) {
			vCheck = a.handleTable[idx]
		}
		if vCheck.IsByteArray() {
			if info.kind == customKindByteArray {
				return a.syncByteArrayStubLocked(p, vCheck.AsByteArray())
			}
			ba := vCheck.AsByteArray()
			ba.mu.Lock()
			n := len(ba.Bytes())
			if n == 0 && len(b) == 1 && b[0] == 0 && cap(ba.Bytes()) == 0 {
				ba.mu.Unlock()
				return unsafe.Pointer(&b[0])
			}
			if cap(ba.Bytes()) <= n {
				nb := make([]byte, n, n+1)
				copy(nb, ba.Bytes())
				ba.SetBytes(nb)
			}
			nb := ba.Bytes()[:n+1]
			nb[n] = 0
			ba.mu.Unlock()
			a.strCache[uintptr(p)] = nb
			a.pinStrCacheLocked(p, nb)
			return unsafe.Pointer(&nb[0])
		}
		return unsafe.Pointer(&b[0])
	}
	var v Value
	if isCustom {
		if info.handle >= uint64(len(a.handleTable)) {
			return nil
		}
		if info.kind == customKindBytes {
			return unsafe.Add(p, pyBytesDataOff)
		}
		v = a.handleTable[info.handle]
		if info.kind == customKindUnicode && v.IsNone() {
			s := readCompactUnicode(p)
			setUnicodeStubHash(p, s)
			v = NewStringVal(s)
			a.handleTable[info.handle] = v
			a.setReverse(v, p)
		}
	} else {
		idx := *stubHandle(p)
		if idx >= uint64(len(a.handleTable)) {
			return nil
		}
		v = a.handleTable[idx]
	}
	var b []byte
	switch {
	case v.IsAnyString():
		s := v.AsString()
		b = append([]byte(s), 0)
	case v.IsBytes():
		bs := v.AsBytes()
		if n := len(bs.Data); n > 0 {
			// Share the live backing array so C extensions following the
			// PyBytes_FromStringAndSize(NULL, n) + PyBytes_AsString write
			// pattern populate bs.Data directly (zero-copy, CPython parity).
			if cap(bs.Data) <= n {
				nb := make([]byte, n, n+1)
				copy(nb, bs.Data)
				bs.Data = nb
			}
			b = bs.Data[:n+1]
			b[n] = 0
		} else {
			b = []byte{0}
		}
	case v.IsByteArray():
		if info.kind == customKindByteArray {
			return a.syncByteArrayStubLocked(p, v.AsByteArray())
		}
		ba := v.AsByteArray()
		// Expose ba.Bytes() directly so C extensions can resize and write it.
		ba.mu.Lock()
		n := len(ba.Bytes())
		if cap(ba.Bytes()) <= n {
			nb := make([]byte, n, n+1)
			copy(nb, ba.Bytes())
			ba.SetBytes(nb)
		}
		b = ba.Bytes()[:n+1]
		b[n] = 0
		ba.mu.Unlock()
	default:
		return nil
	}
	if len(b) == 0 {
		b = []byte{0}
	}
	a.strCache[uintptr(p)] = b
	a.pinStrCacheLocked(p, b)
	return unsafe.Pointer(&b[0])
}

// StubSetImmortal forces immortal (for internal use).
func (a *ShadowArena) StubSetImmortal(p unsafe.Pointer) {
	if p == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	*stubRefcnt(p) = ImmortalRefcnt
}

// Package-level helpers via default arena.
func ArenaToStub(v Value) unsafe.Pointer       { return GetDefaultArena().ToStub(v) }
func ArenaBorrowStub(v Value) unsafe.Pointer   { return GetDefaultArena().BorrowStub(v) }
func ArenaFromStub(p unsafe.Pointer) Value     { return GetDefaultArena().FromStub(p) }
func ArenaDealloc(p unsafe.Pointer)            { GetDefaultArena().DeallocStub(p) }
func ArenaShadowType(t *PyType) unsafe.Pointer { return GetDefaultArena().ShadowType(t) }

// ArenaAllocTypeBlock returns zeroed off-heap storage suitable for a synthetic
// C PyTypeObject block in tests. The memory is not Go-heap allocated, so
// cgocheck2 permits C-visible type pointers to be stored in it.
func ArenaAllocTypeBlock() unsafe.Pointer {
	a := GetDefaultArena()
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.allocCustomBytesLocked(TypeBlockSize)
}

// ArenaAllocBytes returns zeroed off-heap storage of n bytes.
func ArenaAllocBytes(n int) unsafe.Pointer {
	a := GetDefaultArena()
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.allocCustomBytesLocked(n)
}

// ArenaAllocCString copies s into off-heap NUL-terminated storage.
func ArenaAllocCString(s string) unsafe.Pointer {
	a := GetDefaultArena()
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.allocCustomBytesLocked(len(s) + 1)
	copy(unsafe.Slice((*byte)(p), len(s)), s)
	*(*byte)(unsafe.Add(p, len(s))) = 0
	return p
}
func ArenaTypeFromShadow(p unsafe.Pointer) *PyType {
	return GetDefaultArena().TypeFromShadow(p)
}
func ArenaStubUTF8(p unsafe.Pointer) unsafe.Pointer {
	return GetDefaultArena().StubUTF8(p)
}

// PinStubIfCExt increments the C ob_refcnt of a C-extension instance stub
// stored inside a Go-managed container so C Py_DECREF does not run tp_dealloc
// while the Go container still holds the value.
func (a *ShadowArena) PinStubIfCExt(v Value) {
	if v.HeaderPtr() == nil || v.Kind() != KindNative {
		return
	}
	tp := v.Type()
	if tp == nil || (tp.Flags&FlagHasCExtBase) == 0 {
		return
	}
	a.mu.Lock()
	if stub, ok := a.reverseStub(v); ok && stub != nil {
		rc := *stubRefcnt(stub)
		if rc > 0 && rc < ImmortalRefcnt {
			*stubRefcnt(stub) = rc + 1
		}
	}
	a.mu.Unlock()
}

// UnpinStubIfCExt decrements the C ob_refcnt previously acquired by
// PinStubIfCExt. When keepAlive is true (e.g. popping an element that is
// immediately returned to the caller), the refcount is never dropped below 1
// so the returned stub remains valid across the Go->C bridge.
func (a *ShadowArena) UnpinStubIfCExt(v Value, keepAlive bool) {
	if v.HeaderPtr() == nil || v.Kind() != KindNative {
		return
	}
	tp := v.Type()
	if tp == nil || (tp.Flags&FlagHasCExtBase) == 0 {
		return
	}
	a.mu.Lock()
	stub, ok := a.reverseStub(v)
	if !ok || stub == nil {
		a.mu.Unlock()
		return
	}
	rc := *stubRefcnt(stub)
	if rc <= 0 || rc >= ImmortalRefcnt {
		a.mu.Unlock()
		return
	}
	if keepAlive && rc == 1 {
		a.mu.Unlock()
		return
	}
	rc--
	*stubRefcnt(stub) = rc
	if rc == 0 {
		a.mu.Unlock()
		a.DeallocStub(stub)
		return
	}
	a.mu.Unlock()
}

// ArenaPinStubIfCExt pins a C-extension stub in the default arena.
func ArenaPinStubIfCExt(v Value) { GetDefaultArena().PinStubIfCExt(v) }

// ArenaUnpinStubIfCExt unpins a C-extension stub in the default arena.
func ArenaUnpinStubIfCExt(v Value, keepAlive bool) { GetDefaultArena().UnpinStubIfCExt(v, keepAlive) }

// AliasShadowType registers an external type block (shim data symbol) as the shadow for t.
func AliasShadowType(a *ShadowArena, t *PyType, blk unsafe.Pointer) {
	if a == nil || t == nil || blk == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.typeMap[t] = ptrAddr(blk)
	a.typeReverse[uintptr(blk)] = t
	a.cacheBuiltinTypeBlkLocked(t, blk)
}

// AliasShadowStub registers an external object block (shim _Py_*Struct) as the stub for v.
// The block must be at least 32 bytes; it is initialized as an immortal stub
// with refcnt=Immortal, type=shadow of v.Type(), handle pointing at v.
func AliasShadowStub(a *ShadowArena, v Value, blk unsafe.Pointer) {
	if a == nil || blk == nil || v.HeaderPtr() == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureImmortalsLocked()
	if a.reverse[v] == ptrAddr(blk) {
		return
	}
	*stubRefcnt(blk) = ImmortalRefcnt
	storeOffHeapPtr(unsafe.Add(blk, StubOffType), a.shadowTypeLocked(v.Type()))
	idx := a.allocHandleLocked(v)
	*stubFlags(blk) = 0
	switch {
	case v.IsBool():
		initBoolLongHeader(blk, v.AsBool())
		if v.AsBool() {
			a.boolTrueStub = ptrAddr(blk)
		} else {
			a.boolFalseStub = ptrAddr(blk)
		}
		a.customStubs[uintptr(blk)] = customStubInfo{handle: idx, kind: customKindLong}
	case v.IsComplex():
		c := v.AsComplex()
		*(*float64)(unsafe.Add(blk, 16)) = c.Real
		*(*float64)(unsafe.Add(blk, 24)) = c.Imag
		a.customStubs[uintptr(blk)] = customStubInfo{handle: idx, kind: customKindComplex}
	default:
		*stubHandle(blk) = idx
		a.customStubs[uintptr(blk)] = customStubInfo{handle: idx, kind: customKindNone}
	}
	a.setReverse(v, blk)
	if v.IsNone() || v.IsBool() || v.IsNotImplemented() || v.IsEllipsis() {
		a.immortalStubs[v] = ptrAddr(blk)
	}
}

// ForgetStubForValue drops reverse/handle entries when Go GC collects a C instance
// whose C refcount never hit zero (orphaned). Safe to call multiple times.
func (a *ShadowArena) ForgetStubForValue(v Value) {
	if v.HeaderPtr() == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	// If the stub still exists and refcount is 1 (Go-owned), free it.
	// If refcount >1 (C holds refs), leave handle so C can still FromStub, but clear reverse
	// so GC'd Value is not returned for a stale pointer. For MVP, only free when refcount==1.
	if stub, ok := a.reverseStub(v); ok {
		rc := *stubRefcnt(stub)
		if rc < ImmortalRefcnt && rc <= 1 {
			if info, isCustom := a.customStubs[uintptr(stub)]; isCustom {
				delete(a.customStubs, uintptr(stub))
				delete(a.listMirrorReady, uintptr(stub))
				if info.handle < uint64(len(a.handleTable)) {
					a.handleTable[info.handle] = UnboundVal()
					a.freeHandles = append(a.freeHandles, info.handle)
				}
				*stubRefcnt(stub) = 0
				delete(a.reverse, v)
				return
			}
			if idx := *stubHandle(stub); idx < uint64(len(a.handleTable)) {
				a.handleTable[idx] = UnboundVal()
				a.freeHandles = append(a.freeHandles, idx)
			}
			*stubRefcnt(stub) = 0
			delete(a.reverse, v)
			a.freeStubs = append(a.freeStubs, a.stubLocLocked(stub))
		}
	}
}

// AllocUnicodeBuffer allocates a writable CPython 3.15 compact Unicode buffer.
func (a *ShadowArena) AllocUnicodeBuffer(length int, maxchar uint32) unsafe.Pointer {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureImmortalsLocked()
	stub, total := a.allocUnicodeRawLocked(length, maxchar)
	hidx := a.allocHandleLocked(NoneVal())
	a.customStubs[uintptr(stub)] = customStubInfo{size: total, handle: hidx, kind: customKindUnicode}
	return stub
}

// SetTypeDataOffset records the PEP 697 inline type-data offset for t.
func (a *ShadowArena) SetTypeDataOffset(t *PyType, off int) {
	if t == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.typeDataOffsets[t] = off
}

// TypeDataOffset returns the PEP 697 inline type-data offset for t (0 if unset).
func (a *ShadowArena) TypeDataOffset(t *PyType) int {
	if t == nil {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.typeDataOffsets[t]
}

// SyncListStub updates the Go list from direct C writes into PyListObject.ob_item.
func (a *ShadowArena) SyncListStub(p unsafe.Pointer) {
	if p == nil {
		return
	}
	a.mu.Lock()
	if info, ok := a.customStubs[uintptr(p)]; ok && info.kind == customKindList && info.handle < uint64(len(a.handleTable)) {
		a.syncListFromStubLocked(p, a.handleTable[info.handle])
	}
	a.mu.Unlock()
	a.drainPendingDealloc()
}

// SetListStubItem mirrors a PyList_SetItem write into the custom PyListObject.ob_item slot.
func (a *ShadowArena) SetListStubItem(p unsafe.Pointer, i int, itemStub unsafe.Pointer) {
	if p == nil || i < 0 {
		return
	}
	a.mu.Lock()
	if a.customStubs[uintptr(p)].kind != customKindList {
		a.mu.Unlock()
		return
	}
	n := int(*(*int64)(unsafe.Add(p, pyListSizeOff)))
	itemsPtr := *(*unsafe.Pointer)(unsafe.Add(p, pyListItemsPtrOff))
	if itemsPtr == nil || i >= n {
		a.mu.Unlock()
		return
	}
	storeOffHeapPtr(unsafe.Add(itemsPtr, i*8), itemStub)
	a.mu.Unlock()
}

// AppendListStubItem mirrors a PyList_Append write into a compact PyListObject
// stub so C/Cython code reading ob_size/ob_item inline sees the appended item.
func (a *ShadowArena) AppendListStubItem(p unsafe.Pointer, itemStub unsafe.Pointer) {
	if p == nil || itemStub == nil {
		return
	}
	a.mu.Lock()
	if a.customStubs[uintptr(p)].kind != customKindList {
		a.mu.Unlock()
		return
	}
	n := int(*(*int64)(unsafe.Add(p, pyListSizeOff)))
	allocated := int(*(*int64)(unsafe.Add(p, pyListAllocatedOff)))
	itemsPtr := *(*unsafe.Pointer)(unsafe.Add(p, pyListItemsPtrOff))
	if itemsPtr == nil || n >= allocated {
		newCap := max(allocated*2, 4)
		if newCap <= n {
			newCap = n + 1
		}
		newBuf := a.allocCustomBytesLocked(newCap * 8)
		if itemsPtr != nil && n > 0 {
			for i := range n {
				*(*uintptr)(unsafe.Add(newBuf, i*8)) = *(*uintptr)(unsafe.Add(itemsPtr, i*8))
			}
		}
		itemsPtr = newBuf
		storeOffHeapPtr(unsafe.Add(p, pyListItemsPtrOff), itemsPtr)
		*(*int64)(unsafe.Add(p, pyListAllocatedOff)) = int64(newCap)
	}
	storeOffHeapPtr(unsafe.Add(itemsPtr, n*8), itemStub)
	*(*int64)(unsafe.Add(p, pyListSizeOff)) = int64(n + 1)
	a.mu.Unlock()
}

func (a *ShadowArena) listAppendMirror(owner Value, item Value) {
	a.mu.Lock()
	stub, ok := a.reverseStub(owner)
	if !ok || a.customStubs[uintptr(stub)].kind != customKindList {
		a.mu.Unlock()
		return
	}
	if _, ready := a.listMirrorReady[uintptr(stub)]; !ready {
		a.mu.Unlock()
		return
	}
	n := int(*(*int64)(unsafe.Add(stub, pyListSizeOff)))
	allocated := int(*(*int64)(unsafe.Add(stub, pyListAllocatedOff)))
	itemsPtr := *(*unsafe.Pointer)(unsafe.Add(stub, pyListItemsPtrOff))
	if itemsPtr == nil || n >= allocated {
		newCap := max(allocated*2, 4)
		if newCap <= n {
			newCap = n + 1
		}
		newBuf := a.allocCustomBytesLocked(newCap * 8)
		if itemsPtr != nil && n > 0 {
			for i := range n {
				*(*uintptr)(unsafe.Add(newBuf, i*8)) = *(*uintptr)(unsafe.Add(itemsPtr, i*8))
			}
		}
		itemsPtr = newBuf
		storeOffHeapPtr(unsafe.Add(stub, pyListItemsPtrOff), itemsPtr)
		*(*int64)(unsafe.Add(stub, pyListAllocatedOff)) = int64(newCap)
	}
	storeOffHeapPtr(unsafe.Add(itemsPtr, n*8), a.stubForChildLocked(item))
	*(*int64)(unsafe.Add(stub, pyListSizeOff)) = int64(n + 1)
	a.mu.Unlock()
}

func (a *ShadowArena) listSetMirror(owner Value, idx int, item Value) {
	a.mu.Lock()
	stub, ok := a.reverseStub(owner)
	if !ok || a.customStubs[uintptr(stub)].kind != customKindList {
		a.mu.Unlock()
		return
	}
	if _, ready := a.listMirrorReady[uintptr(stub)]; !ready {
		a.mu.Unlock()
		return
	}
	n := int(*(*int64)(unsafe.Add(stub, pyListSizeOff)))
	itemsPtr := *(*unsafe.Pointer)(unsafe.Add(stub, pyListItemsPtrOff))
	if itemsPtr == nil || idx < 0 || idx >= n {
		a.mu.Unlock()
		return
	}
	storeOffHeapPtr(unsafe.Add(itemsPtr, idx*8), a.stubForChildLocked(item))
	a.mu.Unlock()
}

func (a *ShadowArena) listPopMirror(owner Value) {
	a.mu.Lock()
	stub, ok := a.reverseStub(owner)
	if !ok || a.customStubs[uintptr(stub)].kind != customKindList {
		a.mu.Unlock()
		return
	}
	if _, ready := a.listMirrorReady[uintptr(stub)]; !ready {
		a.mu.Unlock()
		return
	}
	n := int(*(*int64)(unsafe.Add(stub, pyListSizeOff)))
	if n <= 0 {
		a.mu.Unlock()
		return
	}
	itemsPtr := *(*unsafe.Pointer)(unsafe.Add(stub, pyListItemsPtrOff))
	if itemsPtr != nil {
		storeOffHeapPtr(unsafe.Add(itemsPtr, (n-1)*8), nil)
	}
	*(*int64)(unsafe.Add(stub, pyListSizeOff)) = int64(n - 1)
	a.mu.Unlock()
}

// ReverseListStub reverses ob_item in place for a compact PyListObject stub.
func (a *ShadowArena) ReverseListStub(p unsafe.Pointer) {
	if p == nil {
		return
	}
	a.mu.Lock()
	if a.customStubs[uintptr(p)].kind != customKindList {
		a.mu.Unlock()
		return
	}
	n := int(*(*int64)(unsafe.Add(p, pyListSizeOff)))
	itemsPtr := *(*unsafe.Pointer)(unsafe.Add(p, pyListItemsPtrOff))
	if itemsPtr != nil && n > 1 {
		for i, j := 0, n-1; i < j; i, j = i+1, j-1 {
			pi := unsafe.Add(itemsPtr, i*8)
			pj := unsafe.Add(itemsPtr, j*8)
			*(*uintptr)(pi), *(*uintptr)(pj) = *(*uintptr)(pj), *(*uintptr)(pi)
		}
	}
	a.mu.Unlock()
}

// StubMatchesValue reports whether stub is still the current reverse stub for
// the object at obj. It is used by deferred cleanup callbacks that must not
// decref a stub that was already released explicitly.
func (a *ShadowArena) StubMatchesValue(stub unsafe.Pointer, obj *ObjectHeader) bool {
	if stub == nil || obj == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.reverseStub(Value{ptr: obj})
	return ok && s == stub
}

func ArenaStubMatchesValue(stub unsafe.Pointer, obj *ObjectHeader) bool {
	return GetDefaultArena().StubMatchesValue(stub, obj)
}

// ArenaStubMatchesValueAddr is the uintptr-address form used by GC cleanup
// callbacks that must not retain a Go pointer to the object.
func ArenaStubMatchesValueAddr(stub unsafe.Pointer, addr uintptr) bool {
	a := GetDefaultArena()
	if stub == nil || addr == 0 {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var idx uint64
	if info, ok := a.customStubs[uintptr(stub)]; ok {
		idx = info.handle
	} else if a.isNormalStubPointerLocked(stub) {
		idx = *stubHandle(stub)
	} else {
		return false
	}
	if idx >= uint64(len(a.handleTable)) {
		return false
	}
	v := a.handleTable[idx]
	if v.ptr == nil || uintptr(unsafe.Pointer(v.ptr)) != addr {
		return false
	}
	s, ok := a.reverseStub(v)
	return ok && s == stub
}

// ArenaStats exposes counts for GC/leak tests.
func (a *ShadowArena) ArenaStats() (handles int, freeStubs int, reverse int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.handleTable), len(a.freeStubs), len(a.reverse)
}

// LiveCounts exposes live custom/handle counts for zero-leak tests.
func (a *ShadowArena) LiveCounts() (liveHandles int, liveCustom int, liveReverse int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	deferredDead := 0
	for _, loc := range a.deferredFreeStubs {
		if *stubRefcnt(a.stubPtrLocked(loc)) == 0 {
			deferredDead++
		}
	}
	return len(a.handleTable) - len(a.freeHandles) - deferredDead, len(a.customStubs), len(a.reverse) - deferredDead
}

// ArenaAllocUnicodeSubclassStub allocates a non-compact CPython 3.15
// PyUnicodeObject stub sized to effectiveBasicsize(t) (at least 64 bytes) for
// a C-extension subclass of str, preserving both the unicode payload and extra
// subclass C fields. The returned stub carries ob_type = shadow(t) and a new
// reference (refcnt = 1).
func ArenaAllocUnicodeSubclassStub(t *PyType, s string) unsafe.Pointer {
	a := GetDefaultArena()
	a.mu.Lock()
	defer a.mu.Unlock()
	obj := &PyString{
		Header: ObjectHeader{Kind: KindString, Type: t},
		Data:   s,
	}
	v := Value{num: 0, ptr: &obj.Header}
	var maxchar uint32
	length := 0
	isASCII := true
	for i := range len(s) {
		if s[i] >= 0x80 {
			isASCII = false
			break
		}
	}
	if isASCII {
		length = len(s)
		maxchar = 0x7f
	} else {
		for _, r := range s {
			length++
			if uint32(r) > maxchar {
				maxchar = uint32(r)
			}
		}
	}
	var kind int
	switch {
	case maxchar <= 0x7f:
		kind = 1
	case maxchar <= 0xff:
		kind = 1
	case maxchar <= 0xffff:
		kind = 2
	default:
		kind = 4
	}
	basicsize := max(effectiveBasicsize(t), 64)
	total := basicsize + CustomPayloadPrefixSize
	if total%8 != 0 {
		total += 8 - (total % 8)
	}
	base := a.allocCustomBytesLocked(total)
	clear(unsafe.Slice((*byte)(base), total))
	stub := unsafe.Add(base, CustomPayloadPrefixSize)
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(t))
	*(*int64)(unsafe.Add(stub, pyUnicodeLenOff)) = int64(length)
	setUnicodeStubHash(stub, s)
	state := uint32(kind << pyUnicodeKindShift)
	if isASCII {
		state |= pyUnicodeStateASCII
	}
	*(*uint32)(unsafe.Add(stub, pyUnicodeStateOff)) = state
	// Non-compact payload lives in a separate buffer pointed to by utf8 and data.any.
	dataSize := max(length*kind+kind, 8)
	dataBuf := a.allocCustomBytesLocked(dataSize)
	clear(unsafe.Slice((*byte)(dataBuf), dataSize))
	switch {
	case isASCII:
		if len(s) > 0 {
			copy(unsafe.Slice((*byte)(dataBuf), len(s)), s)
		}
		*(*int64)(unsafe.Add(stub, pyASCIIObjectSize)) = int64(len(s)) // utf8_length @ 40
		storeOffHeapPtr(unsafe.Add(stub, 48), dataBuf)                 // utf8 @ 48

		storeOffHeapPtr(unsafe.Add(stub, 56), dataBuf) // data.any @ 56

	case kind == 1:
		dst := unsafe.Slice((*byte)(dataBuf), length)
		i := 0
		for _, r := range s {
			dst[i] = byte(r)
			i++
		}
		utf8Buf := a.allocCustomBytesLocked(len(s) + 1)
		copy(unsafe.Slice((*byte)(utf8Buf), len(s)), s)
		*(*byte)(unsafe.Add(utf8Buf, len(s))) = 0
		*(*int64)(unsafe.Add(stub, pyASCIIObjectSize)) = int64(len(s))
		storeOffHeapPtr(unsafe.Add(stub, 48), utf8Buf)
		storeOffHeapPtr(unsafe.Add(stub, 56), dataBuf)
	case kind == 2:
		dst := unsafe.Slice((*uint16)(dataBuf), length)
		i := 0
		for _, r := range s {
			dst[i] = uint16(r)
			i++
		}
		utf8Buf := a.allocCustomBytesLocked(len(s) + 1)
		copy(unsafe.Slice((*byte)(utf8Buf), len(s)), s)
		*(*byte)(unsafe.Add(utf8Buf, len(s))) = 0
		*(*int64)(unsafe.Add(stub, pyASCIIObjectSize)) = int64(len(s))
		storeOffHeapPtr(unsafe.Add(stub, 48), utf8Buf)
		storeOffHeapPtr(unsafe.Add(stub, 56), dataBuf)
	default:
		dst := unsafe.Slice((*uint32)(dataBuf), length)
		i := 0
		for _, r := range s {
			dst[i] = uint32(r)
			i++
		}
		utf8Buf := a.allocCustomBytesLocked(len(s) + 1)
		copy(unsafe.Slice((*byte)(utf8Buf), len(s)), s)
		*(*byte)(unsafe.Add(utf8Buf, len(s))) = 0
		*(*int64)(unsafe.Add(stub, pyASCIIObjectSize)) = int64(len(s))
		storeOffHeapPtr(unsafe.Add(stub, 48), utf8Buf)
		storeOffHeapPtr(unsafe.Add(stub, 56), dataBuf)
	}
	hidx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{size: total, handle: hidx, kind: customKindUnicode}
	a.setReverse(v, stub)
	return stub
}

// ArenaAllocFloatSubclassStub allocates a CPython 3.15 PyFloatObject stub
// sized to effectiveBasicsize(t) (at least 24 bytes) for a C-extension subclass
// of float, writing math.Float64bits(f) at offset +16 (ob_fval) and storing
// Float64Val(f) in Slots[0] of the Go instance. The returned stub carries
// ob_type = shadow(t) and a new reference (refcnt = 1).
func ArenaAllocFloatSubclassStub(t *PyType, f float64) unsafe.Pointer {
	a := GetDefaultArena()
	a.mu.Lock()
	defer a.mu.Unlock()
	obj := &PyInstance{
		Header: ObjectHeader{Kind: KindInstance, Type: t},
		Slots:  []Value{Float64Val(f)},
		Shape:  DefaultRootShape(),
	}
	v := Value{num: 0, ptr: &obj.Header}
	basicsize := max(effectiveBasicsize(t), 24)
	total := basicsize + CustomPayloadPrefixSize
	if total%8 != 0 {
		total += 8 - (total % 8)
	}
	base := a.allocCustomBytesLocked(total)
	clear(unsafe.Slice((*byte)(base), total))
	stub := unsafe.Add(base, CustomPayloadPrefixSize)
	*stubRefcnt(stub) = 1
	storeOffHeapPtr(unsafe.Add(stub, StubOffType), a.shadowTypeLocked(t))
	*(*uint64)(unsafe.Add(stub, 16)) = math.Float64bits(f)
	hidx := a.allocHandleLocked(v)
	a.customStubs[uintptr(stub)] = customStubInfo{size: total, handle: hidx, kind: customKindFloat}
	a.setReverse(v, stub)
	return stub
}

// ArenaAllocUnicodeBuffer allocates a CPython-layout unicode buffer.
func ArenaAllocUnicodeBuffer(length int, maxchar uint32) unsafe.Pointer {
	return GetDefaultArena().AllocUnicodeBuffer(length, maxchar)
}
func ArenaSetTypeDataOffset(t *PyType, off int) { GetDefaultArena().SetTypeDataOffset(t, off) }
func ArenaTypeDataOffset(t *PyType) int         { return GetDefaultArena().TypeDataOffset(t) }
func ArenaSyncListStub(p unsafe.Pointer)        { GetDefaultArena().SyncListStub(p) }
func ArenaSetListStubItem(p unsafe.Pointer, i int, itemStub unsafe.Pointer) {
	GetDefaultArena().SetListStubItem(p, i, itemStub)
}
func ArenaAppendListStubItem(p unsafe.Pointer, itemStub unsafe.Pointer) {
	GetDefaultArena().AppendListStubItem(p, itemStub)
}
func ArenaReverseListStub(p unsafe.Pointer) {
	GetDefaultArena().ReverseListStub(p)
}

// ArenaSyncListSizeFromGo updates a compact PyListObject stub's ob_size after a
// Go-side mutation (such as list.clear()) so subsequent C reads/syncs do not
// resurrect cleared elements. No-op when no shadow arena has been initialized.
func ArenaSyncListSizeFromGo(v Value) {
	a := defaultArena
	if a == nil || !v.IsList() {
		return
	}
	a.mu.Lock()
	if stub, ok := a.reverseStub(v); ok && a.customStubs[uintptr(stub)].kind == customKindList {
		*(*int64)(unsafe.Add(stub, pyListSizeOff)) = int64(v.AsList().Len())
	}
	a.mu.Unlock()
}

// ArenaSyncListFromGo fully mirrors a Go-side list mutation into its compact
// PyListObject stub: ob_size is set to the current Go length and ob_item is
// rebuilt from the current Go elements. This is the general invariant C/Cython
// inline reads (PyList_GET_SIZE / PyList_GET_ITEM) rely on after any mutation
// performed through the Python-level list API (del lst[i:j], pop, remove,
// insert, ...) rather than through PyList_* C-API entry points. No-op when the
// value has no compact stub.
func ArenaSyncListFromGo(v Value) {
	arenaSyncListFromGo(v, Value{}, false)
}

// ArenaSyncListFromGoRetain mirrors a Go-side list mutation (such as list.pop)
// into the compact PyListObject stub while skipping the decref of retain's stub
// (matching CPython's list_pop, which transfers the popped reference to the
// caller instead of destroying it before returning).
func ArenaSyncListFromGoRetain(v Value, retain Value) {
	arenaSyncListFromGo(v, retain, true)
}

func arenaSyncListFromGo(v Value, retain Value, hasRetain bool) {
	a := defaultArena
	if a == nil || !v.IsList() {
		return
	}
	items := snapshotListItems(v)
	tempStubs := make([]uintptr, len(items))
	tempCounts := make(map[Value]int, len(items))
	for i, it := range items {
		s := a.toStubRaw(it)
		tempStubs[i] = ptrAddr(s)
		if !isImmortalValue(it) && !it.IsType() {
			tempCounts[it]++
		}
	}
	a.mu.Lock()
	stub, ok := a.reverseStub(v)
	if !ok || a.customStubs[uintptr(stub)].kind != customKindList {
		a.mu.Unlock()
		for i, it := range items {
			if tempStubs[i] != 0 {
				a.releaseStubRefs(it, addrPtr(tempStubs[i]), 1)
			}
		}
		a.drainPendingDealloc()
		return
	}
	oldN := int(*(*int64)(unsafe.Add(stub, pyListSizeOff)))
	allocated := int(*(*int64)(unsafe.Add(stub, pyListAllocatedOff)))
	itemsPtr := *(*unsafe.Pointer)(unsafe.Add(stub, pyListItemsPtrOff))
	if len(items) > allocated {
		newCap := max(allocated*2, len(items))
		itemsPtr = a.allocCustomBytesLocked(newCap * 8)
		storeOffHeapPtr(unsafe.Add(stub, pyListItemsPtrOff), itemsPtr)
		*(*int64)(unsafe.Add(stub, pyListAllocatedOff)) = int64(newCap)
	}
	if itemsPtr != nil {
		for i, s := range tempStubs {
			storeOffHeapPtr(unsafe.Add(itemsPtr, i*8), addrPtr(s))
		}
		for i := len(items); i < oldN; i++ {
			*(*uintptr)(unsafe.Add(itemsPtr, i*8)) = 0
		}
	}
	*(*int64)(unsafe.Add(stub, pyListSizeOff)) = int64(len(items))
	a.listMirrorReady[uintptr(stub)] = struct{}{}
	desired := make(map[Value]int, len(tempCounts))
	maps.Copy(desired, tempCounts)
	if hasRetain && !isImmortalValue(retain) && !retain.IsType() {
		desired[retain]++
	}
	a.reconcileOwnerLocked(v, desired)
	a.mu.Unlock()
	for i, it := range items {
		if tempStubs[i] != 0 {
			a.releaseStubRefs(it, addrPtr(tempStubs[i]), 1)
		}
	}
	for _, it := range items {
		if isOwnerKind(it.Kind()) {
			a.activateOwner(it)
		}
	}
	if hasRetain && !isImmortalValue(retain) && !retain.IsType() {
		a.ownTransfer(v, retain)
	}
	a.drainPendingDealloc()
}

// ArenaTupleSetItemStub updates ob_item[i] in a compact tuple stub, transferring
// the stolen reference itemStub and decref'ing the replaced slot.
func ArenaTupleSetItemStub(p unsafe.Pointer, i int, itemStub unsafe.Pointer) {
	a := GetDefaultArena()
	a.mu.Lock()
	if a.customStubs[uintptr(p)].kind != customKindTuple {
		a.mu.Unlock()
		return
	}
	n := int(*(*int64)(unsafe.Add(p, pyTupleSizeOff)))
	if i < 0 || i >= n {
		a.mu.Unlock()
		return
	}
	storeOffHeapPtr(unsafe.Add(p, pyTupleItemsOff+i*8), itemStub)
	a.mu.Unlock()
}
