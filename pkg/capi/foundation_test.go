package capi

import (
	"math"
	"runtime"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

func foundationOpenShim(t *testing.T) dynload.Handle {
	t.Helper()
	path := "../../shim/libfython_abi3.so"
	if runtime.GOOS == "darwin" {
		path = "../../shim/libfython_abi3.dylib"
	}
	handle, err := dynload.Open(path)
	if err != nil {
		t.Skipf("shim not available: %v", err)
	}
	if err := BindToShim(handle); err != nil {
		t.Fatalf("BindToShim: %v", err)
	}
	EnableGIL()
	return handle
}

func foundationBind(t *testing.T, handle dynload.Handle, name string, function any) {
	t.Helper()
	address, err := dynload.Sym(handle, name)
	if err != nil || address == 0 {
		t.Fatalf("symbol %s: address=%#x err=%v", name, address, err)
	}
	dynload.RegisterFunc(function, address)
}

func foundationAddressPointer(address uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&address))
}

func foundationWarmup() {
	_ = val.ArenaBorrowStub(val.NoneVal())
	_ = val.ArenaShadowType(getCapsuleType())
	_ = val.ArenaShadowType(val.MappingProxyType)
	_ = val.ArenaShadowType(val.IterType)
	populateShadowTypeCallbacks(val.IterType)
	_ = val.ArenaShadowType(val.ImportWarningType)
	_ = val.ArenaShadowType(val.UnicodeEncodeErrorType)
}

