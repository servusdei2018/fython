//go:build cvm && cgo

/*
 * Native C _operator / operator module for CvmVM.
 * Eliminates Go-bridge CGO crossings on hot comparator/accessor calls
 * (e.g., attrs.validators.ge(0) -> operator.ge, attrgetter, itemgetter, methodcaller).
 */

#include "../cvm_val.h"

#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

/* ---------------- fast comparison helpers ---------------- */

static inline bool op_as_double(CvmValue v, double *out) {
    if (cvm_is_smi(v)) {
        *out = (double)cvm_as_smi(v);
        return true;
    }
    if (v == CVM_TRUE) { *out = 1.0; return true; }
    if (v == CVM_FALSE) { *out = 0.0; return true; }
    if (cvm_is_obj(v)) {
        const CvmObjHeader *h = cvm_as_obj(v);
        if (h->kind == CVM_OBJ_FLOAT) {
            *out = ((const CvmFloat *)h)->val;
            return true;
        }
        if (h->kind == CVM_OBJ_INT64) {
            *out = (double)((const CvmInt64 *)h)->val;
            return true;
        }
    }
    return false;
}

static inline CvmValue op_cmp_impl(CvmVM *vm, const CvmValue *args, uint32_t argc,
                                   uint8_t cmp_op, const char *name) {
    if (CVM_UNLIKELY(argc != 2)) {
        char buf[96];
        snprintf(buf, sizeof(buf), "%s expected 2 arguments, got %u", name, argc);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    CvmValue a = args[0];
    CvmValue b = args[1];
    /* Fast path 1: both SMI */
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        int64_t ia = cvm_as_smi(a);
        int64_t ib = cvm_as_smi(b);
        switch (cmp_op) {
        case CVM_CMP_LT:  return cvm_from_bool(ia < ib);
        case CVM_CMP_LTE: return cvm_from_bool(ia <= ib);
        case CVM_CMP_EQ:  return cvm_from_bool(ia == ib);
        case CVM_CMP_NEQ: return cvm_from_bool(ia != ib);
        case CVM_CMP_GT:  return cvm_from_bool(ia > ib);
        case CVM_CMP_GTE: return cvm_from_bool(ia >= ib);
        default: break;
        }
    }
    /* Fast path 2: SMI/float numeric pair */
    double da = 0.0, db = 0.0;
    if (op_as_double(a, &da) && op_as_double(b, &db)) {
        switch (cmp_op) {
        case CVM_CMP_LT:  return cvm_from_bool(da < db);
        case CVM_CMP_LTE: return cvm_from_bool(da <= db);
        case CVM_CMP_EQ:  return cvm_from_bool(da == db);
        case CVM_CMP_NEQ: return cvm_from_bool(da != db);
        case CVM_CMP_GT:  return cvm_from_bool(da > db);
        case CVM_CMP_GTE: return cvm_from_bool(da >= db);
        default: break;
        }
    }
    return cvm_vm_compare(vm, a, b, cmp_op);
}

static CvmValue op_lt(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; return op_cmp_impl(vm, args, argc, CVM_CMP_LT, "lt");
}
static CvmValue op_le(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; return op_cmp_impl(vm, args, argc, CVM_CMP_LTE, "le");
}
static CvmValue op_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; return op_cmp_impl(vm, args, argc, CVM_CMP_EQ, "eq");
}
static CvmValue op_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; return op_cmp_impl(vm, args, argc, CVM_CMP_NEQ, "ne");
}
static CvmValue op_ge(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; return op_cmp_impl(vm, args, argc, CVM_CMP_GTE, "ge");
}
static CvmValue op_gt(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; return op_cmp_impl(vm, args, argc, CVM_CMP_GT, "gt");
}

/* ---------------- arithmetic & unary ---------------- */

static bool op_expect_argc(CvmVM *vm, const char *name, uint32_t argc, uint32_t want) {
    if (CVM_UNLIKELY(argc != want)) {
        char buf[96];
        snprintf(buf, sizeof(buf), "%s expected %u argument%s, got %u",
                 name, want, want == 1 ? "" : "s", argc);
        cvm_set_exception(vm, "TypeError", buf);
        return false;
    }
    return true;
}

static CvmValue op_add(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "add", argc, 2)) return CVM_UNBOUND;
    return cvm_vm_binop(vm, CVM_OP_BINARY_ADD, args[0], args[1]);
}
static CvmValue op_inplace_common(CvmVM *vm, const CvmValue *args, uint32_t argc,
                                  const char *iname, const char *dunder,
                                  uint8_t opcode);

