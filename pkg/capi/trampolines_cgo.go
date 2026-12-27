//go:build cgo

package capi

import "C"
import (
	"sync"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

var (
	savedThreadsMu   sync.Mutex
	savedThreadsNext uintptr = 1
	savedThreads             = map[uintptr]*val.ExecContext{}
)

//export fython_tramp_long_from_long
func fython_tramp_long_from_long(v int64) unsafe.Pointer {
	return PyLong_FromLong(v)
}

//export fython_tramp_long_from_ulonglong
func fython_tramp_long_from_ulonglong(v uint64) unsafe.Pointer {
	return PyLong_FromUnsignedLongLong(v)
}

//export fython_tramp_long_as_long
func fython_tramp_long_as_long(o unsafe.Pointer) int64 {
	return PyLong_AsLong(o)
}

//export fython_tramp_float_from_double
func fython_tramp_float_from_double(v float64) unsafe.Pointer {
	return PyFloat_FromDouble(v)
}

//export fython_tramp_unicode_from_str_size
func fython_tramp_unicode_from_str_size(p unsafe.Pointer, size int64) unsafe.Pointer {
	return PyUnicode_FromStringAndSize(p, size)
}

//export fython_tramp_unicode_as_utf8_size
func fython_tramp_unicode_as_utf8_size(o unsafe.Pointer, sizePtr unsafe.Pointer) uintptr {
	return uintptr(PyUnicode_AsUTF8AndSize(o, sizePtr))
}

//export fython_tramp_bytes_from_str_size
func fython_tramp_bytes_from_str_size(p unsafe.Pointer, size int64) unsafe.Pointer {
	return PyBytes_FromStringAndSize(p, size)
}

//export fython_tramp_bytes_as_string
func fython_tramp_bytes_as_string(o unsafe.Pointer) uintptr {
	return uintptr(PyBytes_AsString(o))
}

//export fython_tramp_bytes_size
func fython_tramp_bytes_size(o unsafe.Pointer) int64 {
	return PyBytes_Size(o)
}

//export fython_tramp_tuple_new
func fython_tramp_tuple_new(size int64) unsafe.Pointer {
	return PyTuple_New(size)
}

//export fython_tramp_tuple_size
func fython_tramp_tuple_size(o unsafe.Pointer) int64 {
	return PyTuple_Size(o)
}

//export fython_tramp_list_new
func fython_tramp_list_new(size int64) unsafe.Pointer {
	return PyList_New(size)
}

//export fython_tramp_list_append
func fython_tramp_list_append(o unsafe.Pointer, item unsafe.Pointer) int32 {
	return PyList_Append(o, item)
}

//export fython_tramp_dict_new
func fython_tramp_dict_new() unsafe.Pointer {
	return PyDict_New()
}

//export fython_tramp_dict_setitem
func fython_tramp_dict_setitem(o unsafe.Pointer, key unsafe.Pointer, valPtr unsafe.Pointer) int32 {
	return PyDict_SetItem(o, key, valPtr)
}

//export fython_tramp_dict_next
func fython_tramp_dict_next(o unsafe.Pointer, pos unsafe.Pointer, keyPtr unsafe.Pointer, valPtr unsafe.Pointer) int32 {
	return PyDict_Next(o, pos, keyPtr, valPtr)
}

//export fython_tramp_eval_save_thread
func fython_tramp_eval_save_thread() uintptr {
	ctx := CurrentContext()
	if ctx == nil {
		return 0
	}
	savedThreadsMu.Lock()
	id := savedThreadsNext
	savedThreadsNext++
	savedThreads[id] = ctx
	savedThreadsMu.Unlock()
	return id
}

//export fython_tramp_eval_restore_thread
func fython_tramp_eval_restore_thread(state uintptr) {
	if state == 0 {
		return
	}
	savedThreadsMu.Lock()
	ctx := savedThreads[state]
	delete(savedThreads, state)
	savedThreadsMu.Unlock()
	if ctx != nil {
		_ = AcquireGIL(ctx)
	}
}

//export fython_tramp_dealloc
func fython_tramp_dealloc(o unsafe.Pointer) {
	_Py_Dealloc(o)
}

//export fython_tramp_get_constant_borrowed
func fython_tramp_get_constant_borrowed(constantID uint32) unsafe.Pointer {
	return Py_GetConstantBorrowed(constantID)
}

//export fython_tramp_incref
func fython_tramp_incref(o unsafe.Pointer) {
	_Py_IncRef(o)
}

//export fython_tramp_decref
func fython_tramp_decref(o unsafe.Pointer) {
	_Py_DecRef(o)
}

//export fython_tramp_py_type
func fython_tramp_py_type(o unsafe.Pointer) unsafe.Pointer {
	return Py_TYPE(o)
}

//export fython_tramp_object_getattr
func fython_tramp_object_getattr(o unsafe.Pointer, attrName unsafe.Pointer) unsafe.Pointer {
	return PyObject_GetAttr(o, attrName)
}

//export fython_tramp_object_setattr
func fython_tramp_object_setattr(o unsafe.Pointer, attrName unsafe.Pointer, valPtr unsafe.Pointer) int32 {
	return PyObject_SetAttr(o, attrName, valPtr)
}

//export fython_tramp_type_get_flags
func fython_tramp_type_get_flags(typePtr unsafe.Pointer) uint64 {
	return PyType_GetFlags(typePtr)
}

//export fython_tramp_type_get_slot
func fython_tramp_type_get_slot(typePtr unsafe.Pointer, slot int32) unsafe.Pointer {
	return PyType_GetSlot(typePtr, slot)
}

//export fython_tramp_unicode_eq_utf8_size
func fython_tramp_unicode_eq_utf8_size(unicode unsafe.Pointer, strPtr unsafe.Pointer, size int64) int32 {
	return PyUnicode_EqualToUTF8AndSize(unicode, strPtr, size)
}

//export fython_tramp_object_isinstance
func fython_tramp_object_isinstance(instPtr unsafe.Pointer, clsPtr unsafe.Pointer) int32 {
	return PyObject_IsInstance(instPtr, clsPtr)
}

//export fython_tramp_set_add
func fython_tramp_set_add(setPtr unsafe.Pointer, keyPtr unsafe.Pointer) int32 {
	return PySet_Add(setPtr, keyPtr)
}

//export fython_tramp_dict_getitem_ref
func fython_tramp_dict_getitem_ref(dPtr unsafe.Pointer, kPtr unsafe.Pointer, resultPtr unsafe.Pointer) int32 {
	return PyDict_GetItemRef(dPtr, kPtr, resultPtr)
}

//export fython_tramp_unicode_new
func fython_tramp_unicode_new(size int64, maxchar uint32) unsafe.Pointer {
	return PyUnicode_New(size, maxchar)
}

//export fython_tramp_object_get_typedata
func fython_tramp_object_get_typedata(objPtr unsafe.Pointer, clsPtr unsafe.Pointer) unsafe.Pointer {
	return PyObject_GetTypeData(objPtr, clsPtr)
}

//export fython_tramp_object_richcompare_bool
func fython_tramp_object_richcompare_bool(aPtr unsafe.Pointer, bPtr unsafe.Pointer, op int32) int32 {
	return PyObject_RichCompareBool(aPtr, bPtr, op)
}

//export fython_tramp_dict_getitem
func fython_tramp_dict_getitem(dPtr unsafe.Pointer, kPtr unsafe.Pointer) unsafe.Pointer {
	return PyDict_GetItem(dPtr, kPtr)
}

//export fython_tramp_unicode_from_kind_and_data
func fython_tramp_unicode_from_kind_and_data(kind int32, buf unsafe.Pointer, size int64) unsafe.Pointer {
	return PyUnicode_FromKindAndData(kind, buf, size)
}

//export fython_tramp_unicode_get_length
func fython_tramp_unicode_get_length(o unsafe.Pointer) int64 {
	return PyUnicode_GetLength(o)
}

//export fython_tramp_dict_setdefault_ref
func fython_tramp_dict_setdefault_ref(mp, key, defVal, result unsafe.Pointer) int32 {
	return PyDict_SetDefaultRef(mp, key, defVal, result)
}

//export fython_tramp_dict_getitem_knownhash
func fython_tramp_dict_getitem_knownhash(mp, key unsafe.Pointer, hash int64) unsafe.Pointer {
	return PyDict_GetItemKnownHash(mp, key, hash)
}

//export fython_tramp_set_new
func fython_tramp_set_new(iterPtr unsafe.Pointer) unsafe.Pointer {
	return PySet_New(iterPtr)
}

//export fython_tramp_object_generic_setattr
func fython_tramp_object_generic_setattr(oPtr unsafe.Pointer, namePtr unsafe.Pointer, valPtr unsafe.Pointer) int32 {
	return PyObject_GenericSetAttr(oPtr, namePtr, valPtr)
}

//export fython_tramp_object_hasattr
func fython_tramp_object_hasattr(oPtr unsafe.Pointer, namePtr unsafe.Pointer) int32 {
	return PyObject_HasAttr(oPtr, namePtr)
}

//export fython_tramp_bytes_resize
func fython_tramp_bytes_resize(pvPtr unsafe.Pointer, newSize int64) int32 {
	return PyBytes_Resize(pvPtr, newSize)
}

//export fython_tramp_dict_setitem_knownhash_lh
func fython_tramp_dict_setitem_knownhash_lh(mp unsafe.Pointer, key unsafe.Pointer, item unsafe.Pointer, hash int64) int32 {
	return PyDict_SetItemKnownHashLockHeld(mp, key, item, hash)
}

// Additional static C-ABI dispatch trampolines covering all remaining abi3 slots.

//export fython_tramp_slot_1
func fython_tramp_slot_1(a0 int64) uintptr {
	return uintptr(PyLong_FromLongLong(a0))
}

//export fython_tramp_slot_3
func fython_tramp_slot_3(a0 int64) uintptr {
	return uintptr(PyLong_FromSsize_t(a0))
}

//export fython_tramp_slot_5
func fython_tramp_slot_5(a0 unsafe.Pointer) int64 {
	return PyLong_AsLongLong(a0)
}

//export fython_tramp_slot_6
func fython_tramp_slot_6(a0 unsafe.Pointer) int64 {
	return PyLong_AsSsize_t(a0)
}

//export fython_tramp_slot_7
func fython_tramp_slot_7(a0 int64) uintptr {
	return uintptr(PyBool_FromLong(a0))
}

//export fython_tramp_slot_9
func fython_tramp_slot_9(a0 unsafe.Pointer, a1 unsafe.Pointer) {
	PyFloat_AsDoublePtr(a0, a1)
}

//export fython_tramp_slot_10
func fython_tramp_slot_10(a0 float64, a1 float64) uintptr {
	return uintptr(PyComplex_FromDoubles(a0, a1))
}

//export fython_tramp_slot_11
func fython_tramp_slot_11(a0 unsafe.Pointer) uintptr {
	return uintptr(PyUnicode_FromString(a0))
}

//export fython_tramp_slot_13
func fython_tramp_slot_13(a0 unsafe.Pointer) uintptr {
	return uintptr(PyUnicode_AsUTF8(a0))
}

//export fython_tramp_slot_19
func fython_tramp_slot_19(a0 int64, a1 unsafe.Pointer) uintptr {
	return uintptr(PyTuple_Pack(a0, a1))
}

//export fython_tramp_slot_20
func fython_tramp_slot_20(a0 unsafe.Pointer, a1 int64) uintptr {
	return uintptr(PyTuple_GetItem(a0, a1))
}

//export fython_tramp_slot_21
func fython_tramp_slot_21(a0 unsafe.Pointer, a1 int64, a2 unsafe.Pointer) int32 {
	return PyTuple_SetItem(a0, a1, a2)
}

//export fython_tramp_slot_25
func fython_tramp_slot_25(a0 unsafe.Pointer, a1 int64) uintptr {
	return uintptr(PyList_GetItem(a0, a1))
}

//export fython_tramp_slot_26
func fython_tramp_slot_26(a0 unsafe.Pointer, a1 int64, a2 unsafe.Pointer) int32 {
	return PyList_SetItem(a0, a1, a2)
}

//export fython_tramp_slot_27
func fython_tramp_slot_27(a0 unsafe.Pointer) int64 {
	return PyList_Size(a0)
}

//export fython_tramp_slot_29
func fython_tramp_slot_29(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) int32 {
	return PyDict_SetItemString(a0, a1, a2)
}

//export fython_tramp_slot_30
func fython_tramp_slot_30(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyDict_GetItemString(a0, a1))
}

