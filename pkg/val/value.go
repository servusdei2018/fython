package val

import (
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync/atomic"
	"unsafe"
)

// Kind identifies the runtime type category of a Value.
type Kind uint8

const (
	KindNone Kind = iota
	KindBool
	KindInt64
	KindFloat64
	KindInlineStr      // Strings <= 7 bytes packed into Value.num
	KindBigInt         // Heap-allocated math/big.Int wrapper
	KindString         // Heap-allocated string > 7 bytes
	KindList           // Heap-allocated dynamic array of Value
	KindDict           // Heap-allocated hash table
	KindCode           // Heap-allocated VM bytecode object
	KindInstance       // Heap-allocated Python object instance (Shape + flat Slots)
	KindType           // Heap-allocated Python type / class object (*PyType)
	KindFunction       // Heap-allocated Python bytecode function (*PyFunction)
	KindBuiltinFunc    // Heap-allocated native Go function (*PyBuiltinFunc)
	KindBoundMethod    // Heap-allocated bound method (*PyBoundMethod)
	KindProperty       // Heap-allocated @property data descriptor (*PyProperty)
	KindSuper          // Heap-allocated super() proxy object (*PySuper)
	KindTuple          // Heap-allocated immutable tuple (*PyTuple)
	KindCell           // Heap-allocated closure Cell (*PyCell)
	KindIter           // Heap-allocated sequence/generator iterator (*PyIter)
	KindGenerator      // Heap-allocated detached generator frame (*PyGenerator)
	KindRange          // Unboxed range(start, stop) packed in Value.num
	KindHeapRange      // Heap-allocated stepped or large range (*PyRange)
	KindChan           // Heap-allocated Go channel wrapper (*PyChan)
	KindModule         // Heap-allocated Python module (*PyModule)
	KindBytes          // Heap-allocated immutable bytes (*PyBytes)
	KindByteArray      // Heap-allocated mutable bytearray (*PyByteArray)
	KindMemoryView     // Heap-allocated buffer memoryview (*PyMemoryView)
	KindSlice          // Heap-allocated slice object (*PySlice)
	KindCoroutine      // Heap-allocated detached coroutine frame (*PyCoroutine)
	KindFuture         // Heap-allocated async Future (*PyFuture)
	KindTask           // Heap-allocated async Task (*PyTask)
	KindSet            // Heap-allocated set (*PySet)
	KindExceptionGroup // Heap-allocated exception group (*PyExceptionGroup)
	KindMemberDescr    // Heap-allocated member descriptor for __slots__ (*PyMemberDescr)
	KindNotImplemented // Static sentinel for NotImplemented singleton
	KindClassMethod    // Heap-allocated classmethod descriptor (*PyClassMethod)
	KindStaticMethod   // Heap-allocated staticmethod descriptor (*PyStaticMethod)
	KindFrame          // Heap-allocated on-demand Python stack frame (*PyFrame)
	KindLocalsProxy    // Heap-allocated PEP 667 frame locals proxy (*PyLocalsProxy)
	KindTraceback      // Heap-allocated exception traceback node (*PyTraceback)
	KindWeakRef        // Heap-allocated weak reference (*PyWeakRef)
	KindWeakProxy      // Heap-allocated weak reference proxy (*PyWeakProxy)
	KindEllipsis       // Static sentinel for Ellipsis singleton
	KindMappingProxy   // Heap-allocated mappingproxy wrapper (*PyMappingProxy)
	KindNative         // Heap-allocated native Go object with custom struct
	KindComplex        // Heap-allocated complex number (*PyComplex)
	KindLazyImport     // Heap-allocated lazy import placeholder (*PyLazyImport)
	KindAsyncGenerator // Heap-allocated detached async generator frame (*PyAsyncGenerator)
	KindDictView       // Heap-allocated lazy dict view (*PyDictView)
)

// ObjectHeader Flags bitmask constants.
const (
	// FlagInterned marks a heap-allocated KindString as canonicalized in an intern pool,
	// enabling O(1) pointer-equality comparison when both strings have FlagInterned set.
	FlagInterned uint8 = 1 << 0
	// FlagDataDescriptor marks a descriptor object (such as @property or custom __set__)
	// as a data descriptor that takes precedence over instance attributes.
	FlagDataDescriptor uint8 = 1 << 1
	// FlagEphemeralSuper marks a pooled PySuper owned exclusively by a consuming
	// OP_LOAD_ATTR / OP_LOAD_METHOD / OP_CALL_METHOD_PIC site.
	FlagEphemeralSuper uint8 = 1 << 2
	// FlagEphemeralDict marks a pooled small PyDict whose ownership is bounded
	// to transient expression-stack unpacking (OP_BUILD_MAP -> OP_BUILD_MAP_UNPACK -> OP_CALL_FUNCTION_EX).
	FlagEphemeralDict uint8 = 1 << 3
	// FlagEphemeralFrameDict marks a pooled small PyDict owned by a VarKWSafe frame's
	// **kwargs local slot until that frame returns or unwinds.
	FlagEphemeralFrameDict uint8 = 1 << 4
	// FlagEphemeralCoro marks a pooled PyCoroutine owned exclusively by an await
	// or yield-from consumer.
	FlagEphemeralCoro uint8 = 1 << 5
	// FlagEphemeralGen marks a pooled PyGenerator owned exclusively by a directly
	// following OP_GET_ITER + OP_FOR_ITER[_GEN] or OP_YIELD_FROM.
	FlagEphemeralGen uint8 = 1 << 6
	// FlagEphemeralIter marks a pooled PyIter owned exclusively by OP_GET_ITER -> OP_FOR_ITER.
	FlagEphemeralIter uint8 = 1 << 7
	// FlagEphemeralAttrErr shares bit 0 on KindInstance (never KindString) for
	// pooled lazy AttributeError instances not yet bound to a variable or exc_info.
	FlagEphemeralAttrErr uint8 = FlagInterned
	// FlagEphemeralTuple shares bit 3 on KindTuple for short-lived opBuildTuple
	// results consumed immediately by OP_CALL_FUNCTION_EX or OP_UNPACK_SEQUENCE.
	FlagEphemeralTuple uint8 = FlagEphemeralDict
	// FlagEphemeralMatch shares bit 3 on KindNative/KindInstance MatchType objects
	// created for short-lived consumers; FlagEphemeralAll clears it via ClearEphemeral.
	FlagEphemeralMatch uint8 = FlagEphemeralDict
	// FlagEphemeralAll masks all ephemeral ownership flags cleared when a value
	// escapes via stack duplication or container/variable storage.
	FlagEphemeralAll uint8 = FlagEphemeralSuper | FlagEphemeralDict | FlagEphemeralFrameDict | FlagEphemeralCoro | FlagEphemeralGen | FlagEphemeralIter
)

// ClearEphemeral clears any ephemeral ownership flags on v when v is stored
// into a variable or container or duplicated on the evaluation stack.
func ClearEphemeral(v Value) {
	if hdr := v.HeaderPtr(); hdr != nil {
		if (hdr.Flags & FlagEphemeralAll) != 0 {
			hdr.Flags &^= FlagEphemeralAll
		}
		if hdr.Kind == KindInstance && (hdr.Flags&FlagEphemeralAttrErr) != 0 {
			hdr.Flags &^= FlagEphemeralAttrErr
		}
	}
}