__attribute__((noinline))
static CvmValue op_iadd(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "iadd", argc, 2)) return CVM_UNBOUND;
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_LIST) {
        CvmList *lst = (CvmList *)cvm_as_obj(args[0]);
        if (!cvm_list_extend_iter(vm, lst, args[1])) return CVM_UNBOUND;
        cvm_incref(args[0]);
        return args[0];
    }
    return op_inplace_common(vm, args, argc, "iadd", "__iadd__", CVM_OP_BINARY_ADD);
}
static CvmValue op_sub(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "sub", argc, 2)) return CVM_UNBOUND;
    return cvm_vm_binop(vm, CVM_OP_BINARY_SUB, args[0], args[1]);
}
static CvmValue op_mul(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "mul", argc, 2)) return CVM_UNBOUND;
    return cvm_vm_binop(vm, CVM_OP_BINARY_MUL, args[0], args[1]);
}
__attribute__((noinline))
static CvmValue op_matmul(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "matmul", argc, 2)) return CVM_UNBOUND;
    return cvm_vm_binop(vm, CVM_OP_BINARY_MATMUL, args[0], args[1]);
}

__attribute__((noinline))
static CvmValue op_inplace_common(CvmVM *vm, const CvmValue *args, uint32_t argc,
                                  const char *iname, const char *dunder,
                                  uint8_t opcode) {
    if (!op_expect_argc(vm, iname, argc, 2)) return CVM_UNBOUND;
    CvmValue k = cvm_string_new_ascii(vm, dunder, (uint32_t)strlen(dunder));
    CvmValue fn = cvm_getattr(vm, args[0], k);
    cvm_decref(vm, k);
    if (fn != CVM_UNBOUND) {
        CvmValue r = cvm_call_value(vm, fn, &args[1], 1, NULL);
        cvm_decref(vm, fn);
        if (r == CVM_UNBOUND && vm->exc_pending) return CVM_UNBOUND;
        if (r != CVM_NOT_IMPL) return r;
    } else if (vm->exc_pending) {
        cvm_clear_exception(vm);
    }
    return cvm_vm_binop(vm, opcode, args[0], args[1]);
}

#define OP_INPLACE_FN(name, dunder, opcode) \
    __attribute__((noinline)) \
    static CvmValue op_##name(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { \
        (void)kw; \
        return op_inplace_common(vm, args, argc, #name, dunder, opcode); \
    }

OP_INPLACE_FN(isub, "__isub__", CVM_OP_BINARY_SUB)
OP_INPLACE_FN(imul, "__imul__", CVM_OP_BINARY_MUL)
OP_INPLACE_FN(imatmul, "__imatmul__", CVM_OP_BINARY_MATMUL)
OP_INPLACE_FN(itruediv, "__itruediv__", CVM_OP_BINARY_TRUE_DIV)
OP_INPLACE_FN(ifloordiv, "__ifloordiv__", CVM_OP_BINARY_FLOOR_DIV)
OP_INPLACE_FN(imod, "__imod__", CVM_OP_BINARY_MOD)
OP_INPLACE_FN(ipow, "__ipow__", CVM_OP_BINARY_POW)
OP_INPLACE_FN(ilshift, "__ilshift__", CVM_OP_BINARY_LSHIFT)
OP_INPLACE_FN(irshift, "__irshift__", CVM_OP_BINARY_RSHIFT)
OP_INPLACE_FN(iand, "__iand__", CVM_OP_BINARY_AND)
OP_INPLACE_FN(ixor, "__ixor__", CVM_OP_BINARY_XOR)
OP_INPLACE_FN(ior, "__ior__", CVM_OP_BINARY_OR)
static CvmValue op_truediv(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "truediv", argc, 2)) return CVM_UNBOUND;
    return cvm_vm_binop(vm, CVM_OP_BINARY_TRUE_DIV, args[0], args[1]);
}
static CvmValue op_floordiv(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "floordiv", argc, 2)) return CVM_UNBOUND;
    return cvm_vm_binop(vm, CVM_OP_BINARY_FLOOR_DIV, args[0], args[1]);
}
static CvmValue op_mod(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "mod", argc, 2)) return CVM_UNBOUND;
    return cvm_vm_binop(vm, CVM_OP_BINARY_MOD, args[0], args[1]);
}
static CvmValue op_pow(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "pow", argc, 2)) return CVM_UNBOUND;
    return cvm_vm_binop(vm, CVM_OP_BINARY_POW, args[0], args[1]);
}
static CvmValue op_and(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "and_", argc, 2)) return CVM_UNBOUND;
    return cvm_vm_binop(vm, CVM_OP_BINARY_AND, args[0], args[1]);
}
static CvmValue op_or(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "or_", argc, 2)) return CVM_UNBOUND;
    return cvm_vm_binop(vm, CVM_OP_BINARY_OR, args[0], args[1]);
}
static CvmValue op_xor(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "xor", argc, 2)) return CVM_UNBOUND;
    return cvm_vm_binop(vm, CVM_OP_BINARY_XOR, args[0], args[1]);
}
static CvmValue op_lshift(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "lshift", argc, 2)) return CVM_UNBOUND;
    return cvm_vm_binop(vm, CVM_OP_BINARY_LSHIFT, args[0], args[1]);
}
static CvmValue op_rshift(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "rshift", argc, 2)) return CVM_UNBOUND;
    return cvm_vm_binop(vm, CVM_OP_BINARY_RSHIFT, args[0], args[1]);
}

