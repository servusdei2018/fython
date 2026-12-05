#ifndef CVM_OPCODES_H
#define CVM_OPCODES_H

#include <stdint.h>

/*
 * Opcode numbers synchronized with pkg/vm/opcode.go (FycVersion = 14).
 * Verified at Go compile time in pkg/cvm/cvm_loader.go.
 */
typedef enum : uint8_t {
    CVM_OP_LOAD_CONST               = 0,
    CVM_OP_LOAD_FAST                = 1,
    CVM_OP_STORE_FAST               = 2,
    CVM_OP_BINARY_ADD               = 3,
    CVM_OP_BINARY_SUB               = 4,
    CVM_OP_BINARY_MUL               = 5,
    CVM_OP_COMPARE_LT               = 6,
    CVM_OP_JUMP_IF_FALSE            = 7,
    CVM_OP_JUMP                     = 8,
    CVM_OP_CALL                     = 9,
    CVM_OP_RETURN                   = 10,
    CVM_OP_LOAD_ATTR                = 11,
    CVM_OP_STORE_ATTR               = 12,
    CVM_OP_LOAD_METHOD              = 13,
    CVM_OP_CALL_METHOD              = 14,
    CVM_OP_CALL_KW                  = 15,
    CVM_OP_BINARY_SUBSCR            = 16,
    CVM_OP_STORE_SUBSCR             = 17,
    CVM_OP_POP_TOP                  = 18,
    CVM_OP_DUP_TOP                  = 19,
    CVM_OP_LOAD_GLOBAL              = 20,
    CVM_OP_STORE_GLOBAL             = 21,
    CVM_OP_LOAD_DEREF               = 22,
    CVM_OP_STORE_DEREF              = 23,
    CVM_OP_MAKE_FUNCTION            = 24,
    CVM_OP_GET_ITER                 = 25,
    CVM_OP_FOR_ITER                 = 26,
    CVM_OP_BUILD_LIST               = 27,
    CVM_OP_LIST_APPEND              = 28,
    CVM_OP_BUILD_MAP                = 29,
    CVM_OP_MAP_ADD                  = 30,
    CVM_OP_BUILD_TUPLE              = 31,
    CVM_OP_BUILD_SLICE              = 32,
    CVM_OP_BUILD_CLASS              = 33,
    CVM_OP_UNPACK_SEQUENCE          = 34,
    CVM_OP_COMPARE_OP               = 35,
    CVM_OP_BINARY_TRUE_DIV          = 36,
    CVM_OP_BINARY_FLOOR_DIV         = 37,
    CVM_OP_BINARY_MOD               = 38,
    CVM_OP_BINARY_POW               = 39,
    CVM_OP_UNARY_NEGATIVE           = 40,
    CVM_OP_UNARY_NOT                = 41,
    CVM_OP_JUMP_IF_TRUE             = 42,
    CVM_OP_JUMP_IF_FALSE_OR_POP     = 43,
    CVM_OP_JUMP_IF_TRUE_OR_POP      = 44,
    CVM_OP_LOAD_CLOSURE             = 45,
    CVM_OP_RAISE                    = 49,
    CVM_OP_NOP                      = 60,
    CVM_OP_CALL_METHOD_PIC          = 64,
    CVM_OP_BINARY_LSHIFT            = 81,
    CVM_OP_BINARY_RSHIFT            = 82,
    CVM_OP_LOAD_NAME                = 94,
    CVM_OP_STORE_NAME               = 95,
    CVM_OP_UNARY_POSITIVE           = 103,
    CVM_OP_LOAD_FAST_ATTR           = 130,
    CVM_OP_CALL_PY_EXACT_ARGS       = 134,
    CVM_OP_COMPARE_JUMP_IF_FALSE    = 146,
    CVM_OP_COMPARE_JUMP_IF_TRUE     = 147,
    CVM_OP_CMP_CONST_JUMP_IF_FALSE  = 148,
    CVM_OP_CMP_CONST_JUMP_IF_TRUE   = 149,
    CVM_OP_RETURN_CONST             = 150,
    CVM_OP_RETURN_FAST              = 151,
    CVM_OP_LOAD_FAST_CONST          = 152,
    CVM_OP_LOAD_FAST_2              = 153,
    CVM_OP_STORE_LOAD_FAST          = 154,
    CVM_OP_LOAD_GLOBAL_FAST         = 155,
    CVM_OP_POP_LOAD_FAST            = 156,
    CVM_OP_SUBSCR_FAST_FAST         = 157,
    CVM_OP_SUBSCR_FAST_CONST        = 158,
    CVM_OP_BUILD_CONST_KEY_MAP      = 166,
    CVM_OP_COMPARE_FAST_FAST        = 167,
} CvmOpcode;

typedef enum : uint8_t {
    CVM_CMP_LT     = 0,
    CVM_CMP_LTE    = 1,
    CVM_CMP_EQ     = 2,
    CVM_CMP_NEQ    = 3,
    CVM_CMP_GT     = 4,
    CVM_CMP_GTE    = 5,
    CVM_CMP_IN     = 6,
    CVM_CMP_NOT_IN = 7,
    CVM_CMP_IS     = 8,
    CVM_CMP_IS_NOT = 9,
} CvmCompareOp;

enum : uint16_t {
    CVM_CALL_FROM_STACK = 0xFFFFU,
};

/* Instruction decoding: [8-bit op (24..31)][8-bit argA (16..23)][16-bit argBx (0..15)] */
static inline uint8_t  cvm_decode_op(uint32_t inst)    { return (uint8_t)(inst >> 24); }
static inline uint8_t  cvm_decode_argA(uint32_t inst)  { return (uint8_t)(inst >> 16); }
static inline uint8_t  cvm_decode_argB(uint32_t inst)  { return (uint8_t)(inst >> 8); }
static inline uint8_t  cvm_decode_argC(uint32_t inst)  { return (uint8_t)(inst); }
static inline uint16_t cvm_decode_argBx(uint32_t inst) { return (uint16_t)(inst); }

#endif /* CVM_OPCODES_H */