const (
	// FlagForbidDynamicAttrs marks a type whose instances forbid dynamic attribute addition (due to __slots__).
	FlagForbidDynamicAttrs uint32 = 1 << 2
	// FlagCustomGetAttribute marks a type that defines a custom __getattribute__ requiring inline cache bypass.
	FlagCustomGetAttribute uint32 = 1 << 3
	// FlagHeapType marks a dynamically constructed Python class (as opposed to a static built-in type).
	FlagHeapType uint32 = 1 << 4
	// FlagInitSubclassKwDone marks that __init_subclass__ has already been invoked with keyword arguments.
	FlagInitSubclassKwDone uint32 = 1 << 5
	// FlagCustomSetAttr marks a type that defines a custom __setattr__ requiring inline cache bypass.
	FlagCustomSetAttr uint32 = 1 << 6
	// FlagHasCExtBase marks a type whose MRO contains a C-extension type with Basicsize > 16.
	FlagHasCExtBase uint32 = 1 << 7
	// FlagIsModuleSub marks ModuleType and any subclass of ModuleType.
	FlagIsModuleSub uint32 = 1 << 8
	// FlagIsStrSub marks any strict subclass of StrType.
	FlagIsStrSub uint32 = 1 << 9
	// FlagIsIntSub marks any strict subclass of IntType.
	FlagIsIntSub uint32 = 1 << 10
	// FlagIsBytesSub marks any strict subclass of BytesType.
	FlagIsBytesSub uint32 = 1 << 11
	// FlagIsTupleSub marks any strict subclass of TupleType.
	FlagIsTupleSub uint32 = 1 << 12
	// FlagDefaultIntEq marks a strict int subclass whose resolved __eq__ is IntType's built-in int.__eq__.
	FlagDefaultIntEq uint32 = 1 << 13
	// FlagDefaultStrEq marks a strict str subclass whose resolved __eq__ is StrType's built-in str.__eq__.
	FlagDefaultStrEq uint32 = 1 << 14
)

// String returns the human-readable name of the Kind.
func (k Kind) String() string {
	switch k {
	case KindNone:
		return "NoneType"
	case KindBool:
		return "bool"
	case KindInt64:
		return "int"
	case KindFloat64:
		return "float"
	case KindInlineStr, KindString:
		return "str"
	case KindBigInt:
		return "bigint"
	case KindList:
		return "list"
	case KindDict:
		return "dict"
	case KindCode:
		return "code"
	case KindInstance:
		return "instance"
	case KindType:
		return "type"
	case KindFunction:
		return "function"
	case KindBuiltinFunc:
		return "builtin_function_or_method"
	case KindBoundMethod:
		return "method"
	case KindProperty:
		return "property"
	case KindSuper:
		return "super"
	case KindTuple:
		return "tuple"
	case KindCell:
		return "cell"
	case KindIter:
		return "iterator"
	case KindGenerator:
		return "generator"
	case KindRange, KindHeapRange:
		return "range"
	case KindChan:
		return "channel"
	case KindModule:
		return "module"
	case KindBytes:
		return "bytes"
	case KindByteArray:
		return "bytearray"
	case KindMemoryView:
		return "memoryview"
	case KindSlice:
		return "slice"
	case KindCoroutine:
		return "coroutine"
	case KindFuture:
		return "Future"
	case KindTask:
		return "Task"
	case KindSet:
		return "set"
	case KindExceptionGroup:
		return "ExceptionGroup"
	case KindMemberDescr:
		return "member_descriptor"
	case KindNotImplemented:
		return "NotImplementedType"
	case KindClassMethod:
		return "classmethod"
	case KindStaticMethod:
		return "staticmethod"
	case KindFrame:
		return "frame"
	case KindLocalsProxy:
		return "FrameLocalsProxy"
	case KindTraceback:
		return "traceback"
	case KindWeakRef:
		return "ReferenceType"
	case KindWeakProxy:
		return "ProxyType"
	case KindEllipsis:
		return "ellipsis"
	case KindMappingProxy:
		return "mappingproxy"
	case KindNative:
		return "object"
	case KindComplex:
		return "complex"
	case KindLazyImport:
		return "lazy_import"
	case KindDictView:
		return "dict_view"
	default:
		return "unknown"
	}
}

// ObjectHeader is placed at byte offset 0 of every heap-allocated Python object,
// and is also instantiated as package-level static sentinels for unboxed primitives.
type ObjectHeader struct {
	Kind  Kind
	Flags uint8
	_     uint16
	Hash  uint32
	Type  *PyType
}

// Value is an exact 16-byte tagged value representation.
// Unboxed primitives store their payload in num and point ptr at a static sentinel ObjectHeader.
// Heap-allocated objects point ptr at their offset-0 ObjectHeader.
type Value struct {
	num uint64        // Unboxed 64-bit payload
	ptr *ObjectHeader // Points to static sentinel for primitives, or offset-0 header for heap objects
}

// Compile-time assertion that Value is exactly 16 bytes.
var (
	_ [16 - unsafe.Sizeof(Value{})]byte
	_ [unsafe.Sizeof(Value{}) - 16]byte
)

// Static sentinel headers for unboxed primitive types.
var (
	tagNone           = ObjectHeader{Kind: KindNone}
	tagBool           = ObjectHeader{Kind: KindBool}
	tagInt64          = ObjectHeader{Kind: KindInt64}
	tagFloat64        = ObjectHeader{Kind: KindFloat64}
	tagInlineStr      = ObjectHeader{Kind: KindInlineStr}
	tagUnbound        = ObjectHeader{Kind: KindNone}
	tagRange          = ObjectHeader{Kind: KindRange}
	tagNotImplemented = ObjectHeader{Kind: KindNotImplemented}
	tagEllipsis       = ObjectHeader{Kind: KindEllipsis}
)

// NoneVal constructs the singleton None Value (0 allocations).
func NoneVal() Value {
	return Value{num: 0, ptr: &tagNone}
}

// NotImplementedVal constructs the singleton NotImplemented Value (0 allocations).
func NotImplementedVal() Value {
	return Value{num: 0, ptr: &tagNotImplemented}
}

// RawNum returns the unboxed 64-bit payload of v.
func (v Value) RawNum() uint64 {
	return v.num
}

// IsNotImplemented reports whether v is the NotImplemented singleton via pointer equality.
func (v Value) IsNotImplemented() bool {
	return v.ptr == &tagNotImplemented
}

// EllipsisVal constructs the singleton Ellipsis Value (0 allocations).
func EllipsisVal() Value {
	return Value{num: 0, ptr: &tagEllipsis}
}

// IsEllipsis reports whether v is the Ellipsis singleton via pointer equality.
func (v Value) IsEllipsis() bool {
	return v.ptr == &tagEllipsis
}

// UnboundVal constructs a zero-allocation internal sentinel for unbound method receivers in OP_LOAD_METHOD.
func UnboundVal() Value {
	return Value{num: 0, ptr: &tagUnbound}
}

// IsUnbound reports whether v is the unbound receiver sentinel or uninitialized slot.
func (v Value) IsUnbound() bool {
	return v.ptr == &tagUnbound || v.ptr == nil
}

// BoolVal constructs an unboxed boolean Value (0 allocations).
func BoolVal(b bool) Value {
	var n uint64
	if b {
		n = 1
	}
	return Value{num: n, ptr: &tagBool}
}

// Int64Val constructs an unboxed 64-bit signed integer Value (0 allocations).
func Int64Val(i int64) Value {
	return Value{num: uint64(i), ptr: &tagInt64}
}

// Float64Val constructs an unboxed IEEE-754 float64 Value (0 allocations).
func Float64Val(f float64) Value {
	return Value{num: math.Float64bits(f), ptr: &tagFloat64}
}

// ObjectVal constructs a Value referencing an offset-0 ObjectHeader on the heap.
func ObjectVal(hdr *ObjectHeader) Value {
	return Value{num: 0, ptr: hdr}
}

// Kind returns the Value's Kind directly from its ObjectHeader.
func (v Value) Kind() Kind {
	if v.ptr == nil {
		return KindNone
	}
	return v.ptr.Kind
}

// Type resolves the Value to its *PyType (either via v.ptr.Type or the static builtinTypes lookup table).
func (v Value) Type() *PyType {
	if v.ptr == nil {
		return NoneType
	}
	if t := v.ptr.Type; t != nil {
		return t
	}
	return builtinTypes[v.ptr.Kind]
}

// HeaderPtr returns the underlying *ObjectHeader pointer (sentinel or offset-0 heap header).
func (v Value) HeaderPtr() *ObjectHeader {
	return v.ptr
}

