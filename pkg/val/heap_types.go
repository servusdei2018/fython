package val

import (
	"errors"
	"math"
	"math/big"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"unicode/utf8"
	"unsafe"
	"weak"
)

// PyBigInt wraps an arbitrary-precision math/big.Int on the heap.
// Header MUST be at offset 0.
type PyBigInt struct {
	Header ObjectHeader
	Val    big.Int
}

// PyString wraps a heap-allocated string (> 7 bytes).
// Header MUST be at offset 0.
type PyString struct {
	Header ObjectHeader
	Data   string
	// RuneCache holds a lazily computed []rune view of Data. It is immutable
	// once published, so concurrent readers may use it without locking.
	RuneCache atomic.Pointer[[]rune]
	Buf       []byte
	// BufClaimed records that the spare capacity of Buf has been handed over
	// to a derived string. It is manipulated with sync/atomic only, so that
	// two VMs concatenating the very same string can never both mutate the
	// shared backing bytes.
	BufClaimed uint32
	// asciiState caches pure-ASCII classification (0=unknown, 1=ASCII, 2=non-ASCII)
	// in the 4-byte tail padding after BufClaimed (0 extra struct bytes).
	asciiState atomic.Uint32
}

// PyList represents a dynamic array of Value on the heap.
// Header MUST be at offset 0.
type PyList struct {
	Header ObjectHeader
	Items  []Value
	Attrs  *PyDict
	mu     sync.RWMutex
}

// DictEntry represents a key-value pair stored in the dense, insertion-ordered PyDict array.
type DictEntry struct {
	Hash   uint32
	Active bool
	Key    Value
	Value  Value
}

const (
	dictIndexEmpty  = 0
	dictIndexDummy  = 1
	dictIndexOffset = 2
)

// SplitDictKeys holds an immutable shared key/hash/index table for PEP 412
// split-table constant-key dicts (2..16 interned-string or primitive keys).
type SplitDictKeys struct {
	Keys         [16]Value
	Hashes       [16]uint32
	Indices      [32]byte
	Count        int
	Mask         uint32
	Promotions   atomic.Uint32
	DisableSplit atomic.Bool
}

// splitDictData links a split-table PyDict to its immutable shared keys and
// compact value array (allocated inline inside splitDictBundle4/8/16).
type splitDictData struct {
	keys *SplitDictKeys
	vals []Value
}

// splitDictBundle4/8/16 fuse a PyDict, its splitDictData header, and its
// compact value array into a single heap allocation with PyDict.Header at
// byte offset 0.
type splitDictBundle4 struct {
	dict PyDict
	data splitDictData
	vals [4]Value
}

type splitDictBundle8 struct {
	dict PyDict
	data splitDictData
	vals [8]Value
}

type splitDictBundle16 struct {
	dict PyDict
	data splitDictData
	vals [16]Value
}

// PyDict represents a Hettinger-style compact open-addressed dictionary with offset-0 ObjectHeader.
// It separates the sparse hash index table (indices, dynamically sized as uint8, uint16, or uint32 per slot)
// from the dense insertion-ordered Entries slice, or points split at a shared-key PEP 412 table.
// Header MUST be at offset 0.
type PyDict struct {
	Header  ObjectHeader
	Entries []DictEntry
	indices []byte
	Attrs   *PyDict
	// Live, when non-nil, turns this dict into a zero-copy view over a
	// Shape-backed instance: every read and write is resolved through
	// Live.Shape and Live.Slots (see NewInstanceDictProxy).
	Live *PyInstance
	// owner is set when this dict is the namespace of a type. Every mutation
	// then invalidates the owner version tag (and its subclasses), so lookup
	// caches never need to trust call sites to invalidate explicitly.
	owner      *PyType
	split      *splitDictData
	VersionTag uint64
	used       int32
	filled     int32
	mu         sync.RWMutex
	mask       uint32
	// flags packs the sparse-index width in bits 8-9 (0: uint8 slots,
	// 1: uint16 slots, 2: uint32 slots) together with the shared marker in
	// bit 0, so a single atomic load serves both while PyDict keeps its
	// 144-byte size. Several VMs can reach a shared dictionary, such as the
	// builtins of an engine, and such a dictionary always takes its lock
	// even when the runtime believes it is single-threaded. A weakref
	// callback can mark a dictionary shared from another thread while the
	// owning VM resizes it, so every access here uses sync/atomic.
	flags atomic.Uint32
}

const (
	dictFlagShared = uint32(1) << 0
	dictShiftBits  = 8
	dictShiftMask  = uint32(3) << dictShiftBits
)

// IsShared reports whether the dictionary is reachable from several VMs.
func (d *PyDict) IsShared() bool { return d.flags.Load()&dictFlagShared != 0 }

// MarkShared records that the dictionary is reachable from several VMs.
func (d *PyDict) MarkShared() { d.flags.Or(dictFlagShared) }

// slotShift reports the sparse-index width: 0 uint8, 1 uint16, 2 uint32.
func (d *PyDict) slotShift() uint8 { return uint8(d.flags.Load()>>dictShiftBits) & 3 }

// clearSlotShift resets the sparse-index width, preserving the shared marker
// against a concurrent MarkShared.
func (d *PyDict) clearSlotShift() { d.flags.And(^dictShiftMask) }

// setSlotShift records a non-zero sparse-index width, preserving the shared
// marker against a concurrent MarkShared.
func (d *PyDict) setSlotShift(v uint8) {
	for {
		old := d.flags.Load()
		next := (old &^ dictShiftMask) | uint32(v)<<dictShiftBits
		if next == old || d.flags.CompareAndSwap(old, next) {
			return
		}
	}
}

// PyCell wraps a shared mutable Value on the heap for closures and nonlocal variables.
// Header MUST be at offset 0.
type PyCell struct {
	Header ObjectHeader
	Value  Value
	mu     sync.RWMutex
}

// PyChan represents a Go channel wrapped as a first-class Python Value.
// Header MUST be at offset 0.
type PyChan struct {
	Header ObjectHeader
	Ch     chan Value
	closed atomic.Uint32
}

// PyModule represents a Python module or package object.
// Header MUST be at offset 0.
type PyModule struct {
	Header  ObjectHeader
	Name    string
	File    string
	Dict    *PyDict
	Package string
	// LiveGetAttr marks a module view whose backing module may gain
	// attributes after the view was created. Missing attributes consult the
	// module's __getattr__ before module-type descriptors so late additions
	// such as __str__ are not shadowed by ModuleType slots.
	LiveGetAttr bool
}

// PyBytes represents an immutable sequence of bytes on the heap.
// Header MUST be at offset 0.
type PyBytes struct {
	Header ObjectHeader
	Data   []byte
	// RuneCache holds a lazily computed []rune view of Data.
	RuneCache atomic.Pointer[[]rune]
}

// PyByteArray represents a mutable sequence of bytes on the heap.
// Header MUST be at offset 0.
type PyByteArray struct {
	Header ObjectHeader
	Data   []byte
	mu     sync.RWMutex
	// Foreign marks a bytearray whose Data aliases storage outside the Go
	// heap, for example a bytearray owned by the CVM. Such a bytearray is
	// exported without pinning and its lifetime is tied to Release.
	Foreign bool
	// ForeignPtr/ForeignLen hold off-heap storage without placing a Go
	// pointer to non-Go memory in the Go heap. Bytes reconstructs a slice
	// only for the duration of a call.
	ForeignPtr uintptr
	ForeignLen int
	// Release drops the reference that keeps the owner of a foreign bytearray
	// alive. It must be safe to run more than once.
	Release func()
}

// The access modes of the mmap module.
const (
	ACCESS_READ    = 1
	ACCESS_WRITE   = 2
	ACCESS_COPY    = 3
	ACCESS_DEFAULT = 0
)

// The mapping flags of the mmap module.
const (
	MAP_SHARED  = 1
	MAP_PRIVATE = 2
)

// The protection flags of the mmap module.
const (
	PROT_READ  = 1
	PROT_WRITE = 2
	PROT_EXEC  = 4
)

// PyMemoryView represents a zero-copy buffer view on the heap (PEP 3118).
// Header MUST be at offset 0.
type PyMemoryView struct {
	Header   ObjectHeader
	Obj      Value
	Buf      []byte
	ReadOnly bool
	ItemSize int
	released bool
	// PEP 3118 typed / multi-dimensional view metadata.
	Format string
	NDim   int
	// Dim0 and Stride0 hold the extent and the stride of the first dimension
	// inline. The common 1-D case therefore needs no Shape/Strides slices at
	// all, which keeps slicing allocation-free apart from the view itself.
	Dim0    int
	Stride0 int
	// Shape and Strides are only allocated for views with more than one
	// dimension.
	Shape      []int
	Strides    []int
	Suboffsets []int
	// Escaped marks a view that is reachable from somewhere other than the
	// single frame slot that owns it. Such a view is never recycled, because
	// the slot that owns it may be overwritten while the other reference is
	// still live.
	Escaped bool
	// Foreign marks a view whose Buf aliases storage outside the Go heap. The
	// Go runtime refuses to pin a non-Go pointer, so such a view is exported
	// without pinning and its lifetime is tied to Release.
	Foreign bool
	// ForeignPtr/ForeignLen hold off-heap storage without placing a Go
	// pointer to non-Go memory in the Go heap.
	ForeignPtr uintptr
	ForeignLen int
	// Release drops the reference that keeps the owner of a foreign view
	// alive. It runs when the last buffer exported from this view is
	// released, and must be safe to run more than once.
	Release func()
	// OwnerKey identifies the frame slot that owns the view: the frame index
	// shifted left by 16 bits plus the slot index. Zero means that no slot
	// owns the view yet.
	OwnerKey uint32
}

// Dims returns the extent of every dimension of the view.
func (mv *PyMemoryView) Dims() []int {
	if mv == nil {
		return nil
	}
	if len(mv.Shape) > 0 {
		return mv.Shape
	}
	if mv.NDim <= 1 {
		if mv.NDim == 0 {
			return nil
		}
		return []int{mv.Dim0}
	}
	return nil
}

// Dim returns the extent of the i-th dimension of the view.
func (mv *PyMemoryView) Dim(i int) int {
	if mv == nil || i < 0 {
		return 0
	}
	if len(mv.Shape) > 0 {
		if i < len(mv.Shape) {
			return mv.Shape[i]
		}
		return 0
	}
	if i == 0 {
		return mv.Dim0
	}
	return 0
}

// Stride returns the stride of the i-th dimension of the view, in bytes.
func (mv *PyMemoryView) Stride(i int) int {
	if mv == nil || i < 0 {
		return 0
	}
	if len(mv.Strides) > 0 {
		if i < len(mv.Strides) {
			return mv.Strides[i]
		}
		return 0
	}
	if i == 0 {
		return mv.Stride0
	}
	return 0
}

// SetShape installs the shape and strides of a view, keeping the inline
// Dim0/Stride0 fields in sync for the 1-D case.
func (mv *PyMemoryView) SetShape(shape []int, strides []int) {
	if mv.NDim <= 1 {
		// 1-D views keep their extent and stride inline, so no Shape or
		// Strides slice has to be allocated for them.
		mv.Shape = nil
		mv.Strides = nil
		itemSize := mv.ItemSize
		if itemSize <= 0 {
			itemSize = 1
		}
		mv.Dim0 = 0
		if len(shape) > 0 {
			mv.Dim0 = shape[0]
		} else if mv.NDim == 1 {
			mv.Dim0 = len(mv.Bytes()) / itemSize
		}
		mv.Stride0 = itemSize
		if len(strides) > 0 {
			mv.Stride0 = strides[0]
		}
		return
	}
	mv.Shape = shape
	mv.Strides = strides
	mv.Dim0 = 0
	mv.Stride0 = 0
	if len(shape) > 0 {
		mv.Dim0 = shape[0]
	}
	if len(strides) > 0 {
		mv.Stride0 = strides[0]
	}
}

// PyCInstance represents an instance of a C extension type (PyType_FromSpec / static PyTypeObject).
// Header MUST be at offset 0. The C payload lives off-heap in ShadowArena; this Go struct
// holds only the bookkeeping (dict for Python subclass attrs, dealloc tracking).
type PyCInstance struct {
	Header        ObjectHeader
	Dict          *PyDict // lazily created for Python subclass __dict__
	DeallocCalled bool
	ArenaPtr      uintptr // off-heap PyObject* (base, prefix-adjusted view)
}

// PySlice represents a Python slice(start, stop, step) object.
// Header MUST be at offset 0.
type PySlice struct {
	Header ObjectHeader
	Start  Value
	Stop   Value
	Step   Value
}

// Compile-time assertion that PyModule.Header is at byte offset 0.
var _ [0 - unsafe.Offsetof(PyModule{}.Header)]byte

// nextModuleDictVer assigns each newly created PyModule a unique upper-32-bit
// epoch in its Dict.VersionTag so ICKindModuleAttr guards cannot ABA-alias on
// short-lived types.ModuleType objects.
var nextModuleDictVer uint64

// NewModuleVal wraps a newly created PyModule as a Value of KindModule.
func NewModuleVal(name, file string) Value {
	dict := NewDictVal(16).AsDict()
	dict.VersionTag = atomic.AddUint64(&nextModuleDictVer, 1<<32)
	mod := &PyModule{
		Header: ObjectHeader{
			Kind: KindModule,
			Type: ModuleType,
		},
		Name: name,
		File: file,
		Dict: dict,
	}
	mod.Dict.Set(strName, NewStringVal(name))
	if file != "" {
		mod.Dict.Set(strFile, NewStringVal(file))
	} else {
		mod.Dict.Set(strFile, NoneVal())
	}
	mod.Dict.Set(strDoc, NoneVal())
	return ObjectVal(&mod.Header)
}

// IterKind classifies the source collection of a PyIter.
type IterKind uint8

const (
	IterKindInvalid IterKind = iota
	IterKindList
	IterKindTuple
	IterKindDict
	IterKindRange
	IterKindFunc
	IterKindGenerator
	IterKindString
	IterKindBytes
	IterKindByteArray
	IterKindSet
	IterKindRepeat
	IterKindISlice
	IterKindChain
	IterKindChainFromIterable
	IterKindZip
	IterKindEnumerate
	IterKindDictValues
	IterKindDictItems
	IterKindDictRevKeys
	IterKindDictRevValues
	IterKindDictRevItems
)

// PyIter represents a zero-allocation iterator over lists, tuples, dicts, ranges, or itertools streams.
// Header MUST be at offset 0.
type PyIter struct {
	Header  ObjectHeader
	Obj     Value
	Sub     Value
	NextFn  func() (Value, bool)
	Seq     []Value
	Idx     int
	Cur     int64
	NextIdx int64
	Stop    int64
	Step    int64
	Kind    IterKind
}

// GenState classifies the lifecycle state of a PyGenerator.
type GenState uint8

const (
	GenCreated GenState = iota
	GenRunning
	GenSuspended
	GenClosed
)

// PyGenerator represents a frame-detaching Python generator object on the heap.
// Header MUST be at offset 0.
type PyGenerator struct {
	Header        ObjectHeader
	Name          string
	Code          Value
	Globals       *PyDict
	YieldVal      Value
	RetVal        Value
	LastSent      Value
	YieldFrom     Value
	ResumeHook    func(ctx *ExecContext, gen *PyGenerator, val Value) (Value, IterStatus)
	ReleaseHook   func(gen *PyGenerator)
	CloseHook     func(ctx *ExecContext, gen *PyGenerator)
	IsRunningHook func(gen *PyGenerator) bool
	SubGen        *PyGenerator
	LeafGen       *PyGenerator
	Stack         []Value
	Cells         []Value
	YieldTuple    *PyTuple
	CellPtrs      []*PyCell
	SP            int
	Base          int
	IP            int
	MaxSP         int
	ReuseGen      uint32
	LeafReuseGen  uint32
	State         GenState
	PoolClass     uint8
	OwnCells      bool
}

// ClearYieldTuple zeroes inline element references on the generator's reusable
// yield tuple and clears the pointer so GC does not retain yielded values.
func (g *PyGenerator) ClearYieldTuple() {
	if g != nil && g.YieldTuple != nil {
		g.YieldTuple.ClearInline()
		g.YieldTuple = nil
	}
}

// CoroutineState classifies the lifecycle state of a PyCoroutine.
type CoroutineState uint8

const (
	CoroCreated CoroutineState = iota
	CoroRunning
	CoroSuspended
	CoroClosed
)

// PyCoroutine represents a frame-detaching Python coroutine object on the heap.
// Header MUST be at offset 0.
type PyCoroutine struct {
	Header      ObjectHeader
	Name        string
	Code        Value
	Globals     *PyDict
	YieldVal    Value
	RetVal      Value
	LastSent    Value
	ResumeHook  func(ctx *ExecContext, coro *PyCoroutine, val Value) (Value, IterStatus)
	ReleaseHook func(coro *PyCoroutine)
	Stack       []Value
	Cells       []Value
	CellPtrs    []*PyCell
	SP          int
	Base        int
	IP          int
	MaxSP       int
	State       CoroutineState
	PoolClass   uint8
	OwnCells    bool
}

// AsyncGenState classifies the lifecycle state of a PyAsyncGenerator.
type AsyncGenState uint8

const (
	AsyncGenCreated AsyncGenState = iota
	AsyncGenRunning
	AsyncGenSuspended
	AsyncGenClosed
)

// AsyncGenStepResult classifies the outcome of a single step of PyAsyncGenerator.
type AsyncGenStepResult uint8

const (
	AsyncGenStepYielded AsyncGenStepResult = iota // Suspended at OP_YIELD_VALUE
	AsyncGenStepAwait                             // Suspended at inner OP_AWAIT
	AsyncGenStepDone                              // Returned normally / exhausted
	AsyncGenStepError                             // Unhandled exception raised
)

// AsyncGenAwaitState classifies the lifecycle state of PyAsyncGenASend / PyAsyncGenAThrow.
type AsyncGenAwaitState uint8

const (
	AsyncGenAwaitInit AsyncGenAwaitState = iota
	AsyncGenAwaitIter
	AsyncGenAwaitClosed
)

// PyAsyncGenerator represents a frame-detaching PEP 525 Python async generator on the heap.
// Header MUST be at offset 0. Pointer-bearing fields precede the scalar tail.
type PyAsyncGenerator struct {
	Header           ObjectHeader
	Name             string
	QualName         string
	Code             Value
	Globals          *PyDict
	AgAwait          Value
	YieldVal         Value
	LastSent         Value
	ActiveAwaitable  Value
	StepHook         func(ctx *ExecContext, ag *PyAsyncGenerator, awaitable Value, sent Value, thrown Value, isClose bool) (Value, AsyncGenStepResult)
	ReleaseHook      func(ag *PyAsyncGenerator)
	Stack            []Value
	Cells            []Value
	CellPtrs         []*PyCell
	SP               int
	Base             int
	IP               int
	MaxSP            int
	State            AsyncGenState
	PoolClass        uint8
	Running          bool
	SuspendedOnAwait bool
	OwnCells         bool
}

// PyAsyncGenASend is the native awaitable returned by async_generator.asend() and __anext__().
// Header MUST be at offset 0.
type PyAsyncGenASend struct {
	Header  ObjectHeader
	Ag      *PyAsyncGenerator
	SentVal Value
	State   AsyncGenAwaitState
}

// PyAsyncGenAThrow is the native awaitable returned by async_generator.athrow() and aclose().
// Header MUST be at offset 0.
type PyAsyncGenAThrow struct {
	Header  ObjectHeader
	Ag      *PyAsyncGenerator
	ExcType Value
	ExcVal  Value
	ExcTB   Value
	State   AsyncGenAwaitState
	IsClose bool
}

// FutureState classifies the lifecycle state of a PyFuture.
type FutureState uint8

const (
	FutPending FutureState = iota
	FutFinished
	FutCancelled
)

// PyFuture represents an asynchronous Future computation.
// Header MUST be at offset 0.
type PyFuture struct {
	Header    ObjectHeader
	State     FutureState
	ResultVal Value
	ExcVal    Value
	Callbacks []func(Value)
	mu        sync.Mutex
	doneChan  chan struct{}
	// Attrs is the lazily created __dict__ (Futures and Tasks accept
	// arbitrary attributes, like CPython's _asyncio objects).
	Attrs *PyDict
}