static CvmValue op_neg(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "neg", argc, 1)) return CVM_UNBOUND;
    return cvm_vm_unary(vm, CVM_OP_UNARY_NEGATIVE, args[0]);
}
static CvmValue op_pos(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "pos", argc, 1)) return CVM_UNBOUND;
    return cvm_vm_unary(vm, CVM_OP_UNARY_POSITIVE, args[0]);
}
static CvmValue op_invert(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "invert", argc, 1)) return CVM_UNBOUND;
    return cvm_vm_unary(vm, CVM_OP_UNARY_INVERT, args[0]);
}
static CvmValue op_abs(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "abs", argc, 1)) return CVM_UNBOUND;
    CvmValue v = args[0];
    if (cvm_is_smi(v)) {
        int64_t n = cvm_as_smi(v);
        return cvm_int_from_i64(vm, n < 0 ? -n : n);
    }
    if (v == CVM_TRUE) return cvm_from_smi(1);
    if (v == CVM_FALSE) return cvm_from_smi(0);
    if (cvm_is_obj(v)) {
        CvmObjHeader *h = cvm_as_obj(v);
        if (h->kind == CVM_OBJ_FLOAT) {
            return cvm_float_new(vm, fabs(((CvmFloat *)h)->val));
        }
        if (h->kind == CVM_OBJ_INT64) {
            int64_t n = ((CvmInt64 *)h)->val;
            if (n == INT64_MIN) return cvm_vm_unary(vm, CVM_OP_UNARY_NEGATIVE, v);
            return cvm_int_from_i64(vm, n < 0 ? -n : n);
        }
        if (h->kind == CVM_OBJ_BIGINT) {
            CvmBigInt *bi = (CvmBigInt *)h;
            if (bi->hdr.aux == 0) { cvm_incref(v); return v; }
            return cvm_vm_unary(vm, CVM_OP_UNARY_NEGATIVE, v);
        }
    }
    CvmValue k = cvm_string_new_ascii(vm, "__abs__", 7);
    CvmValue m = cvm_getattr(vm, v, k);
    cvm_decref(vm, k);
    if (m == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue r = cvm_call_value(vm, m, NULL, 0, NULL);
    cvm_decref(vm, m);
    return r;
}

static CvmValue op_not(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "not_", argc, 1)) return CVM_UNBOUND;
    bool t = cvm_vm_truthy(vm, args[0]);
    if (vm->exc_pending) return CVM_UNBOUND;
    return cvm_from_bool(!t);
}

static CvmValue op_truth(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "truth", argc, 1)) return CVM_UNBOUND;
    bool t = cvm_vm_truthy(vm, args[0]);
    if (vm->exc_pending) return CVM_UNBOUND;
    return cvm_from_bool(t);
}

static CvmValue op_is(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "is_", argc, 2)) return CVM_UNBOUND;
    return cvm_from_bool(args[0] == args[1]);
}

static CvmValue op_is_not(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "is_not", argc, 2)) return CVM_UNBOUND;
    return cvm_from_bool(args[0] != args[1]);
}

static CvmValue op_contains(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "contains", argc, 2)) return CVM_UNBOUND;
    bool err = false;
    bool found = cvm_val_contains(vm, args[0], args[1], &err);
    if (err || vm->exc_pending) return CVM_UNBOUND;
    return cvm_from_bool(found);
}

static CvmValue op_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "getitem", argc, 2)) return CVM_UNBOUND;
    return cvm_vm_subscr_get(vm, args[0], args[1]);
}

