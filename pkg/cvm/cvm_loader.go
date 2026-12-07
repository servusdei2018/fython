//go:build cvm && cgo

package cvm

/*
#include <stdlib.h>
#include "cvm_vm.h"

static void cvm_tuple_set_item(CvmTuple *t, uint16_t idx, CvmValue v) {
    cvm_incref(v);
    t->items[idx] = v;
}

static CvmValue cvm_bytes_new_from_ptr(CvmVM *vm, const void *ptr, uint32_t len) {
    return cvm_from_obj(cvm_bytes_new(vm, (const uint8_t *)ptr, len));
}
*/
import "C"

import (
	"fmt"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

// Compile-time opcode synchronization checks against pkg/vm (FycVersion = 14).
var (
	_ [C.CVM_OP_LOAD_CONST - vm.OP_LOAD_CONST]byte
	_ [vm.OP_LOAD_CONST - C.CVM_OP_LOAD_CONST]byte
	_ [C.CVM_OP_LOAD_FAST - vm.OP_LOAD_FAST]byte
	_ [vm.OP_LOAD_FAST - C.CVM_OP_LOAD_FAST]byte
	_ [C.CVM_OP_STORE_FAST - vm.OP_STORE_FAST]byte
	_ [vm.OP_STORE_FAST - C.CVM_OP_STORE_FAST]byte
	_ [C.CVM_OP_BINARY_ADD - vm.OP_BINARY_ADD]byte
	_ [vm.OP_BINARY_ADD - C.CVM_OP_BINARY_ADD]byte
	_ [C.CVM_OP_BINARY_SUB - vm.OP_BINARY_SUB]byte
	_ [vm.OP_BINARY_SUB - C.CVM_OP_BINARY_SUB]byte
	_ [C.CVM_OP_BINARY_MUL - vm.OP_BINARY_MUL]byte
	_ [vm.OP_BINARY_MUL - C.CVM_OP_BINARY_MUL]byte
	_ [C.CVM_OP_COMPARE_LT - vm.OP_COMPARE_LT]byte
	_ [vm.OP_COMPARE_LT - C.CVM_OP_COMPARE_LT]byte
	_ [C.CVM_OP_JUMP_IF_FALSE - vm.OP_JUMP_IF_FALSE]byte
	_ [vm.OP_JUMP_IF_FALSE - C.CVM_OP_JUMP_IF_FALSE]byte
	_ [C.CVM_OP_JUMP - vm.OP_JUMP]byte
	_ [vm.OP_JUMP - C.CVM_OP_JUMP]byte
	_ [C.CVM_OP_CALL - vm.OP_CALL]byte
	_ [vm.OP_CALL - C.CVM_OP_CALL]byte
	_ [C.CVM_OP_RETURN - vm.OP_RETURN]byte
	_ [vm.OP_RETURN - C.CVM_OP_RETURN]byte
	_ [C.CVM_OP_BINARY_SUBSCR - vm.OP_BINARY_SUBSCR]byte
	_ [vm.OP_BINARY_SUBSCR - C.CVM_OP_BINARY_SUBSCR]byte
	_ [C.CVM_OP_STORE_SUBSCR - vm.OP_STORE_SUBSCR]byte
	_ [vm.OP_STORE_SUBSCR - C.CVM_OP_STORE_SUBSCR]byte
	_ [C.CVM_OP_POP_TOP - vm.OP_POP_TOP]byte
	_ [vm.OP_POP_TOP - C.CVM_OP_POP_TOP]byte
	_ [C.CVM_OP_DUP_TOP - vm.OP_DUP_TOP]byte
	_ [vm.OP_DUP_TOP - C.CVM_OP_DUP_TOP]byte
	_ [C.CVM_OP_LOAD_GLOBAL - vm.OP_LOAD_GLOBAL]byte
	_ [vm.OP_LOAD_GLOBAL - C.CVM_OP_LOAD_GLOBAL]byte
	_ [C.CVM_OP_STORE_GLOBAL - vm.OP_STORE_GLOBAL]byte
	_ [vm.OP_STORE_GLOBAL - C.CVM_OP_STORE_GLOBAL]byte
	_ [C.CVM_OP_MAKE_FUNCTION - vm.OP_MAKE_FUNCTION]byte
	_ [vm.OP_MAKE_FUNCTION - C.CVM_OP_MAKE_FUNCTION]byte
	_ [C.CVM_OP_BUILD_LIST - vm.OP_BUILD_LIST]byte
	_ [vm.OP_BUILD_LIST - C.CVM_OP_BUILD_LIST]byte
	_ [C.CVM_OP_BUILD_MAP - vm.OP_BUILD_MAP]byte
	_ [vm.OP_BUILD_MAP - C.CVM_OP_BUILD_MAP]byte
	_ [C.CVM_OP_BUILD_TUPLE - vm.OP_BUILD_TUPLE]byte
	_ [vm.OP_BUILD_TUPLE - C.CVM_OP_BUILD_TUPLE]byte
	_ [C.CVM_OP_COMPARE_OP - vm.OP_COMPARE_OP]byte
	_ [vm.OP_COMPARE_OP - C.CVM_OP_COMPARE_OP]byte
	_ [C.CVM_OP_UNARY_NEGATIVE - vm.OP_UNARY_NEGATIVE]byte
	_ [vm.OP_UNARY_NEGATIVE - C.CVM_OP_UNARY_NEGATIVE]byte
	_ [C.CVM_OP_UNARY_NOT - vm.OP_UNARY_NOT]byte
	_ [vm.OP_UNARY_NOT - C.CVM_OP_UNARY_NOT]byte
	_ [C.CVM_OP_JUMP_IF_TRUE - vm.OP_JUMP_IF_TRUE]byte
	_ [vm.OP_JUMP_IF_TRUE - C.CVM_OP_JUMP_IF_TRUE]byte
	_ [C.CVM_OP_NOP - vm.OP_NOP]byte
	_ [vm.OP_NOP - C.CVM_OP_NOP]byte
	_ [C.CVM_OP_BINARY_LSHIFT - vm.OP_BINARY_LSHIFT]byte
	_ [vm.OP_BINARY_LSHIFT - C.CVM_OP_BINARY_LSHIFT]byte
	_ [C.CVM_OP_LOAD_NAME - vm.OP_LOAD_NAME]byte
	_ [vm.OP_LOAD_NAME - C.CVM_OP_LOAD_NAME]byte
	_ [C.CVM_OP_STORE_NAME - vm.OP_STORE_NAME]byte
	_ [vm.OP_STORE_NAME - C.CVM_OP_STORE_NAME]byte
	_ [C.CVM_OP_CALL_PY_EXACT_ARGS - vm.OP_CALL_PY_EXACT_ARGS]byte
	_ [vm.OP_CALL_PY_EXACT_ARGS - C.CVM_OP_CALL_PY_EXACT_ARGS]byte
	_ [C.CVM_OP_COMPARE_JUMP_IF_FALSE - vm.OP_COMPARE_JUMP_IF_FALSE]byte
	_ [vm.OP_COMPARE_JUMP_IF_FALSE - C.CVM_OP_COMPARE_JUMP_IF_FALSE]byte
	_ [C.CVM_OP_RETURN_CONST - vm.OP_RETURN_CONST]byte
	_ [vm.OP_RETURN_CONST - C.CVM_OP_RETURN_CONST]byte
	_ [C.CVM_OP_RETURN_FAST - vm.OP_RETURN_FAST]byte
	_ [vm.OP_RETURN_FAST - C.CVM_OP_RETURN_FAST]byte
	_ [C.CVM_OP_LOAD_FAST_CONST - vm.OP_LOAD_FAST_CONST]byte
	_ [vm.OP_LOAD_FAST_CONST - C.CVM_OP_LOAD_FAST_CONST]byte
	_ [C.CVM_OP_LOAD_FAST_2 - vm.OP_LOAD_FAST_2]byte
	_ [vm.OP_LOAD_FAST_2 - C.CVM_OP_LOAD_FAST_2]byte
	_ [C.CVM_OP_STORE_LOAD_FAST - vm.OP_STORE_LOAD_FAST]byte
	_ [vm.OP_STORE_LOAD_FAST - C.CVM_OP_STORE_LOAD_FAST]byte
	_ [C.CVM_OP_POP_LOAD_FAST - vm.OP_POP_LOAD_FAST]byte
	_ [vm.OP_POP_LOAD_FAST - C.CVM_OP_POP_LOAD_FAST]byte
	_ [C.CVM_OP_BUILD_CONST_KEY_MAP - vm.OP_BUILD_CONST_KEY_MAP]byte
	_ [vm.OP_BUILD_CONST_KEY_MAP - C.CVM_OP_BUILD_CONST_KEY_MAP]byte
	_ [C.CVM_OP_BUILD_CLASS - vm.OP_BUILD_CLASS]byte
	_ [vm.OP_BUILD_CLASS - C.CVM_OP_BUILD_CLASS]byte
	_ [C.CVM_OP_LOAD_ATTR - vm.OP_LOAD_ATTR]byte
	_ [vm.OP_LOAD_ATTR - C.CVM_OP_LOAD_ATTR]byte
	_ [C.CVM_OP_LOAD_FAST_ATTR - vm.OP_LOAD_FAST_ATTR]byte
	_ [vm.OP_LOAD_FAST_ATTR - C.CVM_OP_LOAD_FAST_ATTR]byte
	_ [C.CVM_OP_STORE_ATTR - vm.OP_STORE_ATTR]byte
	_ [vm.OP_STORE_ATTR - C.CVM_OP_STORE_ATTR]byte
	_ [C.CVM_OP_STORE_FAST_ATTR - vm.OP_STORE_FAST_ATTR]byte
	_ [vm.OP_STORE_FAST_ATTR - C.CVM_OP_STORE_FAST_ATTR]byte
	_ [C.CVM_OP_STORE_FAST_VIEW - vm.OP_STORE_FAST_VIEW]byte
	_ [vm.OP_STORE_FAST_VIEW - C.CVM_OP_STORE_FAST_VIEW]byte
	_ [C.CVM_OP_DELETE_ATTR - vm.OP_DELETE_ATTR]byte
	_ [vm.OP_DELETE_ATTR - C.CVM_OP_DELETE_ATTR]byte
	_ [C.CVM_OP_LOAD_METHOD - vm.OP_LOAD_METHOD]byte
	_ [vm.OP_LOAD_METHOD - C.CVM_OP_LOAD_METHOD]byte
	_ [C.CVM_OP_CALL_METHOD - vm.OP_CALL_METHOD]byte
	_ [vm.OP_CALL_METHOD - C.CVM_OP_CALL_METHOD]byte
	_ [C.CVM_OP_CALL_METHOD_PIC - vm.OP_CALL_METHOD_PIC]byte
	_ [vm.OP_CALL_METHOD_PIC - C.CVM_OP_CALL_METHOD_PIC]byte
	_ [C.CVM_OP_CALL_METHOD_KW - vm.OP_CALL_METHOD_KW]byte
	_ [vm.OP_CALL_METHOD_KW - C.CVM_OP_CALL_METHOD_KW]byte
	_ [C.CVM_OP_CALL_METHOD_EX - vm.OP_CALL_METHOD_EX]byte
	_ [vm.OP_CALL_METHOD_EX - C.CVM_OP_CALL_METHOD_EX]byte
	_ [C.CVM_OP_CALL_HASATTR - vm.OP_CALL_HASATTR]byte
	_ [vm.OP_CALL_HASATTR - C.CVM_OP_CALL_HASATTR]byte
	_ [C.CVM_OP_CALL_GETATTR - vm.OP_CALL_GETATTR]byte
	_ [vm.OP_CALL_GETATTR - C.CVM_OP_CALL_GETATTR]byte
	_ [C.CVM_OP_LOAD_LOCALS - vm.OP_LOAD_LOCALS]byte
	_ [vm.OP_LOAD_LOCALS - C.CVM_OP_LOAD_LOCALS]byte
	_ [C.CVM_OP_CALL_KW - vm.OP_CALL_KW]byte
	_ [vm.OP_CALL_KW - C.CVM_OP_CALL_KW]byte
	_ [C.CVM_OP_GET_ITER - vm.OP_GET_ITER]byte
	_ [vm.OP_GET_ITER - C.CVM_OP_GET_ITER]byte
	_ [C.CVM_OP_FOR_ITER - vm.OP_FOR_ITER]byte
	_ [vm.OP_FOR_ITER - C.CVM_OP_FOR_ITER]byte
	_ [C.CVM_OP_LIST_APPEND - vm.OP_LIST_APPEND]byte
	_ [vm.OP_LIST_APPEND - C.CVM_OP_LIST_APPEND]byte
	_ [C.CVM_OP_MAP_ADD - vm.OP_MAP_ADD]byte
	_ [vm.OP_MAP_ADD - C.CVM_OP_MAP_ADD]byte
	_ [C.CVM_OP_BUILD_SLICE - vm.OP_BUILD_SLICE]byte
	_ [vm.OP_BUILD_SLICE - C.CVM_OP_BUILD_SLICE]byte
	_ [C.CVM_OP_UNPACK_SEQUENCE - vm.OP_UNPACK_SEQUENCE]byte
	_ [vm.OP_UNPACK_SEQUENCE - C.CVM_OP_UNPACK_SEQUENCE]byte
	_ [C.CVM_OP_BINARY_TRUE_DIV - vm.OP_BINARY_TRUE_DIV]byte
	_ [vm.OP_BINARY_TRUE_DIV - C.CVM_OP_BINARY_TRUE_DIV]byte
	_ [C.CVM_OP_BINARY_FLOOR_DIV - vm.OP_BINARY_FLOOR_DIV]byte
	_ [vm.OP_BINARY_FLOOR_DIV - C.CVM_OP_BINARY_FLOOR_DIV]byte
	_ [C.CVM_OP_BINARY_MOD - vm.OP_BINARY_MOD]byte
	_ [vm.OP_BINARY_MOD - C.CVM_OP_BINARY_MOD]byte
	_ [C.CVM_OP_BINARY_POW - vm.OP_BINARY_POW]byte
	_ [vm.OP_BINARY_POW - C.CVM_OP_BINARY_POW]byte
	_ [C.CVM_OP_JUMP_IF_FALSE_OR_POP - vm.OP_JUMP_IF_FALSE_OR_POP]byte
	_ [vm.OP_JUMP_IF_FALSE_OR_POP - C.CVM_OP_JUMP_IF_FALSE_OR_POP]byte
	_ [C.CVM_OP_JUMP_IF_TRUE_OR_POP - vm.OP_JUMP_IF_TRUE_OR_POP]byte
	_ [vm.OP_JUMP_IF_TRUE_OR_POP - C.CVM_OP_JUMP_IF_TRUE_OR_POP]byte
	_ [C.CVM_OP_IMPORT_NAME - vm.OP_IMPORT_NAME]byte
	_ [vm.OP_IMPORT_NAME - C.CVM_OP_IMPORT_NAME]byte
	_ [C.CVM_OP_IMPORT_FROM - vm.OP_IMPORT_FROM]byte
	_ [vm.OP_IMPORT_FROM - C.CVM_OP_IMPORT_FROM]byte
	_ [C.CVM_OP_IMPORT_STAR - vm.OP_IMPORT_STAR]byte
	_ [vm.OP_IMPORT_STAR - C.CVM_OP_IMPORT_STAR]byte
	_ [C.CVM_OP_FORMAT_VALUE - vm.OP_FORMAT_VALUE]byte
	_ [vm.OP_FORMAT_VALUE - C.CVM_OP_FORMAT_VALUE]byte
	_ [C.CVM_OP_BUILD_STRING - vm.OP_BUILD_STRING]byte
	_ [vm.OP_BUILD_STRING - C.CVM_OP_BUILD_STRING]byte
	_ [C.CVM_OP_UNPACK_EX - vm.OP_UNPACK_EX]byte
	_ [vm.OP_UNPACK_EX - C.CVM_OP_UNPACK_EX]byte
	_ [C.CVM_OP_BINARY_AND - vm.OP_BINARY_AND]byte
	_ [vm.OP_BINARY_AND - C.CVM_OP_BINARY_AND]byte
	_ [C.CVM_OP_BINARY_OR - vm.OP_BINARY_OR]byte
	_ [vm.OP_BINARY_OR - C.CVM_OP_BINARY_OR]byte
	_ [C.CVM_OP_BINARY_XOR - vm.OP_BINARY_XOR]byte
	_ [vm.OP_BINARY_XOR - C.CVM_OP_BINARY_XOR]byte
	_ [C.CVM_OP_BINARY_RSHIFT - vm.OP_BINARY_RSHIFT]byte
	_ [vm.OP_BINARY_RSHIFT - C.CVM_OP_BINARY_RSHIFT]byte
	_ [C.CVM_OP_UNARY_INVERT - vm.OP_UNARY_INVERT]byte
	_ [vm.OP_UNARY_INVERT - C.CVM_OP_UNARY_INVERT]byte
	_ [C.CVM_OP_BUILD_SET - vm.OP_BUILD_SET]byte
	_ [vm.OP_BUILD_SET - C.CVM_OP_BUILD_SET]byte
	_ [C.CVM_OP_SET_ADD - vm.OP_SET_ADD]byte
	_ [vm.OP_SET_ADD - C.CVM_OP_SET_ADD]byte
	_ [C.CVM_OP_BUILD_MAP_UNPACK - vm.OP_BUILD_MAP_UNPACK]byte
	_ [vm.OP_BUILD_MAP_UNPACK - C.CVM_OP_BUILD_MAP_UNPACK]byte
	_ [C.CVM_OP_LIST_EXTEND - vm.OP_LIST_EXTEND]byte
	_ [vm.OP_LIST_EXTEND - C.CVM_OP_LIST_EXTEND]byte
	_ [C.CVM_OP_DELETE_SUBSCR - vm.OP_DELETE_SUBSCR]byte
	_ [vm.OP_DELETE_SUBSCR - C.CVM_OP_DELETE_SUBSCR]byte
	_ [C.CVM_OP_LIST_TO_TUPLE - vm.OP_LIST_TO_TUPLE]byte
	_ [vm.OP_LIST_TO_TUPLE - C.CVM_OP_LIST_TO_TUPLE]byte
	_ [C.CVM_OP_LIST_TO_SET - vm.OP_LIST_TO_SET]byte
	_ [vm.OP_LIST_TO_SET - C.CVM_OP_LIST_TO_SET]byte
	_ [C.CVM_OP_BUILD_TEMPLATE - vm.OP_BUILD_TEMPLATE]byte
	_ [vm.OP_BUILD_TEMPLATE - C.CVM_OP_BUILD_TEMPLATE]byte
	_ [C.CVM_OP_UNARY_POSITIVE - vm.OP_UNARY_POSITIVE]byte
	_ [vm.OP_UNARY_POSITIVE - C.CVM_OP_UNARY_POSITIVE]byte
	_ [C.CVM_OP_BINARY_SLICE - vm.OP_BINARY_SLICE]byte
	_ [vm.OP_BINARY_SLICE - C.CVM_OP_BINARY_SLICE]byte
	_ [C.CVM_OP_SETUP_RANGE - vm.OP_SETUP_RANGE]byte
	_ [vm.OP_SETUP_RANGE - C.CVM_OP_SETUP_RANGE]byte
	_ [C.CVM_OP_FOR_ITER_RANGE - vm.OP_FOR_ITER_RANGE]byte
	_ [vm.OP_FOR_ITER_RANGE - C.CVM_OP_FOR_ITER_RANGE]byte
	_ [C.CVM_OP_CALL_LEN - vm.OP_CALL_LEN]byte
	_ [vm.OP_CALL_LEN - C.CVM_OP_CALL_LEN]byte
	_ [C.CVM_OP_CALL_ISINSTANCE - vm.OP_CALL_ISINSTANCE]byte
	_ [vm.OP_CALL_ISINSTANCE - C.CVM_OP_CALL_ISINSTANCE]byte
	_ [C.CVM_OP_COMPARE_JUMP_IF_TRUE - vm.OP_COMPARE_JUMP_IF_TRUE]byte
	_ [vm.OP_COMPARE_JUMP_IF_TRUE - C.CVM_OP_COMPARE_JUMP_IF_TRUE]byte
	_ [C.CVM_OP_CMP_CONST_JUMP_IF_FALSE - vm.OP_CMP_CONST_JUMP_IF_FALSE]byte
	_ [vm.OP_CMP_CONST_JUMP_IF_FALSE - C.CVM_OP_CMP_CONST_JUMP_IF_FALSE]byte
	_ [C.CVM_OP_CMP_CONST_JUMP_IF_TRUE - vm.OP_CMP_CONST_JUMP_IF_TRUE]byte
	_ [vm.OP_CMP_CONST_JUMP_IF_TRUE - C.CVM_OP_CMP_CONST_JUMP_IF_TRUE]byte
	_ [C.CVM_OP_LOAD_GLOBAL_FAST - vm.OP_LOAD_GLOBAL_FAST]byte
	_ [vm.OP_LOAD_GLOBAL_FAST - C.CVM_OP_LOAD_GLOBAL_FAST]byte
	_ [C.CVM_OP_SUBSCR_FAST_FAST - vm.OP_SUBSCR_FAST_FAST]byte
	_ [vm.OP_SUBSCR_FAST_FAST - C.CVM_OP_SUBSCR_FAST_FAST]byte
	_ [C.CVM_OP_SUBSCR_FAST_CONST - vm.OP_SUBSCR_FAST_CONST]byte
	_ [vm.OP_SUBSCR_FAST_CONST - C.CVM_OP_SUBSCR_FAST_CONST]byte
	_ [C.CVM_OP_UNPACK_2_FAST - vm.OP_UNPACK_2_FAST]byte
	_ [vm.OP_UNPACK_2_FAST - C.CVM_OP_UNPACK_2_FAST]byte
	_ [C.CVM_OP_UNPACK_3_FAST - vm.OP_UNPACK_3_FAST]byte
	_ [vm.OP_UNPACK_3_FAST - C.CVM_OP_UNPACK_3_FAST]byte
	_ [C.CVM_OP_COMPARE_FAST_FAST - vm.OP_COMPARE_FAST_FAST]byte
	_ [vm.OP_COMPARE_FAST_FAST - C.CVM_OP_COMPARE_FAST_FAST]byte
	_ [C.CVM_OP_LOAD_DEREF - vm.OP_LOAD_DEREF]byte
	_ [vm.OP_LOAD_DEREF - C.CVM_OP_LOAD_DEREF]byte
	_ [C.CVM_OP_STORE_DEREF - vm.OP_STORE_DEREF]byte
	_ [vm.OP_STORE_DEREF - C.CVM_OP_STORE_DEREF]byte
	_ [C.CVM_OP_LOAD_CLOSURE - vm.OP_LOAD_CLOSURE]byte
	_ [vm.OP_LOAD_CLOSURE - C.CVM_OP_LOAD_CLOSURE]byte
	_ [C.CVM_OP_LOAD_FROM_DICT_OR_GLOBALS - vm.OP_LOAD_FROM_DICT_OR_GLOBALS]byte
	_ [vm.OP_LOAD_FROM_DICT_OR_GLOBALS - C.CVM_OP_LOAD_FROM_DICT_OR_GLOBALS]byte
	_ [C.CVM_OP_LOAD_FROM_DICT_OR_DEREF - vm.OP_LOAD_FROM_DICT_OR_DEREF]byte
	_ [vm.OP_LOAD_FROM_DICT_OR_DEREF - C.CVM_OP_LOAD_FROM_DICT_OR_DEREF]byte
	_ [C.CVM_OP_DELETE_FAST - vm.OP_DELETE_FAST]byte
	_ [vm.OP_DELETE_FAST - C.CVM_OP_DELETE_FAST]byte
	_ [C.CVM_OP_DELETE_GLOBAL - vm.OP_DELETE_GLOBAL]byte
	_ [vm.OP_DELETE_GLOBAL - C.CVM_OP_DELETE_GLOBAL]byte
	_ [C.CVM_OP_DELETE_NAME - vm.OP_DELETE_NAME]byte
	_ [vm.OP_DELETE_NAME - C.CVM_OP_DELETE_NAME]byte
	_ [C.CVM_OP_CHECK_EXC_MATCH - vm.OP_CHECK_EXC_MATCH]byte
	_ [vm.OP_CHECK_EXC_MATCH - C.CVM_OP_CHECK_EXC_MATCH]byte
	_ [C.CVM_OP_CLEANUP_EXC - vm.OP_CLEANUP_EXC]byte
	_ [vm.OP_CLEANUP_EXC - C.CVM_OP_CLEANUP_EXC]byte
	_ [C.CVM_OP_PUSH_EXC_INFO - vm.OP_PUSH_EXC_INFO]byte
	_ [vm.OP_PUSH_EXC_INFO - C.CVM_OP_PUSH_EXC_INFO]byte
	_ [C.CVM_OP_POP_EXCEPT - vm.OP_POP_EXCEPT]byte
	_ [vm.OP_POP_EXCEPT - C.CVM_OP_POP_EXCEPT]byte
	_ [C.CVM_OP_RAISE - vm.OP_RAISE]byte
	_ [vm.OP_RAISE - C.CVM_OP_RAISE]byte
	_ [C.CVM_OP_YIELD_VALUE - vm.OP_YIELD_VALUE]byte
	_ [vm.OP_YIELD_VALUE - C.CVM_OP_YIELD_VALUE]byte
	_ [C.CVM_OP_YIELD_FROM - vm.OP_YIELD_FROM]byte
	_ [vm.OP_YIELD_FROM - C.CVM_OP_YIELD_FROM]byte
	_ [C.CVM_OP_FOR_ITER_GEN - vm.OP_FOR_ITER_GEN]byte
	_ [vm.OP_FOR_ITER_GEN - C.CVM_OP_FOR_ITER_GEN]byte
	_ [C.CVM_OP_CALL_PY_DEFAULTS - vm.OP_CALL_PY_DEFAULTS]byte
	_ [vm.OP_CALL_PY_DEFAULTS - C.CVM_OP_CALL_PY_DEFAULTS]byte
	_ [C.CVM_OP_CALL_TYPE_INIT - vm.OP_CALL_TYPE_INIT]byte
	_ [vm.OP_CALL_TYPE_INIT - C.CVM_OP_CALL_TYPE_INIT]byte
	_ [C.CVM_OP_CALL_FUNCTION_EX - vm.OP_CALL_FUNCTION_EX]byte
	_ [vm.OP_CALL_FUNCTION_EX - C.CVM_OP_CALL_FUNCTION_EX]byte
	_ [C.CVM_OP_GET_AWAITABLE - vm.OP_GET_AWAITABLE]byte
	_ [vm.OP_GET_AWAITABLE - C.CVM_OP_GET_AWAITABLE]byte
	_ [C.CVM_OP_AWAIT - vm.OP_AWAIT]byte
	_ [vm.OP_AWAIT - C.CVM_OP_AWAIT]byte
	_ [C.CVM_OP_MATCH_SEQUENCE - vm.OP_MATCH_SEQUENCE]byte
	_ [vm.OP_MATCH_SEQUENCE - C.CVM_OP_MATCH_SEQUENCE]byte
	_ [C.CVM_OP_MATCH_MAPPING - vm.OP_MATCH_MAPPING]byte
	_ [vm.OP_MATCH_MAPPING - C.CVM_OP_MATCH_MAPPING]byte
	_ [C.CVM_OP_MATCH_KEYS - vm.OP_MATCH_KEYS]byte
	_ [vm.OP_MATCH_KEYS - C.CVM_OP_MATCH_KEYS]byte
	_ [C.CVM_OP_MATCH_CLASS - vm.OP_MATCH_CLASS]byte
	_ [vm.OP_MATCH_CLASS - C.CVM_OP_MATCH_CLASS]byte
	_ [C.CVM_OP_BINARY_MATMUL - vm.OP_BINARY_MATMUL]byte
	_ [vm.OP_BINARY_MATMUL - C.CVM_OP_BINARY_MATMUL]byte
	_ [C.CVM_OP_CHECK_EXC_MATCH_STAR - vm.OP_CHECK_EXC_MATCH_STAR]byte
	_ [vm.OP_CHECK_EXC_MATCH_STAR - C.CVM_OP_CHECK_EXC_MATCH_STAR]byte
	_ [C.CVM_OP_PRINT_EXPR - vm.OP_PRINT_EXPR]byte
	_ [vm.OP_PRINT_EXPR - C.CVM_OP_PRINT_EXPR]byte
	_ [C.CVM_OP_GET_AITER - vm.OP_GET_AITER]byte
	_ [vm.OP_GET_AITER - C.CVM_OP_GET_AITER]byte
	_ [C.CVM_OP_GET_ANEXT - vm.OP_GET_ANEXT]byte
	_ [vm.OP_GET_ANEXT - C.CVM_OP_GET_ANEXT]byte

	_ [C.CVM_CMP_LT - vm.CMP_LT]byte
	_ [vm.CMP_LT - C.CVM_CMP_LT]byte
	_ [C.CVM_CMP_LTE - vm.CMP_LTE]byte
	_ [vm.CMP_LTE - C.CVM_CMP_LTE]byte
	_ [C.CVM_CMP_EQ - vm.CMP_EQ]byte
	_ [vm.CMP_EQ - C.CVM_CMP_EQ]byte
	_ [C.CVM_CMP_NEQ - vm.CMP_NEQ]byte
	_ [vm.CMP_NEQ - C.CVM_CMP_NEQ]byte
	_ [C.CVM_CMP_GT - vm.CMP_GT]byte
	_ [vm.CMP_GT - C.CVM_CMP_GT]byte
	_ [C.CVM_CMP_GTE - vm.CMP_GTE]byte
	_ [vm.CMP_GTE - C.CVM_CMP_GTE]byte
)

func (v *VM) lowerCodeObject(co *vm.CodeObject) (*C.CvmCodeObject, error) {
	if co == nil {
		return nil, fmt.Errorf("nil CodeObject")
	}

	co.InitCellParamIndices()
	code := co.Active()
	var codePtr *C.uint32_t
	if len(code) > 0 {
		codePtr = (*C.uint32_t)(unsafe.Pointer(&code[0]))
	}

	flags := co.Flags
	if co.IsGenerator {
		flags |= vm.CO_GENERATOR
	}

	varArgsIdx := -1
	varKWIdx := -1
	posParamCount := 0
	if co.ParamShapeComputed {
		varArgsIdx = co.VarArgsIdx
		varKWIdx = co.VarKWIdx
		posParamCount = co.PosParamCount
	} else {
		for p, pn := range co.ParamNames {
			if !pn.IsAnyString() {
				continue
			}
			s := pn.AsString()
			if len(s) >= 2 && s[0] == '*' && s[1] == '*' {
				varKWIdx = p
			} else if len(s) >= 1 && s[0] == '*' {
				if s != "*" {
					varArgsIdx = p
				}
			} else {
				posParamCount++
			}
		}
		if len(co.ParamNames) == 0 && co.NumParams > 0 {
			posParamCount = co.NumParams
		}
		posParamCount -= co.KWOnlyArgCount
		if posParamCount < 0 {
			posParamCount = 0
		}
	}

	nameVal := v.newCvmString(co.Name)
	maxStack := co.MaxStackSize
	if maxStack < 16 {
		maxStack = 16
	}

	cCode := C.cvm_code_new(
		v.cvm,
		codePtr,
		C.uint32_t(len(code)),
		C.uint32_t(len(co.Consts)),
		C.uint32_t(len(co.VarNames)),
		C.uint32_t(len(co.ExceptionTable)),
		C.uint32_t(len(co.LineSpans)),
		C.uint16_t(co.NumLocals),
		C.uint16_t(co.NumParams),
		C.uint16_t(maxStack),
		C.uint16_t(co.FirstLineNo),
		C.uint32_t(flags),
		nameVal,
	)
	C.cvm_decref(v.cvm, nameVal)

	fileVal := v.newCvmString(co.FileName)
	qualVal := v.newCvmString(co.QualName)
	C.cvm_code_set_metadata(
		v.cvm,
		cCode,
		fileVal,
		qualVal,
		C.uint16_t(co.PosOnlyArgCount),
		C.uint16_t(co.KWOnlyArgCount),
		C.uint16_t(posParamCount),
		C.uint16_t(co.DirectCaptureBase),
		C.uint16_t(co.DirectCaptureCount),
		C.int16_t(varArgsIdx),
		C.int16_t(varKWIdx),
		C.uint32_t(len(co.ParamNames)),
		C.uint32_t(len(co.CellVars)),
		C.uint32_t(len(co.FreeVars)),
		C.uint32_t(len(co.CellParamIndices)),
	)
	C.cvm_decref(v.cvm, fileVal)
	C.cvm_decref(v.cvm, qualVal)

	for i, pn := range co.ParamNames {
		cv, err := v.lowerConstVal(pn)
		if err != nil {
			C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(cCode)))
			return nil, fmt.Errorf("paramname[%d]: %w", i, err)
		}
		C.cvm_code_set_param_name(v.cvm, cCode, C.uint32_t(i), cv)
		C.cvm_decref(v.cvm, cv)
	}

	for i, cvName := range co.CellVars {
		cv, err := v.lowerConstVal(cvName)
		if err != nil {
			C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(cCode)))
			return nil, fmt.Errorf("cellvar[%d]: %w", i, err)
		}
		C.cvm_code_set_cellvar(v.cvm, cCode, C.uint32_t(i), cv)
		C.cvm_decref(v.cvm, cv)
	}

	for i, fvName := range co.FreeVars {
		cv, err := v.lowerConstVal(fvName)
		if err != nil {
			C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(cCode)))
			return nil, fmt.Errorf("freevar[%d]: %w", i, err)
		}
		C.cvm_code_set_freevar(v.cvm, cCode, C.uint32_t(i), cv)
		C.cvm_decref(v.cvm, cv)
	}

	for i, idx := range co.CellParamIndices {
		C.cvm_code_set_cell_param_index(cCode, C.uint32_t(i), C.int32_t(idx))
	}

	for i, c := range co.Consts {
		cv, err := v.lowerConstVal(c)
		if err != nil {
			C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(cCode)))
			return nil, fmt.Errorf("const[%d]: %w", i, err)
		}
		C.cvm_code_set_const(v.cvm, cCode, C.uint32_t(i), cv)
		C.cvm_decref(v.cvm, cv)
	}

	for i, vn := range co.VarNames {
		cv, err := v.lowerConstVal(vn)
		if err != nil {
			C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(cCode)))
			return nil, fmt.Errorf("varname[%d]: %w", i, err)
		}
		C.cvm_code_set_varname(v.cvm, cCode, C.uint32_t(i), cv)
		C.cvm_decref(v.cvm, cv)
	}

	for i, ex := range co.ExceptionTable {
		pushLasti := C.uint8_t(0)
		if ex.PushLasti {
			pushLasti = 1
		}
		C.cvm_code_set_exc(
			cCode,
			C.uint32_t(i),
			C.int32_t(ex.StartIP),
			C.int32_t(ex.EndIP),
			C.int32_t(ex.TargetIP),
			C.int32_t(ex.TargetStackDepth),
			pushLasti,
		)
	}

	for i, ls := range co.LineSpans {
		C.cvm_code_set_line(
			cCode,
			C.uint32_t(i),
			C.uint32_t(ls.StartIP),
			C.uint32_t(ls.EndIP),
			C.uint32_t(ls.Line),
			C.uint32_t(ls.Col),
		)
	}

	return cCode, nil
}