//export fython_tramp_slot_32
func fython_tramp_slot_32(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyDict_GetItemWithError(a0, a1))
}

//export fython_tramp_slot_34
func fython_tramp_slot_34(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) uintptr {
	return uintptr(PyObject_Call(a0, a1, a2))
}

//export fython_tramp_slot_35
func fython_tramp_slot_35(a0 unsafe.Pointer) uintptr {
	return uintptr(PyObject_CallNoArgs(a0))
}

//export fython_tramp_slot_36
func fython_tramp_slot_36(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 int64, a3 unsafe.Pointer) uintptr {
	return uintptr(PyObject_Vectorcall(a0, a1, a2, a3))
}

//export fython_tramp_slot_37
func fython_tramp_slot_37(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyObject_GetAttrString(a0, a1))
}

//export fython_tramp_slot_38
func fython_tramp_slot_38(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) int32 {
	return PyObject_SetAttrString(a0, a1, a2)
}

//export fython_tramp_slot_39
func fython_tramp_slot_39(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) int32 {
	return PyArg_ParseTuple(a0, a1, a2)
}

//export fython_tramp_slot_40
func fython_tramp_slot_40(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer, a3 unsafe.Pointer, a4 unsafe.Pointer) int32 {
	return PyArg_ParseTupleAndKeywords(a0, a1, a2, a3, a4)
}

