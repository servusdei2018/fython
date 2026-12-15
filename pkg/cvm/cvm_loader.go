//go:build cvm && cgo

package cvm

/*
#include <stdlib.h>
#include "cvm_vm.h"
*/
import "C"

import (
	"encoding/binary"
	"fmt"
	"math"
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

const (
	flatTagNone      byte = 0
	flatTagFalse     byte = 1
	flatTagTrue      byte = 2
	flatTagNotImpl   byte = 3
	flatTagEllipsis  byte = 4
	flatTagInt64     byte = 5
	flatTagBigInt    byte = 6
	flatTagFloat64   byte = 7
	flatTagString    byte = 8
	flatTagBytes     byte = 9
	flatTagTuple     byte = 10
	flatTagSet       byte = 11
	flatTagFrozenSet byte = 12
	flatTagCode      byte = 13
	flatTagComplex   byte = 14
)

func appendFlatStr(dst []byte, s string) []byte {
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(s)))
	return append(dst, s...)
}

func appendFlatVal(dst []byte, c val.Value) ([]byte, error) {
	switch c.Kind() {
	case val.KindNone:
		return append(dst, flatTagNone), nil
	case val.KindBool:
		if c.AsBool() {
			return append(dst, flatTagTrue), nil
		}
		return append(dst, flatTagFalse), nil
	case val.KindNotImplemented:
		return append(dst, flatTagNotImpl), nil
	case val.KindEllipsis:
		return append(dst, flatTagEllipsis), nil
	case val.KindInt64:
		dst = append(dst, flatTagInt64)
		return binary.LittleEndian.AppendUint64(dst, uint64(c.AsInt64())), nil
	case val.KindBigInt:
		bi := c.AsBigInt()
		if bi.Val.IsInt64() {
			dst = append(dst, flatTagInt64)
			return binary.LittleEndian.AppendUint64(dst, uint64(bi.Val.Int64())), nil
		}
		dst = append(dst, flatTagBigInt)
		return appendFlatStr(dst, bi.Val.String()), nil
	case val.KindFloat64:
		dst = append(dst, flatTagFloat64)
		return binary.LittleEndian.AppendUint64(dst, math.Float64bits(c.AsFloat64())), nil
	case val.KindInlineStr, val.KindString:
		dst = append(dst, flatTagString)
		return appendFlatStr(dst, c.AsString()), nil
	case val.KindBytes:
		bs := c.AsBytes().Data
		dst = append(dst, flatTagBytes)
		dst = binary.LittleEndian.AppendUint32(dst, uint32(len(bs)))
		return append(dst, bs...), nil
	case val.KindTuple:
		elems := c.AsTuple().Items
		dst = append(dst, flatTagTuple)
		dst = binary.LittleEndian.AppendUint32(dst, uint32(len(elems)))
		var err error
		for _, elem := range elems {
			dst, err = appendFlatVal(dst, elem)
			if err != nil {
				return nil, err
			}
		}
		return dst, nil
	case val.KindSet:
		gs := c.AsSet()
		if c.IsFrozenSet() {
			dst = append(dst, flatTagFrozenSet)
		} else {
			dst = append(dst, flatTagSet)
		}
		dst = binary.LittleEndian.AppendUint32(dst, uint32(gs.Len()))
		var convErr error
		gs.ForEach(func(item val.Value) bool {
			var err error
			dst, err = appendFlatVal(dst, item)
			if err != nil {
				convErr = err
				return false
			}
			return true
		})
		if convErr != nil {
			return nil, convErr
		}
		return dst, nil
	case val.KindComplex:
		cx := c.AsComplex()
		dst = append(dst, flatTagComplex)
		dst = binary.LittleEndian.AppendUint64(dst, math.Float64bits(cx.Real))
		return binary.LittleEndian.AppendUint64(dst, math.Float64bits(cx.Imag)), nil
	case val.KindCode:
		sub := (*vm.CodeObject)(unsafe.Pointer(c.HeaderPtr()))
		dst = append(dst, flatTagCode)
		return appendFlatCode(dst, sub)
	default:
		return nil, fmt.Errorf("unsupported constant kind %v", c.Kind())
	}
}