// IdentityID returns a stable Python id(obj) integer. Heap objects use their
// header pointer; unboxed primitives (int64, float64, bool, inline str) mix
// their tag pointer with their payload so distinct values have distinct IDs.
func IdentityID(v Value) int64 {
	if v.ptr == &tagInt64 || v.ptr == &tagFloat64 || v.ptr == &tagBool || v.ptr == &tagInlineStr {
		tag := uint64(uintptr(unsafe.Pointer(v.ptr)))
		mixed := (v.num ^ (v.num >> 30)) * 0xbf58476d1ce4e5b9
		mixed ^= (mixed >> 27)
		mixed *= 0x94d049bb133111eb
		mixed ^= (mixed >> 31)
		// Set bit 60 (outside 48-bit user-space heap addresses) and keep positive.
		return int64(((tag ^ mixed) & ((1 << 60) - 1)) | (1 << 60))
	}
	return int64(uintptr(unsafe.Pointer(v.ptr)))
}

// AsPointer returns the unsafe.Pointer to the underlying heap object header.
func AsPointer(v Value) unsafe.Pointer {
	return unsafe.Pointer(v.ptr)
}

// IsNone reports whether v is None via a single pointer equality check.
func (v Value) IsNone() bool {
	return v.ptr == &tagNone
}

// IsBool reports whether v is an unboxed bool via a single pointer equality check.
func (v Value) IsBool() bool {
	return v.ptr == &tagBool
}

// IsInt64 reports whether v is an unboxed int64 via a single pointer equality check.
func (v Value) IsInt64() bool {
	return v.ptr == &tagInt64
}

// IsFloat64 reports whether v is an unboxed float64 via a single pointer equality check.
func (v Value) IsFloat64() bool {
	return v.ptr == &tagFloat64
}

// IsInlineStr reports whether v is an inline small string (<= 7 bytes) via a single pointer equality check.
func (v Value) IsInlineStr() bool {
	return v.ptr == &tagInlineStr
}

// IsBigInt reports whether v is a heap-allocated arbitrary-precision integer.
func (v Value) IsBigInt() bool {
	return v.ptr != nil && v.ptr.Kind == KindBigInt
}

// IsString reports whether v is a heap-allocated string (> 7 bytes).
func (v Value) IsString() bool {
	return v.ptr != nil && v.ptr.Kind == KindString
}

// IsAnyString reports whether v is an inline string, a heap string, or a str subclass instance.
func (v Value) IsAnyString() bool {
	if v.ptr == &tagInlineStr {
		return true
	}
	if v.ptr == nil {
		return false
	}
	if v.ptr.Kind == KindString {
		return true
	}
	if v.ptr.Kind == KindInstance {
		inst := (*PyInstance)(unsafe.Pointer(v.ptr))
		if inst.Header.Type != nil && StrType != nil && IsSubclass(inst.Header.Type, StrType) {
			return len(inst.Slots) > 0 && inst.Slots[0].IsAnyString()
		}
	}
	return false
}

// IsList reports whether v is a heap-allocated PyList.
func (v Value) IsList() bool {
	return v.ptr != nil && v.ptr.Kind == KindList
}

// IsDict reports whether v is a heap-allocated PyDict.
func (v Value) IsDict() bool {
	return v.ptr != nil && v.ptr.Kind == KindDict
}

func (v Value) IsCode() bool {
	return v.ptr != nil && v.ptr.Kind == KindCode
}

// IsInstance reports whether v is a heap-allocated PyInstance.
func (v Value) IsInstance() bool {
	return v.ptr != nil && v.ptr.Kind == KindInstance
}

// IsType reports whether v is a heap-allocated PyType.
func (v Value) IsType() bool {
	return v.ptr != nil && v.ptr.Kind == KindType
}

// IsFunction reports whether v is a heap-allocated PyFunction.
func (v Value) IsFunction() bool {
	return v.ptr != nil && v.ptr.Kind == KindFunction
}

// IsBuiltinFunc reports whether v is a heap-allocated PyBuiltinFunc.
func (v Value) IsBuiltinFunc() bool {
	return v.ptr != nil && v.ptr.Kind == KindBuiltinFunc
}

// IsBoundMethod reports whether v is a heap-allocated PyBoundMethod.
func (v Value) IsBoundMethod() bool {
	return v.ptr != nil && v.ptr.Kind == KindBoundMethod
}

// IsProperty reports whether v is a heap-allocated PyProperty.
func (v Value) IsProperty() bool {
	return v.ptr != nil && v.ptr.Kind == KindProperty
}

// IsSuper reports whether v is a heap-allocated PySuper.
func (v Value) IsSuper() bool {
	return v.ptr != nil && v.ptr.Kind == KindSuper
}

// IsTuple reports whether v is a heap-allocated PyTuple.
func (v Value) IsTuple() bool {
	return v.ptr != nil && v.ptr.Kind == KindTuple
}

// IsMemberDescr reports whether v is a heap-allocated PyMemberDescr.
func (v Value) IsMemberDescr() bool {
	return v.ptr != nil && v.ptr.Kind == KindMemberDescr
}

// IsClassMethod reports whether v is a heap-allocated PyClassMethod.
func (v Value) IsClassMethod() bool {
	return v.ptr != nil && v.ptr.Kind == KindClassMethod
}

// IsStaticMethod reports whether v is a heap-allocated PyStaticMethod.
func (v Value) IsStaticMethod() bool {
	return v.ptr != nil && v.ptr.Kind == KindStaticMethod
}

// IsCell reports whether v is a heap-allocated PyCell.
func (v Value) IsCell() bool {
	return v.ptr != nil && v.ptr.Kind == KindCell
}

// IsIter reports whether v is a heap-allocated PyIter.
func (v Value) IsIter() bool {
	return v.ptr != nil && v.ptr.Kind == KindIter
}

// IsGenerator reports whether v is a heap-allocated PyGenerator.
func (v Value) IsGenerator() bool {
	return v.ptr != nil && v.ptr.Kind == KindGenerator
}

// IsCoroutine reports whether v is a heap-allocated PyCoroutine.
func (v Value) IsCoroutine() bool {
	return v.ptr != nil && v.ptr.Kind == KindCoroutine
}

// IsAsyncGenerator reports whether v is a heap-allocated PyAsyncGenerator.
func (v Value) IsAsyncGenerator() bool {
	return v.ptr != nil && v.ptr.Kind == KindAsyncGenerator
}

// IsFuture reports whether v is a heap-allocated PyFuture.
func (v Value) IsFuture() bool {
	return v.ptr != nil && v.ptr.Kind == KindFuture
}

// IsTask reports whether v is a heap-allocated PyTask.
func (v Value) IsTask() bool {
	return v.ptr != nil && v.ptr.Kind == KindTask
}

func (v Value) IsFrame() bool {
	return v.ptr != nil && v.ptr.Kind == KindFrame
}

func (v Value) IsLocalsProxy() bool {
	return v.ptr != nil && v.ptr.Kind == KindLocalsProxy
}

func (v Value) IsTraceback() bool {
	return v.ptr != nil && v.ptr.Kind == KindTraceback
}

func (v Value) IsWeakRef() bool {
	return v.ptr != nil && v.ptr.Kind == KindWeakRef
}

func (v Value) IsWeakProxy() bool {
	return v.ptr != nil && v.ptr.Kind == KindWeakProxy
}

// IsChan reports whether v is a heap-allocated PyChan.
func (v Value) IsChan() bool {
	return v.ptr != nil && v.ptr.Kind == KindChan
}

// IsModule reports whether v is a heap-allocated PyModule.
func (v Value) IsModule() bool {
	return v.ptr != nil && v.ptr.Kind == KindModule
}

// AsModule performs an offset-0 downcast from Value to *PyModule.
func (v Value) AsModule() *PyModule {
	return (*PyModule)(unsafe.Pointer(v.ptr))
}