//export fython_tramp_slot_41
func fython_tramp_slot_41(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 int64, a3 int64, a4 unsafe.Pointer) int32 {
	return PyArg_UnpackTuple(a0, a1, a2, a3, a4)
}

//export fython_tramp_slot_42
func fython_tramp_slot_42(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 int64) uintptr {
	return uintptr(Py_BuildValue(a0, a1, a2))
}

//export fython_tramp_slot_43
func fython_tramp_slot_43(a0 unsafe.Pointer, a1 int32) uintptr {
	return uintptr(PyModule_Create2(a0, a1))
}

//export fython_tramp_slot_44
func fython_tramp_slot_44(a0 unsafe.Pointer) uintptr {
	return uintptr(PyModuleDef_Init(a0))
}

//export fython_tramp_slot_45
func fython_tramp_slot_45(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) int32 {
	return PyModule_AddObject(a0, a1, a2)
}

//export fython_tramp_slot_46
func fython_tramp_slot_46(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) int32 {
	return PyModule_AddObjectRef(a0, a1, a2)
}

//export fython_tramp_slot_47
func fython_tramp_slot_47(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 int64) int32 {
	return PyModule_AddIntConstant(a0, a1, a2)
}

//export fython_tramp_slot_48
func fython_tramp_slot_48(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) int32 {
	return PyModule_AddStringConstant(a0, a1, a2)
}

//export fython_tramp_slot_49
func fython_tramp_slot_49(a0 unsafe.Pointer) uintptr {
	return uintptr(PyModule_GetState(a0))
}

//export fython_tramp_slot_50
func fython_tramp_slot_50(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) uintptr {
	return uintptr(PyCapsule_New(a0, a1, a2))
}

//export fython_tramp_slot_51
func fython_tramp_slot_51(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyCapsule_GetPointer(a0, a1))
}

//export fython_tramp_slot_52
func fython_tramp_slot_52(a0 unsafe.Pointer, a1 int32) uintptr {
	return uintptr(PyCapsule_Import(a0, a1))
}

//export fython_tramp_slot_53
func fython_tramp_slot_53(a0 unsafe.Pointer, a1 unsafe.Pointer) {
	PyErr_SetString(a0, a1)
}

//export fython_tramp_slot_54
func fython_tramp_slot_54(a0 unsafe.Pointer, a1 unsafe.Pointer) {
	PyErr_SetObject(a0, a1)
}

//export fython_tramp_slot_55
func fython_tramp_slot_55() uintptr {
	return uintptr(PyErr_Occurred())
}

//export fython_tramp_slot_56
func fython_tramp_slot_56() {
	PyErr_Clear()
}

//export fython_tramp_slot_57
func fython_tramp_slot_57(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer, a3 int64) uintptr {
	return uintptr(PyErr_Format(a0, a1, a2, a3))
}

//export fython_tramp_slot_58
func fython_tramp_slot_58() int32 {
	return PyGILState_Ensure()
}

//export fython_tramp_slot_59
func fython_tramp_slot_59(a0 int32) {
	PyGILState_Release(a0)
}

//export fython_tramp_slot_63
func fython_tramp_slot_63(a0 unsafe.Pointer, a1 unsafe.Pointer) int32 {
	return PyType_IsSubtype(a0, a1)
}

//export fython_tramp_slot_64
func fython_tramp_slot_64(a0 unsafe.Pointer) int32 {
	return PyType_Ready(a0)
}

//export fython_tramp_slot_65
func fython_tramp_slot_65(a0 unsafe.Pointer) uintptr {
	return uintptr(PyObject_Type(a0))
}

//export fython_tramp_slot_66
func fython_tramp_slot_66(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) uintptr {
	return uintptr(PyCFunction_NewEx(a0, a1, a2))
}

//export fython_tramp_slot_67
func fython_tramp_slot_67(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) {
	PyErr_NormalizeException(a0, a1, a2)
}

//export fython_tramp_slot_68
func fython_tramp_slot_68() uintptr {
	return uintptr(PyErr_GetCause())
}

//export fython_tramp_slot_69
func fython_tramp_slot_69() uintptr {
	return uintptr(PyErr_GetContext())
}

//export fython_tramp_slot_70
func fython_tramp_slot_70(a0 unsafe.Pointer) uintptr {
	return uintptr(PyType_FromSpec(a0))
}

//export fython_tramp_slot_71
func fython_tramp_slot_71(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyType_FromSpecWithBases(a0, a1))
}

//export fython_tramp_slot_72
func fython_tramp_slot_72(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) uintptr {
	return uintptr(PyType_FromModuleAndSpec(a0, a1, a2))
}

//export fython_tramp_slot_73
func fython_tramp_slot_73(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 int32) int32 {
	return PyObject_GetBuffer(a0, a1, a2)
}

//export fython_tramp_slot_74
func fython_tramp_slot_74(a0 unsafe.Pointer) {
	PyBuffer_Release(a0)
}

//export fython_tramp_slot_75
func fython_tramp_slot_75(a0 unsafe.Pointer) int32 {
	return PyObject_CheckBuffer(a0)
}

//export fython_tramp_slot_76
func fython_tramp_slot_76(a0 unsafe.Pointer) int64 {
	return PyBuffer_SizeFromFormat(a0)
}

//export fython_tramp_slot_77
func fython_tramp_slot_77(a0 int32, a1 unsafe.Pointer, a2 unsafe.Pointer, a3 int32, a4 byte) {
	PyBuffer_FillContiguousStrides(a0, a1, a2, a3, a4)
}

//export fython_tramp_slot_78
func fython_tramp_slot_78(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer, a3 int64, a4 int32, a5 int32) int32 {
	return PyBuffer_FillInfo(a0, a1, a2, a3, a4, a5)
}

//export fython_tramp_slot_79
func fython_tramp_slot_79(a0 unsafe.Pointer, a1 byte) int32 {
	return PyBuffer_IsContiguous(a0, a1)
}

//export fython_tramp_slot_80
func fython_tramp_slot_80(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer, a3 unsafe.Pointer) uintptr {
	return uintptr(PyCMethod_New(a0, a1, a2, a3))
}

//export fython_tramp_slot_81
func fython_tramp_slot_81(a0 unsafe.Pointer) int64 {
	return PyDict_Size(a0)
}

//export fython_tramp_slot_82
func fython_tramp_slot_82() uintptr {
	return uintptr(PyErr_GetRaisedException())
}

