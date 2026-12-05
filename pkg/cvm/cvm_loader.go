//go:build cvm && cgo

package cvm

/*
#include "cvm_vm.h"

static void cvm_tuple_set_item(CvmTuple *t, uint16_t idx, CvmValue v) {
    cvm_incref(v);
    t->items[idx] = v;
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

	code := co.Active()
	var codePtr *C.uint32_t
	if len(code) > 0 {
		codePtr = (*C.uint32_t)(unsafe.Pointer(&code[0]))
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
		C.uint32_t(co.Flags),
		nameVal,
	)
	C.cvm_decref(v.cvm, nameVal)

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
			return C.cvm_int_from_i64(v.cvm, C.int64_t(bi.Val.Int64())), nil
		}
		return 0, fmt.Errorf("BigInt outside int64 range not yet supported")
	case val.KindFloat64:
		return C.cvm_float_new(v.cvm, C.double(c.AsFloat64())), nil
	case val.KindInlineStr, val.KindString:
		return v.newCvmString(c.AsString()), nil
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
