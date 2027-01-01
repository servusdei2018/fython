package val

import (
	"bytes"
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"
	"unsafe"
)

// GetIntMaxStrDigitsHook returns the active VM's sys.get_int_max_str_digits()
// limit (0 means unlimited). If nil, defaults to 4300.
var GetIntMaxStrDigitsHook func(ctx *ExecContext) int64

func countBase10Digits(s string) int64 {
	var n int64
	for i := range len(s) {
		if s[i] >= '0' && s[i] <= '9' {
			n++
		}
	}
	return n
}

// GenSendBuiltin is the cached PyBuiltinFunc Value for generator.send,
// enabling O(1) pointer-equality interception in the VM call handlers.
var GenSendBuiltin Value

// CoroSendBuiltin is the cached PyBuiltinFunc Value for coroutine.send,
// enabling O(1) pointer-equality interception in the VM call handlers.
var CoroSendBuiltin Value

// StrJoinBuiltin is the cached PyBuiltinFunc Value for str.join,
// enabling O(1) pointer-equality interception in the VM call handlers.
var StrJoinBuiltin Value

// ListExtendBuiltin is the cached PyBuiltinFunc Value for list.extend,
// enabling O(1) pointer-equality interception in the VM call handlers.
var ListExtendBuiltin Value

// ObjectSetAttrBuiltin is the cached PyBuiltinFunc Value for object.__setattr__,
// enabling O(1) pointer-equality interception in opCallBoundNative.
var ObjectSetAttrBuiltin Value

// CancelledErrorFactory constructs an asyncio.CancelledError instance with the
// given optional message. Wired by pkg/vm's initAsyncIOTypes.
var CancelledErrorFactory func(msg string) Value

// IntEqBuiltin and StrEqBuiltin cache the canonical int.__eq__ and str.__eq__
// built-in callables so syncDunderSlots can set FlagDefaultIntEq/FlagDefaultStrEq.
var (
	IntEqBuiltin Value
	StrEqBuiltin Value
)

// MaterializeTracebackHook materializes any deferred VM traceback entries onto
// an exception instance before __traceback__ is observed.
var MaterializeTracebackHook func(ctx *ExecContext, exc Value)

// ClearDeferredTracebackHook drops any deferred VM traceback entries for exc
// when __traceback__ is explicitly overwritten.
var ClearDeferredTracebackHook func(ctx *ExecContext, exc Value)

// CallerModuleHook returns the caller's __name__ (module name) for
// type('X',(),{}) __module__ inference. Set by pkg/vm; nil means unknown.
var CallerModuleHook func(ctx *ExecContext) Value

// PyTuple represents an immutable sequence of Values on the heap (used for kwnames and tuple constants).
// Tuples with up to 3 elements bind t.Items into a fused tupleBundle1/2/3
// tail (64/80/96-byte size classes); larger tuples use a decoupled backing slice.
// Header MUST be at byte offset 0 and Items MUST be at byte offset 16.
type PyTuple struct {
	Header ObjectHeader
	Items  []Value
	Attrs  *PyDict
}

// tupleInlineSlots is the element count covered by the fused small-tuple
// bundles tupleBundle1/2/3.
const tupleInlineSlots = 3

// SetInline binds t.Items to n = len(src) elements backed by t's fused bundle
// tail when one is present, falling back to a fresh allocation when the
// existing capacity is too small. Trailing capacity is zeroed so the GC never
// keeps stale element references alive past the logical length.
func (t *PyTuple) SetInline(src []Value) {
	n := len(src)
	if cap(t.Items) < n {
		t.Items = make([]Value, n)
	}
	t.Items = t.Items[:n]
	copy(t.Items, src)
	if c := cap(t.Items); c > n {
		clear(t.Items[n:c])
	}
}

// ClearInline zeroes the backing capacity of t.Items and reslices it to zero
// length while preserving capacity, so a bundle-backed tuple can be rebound
// in place for freelist reuse.
func (t *PyTuple) ClearInline() {
	clear(t.Items[:cap(t.Items)])
	t.Items = t.Items[:0]
}

// AcquireEphemeralTupleHook, when set, returns a cleared *PyTuple with a fused
// 3-slot bundle tail for short-lived small concatenations. Providers guard with
// !MultiThreadedFlag.Load().
var AcquireEphemeralTupleHook func() (*PyTuple, bool)

// BuiltinFastID tags hot PyBuiltinFunc callables for O(1) switch dispatch in opCallBuiltinFast.
const (
	BuiltinFastNone uint8 = iota
	BuiltinFastNext
	BuiltinFastSuper
	BuiltinFastStrJoin
	BuiltinFastListExtend
	BuiltinFastAny
	BuiltinFastAll
	BuiltinFastSum
	BuiltinFastMin
	BuiltinFastMax
	BuiltinFastAbs
	BuiltinFastOrd
	BuiltinFastChr
	BuiltinFastID
	BuiltinFastLen
)

// PyBuiltinFunc represents a zero-allocation native Go built-in callable using the Vectorcall convention.
// Header MUST be at byte offset 0.
type PyBuiltinFunc struct {
	Header ObjectHeader
	Name   string
	Fn     VectorcallFunc
	NoBind bool
	FastID uint8
	Module Value
	ML     uintptr
}

// PyFunction represents a Python function object wrapping a KindCode bytecode object,
// default positional argument values, and keyword default values.
// Header MUST be at byte offset 0.
type PyFunction struct {
	Header         ObjectHeader
	Name           string
	Code           Value
	Defaults       []Value
	KwDefaults     *PyDict
	Closure        []Value
	CellPtrs       []*PyCell
	Globals        *PyDict
	Dict           *PyDict
	inlineCellPtrs [2]*PyCell
}

// MethodPICEntry represents a single slot in a 4-way Polymorphic Inline Cache for method calls.
type MethodPICEntry struct {
	Shape        *Shape         // Verifies both concrete PyType and that no instance attr shadows the method
	TypeVersion  uint64         // Verifies the class MRO / method dict hasn't been mutated
	ReceiverType *PyType        // For non-instance (builtin) receivers
	TargetFn     *PyFunction    // Direct concrete pointer to target bytecode function (NO interface{})
	NativeFn     VectorcallFunc // Direct function pointer if builtin/native method
	TargetVal    Value          // Cached Value wrapper
}

// PyBoundMethod represents a first-class bound method object allocated on the heap ONLY when
// `obj.method` is accessed as a value (via OP_LOAD_ATTR / TpDescrGet) rather than called via OP_LOAD_METHOD.
// Header MUST be at byte offset 0.
type PyBoundMethod struct {
	Header ObjectHeader
	Self   Value
	Func   Value
}

// PyProperty represents a Python @property data descriptor (fget, fset, fdel).
// Header MUST be at byte offset 0 and has FlagDataDescriptor set.
// Attrs is lazily allocated only for Python subclasses of property.
type PyProperty struct {
	Header ObjectHeader
	FGet   Value
	FSet   Value
	FDel   Value
	Doc    Value
	Attrs  *PyDict
}

// PySuper represents a Python super(ThisClass, Self) proxy object for cooperative MRO traversal.
// Header MUST be at byte offset 0.
type PySuper struct {
	Header    ObjectHeader
	ThisClass *PyType
	Self      Value
}

// pyFuncCellBundle4 fuses a PyFunction with 3..4 closure cell pointers into a
// single heap allocation (Header remains at byte offset 0).
type pyFuncCellBundle4 struct {
	fn   PyFunction
	ptrs [4]*PyCell
}

// pyFuncDirectBundle4 fuses a PyFunction with 1..4 immutable direct-captured
// values into a single heap allocation (Header remains at byte offset 0).
type pyFuncDirectBundle4 struct {
	fn   PyFunction
	vals [4]Value
}

// nonNilEmptyClosure is a zero-allocation non-nil sentinel stored in
// PyFunction.Closure when cell pointers are held in CellPtrs without a
// separate []Value backing slice.
var nonNilEmptyClosure = []Value{}

// Compile-time assertions that every callable/descriptor heap struct places Header at byte offset 0.
var (
	_ [0 - unsafe.Offsetof(PyTuple{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyBuiltinFunc{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyFunction{}.Header)]byte
	_ [0 - unsafe.Offsetof(pyFuncCellBundle4{}.fn.Header)]byte
	_ [0 - unsafe.Offsetof(pyFuncDirectBundle4{}.fn.Header)]byte
	_ [0 - unsafe.Offsetof(PyBoundMethod{}.Header)]byte
	_ [0 - unsafe.Offsetof(PyProperty{}.Header)]byte
	_ [0 - unsafe.Offsetof(PySuper{}.Header)]byte
)

// NewTupleVal constructs a heap-allocated KindTuple Value wrapping items.
// Delegates to NewTupleFromSlice so the variadic slice does not escape at fixed-arity call sites.
func NewTupleVal(items ...Value) Value {
	return NewTupleFromSlice(items)
}

// tupleBundle1/2/3 fuse a PyTuple with its 0..3 element backing array into a
// single heap allocation (64/80/96-byte size classes) while keeping
// PyTuple.Header at byte offset 0.
type tupleBundle1 struct {
	t   PyTuple
	buf [1]Value
}

type tupleBundle2 struct {
	t   PyTuple
	buf [2]Value
}

type tupleBundle3 struct {
	t   PyTuple
	buf [3]Value
}

// newSmallTuple allocates a PyTuple for n in 0..tupleInlineSlots elements whose
// Items slice is backed by a fused tupleBundle1/2/3 tail. The returned tuple's
// Header.Kind is KindTuple and Header.Type is cls.
func newSmallTuple(cls *PyType, n int) *PyTuple {
	t := PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: cls}}
	switch n {
	case 1:
		b := &tupleBundle1{t: t}
		b.t.Items = b.buf[:1]
		return &b.t
	case 2:
		b := &tupleBundle2{t: t}
		b.t.Items = b.buf[:2]
		return &b.t
	default:
		b := &tupleBundle3{t: t}
		b.t.Items = b.buf[:n]
		return &b.t
	}
}

// newSmallTupleVal allocates a fused small tuple and copies src into its tail.
func newSmallTupleVal(cls *PyType, src []Value) Value {
	obj := newSmallTuple(cls, len(src))
	copy(obj.Items, src)
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// NewSmallTupleStorage returns a zero-valued *PyTuple whose Items slice is
// backed by a fused 3-element tupleBundle3 tail (capacity 3). The VM uses it
// to pool short-lived small tuples that are rebound in place via SetInline, so
// reuse across arities 1..3 never overflows the tail.
func NewSmallTupleStorage() *PyTuple {
	b := &tupleBundle3{}
	b.t.Items = b.buf[:0]
	return &b.t
}

// tupleBundle4/6/8 fuse a PyTuple with its 4..8 element backing array into a
// single heap allocation while keeping PyTuple.Header at byte offset 0.
//
// tupleBundle12/16 extend the same pattern to 9..12 and 13..16 elements so
// common mid-arity call shapes avoid a separate slice backing array.
type tupleBundle4 struct {
	t   PyTuple
	buf [4]Value
}

type tupleBundle6 struct {
	t   PyTuple
	buf [6]Value
}

type tupleBundle8 struct {
	t   PyTuple
	buf [8]Value
}

type tupleBundle12 struct {
	t   PyTuple
	buf [12]Value
}

type tupleBundle16 struct {
	t   PyTuple
	buf [16]Value
}

var (
	_ [0 - unsafe.Offsetof(tupleBundle1{}.t.Header)]byte
	_ [0 - unsafe.Offsetof(tupleBundle2{}.t.Header)]byte
	_ [0 - unsafe.Offsetof(tupleBundle3{}.t.Header)]byte
	_ [0 - unsafe.Offsetof(tupleBundle12{}.t.Header)]byte
	_ [0 - unsafe.Offsetof(tupleBundle16{}.t.Header)]byte
)

// NewTupleFromSlice constructs a tuple copying elements from src.
// For 1..16 elements, it performs a single heap allocation with no separate slice backing array.
func NewTupleFromSlice(src []Value) Value {
	n := len(src)
	if n == 0 && TupleType != nil {
		return EmptyTupleVal()
	}
	if n <= tupleInlineSlots {
		return newSmallTupleVal(TupleType, src)
	}
	switch {
	case n == 4:
		b := &tupleBundle4{
			t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}},
		}
		b.buf[0] = src[0]
		b.buf[1] = src[1]
		b.buf[2] = src[2]
		b.buf[3] = src[3]
		b.t.Items = b.buf[:4]
		v := Value{num: 0, ptr: &b.t.Header}
		ownInitial(v)
		return v
	case n <= 6:
		b := &tupleBundle6{
			t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}},
		}
		copy(b.buf[:n], src)
		b.t.Items = b.buf[:n]
		v := Value{num: 0, ptr: &b.t.Header}
		ownInitial(v)
		return v
	case n <= 8:
		b := &tupleBundle8{
			t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}},
		}
		copy(b.buf[:n], src)
		b.t.Items = b.buf[:n]
		v := Value{num: 0, ptr: &b.t.Header}
		ownInitial(v)
		return v
	case n <= 12:
		b := &tupleBundle12{
			t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}},
		}
		copy(b.buf[:n], src)
		b.t.Items = b.buf[:n]
		v := Value{num: 0, ptr: &b.t.Header}
		ownInitial(v)
		return v
	case n <= 16:
		b := &tupleBundle16{
			t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}},
		}
		copy(b.buf[:n], src)
		b.t.Items = b.buf[:n]
		v := Value{num: 0, ptr: &b.t.Header}
		ownInitial(v)
		return v
	}
	items := make([]Value, n)
	copy(items, src)
	obj := &PyTuple{
		Header: ObjectHeader{
			Kind: KindTuple,
			Type: TupleType,
		},
		Items: items,
	}
	return Value{num: 0, ptr: &obj.Header}
}

// NewTupleFromOwnedSlice constructs a tuple taking ownership of src directly.
// Callers must not retain or mutate src after the call. Small tuples (<=8)
// copy into fused single-allocation bundles; large tuples wrap src without
// an additional copy.
func NewTupleFromOwnedSlice(src []Value) Value {
	n := len(src)
	if n == 0 && TupleType != nil {
		return EmptyTupleVal()
	}
	if n <= tupleInlineSlots {
		return newSmallTupleVal(TupleType, src)
	}
	switch {
	case n == 4:
		b := &tupleBundle4{
			t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}},
		}
		b.buf[0] = src[0]
		b.buf[1] = src[1]
		b.buf[2] = src[2]
		b.buf[3] = src[3]
		b.t.Items = b.buf[:4]
		v := Value{num: 0, ptr: &b.t.Header}
		ownInitial(v)
		return v
	case n <= 6:
		b := &tupleBundle6{
			t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}},
		}
		copy(b.buf[:n], src)
		b.t.Items = b.buf[:n]
		v := Value{num: 0, ptr: &b.t.Header}
		ownInitial(v)
		return v
	case n <= 8:
		b := &tupleBundle8{
			t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}},
		}
		copy(b.buf[:n], src)
		b.t.Items = b.buf[:n]
		v := Value{num: 0, ptr: &b.t.Header}
		ownInitial(v)
		return v
	}
	obj := &PyTuple{
		Header: ObjectHeader{
			Kind: KindTuple,
			Type: TupleType,
		},
		Items: src,
	}
	return Value{num: 0, ptr: &obj.Header}
}

// RangeLen computes the number of elements in range(start, stop, step).
// ok is false for step == 0 or when the length overflows int.
func RangeLen(start, stop, step int64) (n int, ok bool) {
	return rangeLen(start, stop, step)
}

// rangeLen computes the number of elements in range(start, stop, step).
// ok is false for step == 0 or when the length overflows int.
func rangeLen(start, stop, step int64) (n int, ok bool) {
	if step == 0 {
		return 0, false
	}
	var length int64
	if step > 0 {
		if start >= stop {
			return 0, true
		}
		length = (stop-start-1)/step + 1
	} else {
		if start <= stop {
			return 0, true
		}
		length = (start-stop-1)/(-step) + 1
	}
	if length < 0 || int64(int(length)) != length {
		return 0, false
	}
	return int(length), true
}

// newStridedTuple builds a tuple of n elements items[start + i*step]
// with a single allocation and no intermediate slice.
func newStridedTuple(items []Value, start, step, n int) Value {
	if n <= tupleInlineSlots {
		obj := newSmallTuple(TupleType, n)
		cur := start
		for i := range n {
			obj.Items[i] = items[cur]
			cur += step
		}
		return Value{num: 0, ptr: &obj.Header}
	}
	switch {
	case n == 4:
		b := &tupleBundle4{
			t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}},
		}
		cur := start
		for i := range 4 {
			b.buf[i] = items[cur]
			cur += step
		}
		b.t.Items = b.buf[:4]
		return Value{num: 0, ptr: &b.t.Header}
	case n <= 6:
		b := &tupleBundle6{
			t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}},
		}
		cur := start
		for i := range n {
			b.buf[i] = items[cur]
			cur += step
		}
		b.t.Items = b.buf[:n]
		return Value{num: 0, ptr: &b.t.Header}
	case n <= 8:
		b := &tupleBundle8{
			t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}},
		}
		cur := start
		for i := range n {
			b.buf[i] = items[cur]
			cur += step
		}
		b.t.Items = b.buf[:n]
		return Value{num: 0, ptr: &b.t.Header}
	}
	backing := make([]Value, n)
	cur := start
	for i := range n {
		backing[i] = items[cur]
		cur += step
	}
	obj := &PyTuple{
		Header: ObjectHeader{
			Kind: KindTuple,
			Type: TupleType,
		},
		Items: backing,
	}
	return Value{num: 0, ptr: &obj.Header}
}

// newTupleOfTypeFromSlice constructs a tuple of type cls copying elements from src.
func newTupleOfTypeFromSlice(cls *PyType, src []Value) Value {
	if cls == TupleType {
		return NewTupleFromSlice(src)
	}
	n := len(src)
	if n <= tupleInlineSlots {
		return newSmallTupleVal(cls, src)
	}
	items := make([]Value, n)
	copy(items, src)
	obj := &PyTuple{
		Header: ObjectHeader{
			Kind: KindTuple,
			Type: cls,
		},
		Items: items,
	}
	return Value{num: 0, ptr: &obj.Header}
}

// newRangeTupleOfType builds tuple(cls) directly from range(start, stop, step)
// with a single allocation and no intermediate slice.
func newRangeTupleOfType(cls *PyType, start, step int64, n int) Value {
	if cls == TupleType {
		if n == 0 {
			return EmptyTupleVal()
		}
		if n <= tupleInlineSlots {
			obj := newSmallTuple(TupleType, n)
			cur := start
			for i := range n {
				obj.Items[i] = Int64Val(cur)
				cur += step
			}
			return Value{num: 0, ptr: &obj.Header}
		}
		switch {
		case n == 4:
			b := &tupleBundle4{t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}}}
			cur := start
			for i := range 4 {
				b.buf[i] = Int64Val(cur)
				cur += step
			}
			b.t.Items = b.buf[:4]
			return Value{num: 0, ptr: &b.t.Header}
		case n <= 6:
			b := &tupleBundle6{t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}}}
			cur := start
			for i := range n {
				b.buf[i] = Int64Val(cur)
				cur += step
			}
			b.t.Items = b.buf[:n]
			return Value{num: 0, ptr: &b.t.Header}
		case n <= 8:
			b := &tupleBundle8{t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}}}
			cur := start
			for i := range n {
				b.buf[i] = Int64Val(cur)
				cur += step
			}
			b.t.Items = b.buf[:n]
			return Value{num: 0, ptr: &b.t.Header}
		}
		backing := make([]Value, n)
		cur := start
		for i := range backing {
			backing[i] = Int64Val(cur)
			cur += step
		}
		obj := &PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}, Items: backing}
		return Value{num: 0, ptr: &obj.Header}
	}
	if n <= tupleInlineSlots {
		obj := newSmallTuple(cls, n)
		cur := start
		for i := range n {
			obj.Items[i] = Int64Val(cur)
			cur += step
		}
		return Value{num: 0, ptr: &obj.Header}
	}
	backing := make([]Value, n)
	cur := start
	for i := range backing {
		backing[i] = Int64Val(cur)
		cur += step
	}
	obj := &PyTuple{
		Header: ObjectHeader{Kind: KindTuple, Type: cls},
		Items:  backing,
	}
	return Value{num: 0, ptr: &obj.Header}
}

// NewTuple2 constructs a 2-element tuple in a single allocation without variadic slice overhead.
func NewTuple2(a, b Value) Value {
	bdl := &tupleBundle2{
		t: PyTuple{Header: ObjectHeader{Kind: KindTuple, Type: TupleType}},
	}
	bdl.buf[0] = a
	bdl.buf[1] = b
	bdl.t.Items = bdl.buf[:2]
	return Value{num: 0, ptr: &bdl.t.Header}
}

// AsTuple performs a zero-cost offset-0 downcast from Value to *PyTuple.
func (v Value) AsTuple() *PyTuple {
	return (*PyTuple)(unsafe.Pointer(v.ptr))
}

// NewBuiltinFuncVal constructs a heap-allocated KindBuiltinFunc Value.
func NewBuiltinFuncVal(name string, fn VectorcallFunc) Value {
	obj := &PyBuiltinFunc{
		Header: ObjectHeader{
			Kind: KindBuiltinFunc,
			Type: BuiltinFuncType,
		},
		Name: name,
		Fn:   fn,
	}
	return Value{num: 0, ptr: &obj.Header}
}

// NewModuleFuncVal constructs a heap-allocated KindBuiltinFunc Value representing a standalone
// module-level function that never binds as an instance method.
func NewModuleFuncVal(name string, fn VectorcallFunc) Value {
	obj := &PyBuiltinFunc{
		Header: ObjectHeader{
			Kind: KindBuiltinFunc,
			Type: BuiltinFuncType,
		},
		Name:   name,
		Fn:     fn,
		NoBind: true,
	}
	return Value{num: 0, ptr: &obj.Header}
}

// AsBuiltinFunc performs a zero-cost offset-0 downcast from Value to *PyBuiltinFunc.
func (v Value) AsBuiltinFunc() *PyBuiltinFunc {
	return (*PyBuiltinFunc)(unsafe.Pointer(v.ptr))
}

// NewFunctionVal constructs a heap-allocated KindFunction Value wrapping a KindCode Value.
func NewFunctionVal(name string, codeVal Value, defaults ...Value) Value {
	obj := &PyFunction{
		Header: ObjectHeader{
			Kind: KindFunction,
			Type: FunctionType,
		},
		Name:     name,
		Code:     codeVal,
		Defaults: defaults,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// NewFunctionValWithClosure constructs a heap-allocated KindFunction Value with closure cells.
func NewFunctionValWithClosure(name string, codeVal Value, defaults []Value, closure []Value) Value {
	var cellPtrs []*PyCell
	if len(closure) > 0 {
		cellPtrs = make([]*PyCell, len(closure))
		for i, c := range closure {
			cellPtrs[i] = c.AsCell()
		}
	}
	obj := &PyFunction{
		Header: ObjectHeader{
			Kind: KindFunction,
			Type: FunctionType,
		},
		Name:     name,
		Code:     codeVal,
		Defaults: defaults,
		Closure:  closure,
		CellPtrs: cellPtrs,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// NewFunctionValWithGlobals constructs a heap-allocated KindFunction Value bound to module globals.
func NewFunctionValWithGlobals(name string, codeVal Value, defaults []Value, globals *PyDict) Value {
	obj := &PyFunction{
		Header: ObjectHeader{
			Kind: KindFunction,
			Type: FunctionType,
		},
		Name:     name,
		Code:     codeVal,
		Defaults: defaults,
		Globals:  globals,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// NewFunctionValWithCellPtrs constructs a heap-allocated KindFunction Value
// reading closure cell Values directly from a stack slice without allocating a
// temporary closure tuple. For 1..2 cells it stores pointers inline in
// PyFunction (1 alloc, 160 B); for 3..4 cells it uses a fused bundle (1 alloc, 192 B).
func NewFunctionValWithCellPtrs(name string, codeVal Value, defaults []Value, cellVals []Value, globals *PyDict) Value {
	n := len(cellVals)
	if n == 0 {
		obj := &PyFunction{
			Header: ObjectHeader{
				Kind: KindFunction,
				Type: FunctionType,
			},
			Name:     name,
			Code:     codeVal,
			Defaults: defaults,
			Globals:  globals,
		}
		v := Value{num: 0, ptr: &obj.Header}
		ownInitial(v)
		return v
	}
	if n <= len(PyFunction{}.inlineCellPtrs) {
		obj := &PyFunction{
			Header: ObjectHeader{
				Kind: KindFunction,
				Type: FunctionType,
			},
			Name:     name,
			Code:     codeVal,
			Defaults: defaults,
			Closure:  nonNilEmptyClosure,
			Globals:  globals,
		}
		for i := range n {
			obj.inlineCellPtrs[i] = cellVals[i].AsCell()
		}
		obj.CellPtrs = obj.inlineCellPtrs[:n]
		v := Value{num: 0, ptr: &obj.Header}
		ownInitial(v)
		return v
	}
	if n <= 4 {
		b := &pyFuncCellBundle4{
			fn: PyFunction{
				Header: ObjectHeader{
					Kind: KindFunction,
					Type: FunctionType,
				},
				Name:     name,
				Code:     codeVal,
				Defaults: defaults,
				Closure:  nonNilEmptyClosure,
				Globals:  globals,
			},
		}
		for i := range n {
			b.ptrs[i] = cellVals[i].AsCell()
		}
		b.fn.CellPtrs = b.ptrs[:n]
		v := Value{num: 0, ptr: &b.fn.Header}
		ownInitial(v)
		return v
	}
	cellPtrs := make([]*PyCell, n)
	for i, c := range cellVals {
		cellPtrs[i] = c.AsCell()
	}
	obj := &PyFunction{
		Header: ObjectHeader{
			Kind: KindFunction,
			Type: FunctionType,
		},
		Name:     name,
		Code:     codeVal,
		Defaults: defaults,
		Closure:  nonNilEmptyClosure,
		CellPtrs: cellPtrs,
		Globals:  globals,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// NewFunctionValWithDirectCaptures constructs a heap-allocated KindFunction Value
// holding provably immutable direct-captured values in fn.Closure (with CellPtrs == nil).
// For 1..4 values it fuses the backing array into a single heap allocation.
func NewFunctionValWithDirectCaptures(name string, codeVal Value, defaults []Value, directVals []Value, globals *PyDict) Value {
	n := len(directVals)
	if n == 0 {
		return NewFunctionValWithCellPtrs(name, codeVal, defaults, nil, globals)
	}
	if n <= 4 {
		b := &pyFuncDirectBundle4{
			fn: PyFunction{
				Header: ObjectHeader{
					Kind: KindFunction,
					Type: FunctionType,
				},
				Name:     name,
				Code:     codeVal,
				Defaults: defaults,
				Globals:  globals,
			},
		}
		copy(b.vals[:n], directVals)
		b.fn.Closure = b.vals[:n]
		v := Value{num: 0, ptr: &b.fn.Header}
		ownInitial(v)
		return v
	}
	vals := make([]Value, n)
	copy(vals, directVals)
	obj := &PyFunction{
		Header: ObjectHeader{
			Kind: KindFunction,
			Type: FunctionType,
		},
		Name:     name,
		Code:     codeVal,
		Defaults: defaults,
		Closure:  vals,
		Globals:  globals,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// NewFunctionValWithGlobalsAndClosure constructs a heap-allocated KindFunction Value bound to module globals and closure cells.
func NewFunctionValWithGlobalsAndClosure(name string, codeVal Value, defaults []Value, closure []Value, globals *PyDict) Value {
	return NewFunctionValWithCellPtrs(name, codeVal, defaults, closure, globals)
}

// AsFunction performs a zero-cost offset-0 downcast from Value to *PyFunction.
func (v Value) AsFunction() *PyFunction {
	return (*PyFunction)(unsafe.Pointer(v.ptr))
}

// IsCallable returns true if the value is callable in Python.
func IsCallable(v Value) bool {
	if v.IsType() {
		return true
	}
	if v.IsFunction() || v.IsBuiltinFunc() {
		return true
	}
	switch v.Kind() {
	case KindBoundMethod, KindClassMethod, KindStaticMethod:
		return true
	}
	tp := v.Type()
	if tp == nil {
		return false
	}
	if fn, _, ok := tp.LookupMRO(DunderCall); ok && fn.HeaderPtr() != nil && !fn.IsUnbound() {
		return true
	}
	return false
}

// NewBoundMethodVal constructs a heap-allocated KindBoundMethod Value binding self to fn.
func NewBoundMethodVal(self, fn Value) Value {
	obj := &PyBoundMethod{
		Header: ObjectHeader{
			Kind: KindBoundMethod,
			Type: BoundMethodType,
		},
		Self: self,
		Func: fn,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// AsBoundMethod performs a zero-cost offset-0 downcast from Value to *PyBoundMethod.
func (v Value) AsBoundMethod() *PyBoundMethod {
	return (*PyBoundMethod)(unsafe.Pointer(v.ptr))
}

// NewPropertyVal constructs a heap-allocated KindProperty data descriptor Value.
func NewPropertyVal(fget, fset, fdel Value) Value {
	return NewPropertyValOfType(PropertyType, fget, fset, fdel)
}

// NewPropertyValOfType constructs a heap-allocated KindProperty data descriptor
// Value with an explicit descriptor type (property, member_descriptor, or
// getset_descriptor).
func NewPropertyValOfType(tp *PyType, fget, fset, fdel Value) Value {
	obj := &PyProperty{
		Header: ObjectHeader{
			Kind:  KindProperty,
			Flags: FlagDataDescriptor,
			Type:  tp,
		},
		FGet: fget,
		FSet: fset,
		FDel: fdel,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// AsProperty performs a zero-cost offset-0 downcast from Value to *PyProperty.
func (v Value) AsProperty() *PyProperty {
	return (*PyProperty)(unsafe.Pointer(v.ptr))
}

// NewSuperVal constructs a heap-allocated KindSuper proxy Value for cooperative MRO resolution.
func NewSuperVal(thisClass *PyType, self Value) Value {
	obj := &PySuper{
		Header: ObjectHeader{
			Kind: KindSuper,
			Type: SuperType,
		},
		ThisClass: thisClass,
		Self:      self,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// AsSuper performs a zero-cost offset-0 downcast from Value to *PySuper.
func (v Value) AsSuper() *PySuper {
	return (*PySuper)(unsafe.Pointer(v.ptr))
}

// PyMemberDescr represents a member descriptor exposed for __slots__.
type PyMemberDescr struct {
	Header    ObjectHeader
	Owner     *PyType
	Name      Value
	SlotIndex int
}

var _ [0 - unsafe.Offsetof(PyMemberDescr{}.Header)]byte

// NewMemberDescr constructs a heap-allocated KindMemberDescr data descriptor Value.
func NewMemberDescr(owner *PyType, name Value, slotIndex int) Value {
	obj := &PyMemberDescr{
		Header: ObjectHeader{
			Kind:  KindMemberDescr,
			Flags: FlagDataDescriptor,
			Type:  MemberDescrType,
		},
		Owner:     owner,
		Name:      name,
		SlotIndex: slotIndex,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// AsMemberDescr performs a zero-cost offset-0 downcast from Value to *PyMemberDescr.
func (v Value) AsMemberDescr() *PyMemberDescr {
	return (*PyMemberDescr)(unsafe.Pointer(v.ptr))
}

func memberDescrTpDescrGet(ctx *ExecContext, descr, obj Value, owner *PyType) Value {
	if obj.IsNone() || obj.IsUnbound() {
		return descr
	}
	md := descr.AsMemberDescr()
	if obj.IsTuple() && IsSubclass(obj.Type(), md.Owner) {
		t := obj.AsTuple()
		if t.Attrs != nil {
			if v, ok := t.Attrs.Get(md.Name); ok && !v.IsUnbound() {
				return v
			}
		}
		ctx.Raise(NewException(AttributeErrorType, "'"+md.Owner.Name+"' object has no attribute '"+md.Name.AsString()+"'"))
		return NoneVal()
	}
	if obj.IsDict() && IsSubclass(obj.Type(), md.Owner) {
		d := obj.AsDict()
		if d.Attrs != nil {
			if v, ok := d.Attrs.Get(md.Name); ok && !v.IsUnbound() {
				return v
			}
		}
		ctx.Raise(NewException(AttributeErrorType, "'"+md.Owner.Name+"' object has no attribute '"+md.Name.AsString()+"'"))
		return NoneVal()
	}
	if obj.IsList() && IsSubclass(obj.Type(), md.Owner) {
		l := obj.AsList()
		if l.Attrs != nil {
			if v, ok := l.Attrs.Get(md.Name); ok && !v.IsUnbound() {
				return v
			}
		}
		ctx.Raise(NewException(AttributeErrorType, "'"+md.Owner.Name+"' object has no attribute '"+md.Name.AsString()+"'"))
		return NoneVal()
	}
	if obj.IsSet() && IsSubclass(obj.Type(), md.Owner) {
		s := obj.AsSet()
		if s.Attrs != nil {
			if v, ok := s.Attrs.Get(md.Name); ok && !v.IsUnbound() {
				return v
			}
		}
		ctx.Raise(NewException(AttributeErrorType, "'"+md.Owner.Name+"' object has no attribute '"+md.Name.AsString()+"'"))
		return NoneVal()
	}
	if obj.IsModule() && IsSubclass(obj.Type(), md.Owner) {
		m := obj.AsModule()
		if m.Dict != nil {
			if v, ok := m.Dict.Get(md.Name); ok && !v.IsUnbound() {
				return v
			}
		}
		ctx.Raise(NewException(AttributeErrorType, "'"+md.Owner.Name+"' object has no attribute '"+md.Name.AsString()+"'"))
		return NoneVal()
	}
	if !obj.IsInstance() {
		ctx.Raise(NewException(TypeErrorType, "descriptor '"+md.Name.AsString()+"' for '"+md.Owner.Name+"' objects doesn't apply to a '"+obj.Type().Name+"' object"))
		return NoneVal()
	}
	inst := obj.AsInstance()
	if md.SlotIndex < 0 || md.SlotIndex >= len(inst.Slots) {
		ctx.Raise(NewException(AttributeErrorType, "'"+md.Owner.Name+"' object has no attribute '"+md.Name.AsString()+"'"))
		return NoneVal()
	}
	val := inst.Slots[md.SlotIndex]
	if val.IsUnbound() {
		ctx.Raise(NewException(AttributeErrorType, "'"+md.Owner.Name+"' object has no attribute '"+md.Name.AsString()+"'"))
		return NoneVal()
	}
	return val
}

func memberDescrTpDescrSet(ctx *ExecContext, descr, obj, value Value) {
	md := descr.AsMemberDescr()
	if obj.IsTuple() && IsSubclass(obj.Type(), md.Owner) {
		t := obj.AsTuple()
		if t.Attrs == nil {
			t.Attrs = NewDictVal(4).AsDict()
		}
		if value.IsUnbound() {
			t.Attrs.Delete(md.Name)
			return
		}
		t.Attrs.Set(md.Name, value)
		return
	}
	if obj.IsDict() && IsSubclass(obj.Type(), md.Owner) {
		d := obj.AsDict()
		if d.Attrs == nil {
			d.Attrs = NewDictVal(4).AsDict()
		}
		if value.IsUnbound() {
			d.Attrs.Delete(md.Name)
			return
		}
		d.Attrs.Set(md.Name, value)
		return
	}
	if obj.IsList() && IsSubclass(obj.Type(), md.Owner) {
		l := obj.AsList()
		if l.Attrs == nil {
			l.Attrs = NewDictVal(4).AsDict()
		}
		if value.IsUnbound() {
			l.Attrs.Delete(md.Name)
			return
		}
		l.Attrs.Set(md.Name, value)
		return
	}
	if obj.IsSet() && IsSubclass(obj.Type(), md.Owner) {
		s := obj.AsSet()
		if s.Attrs == nil {
			s.Attrs = NewDictVal(4).AsDict()
		}
		if value.IsUnbound() {
			s.Attrs.Delete(md.Name)
			return
		}
		s.Attrs.Set(md.Name, value)
		return
	}
	if obj.IsModule() && IsSubclass(obj.Type(), md.Owner) {
		m := obj.AsModule()
		if m.Dict == nil {
			m.Dict = NewDictVal(4).AsDict()
		}
		if value.IsUnbound() {
			m.Dict.Delete(md.Name)
			return
		}
		m.Dict.Set(md.Name, value)
		return
	}
	if !obj.IsInstance() {
		ctx.Raise(NewException(TypeErrorType, "descriptor '"+md.Name.AsString()+"' for '"+md.Owner.Name+"' objects doesn't apply to a '"+obj.Type().Name+"' object"))
		return
	}
	inst := obj.AsInstance()
	if md.SlotIndex < 0 || md.SlotIndex >= len(inst.Slots) {
		ctx.Raise(NewException(AttributeErrorType, "'"+md.Owner.Name+"' object has no attribute '"+md.Name.AsString()+"'"))
		return
	}
	if value.IsUnbound() && inst.Slots[md.SlotIndex].IsUnbound() {
		ctx.Raise(NewException(AttributeErrorType, "'"+md.Owner.Name+"' object has no attribute '"+md.Name.AsString()+"'"))
		return
	}
	inst.SetSlotOwned(md.SlotIndex, value)
}

// PyClassMethod represents a Python classmethod descriptor.
type PyClassMethod struct {
	Header      ObjectHeader
	Callable    Value
	BindBuiltin bool
}

var _ [0 - unsafe.Offsetof(PyClassMethod{}.Header)]byte

// NewClassMethodVal constructs a heap-allocated KindClassMethod descriptor Value.
func NewClassMethodVal(fn Value) Value {
	obj := &PyClassMethod{
		Header: ObjectHeader{
			Kind: KindClassMethod,
			Type: ClassMethodType,
		},
		Callable: fn,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// NewBuiltinClassMethodVal constructs a classmethod descriptor for a C
// METH_CLASS method. Binding it yields a builtin_function_or_method, matching
// CPython's C-method binding rather than a Python method object.
func NewBuiltinClassMethodVal(fn Value) Value {
	obj := &PyClassMethod{
		Header: ObjectHeader{
			Kind: KindClassMethod,
			Type: ClassMethodType,
		},
		Callable:    fn,
		BindBuiltin: true,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// AsClassMethod performs a zero-cost offset-0 downcast from Value to *PyClassMethod.
func (v Value) AsClassMethod() *PyClassMethod {
	return (*PyClassMethod)(unsafe.Pointer(v.ptr))
}

func classMethodDescrGet(ctx *ExecContext, descr, obj Value, owner *PyType) Value {
	cm := descr.AsClassMethod()
	var selfType *PyType
	switch {
	case owner != nil:
		selfType = owner
	case !obj.IsNone() && !obj.IsUnbound():
		selfType = obj.Type()
	default:
		selfType = ObjectType
	}
	if cm.BindBuiltin {
		clsVal := TypeVal(selfType)
		callable := cm.Callable
		name := "cmethod"
		if callable.Kind() == KindBuiltinFunc {
			name = callable.AsBuiltinFunc().Name
		}
		return NewBuiltinFuncVal(name, func(ctx *ExecContext, _ Value, args []Value, kwnames []Value) Value {
			callArgs := make([]Value, 0, len(args)+1)
			callArgs = append(callArgs, clsVal)
			callArgs = append(callArgs, args...)
			return ctx.Call(callable, callArgs, kwnames)
		})
	}
	return NewBoundMethodVal(TypeVal(selfType), cm.Callable)
}

func classMethodTpCall(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
	if len(args) != 1 {
		ctx.Raise(NewException(TypeErrorType, "classmethod() takes exactly one argument"))
		return NoneVal()
	}
	return NewClassMethodVal(args[0])
}

// PyStaticMethod represents a Python staticmethod descriptor.
type PyStaticMethod struct {
	Header   ObjectHeader
	Callable Value
}

var _ [0 - unsafe.Offsetof(PyStaticMethod{}.Header)]byte

// NewStaticMethodVal constructs a heap-allocated KindStaticMethod descriptor Value.
func NewStaticMethodVal(fn Value) Value {
	obj := &PyStaticMethod{
		Header: ObjectHeader{
			Kind: KindStaticMethod,
			Type: StaticMethodType,
		},
		Callable: fn,
	}
	v := Value{num: 0, ptr: &obj.Header}
	ownInitial(v)
	return v
}

// AsStaticMethod performs a zero-cost offset-0 downcast from Value to *PyStaticMethod.
func (v Value) AsStaticMethod() *PyStaticMethod {
	return (*PyStaticMethod)(unsafe.Pointer(v.ptr))
}

func staticMethodDescrGet(ctx *ExecContext, descr, obj Value, owner *PyType) Value {
	sm := descr.AsStaticMethod()
	return sm.Callable
}

func staticMethodTpCall(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
	if callable.IsType() {
		if len(args) != 1 {
			ctx.Raise(NewException(TypeErrorType, "staticmethod() takes exactly one argument"))
			return NoneVal()
		}
		return NewStaticMethodVal(args[0])
	}
	if callable.IsStaticMethod() {
		inner := callable.AsStaticMethod().Callable
		if inner.IsFunction() {
			return functionTpCall(ctx, inner, args, kwnames)
		}
		if inner.IsBuiltinFunc() {
			return inner.AsBuiltinFunc().Fn(ctx, inner, args, kwnames)
		}
		if tpCall := inner.Type().Slots.TpCall; tpCall != nil {
			return tpCall(ctx, inner, args, kwnames)
		}
	}
	ctx.Raise(NewException(TypeErrorType, "staticmethod object is not callable"))
	return NoneVal()
}

// methodWrapperTpGetAttr surfaces the CPython 3.10+ descriptor metadata that
// classmethod/staticmethod wrappers expose by default: __func__, __wrapped__ and
// the wrapped callable's __name__/__qualname__/__doc__/__module__/__annotations__.
// Anything else falls through to the normal wrapper attribute lookup (__get__,
// the wrapper's own __dict__, ...). Decorators such as @fixture rely on this to
// introspect the function underneath a @staticmethod.
func methodWrapperTpGetAttr(ctx *ExecContext, wrapper, wrapped, name Value) Value {
	if name.StringEquals("__func__") || name.StringEquals("__wrapped__") {
		return wrapped
	}
	if name.StringEquals("__name__") || name.StringEquals("__qualname__") ||
		name.StringEquals("__doc__") || name.StringEquals("__module__") ||
		name.StringEquals("__annotations__") {
		return GetAttrCtx(ctx, wrapped, name)
	}
	return objectGetAttr(ctx, wrapper, name)
}

func staticMethodTpGetAttr(ctx *ExecContext, obj, name Value) Value {
	return methodWrapperTpGetAttr(ctx, obj, obj.AsStaticMethod().Callable, name)
}

func classMethodTpGetAttr(ctx *ExecContext, obj, name Value) Value {
	return methodWrapperTpGetAttr(ctx, obj, obj.AsClassMethod().Callable, name)
}

// Descriptor and Callable TypeSlot implementations.

func functionDescrGet(ctx *ExecContext, descr, obj Value, owner *PyType) Value {
	if obj.IsNone() || obj.IsUnbound() {
		return descr
	}
	return NewBoundMethodVal(obj, descr)
}

func builtinFuncDescrGet(ctx *ExecContext, descr, obj Value, owner *PyType) Value {
	if obj.IsNone() || obj.IsUnbound() {
		return descr
	}
	bf := descr.AsBuiltinFunc()
	if bf.NoBind {
		return descr
	}
	return NewBoundMethodVal(obj, descr)
}

// FunctionBuiltinsHook returns the builtins namespace (a dict) for function
// objects whose globals do not carry a __builtins__ entry. Set by the VM.
var FunctionBuiltinsHook func() Value

// newFunctionFromArgs implements types.FunctionType(code, globals, name=None,
// argdefs=None, closure=None, kwdefaults=None).
func newFunctionFromArgs(args []Value, kwnames []Value) Value {
	names := []string{"code", "globals", "name", "argdefs", "closure", "kwdefaults"}
	slots := make([]Value, len(names))
	set := make([]bool, len(names))
	npos := len(args) - len(kwnames)
	if npos > len(names) {
		panic("TypeError: function() takes at most 6 arguments")
	}
	for i := range npos {
		slots[i], set[i] = args[i], true
	}
	for i, kn := range kwnames {
		found := false
		for j, n := range names {
			if kn.StringEquals(n) {
				if set[j] {
					panic("TypeError: function() got multiple values for argument '" + n + "'")
				}
				slots[j], set[j] = args[npos+i], true
				found = true
				break
			}
		}
		if !found {
			panic("TypeError: function() got an unexpected keyword argument '" + kn.AsString() + "'")
		}
	}
	if !set[0] || !set[1] {
		panic("TypeError: function() missing required argument 'code' or 'globals'")
	}
	if !slots[0].IsCode() {
		panic("TypeError: function() argument 'code' must be code, not " + slots[0].Type().Name)
	}
	if !slots[1].IsDict() {
		panic("TypeError: function() argument 'globals' must be dict, not " + slots[1].Type().Name)
	}
	var defaults, closure []Value
	if set[3] && !slots[3].IsNone() {
		if !slots[3].IsTuple() {
			panic("TypeError: arg 4 (defaults) must be None or tuple")
		}
		defaults = slots[3].AsTuple().Items
	}
	if set[4] && !slots[4].IsNone() {
		if !slots[4].IsTuple() {
			panic("TypeError: arg 5 (closure) must be tuple")
		}
		closure = slots[4].AsTuple().Items
	}
	name := ""
	if set[2] && !slots[2].IsNone() {
		if !slots[2].IsAnyString() {
			panic("TypeError: arg 3 (name) must be None or string")
		}
		name = slots[2].AsString()
	} else if CodeInspectorHook != nil {
		if n := CodeInspectorHook.Name(slots[0]); n != "" {
			name = n
		}
	}
	var fv Value
	if CodeInspectorHook != nil && CodeInspectorHook.DirectCaptureCount(slots[0]) > 0 && len(closure) > 0 {
		raw := make([]Value, len(closure))
		for i, cv := range closure {
			if cv.IsCell() {
				raw[i] = cv.AsCell().Get()
			} else {
				raw[i] = cv
			}
		}
		fv = NewFunctionValWithDirectCaptures(name, slots[0], defaults, raw, slots[1].AsDict())
	} else {
		fv = NewFunctionValWithGlobalsAndClosure(name, slots[0], defaults, closure, slots[1].AsDict())
	}
	if set[5] && !slots[5].IsNone() {
		if !slots[5].IsDict() {
			panic("TypeError: arg 6 (kwdefaults) must be None or dict")
		}
		fv.AsFunction().KwDefaults = slots[5].AsDict()
	}
	return fv
}

func functionTpCall(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
	if callable.IsType() && callable.AsType() == FunctionType {
		return newFunctionFromArgs(args, kwnames)
	}
	if ctx != nil && ctx.CallHook != nil {
		if ctx.SP+len(args) > len(ctx.Stack) {
			ctx.ensureStack(ctx.SP + len(args))
		}
		base := ctx.SP
		copy(ctx.Stack[base:base+len(args)], args)
		return ctx.CallHook(ctx, callable, base, len(args), kwnames)
	}
	if AcquireExecContextHook != nil {
		tmpCtx, release := AcquireExecContextHook()
		defer release()
		if tmpCtx != nil && tmpCtx.CallHook != nil && tmpCtx.SP+len(args) <= len(tmpCtx.Stack) {
			base := tmpCtx.SP
			copy(tmpCtx.Stack[base:base+len(args)], args)
			return tmpCtx.CallHook(tmpCtx, callable, base, len(args), kwnames)
		}
	}
	panic("val: cannot call Python bytecode function without active VM ExecContext")
}

func functionTpGetAttr(ctx *ExecContext, obj, name Value) Value {
	fn := obj.AsFunction()
	if name.ptr == &tagInlineStr {
		if name.StringEquals("__doc__") {
			if fn.Dict != nil {
				if v, ok := fn.Dict.Get(name); ok {
					return v
				}
			}
			if CodeInspectorHook != nil && fn.Code.ptr != nil {
				docVal := CodeInspectorHook.Doc(fn.Code)
				if !docVal.IsNone() && docVal.ptr != nil {
					return docVal
				}
			}
			return NoneVal()
		}
		if name.StringEquals("__annotate__") {
			if fn.Dict != nil {
				if v, ok := fn.Dict.Get(name); ok {
					return v
				}
			}
			return NoneVal()
		}
		if fn.Dict != nil {
			if v, ok := fn.Dict.Get(name); ok {
				return v
			}
		}
		return objectGetAttr(ctx, obj, name)
	}
	nameStr := name.AsString()
	switch nameStr {
	case "__name__":
		return InternString(fn.Name)
	case "__qualname__":
		if fn.Dict != nil {
			if v, ok := fn.Dict.Get(name); ok {
				return v
			}
		}
		if CodeInspectorHook != nil && fn.Code.ptr != nil {
			qn := CodeInspectorHook.QualName(fn.Code)
			if qn != "" {
				return InternString(qn)
			}
		}
		return InternString(fn.Name)
	case "__module__":
		if fn.Dict != nil {
			if v, ok := fn.Dict.Get(name); ok {
				return v
			}
		}
		if fn.Globals != nil {
			if modVal, ok := fn.Globals.Get(strName); ok {
				return modVal
			}
		}
		return strBuiltins
	case "__code__":
		return fn.Code
	case "__defaults__":
		if fn.Dict != nil {
			if v, ok := fn.Dict.Get(name); ok {
				return v
			}
		}
		if len(fn.Defaults) > 0 {
			return NewTupleVal(fn.Defaults...)
		}
		return NoneVal()
	case "__kwdefaults__":
		if fn.Dict != nil {
			if v, ok := fn.Dict.Get(name); ok {
				return v
			}
		}
		if fn.KwDefaults != nil {
			return ObjectVal(&fn.KwDefaults.Header)
		}
		return NoneVal()
	case "__closure__":
		if fn.Dict != nil {
			if v, ok := fn.Dict.Get(name); ok {
				return v
			}
		}
		if len(fn.CellPtrs) > 0 {
			items := make([]Value, len(fn.CellPtrs))
			for i, c := range fn.CellPtrs {
				items[i] = ObjectVal(&c.Header)
			}
			return NewTupleFromSlice(items)
		}
		if len(fn.Closure) > 0 {
			// Direct-captured immutable values: lazily materialize and cache PyCells
			// in fn.CellPtrs so repeated reads preserve f.__closure__[i] identity.
			cells := make([]*PyCell, len(fn.Closure))
			items := make([]Value, len(fn.Closure))
			for i, v := range fn.Closure {
				if v.IsCell() {
					cells[i] = v.AsCell()
					items[i] = v
				} else {
					cv := NewCellVal(v)
					cells[i] = cv.AsCell()
					items[i] = cv
				}
			}
			fn.CellPtrs = cells
			return NewTupleFromSlice(items)
		}
		return NoneVal()
	case "__globals__":
		if fn.Globals != nil {
			return ObjectVal(&fn.Globals.Header)
		}
		return NewDictVal(4)
	case "__builtins__":
		if fn.Globals != nil {
			if b, ok := fn.Globals.Get(strDunderBuiltins); ok {
				if b.IsModule() {
					return ObjectVal(&b.AsModule().Dict.Header)
				}
				return b
			}
		}
		if FunctionBuiltinsHook != nil {
			return FunctionBuiltinsHook()
		}
		return NewDictVal(4)
	case "__dict__":
		if fn.Dict == nil {
			fn.Dict = NewDictVal(4).AsDict()
		}
		return ObjectVal(&fn.Dict.Header)
	case "__doc__":
		if fn.Dict != nil {
			if v, ok := fn.Dict.Get(name); ok {
				return v
			}
		}
		if CodeInspectorHook != nil && fn.Code.ptr != nil {
			docVal := CodeInspectorHook.Doc(fn.Code)
			if !docVal.IsNone() && docVal.ptr != nil {
				return docVal
			}
		}
		return NoneVal()
	case "__annotations__":
		if fn.Dict != nil {
			if ann, ok := fn.Dict.Get(name); ok {
				return ann
			}
		}
		// Lazy PEP 649 deferred annotation evaluation
		if fn.Dict != nil {
			if annotateFn, ok := fn.Dict.Get(strAnnotate); ok && !annotateFn.IsNone() {
				var annDict Value
				if ctx != nil && ctx.CallHook != nil {
					base := ctx.SP
					ctx.Stack[base] = Int64Val(1) // format 1 = inspect.VALUE
					annDict = ctx.CallHook(ctx, annotateFn, base, 1, nil)
					if ctx.HasException() {
						return NoneVal()
					}
				}
				if annDict.IsDict() {
					fn.Dict.Set(name, annDict)
					return annDict
				}
			}
		}
		emptyDict := NewDictVal(4)
		if fn.Dict == nil {
			fn.Dict = NewDictVal(4).AsDict()
		}
		fn.Dict.Set(name, emptyDict)
		return emptyDict
	case "__annotate__":
		if fn.Dict != nil {
			if v, ok := fn.Dict.Get(strAnnotate); ok {
				return v
			}
		}
		return NoneVal()
	}
	if fn.Dict != nil {
		if v, ok := fn.Dict.Get(name); ok {
			return v
		}
	}
	return objectGetAttr(ctx, obj, name)
}

func functionTpSetAttr(ctx *ExecContext, obj, name, value Value) Value {
	fn := obj.AsFunction()
	nameStr := name.AsString()
	switch nameStr {
	case "__defaults__":
		if value.IsTuple() {
			fn.Defaults = value.AsTuple().Items
		} else if value.IsNone() {
			fn.Defaults = nil
		}
	case "__kwdefaults__":
		if value.IsDict() {
			fn.KwDefaults = value.AsDict()
		} else if value.IsNone() {
			fn.KwDefaults = nil
		}
	case "__code__":
		if value.IsCode() {
			fn.Code = value
		}
	case "__name__":
		if value.IsAnyString() {
			fn.Name = value.AsString()
		}
	}
	if fn.Dict == nil {
		fn.Dict = NewDictVal(4).AsDict()
	}
	fn.Dict.Set(InternValue(name), value)
	return NoneVal()
}

func builtinFuncTpCall(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
	return callable.AsBuiltinFunc().Fn(ctx, callable, args, kwnames)
}

func boundMethodTpCall(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
	if callable.IsType() {
		if len(args) != 2 || len(kwnames) != 0 {
			ctx.Raise(NewException(TypeErrorType, "method expected 2 arguments, got"+strconv.Itoa(len(args))))
			return NoneVal()
		}
		if args[1].IsNone() {
			ctx.Raise(NewException(TypeErrorType, "method() arg 2 must not be None"))
			return NoneVal()
		}
		return NewBoundMethodVal(args[1], args[0])
	}
	bm := callable.AsBoundMethod()
	fn := bm.Func
	if ctx != nil && ctx.SP+1+len(args) <= len(ctx.Stack) {
		base := ctx.SP
		ctx.Stack[base] = bm.Self
		copy(ctx.Stack[base+1:base+1+len(args)], args)
		if fn.IsBuiltinFunc() {
			return fn.AsBuiltinFunc().Fn(ctx, fn, ctx.Stack[base:base+1+len(args)], kwnames)
		}
		if ctx.CallHook != nil {
			return ctx.CallHook(ctx, fn, base, 1+len(args), kwnames)
		}
	}
	buf := make([]Value, 1+len(args))
	buf[0] = bm.Self
	copy(buf[1:], args)
	if fn.IsBuiltinFunc() {
		return fn.AsBuiltinFunc().Fn(ctx, fn, buf, kwnames)
	}
	if tpCall := fn.Type().Slots.TpCall; tpCall != nil {
		return tpCall(ctx, fn, buf, kwnames)
	}
	panic("val: bound method target is not callable")
}

func boundMethodTpGetAttr(ctx *ExecContext, obj, name Value) Value {
	bm := obj.AsBoundMethod()
	if name.StringEquals("__func__") || name.StringEquals("__wrapped__") {
		return bm.Func
	}
	if name.StringEquals("__self__") {
		return bm.Self
	}
	interned := InternValue(name)
	if descr, _, found := BoundMethodType.LookupMRO(interned); found {
		descrType := descr.Type()
		if descrType.Slots.TpDescrGet != nil {
			return descrType.Slots.TpDescrGet(ctx, descr, obj, BoundMethodType)
		}
		return descr
	}
	if bm.Func.HeaderPtr() != nil {
		return GetAttrCtx(ctx, bm.Func, name)
	}
	return objectGetAttr(ctx, obj, name)
}

func propertyDescrGet(ctx *ExecContext, descr, obj Value, owner *PyType) Value {
	prop := descr.AsProperty()
	if obj.IsNone() || obj.IsUnbound() {
		return descr
	}
	if prop.FGet.ptr == nil || prop.FGet.IsNone() {
		ctx.Raise(NewException(AttributeErrorType, "unreadable attribute"))
		return NoneVal()
	}
	return ctx.Invoke1(prop.FGet, obj)
}

func propertyDescrSet(ctx *ExecContext, descr, obj, value Value) {
	prop := descr.AsProperty()
	if value.IsUnbound() {
		if prop.FDel.ptr == nil || prop.FDel.IsNone() {
			ctx.Raise(NewException(AttributeErrorType, "property has no deleter"))
			return
		}
		ctx.Invoke1(prop.FDel, obj)
		return
	}
	if prop.FSet.ptr == nil || prop.FSet.IsNone() {
		ctx.Raise(NewException(AttributeErrorType, "can't set attribute"))
		return
	}
	ctx.Invoke2(prop.FSet, obj, value)
}

func superGetAttr(ctx *ExecContext, superObj, name Value) Value {
	v, ok := superGetAttrOptional(ctx, superObj, name)
	if !ok {
		if ctx != nil {
			if !ctx.HasException() {
				ctx.Raise(NewLazyAttributeErrorCtx(ctx, superObj.Type(), InternValue(name)))
			}
			return NoneVal()
		}
		interned := InternValue(name)
		ctx.Raise(NewException(AttributeErrorType, "'super' object has no attribute '"+interned.AsString()+"'"))
		return NoneVal()
	}
	return v
}

func superGetAttrOptional(ctx *ExecContext, superObj, name Value) (Value, bool) {
	sup := superObj.AsSuper()
	interned := InternValue(name)
	var selfType *PyType
	var selfObj Value
	if sup.Self.IsType() && IsSubclass(sup.Self.AsType(), sup.ThisClass) {
		selfType = sup.Self.AsType()
		selfObj = NoneVal()
	} else {
		selfType = sup.Self.Type()
		selfObj = sup.Self
	}
	descr, _, ok := selfType.LookupMROAfter(sup.ThisClass, interned)
	if !ok {
		return NoneVal(), false
	}
	if descrGet := descr.Type().Slots.TpDescrGet; descrGet != nil {
		return descrGet(ctx, descr, selfObj, selfType), true
	}
	return descr, true
}

var (
	ObjectNewBuiltin  Value
	ObjectInitBuiltin Value
)

func callInitSubclass(ctx *ExecContext, t *PyType, kwArgs []Value, kwnames []Value) {
	if len(t.Bases) == 0 {
		return
	}
	initSubclassFn, _, ok := t.LookupMROAfter(t, DunderInitSubclass)
	if !ok {
		return
	}
	if initSubclassFn.Kind() == KindClassMethod {
		initSubclassFn = initSubclassFn.AsClassMethod().Callable
	}
	tVal := TypeVal(t)
	totalArgs := 1 + len(kwArgs)
	if len(kwnames) > 0 {
		t.Flags |= FlagInitSubclassKwDone
	}
	if ctx != nil && ctx.CallHook != nil && ctx.SP+totalArgs <= len(ctx.Stack) {
		base := ctx.SP
		ctx.Stack[base] = tVal
		copy(ctx.Stack[base+1:base+totalArgs], kwArgs)
		ctx.CallHook(ctx, initSubclassFn, base, totalArgs, kwnames)
	} else {
		callArgs := make([]Value, totalArgs)
		callArgs[0] = tVal
		copy(callArgs[1:], kwArgs)
		if initSubclassFn.IsBuiltinFunc() {
			initSubclassFn.AsBuiltinFunc().Fn(ctx, initSubclassFn, callArgs, kwnames)
		} else if tpCall := initSubclassFn.Type().Slots.TpCall; tpCall != nil {
			tpCall(ctx, initSubclassFn, callArgs, kwnames)
		}
	}
}

func initTypeDescriptorsAndSubclasses(ctx *ExecContext, t *PyType, kwArgs []Value, kwnames []Value) {
	InstallHeapWeakrefDescriptor(t)
	tVal := TypeVal(t)
	// Descriptor Notification (__set_name__)
	if t.Dict != nil {
		for _, item := range t.Dict.Items() {
			attrVal := item.Value
			if !attrVal.IsNone() && attrVal.HeaderPtr() != nil {
				if setNameFn, _, ok := attrVal.Type().LookupMRO(DunderSetName); ok {
					if ctx != nil && ctx.CallHook != nil && ctx.SP+3 <= len(ctx.Stack) {
						base := ctx.SP
						ctx.Stack[base] = attrVal
						ctx.Stack[base+1] = tVal
						ctx.Stack[base+2] = item.Key
						ctx.CallHook(ctx, setNameFn, base, 3, nil)
					} else if setNameFn.IsBuiltinFunc() {
						setNameFn.AsBuiltinFunc().Fn(ctx, setNameFn, []Value{attrVal, tVal, item.Key}, nil)
					} else if tpCall := setNameFn.Type().Slots.TpCall; tpCall != nil {
						tpCall(ctx, setNameFn, []Value{attrVal, tVal, item.Key}, nil)
					}
				}
			}
		}
	}
	// Subclass Notification (__init_subclass__)
	callInitSubclass(ctx, t, kwArgs, kwnames)
}

//go:noinline
func ensureModuleName(ctx *ExecContext, dict *PyDict) {
	if dict == nil {
		return
	}
	if _, ok := dict.Get(strModule); ok {
		return
	}
	if CallerModuleHook != nil && ctx != nil {
		if mod := CallerModuleHook(ctx); mod.IsAnyString() {
			dict.Set(strModule, mod)
			return
		}
	}
}

func typeTpCall(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
	cls := callable.AsType()
	posCount := len(args) - len(kwnames)
	if cls == TypeType || (posCount >= 4 && args[0].IsType() && IsSubclass(args[0].AsType(), TypeType)) {
		if posCount == 1 && len(kwnames) == 0 {
			return TypeVal(args[0].Type())
		}
		var nameArg, basesArg, dictArg Value
		metacls := cls
		matched := false
		if posCount == 3 {
			nameArg = args[0]
			basesArg = args[1]
			dictArg = args[2]
			matched = true

			// Check if bases require a derived metaclass
			var bases []*PyType
			if basesArg.IsTuple() {
				for _, b := range basesArg.AsTuple().Items {
					if b.IsType() {
						bases = append(bases, b.AsType())
					}
				}
			} else if basesArg.IsType() {
				bases = []*PyType{basesArg.AsType()}
			}
			for _, b := range bases {
				bMeta := b.Header.Type
				if bMeta == nil {
					bMeta = TypeType
				}
				if IsSubclass(bMeta, metacls) {
					metacls = bMeta
				}
			}
			if metacls != cls {
				if ctx != nil && ctx.CallHook != nil && ctx.SP+len(args) <= len(ctx.Stack) {
					base := ctx.SP
					copy(ctx.Stack[base:base+len(args)], args)
					return ctx.CallHook(ctx, TypeVal(metacls), base, len(args), kwnames)
				} else if tpCall := metacls.Slots.TpCall; tpCall != nil {
					return tpCall(ctx, TypeVal(metacls), args, kwnames)
				}
			}
		} else if posCount >= 4 && args[0].IsType() {
			metacls = args[0].AsType()
			nameArg = args[1]
			basesArg = args[2]
			dictArg = args[3]
			matched = true
		}
		if matched {
			name := nameArg.AsString()
			var bases []*PyType
			if basesArg.IsTuple() {
				for _, b := range basesArg.AsTuple().Items {
					if b.IsType() {
						bases = append(bases, b.AsType())
					}
				}
			} else if basesArg.IsType() {
				bases = []*PyType{basesArg.AsType()}
			}
			var dict *PyDict
			if dictArg.IsDict() {
				dict = dictArg.AsDict()
			} else if !dictArg.IsNone() && dictArg.ptr != nil {
				dict = NewDictVal(16).AsDict()
				if itemsFn, _, ok := dictArg.Type().LookupMRO(strItems); ok {
					itemsVal := ctx.Invoke1(itemsFn, dictArg)
					if tpIter := itemsVal.Type().Slots.TpIter; tpIter != nil {
						itVal := tpIter(ctx, itemsVal)
						if itNext := itVal.Type().Slots.TpIterNext; itNext != nil {
							for {
								pair, status := itNext(ctx, itVal)
								if status == IterExhausted {
									break
								}
								if pair.IsTuple() && len(pair.AsTuple().Items) == 2 {
									dict.Set(pair.AsTuple().Items[0], pair.AsTuple().Items[1])
								}
							}
						}
					}
				}
			}
			ensureModuleName(ctx, dict)
			t, err := NewType(name, bases, dict)
			if err != nil {
				ctx.Raise(NewException(TypeErrorType, err.Error()))
				return NoneVal()
			}
			t.Flags |= FlagHeapType
			if metacls != nil && metacls != TypeType {
				t.Header.Type = metacls
			}
			var kwArgs []Value
			if len(kwnames) > 0 {
				kwArgs = args[len(args)-len(kwnames):]
			}
			initTypeDescriptorsAndSubclasses(ctx, t, kwArgs, kwnames)
			return TypeVal(t)
		}
	}

	if cls.Native == nil && cls.Slots.TpCall != nil && cls.dunderCall.ptr == nil && ((cls.Flags&FlagHeapType) == 0 || ((cls.dunderNew.ptr == nil || cls.dunderNew.ptr == ObjectNewBuiltin.ptr) && !cls.HasInit())) {
		return cls.Slots.TpCall(ctx, callable, args, kwnames)
	}

	if cls != nil && posCount == 1 && len(kwnames) == 0 && len(args) == 1 && !cls.HasInit() &&
		hasOnlyPrimRootSlot(cls) && cls.dunderNew.ptr != nil {
		if instFast, ok := tryFastPrimitiveDunderNew2(cls.dunderNew.ptr, cls, args[0]); ok {
			return instFast
		}
	}

	var inst Value
	if cls.dunderNew.ptr != nil {
		totalNewArgs := 1 + len(args)
		if ctx != nil {
			if ctx.SP+totalNewArgs > len(ctx.Stack) {
				ctx.ensureStack(ctx.SP + totalNewArgs)
			}
			base := ctx.SP
			ctx.Stack[base] = callable
			copy(ctx.Stack[base+1:base+totalNewArgs], args)
			switch {
			case cls.dunderNew.IsBuiltinFunc():
				ctx.SP = base + totalNewArgs
				inst = cls.dunderNew.AsBuiltinFunc().Fn(ctx, cls.dunderNew, ctx.Stack[base:base+totalNewArgs], kwnames)
				ctx.SP = base
			case ctx.CallHook != nil:
				inst = ctx.CallHook(ctx, cls.dunderNew, base, totalNewArgs, kwnames)
			default:
				if tpCall := cls.dunderNew.Type().Slots.TpCall; tpCall != nil {
					ctx.SP = base + totalNewArgs
					inst = tpCall(ctx, cls.dunderNew, ctx.Stack[base:base+totalNewArgs], kwnames)
					ctx.SP = base
				}
			}
		} else {
			newArgs := make([]Value, totalNewArgs)
			newArgs[0] = callable
			copy(newArgs[1:], args)
			if cls.dunderNew.IsBuiltinFunc() {
				inst = cls.dunderNew.AsBuiltinFunc().Fn(ctx, cls.dunderNew, newArgs, kwnames)
			} else if tpCall := cls.dunderNew.Type().Slots.TpCall; tpCall != nil {
				inst = tpCall(ctx, cls.dunderNew, newArgs, kwnames)
			}
		}
	} else {
		inst = NewInstanceOfType(cls)
	}

	if IsSubclass(inst.Type(), cls) {
		if inst.IsType() && len(kwnames) > 0 && (inst.AsType().Flags&FlagInitSubclassKwDone) == 0 {
			consumedByMeta := false
			if cls.dunderNew.IsFunction() && CodeInspectorHook != nil {
				fnCode := cls.dunderNew.AsFunction().Code
				if fnCode.ptr != nil {
					vnames := CodeInspectorHook.VarNames(fnCode)
					for _, kn := range kwnames {
						for _, vn := range vnames {
							if StringEquals(vn, kn) {
								consumedByMeta = true
								break
							}
						}
						if consumedByMeta {
							break
						}
					}
				}
			}
			if !consumedByMeta {
				kwArgs := args[len(args)-len(kwnames):]
				callInitSubclass(ctx, inst.AsType(), kwArgs, kwnames)
			}
		}
		instType := inst.Type()
		if instType.HasInit() {
			initFn := instType.DunderInitVal()
			totalInitArgs := 1 + len(args)
			if ctx != nil {
				if ctx.SP+totalInitArgs > len(ctx.Stack) {
					ctx.ensureStack(ctx.SP + totalInitArgs)
				}
				base := ctx.SP
				ctx.Stack[base] = inst
				copy(ctx.Stack[base+1:base+totalInitArgs], args)
				switch {
				case initFn.IsBuiltinFunc():
					ctx.SP = base + totalInitArgs
					initFn.AsBuiltinFunc().Fn(ctx, initFn, ctx.Stack[base:base+totalInitArgs], kwnames)
					ctx.SP = base
				case ctx.CallHook != nil:
					ctx.CallHook(ctx, initFn, base, totalInitArgs, kwnames)
				default:
					if tpCall := initFn.Type().Slots.TpCall; tpCall != nil {
						ctx.SP = base + totalInitArgs
						tpCall(ctx, initFn, ctx.Stack[base:base+totalInitArgs], kwnames)
						ctx.SP = base
					}
				}
			} else {
				buf := make([]Value, totalInitArgs)
				buf[0] = inst
				copy(buf[1:], args)
				if initFn.IsBuiltinFunc() {
					initFn.AsBuiltinFunc().Fn(ctx, initFn, buf, kwnames)
				} else if tpCall := initFn.Type().Slots.TpCall; tpCall != nil {
					tpCall(ctx, initFn, buf, kwnames)
				}
			}
		}
	}
	return inst
}

// Built-in TypeSlots for primitive and collection types.

func intNbAbs(ctx *ExecContext, a Value) Value {
	x := a.AsInt64()
	if x < 0 {
		if x == math.MinInt64 {
			return subInt64Overflow(0, x)
		}
		return Int64Val(-x)
	}
	return a
}

func floatNbAbs(ctx *ExecContext, a Value) Value {
	return Float64Val(math.Abs(a.AsFloat64()))
}

func bigIntNbAbs(ctx *ExecContext, a Value) Value {
	obj := &PyBigInt{Header: ObjectHeader{Kind: KindBigInt, Type: BigIntType}}
	obj.Val.Abs(&a.AsBigInt().Val)
	return Value{num: 0, ptr: &obj.Header}
}

func strSqLen(ctx *ExecContext, a Value) int64 {
	return int64(a.StringLen())
}

func sequenceIndexInt64(ctx *ExecContext, idxVal Value, seqName string) (int64, bool) {
	if idxVal.IsInt64() {
		return idxVal.AsInt64(), true
	}
	return sequenceIndexInt64Slow(ctx, idxVal, seqName)
}

func sequenceIndexInt64Slow(ctx *ExecContext, idxVal Value, seqName string) (int64, bool) {
	switch {
	case idxVal.IsBool():
		if idxVal.AsBool() {
			return 1, true
		}
		return 0, true
	case idxVal.IsBigInt():
		bi := &idxVal.AsBigInt().Val
		if !bi.IsInt64() {
			RaiseIndexError(ctx, "cannot fit 'int' into an index-sized integer")
			return 0, false
		}
		return bi.Int64(), true
	default:
		if tp := idxVal.Type(); tp != nil {
			if idxFn, _, ok := tp.LookupMRO(strIndex); ok {
				res := ctx.Invoke1(idxFn, idxVal)
				if ctx != nil && ctx.HasException() {
					return 0, false
				}
				if res.IsInt64() {
					return res.AsInt64(), true
				}
				if res.IsBool() {
					if res.AsBool() {
						return 1, true
					}
					return 0, true
				}
				if res.IsBigInt() {
					bi := &res.AsBigInt().Val
					if !bi.IsInt64() {
						RaiseIndexError(ctx, "cannot fit 'int' into an index-sized integer")
						return 0, false
					}
					return bi.Int64(), true
				}
				tpName := "object"
				if rtp := res.Type(); rtp != nil {
					tpName = rtp.Name
				}
				raiseTypeError(ctx, "__index__ returned non-int (type "+tpName+")")
				return 0, false
			}
		}
		tpName := "object"
		if tp := idxVal.Type(); tp != nil {
			tpName = tp.Name
		}
		raiseTypeError(ctx, seqName+" indices must be integers or slices, not "+tpName)
		return 0, false
	}
}

func strSqItem(ctx *ExecContext, a, idxVal Value) Value {
	idx64, ok := sequenceIndexInt64(ctx, idxVal, "string")
	if !ok {
		return NoneVal()
	}
	idx := int(idx64)
	s := a.AsString()
	if isASCII(s) {
		if idx < 0 {
			idx += len(s)
		}
		if idx < 0 || idx >= len(s) {
			if ctx != nil {
				ctx.Raise(NewIndexError("string index out of range"))
				return NoneVal()
			}
			ctx.Raise(NewException(IndexErrorType, "string index out of range"))
			return NoneVal()
		}
		return SmallStringVal(s[idx : idx+1])
	}
	if a.ptr != nil && a.ptr.Kind == KindString {
		if p := (*PyString)(unsafe.Pointer(a.ptr)).RuneCache.Load(); p != nil {
			runes := *p
			if idx < 0 {
				idx += len(runes)
			}
			if idx < 0 || idx >= len(runes) {
				if ctx != nil {
					ctx.Raise(NewIndexError("string index out of range"))
					return NoneVal()
				}
				ctx.Raise(NewException(IndexErrorType, "string index out of range"))
				return NoneVal()
			}
			return NewStringVal(string(runes[idx]))
		}
	}
	if idx >= 0 {
		b := 0
		cur := 0
		for b < len(s) {
			if s[b] < 0x80 {
				if cur == idx {
					return SmallStringVal(s[b : b+1])
				}
				b++
				cur++
				continue
			}
			_, sz := utf8.DecodeRuneInString(s[b:])
			if cur == idx {
				return NewStringVal(s[b : b+sz])
			}
			b += sz
			cur++
		}
	} else {
		need := -idx
		b := len(s)
		seen := 0
		for b > 0 {
			if s[b-1] < 0x80 {
				b--
				seen++
				if seen == need {
					return SmallStringVal(s[b : b+1])
				}
				continue
			}
			_, sz := utf8.DecodeLastRuneInString(s[:b])
			b -= sz
			seen++
			if seen == need {
				return NewStringVal(s[b : b+sz])
			}
		}
	}
	if ctx != nil {
		ctx.Raise(NewIndexError("string index out of range"))
		return NoneVal()
	}
	ctx.Raise(NewException(IndexErrorType, "string index out of range"))
	return NoneVal()
}

func strMpSubscript(ctx *ExecContext, a, idxVal Value) Value {
	if idxVal.IsSlice() {
		sl := idxVal.AsSlice()
		s := a.AsString()
		if isASCII(s) {
			start, stop, step, sliceLen, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, len(s))
			if err != nil {
				panic(err.Error())
			}
			if sliceLen == 0 {
				return SmallStringVal("")
			}
			if step == 1 {
				return NewStringVal(s[start:stop])
			}
			out := make([]byte, sliceLen)
			cur := start
			for i := range sliceLen {
				out[i] = s[cur]
				cur += step
			}
			return strTranslateOwnedBytes(out)
		}
		var cachedRunes []rune
		if a.ptr != nil && a.ptr.Kind == KindString {
			if p := (*PyString)(unsafe.Pointer(a.ptr)).RuneCache.Load(); p != nil {
				cachedRunes = *p
			}
		}
		if cachedRunes != nil {
			start, stop, step, sliceLen, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, len(cachedRunes))
			if err != nil {
				panic(err.Error())
			}
			if sliceLen == 0 {
				return SmallStringVal("")
			}
			if step == 1 {
				return NewStringVal(string(cachedRunes[start:stop]))
			}
			resRunes := make([]rune, sliceLen)
			cur := start
			for i := range sliceLen {
				resRunes[i] = cachedRunes[cur]
				cur += step
			}
			return NewStringVal(string(resRunes))
		}
		nRunes := utf8.RuneCountInString(s)
		start, stop, step, sliceLen, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, nRunes)
		if err != nil {
			panic(err.Error())
		}
		if sliceLen == 0 {
			return SmallStringVal("")
		}
		if step == 1 {
			bStart, bEnd := 0, len(s)
			cur := 0
			for i := 0; i < len(s); {
				if cur == start {
					bStart = i
				}
				if cur == stop {
					bEnd = i
					break
				}
				if s[i] < 0x80 {
					i++
				} else {
					_, sz := utf8.DecodeRuneInString(s[i:])
					i += sz
				}
				cur++
			}
			return NewStringVal(s[bStart:bEnd])
		}
		if step > 1 {
			out := make([]byte, 0, sliceLen*2)
			target := start
			picked := 0
			cur := 0
			for i := 0; i < len(s) && picked < sliceLen; {
				if s[i] < 0x80 {
					if cur == target {
						out = append(out, s[i])
						picked++
						target += step
					}
					i++
					cur++
					continue
				}
				_, sz := utf8.DecodeRuneInString(s[i:])
				if cur == target {
					out = append(out, s[i:i+sz]...)
					picked++
					target += step
				}
				i += sz
				cur++
			}
			return strTranslateOwnedBytes(out)
		}
		runes := StringValRunes(a)
		resRunes := make([]rune, sliceLen)
		cur := start
		for i := range sliceLen {
			resRunes[i] = runes[cur]
			cur += step
		}
		return NewStringVal(string(resRunes))
	}
	return strSqItem(ctx, a, idxVal)
}

func listSqLen(ctx *ExecContext, a Value) int64 {
	return int64(a.AsList().Len())
}

func listSqItem(ctx *ExecContext, a, idxVal Value) Value {
	idx64, ok := sequenceIndexInt64(ctx, idxVal, "list")
	if !ok {
		return NoneVal()
	}
	val, ok := a.AsList().Get(int(idx64))
	if !ok {
		ctx.Raise(NewException(IndexErrorType, "list index out of range"))
		return NoneVal()
	}
	return val
}

func listMpSubscript(ctx *ExecContext, a, idxVal Value) Value {
	if idxVal.IsSlice() {
		sl := idxVal.AsSlice()
		items := a.AsList().Items
		start, stop, step, sliceLen, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, len(items))
		if err != nil {
			panic(err.Error())
		}
		if sliceLen == 0 {
			return NewListVal()
		}
		if step == 1 {
			res := make([]Value, sliceLen)
			copy(res, items[start:stop])
			return NewListFromOwnedSlice(res)
		}
		res := make([]Value, sliceLen)
		cur := start
		for i := range sliceLen {
			res[i] = items[cur]
			cur += step
		}
		return NewListFromOwnedSlice(res)
	}
	return listSqItem(ctx, a, idxVal)
}

func listSqAssItem(ctx *ExecContext, a, idxVal, val Value) Value {
	idx64, ok := sequenceIndexInt64(ctx, idxVal, "list")
	if !ok {
		return NoneVal()
	}
	if !a.AsList().Set(int(idx64), val) {
		ctx.Raise(NewException(IndexErrorType, "list assignment index out of range"))
		return NoneVal()
	}
	return NoneVal()
}

func listMpAssSubscript(ctx *ExecContext, a, idxVal, val Value) Value {
	if idxVal.IsSlice() {
		sl := idxVal.AsSlice()
		l := a.AsList()
		start, stop, step, sliceLen, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, len(l.Items))
		if err != nil {
			panic(err.Error())
		}
		var rhsItems []Value
		switch {
		case val.IsList():
			rhsItems = val.AsList().Items
		case val.IsTuple():
			rhsItems = val.AsTuple().Items
		default:
			func() {
				defer func() {
					if r := recover(); r != nil {
						ctx.Raise(NewException(TypeErrorType, "can only assign an iterable to a slice"))
						return
					}
				}()
				rhsItems = ExtractIterableItems(ctx, val)
			}()
		}
		if step == 1 {
			newItems := make([]Value, 0, len(l.Items)-sliceLen+len(rhsItems))
			newItems = append(newItems, l.Items[:start]...)
			newItems = append(newItems, rhsItems...)
			newItems = append(newItems, l.Items[stop:]...)
			l.Items = newItems
			ArenaSyncListFromGo(a)
			return NoneVal()
		}
		if len(rhsItems) != sliceLen {
			ctx.Raise(NewException(ValueErrorType, "attempt to assign sequence of size X to extended slice of size Y"))
			return NoneVal()
		}
		cur := start
		for i := range sliceLen {
			l.Items[cur] = rhsItems[i]
			cur += step
		}
		ArenaSyncListFromGo(a)
		return NoneVal()
	}
	return listSqAssItem(ctx, a, idxVal, val)
}

func tupleSqLen(ctx *ExecContext, a Value) int64 {
	return int64(len(a.AsTuple().Items))
}

func tupleSqItem(ctx *ExecContext, a, idxVal Value) Value {
	idx64, ok := sequenceIndexInt64(ctx, idxVal, "tuple")
	if !ok {
		return NoneVal()
	}
	items := a.AsTuple().Items
	idx := int(idx64)
	if idx < 0 {
		idx += len(items)
	}
	if idx < 0 || idx >= len(items) {
		ctx.Raise(NewException(IndexErrorType, "tuple index out of range"))
		return NoneVal()
	}
	return items[idx]
}

func tupleMpSubscript(ctx *ExecContext, a, idxVal Value) Value {
	if idxVal.IsSlice() {
		sl := idxVal.AsSlice()
		items := a.AsTuple().Items
		start, stop, step, sliceLen, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, len(items))
		if err != nil {
			panic(err.Error())
		}
		if sliceLen == 0 {
			return EmptyTupleVal()
		}
		if step == 1 {
			// Zero-copy sub-slice view! 0 element copies!
			return NewTupleView(items[start:stop:stop])
		}
		return newStridedTuple(items, start, step, sliceLen)
	}
	return tupleSqItem(ctx, a, idxVal)
}

func unwrapBytesObj(v Value) *PyBytes {
	if v.ptr != nil {
		if v.ptr.Kind == KindBytes {
			return v.AsBytes()
		}
		if v.ptr.Kind == KindInstance {
			inst := v.AsInstance()
			if len(inst.Slots) > 0 && inst.Slots[0].IsBytes() {
				return inst.Slots[0].AsBytes()
			}
		}
	}
	return v.AsBytes()
}

func bytesSqLen(ctx *ExecContext, a Value) int64 {
	return int64(len(unwrapBytesObj(a).Data))
}

func bytesTpAsBuffer(ctx *ExecContext, obj Value, view *PyBuffer, flags int) error {
	return unwrapBytesObj(obj).GetBuffer(ctx, view, flags)
}

func bytesMpSubscript(ctx *ExecContext, a, idxVal Value) Value {
	data := unwrapBytesObj(a).Data
	if idxVal.IsSlice() {
		sl := idxVal.AsSlice()
		start, stop, step, sliceLen, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, len(data))
		if err != nil {
			panic(err.Error())
		}
		if sliceLen == 0 {
			return NewBytesVal(nil)
		}
		if step == 1 {
			// Zero-copy sub-slice view! 0 bytes copied!
			return NewBytesVal(data[start:stop:stop])
		}
		buf, m := allocZeroedBytes(sliceLen)
		cur := start
		for i := range sliceLen {
			buf[i] = data[cur]
			cur += step
		}
		obj := &PyBytes{
			Header: ObjectHeader{Kind: KindBytes, Type: BytesType},
			Data:   buf,
		}
		attachByteMapping(obj, m)
		return Value{num: 0, ptr: &obj.Header}
	}
	idx64, ok := sequenceIndexInt64(ctx, idxVal, "byte")
	if !ok {
		return NoneVal()
	}
	idx := int(idx64)
	if idx < 0 {
		idx += len(data)
	}
	if idx < 0 || idx >= len(data) {
		ctx.Raise(NewException(IndexErrorType, "index out of range"))
		return NoneVal()
	}
	return Int64Val(int64(data[idx]))
}

func byteArraySqLen(ctx *ExecContext, a Value) int64 {
	return int64(len(a.AsByteArray().Bytes()))
}

func byteArrayTpAsBuffer(ctx *ExecContext, obj Value, view *PyBuffer, flags int) error {
	return obj.AsByteArray().GetBuffer(ctx, view, flags)
}

func byteArrayMpSubscript(ctx *ExecContext, a, idxVal Value) Value {
	ba := a.AsByteArray()
	ba.mu.RLock()
	defer ba.mu.RUnlock()
	data := ba.Bytes()
	if idxVal.IsSlice() {
		sl := idxVal.AsSlice()
		start, stop, step, sliceLen, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, len(data))
		if err != nil {
			panic(err.Error())
		}
		if sliceLen == 0 {
			return NewByteArrayVal(nil)
		}
		if step == 1 {
			res := make([]byte, sliceLen)
			copy(res, data[start:stop])
			return NewByteArrayVal(res)
		}
		res := make([]byte, sliceLen)
		cur := start
		for i := range sliceLen {
			res[i] = data[cur]
			cur += step
		}
		return NewByteArrayVal(res)
	}
	idx64, ok := sequenceIndexInt64(ctx, idxVal, "bytearray")
	if !ok {
		return NoneVal()
	}
	idx := int(idx64)
	if idx < 0 {
		idx += len(data)
	}
	if idx < 0 || idx >= len(data) {
		ctx.Raise(NewException(IndexErrorType, "bytearray index out of range"))
		return NoneVal()
	}
	return Int64Val(int64(data[idx]))
}

func byteArrayMpAssSubscript(ctx *ExecContext, a, idxVal, val Value) Value {
	ba := a.AsByteArray()
	ba.mu.Lock()
	defer ba.mu.Unlock()
	if idxVal.IsSlice() {
		sl := idxVal.AsSlice()
		start, stop, step, sliceLen, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, len(ba.Bytes()))
		if err != nil {
			panic(err.Error())
		}
		var rhsBytes []byte
		switch {
		case val.IsBytes():
			rhsBytes = val.AsBytes().Data
		case val.IsByteArray():
			rhsBytes = val.AsByteArray().Bytes()
		case val.IsMemoryView():
			rhsBytes = val.AsMemoryView().Bytes()
		default:
			ctx.Raise(NewException(TypeErrorType, "can't set slice with non-bytes-like object"))
			return NoneVal()
		}
		if step == 1 {
			capacity := len(ba.Bytes()) - sliceLen + len(rhsBytes)
			var newData []byte
			var mapping *byteMapping
			if capacity >= LargeBufferThreshold {
				buf, m := allocZeroedBytes(capacity)
				newData = buf[:0]
				mapping = m
			} else {
				newData = make([]byte, 0, capacity)
			}
			newData = append(newData, ba.Bytes()[:start]...)
			newData = append(newData, rhsBytes...)
			newData = append(newData, ba.Bytes()[stop:]...)
			ba.SetBytes(newData)
			if mapping != nil {
				attachByteMapping(ba, mapping)
			}
			return NoneVal()
		}
		if len(rhsBytes) != sliceLen {
			ctx.Raise(NewException(ValueErrorType, "attempt to assign sequence of size X to extended slice of size Y"))
			return NoneVal()
		}
		cur := start
		for i := range sliceLen {
			ba.Bytes()[cur] = rhsBytes[i]
			cur += step
		}
		return NoneVal()
	}
	idx := int(idxVal.AsInt64())
	if idx < 0 {
		idx += len(ba.Bytes())
	}
	if idx < 0 || idx >= len(ba.Bytes()) {
		ctx.Raise(NewException(IndexErrorType, "bytearray assignment index out of range"))
		return NoneVal()
	}
	b := val.AsInt64()
	if b < 0 || b > 255 {
		ctx.Raise(NewException(ValueErrorType, "byte must be in range(0, 256)"))
		return NoneVal()
	}
	ba.Bytes()[idx] = byte(b)
	return NoneVal()
}

func memoryViewSqLen(ctx *ExecContext, a Value) int64 {
	mv := a.AsMemoryView()
	if mv.NDim > 0 {
		return int64(mv.Dim(0))
	}
	if mv.ItemSize > 1 {
		return int64(len(mv.Bytes()) / mv.ItemSize)
	}
	return int64(len(mv.Bytes()))
}

func memoryViewTpAsBuffer(ctx *ExecContext, obj Value, view *PyBuffer, flags int) error {
	return obj.AsMemoryView().GetBuffer(ctx, view, flags)
}

func memoryViewMpSubscript(ctx *ExecContext, a, idxVal Value) Value {
	mv := a.AsMemoryView()
	if mv.released {
		ctx.Raise(NewException(ValueErrorType, "operation on released memoryview"))
		return NoneVal()
	}
	// Fast path: 1D contiguous int indexing without shape/strides allocation.
	// Covers bytes/bytearray and cast 1D views which store Dim0/Stride0 inline.
	if (idxVal.IsInt64() || idxVal.IsBool()) && mv.NDim == 1 && len(mv.Shape) <= 1 {
		var n, stride int
		if len(mv.Shape) == 1 {
			n = mv.Shape[0]
			if len(mv.Strides) == 1 {
				stride = mv.Strides[0]
			} else if mv.NDim == 1 {
				stride = mv.Stride0
				if stride == 0 {
					stride = mv.ItemSize
					if stride == 0 {
						stride = 1
					}
				}
			}
		} else {
			n = mv.Dim0
			stride = mv.Stride0
			if stride == 0 {
				stride = mv.ItemSize
				if stride == 0 {
					stride = 1
				}
			}
		}
		itemSize := mv.ItemSize
		if itemSize == 0 {
			itemSize = 1
		}
		// Only take fast path when contiguous (stride == itemSize).
		if stride == itemSize {
			idx := int(idxVal.AsInt64())
			if idx < 0 {
				idx += n
			}
			if idx < 0 || idx >= n {
				ctx.Raise(NewException(IndexErrorType, "index out of bounds"))
				return NoneVal()
			}
			format := mv.Format
			if format == "" {
				format = "B"
			}
			return decodeValue(mv.Bytes(), idx*itemSize, format, itemSize)
		}
	}
	shape := mvEffectiveShape(mv)
	strides := mvEffectiveStrides(mv)
	itemSize := mv.ItemSize
	if itemSize == 0 {
		itemSize = 1
	}
	format := mv.Format
	if format == "" {
		format = "B"
	}
	ndim := len(shape)

	// Slice on first dimension (PEP 3118: mv[start:stop:step] keeps ndim).
	if idxVal.IsSlice() {
		sl := idxVal.AsSlice()
		start, _, step, sliceLen, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, shape[0])
		if err != nil {
			panic(err.Error())
		}
		byteOffset := start * strides[0]
		newShape := append([]int(nil), shape...)
		newShape[0] = sliceLen
		newStrides := append([]int(nil), strides...)
		if step != 1 {
			newStrides[0] = strides[0] * step
		}
		if sliceLen == 0 {
			return mvSubview(mv, byteOffset, newShape, newStrides)
		}
		return mvSubview(mv, byteOffset, newShape, newStrides)
	}

	// Multi-index (tuple) or single int.
	var indices []int
	switch {
	case idxVal.IsTuple():
		tup := idxVal.AsTuple().Items
		for _, it := range tup {
			if !it.IsInt64() && !it.IsBool() {
				ctx.Raise(NewException(TypeErrorType, "memoryview indices must be integers or slices"))
				return NoneVal()
			}
			indices = append(indices, int(it.AsInt64()))
		}
	case idxVal.IsInt64() || idxVal.IsBool():
		indices = []int{int(idxVal.AsInt64())}
	default:
		ctx.Raise(NewException(TypeErrorType, "memoryview indices must be integers, slices, or tuples of integers"))
		return NoneVal()
	}

	if len(indices) == 0 {
		return a
	}
	if len(indices) > ndim {
		ctx.Raise(NewException(IndexErrorType, "too many indices for memoryview"))
		return NoneVal()
	}
	offset := 0
	for dim, raw := range indices {
		dimLen := shape[dim]
		idx := raw
		if idx < 0 {
			idx += dimLen
		}
		if idx < 0 || idx >= dimLen {
			ctx.Raise(NewException(IndexErrorType, "index out of bounds"))
			return NoneVal()
		}
		offset += idx * strides[dim]
	}
	// Scalar access when all dims indexed; otherwise subview dropping leading dims.
	if len(indices) == ndim {
		return decodeValue(mv.Bytes(), offset, format, itemSize)
	}
	// Subview: shape/strides from first unindexed dim onward.
	return mvSubview(mv, offset, shape[len(indices):], strides[len(indices):])
}

func memoryViewMpAssSubscript(ctx *ExecContext, a, idxVal, val Value) Value {
	mv := a.AsMemoryView()
	if mv.released {
		ctx.Raise(NewException(ValueErrorType, "operation on released memoryview"))
		return NoneVal()
	}
	if mv.ReadOnly {
		ctx.Raise(NewException(TypeErrorType, "cannot modify read-only memoryview"))
		return NoneVal()
	}
	// Fast path: 1D contiguous scalar store without shape/strides allocation.
	if (idxVal.IsInt64() || idxVal.IsBool()) && mv.NDim == 1 && len(mv.Shape) <= 1 {
		var n, stride int
		if len(mv.Shape) == 1 {
			n = mv.Shape[0]
			if len(mv.Strides) == 1 {
				stride = mv.Strides[0]
			} else {
				stride = mv.Stride0
				if stride == 0 {
					stride = mv.ItemSize
					if stride == 0 {
						stride = 1
					}
				}
			}
		} else {
			n = mv.Dim0
			stride = mv.Stride0
			if stride == 0 {
				stride = mv.ItemSize
				if stride == 0 {
					stride = 1
				}
			}
		}
		itemSize := mv.ItemSize
		if itemSize == 0 {
			itemSize = 1
		}
		if stride == itemSize {
			idx := int(idxVal.AsInt64())
			if idx < 0 {
				idx += n
			}
			if idx < 0 || idx >= n {
				ctx.Raise(NewException(IndexErrorType, "index out of bounds"))
				return NoneVal()
			}
			fmtCode := mv.Format
			if fmtCode == "" {
				fmtCode = "B"
			}
			encodeValue(mv.Bytes(), idx*itemSize, val, fmtCode, itemSize)
			return NoneVal()
		}
	}
	shape := mvEffectiveShape(mv)
	strides := mvEffectiveStrides(mv)
	itemSize := mv.ItemSize
	if itemSize == 0 {
		itemSize = 1
	}
	fmtCode := mv.Format
	if fmtCode == "" {
		fmtCode = "B"
	}
	if idxVal.IsSlice() {
		sl := idxVal.AsSlice()
		start, stop, step, sliceLen, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, shape[0])
		if err != nil {
			panic(err.Error())
		}
		if step != 1 {
			ctx.Raise(NewException(NotImplementedErrorType, "non-contiguous memoryview slice assignment"))
			return NoneVal()
		}
		_ = stop
		var rhsBytes []byte
		switch {
		case val.IsBytes():
			rhsBytes = val.AsBytes().Data
		case val.IsByteArray():
			rhsBytes = val.AsByteArray().Bytes()
		case val.IsMemoryView():
			rhsBytes = val.AsMemoryView().Bytes()
		default:
			ctx.Raise(NewException(TypeErrorType, "must assign bytes-like object"))
			return NoneVal()
		}
		// For 1D byte views, length is in bytes; for typed views, count elements.
		expected := sliceLen
		if itemSize == 1 && len(shape) == 1 {
			expected = sliceLen * itemSize
		}
		if len(rhsBytes) != expected {
			ctx.Raise(NewException(ValueErrorType, "cannot resize memoryview"))
			return NoneVal()
		}
		byteOff := start * strides[0]
		// Fast path: contiguous 1D copy.
		if IsCContiguous(shape, strides, itemSize) {
			copy(mv.Bytes()[byteOff:byteOff+expected], rhsBytes)
			return NoneVal()
		}
		// Strided copy element by element.
		for i := range sliceLen {
			dstOff := byteOff + i*strides[0]
			srcOff := i * itemSize
			copy(mv.Bytes()[dstOff:dstOff+itemSize], rhsBytes[srcOff:srcOff+itemSize])
		}
		return NoneVal()
	}
	// Scalar assignment: single index or tuple multi-index.
	var indices []int
	switch {
	case idxVal.IsTuple():
		for _, it := range idxVal.AsTuple().Items {
			if !it.IsInt64() && !it.IsBool() {
				ctx.Raise(NewException(TypeErrorType, "memoryview indices must be integers"))
				return NoneVal()
			}
			indices = append(indices, int(it.AsInt64()))
		}
	case idxVal.IsInt64() || idxVal.IsBool():
		indices = []int{int(idxVal.AsInt64())}
	default:
		ctx.Raise(NewException(TypeErrorType, "memoryview indices must be integers"))
		return NoneVal()
	}
	if len(indices) != len(shape) {
		// Assignment requires full index; slice assignment handled above.
		ctx.Raise(NewException(IndexErrorType, "too few indices for memoryview"))
		return NoneVal()
	}
	offset := 0
	for dim, raw := range indices {
		dimLen := shape[dim]
		idx := raw
		if idx < 0 {
			idx += dimLen
		}
		if idx < 0 || idx >= dimLen {
			ctx.Raise(NewException(IndexErrorType, "index out of bounds"))
			return NoneVal()
		}
		offset += idx * strides[dim]
	}
	encodeValue(mv.Bytes(), offset, val, fmtCode, itemSize)
	return NoneVal()
}

func sliceGetAttr(ctx *ExecContext, obj, name Value) Value {
	sl := obj.AsSlice()
	attr := name.AsString()
	switch attr {
	case "start":
		return sl.Start
	case "stop":
		return sl.Stop
	case "step":
		return sl.Step
	default:
		return objectGetAttr(ctx, obj, name)
	}
}

func dictSqLen(ctx *ExecContext, a Value) int64 {
	return int64(a.AsDict().Len())
}

func dictMpSubscript(ctx *ExecContext, a, key Value) Value {
	v, ok := a.AsDict().Get(key)
	if !ok {
		if a.Type() != DictType && a.Type().dunderMissing.ptr != nil {
			return ctx.Invoke2(a.Type().dunderMissing, a, key)
		}
		ctx.Raise(NewException(KeyErrorType, key.String()))
		return NoneVal()
	}
	return v
}

func dictMpAssSubscript(ctx *ExecContext, a, key, val Value) Value {
	a.AsDict().Set(key, val)
	return NoneVal()
}

// Standard Zero-Allocation Vectorcall Native Built-in Functions.

// BuiltinLen implements the Python len(x) built-in with 0 heap allocations.
func BuiltinLen(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
	if len(args) != 1 || len(kwnames) != 0 {
		ctx.Raise(NewException(TypeErrorType, "len() takes exactly one positional argument"))
		return NoneVal()
	}
	x := args[0]
	if x.ptr == &tagInlineStr {
		s := x.AsString()
		if isASCII(s) {
			return Int64Val(int64(len(s)))
		}
		return Int64Val(int64(utf8.RuneCountInString(s)))
	}
	// The unboxed fast paths apply to exact built-in types only: a subclass may
	// override __len__, and len() must honour it (CPython resolves __len__ via
	// the type). Subclasses fall through to the SqLen slot installed by
	// syncDunderSlots.
	switch x.ptr.Kind {
	case KindList:
		if x.Type() == ListType {
			return Int64Val(int64(len(x.AsList().Items)))
		}
	case KindString:
		if x.Type() == StrType {
			s := x.AsStringObj().Data
			if isASCII(s) {
				return Int64Val(int64(len(s)))
			}
			return Int64Val(int64(utf8.RuneCountInString(s)))
		}
	case KindDict:
		if x.Type() == DictType {
			return Int64Val(int64(x.AsDict().Len()))
		}
	case KindTuple:
		if x.Type() == TupleType {
			return Int64Val(int64(len(x.AsTuple().Items)))
		}
	}
	sqLen := x.Type().Slots.SqLen
	if sqLen == nil {
		ctx.Raise(NewException(TypeErrorType, "object of type '"+x.Type().Name+"' has no len()"))
		return NoneVal()
	}
	return Int64Val(sqLen(ctx, x))
}

// BuiltinAbs implements the Python abs(x) built-in with 0 heap allocations.
func BuiltinAbs(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
	if len(args) != 1 || len(kwnames) != 0 {
		ctx.Raise(NewException(TypeErrorType, "abs() takes exactly one positional argument"))
		return NoneVal()
	}
	x := args[0]
	if x.ptr == &tagInt64 {
		i := int64(x.num)
		if i < 0 {
			if i == math.MinInt64 {
				return subInt64Overflow(0, i)
			}
			return Value{num: uint64(-i), ptr: &tagInt64}
		}
		return x
	}
	if x.ptr == &tagFloat64 {
		return Float64Val(math.Abs(math.Float64frombits(x.num)))
	}
	nbAbs := x.Type().Slots.NbAbs
	if nbAbs == nil {
		ctx.Raise(NewException(TypeErrorType, "bad operand type for abs(): '"+x.Type().Name+"'"))
		return NoneVal()
	}
	return nbAbs(ctx, x)
}

// Built-in function singletons.
var (
	BuiltinLenVal Value
	BuiltinAbsVal Value
)

func bytesNbAdd(ctx *ExecContext, a, b Value) Value {
	var aBytes, bBytes []byte
	if a.IsBytes() {
		aBytes = a.AsBytes().Data
	} else {
		ctx.Raise(NewException(TypeErrorType, "can't concat"+a.Type().Name+" to bytes"))
		return NoneVal()
	}
	switch {
	case b.IsBytes():
		bBytes = b.AsBytes().Data
	case b.IsByteArray():
		bBytes = b.AsByteArray().Bytes()
	default:
		ctx.Raise(NewException(TypeErrorType, "can't concat"+b.Type().Name+" to bytes"))
		return NoneVal()
	}
	return NewBytesFromConcat(aBytes, bBytes)
}

func byteArrayNbAdd(ctx *ExecContext, a, b Value) Value {
	var aBytes, bBytes []byte
	switch {
	case a.IsByteArray():
		ba := a.AsByteArray()
		ba.mu.RLock()
		aBytes = ba.Bytes()
		ba.mu.RUnlock()
	case a.IsBytes():
		aBytes = a.AsBytes().Data
	default:
		ctx.Raise(NewException(TypeErrorType, "can't concat"+a.Type().Name+" to bytearray"))
		return NoneVal()
	}

	switch {
	case b.IsByteArray():
		bb := b.AsByteArray()
		bb.mu.RLock()
		bBytes = bb.Data
		bb.mu.RUnlock()
	case b.IsBytes():
		bBytes = b.AsBytes().Data
	case b.IsMemoryView():
		bBytes = b.AsMemoryView().Bytes()
	default:
		ctx.Raise(NewException(TypeErrorType, "can't concat"+b.Type().Name+" to bytearray"))
		return NoneVal()
	}

	return NewByteArrayFromConcat(aBytes, bBytes)
}

func bytesNbMul(ctx *ExecContext, a, b Value) Value {
	var data []byte
	var n int64
	switch {
	case a.IsBytes() && (b.IsInt64() || b.IsBool()):
		data = a.AsBytes().Data
		n = b.AsInt64()
	case (a.IsInt64() || a.IsBool()) && b.IsBytes():
		data = b.AsBytes().Data
		n = a.AsInt64()
	default:
		return NotImplementedVal()
	}
	if n <= 0 {
		return NewBytesVal([]byte{})
	}
	return NewMappedRepeatedBytes(data, int(n))
}

func byteArrayNbMul(ctx *ExecContext, a, b Value) Value {
	var data []byte
	var n int64
	switch {
	case a.IsByteArray() && (b.IsInt64() || b.IsBool()):
		ba := a.AsByteArray()
		ba.mu.RLock()
		data = ba.Bytes()
		ba.mu.RUnlock()
		n = b.AsInt64()
	case (a.IsInt64() || a.IsBool()) && b.IsByteArray():
		ba := b.AsByteArray()
		ba.mu.RLock()
		data = ba.Bytes()
		ba.mu.RUnlock()
		n = a.AsInt64()
	default:
		return NotImplementedVal()
	}
	if n <= 0 {
		return NewByteArrayVal([]byte{})
	}
	return NewMappedRepeatedByteArray(data, int(n))
}

func bytesTpCall(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
	if len(args) == 0 {
		return NewBytesVal(nil)
	}
	arg := args[0]
	if arg.IsInt64() {
		n := int(arg.AsInt64())
		if n < 0 {
			ctx.Raise(NewException(ValueErrorType, "negative count"))
			return NoneVal()
		}
		return NewMappedBytesVal(n)
	}
	if arg.IsBytes() {
		return arg
	}
	if arg.IsByteArray() {
		ba := arg.AsByteArray()
		return NewMappedBytesFromBytes(ba.Bytes())
	}
	if arg.IsMemoryView() {
		mv := arg.AsMemoryView()
		return NewMappedBytesFromBytes(mv.Bytes())
	}
	if arg.IsAnyString() {
		// bytes(str) without encoding is an error; with encoding, use codec
		var encStr string
		errStr := "strict"
		if len(args) >= 2 && !args[1].IsNone() {
			if e, ok := strMethodArg(args[1]); ok {
				encStr = e
			} else {
				ctx.Raise(NewException(TypeErrorType, "bytes() argument 'encoding' must be str"))
				return NoneVal()
			}
		} else {
			ctx.Raise(NewException(TypeErrorType, "string argument without an encoding"))
			return NoneVal()
		}
		if len(args) >= 3 && !args[2].IsNone() {
			if e, ok := strMethodArg(args[2]); ok {
				errStr = e
			}
		}
		// kwnames for encoding/errors (rare for bytes(), but handle)
		if len(kwnames) > 0 {
			npos := len(args) - len(kwnames)
			for i, kn := range kwnames {
				name := kn.AsString()
				v := args[npos+i]
				if name == "encoding" && !v.IsNone() {
					if e, ok := strMethodArg(v); ok {
						encStr = e
					}
				} else if name == "errors" && !v.IsNone() {
					if e, ok := strMethodArg(v); ok {
						errStr = e
					}
				}
			}
		}
		s, _ := strMethodArg(arg)
		b, err := EncodeStringToBytes(s, encStr, errStr)
		if err != nil {
			if detail, ok := err.(*UnicodeEncodeDetail); ok {
				return RaiseUnicodeEncodeError(ctx, detail.Encoding, detail.Object, detail.Start, detail.End, detail.Reason)
			}
			ctx.Raise(NewException(LookupErrorType, err.Error()))
			return NoneVal()
		}
		return NewBytesVal(b)
	}
	if arg.IsList() {
		items := arg.AsList().Items
		buf, m := allocZeroedBytes(len(items))
		for i, it := range items {
			b := it.AsInt64()
			if b < 0 || b > 255 {
				ctx.Raise(NewException(ValueErrorType, "bytes must be in range(0, 256)"))
				return NoneVal()
			}
			buf[i] = byte(b)
		}
		obj := &PyBytes{
			Header: ObjectHeader{Kind: KindBytes, Type: BytesType},
			Data:   buf,
		}
		attachByteMapping(obj, m)
		return Value{num: 0, ptr: &obj.Header}
	}
	if arg.IsTuple() {
		items := arg.AsTuple().Items
		buf, m := allocZeroedBytes(len(items))
		for i, it := range items {
			b := it.AsInt64()
			if b < 0 || b > 255 {
				ctx.Raise(NewException(ValueErrorType, "bytes must be in range(0, 256)"))
				return NoneVal()
			}
			buf[i] = byte(b)
		}
		obj := &PyBytes{
			Header: ObjectHeader{Kind: KindBytes, Type: BytesType},
			Data:   buf,
		}
		attachByteMapping(obj, m)
		return Value{num: 0, ptr: &obj.Header}
	}
	// Fall back to general iterable extraction (generators, ranges, etc.)
	if ctx != nil {
		items := ExtractIterableItems(ctx, arg)
		res := make([]byte, len(items))
		for i, it := range items {
			b := it.AsInt64()
			if b < 0 || b > 255 {
				ctx.Raise(NewException(ValueErrorType, "bytes must be in range(0, 256)"))
				return NoneVal()
			}
			res[i] = byte(b)
		}
		return NewBytesVal(res)
	}
	ctx.Raise(NewException(TypeErrorType, "cannot convert '"+arg.Type().Name+"' object to bytes"))
	return NoneVal()
}

func byteArrayTpCall(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
	if len(args) == 0 {
		return NewByteArrayVal(nil)
	}
	arg := args[0]
	if arg.IsInt64() {
		n := int(arg.AsInt64())
		if n < 0 {
			ctx.Raise(NewException(ValueErrorType, "negative count"))
			return NoneVal()
		}
		return NewMappedByteArrayVal(n)
	}
	if arg.IsBytes() {
		return NewMappedByteArrayFromBytes(arg.AsBytes().Data)
	}
	if arg.IsByteArray() {
		ba := arg.AsByteArray()
		return NewMappedByteArrayFromBytes(ba.Bytes())
	}
	if arg.IsMemoryView() {
		mv := arg.AsMemoryView()
		return NewMappedByteArrayFromBytes(mv.Bytes())
	}
	if arg.IsAnyString() {
		var encStr string
		errStr := "strict"
		if len(args) >= 2 && !args[1].IsNone() {
			if e, ok := strMethodArg(args[1]); ok {
				encStr = e
			} else {
				ctx.Raise(NewException(TypeErrorType, "bytearray() argument 'encoding' must be str"))
				return NoneVal()
			}
		} else {
			ctx.Raise(NewException(TypeErrorType, "string argument without an encoding"))
			return NoneVal()
		}
		if len(args) >= 3 && !args[2].IsNone() {
			if e, ok := strMethodArg(args[2]); ok {
				errStr = e
			}
		}
		s, _ := strMethodArg(arg)
		b, err := EncodeStringToBytes(s, encStr, errStr)
		if err != nil {
			if detail, ok := err.(*UnicodeEncodeDetail); ok {
				return RaiseUnicodeEncodeError(ctx, detail.Encoding, detail.Object, detail.Start, detail.End, detail.Reason)
			}
			ctx.Raise(NewException(LookupErrorType, err.Error()))
			return NoneVal()
		}
		return NewByteArrayVal(b)
	}
	if arg.IsList() {
		items := arg.AsList().Items
		buf, m := allocZeroedBytes(len(items))
		for i, it := range items {
			b := it.AsInt64()
			if b < 0 || b > 255 {
				ctx.Raise(NewException(ValueErrorType, "byte must be in range(0, 256)"))
				return NoneVal()
			}
			buf[i] = byte(b)
		}
		obj := &PyByteArray{
			Header: ObjectHeader{Kind: KindByteArray, Type: ByteArrayType},
			Data:   buf,
		}
		attachByteMapping(obj, m)
		return Value{num: 0, ptr: &obj.Header}
	}
	if arg.IsTuple() {
		items := arg.AsTuple().Items
		buf, m := allocZeroedBytes(len(items))
		for i, it := range items {
			b := it.AsInt64()
			if b < 0 || b > 255 {
				ctx.Raise(NewException(ValueErrorType, "byte must be in range(0, 256)"))
				return NoneVal()
			}
			buf[i] = byte(b)
		}
		obj := &PyByteArray{
			Header: ObjectHeader{Kind: KindByteArray, Type: ByteArrayType},
			Data:   buf,
		}
		attachByteMapping(obj, m)
		return Value{num: 0, ptr: &obj.Header}
	}
	// Fall back to general iterable extraction (generators, ranges, etc.)
	if ctx != nil {
		items := ExtractIterableItems(ctx, arg)
		res := make([]byte, len(items))
		for i, it := range items {
			b := it.AsInt64()
			if b < 0 || b > 255 {
				ctx.Raise(NewException(ValueErrorType, "byte must be in range(0, 256)"))
				return NoneVal()
			}
			res[i] = byte(b)
		}
		return NewByteArrayVal(res)
	}
	ctx.Raise(NewException(TypeErrorType, "cannot convert '"+arg.Type().Name+"' object to bytearray"))
	return NoneVal()
}

func memoryViewTpCall(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
	if len(args) < 1 {
		ctx.Raise(NewException(TypeErrorType, "memoryview() takes at least 1 argument"))
		return NoneVal()
	}
	return NewMemoryViewVal(args[0])
}

func sliceTpCall(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
	if len(args) == 1 {
		return NewSliceVal(NoneVal(), args[0], NoneVal())
	}
	if len(args) == 2 {
		return NewSliceVal(args[0], args[1], NoneVal())
	}
	if len(args) >= 3 {
		return NewSliceVal(args[0], args[1], args[2])
	}
	ctx.Raise(NewException(TypeErrorType, "slice() takes at least 1 argument"))
	return NoneVal()
}

func typeMpSubscript(ctx *ExecContext, a, b Value) Value {
	if a.IsType() {
		if fn, _, ok := a.AsType().LookupMRO(strClassGetItem); ok {
			if fn.Kind() == KindClassMethod {
				fn = fn.AsClassMethod().Callable
			}
			return ctx.Invoke2(fn, a, b)
		}
	}
	clsName := a.Type().Name
	if a.IsType() {
		clsName = a.AsType().Name
	}
	argName := b.Type().Name
	if b.IsType() {
		argName = b.AsType().Name
	}
	t := MustNewType(clsName+"["+argName+"]", []*PyType{ObjectType}, nil)
	return TypeVal(t)
}

// canonicalCodeVarNames reorders the compiler's source-order varnames
// (positional, *args, keyword-only, **kwargs, locals) into CPython's
// co_varnames order (positional, keyword-only, *args, **kwargs, locals),
// which inspect._signature_from_function slicing depends on. Flag bits
// 0x04/0x08 are CO_VARARGS/CO_VARKEYWORDS (see pkg/vm flag constants).
func canonicalCodeVarNames(obj Value) []Value {
	names := CodeInspectorHook.VarNames(obj)
	argcount := CodeInspectorHook.ArgCount(obj)
	kwonly := CodeInspectorHook.KWOnlyArgCount(obj)
	flags := CodeInspectorHook.Flags(obj)
	hasVarArgs := flags&0x04 != 0
	hasVarKW := flags&0x08 != 0
	kwStart := argcount
	if hasVarArgs {
		kwStart++
	}
	kwEnd := kwStart + kwonly
	restStart := kwEnd
	if hasVarKW {
		restStart++
	}
	if argcount < 0 || kwonly < 0 || kwEnd > len(names) || restStart > len(names) {
		return names
	}
	out := make([]Value, 0, len(names))
	out = append(out, names[:argcount]...)
	out = append(out, names[kwStart:kwEnd]...)
	if hasVarArgs {
		out = append(out, names[argcount])
	}
	if hasVarKW {
		out = append(out, names[kwEnd])
	}
	out = append(out, names[restStart:]...)
	return out
}

func codeTpGetAttr(ctx *ExecContext, obj, name Value) Value {
	nameStr := name.AsString()
	if CodeInspectorHook != nil {
		switch nameStr {
		case "co_name":
			return InternString(CodeInspectorHook.Name(obj))
		case "co_qualname":
			return InternString(CodeInspectorHook.QualName(obj))
		case "co_filename":
			return InternString(CodeInspectorHook.FileName(obj))
		case "co_firstlineno":
			return Int64Val(int64(CodeInspectorHook.FirstLineNo(obj)))
		case "co_argcount":
			return Int64Val(int64(CodeInspectorHook.ArgCount(obj)))
		case "co_posonlyargcount":
			return Int64Val(int64(CodeInspectorHook.PosOnlyArgCount(obj)))
		case "co_kwonlyargcount":
			return Int64Val(int64(CodeInspectorHook.KWOnlyArgCount(obj)))
		case "co_varnames":
			return NewTupleVal(canonicalCodeVarNames(obj)...)
		case "co_nlocals":
			return Int64Val(int64(len(canonicalCodeVarNames(obj))))
		case "co_cellvars":
			return NewTupleVal(CodeInspectorHook.CellVars(obj)...)
		case "co_freevars":
			return NewTupleVal(CodeInspectorHook.FreeVars(obj)...)
		case "co_flags":
			return Int64Val(int64(CodeInspectorHook.Flags(obj)))
		case "co_linetable":
			return NewBytesVal(CodeInspectorHook.LineTable(obj))
		case "co_code":
			return NewBytesVal(CodeInspectorHook.CodeBytes(obj))
		case "co_consts":
			return NewTupleVal(CodeInspectorHook.Consts(obj)...)
		case "co_stacksize":
			return Int64Val(int64(CodeInspectorHook.StackSize(obj)))
		case "co_lines":
			return NewBuiltinFuncVal("co_lines", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
				spans := CodeInspectorHook.LineSpans(obj)
				items := make([]Value, len(spans))
				for i, s := range spans {
					if v, ok := s.(Value); ok {
						items[i] = v
					}
				}
				return NewIterVal(NewTupleVal(items...))
			})
		case "co_positions":
			return NewBuiltinFuncVal("co_positions", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
				var n int
				if CodeInspectorHook != nil {
					n = len(CodeInspectorHook.CodeBytes(obj))/2 + 8
				} else {
					n = 64
				}
				n = max(n, 16)
				n = min(n, 100000)
				items := make([]Value, n)
				none := NoneVal()
				for i := range items {
					items[i] = NewTupleVal(none, none, none, none)
				}
				return NewIterVal(NewTupleVal(items...))
			})
		case "replace":
			orig := obj
			return NewBuiltinFuncVal("replace", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
				if CodeReplaceHook == nil {
					ctx.Raise(NewException(AttributeErrorType, "'code' object has no attribute 'replace'"))
					return NoneVal()
				}
				npos := len(args) - len(kwnames)
				if npos != 0 {
					ctx.Raise(NewException(TypeErrorType, "replace() takes no positional arguments"))
					return NoneVal()
				}
				names := make([]string, len(kwnames))
				for i, kn := range kwnames {
					names[i] = kn.AsString()
				}
				var vals []Value
				if len(kwnames) > 0 {
					vals = make([]Value, len(kwnames))
					copy(vals, args[len(args)-len(kwnames):])
				}
				newCode, ok := CodeReplaceHook(ctx, orig, names, vals)
				if !ok {
					return NoneVal()
				}
				return newCode
			})
		}
	}
	if nameStr == "replace" {
		orig := obj
		return NewBuiltinFuncVal("replace", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if CodeReplaceHook == nil {
				ctx.Raise(NewException(AttributeErrorType, "'code' object has no attribute 'replace'"))
				return NoneVal()
			}
			npos := len(args) - len(kwnames)
			if npos != 0 {
				ctx.Raise(NewException(TypeErrorType, "replace() takes no positional arguments"))
				return NoneVal()
			}
			names := make([]string, len(kwnames))
			for i, kn := range kwnames {
				names[i] = kn.AsString()
			}
			var vals []Value
			if len(kwnames) > 0 {
				vals = make([]Value, len(kwnames))
				copy(vals, args[len(args)-len(kwnames):])
			}
			newCode, ok := CodeReplaceHook(ctx, orig, names, vals)
			if !ok {
				return NoneVal()
			}
			return newCode
		})
	}
	ctx.Raise(NewException(AttributeErrorType, "'code' object has no attribute '"+nameStr+"'"))
	return NoneVal()
}

func frameTpGetAttr(ctx *ExecContext, obj, name Value) Value {
	f := obj.AsFrame()
	nameStr := name.AsString()
	switch nameStr {
	case "f_back":
		if f.Back.IsNone() && !f.Detached && f.VM != nil {
			if vm, ok := f.VM.(FrameVM); ok {
				f.Back = vm.MaterializeFrame(f.FrameIdx - 1)
			}
		}
		return f.Back
	case "f_code":
		return f.CO
	case "f_globals":
		if f.Globals != nil {
			return ObjectVal(&f.Globals.Header)
		}
		return NewDictVal(4)
	case "f_locals":
		if f.LocalsProxy.IsLocalsProxy() {
			return f.LocalsProxy
		}
		proxy := &PyLocalsProxy{Frame: f}
		f.LocalsProxy = NewLocalsProxyVal(proxy)
		return f.LocalsProxy
	case "f_lineno":
		if CodeInspectorHook != nil && f.CO.ptr != nil {
			return Int64Val(int64(CodeInspectorHook.LineAt(f.CO, f.IP)))
		}
		return Int64Val(1)
	case "f_lasti":
		return Int64Val(int64(f.IP))
	case "f_trace":
		return NoneVal()
	}
	ctx.Raise(NewException(AttributeErrorType, "'frame' object has no attribute '"+nameStr+"'"))
	return NoneVal()
}

func tracebackTpGetAttr(ctx *ExecContext, obj, name Value) Value {
	tb := obj.AsTraceback()
	switch name.AsString() {
	case "tb_frame":
		if !tb.Frame.IsNone() {
			return tb.Frame
		}
		if f := tb.CachedFrame.Load(); f != nil {
			return FrameValOf(f)
		}
		if tb.Code.HeaderPtr() != nil && LazyFrameHook != nil {
			return LazyFrameHook(ctx, tb)
		}
		return NoneVal()
	case "tb_lineno":
		return Int64Val(int64(tb.LineNo))
	case "tb_lasti":
		return Int64Val(int64(tb.LastI))
	case "tb_next":
		return tb.Next
	}
	ctx.Raise(NewException(AttributeErrorType, "'traceback' object has no attribute '"+name.AsString()+"'"))
	return NoneVal()
}

//go:noinline
func tracebackTpSetAttr(ctx *ExecContext, obj, name, value Value) Value {
	tb := obj.AsTraceback()
	if name.AsString() != "tb_next" {
		ctx.Raise(NewException(AttributeErrorType, "'traceback' object has no attribute '"+name.AsString()+"'"))
		return NoneVal()
	}
	if value.IsNone() {
		tb.Next = NoneVal()
		return NoneVal()
	}
	if !value.IsTraceback() {
		ctx.Raise(NewException(TypeErrorType, "expected traceback object, got '"+value.Type().Name+"'"))
		return NoneVal()
	}
	// Cycle detection: tb_next chain must not contain self.
	for cur := value; !cur.IsNone() && cur.IsTraceback(); {
		if cur.AsTraceback() == tb {
			ctx.Raise(NewException(ValueErrorType, "traceback loop detected"))
			return NoneVal()
		}
		cur = cur.AsTraceback().Next
	}
	tb.Next = value
	return NoneVal()
}

// SnapshotFrameLocals builds a fresh dict containing the current bound locals
// of frame f (PEP 667 function-scope locals() semantics).
func SnapshotFrameLocals(f *PyFrame) Value {
	pairs := localsProxyCollectPairs(&PyLocalsProxy{Frame: f})
	d := NewDictVal(len(pairs))
	dict := d.AsDict()
	for _, e := range pairs {
		dict.Set(e.Key, e.Value)
	}
	return d
}

func localsProxyCollectPairs(p *PyLocalsProxy) []DictEntry {
	f := p.Frame
	var entries []DictEntry
	seen := make(map[string]bool)

	if !f.Detached {
		if CodeInspectorHook != nil && f.CO.ptr != nil {
			varnames := CodeInspectorHook.VarNames(f.CO)
			if vm, ok := f.VM.(FrameVM); ok {
				for i, name := range varnames {
					s := name.AsString()
					if seen[s] {
						continue
					}
					if strings.HasPrefix(s, ".temp_") {
						continue
					}
					v := vm.GetStackVal(f.BaseOffset + i)
					if v.IsUnbound() {
						continue
					}
					if !v.IsNone() || v.ptr != nil {
						seen[s] = true
						entries = append(entries, DictEntry{
							Hash:   HashValue(name),
							Active: true,
							Key:    name,
							Value:  v,
						})
					}
				}
			}
			cellvars := CodeInspectorHook.CellVars(f.CO)
			for i, name := range cellvars {
				s := name.AsString()
				if seen[s] {
					continue
				}
				if i < len(f.Cells) && f.Cells[i].IsCell() {
					seen[s] = true
					entries = append(entries, DictEntry{
						Hash:   HashValue(name),
						Active: true,
						Key:    name,
						Value:  f.Cells[i].AsCell().Value,
					})
				}
			}
			freevars := CodeInspectorHook.FreeVars(f.CO)
			dcCount := CodeInspectorHook.DirectCaptureCount(f.CO)
			dcBase := CodeInspectorHook.DirectCaptureBase(f.CO)
			for j, name := range freevars {
				s := name.AsString()
				if seen[s] {
					continue
				}
				if j < dcCount {
					if vm, ok := f.VM.(FrameVM); ok {
						seen[s] = true
						entries = append(entries, DictEntry{
							Hash:   HashValue(name),
							Active: true,
							Key:    name,
							Value:  vm.GetStackVal(f.BaseOffset + dcBase + j),
						})
						continue
					}
				}
				cellIdx := len(cellvars) + j
				if cellIdx < len(f.Cells) && f.Cells[cellIdx].IsCell() {
					seen[s] = true
					entries = append(entries, DictEntry{
						Hash:   HashValue(name),
						Active: true,
						Key:    name,
						Value:  f.Cells[cellIdx].AsCell().Value,
					})
				}
			}
		}
		if f.ExtraLocals != nil {
			for _, e := range f.ExtraLocals.Entries {
				if !e.Key.IsUnbound() {
					s := e.Key.AsString()
					if strings.HasPrefix(s, ".temp_") {
						continue
					}
					if e.Value.IsUnbound() {
						continue
					}
					if !seen[s] {
						seen[s] = true
						entries = append(entries, e)
					}
				}
			}
		}
	} else if f.SavedLocals != nil {
		for _, e := range f.SavedLocals.Entries {
			if !e.Key.IsUnbound() {
				s := e.Key.AsString()
				if strings.HasPrefix(s, ".temp_") {
					continue
				}
				if e.Value.IsUnbound() {
					continue
				}
				entries = append(entries, e)
			}
		}
	}
	return entries
}

func localsProxyMpSubscript(ctx *ExecContext, obj, key Value) Value {
	p := obj.AsLocalsProxy()
	f := p.Frame
	keyStr := key.AsString()

	if !f.Detached {
		if CodeInspectorHook != nil && f.CO.ptr != nil {
			varnames := CodeInspectorHook.VarNames(f.CO)
			for i, name := range varnames {
				if name.AsString() == keyStr {
					if vm, ok := f.VM.(FrameVM); ok {
						v := vm.GetStackVal(f.BaseOffset + i)
						if !v.IsNone() || v.ptr != nil {
							return v
						}
					}
				}
			}
			cellvars := CodeInspectorHook.CellVars(f.CO)
			for i, name := range cellvars {
				if name.AsString() == keyStr {
					if i < len(f.Cells) && f.Cells[i].IsCell() {
						return f.Cells[i].AsCell().Value
					}
				}
			}
			freevars := CodeInspectorHook.FreeVars(f.CO)
			dcCount := CodeInspectorHook.DirectCaptureCount(f.CO)
			dcBase := CodeInspectorHook.DirectCaptureBase(f.CO)
			for j, name := range freevars {
				if name.AsString() == keyStr {
					if j < dcCount {
						if vm, ok := f.VM.(FrameVM); ok {
							return vm.GetStackVal(f.BaseOffset + dcBase + j)
						}
					}
					cellIdx := len(cellvars) + j
					if cellIdx < len(f.Cells) && f.Cells[cellIdx].IsCell() {
						return f.Cells[cellIdx].AsCell().Value
					}
				}
			}
		}
		if f.ExtraLocals != nil {
			if v, ok := f.ExtraLocals.Get(key); ok {
				return v
			}
		}
	} else if f.SavedLocals != nil {
		if v, ok := f.SavedLocals.Get(key); ok {
			return v
		}
	}
	ctx.Raise(NewException(KeyErrorType, "'"+keyStr+"'"))
	return NoneVal()
}

func localsProxyMpAssSubscript(ctx *ExecContext, obj, key, val Value) Value {
	p := obj.AsLocalsProxy()
	f := p.Frame
	keyStr := key.AsString()

	if !f.Detached {
		if CodeInspectorHook != nil && f.CO.ptr != nil {
			varnames := CodeInspectorHook.VarNames(f.CO)
			for i, name := range varnames {
				if name.AsString() == keyStr {
					if vm, ok := f.VM.(FrameVM); ok {
						vm.SetStackVal(f.BaseOffset+i, val)
						return NoneVal()
					}
				}
			}
			cellvars := CodeInspectorHook.CellVars(f.CO)
			for i, name := range cellvars {
				if name.AsString() == keyStr {
					if i < len(f.Cells) && f.Cells[i].IsCell() {
						f.Cells[i].AsCell().Value = val
						return NoneVal()
					}
				}
			}
			freevars := CodeInspectorHook.FreeVars(f.CO)
			for j, name := range freevars {
				if name.AsString() == keyStr {
					cellIdx := len(cellvars) + j
					if cellIdx < len(f.Cells) && f.Cells[cellIdx].IsCell() {
						f.Cells[cellIdx].AsCell().Value = val
						return NoneVal()
					}
				}
			}
		}
		if f.ExtraLocals == nil {
			f.ExtraLocals = NewDictVal(4).AsDict()
		}
		f.ExtraLocals.Set(InternString(keyStr), val)
		return NoneVal()
	}

	if f.SavedLocals == nil {
		f.SavedLocals = NewDictVal(4).AsDict()
	}
	f.SavedLocals.Set(InternString(keyStr), val)
	return NoneVal()
}

func localsProxyContains(ctx *ExecContext, obj, key Value) bool {
	p := obj.AsLocalsProxy()
	f := p.Frame
	keyStr := key.AsString()

	if !f.Detached {
		if CodeInspectorHook != nil && f.CO.ptr != nil {
			varnames := CodeInspectorHook.VarNames(f.CO)
			for i, name := range varnames {
				if name.AsString() == keyStr {
					if vm, ok := f.VM.(FrameVM); ok {
						v := vm.GetStackVal(f.BaseOffset + i)
						if !v.IsNone() || v.ptr != nil {
							return true
						}
					}
				}
			}
			cellvars := CodeInspectorHook.CellVars(f.CO)
			for i, name := range cellvars {
				if name.AsString() == keyStr {
					if i < len(f.Cells) && f.Cells[i].IsCell() {
						return true
					}
				}
			}
			freevars := CodeInspectorHook.FreeVars(f.CO)
			for j, name := range freevars {
				if name.AsString() == keyStr {
					cellIdx := len(cellvars) + j
					if cellIdx < len(f.Cells) && f.Cells[cellIdx].IsCell() {
						return true
					}
				}
			}
		}
		if f.ExtraLocals != nil {
			if _, ok := f.ExtraLocals.Get(key); ok {
				return true
			}
		}
		return false
	}

	if f.SavedLocals != nil {
		_, ok := f.SavedLocals.Get(key)
		return ok
	}
	return false
}

func reprVal(v Value) string {
	if v.IsAnyString() {
		return strconv.Quote(v.AsString())
	}
	return v.String()
}

func localsProxyRepr(o Value) string {
	entries := localsProxyCollectPairs(o.AsLocalsProxy())
	var sb strings.Builder
	sb.WriteByte('{')
	for i, e := range entries {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(reprVal(e.Key))
		sb.WriteString(": ")
		sb.WriteString(reprVal(e.Value))
	}
	sb.WriteByte('}')
	return sb.String()
}

func weakRefTpCall(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
	if !callable.IsWeakRef() {
		if callable.IsType() {
			tp := callable.AsType()
			if newFn, _, ok := tp.LookupMRO(DunderNew); ok && ctx != nil {
				newArgs := make([]Value, len(args)+1)
				newArgs[0] = callable
				copy(newArgs[1:], args)
				return ctx.Call(newFn, newArgs, kwnames)
			}
		}
		if ctx != nil {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__call__' for 'ReferenceType' objects doesn't apply to a '"+callable.Type().Name+"' object"))
		}
		return NoneVal()
	}
	ref := callable.AsWeakRef()
	if ref.IsDead.Load() {
		return NoneVal()
	}
	hdr := ref.WP.Value()
	if hdr == nil {
		ref.IsDead.Store(true)
		return NoneVal()
	}
	return ObjectVal(hdr)
}

//go:noinline
func weakRefComputeHash64(ctx *ExecContext, v Value) (int64, Value, bool) {
	if v.ptr == &tagInt64 || v.ptr == &tagBool {
		return HashInt64(int64(v.num)), Value{}, true
	}
	if v.ptr == &tagInlineStr {
		return int64(InlineStrHash(v)), Value{}, true
	}
	if v.ptr != nil && v.ptr.Kind == KindString {
		if h := atomic.LoadUint32(&v.ptr.Hash); h != 0 {
			return int64(h), Value{}, true
		}
		h := HashString((*PyString)(unsafe.Pointer(v.ptr)).Data)
		atomic.StoreUint32(&v.ptr.Hash, h)
		return int64(h), Value{}, true
	}
	if v.ptr != nil && v.ptr.Kind == KindBigInt {
		return HashBigInt(&v.AsBigInt().Val), Value{}, true
	}
	if v.ptr == &tagFloat64 {
		return HashDouble(math.Float64frombits(v.num)), Value{}, true
	}
	if v.ptr != nil && v.ptr.Kind == KindComplex {
		c := v.AsComplex()
		return HashComplex(c.Real, c.Imag), Value{}, true
	}
	if v.IsAnyString() {
		return int64(HashString(v.AsString())), Value{}, true
	}
	if v.ptr == &tagNone {
		return int64(0x4e6f6e65), Value{}, true
	}
	if v.ptr != nil && v.ptr.Kind == KindBytes {
		if h := atomic.LoadUint32(&v.ptr.Hash); h != 0 {
			return int64(h), Value{}, true
		}
		h := HashBytes(v.AsBytes().Data)
		atomic.StoreUint32(&v.ptr.Hash, h)
		return int64(h), Value{}, true
	}
	if v.IsTuple() && v.Type() == TupleType {
		h32, exc, ok := TryHashValue(ctx, v)
		if !ok {
			return 0, exc, false
		}
		return int64(h32), Value{}, true
	}
	if v.IsSet() && v.Type() == FrozenSetType {
		return int64(HashValue(v)), Value{}, true
	}
	if v.ptr != nil && v.ptr.Kind == KindWeakRef {
		h64, exc, ok := weakRefPythonHash(ctx, v)
		if !ok {
			return 0, exc, false
		}
		return h64, Value{}, true
	}
	tp := v.Type()
	if tp != nil && tp.dunderHash.ptr != nil {
		if tp.dunderHash.IsNone() {
			return 0, NewTypeError("unhashable type: '" + tp.Name + "'"), false
		}
		callCtx := ctx
		var release func()
		if callCtx == nil && AcquireExecContextHook != nil {
			callCtx, release = AcquireExecContextHook()
		}
		res := callCtx.Invoke1(tp.dunderHash, v)
		if callCtx != nil && callCtx.HasException() {
			exc := callCtx.ActiveException
			callCtx.ClearException()
			if release != nil {
				release()
			}
			return 0, exc, false
		}
		if release != nil {
			release()
		}
		if res.ptr == &tagInt64 || res.ptr == &tagBool {
			return HashInt64(int64(res.num)), Value{}, true
		}
		if res.ptr != nil && res.ptr.Kind == KindBigInt {
			return HashBigInt(&res.AsBigInt().Val), Value{}, true
		}
		if res.IsInstance() {
			inst := res.AsInstance()
			if inst.Header.Type != nil && (inst.Header.Type.Flags&FlagIsIntSub) != 0 && len(inst.Slots) > 0 {
				inner := inst.Slots[0]
				if inner.ptr == &tagInt64 || inner.ptr == &tagBool {
					return HashInt64(int64(inner.num)), Value{}, true
				}
				if inner.ptr != nil && inner.ptr.Kind == KindBigInt {
					return HashBigInt(&inner.AsBigInt().Val), Value{}, true
				}
			}
		}
		return 0, NewTypeError("__hash__ method should return an integer"), false
	}
	if v.ptr != nil && (v.ptr.Kind == KindList || v.ptr.Kind == KindDict || v.ptr.Kind == KindSet || v.ptr.Kind == KindByteArray) {
		typeName := v.Kind().String()
		if tp != nil {
			typeName = tp.Name
		}
		return 0, NewTypeError("unhashable type: '" + typeName + "'"), false
	}
	if v.ptr != nil && v.ptr.Kind == KindTuple {
		h32, exc, ok := TryHashValue(ctx, v)
		if !ok {
			return 0, exc, false
		}
		return int64(h32), Value{}, true
	}
	if hdr := v.HeaderPtr(); hdr != nil && hdr.Kind != KindNone {
		return int64(ObjectIdentityHash(v)), Value{}, true
	}
	return 0, NewTypeError("unhashable type: '" + v.Kind().String() + "'"), false
}

//go:noinline
func weakRefPythonHash(ctx *ExecContext, o Value) (int64, Value, bool) {
	ref := o.AsWeakRef()
	if ref.HasHash {
		return ref.Hash, Value{}, true
	}
	hdr := ref.WP.Value()
	if hdr == nil {
		return 0, NewTypeError("weak object has gone away"), false
	}
	h64, exc, ok := weakRefComputeHash64(ctx, ObjectVal(hdr))
	if !ok {
		return 0, exc, false
	}
	ref.Hash = h64
	ref.HasHash = true
	return h64, Value{}, true
}

func weakRefEqual(a, b Value) bool {
	if a.ptr == nil || b.ptr == nil || a.ptr.Kind != KindWeakRef || b.ptr.Kind != KindWeakRef {
		return false
	}
	refA := a.AsWeakRef()
	refB := b.AsWeakRef()
	hdrA := refA.WP.Value()
	hdrB := refB.WP.Value()

	if hdrA != nil && hdrB != nil {
		return hdrA == hdrB
	}
	if hdrA == nil && hdrB == nil {
		return refA.Callback == refB.Callback
	}
	return false
}

func weakRefTpGetAttr(ctx *ExecContext, obj, name Value) Value {
	ref := obj.AsWeakRef()
	if name.StringEquals("__callback__") {
		return ref.Callback
	}
	ctx.Raise(NewException(AttributeErrorType, "'ReferenceType' object has no attribute '"+name.AsString()+"'"))
	return NoneVal()
}

func weakProxyGetTarget(ctx *ExecContext, obj Value) (Value, bool) {
	p := obj.AsWeakProxy()
	hdr := p.WP.Value()
	if hdr == nil {
		if ctx != nil {
			ctx.Raise(NewException(ReferenceErrorType, "weakly-referenced object no longer exists"))
		}
		return Value{}, false
	}
	return ObjectVal(hdr), true
}

func weakProxyTpGetAttr(ctx *ExecContext, obj, name Value) Value {
	target, ok := weakProxyGetTarget(ctx, obj)
	if !ok {
		return NoneVal()
	}
	return GetAttrCtx(ctx, target, name)
}

func weakProxyTpSetAttr(ctx *ExecContext, obj, name, value Value) Value {
	target, ok := weakProxyGetTarget(ctx, obj)
	if !ok {
		return NoneVal()
	}
	SetAttrCtx(ctx, target, name, value)
	return NoneVal()
}

func weakProxyTpCall(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
	target, ok := weakProxyGetTarget(ctx, callable)
	if !ok {
		return NoneVal()
	}
	if ctx != nil && ctx.CallHook != nil {
		base := ctx.SP
		ctx.Stack[base] = target
		copy(ctx.Stack[base+1:base+1+len(args)], args)
		return ctx.CallHook(ctx, target, base+1, len(args), kwnames)
	}
	if tpCall := target.Type().Slots.TpCall; tpCall != nil {
		return tpCall(ctx, target, args, kwnames)
	}
	ctx.Raise(NewException(TypeErrorType, "'"+target.Type().Name+"' object is not callable"))
	return NoneVal()
}

//go:noinline
func weakProxyNbAdd(ctx *ExecContext, a, b Value) Value {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return NoneVal()
	}
	return AddCtx(ctx, t, b)
}

//go:noinline
func weakProxyNbSub(ctx *ExecContext, a, b Value) Value {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return NoneVal()
	}
	return SubCtx(ctx, t, b)
}

//go:noinline
func weakProxyNbMul(ctx *ExecContext, a, b Value) Value {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return NoneVal()
	}
	return MulCtx(ctx, t, b)
}

//go:noinline
func weakProxySqItem(ctx *ExecContext, a, b Value) Value {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return NoneVal()
	}
	return GetItemCtx(ctx, t, b)
}

//go:noinline
func weakProxyMpSubscript(ctx *ExecContext, a, b Value) Value {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return NoneVal()
	}
	return GetItemCtx(ctx, t, b)
}

//go:noinline
func weakProxySqAssItem(ctx *ExecContext, a, b, c Value) Value {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return NoneVal()
	}
	SetItemCtx(ctx, t, b, c)
	return NoneVal()
}

//go:noinline
func weakProxyMpAssSubscript(ctx *ExecContext, a, b, c Value) Value {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return NoneVal()
	}
	SetItemCtx(ctx, t, b, c)
	return NoneVal()
}

//go:noinline
func weakProxyTpRichCompare(ctx *ExecContext, a, b Value, op int) Value {
	ta, okA := weakProxyDerefOrSelf(ctx, a)
	if !okA {
		return NoneVal()
	}
	tb, okB := weakProxyDerefOrSelf(ctx, b)
	if !okB {
		return NoneVal()
	}
	return RichCompare(ctx, ta, tb, uint8(op))
}

//go:noinline
func weakProxyDerefOrSelf(ctx *ExecContext, v Value) (Value, bool) {
	if v.ptr != nil && v.ptr.Kind == KindWeakProxy {
		return weakProxyGetTarget(ctx, v)
	}
	return v, true
}

//go:noinline
func weakProxyNbBool(ctx *ExecContext, a Value) Value {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return NoneVal()
	}
	return BoolVal(t.IsTruthyCtx(ctx))
}

//go:noinline
func weakProxySqLen(ctx *ExecContext, a Value) int64 {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return 0
	}
	if sq := t.Type().Slots.SqLen; sq != nil {
		return sq(ctx, t)
	}
	if mp := t.Type().Slots.MpLen; mp != nil {
		return mp(ctx, t)
	}
	if fn, _, ok := t.Type().LookupMRO(DunderLen); ok {
		res := ctx.Invoke1(fn, t)
		if ctx.HasException() {
			return 0
		}
		if res.IsInt64() {
			return res.AsInt64()
		}
		return 0
	}
	ctx.Raise(NewException(TypeErrorType, "object of type '"+t.Type().Name+"' has no len()"))
	return 0
}

//go:noinline
func weakProxyMpLen(ctx *ExecContext, a Value) int64 {
	return weakProxySqLen(ctx, a)
}

//go:noinline
func weakProxyTpIter(ctx *ExecContext, o Value) Value {
	t, ok := weakProxyGetTarget(ctx, o)
	if !ok {
		return NoneVal()
	}
	if tpIter := t.Type().Slots.TpIter; tpIter != nil {
		return tpIter(ctx, t)
	}
	if fn, _, ok := t.Type().LookupMRO(DunderIter); ok {
		return ctx.Invoke1(fn, t)
	}
	ctx.Raise(NewException(TypeErrorType, "'"+t.Type().Name+"' object is not iterable"))
	return NoneVal()
}

//go:noinline
func weakProxyTpIterNext(ctx *ExecContext, o Value) (Value, IterStatus) {
	t, ok := weakProxyGetTarget(ctx, o)
	if !ok {
		return NoneVal(), IterError
	}
	if tpNext := t.Type().Slots.TpIterNext; tpNext != nil {
		return tpNext(ctx, t)
	}
	ctx.Raise(NewException(TypeErrorType, "'"+t.Type().Name+"' object is not an iterator"))
	return NoneVal(), IterError
}

//go:noinline
func weakProxySqContains(ctx *ExecContext, a, b Value) Value {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return NoneVal()
	}
	return InCtx(ctx, b, t)
}

//go:noinline
func weakProxyTpStr(ctx *ExecContext, a Value) Value {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return NoneVal()
	}
	if tpStr := t.Type().Slots.TpStr; tpStr != nil {
		return tpStr(ctx, t)
	}
	return NewStringVal(PyStr(ctx, t))
}

//go:noinline
func weakProxyTpRepr(ctx *ExecContext, a Value) Value {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return NoneVal()
	}
	if tpRepr := t.Type().Slots.TpRepr; tpRepr != nil {
		return tpRepr(ctx, t)
	}
	return NewStringVal(PyRepr(ctx, t))
}

//go:noinline
func weakProxySqConcat(ctx *ExecContext, a, b Value) Value {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return NoneVal()
	}
	return AddCtx(ctx, t, b)
}

//go:noinline
func weakProxySqRepeat(ctx *ExecContext, a, b Value) Value {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return NoneVal()
	}
	return MulCtx(ctx, t, b)
}

//go:noinline
func weakProxyNbAbs(ctx *ExecContext, a Value) Value {
	t, ok := weakProxyGetTarget(ctx, a)
	if !ok {
		return NoneVal()
	}
	if fn := t.Type().Slots.NbAbs; fn != nil {
		return fn(ctx, t)
	}
	if dunder, _, ok := t.Type().LookupMRO(DunderAbs); ok {
		return ctx.Invoke1(dunder, t)
	}
	ctx.Raise(NewException(TypeErrorType, "bad operand type for abs(): '"+t.Type().Name+"'"))
	return NoneVal()
}

//go:noinline
func weakProxyInitDict(t *PyType) {
	mkBin := func(name string, fwd func(*ExecContext, Value, Value) Value, rev func(*ExecContext, Value, Value) Value) {
		t.Dict.Set(InternString(name), NewBuiltinFuncVal(name, func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 2 {
				ctx.Raise(NewException(TypeErrorType, "descriptor '"+name+"' needs 2 arguments"))
				return NoneVal()
			}
			tgt, ok := weakProxyGetTarget(ctx, args[0])
			if !ok {
				return NoneVal()
			}
			return fwd(ctx, tgt, args[1])
		}))
		rname := "__r" + name[2:]
		// __r* for and/or/xor/matmul use different prefix handling; caller passes explicit names below.
		_ = rname
		_ = rev
	}
	_ = mkBin
	binFwd := func(fname string, fn func(*ExecContext, Value, Value) Value) {
		t.Dict.Set(InternString(fname), NewBuiltinFuncVal(fname, func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 2 {
				ctx.Raise(NewException(TypeErrorType, "descriptor '"+fname+"' needs 2 arguments"))
				return NoneVal()
			}
			tgt, ok := weakProxyGetTarget(ctx, args[0])
			if !ok {
				return NoneVal()
			}
			return fn(ctx, tgt, args[1])
		}))
	}
	binRev := func(rname string, fn func(*ExecContext, Value, Value) Value) {
		t.Dict.Set(InternString(rname), NewBuiltinFuncVal(rname, func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 2 {
				ctx.Raise(NewException(TypeErrorType, "descriptor '"+rname+"' needs 2 arguments"))
				return NoneVal()
			}
			tgt, ok := weakProxyGetTarget(ctx, args[0])
			if !ok {
				return NoneVal()
			}
			return fn(ctx, args[1], tgt)
		}))
	}
	binFwd("__add__", AddCtx)
	binRev("__radd__", AddCtx)
	binFwd("__iadd__", AddCtx)
	binFwd("__sub__", SubCtx)
	binRev("__rsub__", SubCtx)
	binFwd("__isub__", SubCtx)
	binFwd("__mul__", MulCtx)
	binRev("__rmul__", MulCtx)
	binFwd("__imul__", MulCtx)
	binFwd("__truediv__", TrueDivCtx)
	binRev("__rtruediv__", TrueDivCtx)
	binFwd("__itruediv__", TrueDivCtx)
	binFwd("__floordiv__", FloorDivCtx)
	binRev("__rfloordiv__", FloorDivCtx)
	binFwd("__ifloordiv__", FloorDivCtx)
	binFwd("__mod__", ModCtx)
	binRev("__rmod__", ModCtx)
	binFwd("__imod__", ModCtx)
	binFwd("__lshift__", LShift)
	binRev("__rlshift__", LShift)
	binFwd("__ilshift__", LShift)
	binFwd("__rshift__", RShift)
	binRev("__rrshift__", RShift)
	binFwd("__irshift__", RShift)
	binFwd("__and__", BitAnd)
	binRev("__rand__", BitAnd)
	binFwd("__iand__", BitAnd)
	binFwd("__or__", BitOr)
	binRev("__ror__", BitOr)
	binFwd("__ior__", BitOr)
	binFwd("__xor__", BitXor)
	binRev("__rxor__", BitXor)
	binFwd("__ixor__", BitXor)
	binFwd("__matmul__", MatMul)
	binRev("__rmatmul__", MatMul)
	binFwd("__imatmul__", MatMul)
	t.Dict.Set(InternString("__pow__"), NewBuiltinFuncVal("__pow__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__pow__' needs 2 arguments"))
			return NoneVal()
		}
		tgt, ok := weakProxyGetTarget(ctx, args[0])
		if !ok {
			return NoneVal()
		}
		if len(args) >= 3 {
			if fn, _, ok := tgt.Type().LookupMRO(InternString("__pow__")); ok {
				return ctx.Invoke3(fn, tgt, args[1], args[2])
			}
			ctx.Raise(NewException(TypeErrorType, "pow() 3rd argument not allowed"))
			return NoneVal()
		}
		return PowCtx(ctx, tgt, args[1])
	}))
	t.Dict.Set(InternString("__rpow__"), NewBuiltinFuncVal("__rpow__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__rpow__' needs 2 arguments"))
			return NoneVal()
		}
		tgt, ok := weakProxyGetTarget(ctx, args[0])
		if !ok {
			return NoneVal()
		}
		return PowCtx(ctx, args[1], tgt)
	}))
	t.Dict.Set(InternString("__ipow__"), NewBuiltinFuncVal("__ipow__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__ipow__' needs 2 arguments"))
			return NoneVal()
		}
		tgt, ok := weakProxyGetTarget(ctx, args[0])
		if !ok {
			return NoneVal()
		}
		return PowCtx(ctx, tgt, args[1])
	}))
	unFwd := func(fname string, fn func(*ExecContext, Value) Value) {
		t.Dict.Set(InternString(fname), NewBuiltinFuncVal(fname, func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 1 {
				ctx.Raise(NewException(TypeErrorType, "descriptor '"+fname+"' needs an argument"))
				return NoneVal()
			}
			tgt, ok := weakProxyGetTarget(ctx, args[0])
			if !ok {
				return NoneVal()
			}
			return fn(ctx, tgt)
		}))
	}
	unFwd("__neg__", Negative)
	unFwd("__pos__", Positive)
	unFwd("__invert__", Invert)
	t.Dict.Set(InternString("__abs__"), NewBuiltinFuncVal("__abs__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__abs__' needs an argument"))
			return NoneVal()
		}
		return weakProxyNbAbs(ctx, args[0])
	}))
	cmpFwd := func(fname string, op int) {
		t.Dict.Set(InternString(fname), NewBuiltinFuncVal(fname, func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 2 {
				return BoolVal(false)
			}
			ta, okA := weakProxyDerefOrSelf(ctx, args[0])
			if !okA {
				return NoneVal()
			}
			tb, okB := weakProxyDerefOrSelf(ctx, args[1])
			if !okB {
				return NoneVal()
			}
			return RichCompare(ctx, ta, tb, uint8(op))
		}))
	}
	cmpFwd("__eq__", int(CmpEQ))
	cmpFwd("__ne__", int(CmpNEQ))
	cmpFwd("__lt__", int(CmpLT))
	cmpFwd("__le__", int(CmpLTE))
	cmpFwd("__gt__", int(CmpGT))
	cmpFwd("__ge__", int(CmpGTE))
	t.Dict.Set(InternString("__bool__"), NewBuiltinFuncVal("__bool__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__bool__' needs an argument"))
			return NoneVal()
		}
		return weakProxyNbBool(ctx, args[0])
	}))
	t.Dict.Set(InternString("__len__"), NewBuiltinFuncVal("__len__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__len__' needs an argument"))
			return NoneVal()
		}
		return Int64Val(weakProxySqLen(ctx, args[0]))
	}))
	t.Dict.Set(InternString("__getitem__"), NewBuiltinFuncVal("__getitem__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__getitem__' needs 2 arguments"))
			return NoneVal()
		}
		tgt, ok := weakProxyGetTarget(ctx, args[0])
		if !ok {
			return NoneVal()
		}
		return GetItemCtx(ctx, tgt, args[1])
	}))
	t.Dict.Set(InternString("__setitem__"), NewBuiltinFuncVal("__setitem__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 3 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__setitem__' needs 3 arguments"))
			return NoneVal()
		}
		tgt, ok := weakProxyGetTarget(ctx, args[0])
		if !ok {
			return NoneVal()
		}
		SetItemCtx(ctx, tgt, args[1], args[2])
		return NoneVal()
	}))
	t.Dict.Set(InternString("__delitem__"), NewBuiltinFuncVal("__delitem__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__delitem__' needs 2 arguments"))
			return NoneVal()
		}
		tgt, ok := weakProxyGetTarget(ctx, args[0])
		if !ok {
			return NoneVal()
		}
		if fn, _, ok := tgt.Type().LookupMRO(InternString("__delitem__")); ok {
			return ctx.Invoke2(fn, tgt, args[1])
		}
		ctx.Raise(NewException(TypeErrorType, "'"+tgt.Type().Name+"' object does not support item deletion"))
		return NoneVal()
	}))
	t.Dict.Set(InternString("__iter__"), NewBuiltinFuncVal("__iter__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__iter__' needs an argument"))
			return NoneVal()
		}
		return weakProxyTpIter(ctx, args[0])
	}))
	t.Dict.Set(InternString("__next__"), NewBuiltinFuncVal("__next__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__next__' needs an argument"))
			return NoneVal()
		}
		v, st := weakProxyTpIterNext(ctx, args[0])
		if st == IterError {
			return NoneVal()
		}
		if st == IterExhausted {
			ctx.Raise(NewException(StopIterationType, ""))
			return NoneVal()
		}
		return v
	}))
	t.Dict.Set(InternString("__contains__"), NewBuiltinFuncVal("__contains__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return BoolVal(false)
		}
		tgt, ok := weakProxyGetTarget(ctx, args[0])
		if !ok {
			return NoneVal()
		}
		return InCtx(ctx, args[1], tgt)
	}))
	t.Dict.Set(InternString("__str__"), NewBuiltinFuncVal("__str__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__str__' needs an argument"))
			return NoneVal()
		}
		return weakProxyTpStr(ctx, args[0])
	}))
	t.Dict.Set(InternString("__repr__"), NewBuiltinFuncVal("__repr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__repr__' needs an argument"))
			return NoneVal()
		}
		return weakProxyTpRepr(ctx, args[0])
	}))
	t.Dict.Set(InternString("__bytes__"), NewBuiltinFuncVal("__bytes__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__bytes__' needs an argument"))
			return NoneVal()
		}
		tgt, ok := weakProxyGetTarget(ctx, args[0])
		if !ok {
			return NoneVal()
		}
		if fn, _, ok := tgt.Type().LookupMRO(InternString("__bytes__")); ok {
			return ctx.Invoke1(fn, tgt)
		}
		ctx.Raise(NewException(TypeErrorType, "'"+tgt.Type().Name+"' object does not support bytes()"))
		return NoneVal()
	}))
	t.Dict.Set(InternString("__hash__"), NoneVal())
}

func tupleNbAdd(ctx *ExecContext, a, b Value) Value {
	if a.IsTuple() && b.IsTuple() {
		ta := a.AsTuple().Items
		tb := b.AsTuple().Items
		if total := len(ta) + len(tb); total <= tupleInlineSlots && !MultiThreadedFlag.Load() {
			if AcquireEphemeralTupleHook != nil {
				if t, ok := AcquireEphemeralTupleHook(); ok && t != nil {
					t.Header = ObjectHeader{Kind: KindTuple, Flags: FlagEphemeralTuple, Type: TupleType}
					t.Attrs = nil
					if cap(t.Items) < total {
						t.Items = make([]Value, total)
					}
					t.Items = t.Items[:total]
					copy(t.Items, ta)
					copy(t.Items[len(ta):], tb)
					return Value{num: 0, ptr: &t.Header}
				}
			}
			obj := newSmallTuple(TupleType, total)
			copy(obj.Items, ta)
			copy(obj.Items[len(ta):], tb)
			return Value{num: 0, ptr: &obj.Header}
		}
		merged := make([]Value, len(ta)+len(tb))
		copy(merged, ta)
		copy(merged[len(ta):], tb)
		return NewTupleVal(merged...)
	}
	ctx.Raise(NewException(TypeErrorType, "can only concatenate tuple (not \\\""+b.Type().Name+"\") to tuple"))
	return NoneVal()
}

func listNbMul(ctx *ExecContext, a, b Value) Value {
	var lVal Value
	var n int64
	switch {
	case a.IsList() && (b.IsInt64() || b.IsBool()):
		lVal = a
		n = b.AsInt64()
	case (a.IsInt64() || a.IsBool()) && b.IsList():
		lVal = b
		n = a.AsInt64()
	default:
		return NotImplementedVal()
	}
	if n <= 0 {
		return NewListVal()
	}
	items := lVal.AsList().Items
	newItems := make([]Value, 0, len(items)*int(n))
	for range n {
		newItems = append(newItems, items...)
	}
	return NewListVal(newItems...)
}

func tupleNbMul(ctx *ExecContext, a, b Value) Value {
	var tVal Value
	var n int64
	switch {
	case a.IsTuple() && (b.IsInt64() || b.IsBool()):
		tVal = a
		n = b.AsInt64()
	case (a.IsInt64() || a.IsBool()) && b.IsTuple():
		tVal = b
		n = a.AsInt64()
	default:
		return NotImplementedVal()
	}
	if n <= 0 {
		return NewTupleVal()
	}
	items := tVal.AsTuple().Items
	newItems := make([]Value, 0, len(items)*int(n))
	for range n {
		newItems = append(newItems, items...)
	}
	return NewTupleVal(newItems...)
}

func strNbMul(ctx *ExecContext, a, b Value) Value {
	var s string
	var n int64
	switch {
	case a.IsAnyString() && (b.IsInt64() || b.IsBool()):
		s = a.AsString()
		n = b.AsInt64()
	case (a.IsInt64() || a.IsBool()) && b.IsAnyString():
		s = b.AsString()
		n = a.AsInt64()
	default:
		return NotImplementedVal()
	}
	if n <= 0 {
		return NewStringVal("")
	}
	return NewStringVal(strings.Repeat(s, int(n)))
}

// ExtractIterableItems returns all items from an iterable Value.
func ExtractIterableItems(ctx *ExecContext, arg Value) []Value {
	if arg.IsRange() {
		start := int64(arg.RangeStart())
		stop := int64(arg.RangeStop())
		n := int(stop - start)
		if n <= 0 {
			return []Value{}
		}
		res := make([]Value, n)
		for i := range res {
			res[i] = Int64Val(start + int64(i))
		}
		return res
	}
	if arg.IsHeapRange() {
		r := arg.AsHeapRange()
		n, ok := rangeLen(r.Start, r.Stop, r.Step)
		if !ok || n <= 0 {
			return []Value{}
		}
		res := make([]Value, n)
		cur := r.Start
		for i := range res {
			res[i] = Int64Val(cur)
			cur += r.Step
		}
		return res
	}
	if arg.IsSet() {
		return arg.AsSet().Items()
	}
	if arg.IsList() && arg.Type() == ListType {
		l := arg.AsList()
		if MultiThreadedFlag.Load() {
			l.mu.RLock()
			res := make([]Value, len(l.Items))
			copy(res, l.Items)
			l.mu.RUnlock()
			return res
		}
		res := make([]Value, len(l.Items))
		copy(res, l.Items)
		return res
	}
	if arg.IsTuple() && arg.Type() == TupleType {
		t := arg.AsTuple()
		res := make([]Value, len(t.Items))
		copy(res, t.Items)
		return res
	}
	if arg.IsGenerator() {
		if ctx == nil && AcquireExecContextHook != nil {
			var release func()
			ctx, release = AcquireExecContextHook()
			defer release()
		}
		gen := arg.AsGenerator()
		if DrainGeneratorHook != nil {
			if items, ok := DrainGeneratorHook(ctx, gen); ok {
				return items
			}
			if ctx != nil && ctx.HasException() {
				return nil
			}
		}
		var res []Value
		for {
			v, status := gen.Send(ctx, NoneVal())
			if status == IterExhausted || status == IterError {
				if ctx != nil && ctx.HasException() {
					return nil
				}
				break
			}
			res = append(res, v)
		}
		return res
	}
	if arg.IsDict() {
		return arg.AsDict().Keys()
	}
	if arg.IsDictView() {
		dv := arg.AsDictView()
		switch dv.ViewKind {
		case DictViewKeys:
			return dv.Dict.Keys()
		case DictViewValues:
			return dv.Dict.Values()
		default:
			raw := dv.Dict.Items()
			out := make([]Value, len(raw))
			for i, it := range raw {
				out[i] = NewTupleVal(it.Key, it.Value)
			}
			return out
		}
	}
	if arg.IsAnyString() {
		s := arg.AsString()
		var res []Value
		for _, r := range s {
			res = append(res, NewStringVal(string(r)))
		}
		return res
	}
	if arg.IsBytes() {
		data := arg.AsBytes().Data
		res := make([]Value, len(data))
		for i, b := range data {
			res[i] = Int64Val(int64(b))
		}
		return res
	}
	if arg.IsByteArray() {
		data := arg.AsByteArray().Bytes()
		res := make([]Value, len(data))
		for i, b := range data {
			res[i] = Int64Val(int64(b))
		}
		return res
	}
	if arg.IsIter() {
		it := arg.AsIter()
		if it.Kind == IterKindInvalid {
			ctx.Raise(NewException(TypeErrorType, "'"+it.Obj.Type().Name+"' object is not iterable"))
			return nil
		}
		if ctx == nil && AcquireExecContextHook != nil &&
			(it.Kind == IterKindGenerator || it.Kind == IterKindISlice || it.Kind == IterKindChain || it.Kind == IterKindChainFromIterable || it.Kind == IterKindZip || it.Kind == IterKindEnumerate) {
			var release func()
			ctx, release = AcquireExecContextHook()
			defer release()
		}
		var res []Value
		switch it.Kind {
		case IterKindRange:
			if n, ok := rangeLen(it.Cur, it.Stop, it.Step); ok {
				if n == 0 {
					return []Value{}
				}
				res = make([]Value, n)
				cur := it.Cur
				for i := range res {
					res[i] = Int64Val(cur)
					cur += it.Step
				}
				it.Cur = it.Stop
				return res
			}
		case IterKindRepeat:
			if it.Stop >= 0 && it.Cur < it.Stop {
				rem := int(it.Stop - it.Cur)
				res = make([]Value, rem)
				for i := range res {
					res[i] = it.Obj
				}
				it.Cur = it.Stop
				return res
			}
		case IterKindISlice:
			if it.Stop >= 0 && it.NextIdx < it.Stop {
				est := min((it.Stop-it.NextIdx+it.Step-1)/it.Step, 4096)
				if est > 0 {
					res = make([]Value, 0, int(est))
				}
			}
		}
		for {
			v, ok := it.NextCtx(ctx)
			if !ok {
				break
			}
			res = append(res, v)
		}
		return res
	}
	if ctx == nil && AcquireExecContextHook != nil {
		var release func()
		ctx, release = AcquireExecContextHook()
		defer release()
	}
	tp := arg.Type()
	if tp != nil {
		var it Value
		hasIter := false
		if tp.Slots.TpIter != nil {
			it = tp.Slots.TpIter(ctx, arg)
			hasIter = true
		} else if iterFn, _, ok := tp.LookupMRO(DunderIter); ok && !iterFn.IsNone() {
			if !iterFn.IsFunction() && !iterFn.IsBuiltinFunc() {
				bound := BindDunder(ctx, iterFn, arg)
				if ctx != nil && ctx.HasException() {
					return nil
				}
				it = ctx.Invoke0(bound)
			} else {
				it = ctx.Invoke1(iterFn, arg)
			}
			hasIter = true
		} else {
			cand := NewIterVal(arg)
			if cand.IsIter() && cand.AsIter().Kind != IterKindInvalid {
				it = cand
				hasIter = true
			}
		}
		if ctx != nil && ctx.HasException() {
			return nil
		}
		if hasIter {
			if it.IsIter() {
				return ExtractIterableItems(ctx, it)
			}
			itType := it.Type()
			if itType != nil && itType.Slots.TpIterNext != nil {
				var res []Value
				for {
					var v Value
					var status IterStatus
					var done bool
					func() {
						defer func() {
							if r := recover(); r != nil {
								if exc, ok := r.(Value); ok && IsInstance(exc, StopIterationType) {
									done = true
									return
								}
								panic(r)
							}
						}()
						v, status = itType.Slots.TpIterNext(ctx, it)
					}()
					if done {
						break
					}
					if status == IterError {
						if ctx != nil && ctx.HasException() && IsInstance(ctx.ActiveException, StopIterationType) {
							ctx.ClearException()
						}
						break
					}
					if status == IterExhausted {
						break
					}
					res = append(res, v)
				}
				return res
			}
			if itType != nil {
				if nextFn, _, okNext := itType.LookupMRO(DunderNext); okNext {
					if !nextFn.IsFunction() && !nextFn.IsBuiltinFunc() {
						// Bind once outside loop; BindDunder is //go:noinline.
						bound := BindDunder(ctx, nextFn, it)
						if ctx != nil && ctx.HasException() {
							return nil
						}
						nextFn = bound
					}
					var res []Value
					for {
						var v Value
						var done bool
						func() {
							defer func() {
								if r := recover(); r != nil {
									if exc, ok := r.(Value); ok && IsInstance(exc, StopIterationType) {
										done = true
										return
									}
									panic(r)
								}
							}()
							v = ctx.Invoke1(nextFn, it)
							if ctx != nil && ctx.HasException() {
								if IsInstance(ctx.ActiveException, StopIterationType) {
									ctx.ClearException()
									done = true
									return
								}
							}
						}()
						if done {
							break
						}
						res = append(res, v)
					}
					return res
				}
			}
		}
		// PEP 234 sequence fallback: __getitem__(0,1,2...) until IndexError.
		if seq := NewSeqIter(ctx, arg); seq.IsIter() {
			return ExtractIterableItems(ctx, seq)
		}
	}
	typeName := "object"
	if tp != nil {
		typeName = tp.Name
	}
	ctx.Raise(NewException(TypeErrorType, "'"+typeName+"' object is not iterable"))
	return nil
}

// NewFrozenDictVal wraps target dict into a frozendict Value.
func NewFrozenDictVal(target Value) Value {
	if !target.IsDict() {
		target = NewDictVal(0)
	}
	mp := &PyMappingProxy{
		Header: ObjectHeader{
			Kind: KindMappingProxy,
			Type: FrozenDictType,
		},
		Mapping: target,
	}
	return Value{ptr: &mp.Header}
}

func init() {
	initTypes()
}

// parsePyFloatString parses a Python float string literal, supporting optional
// leading/trailing whitespace, inf/infinity/nan (case-insensitive), and valid
// Python numeric underscores.
func parsePyFloatString(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if len(s) == 0 {
		return 0, false
	}
	lower := strings.ToLower(s)
	switch lower {
	case "inf", "+inf", "infinity", "+infinity":
		return math.Inf(1), true
	case "-inf", "-infinity":
		return math.Inf(-1), true
	case "nan", "+nan", "-nan":
		return math.NaN(), true
	}
	if strings.ContainsRune(s, '_') {
		var buf strings.Builder
		buf.Grow(len(s))
		for i := range len(s) {
			ch := s[i]
			if ch != '_' {
				buf.WriteByte(ch)
				continue
			}
			if i == 0 || i == len(s)-1 {
				return 0, false
			}
			prev, next := s[i-1], s[i+1]
			if !isASCIIDigit(prev) || !isASCIIDigit(next) {
				return 0, false
			}
		}
		s = buf.String()
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil && !math.IsInf(f, 0) {
		return 0, false
	}
	if math.IsInf(f, 0) && err != nil {
		// strconv.ParseFloat returns ErrRange on overflow to +/-Inf; Python
		// returns +/-inf for float('1e400').
		if errorsIsNumRange(err) {
			return f, true
		}
		return 0, false
	}
	return f, true
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func errorsIsNumRange(err error) bool {
	if ne, ok := err.(*strconv.NumError); ok {
		return ne.Err == strconv.ErrRange
	}
	return false
}

func formatPySingleQuote(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, "\\", "\\\\"), "'", "\\'") + "'"
}

func formatPyBytesRepr(b []byte) string {
	return "b'" + strings.ReplaceAll(strings.ReplaceAll(string(b), "\\", "\\\\"), "'", "\\'") + "'"
}

// floatFromInstance converts an object that is not a built-in number into a
// float. It uses the __float__ method when the object has one, and the
// __index__ method otherwise.
func floatFromInstance(ctx *ExecContext, a Value) (float64, bool) {
	inst := a.AsInstance()
	if inst.Header.Type == nil {
		return 0, false
	}
	if fn, _, ok := inst.Header.Type.LookupMRO(strFloat); ok && !fn.IsNone() {
		res := ctx.Invoke1(fn, a)
		if res.IsFloat64() {
			return res.AsFloat64(), true
		}
		return 0, false
	}
	if fn, _, ok := inst.Header.Type.LookupMRO(strIndex); ok && !fn.IsNone() {
		res := ctx.Invoke1(fn, a)
		if res.IsInt64() {
			return float64(res.AsInt64()), true
		}
	}
	return 0, false
}

// replaceOneByte replaces single ASCII byte oldByte in src with newBytes,
// honouring n (negative = all). It performs one counting pass to pre-size a
// single output buffer, then one fill pass — no rune decoding and no
// intermediate splits. Callers must have verified a match exists when they
// want to avoid a redundant scan; the function itself also handles zero
// matches by returning a copy.
func replaceOneByte(src []byte, oldByte byte, newBytes []byte, n int) []byte {
	if n == 0 || len(src) == 0 {
		out := make([]byte, len(src))
		copy(out, src)
		return out
	}
	limit := n
	if limit < 0 {
		limit = len(src) + 1
	}
	count := 0
	for i := range src {
		if count >= limit {
			break
		}
		if src[i] == oldByte {
			count++
		}
	}
	if count == 0 {
		out := make([]byte, len(src))
		copy(out, src)
		return out
	}
	outLen := len(src) + count*(len(newBytes)-1)
	out := make([]byte, 0, outLen)
	pos := 0
	done := 0
	for i := range src {
		if src[i] == oldByte && done < limit {
			out = append(out, src[pos:i]...)
			out = append(out, newBytes...)
			pos = i + 1
			done++
			if done >= limit {
				break
			}
		}
	}
	out = append(out, src[pos:]...)
	return out
}

// charIdxToByteIdx converts a CPython character index into a byte
// offset in the UTF-8 encoding of sb. Indices at or past the end map
// to len(sb).
func charIdxToByteIdx(sb []byte, ci int) int {
	if ci <= 0 {
		return 0
	}
	count := 0
	for i := 0; i < len(sb); {
		if count == ci {
			return i
		}
		_, size := utf8.DecodeRune(sb[i:])
		i += size
		count++
	}
	return len(sb)
}

func strCharLen(sb []byte) int {
	return utf8.RuneCount(sb)
}

func initTypes() {
	// 1. Pre-intern canonical dunder method names.
	DunderAdd = InternString("__add__")
	DunderSub = InternString("__sub__")
	DunderMul = InternString("__mul__")
	DunderAbs = InternString("__abs__")
	DunderLen = InternString("__len__")
	DunderGetItem = InternString("__getitem__")
	DunderSetItem = InternString("__setitem__")
	DunderCall = InternString("__call__")
	DunderGet = InternString("__get__")
	DunderSet = InternString("__set__")
	DunderInit = InternString("__init__")
	DunderGetAttr = InternString("__getattr__")
	DunderSetAttr = InternString("__setattr__")
	DunderIter = InternString("__iter__")
	DunderNext = InternString("__next__")
	DunderEnter = InternString("__enter__")
	DunderExit = InternString("__exit__")

	// Rich comparisons
	DunderLt = InternString("__lt__")
	DunderLe = InternString("__le__")
	DunderEq = InternString("__eq__")
	DunderNe = InternString("__ne__")
	DunderGt = InternString("__gt__")
	DunderGe = InternString("__ge__")

	// Reflected arithmetic
	DunderRAdd = InternString("__radd__")
	DunderRSub = InternString("__rsub__")
	DunderRMul = InternString("__rmul__")
	DunderRMatMul = InternString("__rmatmul__")
	DunderRTruediv = InternString("__rtruediv__")
	DunderRFloordiv = InternString("__rfloordiv__")
	DunderRMod = InternString("__rmod__")
	DunderRDivMod = InternString("__rdivmod__")
	DunderRPow = InternString("__rpow__")
	DunderRLShift = InternString("__rlshift__")
	DunderRRShift = InternString("__rrshift__")
	DunderRAnd = InternString("__rand__")
	DunderRXor = InternString("__rxor__")
	DunderROr = InternString("__ror__")

	// In-place arithmetic
	DunderIAdd = InternString("__iadd__")
	DunderISub = InternString("__isub__")
	DunderIMul = InternString("__imul__")
	DunderIMatMul = InternString("__imatmul__")
	DunderITruediv = InternString("__itruediv__")
	DunderIFloordiv = InternString("__ifloordiv__")
	DunderIMod = InternString("__imod__")
	DunderIPow = InternString("__ipow__")
	DunderILShift = InternString("__ilshift__")
	DunderIRShift = InternString("__irshift__")
	DunderIAnd = InternString("__iand__")
	DunderIXor = InternString("__ixor__")
	DunderIOr = InternString("__ior__")

	// Reflection, attributes & lifecycle
	DunderGetAttribute = InternString("__getattribute__")
	DunderDelAttr = InternString("__delattr__")
	DunderDir = InternString("__dir__")
	DunderContains = InternString("__contains__")
	DunderMissing = InternString("__missing__")
	DunderNew = InternString("__new__")
	DunderSetName = InternString("__set_name__")
	DunderInitSubclass = InternString("__init_subclass__")
	DunderPrepare = InternString("__prepare__")
	DunderMroEntries = InternString("__mro_entries__")
	DunderOrigBases = InternString("__orig_bases__")
	DunderSlots = InternString("__slots__")

	// 2. Bootstrap ObjectType and TypeType.
	ObjectType = &PyType{
		Header:     ObjectHeader{Kind: KindType},
		Name:       "object",
		RootShape:  defaultRootShape,
		VersionTag: allocTypeVersion(),
	}
	defaultRootShape.Type = ObjectType
	ObjectType.MRO = []*PyType{ObjectType}
	ObjectType.Slots.TpGetAttr = objectGetAttr
	ObjectType.Slots.TpSetAttr = objectSetAttr

	TypeType = &PyType{
		Header:     ObjectHeader{Kind: KindType},
		Name:       "type",
		Bases:      []*PyType{ObjectType},
		MRO:        []*PyType{nil, ObjectType},
		RootShape:  NewRootShapeForType(nil),
		VersionTag: allocTypeVersion(),
	}
	TypeType.RootShape.Type = TypeType
	TypeType.MRO[0] = TypeType
	TypeType.Header.Type = TypeType
	ObjectType.Header.Type = TypeType
	ObjectType.SetDict(NewDictVal(8).AsDict())
	TypeType.SetDict(NewDictVal(8).AsDict())
	TypeType.Slots.TpGetAttr = typeGetAttr
	TypeType.Slots.TpSetAttr = typeSetAttr
	TypeType.Slots.TpCall = typeTpCall
	TypeType.UsesDefaultTpCall = true
	TypeType.Slots.MpSubscript = typeMpSubscript

	// 3. Construct built-in primitive and heap object types.
	initPrimRootShape := func(t *PyType) {
		t.RootShape = &Shape{
			ID:        allocShapeID(),
			Type:      t,
			SlotIndex: 0,
			Attrs:     []ShapeAttr{{Name: strPrimAttr, Index: 0}},
		}
		empty := make([]ShapeTransition, 0, 4)
		t.RootShape.transitions.Store(&empty)
	}
	unwrapIntVal := func(v Value) (int64, bool) {
		if v.IsInt64() {
			return v.AsInt64(), true
		}
		if v.IsBool() {
			if v.AsBool() {
				return 1, true
			}
			return 0, true
		}
		if v.IsInstance() {
			inst := v.AsInstance()
			if inst.Header.Type != nil && (inst.Header.Type.Flags&FlagIsIntSub) != 0 &&
				len(inst.Slots) > 0 && inst.Slots[0].IsInt64() {
				return inst.Slots[0].AsInt64(), true
			}
		}
		return 0, false
	}

	NoneType = MustNewType("NoneType", []*PyType{ObjectType}, nil)
	IntType = MustNewType("int", []*PyType{ObjectType}, nil)
	initPrimRootShape(IntType)
	IntType.Slots.NbAdd = numericNbAdd
	IntType.Slots.NbSub = numericNbSub
	IntType.Slots.NbMul = numericNbMul
	IntType.Slots.NbAbs = intNbAbs

	intNewBuiltin := NewBuiltinFuncVal("int.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		valToConvert := Int64Val(0)
		if len(args) > 1 {
			valToConvert = args[1]
		}
		var num int64
		switch {
		case valToConvert.IsInt64():
			num = valToConvert.AsInt64()
		case valToConvert.IsFloat64():
			num = int64(valToConvert.AsFloat64())
		case valToConvert.IsBool():
			if valToConvert.AsBool() {
				num = 1
			}
		case valToConvert.IsAnyString():
			if parsed, ok := parseASCIIBase10Int64(valToConvert.AsString()); ok {
				num = parsed
			} else {
				n, _ := strconv.ParseInt(strings.TrimSpace(valToConvert.AsString()), 10, 64)
				num = n
			}
		case valToConvert.IsInstance():
			inst := valToConvert.AsInstance()
			if inst.Header.Type != nil && (inst.Header.Type.Flags&FlagIsIntSub) != 0 &&
				len(inst.Slots) > 0 && inst.Slots[0].IsInt64() {
				num = inst.Slots[0].AsInt64()
			}
		}
		if len(args) > 0 && args[0].IsType() && args[0].AsType() == IntType {
			return Int64Val(num)
		}
		cls := IntType
		if len(args) > 0 {
			if !args[0].IsType() {
				ctx.Raise(NewException(TypeErrorType, "int.__new__(X): X is not a type object"))
				return NoneVal()
			}
			cls = args[0].AsType()
			if cls != IntType && (cls.Flags&FlagIsIntSub) == 0 && !IsSubclass(cls, IntType) {
				ctx.Raise(NewException(TypeErrorType, "int.__new__("+cls.Name+"): "+cls.Name+" is not a subtype of int"))
				return NoneVal()
			}
		}
		inst := NewInstanceOfType(cls)
		instInst := inst.AsInstance()
		v := Int64Val(num)
		if len(instInst.Slots) == 0 {
			if !instInst.ExtendBootstrapSlot(0, v) {
				instInst.Slots = []Value{v}
			}
		} else {
			instInst.SetSlotOwned(0, v)
		}
		return inst
	})
	IntType.Dict.Set(DunderNew, intNewBuiltin)
	IntType.dunderNew = intNewBuiltin
	intReprBuiltin := NewBuiltinFuncVal("int.__repr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 {
			if args[0].Kind() == KindBigInt {
				return NewStringVal(args[0].AsBigInt().Val.String())
			}
			if n, ok := unwrapIntVal(args[0]); ok {
				return IntToStringVal(n)
			}
		}
		return NewStringVal("0")
	})
	IntType.Dict.Set(InternString("__repr__"), intReprBuiltin)
	IntType.Dict.Set(InternString("__str__"), intReprBuiltin)
	IntType.Dict.Set(InternString("__format__"), NewBuiltinFuncVal("int.__format__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) != 2 || !args[1].IsAnyString() {
			ctx.Raise(NewException(TypeErrorType, "int.__format__() takes exactly one argument (str)"))
			return NoneVal()
		}
		spec := args[1].AsString()
		if args[0].IsBool() {
			return NewStringVal(FormatBoolSpecCtx(ctx, args[0].AsBool(), spec))
		}
		if args[0].Kind() == KindBigInt {
			return NewStringVal(FormatIntSpecCtx(ctx, &args[0].AsBigInt().Val, spec))
		}
		if n, ok := unwrapIntVal(args[0]); ok {
			return NewStringVal(FormatInt64SpecCtx(ctx, n, spec))
		}
		ctx.Raise(NewException(TypeErrorType, "descriptor '__format__' requires a 'int' object"))
		return NoneVal()
	}))
	IntEqBuiltin = NewBuiltinFuncVal("int.__eq__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapIntVal(args[0])
		if !okA {
			return NotImplementedVal()
		}
		if b, okB := unwrapIntVal(args[1]); okB {
			return BoolVal(a == b)
		}
		if args[1].IsFloat64() {
			return BoolVal(float64(a) == args[1].AsFloat64())
		}
		return NotImplementedVal()
	})
	IntType.Dict.Set(DunderEq, IntEqBuiltin)
	IntType.Dict.Set(DunderNe, NewBuiltinFuncVal("int.__ne__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapIntVal(args[0])
		if !okA {
			return NotImplementedVal()
		}
		if b, okB := unwrapIntVal(args[1]); okB {
			return BoolVal(a != b)
		}
		if args[1].IsFloat64() {
			return BoolVal(float64(a) != args[1].AsFloat64())
		}
		return NotImplementedVal()
	}))
	IntType.Dict.Set(DunderLt, NewBuiltinFuncVal("int.__lt__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapIntVal(args[0])
		b, okB := unwrapIntVal(args[1])
		if okA && okB {
			return BoolVal(a < b)
		}
		return NotImplementedVal()
	}))
	IntType.Dict.Set(DunderLe, NewBuiltinFuncVal("int.__le__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapIntVal(args[0])
		b, okB := unwrapIntVal(args[1])
		if okA && okB {
			return BoolVal(a <= b)
		}
		return NotImplementedVal()
	}))
	IntType.Dict.Set(DunderGt, NewBuiltinFuncVal("int.__gt__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapIntVal(args[0])
		b, okB := unwrapIntVal(args[1])
		if okA && okB {
			return BoolVal(a > b)
		}
		return NotImplementedVal()
	}))
	IntType.Dict.Set(DunderGe, NewBuiltinFuncVal("int.__ge__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapIntVal(args[0])
		b, okB := unwrapIntVal(args[1])
		if okA && okB {
			return BoolVal(a >= b)
		}
		return NotImplementedVal()
	}))
	IntType.Dict.Set(InternString("__hash__"), NewBuiltinFuncVal("int.__hash__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 {
			if args[0].Kind() == KindBigInt {
				return Int64Val(HashBigInt(&args[0].AsBigInt().Val))
			}
			if n, ok := unwrapIntVal(args[0]); ok {
				return Int64Val(HashInt64(n))
			}
		}
		return Int64Val(0)
	}))
	IntType.Dict.Set(InternString("__bool__"), NewBuiltinFuncVal("int.__bool__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 {
			if n, ok := unwrapIntVal(args[0]); ok {
				return BoolVal(n != 0)
			}
		}
		return BoolVal(false)
	}))
	intIndexBuiltin := NewBuiltinFuncVal("int.__int__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 {
			if n, ok := unwrapIntVal(args[0]); ok {
				return Int64Val(n)
			}
		}
		return Int64Val(0)
	})
	IntType.Dict.Set(InternString("__int__"), intIndexBuiltin)
	IntType.Dict.Set(InternString("__index__"), intIndexBuiltin)
	IntType.Dict.Set(DunderAdd, NewBuiltinFuncVal("int.__add__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapIntVal(args[0])
		b, okB := unwrapIntVal(args[1])
		if okA && okB {
			return Int64Val(a + b)
		}
		return NotImplementedVal()
	}))
	IntType.Dict.Set(DunderRAdd, NewBuiltinFuncVal("int.__radd__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapIntVal(args[0])
		b, okB := unwrapIntVal(args[1])
		if okA && okB {
			return Int64Val(b + a)
		}
		return NotImplementedVal()
	}))
	IntType.Dict.Set(DunderSub, NewBuiltinFuncVal("int.__sub__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapIntVal(args[0])
		b, okB := unwrapIntVal(args[1])
		if okA && okB {
			return Int64Val(a - b)
		}
		return NotImplementedVal()
	}))
	IntType.Dict.Set(DunderRSub, NewBuiltinFuncVal("int.__rsub__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapIntVal(args[0])
		b, okB := unwrapIntVal(args[1])
		if okA && okB {
			return Int64Val(b - a)
		}
		return NotImplementedVal()
	}))
	intAndBuiltin := NewBuiltinFuncVal("int.__and__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapIntVal(args[0])
		b, okB := unwrapIntVal(args[1])
		if okA && okB {
			return Int64Val(a & b)
		}
		return NotImplementedVal()
	})
	IntType.Dict.Set(InternString("__and__"), intAndBuiltin)
	IntType.Dict.Set(DunderRAnd, intAndBuiltin)
	intOrBuiltin := NewBuiltinFuncVal("int.__or__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapIntVal(args[0])
		b, okB := unwrapIntVal(args[1])
		if okA && okB {
			return Int64Val(a | b)
		}
		return NotImplementedVal()
	})
	IntType.Dict.Set(InternString("__or__"), intOrBuiltin)
	IntType.Dict.Set(DunderROr, intOrBuiltin)
	intXorBuiltin := NewBuiltinFuncVal("int.__xor__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapIntVal(args[0])
		b, okB := unwrapIntVal(args[1])
		if okA && okB {
			return Int64Val(a ^ b)
		}
		return NotImplementedVal()
	})
	IntType.Dict.Set(InternString("__xor__"), intXorBuiltin)
	IntType.Dict.Set(DunderRXor, intXorBuiltin)
	IntType.Dict.Set(InternString("__invert__"), NewBuiltinFuncVal("int.__invert__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 {
			if n, ok := unwrapIntVal(args[0]); ok {
				return Int64Val(^n)
			}
		}
		return Int64Val(-1)
	}))
	IntType.Dict.Set(InternString("bit_length"), NewBuiltinFuncVal("int.bit_length", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 {
			if n, ok := unwrapIntVal(args[0]); ok {
				var u uint64
				if n < 0 {
					u = uint64(-n)
				} else {
					u = uint64(n)
				}
				return Int64Val(int64(bits.Len64(u)))
			}
			if args[0].Kind() == KindBigInt {
				return Int64Val(int64(args[0].AsBigInt().Val.BitLen()))
			}
		}
		return Int64Val(0)
	}))
	IntType.Dict.Set(InternString("bit_count"), NewBuiltinFuncVal("int.bit_count", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 {
			if n, ok := unwrapIntVal(args[0]); ok {
				var u uint64
				if n < 0 {
					u = uint64(-n)
				} else {
					u = uint64(n)
				}
				return Int64Val(int64(bits.OnesCount64(u)))
			}
			if args[0].Kind() == KindBigInt {
				words := args[0].AsBigInt().Val.Bits()
				var cnt int
				for _, w := range words {
					cnt += bits.OnesCount(uint(w))
				}
				return Int64Val(int64(cnt))
			}
		}
		return Int64Val(0)
	}))

	IntType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if callable.ptr == &IntType.Header && len(kwnames) == 0 && len(args) == 1 {
			a := args[0]
			if a.IsAnyString() {
				if parsed, ok := parseASCIIBase10Int64(a.AsString()); ok {
					return Int64Val(parsed)
				}
			} else if a.IsInt64() {
				return a
			}
		}
		pa, kw := splitStrKw(args, kwnames)
		if len(pa) == 0 {
			return Int64Val(0)
		}
		base := 10
		if len(pa) > 1 && pa[1].IsInt64() {
			base = int(pa[1].AsInt64())
		} else if bVal, ok := kw["base"]; ok && bVal.IsInt64() {
			base = int(bVal.AsInt64())
		}
		a := pa[0]
		if a.IsInt64() && base == 10 {
			return a
		}
		if a.Kind() == KindBigInt && base == 10 {
			return a
		}
		if a.IsFloat64() && base == 10 {
			return Int64Val(int64(a.AsFloat64()))
		}
		if a.IsBool() && base == 10 {
			if a.AsBool() {
				return Int64Val(1)
			}
			return Int64Val(0)
		}
		if a.IsAnyString() || a.IsBytes() || a.IsByteArray() {
			var s string
			switch {
			case a.IsAnyString():
				s = strings.TrimSpace(a.AsString())
			case a.IsBytes():
				s = strings.TrimSpace(string(a.AsBytes().Data))
			default:
				s = strings.TrimSpace(string(a.AsByteArray().Bytes()))
			}
			if base == 16 {
				switch {
				case strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X"):
					s = s[2:]
				case strings.HasPrefix(s, "+0x") || strings.HasPrefix(s, "+0X"):
					s = s[3:]
				case strings.HasPrefix(s, "-0x") || strings.HasPrefix(s, "-0X"):
					s = "-" + s[3:]
				}
			}
			if base == 10 {
				limit := int64(4300)
				if GetIntMaxStrDigitsHook != nil {
					limit = GetIntMaxStrDigitsHook(ctx)
				}
				if limit > 0 && int64(len(s)) > limit && countBase10Digits(s) > limit {
					ctx.Raise(NewException(ValueErrorType, "Exceeds the limit ("+strconv.FormatInt(limit, 10)+" digits) for integer string conversion; use sys.set_int_max_str_digits() to increase the limit"))
					return NoneVal()
				}
			}
			bi := new(big.Int)
			if _, ok := bi.SetString(s, base); ok {
				return normBig(bi)
			}
			ctx.Raise(NewException(ValueErrorType, "invalid literal for int() with base"+strconv.Itoa(base)+": '"+s+"'"))
			return NoneVal()
		}
		if a.IsInstance() {
			inst := a.AsInstance()
			if inst.Header.Type != nil && (inst.Header.Type.Flags&FlagIsIntSub) != 0 &&
				len(inst.Slots) > 0 && (inst.Slots[0].IsInt64() || inst.Slots[0].Kind() == KindBigInt) {
				return inst.Slots[0]
			}
		}
		if res, found, hadExc := invokeUnaryDunderPct(ctx, a, strInt); found {
			if hadExc {
				return NoneVal()
			}
			if iv, ok := pctExtractIntResult(res); ok {
				return iv
			}
			ctx.Raise(NewException(TypeErrorType, "__int__ returned non-int"))
			return NoneVal()
		}
		if res, found, hadExc := invokeUnaryDunderPct(ctx, a, strIndex); found {
			if hadExc {
				return NoneVal()
			}
			if iv, ok := pctExtractIntResult(res); ok {
				return iv
			}
			ctx.Raise(NewException(TypeErrorType, "__index__ returned non-int"))
			return NoneVal()
		}
		ctx.Raise(NewException(TypeErrorType, "int() argument must be a string or number"))
		return NoneVal()
	}

	IntType.Dict.Set(InternString("from_bytes"), NewBuiltinFuncVal("int.from_bytes", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		pa, kw := splitStrKw(args, kwnames)
		if len(pa) > 0 && pa[0].IsType() {
			pa = pa[1:]
		}
		if len(pa) < 1 {
			ctx.Raise(NewException(TypeErrorType, "from_bytes() takes at least 1 argument"))
			return NoneVal()
		}
		var rawBytes []byte
		if b, ok := bytesMethodArg(pa[0]); ok {
			rawBytes = b
		} else {
			items := ExtractIterableItems(ctx, pa[0])
			rawBytes = make([]byte, len(items))
			for i, it := range items {
				if it.IsInt64() {
					bVal := it.AsInt64()
					if bVal < 0 || bVal > 255 {
						ctx.Raise(NewException(ValueErrorType, "byte must be in range(0, 256)"))
						return NoneVal()
					}
					rawBytes[i] = byte(bVal)
				} else {
					ctx.Raise(NewException(TypeErrorType, "an integer is required"))
					return NoneVal()
				}
			}
		}
		byteorder := "big"
		if len(pa) > 1 && pa[1].IsAnyString() {
			byteorder = pa[1].AsString()
		} else if bo, ok := kw["byteorder"]; ok && bo.IsAnyString() {
			byteorder = bo.AsString()
		}
		signed := false
		if sVal, ok := kw["signed"]; ok {
			signed = sVal.IsTruthy()
		} else if len(pa) > 2 {
			signed = pa[2].IsTruthy()
		}
		if len(rawBytes) == 0 {
			return Int64Val(0)
		}
		bCopy := make([]byte, len(rawBytes))
		copy(bCopy, rawBytes)
		if byteorder == "little" {
			for i, j := 0, len(bCopy)-1; i < j; i, j = i+1, j-1 {
				bCopy[i], bCopy[j] = bCopy[j], bCopy[i]
			}
		} else if byteorder != "big" {
			ctx.Raise(NewException(ValueErrorType, "byteorder must be either 'little' or 'big'"))
			return NoneVal()
		}
		bi := new(big.Int).SetBytes(bCopy)
		if signed && (bCopy[0]&0x80) != 0 {
			shift := uint(len(bCopy) * 8)
			twoPow := new(big.Int).Lsh(big.NewInt(1), shift)
			bi.Sub(bi, twoPow)
		}
		return normBig(bi)
	}))

	IntType.Dict.Set(InternString("to_bytes"), NewBuiltinFuncVal("int.to_bytes", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		pa, kw := splitStrKw(args, kwnames)
		if len(pa) < 2 {
			ctx.Raise(NewException(TypeErrorType, "to_bytes() takes at least 1 argument"))
			return NoneVal()
		}
		self := pa[0]
		length := int(pa[1].AsInt64())
		byteorder := "big"
		if len(pa) > 2 && pa[2].IsAnyString() {
			byteorder = pa[2].AsString()
		} else if bo, ok := kw["byteorder"]; ok && bo.IsAnyString() {
			byteorder = bo.AsString()
		}
		signed := false
		if sVal, ok := kw["signed"]; ok {
			signed = sVal.IsTruthy()
		}
		bi := toBigInt(self)
		if !signed && bi.Sign() < 0 {
			ctx.Raise(NewException(OverflowErrorType, "can't convert negative int to unsigned"))
			return NoneVal()
		}
		if signed && bi.Sign() < 0 {
			shift := uint(length * 8)
			twoPow := new(big.Int).Lsh(big.NewInt(1), shift)
			bi = new(big.Int).Add(bi, twoPow)
		}
		b := bi.Bytes()
		if len(b) > length {
			ctx.Raise(NewException(OverflowErrorType, "int too big to convert"))
			return NoneVal()
		}
		res := make([]byte, length)
		copy(res[length-len(b):], b)
		if byteorder == "little" {
			for i, j := 0, len(res)-1; i < j; i, j = i+1, j-1 {
				res[i], res[j] = res[j], res[i]
			}
		} else if byteorder != "big" {
			ctx.Raise(NewException(ValueErrorType, "byteorder must be either 'little' or 'big'"))
			return NoneVal()
		}
		return NewBytesVal(res)
	}))

	IntType.Dict.Set(InternString("as_integer_ratio"), NewBuiltinFuncVal("int.as_integer_ratio", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "as_integer_ratio() takes at least 1 argument"))
			return NoneVal()
		}
		self := args[0]
		return NewTupleVal(self, Int64Val(1))
	}))

	intExactSelf := func(ctx *ExecContext, attrName string, args []Value) (Value, bool) {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '"+attrName+"' of 'int' object needs an argument"))
			return NoneVal(), false
		}
		self := args[0]
		if self.IsInt64() || self.Kind() == KindBigInt {
			return self, true
		}
		if self.IsBool() {
			return Int64Val(int64(self.num)), true
		}
		if self.IsInstance() {
			inst := self.AsInstance()
			if inst.Header.Type != nil && (inst.Header.Type.Flags&FlagIsIntSub) != 0 && len(inst.Slots) > 0 {
				inner := inst.Slots[0]
				if inner.IsInt64() || inner.Kind() == KindBigInt {
					return inner, true
				}
			}
		}
		ctx.Raise(NewException(TypeErrorType, "descriptor '"+attrName+"' requires a 'int' object"))
		return NoneVal(), false
	}
	intNumeratorGetter := NewBuiltinFuncVal("int.numerator", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		v, _ := intExactSelf(ctx, "numerator", args)
		return v
	})
	intDenominatorGetter := NewBuiltinFuncVal("int.denominator", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if _, ok := intExactSelf(ctx, "denominator", args); !ok {
			return NoneVal()
		}
		return Int64Val(1)
	})
	intRealGetter := NewBuiltinFuncVal("int.real", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		v, _ := intExactSelf(ctx, "real", args)
		return v
	})
	intImagGetter := NewBuiltinFuncVal("int.imag", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if _, ok := intExactSelf(ctx, "imag", args); !ok {
			return NoneVal()
		}
		return Int64Val(0)
	})
	IntType.Dict.Set(InternString("numerator"), NewPropertyVal(intNumeratorGetter, Value{}, Value{}))
	IntType.Dict.Set(InternString("denominator"), NewPropertyVal(intDenominatorGetter, Value{}, Value{}))
	IntType.Dict.Set(InternString("real"), NewPropertyVal(intRealGetter, Value{}, Value{}))
	IntType.Dict.Set(InternString("imag"), NewPropertyVal(intImagGetter, Value{}, Value{}))
	IntType.Dict.Set(InternString("conjugate"), NewBuiltinFuncVal("int.conjugate", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		v, _ := intExactSelf(ctx, "conjugate", args)
		return v
	}))
	IntType.Dict.Set(InternString("__float__"), NewBuiltinFuncVal("int.__float__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		v, ok := intExactSelf(ctx, "__float__", args)
		if !ok {
			return NoneVal()
		}
		if v.IsInt64() {
			return Float64Val(float64(v.AsInt64()))
		}
		if v.Kind() == KindBigInt {
			f, _ := v.AsBigInt().Val.Float64()
			return Float64Val(f)
		}
		ctx.Raise(NewException(TypeErrorType, "descriptor '__float__' requires an 'int' object"))
		return NoneVal()
	}))

	BoolType = MustNewType("bool", []*PyType{IntType}, nil)
	BoolType.Slots.NbAdd = numericNbAdd
	BoolType.Slots.NbSub = numericNbSub
	BoolType.Slots.NbMul = numericNbMul
	BoolType.Slots.NbAbs = intNbAbs
	BoolType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) == 0 {
			return BoolVal(false)
		}
		a := args[0]
		if a.ptr != nil && a.ptr.Kind == KindWeakProxy {
			res := weakProxyNbBool(ctx, a)
			if ctx != nil && ctx.HasException() {
				return NoneVal()
			}
			return res
		}
		if a.IsInstance() || a.Kind() == KindNative || a.IsMappingProxy() {
			if fn, _, ok := a.Type().LookupMRO(strBool); ok {
				var res Value
				if !fn.IsFunction() && !fn.IsBuiltinFunc() {
					bound := BindDunder(ctx, fn, a)
					if ctx != nil && ctx.HasException() {
						return NoneVal()
					}
					res = ctx.Invoke0(bound)
				} else {
					res = ctx.Invoke1(fn, a)
				}
				return BoolVal(res.IsTruthy())
			}
			if sqLen := a.Type().Slots.SqLen; sqLen != nil {
				return BoolVal(sqLen(ctx, a) != 0)
			}
		}
		return BoolVal(a.IsTruthy())
	}
	boolNewBuiltin := NewBuiltinFuncVal("bool.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) <= 1 {
			return BoolVal(false)
		}
		return BoolType.Slots.TpCall(ctx, callable, args[1:], nil)
	})
	BoolType.Dict.Set(DunderNew, boolNewBuiltin)
	BoolType.dunderNew = boolNewBuiltin

	FloatType = MustNewType("float", []*PyType{ObjectType}, nil)
	initPrimRootShape(FloatType)
	FloatType.Slots.NbAdd = numericNbAdd
	FloatType.Slots.NbSub = numericNbSub
	FloatType.Slots.NbMul = numericNbMul
	FloatType.Slots.NbAbs = floatNbAbs

	floatNewBuiltin := NewBuiltinFuncVal("float.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		var f float64
		if len(args) > 1 {
			a := args[1]
			switch {
			case a.IsFloat64():
				f = a.AsFloat64()
			case a.IsInt64():
				f = float64(a.AsInt64())
			case a.IsBool():
				if a.AsBool() {
					f = 1.0
				} else {
					f = 0.0
				}
			case a.IsAnyString():
				v, err := strconv.ParseFloat(strings.TrimSpace(a.AsString()), 64)
				if err == nil {
					f = v
				} else {
					ctx.Raise(NewException(ValueErrorType, "could not convert string to float:"+a.AsString()))
					return NoneVal()
				}
			case a.IsInstance():
				inst := a.AsInstance()
				if inst.Header.Type != nil && IsSubclass(inst.Header.Type, FloatType) &&
					len(inst.Slots) > 0 && inst.Slots[0].IsFloat64() {
					f = inst.Slots[0].AsFloat64()
				}
			}
		}
		if len(args) > 0 && args[0].IsType() && args[0].AsType() == FloatType {
			return Float64Val(f)
		}
		cls := FloatType
		if len(args) > 0 && args[0].IsType() {
			cls = args[0].AsType()
		}
		inst := NewInstanceOfType(cls)
		instInst := inst.AsInstance()
		if len(instInst.Slots) == 0 {
			instInst.Slots = []Value{Float64Val(f)}
		} else {
			instInst.SetSlotOwned(0, Float64Val(f))
		}
		return inst
	})
	unwrapFloatVal := func(a Value) (float64, bool) {
		if a.IsFloat64() {
			return a.AsFloat64(), true
		}
		if a.IsInstance() {
			inst := a.AsInstance()
			if inst.Header.Type != nil && IsSubclass(inst.Header.Type, FloatType) &&
				len(inst.Slots) > 0 && inst.Slots[0].IsFloat64() {
				return inst.Slots[0].AsFloat64(), true
			}
		}
		return 0, false
	}
	FloatType.Dict.Set(InternString("__hash__"), NewBuiltinFuncVal("float.__hash__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__hash__' of 'float' object needs an argument"))
			return NoneVal()
		}
		f, ok := unwrapFloatVal(args[0])
		if !ok {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__hash__' requires a 'float' object"))
			return NoneVal()
		}
		return Int64Val(HashDouble(f))
	}))
	floatRealGetter := NewBuiltinFuncVal("float.real", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'real' of 'float' object needs an argument"))
			return NoneVal()
		}
		f, ok := unwrapFloatVal(args[0])
		if !ok {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'real' requires a 'float' object"))
			return NoneVal()
		}
		return Float64Val(f)
	})
	floatImagGetter := NewBuiltinFuncVal("float.imag", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'imag' of 'float' object needs an argument"))
			return NoneVal()
		}
		if _, ok := unwrapFloatVal(args[0]); !ok {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'imag' requires a 'float' object"))
			return NoneVal()
		}
		return Float64Val(0.0)
	})
	FloatType.Dict.Set(InternString("real"), NewPropertyVal(floatRealGetter, Value{}, Value{}))
	FloatType.Dict.Set(InternString("imag"), NewPropertyVal(floatImagGetter, Value{}, Value{}))
	FloatType.Dict.Set(InternString("conjugate"), NewBuiltinFuncVal("float.conjugate", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'conjugate' of 'float' object needs an argument"))
			return NoneVal()
		}
		f, ok := unwrapFloatVal(args[0])
		if !ok {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'conjugate' requires a 'float' object"))
			return NoneVal()
		}
		return Float64Val(f)
	}))
	FloatType.Dict.Set(InternString("__format__"), NewBuiltinFuncVal("float.__format__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) != 2 || !args[1].IsAnyString() {
			ctx.Raise(NewException(TypeErrorType, "float.__format__() takes exactly one argument (str)"))
			return NoneVal()
		}
		f, ok := unwrapFloatVal(args[0])
		if !ok {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__format__' requires a 'float' object"))
			return NoneVal()
		}
		return NewStringVal(FormatFloatSpecCtx(ctx, f, args[1].AsString()))
	}))
	FloatType.Dict.Set(InternString("__float__"), NewBuiltinFuncVal("float.__float__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__float__' of 'float' object needs an argument"))
			return NoneVal()
		}
		if args[0].IsFloat64() {
			return args[0]
		}
		f, ok := unwrapFloatVal(args[0])
		if !ok {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__float__' requires a 'float' object"))
			return NoneVal()
		}
		return Float64Val(f)
	}))
	FloatType.Dict.Set(InternString("__int__"), NewBuiltinFuncVal("float.__int__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__int__' of 'float' object needs an argument"))
			return NoneVal()
		}
		f, ok := unwrapFloatVal(args[0])
		if !ok {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__int__' requires a 'float' object"))
			return NoneVal()
		}
		if math.IsNaN(f) {
			ctx.Raise(NewException(ValueErrorType, "cannot convert float NaN to integer"))
			return NoneVal()
		}
		if math.IsInf(f, 0) {
			ctx.Raise(NewException(OverflowErrorType, "cannot convert float infinity to integer"))
			return NoneVal()
		}
		bf := new(big.Float).SetFloat64(f)
		bi, _ := bf.Int(nil)
		return normBig(bi)
	}))
	FloatType.Dict.Set(DunderNew, floatNewBuiltin)
	FloatType.dunderNew = floatNewBuiltin

	FloatType.Dict.Set(InternString("as_integer_ratio"), NewBuiltinFuncVal("float.as_integer_ratio", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "as_integer_ratio() takes at least 1 argument"))
			return NoneVal()
		}
		f, ok := unwrapFloatVal(args[0])
		if !ok {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'as_integer_ratio' requires a 'float' object"))
			return NoneVal()
		}
		if math.IsInf(f, 0) {
			ctx.Raise(NewException(OverflowErrorType, "cannot convert Infinity to integer ratio"))
			return NoneVal()
		}
		if math.IsNaN(f) {
			ctx.Raise(NewException(ValueErrorType, "cannot convert NaN to integer ratio"))
			return NoneVal()
		}
		rat := new(big.Rat).SetFloat64(f)
		if rat == nil {
			ctx.Raise(NewException(ValueErrorType, "cannot convert float to integer ratio"))
			return NoneVal()
		}
		num := rat.Num()
		denom := rat.Denom()
		var numVal, denomVal Value
		if num.IsInt64() {
			numVal = Int64Val(num.Int64())
		} else {
			numVal = NewBigIntVal(new(big.Int).Set(num))
		}
		if denom.IsInt64() {
			denomVal = Int64Val(denom.Int64())
		} else {
			denomVal = NewBigIntVal(new(big.Int).Set(denom))
		}
		return NewTupleVal(numVal, denomVal)
	}))

	FloatType.Dict.Set(InternString("is_integer"), NewBuiltinFuncVal("float.is_integer", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "is_integer() takes at least 1 argument"))
			return NoneVal()
		}
		f, ok := unwrapFloatVal(args[0])
		if !ok {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'is_integer' requires a 'float' object"))
			return NoneVal()
		}
		return BoolVal(!math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f)
	}))

	FloatType.Dict.Set(InternString("hex"), NewBuiltinFuncVal("float.hex", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "hex() takes at least 1 argument"))
			return NoneVal()
		}
		f, ok := unwrapFloatVal(args[0])
		if !ok {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'hex' requires a 'float' object"))
			return NoneVal()
		}
		if math.IsNaN(f) {
			return NewStringVal("nan")
		}
		if math.IsInf(f, 1) {
			return NewStringVal("inf")
		}
		if math.IsInf(f, -1) {
			return NewStringVal("-inf")
		}
		return NewStringVal(fmt.Sprintf("%x", f))
	}))

	fromhexBuiltin := NewBuiltinFuncVal("float.fromhex", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "fromhex() takes at least 1 argument"))
			return NoneVal()
		}
		target := args[0]
		if target.IsType() && len(args) >= 2 {
			target = args[1]
		}
		if !target.IsAnyString() {
			ctx.Raise(NewException(TypeErrorType, "fromhex() argument must be str"))
			return NoneVal()
		}
		s := strings.TrimSpace(target.AsString())
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			ctx.Raise(NewException(ValueErrorType, "invalid hexadecimal floating-point string:"+s))
			return NoneVal()
		}
		return Float64Val(f)
	})
	FloatType.Dict.Set(InternString("fromhex"), fromhexBuiltin)

	FloatType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) == 0 {
			return Float64Val(0.0)
		}
		a := args[0]
		if a.IsFloat64() {
			return a
		}
		if a.IsInt64() {
			return Float64Val(float64(a.AsInt64()))
		}
		if a.Kind() == KindBigInt {
			f, _ := new(big.Float).SetInt(&a.AsBigInt().Val).Float64()
			if math.IsInf(f, 0) {
				ctx.Raise(NewException(OverflowErrorType, "int too large to convert to float"))
				return NoneVal()
			}
			return Float64Val(f)
		}
		if a.IsBool() {
			if a.AsBool() {
				return Float64Val(1.0)
			}
			return Float64Val(0.0)
		}
		if a.IsAnyString() {
			raw := a.AsString()
			if f, ok := parsePyFloatString(raw); ok {
				return Float64Val(f)
			}
			ctx.Raise(NewException(ValueErrorType, "could not convert string to float: "+formatPySingleQuote(raw)))
			return NoneVal()
		}
		if a.IsBytes() {
			b := a.AsBytes().Data
			raw := string(b)
			if f, ok := parsePyFloatString(raw); ok {
				return Float64Val(f)
			}
			ctx.Raise(NewException(ValueErrorType, "could not convert string to float: "+formatPyBytesRepr(b)))
			return NoneVal()
		}
		if a.IsByteArray() {
			b := a.AsByteArray().Bytes()
			raw := string(b)
			if f, ok := parsePyFloatString(raw); ok {
				return Float64Val(f)
			}
			ctx.Raise(NewException(ValueErrorType, "could not convert string to float: bytearray("+formatPyBytesRepr(b)+")"))
			return NoneVal()
		}
		if a.IsInstance() {
			// A number-like object converts through __float__ or __index__.
			if f, ok := floatFromInstance(ctx, a); ok {
				return Float64Val(f)
			}
			if ctx != nil && ctx.HasException() {
				return NoneVal()
			}
		}
		if res, found, hadExc := invokeUnaryDunderPct(ctx, a, strFloat); found {
			if hadExc {
				return NoneVal()
			}
			if res.IsFloat64() {
				return res
			}
			if res.IsInstance() {
				inst := res.AsInstance()
				if inst.Header.Type != nil && IsSubclass(inst.Header.Type, FloatType) &&
					len(inst.Slots) > 0 && inst.Slots[0].IsFloat64() {
					return Float64Val(inst.Slots[0].AsFloat64())
				}
			}
			ctx.Raise(NewException(TypeErrorType, "__float__ returned non-float"))
			return NoneVal()
		}
		if res, found, hadExc := invokeUnaryDunderPct(ctx, a, strIndex); found {
			if hadExc {
				return NoneVal()
			}
			iv, ok := pctExtractIntResult(res)
			if !ok {
				ctx.Raise(NewException(TypeErrorType, "__index__ returned non-int"))
				return NoneVal()
			}
			if iv.Kind() == KindBigInt {
				f, _ := new(big.Float).SetInt(&iv.AsBigInt().Val).Float64()
				if math.IsInf(f, 0) {
					ctx.Raise(NewException(OverflowErrorType, "int too large to convert to float"))
					return NoneVal()
				}
				return Float64Val(f)
			}
			return Float64Val(float64(iv.AsInt64()))
		}
		ctx.Raise(NewException(TypeErrorType, "float() argument must be a string or number"))
		return NoneVal()
	}

	initComplexType()

	BigIntType = MustNewType("bigint", []*PyType{IntType}, nil)
	BigIntType.Slots.NbAdd = numericNbAdd
	BigIntType.Slots.NbSub = numericNbSub
	BigIntType.Slots.NbMul = numericNbMul
	BigIntType.Slots.NbAbs = bigIntNbAbs

	StrType = MustNewType("str", []*PyType{ObjectType}, nil)
	initPrimRootShape(StrType)
	unwrapStrVal := func(v Value) (string, bool) {
		if v.IsAnyString() {
			return v.AsString(), true
		}
		if v.IsInstance() {
			inst := v.AsInstance()
			if inst.Header.Type != nil && (inst.Header.Type.Flags&FlagIsStrSub) != 0 &&
				len(inst.Slots) > 0 && inst.Slots[0].IsAnyString() {
				return inst.Slots[0].AsString(), true
			}
		}
		return "", false
	}
	StrType.Slots.NbAdd = strNbAdd
	StrType.Slots.NbMul = strNbMul
	StrType.Slots.SqLen = strSqLen
	StrType.Slots.SqItem = strSqItem
	StrType.Slots.MpSubscript = strMpSubscript
	StrType.Slots.TpIter = func(ctx *ExecContext, o Value) Value {
		return NewIterVal(o)
	}
	strNewBuiltin := NewBuiltinFuncVal("str.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		s := NewStringVal("")
		npos := len(args) - len(kwnames)
		if npos > 1 {
			a := args[1]
			var encodingVal Value
			var errorsVal Value
			if npos >= 3 {
				encodingVal = args[2]
			}
			if npos >= 4 {
				errorsVal = args[3]
			}
			for i, kn := range kwnames {
				name, _ := unwrapStrVal(kn)
				switch name {
				case "encoding":
					encodingVal = args[npos+i]
				case "errors":
					errorsVal = args[npos+i]
				}
			}

			if (errorsVal.ptr != nil && !errorsVal.IsNone()) && (encodingVal.ptr == nil || encodingVal.IsNone()) {
				encodingVal = NewStringVal("utf-8")
			}

			switch {
			case encodingVal.ptr != nil && !encodingVal.IsNone():
				b, ok := bytesMethodArg(a)
				if !ok {
					ctx.Raise(NewException(TypeErrorType, "decoding to str need a bytes-like object, got '"+a.Type().Name+"'"))
					return NoneVal()
				}
				encStr, ok := unwrapStrVal(encodingVal)
				if !ok {
					ctx.Raise(NewException(TypeErrorType, "str() argument 'encoding' must be str"))
					return NoneVal()
				}
				decoded, err := DecodeBytesToString(b, encStr)
				if err != nil {
					return raiseUnicodeDecodeErr(ctx, err, encStr, b)
				}
				s = NewStringVal(decoded)
			case a.IsInt64():
				s = IntToStringVal(a.AsInt64())
			case a.IsAnyString():
				s = a
			case a.IsInstance():
				inst := a.AsInstance()
				switch {
				case inst.Header.Type != nil && (inst.Header.Type.Flags&FlagIsStrSub) != 0 &&
					len(inst.Slots) > 0 && inst.Slots[0].IsAnyString():
					s = inst.Slots[0]
				case ctx != nil && a.Type() != nil && a.Type() != StrType:
					if strFn, _, ok := a.Type().LookupMRO(strStr); ok {
						res := ctx.Invoke1(strFn, a)
						if res.IsAnyString() {
							s = res
						} else {
							s = NewStringVal(res.String())
						}
					} else {
						s = NewStringVal(a.String())
					}
				default:
					s = NewStringVal(a.String())
				}
			case ctx != nil && a.Type() != nil && a.Type() != StrType:
				if strFn, _, ok := a.Type().LookupMRO(strStr); ok {
					res := ctx.Invoke1(strFn, a)
					if res.IsAnyString() {
						s = res
					} else {
						s = NewStringVal(res.String())
					}
				} else if reprFn, _, ok := a.Type().LookupMRO(strRepr); ok {
					res := ctx.Invoke1(reprFn, a)
					if res.IsAnyString() {
						s = res
					} else {
						s = NewStringVal(res.String())
					}
				} else {
					s = NewStringVal(a.String())
				}
			default:
				s = NewStringVal(a.String())
			}
		}
		if len(args) > 0 && args[0].IsType() && args[0].AsType() == StrType {
			return s
		}
		cls := StrType
		if len(args) > 0 {
			if !args[0].IsType() {
				ctx.Raise(NewException(TypeErrorType, "str.__new__(X): X is not a type object"))
				return NoneVal()
			}
			cls = args[0].AsType()
			if cls != StrType && (cls.Flags&FlagIsStrSub) == 0 && !IsSubclass(cls, StrType) {
				ctx.Raise(NewException(TypeErrorType, "str.__new__("+cls.Name+"): "+cls.Name+" is not a subtype of str"))
				return NoneVal()
			}
		}
		inst := NewInstanceOfType(cls)
		instInst := inst.AsInstance()
		if len(instInst.Slots) == 0 {
			if !instInst.ExtendBootstrapSlot(0, s) {
				instInst.Slots = []Value{s}
			}
		} else {
			instInst.SetSlotOwned(0, s)
		}
		return inst
	})
	StrType.Dict.Set(DunderNew, strNewBuiltin)
	StrType.dunderNew = strNewBuiltin
	StrType.Dict.Set(InternString("__str__"), NewBuiltinFuncVal("str.__str__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 {
			if s, ok := unwrapStrVal(args[0]); ok {
				return NewStringVal(s)
			}
		}
		return NewStringVal("")
	}))
	StrType.Dict.Set(InternString("__repr__"), NewBuiltinFuncVal("str.__repr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 {
			if s, ok := unwrapStrVal(args[0]); ok {
				return NewStringVal(strconv.Quote(s))
			}
		}
		return NewStringVal("''")
	}))
	StrType.Dict.Set(InternString("__format__"), NewBuiltinFuncVal("str.__format__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) != 2 || !args[1].IsAnyString() {
			ctx.Raise(NewException(TypeErrorType, "str.__format__() takes exactly one argument (str)"))
			return NoneVal()
		}
		if s, ok := unwrapStrVal(args[0]); ok {
			return NewStringVal(FormatStrSpecCtx(ctx, s, args[1].AsString()))
		}
		ctx.Raise(NewException(TypeErrorType, "descriptor '__format__' requires a 'str' object"))
		return NoneVal()
	}))
	StrEqBuiltin = NewBuiltinFuncVal("str.__eq__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapStrVal(args[0])
		b, okB := unwrapStrVal(args[1])
		if okA && okB {
			return BoolVal(a == b)
		}
		return NotImplementedVal()
	})
	StrType.Dict.Set(DunderEq, StrEqBuiltin)
	StrType.Dict.Set(DunderNe, NewBuiltinFuncVal("str.__ne__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapStrVal(args[0])
		b, okB := unwrapStrVal(args[1])
		if okA && okB {
			return BoolVal(a != b)
		}
		return NotImplementedVal()
	}))
	StrType.Dict.Set(DunderLt, NewBuiltinFuncVal("str.__lt__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapStrVal(args[0])
		b, okB := unwrapStrVal(args[1])
		if okA && okB {
			return BoolVal(a < b)
		}
		return NotImplementedVal()
	}))
	StrType.Dict.Set(DunderLe, NewBuiltinFuncVal("str.__le__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapStrVal(args[0])
		b, okB := unwrapStrVal(args[1])
		if okA && okB {
			return BoolVal(a <= b)
		}
		return NotImplementedVal()
	}))
	StrType.Dict.Set(DunderGt, NewBuiltinFuncVal("str.__gt__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapStrVal(args[0])
		b, okB := unwrapStrVal(args[1])
		if okA && okB {
			return BoolVal(a > b)
		}
		return NotImplementedVal()
	}))
	StrType.Dict.Set(DunderGe, NewBuiltinFuncVal("str.__ge__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		a, okA := unwrapStrVal(args[0])
		b, okB := unwrapStrVal(args[1])
		if okA && okB {
			return BoolVal(a >= b)
		}
		return NotImplementedVal()
	}))
	StrType.Dict.Set(InternString("__hash__"), NewBuiltinFuncVal("str.__hash__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 {
			if s, ok := unwrapStrVal(args[0]); ok {
				return Int64Val(int64(HashString(s)))
			}
		}
		return Int64Val(0)
	}))
	StrType.Dict.Set(DunderLen, NewBuiltinFuncVal("str.__len__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return raiseTypeError(ctx, "descriptor '__len__' of 'str' object needs an argument")
		}
		if _, ok := unwrapStrVal(args[0]); !ok {
			return raiseTypeError(ctx, "descriptor '__len__' for 'str' objects doesn't apply to a '"+args[0].Type().Name+"' object")
		}
		return Int64Val(strSqLen(ctx, args[0]))
	}))
	StrType.Dict.Set(DunderAdd, NewBuiltinFuncVal("str.__add__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) != 2 {
			return raiseTypeError(ctx, "str.__add__ takes 2 arguments")
		}
		return strNbAdd(ctx, args[0], args[1])
	}))
	StrType.Dict.Set(DunderMul, NewBuiltinFuncVal("str.__mul__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) != 2 {
			return raiseTypeError(ctx, "str.__mul__ takes 2 arguments")
		}
		return strNbMul(ctx, args[0], args[1])
	}))
	StrType.Dict.Set(DunderRMul, NewBuiltinFuncVal("str.__rmul__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) != 2 {
			return raiseTypeError(ctx, "str.__rmul__ takes 2 arguments")
		}
		return strNbMul(ctx, args[0], args[1])
	}))
	StrType.Dict.Set(strMod, NewBuiltinFuncVal("str.__mod__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) != 2 {
			return raiseTypeError(ctx, "str.__mod__ takes 2 arguments")
		}
		if s, ok := unwrapStrVal(args[0]); ok {
			return formatStringModCtx(ctx, s, args[1])
		}
		return NotImplementedVal()
	}))

	StrType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		npos := len(args) - len(kwnames)
		if npos == 0 && len(kwnames) == 0 {
			return NewStringVal("")
		}
		a := args[0]
		var encodingVal Value
		var errorsVal Value
		if npos >= 2 {
			encodingVal = args[1]
		}
		if npos >= 3 {
			errorsVal = args[2]
		}
		for i, kn := range kwnames {
			name, _ := unwrapStrVal(kn)
			switch name {
			case "encoding":
				encodingVal = args[npos+i]
			case "errors":
				errorsVal = args[npos+i]
			}
		}
		if (errorsVal.ptr != nil && !errorsVal.IsNone()) && (encodingVal.ptr == nil || encodingVal.IsNone()) {
			encodingVal = NewStringVal("utf-8")
		}
		if encodingVal.ptr != nil && !encodingVal.IsNone() {
			b, ok := bytesMethodArg(a)
			if !ok {
				ctx.Raise(NewException(TypeErrorType, "decoding to str need a bytes-like object, got '"+a.Type().Name+"'"))
				return NoneVal()
			}
			encStr, ok := unwrapStrVal(encodingVal)
			if !ok {
				ctx.Raise(NewException(TypeErrorType, "str() argument 'encoding' must be str"))
				return NoneVal()
			}
			decoded, err := DecodeBytesToString(b, encStr)
			if err != nil {
				return raiseUnicodeDecodeErr(ctx, err, encStr, b)
			}
			return NewStringVal(decoded)
		}
		if a.IsInt64() {
			return IntToStringVal(a.AsInt64())
		}
		if a.IsAnyString() {
			if callable.IsType() && callable.AsType() == StrType {
				if a.Type() == StrType {
					return a
				}
				return NewStringVal(a.AsString())
			}
			cls := StrType
			if callable.IsType() {
				cls = callable.AsType()
			}
			inst := NewInstanceOfType(cls)
			instInst := inst.AsInstance()
			s := NewStringVal(a.AsString())
			if len(instInst.Slots) == 0 {
				if !instInst.ExtendBootstrapSlot(0, s) {
					instInst.Slots = []Value{s}
				}
			} else {
				instInst.SetSlotOwned(0, s)
			}
			return inst
		}
		if ctx != nil && a.Type() != nil && a.Type() != StrType {
			if strFn, _, ok := a.Type().LookupMRO(strStr); ok {
				var res Value
				if !strFn.IsFunction() && !strFn.IsBuiltinFunc() {
					bound := BindDunder(ctx, strFn, a)
					if ctx.HasException() {
						return NoneVal()
					}
					res = ctx.Invoke0(bound)
				} else {
					res = ctx.Invoke1(strFn, a)
				}
				if res.IsAnyString() {
					return res
				}
				return NewStringVal(res.String())
			}
			if reprFn, _, ok := a.Type().LookupMRO(strRepr); ok {
				var res Value
				if !reprFn.IsFunction() && !reprFn.IsBuiltinFunc() {
					bound := BindDunder(ctx, reprFn, a)
					if ctx.HasException() {
						return NoneVal()
					}
					res = ctx.Invoke0(bound)
				} else {
					res = ctx.Invoke1(reprFn, a)
				}
				if res.IsAnyString() {
					return res
				}
				return NewStringVal(res.String())
			}
		}
		return NewStringVal(a.String())
	}

	// Backfill Type = StrType on heap dunder strings interned prior to StrType creation.
	for _, d := range []Value{DunderGetItem, DunderSetItem, DunderCall, DunderInit, DunderGetAttr, DunderSetAttr} {
		if d.IsString() {
			d.ptr.Type = StrType
		}
	}

	StrType.Dict.Set(InternString("maketrans"), NewBuiltinFuncVal("maketrans", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) == 1 {
			resDict := NewDictVal(16).AsDict()
			if args[0].IsDict() {
				for _, it := range args[0].AsDict().Items() {
					var k Value
					if it.Key.IsAnyString() && len(it.Key.AsString()) > 0 {
						r, _ := utf8.DecodeRuneInString(it.Key.AsString())
						k = Int64Val(int64(r))
					} else {
						k = it.Key
					}
					resDict.Set(k, it.Value)
				}
			}
			return Value{ptr: &resDict.Header}
		}
		var resDict *PyDict
		if len(args) >= 2 {
			fs := args[0].AsString()
			ts := args[1].AsString()
			if isASCII(fs) && isASCII(ts) {
				if len(fs) != len(ts) {
					ctx.Raise(NewException(ValueErrorType, "the first two maketrans arguments must have equal length"))
					return NoneVal()
				}
				resDict = NewDictVal(max(len(fs), 16)).AsDict()
				for i := range len(fs) {
					resDict.Set(Int64Val(int64(fs[i])), Int64Val(int64(ts[i])))
				}
			} else {
				fromStr := []rune(fs)
				toStr := []rune(ts)
				if len(fromStr) != len(toStr) {
					ctx.Raise(NewException(ValueErrorType, "the first two maketrans arguments must have equal length"))
					return NoneVal()
				}
				resDict = NewDictVal(max(len(fromStr), 16)).AsDict()
				for i := range fromStr {
					resDict.Set(Int64Val(int64(fromStr[i])), Int64Val(int64(toStr[i])))
				}
			}
		} else {
			resDict = NewDictVal(16).AsDict()
		}
		if len(args) >= 3 {
			for _, r := range args[2].AsString() {
				resDict.Set(Int64Val(int64(r)), NoneVal())
			}
		}
		return Value{ptr: &resDict.Header}
	}))

	StrType.Dict.Set(InternString("lower"), NewBuiltinFuncVal("lower", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'lower' of 'str' object needs an argument"))
			return NoneVal()
		}
		if IsInlineStrASCII(args[0]) {
			n := int(args[0].num & 0xFF)
			out := uint64(n)
			for i := range n {
				c := byte(args[0].num >> ((i + 1) * 8))
				if c >= 'A' && c <= 'Z' {
					c += 'a' - 'A'
				}
				out |= uint64(c) << ((i + 1) * 8)
			}
			return Value{num: out, ptr: &tagInlineStr}
		}
		s, ok := unwrapStrVal(args[0])
		if !ok {
			s = args[0].AsString()
		}
		return strCaseTransform(args[0], s, false)
	}))

	StrType.Dict.Set(InternString("upper"), NewBuiltinFuncVal("upper", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'upper' of 'str' object needs an argument"))
			return NoneVal()
		}
		if IsInlineStrASCII(args[0]) {
			n := int(args[0].num & 0xFF)
			out := uint64(n)
			for i := range n {
				c := byte(args[0].num >> ((i + 1) * 8))
				if c >= 'a' && c <= 'z' {
					c -= 'a' - 'A'
				}
				out |= uint64(c) << ((i + 1) * 8)
			}
			return Value{num: out, ptr: &tagInlineStr}
		}
		s, ok := unwrapStrVal(args[0])
		if !ok {
			s = args[0].AsString()
		}
		return strCaseTransform(args[0], s, true)
	}))

	StrType.Dict.Set(InternString("startswith"), NewBuiltinFuncVal("startswith", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "startswith() takes at least 1 argument"))
			return NoneVal()
		}
		var sBuf, pBuf [7]byte
		sb := valueStringBytes(args[0], &sBuf)
		sLen := strCharLen(sb)
		start := 0
		end := sLen
		if len(args) > 2 && !args[2].IsNone() {
			if args[2].IsInt64() {
				start = int(args[2].AsInt64())
			}
			if start < 0 {
				start += sLen
				if start < 0 {
					start = 0
				}
			} else if start > sLen {
				start = sLen
			}
		}
		if len(args) > 3 && !args[3].IsNone() {
			if args[3].IsInt64() {
				end = int(args[3].AsInt64())
			}
			if end < 0 {
				end += sLen
				if end < 0 {
					end = 0
				}
			} else if end > sLen {
				end = sLen
			}
		}
		if start > end {
			start = end
		}
		start = charIdxToByteIdx(sb, start)
		end = charIdxToByteIdx(sb, end)
		sb = sb[start:end]
		prefix := args[1]
		if prefix.IsTuple() {
			for _, item := range prefix.AsTuple().Items {
				if bytes.HasPrefix(sb, valueStringBytes(item, &pBuf)) {
					return BoolVal(true)
				}
			}
			return BoolVal(false)
		}
		return BoolVal(bytes.HasPrefix(sb, valueStringBytes(prefix, &pBuf)))
	}))

	StrType.Dict.Set(InternString("endswith"), NewBuiltinFuncVal("endswith", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "endswith() takes at least 1 argument"))
			return NoneVal()
		}
		var sBuf, pBuf [7]byte
		sb := valueStringBytes(args[0], &sBuf)
		sLen := strCharLen(sb)
		start := 0
		end := sLen
		if len(args) > 2 && !args[2].IsNone() {
			if args[2].IsInt64() {
				start = int(args[2].AsInt64())
			}
			if start < 0 {
				start += sLen
				if start < 0 {
					start = 0
				}
			} else if start > sLen {
				start = sLen
			}
		}
		if len(args) > 3 && !args[3].IsNone() {
			if args[3].IsInt64() {
				end = int(args[3].AsInt64())
			}
			if end < 0 {
				end += sLen
				if end < 0 {
					end = 0
				}
			} else if end > sLen {
				end = sLen
			}
		}
		if start > end {
			start = end
		}
		start = charIdxToByteIdx(sb, start)
		end = charIdxToByteIdx(sb, end)
		sb = sb[start:end]
		suffix := args[1]
		if suffix.IsTuple() {
			for _, item := range suffix.AsTuple().Items {
				if bytes.HasSuffix(sb, valueStringBytes(item, &pBuf)) {
					return BoolVal(true)
				}
			}
			return BoolVal(false)
		}
		return BoolVal(bytes.HasSuffix(sb, valueStringBytes(suffix, &pBuf)))
	}))

	StrType.Dict.Set(InternString("replace"), NewBuiltinFuncVal("replace", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 3 {
			ctx.Raise(NewException(TypeErrorType, "replace() takes at least 2 arguments"))
			return NoneVal()
		}
		n := -1
		if len(args) > 3 && args[3].IsInt64() {
			n = int(args[3].AsInt64())
		}
		if args[0].ptr == &tagInlineStr {
			var sBuf, oldBuf [7]byte
			sb := inlineStrSlice(args[0], &sBuf)
			var ob []byte
			if args[1].ptr == &tagInlineStr {
				ob = inlineStrSlice(args[1], &oldBuf)
			} else {
				sOld := args[1].AsString()
				ob = unsafe.Slice(unsafe.StringData(sOld), len(sOld))
			}
			if n == 0 {
				return args[0]
			}
			// 1-byte ASCII fast path: zero-alloc miss check, single-buffer hit.
			if len(ob) == 1 && ob[0] < 128 {
				if bytes.IndexByte(sb, ob[0]) == -1 {
					return args[0]
				}
				var newBuf [7]byte
				var nb []byte
				if args[2].ptr == &tagInlineStr {
					nb = inlineStrSlice(args[2], &newBuf)
				} else {
					sNew := args[2].AsString()
					nb = unsafe.Slice(unsafe.StringData(sNew), len(sNew))
				}
				out := replaceOneByte(sb, ob[0], nb, n)
				if len(out) <= 7 {
					return SmallStringFromBytes(out)
				}
				return NewStringVal(unsafe.String(unsafe.SliceData(out), len(out)))
			}
			if len(ob) > 0 && !bytes.Contains(sb, ob) {
				return args[0]
			}
			var newBuf [7]byte
			var nb []byte
			if args[2].ptr == &tagInlineStr {
				nb = inlineStrSlice(args[2], &newBuf)
			} else {
				sNew := args[2].AsString()
				nb = unsafe.Slice(unsafe.StringData(sNew), len(sNew))
			}
			out := bytes.Replace(sb, ob, nb, n)
			if len(out) <= 7 {
				return SmallStringFromBytes(out)
			}
			return NewStringVal(string(out))
		}
		s := args[0].AsString()
		var oldBuf, newBuf [7]byte
		var oldStr string
		if args[1].ptr == &tagInlineStr {
			ob := inlineStrSlice(args[1], &oldBuf)
			oldStr = unsafe.String(&oldBuf[0], len(ob))
		} else {
			oldStr = args[1].AsString()
		}
		if n != 0 && len(oldStr) == 1 && oldStr[0] < 128 {
			srcBytes := unsafe.Slice(unsafe.StringData(s), len(s))
			if bytes.IndexByte(srcBytes, oldStr[0]) == -1 {
				if args[0].Type() == StrType {
					return args[0]
				}
				return NewStringVal(s)
			}
			var newStrFast string
			if args[2].ptr == &tagInlineStr {
				nb := inlineStrSlice(args[2], &newBuf)
				newStrFast = unsafe.String(&newBuf[0], len(nb))
			} else {
				newStrFast = args[2].AsString()
			}
			newBytes := unsafe.Slice(unsafe.StringData(newStrFast), len(newStrFast))
			out := replaceOneByte(srcBytes, oldStr[0], newBytes, n)
			if len(out) <= 7 {
				return SmallStringFromBytes(out)
			}
			return NewStringVal(unsafe.String(unsafe.SliceData(out), len(out)))
		}
		if n == 0 || (len(oldStr) > 0 && !strings.Contains(s, oldStr)) {
			if args[0].Type() == StrType {
				return args[0]
			}
			return NewStringVal(s)
		}
		var newStr string
		if args[2].ptr == &tagInlineStr {
			nb := inlineStrSlice(args[2], &newBuf)
			newStr = unsafe.String(&newBuf[0], len(nb))
		} else {
			newStr = args[2].AsString()
		}
		return NewStringVal(strings.Replace(s, oldStr, newStr, n))
	}))

	TypeType.Dict.Set(DunderCall, NewBuiltinFuncVal("type.__call__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__call__' of 'type' object needs an argument"))
			return NoneVal()
		}
		cls := args[0]
		return typeTpCall(ctx, cls, args[1:], kwnames)
	}))

	StrJoinBuiltin = NewBuiltinFuncVal("join", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "join() takes exactly one argument"))
			return NoneVal()
		}
		var sepBuf [7]byte
		var sepBytes []byte
		var sepStr string
		sepInline := args[0].ptr == &tagInlineStr
		switch {
		case sepInline:
			sepBytes = inlineStrSlice(args[0], &sepBuf)
		case args[0].ptr != nil && args[0].ptr.Kind == KindString:
			sepStr = (*PyString)(unsafe.Pointer(args[0].ptr)).Data
		default:
			sepStr = args[0].AsString()
		}
		sepLen := args[0].StringByteLen()
		iterable := args[1]
		// Fast path for exact str separator and concrete list/tuple of exact strs:
		// 0 heap allocs for empty, single-element, or <=7B SSO results;
		// 1 exact allocation for >7B results (eliminating strings.Builder double alloc).
		sepExact := sepInline || (args[0].ptr != nil && args[0].ptr.Kind == KindString && args[0].ptr.Type == StrType)
		joinExactItems := func(items []Value) (Value, bool) {
			n := len(items)
			if n == 0 {
				return SmallStringVal(""), true
			}
			if n == 1 {
				if isExactStr(items[0]) {
					return items[0], true
				}
				return Value{}, false
			}
			if sepLen > 0 && (n-1) > math.MaxInt/sepLen {
				return Value{}, false
			}
			total := sepLen * (n - 1)
			for _, it := range items {
				var l int
				switch {
				case it.ptr == &tagInlineStr:
					l = int(it.num & 0xFF)
				case it.ptr != nil && it.ptr.Kind == KindString && it.ptr.Type == StrType:
					l = len((*PyString)(unsafe.Pointer(it.ptr)).Data)
				default:
					return Value{}, false
				}
				if l > math.MaxInt-total {
					return Value{}, false
				}
				total += l
			}
			if total == 0 {
				return SmallStringVal(""), true
			}
			if total <= 7 {
				var out [7]byte
				pos := 0
				for i, it := range items {
					if i > 0 && sepLen > 0 {
						if sepInline {
							pos += copy(out[pos:], sepBytes)
						} else {
							pos += copy(out[pos:], sepStr)
						}
					}
					if it.ptr == &tagInlineStr {
						raw := it.num
						ilen := int(raw & 0xFF)
						for j := range ilen {
							out[pos] = byte(raw >> ((uint(j) + 1) * 8))
							pos++
						}
					} else {
						pos += copy(out[pos:], (*PyString)(unsafe.Pointer(it.ptr)).Data)
					}
				}
				return SmallStringFromBytes(out[:total]), true
			}
			buf := make([]byte, total)
			pos := 0
			for i, it := range items {
				if i > 0 && sepLen > 0 {
					if sepInline {
						pos += copy(buf[pos:], sepBytes)
					} else {
						pos += copy(buf[pos:], sepStr)
					}
				}
				if it.ptr == &tagInlineStr {
					raw := it.num
					ilen := int(raw & 0xFF)
					for j := range ilen {
						buf[pos] = byte(raw >> ((uint(j) + 1) * 8))
						pos++
					}
				} else {
					pos += copy(buf[pos:], (*PyString)(unsafe.Pointer(it.ptr)).Data)
				}
			}
			obj := &PyString{
				Header: ObjectHeader{Kind: KindString, Type: StrType},
				Data:   unsafe.String(&buf[0], total),
			}
			return Value{ptr: &obj.Header}, true
		}

		// Streaming container paths avoid building an intermediate []Value
		// slice of every item.
		var b strings.Builder
		joinItems := func(items []Value) Value {
			if sepExact {
				if res, ok := joinExactItems(items); ok {
					return res
				}
			}
			if len(items) == 0 {
				return NewStringVal("")
			}
			total := sepLen * (len(items) - 1)
			for _, it := range items {
				if n := it.StringByteLen(); n > 0 || it.IsAnyString() {
					total += n
				} else {
					total += 16
				}
			}
			b.Grow(total)
			for i, it := range items {
				if i > 0 && sepLen > 0 {
					if sepInline {
						b.Write(sepBytes)
					} else {
						b.WriteString(sepStr)
					}
				}
				if !it.WriteToBuilder(&b) {
					b.WriteString(it.String())
				}
			}
			return NewStringVal(b.String())
		}
		switch {
		case iterable.IsList():
			return joinItems(iterable.AsList().Items)
		case iterable.IsTuple():
			return joinItems(iterable.AsTuple().Items)
		case iterable.IsGenerator():
			gen := iterable.AsGenerator()
			sep := sepStr
			if sepInline {
				sep = unsafe.String(unsafe.SliceData(sepBytes), len(sepBytes))
			}
			if JoinGeneratorHook != nil {
				if res, ok := JoinGeneratorHook(ctx, sep, gen); ok {
					if ctx.HasException() {
						panic(ctx.ActiveException)
					}
					return res
				}
			}
			b.Grow(8192)
			first := true
			for {
				v, status := gen.Send(ctx, NoneVal())
				if status == IterExhausted {
					break
				}
				if status == IterError {
					if ctx.HasException() {
						panic(ctx.ActiveException)
					}
					break
				}
				if !first {
					if sepInline {
						if len(sepBytes) > 0 {
							b.Write(sepBytes)
						}
					} else if len(sep) > 0 {
						b.WriteString(sep)
					}
				}
				first = false
				if !v.WriteToBuilder(&b) {
					b.WriteString(v.String())
				}
			}
		default:
			return joinItems(ExtractIterableItems(ctx, iterable))
		}
		return NewStringVal(b.String())
	})
	StrJoinBuiltin.AsBuiltinFunc().FastID = BuiltinFastStrJoin
	StrType.Dict.Set(InternString("join"), StrJoinBuiltin)

	StrType.Dict.Set(InternString("encode"), NewBuiltinFuncVal("encode", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'encode' of 'str' object needs an argument"))
			return NoneVal()
		}
		s, ok := strMethodArg(args[0])
		if !ok {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'encode' requires a 'str' object"))
			return NoneVal()
		}
		encStr := "utf-8"
		errStr := "strict"
		npos := len(args) - len(kwnames)
		if npos >= 2 && !args[1].IsNone() {
			if e, ok := strMethodArg(args[1]); ok {
				encStr = e
			} else {
				ctx.Raise(NewException(TypeErrorType, "encode() argument 'encoding' must be str"))
				return NoneVal()
			}
		}
		if npos >= 3 && !args[2].IsNone() {
			if e, ok := strMethodArg(args[2]); ok {
				errStr = e
			} else {
				ctx.Raise(NewException(TypeErrorType, "encode() argument 'errors' must be str"))
				return NoneVal()
			}
		}
		for i, kn := range kwnames {
			name := kn.AsString()
			v := args[npos+i]
			if name == "encoding" && !v.IsNone() {
				if e, ok := strMethodArg(v); ok {
					encStr = e
				}
			} else if name == "errors" && !v.IsNone() {
				if e, ok := strMethodArg(v); ok {
					errStr = e
				}
			}
		}
		b, err := EncodeStringToBytes(s, encStr, errStr)
		if err != nil {
			if detail, ok := err.(*UnicodeEncodeDetail); ok {
				return RaiseUnicodeEncodeError(ctx, detail.Encoding, detail.Object, detail.Start, detail.End, detail.Reason)
			}
			msg := err.Error()
			if after, ok := strings.CutPrefix(msg, "UnicodeError: "); ok {
				ctx.Raise(NewException(UnicodeErrorType, after))
			} else {
				ctx.Raise(NewException(LookupErrorType, strings.TrimPrefix(msg, "LookupError: ")))
			}
			return NoneVal()
		}
		return NewBytesVal(b)
	}))

	initStrExtraMethods()

	ListType = MustNewType("list", []*PyType{ObjectType}, nil)
	ListType.Slots.NbAdd = listNbAdd
	ListType.Slots.NbMul = listNbMul
	ListType.Slots.SqLen = listSqLen
	ListType.Slots.SqItem = listSqItem
	ListType.Slots.MpSubscript = listMpSubscript
	ListType.Slots.SqAssItem = listSqAssItem
	ListType.Slots.MpAssSubscript = listMpAssSubscript
	ListType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) == 0 {
			return NewListVal()
		}
		src := args[0]
		if src.IsRange() {
			start := int64(src.RangeStart())
			stop := int64(src.RangeStop())
			n := int(stop - start)
			if n <= 0 {
				return NewListVal()
			}
			items := make([]Value, n)
			for i := range items {
				items[i] = Int64Val(start + int64(i))
			}
			return NewListFromOwnedSlice(items)
		}
		if src.IsHeapRange() {
			r := src.AsHeapRange()
			n, ok := rangeLen(r.Start, r.Stop, r.Step)
			if !ok || n <= 0 {
				return NewListVal()
			}
			items := make([]Value, n)
			cur := r.Start
			for i := range items {
				items[i] = Int64Val(cur)
				cur += r.Step
			}
			return NewListFromOwnedSlice(items)
		}
		if src.IsList() {
			l := src.AsList()
			if MultiThreadedFlag.Load() {
				l.mu.RLock()
				cp := make([]Value, len(l.Items))
				copy(cp, l.Items)
				l.mu.RUnlock()
				return NewListFromOwnedSlice(cp)
			}
			cp := make([]Value, len(l.Items))
			copy(cp, l.Items)
			return NewListFromOwnedSlice(cp)
		}
		if src.IsTuple() {
			t := src.AsTuple()
			cp := make([]Value, len(t.Items))
			copy(cp, t.Items)
			return NewListFromOwnedSlice(cp)
		}
		if src.IsIter() {
			it := src.AsIter()
			if it.Kind == IterKindRange {
				if n, ok := rangeLen(it.Cur, it.Stop, it.Step); ok {
					if n == 0 {
						return NewListVal()
					}
					items := make([]Value, n)
					cur := it.Cur
					for i := range items {
						items[i] = Int64Val(cur)
						cur += it.Step
					}
					it.Cur = it.Stop
					return NewListFromOwnedSlice(items)
				}
			}
		}
		return NewListVal(ExtractIterableItems(ctx, src)...)
	}
	listNewBuiltin := NewBuiltinFuncVal("list.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		cls := ListType
		if len(args) > 0 && args[0].IsType() {
			cls = args[0].AsType()
		}
		l := NewListVal().AsList()
		l.Header.Type = cls
		return Value{num: uint64(KindList), ptr: &l.Header}
	})
	ListType.Dict.Set(DunderNew, listNewBuiltin)
	ListType.dunderNew = listNewBuiltin
	listInitBuiltin := NewBuiltinFuncVal("list.__init__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsList() {
			return NoneVal()
		}
		l := args[0].AsList()
		if len(args) <= 1 {
			l.Items = l.Items[:0]
			ArenaSyncListFromGo(args[0])
			return NoneVal()
		}
		src := args[1]
		if src.IsList() && src.AsList() == l {
			cp := make([]Value, len(l.Items))
			copy(cp, l.Items)
			l.Items = cp
			ArenaSyncListFromGo(args[0])
			return NoneVal()
		}
		l.Items = l.Items[:0]
		if src.IsRange() {
			start := int64(src.RangeStart())
			stop := int64(src.RangeStop())
			n := int(stop - start)
			if n > 0 {
				items := make([]Value, n)
				for i := range items {
					items[i] = Int64Val(start + int64(i))
				}
				l.Items = items
			}
			ArenaSyncListFromGo(args[0])
			return NoneVal()
		}
		if src.IsHeapRange() {
			r := src.AsHeapRange()
			if n, ok := rangeLen(r.Start, r.Stop, r.Step); ok && n > 0 {
				items := make([]Value, n)
				cur := r.Start
				for i := range items {
					items[i] = Int64Val(cur)
					cur += r.Step
				}
				l.Items = items
			}
			ArenaSyncListFromGo(args[0])
			return NoneVal()
		}
		if src.IsList() {
			o := src.AsList()
			if MultiThreadedFlag.Load() {
				o.mu.RLock()
				cp := make([]Value, len(o.Items))
				copy(cp, o.Items)
				o.mu.RUnlock()
				l.Items = append(l.Items, cp...)
			} else {
				l.Items = append(l.Items, o.Items...)
			}
			ArenaSyncListFromGo(args[0])
			return NoneVal()
		}
		if src.IsTuple() {
			l.Items = append(l.Items, src.AsTuple().Items...)
			ArenaSyncListFromGo(args[0])
			return NoneVal()
		}
		if src.IsIter() {
			it := src.AsIter()
			if it.Kind == IterKindRange {
				if n, ok := rangeLen(it.Cur, it.Stop, it.Step); ok {
					if n > 0 {
						items := make([]Value, n)
						cur := it.Cur
						for i := range items {
							items[i] = Int64Val(cur)
							cur += it.Step
						}
						it.Cur = it.Stop
						l.Items = items
					}
					ArenaSyncListFromGo(args[0])
					return NoneVal()
				}
			}
		}
		l.Items = append(l.Items, ExtractIterableItems(ctx, src)...)
		ArenaSyncListFromGo(args[0])
		return NoneVal()
	})
	ListType.Dict.Set(DunderInit, listInitBuiltin)
	ListType.dunderInit = listInitBuiltin
	ListType.Dict.Set(DunderGetItem, NewBuiltinFuncVal("__getitem__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__getitem__' of 'list' object needs an argument"))
			return NoneVal()
		}
		return listMpSubscript(ctx, args[0], args[1])
	}))
	ListType.Dict.Set(DunderSetItem, NewBuiltinFuncVal("__setitem__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 3 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__setitem__' of 'list' object needs 2 arguments"))
			return NoneVal()
		}
		listMpAssSubscript(ctx, args[0], args[1], args[2])
		return NoneVal()
	}))
	ListType.Dict.Set(DunderLen, NewBuiltinFuncVal("__len__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__len__' of 'list' object needs an argument"))
			return NoneVal()
		}
		return Int64Val(int64(args[0].AsList().Len()))
	}))
	ListType.Dict.Set(DunderIter, NewBuiltinFuncVal("__iter__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__iter__' of 'list' object needs an argument"))
			return NoneVal()
		}
		return NewIterVal(args[0])
	}))
	ListType.Dict.Set(DunderContains, NewBuiltinFuncVal("__contains__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return BoolVal(false)
		}
		return BoolVal(listContainsCtx(ctx, args[0].AsList(), args[1]))
	}))
	ListType.Dict.Set(InternString("index"), NewBuiltinFuncVal("index", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "index expected at least 1 argument, got 0"))
			return NoneVal()
		}
		items := args[0].AsList().Items
		target := args[1]
		start := 0
		stop := len(items)
		if len(args) > 2 && args[2].IsInt64() {
			start = int(args[2].AsInt64())
			if start < 0 {
				start += len(items)
				if start < 0 {
					start = 0
				}
			}
		}
		if len(args) > 3 && args[3].IsInt64() {
			stop = int(args[3].AsInt64())
			if stop < 0 {
				stop += len(items)
			}
			if stop > len(items) {
				stop = len(items)
			}
		}
		for i := start; i < stop && i < len(items); i++ {
			if Equals(items[i], target) {
				return Int64Val(int64(i))
			}
		}
		ctx.Raise(NewException(ValueErrorType, fmt.Sprintf("%v is not in list", target)))
		return NoneVal()
	}))
	ListType.Dict.Set(InternString("count"), NewBuiltinFuncVal("count", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "count() takes exactly one argument"))
			return NoneVal()
		}
		items := args[0].AsList().Items
		target := args[1]
		var n int64
		for _, it := range items {
			if Equals(it, target) {
				n++
			}
		}
		return Int64Val(n)
	}))
	ListType.Dict.Set(InternString("sort"), NewBuiltinFuncVal("sort", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsList() {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'sort' requires a list"))
			return NoneVal()
		}
		var keyFn Value
		reverse := false
		if len(kwnames) > 0 {
			kwStart := len(args) - len(kwnames)
			for i, kn := range kwnames {
				v := args[kwStart+i]
				switch kn.AsString() {
				case "key":
					keyFn = v
				case "reverse":
					reverse = v.IsTruthy()
				default:
					ctx.Raise(NewException(TypeErrorType, "sort() got an unexpected keyword argument '"+kn.AsString()+"'"))
					return NoneVal()
				}
			}
		}
		l := args[0].AsList()
		SortList(ctx, l, keyFn, reverse)
		ArenaSyncListFromGo(args[0])
		return NoneVal()
	}))
	ListType.Dict.Set(InternString("insert"), NewBuiltinFuncVal("insert", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 3 {
			ctx.Raise(NewException(TypeErrorType, "insert expected 2 arguments"))
			return NoneVal()
		}
		l := args[0].AsList()
		idx := int(args[1].AsInt64())
		l.mu.Lock()
		if idx < 0 {
			idx += len(l.Items)
			if idx < 0 {
				idx = 0
			}
		}
		if idx > len(l.Items) {
			idx = len(l.Items)
		}
		l.Items = append(l.Items, NoneVal())
		copy(l.Items[idx+1:], l.Items[idx:])
		l.Items[idx] = args[2]
		l.mu.Unlock()
		ArenaSyncListFromGo(args[0])
		return NoneVal()
	}))
	ListType.Dict.Set(InternString("remove"), NewBuiltinFuncVal("remove", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "list.remove() takes exactly one argument"))
			return NoneVal()
		}
		l := args[0].AsList()
		target := args[1]
		l.mu.Lock()
		found := false
		for i, it := range l.Items {
			if Equals(it, target) {
				copy(l.Items[i:], l.Items[i+1:])
				l.Items = l.Items[:len(l.Items)-1]
				found = true
				break
			}
		}
		l.mu.Unlock()
		if !found {
			ctx.Raise(NewException(ValueErrorType, "list.remove(x): x not in list"))
			return NoneVal()
		}
		ArenaSyncListFromGo(args[0])
		return NoneVal()
	}))
	ListType.Dict.Set(InternString("reverse"), NewBuiltinFuncVal("reverse", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'reverse' of 'list' object needs an argument"))
			return NoneVal()
		}
		l := args[0].AsList()
		l.mu.Lock()
		for i, j := 0, len(l.Items)-1; i < j; i, j = i+1, j-1 {
			l.Items[i], l.Items[j] = l.Items[j], l.Items[i]
		}
		l.mu.Unlock()
		ArenaSyncListFromGo(args[0])
		return NoneVal()
	}))
	ListType.Dict.Set(InternString("copy"), NewBuiltinFuncVal("copy", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'copy' of 'list' object needs an argument"))
			return NoneVal()
		}
		return NewListVal(args[0].AsList().CopyItems()...)
	}))
	ListType.Dict.Set(InternString("append"), NewBuiltinFuncVal("append", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "append() takes exactly one argument"))
			return NoneVal()
		}
		list := args[0].AsList()
		list.Append(args[1])
		ArenaSyncListFromGo(args[0])
		return NoneVal()
	}))

	ListExtendBuiltin = NewBuiltinFuncVal("extend", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "extend() takes exactly one argument"))
			return NoneVal()
		}
		list := args[0].AsList()
		if args[1].IsList() {
			src := args[1].AsList()
			if src == list {
				dup := make([]Value, len(src.Items))
				copy(dup, src.Items)
				list.Items = append(list.Items, dup...)
			} else {
				list.Items = append(list.Items, src.Items...)
			}
			ArenaSyncListFromGo(args[0])
			return NoneVal()
		}
		if args[1].IsTuple() {
			list.Items = append(list.Items, args[1].AsTuple().Items...)
			ArenaSyncListFromGo(args[0])
			return NoneVal()
		}
		itVal := NewIterVal(args[1])
		if itVal.IsGenerator() {
			// __iter__ implemented as a generator (e.g. collection
			// sequences): drive it through the resume protocol instead
			// of misreading the generator frame as a PyIter.
			gen := itVal.AsGenerator()
			for {
				item, status := gen.Send(ctx, NoneVal())
				if status != IterYielded {
					break
				}
				if ctx.HasException() {
					ArenaSyncListFromGo(args[0])
					return NoneVal()
				}
				list.Append(item)
			}
			ArenaSyncListFromGo(args[0])
			return NoneVal()
		}
		it := itVal.AsIter()
		for {
			item, ok := it.Next()
			if !ok {
				break
			}
			list.Append(item)
		}
		ArenaSyncListFromGo(args[0])
		return NoneVal()
	})
	ListExtendBuiltin.AsBuiltinFunc().FastID = BuiltinFastListExtend
	ListType.Dict.Set(InternString("extend"), ListExtendBuiltin)

	ListType.Dict.Set(InternString("pop"), NewBuiltinFuncVal("pop", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'pop' of 'list' object needs an argument"))
			return NoneVal()
		}
		list := args[0].AsList()
		list.mu.Lock()
		if len(list.Items) == 0 {
			list.mu.Unlock()
			ctx.Raise(NewException(IndexErrorType, "pop from empty list"))
			return NoneVal()
		}
		idx := len(list.Items) - 1
		if len(args) > 1 && args[1].IsInt64() {
			idx = int(args[1].AsInt64())
			if idx < 0 {
				idx += len(list.Items)
			}
		}
		if idx < 0 || idx >= len(list.Items) {
			list.mu.Unlock()
			ctx.Raise(NewException(IndexErrorType, "pop index out of range"))
			return NoneVal()
		}
		res := list.Items[idx]
		copy(list.Items[idx:], list.Items[idx+1:])
		list.Items = list.Items[:len(list.Items)-1]
		list.mu.Unlock()
		ArenaSyncListFromGoRetain(args[0], res)
		return res
	}))
	ListType.Dict.Set(InternString("clear"), NewBuiltinFuncVal("clear", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'clear' of 'list' object needs an argument"))
			return NoneVal()
		}
		list := args[0].AsList()
		list.mu.Lock()
		list.Items = list.Items[:0]
		list.mu.Unlock()
		ArenaSyncListFromGo(args[0])
		return NoneVal()
	}))

	ListType.Dict.Set(InternString("__delitem__"), NewBuiltinFuncVal("__delitem__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__delitem__' of 'list' object needs 2 arguments"))
			return NoneVal()
		}
		list := args[0].AsList()
		if args[1].IsSlice() {
			// `del lst[a:b:c]` deletes a (possibly strided) slice, matching
			// CPython's list.__delitem__ slice semantics.
			sl := args[1].AsSlice()
			start, stop, step, sliceLen, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, len(list.Items))
			if err != nil {
				panic(err.Error())
			}
			list.mu.Lock()
			if step == 1 {
				list.Items = append(list.Items[:start], list.Items[stop:]...)
				list.mu.Unlock()
				ArenaSyncListFromGo(args[0])
				return NoneVal()
			}
			keep := make([]Value, 0, len(list.Items)-sliceLen)
			del := start
			for i := range len(list.Items) {
				if i == del {
					del += step
					continue
				}
				keep = append(keep, list.Items[i])
			}
			list.Items = keep
			list.mu.Unlock()
			ArenaSyncListFromGo(args[0])
			return NoneVal()
		}
		if !args[1].IsInt64() {
			ctx.Raise(NewException(TypeErrorType, "list indices must be integers"))
			return NoneVal()
		}
		idx := int(args[1].AsInt64())
		list.mu.Lock()
		if idx < 0 {
			idx += len(list.Items)
		}
		if idx < 0 || idx >= len(list.Items) {
			list.mu.Unlock()
			ctx.Raise(NewException(IndexErrorType, "list assignment index out of range"))
			return NoneVal()
		}
		copy(list.Items[idx:], list.Items[idx+1:])
		list.Items = list.Items[:len(list.Items)-1]
		list.mu.Unlock()
		ArenaSyncListFromGo(args[0])
		return NoneVal()
	}))
	ListType.Dict.Set(InternString("__hash__"), NoneVal())
	ListType.Dict.Set(DunderEq, NewBuiltinFuncVal("list.__eq__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsList() || !args[1].IsList() {
			return NotImplementedVal()
		}
		return compareSliceRich(ctx, args[0].AsList().Items, args[1].AsList().Items, CmpEQ)
	}))
	ListType.Dict.Set(DunderNe, NewBuiltinFuncVal("list.__ne__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsList() || !args[1].IsList() {
			return NotImplementedVal()
		}
		return compareSliceRich(ctx, args[0].AsList().Items, args[1].AsList().Items, CmpNEQ)
	}))
	listAddBuiltin := NewBuiltinFuncVal("list.__add__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "list.__add__ takes 2 arguments"))
			return NoneVal()
		}
		return listNbAdd(ctx, args[0], args[1])
	})
	ListType.Dict.Set(DunderAdd, listAddBuiltin)
	ListType.dunderAdd = listAddBuiltin
	listMulBuiltin := NewBuiltinFuncVal("list.__mul__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "list.__mul__ takes 2 arguments"))
			return NoneVal()
		}
		return listNbMul(ctx, args[0], args[1])
	})
	ListType.Dict.Set(DunderMul, listMulBuiltin)
	ListType.dunderMul = listMulBuiltin
	ListType.Dict.Set(DunderRMul, listMulBuiltin)
	ListType.dunderRMul = listMulBuiltin
	ListType.syncDunderSlots()

	DictType = MustNewType("dict", []*PyType{ObjectType}, nil)
	DictType.Slots.SqLen = dictSqLen
	DictType.Slots.MpSubscript = dictMpSubscript
	DictType.Slots.MpAssSubscript = dictMpAssSubscript

	dictNewBuiltin := NewBuiltinFuncVal("dict.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		cls := DictType
		if len(args) > 0 && args[0].IsType() {
			cls = args[0].AsType()
		}
		posArgs := max(len(args)-1-len(kwnames), 0)
		totalHint := len(kwnames)
		if posArgs == 1 {
			other := args[1]
			switch {
			case other.IsDict():
				totalHint += other.AsDict().Len()
			case other.IsMappingProxy() && other.AsMappingProxy().Mapping.IsDict():
				totalHint += other.AsMappingProxy().Mapping.AsDict().Len()
			case other.IsList():
				totalHint += len(other.AsList().Items)
			case other.IsTuple():
				totalHint += len(other.AsTuple().Items)
			case other.IsSet():
				totalHint += other.AsSet().Len()
			case other.IsDictView():
				totalHint += other.AsDictView().Dict.Len()
			default:
				if totalHint == 0 {
					totalHint = 1
				}
			}
		}
		var d *PyDict
		switch {
		case totalHint == 0:
			d = NewDictVal(0).AsDict()
		case totalHint <= 5:
			d = NewSmallDictDirect(0)
		default:
			d = NewDictVal(totalHint).AsDict()
		}
		if cls != DictType {
			d.Header.Type = cls
		}
		return Value{num: uint64(KindDict), ptr: &d.Header}
	})
	DictType.Dict.Set(DunderNew, dictNewBuiltin)
	DictType.dunderNew = dictNewBuiltin

	DictType.Dict.Set(DunderGetItem, NewBuiltinFuncVal("__getitem__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__getitem__' of 'dict' object needs an argument"))
			return NoneVal()
		}
		return dictMpSubscript(ctx, args[0], args[1])
	}))
	DictType.Dict.Set(DunderSetItem, NewBuiltinFuncVal("__setitem__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 3 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__setitem__' of 'dict' object needs 2 arguments"))
			return NoneVal()
		}
		dictMpAssSubscript(ctx, args[0], args[1], args[2])
		return NoneVal()
	}))

	DictType.Dict.Set(InternString("__delitem__"), NewBuiltinFuncVal("__delitem__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__delitem__' of 'dict' object needs 2 arguments"))
			return NoneVal()
		}
		d := args[0].AsDict()
		if !d.Delete(args[1]) {
			ctx.Raise(NewException(KeyErrorType, fmt.Sprintf("KeyError: %v", args[1])))
			return NoneVal()
		}
		return NoneVal()
	}))

	DictType.Dict.Set(InternString("get"), NewBuiltinFuncVal("get", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "get expected at least 1 arguments, got 0"))
			return NoneVal()
		}
		d := args[0].AsDict()
		if val, ok := d.Get(args[1]); ok {
			return val
		}
		if len(args) > 2 {
			return args[2]
		}
		return NoneVal()
	}))

	initDictViewTypes()

	DictType.Dict.Set(InternString("keys"), NewBuiltinFuncVal("keys", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'keys' of 'dict' object needs an argument"))
			return NoneVal()
		}
		return NewDictKeysVal(args[0].AsDict())
	}))

	DictType.Dict.Set(InternString("values"), NewBuiltinFuncVal("values", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'values' of 'dict' object needs an argument"))
			return NoneVal()
		}
		return NewDictValuesVal(args[0].AsDict())
	}))

	DictType.Dict.Set(InternString("items"), NewBuiltinFuncVal("items", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'items' of 'dict' object needs an argument"))
			return NoneVal()
		}
		return NewDictItemsVal(args[0].AsDict())
	}))

	DictType.Dict.Set(InternString("copy"), NewBuiltinFuncVal("copy", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'copy' of 'dict' object needs an argument"))
			return NoneVal()
		}
		newD := args[0].AsDict().Copy()
		return Value{ptr: &newD.Header}
	}))

	DictType.Dict.Set(InternString("clear"), NewBuiltinFuncVal("clear", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'clear' of 'dict' object needs an argument"))
			return NoneVal()
		}
		d := args[0].AsDict()
		d.Clear()
		return NoneVal()
	}))

	DictType.Dict.Set(InternString("pop"), NewBuiltinFuncVal("pop", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "pop expected at least 1 arguments, got 0"))
			return NoneVal()
		}
		if badType, bad := IsUnhashableValue(args[1]); bad {
			return raiseTypeError(ctx, "unhashable type: '"+badType+"'")
		}
		d := args[0].AsDict()
		if val, ok := d.Pop(args[1]); ok {
			return val
		}
		if len(args) > 2 {
			return args[2]
		}
		ctx.Raise(NewException(KeyErrorType, "KeyError: "+args[1].String()))
		return NoneVal()
	}))

	DictType.Dict.Set(InternString("popitem"), NewBuiltinFuncVal("popitem", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'popitem' of 'dict' object needs an argument"))
			return NoneVal()
		}
		d := args[0].AsDict()
		k, v, ok := d.PopItem()
		if !ok {
			ctx.Raise(NewException(KeyErrorType, "popitem(): dictionary is empty"))
			return NoneVal()
		}
		return NewTupleVal(k, v)
	}))

	DictType.Dict.Set(InternString("setdefault"), NewBuiltinFuncVal("setdefault", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "setdefault expected at least 1 arguments, got 0"))
			return NoneVal()
		}
		if badType, bad := IsUnhashableValue(args[1]); bad {
			return raiseTypeError(ctx, "unhashable type: '"+badType+"'")
		}
		defVal := NoneVal()
		if len(args) > 2 {
			defVal = args[2]
		}
		return args[0].AsDict().SetDefault(args[1], defVal)
	}))

	DictType.Dict.Set(InternString("update"), NewBuiltinFuncVal("update", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'update' of 'dict' object needs an argument"))
			return NoneVal()
		}
		d := args[0].AsDict()
		posCount := len(args) - len(kwnames)
		if posCount > 1 {
			other := args[1]
			if other.IsDict() {
				d.UpdateFromDict(other.AsDict())
			} else if other.IsMappingProxy() {
				mp := other.AsMappingProxy()
				if mp.Mapping.IsDict() {
					d.UpdateFromDict(mp.Mapping.AsDict())
				}
			} else if keysFn, _, ok := other.Type().LookupMRO(strKeys); ok {
				keysVal := ctx.Invoke1(keysFn, other)
				items := ExtractIterableItems(ctx, keysVal)
				if d.Len() == 0 && len(items) > 5 {
					d.Reserve(len(items))
				}
				for _, k := range items {
					var v Value
					if getItemFn, _, ok := other.Type().LookupMRO(DunderGetItem); ok {
						v = ctx.Invoke2(getItemFn, other, k)
					}
					d.Set(k, v)
				}
			} else {
				items := ExtractIterableItems(ctx, other)
				if d.Len() == 0 && len(items) > 5 {
					d.Reserve(len(items))
				}
				for _, item := range items {
					if item.IsTuple() && len(item.AsTuple().Items) >= 2 {
						d.Set(item.AsTuple().Items[0], item.AsTuple().Items[1])
					}
				}
			}
		}
		if len(kwnames) > 0 {
			kwStart := len(args) - len(kwnames)
			for i, kn := range kwnames {
				d.Set(kn, args[kwStart+i])
			}
		}
		return NoneVal()
	}))

	dictInitBuiltin := NewBuiltinFuncVal("dict.__init__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return NoneVal()
		}
		if updateFn, ok := DictType.Dict.Get(strUpdate); ok {
			return updateFn.AsBuiltinFunc().Fn(ctx, updateFn, args, kwnames)
		}
		return NoneVal()
	})
	DictType.Dict.Set(DunderInit, dictInitBuiltin)
	DictType.dunderInit = dictInitBuiltin

	DictType.Dict.Set(DunderContains, NewBuiltinFuncVal("__contains__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__contains__' of 'dict' object needs 2 arguments"))
			return NoneVal()
		}
		d := args[0].AsDict()
		_, ok := d.Get(args[1])
		return BoolVal(ok)
	}))

	DictType.Dict.Set(DunderLen, NewBuiltinFuncVal("__len__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__len__' of 'dict' object needs an argument"))
			return NoneVal()
		}
		return Int64Val(int64(args[0].AsDict().Len()))
	}))

	DictType.Dict.Set(DunderIter, NewBuiltinFuncVal("__iter__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__iter__' of 'dict' object needs an argument"))
			return NoneVal()
		}
		return NewIterVal(args[0])
	}))
	DictType.Dict.Set(InternString("__hash__"), NoneVal())
	DictType.Dict.Set(DunderEq, NewBuiltinFuncVal("dict.__eq__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsDict() || !args[1].IsDict() {
			return NotImplementedVal()
		}
		return BoolVal(equalsStructural(args[0], args[1]))
	}))
	DictType.Dict.Set(DunderNe, NewBuiltinFuncVal("dict.__ne__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsDict() || !args[1].IsDict() {
			return NotImplementedVal()
		}
		return BoolVal(!equalsStructural(args[0], args[1]))
	}))
	DictType.Dict.Set(strOr, NewBuiltinFuncVal("dict.__or__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsDict() {
			return NotImplementedVal()
		}
		return mergeMappingUnion(args[0], args[1], false)
	}))
	DictType.Dict.Set(DunderROr, NewBuiltinFuncVal("dict.__ror__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsDict() {
			return NotImplementedVal()
		}
		if isFrozenDict(args[1]) {
			return mergeMappingUnion(args[1], args[0], true)
		}
		return mergeMappingUnion(args[1], args[0], false)
	}))
	dictIOrBuiltin := NewBuiltinFuncVal("dict.__ior__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsDict() {
			return NotImplementedVal()
		}
		d := args[0].AsDict()
		other := args[1]
		switch {
		case other.IsDict():
			other.AsDict().ForEachActive(func(k, v Value) bool {
				d.Set(k, v)
				return true
			})
			return args[0]
		case other.IsMappingProxy() && other.AsMappingProxy().Mapping.IsDict():
			other.AsMappingProxy().Mapping.AsDict().ForEachActive(func(k, v Value) bool {
				d.Set(k, v)
				return true
			})
			return args[0]
		default:
			keysFn := GetAttrCtx(ctx, other, InternString("keys"))
			if ctx != nil && !ctx.HasException() {
				keys := ExtractIterableItems(ctx, ctx.Invoke0(keysFn))
				if ctx.HasException() {
					return NoneVal()
				}
				for _, k := range keys {
					v := GetItemCtx(ctx, other, k)
					if ctx.HasException() {
						return NoneVal()
					}
					d.Set(k, v)
				}
				return args[0]
			}
			if ctx != nil {
				ctx.ClearException()
			}
			items := ExtractIterableItems(ctx, other)
			if ctx != nil && ctx.HasException() {
				return NoneVal()
			}
			for _, it := range items {
				pair := ExtractIterableItems(ctx, it)
				if ctx != nil && ctx.HasException() {
					return NoneVal()
				}
				if len(pair) != 2 {
					if ctx != nil {
						ctx.Raise(NewException(ValueErrorType, "dictionary update sequence element has invalid length"))
					}
					return NoneVal()
				}
				d.Set(pair[0], pair[1])
			}
			return args[0]
		}
	})
	DictType.Dict.Set(DunderIOr, dictIOrBuiltin)
	DictType.dunderIOr = dictIOrBuiltin

	TupleType = MustNewType("tuple", []*PyType{ObjectType}, nil)
	emptyTuple.Header.Type = TupleType
	TupleType.Slots.NbAdd = tupleNbAdd
	TupleType.Slots.NbMul = tupleNbMul
	TupleType.Slots.SqLen = tupleSqLen
	TupleType.Slots.SqItem = tupleSqItem
	TupleType.Slots.MpSubscript = tupleMpSubscript
	buildTupleFromIterable := func(ctx *ExecContext, cls *PyType, arg Value) Value {
		if arg.IsTuple() {
			if cls == TupleType {
				if arg.Type() == TupleType {
					return arg
				}
				return NewTupleFromSlice(arg.AsTuple().Items)
			}
			src := arg.AsTuple().Items
			if len(src) <= tupleInlineSlots {
				return newSmallTupleVal(cls, src)
			}
			obj := &PyTuple{
				Header: ObjectHeader{
					Kind: KindTuple,
					Type: cls,
				},
				Items: src,
			}
			return Value{num: 0, ptr: &obj.Header}
		}
		if arg.IsList() {
			l := arg.AsList()
			if MultiThreadedFlag.Load() {
				l.mu.RLock()
				res := newTupleOfTypeFromSlice(cls, l.Items)
				l.mu.RUnlock()
				return res
			}
			return newTupleOfTypeFromSlice(cls, l.Items)
		}
		if arg.IsRange() {
			start := int64(arg.RangeStart())
			stop := int64(arg.RangeStop())
			n := max(int(stop-start), 0)
			return newRangeTupleOfType(cls, start, 1, n)
		}
		if arg.IsHeapRange() {
			r := arg.AsHeapRange()
			n, ok := rangeLen(r.Start, r.Stop, r.Step)
			if !ok || n < 0 {
				n = 0
			}
			return newRangeTupleOfType(cls, r.Start, r.Step, n)
		}
		if arg.IsGenerator() {
			gen := arg.AsGenerator()
			if DrainGeneratorHook != nil {
				if items, ok := DrainGeneratorHook(ctx, gen); ok {
					return newTupleOfTypeFromSlice(cls, items)
				}
				if ctx != nil && ctx.HasException() {
					return NoneVal()
				}
			}
			var buf [8]Value
			items := buf[:0]
			for {
				v, status := gen.Send(ctx, NoneVal())
				if status == IterExhausted || status == IterError {
					if ctx != nil && ctx.HasException() {
						return NoneVal()
					}
					break
				}
				items = append(items, v)
			}
			return newTupleOfTypeFromSlice(cls, items)
		}
		if arg.IsIter() {
			it := arg.AsIter()
			if it.Kind == IterKindInvalid {
				ctx.Raise(NewException(TypeErrorType, "'"+it.Obj.Type().Name+"' object is not iterable"))
				return NoneVal()
			}
			if it.Kind == IterKindRange {
				if n, ok := rangeLen(it.Cur, it.Stop, it.Step); ok {
					start := it.Cur
					step := it.Step
					it.Cur = it.Stop
					return newRangeTupleOfType(cls, start, step, n)
				}
			}
			var buf [8]Value
			items := buf[:0]
			if it.Kind == IterKindISlice && it.Stop >= 0 && it.NextIdx < it.Stop {
				est := (it.Stop - it.NextIdx + it.Step - 1) / it.Step
				if est > 8 && est <= 4096 {
					items = make([]Value, 0, int(est))
				}
			}
			for {
				v, ok := it.NextCtx(ctx)
				if !ok {
					break
				}
				items = append(items, v)
			}
			return newTupleOfTypeFromSlice(cls, items)
		}
		items := ExtractIterableItems(ctx, arg)
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		return newTupleOfTypeFromSlice(cls, items)
	}
	TupleType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) == 0 {
			return EmptyTupleVal()
		}
		return buildTupleFromIterable(ctx, TupleType, args[0])
	}
	tupleNewBuiltin := NewBuiltinFuncVal("tuple.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		cls := TupleType
		if len(args) > 0 {
			if !args[0].IsType() {
				ctx.Raise(NewException(TypeErrorType, "tuple.__new__(X): X is not a type object"))
				return NoneVal()
			}
			cls = args[0].AsType()
			if cls != TupleType && (cls.Flags&FlagIsTupleSub) == 0 && !IsSubclass(cls, TupleType) {
				ctx.Raise(NewException(TypeErrorType, "tuple.__new__("+cls.Name+"): "+cls.Name+" is not a subtype of tuple"))
				return NoneVal()
			}
		}
		if len(args) <= 1 {
			if cls == TupleType {
				return EmptyTupleVal()
			}
			obj := &PyTuple{
				Header: ObjectHeader{
					Kind: KindTuple,
					Type: cls,
				},
			}
			return Value{num: 0, ptr: &obj.Header}
		}
		return buildTupleFromIterable(ctx, cls, args[1])
	})
	TupleType.Dict.Set(DunderNew, tupleNewBuiltin)
	TupleType.dunderNew = tupleNewBuiltin
	TupleType.Dict.Set(DunderGetItem, NewBuiltinFuncVal("__getitem__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__getitem__' of 'tuple' object needs an argument"))
			return NoneVal()
		}
		return tupleMpSubscript(ctx, args[0], args[1])
	}))
	TupleType.Dict.Set(DunderLen, NewBuiltinFuncVal("__len__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__len__' of 'tuple' object needs an argument"))
			return NoneVal()
		}
		return Int64Val(int64(len(args[0].AsTuple().Items)))
	}))
	TupleType.Dict.Set(DunderIter, NewBuiltinFuncVal("__iter__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__iter__' of 'tuple' object needs an argument"))
			return NoneVal()
		}
		return NewIterVal(args[0])
	}))
	TupleType.Dict.Set(DunderContains, NewBuiltinFuncVal("__contains__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return BoolVal(false)
		}
		return BoolVal(tupleContainsCtx(ctx, args[0].AsTuple().Items, args[1]))
	}))
	TupleType.Dict.Set(DunderEq, NewBuiltinFuncVal("tuple.__eq__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsTuple() || !args[1].IsTuple() {
			return NotImplementedVal()
		}
		return compareSliceRich(ctx, args[0].AsTuple().Items, args[1].AsTuple().Items, CmpEQ)
	}))
	TupleType.Dict.Set(DunderNe, NewBuiltinFuncVal("tuple.__ne__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsTuple() || !args[1].IsTuple() {
			return NotImplementedVal()
		}
		return compareSliceRich(ctx, args[0].AsTuple().Items, args[1].AsTuple().Items, CmpNEQ)
	}))
	TupleType.Dict.Set(InternString("__hash__"), NewBuiltinFuncVal("tuple.__hash__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsTuple() {
			return Int64Val(0)
		}
		items := args[0].AsTuple().Items
		var acc uint64 = 0x345678
		for _, it := range items {
			acc = (acc ^ uint64(HashValue(it))) * 1000003
		}
		acc ^= uint64(len(items))
		return Int64Val(int64(mix64To32(acc)))
	}))
	TupleType.Dict.Set(InternString("index"), NewBuiltinFuncVal("index", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "index expected at least 1 argument, got 0"))
			return NoneVal()
		}
		items := args[0].AsTuple().Items
		target := args[1]
		start := 0
		stop := len(items)
		if len(args) > 2 && args[2].IsInt64() {
			start = int(args[2].AsInt64())
			if start < 0 {
				start += len(items)
				if start < 0 {
					start = 0
				}
			}
		}
		if len(args) > 3 && args[3].IsInt64() {
			stop = int(args[3].AsInt64())
			if stop < 0 {
				stop += len(items)
			}
			if stop > len(items) {
				stop = len(items)
			}
		}
		for i := start; i < stop && i < len(items); i++ {
			if Equals(items[i], target) {
				return Int64Val(int64(i))
			}
		}
		ctx.Raise(NewException(ValueErrorType, "tuple.index(x): x not in tuple"))
		return NoneVal()
	}))
	TupleType.Dict.Set(InternString("count"), NewBuiltinFuncVal("count", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "count() takes exactly one argument"))
			return NoneVal()
		}
		var n int64
		for _, it := range args[0].AsTuple().Items {
			if Equals(it, args[1]) {
				n++
			}
		}
		return Int64Val(n)
	}))
	tupleAddBuiltin := NewBuiltinFuncVal("tuple.__add__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "tuple.__add__ takes 2 arguments"))
			return NoneVal()
		}
		return tupleNbAdd(ctx, args[0], args[1])
	})
	TupleType.Dict.Set(DunderAdd, tupleAddBuiltin)
	TupleType.dunderAdd = tupleAddBuiltin
	tupleMulBuiltin := NewBuiltinFuncVal("tuple.__mul__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "tuple.__mul__ takes 2 arguments"))
			return NoneVal()
		}
		return tupleNbMul(ctx, args[0], args[1])
	})
	TupleType.Dict.Set(DunderMul, tupleMulBuiltin)
	TupleType.dunderMul = tupleMulBuiltin
	TupleType.Dict.Set(DunderRMul, tupleMulBuiltin)
	TupleType.dunderRMul = tupleMulBuiltin
	TupleType.syncDunderSlots()

	CodeType = MustNewType("code", []*PyType{ObjectType}, nil)
	CodeType.Slots.TpCall = functionTpCall
	CodeType.Slots.TpGetAttr = codeTpGetAttr

	FrameType = MustNewType("frame", []*PyType{ObjectType}, nil)
	FrameType.Slots.TpGetAttr = frameTpGetAttr
	FrameType.Dict.Set(InternString("clear"), NewBuiltinFuncVal("frame.clear", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsFrame() {
			ctx.Raise(NewException(TypeErrorType, "frame.clear() requires a frame"))
			return NoneVal()
		}
		f := args[0].AsFrame()
		if f.SavedLocals != nil {
			f.SavedLocals = NewDictVal(4).AsDict()
		}
		if f.ExtraLocals != nil {
			f.ExtraLocals = NewDictVal(4).AsDict()
		}
		return NoneVal()
	}))

	TracebackType = MustNewType("traceback", []*PyType{ObjectType}, nil)
	TracebackType.Slots.TpGetAttr = tracebackTpGetAttr
	TracebackType.Slots.TpSetAttr = tracebackTpSetAttr

	LocalsProxyType = MustNewType("FrameLocalsProxy", []*PyType{ObjectType}, nil)
	LocalsProxyType.Slots.MpSubscript = localsProxyMpSubscript
	LocalsProxyType.Slots.MpAssSubscript = localsProxyMpAssSubscript
	LocalsProxyType.Slots.SqLen = func(ctx *ExecContext, o Value) int64 {
		return int64(len(localsProxyCollectPairs(o.AsLocalsProxy())))
	}
	LocalsProxyType.Slots.TpIter = func(ctx *ExecContext, o Value) Value {
		entries := localsProxyCollectPairs(o.AsLocalsProxy())
		keys := make([]Value, len(entries))
		for i, e := range entries {
			keys[i] = e.Key
		}
		return NewIterVal(NewListVal(keys...))
	}
	LocalsProxyType.Dict.Set(DunderContains, NewBuiltinFuncVal("__contains__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__contains__' of 'FrameLocalsProxy' object needs 2 arguments"))
			return NoneVal()
		}
		return BoolVal(localsProxyContains(ctx, args[0], args[1]))
	}))
	LocalsProxyType.Dict.Set(InternString("__str__"), NewBuiltinFuncVal("__str__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__str__' of 'FrameLocalsProxy' object needs an argument"))
			return NoneVal()
		}
		return NewStringVal(localsProxyRepr(args[0]))
	}))
	LocalsProxyType.Dict.Set(InternString("__repr__"), NewBuiltinFuncVal("__repr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__repr__' of 'FrameLocalsProxy' object needs an argument"))
			return NoneVal()
		}
		return NewStringVal(localsProxyRepr(args[0]))
	}))
	LocalsProxyType.Dict.Set(InternString("keys"), NewBuiltinFuncVal("keys", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "keys() takes at least 1 argument"))
			return NoneVal()
		}
		entries := localsProxyCollectPairs(args[0].AsLocalsProxy())
		keys := make([]Value, len(entries))
		for i, e := range entries {
			keys[i] = e.Key
		}
		return NewListVal(keys...)
	}))
	LocalsProxyType.Dict.Set(InternString("values"), NewBuiltinFuncVal("values", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "values() takes at least 1 argument"))
			return NoneVal()
		}
		entries := localsProxyCollectPairs(args[0].AsLocalsProxy())
		vals := make([]Value, len(entries))
		for i, e := range entries {
			vals[i] = e.Value
		}
		return NewListVal(vals...)
	}))
	LocalsProxyType.Dict.Set(InternString("items"), NewBuiltinFuncVal("items", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "items() takes at least 1 argument"))
			return NoneVal()
		}
		entries := localsProxyCollectPairs(args[0].AsLocalsProxy())
		items := make([]Value, len(entries))
		for i, e := range entries {
			items[i] = NewTupleVal(e.Key, e.Value)
		}
		return NewListVal(items...)
	}))

	TypeType.Dict.Set(DunderCall, NewBuiltinFuncVal("type.__call__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__call__' of 'type' object needs an argument"))
			return NoneVal()
		}
		cls := args[0]
		return typeTpCall(ctx, cls, args[1:], kwnames)
	}))
	LocalsProxyType.Dict.Set(InternString("get"), NewBuiltinFuncVal("get", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "get() takes at least 1 argument"))
			return NoneVal()
		}
		defVal := NoneVal()
		if len(args) >= 3 {
			defVal = args[2]
		}
		key := args[1]
		if localsProxyContains(ctx, args[0], key) {
			return localsProxyMpSubscript(ctx, args[0], key)
		}
		return defVal
	}))

	WeakRefType = MustNewType("ReferenceType", []*PyType{ObjectType}, nil)
	WeakRefType.Slots.TpCall = weakRefTpCall
	WeakRefType.Slots.TpGetAttr = weakRefTpGetAttr
	WeakRefType.Dict.Set(DunderCall, NewBuiltinFuncVal("ReferenceType.__call__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__call__' of 'ReferenceType' object needs an argument"))
			return NoneVal()
		}
		return weakRefTpCall(ctx, args[0], args[1:], kwnames)
	}))
	WeakRefType.Dict.Set(DunderEq, NewBuiltinFuncVal("__eq__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return BoolVal(false)
		}
		return BoolVal(weakRefEqual(args[0], args[1]))
	}))
	WeakRefType.Dict.Set(InternString("__hash__"), NewBuiltinFuncVal("__hash__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__hash__' of 'ReferenceType' object needs an argument"))
			return NoneVal()
		}
		h64, exc, ok := weakRefPythonHash(ctx, args[0])
		if !ok {
			ctx.Raise(exc)
			return NoneVal()
		}
		return Int64Val(h64)
	}))
	WeakRefType.SyncDunderSlots()

	WeakProxyType = MustNewType("ProxyType", []*PyType{ObjectType}, nil)
	WeakProxyType.Slots.TpGetAttr = weakProxyTpGetAttr
	WeakProxyType.Slots.TpSetAttr = weakProxyTpSetAttr
	WeakProxyType.Slots.NbAdd = weakProxyNbAdd
	WeakProxyType.Slots.NbSub = weakProxyNbSub
	WeakProxyType.Slots.NbMul = weakProxyNbMul
	WeakProxyType.Slots.NbAbs = weakProxyNbAbs
	WeakProxyType.Slots.SqItem = weakProxySqItem
	WeakProxyType.Slots.MpSubscript = weakProxyMpSubscript
	WeakProxyType.Slots.SqAssItem = weakProxySqAssItem
	WeakProxyType.Slots.MpAssSubscript = weakProxyMpAssSubscript
	WeakProxyType.Slots.SqLen = weakProxySqLen
	WeakProxyType.Slots.MpLen = weakProxyMpLen
	WeakProxyType.Slots.TpIter = weakProxyTpIter
	WeakProxyType.Slots.TpIterNext = weakProxyTpIterNext
	WeakProxyType.Slots.SqContains = weakProxySqContains
	WeakProxyType.Slots.SqConcat = weakProxySqConcat
	WeakProxyType.Slots.SqRepeat = weakProxySqRepeat
	WeakProxyType.Slots.TpStr = weakProxyTpStr
	WeakProxyType.Slots.TpRepr = weakProxyTpRepr
	WeakProxyType.Slots.NbBool = weakProxyNbBool
	WeakProxyType.Slots.TpRichCompare = weakProxyTpRichCompare
	weakProxyInitDict(WeakProxyType)
	WeakProxyType.SyncDunderSlots()
	WeakProxyType.Slots.NbAdd = weakProxyNbAdd
	WeakProxyType.Slots.NbSub = weakProxyNbSub
	WeakProxyType.Slots.NbMul = weakProxyNbMul
	WeakProxyType.Slots.NbAbs = weakProxyNbAbs
	WeakProxyType.Slots.SqItem = weakProxySqItem
	WeakProxyType.Slots.MpSubscript = weakProxyMpSubscript
	WeakProxyType.Slots.SqAssItem = weakProxySqAssItem
	WeakProxyType.Slots.MpAssSubscript = weakProxyMpAssSubscript
	WeakProxyType.Slots.SqLen = weakProxySqLen
	WeakProxyType.Slots.MpLen = weakProxyMpLen
	WeakProxyType.Slots.TpIter = weakProxyTpIter
	WeakProxyType.Slots.TpIterNext = weakProxyTpIterNext
	WeakProxyType.Slots.SqContains = weakProxySqContains
	WeakProxyType.Slots.SqConcat = weakProxySqConcat
	WeakProxyType.Slots.SqRepeat = weakProxySqRepeat
	WeakProxyType.Slots.TpStr = weakProxyTpStr
	WeakProxyType.Slots.TpRepr = weakProxyTpRepr
	WeakProxyType.Slots.NbBool = weakProxyNbBool
	WeakProxyType.Slots.TpRichCompare = weakProxyTpRichCompare

	CallableWeakProxyType = MustNewType("CallableProxyType", []*PyType{WeakProxyType}, nil)
	CallableWeakProxyType.Slots.TpGetAttr = weakProxyTpGetAttr
	CallableWeakProxyType.Slots.TpSetAttr = weakProxyTpSetAttr
	CallableWeakProxyType.Slots.TpCall = weakProxyTpCall
	CallableWeakProxyType.Dict.Set(DunderCall, NewBuiltinFuncVal("CallableProxyType.__call__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__call__' of 'CallableProxyType' object needs an argument"))
			return NoneVal()
		}
		return weakProxyTpCall(ctx, args[0], args[1:], kwnames)
	}))
	CallableWeakProxyType.SyncDunderSlots()

	FunctionType = MustNewType("function", []*PyType{ObjectType}, nil)
	FunctionType.Slots.TpDescrGet = functionDescrGet
	FunctionType.Slots.TpCall = functionTpCall
	FunctionType.Slots.TpGetAttr = functionTpGetAttr
	FunctionType.Slots.TpSetAttr = functionTpSetAttr

	funcGetBuiltin := NewBuiltinFuncVal("function.__get__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__get__' of 'function' object needs an argument"))
			return NoneVal()
		}
		fn := args[0]
		obj := NoneVal()
		if len(args) > 1 {
			obj = args[1]
		}
		var owner *PyType
		if len(args) > 2 && args[2].IsType() {
			owner = args[2].AsType()
		}
		return functionDescrGet(ctx, fn, obj, owner)
	})
	FunctionType.Dict.Set(DunderGet, funcGetBuiltin)
	FunctionType.dunderGet = funcGetBuiltin

	BuiltinFuncType = MustNewType("builtin_function_or_method", []*PyType{ObjectType}, nil)
	BuiltinFuncType.Slots.TpDescrGet = builtinFuncDescrGet
	BuiltinFuncType.Slots.TpCall = builtinFuncTpCall

	builtinFuncGetBuiltin := NewBuiltinFuncVal("builtin_function_or_method.__get__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__get__' of 'builtin_function_or_method' object needs an argument"))
			return NoneVal()
		}
		fn := args[0]
		obj := NoneVal()
		if len(args) > 1 {
			obj = args[1]
		}
		var owner *PyType
		if len(args) > 2 && args[2].IsType() {
			owner = args[2].AsType()
		}
		return builtinFuncDescrGet(ctx, fn, obj, owner)
	})
	BuiltinFuncType.Dict.Set(DunderGet, builtinFuncGetBuiltin)
	BuiltinFuncType.dunderGet = builtinFuncGetBuiltin
	BuiltinFuncType.Slots.TpGetAttr = func(ctx *ExecContext, obj, name Value) Value {
		bf := obj.AsBuiltinFunc()
		if name.StringEquals("__get__") && bf.NoBind {
			ctx.Raise(NewException(AttributeErrorType, "'builtin_function_or_method' object has no attribute '__get__'"))
			return NoneVal()
		}
		if name.StringEquals("__doc__") {
			return NoneVal()
		}
		if name.ptr != &tagInlineStr {
			switch name.AsString() {
			case "__name__":
				return InternString(bf.Name)
			case "__qualname__":
				return InternString(bf.Name)
			case "__module__":
				if bf.Module.ptr != nil {
					return bf.Module
				}
				return strBuiltins
			}
		}
		return ObjectType.Slots.TpGetAttr(ctx, obj, name)
	}

	BoundMethodType = MustNewType("method", []*PyType{ObjectType}, nil)
	BoundMethodType.Slots.TpCall = boundMethodTpCall
	BoundMethodType.Slots.TpGetAttr = boundMethodTpGetAttr

	funcCall := NewBuiltinFuncVal("function.__call__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__call__' requires at least 1 argument"))
			return NoneVal()
		}
		target := args[0]
		return ctx.Call(target, args[1:], kwnames)
	})
	FunctionType.Dict.Set(InternString("__call__"), funcCall)
	BuiltinFuncType.Dict.Set(InternString("__call__"), funcCall)
	BuiltinFuncType.Dict.Set(strReduce, NewBuiltinFuncVal("builtin_function_or_method.__reduce__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || args[0].Kind() != KindBuiltinFunc {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__reduce__' of 'builtin_function_or_method' object needs an argument"))
			return NoneVal()
		}
		return InternString(args[0].AsBuiltinFunc().Name)
	}))
	BoundMethodType.Dict.Set(InternString("__call__"), funcCall)

	PropertyType = MustNewType("property", []*PyType{ObjectType}, nil)
	PropertyType.Slots.TpDescrGet = propertyDescrGet
	PropertyType.Slots.TpDescrSet = propertyDescrSet
	propertyInitFields := func(ctx *ExecContext, p *PyProperty, args []Value, kwnames []Value) {
		posCount := len(args) - len(kwnames)
		fget, fset, fdel, doc := NoneVal(), NoneVal(), NoneVal(), NoneVal()
		hasDoc := false
		if posCount > 0 {
			fget = args[0]
		}
		if posCount > 1 {
			fset = args[1]
		}
		if posCount > 2 {
			fdel = args[2]
		}
		if posCount > 3 {
			doc = args[3]
			hasDoc = true
		}
		for i, kn := range kwnames {
			v := args[posCount+i]
			switch kn.AsString() {
			case "fget":
				fget = v
			case "fset":
				fset = v
			case "fdel":
				fdel = v
			case "doc":
				doc = v
				hasDoc = true
			}
		}
		if (!hasDoc || doc.IsNone()) && fget.ptr != nil && !fget.IsNone() && ctx != nil {
			if d, ok := LookupAttrOptional(ctx, fget, InternString("__doc__")); ok && !d.IsNone() {
				doc = d
			} else if ctx.HasException() {
				ctx.ClearException()
			}
		}
		p.FGet = fget
		p.FSet = fset
		p.FDel = fdel
		p.Doc = doc
	}
	PropertyType.Slots.TpGetAttr = func(ctx *ExecContext, obj, name Value) Value {
		if !obj.IsProperty() {
			return ObjectGetAttr(ctx, obj, name)
		}
		p := obj.AsProperty()
		interned := InternValue(name)
		switch {
		case interned.StringEquals("fget"):
			if p.FGet.ptr != nil || p.FGet.num != 0 {
				return p.FGet
			}
			return NoneVal()
		case interned.StringEquals("fset"):
			if p.FSet.ptr != nil || p.FSet.num != 0 {
				return p.FSet
			}
			return NoneVal()
		case interned.StringEquals("fdel"):
			if p.FDel.ptr != nil || p.FDel.num != 0 {
				return p.FDel
			}
			return NoneVal()
		case interned.StringEquals("__doc__"):
			if p.Doc.ptr != nil || p.Doc.num != 0 {
				return p.Doc
			}
			return NoneVal()
		case interned.StringEquals("__dict__"):
			if obj.Type() != PropertyType {
				if p.Attrs == nil {
					p.Attrs = NewDictVal(4).AsDict()
				}
				return DictVal(p.Attrs)
			}
		}
		// For property subclasses, check instance Attrs before non-data descriptors
		// (data descriptors on the class still take precedence per Python's model).
		if p.Attrs != nil {
			tp := obj.Type()
			if descr, _, ok := tp.LookupMRO(interned); ok {
				descrType := descr.Type()
				if descr.IsDataDescriptor() || (descrType.Slots.TpDescrGet != nil && descrType.Slots.TpDescrSet != nil) {
					if descrType.Slots.TpDescrGet != nil {
						return descrType.Slots.TpDescrGet(ctx, descr, obj, tp)
					}
				}
			}
			if v, ok := p.Attrs.Get(interned); ok {
				return v
			}
		}
		return ObjectGetAttr(ctx, obj, interned)
	}
	PropertyType.Slots.TpSetAttr = func(ctx *ExecContext, obj, name, value Value) Value {
		if !obj.IsProperty() {
			SetAttrCtx(ctx, obj, name, value)
			return NoneVal()
		}
		p := obj.AsProperty()
		interned := InternValue(name)
		switch {
		case interned.StringEquals("fget"), interned.StringEquals("fset"), interned.StringEquals("fdel"):
			ctx.Raise(NewException(AttributeErrorType, fmt.Sprintf("property '%s' of '%s' object has no setter", interned.AsString(), obj.Type().Name)))
			return NoneVal()
		case interned.StringEquals("__doc__"):
			if value.IsUnbound() {
				p.Doc = NoneVal()
			} else {
				p.Doc = value
			}
			return NoneVal()
		}
		// Respect data descriptors on property subclasses.
		tp := obj.Type()
		if descr, _, ok := tp.LookupMRO(interned); ok {
			descrType := descr.Type()
			if descrType.Slots.TpDescrSet != nil {
				descrType.Slots.TpDescrSet(ctx, descr, obj, value)
				return NoneVal()
			}
		}
		if tp == PropertyType {
			ctx.Raise(NewException(AttributeErrorType, fmt.Sprintf("'property' object has no attribute '%s'", interned.AsString())))
			return NoneVal()
		}
		if p.Attrs == nil {
			if value.IsUnbound() {
				ctx.Raise(NewException(AttributeErrorType, fmt.Sprintf("'%s' object has no attribute '%s'", tp.Name, interned.AsString())))
				return NoneVal()
			}
			p.Attrs = NewDictVal(4).AsDict()
		}
		if value.IsUnbound() {
			if !p.Attrs.Delete(interned) {
				ctx.Raise(NewException(AttributeErrorType, fmt.Sprintf("'%s' object has no attribute '%s'", tp.Name, interned.AsString())))
			}
			return NoneVal()
		}
		p.Attrs.Set(interned, value)
		return NoneVal()
	}
	PropertyType.Dict.Set(InternString("__new__"), NewBuiltinFuncVal("property.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		cls := PropertyType
		if len(args) > 0 && args[0].IsType() {
			cls = args[0].AsType()
		}
		obj := &PyProperty{
			Header: ObjectHeader{
				Kind:  KindProperty,
				Flags: FlagDataDescriptor,
				Type:  cls,
			},
			FGet: NoneVal(),
			FSet: NoneVal(),
			FDel: NoneVal(),
			Doc:  NoneVal(),
		}
		return ObjectVal(&obj.Header)
	}))
	PropertyType.Dict.Set(InternString("__init__"), NewBuiltinFuncVal("property.__init__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsProperty() {
			return NoneVal()
		}
		propertyInitFields(ctx, args[0].AsProperty(), args[1:], kwnames)
		return NoneVal()
	}))
	PropertyType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		p := NewPropertyVal(NoneVal(), NoneVal(), NoneVal())
		propertyInitFields(ctx, p.AsProperty(), args, kwnames)
		return p
	}
	propertyCopyWith := func(ctx *ExecContext, selfVal, fget, fset, fdel, doc Value) Value {
		if selfVal.Type() != PropertyType {
			return ctx.Call(TypeVal(selfVal.Type()), []Value{fget, fset, fdel, doc}, nil)
		}
		p := NewPropertyVal(fget, fset, fdel)
		p.AsProperty().Doc = doc
		return p
	}
	PropertyType.Dict.Set(InternString("getter"), NewBuiltinFuncVal("getter", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "getter() takes exactly one argument"))
			return NoneVal()
		}
		self := args[0].AsProperty()
		return propertyCopyWith(ctx, args[0], args[1], self.FSet, self.FDel, self.Doc)
	}))
	PropertyType.Dict.Set(InternString("setter"), NewBuiltinFuncVal("setter", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "setter() takes exactly one argument"))
			return NoneVal()
		}
		self := args[0].AsProperty()
		return propertyCopyWith(ctx, args[0], self.FGet, args[1], self.FDel, self.Doc)
	}))
	PropertyType.Dict.Set(InternString("deleter"), NewBuiltinFuncVal("deleter", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "deleter() takes exactly one argument"))
			return NoneVal()
		}
		self := args[0].AsProperty()
		return propertyCopyWith(ctx, args[0], self.FGet, self.FSet, args[1], self.Doc)
	}))
	PropertyType.Dict.Set(DunderGet, NewBuiltinFuncVal("property.__get__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__get__' of 'property' object needs an argument"))
			return NoneVal()
		}
		prop := args[0]
		obj := args[1]
		var owner *PyType
		if len(args) > 2 && args[2].IsType() {
			owner = args[2].AsType()
		}
		return propertyDescrGet(ctx, prop, obj, owner)
	}))
	PropertyType.Dict.Set(DunderSet, NewBuiltinFuncVal("property.__set__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 3 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__set__' of 'property' object needs 2 arguments"))
			return NoneVal()
		}
		propertyDescrSet(ctx, args[0], args[1], args[2])
		return NoneVal()
	}))
	PropertyType.Dict.Set(InternString("__delete__"), NewBuiltinFuncVal("property.__delete__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__delete__' of 'property' object needs an argument"))
			return NoneVal()
		}
		propertyDescrSet(ctx, args[0], args[1], UnboundVal())
		return NoneVal()
	}))

	// C-extension member/getset descriptors share the property payload and
	// descriptor protocol but are distinct types, matching CPython's
	// isinstance(member_descriptor_obj, property) == False invariant.
	MemberDescriptorType = MustNewType("member_descriptor", []*PyType{ObjectType}, nil)
	GetSetDescriptorType = MustNewType("getset_descriptor", []*PyType{ObjectType}, nil)
	for _, dt := range []*PyType{MemberDescriptorType, GetSetDescriptorType} {
		dt.Slots.TpDescrGet = propertyDescrGet
		dt.Slots.TpDescrSet = propertyDescrSet
		dt.Slots.TpGetAttr = PropertyType.Slots.TpGetAttr
		dt.Slots.TpSetAttr = PropertyType.Slots.TpSetAttr
		for _, name := range []string{"__get__", "__set__", "__delete__"} {
			if fn, ok := PropertyType.Dict.Get(InternString(name)); ok {
				dt.Dict.Set(InternString(name), fn)
			}
		}
	}

	typeAnnotationsGetter := NewBuiltinFuncVal("type.__annotations__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__annotations__' of 'type' object needs an argument"))
			return NoneVal()
		}
		if !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__annotations__' requires a 'type' object"))
			return NoneVal()
		}
		return TypeAnnotations(ctx, args[0].AsType())
	})
	typeAnnotationsSetter := NewBuiltinFuncVal("type.__annotations__.setter", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__annotations__' setter needs 2 arguments"))
			return NoneVal()
		}
		if !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__annotations__' requires a 'type' object"))
			return NoneVal()
		}
		TypeSetAnnotations(args[0].AsType(), args[1])
		return NoneVal()
	})
	typeAnnotationsDeleter := NewBuiltinFuncVal("type.__annotations__.deleter", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__annotations__' deleter needs an argument"))
			return NoneVal()
		}
		if !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__annotations__' requires a 'type' object"))
			return NoneVal()
		}
		TypeDelAnnotations(args[0].AsType())
		return NoneVal()
	})
	typeAnnotationsProp := NewPropertyVal(typeAnnotationsGetter, typeAnnotationsSetter, typeAnnotationsDeleter)
	TypeType.Dict.Set(InternString("__annotations__"), typeAnnotationsProp)

	typeAnnotateGetter := NewBuiltinFuncVal("type.__annotate__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__annotate__' requires a 'type' object"))
			return NoneVal()
		}
		return TypeAnnotateCtx(ctx, args[0].AsType())
	})
	typeAnnotateSetter := NewBuiltinFuncVal("type.__annotate__.setter", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__annotate__' requires a 'type' object"))
			return NoneVal()
		}
		TypeSetAnnotateCtx(ctx, args[0].AsType(), args[1])
		return NoneVal()
	})
	typeAnnotateDeleter := NewBuiltinFuncVal("type.__annotate__.deleter", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		ctx.Raise(NewException(TypeErrorType, "cannot delete __annotate__ attribute"))
		return NoneVal()
	})
	TypeType.Dict.Set(InternString("__annotate__"), NewPropertyVal(typeAnnotateGetter, typeAnnotateSetter, typeAnnotateDeleter))

	codeAttrs := []string{
		"co_argcount", "co_posonlyargcount", "co_kwonlyargcount", "co_nlocals",
		"co_stacksize", "co_flags", "co_code", "co_consts", "co_names",
		"co_varnames", "co_filename", "co_name", "co_qualname", "co_firstlineno",
		"co_linetable", "co_lnotab", "co_freevars", "co_cellvars", "co_lines", "co_positions",
	}
	for _, attr := range codeAttrs {
		attrName := attr
		fget := NewBuiltinFuncVal(attrName, func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 1 {
				ctx.Raise(NewException(TypeErrorType, "descriptor '"+attrName+"' of 'code' object needs an argument"))
				return NoneVal()
			}
			return codeTpGetAttr(ctx, args[0], InternString(attrName))
		})
		CodeType.Dict.Set(InternString(attrName), NewPropertyVal(fget, Value{}, Value{}))
	}

	MappingProxyType = MustNewType("mappingproxy", []*PyType{ObjectType}, nil)
	MappingProxyType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) == 0 {
			ctx.Raise(NewException(TypeErrorType, "mappingproxy() takes at least 1 argument"))
			return NoneVal()
		}
		return NewMappingProxyVal(args[0])
	}
	MappingProxyType.Slots.MpSubscript = func(ctx *ExecContext, o, key Value) Value {
		mp := o.AsMappingProxy()
		return GetItemCtx(ctx, mp.Mapping, key)
	}
	MappingProxyType.Slots.SqLen = func(ctx *ExecContext, o Value) int64 {
		mp := o.AsMappingProxy()
		if mp.Mapping.IsDict() {
			return int64(mp.Mapping.AsDict().Len())
		}
		return 0
	}
	MappingProxyType.Slots.TpIter = func(ctx *ExecContext, o Value) Value {
		mp := o.AsMappingProxy()
		return NewIterVal(mp.Mapping)
	}
	MappingProxyType.Dict.Set(InternString("get"), NewBuiltinFuncVal("get", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "get() takes at least 1 argument"))
			return NoneVal()
		}
		mp := args[0].AsMappingProxy()
		defVal := NoneVal()
		if len(args) > 2 {
			defVal = args[2]
		}
		if mp.Mapping.IsDict() {
			if v, ok := mp.Mapping.AsDict().Get(args[1]); ok {
				return v
			}
		}
		return defVal
	}))
	MappingProxyType.Dict.Set(InternString("keys"), NewBuiltinFuncVal("keys", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		mp := args[0].AsMappingProxy()
		if mp.Mapping.IsDict() {
			return NewDictKeysVal(mp.Mapping.AsDict())
		}
		return NewListVal()
	}))
	MappingProxyType.Dict.Set(InternString("values"), NewBuiltinFuncVal("values", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		mp := args[0].AsMappingProxy()
		if mp.Mapping.IsDict() {
			return NewDictValuesVal(mp.Mapping.AsDict())
		}
		return NewListVal()
	}))
	MappingProxyType.Dict.Set(InternString("items"), NewBuiltinFuncVal("items", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		mp := args[0].AsMappingProxy()
		if mp.Mapping.IsDict() {
			return NewDictItemsVal(mp.Mapping.AsDict())
		}
		return NewListVal()
	}))
	MappingProxyType.Dict.Set(InternString("copy"), NewBuiltinFuncVal("copy", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		mp := args[0].AsMappingProxy()
		if mp.Mapping.IsDict() {
			d := mp.Mapping.AsDict()
			newD := NewDictVal(d.Len()).AsDict()
			for _, it := range d.Items() {
				newD.Set(it.Key, it.Value)
			}
			return DictVal(newD)
		}
		return mp.Mapping
	}))
	MappingProxyType.Dict.Set(DunderContains, NewBuiltinFuncVal("__contains__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return BoolVal(false)
		}
		mp := args[0].AsMappingProxy()
		if mp.Mapping.IsDict() {
			_, ok := mp.Mapping.AsDict().Get(args[1])
			return BoolVal(ok)
		}
		return BoolVal(false)
	}))
	MappingProxyType.Dict.Set(InternString("__hash__"), NoneVal())
	MappingProxyType.dunderHash = NoneVal()

	FrozenDictType = MustNewType("frozendict", []*PyType{ObjectType}, nil)
	FrozenDictType.Slots.MpSubscript = MappingProxyType.Slots.MpSubscript
	FrozenDictType.Slots.SqLen = MappingProxyType.Slots.SqLen
	FrozenDictType.Slots.TpIter = MappingProxyType.Slots.TpIter
	buildFrozenDict := func(ctx *ExecContext, cls *PyType, args []Value, kwnames []Value) Value {
		targetDict := NewDictVal(8).AsDict()
		posArgs := args
		if len(kwnames) > 0 {
			posArgs = args[:len(args)-len(kwnames)]
		}
		if len(posArgs) > 0 {
			arg := posArgs[0]
			switch {
			case arg.IsDict():
				d := arg.AsDict()
				for _, it := range d.Items() {
					targetDict.Set(it.Key, it.Value)
				}
			case arg.IsMappingProxy():
				mp := arg.AsMappingProxy()
				if mp.Mapping.IsDict() {
					for _, it := range mp.Mapping.AsDict().Items() {
						targetDict.Set(it.Key, it.Value)
					}
				}
			default:
				items := ExtractIterableItems(ctx, arg)
				for _, it := range items {
					if it.IsTuple() && len(it.AsTuple().Items) >= 2 {
						targetDict.Set(it.AsTuple().Items[0], it.AsTuple().Items[1])
					} else if it.IsList() && len(it.AsList().Items) >= 2 {
						targetDict.Set(it.AsList().Items[0], it.AsList().Items[1])
					}
				}
			}
		}
		if len(kwnames) > 0 {
			kwStart := len(args) - len(kwnames)
			for i, name := range kwnames {
				targetDict.Set(name, args[kwStart+i])
			}
		}
		if cls == nil {
			cls = FrozenDictType
		}
		mp := &PyMappingProxy{
			Header: ObjectHeader{
				Kind: KindMappingProxy,
				Type: cls,
			},
			Mapping: DictVal(targetDict),
		}
		return Value{ptr: &mp.Header}
	}
	frozenDictNewBuiltin := NewBuiltinFuncVal("frozendict.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		cls := FrozenDictType
		var rest []Value
		if len(args) > 0 {
			if args[0].IsType() {
				cls = args[0].AsType()
			}
			rest = args[1:]
		}
		return buildFrozenDict(ctx, cls, rest, kwnames)
	})
	FrozenDictType.Dict.Set(DunderNew, frozenDictNewBuiltin)
	FrozenDictType.dunderNew = frozenDictNewBuiltin
	FrozenDictType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		return buildFrozenDict(ctx, FrozenDictType, args, kwnames)
	}
	for _, it := range MappingProxyType.Dict.Items() {
		FrozenDictType.Dict.Set(it.Key, it.Value)
	}
	frozenDictHashBuiltin = NewBuiltinFuncVal("frozendict.__hash__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !isFrozenDict(args[0]) {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__hash__' of 'frozendict' object needs an argument"))
			return NoneVal()
		}
		h, exc, ok := hashFrozenDict(ctx, args[0].AsMappingProxy())
		if !ok {
			if ctx != nil && exc.HeaderPtr() != nil {
				ctx.Raise(exc)
			}
			return NoneVal()
		}
		return Int64Val(int64(h))
	})
	FrozenDictType.Dict.Set(InternString("__hash__"), frozenDictHashBuiltin)
	FrozenDictType.dunderHash = frozenDictHashBuiltin
	FrozenDictType.Dict.Set(strOr, NewBuiltinFuncVal("frozendict.__or__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !isFrozenDict(args[0]) {
			return NotImplementedVal()
		}
		return mergeMappingUnion(args[0], args[1], true)
	}))
	FrozenDictType.Dict.Set(DunderROr, NewBuiltinFuncVal("frozendict.__ror__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !isFrozenDict(args[0]) {
			return NotImplementedVal()
		}
		if args[1].IsDict() {
			return mergeMappingUnion(args[1], args[0], false)
		}
		return mergeMappingUnion(args[1], args[0], true)
	}))
	FrozenDictType.Dict.Set(InternString("copy"), NewBuiltinFuncVal("copy", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'copy' of 'frozendict' object needs an argument"))
			return NoneVal()
		}
		mp := args[0].AsMappingProxy()
		if mp.Mapping.IsDict() {
			d := mp.Mapping.AsDict()
			newD := NewDictVal(d.Len()).AsDict()
			for _, it := range d.Items() {
				newD.Set(it.Key, it.Value)
			}
			return NewFrozenDictVal(DictVal(newD))
		}
		return args[0]
	}))

	EllipsisType = MustNewType("ellipsis", []*PyType{ObjectType}, nil)

	SentinelType = MustNewType("sentinel", []*PyType{ObjectType}, nil)
	SentinelType.Flags |= FlagForbidDynamicAttrs
	SentinelType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		posCount := len(args) - len(kwnames)
		if posCount < 1 {
			ctx.Raise(NewException(TypeErrorType, "sentinel() missing required argument 'name' (pos 1)"))
			return NoneVal()
		}
		if posCount > 1 {
			ctx.Raise(NewException(TypeErrorType, "sentinel() takes at most 1 positional argument"))
			return NoneVal()
		}
		nameVal := args[0]
		reprVal := NoneVal()
		for i, kn := range kwnames {
			kv := args[posCount+i]
			switch kn.AsString() {
			case "repr":
				reprVal = kv
			default:
				ctx.Raise(NewException(TypeErrorType, "sentinel() got an unexpected keyword argument '"+kn.AsString()+"'"))
				return NoneVal()
			}
		}
		if !nameVal.IsAnyString() {
			ctx.Raise(NewException(TypeErrorType, "sentinel() argument 'name' must be str"))
			return NoneVal()
		}
		if !reprVal.IsNone() && !reprVal.IsAnyString() {
			ctx.Raise(NewException(TypeErrorType, "sentinel() argument 'repr' must be str or None"))
			return NoneVal()
		}
		if reprVal.IsNone() {
			reprVal = NewStringVal(nameVal.AsString())
		}
		modName := "__main__"
		if CallerModuleNameHook != nil {
			if m := CallerModuleNameHook(ctx); m != "" {
				modName = m
			}
		}
		inst := NewInstanceOfType(SentinelType)
		inst.AsInstance().Slots = []Value{nameVal, NewStringVal(modName), reprVal}
		return inst
	}
	SentinelType.Slots.TpGetAttr = func(ctx *ExecContext, obj, name Value) Value {
		if obj.IsInstance() {
			slots := obj.AsInstance().Slots
			if len(slots) >= 2 {
				if name.StringEquals("__name__") {
					return slots[0]
				}
				if name.StringEquals("__module__") {
					return slots[1]
				}
			}
		}
		return ObjectType.Slots.TpGetAttr(ctx, obj, name)
	}
	SentinelType.Slots.TpSetAttr = func(ctx *ExecContext, obj, name, val Value) Value {
		if name.StringEquals("__name__") || name.StringEquals("__module__") {
			ctx.Raise(NewException(AttributeErrorType, "readonly attribute"))
			return NoneVal()
		}
		ctx.Raise(NewException(AttributeErrorType, "'sentinel' object has no attribute '"+name.AsString()+"' and no __dict__ for setting new attributes"))
		return NoneVal()
	}
	SentinelType.Dict.Set(InternString("__repr__"), NewBuiltinFuncVal("sentinel.__repr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 && args[0].IsInstance() && len(args[0].AsInstance().Slots) >= 3 {
			return args[0].AsInstance().Slots[2]
		}
		return strSentinelRepr
	}))
	SentinelType.Dict.Set(InternString("__copy__"), NewBuiltinFuncVal("sentinel.__copy__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__copy__' of 'sentinel' object needs an argument"))
			return NoneVal()
		}
		return args[0]
	}))
	SentinelType.Dict.Set(InternString("__deepcopy__"), NewBuiltinFuncVal("sentinel.__deepcopy__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__deepcopy__' of 'sentinel' object needs an argument"))
			return NoneVal()
		}
		return args[0]
	}))
	SentinelType.Dict.Set(strReduce, NewBuiltinFuncVal("sentinel.__reduce__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsInstance() || len(args[0].AsInstance().Slots) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__reduce__' of 'sentinel' object needs an argument"))
			return NoneVal()
		}
		return args[0].AsInstance().Slots[0]
	}))
	tagEllipsis.Type = EllipsisType

	LazyImportType = MustNewType("lazy_import", []*PyType{ObjectType}, nil)
	LazyImportType.InvalidateVersion()

	SuperType = MustNewType("super", []*PyType{ObjectType}, nil)
	SuperType.Slots.TpGetAttr = superGetAttr

	MemberDescrType = MustNewType("member_descriptor", []*PyType{ObjectType}, nil)
	MemberDescrType.Slots.TpDescrGet = memberDescrTpDescrGet
	MemberDescrType.Slots.TpDescrSet = memberDescrTpDescrSet
	MemberDescrType.Dict.Set(DunderGet, NewBuiltinFuncVal("member_descriptor.__get__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__get__' of 'member_descriptor' object needs an argument"))
			return NoneVal()
		}
		var owner *PyType
		if len(args) > 2 && args[2].IsType() {
			owner = args[2].AsType()
		}
		return memberDescrTpDescrGet(ctx, args[0], args[1], owner)
	}))
	MemberDescrType.Dict.Set(InternString("__set__"), NewBuiltinFuncVal("member_descriptor.__set__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) != 3 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__set__' of 'member_descriptor' object needs 3 arguments"))
			return NoneVal()
		}
		memberDescrTpDescrSet(ctx, args[0], args[1], args[2])
		return NoneVal()
	}))
	MemberDescrType.Dict.Set(InternString("__delete__"), NewBuiltinFuncVal("member_descriptor.__delete__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) != 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__delete__' of 'member_descriptor' object needs 2 arguments"))
			return NoneVal()
		}
		memberDescrTpDescrSet(ctx, args[0], args[1], UnboundVal())
		return NoneVal()
	}))

	ClassMethodType = MustNewType("classmethod", []*PyType{ObjectType}, nil)
	ClassMethodType.Slots.TpDescrGet = classMethodDescrGet
	ClassMethodType.Slots.TpCall = classMethodTpCall
	ClassMethodType.Slots.TpGetAttr = classMethodTpGetAttr
	ClassMethodType.Dict.Set(DunderGet, NewBuiltinFuncVal("classmethod.__get__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__get__' of 'classmethod' object needs an argument"))
			return NoneVal()
		}
		cm := args[0]
		obj := NoneVal()
		if len(args) > 1 {
			obj = args[1]
		}
		var owner *PyType
		if len(args) > 2 && args[2].IsType() {
			owner = args[2].AsType()
		}
		return classMethodDescrGet(ctx, cm, obj, owner)
	}))

	StaticMethodType = MustNewType("staticmethod", []*PyType{ObjectType}, nil)
	StaticMethodType.Slots.TpDescrGet = staticMethodDescrGet
	StaticMethodType.Slots.TpCall = staticMethodTpCall
	StaticMethodType.Slots.TpGetAttr = staticMethodTpGetAttr
	StaticMethodType.Dict.Set(DunderGet, NewBuiltinFuncVal("staticmethod.__get__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__get__' of 'staticmethod' object needs an argument"))
			return NoneVal()
		}
		sm := args[0]
		obj := NoneVal()
		if len(args) > 1 {
			obj = args[1]
		}
		var owner *PyType
		if len(args) > 2 && args[2].IsType() {
			owner = args[2].AsType()
		}
		return staticMethodDescrGet(ctx, sm, obj, owner)
	}))

	NotImplementedType = MustNewType("NotImplementedType", []*PyType{ObjectType}, nil)

	CellType = MustNewType("cell", []*PyType{ObjectType}, nil)
	CellType.Slots.TpGetAttr = func(ctx *ExecContext, obj, name Value) Value {
		if name.StringEquals("cell_contents") {
			v := obj.AsCell().Value
			if v.IsUnbound() {
				ctx.Raise(NewException(ValueErrorType, "Cell is empty"))
				return NoneVal()
			}
			return v
		}
		return objectGetAttr(ctx, obj, name)
	}
	CellType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if !callable.IsType() || callable.AsType() != CellType {
			ctx.Raise(NewException(TypeErrorType, "'cell' object is not callable"))
			return NoneVal()
		}
		if len(kwnames) > 0 {
			ctx.Raise(NewException(TypeErrorType, "cell() takes no keyword arguments"))
			return NoneVal()
		}
		switch len(args) {
		case 0:
			return NewCellVal(UnboundVal())
		case 1:
			return NewCellVal(args[0])
		}
		ctx.Raise(NewException(TypeErrorType, "cell expected at most 1 argument, got"+strconv.Itoa(len(args))))
		return NoneVal()
	}
	CellType.Slots.TpSetAttr = func(ctx *ExecContext, obj, name, value Value) Value {
		if name.StringEquals("cell_contents") {
			obj.AsCell().Value = value
			return NoneVal()
		}
		return objectSetAttr(ctx, obj, name, value)
	}
	IterType = MustNewType("iterator", []*PyType{ObjectType}, nil)
	IterType.Slots.TpIter = func(ctx *ExecContext, o Value) Value { return o }
	IterType.Slots.TpIterNext = func(ctx *ExecContext, o Value) (Value, IterStatus) {
		it := o.AsIter()
		v, ok := it.NextCtx(ctx)
		if ok {
			return v, IterYielded
		}
		return NoneVal(), IterExhausted
	}
	IterType.Dict.Set(InternString("__next__"), NewBuiltinFuncVal("iterator.__next__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__next__' of 'iterator' object needs an argument"))
			return NoneVal()
		}
		v, status := IterType.Slots.TpIterNext(ctx, args[0])
		if status == IterExhausted {
			ctx.Raise(NewException(StopIterationType, ""))
			return NoneVal()
		}
		return v
	}))
	IterType.Dict.Set(InternString("__iter__"), NewBuiltinFuncVal("iterator.__iter__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__iter__' of 'iterator' object needs an argument"))
			return NoneVal()
		}
		return args[0]
	}))

	RangeType = MustNewType("range", []*PyType{ObjectType}, nil)
	makeRangeVal := func(start, stop, step int64) Value {
		if step == 1 && start >= -0x80000000 && start <= 0x7FFFFFFF && stop >= -0x80000000 && stop <= 0x7FFFFFFF {
			return RangeVal(int32(start), int32(stop))
		}
		return NewHeapRangeVal(start, stop, step)
	}
	rangeArgInt := func(ctx *ExecContext, v Value) (int64, bool) {
		switch {
		case v.IsInt64():
			return v.AsInt64(), true
		case v.IsBool():
			if v.AsBool() {
				return 1, true
			}
			return 0, true
		default:
			if tp := v.Type(); tp != nil {
				if idxFn, _, ok := tp.LookupMRO(InternString("__index__")); ok {
					res := ctx.Invoke1(idxFn, v)
					if ctx != nil && ctx.HasException() {
						return 0, false
					}
					if res.IsInt64() {
						return res.AsInt64(), true
					}
					if res.IsBool() {
						if res.AsBool() {
							return 1, true
						}
						return 0, true
					}
				}
			}
			raiseTypeError(ctx, fmt.Sprintf("'%s' object cannot be interpreted as an integer", v.Type().Name))
			return 0, false
		}
	}
	RangeType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(kwnames) > 0 {
			return raiseTypeError(ctx, "range() takes no keyword arguments")
		}
		var start, stop, step int64
		step = 1
		var ok bool
		switch len(args) {
		case 0:
			return raiseTypeError(ctx, "range expected at least 1 argument, got 0")
		case 1:
			stop, ok = rangeArgInt(ctx, args[0])
		case 2:
			start, ok = rangeArgInt(ctx, args[0])
			if ok {
				stop, ok = rangeArgInt(ctx, args[1])
			}
		case 3:
			start, ok = rangeArgInt(ctx, args[0])
			if ok {
				stop, ok = rangeArgInt(ctx, args[1])
			}
			if ok {
				step, ok = rangeArgInt(ctx, args[2])
			}
		default:
			return raiseTypeError(ctx, fmt.Sprintf("range expected at most 3 arguments, got %d", len(args)))
		}
		if !ok {
			return NoneVal()
		}
		if step == 0 {
			return RaiseValueError(ctx, "range() arg 3 must not be zero")
		}
		return makeRangeVal(start, stop, step)
	}
	rangeSqLen := func(ctx *ExecContext, o Value) int64 {
		start, stop, step, ok := o.RangeBounds()
		if !ok {
			return 0
		}
		n, _ := rangeLen(start, stop, step)
		return int64(n)
	}
	rangeTpIter := func(ctx *ExecContext, o Value) Value {
		if start, stop, step, ok := o.RangeBounds(); ok {
			return NewRangeIterVal(start, stop, step)
		}
		return o
	}
	RangeType.Slots.SqLen = rangeSqLen
	RangeType.Slots.TpIter = rangeTpIter
	RangeType.Slots.SqContains = func(ctx *ExecContext, o, item Value) Value {
		start, stop, step, ok := o.RangeBounds()
		if !ok {
			return BoolVal(false)
		}
		var x int64
		switch {
		case item.IsInt64():
			x = item.AsInt64()
		case item.IsBool():
			if item.AsBool() {
				x = 1
			}
		default:
			return BoolVal(false)
		}
		if step > 0 {
			return BoolVal(x >= start && x < stop && (x-start)%step == 0)
		}
		return BoolVal(x <= start && x > stop && (start-x)%(-step) == 0)
	}
	RangeType.Slots.MpSubscript = func(ctx *ExecContext, o, key Value) Value {
		start, stop, step, ok := o.RangeBounds()
		if !ok {
			return raiseTypeError(ctx, "'range' object is not subscriptable")
		}
		nInt, _ := rangeLen(start, stop, step)
		n := int64(nInt)
		if key.IsSlice() {
			sl := key.AsSlice()
			s, e, st, _, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, int(n))
			if err != nil {
				return raiseTypeError(ctx, err.Error())
			}
			newStart := start + int64(s)*step
			newStop := start + int64(e)*step
			newStep := step * int64(st)
			return makeRangeVal(newStart, newStop, newStep)
		}
		var idx int64
		switch {
		case key.IsInt64():
			idx = key.AsInt64()
		case key.IsBool():
			if key.AsBool() {
				idx = 1
			}
		case key.IsBigInt():
			bi := &key.AsBigInt().Val
			if !bi.IsInt64() {
				return RaiseIndexError(ctx, "range index out of range")
			}
			idx = bi.Int64()
		default:
			if tp := key.Type(); tp != nil {
				if idxFn, _, ok := tp.LookupMRO(InternString("__index__")); ok {
					res := ctx.Invoke1(idxFn, key)
					if ctx != nil && ctx.HasException() {
						return NoneVal()
					}
					if res.IsInt64() {
						idx = res.AsInt64()
						break
					}
					if res.IsBool() {
						if res.AsBool() {
							idx = 1
						}
						break
					}
				}
			}
			return raiseTypeError(ctx, "range indices must be integers")
		}
		if idx < 0 {
			idx += n
		}
		if idx < 0 || idx >= n {
			return RaiseIndexError(ctx, "range index out of range")
		}
		return Int64Val(start + idx*step)
	}
	RangeType.Slots.TpIterNext = func(ctx *ExecContext, o Value) (Value, IterStatus) {
		if o.IsIter() {
			it := o.AsIter()
			v, ok := it.Next()
			if ok {
				return v, IterYielded
			}
			return NoneVal(), IterExhausted
		}
		return NoneVal(), IterExhausted
	}
	RangeType.Slots.TpRichCompare = func(ctx *ExecContext, a, b Value, op int) Value {
		if op != int(CmpEQ) && op != int(CmpNEQ) {
			return NotImplementedVal()
		}
		aStart, aStop, aStep, aOK := a.RangeBounds()
		bStart, bStop, bStep, bOK := b.RangeBounds()
		if !aOK || !bOK {
			return NotImplementedVal()
		}
		aLen, _ := rangeLen(aStart, aStop, aStep)
		bLen, _ := rangeLen(bStart, bStop, bStep)
		eq := aLen == bLen
		if eq && aLen > 0 {
			eq = aStart == bStart && (aLen == 1 || aStep == bStep)
		}
		if op == int(CmpNEQ) {
			eq = !eq
		}
		return BoolVal(eq)
	}
	RangeType.Dict.Set(InternString("__eq__"), NewBuiltinFuncVal("__eq__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		return RangeType.Slots.TpRichCompare(ctx, args[0], args[1], int(CmpEQ))
	}))
	RangeType.Dict.Set(InternString("__ne__"), NewBuiltinFuncVal("__ne__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		return RangeType.Slots.TpRichCompare(ctx, args[0], args[1], int(CmpNEQ))
	}))
	RangeType.Dict.Set(InternString("__len__"), NewBuiltinFuncVal("__len__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return Int64Val(0)
		}
		return Int64Val(rangeSqLen(ctx, args[0]))
	}))
	RangeType.Dict.Set(InternString("__bool__"), NewBuiltinFuncVal("__bool__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return BoolVal(false)
		}
		return BoolVal(rangeSqLen(ctx, args[0]) > 0)
	}))
	RangeType.Dict.Set(InternString("__iter__"), NewBuiltinFuncVal("__iter__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return NoneVal()
		}
		return rangeTpIter(ctx, args[0])
	}))
	RangeType.Dict.Set(InternString("__reversed__"), NewBuiltinFuncVal("__reversed__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return NoneVal()
		}
		start, stop, step, ok := args[0].RangeBounds()
		if !ok {
			return NoneVal()
		}
		n, _ := rangeLen(start, stop, step)
		if n == 0 {
			return NewRangeIterVal(0, 0, 1)
		}
		last := start + int64(n-1)*step
		return NewRangeIterVal(last, start-step, -step)
	}))
	rangeIndexOf := func(ctx *ExecContext, o, item Value) (int64, bool) {
		start, stop, step, ok := o.RangeBounds()
		if !ok {
			return 0, false
		}
		var x int64
		switch {
		case item.IsInt64():
			x = item.AsInt64()
		case item.IsBool():
			if item.AsBool() {
				x = 1
			}
		case item.IsFloat64():
			f := item.AsFloat64()
			if math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f {
				return 0, false
			}
			if f < math.MinInt64 || f >= 9223372036854775808.0 {
				return 0, false
			}
			x = int64(f)
		case item.IsBigInt():
			bi := &item.AsBigInt().Val
			if !bi.IsInt64() {
				return 0, false
			}
			x = bi.Int64()
		default:
			if item.Type() != nil {
				if idxFn, _, found := item.Type().LookupMRO(strIndex); found {
					// Keep CPython semantics: non-int values compare via ==,
					// so check exact numeric equality if not an int subclass.
					_ = idxFn
				}
			}
			nInt, _ := rangeLen(start, stop, step)
			for i := range int64(nInt) {
				if eq := RichCompare(ctx, Int64Val(start+i*step), item, CmpEQ); eq.IsBool() && eq.AsBool() {
					return i, true
				}
				if ctx != nil && ctx.HasException() {
					return 0, false
				}
			}
			return 0, false
		}
		if step > 0 {
			if x >= start && x < stop && (x-start)%step == 0 {
				return (x - start) / step, true
			}
			return 0, false
		}
		if x <= start && x > stop && (start-x)%(-step) == 0 {
			return (start - x) / (-step), true
		}
		return 0, false
	}
	RangeType.Dict.Set(InternString("index"), NewBuiltinFuncVal("range.index", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return raiseTypeError(ctx, "range.index() takes at least one argument")
		}
		if len(args) > 4 {
			return raiseTypeError(ctx, "range.index() takes at most three arguments")
		}
		r := args[0]
		start, stop, step, ok := r.RangeBounds()
		if !ok {
			return raiseTypeError(ctx, "descriptor 'index' for 'range' objects doesn't apply to a '"+r.Type().Name+"' object")
		}
		nInt, _ := rangeLen(start, stop, step)
		n := int64(nInt)
		lo := int64(0)
		hi := n
		if len(args) >= 3 && !args[2].IsNone() {
			s, ok := sequenceIndexInt64(ctx, args[2], "range")
			if !ok {
				return NoneVal()
			}
			if s < 0 {
				s += n
			}
			if s < 0 {
				s = 0
			} else if s > n {
				s = n
			}
			lo = s
		}
		if len(args) >= 4 && !args[3].IsNone() {
			e, ok := sequenceIndexInt64(ctx, args[3], "range")
			if !ok {
				return NoneVal()
			}
			if e < 0 {
				e += n
			}
			if e < 0 {
				e = 0
			} else if e > n {
				e = n
			}
			hi = e
		}
		idx, found := rangeIndexOf(ctx, r, args[1])
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		if !found || idx < lo || idx >= hi {
			if ctx != nil {
				ctx.Raise(NewException(ValueErrorType, PyRepr(ctx, args[1])+" is not in range"))
			}
			return NoneVal()
		}
		return Int64Val(idx)
	}))
	RangeType.Dict.Set(InternString("count"), NewBuiltinFuncVal("range.count", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) != 2 {
			return raiseTypeError(ctx, "range.count() takes exactly one argument")
		}
		_, found := rangeIndexOf(ctx, args[0], args[1])
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		if found {
			return Int64Val(1)
		}
		return Int64Val(0)
	}))
	RangeType.Dict.Set(InternString("start"), NewPropertyVal(NewBuiltinFuncVal("range.start", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return NoneVal()
		}
		if start, _, _, ok := args[0].RangeBounds(); ok {
			return Int64Val(start)
		}
		return NoneVal()
	}), Value{}, Value{}))
	RangeType.Dict.Set(InternString("stop"), NewPropertyVal(NewBuiltinFuncVal("range.stop", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return NoneVal()
		}
		if _, stop, _, ok := args[0].RangeBounds(); ok {
			return Int64Val(stop)
		}
		return NoneVal()
	}), Value{}, Value{}))
	RangeType.Dict.Set(InternString("step"), NewPropertyVal(NewBuiltinFuncVal("range.step", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return NoneVal()
		}
		if _, _, step, ok := args[0].RangeBounds(); ok {
			return Int64Val(step)
		}
		return NoneVal()
	}), Value{}, Value{}))
	RangeType.InvalidateVersion()

	GeneratorType = MustNewType("generator", []*PyType{ObjectType}, nil)
	GeneratorType.Slots.TpIter = func(ctx *ExecContext, o Value) Value { return o }
	GeneratorType.Slots.TpIterNext = func(ctx *ExecContext, o Value) (Value, IterStatus) {
		gen := o.AsGenerator()
		return gen.Send(ctx, NoneVal())
	}
	GeneratorType.Dict.Set(DunderIter, NewBuiltinFuncVal("__iter__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__iter__' of 'generator' object needs an argument"))
			return NoneVal()
		}
		return args[0]
	}))
	GeneratorType.Dict.Set(DunderNext, NewBuiltinFuncVal("__next__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__next__' of 'generator' object needs an argument"))
			return NoneVal()
		}
		gen := args[0].AsGenerator()
		v, status := gen.Send(ctx, NoneVal())
		if status == IterExhausted {
			ctx.Raise(NewStopIteration(v))
			return NoneVal()
		}
		if status == IterError {
			if ctx != nil && ctx.HasException() {
				panic(ctx.ActiveException)
			}
		}
		return v
	}))
	GenSendBuiltin = NewBuiltinFuncVal("send", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "send() takes exactly one argument"))
			return NoneVal()
		}
		gen := args[0].AsGenerator()
		v, status := gen.Send(ctx, args[1])
		if status == IterExhausted {
			ctx.Raise(NewStopIteration(v))
		}
		return v
	})
	GeneratorType.Dict.Set(InternString("send"), GenSendBuiltin)
	GeneratorType.Dict.Set(InternString("close"), NewBuiltinFuncVal("close", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "close() takes at least 1 argument"))
			return NoneVal()
		}
		gen := args[0].AsGenerator()
		gen.Close(ctx)
		return NoneVal()
	}))

	GeneratorType.Dict.Set(InternString("throw"), NewBuiltinFuncVal("throw", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "throw() takes at least 1 argument"))
			return NoneVal()
		}
		gen := args[0].AsGenerator()
		exc := args[1]
		if exc.IsType() {
			excType := exc.AsType()
			if len(args) >= 3 && !args[2].IsNone() {
				if IsInstance(args[2], excType) {
					exc = args[2]
				} else {
					exc = ctx.Invoke1(exc, args[2])
				}
			} else {
				exc = NewInstanceOfType(excType)
			}
		}
		if len(args) >= 4 && !args[3].IsNone() && exc.IsInstance() {
			exc.AsInstance().SetAttr(strTraceback, args[3])
		}
		v, status := gen.Throw(ctx, exc)
		if status == IterExhausted {
			ctx.Raise(NewStopIteration(v))
		}
		return v
	}))
	GeneratorType.Dict.Set(InternString("gi_running"), NewPropertyVal(NewBuiltinFuncVal("gi_running", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsGenerator() {
			return BoolVal(false)
		}
		gen := args[0].AsGenerator()
		if gen.State == GenRunning {
			return BoolVal(true)
		}
		if gen.IsRunningHook != nil {
			return BoolVal(gen.IsRunningHook(gen))
		}
		return BoolVal(false)
	}), NoneVal(), NoneVal()))
	GeneratorType.Dict.Set(InternString("gi_yieldfrom"), NewPropertyVal(NewBuiltinFuncVal("gi_yieldfrom", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsGenerator() {
			return NoneVal()
		}
		gen := args[0].AsGenerator()
		if gen.SubGen != nil {
			return ObjectVal(&gen.SubGen.Header)
		}
		if gen.YieldFrom.HeaderPtr() != nil {
			return gen.YieldFrom
		}
		return NoneVal()
	}), NoneVal(), NoneVal()))

	CoroutineType = MustNewType("coroutine", []*PyType{ObjectType}, nil)
	CoroutineType.Slots.TpIter = func(ctx *ExecContext, o Value) Value { return o }
	CoroutineType.Slots.TpIterNext = func(ctx *ExecContext, o Value) (Value, IterStatus) {
		coro := o.AsCoroutine()
		return coro.Send(ctx, NoneVal())
	}
	CoroSendBuiltin = NewBuiltinFuncVal("send", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "send() takes exactly one argument"))
			return NoneVal()
		}
		coro := args[0].AsCoroutine()
		v, status := coro.Send(ctx, args[1])
		if status == IterExhausted && (ctx == nil || !ctx.HasException()) {
			ctx.Raise(NewStopIteration(v))
			return NoneVal()
		}
		return v
	})
	CoroutineType.Dict.Set(InternString("send"), CoroSendBuiltin)
	CoroutineType.Dict.Set(InternString("close"), NewBuiltinFuncVal("close", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "close() takes at least 1 argument"))
			return NoneVal()
		}
		coro := args[0].AsCoroutine()
		coro.Close(ctx)
		return NoneVal()
	}))

	CoroutineType.Dict.Set(InternString("throw"), NewBuiltinFuncVal("throw", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "throw() takes at least 1 argument"))
			return NoneVal()
		}
		coro := args[0].AsCoroutine()
		v, _ := coro.Throw(ctx, args[1])
		return v
	}))
	CoroutineType.Dict.Set(InternString("__await__"), NewBuiltinFuncVal("__await__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "__await__() takes at least 1 argument"))
			return NoneVal()
		}
		return args[0]
	}))

	AsyncGeneratorType = MustNewType("async_generator", []*PyType{ObjectType}, nil)
	AsyncGeneratorType.Dict.Set(InternString("__aiter__"), NewBuiltinFuncVal("__aiter__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsAsyncGenerator() {
			ctx.Raise(NewTypeError("__aiter__() requires an async_generator object"))
			return NoneVal()
		}
		return args[0]
	}))
	AsyncGeneratorType.Dict.Set(InternString("__anext__"), NewBuiltinFuncVal("__anext__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsAsyncGenerator() {
			ctx.Raise(NewTypeError("__anext__() requires an async_generator object"))
			return NoneVal()
		}
		return NewAsyncGenASendVal(args[0].AsAsyncGenerator(), NoneVal())
	}))
	AsyncGeneratorType.Dict.Set(InternString("asend"), NewBuiltinFuncVal("asend", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) != 2 || !args[0].IsAsyncGenerator() {
			ctx.Raise(NewTypeError("asend() takes exactly one argument"))
			return NoneVal()
		}
		return NewAsyncGenASendVal(args[0].AsAsyncGenerator(), args[1])
	}))
	AsyncGeneratorType.Dict.Set(InternString("athrow"), NewBuiltinFuncVal("athrow", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || len(args) > 4 || !args[0].IsAsyncGenerator() {
			ctx.Raise(NewTypeError("athrow() takes from 1 to 3 arguments"))
			return NoneVal()
		}
		excVal := NoneVal()
		excTB := NoneVal()
		if len(args) >= 3 {
			excVal = args[2]
		}
		if len(args) >= 4 {
			excTB = args[3]
		}
		return NewAsyncGenAThrowVal(args[0].AsAsyncGenerator(), args[1], excVal, excTB, false)
	}))
	AsyncGeneratorType.Dict.Set(InternString("aclose"), NewBuiltinFuncVal("aclose", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) != 1 || !args[0].IsAsyncGenerator() {
			ctx.Raise(NewTypeError("aclose() takes no arguments"))
			return NoneVal()
		}
		return NewAsyncGenAThrowVal(args[0].AsAsyncGenerator(), NoneVal(), NoneVal(), NoneVal(), true)
	}))
	AsyncGeneratorType.Dict.Set(InternString("ag_running"), NewPropertyVal(NewBuiltinFuncVal("ag_running", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsAsyncGenerator() {
			return BoolVal(false)
		}
		return BoolVal(args[0].AsAsyncGenerator().Running)
	}), NoneVal(), NoneVal()))
	AsyncGeneratorType.Dict.Set(InternString("ag_await"), NewPropertyVal(NewBuiltinFuncVal("ag_await", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsAsyncGenerator() {
			return NoneVal()
		}
		aw := args[0].AsAsyncGenerator().AgAwait
		if aw.HeaderPtr() == nil {
			return NoneVal()
		}
		return aw
	}), NoneVal(), NoneVal()))
	AsyncGeneratorType.Dict.Set(InternString("ag_code"), NewPropertyVal(NewBuiltinFuncVal("ag_code", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsAsyncGenerator() {
			return NoneVal()
		}
		return args[0].AsAsyncGenerator().Code
	}), NoneVal(), NoneVal()))
	AsyncGeneratorType.Dict.Set(InternString("ag_frame"), NewPropertyVal(NewBuiltinFuncVal("ag_frame", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsAsyncGenerator() {
			return NoneVal()
		}
		ag := args[0].AsAsyncGenerator()
		if ag.State == AsyncGenClosed {
			return NoneVal()
		}
		f := NewPyFrame(nil, -1, ag.Base, ag.Code, ag.Globals, ag.Cells)
		f.IP = ag.IP
		f.Detach()
		return NewFrameVal(f)
	}), NoneVal(), NoneVal()))
	AsyncGeneratorType.Dict.Set(InternString("__name__"), NewPropertyVal(
		NewBuiltinFuncVal("__name__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 1 || !args[0].IsAsyncGenerator() {
				return NoneVal()
			}
			return NewStringVal(args[0].AsAsyncGenerator().Name)
		}),
		NewBuiltinFuncVal("__name__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 2 || !args[0].IsAsyncGenerator() {
				return NoneVal()
			}
			if !args[1].IsAnyString() {
				ctx.Raise(NewTypeError("__name__ must be set to a string object"))
				return NoneVal()
			}
			args[0].AsAsyncGenerator().Name = args[1].AsString()
			return NoneVal()
		}),
		NoneVal(),
	))
	AsyncGeneratorType.Dict.Set(InternString("__qualname__"), NewPropertyVal(
		NewBuiltinFuncVal("__qualname__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 1 || !args[0].IsAsyncGenerator() {
				return NoneVal()
			}
			return NewStringVal(args[0].AsAsyncGenerator().QualName)
		}),
		NewBuiltinFuncVal("__qualname__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 2 || !args[0].IsAsyncGenerator() {
				return NoneVal()
			}
			if !args[1].IsAnyString() {
				ctx.Raise(NewTypeError("__qualname__ must be set to a string object"))
				return NoneVal()
			}
			args[0].AsAsyncGenerator().QualName = args[1].AsString()
			return NoneVal()
		}),
		NoneVal(),
	))

	AsyncGenASendType = MustNewType("async_generator_asend", []*PyType{ObjectType}, nil)
	AsyncGenASendType.Slots.TpIter = func(ctx *ExecContext, o Value) Value { return o }
	AsyncGenASendType.Slots.TpIterNext = func(ctx *ExecContext, o Value) (Value, IterStatus) {
		return AsAsyncGenASend(o).Step(ctx, NoneVal(), Value{})
	}
	AsyncGenASendType.Dict.Set(InternString("__await__"), NewBuiltinFuncVal("__await__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewTypeError("__await__() takes at least 1 argument"))
			return NoneVal()
		}
		return args[0]
	}))
	AsyncGenASendType.Dict.Set(InternString("__iter__"), NewBuiltinFuncVal("__iter__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewTypeError("__iter__() takes at least 1 argument"))
			return NoneVal()
		}
		return args[0]
	}))
	AsyncGenASendType.Dict.Set(InternString("__next__"), NewBuiltinFuncVal("__next__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !IsAsyncGenASend(args[0]) {
			ctx.Raise(NewTypeError("__next__() requires an async_generator_asend object"))
			return NoneVal()
		}
		v, status := AsAsyncGenASend(args[0]).Step(ctx, NoneVal(), Value{})
		if status == IterExhausted {
			ctx.Raise(NewStopIteration(v))
			return NoneVal()
		}
		return v
	}))
	AsyncGenASendType.Dict.Set(InternString("send"), NewBuiltinFuncVal("send", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) != 2 || !IsAsyncGenASend(args[0]) {
			ctx.Raise(NewTypeError("send() takes exactly one argument"))
			return NoneVal()
		}
		aw := AsAsyncGenASend(args[0])
		if aw.State == AsyncGenAwaitInit && !args[1].IsNone() && args[1].HeaderPtr() != nil {
			ctx.Raise(NewTypeError("can't send non-None value to a just-started coroutine"))
			return NoneVal()
		}
		v, status := aw.Step(ctx, args[1], Value{})
		if status == IterExhausted {
			ctx.Raise(NewStopIteration(v))
			return NoneVal()
		}
		return v
	}))
	AsyncGenASendType.Dict.Set(InternString("throw"), NewBuiltinFuncVal("throw", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || len(args) > 4 || !IsAsyncGenASend(args[0]) {
			ctx.Raise(NewTypeError("throw() takes from 1 to 3 arguments"))
			return NoneVal()
		}
		excVal := NoneVal()
		excTB := NoneVal()
		if len(args) >= 3 {
			excVal = args[2]
		}
		if len(args) >= 4 {
			excTB = args[3]
		}
		exc := normalizeAsyncGenThrowExc(ctx, args[1], excVal, excTB)
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		v, status := AsAsyncGenASend(args[0]).Step(ctx, NoneVal(), exc)
		if status == IterExhausted {
			ctx.Raise(NewStopIteration(v))
			return NoneVal()
		}
		return v
	}))
	AsyncGenASendType.Dict.Set(InternString("close"), NewBuiltinFuncVal("close", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !IsAsyncGenASend(args[0]) {
			ctx.Raise(NewTypeError("close() requires an async_generator_asend object"))
			return NoneVal()
		}
		AsAsyncGenASend(args[0]).Close()
		return NoneVal()
	}))

	AsyncGenAThrowType = MustNewType("async_generator_athrow", []*PyType{ObjectType}, nil)
	AsyncGenAThrowType.Slots.TpIter = func(ctx *ExecContext, o Value) Value { return o }
	AsyncGenAThrowType.Slots.TpIterNext = func(ctx *ExecContext, o Value) (Value, IterStatus) {
		return AsAsyncGenAThrow(o).Step(ctx, NoneVal(), Value{})
	}
	AsyncGenAThrowType.Dict.Set(InternString("__await__"), NewBuiltinFuncVal("__await__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewTypeError("__await__() takes at least 1 argument"))
			return NoneVal()
		}
		return args[0]
	}))
	AsyncGenAThrowType.Dict.Set(InternString("__iter__"), NewBuiltinFuncVal("__iter__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewTypeError("__iter__() takes at least 1 argument"))
			return NoneVal()
		}
		return args[0]
	}))
	AsyncGenAThrowType.Dict.Set(InternString("__next__"), NewBuiltinFuncVal("__next__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !IsAsyncGenAThrow(args[0]) {
			ctx.Raise(NewTypeError("__next__() requires an async_generator_athrow object"))
			return NoneVal()
		}
		v, status := AsAsyncGenAThrow(args[0]).Step(ctx, NoneVal(), Value{})
		if status == IterExhausted {
			ctx.Raise(NewStopIteration(v))
			return NoneVal()
		}
		return v
	}))
	AsyncGenAThrowType.Dict.Set(InternString("send"), NewBuiltinFuncVal("send", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) != 2 || !IsAsyncGenAThrow(args[0]) {
			ctx.Raise(NewTypeError("send() takes exactly one argument"))
			return NoneVal()
		}
		aw := AsAsyncGenAThrow(args[0])
		if aw.State == AsyncGenAwaitInit && !args[1].IsNone() && args[1].HeaderPtr() != nil {
			ctx.Raise(NewTypeError("can't send non-None value to a just-started coroutine"))
			return NoneVal()
		}
		v, status := aw.Step(ctx, args[1], Value{})
		if status == IterExhausted {
			ctx.Raise(NewStopIteration(v))
			return NoneVal()
		}
		return v
	}))
	AsyncGenAThrowType.Dict.Set(InternString("throw"), NewBuiltinFuncVal("throw", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || len(args) > 4 || !IsAsyncGenAThrow(args[0]) {
			ctx.Raise(NewTypeError("throw() takes from 1 to 3 arguments"))
			return NoneVal()
		}
		excVal := NoneVal()
		excTB := NoneVal()
		if len(args) >= 3 {
			excVal = args[2]
		}
		if len(args) >= 4 {
			excTB = args[3]
		}
		exc := normalizeAsyncGenThrowExc(ctx, args[1], excVal, excTB)
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		v, status := AsAsyncGenAThrow(args[0]).Step(ctx, NoneVal(), exc)
		if status == IterExhausted {
			ctx.Raise(NewStopIteration(v))
			return NoneVal()
		}
		return v
	}))
	AsyncGenAThrowType.Dict.Set(InternString("close"), NewBuiltinFuncVal("close", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !IsAsyncGenAThrow(args[0]) {
			ctx.Raise(NewTypeError("close() requires an async_generator_athrow object"))
			return NoneVal()
		}
		AsAsyncGenAThrow(args[0]).Close()
		return NoneVal()
	}))

	futureFromVal := func(v Value) *PyFuture {
		if v.IsTask() {
			return &v.AsTask().Future
		}
		return v.AsFuture()
	}
	parseCancelMsg := func(args []Value, kwnames []Value) Value {
		msg := ""
		numKw := len(kwnames)
		posCount := len(args) - numKw
		if posCount >= 2 && !args[1].IsNone() {
			msg = args[1].String()
		}
		for i, kw := range kwnames {
			if kw.AsString() == "msg" {
				v := args[posCount+i]
				if !v.IsNone() {
					msg = v.String()
				}
			}
		}
		if CancelledErrorFactory != nil {
			return CancelledErrorFactory(msg)
		}
		return NewException(BaseExceptionType, msg)
	}

	FutureType = MustNewType("Future", []*PyType{ObjectType}, nil)
	FutureType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		return NewFutureVal()
	}
	FutureType.Dict.Set(InternString("done"), NewBuiltinFuncVal("done", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "done() takes at least 1 argument"))
			return NoneVal()
		}
		return BoolVal(futureFromVal(args[0]).IsDone())
	}))
	FutureType.Dict.Set(InternString("cancelled"), NewBuiltinFuncVal("cancelled", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "cancelled() takes at least 1 argument"))
			return NoneVal()
		}
		return BoolVal(futureFromVal(args[0]).IsCancelled())
	}))
	FutureType.Dict.Set(InternString("cancel"), NewBuiltinFuncVal("cancel", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "cancel() takes at least 1 argument"))
			return NoneVal()
		}
		exc := parseCancelMsg(args, kwnames)
		if args[0].IsTask() {
			return BoolVal(args[0].AsTask().Cancel(exc))
		}
		return BoolVal(args[0].AsFuture().Cancel(exc))
	}))
	FutureType.Dict.Set(InternString("result"), NewBuiltinFuncVal("result", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "result() takes at least 1 argument"))
			return NoneVal()
		}
		fut := futureFromVal(args[0])
		res, exc := fut.Result()
		if !exc.IsNone() && exc.HeaderPtr() != nil {
			if ctx != nil {
				ctx.Raise(exc)
			}
			return NoneVal()
		}
		return res
	}))
	FutureType.Dict.Set(InternString("set_result"), NewBuiltinFuncVal("set_result", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "set_result() takes exactly one argument"))
			return NoneVal()
		}
		futureFromVal(args[0]).SetResult(args[1])
		return NoneVal()
	}))

	FutureType.Dict.Set(InternString("set_exception"), NewBuiltinFuncVal("set_exception", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "set_exception() takes exactly one argument"))
			return NoneVal()
		}
		futureFromVal(args[0]).SetException(args[1])
		return NoneVal()
	}))

	FutureType.Dict.Set(InternString("exception"), NewBuiltinFuncVal("exception", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "exception() takes at least 1 argument"))
			return NoneVal()
		}
		fut := futureFromVal(args[0])
		if !fut.IsDone() {
			ctx.Raise(NewRuntimeError("Exception is not set."))
			return NoneVal()
		}
		_, exc := fut.Result()
		if fut.IsCancelled() {
			if exc.IsNone() || exc.HeaderPtr() == nil {
				if CancelledErrorFactory != nil {
					exc = CancelledErrorFactory("")
				} else {
					exc = NewException(BaseExceptionType, "")
				}
			}
			ctx.Raise(exc)
			return NoneVal()
		}
		if exc.IsNone() || exc.HeaderPtr() == nil {
			return NoneVal()
		}
		return exc
	}))

	FutureType.Dict.Set(InternString("__await__"), NewBuiltinFuncVal("__await__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "__await__() takes at least 1 argument"))
			return NoneVal()
		}
		return args[0]
	}))

	TaskType = MustNewType("Task", []*PyType{FutureType}, nil)
	for _, m := range []string{"done", "cancelled", "cancel", "result", "exception", "__await__"} {
		if fn, ok := FutureType.Dict.Get(InternString(m)); ok {
			TaskType.Dict.Set(InternString(m), fn)
		}
	}
	TaskType.Dict.Set(InternString("cancelling"), NewBuiltinFuncVal("cancelling", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsTask() {
			ctx.Raise(NewTypeError("cancelling() requires a Task"))
			return NoneVal()
		}
		return Int64Val(int64(args[0].AsTask().Cancelling()))
	}))
	TaskType.Dict.Set(InternString("uncancel"), NewBuiltinFuncVal("uncancel", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsTask() {
			ctx.Raise(NewTypeError("uncancel() requires a Task"))
			return NoneVal()
		}
		return Int64Val(int64(args[0].AsTask().Uncancel()))
	}))
	TaskType.Dict.Set(InternString("get_name"), NewBuiltinFuncVal("get_name", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsTask() {
			ctx.Raise(NewTypeError("get_name() requires a Task"))
			return NoneVal()
		}
		return NewStringVal(args[0].AsTask().GetName())
	}))
	TaskType.Dict.Set(InternString("set_name"), NewBuiltinFuncVal("set_name", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsTask() {
			ctx.Raise(NewTypeError("set_name() takes exactly 1 argument"))
			return NoneVal()
		}
		args[0].AsTask().SetName(args[1].String())
		return NoneVal()
	}))

	ChanType = MustNewType("chan", []*PyType{ObjectType}, nil)
	ChanType.Slots.TpIter = func(ctx *ExecContext, o Value) Value {
		return o
	}
	ChanType.Slots.TpIterNext = func(ctx *ExecContext, o Value) (Value, IterStatus) {
		ch := o.AsChan()
		v, ok := ch.Recv()
		if !ok {
			return NoneVal(), IterExhausted
		}
		return v, IterYielded
	}
	ChanType.Dict.Set(InternString("send"), NewBuiltinFuncVal("send", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "chan.send() takes exactly 1 argument"))
			return NoneVal()
		}
		ch := args[0].AsChan()
		if err := ch.Send(args[1]); err != nil {
			ctx.Raise(NewException(RuntimeErrorType, err.Error()))
			return NoneVal()
		}
		return NoneVal()
	}))

	ChanType.Dict.Set(InternString("recv"), NewBuiltinFuncVal("recv", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "chan.recv() takes at least 0 arguments"))
			return NoneVal()
		}
		ch := args[0].AsChan()
		v, ok := ch.Recv()
		if !ok {
			if len(args) >= 2 {
				return args[1]
			}
			ctx.Raise(NewStopIteration(NoneVal()))
			return NoneVal()
		}
		return v
	}))
	ChanType.Dict.Set(InternString("close"), NewBuiltinFuncVal("close", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "chan.close() takes no arguments"))
			return NoneVal()
		}
		ch := args[0].AsChan()
		ch.Close()
		return NoneVal()
	}))

	ListType.Slots.TpIter = func(ctx *ExecContext, o Value) Value { return NewIterVal(o) }
	TupleType.Slots.TpIter = func(ctx *ExecContext, o Value) Value { return NewIterVal(o) }
	DictType.Slots.TpIter = func(ctx *ExecContext, o Value) Value { return NewIterVal(o) }

	// Initialize built-in exception types
	BaseExceptionType = MustNewType("BaseException", []*PyType{ObjectType}, nil)
	BaseExceptionType.Dict.Set(InternString("__traceback__"), NewPropertyVal(
		NewBuiltinFuncVal("__traceback__.__get__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 1 || !args[0].IsInstance() {
				return NoneVal()
			}
			if MaterializeTracebackHook != nil {
				MaterializeTracebackHook(ctx, args[0])
			}
			if tb, ok := args[0].AsInstance().GetAttr(strTraceback); ok {
				return tb
			}
			return NoneVal()
		}),
		NewBuiltinFuncVal("__traceback__.__set__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 2 || !args[0].IsInstance() {
				return NoneVal()
			}
			if ClearDeferredTracebackHook != nil {
				ClearDeferredTracebackHook(ctx, args[0])
			}
			args[0].AsInstance().SetAttr(strTraceback, args[1])
			return NoneVal()
		}),
		NoneVal(),
	))
	BaseExceptionType.Dict.Set(InternString("__cause__"), NoneVal())
	BaseExceptionType.Dict.Set(InternString("__context__"), NoneVal())
	BaseExceptionType.Dict.Set(InternString("__suppress_context__"), BoolVal(false))
	BaseExceptionType.Dict.Set(InternString("args"), NewTupleVal())
	BaseExceptionType.Dict.Set(DunderInit, NewBuiltinFuncVal("__init__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 {
			self := args[0]
			if self.IsInstance() {
				if n := len(args) - 1; n <= 8 {
					// Small raises (the common case, including zero args
					// yielding the empty-tuple singleton) copy once
					// directly into the fused inline/bundle tuple slots.
					self.AsInstance().SetAttr(strArgs, NewTupleVal(args[1:]...))
				} else {
					// Large raises fill an exact slice once and hand it
					// to the tuple without a second copy.
					tupleItems := make([]Value, n)
					copy(tupleItems, args[1:])
					self.AsInstance().SetAttr(strArgs, NewTupleFromOwnedSlice(tupleItems))
				}
				self.AsInstance().SetAttr(strTraceback, NoneVal())
				self.AsInstance().SetAttr(strCause, NoneVal())
				self.AsInstance().SetAttr(strContext, NoneVal())
				self.AsInstance().SetAttr(strSuppressContext, BoolVal(false))
			}
		}
		return NoneVal()
	}))

	BaseExceptionType.Dict.Set(InternString("__str__"), NewBuiltinFuncVal("__str__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return NewStringVal("")
		}
		self := args[0]
		if self.IsInstance() {
			if argsVal, ok := ExceptionArgs(self.AsInstance()); ok && argsVal.IsTuple() {
				items := argsVal.AsTuple().Items
				if len(items) == 1 {
					return StrType.Slots.TpCall(ctx, TypeVal(StrType), []Value{items[0]}, nil)
				}
				if len(items) > 1 {
					return StrType.Slots.TpCall(ctx, TypeVal(StrType), []Value{argsVal}, nil)
				}
			}
		}
		return NewStringVal("")
	}))
	BaseExceptionType.Dict.Set(InternString("with_traceback"), NewBuiltinFuncVal("with_traceback", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "with_traceback() takes exactly one argument"))
			return NoneVal()
		}
		self := args[0]
		tb := args[1]
		if self.IsInstance() {
			if ClearDeferredTracebackHook != nil {
				ClearDeferredTracebackHook(ctx, self)
			}
			self.AsInstance().SetAttr(strTraceback, tb)
		}
		return self
	}))
	// PEP 678: exception notes are rendered below the exception line of a
	// traceback and are reachable through the instance's __notes__ list.
	BaseExceptionType.Dict.Set(InternString("add_note"), NewBuiltinFuncVal("add_note", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "add_note() takes exactly one argument"))
			return NoneVal()
		}
		self := args[0]
		note := args[1]
		if !note.IsAnyString() {
			ctx.Raise(NewException(TypeErrorType, "add_note() argument must be str, not"+note.Type().Name))
			return NoneVal()
		}
		if !self.IsInstance() {
			ctx.Raise(NewException(TypeErrorType, "add_note() called on a non-exception object"))
			return NoneVal()
		}
		inst := self.AsInstance()
		notes, ok := inst.GetAttr(strNotes)
		if !ok || !notes.IsList() {
			notes = NewListVal()
			inst.SetAttr(strNotes, notes)
		}
		notes.AsList().Append(note)
		return NoneVal()
	}))
	BaseExceptionType.InvalidateVersion()
	ExceptionType = MustNewType("Exception", []*PyType{BaseExceptionType}, nil)
	TypeErrorType = MustNewType("TypeError", []*PyType{ExceptionType}, nil)
	ValueErrorType = MustNewType("ValueError", []*PyType{ExceptionType}, nil)
	UnicodeErrorType = MustNewType("UnicodeError", []*PyType{ValueErrorType}, nil)
	UnicodeDecodeErrorType = MustNewType("UnicodeDecodeError", []*PyType{UnicodeErrorType}, nil)
	UnicodeDecodeErrorType.Dict.Set(InternString("__str__"), NewBuiltinFuncVal("__str__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsInstance() {
			return NewStringVal("")
		}
		inst := args[0].AsInstance()
		enc := ""
		if v, ok := inst.GetAttr(InternString("encoding")); ok && v.IsAnyString() {
			enc = v.AsString()
		}
		reason := ""
		if v, ok := inst.GetAttr(InternString("reason")); ok && v.IsAnyString() {
			reason = v.AsString()
		}
		start := int64(0)
		if v, ok := inst.GetAttr(InternString("start")); ok && v.IsInt64() {
			start = v.AsInt64()
		}
		var objBytes []byte
		if v, ok := inst.GetAttr(InternString("object")); ok {
			if b, ok := bytesMethodArg(v); ok {
				objBytes = b
			}
		}
		var b byte
		if start >= 0 && int(start) < len(objBytes) {
			b = objBytes[start]
		}
		if enc == "" {
			enc = "ascii"
		}
		if reason == "" {
			reason = "ordinal not in range(128)"
		}
		return NewStringVal(fmt.Sprintf("'%s' codec can't decode byte 0x%02x in position %d: %s", enc, b, start, reason))
	}))
	UnicodeDecodeErrorType.InvalidateVersion()
	UnicodeEncodeErrorType = MustNewType("UnicodeEncodeError", []*PyType{UnicodeErrorType}, nil)
	UnicodeTranslateErrorType = MustNewType("UnicodeTranslateError", []*PyType{UnicodeErrorType}, nil)

	LookupErrorType = MustNewType("LookupError", []*PyType{ExceptionType}, nil)
	IndexErrorType = MustNewType("IndexError", []*PyType{LookupErrorType}, nil)
	KeyErrorType = MustNewType("KeyError", []*PyType{LookupErrorType}, nil)

	ArithmeticErrorType = MustNewType("ArithmeticError", []*PyType{ExceptionType}, nil)
	ZeroDivisionErrorType = MustNewType("ZeroDivisionError", []*PyType{ArithmeticErrorType}, nil)
	OverflowErrorType = MustNewType("OverflowError", []*PyType{ArithmeticErrorType}, nil)
	FloatingPointErrorType = MustNewType("FloatingPointError", []*PyType{ArithmeticErrorType}, nil)

	NameErrorType = MustNewType("NameError", []*PyType{ExceptionType}, nil)
	UnboundLocalErrorType = MustNewType("UnboundLocalError", []*PyType{NameErrorType}, nil)

	AttributeErrorType = MustNewType("AttributeError", []*PyType{ExceptionType}, nil)
	lazyArgsGetter := NewBuiltinFuncVal("args", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsInstance() {
			return NewTupleVal()
		}
		if argsVal, ok := ExceptionArgs(args[0].AsInstance()); ok {
			return argsVal
		}
		return NewTupleVal()
	})
	lazyArgsSetter := NewBuiltinFuncVal("args", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) >= 2 && args[0].IsInstance() {
			args[0].AsInstance().SetAttr(strArgs, args[1])
		}
		return NoneVal()
	})
	lazyArgsProp := NewPropertyVal(lazyArgsGetter, lazyArgsSetter, Value{})
	AttributeErrorType.Dict.Set(strArgs, lazyArgsProp)
	AttributeErrorType.InvalidateVersion()
	KeyErrorType.Dict.Set(strArgs, lazyArgsProp)
	KeyErrorType.InvalidateVersion()

	RuntimeErrorType = MustNewType("RuntimeError", []*PyType{ExceptionType}, nil)
	NotImplementedErrorType = MustNewType("NotImplementedError", []*PyType{RuntimeErrorType}, nil)
	RecursionErrorType = MustNewType("RecursionError", []*PyType{RuntimeErrorType}, nil)

	SyntaxErrorType = MustNewType("SyntaxError", []*PyType{ExceptionType}, nil)
	IncompleteInputErrorType = MustNewType("_IncompleteInputError", []*PyType{SyntaxErrorType}, nil)
	// CPython SyntaxError location attributes default to None on the class
	// so instances always expose them (code.InteractiveConsole reads them).
	for _, attr := range []string{"filename", "lineno", "offset", "text", "end_lineno", "end_offset", "msg", "print_file_and_line"} {
		SyntaxErrorType.Dict.Set(InternString(attr), NoneVal())
	}
	SyntaxErrorType.InvalidateVersion()
	IndentationErrorType = MustNewType("IndentationError", []*PyType{SyntaxErrorType}, nil)
	TabErrorType = MustNewType("TabError", []*PyType{IndentationErrorType}, nil)

	OSErrorType = MustNewType("OSError", []*PyType{ExceptionType}, nil)
	for _, attr := range []string{"errno", "strerror", "filename", "filename2"} {
		OSErrorType.Dict.Set(InternString(attr), NoneVal())
	}
	OSErrorType.Dict.Set(DunderInit, NewBuiltinFuncVal("OSError.__init__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) == 0 {
			return NoneVal()
		}
		if len(kwnames) > 0 {
			ctx.Raise(NewException(TypeErrorType, "OSError() takes no keyword arguments"))
			return NoneVal()
		}
		self := args[0]
		if !self.IsInstance() {
			return NoneVal()
		}
		inst := self.AsInstance()
		rest := args[1:]
		var argsVal Value
		errnoVal, strerrorVal := NoneVal(), NoneVal()
		filenameVal, filename2Val := NoneVal(), NoneVal()
		if len(rest) >= 2 && len(rest) <= 5 {
			errnoVal, strerrorVal = rest[0], rest[1]
			if len(rest) >= 3 {
				filenameVal = rest[2]
			}
			if len(rest) >= 5 {
				filename2Val = rest[4]
			}
			normalize := len(rest) == 2 ||
				(rest[2].ptr != nil && !rest[2].IsNone()) ||
				(len(rest) >= 5 && rest[4].ptr != nil && !rest[4].IsNone())
			if normalize {
				argsVal = NewTupleVal(rest[0], rest[1])
			} else {
				argsVal = NewTupleVal(rest...)
			}
		} else {
			argsVal = NewTupleVal(rest...)
		}
		inst.SetAttr(strArgs, argsVal)
		inst.SetAttr(InternString("errno"), errnoVal)
		inst.SetAttr(InternString("strerror"), strerrorVal)
		inst.SetAttr(InternString("filename"), filenameVal)
		inst.SetAttr(InternString("filename2"), filename2Val)
		inst.SetAttr(strTraceback, NoneVal())
		inst.SetAttr(strCause, NoneVal())
		inst.SetAttr(strContext, NoneVal())
		inst.SetAttr(strSuppressContext, BoolVal(false))
		return NoneVal()
	}))
	OSErrorType.Dict.Set(InternString("__str__"), NewBuiltinFuncVal("OSError.__str__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsInstance() {
			return NewStringVal("")
		}
		inst := args[0].AsInstance()
		errnoVal, hasErrno := inst.GetAttr(InternString("errno"))
		if !hasErrno || errnoVal.IsNone() {
			if argsVal, ok := ExceptionArgs(inst); ok && argsVal.IsTuple() {
				items := argsVal.AsTuple().Items
				if len(items) == 1 {
					return StrType.Slots.TpCall(ctx, TypeVal(StrType), []Value{items[0]}, nil)
				}
				if len(items) > 1 {
					return StrType.Slots.TpCall(ctx, TypeVal(StrType), []Value{argsVal}, nil)
				}
			}
			return NewStringVal("")
		}
		res := "[Errno " + PyStr(ctx, errnoVal) + "] "
		if se, ok := inst.GetAttr(InternString("strerror")); ok {
			res += PyStr(ctx, se)
		} else {
			res += "None"
		}
		if fn, ok := inst.GetAttr(InternString("filename")); ok && !fn.IsNone() {
			res += ": " + PyRepr(ctx, fn)
		}
		if fn2, ok := inst.GetAttr(InternString("filename2")); ok && !fn2.IsNone() {
			res += " -> " + PyRepr(ctx, fn2)
		}
		return NewStringVal(res)
	}))
	IOErrorType = OSErrorType
	EnvironmentErrorType = OSErrorType
	FileNotFoundErrorType = MustNewType("FileNotFoundError", []*PyType{OSErrorType}, nil)
	PermissionErrorType = MustNewType("PermissionError", []*PyType{OSErrorType}, nil)
	FileExistsErrorType = MustNewType("FileExistsError", []*PyType{OSErrorType}, nil)
	IsADirectoryErrorType = MustNewType("IsADirectoryError", []*PyType{OSErrorType}, nil)
	NotADirectoryErrorType = MustNewType("NotADirectoryError", []*PyType{OSErrorType}, nil)
	InterruptedErrorType = MustNewType("InterruptedError", []*PyType{OSErrorType}, nil)
	ProcessLookupErrorType = MustNewType("ProcessLookupError", []*PyType{OSErrorType}, nil)
	TimeoutErrorType = MustNewType("TimeoutError", []*PyType{OSErrorType}, nil)
	ConnectionErrorType = MustNewType("ConnectionError", []*PyType{OSErrorType}, nil)
	BrokenPipeErrorType = MustNewType("BrokenPipeError", []*PyType{ConnectionErrorType}, nil)
	ConnectionAbortedErrorType = MustNewType("ConnectionAbortedError", []*PyType{ConnectionErrorType}, nil)
	ConnectionRefusedErrorType = MustNewType("ConnectionRefusedError", []*PyType{ConnectionErrorType}, nil)
	ConnectionResetErrorType = MustNewType("ConnectionResetError", []*PyType{ConnectionErrorType}, nil)
	BlockingIOErrorType = MustNewType("BlockingIOError", []*PyType{OSErrorType}, nil)
	ChildProcessErrorType = MustNewType("ChildProcessError", []*PyType{OSErrorType}, nil)

	EOFErrorType = MustNewType("EOFError", []*PyType{ExceptionType}, nil)
	MemoryErrorType = MustNewType("MemoryError", []*PyType{ExceptionType}, nil)
	SystemErrorType = MustNewType("SystemError", []*PyType{ExceptionType}, nil)

	WarningType = MustNewType("Warning", []*PyType{ExceptionType}, nil)
	UserWarningType = MustNewType("UserWarning", []*PyType{WarningType}, nil)
	DeprecationWarningType = MustNewType("DeprecationWarning", []*PyType{WarningType}, nil)
	PendingDeprecationWarningType = MustNewType("PendingDeprecationWarning", []*PyType{WarningType}, nil)
	SyntaxWarningType = MustNewType("SyntaxWarning", []*PyType{WarningType}, nil)
	RuntimeWarningType = MustNewType("RuntimeWarning", []*PyType{WarningType}, nil)
	FutureWarningType = MustNewType("FutureWarning", []*PyType{WarningType}, nil)
	ImportWarningType = MustNewType("ImportWarning", []*PyType{WarningType}, nil)
	UnicodeWarningType = MustNewType("UnicodeWarning", []*PyType{WarningType}, nil)
	BytesWarningType = MustNewType("BytesWarning", []*PyType{WarningType}, nil)
	ResourceWarningType = MustNewType("ResourceWarning", []*PyType{WarningType}, nil)
	EncodingWarningType = MustNewType("EncodingWarning", []*PyType{WarningType}, nil)

	StopIterationType = MustNewType("StopIteration", []*PyType{ExceptionType}, nil)
	StopAsyncIterationType = MustNewType("StopAsyncIteration", []*PyType{ExceptionType}, nil)
	GeneratorExitType = MustNewType("GeneratorExit", []*PyType{BaseExceptionType}, nil)
	SystemExitType = MustNewType("SystemExit", []*PyType{BaseExceptionType}, nil)
	SystemExitType.Dict.Set(DunderInit, NewBuiltinFuncVal("__init__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 && args[0].IsInstance() {
			inst := args[0].AsInstance()
			rest := append([]Value(nil), args[1:]...)
			inst.SetAttr(strArgs, NewTupleVal(rest...))
			code := NoneVal()
			switch len(rest) {
			case 0:
			case 1:
				code = rest[0]
			default:
				code = NewTupleVal(rest...)
			}
			inst.SetAttr(strCode, code)
		}
		return NoneVal()
	}))
	SystemExitType.InvalidateVersion()
	KeyboardInterruptType = MustNewType("KeyboardInterrupt", []*PyType{BaseExceptionType}, nil)
	ImportErrorType = MustNewType("ImportError", []*PyType{ExceptionType}, nil)
	ImportErrorType.Dict.Set(InternString("name"), NoneVal())
	ImportErrorType.Dict.Set(InternString("path"), NoneVal())
	ImportErrorType.Dict.Set(InternString("msg"), NoneVal())
	ImportErrorType.Dict.Set(DunderInit, NewBuiltinFuncVal("__init__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 && args[0].IsInstance() {
			inst := args[0].AsInstance()
			posEnd := max(1, len(args)-len(kwnames))
			rest := append([]Value(nil), args[1:posEnd]...)
			inst.SetAttr(strArgs, NewTupleVal(rest...))
			if len(rest) == 1 {
				inst.SetAttr(strMsg, rest[0])
			} else {
				inst.SetAttr(strMsg, NoneVal())
			}
			nameVal := NoneVal()
			pathVal := NoneVal()
			for i, kw := range kwnames {
				v := args[posEnd+i]
				switch {
				case kw.StringEquals("name"):
					nameVal = v
				case kw.StringEquals("path"):
					pathVal = v
				default:
					ctx.Raise(NewException(TypeErrorType, "ImportError() got an unexpected keyword argument '"+kw.String()+"'"))
					return NoneVal()
				}
			}
			inst.SetAttr(strAttrName, nameVal)
			inst.SetAttr(strPath, pathVal)
		}
		return NoneVal()
	}))
	ImportErrorType.InvalidateVersion()
	ModuleNotFoundErrorType = MustNewType("ModuleNotFoundError", []*PyType{ImportErrorType}, nil)
	BufferErrorType = MustNewType("BufferError", []*PyType{ExceptionType}, nil)
	ReferenceErrorType = MustNewType("ReferenceError", []*PyType{ExceptionType}, nil)
	AssertionErrorType = MustNewType("AssertionError", []*PyType{ExceptionType}, nil)
	BaseExceptionGroupType = MustNewType("BaseExceptionGroup", []*PyType{BaseExceptionType}, nil)
	ExceptionGroupType = MustNewType("ExceptionGroup", []*PyType{BaseExceptionGroupType, ExceptionType}, nil)
	egCall := func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		cls := ExceptionGroupType
		if callable.IsType() {
			cls = callable.AsType()
		}
		if len(args) < 2 {
			ctx.Raise(NewTypeError("ExceptionGroup requires a message and a sequence of exceptions"))
			return NoneVal()
		}
		if !args[0].IsAnyString() {
			ctx.Raise(NewTypeError("argument 1 must be str"))
			return NoneVal()
		}
		msg := args[0].AsString()
		var excs []Value
		switch {
		case args[1].IsList():
			excs = append(excs, args[1].AsList().Items...)
		case args[1].IsTuple():
			excs = append(excs, args[1].AsTuple().Items...)
		default:
			ctx.Raise(NewTypeError("second argument (exceptions) must be a sequence"))
			return NoneVal()
		}
		if len(excs) == 0 {
			ctx.Raise(NewValueError("second argument (exceptions) must be a non-empty sequence"))
			return NoneVal()
		}
		allException := true
		for _, e := range excs {
			if e.HeaderPtr() == nil || e.Type() == nil || !IsSubclass(e.Type(), BaseExceptionType) {
				ctx.Raise(NewValueError("Item in exceptions is not a BaseException"))
				return NoneVal()
			}
			if !IsSubclass(e.Type(), ExceptionType) {
				allException = false
			}
		}
		if IsSubclass(cls, ExceptionGroupType) && !allException {
			ctx.Raise(NewTypeError("Cannot nest BaseExceptions in an ExceptionGroup"))
			return NoneVal()
		}
		if cls == BaseExceptionGroupType && allException {
			cls = ExceptionGroupType
		}
		return NewExceptionGroupVal(cls, msg, excs)
	}
	BaseExceptionGroupType.Slots.TpCall = egCall
	ExceptionGroupType.Slots.TpCall = egCall

	egMakePred := func(ctx *ExecContext, cond Value) (func(Value) (bool, bool), bool) {
		if cond.IsType() {
			tp := cond.AsType()
			if !IsSubclass(tp, BaseExceptionType) {
				ctx.Raise(NewTypeError("expected a BaseException subclass"))
				return nil, false
			}
			return func(exc Value) (bool, bool) {
				return exc.HeaderPtr() != nil && exc.Type() != nil && IsSubclass(exc.Type(), tp), true
			}, true
		}
		if cond.IsTuple() {
			items := cond.AsTuple().Items
			tps := make([]*PyType, len(items))
			for i, it := range items {
				if !it.IsType() || !IsSubclass(it.AsType(), BaseExceptionType) {
					ctx.Raise(NewTypeError("expected a tuple of BaseException subclasses"))
					return nil, false
				}
				tps[i] = it.AsType()
			}
			return func(exc Value) (bool, bool) {
				if exc.HeaderPtr() == nil || exc.Type() == nil {
					return false, true
				}
				et := exc.Type()
				for _, tp := range tps {
					if IsSubclass(et, tp) {
						return true, true
					}
				}
				return false, true
			}, true
		}
		if IsCallable(cond) {
			return func(exc Value) (bool, bool) {
				res := ctx.Call(cond, []Value{exc}, nil)
				if ctx != nil && ctx.HasException() {
					return false, false
				}
				return res.IsTruthy(), true
			}, true
		}
		ctx.Raise(NewTypeError("expected an exception type, tuple of exception types, or callable"))
		return nil, false
	}

	BaseExceptionGroupType.Dict.Set(InternString("message"), NewPropertyVal(
		NewBuiltinFuncVal("BaseExceptionGroup.message", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 1 || !args[0].IsExceptionGroup() {
				return NewStringVal("")
			}
			return NewStringVal(args[0].AsExceptionGroup().Message)
		}),
		NoneVal(),
		NoneVal(),
	))
	BaseExceptionGroupType.Dict.Set(InternString("exceptions"), NewPropertyVal(
		NewBuiltinFuncVal("BaseExceptionGroup.exceptions", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 1 || !args[0].IsExceptionGroup() {
				return NewTupleVal()
			}
			return NewTupleVal(args[0].AsExceptionGroup().Exceptions...)
		}),
		NoneVal(),
		NoneVal(),
	))
	BaseExceptionGroupType.Dict.Set(InternString("args"), NewPropertyVal(
		NewBuiltinFuncVal("BaseExceptionGroup.args", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 1 || !args[0].IsExceptionGroup() {
				return NewTupleVal()
			}
			eg := args[0].AsExceptionGroup()
			return NewTupleVal(NewStringVal(eg.Message), NewTupleVal(eg.Exceptions...))
		}),
		NoneVal(),
		NoneVal(),
	))
	BaseExceptionGroupType.Dict.Set(InternString("split"), NewBuiltinFuncVal("split", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsExceptionGroup() {
			ctx.Raise(NewTypeError("split() takes exactly 1 argument"))
			return NoneVal()
		}
		pred, ok := egMakePred(ctx, args[1])
		if !ok {
			return NoneVal()
		}
		m, r := args[0].AsExceptionGroup().SplitFunc(pred)
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		return NewTupleVal(m, r)
	}))
	BaseExceptionGroupType.Dict.Set(InternString("subgroup"), NewBuiltinFuncVal("subgroup", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsExceptionGroup() {
			ctx.Raise(NewTypeError("subgroup() takes exactly 1 argument"))
			return NoneVal()
		}
		pred, ok := egMakePred(ctx, args[1])
		if !ok {
			return NoneVal()
		}
		m, _ := args[0].AsExceptionGroup().SplitFunc(pred)
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		return m
	}))
	BaseExceptionGroupType.Dict.Set(InternString("__str__"), NewBuiltinFuncVal("__str__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsExceptionGroup() {
			return NewStringVal("")
		}
		eg := args[0].AsExceptionGroup()
		n := len(eg.Exceptions)
		suffix := "s"
		if n == 1 {
			suffix = ""
		}
		return NewStringVal(fmt.Sprintf("%s (%d sub-exception%s)", eg.Message, n, suffix))
	}))
	BaseExceptionGroupType.Dict.Set(InternString("__repr__"), NewBuiltinFuncVal("__repr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsExceptionGroup() {
			return NewStringVal("ExceptionGroup('', [])")
		}
		eg := args[0].AsExceptionGroup()
		var sb strings.Builder
		sb.WriteString(eg.Header.Type.Name)
		sb.WriteByte('(')
		sb.WriteString(PyRepr(ctx, NewStringVal(eg.Message)))
		sb.WriteString(", [")
		for i, e := range eg.Exceptions {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(PyRepr(ctx, e))
		}
		sb.WriteString("])")
		return NewStringVal(sb.String())
	}))
	BaseExceptionGroupType.InvalidateVersion()
	ExceptionGroupType.InvalidateVersion()

	// Set Type
	SetType = MustNewType("set", []*PyType{ObjectType}, nil)
	SetType.Dict.Set(InternString("__hash__"), NoneVal())
	SetType.Slots.SqLen = func(ctx *ExecContext, o Value) int64 {
		if o.IsSet() {
			return int64(o.AsSet().Len())
		}
		return 0
	}
	SetType.Slots.TpIter = func(ctx *ExecContext, o Value) Value {
		return NewIterVal(o)
	}

	setNewBuiltin := NewBuiltinFuncVal("set.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		cls := SetType
		if len(args) > 0 && args[0].IsType() {
			cls = args[0].AsType()
		}
		s := NewSetVal().AsSet()
		s.Header.Type = cls
		return Value{num: 0, ptr: &s.Header}
	})
	SetType.Dict.Set(DunderNew, setNewBuiltin)
	SetType.dunderNew = setNewBuiltin

	setInitBuiltin := NewBuiltinFuncVal("set.__init__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) == 0 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__init__' of 'set' object needs an argument"))
			return NoneVal()
		}
		self := args[0]
		if !self.IsSet() || self.AsSet().isFrozen() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__init__' for 'set' objects doesn't apply to a '"+self.Type().Name+"' object"))
			return NoneVal()
		}
		if len(kwnames) > 0 {
			ctx.Raise(NewException(TypeErrorType, "set() takes no keyword arguments"))
			return NoneVal()
		}
		if len(args) > 2 {
			ctx.Raise(NewException(TypeErrorType, fmt.Sprintf("set expected at most 1 argument, got %d", len(args)-1)))
			return NoneVal()
		}
		s := self.AsSet()
		s.Clear()
		if len(args) == 2 {
			items := ExtractIterableItems(ctx, args[1])
			if ctx != nil && ctx.HasException() {
				return NoneVal()
			}
			for _, item := range items {
				if exc, ok := s.AddChecked(item); !ok {
					ctx.Raise(exc)
					return NoneVal()
				}
			}
		}
		return NoneVal()
	})
	SetType.Dict.Set(DunderInit, setInitBuiltin)

	SetType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) == 0 {
			return NewSetVal()
		}
		arg := args[0]
		switch {
		case arg.IsList():
			return NewSetVal(arg.AsList().Items...)
		case arg.IsTuple():
			return NewSetVal(arg.AsTuple().Items...)
		case arg.IsSet():
			return SetVal(arg.AsSet().CopyWithType(SetType))
		case arg.IsDict():
			return NewSetFromDict(arg.AsDict())
		}
		items := ExtractIterableItems(ctx, arg)
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		return NewSetVal(items...)
	}

	rejectFrozenSetMutator := func(ctx *ExecContext, self Value, method string) bool {
		if !self.IsSet() || self.AsSet().isFrozen() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '"+method+"' for 'set' objects doesn't apply to a '"+self.Type().Name+"' object"))
			return true
		}
		return false
	}

	SetType.Dict.Set(InternString("add"), NewBuiltinFuncVal("add", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "add() takes exactly 1 argument"))
			return NoneVal()
		}
		if rejectFrozenSetMutator(ctx, args[0], "add") {
			return NoneVal()
		}
		if exc, ok := args[0].AsSet().AddChecked(args[1]); !ok {
			ctx.Raise(exc)
			return NoneVal()
		}
		return NoneVal()
	}))

	SetType.Dict.Set(InternString("remove"), NewBuiltinFuncVal("remove", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "remove() takes exactly 1 argument"))
			return NoneVal()
		}
		if rejectFrozenSetMutator(ctx, args[0], "remove") {
			return NoneVal()
		}
		if !args[0].AsSet().Remove(args[1]) {
			ctx.Raise(NewException(KeyErrorType, fmt.Sprintf("%v", args[1])))
			return NoneVal()
		}
		return NoneVal()
	}))

	SetType.Dict.Set(InternString("discard"), NewBuiltinFuncVal("discard", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "discard() takes exactly 1 argument"))
			return NoneVal()
		}
		if rejectFrozenSetMutator(ctx, args[0], "discard") {
			return NoneVal()
		}
		args[0].AsSet().Discard(args[1])
		return NoneVal()
	}))

	SetType.Dict.Set(InternString("clear"), NewBuiltinFuncVal("clear", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'clear' of 'set' object needs an argument"))
			return NoneVal()
		}
		if rejectFrozenSetMutator(ctx, args[0], "clear") {
			return NoneVal()
		}
		args[0].AsSet().Clear()
		return NoneVal()
	}))

	SetType.Dict.Set(InternString("pop"), NewBuiltinFuncVal("pop", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'pop' of 'set' object needs an argument"))
			return NoneVal()
		}
		if rejectFrozenSetMutator(ctx, args[0], "pop") {
			return NoneVal()
		}
		v, ok := args[0].AsSet().Pop()
		if !ok {
			ctx.Raise(NewException(KeyErrorType, "'pop from an empty set'"))
			return NoneVal()
		}
		return v
	}))

	SetType.Dict.Set(InternString("copy"), NewBuiltinFuncVal("copy", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'copy' of 'set' object needs an argument"))
			return NoneVal()
		}
		if args[0].IsSet() {
			return SetVal(args[0].AsSet().Copy())
		}
		return NewSetVal()
	}))

	SetType.Dict.Set(InternString("update"), NewBuiltinFuncVal("update", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'update' of 'set' object needs an argument"))
			return NoneVal()
		}
		if rejectFrozenSetMutator(ctx, args[0], "update") {
			return NoneVal()
		}
		s := args[0].AsSet()
		for _, other := range args[1:] {
			if other.IsSet() {
				s.UpdateFromSet(other.AsSet())
				continue
			}
			items := ExtractIterableItems(ctx, other)
			if ctx != nil && ctx.HasException() {
				return NoneVal()
			}
			for _, it := range items {
				if exc, ok := s.AddChecked(it); !ok {
					ctx.Raise(exc)
					return NoneVal()
				}
			}
		}
		return NoneVal()
	}))

	SetType.Dict.Set(InternString("intersection_update"), NewBuiltinFuncVal("intersection_update", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'intersection_update' of 'set' object needs an argument"))
			return NoneVal()
		}
		if rejectFrozenSetMutator(ctx, args[0], "intersection_update") {
			return NoneVal()
		}
		s := args[0].AsSet()
		for _, other := range args[1:] {
			if other.IsSet() {
				s.IntersectionUpdateFromSet(other.AsSet())
				continue
			}
			items := ExtractIterableItems(ctx, other)
			if ctx != nil && ctx.HasException() {
				return NoneVal()
			}
			otherSet := NewSetVal(items...).AsSet()
			s.IntersectionUpdateFromSet(otherSet)
		}
		return NoneVal()
	}))

	SetType.Dict.Set(InternString("difference_update"), NewBuiltinFuncVal("difference_update", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'difference_update' of 'set' object needs an argument"))
			return NoneVal()
		}
		if rejectFrozenSetMutator(ctx, args[0], "difference_update") {
			return NoneVal()
		}
		s := args[0].AsSet()
		for _, other := range args[1:] {
			if other.IsSet() {
				s.DifferenceUpdateFromSet(other.AsSet())
				continue
			}
			items := ExtractIterableItems(ctx, other)
			if ctx != nil && ctx.HasException() {
				return NoneVal()
			}
			for _, it := range items {
				s.Discard(it)
			}
		}
		return NoneVal()
	}))

	SetType.Dict.Set(InternString("symmetric_difference_update"), NewBuiltinFuncVal("symmetric_difference_update", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'symmetric_difference_update' of 'set' object needs an argument"))
			return NoneVal()
		}
		if rejectFrozenSetMutator(ctx, args[0], "symmetric_difference_update") {
			return NoneVal()
		}
		s := args[0].AsSet()
		if args[1].IsSet() {
			s.SymmetricDifferenceUpdateFromSet(args[1].AsSet())
			return NoneVal()
		}
		items := ExtractIterableItems(ctx, args[1])
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		otherSet := NewSetVal(items...).AsSet()
		s.SymmetricDifferenceUpdateFromSet(otherSet)
		return NoneVal()
	}))

	SetType.Dict.Set(InternString("union"), NewBuiltinFuncVal("union", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'union' of 'set' object needs an argument"))
			return NoneVal()
		}
		if !args[0].IsSet() {
			return NewSetVal()
		}
		s := args[0].AsSet()
		if len(args) == 1 {
			return SetVal(s.Copy())
		}
		if len(args) == 2 && args[1].IsSet() {
			return s.Union(args[1].AsSet())
		}
		resSet := s.Copy()
		for _, other := range args[1:] {
			if other.IsSet() {
				resSet.UpdateFromSet(other.AsSet())
				continue
			}
			items := ExtractIterableItems(ctx, other)
			if ctx != nil && ctx.HasException() {
				return NoneVal()
			}
			for _, it := range items {
				resSet.Add(it)
			}
		}
		return SetVal(resSet)
	}))

	SetType.Dict.Set(InternString("intersection"), NewBuiltinFuncVal("intersection", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsSet() {
			return NewSetVal()
		}
		if len(args) == 1 {
			return SetVal(args[0].AsSet().Copy())
		}
		cur := args[0].AsSet()
		for _, other := range args[1:] {
			if other.IsSet() {
				cur = cur.Intersection(other.AsSet()).AsSet()
				continue
			}
			items := ExtractIterableItems(ctx, other)
			if ctx != nil && ctx.HasException() {
				return NoneVal()
			}
			otherSet := NewSetVal(items...).AsSet()
			cur = cur.Intersection(otherSet).AsSet()
		}
		return SetVal(cur)
	}))

	SetType.Dict.Set(InternString("difference"), NewBuiltinFuncVal("difference", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsSet() {
			return NewSetVal()
		}
		if len(args) == 1 {
			return SetVal(args[0].AsSet().Copy())
		}
		cur := args[0].AsSet()
		for _, other := range args[1:] {
			if other.IsSet() {
				cur = cur.Difference(other.AsSet()).AsSet()
				continue
			}
			items := ExtractIterableItems(ctx, other)
			if ctx != nil && ctx.HasException() {
				return NoneVal()
			}
			otherSet := NewSetVal(items...).AsSet()
			cur = cur.Difference(otherSet).AsSet()
		}
		return SetVal(cur)
	}))

	SetType.Dict.Set(InternString("symmetric_difference"), NewBuiltinFuncVal("symmetric_difference", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsSet() {
			return NewSetVal()
		}
		if args[1].IsSet() {
			return args[0].AsSet().SymmetricDifference(args[1].AsSet())
		}
		items := ExtractIterableItems(ctx, args[1])
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		otherSet := NewSetVal(items...).AsSet()
		return args[0].AsSet().SymmetricDifference(otherSet)
	}))

	SetType.Dict.Set(InternString("issubset"), NewBuiltinFuncVal("issubset", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsSet() {
			return BoolVal(false)
		}
		if args[1].IsSet() {
			return BoolVal(args[0].AsSet().IsSubset(args[1].AsSet()))
		}
		items := ExtractIterableItems(ctx, args[1])
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		otherSet := NewSetVal(items...).AsSet()
		return BoolVal(args[0].AsSet().IsSubset(otherSet))
	}))

	SetType.Dict.Set(InternString("issuperset"), NewBuiltinFuncVal("issuperset", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsSet() {
			return BoolVal(false)
		}
		if args[1].IsSet() {
			return BoolVal(args[0].AsSet().IsSuperset(args[1].AsSet()))
		}
		items := ExtractIterableItems(ctx, args[1])
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		s := args[0].AsSet()
		for _, it := range items {
			if !s.Contains(it) {
				return BoolVal(false)
			}
		}
		return BoolVal(true)
	}))

	SetType.Dict.Set(InternString("isdisjoint"), NewBuiltinFuncVal("isdisjoint", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsSet() {
			return BoolVal(true)
		}
		s := args[0].AsSet()
		if args[1].IsSet() {
			return BoolVal(s.IsDisjoint(args[1].AsSet()))
		}
		items := ExtractIterableItems(ctx, args[1])
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		return BoolVal(!slices.ContainsFunc(items, s.Contains))
	}))

	SetType.Dict.Set(InternString("__contains__"), NewBuiltinFuncVal("__contains__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsSet() {
			return BoolVal(false)
		}
		return BoolVal(args[0].AsSet().Contains(args[1]))
	}))

	SetType.Dict.Set(InternString("__len__"), NewBuiltinFuncVal("__len__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsSet() {
			return Int64Val(0)
		}
		return Int64Val(int64(args[0].AsSet().Len()))
	}))

	SetType.Dict.Set(InternString("__iter__"), NewBuiltinFuncVal("__iter__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsSet() {
			return NewIterVal(NoneVal())
		}
		return SetType.Slots.TpIter(ctx, args[0])
	}))

	setInPlaceDunder := func(name string, fn func(*PySet, *PySet)) Value {
		return NewBuiltinFuncVal(name, func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 2 {
				ctx.Raise(NewException(TypeErrorType, "descriptor '"+name+"' of 'set' object needs an argument"))
				return NoneVal()
			}
			if rejectFrozenSetMutator(ctx, args[0], name) {
				return NoneVal()
			}
			if !args[1].IsSet() {
				return NotImplementedVal()
			}
			fn(args[0].AsSet(), args[1].AsSet())
			return args[0]
		})
	}
	SetType.Dict.Set(DunderIOr, setInPlaceDunder("__ior__", (*PySet).UpdateFromSet))
	SetType.Dict.Set(DunderIAnd, setInPlaceDunder("__iand__", (*PySet).IntersectionUpdateFromSet))
	SetType.Dict.Set(DunderISub, setInPlaceDunder("__isub__", (*PySet).DifferenceUpdateFromSet))
	SetType.Dict.Set(DunderIXor, setInPlaceDunder("__ixor__", (*PySet).SymmetricDifferenceUpdateFromSet))

	setBinDunder := func(name string, op func(*PySet, *PySet) Value, reverse bool) Value {
		return NewBuiltinFuncVal(name, func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 2 || !args[0].IsSet() || !args[1].IsSet() {
				return NotImplementedVal()
			}
			if reverse {
				return op(args[1].AsSet(), args[0].AsSet())
			}
			return op(args[0].AsSet(), args[1].AsSet())
		})
	}
	setCmpDunder := func(name string, op uint8) Value {
		return NewBuiltinFuncVal(name, func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 2 || !args[0].IsSet() || !args[1].IsSet() {
				return NotImplementedVal()
			}
			sa, sb := args[0].AsSet(), args[1].AsSet()
			switch op {
			case CmpEQ:
				return BoolVal(sa.Len() == sb.Len() && sa.IsSubset(sb))
			case CmpNEQ:
				return BoolVal(sa.Len() != sb.Len() || !sa.IsSubset(sb))
			case CmpLTE:
				return BoolVal(sa.IsSubset(sb))
			case CmpLT:
				return BoolVal(sa.Len() < sb.Len() && sa.IsSubset(sb))
			case CmpGTE:
				return BoolVal(sb.IsSubset(sa))
			case CmpGT:
				return BoolVal(sa.Len() > sb.Len() && sb.IsSubset(sa))
			}
			return NotImplementedVal()
		})
	}
	installSetOperatorDunders := func(t *PyType) {
		t.Dict.Set(InternString("__or__"), setBinDunder("__or__", (*PySet).Union, false))
		t.Dict.Set(InternString("__and__"), setBinDunder("__and__", (*PySet).Intersection, false))
		t.Dict.Set(DunderSub, setBinDunder("__sub__", (*PySet).Difference, false))
		t.Dict.Set(InternString("__xor__"), setBinDunder("__xor__", (*PySet).SymmetricDifference, false))
		t.Dict.Set(DunderROr, setBinDunder("__ror__", (*PySet).Union, true))
		t.Dict.Set(DunderRAnd, setBinDunder("__rand__", (*PySet).Intersection, true))
		t.Dict.Set(DunderRSub, setBinDunder("__rsub__", (*PySet).Difference, true))
		t.Dict.Set(DunderRXor, setBinDunder("__rxor__", (*PySet).SymmetricDifference, true))
		t.Dict.Set(DunderEq, setCmpDunder("__eq__", CmpEQ))
		t.Dict.Set(DunderNe, setCmpDunder("__ne__", CmpNEQ))
		t.Dict.Set(DunderLt, setCmpDunder("__lt__", CmpLT))
		t.Dict.Set(DunderLe, setCmpDunder("__le__", CmpLTE))
		t.Dict.Set(DunderGt, setCmpDunder("__gt__", CmpGT))
		t.Dict.Set(DunderGe, setCmpDunder("__ge__", CmpGTE))
	}
	installSetOperatorDunders(SetType)

	// FrozenSet Type
	FrozenSetType = MustNewType("frozenset", []*PyType{ObjectType}, nil)
	emptyFrozenSetSingleton = &PySet{
		Header: ObjectHeader{
			Kind: KindSet,
			Type: FrozenSetType,
		},
	}
	FrozenSetType.Slots.SqLen = SetType.Slots.SqLen
	FrozenSetType.Slots.TpIter = SetType.Slots.TpIter

	buildFrozenSet := func(ctx *ExecContext, cls *PyType, args []Value, kwnames []Value) Value {
		if cls == FrozenSetType && len(kwnames) > 0 {
			ctx.Raise(NewException(TypeErrorType, "frozenset() takes no keyword arguments"))
			return NoneVal()
		}
		posLen := len(args) - len(kwnames)
		if posLen > 1 {
			ctx.Raise(NewException(TypeErrorType, fmt.Sprintf("frozenset expected at most 1 argument, got %d", posLen)))
			return NoneVal()
		}
		if posLen == 0 {
			if cls == FrozenSetType {
				return emptyFrozenSetVal()
			}
			return Value{ptr: &newEmptySetFor(cls).Header}
		}
		arg := args[0]
		if cls == FrozenSetType {
			if arg.IsSet() && arg.Type() == FrozenSetType {
				return arg
			}
			switch {
			case arg.IsSet():
				if arg.AsSet().Len() == 0 {
					return emptyFrozenSetVal()
				}
				return SetVal(arg.AsSet().CopyWithType(FrozenSetType))
			case arg.IsList():
				v, _ := NewFrozenSetValChecked(ctx, FrozenSetType, arg.AsList().Items...)
				return v
			case arg.IsTuple():
				v, _ := NewFrozenSetValChecked(ctx, FrozenSetType, arg.AsTuple().Items...)
				return v
			case arg.IsDict():
				return NewFrozenSetFromDict(arg.AsDict())
			}
			items := ExtractIterableItems(ctx, arg)
			if ctx != nil && ctx.HasException() {
				return NoneVal()
			}
			v, _ := NewFrozenSetValChecked(ctx, FrozenSetType, items...)
			return v
		}
		// Subclass: always construct a fresh instance with Header.Type == cls.
		switch {
		case arg.IsSet():
			return SetVal(arg.AsSet().CopyWithType(cls))
		case arg.IsList():
			v, _ := NewFrozenSetValChecked(ctx, cls, arg.AsList().Items...)
			return v
		case arg.IsTuple():
			v, _ := NewFrozenSetValChecked(ctx, cls, arg.AsTuple().Items...)
			return v
		case arg.IsDict():
			s := NewFrozenSetFromDict(arg.AsDict()).AsSet()
			return SetVal(s.CopyWithType(cls))
		}
		items := ExtractIterableItems(ctx, arg)
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		v, _ := NewFrozenSetValChecked(ctx, cls, items...)
		return v
	}

	frozenSetNewBuiltin := NewBuiltinFuncVal("frozenset.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		cls := FrozenSetType
		var rest []Value
		if len(args) > 0 && args[0].IsType() {
			cls = args[0].AsType()
			rest = args[1:]
		}
		return buildFrozenSet(ctx, cls, rest, kwnames)
	})
	FrozenSetType.Dict.Set(DunderNew, frozenSetNewBuiltin)
	FrozenSetType.dunderNew = frozenSetNewBuiltin
	FrozenSetType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		return buildFrozenSet(ctx, FrozenSetType, args, kwnames)
	}

	frozenSetHashBuiltin = NewBuiltinFuncVal("frozenset.__hash__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsSet() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__hash__' of 'frozenset' object needs an argument"))
			return NoneVal()
		}
		return Int64Val(int64(hashFrozenSet(args[0].AsSet())))
	})
	FrozenSetType.Dict.Set(InternString("__hash__"), frozenSetHashBuiltin)
	FrozenSetType.dunderHash = frozenSetHashBuiltin

	FrozenSetType.Dict.Set(InternString("copy"), NewBuiltinFuncVal("copy", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'copy' of 'frozenset' object needs an argument"))
			return NoneVal()
		}
		if args[0].IsSet() {
			if args[0].Type() == FrozenSetType {
				return args[0]
			}
			if args[0].AsSet().Len() == 0 {
				return emptyFrozenSetVal()
			}
			return SetVal(args[0].AsSet().CopyWithType(FrozenSetType))
		}
		return emptyFrozenSetVal()
	}))

	FrozenSetType.Dict.Set(InternString("union"), NewBuiltinFuncVal("union", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'union' of 'frozenset' object needs an argument"))
			return NoneVal()
		}
		if !args[0].IsSet() {
			return emptyFrozenSetVal()
		}
		s := args[0].AsSet()
		if len(args) == 1 {
			if args[0].Type() == FrozenSetType {
				return args[0]
			}
			if s.Len() == 0 {
				return emptyFrozenSetVal()
			}
			return SetVal(s.CopyWithType(FrozenSetType))
		}
		if len(args) == 2 && args[1].IsSet() {
			return s.Union(args[1].AsSet())
		}
		resSet := s.CopyWithType(FrozenSetType)
		for _, other := range args[1:] {
			if other.IsSet() {
				resSet.UpdateFromSet(other.AsSet())
				continue
			}
			items := ExtractIterableItems(ctx, other)
			if ctx != nil && ctx.HasException() {
				return NoneVal()
			}
			for _, it := range items {
				if exc, ok := resSet.AddChecked(it); !ok {
					ctx.Raise(exc)
					return NoneVal()
				}
			}
		}
		if resSet.Len() == 0 {
			return emptyFrozenSetVal()
		}
		return SetVal(resSet)
	}))

	FrozenSetType.Dict.Set(InternString("intersection"), NewBuiltinFuncVal("intersection", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsSet() {
			return emptyFrozenSetVal()
		}
		if len(args) == 1 {
			if args[0].Type() == FrozenSetType {
				return args[0]
			}
			if args[0].AsSet().Len() == 0 {
				return emptyFrozenSetVal()
			}
			return SetVal(args[0].AsSet().CopyWithType(FrozenSetType))
		}
		cur := args[0].AsSet()
		for _, other := range args[1:] {
			if other.IsSet() {
				cur = cur.Intersection(other.AsSet()).AsSet()
				continue
			}
			items := ExtractIterableItems(ctx, other)
			if ctx != nil && ctx.HasException() {
				return NoneVal()
			}
			otherSet := NewSetVal(items...).AsSet()
			cur = cur.Intersection(otherSet).AsSet()
		}
		if cur.Len() == 0 {
			return emptyFrozenSetVal()
		}
		return SetVal(cur)
	}))

	FrozenSetType.Dict.Set(InternString("difference"), NewBuiltinFuncVal("difference", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsSet() {
			return emptyFrozenSetVal()
		}
		if len(args) == 1 {
			if args[0].Type() == FrozenSetType {
				return args[0]
			}
			if args[0].AsSet().Len() == 0 {
				return emptyFrozenSetVal()
			}
			return SetVal(args[0].AsSet().CopyWithType(FrozenSetType))
		}
		cur := args[0].AsSet()
		for _, other := range args[1:] {
			if other.IsSet() {
				cur = cur.Difference(other.AsSet()).AsSet()
				continue
			}
			items := ExtractIterableItems(ctx, other)
			if ctx != nil && ctx.HasException() {
				return NoneVal()
			}
			otherSet := NewSetVal(items...).AsSet()
			cur = cur.Difference(otherSet).AsSet()
		}
		if cur.Len() == 0 {
			return emptyFrozenSetVal()
		}
		return SetVal(cur)
	}))

	FrozenSetType.Dict.Set(InternString("symmetric_difference"), NewBuiltinFuncVal("symmetric_difference", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsSet() {
			return emptyFrozenSetVal()
		}
		if args[1].IsSet() {
			return args[0].AsSet().SymmetricDifference(args[1].AsSet())
		}
		items := ExtractIterableItems(ctx, args[1])
		if ctx != nil && ctx.HasException() {
			return NoneVal()
		}
		otherSet := NewSetVal(items...).AsSet()
		return args[0].AsSet().SymmetricDifference(otherSet)
	}))

	for _, sharedName := range []string{"issubset", "issuperset", "isdisjoint", "__contains__", "__len__", "__iter__"} {
		if fn, ok := SetType.Dict.Get(InternString(sharedName)); ok {
			FrozenSetType.Dict.Set(InternString(sharedName), fn)
		}
	}
	FrozenSetType.Dict.Set(InternString("__reduce__"), NewBuiltinFuncVal("__reduce__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsSet() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__reduce__' of 'frozenset' object needs an argument"))
			return NoneVal()
		}
		items := args[0].AsSet().Items()
		return NewTupleVal(TypeVal(args[0].Type()), NewTupleVal(NewListVal(items...)), NoneVal())
	}))
	installSetOperatorDunders(FrozenSetType)

	// PEP 695 Type Parameter types
	TypeVarType = MustNewType("TypeVar", []*PyType{ObjectType}, nil)
	TypeVarType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		name := ""
		bound := NoneVal()
		if len(args) > 0 {
			name = args[0].AsString()
		}
		if len(args) > 1 {
			bound = args[1]
		}
		return NewTypeVarVal(name, bound)
	}
	TypeVarTupleType = MustNewType("TypeVarTuple", []*PyType{ObjectType}, nil)
	TypeVarTupleType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		name := ""
		if len(args) > 0 {
			name = args[0].AsString()
		}
		return NewTypeVarTupleVal(name)
	}
	ParamSpecType = MustNewType("ParamSpec", []*PyType{ObjectType}, nil)
	ParamSpecType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		name := ""
		if len(args) > 0 {
			name = args[0].AsString()
		}
		return NewParamSpecVal(name)
	}
	TypeAliasTypeType = MustNewType("TypeAliasType", []*PyType{ObjectType}, nil)
	TypeAliasTypeType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		name := ""
		var targetVal Value
		var typeParams []Value
		if len(args) > 0 {
			name = args[0].AsString()
		}
		if len(args) > 1 {
			targetVal = args[1]
		}
		if len(args) > 2 && args[2].IsTuple() {
			typeParams = args[2].AsTuple().Items
		}
		return NewTypeAliasTypeVal(name, targetVal, typeParams)
	}

	// Binary Types and Slice Type
	BytesType = MustNewType("bytes", []*PyType{ObjectType}, nil)
	initPrimRootShape(BytesType)
	BytesType.Slots.SqLen = bytesSqLen
	BytesType.Slots.SqItem = bytesMpSubscript
	BytesType.Slots.MpSubscript = bytesMpSubscript
	BytesType.Slots.TpAsBuffer = bytesTpAsBuffer
	BytesType.Slots.NbAdd = bytesNbAdd
	BytesType.Slots.NbMul = bytesNbMul
	BytesType.Slots.TpCall = bytesTpCall
	BytesType.Slots.TpRichCompare = bytesRichCompare
	BytesType.Slots.TpIter = func(ctx *ExecContext, o Value) Value { return NewIterVal(o) }
	BytesType.Dict.Set(DunderLen, NewBuiltinFuncVal("bytes.__len__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return raiseTypeError(ctx, "descriptor '__len__' of 'bytes' object needs an argument")
		}
		if args[0].ptr == nil || (args[0].ptr.Kind != KindBytes && (args[0].ptr.Kind != KindInstance || len(args[0].AsInstance().Slots) == 0 || !args[0].AsInstance().Slots[0].IsBytes())) {
			return raiseTypeError(ctx, "descriptor '__len__' for 'bytes' objects doesn't apply to a '"+args[0].Type().Name+"' object")
		}
		return Int64Val(bytesSqLen(ctx, args[0]))
	}))
	BytesType.Dict.Set(DunderIter, NewBuiltinFuncVal("__iter__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__iter__' of 'bytes' object needs an argument"))
			return NoneVal()
		}
		return NewIterVal(args[0])
	}))

	bytesNewBuiltin := NewBuiltinFuncVal("bytes.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		var res Value
		if len(args) == 2 && len(kwnames) == 0 && args[1].ptr != nil && args[1].ptr.Kind == KindBytes &&
			(args[1].ptr.Type == nil || args[1].ptr.Type == BytesType) {
			res = args[1]
		} else {
			var callArgs []Value
			if len(args) > 1 {
				callArgs = args[1:]
			}
			res = bytesTpCall(ctx, callable, callArgs, kwnames)
		}
		if len(args) > 0 && args[0].IsType() && args[0].AsType() == BytesType {
			return res
		}
		cls := BytesType
		if len(args) > 0 {
			if !args[0].IsType() {
				ctx.Raise(NewException(TypeErrorType, "bytes.__new__(X): X is not a type object"))
				return NoneVal()
			}
			cls = args[0].AsType()
			if cls != BytesType && (cls.Flags&FlagIsBytesSub) == 0 && !IsSubclass(cls, BytesType) {
				ctx.Raise(NewException(TypeErrorType, "bytes.__new__("+cls.Name+"): "+cls.Name+" is not a subtype of bytes"))
				return NoneVal()
			}
		}
		inst := NewInstanceOfType(cls)
		instObj := inst.AsInstance()
		if len(instObj.Slots) == 0 {
			instObj.ExtendBootstrapSlot(0, res)
		} else {
			instObj.SetSlot(0, res)
		}
		return inst
	})
	BytesType.Dict.Set(DunderNew, bytesNewBuiltin)
	BytesType.dunderNew = bytesNewBuiltin
	BytesType.Dict.Set(InternString("decode"), NewBuiltinFuncVal("decode", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "decode() takes at least 1 argument"))
			return NoneVal()
		}
		b := args[0].AsBytes()
		npos := len(args) - len(kwnames)
		encStr := "utf-8"
		errStr := "strict"
		if npos >= 2 && !args[1].IsNone() {
			if s, ok := strMethodArg(args[1]); ok {
				encStr = s
			}
		}
		if npos >= 3 && !args[2].IsNone() {
			if s, ok := strMethodArg(args[2]); ok {
				errStr = s
			}
		}
		for i, kn := range kwnames {
			name := kn.AsString()
			switch name {
			case "encoding":
				if s, ok := strMethodArg(args[npos+i]); ok {
					encStr = s
				}
			case "errors":
				if s, ok := strMethodArg(args[npos+i]); ok {
					errStr = s
				}
			}
		}
		decoded, err := DecodeBytesWithErrors(b.Data, encStr, errStr)
		if err != nil {
			if detail, ok := err.(*UnicodeDecodeDetail); ok {
				return RaiseUnicodeDecodeError(ctx, detail.Encoding, detail.Object, detail.Start, detail.End, detail.Reason)
			}
			ctx.Raise(NewException(LookupErrorType, err.Error()))
			return NoneVal()
		}
		return NewStringVal(decoded)
	}))
	BytesType.Dict.Set(InternString("__mod__"), NewBuiltinFuncVal("__mod__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			if ctx != nil {
				ctx.Raise(NewTypeError("not enough arguments for format string"))
			}
			return NoneVal()
		}
		self := args[0]
		var data []byte
		if self.IsBytes() {
			data = self.AsBytes().Data
		} else if d, ok := unwrapBytesData(self); ok {
			data = d
		} else {
			if ctx != nil {
				ctx.Raise(NewTypeError("unsupported operand type(s) for %: 'bytes' and '" + bytesFormatTypeName(args[1]) + "'"))
			}
			return NoneVal()
		}
		return formatBytesModCtx(ctx, data, args[1], false)
	}))

	ByteArrayType = MustNewType("bytearray", []*PyType{ObjectType}, nil)
	ByteArrayType.Dict.Set(InternString("__hash__"), NoneVal())
	ByteArrayType.Slots.SqLen = byteArraySqLen
	ByteArrayType.Slots.SqItem = byteArrayMpSubscript
	ByteArrayType.Slots.MpSubscript = byteArrayMpSubscript
	ByteArrayType.Slots.SqAssItem = byteArrayMpAssSubscript
	ByteArrayType.Slots.MpAssSubscript = byteArrayMpAssSubscript
	ByteArrayType.Slots.TpAsBuffer = byteArrayTpAsBuffer
	ByteArrayType.Slots.NbAdd = byteArrayNbAdd
	ByteArrayType.Slots.NbMul = byteArrayNbMul
	ByteArrayType.Slots.TpCall = byteArrayTpCall
	ByteArrayType.Slots.TpRichCompare = bytesRichCompare
	ByteArrayType.Slots.TpIter = func(ctx *ExecContext, o Value) Value { return NewIterVal(o) }
	ByteArrayType.Dict.Set(DunderIter, NewBuiltinFuncVal("__iter__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__iter__' of 'bytearray' object needs an argument"))
			return NoneVal()
		}
		return NewIterVal(args[0])
	}))
	ByteArrayType.Dict.Set(InternString("append"), NewBuiltinFuncVal("append", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "append() takes exactly one argument"))
			return NoneVal()
		}
		ba := args[0].AsByteArray()
		b := args[1].AsInt64()
		if b < 0 || b > 255 {
			ctx.Raise(NewException(ValueErrorType, "byte must be in range(0, 256)"))
			return NoneVal()
		}
		ba.mu.Lock()
		ba.SetBytes(append(ba.Bytes(), byte(b)))
		ba.mu.Unlock()
		return NoneVal()
	}))

	ByteArrayType.Dict.Set(InternString("extend"), NewBuiltinFuncVal("extend", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "extend() takes exactly one argument"))
			return NoneVal()
		}
		ba := args[0].AsByteArray()
		val := args[1]
		var toAppend []byte
		switch {
		case val.IsBytes():
			toAppend = val.AsBytes().Data
		case val.IsByteArray():
			toAppend = val.AsByteArray().Bytes()
		case val.IsMemoryView():
			toAppend = val.AsMemoryView().Bytes()
		case val.IsList():
			for _, item := range val.AsList().Items {
				b := item.AsInt64()
				if b < 0 || b > 255 {
					ctx.Raise(NewException(ValueErrorType, "byte must be in range(0, 256)"))
					return NoneVal()
				}
				toAppend = append(toAppend, byte(b))
			}
		default:
			ctx.Raise(NewException(TypeErrorType, "'extend' requires an iterable of ints or bytes-like object"))
			return NoneVal()
		}
		ba.mu.Lock()
		ba.SetBytes(append(ba.Bytes(), toAppend...))
		ba.mu.Unlock()
		return NoneVal()
	}))

	ByteArrayType.Dict.Set(DunderGetItem, NewBuiltinFuncVal("__getitem__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__getitem__' of 'bytearray' object needs an argument"))
			return NoneVal()
		}
		return byteArrayMpSubscript(ctx, args[0], args[1])
	}))
	ByteArrayType.Dict.Set(DunderSetItem, NewBuiltinFuncVal("__setitem__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 3 {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__setitem__' of 'bytearray' object needs 2 arguments"))
			return NoneVal()
		}
		byteArrayMpAssSubscript(ctx, args[0], args[1], args[2])
		return NoneVal()
	}))
	ByteArrayType.Dict.Set(InternString("decode"), NewBuiltinFuncVal("decode", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "decode() takes at least 1 argument"))
			return NoneVal()
		}
		ba := args[0].AsByteArray()
		ba.mu.RLock()
		data := make([]byte, len(ba.Bytes()))
		copy(data, ba.Bytes())
		ba.mu.RUnlock()
		npos := len(args) - len(kwnames)
		encStr := "utf-8"
		errStr := "strict"
		if npos >= 2 && !args[1].IsNone() {
			if s, ok := strMethodArg(args[1]); ok {
				encStr = s
			}
		}
		if npos >= 3 && !args[2].IsNone() {
			if s, ok := strMethodArg(args[2]); ok {
				errStr = s
			}
		}
		for i, kn := range kwnames {
			name := kn.AsString()
			switch name {
			case "encoding":
				if s, ok := strMethodArg(args[npos+i]); ok {
					encStr = s
				}
			case "errors":
				if s, ok := strMethodArg(args[npos+i]); ok {
					errStr = s
				}
			}
		}
		decoded, err := DecodeBytesWithErrors(data, encStr, errStr)
		if err != nil {
			if detail, ok := err.(*UnicodeDecodeDetail); ok {
				return RaiseUnicodeDecodeError(ctx, detail.Encoding, detail.Object, detail.Start, detail.End, detail.Reason)
			}
			ctx.Raise(NewException(LookupErrorType, err.Error()))
			return NoneVal()
		}
		return NewStringVal(decoded)
	}))
	ByteArrayType.Dict.Set(InternString("__mod__"), NewBuiltinFuncVal("__mod__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			if ctx != nil {
				ctx.Raise(NewTypeError("not enough arguments for format string"))
			}
			return NoneVal()
		}
		self := args[0]
		var data []byte
		if self.IsByteArray() {
			data = self.AsByteArray().Bytes()
		} else if d, ok := unwrapBytesData(self); ok {
			data = d
		} else {
			if ctx != nil {
				ctx.Raise(NewTypeError("unsupported operand type(s) for %: 'bytearray' and '" + bytesFormatTypeName(args[1]) + "'"))
			}
			return NoneVal()
		}
		return formatBytesModCtx(ctx, data, args[1], true)
	}))

	initBytesMethods()

	MemoryViewType = MustNewType("memoryview", []*PyType{ObjectType}, nil)
	MemoryViewType.Slots.SqLen = memoryViewSqLen
	MemoryViewType.Slots.SqItem = memoryViewMpSubscript
	MemoryViewType.Slots.MpSubscript = memoryViewMpSubscript
	MemoryViewType.Slots.SqAssItem = memoryViewMpAssSubscript
	MemoryViewType.Slots.MpAssSubscript = memoryViewMpAssSubscript
	MemoryViewType.Slots.TpAsBuffer = memoryViewTpAsBuffer
	MemoryViewType.Slots.TpCall = memoryViewTpCall
	MemoryViewType.Dict.Set(InternString("tobytes"), NewBuiltinFuncVal("tobytes", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "tobytes() takes no arguments"))
			return NoneVal()
		}
		mv := args[0].AsMemoryView()
		if mv.released {
			ctx.Raise(NewException(ValueErrorType, "operation on released memoryview"))
			return NoneVal()
		}
		shape := mvEffectiveShape(mv)
		strides := mvEffectiveStrides(mv)
		itemSize := mv.ItemSize
		if itemSize == 0 {
			itemSize = 1
		}
		nbytes := ShapeNumElements(shape) * itemSize
		// Fast path: contiguous.
		if len(shape) <= 1 || IsCContiguous(shape, strides, itemSize) {
			res := make([]byte, nbytes)
			copy(res, mv.Bytes()[:nbytes])
			return NewBytesVal(res)
		}
		// Gather in C order.
		res := make([]byte, 0, nbytes)
		var walk func(dim, off int)
		walk = func(dim, off int) {
			if dim == len(shape) {
				res = append(res, mv.Bytes()[off:off+itemSize]...)
				return
			}
			for i := range shape[dim] {
				walk(dim+1, off+i*strides[dim])
			}
		}
		walk(0, 0)
		return NewBytesVal(res)
	}))
	MemoryViewType.Dict.Set(InternString("tolist"), NewBuiltinFuncVal("tolist", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "tolist() takes no arguments"))
			return NoneVal()
		}
		mv := args[0].AsMemoryView()
		if mv.released {
			ctx.Raise(NewException(ValueErrorType, "operation on released memoryview"))
			return NoneVal()
		}
		shape := mvEffectiveShape(mv)
		strides := mvEffectiveStrides(mv)
		itemSize := mv.ItemSize
		if itemSize == 0 {
			itemSize = 1
		}
		format := mv.Format
		if format == "" {
			format = "B"
		}
		var walk func(dim, off int) Value
		walk = func(dim, off int) Value {
			if dim == len(shape) {
				return decodeValue(mv.Bytes(), off, format, itemSize)
			}
			items := make([]Value, shape[dim])
			for i := range shape[dim] {
				items[i] = walk(dim+1, off+i*strides[dim])
			}
			return NewListVal(items...)
		}
		return walk(0, 0)
	}))

	TypeType.Dict.Set(DunderCall, NewBuiltinFuncVal("type.__call__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__call__' of 'type' object needs an argument"))
			return NoneVal()
		}
		cls := args[0]
		return typeTpCall(ctx, cls, args[1:], kwnames)
	}))
	MemoryViewType.Dict.Set(InternString("release"), NewBuiltinFuncVal("release", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "release() takes no arguments"))
			return NoneVal()
		}
		args[0].AsMemoryView().ReleaseView()
		return NoneVal()
	}))
	MemoryViewType.Dict.Set(InternString("__enter__"), NewBuiltinFuncVal("__enter__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "__enter__() missing self"))
			return NoneVal()
		}
		return args[0]
	}))
	MemoryViewType.Dict.Set(InternString("__exit__"), NewBuiltinFuncVal("__exit__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) > 0 {
			args[0].AsMemoryView().ReleaseView()
		}
		return NoneVal()
	}))
	MemoryViewType.Dict.Set(InternString("cast"), NewBuiltinFuncVal("cast", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "cast() takes at least 1 argument"))
			return NoneVal()
		}
		mv := args[0].AsMemoryView()
		if mv.released {
			ctx.Raise(NewException(ValueErrorType, "operation forbidden on released memoryview object"))
			return NoneVal()
		}
		format := args[1].AsString()
		newItemSize, err := FormatSize(format)
		if err != nil {
			ctx.Raise(NewException(TypeErrorType, err.Error()))
			return NoneVal()
		}
		if newItemSize <= 0 {
			ctx.Raise(NewException(TypeErrorType, "invalid format for cast"))
			return NoneVal()
		}
		oldShape := mvEffectiveShape(mv)
		oldItemSize := mv.ItemSize
		if oldItemSize == 0 {
			oldItemSize = 1
		}
		nbytes := ShapeNumElements(oldShape) * oldItemSize
		// Substrides case: cast requires C-contiguous view of identical nbytes.
		if len(oldShape) > 1 || (mv.NDim > 1 && !IsCContiguous(oldShape, mvEffectiveStrides(mv), oldItemSize)) {
			// Allow only if underlying buffer gaps account for same nbytes; check C-contiguous.
			if !IsCContiguous(oldShape, mvEffectiveStrides(mv), oldItemSize) {
				ctx.Raise(NewException(TypeErrorType, "cannot cast non-contiguous memoryview"))
				return NoneVal()
			}
		}
		var newShape []int
		if len(args) >= 3 && !args[2].IsNone() {
			switch {
			case args[2].IsTuple():
				for _, it := range args[2].AsTuple().Items {
					newShape = append(newShape, int(it.AsInt64()))
				}
			case args[2].IsList():
				for _, it := range args[2].AsList().Items {
					newShape = append(newShape, int(it.AsInt64()))
				}
			case args[2].IsInt64():
				newShape = []int{int(args[2].AsInt64())}
			default:
				ctx.Raise(NewException(TypeErrorType, "shape must be a tuple of ints"))
				return NoneVal()
			}
			if ShapeNumElements(newShape)*newItemSize != nbytes {
				ctx.Raise(NewException(TypeErrorType, "cannot cast to shape; size mismatch"))
				return NoneVal()
			}
		} else {
			if nbytes%newItemSize != 0 {
				ctx.Raise(NewException(TypeErrorType, "cannot cast; buffer size not divisible by item size"))
				return NoneVal()
			}
			newShape = []int{nbytes / newItemSize}
		}
		newStrides := CContiguousStrides(newShape, newItemSize)
		foreign := mv.Foreign && mv.ForeignPtr != 0
		obj := &PyMemoryView{
			Header:     ObjectHeader{Kind: KindMemoryView, Type: MemoryViewType},
			Obj:        mv.Obj,
			Buf:        mv.Bytes(),
			ReadOnly:   mv.ReadOnly,
			ItemSize:   newItemSize,
			Format:     format,
			NDim:       len(newShape),
			Foreign:    foreign,
			ForeignPtr: mv.ForeignPtr,
			ForeignLen: mv.ForeignLen,
		}
		if foreign {
			obj.Buf = nil
		}
		obj.SetShape(newShape, newStrides)
		return Value{num: 0, ptr: &obj.Header}
	}))
	MemoryViewType.Dict.Set(InternString("nbytes"), NewPropertyVal(
		NewBuiltinFuncVal("nbytes", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 1 {
				ctx.Raise(NewException(TypeErrorType, "nbytes missing self"))
				return NoneVal()
			}
			mv := args[0].AsMemoryView()
			shape := mvEffectiveShape(mv)
			itemSize := mv.ItemSize
			if itemSize == 0 {
				itemSize = 1
			}
			return Int64Val(int64(ShapeNumElements(shape) * itemSize))
		}),
		NoneVal(),
		NoneVal(),
	))
	// PEP 3118 read-only attributes.
	setMvProp := func(name, desc string, getter func(mv *PyMemoryView) Value) {
		_ = desc
		MemoryViewType.Dict.Set(InternString(name), NewPropertyVal(
			NewBuiltinFuncVal(name, func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
				if len(args) < 1 {
					ctx.Raise(NewException(TypeErrorType, name+" missing self"))
					return NoneVal()
				}
				mv := args[0].AsMemoryView()
				if mv.released {
					ctx.Raise(NewException(ValueErrorType, "operation on released memoryview"))
					return NoneVal()
				}
				return getter(mv)
			}),
			NoneVal(),
			NoneVal(),
		))
	}
	setMvProp("format", "PEP3118 format code", func(mv *PyMemoryView) Value {
		f := mv.Format
		if f == "" {
			f = "B"
		}
		return NewStringVal(f)
	})
	setMvProp("itemsize", "item size in bytes", func(mv *PyMemoryView) Value {
		is := mv.ItemSize
		if is == 0 {
			is = 1
		}
		return Int64Val(int64(is))
	})
	setMvProp("ndim", "number of dimensions", func(mv *PyMemoryView) Value {
		return Int64Val(int64(len(mvEffectiveShape(mv))))
	})
	setMvProp("shape", "shape tuple", func(mv *PyMemoryView) Value {
		shape := mvEffectiveShape(mv)
		items := make([]Value, len(shape))
		for i, d := range shape {
			items[i] = Int64Val(int64(d))
		}
		return NewTupleVal(items...)
	})
	setMvProp("strides", "strides tuple", func(mv *PyMemoryView) Value {
		strides := mvEffectiveStrides(mv)
		items := make([]Value, len(strides))
		for i, s := range strides {
			items[i] = Int64Val(int64(s))
		}
		return NewTupleVal(items...)
	})
	setMvProp("c_contiguous", "C contiguous?", func(mv *PyMemoryView) Value {
		return BoolVal(IsCContiguous(mvEffectiveShape(mv), mvEffectiveStrides(mv), max(mv.ItemSize, 1)))
	})
	setMvProp("f_contiguous", "F contiguous?", func(mv *PyMemoryView) Value {
		return BoolVal(IsFContiguous(mvEffectiveShape(mv), mvEffectiveStrides(mv), max(mv.ItemSize, 1)))
	})
	setMvProp("contiguous", "contiguous?", func(mv *PyMemoryView) Value {
		shape := mvEffectiveShape(mv)
		strides := mvEffectiveStrides(mv)
		is := max(mv.ItemSize, 1)
		return BoolVal(IsCContiguous(shape, strides, is) || IsFContiguous(shape, strides, is))
	})
	setMvProp("readonly", "readonly?", func(mv *PyMemoryView) Value { return BoolVal(mv.ReadOnly) })
	setMvProp("obj", "underlying object", func(mv *PyMemoryView) Value { return mv.Obj })
	setMvProp("suboffsets", "suboffsets", func(mv *PyMemoryView) Value {
		if len(mv.Suboffsets) == 0 {
			return NoneVal()
		}
		items := make([]Value, len(mv.Suboffsets))
		for i, s := range mv.Suboffsets {
			items[i] = Int64Val(int64(s))
		}
		return NewTupleVal(items...)
	})

	SliceType = MustNewType("slice", []*PyType{ObjectType}, nil)
	SliceType.Slots.TpGetAttr = sliceGetAttr
	SliceType.Slots.TpCall = sliceTpCall
	SliceType.Dict.Set(InternString("indices"), NewBuiltinFuncVal("indices", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "slice.indices() takes 1 argument"))
			return NoneVal()
		}
		sl := args[0].AsSlice()
		length := int(args[1].AsInt64())
		start, stop, step, _, err := NormalizeSliceIndicesCtx(ctx, sl.Start, sl.Stop, sl.Step, length)
		if err != nil {
			panic(err.Error())
		}
		return NewTupleVal(Int64Val(int64(start)), Int64Val(int64(stop)), Int64Val(int64(step)))
	}))

	ModuleType = MustNewType("module", []*PyType{ObjectType}, nil)
	ModuleType.Flags |= FlagIsModuleSub
	ModuleType.Slots.TpGetAttr = moduleGetAttr
	ModuleType.Slots.TpSetAttr = moduleSetAttr

	moduleNewBuiltin := NewBuiltinFuncVal("module.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "module.__new__(): not enough arguments"))
			return NoneVal()
		}
		cls := args[0]
		if !cls.IsType() {
			ctx.Raise(NewException(TypeErrorType, "module.__new__(X): X is not a type object"))
			return NoneVal()
		}
		return NewInstanceOfType(cls.AsType())
	})
	ModuleType.Dict.Set(DunderNew, moduleNewBuiltin)
	ModuleType.dunderNew = moduleNewBuiltin

	moduleInitBuiltin := NewBuiltinFuncVal("module.__init__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			ctx.Raise(NewException(TypeErrorType, "module.__init__() takes at least 1 argument"))
			return NoneVal()
		}
		self := args[0]
		if !self.IsModule() {
			ctx.Raise(NewException(TypeErrorType, "module.__init__() target must be a module"))
			return NoneVal()
		}
		mod := self.AsModule()
		npos := len(args) - len(kwnames)
		var nameV, docV Value
		haveName := false
		docV = NoneVal()
		if npos > 3 {
			ctx.Raise(NewException(TypeErrorType, "module.__init__() takes at most 3 arguments"))
			return NoneVal()
		}
		if npos >= 2 {
			nameV, haveName = args[1], true
		}
		if npos >= 3 {
			docV = args[2]
		}
		for i, kn := range kwnames {
			switch {
			case kn.StringEquals("name"):
				nameV, haveName = args[npos+i], true
			case kn.StringEquals("doc"):
				docV = args[npos+i]
			default:
				ctx.Raise(NewException(TypeErrorType, "module.__init__() got an unexpected keyword argument '"+kn.AsString()+"'"))
				return NoneVal()
			}
		}
		if haveName {
			if !nameV.IsAnyString() {
				ctx.Raise(NewException(TypeErrorType, "module.__init__() argument 'name' must be str, not"+nameV.Type().Name))
				return NoneVal()
			}
			mod.Name = nameV.AsString()
			mod.Dict.Set(strName, nameV)
		}
		mod.Dict.Set(strDoc, docV)
		mod.Dict.Set(strPackage, NoneVal())
		mod.Dict.Set(strLoader, NoneVal())
		mod.Dict.Set(strSpec, NoneVal())
		return NoneVal()
	})
	ModuleType.Dict.Set(DunderInit, moduleInitBuiltin)
	ModuleType.dunderInit = moduleInitBuiltin

	moduleGetAttributeBuiltin := NewBuiltinFuncVal("module.__getattribute__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "module.__getattribute__() takes 2 arguments"))
			return NoneVal()
		}
		return defaultModuleGetAttr(ctx, args[0], InternValue(args[1]))
	})
	ModuleType.Dict.Set(DunderGetAttribute, moduleGetAttributeBuiltin)

	moduleSetAttrBuiltin := NewBuiltinFuncVal("module.__setattr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 3 {
			ctx.Raise(NewException(TypeErrorType, "module.__setattr__() takes 3 arguments"))
			return NoneVal()
		}
		return moduleSetAttr(ctx, args[0], args[1], args[2])
	})
	ModuleType.Dict.Set(DunderSetAttr, moduleSetAttrBuiltin)

	moduleDelAttrBuiltin := NewBuiltinFuncVal("module.__delattr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "module.__delattr__() takes 2 arguments"))
			return NoneVal()
		}
		objectDelAttr(ctx, args[0], args[1])
		return NoneVal()
	})
	ModuleType.Dict.Set(DunderDelAttr, moduleDelAttrBuiltin)

	moduleReprBuiltin := NewBuiltinFuncVal("module.__repr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return NewStringVal("<module>")
		}
		if !args[0].IsModule() {
			return NewStringVal(fmt.Sprintf("<%s object at %p>", args[0].Type().Name, args[0].HeaderPtr()))
		}
		m := args[0].AsModule()
		name := m.Name
		if nameV, ok := m.Dict.Get(strName); ok && nameV.IsAnyString() {
			name = nameV.AsString()
		}
		if fileV, ok := m.Dict.Get(strFile); ok && fileV.IsAnyString() {
			return NewStringVal(fmt.Sprintf("<module '%s' from '%s'>", name, fileV.AsString()))
		}
		return NewStringVal(fmt.Sprintf("<module '%s'>", name))
	})
	ModuleType.Dict.Set(InternString("__repr__"), moduleReprBuiltin)
	ModuleType.syncDunderSlots()

	ModuleType.Slots.TpCall = func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		cls := ModuleType
		if callable.IsType() {
			cls = callable.AsType()
		}
		inst := NewInstanceOfType(cls)
		if cls.HasInit() {
			initArgs := make([]Value, 1+len(args))
			initArgs[0] = inst
			copy(initArgs[1:], args)
			ctx.Call(cls.DunderInitVal(), initArgs, kwnames)
		}
		return inst
	}

	// 4. Populate static lookup table and sentinel headers.
	builtinTypes[KindNone] = NoneType
	builtinTypes[KindBool] = BoolType
	builtinTypes[KindInt64] = IntType
	builtinTypes[KindFloat64] = FloatType
	builtinTypes[KindInlineStr] = StrType
	builtinTypes[KindBigInt] = BigIntType
	builtinTypes[KindString] = StrType
	builtinTypes[KindList] = ListType
	builtinTypes[KindDict] = DictType
	builtinTypes[KindCode] = CodeType
	builtinTypes[KindInstance] = ObjectType
	builtinTypes[KindType] = TypeType
	builtinTypes[KindFunction] = FunctionType
	builtinTypes[KindBuiltinFunc] = BuiltinFuncType
	builtinTypes[KindBoundMethod] = BoundMethodType
	builtinTypes[KindProperty] = PropertyType
	builtinTypes[KindSuper] = SuperType
	builtinTypes[KindTuple] = TupleType
	builtinTypes[KindCell] = CellType
	builtinTypes[KindIter] = IterType
	builtinTypes[KindRange] = RangeType
	builtinTypes[KindHeapRange] = RangeType
	builtinTypes[KindGenerator] = GeneratorType
	builtinTypes[KindCoroutine] = CoroutineType
	builtinTypes[KindFuture] = FutureType
	builtinTypes[KindTask] = TaskType
	builtinTypes[KindChan] = ChanType
	builtinTypes[KindModule] = ModuleType
	builtinTypes[KindBytes] = BytesType
	builtinTypes[KindByteArray] = ByteArrayType
	builtinTypes[KindMemoryView] = MemoryViewType
	builtinTypes[KindSlice] = SliceType
	builtinTypes[KindMemberDescr] = MemberDescrType
	builtinTypes[KindClassMethod] = ClassMethodType
	builtinTypes[KindStaticMethod] = StaticMethodType
	builtinTypes[KindNotImplemented] = NotImplementedType
	builtinTypes[KindFrame] = FrameType
	builtinTypes[KindLocalsProxy] = LocalsProxyType
	builtinTypes[KindTraceback] = TracebackType
	builtinTypes[KindWeakRef] = WeakRefType
	builtinTypes[KindWeakProxy] = WeakProxyType
	builtinTypes[KindEllipsis] = EllipsisType
	builtinTypes[KindMappingProxy] = MappingProxyType
	builtinTypes[KindSet] = SetType
	builtinTypes[KindNative] = ObjectType
	builtinTypes[KindComplex] = ComplexType
	builtinTypes[KindLazyImport] = LazyImportType

	tagNone.Type = NoneType
	tagBool.Type = BoolType
	tagInt64.Type = IntType
	tagFloat64.Type = FloatType
	tagInlineStr.Type = StrType
	tagUnbound.Type = NoneType
	tagRange.Type = RangeType
	tagNotImplemented.Type = NotImplementedType

	// 5. Initialize standard native built-in callables.
	BuiltinLenVal = NewBuiltinFuncVal("len", BuiltinLen)
	BuiltinLenVal.AsBuiltinFunc().NoBind = true
	BuiltinAbsVal = NewBuiltinFuncVal("abs", BuiltinAbs)
	BuiltinAbsVal.AsBuiltinFunc().NoBind = true

	typeNewBuiltin := NewBuiltinFuncVal("type.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		posCount := len(args) - len(kwnames)
		if posCount == 2 && len(kwnames) == 0 {
			return TypeVal(args[1].Type())
		}
		if posCount < 4 {
			ctx.Raise(NewException(TypeErrorType, "type.__new__() takes 4 arguments"))
			return NoneVal()
		}
		mcls := args[0]
		name := args[1].AsString()
		var bases []*PyType
		if args[2].IsTuple() {
			for _, b := range args[2].AsTuple().Items {
				if b.IsType() {
					bases = append(bases, b.AsType())
				}
			}
		} else if args[2].IsType() {
			bases = []*PyType{args[2].AsType()}
		}
		var dict *PyDict
		if args[3].IsDict() {
			dict = args[3].AsDict()
		} else if !args[3].IsNone() && args[3].ptr != nil {
			dict = NewDictVal(16).AsDict()
			if itemsFn, _, ok := args[3].Type().LookupMRO(strItems); ok {
				itemsVal := ctx.Invoke1(itemsFn, args[3])
				if tpIter := itemsVal.Type().Slots.TpIter; tpIter != nil {
					itVal := tpIter(ctx, itemsVal)
					if itNext := itVal.Type().Slots.TpIterNext; itNext != nil {
						for {
							pair, status := itNext(ctx, itVal)
							if status == IterExhausted {
								break
							}
							if pair.IsTuple() && len(pair.AsTuple().Items) == 2 {
								dict.Set(pair.AsTuple().Items[0], pair.AsTuple().Items[1])
							}
						}
					}
				}
			}
		}
		metaType := TypeType
		if mcls.IsType() {
			metaType = mcls.AsType()
		}
		ensureModuleName(ctx, dict)
		t, err := NewTypeWithMeta(name, bases, dict, metaType)
		if err != nil {
			ctx.Raise(NewException(TypeErrorType, err.Error()))
			return NoneVal()
		}
		t.Flags |= FlagHeapType
		var kwArgs []Value
		if len(kwnames) > 0 {
			kwArgs = args[posCount:]
		}
		initTypeDescriptorsAndSubclasses(ctx, t, kwArgs, kwnames)
		return TypeVal(t)
	})
	typeNewBuiltin.AsBuiltinFunc().NoBind = true
	TypeType.Dict.Set(DunderNew, typeNewBuiltin)
	TypeType.Dict.Set(InternString("__flags__"), NewPropertyVal(
		NewBuiltinFuncVal("type.__flags__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 1 || !args[0].IsType() {
				ctx.Raise(NewException(TypeErrorType, "descriptor '__flags__' for 'type' objects doesn't apply to a non-type object"))
				return NoneVal()
			}
			t := args[0].AsType()
			var flags int64
			if t.Flags&FlagHeapType != 0 {
				flags |= 1 << 9  // Py_TPFLAGS_HEAPTYPE
				flags |= 1 << 14 // Py_TPFLAGS_HAVE_GC
			}
			flags |= 1 << 10 // Py_TPFLAGS_BASETYPE
			if t.Dict != nil {
				if absVal, ok := t.Dict.Get(InternString("__abstractmethods__")); ok && absVal.IsTruthy() {
					flags |= 1 << 20 // Py_TPFLAGS_IS_ABSTRACT
				}
			}
			return Int64Val(flags)
		}), NoneVal(), NoneVal()))
	TypeType.Dict.Set(strBase, NewPropertyVal(
		NewBuiltinFuncVal("type.__base__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
			if len(args) < 1 || !args[0].IsType() {
				ctx.Raise(NewException(TypeErrorType, "descriptor '__base__' for 'type' objects doesn't apply to a non-type object"))
				return NoneVal()
			}
			return typeBaseAttr(args[0].AsType())
		}), NoneVal(), NoneVal()))
	TypeType.dunderNew = typeNewBuiltin
	TypeType.Dict.Set(DunderSetAttr, NewBuiltinFuncVal("type.__setattr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 3 || !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "type.__setattr__() takes 3 arguments"))
			return NoneVal()
		}
		cls := args[0].AsType()
		interned := InternValue(args[1])
		value := args[2]
		meta := cls.Header.Type
		if meta == nil {
			meta = TypeType
		}
		if descr, _, ok := meta.LookupMRO(interned); ok {
			if descrSet := descr.Type().Slots.TpDescrSet; descrSet != nil {
				descrSet(ctx, descr, args[0], value)
				return NoneVal()
			}
		}
		cls.SetAttr(interned, value)
		return NoneVal()
	}))
	TypeType.Dict.Set(DunderDelAttr, NewBuiltinFuncVal("type.__delattr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "type.__delattr__() takes 2 arguments"))
			return NoneVal()
		}
		cls := args[0].AsType()
		interned := InternValue(args[1])
		meta := cls.Header.Type
		if meta == nil {
			meta = TypeType
		}
		if descr, _, ok := meta.LookupMRO(interned); ok {
			if descrSet := descr.Type().Slots.TpDescrSet; descrSet != nil {
				descrSet(ctx, descr, args[0], UnboundVal())
				return NoneVal()
			}
		}
		if cls.Dict != nil && cls.Dict.Delete(interned) {
			cls.InvalidateVersion()
			return NoneVal()
		}
		ctx.Raise(NewAttributeError("type object '" + cls.Name + "' has no attribute '" + interned.AsString() + "'"))
		return NoneVal()
	}))

	TypeType.Dict.Set(InternString("mro"), NewBuiltinFuncVal("type.mro", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "descriptor 'mro' of 'type' object needs an argument"))
			return NoneVal()
		}
		cls := args[0].AsType()
		var items []Value
		for _, b := range cls.MRO {
			items = append(items, TypeVal(b))
		}
		return NewListVal(items...)
	}))

	TypeType.Dict.Set(DunderPrepare, NewClassMethodVal(NewBuiltinFuncVal("type.__prepare__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		return NewDictVal(0)
	})))

	TypeType.Dict.Set(InternString("__subclasses__"), NewBuiltinFuncVal("type.__subclasses__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__subclasses__' of 'type' object needs an argument"))
			return NoneVal()
		}
		cls := args[0].AsType()
		subclassesMu.RLock()
		defer subclassesMu.RUnlock()
		var items []Value
		for _, s := range cls.Subclasses {
			items = append(items, TypeVal(s))
		}
		return NewListVal(items...)
	}))

	TypeType.Dict.Set(InternString("__instancecheck__"), NewBuiltinFuncVal("type.__instancecheck__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__instancecheck__' of 'type' object needs a 'type' and an instance"))
			return NoneVal()
		}
		return BoolVal(IsInstance(args[1], args[0].AsType()))
	}))

	TypeType.Dict.Set(InternString("__subclasscheck__"), NewBuiltinFuncVal("type.__subclasscheck__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 || !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__subclasscheck__' of 'type' object needs a 'type' and a class"))
			return NoneVal()
		}
		if !args[1].IsType() {
			ctx.Raise(NewException(TypeErrorType, "issubclass() arg 1 must be a class"))
			return NoneVal()
		}
		return BoolVal(IsSubclass(args[1].AsType(), args[0].AsType()))
	}))

	TypeType.Dict.Set(DunderCall, NewBuiltinFuncVal("type.__call__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "descriptor '__call__' of 'type' object needs an argument"))
			return NoneVal()
		}
		cls := args[0]
		return typeTpCall(ctx, cls, args[1:], kwnames)
	}))

	objectInitSubclassBuiltin := NewBuiltinFuncVal("object.__init_subclass__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(kwnames) > 0 {
			ctx.Raise(NewException(TypeErrorType, "__init_subclass__() takes no keyword arguments"))
			return NoneVal()
		}
		return NoneVal()
	})
	ObjectType.Dict.Set(DunderInitSubclass, objectInitSubclassBuiltin)

	objectGetAttributeBuiltin := NewBuiltinFuncVal("object.__getattribute__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "object.__getattribute__() takes 2 arguments"))
			return NoneVal()
		}
		return defaultObjectGetAttrRaw(ctx, args[0], args[1])
	})
	ObjectType.Dict.Set(DunderGetAttribute, objectGetAttributeBuiltin)

	objectSetAttrBuiltin := NewBuiltinFuncVal("object.__setattr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 3 {
			ctx.Raise(NewException(TypeErrorType, "object.__setattr__() takes 3 arguments"))
			return NoneVal()
		}
		obj := args[0]
		nameArg := args[1]
		var interned Value
		if hdr := nameArg.HeaderPtr(); hdr != nil && (hdr.Flags&FlagInterned) != 0 {
			interned = nameArg
		} else {
			interned = InternValue(nameArg)
		}
		value := args[2]
		tp := obj.Type()
		if descr, _, foundInClass := tp.LookupMRO(interned); foundInClass {
			descrType := descr.Type()
			if descrType.Slots.TpDescrSet != nil {
				descrType.Slots.TpDescrSet(ctx, descr, obj, value)
				return NoneVal()
			}
		}
		if obj.IsInstance() {
			if tp.Flags&FlagForbidDynamicAttrs != 0 {
				if BaseExceptionType != nil && IsSubclass(tp, BaseExceptionType) {
					if interned.StringEquals("__traceback__") || interned.StringEquals("__cause__") ||
						interned.StringEquals("__context__") || interned.StringEquals("__suppress_context__") {
						goto allowDynamicSet
					}
				}
				ctx.Raise(NewAttributeError("'" + tp.Name + "' object has no attribute '" + interned.AsString() + "'"))
				return NoneVal()
			}
		allowDynamicSet:
			obj.AsInstance().SetAttr(interned, value)
			return NoneVal()
		}
		if obj.IsFunction() {
			fn := obj.AsFunction()
			if fn.Dict == nil {
				fn.Dict = NewDictVal(4).AsDict()
			}
			fn.Dict.Set(interned, value)
			return NoneVal()
		}
		if obj.IsModule() {
			if interned.StringEquals("__class__") {
				AssignInstanceClass(obj, value)
				return NoneVal()
			}
			obj.AsModule().Dict.Set(interned, value)
			return NoneVal()
		}
		if obj.IsDict() && tp != DictType {
			d := obj.AsDict()
			if d.Attrs == nil {
				d.Attrs = NewDictVal(4).AsDict()
			}
			d.Attrs.Set(interned, value)
			return NoneVal()
		}
		if obj.IsList() && tp != ListType {
			l := obj.AsList()
			if l.Attrs == nil {
				l.Attrs = NewDictVal(4).AsDict()
			}
			l.Attrs.Set(interned, value)
			return NoneVal()
		}
		if obj.IsProperty() && tp != PropertyType {
			p := obj.AsProperty()
			if interned.StringEquals("__doc__") {
				p.Doc = value
				return NoneVal()
			}
			if p.Attrs == nil {
				p.Attrs = NewDictVal(4).AsDict()
			}
			p.Attrs.Set(interned, value)
			return NoneVal()
		}
		if k := obj.Kind(); k == KindFuture || k == KindTask {
			AsyncAttrs(obj, true).Set(interned, value)
			return NoneVal()
		}
		if obj.IsCInstance() {
			ci := obj.AsCInstance()
			if interned == strDict {
				if !value.IsDict() {
					ctx.Raise(NewException(TypeErrorType, "__dict__ must be set to a dictionary, not a '"+value.Type().Name+"'"))
					return NoneVal()
				}
				ci.Dict = value.AsDict()
				return NoneVal()
			}
			if ci.Dict == nil {
				ci.Dict = NewDictVal(4).AsDict()
			}
			ci.Dict.Set(interned, value)
			return NoneVal()
		}
		if obj.IsBuiltinFunc() {
			if interned == strModule {
				obj.AsBuiltinFunc().Module = value
				return NoneVal()
			}
			ctx.Raise(NewAttributeError("attribute '" + interned.AsString() + "' of '" + tp.Name + "' objects is not writable"))
			return NoneVal()
		}
		ctx.Raise(NewAttributeError("'" + tp.Name + "' object cannot set attribute '" + interned.AsString() + "'"))
		return NoneVal()
	})
	ObjectSetAttrBuiltin = objectSetAttrBuiltin
	ObjectType.Dict.Set(DunderSetAttr, objectSetAttrBuiltin)

	objectDelAttrBuiltin := NewBuiltinFuncVal("object.__delattr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			ctx.Raise(NewException(TypeErrorType, "object.__delattr__() takes 2 arguments"))
			return NoneVal()
		}
		obj := args[0]
		interned := InternValue(args[1])
		tp := obj.Type()
		if descr, _, foundInClass := tp.LookupMRO(interned); foundInClass {
			descrType := descr.Type()
			if descrType.Slots.TpDescrSet != nil {
				descrType.Slots.TpDescrSet(ctx, descr, obj, UnboundVal())
				return NoneVal()
			}
		}
		if obj.IsInstance() {
			if !obj.AsInstance().DeleteAttr(interned) {
				ctx.Raise(NewAttributeError("'" + tp.Name + "' object has no attribute '" + interned.AsString() + "'"))
				return NoneVal()
			}
			return NoneVal()
		}
		if obj.IsFunction() {
			fn := obj.AsFunction()
			if fn.Dict != nil && fn.Dict.Delete(interned) {
				return NoneVal()
			}
			ctx.Raise(NewAttributeError("'" + tp.Name + "' object has no attribute '" + interned.AsString() + "'"))
			return NoneVal()
		}
		if obj.IsModule() {
			if !obj.AsModule().Dict.Delete(interned) {
				ctx.Raise(NewAttributeError("module '" + obj.AsModule().Name + "' has no attribute '" + interned.AsString() + "'"))
				return NoneVal()
			}
			return NoneVal()
		}
		ctx.Raise(NewAttributeError("'" + tp.Name + "' object cannot delete attribute '" + interned.AsString() + "'"))
		return NoneVal()
	})
	ObjectType.Dict.Set(DunderDelAttr, objectDelAttrBuiltin)

	ObjectType.Dict.Set(DunderEq, NewBuiltinFuncVal("object.__eq__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		if args[0] == args[1] {
			return BoolVal(true)
		}
		return NotImplementedVal()
	}))
	ObjectType.Dict.Set(DunderNe, NewBuiltinFuncVal("object.__ne__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 2 {
			return NotImplementedVal()
		}
		eqRes := RichCompare(ctx, args[0], args[1], CmpEQ)
		if eqRes.IsNotImplemented() {
			return NotImplementedVal()
		}
		return BoolVal(!eqRes.IsTruthy())
	}))
	ObjectType.Dict.Set(InternString("__hash__"), NewBuiltinFuncVal("object.__hash__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return Int64Val(0)
		}
		return Int64Val(int64(ObjectIdentityHash(args[0])))
	}))
	ObjectType.Dict.Set(InternString("__repr__"), NewBuiltinFuncVal("object.__repr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return NewStringVal("<object>")
		}
		return NewStringVal(fmt.Sprintf("<%s object at %p>", args[0].Type().Name, args[0].HeaderPtr()))
	}))
	ObjectType.Dict.Set(InternString("__str__"), NewBuiltinFuncVal("object.__str__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return NewStringVal("<object>")
		}
		return NewStringVal(PyRepr(ctx, args[0]))
	}))
	ObjectType.Dict.Set(InternString("__format__"), NewBuiltinFuncVal("object.__format__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return NewStringVal("")
		}
		if len(args) > 1 && args[1].IsAnyString() && args[1].AsString() != "" {
			ctx.Raise(NewException(TypeErrorType, "unsupported format string passed to"+args[0].Type().Name+".__format__"))
			return NoneVal()
		}
		return NewStringVal(PyStr(ctx, args[0]))
	}))
	ObjectType.Dict.Set(InternString("__sizeof__"), NewBuiltinFuncVal("object.__sizeof__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		return Int64Val(64)
	}))
	objectNewObjFallback := NewBuiltinFuncVal("__newobj__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 || !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "__newobj__() requires a type argument"))
			return NoneVal()
		}
		cls := args[0].AsType()
		if cls.dunderNew.ptr != nil {
			return ctx.Call(cls.dunderNew, args, kwnames)
		}
		return NewInstanceOfType(cls)
	})
	ObjectType.Dict.Set(InternString("__reduce_ex__"), NewBuiltinFuncVal("object.__reduce_ex__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return NoneVal()
		}
		self := args[0]
		// Honour an overridden __reduce__, like CPython's object.__reduce_ex__.
		if fn, owner, ok := self.Type().LookupMRO(strReduce); ok && owner != ObjectType {
			return ctx.Invoke1(fn, self)
		}

		cls := self.Type()
		clsVal := TypeVal(cls)
		newObjFn := objectNewObjFallback
		if ResolveCopyregNewObjHook != nil {
			if resolved := ResolveCopyregNewObjHook(ctx); resolved.HeaderPtr() != nil && !resolved.IsNone() {
				newObjFn = resolved
			}
		}

		if self.IsInstance() {
			inst := self.AsInstance()
			dictState := NoneVal()
			slotState := NoneVal()

			if (cls.Flags & FlagForbidDynamicAttrs) != 0 {
				if inst.Shape != nil && len(inst.Shape.Attrs) > 0 {
					slotDict := NewDictVal(len(inst.Shape.Attrs)).AsDict()
					for _, a := range inst.Shape.Attrs {
						if v, ok := inst.GetSlot(a.Index); ok && !v.IsUnbound() {
							slotDict.Set(a.Name, v)
						}
					}
					if slotDict.Len() > 0 {
						slotState = Value{num: uint64(KindDict), ptr: &slotDict.Header}
					}
				}
			} else {
				if inst.Shape != nil && len(inst.Shape.Attrs) > 0 {
					dynDict := NewDictVal(len(inst.Shape.Attrs)).AsDict()
					for _, a := range inst.Shape.Attrs {
						if v, ok := inst.GetSlot(a.Index); ok && !v.IsUnbound() {
							dynDict.Set(a.Name, v)
						}
					}
					if dynDict.Len() > 0 {
						dictState = Value{num: uint64(KindDict), ptr: &dynDict.Header}
					}
				}
			}

			state := NoneVal()
			if !slotState.IsNone() {
				state = NewTupleVal(NoneVal(), slotState)
			} else if !dictState.IsNone() {
				state = dictState
			}

			if !state.IsNone() {
				return NewTupleVal(newObjFn, NewTupleVal(clsVal), state)
			}
		}

		return NewTupleVal(newObjFn, NewTupleVal(clsVal))
	}))
	ObjectType.Dict.Set(InternString("__reduce__"), NewBuiltinFuncVal("object.__reduce__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) < 1 {
			return NoneVal()
		}
		if redEx, _, ok := args[0].Type().LookupMRO(strReduceEx); ok && redEx != callable {
			return ctx.Invoke2(redEx, args[0], Int64Val(0))
		}
		return NewTupleVal(ObjectNewBuiltin, NewTupleVal(TypeVal(args[0].Type())))
	}))
	ObjectType.Dict.Set(InternString("__dir__"), NewBuiltinFuncVal("object.__dir__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		return NewListVal()
	}))
	ObjectInitBuiltin = NewBuiltinFuncVal("object.__init__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		return NoneVal()
	})
	ObjectType.Dict.Set(DunderInit, ObjectInitBuiltin)
	ObjectType.dunderInit = ObjectInitBuiltin

	ObjectNewBuiltin = NewBuiltinFuncVal("object.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if len(args) == 0 {
			ctx.Raise(NewException(TypeErrorType, "object.__new__(): not enough arguments"))
			return NoneVal()
		}
		if !args[0].IsType() {
			ctx.Raise(NewException(TypeErrorType, "object.__new__(X): X is not a type object"))
			return NoneVal()
		}
		cls := args[0].AsType()
		return NewInstanceOfType(cls)
	})
	ObjectNewBuiltin.AsBuiltinFunc().NoBind = true
	ObjectType.Dict.Set(DunderNew, ObjectNewBuiltin)
	ObjectType.dunderNew = ObjectNewBuiltin

	ObjectType.syncDunderSlots()
	TypeType.syncDunderSlots()
	TypeType.Slots.TpCall = typeTpCall
	TypeType.UsesDefaultTpCall = true

	// The shared iterator over the empty tuple is immortal: every NextCtx on
	// it reports exhaustion without touching mutable state.
	exhaustedIter := &PyIter{
		Header: ObjectHeader{Kind: KindIter, Type: IterType},
		Kind:   IterKindTuple,
		Obj:    EmptyTupleVal(),
	}
	emptyTupleIterVal = Value{num: 0, ptr: &exhaustedIter.Header}
}

// parseASCIIBase10Int64 parses an ASCII base-10 integer string with optional
// leading/trailing ASCII whitespace, optional '+'/'-' sign, and valid PEP 515
// single underscores between digits without heap allocations. Returns (0, false)
// on non-ASCII, invalid syntax, empty/sign-only input, or int64 overflow so
// callers can fall back to the generic big.Int / ValueError path.
func parseASCIIBase10Int64(s string) (int64, bool) {
	n := len(s)
	i := 0
	for i < n {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f' {
			i++
			continue
		}
		break
	}
	end := n
	for end > i {
		c := s[end-1]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f' {
			end--
			continue
		}
		break
	}
	if i >= end {
		return 0, false
	}
	neg := false
	switch s[i] {
	case '+':
		i++
	case '-':
		neg = true
		i++
	}
	if i >= end {
		return 0, false
	}
	// First character after optional sign must be an ASCII digit (rejects leading/sign-adjacent '_').
	c0 := s[i]
	if c0 < '0' || c0 > '9' {
		return 0, false
	}
	var acc uint64
	var limit uint64 = math.MaxInt64
	if neg {
		limit = math.MaxInt64 + 1
	}
	prevUnderscore := false
	for ; i < end; i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			prevUnderscore = false
			d := uint64(c - '0')
			if acc > (limit-d)/10 {
				return 0, false
			}
			acc = acc*10 + d
		case c == '_':
			if prevUnderscore {
				return 0, false
			}
			prevUnderscore = true
		default:
			return 0, false
		}
	}
	if prevUnderscore {
		return 0, false
	}
	if neg {
		if acc == math.MaxInt64+1 {
			return math.MinInt64, true
		}
		return -int64(acc), true
	}
	return int64(acc), true
}

func hasOnlyPrimRootSlot(cls *PyType) bool {
	if cls == nil || (cls.Flags&(FlagHasCExtBase|FlagIsModuleSub)) != 0 {
		return false
	}
	if cls.RootShape == nil || len(cls.RootShape.Attrs) == 0 {
		return true
	}
	return len(cls.RootShape.Attrs) == 1 && cls.RootShape.Attrs[0].Name == strPrimAttr
}

func newPrimSubInstance(subcls *PyType, prim Value) Value {
	m := subcls.ctor.Load()
	if !instCtorFresh(subcls, m) {
		m = buildInstCtorMeta(subcls)
		subcls.ctor.Store(m)
	}
	n := max(int(m.rootN), 1)
	capHint := max(int(m.slotCap), n)
	obj := allocInstanceBundle(subcls, m.shape, n, capHint)
	obj.SetSlotOwned(0, prim)
	if n > 1 {
		for i := 1; i < n; i++ {
			obj.SetSlotOwned(i, UnboundVal())
		}
	}
	return Value{num: 0, ptr: &obj.Header}
}

func tryFastPrimitiveDunderNew2(fnPtr *ObjectHeader, subcls *PyType, arg Value) (Value, bool) {
	if fnPtr == TupleType.dunderNew.ptr {
		if subcls == nil || (subcls.Flags&(FlagHasCExtBase|FlagIsModuleSub)) != 0 ||
			(subcls.Flags&FlagIsTupleSub) == 0 ||
			arg.ptr == nil || arg.ptr.Kind != KindTuple {
			return Value{}, false
		}
		items := arg.AsTuple().Items
		if len(items) <= tupleInlineSlots {
			return newSmallTupleVal(subcls, items), true
		}
		ClearEphemeral(arg)
		obj := &PyTuple{
			Header: ObjectHeader{Kind: KindTuple, Type: subcls},
			Items:  items,
		}
		return Value{num: 0, ptr: &obj.Header}, true
	}
	if !hasOnlyPrimRootSlot(subcls) {
		return Value{}, false
	}
	switch fnPtr {
	case StrType.dunderNew.ptr:
		if (subcls.Flags & FlagIsStrSub) == 0 {
			return Value{}, false
		}
		var s Value
		switch {
		case arg.ptr == &tagInlineStr || (arg.ptr != nil && arg.ptr.Kind == KindString):
			s = arg
		case arg.ptr != nil && arg.ptr.Kind == KindInstance:
			inst := arg.AsInstance()
			if inst.Header.Type != nil && (inst.Header.Type.Flags&FlagIsStrSub) != 0 &&
				len(inst.Slots) > 0 && inst.Slots[0].IsAnyString() {
				s = inst.Slots[0]
			} else {
				return Value{}, false
			}
		default:
			return Value{}, false
		}
		return newPrimSubInstance(subcls, s), true
	case IntType.dunderNew.ptr:
		if (subcls.Flags & FlagIsIntSub) == 0 {
			return Value{}, false
		}
		if arg.ptr == &tagInt64 {
			return newPrimSubInstance(subcls, arg), true
		}
		if arg.ptr == &tagBool {
			return newPrimSubInstance(subcls, Int64Val(int64(arg.num))), true
		}
		if arg.IsAnyString() {
			if parsed, ok := parseASCIIBase10Int64(arg.AsString()); ok {
				return newPrimSubInstance(subcls, Int64Val(parsed)), true
			}
		}
		return Value{}, false
	case BytesType.dunderNew.ptr:
		if (subcls.Flags&FlagIsBytesSub) == 0 ||
			arg.ptr == nil || arg.ptr.Kind != KindBytes ||
			(arg.ptr.Type != nil && arg.ptr.Type != BytesType) {
			return Value{}, false
		}
		return newPrimSubInstance(subcls, arg), true
	default:
		return Value{}, false
	}
}

// TryFastPrimitiveDunderNew accelerates object.__new__, str.__new__, int.__new__,
// and bytes.__new__ for zero-slot subclasses without slice boxing or generic
// ExecContext call plumbing.
func TryFastPrimitiveDunderNew(fn Value, args []Value) (Value, bool) {
	if fn.ptr == nil || len(args) == 0 || !args[0].IsType() {
		return Value{}, false
	}
	subcls := args[0].AsType()
	if fn.ptr == ObjectNewBuiltin.ptr {
		if len(args) != 1 || (subcls.Flags&(FlagHasCExtBase|FlagIsModuleSub)) != 0 ||
			(subcls.RootShape != nil && len(subcls.RootShape.Attrs) != 0) {
			return Value{}, false
		}
		return NewInstanceOfType(subcls), true
	}
	if len(args) != 2 {
		return Value{}, false
	}
	return tryFastPrimitiveDunderNew2(fn.ptr, subcls, args[1])
}