//export fython_tramp_slot_83
func fython_tramp_slot_83(a0 unsafe.Pointer, a1 unsafe.Pointer) int32 {
	return PyErr_GivenExceptionMatches(a0, a1)
}

//export fython_tramp_slot_84
func fython_tramp_slot_84(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer, a3 unsafe.Pointer) uintptr {
	return uintptr(PyErr_NewExceptionWithDoc(a0, a1, a2, a3))
}

//export fython_tramp_slot_85
func fython_tramp_slot_85(a0 int32) {
	PyErr_PrintEx(a0)
}

//export fython_tramp_slot_86
func fython_tramp_slot_86(a0 unsafe.Pointer) {
	PyErr_SetRaisedException(a0)
}

//export fython_tramp_slot_87
func fython_tramp_slot_87(a0 unsafe.Pointer) {
	PyErr_WriteUnraisable(a0)
}

//export fython_tramp_slot_88
func fython_tramp_slot_88(a0 unsafe.Pointer) uintptr {
	return uintptr(PyException_GetTraceback(a0))
}

//export fython_tramp_slot_90
func fython_tramp_slot_90(a0 unsafe.Pointer) uintptr {
	return uintptr(PyImport_Import(a0))
}

//export fython_tramp_slot_93
func fython_tramp_slot_93() uintptr {
	return uintptr(PyInterpreterState_Get())
}

//export fython_tramp_slot_94
func fython_tramp_slot_94(a0 unsafe.Pointer) int64 {
	return PyInterpreterState_GetID(a0)
}

//export fython_tramp_slot_95
func fython_tramp_slot_95() int32 {
	return Py_IsFinalizing()
}

//export fython_tramp_slot_96
func fython_tramp_slot_96() int32 {
	return Py_IsInitialized()
}

//export fython_tramp_slot_97
func fython_tramp_slot_97(a0 unsafe.Pointer, a1 unsafe.Pointer) int32 {
	return Py_IS_TYPE(a0, a1)
}

//export fython_tramp_slot_99
func fython_tramp_slot_99(a0 unsafe.Pointer) uint64 {
	return PyLong_AsUnsignedLongLong(a0)
}

//export fython_tramp_slot_100
func fython_tramp_slot_100(a0 unsafe.Pointer) int32 {
	return PyModule_Exec(a0)
}

//export fython_tramp_slot_101
func fython_tramp_slot_101(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyModule_FromSlotsAndSpec(a0, a1))
}

//export fython_tramp_slot_102
func fython_tramp_slot_102(a0 unsafe.Pointer) uintptr {
	return uintptr(PyModule_GetDict(a0))
}

//export fython_tramp_slot_103
func fython_tramp_slot_103(a0 unsafe.Pointer) uintptr {
	return uintptr(PyModule_GetNameObject(a0))
}

//export fython_tramp_slot_104
func fython_tramp_slot_104(a0 unsafe.Pointer) uintptr {
	return uintptr(PyNumber_Index(a0))
}

//export fython_tramp_slot_107
func fython_tramp_slot_107(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) int32 {
	return PyObject_SetItem(a0, a1, a2)
}

//export fython_tramp_slot_108
func fython_tramp_slot_108(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 uint64, a3 unsafe.Pointer) uintptr {
	return uintptr(PyObject_VectorcallMethod(a0, a1, a2, a3))
}

//export fython_tramp_slot_109
func fython_tramp_slot_109(a0 unsafe.Pointer, a1 unsafe.Pointer) int32 {
	return PyTraceBack_Print(a0, a1)
}

//export fython_tramp_slot_111
func fython_tramp_slot_111(a0 unsafe.Pointer) uintptr {
	return uintptr(PyType_GetModuleName(a0))
}

//export fython_tramp_slot_112
func fython_tramp_slot_112(a0 unsafe.Pointer) uintptr {
	return uintptr(PyType_GetName(a0))
}

//export fython_tramp_slot_113
func fython_tramp_slot_113(a0 unsafe.Pointer) uintptr {
	return uintptr(PyType_GetQualName(a0))
}

//export fython_tramp_slot_115
func fython_tramp_slot_115(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) uintptr {
	return uintptr(PyUnicode_AsEncodedString(a0, a1, a2))
}

//export fython_tramp_slot_116
func fython_tramp_slot_116(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 int64, a3 int64, a4 int64, a5 unsafe.Pointer) uintptr {
	return uintptr(PyUnicodeDecodeError_Create(a0, a1, a2, a3, a4, a5))
}

//export fython_tramp_slot_118
func fython_tramp_slot_118(a0 unsafe.Pointer) {
	PyUnicode_InternInPlace(a0)
}

//export fython_tramp_slot_119
func fython_tramp_slot_119(a0 unsafe.Pointer) uintptr {
	return uintptr(PyObject_Repr(a0))
}

//export fython_tramp_slot_120
func fython_tramp_slot_120(a0 unsafe.Pointer) uintptr {
	return uintptr(PyObject_Str(a0))
}

//export fython_tramp_slot_121
func fython_tramp_slot_121(a0 unsafe.Pointer) uintptr {
	return uintptr(PyException_GetCause(a0))
}

//export fython_tramp_slot_122
func fython_tramp_slot_122(a0 unsafe.Pointer, a1 unsafe.Pointer) {
	PyException_SetCause(a0, a1)
}

//export fython_tramp_slot_123
func fython_tramp_slot_123(a0 unsafe.Pointer, a1 unsafe.Pointer) int32 {
	return PyException_SetTraceback(a0, a1)
}

//export fython_tramp_slot_124
func fython_tramp_slot_124(a0 unsafe.Pointer) uintptr {
	return uintptr(PyFrozenSet_New(a0))
}

//export fython_tramp_slot_125
func fython_tramp_slot_125(a0 unsafe.Pointer) uintptr {
	return uintptr(PyImport_ImportModule(a0))
}

//export fython_tramp_slot_126
func fython_tramp_slot_126(a0 uint64) uintptr {
	return uintptr(PyLong_FromUnsignedLong(a0))
}

//export fython_tramp_slot_127
func fython_tramp_slot_127(a0 unsafe.Pointer) uintptr {
	return uintptr(PyLong_FromVoidPtr(a0))
}

//export fython_tramp_slot_128
func fython_tramp_slot_128(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyNumber_And(a0, a1))
}

//export fython_tramp_slot_129
func fython_tramp_slot_129(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyNumber_FloorDivide(a0, a1))
}

//export fython_tramp_slot_130
func fython_tramp_slot_130(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyNumber_Multiply(a0, a1))
}

//export fython_tramp_slot_131
func fython_tramp_slot_131(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) uintptr {
	return uintptr(PyNumber_Power(a0, a1, a2))
}