static CvmValue op_setitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "setitem", argc, 3)) return CVM_UNBOUND;
    if (!cvm_vm_subscr_set(vm, args[0], args[1], args[2])) return CVM_UNBOUND;
    return CVM_NONE;
}

static CvmValue op_delitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "delitem", argc, 2)) return CVM_UNBOUND;
    if (!cvm_vm_subscr_del(vm, args[0], args[1])) return CVM_UNBOUND;
    return CVM_NONE;
}

static CvmValue op_index(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!op_expect_argc(vm, "index", argc, 1)) return CVM_UNBOUND;
    CvmValue v = args[0];
    if (cvm_is_smi(v)) return v;
    if (v == CVM_TRUE) return cvm_from_smi(1);
    if (v == CVM_FALSE) return cvm_from_smi(0);
    if (cvm_is_obj(v)) {
        CvmObjHeader *h = cvm_as_obj(v);
        if (h->kind == CVM_OBJ_INT64 || h->kind == CVM_OBJ_BIGINT) {
            cvm_incref(v);
            return v;
        }
        if (h->kind == CVM_OBJ_INSTANCE) {
            CvmInstance *inst = (CvmInstance *)h;
            if (cvm_type_is_subclass(inst->type, vm->type_int) && inst->base_val != CVM_UNBOUND) {
                cvm_incref(inst->base_val);
                return inst->base_val;
            }
            CvmValue k = cvm_string_new_ascii(vm, "__index__", 9);
            CvmValue fn = cvm_type_lookup_mro(inst->type, k);
            cvm_decref(vm, k);
            if (fn != CVM_UNBOUND) {
                CvmValue call_args[1] = { v };
                CvmValue res = cvm_call_value(vm, fn, call_args, 1, NULL);
                if (res == CVM_UNBOUND) return CVM_UNBOUND;
                if (!cvm_is_int_like(res)) {
                    cvm_decref(vm, res);
                    cvm_set_exception(vm, "TypeError", "__index__ returned non-int");
                    return CVM_UNBOUND;
                }
                return res;
            }
        }
    }
    cvm_set_exception(vm, "TypeError", "object cannot be interpreted as an integer");
    return CVM_UNBOUND;
}

static CvmValue op_length_hint(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || argc > 2) {
        cvm_set_exception(vm, "TypeError", "length_hint expected 1 or 2 arguments");
        return CVM_UNBOUND;
    }
    int64_t def = 0;
    if (argc == 2) {
        if (!cvm_val_as_i64(args[1], &def)) {
            cvm_set_exception(vm, "TypeError", "default must be an integer");
            return CVM_UNBOUND;
        }
    }
    if (cvm_is_obj(args[0])) {
        CvmValue k = cvm_string_new_ascii(vm, "__length_hint__", 15);
        CvmValue fn = cvm_getattr(vm, args[0], k);
        cvm_decref(vm, k);
        if (fn == CVM_UNBOUND) {
            if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") == 0) {
                cvm_clear_exception(vm);
            } else if (vm->exc_pending) {
                return CVM_UNBOUND;
            }
        } else if (fn != CVM_NONE) {
            CvmValue r = cvm_call_value(vm, fn, NULL, 0, NULL);
            cvm_decref(vm, fn);
            if (r == CVM_UNBOUND) return CVM_UNBOUND;
            int64_t hint = 0;
            if (!cvm_val_as_i64(r, &hint)) {
                cvm_decref(vm, r);
                cvm_set_exception(vm, "TypeError", "__length_hint__ must return an integer");
                return CVM_UNBOUND;
            }
            cvm_decref(vm, r);
            if (hint < 0) {
                cvm_set_exception(vm, "ValueError", "__length_hint__() should return >= 0");
                return CVM_UNBOUND;
            }
            return cvm_int_from_i64(vm, hint);
        } else {
            cvm_decref(vm, fn);
        }
    }
    int64_t n = cvm_val_len(vm, args[0]);
    if (n >= 0) return cvm_int_from_i64(vm, n);
    if (vm->exc_pending) cvm_clear_exception(vm);
    return cvm_int_from_i64(vm, def);
}

/* ---------------- attrgetter ---------------- */