// AsyncAttrs returns the attribute dict of a Future/Task Value, creating it
// when create is true. It returns nil for other kinds or when absent.
func AsyncAttrs(obj Value, create bool) *PyDict {
	var f *PyFuture
	switch obj.Kind() {
	case KindFuture:
		f = obj.AsFuture()
	case KindTask:
		f = &obj.AsTask().Future
	default:
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Attrs == nil && create {
		f.Attrs = NewDictVal(4).AsDict()
	}
	return f.Attrs
}

// PyTask represents an asyncio Task scheduling a Coroutine on an EventLoop.
// Header MUST be at offset 0.
type PyTask struct {
	Header   ObjectHeader
	Future   PyFuture
	Coro     *PyCoroutine
	Loop     any
	NextSent Value
	// Context is the task's isolated context, a shallow copy taken at spawn.
	Context *PyContext
	// Awaitable is set when the task drives a non-coroutine awaitable directly.
	Awaitable Value
	// mu guards Waiter, WaitAwaitable, PendingCancel, CancelHook, Name, and cancelCount.
	mu            sync.Mutex
	stepMu        sync.Mutex
	Waiter        *PyFuture
	WaitAwaitable Value
	PendingCancel Value
	CancelHook    func(*PyTask, Value) bool
	Name          string
	cancelCount   int
}

// Compile-time assertions that every heap object places Header at offset 0.
var (
	_ [0 - unsafe.Offsetof(PyBigInt{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyString{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyList{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyDict{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyCell{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyIter{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyGenerator{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyCoroutine{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyAsyncGenerator{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyAsyncGenASend{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyAsyncGenAThrow{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyFuture{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyTask{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyChan{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyBytes{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyByteArray{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyMemoryView{}.Header)]byte
	_ [0 - unsafe.Offsetof(PySlice{}.Header)]byte
)

func init() {
	if unsafe.Sizeof(Value{}) != 16 {
		panic("val: unsafe.Sizeof(Value{}) != 16")
	}
	if unsafe.Offsetof(PyBigInt{}.Header) != 0 ||
		unsafe.Offsetof(PyString{}.Header) != 0 ||
		unsafe.Offsetof(PyList{}.Header) != 0 ||
		unsafe.Offsetof(PyDict{}.Header) != 0 ||
		unsafe.Offsetof(PyCell{}.Header) != 0 ||
		unsafe.Offsetof(PyIter{}.Header) != 0 ||
		unsafe.Offsetof(PyGenerator{}.Header) != 0 ||
		unsafe.Offsetof(PyCoroutine{}.Header) != 0 ||
		unsafe.Offsetof(PyFuture{}.Header) != 0 ||
		unsafe.Offsetof(PyTask{}.Header) != 0 ||
		unsafe.Offsetof(PyChan{}.Header) != 0 ||
		unsafe.Offsetof(PyBytes{}.Header) != 0 ||
		unsafe.Offsetof(PyByteArray{}.Header) != 0 ||
		unsafe.Offsetof(PyMemoryView{}.Header) != 0 ||
		unsafe.Offsetof(PySlice{}.Header) != 0 {
		panic("val: heap object Header must be at offset 0")
	}
}

// NewBigIntVal constructs a heap-allocated KindBigInt Value from a *big.Int.
func NewBigIntVal(bi *big.Int) Value {
	obj := &PyBigInt{
		Header: ObjectHeader{Kind: KindBigInt, Type: BigIntType},
	}
	if bi != nil {
		obj.Val.Set(bi)
	}
	return Value{num: 0, ptr: &obj.Header}
}

// NewBigIntFromInt64 constructs a heap-allocated KindBigInt Value initialized to x.
func NewBigIntFromInt64(x int64) Value {
	obj := &PyBigInt{
		Header: ObjectHeader{Kind: KindBigInt, Type: BigIntType},
	}
	obj.Val.SetInt64(x)
	return Value{num: 0, ptr: &obj.Header}
}

// NewListVal constructs a heap-allocated KindList Value wrapping the provided slice.
func NewListVal(items ...Value) Value {
	obj := &PyList{
		Header: ObjectHeader{Kind: KindList, Type: ListType},
		Items:  items,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// NewListFromOwnedSlice constructs a KindList Value taking ownership of items directly.
func NewListFromOwnedSlice(items []Value) Value {
	obj := &PyList{
		Header: ObjectHeader{Kind: KindList, Type: ListType},
		Items:  items,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// NewListFromSlice constructs a KindList Value by copying items into a single exact-sized slice.
func NewListFromSlice(items []Value) Value {
	var cp []Value
	if len(items) > 0 {
		cp = make([]Value, len(items))
		copy(cp, items)
	}
	obj := &PyList{
		Header: ObjectHeader{Kind: KindList, Type: ListType},
		Items:  cp,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// NewListWithCap constructs an empty KindList Value with preallocated capacity.
// Used for comprehension targets where the first append would otherwise grow
// through 1 -> 2 -> 4 -> 8. The 8-slot floor skips that churn in one shot.
func NewListWithCap(capHint int) Value {
	var items []Value
	if capHint > 0 {
		if capHint < 8 {
			capHint = 8
		}
		items = make([]Value, 0, capHint)
	}
	obj := &PyList{
		Header: ObjectHeader{Kind: KindList, Type: ListType},
		Items:  items,
	}
	return Value{num: 0, ptr: &obj.Header}
}

// PyRange is a heap-allocated range(start, stop, step) for non-unit steps or
// bounds outside int32. Step-1 int32 ranges use unboxed RangeVal instead.
type PyRange struct {
	Header ObjectHeader
	Start  int64
	Stop   int64
	Step   int64
}

// ListLenHint returns the exact length of a known-length iterable without
// materializing it. It covers PyList, PyTuple, PyRange, PyDict, PySet,
// PyString and PyBytes, unwrapping PyIter to its source object. ok is false
// for iterators, generators and unknown shapes where pre-sizing is unsafe.
func ListLenHint(v Value) (int, bool) {
	if v.ptr == nil {
		return 0, false
	}
	if v.ptr == &tagRange {
		n := int(int64(v.RangeStop()) - int64(v.RangeStart()))
		return max(n, 0), true
	}
	if v.IsHeapRange() {
		r := v.AsHeapRange()
		return rangeLen(r.Start, r.Stop, r.Step)
	}
	switch v.ptr.Kind {
	case KindList:
		return len(v.AsList().Items), true
	case KindTuple:
		return len(v.AsTuple().Items), true
	case KindDict:
		return v.AsDict().Len(), true
	case KindDictView:
		return v.AsDictView().Dict.Len(), true
	case KindSet:
		return v.AsSet().Len(), true
	case KindString:
		return len(v.AsStringObj().Data), true
	case KindBytes:
		return len(v.AsBytes().Data), true
	case KindIter:
		it := v.AsIter()
		if it.Kind == IterKindRange {
			if it.Step > 0 && it.Cur < it.Stop {
				n := (it.Stop-it.Cur-1)/it.Step + 1
				if n > 0 && n <= 1<<20 {
					return int(n), true
				}
			} else if it.Step < 0 && it.Cur > it.Stop {
				n := (it.Cur-it.Stop-1)/(-it.Step) + 1
				if n > 0 && n <= 1<<20 {
					return int(n), true
				}
			}
			return 0, false
		}
		return ListLenHint(it.Obj)
	default:
		return 0, false
	}
}

// dict16Backing fuses the 16-slot index table and dense entry array into a
// single heap allocation when the 16-slot table pool is empty.
type dict16Backing struct {
	entries [Dict16EntryCap]DictEntry
	indices [16]byte
}

// dict32Backing fuses the 32-slot index table and dense entry array into a
// single heap allocation for 11-20 key dicts (e.g. ASGI scope dicts).
type dict32Backing struct {
	entries [Dict32EntryCap]DictEntry
	indices [32]byte
}

// smallDictBundle fuses a PyDict with its 5-entry / 8-index small table into
// a single heap allocation for known-nonempty small dicts and pooled dicts.
// dict MUST remain at offset 0 so &b.dict.Header is offset 0.
type smallDictBundle struct {
	dict    PyDict
	entries [5]DictEntry
	indices [8]byte
}

// smallDictBacking fuses the 5-entry / 8-index small table into a single heap
// allocation when a slim empty PyDict or PySet receives its first entry.
type smallDictBacking struct {
	entries [5]DictEntry
	indices [8]byte
}

// dictBundle16 / dictBundle32 fuse a PyDict with its exact-size index table and
// dense entry array into one heap allocation (PyDict.Header at byte offset 0)
// for known 6..10 / 11..20 entry dicts, so constructing a pre-sized dict costs
// a single allocation instead of a PyDict plus a separate backing slab.
type dictBundle16 struct {
	dict    PyDict
	entries [Dict16EntryCap]DictEntry
	indices [16]byte
}

type dictBundle32 struct {
	dict    PyDict
	entries [Dict32EntryCap]DictEntry
	indices [32]byte
}

// NewSplitDict allocates a PEP 412 split-table PyDict referencing immutable
// shared keys and copying only values[:keys.Count] into a single fused heap
// allocation (zero DictEntry key/hash copying and zero indices allocation).
func NewSplitDict(keys *SplitDictKeys, values []Value, flags uint8) *PyDict {
	count := keys.Count
	switch {
	case count <= 4:
		b := &splitDictBundle4{
			dict: PyDict{
				Header:     ObjectHeader{Kind: KindDict, Flags: flags, Type: DictType},
				VersionTag: 1,
				used:       int32(count),
				filled:     int32(count),
			},
		}
		copy(b.vals[:count], values[:count])
		b.data.keys = keys
		b.data.vals = b.vals[:count]
		b.dict.split = &b.data
		ownInitial(DictVal(&b.dict))
		return &b.dict
	case count <= 8:
		b := &splitDictBundle8{
			dict: PyDict{
				Header:     ObjectHeader{Kind: KindDict, Flags: flags, Type: DictType},
				VersionTag: 1,
				used:       int32(count),
				filled:     int32(count),
			},
		}
		copy(b.vals[:count], values[:count])
		b.data.keys = keys
		b.data.vals = b.vals[:count]
		b.dict.split = &b.data
		ownInitial(DictVal(&b.dict))
		return &b.dict
	default:
		b := &splitDictBundle16{
			dict: PyDict{
				Header:     ObjectHeader{Kind: KindDict, Flags: flags, Type: DictType},
				VersionTag: 1,
				used:       int32(count),
				filled:     int32(count),
			},
		}
		copy(b.vals[:count], values[:count])
		b.data.keys = keys
		b.data.vals = b.vals[:count]
		b.dict.split = &b.data
		ownInitial(DictVal(&b.dict))
		return &b.dict
	}
}

// NewSplitDictFromEntries allocates a PEP 412 split-table PyDict copying
// values directly from entries (zero intermediate Value slice, zero escape).
// Caller guarantees len(entries) == keys.Count and entries hold unique keys.
func NewSplitDictFromEntries(keys *SplitDictKeys, entries []DictEntry, flags uint8) *PyDict {
	count := keys.Count
	switch {
	case count <= 4:
		b := &splitDictBundle4{
			dict: PyDict{
				Header:     ObjectHeader{Kind: KindDict, Flags: flags, Type: DictType},
				VersionTag: 1,
				used:       int32(count),
				filled:     int32(count),
			},
		}
		for i := range count {
			b.vals[i] = entries[i].Value
		}
		b.data.keys = keys
		b.data.vals = b.vals[:count]
		b.dict.split = &b.data
		ownInitial(DictVal(&b.dict))
		return &b.dict
	case count <= 8:
		b := &splitDictBundle8{
			dict: PyDict{
				Header:     ObjectHeader{Kind: KindDict, Flags: flags, Type: DictType},
				VersionTag: 1,
				used:       int32(count),
				filled:     int32(count),
			},
		}
		for i := range count {
			b.vals[i] = entries[i].Value
		}
		b.data.keys = keys
		b.data.vals = b.vals[:count]
		b.dict.split = &b.data
		ownInitial(DictVal(&b.dict))
		return &b.dict
	default:
		b := &splitDictBundle16{
			dict: PyDict{
				Header:     ObjectHeader{Kind: KindDict, Flags: flags, Type: DictType},
				VersionTag: 1,
				used:       int32(count),
				filled:     int32(count),
			},
		}
		for i := range count {
			b.vals[i] = entries[i].Value
		}
		b.data.keys = keys
		b.data.vals = b.vals[:count]
		b.dict.split = &b.data
		ownInitial(DictVal(&b.dict))
		return &b.dict
	}
}

// IsSplit reports whether d currently uses a PEP 412 shared-key split table.
func (d *PyDict) IsSplit() bool {
	return d.split != nil
}

// SplitKeys returns the immutable shared key table if d is split, or nil.
func (d *PyDict) SplitKeys() *SplitDictKeys {
	if d.split == nil {
		return nil
	}
	return d.split.keys
}

// SplitValues returns the dense value slice if d is split, or nil.
func (d *PyDict) SplitValues() []Value {
	if d.split == nil {
		return nil
	}
	return d.split.vals
}

// EnsureCombined promotes a split-table dict to a standard combined table if
// needed. Safe to call on already-combined dicts (single nil check).
func (d *PyDict) EnsureCombined() {
	if d.split == nil {
		return
	}
	if d.lockDict() {
		defer d.mu.Unlock()
	}
	if d.split != nil {
		d.promoteSplitToCombined()
	}
}

//go:noinline
func (d *PyDict) getSplitLocked(key Value) (Value, bool) {
	if idx := d.splitLookup(key); idx >= 0 {
		return d.split.vals[idx], true
	}
	return NoneVal(), false
}

//go:noinline
func (d *PyDict) getWithSlotSplitLocked(key Value) (Value, int, bool) {
	if idx := d.splitLookup(key); idx >= 0 {
		return d.split.vals[idx], idx, true
	}
	return NoneVal(), -1, false
}

//go:noinline
func (d *PyDict) setSplitLocked(key, value Value) (Value, bool) {
	if idx := d.splitLookup(key); idx >= 0 {
		old := d.split.vals[idx]
		d.split.vals[idx] = value
		d.bumpVersionTag()
		if d.owner != nil {
			d.owner.bumpVersion()
		}
		return old, true
	}
	d.promoteSplitToCombined()
	return Value{}, false
}

func (d *PyDict) splitLookup(key Value) int {
	sk := d.split.keys
	count := sk.Count
	if count <= 5 {
		keys := sk.Keys[:count]
		for i := range keys {
			if keys[i] == key || dictKeyEqual(keys[i], key) {
				return i
			}
		}
		return -1
	}
	h := HashValue(key)
	mask := sk.Mask
	slot := h & mask
	for {
		raw := sk.Indices[slot]
		if raw == dictIndexEmpty {
			return -1
		}
		idx := int(raw) - dictIndexOffset
		if sk.Keys[idx] == key || (sk.Hashes[idx] == h && dictKeyEqual(sk.Keys[idx], key)) {
			return idx
		}
		slot = (slot + 1) & mask
	}
}

// promoteSplitToCombined performs one-way promotion of a split-table dict to a
// standard combined PyDict table (reusing the pre-computed hashes and indices
// without re-hashing). Caller must hold d.mu if concurrent.
//
//go:noinline
func (d *PyDict) promoteSplitToCombined() {
	sp := d.split
	if sp == nil {
		return
	}
	sk := sp.keys
	if sk.Promotions.Add(1) >= 2 {
		sk.DisableSplit.Store(true)
	}
	count := sk.Count
	tableCap := int(sk.Mask) + 1
	d.initTable(max(count, 4))
	// Materialize entries directly; if tableCap matches sk.Mask+1 we can copy
	// pre-computed indices directly without probing.
	if int(d.mask)+1 == tableCap && d.slotShift() == 0 && cap(d.Entries) >= count {
		entries := d.Entries[:count]
		for i := range count {
			entries[i] = DictEntry{
				Hash:   sk.Hashes[i],
				Active: true,
				Key:    sk.Keys[i],
				Value:  sp.vals[i],
			}
		}
		d.Entries = entries
		copy(d.indices[:tableCap], sk.Indices[:tableCap])
		d.used = int32(count)
		d.filled = int32(count)
		d.split = nil
		return
	}
	d.used = 0
	d.filled = 0
	d.split = nil
	for i := range count {
		d.putNewHashedInternal(sk.Keys[i], sp.vals[i], sk.Hashes[i])
	}
}

// NewSmallDictDirect allocates a fresh <=5-entry PyDict with fused small-table
// storage already bound in a single heap allocation.
func NewSmallDictDirect(flags uint8) *PyDict {
	b := &smallDictBundle{
		dict: PyDict{
			Header:     ObjectHeader{Kind: KindDict, Flags: flags, Type: DictType},
			mask:       7,
			VersionTag: 1,
		},
	}
	b.dict.indices = b.indices[:]
	b.dict.Entries = b.entries[:0]
	return &b.dict
}

// newFusedSmallDict allocates an empty combined PyDict for a known 6..20 entry
// count as a single fused allocation (PyDict + index table + dense entries),
// selecting the 16-slot / 10-entry or 32-slot / 20-entry layout. It is an
// out-of-line cold helper so NewDictVal and the small-dict hot paths keep their
// inline budgets.
//
//go:noinline
func newFusedSmallDict(capacity int) Value {
	if capacity <= Dict16EntryCap {
		b := &dictBundle16{
			dict: PyDict{
				Header:     ObjectHeader{Kind: KindDict, Type: DictType},
				mask:       15,
				VersionTag: 1,
			},
		}
		b.dict.indices = b.indices[:]
		b.dict.Entries = b.entries[:0]
		return Value{num: 0, ptr: &b.dict.Header}
	}
	b := &dictBundle32{
		dict: PyDict{
			Header:     ObjectHeader{Kind: KindDict, Type: DictType},
			mask:       31,
			VersionTag: 1,
		},
	}
	b.dict.indices = b.indices[:]
	b.dict.Entries = b.entries[:0]
	return Value{num: 0, ptr: &b.dict.Header}
}

// NewDictVal constructs an empty heap-allocated KindDict Value with initial capacity.
func NewDictVal(capacity int) Value {
	if capacity <= 0 {
		obj := &PyDict{
			Header: ObjectHeader{Kind: KindDict, Type: DictType},
		}
		return Value{num: 0, ptr: &obj.Header}
	}
	if capacity <= 5 {
		d := NewSmallDictDirect(0)
		return Value{num: 0, ptr: &d.Header}
	}
	if capacity <= Dict32EntryCap {
		return newFusedSmallDict(capacity)
	}
	obj := &PyDict{
		Header: ObjectHeader{Kind: KindDict, Type: DictType},
	}
	obj.initTable(capacity)
	return Value{num: 0, ptr: &obj.Header}
}

// NewDictValExact constructs an empty combined PyDict pre-sized for a known
// entry count n in a single allocation for n<=20 (fused small / 16-slot /
// 32-slot bundles), falling back to initTable pre-sizing above 20. Callers that
// already know the exact final count (dict literals, dict(k=v), dict
// comprehensions, **-unpack) use it to avoid a second backing allocation.
//
//go:noinline
func NewDictValExact(n int) Value {
	switch {
	case n <= 0:
		obj := &PyDict{Header: ObjectHeader{Kind: KindDict, Type: DictType}}
		return Value{num: 0, ptr: &obj.Header}
	case n <= 5:
		d := NewSmallDictDirect(0)
		return Value{num: 0, ptr: &d.Header}
	case n <= Dict32EntryCap:
		return newFusedSmallDict(n)
	default:
		return NewDictVal(n)
	}
}

// AsBigInt performs a zero-cost offset-0 downcast from Value to *PyBigInt.
func (v Value) AsBigInt() *PyBigInt {
	return (*PyBigInt)(unsafe.Pointer(v.ptr))
}

// AsStringObj performs a zero-cost offset-0 downcast from Value to *PyString.
func (v Value) AsStringObj() *PyString {
	return (*PyString)(unsafe.Pointer(v.ptr))
}

// AsList performs a zero-cost offset-0 downcast from Value to *PyList.
func (v Value) AsList() *PyList {
	return (*PyList)(unsafe.Pointer(v.ptr))
}

// AsDict performs a zero-cost offset-0 downcast from Value to *PyDict.
func (v Value) AsDict() *PyDict {
	return (*PyDict)(unsafe.Pointer(v.ptr))
}

// NewChanVal constructs a heap-allocated KindChan Value wrapping a native Go chan Value.
func NewChanVal(capacity int) Value {
	if capacity < 0 {
		capacity = 0
	}
	obj := &PyChan{
		Header: ObjectHeader{Kind: KindChan, Type: ChanType},
		Ch:     make(chan Value, capacity),
	}
	return Value{num: 0, ptr: &obj.Header}
}

// AsChan performs a zero-cost offset-0 downcast from Value to *PyChan.
func (v Value) AsChan() *PyChan {
	return (*PyChan)(unsafe.Pointer(v.ptr))
}

// NewBytesVal constructs a heap-allocated KindBytes Value wrapping data.
func NewBytesVal(data []byte) Value {
	obj := &PyBytes{
		Header: ObjectHeader{
			Kind: KindBytes,
			Type: BytesType,
		},
		Data: data,
	}
	return Value{num: 0, ptr: &obj.Header}
}

// NewByteArrayVal constructs a heap-allocated KindByteArray Value wrapping data.
func NewByteArrayVal(data []byte) Value {
	obj := &PyByteArray{
		Header: ObjectHeader{
			Kind: KindByteArray,
			Type: ByteArrayType,
		},
		Data: data,
	}
	return Value{num: 0, ptr: &obj.Header}
}

// NewStridedMemoryViewVal constructs a memoryview over data with an explicit
// element count and stride. A stride other than the item size makes the view
// non-contiguous, which the buffer protocol has to reject.
func NewStridedMemoryViewVal(data []byte, length, stride int, readOnly bool) Value {
	obj := &PyMemoryView{
		Header:   ObjectHeader{Kind: KindMemoryView, Type: MemoryViewType},
		Buf:      data,
		ReadOnly: readOnly,
		ItemSize: 1,
		Format:   "B",
		NDim:     1,
		Dim0:     length,
		Stride0:  stride,
	}
	return Value{num: 0, ptr: &obj.Header}
}

// Bytes returns the live bytearray storage. For an off-heap foreign
// bytearray the slice is reconstructed from ForeignPtr for the duration of
// the call; no Go pointer to non-Go memory is retained in the Go heap.
func (ba *PyByteArray) Bytes() []byte {
	if ba.Foreign && ba.ForeignPtr != 0 {
		return unsafe.Slice((*byte)(addrPtr(ba.ForeignPtr)), ba.ForeignLen)
	}
	return ba.Data
}

// SetBytes replaces the bytearray storage. Resizing an off-heap foreign
// bytearray detaches it from the foreign mapping and moves it to the Go heap.
func (ba *PyByteArray) SetBytes(b []byte) {
	if ba.Foreign && ba.ForeignPtr != 0 {
		ba.Foreign = false
		ba.ForeignPtr = 0
		ba.ForeignLen = 0
	}
	ba.Data = b
}

// Bytes returns the live memoryview storage, reconstructing off-heap foreign
// storage without retaining a Go pointer to non-Go memory.
func (mv *PyMemoryView) Bytes() []byte {
	if mv.Foreign && mv.ForeignPtr != 0 {
		return unsafe.Slice((*byte)(addrPtr(mv.ForeignPtr)), mv.ForeignLen)
	}
	return mv.Buf
}

// SetBytes replaces the memoryview storage. Resizing an off-heap foreign view
// detaches it from the foreign mapping and moves it to the Go heap.
func (mv *PyMemoryView) SetBytes(b []byte) {
	if mv.Foreign && mv.ForeignPtr != 0 {
		mv.Foreign = false
		mv.ForeignPtr = 0
		mv.ForeignLen = 0
	}
	mv.Buf = b
}

// NewOffHeapByteArrayVal constructs a bytearray that aliases off-heap storage
// identified by an integer address. The Go heap stores only the address and
// length, never a Go pointer to the foreign mapping.
func NewOffHeapByteArrayVal(ptr uintptr, length int, release func()) Value {
	obj := &PyByteArray{
		Header: ObjectHeader{
			Kind: KindByteArray,
			Type: ByteArrayType,
		},
		Foreign:    true,
		ForeignPtr: ptr,
		ForeignLen: length,
		Release:    release,
	}
	if release != nil {
		runtime.AddCleanup(obj, func(r func()) { r() }, release)
	}
	return Value{num: 0, ptr: &obj.Header}
}

// NewOffHeapMemoryViewVal constructs a memoryview that aliases off-heap
// storage identified by an integer address.
func NewOffHeapMemoryViewVal(ptr uintptr, length, stride int, readOnly bool, release func()) Value {
	format := "B"
	obj := &PyMemoryView{
		Header:     ObjectHeader{Kind: KindMemoryView, Type: MemoryViewType},
		ReadOnly:   readOnly,
		ItemSize:   1,
		Format:     format,
		NDim:       1,
		Dim0:       length,
		Stride0:    stride,
		Foreign:    true,
		ForeignPtr: ptr,
		ForeignLen: length,
		Release:    release,
	}
	if release != nil {
		runtime.AddCleanup(obj, func(r func()) { r() }, release)
	}
	return Value{num: 0, ptr: &obj.Header}
}

// NewForeignByteArrayVal constructs a bytearray that aliases storage outside
// the Go heap. release drops the reference that keeps the owner of that
// storage alive; it runs when the bytearray becomes unreachable and must be
// safe to run more than once.
func NewForeignByteArrayVal(data []byte, release func()) Value {
	obj := &PyByteArray{
		Header: ObjectHeader{
			Kind: KindByteArray,
			Type: ByteArrayType,
		},
		Data:    data,
		Foreign: true,
		Release: release,
	}
	if release != nil {
		// The owner has to outlive every reference to this bytearray, so the
		// reference is dropped when the bytearray becomes unreachable rather
		// than when a buffer view is released: a holder may keep using the
		// bytes after the view is gone.
		runtime.AddCleanup(obj, func(r func()) { r() }, release)
	}
	return Value{num: 0, ptr: &obj.Header}
}

// NewOwnedMemoryViewVal constructs a zero-copy Go-heap memoryview backed
// directly by data, invoking release once when the view is explicitly released
// or garbage-collected.
func NewOwnedMemoryViewVal(owner Value, data []byte, readOnly bool, release func()) Value {
	obj := &PyMemoryView{
		Header:   ObjectHeader{Kind: KindMemoryView, Type: MemoryViewType},
		Obj:      owner,
		Buf:      data,
		ReadOnly: readOnly,
		ItemSize: 1,
		Format:   "B",
		NDim:     1,
		Dim0:     len(data),
		Stride0:  1,
		Release:  release,
	}
	if release != nil {
		runtime.AddCleanup(obj, func(r func()) { r() }, release)
	}
	return Value{num: 0, ptr: &obj.Header}
}

// NewForeignMemoryViewVal constructs a memoryview that aliases storage outside
// the Go heap. release drops the reference that keeps the owner of that
// storage alive; it runs when the view becomes unreachable and must be safe
// to run more than once.
func NewForeignMemoryViewVal(data []byte, length, stride int, readOnly bool, release func()) Value {
	format := "B"
	obj := &PyMemoryView{
		Header:   ObjectHeader{Kind: KindMemoryView, Type: MemoryViewType},
		Buf:      data,
		ReadOnly: readOnly,
		ItemSize: 1,
		Format:   format,
		NDim:     1,
		Dim0:     length,
		Stride0:  stride,
		Foreign:  true,
		Release:  release,
	}
	if release != nil {
		runtime.AddCleanup(obj, func(r func()) { r() }, release)
	}
	return Value{num: 0, ptr: &obj.Header}
}

// LargeBufferThreshold is the size from which a byte buffer is mapped outside
// the Go heap instead of being allocated on it.
//
// A buffer that large would otherwise grow the Go heap past the garbage
// collector's trigger and make the collector mark the whole heap while the
// program is still starting up. Mapping it keeps the collector out of the
// picture entirely.
const LargeBufferThreshold = 1 << 20

// NewMappedBytesVal constructs a heap-allocated KindBytes Value whose payload
// is a freshly allocated buffer of n bytes.
//
// Buffers of at least LargeBufferThreshold bytes are mapped outside the Go
// heap and returned to the operating system when the object is collected.
func NewMappedBytesVal(n int) Value {
	buf, m := allocZeroedBytes(n)
	obj := &PyBytes{
		Header: ObjectHeader{
			Kind: KindBytes,
			Type: BytesType,
		},
		Data: buf,
	}
	attachByteMapping(obj, m)
	return Value{num: 0, ptr: &obj.Header}
}

// NewMappedByteArrayVal constructs a heap-allocated KindByteArray Value whose
// payload is a freshly allocated buffer of n bytes.
//
// Buffers of at least LargeBufferThreshold bytes are mapped outside the Go
// heap and returned to the operating system when the object is collected.
func NewMappedByteArrayVal(n int) Value {
	buf, m := allocZeroedBytes(n)
	obj := &PyByteArray{
		Header: ObjectHeader{
			Kind: KindByteArray,
			Type: ByteArrayType,
		},
		Data: buf,
	}
	attachByteMapping(obj, m)
	return Value{num: 0, ptr: &obj.Header}
}

// NewMappedBytesFromBytes constructs a bytes object holding a copy of src.
//
// Large copies are mapped outside the Go heap.
func NewMappedBytesFromBytes(src []byte) Value {
	buf, m := allocZeroedBytes(len(src))
	copy(buf, src)
	obj := &PyBytes{
		Header: ObjectHeader{
			Kind: KindBytes,
			Type: BytesType,
		},
		Data: buf,
	}
	attachByteMapping(obj, m)
	return Value{num: 0, ptr: &obj.Header}
}

// NewMappedByteArrayFromBytes constructs a bytearray holding a copy of src.
//
// Large copies are mapped outside the Go heap.
func NewMappedByteArrayFromBytes(src []byte) Value {
	buf, m := allocZeroedBytes(len(src))
	copy(buf, src)
	obj := &PyByteArray{
		Header: ObjectHeader{
			Kind: KindByteArray,
			Type: ByteArrayType,
		},
		Data: buf,
	}
	attachByteMapping(obj, m)
	return Value{num: 0, ptr: &obj.Header}
}

// NewMappedRepeatedBytes constructs a bytes object holding n copies of data.
//
// Large results are mapped outside the Go heap.
func NewMappedRepeatedBytes(data []byte, n int) Value {
	buf, m := allocZeroedBytes(len(data) * n)
	for i := range n {
		copy(buf[i*len(data):(i+1)*len(data)], data)
	}
	obj := &PyBytes{
		Header: ObjectHeader{
			Kind: KindBytes,
			Type: BytesType,
		},
		Data: buf,
	}
	attachByteMapping(obj, m)
	return Value{num: 0, ptr: &obj.Header}
}

// NewMappedRepeatedByteArray constructs a bytearray holding n copies of data.
//
// Large results are mapped outside the Go heap.
func NewMappedRepeatedByteArray(data []byte, n int) Value {
	buf, m := allocZeroedBytes(len(data) * n)
	for i := range n {
		copy(buf[i*len(data):(i+1)*len(data)], data)
	}
	obj := &PyByteArray{
		Header: ObjectHeader{
			Kind: KindByteArray,
			Type: ByteArrayType,
		},
		Data: buf,
	}
	attachByteMapping(obj, m)
	return Value{num: 0, ptr: &obj.Header}
}

// NewMappedBytesFromString constructs a bytes object holding the bytes of s.
//
// Large results are mapped outside the Go heap.
func NewMappedBytesFromString(s string) Value {
	buf, m := allocZeroedBytes(len(s))
	copy(buf, s)
	obj := &PyBytes{
		Header: ObjectHeader{
			Kind: KindBytes,
			Type: BytesType,
		},
		Data: buf,
	}
	attachByteMapping(obj, m)
	return Value{num: 0, ptr: &obj.Header}
}

// NewMappedByteArrayFromString constructs a bytearray holding the bytes of s.
//
// Large results are mapped outside the Go heap.
func NewMappedByteArrayFromString(s string) Value {
	buf, m := allocZeroedBytes(len(s))
	copy(buf, s)
	obj := &PyByteArray{
		Header: ObjectHeader{
			Kind: KindByteArray,
			Type: ByteArrayType,
		},
		Data: buf,
	}
	attachByteMapping(obj, m)
	return Value{num: 0, ptr: &obj.Header}
}

// NewBytesFromConcat constructs a bytes object holding a followed by b.
//
// Large results are mapped outside the Go heap.
func NewBytesFromConcat(a, b []byte) Value {
	if len(a)+len(b) >= LargeBufferThreshold {
		buf, m := allocZeroedBytes(len(a) + len(b))
		copy(buf, a)
		copy(buf[len(a):], b)
		obj := &PyBytes{
			Header: ObjectHeader{
				Kind: KindBytes,
				Type: BytesType,
			},
			Data: buf,
		}
		attachByteMapping(obj, m)
		return Value{num: 0, ptr: &obj.Header}
	}
	res := make([]byte, len(a)+len(b))
	copy(res, a)
	copy(res[len(a):], b)
	return NewBytesVal(res)
}

// NewByteArrayFromConcat constructs a bytearray holding a followed by b.
//
// Large results are mapped outside the Go heap.
func NewByteArrayFromConcat(a, b []byte) Value {
	if len(a)+len(b) >= LargeBufferThreshold {
		buf, m := allocZeroedBytes(len(a) + len(b))
		copy(buf, a)
		copy(buf[len(a):], b)
		obj := &PyByteArray{
			Header: ObjectHeader{
				Kind: KindByteArray,
				Type: ByteArrayType,
			},
			Data: buf,
		}
		attachByteMapping(obj, m)
		return Value{num: 0, ptr: &obj.Header}
	}
	res := make([]byte, len(a)+len(b))
	copy(res, a)
	copy(res[len(a):], b)
	return NewByteArrayVal(res)
}

// NewMemoryViewVal constructs a zero-copy PyMemoryView Value referencing the buffer of target.
func NewMemoryViewVal(target Value) Value {
	tp := target.Type()
	if tp == BytesType {
		data := slices.Clip(target.AsBytes().Data)
		obj := &PyMemoryView{
			Header:   ObjectHeader{Kind: KindMemoryView, Type: MemoryViewType},
			Obj:      target,
			Buf:      data,
			ReadOnly: true,
			ItemSize: 1,
			Format:   "B",
			NDim:     1,
			Dim0:     len(data),
			Stride0:  1,
		}
		return Value{num: 0, ptr: &obj.Header}
	}
	if tp == ByteArrayType {
		ba := target.AsByteArray()
		ba.mu.RLock()
		data := ba.Bytes()
		foreign := ba.Foreign && ba.ForeignPtr != 0
		foreignPtr := ba.ForeignPtr
		foreignLen := ba.ForeignLen
		ba.mu.RUnlock()
		obj := &PyMemoryView{
			Header:     ObjectHeader{Kind: KindMemoryView, Type: MemoryViewType},
			Obj:        target,
			Buf:        data,
			ReadOnly:   false,
			ItemSize:   1,
			Format:     "B",
			NDim:       1,
			Dim0:       len(data),
			Stride0:    1,
			Foreign:    foreign,
			ForeignPtr: foreignPtr,
			ForeignLen: foreignLen,
		}
		if foreign {
			obj.Buf = nil
		}
		return Value{num: 0, ptr: &obj.Header}
	}
	return newMemoryViewSlow(target, tp)
}

//go:noinline
func newMemoryViewSlow(target Value, tp *PyType) Value {
	var view PyBuffer
	if tp.Slots.TpAsBuffer == nil {
		panic("TypeError: a bytes-like object is required, not '" + tp.Name + "'")
	}
	if err := tp.Slots.TpAsBuffer(nil, target, &view, PyBUF_STRIDES|PyBUF_FORMAT); err != nil {
		panic("BufferError: " + err.Error())
	}
	// Default to 1D unsigned-byte view if provider left metadata empty.
	format := view.Format
	if format == "" {
		format = "B"
	}
	ndim := view.NDim
	shape := view.Shape
	strides := view.Strides
	itemSize := view.ItemSize
	if itemSize == 0 {
		if sz, err := FormatSize(format); err == nil && sz > 0 {
			itemSize = sz
		} else {
			itemSize = 1
		}
	}
	if ndim == 0 && shape == nil {
		ndim = 1
		// nbytes = len(view.Buf); shape = [nbytes/itemSize]
		if itemSize > 0 {
			shape = []int{len(view.Buf) / itemSize}
		} else {
			shape = []int{len(view.Buf)}
		}
		strides = CContiguousStrides(shape, itemSize)
	}
	if strides == nil && shape != nil {
		strides = CContiguousStrides(shape, itemSize)
	}
	if ndim == 0 {
		ndim = len(shape)
	}
	obj := &PyMemoryView{
		Header:     ObjectHeader{Kind: KindMemoryView, Type: MemoryViewType},
		Obj:        target,
		Buf:        view.Buf,
		ReadOnly:   view.ReadOnly,
		ItemSize:   itemSize,
		Format:     format,
		NDim:       ndim,
		Suboffsets: view.Suboffsets,
		Foreign:    view.Foreign,
		Release:    view.Release,
	}
	if view.Release != nil {
		runtime.AddCleanup(obj, func(r func()) { r() }, view.Release)
	}
	obj.SetShape(shape, strides)
	return Value{num: 0, ptr: &obj.Header}
}

// ReleaseView marks the memoryview released and invokes any one-shot foreign
// buffer release callback immediately.
func (mv *PyMemoryView) ReleaseView() {
	if mv == nil {
		return
	}
	mv.released = true
	mv.SetBytes(nil)
	if mv.Release != nil {
		r := mv.Release
		mv.Release = nil
		r()
	}
}

// IsReleased reports whether mv has been released.
func (mv *PyMemoryView) IsReleased() bool {
	return mv == nil || mv.released
}

// ContiguousBytes returns the contiguous byte slice exposed by mv without
// allocating on the 1-D fast path, or an error if mv is released, non-contiguous,
// or read-only when writable is true.
func (mv *PyMemoryView) ContiguousBytes(writable bool) ([]byte, error) {
	if mv == nil || mv.released {
		return nil, errors.New("operation forbidden on released memoryview object")
	}
	if writable && mv.ReadOnly {
		return nil, errors.New("cannot modify read-only memory")
	}
	itemSize := mv.ItemSize
	if itemSize <= 0 {
		itemSize = 1
	}
	if len(mv.Shape) == 0 && len(mv.Strides) == 0 && mv.NDim <= 1 {
		if mv.Stride0 != 0 && mv.Stride0 != itemSize {
			return nil, errors.New("memoryview: underlying buffer is not C-contiguous")
		}
		buf := mv.Bytes()
		n := len(buf)
		if mv.NDim == 1 {
			if want := mv.Dim0 * itemSize; want < n {
				n = want
			}
		}
		return buf[:n], nil
	}
	shape := mv.Shape
	strides := mv.Strides
	if len(strides) == 0 {
		strides = CContiguousStrides(shape, itemSize)
	}
	if !memoryViewIsCContiguous(shape, strides, itemSize) {
		return nil, errors.New("memoryview: underlying buffer is not C-contiguous")
	}
	buf := mv.Bytes()
	n := min(ShapeNumElements(shape)*itemSize, len(buf))
	return buf[:n], nil
}

// NewSliceVal constructs a heap-allocated KindSlice Value.
func NewSliceVal(start, stop, step Value) Value {
	obj := &PySlice{
		Header: ObjectHeader{
			Kind: KindSlice,
			Type: SliceType,
		},
		Start: start,
		Stop:  stop,
		Step:  step,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

var emptyTuple = PyTuple{
	Header: ObjectHeader{
		Kind: KindTuple,
		Type: TupleType,
	},
	Items: nil,
}

// emptyTupleIterVal is the shared immortal iterator over the empty tuple.
// It is initialized in initTypes once TupleType and IterType are set. Every
// NextCtx on it reports exhaustion without mutating state, so sharing it
// across threads and loops is race-clean.
var emptyTupleIterVal Value

// EmptyTupleVal returns the singleton empty tuple Value.
func EmptyTupleVal() Value {
	return Value{num: 0, ptr: &emptyTuple.Header}
}

// NewTupleView returns a zero-copy sub-slice view of tuple items without element copies.
func NewTupleView(items []Value) Value {
	if len(items) == 0 {
		return EmptyTupleVal()
	}
	obj := &PyTuple{
		Header: ObjectHeader{
			Kind: KindTuple,
			Type: TupleType,
		},
		Items: items,
	}
	return Value{num: 0, ptr: &obj.Header}
}

func (b *PyBytes) GetBuffer(ctx *ExecContext, view *PyBuffer, flags int) error {
	if (flags & PyBUF_WRITABLE) != 0 {
		return errors.New("cannot create writable buffer view into immutable bytes")
	}
	view.Buf = slices.Clip(b.Data)
	view.ReadOnly = true
	view.ItemSize = 1
	view.Obj = ObjectVal(&b.Header)
	view.Format = "B"
	view.NDim = 1
	view.Shape = []int{len(b.Data)}
	view.Strides = []int{1}
	view.Suboffsets = nil
	return nil
}

func (b *PyBytes) ReleaseBuffer(view *PyBuffer) {
	if view != nil && view.Release != nil {
		view.Release()
	}
}

func (ba *PyByteArray) GetBuffer(ctx *ExecContext, view *PyBuffer, flags int) error {
	ba.mu.RLock()
	defer ba.mu.RUnlock()
	data := ba.Bytes()
	view.Buf = data
	view.ReadOnly = false
	view.ItemSize = 1
	view.Obj = ObjectVal(&ba.Header)
	view.Format = "B"
	view.NDim = 1
	view.Shape = []int{len(data)}
	view.Strides = []int{1}
	view.Foreign = ba.Foreign
	return nil
}

func (ba *PyByteArray) ReleaseBuffer(view *PyBuffer) {
	if view != nil && view.Release != nil {
		view.Release()
	}
}

func (mv *PyMemoryView) GetBuffer(ctx *ExecContext, view *PyBuffer, flags int) error {
	if mv.released {
		return errors.New("operation on released memoryview")
	}
	if mv.ReadOnly && (flags&PyBUF_WRITABLE) != 0 {
		return errors.New("cannot create writable buffer view into read-only memoryview")
	}
	view.Buf = mv.Bytes()
	view.ReadOnly = mv.ReadOnly
	view.ItemSize = mv.ItemSize
	if view.ItemSize == 0 {
		view.ItemSize = 1
	}
	view.Obj = mv.Obj
	view.Format = mv.Format
	if view.Format == "" {
		view.Format = "B"
	}
	view.NDim = mv.NDim
	if view.NDim == 0 {
		view.NDim = 1
	}
	view.Shape = mv.Shape
	if view.Shape == nil {
		if view.NDim == 1 {
			view.Shape = []int{mv.Dim(0)}
		} else {
			view.Shape = mv.Dims()
		}
	}
	view.Strides = mv.Strides
	if view.Strides == nil {
		if view.NDim == 1 {
			view.Strides = []int{mv.Stride(0)}
		} else {
			view.Strides = CContiguousStrides(view.Shape, view.ItemSize)
		}
	}
	view.Suboffsets = mv.Suboffsets
	view.Foreign = mv.Foreign
	// CPython rejects a view whose storage is not C-contiguous unless the
	// request explicitly asks for strides. A plain PyBUF_SIMPLE request must
	// see contiguous memory.
	if (flags & PyBUF_STRIDES) != PyBUF_STRIDES {
		if !memoryViewIsCContiguous(view.Shape, view.Strides, view.ItemSize) {
			return errors.New("memoryview: underlying buffer is not C-contiguous")
		}
	}
	// Contiguity checks: if C_CONTIGUOUS requested but view isn't, error.
	if (flags&PyBUF_C_CONTIGUOUS) != 0 && (flags&PyBUF_C_CONTIGUOUS) == PyBUF_C_CONTIGUOUS {
		// PyBUF_C_CONTIGUOUS includes STRIDES bits; check actual contiguity.
		if !IsCContiguous(view.Shape, view.Strides, view.ItemSize) {
			return errors.New("buffer is not C-contiguous")
		}
	}
	if (flags&PyBUF_F_CONTIGUOUS) != 0 && (flags&PyBUF_F_CONTIGUOUS) != PyBUF_STRIDES {
		if !IsFContiguous(view.Shape, view.Strides, view.ItemSize) {
			return errors.New("buffer is not F-contiguous")
		}
	}
	return nil
}

func (mv *PyMemoryView) ReleaseBuffer(view *PyBuffer) {
	if view != nil && view.Release != nil {
		view.Release()
	}
}

// NewCellVal constructs a heap-allocated KindCell Value initialized to v.
func NewCellVal(v Value) Value {
	obj := &PyCell{
		Header: ObjectHeader{Kind: KindCell, Type: CellType},
		Value:  v,
	}
	out := Value{num: 0, ptr: &obj.Header}
	ownInitial(out)
	return out
}

// AsCell performs a zero-cost offset-0 downcast from Value to *PyCell.
func (v Value) AsCell() *PyCell {
	return (*PyCell)(unsafe.Pointer(v.ptr))
}

// Append adds a Value to the end of the PyList in a thread-safe manner.
// The first allocation lands on an 8-slot floor so comprehensions and tight
// append loops skip the 1 -> 2 -> 4 -> 8 geometric churn.
func (l *PyList) Append(v Value) {
	ClearEphemeral(v)
	l.mu.Lock()
	if cap(l.Items) == 0 {
		l.Items = make([]Value, 0, 8)
	} else if len(l.Items) == cap(l.Items) && cap(l.Items) < 8 {
		grown := make([]Value, len(l.Items), 8)
		copy(grown, l.Items)
		l.Items = grown
	}
	l.Items = append(l.Items, v)
	l.mu.Unlock()
	if arenaOwnershipActive.Load() {
		owner := Value{ptr: &l.Header}
		ownRetain(owner, v)
		GetDefaultArena().listAppendMirror(owner, v)
	}
}

// EnsureCap grows l.Items in one shot so at least n additional slots are
// available without further allocation. No-op when capacity suffices.
func (l *PyList) EnsureCap(n int) {
	if n <= 0 {
		return
	}
	l.mu.Lock()
	need := len(l.Items) + n
	if need <= cap(l.Items) {
		l.mu.Unlock()
		return
	}
	size := max(cap(l.Items), 8)
	for size < need {
		size <<= 1
	}
	grown := make([]Value, len(l.Items), size)
	copy(grown, l.Items)
	l.Items = grown
	l.mu.Unlock()
}

// Get returns the Value at idx in a thread-safe manner.
func (l *PyList) Get(idx int) (Value, bool) {
	l.mu.RLock()
	if idx < 0 {
		idx += len(l.Items)
	}
	if idx < 0 || idx >= len(l.Items) {
		l.mu.RUnlock()
		return NoneVal(), false
	}
	v := l.Items[idx]
	l.mu.RUnlock()
	return v, true
}

// Set updates the Value at idx in a thread-safe manner.
func (l *PyList) Set(idx int, v Value) bool {
	l.mu.Lock()
	if idx < 0 {
		idx += len(l.Items)
	}
	if idx < 0 || idx >= len(l.Items) {
		l.mu.Unlock()
		return false
	}
	old := l.Items[idx]
	l.Items[idx] = v
	l.mu.Unlock()
	if arenaOwnershipActive.Load() {
		owner := Value{ptr: &l.Header}
		ownReplace(owner, old, v)
		GetDefaultArena().listSetMirror(owner, idx, v)
	}
	return true
}

// ReverseItems reverses the list in place without changing element ownership.
func (l *PyList) ReverseItems() {
	l.mu.Lock()
	for i, j := 0, len(l.Items)-1; i < j; i, j = i+1, j-1 {
		l.Items[i], l.Items[j] = l.Items[j], l.Items[i]
	}
	l.mu.Unlock()
}

// Len returns the number of items in the PyList in a thread-safe manner.
func (l *PyList) Len() int {
	l.mu.RLock()
	n := len(l.Items)
	l.mu.RUnlock()
	return n
}

// Pop removes and returns the last item in a thread-safe manner.
func (l *PyList) Pop() (Value, bool) {
	l.mu.Lock()
	n := len(l.Items)
	if n == 0 {
		l.mu.Unlock()
		return NoneVal(), false
	}
	val := l.Items[n-1]
	l.Items = l.Items[:n-1]
	l.mu.Unlock()
	if arenaOwnershipActive.Load() {
		owner := Value{ptr: &l.Header}
		ownRelease(owner, val)
		GetDefaultArena().listPopMirror(owner)
	}
	return val, true
}

// Contains reports whether v is in l in a thread-safe manner.
func (l *PyList) Contains(v Value) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	for _, item := range l.Items {
		if Equals(item, v) {
			return true
		}
	}
	return false
}

// CopyItems returns a shallow copy of l.Items in a thread-safe manner.
func (l *PyList) CopyItems() []Value {
	l.mu.RLock()
	defer l.mu.RUnlock()
	res := make([]Value, len(l.Items))
	copy(res, l.Items)
	return res
}

// Get returns the cell's Value in a thread-safe manner.
func (c *PyCell) Get() Value {
	c.mu.RLock()
	v := c.Value
	c.mu.RUnlock()
	return v
}

// Set updates the cell's Value in a thread-safe manner.
func (c *PyCell) Set(v Value) {
	c.mu.Lock()
	old := c.Value
	c.Value = v
	c.mu.Unlock()
	if arenaOwnershipActive.Load() {
		ownReplace(Value{ptr: &c.Header}, old, v)
	}
}

// Send sends v over the channel. Returns an error if the channel is closed.
func (c *PyChan) Send(v Value) (err error) {
	if c.closed.Load() == 1 {
		return errors.New("cannot send on closed channel")
	}
	defer func() {
		if r := recover(); r != nil {
			err = errors.New("cannot send on closed channel")
		}
	}()
	c.Ch <- v
	return nil
}

// Recv receives a Value from the channel. Returns (NoneVal(), false) if closed and drained.
func (c *PyChan) Recv() (Value, bool) {
	v, ok := <-c.Ch
	if !ok {
		return NoneVal(), false
	}
	return v, true
}

// Close closes the underlying Go channel. Safe to call concurrently.
func (c *PyChan) Close() bool {
	if c.closed.CompareAndSwap(0, 1) {
		close(c.Ch)
		return true
	}
	return false
}

// NewIterVal constructs a heap-allocated KindIter Value wrapping an iterable.
func NewIterVal(obj Value) Value {
	if obj.IsIter() {
		return obj
	}
	// Iterating an empty tuple is always exhausted and touches no mutable
	// state, so share a single immortal iterator instead of allocating.
	if obj.IsTuple() && len(obj.AsTuple().Items) == 0 && emptyTupleIterVal.HeaderPtr() != nil {
		return emptyTupleIterVal
	}
	it := &PyIter{
		Header: ObjectHeader{Kind: KindIter, Type: IterType},
		Obj:    obj,
	}
	switch {
	case obj.IsList():
		it.Kind = IterKindList
	case obj.IsTuple():
		it.Kind = IterKindTuple
	case obj.IsDict():
		it.Kind = IterKindDict
		it.Cur = int64(obj.AsDict().Len())
	case obj.IsDictView():
		dv := obj.AsDictView()
		switch dv.ViewKind {
		case DictViewKeys:
			return NewDictViewIterVal(dv.Dict, IterKindDict)
		case DictViewValues:
			return NewDictViewIterVal(dv.Dict, IterKindDictValues)
		default:
			return NewDictViewIterVal(dv.Dict, IterKindDictItems)
		}
	case obj.IsRange():
		it.Kind = IterKindRange
		it.Cur = int64(obj.RangeStart())
		it.Stop = int64(obj.RangeStop())
		it.Step = 1
	case obj.IsHeapRange():
		r := obj.AsHeapRange()
		it.Kind = IterKindRange
		it.Cur = r.Start
		it.Stop = r.Stop
		it.Step = r.Step
	case obj.IsGenerator():
		it.Kind = IterKindGenerator
	case obj.IsSet():
		it.Kind = IterKindSet
		it.Cur = int64(obj.AsSet().Len())
	case obj.IsAnyString():
		it.Kind = IterKindString
	case obj.IsBytes():
		it.Kind = IterKindBytes
	case obj.IsByteArray():
		it.Kind = IterKindByteArray
	case obj.Type() != nil && obj.Type().Slots.TpIter != nil:
		return obj.Type().Slots.TpIter(nil, obj)
	default:
		it.Kind = IterKindInvalid
	}
	return Value{num: 0, ptr: &it.Header}
}

// NewDictViewIterVal constructs a live forward or reverse PyIter over a PyDict.
func NewDictViewIterVal(d *PyDict, kind IterKind) Value {
	it := &PyIter{
		Header: ObjectHeader{Kind: KindIter, Type: IterType},
		Obj:    DictVal(d),
		Kind:   kind,
		Cur:    int64(d.Len()),
	}
	if kind == IterKindDictRevKeys || kind == IterKindDictRevValues || kind == IterKindDictRevItems {
		it.Idx = d.revIterStartIdx()
	}
	return Value{num: 0, ptr: &it.Header}
}

func (d *PyDict) revIterStartIdx() int {
	if d.Live != nil {
		inst := d.Live
		if MultiThreadedFlag.Load() {
			mu := inst.lock()
			mu.RLock()
			n := len(inst.Shape.Attrs)
			mu.RUnlock()
			return n
		}
		return len(inst.Shape.Attrs)
	}
	locked := d.rlockDict()
	var n int
	if sp := d.split; sp != nil {
		n = sp.keys.Count
	} else {
		n = len(d.Entries)
	}
	if locked {
		d.mu.RUnlock()
	}
	return n
}

// NextDictItemPairCtx advances an IterKindDictItems or IterKindDictRevItems iterator
// by one step, returning (key, value, true) without allocating a 2-tuple.
func (it *PyIter) NextDictItemPairCtx(ctx *ExecContext) (Value, Value, bool) {
	if it.Idx < 0 {
		return NoneVal(), NoneVal(), false
	}
	rev := it.Kind == IterKindDictRevItems
	return it.Obj.AsDict().iterNextPair(ctx, it, rev)
}

func (d *PyDict) iterNextPair(ctx *ExecContext, it *PyIter, rev bool) (Value, Value, bool) {
	if d.Live != nil {
		inst := d.Live
		if MultiThreadedFlag.Load() {
			mu := inst.lock()
			mu.RLock()
			defer mu.RUnlock()
		}
		curLen := 0
		attrs := inst.Shape.Attrs
		for _, a := range attrs {
			if a.Index < len(inst.Slots) && !inst.Slots[a.Index].IsUnbound() {
				curLen++
			}
		}
		if int64(curLen) != it.Cur {
			it.Idx = -1
			if ctx != nil {
				ctx.Raise(NewException(RuntimeErrorType, "dictionary changed size during iteration"))
			}
			return NoneVal(), NoneVal(), false
		}
		if !rev {
			for it.Idx < len(attrs) {
				a := attrs[it.Idx]
				it.Idx++
				if a.Index < len(inst.Slots) && !inst.Slots[a.Index].IsUnbound() {
					return a.Name, inst.Slots[a.Index], true
				}
			}
		} else {
			if it.Idx > len(attrs) {
				it.Idx = len(attrs)
			}
			for it.Idx > 0 {
				it.Idx--
				a := attrs[it.Idx]
				if a.Index < len(inst.Slots) && !inst.Slots[a.Index].IsUnbound() {
					return a.Name, inst.Slots[a.Index], true
				}
			}
		}
		it.Idx = -1
		return NoneVal(), NoneVal(), false
	}
	locked := d.rlockDict()
	if int64(d.used) != it.Cur {
		it.Idx = -1
		if locked {
			d.mu.RUnlock()
		}
		if ctx != nil {
			ctx.Raise(NewException(RuntimeErrorType, "dictionary changed size during iteration"))
		}
		return NoneVal(), NoneVal(), false
	}
	if sp := d.split; sp != nil {
		if !rev {
			if it.Idx < sp.keys.Count {
				k := sp.keys.Keys[it.Idx]
				v := sp.vals[it.Idx]
				it.Idx++
				if locked {
					d.mu.RUnlock()
				}
				return k, v, true
			}
		} else {
			if it.Idx > sp.keys.Count {
				it.Idx = sp.keys.Count
			}
			if it.Idx > 0 {
				it.Idx--
				k := sp.keys.Keys[it.Idx]
				v := sp.vals[it.Idx]
				if locked {
					d.mu.RUnlock()
				}
				return k, v, true
			}
		}
		it.Idx = -1
		if locked {
			d.mu.RUnlock()
		}
		return NoneVal(), NoneVal(), false
	}
	if !rev {
		for it.Idx < len(d.Entries) {
			entry := &d.Entries[it.Idx]
			it.Idx++
			if entry.Active {
				k, v := entry.Key, entry.Value
				if locked {
					d.mu.RUnlock()
				}
				return k, v, true
			}
		}
	} else {
		if it.Idx > len(d.Entries) {
			it.Idx = len(d.Entries)
		}
		for it.Idx > 0 {
			it.Idx--
			entry := &d.Entries[it.Idx]
			if entry.Active {
				k, v := entry.Key, entry.Value
				if locked {
					d.mu.RUnlock()
				}
				return k, v, true
			}
		}
	}
	it.Idx = -1
	if locked {
		d.mu.RUnlock()
	}
	return NoneVal(), NoneVal(), false
}

// NewRangeIterVal constructs a heap-allocated KindIter Value for range(start, stop, step).
func NewRangeIterVal(start, stop, step int64) Value {
	it := &PyIter{
		Header: ObjectHeader{Kind: KindIter, Type: IterType},
		Kind:   IterKindRange,
		Cur:    start,
		Stop:   stop,
		Step:   step,
	}
	return Value{num: 0, ptr: &it.Header}
}

// NewIterValWithNext constructs a heap-allocated KindIter Value with a custom Next function.
func NewIterValWithNext(nextFn func() (Value, bool)) Value {
	it := &PyIter{
		Header: ObjectHeader{Kind: KindIter, Type: IterType},
		Kind:   IterKindFunc,
		NextFn: nextFn,
	}
	return Value{num: 0, ptr: &it.Header}
}

//go:noinline
func NewSeqIter(ctx *ExecContext, o Value) Value {
	return newSeqIter(ctx, o, false)
}

// NewSeqIterForce constructs a sequence iterator using __getitem__/sq_item even
// when the type also defines tp_iter. This matches CPython's PySeqIter_New,
// which always builds a sequence iterator rather than calling tp_iter.
//
//go:noinline
func NewSeqIterForce(ctx *ExecContext, o Value) Value {
	return newSeqIter(ctx, o, true)
}

//go:noinline
func newSeqIter(ctx *ExecContext, o Value, force bool) Value {
	if o.HeaderPtr() == nil || o.Type() == nil {
		return NoneVal()
	}
	tp := o.Type()
	if !force && tp.Slots.TpIter != nil {
		return NoneVal()
	}
	if fn, _, ok := tp.LookupMRO(DunderGetItem); !ok || fn.IsNone() {
		if tp.Slots.SqItem == nil {
			return NoneVal()
		}
	}
	sqItem := tp.Slots.SqItem
	var getItemFn Value
	var getItemOwner *PyType
	hasLookup := false
	if sqItem == nil {
		if fn, owner, ok := tp.LookupMRO(DunderGetItem); ok && !fn.IsNone() {
			getItemFn = fn
			getItemOwner = owner
			hasLookup = true
			_ = getItemOwner
		} else {
			return NoneVal()
		}
	}
	idx := int64(0)
	exhausted := false
	return NewIterValWithNext(func() (Value, bool) {
		if exhausted {
			return NoneVal(), false
		}
		var v Value
		switch {
		case sqItem != nil:
			v = sqItem(ctx, o, Int64Val(idx))
		case hasLookup:
			fn := getItemFn
			if descrGet := fn.Type().Slots.TpDescrGet; descrGet != nil && !fn.IsFunction() && !fn.IsBuiltinFunc() {
				fn = descrGet(ctx, fn, o, o.Type())
				if ctx != nil && ctx.HasException() {
					return NoneVal(), false
				}
			}
			if fn.IsFunction() || fn.IsBuiltinFunc() {
				v = ctx.Invoke2(fn, o, Int64Val(idx))
			} else {
				v = ctx.Invoke1(fn, Int64Val(idx))
			}
		default:
			return NoneVal(), false
		}
		if ctx != nil && ctx.HasException() {
			if IsInstance(ctx.ActiveException, IndexErrorType) || IsInstance(ctx.ActiveException, StopIterationType) {
				ctx.ClearException()
			}
			exhausted = true
			return NoneVal(), false
		}
		idx++
		return v, true
	})
}

// NewRepeatIterVal constructs a concrete PyIter for itertools.repeat(obj[, times]).
// times < 0 encodes an infinite repeat stream.
func NewRepeatIterVal(obj Value, times int64) Value {
	it := &PyIter{
		Header: ObjectHeader{Kind: KindIter, Type: IterType},
		Kind:   IterKindRepeat,
		Obj:    obj,
		Stop:   times,
	}
	return Value{num: 0, ptr: &it.Header}
}

// NewISliceIterVal constructs a concrete PyIter for itertools.islice(it, start, stop, step).
// stop < 0 encodes an unbounded slice end.
func NewISliceIterVal(iterObj Value, start, stop, step int64) Value {
	it := &PyIter{
		Header:  ObjectHeader{Kind: KindIter, Type: IterType},
		Kind:    IterKindISlice,
		Obj:     iterObj,
		NextIdx: start,
		Stop:    stop,
		Step:    step,
	}
	return Value{num: 0, ptr: &it.Header}
}

// NewChainIterVal constructs a concrete PyIter for itertools.chain(*iterables).
func NewChainIterVal(iterables []Value) Value {
	it := &PyIter{
		Header: ObjectHeader{Kind: KindIter, Type: IterType},
		Kind:   IterKindChain,
		Seq:    iterables,
	}
	return Value{num: 0, ptr: &it.Header}
}

// NewChainFromIterableVal constructs a concrete PyIter for itertools.chain.from_iterable(iterable).
func NewChainFromIterableVal(outerIter Value) Value {
	it := &PyIter{
		Header: ObjectHeader{Kind: KindIter, Type: IterType},
		Kind:   IterKindChainFromIterable,
		Obj:    outerIter,
	}
	return Value{num: 0, ptr: &it.Header}
}

// NewZipIterVal constructs a concrete PyIter for zip(*iterables, strict=...).
// subIters holds one iterator Value per argument (each IsIter); strict records
// the strict flag; Stop is the latch recording exhaustion.
func NewZipIterVal(subIters []Value, strict bool) Value {
	step := int64(0)
	if strict {
		step = 1
	}
	done := int64(0)
	if len(subIters) == 0 {
		done = 1
	}
	it := &PyIter{
		Header: ObjectHeader{Kind: KindIter, Type: IterType},
		Kind:   IterKindZip,
		Seq:    subIters,
		Stop:   done,
		Step:   step,
	}
	return Value{num: 0, ptr: &it.Header}
}

// NewEnumerateIterVal constructs a concrete PyIter for enumerate(iterable, start).
// subIter is the underlying iterator Value; Cur holds the next index to emit.
func NewEnumerateIterVal(subIter Value, start int64) Value {
	it := &PyIter{
		Header: ObjectHeader{Kind: KindIter, Type: IterType},
		Kind:   IterKindEnumerate,
		Obj:    subIter,
		Cur:    start,
	}
	return Value{num: 0, ptr: &it.Header}
}

// NewEnumerateBigIterVal constructs a concrete PyIter for enumerate(iterable, start)
// when start is a BigInt (stored in Sub).
func NewEnumerateBigIterVal(subIter, start Value) Value {
	it := &PyIter{
		Header: ObjectHeader{Kind: KindIter, Type: IterType},
		Kind:   IterKindEnumerate,
		Obj:    subIter,
		Sub:    start,
	}
	return Value{num: 0, ptr: &it.Header}
}

// NextEnumerateIndex returns the current enumerate index and advances the counter,
// promoting int64 math.MaxInt64 cleanly to BigInt for the following step.
func (it *PyIter) NextEnumerateIndex() Value {
	if it.Sub.IsBigInt() {
		cur := it.Sub
		next := new(big.Int).Add(&cur.AsBigInt().Val, big.NewInt(1))
		it.Sub = NewBigIntVal(next)
		return cur
	}
	idx := it.Cur
	if idx == math.MaxInt64 {
		next := new(big.Int).Add(big.NewInt(math.MaxInt64), big.NewInt(1))
		it.Sub = NewBigIntVal(next)
		return Int64Val(idx)
	}
	it.Cur = idx + 1
	return Int64Val(idx)
}

// AsIter performs a zero-cost offset-0 downcast from Value to *PyIter.
func (v Value) AsIter() *PyIter {
	return (*PyIter)(unsafe.Pointer(v.ptr))
}

func advanceIterNext(ctx *ExecContext, obj Value) (Value, bool) {
	if obj.IsIter() {
		return obj.AsIter().NextCtx(ctx)
	}
	if obj.IsGenerator() {
		v, status := obj.AsGenerator().Send(ctx, NoneVal())
		if status == IterYielded {
			return v, true
		}
		return NoneVal(), false
	}
	if tp := obj.Type(); tp != nil && tp.Slots.TpIterNext != nil {
		v, status := tp.Slots.TpIterNext(ctx, obj)
		if status == IterYielded {
			return v, true
		}
		return NoneVal(), false
	}
	if ctx != nil {
		if nextFn, _, ok := obj.Type().LookupMRO(DunderNext); ok {
			var v Value
			if !nextFn.IsFunction() && !nextFn.IsBuiltinFunc() {
				bound := BindDunder(ctx, nextFn, obj)
				if ctx.HasException() {
					return NoneVal(), false
				}
				v = ctx.Invoke0(bound)
			} else {
				v = ctx.Invoke1(nextFn, obj)
			}
			if !ctx.HasException() {
				return v, true
			}
			if ctx.ActiveException.Type() == StopIterationType {
				ctx.ClearException()
			}
		}
	}
	return NoneVal(), false
}

func resolveChainSubIter(ctx *ExecContext, obj Value) Value {
	if obj.IsIter() || obj.IsGenerator() {
		return obj
	}
	if tp := obj.Type(); tp != nil {
		if tpIter := tp.Slots.TpIter; tpIter != nil {
			res := tpIter(ctx, obj)
			if !res.IsNone() || (ctx == nil || !ctx.HasException()) {
				return res
			}
			return NoneVal()
		}
		if iterFn, _, ok := tp.LookupMRO(DunderIter); ok && !iterFn.IsNone() && ctx != nil {
			var res Value
			if !iterFn.IsFunction() && !iterFn.IsBuiltinFunc() {
				bound := BindDunder(ctx, iterFn, obj)
				if ctx.HasException() {
					return NoneVal()
				}
				res = ctx.Invoke0(bound)
			} else {
				res = ctx.Invoke1(iterFn, obj)
			}
			if !ctx.HasException() {
				return res
			}
			return NoneVal()
		}
	}
	return NewIterVal(obj)
}

// Next advances the iterator and returns the next Value and true, or NoneVal() and false when exhausted.
func (it *PyIter) Next() (Value, bool) {
	return it.NextCtx(nil)
}

// NextCtx advances the iterator using ctx when resuming generators or calling custom dunder hooks.
func (it *PyIter) NextCtx(ctx *ExecContext) (Value, bool) {
	switch it.Kind {
	case IterKindList:
		list := it.Obj.AsList()
		if !MultiThreadedFlag.Load() {
			if it.Idx >= len(list.Items) {
				return NoneVal(), false
			}
			res := list.Items[it.Idx]
			it.Idx++
			return res, true
		}
		res, ok := list.Get(it.Idx)
		if !ok {
			return NoneVal(), false
		}
		it.Idx++
		return res, true
	case IterKindTuple:
		tuple := it.Obj.AsTuple()
		if it.Idx >= len(tuple.Items) {
			return NoneVal(), false
		}
		res := tuple.Items[it.Idx]
		it.Idx++
		return res, true
	case IterKindRange:
		if (it.Step > 0 && it.Cur >= it.Stop) || (it.Step < 0 && it.Cur <= it.Stop) {
			return NoneVal(), false
		}
		res := Int64Val(it.Cur)
		it.Cur += it.Step
		return res, true
	case IterKindDict:
		if it.Idx < 0 {
			return NoneVal(), false
		}
		k, _, ok := it.Obj.AsDict().iterNextPair(ctx, it, false)
		return k, ok
	case IterKindDictValues:
		if it.Idx < 0 {
			return NoneVal(), false
		}
		_, v, ok := it.Obj.AsDict().iterNextPair(ctx, it, false)
		return v, ok
	case IterKindDictItems:
		if it.Idx < 0 {
			return NoneVal(), false
		}
		k, v, ok := it.Obj.AsDict().iterNextPair(ctx, it, false)
		if !ok {
			return NoneVal(), false
		}
		return NewTupleVal(k, v), true
	case IterKindDictRevKeys:
		if it.Idx < 0 {
			return NoneVal(), false
		}
		k, _, ok := it.Obj.AsDict().iterNextPair(ctx, it, true)
		return k, ok
	case IterKindDictRevValues:
		if it.Idx < 0 {
			return NoneVal(), false
		}
		_, v, ok := it.Obj.AsDict().iterNextPair(ctx, it, true)
		return v, ok
	case IterKindDictRevItems:
		if it.Idx < 0 {
			return NoneVal(), false
		}
		k, v, ok := it.Obj.AsDict().iterNextPair(ctx, it, true)
		if !ok {
			return NoneVal(), false
		}
		return NewTupleVal(k, v), true
	case IterKindSet:
		if it.Idx < 0 {
			return NoneVal(), false
		}
		set := it.Obj.AsSet()
		locked := set.lockSet()
		if int64(set.count) != it.Cur {
			if locked {
				set.mu.Unlock()
			}
			if ctx != nil {
				ctx.Raise(NewException(RuntimeErrorType, "Set changed size during iteration"))
			}
			return NoneVal(), false
		}
		entries := set.entries
		for it.Idx < len(entries) {
			entry := &entries[it.Idx]
			it.Idx++
			if entry.State == setEntryOccupied {
				key := entry.Key
				if locked {
					set.mu.Unlock()
				}
				return key, true
			}
		}
		it.Idx = -1
		if locked {
			set.mu.Unlock()
		}
		return NoneVal(), false
	case IterKindGenerator:
		gen := it.Obj.AsGenerator()
		v, status := gen.Send(ctx, NoneVal())
		if status == IterExhausted || status == IterError {
			return NoneVal(), false
		}
		return v, true
	case IterKindRepeat:
		if it.Stop >= 0 {
			if it.Cur >= it.Stop {
				return NoneVal(), false
			}
			it.Cur++
		}
		return it.Obj, true
	case IterKindISlice:
		if it.Stop >= 0 && it.NextIdx >= it.Stop {
			return NoneVal(), false
		}
		for it.Cur < it.NextIdx {
			if _, ok := advanceIterNext(ctx, it.Obj); !ok {
				it.Stop = it.Cur
				return NoneVal(), false
			}
			it.Cur++
		}
		v, ok := advanceIterNext(ctx, it.Obj)
		if !ok {
			it.Stop = it.Cur
			return NoneVal(), false
		}
		it.Cur++
		const maxInt64 = int64(^uint64(0) >> 1)
		if it.NextIdx > maxInt64-it.Step {
			it.NextIdx = maxInt64
			it.Stop = it.Cur
		} else {
			it.NextIdx += it.Step
		}
		return v, true
	case IterKindChain:
		for {
			if !it.Sub.IsNone() && it.Sub.ptr != nil {
				if v, ok := advanceIterNext(ctx, it.Sub); ok {
					return v, true
				}
				it.Sub = Value{}
				if ctx != nil && ctx.HasException() {
					return NoneVal(), false
				}
			}
			if it.Idx >= len(it.Seq) {
				return NoneVal(), false
			}
			subObj := it.Seq[it.Idx]
			it.Idx++
			sub := resolveChainSubIter(ctx, subObj)
			if ctx != nil && ctx.HasException() {
				return NoneVal(), false
			}
			it.Sub = sub
		}
	case IterKindChainFromIterable:
		for {
			if !it.Sub.IsNone() && it.Sub.ptr != nil {
				if v, ok := advanceIterNext(ctx, it.Sub); ok {
					return v, true
				}
				it.Sub = Value{}
				if ctx != nil && ctx.HasException() {
					return NoneVal(), false
				}
			}
			subIterable, ok := advanceIterNext(ctx, it.Obj)
			if !ok {
				return NoneVal(), false
			}
			sub := resolveChainSubIter(ctx, subIterable)
			if ctx != nil && ctx.HasException() {
				return NoneVal(), false
			}
			it.Sub = sub
		}
	case IterKindZip:
		if it.Stop != 0 {
			return NoneVal(), false
		}
		n := len(it.Seq)
		if n == 0 {
			it.Stop = 1
			return NoneVal(), false
		}
		if n <= 4 {
			var buf [4]Value
			for i := range n {
				v, ok := advanceIterNext(ctx, it.Seq[i])
				if !ok {
					it.Stop = 1
					if ctx != nil && it.Step != 0 {
						if i > 0 {
							plural := " "
							if i > 1 {
								plural = "s 1-"
							}
							RaiseValueError(ctx, "zip() argument "+strconv.Itoa(i+1)+" is shorter than argument"+plural+strconv.Itoa(i))
						} else {
							for j := 1; j < n; j++ {
								if _, more := advanceIterNext(ctx, it.Seq[j]); more {
									plural := " "
									if j > 1 {
										plural = "s 1-"
									}
									RaiseValueError(ctx, "zip() argument "+strconv.Itoa(j+1)+" is longer than argument"+plural+strconv.Itoa(j))
									break
								}
							}
						}
					}
					return NoneVal(), false
				}
				buf[i] = v
			}
			return NewTupleFromSlice(buf[:n]), true
		}
		items := make([]Value, n)
		for i := range n {
			v, ok := advanceIterNext(ctx, it.Seq[i])
			if !ok {
				it.Stop = 1
				if ctx != nil && it.Step != 0 {
					if i > 0 {
						plural := " "
						if i > 1 {
							plural = "s 1-"
						}
						RaiseValueError(ctx, "zip() argument "+strconv.Itoa(i+1)+" is shorter than argument"+plural+strconv.Itoa(i))
					} else {
						for j := 1; j < n; j++ {
							if _, more := advanceIterNext(ctx, it.Seq[j]); more {
								plural := " "
								if j > 1 {
									plural = "s 1-"
								}
								RaiseValueError(ctx, "zip() argument "+strconv.Itoa(j+1)+" is longer than argument"+plural+strconv.Itoa(j))
								break
							}
						}
					}
				}
				return NoneVal(), false
			}
			items[i] = v
		}
		return NewTupleFromSlice(items), true
	case IterKindEnumerate:
		v, ok := advanceIterNext(ctx, it.Obj)
		if !ok {
			return NoneVal(), false
		}
		var buf [2]Value
		buf[0] = it.NextEnumerateIndex()
		buf[1] = v
		return NewTupleFromSlice(buf[:]), true
	case IterKindFunc:
		if it.NextFn != nil {
			return it.NextFn()
		}
		return NoneVal(), false
	case IterKindString:
		s := it.Obj.AsString()
		if it.Idx >= len(s) {
			return NoneVal(), false
		}
		_, size := utf8.DecodeRuneInString(s[it.Idx:])
		if size == 0 {
			return NoneVal(), false
		}
		res := NewStringVal(s[it.Idx : it.Idx+size])
		it.Idx += size
		return res, true
	case IterKindBytes:
		b := it.Obj.AsBytes().Data
		if it.Idx >= len(b) {
			return NoneVal(), false
		}
		res := Int64Val(int64(b[it.Idx]))
		it.Idx++
		return res, true
	case IterKindByteArray:
		b := it.Obj.AsByteArray().Bytes()
		if it.Idx >= len(b) {
			return NoneVal(), false
		}
		res := Int64Val(int64(b[it.Idx]))
		it.Idx++
		return res, true
	default:
		return NoneVal(), false
	}
}

// AsGenerator performs a zero-cost offset-0 downcast from Value to *PyGenerator.
func (v Value) AsGenerator() *PyGenerator {
	return (*PyGenerator)(unsafe.Pointer(v.ptr))
}

// NewGeneratorVal constructs a heap-allocated KindGenerator Value with pre-allocated stack.
func NewGeneratorVal(name string, code Value, maxStack int, cells []Value, globals *PyDict) Value {
	if maxStack < 8 {
		maxStack = 8
	}
	return NewGeneratorWithStack(name, code, make([]Value, maxStack), 255, cells, globals)
}

// NewGeneratorWithStack constructs a heap-allocated KindGenerator Value using a caller-provided stack slice.
func NewGeneratorWithStack(name string, code Value, stack []Value, poolClass uint8, cells []Value, globals *PyDict) Value {
	gen := &PyGenerator{
		Header:    ObjectHeader{Kind: KindGenerator, Type: GeneratorType},
		Name:      name,
		Code:      code,
		State:     GenCreated,
		Stack:     stack,
		PoolClass: poolClass,
		SP:        0,
		Base:      0,
		IP:        0,
		Cells:     cells,
		Globals:   globals,
		RetVal:    NoneVal(),
	}
	return Value{num: 0, ptr: &gen.Header}
}

// Send advances the generator with a value, returning (yieldedValue, status).
func (g *PyGenerator) Send(ctx *ExecContext, val Value) (Value, IterStatus) {
	if g.State == GenClosed {
		return NoneVal(), IterExhausted
	}
	if g.ResumeHook != nil {
		return g.ResumeHook(ctx, g, val)
	}
	return NoneVal(), IterExhausted
}

// Close closes the generator, marks it GenClosed, and releases pooled stacks.
func (g *PyGenerator) Close(ctx *ExecContext) {
	if g.CloseHook != nil {
		g.CloseHook(ctx, g)
		return
	}
	if g.State == GenClosed || g.State == GenCreated {
		g.State = GenClosed
		if g.ReleaseHook != nil && g.Stack != nil {
			g.ReleaseHook(g)
		}
		return
	}
	if g.State == GenSuspended && ctx != nil {
		_, status := g.Throw(ctx, NewInstanceOfType(GeneratorExitType))
		if status == IterYielded {
			g.State = GenClosed
			if g.ReleaseHook != nil && g.Stack != nil {
				g.ReleaseHook(g)
			}
			ctx.Raise(NewRuntimeError("generator ignored GeneratorExit"))
			return
		}
		if ctx.HasException() {
			exc := ctx.ActiveException
			if IsInstance(exc, GeneratorExitType) || IsInstance(exc, StopIterationType) {
				ctx.ClearException()
			}
		}
	}
	g.State = GenClosed
	if g.ReleaseHook != nil && g.Stack != nil {
		g.ReleaseHook(g)
	}
}

// Throw resumes the generator by raising an exception at the point of suspension.
func (g *PyGenerator) Throw(ctx *ExecContext, exc Value) (Value, IterStatus) {
	if g.State == GenClosed {
		if ctx != nil {
			ctx.Raise(exc)
		}
		return NoneVal(), IterError
	}
	if ctx != nil {
		ctx.Raise(exc)
	}
	return g.Send(ctx, NoneVal())
}

// AsCoroutine performs a zero-cost offset-0 downcast from Value to *PyCoroutine.
func (v Value) AsCoroutine() *PyCoroutine {
	return (*PyCoroutine)(unsafe.Pointer(v.ptr))
}

// NewCoroutineVal constructs a heap-allocated KindCoroutine Value with pre-allocated stack.
func NewCoroutineVal(name string, code Value, maxStack int, cells []Value, globals *PyDict) Value {
	if maxStack < 8 {
		maxStack = 8
	}
	stack := make([]Value, maxStack)
	return NewCoroutineWithStack(name, code, stack, 255, cells, globals)
}

// NewCoroutineWithStack constructs a KindCoroutine Value wrapping an existing
// (possibly pooled) stack slice.
func NewCoroutineWithStack(name string, code Value, stack []Value, poolClass uint8, cells []Value, globals *PyDict) Value {
	coro := &PyCoroutine{
		Header:    ObjectHeader{Kind: KindCoroutine, Type: CoroutineType},
		Name:      name,
		Code:      code,
		State:     CoroCreated,
		Stack:     stack,
		PoolClass: poolClass,
		SP:        0,
		Base:      0,
		IP:        0,
		Cells:     cells,
		Globals:   globals,
		RetVal:    NoneVal(),
	}
	return Value{num: 0, ptr: &coro.Header}
}

// Send advances the coroutine with a value, returning (yieldedValue, status).
func (c *PyCoroutine) Send(ctx *ExecContext, val Value) (Value, IterStatus) {
	if c.State == CoroClosed {
		return NoneVal(), IterExhausted
	}
	if c.ResumeHook != nil {
		return c.ResumeHook(ctx, c, val)
	}
	return NoneVal(), IterExhausted
}

// Close closes the coroutine, marks it CoroClosed, and releases pooled stacks.
func (c *PyCoroutine) Close(ctx *ExecContext) {
	c.State = CoroClosed
	if c.ReleaseHook != nil && c.Stack != nil {
		c.ReleaseHook(c)
	}
}

// AsAsyncGenerator performs a zero-cost offset-0 downcast from Value to *PyAsyncGenerator.
func (v Value) AsAsyncGenerator() *PyAsyncGenerator {
	return (*PyAsyncGenerator)(unsafe.Pointer(v.ptr))
}

// IsAsyncGenASend reports whether v is a PyAsyncGenASend awaitable.
func IsAsyncGenASend(v Value) bool {
	return AsyncGenASendType != nil && v.ptr != nil && v.ptr.Type == AsyncGenASendType
}

// AsAsyncGenASend performs a zero-cost offset-0 downcast from Value to *PyAsyncGenASend.
func AsAsyncGenASend(v Value) *PyAsyncGenASend {
	return (*PyAsyncGenASend)(unsafe.Pointer(v.ptr))
}

// IsAsyncGenAThrow reports whether v is a PyAsyncGenAThrow awaitable.
func IsAsyncGenAThrow(v Value) bool {
	return AsyncGenAThrowType != nil && v.ptr != nil && v.ptr.Type == AsyncGenAThrowType
}

// AsAsyncGenAThrow performs a zero-cost offset-0 downcast from Value to *PyAsyncGenAThrow.
func AsAsyncGenAThrow(v Value) *PyAsyncGenAThrow {
	return (*PyAsyncGenAThrow)(unsafe.Pointer(v.ptr))
}

// NewAsyncGeneratorWithStack constructs a KindAsyncGenerator Value wrapping an existing stack slice.
func NewAsyncGeneratorWithStack(name, qualName string, code Value, stack []Value, poolClass uint8, cells []Value, globals *PyDict) Value {
	ag := &PyAsyncGenerator{
		Header:    ObjectHeader{Kind: KindAsyncGenerator, Type: AsyncGeneratorType},
		Name:      name,
		QualName:  qualName,
		Code:      code,
		Globals:   globals,
		AgAwait:   NoneVal(),
		YieldVal:  NoneVal(),
		LastSent:  NoneVal(),
		Stack:     stack,
		Cells:     cells,
		PoolClass: poolClass,
		State:     AsyncGenCreated,
	}
	return Value{num: 0, ptr: &ag.Header}
}

// NewAsyncGenASendVal constructs a PyAsyncGenASend awaitable without performing any state checks.
func NewAsyncGenASendVal(ag *PyAsyncGenerator, sentVal Value) Value {
	aw := &PyAsyncGenASend{
		Header:  ObjectHeader{Kind: KindNative, Type: AsyncGenASendType},
		Ag:      ag,
		SentVal: sentVal,
		State:   AsyncGenAwaitInit,
	}
	return Value{num: 0, ptr: &aw.Header}
}

// NewAsyncGenAThrowVal constructs a PyAsyncGenAThrow awaitable without performing any state checks.
func NewAsyncGenAThrowVal(ag *PyAsyncGenerator, excType, excVal, excTB Value, isClose bool) Value {
	aw := &PyAsyncGenAThrow{
		Header:  ObjectHeader{Kind: KindNative, Type: AsyncGenAThrowType},
		Ag:      ag,
		ExcType: excType,
		ExcVal:  excVal,
		ExcTB:   excTB,
		State:   AsyncGenAwaitInit,
		IsClose: isClose,
	}
	return Value{num: 0, ptr: &aw.Header}
}

func normalizeAsyncGenThrowExc(ctx *ExecContext, excType, excVal, excTB Value) Value {
	exc := excType
	if exc.IsType() {
		tp := exc.AsType()
		if !IsSubclass(tp, BaseExceptionType) {
			ctx.Raise(NewTypeError("exceptions must be classes deriving BaseException or instances of such a class"))
			return NoneVal()
		}
		if !excVal.IsNone() && excVal.HeaderPtr() != nil {
			switch {
			case IsInstance(excVal, tp):
				exc = excVal
			case excVal.IsTuple():
				exc = ctx.Call(exc, excVal.AsTuple().Items, nil)
				if ctx.HasException() {
					return NoneVal()
				}
			default:
				exc = ctx.Invoke1(exc, excVal)
				if ctx.HasException() {
					return NoneVal()
				}
			}
		} else {
			exc = NewInstanceOfType(tp)
		}
	} else {
		if !IsInstance(exc, BaseExceptionType) {
			ctx.Raise(NewTypeError("exceptions must be classes deriving BaseException or instances of such a class"))
			return NoneVal()
		}
		if !excVal.IsNone() && excVal.HeaderPtr() != nil {
			ctx.Raise(NewTypeError("instance exception may not have a separate value"))
			return NoneVal()
		}
	}
	if !excTB.IsNone() && excTB.HeaderPtr() != nil && exc.IsInstance() {
		exc.AsInstance().SetAttr(strTraceback, excTB)
	}
	return exc
}

// Step advances PyAsyncGenASend by one step (send or throw).
func (aw *PyAsyncGenASend) Step(ctx *ExecContext, sendVal Value, thrown Value) (Value, IterStatus) {
	if aw.State == AsyncGenAwaitClosed {
		ctx.Raise(NewRuntimeError("cannot reuse already awaited asend()"))
		return NoneVal(), IterError
	}
	ag := aw.Ag
	var sent Value
	if aw.State == AsyncGenAwaitInit {
		if !thrown.IsNone() && thrown.HeaderPtr() != nil {
			aw.State = AsyncGenAwaitClosed
			ctx.Raise(thrown)
			return NoneVal(), IterError
		}
		sent = aw.SentVal
	} else {
		sent = sendVal
	}
	if ag == nil || ag.StepHook == nil {
		aw.State = AsyncGenAwaitClosed
		ctx.Raise(NewException(StopAsyncIterationType, ""))
		return NoneVal(), IterError
	}
	res, stepRes := ag.StepHook(ctx, ag, Value{ptr: &aw.Header}, sent, thrown, false)
	switch stepRes {
	case AsyncGenStepYielded:
		aw.State = AsyncGenAwaitClosed
		return res, IterExhausted
	case AsyncGenStepAwait:
		aw.State = AsyncGenAwaitIter
		return res, IterYielded
	case AsyncGenStepDone:
		aw.State = AsyncGenAwaitClosed
		ctx.Raise(NewException(StopAsyncIterationType, ""))
		return NoneVal(), IterError
	default:
		aw.State = AsyncGenAwaitClosed
		return NoneVal(), IterError
	}
}

// Close closes this PyAsyncGenASend awaitable.
func (aw *PyAsyncGenASend) Close() {
	if aw.State != AsyncGenAwaitClosed {
		aw.State = AsyncGenAwaitClosed
		if aw.Ag != nil && aw.Ag.ActiveAwaitable.HeaderPtr() == &aw.Header {
			aw.Ag.Running = false
			aw.Ag.ActiveAwaitable = Value{}
			aw.Ag.AgAwait = NoneVal()
		}
	}
}

// Step advances PyAsyncGenAThrow (athrow or aclose) by one step.
func (aw *PyAsyncGenAThrow) Step(ctx *ExecContext, sendVal Value, thrown Value) (Value, IterStatus) {
	if aw.State == AsyncGenAwaitClosed {
		if aw.IsClose {
			ctx.Raise(NewRuntimeError("cannot reuse already awaited aclose()"))
		} else {
			ctx.Raise(NewRuntimeError("cannot reuse already awaited athrow()"))
		}
		return NoneVal(), IterError
	}
	ag := aw.Ag
	var sent Value
	if aw.State == AsyncGenAwaitInit {
		if !thrown.IsNone() && thrown.HeaderPtr() != nil {
			aw.State = AsyncGenAwaitClosed
			ctx.Raise(thrown)
			return NoneVal(), IterError
		}
		if !aw.IsClose {
			exc := normalizeAsyncGenThrowExc(ctx, aw.ExcType, aw.ExcVal, aw.ExcTB)
			if ctx != nil && ctx.HasException() {
				aw.State = AsyncGenAwaitClosed
				return NoneVal(), IterError
			}
			thrown = exc
		}
		sent = NoneVal()
	} else {
		sent = sendVal
	}
	if ag == nil || ag.StepHook == nil {
		aw.State = AsyncGenAwaitClosed
		if aw.IsClose {
			return NoneVal(), IterExhausted
		}
		ctx.Raise(NewException(StopAsyncIterationType, ""))
		return NoneVal(), IterError
	}
	res, stepRes := ag.StepHook(ctx, ag, Value{ptr: &aw.Header}, sent, thrown, aw.IsClose)
	switch stepRes {
	case AsyncGenStepYielded:
		aw.State = AsyncGenAwaitClosed
		if aw.IsClose {
			ctx.Raise(NewRuntimeError("async generator ignored GeneratorExit"))
			return NoneVal(), IterError
		}
		return res, IterExhausted
	case AsyncGenStepAwait:
		aw.State = AsyncGenAwaitIter
		return res, IterYielded
	case AsyncGenStepDone:
		aw.State = AsyncGenAwaitClosed
		if aw.IsClose {
			return NoneVal(), IterExhausted
		}
		ctx.Raise(NewException(StopAsyncIterationType, ""))
		return NoneVal(), IterError
	default:
		aw.State = AsyncGenAwaitClosed
		return NoneVal(), IterError
	}
}

// Close closes this PyAsyncGenAThrow awaitable.
func (aw *PyAsyncGenAThrow) Close() {
	if aw.State != AsyncGenAwaitClosed {
		aw.State = AsyncGenAwaitClosed
		if aw.Ag != nil && aw.Ag.ActiveAwaitable.HeaderPtr() == &aw.Header {
			aw.Ag.Running = false
			aw.Ag.ActiveAwaitable = Value{}
			aw.Ag.AgAwait = NoneVal()
		}
	}
}

// Throw resumes the coroutine by raising an exception at the point of suspension.
func (c *PyCoroutine) Throw(ctx *ExecContext, exc Value) (Value, IterStatus) {
	if c.State == CoroClosed {
		return NoneVal(), IterExhausted
	}
	if ctx != nil {
		ctx.Raise(exc)
	}
	return c.Send(ctx, NoneVal())
}

// AsFuture performs a zero-cost offset-0 downcast from Value to *PyFuture.
func (v Value) AsFuture() *PyFuture {
	return (*PyFuture)(unsafe.Pointer(v.ptr))
}

// NewFutureVal constructs a heap-allocated KindFuture Value.
func NewFutureVal() Value {
	fut := &PyFuture{
		Header:   ObjectHeader{Kind: KindFuture, Type: FutureType},
		State:    FutPending,
		doneChan: make(chan struct{}),
	}
	return Value{num: 0, ptr: &fut.Header}
}

func (f *PyFuture) IsDone() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.State != FutPending
}

func (f *PyFuture) Result() (Value, Value) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ResultVal, f.ExcVal
}

func (f *PyFuture) SetResult(v Value) {
	f.mu.Lock()
	if f.State != FutPending {
		f.mu.Unlock()
		return
	}
	f.State = FutFinished
	f.ResultVal = v
	cbs := f.Callbacks
	f.Callbacks = nil
	close(f.doneChan)
	f.mu.Unlock()

	futVal := Value{num: 0, ptr: &f.Header}
	for _, cb := range cbs {
		cb(futVal)
	}
}

func (f *PyFuture) SetException(exc Value) {
	f.mu.Lock()
	if f.State != FutPending {
		f.mu.Unlock()
		return
	}
	f.State = FutFinished
	f.ExcVal = exc
	cbs := f.Callbacks
	f.Callbacks = nil
	close(f.doneChan)
	f.mu.Unlock()

	futVal := Value{num: 0, ptr: &f.Header}
	for _, cb := range cbs {
		cb(futVal)
	}
}

func (f *PyFuture) AddDoneCallback(cb func(Value)) {
	f.mu.Lock()
	if f.State != FutPending {
		f.mu.Unlock()
		futVal := Value{num: 0, ptr: &f.Header}
		cb(futVal)
		return
	}
	f.Callbacks = append(f.Callbacks, cb)
	f.mu.Unlock()
}

func (f *PyFuture) DoneChan() <-chan struct{} {
	return f.doneChan
}

// Cancel transitions a pending PyFuture into FutCancelled with exc as its
// exception (typically asyncio.CancelledError), closes doneChan, and runs all
// registered done callbacks. Returns false if the future was already done.
func (f *PyFuture) Cancel(exc Value) bool {
	f.mu.Lock()
	if f.State != FutPending {
		f.mu.Unlock()
		return false
	}
	f.State = FutCancelled
	f.ExcVal = exc
	cbs := f.Callbacks
	f.Callbacks = nil
	close(f.doneChan)
	f.mu.Unlock()

	futVal := Value{num: 0, ptr: &f.Header}
	for _, cb := range cbs {
		cb(futVal)
	}
	return true
}

// IsCancelled reports whether the future completed via cancellation.
func (f *PyFuture) IsCancelled() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.State == FutCancelled
}

// AsTask performs a zero-cost offset-0 downcast from Value to *PyTask.
func (v Value) AsTask() *PyTask {
	return (*PyTask)(unsafe.Pointer(v.ptr))
}

// NewTaskVal constructs a heap-allocated KindTask Value.
func NewTaskVal(coro *PyCoroutine) Value {
	task := &PyTask{
		Header: ObjectHeader{Kind: KindTask, Type: TaskType},
		Future: PyFuture{
			Header:   ObjectHeader{Kind: KindFuture, Type: FutureType},
			State:    FutPending,
			doneChan: make(chan struct{}),
		},
		Coro: coro,
	}
	return Value{num: 0, ptr: &task.Header}
}

func (t *PyTask) IsDone() bool {
	return t.Future.IsDone()
}

func (t *PyTask) IsCancelled() bool {
	return t.Future.IsCancelled()
}

func (t *PyTask) Result() (Value, Value) {
	return t.Future.Result()
}

func (t *PyTask) SetResult(v Value) {
	t.Future.SetResult(v)
}

func (t *PyTask) SetException(exc Value) {
	t.Future.SetException(exc)
}

func (t *PyTask) AddDoneCallback(cb func(Value)) {
	t.Future.AddDoneCallback(cb)
}

func (t *PyTask) SetWaiter(w *PyFuture, aw Value) {
	t.mu.Lock()
	t.Waiter = w
	t.WaitAwaitable = aw
	t.mu.Unlock()
}

func (t *PyTask) ClearWaiter() (*PyFuture, Value) {
	t.mu.Lock()
	w := t.Waiter
	aw := t.WaitAwaitable
	t.Waiter = nil
	t.WaitAwaitable = Value{}
	t.mu.Unlock()
	return w, aw
}

func (t *PyTask) PeekWaiter() (*PyFuture, Value) {
	t.mu.Lock()
	w := t.Waiter
	aw := t.WaitAwaitable
	t.mu.Unlock()
	return w, aw
}

func (t *PyTask) SetPendingCancel(exc Value) {
	t.mu.Lock()
	if t.PendingCancel.IsNone() || t.PendingCancel.HeaderPtr() == nil {
		t.PendingCancel = exc
	}
	t.mu.Unlock()
}

func (t *PyTask) ClearPendingCancel() {
	t.mu.Lock()
	t.PendingCancel = Value{}
	t.mu.Unlock()
}

func (t *PyTask) TakePendingCancel() Value {
	t.mu.Lock()
	exc := t.PendingCancel
	t.PendingCancel = Value{}
	t.mu.Unlock()
	return exc
}

func (t *PyTask) SetCancelHook(h func(*PyTask, Value) bool) {
	t.mu.Lock()
	t.CancelHook = h
	t.mu.Unlock()
}

func (t *PyTask) StepLock() {
	t.stepMu.Lock()
}

func (t *PyTask) StepUnlock() {
	t.stepMu.Unlock()
}

func (t *PyTask) Cancelling() int {
	t.mu.Lock()
	n := t.cancelCount
	t.mu.Unlock()
	return n
}

func (t *PyTask) Uncancel() int {
	t.mu.Lock()
	if t.cancelCount > 0 {
		t.cancelCount--
	}
	n := t.cancelCount
	t.mu.Unlock()
	return n
}

func (t *PyTask) GetName() string {
	t.mu.Lock()
	name := t.Name
	t.mu.Unlock()
	return name
}

func (t *PyTask) SetName(name string) {
	t.mu.Lock()
	t.Name = name
	t.mu.Unlock()
}

func (t *PyTask) Cancel(exc Value) bool {
	if t.Future.IsDone() {
		return false
	}
	t.mu.Lock()
	hook := t.CancelHook
	t.cancelCount++
	t.mu.Unlock()
	var ok bool
	if hook != nil {
		ok = hook(t, exc)
	} else {
		ok = t.Future.Cancel(exc)
	}
	if !ok {
		t.mu.Lock()
		if t.cancelCount > 0 {
			t.cancelCount--
		}
		t.mu.Unlock()
	}
	return ok
}

// Standard Exception Constructors

// NewException constructs a new Python exception instance of the specified class.
func NewException(cls *PyType, msg string) Value {
	if cls == nil {
		cls = ExceptionType
	}
	inst := NewInstanceOfType(cls)
	argsTuple := NewTupleVal()
	if msg != "" {
		strVal := InternString(msg)
		argsTuple = NewTupleVal(strVal)
	}
	instObj := inst.AsInstance()
	instObj.SetAttr(strArgs, argsTuple)
	instObj.SetAttr(strTraceback, NoneVal())
	instObj.SetAttr(strCause, NoneVal())
	instObj.SetAttr(strContext, NoneVal())
	instObj.SetAttr(strSuppressContext, BoolVal(false))
	if ImportErrorType != nil && IsSubclass(cls, ImportErrorType) {
		msgVal := NoneVal()
		if msg != "" {
			msgVal = InternString(msg)
		}
		instObj.SetAttr(strMsg, msgVal)
		instObj.SetAttr(strAttrName, NoneVal())
		instObj.SetAttr(strPath, NoneVal())
	}
	return inst
}

// NewTypeError constructs a TypeError instance.
func NewTypeError(msg string) Value {
	return NewException(TypeErrorType, msg)
}

// NewValueError constructs a ValueError instance.
func NewValueError(msg string) Value {
	return NewException(ValueErrorType, msg)
}

var (
	excShapesOnce    sync.Once
	lazyAttrErrShape *Shape
	keyErrShape      *Shape
	stopIterShape    *Shape
	emptyTupleVal    Value
)

func typeRootShapeOrDefault(tp *PyType) *Shape {
	if tp != nil && tp.RootShape != nil {
		return tp.RootShape
	}
	return defaultRootShape
}

func initExcShapes() {
	excShapesOnce.Do(func() {
		lazyAttrErrShape = typeRootShapeOrDefault(AttributeErrorType).
			Transition(strArgs).
			Transition(strTraceback).
			Transition(strLazyType).
			Transition(strLazyAttr)
		keyErrShape = typeRootShapeOrDefault(KeyErrorType).
			Transition(strArgs).
			Transition(strTraceback).
			Transition(strLazyKey)
		stopIterShape = typeRootShapeOrDefault(StopIterationType).
			Transition(strArgs).
			Transition(strTraceback).
			Transition(strValue)
		emptyTupleVal = NewTupleVal()
	})
}

// NewKeyError constructs a KeyError instance lazily without allocating an args tuple until accessed.
func NewKeyError(key Value) Value {
	initExcShapes()
	obj := allocInstanceBundle(KeyErrorType, keyErrShape, 3, 3)
	obj.Slots[0] = UnboundVal()
	obj.Slots[1] = NoneVal()
	obj.Slots[2] = key
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// NewIndexError constructs an IndexError instance.
func NewIndexError(msg string) Value {
	return NewException(IndexErrorType, msg)
}

// NewZeroDivisionError constructs a ZeroDivisionError instance.
func NewZeroDivisionError(msg string) Value {
	return NewException(ZeroDivisionErrorType, msg)
}

// NewOverflowError constructs an OverflowError instance.
func NewOverflowError(msg string) Value {
	return NewException(OverflowErrorType, msg)
}

// NewNameError constructs a NameError instance.
func NewNameError(msg string) Value {
	return NewException(NameErrorType, msg)
}

// NewAttributeError constructs an AttributeError instance.
func NewAttributeError(msg string) Value {
	return NewException(AttributeErrorType, msg)
}

// NewLazyAttributeError constructs an AttributeError instance without eagerly
// formatting or interning the error message string. The message is materialized
// lazily only if .args or __str__() is accessed.
func NewLazyAttributeError(targetType *PyType, attrName Value) Value {
	return NewLazyAttributeErrorCtx(nil, targetType, attrName)
}

// NewLazyAttributeErrorCtx constructs a lazy AttributeError, reusing an instance
// from ctx.LazyAttrErrFreeList when available instead of boxing through sync.Pool.
func NewLazyAttributeErrorCtx(ctx *ExecContext, targetType *PyType, attrName Value) Value {
	initExcShapes()
	var obj *PyInstance
	if ctx != nil && len(ctx.LazyAttrErrFreeList) > 0 {
		n := len(ctx.LazyAttrErrFreeList) - 1
		obj = ctx.LazyAttrErrFreeList[n]
		ctx.LazyAttrErrFreeList[n] = nil
		ctx.LazyAttrErrFreeList = ctx.LazyAttrErrFreeList[:n]
		obj.Slots = obj.Slots[:4]
	} else {
		b := &pyInstanceBundle4{
			inst: PyInstance{
				Header: ObjectHeader{Kind: KindInstance, Type: AttributeErrorType},
			},
		}
		b.inst.Slots = b.slots[:4]
		obj = &b.inst
	}
	var flags uint8
	if ctx != nil && !MultiThreadedFlag.Load() {
		flags = FlagEphemeralAttrErr
	}
	obj.Header.Flags = flags
	obj.Header.Type = AttributeErrorType
	obj.Shape = lazyAttrErrShape
	obj.dictView = nil
	obj.Slots[0] = UnboundVal()
	obj.Slots[1] = NoneVal()
	if targetType != nil {
		obj.Slots[2] = TypeVal(targetType)
	} else {
		obj.Slots[2] = NoneVal()
	}
	obj.Slots[3] = attrName
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// ReleaseLazyAttributeError returns an unexposed lazy AttributeError instance
// after clearing its slot references.
func ReleaseLazyAttributeError(exc Value) {
	ReleaseLazyAttributeErrorCtx(nil, exc)
}

// ReleaseLazyAttributeErrorCtx clears and recycles an unexposed lazy AttributeError
// instance into ctx.LazyAttrErrFreeList when ctx is provided.
func ReleaseLazyAttributeErrorCtx(ctx *ExecContext, exc Value) {
	if !exc.IsInstance() {
		return
	}
	inst := exc.AsInstance()
	if lazyAttrErrShape == nil || inst.Shape != lazyAttrErrShape || inst.dictView != nil || len(inst.Slots) < 4 || !inst.Slots[0].IsUnbound() {
		return
	}
	if cap(inst.Slots) != 4 {
		return
	}
	ownClear(exc)
	clear(inst.Slots[:4])
	inst.Header.Flags = 0
	inst.Slots = inst.Slots[:0]
	inst.Shape = nil
	if ctx != nil && len(ctx.LazyAttrErrFreeList) < 64 {
		ctx.LazyAttrErrFreeList = append(ctx.LazyAttrErrFreeList, inst)
	}
}

// ExceptionArgs returns the exception's args tuple, lazily materializing it
// for lazy AttributeError and KeyError instances.
func ExceptionArgs(inst *PyInstance) (Value, bool) {
	if inst == nil {
		return Value{}, false
	}
	initExcShapes()
	if inst.Shape == lazyAttrErrShape {
		if !inst.Slots[0].IsUnbound() {
			return inst.Slots[0], true
		}
		tpName := "object"
		if inst.Slots[2].IsType() {
			tpName = inst.Slots[2].AsType().Name
		}
		attrStr := ""
		if inst.Slots[3].IsAnyString() {
			attrStr = inst.Slots[3].AsString()
		} else if !inst.Slots[3].IsNone() && !inst.Slots[3].IsUnbound() {
			attrStr = inst.Slots[3].String()
		}
		msg := "'" + tpName + "' object has no attribute '" + attrStr + "'"
		tup := NewTupleVal(NewStringVal(msg))
		inst.SetSlotOwned(0, tup)
		return tup, true
	}
	if inst.Shape == keyErrShape {
		if !inst.Slots[0].IsUnbound() {
			return inst.Slots[0], true
		}
		tup := NewTupleVal(inst.Slots[2])
		inst.SetSlotOwned(0, tup)
		return tup, true
	}
	if argsVal, ok := inst.GetAttr(strArgs); ok {
		if argsVal.IsUnbound() {
			// Check if lazy attributes were preserved across a shape transition (e.g. __traceback__ set).
			if tpVal, ok1 := inst.GetAttr(strLazyType); ok1 {
				if attrVal, ok2 := inst.GetAttr(strLazyAttr); ok2 {
					tpName := "object"
					if tpVal.IsType() {
						tpName = tpVal.AsType().Name
					}
					attrStr := ""
					if attrVal.IsAnyString() {
						attrStr = attrVal.AsString()
					} else if !attrVal.IsNone() && !attrVal.IsUnbound() {
						attrStr = attrVal.String()
					}
					msg := "'" + tpName + "' object has no attribute '" + attrStr + "'"
					tup := NewTupleVal(NewStringVal(msg))
					inst.SetAttr(strArgs, tup)
					return tup, true
				}
			}
			if keyVal, ok1 := inst.GetAttr(strLazyKey); ok1 {
				tup := NewTupleVal(keyVal)
				inst.SetAttr(strArgs, tup)
				return tup, true
			}
			return Value{}, false
		}
		return argsVal, true
	}
	return Value{}, false
}

// NewRuntimeError constructs a RuntimeError instance.
func NewRuntimeError(msg string) Value {
	return NewException(RuntimeErrorType, msg)
}

// ImportErrorInfo carries structured import failure metadata through Go error
// channels. Name and Path are Values so keyword callers are not restricted to
// strings; HasMsg distinguishes an empty message from an omitted message.
type ImportErrorInfo struct {
	Msg            string
	Name           Value
	Path           Value
	HasMsg         bool
	HasName        bool
	HasPath        bool
	ModuleNotFound bool
}

func (e *ImportErrorInfo) Error() string {
	prefix := "ImportError: "
	if e.ModuleNotFound {
		prefix = "ModuleNotFoundError: "
	}
	return prefix + e.Msg
}

// NewImportErrorWithInfo constructs an ImportError without deriving metadata
// from its formatted message.
func NewImportErrorWithInfo(info *ImportErrorInfo) Value {
	if info == nil {
		return NewImportError("")
	}
	cls := ImportErrorType
	if info.ModuleNotFound {
		cls = ModuleNotFoundErrorType
	}
	inst := NewException(cls, info.Msg)
	obj := inst.AsInstance()
	if info.HasMsg {
		msgVal := InternString(info.Msg)
		obj.SetAttr(strArgs, NewTupleVal(msgVal))
		obj.SetAttr(strMsg, msgVal)
	} else {
		obj.SetAttr(strArgs, NewTupleVal())
		obj.SetAttr(strMsg, NoneVal())
	}
	nameVal := NoneVal()
	if info.HasName {
		nameVal = info.Name
	}
	pathVal := NoneVal()
	if info.HasPath {
		pathVal = info.Path
	}
	obj.SetAttr(strAttrName, nameVal)
	obj.SetAttr(strPath, pathVal)
	return inst
}

// NewImportErrorFromError preserves structured import metadata when a loader
// error crosses a Go API boundary.
func NewImportErrorFromError(err error) Value {
	var info *ImportErrorInfo
	if err != nil && errors.As(err, &info) {
		return NewImportErrorWithInfo(info)
	}
	if err == nil {
		return NewImportError("")
	}
	return NewImportError(err.Error())
}

// NewImportError constructs an ImportError instance.
func NewImportError(msg string) Value {
	return NewException(ImportErrorType, msg)
}

// NewModuleNotFoundError constructs a ModuleNotFoundError instance.
func NewModuleNotFoundError(msg string) Value {
	return NewException(ModuleNotFoundErrorType, msg)
}

// NewStopIteration constructs a StopIteration instance.
func NewStopIteration(retVal Value) Value {
	initExcShapes()
	obj := allocInstanceBundle(StopIterationType, stopIterShape, 3, 3)
	obj.Slots[1] = NoneVal()
	if !retVal.IsNone() && retVal.ptr != nil && retVal.ptr != &tagNone {
		obj.Slots[0] = NewTupleVal(retVal)
		obj.Slots[2] = retVal
	} else {
		obj.Slots[0] = emptyTupleVal
		obj.Slots[2] = NoneVal()
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

func (d *PyDict) initTable(minEntries int) {
	tableCap := uint32(8)
	for int(tableCap)*2 < minEntries*3 {
		tableCap <<= 1
	}
	shift := uint8(0)
	if tableCap > 65536 {
		shift = 2
	} else if tableCap > 256 {
		shift = 1
	}
	switch {
	case tableCap == 8:
		b := &smallDictBacking{}
		d.indices = b.indices[:]
		d.mask = 7
		d.clearSlotShift()
		if cap(d.Entries) < len(b.entries) {
			d.Entries = b.entries[:0]
		}
	case tableCap == 16 && shift == 0 && AcquireDictTable16Hook != nil:
		d.Header.Flags &^= FlagEphemeralDict | FlagEphemeralFrameDict
		if entries, indices, ok := AcquireDictTable16Hook(); ok &&
			cap(entries) == Dict16EntryCap && len(indices) == 16 {
			d.Entries = entries[:0]
			d.indices = indices
			d.mask = 15
			d.clearSlotShift()
		} else {
			b := &dict16Backing{}
			d.indices = b.indices[:]
			d.mask = 15
			d.clearSlotShift()
			if cap(d.Entries) < Dict16EntryCap {
				d.Entries = b.entries[:0]
			}
		}
	case tableCap == 32 && shift == 0 && minEntries <= Dict32EntryCap:
		d.Header.Flags &^= FlagEphemeralDict | FlagEphemeralFrameDict
		b := &dict32Backing{}
		d.indices = b.indices[:]
		d.mask = 31
		d.clearSlotShift()
		if cap(d.Entries) < Dict32EntryCap {
			d.Entries = b.entries[:0]
		}
	default:
		d.Header.Flags &^= FlagEphemeralDict | FlagEphemeralFrameDict
		d.indices = make([]byte, int(tableCap)<<shift)
		d.mask = tableCap - 1
		d.setSlotShift(shift)
		maxDense := int(tableCap) * 2 / 3
		if cap(d.Entries) < maxDense {
			d.Entries = make([]DictEntry, 0, maxDense)
		}
	}
	if d.VersionTag == 0 {
		d.VersionTag = 1
	}
}

// Reserve pre-sizes an empty combined PyDict to hold at least n entries in one
// allocation. No-op for non-empty, live, split, or already-sufficient dicts.
func (d *PyDict) Reserve(n int) {
	if n <= 0 || d.Live != nil || d.split != nil {
		return
	}
	if d.lockDict() {
		defer d.mu.Unlock()
	}
	if d.used != 0 || d.filled != 0 || d.split != nil {
		return
	}
	if len(d.indices) > 0 && int(d.mask+1)*2 >= n*3 {
		return
	}
	d.initTable(n)
}

// ReserveExact pre-sizes an empty combined PyDict for a known exact entry count n
// (such as an unconditional dict comprehension), sizing the index table for n
// while capping the dense Entries slice at n instead of maxDense to avoid
// over-allocating unused entry capacity.
func (d *PyDict) ReserveExact(n int) {
	if n <= 5 || d.Live != nil || d.split != nil {
		d.Reserve(n)
		return
	}
	if d.lockDict() {
		defer d.mu.Unlock()
	}
	if d.used != 0 || d.filled != 0 || d.split != nil {
		return
	}
	if len(d.indices) > 0 && int(d.mask+1)*2 >= n*3 && cap(d.Entries) >= n {
		return
	}
	tableCap := uint32(8)
	for int(tableCap)*2 < n*3 {
		tableCap <<= 1
	}
	shift := uint8(0)
	if tableCap > 65536 {
		shift = 2
	} else if tableCap > 256 {
		shift = 1
	}
	if tableCap <= 32 {
		d.initTable(n)
		return
	}
	d.Header.Flags &^= FlagEphemeralDict | FlagEphemeralFrameDict
	d.indices = make([]byte, int(tableCap)<<shift)
	d.mask = tableCap - 1
	d.setSlotShift(shift)
	if cap(d.Entries) < n {
		d.Entries = make([]DictEntry, 0, n)
	}
	if d.VersionTag == 0 {
		d.VersionTag = 1
	}
}

func (d *PyDict) readIndex(slot uint32) uint32 {
	// A table of at most 256 slots always uses byte indices (shift 0), and
	// mask is tableCap-1, so the plain mask field distinguishes the byte
	// case without an atomic load on this hot path.
	if d.mask <= 255 {
		return uint32(d.indices[slot])
	}
	return d.readWideIndex(slot)
}

//go:noinline
func (d *PyDict) readWideIndex(slot uint32) uint32 {
	if d.slotShift() == 1 {
		off := slot << 1
		return uint32(d.indices[off]) | (uint32(d.indices[off+1]) << 8)
	}
	off := slot << 2
	return uint32(d.indices[off]) |
		(uint32(d.indices[off+1]) << 8) |
		(uint32(d.indices[off+2]) << 16) |
		(uint32(d.indices[off+3]) << 24)
}

func (d *PyDict) writeIndex(slot uint32, val uint32) {
	// See readIndex: mask <= 255 means byte-wide indices.
	if d.mask <= 255 {
		d.indices[slot] = uint8(val)
		return
	}
	d.writeWideIndex(slot, val)
}

//go:noinline
func (d *PyDict) writeWideIndex(slot uint32, val uint32) {
	if d.slotShift() == 1 {
		off := slot << 1
		d.indices[off] = uint8(val)
		d.indices[off+1] = uint8(val >> 8)
		return
	}
	off := slot << 2
	d.indices[off] = uint8(val)
	d.indices[off+1] = uint8(val >> 8)
	d.indices[off+2] = uint8(val >> 16)
	d.indices[off+3] = uint8(val >> 24)
}

func (d *PyDict) maxIndexValue() int {
	switch d.slotShift() {
	case 0:
		return 0xFF
	case 1:
		return 0xFFFF
	default:
		return 0x7FFFFFFF
	}
}

func (d *PyDict) resize(minEntries int) {
	d.Header.Flags &^= FlagEphemeralDict | FlagEphemeralFrameDict
	tableCap := uint32(8)
	for int(tableCap)*2 <= minEntries*3 {
		tableCap <<= 1
	}
	shift := uint8(0)
	if tableCap > 65536 {
		shift = 2
	} else if tableCap > 256 {
		shift = 1
	}

	oldEntries := d.Entries
	oldIndices := d.indices
	oldIsSmall := cap(oldEntries) == 5 && len(oldIndices) == 8
	maxDense := int(tableCap) * 2 / 3
	var newEntries []DictEntry
	if tableCap == 16 && shift == 0 && AcquireDictTable16Hook != nil {
		if entries, indices, ok := AcquireDictTable16Hook(); ok &&
			cap(entries) == Dict16EntryCap && len(indices) == 16 {
			newEntries = entries[:0]
			d.indices = indices
			clear(d.indices)
		} else {
			newEntries = make([]DictEntry, 0, maxDense)
			d.indices = make([]byte, int(tableCap)<<shift)
		}
	} else {
		newEntries = make([]DictEntry, 0, maxDense)
		d.indices = make([]byte, int(tableCap)<<shift)
	}
	d.mask = tableCap - 1
	d.setSlotShift(shift)
	d.used = 0
	d.filled = 0

	mask := d.mask
	for i := range oldEntries {
		e := &oldEntries[i]
		if !e.Active {
			continue
		}
		newIdx := len(newEntries)
		newEntries = append(newEntries, *e)
		slot := e.Hash & mask
		for d.readIndex(slot) != dictIndexEmpty {
			slot = (slot + 1) & mask
		}
		d.writeIndex(slot, uint32(newIdx+dictIndexOffset))
		d.used++
		d.filled++
	}
	if oldIsSmall {
		clear(oldEntries[:cap(oldEntries)])
	} else if ReleaseDictTable16Hook != nil &&
		len(oldIndices) == 16 && cap(oldEntries) == Dict16EntryCap &&
		tableCap != 16 {
		clear(oldEntries[:cap(oldEntries)])
		clear(oldIndices)
		ReleaseDictTable16Hook(oldEntries[:0], oldIndices)
	}
	d.Entries = newEntries
}

// IsSmallInline reports whether d has no external owner and holds a pre-allocated
// 5-entry / 8-index small table for safe freelist recycling.
func (d *PyDict) IsSmallInline() bool {
	return d.owner == nil &&
		cap(d.Entries) == 5 &&
		len(d.indices) == 8
}

// InitSmallInlineTable configures a pooled small PyDict for reuse without
// heap-allocating backing slices. Pooled structs arrive cleared via ResetForPool.
func (d *PyDict) InitSmallInlineTable() {
	d.mask = 7
	d.clearSlotShift()
	d.used = 0
	d.filled = 0
	d.Entries = d.Entries[:0]
}

// ResetForPool clears all entries and metadata on a pooled small PyDict while
// retaining its 5-entry / 8-index backing slices for VM freelist reuse.
func (d *PyDict) ResetForPool() {
	if arenaOwnershipActive.Load() {
		ownClear(DictVal(d))
	}
	if cap(d.Entries) > 0 {
		clear(d.Entries[:cap(d.Entries)])
		d.Entries = d.Entries[:0]
	}
	clear(d.indices)
	d.mask = 7
	d.used = 0
	d.filled = 0
	d.clearSlotShift()
	d.VersionTag = 0
	d.Header.Flags &^= FlagEphemeralDict | FlagEphemeralFrameDict
}

// IsMediumPoolable reports whether d has no external owner and holds a 32-slot
// hash table (up to 16 entries / maxDense 21) for medium dict freelist reuse.
func (d *PyDict) IsMediumPoolable() bool {
	return d.owner == nil && len(d.indices) == 32 && cap(d.Entries) == 21
}

// InitMediumTable prepares a pooled medium PyDict for reuse without reallocating.
// Pooled tables arrive cleared via ResetMediumForPool.
func (d *PyDict) InitMediumTable() {
	d.mask = 31
	d.clearSlotShift()
	d.used = 0
	d.filled = 0
	d.Entries = d.Entries[:0]
}

// ResetMediumForPool zeroes all entries/indices while retaining the 32-slot table.
func (d *PyDict) ResetMediumForPool() {
	if arenaOwnershipActive.Load() {
		ownClear(DictVal(d))
	}
	if cap(d.Entries) > 0 {
		clear(d.Entries[:cap(d.Entries)])
		d.Entries = d.Entries[:0]
	}
	clear(d.indices)
	d.mask = 0
	d.used = 0
	d.filled = 0
	d.clearSlotShift()
	d.VersionTag = 0
	d.Header.Flags &^= FlagEphemeralDict | FlagEphemeralFrameDict
}

// Dict16EntryCap is the dense-entry capacity of a 16-slot table
// (16 * 2 / 3 truncated). Dicts with 6-10 entries live here after growing
// past the 5-entry inline store.
const Dict16EntryCap = 10

// IsDict16Poolable reports whether d holds a 16-slot table with no external
// owner for 16-entry freelist reuse.
func (d *PyDict) IsDict16Poolable() bool {
	return d.owner == nil && len(d.indices) == 16 && cap(d.Entries) == Dict16EntryCap
}

// InitDict16Table prepares a pooled 16-slot PyDict for reuse.
// Pooled tables arrive cleared via ResetDict16ForPool.
func (d *PyDict) InitDict16Table() {
	d.mask = 15
	d.clearSlotShift()
	d.used = 0
	d.filled = 0
	d.Entries = d.Entries[:0]
}

// ResetDict16ForPool zeroes entries/indices while retaining the 16-slot table.
// Clearing the Value slots keeps pooled slabs invisible to the collector,
// which matters for GODEBUG=gccheckmark=1.
func (d *PyDict) ResetDict16ForPool() {
	if arenaOwnershipActive.Load() {
		ownClear(DictVal(d))
	}
	if cap(d.Entries) > 0 {
		clear(d.Entries[:cap(d.Entries)])
		d.Entries = d.Entries[:0]
	}
	if len(d.indices) > 0 {
		clear(d.indices)
	}
	d.mask = 0
	d.used = 0
	d.filled = 0
	d.clearSlotShift()
	d.VersionTag = 0
	d.Header.Flags &^= FlagEphemeralDict | FlagEphemeralFrameDict
}

// Dict32EntryCap is the dense-entry capacity of a 32-slot table for
// pooled 11-20 entry dicts.
const Dict32EntryCap = 20

// IsDict32Poolable reports whether d holds a 32-slot table with no external
// owner for 32-slot (11-20 entry) freelist reuse.
func (d *PyDict) IsDict32Poolable() bool {
	return d.owner == nil && len(d.indices) == 32 && cap(d.Entries) == Dict32EntryCap
}

// InitDict32Table prepares a pooled 32-slot PyDict for reuse.
// Pooled tables arrive cleared via ResetDict32ForPool.
func (d *PyDict) InitDict32Table() {
	d.mask = 31
	d.clearSlotShift()
	d.used = 0
	d.filled = 0
	d.Entries = d.Entries[:0]
}

// ResetDict32ForPool zeroes all entries and indices while retaining the 32-slot table.
// Clearing all Value slots keeps pooled slabs invisible to GODEBUG=gccheckmark=1.
func (d *PyDict) ResetDict32ForPool() {
	if arenaOwnershipActive.Load() {
		ownClear(DictVal(d))
	}
	if cap(d.Entries) > 0 {
		clear(d.Entries[:cap(d.Entries)])
		d.Entries = d.Entries[:0]
	}
	if len(d.indices) > 0 {
		clear(d.indices)
	}
	d.mask = 0
	d.used = 0
	d.filled = 0
	d.clearSlotShift()
	d.VersionTag = 0
	d.Header.Flags &^= FlagEphemeralDict | FlagEphemeralFrameDict
}

// AcquireDictTable16Hook, when set, returns a cleared 16-slot table slab:
// entries with len 0 cap Dict16EntryCap and indices with len 16. The VM
// registers a per-VM pool; val falls back to make when the hook is nil or
// reports a miss. Guarded by !MultiThreadedFlag.Load() by the provider.
var AcquireDictTable16Hook func() (entries []DictEntry, indices []byte, ok bool)

// ReleaseDictTable16Hook, when set, accepts a cleared 16-slot table slab for
// reuse. Providers must clear Value slots before retaining.
var ReleaseDictTable16Hook func(entries []DictEntry, indices []byte)

// Set inserts or updates a key-value pair in PyDict while preserving insertion order
// and keeping the first-inserted key on value updates (Python dict invariant) in a thread-safe manner.
// lockDict takes the dictionary lock when the runtime is multi-threaded.
//
// A single-threaded program never shares a dictionary between goroutines, so
// the mutex is skipped entirely: the hot loop reads globals and builtins on
// every instruction and the read/write lock shows up in profiles there.
func (d *PyDict) lockDict() bool {
	return d.lockDictSlow()
}

//go:noinline
func (d *PyDict) lockDictSlow() bool {
	if !d.IsShared() && !MultiThreadedFlag.Load() {
		return false
	}
	d.mu.Lock()
	return true
}

// rlockDict takes the dictionary read lock when the runtime is multi-threaded.
func (d *PyDict) rlockDict() bool {
	if !d.IsShared() && !MultiThreadedFlag.Load() {
		return false
	}
	d.mu.RLock()
	return true
}

func (d *PyDict) Set(key, value Value) {
	if d == nil || d.Header.Kind != KindDict {
		return
	}
	if d.Live != nil {
		d.Live.SetAttr(InternValue(key), value)
		return
	}
	locked := d.lockDict()
	old, replaced := d.setLocked(key, value)
	if locked {
		d.mu.Unlock()
	}
	if arenaOwnershipActive.Load() {
		owner := DictVal(d)
		if replaced {
			ownReplace(owner, old, value)
		} else {
			ownRetain(owner, key)
			ownRetain(owner, value)
		}
	}
}

// dictKeyEqual compares a dict entry key against a lookup key using O(1)
// pointer/inline-string fast paths before falling back to dictKeyEqualSlow.
func dictKeyEqual(a, b Value) bool {
	if a == b {
		return true
	}
	if a.ptr == &tagInlineStr && b.ptr == &tagInlineStr {
		return false
	}
	if a.ptr != nil && b.ptr != nil {
		if (a.ptr.Flags & b.ptr.Flags & FlagInterned) != 0 {
			return false
		}
		if (a.ptr == &tagInlineStr || a.ptr.Kind == KindString) &&
			(b.ptr == &tagInlineStr || b.ptr.Kind == KindString) {
			return StringEquals(a, b)
		}
	}
	return dictKeyEqualSlow(a, b)
}

//go:noinline
func dictKeyEqualSlow(a, b Value) bool {
	if a.ptr != nil && b.ptr != nil &&
		a.ptr.Kind == KindTuple && b.ptr.Kind == KindTuple &&
		a.ptr.Type == TupleType && b.ptr.Type == TupleType {
		return tupleDictKeyEqual(a, b)
	}
	return Equals(a, b)
}

//go:noinline
func tupleDictKeyEqual(a, b Value) bool {
	if a.ptr == b.ptr {
		return true
	}
	ia := (*PyTuple)(unsafe.Pointer(a.ptr)).Items
	ib := (*PyTuple)(unsafe.Pointer(b.ptr)).Items
	if len(ia) != len(ib) {
		return false
	}
	for i := range ia {
		ea, eb := ia[i], ib[i]
		if ea == eb {
			// Matches CPython PyObject_RichCompareBool: identical element
			// identity is equal inside tuple dict/set keys (even for NaN).
			continue
		}
		if ea.ptr == &tagInt64 && eb.ptr == &tagInt64 {
			return false
		}
		if ea.ptr == &tagInlineStr && eb.ptr == &tagInlineStr {
			return false
		}
		if (ea.ptr == &tagInt64 && eb.ptr == &tagBool) || (ea.ptr == &tagBool && eb.ptr == &tagInt64) {
			if ea.num != eb.num {
				return false
			}
			continue
		}
		if ea.ptr != nil && eb.ptr != nil {
			if (ea.ptr.Flags & eb.ptr.Flags & FlagInterned) != 0 {
				return false
			}
			if (ea.ptr == &tagInlineStr || ea.ptr.Kind == KindString) &&
				(eb.ptr == &tagInlineStr || eb.ptr.Kind == KindString) {
				if !StringEquals(ea, eb) {
					return false
				}
				continue
			}
		}
		if !Equals(ea, eb) {
			return false
		}
	}
	return true
}

func (d *PyDict) bumpVersionTag() {
	atomic.AddUint64(&d.VersionTag, 1)
}

func (d *PyDict) setLocked(key, value Value) (Value, bool) {
	if len(d.indices) == 0 {
		if d.Live != nil {
			d.Live.SetAttr(InternValue(key), value)
			return Value{}, false
		}
		if d.split != nil {
			if old, ok := d.setSplitLocked(key, value); ok {
				return old, true
			}
		} else {
			d.initTable(4)
		}
	}
	if d.mask == 7 && d.slotShift() == 0 {
		for i := range d.Entries {
			e := &d.Entries[i]
			if e.Active && (e.Key == key || dictKeyEqual(e.Key, key)) {
				old := e.Value
				e.Value = value
				d.bumpVersionTag()
				if d.owner != nil {
					d.owner.bumpVersion()
				}
				return old, true
			}
		}
	}

	h := HashValue(key)
	mask := d.mask
	slot := h & mask
	insertSlot := -1

	if d.slotShift() == 0 {
		for {
			raw := d.indices[slot]
			if raw == dictIndexEmpty {
				if insertSlot < 0 {
					insertSlot = int(slot)
				}
				break
			}
			if raw == dictIndexDummy {
				if insertSlot < 0 {
					insertSlot = int(slot)
				}
			} else {
				e := &d.Entries[int(raw)-dictIndexOffset]
				if e.Key == key || (e.Hash == h && e.Active && dictKeyEqual(e.Key, key)) {
					old := e.Value
					e.Value = value
					d.bumpVersionTag()
					if d.owner != nil {
						d.owner.bumpVersion()
					}
					return old, true
				}
			}
			slot = (slot + 1) & mask
		}
	} else {
		for {
			raw := d.readIndex(slot)
			if raw == dictIndexEmpty {
				if insertSlot < 0 {
					insertSlot = int(slot)
				}
				break
			}
			if raw == dictIndexDummy {
				if insertSlot < 0 {
					insertSlot = int(slot)
				}
			} else {
				e := &d.Entries[int(raw)-dictIndexOffset]
				if e.Key == key || (e.Hash == h && e.Active && dictKeyEqual(e.Key, key)) {
					old := e.Value
					e.Value = value
					d.bumpVersionTag()
					if d.owner != nil {
						d.owner.bumpVersion()
					}
					return old, true
				}
			}
			slot = (slot + 1) & mask
		}
	}

	// Inserting a new key: check if table needs resizing.
	if (int(d.filled)+1)*3 > int(d.mask+1)*2 || len(d.Entries)+dictIndexOffset >= d.maxIndexValue() {
		d.resize(int(d.used) + 1)
		mask = d.mask
		slot = h & mask
		for d.readIndex(slot) != dictIndexEmpty {
			slot = (slot + 1) & mask
		}
		insertSlot = int(slot)
	}

	entryIdx := len(d.Entries)
	d.Entries = append(d.Entries, DictEntry{
		Hash:   h,
		Active: true,
		Key:    key,
		Value:  value,
	})
	if d.readIndex(uint32(insertSlot)) == dictIndexEmpty {
		d.filled++
	}
	d.writeIndex(uint32(insertSlot), uint32(entryIdx+dictIndexOffset))
	d.used++
	d.bumpVersionTag()
	if d.owner != nil {
		d.owner.bumpVersion()
	}
	return Value{}, false
}

// putUniqueHashed inserts a key-value pair known not to be present in a freshly
// pre-sized, tombstone-free combined dict (zero equality checks, zero re-hashing).
func (d *PyDict) putUniqueHashed(key, value Value, h uint32) {
	mask := d.mask
	slot := h & mask
	if d.slotShift() == 0 {
		for d.indices[slot] != dictIndexEmpty {
			slot = (slot + 1) & mask
		}
		entryIdx := len(d.Entries)
		d.Entries = append(d.Entries, DictEntry{
			Hash:   h,
			Active: true,
			Key:    key,
			Value:  value,
		})
		d.indices[slot] = byte(entryIdx + dictIndexOffset)
	} else {
		for d.readIndex(slot) != dictIndexEmpty {
			slot = (slot + 1) & mask
		}
		entryIdx := len(d.Entries)
		d.Entries = append(d.Entries, DictEntry{
			Hash:   h,
			Active: true,
			Key:    key,
			Value:  value,
		})
		d.writeIndex(slot, uint32(entryIdx+dictIndexOffset))
	}
	d.filled++
	d.used++
	if arenaOwnershipActive.Load() {
		owner := DictVal(d)
		ownRetain(owner, key)
		ownRetain(owner, value)
	}
}

// PutNew inserts a key-value pair into a pre-sized dict (e.g. fresh parser output),
// updating in-place if the key already exists (matching Python duplicate-key semantics).
func (d *PyDict) PutNew(key, value Value) {
	d.PutNewHashed(key, value, HashValue(key))
}

// PutNewHashed inserts a key-value pair with a pre-computed hash into a pre-sized dict,
// updating in-place if the key already exists (matching Python duplicate-key semantics).
func (d *PyDict) PutNewHashed(key, value Value, h uint32) {
	old, replaced := d.putNewHashedInternal(key, value, h)
	if arenaOwnershipActive.Load() {
		owner := DictVal(d)
		if replaced {
			ownReplace(owner, old, value)
		} else {
			ownRetain(owner, key)
			ownRetain(owner, value)
		}
	}
}

func (d *PyDict) putNewHashedInternal(key, value Value, h uint32) (Value, bool) {
	if len(d.indices) == 0 {
		if d.Live != nil {
			d.Live.SetAttr(InternValue(key), value)
			return Value{}, false
		}
		if d.split != nil {
			d.promoteSplitToCombined()
		} else {
			d.initTable(4)
		}
	}
	mask := d.mask
	slot := h & mask
	if (int(d.filled)+1)*3 > int(mask+1)*2 || len(d.Entries)+dictIndexOffset >= d.maxIndexValue() {
		d.resize(int(d.used) + 1)
		mask = d.mask
		slot = h & mask
	}
	if d.slotShift() == 0 {
		for {
			raw := d.indices[slot]
			if raw == dictIndexEmpty {
				break
			}
			e := &d.Entries[int(raw)-dictIndexOffset]
			if e.Key == key || (e.Hash == h && e.Active && dictKeyEqual(e.Key, key)) {
				old := e.Value
				e.Value = value
				d.bumpVersionTag()
				if d.owner != nil {
					d.owner.bumpVersion()
				}
				return old, true
			}
			slot = (slot + 1) & mask
		}
		entryIdx := len(d.Entries)
		d.Entries = append(d.Entries, DictEntry{
			Key:    key,
			Value:  value,
			Hash:   h,
			Active: true,
		})
		d.indices[slot] = byte(entryIdx + dictIndexOffset)
	} else {
		for {
			raw := d.readIndex(slot)
			if raw == dictIndexEmpty {
				break
			}
			e := &d.Entries[int(raw)-dictIndexOffset]
			if e.Key == key || (e.Hash == h && e.Active && dictKeyEqual(e.Key, key)) {
				old := e.Value
				e.Value = value
				d.bumpVersionTag()
				if d.owner != nil {
					d.owner.bumpVersion()
				}
				return old, true
			}
			slot = (slot + 1) & mask
		}
		entryIdx := len(d.Entries)
		d.Entries = append(d.Entries, DictEntry{
			Key:    key,
			Value:  value,
			Hash:   h,
			Active: true,
		})
		d.writeIndex(slot, uint32(entryIdx+dictIndexOffset))
	}
	d.used++
	d.filled++
	d.bumpVersionTag()
	if d.owner != nil {
		d.owner.bumpVersion()
	}
	return Value{}, false
}

// InitArenaDict initializes a PyDict allocated from a slab or arena.
func InitArenaDict(d *PyDict, capHint int, entries []DictEntry) {
	d.Header = ObjectHeader{Kind: KindDict, Type: DictType}
	tableCap := uint32(8)
	for int(tableCap)*2 < capHint*3 {
		tableCap <<= 1
	}
	switch {
	case tableCap == 8:
		d.indices = make([]byte, 8)
	case tableCap == 16 && AcquireDictTable16Hook != nil && !MultiThreadedFlag.Load():
		if pooledEntries, pooledIndices, ok := AcquireDictTable16Hook(); ok &&
			cap(pooledEntries) == Dict16EntryCap && len(pooledIndices) == 16 {
			d.indices = pooledIndices
			clear(d.indices)
			d.Entries = pooledEntries[:0]
			d.mask = tableCap - 1
			d.clearSlotShift()
			d.VersionTag = 1
			return
		}
		d.indices = make([]byte, int(tableCap))
	default:
		d.indices = make([]byte, int(tableCap))
	}
	d.mask = tableCap - 1
	d.clearSlotShift()
	d.Entries = entries[:0]
	d.VersionTag = 1
}

// Get retrieves a value by key from PyDict in a thread-safe manner with 0 heap allocations.
func (d *PyDict) Get(key Value) (Value, bool) {
	if d.Live != nil {
		return d.Live.GetAttr(key)
	}
	if d.rlockDict() {
		defer d.mu.RUnlock()
	}
	return d.getLocked(key)
}

// GetWithSlot returns the value, slot index inside Entries, and whether the key was found.
// This allows inline cache revalidation in O(1) without re-hashing when dict version changes.
func (d *PyDict) GetWithSlot(key Value) (Value, int, bool) {
	if d.Live != nil {
		return d.liveGetWithSlot(key)
	}
	if d.rlockDict() {
		defer d.mu.RUnlock()
	}
	return d.getWithSlotLocked(key)
}

// GetWithSlotHint checks the cached slot index first before falling back to full lookup.
func (d *PyDict) GetWithSlotHint(key Value, slotHint int) (Value, int, bool) {
	if !d.IsShared() && !MultiThreadedFlag.Load() && d.Live == nil && d.split == nil &&
		slotHint >= 0 && slotHint < len(d.Entries) {
		e := &d.Entries[slotHint]
		if e.Active && e.Key == key {
			return e.Value, slotHint, true
		}
	}
	if d.Live != nil {
		return d.liveGetWithSlot(key)
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if len(d.Entries) == 0 {
		if sp := d.split; sp != nil {
			if slotHint >= 0 && slotHint < sp.keys.Count && (sp.keys.Keys[slotHint] == key || dictKeyEqual(sp.keys.Keys[slotHint], key)) {
				return sp.vals[slotHint], slotHint, true
			}
			if idx := d.splitLookup(key); idx >= 0 {
				return sp.vals[idx], idx, true
			}
		}
		return NoneVal(), -1, false
	}
	if slotHint >= 0 && slotHint < len(d.Entries) {
		e := &d.Entries[slotHint]
		if e.Active && dictKeyEqual(e.Key, key) {
			return e.Value, slotHint, true
		}
	}
	return d.getWithSlotLocked(key)
}

// SetWithSlotHint updates an existing dict entry at slotHint in O(1) when
// single-threaded, non-split, and non-live, falling back to Set otherwise.
// Returns the resolved slot index (or -1 if unavailable).
func (d *PyDict) SetWithSlotHint(key, value Value, slotHint int) int {
	if !d.IsShared() && !MultiThreadedFlag.Load() && d.Live == nil && d.split == nil &&
		slotHint >= 0 && slotHint < len(d.Entries) {
		e := &d.Entries[slotHint]
		if e.Active && e.Key == key {
			old := e.Value
			e.Value = value
			atomic.AddUint64(&d.VersionTag, 1)
			if d.owner != nil {
				d.owner.bumpVersion()
			}
			if arenaOwnershipActive.Load() {
				ownReplace(DictVal(d), old, value)
			}
			return slotHint
		}
	}
	d.Set(key, value)
	if _, slot, ok := d.GetWithSlotHint(key, slotHint); ok {
		return slot
	}
	return -1
}

func (d *PyDict) getWithSlotLocked(key Value) (Value, int, bool) {
	if len(d.Entries) == 0 {
		if d.Live != nil {
			return d.liveGetWithSlot(key)
		}
		if d.split != nil {
			return d.getWithSlotSplitLocked(key)
		}
		return NoneVal(), -1, false
	}
	if d.mask == 7 && d.slotShift() == 0 {
		for i := range d.Entries {
			e := &d.Entries[i]
			if e.Active && (e.Key == key || dictKeyEqual(e.Key, key)) {
				return e.Value, i, true
			}
		}
		return NoneVal(), -1, false
	}

	h := HashValue(key)
	mask := d.mask
	slot := h & mask

	if d.slotShift() == 0 {
		for {
			raw := d.indices[slot]
			if raw == dictIndexEmpty {
				return NoneVal(), -1, false
			}
			if raw >= dictIndexOffset {
				idx := int(raw) - dictIndexOffset
				e := &d.Entries[idx]
				if e.Key == key || (e.Hash == h && e.Active && dictKeyEqual(e.Key, key)) {
					return e.Value, idx, true
				}
			}
			slot = (slot + 1) & mask
		}
	}

	for {
		raw := d.readIndex(slot)
		if raw == dictIndexEmpty {
			return NoneVal(), -1, false
		}
		if raw >= dictIndexOffset {
			idx := int(raw) - dictIndexOffset
			e := &d.Entries[idx]
			if e.Key == key || (e.Hash == h && e.Active && dictKeyEqual(e.Key, key)) {
				return e.Value, idx, true
			}
		}
		slot = (slot + 1) & mask
	}
}

func (d *PyDict) getLocked(key Value) (Value, bool) {
	if len(d.Entries) == 0 {
		if d.Live != nil {
			return d.Live.GetAttr(key)
		}
		if d.split != nil {
			return d.getSplitLocked(key)
		}
		return NoneVal(), false
	}
	if d.mask == 7 && d.slotShift() == 0 {
		for i := range d.Entries {
			e := &d.Entries[i]
			if e.Active && (e.Key == key || dictKeyEqual(e.Key, key)) {
				return e.Value, true
			}
		}
		return NoneVal(), false
	}

	h := HashValue(key)
	mask := d.mask
	slot := h & mask

	if d.slotShift() == 0 {
		for {
			raw := d.indices[slot]
			if raw == dictIndexEmpty {
				return NoneVal(), false
			}
			if raw >= dictIndexOffset {
				e := &d.Entries[int(raw)-dictIndexOffset]
				if e.Key == key || (e.Hash == h && e.Active && dictKeyEqual(e.Key, key)) {
					return e.Value, true
				}
			}
			slot = (slot + 1) & mask
		}
	}

	for {
		raw := d.readIndex(slot)
		if raw == dictIndexEmpty {
			return NoneVal(), false
		}
		if raw >= dictIndexOffset {
			e := &d.Entries[int(raw)-dictIndexOffset]
			if e.Key == key || (e.Hash == h && e.Active && dictKeyEqual(e.Key, key)) {
				return e.Value, true
			}
		}
		slot = (slot + 1) & mask
	}
}

// Pop removes key from PyDict in a single hash+probe pass, returning the removed value and true if present.
func (d *PyDict) Pop(key Value) (Value, bool) {
	if d.Live != nil {
		k := InternValue(key)
		if v, ok := d.Live.GetAttr(k); ok {
			d.Live.DeleteAttr(k)
			return v, true
		}
		return NoneVal(), false
	}
	var h uint32
	var preHashed bool
	if key.IsInstance() {
		h = HashValue(key)
		preHashed = true
	}
	locked := d.lockDict()
	if len(d.Entries) == 0 {
		if d.split == nil {
			if locked {
				d.mu.Unlock()
			}
			return NoneVal(), false
		}
		if d.splitLookup(key) < 0 {
			if locked {
				d.mu.Unlock()
			}
			return NoneVal(), false
		}
		d.promoteSplitToCombined()
	}
	if !preHashed {
		h = HashValue(key)
	}
	mask := d.mask
	slot := h & mask
	var removedKey, removedValue Value
	found := false
	for {
		raw := d.readIndex(slot)
		if raw == dictIndexEmpty {
			break
		}
		if raw >= dictIndexOffset {
			e := &d.Entries[int(raw)-dictIndexOffset]
			if e.Key == key || (e.Hash == h && e.Active && dictKeyEqual(e.Key, key)) {
				removedKey = e.Key
				removedValue = e.Value
				e.Active = false
				e.Key = NoneVal()
				e.Value = NoneVal()
				d.writeIndex(slot, dictIndexDummy)
				d.used--
				d.bumpVersionTag()
				if d.owner != nil {
					d.owner.bumpVersion()
				}
				found = true
				break
			}
		}
		slot = (slot + 1) & mask
	}
	if locked {
		d.mu.Unlock()
	}
	if !found {
		return NoneVal(), false
	}
	if arenaOwnershipActive.Load() {
		owner := DictVal(d)
		ownRelease(owner, removedKey)
		ownRelease(owner, removedValue)
	}
	return removedValue, true
}

// SetDefault returns the existing value for key if present; otherwise inserts key -> defVal
// and returns defVal in a single hash+probe pass.
func (d *PyDict) SetDefault(key, defVal Value) Value {
	if d.Live != nil {
		k := InternValue(key)
		if v, ok := d.Live.GetAttr(k); ok {
			return v
		}
		d.Live.SetAttr(k, defVal)
		return defVal
	}
	var h uint32
	var preHashed bool
	if key.IsInstance() {
		h = HashValue(key)
		preHashed = true
	}
	locked := d.lockDict()
	if len(d.indices) == 0 {
		if d.split != nil {
			if idx := d.splitLookup(key); idx >= 0 {
				v := d.split.vals[idx]
				if locked {
					d.mu.Unlock()
				}
				return v
			}
			d.promoteSplitToCombined()
		} else {
			d.initTable(4)
		}
	}
	if !preHashed {
		h = HashValue(key)
	}
	mask := d.mask
	slot := h & mask
	insertSlot := -1
	if d.slotShift() == 0 {
		for {
			raw := d.indices[slot]
			if raw == dictIndexEmpty {
				if insertSlot < 0 {
					insertSlot = int(slot)
				}
				break
			}
			if raw == dictIndexDummy {
				if insertSlot < 0 {
					insertSlot = int(slot)
				}
			} else {
				e := &d.Entries[int(raw)-dictIndexOffset]
				if e.Key == key || (e.Hash == h && e.Active && dictKeyEqual(e.Key, key)) {
					v := e.Value
					if locked {
						d.mu.Unlock()
					}
					return v
				}
			}
			slot = (slot + 1) & mask
		}
	} else {
		for {
			raw := d.readIndex(slot)
			if raw == dictIndexEmpty {
				if insertSlot < 0 {
					insertSlot = int(slot)
				}
				break
			}
			if raw == dictIndexDummy {
				if insertSlot < 0 {
					insertSlot = int(slot)
				}
			} else {
				e := &d.Entries[int(raw)-dictIndexOffset]
				if e.Key == key || (e.Hash == h && e.Active && dictKeyEqual(e.Key, key)) {
					v := e.Value
					if locked {
						d.mu.Unlock()
					}
					return v
				}
			}
			slot = (slot + 1) & mask
		}
	}
	if (int(d.filled)+1)*3 > int(d.mask+1)*2 || len(d.Entries)+dictIndexOffset >= d.maxIndexValue() {
		d.resize(int(d.used) + 1)
		mask = d.mask
		slot = h & mask
		for d.readIndex(slot) != dictIndexEmpty {
			slot = (slot + 1) & mask
		}
		insertSlot = int(slot)
	}
	entryIdx := len(d.Entries)
	d.Entries = append(d.Entries, DictEntry{
		Hash:   h,
		Active: true,
		Key:    key,
		Value:  defVal,
	})
	if d.readIndex(uint32(insertSlot)) == dictIndexEmpty {
		d.filled++
	}
	d.writeIndex(uint32(insertSlot), uint32(entryIdx+dictIndexOffset))
	d.used++
	d.bumpVersionTag()
	if d.owner != nil {
		d.owner.bumpVersion()
	}
	if locked {
		d.mu.Unlock()
	}
	if arenaOwnershipActive.Load() {
		owner := DictVal(d)
		ownRetain(owner, key)
		ownRetain(owner, defVal)
	}
	return defVal
}

// Delete removes key from PyDict if present, returning true if an entry was removed in a thread-safe manner.
func (d *PyDict) Delete(key Value) bool {
	if d.Live != nil {
		return d.Live.DeleteAttr(InternValue(key))
	}
	locked := d.lockDict()
	removedKey, removedValue, removed := d.deleteLocked(key)
	if locked {
		d.mu.Unlock()
	}
	if removed && arenaOwnershipActive.Load() {
		owner := DictVal(d)
		ownRelease(owner, removedKey)
		ownRelease(owner, removedValue)
	}
	return removed
}

func (d *PyDict) deleteLocked(key Value) (Value, Value, bool) {
	if len(d.Entries) == 0 {
		if d.Live != nil {
			return Value{}, Value{}, d.Live.DeleteAttr(InternValue(key))
		}
		if d.split == nil {
			return Value{}, Value{}, false
		}
		if d.splitLookup(key) < 0 {
			return Value{}, Value{}, false
		}
		d.promoteSplitToCombined()
	}

	h := HashValue(key)
	mask := d.mask
	slot := h & mask

	for {
		raw := d.readIndex(slot)
		if raw == dictIndexEmpty {
			return Value{}, Value{}, false
		}
		if raw >= dictIndexOffset {
			e := &d.Entries[int(raw)-dictIndexOffset]
			if e.Key == key || (e.Hash == h && e.Active && dictKeyEqual(e.Key, key)) {
				removedKey := e.Key
				removedValue := e.Value
				e.Active = false
				e.Key = NoneVal()
				e.Value = NoneVal()
				d.writeIndex(slot, dictIndexDummy)
				d.used--
				d.bumpVersionTag()
				if d.owner != nil {
					d.owner.bumpVersion()
				}
				return removedKey, removedValue, true
			}
		}
		slot = (slot + 1) & mask
	}
}

// Len returns the number of active entries in PyDict in a thread-safe manner.
func (d *PyDict) Len() int {
	if d.Live != nil {
		return d.liveLen()
	}
	if d.rlockDict() {
		defer d.mu.RUnlock()
	}
	return int(d.used)
}

// Keys returns a slice of all active keys in PyDict in a thread-safe manner.
func (d *PyDict) Keys() []Value {
	if d.Live != nil {
		items := d.liveItems()
		keys := make([]Value, len(items))
		for i := range items {
			keys[i] = items[i].Key
		}
		return keys
	}
	if d.rlockDict() {
		defer d.mu.RUnlock()
	}
	if sp := d.split; sp != nil {
		keys := make([]Value, sp.keys.Count)
		copy(keys, sp.keys.Keys[:sp.keys.Count])
		return keys
	}
	keys := make([]Value, 0, d.used)
	for i := range d.Entries {
		if d.Entries[i].Active {
			keys = append(keys, d.Entries[i].Key)
		}
	}
	return keys
}

// DictVal wraps an existing *PyDict as a Value.
func DictVal(d *PyDict) Value {
	if d == nil {
		return NoneVal()
	}
	return Value{num: 0, ptr: &d.Header}
}

// Values returns a slice of all active values in PyDict in a thread-safe manner.
func (d *PyDict) Values() []Value {
	if d == nil {
		return nil
	}
	if d.Live != nil {
		items := d.liveItems()
		vals := make([]Value, len(items))
		for i := range items {
			vals[i] = items[i].Value
		}
		return vals
	}
	if d.rlockDict() {
		defer d.mu.RUnlock()
	}
	if sp := d.split; sp != nil {
		vals := make([]Value, sp.keys.Count)
		copy(vals, sp.vals[:sp.keys.Count])
		return vals
	}
	vals := make([]Value, 0, d.used)
	for i := range d.Entries {
		if d.Entries[i].Active {
			vals = append(vals, d.Entries[i].Value)
		}
	}
	return vals
}

// DictItem represents a key-value pair in PyDict.
type DictItem struct {
	Key   Value
	Value Value
}

// Items returns a slice of all active key-value pairs in PyDict in a thread-safe manner.
// ItemAt returns the idx-th live entry in insertion order without allocating a slice.
// Returns (item, nextIdx, true) on hit, or (zero, len, false) when exhausted.
func (d *PyDict) ItemAt(idx int) (DictItem, int, bool) {
	if d == nil || idx < 0 {
		return DictItem{}, 0, false
	}
	if d.Live != nil {
		items := d.liveItems()
		if idx >= len(items) {
			return DictItem{}, len(items), false
		}
		return items[idx], idx + 1, true
	}
	if d.rlockDict() {
		defer d.mu.RUnlock()
	}
	if sp := d.split; sp != nil {
		if idx >= sp.keys.Count {
			return DictItem{}, sp.keys.Count, false
		}
		return DictItem{Key: sp.keys.Keys[idx], Value: sp.vals[idx]}, idx + 1, true
	}
	for i := idx; i < len(d.Entries); i++ {
		if d.Entries[i].Active {
			return DictItem{Key: d.Entries[i].Key, Value: d.Entries[i].Value}, i + 1, true
		}
	}
	return DictItem{}, len(d.Entries), false
}

func (d *PyDict) Items() []DictItem {
	if d == nil {
		return nil
	}
	if d.Live != nil {
		return d.liveItems()
	}
	if d.rlockDict() {
		defer d.mu.RUnlock()
	}
	if sp := d.split; sp != nil {
		items := make([]DictItem, sp.keys.Count)
		for i := range sp.keys.Count {
			items[i] = DictItem{Key: sp.keys.Keys[i], Value: sp.vals[i]}
		}
		return items
	}
	items := make([]DictItem, 0, d.used)
	for i := range d.Entries {
		if d.Entries[i].Active {
			items = append(items, DictItem{Key: d.Entries[i].Key, Value: d.Entries[i].Value})
		}
	}
	return items
}

const (
	setEntryEmpty     uint8 = 0
	setEntryOccupied  uint8 = 1
	setEntryTombstone uint8 = 2
)

// setEntry is a 24-byte key-only open-addressing slot with 1 pointer-bearing field (Key.ptr).
type setEntry struct {
	Key   Value
	Hash  uint32
	State uint8
	_     [3]byte
}

// PySet represents a heap-allocated Python set backed by a flat power-of-two
// key-only open-addressing hash table.
// Header MUST be at offset 0.
type PySet struct {
	Header  ObjectHeader
	entries []setEntry
	count   int32
	used    int32
	mask    uint32
	ver     uint32
	mu      sync.Mutex
	// Attrs holds attributes set on a set/frozenset subclass instance
	// (e.g. `class S(set): __slots__ = ('_m',)`). CPython gives such
	// subclasses a __dict__/slot area; the base set/frozenset storage is
	// external, so attributes live here, mirroring PyList/PyDict/PyTuple.
	Attrs *PyDict
}

type setKeyHash struct {
	key  Value
	hash uint32
}

func setTableCap(minEntries int) int {
	if minEntries <= 5 {
		return 8
	}
	need := (minEntries*3 + 1) / 2
	cap := 8
	for cap < need {
		cap <<= 1
	}
	return cap
}

func (s *PySet) lockSet() bool {
	if !setRaceEnabled && !MultiThreadedFlag.Load() {
		return false
	}
	s.mu.Lock()
	return true
}

func (s *PySet) initTable(minEntries int) {
	cap := setTableCap(minEntries)
	s.entries = make([]setEntry, cap)
	s.mask = uint32(cap - 1)
	s.count = 0
	s.used = 0
	s.ver++
}

func (s *PySet) rehash(minEntries int) {
	cap := setTableCap(minEntries)
	newEntries := make([]setEntry, cap)
	newMask := uint32(cap - 1)
	for i := range s.entries {
		e := &s.entries[i]
		if e.State != setEntryOccupied {
			continue
		}
		h := e.Hash
		idx := h & newMask
		perturb := h
		for newEntries[idx].State != setEntryEmpty {
			perturb >>= 5
			idx = (idx*5 + 1 + perturb) & newMask
		}
		newEntries[idx] = setEntry{
			Key:   e.Key,
			Hash:  h,
			State: setEntryOccupied,
		}
	}
	s.entries = newEntries
	s.mask = newMask
	s.used = s.count
	s.ver++
}

// putUniqueHashed inserts a key known not to be present in a freshly sized,
// tombstone-free table (zero equality callbacks, zero re-hashing).
func (s *PySet) putUniqueHashed(key Value, h uint32) {
	entries := s.entries
	mask := s.mask
	idx := h & mask
	perturb := h
	for entries[idx].State != setEntryEmpty {
		perturb >>= 5
		idx = (idx*5 + 1 + perturb) & mask
	}
	entries[idx] = setEntry{
		Key:   key,
		Hash:  h,
		State: setEntryOccupied,
	}
	s.count++
	s.used++
	if arenaOwnershipActive.Load() {
		ownRetain(SetVal(s), key)
	}
}

// int64EqualFloat64 reports exact mathematical equality between int64 and float64
// across the entire 64-bit domain without losing precision above 2^53.
func int64EqualFloat64(i int64, f float64) bool {
	if math.Trunc(f) != f {
		return false
	}
	// All float64 values in [-2^63, 2^63) convert losslessly to int64.
	if f < -9223372036854775808.0 || f >= 9223372036854775808.0 {
		return false
	}
	return int64(f) == i
}

// setKeyEqualFast resolves key equality without invoking Python callbacks.
// Returns (equal, true) when resolved, or (false, false) when dictKeyEqual must be called.
func setKeyEqualFast(a, b Value) (bool, bool) {
	if a == b {
		return true, true
	}
	if a.ptr == &tagInt64 && b.ptr == &tagInt64 {
		return false, true
	}
	if a.ptr == &tagInlineStr && b.ptr == &tagInlineStr {
		return false, true
	}
	if a.ptr == &tagBool && b.ptr == &tagBool {
		return false, true
	}
	if a.ptr == &tagFloat64 && b.ptr == &tagFloat64 {
		return math.Float64frombits(a.num) == math.Float64frombits(b.num), true
	}
	if a.ptr == nil || b.ptr == nil {
		return false, true
	}
	if (a.ptr.Flags & b.ptr.Flags & FlagInterned) != 0 {
		return false, true
	}
	if (a.ptr == &tagInlineStr || a.ptr.Kind == KindString) &&
		(b.ptr == &tagInlineStr || b.ptr.Kind == KindString) {
		return StringEquals(a, b), true
	}
	if a.ptr == &tagInt64 && b.ptr == &tagBool {
		return a.num == b.num, true
	}
	if a.ptr == &tagBool && b.ptr == &tagInt64 {
		return a.num == b.num, true
	}
	if a.ptr == &tagInt64 && b.ptr == &tagFloat64 {
		return int64EqualFloat64(int64(a.num), math.Float64frombits(b.num)), true
	}
	if a.ptr == &tagFloat64 && b.ptr == &tagInt64 {
		return int64EqualFloat64(int64(b.num), math.Float64frombits(a.num)), true
	}
	if a.ptr == &tagBool && b.ptr == &tagFloat64 {
		return float64(a.num) == math.Float64frombits(b.num), true
	}
	if a.ptr == &tagFloat64 && b.ptr == &tagBool {
		return math.Float64frombits(a.num) == float64(b.num), true
	}
	if a.ptr.Kind == KindBigInt || b.ptr.Kind == KindBigInt {
		aNum := a.ptr.Kind == KindBigInt || a.ptr == &tagInt64 || a.ptr == &tagBool || a.ptr == &tagFloat64
		bNum := b.ptr.Kind == KindBigInt || b.ptr == &tagInt64 || b.ptr == &tagBool || b.ptr == &tagFloat64
		if aNum && bNum {
			return equalsStructural(a, b), true
		}
	}
	if a.ptr.Kind == KindInstance || b.ptr.Kind == KindInstance {
		if eq, handled := equalsDefaultPrimSub(a, b); handled {
			return eq, true
		}
	}
	return false, false
}

func (s *PySet) snapshotEntries() []setKeyHash {
	locked := s.lockSet()
	if s.count == 0 {
		if locked {
			s.mu.Unlock()
		}
		return nil
	}
	out := make([]setKeyHash, 0, s.count)
	for i := range s.entries {
		e := &s.entries[i]
		if e.State == setEntryOccupied {
			out = append(out, setKeyHash{key: e.Key, hash: e.Hash})
		}
	}
	if locked {
		s.mu.Unlock()
	}
	return out
}

// emptyFrozenSetSingleton is the canonical empty frozenset instance (matching CPython's singleton).
// Initialized once during initBuiltinTypes after FrozenSetType is created.
var emptyFrozenSetSingleton *PySet

func emptyFrozenSetVal() Value {
	return Value{ptr: &emptyFrozenSetSingleton.Header}
}

//go:noinline
func isFrozenSubclass(tp *PyType) bool {
	return tp != nil && tp != SetType && FrozenSetType != nil && IsSubclass(tp, FrozenSetType)
}

// isFrozen reports whether s is a frozenset or a frozenset subclass instance.
func (s *PySet) isFrozen() bool {
	tp := s.Header.Type
	return tp == FrozenSetType || (tp != SetType && isFrozenSubclass(tp))
}

// IsFrozenSet reports whether v is a frozenset or a frozenset subclass instance.
func (v Value) IsFrozenSet() bool {
	return v.ptr != nil && v.ptr.Kind == KindSet && v.AsSet().isFrozen()
}

// setAlgebraResultType returns the result type for binary set/frozenset algebra.
// Exact frozenset and frozenset subclasses always return base FrozenSetType (matching CPython);
// set and set subclasses preserve their receiver type.
func setAlgebraResultType(tp *PyType) *PyType {
	if tp == nil {
		return SetType
	}
	if tp == FrozenSetType || (tp != SetType && FrozenSetType != nil && IsSubclass(tp, FrozenSetType)) {
		return FrozenSetType
	}
	return tp
}

// NewSetVal constructs a new PySet Value.
func NewSetVal(items ...Value) Value {
	s := &PySet{
		Header: ObjectHeader{
			Kind: KindSet,
			Type: SetType,
		},
	}
	if len(items) > 0 {
		s.initTable(len(items))
		for _, item := range items {
			s.addHashed(item, HashValue(item))
		}
	}
	return Value{ptr: &s.Header}
}

// IsEmptyFrozenSetSingleton reports whether s is the canonical shared empty frozenset instance.
func (s *PySet) IsEmptyFrozenSetSingleton() bool {
	return s != nil && s == emptyFrozenSetSingleton
}

// NewUniqueEmptyFrozenSet allocates a fresh empty frozenset instance distinct from
// emptyFrozenSetSingleton, for callers (such as PyFrozenSet_New(NULL)) that populate
// the newly created frozenset via PySet_Add before exposing it.
func NewUniqueEmptyFrozenSet() Value {
	return Value{ptr: &newEmptySetFor(FrozenSetType).Header}
}

// NewFrozenSetVal constructs a new immutable frozenset Value, returning the
// canonical empty singleton when items is empty.
func NewFrozenSetVal(items ...Value) Value {
	if len(items) == 0 && emptyFrozenSetSingleton != nil {
		return emptyFrozenSetVal()
	}
	s := &PySet{
		Header: ObjectHeader{
			Kind: KindSet,
			Type: FrozenSetType,
		},
	}
	if len(items) > 0 {
		s.initTable(len(items))
		for _, item := range items {
			s.addHashed(item, HashValue(item))
		}
	}
	return Value{ptr: &s.Header}
}

// NewFrozenSetValChecked constructs a frozenset (or subclass cls) Value, raising
// TypeError on ctx if any element is unhashable.
func NewFrozenSetValChecked(ctx *ExecContext, cls *PyType, items ...Value) (Value, bool) {
	if cls == nil {
		cls = FrozenSetType
	}
	if len(items) == 0 {
		if cls == FrozenSetType && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal(), true
		}
		return Value{ptr: &newEmptySetFor(cls).Header}, true
	}
	s := newSetWithCap(cls, len(items))
	for _, item := range items {
		if exc, ok := s.AddChecked(item); !ok {
			if ctx != nil {
				ctx.Raise(exc)
			}
			return NoneVal(), false
		}
	}
	return Value{ptr: &s.Header}, true
}

// NewFrozenSetFromDict creates a new frozenset containing the keys of d.
func NewFrozenSetFromDict(d *PyDict) Value {
	if d.Len() == 0 && emptyFrozenSetSingleton != nil {
		return emptyFrozenSetVal()
	}
	if d.Live == nil && !d.IsShared() && !setRaceEnabled && !MultiThreadedFlag.Load() {
		s := &PySet{
			Header: ObjectHeader{Kind: KindSet, Type: FrozenSetType},
		}
		if d.used > 0 {
			s.initTable(int(d.used))
			if sp := d.split; sp != nil {
				sk := sp.keys
				for i := range sk.Count {
					s.putUniqueHashed(sk.Keys[i], sk.Hashes[i])
				}
			} else {
				for i := range d.Entries {
					e := &d.Entries[i]
					if e.Active {
						s.putUniqueHashed(e.Key, e.Hash)
					}
				}
			}
		}
		return Value{ptr: &s.Header}
	}
	return NewFrozenSetVal(d.Keys()...)
}

// SetVal wraps an existing *PySet into a Value.
func SetVal(s *PySet) Value {
	if s == nil {
		return NoneVal()
	}
	return Value{ptr: &s.Header}
}

// Copy returns a shallow copy of d, using a zero-probe memcpy fast path for
// tombstone-free concrete dicts and a pre-sized PutNewHashed compaction path
// when tombstones are present.
func (d *PyDict) Copy() *PyDict {
	if d.Live == nil && !d.IsShared() && !MultiThreadedFlag.Load() {
		if len(d.Entries) == 0 {
			if sp := d.split; sp != nil {
				sk := sp.keys
				if !sk.DisableSplit.Load() {
					return NewSplitDict(sk, sp.vals, 0)
				}
				var newD *PyDict
				if sk.Count <= 5 {
					newD = NewSmallDictDirect(0)
				} else {
					newD = NewDictVal(sk.Count).AsDict()
				}
				for i := range sk.Count {
					newD.PutNewHashed(sk.Keys[i], sp.vals[i], sk.Hashes[i])
				}
				return newD
			}
			return &PyDict{Header: ObjectHeader{Kind: KindDict, Type: DictType}}
		}
		if d.used == 0 {
			return &PyDict{Header: ObjectHeader{Kind: KindDict, Type: DictType}}
		}
		if d.used == d.filled && len(d.Entries) == int(d.used) && len(d.indices) > 0 {
			if d.IsSmallInline() {
				newD := NewSmallDictDirect(0)
				copy(newD.Entries[:d.used], d.Entries[:d.used])
				newD.Entries = newD.Entries[:d.used]
				copy(newD.indices, d.indices)
				newD.used = d.used
				newD.filled = d.filled
				newD.mask = d.mask
				newD.setSlotShift(d.slotShift())
				ownInitial(DictVal(newD))
				return newD
			}
			entries := make([]DictEntry, len(d.Entries), cap(d.Entries))
			copy(entries, d.Entries)
			indices := make([]byte, len(d.indices))
			copy(indices, d.indices)
			copied := &PyDict{
				Header:  ObjectHeader{Kind: KindDict, Type: DictType},
				Entries: entries,
				indices: indices,
				used:    d.used,
				filled:  d.filled,
				mask:    d.mask,
			}
			copied.setSlotShift(d.slotShift())
			ownInitial(DictVal(copied))
			return copied
		}
		var newD *PyDict
		if d.used <= 5 {
			newD = NewSmallDictDirect(0)
		} else {
			newD = NewDictVal(int(d.used)).AsDict()
		}
		for i := range d.Entries {
			e := &d.Entries[i]
			if e.Active {
				newD.PutNewHashed(e.Key, e.Value, e.Hash)
			}
		}
		return newD
	}
	newD := NewDictVal(d.Len()).AsDict()
	d.ForEachActive(func(k, v Value) bool {
		newD.Set(k, v)
		return true
	})
	return newD
}

// UpdateFromDict copies all active entries from other into d, using a pre-sized
// PutNewHashed fast path for concrete single-threaded non-live dicts.
func (d *PyDict) UpdateFromDict(other *PyDict) {
	if d == nil || other == nil || other == d {
		return
	}
	// A C-extension subclass of dict (KindNative) is not laid out as a Go
	// PyDict; touching its fields here would corrupt memory or SIGSEGV.
	if d.Header.Kind != KindDict || other.Header.Kind != KindDict {
		return
	}
	if d.Live == nil && other.Live == nil && !d.IsShared() && !other.IsShared() && !MultiThreadedFlag.Load() {
		if other.used == 0 {
			return
		}
		if d.split != nil {
			d.promoteSplitToCombined()
		}
		need := int(d.used) + int(other.used)
		if len(d.indices) == 0 {
			d.initTable(max(4, need))
		} else if d.used != d.filled || (int(d.filled)+int(other.used))*3 > int(d.mask+1)*2 || len(d.Entries)+int(other.used)+dictIndexOffset >= d.maxIndexValue() {
			// Resizing compacts away any tombstones so PutNewHashed is safe.
			d.resize(need)
		}
		if osp := other.split; osp != nil {
			sk := osp.keys
			for i := range sk.Count {
				d.PutNewHashed(sk.Keys[i], osp.vals[i], sk.Hashes[i])
			}
			return
		}
		for i := range other.Entries {
			e := &other.Entries[i]
			if e.Active {
				d.PutNewHashed(e.Key, e.Value, e.Hash)
			}
		}
		return
	}
	other.ForEachActive(func(k, v Value) bool {
		d.Set(k, v)
		return true
	})
}

// NewSetFromDict creates a new PySet containing the keys of d, using a pre-sized
// putUniqueHashed fast path for concrete single-threaded non-live dicts.
func NewSetFromDict(d *PyDict) Value {
	if d.Live == nil && !d.IsShared() && !setRaceEnabled && !MultiThreadedFlag.Load() {
		s := &PySet{
			Header: ObjectHeader{Kind: KindSet, Type: SetType},
		}
		if d.used > 0 {
			s.initTable(int(d.used))
			if sp := d.split; sp != nil {
				sk := sp.keys
				for i := range sk.Count {
					s.putUniqueHashed(sk.Keys[i], sk.Hashes[i])
				}
			} else {
				for i := range d.Entries {
					e := &d.Entries[i]
					if e.Active {
						s.putUniqueHashed(e.Key, e.Hash)
					}
				}
			}
		}
		return Value{ptr: &s.Header}
	}
	return NewSetVal(d.Keys()...)
}

func newEmptySetFor(tp *PyType) *PySet {
	if tp == nil {
		tp = SetType
	}
	return &PySet{
		Header: ObjectHeader{Kind: KindSet, Type: tp},
	}
}

func newSetWithCap(tp *PyType, n int) *PySet {
	s := newEmptySetFor(tp)
	if n > 0 {
		s.initTable(n)
	}
	return s
}

// Copy returns a shallow copy of s, using a zero-probe memmove fast path when
// tombstone-free (safe under s.mu in both single-threaded and multi-threaded/-race modes)
// and a pre-sized putUniqueHashed compaction path when tombstones are present.
func (s *PySet) Copy() *PySet {
	return s.CopyWithType(s.Header.Type)
}

// CopyWithType returns a shallow copy of s with Header.Type set to tp.
func (s *PySet) CopyWithType(tp *PyType) *PySet {
	if tp == nil {
		tp = SetType
	}
	locked := s.lockSet()
	if s.count == 0 {
		if locked {
			s.mu.Unlock()
		}
		return newEmptySetFor(tp)
	}
	if s.count == s.used && len(s.entries) > 0 {
		dst := make([]setEntry, len(s.entries))
		copy(dst, s.entries)
		out := &PySet{
			Header:  ObjectHeader{Kind: KindSet, Type: tp},
			entries: dst,
			count:   s.count,
			used:    s.used,
			mask:    s.mask,
		}
		if locked {
			s.mu.Unlock()
		}
		ownInitial(SetVal(out))
		return out
	}
	out := newSetWithCap(tp, int(s.count))
	entries := s.entries
	for i := range entries {
		e := &entries[i]
		if e.State == setEntryOccupied {
			out.putUniqueHashed(e.Key, e.Hash)
		}
	}
	if locked {
		s.mu.Unlock()
	}
	return out
}

// Add adds an element to the set.
func (s *PySet) Add(v Value) {
	s.addValue(v)
}

func (s *PySet) addValue(v Value) {
	s.addHashed(v, HashValue(v))
}

func (s *PySet) addHashed(v Value, h uint32) {
	locked := s.lockSet()
	for {
		if len(s.entries) == 0 {
			s.initTable(1)
		}
		entries := s.entries
		mask := s.mask
		idx := h & mask
		perturb := h
		firstTombstone := -1
		restarted := false
		for {
			e := &entries[idx]
			switch e.State {
			case setEntryEmpty:
				if firstTombstone >= 0 {
					entries[firstTombstone] = setEntry{
						Key:   v,
						Hash:  h,
						State: setEntryOccupied,
					}
					s.count++
					s.ver++
					if locked {
						s.mu.Unlock()
					}
					if arenaOwnershipActive.Load() {
						ownRetain(SetVal(s), v)
					}
					return
				}
				if (int(s.used)+1)*3 > len(entries)*2 {
					s.rehash(int(s.count) + 1)
					restarted = true
					break
				}
				entries[idx] = setEntry{
					Key:   v,
					Hash:  h,
					State: setEntryOccupied,
				}
				s.count++
				s.used++
				s.ver++
				if locked {
					s.mu.Unlock()
				}
				if arenaOwnershipActive.Load() {
					ownRetain(SetVal(s), v)
				}
				return
			case setEntryTombstone:
				if firstTombstone < 0 {
					firstTombstone = int(idx)
				}
			case setEntryOccupied:
				if e.Key == v {
					if locked {
						s.mu.Unlock()
					}
					return
				}
				if e.Hash == h {
					eq, resolved := setKeyEqualFast(e.Key, v)
					if !resolved {
						ver := s.ver
						candKey := e.Key
						if locked {
							s.mu.Unlock()
						}
						eq = dictKeyEqual(candKey, v)
						if locked {
							s.mu.Lock()
						}
						if eq {
							if locked {
								s.mu.Unlock()
							}
							return
						}
						if s.ver != ver {
							restarted = true
							break
						}
					} else if eq {
						if locked {
							s.mu.Unlock()
						}
						return
					}
				}
			}
			if restarted {
				break
			}
			perturb >>= 5
			idx = (idx*5 + 1 + perturb) & mask
		}
	}
}

// Reserve pre-sizes a PySet to hold at least n additional elements in one allocation.
func (s *PySet) Reserve(n int) {
	if n > 0 {
		s.reserveImpl(n)
	}
}

func (s *PySet) reserveImpl(n int) {
	locked := s.lockSet()
	if len(s.entries) == 0 {
		s.initTable(n)
	} else if (int(s.used)+n)*3 > len(s.entries)*2 {
		s.rehash(int(s.count) + n)
	}
	if locked {
		s.mu.Unlock()
	}
}

// ForEach invokes fn for each element in the set until fn returns false.
func (s *PySet) ForEach(fn func(key Value) bool) {
	if s == nil {
		return
	}
	if setRaceEnabled || MultiThreadedFlag.Load() {
		for _, item := range s.snapshotEntries() {
			if !fn(item.key) {
				return
			}
		}
		return
	}
	for i := range s.entries {
		e := &s.entries[i]
		if e.State == setEntryOccupied {
			if !fn(e.Key) {
				return
			}
		}
	}
}

// IsUnhashableValue reports whether v contains an unhashable type name.
func IsUnhashableValue(v Value) (string, bool) {
	return isUnhashableValue(v)
}

func isUnhashableValue(v Value) (string, bool) {
	if v.ptr == nil || v.ptr == &tagInt64 || v.ptr == &tagBool || v.ptr == &tagFloat64 ||
		v.ptr == &tagInlineStr || v.ptr == &tagNone {
		return "", false
	}
	switch v.ptr.Kind {
	case KindString, KindBigInt, KindComplex, KindBytes, KindRange, KindHeapRange:
		return "", false
	case KindList, KindDict, KindByteArray:
		tp := v.Type()
		if tp != nil {
			if tp.dunderHash.ptr != nil && !tp.dunderHash.IsNone() {
				return "", false
			}
			return tp.Name, true
		}
		return v.Kind().String(), true
	case KindSet:
		tp := v.Type()
		if v.AsSet().isFrozen() {
			if tp != nil && tp.dunderHash.ptr != nil && tp.dunderHash.IsNone() {
				return tp.Name, true
			}
			return "", false
		}
		if tp != nil {
			if tp.dunderHash.ptr != nil && !tp.dunderHash.IsNone() {
				return "", false
			}
			return tp.Name, true
		}
		return v.Kind().String(), true
	case KindTuple:
		tp := v.ptr.Type
		if tp == nil || tp == TupleType || tp.dunderHash.ptr == nil {
			for _, it := range v.AsTuple().Items {
				if name, bad := isUnhashableValue(it); bad {
					return name, true
				}
			}
			return "", false
		}
	}
	if tp := v.Type(); tp != nil && tp.dunderHash.ptr != nil && tp.dunderHash.IsNone() {
		return tp.Name, true
	}
	return "", false
}

// AddChecked adds v to the set, returning an error exception Value if v is unhashable.
func (s *PySet) AddChecked(v Value) (Value, bool) {
	if badType, bad := isUnhashableValue(v); bad {
		return NewTypeError("unhashable type: '" + badType + "'"), false
	}
	s.Add(v)
	return Value{}, true
}

// Contains reports whether v is an element of the set.
func (s *PySet) Contains(v Value) bool {
	return s.containsValue(v)
}

func (s *PySet) containsValue(v Value) bool {
	return s.containsHashed(v, HashValue(v))
}

func (s *PySet) containsHashed(v Value, h uint32) bool {
	if s == nil {
		return false
	}
	locked := s.lockSet()
probe:
	for {
		if s.count == 0 || len(s.entries) == 0 {
			if locked {
				s.mu.Unlock()
			}
			return false
		}
		entries := s.entries
		mask := s.mask
		idx := h & mask
		perturb := h
		for {
			e := &entries[idx]
			if e.State == setEntryEmpty {
				if locked {
					s.mu.Unlock()
				}
				return false
			}
			if e.State == setEntryOccupied {
				if e.Key == v {
					if locked {
						s.mu.Unlock()
					}
					return true
				}
				if e.Hash == h {
					eq, resolved := setKeyEqualFast(e.Key, v)
					if !resolved {
						ver := s.ver
						candKey := e.Key
						if locked {
							s.mu.Unlock()
						}
						eq = dictKeyEqual(candKey, v)
						if locked {
							s.mu.Lock()
						}
						if eq {
							if locked {
								s.mu.Unlock()
							}
							return true
						}
						if s.ver != ver {
							continue probe
						}
					} else if eq {
						if locked {
							s.mu.Unlock()
						}
						return true
					}
				}
			}
			perturb >>= 5
			idx = (idx*5 + 1 + perturb) & mask
		}
	}
}

// Len returns the count of elements in the set.
func (s *PySet) Len() int {
	if !setRaceEnabled && !MultiThreadedFlag.Load() {
		return int(s.count)
	}
	return s.lenLocked()
}

//go:noinline
func (s *PySet) lenLocked() int {
	s.mu.Lock()
	n := int(s.count)
	s.mu.Unlock()
	return n
}

// Items returns a slice of all elements in the set.
func (s *PySet) Items() []Value {
	return s.itemsImpl()
}

func (s *PySet) itemsImpl() []Value {
	locked := s.lockSet()
	if s.count == 0 {
		if locked {
			s.mu.Unlock()
		}
		return nil
	}
	out := make([]Value, 0, s.count)
	for i := range s.entries {
		e := &s.entries[i]
		if e.State == setEntryOccupied {
			out = append(out, e.Key)
		}
	}
	if locked {
		s.mu.Unlock()
	}
	return out
}

// Union returns a new set containing all elements from both s and other,
// preserving the receiver's type (base frozenset for frozenset subclasses).
func (s *PySet) Union(other *PySet) Value {
	resType := setAlgebraResultType(s.Header.Type)
	if other == nil || other == s {
		if resType == FrozenSetType && s.Len() == 0 && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal()
		}
		return Value{ptr: &s.CopyWithType(resType).Header}
	}
	if setRaceEnabled || MultiThreadedFlag.Load() {
		sItems := s.snapshotEntries()
		oItems := other.snapshotEntries()
		if len(sItems)+len(oItems) == 0 && resType == FrozenSetType && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal()
		}
		res := newSetWithCap(resType, len(sItems)+len(oItems))
		for _, it := range sItems {
			res.putUniqueHashed(it.key, it.hash)
		}
		for _, it := range oItems {
			res.addHashed(it.key, it.hash)
		}
		return Value{ptr: &res.Header}
	}
	if other.count == 0 {
		if resType == FrozenSetType && s.count == 0 && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal()
		}
		return Value{ptr: &s.CopyWithType(resType).Header}
	}
	if s.count == 0 {
		out := other.CopyWithType(resType)
		return Value{ptr: &out.Header}
	}
	large, small := s, other
	if other.count > s.count {
		large, small = other, s
	}
	var stackIdx [256]uint32
	missing := stackIdx[:0]
	for i := range small.entries {
		e := &small.entries[i]
		if e.State == setEntryOccupied && !large.containsHashed(e.Key, e.Hash) {
			missing = append(missing, uint32(i))
		}
	}
	if len(missing) == 0 {
		out := large.CopyWithType(resType)
		return Value{ptr: &out.Header}
	}
	total := int(large.count) + len(missing)
	if large.used == large.count && len(large.entries) > 0 && total*3 <= len(large.entries)*2 {
		entries := make([]setEntry, len(large.entries))
		copy(entries, large.entries)
		res := &PySet{
			Header:  ObjectHeader{Kind: KindSet, Type: resType},
			entries: entries,
			count:   large.count,
			used:    large.used,
			mask:    large.mask,
		}
		for _, idx := range missing {
			e := &small.entries[idx]
			res.putUniqueHashed(e.Key, e.Hash)
		}
		return Value{ptr: &res.Header}
	}
	res := newSetWithCap(resType, total)
	for i := range large.entries {
		e := &large.entries[i]
		if e.State == setEntryOccupied {
			res.putUniqueHashed(e.Key, e.Hash)
		}
	}
	for _, idx := range missing {
		e := &small.entries[idx]
		res.putUniqueHashed(e.Key, e.Hash)
	}
	return Value{ptr: &res.Header}
}

// Intersection returns a new set containing elements present in both s and other,
// always iterating the smaller set and probing the larger set.
func (s *PySet) Intersection(other *PySet) Value {
	resType := setAlgebraResultType(s.Header.Type)
	emptyResult := func() Value {
		if resType == FrozenSetType && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal()
		}
		return Value{ptr: &newEmptySetFor(resType).Header}
	}
	if other == s {
		if resType == FrozenSetType && s.Len() == 0 && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal()
		}
		return Value{ptr: &s.CopyWithType(resType).Header}
	}
	if other == nil {
		return emptyResult()
	}
	if setRaceEnabled || MultiThreadedFlag.Load() {
		sItems := s.snapshotEntries()
		if len(sItems) == 0 {
			return emptyResult()
		}
		res := newSetWithCap(resType, len(sItems))
		for _, it := range sItems {
			if other.containsHashed(it.key, it.hash) {
				res.putUniqueHashed(it.key, it.hash)
			}
		}
		if res.count == 0 && resType == FrozenSetType && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal()
		}
		return Value{ptr: &res.Header}
	}
	if s.count == 0 || other.count == 0 {
		return emptyResult()
	}
	small, large := s, other
	if other.count < s.count {
		small, large = other, s
	}
	var stackIdx [256]uint32
	hits := stackIdx[:0]
	for i := range small.entries {
		e := &small.entries[i]
		if e.State == setEntryOccupied && large.containsHashed(e.Key, e.Hash) {
			hits = append(hits, uint32(i))
		}
	}
	if len(hits) == 0 {
		return emptyResult()
	}
	res := newSetWithCap(resType, len(hits))
	for _, idx := range hits {
		e := &small.entries[idx]
		res.putUniqueHashed(e.Key, e.Hash)
	}
	return Value{ptr: &res.Header}
}

// SymmetricDifference returns a new set with elements in either s or other, but not both.
func (s *PySet) SymmetricDifference(other *PySet) Value {
	resType := setAlgebraResultType(s.Header.Type)
	emptyResult := func() Value {
		if resType == FrozenSetType && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal()
		}
		return Value{ptr: &newEmptySetFor(resType).Header}
	}
	if other == nil {
		if resType == FrozenSetType && s.Len() == 0 && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal()
		}
		return Value{ptr: &s.CopyWithType(resType).Header}
	}
	if other == s {
		return emptyResult()
	}
	if setRaceEnabled || MultiThreadedFlag.Load() {
		sItems := s.snapshotEntries()
		oItems := other.snapshotEntries()
		res := newSetWithCap(resType, len(sItems)+len(oItems))
		for _, it := range sItems {
			if !other.containsHashed(it.key, it.hash) {
				res.putUniqueHashed(it.key, it.hash)
			}
		}
		for _, it := range oItems {
			if !s.containsHashed(it.key, it.hash) {
				res.addHashed(it.key, it.hash)
			}
		}
		if res.count == 0 && resType == FrozenSetType && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal()
		}
		return Value{ptr: &res.Header}
	}
	if other.count == 0 {
		if resType == FrozenSetType && s.count == 0 && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal()
		}
		return Value{ptr: &s.CopyWithType(resType).Header}
	}
	if s.count == 0 {
		out := other.CopyWithType(resType)
		return Value{ptr: &out.Header}
	}
	res := newSetWithCap(resType, int(s.count+other.count))
	for i := range s.entries {
		e := &s.entries[i]
		if e.State == setEntryOccupied && !other.containsHashed(e.Key, e.Hash) {
			res.putUniqueHashed(e.Key, e.Hash)
		}
	}
	for i := range other.entries {
		e := &other.entries[i]
		if e.State == setEntryOccupied && !s.containsHashed(e.Key, e.Hash) {
			res.putUniqueHashed(e.Key, e.Hash)
		}
	}
	if res.count == 0 && resType == FrozenSetType && emptyFrozenSetSingleton != nil {
		return emptyFrozenSetVal()
	}
	return Value{ptr: &res.Header}
}

// Remove removes v from the set. Returns true if present.
func (s *PySet) Remove(v Value) bool {
	return s.removeValue(v)
}

func (s *PySet) removeValue(v Value) bool {
	return s.deleteHashed(v, HashValue(v))
}

// Discard removes v from the set if present.
func (s *PySet) Discard(v Value) {
	s.removeValue(v)
}

func (s *PySet) deleteHashed(v Value, h uint32) bool {
	locked := s.lockSet()
probe:
	for {
		if s.count == 0 || len(s.entries) == 0 {
			if locked {
				s.mu.Unlock()
			}
			return false
		}
		entries := s.entries
		mask := s.mask
		idx := h & mask
		perturb := h
		for {
			e := &entries[idx]
			if e.State == setEntryEmpty {
				if locked {
					s.mu.Unlock()
				}
				return false
			}
			if e.State == setEntryOccupied {
				if e.Key == v {
					removed := e.Key
					e.Key = Value{}
					e.Hash = 0
					e.State = setEntryTombstone
					s.count--
					s.ver++
					if locked {
						s.mu.Unlock()
					}
					if arenaOwnershipActive.Load() {
						ownRelease(SetVal(s), removed)
					}
					return true
				}
				if e.Hash == h {
					eq, resolved := setKeyEqualFast(e.Key, v)
					if !resolved {
						ver := s.ver
						candKey := e.Key
						if locked {
							s.mu.Unlock()
						}
						eq = dictKeyEqual(candKey, v)
						if locked {
							s.mu.Lock()
						}
						if s.ver != ver {
							continue probe
						}
						if eq {
							removed := e.Key
							e.Key = Value{}
							e.Hash = 0
							e.State = setEntryTombstone
							s.count--
							s.ver++
							if locked {
								s.mu.Unlock()
							}
							if arenaOwnershipActive.Load() {
								ownRelease(SetVal(s), removed)
							}
							return true
						}
					} else if eq {
						removed := e.Key
						e.Key = Value{}
						e.Hash = 0
						e.State = setEntryTombstone
						s.count--
						s.ver++
						if locked {
							s.mu.Unlock()
						}
						if arenaOwnershipActive.Load() {
							ownRelease(SetVal(s), removed)
						}
						return true
					}
				}
			}
			perturb >>= 5
			idx = (idx*5 + 1 + perturb) & mask
		}
	}
}

// Clear removes all elements from the set, zeroing all slots for GC.
func (s *PySet) Clear() {
	s.clearImpl()
}

func (s *PySet) clearImpl() {
	locked := s.lockSet()
	if len(s.entries) > 64 {
		s.entries = nil
		s.mask = 0
	} else if len(s.entries) > 0 {
		clear(s.entries)
	}
	s.count = 0
	s.used = 0
	s.ver++
	if locked {
		s.mu.Unlock()
	}
	if arenaOwnershipActive.Load() {
		ownClear(SetVal(s))
	}
}

// Pop removes and returns an arbitrary element from the set without allocating.
func (s *PySet) Pop() (Value, bool) {
	locked := s.lockSet()
	if s.count == 0 || len(s.entries) == 0 {
		if locked {
			s.mu.Unlock()
		}
		return NoneVal(), false
	}
	entries := s.entries
	mask := s.mask
	start := s.ver & mask
	for step := range entries {
		idx := (start + uint32(step)) & mask
		e := &entries[idx]
		if e.State == setEntryOccupied {
			k := e.Key
			e.Key = Value{}
			e.Hash = 0
			e.State = setEntryTombstone
			s.count--
			s.ver++
			if locked {
				s.mu.Unlock()
			}
			if arenaOwnershipActive.Load() {
				ownRelease(SetVal(s), k)
			}
			return k, true
		}
	}
	if locked {
		s.mu.Unlock()
	}
	return NoneVal(), false
}

// Difference returns a new set with elements in s that are not in other.
func (s *PySet) Difference(other *PySet) Value {
	resType := setAlgebraResultType(s.Header.Type)
	emptyResult := func() Value {
		if resType == FrozenSetType && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal()
		}
		return Value{ptr: &newEmptySetFor(resType).Header}
	}
	if other == nil {
		if resType == FrozenSetType && s.Len() == 0 && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal()
		}
		return Value{ptr: &s.CopyWithType(resType).Header}
	}
	if other == s {
		return emptyResult()
	}
	if setRaceEnabled || MultiThreadedFlag.Load() {
		sItems := s.snapshotEntries()
		if len(sItems) == 0 {
			return emptyResult()
		}
		res := newSetWithCap(resType, len(sItems))
		for _, it := range sItems {
			if !other.containsHashed(it.key, it.hash) {
				res.putUniqueHashed(it.key, it.hash)
			}
		}
		if res.count == 0 && resType == FrozenSetType && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal()
		}
		return Value{ptr: &res.Header}
	}
	if other.count == 0 {
		if resType == FrozenSetType && s.count == 0 && emptyFrozenSetSingleton != nil {
			return emptyFrozenSetVal()
		}
		return Value{ptr: &s.CopyWithType(resType).Header}
	}
	if s.count == 0 {
		return emptyResult()
	}
	var stackIdx [256]uint32
	hits := stackIdx[:0]
	for i := range s.entries {
		e := &s.entries[i]
		if e.State == setEntryOccupied && !other.containsHashed(e.Key, e.Hash) {
			hits = append(hits, uint32(i))
		}
	}
	if len(hits) == 0 {
		return emptyResult()
	}
	res := newSetWithCap(resType, len(hits))
	for _, idx := range hits {
		e := &s.entries[idx]
		res.putUniqueHashed(e.Key, e.Hash)
	}
	return Value{ptr: &res.Header}
}

// IsSubset reports whether every element in s is in other.
func (s *PySet) IsSubset(other *PySet) bool {
	if other == s {
		return true
	}
	if other == nil {
		return s.Len() == 0
	}
	if setRaceEnabled || MultiThreadedFlag.Load() {
		sItems := s.snapshotEntries()
		if len(sItems) == 0 {
			return true
		}
		if len(sItems) > other.Len() {
			return false
		}
		for _, it := range sItems {
			if !other.containsHashed(it.key, it.hash) {
				return false
			}
		}
		return true
	}
	if s.count > other.count {
		return false
	}
	if s.count == 0 {
		return true
	}
	for i := range s.entries {
		e := &s.entries[i]
		if e.State == setEntryOccupied && !other.containsHashed(e.Key, e.Hash) {
			return false
		}
	}
	return true
}

// IsSuperset reports whether every element in other is in s.
func (s *PySet) IsSuperset(other *PySet) bool {
	if other == nil || other == s {
		return true
	}
	return other.IsSubset(s)
}

// IsDisjoint reports whether s and other have no elements in common,
// always iterating the smaller set and probing the larger set.
func (s *PySet) IsDisjoint(other *PySet) bool {
	if other == s {
		return s.Len() == 0
	}
	if other == nil {
		return true
	}
	if setRaceEnabled || MultiThreadedFlag.Load() {
		sItems := s.snapshotEntries()
		if len(sItems) == 0 {
			return true
		}
		for _, it := range sItems {
			if other.containsHashed(it.key, it.hash) {
				return false
			}
		}
		return true
	}
	if s.count == 0 || other.count == 0 {
		return true
	}
	small, large := s, other
	if other.count < s.count {
		small, large = other, s
	}
	for i := range small.entries {
		e := &small.entries[i]
		if e.State == setEntryOccupied && large.containsHashed(e.Key, e.Hash) {
			return false
		}
	}
	return true
}

// UpdateFromSet adds all elements of other into s without intermediate allocation.
func (s *PySet) UpdateFromSet(other *PySet) {
	if other == nil || other == s {
		return
	}
	if setRaceEnabled || MultiThreadedFlag.Load() {
		oItems := other.snapshotEntries()
		if len(oItems) == 0 {
			return
		}
		if s.Len() == 0 {
			s.Reserve(len(oItems))
		}
		for _, it := range oItems {
			s.addHashed(it.key, it.hash)
		}
		return
	}
	if other.count == 0 {
		return
	}
	if s.count == 0 {
		s.Reserve(int(other.count))
	}
	for i := range other.entries {
		e := &other.entries[i]
		if e.State == setEntryOccupied {
			s.addHashed(e.Key, e.Hash)
		}
	}
}

// DifferenceUpdateFromSet removes all elements of other from s in place.
func (s *PySet) DifferenceUpdateFromSet(other *PySet) {
	if other == nil {
		return
	}
	if other == s {
		s.Clear()
		return
	}
	if setRaceEnabled || MultiThreadedFlag.Load() {
		oItems := other.snapshotEntries()
		for _, it := range oItems {
			s.deleteHashed(it.key, it.hash)
		}
		return
	}
	if s.count == 0 || other.count == 0 {
		return
	}
	if other.count <= s.count {
		for i := range other.entries {
			e := &other.entries[i]
			if e.State == setEntryOccupied {
				s.deleteHashed(e.Key, e.Hash)
			}
		}
		return
	}
	for i := range s.entries {
		e := &s.entries[i]
		if e.State == setEntryOccupied && other.containsHashed(e.Key, e.Hash) {
			e.Key = Value{}
			e.Hash = 0
			e.State = setEntryTombstone
			s.count--
			s.ver++
		}
	}
}

// IntersectionUpdateFromSet keeps only elements of s that are also in other.
func (s *PySet) IntersectionUpdateFromSet(other *PySet) {
	if other == s {
		return
	}
	if other == nil {
		s.Clear()
		return
	}
	if setRaceEnabled || MultiThreadedFlag.Load() {
		if other.Len() == 0 {
			s.Clear()
			return
		}
		sItems := s.snapshotEntries()
		for _, it := range sItems {
			if !other.containsHashed(it.key, it.hash) {
				s.deleteHashed(it.key, it.hash)
			}
		}
		return
	}
	if other.count == 0 {
		s.Clear()
		return
	}
	if s.count == 0 {
		return
	}
	for i := range s.entries {
		e := &s.entries[i]
		if e.State == setEntryOccupied && !other.containsHashed(e.Key, e.Hash) {
			e.Key = Value{}
			e.Hash = 0
			e.State = setEntryTombstone
			s.count--
			s.ver++
		}
	}
}

// SymmetricDifferenceUpdateFromSet updates s to the symmetric difference of s and other.
func (s *PySet) SymmetricDifferenceUpdateFromSet(other *PySet) {
	if other == nil {
		return
	}
	if other == s {
		s.Clear()
		return
	}
	if setRaceEnabled || MultiThreadedFlag.Load() {
		oItems := other.snapshotEntries()
		for _, it := range oItems {
			if s.containsHashed(it.key, it.hash) {
				s.deleteHashed(it.key, it.hash)
			} else {
				s.addHashed(it.key, it.hash)
			}
		}
		return
	}
	if other.count == 0 {
		return
	}
	for i := range other.entries {
		e := &other.entries[i]
		if e.State != setEntryOccupied {
			continue
		}
		if s.containsHashed(e.Key, e.Hash) {
			s.deleteHashed(e.Key, e.Hash)
		} else {
			s.addHashed(e.Key, e.Hash)
		}
	}
}

// PyExceptionGroup represents a PEP 654 ExceptionGroup / BaseExceptionGroup.
type PyExceptionGroup struct {
	Header     ObjectHeader
	Message    string
	Exceptions []Value
}

// NewExceptionGroupVal constructs a new PyExceptionGroup Value.
func NewExceptionGroupVal(cls *PyType, msg string, excs []Value) Value {
	if cls == nil {
		cls = ExceptionGroupType
	}
	eg := &PyExceptionGroup{
		Header: ObjectHeader{
			Kind: KindExceptionGroup,
			Type: cls,
		},
		Message:    msg,
		Exceptions: excs,
	}
	return Value{ptr: &eg.Header}
}

// Split partitions the exception group according to matching condition against targetType.
// Returns (matchingGroup, restGroup).
func (eg *PyExceptionGroup) Split(targetType *PyType) (Value, Value) {
	return eg.SplitFunc(func(exc Value) (bool, bool) {
		if targetType == nil {
			return false, true
		}
		if exc.IsType() {
			return IsSubclass(exc.AsType(), targetType), true
		}
		if exc.ptr != nil && exc.Type() != nil {
			return IsSubclass(exc.Type(), targetType), true
		}
		return false, true
	})
}

// deriveGroupType returns ExceptionGroupType when all exceptions are Exception
// subclasses and the source group is BaseExceptionGroupType; otherwise preserves cls.
func deriveGroupType(cls *PyType, excs []Value) *PyType {
	if cls == BaseExceptionGroupType {
		allExc := true
		for _, e := range excs {
			if e.ptr == nil || e.Type() == nil || !IsSubclass(e.Type(), ExceptionType) {
				allExc = false
				break
			}
		}
		if allExc {
			return ExceptionGroupType
		}
	}
	return cls
}

// SplitFunc recursively partitions the exception group using pred(exc) -> (matched, ok).
// If pred returns ok=false (an exception was raised), SplitFunc aborts and returns (None, None).
func (eg *PyExceptionGroup) SplitFunc(pred func(Value) (bool, bool)) (Value, Value) {
	var matches []Value
	var rest []Value
	for _, exc := range eg.Exceptions {
		matched, ok := pred(exc)
		if !ok {
			return NoneVal(), NoneVal()
		}
		if matched {
			matches = append(matches, exc)
			continue
		}
		if exc.IsExceptionGroup() {
			subMatch, subRest := exc.AsExceptionGroup().SplitFunc(pred)
			if !subMatch.IsNone() {
				matches = append(matches, subMatch)
			}
			if !subRest.IsNone() {
				rest = append(rest, subRest)
			}
		} else {
			rest = append(rest, exc)
		}
	}
	var matchVal Value
	if len(matches) > 0 {
		matchVal = NewExceptionGroupVal(deriveGroupType(eg.Header.Type, matches), eg.Message, matches)
	} else {
		matchVal = NoneVal()
	}
	var restVal Value
	if len(rest) > 0 {
		restVal = NewExceptionGroupVal(deriveGroupType(eg.Header.Type, rest), eg.Message, rest)
	} else {
		restVal = NoneVal()
	}
	return matchVal, restVal
}

// PyTypeVar represents a PEP 484 / PEP 695 type variable.
type PyTypeVar struct {
	Header              ObjectHeader
	Name                string
	Bound               Value
	Constraints         []Value
	Default             Value
	Covariant           bool
	Contravariant       bool
	InferVariance       bool
	Module              string
	EvaluateBound       Value
	EvaluateConstraints Value
	EvaluateDefault     Value
}

func NewTypeVarVal(name string, bound Value) Value {
	tv := &PyTypeVar{
		Header: ObjectHeader{
			Kind: KindNative,
			Type: TypeVarType,
		},
		Name:  name,
		Bound: bound,
	}
	return Value{ptr: &tv.Header}
}

// PyTypeVarTuple represents a PEP 646 TypeVarTuple.
type PyTypeVarTuple struct {
	Header  ObjectHeader
	Name    string
	Default Value
	Module  string
}

func NewTypeVarTupleVal(name string) Value {
	tvt := &PyTypeVarTuple{
		Header: ObjectHeader{
			Kind: KindNative,
			Type: TypeVarTupleType,
		},
		Name: name,
	}
	return Value{ptr: &tvt.Header}
}

// PyParamSpec represents a PEP 612 ParamSpec.
type PyParamSpec struct {
	Header        ObjectHeader
	Name          string
	Bound         Value
	Default       Value
	Covariant     bool
	Contravariant bool
	InferVariance bool
	Module        string
	Args          Value
	Kwargs        Value
}

func NewParamSpecVal(name string) Value {
	ps := &PyParamSpec{
		Header: ObjectHeader{
			Kind: KindNative,
			Type: ParamSpecType,
		},
		Name: name,
	}
	return Value{ptr: &ps.Header}
}

// PyTypeAliasType represents a PEP 695 TypeAliasType.
type PyTypeAliasType struct {
	Header     ObjectHeader
	Name       string
	Value      Value
	TypeParams []Value
}

func NewTypeAliasTypeVal(name string, val Value, typeParams []Value) Value {
	tat := &PyTypeAliasType{
		Header: ObjectHeader{
			Kind: KindNative,
			Type: TypeAliasTypeType,
		},
		Name:       name,
		Value:      val,
		TypeParams: typeParams,
	}
	return Value{ptr: &tat.Header}
}

// FormatValueBytes formats a Value according to format specifier bytes without
// forcing a stack-allocated spec slice to escape to the heap.
func FormatValueBytes(v Value, spec []byte, conversion uint8) Value {
	return FormatValueBytesCtx(nil, v, spec, conversion)
}

func FormatValueBytesCtx(ctx *ExecContext, v Value, spec []byte, conversion uint8) Value {
	if conversion == 's' || conversion == 'r' || conversion == 'a' {
		v = NewStringVal(v.String())
	}
	if len(spec) == 0 {
		if v.IsAnyString() {
			return v
		}
		if v.IsInt64() {
			return IntToStringVal(v.AsInt64())
		}
		if v.IsFloat64() {
			var buf [48]byte
			return NewStringFromBytes(AppendFloatRepr(buf[:0], v.AsFloat64()))
		}
		if v.IsBool() {
			if v.IsTruthy() {
				return NewStringVal("True")
			}
			return NewStringVal("False")
		}
		if v.IsNone() {
			return NewStringVal("None")
		}
		switch v.Kind() {
		case KindList, KindTuple, KindDict, KindSet:
			return NewStringVal(PyRepr(ctx, v))
		}
		return NewStringVal(v.String())
	}

	switch {
	case v.IsInt64():
		return FormatInt64SpecBytesCtx(ctx, v.AsInt64(), spec)
	case v.Kind() == KindBigInt:
		return NewStringVal(FormatIntSpecCtx(ctx, &v.AsBigInt().Val, string(spec)))
	case v.IsBool():
		return NewStringVal(FormatBoolSpecCtx(ctx, v.AsBool(), string(spec)))
	case v.IsFloat64():
		return FormatFloatSpecBytesCtx(ctx, v.AsFloat64(), spec)
	case v.IsAnyString():
		var vbuf [7]byte
		if vb := v.AsBytesScratch(&vbuf); vb != nil {
			return FormatStrSpecBytesCtx(ctx, string(vb), spec)
		}
		return FormatStrSpecBytesCtx(ctx, v.AsString(), spec)
	}
	return RaiseTypeError(ctx, "unsupported format string passed to "+v.Type().Name+".__format__")
}

// FormatValue formats a Value according to format specifier spec and optional conversion ('s', 'r', 'a').
// Zero-allocation fast path for Int64, Float64, and strings.
func FormatValue(v Value, spec string, conversion uint8) Value {
	return FormatValueCtx(nil, v, spec, conversion)
}

func FormatValueCtx(ctx *ExecContext, v Value, spec string, conversion uint8) Value {
	if conversion == 's' || conversion == 'r' || conversion == 'a' {
		v = NewStringVal(v.String())
	}
	if spec == "" {
		if v.IsAnyString() {
			return v
		}
		if v.IsInt64() {
			return IntToStringVal(v.AsInt64())
		}
		if v.IsFloat64() {
			return NewStringVal(FloatRepr(v.AsFloat64()))
		}
		if v.IsBool() {
			if v.IsTruthy() {
				return NewStringVal("True")
			}
			return NewStringVal("False")
		}
		if v.IsNone() {
			return NewStringVal("None")
		}
		switch v.Kind() {
		case KindList, KindTuple, KindDict, KindSet:
			return NewStringVal(PyRepr(ctx, v))
		}
		return NewStringVal(v.String())
	}

	switch {
	case v.IsInt64():
		return NewStringVal(FormatInt64SpecCtx(ctx, v.AsInt64(), spec))
	case v.Kind() == KindBigInt:
		return NewStringVal(FormatIntSpecCtx(ctx, &v.AsBigInt().Val, spec))
	case v.IsBool():
		return NewStringVal(FormatBoolSpecCtx(ctx, v.AsBool(), spec))
	case v.IsFloat64():
		return NewStringVal(FormatFloatSpecCtx(ctx, v.AsFloat64(), spec))
	case v.IsAnyString():
		var vbuf [7]byte
		if vb := v.AsBytesScratch(&vbuf); vb != nil {
			return NewStringVal(FormatStrSpecCtx(ctx, unsafe.String(unsafe.SliceData(vb), len(vb)), spec))
		}
		return NewStringVal(FormatStrSpecCtx(ctx, v.AsString(), spec))
	}
	return RaiseTypeError(ctx, "unsupported format string passed to "+v.Type().Name+".__format__")
}

// FrameVM abstracts VM execution stack access for PyFrame and PyLocalsProxy.
type FrameVM interface {
	GetStackVal(offset int) Value
	SetStackVal(offset int, v Value)
	MaterializeFrame(frameIdx int) Value
}

// CodeInspector abstracts inspection of KindCode objects across packages.
type CodeInspector interface {
	VarNames(code Value) []Value
	CellVars(code Value) []Value
	FreeVars(code Value) []Value
	DirectCaptureBase(code Value) int
	DirectCaptureCount(code Value) int
	Name(code Value) string
	QualName(code Value) string
	FileName(code Value) string
	FirstLineNo(code Value) int
	ArgCount(code Value) int
	PosOnlyArgCount(code Value) int
	KWOnlyArgCount(code Value) int
	Flags(code Value) uint32
	LineAt(code Value, ip int) int
	LineTable(code Value) []byte
	LineSpans(code Value) []any
	CodeBytes(code Value) []byte
	Consts(code Value) []Value
	StackSize(code Value) int
	Doc(code Value) Value
}

// CodeInspectorHook is configured by pkg/vm to resolve CodeObject metadata from KindCode Values.
var CodeInspectorHook CodeInspector

// CodeReplaceHook clones a KindCode value with replaced fields.
// names and values are parallel keyword arguments (e.g. co_name).
// Returns (newCode, true) on success; on failure it raises via ctx and returns (Value{}, false).
var CodeReplaceHook func(ctx *ExecContext, code Value, names []string, values []Value) (Value, bool)

// PyFrame represents a lazily-materialized Python execution frame on the heap.
// Header MUST be at byte offset 0.
type PyFrame struct {
	Header      ObjectHeader
	VM          any     // *vm.VM implementing FrameVM
	FrameIdx    int     // index on contiguous vm.frames slab if active
	CO          Value   // KindCode wrapping *vm.CodeObject
	BaseOffset  int     // stack slot offset
	IP          int     // instruction pointer
	Globals     *PyDict // frame globals dictionary
	Cells       []Value // closure cells
	Back        Value   // caller PyFrame (or None)
	LocalsProxy Value   // cached FrameLocalsProxy (or None)
	Detached    bool    // true if function has returned
	SavedLocals *PyDict // locals snapshot after return
	ExtraLocals *PyDict // variables dynamically added via f_locals
}

// PyLocalsProxy represents a live PEP 667 mapping view over vm.stack and closure cells.
// Header MUST be at byte offset 0.
type PyLocalsProxy struct {
	Header ObjectHeader
	Frame  *PyFrame
}

// PyTraceback represents a node in an exception traceback chain.
// Header MUST be at byte offset 0.
//
// A node is either eager (Frame holds the KindFrame, Code/Globals empty) or
// lazy (Frame is None and Code/Globals carry lightweight frame metadata, with
// the *PyFrame materialized on first tb_frame access and cached in
// CachedFrame). Lazy nodes serve tb_lineno, tb_lasti, tb_next, and traceback
// formatting without allocating a *PyFrame. Code, Globals, LineNo, and LastI
// are immutable after publication; only CachedFrame mutates, via atomics, so
// concurrent tb_frame reads are race-clean and preserve identity
// (tb.tb_frame is tb.tb_frame).
type PyTraceback struct {
	Header      ObjectHeader
	Frame       Value // KindFrame (eager) or None (lazy until materialized)
	Next        Value // KindTraceback or None
	Code        Value // KindCode for lazy nodes, None for eager ones
	Globals     *PyDict
	CachedFrame atomic.Pointer[PyFrame]
	LineNo      int
	LastI       int
}

// IsLazyTraceback reports whether tb carries lightweight metadata instead of
// a materialized frame.
func (tb *PyTraceback) IsLazy() bool {
	return tb != nil && tb.Frame.IsNone() && !tb.Code.IsNone()
}

// TracebackFrame returns the node's frame Value without materializing: the
// eager Frame, the atomically cached lazy frame, or None.
func TracebackFrame(tb *PyTraceback) Value {
	if tb == nil {
		return NoneVal()
	}
	if !tb.Frame.IsNone() {
		return tb.Frame
	}
	if f := tb.CachedFrame.Load(); f != nil {
		return FrameValOf(f)
	}
	return NoneVal()
}

// PyWeakRef represents a weak reference to an object.
// Header MUST be at byte offset 0.
type PyWeakRef struct {
	Header   ObjectHeader
	WP       weak.Pointer[ObjectHeader]
	Callback Value
	Attrs    *PyDict
	Hash     int64
	HasHash  bool
	IsDead   atomic.Bool
}

// PyWeakProxy represents a transparent proxy forwarding to a weakly-referenced object.
// Header MUST be at byte offset 0.
type PyWeakProxy struct {
	Header     ObjectHeader
	WP         weak.Pointer[ObjectHeader]
	Callback   Value
	IsCallable bool
}

// Compile-time assertions that all new heap structs place Header at byte offset 0.
var (
	_ [0 - unsafe.Offsetof(PyFrame{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyLocalsProxy{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyTraceback{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyWeakRef{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyWeakProxy{}.Header)]byte
)

// Downcasters from Value:

func (v Value) AsFrame() *PyFrame {
	return (*PyFrame)(unsafe.Pointer(v.ptr))
}

func (v Value) AsLocalsProxy() *PyLocalsProxy {
	return (*PyLocalsProxy)(unsafe.Pointer(v.ptr))
}

func (v Value) AsTraceback() *PyTraceback {
	return (*PyTraceback)(unsafe.Pointer(v.ptr))
}

func (v Value) AsWeakRef() *PyWeakRef {
	return (*PyWeakRef)(unsafe.Pointer(v.ptr))
}

func (v Value) AsWeakProxy() *PyWeakProxy {
	return (*PyWeakProxy)(unsafe.Pointer(v.ptr))
}

// Detach snapshots the active stack locals into SavedLocals and marks the frame as detached.
func (f *PyFrame) Detach() {
	if f.Detached {
		return
	}
	f.Detached = true
	if f.Back.IsNone() && f.VM != nil && f.FrameIdx > 0 {
		if vm, ok := f.VM.(FrameVM); ok {
			f.Back = vm.MaterializeFrame(f.FrameIdx - 1)
		}
	}
	snapshot := NewDictVal(16).AsDict()
	if CodeInspectorHook != nil && f.CO.ptr != nil {
		varnames := CodeInspectorHook.VarNames(f.CO)
		if vm, ok := f.VM.(FrameVM); ok {
			for i, name := range varnames {
				v := vm.GetStackVal(f.BaseOffset + i)
				if !v.IsNone() || v.ptr != nil {
					snapshot.Set(name, v)
				}
			}
		}
		cellvars := CodeInspectorHook.CellVars(f.CO)
		for i, name := range cellvars {
			if i < len(f.Cells) && f.Cells[i].IsCell() {
				snapshot.Set(name, f.Cells[i].AsCell().Value)
			}
		}
		freevars := CodeInspectorHook.FreeVars(f.CO)
		dcCount := CodeInspectorHook.DirectCaptureCount(f.CO)
		dcBase := CodeInspectorHook.DirectCaptureBase(f.CO)
		for j, name := range freevars {
			if j < dcCount {
				if vm, ok := f.VM.(FrameVM); ok {
					snapshot.Set(name, vm.GetStackVal(f.BaseOffset+dcBase+j))
					continue
				}
			}
			cellIdx := len(cellvars) + j
			if cellIdx < len(f.Cells) && f.Cells[cellIdx].IsCell() {
				snapshot.Set(name, f.Cells[cellIdx].AsCell().Value)
			}
		}
	}
	if f.ExtraLocals != nil {
		for _, e := range f.ExtraLocals.Entries {
			if !e.Key.IsUnbound() {
				snapshot.Set(e.Key, e.Value)
			}
		}
	}
	f.SavedLocals = snapshot
}

// NewPyFrame constructs an active heap PyFrame wrapping a CallFrame slot.
func NewPyFrame(vm FrameVM, frameIdx int, baseOffset int, co Value, globals *PyDict, cells []Value) *PyFrame {
	f := &PyFrame{
		Header: ObjectHeader{
			Kind: KindFrame,
			Type: FrameType,
		},
		VM:          vm,
		FrameIdx:    frameIdx,
		CO:          co,
		BaseOffset:  baseOffset,
		Globals:     globals,
		Cells:       cells,
		Back:        NoneVal(),
		LocalsProxy: NoneVal(),
	}
	return f
}

// NewFrameVal wraps a *PyFrame as a Value with KindFrame.
func NewFrameVal(f *PyFrame) Value {
	f.Header.Kind = KindFrame
	f.Header.Type = FrameType
	return Value{ptr: &f.Header}
}

// FrameValOf wraps an already-initialized *PyFrame without touching its
// header, for frames shared across threads (e.g. a lazily cached traceback
// frame): concurrent NewFrameVal header writes would race even though they
// store identical values.
func FrameValOf(f *PyFrame) Value {
	return Value{ptr: &f.Header}
}

// NewLocalsProxyVal wraps a *PyLocalsProxy as a Value with KindLocalsProxy.
func NewLocalsProxyVal(p *PyLocalsProxy) Value {
	p.Header.Kind = KindLocalsProxy
	p.Header.Type = LocalsProxyType
	return Value{ptr: &p.Header}
}

// NewTracebackVal constructs a new PyTraceback Value.
func NewTracebackVal(frame Value, lineno int, lasti int, next Value) Value {
	tb := &PyTraceback{
		Header: ObjectHeader{
			Kind: KindTraceback,
			Type: TracebackType,
		},
		Frame:  frame,
		LineNo: lineno,
		LastI:  lasti,
		Next:   next,
		Code:   NoneVal(),
	}
	return Value{ptr: &tb.Header}
}

// LazyFrameHook materializes a lazy traceback node's *PyFrame on first
// tb_frame access. Set by pkg/vm; nil means no VM is available and tb_frame
// stays None. Implementations must cache with CompareAndSwap so concurrent
// readers observe a single identical frame.
var LazyFrameHook func(ctx *ExecContext, tb *PyTraceback) Value

// NewLazyTracebackVal constructs a PyTraceback node carrying lightweight
// frame metadata (code, globals, line) without allocating a *PyFrame. The
// frame is materialized on first tb_frame access and cached, preserving
// tb.tb_frame identity. Deferred-unwind frames are snapshot-free by design
// (locals were never captured), so no cells or stack offsets are retained.
func NewLazyTracebackVal(code Value, globals *PyDict, lineno int, lasti int, next Value) Value {
	tb := &PyTraceback{
		Header: ObjectHeader{
			Kind: KindTraceback,
			Type: TracebackType,
		},
		Frame:   NoneVal(),
		Next:    next,
		Code:    code,
		Globals: globals,
		LineNo:  lineno,
		LastI:   lasti,
	}
	return Value{ptr: &tb.Header}
}

// NewWeakRefVal wraps a *PyWeakRef as a Value with KindWeakRef.
// Header writes are skipped once initialized: canonical references are shared
// across threads and rewriting identical header fields would still race with
// concurrent readers.
func NewWeakRefVal(ref *PyWeakRef) Value {
	return NewWeakRefValOfType(ref, WeakRefType)
}

// NewWeakRefValOfType wraps a freshly constructed *PyWeakRef with the given
// reference type (ReferenceType or a subclass). Already-initialized headers
// are left untouched for race-free shared access.
func NewWeakRefValOfType(ref *PyWeakRef, tp *PyType) Value {
	if ref.Header.Kind != KindWeakRef {
		if tp == nil {
			tp = WeakRefType
		}
		ref.Header.Type = tp
		ref.Header.Kind = KindWeakRef
	}
	return Value{ptr: &ref.Header}
}

// NewWeakProxyVal wraps a *PyWeakProxy as a Value with KindWeakProxy.
func NewWeakProxyVal(proxy *PyWeakProxy) Value {
	proxy.Header.Kind = KindWeakProxy
	if proxy.IsCallable {
		proxy.Header.Type = CallableWeakProxyType
	} else {
		proxy.Header.Type = WeakProxyType
	}
	return Value{ptr: &proxy.Header}
}

// PyMappingProxy represents a read-only mappingproxy view of a dictionary or mapping.
type PyMappingProxy struct {
	Header  ObjectHeader
	Mapping Value
}

// NewMappingProxyVal wraps a mapping Value in a read-only PyMappingProxy.
func NewMappingProxyVal(mapping Value) Value {
	proxy := &PyMappingProxy{
		Header: ObjectHeader{
			Kind: KindMappingProxy,
			Type: MappingProxyType,
		},
		Mapping: mapping,
	}
	v := Value{ptr: &proxy.Header}
	ownInitial(v)
	return v
}

// AsMappingProxy performs a downcast from Value to *PyMappingProxy.
func (v Value) AsMappingProxy() *PyMappingProxy {
	return (*PyMappingProxy)(unsafe.Pointer(v.ptr))
}

// IsMappingProxy returns true if v is a KindMappingProxy.
func (v Value) IsMappingProxy() bool {
	return v.Kind() == KindMappingProxy
}

// NewInstanceDictProxy returns a dict Value that is a live, zero-copy view of
// inst's Shape-backed attribute storage. The proxy is cached lazily on inst so
// `obj.__dict__ is obj.__dict__` holds and repeated `vars(obj)` calls do not
// allocate. Writes go through the same path as setattr/delattr, so the instance
// is never deoptimized into a hash table.
func NewInstanceDictProxy(inst *PyInstance) Value {
	if !MultiThreadedFlag.Load() {
		if inst.dictView == nil {
			inst.dictView = &PyDict{
				Header: ObjectHeader{Kind: KindDict, Type: DictType},
				Live:   inst,
			}
		}
		return Value{num: 0, ptr: &inst.dictView.Header}
	}
	mu := inst.lock()
	mu.Lock()
	d := inst.dictView
	if d == nil {
		d = &PyDict{
			Header: ObjectHeader{Kind: KindDict, Type: DictType},
			Live:   inst,
		}
		inst.dictView = d
	}
	mu.Unlock()
	return Value{num: 0, ptr: &d.Header}
}

func (d *PyDict) liveGetWithSlot(key Value) (Value, int, bool) {
	inst := d.Live
	if MultiThreadedFlag.Load() {
		mu := inst.lock()
		mu.RLock()
		defer mu.RUnlock()
	}
	idx, ok := inst.Shape.Lookup(key)
	if !ok || idx >= len(inst.Slots) || inst.Slots[idx].IsUnbound() {
		return NoneVal(), -1, false
	}
	return inst.Slots[idx], idx, true
}

func (d *PyDict) liveLen() int {
	inst := d.Live
	if MultiThreadedFlag.Load() {
		mu := inst.lock()
		mu.RLock()
		defer mu.RUnlock()
	}
	n := 0
	for _, a := range inst.Shape.Attrs {
		if a.Index < len(inst.Slots) && !inst.Slots[a.Index].IsUnbound() {
			n++
		}
	}
	return n
}

func (d *PyDict) liveItems() []DictItem {
	inst := d.Live
	if MultiThreadedFlag.Load() {
		mu := inst.lock()
		mu.RLock()
		defer mu.RUnlock()
	}
	items := make([]DictItem, 0, len(inst.Shape.Attrs))
	for _, a := range inst.Shape.Attrs {
		if a.Index < len(inst.Slots) && !inst.Slots[a.Index].IsUnbound() {
			items = append(items, DictItem{Key: a.Name, Value: inst.Slots[a.Index]})
		}
	}
	return items
}

// ActiveEntries returns a snapshot of all live entries in insertion order.
// It is the supported way to enumerate a dict from outside the package because
// it also works for instance-backed live dicts.
func (d *PyDict) ActiveEntries() []DictEntry {
	if d == nil {
		return nil
	}
	if d.Live != nil {
		items := d.liveItems()
		out := make([]DictEntry, len(items))
		for i, it := range items {
			out[i] = DictEntry{Hash: HashValue(it.Key), Active: true, Key: it.Key, Value: it.Value}
		}
		return out
	}
	if d.rlockDict() {
		defer d.mu.RUnlock()
	}
	if sp := d.split; sp != nil {
		sk := sp.keys
		out := make([]DictEntry, sk.Count)
		for i := range sk.Count {
			out[i] = DictEntry{Hash: sk.Hashes[i], Active: true, Key: sk.Keys[i], Value: sp.vals[i]}
		}
		return out
	}
	out := make([]DictEntry, 0, d.used)
	for i := range d.Entries {
		if d.Entries[i].Active {
			out = append(out, d.Entries[i])
		}
	}
	return out
}

// ForEachActive invokes fn for each live entry in insertion order without
// allocating a []DictEntry snapshot on unshared single-threaded dicts.
// No lock is held while fn executes so callers may safely mutate d (e.g. d.update(d)).
func (d *PyDict) ForEachActive(fn func(key, value Value) bool) {
	if d == nil {
		return
	}
	if d.Live != nil {
		for _, it := range d.liveItems() {
			if !fn(it.Key, it.Value) {
				return
			}
		}
		return
	}
	if d.IsShared() || MultiThreadedFlag.Load() {
		for _, e := range d.ActiveEntries() {
			if !fn(e.Key, e.Value) {
				return
			}
		}
		return
	}
	if sp := d.split; sp != nil {
		sk := sp.keys
		for i := range sk.Count {
			if !fn(sk.Keys[i], sp.vals[i]) {
				return
			}
		}
		return
	}
	for i := range len(d.Entries) {
		e := d.Entries[i]
		if e.Active && !fn(e.Key, e.Value) {
			return
		}
	}
}

// ForEachActiveErr invokes fn for each live entry in insertion order without
// allocating a []DictEntry snapshot on unshared single-threaded dicts.
// Unlike ForEachActive, no lock is held while fn executes.
func (d *PyDict) ForEachActiveErr(fn func(key, value Value) error) error {
	if d == nil {
		return nil
	}
	if d.Live != nil {
		for _, it := range d.liveItems() {
			if err := fn(it.Key, it.Value); err != nil {
				return err
			}
		}
		return nil
	}
	if d.IsShared() || MultiThreadedFlag.Load() {
		for _, e := range d.ActiveEntries() {
			if err := fn(e.Key, e.Value); err != nil {
				return err
			}
		}
		return nil
	}
	if sp := d.split; sp != nil {
		sk := sp.keys
		for i := range sk.Count {
			if err := fn(sk.Keys[i], sp.vals[i]); err != nil {
				return err
			}
		}
		return nil
	}
	for i := 0; ; i++ {
		if i >= len(d.Entries) {
			break
		}
		e := d.Entries[i]
		if e.Active {
			if err := fn(e.Key, e.Value); err != nil {
				return err
			}
		}
	}
	return nil
}

// Indices exposes the sparse index table for pre-packed template copies.
func (d *PyDict) Indices() []byte {
	return d.indices
}

// SetUsedFilled sets the dense/sparse occupancy counters for template fills.
func (d *PyDict) SetUsedFilled(used, filled int) {
	d.used = int32(used)
	d.filled = int32(filled)
}

// BumpVersion bumps the dict version tag for template fills.
func (d *PyDict) BumpVersion() {
	d.bumpVersionTag()
	if d.owner != nil {
		d.owner.bumpVersion()
	}
}

// Clear removes every entry, preserving the live-instance mode if set.
func (d *PyDict) Clear() {
	if d.Live != nil {
		for _, it := range d.liveItems() {
			d.Live.DeleteAttr(it.Key)
		}
		return
	}
	locked := d.lockDict()
	if d.split != nil {
		clear(d.split.vals)
		d.split = nil
	}
	clear(d.Entries)
	d.Entries = d.Entries[:0]
	clear(d.indices)
	d.used = 0
	d.filled = 0
	d.bumpVersionTag()
	if d.owner != nil {
		d.owner.bumpVersion()
	}
	if locked {
		d.mu.Unlock()
	}
	if arenaOwnershipActive.Load() {
		ownClear(DictVal(d))
	}
}

// PopItem removes and returns the last (key, value) pair in LIFO order.
// Returns (key, value, true) if popped, or (None, None, false) if empty.
func (d *PyDict) PopItem() (Value, Value, bool) {
	if d == nil {
		return NoneVal(), NoneVal(), false
	}
	if d.Live != nil {
		items := d.liveItems()
		if len(items) == 0 {
			return NoneVal(), NoneVal(), false
		}
		last := items[len(items)-1]
		d.Live.DeleteAttr(last.Key)
		return last.Key, last.Value, true
	}
	locked := d.lockDict()
	if d.split != nil {
		d.promoteSplitToCombined()
	}
	var k, v Value
	found := false
	for i := len(d.Entries) - 1; i >= 0; i-- {
		e := &d.Entries[i]
		if e.Active {
			k = e.Key
			v = e.Value
			d.deleteLocked(k)
			found = true
			break
		}
	}
	if locked {
		d.mu.Unlock()
	}
	if !found {
		return NoneVal(), NoneVal(), false
	}
	if arenaOwnershipActive.Load() {
		owner := DictVal(d)
		ownRelease(owner, k)
		ownRelease(owner, v)
	}
	return k, v, true
}

// PyLazyImport represents a PEP 810 lazy import placeholder.
type PyLazyImport struct {
	Header     ObjectHeader
	Module     string
	Symbol     string
	Level      int
	Package    string
	ReturnLeaf bool
}

func NewLazyImportVal(module, symbol string, level int, pkg string) Value {
	return NewLazyImportValWithLeaf(module, symbol, level, pkg, true)
}

func NewLazyImportValWithLeaf(module, symbol string, level int, pkg string, returnLeaf bool) Value {
	tp := LazyImportType
	if tp == nil {
		tp = ObjectType
	}
	li := &PyLazyImport{
		Header:     ObjectHeader{Kind: KindLazyImport, Type: tp},
		Module:     module,
		Symbol:     symbol,
		Level:      level,
		Package:    pkg,
		ReturnLeaf: returnLeaf,
	}
	return Value{num: 0, ptr: &li.Header}
}

func (v Value) AsLazyImport() *PyLazyImport {
	return (*PyLazyImport)(unsafe.Pointer(v.ptr))
}

func (v Value) IsLazyImport() bool {
	return v.Kind() == KindLazyImport
}

// StringValRunes returns a []rune view of a string Value, reusing
// PyString.RuneCache when v is a heap PyString.
func StringValRunes(v Value) []rune {
	if v.ptr != nil && v.ptr.Kind == KindString {
		return (*PyString)(unsafe.Pointer(v.ptr)).Runes()
	}
	return []rune(v.AsString())
}

// Runes returns a cached []rune view of ps.Data, computing it at most once.
func (ps *PyString) Runes() []rune {
	if p := ps.RuneCache.Load(); p != nil {
		return *p
	}
	rs := []rune(ps.Data)
	ps.RuneCache.Store(&rs)
	return rs
}

// Runes returns a cached []rune view of pb.Data, computing it at most once.
func (pb *PyBytes) Runes() []rune {
	if p := pb.RuneCache.Load(); p != nil {
		return *p
	}
	rs := make([]rune, len(pb.Data))
	for i, b := range pb.Data {
		rs[i] = rune(b)
	}
	pb.RuneCache.Store(&rs)
	return rs
}

// IsASCII reports whether ps.Data contains only ASCII runes, caching the
// result atomically in the tail padding after BufClaimed (O(1) after first check).
func (ps *PyString) IsASCII() bool {
	if s := ps.asciiState.Load(); s != 0 {
		return s == 1
	}
	if IsASCII(ps.Data) {
		ps.asciiState.Store(1)
		return true
	}
	ps.asciiState.Store(2)
	return false
}