// IsBytes reports whether v is a heap-allocated PyBytes.
func (v Value) IsBytes() bool {
	return v.ptr != nil && v.ptr.Kind == KindBytes
}

// AsBytes performs an offset-0 downcast from Value to *PyBytes.
func (v Value) AsBytes() *PyBytes {
	return (*PyBytes)(unsafe.Pointer(v.ptr))
}

func unwrapBytesData(v Value) ([]byte, bool) {
	if v.ptr == nil {
		return nil, false
	}
	switch v.ptr.Kind {
	case KindBytes:
		return v.AsBytes().Data, true
	case KindByteArray:
		return v.AsByteArray().Bytes(), true
	case KindMemoryView:
		return v.AsMemoryView().Bytes(), true
	case KindInstance:
		inst := v.AsInstance()
		if inst.Header.Type != nil && BytesType != nil && IsSubclass(inst.Header.Type, BytesType) &&
			len(inst.Slots) > 0 && inst.Slots[0].IsBytes() {
			return inst.Slots[0].AsBytes().Data, true
		}
	}
	return nil, false
}

// IsByteArray reports whether v is a heap-allocated PyByteArray.
func (v Value) IsByteArray() bool {
	return v.ptr != nil && v.ptr.Kind == KindByteArray
}

// AsByteArray performs an offset-0 downcast from Value to *PyByteArray.
func (v Value) AsByteArray() *PyByteArray {
	return (*PyByteArray)(unsafe.Pointer(v.ptr))
}

// IsMemoryView reports whether v is a heap-allocated PyMemoryView.
func (v Value) IsMemoryView() bool {
	return v.ptr != nil && v.ptr.Kind == KindMemoryView
}

// AsMemoryView performs an offset-0 downcast from Value to *PyMemoryView.
func (v Value) AsMemoryView() *PyMemoryView {
	return (*PyMemoryView)(unsafe.Pointer(v.ptr))
}

// AsCInstance performs an offset-0 downcast from Value to *PyCInstance (C extension instance).
func (v Value) AsCInstance() *PyCInstance {
	return (*PyCInstance)(unsafe.Pointer(v.ptr))
}

// IsCInstance reports whether v is a C extension instance (KindNative with PyCInstance header).
func (v Value) IsCInstance() bool {
	if v.ptr == nil || v.ptr.Kind != KindNative {
		return false
	}
	if v.ptr.Type == nil {
		return false
	}
	return v.ptr.Type.Basicsize > 16 || v.ptr.Type.Native != nil || (v.ptr.Type.Flags&FlagHasCExtBase) != 0
}

// IsSlice reports whether v is a heap-allocated PySlice.
func (v Value) IsSlice() bool {
	return v.ptr != nil && v.ptr.Kind == KindSlice
}

// AsSlice performs an offset-0 downcast from Value to *PySlice.
func (v Value) AsSlice() *PySlice {
	return (*PySlice)(unsafe.Pointer(v.ptr))
}

// IsSet reports whether v is a heap-allocated PySet.
func (v Value) IsSet() bool {
	return v.ptr != nil && v.ptr.Kind == KindSet
}

// AsSet performs an offset-0 downcast from Value to *PySet.
func (v Value) AsSet() *PySet {
	return (*PySet)(unsafe.Pointer(v.ptr))
}

// IsExceptionGroup reports whether v is a heap-allocated PyExceptionGroup.
func (v Value) IsExceptionGroup() bool {
	return v.ptr != nil && v.ptr.Kind == KindExceptionGroup
}

// AsExceptionGroup performs an offset-0 downcast from Value to *PyExceptionGroup.
func (v Value) AsExceptionGroup() *PyExceptionGroup {
	return (*PyExceptionGroup)(unsafe.Pointer(v.ptr))
}

// IsRange reports whether v is an unboxed range Value.
func (v Value) IsRange() bool {
	return v.ptr == &tagRange
}

// RangeVal constructs a zero-allocation unboxed range(start, stop) Value.
func RangeVal(start, stop int32) Value {
	return Value{
		num: (uint64(uint32(start)) << 32) | uint64(uint32(stop)),
		ptr: &tagRange,
	}
}

// RangeStart returns the start index of an unboxed range Value.
func (v Value) RangeStart() int32 {
	return int32(v.num >> 32)
}

// RangeStop returns the stop index of an unboxed range Value.
func (v Value) RangeStop() int32 {
	return int32(v.num)
}

// IsHeapRange reports whether v is a heap-allocated *PyRange Value.
func (v Value) IsHeapRange() bool {
	return v.ptr != nil && v.ptr.Kind == KindHeapRange
}

// AsHeapRange returns the underlying *PyRange of a KindHeapRange Value.
func (v Value) AsHeapRange() *PyRange {
	return (*PyRange)(unsafe.Pointer(v.ptr))
}

// NewHeapRangeVal allocates a *PyRange for stepped or out-of-int32 ranges.
func NewHeapRangeVal(start, stop, step int64) Value {
	r := &PyRange{
		Header: ObjectHeader{Kind: KindHeapRange, Type: RangeType},
		Start:  start,
		Stop:   stop,
		Step:   step,
	}
	return ObjectVal(&r.Header)
}

// RangeBounds extracts (start, stop, step, true) from either an unboxed
// RangeVal or a heap *PyRange.
func (v Value) RangeBounds() (start, stop, step int64, ok bool) {
	if v.ptr == &tagRange {
		return int64(v.RangeStart()), int64(v.RangeStop()), 1, true
	}
	if v.ptr != nil && v.ptr.Kind == KindHeapRange {
		r := (*PyRange)(unsafe.Pointer(v.ptr))
		return r.Start, r.Stop, r.Step, true
	}
	return 0, 0, 0, false
}

// IsDataDescriptor reports whether v has FlagDataDescriptor set in its ObjectHeader.
func (v Value) IsDataDescriptor() bool {
	return v.ptr != nil && (v.ptr.Flags&FlagDataDescriptor) != 0
}

// IsInterned reports whether v has FlagInterned set in its ObjectHeader, or is an inline string.
func (v Value) IsInterned() bool {
	return v.ptr == &tagInlineStr || (v.ptr != nil && (v.ptr.Flags&FlagInterned) != 0)
}

// AsBool extracts the boolean payload from a KindBool Value.
func (v Value) AsBool() bool {
	return v.num != 0
}

// AsInt64 extracts the int64 payload from a KindInt64 Value.
func (v Value) AsInt64() int64 {
	return int64(v.num)
}

// AsFloat64 extracts the float64 payload from a KindFloat64 Value.
func (v Value) AsFloat64() float64 {
	return math.Float64frombits(v.num)
}

// IsTruthy evaluates Python truthiness of v without heap allocation.
func (v Value) IsTruthy() bool {
	if v.ptr == &tagBool || v.ptr == &tagInt64 {
		return v.num != 0
	}
	return v.isTruthySlowCtx(nil)
}

// IsTruthyCtx evaluates Python truthiness of v using ctx for any __bool__ or
// __len__ dunder invocation, avoiding standalone VM acquisition when called
// from an active VM.
func (v Value) IsTruthyCtx(ctx *ExecContext) bool {
	if v.ptr == &tagBool || v.ptr == &tagInt64 {
		return v.num != 0
	}
	return v.isTruthySlowCtx(ctx)
}