static CvmValue attrgetter_resolve_one(CvmVM *vm, CvmValue obj, CvmValue attr_str) {
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    if (!cvm_str_view(attr_str, tmp, &p, &len)) {
        cvm_set_exception(vm, "TypeError", "attribute name must be a string");
        return CVM_UNBOUND;
    }
    const char *dot = (len > 0) ? (const char *)memchr(p, '.', len) : NULL;
    if (dot == NULL) {
        return cvm_getattr(vm, obj, attr_str);
    }
    CvmValue cur = obj;
    cvm_incref(cur);
    uint32_t start = 0;
    while (start <= len) {
        const char *next = (start < len) ? (const char *)memchr(p + start, '.', len - start) : NULL;
        uint32_t part_len = (next != NULL) ? (uint32_t)(next - (p + start)) : (len - start);
        CvmValue part = cvm_string_new(vm, p + start, part_len);
        CvmValue nv = cvm_getattr(vm, cur, part);
        cvm_decref(vm, part);
        cvm_decref(vm, cur);
        if (nv == CVM_UNBOUND) return CVM_UNBOUND;
        cur = nv;
        if (next == NULL) break;
        start = (uint32_t)(next - p) + 1U;
    }
    return cur;
}

static CvmValue attrgetter_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (kw != NULL && kw->count > 0) {
        cvm_set_exception(vm, "TypeError", "attrgetter() takes no keyword arguments");
        return CVM_UNBOUND;
    }
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "attrgetter expected 1 argument, got 0");
        return CVM_UNBOUND;
    }
    for (uint32_t i = 0; i < argc; i++) {
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        if (!cvm_str_view(args[i], tmp, &p, &l)) {
            cvm_set_exception(vm, "TypeError", "attribute name must be a string");
            return CVM_UNBOUND;
        }
    }
    CvmType *tp = (CvmType *)cvm_as_obj(cls);
    CvmInstance *inst = cvm_instance_new(vm, tp);
    if (argc == 1) {
        cvm_incref(args[0]);
        inst->base_val = args[0];
    } else {
        CvmTuple *t = cvm_tuple_new(vm, argc);
        for (uint32_t i = 0; i < argc; i++) {
            cvm_incref(args[i]);
            t->items[i] = args[i];
        }
        cvm_tuple_finalize_gc(vm, t);
        inst->base_val = cvm_from_obj(t);
    }
    return cvm_from_obj(inst);
}

static CvmValue attrgetter_call(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (kw != NULL && kw->count > 0) {
        cvm_set_exception(vm, "TypeError", "attrgetter() takes no keyword arguments");
        return CVM_UNBOUND;
    }
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "attrgetter expected 1 argument");
        return CVM_UNBOUND;
    }
    CvmInstance *self = (CvmInstance *)cvm_as_obj(args[0]);
    CvmValue obj = args[1];
    CvmValue cfg = self->base_val;
    if (!cvm_is_obj(cfg) || cvm_as_obj(cfg)->kind != CVM_OBJ_TUPLE) {
        return attrgetter_resolve_one(vm, obj, cfg);
    }
    CvmTuple *attrs = (CvmTuple *)cvm_as_obj(cfg);
    uint32_t n = attrs->len;
    CvmTuple *out = cvm_tuple_new(vm, n);
    for (uint32_t i = 0; i < n; i++) {
        CvmValue v = attrgetter_resolve_one(vm, obj, attrs->items[i]);
        if (v == CVM_UNBOUND) {
            cvm_decref(vm, cvm_from_obj(out));
            return CVM_UNBOUND;
        }
        out->items[i] = v;
    }
    cvm_tuple_finalize_gc(vm, out);
    return cvm_from_obj(out);
}

/* ---------------- itemgetter ---------------- */

static CvmValue itemgetter_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (kw != NULL && kw->count > 0) {
        cvm_set_exception(vm, "TypeError", "itemgetter() takes no keyword arguments");
        return CVM_UNBOUND;
    }
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "itemgetter expected 1 argument, got 0");
        return CVM_UNBOUND;
    }
    CvmType *tp = (CvmType *)cvm_as_obj(cls);
    CvmInstance *inst = cvm_instance_new(vm, tp);
    /* Always wrap in a 1-or-N tuple so a single tuple key isn't confused with multi-key. */
    CvmTuple *t = cvm_tuple_new(vm, argc);
    for (uint32_t i = 0; i < argc; i++) {
        cvm_incref(args[i]);
        t->items[i] = args[i];
    }
    cvm_tuple_finalize_gc(vm, t);
    inst->base_val = cvm_from_obj(t);
    return cvm_from_obj(inst);
}