func foundationCheckCounts(t *testing.T, arena *val.ShadowArena, h0, c0, r0 int) {
	t.Helper()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestFoundationHandlersZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	dict := PyDict_New()
	key := CString("answer")
	value := PyLong_FromLong(7)
	if rc := PyDict_SetItemString(dict, key, value); rc != 0 {
		t.Fatalf("PyDict_SetItemString rc=%d", rc)
	}
	proxy := PyDictProxy_New(dict)
	if proxy == nil {
		t.Fatal("PyDictProxy_New returned nil")
	}
	proxyValue := val.ArenaFromStub(proxy)
	if !proxyValue.IsMappingProxy() || proxyValue.Type() != val.MappingProxyType {
		t.Fatalf("proxy type=%v, want mappingproxy", proxyValue.Type())
	}
	proxyKey := val.ArenaToStub(val.NewStringVal("answer"))
	proxyItem := PyObject_GetItem(proxy, proxyKey)
	if proxyItem == nil || PyLong_AsLong(proxyItem) != 7 {
		t.Fatalf("proxy lookup returned %p", proxyItem)
	}
	_Py_DecRef(proxyItem)
	_Py_DecRef(proxyKey)

	destination := PyDict_New()
	source := PyDict_New()
	existing := PyLong_FromLong(1)
	incoming := PyLong_FromLong(2)
	if PyDict_SetItemString(destination, CString("existing"), existing) != 0 ||
		PyDict_SetItemString(source, CString("existing"), incoming) != 0 ||
		PyDict_SetItemString(source, CString("new"), incoming) != 0 {
		t.Fatal("could not initialize merge inputs")
	}
	if rc := PyDict_Merge(destination, source, 0); rc != 0 {
		t.Fatalf("PyDict_Merge override=0 rc=%d", rc)
	}
	if got := PyLong_AsLong(PyDict_GetItemString(destination, CString("existing"))); got != 1 {
		t.Fatalf("non-overwriting merge changed existing value to %d", got)
	}
	if got := PyLong_AsLong(PyDict_GetItemString(destination, CString("new"))); got != 2 {
		t.Fatalf("non-overwriting merge did not add new key: %d", got)
	}
	if rc := PyDict_Merge(destination, source, 1); rc != 0 {
		t.Fatalf("PyDict_Merge override=1 rc=%d", rc)
	}
	if got := PyLong_AsLong(PyDict_GetItemString(destination, CString("existing"))); got != 2 {
		t.Fatalf("overwriting merge retained value %d", got)
	}

	big := PyLong_FromString(CString("999999999999999999999999999999"), nil, 10)
	if big == nil {
		t.Fatal("could not create big integer")
	}
	var overflow int32 = 99
	if got := PyLong_AsLongLongAndOverflow(big, unsafe.Pointer(&overflow)); got != -1 || overflow != 1 {
		t.Fatalf("positive overflow: value=%d overflow=%d", got, overflow)
	}
	if HasError() {
		t.Fatal("overflow-only conversion raised an exception")
	}
	negative := PyLong_FromString(CString("-999999999999999999999999999999"), nil, 10)
	overflow = 99
	if got := PyLong_AsLongAndOverflow(negative, unsafe.Pointer(&overflow)); got != -1 || overflow != -1 {
		t.Fatalf("negative overflow: value=%d overflow=%d", got, overflow)
	}
	if HasError() {
		t.Fatal("negative overflow-only conversion raised an exception")
	}
	notInteger := PyUnicode_FromString(CString("0"))
	overflow = 99
	if got := PyLong_AsLongLongAndOverflow(notInteger, unsafe.Pointer(&overflow)); got != -1 || !HasError() {
		t.Fatalf("non-integer conversion: value=%d error=%v", got, HasError())
	}
	ClearError()

	_Py_DecRef(notInteger)
	_Py_DecRef(negative)
	_Py_DecRef(big)
	_Py_DecRef(incoming)
	_Py_DecRef(existing)
	_Py_DecRef(source)
	_Py_DecRef(destination)
	_Py_DecRef(proxy)
	_Py_DecRef(value)
	_Py_DecRef(dict)
	ClearError()
	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestFoundationShimSymbolsAndNumericContracts(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	for _, name := range []string{
		"PyDict_ContainsString", "PyDict_DelItemString", "PyDict_Values",
		"PyErr_Print", "PyExc_ImportWarning", "PyLong_FromDouble", "PyLong_IsZero",
		"PyOS_strtol", "PyOS_strtoul", "PyObject_Bytes", "PyObject_HasAttrString",
		"PyObject_Print", "PyTraceMalloc_Track", "PyTraceMalloc_Untrack",
		"PyUnicode_CompareWithASCIIString", "_PyErr_BadInternalCall",
		"_PyUnicode_IsAlpha", "_PyUnicode_IsDecimalDigit", "_PyUnicode_IsDigit",
		"_PyUnicode_IsLowercase", "_PyUnicode_IsNumeric", "_PyUnicode_IsTitlecase",
		"_PyUnicode_IsUppercase", "_Py_HashDouble", "PyCapsule_SetContext",
		"PyCapsule_Type", "PyDictProxy_New", "PyDictProxy_Type", "PyDict_Merge",
		"PyLong_AsLongAndOverflow", "PyLong_AsLongLongAndOverflow", "PySeqIter_New",
		"PyNumber_Add", "PyNumber_InPlaceMultiply",
		"PySequence_Concat", "PySequence_Fast", "PySequence_GetItem",
		"PySequence_InPlaceConcat", "PySequence_InPlaceRepeat", "PySequence_Repeat",
		"PyType_GenericNew", "PyUnicode_AsLatin1String", "PyUnicode_AsUCS4Copy",
	} {
		address, err := dynload.Sym(handle, name)
		if err != nil || address == 0 {
			t.Fatalf("required symbol %s is missing: address=%#x err=%v", name, address, err)
		}
	}

	var containsString func(unsafe.Pointer, unsafe.Pointer) int32
	foundationBind(t, handle, "PyDict_ContainsString", &containsString)
	var deleteString func(unsafe.Pointer, unsafe.Pointer) int32
	foundationBind(t, handle, "PyDict_DelItemString", &deleteString)
	var dictValues func(unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PyDict_Values", &dictValues)
	dict := PyDict_New()
	numericValue := PyLong_FromLong(7)
	if PyDict_SetItemString(dict, CString("answer"), numericValue) != 0 {
		t.Fatal("could not populate dictionary")
	}
	if got := containsString(dict, CString("answer")); got != 1 {
		t.Fatalf("PyDict_ContainsString(existing)=%d", got)
	}
	if got := containsString(dict, CString("missing")); got != 0 {
		t.Fatalf("PyDict_ContainsString(missing)=%d", got)
	}
	values := dictValues(dict)
	if values == nil || !val.ArenaFromStub(values).IsList() || PyList_Size(values) != 1 {
		t.Fatalf("PyDict_Values returned %p", values)
	}
	_Py_DecRef(values)
	if got := deleteString(dict, CString("answer")); got != 0 {
		t.Fatalf("PyDict_DelItemString rc=%d", got)
	}
	notDict := PyLong_FromLong(1)
	if got := containsString(notDict, CString("answer")); got != -1 || !HasError() {
		t.Fatalf("non-dict contains: result=%d error=%v", got, HasError())
	}
	ClearError()
	_Py_DecRef(notDict)
	_Py_DecRef(numericValue)
	_Py_DecRef(dict)

	var longFromDouble func(float64) unsafe.Pointer
	foundationBind(t, handle, "PyLong_FromDouble", &longFromDouble)
	integer := longFromDouble(1.9)
	if integer == nil || PyLong_AsLong(integer) != 1 {
		t.Fatalf("PyLong_FromDouble(1.9) returned %p", integer)
	}
	_Py_DecRef(integer)
	for _, input := range []float64{math.Inf(1), math.NaN()} {
		if result := longFromDouble(input); result != nil || !HasError() {
			t.Fatalf("PyLong_FromDouble(%v) result=%p error=%v", input, result, HasError())
		}
		ClearError()
	}

	var longIsZero func(unsafe.Pointer) int32
	foundationBind(t, handle, "PyLong_IsZero", &longIsZero)
	zero := PyLong_FromLong(0)
	nonzero := PyLong_FromLong(2)
	big := PyLong_FromString(CString("999999999999999999999999"), nil, 10)
	text := PyUnicode_FromString(CString("0"))
	if longIsZero(zero) != 1 || longIsZero(nonzero) != 0 || longIsZero(big) != 0 {
		t.Fatal("PyLong_IsZero numeric results differ from CPython")
	}
	if longIsZero(text) != -1 || !HasError() {
		t.Fatal("PyLong_IsZero accepted a string")
	}
	ClearError()
	_Py_DecRef(text)
	_Py_DecRef(big)
	_Py_DecRef(nonzero)
	_Py_DecRef(zero)

	var strtol func(unsafe.Pointer, unsafe.Pointer, int32) int64
	foundationBind(t, handle, "PyOS_strtol", &strtol)
	if got := strtol(CString("-123"), nil, 10); got != -123 {
		t.Fatalf("PyOS_strtol=-%d", -got)
	}
	var strtoul func(unsafe.Pointer, unsafe.Pointer, int32) uint64
	foundationBind(t, handle, "PyOS_strtoul", &strtoul)
	if got := strtoul(CString("123"), nil, 10); got != 123 {
		t.Fatalf("PyOS_strtoul=%d", got)
	}

	var compareASCII func(unsafe.Pointer, unsafe.Pointer) int32
	foundationBind(t, handle, "PyUnicode_CompareWithASCIIString", &compareASCII)
	unicode := PyUnicode_FromString(CString("abc"))
	if compareASCII(unicode, CString("abc")) != 0 || compareASCII(unicode, CString("abb")) != 1 || compareASCII(unicode, CString("abd")) != -1 {
		t.Fatal("PyUnicode_CompareWithASCIIString ordering mismatch")
	}
	_Py_DecRef(unicode)

	predicateNames := []string{
		"_PyUnicode_IsAlpha", "_PyUnicode_IsLowercase", "_PyUnicode_IsUppercase",
		"_PyUnicode_IsTitlecase", "_PyUnicode_IsDecimalDigit", "_PyUnicode_IsDigit",
		"_PyUnicode_IsNumeric",
	}
	predicates := make([]func(uint32) int32, len(predicateNames))
	for i, name := range predicateNames {
		foundationBind(t, handle, name, &predicates[i])
	}
	cases := []struct {
		ch   uint32
		want [7]int32
	}{
		{'A', [7]int32{1, 0, 1, 0, 0, 0, 0}},
		{'a', [7]int32{1, 1, 0, 0, 0, 0, 0}},
		{'1', [7]int32{0, 0, 0, 0, 1, 1, 1}},
		{0x00b2, [7]int32{0, 0, 0, 0, 0, 1, 1}},
		{0x00bd, [7]int32{0, 0, 0, 0, 0, 0, 1}},
		{0x01c5, [7]int32{1, 0, 0, 1, 0, 0, 0}},
		{0x0301, [7]int32{0, 0, 0, 0, 0, 0, 0}},
		{0x1f88, [7]int32{1, 0, 0, 1, 0, 0, 0}},
	}
	for _, test := range cases {
		for i, predicate := range predicates {
			if got := predicate(test.ch); got != test.want[i] {
				t.Fatalf("U+%04X predicate %s=%d, want %d", test.ch, predicateNames[i], got, test.want[i])
			}
		}
	}

	var hashDouble func(unsafe.Pointer, float64) int64
	foundationBind(t, handle, "_Py_HashDouble", &hashDouble)
	for _, test := range []struct {
		value float64
		want  int64
	}{{0, 0}, {math.Copysign(0, -1), 0}, {1, 1}, {-1, -2}, {math.Inf(1), 314159}, {math.Inf(-1), -314159}} {
		if got := hashDouble(nil, test.value); got != test.want {
			t.Fatalf("_Py_HashDouble(%v)=%d, want %d", test.value, got, test.want)
		}
	}
	nanObject := PyFloat_FromDouble(math.NaN())
	pointer := uint64(uintptr(nanObject))
	pointer = (pointer >> 4) | (pointer << 60)
	wantNaN := int64(pointer)
	if wantNaN == -1 {
		wantNaN = -2
	}
	if got := hashDouble(nanObject, math.NaN()); got != wantNaN {
		t.Fatalf("NaN hash=%d, want pointer hash %d", got, wantNaN)
	}
	if got := hashDouble(nil, math.NaN()); got != 0 {
		t.Fatalf("NULL NaN hash=%d, want 0", got)
	}
	_Py_DecRef(nanObject)

	var mallocRegister func(uint32, uintptr, uint64) int32
	foundationBind(t, handle, "PyTraceMalloc_Track", &mallocRegister)
	var mallocForget func(uint32, uintptr) int32
	foundationBind(t, handle, "PyTraceMalloc_Untrack", &mallocForget)
	if mallocRegister(1, 0x1234, 16) != -2 || mallocForget(1, 0x1234) != -2 {
		t.Fatal("disabled tracmalloc must return -2")
	}
	var badInternalCall func(unsafe.Pointer, int32)
	foundationBind(t, handle, "_PyErr_BadInternalCall", &badInternalCall)
	badInternalCall(CString("foundation_test.go"), 1)
	if !HasError() {
		t.Fatal("_PyErr_BadInternalCall did not set an exception")
	}
	exc := ErrOccurred()
	instance := exc.AsInstanceChecked()
	if instance == nil || !val.IsInstance(exc, val.SystemErrorType) {
		t.Fatalf("_PyErr_BadInternalCall exception mismatch: %v", exc)
	}
	args, ok := val.ExceptionArgs(instance)
	if !ok || !args.IsTuple() || len(args.AsTuple().Items) != 1 {
		t.Fatalf("_PyErr_BadInternalCall args mismatch: %v", args)
	}
	message := args.AsTuple().Items[0]
	if !message.IsAnyString() || message.AsString() != "foundation_test.go:1: bad argument to internal function" {
		t.Fatalf("_PyErr_BadInternalCall message = %q", message.AsString())
	}
	ClearError()
	var printError func()
	foundationBind(t, handle, "PyErr_Print", &printError)
	printError()

	ClearError()
	foundationCheckCounts(t, arena, h0, c0, r0)
}

func foundationMakeList(t *testing.T, values ...int64) unsafe.Pointer {
	t.Helper()
	list := PyList_New(0)
	if list == nil {
		t.Fatal("PyList_New returned nil")
	}
	for _, value := range values {
		item := PyLong_FromLong(value)
		if PyList_Append(list, item) != 0 {
			t.Fatal("PyList_Append failed")
		}
		_Py_DecRef(item)
	}
	return list
}

func TestFoundationShimObjectSequenceAndConversionContracts(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	capsuleTypeAddress, err := dynload.Sym(handle, "PyCapsule_Type")
	if err != nil || capsuleTypeAddress == 0 {
		t.Fatalf("PyCapsule_Type: %v", err)
	}
	proxyTypeAddress, err := dynload.Sym(handle, "PyDictProxy_Type")
	if err != nil || proxyTypeAddress == 0 {
		t.Fatalf("PyDictProxy_Type: %v", err)
	}
	if got := val.ArenaTypeFromShadow(foundationAddressPointer(capsuleTypeAddress)); got != getCapsuleType() {
		t.Fatalf("PyCapsule_Type maps to %p, want %p", got, getCapsuleType())
	}
	if got := val.ArenaTypeFromShadow(foundationAddressPointer(proxyTypeAddress)); got != val.MappingProxyType {
		t.Fatalf("PyDictProxy_Type maps to %p, want mappingproxy %p", got, val.MappingProxyType)
	}
	importWarningAddress, err := dynload.Sym(handle, "PyExc_ImportWarning")
	if err != nil || importWarningAddress == 0 || *(*unsafe.Pointer)(foundationAddressPointer(importWarningAddress)) == nil {
		t.Fatal("PyExc_ImportWarning was not initialized")
	}

	var proxyNew func(unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PyDictProxy_New", &proxyNew)
	dict := PyDict_New()
	dictValue := PyLong_FromLong(9)
	if PyDict_SetItemString(dict, CString("key"), dictValue) != 0 {
		t.Fatal("could not populate proxy dictionary")
	}
	proxy := proxyNew(dict)
	if proxy == nil || Py_TYPE(proxy) != foundationAddressPointer(proxyTypeAddress) {
		t.Fatalf("PyDictProxy_New returned wrong type: %p", proxy)
	}
	proxyKey := val.ArenaToStub(val.NewStringVal("key"))
	proxyItem := PyObject_GetItem(proxy, proxyKey)
	if proxyItem == nil || PyLong_AsLong(proxyItem) != 9 {
		t.Fatal("proxy lookup failed")
	}
	_Py_DecRef(proxyItem)
	_Py_DecRef(proxyKey)
	_Py_DecRef(proxy)
	_Py_DecRef(dictValue)
	_Py_DecRef(dict)

	var capsuleNew func(unsafe.Pointer, unsafe.Pointer, unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PyCapsule_New", &capsuleNew)
	nameBytes := append([]byte("foundation.capsule"), 0)
	inner := byte(0)
	capsule := capsuleNew(unsafe.Pointer(&inner), unsafe.Pointer(&nameBytes[0]), nil)
	if capsule == nil {
		t.Fatal("PyCapsule_New returned nil")
	}
	if Py_TYPE(capsule) != foundationAddressPointer(capsuleTypeAddress) {
		t.Fatalf("capsule type=%p, want %p", Py_TYPE(capsule), foundationAddressPointer(capsuleTypeAddress))
	}
	var setContext func(unsafe.Pointer, unsafe.Pointer) int32
	foundationBind(t, handle, "PyCapsule_SetContext", &setContext)
	var getContext func(unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PyCapsule_GetContext", &getContext)
	context := byte(0)
	if setContext(capsule, unsafe.Pointer(&context)) != 0 || getContext(capsule) != unsafe.Pointer(&context) {
		t.Fatal("PyCapsule_SetContext/GetContext round trip failed")
	}
	_Py_DecRef(capsule)
	runtime.KeepAlive(nameBytes)

	var objectBytes func(unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PyObject_Bytes", &objectBytes)
	bytes := PyBytes_FromStringAndSize(CString("xy"), 2)
	converted := objectBytes(bytes)
	if converted == nil || PyBytes_Size(converted) != 2 || string(GoBytes(PyBytes_AsString(converted), 2)) != "xy" {
		t.Fatal("PyObject_Bytes did not preserve bytes")
	}
	_Py_DecRef(converted)
	_Py_DecRef(bytes)

	var hasAttrString func(unsafe.Pointer, unsafe.Pointer) int32
	foundationBind(t, handle, "PyObject_HasAttrString", &hasAttrString)
	dict = PyDict_New()
	if hasAttrString(dict, CString("__class__")) != 1 || hasAttrString(dict, CString("missing")) != 0 || HasError() {
		t.Fatal("PyObject_HasAttrString result mismatch")
	}
	_Py_DecRef(dict)
	var objectPrint func(unsafe.Pointer, unsafe.Pointer, int32) int32
	foundationBind(t, handle, "PyObject_Print", &objectPrint)
	if objectPrint(val.ArenaBorrowStub(val.NoneVal()), nil, 0) != -1 || !HasError() {
		t.Fatal("PyObject_Print accepted a NULL output file")
	}
	ClearError()

	var sequenceConcat func(unsafe.Pointer, unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PySequence_Concat", &sequenceConcat)
	left := foundationMakeList(t, 1)
	right := foundationMakeList(t, 2)
	concatenated := sequenceConcat(left, right)
	if concatenated == nil || PyList_Size(concatenated) != 2 {
		t.Fatal("PySequence_Concat failed")
	}
	_Py_DecRef(concatenated)
	_Py_DecRef(right)
	_Py_DecRef(left)

	var sequenceFast func(unsafe.Pointer, unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PySequence_Fast", &sequenceFast)
	text := PyUnicode_FromString(CString("ab"))
	fast := sequenceFast(text, CString("expected sequence"))
	if fast == nil || !val.ArenaFromStub(fast).IsList() || PyList_Size(fast) != 2 {
		t.Fatal("PySequence_Fast(string) failed")
	}
	_Py_DecRef(fast)
	_Py_DecRef(text)

	var sequenceGetItem func(unsafe.Pointer, int64) unsafe.Pointer
	foundationBind(t, handle, "PySequence_GetItem", &sequenceGetItem)
	list := foundationMakeList(t, 4, 5)
	item := sequenceGetItem(list, -1)
	if item == nil || PyLong_AsLong(item) != 5 {
		t.Fatal("PySequence_GetItem(-1) failed")
	}
	_Py_DecRef(item)
	_Py_DecRef(list)

	var sequenceInPlaceConcat func(unsafe.Pointer, unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PySequence_InPlaceConcat", &sequenceInPlaceConcat)
	left = foundationMakeList(t, 1)
	right = foundationMakeList(t, 2)
	inPlace := sequenceInPlaceConcat(left, right)
	if inPlace == nil || PyList_Size(inPlace) != 2 {
		t.Fatal("PySequence_InPlaceConcat failed")
	}
	_Py_DecRef(inPlace)
	_Py_DecRef(right)
	_Py_DecRef(left)

	var sequenceInPlaceRepeat func(unsafe.Pointer, int64) unsafe.Pointer
	foundationBind(t, handle, "PySequence_InPlaceRepeat", &sequenceInPlaceRepeat)
	list = foundationMakeList(t, 3)
	inPlace = sequenceInPlaceRepeat(list, 2)
	if inPlace == nil || PyList_Size(inPlace) != 2 {
		t.Fatal("PySequence_InPlaceRepeat failed")
	}
	_Py_DecRef(inPlace)
	_Py_DecRef(list)

	var sequenceRepeat func(unsafe.Pointer, int64) unsafe.Pointer
	foundationBind(t, handle, "PySequence_Repeat", &sequenceRepeat)
	list = foundationMakeList(t, 3)
	repeated := sequenceRepeat(list, 3)
	if repeated == nil || PyList_Size(repeated) != 3 {
		t.Fatal("PySequence_Repeat failed")
	}
	_Py_DecRef(repeated)
	_Py_DecRef(list)

	var seqIterNew func(unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PySeqIter_New", &seqIterNew)
	list = foundationMakeList(t, 11)
	iterator := seqIterNew(list)
	if iterator == nil {
		t.Fatal("PySeqIter_New failed")
	}
	var nextItem unsafe.Pointer
	if PyIter_NextItem(iterator, unsafe.Pointer(&nextItem)) != 1 || nextItem == nil || PyLong_AsLong(nextItem) != 11 {
		t.Fatal("PySeqIter_New iterator did not yield the list item")
	}
	_Py_DecRef(nextItem)
	_Py_DecRef(iterator)
	_Py_DecRef(list)

	baseTypeAddress, err := dynload.Sym(handle, "PyBaseObject_Type")
	if err != nil || baseTypeAddress == 0 {
		t.Fatalf("PyBaseObject_Type: %v", err)
	}
	var genericNew func(unsafe.Pointer, unsafe.Pointer, unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PyType_GenericNew", &genericNew)
	object := genericNew(foundationAddressPointer(baseTypeAddress), nil, nil)
	if object == nil {
		t.Fatal("PyType_GenericNew returned nil")
	}
	_Py_DecRef(object)

	var latin1String func(unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PyUnicode_AsLatin1String", &latin1String)
	unicode := PyUnicode_FromString(CString("A\u00e9"))
	latin1 := latin1String(unicode)
	if latin1 == nil || PyBytes_Size(latin1) != 2 || string(GoBytes(PyBytes_AsString(latin1), 2)) != "A\xe9" {
		t.Fatal("PyUnicode_AsLatin1String encoding mismatch")
	}
	_Py_DecRef(latin1)
	_Py_DecRef(unicode)
	unicode = PyUnicode_FromString(CString("😀"))
	if result := latin1String(unicode); result != nil || !HasError() {
		t.Fatal("PyUnicode_AsLatin1String accepted a non-Latin-1 character")
	}
	ClearError()
	_Py_DecRef(unicode)

	var ucs4Copy func(unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PyUnicode_AsUCS4Copy", &ucs4Copy)
	var memoryFree func(unsafe.Pointer)
	foundationBind(t, handle, "PyMem_Free", &memoryFree)
	unicode = PyUnicode_FromString(CString("A\u00e9😀"))
	wide := ucs4Copy(unicode)
	if wide == nil {
		t.Fatal("PyUnicode_AsUCS4Copy returned nil")
	}
	wantWide := []uint32{0x41, 0xe9, 0x1f600, 0}
	gotWide := unsafe.Slice((*uint32)(wide), len(wantWide))
	for i := range wantWide {
		if gotWide[i] != wantWide[i] {
			t.Fatalf("UCS4[%d]=%#x, want %#x", i, gotWide[i], wantWide[i])
		}
	}
	memoryFree(wide)
	_Py_DecRef(unicode)

	ClearError()
	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestFoundationSequenceInPlaceDispatchZeroLeak(t *testing.T) {
	handle := foundationOpenShim(t)
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	defer release()
	ClearError()
	foundationWarmup()

	typeDict := val.NewDictVal(5).AsDict()
	for _, method := range []struct {
		name   val.Value
		result string
	}{
		{val.DunderAdd, "add"},
		{val.DunderIAdd, "iadd"},
		{val.DunderMul, "mul"},
		{val.DunderIMul, "imul"},
	} {
		result := method.result
		typeDict.Set(method.name, val.NewBuiltinFuncVal(method.result, func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
			return val.NewStringVal(result)
		}))
	}
	typeDict.Set(val.DunderGetAttr, val.NewBuiltinFuncVal("FoundationSequenceOps.__getattr__", func(ctx *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		ctx.Raise(val.NewException(val.RuntimeErrorType, "boom"))
		return val.NoneVal()
	}))
	customType := val.MustNewType("FoundationSequenceOps", []*val.PyType{val.ObjectType}, typeDict)
	custom := val.NewInstanceOfType(customType)
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()
	customStub := val.ArenaToStub(custom)
	rightStub := val.ArenaToStub(val.Int64Val(1))

	var sequenceConcat func(unsafe.Pointer, unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PySequence_Concat", &sequenceConcat)
	var sequenceInPlaceConcat func(unsafe.Pointer, unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PySequence_InPlaceConcat", &sequenceInPlaceConcat)
	var sequenceRepeat func(unsafe.Pointer, int64) unsafe.Pointer
	foundationBind(t, handle, "PySequence_Repeat", &sequenceRepeat)
	var sequenceInPlaceRepeat func(unsafe.Pointer, int64) unsafe.Pointer
	foundationBind(t, handle, "PySequence_InPlaceRepeat", &sequenceInPlaceRepeat)
	var hasAttrString func(unsafe.Pointer, unsafe.Pointer) int32
	foundationBind(t, handle, "PyObject_HasAttrString", &hasAttrString)
	if got := hasAttrString(customStub, CString("missing")); got != 0 || HasError() {
		t.Fatalf("PyObject_HasAttrString propagated an attribute error: result=%d error=%v", got, HasError())
	}

	checkResult := func(name string, result unsafe.Pointer, want string) {
		t.Helper()
		if result == nil {
			t.Fatalf("%s returned NULL (error=%v)", name, ctx.ActiveException)
		}
		value := val.ArenaFromStub(result)
		if !value.IsAnyString() || value.AsString() != want {
			t.Fatalf("%s returned %v, want %q", name, value, want)
		}
		_Py_DecRef(result)
	}
	checkResult("PySequence_Concat", sequenceConcat(customStub, rightStub), "add")
	checkResult("PySequence_InPlaceConcat", sequenceInPlaceConcat(customStub, rightStub), "iadd")
	checkResult("PySequence_Repeat", sequenceRepeat(customStub, 2), "mul")
	checkResult("PySequence_InPlaceRepeat", sequenceInPlaceRepeat(customStub, 2), "imul")

	_Py_DecRef(rightStub)
	_Py_DecRef(customStub)
	ClearError()
	foundationCheckCounts(t, arena, h0, c0, r0)
}
