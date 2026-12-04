package vm

// Opcode represents an 8-bit VM instruction opcode.
type Opcode uint8

const (
	// Generic Bytecode Operations
	OP_LOAD_CONST Opcode = iota
	OP_LOAD_FAST
	OP_STORE_FAST
	OP_BINARY_ADD
	OP_BINARY_SUB
	OP_BINARY_MUL
	OP_COMPARE_LT
	OP_JUMP_IF_FALSE
	OP_JUMP
	OP_CALL
	OP_RETURN
	OP_LOAD_ATTR
	OP_STORE_ATTR
	OP_LOAD_METHOD
	OP_CALL_METHOD
	OP_CALL_KW
	OP_BINARY_SUBSCR
	OP_STORE_SUBSCR

	// Extended Bytecode Operations
	OP_POP_TOP
	OP_DUP_TOP
	OP_LOAD_GLOBAL
	OP_STORE_GLOBAL
	OP_LOAD_DEREF
	OP_STORE_DEREF
	OP_MAKE_FUNCTION
	OP_GET_ITER
	OP_FOR_ITER
	OP_BUILD_LIST
	OP_LIST_APPEND
	OP_BUILD_MAP
	OP_MAP_ADD
	OP_BUILD_TUPLE
	OP_BUILD_SLICE
	OP_BUILD_CLASS
	OP_UNPACK_SEQUENCE
	OP_COMPARE_OP
	OP_BINARY_TRUE_DIV
	OP_BINARY_FLOOR_DIV
	OP_BINARY_MOD
	OP_BINARY_POW
	OP_UNARY_NEGATIVE
	OP_UNARY_NOT
	OP_JUMP_IF_TRUE
	OP_JUMP_IF_FALSE_OR_POP
	OP_JUMP_IF_TRUE_OR_POP
	OP_LOAD_CLOSURE

	// Module Imports
	OP_IMPORT_NAME
	OP_IMPORT_FROM
	OP_IMPORT_STAR

	// Exceptions, Context Managers & Generators
	OP_RAISE
	OP_YIELD_VALUE
	OP_YIELD_FROM
	OP_CHECK_EXC_MATCH
	OP_CLEANUP_EXC
	OP_GET_AWAITABLE
	OP_AWAIT

	// Quickened (PEP 659 Adaptive) Operations
	OP_BINARY_ADD_INT
	OP_BINARY_ADD_FLOAT
	OP_BINARY_SUB_INT
	OP_COMPARE_LT_INT

	// Tier-2 Superinstructions
	OP_NOP
	OP_FAST_ADD_INT_LOCAL_TO_LOCAL
	OP_FAST_INC_INT_LOCAL_CONST
	OP_FAST_LOOP_CMP_LT_CONST_JUMP

	// Quickened / PIC Instructions
	OP_CALL_METHOD_PIC
	OP_INC_DEREF_INT
	OP_FAST_SUB_INT_LOCAL_TO_LOCAL
	OP_FAST_CMP_EQ_JUMP_IF_FALSE
	OP_FAST_NEG_INT_LOCAL
	OP_FAST_SUBSCR_DEREF_LIST_LOCAL

	// String Formatting & Interpolation
	OP_FORMAT_VALUE
	OP_BUILD_STRING

	// Structural Pattern Matching
	OP_MATCH_SEQUENCE
	OP_MATCH_MAPPING
	OP_MATCH_KEYS
	OP_MATCH_CLASS

	// Sequence & Extended Argument Unpacking
	OP_UNPACK_EX
	OP_CALL_FUNCTION_EX

	// Bitwise, Shift & Matrix Arithmetic
	OP_BINARY_AND
	OP_BINARY_OR
	OP_BINARY_XOR
	OP_BINARY_LSHIFT
	OP_BINARY_RSHIFT
	OP_UNARY_INVERT
	OP_BINARY_MATMUL

	// Collection Construction & Mutation
	OP_BUILD_SET
	OP_SET_ADD
	OP_BUILD_MAP_UNPACK
	OP_LIST_EXTEND

	// Identifier & Attribute Deletion
	OP_DELETE_FAST
	OP_DELETE_GLOBAL
	OP_DELETE_ATTR
	OP_DELETE_SUBSCR

	// Exception Groups
	OP_CHECK_EXC_MATCH_STAR

	// Dynamic Name Resolution (Class/Module Scope)
	OP_LOAD_NAME
	OP_STORE_NAME
	OP_DELETE_NAME

	// Starred displays build a list, then convert when the display is not a list.
	OP_LIST_TO_TUPLE
	OP_LIST_TO_SET

	// PEP 750 template strings. ArgBx is the interpolation count.
	// Stack layout, bottom to top: string0, (value, expression, conversion, format_spec) * N, stringN.
	OP_BUILD_TEMPLATE

	// PEP 649 / 749 deferred annotations.
	// OP_LOAD_LOCALS pushes the namespace mapping of the running class body.
	OP_LOAD_LOCALS
	// OP_LOAD_FROM_DICT_OR_GLOBALS pops a mapping and looks up consts[ArgBx]
	// in it; on a miss it falls back to the frame's globals (honouring
	// dict-subclass __missing__) and then builtins.
	OP_LOAD_FROM_DICT_OR_GLOBALS
	// OP_LOAD_FROM_DICT_OR_DEREF pops a mapping and looks up consts[ArgBx] in
	// it; on a miss it loads closure cell ArgA.
	OP_LOAD_FROM_DICT_OR_DEREF

	// OP_UNARY_POSITIVE performs Python unary positive (+a).
	OP_UNARY_POSITIVE

	// Exception Handler Scopes
	OP_PUSH_EXC_INFO
	OP_POP_EXCEPT

	// Fused Local Arithmetic Superinstructions
	OP_FAST_ADD_INT_LOCALS
	OP_FAST_SUB_INT_LOCALS

	// Binary Slice & Range Operations
	OP_BINARY_SLICE
	OP_SETUP_RANGE
	OP_FOR_ITER_RANGE

	// Fused Local Bitwise Superinstructions
	OP_FAST_AND_INT_LOCAL_TO_LOCAL
	OP_FAST_OR_INT_LOCAL_TO_LOCAL
	OP_FAST_XOR_INT_LOCAL_TO_LOCAL
	OP_FAST_LSHIFT_INT_LOCAL_TO_LOCAL
	OP_FAST_RSHIFT_INT_LOCAL_TO_LOCAL
	OP_FAST_AND_INT_LOCALS
	OP_FAST_OR_INT_LOCALS
	OP_FAST_XOR_INT_LOCALS
	OP_FAST_LSHIFT_INT_LOCALS
	OP_FAST_RSHIFT_INT_LOCALS
	OP_FAST_SUBSCR_DEREF_LIST_LOCAL_PUSH
	OP_JUMP_IF_BITAND_ZERO
	OP_FAST_JUMP_IF_DEREF_LIST_SUBSCR_TRUE
	OP_FAST_STORE_DEREF_LIST_LOCAL_CONST
	OP_FAST_STREAM_WRITE_LOCAL_CONST
	OP_FAST_CMP_EQ_LOCAL_DEREF_JUMP_IF_FALSE
	OP_FAST_SUB_LOCAL_ADD_DEREF_TO_LOCAL
	OP_FAST_SELF_RECURSE_INC_LOCAL

	// REPL single-statement echo (CPython single-mode print-expr).
	OP_PRINT_EXPR

	// Fused Local-Object Attribute Access Superinstructions
	OP_LOAD_FAST_ATTR
	OP_STORE_FAST_ATTR
	OP_LOAD_FAST_ATTR_MUL_SELF

	// Memoryview-aware local store (emitted only in functions with slice ops)
	OP_STORE_FAST_VIEW

	// Quickened call and generator iteration opcodes (Sections 3c, 5a, 5b)
	OP_CALL_PY_EXACT_ARGS
	OP_CALL_BUILTIN_FAST
	OP_CALL_LEN
	OP_CALL_ISINSTANCE
	OP_CALL_TYPE_INIT
	OP_CALL_METHOD_DESCR
	OP_CALL_METHOD_DESCR_FAST
	OP_CALL_BOUND_NATIVE
	OP_FOR_ITER_GEN
	OP_COMPARE_DUNDER
	OP_CALL_HASATTR
	OP_CALL_GETATTR

	// Compact single-word superinstructions
	OP_COMPARE_JUMP_IF_FALSE
	OP_COMPARE_JUMP_IF_TRUE
	OP_CMP_CONST_JUMP_IF_FALSE
	OP_CMP_CONST_JUMP_IF_TRUE
	OP_RETURN_CONST
	OP_RETURN_FAST
	OP_LOAD_FAST_CONST
	OP_LOAD_FAST_2
	OP_STORE_LOAD_FAST
	OP_LOAD_GLOBAL_FAST
	OP_POP_LOAD_FAST
	OP_SUBSCR_FAST_FAST
	OP_SUBSCR_FAST_CONST
	OP_UNPACK_2_FAST
	OP_UNPACK_3_FAST
	OP_CALL_PY_DEFAULTS
	OP_CALL_INSTANCE_DUNDER
	OP_GUARD_INLINE_METHOD
	OP_GUARD_INLINE_FUNC
	OP_INLINE_RETURN
	OP_BUILD_CONST_KEY_MAP
	OP_COMPARE_FAST_FAST
	OP_CALL_FAST_ATTR_DESCR
	OP_ENTER_REG
	OP_GET_AITER
	OP_GET_ANEXT

	// Runtime Tier-1 pair superinstructions. These are never emitted by the
	// compiler (FycVersion is unchanged): OptimizeCodeObject rewrites two
	// consecutive words of the published stream into one fused word plus an
	// OP_NOP trailer, and the pair executes in a single dispatch.
	//
	// OP_LOAD_CONST_2 fuses OP_LOAD_CONST + OP_LOAD_CONST,
	// OP_LOAD_CONST_FAST fuses OP_LOAD_CONST + OP_LOAD_FAST,
	// OP_LOAD_CONST_SUBSCR fuses OP_LOAD_CONST + OP_BINARY_SUBSCR,
	// OP_STORE_FAST_LOAD_GLOBAL fuses OP_STORE_FAST + OP_LOAD_GLOBAL,
	// OP_LOAD_FAST_LOAD_GLOBAL fuses OP_LOAD_FAST + OP_LOAD_GLOBAL and
	// OP_POP_JUMP fuses OP_POP_TOP + OP_JUMP.
	OP_LOAD_CONST_2
	OP_LOAD_CONST_FAST
	OP_LOAD_CONST_SUBSCR
	OP_STORE_FAST_LOAD_GLOBAL
	OP_LOAD_FAST_LOAD_GLOBAL
	OP_POP_JUMP

	// Runtime unboxed method call opcodes. Never emitted by the compiler
	// (FycVersion is unchanged): OptimizeCodeObject rewrites pure
	// LOAD_ATTR + args + CALL_KW/CALL_FUNCTION_EX spans into
	// LOAD_METHOD + args + CALL_METHOD_KW/CALL_METHOD_EX.
	OP_CALL_METHOD_KW
	OP_CALL_METHOD_EX
)