static CvmValue itemgetter_call(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (kw != NULL && kw->count > 0) {
        cvm_set_exception(vm, "TypeError", "itemgetter() takes no keyword arguments");
        return CVM_UNBOUND;
    }
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "itemgetter expected 1 argument");
        return CVM_UNBOUND;
    }
    CvmInstance *self = (CvmInstance *)cvm_as_obj(args[0]);
    CvmValue obj = args[1];
    CvmTuple *keys = (CvmTuple *)cvm_as_obj(self->base_val);
    uint32_t n = keys->len;
    if (n == 1) {
        return cvm_vm_subscr_get(vm, obj, keys->items[0]);
    }
    CvmTuple *out = cvm_tuple_new(vm, n);
    for (uint32_t i = 0; i < n; i++) {
        CvmValue v = cvm_vm_subscr_get(vm, obj, keys->items[i]);
        if (v == CVM_UNBOUND) {
            cvm_decref(vm, cvm_from_obj(out));
            return CVM_UNBOUND;
        }
        out->items[i] = v;
    }
    cvm_tuple_finalize_gc(vm, out);
    return cvm_from_obj(out);
}

/* ---------------- methodcaller ---------------- */

static CvmValue methodcaller_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "methodcaller needs at least one argument, the method name");
        return CVM_UNBOUND;
    }
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (!cvm_str_view(args[0], tmp, &p, &l)) {
        cvm_set_exception(vm, "TypeError", "method name must be a string");
        return CVM_UNBOUND;
    }
    CvmType *tp = (CvmType *)cvm_as_obj(cls);
    CvmInstance *inst = cvm_instance_new(vm, tp);
    /* base_val = (name, args_tuple, kwargs_dict_or_None) */
    CvmTuple *cfg = cvm_tuple_new(vm, 3);
    cvm_incref(args[0]);
    cfg->items[0] = args[0];
    CvmTuple *call_args = cvm_tuple_new(vm, (argc - 1U));
    for (uint32_t i = 1; i < argc; i++) {
        cvm_incref(args[i]);
        call_args->items[i - 1U] = args[i];
    }
    cvm_tuple_finalize_gc(vm, call_args);
    cfg->items[1] = cvm_from_obj(call_args);
    if (kw != NULL && kw->count > 0) {
        CvmDict *kw_copy = cvm_dict_new(vm, kw->count);
        for (uint32_t i = 0; i < kw->keys->dk_nentries; i++) {
            CvmValue k = kw->keys->dk_entries[i].key;
            if (k != CVM_UNBOUND) {
                CvmValue v = (kw->values != NULL) ? kw->values[i] : kw->keys->dk_entries[i].val;
                if (v != CVM_UNBOUND) cvm_dict_set(vm, kw_copy, k, v);
            }
        }
        cfg->items[2] = cvm_from_obj(kw_copy);
    } else {
        cfg->items[2] = CVM_NONE;
    }
    inst->base_val = cvm_from_obj(cfg);
    return cvm_from_obj(inst);
}

static CvmValue methodcaller_call(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (kw != NULL && kw->count > 0) {
        cvm_set_exception(vm, "TypeError", "methodcaller() takes no keyword arguments");
        return CVM_UNBOUND;
    }
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "methodcaller expected 1 argument");
        return CVM_UNBOUND;
    }
    CvmInstance *self = (CvmInstance *)cvm_as_obj(args[0]);
    CvmTuple *cfg = (CvmTuple *)cvm_as_obj(self->base_val);
    CvmValue meth = cvm_getattr(vm, args[1], cfg->items[0]);
    if (meth == CVM_UNBOUND) return CVM_UNBOUND;
    CvmTuple *call_args = (CvmTuple *)cvm_as_obj(cfg->items[1]);
    CvmDict *call_kw = (cfg->items[2] != CVM_NONE) ? (CvmDict *)cvm_as_obj(cfg->items[2]) : NULL;
    CvmValue res = cvm_call_value(vm, meth, call_args->items, call_args->len, call_kw);
    cvm_decref(vm, meth);
    return res;
}

/* ---------------- module construction ---------------- */

static void op_reg_fn(CvmVM *vm, CvmDict *d, const char *name, CvmNativeFn fn) {
    CvmValue kv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, fn, kv);
    bf->module = cvm_string_new(vm, "_operator", 9);
    cvm_dict_set(vm, d, kv, cvm_from_obj(bf));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, kv);
}

