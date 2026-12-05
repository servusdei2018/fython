//go:build cvm && cgo

#include "cvm_vm.h"

#if __STDC_HOSTED__
#include <stdio.h>
#include <stdlib.h>
#else
void *malloc(size_t);
void *calloc(size_t, size_t);
void free(void *);
int memcmp(const void *, const void *, size_t);
_Noreturn void abort(void);
#endif

#if defined(__clang__) && __has_attribute(preserve_none)
#define CVM_OP_CC __attribute__((preserve_none))
#else
#define CVM_OP_CC
#endif

typedef CvmValue (*CvmOpHandler)(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                 CvmValue *locals, const CvmValue *consts, uint32_t inst) CVM_OP_CC;

static const CvmOpHandler cvm_dispatch_table[256];

#define CVM_DISPATCH_NEXT()                                                                \
    do {                                                                                   \
        uint32_t _next = *ip++;                                                            \
        [[clang::musttail]] return cvm_dispatch_table[_next >> 24](vm, ip, sp, locals,     \
                                                                   consts, _next);         \
    } while (0)

#define CVM_DISPATCH_NEXT_SKIP_NOP()                                                       \
    do {                                                                                   \
        uint32_t _next = *ip++;                                                            \
        if (CVM_LIKELY((_next >> 24) == CVM_OP_NOP)) {                                     \
            _next = *ip++;                                                                 \
        }                                                                                  \
        [[clang::musttail]] return cvm_dispatch_table[_next >> 24](vm, ip, sp, locals,     \
                                                                   consts, _next);         \
    } while (0)

/* --- Cold out-of-line helpers (preserve_most prevents hot-path register spills) --- */

CVM_COLD_HELPER static void cvm_frame_free_cells(CvmVM *vm, CvmCallFrame *f) {
    if (f->cells_owned && f->cells != NULL) {
        CvmValue *cells = f->cells;
        uint16_t n = f->num_cells;
        f->cells = NULL;
        f->num_cells = 0;
        f->cells_owned = 0;
        for (uint16_t i = 0; i < n; i++) {
            if (cells[i] != CVM_UNBOUND) cvm_decref(vm, cells[i]);
        }
        free(cells);
    }
}

CVM_COLD_HELPER static CvmValue *cvm_frame_init_cells(CvmVM *vm, const CvmCodeObject *co,
                                                      CvmTuple *closure,
                                                      const CvmValue *frame_locals,
                                                      uint16_t *out_num_cells) {
    uint32_t nc = co->cellvars_len + co->freevars_len;
    if (nc == 0) {
        *out_num_cells = 0;
        return NULL;
    }
    CvmValue *cells = (CvmValue *)malloc((size_t)nc * sizeof(CvmValue));
    if (!cells) abort();
    for (uint32_t i = 0; i < co->cellvars_len; i++) {
        CvmValue init_v = CVM_UNBOUND;
        if (i < co->cell_param_indices_len && co->cell_param_indices[i] >= 0) {
            uint32_t pidx = (uint32_t)co->cell_param_indices[i];
            if (pidx < co->num_locals) {
                init_v = frame_locals[pidx];
            }
        }
        cells[i] = cvm_from_obj(cvm_cell_new(vm, init_v));
    }
    for (uint32_t i = 0; i < co->freevars_len; i++) {
        if (closure != NULL && i < closure->hdr.aux) {
            CvmValue c = closure->items[i];
            cvm_incref(c);
            cells[co->cellvars_len + i] = c;
        } else {
            cells[co->cellvars_len + i] = cvm_from_obj(cvm_cell_new(vm, CVM_UNBOUND));
        }
    }
    *out_num_cells = (uint16_t)nc;
    return cells;
}

CVM_COLD_HELPER static const CvmExcEntry *cvm_find_exc_handler(const CvmCodeObject *co, uint32_t pc) {
    if (co == NULL || co->exc_len == 0) return NULL;
    const CvmExcEntry *best = NULL;
    for (uint32_t i = 0; i < co->exc_len; i++) {
        const CvmExcEntry *e = &co->exc_table[i];
        if ((int32_t)pc >= e->start_ip && (int32_t)pc < e->end_ip) {
            if (best == NULL || (e->end_ip - e->start_ip) < (best->end_ip - best->start_ip)) {
                best = e;
            }
        }
    }
    return best;
}

CVM_OP_CC static CvmValue cvm_unwind_exception(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                     CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)consts;
    (void)inst;
    /* Ensure vm->exc_val is populated when an exception is pending. */
    if (vm->exc_val == CVM_UNBOUND && vm->exc_pending) {
        CvmType *tp = cvm_exc_type_by_name(vm, vm->exc_type);
        CvmException *e = cvm_exception_from_cstr(vm, tp, vm->exc_msg);
        vm->exc_val = cvm_from_obj(e);
    }

    const uint32_t *cur_ip = ip;
    CvmValue *cur_sp = sp;
    CvmValue *cur_locals = locals;

    while (vm->fp > 0) {
        uint32_t idx = vm->fp - 1;
        CvmCallFrame *f = &vm->frames[idx];
        const CvmCodeObject *co = f->code;
        uint32_t pc = 0;
        if (co != NULL && cur_ip != NULL && cur_ip > co->code) {
            pc = (uint32_t)((cur_ip - 1) - co->code);
        }

        if (vm->exc_val != CVM_UNBOUND && co != NULL) {
            cvm_exc_prepend_tb(vm, vm->exc_val, co, pc);
        }

        const CvmExcEntry *handler = cvm_find_exc_handler(co, pc);
        if (handler != NULL && vm->exc_val != CVM_UNBOUND) {
            CvmValue *frame_base = cur_locals + f->callee_num_locals;
            CvmValue *target_sp = frame_base + handler->target_stack_depth;
            while (cur_sp > target_sp) {
                cvm_decref(vm, *--cur_sp);
            }
            CvmValue exc_obj = vm->exc_val;
            vm->exc_val = CVM_UNBOUND;
            vm->exc_pending = false;
            vm->exc_type[0] = '\0';
            vm->exc_msg[0] = '\0';
            if (handler->push_lasti) {
                *cur_sp++ = cvm_from_smi((int64_t)pc);
            }
            *cur_sp++ = exc_obj; /* transfers ownership to stack */
            ip = co->code + handler->target_ip;
            sp = cur_sp;
            locals = cur_locals;
            consts = co->consts;
            CVM_DISPATCH_NEXT();
        }

        /* No handler in this frame: unwind operand stack, locals, and cells. */
        CvmValue *frame_base = cur_locals + f->callee_num_locals;
        while (cur_sp > frame_base) {
            cvm_decref(vm, *--cur_sp);
        }
        for (uint16_t i = 0; i < f->callee_num_locals; i++) {
            cvm_decref(vm, cur_locals[i]);
            cur_locals[i] = CVM_UNBOUND;
        }
        if (f->active_gen != NULL) {
            CvmGenerator *gen = f->active_gen;
            cvm_gen_release_frame_buf(vm, gen);
            gen->state = CVM_GEN_CLOSED;
        } else {
            cvm_frame_free_cells(vm, f);
        }

        bool stop = (f->stop_on_return != 0);
        const uint32_t *caller_ip = f->ip;
        CvmValue *caller_locals = f->locals;
        vm->fp = idx;

        if (stop) {
            return CVM_UNBOUND;
        }

        /* For caller frame, cur_sp is at cur_locals (which was arg_base or ret_slot).
         * Wait: caller's ret_slot may be below cur_locals (e.g. callee slot on stack).
         * Decref any caller stack values down to caller's frame_base only if needed;
         * actually caller's operand stack above caller's frame_base is between
         * caller_locals + caller->callee_num_locals and cur_locals. */
        cur_sp = cur_locals;
        cur_locals = caller_locals;
        cur_ip = caller_ip;
    }
    return CVM_UNBOUND;
}

#define cvm_unwind_all(vm_, sp_, loc_) \
    cvm_unwind_exception((vm_), ip, (sp_), (loc_), consts, 0U)

CVM_COLD_HELPER static void cvm_handle_eval_breaker(CvmVM *vm) {
    vm->eval_breaker = 0;
}