func (v *VM) lowerConstVal(c val.Value) (C.CvmValue, error) {
	switch c.Kind() {
	case val.KindNone:
		return C.CvmValue(C.CVM_NONE), nil
	case val.KindBool:
		if c.AsBool() {
			return C.CvmValue(C.CVM_TRUE), nil
		}
		return C.CvmValue(C.CVM_FALSE), nil
	case val.KindInt64:
		return C.cvm_int_from_i64(v.cvm, C.int64_t(c.AsInt64())), nil
	case val.KindBigInt:
		bi := c.AsBigInt()
		if bi.Val.IsInt64() {
			return C.cvm_bigint_from_i64(v.cvm, C.int64_t(bi.Val.Int64())), nil
		}
		s := bi.Val.String()
		cs := C.CString(s)
		cv := C.cvm_bigint_from_str(v.cvm, cs, C.uint32_t(len(s)), 10)
		C.free(unsafe.Pointer(cs))
		if cv == C.CVM_UNBOUND {
			return 0, fmt.Errorf("failed to lower BigInt constant")
		}
		return cv, nil
	case val.KindFloat64:
		return C.cvm_float_new(v.cvm, C.double(c.AsFloat64())), nil
	case val.KindInlineStr, val.KindString:
		return v.newCvmString(c.AsString()), nil
	case val.KindBytes:
		bs := c.AsBytes().Data
		var ptr unsafe.Pointer
		if len(bs) > 0 {
			ptr = unsafe.Pointer(&bs[0])
		}
		return C.cvm_bytes_new_from_ptr(v.cvm, ptr, C.uint32_t(len(bs))), nil
	case val.KindSet:
		gs := c.AsSet()
		cs := C.cvm_set_new(v.cvm, C.uint32_t(gs.Len()+4), C.bool(c.IsFrozenSet()))
		var convErr error
		gs.ForEach(func(item val.Value) bool {
			cv, err := v.lowerConstVal(item)
			if err != nil {
				convErr = err
				return false
			}
			C.cvm_set_add(v.cvm, cs, cv)
			C.cvm_decref(v.cvm, cv)
			return true
		})
		if convErr != nil {
			C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(cs)))
			return 0, convErr
		}
		return C.cvm_from_obj(unsafe.Pointer(cs)), nil
	case val.KindNotImplemented:
		return C.CvmValue(C.CVM_NOT_IMPL), nil
	case val.KindEllipsis:
		return C.CvmValue(C.CVM_ELLIPSIS), nil
	case val.KindTuple:
		elems := c.AsTuple().Items
		t := C.cvm_tuple_new(v.cvm, C.uint16_t(len(elems)))
		for i, elem := range elems {
			cv, err := v.lowerConstVal(elem)
			if err != nil {
				C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(t)))
				return 0, err
			}
			C.cvm_tuple_set_item(t, C.uint16_t(i), cv)
			C.cvm_decref(v.cvm, cv)
		}
		C.cvm_tuple_finalize_gc(v.cvm, t)
		return C.cvm_from_obj(unsafe.Pointer(t)), nil
	case val.KindCode:
		sub := (*vm.CodeObject)(unsafe.Pointer(c.HeaderPtr()))
		cSub, err := v.lowerCodeObject(sub)
		if err != nil {
			return 0, err
		}
		return C.cvm_from_obj(unsafe.Pointer(cSub)), nil
	default:
		return 0, fmt.Errorf("unsupported constant kind %v", c.Kind())
	}
}