//export fython_tramp_slot_132
func fython_tramp_slot_132(a0 unsafe.Pointer, a1 unsafe.Pointer) int32 {
	return PyObject_DelItem(a0, a1)
}

//export fython_tramp_slot_133
func fython_tramp_slot_133(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyObject_GetItem(a0, a1))
}

//export fython_tramp_slot_134
func fython_tramp_slot_134(a0 unsafe.Pointer) uintptr {
	return uintptr(PyObject_GetIter(a0))
}

//export fython_tramp_slot_135
func fython_tramp_slot_135(a0 unsafe.Pointer) int64 {
	return PyObject_Hash(a0)
}

//export fython_tramp_slot_137
func fython_tramp_slot_137(a0 unsafe.Pointer, a1 unsafe.Pointer) int32 {
	return PyObject_IsSubclass(a0, a1)
}

//export fython_tramp_slot_138
func fython_tramp_slot_138(a0 unsafe.Pointer) int32 {
	return PyObject_IsTrue(a0)
}

//export fython_tramp_slot_139
func fython_tramp_slot_139(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 int32) uintptr {
	return uintptr(PyObject_RichCompare(a0, a1, a2))
}

//export fython_tramp_slot_140
func fython_tramp_slot_140(a0 unsafe.Pointer) int64 {
	return PyObject_Size(a0)
}

//export fython_tramp_slot_141
func fython_tramp_slot_141(a0 unsafe.Pointer) int32 {
	return PySequence_Check(a0)
}

//export fython_tramp_slot_142
func fython_tramp_slot_142(a0 unsafe.Pointer, a1 unsafe.Pointer) int32 {
	return PySequence_Contains(a0, a1)
}

//export fython_tramp_slot_143
func fython_tramp_slot_143(a0 unsafe.Pointer, a1 int64, a2 int64) uintptr {
	return uintptr(PySequence_GetSlice(a0, a1, a2))
}

//export fython_tramp_slot_144
func fython_tramp_slot_144(a0 unsafe.Pointer) int64 {
	return PySequence_Size(a0)
}

//export fython_tramp_slot_146
func fython_tramp_slot_146(a0 int64, a1 unsafe.Pointer, a2 unsafe.Pointer, a3 int64) int64 {
	return PySlice_AdjustIndices(a0, a1, a2, a3)
}

//export fython_tramp_slot_147
func fython_tramp_slot_147(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer, a3 unsafe.Pointer) int32 {
	return PySlice_Unpack(a0, a1, a2, a3)
}

//export fython_tramp_slot_148
func fython_tramp_slot_148(a0 unsafe.Pointer) int32 {
	return PyCallable_Check(a0)
}

//export fython_tramp_slot_149
func fython_tramp_slot_149() uintptr {
	return uintptr(PyErr_NoMemory())
}

//export fython_tramp_slot_150
func fython_tramp_slot_150(a0 unsafe.Pointer) uintptr {
	return uintptr(PyList_AsTuple(a0))
}

//export fython_tramp_slot_151
func fython_tramp_slot_151(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) int32 {
	return PyModule_Add(a0, a1, a2)
}

//export fython_tramp_slot_152
func fython_tramp_slot_152(a0 unsafe.Pointer) uintptr {
	return uintptr(PyUnicode_AsUTF8String(a0))
}

//export fython_tramp_slot_153
func fython_tramp_slot_153(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) uintptr {
	return uintptr(PyUnicode_FromEncodedObject(a0, a1, a2))
}

//export fython_tramp_slot_154
func fython_tramp_slot_154(a0 unsafe.Pointer) uintptr {
	return uintptr(PyByteArray_AsString(a0))
}

//export fython_tramp_slot_155
func fython_tramp_slot_155(a0 unsafe.Pointer) int64 {
	return PyByteArray_Size(a0)
}

//export fython_tramp_slot_157
func fython_tramp_slot_157(a0 unsafe.Pointer, a1 unsafe.Pointer) int32 {
	return PyIter_NextItem(a0, a1)
}

//export fython_tramp_slot_158
func fython_tramp_slot_158(a0 unsafe.Pointer, a1 int64) uintptr {
	return uintptr(PyList_GetItemRef(a0, a1))
}

//export fython_tramp_slot_159
func fython_tramp_slot_159(a0 unsafe.Pointer) uintptr {
	return uintptr(PyMemoryView_FromObject(a0))
}

//export fython_tramp_slot_161
func fython_tramp_slot_161(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer, a3 unsafe.Pointer, a4 uint64) uintptr {
	return uintptr(PyObject_CallMethod(a0, a1, a2, a3, a4))
}

//export fython_tramp_slot_162
func fython_tramp_slot_162(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 int64, a3 unsafe.Pointer) uintptr {
	return uintptr(PyObject_CallMethodObjArgs(a0, a1, a2, a3))
}

//export fython_tramp_slot_163
func fython_tramp_slot_163(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer, a3 uint64) uintptr {
	return uintptr(PyObject_CallFunction(a0, a1, a2, a3))
}

//export fython_tramp_slot_164
func fython_tramp_slot_164(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyObject_GenericGetDict(a0, a1))
}

//export fython_tramp_slot_165
func fython_tramp_slot_165(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) int32 {
	return PyObject_GenericSetDict(a0, a1, a2)
}

//export fython_tramp_slot_167
func fython_tramp_slot_167(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyObject_GetTypeData_DuringGC(a0, a1))
}

//export fython_tramp_slot_168
func fython_tramp_slot_168(a0 unsafe.Pointer) int32 {
	return PyType_Freeze(a0)
}

//export fython_tramp_slot_169
func fython_tramp_slot_169(a0 unsafe.Pointer) uintptr {
	return uintptr(PyType_FromSlots(a0))
}

//export fython_tramp_slot_170
func fython_tramp_slot_170(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(Py_GenericAlias(a0, a1))
}

//export fython_tramp_slot_171
func fython_tramp_slot_171(a0 unsafe.Pointer, a1 unsafe.Pointer) {
	PyComplex_RealAsDoublePtr(a0, a1)
}

//export fython_tramp_slot_172
func fython_tramp_slot_172(a0 unsafe.Pointer, a1 unsafe.Pointer) {
	PyComplex_ImagAsDoublePtr(a0, a1)
}

//export fython_tramp_slot_173
func fython_tramp_slot_173(a0 unsafe.Pointer) {
	PyDict_Clear(a0)
}

//export fython_tramp_slot_174
func fython_tramp_slot_174(a0 unsafe.Pointer, a1 unsafe.Pointer) int32 {
	return PyDict_Contains(a0, a1)
}

//export fython_tramp_slot_175
func fython_tramp_slot_175(a0 unsafe.Pointer) uintptr {
	return uintptr(PyDict_Copy(a0))
}

//export fython_tramp_slot_176
func fython_tramp_slot_176(a0 unsafe.Pointer, a1 unsafe.Pointer) int32 {
	return PyDict_DelItem(a0, a1)
}