// Comparison operation codes for OP_COMPARE_OP (passed in ArgA field).
const (
	CMP_LT uint8 = iota
	CMP_LTE
	CMP_EQ
	CMP_NEQ
	CMP_GT
	CMP_GTE
	CMP_IN
	CMP_NOT_IN
	CMP_IS
	CMP_IS_NOT
)

// CallFromStack is the sentinel value for ArgBx indicating OP_CALL callee is at stack[sp-argc-1].
const CallFromStack uint16 = 0xFFFF

// String returns the mnemonic name of the Opcode.
func (op Opcode) String() string {
	switch op {
	case OP_LOAD_CONST:
		return "OP_LOAD_CONST"
	case OP_LOAD_FAST:
		return "OP_LOAD_FAST"
	case OP_STORE_FAST:
		return "OP_STORE_FAST"
	case OP_BINARY_ADD:
		return "OP_BINARY_ADD"
	case OP_BINARY_SUB:
		return "OP_BINARY_SUB"
	case OP_BINARY_MUL:
		return "OP_BINARY_MUL"
	case OP_COMPARE_LT:
		return "OP_COMPARE_LT"
	case OP_JUMP_IF_FALSE:
		return "OP_JUMP_IF_FALSE"
	case OP_JUMP:
		return "OP_JUMP"
	case OP_CALL:
		return "OP_CALL"
	case OP_RETURN:
		return "OP_RETURN"
	case OP_LOAD_ATTR:
		return "OP_LOAD_ATTR"
	case OP_STORE_ATTR:
		return "OP_STORE_ATTR"
	case OP_LOAD_METHOD:
		return "OP_LOAD_METHOD"
	case OP_CALL_METHOD:
		return "OP_CALL_METHOD"
	case OP_CALL_KW:
		return "OP_CALL_KW"
	case OP_BINARY_SUBSCR:
		return "OP_BINARY_SUBSCR"
	case OP_STORE_SUBSCR:
		return "OP_STORE_SUBSCR"
	case OP_POP_TOP:
		return "OP_POP_TOP"
	case OP_DUP_TOP:
		return "OP_DUP_TOP"
	case OP_LOAD_GLOBAL:
		return "OP_LOAD_GLOBAL"
	case OP_STORE_GLOBAL:
		return "OP_STORE_GLOBAL"
	case OP_LOAD_DEREF:
		return "OP_LOAD_DEREF"
	case OP_STORE_DEREF:
		return "OP_STORE_DEREF"
	case OP_MAKE_FUNCTION:
		return "OP_MAKE_FUNCTION"
	case OP_GET_ITER:
		return "OP_GET_ITER"
	case OP_FOR_ITER:
		return "OP_FOR_ITER"
	case OP_BUILD_LIST:
		return "OP_BUILD_LIST"
	case OP_LIST_APPEND:
		return "OP_LIST_APPEND"
	case OP_BUILD_MAP:
		return "OP_BUILD_MAP"
	case OP_MAP_ADD:
		return "OP_MAP_ADD"
	case OP_BUILD_TUPLE:
		return "OP_BUILD_TUPLE"
	case OP_BUILD_SLICE:
		return "OP_BUILD_SLICE"
	case OP_BUILD_CLASS:
		return "OP_BUILD_CLASS"
	case OP_UNPACK_SEQUENCE:
		return "OP_UNPACK_SEQUENCE"
	case OP_COMPARE_OP:
		return "OP_COMPARE_OP"
	case OP_BINARY_TRUE_DIV:
		return "OP_BINARY_TRUE_DIV"
	case OP_BINARY_FLOOR_DIV:
		return "OP_BINARY_FLOOR_DIV"
	case OP_BINARY_MOD:
		return "OP_BINARY_MOD"
	case OP_BINARY_POW:
		return "OP_BINARY_POW"
	case OP_UNARY_NEGATIVE:
		return "OP_UNARY_NEGATIVE"
	case OP_UNARY_NOT:
		return "OP_UNARY_NOT"
	case OP_JUMP_IF_TRUE:
		return "OP_JUMP_IF_TRUE"
	case OP_JUMP_IF_FALSE_OR_POP:
		return "OP_JUMP_IF_FALSE_OR_POP"
	case OP_JUMP_IF_TRUE_OR_POP:
		return "OP_JUMP_IF_TRUE_OR_POP"
	case OP_LOAD_CLOSURE:
		return "OP_LOAD_CLOSURE"
	case OP_IMPORT_NAME:
		return "OP_IMPORT_NAME"
	case OP_IMPORT_FROM:
		return "OP_IMPORT_FROM"
	case OP_IMPORT_STAR:
		return "OP_IMPORT_STAR"
	case OP_RAISE:
		return "OP_RAISE"
	case OP_YIELD_VALUE:
		return "OP_YIELD_VALUE"
	case OP_YIELD_FROM:
		return "OP_YIELD_FROM"
	case OP_CHECK_EXC_MATCH:
		return "OP_CHECK_EXC_MATCH"
	case OP_CLEANUP_EXC:
		return "OP_CLEANUP_EXC"
	case OP_GET_AWAITABLE:
		return "OP_GET_AWAITABLE"
	case OP_AWAIT:
		return "OP_AWAIT"
	case OP_BINARY_ADD_INT:
		return "OP_BINARY_ADD_INT"
	case OP_BINARY_ADD_FLOAT:
		return "OP_BINARY_ADD_FLOAT"
	case OP_BINARY_SUB_INT:
		return "OP_BINARY_SUB_INT"
	case OP_COMPARE_LT_INT:
		return "OP_COMPARE_LT_INT"
	case OP_NOP:
		return "OP_NOP"
	case OP_FAST_ADD_INT_LOCAL_TO_LOCAL:
		return "OP_FAST_ADD_INT_LOCAL_TO_LOCAL"
	case OP_FAST_INC_INT_LOCAL_CONST:
		return "OP_FAST_INC_INT_LOCAL_CONST"
	case OP_FAST_LOOP_CMP_LT_CONST_JUMP:
		return "OP_FAST_LOOP_CMP_LT_CONST_JUMP"
	case OP_CALL_METHOD_PIC:
		return "OP_CALL_METHOD_PIC"
	case OP_INC_DEREF_INT:
		return "OP_INC_DEREF_INT"
	case OP_FAST_SUB_INT_LOCAL_TO_LOCAL:
		return "OP_FAST_SUB_INT_LOCAL_TO_LOCAL"
	case OP_FAST_CMP_EQ_JUMP_IF_FALSE:
		return "OP_FAST_CMP_EQ_JUMP_IF_FALSE"
	case OP_FAST_NEG_INT_LOCAL:
		return "OP_FAST_NEG_INT_LOCAL"
	case OP_FAST_SUBSCR_DEREF_LIST_LOCAL:
		return "OP_FAST_SUBSCR_DEREF_LIST_LOCAL"
	case OP_FORMAT_VALUE:
		return "OP_FORMAT_VALUE"
	case OP_BUILD_STRING:
		return "OP_BUILD_STRING"
	case OP_MATCH_SEQUENCE:
		return "OP_MATCH_SEQUENCE"
	case OP_MATCH_MAPPING:
		return "OP_MATCH_MAPPING"
	case OP_MATCH_KEYS:
		return "OP_MATCH_KEYS"
	case OP_MATCH_CLASS:
		return "OP_MATCH_CLASS"
	case OP_UNPACK_EX:
		return "OP_UNPACK_EX"
	case OP_BINARY_AND:
		return "OP_BINARY_AND"
	case OP_BINARY_OR:
		return "OP_BINARY_OR"
	case OP_BINARY_XOR:
		return "OP_BINARY_XOR"
	case OP_BINARY_LSHIFT:
		return "OP_BINARY_LSHIFT"
	case OP_BINARY_RSHIFT:
		return "OP_BINARY_RSHIFT"
	case OP_UNARY_INVERT:
		return "OP_UNARY_INVERT"
	case OP_BUILD_SET:
		return "OP_BUILD_SET"
	case OP_SET_ADD:
		return "OP_SET_ADD"
	case OP_DELETE_FAST:
		return "OP_DELETE_FAST"
	case OP_DELETE_GLOBAL:
		return "OP_DELETE_GLOBAL"
	case OP_DELETE_ATTR:
		return "OP_DELETE_ATTR"
	case OP_DELETE_SUBSCR:
		return "OP_DELETE_SUBSCR"
	case OP_CHECK_EXC_MATCH_STAR:
		return "OP_CHECK_EXC_MATCH_STAR"
	case OP_LOAD_NAME:
		return "OP_LOAD_NAME"
	case OP_STORE_NAME:
		return "OP_STORE_NAME"
	case OP_DELETE_NAME:
		return "OP_DELETE_NAME"
	case OP_BUILD_MAP_UNPACK:
		return "OP_BUILD_MAP_UNPACK"
	case OP_LIST_EXTEND:
		return "OP_LIST_EXTEND"
	case OP_LIST_TO_TUPLE:
		return "OP_LIST_TO_TUPLE"
	case OP_LIST_TO_SET:
		return "OP_LIST_TO_SET"
	case OP_BUILD_TEMPLATE:
		return "OP_BUILD_TEMPLATE"
	case OP_LOAD_LOCALS:
		return "OP_LOAD_LOCALS"
	case OP_LOAD_FROM_DICT_OR_GLOBALS:
		return "OP_LOAD_FROM_DICT_OR_GLOBALS"
	case OP_LOAD_FROM_DICT_OR_DEREF:
		return "OP_LOAD_FROM_DICT_OR_DEREF"
	case OP_UNARY_POSITIVE:
		return "OP_UNARY_POSITIVE"
	case OP_PUSH_EXC_INFO:
		return "OP_PUSH_EXC_INFO"
	case OP_POP_EXCEPT:
		return "OP_POP_EXCEPT"
	case OP_BINARY_MATMUL:
		return "OP_BINARY_MATMUL"
	case OP_CALL_FUNCTION_EX:
		return "OP_CALL_FUNCTION_EX"
	case OP_FAST_ADD_INT_LOCALS:
		return "OP_FAST_ADD_INT_LOCALS"
	case OP_FAST_SUB_INT_LOCALS:
		return "OP_FAST_SUB_INT_LOCALS"
	case OP_BINARY_SLICE:
		return "OP_BINARY_SLICE"
	case OP_SETUP_RANGE:
		return "OP_SETUP_RANGE"
	case OP_FOR_ITER_RANGE:
		return "OP_FOR_ITER_RANGE"
	case OP_FAST_AND_INT_LOCAL_TO_LOCAL:
		return "OP_FAST_AND_INT_LOCAL_TO_LOCAL"
	case OP_FAST_OR_INT_LOCAL_TO_LOCAL:
		return "OP_FAST_OR_INT_LOCAL_TO_LOCAL"
	case OP_FAST_XOR_INT_LOCAL_TO_LOCAL:
		return "OP_FAST_XOR_INT_LOCAL_TO_LOCAL"
	case OP_FAST_LSHIFT_INT_LOCAL_TO_LOCAL:
		return "OP_FAST_LSHIFT_INT_LOCAL_TO_LOCAL"
	case OP_FAST_RSHIFT_INT_LOCAL_TO_LOCAL:
		return "OP_FAST_RSHIFT_INT_LOCAL_TO_LOCAL"
	case OP_FAST_AND_INT_LOCALS:
		return "OP_FAST_AND_INT_LOCALS"
	case OP_FAST_OR_INT_LOCALS:
		return "OP_FAST_OR_INT_LOCALS"
	case OP_FAST_XOR_INT_LOCALS:
		return "OP_FAST_XOR_INT_LOCALS"
	case OP_FAST_LSHIFT_INT_LOCALS:
		return "OP_FAST_LSHIFT_INT_LOCALS"
	case OP_FAST_RSHIFT_INT_LOCALS:
		return "OP_FAST_RSHIFT_INT_LOCALS"
	case OP_FAST_SUBSCR_DEREF_LIST_LOCAL_PUSH:
		return "OP_FAST_SUBSCR_DEREF_LIST_LOCAL_PUSH"
	case OP_JUMP_IF_BITAND_ZERO:
		return "OP_JUMP_IF_BITAND_ZERO"
	case OP_FAST_JUMP_IF_DEREF_LIST_SUBSCR_TRUE:
		return "OP_FAST_JUMP_IF_DEREF_LIST_SUBSCR_TRUE"
	case OP_FAST_STORE_DEREF_LIST_LOCAL_CONST:
		return "OP_FAST_STORE_DEREF_LIST_LOCAL_CONST"
	case OP_FAST_STREAM_WRITE_LOCAL_CONST:
		return "OP_FAST_STREAM_WRITE_LOCAL_CONST"
	case OP_FAST_CMP_EQ_LOCAL_DEREF_JUMP_IF_FALSE:
		return "OP_FAST_CMP_EQ_LOCAL_DEREF_JUMP_IF_FALSE"
	case OP_FAST_SUB_LOCAL_ADD_DEREF_TO_LOCAL:
		return "OP_FAST_SUB_LOCAL_ADD_DEREF_TO_LOCAL"
	case OP_FAST_SELF_RECURSE_INC_LOCAL:
		return "OP_FAST_SELF_RECURSE_INC_LOCAL"
	case OP_PRINT_EXPR:
		return "OP_PRINT_EXPR"
	case OP_LOAD_FAST_ATTR:
		return "OP_LOAD_FAST_ATTR"
	case OP_STORE_FAST_ATTR:
		return "OP_STORE_FAST_ATTR"
	case OP_LOAD_FAST_ATTR_MUL_SELF:
		return "OP_LOAD_FAST_ATTR_MUL_SELF"
	case OP_STORE_FAST_VIEW:
		return "OP_STORE_FAST_VIEW"
	case OP_CALL_PY_EXACT_ARGS:
		return "OP_CALL_PY_EXACT_ARGS"
	case OP_CALL_BUILTIN_FAST:
		return "OP_CALL_BUILTIN_FAST"
	case OP_CALL_LEN:
		return "OP_CALL_LEN"
	case OP_CALL_ISINSTANCE:
		return "OP_CALL_ISINSTANCE"
	case OP_CALL_TYPE_INIT:
		return "OP_CALL_TYPE_INIT"
	case OP_CALL_METHOD_DESCR:
		return "OP_CALL_METHOD_DESCR"
	case OP_CALL_METHOD_DESCR_FAST:
		return "OP_CALL_METHOD_DESCR_FAST"
	case OP_CALL_BOUND_NATIVE:
		return "OP_CALL_BOUND_NATIVE"
	case OP_FOR_ITER_GEN:
		return "OP_FOR_ITER_GEN"
	case OP_COMPARE_DUNDER:
		return "OP_COMPARE_DUNDER"
	case OP_CALL_HASATTR:
		return "OP_CALL_HASATTR"
	case OP_CALL_GETATTR:
		return "OP_CALL_GETATTR"
	case OP_COMPARE_JUMP_IF_FALSE:
		return "OP_COMPARE_JUMP_IF_FALSE"
	case OP_COMPARE_JUMP_IF_TRUE:
		return "OP_COMPARE_JUMP_IF_TRUE"
	case OP_CMP_CONST_JUMP_IF_FALSE:
		return "OP_CMP_CONST_JUMP_IF_FALSE"
	case OP_CMP_CONST_JUMP_IF_TRUE:
		return "OP_CMP_CONST_JUMP_IF_TRUE"
	case OP_RETURN_CONST:
		return "OP_RETURN_CONST"
	case OP_RETURN_FAST:
		return "OP_RETURN_FAST"
	case OP_LOAD_FAST_CONST:
		return "OP_LOAD_FAST_CONST"
	case OP_LOAD_FAST_2:
		return "OP_LOAD_FAST_2"
	case OP_STORE_LOAD_FAST:
		return "OP_STORE_LOAD_FAST"
	case OP_LOAD_GLOBAL_FAST:
		return "OP_LOAD_GLOBAL_FAST"
	case OP_POP_LOAD_FAST:
		return "OP_POP_LOAD_FAST"
	case OP_SUBSCR_FAST_FAST:
		return "OP_SUBSCR_FAST_FAST"
	case OP_SUBSCR_FAST_CONST:
		return "OP_SUBSCR_FAST_CONST"
	case OP_UNPACK_2_FAST:
		return "OP_UNPACK_2_FAST"
	case OP_UNPACK_3_FAST:
		return "OP_UNPACK_3_FAST"
	case OP_CALL_PY_DEFAULTS:
		return "OP_CALL_PY_DEFAULTS"
	case OP_CALL_INSTANCE_DUNDER:
		return "OP_CALL_INSTANCE_DUNDER"
	case OP_GUARD_INLINE_METHOD:
		return "OP_GUARD_INLINE_METHOD"
	case OP_GUARD_INLINE_FUNC:
		return "OP_GUARD_INLINE_FUNC"
	case OP_INLINE_RETURN:
		return "OP_INLINE_RETURN"
	case OP_BUILD_CONST_KEY_MAP:
		return "OP_BUILD_CONST_KEY_MAP"
	case OP_COMPARE_FAST_FAST:
		return "OP_COMPARE_FAST_FAST"
	case OP_CALL_FAST_ATTR_DESCR:
		return "OP_CALL_FAST_ATTR_DESCR"
	case OP_ENTER_REG:
		return "OP_ENTER_REG"
	case OP_GET_AITER:
		return "OP_GET_AITER"
	case OP_GET_ANEXT:
		return "OP_GET_ANEXT"
	case OP_LOAD_CONST_2:
		return "OP_LOAD_CONST_2"
	case OP_LOAD_CONST_FAST:
		return "OP_LOAD_CONST_FAST"
	case OP_LOAD_CONST_SUBSCR:
		return "OP_LOAD_CONST_SUBSCR"
	case OP_STORE_FAST_LOAD_GLOBAL:
		return "OP_STORE_FAST_LOAD_GLOBAL"
	case OP_LOAD_FAST_LOAD_GLOBAL:
		return "OP_LOAD_FAST_LOAD_GLOBAL"
	case OP_POP_JUMP:
		return "OP_POP_JUMP"
	case OP_CALL_METHOD_KW:
		return "OP_CALL_METHOD_KW"
	case OP_CALL_METHOD_EX:
		return "OP_CALL_METHOD_EX"
	default:
		return "OP_UNKNOWN"
	}
}