func appendFlatCode(dst []byte, co *vm.CodeObject) ([]byte, error) {
	if co == nil {
		return nil, fmt.Errorf("nil CodeObject")
	}
	co.InitCellParamIndices()
	code := co.Active()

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

	maxStack := co.MaxStackSize
	if maxStack < 16 {
		maxStack = 16
	}

	dst = appendFlatStr(dst, co.Name)
	dst = appendFlatStr(dst, co.FileName)
	dst = appendFlatStr(dst, co.QualName)
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(code)))
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(co.Consts)))
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(co.VarNames)))
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(co.ExceptionTable)))
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(co.LineSpans)))
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(co.ParamNames)))
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(co.CellVars)))
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(co.FreeVars)))
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(co.CellParamIndices)))
	dst = binary.LittleEndian.AppendUint16(dst, uint16(co.NumLocals))
	dst = binary.LittleEndian.AppendUint16(dst, uint16(co.NumParams))
	dst = binary.LittleEndian.AppendUint16(dst, uint16(maxStack))
	dst = binary.LittleEndian.AppendUint16(dst, uint16(co.FirstLineNo))
	dst = binary.LittleEndian.AppendUint32(dst, uint32(flags))
	dst = binary.LittleEndian.AppendUint16(dst, uint16(co.PosOnlyArgCount))
	dst = binary.LittleEndian.AppendUint16(dst, uint16(co.KWOnlyArgCount))
	dst = binary.LittleEndian.AppendUint16(dst, uint16(posParamCount))
	dst = binary.LittleEndian.AppendUint16(dst, uint16(co.DirectCaptureBase))
	dst = binary.LittleEndian.AppendUint16(dst, uint16(co.DirectCaptureCount))
	dst = binary.LittleEndian.AppendUint16(dst, uint16(int16(varArgsIdx)))
	dst = binary.LittleEndian.AppendUint16(dst, uint16(int16(varKWIdx)))

	for _, ins := range code {
		dst = binary.LittleEndian.AppendUint32(dst, ins)
	}
	for _, ex := range co.ExceptionTable {
		dst = binary.LittleEndian.AppendUint32(dst, uint32(int32(ex.StartIP)))
		dst = binary.LittleEndian.AppendUint32(dst, uint32(int32(ex.EndIP)))
		dst = binary.LittleEndian.AppendUint32(dst, uint32(int32(ex.TargetIP)))
		dst = binary.LittleEndian.AppendUint32(dst, uint32(int32(ex.TargetStackDepth)))
		if ex.PushLasti {
			dst = append(dst, 1)
		} else {
			dst = append(dst, 0)
		}
	}
	for _, ls := range co.LineSpans {
		dst = binary.LittleEndian.AppendUint32(dst, uint32(ls.StartIP))
		dst = binary.LittleEndian.AppendUint32(dst, uint32(ls.EndIP))
		dst = binary.LittleEndian.AppendUint32(dst, uint32(ls.Line))
		dst = binary.LittleEndian.AppendUint32(dst, uint32(ls.Col))
	}
	for _, idx := range co.CellParamIndices {
		dst = binary.LittleEndian.AppendUint32(dst, uint32(int32(idx)))
	}

	var err error
	for _, pn := range co.ParamNames {
		if dst, err = appendFlatVal(dst, pn); err != nil {
			return nil, err
		}
	}
	for _, cv := range co.CellVars {
		if dst, err = appendFlatVal(dst, cv); err != nil {
			return nil, err
		}
	}
	for _, fv := range co.FreeVars {
		if dst, err = appendFlatVal(dst, fv); err != nil {
			return nil, err
		}
	}
	for _, vn := range co.VarNames {
		if dst, err = appendFlatVal(dst, vn); err != nil {
			return nil, err
		}
	}
	for _, c := range co.Consts {
		if dst, err = appendFlatVal(dst, c); err != nil {
			return nil, err
		}
	}
	return dst, nil
}

func (v *VM) lowerCodeObject(co *vm.CodeObject) (*C.CvmCodeObject, error) {
	if co == nil {
		return nil, fmt.Errorf("nil CodeObject")
	}
	buf := v.flatScratch[:0]
	if cap(buf) == 0 {
		buf = make([]byte, 0, 4096)
	}
	var err error
	buf, err = appendFlatCode(buf, co)
	v.flatScratch = buf
	if err != nil {
		return nil, err
	}
	cCode := C.cvm_lower_code_flat(v.cvm, (*C.uint8_t)(unsafe.Pointer(&buf[0])), C.size_t(len(buf)))
	if cCode == nil {
		return nil, fmt.Errorf("cvm_lower_code_flat failed for %s", co.Name)
	}
	return cCode, nil
}