//export fython_tramp_slot_177
func fython_tramp_slot_177(a0 unsafe.Pointer) uintptr {
	return uintptr(PyDict_Keys(a0))
}

//export fython_tramp_slot_178
func fython_tramp_slot_178(a0 unsafe.Pointer, a1 unsafe.Pointer) int32 {
	return PyDict_Update(a0, a1)
}

//export fython_tramp_slot_179
func fython_tramp_slot_179(a0 unsafe.Pointer) uintptr {
	return uintptr(PyFrozenDict_New(a0))
}

//export fython_tramp_slot_180
func fython_tramp_slot_180(a0 unsafe.Pointer) uintptr {
	return uintptr(PyMapping_Items(a0))
}

//export fython_tramp_slot_182
func fython_tramp_slot_182(a0 unsafe.Pointer, a1 unsafe.Pointer) int32 {
	return PySet_Contains(a0, a1)
}

//export fython_tramp_slot_183
func fython_tramp_slot_183(a0 unsafe.Pointer, a1 int64, a2 int64) uintptr {
	return uintptr(PyList_GetSlice(a0, a1, a2))
}

//export fython_tramp_slot_184
func fython_tramp_slot_184(a0 unsafe.Pointer) int32 {
	return PyIter_Check(a0)
}

//export fython_tramp_slot_185
func fython_tramp_slot_185(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyNumber_Remainder(a0, a1))
}

//export fython_tramp_slot_186
func fython_tramp_slot_186(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyNumber_TrueDivide(a0, a1))
}

//export fython_tramp_slot_187
func fython_tramp_slot_187(a0 int32) uintptr {
	return uintptr(PyLong_FromInt32(a0))
}

//export fython_tramp_slot_188
func fython_tramp_slot_188(a0 uint32) uintptr {
	return uintptr(PyLong_FromUInt32(a0))
}

//export fython_tramp_slot_189
func fython_tramp_slot_189(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 int64, a3 int32) int64 {
	return PyLong_AsNativeBytes(a0, a1, a2, a3)
}

//export fython_tramp_slot_190
func fython_tramp_slot_190(a0 unsafe.Pointer, a1 uint64, a2 int32) uintptr {
	return uintptr(PyLong_FromNativeBytes(a0, a1, a2))
}

//export fython_tramp_slot_191
func fython_tramp_slot_191(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer, a3 unsafe.Pointer) int32 {
	return PyLong_ExportMeta(a0, a1, a2, a3)
}

//export fython_tramp_slot_192
func fython_tramp_slot_192(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 int64) int32 {
	return PyLong_ExportDigits(a0, a1, a2)
}

//export fython_tramp_slot_193
func fython_tramp_slot_193(a0 int32, a1 unsafe.Pointer, a2 int64) uintptr {
	return uintptr(PyLong_FromBase30(a0, a1, a2))
}

//export fython_tramp_slot_194
func fython_tramp_slot_194(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyObject_CallOneArg(a0, a1))
}

//export fython_tramp_slot_195
func fython_tramp_slot_195(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 uint64, a3 unsafe.Pointer) uintptr {
	return uintptr(PyObject_VectorcallDict(a0, a1, a2, a3))
}

//export fython_tramp_slot_196
func fython_tramp_slot_196(a0 unsafe.Pointer) uintptr {
	return uintptr(PyObject_Dir(a0))
}

//export fython_tramp_slot_198
func fython_tramp_slot_198(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) int32 {
	return PyObject_GetOptionalAttr(a0, a1, a2)
}

//export fython_tramp_slot_199
func fython_tramp_slot_199(a0 unsafe.Pointer, a1 unsafe.Pointer) int32 {
	return PyObject_HasAttrWithError(a0, a1)
}

//export fython_tramp_slot_200
func fython_tramp_slot_200(a0 unsafe.Pointer, a1 int64) int64 {
	return PyObject_LengthHint(a0, a1)
}

//export fython_tramp_slot_201
func fython_tramp_slot_201(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyObject_Init(a0, a1))
}

//export fython_tramp_slot_202
func fython_tramp_slot_202(a0 unsafe.Pointer, a1 int64) uintptr {
	return uintptr(PyType_GenericAlloc(a0, a1))
}

//export fython_tramp_slot_203
func fython_tramp_slot_203(a0 uint32) uintptr {
	return uintptr(Py_GetConstant(a0))
}

//export fython_tramp_slot_204
func fython_tramp_slot_204(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) uintptr {
	return uintptr(PyErr_NewException(a0, a1, a2))
}

//export fython_tramp_slot_205
func fython_tramp_slot_205(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyMapping_GetItemString(a0, a1))
}

//export fython_tramp_slot_207
func fython_tramp_slot_207(a0 unsafe.Pointer) uintptr {
	return uintptr(PyType_GetDict(a0))
}

//export fython_tramp_slot_208
func fython_tramp_slot_208(a0 unsafe.Pointer) uintptr {
	return uintptr(PyUnicode_InternFromString(a0))
}

//export fython_tramp_slot_209
func fython_tramp_slot_209(a0 unsafe.Pointer, a1 int64) int64 {
	return Py_HashBuffer(a0, a1)
}

//export fython_tramp_slot_211
func fython_tramp_slot_211(a0 int64) uintptr {
	return uintptr(PyDict_NewPresized(a0))
}

//export fython_tramp_slot_213
func fython_tramp_slot_213(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 uint64, a3 int32, a4 int32, a5 int32) int32 {
	return PyLong_AsByteArray(a0, a1, a2, a3, a4, a5)
}

//export fython_tramp_slot_214
func fython_tramp_slot_214(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 int64) uintptr {
	return uintptr(PyUnicode_FromFormat(a0, a1, a2))
}

//export fython_tramp_slot_216
func fython_tramp_slot_216(a0 unsafe.Pointer, a1 int64, a2 int64) uintptr {
	return uintptr(PyTuple_GetSlice(a0, a1, a2))
}

//export fython_tramp_slot_217
func fython_tramp_slot_217(a0 unsafe.Pointer) uintptr {
	return uintptr(PyBytes_FromObject(a0))
}

//export fython_tramp_slot_219
func fython_tramp_slot_219(a0 unsafe.Pointer) int32 {
	return PyList_Reverse(a0)
}

//export fython_tramp_slot_220
func fython_tramp_slot_220(a0 unsafe.Pointer) uint64 {
	return PyLong_AsSize_t(a0)
}

//export fython_tramp_slot_221
func fython_tramp_slot_221(a0 unsafe.Pointer) uint64 {
	return PyLong_AsUnsignedLong(a0)
}

//export fython_tramp_slot_222
func fython_tramp_slot_222(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 int32) uintptr {
	return uintptr(PyLong_FromString(a0, a1, a2))
}