// Encode packs an 8-bit Opcode, 8-bit ArgA, and 16-bit ArgBx into a 32-bit instruction word:
// [8-bit Opcode (bits 24..31)][8-bit ArgA (bits 16..23)][16-bit ArgBx (bits 0..15)]
func Encode(op Opcode, argA uint8, argBx uint16) uint32 {
	return (uint32(op) << 24) | (uint32(argA) << 16) | uint32(argBx)
}

// EncodeABC packs an 8-bit Opcode, 8-bit ArgA, 8-bit ArgB, and 8-bit ArgC into a 32-bit instruction word:
// [8-bit Opcode (bits 24..31)][8-bit ArgA (bits 16..23)][8-bit ArgB (bits 8..15)][8-bit ArgC (bits 0..7)]
func EncodeABC(op Opcode, argA uint8, argB uint8, argC uint8) uint32 {
	return (uint32(op) << 24) | (uint32(argA) << 16) | (uint32(argB) << 8) | uint32(argC)
}

// DecodeOpcode extracts the 8-bit Opcode from a 32-bit instruction word.
func DecodeOpcode(inst uint32) Opcode {
	return Opcode(inst >> 24)
}

// DecodeArgA extracts the 8-bit ArgA field from a 32-bit instruction word.
func DecodeArgA(inst uint32) uint8 {
	return uint8(inst >> 16)
}

// DecodeArgB extracts the 8-bit ArgB field from bits 8..15 of a 32-bit instruction word.
func DecodeArgB(inst uint32) uint8 {
	return uint8(inst >> 8)
}

// DecodeArgC extracts the 8-bit ArgC field from bits 0..7 of a 32-bit instruction word.
func DecodeArgC(inst uint32) uint8 {
	return uint8(inst)
}

// DecodeArgBx extracts the 16-bit ArgBx field from a 32-bit instruction word.
func DecodeArgBx(inst uint32) uint16 {
	return uint16(inst)
}

// ReplaceOpcode returns a new 32-bit instruction word with its Opcode replaced by newOp,
// preserving ArgA and ArgBx for in-place PEP 659 quickening and deoptimization.
func ReplaceOpcode(inst uint32, newOp Opcode) uint32 {
	return (inst & 0x00FFFFFF) | (uint32(newOp) << 24)
}
