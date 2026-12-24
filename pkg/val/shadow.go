package val

import (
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
	TypeBlockSize  = 512
	// CustomPayloadPrefixSize is the off-heap prefix before a C instance's PyObject*.
	// Layout: [handle uint64][magic uint64][PyObject basicsize bytes].
	CustomPayloadPrefixSize = 16
	CustomPayloadMagic      = uint64(0x46595453313233) // "FyTS123"
)

type arenaPage struct {
	data []byte // keep mmap alive
	next int
}

type typePage struct {
	data []byte
	next int
}

// CDeallocHook is invoked when a C instance's off-heap stub is deallocated
// (refcount 0 from C) or when Go GC collects it (AddCleanup). capi sets this
// to bridge to the C tp_dealloc slot. val never imports capi (avoids cycle).
var CDeallocHook func(v Value)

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

// ShadowArena holds handle table + reverse identity maps + freelist.
type ShadowArena struct {
	mu            sync.Mutex
	pages         []arenaPage
	freeStubs     []unsafe.Pointer
	handleTable   []Value
	freeHandles   []uint64
	reverse       map[Value]unsafe.Pointer
	typeMap       map[*PyType]unsafe.Pointer
	typeReverse   map[unsafe.Pointer]*PyType
	typeNames     map[unsafe.Pointer][]byte
	strCache      map[unsafe.Pointer][]byte
	typePages     []typePage
	freeTypeBlk   []unsafe.Pointer
	immortalDone  bool
	immortalStubs map[Value]unsafe.Pointer
	// Custom (tp_basicsize > 16) allocation: side maps keyed by returned PyObject* base.
	customPages     []arenaPage
	customAlloc     map[unsafe.Pointer]int // base -> total size incl. prefix
	customHandles   map[unsafe.Pointer]uint64
	customKind      map[unsafe.Pointer]uint8
	typeDataOffsets map[*PyType]int
	// Deferred stub free list keeps non-custom PyObject* addresses unique
	// during a C-API call (matching CPython pointer-identity semantics).
	deferFreeDepth    int
	deferredFreeStubs []unsafe.Pointer
}

const (
	customKindNone    uint8 = 0
	customKindUnicode uint8 = 1
	customKindTuple   uint8 = 2
	customKindList    uint8 = 3
	customKindFloat   uint8 = 4
	customKindBytes   uint8 = 5
)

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
		reverse:         make(map[Value]unsafe.Pointer),
		typeMap:         make(map[*PyType]unsafe.Pointer),
		typeReverse:     make(map[unsafe.Pointer]*PyType),
		typeNames:       make(map[unsafe.Pointer][]byte),
		strCache:        make(map[unsafe.Pointer][]byte),
		customAlloc:     make(map[unsafe.Pointer]int),
		customHandles:   make(map[unsafe.Pointer]uint64),
		customKind:      make(map[unsafe.Pointer]uint8),
		typeDataOffsets: make(map[*PyType]int),
	}
	return a
}

// allocCustomBytesLocked allocates zeroed off-heap bytes from customPages, aligned to 8.
func (a *ShadowArena) allocCustomBytesLocked(size int) unsafe.Pointer {
	total := max((size+7)&^7, 8)
	if len(a.customPages) == 0 || a.customPages[len(a.customPages)-1].next+total > len(a.customPages[len(a.customPages)-1].data) {
		capSize := 256 * 1024
		if total > capSize {
			capSize = (total + 4095) &^ 4095
		}
		data, _, err := arenaMmap(capSize)
		if err != nil {
			panic("val: shadow custom mmap failed: " + err.Error())
		}
		a.customPages = append(a.customPages, arenaPage{data: data, next: 0})
	}
	pg := &a.customPages[len(a.customPages)-1]
	base := unsafe.Pointer(&pg.data[pg.next])
	pg.next += total
	clear(pg.data[pg.next-total : pg.next])
	return base
}

