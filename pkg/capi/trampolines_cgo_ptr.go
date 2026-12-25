//go:build cgo

package capi

/*
#include <stdint.h>

extern void *fython_tramp_long_from_long(int64_t v);
extern void *fython_tramp_long_from_ulonglong(uint64_t v);
extern int64_t fython_tramp_long_as_long(void *o);
extern void *fython_tramp_float_from_double(double v);
extern void *fython_tramp_unicode_from_str_size(void *p, int64_t size);
extern uintptr_t fython_tramp_unicode_as_utf8_size(void *o, void *sizePtr);
extern void *fython_tramp_bytes_from_str_size(void *p, int64_t size);
extern uintptr_t fython_tramp_bytes_as_string(void *o);
extern int64_t fython_tramp_bytes_size(void *o);
extern void *fython_tramp_tuple_new(int64_t size);
extern int64_t fython_tramp_tuple_size(void *o);
extern void *fython_tramp_list_new(int64_t size);
extern int32_t fython_tramp_list_append(void *o, void *item);
extern void *fython_tramp_dict_new(void);
extern int32_t fython_tramp_dict_setitem(void *o, void *key, void *valPtr);
extern int32_t fython_tramp_dict_next(void *o, void *pos, void *keyPtr, void *valPtr);
extern uintptr_t fython_tramp_eval_save_thread(void);
extern void fython_tramp_eval_restore_thread(uintptr_t state);
extern void fython_tramp_dealloc(void *o);
extern void *fython_tramp_get_constant_borrowed(uint32_t constantID);
extern void fython_tramp_incref(void *o);
extern void fython_tramp_decref(void *o);
extern void *fython_tramp_py_type(void *o);
extern void *fython_tramp_object_getattr(void *o, void *attrName);
extern int32_t fython_tramp_object_setattr(void *o, void *attrName, void *valPtr);
extern uint64_t fython_tramp_type_get_flags(void *typePtr);
extern void *fython_tramp_type_get_slot(void *typePtr, int32_t slot);
extern int32_t fython_tramp_unicode_eq_utf8_size(void *unicode, void *strPtr, int64_t size);
extern int32_t fython_tramp_object_isinstance(void *instPtr, void *clsPtr);
extern int32_t fython_tramp_set_add(void *setPtr, void *keyPtr);
extern int32_t fython_tramp_dict_getitem_ref(void *dPtr, void *kPtr, void *resultPtr);
extern void *fython_tramp_unicode_new(int64_t size, uint32_t maxchar);
extern void *fython_tramp_object_get_typedata(void *objPtr, void *clsPtr);
extern void *fython_tramp_set_new(void *iterPtr);
extern int32_t fython_tramp_object_generic_setattr(void *oPtr, void *namePtr, void *valPtr);
extern int32_t fython_tramp_object_hasattr(void *oPtr, void *namePtr);
extern int32_t fython_tramp_bytes_resize(void *pvPtr, int64_t newSize);
extern int32_t fython_tramp_dict_setitem_knownhash_lh(void *mp, void *key, void *item, int64_t hash);
extern int32_t fython_tramp_object_richcompare_bool(void *aPtr, void *bPtr, int32_t op);
extern void *fython_tramp_dict_getitem(void *dPtr, void *kPtr);
extern void *fython_tramp_unicode_from_kind_and_data(int32_t kind, void *buf, int64_t size);
extern int64_t fython_tramp_unicode_get_length(void *o);
extern int32_t fython_tramp_dict_setdefault_ref(void *mp, void *key, void *defVal, void *result);
extern void *fython_tramp_dict_getitem_knownhash(void *mp, void *key, int64_t hash);
*/
import "C"

import "unsafe"

// hasDirectCgoTrampolines reports whether direct //export C-ABI trampolines
// are compiled into this binary.
const hasDirectCgoTrampolines = true

// overrideHotDispatchSlots replaces the highest-frequency abi3 dispatch slots
// with direct //export C-ABI trampolines, bypassing purego.callbackWrap and
// reflect.Value.Call on every C-to-Go transition.
func overrideHotDispatchSlots(table []uintptr) {
	set := func(slot int, fn unsafe.Pointer) {
		if slot >= 0 && slot < len(table) {
			table[slot] = uintptr(fn)
		}
	}
	set(0, C.fython_tramp_long_from_long)
	set(2, C.fython_tramp_long_from_ulonglong)
	set(4, C.fython_tramp_long_as_long)
	set(8, C.fython_tramp_float_from_double)
	set(12, C.fython_tramp_unicode_from_str_size)
	set(14, C.fython_tramp_unicode_as_utf8_size)
	set(15, C.fython_tramp_bytes_from_str_size)
	set(16, C.fython_tramp_bytes_as_string)
	set(17, C.fython_tramp_bytes_size)
	set(18, C.fython_tramp_tuple_new)
	set(22, C.fython_tramp_tuple_size)
	set(23, C.fython_tramp_list_new)
	set(24, C.fython_tramp_list_append)
	set(28, C.fython_tramp_dict_new)
	set(31, C.fython_tramp_dict_setitem)
	set(33, C.fython_tramp_dict_next)
	set(60, C.fython_tramp_eval_save_thread)
	set(61, C.fython_tramp_eval_restore_thread)
	set(62, C.fython_tramp_dealloc)
	set(89, C.fython_tramp_get_constant_borrowed)
	set(91, C.fython_tramp_incref)
	set(92, C.fython_tramp_decref)
	set(98, C.fython_tramp_py_type)
	set(105, C.fython_tramp_object_getattr)
	set(106, C.fython_tramp_object_setattr)
	set(110, C.fython_tramp_type_get_flags)
	set(114, C.fython_tramp_type_get_slot)
	set(117, C.fython_tramp_unicode_eq_utf8_size)
	set(136, C.fython_tramp_object_isinstance)
	set(145, C.fython_tramp_set_add)
	set(156, C.fython_tramp_dict_getitem_ref)
	set(160, C.fython_tramp_unicode_new)
	set(166, C.fython_tramp_object_get_typedata)
	set(181, C.fython_tramp_set_new)
	set(197, C.fython_tramp_object_generic_setattr)
	set(206, C.fython_tramp_object_hasattr)
	set(210, C.fython_tramp_bytes_resize)
	set(212, C.fython_tramp_dict_setitem_knownhash_lh)
	set(215, C.fython_tramp_object_richcompare_bool)
	set(218, C.fython_tramp_dict_getitem)
	set(227, C.fython_tramp_unicode_from_kind_and_data)
	set(229, C.fython_tramp_unicode_get_length)
	set(235, C.fython_tramp_dict_setdefault_ref)
	set(236, C.fython_tramp_dict_getitem_knownhash)
}
