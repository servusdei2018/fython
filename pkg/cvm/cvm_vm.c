//go:build cvm && cgo

#include "cvm_vm.h"

#if __STDC_HOSTED__
#include <stdio.h>
#include <stdlib.h>
#endif

typedef CvmValue (*CvmOpHandler)(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                 CvmValue *locals, const CvmValue *consts, uint32_t inst);

static const CvmOpHandler cvm_dispatch_table[256];

#define CVM_DISPATCH_NEXT()                                                                \
    do {                                                                                   \
        uint32_t _next = *ip++;                                                            \
        [[clang::musttail]] return cvm_dispatch_table[_next >> 24](vm, ip, sp, locals,     \
                                                                   consts, _next);         \
    } while (0)

/* --- Cold out-of-line helpers (preserve_most prevents hot-path register spills) --- */

CVM_COLD_HELPER static CvmValue cvm_unwind_all(CvmVM *vm, CvmValue *sp, CvmValue *locals) {
    /* Decref any operand stack values above the current frame's locals. */
    uint32_t fp = vm->fp;
    if (fp > 0) {
        CvmValue *frame_base = locals + vm->frames[fp - 1].callee_num_locals;
        while (sp > frame_base) {
            cvm_decref(vm, *--sp);
        }
    }
    while (vm->fp > 0) {
        uint32_t idx = --vm->fp;
        CvmCallFrame *f = &vm->frames[idx];
        uint16_t nloc = f->callee_num_locals;
        for (uint16_t i = 0; i < nloc; i++) {
            cvm_decref(vm, locals[i]);
            locals[i] = CVM_UNBOUND;
        }
        /* Pop any caller stack items left between caller's locals and callee's locals. */
        if (idx > 0) {
            CvmValue *caller_locals = f->locals;
            CvmValue *caller_base = caller_locals + vm->frames[idx - 1].callee_num_locals;
            CvmValue *p = locals;
            while (p > caller_base) {
                cvm_decref(vm, *--p);
            }
            locals = caller_locals;
        }
    }
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static void cvm_handle_eval_breaker(CvmVM *vm) {
    vm->eval_breaker = 0;
}

CVM_COLD_HELPER static CvmValue cvm_add_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    int64_t ia = 0, ib = 0;
    if (cvm_val_as_i64(a, &ia) && cvm_val_as_i64(b, &ib)) {
        int64_t res = 0;
        if (!__builtin_add_overflow(ia, ib, &res)) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return cvm_int_from_i64(vm, res);
        }
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        cvm_set_exception(vm, "OverflowError", "int64 addition overflow");
        return CVM_UNBOUND;
    }
    if ((cvm_is_sstr(a) || (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_STRING)) &&
        (cvm_is_sstr(b) || (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_STRING))) {
        CvmValue r = cvm_string_concat(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT &&
        cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_FLOAT) {
        double r = ((CvmFloat *)cvm_as_obj(a))->val + ((CvmFloat *)cvm_as_obj(b))->val;
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return cvm_float_new(vm, r);
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for +");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_sub_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    int64_t ia = 0, ib = 0;
    if (cvm_val_as_i64(a, &ia) && cvm_val_as_i64(b, &ib)) {
        int64_t res = 0;
        if (!__builtin_sub_overflow(ia, ib, &res)) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return cvm_int_from_i64(vm, res);
        }
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        cvm_set_exception(vm, "OverflowError", "int64 subtraction overflow");
        return CVM_UNBOUND;
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for -");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_mul_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    int64_t ia = 0, ib = 0;
    if (cvm_val_as_i64(a, &ia) && cvm_val_as_i64(b, &ib)) {
        int64_t res = 0;
        if (!__builtin_mul_overflow(ia, ib, &res)) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return cvm_int_from_i64(vm, res);
        }
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        cvm_set_exception(vm, "OverflowError", "int64 multiplication overflow");
        return CVM_UNBOUND;
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for *");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_lshift_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    int64_t ia = 0, ib = 0;
    if (cvm_val_as_i64(a, &ia) && cvm_val_as_i64(b, &ib) && ib >= 0 && ib < 63) {
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return cvm_int_from_i64(vm, (int64_t)((uint64_t)ia << (uint64_t)ib));
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for <<");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_compare_slow(CvmVM *vm, CvmValue a, CvmValue b, uint8_t cmp_op) {
    bool res = false;
    if (cmp_op == CVM_CMP_IS) {
        res = (a == b);
    } else if (cmp_op == CVM_CMP_IS_NOT) {
        res = (a != b);
    } else if (cmp_op == CVM_CMP_EQ) {
        res = cvm_val_equal(a, b);
    } else if (cmp_op == CVM_CMP_NEQ) {
        res = !cvm_val_equal(a, b);
    } else {
        int64_t ia = 0, ib = 0;
        if (cvm_val_as_i64(a, &ia) && cvm_val_as_i64(b, &ib)) {
            switch ((CvmCompareOp)cmp_op) {
            case CVM_CMP_LT:  res = (ia < ib); break;
            case CVM_CMP_LTE: res = (ia <= ib); break;
            case CVM_CMP_GT:  res = (ia > ib); break;
            case CVM_CMP_GTE: res = (ia >= ib); break;
            default:          res = false; break;
            }
        } else {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            cvm_set_exception(vm, "TypeError", "unsupported comparison");
            return CVM_UNBOUND;
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    return cvm_from_bool(res);
}

CVM_COLD_HELPER static CvmValue cvm_subscr_slow(CvmVM *vm, CvmValue cont, CvmValue key) {
    if (cvm_is_obj(cont)) {
        CvmObjHeader *h = cvm_as_obj(cont);
        if (h->kind == CVM_OBJ_TUPLE) {
            int64_t idx = 0;
            if (cvm_val_as_i64(key, &idx)) {
                CvmTuple *t = (CvmTuple *)h;
                int64_t n = (int64_t)t->hdr.aux;
                if (idx < 0) idx += n;
                if (idx >= 0 && idx < n) {
                    CvmValue item = t->items[idx];
                    cvm_incref(item);
                    cvm_decref(vm, cont);
                    cvm_decref(vm, key);
                    return item;
                }
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                cvm_set_exception(vm, "IndexError", "tuple index out of range");
                return CVM_UNBOUND;
            }
        } else if (h->kind == CVM_OBJ_LIST) {
            int64_t idx = 0;
            if (cvm_val_as_i64(key, &idx)) {
                CvmList *lst = (CvmList *)h;
                int64_t n = (int64_t)lst->len;
                if (idx < 0) idx += n;
                if (idx >= 0 && idx < n) {
                    CvmValue item = lst->items[idx];
                    cvm_incref(item);
                    cvm_decref(vm, cont);
                    cvm_decref(vm, key);
                    return item;
                }
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                cvm_set_exception(vm, "IndexError", "list index out of range");
                return CVM_UNBOUND;
            }
        } else if (h->kind == CVM_OBJ_DICT) {
            CvmValue val = CVM_UNBOUND;
            if (cvm_dict_get((CvmDict *)h, key, &val)) {
                cvm_incref(val);
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                return val;
            }
            cvm_decref(vm, cont);
            cvm_decref(vm, key);
            cvm_set_exception(vm, "KeyError", "key not found");
            return CVM_UNBOUND;
        }
    }
    cvm_decref(vm, cont);
    cvm_decref(vm, key);
    cvm_set_exception(vm, "TypeError", "object is not subscriptable");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static bool cvm_store_subscr_slow(CvmVM *vm, CvmValue val, CvmValue cont, CvmValue key) {
    if (cvm_is_obj(cont)) {
        CvmObjHeader *h = cvm_as_obj(cont);
        if (h->kind == CVM_OBJ_LIST) {
            int64_t idx = 0;
            if (cvm_val_as_i64(key, &idx)) {
                CvmList *lst = (CvmList *)h;
                int64_t n = (int64_t)lst->len;
                if (idx < 0) idx += n;
                if (idx >= 0 && idx < n) {
                    CvmValue old = lst->items[idx];
                    lst->items[idx] = val; /* steals val */
                    cvm_decref(vm, old);
                    cvm_decref(vm, cont);
                    cvm_decref(vm, key);
                    return true;
                }
                cvm_decref(vm, val);
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                cvm_set_exception(vm, "IndexError", "list assignment index out of range");
                return false;
            }
        } else if (h->kind == CVM_OBJ_DICT) {
            cvm_dict_set(vm, (CvmDict *)h, key, val);
            cvm_decref(vm, val);
            cvm_decref(vm, cont);
            cvm_decref(vm, key);
            return true;
        }
    }
    cvm_decref(vm, val);
    cvm_decref(vm, cont);
    cvm_decref(vm, key);
    cvm_set_exception(vm, "TypeError", "object does not support item assignment");
    return false;
}

CVM_COLD_HELPER static CvmValue cvm_load_global_slow(CvmVM *vm, CvmValue name) {
    CvmValue val = CVM_UNBOUND;
    CvmDict *g = (vm->fp > 0) ? vm->frames[vm->fp - 1].globals : vm->globals;
    if (cvm_dict_get(g, name, &val) || cvm_dict_get(vm->builtins, name, &val)) {
        cvm_incref(val);
        return val;
    }
    cvm_set_exception(vm, "NameError", "name is not defined");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static void cvm_store_global_slow(CvmVM *vm, CvmValue name, CvmValue val) {
    CvmDict *g = (vm->fp > 0) ? vm->frames[vm->fp - 1].globals : vm->globals;
    cvm_dict_set(vm, g, name, val);
    cvm_decref(vm, val);
}

CVM_COLD_HELPER static CvmValue cvm_build_tuple_helper(CvmVM *vm, CvmValue *base, uint16_t n) {
    CvmTuple *t = cvm_tuple_new(vm, n);
    for (uint16_t i = 0; i < n; i++) {
        t->items[i] = base[i]; /* steals stack ownership */
    }
    return cvm_from_obj(t);
}

CVM_COLD_HELPER static CvmValue cvm_build_list_helper(CvmVM *vm, CvmValue *base, uint16_t n) {
    CvmList *lst = cvm_list_new(vm, n);
    for (uint16_t i = 0; i < n; i++) {
        lst->items[i] = base[i]; /* steals stack ownership */
    }
    lst->len = n;
    return cvm_from_obj(lst);
}

CVM_COLD_HELPER static CvmValue cvm_build_map_helper(CvmVM *vm, CvmValue *base, uint16_t pairs) {
    CvmDict *d = cvm_dict_new(vm, pairs * 2U + 4U);
    for (uint16_t i = 0; i < pairs; i++) {
        CvmValue k = base[i * 2U];
        CvmValue v = base[i * 2U + 1U];
        cvm_dict_set(vm, d, k, v);
        cvm_decref(vm, k);
        cvm_decref(vm, v);
    }
    return cvm_from_obj(d);
}

CVM_COLD_HELPER static CvmValue cvm_build_const_key_map_helper(CvmVM *vm, CvmValue *vals,
                                                               CvmValue keys_tup, uint16_t n) {
    CvmDict *d = cvm_dict_new(vm, n * 2U + 4U);
    if (cvm_is_obj(keys_tup) && cvm_as_obj(keys_tup)->kind == CVM_OBJ_TUPLE) {
        CvmTuple *kt = (CvmTuple *)cvm_as_obj(keys_tup);
        for (uint16_t i = 0; i < n && i < kt->hdr.aux; i++) {
            cvm_dict_set(vm, d, kt->items[i], vals[i]);
            cvm_decref(vm, vals[i]);
        }
    }
    cvm_decref(vm, keys_tup);
    return cvm_from_obj(d);
}

CVM_COLD_HELPER static CvmValue cvm_make_func_helper(CvmVM *vm, CvmValue code_val) {
    if (!cvm_is_obj(code_val) || cvm_as_obj(code_val)->kind != CVM_OBJ_CODE) {
        cvm_decref(vm, code_val);
        cvm_set_exception(vm, "TypeError", "MAKE_FUNCTION expects CodeObject");
        return CVM_UNBOUND;
    }
    CvmCodeObject *co = (CvmCodeObject *)cvm_as_obj(code_val);
    CvmDict *g = (vm->fp > 0) ? vm->frames[vm->fp - 1].globals : vm->globals;
    CvmFunc *fn = cvm_func_new(vm, co, g, co->name);
    cvm_decref(vm, code_val);
    return cvm_from_obj(fn);
}

CVM_COLD_HELPER static CvmValue cvm_invoke_go_helper(CvmVM *vm, CvmGoProxy *proxy,
                                                     CvmValue *args, uint32_t argc) {
    if (vm->go_invoke == NULL) {
        cvm_set_exception(vm, "RuntimeError", "Go FFI callback not configured");
        return CVM_UNBOUND;
    }
    CvmValue res = CVM_NONE;
    int rc = vm->go_invoke(vm->vm_id, proxy->handle_id, args, argc, &res);
    if (rc != 0) {
        if (!vm->exc_pending) {
            cvm_set_exception(vm, "RuntimeError", "Go callable failed");
        }
        return CVM_UNBOUND;
    }
    return res;
}

CVM_COLD_HELPER static CvmValue cvm_unimpl_opcode(CvmVM *vm, CvmValue *sp, CvmValue *locals, uint32_t inst) {
#if __STDC_HOSTED__
    char buf[64];
    snprintf(buf, sizeof(buf), "unimplemented opcode %u", (unsigned)(inst >> 24));
    cvm_set_exception(vm, "NotImplementedError", buf);
#else
    (void)inst;
    cvm_set_exception(vm, "NotImplementedError", "unimplemented opcode");
#endif
    return cvm_unwind_all(vm, sp, locals);
}

/* --- Hot opcode handlers (non-static for objdump inspection) --- */

CvmValue cvm_op_unimpl(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                       CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)ip;
    (void)consts;
    return cvm_unimpl_opcode(vm, sp, locals, inst);
}

CvmValue cvm_op_nop(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                    CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_load_const(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = consts[bx];
    cvm_incref(v);
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_load_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                          CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = locals[bx];
    cvm_incref(v);
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_load_fast_2(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t r1 = cvm_decode_argB(inst);
    uint8_t r2 = cvm_decode_argC(inst);
    CvmValue v1 = locals[r1];
    CvmValue v2 = locals[r2];
    cvm_incref(v1);
    cvm_incref(v2);
    sp[0] = v1;
    sp[1] = v2;
    sp += 2;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_load_fast_const(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t r1 = cvm_decode_argB(inst);
    uint8_t cidx = cvm_decode_argC(inst);
    CvmValue v1 = locals[r1];
    CvmValue v2 = consts[cidx];
    cvm_incref(v1);
    cvm_incref(v2);
    sp[0] = v1;
    sp[1] = v2;
    sp += 2;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_store_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = *--sp;
    CvmValue old = locals[bx];
    locals[bx] = v;
    cvm_decref(vm, old);
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_store_load_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t dst = cvm_decode_argB(inst);
    uint8_t src = cvm_decode_argC(inst);
    CvmValue v = sp[-1];
    CvmValue old = locals[dst];
    locals[dst] = v;
    cvm_decref(vm, old);
    CvmValue lv = locals[src];
    cvm_incref(lv);
    sp[-1] = lv;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_pop_top(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                        CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue v = *--sp;
    cvm_decref(vm, v);
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_pop_load_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue old = sp[-1];
    cvm_decref(vm, old);
    CvmValue v = locals[bx];
    cvm_incref(v);
    sp[-1] = v;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_dup_top(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                        CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue v = sp[-1];
    cvm_incref(v);
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_load_global(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = cvm_load_global_slow(vm, consts[bx]);
    if (CVM_UNLIKELY(v == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_store_global(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = *--sp;
    cvm_store_global_slow(vm, consts[bx], v);
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_binary_add(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        int64_t r = cvm_as_smi(a) + cvm_as_smi(b);
        if (CVM_LIKELY(cvm_smi_fits(r))) {
            sp[-1] = cvm_from_smi(r);
            CVM_DISPATCH_NEXT();
        }
    }
    CvmValue r = cvm_add_slow(vm, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_binary_sub(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        int64_t r = cvm_as_smi(a) - cvm_as_smi(b);
        if (CVM_LIKELY(cvm_smi_fits(r))) {
            sp[-1] = cvm_from_smi(r);
            CVM_DISPATCH_NEXT();
        }
    }
    CvmValue r = cvm_sub_slow(vm, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_binary_mul(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        int64_t r = 0;
        if (CVM_LIKELY(!__builtin_mul_overflow(cvm_as_smi(a), cvm_as_smi(b), &r) && cvm_smi_fits(r))) {
            sp[-1] = cvm_from_smi(r);
            CVM_DISPATCH_NEXT();
        }
    }
    CvmValue r = cvm_mul_slow(vm, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_binary_lshift(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    CvmValue r = cvm_lshift_slow(vm, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_unary_negative(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                               CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue a = sp[-1];
    if (CVM_LIKELY(cvm_is_smi(a))) {
        int64_t v = -cvm_as_smi(a);
        if (CVM_LIKELY(cvm_smi_fits(v))) {
            sp[-1] = cvm_from_smi(v);
            CVM_DISPATCH_NEXT();
        }
    }
    CvmValue r = cvm_sub_slow(vm, cvm_from_smi(0), a);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_unary_not(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                          CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue a = sp[-1];
    bool t = cvm_val_truthy(a);
    cvm_decref(vm, a);
    sp[-1] = cvm_from_bool(!t);
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_compare_lt(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        sp[-1] = cvm_from_bool(cvm_as_smi(a) < cvm_as_smi(b));
        CVM_DISPATCH_NEXT();
    }
    CvmValue r = cvm_compare_slow(vm, a, b, CVM_CMP_LT);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_compare_op(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t cmp_op = cvm_decode_argA(inst);
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b) && cmp_op <= CVM_CMP_GTE)) {
        int64_t ia = cvm_as_smi(a);
        int64_t ib = cvm_as_smi(b);
        bool res = false;
        switch ((CvmCompareOp)cmp_op) {
        case CVM_CMP_LT:  res = (ia < ib); break;
        case CVM_CMP_LTE: res = (ia <= ib); break;
        case CVM_CMP_EQ:  res = (ia == ib); break;
        case CVM_CMP_NEQ: res = (ia != ib); break;
        case CVM_CMP_GT:  res = (ia > ib); break;
        case CVM_CMP_GTE: res = (ia >= ib); break;
        default:          break;
        }
        sp[-1] = cvm_from_bool(res);
        CVM_DISPATCH_NEXT();
    }
    CvmValue r = cvm_compare_slow(vm, a, b, cmp_op);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_compare_jump_if_false(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                      CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t cmp_op = cvm_decode_argA(inst);
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp -= 2;
    bool res = false;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b) && cmp_op <= CVM_CMP_GTE)) {
        int64_t ia = cvm_as_smi(a);
        int64_t ib = cvm_as_smi(b);
        switch ((CvmCompareOp)cmp_op) {
        case CVM_CMP_LT:  res = (ia < ib); break;
        case CVM_CMP_LTE: res = (ia <= ib); break;
        case CVM_CMP_EQ:  res = (ia == ib); break;
        case CVM_CMP_NEQ: res = (ia != ib); break;
        case CVM_CMP_GT:  res = (ia > ib); break;
        case CVM_CMP_GTE: res = (ia >= ib); break;
        default:          break;
        }
    } else {
        CvmValue cv = cvm_compare_slow(vm, a, b, cmp_op);
        if (CVM_UNLIKELY(cv == CVM_UNBOUND && vm->exc_pending)) {
            return cvm_unwind_all(vm, sp, locals);
        }
        res = (cv == CVM_TRUE);
    }
    if (!res) {
        ip = vm->frames[vm->fp - 1].code->code + target;
    }
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_jump(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                     CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    const uint32_t *target_ip = vm->frames[vm->fp - 1].code->code + target;
    if (target_ip < ip) {
        if (CVM_UNLIKELY(vm->eval_breaker != 0)) {
            cvm_handle_eval_breaker(vm);
        }
    }
    ip = target_ip;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_jump_if_false(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue v = *--sp;
    bool truth = cvm_val_truthy(v);
    cvm_decref(vm, v);
    if (!truth) {
        ip = vm->frames[vm->fp - 1].code->code + target;
    }
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_jump_if_true(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue v = *--sp;
    bool truth = cvm_val_truthy(v);
    cvm_decref(vm, v);
    if (truth) {
        ip = vm->frames[vm->fp - 1].code->code + target;
    }
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_build_tuple(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t n = cvm_decode_argBx(inst);
    CvmValue *base = sp - n;
    CvmValue tup = cvm_build_tuple_helper(vm, base, n);
    base[0] = tup;
    sp = base + 1;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_build_list(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t n = cvm_decode_argBx(inst);
    CvmValue *base = sp - n;
    CvmValue lst = cvm_build_list_helper(vm, base, n);
    base[0] = lst;
    sp = base + 1;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_build_map(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                          CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t pairs = cvm_decode_argBx(inst);
    CvmValue *base = sp - ((size_t)pairs * 2U);
    CvmValue d = cvm_build_map_helper(vm, base, pairs);
    base[0] = d;
    sp = base + 1;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_build_const_key_map(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                    CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t n = cvm_decode_argBx(inst);
    CvmValue keys_tup = sp[-1];
    CvmValue *vals = sp - 1 - n;
    CvmValue d = cvm_build_const_key_map_helper(vm, vals, keys_tup, n);
    vals[0] = d;
    sp = vals + 1;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_binary_subscr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue key = sp[-1];
    CvmValue cont = sp[-2];
    sp--;
    CvmValue r = cvm_subscr_slow(vm, cont, key);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_store_subscr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue key = sp[-1];
    CvmValue cont = sp[-2];
    CvmValue val = sp[-3];
    sp -= 3;
    if (CVM_UNLIKELY(!cvm_store_subscr_slow(vm, val, cont, key))) {
        return cvm_unwind_all(vm, sp, locals);
    }
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_make_function(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue code_val = sp[-1];
    CvmValue fn = cvm_make_func_helper(vm, code_val);
    if (CVM_UNLIKELY(fn == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = fn;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_call(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                     CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t argc = cvm_decode_argA(inst);
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue *arg_base = sp - argc;
    CvmValue *ret_slot = arg_base - 1;
    CvmValue callee = *ret_slot;
    bool callee_on_stack = true;
    if (bx != CVM_CALL_FROM_STACK && bx < vm->frames[vm->fp - 1].code->consts_len) {
        callee = consts[bx];
        ret_slot = arg_base;
        callee_on_stack = false;
    }

    if (CVM_LIKELY(cvm_is_obj(callee))) {
        CvmObjHeader *h = cvm_as_obj(callee);
        if (CVM_LIKELY(h->kind == CVM_OBJ_FUNC)) {
            CvmFunc *fn = (CvmFunc *)h;
            const CvmCodeObject *target = fn->code;
            uint32_t fp = vm->fp;
            CvmValue *new_sp = arg_base + target->num_locals;
            if (CVM_LIKELY(fp < vm->max_frames && new_sp + target->max_stack <= vm->stack_limit)) {
                CvmCallFrame *f = &vm->frames[fp];
                f->ip = ip;
                f->code = target;
                f->locals = locals;
                f->consts = consts;
                f->globals = fn->globals;
                f->ret_slot = ret_slot;
                f->callee_num_locals = target->num_locals;
                vm->fp = fp + 1;

                /* Release stack-owned callee ref now that target frame is pinned. */
                if (callee_on_stack) {
                    cvm_decref(vm, callee);
                    *ret_slot = CVM_UNBOUND;
                }
#if defined(__clang__)
#pragma clang loop vectorize(disable) unroll(disable)
#endif
                for (uint16_t i = argc; i < target->num_locals; i++) {
                    arg_base[i] = CVM_UNBOUND;
                }
                locals = arg_base;
                sp = new_sp;
                ip = target->code;
                consts = target->consts;
                CVM_DISPATCH_NEXT();
            }
            cvm_set_exception(vm, "RecursionError", "maximum recursion depth exceeded");
            return cvm_unwind_all(vm, sp, locals);
        }
        if (h->kind == CVM_OBJ_GO_PROXY) {
            CvmValue res = cvm_invoke_go_helper(vm, (CvmGoProxy *)h, arg_base, argc);
            for (uint8_t i = 0; i < argc; i++) {
                cvm_decref(vm, arg_base[i]);
            }
            if (callee_on_stack) {
                cvm_decref(vm, callee);
            }
            if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
                return cvm_unwind_all(vm, ret_slot, locals);
            }
            *ret_slot = res;
            sp = ret_slot + 1;
            CVM_DISPATCH_NEXT();
        }
    }
    cvm_set_exception(vm, "TypeError", "object is not callable");
    return cvm_unwind_all(vm, sp, locals);
}

CvmValue cvm_op_return(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                       CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue ret = *--sp;
    uint32_t fp = --vm->fp;
    CvmCallFrame *f = &vm->frames[fp];
    uint16_t nloc = f->callee_num_locals;
    for (uint16_t i = 0; i < nloc; i++) {
        cvm_decref(vm, locals[i]);
        locals[i] = CVM_UNBOUND;
    }
    if (CVM_UNLIKELY(fp == 0)) {
        return ret;
    }
    CvmValue *ret_slot = f->ret_slot;
    *ret_slot = ret;
    sp = ret_slot + 1;
    ip = f->ip;
    locals = f->locals;
    consts = f->consts;
    CVM_DISPATCH_NEXT();
}

CvmValue cvm_op_return_const(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue ret = consts[bx];
    cvm_incref(ret);
    *sp++ = ret;
    [[clang::musttail]] return cvm_op_return(vm, ip, sp, locals, consts, inst);
}

CvmValue cvm_op_return_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue ret = locals[bx];
    cvm_incref(ret);
    *sp++ = ret;
    [[clang::musttail]] return cvm_op_return(vm, ip, sp, locals, consts, inst);
}

#if defined(__clang__)
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Winitializer-overrides"
#endif
static const CvmOpHandler cvm_dispatch_table[256] = {
    [0 ... 255]                    = cvm_op_unimpl,
    [CVM_OP_LOAD_CONST]            = cvm_op_load_const,
    [CVM_OP_LOAD_FAST]             = cvm_op_load_fast,
    [CVM_OP_STORE_FAST]            = cvm_op_store_fast,
    [CVM_OP_BINARY_ADD]            = cvm_op_binary_add,
    [CVM_OP_BINARY_SUB]            = cvm_op_binary_sub,
    [CVM_OP_BINARY_MUL]            = cvm_op_binary_mul,
    [CVM_OP_COMPARE_LT]            = cvm_op_compare_lt,
    [CVM_OP_JUMP_IF_FALSE]         = cvm_op_jump_if_false,
    [CVM_OP_JUMP]                  = cvm_op_jump,
    [CVM_OP_CALL]                  = cvm_op_call,
    [CVM_OP_RETURN]                = cvm_op_return,
    [CVM_OP_BINARY_SUBSCR]         = cvm_op_binary_subscr,
    [CVM_OP_STORE_SUBSCR]          = cvm_op_store_subscr,
    [CVM_OP_POP_TOP]               = cvm_op_pop_top,
    [CVM_OP_DUP_TOP]               = cvm_op_dup_top,
    [CVM_OP_LOAD_GLOBAL]           = cvm_op_load_global,
    [CVM_OP_STORE_GLOBAL]          = cvm_op_store_global,
    [CVM_OP_MAKE_FUNCTION]         = cvm_op_make_function,
    [CVM_OP_BUILD_LIST]            = cvm_op_build_list,
    [CVM_OP_BUILD_MAP]             = cvm_op_build_map,
    [CVM_OP_BUILD_TUPLE]           = cvm_op_build_tuple,
    [CVM_OP_COMPARE_OP]            = cvm_op_compare_op,
    [CVM_OP_UNARY_NEGATIVE]        = cvm_op_unary_negative,
    [CVM_OP_UNARY_NOT]             = cvm_op_unary_not,
    [CVM_OP_JUMP_IF_TRUE]          = cvm_op_jump_if_true,
    [CVM_OP_NOP]                   = cvm_op_nop,
    [CVM_OP_BINARY_LSHIFT]         = cvm_op_binary_lshift,
    [CVM_OP_LOAD_NAME]             = cvm_op_load_global,
    [CVM_OP_STORE_NAME]            = cvm_op_store_global,
    [CVM_OP_CALL_PY_EXACT_ARGS]    = cvm_op_call,
    [CVM_OP_COMPARE_JUMP_IF_FALSE] = cvm_op_compare_jump_if_false,
    [CVM_OP_RETURN_CONST]          = cvm_op_return_const,
    [CVM_OP_RETURN_FAST]           = cvm_op_return_fast,
    [CVM_OP_LOAD_FAST_CONST]       = cvm_op_load_fast_const,
    [CVM_OP_LOAD_FAST_2]           = cvm_op_load_fast_2,
    [CVM_OP_STORE_LOAD_FAST]       = cvm_op_store_load_fast,
    [CVM_OP_POP_LOAD_FAST]         = cvm_op_pop_load_fast,
    [CVM_OP_BUILD_CONST_KEY_MAP]   = cvm_op_build_const_key_map,
};
#if defined(__clang__)
#pragma clang diagnostic pop
#endif

CvmValue cvm_exec(CvmVM *vm, CvmCodeObject *entry) {
    cvm_clear_exception(vm);
    if (entry == NULL || entry->code_len == 0) {
        return CVM_NONE;
    }

    CvmValue *locals = vm->stack;
    for (uint16_t i = 0; i < entry->num_locals; i++) {
        locals[i] = CVM_UNBOUND;
    }

    vm->frames[0].ip = NULL;
    vm->frames[0].code = entry;
    vm->frames[0].locals = NULL;
    vm->frames[0].consts = NULL;
    vm->frames[0].globals = vm->globals;
    vm->frames[0].ret_slot = NULL;
    vm->frames[0].callee_num_locals = entry->num_locals;
    vm->fp = 1;

    const uint32_t *ip = entry->code;
    CvmValue *sp = locals + entry->num_locals;
    const CvmValue *consts = entry->consts;
    uint32_t first = *ip++;
    return cvm_dispatch_table[first >> 24](vm, ip, sp, locals, consts, first);
}