// allocCustomBytesNoZeroLocked allocates aligned off-heap bytes from customPages
// without clearing the payload. Callers must initialize all bytes they expose.
func (a *ShadowArena) allocCustomBytesNoZeroLocked(size int) unsafe.Pointer {
	total := max((size+7)&^7, 8)
	if len(a.customPages) == 0 || a.customPages[len(a.customPages)-1].next+total > len(a.customPages[len(a.customPages)-1].data) {
		capSize := 256 * 1024
		if total > capSize {
			capSize = (total + 4095) &^ 4095
		}
		data, _, err := arenaMmap(capSize)
		if err != nil {
			panic("val: shadow custom mmap failed: " + err.Error())
		}
		a.customPages = append(a.customPages, arenaPage{data: data, next: 0})
	}
	pg := &a.customPages[len(a.customPages)-1]
	base := unsafe.Pointer(&pg.data[pg.next])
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
	*stubTypePtr(stub) = a.shadowTypeLocked(StrType)
	*(*int64)(unsafe.Add(stub, pyUnicodeLenOff)) = int64(length)
	*(*int64)(unsafe.Add(stub, pyUnicodeHashOff)) = -1
	state := uint32(kind<<pyUnicodeKindShift) | pyUnicodeStateCompact
	if isASCII {
		state |= pyUnicodeStateASCII
	}
	*(*uint32)(unsafe.Add(stub, pyUnicodeStateOff)) = state
	return stub, total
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
	hidx := a.allocHandleLocked(v)
	a.customAlloc[stub] = total
	a.customHandles[stub] = hidx
	a.customKind[stub] = customKindUnicode
	a.reverse[v] = stub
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
	*stubTypePtr(stub) = a.shadowTypeLocked(BytesType)
	*(*int64)(unsafe.Add(stub, pyBytesSizeOff)) = int64(len(data))
	*(*int64)(unsafe.Add(stub, pyBytesHashOff)) = -1
	if len(data) > 0 {
		copy(unsafe.Slice((*byte)(unsafe.Add(stub, pyBytesDataOff)), len(data)), data)
	}
	*(*byte)(unsafe.Add(stub, pyBytesDataOff+len(data))) = 0
	hidx := a.allocHandleLocked(v)
	a.customAlloc[stub] = total
	a.customHandles[stub] = hidx
	a.customKind[stub] = customKindBytes
	a.reverse[v] = stub
	return stub
}

func (a *ShadowArena) allocCompactFloatLocked(v Value) unsafe.Pointer {
	const total = 24
	stub := a.allocCustomBytesLocked(total)
	*stubRefcnt(stub) = 1
	*stubTypePtr(stub) = a.shadowTypeLocked(FloatType)
	*(*float64)(unsafe.Add(stub, 16)) = v.AsFloat64()
	hidx := a.allocHandleLocked(v)
	a.customAlloc[stub] = total
	a.customHandles[stub] = hidx
	a.customKind[stub] = customKindFloat
	a.reverse[v] = stub
	return stub
}

func (a *ShadowArena) borrowStubNoLockCheck(v Value) unsafe.Pointer {
	if v.ptr == nil {
		return nil
	}
	if stub, ok := a.reverse[v]; ok {
		return stub
	}
	if v.IsFloat64() {
		return a.allocCompactFloatLocked(v)
	}
	if v.IsBytes() && v.Type() == BytesType {
		return a.allocCompactBytesLocked(v)
	}
	if v.IsAnyString() {
		return a.allocCompactUnicodeLocked(v)
	}
	if v.IsTuple() {
		return a.allocCompactTupleLocked(v)
	}
	if v.IsList() {
		return a.allocCompactListLocked(v)
	}
	if needsCustomLocked(v) {
		stub := a.allocCustomLocked(v)
		a.reverse[v] = stub
		return stub
	}
	stub := a.allocStubLocked()
	*stubRefcnt(stub) = 1
	*stubTypePtr(stub) = a.shadowTypeLocked(v.Type())
	idx := a.allocHandleLocked(v)
	*stubHandle(stub) = idx
	a.reverse[v] = stub
	return stub
}