//go:noinline
func (v Value) isTruthySlowCtx(ctx *ExecContext) bool {
	if v.ptr == nil || v.ptr == &tagNone {
		return false
	}
	if v.ptr.Kind == KindWeakProxy {
		t, ok := weakProxyGetTarget(ctx, v)
		if !ok {
			return false
		}
		return t.IsTruthyCtx(ctx)
	}
	if v.ptr == &tagInlineStr {
		return (v.num & 0xFF) != 0
	}
	if v.ptr == &tagFloat64 {
		return math.Float64frombits(v.num) != 0.0
	}
	switch v.ptr.Kind {
	case KindBigInt:
		return v.AsBigInt().Val.Sign() != 0
	case KindString:
		return len(v.AsStringObj().Data) > 0
	case KindList:
		return len(v.AsList().Items) > 0
	case KindDict:
		return v.AsDict().Len() > 0
	case KindDictView:
		return v.AsDictView().Dict.Len() > 0
	case KindSet:
		return v.AsSet().Len() > 0
	case KindTuple:
		return len(v.AsTuple().Items) > 0
	case KindBytes:
		return len(v.AsBytes().Data) > 0
	case KindByteArray:
		return len(v.AsByteArray().Bytes()) > 0
	case KindMemoryView:
		return len(v.AsMemoryView().Bytes()) > 0
	case KindSlice:
		return true
	case KindComplex:
		c := v.AsComplex()
		return c.Real != 0 || c.Imag != 0
	case KindInstance, KindNative:
		return objectTruthyCtx(ctx, v)
	default:
		return true
	}
}

// objectTruthyCtx applies cached __bool__, then __len__ (via SqLen), to
// instances and native objects using ctx when available.
func objectTruthyCtx(ctx *ExecContext, v Value) bool {
	t := v.Type()
	if t == nil {
		return true
	}
	if fn := t.dunderBool; fn.ptr != nil {
		var res Value
		if fn.IsFunction() || fn.IsBuiltinFunc() {
			res = ctx.Invoke1(fn, v)
		} else if descrGet := fn.Type().Slots.TpDescrGet; descrGet != nil {
			bound := descrGet(ctx, fn, v, t)
			res = ctx.Invoke0(bound)
		} else {
			res = ctx.Invoke1(fn, v)
		}
		if ctx != nil && ctx.HasException() {
			return false
		}
		return res.IsTruthy()
	}
	if sqLen := t.Slots.SqLen; sqLen != nil {
		return sqLen(ctx, v) != 0
	}
	return true
}

// hasCustomEq reports whether v's type defines a non-default __eq__ that must be
// dispatched via RichCompare rather than handled by equalsDefaultPrimSub.
func hasCustomEq(v Value) bool {
	tp := v.Type()
	if tp == nil || tp.dunderEq.ptr == nil {
		return false
	}
	if tp == IntType || tp == BoolType || tp == FloatType || tp == BigIntType || tp == ComplexType || tp == StrType {
		return false
	}
	if (tp.Flags & (FlagDefaultIntEq | FlagDefaultStrEq)) != 0 {
		return false
	}
	return true
}

// equalsDefaultPrimSub provides a zero-allocation fast path for equality comparisons
// involving int or str subclasses that inherit built-in int.__eq__ or str.__eq__.
// Returns (equal, true) when resolved without dunder dispatch, or (false, false)
// to fall back to RichCompare.
func equalsDefaultPrimSub(a, b Value) (bool, bool) {
	if a.ptr == nil || b.ptr == nil {
		return false, false
	}
	if a.ptr.Kind == KindMappingProxy || b.ptr.Kind == KindMappingProxy {
		return false, false
	}

	aFlags := uint32(0)
	if a.ptr.Kind == KindInstance && a.ptr.Type != nil {
		aFlags = a.ptr.Type.Flags
	}
	bFlags := uint32(0)
	if b.ptr.Kind == KindInstance && b.ptr.Type != nil {
		bFlags = b.ptr.Type.Flags
	}

	aIsIntSub := (aFlags & FlagDefaultIntEq) != 0
	bIsIntSub := (bFlags & FlagDefaultIntEq) != 0
	if aIsIntSub || bIsIntSub {
		if (!aIsIntSub && hasCustomEq(a)) || (!bIsIntSub && hasCustomEq(b)) {
			return false, false
		}
		ua := a
		if aIsIntSub {
			inst := (*PyInstance)(unsafe.Pointer(a.ptr))
			if len(inst.Slots) == 0 {
				return false, false
			}
			inner := inst.Slots[0]
			if inner.ptr != &tagInt64 && (inner.ptr == nil || inner.ptr.Kind != KindBigInt) {
				return false, false
			}
			ua = inner
		}
		ub := b
		if bIsIntSub {
			inst := (*PyInstance)(unsafe.Pointer(b.ptr))
			if len(inst.Slots) == 0 {
				return false, false
			}
			inner := inst.Slots[0]
			if inner.ptr != &tagInt64 && (inner.ptr == nil || inner.ptr.Kind != KindBigInt) {
				return false, false
			}
			ub = inner
		}
		if ua.ptr == &tagInt64 && ub.ptr == &tagInt64 {
			return ua.num == ub.num, true
		}
		if ua.ptr.Kind == KindComplex || ub.ptr.Kind == KindComplex {
			if r, ok := complexCompare(ua, ub, CmpEQ); ok {
				return r.AsBool(), true
			}
			return false, false
		}
		aNum := ua.ptr == &tagInt64 || ua.ptr == &tagBool || ua.ptr == &tagFloat64 || ua.ptr.Kind == KindBigInt
		bNum := ub.ptr == &tagInt64 || ub.ptr == &tagBool || ub.ptr == &tagFloat64 || ub.ptr.Kind == KindBigInt
		if aNum && bNum {
			return equalsStructural(ua, ub), true
		}
		return false, true
	}

	aIsStrSub := (aFlags & FlagDefaultStrEq) != 0
	bIsStrSub := (bFlags & FlagDefaultStrEq) != 0
	if aIsStrSub || bIsStrSub {
		if (!aIsStrSub && hasCustomEq(a)) || (!bIsStrSub && hasCustomEq(b)) {
			return false, false
		}
		ua := a
		if aIsStrSub {
			inst := (*PyInstance)(unsafe.Pointer(a.ptr))
			if len(inst.Slots) == 0 {
				return false, false
			}
			inner := inst.Slots[0]
			if inner.ptr != &tagInlineStr && (inner.ptr == nil || inner.ptr.Kind != KindString) {
				return false, false
			}
			ua = inner
		}
		ub := b
		if bIsStrSub {
			inst := (*PyInstance)(unsafe.Pointer(b.ptr))
			if len(inst.Slots) == 0 {
				return false, false
			}
			inner := inst.Slots[0]
			if inner.ptr != &tagInlineStr && (inner.ptr == nil || inner.ptr.Kind != KindString) {
				return false, false
			}
			ub = inner
		}
		if (ua.ptr == &tagInlineStr || ua.ptr.Kind == KindString) &&
			(ub.ptr == &tagInlineStr || ub.ptr.Kind == KindString) {
			return StringEquals(ua, ub), true
		}
		return false, true
	}

	return false, false
}

// Equals performs Python value equality comparison (a == b).
func Equals(a, b Value) bool {
	if a.ptr == b.ptr {
		if a.ptr == &tagInt64 || a.ptr == &tagBool || a.ptr == &tagNone || a.ptr == &tagInlineStr {
			return a.num == b.num
		}
		if a.ptr == &tagFloat64 {
			return math.Float64frombits(a.num) == math.Float64frombits(b.num)
		}
		// Identical heap object pointer.
		return true
	}

	if (a.ptr != nil && a.ptr.Kind == KindInstance) || (b.ptr != nil && b.ptr.Kind == KindInstance) {
		if eq, handled := equalsDefaultPrimSub(a, b); handled {
			return eq
		}
	}

	// Custom __eq__ dispatch on user classes
	if (a.Type() != nil && a.Type().dunderEq.ptr != nil) || (b.Type() != nil && b.Type().dunderEq.ptr != nil) {
		res := RichCompare(nil, a, b, CmpEQ)
		return res.IsTruthy()
	}

	return equalsStructural(a, b)
}

