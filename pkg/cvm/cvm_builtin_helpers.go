//go:build cvm && cgo

package cvm

/*
#include "cvm_cgo_helpers.h"

static inline CvmValue cvm_helper_builtins_val(CvmVM *vm) {
    return cvm_from_obj(vm->builtins);
}
static inline CvmValue cvm_helper_dict_as_val(CvmDict *d) {
    return cvm_from_obj(d);
}
static inline void cvm_helper_dict_set_cstr(CvmVM *vm, CvmDict *d, const char *key, uint32_t klen, CvmValue val) {
    CvmValue kv = cvm_string_new(vm, key, klen);
    cvm_dict_set(vm, d, kv, val);
    cvm_decref(vm, kv);
}
static inline CvmValue cvm_helper_dict_get_cstr(CvmVM *vm, CvmDict *d, const char *key, uint32_t klen, int *found) {
    if (d == NULL) { *found = 0; return CVM_UNBOUND; }
    CvmValue kv = cvm_string_new(vm, key, klen);
    CvmValue out = CVM_UNBOUND;
    *found = cvm_dict_get(d, kv, &out) ? 1 : 0;
    if (*found) cvm_incref(out);
    cvm_decref(vm, kv);
    return out;
}
static inline CvmValue cvm_helper_code_as_val(CvmCodeObject *co) { return cvm_from_obj(co); }
*/
import "C"

import (
	"unsafe"

	"github.com/servusdei2018/fython/pkg/compiler"
)

const cvmAsyncBuiltinHelpersSrc = `
_anext_default = object()

def aiter(obj):
    return obj.__aiter__()

async def anext(iterator, default=_anext_default):
    try:
        return await iterator.__anext__()
    except StopAsyncIteration:
        if default is _anext_default:
            raise
        return default
`

func (v *VM) installAsyncBuiltinHelpers() {
	if v.cvm == nil {
		return
	}
	dict := C.cvm_dict_new(v.cvm, 16)
	if dict == nil {
		return
	}
	globalsVal := C.cvm_helper_dict_as_val(dict)
	defer C.cvm_decref(v.cvm, globalsVal)
	// Temporarily set __builtins__ and __name__ in the helper globals.
	kName := C.CString("__name__")
	nameVal := v.newCvmString("_fython_async_builtins")
	C.cvm_helper_dict_set_cstr(v.cvm, dict, kName, 8, nameVal)
	C.cvm_decref(v.cvm, nameVal)
	C.free(unsafe.Pointer(kName))
	kBuiltins := C.CString("__builtins__")
	C.cvm_helper_dict_set_cstr(v.cvm, dict, kBuiltins, 12, C.cvm_helper_builtins_val(v.cvm))
	C.free(unsafe.Pointer(kBuiltins))

	co, err := compiler.CompileString(cvmAsyncBuiltinHelpersSrc)
	if err != nil {
		return
	}
	cCode, err := v.lowerCodeObject(co)
	if err != nil {
		return
	}
	res := C.cvm_exec_with_globals(v.cvm, cCode, dict, nil)
	if res != C.cvm_val_unbound() {
		C.cvm_decref(v.cvm, res)
	}
	if C.cvm_vm_has_exc(v.cvm) != 0 {
		C.cvm_clear_exception(v.cvm)
		C.cvm_decref(v.cvm, C.cvm_helper_code_as_val(cCode))
		return
	}
	C.cvm_decref(v.cvm, C.cvm_helper_code_as_val(cCode))
	for _, name := range []string{"aiter", "anext"} {
		var found C.int
		cn := C.CString(name)
		fn := C.cvm_helper_dict_get_cstr(v.cvm, dict, cn, C.uint32_t(len(name)), &found)
		C.free(unsafe.Pointer(cn))
		if found != 0 && fn != C.cvm_val_unbound() {
			cn2 := C.CString(name)
			C.cvm_set_builtin_c(v.cvm, cn2, C.uint32_t(len(name)), fn)
			C.free(unsafe.Pointer(cn2))
			C.cvm_decref(v.cvm, fn)
		}
	}
}