CVM_COLD_HELPER static CvmValue cvm_add_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_add(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    bool af = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT;
    bool bf = cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_FLOAT;
    if ((af || cvm_is_int_like(a)) && (bf || cvm_is_int_like(b))) {
        double da = af ? ((const CvmFloat *)cvm_as_obj(a))->val : cvm_int_to_double(a);
        double db = bf ? ((const CvmFloat *)cvm_as_obj(b))->val : cvm_int_to_double(b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return cvm_float_new(vm, da + db);
    }
    if ((cvm_is_sstr(a) || (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_STRING)) &&
        (cvm_is_sstr(b) || (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_STRING))) {
        CvmValue r = cvm_string_concat(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    if (cvm_is_obj(a) && cvm_is_obj(b)) {
        uint8_t ka = cvm_as_obj(a)->kind, kb = cvm_as_obj(b)->kind;
        if (ka == CVM_OBJ_LIST && kb == CVM_OBJ_LIST) {
            CvmValue r = cvm_list_concat(vm, (CvmList *)cvm_as_obj(a), (CvmList *)cvm_as_obj(b));
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
        if (ka == CVM_OBJ_TUPLE && kb == CVM_OBJ_TUPLE) {
            CvmValue r = cvm_tuple_concat(vm, (CvmTuple *)cvm_as_obj(a), (CvmTuple *)cvm_as_obj(b));
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for +");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_sub_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_sub(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    bool af = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT;
    bool bf = cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_FLOAT;
    if ((af || cvm_is_int_like(a)) && (bf || cvm_is_int_like(b))) {
        double da = af ? ((const CvmFloat *)cvm_as_obj(a))->val : cvm_int_to_double(a);
        double db = bf ? ((const CvmFloat *)cvm_as_obj(b))->val : cvm_int_to_double(b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return cvm_float_new(vm, da - db);
    }
    if (cvm_is_obj(a) && cvm_is_obj(b)) {
        uint8_t ka = cvm_as_obj(a)->kind, kb = cvm_as_obj(b)->kind;
        if ((ka == CVM_OBJ_SET || ka == CVM_OBJ_FROZENSET) && (kb == CVM_OBJ_SET || kb == CVM_OBJ_FROZENSET)) {
            const CvmSet *sa = (const CvmSet *)cvm_as_obj(a);
            const CvmSet *sb = (const CvmSet *)cvm_as_obj(b);
            CvmSet *res = cvm_set_new(vm, sa->count, ka == CVM_OBJ_FROZENSET);
            for (uint32_t i = 0; i < sa->cap; i++) {
                if (sa->entries[i].state == 1 && !cvm_set_contains(sb, sa->entries[i].key)) {
                    cvm_set_add(vm, res, sa->entries[i].key);
                }
            }
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return cvm_from_obj(res);
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for -");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_mul_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_mul(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    bool af = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT;
    bool bf = cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_FLOAT;
    if ((af || cvm_is_int_like(a)) && (bf || cvm_is_int_like(b))) {
        double da = af ? ((const CvmFloat *)cvm_as_obj(a))->val : cvm_int_to_double(a);
        double db = bf ? ((const CvmFloat *)cvm_as_obj(b))->val : cvm_int_to_double(b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return cvm_float_new(vm, da * db);
    }
    /* Sequence repetition: str/list/tuple * int or int * seq */
    int64_t rep = 0;
    CvmValue seq = CVM_UNBOUND;
    if (cvm_val_as_i64(b, &rep)) seq = a;
    else if (cvm_val_as_i64(a, &rep)) seq = b;
    if (seq != CVM_UNBOUND) {
        if (cvm_is_sstr(seq) || (cvm_is_obj(seq) && cvm_as_obj(seq)->kind == CVM_OBJ_STRING)) {
            CvmValue r = cvm_str_repeat(vm, seq, rep);
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
        if (cvm_is_obj(seq) && cvm_as_obj(seq)->kind == CVM_OBJ_LIST) {
            CvmValue r = cvm_list_repeat(vm, (CvmList *)cvm_as_obj(seq), rep);
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
        if (cvm_is_obj(seq) && cvm_as_obj(seq)->kind == CVM_OBJ_TUPLE) {
            CvmValue r = cvm_tuple_repeat(vm, (CvmTuple *)cvm_as_obj(seq), rep);
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for *");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_truediv_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    bool af = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT;
    bool bf = cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_FLOAT;
    if ((af || cvm_is_int_like(a)) && (bf || cvm_is_int_like(b))) {
        double da = af ? ((const CvmFloat *)cvm_as_obj(a))->val : cvm_int_to_double(a);
        double db = bf ? ((const CvmFloat *)cvm_as_obj(b))->val : cvm_int_to_double(b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (db == 0.0) {
            cvm_set_exception(vm, "ZeroDivisionError", "division by zero");
            return CVM_UNBOUND;
        }
        return cvm_float_new(vm, da / db);
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for /");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_floordiv_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_floordiv(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    bool af = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT;
    bool bf = cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_FLOAT;
    if ((af || cvm_is_int_like(a)) && (bf || cvm_is_int_like(b))) {
        double da = af ? ((const CvmFloat *)cvm_as_obj(a))->val : cvm_int_to_double(a);
        double db = bf ? ((const CvmFloat *)cvm_as_obj(b))->val : cvm_int_to_double(b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (db == 0.0) {
            cvm_set_exception(vm, "ZeroDivisionError", "float floor division by zero");
            return CVM_UNBOUND;
        }
        double q = da / db;
        double fl = (double)(int64_t)q;
        if (q < 0.0 && fl > q) fl -= 1.0;
        return cvm_float_new(vm, fl);
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for //");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_mod_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_mod(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    if (cvm_is_sstr(a) || (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_STRING)) {
        CvmValue r = cvm_str_mod_format(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    bool af = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT;
    bool bf = cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_FLOAT;
    if ((af || cvm_is_int_like(a)) && (bf || cvm_is_int_like(b))) {
        double da = af ? ((const CvmFloat *)cvm_as_obj(a))->val : cvm_int_to_double(a);
        double db = bf ? ((const CvmFloat *)cvm_as_obj(b))->val : cvm_int_to_double(b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (db == 0.0) {
            cvm_set_exception(vm, "ZeroDivisionError", "float modulo");
            return CVM_UNBOUND;
        }
        double q = da / db;
        double fl = (double)(int64_t)q;
        if (q < 0.0 && fl > q) fl -= 1.0;
        return cvm_float_new(vm, da - fl * db);
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for %");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_pow_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_pow(vm, a, b, CVM_NONE);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for **");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_lshift_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_lshift(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for <<");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_rshift_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_rshift(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for >>");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_and_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_and(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    if (cvm_is_obj(a) && cvm_is_obj(b)) {
        uint8_t ka = cvm_as_obj(a)->kind, kb = cvm_as_obj(b)->kind;
        if ((ka == CVM_OBJ_SET || ka == CVM_OBJ_FROZENSET) && (kb == CVM_OBJ_SET || kb == CVM_OBJ_FROZENSET)) {
            const CvmSet *sa = (const CvmSet *)cvm_as_obj(a);
            const CvmSet *sb = (const CvmSet *)cvm_as_obj(b);
            CvmSet *res = cvm_set_new(vm, sa->count, ka == CVM_OBJ_FROZENSET);
            for (uint32_t i = 0; i < sa->cap; i++) {
                if (sa->entries[i].state == 1 && cvm_set_contains(sb, sa->entries[i].key)) {
                    cvm_set_add(vm, res, sa->entries[i].key);
                }
            }
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return cvm_from_obj(res);
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for &");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_or_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_or(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    if (cvm_is_obj(a) && cvm_is_obj(b)) {
        uint8_t ka = cvm_as_obj(a)->kind, kb = cvm_as_obj(b)->kind;
        if (ka == CVM_OBJ_DICT && kb == CVM_OBJ_DICT) {
            CvmDict *res = cvm_dict_copy(vm, (CvmDict *)cvm_as_obj(a));
            CvmDict *db = (CvmDict *)cvm_as_obj(b);
            uint32_t n = cvm_dict_nentries(db);
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                if (cvm_dict_entry_at_idx(db, i, &k, &v)) cvm_dict_set(vm, res, k, v);
            }
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return cvm_from_obj(res);
        }
        if ((ka == CVM_OBJ_SET || ka == CVM_OBJ_FROZENSET) && (kb == CVM_OBJ_SET || kb == CVM_OBJ_FROZENSET)) {
            const CvmSet *sa = (const CvmSet *)cvm_as_obj(a);
            const CvmSet *sb = (const CvmSet *)cvm_as_obj(b);
            CvmSet *res = cvm_set_new(vm, sa->count + sb->count, ka == CVM_OBJ_FROZENSET);
            for (uint32_t i = 0; i < sa->cap; i++) {
                if (sa->entries[i].state == 1) cvm_set_add(vm, res, sa->entries[i].key);
            }
            for (uint32_t i = 0; i < sb->cap; i++) {
                if (sb->entries[i].state == 1) cvm_set_add(vm, res, sb->entries[i].key);
            }
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return cvm_from_obj(res);
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for |");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_xor_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_xor(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    if (cvm_is_obj(a) && cvm_is_obj(b)) {
        uint8_t ka = cvm_as_obj(a)->kind, kb = cvm_as_obj(b)->kind;
        if ((ka == CVM_OBJ_SET || ka == CVM_OBJ_FROZENSET) && (kb == CVM_OBJ_SET || kb == CVM_OBJ_FROZENSET)) {
            const CvmSet *sa = (const CvmSet *)cvm_as_obj(a);
            const CvmSet *sb = (const CvmSet *)cvm_as_obj(b);
            CvmSet *res = cvm_set_new(vm, sa->count + sb->count, ka == CVM_OBJ_FROZENSET);
            for (uint32_t i = 0; i < sa->cap; i++) {
                if (sa->entries[i].state == 1 && !cvm_set_contains(sb, sa->entries[i].key)) {
                    cvm_set_add(vm, res, sa->entries[i].key);
                }
            }
            for (uint32_t i = 0; i < sb->cap; i++) {
                if (sb->entries[i].state == 1 && !cvm_set_contains(sa, sb->entries[i].key)) {
                    cvm_set_add(vm, res, sb->entries[i].key);
                }
            }
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return cvm_from_obj(res);
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for ^");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_neg_slow(CvmVM *vm, CvmValue a) {
    if (cvm_is_int_like(a)) {
        CvmValue r = cvm_int_neg(vm, a);
        cvm_decref(vm, a);
        return r;
    }
    if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT) {
        double d = -((const CvmFloat *)cvm_as_obj(a))->val;
        cvm_decref(vm, a);
        return cvm_float_new(vm, d);
    }
    cvm_decref(vm, a);
    cvm_set_exception(vm, "TypeError", "bad operand type for unary -");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_pos_slow(CvmVM *vm, CvmValue a) {
    if (a == CVM_TRUE) return cvm_from_smi(1);
    if (a == CVM_FALSE) return cvm_from_smi(0);
    if (cvm_is_int_like(a) || (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT)) {
        return a;
    }
    cvm_decref(vm, a);
    cvm_set_exception(vm, "TypeError", "bad operand type for unary +");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_invert_slow(CvmVM *vm, CvmValue a) {
    if (cvm_is_int_like(a)) {
        CvmValue r = cvm_int_invert(vm, a);
        cvm_decref(vm, a);
        return r;
    }
    cvm_decref(vm, a);
    cvm_set_exception(vm, "TypeError", "bad operand type for unary ~");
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
    } else if (cmp_op == CVM_CMP_IN || cmp_op == CVM_CMP_NOT_IN) {
        bool err = false;
        bool found = cvm_val_contains(vm, b, a, &err);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (err) return CVM_UNBOUND;
        return cvm_from_bool(cmp_op == CVM_CMP_IN ? found : !found);
    } else {
        int c = 0;
        bool ok = false;
        bool err = false;
        if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
            c = cvm_int_cmp(a, b);
            ok = true;
        } else {
            bool af = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT;
            bool bf = cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_FLOAT;
            if ((af || cvm_is_int_like(a)) && (bf || cvm_is_int_like(b))) {
                double da = af ? ((const CvmFloat *)cvm_as_obj(a))->val : cvm_int_to_double(a);
                double db = bf ? ((const CvmFloat *)cvm_as_obj(b))->val : cvm_int_to_double(b);
                if (da != da || db != db) {
                    cvm_decref(vm, a);
                    cvm_decref(vm, b);
                    return CVM_FALSE;
                }
                c = (da > db) - (da < db);
                ok = true;
            } else if ((cvm_is_sstr(a) || (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_STRING)) &&
                       (cvm_is_sstr(b) || (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_STRING))) {
                c = cvm_str_cmp(a, b);
                ok = true;
            } else if (cvm_is_obj(a) && cvm_is_obj(b)) {
                uint8_t ka = cvm_as_obj(a)->kind, kb = cvm_as_obj(b)->kind;
                if (ka == CVM_OBJ_TUPLE && kb == CVM_OBJ_TUPLE) {
                    c = cvm_tuple_richcmp(vm, (const CvmTuple *)cvm_as_obj(a), (const CvmTuple *)cvm_as_obj(b), &err);
                    ok = !err;
                } else if (ka == CVM_OBJ_LIST && kb == CVM_OBJ_LIST) {
                    c = cvm_list_richcmp(vm, (const CvmList *)cvm_as_obj(a), (const CvmList *)cvm_as_obj(b), &err);
                    ok = !err;
                } else if ((ka == CVM_OBJ_SET || ka == CVM_OBJ_FROZENSET) &&
                           (kb == CVM_OBJ_SET || kb == CVM_OBJ_FROZENSET)) {
                    const CvmSet *sa = (const CvmSet *)cvm_as_obj(a);
                    const CvmSet *sb = (const CvmSet *)cvm_as_obj(b);
                    switch ((CvmCompareOp)cmp_op) {
                    case CVM_CMP_LTE: res = cvm_set_issubset(sa, sb); break;
                    case CVM_CMP_LT:  res = sa->count < sb->count && cvm_set_issubset(sa, sb); break;
                    case CVM_CMP_GTE: res = cvm_set_issubset(sb, sa); break;
                    case CVM_CMP_GT:  res = sb->count < sa->count && cvm_set_issubset(sb, sa); break;
                    default: break;
                    }
                    cvm_decref(vm, a);
                    cvm_decref(vm, b);
                    return cvm_from_bool(res);
                }
            }
        }
        if (!ok) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            if (!err) cvm_set_exception(vm, "TypeError", "unsupported comparison");
            return CVM_UNBOUND;
        }
        switch ((CvmCompareOp)cmp_op) {
        case CVM_CMP_LT:  res = (c < 0); break;
        case CVM_CMP_LTE: res = (c <= 0); break;
        case CVM_CMP_GT:  res = (c > 0); break;
        case CVM_CMP_GTE: res = (c >= 0); break;
        default:          res = false; break;
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    return cvm_from_bool(res);
}

CVM_COLD_HELPER static CvmValue cvm_subscr_slow(CvmVM *vm, CvmValue cont, CvmValue key) {
    if (cvm_is_sstr(cont) || (cvm_is_obj(cont) && cvm_as_obj(cont)->kind == CVM_OBJ_STRING)) {
        int64_t idx = 0;
        CvmValue r = CVM_UNBOUND;
        if (cvm_val_as_i64(key, &idx)) {
            r = cvm_str_getitem(vm, cont, idx);
        } else if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
            CvmSlice *sl = (CvmSlice *)cvm_as_obj(key);
            r = cvm_str_slice(vm, cont, sl->start, sl->stop, sl->step);
        } else {
            cvm_set_exception(vm, "TypeError", "string indices must be integers or slices");
        }
        cvm_decref(vm, cont);
        cvm_decref(vm, key);
        return r;
    }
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
            if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
                CvmSlice *sl = (CvmSlice *)cvm_as_obj(key);
                CvmValue r = cvm_tuple_slice(vm, (CvmTuple *)h, sl->start, sl->stop, sl->step);
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                return r;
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
            if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
                CvmSlice *sl = (CvmSlice *)cvm_as_obj(key);
                CvmValue r = cvm_list_slice(vm, (CvmList *)h, sl->start, sl->stop, sl->step);
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                return r;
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
        } else if (h->kind == CVM_OBJ_RANGE) {
            int64_t idx = 0;
            if (cvm_val_as_i64(key, &idx)) {
                const CvmRange *r = (const CvmRange *)h;
                int64_t n = cvm_range_len(r);
                if (idx < 0) idx += n;
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                if (idx >= 0 && idx < n) {
                    return cvm_bigint_from_i64(vm, r->start + idx * r->step);
                }
                cvm_set_exception(vm, "IndexError", "range object index out of range");
                return CVM_UNBOUND;
            }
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

CVM_COLD_HELPER static CvmValue cvm_load_name_slow(CvmVM *vm, CvmValue name) {
    CvmValue val = CVM_UNBOUND;
    if (vm->fp > 0) {
        CvmCallFrame *f = &vm->frames[vm->fp - 1];
        if (f->locals_dict != NULL && cvm_dict_get(f->locals_dict, name, &val)) {
            cvm_incref(val);
            return val;
        }
        if (cvm_dict_get(f->globals, name, &val)) {
            cvm_incref(val);
            return val;
        }
    } else if (cvm_dict_get(vm->globals, name, &val)) {
        cvm_incref(val);
        return val;
    }
    if (cvm_dict_get(vm->builtins, name, &val)) {
        cvm_incref(val);
        return val;
    }
    cvm_set_exception(vm, "NameError", "name is not defined");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static void cvm_store_name_slow(CvmVM *vm, CvmValue name, CvmValue val) {
    CvmDict *dst = vm->globals;
    if (vm->fp > 0) {
        CvmCallFrame *f = &vm->frames[vm->fp - 1];
        dst = (f->locals_dict != NULL) ? f->locals_dict : f->globals;
    }
    cvm_dict_set(vm, dst, name, val);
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

CVM_COLD_HELPER static CvmValue cvm_build_const_key_map_helper(CvmVM *vm, const uint32_t *ip,
                                                               CvmValue *vals, CvmValue keys_tup, uint16_t n) {
    CvmDict *d = NULL;
    if (cvm_is_obj(keys_tup) && cvm_as_obj(keys_tup)->kind == CVM_OBJ_TUPLE) {
        CvmTuple *kt = (CvmTuple *)cvm_as_obj(keys_tup);
        if (kt->hdr.aux == n && vm->fp > 0) {
            CvmCodeObject *co = (CvmCodeObject *)vm->frames[vm->fp - 1].code;
            uint32_t site = (uint32_t)((ip - 1) - co->code);
            if (site < co->code_len) {
                if (co->const_key_pic == NULL) {
                    co->const_key_pic = (CvmDictKeys **)calloc(co->code_len, sizeof(CvmDictKeys *));
                    if (!co->const_key_pic) abort();
                }
                CvmDictKeys *dk = co->const_key_pic[site];
                if (dk == NULL) {
                    dk = cvm_dict_keys_new_split(vm, kt->items, n);
                    co->const_key_pic[site] = dk; /* NULL if duplicate keys */
                }
                if (dk != NULL) {
                    d = cvm_dict_new_split(vm, dk, vals);
                    for (uint16_t i = 0; i < n; i++) cvm_decref(vm, vals[i]);
                    cvm_decref(vm, keys_tup);
                    return cvm_from_obj(d);
                }
            }
        }
        d = cvm_dict_new(vm, n * 2U + 4U);
        for (uint16_t i = 0; i < n && i < kt->hdr.aux; i++) {
            cvm_dict_set(vm, d, kt->items[i], vals[i]);
            cvm_decref(vm, vals[i]);
        }
    } else {
        d = cvm_dict_new(vm, n * 2U + 4U);
    }
    cvm_decref(vm, keys_tup);
    return cvm_from_obj(d);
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

/* --- Full Python Argument Binding (CVM_COLD_HELPER) --- */

static bool is_bare_star_param(CvmValue v) {
    char tmp[7];
    const char *p = NULL;
    uint32_t len = 0;
    return cvm_str_view(v, tmp, &p, &len) && len == 1 && p[0] == '*';
}

CVM_COLD_HELPER bool cvm_bind_args(CvmVM *vm, CvmFunc *fn, const CvmValue *pos_args, uint32_t npos,
                                   CvmDict *kwargs, CvmValue *out_locals) {
    const CvmCodeObject *co = fn->code;
    uint16_t nloc = co->num_locals;
    uint16_t nparams = co->num_params;
    uint16_t pos_total = co->pos_param_count;
    int16_t varargs_idx = co->varargs_idx;
    int16_t varkw_idx = co->varkw_idx;

    for (uint16_t i = 0; i < nloc; i++) {
        out_locals[i] = CVM_UNBOUND;
    }

    uint64_t bound_mask = 0;
    uint8_t *bound_ext = NULL;
    uint32_t bound_cap = (co->param_names_len > nparams) ? co->param_names_len : nparams;
    if (bound_cap > 64) {
        bound_ext = (uint8_t *)calloc(bound_cap, 1);
        if (!bound_ext) abort();
    }

#define CVM_IS_BOUND(idx_) \
    (CVM_LIKELY((idx_) < 64U) ? (((bound_mask >> (idx_)) & 1ULL) != 0) : (bound_ext[(idx_)] != 0))
#define CVM_SET_BOUND(idx_) \
    do { if (CVM_LIKELY((idx_) < 64U)) bound_mask |= (1ULL << (idx_)); else bound_ext[(idx_)] = 1; } while (0)

    /* 1. Positional arguments */
    uint32_t pos_given = (npos <= pos_total) ? npos : (uint32_t)pos_total;
    for (uint32_t i = 0; i < pos_given; i++) {
        cvm_incref(pos_args[i]);
        out_locals[i] = pos_args[i];
        CVM_SET_BOUND(i);
    }

    if (npos > pos_total) {
        if (varargs_idx >= 0 && (uint16_t)varargs_idx < nloc) {
            uint32_t extra = npos - pos_total;
            CvmTuple *va = cvm_tuple_new(vm, (uint16_t)extra);
            for (uint32_t i = 0; i < extra; i++) {
                cvm_incref(pos_args[pos_total + i]);
                va->items[i] = pos_args[pos_total + i];
            }
            out_locals[varargs_idx] = cvm_from_obj(va);
            CVM_SET_BOUND((uint32_t)varargs_idx);
        } else {
            cvm_set_exception(vm, "TypeError", "too many positional arguments");
            goto fail;
        }
    } else if (varargs_idx >= 0 && (uint16_t)varargs_idx < nloc) {
        out_locals[varargs_idx] = cvm_from_obj(cvm_tuple_new(vm, 0));
        CVM_SET_BOUND((uint32_t)varargs_idx);
    }

    /* 2. Prepare **kwargs dict if present */
    CvmDict *extra_kw = NULL;
    if (varkw_idx >= 0 && (uint16_t)varkw_idx < nloc) {
        extra_kw = cvm_dict_new(vm, 8);
        out_locals[varkw_idx] = cvm_from_obj(extra_kw);
        CVM_SET_BOUND((uint32_t)varkw_idx);
    }

    /* 3. Keyword arguments */
    if (kwargs != NULL && kwargs->count > 0) {
        uint32_t kwn = cvm_dict_nentries(kwargs);
        for (uint32_t i = 0; i < kwn; i++) {
            CvmValue kk = CVM_UNBOUND, kv = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kwargs, i, &kk, &kv)) continue;

            int32_t matched_idx = -1;
            for (uint32_t p = 0; p < co->param_names_len; p++) {
                if ((int32_t)p == varargs_idx || (int32_t)p == varkw_idx) continue;
                if (cvm_val_equal(co->param_names[p], kk)) {
                    matched_idx = (int32_t)p;
                    break;
                }
            }
            if (matched_idx >= 0) {
                if ((uint16_t)matched_idx < co->posonly_argcount) {
                    if (extra_kw != NULL) {
                        cvm_dict_set(vm, extra_kw, kk, kv);
                    } else {
                        cvm_set_exception(vm, "TypeError",
                                          "got positional-only argument passed as keyword argument");
                        goto fail;
                    }
                } else if (CVM_IS_BOUND((uint32_t)matched_idx)) {
                    cvm_set_exception(vm, "TypeError", "got multiple values for argument");
                    goto fail;
                } else {
                    cvm_incref(kv);
                    out_locals[matched_idx] = kv;
                    CVM_SET_BOUND((uint32_t)matched_idx);
                }
            } else if (extra_kw != NULL) {
                cvm_dict_set(vm, extra_kw, kk, kv);
            } else {
                cvm_set_exception(vm, "TypeError", "got an unexpected keyword argument");
                goto fail;
            }
        }
    }

    /* 4. Fill positional defaults */
    if (fn->defaults != NULL && fn->defaults->hdr.aux > 0) {
        uint16_t ndef = fn->defaults->hdr.aux;
        uint16_t def_start = (pos_total >= ndef) ? (uint16_t)(pos_total - ndef) : 0;
        for (uint16_t p = def_start; p < pos_total; p++) {
            if (!CVM_IS_BOUND(p)) {
                CvmValue dv = fn->defaults->items[p - def_start];
                cvm_incref(dv);
                out_locals[p] = dv;
                CVM_SET_BOUND(p);
            }
        }
    }

    /* 5. Check missing required positional arguments */
    for (uint16_t p = 0; p < pos_total; p++) {
        if (!CVM_IS_BOUND(p)) {
            cvm_set_exception(vm, "TypeError", "missing required positional argument");
            goto fail;
        }
    }

    /* 6. Fill keyword-only defaults & check missing required keyword-only arguments */
    for (uint32_t p = pos_total; p < co->param_names_len; p++) {
        if ((int32_t)p == varargs_idx || (int32_t)p == varkw_idx) continue;
        if (is_bare_star_param(co->param_names[p])) continue;
        if (!CVM_IS_BOUND(p)) {
            CvmValue dv = CVM_UNBOUND;
            if (fn->kwdefaults != NULL && cvm_dict_get(fn->kwdefaults, co->param_names[p], &dv)) {
                cvm_incref(dv);
                out_locals[p] = dv;
                CVM_SET_BOUND(p);
            } else {
                cvm_set_exception(vm, "TypeError", "missing required keyword-only argument");
                goto fail;
            }
        }
    }

    /* 7. Populate direct captures if any */
    if (co->direct_capture_count > 0 && fn->direct_captures != NULL) {
        uint16_t ndc = co->direct_capture_count;
        if (ndc > fn->direct_captures->hdr.aux) ndc = fn->direct_captures->hdr.aux;
        for (uint16_t i = 0; i < ndc; i++) {
            uint16_t slot = (uint16_t)(co->direct_capture_base + i);
            if (slot < nloc) {
                CvmValue v = fn->direct_captures->items[i];
                cvm_incref(v);
                out_locals[slot] = v;
            }
        }
    }

#undef CVM_IS_BOUND
#undef CVM_SET_BOUND
    free(bound_ext);
    return true;

fail:
    for (uint16_t i = 0; i < nloc; i++) {
        if (out_locals[i] != CVM_UNBOUND) {
            cvm_decref(vm, out_locals[i]);
            out_locals[i] = CVM_UNBOUND;
        }
    }
    free(bound_ext);
    return false;
}

/* --- Re-entrant C->Python call helpers --- */

static CvmValue cvm_call_func_ex(CvmVM *vm, CvmFunc *fn, const CvmValue *args, uint32_t argc,
                                 CvmDict *kwargs, CvmDict *locals_dict) {
    const CvmCodeObject *target = fn->code;
    if (target == NULL || target->code_len == 0) {
        return CVM_NONE;
    }

    /* Generator function: bind args into a new CvmGenerator and return it immediately. */
    if ((target->co_flags & CVM_CO_GENERATOR) != 0) {
        uint16_t nloc = target->num_locals;
        CvmValue *tmp_locals = NULL;
        CvmValue stack_locals[32];
        if (nloc <= 32) {
            tmp_locals = stack_locals;
        } else {
            tmp_locals = (CvmValue *)malloc((size_t)nloc * sizeof(CvmValue));
            if (!tmp_locals) abort();
        }
        if (!cvm_bind_args(vm, fn, args, argc, kwargs, tmp_locals)) {
            if (nloc > 32) free(tmp_locals);
            return CVM_UNBOUND;
        }
        uint16_t num_cells = 0;
        CvmValue *cells = cvm_frame_init_cells(vm, target, fn->closure, tmp_locals, &num_cells);
        CvmGenerator *gen = cvm_gen_new(vm, fn, tmp_locals, cells, num_cells);
        if (nloc > 32) free(tmp_locals);
        return cvm_from_obj(gen);
    }

    uint32_t fp = vm->fp;
    CvmValue *base = (vm->sp_cursor != NULL) ? vm->sp_cursor : vm->stack;
    CvmValue *new_sp = base + target->num_locals;
    if (fp >= vm->max_frames || new_sp + target->max_stack > vm->stack_limit) {
        cvm_set_exception(vm, "RecursionError", "maximum recursion depth exceeded");
        return CVM_UNBOUND;
    }

    if (target->fast_call_ok && fn->defaults == NULL && fn->kwdefaults == NULL &&
        (kwargs == NULL || kwargs->count == 0) && argc == target->num_params) {
        for (uint32_t i = 0; i < argc; i++) {
            cvm_incref(args[i]);
            base[i] = args[i];
        }
        for (uint16_t i = (uint16_t)argc; i < target->num_locals; i++) {
            base[i] = CVM_UNBOUND;
        }
    } else if (!cvm_bind_args(vm, fn, args, argc, kwargs, base)) {
        return CVM_UNBOUND;
    }

    uint16_t num_cells = 0;
    CvmValue *cells = cvm_frame_init_cells(vm, target, fn->closure, base, &num_cells);

    CvmCallFrame *f = &vm->frames[fp];
    f->ip = NULL;
    f->code = target;
    f->locals = NULL;
    f->consts = NULL;
    f->globals = (fn->globals != NULL) ? fn->globals : vm->globals;
    f->locals_dict = locals_dict;
    f->ret_slot = NULL;
    f->cells = cells;
    f->active_gen = NULL;
    f->callee_num_locals = target->num_locals;
    f->num_cells = num_cells;
    f->stop_on_return = 1;
    f->cells_owned = (cells != NULL) ? 1U : 0U;
    vm->fp = fp + 1;

    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_locals = vm->active_locals;
    vm->sp_cursor = new_sp;
    vm->active_locals = base;

    const uint32_t *ip = target->code;
    uint32_t first = *ip++;
    CvmValue ret = cvm_dispatch_table[first >> 24](vm, ip, new_sp, base, target->consts, first);

    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_locals;
    return ret;
}

CvmValue cvm_call_func_sync(CvmVM *vm, CvmFunc *fn, const CvmValue *args, uint32_t argc,
                            CvmDict *locals_dict) {
    return cvm_call_func_ex(vm, fn, args, argc, NULL, locals_dict);
}

/* --- Generator Resume Dispatch (used by cvm_gen.c and OP_FOR_ITER) --- */

CvmValue cvm_gen_resume_dispatch(CvmVM *vm, CvmGenerator *gen, CvmValue send_val,
                                 bool is_throw, CvmValue throw_exc, bool *exhausted) {
    if (exhausted != NULL) *exhausted = false;

    if (gen->state == CVM_GEN_RUNNING) {
        cvm_set_exception(vm, "ValueError", "generator already executing");
        return CVM_UNBOUND;
    }
    if (gen->state == CVM_GEN_CLOSED) {
        if (is_throw) {
            cvm_raise_exc(vm, throw_exc);
            return CVM_UNBOUND;
        }
        if (exhausted != NULL) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        cvm_raise_stop_iteration(vm, CVM_NONE);
        return CVM_UNBOUND;
    }
    if (gen->state == CVM_GEN_CREATED) {
        if (!is_throw && send_val != CVM_NONE) {
            cvm_set_exception(vm, "TypeError",
                              "can't send non-None value to a just-started generator");
            return CVM_UNBOUND;
        }
        if (is_throw) {
            cvm_gen_release_frame_buf(vm, gen);
            gen->state = CVM_GEN_CLOSED;
            cvm_raise_exc(vm, throw_exc);
            return CVM_UNBOUND;
        }
    }

    /* Handle delegated `yield from` sub-iterator/sub-generator before resuming outer frame. */
    bool resumed_from_yield_from = false;
    CvmValue yield_from_result = CVM_NONE;
    bool yield_from_raised = false;
    if (gen->state == CVM_GEN_SUSPENDED && gen->yield_from_sub != CVM_NONE) {
        CvmValue sub = gen->yield_from_sub;
        cvm_incref(sub);
        gen->state = CVM_GEN_RUNNING;

        CvmValue sub_res = CVM_UNBOUND;
        bool sub_exhausted = false;
        if (is_throw) {
            if (cvm_is_obj(sub) && cvm_as_obj(sub)->kind == CVM_OBJ_GEN) {
                CvmGenerator *sub_gen = (CvmGenerator *)cvm_as_obj(sub);
                if (cvm_exc_matches(vm, throw_exc, cvm_from_obj(vm->type_generator_exit))) {
                    cvm_gen_close(vm, sub_gen);
                    cvm_decref(vm, sub);
                    cvm_decref(vm, gen->yield_from_sub);
                    gen->yield_from_sub = CVM_NONE;
                    gen->yield_from_primed = 0;
                    yield_from_raised = true;
                    cvm_raise_exc(vm, throw_exc);
                } else {
                    sub_res = cvm_gen_throw(vm, sub_gen, throw_exc, NULL);
                    if (sub_res == CVM_UNBOUND && vm->exc_pending &&
                        vm->exc_val != CVM_UNBOUND &&
                        cvm_exc_matches(vm, vm->exc_val, cvm_from_obj(vm->type_stop_iteration))) {
                        CvmValue sv = CVM_NONE;
                        if (cvm_is_obj(vm->exc_val) && cvm_as_obj(vm->exc_val)->kind == CVM_OBJ_EXC) {
                            sv = ((CvmException *)cvm_as_obj(vm->exc_val))->stop_val;
                        }
                        cvm_incref(sv);
                        cvm_clear_exception(vm);
                        yield_from_result = sv;
                        sub_exhausted = true;
                    } else if (sub_res == CVM_UNBOUND && vm->exc_pending) {
                        yield_from_raised = true;
                    }
                }
            } else {
                /* Non-generator subiter: clear sub and throw into outer generator. */
                cvm_raise_exc(vm, throw_exc);
                yield_from_raised = true;
            }
        } else {
            if (cvm_is_obj(sub) && cvm_as_obj(sub)->kind == CVM_OBJ_GEN) {
                CvmGenerator *sub_gen = (CvmGenerator *)cvm_as_obj(sub);
                sub_res = cvm_gen_send(vm, sub_gen, send_val, NULL);
                if (sub_res == CVM_UNBOUND && vm->exc_pending &&
                    vm->exc_val != CVM_UNBOUND &&
                    cvm_exc_matches(vm, vm->exc_val, cvm_from_obj(vm->type_stop_iteration))) {
                    CvmValue sv = CVM_NONE;
                    if (cvm_is_obj(vm->exc_val) && cvm_as_obj(vm->exc_val)->kind == CVM_OBJ_EXC) {
                        sv = ((CvmException *)cvm_as_obj(vm->exc_val))->stop_val;
                    }
                    cvm_incref(sv);
                    cvm_clear_exception(vm);
                    yield_from_result = sv;
                    sub_exhausted = true;
                } else if (sub_res == CVM_UNBOUND && vm->exc_pending) {
                    yield_from_raised = true;
                }
            } else {
                sub_res = cvm_iter_next(vm, sub, &sub_exhausted);
                if (sub_exhausted) {
                    yield_from_result = CVM_NONE;
                } else if (sub_res == CVM_UNBOUND && vm->exc_pending) {
                    yield_from_raised = true;
                }
            }
        }

        if (!sub_exhausted && !yield_from_raised) {
            /* Sub yielded a value: keep outer generator suspended on OP_YIELD_FROM. */
            cvm_decref(vm, sub);
            gen->state = CVM_GEN_SUSPENDED;
            return sub_res;
        }

        /* Sub finished or raised: clear yield_from_sub and resume outer generator. */
        cvm_decref(vm, sub);
        if (gen->yield_from_sub != CVM_NONE) {
            cvm_decref(vm, gen->yield_from_sub);
            gen->yield_from_sub = CVM_NONE;
        }
        gen->yield_from_primed = 0;
        resumed_from_yield_from = true;
        is_throw = yield_from_raised;
    }

    const CvmCodeObject *co = gen->code;
    uint32_t fp = vm->fp;
    CvmValue *base = (vm->sp_cursor != NULL) ? vm->sp_cursor : vm->stack;
    uint32_t saved_len = gen->saved_sp_len;
    CvmValue *new_sp = base + saved_len;
    if (fp >= vm->max_frames || base + co->num_locals + co->max_stack + 4 > vm->stack_limit) {
        if (resumed_from_yield_from && !yield_from_raised) cvm_decref(vm, yield_from_result);
        cvm_set_exception(vm, "RecursionError", "maximum recursion depth exceeded");
        return CVM_UNBOUND;
    }

    /* Move saved locals + operand stack from frame_buf onto VM stack. */
    if (saved_len > 0 && gen->frame_buf != NULL) {
        memcpy(base, gen->frame_buf, (size_t)saved_len * sizeof(CvmValue));
    }
    gen->saved_sp_len = 0;

    if (resumed_from_yield_from) {
        if (!yield_from_raised) {
            /* Replace subiter at top of stack with StopIteration.value and advance past OP_YIELD_FROM. */
            cvm_decref(vm, new_sp[-1]);
            new_sp[-1] = yield_from_result; /* transfers ownership */
            gen->saved_ip++;
        }
    } else if (gen->state == CVM_GEN_SUSPENDED && !is_throw) {
        cvm_incref(send_val);
        *new_sp++ = send_val;
    }

    gen->state = CVM_GEN_RUNNING;

    CvmCallFrame *f = &vm->frames[fp];
    f->ip = NULL;
    f->code = co;
    f->locals = NULL;
    f->consts = NULL;
    f->globals = gen->globals;
    f->locals_dict = NULL;
    f->ret_slot = NULL;
    f->cells = gen->cells;
    f->active_gen = gen;
    f->callee_num_locals = co->num_locals;
    f->num_cells = gen->num_cells;
    f->stop_on_return = 1;
    f->cells_owned = 0; /* owned by CvmGenerator */
    vm->fp = fp + 1;

    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_locals = vm->active_locals;
    vm->sp_cursor = new_sp;
    vm->active_locals = base;

    CvmValue ret = CVM_UNBOUND;
    if (is_throw) {
        if (!yield_from_raised) {
            cvm_raise_exc(vm, throw_exc);
        }
        /* Unwind inside the generator frame at saved_ip. */
        const uint32_t *exc_ip = co->code + gen->saved_ip + (gen->saved_ip < co->code_len ? 1U : 0U);
        ret = cvm_unwind_exception(vm, exc_ip, new_sp, base, co->consts, 0U);
    } else {
        const uint32_t *ip = co->code + gen->saved_ip;
        uint32_t first = *ip++;
        ret = cvm_dispatch_table[first >> 24](vm, ip, new_sp, base, co->consts, first);
    }

    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_locals;

    if (ret == CVM_UNBOUND && vm->exc_pending && exhausted != NULL &&
        vm->exc_val != CVM_UNBOUND &&
        cvm_exc_matches(vm, vm->exc_val, cvm_from_obj(vm->type_stop_iteration))) {
        cvm_clear_exception(vm);
        *exhausted = true;
        return CVM_UNBOUND;
    }
    return ret;
}

CvmValue cvm_call_value(CvmVM *vm, CvmValue callable, const CvmValue *args, uint32_t argc,
                        CvmDict *kwargs) {
    if (!cvm_is_obj(callable)) {
        cvm_set_exception(vm, "TypeError", "object is not callable");
        return CVM_UNBOUND;
    }
    CvmObjHeader *h = cvm_as_obj(callable);
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_FUNC:
        return cvm_call_func_ex(vm, (CvmFunc *)h, args, argc, kwargs, NULL);
    case CVM_OBJ_TYPE:
        return cvm_type_call(vm, (CvmType *)h, args, argc, kwargs);
    case CVM_OBJ_BUILTIN_FN:
        return ((CvmBuiltinFn *)h)->fn(vm, args, argc, kwargs);
    case CVM_OBJ_METHOD_DESCR:
        return ((CvmMethodDescr *)h)->fn(vm, args, argc, kwargs);
    case CVM_OBJ_BOUND_METHOD: {
        CvmBoundMethod *bm = (CvmBoundMethod *)h;
        CvmValue *bargs = (CvmValue *)malloc((size_t)(argc + 1U) * sizeof(CvmValue));
        if (!bargs) abort();
        bargs[0] = bm->self;
        for (uint32_t i = 0; i < argc; i++) bargs[i + 1U] = args[i];
        CvmValue r = cvm_call_value(vm, bm->func, bargs, argc + 1U, kwargs);
        free(bargs);
        return r;
    }
    case CVM_OBJ_GO_PROXY:
        return cvm_invoke_go_helper(vm, (CvmGoProxy *)h, (CvmValue *)args, argc);
    case CVM_OBJ_INSTANCE: {
        CvmInstance *inst = (CvmInstance *)h;
        CvmValue k = cvm_string_new(vm, "__call__", 8);
        CvmValue call_fn = cvm_type_lookup_mro(inst->type, k);
        cvm_decref(vm, k);
        if (call_fn != CVM_UNBOUND) {
            CvmValue *cargs = (CvmValue *)malloc((size_t)(argc + 1U) * sizeof(CvmValue));
            if (!cargs) abort();
            cargs[0] = callable;
            for (uint32_t i = 0; i < argc; i++) cargs[i + 1U] = args[i];
            CvmValue r = cvm_call_value(vm, call_fn, cargs, argc + 1U, kwargs);
            free(cargs);
            return r;
        }
        cvm_set_exception(vm, "TypeError", "object is not callable");
        return CVM_UNBOUND;
    }
    default:
        cvm_set_exception(vm, "TypeError", "object is not callable");
        return CVM_UNBOUND;
    }
}

/* --- Cold helpers for attribute, method & class opcodes --- */

static CvmAttrPICEntry *ensure_attr_pic(CvmCodeObject *co) {
    if (co->attr_pic == NULL && co->code_len > 0) {
        co->attr_pic = (CvmAttrPICEntry *)calloc(co->code_len, sizeof(CvmAttrPICEntry));
        if (co->attr_pic == NULL) abort();
    }
    return co->attr_pic;
}

static CvmMethodPICEntry *ensure_method_pic(CvmCodeObject *co) {
    if (co->method_pic == NULL && co->code_len > 0) {
        co->method_pic = (CvmMethodPICEntry *)calloc(co->code_len, sizeof(CvmMethodPICEntry));
        if (co->method_pic == NULL) abort();
    }
    return co->method_pic;
}

CVM_COLD_HELPER static CvmValue cvm_load_attr_slow(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                   CvmValue obj, CvmValue name,
                                                   CvmCodeObject *co, uint32_t pc,
                                                   bool decref_obj) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;

    /* Check non-slot PIC hits first (CLASS_ATTR, PROPERTY, ATTR_MISS) */
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(obj);
        CvmType *tp = inst->type;
        CvmAttrPICEntry *pics = ensure_attr_pic(co);
        if (pics != NULL && pc < co->code_len) {
            CvmAttrPICEntry *e = &pics[pc];
            if (e->type_ver == tp->type_version) {
                if (e->kind == CVM_IC_CLASS_ATTR && e->shape_id == inst->hdr.aux) {
                    CvmValue v = e->cached_val;
                    cvm_incref(v);
                    if (decref_obj) cvm_decref(vm, obj);
                    vm->sp_cursor = prev_sp;
                    vm->active_locals = prev_loc;
                    return v;
                }
                if (e->kind == CVM_IC_PROPERTY) {
                    CvmProperty *p = (CvmProperty *)cvm_as_obj(e->cached_val);
                    CvmValue args[1] = { obj };
                    CvmValue res = cvm_call_value(vm, p->fget, args, 1, NULL);
                    if (decref_obj) cvm_decref(vm, obj);
                    vm->sp_cursor = prev_sp;
                    vm->active_locals = prev_loc;
                    return res;
                }
                if (e->kind == CVM_IC_ATTR_MISS &&
                    e->shape_id == inst->hdr.aux &&
                    (tp->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) != 0) {
                    if (decref_obj) cvm_decref(vm, obj);
                    cvm_set_exception(vm, "AttributeError", "object has no such attribute");
                    vm->sp_cursor = prev_sp;
                    vm->active_locals = prev_loc;
                    return CVM_UNBOUND;
                }
            }
        }

        /* Populate attr_pic on miss when type uses default getattr */
        if ((tp->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) != 0 && pics != NULL && pc < co->code_len) {
            CvmAttrPICEntry *e = &pics[pc];
            CvmValue cls_attr = cvm_type_lookup_mro(tp, name);
            if (cls_attr != CVM_UNBOUND && cvm_is_obj(cls_attr) &&
                cvm_as_obj(cls_attr)->kind == CVM_OBJ_PROPERTY) {
                CvmProperty *p = (CvmProperty *)cvm_as_obj(cls_attr);
                if (p->fget != CVM_NONE && p->fget != CVM_UNBOUND) {
                    e->kind = CVM_IC_PROPERTY;
                    e->type_ver = tp->type_version;
                    e->shape_id = inst->hdr.aux;
                    e->cached_val = cls_attr; /* borrowed, guarded by type_ver */
                }
            } else {
                CvmValue slot_val = CVM_UNBOUND;
                uint16_t slot_idx = 0;
                if (cvm_instance_get_slot(inst, name, &slot_val, &slot_idx) && inst->dict == NULL) {
                    e->kind = CVM_IC_INSTANCE_SLOT;
                    e->type_ver = tp->type_version;
                    e->shape_id = inst->hdr.aux;
                    e->slot_idx = slot_idx;
                    e->cached_val = CVM_UNBOUND;
                } else if (cls_attr != CVM_UNBOUND &&
                           (!cvm_is_obj(cls_attr) ||
                            (cvm_as_obj(cls_attr)->kind != CVM_OBJ_FUNC &&
                             cvm_as_obj(cls_attr)->kind != CVM_OBJ_METHOD_DESCR &&
                             cvm_as_obj(cls_attr)->kind != CVM_OBJ_CLASSMETHOD &&
                             cvm_as_obj(cls_attr)->kind != CVM_OBJ_STATICMETHOD &&
                             cvm_as_obj(cls_attr)->kind != CVM_OBJ_INSTANCE))) {
                    e->kind = CVM_IC_CLASS_ATTR;
                    e->type_ver = tp->type_version;
                    e->shape_id = inst->hdr.aux;
                    e->cached_val = cls_attr; /* borrowed, guarded by type_ver */
                } else if (cls_attr == CVM_UNBOUND && inst->dict == NULL) {
                    e->kind = CVM_IC_ATTR_MISS;
                    e->type_ver = tp->type_version;
                    e->shape_id = inst->hdr.aux;
                    e->cached_val = CVM_UNBOUND;
                }
            }
        }
    }

    CvmValue res = cvm_getattr(vm, obj, name);
    if (decref_obj) cvm_decref(vm, obj);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return res;
}

CVM_COLD_HELPER static bool cvm_store_attr_slow(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                CvmValue obj, CvmValue name, CvmValue val,
                                                CvmCodeObject *co, uint32_t pc,
                                                bool decref_obj) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;

    bool ok = false;
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(obj);
        CvmType *tp = inst->type;
        if ((tp->tp_flags & CVM_TPFLAG_CUSTOM_SETATTR) == 0) {
            CvmValue cls_attr = cvm_type_lookup_mro(tp, name);
            bool is_descr = (cls_attr != CVM_UNBOUND && cvm_is_obj(cls_attr) &&
                             (cvm_as_obj(cls_attr)->kind == CVM_OBJ_PROPERTY ||
                              cvm_as_obj(cls_attr)->kind == CVM_OBJ_INSTANCE));
            if (!is_descr) {
                uint16_t old_sid = inst->hdr.aux;
                uint16_t slot_idx = 0;
                CvmShape *next_shape = NULL;
                ok = cvm_instance_set_slot(vm, inst, name, val, &slot_idx, &next_shape);
                if (ok && inst->dict == NULL && co != NULL && pc < co->code_len) {
                    CvmAttrPICEntry *pics = ensure_attr_pic(co);
                    if (pics != NULL) {
                        CvmAttrPICEntry *e = &pics[pc];
                        e->type_ver = tp->type_version;
                        e->shape_id = old_sid;
                        e->slot_idx = slot_idx;
                        if (inst->hdr.aux == old_sid) {
                            e->kind = CVM_IC_INSTANCE_SLOT;
                            e->next_shape = NULL;
                        } else {
                            e->kind = CVM_IC_SLOT_TRANSITION;
                            e->next_shape = next_shape;
                        }
                    }
                }
                cvm_decref(vm, val);
                if (decref_obj) cvm_decref(vm, obj);
                vm->sp_cursor = prev_sp;
                vm->active_locals = prev_loc;
                return ok;
            }
        }
    }

    ok = cvm_setattr(vm, obj, name, val);
    cvm_decref(vm, val);
    if (decref_obj) cvm_decref(vm, obj);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return ok;
}

CVM_COLD_HELPER static bool cvm_delete_attr_slow(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                 CvmValue obj, CvmValue name) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    bool ok = cvm_delattr(vm, obj, name);
    cvm_decref(vm, obj);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return ok;
}

CVM_COLD_HELPER static bool cvm_load_method_slow(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                 CvmValue obj, CvmValue name,
                                                 CvmValue *out_recv, CvmValue *out_meth) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;

    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(obj);
        CvmType *tp = inst->type;
        if ((tp->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) != 0) {
            CvmValue slot_v = CVM_UNBOUND;
            if (!cvm_instance_get_slot(inst, name, &slot_v, NULL)) {
                CvmValue cls_attr = cvm_type_lookup_mro(tp, name);
                if (cls_attr != CVM_UNBOUND && cvm_is_obj(cls_attr)) {
                    CvmObjKind k = (CvmObjKind)cvm_as_obj(cls_attr)->kind;
                    if (k == CVM_OBJ_FUNC || k == CVM_OBJ_METHOD_DESCR) {
                        cvm_incref(cls_attr);
                        *out_recv = obj; /* transfers ownership of obj */
                        *out_meth = cls_attr;
                        vm->sp_cursor = prev_sp;
                        vm->active_locals = prev_loc;
                        return true;
                    }
                }
            }
        }
    }

    CvmValue attr = cvm_getattr(vm, obj, name);
    cvm_decref(vm, obj);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    if (attr == CVM_UNBOUND && vm->exc_pending) {
        return false;
    }
    *out_recv = CVM_UNBOUND;
    *out_meth = attr;
    return true;
}

CVM_COLD_HELPER static CvmValue cvm_call_slow(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                              CvmValue callee, CvmValue *args, uint32_t argc,
                                              bool decref_callee) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;

    CvmValue res = cvm_call_value(vm, callee, args, argc, NULL);

    for (uint32_t i = 0; i < argc; i++) {
        cvm_decref(vm, args[i]);
    }
    if (decref_callee) {
        cvm_decref(vm, callee);
    }

    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return res;
}

CVM_COLD_HELPER static CvmValue cvm_call_method_pic_slow(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                         CvmValue *new_base, uint8_t argc,
                                                         CvmValue meth_name,
                                                         CvmCodeObject *co, uint32_t pc) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;

    CvmValue receiver = new_base[0];
    CvmValue *call_args = new_base + 1;

    /* Populate method_pic for plain instance methods */
    if (cvm_is_obj(receiver) && cvm_as_obj(receiver)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(receiver);
        CvmType *tp = inst->type;
        if ((tp->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) != 0) {
            CvmValue slot_v = CVM_UNBOUND;
            if (!cvm_instance_get_slot(inst, meth_name, &slot_v, NULL)) {
                CvmValue cls_attr = cvm_type_lookup_mro(tp, meth_name);
                if (cls_attr != CVM_UNBOUND && cvm_is_obj(cls_attr) &&
                    cvm_as_obj(cls_attr)->kind == CVM_OBJ_FUNC) {
                    CvmMethodPICEntry *pics = ensure_method_pic(co);
                    if (pics != NULL && pc < co->code_len) {
                        pics[pc].type_ver = tp->type_version;
                        pics[pc].shape_id = inst->hdr.aux;
                        pics[pc].kind = CVM_METHOD_IC_FUNC;
                        pics[pc].target_fn = cls_attr; /* borrowed, guarded by type_ver */
                    }
                    CvmValue res = cvm_call_value(vm, cls_attr, new_base, (uint32_t)argc + 1U, NULL);
                    for (uint32_t i = 0; i <= (uint32_t)argc; i++) {
                        cvm_decref(vm, new_base[i]);
                    }
                    vm->sp_cursor = prev_sp;
                    vm->active_locals = prev_loc;
                    return res;
                }
            }
        }
    }

    CvmValue attr = cvm_getattr(vm, receiver, meth_name);
    if (attr == CVM_UNBOUND && vm->exc_pending) {
        for (uint32_t i = 0; i <= (uint32_t)argc; i++) {
            cvm_decref(vm, new_base[i]);
        }
        vm->sp_cursor = prev_sp;
        vm->active_locals = prev_loc;
        return CVM_UNBOUND;
    }

    CvmValue res = cvm_call_value(vm, attr, call_args, argc, NULL);
    cvm_decref(vm, attr);
    for (uint32_t i = 0; i <= (uint32_t)argc; i++) {
        cvm_decref(vm, new_base[i]);
    }
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return res;
}

CVM_COLD_HELPER static CvmValue cvm_call_method_kw_slow(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                        CvmValue *ret_slot, uint8_t orig_total,
                                                        CvmValue kwnames_val) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;

    CvmValue receiver = ret_slot[0];
    CvmValue target = ret_slot[1];
    CvmValue *raw_args = ret_slot + 2;

    uint16_t nkw = 0;
    const CvmTuple *kwt = NULL;
    if (cvm_is_obj(kwnames_val) && cvm_as_obj(kwnames_val)->kind == CVM_OBJ_TUPLE) {
        kwt = (const CvmTuple *)cvm_as_obj(kwnames_val);
        nkw = kwt->hdr.aux;
    }
    uint32_t npos = (orig_total >= nkw) ? (uint32_t)(orig_total - nkw) : 0U;

    CvmDict *kwdict = cvm_dict_new(vm, (uint32_t)nkw * 2U + 4U);
    for (uint16_t i = 0; i < nkw; i++) {
        cvm_dict_set(vm, kwdict, kwt->items[i], raw_args[npos + i]);
    }

    CvmValue res = CVM_UNBOUND;
    if (receiver != CVM_UNBOUND) {
        CvmValue *pargs = (CvmValue *)malloc((size_t)(npos + 1U) * sizeof(CvmValue));
        if (!pargs) abort();
        pargs[0] = receiver;
        for (uint32_t i = 0; i < npos; i++) pargs[i + 1U] = raw_args[i];
        res = cvm_call_value(vm, target, pargs, npos + 1U, kwdict);
        free(pargs);
    } else {
        res = cvm_call_value(vm, target, raw_args, npos, kwdict);
    }

    cvm_decref(vm, cvm_from_obj(kwdict));
    if (receiver != CVM_UNBOUND) cvm_decref(vm, receiver);
    cvm_decref(vm, target);
    for (uint8_t i = 0; i < orig_total; i++) cvm_decref(vm, raw_args[i]);

    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return res;
}

CVM_COLD_HELPER static CvmValue cvm_call_method_ex_slow(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                        CvmValue receiver, CvmValue callable,
                                                        CvmValue args_val, CvmValue kw_val) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;

    const CvmValue *seq_items = NULL;
    uint32_t seq_len = 0;
    if (cvm_is_obj(args_val)) {
        if (cvm_as_obj(args_val)->kind == CVM_OBJ_TUPLE) {
            CvmTuple *t = (CvmTuple *)cvm_as_obj(args_val);
            seq_items = t->items;
            seq_len = t->hdr.aux;
        } else if (cvm_as_obj(args_val)->kind == CVM_OBJ_LIST) {
            CvmList *l = (CvmList *)cvm_as_obj(args_val);
            seq_items = l->items;
            seq_len = l->len;
        }
    }

    CvmDict *kwdict = (cvm_is_obj(kw_val) && cvm_as_obj(kw_val)->kind == CVM_OBJ_DICT)
                          ? (CvmDict *)cvm_as_obj(kw_val)
                          : NULL;

    CvmValue res = CVM_UNBOUND;
    if (receiver != CVM_UNBOUND) {
        CvmValue *pargs = (CvmValue *)malloc((size_t)(seq_len + 1U) * sizeof(CvmValue));
        if (!pargs) abort();
        pargs[0] = receiver;
        for (uint32_t i = 0; i < seq_len; i++) pargs[i + 1U] = seq_items[i];
        res = cvm_call_value(vm, callable, pargs, seq_len + 1U, kwdict);
        free(pargs);
    } else {
        res = cvm_call_value(vm, callable, seq_items, seq_len, kwdict);
    }

    if (receiver != CVM_UNBOUND) cvm_decref(vm, receiver);
    cvm_decref(vm, callable);
    cvm_decref(vm, args_val);
    if (kw_val != CVM_NONE && kw_val != CVM_UNBOUND) cvm_decref(vm, kw_val);

    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return res;
}

CVM_COLD_HELPER static CvmValue cvm_build_class_slow(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                     CvmValue body, CvmValue name,
                                                     CvmValue bases, CvmValue kwds) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;

    CvmDict *g = (vm->fp > 0) ? vm->frames[vm->fp - 1].globals : vm->globals;
    CvmValue cls = cvm_build_class(vm, body, name, bases, kwds, g);

    cvm_decref(vm, body);
    cvm_decref(vm, name);
    cvm_decref(vm, bases);
    cvm_decref(vm, kwds);

    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return cls;
}

CVM_COLD_HELPER static void cvm_set_unimpl_exc(CvmVM *vm, uint32_t inst) {
#if __STDC_HOSTED__
    char buf[64];
    snprintf(buf, sizeof(buf), "unimplemented opcode %u", (unsigned)(inst >> 24));
    cvm_set_exception(vm, "NotImplementedError", buf);
#else
    (void)inst;
    cvm_set_exception(vm, "NotImplementedError", "unimplemented opcode");
#endif
}

CVM_COLD_HELPER static void cvm_raise_unbound_local(CvmVM *vm) {
    cvm_set_exception(vm, "UnboundLocalError", "cannot access local variable where it is not associated with a value");
}

/* --- Hot opcode handlers (non-static for objdump inspection) --- */

CVM_OP_CC CvmValue cvm_op_unimpl(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                       CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    cvm_set_unimpl_exc(vm, inst);
    return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
}

CVM_OP_CC CvmValue cvm_op_nop(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                    CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_load_const(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = consts[bx];
    cvm_incref(v);
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_load_fast_unbound_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                              CvmValue *locals, const CvmValue *consts,
                                              uint32_t inst) {
    (void)inst;
    cvm_raise_unbound_local(vm);
    [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
}

CVM_OP_CC CvmValue cvm_op_load_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                          CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = locals[bx];
    if (CVM_UNLIKELY(v == CVM_UNBOUND)) {
        [[clang::musttail]] return cvm_op_load_fast_unbound_cold(vm, ip, sp, locals, consts, inst);
    }
    cvm_incref(v);
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_load_fast_2(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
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
    CVM_DISPATCH_NEXT_SKIP_NOP();
}

CVM_OP_CC CvmValue cvm_op_load_fast_const(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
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
    CVM_DISPATCH_NEXT_SKIP_NOP();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_store_fast_dealloc_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                               CvmValue *locals, const CvmValue *consts,
                                               uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = *--sp;
    CvmValue old = locals[bx];
    locals[bx] = v;
    cvm_decref(vm, old);
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_store_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = *--sp;
    CvmValue old = locals[bx];
    if (cvm_is_obj(old)) {
        CvmObjHeader *h = cvm_as_obj(old);
        uint32_t rc = h->refcnt;
        if (CVM_LIKELY((rc & CVM_OBJ_IMMORTAL) == 0)) {
            if (CVM_UNLIKELY(rc == 1U)) {
                *sp++ = v;
                [[clang::musttail]] return cvm_op_store_fast_dealloc_cold(vm, ip, sp, locals,
                                                                          consts, inst);
            }
            h->refcnt = rc - 1U;
        }
    }
    locals[bx] = v;
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_store_load_fast_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                      CvmValue *locals, const CvmValue *consts,
                                                      uint32_t inst) {
    uint8_t dst = cvm_decode_argB(inst);
    uint8_t src = cvm_decode_argC(inst);
    CvmValue v = sp[-1];
    CvmValue old = locals[dst];
    locals[dst] = v;
    cvm_decref(vm, old);
    CvmValue lv = locals[src];
    cvm_incref(lv);
    sp[-1] = lv;
    if ((*ip >> 24) == CVM_OP_NOP) ip++;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_store_load_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t dst = cvm_decode_argB(inst);
    uint8_t src = cvm_decode_argC(inst);
    CvmValue v = sp[-1];
    CvmValue old = locals[dst];
    if (cvm_is_obj(old)) {
        CvmObjHeader *h = cvm_as_obj(old);
        uint32_t rc = h->refcnt;
        if (CVM_LIKELY((rc & CVM_OBJ_IMMORTAL) == 0)) {
            if (CVM_UNLIKELY(rc == 1U)) {
                [[clang::musttail]] return cvm_op_store_load_fast_cold(vm, ip, sp, locals,
                                                                       consts, inst);
            }
            h->refcnt = rc - 1U;
        }
    }
    locals[dst] = v;
    CvmValue lv = locals[src];
    cvm_incref(lv);
    sp[-1] = lv;
    CVM_DISPATCH_NEXT_SKIP_NOP();
}

CVM_OP_CC CvmValue cvm_op_pop_top(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                        CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue v = *--sp;
    cvm_decref(vm, v);
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_pop_load_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue old = sp[-1];
    cvm_decref(vm, old);
    CvmValue v = locals[bx];
    cvm_incref(v);
    sp[-1] = v;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_dup_top(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                        CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue v = sp[-1];
    cvm_incref(v);
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_load_global_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                  CvmValue *locals, const CvmValue *consts,
                                                  uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue name = consts[bx];
    CvmCodeObject *co = (CvmCodeObject *)vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    CvmDict *g = vm->frames[vm->fp - 1].globals;
    CvmValue v = CVM_UNBOUND;
    if (g != NULL && cvm_dict_get(g, name, &v)) {
        CvmAttrPICEntry *pics = ensure_attr_pic(co);
        if (pics != NULL && pc < co->code_len) {
            CvmAttrPICEntry *e = &pics[pc];
            e->kind = CVM_IC_GLOBAL;
            e->type_ver = (uint64_t)g->version;
            e->next_shape = (CvmShape *)g;
            e->cached_val = v; /* borrowed, guarded by g ptr + g->version */
        }
        cvm_incref(v);
        *sp++ = v;
        CVM_DISPATCH_NEXT();
    }
    v = cvm_load_global_slow(vm, name);
    if (CVM_UNLIKELY(v == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_load_global(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    const CvmCallFrame *f = &vm->frames[vm->fp - 1];
    const CvmCodeObject *co = f->code;
    const CvmAttrPICEntry *pics = co->attr_pic;
    if (CVM_LIKELY(pics != NULL)) {
        uint32_t pc = (uint32_t)((ip - 1) - co->code);
        const CvmAttrPICEntry *e = &pics[pc];
        CvmDict *g = f->globals;
        if (CVM_LIKELY(e->kind == CVM_IC_GLOBAL &&
                       e->next_shape == (CvmShape *)g &&
                       e->type_ver == (uint64_t)g->version)) {
            CvmValue v = e->cached_val;
            cvm_incref(v);
            *sp++ = v;
            CVM_DISPATCH_NEXT();
        }
    }
    [[clang::musttail]] return cvm_op_load_global_cold(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_store_global(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = *--sp;
    cvm_store_global_slow(vm, consts[bx], v);
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_load_name(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                          CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = cvm_load_name_slow(vm, consts[bx]);
    if (CVM_UNLIKELY(v == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_store_name(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = *--sp;
    cvm_store_name_slow(vm, consts[bx], v);
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_load_locals(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmCallFrame *f = &vm->frames[vm->fp - 1];
    CvmDict *d = (f->locals_dict != NULL) ? f->locals_dict : f->globals;
    CvmValue v = cvm_from_obj(d);
    cvm_incref(v);
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_build_class(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t argA = cvm_decode_argA(inst);
    CvmValue kwds = CVM_NONE;
    CvmValue bases, name, body;
    if (argA == 1) {
        kwds  = sp[-1];
        bases = sp[-2];
        name  = sp[-3];
        body  = sp[-4];
        sp -= 4;
    } else {
        bases = sp[-1];
        name  = sp[-2];
        body  = sp[-3];
        sp -= 3;
    }
    CvmValue cls = cvm_build_class_slow(vm, sp, locals, body, name, bases, kwds);
    if (CVM_UNLIKELY(cls == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = cls;
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_load_attr_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                      CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    CvmValue obj = sp[-1];
    const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst_obj = (CvmInstance *)cvm_as_obj(obj);
        const CvmAttrPICEntry *pics = co->attr_pic;
        if (pics != NULL) {
            const CvmAttrPICEntry *e = &pics[pc];
            if (inst_obj->hdr.aux == e->shape_id &&
                inst_obj->type->type_version == e->type_ver) {
                if (e->kind == CVM_IC_INSTANCE_SLOT) {
                    CvmValue v = inst_obj->slots[e->slot_idx];
                    if (v != CVM_UNBOUND) {
                        cvm_incref(v);
                        cvm_decref(vm, obj);
                        sp[-1] = v;
                        CVM_DISPATCH_NEXT();
                    }
                } else if (e->kind == CVM_IC_ATTR_MISS &&
                           (inst_obj->type->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) != 0) {
                    /* GUARDRAIL 4: Tier A `except AttributeError: pass` zero-unwind fast path. */
                    int32_t target_ip = -1;
                    int32_t target_depth = 0;
                    if (cvm_tier_a_check_attr_miss(vm, (CvmCodeObject *)co, pc,
                                                   vm->frames[vm->fp - 1].globals,
                                                   &target_ip, &target_depth)) {
                        cvm_decref(vm, obj);
                        sp--;
                        CvmValue *target_sp = locals + co->num_locals + target_depth;
                        while (sp > target_sp) {
                            cvm_decref(vm, *--sp);
                        }
                        ip = co->code + target_ip;
                        CVM_DISPATCH_NEXT();
                    }
                }
            }
        }
    }
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = cvm_load_attr_slow(vm, sp - 1, locals, obj, consts[bx],
                                    (CvmCodeObject *)co, pc, true);
    if (CVM_UNLIKELY(v == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
    }
    sp[-1] = v;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_load_attr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                          CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    CvmValue obj = sp[-1];
    const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    if (CVM_LIKELY(cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE)) {
        CvmInstance *inst_obj = (CvmInstance *)cvm_as_obj(obj);
        const CvmAttrPICEntry *pics = co->attr_pic;
        if (CVM_LIKELY(pics != NULL)) {
            const CvmAttrPICEntry *e = &pics[pc];
            if (CVM_LIKELY(e->kind == CVM_IC_INSTANCE_SLOT &&
                           inst_obj->hdr.aux == e->shape_id &&
                           inst_obj->type->type_version == e->type_ver)) {
                CvmValue v = inst_obj->slots[e->slot_idx];
                uint32_t rc = inst_obj->hdr.refcnt;
                if (CVM_LIKELY(v != CVM_UNBOUND &&
                               ((rc & CVM_OBJ_IMMORTAL) != 0 || rc > 1U))) {
                    cvm_incref(v);
                    if (CVM_LIKELY((rc & CVM_OBJ_IMMORTAL) == 0)) {
                        inst_obj->hdr.refcnt = rc - 1U;
                    }
                    sp[-1] = v;
                    CVM_DISPATCH_NEXT();
                }
            }
        }
    }
    [[clang::musttail]] return cvm_op_load_attr_cold(vm, ip, sp, locals, consts, inst);
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_load_fast_attr_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                           CvmValue *locals, const CvmValue *consts,
                                           uint32_t inst) {
    uint8_t reg = cvm_decode_argA(inst);
    CvmValue obj = locals[reg];
    const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    /* GUARDRAIL 1: skip trailing OP_NOP emitted by pkg/compiler after OP_LOAD_FAST_ATTR. */
    if ((*ip >> 24) == CVM_OP_NOP) ip++;
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst_obj = (CvmInstance *)cvm_as_obj(obj);
        const CvmAttrPICEntry *pics = co->attr_pic;
        if (pics != NULL) {
            const CvmAttrPICEntry *e = &pics[pc];
            if (e->kind == CVM_IC_ATTR_MISS &&
                inst_obj->hdr.aux == e->shape_id &&
                inst_obj->type->type_version == e->type_ver &&
                (inst_obj->type->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) != 0) {
                /* GUARDRAIL 4: Tier A `except AttributeError: pass` zero-unwind fast path. */
                int32_t target_ip = -1;
                int32_t target_depth = 0;
                if (cvm_tier_a_check_attr_miss(vm, (CvmCodeObject *)co, pc,
                                               vm->frames[vm->fp - 1].globals,
                                               &target_ip, &target_depth)) {
                    CvmValue *target_sp = locals + co->num_locals + target_depth;
                    while (sp > target_sp) {
                        cvm_decref(vm, *--sp);
                    }
                    ip = co->code + target_ip;
                    CVM_DISPATCH_NEXT();
                }
            }
        }
    }
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = cvm_load_attr_slow(vm, sp, locals, obj, consts[bx],
                                    (CvmCodeObject *)co, pc, false);
    if (CVM_UNLIKELY(v == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, co->code + pc + 1, sp, locals,
                                                        consts, 0U);
    }
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_load_fast_attr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                               CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t reg = cvm_decode_argA(inst);
    CvmValue obj = locals[reg];
    const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    if (CVM_LIKELY(cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE)) {
        CvmInstance *inst_obj = (CvmInstance *)cvm_as_obj(obj);
        const CvmAttrPICEntry *pics = co->attr_pic;
        if (CVM_LIKELY(pics != NULL)) {
            const CvmAttrPICEntry *e = &pics[pc];
            if (CVM_LIKELY(e->kind == CVM_IC_INSTANCE_SLOT &&
                           inst_obj->hdr.aux == e->shape_id &&
                           inst_obj->type->type_version == e->type_ver)) {
                CvmValue v = inst_obj->slots[e->slot_idx];
                if (CVM_LIKELY(v != CVM_UNBOUND)) {
                    cvm_incref(v);
                    *sp++ = v;
                    /* GUARDRAIL 1: skip trailing OP_NOP emitted by pkg/compiler. */
                    CVM_DISPATCH_NEXT_SKIP_NOP();
                }
            }
        }
    }
    [[clang::musttail]] return cvm_op_load_fast_attr_cold(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_store_attr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    CvmValue obj = sp[-1];
    CvmValue val = sp[-2];
    sp -= 2;
    const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    if (CVM_LIKELY(cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE)) {
        CvmInstance *inst_obj = (CvmInstance *)cvm_as_obj(obj);
        const CvmAttrPICEntry *pics = co->attr_pic;
        if (CVM_LIKELY(pics != NULL && inst_obj->dict == NULL)) {
            const CvmAttrPICEntry *e = &pics[pc];
            if (CVM_LIKELY(e->kind == CVM_IC_INSTANCE_SLOT &&
                           inst_obj->hdr.aux == e->shape_id &&
                           inst_obj->type->type_version == e->type_ver)) {
                CvmValue old = inst_obj->slots[e->slot_idx];
                inst_obj->slots[e->slot_idx] = val; /* steals val */
                if (old != CVM_UNBOUND) cvm_decref(vm, old);
                cvm_decref(vm, obj);
                CVM_DISPATCH_NEXT();
            }
        }
    }
    uint16_t bx = cvm_decode_argBx(inst);
    if (CVM_UNLIKELY(!cvm_store_attr_slow(vm, sp, locals, obj, consts[bx], val,
                                          (CvmCodeObject *)co, pc, true))) {
        return cvm_unwind_all(vm, sp, locals);
    }
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_store_fast_attr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t reg = cvm_decode_argA(inst);
    CvmValue obj = locals[reg];
    CvmValue val = *--sp;
    const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    if ((*ip >> 24) == CVM_OP_NOP) ip++;
    if (CVM_LIKELY(cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE)) {
        CvmInstance *inst_obj = (CvmInstance *)cvm_as_obj(obj);
        const CvmAttrPICEntry *pics = co->attr_pic;
        if (CVM_LIKELY(pics != NULL && inst_obj->dict == NULL)) {
            const CvmAttrPICEntry *e = &pics[pc];
            if (CVM_LIKELY(e->kind == CVM_IC_INSTANCE_SLOT &&
                           inst_obj->hdr.aux == e->shape_id &&
                           inst_obj->type->type_version == e->type_ver)) {
                CvmValue old = inst_obj->slots[e->slot_idx];
                inst_obj->slots[e->slot_idx] = val; /* steals val */
                if (old != CVM_UNBOUND) cvm_decref(vm, old);
                CVM_DISPATCH_NEXT();
            }
        }
    }
    uint16_t bx = cvm_decode_argBx(inst);
    if (CVM_UNLIKELY(!cvm_store_attr_slow(vm, sp, locals, obj, consts[bx], val,
                                          (CvmCodeObject *)co, pc, false))) {
        return cvm_unwind_all(vm, sp, locals);
    }
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_delete_attr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue obj = *--sp;
    if (CVM_UNLIKELY(!cvm_delete_attr_slow(vm, sp, locals, obj, consts[bx]))) {
        return cvm_unwind_all(vm, sp, locals);
    }
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_load_method(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue obj = sp[-1];
    CvmValue recv = CVM_UNBOUND;
    CvmValue meth = CVM_UNBOUND;
    if (CVM_UNLIKELY(!cvm_load_method_slow(vm, sp - 1, locals, obj, consts[bx], &recv, &meth))) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = recv;
    *sp++ = meth;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_call_method(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t argc = cvm_decode_argA(inst);
    CvmValue *ret_slot = sp - argc - 2;
    CvmValue receiver = ret_slot[0];
    CvmValue callable = ret_slot[1];

    if (CVM_LIKELY(receiver != CVM_UNBOUND && cvm_is_obj(callable) &&
                   cvm_as_obj(callable)->kind == CVM_OBJ_FUNC)) {
        CvmFunc *fn = (CvmFunc *)cvm_as_obj(callable);
        const CvmCodeObject *target = fn->code;
        uint16_t total_args = (uint16_t)(argc + 1U);
        uint32_t fp = vm->fp;
        CvmValue *new_sp = ret_slot + target->num_locals;
        if (CVM_LIKELY(target->fast_call_ok &&
                       total_args == target->num_params &&
                       fn->defaults == NULL && fn->kwdefaults == NULL &&
                       fp < vm->max_frames &&
                       new_sp + target->max_stack <= vm->stack_limit)) {
            /* Shift args[0..argc-1] down over callable so [receiver, arg0, ...] are contiguous. */
            for (uint8_t i = 0; i < argc; i++) {
                ret_slot[1 + i] = ret_slot[2 + i];
            }
            cvm_decref(vm, callable);

            CvmCallFrame *f = &vm->frames[fp];
            f->ip = ip;
            f->code = target;
            f->locals = locals;
            f->consts = consts;
            f->globals = fn->globals;
            f->locals_dict = NULL;
            f->ret_slot = ret_slot;
            f->cells = NULL;
            f->active_gen = NULL;
            f->callee_num_locals = target->num_locals;
            f->num_cells = 0;
            f->stop_on_return = 0;
            f->cells_owned = 0;
            vm->fp = fp + 1;

            for (uint16_t i = total_args; i < target->num_locals; i++) {
                ret_slot[i] = CVM_UNBOUND;
            }
            locals = ret_slot;
            sp = new_sp;
            ip = target->code;
            consts = target->consts;
            CVM_DISPATCH_NEXT();
        }
    }

    /* Slow path: bound receiver or unbound callable */
    CvmValue res = CVM_UNBOUND;
    if (receiver != CVM_UNBOUND) {
        for (uint8_t i = 0; i < argc; i++) {
            ret_slot[1 + i] = ret_slot[2 + i];
        }
        res = cvm_call_slow(vm, ret_slot + argc + 1, locals, callable, ret_slot,
                            (uint32_t)argc + 1U, true);
    } else {
        res = cvm_call_slow(vm, sp, locals, callable, ret_slot + 2, argc, true);
    }
    if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, ret_slot, locals);
    }
    *ret_slot = res;
    sp = ret_slot + 1;
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_call_method_pic_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                            CvmValue *locals, const CvmValue *consts,
                                            uint32_t inst) {
    uint8_t argc = cvm_decode_argA(inst);
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue *new_base = sp - argc - 1;
    const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    CvmValue res = cvm_call_method_pic_slow(vm, sp, locals, new_base, argc, consts[bx],
                                            (CvmCodeObject *)co, pc);
    if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, new_base, locals, consts, 0U);
    }
    *new_base = res;
    sp = new_base + 1;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_call_method_pic(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t argc = cvm_decode_argA(inst);
    CvmValue receiver = sp[-(ptrdiff_t)argc - 1];
    const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);

    if (CVM_LIKELY(cvm_is_obj(receiver) && cvm_as_obj(receiver)->kind == CVM_OBJ_INSTANCE)) {
        CvmInstance *inst_obj = (CvmInstance *)cvm_as_obj(receiver);
        const CvmMethodPICEntry *pics = co->method_pic;
        if (CVM_LIKELY(pics != NULL)) {
            const CvmMethodPICEntry *e = &pics[pc];
            if (CVM_LIKELY(e->kind == CVM_METHOD_IC_FUNC &&
                           inst_obj->hdr.aux == e->shape_id &&
                           inst_obj->type->type_version == e->type_ver)) {
                CvmFunc *fn = (CvmFunc *)cvm_as_obj(e->target_fn);
                const CvmCodeObject *target = fn->code;
                uint16_t total_args = (uint16_t)(argc + 1U);
                if (CVM_LIKELY(target->fast_call_ok &&
                               total_args == target->num_params &&
                               fn->defaults == NULL && fn->kwdefaults == NULL &&
                               vm->fp < vm->max_frames &&
                               sp + ((size_t)target->num_locals + (size_t)target->max_stack) <=
                                   vm->stack_limit)) {
                    uint32_t fp = vm->fp;
                    CvmCallFrame *f = &vm->frames[fp];
                    CvmValue *new_base = sp - total_args;
                    f->ip = ip;
                    f->code = target;
                    f->locals = locals;
                    f->consts = consts;
                    f->globals = fn->globals;
                    f->locals_dict = NULL;
                    f->ret_slot = new_base;
                    f->cells = NULL;
                    f->active_gen = NULL;
                    f->callee_num_locals = target->num_locals;
                    f->num_cells = 0;
                    f->stop_on_return = 0;
                    f->cells_owned = 0;
                    vm->fp = fp + 1U;
                    locals = new_base;
                    ip = target->code;
                    consts = target->consts;
                    CvmValue *new_sp = new_base + target->num_locals;
#if defined(__clang__)
#pragma clang loop vectorize(disable) unroll(disable)
#endif
                    for (CvmValue *p = sp; p < new_sp; p++) {
                        *p = CVM_UNBOUND;
                    }
                    sp = new_sp;
                    CVM_DISPATCH_NEXT();
                }
            }
        }
    }

    [[clang::musttail]] return cvm_op_call_method_pic_cold(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_call_method_kw(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                               CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t orig_total = cvm_decode_argA(inst);
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue *ret_slot = sp - orig_total - 2;
    CvmValue res = cvm_call_method_kw_slow(vm, sp, locals, ret_slot, orig_total, consts[bx]);
    if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, ret_slot, locals);
    }
    *ret_slot = res;
    sp = ret_slot + 1;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_call_method_ex(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                               CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    bool has_kw = (cvm_decode_argA(inst) & 1U) != 0;
    CvmValue kw_val = CVM_NONE;
    CvmValue args_val, callable, receiver;
    if (has_kw) {
        kw_val   = sp[-1];
        args_val = sp[-2];
        callable = sp[-3];
        receiver = sp[-4];
        sp -= 4;
    } else {
        args_val = sp[-1];
        callable = sp[-2];
        receiver = sp[-3];
        sp -= 3;
    }
    CvmValue res = cvm_call_method_ex_slow(vm, sp, locals, receiver, callable, args_val, kw_val);
    if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = res;
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_binary_add_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                 CvmValue *locals, const CvmValue *consts,
                                                 uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    CvmValue r = cvm_add_slow(vm, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_binary_add(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        int64_t r = cvm_as_smi(a) + cvm_as_smi(b);
        if (CVM_LIKELY(cvm_smi_fits(r))) {
            sp--;
            sp[-1] = cvm_from_smi(r);
            CVM_DISPATCH_NEXT();
        }
    }
    [[clang::musttail]] return cvm_op_binary_add_cold(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_binary_sub(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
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

CVM_OP_CC CvmValue cvm_op_binary_mul(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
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

CVM_OP_CC CvmValue cvm_op_binary_lshift(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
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

CVM_OP_CC CvmValue cvm_op_unary_negative(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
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
    CvmValue r = cvm_neg_slow(vm, a);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_unary_positive(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                               CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue a = sp[-1];
    if (CVM_LIKELY(cvm_is_smi(a))) {
        CVM_DISPATCH_NEXT();
    }
    CvmValue r = cvm_pos_slow(vm, a);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_unary_invert(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue a = sp[-1];
    if (CVM_LIKELY(cvm_is_smi(a))) {
        int64_t v = ~cvm_as_smi(a);
        if (CVM_LIKELY(cvm_smi_fits(v))) {
            sp[-1] = cvm_from_smi(v);
            CVM_DISPATCH_NEXT();
        }
    }
    CvmValue r = cvm_invert_slow(vm, a);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_binary_true_div(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    CvmValue r = cvm_truediv_slow(vm, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_binary_floor_div(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                 CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        int64_t ia = cvm_as_smi(a), ib = cvm_as_smi(b);
        if (CVM_LIKELY(ib != 0)) {
            int64_t q = ia / ib;
            int64_t rem = ia % ib;
            if (rem != 0 && ((rem < 0) != (ib < 0))) q--;
            if (CVM_LIKELY(cvm_smi_fits(q))) {
                sp[-1] = cvm_from_smi(q);
                CVM_DISPATCH_NEXT();
            }
        }
    }
    CvmValue r = cvm_floordiv_slow(vm, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_binary_mod(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        int64_t ia = cvm_as_smi(a), ib = cvm_as_smi(b);
        if (CVM_LIKELY(ib != 0)) {
            int64_t rem = ia % ib;
            if (rem != 0 && ((rem < 0) != (ib < 0))) rem += ib;
            sp[-1] = cvm_from_smi(rem);
            CVM_DISPATCH_NEXT();
        }
    }
    CvmValue r = cvm_mod_slow(vm, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_binary_pow(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    CvmValue r = cvm_pow_slow(vm, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_binary_rshift(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        int64_t ia = cvm_as_smi(a), ib = cvm_as_smi(b);
        if (CVM_LIKELY(ib >= 0 && ib < 61)) {
            sp[-1] = cvm_from_smi(ia >> ib);
            CVM_DISPATCH_NEXT();
        }
    }
    CvmValue r = cvm_rshift_slow(vm, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_binary_and(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        sp[-1] = cvm_from_smi(cvm_as_smi(a) & cvm_as_smi(b));
        CVM_DISPATCH_NEXT();
    }
    CvmValue r = cvm_and_slow(vm, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_binary_or(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                          CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        sp[-1] = cvm_from_smi(cvm_as_smi(a) | cvm_as_smi(b));
        CVM_DISPATCH_NEXT();
    }
    CvmValue r = cvm_or_slow(vm, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_binary_xor(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        sp[-1] = cvm_from_smi(cvm_as_smi(a) ^ cvm_as_smi(b));
        CVM_DISPATCH_NEXT();
    }
    CvmValue r = cvm_xor_slow(vm, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_unary_not_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                CvmValue *locals, const CvmValue *consts,
                                                uint32_t inst) {
    (void)inst;
    CvmValue a = sp[-1];
    bool t = cvm_val_truthy(a);
    cvm_decref(vm, a);
    sp[-1] = cvm_from_bool(!t);
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_unary_not(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                          CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    CvmValue a = sp[-1];
    if (CVM_LIKELY(cvm_is_smi(a))) {
        sp[-1] = cvm_from_bool(a == CVM_TAG_SMI);
        CVM_DISPATCH_NEXT();
    }
    if (a == CVM_FALSE || a == CVM_NONE) {
        sp[-1] = CVM_TRUE;
        CVM_DISPATCH_NEXT();
    }
    if (a == CVM_TRUE) {
        sp[-1] = CVM_FALSE;
        CVM_DISPATCH_NEXT();
    }
    [[clang::musttail]] return cvm_op_unary_not_cold(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_compare_lt(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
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

static inline bool cvm_try_smi_tuple_cmp(const CvmTuple *ta, const CvmTuple *tb, int *out_cmp) {
    uint16_t la = ta->hdr.aux;
    uint16_t lb = tb->hdr.aux;
    if (la == lb && (la == 2U || la == 3U)) {
        CvmValue a0 = ta->items[0], b0 = tb->items[0];
        if (CVM_LIKELY(cvm_is_smi(a0) && cvm_is_smi(b0))) {
            if (a0 != b0) {
                int64_t ia = cvm_as_smi(a0), ib = cvm_as_smi(b0);
                *out_cmp = (ia > ib) - (ia < ib);
                return true;
            }
            CvmValue a1 = ta->items[1], b1 = tb->items[1];
            if (CVM_LIKELY(cvm_is_smi(a1) && cvm_is_smi(b1))) {
                if (a1 != b1) {
                    int64_t ia = cvm_as_smi(a1), ib = cvm_as_smi(b1);
                    *out_cmp = (ia > ib) - (ia < ib);
                    return true;
                }
                if (la == 2U) {
                    *out_cmp = 0;
                    return true;
                }
                CvmValue a2 = ta->items[2], b2 = tb->items[2];
                if (CVM_LIKELY(cvm_is_smi(a2) && cvm_is_smi(b2))) {
                    int64_t ia = cvm_as_smi(a2), ib = cvm_as_smi(b2);
                    *out_cmp = (ia > ib) - (ia < ib);
                    return true;
                }
            }
        }
    }
    return false;
}

static inline bool cvm_cmp_result_from_order(int ord, uint8_t cmp_op) {
    switch ((CvmCompareOp)cmp_op) {
    case CVM_CMP_LT:  return ord < 0;
    case CVM_CMP_LTE: return ord <= 0;
    case CVM_CMP_EQ:  return ord == 0;
    case CVM_CMP_NEQ: return ord != 0;
    case CVM_CMP_GT:  return ord > 0;
    case CVM_CMP_GTE: return ord >= 0;
    default:          return false;
    }
}

CVM_OP_CC CvmValue cvm_op_compare_op(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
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
    if (cvm_is_obj(a) && cvm_is_obj(b) && cmp_op <= CVM_CMP_GTE) {
        const CvmObjHeader *ha = cvm_as_obj(a);
        const CvmObjHeader *hb = cvm_as_obj(b);
        int ord = 0;
        if (ha->kind == CVM_OBJ_TUPLE && hb->kind == CVM_OBJ_TUPLE &&
            cvm_try_smi_tuple_cmp((const CvmTuple *)ha, (const CvmTuple *)hb, &ord)) {
            bool res = cvm_cmp_result_from_order(ord, cmp_op);
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            sp[-1] = cvm_from_bool(res);
            CVM_DISPATCH_NEXT();
        }
    }
    CvmValue r = cvm_compare_slow(vm, a, b, cmp_op);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_compare_jump_if_false_cold(CvmVM *vm, const uint32_t *ip,
                                                            CvmValue *sp, CvmValue *locals,
                                                            const CvmValue *consts, uint32_t inst) {
    uint8_t cmp_op = cvm_decode_argA(inst);
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp -= 2;
    CvmValue cv = cvm_compare_slow(vm, a, b, cmp_op);
    if (CVM_UNLIKELY(cv == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    if (cv != CVM_TRUE) {
        ip = vm->frames[vm->fp - 1].code->code + target;
    } else if ((*ip >> 24) == CVM_OP_NOP) {
        ip++;
    }
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_compare_jump_if_false(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                      CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t cmp_op = cvm_decode_argA(inst);
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b) && cmp_op <= CVM_CMP_GTE)) {
        sp -= 2;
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
        if (!res) {
            ip = vm->frames[vm->fp - 1].code->code + target;
        } else if ((*ip >> 24) == CVM_OP_NOP) {
            ip++;
        }
        CVM_DISPATCH_NEXT();
    }
    if (cvm_is_obj(a) && cvm_is_obj(b) && cmp_op <= CVM_CMP_GTE &&
        cvm_as_obj(a)->kind == CVM_OBJ_TUPLE && cvm_as_obj(b)->kind == CVM_OBJ_TUPLE) {
        CvmObjHeader *ha = cvm_as_obj(a);
        CvmObjHeader *hb = cvm_as_obj(b);
        int ord = 0;
        if (CVM_LIKELY(cvm_try_smi_tuple_cmp((const CvmTuple *)ha, (const CvmTuple *)hb, &ord))) {
            uint32_t rca = ha->refcnt;
            uint32_t rcb = hb->refcnt;
            bool a_fast = ((rca & CVM_OBJ_IMMORTAL) != 0) || rca > 1U ||
                          ((ha->flags & CVM_FLAG_GC_TRACKED) == 0 &&
                           cvm_hdr_size_cls(ha) < CVM_SLAB_NUM_CLASSES && ha != hb);
            bool b_fast = ((rcb & CVM_OBJ_IMMORTAL) != 0) || rcb > 1U ||
                          ((hb->flags & CVM_FLAG_GC_TRACKED) == 0 &&
                           cvm_hdr_size_cls(hb) < CVM_SLAB_NUM_CLASSES && ha != hb);
            if (CVM_LIKELY(a_fast && b_fast)) {
                sp -= 2;
                bool res = cvm_cmp_result_from_order(ord, cmp_op);
                if ((rca & CVM_OBJ_IMMORTAL) == 0) {
                    if (rca > 1U) {
                        ha->refcnt = rca - 1U;
                    } else {
                        uint8_t cls = cvm_hdr_size_cls(ha);
                        void *raw = (void *)cvm_obj_to_gc(ha);
                        *(void **)raw = vm->alloc.freelist[cls];
                        vm->alloc.freelist[cls] = raw;
                        vm->alloc.live_objects--;
                        vm->alloc.live_bytes -= (size_t)(cls + 1U) * 16U;
                    }
                }
                if ((rcb & CVM_OBJ_IMMORTAL) == 0) {
                    if (rcb > 1U) {
                        hb->refcnt = rcb - 1U;
                    } else {
                        uint8_t cls = cvm_hdr_size_cls(hb);
                        void *raw = (void *)cvm_obj_to_gc(hb);
                        *(void **)raw = vm->alloc.freelist[cls];
                        vm->alloc.freelist[cls] = raw;
                        vm->alloc.live_objects--;
                        vm->alloc.live_bytes -= (size_t)(cls + 1U) * 16U;
                    }
                }
                if (!res) {
                    ip = vm->frames[vm->fp - 1].code->code + target;
                } else if ((*ip >> 24) == CVM_OP_NOP) {
                    ip++;
                }
                CVM_DISPATCH_NEXT();
            }
        }
    }
    [[clang::musttail]] return cvm_op_compare_jump_if_false_cold(vm, ip, sp, locals, consts, inst);
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_jump_breaker_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                   CvmValue *locals, const CvmValue *consts,
                                                   uint32_t inst) {
    cvm_handle_eval_breaker(vm);
    uint16_t target = cvm_decode_argBx(inst);
    ip = vm->frames[vm->fp - 1].code->code + target;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_jump(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                     CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    const uint32_t *target_ip = vm->frames[vm->fp - 1].code->code + target;
    if (target_ip < ip) {
        if (CVM_UNLIKELY(vm->eval_breaker != 0)) {
            [[clang::musttail]] return cvm_op_jump_breaker_cold(vm, ip, sp, locals, consts, inst);
        }
    }
    ip = target_ip;
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_jump_if_false_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                    CvmValue *locals, const CvmValue *consts,
                                                    uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue v = *--sp;
    bool truth = cvm_val_truthy(v);
    cvm_decref(vm, v);
    if (!truth) {
        ip = vm->frames[vm->fp - 1].code->code + target;
    }
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_jump_if_false(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue v = sp[-1];
    if (CVM_LIKELY(cvm_is_smi(v))) {
        sp--;
        if (v == CVM_TAG_SMI) {
            ip = vm->frames[vm->fp - 1].code->code + target;
        }
        CVM_DISPATCH_NEXT();
    }
    if (v == CVM_FALSE || v == CVM_NONE) {
        sp--;
        ip = vm->frames[vm->fp - 1].code->code + target;
        CVM_DISPATCH_NEXT();
    }
    if (v == CVM_TRUE) {
        sp--;
        CVM_DISPATCH_NEXT();
    }
    [[clang::musttail]] return cvm_op_jump_if_false_cold(vm, ip, sp, locals, consts, inst);
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_jump_if_true_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                   CvmValue *locals, const CvmValue *consts,
                                                   uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue v = *--sp;
    bool truth = cvm_val_truthy(v);
    cvm_decref(vm, v);
    if (truth) {
        ip = vm->frames[vm->fp - 1].code->code + target;
    }
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_jump_if_true(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue v = sp[-1];
    if (CVM_LIKELY(cvm_is_smi(v))) {
        sp--;
        if (v != CVM_TAG_SMI) {
            ip = vm->frames[vm->fp - 1].code->code + target;
        }
        CVM_DISPATCH_NEXT();
    }
    if (v == CVM_TRUE) {
        sp--;
        ip = vm->frames[vm->fp - 1].code->code + target;
        CVM_DISPATCH_NEXT();
    }
    if (v == CVM_FALSE || v == CVM_NONE) {
        sp--;
        CVM_DISPATCH_NEXT();
    }
    [[clang::musttail]] return cvm_op_jump_if_true_cold(vm, ip, sp, locals, consts, inst);
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_build_tuple_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                        CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t n = cvm_decode_argBx(inst);
    CvmValue *base = sp - n;
    CvmValue tup = cvm_build_tuple_helper(vm, base, n);
    base[0] = tup;
    sp = base + 1;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_build_tuple(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t n = cvm_decode_argBx(inst);
    if (CVM_LIKELY(n == 2U || n == 3U)) {
        /* 2-tuple (40 B) and 3-tuple (48 B) both fit slab class 2 (48 B). */
        void *raw = vm->alloc.freelist[2];
        if (CVM_LIKELY(raw != NULL)) {
            vm->alloc.freelist[2] = *(void **)raw;
            vm->alloc.live_objects++;
            vm->alloc.live_bytes += 48U;
            CvmGCHead *gc = (CvmGCHead *)raw;
            CvmTuple *t = (CvmTuple *)cvm_gc_to_obj(gc);
            CvmValue *base = sp - n;
            CvmValue v0 = base[0];
            CvmValue v1 = base[1];
            t->items[0] = v0;
            t->items[1] = v1;
            bool has_obj = ((v0 & CVM_TAG_MASK) == CVM_TAG_OBJ) ||
                           ((v1 & CVM_TAG_MASK) == CVM_TAG_OBJ);
            if (n == 3U) {
                CvmValue v2 = base[2];
                t->items[2] = v2;
                has_obj = has_obj || ((v2 & CVM_TAG_MASK) == CVM_TAG_OBJ);
            }
            if (CVM_LIKELY(!has_obj)) {
                cvm_hdr_init(&t->hdr, CVM_OBJ_TUPLE, 0U, 2U, n);
            } else {
                CvmGCHead *head = &vm->gc.gens[0].head;
                CvmGCHead *tail = (CvmGCHead *)(head->gc_prev_gen & ~(uintptr_t)3U);
                gc->gc_next = head;
                gc->gc_prev_gen = (uintptr_t)tail & ~(uintptr_t)3U;
                tail->gc_next = gc;
                head->gc_prev_gen = (uintptr_t)gc & ~(uintptr_t)3U;
                vm->gc.gens[0].count++;
                cvm_hdr_init(&t->hdr, CVM_OBJ_TUPLE, CVM_FLAG_GC_TRACKED, 2U, n);
            }
            base[0] = cvm_from_obj(t);
            sp = base + 1;
            CVM_DISPATCH_NEXT();
        }
    }
    [[clang::musttail]] return cvm_op_build_tuple_cold(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_build_list(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t n = cvm_decode_argBx(inst);
    CvmValue *base = sp - n;
    CvmValue lst = cvm_build_list_helper(vm, base, n);
    base[0] = lst;
    sp = base + 1;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_build_map(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                          CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t pairs = cvm_decode_argBx(inst);
    CvmValue *base = sp - ((size_t)pairs * 2U);
    CvmValue d = cvm_build_map_helper(vm, base, pairs);
    base[0] = d;
    sp = base + 1;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_build_const_key_map(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                    CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t n = cvm_decode_argBx(inst);
    CvmValue keys_tup = sp[-1];
    CvmValue *vals = sp - 1 - n;
    CvmValue d = cvm_build_const_key_map_helper(vm, ip, vals, keys_tup, n);
    vals[0] = d;
    sp = vals + 1;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_binary_subscr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue key = sp[-1];
    CvmValue cont = sp[-2];
    sp--;
    if (CVM_LIKELY(cvm_is_obj(cont) && cvm_is_smi(key))) {
        int64_t idx = cvm_as_smi(key);
        const CvmObjHeader *h = cvm_as_obj(cont);
        if (CVM_LIKELY(idx >= 0)) {
            if (h->kind == CVM_OBJ_TUPLE && (uint64_t)idx < (uint64_t)h->aux) {
                CvmValue r = ((const CvmTuple *)h)->items[(uint32_t)idx];
                cvm_incref(r);
                cvm_decref(vm, cont);
                sp[-1] = r;
                CVM_DISPATCH_NEXT();
            }
            if (h->kind == CVM_OBJ_LIST) {
                const CvmList *lst = (const CvmList *)h;
                if ((uint64_t)idx < (uint64_t)lst->len) {
                    CvmValue r = lst->items[(uint32_t)idx];
                    cvm_incref(r);
                    cvm_decref(vm, cont);
                    sp[-1] = r;
                    CVM_DISPATCH_NEXT();
                }
            }
        }
    }
    CvmValue r = cvm_subscr_slow(vm, cont, key);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_store_subscr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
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

CVM_COLD_HELPER static CvmValue cvm_make_func_ex_helper(CvmVM *vm, CvmValue **sp_io, uint32_t inst) {
    CvmValue *sp = *sp_io;
    uint8_t flags = cvm_decode_argA(inst);
    uint16_t bx = cvm_decode_argBx(inst);

    CvmValue code_val = *--sp;
    CvmTuple *closure = NULL;
    CvmTuple *direct_captures = NULL;
    if ((flags & 0x01U) != 0) {
        sp -= bx;
        closure = cvm_tuple_new(vm, bx);
        for (uint16_t i = 0; i < bx; i++) {
            closure->items[i] = sp[i]; /* steals stack ref */
        }
    } else if ((flags & 0x10U) != 0) {
        sp -= bx;
        direct_captures = cvm_tuple_new(vm, bx);
        for (uint16_t i = 0; i < bx; i++) {
            direct_captures->items[i] = sp[i]; /* steals stack ref */
        }
    }

    CvmValue kwdef_val = CVM_NONE;
    CvmDict *kwdefaults = NULL;
    if ((flags & 0x08U) != 0) {
        kwdef_val = *--sp;
        if (cvm_is_obj(kwdef_val) && cvm_as_obj(kwdef_val)->kind == CVM_OBJ_DICT) {
            kwdefaults = (CvmDict *)cvm_as_obj(kwdef_val);
        }
    }

    CvmValue def_val = CVM_NONE;
    CvmTuple *defaults = NULL;
    if ((flags & 0x02U) != 0) {
        def_val = *--sp;
        if (cvm_is_obj(def_val) && cvm_as_obj(def_val)->kind == CVM_OBJ_TUPLE) {
            defaults = (CvmTuple *)cvm_as_obj(def_val);
        }
    }

    if ((flags & 0x04U) != 0) {
        CvmValue ann = *--sp;
        cvm_decref(vm, ann);
    }

    *sp_io = sp;

    if (!cvm_is_obj(code_val) || cvm_as_obj(code_val)->kind != CVM_OBJ_CODE) {
        cvm_decref(vm, code_val);
        if (closure != NULL) cvm_decref(vm, cvm_from_obj(closure));
        if (direct_captures != NULL) cvm_decref(vm, cvm_from_obj(direct_captures));
        cvm_decref(vm, kwdef_val);
        cvm_decref(vm, def_val);
        cvm_set_exception(vm, "TypeError", "MAKE_FUNCTION expects code object");
        return CVM_UNBOUND;
    }

    CvmCodeObject *co = (CvmCodeObject *)cvm_as_obj(code_val);
    CvmDict *g = (vm->fp > 0 && vm->frames[vm->fp - 1].globals != NULL)
                     ? vm->frames[vm->fp - 1].globals
                     : vm->globals;
    CvmFunc *fn = cvm_func_new_ex(vm, co, g, co->name, defaults, kwdefaults,
                                  closure, direct_captures);
    cvm_decref(vm, code_val);
    if (closure != NULL) cvm_decref(vm, cvm_from_obj(closure));
    if (direct_captures != NULL) cvm_decref(vm, cvm_from_obj(direct_captures));
    cvm_decref(vm, kwdef_val);
    cvm_decref(vm, def_val);
    return cvm_from_obj(fn);
}

CVM_OP_CC CvmValue cvm_op_make_function(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    CvmValue fn = cvm_make_func_ex_helper(vm, &sp, inst);
    if (CVM_UNLIKELY(fn == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = fn;
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_call_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                           CvmValue *locals, const CvmValue *consts,
                                           uint32_t inst) {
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
    if (cvm_is_obj(callee)) {
        CvmObjHeader *h = cvm_as_obj(callee);
        if (h->kind == CVM_OBJ_FUNC) {
            CvmFunc *fn = (CvmFunc *)h;
            const CvmCodeObject *target = fn->code;
            uint32_t fp = vm->fp;
            CvmValue *new_sp = arg_base + target->num_locals;
            if (fp >= vm->max_frames || new_sp + target->max_stack > vm->stack_limit) {
                cvm_set_exception(vm, "RecursionError", "maximum recursion depth exceeded");
                [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
            }
        }
        CvmValue res = cvm_call_slow(vm, sp, locals, callee, arg_base, argc, callee_on_stack);
        if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
            [[clang::musttail]] return cvm_unwind_exception(vm, ip, ret_slot, locals, consts, 0U);
        }
        *ret_slot = res;
        sp = ret_slot + 1;
        CVM_DISPATCH_NEXT();
    }
    cvm_set_exception(vm, "TypeError", "object is not callable");
    [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
}

CVM_OP_CC CvmValue cvm_op_call(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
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
            uint32_t callee_rc = h->refcnt;
            bool callee_decref_safe = !callee_on_stack ||
                                      (callee_rc & CVM_OBJ_IMMORTAL) != 0 || callee_rc > 1U;
            if (CVM_LIKELY(target->fast_call_ok &&
                           argc == target->num_params &&
                           fn->defaults == NULL && fn->kwdefaults == NULL &&
                           callee_decref_safe &&
                           fp < vm->max_frames &&
                           new_sp + target->max_stack <= vm->stack_limit)) {
                CvmCallFrame *f = &vm->frames[fp];
                f->ip = ip;
                f->code = target;
                f->locals = locals;
                f->consts = consts;
                f->globals = fn->globals;
                f->locals_dict = NULL;
                f->ret_slot = ret_slot;
                f->cells = NULL;
                f->active_gen = NULL;
                f->callee_num_locals = target->num_locals;
                f->num_cells = 0;
                f->stop_on_return = 0;
                f->cells_owned = 0;
                vm->fp = fp + 1;

                /* Release stack-owned callee ref now that target frame is pinned. */
                if (callee_on_stack) {
                    if ((callee_rc & CVM_OBJ_IMMORTAL) == 0) {
                        h->refcnt = callee_rc - 1U;
                    }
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
        }
    }
    [[clang::musttail]] return cvm_op_call_cold(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_call_hasattr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    [[clang::musttail]] return cvm_op_call(vm, ip, sp, locals, consts, inst);
}

/* GUARDRAIL 4: Tier A fast path for 2-arg getattr(obj, name) inside `except AttributeError: pass`. */
CVM_COLD_HELPER static bool cvm_getattr_try_tier_a(CvmVM *vm, CvmCodeObject *co, uint32_t pc,
                                                   CvmDict *globals, CvmValue callee,
                                                   CvmValue obj, CvmValue name,
                                                   int32_t *out_target_ip,
                                                   int32_t *out_stack_depth) {
    if (!cvm_is_obj(callee) || cvm_as_obj(callee)->kind != CVM_OBJ_BUILTIN_FN) {
        return false;
    }
    const CvmBuiltinFn *bf = (const CvmBuiltinFn *)cvm_as_obj(callee);
    char tmp[7];
    const char *p = NULL;
    uint32_t len = 0;
    if (!cvm_str_view(bf->name, tmp, &p, &len) || len != 7 || memcmp(p, "getattr", 7) != 0) {
        return false;
    }
    if (!cvm_is_obj(obj) || cvm_as_obj(obj)->kind != CVM_OBJ_INSTANCE) {
        return false;
    }
    const CvmInstance *inst_obj = (const CvmInstance *)cvm_as_obj(obj);
    if ((inst_obj->type->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) == 0) {
        return false;
    }
    CvmValue dummy = CVM_UNBOUND;
    uint16_t slot_idx = 0;
    if (cvm_instance_get_slot(inst_obj, name, &dummy, &slot_idx)) return false;
    if (inst_obj->dict != NULL && cvm_dict_get(inst_obj->dict, name, &dummy)) return false;
    if (cvm_type_lookup_mro(inst_obj->type, name) != CVM_UNBOUND) return false;
    return cvm_tier_a_check_attr_miss(vm, co, pc, globals, out_target_ip, out_stack_depth);
}

CVM_OP_CC CvmValue cvm_op_call_getattr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t argc = cvm_decode_argA(inst);
    if (argc == 2) {
        uint16_t bx = cvm_decode_argBx(inst);
        CvmValue *arg_base = sp - 2;
        CvmValue *ret_slot = arg_base - 1;
        CvmValue callee = *ret_slot;
        bool callee_on_stack = true;
        const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
        if (bx != CVM_CALL_FROM_STACK && bx < co->consts_len) {
            callee = consts[bx];
            ret_slot = arg_base;
            callee_on_stack = false;
        }
        uint32_t pc = (uint32_t)((ip - 1) - co->code);
        int32_t target_ip = -1;
        int32_t target_depth = 0;
        if (cvm_getattr_try_tier_a(vm, (CvmCodeObject *)co, pc, vm->frames[vm->fp - 1].globals,
                                   callee, arg_base[0], arg_base[1],
                                   &target_ip, &target_depth)) {
            cvm_decref(vm, arg_base[0]);
            cvm_decref(vm, arg_base[1]);
            if (callee_on_stack) cvm_decref(vm, callee);
            sp = ret_slot;
            CvmValue *target_sp = locals + co->num_locals + target_depth;
            while (sp > target_sp) {
                cvm_decref(vm, *--sp);
            }
            ip = co->code + target_ip;
            CVM_DISPATCH_NEXT();
        }
    }
    [[clang::musttail]] return cvm_op_call(vm, ip, sp, locals, consts, inst);
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_return_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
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
    if (CVM_UNLIKELY(f->active_gen != NULL)) {
        CvmGenerator *gen = f->active_gen;
        cvm_gen_release_frame_buf(vm, gen);
        gen->state = CVM_GEN_CLOSED;
        cvm_raise_stop_iteration(vm, ret);
        cvm_decref(vm, ret);
        return CVM_UNBOUND;
    }
    if (CVM_UNLIKELY(f->cells_owned)) {
        cvm_frame_free_cells(vm, f);
    }
    if (CVM_UNLIKELY(f->stop_on_return)) {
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

CVM_OP_CC CvmValue cvm_op_return(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                       CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    uint32_t fp = vm->fp - 1U;
    CvmCallFrame *f = &vm->frames[fp];
    if (CVM_UNLIKELY(f->active_gen != NULL || f->cells_owned || f->stop_on_return)) {
        [[clang::musttail]] return cvm_op_return_cold(vm, ip, sp, locals, consts, inst);
    }
    uint16_t nloc = f->callee_num_locals;
#if defined(__clang__)
#pragma clang loop vectorize(disable) unroll(disable)
#endif
    for (uint16_t i = 0; i < nloc; i++) {
        CvmValue lv = locals[i];
        if (cvm_is_obj(lv)) {
            CvmObjHeader *h = cvm_as_obj(lv);
            uint32_t rc = h->refcnt;
            if (CVM_LIKELY((rc & CVM_OBJ_IMMORTAL) == 0)) {
                if (CVM_UNLIKELY(rc == 1U)) {
                    uint8_t cls = cvm_hdr_size_cls(h);
                    if (CVM_LIKELY(h->kind == CVM_OBJ_TUPLE &&
                                   (h->flags & CVM_FLAG_GC_TRACKED) == 0 &&
                                   cls < CVM_SLAB_NUM_CLASSES)) {
                        void *raw = (void *)cvm_obj_to_gc(h);
                        *(void **)raw = vm->alloc.freelist[cls];
                        vm->alloc.freelist[cls] = raw;
                        vm->alloc.live_objects--;
                        vm->alloc.live_bytes -= (size_t)(cls + 1U) * 16U;
                    } else {
                        for (uint16_t k = 0; k < i; k++) locals[k] = CVM_UNBOUND;
                        [[clang::musttail]] return cvm_op_return_cold(vm, ip, sp, locals, consts,
                                                                      inst);
                    }
                } else {
                    h->refcnt = rc - 1U;
                }
            }
        }
    }
    CvmValue ret = sp[-1];
    vm->fp = fp;
    CvmValue *ret_slot = f->ret_slot;
    *ret_slot = ret;
    sp = ret_slot + 1;
    ip = f->ip;
    locals = f->locals;
    consts = f->consts;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_return_const(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue ret = consts[bx];
    cvm_incref(ret);
    *sp++ = ret;
    [[clang::musttail]] return cvm_op_return(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_return_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue ret = locals[bx];
    if (CVM_UNLIKELY(ret == CVM_UNBOUND)) {
        [[clang::musttail]] return cvm_op_load_fast_unbound_cold(vm, ip, sp, locals, consts, inst);
    }
    cvm_incref(ret);
    *sp++ = ret;
    [[clang::musttail]] return cvm_op_return(vm, ip, sp, locals, consts, inst);
}

/* --- Additional Module B Cold Helpers & Opcode Handlers --- */

CVM_COLD_HELPER static CvmValue cvm_call_kw_helper(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                   CvmValue callee, CvmValue *arg_base,
                                                   uint8_t total_args, CvmValue kwnames_val) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;

    uint16_t nkw = 0;
    CvmTuple *kwt = NULL;
    if (cvm_is_obj(kwnames_val) && cvm_as_obj(kwnames_val)->kind == CVM_OBJ_TUPLE) {
        kwt = (CvmTuple *)cvm_as_obj(kwnames_val);
        nkw = kwt->hdr.aux;
    }
    uint32_t npos = (total_args >= nkw) ? (uint32_t)(total_args - nkw) : 0U;
    CvmDict *kw = cvm_dict_new(vm, nkw > 0 ? nkw * 2U : 4U);
    for (uint16_t i = 0; i < nkw; i++) {
        cvm_dict_set(vm, kw, kwt->items[i], arg_base[npos + i]);
    }

    CvmValue res = cvm_call_value(vm, callee, arg_base, npos, kw);
    cvm_decref(vm, cvm_from_obj(kw));
    for (uint8_t i = 0; i < total_args; i++) {
        cvm_decref(vm, arg_base[i]);
    }
    cvm_decref(vm, callee);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return res;
}

CVM_OP_CC CvmValue cvm_op_call_kw(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                        CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t total_args = cvm_decode_argA(inst);
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue *arg_base = sp - total_args;
    CvmValue *ret_slot = arg_base - 1;
    CvmValue callee = *ret_slot;
    CvmValue res = cvm_call_kw_helper(vm, sp, locals, callee, arg_base, total_args, consts[bx]);
    if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, ret_slot, locals);
    }
    *ret_slot = res;
    sp = ret_slot + 1;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_call_len(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                         CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    [[clang::musttail]] return cvm_op_call(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_call_isinstance(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    [[clang::musttail]] return cvm_op_call(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_jump_if_false_or_pop(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                     CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue v = sp[-1];
    if (!cvm_val_truthy(v)) {
        ip = vm->frames[vm->fp - 1].code->code + target;
    } else {
        sp--;
        cvm_decref(vm, v);
    }
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_jump_if_true_or_pop(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                    CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue v = sp[-1];
    if (cvm_val_truthy(v)) {
        ip = vm->frames[vm->fp - 1].code->code + target;
    } else {
        sp--;
        cvm_decref(vm, v);
    }
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_compare_jump_if_true(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                     CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t cmp_op = cvm_decode_argA(inst);
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp -= 2;
    bool res = false;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b) && cmp_op <= CVM_CMP_GTE)) {
        int64_t ia = cvm_as_smi(a), ib = cvm_as_smi(b);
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
    if (res) {
        ip = vm->frames[vm->fp - 1].code->code + target;
    }
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_cmp_const_jump_if_false_cold(CvmVM *vm, const uint32_t *ip,
                                                              CvmValue *sp, CvmValue *locals,
                                                              const CvmValue *consts,
                                                              uint32_t inst) {
    uint8_t cmp_op = cvm_decode_argA(inst);
    uint8_t cidx = cvm_decode_argB(inst);
    uint8_t rel = cvm_decode_argC(inst);
    CvmValue a = *--sp;
    CvmValue b = consts[cidx];
    cvm_incref(b);
    CvmValue cv = cvm_compare_slow(vm, a, b, cmp_op);
    if (CVM_UNLIKELY(cv == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    if (cv != CVM_TRUE) {
        ip = (ip - 1) + rel;
    } else {
        while ((*ip >> 24) == CVM_OP_NOP) ip++;
    }
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_cmp_const_jump_if_false(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                        CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t cmp_op = cvm_decode_argA(inst);
    uint8_t cidx = cvm_decode_argB(inst);
    uint8_t rel = cvm_decode_argC(inst);
    CvmValue a = sp[-1];
    CvmValue b = consts[cidx];
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b) && cmp_op <= CVM_CMP_GTE)) {
        sp--;
        int64_t ia = cvm_as_smi(a), ib = cvm_as_smi(b);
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
        if (!res) {
            ip = (ip - 1) + rel;
        } else {
            while ((*ip >> 24) == CVM_OP_NOP) ip++;
        }
        CVM_DISPATCH_NEXT();
    }
    [[clang::musttail]] return cvm_op_cmp_const_jump_if_false_cold(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_cmp_const_jump_if_true(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                       CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t cmp_op = cvm_decode_argA(inst);
    uint8_t cidx = cvm_decode_argB(inst);
    uint8_t rel = cvm_decode_argC(inst);
    CvmValue a = *--sp;
    CvmValue b = consts[cidx];
    bool res = false;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b) && cmp_op <= CVM_CMP_GTE)) {
        int64_t ia = cvm_as_smi(a), ib = cvm_as_smi(b);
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
        cvm_incref(b);
        CvmValue cv = cvm_compare_slow(vm, a, b, cmp_op);
        if (CVM_UNLIKELY(cv == CVM_UNBOUND && vm->exc_pending)) {
            return cvm_unwind_all(vm, sp, locals);
        }
        res = (cv == CVM_TRUE);
    }
    if (res) {
        ip = (ip - 1) + rel;
    }
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_compare_fast_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                  CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t cmp_op = cvm_decode_argA(inst);
    CvmValue a = locals[cvm_decode_argB(inst)];
    CvmValue b = locals[cvm_decode_argC(inst)];
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b) && cmp_op <= CVM_CMP_GTE)) {
        int64_t ia = cvm_as_smi(a), ib = cvm_as_smi(b);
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
        *sp++ = cvm_from_bool(res);
        CVM_DISPATCH_NEXT();
    }
    cvm_incref(a);
    cvm_incref(b);
    CvmValue r = cvm_compare_slow(vm, a, b, cmp_op);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = r;
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_load_global_fast_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                       CvmValue *locals, const CvmValue *consts,
                                                       uint32_t inst) {
    uint8_t gidx = cvm_decode_argB(inst);
    uint8_t reg = cvm_decode_argC(inst);
    CvmValue name = consts[gidx];
    CvmCodeObject *co = (CvmCodeObject *)vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    CvmDict *gdict = vm->frames[vm->fp - 1].globals;
    CvmValue g = CVM_UNBOUND;
    if (gdict != NULL && cvm_dict_get(gdict, name, &g)) {
        CvmAttrPICEntry *pics = ensure_attr_pic(co);
        if (pics != NULL && pc < co->code_len) {
            CvmAttrPICEntry *e = &pics[pc];
            e->kind = CVM_IC_GLOBAL;
            e->type_ver = (uint64_t)gdict->version;
            e->next_shape = (CvmShape *)gdict;
            e->cached_val = g; /* borrowed, guarded by gdict ptr + gdict->version */
        }
        cvm_incref(g);
    } else {
        g = cvm_load_global_slow(vm, name);
        if (CVM_UNLIKELY(g == CVM_UNBOUND && vm->exc_pending)) {
            [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
        }
    }
    *sp++ = g;
    CvmValue lv = locals[reg];
    cvm_incref(lv);
    *sp++ = lv;
    if ((*ip >> 24) == CVM_OP_NOP) ip++;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_load_global_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                 CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    const CvmCallFrame *f = &vm->frames[vm->fp - 1];
    const CvmCodeObject *co = f->code;
    const CvmAttrPICEntry *pics = co->attr_pic;
    if (CVM_LIKELY(pics != NULL)) {
        uint32_t pc = (uint32_t)((ip - 1) - co->code);
        const CvmAttrPICEntry *e = &pics[pc];
        CvmDict *gdict = f->globals;
        if (CVM_LIKELY(e->kind == CVM_IC_GLOBAL &&
                       e->next_shape == (CvmShape *)gdict &&
                       e->type_ver == (uint64_t)gdict->version)) {
            CvmValue g = e->cached_val;
            CvmValue lv = locals[cvm_decode_argC(inst)];
            cvm_incref(g);
            cvm_incref(lv);
            sp[0] = g;
            sp[1] = lv;
            sp += 2;
            if ((*ip >> 24) == CVM_OP_NOP) ip++;
            CVM_DISPATCH_NEXT();
        }
    }
    [[clang::musttail]] return cvm_op_load_global_fast_cold(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_subscr_fast_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                 CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    CvmValue cont = locals[cvm_decode_argB(inst)];
    CvmValue key = locals[cvm_decode_argC(inst)];
    cvm_incref(cont);
    cvm_incref(key);
    CvmValue r = cvm_subscr_slow(vm, cont, key);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = r;
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_subscr_fast_const_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                        CvmValue *locals, const CvmValue *consts,
                                                        uint32_t inst) {
    CvmValue cont = locals[cvm_decode_argB(inst)];
    CvmValue key = consts[cvm_decode_argC(inst)];
    cvm_incref(cont);
    cvm_incref(key);
    CvmValue r = cvm_subscr_slow(vm, cont, key);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    *sp++ = r;
    while ((*ip >> 24) == CVM_OP_NOP) ip++;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_subscr_fast_const(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                  CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    CvmValue cont = locals[cvm_decode_argB(inst)];
    CvmValue key = consts[cvm_decode_argC(inst)];
    if (CVM_LIKELY(cvm_is_obj(cont) && cvm_is_smi(key))) {
        int64_t idx = cvm_as_smi(key);
        const CvmObjHeader *h = cvm_as_obj(cont);
        if (CVM_LIKELY(idx >= 0)) {
            if (h->kind == CVM_OBJ_TUPLE && (uint64_t)idx < (uint64_t)h->aux) {
                CvmValue r = ((const CvmTuple *)h)->items[(uint32_t)idx];
                cvm_incref(r);
                *sp++ = r;
                while ((*ip >> 24) == CVM_OP_NOP) ip++;
                CVM_DISPATCH_NEXT();
            }
            if (h->kind == CVM_OBJ_LIST) {
                const CvmList *lst = (const CvmList *)h;
                if ((uint64_t)idx < (uint64_t)lst->len) {
                    CvmValue r = lst->items[(uint32_t)idx];
                    cvm_incref(r);
                    *sp++ = r;
                    while ((*ip >> 24) == CVM_OP_NOP) ip++;
                    CVM_DISPATCH_NEXT();
                }
            }
        }
    }
    [[clang::musttail]] return cvm_op_subscr_fast_const_cold(vm, ip, sp, locals, consts, inst);
}

/* --- Slicing, Deletion, List/Dict/Set Builders & Unpacking --- */

CVM_COLD_HELPER static CvmValue cvm_build_slice_helper(CvmVM *vm, CvmValue start, CvmValue stop, CvmValue step) {
    CvmSlice *sl = cvm_slice_new(vm, start, stop, step);
    cvm_decref(vm, start);
    cvm_decref(vm, stop);
    cvm_decref(vm, step);
    return cvm_from_obj(sl);
}

CVM_OP_CC CvmValue cvm_op_build_slice(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t count = cvm_decode_argBx(inst);
    CvmValue step = CVM_NONE;
    if (count == 3) step = *--sp;
    CvmValue stop = *--sp;
    CvmValue start = *--sp;
    *sp++ = cvm_build_slice_helper(vm, start, stop, step);
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_binary_slice_helper(CvmVM *vm, CvmValue cont, CvmValue start, CvmValue stop) {
    CvmValue r = CVM_UNBOUND;
    if (cvm_is_sstr(cont) || (cvm_is_obj(cont) && cvm_as_obj(cont)->kind == CVM_OBJ_STRING)) {
        r = cvm_str_slice(vm, cont, start, stop, CVM_NONE);
    } else if (cvm_is_obj(cont)) {
        uint8_t k = cvm_as_obj(cont)->kind;
        if (k == CVM_OBJ_LIST) r = cvm_list_slice(vm, (CvmList *)cvm_as_obj(cont), start, stop, CVM_NONE);
        else if (k == CVM_OBJ_TUPLE) r = cvm_tuple_slice(vm, (CvmTuple *)cvm_as_obj(cont), start, stop, CVM_NONE);
        else cvm_set_exception(vm, "TypeError", "object is not sliceable");
    } else {
        cvm_set_exception(vm, "TypeError", "object is not sliceable");
    }
    cvm_decref(vm, cont);
    cvm_decref(vm, start);
    cvm_decref(vm, stop);
    return r;
}

CVM_OP_CC CvmValue cvm_op_binary_slice(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue stop = *--sp;
    CvmValue start = *--sp;
    CvmValue cont = *--sp;
    CvmValue r = cvm_binary_slice_helper(vm, cont, start, stop);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = r;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static bool cvm_delete_subscr_helper(CvmVM *vm, CvmValue cont, CvmValue key) {
    bool ok = false;
    if (cvm_is_obj(cont)) {
        uint8_t k = cvm_as_obj(cont)->kind;
        if (k == CVM_OBJ_LIST) {
            ok = cvm_list_delitem(vm, (CvmList *)cvm_as_obj(cont), key);
        } else if (k == CVM_OBJ_DICT) {
            ok = cvm_dict_del(vm, (CvmDict *)cvm_as_obj(cont), key);
            if (!ok) cvm_set_exception(vm, "KeyError", "key not found");
        } else {
            cvm_set_exception(vm, "TypeError", "object does not support item deletion");
        }
    } else {
        cvm_set_exception(vm, "TypeError", "object does not support item deletion");
    }
    cvm_decref(vm, cont);
    cvm_decref(vm, key);
    return ok;
}

CVM_OP_CC CvmValue cvm_op_delete_subscr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue key = *--sp;
    CvmValue cont = *--sp;
    if (CVM_UNLIKELY(!cvm_delete_subscr_helper(vm, cont, key))) {
        return cvm_unwind_all(vm, sp, locals);
    }
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static void cvm_list_append_helper(CvmVM *vm, CvmValue lst_v, CvmValue item) {
    cvm_list_append(vm, (CvmList *)cvm_as_obj(lst_v), item);
    cvm_decref(vm, item);
}

CVM_OP_CC CvmValue cvm_op_list_append(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t depth = cvm_decode_argBx(inst);
    CvmValue item = *--sp;
    CvmValue lst_v = sp[-depth];
    cvm_list_append_helper(vm, lst_v, item);
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static bool cvm_list_extend_helper(CvmVM *vm, CvmValue lst_v, CvmValue iterable) {
    bool ok = cvm_list_extend_iter(vm, (CvmList *)cvm_as_obj(lst_v), iterable);
    cvm_decref(vm, iterable);
    return ok;
}

CVM_OP_CC CvmValue cvm_op_list_extend(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t offset = cvm_decode_argBx(inst);
    CvmValue iterable = *--sp;
    CvmValue lst_v = sp[-offset];
    if (CVM_UNLIKELY(!cvm_list_extend_helper(vm, lst_v, iterable))) {
        return cvm_unwind_all(vm, sp, locals);
    }
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_list_to_tuple_helper(CvmVM *vm, CvmValue lst_v) {
    CvmList *lst = (CvmList *)cvm_as_obj(lst_v);
    CvmTuple *t = cvm_tuple_new(vm, (uint16_t)lst->len);
    for (uint16_t i = 0; i < (uint16_t)lst->len; i++) {
        cvm_incref(lst->items[i]);
        t->items[i] = lst->items[i];
    }
    cvm_decref(vm, lst_v);
    return cvm_from_obj(t);
}

CVM_OP_CC CvmValue cvm_op_list_to_tuple(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    sp[-1] = cvm_list_to_tuple_helper(vm, sp[-1]);
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_list_to_set_helper(CvmVM *vm, CvmValue lst_v) {
    CvmList *lst = (CvmList *)cvm_as_obj(lst_v);
    CvmSet *s = cvm_set_new(vm, lst->len, false);
    for (uint32_t i = 0; i < lst->len; i++) {
        if (!cvm_set_add(vm, s, lst->items[i])) {
            cvm_decref(vm, cvm_from_obj(s));
            cvm_decref(vm, lst_v);
            return CVM_UNBOUND;
        }
    }
    cvm_decref(vm, lst_v);
    return cvm_from_obj(s);
}

CVM_OP_CC CvmValue cvm_op_list_to_set(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue r = cvm_list_to_set_helper(vm, sp[-1]);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static void cvm_map_add_helper(CvmVM *vm, CvmValue dict_v, CvmValue k, CvmValue v) {
    cvm_dict_set(vm, (CvmDict *)cvm_as_obj(dict_v), k, v);
    cvm_decref(vm, k);
    cvm_decref(vm, v);
}

CVM_OP_CC CvmValue cvm_op_map_add(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                        CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t depth = cvm_decode_argBx(inst);
    CvmValue v = sp[-1];
    CvmValue k = sp[-2];
    sp -= 2;
    CvmValue dict_v = sp[-depth + 1];
    cvm_map_add_helper(vm, dict_v, k, v);
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_build_map_unpack_helper(CvmVM *vm, CvmValue *base, uint16_t count) {
    CvmDict *d = cvm_dict_new(vm, 8);
    for (uint16_t i = 0; i < count; i++) {
        CvmValue m = base[i];
        if (!cvm_is_obj(m) || cvm_as_obj(m)->kind != CVM_OBJ_DICT) {
            for (uint16_t j = i; j < count; j++) cvm_decref(vm, base[j]);
            cvm_decref(vm, cvm_from_obj(d));
            cvm_set_exception(vm, "TypeError", "mapping expected for ** unpacking");
            return CVM_UNBOUND;
        }
        CvmDict *md = (CvmDict *)cvm_as_obj(m);
        uint32_t n = cvm_dict_nentries(md);
        for (uint32_t e = 0; e < n; e++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (cvm_dict_entry_at_idx(md, e, &k, &v)) cvm_dict_set(vm, d, k, v);
        }
        cvm_decref(vm, m);
    }
    return cvm_from_obj(d);
}

CVM_OP_CC CvmValue cvm_op_build_map_unpack(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                 CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t count = cvm_decode_argBx(inst);
    CvmValue *base = sp - count;
    CvmValue r = cvm_build_map_unpack_helper(vm, base, count);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, base, locals);
    }
    base[0] = r;
    sp = base + 1;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_build_set_helper(CvmVM *vm, CvmValue *base, uint16_t count) {
    CvmSet *s = cvm_set_new(vm, count, false);
    for (uint16_t i = 0; i < count; i++) {
        if (!cvm_set_add(vm, s, base[i])) {
            for (uint16_t j = i; j < count; j++) cvm_decref(vm, base[j]);
            cvm_decref(vm, cvm_from_obj(s));
            return CVM_UNBOUND;
        }
        cvm_decref(vm, base[i]);
    }
    return cvm_from_obj(s);
}

CVM_OP_CC CvmValue cvm_op_build_set(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                          CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t count = cvm_decode_argBx(inst);
    CvmValue *base = sp - count;
    CvmValue r = cvm_build_set_helper(vm, base, count);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, base, locals);
    }
    base[0] = r;
    sp = base + 1;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static bool cvm_set_add_helper(CvmVM *vm, CvmValue set_v, CvmValue item) {
    bool ok = cvm_set_add(vm, (CvmSet *)cvm_as_obj(set_v), item);
    cvm_decref(vm, item);
    return ok;
}

CVM_OP_CC CvmValue cvm_op_set_add(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                        CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t offset = cvm_decode_argBx(inst);
    CvmValue item = *--sp;
    CvmValue set_v = sp[-offset];
    if (CVM_UNLIKELY(!cvm_set_add_helper(vm, set_v, item))) {
        return cvm_unwind_all(vm, sp, locals);
    }
    CVM_DISPATCH_NEXT();
}

/* --- Sequence Unpacking --- */

CVM_COLD_HELPER static bool cvm_unpack_sequence_helper(CvmVM *vm, CvmValue seq, CvmValue *dst, uint16_t count) {
    CvmList *tmp = cvm_list_new(vm, count);
    if (!cvm_list_extend_iter(vm, tmp, seq)) {
        cvm_decref(vm, cvm_from_obj(tmp));
        cvm_decref(vm, seq);
        return false;
    }
    cvm_decref(vm, seq);
    if (tmp->len != count) {
        cvm_decref(vm, cvm_from_obj(tmp));
        cvm_set_exception(vm, "ValueError", "wrong number of values to unpack");
        return false;
    }
    for (uint16_t i = 0; i < count; i++) {
        CvmValue v = tmp->items[count - 1 - i];
        cvm_incref(v);
        dst[i] = v;
    }
    cvm_decref(vm, cvm_from_obj(tmp));
    return true;
}

CVM_OP_CC CvmValue cvm_op_unpack_sequence(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t count = cvm_decode_argBx(inst);
    CvmValue seq = *--sp;
    if (CVM_LIKELY(cvm_is_obj(seq))) {
        const CvmObjHeader *h = cvm_as_obj(seq);
        if (h->kind == CVM_OBJ_TUPLE && h->aux == count) {
            const CvmTuple *t = (const CvmTuple *)h;
            for (uint16_t i = 0; i < count; i++) {
                CvmValue v = t->items[count - 1 - i];
                cvm_incref(v);
                *sp++ = v;
            }
            cvm_decref(vm, seq);
            CVM_DISPATCH_NEXT();
        }
        if (h->kind == CVM_OBJ_LIST && ((const CvmList *)h)->len == count) {
            const CvmList *lst = (const CvmList *)h;
            for (uint16_t i = 0; i < count; i++) {
                CvmValue v = lst->items[count - 1 - i];
                cvm_incref(v);
                *sp++ = v;
            }
            cvm_decref(vm, seq);
            CVM_DISPATCH_NEXT();
        }
    }
    if (CVM_UNLIKELY(!cvm_unpack_sequence_helper(vm, seq, sp, count))) {
        return cvm_unwind_all(vm, sp, locals);
    }
    sp += count;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static bool cvm_unpack_ex_helper(CvmVM *vm, CvmValue seq, CvmValue *dst,
                                                 uint8_t before, uint16_t after) {
    CvmList *tmp = cvm_list_new(vm, (uint32_t)before + after + 4U);
    if (!cvm_list_extend_iter(vm, tmp, seq)) {
        cvm_decref(vm, cvm_from_obj(tmp));
        cvm_decref(vm, seq);
        return false;
    }
    cvm_decref(vm, seq);
    uint32_t min_need = (uint32_t)before + (uint32_t)after;
    if (tmp->len < min_need) {
        cvm_decref(vm, cvm_from_obj(tmp));
        cvm_set_exception(vm, "ValueError", "not enough values to unpack");
        return false;
    }
    uint32_t mid_len = tmp->len - min_need;
    CvmList *mid = cvm_list_new(vm, mid_len);
    for (uint32_t i = 0; i < mid_len; i++) {
        cvm_list_append(vm, mid, tmp->items[before + i]);
    }
    uint32_t pos = 0;
    for (uint32_t i = 0; i < after; i++) {
        CvmValue v = tmp->items[tmp->len - 1 - i];
        cvm_incref(v);
        dst[pos++] = v;
    }
    dst[pos++] = cvm_from_obj(mid);
    for (int32_t i = (int32_t)before - 1; i >= 0; i--) {
        CvmValue v = tmp->items[i];
        cvm_incref(v);
        dst[pos++] = v;
    }
    cvm_decref(vm, cvm_from_obj(tmp));
    return true;
}

CVM_OP_CC CvmValue cvm_op_unpack_ex(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                          CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t before = cvm_decode_argA(inst);
    uint16_t after = cvm_decode_argBx(inst);
    CvmValue seq = *--sp;
    if (CVM_UNLIKELY(!cvm_unpack_ex_helper(vm, seq, sp, before, after))) {
        return cvm_unwind_all(vm, sp, locals);
    }
    sp += (size_t)before + (size_t)after + 1U;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_unpack_2_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t r0 = cvm_decode_argA(inst);
    uint8_t r1 = cvm_decode_argB(inst);
    CvmValue seq = *--sp;
    CvmValue pair[2];
    if (CVM_UNLIKELY(!cvm_unpack_sequence_helper(vm, seq, pair, 2))) {
        return cvm_unwind_all(vm, sp, locals);
    }
    /* pair[1] is item 0, pair[0] is item 1 */
    CvmValue old0 = locals[r0]; locals[r0] = pair[1]; cvm_decref(vm, old0);
    CvmValue old1 = locals[r1]; locals[r1] = pair[0]; cvm_decref(vm, old1);
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_unpack_3_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t r0 = cvm_decode_argA(inst);
    uint8_t r1 = cvm_decode_argB(inst);
    uint8_t r2 = cvm_decode_argC(inst);
    CvmValue seq = *--sp;
    CvmValue triple[3];
    if (CVM_UNLIKELY(!cvm_unpack_sequence_helper(vm, seq, triple, 3))) {
        return cvm_unwind_all(vm, sp, locals);
    }
    CvmValue old0 = locals[r0]; locals[r0] = triple[2]; cvm_decref(vm, old0);
    CvmValue old1 = locals[r1]; locals[r1] = triple[1]; cvm_decref(vm, old1);
    CvmValue old2 = locals[r2]; locals[r2] = triple[0]; cvm_decref(vm, old2);
    CVM_DISPATCH_NEXT();
}

/* --- f-string Formatting (OP_FORMAT_VALUE & OP_BUILD_STRING) --- */

CVM_COLD_HELPER static CvmValue cvm_format_value_helper(CvmVM *vm, CvmValue val, CvmValue spec, uint8_t conv) {
    CvmValue r = cvm_format_value(vm, val, spec, conv);
    cvm_decref(vm, val);
    cvm_decref(vm, spec);
    return r;
}

CVM_OP_CC CvmValue cvm_op_format_value(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t conv = cvm_decode_argA(inst);
    bool has_spec = (cvm_decode_argBx(inst) != 0);
    CvmValue spec = has_spec ? *--sp : CVM_NONE;
    CvmValue val = *--sp;
    CvmValue r = cvm_format_value_helper(vm, val, spec, conv);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = r;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_build_string_helper(CvmVM *vm, CvmValue *base, uint16_t count) {
    if (count == 0) return cvm_string_new(vm, "", 0);
    if (count == 1) {
        CvmValue s = cvm_val_to_str(vm, base[0]);
        cvm_decref(vm, base[0]);
        return s;
    }
    size_t total = 0;
    for (uint16_t i = 0; i < count; i++) {
        char tmp[7]; const char *p = NULL; uint32_t l = 0;
        if (cvm_str_view(base[i], tmp, &p, &l)) {
            total += l;
        } else {
            CvmValue sv = cvm_val_to_str(vm, base[i]);
            cvm_decref(vm, base[i]);
            base[i] = sv;
            cvm_str_view(sv, tmp, &p, &l);
            total += l;
        }
    }
    char *buf = (char *)malloc(total + 1);
    if (!buf) abort();
    size_t pos = 0;
    for (uint16_t i = 0; i < count; i++) {
        char tmp[7]; const char *p = NULL; uint32_t l = 0;
        cvm_str_view(base[i], tmp, &p, &l);
        if (l > 0) memcpy(buf + pos, p, l);
        pos += l;
        cvm_decref(vm, base[i]);
    }
    CvmValue res = cvm_string_new(vm, buf, (uint32_t)pos);
    free(buf);
    return res;
}

CVM_OP_CC CvmValue cvm_op_build_string(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t count = cvm_decode_argBx(inst);
    CvmValue *base = sp - count;
    base[0] = cvm_build_string_helper(vm, base, count);
    sp = base + 1;
    CVM_DISPATCH_NEXT();
}

/* --- Native Iteration & Range Opcodes --- */

CVM_COLD_HELPER static CvmValue cvm_get_iter_helper(CvmVM *vm, CvmValue obj) {
    CvmValue it = cvm_get_iter(vm, obj);
    cvm_decref(vm, obj);
    return it;
}

CVM_OP_CC CvmValue cvm_op_get_iter(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                         CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue obj = *--sp;
    CvmValue it = cvm_get_iter_helper(vm, obj);
    if (CVM_UNLIKELY(it == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = it;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_for_iter_slow(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                  CvmValue it, bool *exhausted) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue r = cvm_iter_next(vm, it, exhausted);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return r;
}

CVM_OP_CC CvmValue cvm_op_for_iter(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                         CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue iter_v = sp[-1];
    if (CVM_LIKELY(cvm_is_obj(iter_v) && cvm_as_obj(iter_v)->kind == CVM_OBJ_ITER)) {
        CvmIter *it = (CvmIter *)cvm_as_obj(iter_v);
        uint8_t kind = (uint8_t)(it->hdr.aux & 0xFFU);
        if (kind == CVM_ITER_RANGE) {
            int64_t cur = it->index;
            if ((it->step > 0 && cur < it->stop) || (it->step < 0 && cur > it->stop)) {
                it->index = cur + it->step;
                if (CVM_LIKELY(cvm_smi_fits(cur))) {
                    *sp++ = cvm_from_smi(cur);
                    CVM_DISPATCH_NEXT();
                }
                *sp++ = cvm_bigint_from_i64(vm, cur);
                CVM_DISPATCH_NEXT();
            }
            sp--;
            cvm_decref(vm, iter_v);
            ip = vm->frames[vm->fp - 1].code->code + target;
            CVM_DISPATCH_NEXT();
        }
        if (kind == CVM_ITER_LIST) {
            const CvmList *lst = (const CvmList *)cvm_as_obj(it->target);
            if (it->index < (int64_t)lst->len) {
                CvmValue v = lst->items[it->index++];
                cvm_incref(v);
                *sp++ = v;
                CVM_DISPATCH_NEXT();
            }
            sp--;
            cvm_decref(vm, iter_v);
            ip = vm->frames[vm->fp - 1].code->code + target;
            CVM_DISPATCH_NEXT();
        }
    }
    bool exhausted = false;
    CvmValue item = cvm_for_iter_slow(vm, sp, locals, iter_v, &exhausted);
    if (exhausted) {
        sp--;
        cvm_decref(vm, iter_v);
        ip = vm->frames[vm->fp - 1].code->code + target;
        CVM_DISPATCH_NEXT();
    }
    if (CVM_UNLIKELY(item == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = item;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_setup_range_helper(CvmVM *vm, CvmValue *args, uint16_t count) {
    int64_t start = 0, stop = 0, step = 1;
    bool ok = false;
    if (count == 1) {
        ok = cvm_val_as_i64(args[0], &stop);
    } else if (count == 2) {
        ok = cvm_val_as_i64(args[0], &start) && cvm_val_as_i64(args[1], &stop);
    } else if (count == 3) {
        ok = cvm_val_as_i64(args[0], &start) && cvm_val_as_i64(args[1], &stop) && cvm_val_as_i64(args[2], &step);
    }
    for (uint16_t i = 0; i < count; i++) cvm_decref(vm, args[i]);
    if (!ok || step == 0) {
        cvm_set_exception(vm, step == 0 ? "ValueError" : "TypeError", "invalid range arguments");
        return CVM_UNBOUND;
    }
    CvmRange *r = cvm_range_new(vm, start, stop, step);
    CvmValue it = cvm_get_iter(vm, cvm_from_obj(r));
    cvm_decref(vm, cvm_from_obj(r));
    return it;
}

CVM_OP_CC CvmValue cvm_op_setup_range(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t count = cvm_decode_argBx(inst);
    CvmValue *base = sp - count;
    CvmValue it = cvm_setup_range_helper(vm, base, count);
    if (CVM_UNLIKELY(it == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, base, locals);
    }
    base[0] = it;
    sp = base + 1;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_for_iter_range(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                               CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t target_reg = cvm_decode_argA(inst);
    uint16_t jump_target = cvm_decode_argBx(inst);
    CvmValue iter_v = sp[-1];
    CvmIter *it = (CvmIter *)cvm_as_obj(iter_v);
    int64_t cur = it->index;
    if ((it->step > 0 && cur < it->stop) || (it->step < 0 && cur > it->stop)) {
        it->index = cur + it->step;
        CvmValue old = locals[target_reg];
        locals[target_reg] = cvm_smi_fits(cur) ? cvm_from_smi(cur) : cvm_bigint_from_i64(vm, cur);
        cvm_decref(vm, old);
        CVM_DISPATCH_NEXT();
    }
    sp--;
    cvm_decref(vm, iter_v);
    ip = vm->frames[vm->fp - 1].code->code + jump_target;
    CVM_DISPATCH_NEXT();
}

/* --- Module Imports (OP_IMPORT_NAME & OP_IMPORT_FROM) --- */

CVM_COLD_HELPER static CvmValue cvm_import_name_helper(CvmVM *vm, CvmValue name) {
    return cvm_import_name(vm, name);
}

CVM_OP_CC CvmValue cvm_op_import_name(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue mod = cvm_import_name_helper(vm, consts[bx]);
    if (CVM_UNLIKELY(mod == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = mod;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_import_from_helper(CvmVM *vm, CvmValue mod, CvmValue sym) {
    return cvm_import_from(vm, mod, sym);
}

CVM_OP_CC CvmValue cvm_op_import_from(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = cvm_import_from_helper(vm, sp[-1], consts[bx]);
    if (CVM_UNLIKELY(v == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

/* --- Closure, Deletion, Exception, Call-Ex & Generator Opcode Handlers --- */

CVM_COLD_HELPER static void cvm_raise_unbound_deref(CvmVM *vm, uint16_t bx) {
    const CvmCodeObject *co = (vm->fp > 0) ? vm->frames[vm->fp - 1].code : NULL;
    if (co != NULL && bx < co->cellvars_len) {
        cvm_set_exception(vm, "UnboundLocalError",
                          "cannot access local variable where it is not associated with a value");
    } else {
        cvm_set_exception(vm, "NameError",
                          "cannot access free variable where it is not associated with a value in enclosing scope");
    }
}

CVM_OP_CC CvmValue cvm_op_load_deref(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmCallFrame *f = &vm->frames[vm->fp - 1];
    if (CVM_UNLIKELY(f->cells == NULL || bx >= f->num_cells)) {
        cvm_raise_unbound_deref(vm, bx);
        return cvm_unwind_all(vm, sp, locals);
    }
    CvmValue cell_v = f->cells[bx];
    CvmValue v = CVM_UNBOUND;
    if (cvm_is_obj(cell_v) && cvm_as_obj(cell_v)->kind == CVM_OBJ_CELL) {
        v = ((CvmCell *)cvm_as_obj(cell_v))->val;
    }
    if (CVM_UNLIKELY(v == CVM_UNBOUND)) {
        cvm_raise_unbound_deref(vm, bx);
        return cvm_unwind_all(vm, sp, locals);
    }
    cvm_incref(v);
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_store_deref(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue val = *--sp;
    CvmCallFrame *f = &vm->frames[vm->fp - 1];
    if (CVM_LIKELY(f->cells != NULL && bx < f->num_cells)) {
        CvmValue cell_v = f->cells[bx];
        if (CVM_LIKELY(cvm_is_obj(cell_v) && cvm_as_obj(cell_v)->kind == CVM_OBJ_CELL)) {
            CvmCell *cell = (CvmCell *)cvm_as_obj(cell_v);
            CvmValue old = cell->val;
            cell->val = val; /* steals stack ref */
            if (old != CVM_UNBOUND) cvm_decref(vm, old);
            CVM_DISPATCH_NEXT();
        }
    }
    cvm_decref(vm, val);
    cvm_set_exception(vm, "SystemError", "invalid cell index in STORE_DEREF");
    return cvm_unwind_all(vm, sp, locals);
}

CVM_OP_CC CvmValue cvm_op_load_closure(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmCallFrame *f = &vm->frames[vm->fp - 1];
    if (CVM_LIKELY(f->cells != NULL && bx < f->num_cells)) {
        CvmValue c = f->cells[bx];
        cvm_incref(c);
        *sp++ = c;
        CVM_DISPATCH_NEXT();
    }
    *sp++ = CVM_UNBOUND;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_load_from_dict_or_globals_helper(CvmVM *vm, CvmValue mapping,
                                                                     CvmValue name) {
    CvmValue out = CVM_UNBOUND;
    if (cvm_is_obj(mapping) && cvm_as_obj(mapping)->kind == CVM_OBJ_DICT) {
        if (cvm_dict_get((CvmDict *)cvm_as_obj(mapping), name, &out)) {
            cvm_incref(out);
            cvm_decref(vm, mapping);
            return out;
        }
    }
    cvm_decref(vm, mapping);
    CvmDict *g = (vm->fp > 0 && vm->frames[vm->fp - 1].globals != NULL)
                     ? vm->frames[vm->fp - 1].globals
                     : vm->globals;
    if (g != NULL && cvm_dict_get(g, name, &out)) {
        cvm_incref(out);
        return out;
    }
    if (vm->builtins != NULL && cvm_dict_get(vm->builtins, name, &out)) {
        cvm_incref(out);
        return out;
    }
    cvm_set_exception(vm, "NameError", "name is not defined");
    return CVM_UNBOUND;
}

CVM_OP_CC CvmValue cvm_op_load_from_dict_or_globals(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                          CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue mapping = *--sp;
    CvmValue v = cvm_load_from_dict_or_globals_helper(vm, mapping, consts[bx]);
    if (CVM_UNLIKELY(v == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_load_from_dict_or_deref_helper(CvmVM *vm, CvmValue mapping,
                                                                   CvmValue name, uint8_t cell_idx) {
    CvmValue out = CVM_UNBOUND;
    if (cvm_is_obj(mapping) && cvm_as_obj(mapping)->kind == CVM_OBJ_DICT) {
        if (cvm_dict_get((CvmDict *)cvm_as_obj(mapping), name, &out)) {
            cvm_incref(out);
            cvm_decref(vm, mapping);
            return out;
        }
    }
    cvm_decref(vm, mapping);
    CvmCallFrame *f = &vm->frames[vm->fp - 1];
    if (f->cells != NULL && cell_idx < f->num_cells) {
        CvmValue cell_v = f->cells[cell_idx];
        if (cvm_is_obj(cell_v) && cvm_as_obj(cell_v)->kind == CVM_OBJ_CELL) {
            CvmValue v = ((CvmCell *)cvm_as_obj(cell_v))->val;
            if (v != CVM_UNBOUND) {
                cvm_incref(v);
                return v;
            }
        }
    }
    cvm_raise_unbound_deref(vm, cell_idx);
    return CVM_UNBOUND;
}

CVM_OP_CC CvmValue cvm_op_load_from_dict_or_deref(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                        CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t cell_idx = cvm_decode_argA(inst);
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue mapping = *--sp;
    CvmValue v = cvm_load_from_dict_or_deref_helper(vm, mapping, consts[bx], cell_idx);
    if (CVM_UNLIKELY(v == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_delete_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue old = locals[bx];
    if (CVM_UNLIKELY(old == CVM_UNBOUND)) {
        cvm_raise_unbound_local(vm);
        return cvm_unwind_all(vm, sp, locals);
    }
    locals[bx] = CVM_UNBOUND;
    cvm_decref(vm, old);
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static bool cvm_delete_global_helper(CvmVM *vm, CvmValue name) {
    CvmDict *g = (vm->fp > 0 && vm->frames[vm->fp - 1].globals != NULL)
                     ? vm->frames[vm->fp - 1].globals
                     : vm->globals;
    if (g != NULL && cvm_dict_del(vm, g, name)) {
        return true;
    }
    cvm_set_exception(vm, "NameError", "name is not defined");
    return false;
}

CVM_OP_CC CvmValue cvm_op_delete_global(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    if (CVM_UNLIKELY(!cvm_delete_global_helper(vm, consts[bx]))) {
        return cvm_unwind_all(vm, sp, locals);
    }
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static bool cvm_delete_name_helper(CvmVM *vm, CvmValue name) {
    CvmCallFrame *f = &vm->frames[vm->fp - 1];
    if (f->locals_dict != NULL) {
        if (cvm_dict_del(vm, f->locals_dict, name)) return true;
        cvm_set_exception(vm, "NameError", "name is not defined");
        return false;
    }
    return cvm_delete_global_helper(vm, name);
}

CVM_OP_CC CvmValue cvm_op_delete_name(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    if (CVM_UNLIKELY(!cvm_delete_name_helper(vm, consts[bx]))) {
        return cvm_unwind_all(vm, sp, locals);
    }
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static void cvm_raise_op_helper(CvmVM *vm, CvmValue **sp_io, uint8_t argc) {
    CvmValue *sp = *sp_io;
    if (argc == 0) {
        if (vm->active_exc == CVM_UNBOUND || vm->active_exc == CVM_NONE) {
            cvm_set_exception(vm, "RuntimeError", "No active exception to reraise");
        } else {
            cvm_raise_exc(vm, vm->active_exc);
        }
        return;
    }
    if (argc == 1) {
        CvmValue exc = *--sp;
        *sp_io = sp;
        cvm_raise_exc(vm, exc);
        cvm_decref(vm, exc);
        return;
    }
    /* argc == 2: raise exc from cause */
    CvmValue cause = sp[-1];
    CvmValue exc = sp[-2];
    sp -= 2;
    *sp_io = sp;

    CvmValue exc_inst = exc;
    bool exc_owned = false;
    if (cvm_is_obj(exc) && cvm_as_obj(exc)->kind == CVM_OBJ_TYPE) {
        exc_inst = cvm_type_call(vm, (CvmType *)cvm_as_obj(exc), NULL, 0, NULL);
        if (exc_inst == CVM_UNBOUND) {
            cvm_decref(vm, exc);
            cvm_decref(vm, cause);
            return;
        }
        exc_owned = true;
    }
    CvmValue cause_inst = cause;
    bool cause_owned = false;
    if (cause != CVM_NONE && cvm_is_obj(cause) && cvm_as_obj(cause)->kind == CVM_OBJ_TYPE) {
        cause_inst = cvm_type_call(vm, (CvmType *)cvm_as_obj(cause), NULL, 0, NULL);
        if (cause_inst == CVM_UNBOUND) {
            if (exc_owned) cvm_decref(vm, exc_inst);
            cvm_decref(vm, exc);
            cvm_decref(vm, cause);
            return;
        }
        cause_owned = true;
    }
    if (cvm_is_obj(exc_inst) && cvm_as_obj(exc_inst)->kind == CVM_OBJ_EXC) {
        CvmException *e = (CvmException *)cvm_as_obj(exc_inst);
        cvm_incref(cause_inst);
        cvm_decref(vm, e->cause);
        e->cause = cause_inst;
        e->suppress_context = 1;
    } else if (cvm_is_obj(exc_inst) && cvm_as_obj(exc_inst)->kind == CVM_OBJ_INSTANCE) {
        CvmValue k_cause = cvm_string_new(vm, "__cause__", 9);
        cvm_setattr(vm, exc_inst, k_cause, cause_inst);
        cvm_decref(vm, k_cause);
    }
    cvm_raise_exc(vm, exc_inst);
    if (exc_owned) cvm_decref(vm, exc_inst);
    if (cause_owned) cvm_decref(vm, cause_inst);
    cvm_decref(vm, exc);
    cvm_decref(vm, cause);
}

CVM_OP_CC CvmValue cvm_op_raise(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                      CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t argc = cvm_decode_argA(inst);
    cvm_raise_op_helper(vm, &sp, argc);
    return cvm_unwind_all(vm, sp, locals);
}

CVM_COLD_HELPER static CvmValue cvm_check_exc_match_helper(CvmVM *vm, CvmValue exc, CvmValue target) {
    bool m = cvm_exc_matches(vm, exc, target);
    cvm_decref(vm, target);
    cvm_decref(vm, exc);
    return cvm_from_bool(m);
}

CVM_OP_CC CvmValue cvm_op_check_exc_match(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue target = sp[-1];
    CvmValue exc = sp[-2];
    sp[-2] = cvm_check_exc_match_helper(vm, exc, target);
    sp--;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_cleanup_exc(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    cvm_decref(vm, *--sp);
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_push_exc_info(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    cvm_exc_push_info(vm, sp[-1]);
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_pop_except(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    cvm_exc_pop_info(vm);
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_call_function_ex_helper(CvmVM *vm, CvmValue *sp,
                                                            CvmValue *locals,
                                                            CvmValue callable,
                                                            CvmValue args_val,
                                                            CvmValue kw_val,
                                                            bool has_kw) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;

    const CvmValue *pos_items = NULL;
    uint32_t pos_len = 0;
    CvmList *tmp_list = NULL;

    if (cvm_is_obj(args_val) && cvm_as_obj(args_val)->kind == CVM_OBJ_TUPLE) {
        CvmTuple *t = (CvmTuple *)cvm_as_obj(args_val);
        pos_items = t->items;
        pos_len = t->hdr.aux;
    } else if (cvm_is_obj(args_val) && cvm_as_obj(args_val)->kind == CVM_OBJ_LIST) {
        CvmList *l = (CvmList *)cvm_as_obj(args_val);
        pos_items = l->items;
        pos_len = l->len;
    } else {
        CvmValue it = cvm_get_iter(vm, args_val);
        if (it == CVM_UNBOUND) {
            cvm_decref(vm, callable);
            cvm_decref(vm, args_val);
            if (has_kw) cvm_decref(vm, kw_val);
            vm->sp_cursor = prev_sp;
            vm->active_locals = prev_loc;
            return CVM_UNBOUND;
        }
        tmp_list = cvm_list_new(vm, 8);
        for (;;) {
            bool ex = false;
            CvmValue item = cvm_iter_next(vm, it, &ex);
            if (ex) break;
            if (item == CVM_UNBOUND && vm->exc_pending) {
                cvm_decref(vm, it);
                cvm_decref(vm, cvm_from_obj(tmp_list));
                cvm_decref(vm, callable);
                cvm_decref(vm, args_val);
                if (has_kw) cvm_decref(vm, kw_val);
                vm->sp_cursor = prev_sp;
                vm->active_locals = prev_loc;
                return CVM_UNBOUND;
            }
            cvm_list_append(vm, tmp_list, item);
            cvm_decref(vm, item);
        }
        cvm_decref(vm, it);
        pos_items = tmp_list->items;
        pos_len = tmp_list->len;
    }

    CvmDict *kwdict = NULL;
    if (has_kw && kw_val != CVM_NONE) {
        if (!cvm_is_obj(kw_val) || cvm_as_obj(kw_val)->kind != CVM_OBJ_DICT) {
            if (tmp_list != NULL) cvm_decref(vm, cvm_from_obj(tmp_list));
            cvm_decref(vm, callable);
            cvm_decref(vm, args_val);
            cvm_decref(vm, kw_val);
            cvm_set_exception(vm, "TypeError", "argument after ** must be a mapping");
            vm->sp_cursor = prev_sp;
            vm->active_locals = prev_loc;
            return CVM_UNBOUND;
        }
        kwdict = (CvmDict *)cvm_as_obj(kw_val);
    }

    CvmValue res = cvm_call_value(vm, callable, pos_items, pos_len, kwdict);
    if (tmp_list != NULL) cvm_decref(vm, cvm_from_obj(tmp_list));
    cvm_decref(vm, callable);
    cvm_decref(vm, args_val);
    if (has_kw) cvm_decref(vm, kw_val);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return res;
}

CVM_OP_CC CvmValue cvm_op_call_function_ex(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                 CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    bool has_kw = (cvm_decode_argA(inst) & 0x01U) != 0;
    CvmValue kw_val = CVM_NONE;
    CvmValue args_val, callable;
    if (has_kw) {
        kw_val   = sp[-1];
        args_val = sp[-2];
        callable = sp[-3];
        sp -= 3;
    } else {
        args_val = sp[-1];
        callable = sp[-2];
        sp -= 2;
    }
    CvmValue res = cvm_call_function_ex_helper(vm, sp, locals, callable, args_val, kw_val, has_kw);
    if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = res;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_call_py_defaults(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                 CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    [[clang::musttail]] return cvm_op_call(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_call_type_init(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                               CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    [[clang::musttail]] return cvm_op_call(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_yield_value(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue yv = *--sp;
    CvmCallFrame *f = &vm->frames[vm->fp - 1];
    CvmGenerator *gen = f->active_gen;
    if (CVM_LIKELY(gen != NULL)) {
        uint32_t nslots = (uint32_t)(sp - locals);
        CvmValue *buf = cvm_gen_ensure_frame_buf(vm, gen, nslots);
        if (nslots > 0) {
            memcpy(buf, locals, (size_t)nslots * sizeof(CvmValue));
        }
        gen->saved_sp_len = nslots;
        gen->saved_ip = (uint32_t)(ip - f->code->code);
        gen->state = CVM_GEN_SUSPENDED;
        vm->fp--;
        return yv;
    }
    cvm_decref(vm, yv);
    *sp++ = CVM_NONE;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static int cvm_yield_from_enter(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                CvmGenerator *gen, CvmValue *out_val) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;

    CvmValue sub = sp[-1];
    if (!cvm_is_obj(sub) ||
        (cvm_as_obj(sub)->kind != CVM_OBJ_GEN && cvm_as_obj(sub)->kind != CVM_OBJ_ITER)) {
        CvmValue it = cvm_get_iter(vm, sub);
        if (it == CVM_UNBOUND) {
            vm->sp_cursor = prev_sp;
            vm->active_locals = prev_loc;
            return -1;
        }
        cvm_decref(vm, sub);
        sp[-1] = it;
        sub = it;
    }

    int status = 0;
    if (cvm_is_obj(sub) && cvm_as_obj(sub)->kind == CVM_OBJ_GEN) {
        CvmGenerator *sub_gen = (CvmGenerator *)cvm_as_obj(sub);
        CvmValue yv = cvm_gen_send(vm, sub_gen, CVM_NONE, NULL);
        if (yv == CVM_UNBOUND && vm->exc_pending) {
            if (vm->exc_val != CVM_UNBOUND &&
                cvm_exc_matches(vm, vm->exc_val, cvm_from_obj(vm->type_stop_iteration))) {
                CvmValue sv = CVM_NONE;
                if (cvm_is_obj(vm->exc_val) && cvm_as_obj(vm->exc_val)->kind == CVM_OBJ_EXC) {
                    sv = ((CvmException *)cvm_as_obj(vm->exc_val))->stop_val;
                }
                cvm_incref(sv);
                cvm_clear_exception(vm);
                *out_val = sv;
                status = 1;
            } else {
                status = -1;
            }
        } else {
            cvm_incref(sub);
            cvm_decref(vm, gen->yield_from_sub);
            gen->yield_from_sub = sub;
            gen->yield_from_primed = 1;
            *out_val = yv;
            status = 0;
        }
    } else {
        bool ex = false;
        CvmValue yv = cvm_iter_next(vm, sub, &ex);
        if (ex) {
            *out_val = CVM_NONE;
            status = 1;
        } else if (yv == CVM_UNBOUND && vm->exc_pending) {
            status = -1;
        } else {
            cvm_incref(sub);
            cvm_decref(vm, gen->yield_from_sub);
            gen->yield_from_sub = sub;
            gen->yield_from_primed = 1;
            *out_val = yv;
            status = 0;
        }
    }

    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return status;
}

CVM_OP_CC CvmValue cvm_op_yield_from(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmCallFrame *f = &vm->frames[vm->fp - 1];
    CvmGenerator *gen = f->active_gen;
    if (CVM_UNLIKELY(gen == NULL)) {
        cvm_set_exception(vm, "SyntaxError", "'yield from' outside generator");
        return cvm_unwind_all(vm, sp, locals);
    }
    CvmValue out = CVM_NONE;
    int status = cvm_yield_from_enter(vm, sp, locals, gen, &out);
    if (status == 0) {
        uint32_t nslots = (uint32_t)(sp - locals);
        CvmValue *buf = cvm_gen_ensure_frame_buf(vm, gen, nslots);
        if (nslots > 0) {
            memcpy(buf, locals, (size_t)nslots * sizeof(CvmValue));
        }
        gen->saved_sp_len = nslots;
        gen->saved_ip = (uint32_t)((ip - 1) - f->code->code);
        gen->state = CVM_GEN_SUSPENDED;
        vm->fp--;
        return out;
    }
    if (status == 1) {
        cvm_decref(vm, sp[-1]);
        sp[-1] = out;
        CVM_DISPATCH_NEXT();
    }
    return cvm_unwind_all(vm, sp, locals);
}

CVM_OP_CC CvmValue cvm_op_for_iter_gen(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    [[clang::musttail]] return cvm_op_for_iter(vm, ip, sp, locals, consts, inst);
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
    [CVM_OP_LOAD_ATTR]             = cvm_op_load_attr,
    [CVM_OP_STORE_ATTR]            = cvm_op_store_attr,
    [CVM_OP_LOAD_METHOD]           = cvm_op_load_method,
    [CVM_OP_CALL_METHOD]           = cvm_op_call_method,
    [CVM_OP_CALL_KW]               = cvm_op_call_kw,
    [CVM_OP_BINARY_SUBSCR]         = cvm_op_binary_subscr,
    [CVM_OP_STORE_SUBSCR]          = cvm_op_store_subscr,
    [CVM_OP_POP_TOP]               = cvm_op_pop_top,
    [CVM_OP_DUP_TOP]               = cvm_op_dup_top,
    [CVM_OP_LOAD_GLOBAL]           = cvm_op_load_global,
    [CVM_OP_STORE_GLOBAL]          = cvm_op_store_global,
    [CVM_OP_LOAD_DEREF]            = cvm_op_load_deref,
    [CVM_OP_STORE_DEREF]           = cvm_op_store_deref,
    [CVM_OP_MAKE_FUNCTION]         = cvm_op_make_function,
    [CVM_OP_GET_ITER]              = cvm_op_get_iter,
    [CVM_OP_FOR_ITER]              = cvm_op_for_iter,
    [CVM_OP_BUILD_LIST]            = cvm_op_build_list,
    [CVM_OP_LIST_APPEND]           = cvm_op_list_append,
    [CVM_OP_BUILD_MAP]             = cvm_op_build_map,
    [CVM_OP_MAP_ADD]               = cvm_op_map_add,
    [CVM_OP_BUILD_TUPLE]           = cvm_op_build_tuple,
    [CVM_OP_BUILD_SLICE]           = cvm_op_build_slice,
    [CVM_OP_BUILD_CLASS]           = cvm_op_build_class,
    [CVM_OP_UNPACK_SEQUENCE]       = cvm_op_unpack_sequence,
    [CVM_OP_COMPARE_OP]            = cvm_op_compare_op,
    [CVM_OP_BINARY_TRUE_DIV]       = cvm_op_binary_true_div,
    [CVM_OP_BINARY_FLOOR_DIV]      = cvm_op_binary_floor_div,
    [CVM_OP_BINARY_MOD]            = cvm_op_binary_mod,
    [CVM_OP_BINARY_POW]            = cvm_op_binary_pow,
    [CVM_OP_UNARY_NEGATIVE]        = cvm_op_unary_negative,
    [CVM_OP_UNARY_NOT]             = cvm_op_unary_not,
    [CVM_OP_JUMP_IF_TRUE]          = cvm_op_jump_if_true,
    [CVM_OP_JUMP_IF_FALSE_OR_POP]  = cvm_op_jump_if_false_or_pop,
    [CVM_OP_JUMP_IF_TRUE_OR_POP]   = cvm_op_jump_if_true_or_pop,
    [CVM_OP_LOAD_CLOSURE]          = cvm_op_load_closure,
    [CVM_OP_IMPORT_NAME]           = cvm_op_import_name,
    [CVM_OP_IMPORT_FROM]           = cvm_op_import_from,
    [CVM_OP_RAISE]                 = cvm_op_raise,
    [CVM_OP_YIELD_VALUE]           = cvm_op_yield_value,
    [CVM_OP_YIELD_FROM]            = cvm_op_yield_from,
    [CVM_OP_CHECK_EXC_MATCH]       = cvm_op_check_exc_match,
    [CVM_OP_CLEANUP_EXC]           = cvm_op_cleanup_exc,
    [CVM_OP_NOP]                   = cvm_op_nop,
    [CVM_OP_CALL_METHOD_PIC]       = cvm_op_call_method_pic,
    [CVM_OP_FORMAT_VALUE]          = cvm_op_format_value,
    [CVM_OP_BUILD_STRING]          = cvm_op_build_string,
    [CVM_OP_UNPACK_EX]             = cvm_op_unpack_ex,
    [CVM_OP_CALL_FUNCTION_EX]      = cvm_op_call_function_ex,
    [CVM_OP_BINARY_AND]            = cvm_op_binary_and,
    [CVM_OP_BINARY_OR]             = cvm_op_binary_or,
    [CVM_OP_BINARY_XOR]            = cvm_op_binary_xor,
    [CVM_OP_BINARY_LSHIFT]         = cvm_op_binary_lshift,
    [CVM_OP_BINARY_RSHIFT]         = cvm_op_binary_rshift,
    [CVM_OP_UNARY_INVERT]          = cvm_op_unary_invert,
    [CVM_OP_BUILD_SET]             = cvm_op_build_set,
    [CVM_OP_SET_ADD]               = cvm_op_set_add,
    [CVM_OP_BUILD_MAP_UNPACK]      = cvm_op_build_map_unpack,
    [CVM_OP_LIST_EXTEND]           = cvm_op_list_extend,
    [CVM_OP_DELETE_FAST]           = cvm_op_delete_fast,
    [CVM_OP_DELETE_GLOBAL]         = cvm_op_delete_global,
    [CVM_OP_DELETE_ATTR]           = cvm_op_delete_attr,
    [CVM_OP_DELETE_SUBSCR]         = cvm_op_delete_subscr,
    [CVM_OP_LOAD_NAME]             = cvm_op_load_name,
    [CVM_OP_STORE_NAME]            = cvm_op_store_name,
    [CVM_OP_DELETE_NAME]           = cvm_op_delete_name,
    [CVM_OP_LIST_TO_TUPLE]         = cvm_op_list_to_tuple,
    [CVM_OP_LIST_TO_SET]           = cvm_op_list_to_set,
    [CVM_OP_LOAD_LOCALS]           = cvm_op_load_locals,
    [CVM_OP_LOAD_FROM_DICT_OR_GLOBALS] = cvm_op_load_from_dict_or_globals,
    [CVM_OP_LOAD_FROM_DICT_OR_DEREF]   = cvm_op_load_from_dict_or_deref,
    [CVM_OP_UNARY_POSITIVE]        = cvm_op_unary_positive,
    [CVM_OP_PUSH_EXC_INFO]         = cvm_op_push_exc_info,
    [CVM_OP_POP_EXCEPT]            = cvm_op_pop_except,
    [CVM_OP_BINARY_SLICE]          = cvm_op_binary_slice,
    [CVM_OP_SETUP_RANGE]           = cvm_op_setup_range,
    [CVM_OP_FOR_ITER_RANGE]        = cvm_op_for_iter_range,
    [CVM_OP_LOAD_FAST_ATTR]        = cvm_op_load_fast_attr,
    [CVM_OP_STORE_FAST_ATTR]       = cvm_op_store_fast_attr,
    [CVM_OP_STORE_FAST_VIEW]       = cvm_op_store_fast,
    [CVM_OP_CALL_PY_EXACT_ARGS]    = cvm_op_call,
    [CVM_OP_CALL_LEN]              = cvm_op_call_len,
    [CVM_OP_CALL_ISINSTANCE]       = cvm_op_call_isinstance,
    [CVM_OP_CALL_TYPE_INIT]        = cvm_op_call_type_init,
    [CVM_OP_FOR_ITER_GEN]          = cvm_op_for_iter_gen,
    [CVM_OP_CALL_HASATTR]          = cvm_op_call_hasattr,
    [CVM_OP_CALL_GETATTR]          = cvm_op_call_getattr,
    [CVM_OP_COMPARE_JUMP_IF_FALSE] = cvm_op_compare_jump_if_false,
    [CVM_OP_COMPARE_JUMP_IF_TRUE]  = cvm_op_compare_jump_if_true,
    [CVM_OP_CMP_CONST_JUMP_IF_FALSE] = cvm_op_cmp_const_jump_if_false,
    [CVM_OP_CMP_CONST_JUMP_IF_TRUE]  = cvm_op_cmp_const_jump_if_true,
    [CVM_OP_RETURN_CONST]          = cvm_op_return_const,
    [CVM_OP_RETURN_FAST]           = cvm_op_return_fast,
    [CVM_OP_LOAD_FAST_CONST]       = cvm_op_load_fast_const,
    [CVM_OP_LOAD_FAST_2]           = cvm_op_load_fast_2,
    [CVM_OP_STORE_LOAD_FAST]       = cvm_op_store_load_fast,
    [CVM_OP_LOAD_GLOBAL_FAST]      = cvm_op_load_global_fast,
    [CVM_OP_POP_LOAD_FAST]         = cvm_op_pop_load_fast,
    [CVM_OP_SUBSCR_FAST_FAST]      = cvm_op_subscr_fast_fast,
    [CVM_OP_SUBSCR_FAST_CONST]     = cvm_op_subscr_fast_const,
    [CVM_OP_UNPACK_2_FAST]         = cvm_op_unpack_2_fast,
    [CVM_OP_UNPACK_3_FAST]         = cvm_op_unpack_3_fast,
    [CVM_OP_CALL_PY_DEFAULTS]      = cvm_op_call_py_defaults,
    [CVM_OP_BUILD_CONST_KEY_MAP]   = cvm_op_build_const_key_map,
    [CVM_OP_COMPARE_FAST_FAST]     = cvm_op_compare_fast_fast,
    [CVM_OP_CALL_METHOD_KW]        = cvm_op_call_method_kw,
    [CVM_OP_CALL_METHOD_EX]        = cvm_op_call_method_ex,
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

    uint16_t num_cells = 0;
    CvmValue *cells = cvm_frame_init_cells(vm, entry, NULL, locals, &num_cells);

    vm->frames[0].ip = NULL;
    vm->frames[0].code = entry;
    vm->frames[0].locals = NULL;
    vm->frames[0].consts = NULL;
    vm->frames[0].globals = vm->globals;
    vm->frames[0].locals_dict = NULL;
    vm->frames[0].ret_slot = NULL;
    vm->frames[0].cells = cells;
    vm->frames[0].active_gen = NULL;
    vm->frames[0].callee_num_locals = entry->num_locals;
    vm->frames[0].num_cells = num_cells;
    vm->frames[0].stop_on_return = 1;
    vm->frames[0].cells_owned = (cells != NULL) ? 1U : 0U;
    vm->fp = 1;
    vm->sp_cursor = NULL;
    vm->active_locals = locals;

    const uint32_t *ip = entry->code;
    CvmValue *sp = locals + entry->num_locals;
    const CvmValue *consts = entry->consts;
    uint32_t first = *ip++;
    return cvm_dispatch_table[first >> 24](vm, ip, sp, locals, consts, first);
}