func equalsStructural(a, b Value) bool {
	if a.ptr == b.ptr {
		if a.ptr == &tagInt64 || a.ptr == &tagBool || a.ptr == &tagNone || a.ptr == &tagInlineStr {
			return a.num == b.num
		}
		if a.ptr == &tagFloat64 {
			return math.Float64frombits(a.num) == math.Float64frombits(b.num)
		}
		return true
	}

	// Fast path: two distinct interned heap strings can never be equal.
	if (a.ptr.Flags & b.ptr.Flags & FlagInterned) != 0 {
		return false
	}

	if (a.ptr == &tagInlineStr || a.ptr.Kind == KindString) &&
		(b.ptr == &tagInlineStr || b.ptr.Kind == KindString) {
		return StringEquals(a, b)
	}

	// String comparison across inline, heap strings, and string subclasses.
	if a.IsAnyString() && b.IsAnyString() {
		return a.AsString() == b.AsString()
	}

	// Binary data types comparison (bytes, bytearray, memoryview, bytes subclasses).
	if bufA, okA := unwrapBytesData(a); okA {
		if bufB, okB := unwrapBytesData(b); okB {
			return bytes.Equal(bufA, bufB)
		}
	}
	if a.ptr.Kind == KindSlice && b.ptr.Kind == KindSlice {
		sa := a.AsSlice()
		sb := b.AsSlice()
		return Equals(sa.Start, sb.Start) && Equals(sa.Stop, sb.Stop) && Equals(sa.Step, sb.Step)
	}
	if a.ptr.Kind == KindTuple && b.ptr.Kind == KindTuple {
		ia := a.AsTuple().Items
		ib := b.AsTuple().Items
		if len(ia) != len(ib) {
			return false
		}
		for i := range ia {
			if !Equals(ia[i], ib[i]) {
				return false
			}
		}
		return true
	}
	if a.ptr.Kind == KindList && b.ptr.Kind == KindList {
		ia := a.AsList().Items
		ib := b.AsList().Items
		if len(ia) != len(ib) {
			return false
		}
		for i := range ia {
			if !Equals(ia[i], ib[i]) {
				return false
			}
		}
		return true
	}
	if a.ptr.Kind == KindBoundMethod && b.ptr.Kind == KindBoundMethod {
		bma := a.AsBoundMethod()
		bmb := b.AsBoundMethod()
		return Equals(bma.Self, bmb.Self) && Equals(bma.Func, bmb.Func)
	}
	if a.ptr.Kind == KindMappingProxy && b.ptr.Kind == KindMappingProxy {
		return equalsStructural(a.AsMappingProxy().Mapping, b.AsMappingProxy().Mapping)
	}
	if a.ptr.Kind == KindDict && b.ptr.Kind == KindDict {
		da := a.AsDict()
		db := b.AsDict()
		if da.Len() != db.Len() {
			return false
		}
		for _, item := range da.Items() {
			vb, ok := db.Get(item.Key)
			if !ok || !Equals(item.Value, vb) {
				return false
			}
		}
		return true
	}
	if a.ptr.Kind == KindSet && b.ptr.Kind == KindSet {
		sa := a.AsSet()
		sb := b.AsSet()
		return sa.Len() == sb.Len() && sa.IsSubset(sb)
	}

	// Numeric cross-type equality (int64, float64, bool, bigint).
	if a.ptr == &tagInt64 && b.ptr == &tagFloat64 {
		return float64(int64(a.num)) == math.Float64frombits(b.num)
	}
	if a.ptr == &tagFloat64 && b.ptr == &tagInt64 {
		return math.Float64frombits(a.num) == float64(int64(b.num))
	}
	if a.ptr == &tagInt64 && b.ptr == &tagBool {
		return a.num == b.num
	}
	if a.ptr == &tagBool && b.ptr == &tagInt64 {
		return a.num == b.num
	}
	if a.ptr == &tagFloat64 && b.ptr == &tagBool {
		return math.Float64frombits(a.num) == float64(b.num)
	}
	if a.ptr == &tagBool && b.ptr == &tagFloat64 {
		return float64(a.num) == math.Float64frombits(b.num)
	}
	if a.ptr.Kind == KindBigInt && b.ptr.Kind == KindBigInt {
		return a.AsBigInt().Val.Cmp(&b.AsBigInt().Val) == 0
	}
	if a.ptr.Kind == KindBigInt && (b.ptr == &tagInt64 || b.ptr == &tagBool) {
		bi := int64(b.num)
		return a.AsBigInt().Val.IsInt64() && a.AsBigInt().Val.Int64() == bi
	}
	if (a.ptr == &tagInt64 || a.ptr == &tagBool) && b.ptr.Kind == KindBigInt {
		ai := int64(a.num)
		return b.AsBigInt().Val.IsInt64() && b.AsBigInt().Val.Int64() == ai
	}
	if a.ptr.Kind == KindBigInt && b.ptr == &tagFloat64 {
		f, _ := a.AsBigInt().Val.Float64()
		return f == math.Float64frombits(b.num)
	}
	if a.ptr == &tagFloat64 && b.ptr.Kind == KindBigInt {
		f, _ := b.AsBigInt().Val.Float64()
		return math.Float64frombits(a.num) == f
	}

	return false
}

// mix64To32 folds a 64-bit value into a non-zero 32-bit hash in registers (0 allocations).
func mix64To32(x uint64) uint32 {
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	x *= 0xc4ceb9fe1a85ec53
	x ^= x >> 33
	h := uint32(x)
	if h == 0 {
		return 1
	}
	return h
}

// HashValue computes the 32-bit hash of v with 0 heap allocations.
// Enforces Python numeric hash equivalence: for any int64 i, float64 f, and bool b
// where float64(i) == f, HashValue(i) == HashValue(f) == HashValue(b).
var objectIdentityHashSeq atomic.Uint64

// ObjectIdentityHash lazily assigns and caches a process-unique identity hash
// in ObjectHeader.Hash. The CAS loop is race-free for concurrent hashing.
func ObjectIdentityHash(v Value) uint32 {
	h := v.HeaderPtr()
	if h == nil {
		return 0
	}
	for {
		if existing := atomic.LoadUint32(&h.Hash); existing != 0 {
			return existing
		}
		seq := objectIdentityHashSeq.Add(1)
		x := seq*0x9e3779b97f4a7c15 ^ uint64(uintptr(unsafe.Pointer(h)))*0xbf58476d1ce4e5b9
		x ^= x >> 33
		x *= 0xff51afd7ed558ccd
		x ^= x >> 33
		hv := uint32(x ^ (x >> 32))
		if hv == 0 {
			hv = 1
		}
		if atomic.CompareAndSwapUint32(&h.Hash, 0, hv) {
			return hv
		}
	}
}

func HashValue(v Value) uint32 {
	if v.ptr == &tagInt64 || v.ptr == &tagBool {
		return mix64To32(uint64(HashInt64(int64(v.num))))
	}
	if v.ptr == &tagInlineStr {
		return InlineStrHash(v)
	}
	if v.ptr.Kind == KindString {
		if h := atomic.LoadUint32(&v.ptr.Hash); h != 0 {
			return h
		}
		h := HashString((*PyString)(unsafe.Pointer(v.ptr)).Data)
		atomic.StoreUint32(&v.ptr.Hash, h)
		return h
	}
	if v.ptr.Kind == KindTuple && v.ptr.Type == TupleType {
		if h := atomic.LoadUint32(&v.ptr.Hash); h != 0 {
			return h
		}
	}
	if v.ptr.Kind == KindSet && v.ptr.Type == FrozenSetType {
		if h := atomic.LoadUint32(&v.ptr.Hash); h != 0 {
			return h
		}
	}
	if v.ptr.Kind == KindMappingProxy && v.ptr.Type == FrozenDictType {
		if h := atomic.LoadUint32(&v.ptr.Hash); h != 0 {
			return h
		}
	}
	if v.ptr == &tagFloat64 {
		return mix64To32(uint64(HashDouble(math.Float64frombits(v.num))))
	}
	if v.ptr == &tagNone {
		return 0x4e6f6e65
	}
	h, exc, ok := hashValueSlowCtx(nil, v)
	if !ok {
		panic(exc)
	}
	return h
}