static void op_reg_alias(CvmVM *vm, CvmDict *d, const char *alias, const char *target) {
    CvmValue tk = cvm_string_new(vm, target, (uint32_t)strlen(target));
    CvmValue tv = CVM_UNBOUND;
    if (cvm_dict_get(d, tk, &tv)) {
        CvmValue ak = cvm_string_new(vm, alias, (uint32_t)strlen(alias));
        cvm_dict_set(vm, d, ak, tv);
        cvm_decref(vm, ak);
    }
    cvm_decref(vm, tk);
}

static CvmType *op_make_callable_type(CvmVM *vm, const char *name,
                                      CvmCallFn ctor, CvmNativeFn call_fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmTuple *bases = cvm_tuple_new(vm, 1);
    cvm_incref(cvm_from_obj(vm->type_object));
    bases->items[0] = cvm_from_obj(vm->type_object);
    CvmType *t = cvm_type_new(vm, nv, bases, NULL, vm->type_type, 0);
    cvm_decref(vm, nv);
    cvm_decref(vm, cvm_from_obj(bases));
    if (t == NULL) return NULL;
    t->tp_call = ctor;
    CvmValue ck = cvm_string_new_ascii(vm, "__call__", 8);
    CvmMethodDescr *md = cvm_method_descr_new(vm, call_fn, ck, t);
    cvm_dict_set(vm, t->dict, ck, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, ck);
    return t;
}