//export fython_tramp_slot_223
func fython_tramp_slot_223(a0 unsafe.Pointer, a1 int32) uintptr {
	return uintptr(PyLong_FromUnicodeObject(a0, a1))
}

//export fython_tramp_slot_224
func fython_tramp_slot_224(a0 unsafe.Pointer) uintptr {
	return uintptr(PyMapping_Keys(a0))
}

//export fython_tramp_slot_225
func fython_tramp_slot_225(a0 unsafe.Pointer) uintptr {
	return uintptr(PyMapping_Values(a0))
}

//export fython_tramp_slot_226
func fython_tramp_slot_226(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyObject_CallObject(a0, a1))
}

//export fython_tramp_slot_228
func fython_tramp_slot_228(a0 unsafe.Pointer) uintptr {
	return uintptr(PyUnicode_FromObject(a0))
}

//export fython_tramp_slot_230
func fython_tramp_slot_230(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyUnicode_Join(a0, a1))
}

//export fython_tramp_slot_231
func fython_tramp_slot_231(a0 unsafe.Pointer, a1 int64, a2 int64) uintptr {
	return uintptr(PyUnicode_Substring(a0, a1, a2))
}

//export fython_tramp_slot_232
func fython_tramp_slot_232(a0 unsafe.Pointer) int32 {
	return PyArg_ValidateKeywordArguments(a0)
}

//export fython_tramp_slot_233
func fython_tramp_slot_233(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) int32 {
	return PyDict_Pop(a0, a1, a2)
}

//export fython_tramp_slot_234
func fython_tramp_slot_234(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) uintptr {
	return uintptr(PyDict_SetDefault(a0, a1, a2))
}

//export fython_tramp_slot_237
func fython_tramp_slot_237(a0 unsafe.Pointer) uintptr {
	return uintptr(PyImport_AddModuleRef(a0))
}

//export fython_tramp_slot_238
func fython_tramp_slot_238(a0 unsafe.Pointer) uintptr {
	return uintptr(PyImport_GetModule(a0))
}

//export fython_tramp_slot_239
func fython_tramp_slot_239() uintptr {
	return uintptr(PyImport_GetModuleDict())
}

//export fython_tramp_slot_240
func fython_tramp_slot_240(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer, a3 unsafe.Pointer, a4 int32) uintptr {
	return uintptr(PyImport_ImportModuleLevelObject(a0, a1, a2, a3, a4))
}

//export fython_tramp_slot_241
func fython_tramp_slot_241(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyMethod_New(a0, a1))
}

//export fython_tramp_slot_242
func fython_tramp_slot_242(a0 unsafe.Pointer) uintptr {
	return uintptr(PyModule_GetName(a0))
}

//export fython_tramp_slot_243
func fython_tramp_slot_243(a0 unsafe.Pointer) uintptr {
	return uintptr(PyModule_NewObject(a0))
}

//export fython_tramp_slot_244
func fython_tramp_slot_244(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyNumber_InPlaceAdd(a0, a1))
}

//export fython_tramp_slot_245
func fython_tramp_slot_245(a0 unsafe.Pointer) {
	PyObject_ClearManagedDict(a0)
}

//export fython_tramp_slot_246
func fython_tramp_slot_246(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer) int32 {
	return PyObject_VisitManagedDict(a0, a1, a2)
}

//export fython_tramp_slot_247
func fython_tramp_slot_247(a0 unsafe.Pointer) uintptr {
	return uintptr(PyObject_GetDictPtr(a0))
}

//export fython_tramp_slot_248
func fython_tramp_slot_248(a0 unsafe.Pointer, a1 unsafe.Pointer, a2 unsafe.Pointer, a3 unsafe.Pointer) uintptr {
	return uintptr(PyType_FromMetaclass(a0, a1, a2, a3))
}

//export fython_tramp_slot_249
func fython_tramp_slot_249(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyType_Lookup(a0, a1))
}

//export fython_tramp_slot_250
func fython_tramp_slot_250(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyUnicode_Concat(a0, a1))
}

//export fython_tramp_slot_251
func fython_tramp_slot_251(a0 unsafe.Pointer, a1 int64, a2 unsafe.Pointer) uintptr {
	return uintptr(PyUnicode_DecodeLatin1(a0, a1, a2))
}

//export fython_tramp_slot_252
func fython_tramp_slot_252(a0 unsafe.Pointer, a1 int64, a2 unsafe.Pointer) uintptr {
	return uintptr(PyUnicode_DecodeUTF8(a0, a1, a2))
}

//export fython_tramp_slot_253
func fython_tramp_slot_253(a0 unsafe.Pointer) int32 {
	return PyLong_AsInt(a0)
}

//export fython_tramp_slot_254
func fython_tramp_slot_254(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyObject_Format(a0, a1))
}

//export fython_tramp_slot_255
func fython_tramp_slot_255(a0 unsafe.Pointer, a1 int64, a2 unsafe.Pointer, a3 int64, a4 int64) int64 {
	return PyUnicode_CopyCharacters(a0, a1, a2, a3, a4)
}

//export fython_tramp_slot_256
func fython_tramp_slot_256(a0 unsafe.Pointer, a1 uint32, a2 int64, a3 int64, a4 int32) int64 {
	return PyUnicode_FindChar(a0, a1, a2, a3, a4)
}

//export fython_tramp_slot_257
func fython_tramp_slot_257(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyUnicode_Format(a0, a1))
}

//export fython_tramp_slot_258
func fython_tramp_slot_258(a0 int32) uintptr {
	return uintptr(PyUnicode_FromOrdinal(a0))
}

//export fython_tramp_slot_259
func fython_tramp_slot_259(a0 unsafe.Pointer, a1 int64, a2 int32) uintptr {
	return uintptr(PyMemoryView_FromMemory(a0, a1, a2))
}

//export fython_tramp_slot_260
func fython_tramp_slot_260(a0 unsafe.Pointer, a1 int64) int32 {
	return PyByteArray_Resize(a0, a1)
}

//export fython_tramp_slot_261
func fython_tramp_slot_261(a0 unsafe.Pointer, a1 unsafe.Pointer) uintptr {
	return uintptr(PyType_GetModuleByDef(a0, a1))
}

//export fython_tramp_slot_262
func fython_tramp_slot_262() uintptr {
	return uintptr(PyContext_CopyCurrent())
}

//export fython_tramp_slot_263
func fython_tramp_slot_263(a0 unsafe.Pointer) int32 {
	return PyContext_Enter(a0)
}

//export fython_tramp_slot_264
func fython_tramp_slot_264(a0 unsafe.Pointer) int32 {
	return PyContext_Exit(a0)
}

//export fython_tramp_slot_265
func fython_tramp_slot_265(a0 unsafe.Pointer, a1 int32, a2 byte) uintptr {
	return uintptr(PyMemoryView_GetContiguous(a0, a1, a2))
}