// TryHashValue computes the 32-bit hash of v without panicking on unhashable
// types or exceptions raised by custom __hash__ methods.
func TryHashValue(ctx *ExecContext, v Value) (uint32, Value, bool) {
	if v.ptr == &tagInt64 || v.ptr == &tagBool {
		return mix64To32(uint64(HashInt64(int64(v.num)))), Value{}, true
	}
	if v.ptr == &tagInlineStr {
		return InlineStrHash(v), Value{}, true
	}
	if v.ptr.Kind == KindString {
		if h := atomic.LoadUint32(&v.ptr.Hash); h != 0 {
			return h, Value{}, true
		}
		h := HashString((*PyString)(unsafe.Pointer(v.ptr)).Data)
		atomic.StoreUint32(&v.ptr.Hash, h)
		return h, Value{}, true
	}
	if v.ptr.Kind == KindTuple && v.ptr.Type == TupleType {
		if h := atomic.LoadUint32(&v.ptr.Hash); h != 0 {
			return h, Value{}, true
		}
	}
	if v.ptr.Kind == KindSet && v.ptr.Type == FrozenSetType {
		if h := atomic.LoadUint32(&v.ptr.Hash); h != 0 {
			return h, Value{}, true
		}
	}
	if v.ptr.Kind == KindMappingProxy && v.ptr.Type == FrozenDictType {
		if h := atomic.LoadUint32(&v.ptr.Hash); h != 0 {
			return h, Value{}, true
		}
	}
	if v.ptr == &tagFloat64 {
		return mix64To32(uint64(HashDouble(math.Float64frombits(v.num)))), Value{}, true
	}
	if v.ptr == &tagNone {
		return 0x4e6f6e65, Value{}, true
	}
	return hashValueSlowCtx(ctx, v)
}

//go:noinline
func hashTupleFast(ctx *ExecContext, t *PyTuple) (uint32, Value, bool) {
	if h := atomic.LoadUint32(&t.Header.Hash); h != 0 {
		return h, Value{}, true
	}
	items := t.Items
	var acc uint64 = 0x345678
	for _, it := range items {
		var ih uint32
		switch {
		case it.ptr == &tagInt64 || it.ptr == &tagBool:
			ih = mix64To32(uint64(HashInt64(int64(it.num))))
		case it.ptr == &tagInlineStr:
			ih = InlineStrHash(it)
		case it.ptr != nil && it.ptr.Kind == KindString:
			ih = atomic.LoadUint32(&it.ptr.Hash)
			if ih == 0 {
				ih = HashString((*PyString)(unsafe.Pointer(it.ptr)).Data)
				atomic.StoreUint32(&it.ptr.Hash, ih)
			}
		case it.ptr == &tagNone:
			ih = 0x4e6f6e65
		default:
			var exc Value
			var ok bool
			ih, exc, ok = TryHashValue(ctx, it)
			if !ok {
				return 0, exc, false
			}
		}
		acc = (acc ^ uint64(ih)) * 1000003
	}
	acc ^= uint64(len(items))
	h := mix64To32(acc)
	atomic.StoreUint32(&t.Header.Hash, h)
	return h, Value{}, true
}

//go:noinline
func hashFrozenSet(s *PySet) uint32 {
	if h := atomic.LoadUint32(&s.Header.Hash); h != 0 {
		return h
	}
	var acc uint64
	for i := range s.entries {
		e := &s.entries[i]
		if e.State == setEntryOccupied {
			eh := uint64(e.Hash)
			acc ^= ((eh ^ 89869747) ^ (eh << 16)) * 3644798167
		}
	}
	acc ^= uint64(s.count+1) * 1927868237
	h := mix64To32(acc)
	atomic.StoreUint32(&s.Header.Hash, h)
	return h
}

//go:noinline
func hashFrozenDict(ctx *ExecContext, mp *PyMappingProxy) (uint32, Value, bool) {
	if h := atomic.LoadUint32(&mp.Header.Hash); h != 0 {
		return h, Value{}, true
	}
	var acc uint64
	var count int
	if mp.Mapping.IsDict() {
		d := mp.Mapping.AsDict()
		count = d.Len()
		var hashExc Value
		hashOK := true
		d.ForEachActive(func(k, v Value) bool {
			kh, exc, ok := TryHashValue(ctx, k)
			if !ok {
				hashExc = exc
				hashOK = false
				return false
			}
			vh, exc, ok := TryHashValue(ctx, v)
			if !ok {
				hashExc = exc
				hashOK = false
				return false
			}
			ph := (uint64(kh) * 1000003) ^ uint64(vh)
			acc ^= ((ph ^ 89869747) ^ (ph << 16)) * 3644798167
			return true
		})
		if !hashOK {
			return 0, hashExc, false
		}
	}
	acc ^= uint64(count+1) * 1927868237
	h := mix64To32(acc)
	atomic.StoreUint32(&mp.Header.Hash, h)
	return h, Value{}, true
}

//go:noinline
func hashValueSlowCtx(ctx *ExecContext, v Value) (uint32, Value, bool) {
	if v.ptr != nil && v.ptr.Kind == KindWeakRef {
		h64, exc, ok := weakRefPythonHash(ctx, v)
		if !ok {
			return 0, exc, false
		}
		return mix64To32(uint64(h64)), Value{}, true
	}
	if v.ptr != nil && v.ptr.Kind == KindWeakProxy {
		tpName := "ProxyType"
		if v.ptr.Type != nil && v.ptr.Type.Name != "" {
			tpName = v.ptr.Type.Name
		}
		return 0, NewTypeError("unhashable type: '" + tpName + "'"), false
	}
	if v.IsAnyString() {
		return HashString(v.AsString()), Value{}, true
	}
	if v.ptr.Kind == KindBigInt {
		return mix64To32(uint64(HashBigInt(&v.AsBigInt().Val))), Value{}, true
	}
	if v.ptr.Kind == KindComplex {
		return hashComplex(v.AsComplex()), Value{}, true
	}
	if v.ptr.Kind == KindTuple && (v.ptr.Type == nil || v.ptr.Type == TupleType || v.ptr.Type.dunderHash.ptr == nil) {
		return hashTupleFast(ctx, v.AsTuple())
	}
	if v.ptr.Kind == KindSet && v.AsSet().isFrozen() {
		tp := v.ptr.Type
		if tp == FrozenSetType || tp.dunderHash.ptr == nil || tp.dunderHash == frozenSetHashBuiltin {
			return hashFrozenSet(v.AsSet()), Value{}, true
		}
	}
	if v.ptr.Kind == KindMappingProxy && v.ptr.Type != nil && (v.ptr.Type == FrozenDictType || IsSubclass(v.ptr.Type, FrozenDictType)) {
		tp := v.ptr.Type
		if tp == FrozenDictType || tp.dunderHash.ptr == nil || tp.dunderHash == frozenDictHashBuiltin {
			return hashFrozenDict(ctx, v.AsMappingProxy())
		}
	}
	if v.ptr.Kind == KindBytes {
		if h := atomic.LoadUint32(&v.ptr.Hash); h != 0 {
			return h, Value{}, true
		}
		h := HashBytes(v.AsBytes().Data)
		atomic.StoreUint32(&v.ptr.Hash, h)
		return h, Value{}, true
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
			return mix64To32(uint64(HashInt64(int64(res.num)))), Value{}, true
		}
		if res.ptr != nil && res.ptr.Kind == KindBigInt {
			return mix64To32(uint64(HashBigInt(&res.AsBigInt().Val))), Value{}, true
		}
		if res.IsInstance() {
			inst := res.AsInstance()
			if inst.Header.Type != nil && (inst.Header.Type.Flags&FlagIsIntSub) != 0 && len(inst.Slots) > 0 {
				inner := inst.Slots[0]
				if inner.ptr == &tagInt64 || inner.ptr == &tagBool {
					return mix64To32(uint64(HashInt64(int64(inner.num)))), Value{}, true
				}
				if inner.ptr != nil && inner.ptr.Kind == KindBigInt {
					return mix64To32(uint64(HashBigInt(&inner.AsBigInt().Val))), Value{}, true
				}
			}
		}
		return 0, NewTypeError("__hash__ method should return an integer"), false
	}
	if v.ptr.Kind == KindList || v.ptr.Kind == KindDict || v.ptr.Kind == KindSet || v.ptr.Kind == KindByteArray {
		typeName := v.Kind().String()
		if tp != nil {
			typeName = tp.Name
		}
		return 0, NewTypeError("unhashable type: '" + typeName + "'"), false
	}
	return ObjectIdentityHash(v), Value{}, true
}