func (a *ShadowArena) allocCompactTupleLocked(v Value) unsafe.Pointer {
	items := v.AsTuple().Items
	total := (pyTupleItemsOff + len(items)*8 + 7) &^ 7
	stub := a.allocCustomBytesLocked(total)
	*stubRefcnt(stub) = 1
	*stubTypePtr(stub) = a.shadowTypeLocked(TupleType)
	*(*int64)(unsafe.Add(stub, pyTupleSizeOff)) = int64(len(items))
	*(*int64)(unsafe.Add(stub, pyTupleHashOff)) = -1
	hidx := a.allocHandleLocked(v)
	a.customAlloc[stub] = total
	a.customHandles[stub] = hidx
	a.customKind[stub] = customKindTuple
	a.reverse[v] = stub
	for i, it := range items {
		itStub := a.borrowStubNoLockCheck(it)
		*(*unsafe.Pointer)(unsafe.Add(stub, pyTupleItemsOff+i*8)) = itStub
	}
	return stub
}

func (a *ShadowArena) allocCompactListLocked(v Value) unsafe.Pointer {
	lst := v.AsList()
	n := lst.Len()
	total := 40
	stub := a.allocCustomBytesLocked(total)
	*stubRefcnt(stub) = 1
	*stubTypePtr(stub) = a.shadowTypeLocked(ListType)
	*(*int64)(unsafe.Add(stub, pyListSizeOff)) = int64(n)
	*(*int64)(unsafe.Add(stub, pyListAllocatedOff)) = int64(n)
	if n > 0 {
		itemsBuf := a.allocCustomBytesLocked(n * 8)
		*(*unsafe.Pointer)(unsafe.Add(stub, pyListItemsPtrOff)) = itemsBuf
		for i := range n {
			it, _ := lst.Get(i)
			itStub := a.borrowStubNoLockCheck(it)
			*(*unsafe.Pointer)(unsafe.Add(itemsBuf, i*8)) = itStub
		}
	}
	hidx := a.allocHandleLocked(v)
	a.customAlloc[stub] = total
	a.customHandles[stub] = hidx
	a.customKind[stub] = customKindList
	a.reverse[v] = stub
	return stub
}

func (a *ShadowArena) syncListFromStubLocked(stub unsafe.Pointer, v Value) {
	if !v.IsList() {
		return
	}
	n := int(*(*int64)(unsafe.Add(stub, pyListSizeOff)))
	itemsPtr := *(*unsafe.Pointer)(unsafe.Add(stub, pyListItemsPtrOff))
	if n <= 0 || itemsPtr == nil {
		return
	}
	lst := v.AsList()
	for i := range n {
		elPtr := *(*unsafe.Pointer)(unsafe.Add(itemsPtr, i*8))
		if elPtr == nil {
			continue
		}
		elVal := a.fromStubLocked(elPtr)
		if i < lst.Len() {
			lst.Set(i, elVal)
		} else {
			lst.Append(elVal)
		}
	}
}