//export fython_tramp_slot_266
func fython_tramp_slot_266(a0 unsafe.Pointer) uintptr {
	return uintptr(PyDictProxy_New(a0))
}

//export fython_tramp_slot_267
func fython_tramp_slot_267(a0, a1 unsafe.Pointer, a2 int32) int32 {
	return PyDict_Merge(a0, a1, a2)
}

//export fython_tramp_slot_268
func fython_tramp_slot_268(a0, a1 unsafe.Pointer) int64 {
	return PyLong_AsLongAndOverflow(a0, a1)
}

//export fython_tramp_slot_269
func fython_tramp_slot_269(a0, a1 unsafe.Pointer) int64 {
	return PyLong_AsLongLongAndOverflow(a0, a1)
}

//export fython_tramp_slot_270
func fython_tramp_slot_270(a0, a1 unsafe.Pointer) uintptr {
	return uintptr(PyNumber_Add(a0, a1))
}

//export fython_tramp_slot_271
func fython_tramp_slot_271(a0, a1 unsafe.Pointer) uintptr {
	return uintptr(PyNumber_InPlaceMultiply(a0, a1))
}

//export fython_tramp_slot_272
func fython_tramp_slot_272(a0, a1 unsafe.Pointer) uintptr {
	return uintptr(PyContextVar_New(a0, a1))
}

//export fython_tramp_slot_273
func fython_tramp_slot_273(a0, a1, a2 unsafe.Pointer) int32 {
	return PyContextVar_Get(a0, a1, a2)
}

//export fython_tramp_slot_274
func fython_tramp_slot_274(a0, a1 unsafe.Pointer) uintptr {
	return uintptr(PyContextVar_Set(a0, a1))
}

//export fython_tramp_slot_275
func fython_tramp_slot_275(a0, a1, a2 unsafe.Pointer) uintptr {
	return uintptr(PyVectorcall_Call(a0, a1, a2))
}

//export fython_tramp_slot_276
func fython_tramp_slot_276(a0 unsafe.Pointer) int32 {
	return PyUnstable_Object_IsUniqueReferencedTemporary(a0)
}

// Dynamic C-type slot trampolines (replacing genericTp*Cb purego.NewCallback sites).

//export fython_tramp_tp_alloc
func fython_tramp_tp_alloc(a0 unsafe.Pointer, a1 int64) uintptr {
	return uintptr(goTpAlloc(a0, a1))
}

//export fython_tramp_tp_free
func fython_tramp_tp_free(a0 unsafe.Pointer) {
	goTpFree(a0)
}

//export fython_tramp_tp_new
func fython_tramp_tp_new(a0, a1, a2 unsafe.Pointer) uintptr {
	return uintptr(goTpNew(a0, a1, a2))
}

//export fython_tramp_tp_init
func fython_tramp_tp_init(a0, a1, a2 unsafe.Pointer) int32 {
	return goTpInit(a0, a1, a2)
}

//export fython_tramp_tp_dealloc
func fython_tramp_tp_dealloc(a0 unsafe.Pointer) {
	goTpDealloc(a0)
}

//export fython_tramp_tp_repr
func fython_tramp_tp_repr(a0 unsafe.Pointer) uintptr {
	return uintptr(PyObject_Repr(a0))
}

//export fython_tramp_tp_str
func fython_tramp_tp_str(a0 unsafe.Pointer) uintptr {
	return uintptr(PyObject_Str(a0))
}

//export fython_tramp_tp_hash
func fython_tramp_tp_hash(a0 unsafe.Pointer) int64 {
	return PyObject_Hash(a0)
}

//export fython_tramp_tp_iternext
func fython_tramp_tp_iternext(a0 unsafe.Pointer) uintptr {
	return uintptr(goTpIterNext(a0))
}

//export fython_tramp_tp_descr_get
func fython_tramp_tp_descr_get(a0, a1, a2 unsafe.Pointer) uintptr {
	return uintptr(goTpDescrGet(a0, a1, a2))
}

// DateTime C-API trampolines (replacing pyDateTimeCAPI purego.NewCallback sites).

//export fython_tramp_dt_date_from_date
func fython_tramp_dt_date_from_date(a0, a1, a2 int32, a3 unsafe.Pointer) uintptr {
	return uintptr(dtDateFromDate(a0, a1, a2, a3))
}

//export fython_tramp_dt_datetime_from_date_and_time
func fython_tramp_dt_datetime_from_date_and_time(a0, a1, a2, a3, a4, a5, a6 int32, a7, a8 unsafe.Pointer) uintptr {
	return uintptr(dtDateTimeFromDateAndTime(a0, a1, a2, a3, a4, a5, a6, a7, a8))
}

//export fython_tramp_dt_time_from_time
func fython_tramp_dt_time_from_time(a0, a1, a2, a3 int32, a4, a5 unsafe.Pointer) uintptr {
	return uintptr(dtTimeFromTime(a0, a1, a2, a3, a4, a5))
}

//export fython_tramp_dt_delta_from_delta
func fython_tramp_dt_delta_from_delta(a0, a1, a2, a3 int32, a4 unsafe.Pointer) uintptr {
	return uintptr(dtDeltaFromDelta(a0, a1, a2, a3, a4))
}

//export fython_tramp_dt_timezone_from_timezone
func fython_tramp_dt_timezone_from_timezone(a0, a1 unsafe.Pointer) uintptr {
	return uintptr(dtTimeZoneFromTimeZone(a0, a1))
}

//export fython_tramp_dt_datetime_from_timestamp
func fython_tramp_dt_datetime_from_timestamp(a0, a1, a2 unsafe.Pointer) uintptr {
	return uintptr(dtDateTimeFromTimestamp(a0, a1, a2))
}

//export fython_tramp_dt_date_from_timestamp
func fython_tramp_dt_date_from_timestamp(a0, a1 unsafe.Pointer) uintptr {
	return uintptr(dtDateFromTimestamp(a0, a1))
}

//export fython_tramp_dt_datetime_from_date_and_time_fold
func fython_tramp_dt_datetime_from_date_and_time_fold(a0, a1, a2, a3, a4, a5, a6 int32, a7 unsafe.Pointer, a8 int32, a9 unsafe.Pointer) uintptr {
	return uintptr(dtDateTimeFromDateAndTimeAndFold(a0, a1, a2, a3, a4, a5, a6, a7, a8, a9))
}

//export fython_tramp_dt_time_from_time_fold
func fython_tramp_dt_time_from_time_fold(a0, a1, a2, a3 int32, a4 unsafe.Pointer, a5 int32, a6 unsafe.Pointer) uintptr {
	return uintptr(dtTimeFromTimeAndFold(a0, a1, a2, a3, a4, a5, a6))
}