CvmValue cvm_operator_module_new(CvmVM *vm, const char *mod_name) {
    CvmValue name = cvm_string_new(vm, mod_name, (uint32_t)strlen(mod_name));
    CvmModule *mod = cvm_module_new(vm, name);
    CvmDict *d = mod->dict;

    op_reg_fn(vm, d, "lt", op_lt);
    op_reg_fn(vm, d, "le", op_le);
    op_reg_fn(vm, d, "eq", op_eq);
    op_reg_fn(vm, d, "ne", op_ne);
    op_reg_fn(vm, d, "ge", op_ge);
    op_reg_fn(vm, d, "gt", op_gt);
    op_reg_fn(vm, d, "add", op_add);
    op_reg_fn(vm, d, "iadd", op_iadd);
    op_reg_fn(vm, d, "sub", op_sub);
    op_reg_fn(vm, d, "isub", op_isub);
    op_reg_fn(vm, d, "mul", op_mul);
    op_reg_fn(vm, d, "imul", op_imul);
    op_reg_fn(vm, d, "matmul", op_matmul);
    op_reg_fn(vm, d, "imatmul", op_imatmul);
    op_reg_fn(vm, d, "truediv", op_truediv);
    op_reg_fn(vm, d, "itruediv", op_itruediv);
    op_reg_fn(vm, d, "floordiv", op_floordiv);
    op_reg_fn(vm, d, "ifloordiv", op_ifloordiv);
    op_reg_fn(vm, d, "mod", op_mod);
    op_reg_fn(vm, d, "imod", op_imod);
    op_reg_fn(vm, d, "pow", op_pow);
    op_reg_fn(vm, d, "ipow", op_ipow);
    op_reg_fn(vm, d, "and_", op_and);
    op_reg_fn(vm, d, "iand", op_iand);
    op_reg_fn(vm, d, "or_", op_or);
    op_reg_fn(vm, d, "ior", op_ior);
    op_reg_fn(vm, d, "xor", op_xor);
    op_reg_fn(vm, d, "ixor", op_ixor);
    op_reg_fn(vm, d, "lshift", op_lshift);
    op_reg_fn(vm, d, "ilshift", op_ilshift);
    op_reg_fn(vm, d, "rshift", op_rshift);
    op_reg_fn(vm, d, "irshift", op_irshift);
    op_reg_fn(vm, d, "neg", op_neg);
    op_reg_fn(vm, d, "pos", op_pos);
    op_reg_fn(vm, d, "inv", op_invert);
    op_reg_fn(vm, d, "invert", op_invert);
    op_reg_fn(vm, d, "abs", op_abs);
    op_reg_fn(vm, d, "not_", op_not);
    op_reg_fn(vm, d, "truth", op_truth);
    op_reg_fn(vm, d, "is_", op_is);
    op_reg_fn(vm, d, "is_not", op_is_not);
    op_reg_fn(vm, d, "contains", op_contains);
    op_reg_fn(vm, d, "getitem", op_getitem);
    op_reg_fn(vm, d, "setitem", op_setitem);
    op_reg_fn(vm, d, "delitem", op_delitem);
    op_reg_fn(vm, d, "index", op_index);
    op_reg_fn(vm, d, "concat", op_add);
    op_reg_fn(vm, d, "iconcat", op_iadd);
    op_reg_fn(vm, d, "length_hint", op_length_hint);

    /* Dunder aliases matching CPython operator / _operator */
    op_reg_alias(vm, d, "__lt__", "lt");
    op_reg_alias(vm, d, "__le__", "le");
    op_reg_alias(vm, d, "__eq__", "eq");
    op_reg_alias(vm, d, "__ne__", "ne");
    op_reg_alias(vm, d, "__ge__", "ge");
    op_reg_alias(vm, d, "__gt__", "gt");
    op_reg_alias(vm, d, "__add__", "add");
    op_reg_alias(vm, d, "__iadd__", "iadd");
    op_reg_alias(vm, d, "__sub__", "sub");
    op_reg_alias(vm, d, "__sub__", "sub");
    op_reg_alias(vm, d, "__isub__", "isub");
    op_reg_alias(vm, d, "__mul__", "mul");
    op_reg_alias(vm, d, "__imul__", "imul");
    op_reg_alias(vm, d, "__matmul__", "matmul");
    op_reg_alias(vm, d, "__imatmul__", "imatmul");
    op_reg_alias(vm, d, "__truediv__", "truediv");
    op_reg_alias(vm, d, "__itruediv__", "itruediv");
    op_reg_alias(vm, d, "__floordiv__", "floordiv");
    op_reg_alias(vm, d, "__ifloordiv__", "ifloordiv");
    op_reg_alias(vm, d, "__mod__", "mod");
    op_reg_alias(vm, d, "__imod__", "imod");
    op_reg_alias(vm, d, "__pow__", "pow");
    op_reg_alias(vm, d, "__ipow__", "ipow");
    op_reg_alias(vm, d, "__and__", "and_");
    op_reg_alias(vm, d, "__iand__", "iand");
    op_reg_alias(vm, d, "__or__", "or_");
    op_reg_alias(vm, d, "__ior__", "ior");
    op_reg_alias(vm, d, "__xor__", "xor");
    op_reg_alias(vm, d, "__ixor__", "ixor");
    op_reg_alias(vm, d, "__lshift__", "lshift");
    op_reg_alias(vm, d, "__ilshift__", "ilshift");
    op_reg_alias(vm, d, "__rshift__", "rshift");
    op_reg_alias(vm, d, "__irshift__", "irshift");
    op_reg_alias(vm, d, "__neg__", "neg");
    op_reg_alias(vm, d, "__pos__", "pos");
    op_reg_alias(vm, d, "__inv__", "invert");
    op_reg_alias(vm, d, "__invert__", "invert");
    op_reg_alias(vm, d, "__abs__", "abs");
    op_reg_alias(vm, d, "__not__", "not_");
    op_reg_alias(vm, d, "__contains__", "contains");
    op_reg_alias(vm, d, "__getitem__", "getitem");
    op_reg_alias(vm, d, "__setitem__", "setitem");
    op_reg_alias(vm, d, "__delitem__", "delitem");
    op_reg_alias(vm, d, "__index__", "index");
    op_reg_alias(vm, d, "__concat__", "concat");
    op_reg_alias(vm, d, "__iconcat__", "iconcat");

    /* Native C callable factories */
    CvmType *ag = op_make_callable_type(vm, "attrgetter", attrgetter_ctor, attrgetter_call);
    if (ag != NULL) {
        CvmValue k = cvm_string_new_ascii(vm, "attrgetter", 10);
        cvm_dict_set(vm, d, k, cvm_from_obj(ag));
        cvm_decref(vm, k);
        cvm_decref(vm, cvm_from_obj(ag));
    }
    CvmType *ig = op_make_callable_type(vm, "itemgetter", itemgetter_ctor, itemgetter_call);
    if (ig != NULL) {
        CvmValue k = cvm_string_new_ascii(vm, "itemgetter", 10);
        cvm_dict_set(vm, d, k, cvm_from_obj(ig));
        cvm_decref(vm, k);
        cvm_decref(vm, cvm_from_obj(ig));
    }
    CvmType *mc = op_make_callable_type(vm, "methodcaller", methodcaller_ctor, methodcaller_call);
    if (mc != NULL) {
        CvmValue k = cvm_string_new_ascii(vm, "methodcaller", 12);
        cvm_dict_set(vm, d, k, cvm_from_obj(mc));
        cvm_decref(vm, k);
        cvm_decref(vm, cvm_from_obj(mc));
    }

    cvm_decref(vm, name);
    return cvm_from_obj(mod);
}