func (a *ShadowArena) fromStubLocked(p unsafe.Pointer) Value {
	if p == nil {
		return NoneVal()
	}
	if t, ok := a.typeReverse[p]; ok {
		return TypeVal(t)
	}
	if idx, ok := a.customHandles[p]; ok {
		if idx >= uint64(len(a.handleTable)) {
			return NoneVal()
		}
		v := a.handleTable[idx]
		switch a.customKind[p] {
		case customKindUnicode:
			if v.IsNone() {
				s := readCompactUnicode(p)
				v = NewStringVal(s)
				a.handleTable[idx] = v
				a.reverse[v] = p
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
		}
		return v
	}
	idx := *stubHandle(p)
	if idx >= uint64(len(a.handleTable)) {
		return NoneVal()
	}
	return a.handleTable[idx]
}

func stubRefcnt(p unsafe.Pointer) *int64 {
	return (*int64)(p)
}
func stubTypePtr(p unsafe.Pointer) *unsafe.Pointer {
	return (*unsafe.Pointer)(unsafe.Add(p, StubOffType))
}
func stubHandle(p unsafe.Pointer) *uint64 {
	return (*uint64)(unsafe.Add(p, StubOffHandle))
}
func stubFlags(p unsafe.Pointer) *uint64 {
	return (*uint64)(unsafe.Add(p, StubOffFlags))
}

// allocStubLocked pops or mmaps a new stub. Caller holds mu.
func (a *ShadowArena) allocStubLocked() unsafe.Pointer {
	if len(a.freeStubs) > 0 {
		p := a.freeStubs[len(a.freeStubs)-1]
		a.freeStubs = a.freeStubs[:len(a.freeStubs)-1]
		*stubRefcnt(p) = 1
		*stubTypePtr(p) = nil
		*stubHandle(p) = 0
		*stubFlags(p) = 0
		return p
	}
	if len(a.pages) == 0 || a.pages[len(a.pages)-1].next+StubSize > len(a.pages[len(a.pages)-1].data) {
		data, base, err := arenaMmap(64 * 1024)
		if err != nil {
			panic("val: shadow arena mmap failed: " + err.Error())
		}
		_ = base
		a.pages = append(a.pages, arenaPage{data: data, next: 0})
	}
	pg := &a.pages[len(a.pages)-1]
	p := unsafe.Pointer(&pg.data[pg.next])
	pg.next += StubSize
	*stubRefcnt(p) = 1
	*stubTypePtr(p) = nil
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
	best := tp.Basicsize
	for _, b := range tp.MRO {
		if b != nil && b.Basicsize > best {
			best = b.Basicsize
		}
	}
	if best < 16 {
		best = 16
	}
	return best
}

func (a *ShadowArena) allocCustomLocked(v Value) unsafe.Pointer {
	tp := v.Type()
	basicsize := max(effectiveBasicsize(tp), 16)
	// Align total to 8 for Go/C ABI.
	total := basicsize + CustomPayloadPrefixSize
	if total%8 != 0 {
		total += 8 - (total % 8)
	}
	// Allocate from customPages (append-only; freed blocks leak as holes — acceptable for MVP,
	// sizes are small and process lifetime is bounded; alternatively reuse via free list).
	if len(a.customPages) == 0 || a.customPages[len(a.customPages)-1].next+total > len(a.customPages[len(a.customPages)-1].data) {
		data, _, err := arenaMmap(256 * 1024)
		if err != nil {
			panic("val: shadow custom mmap failed: " + err.Error())
		}
		a.customPages = append(a.customPages, arenaPage{data: data, next: 0})
	}
	pg := &a.customPages[len(a.customPages)-1]
	base := unsafe.Pointer(&pg.data[pg.next])
	pg.next += total
	// Zero the whole block incl. payload (C expects zeroed tp_alloc memory).
	for i := range total {
		*(*byte)(unsafe.Add(base, i)) = 0
	}
	stub := unsafe.Add(base, CustomPayloadPrefixSize)
	*stubRefcnt(stub) = 1
	*stubTypePtr(stub) = a.shadowTypeLocked(v.Type())
	idx := a.allocHandleLocked(v)
	*(*uint64)(base) = idx
	*(*uint64)(unsafe.Add(base, 8)) = CustomPayloadMagic
	// Keep size + handle in side maps for FromStub/Dealloc (C may overwrite bytes 16..).
	a.customAlloc[stub] = total
	a.customHandles[stub] = idx
	if v.ptr != nil && v.ptr.Kind == KindNative {
		// Remember arena base on the Go object for tp_dealloc access.
		v.AsCInstance().ArenaPtr = stub
	}
	return stub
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

// ensureImmortalsLocked creates immortal singletons. Caller holds mu.
func (a *ShadowArena) ensureImmortalsLocked() {
	if a.immortalDone {
		return
	}
	a.immortalDone = true
	a.immortalStubs = make(map[Value]unsafe.Pointer)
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
		*stubHandle(stub) = idx
		// type pointer set below after type map ready
		a.reverse[v] = stub
		a.immortalStubs[v] = stub
	}
}

func (a *ShadowArena) shadowTypeLocked(t *PyType) unsafe.Pointer {
	if t == nil {
		return nil
	}
	if p, ok := a.typeMap[t]; ok {
		return p
	}
	// allocate block
	var blk unsafe.Pointer
	if len(a.freeTypeBlk) > 0 {
		blk = a.freeTypeBlk[len(a.freeTypeBlk)-1]
		a.freeTypeBlk = a.freeTypeBlk[:len(a.freeTypeBlk)-1]
	} else {
		if len(a.typePages) == 0 || a.typePages[len(a.typePages)-1].next+TypeBlockSize > len(a.typePages[len(a.typePages)-1].data) {
			data, _, err := arenaMmap(64 * 1024)
			if err != nil {
				panic("val: shadow type mmap failed: " + err.Error())
			}
			a.typePages = append(a.typePages, typePage{data: data, next: 0})
		}
		pg := &a.typePages[len(a.typePages)-1]
		blk = unsafe.Pointer(&pg.data[pg.next])
		pg.next += TypeBlockSize
		clear(pg.data[pg.next-TypeBlockSize : pg.next])
	}
	// refcnt immortal
	*(*int64)(blk) = ImmortalRefcnt
	// ob_type: for TypeType itself, point to self; otherwise to TypeType's type
	// TypeType may not be in map yet; handle recursion guard.
	switch {
	case t == TypeType:
		*(*unsafe.Pointer)(unsafe.Add(blk, 8)) = blk
	case TypeType != nil && TypeType != t:
		if mt, ok := a.typeMap[TypeType]; ok {
			*(*unsafe.Pointer)(unsafe.Add(blk, 8)) = mt
		} else if TypeType != nil {
			// temporarily register current t to avoid cycle, then create TypeType
			a.typeMap[t] = blk
			a.typeReverse[blk] = t
			_ = a.shadowTypeLocked(TypeType)
		}
	default:
		*(*unsafe.Pointer)(unsafe.Add(blk, 8)) = blk
	}
	// tp_name at offset 24 (after PyVarObject: refcnt8+type8+size8).
	// Allocate NUL-terminated name bytes in mmap memory so no unpinned Go
	// pointer is stored in non-Go arena memory (GOEXPERIMENT=cgocheck2).
	nameLen := len(t.Name) + 1
	if len(a.customPages) == 0 || a.customPages[len(a.customPages)-1].next+nameLen > len(a.customPages[len(a.customPages)-1].data) {
		data, _, err := arenaMmap(256 * 1024)
		if err != nil {
			panic("val: shadow type name mmap failed: " + err.Error())
		}
		a.customPages = append(a.customPages, arenaPage{data: data, next: 0})
	}
	npg := &a.customPages[len(a.customPages)-1]
	nptr := unsafe.Pointer(&npg.data[npg.next])
	copy(npg.data[npg.next:npg.next+len(t.Name)], t.Name)
	npg.data[npg.next+len(t.Name)] = 0
	npg.next += (nameLen + 7) &^ 7
	*(*unsafe.Pointer)(unsafe.Add(blk, 24)) = nptr
	// tp_basicsize at 32: plausible size per kind
	bs := int64(32)
	switch t.Name {
	case "str", "bytes", "bytearray":
		bs = 64
	case "int", "float", "complex":
		bs = 32
	case "list", "dict", "tuple", "set":
		bs = 64
	case "module":
		bs = 64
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
	*(*int64)(unsafe.Add(blk, 40)) = 0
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
	a.typeMap[t] = blk
	a.typeReverse[blk] = t
	return blk
}

// ToStub returns PyObject* for v with new reference (refcnt inc).
func (a *ShadowArena) ToStub(v Value) unsafe.Pointer {
	if v.ptr == nil {
		return nil
	}
	a.mu.Lock()
	a.ensureImmortalsLocked()
	if stub, ok := a.reverse[v]; ok {
		rc := *stubRefcnt(stub)
		if rc < ImmortalRefcnt {
			*stubRefcnt(stub) = rc + 1
		}
		a.mu.Unlock()
		return stub
	}
	if v.IsType() {
		blk := a.shadowTypeLocked(v.AsType())
		a.mu.Unlock()
		return blk
	}
	if v.IsFloat64() {
		stub := a.allocCompactFloatLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsBytes() && v.Type() == BytesType {
		stub := a.allocCompactBytesLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsAnyString() {
		stub := a.allocCompactUnicodeLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsTuple() {
		stub := a.allocCompactTupleLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsList() {
		stub := a.allocCompactListLocked(v)
		a.mu.Unlock()
		return stub
	}
	if needsCustomLocked(v) {
		stub := a.allocCustomLocked(v)
		a.reverse[v] = stub
		a.mu.Unlock()
		return stub
	}
	stub := a.allocStubLocked()
	*stubRefcnt(stub) = 1
	*stubTypePtr(stub) = a.shadowTypeLocked(v.Type())
	idx := a.allocHandleLocked(v)
	*stubHandle(stub) = idx
	a.reverse[v] = stub
	a.mu.Unlock()
	return stub
}

// BorrowStub returns PyObject* without inc ref (borrowed).
func (a *ShadowArena) BorrowStub(v Value) unsafe.Pointer {
	if v.ptr == nil {
		return nil
	}
	a.mu.Lock()
	a.ensureImmortalsLocked()
	if stub, ok := a.reverse[v]; ok {
		a.mu.Unlock()
		return stub
	}
	if v.IsType() {
		blk := a.shadowTypeLocked(v.AsType())
		a.mu.Unlock()
		return blk
	}
	if v.IsFloat64() {
		stub := a.allocCompactFloatLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsBytes() && v.Type() == BytesType {
		stub := a.allocCompactBytesLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsAnyString() {
		stub := a.allocCompactUnicodeLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsTuple() {
		stub := a.allocCompactTupleLocked(v)
		a.mu.Unlock()
		return stub
	}
	if v.IsList() {
		stub := a.allocCompactListLocked(v)
		a.mu.Unlock()
		return stub
	}
	if needsCustomLocked(v) {
		stub := a.allocCustomLocked(v)
		a.reverse[v] = stub
		a.mu.Unlock()
		return stub
	}
	stub := a.allocStubLocked()
	*stubRefcnt(stub) = 1
	*stubTypePtr(stub) = a.shadowTypeLocked(v.Type())
	idx := a.allocHandleLocked(v)
	*stubHandle(stub) = idx
	a.reverse[v] = stub
	a.mu.Unlock()
	return stub
}

// FromStub returns Value for PyObject*.
func (a *ShadowArena) FromStub(p unsafe.Pointer) Value {
	if p == nil {
		return NoneVal()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.fromStubLocked(p)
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
	if a.deferFreeDepth > 0 || len(a.deferredFreeStubs) == 0 {
		a.mu.Unlock()
		return
	}
	pending := a.deferredFreeStubs
	a.deferredFreeStubs = a.deferredFreeStubs[:0]
	for _, p := range pending {
		flags := *stubFlags(p) &^ stubFlagDeferredFree
		*stubFlags(p) = flags
		if *stubRefcnt(p) != 0 {
			continue
		}
		idx := *stubHandle(p)
		var v Value
		if idx < uint64(len(a.handleTable)) {
			v = a.handleTable[idx]
			a.handleTable[idx] = NoneVal()
			a.freeHandles = append(a.freeHandles, idx)
		}
		if v.ptr != nil || v.num != 0 {
			delete(a.reverse, v)
		}
		delete(a.strCache, p)
		*stubRefcnt(p) = 0
		*stubTypePtr(p) = nil
		*stubHandle(p) = 0
		*stubFlags(p) = 0
		a.freeStubs = append(a.freeStubs, p)
	}
	a.mu.Unlock()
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
	isCustom := false
	if h, ok := a.customHandles[p]; ok {
		idx = h
		isCustom = true
	} else {
		idx = *stubHandle(p)
	}
	if !isCustom && a.deferFreeDepth > 0 {
		if (*stubFlags(p) & stubFlagDeferredFree) == 0 {
			*stubFlags(p) |= stubFlagDeferredFree
			a.deferredFreeStubs = append(a.deferredFreeStubs, p)
		}
		a.mu.Unlock()
		return
	}
	var v Value
	if idx < uint64(len(a.handleTable)) {
		v = a.handleTable[idx]
		a.handleTable[idx] = NoneVal()
		a.freeHandles = append(a.freeHandles, idx)
	}
	if isCustom {
		kind := a.customKind[p]
		delete(a.customHandles, p)
		delete(a.customAlloc, p)
		delete(a.customKind, p)
		delete(a.reverse, v)
		if buf, ok := a.strCache[p]; ok {
			_ = buf
			delete(a.strCache, p)
		}
		if kind == customKindList {
			*(*unsafe.Pointer)(unsafe.Add(p, pyListItemsPtrOff)) = nil
			*(*int64)(unsafe.Add(p, pyListSizeOff)) = 0
			*(*int64)(unsafe.Add(p, pyListAllocatedOff)) = 0
		}
		// Mark payload zeroed; block is leaked (append-only arena) to avoid use-after-free
		// with C code retaining the pointer during tp_dealloc. Call tp_dealloc hook, then release.
		if v.ptr != nil && v.ptr.Kind == KindNative {
			ci := v.AsCInstance()
			if ci != nil && !ci.DeallocCalled {
				ci.DeallocCalled = true
			}
		}
		hook := CDeallocHook
		a.mu.Unlock()
		if kind == customKindNone && hook != nil && v.ptr != nil {
			hook(v)
		}
		return
	}
	// Non-custom path: lock still held from top (no re-acquire). Release at end.
	// delete reverse entry (find by value)
	if v.ptr != nil || v.num != 0 {
		delete(a.reverse, v)
	}
	// delete string cache
	if buf, ok := a.strCache[p]; ok {
		_ = buf
		delete(a.strCache, p)
	}
	// zero stub for reuse
	*stubRefcnt(p) = 0
	*stubTypePtr(p) = nil
	*stubHandle(p) = 0
	*stubFlags(p) = 0
	a.freeStubs = append(a.freeStubs, p)
	// decref children to avoid leaks (tuple/list/dict/set)
	if v.ptr != nil && v.Kind() == KindTuple {
		for _, it := range v.AsTuple().Items {
			if it.ptr != nil {
				if stub, ok := a.reverse[it]; ok {
					rc := *stubRefcnt(stub)
					if rc < ImmortalRefcnt {
						if rc-1 == 0 {
							// recursive dealloc (unlock would deadlock if calling DeallocStub directly;
							// inline free here)
							*stubRefcnt(stub) = 0
							idx2 := *stubHandle(stub)
							if idx2 < uint64(len(a.handleTable)) {
								a.handleTable[idx2] = NoneVal()
								a.freeHandles = append(a.freeHandles, idx2)
							}
							delete(a.reverse, it)
							delete(a.strCache, stub)
							*stubTypePtr(stub) = nil
							*stubHandle(stub) = 0
							*stubFlags(stub) = 0
							a.freeStubs = append(a.freeStubs, stub)
						} else {
							*stubRefcnt(stub) = rc - 1
						}
					}
				}
			}
		}
	}
	a.mu.Unlock()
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
	return a.typeReverse[p]
}

// StubUTF8 returns cached NUL-terminated pointer for string/bytes Value behind stub.
// Allocates on first use, keeps Go slice alive in strCache.
func (a *ShadowArena) StubUTF8(p unsafe.Pointer) unsafe.Pointer {
	if p == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if b, ok := a.strCache[p]; ok {
		if len(b) == 0 {
			return nil
		}
		return unsafe.Pointer(&b[0])
	}
	var v Value
	if idx, ok := a.customHandles[p]; ok {
		if idx >= uint64(len(a.handleTable)) {
			return nil
		}
		if a.customKind[p] == customKindBytes {
			return unsafe.Add(p, pyBytesDataOff)
		}
		v = a.handleTable[idx]
		if a.customKind[p] == customKindUnicode && v.IsNone() {
			s := readCompactUnicode(p)
			v = NewStringVal(s)
			a.handleTable[idx] = v
			a.reverse[v] = p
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
		ba := v.AsByteArray()
		// lock to copy
		ba.mu.RLock()
		b = append([]byte{}, ba.Data...)
		ba.mu.RUnlock()
		b = append(b, 0)
	default:
		return nil
	}
	if len(b) == 0 {
		b = []byte{0}
	}
	a.strCache[p] = b
	// Keep flags_data as size for debugging (not pointer bits).
	*stubFlags(p) = uint64(len(b))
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
func ArenaTypeFromShadow(p unsafe.Pointer) *PyType {
	return GetDefaultArena().TypeFromShadow(p)
}
func ArenaStubUTF8(p unsafe.Pointer) unsafe.Pointer {
	return GetDefaultArena().StubUTF8(p)
}

// AliasShadowType registers an external type block (shim data symbol) as the shadow for t.
func AliasShadowType(a *ShadowArena, t *PyType, blk unsafe.Pointer) {
	if a == nil || t == nil || blk == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.typeMap[t] = blk
	a.typeReverse[blk] = t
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
	*stubRefcnt(blk) = ImmortalRefcnt
	*stubTypePtr(blk) = a.shadowTypeLocked(v.Type())
	idx := a.allocHandleLocked(v)
	*stubHandle(blk) = idx
	*stubFlags(blk) = 0
	a.reverse[v] = blk
	if v.IsNone() || v.IsBool() || v.IsNotImplemented() || v.IsEllipsis() {
		a.immortalStubs[v] = blk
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
	if stub, ok := a.reverse[v]; ok {
		rc := *stubRefcnt(stub)
		if rc < ImmortalRefcnt && rc <= 1 {
			if h, isCustom := a.customHandles[stub]; isCustom {
				delete(a.customHandles, stub)
				delete(a.customAlloc, stub)
				delete(a.customKind, stub)
				if h < uint64(len(a.handleTable)) {
					a.handleTable[h] = NoneVal()
					a.freeHandles = append(a.freeHandles, h)
				}
				*stubRefcnt(stub) = 0
				delete(a.reverse, v)
				return
			}
			if idx := *stubHandle(stub); idx < uint64(len(a.handleTable)) {
				a.handleTable[idx] = NoneVal()
				a.freeHandles = append(a.freeHandles, idx)
			}
			*stubRefcnt(stub) = 0
			delete(a.reverse, v)
			a.freeStubs = append(a.freeStubs, stub)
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
	a.customAlloc[stub] = total
	a.customHandles[stub] = hidx
	a.customKind[stub] = customKindUnicode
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
	defer a.mu.Unlock()
	if idx, ok := a.customHandles[p]; ok && a.customKind[p] == customKindList && idx < uint64(len(a.handleTable)) {
		a.syncListFromStubLocked(p, a.handleTable[idx])
	}
}

// SetListStubItem mirrors a PyList_SetItem write into the custom PyListObject.ob_item slot.
func (a *ShadowArena) SetListStubItem(p unsafe.Pointer, i int, itemStub unsafe.Pointer) {
	if p == nil || i < 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.customKind[p] != customKindList {
		return
	}
	n := int(*(*int64)(unsafe.Add(p, pyListSizeOff)))
	itemsPtr := *(*unsafe.Pointer)(unsafe.Add(p, pyListItemsPtrOff))
	if itemsPtr == nil || i >= n {
		return
	}
	*(*unsafe.Pointer)(unsafe.Add(itemsPtr, i*8)) = itemStub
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
	for _, p := range a.deferredFreeStubs {
		if *stubRefcnt(p) == 0 {
			deferredDead++
		}
	}
	return len(a.handleTable) - len(a.freeHandles) - deferredDead, len(a.customHandles), len(a.reverse) - deferredDead
}

// Package-level helpers for CPython-layout unicode buffers and PEP 697 type data.
func ArenaAllocUnicodeBuffer(length int, maxchar uint32) unsafe.Pointer {
	return GetDefaultArena().AllocUnicodeBuffer(length, maxchar)
}
func ArenaSetTypeDataOffset(t *PyType, off int) { GetDefaultArena().SetTypeDataOffset(t, off) }
func ArenaTypeDataOffset(t *PyType) int         { return GetDefaultArena().TypeDataOffset(t) }
func ArenaSyncListStub(p unsafe.Pointer)        { GetDefaultArena().SyncListStub(p) }
func ArenaSetListStubItem(p unsafe.Pointer, i int, itemStub unsafe.Pointer) {
	GetDefaultArena().SetListStubItem(p, i, itemStub)
}
