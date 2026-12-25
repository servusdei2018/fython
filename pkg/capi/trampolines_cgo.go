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