// String returns the Python string representation of Value.
func (v Value) String() string {
	switch v.Kind() {
	case KindBigInt:
		return v.AsBigInt().Val.String()
	case KindNone:
		return "None"
	case KindBool:
		if v.AsBool() {
			return "True"
		}
		return "False"
	case KindInt64:
		return strconv.FormatInt(v.AsInt64(), 10)
	case KindFloat64:
		return FloatRepr(v.AsFloat64())
	case KindInlineStr, KindString:
		return v.AsString()
	case KindList:
		var sb strings.Builder
		sb.WriteString("[")
		items := v.AsList().Items
		for i, it := range items {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(it.String())
		}
		sb.WriteString("]")
		return sb.String()
	case KindTuple:
		var sb strings.Builder
		sb.WriteString("(")
		items := v.AsTuple().Items
		for i, it := range items {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(it.String())
		}
		if len(items) == 1 {
			sb.WriteString(",")
		}
		sb.WriteString(")")
		return sb.String()
	case KindDict:
		var sb strings.Builder
		sb.WriteString("{")
		d := v.AsDict()
		first := true
		for _, e := range d.ActiveEntries() {
			if !e.Key.IsUnbound() {
				if !first {
					sb.WriteString(", ")
				}
				first = false
				sb.WriteString(e.Key.String())
				sb.WriteString(": ")
				sb.WriteString(e.Value.String())
			}
		}
		sb.WriteString("}")
		return sb.String()
	case KindSet:
		s := v.AsSet()
		tp := v.Type()
		isBaseSet := tp == nil || tp == SetType
		if s == nil || s.Len() == 0 {
			if isBaseSet {
				return "set()"
			}
			return tp.Name + "()"
		}
		var sb strings.Builder
		if !isBaseSet {
			sb.WriteString(tp.Name)
			sb.WriteByte('(')
		}
		sb.WriteString("{")
		first := true
		for _, item := range s.Items() {
			if !first {
				sb.WriteString(", ")
			}
			first = false
			sb.WriteString(item.String())
		}
		sb.WriteString("}")
		if !isBaseSet {
			sb.WriteByte(')')
		}
		return sb.String()
	case KindExceptionGroup:
		eg := v.AsExceptionGroup()
		return fmt.Sprintf("ExceptionGroup(%q, %v)", eg.Message, eg.Exceptions)
	case KindComplex:
		c := v.AsComplex()
		return ComplexRepr(c.Real, c.Imag)
	case KindType:
		return TypeRepr(v.AsType())
	case KindFunction:
		return "<function " + v.AsFunction().Name + ">"
	case KindBuiltinFunc:
		return "<built-in function " + v.AsBuiltinFunc().Name + ">"
	case KindRange:
		start := v.RangeStart()
		stop := v.RangeStop()
		if start == 0 {
			return fmt.Sprintf("range(0, %d)", stop)
		}
		return fmt.Sprintf("range(%d, %d)", start, stop)
	case KindHeapRange:
		r := v.AsHeapRange()
		if r.Step == 1 {
			return fmt.Sprintf("range(%d, %d)", r.Start, r.Stop)
		}
		return fmt.Sprintf("range(%d, %d, %d)", r.Start, r.Stop, r.Step)
	case KindGenerator:
		return fmt.Sprintf("<generator object %s at %p>", v.AsGenerator().Name, v.ptr)
	case KindCoroutine:
		return fmt.Sprintf("<coroutine object %s at %p>", v.AsCoroutine().Name, v.ptr)
	case KindAsyncGenerator:
		return fmt.Sprintf("<async_generator object %s at %p>", v.AsAsyncGenerator().Name, v.ptr)
	case KindFuture:
		return fmt.Sprintf("<Future at %p>", v.ptr)
	case KindTask:
		return fmt.Sprintf("<Task at %p>", v.ptr)
	case KindFrame:
		return fmt.Sprintf("<frame at %p>", v.ptr)
	case KindLocalsProxy:
		return fmt.Sprintf("<FrameLocalsProxy at %p>", v.ptr)
	case KindTraceback:
		return fmt.Sprintf("<traceback object at %p>", v.ptr)
	case KindWeakRef:
		return fmt.Sprintf("<weakref at %p>", v.ptr)
	case KindWeakProxy:
		return fmt.Sprintf("<weakproxy at %p>", v.ptr)
	case KindModule:
		mod := v.AsModule()
		if mod.File != "" {
			return fmt.Sprintf("<module '%s' from '%s'>", mod.Name, mod.File)
		}
		return fmt.Sprintf("<module '%s'>", mod.Name)
	case KindBytes:
		return bytesRepr(v.AsBytes().Data)
	case KindByteArray:
		return "bytearray(" + bytesRepr(v.AsByteArray().Bytes()) + ")"
	case KindMemoryView:
		return fmt.Sprintf("<memory at %p>", v.ptr)
	case KindSlice:
		sl := v.AsSlice()
		return fmt.Sprintf("slice(%s, %s, %s)", sl.Start.String(), sl.Stop.String(), sl.Step.String())
	case KindMemberDescr:
		md := v.AsMemberDescr()
		return fmt.Sprintf("<member '%s' of '%s' objects>", md.Name.AsString(), md.Owner.Name)
	case KindNotImplemented:
		return "NotImplemented"
	case KindEllipsis:
		return "Ellipsis"
	case KindMappingProxy:
		mp := v.AsMappingProxy()
		return fmt.Sprintf("mappingproxy(%s)", mp.Mapping.String())
	case KindDictView:
		return NativeRepr(nil, v)
	default:
		return fmt.Sprintf("<%s object at %p>", v.Type().Name, v.ptr)
	}
}

// bytesRepr formats data as a Python bytes literal.
func bytesRepr(data []byte) string {
	quote := byte('\'')
	hasSingle, hasDouble := false, false
	for _, b := range data {
		switch b {
		case '\'':
			hasSingle = true
		case '"':
			hasDouble = true
		}
	}
	if hasSingle && !hasDouble {
		quote = '"'
	}
	const hexDigits = "0123456789abcdef"
	buf := make([]byte, 0, len(data)+3)
	buf = append(buf, 'b', quote)
	for _, b := range data {
		switch {
		case b == quote || b == '\\':
			buf = append(buf, '\\', b)
		case b == '\t':
			buf = append(buf, '\\', 't')
		case b == '\n':
			buf = append(buf, '\\', 'n')
		case b == '\r':
			buf = append(buf, '\\', 'r')
		case b < 0x20 || b >= 0x7f:
			buf = append(buf, '\\', 'x', hexDigits[b>>4], hexDigits[b&15])
		default:
			buf = append(buf, b)
		}
	}
	return string(append(buf, quote))
}

// TypeQualName returns "module.qualname" (or just "qualname" for builtins),
// the form used inside union and generic-alias reprs.
func TypeQualName(t *PyType) string {
	qual := t.Name
	if t.QualName != "" {
		qual = t.QualName
	}
	module := ""
	if t.Dict != nil {
		if q, ok := t.Dict.Get(strQualname); ok && q.IsAnyString() {
			qual = q.AsString()
		}
		if m, ok := t.Dict.Get(strModule); ok && m.IsAnyString() {
			module = m.AsString()
		}
	}
	if module != "" && module != "builtins" {
		return module + "." + qual
	}
	return qual
}

// TypeRepr formats a class like CPython: <class 'module.qualname'>, or
// <class 'qualname'> for builtins.
func TypeRepr(t *PyType) string {
	return "<class '" + TypeQualName(t) + "'>"
}
