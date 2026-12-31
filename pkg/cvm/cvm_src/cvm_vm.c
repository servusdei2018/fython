//go:build cvm && cgo

#include "../cvm_vm.h"

#if __STDC_HOSTED__
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#else
void *malloc(size_t);
void *calloc(size_t, size_t);
void free(void *);
int memcmp(const void *, const void *, size_t);
_Noreturn void abort(void);
#endif

#if defined(__SANITIZE_ADDRESS__)
#define CVM_OP_CC
#elif defined(__clang__) && !__has_feature(address_sanitizer) && __has_attribute(preserve_none)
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

/* Deferred generator finalization drains at cold-call/return/unwind
 * boundaries only (never in the hot dispatch macro): the register
 * sp/locals are the true stack top at those entries, so syncing
 * sp_cursor first guarantees a closing generator frame lands above all
 * live caller data. fin_draining guards re-entry from finally code. */
CVM_COLD_HELPER static void cvm_maybe_drain_gen_fin(CvmVM *vm, CvmValue *sp, CvmValue *locals) {
    if (CVM_UNLIKELY(vm->fin_len > 0 && !vm->fin_draining)) {
        vm->sp_cursor = sp;
        vm->active_locals = locals;
        cvm_gen_finalize_drain(vm);
    }
    if (CVM_UNLIKELY(vm->weak_pending_len > 0 && !vm->weakref_draining)) {
        vm->sp_cursor = sp;
        vm->active_locals = locals;
        cvm_weakref_drain_pending(vm);
    }
}

/* --- Cold out-of-line helpers (preserve_most prevents hot-path register spills) --- */

CVM_COLD_HELPER static void cvm_frame_free_cells(CvmVM *vm, CvmCallFrame *f) {
    if (f->cells_owned && f->cells != NULL) {
        CvmValue *cells = f->cells;
        uint16_t n = f->num_cells;
        uint8_t owned = f->cells_owned;
        f->cells = NULL;
        f->num_cells = 0;
        f->cells_owned = 0;
        /* owned == 3: borrowed fn->closure->items (kept alive by caller's fn ref). */
        if (owned == 3U) {
            return;
        }
        for (uint16_t i = 0; i < n; i++) {
            if (cells[i] != CVM_UNBOUND) cvm_decref(vm, cells[i]);
        }
        if (owned == 1U) {
            free(cells);
        }
        /* owned == 2: the cells live in the frame's value-stack region. */
    }
}

/* Operand-stack slots reserved between a frame's locals and its operand base
 * when the cells array is inlined in the value stack. */
static inline uint16_t cvm_frame_cells_pad(const CvmCallFrame *f) {
    return (f->cells_owned == 2) ? f->num_cells : 0;
}

CVM_COLD_HELPER static CvmValue *cvm_frame_init_cells(CvmVM *vm, const CvmCodeObject *co,
                                                      CvmTuple *closure,
                                                      const CvmValue *frame_locals,
                                                      CvmValue *storage,
                                                      uint16_t *out_num_cells) {
    uint32_t nc = co->cellvars_len + co->freevars_len;
    if (nc == 0) {
        *out_num_cells = 0;
        return NULL;
    }
    CvmValue *cells = storage;
    if (cells == NULL) {
        cells = (CvmValue *)malloc((size_t)nc * sizeof(CvmValue));
        if (!cells) abort();
    }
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
        if (closure != NULL && i < closure->len) {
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
            CvmValue tb_globals = CVM_UNBOUND;
            if (f->globals_obj != CVM_UNBOUND) {
                tb_globals = f->globals_obj;
            } else if (f->globals != NULL) {
                tb_globals = cvm_from_obj(f->globals);
            }
            CvmValue tb_locals = CVM_UNBOUND;
            bool tb_locals_owned = false;
            if (f->locals_dict != NULL) {
                tb_locals = cvm_from_obj(f->locals_dict);
            } else if (f->locals_mapping != CVM_UNBOUND) {
                tb_locals = f->locals_mapping;
            } else {
                tb_locals = cvm_exc_tb_locals_snapshot(vm, co, cur_locals,
                                                       f->callee_num_locals);
                tb_locals_owned = (tb_locals != CVM_UNBOUND);
            }
            cvm_exc_prepend_tb(vm, vm->exc_val, co, pc, tb_globals, tb_locals);
            if (tb_locals_owned) cvm_decref(vm, tb_locals);
        }

        const CvmExcEntry *handler = cvm_find_exc_handler(co, pc);
        if (handler != NULL && vm->exc_val != CVM_UNBOUND) {
            CvmValue *frame_base = cur_locals + f->callee_num_locals + cvm_frame_cells_pad(f);
            CvmValue *target_sp = frame_base + handler->target_stack_depth;
            /* Async-for/comprehension synthetic handlers resume the enclosing
             * expression after catching StopAsyncIteration; OP_AWAIT already
             * popped the awaitable, so everything remaining on the stack is
             * live context (e.g. an outer callable/argument). The compiler's
             * recorded target depth only counts the comprehension container,
             * so preserve the actual stack below this handler. */
            bool keep_live_stack = false;
            if (cur_sp > target_sp && handler->end_ip == handler->start_ip + 1 &&
                (handler->target_ip >= 0) && handler->start_ip >= 0 &&
                ((co->code[handler->target_ip] >> 24) == (uint32_t)CVM_OP_DUP_TOP) &&
                ((co->code[handler->start_ip] >> 24) == (uint32_t)CVM_OP_AWAIT)) {
                keep_live_stack = true;
            }
            if (!keep_live_stack) {
                while (cur_sp > target_sp) {
                    cvm_decref(vm, *--cur_sp);
                }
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
            vm->sp_cursor = sp;
            vm->active_locals = locals;
            cvm_maybe_drain_gen_fin(vm, sp, locals);
            CVM_DISPATCH_NEXT();
        }

        /* No handler in this frame: unwind operand stack, locals, and cells. */
        CvmValue *frame_base = cur_locals + f->callee_num_locals + cvm_frame_cells_pad(f);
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

        cvm_exc_pop_owned(vm, idx + 1U);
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
    if (__atomic_load_n(&vm->thread_waiters, __ATOMIC_RELAXED) > 0 && vm->go_thread_yield != NULL) {
        vm->go_thread_yield(vm->vm_id);
        if (__atomic_load_n(&vm->thread_waiters, __ATOMIC_RELAXED) == 0) {
            __atomic_store_n(&vm->eval_breaker, 0U, __ATOMIC_RELEASE);
        }
        return;
    }
    __atomic_store_n(&vm->eval_breaker, 0U, __ATOMIC_RELEASE);
}

/* --- Generic CvmInstance Binary Dunder Fallback (CVM_COLD_HELPER) --- */

static inline CvmValue cvm_type_cached_richcmp(const CvmType *t, uint8_t cmp_op,
                                               bool reflected) {
    switch ((CvmCompareOp)cmp_op) {
    case CVM_CMP_LT:  return reflected ? t->cached_gt_fn : t->cached_lt_fn;
    case CVM_CMP_LTE: return reflected ? t->cached_ge_fn : t->cached_le_fn;
    case CVM_CMP_GT:  return reflected ? t->cached_lt_fn : t->cached_gt_fn;
    case CVM_CMP_GTE: return reflected ? t->cached_le_fn : t->cached_ge_fn;
    case CVM_CMP_EQ:  return t->cached_eq_fn;
    case CVM_CMP_NEQ: return t->cached_ne_fn;
    default:          return CVM_NONE;
    }
}

CVM_COLD_HELPER static CvmValue cvm_instance_richcmp(CvmVM *vm, CvmValue a, CvmValue b,
                                                     uint8_t cmp_op, const char *dunder,
                                                     const char *rdunder) {
    if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *ia = (CvmInstance *)cvm_as_obj(a);
        CvmValue fn = cvm_type_cached_richcmp(ia->type, cmp_op, false);
        if (fn == CVM_NONE) {
            CvmValue k = cvm_string_new(vm, dunder, (uint32_t)strlen(dunder));
            fn = cvm_type_lookup_mro(ia->type, k);
            cvm_decref(vm, k);
        }
        if (fn != CVM_UNBOUND) {
            CvmValue r = cvm_call_type_dunder(vm, a, fn, &b, 1);
            if (r != CVM_NOT_IMPL) return r;
            cvm_decref(vm, r);
        }
    }
    if (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *ib = (CvmInstance *)cvm_as_obj(b);
        CvmValue fn = cvm_type_cached_richcmp(ib->type, cmp_op, true);
        if (fn == CVM_NONE) {
            CvmValue k = cvm_string_new(vm, rdunder, (uint32_t)strlen(rdunder));
            fn = cvm_type_lookup_mro(ib->type, k);
            cvm_decref(vm, k);
        }
        if (fn != CVM_UNBOUND) {
            CvmValue r = cvm_call_type_dunder(vm, b, fn, &a, 1);
            if (r != CVM_NOT_IMPL) return r;
            cvm_decref(vm, r);
        }
    }
    return CVM_NOT_IMPL;
}

static inline bool cvm_is_binop_target(CvmValue v) {
    if (!cvm_is_obj(v)) return false;
    uint8_t k = cvm_as_obj(v)->kind;
    return k == CVM_OBJ_INSTANCE ||
           (k == CVM_OBJ_TYPE && ((const CvmType *)cvm_as_obj(v))->metaclass != NULL);
}

CVM_COLD_HELPER CvmValue cvm_instance_binop(CvmVM *vm, CvmValue a, CvmValue b,
                                                   const char *dunder, const char *rdunder) {
    if (cvm_is_binop_target(a)) {
        CvmType *ta = cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE
            ? ((CvmInstance *)cvm_as_obj(a))->type
            : ((CvmType *)cvm_as_obj(a))->metaclass;
        CvmValue k = cvm_string_new(vm, dunder, (uint32_t)strlen(dunder));
        CvmValue fn = cvm_type_lookup_mro(ta, k);
        cvm_decref(vm, k);
        if (fn != CVM_UNBOUND) {
            CvmValue r = cvm_call_type_dunder(vm, a, fn, &b, 1);
            if (r != CVM_NOT_IMPL) return r;
            cvm_decref(vm, r);
        }
    }
    if (cvm_is_binop_target(b)) {
        CvmType *tb = cvm_as_obj(b)->kind == CVM_OBJ_INSTANCE
            ? ((CvmInstance *)cvm_as_obj(b))->type
            : ((CvmType *)cvm_as_obj(b))->metaclass;
        CvmValue k = cvm_string_new(vm, rdunder, (uint32_t)strlen(rdunder));
        CvmValue fn = cvm_type_lookup_mro(tb, k);
        cvm_decref(vm, k);
        if (fn != CVM_UNBOUND) {
            CvmValue r = cvm_call_type_dunder(vm, b, fn, &a, 1);
            if (r != CVM_NOT_IMPL) return r;
            cvm_decref(vm, r);
        }
    }
    return CVM_NOT_IMPL;
}

CVM_COLD_HELPER CvmValue cvm_add_slow(CvmVM *vm, CvmValue a, CvmValue b) {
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
    {
        const uint8_t *ba = NULL, *bb = NULL;
        uint32_t bla = 0, blb = 0;
        if (cvm_bytes_view(a, &ba, &bla) && cvm_bytes_view(b, &bb, &blb)) {
            bool as_ba = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_BYTEARRAY;
            CvmValue r = cvm_bytes_concat(vm, ba, bla, bb, blb, as_ba);
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    if (cvm_is_binop_target(a) || cvm_is_binop_target(b)) {
        CvmValue r = cvm_instance_binop(vm, a, b, "__add__", "__radd__");
        if (r != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
        if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE) {
            CvmValue ki = cvm_string_new(vm, "__iadd__", 8);
            CvmValue ifn = cvm_type_lookup_mro(((CvmInstance *)cvm_as_obj(a))->type, ki);
            cvm_decref(vm, ki);
            if (ifn != CVM_UNBOUND && ifn != CVM_NONE) {
                CvmValue ri = cvm_call_type_dunder(vm, a, ifn, &b, 1);
                if (ri != CVM_NOT_IMPL) {
                    cvm_decref(vm, a);
                    cvm_decref(vm, b);
                    return ri;
                }
                cvm_decref(vm, ri);
            }
        }
        char ta[8], tb[8]; const char *pa = NULL, *pb = NULL; uint32_t la = 0, lb = 0;
        if (cvm_str_view(a, ta, &pa, &la) && cvm_str_view(b, tb, &pb, &lb)) {
            CvmValue sr = cvm_string_concat(vm, a, b);
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return sr;
        }
        CvmValue ua = a, ub = b;
        bool unwrapped = false;
        if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE &&
            ((CvmInstance *)cvm_as_obj(a))->base_val != CVM_UNBOUND) {
            ua = ((CvmInstance *)cvm_as_obj(a))->base_val;
            unwrapped = true;
        }
        if (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_INSTANCE &&
            ((CvmInstance *)cvm_as_obj(b))->base_val != CVM_UNBOUND) {
            ub = ((CvmInstance *)cvm_as_obj(b))->base_val;
            unwrapped = true;
        }
        if (unwrapped) {
            cvm_incref(ua);
            cvm_incref(ub);
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return cvm_add_slow(vm, ua, ub);
        }
    }
    if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue r = cvm_proxy_binary_op(vm, a, b, CVM_OP_BINARY_ADD, true);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (r != CVM_NOT_IMPL) return r;
        cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for +");
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue r = cvm_proxy_binary_op(vm, a, b, CVM_OP_BINARY_ADD, false);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (r != CVM_NOT_IMPL) return r;
        cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for +");
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(a) && cvm_is_obj(b)) {
        uint8_t ka = cvm_as_obj(a)->kind, kb = cvm_as_obj(b)->kind;
        if (ka == CVM_OBJ_LIST && kb == CVM_OBJ_LIST) {
            CvmValue r = cvm_list_concat(vm, (CvmList *)cvm_as_obj(a), (CvmList *)cvm_as_obj(b));
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
        if (ka == CVM_OBJ_LIST && kb == CVM_OBJ_TUPLE) {
            CvmList *la = (CvmList *)cvm_as_obj(a);
            CvmTuple *tb = (CvmTuple *)cvm_as_obj(b);
            CvmList *res = cvm_list_new(vm, la->len + (uint32_t)tb->len);
            for (uint32_t i = 0; i < la->len; i++) cvm_list_append(vm, res, la->items[i]);
            for (uint32_t i = 0; i < tb->len; i++) cvm_list_append(vm, res, tb->items[i]);
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return cvm_from_obj(res);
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

__attribute__((noinline))
CvmValue cvm_proxy_binop_try(CvmVM *vm, CvmValue a, CvmValue b, uint8_t op, const char *sym) {
    bool ap = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY;
    bool bp = cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY;
    if (!ap && !bp) return CVM_NOT_IMPL;
    CvmValue r = ap ? cvm_proxy_binary_op(vm, a, b, op, true)
                    : cvm_proxy_binary_op(vm, a, b, op, false);
    if (r == CVM_NOT_IMPL) {
        char msg[96];
        snprintf(msg, sizeof(msg), "unsupported operand type(s) for %s", sym);
        cvm_set_exception(vm, "TypeError", msg);
        return CVM_UNBOUND;
    }
    return r;
}

CVM_COLD_HELPER static CvmValue cvm_sub_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_binop_target(a) || cvm_is_binop_target(b)) {
        CvmValue r = cvm_instance_binop(vm, a, b, "__sub__", "__rsub__");
        if (r != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_sub(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    {
        bool handled = false;
        CvmValue r = cvm_dictview_binop(vm, a, b, CVM_DICTVIEW_OP_SUB, &handled);
        if (handled || r == CVM_UNBOUND) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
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
    if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue r = cvm_proxy_binary_op(vm, a, b, CVM_OP_BINARY_SUB, true);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (r != CVM_NOT_IMPL) return r;
        cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for -");
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue r = cvm_proxy_binary_op(vm, a, b, CVM_OP_BINARY_SUB, false);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (r != CVM_NOT_IMPL) return r;
        cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for -");
        return CVM_UNBOUND;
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
        const uint8_t *bp = NULL;
        uint32_t blen = 0;
        if (cvm_bytes_view(seq, &bp, &blen)) {
            bool as_ba = cvm_is_obj(seq) && cvm_as_obj(seq)->kind == CVM_OBJ_BYTEARRAY;
            CvmValue r = cvm_bytes_repeat(vm, bp, blen, rep, as_ba);
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    if (cvm_is_binop_target(a) || cvm_is_binop_target(b)) {
        CvmValue r = cvm_instance_binop(vm, a, b, "__mul__", "__rmul__");
        if (r != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    {
        CvmValue pr = cvm_proxy_binop_try(vm, a, b, CVM_OP_BINARY_MUL, "*");
        if (pr != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return pr;
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for *");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_truediv_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_binop_target(a) || cvm_is_binop_target(b)) {
        CvmValue r = cvm_instance_binop(vm, a, b, "__truediv__", "__rtruediv__");
        if (r != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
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
    {
        CvmValue pr = cvm_proxy_binop_try(vm, a, b, CVM_OP_BINARY_TRUE_DIV, "/");
        if (pr != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return pr;
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for /");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_floordiv_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_binop_target(a) || cvm_is_binop_target(b)) {
        CvmValue r = cvm_instance_binop(vm, a, b, "__floordiv__", "__rfloordiv__");
        if (r != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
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
    {
        CvmValue pr = cvm_proxy_binop_try(vm, a, b, CVM_OP_BINARY_FLOOR_DIV, "//");
        if (pr != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return pr;
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for //");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_mod_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_binop_target(a) || cvm_is_binop_target(b)) {
        CvmValue r = cvm_instance_binop(vm, a, b, "__mod__", "__rmod__");
        if (r != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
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
    if (cvm_is_obj(a) && (cvm_as_obj(a)->kind == CVM_OBJ_BYTES || cvm_as_obj(a)->kind == CVM_OBJ_BYTEARRAY)) {
        CvmValue r = cvm_bytes_mod_format(vm, a, b);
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
    {
        CvmValue pr = cvm_proxy_binop_try(vm, a, b, CVM_OP_BINARY_MOD, "%");
        if (pr != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return pr;
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for %");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER CvmValue cvm_pow_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_binop_target(a) || cvm_is_binop_target(b)) {
        CvmValue r = cvm_instance_binop(vm, a, b, "__pow__", "__rpow__");
        if (r != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_pow(vm, a, b, CVM_NONE);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    bool af = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT;
    bool bf = cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_FLOAT;
    if ((af || cvm_is_int_like(a)) && (bf || cvm_is_int_like(b))) {
        double da = af ? ((const CvmFloat *)cvm_as_obj(a))->val : cvm_int_to_double(a);
        double db = bf ? ((const CvmFloat *)cvm_as_obj(b))->val : cvm_int_to_double(b);
        if (da == 0.0 && db < 0.0) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            cvm_set_exception(vm, "ZeroDivisionError", "0.0 cannot be raised to a negative power");
            return CVM_UNBOUND;
        }
        if (da < 0.0 && isfinite(da) && isfinite(db) && floor(db) != db) {
            double mag = pow(-da, db);
            if (isinf(mag)) {
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                cvm_set_exception(vm, "OverflowError", "Numerical result out of range");
                return CVM_UNBOUND;
            }
            double angle = 3.14159265358979323846 * db;
            CvmValue c = cvm_complex_new(vm, mag * cos(angle), mag * sin(angle));
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return c;
        }
        double res = pow(da, db);
        if (isinf(res) && isfinite(da) && isfinite(db)) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            cvm_set_exception(vm, "OverflowError", "Numerical result out of range");
            return CVM_UNBOUND;
        }
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return cvm_float_new(vm, res);
    }
    {
        CvmValue pr = cvm_proxy_binop_try(vm, a, b, CVM_OP_BINARY_POW, "**");
        if (pr != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return pr;
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for **");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_lshift_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_binop_target(a) || cvm_is_binop_target(b)) {
        CvmValue r = cvm_instance_binop(vm, a, b, "__lshift__", "__rlshift__");
        if (r != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_lshift(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    {
        CvmValue pr = cvm_proxy_binop_try(vm, a, b, CVM_OP_BINARY_LSHIFT, "<<");
        if (pr != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return pr;
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for <<");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_rshift_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_binop_target(a) || cvm_is_binop_target(b)) {
        CvmValue r = cvm_instance_binop(vm, a, b, "__rshift__", "__rrshift__");
        if (r != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_rshift(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    {
        CvmValue pr = cvm_proxy_binop_try(vm, a, b, CVM_OP_BINARY_RSHIFT, ">>");
        if (pr != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return pr;
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for >>");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_and_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_binop_target(a) || cvm_is_binop_target(b)) {
        CvmValue r = cvm_instance_binop(vm, a, b, "__and__", "__rand__");
        if (r != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_and(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    {
        bool handled = false;
        CvmValue r = cvm_dictview_binop(vm, a, b, CVM_DICTVIEW_OP_AND, &handled);
        if (handled || r == CVM_UNBOUND) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue r = cvm_proxy_binary_op(vm, a, b, CVM_OP_BINARY_AND, true);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (r != CVM_NOT_IMPL) return r;
        cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for &");
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue r = cvm_proxy_binary_op(vm, a, b, CVM_OP_BINARY_AND, false);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (r != CVM_NOT_IMPL) return r;
        cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for &");
        return CVM_UNBOUND;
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
    {
        CvmValue pr = cvm_proxy_binop_try(vm, a, b, CVM_OP_BINARY_AND, "&");
        if (pr != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return pr;
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for &");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static bool cvm_is_native_unionable(CvmVM *vm, CvmValue v) {
    if (v == CVM_NONE) return true;
    if (!cvm_is_obj(v)) return false;
    CvmObjHeader *h = cvm_as_obj(v);
    return h->kind == CVM_OBJ_TYPE ||
           (h->kind == CVM_OBJ_INSTANCE && (((CvmInstance *)h)->type == vm->type_union ||
                                            ((CvmInstance *)h)->type == vm->type_generic_alias));
}

CVM_COLD_HELPER static CvmValue cvm_or_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_binop_target(a) || cvm_is_binop_target(b)) {
        CvmValue r = cvm_instance_binop(vm, a, b, "__or__", "__ror__");
        if (r != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_or(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    {
        bool handled = false;
        CvmValue r = cvm_dictview_binop(vm, a, b, CVM_DICTVIEW_OP_OR, &handled);
        if (handled || r == CVM_UNBOUND) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    {
        bool a_px = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY;
        bool b_px = cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY;
        bool a_nu = cvm_is_native_unionable(vm, a);
        bool b_nu = cvm_is_native_unionable(vm, b);
        if (((a_nu && (b_nu || b_px)) || (b_nu && a_px)) && !(a == CVM_NONE && b == CVM_NONE)) {
            CvmValue r = cvm_make_union2(vm, a, b);
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue r = cvm_proxy_binary_op(vm, a, b, CVM_OP_BINARY_OR, true);
        if (r == CVM_NOT_IMPL &&
            ((cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY) ||
             cvm_is_native_unionable(vm, b)) && !(a == CVM_NONE && b == CVM_NONE)) {
            CvmValue u = cvm_make_union2(vm, a, b);
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return u;
        }
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (r != CVM_NOT_IMPL) return r;
        cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for |");
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue r = cvm_proxy_binary_op(vm, a, b, CVM_OP_BINARY_OR, false);
        if (r == CVM_NOT_IMPL &&
            ((cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY) ||
             cvm_is_native_unionable(vm, a)) && !(a == CVM_NONE && b == CVM_NONE)) {
            CvmValue u = cvm_make_union2(vm, a, b);
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return u;
        }
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (r != CVM_NOT_IMPL) return r;
        cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for |");
        return CVM_UNBOUND;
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
    /* PEP 604 type | type (UnionType) */
    bool a_unionable = (a == CVM_NONE) || (cvm_is_obj(a) && (cvm_as_obj(a)->kind == CVM_OBJ_TYPE ||
                        (cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE &&
                         (((CvmInstance *)cvm_as_obj(a))->type == vm->type_union ||
                          ((CvmInstance *)cvm_as_obj(a))->type == vm->type_generic_alias))));
    bool b_unionable = (b == CVM_NONE) || (cvm_is_obj(b) && (cvm_as_obj(b)->kind == CVM_OBJ_TYPE ||
                        (cvm_as_obj(b)->kind == CVM_OBJ_INSTANCE &&
                         (((CvmInstance *)cvm_as_obj(b))->type == vm->type_union ||
                          ((CvmInstance *)cvm_as_obj(b))->type == vm->type_generic_alias))));
    if (a_unionable && b_unionable && !(a == CVM_NONE && b == CVM_NONE)) {
        CvmValue r = cvm_make_union2(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    /* Custom __or__ / __ror__ on instances and mappingproxy */
    if (cvm_is_obj(a) && (cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE || cvm_as_obj(a)->kind == CVM_OBJ_MAPPINGPROXY)) {
        CvmType *ta = (cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE)
            ? ((CvmInstance *)cvm_as_obj(a))->type
            : vm->type_mappingproxy;
        CvmValue k = cvm_string_new(vm, "__or__", 6);
        CvmValue fn = cvm_type_lookup_mro(ta, k);
        cvm_decref(vm, k);
        if (fn != CVM_UNBOUND) {
            CvmValue r = cvm_call_type_dunder(vm, a, fn, &b, 1);
            if (r != CVM_NOT_IMPL) {
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                return r;
            }
            cvm_decref(vm, r);
        }
    }
    if (cvm_is_obj(b) && (cvm_as_obj(b)->kind == CVM_OBJ_INSTANCE || cvm_as_obj(b)->kind == CVM_OBJ_MAPPINGPROXY)) {
        CvmType *tb = (cvm_as_obj(b)->kind == CVM_OBJ_INSTANCE)
            ? ((CvmInstance *)cvm_as_obj(b))->type
            : vm->type_mappingproxy;
        CvmValue k = cvm_string_new(vm, "__ror__", 7);
        CvmValue fn = cvm_type_lookup_mro(tb, k);
        cvm_decref(vm, k);
        if (fn != CVM_UNBOUND) {
            CvmValue r = cvm_call_type_dunder(vm, b, fn, &a, 1);
            if (r != CVM_NOT_IMPL) {
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                return r;
            }
            cvm_decref(vm, r);
        }
    }
    {
        CvmType *ta = cvm_val_type(vm, a);
        CvmType *tb = cvm_val_type(vm, b);
        char tmpa[8], tmpb[8];
        const char *na = "object", *nb = "object";
        uint32_t la = 6, lb = 6;
        if (ta != NULL) cvm_str_view(ta->name, tmpa, &na, &la);
        if (tb != NULL) cvm_str_view(tb->name, tmpb, &nb, &lb);
        char msg[192];
        snprintf(msg, sizeof(msg), "unsupported operand type(s) for |: '%.*s' and '%.*s'",
                 (int)(la < 64 ? la : 64), na, (int)(lb < 64 ? lb : 64), nb);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        cvm_set_exception(vm, "TypeError", msg);
        return CVM_UNBOUND;
    }
}

CVM_COLD_HELPER static CvmValue cvm_xor_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_is_binop_target(a) || cvm_is_binop_target(b)) {
        CvmValue r = cvm_instance_binop(vm, a, b, "__xor__", "__rxor__");
        if (r != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        CvmValue r = cvm_int_xor(vm, a, b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    }
    {
        bool handled = false;
        CvmValue r = cvm_dictview_binop(vm, a, b, CVM_DICTVIEW_OP_XOR, &handled);
        if (handled || r == CVM_UNBOUND) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue r = cvm_proxy_binary_op(vm, a, b, CVM_OP_BINARY_XOR, true);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (r != CVM_NOT_IMPL) return r;
        cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for ^");
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue r = cvm_proxy_binary_op(vm, a, b, CVM_OP_BINARY_XOR, false);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (r != CVM_NOT_IMPL) return r;
        cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for ^");
        return CVM_UNBOUND;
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
    {
        CvmValue pr = cvm_proxy_binop_try(vm, a, b, CVM_OP_BINARY_XOR, "^");
        if (pr != CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return pr;
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for ^");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_neg_slow(CvmVM *vm, CvmValue a) {
    if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE) {
        CvmValue k = cvm_string_new(vm, "__neg__", 7);
        CvmValue fn = cvm_type_lookup_mro(((const CvmInstance *)cvm_as_obj(a))->type, k);
        cvm_decref(vm, k);
        if (fn != CVM_UNBOUND) {
            CvmValue r = cvm_call_value(vm, fn, &a, 1, NULL);
            cvm_decref(vm, a);
            return r;
        }
    }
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
    if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE) {
        CvmValue k = cvm_string_new(vm, "__pos__", 7);
        CvmValue fn = cvm_type_lookup_mro(((const CvmInstance *)cvm_as_obj(a))->type, k);
        cvm_decref(vm, k);
        if (fn != CVM_UNBOUND) {
            CvmValue r = cvm_call_value(vm, fn, &a, 1, NULL);
            cvm_decref(vm, a);
            return r;
        }
    }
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
    if (cvm_is_obj(a)) {
        uint8_t kind = cvm_as_obj(a)->kind;
        if (kind == CVM_OBJ_INSTANCE) {
            CvmValue k = cvm_string_new(vm, "__invert__", 10);
            CvmValue fn = cvm_type_lookup_mro(((const CvmInstance *)cvm_as_obj(a))->type, k);
            cvm_decref(vm, k);
            if (fn != CVM_UNBOUND) {
                CvmValue r = cvm_call_value(vm, fn, &a, 1, NULL);
                cvm_decref(vm, a);
                return r;
            }
        }
        if (kind == CVM_OBJ_GO_PROXY || kind == CVM_OBJ_INSTANCE) {
            CvmValue prox = (kind == CVM_OBJ_GO_PROXY) ? a : cvm_proxy_base_of(a);
            if (prox != CVM_UNBOUND) {
                CvmValue k = cvm_string_new(vm, "__invert__", 10);
                CvmValue fn = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(prox), k);
                cvm_decref(vm, k);
                if (fn == CVM_UNBOUND) {
                    if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") == 0) {
                        cvm_clear_exception(vm);
                    } else if (vm->exc_pending) {
                        cvm_decref(vm, a);
                        return CVM_UNBOUND;
                    }
                } else {
                    CvmValue res = cvm_call_value(vm, fn, NULL, 0, NULL);
                    cvm_decref(vm, fn);
                    cvm_decref(vm, a);
                    return res;
                }
            }
        }
    }
    if (cvm_is_int_like(a)) {
        CvmValue r = cvm_int_invert(vm, a);
        cvm_decref(vm, a);
        return r;
    }
    cvm_decref(vm, a);
    cvm_set_exception(vm, "TypeError", "bad operand type for unary ~");
    return CVM_UNBOUND;
}

/* Bounded scan: does this container hold a plain Python-class instance
 * (base_val UNBOUND) whose custom __eq__ could turn a structural
 * mismatch into equality? Used to gate the VM-aware equality fallback
 * in compare paths so plain-data comparisons keep the fast path. Only
 * runs after cvm_val_equal already failed, so the scan cost lands on
 * the mismatch path only. */
static bool cvm_seq_has_plain_instance_d(CvmValue v, int depth) {
    if (!cvm_is_obj(v) || depth < 0) return false;
    const CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_INSTANCE) {
        /* Any instance (incl. builtin-subclass instances with base_val,
         * e.g. NamedTuple segments) needs the VM-aware equality path:
         * the identity-aware structural compare cannot honor slot
         * __eq__ for them. */
        return true;
    }
    if (h->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *t = (const CvmTuple *)h;
        for (uint32_t i = 0; i < t->len; i++) {
            if (cvm_seq_has_plain_instance_d(t->items[i], depth - 1)) return true;
        }
        return false;
    }
    if (h->kind == CVM_OBJ_LIST) {
        const CvmList *l = (const CvmList *)h;
        for (uint32_t i = 0; i < l->len; i++) {
            if (cvm_seq_has_plain_instance_d(l->items[i], depth - 1)) return true;
        }
        return false;
    }
    if (h->kind == CVM_OBJ_DICT) {
        CvmDict *d = (CvmDict *)h;
        uint32_t n = cvm_dict_nentries(d);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, val = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(d, i, &k, &val)) continue;
            if (cvm_seq_has_plain_instance_d(k, depth - 1)) return true;
            if (cvm_seq_has_plain_instance_d(val, depth - 1)) return true;
        }
        return false;
    }
    return false;
}

static bool cvm_seq_has_proxy_shallow(CvmValue v) {
    if (!cvm_is_obj(v)) return false;
    const CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *t = (const CvmTuple *)h;
        for (uint32_t i = 0; i < t->len; i++) {
            if (cvm_proxy_base_of(t->items[i]) != CVM_UNBOUND) return true;
            if (cvm_is_obj(t->items[i]) && cvm_as_obj(t->items[i])->kind == CVM_OBJ_WEAKREF) return true;
        }
        return false;
    }
    if (h->kind == CVM_OBJ_LIST) {
        const CvmList *l = (const CvmList *)h;
        for (uint32_t i = 0; i < l->len; i++) {
            if (cvm_proxy_base_of(l->items[i]) != CVM_UNBOUND) return true;
            if (cvm_is_obj(l->items[i]) && cvm_as_obj(l->items[i])->kind == CVM_OBJ_WEAKREF) return true;
        }
        return false;
    }
    return false;
}

static bool cvm_val_equal_fast_or_vm(CvmVM *vm, CvmValue a, CvmValue b) {
    if (cvm_val_equal(a, b)) return true;
    if ((cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_WEAKREF) ||
        (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_WEAKREF)) {
        return cvm_val_equal_vm(vm, a, b);
    }
    if (cvm_proxy_base_of(a) != CVM_UNBOUND || cvm_proxy_base_of(b) != CVM_UNBOUND ||
        cvm_seq_has_proxy_shallow(a) || cvm_seq_has_proxy_shallow(b)) {
        return cvm_val_equal_vm(vm, a, b);
    }
    if (!cvm_seq_has_plain_instance_d(a, 4) && !cvm_seq_has_plain_instance_d(b, 4)) {
        /* Identity-before-equality fallback (cold mismatch path only):
         * structurally-equal containers holding identical elements
         * (e.g. the same NaN object) compare equal in CPython even
         * though cvm_val_equal's value comparison rejected them. */
        return cvm_seq_equal_identity_aware(a, b);
    }
    return cvm_val_equal_vm(vm, a, b);
}

CVM_COLD_HELPER static CvmValue cvm_compare_slow(CvmVM *vm, CvmValue a, CvmValue b, uint8_t cmp_op);

CVM_COLD_HELPER static CvmValue cvm_compare_slow_at(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                    CvmValue a, CvmValue b, uint8_t cmp_op) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue r = cvm_compare_slow(vm, a, b, cmp_op);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return r;
}

__attribute__((noinline))
static void cvm_set_cmp_type_error(CvmVM *vm, CvmValue a, CvmValue b, uint8_t cmp_op) {
    const char *op_str = "?";
    switch ((CvmCompareOp)cmp_op) {
    case CVM_CMP_LT:  op_str = "<"; break;
    case CVM_CMP_LTE: op_str = "<="; break;
    case CVM_CMP_GT:  op_str = ">"; break;
    case CVM_CMP_GTE: op_str = ">="; break;
    default: break;
    }
    CvmType *ta = cvm_val_type(vm, a);
    CvmType *tb = cvm_val_type(vm, b);
    char atmp[8], btmp[8];
    const char *ap = "object", *bp = "object";
    uint32_t al = 6, bl = 6;
    if (ta != NULL) cvm_str_view(ta->name, atmp, &ap, &al);
    if (tb != NULL) cvm_str_view(tb->name, btmp, &bp, &bl);
    char msg[192];
    snprintf(msg, sizeof(msg), "'%s' not supported between instances of '%.*s' and '%.*s'",
             op_str, (int)(al < 60 ? al : 60), ap, (int)(bl < 60 ? bl : 60), bp);
    cvm_set_exception(vm, "TypeError", msg);
}

__attribute__((noinline))
static CvmValue cvm_call_member_descr_slot(CvmVM *vm, CvmInstance *inst, CvmValue call_fn,
                                           const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    CvmMemberDescr *md = (CvmMemberDescr *)cvm_as_obj(call_fn);
    CvmValue sv = CVM_UNBOUND;
    if (!cvm_instance_get_slot(inst, md->name, &sv, NULL)) {
        cvm_set_exception(vm, "AttributeError", "object has no attribute '__call__'");
        return CVM_UNBOUND;
    }
    cvm_incref(sv);
    CvmValue r = cvm_call_value(vm, sv, args, argc, kwargs);
    cvm_decref(vm, sv);
    return r;
}

CVM_COLD_HELPER static CvmValue cvm_compare_slow(CvmVM *vm, CvmValue a, CvmValue b, uint8_t cmp_op) {
    bool res = false;

    /* Fast path 1: IS / IS_NOT identity check */
    if (cmp_op == CVM_CMP_IS || cmp_op == CVM_CMP_IS_NOT) {
        res = (cmp_op == CVM_CMP_IS) ? (a == b) : (a != b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return cvm_from_bool(res);
    }

    /* Fast path 2: None / Bool equality */
    if ((cmp_op == CVM_CMP_EQ || cmp_op == CVM_CMP_NEQ) &&
        (a == CVM_NONE || b == CVM_NONE)) {
        bool eq = (a == b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return cvm_from_bool(cmp_op == CVM_CMP_EQ ? eq : !eq);
    }

    /* Fast path 3: SMI-SMI comparisons (when invoked from generic compare sites) */
    if (cvm_is_smi(a) && cvm_is_smi(b) && cmp_op <= CVM_CMP_GTE) {
        int64_t ia = cvm_as_smi(a);
        int64_t ib = cvm_as_smi(b);
        switch ((CvmCompareOp)cmp_op) {
        case CVM_CMP_LT:  return cvm_from_bool(ia < ib);
        case CVM_CMP_LTE: return cvm_from_bool(ia <= ib);
        case CVM_CMP_EQ:  return cvm_from_bool(ia == ib);
        case CVM_CMP_NEQ: return cvm_from_bool(ia != ib);
        case CVM_CMP_GT:  return cvm_from_bool(ia > ib);
        case CVM_CMP_GTE: return cvm_from_bool(ia >= ib);
        default:          return CVM_FALSE;
        }
    }

    /* Inline-string comparisons: the tagged value fully encodes the bytes,
     * so equality is a single 64-bit compare. */
    if (cvm_is_sstr(a) && cvm_is_sstr(b)) {
        if (cmp_op == CVM_CMP_EQ || cmp_op == CVM_CMP_NEQ) {
            bool eq = (a == b);
            return cvm_from_bool(cmp_op == CVM_CMP_EQ ? eq : !eq);
        }
        if (cmp_op <= CVM_CMP_GTE) {
            int c = cvm_str_cmp(a, b);
            switch ((CvmCompareOp)cmp_op) {
            case CVM_CMP_LT:  return cvm_from_bool(c < 0);
            case CVM_CMP_LTE: return cvm_from_bool(c <= 0);
            case CVM_CMP_GT:  return cvm_from_bool(c > 0);
            case CVM_CMP_GTE: return cvm_from_bool(c >= 0);
            default:          return CVM_FALSE;
            }
        }
    }
    /* Heap-string equality & ordering: pointer, length, cached hash, then memcmp. */
    if (cmp_op <= CVM_CMP_GTE &&
        cvm_is_obj(a) && cvm_is_obj(b) &&
        cvm_as_obj(a)->kind == CVM_OBJ_STRING && cvm_as_obj(b)->kind == CVM_OBJ_STRING) {
        const CvmString *sa = (const CvmString *)cvm_as_obj(a);
        const CvmString *sb = (const CvmString *)cvm_as_obj(b);
        if (cmp_op == CVM_CMP_EQ || cmp_op == CVM_CMP_NEQ) {
            bool eq = (sa == sb) ||
                      (sa->len == sb->len && sa->hash == sb->hash &&
                       (sa->len == 0 || memcmp(sa->data, sb->data, sa->len) == 0));
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return cvm_from_bool(cmp_op == CVM_CMP_EQ ? eq : !eq);
        }
        int c = 0;
        if (sa != sb) {
            uint32_t mn = (sa->len < sb->len) ? sa->len : sb->len;
            c = (mn > 0) ? memcmp(sa->data, sb->data, mn) : 0;
            if (c == 0) c = (sa->len > sb->len) - (sa->len < sb->len);
        }
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        switch ((CvmCompareOp)cmp_op) {
        case CVM_CMP_LT:  return cvm_from_bool(c < 0);
        case CVM_CMP_LTE: return cvm_from_bool(c <= 0);
        case CVM_CMP_GT:  return cvm_from_bool(c > 0);
        case CVM_CMP_GTE: return cvm_from_bool(c >= 0);
        default:          return CVM_FALSE;
        }
    }

    /* Dict-view set-like comparisons (rare; after primitive fast paths). */
    if ((cmp_op == CVM_CMP_EQ || cmp_op == CVM_CMP_NEQ) &&
        cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_DICT_VIEW &&
        cvm_as_obj(a)->aux == CVM_DICT_VIEW_VALUES) {
        bool eq = (cmp_op == CVM_CMP_EQ) ? (a == b) : (a != b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return cvm_from_bool(eq);
    }
    if (cmp_op <= CVM_CMP_GTE &&
        cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_DICT_VIEW &&
        cvm_is_obj(b) && (cvm_as_obj(b)->kind == CVM_OBJ_DICT_VIEW ||
                          cvm_as_obj(b)->kind == CVM_OBJ_SET ||
                          cvm_as_obj(b)->kind == CVM_OBJ_FROZENSET)) {
        bool handled = false;
        CvmValue r = cvm_dictview_richcmp(vm, a, b, cmp_op, &handled);
        if (handled) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }
    if (cmp_op <= CVM_CMP_GTE &&
        cvm_is_obj(a) && (cvm_as_obj(a)->kind == CVM_OBJ_SET || cvm_as_obj(a)->kind == CVM_OBJ_FROZENSET) &&
        cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_DICT_VIEW) {
        uint8_t rcmp = cmp_op;
        switch (cmp_op) {
        case CVM_CMP_LT:  rcmp = CVM_CMP_GT; break;
        case CVM_CMP_LTE: rcmp = CVM_CMP_GTE; break;
        case CVM_CMP_GT:  rcmp = CVM_CMP_LT; break;
        case CVM_CMP_GTE: rcmp = CVM_CMP_LTE; break;
        default: break;
        }
        bool handled = false;
        CvmValue r = cvm_dictview_richcmp(vm, b, a, rcmp, &handled);
        if (handled) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return r;
        }
    }

    if (cmp_op == CVM_CMP_IN || cmp_op == CVM_CMP_NOT_IN) {
        bool err = false;
        bool found = cvm_val_contains(vm, b, a, &err);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        if (err) return CVM_UNBOUND;
        return cvm_from_bool(cmp_op == CVM_CMP_IN ? found : !found);
    } else if ((cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY) ||
               (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY)) {
        bool a_proxy = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY;
        CvmValue r = cvm_proxy_richcmp(vm, a, b, cmp_op, a_proxy);
        if (cmp_op == CVM_CMP_EQ || cmp_op == CVM_CMP_NEQ) {
            const char *dunder = (cmp_op == CVM_CMP_EQ) ? "__eq__" : "__ne__";
            CvmValue inst = CVM_UNBOUND;
            CvmValue other = CVM_UNBOUND;
            bool inst_is_a = false;
            if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE) {
                inst = a; other = b; inst_is_a = true;
            } else if (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_INSTANCE) {
                inst = b; other = a;
            }
            if (inst != CVM_UNBOUND) {
                bool try_inst = inst_is_a || r == CVM_NOT_IMPL ||
                                (cmp_op == CVM_CMP_EQ && r == CVM_FALSE) ||
                                (cmp_op == CVM_CMP_NEQ && r == CVM_TRUE);
                if (try_inst) {
                    CvmValue dr = cvm_instance_richcmp(vm, inst, other, cmp_op, dunder, dunder);
                    if (dr != CVM_NOT_IMPL) {
                        if (r != CVM_NOT_IMPL) cvm_decref(vm, r);
                        cvm_decref(vm, a);
                        cvm_decref(vm, b);
                        return dr;
                    }
                }
            }
        }
        if (r == CVM_NOT_IMPL) {
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            if (cmp_op == CVM_CMP_EQ) return CVM_FALSE;
            if (cmp_op == CVM_CMP_NEQ) return CVM_TRUE;
            cvm_set_exception(vm, "TypeError", "comparison not supported between instances");
            return CVM_UNBOUND;
        }
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        return r;
    } else if (cmp_op == CVM_CMP_EQ || cmp_op == CVM_CMP_NEQ) {
        if ((cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_MAPPINGPROXY) ||
            (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_MAPPINGPROXY)) {
            CvmValue mpv = (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_MAPPINGPROXY) ? a : b;
            CvmValue oth = (mpv == a) ? b : a;
            CvmValue k = cvm_string_new(vm, "__eq__", 6);
            CvmValue fn = cvm_type_lookup_mro(vm->type_mappingproxy, k);
            cvm_decref(vm, k);
            if (fn != CVM_UNBOUND) {
                CvmValue cargs[2] = { mpv, oth };
                CvmValue r = cvm_call_value(vm, fn, cargs, 2, NULL);
                if (r == CVM_UNBOUND) {
                    cvm_decref(vm, a);
                    cvm_decref(vm, b);
                    return CVM_UNBOUND;
                }
                if (r != CVM_NOT_IMPL) {
                    bool eqv = (r == CVM_TRUE);
                    cvm_decref(vm, r);
                    cvm_decref(vm, a);
                    cvm_decref(vm, b);
                    return cvm_from_bool(cmp_op == CVM_CMP_EQ ? eqv : !eqv);
                }
                cvm_decref(vm, r);
            }
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return cvm_from_bool(cmp_op == CVM_CMP_NEQ);
        }
        if ((cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_WEAKREF) ||
            (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_WEAKREF)) {
            bool eq = cvm_weakref_equal_vm(vm, a, b);
            res = (cmp_op == CVM_CMP_EQ) ? eq : !eq;
        } else if ((cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE) ||
            (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_INSTANCE)) {
            const char *dunder = (cmp_op == CVM_CMP_EQ) ? "__eq__" : "__ne__";
            CvmValue dr = cvm_instance_richcmp(vm, a, b, cmp_op, dunder, dunder);
            if (dr != CVM_NOT_IMPL) {
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                return dr;
            }
        }
        if (!((cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_WEAKREF) ||
              (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_WEAKREF))) {
            bool eq = cvm_val_equal_fast_or_vm(vm, a, b);
            res = (cmp_op == CVM_CMP_EQ) ? eq : !eq;
        }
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
                } else if ((ka == CVM_OBJ_BYTES || ka == CVM_OBJ_BYTEARRAY) &&
                           (kb == CVM_OBJ_BYTES || kb == CVM_OBJ_BYTEARRAY)) {
                    const uint8_t *ba = NULL, *bb = NULL; uint32_t bla = 0, blb = 0;
                    cvm_bytes_view(a, &ba, &bla);
                    cvm_bytes_view(b, &bb, &blb);
                    c = cvm_bytes_cmp(ba, bla, bb, blb);
                    ok = true;
                } else if (ka == CVM_OBJ_INSTANCE || kb == CVM_OBJ_INSTANCE) {
                    const char *dn = NULL, *rdn = NULL;
                    switch ((CvmCompareOp)cmp_op) {
                    case CVM_CMP_LT:  dn = "__lt__"; rdn = "__gt__"; break;
                    case CVM_CMP_LTE: dn = "__le__"; rdn = "__ge__"; break;
                    case CVM_CMP_GT:  dn = "__gt__"; rdn = "__lt__"; break;
                    case CVM_CMP_GTE: dn = "__ge__"; rdn = "__le__"; break;
                    default: break;
                    }
                    if (dn != NULL) {
                        CvmValue dr = cvm_instance_richcmp(vm, a, b, cmp_op, dn, rdn);
                        if (dr != CVM_NOT_IMPL) {
                            cvm_decref(vm, a);
                            cvm_decref(vm, b);
                            return dr;
                        }
                    }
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
        if (!ok && ((cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE) ||
                    (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_INSTANCE))) {
            const char *dn = NULL, *rdn = NULL;
            switch ((CvmCompareOp)cmp_op) {
            case CVM_CMP_LT:  dn = "__lt__"; rdn = "__gt__"; break;
            case CVM_CMP_LTE: dn = "__le__"; rdn = "__ge__"; break;
            case CVM_CMP_GT:  dn = "__gt__"; rdn = "__lt__"; break;
            case CVM_CMP_GTE: dn = "__ge__"; rdn = "__le__"; break;
            default: break;
            }
            if (dn != NULL) {
                CvmValue dr = cvm_instance_richcmp(vm, a, b, cmp_op, dn, rdn);
                if (dr != CVM_NOT_IMPL) {
                    cvm_decref(vm, a);
                    cvm_decref(vm, b);
                    return dr;
                }
            }
            CvmValue ua = a, ub = b;
            bool unwrapped = false;
            if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE &&
                ((CvmInstance *)cvm_as_obj(a))->base_val != CVM_UNBOUND) {
                ua = ((CvmInstance *)cvm_as_obj(a))->base_val;
                unwrapped = true;
            }
            if (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_INSTANCE &&
                ((CvmInstance *)cvm_as_obj(b))->base_val != CVM_UNBOUND) {
                ub = ((CvmInstance *)cvm_as_obj(b))->base_val;
                unwrapped = true;
            }
            if (unwrapped) {
                cvm_incref(ua);
                cvm_incref(ub);
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                return cvm_compare_slow(vm, ua, ub, cmp_op);
            }
        }
        if (!ok) {
            if (!err) cvm_set_cmp_type_error(vm, a, b, cmp_op);
            cvm_decref(vm, a);
            cvm_decref(vm, b);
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

CVM_COLD_HELPER static bool cvm_val_as_index_i64_slow(CvmVM *vm, CvmValue v, int64_t *out) {
    CvmValue k = cvm_string_new_ascii(vm, "__index__", 9);
    CvmValue fn = cvm_getattr(vm, v, k);
    cvm_decref(vm, k);
    if (fn == CVM_UNBOUND) {
        if (vm->exc_pending) {
            if (strcmp(vm->exc_type, "AttributeError") == 0) cvm_clear_exception(vm);
            else return false;
        }
        return false;
    }
    CvmValue r = cvm_call_value(vm, fn, NULL, 0, NULL);
    cvm_decref(vm, fn);
    if (r == CVM_UNBOUND) return false;
    bool ok = cvm_val_as_i64(r, out);
    if (!ok) {
        cvm_decref(vm, r);
        cvm_set_exception(vm, "TypeError", "__index__ returned non-int");
        return false;
    }
    cvm_decref(vm, r);
    return true;
}

bool cvm_val_as_index_i64(CvmVM *vm, CvmValue v, int64_t *out) {
    if (cvm_val_as_i64(v, out)) return true;
    if (!cvm_is_obj(v)) return false;
    uint8_t kind = cvm_as_obj(v)->kind;
    if (kind != CVM_OBJ_INSTANCE && kind != CVM_OBJ_GO_PROXY) return false;
    return cvm_val_as_index_i64_slow(vm, v, out);
}

CVM_COLD_HELPER static bool cvm_cmp_val_truthy_decref(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                      CvmValue cv) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    bool res = cvm_val_truthy_full(vm, cv);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    cvm_decref(vm, cv);
    return res;
}

CVM_COLD_HELPER static CvmValue cvm_subscr_slow(CvmVM *vm, CvmValue cont, CvmValue key) {
    if (cvm_is_sstr(cont) || (cvm_is_obj(cont) && cvm_as_obj(cont)->kind == CVM_OBJ_STRING)) {
        int64_t idx = 0;
        CvmValue r = CVM_UNBOUND;
        if (cvm_val_as_index_i64(vm, key, &idx)) {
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
            if (cvm_val_as_index_i64(vm, key, &idx)) {
                CvmTuple *t = (CvmTuple *)h;
                int64_t n = (int64_t)t->len;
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
            if (cvm_val_as_index_i64(vm, key, &idx)) {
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
        } else if (h->kind == CVM_OBJ_RANGE) {
            CvmRange *rg = (CvmRange *)h;
            int64_t rlen = 0;
            if (rg->step > 0) {
                rlen = (rg->stop > rg->start) ? (rg->stop - rg->start + rg->step - 1) / rg->step : 0;
            } else if (rg->step < 0) {
                rlen = (rg->start > rg->stop) ? (rg->start - rg->stop - rg->step - 1) / (-rg->step) : 0;
            }
            int64_t idx = 0;
            if (cvm_val_as_index_i64(vm, key, &idx)) {
                int64_t i = idx;
                if (i < 0) i += rlen;
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                if (i >= 0 && i < rlen) {
                    return cvm_int_from_i64(vm, rg->start + i * rg->step);
                }
                cvm_set_exception(vm, "IndexError", "range object index out of range");
                return CVM_UNBOUND;
            }
            if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
                CvmSlice *sl = (CvmSlice *)cvm_as_obj(key);
                int64_t sstep = 1;
                if (sl->step != CVM_NONE && !cvm_val_as_i64(sl->step, &sstep)) {
                    cvm_decref(vm, cont);
                    cvm_decref(vm, key);
                    cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
                    return CVM_UNBOUND;
                }
                if (sstep == 0) {
                    cvm_decref(vm, cont);
                    cvm_decref(vm, key);
                    cvm_set_exception(vm, "ValueError", "slice step cannot be zero");
                    return CVM_UNBOUND;
                }
                int64_t start = (sstep > 0) ? 0 : rlen - 1;
                int64_t stop = (sstep > 0) ? rlen : -1;
                int64_t lower = (sstep > 0) ? 0 : -1;
                int64_t upper = (sstep > 0) ? rlen : rlen - 1;
                if (sl->start != CVM_NONE) {
                    if (!cvm_val_as_i64(sl->start, &start)) {
                        cvm_decref(vm, cont);
                        cvm_decref(vm, key);
                        cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
                        return CVM_UNBOUND;
                    }
                    if (start < 0) start += rlen;
                    if (start < lower) start = lower;
                    if (start > upper) start = upper;
                }
                if (sl->stop != CVM_NONE) {
                    if (!cvm_val_as_i64(sl->stop, &stop)) {
                        cvm_decref(vm, cont);
                        cvm_decref(vm, key);
                        cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
                        return CVM_UNBOUND;
                    }
                    if (stop < 0) stop += rlen;
                    if (stop < lower) stop = lower;
                    if (stop > upper) stop = upper;
                }
                int64_t nstart = rg->start + start * rg->step;
                int64_t nstop = rg->start + stop * rg->step;
                int64_t nstep = rg->step * sstep;
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                CvmRange *nr = cvm_range_new(vm, nstart, nstop, nstep);
                return cvm_from_obj((void *)nr);
            }
            cvm_decref(vm, cont);
            cvm_decref(vm, key);
            cvm_set_exception(vm, "TypeError", "range indices must be integers or slices, not float");
            return CVM_UNBOUND;
        } else if (h->kind == CVM_OBJ_DICT) {
            if (dict_key_unhashable(key)) {
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                cvm_set_exception(vm, "TypeError", "unhashable type");
                return CVM_UNBOUND;
            }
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
        } else if (h->kind == CVM_OBJ_BYTES || h->kind == CVM_OBJ_BYTEARRAY) {
            const uint8_t *bp = NULL; uint32_t blen = 0;
            cvm_bytes_view(cont, &bp, &blen);
            bool as_ba = (h->kind == CVM_OBJ_BYTEARRAY);
            int64_t idx = 0;
            if (cvm_val_as_index_i64(vm, key, &idx)) {
                int64_t n = (int64_t)blen;
                if (idx < 0) idx += n;
                if (idx >= 0 && idx < n) {
                    uint8_t bv = bp[idx];
                    cvm_decref(vm, cont);
                    cvm_decref(vm, key);
                    return cvm_from_smi((int64_t)bv);
                }
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                cvm_set_exception(vm, "IndexError", "index out of range");
                return CVM_UNBOUND;
            }
            if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
                CvmSlice *sl = (CvmSlice *)cvm_as_obj(key);
                CvmValue r = cvm_bytes_slice(vm, bp, blen, sl->start, sl->stop, sl->step, as_ba);
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                return r;
            }
        } else if (h->kind == CVM_OBJ_MEMORYVIEW) {
            CvmMemoryView *mv = (CvmMemoryView *)h;
            if (mv->released) {
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                cvm_set_exception(vm, "ValueError", "operation forbidden on released memoryview object");
                return CVM_UNBOUND;
            }
            int64_t idx = 0;
            if (cvm_val_as_index_i64(vm, key, &idx)) {
                if (idx < 0) idx += mv->len;
                if (idx >= 0 && idx < mv->len) {
                    uint8_t bv = mv->ptr[idx * mv->stride];
                    cvm_decref(vm, cont);
                    cvm_decref(vm, key);
                    return cvm_from_smi((int64_t)bv);
                }
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                cvm_set_exception(vm, "IndexError", "index out of range");
                return CVM_UNBOUND;
            }
            if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
                CvmSlice *sl = (CvmSlice *)cvm_as_obj(key);
                CvmMemoryView *sub = cvm_memoryview_slice(vm, mv, sl->start, sl->stop, sl->step);
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                return (sub != NULL) ? cvm_from_obj(sub) : CVM_UNBOUND;
            }
        } else if (h->kind == CVM_OBJ_INSTANCE) {
            CvmInstance *inst = (CvmInstance *)h;
            CvmValue fn = inst->type->cached_getitem_fn;
            if (fn == CVM_NONE) {
                CvmValue k_gi = cvm_string_new(vm, "__getitem__", 11);
                fn = cvm_type_lookup_mro(inst->type, k_gi);
                cvm_decref(vm, k_gi);
            }
            if (fn != CVM_UNBOUND) {
                CvmValue args[2] = { cont, key };
                CvmValue r = cvm_call_value(vm, fn, args, 2, NULL);
                if (r == CVM_UNBOUND && vm->exc_pending && inst->base_val != CVM_UNBOUND &&
                    cvm_is_obj(inst->base_val) && cvm_as_obj(inst->base_val)->kind == CVM_OBJ_DICT &&
                    vm->exc_val != CVM_UNBOUND &&
                    cvm_exc_matches(vm, vm->exc_val, cvm_from_obj(vm->type_key_error))) {
                    CvmValue k_miss2 = cvm_string_new(vm, "__missing__", 11);
                    CvmValue mfn2 = cvm_type_lookup_mro(inst->type, k_miss2);
                    cvm_decref(vm, k_miss2);
                    if (mfn2 != CVM_UNBOUND && mfn2 != CVM_NONE) {
                        cvm_clear_exception(vm);
                        CvmValue margs2[2] = { cont, key };
                        CvmValue mr2 = cvm_call_value(vm, mfn2, margs2, 2, NULL);
                        cvm_decref(vm, cont);
                        cvm_decref(vm, key);
                        return mr2;
                    }
                }
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                return r;
            }
            if (inst->base_val != CVM_UNBOUND) {
                CvmValue bv = inst->base_val;
                if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_DICT) {
                    if (dict_key_unhashable(key)) {
                        cvm_decref(vm, cont);
                        cvm_decref(vm, key);
                        cvm_set_exception(vm, "TypeError", "unhashable type");
                        return CVM_UNBOUND;
                    }
                    CvmValue found_v = CVM_UNBOUND;
                    if (cvm_dict_get((CvmDict *)cvm_as_obj(bv), key, &found_v)) {
                        cvm_incref(found_v);
                        cvm_decref(vm, cont);
                        cvm_decref(vm, key);
                        return found_v;
                    }
                    CvmValue k_miss = cvm_string_new(vm, "__missing__", 11);
                    CvmValue mfn = cvm_type_lookup_mro(inst->type, k_miss);
                    cvm_decref(vm, k_miss);
                    if (mfn != CVM_UNBOUND && mfn != CVM_NONE) {
                        CvmValue margs[2] = { cont, key };
                        CvmValue mr = cvm_call_value(vm, mfn, margs, 2, NULL);
                        cvm_decref(vm, cont);
                        cvm_decref(vm, key);
                        return mr;
                    }
                }
                cvm_incref(bv);
                cvm_decref(vm, cont);
                return cvm_subscr_slow(vm, bv, key);
            }
        } else if (h->kind == CVM_OBJ_TYPE) {
            CvmType *tp = (CvmType *)h;
            if (tp->metaclass != NULL && tp->metaclass != vm->type_type) {
                CvmValue k_gi = cvm_string_new(vm, "__getitem__", 11);
                CvmValue fn = cvm_type_lookup_mro(tp->metaclass, k_gi);
                cvm_decref(vm, k_gi);
                if (fn != CVM_UNBOUND) {
                    CvmValue args[2] = { cont, key };
                    CvmValue r = cvm_call_value(vm, fn, args, 2, NULL);
                    cvm_decref(vm, cont);
                    cvm_decref(vm, key);
                    return r;
                }
            }
            CvmValue k_cg = cvm_string_new(vm, "__class_getitem__", 17);
            CvmValue fn = cvm_type_lookup_mro(tp, k_cg);
            if (fn != CVM_UNBOUND) {
                cvm_decref(vm, k_cg);
                if (cvm_is_obj(fn) && cvm_as_obj(fn)->kind == CVM_OBJ_CLASSMETHOD) {
                    fn = ((CvmClassMethod *)cvm_as_obj(fn))->callable;
                }
                CvmValue args[2] = { cont, key };
                CvmValue r = cvm_call_value(vm, fn, args, 2, NULL);
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                return r;
            }
            /* Check Go-proxy bases (e.g., _typing.Generic.__class_getitem__) */
            if (tp->mro != NULL) {
                for (uint32_t i = 0; i < tp->mro->len; i++) {
                    CvmType *c = (CvmType *)cvm_as_obj(tp->mro->items[i]);
                    if (c->bases != NULL) {
                        for (uint32_t j = 0; j < c->bases->len; j++) {
                            CvmValue bv = c->bases->items[j];
                            if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY) {
                                CvmValue pfn = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(bv), k_cg);
                                if (pfn != CVM_UNBOUND) {
                                    cvm_decref(vm, k_cg);
                                    CvmValue args[1] = { key };
                                    CvmValue r = cvm_call_value(vm, pfn, args, 1, NULL);
                                    cvm_decref(vm, pfn);
                                    cvm_decref(vm, cont);
                                    cvm_decref(vm, key);
                                    return r;
                                }
                                cvm_clear_exception(vm);
                            }
                        }
                    }
                }
            }
            cvm_decref(vm, k_cg);
        } else if (h->kind == CVM_OBJ_GO_PROXY) {
            CvmGoProxy *gp = (CvmGoProxy *)h;
            if ((gp->proxy_flags & CVM_PROXY_FLAG_TYPING_GENERIC) != 0) {
                CvmValue r = cvm_typing_generic_getitem(vm, cont, key);
                if (r != CVM_UNBOUND || vm->exc_pending) {
                    cvm_decref(vm, cont);
                    cvm_decref(vm, key);
                    return r;
                }
            }
            CvmValue r = cvm_proxy_getitem(vm, gp, key);
            cvm_decref(vm, cont);
            cvm_decref(vm, key);
            return r;
        } else if (h->kind == CVM_OBJ_RANGE) {
            int64_t idx = 0;
            if (cvm_val_as_index_i64(vm, key, &idx)) {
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
    if (cvm_is_obj(cont)) {
        CvmType *ct0 = cvm_val_type(vm, cont);
        if (ct0 != NULL) {
            CvmValue k_gi = cvm_string_new(vm, "__getitem__", 11);
            CvmValue gi_fn = cvm_type_lookup_mro(ct0, k_gi);
            cvm_decref(vm, k_gi);
            if (gi_fn != CVM_UNBOUND) {
                CvmValue gargs[2] = { cont, key };
                CvmValue r = cvm_call_value(vm, gi_fn, gargs, 2, NULL);
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                return r;
            }
        }
    }
    {
        CvmType *ct = cvm_val_type(vm, cont);
        char ctmp[8]; const char *cp = "object"; uint32_t cl = 6;
        if (ct != NULL) cvm_str_view(ct->name, ctmp, &cp, &cl);
        char buf[128];
        snprintf(buf, sizeof(buf), "'%.*s' object is not subscriptable", (int)(cl < 60 ? cl : 60), cp);
        cvm_decref(vm, cont);
        cvm_decref(vm, key);
        cvm_set_exception(vm, "TypeError", buf);
    }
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
            if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
                CvmList *lst = (CvmList *)h;
                const CvmSlice *sl = (const CvmSlice *)cvm_as_obj(key);
                int64_t len = (int64_t)lst->len;
                int64_t step = 1;
                if (sl->step != CVM_NONE && !cvm_val_as_i64(sl->step, &step)) {
                    cvm_decref(vm, val); cvm_decref(vm, cont); cvm_decref(vm, key);
                    cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
                    return false;
                }
                if (step == 0) {
                    cvm_decref(vm, val); cvm_decref(vm, cont); cvm_decref(vm, key);
                    cvm_set_exception(vm, "ValueError", "slice step cannot be zero");
                    return false;
                }
                int64_t start = (step > 0) ? 0 : (len - 1);
                int64_t stop = (step > 0) ? len : -1;
                if (sl->start != CVM_NONE) {
                    cvm_val_as_i64(sl->start, &start);
                    if (start < 0) start += len;
                    if (start < 0) start = (step > 0) ? 0 : -1;
                    if (start >= len) start = (step > 0) ? len : (len - 1);
                }
                if (sl->stop != CVM_NONE) {
                    cvm_val_as_i64(sl->stop, &stop);
                    if (stop < 0) stop += len;
                    if (stop < 0) stop = (step > 0) ? 0 : -1;
                    if (stop >= len) stop = (step > 0) ? len : (len - 1);
                }
                int64_t slicelen = 0;
                if (step > 0 && start < stop) slicelen = (stop - start - 1) / step + 1;
                else if (step < 0 && start > stop) slicelen = (start - stop - 1) / (-step) + 1;
                CvmValue it = cvm_get_iter(vm, val);
                if (it == CVM_UNBOUND) {
                    cvm_decref(vm, val);
                    cvm_decref(vm, cont);
                    cvm_decref(vm, key);
                    return false;
                }
                CvmList *repl = cvm_list_new(vm, 8);
                for (;;) {
                    bool ex = false;
                    CvmValue item = cvm_iter_next(vm, it, &ex);
                    if (ex) break;
                    if (item == CVM_UNBOUND) {
                        cvm_decref(vm, it);
                        cvm_decref(vm, cvm_from_obj(repl));
                        cvm_decref(vm, val);
                        cvm_decref(vm, cont);
                        cvm_decref(vm, key);
                        return false;
                    }
                    cvm_list_append(vm, repl, item);
                    cvm_decref(vm, item);
                }
                cvm_decref(vm, it);
                if (step == 1) {
                    int64_t tail_len = (int64_t)lst->len - (start + slicelen);
                    uint32_t new_len = (uint32_t)((int64_t)lst->len - slicelen + (int64_t)repl->len);
                    for (int64_t i = 0; i < slicelen; i++) {
                        cvm_decref(vm, lst->items[start + i]);
                    }
                    if (new_len > lst->cap) {
                        uint32_t ncap = (new_len > lst->cap * 2U) ? new_len : (lst->cap * 2U);
                        if (ncap < 8U) ncap = 8U;
                        cvm_list_grow(vm, lst, ncap);
                    }
                    if (tail_len > 0) {
                        memmove(lst->items + start + repl->len, lst->items + start + slicelen,
                                (size_t)tail_len * sizeof(CvmValue));
                    }
                    for (uint32_t i = 0; i < repl->len; i++) {
                        cvm_incref(repl->items[i]);
                        lst->items[start + (int64_t)i] = repl->items[i];
                    }
                    lst->len = new_len;
                } else {
                    if ((int64_t)repl->len != slicelen) {
                        cvm_decref(vm, cvm_from_obj(repl));
                        cvm_decref(vm, val);
                        cvm_decref(vm, cont);
                        cvm_decref(vm, key);
                        cvm_set_exception(vm, "ValueError", "attempt to assign sequence of wrong size to extended slice");
                        return false;
                    }
                    for (int64_t i = 0; i < slicelen; i++) {
                        int64_t pos = start + i * step;
                        CvmValue old = lst->items[pos];
                        cvm_incref(repl->items[i]);
                        lst->items[pos] = repl->items[i];
                        cvm_decref(vm, old);
                    }
                }
                cvm_decref(vm, cvm_from_obj(repl));
                cvm_decref(vm, val);
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                return true;
            }
        } else if (h->kind == CVM_OBJ_MEMORYVIEW) {
            CvmMemoryView *mv = (CvmMemoryView *)h;
            if (mv->released) {
                cvm_decref(vm, val); cvm_decref(vm, cont); cvm_decref(vm, key);
                cvm_set_exception(vm, "ValueError", "operation forbidden on released memoryview object");
                return false;
            }
            if (mv->readonly) {
                cvm_decref(vm, val); cvm_decref(vm, cont); cvm_decref(vm, key);
                cvm_set_exception(vm, "TypeError", "cannot modify read-only memory");
                return false;
            }
            int64_t idx = 0;
            if (cvm_val_as_i64(key, &idx)) {
                if (idx < 0) idx += mv->len;
                int64_t byte_val = 0;
                bool val_ok = cvm_val_as_i64(val, &byte_val);
                cvm_decref(vm, key);
                if (!val_ok) {
                    cvm_decref(vm, val); cvm_decref(vm, cont);
                    cvm_set_exception(vm, "TypeError", "memoryview: invalid type for format 'B'");
                    return false;
                }
                if (idx < 0 || idx >= mv->len) {
                    cvm_decref(vm, val); cvm_decref(vm, cont);
                    cvm_set_exception(vm, "IndexError", "memoryview assignment index out of range");
                    return false;
                }
                if (byte_val < 0 || byte_val > 255) {
                    cvm_decref(vm, val); cvm_decref(vm, cont);
                    cvm_set_exception(vm, "ValueError", "memoryview: invalid value for format 'B'");
                    return false;
                }
                mv->ptr[idx * mv->stride] = (uint8_t)byte_val;
                cvm_decref(vm, val); cvm_decref(vm, cont);
                return true;
            }
            if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
                CvmSlice *sl = (CvmSlice *)cvm_as_obj(key);
                const uint8_t *src = NULL;
                uint32_t src_len = 0;
                int64_t start = 0, stop = 0, step = 0, slicelen = 0;
                bool ok = cvm_bytes_view(val, &src, &src_len);
                if (ok && cvm_normalize_slice(vm, sl->start, sl->stop, sl->step, mv->len, &start, &stop, &step, &slicelen) &&
                    src_len == (uint32_t)slicelen) {
                    for (int64_t i = 0; i < slicelen; i++) {
                        mv->ptr[(start + i * step) * mv->stride] = src[i];
                    }
                    cvm_decref(vm, val); cvm_decref(vm, cont); cvm_decref(vm, key);
                    return true;
                }
                cvm_decref(vm, val); cvm_decref(vm, cont); cvm_decref(vm, key);
                if (vm->exc_pending) return false;
                cvm_set_exception(vm, "ValueError", "memoryview assignment: lvalue and rvalue have different structures");
                return false;
            }
            cvm_decref(vm, val); cvm_decref(vm, cont); cvm_decref(vm, key);
            cvm_set_exception(vm, "TypeError", "memoryview indices must be integers or slices");
            return false;
        } else if (h->kind == CVM_OBJ_INSTANCE || h->kind == CVM_OBJ_BYTEARRAY) {
            CvmInstance *inst = (h->kind == CVM_OBJ_INSTANCE) ? (CvmInstance *)h : NULL;
            CvmType *tp = (inst != NULL) ? inst->type : vm->type_bytearray;
            CvmValue k_si = cvm_string_new(vm, "__setitem__", 11);
            CvmValue fn = cvm_type_lookup_mro(tp, k_si);
            cvm_decref(vm, k_si);
            if (fn != CVM_UNBOUND) {
                CvmValue args[3] = { cont, key, val };
                CvmValue r = cvm_call_value(vm, fn, args, 3, NULL);
                cvm_decref(vm, val);
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                if (r == CVM_UNBOUND && vm->exc_pending) return false;
                cvm_decref(vm, r);
                return true;
            }
            if (inst != NULL && inst->base_val != CVM_UNBOUND) {
                CvmValue bv = inst->base_val;
                cvm_incref(bv);
                cvm_decref(vm, cont);
                return cvm_store_subscr_slow(vm, val, bv, key);
            }
        } else if (h->kind == CVM_OBJ_GO_PROXY) {
            bool ok = cvm_proxy_setitem(vm, (CvmGoProxy *)h, key, val);
            cvm_decref(vm, val);
            cvm_decref(vm, cont);
            cvm_decref(vm, key);
            return ok;
        } else if (h->kind == CVM_OBJ_DICT) {
            cvm_dict_set(vm, (CvmDict *)h, key, val);
            cvm_decref(vm, val);
            cvm_decref(vm, cont);
            cvm_decref(vm, key);
            if (vm->exc_pending) return false;
            return true;
        }
    }
    cvm_decref(vm, val);
    cvm_decref(vm, cont);
    cvm_decref(vm, key);
    cvm_set_exception(vm, "TypeError", "object does not support item assignment");
    return false;
}

CVM_COLD_HELPER static CvmValue cvm_load_global_spec_lazy(CvmVM *vm, CvmDict *g, CvmValue name) {
    CvmValue kname = cvm_string_new_ascii(vm, "__name__", 8);
    CvmValue modname = CVM_UNBOUND;
    if (cvm_dict_get(g, kname, &modname)) {
        CvmValue modv = CVM_UNBOUND;
        if (cvm_dict_get(vm->modules, modname, &modv) &&
            cvm_is_obj(modv) && cvm_as_obj(modv)->kind == CVM_OBJ_MODULE) {
            CvmModule *m = (CvmModule *)cvm_as_obj(modv);
            if (m->dict == g && cvm_module_make_spec(vm, m)) {
                CvmValue sv = CVM_UNBOUND;
                if (cvm_dict_get(g, name, &sv)) {
                    cvm_decref(vm, kname);
                    cvm_incref(sv);
                    return sv;
                }
            }
        }
    }
    cvm_decref(vm, kname);
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_load_global_slow(CvmVM *vm, CvmValue name) {
    CvmValue val = CVM_UNBOUND;
    CvmDict *g = (vm->fp > 0) ? vm->frames[vm->fp - 1].globals : vm->globals;
    if (cvm_dict_get(g, name, &val)) {
        if (CVM_UNLIKELY(cvm_val_is_lazy_import(val))) {
            return cvm_resolve_lazy_import(vm, val, g, name);
        }
        cvm_incref(val);
        return val;
    }
    if (val_eq_cstr(name, "__spec__")) {
        CvmValue sv = cvm_load_global_spec_lazy(vm, g, name);
        if (sv != CVM_UNBOUND) return sv;
    }
    if (vm->fp > 0) {
        CvmValue gobj = vm->frames[vm->fp - 1].globals_obj;
        if (gobj != CVM_UNBOUND && cvm_is_obj(gobj) && cvm_as_obj(gobj)->kind == CVM_OBJ_INSTANCE) {
            CvmValue km = cvm_string_new(vm, "__missing__", 11);
            CvmValue mfn = cvm_type_lookup_mro(((CvmInstance *)cvm_as_obj(gobj))->type, km);
            cvm_decref(vm, km);
            if (mfn != CVM_UNBOUND) {
                CvmValue margs[2] = { gobj, name };
                CvmValue r = cvm_call_value(vm, mfn, margs, 2, NULL);
                if (r != CVM_UNBOUND) return r;
                if (vm->exc_pending && vm->exc_val != CVM_UNBOUND &&
                    cvm_exc_matches(vm, vm->exc_val, cvm_from_obj(vm->type_key_error))) {
                    cvm_clear_exception(vm);
                } else if (vm->exc_pending) {
                    return CVM_UNBOUND;
                }
            }
        }
    }
    if (cvm_dict_get(vm->builtins, name, &val)) {
        cvm_incref(val);
        return val;
    }
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (cvm_str_view(name, tmp, &p, &l)) {
        char buf[192];
        snprintf(buf, sizeof(buf), "name '%.*s' is not defined", (int)(l < 120 ? l : 120), p);
        cvm_set_exception(vm, "NameError", buf);
    } else {
        cvm_set_exception(vm, "NameError", "name is not defined");
    }
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static void cvm_store_global_slow(CvmVM *vm, CvmValue name, CvmValue val) {
    CvmDict *g = (vm->fp > 0) ? vm->frames[vm->fp - 1].globals : vm->globals;
    cvm_dict_set(vm, g, name, val);
    cvm_decref(vm, val);
}

CVM_COLD_HELPER static CvmValue cvm_resolve_lazy_ctx(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                     CvmValue lazy, CvmDict *owner, CvmValue key) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue r = cvm_resolve_lazy_import(vm, lazy, owner, key);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return r;
}

CVM_COLD_HELPER static CvmValue cvm_load_name_slow(CvmVM *vm, CvmValue *sp, CvmValue *locals, CvmValue name) {
    CvmValue val = CVM_UNBOUND;
    if (vm->fp > 0) {
        CvmCallFrame *f = &vm->frames[vm->fp - 1];
        if (f->locals_mapping != CVM_UNBOUND && cvm_is_obj(f->locals_mapping) &&
            cvm_as_obj(f->locals_mapping)->kind == CVM_OBJ_INSTANCE) {
            CvmValue *prev_sp = vm->sp_cursor;
            CvmValue *prev_loc = vm->active_locals;
            vm->sp_cursor = sp;
            vm->active_locals = locals;
            cvm_incref(f->locals_mapping);
            cvm_incref(name);
            CvmValue sub = cvm_subscr_slow(vm, f->locals_mapping, name);
            vm->sp_cursor = prev_sp;
            vm->active_locals = prev_loc;
            if (sub != CVM_UNBOUND) {
                if (CVM_UNLIKELY(cvm_val_is_lazy_import(sub))) {
                    CvmValue rr = cvm_resolve_lazy_ctx(vm, sp, locals, sub, NULL, CVM_UNBOUND);
                    cvm_decref(vm, sub);
                    return rr;
                }
                return sub;
            }
            if (vm->exc_pending) {
                if (vm->exc_val != CVM_UNBOUND &&
                    cvm_exc_matches(vm, vm->exc_val, cvm_from_obj(vm->type_key_error))) {
                    cvm_clear_exception(vm);
                } else {
                    return CVM_UNBOUND;
                }
            }
        } else if (f->locals_dict != NULL && cvm_dict_get(f->locals_dict, name, &val)) {
            if (CVM_UNLIKELY(cvm_val_is_lazy_import(val))) {
                return cvm_resolve_lazy_ctx(vm, sp, locals, val, f->locals_dict, name);
            }
            cvm_incref(val);
            return val;
        }
        if (cvm_dict_get(f->globals, name, &val)) {
            if (CVM_UNLIKELY(cvm_val_is_lazy_import(val))) {
                return cvm_resolve_lazy_ctx(vm, sp, locals, val, f->globals, name);
            }
            cvm_incref(val);
            return val;
        }
    } else if (cvm_dict_get(vm->globals, name, &val)) {
        if (CVM_UNLIKELY(cvm_val_is_lazy_import(val))) {
            return cvm_resolve_lazy_ctx(vm, sp, locals, val, vm->globals, name);
        }
        cvm_incref(val);
        return val;
    }
    if (cvm_dict_get(vm->builtins, name, &val)) {
        cvm_incref(val);
        return val;
    }
    if (val_eq_cstr(name, "__spec__")) {
        CvmDict *g = (vm->fp > 0) ? vm->frames[vm->fp - 1].globals : vm->globals;
        CvmValue sv = cvm_load_global_spec_lazy(vm, g, name);
        if (sv != CVM_UNBOUND) return sv;
    }
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (cvm_str_view(name, tmp, &p, &l)) {
        char buf[192];
        snprintf(buf, sizeof(buf), "name '%.*s' is not defined", (int)(l < 120 ? l : 120), p);
        cvm_set_exception(vm, "NameError", buf);
    } else {
        cvm_set_exception(vm, "NameError", "name is not defined");
    }
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static bool cvm_store_name_slow(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                CvmValue name, CvmValue val) {
    if (vm->fp > 0) {
        CvmCallFrame *f = &vm->frames[vm->fp - 1];
        if (f->locals_mapping != CVM_UNBOUND && cvm_is_obj(f->locals_mapping) &&
            cvm_as_obj(f->locals_mapping)->kind == CVM_OBJ_INSTANCE) {
            CvmValue *prev_sp = vm->sp_cursor;
            CvmValue *prev_loc = vm->active_locals;
            vm->sp_cursor = sp;
            vm->active_locals = locals;
            cvm_incref(f->locals_mapping);
            cvm_incref(name);
            bool ok = cvm_store_subscr_slow(vm, val, f->locals_mapping, name);
            vm->sp_cursor = prev_sp;
            vm->active_locals = prev_loc;
            return ok;
        }
        CvmDict *dst = (f->locals_dict != NULL) ? f->locals_dict : f->globals;
        cvm_dict_set(vm, dst, name, val);
        cvm_decref(vm, val);
        return true;
    }
    cvm_dict_set_str(vm, vm->globals, name, val);
    cvm_decref(vm, val);
    return true;
}

__attribute__((noinline, cold)) static CvmValue cvm_build_tuple_helper(CvmVM *vm, CvmValue *base, uint16_t n) {
    CvmTuple *t = cvm_tuple_new_items(vm, base, n); /* steals stack ownership */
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
    CvmDict *d = cvm_dict_new(vm, pairs);
    for (uint16_t i = 0; i < pairs; i++) {
        CvmValue k = base[i * 2U];
        CvmValue v = base[i * 2U + 1U];
        if (CVM_LIKELY(cvm_is_sstr(k) || (cvm_is_obj(k) && cvm_as_obj(k)->kind == CVM_OBJ_STRING))) {
            cvm_dict_set_str(vm, d, k, v);
        } else {
            cvm_dict_set(vm, d, k, v);
        }
        if (vm->exc_pending) {
            for (uint16_t j = i; j < pairs; j++) {
                cvm_decref(vm, base[j * 2U]);
                cvm_decref(vm, base[j * 2U + 1U]);
            }
            cvm_decref(vm, cvm_from_obj(d));
            return CVM_UNBOUND;
        }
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
        if (kt->len == n && vm->fp > 0) {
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
        d = cvm_dict_new(vm, n);
        for (uint32_t i = 0; i < n && i < kt->len; i++) {
            CvmValue k = kt->items[i];
            if (CVM_LIKELY(cvm_is_sstr(k) || (cvm_is_obj(k) && cvm_as_obj(k)->kind == CVM_OBJ_STRING))) {
                cvm_dict_set_str(vm, d, k, vals[i]);
            } else {
                cvm_dict_set(vm, d, k, vals[i]);
            }
            cvm_decref(vm, vals[i]);
        }
    } else {
        d = cvm_dict_new(vm, n);
    }
    cvm_decref(vm, keys_tup);
    return cvm_from_obj(d);
}

/* --- Full Python Argument Binding (CVM_COLD_HELPER) --- */

static bool is_bare_star_param(CvmValue v) {
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    return cvm_str_view(v, tmp, &p, &len) && len == 1 && p[0] == '*';
}

static void cvm_kwonly_missing_error(CvmVM *vm, const CvmCodeObject *co, CvmValue param,
                                     uint32_t missing_count) {
    char pbuf[8]; const char *pp = "?"; uint32_t pl = 1;
    if (param != CVM_UNBOUND) cvm_str_view(param, pbuf, &pp, &pl);
    char nbuf[8]; const char *np = "?"; uint32_t nl = 1;
    if (co != NULL && co->name != CVM_UNBOUND && co->name != CVM_NONE) {
        cvm_str_view(co->name, nbuf, &np, &nl);
    }
    char buf[256];
    snprintf(buf, sizeof(buf), "%.*s() missing %u required keyword-only argument%s: '%.*s'",
             (int)(nl < 80 ? nl : 80), np, (unsigned)missing_count,
             missing_count == 1 ? "" : "s", (int)(pl < 80 ? pl : 80), pp);
    cvm_set_exception(vm, "TypeError", buf);
}

static void cvm_unexpected_kw_error(CvmVM *vm, const CvmCodeObject *co, CvmValue key) {
    char kbuf[8]; const char *kp = "?"; uint32_t kl = 1;
    if (key != CVM_UNBOUND) cvm_str_view(key, kbuf, &kp, &kl);
    char nbuf[8]; const char *np = "?"; uint32_t nl = 1;
    if (co != NULL && co->name != CVM_UNBOUND && co->name != CVM_NONE) {
        cvm_str_view(co->name, nbuf, &np, &nl);
    }
    char buf[256];
    snprintf(buf, sizeof(buf), "%.*s() got an unexpected keyword argument '%.*s'",
             (int)(nl < 80 ? nl : 80), np, (int)(kl < 80 ? kl : 80), kp);
    cvm_set_exception(vm, "TypeError", buf);
}

static __attribute__((noinline)) bool cvm_ident_match_unicode(CvmVM *vm, CvmValue a, CvmValue b) {
    char at[8], bt[8];
    const char *ap = NULL, *bp = NULL;
    uint32_t al = 0, bl = 0;
    if (!cvm_str_view(a, at, &ap, &al) || !cvm_str_view(b, bt, &bp, &bl)) return false;
    if (al == 0 || bl == 0) return false;
    bool ascii_a = true, ascii_b = true;
    for (uint32_t i = 0; i < al; i++) if ((unsigned char)ap[i] >= 0x80) { ascii_a = false; break; }
    for (uint32_t i = 0; i < bl; i++) if ((unsigned char)bp[i] >= 0x80) { ascii_b = false; break; }
    if (ascii_a && ascii_b) return false;
    if (vm->go_norm_ident == NULL) return false;
    char an[256], bn[256];
    int la = vm->go_norm_ident(vm->vm_id, ap, al, an, (uint32_t)sizeof(an));
    int lb = vm->go_norm_ident(vm->vm_id, bp, bl, bn, (uint32_t)sizeof(bn));
    return la >= 0 && lb >= 0 && la == lb && memcmp(an, bn, (size_t)la) == 0;
}

CVM_COLD_HELPER bool cvm_bind_args(CvmVM *vm, CvmFunc *fn, const CvmValue *pos_args, uint32_t npos,
                                   CvmDict *kwargs, CvmValue *out_locals) {
    const CvmCodeObject *co = fn->code;
    uint16_t nloc = co->num_locals;
    uint16_t nparams = co->num_params;
    uint16_t pos_total = co->pos_param_count;
    int16_t varargs_idx = co->varargs_idx;
    int16_t varkw_idx = co->varkw_idx;

    /* Lightweight no-kwargs path: handles both plain/defaults-only and
     * kwonly-with-defaults (when no kwargs are passed) without bound-mask overhead. */
    uint32_t ndef = (fn->defaults != NULL) ? fn->defaults->len : 0;
    uint16_t required = (pos_total >= ndef) ? (uint16_t)(pos_total - ndef) : 0;
    if ((kwargs == NULL || kwargs->count == 0) &&
        varargs_idx < 0 && varkw_idx < 0 &&
        npos >= required && npos <= pos_total &&
        (co->kwonly_argcount == 0 || fn->kwdefaults != NULL)) {
        for (uint16_t i = 0; i < nloc; i++) {
            out_locals[i] = CVM_UNBOUND;
        }
        for (uint32_t i = 0; i < npos; i++) {
            cvm_incref(pos_args[i]);
            out_locals[i] = pos_args[i];
        }
        for (uint16_t i = (uint16_t)npos; i < pos_total; i++) {
            CvmValue d = fn->defaults->items[i - required];
            cvm_incref(d);
            out_locals[i] = d;
        }
        if (co->kwonly_argcount > 0) {
            uint32_t missing_count = 0;
            CvmValue missing_param = CVM_UNBOUND;
            for (uint32_t p = pos_total; p < co->param_names_len; p++) {
                if (is_bare_star_param(co->param_names[p])) continue;
                CvmValue dv = CVM_UNBOUND;
                if (cvm_dict_get_str(fn->kwdefaults, co->param_names[p], &dv)) {
                    cvm_incref(dv);
                    out_locals[p] = dv;
                } else {
                    missing_count++;
                    if (missing_param == CVM_UNBOUND) missing_param = co->param_names[p];
                }
            }
            if (missing_count > 0) {
                for (uint16_t i = 0; i < nloc; i++) {
                    if (out_locals[i] != CVM_UNBOUND) {
                        cvm_decref(vm, out_locals[i]);
                        out_locals[i] = CVM_UNBOUND;
                    }
                }
                cvm_kwonly_missing_error(vm, co, missing_param, missing_count);
                return false;
            }
        }
        if (co->direct_capture_count > 0 && fn->direct_captures != NULL) {
            uint16_t ndc = co->direct_capture_count;
            if (ndc > fn->direct_captures->len) ndc = fn->direct_captures->len;
            for (uint16_t i = 0; i < ndc; i++) {
                uint16_t slot = (uint16_t)(co->direct_capture_base + i);
                if (slot < nloc) {
                    CvmValue v = fn->direct_captures->items[i];
                    cvm_incref(v);
                    out_locals[slot] = v;
                }
            }
        }
        return true;
    }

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
            CvmTuple *va = cvm_tuple_new(vm, extra);
            for (uint32_t i = 0; i < extra; i++) {
                cvm_incref(pos_args[pos_total + i]);
                va->items[i] = pos_args[pos_total + i];
            }
            cvm_tuple_finalize_gc(vm, va);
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
            if (matched_idx < 0) {
                for (uint32_t p = 0; p < co->param_names_len; p++) {
                    if ((int32_t)p == varargs_idx || (int32_t)p == varkw_idx) continue;
                    if (cvm_ident_match_unicode(vm, co->param_names[p], kk)) {
                        matched_idx = (int32_t)p;
                        break;
                    }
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
                cvm_unexpected_kw_error(vm, co, kk);
                goto fail;
            }
        }
    }

    /* 4. Fill positional defaults */
    if (fn->defaults != NULL && fn->defaults->len > 0) {
        uint32_t ndef = fn->defaults->len;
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
    {
        uint32_t missing_count = 0;
        CvmValue missing_param = CVM_UNBOUND;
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
                    missing_count++;
                    if (missing_param == CVM_UNBOUND) missing_param = co->param_names[p];
                }
            }
        }
        if (missing_count > 0) {
            cvm_kwonly_missing_error(vm, co, missing_param, missing_count);
            goto fail;
        }
    }

    /* 7. Populate direct captures if any */
    if (co->direct_capture_count > 0 && fn->direct_captures != NULL) {
        uint16_t ndc = co->direct_capture_count;
        if (ndc > fn->direct_captures->len) ndc = fn->direct_captures->len;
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

/* Cold dispatch entries stash their return ip here before entering sync
 * calls so the created frame carries a valid return address (used for
 * caller pc/lineno via sys._getframe and traceback unwinding). */
static inline const uint32_t *cvm_take_sync_ip(CvmVM *vm, uint32_t fp) {
    if (vm->sync_return_ip != NULL && vm->sync_return_fp == fp) {
        const uint32_t *ip = vm->sync_return_ip;
        vm->sync_return_ip = NULL;
        return ip;
    }
    return NULL;
}

static CvmValue cvm_call_func_ex(CvmVM *vm, CvmFunc *fn, const CvmValue *args, uint32_t argc,
                                 CvmDict *kwargs, CvmDict *locals_dict) {
    const CvmCodeObject *target = fn->code;
    if (target == NULL || target->code_len == 0) {
        return CVM_NONE;
    }
    const uint32_t *pending_ip = cvm_take_sync_ip(vm, vm->fp);

    /* Generator / Coroutine / Async-Generator function: bind args and return detached frame. */
    if ((target->co_flags & (CVM_CO_GENERATOR | CVM_CO_COROUTINE | CVM_CO_ASYNC_GENERATOR)) != 0) {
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
        CvmValue *cells = cvm_frame_init_cells(vm, target, fn->closure, tmp_locals, NULL, &num_cells);
        CvmGenerator *gen = NULL;
        if ((target->co_flags & CVM_CO_COROUTINE) != 0) {
            gen = cvm_coro_new(vm, fn, tmp_locals, cells, num_cells, false);
        } else if ((target->co_flags & CVM_CO_ASYNC_GENERATOR) != 0) {
            gen = cvm_coro_new(vm, fn, tmp_locals, cells, num_cells, true);
        } else {
            gen = cvm_gen_new(vm, fn, tmp_locals, cells, num_cells);
        }
        if (nloc > 32) free(tmp_locals);
        return cvm_from_obj(gen);
    }

    uint32_t fp = vm->fp;
    CvmValue *base = (vm->sp_cursor != NULL) ? vm->sp_cursor : vm->stack;
    uint32_t ncells = (uint32_t)target->cellvars_len + target->freevars_len;
    CvmValue *cells_base = base + target->num_locals;
    CvmValue *new_sp = cells_base + ncells;
    if (fp >= vm->max_frames || new_sp + target->max_stack > vm->stack_limit) {
        char buf[240];
        char tmp[8]; const char *p = "?"; uint32_t l = 1;
        cvm_str_view(target->qualname, tmp, &p, &l);
        char ftmp[8]; const char *fp_s = "?"; uint32_t fl = 1;
        cvm_str_view(target->filename, ftmp, &fp_s, &fl);
        snprintf(buf, sizeof(buf), "maximum recursion depth exceeded in %.*s (%.*s) fp=%u",
                 (int)(l < 60 ? l : 60), p, (int)(fl < 80 ? fl : 80), fp_s, fp);
        cvm_set_exception(vm, "RecursionError", buf);
        return CVM_UNBOUND;
    }

    uint32_t fn_ndef = (fn->defaults != NULL) ? fn->defaults->len : 0U;
    if (target->fast_call_ok && fn->kwdefaults == NULL &&
        (kwargs == NULL || kwargs->count == 0) &&
        argc <= target->num_params && argc + fn_ndef >= target->num_params) {
        for (uint32_t i = 0; i < argc; i++) {
            cvm_incref(args[i]);
            base[i] = args[i];
        }
        if (argc < target->num_params) {
            uint32_t req = target->num_params - fn_ndef;
            for (uint32_t i = argc; i < target->num_params; i++) {
                CvmValue dv = fn->defaults->items[i - req];
                cvm_incref(dv);
                base[i] = dv;
            }
        }
        cvm_fill_unbound_range(base + target->num_params, base + target->num_locals);
    } else if (!cvm_bind_args(vm, fn, args, argc, kwargs, base)) {
        return CVM_UNBOUND;
    }

    uint16_t num_cells = 0;
    CvmValue *cells = NULL;
    uint8_t cells_owned = 0U;
    if (CVM_UNLIKELY(ncells > 0)) {
        if (target->cellvars_len == 0 && fn->closure != NULL &&
            fn->closure->len >= target->freevars_len) {
            /* Freevar-only frame: borrow fn->closure->items directly (fn stays alive). */
            cells = fn->closure->items;
            num_cells = (uint16_t)target->freevars_len;
            cells_owned = 3U;
            new_sp = cells_base;
        } else {
            cells = cvm_frame_init_cells(vm, target, fn->closure, base, cells_base, &num_cells);
            cells_owned = (cells != NULL) ? 2U : 0U;
        }
    }

    CvmCallFrame *f = &vm->frames[fp];
    f->ip = pending_ip;
    f->code = target;
    f->locals = vm->active_locals;
    f->consts = NULL;
    f->globals = (fn->globals != NULL) ? fn->globals : vm->globals;
    f->locals_dict = locals_dict;
    f->locals_mapping = CVM_UNBOUND;
    f->globals_obj = fn->globals_obj;
    f->ret_slot = NULL;
    f->cells = cells;
    f->active_gen = NULL;
    if (locals_dict != NULL && cells != NULL) {
        for (uint32_t i = 0; i < target->cellvars_len; i++) {
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(target->cellvars[i], tmp, &p, &l) && l == 9 && memcmp(p, "__class__", 9) == 0) {
                CvmValue kcc = cvm_string_new(vm, "__classcell__", 13);
                cvm_dict_set(vm, locals_dict, kcc, cells[i]);
                cvm_decref(vm, kcc);
                break;
            }
        }
    }
    f->callee_num_locals = target->num_locals;
    f->num_cells = num_cells;
    f->stop_on_return = 1;
    f->cells_owned = cells_owned;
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

CvmValue cvm_call_func_sync_ns(CvmVM *vm, CvmFunc *fn, CvmDict *locals_dict, CvmValue locals_mapping) {
    const CvmCodeObject *target = fn->code;
    uint32_t fp = vm->fp;
    CvmValue *base = (vm->sp_cursor != NULL) ? vm->sp_cursor : vm->stack;
    uint32_t ncells = (uint32_t)target->cellvars_len + target->freevars_len;
    CvmValue *cells_base = base + target->num_locals;
    CvmValue *new_sp = cells_base + ncells;
    if (fp >= vm->max_frames || new_sp + target->max_stack > vm->stack_limit) {
        cvm_set_exception(vm, "RecursionError", "maximum recursion depth exceeded");
        return CVM_UNBOUND;
    }
    for (uint16_t i = 0; i < target->num_locals; i++) {
        base[i] = CVM_UNBOUND;
    }
    uint16_t num_cells = 0;
    CvmValue *cells = cvm_frame_init_cells(vm, target, fn->closure, base,
                                           ncells > 0 ? cells_base : NULL, &num_cells);

    CvmCallFrame *f = &vm->frames[fp];
    f->ip = cvm_take_sync_ip(vm, fp);
    f->code = target;
    f->locals = vm->active_locals;
    f->consts = NULL;
    f->globals = (fn->globals != NULL) ? fn->globals : vm->globals;
    f->locals_dict = locals_dict;
    f->locals_mapping = locals_mapping;
    f->globals_obj = fn->globals_obj;
    f->ret_slot = NULL;
    f->cells = cells;
    f->active_gen = NULL;
    if (locals_dict != NULL && cells != NULL) {
        for (uint32_t i = 0; i < target->cellvars_len; i++) {
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(target->cellvars[i], tmp, &p, &l) && l == 9 && memcmp(p, "__class__", 9) == 0) {
                CvmValue kcc = cvm_string_new(vm, "__classcell__", 13);
                cvm_dict_set(vm, locals_dict, kcc, cells[i]);
                cvm_decref(vm, kcc);
                break;
            }
        }
    }
    f->callee_num_locals = target->num_locals;
    f->num_cells = num_cells;
    f->stop_on_return = 1;
    f->cells_owned = (cells != NULL) ? 2U : 0U;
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
        CvmValue rv;
        if (cvm_gen_take_return(gen, &rv)) {
            cvm_raise_stop_iteration(vm, rv);
            cvm_decref(vm, rv);
        } else {
            cvm_raise_stop_iteration(vm, CVM_NONE);
        }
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
                    bool sub_ex2 = false;
                    sub_res = cvm_gen_throw(vm, sub_gen, throw_exc, &sub_ex2);
                    if (sub_ex2) {
                        if (!cvm_gen_take_return(sub_gen, &yield_from_result)) {
                            yield_from_result = CVM_NONE;
                        }
                        sub_exhausted = true;
                    } else if (sub_res == CVM_UNBOUND && vm->exc_pending &&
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
                bool sub_ex2 = false;
                sub_res = cvm_gen_send(vm, sub_gen, send_val, &sub_ex2);
                if (sub_ex2) {
                    if (!cvm_gen_take_return(sub_gen, &yield_from_result)) {
                        yield_from_result = CVM_NONE;
                    }
                    sub_exhausted = true;
                } else if (sub_res == CVM_UNBOUND && vm->exc_pending &&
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
    uint8_t was_await = gen->suspend_await;
    gen->suspend_await = 0;

    gen->state = CVM_GEN_RUNNING;

    CvmCallFrame *f = &vm->frames[fp];
    f->ip = cvm_take_sync_ip(vm, fp);
    f->code = co;
    f->locals = NULL;
    f->consts = NULL;
    f->globals = gen->globals;
    f->locals_dict = NULL;
    f->locals_mapping = CVM_UNBOUND;
    f->globals_obj = CVM_UNBOUND;
    f->ret_slot = NULL;
    f->cells = gen->cells;
    f->active_gen = gen;
    f->callee_num_locals = co->num_locals;
    /* Reattach any exc_stack segment detached at yield (no-op for a
     * fresh generator), tagged with this activation's 1-based fp. */
    if (CVM_UNLIKELY(gen->exc_stack_saved != CVM_NONE)) {
        cvm_gen_exc_reattach(vm, gen, fp + 1U);
    }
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
        uint32_t throw_ip = gen->saved_ip;
        if (!was_await && throw_ip < co->code_len) throw_ip++;
        const uint32_t *exc_ip = co->code + throw_ip;
        ret = cvm_unwind_exception(vm, exc_ip, new_sp, base, co->consts, 0U);
    } else {
        const uint32_t *ip = co->code + gen->saved_ip;
        uint32_t first = *ip++;
        ret = cvm_dispatch_table[first >> 24](vm, ip, new_sp, base, co->consts, first);
    }

    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_locals;

    if (gen->has_return_val) {
        /* Generator/coroutine finished via OP_RETURN this activation. */
        if (exhausted != NULL) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        CvmValue rv;
        if (cvm_gen_take_return(gen, &rv)) {
            cvm_raise_stop_iteration(vm, rv);
            cvm_decref(vm, rv);
        }
        return CVM_UNBOUND;
    }
    if (ret == CVM_UNBOUND && vm->exc_pending && exhausted != NULL &&
        vm->exc_val != CVM_UNBOUND &&
        cvm_exc_matches(vm, vm->exc_val, cvm_from_obj(vm->type_stop_iteration))) {
        cvm_clear_exception(vm);
        *exhausted = true;
        return CVM_UNBOUND;
    }
    return ret;
}

static CvmValue cvm_unwrap_descr_self(CvmVM *vm, CvmValue fn, CvmValue self) {
    if (!cvm_is_obj(fn) || cvm_as_obj(fn)->kind != CVM_OBJ_METHOD_DESCR) return self;
    if (!cvm_is_obj(self) || cvm_as_obj(self)->kind != CVM_OBJ_INSTANCE) return self;
    CvmType *owner = ((CvmMethodDescr *)cvm_as_obj(fn))->owner_type;
    if (owner == NULL) return self;
    /* dict subclass instances defining __missing__ must keep their
     * instance identity so dict.__getitem__ can dispatch __missing__.
     * dict.__ior__ mutates and returns the original subclass instance. */
    if (owner == vm->type_dict) {
        const CvmMethodDescr *md = (const CvmMethodDescr *)cvm_as_obj(fn);
        char mtmp[8];
        const char *mp = NULL;
        uint32_t ml = 0;
        if (cvm_str_view(md->name, mtmp, &mp, &ml) && ml == 7 && memcmp(mp, "__ior__", 7) == 0) {
            return self;
        }
        CvmType *itp = ((const CvmInstance *)cvm_as_obj(self))->type;
        CvmValue km = cvm_string_new(vm, "__missing__", 11);
        CvmValue mfn = cvm_type_lookup_mro(itp, km);
        cvm_decref(vm, km);
        if (mfn != CVM_UNBOUND) return self;
    }
    /* deque/StringIO/BytesIO methods unwrap base_val themselves and
     * must observe the Python-visible instance (subclass type drives
     * copy/add/mul/repr/reduce result types). */
    if (owner == vm->type_deque || owner == vm->type_stringio || owner == vm->type_bytesio) {
        return self;
    }
    CvmValue bv = ((CvmInstance *)cvm_as_obj(self))->base_val;
    if (bv == CVM_UNBOUND || !cvm_is_obj(bv)) return self;
    if (cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY) return self;
    return (cvm_val_type(vm, bv) == owner) ? bv : self;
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
    case CVM_OBJ_METHOD_DESCR: {
        if (argc >= 1) {
            CvmValue unwrapped = cvm_unwrap_descr_self(vm, callable, args[0]);
            if (unwrapped != args[0]) {
                CvmValue cstack[16];
                CvmValue *cargs = (argc < 16U) ? cstack
                                              : (CvmValue *)malloc((size_t)argc * sizeof(CvmValue));
                if (!cargs) abort();
                for (uint32_t i = 0; i < argc; i++) cargs[i] = args[i];
                cargs[0] = unwrapped;
                CvmValue r = ((CvmMethodDescr *)h)->fn(vm, cargs, argc, kwargs);
                if (cargs != cstack) free(cargs);
                return r;
            }
        }
        return ((CvmMethodDescr *)h)->fn(vm, args, argc, kwargs);
    }
    case CVM_OBJ_BOUND_METHOD: {
        CvmBoundMethod *bm = (CvmBoundMethod *)h;
        CvmValue bstack[16];
        CvmValue *bargs = (argc < 15U) ? bstack
                                       : (CvmValue *)malloc((size_t)(argc + 1U) * sizeof(CvmValue));
        if (!bargs) abort();
        bargs[0] = cvm_unwrap_descr_self(vm, bm->func, bm->self);
        for (uint32_t i = 0; i < argc; i++) bargs[i + 1U] = args[i];
        CvmValue r = cvm_call_value(vm, bm->func, bargs, argc + 1U, kwargs);
        if (bargs != bstack) free(bargs);
        return r;
    }
    case CVM_OBJ_STATICMETHOD:
        return cvm_call_value(vm, ((CvmStaticMethod *)h)->callable, args, argc, kwargs);
    case CVM_OBJ_GO_PROXY:
        return cvm_proxy_call(vm, (CvmGoProxy *)h, args, argc, kwargs);
    case CVM_OBJ_JSON_SCANNER:
        return cvm_json_scanner_call(vm, (CvmJsonScanner *)h, args, argc);
    case CVM_OBJ_JSON_ENCODER:
        return cvm_json_encoder_call(vm, (CvmJsonEncoder *)h, args, argc);
    case CVM_OBJ_PARTIAL:
        return cvm_partial_call(vm, (CvmPartial *)h, args, argc, kwargs);
    case CVM_OBJ_WEAKREF:
        return cvm_weakref_call(vm, (CvmWeakRef *)h, args, argc, kwargs);
    case CVM_OBJ_LRU_CACHE:
        return cvm_lru_cache_call(vm, (CvmLRUCache *)h, args, argc, kwargs);
    case CVM_OBJ_INSTANCE: {
        CvmInstance *inst = (CvmInstance *)h;
        CvmValue k = cvm_string_new(vm, "__call__", 8);
        CvmValue call_fn = cvm_type_lookup_mro(inst->type, k);
        cvm_decref(vm, k);
        if (call_fn != CVM_UNBOUND) {
            /* Self is prepended only for descriptor __call__ values that
             * bind (functions, method descriptors). Plain builtin
             * functions, staticmethods, and bound methods stored as
             * __call__ receive just the user arguments (e.g.
             * typing.NewType.__call__ is _idfunc, which must receive the
             * value, not the NewType instance). */
            if (cvm_is_obj(call_fn)) {
                CvmObjKind fk = cvm_as_obj(call_fn)->kind;
                if (fk == CVM_OBJ_BUILTIN_FN || fk == CVM_OBJ_STATICMETHOD ||
                    fk == CVM_OBJ_BOUND_METHOD || fk == CVM_OBJ_GO_PROXY) {
                    return cvm_call_value(vm, call_fn, args, argc, kwargs);
                }
                if (fk == CVM_OBJ_MEMBER_DESCR) {
                    return cvm_call_member_descr_slot(vm, inst, call_fn, args, argc, kwargs);
                }
            }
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
    default: {
        CvmType *ct = cvm_val_type(vm, callable);
        char ctmp[8]; const char *cp = "object"; uint32_t cl = 6;
        if (ct != NULL) cvm_str_view(ct->name, ctmp, &cp, &cl);
        char msg[128];
        snprintf(msg, sizeof(msg), "'%.*s' object is not callable (kind=%d)", (int)(cl < 60 ? cl : 60), cp, (int)h->kind);
        cvm_set_exception(vm, "TypeError", msg);
        return CVM_UNBOUND;
    }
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

static CvmGlobalICEntry *ensure_global_ic(CvmCodeObject *co) {
    if (co->global_ic == NULL && co->code_len > 0) {
        co->global_ic = (CvmGlobalICEntry *)calloc(co->code_len, sizeof(CvmGlobalICEntry));
        if (co->global_ic == NULL) abort();
    }
    return co->global_ic;
}

static CvmMethodPICEntry *ensure_method_pic(CvmCodeObject *co) {
    if (co->method_pic == NULL && co->code_len > 0) {
        co->method_pic = (CvmMethodPICEntry *)calloc(co->code_len, sizeof(CvmMethodPICEntry));
        if (co->method_pic == NULL) abort();
    }
    return co->method_pic;
}

static inline uint16_t cvm_builtin_method_recv_key(CvmValue receiver);

/* True when instances of tp may resolve attributes through a Go-host
 * mirror (a GO_PROXY base type anywhere in the direct base graph, or a
 * proxy-backed base_val). Such attributes are invisible to the CVM-side
 * MRO lookup, so caching an ATTR_MISS for them is unsound: the mirror
 * would resolve the attribute (e.g. TextIOWrapper.buffer on pytest
 * CaptureIO subclasses) while the PIC hit raises AttributeError. */
static bool cvm_type_has_proxy_base(CvmType *tp) {
    CvmType *stack[32];
    uint32_t sp = 0;
    uint32_t visited = 0;
    if (tp != NULL) stack[sp++] = tp;
    while (sp > 0 && visited < 64U) {
        CvmType *t = stack[--sp];
        visited++;
        if (t->bases == NULL) continue;
        for (uint32_t i = 0; i < t->bases->len; i++) {
            CvmValue bv = t->bases->items[i];
            if (!cvm_is_obj(bv)) continue;
            uint8_t bk = cvm_as_obj(bv)->kind;
            if (bk == CVM_OBJ_GO_PROXY) return true;
            if (bk == CVM_OBJ_TYPE && sp < 32U) {
                stack[sp++] = (CvmType *)cvm_as_obj(bv);
            }
        }
    }
    return false;
}

CVM_COLD_HELPER static CvmValue cvm_load_attr_slow(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                   CvmValue obj, CvmValue name,
                                                   CvmCodeObject *co, uint32_t pc,
                                                   bool decref_obj) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;

    /* Fast path: CvmModule dict lookup (mod.attr) without full cvm_getattr dispatch */
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_MODULE) {
        CvmModule *m = (CvmModule *)cvm_as_obj(obj);
        CvmValue mv = CVM_UNBOUND;
        if (m->dict != NULL && cvm_dict_get_str(m->dict, name, &mv)) {
            if (CVM_UNLIKELY(cvm_val_is_lazy_import(mv))) {
                mv = cvm_resolve_lazy_import(vm, mv, m->dict, name);
                if (CVM_UNLIKELY(mv == CVM_UNBOUND)) {
                    if (decref_obj) cvm_decref(vm, obj);
                    vm->sp_cursor = prev_sp;
                    vm->active_locals = prev_loc;
                    return CVM_UNBOUND;
                }
            } else {
                cvm_incref(mv);
            }
            CvmAttrPICEntry *pics = ensure_attr_pic(co);
            if (pics != NULL && pc < co->code_len) {
                pics[pc].kind = CVM_IC_MODULE_ATTR;
                pics[pc].type_ver = m->mod_id;
                pics[pc].dict_ver = m->dict->version;
                pics[pc].cached_val = mv; /* borrowed, guarded by mod_id + dict->version */
            }
            if (decref_obj) cvm_decref(vm, obj);
            vm->sp_cursor = prev_sp;
            vm->active_locals = prev_loc;
            return mv;
        }
    }

    /* Fast path: CvmType attribute lookup (cls.attr) cached in attr_pic */
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_TYPE) {
        CvmType *tp = (CvmType *)cvm_as_obj(obj);
        if (tp->metaclass == NULL || tp->metaclass == vm->type_type) {
            bool is_computed = false;
            char stmp[8]; const char *sp_s = NULL; uint32_t sl_s = 0;
            if (cvm_str_view(name, stmp, &sp_s, &sl_s)) {
                if ((sl_s == 8 && (memcmp(sp_s, "__name__", 8) == 0 ||
                                   memcmp(sp_s, "__dict__", 8) == 0 ||
                                   memcmp(sp_s, "__base__", 8) == 0)) ||
                    (sl_s == 9 && (memcmp(sp_s, "__bases__", 9) == 0 ||
                                   memcmp(sp_s, "__class__", 9) == 0)) ||
                    (sl_s == 7 && memcmp(sp_s, "__mro__", 7) == 0) ||
                    (sl_s == 12 && memcmp(sp_s, "__annotate__", 12) == 0) ||
                    (sl_s == 15 && memcmp(sp_s, "__annotations__", 15) == 0)) {
                    is_computed = true;
                }
            }
            if (!is_computed) {
                CvmValue found = cvm_type_lookup_mro(tp, name);
                if (found != CVM_UNBOUND &&
                    (!cvm_is_obj(found) ||
                     (cvm_as_obj(found)->kind != CVM_OBJ_PROPERTY &&
                      cvm_as_obj(found)->kind != CVM_OBJ_MEMBER_DESCR &&
                      cvm_as_obj(found)->kind != CVM_OBJ_CLASSMETHOD &&
                      cvm_as_obj(found)->kind != CVM_OBJ_STATICMETHOD &&
                      cvm_as_obj(found)->kind != CVM_OBJ_INSTANCE))) {
                    CvmAttrPICEntry *pics = ensure_attr_pic(co);
                    if (pics != NULL && pc < co->code_len) {
                        pics[pc].kind = CVM_IC_TYPE_ATTR;
                        pics[pc].type_ver = tp->type_version;
                        pics[pc].dict_ver = 0U;
                        pics[pc].cached_val = found; /* borrowed, guarded by tp->type_version */
                    }
                    cvm_incref(found);
                    if (decref_obj) cvm_decref(vm, obj);
                    vm->sp_cursor = prev_sp;
                    vm->active_locals = prev_loc;
                    return found;
                }
            }
        }
    }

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
                    CvmFunc *fn = e->cached_getter;
                    CvmValue fget = (fn != NULL)
                                        ? cvm_from_obj(fn)
                                        : ((CvmProperty *)cvm_as_obj(e->cached_val))->fget;
                    CvmValue args[1] = { obj };
                    CvmValue res = cvm_call_value(vm, fget, args, 1, NULL);
                    if (decref_obj) cvm_decref(vm, obj);
                    vm->sp_cursor = prev_sp;
                    vm->active_locals = prev_loc;
                    return res;
                }
                if (e->kind == CVM_IC_ATTR_MISS &&
                    e->shape_id == inst->hdr.aux &&
                    inst->dict == NULL &&
                    cvm_proxy_base_of(obj) == CVM_UNBOUND &&
                    !cvm_type_has_proxy_base(tp) &&
                    (tp->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) != 0) {
                    if (decref_obj) cvm_decref(vm, obj);
                    {
                        char ntmp[8]; const char *np = NULL; uint32_t nl = 0;
                        if (cvm_str_view(name, ntmp, &np, &nl)) {
                            char buf[192];
                            char ttmp[8]; const char *tpn = "object"; uint32_t tpl = 6;
                            cvm_str_view(tp->name, ttmp, &tpn, &tpl);
                            snprintf(buf, sizeof(buf), "'%.*s' object has no attribute '%.*s'",
                                     (int)(tpl < 60 ? tpl : 60), tpn, (int)(nl < 80 ? nl : 80), np);
                            cvm_set_exception(vm, "AttributeError", buf);
                        } else {
                            cvm_set_exception(vm, "AttributeError", "object has no such attribute");
                        }
                    }
                    vm->sp_cursor = prev_sp;
                    vm->active_locals = prev_loc;
                    return CVM_UNBOUND;
                }
            }
        }

        /* Populate attr_pic on miss when type uses default getattr (skip __class__ / __dict__) */
        bool is_special_attr = false;
        {
            char stmp[8]; const char *sp_s = NULL; uint32_t sl_s = 0;
            if (cvm_str_view(name, stmp, &sp_s, &sl_s)) {
                if ((sl_s == 9 && memcmp(sp_s, "__class__", 9) == 0) ||
                    (sl_s == 8 && memcmp(sp_s, "__dict__", 8) == 0) ||
                    (sl_s == 7 && memcmp(sp_s, "__doc__", 7) == 0)) {
                    is_special_attr = true;
                }
            }
        }
        bool exc_default_attr = false;
        if ((tp->tp_flags & CVM_TPFLAG_IS_EXC) != 0) {
            char etmp[8]; const char *ep = NULL; uint32_t el = 0;
            if (cvm_str_view(name, etmp, &ep, &el)) {
                if ((el == 9 && memcmp(ep, "__cause__", 9) == 0) ||
                    (el == 11 && memcmp(ep, "__context__", 11) == 0) ||
                    (el == 20 && memcmp(ep, "__suppress_context__", 20) == 0)) {
                    exc_default_attr = true;
                }
            }
        }
        if (!is_special_attr && !exc_default_attr && (tp->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) != 0 && pics != NULL && pc < co->code_len) {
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
                    e->cached_getter = (cvm_is_obj(p->fget) &&
                                        cvm_as_obj(p->fget)->kind == CVM_OBJ_FUNC)
                                           ? (CvmFunc *)cvm_as_obj(p->fget)
                                           : NULL;
                }
            } else {
                CvmValue slot_val = CVM_UNBOUND;
                uint16_t slot_idx = 0;
                bool got_slot;
                if (cls_attr != CVM_UNBOUND && cvm_is_obj(cls_attr) &&
                    cvm_as_obj(cls_attr)->kind == CVM_OBJ_MEMBER_DESCR) {
                    got_slot = cvm_member_descr_get_slot(inst, (const CvmMemberDescr *)cvm_as_obj(cls_attr),
                                                         &slot_val, &slot_idx);
                } else {
                    got_slot = cvm_instance_get_slot(inst, name, &slot_val, &slot_idx);
                }
                if (got_slot && inst->dict == NULL) {
                    e->kind = CVM_IC_INSTANCE_SLOT;
                    e->type_ver = tp->type_version;
                    e->shape_id = inst->hdr.aux;
                    e->slot_idx = slot_idx;
                    e->cached_val = CVM_UNBOUND;
                } else if (cls_attr != CVM_UNBOUND && inst->dict == NULL &&
                           (!cvm_is_obj(cls_attr) ||
                            ((1ULL << (cvm_as_obj(cls_attr)->kind & 63U)) &
                             ((1ULL << CVM_OBJ_GO_PROXY) | (1ULL << CVM_OBJ_METHOD_DESCR) |
                              (1ULL << CVM_OBJ_MEMBER_DESCR) | (1ULL << CVM_OBJ_INSTANCE) |
                              (1ULL << CVM_OBJ_FUNC) | (1ULL << CVM_OBJ_PROPERTY) |
                              (1ULL << CVM_OBJ_STATICMETHOD) | (1ULL << CVM_OBJ_CLASSMETHOD) |
                              (1ULL << CVM_OBJ_PARTIAL) | (1ULL << CVM_OBJ_LRU_CACHE))) == 0)) {
                    e->kind = CVM_IC_CLASS_ATTR;
                    e->type_ver = tp->type_version;
                    e->shape_id = inst->hdr.aux;
                    e->cached_val = cls_attr; /* borrowed, guarded by type_ver */
                } else if (cls_attr == CVM_UNBOUND && inst->dict == NULL &&
                           !(vm->type_complex != NULL && cvm_type_is_subclass(tp, vm->type_complex) &&
                             (val_eq_cstr(name, "real") || val_eq_cstr(name, "imag"))) &&
                           cvm_proxy_base_of(obj) == CVM_UNBOUND &&
                           !cvm_type_has_proxy_base(tp)) {
                    e->kind = CVM_IC_ATTR_MISS;
                    e->type_ver = tp->type_version;
                    e->shape_id = inst->hdr.aux;
                    e->cached_val = CVM_UNBOUND;
                } else if (inst->dict != NULL &&
                           (!cvm_is_obj(cls_attr) ||
                            cvm_as_obj(cls_attr)->kind != CVM_OBJ_INSTANCE)) {
                    CvmValue dv = CVM_UNBOUND;
                    if (cvm_dict_get_str(inst->dict, name, &dv)) {
                        e->kind = CVM_IC_DICT_ATTR;
                        e->type_ver = tp->type_version;
                        e->dict_ver = inst->dict->version;
                        e->next_shape = (CvmShape *)inst->dict;
                        e->cached_val = dv; /* borrowed, guarded by type_ver + dict ptr + monotonic dict_ver */
                        cvm_incref(dv);
                        if (decref_obj) cvm_decref(vm, obj);
                        vm->sp_cursor = prev_sp;
                        vm->active_locals = prev_loc;
                        return dv;
                    } else if (cls_attr != CVM_UNBOUND &&
                               (!cvm_is_obj(cls_attr) ||
                                ((1ULL << (cvm_as_obj(cls_attr)->kind & 63U)) &
                                 ((1ULL << CVM_OBJ_GO_PROXY) | (1ULL << CVM_OBJ_METHOD_DESCR) |
                                  (1ULL << CVM_OBJ_MEMBER_DESCR) | (1ULL << CVM_OBJ_INSTANCE) |
                                  (1ULL << CVM_OBJ_FUNC) | (1ULL << CVM_OBJ_PROPERTY) |
                                  (1ULL << CVM_OBJ_STATICMETHOD) | (1ULL << CVM_OBJ_CLASSMETHOD) |
                                  (1ULL << CVM_OBJ_PARTIAL) | (1ULL << CVM_OBJ_LRU_CACHE))) == 0)) {
                        e->kind = CVM_IC_DICT_ATTR;
                        e->type_ver = tp->type_version;
                        e->dict_ver = inst->dict->version;
                        e->next_shape = (CvmShape *)inst->dict;
                        e->cached_val = cls_attr; /* borrowed, guarded by type_ver + dict ptr + monotonic dict_ver */
                        cvm_incref(cls_attr);
                        if (decref_obj) cvm_decref(vm, obj);
                        vm->sp_cursor = prev_sp;
                        vm->active_locals = prev_loc;
                        return cls_attr;
                    }
                }
            }
        }
    } else {
        /* Fast path: builtin receivers (str, dict, list, tuple, set, bytes, sre) cached in attr_pic */
        uint16_t rkey = cvm_builtin_method_recv_key(obj);
        if (rkey != 0U) {
            CvmType *rtp = cvm_val_type(vm, obj);
            if (rtp != NULL) {
                CvmValue found = cvm_type_lookup_mro(rtp, name);
                if (found != CVM_UNBOUND) {
                    if (cvm_is_obj(found) && cvm_as_obj(found)->kind == CVM_OBJ_METHOD_DESCR) {
                        CvmAttrPICEntry *pics = ensure_attr_pic(co);
                        if (pics != NULL && pc < co->code_len) {
                            pics[pc].kind = CVM_IC_BUILTIN_ATTR;
                            pics[pc].shape_id = rkey;
                            pics[pc].type_ver = rtp->type_version;
                            pics[pc].cached_val = found; /* borrowed, guarded by rkey + type_ver */
                        }
                        CvmValue bm = cvm_from_obj(cvm_bound_method_new(vm, found, obj));
                        if (decref_obj) cvm_decref(vm, obj);
                        vm->sp_cursor = prev_sp;
                        vm->active_locals = prev_loc;
                        return bm;
                    }
                    if (!cvm_is_obj(found) ||
                        (cvm_as_obj(found)->kind != CVM_OBJ_FUNC &&
                         cvm_as_obj(found)->kind != CVM_OBJ_PROPERTY &&
                         cvm_as_obj(found)->kind != CVM_OBJ_MEMBER_DESCR &&
                         cvm_as_obj(found)->kind != CVM_OBJ_CLASSMETHOD &&
                         cvm_as_obj(found)->kind != CVM_OBJ_STATICMETHOD &&
                         cvm_as_obj(found)->kind != CVM_OBJ_INSTANCE)) {
                        CvmAttrPICEntry *pics = ensure_attr_pic(co);
                        if (pics != NULL && pc < co->code_len) {
                            pics[pc].kind = CVM_IC_BUILTIN_ATTR;
                            pics[pc].shape_id = rkey;
                            pics[pc].type_ver = rtp->type_version;
                            pics[pc].cached_val = found;
                        }
                        cvm_incref(found);
                        if (decref_obj) cvm_decref(vm, obj);
                        vm->sp_cursor = prev_sp;
                        vm->active_locals = prev_loc;
                        return found;
                    }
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
                              cvm_as_obj(cls_attr)->kind == CVM_OBJ_MEMBER_DESCR ||
                              cvm_as_obj(cls_attr)->kind == CVM_OBJ_INSTANCE));
            char ntmp[8]; const char *np = NULL; uint32_t nl = 0;
            bool is_special = cvm_str_view(name, ntmp, &np, &nl) &&
                              ((nl == 8 && memcmp(np, "__dict__", 8) == 0) ||
                               (nl == 9 && memcmp(np, "__class__", 9) == 0));
            if (!is_special && cls_attr != CVM_UNBOUND && cvm_is_obj(cls_attr) &&
                cvm_as_obj(cls_attr)->kind == CVM_OBJ_MEMBER_DESCR) {
                uint16_t old_sid = inst->hdr.aux;
                uint16_t slot_idx = 0;
                ok = cvm_member_descr_set_slot(vm, inst, (CvmMemberDescr *)cvm_as_obj(cls_attr),
                                               val, &slot_idx, NULL);
                if (ok && inst->dict == NULL && co != NULL && pc < co->code_len &&
                    inst->hdr.aux == old_sid) {
                    CvmAttrPICEntry *pics = ensure_attr_pic(co);
                    if (pics != NULL) {
                        CvmAttrPICEntry *e = &pics[pc];
                        e->type_ver = tp->type_version;
                        e->shape_id = old_sid;
                        e->slot_idx = slot_idx;
                        e->kind = CVM_IC_INSTANCE_SLOT;
                        e->next_shape = NULL;
                        e->cached_val = CVM_UNBOUND;
                    }
                }
                cvm_decref(vm, val);
                if (decref_obj) cvm_decref(vm, obj);
                vm->sp_cursor = prev_sp;
                vm->active_locals = prev_loc;
                return ok;
            }
            if (!is_descr && !is_special) {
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
                    if (k == CVM_OBJ_FUNC || k == CVM_OBJ_METHOD_DESCR ||
                        k == CVM_OBJ_PARTIAL || k == CVM_OBJ_LRU_CACHE) {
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

    CvmValue res;
    if (CVM_LIKELY(cvm_is_obj(callee))) {
        CvmObjHeader *ch = cvm_as_obj(callee);
        if (ch->kind == CVM_OBJ_BUILTIN_FN) {
            res = ((CvmBuiltinFn *)ch)->fn(vm, args, argc, NULL);
        } else if (ch->kind == CVM_OBJ_BOUND_METHOD) {
            CvmBoundMethod *bm = (CvmBoundMethod *)ch;
            CvmValue bstack[16];
            CvmValue *bargs = (argc < 15U) ? bstack
                                           : (CvmValue *)malloc((size_t)(argc + 1U) * sizeof(CvmValue));
            if (!bargs) abort();
            bargs[0] = cvm_unwrap_descr_self(vm, bm->func, bm->self);
            for (uint32_t i = 0; i < argc; i++) bargs[i + 1U] = args[i];
            res = cvm_call_value(vm, bm->func, bargs, argc + 1U, NULL);
            if (bargs != bstack) free(bargs);
        } else if (ch->kind == CVM_OBJ_PARTIAL) {
            res = cvm_partial_call(vm, (CvmPartial *)ch, args, argc, NULL);
        } else if (ch->kind == CVM_OBJ_LRU_CACHE) {
            res = cvm_lru_cache_call(vm, (CvmLRUCache *)ch, args, argc, NULL);
        } else {
            res = cvm_call_value(vm, callee, args, argc, NULL);
        }
    } else {
        res = cvm_call_value(vm, callee, args, argc, NULL);
    }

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

static inline uint16_t cvm_builtin_method_recv_key(CvmValue receiver) {
    if (cvm_is_sstr(receiver)) {
        return CVM_OBJ_STRING;
    }
    if (cvm_is_obj(receiver)) {
        uint8_t k = cvm_as_obj(receiver)->kind;
        switch (k) {
        case CVM_OBJ_STRING:
        case CVM_OBJ_LIST:
        case CVM_OBJ_DICT:
        case CVM_OBJ_SET:
        case CVM_OBJ_FROZENSET:
        case CVM_OBJ_TUPLE:
        case CVM_OBJ_BYTES:
        case CVM_OBJ_SRE_PATTERN:
        case CVM_OBJ_SRE_MATCH:
            return (uint16_t)k;
        default:
            return 0U;
        }
    }
    return 0U;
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

    /* Populate method_pic for plain instance methods (shape-based or dict-version-guarded) */
    if (cvm_is_obj(receiver) && cvm_as_obj(receiver)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(receiver);
        CvmType *tp = inst->type;
        if ((tp->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) != 0) {
            CvmValue slot_v = CVM_UNBOUND;
            bool in_inst = (inst->dict == NULL)
                               ? cvm_instance_get_slot(inst, meth_name, &slot_v, NULL)
                               : cvm_dict_get_str(inst->dict, meth_name, &slot_v);
            if (!in_inst) {
                CvmValue cls_attr = cvm_type_lookup_mro(tp, meth_name);
                if (cls_attr != CVM_UNBOUND && cvm_is_obj(cls_attr) &&
                    cvm_as_obj(cls_attr)->kind == CVM_OBJ_FUNC) {
                    CvmMethodPICEntry *pics = ensure_method_pic(co);
                    if (pics != NULL && pc < co->code_len) {
                        pics[pc].type_ver = tp->type_version;
                        pics[pc].extra_ver = (uint64_t)(uintptr_t)((CvmFunc *)cvm_as_obj(cls_attr))->code;
                        pics[pc].target_fn = cls_attr; /* borrowed, guarded by type_ver */
                        if (inst->dict == NULL) {
                            pics[pc].dict_ver = 0U;
                            pics[pc].shape_id = inst->hdr.aux;
                            pics[pc].kind = CVM_METHOD_IC_FUNC;
                        } else {
                            pics[pc].dict_ver = inst->dict->version;
                            pics[pc].shape_id = 0U;
                            pics[pc].kind = CVM_METHOD_IC_DICT_FUNC;
                        }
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

    /* Fast path: super().method(...) (instance-bound AND class-bound) cached in method_pic */
    if (cvm_is_obj(receiver) && cvm_as_obj(receiver)->kind == CVM_OBJ_SUPER) {
        CvmSuper *sup = (CvmSuper *)cvm_as_obj(receiver);
        if (sup->obj_type != NULL && sup->this_class != NULL && sup->obj_type->mro != NULL &&
            sup->obj != cvm_from_obj(sup->obj_type)) {
            const CvmTuple *mro = sup->obj_type->mro;
            uint32_t mro_len = mro->len;
            uint32_t start = mro_len;
            for (uint32_t i = 0; i < mro_len; i++) {
                if ((CvmType *)cvm_as_obj(mro->items[i]) == sup->this_class) {
                    start = (uint16_t)(i + 1U);
                    break;
                }
            }
            CvmValue found = CVM_UNBOUND;
            bool found_is_object = false;
            for (uint32_t i = start; i < mro_len; i++) {
                CvmType *mt = (CvmType *)cvm_as_obj(mro->items[i]);
                if (mt->dict != NULL && cvm_dict_get_str(mt->dict, meth_name, &found)) {
                    found_is_object = (mt == vm->type_object);
                    break;
                }
            }
            if ((found == CVM_UNBOUND || found_is_object) &&
                cvm_is_obj(sup->obj) && cvm_as_obj(sup->obj)->kind == CVM_OBJ_INSTANCE) {
                CvmValue bv = ((CvmInstance *)cvm_as_obj(sup->obj))->base_val;
                if (bv != CVM_UNBOUND && cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY) {
                    CvmValue pv = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(bv), meth_name);
                    if (pv != CVM_UNBOUND) {
                        CvmValue res = cvm_call_value(vm, pv, call_args, argc, NULL);
                        cvm_decref(vm, pv);
                        for (uint32_t i = 0; i <= (uint32_t)argc; i++) {
                            cvm_decref(vm, new_base[i]);
                        }
                        vm->sp_cursor = prev_sp;
                        vm->active_locals = prev_loc;
                        return res;
                    }
                    if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") != 0) {
                        for (uint32_t i = 0; i <= (uint32_t)argc; i++) {
                            cvm_decref(vm, new_base[i]);
                        }
                        vm->sp_cursor = prev_sp;
                        vm->active_locals = prev_loc;
                        return CVM_UNBOUND;
                    }
                    cvm_clear_exception(vm);
                }
            }
            if (found != CVM_UNBOUND && cvm_is_obj(found)) {
                bool is_class_bound = (sup->obj == cvm_from_obj(sup->obj_type));
                uint8_t fkind = cvm_as_obj(found)->kind;
                if (!is_class_bound && fkind == CVM_OBJ_FUNC) {
                    CvmMethodPICEntry *pics = ensure_method_pic(co);
                    if (pics != NULL && pc < co->code_len) {
                        pics[pc].type_ver = sup->obj_type->type_version;
                        pics[pc].extra_ver = sup->this_class->type_version;
                        pics[pc].dict_ver = 0U;
                        pics[pc].shape_id = 0U;
                        pics[pc].kind = CVM_METHOD_IC_SUPER;
                        pics[pc].target_fn = found;
                    }
                    CvmValue self_obj = sup->obj;
                    cvm_incref(self_obj);
                    cvm_decref(vm, receiver);
                    new_base[0] = self_obj;
                    CvmValue res = cvm_call_value(vm, found, new_base, (uint32_t)argc + 1U, NULL);
                    for (uint32_t i = 0; i <= (uint32_t)argc; i++) {
                        cvm_decref(vm, new_base[i]);
                    }
                    vm->sp_cursor = prev_sp;
                    vm->active_locals = prev_loc;
                    return res;
                }
                if (!is_class_bound && fkind == CVM_OBJ_METHOD_DESCR) {
                    CvmNativeFn descr_fn = ((CvmMethodDescr *)cvm_as_obj(found))->fn;
                    CvmMethodPICEntry *pics = ensure_method_pic(co);
                    if (pics != NULL && pc < co->code_len) {
                        pics[pc].type_ver = sup->obj_type->type_version;
                        pics[pc].extra_ver = sup->this_class->type_version;
                        pics[pc].dict_ver = 0U;
                        pics[pc].shape_id = 0U;
                        pics[pc].kind = CVM_METHOD_IC_SUPER_DESCR;
                        pics[pc].target_fn = (CvmValue)(uintptr_t)descr_fn;
                    }
                    CvmValue self_obj = sup->obj;
                    cvm_incref(self_obj);
                    cvm_decref(vm, receiver);
                    new_base[0] = self_obj;
                    CvmValue res = descr_fn(vm, new_base, (uint32_t)argc + 1U, NULL);
                    for (uint32_t i = 0; i <= (uint32_t)argc; i++) {
                        cvm_decref(vm, new_base[i]);
                    }
                    vm->sp_cursor = prev_sp;
                    vm->active_locals = prev_loc;
                    return res;
                }
                if (fkind == CVM_OBJ_BUILTIN_FN || fkind == CVM_OBJ_STATICMETHOD ||
                    (is_class_bound && (fkind == CVM_OBJ_FUNC || fkind == CVM_OBJ_METHOD_DESCR))) {
                    CvmValue target_callable = (fkind == CVM_OBJ_STATICMETHOD)
                                                   ? ((CvmStaticMethod *)cvm_as_obj(found))->callable
                                                   : found;
                    CvmMethodPICEntry *pics = ensure_method_pic(co);
                    if (pics != NULL && pc < co->code_len) {
                        pics[pc].type_ver = sup->obj_type->type_version;
                        pics[pc].extra_ver = sup->this_class->type_version;
                        pics[pc].dict_ver = 0U;
                        pics[pc].shape_id = is_class_bound ? 1U : 0U;
                        pics[pc].kind = CVM_METHOD_IC_SUPER_CALLABLE;
                        pics[pc].target_fn = target_callable;
                    }
                    CvmValue res;
                    if (cvm_is_obj(target_callable) &&
                        cvm_as_obj(target_callable)->kind == CVM_OBJ_BUILTIN_FN) {
                        CvmNativeFn bfn = ((CvmBuiltinFn *)cvm_as_obj(target_callable))->fn;
                        res = bfn(vm, call_args, argc, NULL);
                    } else if (cvm_is_obj(target_callable) &&
                               cvm_as_obj(target_callable)->kind == CVM_OBJ_METHOD_DESCR) {
                        CvmNativeFn dfn = ((CvmMethodDescr *)cvm_as_obj(target_callable))->fn;
                        res = dfn(vm, call_args, argc, NULL);
                    } else {
                        cvm_incref(target_callable);
                        res = cvm_call_value(vm, target_callable, call_args, argc, NULL);
                        cvm_decref(vm, target_callable);
                    }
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

    /* Fast path: CvmModule function/callable lookup (mod.fn(...)) */
    if (cvm_is_obj(receiver) && cvm_as_obj(receiver)->kind == CVM_OBJ_MODULE) {
        CvmModule *m = (CvmModule *)cvm_as_obj(receiver);
        CvmValue mv = CVM_UNBOUND;
        if (m->dict != NULL && cvm_dict_get_str(m->dict, meth_name, &mv)) {
            CvmMethodPICEntry *pics = ensure_method_pic(co);
            if (pics != NULL && pc < co->code_len) {
                pics[pc].type_ver = m->mod_id;
                pics[pc].dict_ver = m->dict->version;
                pics[pc].shape_id = 0U;
                pics[pc].kind = CVM_METHOD_IC_MODULE_FN;
                pics[pc].target_fn = mv; /* borrowed, guarded by mod_id + dict->version */
            }
            cvm_incref(mv);
            CvmValue res = cvm_call_value(vm, mv, call_args, argc, NULL);
            cvm_decref(vm, mv);
            for (uint32_t i = 0; i <= (uint32_t)argc; i++) {
                cvm_decref(vm, new_base[i]);
            }
            vm->sp_cursor = prev_sp;
            vm->active_locals = prev_loc;
            return res;
        }
    }

    /* Fast path: builtin/non-instance type methods (str/list/dict/set/bytes/tuple/sre)
     * avoid allocating a temporary CvmBoundMethod via cvm_getattr and cache in method_pic. */
    {
        CvmType *rtp = cvm_val_type(vm, receiver);
        if (rtp != NULL && (!cvm_is_obj(receiver) || cvm_as_obj(receiver)->kind != CVM_OBJ_INSTANCE) &&
            (!cvm_is_obj(receiver) || (cvm_as_obj(receiver)->kind != CVM_OBJ_MODULE &&
                                       cvm_as_obj(receiver)->kind != CVM_OBJ_TYPE &&
                                       cvm_as_obj(receiver)->kind != CVM_OBJ_GO_PROXY &&
                                       cvm_as_obj(receiver)->kind != CVM_OBJ_SUPER))) {
            CvmValue m = cvm_type_lookup_mro(rtp, meth_name);
            if (m != CVM_UNBOUND && cvm_is_obj(m) && cvm_as_obj(m)->kind == CVM_OBJ_METHOD_DESCR) {
                CvmNativeFn descr_fn = ((CvmMethodDescr *)cvm_as_obj(m))->fn;
                uint16_t rkey = cvm_builtin_method_recv_key(receiver);
                if (rkey != 0U) {
                    CvmMethodPICEntry *pics = ensure_method_pic(co);
                    if (pics != NULL && pc < co->code_len) {
                        pics[pc].type_ver = rtp->type_version;
                        pics[pc].dict_ver = 0U;
                        pics[pc].shape_id = rkey;
                        pics[pc].kind = CVM_METHOD_IC_BUILTIN_DESCR;
                        pics[pc].target_fn = (CvmValue)(uintptr_t)descr_fn;
                    }
                }
                CvmValue res = descr_fn(vm, new_base, (uint32_t)argc + 1U, NULL);
                for (uint32_t i = 0; i <= (uint32_t)argc; i++) {
                    cvm_decref(vm, new_base[i]);
                }
                vm->sp_cursor = prev_sp;
                vm->active_locals = prev_loc;
                return res;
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

    uint32_t nkw = 0;
    const CvmTuple *kwt = NULL;
    if (cvm_is_obj(kwnames_val) && cvm_as_obj(kwnames_val)->kind == CVM_OBJ_TUPLE) {
        kwt = (const CvmTuple *)cvm_as_obj(kwnames_val);
        nkw = kwt->len;
    }
    uint32_t npos = (orig_total >= nkw) ? (uint32_t)(orig_total - nkw) : 0U;

    CvmDict *kwdict = cvm_dict_new(vm, (uint32_t)nkw * 2U + 4U);
    for (uint32_t i = 0; i < nkw; i++) {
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
            seq_len = t->len;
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

CVM_COLD_HELPER static void cvm_raise_unbound_local(CvmVM *vm, uint16_t bx) {
    char buf[128];
    snprintf(buf, sizeof(buf), "cannot access local variable (slot %u) where it is not associated with a value", (unsigned)bx);
    cvm_set_exception(vm, "UnboundLocalError", buf);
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

/* PEP 709 inlined comprehensions save/restore possibly-unbound locals via plain LOAD_FAST/STORE_FAST
 * (hidden ".save<id>.<name>" slots); those loads must propagate the unbound marker, not raise. */
CVM_COLD_HELPER static bool cvm_local_is_comp_saved(const CvmCodeObject *co, uint16_t bx) {
    if (bx >= co->varnames_len) return false;
    char t0[8]; const char *p0 = NULL; uint32_t l0 = 0;
    if (!cvm_str_view(co->varnames[bx], t0, &p0, &l0)) return false;
    if (l0 >= 5 && memcmp(p0, ".save", 5) == 0) return true;
    for (uint32_t i = 0; i < co->varnames_len; i++) {
        char t1[8]; const char *p1 = NULL; uint32_t l1 = 0;
        if (!cvm_str_view(co->varnames[i], t1, &p1, &l1)) continue;
        if (l1 > 5 && memcmp(p1, ".save", 5) == 0) {
            const char *dot = memchr(p1 + 5, '.', l1 - 5);
            if (dot != NULL) {
                uint32_t rest = (uint32_t)((p1 + l1) - (dot + 1));
                if (rest == l0 && memcmp(dot + 1, p0, l0) == 0) return true;
            }
        }
    }
    return false;
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_load_fast_unbound_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                              CvmValue *locals, const CvmValue *consts,
                                              uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    if (cvm_local_is_comp_saved(vm->frames[vm->fp - 1].code, bx)) {
        *sp++ = CVM_UNBOUND;
        CVM_DISPATCH_NEXT();
    }
    cvm_raise_unbound_local(vm, bx);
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

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_load_fast_2_unbound_cold(CvmVM *vm, const uint32_t *ip,
                                                          CvmValue *sp, CvmValue *locals,
                                                          const CvmValue *consts, uint32_t inst) {
    uint8_t r1 = cvm_decode_argB(inst);
    uint8_t r2 = cvm_decode_argC(inst);
    CvmValue v1 = locals[r1];
    if (v1 == CVM_UNBOUND && !cvm_local_is_comp_saved(vm->frames[vm->fp - 1].code, r1)) {
        cvm_raise_unbound_local(vm, r1);
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    CvmValue v2 = locals[r2];
    if (v2 == CVM_UNBOUND && !cvm_local_is_comp_saved(vm->frames[vm->fp - 1].code, r2)) {
        cvm_raise_unbound_local(vm, r2);
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    cvm_incref(v1);
    cvm_incref(v2);
    sp[0] = v1;
    sp[1] = v2;
    sp += 2;
    CVM_DISPATCH_NEXT_SKIP_NOP();
}

CVM_OP_CC CvmValue cvm_op_load_fast_2(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t r1 = cvm_decode_argB(inst);
    uint8_t r2 = cvm_decode_argC(inst);
    CvmValue v1 = locals[r1];
    CvmValue v2 = locals[r2];
    if (CVM_UNLIKELY(v1 == CVM_UNBOUND || v2 == CVM_UNBOUND)) {
        [[clang::musttail]] return cvm_op_load_fast_2_unbound_cold(vm, ip, sp, locals, consts, inst);
    }
    cvm_incref(v1);
    cvm_incref(v2);
    sp[0] = v1;
    sp[1] = v2;
    sp += 2;
    CVM_DISPATCH_NEXT_SKIP_NOP();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_load_fast_const_unbound_cold(CvmVM *vm, const uint32_t *ip,
                                                              CvmValue *sp, CvmValue *locals,
                                                              const CvmValue *consts,
                                                              uint32_t inst) {
    uint8_t r1 = cvm_decode_argB(inst);
    uint8_t cidx = cvm_decode_argC(inst);
    if (!cvm_local_is_comp_saved(vm->frames[vm->fp - 1].code, r1)) {
        cvm_raise_unbound_local(vm, r1);
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    CvmValue v2 = consts[cidx];
    cvm_incref(v2);
    sp[0] = CVM_UNBOUND;
    sp[1] = v2;
    sp += 2;
    CVM_DISPATCH_NEXT_SKIP_NOP();
}

CVM_OP_CC CvmValue cvm_op_load_fast_const(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t r1 = cvm_decode_argB(inst);
    uint8_t cidx = cvm_decode_argC(inst);
    CvmValue v1 = locals[r1];
    if (CVM_UNLIKELY(v1 == CVM_UNBOUND)) {
        [[clang::musttail]] return cvm_op_load_fast_const_unbound_cold(vm, ip, sp, locals, consts, inst);
    }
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
    if (CVM_UNLIKELY(v == CVM_UNBOUND)) {
        sp--;
        if ((*ip >> 24) == CVM_OP_NOP) ip++;
        [[clang::musttail]] return cvm_op_load_fast_unbound_cold(vm, ip, sp, locals, consts, inst);
    }
    cvm_incref(v);
    sp[-1] = v;
    CVM_DISPATCH_NEXT_SKIP_NOP();
}

CVM_OP_CC CvmValue cvm_op_dup_top(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                        CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue v = sp[-1];
    cvm_incref(v);
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CVM_PRESERVE_MOST static void cvm_global_ic_store(CvmVM *vm, const uint32_t *ip,
                                                 CvmDict *g, CvmValue v) {
    if (v == CVM_UNBOUND || g == NULL) return;
    CvmCodeObject *co = (CvmCodeObject *)vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    CvmGlobalICEntry *ics = ensure_global_ic(co);
    if (ics == NULL || pc >= co->code_len) return;
    CvmGlobalICEntry *e = &ics[pc];
    e->globals = g;
    e->gver = g->version;
    e->bver = (vm->builtins != NULL) ? vm->builtins->version : 0;
    e->valid = 1;
    e->cached_val = v; /* borrowed, guarded by globals ptr + both versions */
}

static __attribute__((noinline)) CvmValue cvm_load_global_lazy(CvmVM *vm, CvmValue v, CvmDict *g,
                                                      CvmValue name, CvmValue *sp,
                                                      CvmValue *locals) {
    CvmValue *rsp = vm->sp_cursor;
    CvmValue *rloc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    v = cvm_resolve_lazy_import(vm, v, g, name);
    vm->sp_cursor = rsp;
    vm->active_locals = rloc;
    return v;
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_load_global_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                  CvmValue *locals, const CvmValue *consts,
                                                  uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue name = consts[bx];
    CvmDict *g = vm->frames[vm->fp - 1].globals;
    CvmValue v = CVM_UNBOUND;
    if (g != NULL && cvm_dict_get_str(g, name, &v)) {
        if (CVM_UNLIKELY(cvm_val_is_lazy_import(v))) {
            v = cvm_load_global_lazy(vm, v, g, name, sp, locals);
            if (CVM_UNLIKELY(v == CVM_UNBOUND && vm->exc_pending)) {
                [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
            }
        } else {
            cvm_incref(v);
        }
        cvm_global_ic_store(vm, ip, g, v);
        *sp++ = v;
        CVM_DISPATCH_NEXT();
    }
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    v = cvm_load_global_slow(vm, name);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    if (CVM_UNLIKELY(v == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    /* Cache builtin hits too: validity is guarded by the globals pointer and
     * both dict versions, so a cached borrowed value stays live and correct. */
    cvm_global_ic_store(vm, ip, g, v);
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_load_global(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    const CvmCallFrame *f = &vm->frames[vm->fp - 1];
    const CvmCodeObject *co = f->code;
    const CvmGlobalICEntry *ics = co->global_ic;
    if (CVM_LIKELY(ics != NULL)) {
        uint32_t pc = (uint32_t)((ip - 1) - co->code);
        const CvmGlobalICEntry *e = &ics[pc];
        CvmDict *g = f->globals;
        if (CVM_LIKELY(e->valid &&
                       e->globals == g &&
                       e->gver == g->version &&
                       e->bver == ((vm->builtins != NULL) ? vm->builtins->version : 0))) {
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
    CvmValue v = cvm_load_name_slow(vm, sp, locals, consts[bx]);
    if (CVM_UNLIKELY(v == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_store_name(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = *--sp;
    if (CVM_UNLIKELY(!cvm_store_name_slow(vm, sp, locals, consts[bx], v) && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_load_locals(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmCallFrame *f = &vm->frames[vm->fp - 1];
    CvmValue v = (f->locals_mapping != CVM_UNBOUND)
                     ? f->locals_mapping
                     : cvm_from_obj((f->locals_dict != NULL) ? f->locals_dict : f->globals);
    cvm_incref(v);
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_build_class(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    vm->sync_return_ip = ip;
    vm->sync_return_fp = vm->fp;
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
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    *sp++ = cls;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_bind_builtin_attr_hit(CvmVM *vm, CvmValue cached_val,
                                                          CvmValue obj, bool decref_obj) {
    CvmValue res;
    if (cvm_is_obj(cached_val) && cvm_as_obj(cached_val)->kind == CVM_OBJ_METHOD_DESCR) {
        res = cvm_from_obj(cvm_bound_method_new(vm, cached_val, obj));
    } else {
        res = cached_val;
        cvm_incref(res);
    }
    if (decref_obj) {
        cvm_decref(vm, obj);
    }
    return res;
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_load_attr_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                      CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    CvmValue obj = sp[-1];
    const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    const CvmAttrPICEntry *pics = co->attr_pic;
    if (pics != NULL) {
        const CvmAttrPICEntry *e = &pics[pc];
        if (e->kind == CVM_IC_BUILTIN_ATTR) {
            uint16_t rkey = cvm_builtin_method_recv_key(obj);
            if (rkey != 0U && rkey == e->shape_id) {
                sp[-1] = cvm_bind_builtin_attr_hit(vm, e->cached_val, obj, true);
                CVM_DISPATCH_NEXT();
            }
        }
    }
    if (pics != NULL && cvm_is_obj(obj)) {
        const CvmAttrPICEntry *e = &pics[pc];
        uint8_t okind = cvm_as_obj(obj)->kind;
        if (okind == CVM_OBJ_INSTANCE) {
            CvmInstance *inst_obj = (CvmInstance *)cvm_as_obj(obj);
            if (inst_obj->type->type_version == e->type_ver) {
                if (e->kind == CVM_IC_DICT_ATTR) {
                    if (inst_obj->dict != NULL &&
                        inst_obj->dict == (CvmDict *)e->next_shape &&
                        inst_obj->dict->version == e->dict_ver) {
                        CvmValue v = e->cached_val;
                        cvm_incref(v);
                        cvm_decref(vm, obj);
                        sp[-1] = v;
                        CVM_DISPATCH_NEXT();
                    }
                } else if (e->kind == CVM_IC_PROPERTY) {
                    CvmFunc *fn = e->cached_getter;
                    if (fn == NULL) {
                        CvmProperty *prop = (CvmProperty *)cvm_as_obj(e->cached_val);
                        if (cvm_is_obj(prop->fget) && cvm_as_obj(prop->fget)->kind == CVM_OBJ_FUNC) {
                            fn = (CvmFunc *)cvm_as_obj(prop->fget);
                        }
                    }
                    if (fn != NULL) {
                        const CvmCodeObject *target = fn->code;
                        CvmValue *new_base = sp - 1; /* transfers owned sp[-1] into callee locals[0] */
                        CvmValue *new_sp = new_base + target->num_locals;
                        if (CVM_LIKELY(target->fast_call_ok &&
                                       target->num_params == 1U &&
                                       fn->defaults == NULL && fn->kwdefaults == NULL &&
                                       vm->fp < vm->max_frames &&
                                       new_sp + target->max_stack <= vm->stack_limit)) {
                            uint32_t fp = vm->fp;
                            CvmCallFrame *f = &vm->frames[fp];
                            f->ip = ip;
                            f->code = target;
                            f->locals = locals;
                            f->consts = consts;
                            f->globals = fn->globals;
                            f->locals_dict = NULL;
                            f->locals_mapping = CVM_UNBOUND;
                            f->globals_obj = fn->globals_obj;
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
                            for (CvmValue *p = new_base + 1; p < new_sp; p++) {
                                *p = CVM_UNBOUND;
                            }
                            sp = new_sp;
                            vm->sp_cursor = new_sp;
                            vm->active_locals = new_base;
                            CVM_DISPATCH_NEXT();
                        }
                    }
                } else if (inst_obj->hdr.aux == e->shape_id) {
                    if (e->kind == CVM_IC_INSTANCE_SLOT) {
                        CvmValue v = inst_obj->slots[e->slot_idx];
                        if (v != CVM_UNBOUND) {
                            cvm_incref(v);
                            cvm_decref(vm, obj);
                            sp[-1] = v;
                            CVM_DISPATCH_NEXT();
                        }
                    } else if (e->kind == CVM_IC_CLASS_ATTR) {
                        CvmValue v = e->cached_val;
                        cvm_incref(v);
                        cvm_decref(vm, obj);
                        sp[-1] = v;
                        CVM_DISPATCH_NEXT();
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
                            CvmValue *target_sp = locals + co->num_locals + cvm_frame_cells_pad(&vm->frames[vm->fp - 1]) + target_depth;
                            while (sp > target_sp) {
                                cvm_decref(vm, *--sp);
                            }
                            ip = co->code + target_ip;
                            CVM_DISPATCH_NEXT();
                        }
                    }
                }
            }
        } else if (okind == CVM_OBJ_MODULE && e->kind == CVM_IC_MODULE_ATTR) {
            CvmModule *m = (CvmModule *)cvm_as_obj(obj);
            if (m->mod_id == e->type_ver && m->dict != NULL && m->dict->version == e->dict_ver) {
                CvmValue v = e->cached_val;
                cvm_incref(v);
                cvm_decref(vm, obj);
                sp[-1] = v;
                CVM_DISPATCH_NEXT();
            }
        } else if (okind == CVM_OBJ_TYPE && e->kind == CVM_IC_TYPE_ATTR) {
            CvmType *tp = (CvmType *)cvm_as_obj(obj);
            if (tp->type_version == e->type_ver) {
                CvmValue v = e->cached_val;
                cvm_incref(v);
                cvm_decref(vm, obj);
                sp[-1] = v;
                CVM_DISPATCH_NEXT();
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
    const CvmAttrPICEntry *pics = co->attr_pic;
    if (pics != NULL) {
        const CvmAttrPICEntry *e = &pics[pc];
        if (e->kind == CVM_IC_BUILTIN_ATTR) {
            uint16_t rkey = cvm_builtin_method_recv_key(obj);
            if (rkey != 0U && rkey == e->shape_id) {
                *sp++ = cvm_bind_builtin_attr_hit(vm, e->cached_val, obj, false);
                CVM_DISPATCH_NEXT();
            }
        }
    }
    if (pics != NULL && cvm_is_obj(obj)) {
        const CvmAttrPICEntry *e = &pics[pc];
        uint8_t okind = cvm_as_obj(obj)->kind;
        if (okind == CVM_OBJ_INSTANCE) {
            CvmInstance *inst_obj = (CvmInstance *)cvm_as_obj(obj);
            if (inst_obj->type->type_version == e->type_ver) {
                if (e->kind == CVM_IC_DICT_ATTR) {
                    if (inst_obj->dict != NULL &&
                        inst_obj->dict == (CvmDict *)e->next_shape &&
                        inst_obj->dict->version == e->dict_ver) {
                        CvmValue v = e->cached_val;
                        cvm_incref(v);
                        *sp++ = v;
                        CVM_DISPATCH_NEXT();
                    }
                } else if (e->kind == CVM_IC_PROPERTY) {
                    CvmFunc *fn = e->cached_getter;
                    if (fn == NULL) {
                        CvmProperty *prop = (CvmProperty *)cvm_as_obj(e->cached_val);
                        if (cvm_is_obj(prop->fget) && cvm_as_obj(prop->fget)->kind == CVM_OBJ_FUNC) {
                            fn = (CvmFunc *)cvm_as_obj(prop->fget);
                        }
                    }
                    if (fn != NULL) {
                        const CvmCodeObject *target = fn->code;
                        CvmValue *new_base = sp;
                        CvmValue *new_sp = new_base + target->num_locals;
                        if (CVM_LIKELY(target->fast_call_ok &&
                                       target->num_params == 1U &&
                                       fn->defaults == NULL && fn->kwdefaults == NULL &&
                                       vm->fp < vm->max_frames &&
                                       new_sp + target->max_stack <= vm->stack_limit)) {
                            /* Quicken site in-place to CVM_OP_LOAD_FAST_ATTR_PROP. */
                            ((CvmCodeObject *)co)->code[pc] =
                                ((uint32_t)CVM_OP_LOAD_FAST_ATTR_PROP << 24) |
                                (inst & 0x00FFFFFFU);
                            uint32_t fp = vm->fp;
                            CvmCallFrame *f = &vm->frames[fp];
                            cvm_incref(obj); /* borrowed from locals[reg]; callee owns new_base[0] */
                            new_base[0] = obj;
                            f->ip = ip; /* already advanced past any trailing OP_NOP */
                            f->code = target;
                            f->locals = locals;
                            f->consts = consts;
                            f->globals = fn->globals;
                            f->locals_dict = NULL;
                            f->locals_mapping = CVM_UNBOUND;
                            f->globals_obj = fn->globals_obj;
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
                            for (CvmValue *p = new_base + 1; p < new_sp; p++) {
                                *p = CVM_UNBOUND;
                            }
                            sp = new_sp;
                            vm->sp_cursor = new_sp;
                            vm->active_locals = new_base;
                            CVM_DISPATCH_NEXT();
                        }
                    }
                } else if (inst_obj->hdr.aux == e->shape_id) {
                    if (e->kind == CVM_IC_CLASS_ATTR) {
                        CvmValue v = e->cached_val;
                        cvm_incref(v);
                        *sp++ = v;
                        CVM_DISPATCH_NEXT();
                    } else if (e->kind == CVM_IC_ATTR_MISS &&
                               (inst_obj->type->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) != 0) {
                        /* GUARDRAIL 4: Tier A `except AttributeError: pass` zero-unwind fast path. */
                        int32_t target_ip = -1;
                        int32_t target_depth = 0;
                        if (cvm_tier_a_check_attr_miss(vm, (CvmCodeObject *)co, pc,
                                                       vm->frames[vm->fp - 1].globals,
                                                       &target_ip, &target_depth)) {
                            CvmValue *target_sp = locals + co->num_locals + cvm_frame_cells_pad(&vm->frames[vm->fp - 1]) + target_depth;
                            while (sp > target_sp) {
                                cvm_decref(vm, *--sp);
                            }
                            ip = co->code + target_ip;
                            CVM_DISPATCH_NEXT();
                        }
                    }
                }
            }
        } else if (okind == CVM_OBJ_MODULE && e->kind == CVM_IC_MODULE_ATTR) {
            CvmModule *m = (CvmModule *)cvm_as_obj(obj);
            if (m->mod_id == e->type_ver && m->dict != NULL && m->dict->version == e->dict_ver) {
                CvmValue v = e->cached_val;
                cvm_incref(v);
                *sp++ = v;
                CVM_DISPATCH_NEXT();
            }
        } else if (okind == CVM_OBJ_TYPE && e->kind == CVM_IC_TYPE_ATTR) {
            CvmType *tp = (CvmType *)cvm_as_obj(obj);
            if (tp->type_version == e->type_ver) {
                CvmValue v = e->cached_val;
                cvm_incref(v);
                *sp++ = v;
                CVM_DISPATCH_NEXT();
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

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_load_fast_attr_prop_deopt(CvmVM *vm, const uint32_t *ip,
                                                           CvmValue *sp, CvmValue *locals,
                                                           const CvmValue *consts, uint32_t inst) {
    CvmCodeObject *co = (CvmCodeObject *)vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    uint32_t orig_inst = ((uint32_t)CVM_OP_LOAD_FAST_ATTR << 24) | (inst & 0x00FFFFFFU);
    co->code[pc] = orig_inst;
    [[clang::musttail]] return cvm_op_load_fast_attr_cold(vm, ip, sp, locals, consts, orig_inst);
}

CVM_OP_CC CvmValue cvm_op_load_fast_attr_prop(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                              CvmValue *locals, const CvmValue *consts,
                                              uint32_t inst) {
    uint8_t reg = cvm_decode_argA(inst);
    CvmValue obj = locals[reg];
    const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    if (CVM_LIKELY(cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE)) {
        CvmInstance *inst_obj = (CvmInstance *)cvm_as_obj(obj);
        const CvmAttrPICEntry *pics = co->attr_pic;
        if (CVM_LIKELY(pics != NULL)) {
            const CvmAttrPICEntry *e = &pics[pc];
            if (CVM_LIKELY(e->kind == CVM_IC_PROPERTY &&
                           inst_obj->type->type_version == e->type_ver)) {
                CvmFunc *fn = e->cached_getter;
                if (CVM_LIKELY(fn != NULL)) {
                    const CvmCodeObject *target = fn->code;
                    CvmValue *new_base = sp;
                    CvmValue *new_sp = new_base + target->num_locals;
                    if (CVM_LIKELY(target->fast_call_ok &&
                                   target->num_params == 1U &&
                                   fn->defaults == NULL && fn->kwdefaults == NULL &&
                                   vm->fp < vm->max_frames &&
                                   new_sp + target->max_stack <= vm->stack_limit)) {
                        const uint32_t *ret_ip = ip;
                        while ((*ret_ip >> 24) == CVM_OP_NOP) {
                            ret_ip++;
                        }
                        uint32_t fp = vm->fp;
                        CvmCallFrame *f = &vm->frames[fp];
                        cvm_incref(obj);
                        new_base[0] = obj;
                        f->ip = ret_ip;
                        f->code = target;
                        f->locals = locals;
                        f->consts = consts;
                        f->globals = fn->globals;
                        f->locals_dict = NULL;
                        f->locals_mapping = CVM_UNBOUND;
                        f->globals_obj = fn->globals_obj;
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
                        cvm_fill_unbound_range(new_base + 1, new_sp);
                        sp = new_sp;
                        vm->sp_cursor = new_sp;
                        vm->active_locals = new_base;
                        CVM_DISPATCH_NEXT();
                    }
                }
            }
        }
    }
    [[clang::musttail]] return cvm_op_load_fast_attr_prop_deopt(vm, ip, sp, locals, consts, inst);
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
    if (CVM_UNLIKELY(obj == CVM_UNBOUND)) {
        cvm_decref(vm, val);
        cvm_raise_unbound_local(vm, reg);
        [[clang::musttail]] return cvm_unwind_exception(vm, co->code + pc + 1, sp, locals, consts, 0U);
    }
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
        [[clang::musttail]] return cvm_unwind_exception(vm, co->code + pc + 1, sp, locals, consts, 0U);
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
            f->locals_mapping = CVM_UNBOUND;
            f->globals_obj = fn->globals_obj;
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
            vm->sp_cursor = new_sp;
            vm->active_locals = ret_slot;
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
    vm->sync_return_ip = ip;
    vm->sync_return_fp = vm->fp;
    cvm_maybe_drain_gen_fin(vm, sp, locals);
    uint8_t argc = cvm_decode_argA(inst);
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue *new_base = sp - argc - 1;
    const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    const CvmMethodPICEntry *pics = co->method_pic;
    if (CVM_LIKELY(pics != NULL)) {
        const CvmMethodPICEntry *e = &pics[pc];
        CvmValue receiver = new_base[0];
        if (e->kind == CVM_METHOD_IC_BUILTIN_DESCR) {
            uint16_t rkey = cvm_builtin_method_recv_key(receiver);
            if (CVM_LIKELY(rkey != 0U && rkey == e->shape_id)) {
                /* Quicken site in-place to CVM_OP_CALL_METHOD_PIC_BUILTIN. */
                ((CvmCodeObject *)co)->code[pc] =
                    ((uint32_t)CVM_OP_CALL_METHOD_PIC_BUILTIN << 24) | (inst & 0x00FFFFFFU);
                CvmNativeFn descr_fn = (CvmNativeFn)(uintptr_t)e->target_fn;
                CvmValue *prev_sp = vm->sp_cursor;
                CvmValue *prev_loc = vm->active_locals;
                vm->sp_cursor = sp;
                vm->active_locals = locals;
                CvmValue res = descr_fn(vm, new_base, (uint32_t)argc + 1U, NULL);
                for (uint32_t i = 0; i <= (uint32_t)argc; i++) {
                    cvm_decref(vm, new_base[i]);
                }
                vm->sp_cursor = prev_sp;
                vm->active_locals = prev_loc;
                if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
                    [[clang::musttail]] return cvm_unwind_exception(vm, ip, new_base, locals, consts, 0U);
                }
                *new_base = res;
                sp = new_base + 1;
                CVM_DISPATCH_NEXT();
            }
        } else if (e->kind == CVM_METHOD_IC_MODULE_FN) {
            if (CVM_LIKELY(cvm_is_obj(receiver) && cvm_as_obj(receiver)->kind == CVM_OBJ_MODULE)) {
                CvmModule *m = (CvmModule *)cvm_as_obj(receiver);
                if (CVM_LIKELY(m->mod_id == e->type_ver && m->dict != NULL &&
                               m->dict->version == e->dict_ver)) {
                    CvmValue target_v = e->target_fn;
                    cvm_incref(target_v);
                    CvmValue res = cvm_call_slow(vm, sp, locals, target_v, new_base + 1, argc, true);
                    cvm_decref(vm, receiver);
                    if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
                        [[clang::musttail]] return cvm_unwind_exception(vm, ip, new_base, locals, consts, 0U);
                    }
                    *new_base = res;
                    sp = new_base + 1;
                    CVM_DISPATCH_NEXT();
                }
            }
        } else if ((e->kind == CVM_METHOD_IC_FUNC || e->kind == CVM_METHOD_IC_DICT_FUNC) &&
                   cvm_is_obj(receiver) && cvm_as_obj(receiver)->kind == CVM_OBJ_INSTANCE) {
            CvmInstance *inst_obj = (CvmInstance *)cvm_as_obj(receiver);
            bool guard_ok = (e->kind == CVM_METHOD_IC_FUNC)
                                ? (inst_obj->hdr.aux == e->shape_id &&
                                   inst_obj->type->type_version == e->type_ver)
                                : (inst_obj->dict != NULL &&
                                   inst_obj->dict->version == e->dict_ver &&
                                   inst_obj->type->type_version == e->type_ver);
            if (guard_ok) {
                CvmFunc *fn = (CvmFunc *)cvm_as_obj(e->target_fn);
                const CvmCodeObject *target = (const CvmCodeObject *)(uintptr_t)e->extra_ver;
                if (CVM_UNLIKELY(target == NULL)) {
                    target = fn->code;
                }
                uint16_t total_args = (uint16_t)(argc + 1U);
                uint32_t ndef = (fn->defaults != NULL) ? fn->defaults->len : 0U;
                if (target->fast_call_ok &&
                    fn->kwdefaults == NULL &&
                    total_args <= target->num_params &&
                    (uint32_t)total_args + ndef >= target->num_params &&
                    vm->fp < vm->max_frames &&
                    new_base + target->num_locals + target->max_stack <= vm->stack_limit) {
                    uint32_t fp = vm->fp;
                    CvmCallFrame *f = &vm->frames[fp];
                    if (total_args < target->num_params) {
                        uint32_t req = target->num_params - ndef;
                        for (uint32_t i = total_args; i < target->num_params; i++) {
                            CvmValue dv = fn->defaults->items[i - req];
                            cvm_incref(dv);
                            new_base[i] = dv;
                        }
                    }
                    f->ip = ip;
                    f->code = target;
                    f->locals = locals;
                    f->consts = consts;
                    f->globals = fn->globals;
                    f->locals_dict = NULL;
                    f->locals_mapping = CVM_UNBOUND;
                    f->globals_obj = fn->globals_obj;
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
                    for (CvmValue *p = new_base + target->num_params; p < new_sp; p++) {
                        *p = CVM_UNBOUND;
                    }
                    sp = new_sp;
                    vm->sp_cursor = new_sp;
                    vm->active_locals = new_base;
                    CVM_DISPATCH_NEXT();
                }
            }
        } else if (e->kind == CVM_METHOD_IC_SUPER &&
                   cvm_is_obj(receiver) && cvm_as_obj(receiver)->kind == CVM_OBJ_SUPER) {
            CvmSuper *sup = (CvmSuper *)cvm_as_obj(receiver);
            if (CVM_LIKELY(sup->obj_type != NULL && sup->this_class != NULL &&
                           sup->obj != cvm_from_obj(sup->obj_type) &&
                           sup->obj_type->type_version == e->type_ver &&
                           sup->this_class->type_version == e->extra_ver)) {
                CvmFunc *fn = (CvmFunc *)cvm_as_obj(e->target_fn);
                const CvmCodeObject *target = fn->code;
                uint16_t total_args = (uint16_t)(argc + 1U);
                uint32_t ndef = (fn->defaults != NULL) ? fn->defaults->len : 0U;
                CvmValue self_obj = sup->obj;
                cvm_incref(self_obj);
                cvm_decref(vm, receiver);
                new_base[0] = self_obj;
                if (target->fast_call_ok &&
                    fn->kwdefaults == NULL &&
                    total_args <= target->num_params &&
                    (uint32_t)total_args + ndef >= target->num_params &&
                    vm->fp < vm->max_frames &&
                    new_base + target->num_locals + target->max_stack <= vm->stack_limit) {
                    uint32_t fp = vm->fp;
                    CvmCallFrame *f = &vm->frames[fp];
                    if (total_args < target->num_params) {
                        uint32_t req = target->num_params - ndef;
                        for (uint32_t i = total_args; i < target->num_params; i++) {
                            CvmValue dv = fn->defaults->items[i - req];
                            cvm_incref(dv);
                            new_base[i] = dv;
                        }
                    }
                    f->ip = ip;
                    f->code = target;
                    f->locals = locals;
                    f->consts = consts;
                    f->globals = fn->globals;
                    f->locals_dict = NULL;
                    f->locals_mapping = CVM_UNBOUND;
                    f->globals_obj = fn->globals_obj;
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
                    for (CvmValue *p = new_base + target->num_params; p < new_sp; p++) {
                        *p = CVM_UNBOUND;
                    }
                    sp = new_sp;
                    vm->sp_cursor = new_sp;
                    vm->active_locals = new_base;
                    CVM_DISPATCH_NEXT();
                }
                CvmValue *prev_sp = vm->sp_cursor;
                CvmValue *prev_loc = vm->active_locals;
                vm->sp_cursor = sp;
                vm->active_locals = locals;
                CvmValue res = cvm_call_func_ex(vm, fn, new_base, total_args, NULL, NULL);
                for (uint32_t i = 0; i <= (uint32_t)argc; i++) {
                    cvm_decref(vm, new_base[i]);
                }
                vm->sp_cursor = prev_sp;
                vm->active_locals = prev_loc;
                if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
                    [[clang::musttail]] return cvm_unwind_exception(vm, ip, new_base, locals, consts, 0U);
                }
                *new_base = res;
                sp = new_base + 1;
                CVM_DISPATCH_NEXT();
            }
        } else if (e->kind == CVM_METHOD_IC_SUPER_DESCR &&
                   cvm_is_obj(receiver) && cvm_as_obj(receiver)->kind == CVM_OBJ_SUPER) {
            CvmSuper *sup = (CvmSuper *)cvm_as_obj(receiver);
            if (CVM_LIKELY(sup->obj_type != NULL && sup->this_class != NULL &&
                           sup->obj != cvm_from_obj(sup->obj_type) &&
                           sup->obj_type->type_version == e->type_ver &&
                           sup->this_class->type_version == e->extra_ver)) {
                CvmValue self_obj = sup->obj;
                cvm_incref(self_obj);
                cvm_decref(vm, receiver);
                new_base[0] = self_obj;
                CvmNativeFn descr_fn = (CvmNativeFn)(uintptr_t)e->target_fn;
                CvmValue *prev_sp = vm->sp_cursor;
                CvmValue *prev_loc = vm->active_locals;
                vm->sp_cursor = sp;
                vm->active_locals = locals;
                CvmValue res = descr_fn(vm, new_base, (uint32_t)argc + 1U, NULL);
                for (uint32_t i = 0; i <= (uint32_t)argc; i++) {
                    cvm_decref(vm, new_base[i]);
                }
                vm->sp_cursor = prev_sp;
                vm->active_locals = prev_loc;
                if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
                    [[clang::musttail]] return cvm_unwind_exception(vm, ip, new_base, locals, consts, 0U);
                }
                *new_base = res;
                sp = new_base + 1;
                CVM_DISPATCH_NEXT();
            }
        } else if (e->kind == CVM_METHOD_IC_SUPER_CALLABLE &&
                   cvm_is_obj(receiver) && cvm_as_obj(receiver)->kind == CVM_OBJ_SUPER) {
            CvmSuper *sup = (CvmSuper *)cvm_as_obj(receiver);
            bool is_class_bound = (sup->obj == cvm_from_obj(sup->obj_type));
            if (CVM_LIKELY(sup->obj_type != NULL && sup->this_class != NULL &&
                           (is_class_bound ? 1U : 0U) == e->shape_id &&
                           sup->obj_type->type_version == e->type_ver &&
                           sup->this_class->type_version == e->extra_ver)) {
                CvmValue target_v = e->target_fn;
                CvmValue *prev_sp = vm->sp_cursor;
                CvmValue *prev_loc = vm->active_locals;
                vm->sp_cursor = sp;
                vm->active_locals = locals;
                CvmValue res;
                if (cvm_is_obj(target_v) && cvm_as_obj(target_v)->kind == CVM_OBJ_BUILTIN_FN) {
                    CvmNativeFn bfn = ((CvmBuiltinFn *)cvm_as_obj(target_v))->fn;
                    res = bfn(vm, new_base + 1, argc, NULL);
                } else if (cvm_is_obj(target_v) && cvm_as_obj(target_v)->kind == CVM_OBJ_METHOD_DESCR) {
                    CvmNativeFn dfn = ((CvmMethodDescr *)cvm_as_obj(target_v))->fn;
                    res = dfn(vm, new_base + 1, argc, NULL);
                } else {
                    cvm_incref(target_v);
                    res = cvm_call_value(vm, target_v, new_base + 1, argc, NULL);
                    cvm_decref(vm, target_v);
                }
                for (uint32_t i = 0; i <= (uint32_t)argc; i++) {
                    cvm_decref(vm, new_base[i]);
                }
                vm->sp_cursor = prev_sp;
                vm->active_locals = prev_loc;
                if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
                    [[clang::musttail]] return cvm_unwind_exception(vm, ip, new_base, locals, consts, 0U);
                }
                *new_base = res;
                sp = new_base + 1;
                CVM_DISPATCH_NEXT();
            }
        }
    }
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
                const CvmCodeObject *target = (const CvmCodeObject *)(uintptr_t)e->extra_ver;
                if (CVM_UNLIKELY(target == NULL)) {
                    target = fn->code;
                }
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
                    f->locals_mapping = CVM_UNBOUND;
                    f->globals_obj = fn->globals_obj;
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
                    cvm_fill_unbound_range(sp, new_sp);
                    sp = new_sp;
                    vm->sp_cursor = new_sp;
                    vm->active_locals = new_base;
                    CVM_DISPATCH_NEXT();
                }
            }
        }
    }

    [[clang::musttail]] return cvm_op_call_method_pic_cold(vm, ip, sp, locals, consts, inst);
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_call_method_pic_builtin_deopt(CvmVM *vm, const uint32_t *ip,
                                                               CvmValue *sp, CvmValue *locals,
                                                               const CvmValue *consts,
                                                               uint32_t inst) {
    CvmCodeObject *co = (CvmCodeObject *)vm->frames[vm->fp - 1].code;
    uint32_t pc = (uint32_t)((ip - 1) - co->code);
    uint32_t orig_inst = ((uint32_t)CVM_OP_CALL_METHOD_PIC << 24) | (inst & 0x00FFFFFFU);
    co->code[pc] = orig_inst;
    [[clang::musttail]] return cvm_op_call_method_pic_cold(vm, ip, sp, locals, consts, orig_inst);
}

CVM_PRESERVE_MOST static CvmValue cvm_call_builtin_descr_direct(CvmVM *vm, CvmValue *sp,
                                                                CvmValue *locals,
                                                                CvmValue *new_base,
                                                                uint8_t argc,
                                                                CvmNativeFn descr_fn) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue res = descr_fn(vm, new_base, (uint32_t)argc + 1U, NULL);
    for (uint32_t i = 0; i <= (uint32_t)argc; i++) {
        cvm_decref(vm, new_base[i]);
    }
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return res;
}

CVM_OP_CC CvmValue cvm_op_call_method_pic_builtin(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                  CvmValue *locals, const CvmValue *consts,
                                                  uint32_t inst) {
    uint8_t argc = cvm_decode_argA(inst);
    CvmValue *new_base = sp - argc - 1;
    const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
    const CvmMethodPICEntry *pics = co->method_pic;
    if (CVM_LIKELY(pics != NULL)) {
        uint32_t pc = (uint32_t)((ip - 1) - co->code);
        const CvmMethodPICEntry *e = &pics[pc];
        uint16_t rkey = cvm_builtin_method_recv_key(new_base[0]);
        if (CVM_LIKELY(e->kind == CVM_METHOD_IC_BUILTIN_DESCR &&
                       rkey != 0U && rkey == e->shape_id)) {
            CvmNativeFn descr_fn = (CvmNativeFn)(uintptr_t)e->target_fn;
            CvmValue res = cvm_call_builtin_descr_direct(vm, sp, locals, new_base, argc, descr_fn);
            if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
                [[clang::musttail]] return cvm_unwind_exception(vm, ip, new_base, locals, consts, 0U);
            }
            *new_base = res;
            sp = new_base + 1;
            CVM_DISPATCH_NEXT();
        }
    }
    [[clang::musttail]] return cvm_op_call_method_pic_builtin_deopt(vm, ip, sp, locals, consts, inst);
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

#if defined(__clang__) && !defined(__SANITIZE_ADDRESS__)
#if !__has_feature(address_sanitizer)
typedef CvmValue (*CvmBinOpSlowFn)(CvmVM *vm, CvmValue a, CvmValue b) __attribute__((preserve_most));
#else
typedef CvmValue (*CvmBinOpSlowFn)(CvmVM *vm, CvmValue a, CvmValue b);
#endif
#else
typedef CvmValue (*CvmBinOpSlowFn)(CvmVM *vm, CvmValue a, CvmValue b);
#endif

CVM_COLD_HELPER static CvmValue cvm_call_binop_slow(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                    CvmBinOpSlowFn fn, CvmValue a, CvmValue b) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue r = fn(vm, a, b);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return r;
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_binary_add_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                 CvmValue *locals, const CvmValue *consts,
                                                 uint32_t inst) {
    (void)inst;
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    CvmValue r = cvm_call_binop_slow(vm, sp - 1, locals, cvm_add_slow, a, b);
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
    CvmValue r = cvm_call_binop_slow(vm, sp - 1, locals, cvm_sub_slow, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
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
    CvmValue r = cvm_call_binop_slow(vm, sp - 1, locals, cvm_mul_slow, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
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
    CvmValue r = cvm_call_binop_slow(vm, sp - 1, locals, cvm_lshift_slow, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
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
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue r = cvm_neg_slow(vm, a);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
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
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue r = cvm_pos_slow(vm, a);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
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
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue r = cvm_invert_slow(vm, a);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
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
    CvmValue r = cvm_call_binop_slow(vm, sp - 1, locals, cvm_truediv_slow, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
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
    CvmValue r = cvm_call_binop_slow(vm, sp - 1, locals, cvm_floordiv_slow, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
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
    CvmValue r = cvm_call_binop_slow(vm, sp - 1, locals, cvm_mod_slow, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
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
    CvmValue r = cvm_call_binop_slow(vm, sp - 1, locals, cvm_pow_slow, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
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
    CvmValue r = cvm_call_binop_slow(vm, sp - 1, locals, cvm_rshift_slow, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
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
    CvmValue r = cvm_call_binop_slow(vm, sp - 1, locals, cvm_and_slow, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_ior_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    CvmType *ta = cvm_val_type(vm, a);
    if (ta != NULL) {
        CvmValue k = cvm_string_new(vm, "__ior__", 7);
        CvmValue fn = cvm_type_lookup_mro(ta, k);
        cvm_decref(vm, k);
        if (fn != CVM_UNBOUND) {
            CvmValue r = cvm_call_type_dunder(vm, a, fn, &b, 1);
            if (r == CVM_UNBOUND && vm->exc_pending) {
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                return CVM_UNBOUND;
            }
            if (r != CVM_NOT_IMPL) {
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                return r;
            }
            cvm_decref(vm, r);
        }
    }
    return cvm_or_slow(vm, a, b);
}

CVM_OP_CC CvmValue cvm_op_binary_or(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                          CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        sp[-1] = cvm_from_smi(cvm_as_smi(a) | cvm_as_smi(b));
        CVM_DISPATCH_NEXT();
    }
    CvmValue r;
    if (CVM_UNLIKELY(cvm_decode_argA(inst) != 0)) {
        r = cvm_call_binop_slow(vm, sp - 1, locals, cvm_ior_slow, a, b);
    } else {
        r = cvm_call_binop_slow(vm, sp - 1, locals, cvm_or_slow, a, b);
    }
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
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
    CvmValue r = cvm_call_binop_slow(vm, sp - 1, locals, cvm_xor_slow, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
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
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    bool t = cvm_val_truthy_full(vm, a);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    cvm_decref(vm, a);
    if (CVM_UNLIKELY(vm->exc_pending)) {
        return cvm_unwind_all(vm, sp - 1, locals);
    }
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
    CvmValue r = cvm_compare_slow_at(vm, sp - 1, locals, a, b, CVM_CMP_LT);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

static inline bool cvm_try_smi_tuple_cmp(const CvmTuple *ta, const CvmTuple *tb, int *out_cmp) {
    uint32_t la = ta->len;
    uint32_t lb = tb->len;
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

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_compare_op_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                 CvmValue *locals, const CvmValue *consts,
                                                 uint32_t inst) {
    uint8_t cmp_op = cvm_decode_argA(inst);
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    sp--;
    if (cmp_op == CVM_CMP_IS || cmp_op == CVM_CMP_IS_NOT) {
        bool eq = (a == b);
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        sp[-1] = cvm_from_bool(cmp_op == CVM_CMP_IS ? eq : !eq);
        CVM_DISPATCH_NEXT();
    }
    if (cmp_op == CVM_CMP_IN || cmp_op == CVM_CMP_NOT_IN) {
        if (cvm_is_obj(b)) {
            CvmObjHeader *hb = cvm_as_obj(b);
            if (hb->kind == CVM_OBJ_DICT) {
                if (dict_key_unhashable(a)) {
                    cvm_decref(vm, a);
                    cvm_decref(vm, b);
                    cvm_set_exception(vm, "TypeError", "unhashable type");
                    [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
                }
                CvmValue dummy = CVM_UNBOUND;
                bool found = (cvm_is_sstr(a) || (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_STRING))
                                 ? cvm_dict_get_str((CvmDict *)hb, a, &dummy)
                                 : cvm_dict_get((CvmDict *)hb, a, &dummy);
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                sp[-1] = cvm_from_bool(cmp_op == CVM_CMP_IN ? found : !found);
                CVM_DISPATCH_NEXT();
            }
            if (hb->kind == CVM_OBJ_SET || hb->kind == CVM_OBJ_FROZENSET) {
                bool found = cvm_set_contains((const CvmSet *)hb, a);
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                sp[-1] = cvm_from_bool(cmp_op == CVM_CMP_IN ? found : !found);
                CVM_DISPATCH_NEXT();
            }
            if (hb->kind == CVM_OBJ_INSTANCE) {
                const CvmInstance *ib = (const CvmInstance *)hb;
                CvmValue cf = ib->type->cached_contains_fn;
                if (cf != CVM_UNBOUND && cf != CVM_NONE) {
                    CvmValue *prev_sp = vm->sp_cursor;
                    CvmValue *prev_loc = vm->active_locals;
                    vm->sp_cursor = sp - 1;
                    vm->active_locals = locals;
                    CvmValue cargs[2] = { b, a };
                    CvmValue cr = cvm_call_value(vm, cf, cargs, 2, NULL);
                    vm->sp_cursor = prev_sp;
                    vm->active_locals = prev_loc;
                    cvm_decref(vm, a);
                    cvm_decref(vm, b);
                    if (CVM_UNLIKELY(cr == CVM_UNBOUND && vm->exc_pending)) {
                        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
                    }
                    bool found = cvm_val_truthy(cr);
                    cvm_decref(vm, cr);
                    sp[-1] = cvm_from_bool(cmp_op == CVM_CMP_IN ? found : !found);
                    CVM_DISPATCH_NEXT();
                }
            }
        }
    }
    if (cvm_is_obj(a) && cvm_is_obj(b) && cmp_op <= CVM_CMP_GTE) {
        const CvmObjHeader *ha = cvm_as_obj(a);
        const CvmObjHeader *hb = cvm_as_obj(b);
        if (ha->kind == CVM_OBJ_TUPLE && hb->kind == CVM_OBJ_TUPLE) {
            int ord = 0;
            if (cvm_try_smi_tuple_cmp((const CvmTuple *)ha, (const CvmTuple *)hb, &ord)) {
                bool res = cvm_cmp_result_from_order(ord, cmp_op);
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                sp[-1] = cvm_from_bool(res);
                CVM_DISPATCH_NEXT();
            }
            if (cmp_op == CVM_CMP_EQ || cmp_op == CVM_CMP_NEQ) {
                bool eq = cvm_val_equal_fast_or_vm(vm, a, b);
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                sp[-1] = cvm_from_bool(cmp_op == CVM_CMP_EQ ? eq : !eq);
                CVM_DISPATCH_NEXT();
            }
            CvmValue *prev_sp = vm->sp_cursor;
            CvmValue *prev_loc = vm->active_locals;
            vm->sp_cursor = sp - 1;
            vm->active_locals = locals;
            bool err = false;
            ord = cvm_tuple_richcmp(vm, (const CvmTuple *)ha, (const CvmTuple *)hb, &err);
            vm->sp_cursor = prev_sp;
            vm->active_locals = prev_loc;
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            if (CVM_UNLIKELY(err)) {
                [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
            }
            sp[-1] = cvm_from_bool(cvm_cmp_result_from_order(ord, cmp_op));
            CVM_DISPATCH_NEXT();
        }
    }
    CvmValue r = cvm_compare_slow_at(vm, sp - 1, locals, a, b, cmp_op);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

static inline bool cvm_obj_ne_none_fast(const CvmObjHeader *h) {
    if (h->kind == CVM_OBJ_INSTANCE) {
        const CvmType *tp = ((const CvmInstance *)h)->type;
        return tp->cached_eq_fn == CVM_NONE && tp->cached_ne_fn == CVM_NONE;
    }
    return h->kind != CVM_OBJ_GO_PROXY;
}

CVM_OP_CC CvmValue cvm_op_compare_op(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                           CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t cmp_op = cvm_decode_argA(inst);
    CvmValue b = sp[-1];
    CvmValue a = sp[-2];
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b) && cmp_op <= CVM_CMP_GTE)) {
        sp--;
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
    if (cmp_op == CVM_CMP_IS || cmp_op == CVM_CMP_IS_NOT) {
        bool a_obj = cvm_is_obj(a);
        bool b_obj = cvm_is_obj(b);
        if (!a_obj && !b_obj) {
            sp--;
            bool eq = (a == b);
            sp[-1] = cvm_from_bool(cmp_op == CVM_CMP_IS ? eq : !eq);
            CVM_DISPATCH_NEXT();
        }
        if (a_obj != b_obj) {
            CvmObjHeader *h = a_obj ? cvm_as_obj(a) : cvm_as_obj(b);
            uint32_t rc = h->refcnt;
            if (CVM_LIKELY((rc & CVM_OBJ_IMMORTAL) != 0 || rc > 1U)) {
                if ((rc & CVM_OBJ_IMMORTAL) == 0) {
                    h->refcnt = rc - 1U;
                }
                sp--;
                sp[-1] = cvm_from_bool(cmp_op == CVM_CMP_IS_NOT);
                CVM_DISPATCH_NEXT();
            }
        }
    } else if (cmp_op == CVM_CMP_EQ || cmp_op == CVM_CMP_NEQ) {
        if (!cvm_is_obj(a) && !cvm_is_obj(b)) {
            if (a == b) {
                sp--;
                sp[-1] = cvm_from_bool(cmp_op == CVM_CMP_EQ);
                CVM_DISPATCH_NEXT();
            }
            if ((cvm_is_smi(a) && cvm_is_smi(b)) ||
                cvm_is_sstr(a) || cvm_is_sstr(b) ||
                a == CVM_NONE || b == CVM_NONE ||
                (cvm_is_imm(a) && cvm_is_imm(b))) {
                sp--;
                sp[-1] = cvm_from_bool(cmp_op == CVM_CMP_NEQ);
                CVM_DISPATCH_NEXT();
            }
        } else if ((b == CVM_NONE && cvm_is_obj(a)) || (a == CVM_NONE && cvm_is_obj(b))) {
            CvmObjHeader *h = cvm_is_obj(a) ? cvm_as_obj(a) : cvm_as_obj(b);
            uint32_t rc = h->refcnt;
            if (CVM_LIKELY(cvm_obj_ne_none_fast(h) &&
                           ((rc & CVM_OBJ_IMMORTAL) != 0 || rc > 1U))) {
                if ((rc & CVM_OBJ_IMMORTAL) == 0) {
                    h->refcnt = rc - 1U;
                }
                sp--;
                sp[-1] = cvm_from_bool(cmp_op == CVM_CMP_NEQ);
                CVM_DISPATCH_NEXT();
            }
        }
    }
    [[clang::musttail]] return cvm_op_compare_op_cold(vm, ip, sp, locals, consts, inst);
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
    if (cmp_op == CVM_CMP_IN || cmp_op == CVM_CMP_NOT_IN) {
        if (cvm_is_obj(b)) {
            CvmObjHeader *hb = cvm_as_obj(b);
            if (hb->kind == CVM_OBJ_DICT) {
                if (dict_key_unhashable(a)) {
                    cvm_decref(vm, a);
                    cvm_decref(vm, b);
                    cvm_set_exception(vm, "TypeError", "unhashable type");
                    [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
                }
                CvmValue dummy = CVM_UNBOUND;
                bool found = (cvm_is_sstr(a) || (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_STRING))
                                 ? cvm_dict_get_str((CvmDict *)hb, a, &dummy)
                                 : cvm_dict_get((CvmDict *)hb, a, &dummy);
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                bool take = (cmp_op == CVM_CMP_IN) ? found : !found;
                if (!take) {
                    ip = vm->frames[vm->fp - 1].code->code + target;
                } else if ((*ip >> 24) == CVM_OP_NOP) {
                    ip++;
                }
                CVM_DISPATCH_NEXT();
            }
            if (hb->kind == CVM_OBJ_SET || hb->kind == CVM_OBJ_FROZENSET) {
                bool found = cvm_set_contains((const CvmSet *)hb, a);
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                bool take = (cmp_op == CVM_CMP_IN) ? found : !found;
                if (!take) {
                    ip = vm->frames[vm->fp - 1].code->code + target;
                } else if ((*ip >> 24) == CVM_OP_NOP) {
                    ip++;
                }
                CVM_DISPATCH_NEXT();
            }
            if (hb->kind == CVM_OBJ_INSTANCE) {
                const CvmInstance *ib = (const CvmInstance *)hb;
                CvmValue cf = ib->type->cached_contains_fn;
                if (cf != CVM_UNBOUND && cf != CVM_NONE) {
                    CvmValue *prev_sp = vm->sp_cursor;
                    CvmValue *prev_loc = vm->active_locals;
                    vm->sp_cursor = sp;
                    vm->active_locals = locals;
                    CvmValue cargs[2] = { b, a };
                    CvmValue cr = cvm_call_value(vm, cf, cargs, 2, NULL);
                    vm->sp_cursor = prev_sp;
                    vm->active_locals = prev_loc;
                    cvm_decref(vm, a);
                    cvm_decref(vm, b);
                    if (CVM_UNLIKELY(cr == CVM_UNBOUND && vm->exc_pending)) {
                        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
                    }
                    bool found = cvm_val_truthy(cr);
                    cvm_decref(vm, cr);
                    bool take = (cmp_op == CVM_CMP_IN) ? found : !found;
                    if (!take) {
                        ip = vm->frames[vm->fp - 1].code->code + target;
                    } else if ((*ip >> 24) == CVM_OP_NOP) {
                        ip++;
                    }
                    CVM_DISPATCH_NEXT();
                }
            }
        }
    }
    if (cvm_is_obj(a) && cvm_is_obj(b) && cmp_op <= CVM_CMP_GTE) {
        const CvmObjHeader *ha = cvm_as_obj(a);
        const CvmObjHeader *hb = cvm_as_obj(b);
        if (ha->kind == CVM_OBJ_TUPLE && hb->kind == CVM_OBJ_TUPLE) {
            bool take;
            if (cmp_op == CVM_CMP_EQ || cmp_op == CVM_CMP_NEQ) {
                bool eq = cvm_val_equal_fast_or_vm(vm, a, b);
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                take = (cmp_op == CVM_CMP_EQ) ? eq : !eq;
            } else {
                CvmValue *prev_sp = vm->sp_cursor;
                CvmValue *prev_loc = vm->active_locals;
                vm->sp_cursor = sp;
                vm->active_locals = locals;
                bool err = false;
                int ord = cvm_tuple_richcmp(vm, (const CvmTuple *)ha, (const CvmTuple *)hb, &err);
                vm->sp_cursor = prev_sp;
                vm->active_locals = prev_loc;
                cvm_decref(vm, a);
                cvm_decref(vm, b);
                if (CVM_UNLIKELY(err)) {
                    [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
                }
                take = cvm_cmp_result_from_order(ord, cmp_op);
            }
            if (!take) {
                ip = vm->frames[vm->fp - 1].code->code + target;
            } else if ((*ip >> 24) == CVM_OP_NOP) {
                ip++;
            }
            CVM_DISPATCH_NEXT();
        }
    }
    CvmValue cv = cvm_compare_slow_at(vm, sp, locals, a, b, cmp_op);
    if (CVM_UNLIKELY(cv == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    bool take;
    if (CVM_LIKELY(cv == CVM_TRUE || cv == CVM_FALSE)) {
        take = (cv == CVM_TRUE);
    } else {
        take = cvm_cmp_val_truthy_decref(vm, sp, locals, cv);
        if (CVM_UNLIKELY(vm->exc_pending)) {
            [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
        }
    }
    if (!take) {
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
    if (cmp_op == CVM_CMP_IS || cmp_op == CVM_CMP_IS_NOT) {
        bool a_ok = !cvm_is_obj(a) ||
                    (cvm_as_obj(a)->refcnt & CVM_OBJ_IMMORTAL) != 0 ||
                    cvm_as_obj(a)->refcnt > 1U;
        bool b_ok = !cvm_is_obj(b) ||
                    (cvm_as_obj(b)->refcnt & CVM_OBJ_IMMORTAL) != 0 ||
                    cvm_as_obj(b)->refcnt > 1U;
        if (CVM_LIKELY(a_ok && b_ok && (a != b || !cvm_is_obj(a) ||
                                        (cvm_as_obj(a)->refcnt & CVM_OBJ_IMMORTAL) != 0 ||
                                        cvm_as_obj(a)->refcnt > 2U))) {
            sp -= 2;
            if (cvm_is_obj(a) && (cvm_as_obj(a)->refcnt & CVM_OBJ_IMMORTAL) == 0) {
                cvm_as_obj(a)->refcnt--;
            }
            if (cvm_is_obj(b) && (cvm_as_obj(b)->refcnt & CVM_OBJ_IMMORTAL) == 0) {
                cvm_as_obj(b)->refcnt--;
            }
            bool res = (cmp_op == CVM_CMP_IS) ? (a == b) : (a != b);
            if (!res) {
                ip = vm->frames[vm->fp - 1].code->code + target;
            } else if ((*ip >> 24) == CVM_OP_NOP) {
                ip++;
            }
            CVM_DISPATCH_NEXT();
        }
    } else if ((cmp_op == CVM_CMP_EQ || cmp_op == CVM_CMP_NEQ) &&
               !cvm_is_obj(a) && !cvm_is_obj(b)) {
        bool decided = false;
        bool res = false;
        if (a == b) {
            decided = true;
            res = (cmp_op == CVM_CMP_EQ);
        } else if ((cvm_is_smi(a) && cvm_is_smi(b)) ||
                   cvm_is_sstr(a) || cvm_is_sstr(b) ||
                   a == CVM_NONE || b == CVM_NONE ||
                   (cvm_is_imm(a) && cvm_is_imm(b))) {
            decided = true;
            res = (cmp_op == CVM_CMP_NEQ);
        }
        if (decided) {
            sp -= 2;
            if (!res) {
                ip = vm->frames[vm->fp - 1].code->code + target;
            } else if ((*ip >> 24) == CVM_OP_NOP) {
                ip++;
            }
            CVM_DISPATCH_NEXT();
        }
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
                          ((ha->flags & (CVM_FLAG_GC_TRACKED | CVM_FLAG_HAS_OBJ_ITEMS)) == 0 &&
                           cvm_hdr_size_cls(ha) < CVM_SLAB_NUM_CLASSES && ha != hb);
            bool b_fast = ((rcb & CVM_OBJ_IMMORTAL) != 0) || rcb > 1U ||
                          ((hb->flags & (CVM_FLAG_GC_TRACKED | CVM_FLAG_HAS_OBJ_ITEMS)) == 0 &&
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
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    cvm_handle_eval_breaker(vm);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    uint16_t target = cvm_decode_argBx(inst);
    ip = vm->frames[vm->fp - 1].code->code + target;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_jump(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                     CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    const uint32_t *target_ip = vm->frames[vm->fp - 1].code->code + target;
    if (target_ip < ip) {
        if (CVM_UNLIKELY(__atomic_load_n(&vm->eval_breaker, __ATOMIC_RELAXED) != 0)) {
            [[clang::musttail]] return cvm_op_jump_breaker_cold(vm, ip, sp, locals, consts, inst);
        }
    }
    ip = target_ip;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static bool cvm_val_truthy_vm(CvmVM *vm, CvmValue v) {
    if (cvm_is_obj(v)) {
        uint8_t k = cvm_as_obj(v)->kind;
        if (k == CVM_OBJ_GO_PROXY) {
            return cvm_proxy_bool(vm, (CvmGoProxy *)cvm_as_obj(v));
        }
        if (k == CVM_OBJ_WEAKREF) {
            CvmWeakRef *wr = (CvmWeakRef *)cvm_as_obj(v);
            if (!wr->is_proxy) return true;
            if (wr->referent == CVM_UNBOUND) {
                cvm_set_exception(vm, "ReferenceError", "weakly-referenced object no longer exists");
                return false;
            }
            return cvm_val_truthy_vm(vm, wr->referent);
        }
        if (k == CVM_OBJ_INSTANCE) {
            CvmInstance *inst = (CvmInstance *)cvm_as_obj(v);
            CvmValue bf = inst->type->cached_bool_fn;
            if (bf == CVM_NONE) {
                CvmValue kb = cvm_string_new(vm, "__bool__", 8);
                bf = cvm_type_lookup_mro(inst->type, kb);
                cvm_decref(vm, kb);
            }
            if (bf != CVM_UNBOUND) {
                CvmValue r = cvm_call_type_dunder(vm, v, bf, NULL, 0);
                if (r == CVM_UNBOUND && vm->exc_pending) return false;
                bool t = (r == CVM_TRUE);
                cvm_decref(vm, r);
                return t;
            }
            CvmValue lf = inst->type->cached_len_fn;
            if (lf == CVM_NONE) {
                CvmValue kl = cvm_string_new(vm, "__len__", 7);
                lf = cvm_type_lookup_mro(inst->type, kl);
                cvm_decref(vm, kl);
            }
            if (lf != CVM_UNBOUND) {
                CvmValue r = cvm_call_type_dunder(vm, v, lf, NULL, 0);
                if (r == CVM_UNBOUND && vm->exc_pending) return false;
                int64_t n = 0;
                cvm_val_as_i64(r, &n);
                cvm_decref(vm, r);
                return n != 0;
            }
            if (inst->base_val != CVM_UNBOUND) {
                return cvm_val_truthy_vm(vm, inst->base_val);
            }
            return true;
        }
    }
    return cvm_val_truthy(v);
}

bool cvm_val_truthy_full(CvmVM *vm, CvmValue v) {
    return cvm_val_truthy_vm(vm, v);
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_jump_if_false_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                    CvmValue *locals, const CvmValue *consts,
                                                    uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue v = *--sp;
    CvmValue *prev_sp = vm->sp_cursor;
    vm->sp_cursor = sp;
    bool truth = cvm_val_truthy_vm(vm, v);
    vm->sp_cursor = prev_sp;
    cvm_decref(vm, v);
    if (CVM_UNLIKELY(vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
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
    CvmValue *prev_sp = vm->sp_cursor;
    vm->sp_cursor = sp;
    bool truth = cvm_val_truthy_vm(vm, v);
    vm->sp_cursor = prev_sp;
    cvm_decref(vm, v);
    if (CVM_UNLIKELY(vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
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
        /* 2-tuple (48 B) fits slab class 2; 3-tuple (56 B) needs class 3 (64 B). */
        const uint8_t cls = (n == 2U) ? 2U : 3U;
        void *raw = vm->alloc.freelist[cls];
        if (CVM_LIKELY(raw != NULL)) {
            vm->alloc.freelist[cls] = *(void **)raw;
            vm->alloc.live_objects++;
            vm->alloc.live_bytes += (cls == 2U) ? 48U : 64U;
            CvmGCHead *gc = (CvmGCHead *)raw;
            CvmTuple *t = (CvmTuple *)cvm_gc_to_obj(gc);
            CvmValue *base = sp - n;
            CvmValue v0 = base[0];
            CvmValue v1 = base[1];
            t->items[0] = v0;
            t->items[1] = v1;
            bool has_obj = ((v0 & CVM_TAG_MASK) == CVM_TAG_OBJ) ||
                           ((v1 & CVM_TAG_MASK) == CVM_TAG_OBJ);
            bool needs_gc = (has_obj && (!cvm_value_is_gc_leaf(v0) || !cvm_value_is_gc_leaf(v1)));
            if (n == 3U) {
                CvmValue v2 = base[2];
                t->items[2] = v2;
                has_obj = has_obj || ((v2 & CVM_TAG_MASK) == CVM_TAG_OBJ);
                needs_gc = needs_gc || (has_obj && !cvm_value_is_gc_leaf(v2));
            }
            t->len = n;
            if (CVM_LIKELY(!needs_gc)) {
                cvm_hdr_init(&t->hdr, CVM_OBJ_TUPLE,
                             has_obj ? (uint8_t)CVM_FLAG_HAS_OBJ_ITEMS : 0U, cls, 0U);
            } else {
                CvmGCHead *head = &vm->gc.gens[0].head;
                CvmGCHead *tail = (CvmGCHead *)(head->gc_prev_gen & ~(uintptr_t)3U);
                gc->gc_next = head;
                gc->gc_prev_gen = (uintptr_t)tail & ~(uintptr_t)3U;
                tail->gc_next = gc;
                head->gc_prev_gen = (uintptr_t)gc & ~(uintptr_t)3U;
                vm->gc.gens[0].count++;
                cvm_hdr_init(&t->hdr, CVM_OBJ_TUPLE, CVM_FLAG_GC_TRACKED | CVM_FLAG_HAS_OBJ_ITEMS, cls, 0U);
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

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_binary_subscr_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                    CvmValue *locals, const CvmValue *consts,
                                                    uint32_t inst) {
    (void)inst;
    CvmValue key = sp[-1];
    CvmValue cont = sp[-2];
    sp--;
    if (cvm_is_obj(cont)) {
        CvmObjHeader *h = cvm_as_obj(cont);
        if (h->kind == CVM_OBJ_DICT &&
            (cvm_is_sstr(key) || (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_STRING))) {
            CvmValue v = CVM_UNBOUND;
            if (CVM_LIKELY(cvm_dict_get_str((CvmDict *)h, key, &v))) {
                cvm_incref(v);
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                sp[-1] = v;
                CVM_DISPATCH_NEXT();
            }
        } else if (h->kind == CVM_OBJ_STRING && cvm_is_smi(key)) {
            const CvmString *s = (const CvmString *)h;
            if (CVM_LIKELY(s->len == s->cp_len)) {
                int64_t n = (int64_t)s->len;
                int64_t idx = cvm_as_smi(key);
                int64_t i = (idx < 0) ? idx + n : idx;
                if (CVM_LIKELY(i >= 0 && i < n)) {
                    CvmValue r = cvm_from_sstr(&s->data[(uint32_t)i], 1);
                    cvm_decref(vm, cont);
                    sp[-1] = r;
                    CVM_DISPATCH_NEXT();
                }
            }
        }
    }
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue r = cvm_subscr_slow(vm, cont, key);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp - 1, locals, consts, 0U);
    }
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_binary_subscr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    CvmValue key = sp[-1];
    CvmValue cont = sp[-2];
    if (CVM_LIKELY(cvm_is_obj(cont) && cvm_is_smi(key))) {
        int64_t idx = cvm_as_smi(key);
        const CvmObjHeader *h = cvm_as_obj(cont);
        if (h->kind == CVM_OBJ_TUPLE) {
            int64_t n = (int64_t)((const CvmTuple *)h)->len;
            int64_t i = (idx < 0) ? idx + n : idx;
            if (CVM_LIKELY(i >= 0 && i < n)) {
                sp--;
                CvmValue r = ((const CvmTuple *)h)->items[(uint32_t)i];
                cvm_incref(r);
                cvm_decref(vm, cont);
                sp[-1] = r;
                CVM_DISPATCH_NEXT();
            }
        }
        if (h->kind == CVM_OBJ_LIST) {
            const CvmList *lst = (const CvmList *)h;
            int64_t n = (int64_t)lst->len;
            int64_t i = (idx < 0) ? idx + n : idx;
            if (CVM_LIKELY(i >= 0 && i < n)) {
                sp--;
                CvmValue r = lst->items[(uint32_t)i];
                cvm_incref(r);
                cvm_decref(vm, cont);
                sp[-1] = r;
                CVM_DISPATCH_NEXT();
            }
        }
    }
    [[clang::musttail]] return cvm_op_binary_subscr_cold(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_store_subscr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue key = sp[-1];
    CvmValue cont = sp[-2];
    CvmValue val = sp[-3];
    if (CVM_LIKELY(cvm_is_obj(cont) && cvm_as_obj(cont)->kind == CVM_OBJ_LIST && cvm_is_smi(key))) {
        CvmList *lst = (CvmList *)cvm_as_obj(cont);
        int64_t n = (int64_t)lst->len;
        int64_t idx = cvm_as_smi(key);
        int64_t i = (idx < 0) ? idx + n : idx;
        if (CVM_LIKELY(i >= 0 && i < n)) {
            CvmValue old = lst->items[(uint32_t)i];
            lst->items[(uint32_t)i] = val; /* steals stack ref */
            cvm_decref(vm, old);
            cvm_decref(vm, cont);
            sp -= 3;
            CVM_DISPATCH_NEXT();
        }
    }
    sp -= 3;
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    bool ok = cvm_store_subscr_slow(vm, val, cont, key);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    if (CVM_UNLIKELY(!ok)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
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
        cvm_tuple_finalize_gc(vm, closure);
    } else if ((flags & 0x10U) != 0) {
        sp -= bx;
        direct_captures = cvm_tuple_new(vm, bx);
        for (uint16_t i = 0; i < bx; i++) {
            direct_captures->items[i] = sp[i]; /* steals stack ref */
        }
        cvm_tuple_finalize_gc(vm, direct_captures);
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

    CvmValue ann_val = CVM_UNBOUND;
    bool has_ann = false;
    if ((flags & 0x04U) != 0) {
        ann_val = *--sp;
        has_ann = true;
    }

    *sp_io = sp;

    if (!cvm_is_obj(code_val) || cvm_as_obj(code_val)->kind != CVM_OBJ_CODE) {
        cvm_decref(vm, code_val);
        if (closure != NULL) cvm_decref(vm, cvm_from_obj(closure));
        if (direct_captures != NULL) cvm_decref(vm, cvm_from_obj(direct_captures));
        cvm_decref(vm, kwdef_val);
        cvm_decref(vm, def_val);
        if (has_ann) cvm_decref(vm, ann_val);
        cvm_set_exception(vm, "TypeError", "MAKE_FUNCTION expects code object");
        return CVM_UNBOUND;
    }

    CvmCodeObject *co = (CvmCodeObject *)cvm_as_obj(code_val);
    CvmDict *g = (vm->fp > 0 && vm->frames[vm->fp - 1].globals != NULL)
                     ? vm->frames[vm->fp - 1].globals
                     : vm->globals;
    CvmFunc *fn = cvm_func_new_ex(vm, co, g, co->name, defaults, kwdefaults,
                                  closure, direct_captures);
    if (has_ann) {
        if (fn->attrs == NULL) fn->attrs = cvm_dict_new(vm, 4);
        CvmValue ka = cvm_string_new(vm, "__annotate__", 12);
        cvm_dict_set(vm, fn->attrs, ka, ann_val);
        cvm_decref(vm, ka);
        cvm_decref(vm, ann_val);
    }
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

static inline bool cvm_const_is_callable(CvmValue v) {
    if (!cvm_is_obj(v)) return false;
    uint8_t k = cvm_as_obj(v)->kind;
    return k == CVM_OBJ_FUNC || k == CVM_OBJ_BUILTIN_FN || k == CVM_OBJ_TYPE ||
           k == CVM_OBJ_BOUND_METHOD || k == CVM_OBJ_GO_PROXY;
}

CVM_COLD_HELPER static bool cvm_getattr_try_tier_a(CvmVM *vm, CvmCodeObject *co, uint32_t pc,
                                                   CvmDict *globals, CvmValue callee,
                                                   CvmValue obj, CvmValue name,
                                                   int32_t *out_target_ip,
                                                   int32_t *out_stack_depth);

__attribute__((always_inline)) static inline int64_t cvm_fast_len(CvmValue a) {
    if (cvm_is_sstr(a)) {
        uint32_t n = cvm_sstr_len(a);
#if defined(__BYTE_ORDER__) && (__BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__)
        uint64_t raw = a >> 8U; /* payload bytes, same unpacking as cvm_sstr_bytes */
        for (uint32_t i = 0; i < n; i++) {
            if (((raw >> (8U * i)) & 0xFFU) >= 0x80U) return -1;
        }
#else
        char buf[8];
        cvm_sstr_bytes(a, buf);
        for (uint32_t i = 0; i < n; i++) {
            if ((unsigned char)buf[i] >= 0x80U) return -1; /* non-ASCII: codepoints != bytes */
        }
#endif
        return (int64_t)n;
    }
    if (!cvm_is_obj(a)) return -1;
    const CvmObjHeader *h = cvm_as_obj(a);
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_STRING: {
        const CvmString *str = (const CvmString *)h;
        if (str->ascii) return (int64_t)str->len;
        if (str->cp_len != UINT32_MAX) return (int64_t)str->cp_len;
        return -1;
    }
    case CVM_OBJ_BYTES: return (int64_t)((const CvmBytes *)h)->len;
    case CVM_OBJ_BYTEARRAY: return (int64_t)((const CvmByteArray *)h)->len;
    case CVM_OBJ_LIST: return (int64_t)((const CvmList *)h)->len;
    case CVM_OBJ_TUPLE: return (int64_t)((const CvmTuple *)h)->len;
    case CVM_OBJ_DICT: return (int64_t)((const CvmDict *)h)->count;
    case CVM_OBJ_SET:
    case CVM_OBJ_FROZENSET: return (int64_t)((const CvmSet *)h)->count;
    default: return -1;
    }
}


__attribute__((always_inline)) static inline CvmType *cvm_type_of_fast(CvmVM *vm, CvmValue v) {
    if (cvm_is_smi(v)) return vm->type_int;
    if (cvm_is_sstr(v)) return vm->type_str;
    if (cvm_is_imm(v)) {
        return (v == CVM_TRUE || v == CVM_FALSE) ? vm->type_bool : vm->type_none;
    }
    if (!cvm_is_obj(v)) return NULL;
    switch ((CvmObjKind)cvm_as_obj(v)->kind) {
    case CVM_OBJ_INT64:
    case CVM_OBJ_BIGINT: return vm->type_int;
    case CVM_OBJ_FLOAT: return vm->type_float;
    case CVM_OBJ_STRING: return vm->type_str;
    case CVM_OBJ_BYTES: return vm->type_bytes;
    case CVM_OBJ_BYTEARRAY: return vm->type_bytearray;
    case CVM_OBJ_TUPLE: return vm->type_tuple;
    case CVM_OBJ_LIST: return vm->type_list;
    case CVM_OBJ_DICT: return vm->type_dict;
    case CVM_OBJ_SET: return vm->type_set;
    case CVM_OBJ_FROZENSET: return vm->type_frozenset;
    case CVM_OBJ_RANGE: return vm->type_range;
    case CVM_OBJ_FUNC: return vm->type_function;
    case CVM_OBJ_TYPE: return vm->type_type;
    default: return NULL;
    }
}

__attribute__((always_inline)) static inline bool cvm_isinstance_fast_hit(CvmVM *vm, CvmValue x, CvmValue t) {
    if (!cvm_is_obj(t) || cvm_as_obj(t)->kind != CVM_OBJ_TYPE) return false;
    if (cvm_is_obj(x) && cvm_as_obj(x)->kind == CVM_OBJ_GO_PROXY) return false;
    CvmType *tp = (CvmType *)cvm_as_obj(t);
    if (tp->metaclass != NULL && tp->metaclass != vm->type_type) return false;
    return cvm_type_of_fast(vm, x) == tp;
}

CVM_OP_CC CvmValue cvm_op_call_len(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                   CvmValue *locals, const CvmValue *consts, uint32_t inst);
CVM_OP_CC CvmValue cvm_op_call_isinstance(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                          CvmValue *locals, const CvmValue *consts, uint32_t inst);

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_call_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                           CvmValue *locals, const CvmValue *consts,
                                           uint32_t inst) {
    vm->sync_return_ip = ip;
    vm->sync_return_fp = vm->fp;
    cvm_maybe_drain_gen_fin(vm, sp, locals);
    uint8_t argc = cvm_decode_argA(inst);
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue *arg_base = sp - argc;
    CvmValue *ret_slot = arg_base - 1;
    CvmValue callee = *ret_slot;
    bool callee_on_stack = true;
    if (bx != CVM_CALL_FROM_STACK && bx < vm->frames[vm->fp - 1].code->consts_len &&
        cvm_const_is_callable(consts[bx])) {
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
            /* Native entry lives only on this cold path: hot handlers keep
             * zero added instructions. A landed deopt hands the final sync
             * result straight up the preserve_none chain. */
            if (CVM_UNLIKELY(vm->jit_enabled)) {
                CvmCodeObject *mut_target = (CvmCodeObject *)target;
                if (cvm_jit_note_call(vm, mut_target) != NULL) {
                    CvmValue jit_res = CVM_UNBOUND;
                    CvmJitInvokeResult jit_st = cvm_jit_invoke(
                        vm, fn, arg_base, argc, ret_slot, callee_on_stack, ip, locals, consts, &jit_res);
                    if (jit_st == CVM_JIT_HANDLED) {
                        *ret_slot = jit_res;
                        sp = ret_slot + 1;
                        CVM_DISPATCH_NEXT();
                    } else if (jit_st == CVM_JIT_LANDED) {
                        CvmValue fin = vm->jit_resume_result;
                        vm->jit_resume_valid = 0;
                        return fin;
                    }
                }
            }
            /* Fast path: positional-with-defaults simple CvmFunc calls without cvm_call_slow / cvm_bind_args. */
            uint32_t ndef = (fn->defaults != NULL) ? fn->defaults->len : 0U;
            uint32_t callee_rc = h->refcnt;
            bool callee_decref_safe = !callee_on_stack ||
                                      (callee_rc & CVM_OBJ_IMMORTAL) != 0 || callee_rc > 1U;
            if (target->fast_call_ok &&
                fn->kwdefaults == NULL &&
                callee_decref_safe &&
                (uint32_t)argc <= target->num_params &&
                (uint32_t)argc + ndef >= target->num_params) {
                if ((uint32_t)argc < target->num_params) {
                    uint32_t req = target->num_params - ndef;
                    for (uint32_t i = argc; i < target->num_params; i++) {
                        CvmValue dv = fn->defaults->items[i - req];
                        cvm_incref(dv);
                        arg_base[i] = dv;
                    }
                }
                CvmCallFrame *f = &vm->frames[fp];
                f->ip = ip;
                f->code = target;
                f->locals = locals;
                f->consts = consts;
                f->globals = fn->globals;
                f->locals_dict = NULL;
                f->locals_mapping = CVM_UNBOUND;
                f->globals_obj = fn->globals_obj;
                f->ret_slot = ret_slot;
                f->cells = NULL;
                f->active_gen = NULL;
                f->callee_num_locals = target->num_locals;
                f->num_cells = 0;
                f->stop_on_return = 0;
                f->cells_owned = 0;
                vm->fp = fp + 1U;
                if (callee_on_stack) {
                    if ((callee_rc & CVM_OBJ_IMMORTAL) == 0) {
                        h->refcnt = callee_rc - 1U;
                    }
                    *ret_slot = CVM_UNBOUND;
                }
                locals = arg_base;
                ip = target->code;
                consts = target->consts;
                for (CvmValue *p = arg_base + target->num_params; p < new_sp; p++) {
                    *p = CVM_UNBOUND;
                }
                sp = new_sp;
                vm->sp_cursor = new_sp;
                vm->active_locals = arg_base;
                CVM_DISPATCH_NEXT();
            }
        }
        if (h->kind == CVM_OBJ_BUILTIN_FN) {
            CvmNativeFn bfn = ((const CvmBuiltinFn *)h)->fn;
            if (argc == 2 && bfn == vm->builtin_getattr_fn) {
                const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
                uint32_t pc = (uint32_t)((ip - 1) - co->code);
                int32_t target_ip = -1;
                int32_t target_depth = 0;
                if (cvm_getattr_try_tier_a(vm, (CvmCodeObject *)co, pc,
                                           vm->frames[vm->fp - 1].globals,
                                           callee, arg_base[0], arg_base[1],
                                           &target_ip, &target_depth)) {
                    cvm_decref(vm, arg_base[0]);
                    cvm_decref(vm, arg_base[1]);
                    if (callee_on_stack) cvm_decref(vm, callee);
                    sp = ret_slot;
                    CvmValue *target_sp = locals + co->num_locals +
                                          cvm_frame_cells_pad(&vm->frames[vm->fp - 1]) + target_depth;
                    while (sp > target_sp) {
                        cvm_decref(vm, *--sp);
                    }
                    ip = co->code + target_ip;
                    CVM_DISPATCH_NEXT();
                }
            }
            /* Runtime quickening: confirmed builtin len/isinstance sites are
             * rewritten in place to their dedicated handlers (which
             * re-guard the callee fn pointer on every hit, so shadowing
             * stays correct). */
            if (argc == 1 && bfn == vm->builtin_len_fn && cvm_fast_len(arg_base[0]) >= 0) {
                const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
                uint32_t pc = (uint32_t)((ip - 1) - co->code);
                ((CvmCodeObject *)co)->code[pc] =
                    ((uint32_t)CVM_OP_CALL_LEN << 24) | (inst & 0x00FFFFFFU);
                [[clang::musttail]] return cvm_op_call_len(vm, ip, sp, locals, consts, inst);
            }
            if (argc == 2 && bfn == vm->builtin_isinstance_fn &&
                cvm_isinstance_fast_hit(vm, arg_base[0], arg_base[1])) {
                const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
                uint32_t pc = (uint32_t)((ip - 1) - co->code);
                ((CvmCodeObject *)co)->code[pc] =
                    ((uint32_t)CVM_OP_CALL_ISINSTANCE << 24) | (inst & 0x00FFFFFFU);
                [[clang::musttail]] return cvm_op_call_isinstance(vm, ip, sp, locals, consts, inst);
            }
            CvmValue *prev_sp = vm->sp_cursor;
            CvmValue *prev_loc = vm->active_locals;
            vm->sp_cursor = sp;
            vm->active_locals = locals;
            CvmValue res = bfn(vm, arg_base, argc, NULL);
            for (uint32_t i = 0; i < argc; i++) {
                cvm_decref(vm, arg_base[i]);
            }
            if (callee_on_stack) cvm_decref(vm, callee);
            vm->sp_cursor = prev_sp;
            vm->active_locals = prev_loc;
            if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
                [[clang::musttail]] return cvm_unwind_exception(vm, ip, ret_slot, locals, consts, 0U);
            }
            *ret_slot = res;
            sp = ret_slot + 1;
            CVM_DISPATCH_NEXT();
        }
        if (h->kind == CVM_OBJ_TYPE) {
            CvmType *tp = (CvmType *)h;
            /* Zero-copy direct VM frame push for types with a custom Python __new__
             * and no __init__ or subclasses (e.g. markupsafe.Markup).
             * Stack already holds [tp (at ret_slot), args... (at arg_base)]. */
            if (callee_on_stack && tp->tp_call == NULL &&
                (tp->tp_flags & CVM_TPFLAG_IS_EXC) == 0 &&
                (tp->metaclass == NULL || tp->metaclass == vm->type_type) &&
                tp->subclasses_len == 0 &&
                tp->cached_init_fn == CVM_UNBOUND &&
                cvm_is_obj(tp->cached_new_fn) &&
                cvm_as_obj(tp->cached_new_fn)->kind == CVM_OBJ_FUNC) {
                CvmFunc *fn = (CvmFunc *)cvm_as_obj(tp->cached_new_fn);
                const CvmCodeObject *target = fn->code;
                uint32_t total_args = (uint32_t)argc + 1U;
                uint32_t ndef = (fn->defaults != NULL) ? fn->defaults->len : 0U;
                uint32_t fp = vm->fp;
                CvmValue *new_sp = ret_slot + target->num_locals;
                if (target->fast_call_ok &&
                    fn->kwdefaults == NULL &&
                    total_args <= target->num_params &&
                    total_args + ndef >= target->num_params &&
                    fp < vm->max_frames &&
                    new_sp + target->max_stack <= vm->stack_limit) {
                    if (total_args < target->num_params) {
                        uint32_t req = target->num_params - ndef;
                        for (uint32_t i = total_args; i < target->num_params; i++) {
                            CvmValue dv = fn->defaults->items[i - req];
                            cvm_incref(dv);
                            ret_slot[i] = dv;
                        }
                    }
                    CvmCallFrame *f = &vm->frames[fp];
                    f->ip = ip;
                    f->code = target;
                    f->locals = locals;
                    f->consts = consts;
                    f->globals = fn->globals;
                    f->locals_dict = NULL;
                    f->locals_mapping = CVM_UNBOUND;
                    f->globals_obj = fn->globals_obj;
                    f->ret_slot = ret_slot;
                    f->cells = NULL;
                    f->active_gen = NULL;
                    f->callee_num_locals = target->num_locals;
                    f->num_cells = 0;
                    f->stop_on_return = 0;
                    f->cells_owned = 0;
                    vm->fp = fp + 1U;
                    locals = ret_slot;
                    ip = target->code;
                    consts = target->consts;
                    for (CvmValue *p = ret_slot + target->num_params; p < new_sp; p++) {
                        *p = CVM_UNBOUND;
                    }
                    sp = new_sp;
                    vm->sp_cursor = new_sp;
                    vm->active_locals = ret_slot;
                    CVM_DISPATCH_NEXT();
                }
            }
            if (argc == 1 && tp == vm->type_type) {
                /* type(x): direct cvm_val_type without type_call machinery. */
                CvmValue arg = arg_base[0];
                CvmValue res = CVM_UNBOUND;
                if (CVM_UNLIKELY(cvm_is_obj(arg) && cvm_as_obj(arg)->kind == CVM_OBJ_GO_PROXY)) {
                    res = cvm_type_of_go_proxy(vm, arg);
                }
                if (res == CVM_UNBOUND) {
                    CvmType *rt = cvm_val_type(vm, arg);
                    res = cvm_from_obj(rt);
                    cvm_incref(res);
                }
                *ret_slot = res;
                cvm_decref(vm, arg);
                if (callee_on_stack) cvm_decref(vm, callee);
                sp = ret_slot + 1;
                CVM_DISPATCH_NEXT();
            }
            if (argc == 1 && tp == vm->type_str) {
                /* str(x): identity for exact str values. */
                CvmValue arg = arg_base[0];
                if (cvm_is_sstr(arg) ||
                    (cvm_is_obj(arg) && cvm_as_obj(arg)->kind == CVM_OBJ_STRING)) {
                    cvm_incref(arg);
                    cvm_decref(vm, arg);
                    if (callee_on_stack) cvm_decref(vm, callee);
                    *ret_slot = arg;
                    sp = ret_slot + 1;
                    CVM_DISPATCH_NEXT();
                }
            }
            if (argc == 1 && tp == vm->type_int) {
                /* int(x): identity for SMI, guarded short ASCII decimal parse. */
                CvmValue arg = arg_base[0];
                CvmValue res = CVM_UNBOUND;
                bool handled = false;
                if (cvm_is_smi(arg)) {
                    cvm_incref(arg);
                    res = arg;
                    handled = true;
                } else {
                    char tmp[8];
                    const char *p = NULL;
                    uint32_t l = 0;
                    if (cvm_str_view(arg, tmp, &p, &l) && l <= 24U) {
                        uint32_t i = 0;
                        while (i < l && (p[i] == ' ' || p[i] == '\t' || p[i] == '\n' ||
                                        p[i] == '\r' || p[i] == '\f' || p[i] == '\v')) i++;
                        uint32_t j = l;
                        while (j > i && (p[j - 1] == ' ' || p[j - 1] == '\t' || p[j - 1] == '\n' ||
                                         p[j - 1] == '\r' || p[j - 1] == '\f' || p[j - 1] == '\v')) j--;
                        bool neg = false;
                        if (i < j && (p[i] == '+' || p[i] == '-')) {
                            neg = p[i] == '-';
                            i++;
                        }
                        uint64_t mag = 0;
                        uint32_t ndig = 0;
                        bool ok = i < j;
                        bool prev_digit = false;
                        for (; ok && i < j; i++) {
                            char c = p[i];
                            if (c >= '0' && c <= '9') {
                                if (mag > (UINT64_MAX - 9U) / 10U) { ok = false; break; }
                                mag = mag * 10U + (uint64_t)(c - '0');
                                ndig++;
                                prev_digit = true;
                            } else if (c == '_' && prev_digit && i + 1 < j &&
                                       p[i + 1] >= '0' && p[i + 1] <= '9') {
                                prev_digit = false;
                            } else {
                                ok = false;
                            }
                        }
                        if (ok && ndig > 0 && prev_digit) {
                            int64_t v;
                            if (!neg) v = (int64_t)mag;
                            else if (mag == (uint64_t)INT64_MAX + 1U) v = INT64_MIN;
                            else v = -(int64_t)mag;
                            if ((!neg && mag <= (uint64_t)INT64_MAX) ||
                                (neg && mag <= (uint64_t)INT64_MAX + 1U)) {
                                res = cvm_bigint_from_i64(vm, v);
                                handled = true;
                            }
                        }
                    }
                }
                if (handled) {
                    cvm_decref(vm, arg);
                    if (callee_on_stack) cvm_decref(vm, callee);
                    if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
                        [[clang::musttail]] return cvm_unwind_exception(vm, ip, ret_slot, locals, consts, 0U);
                    }
                    *ret_slot = res;
                    sp = ret_slot + 1;
                    CVM_DISPATCH_NEXT();
                }
            }
            CvmValue *prev_sp = vm->sp_cursor;
            CvmValue *prev_loc = vm->active_locals;
            vm->sp_cursor = sp;
            vm->active_locals = locals;
            CvmValue res = cvm_type_call(vm, tp, arg_base, argc, NULL);
            for (uint32_t i = 0; i < argc; i++) {
                cvm_decref(vm, arg_base[i]);
            }
            if (callee_on_stack) cvm_decref(vm, callee);
            vm->sp_cursor = prev_sp;
            vm->active_locals = prev_loc;
            if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
                [[clang::musttail]] return cvm_unwind_exception(vm, ip, ret_slot, locals, consts, 0U);
            }
            *ret_slot = res;
            sp = ret_slot + 1;
            CVM_DISPATCH_NEXT();
        }
        if (h->kind == CVM_OBJ_BOUND_METHOD) {
            CvmBoundMethod *bm = (CvmBoundMethod *)h;
            CvmValue *prev_sp = vm->sp_cursor;
            CvmValue *prev_loc = vm->active_locals;
            vm->sp_cursor = sp;
            vm->active_locals = locals;
            CvmValue bstack[16];
            CvmValue *bargs = (argc < 15U) ? bstack
                                           : (CvmValue *)malloc((size_t)(argc + 1U) * sizeof(CvmValue));
            if (!bargs) abort();
            bargs[0] = bm->self;
            for (uint32_t i = 0; i < argc; i++) bargs[i + 1U] = arg_base[i];
            CvmValue res = cvm_call_value(vm, bm->func, bargs, (uint32_t)argc + 1U, NULL);
            if (bargs != bstack) free(bargs);
            for (uint32_t i = 0; i < argc; i++) {
                cvm_decref(vm, arg_base[i]);
            }
            if (callee_on_stack) cvm_decref(vm, callee);
            vm->sp_cursor = prev_sp;
            vm->active_locals = prev_loc;
            if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
                [[clang::musttail]] return cvm_unwind_exception(vm, ip, ret_slot, locals, consts, 0U);
            }
            *ret_slot = res;
            sp = ret_slot + 1;
            CVM_DISPATCH_NEXT();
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
    if (bx != CVM_CALL_FROM_STACK && bx < vm->frames[vm->fp - 1].code->consts_len &&
        cvm_const_is_callable(consts[bx])) {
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
                f->locals_mapping = CVM_UNBOUND;
                f->globals_obj = fn->globals_obj;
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
                cvm_fill_unbound_range(arg_base + argc, arg_base + target->num_locals);
                locals = arg_base;
                sp = new_sp;
                vm->sp_cursor = new_sp;
                vm->active_locals = arg_base;
                ip = target->code;
                consts = target->consts;
                CVM_DISPATCH_NEXT();
            }
        }
    }
    [[clang::musttail]] return cvm_op_call_cold(vm, ip, sp, locals, consts, inst);
}

/* Negative attribute-lookup cache for OP_CALL_HASATTR / OP_CALL_GETATTR.
 * Entries live in attr_pic[pc] with kind=CVM_IC_ATTR_MISS; cached_val holds
 * SMI(hash(name)) (never a borrowed pointer). Guards: type_version + shape
 * + dict==NULL. Only used for default-getattr instances, mirroring the
 * Tier A miss probe in cvm_getattr_try_tier_a. */
static bool cvm_builtin_name_is(CvmValue callee, const char *name, uint32_t len) {
    if (!cvm_is_obj(callee) || cvm_as_obj(callee)->kind != CVM_OBJ_BUILTIN_FN) {
        return false;
    }
    const CvmBuiltinFn *bf = (const CvmBuiltinFn *)cvm_as_obj(callee);
    char tmp[8];
    const char *p = NULL;
    uint32_t l = 0;
    return cvm_str_view(bf->name, tmp, &p, &l) && l == len && memcmp(p, name, len) == 0;
}

static bool cvm_attr_confirm_miss(CvmValue obj, CvmValue name) {
    const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(obj);
    if ((inst->type->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) == 0) {
        return false;
    }
    CvmValue dummy = CVM_UNBOUND;
    uint16_t slot_idx = 0;
    if (cvm_instance_get_slot(inst, name, &dummy, &slot_idx)) return false;
    if (inst->dict != NULL && cvm_dict_get(inst->dict, name, &dummy)) return false;
    if (cvm_type_lookup_mro(inst->type, name) != CVM_UNBOUND) return false;
    return true;
}

CVM_PRESERVE_MOST static bool cvm_attr_miss_cache_hit(const CvmCodeObject *co, uint32_t pc,
                                    const CvmInstance *inst, CvmValue name) {
    const CvmAttrPICEntry *pics = co->attr_pic;
    if (pics == NULL || pc >= co->code_len || inst->dict != NULL) {
        return false;
    }
    const CvmAttrPICEntry *e = &pics[pc];
    return e->kind == CVM_IC_ATTR_MISS &&
           e->type_ver == inst->type->type_version &&
           e->shape_id == inst->hdr.aux &&
           e->cached_val == cvm_from_smi((int64_t)cvm_val_hash(name));
}

static void cvm_attr_miss_cache_store(CvmCodeObject *co, uint32_t pc,
                                      const CvmInstance *inst, CvmValue name) {
    if (inst->dict != NULL) {
        return;
    }
    CvmAttrPICEntry *pics = ensure_attr_pic(co);
    if (pics == NULL || pc >= co->code_len) {
        return;
    }
    CvmAttrPICEntry *e = &pics[pc];
    e->kind = CVM_IC_ATTR_MISS;
    e->type_ver = inst->type->type_version;
    e->shape_id = inst->hdr.aux;
    e->slot_idx = 0;
    e->cached_val = cvm_from_smi((int64_t)cvm_val_hash(name));
}

CVM_OP_CC CvmValue cvm_op_call_hasattr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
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
        CvmValue obj = arg_base[0];
        CvmValue name = arg_base[1];
        if (cvm_builtin_name_is(callee, "hasattr", 7) &&
            cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE) {
            const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(obj);
            uint32_t pc = (uint32_t)((ip - 1) - co->code);
            bool hit = cvm_attr_miss_cache_hit(co, pc, inst, name);
            if (hit || cvm_attr_confirm_miss(obj, name)) {
                if (!hit) {
                    cvm_attr_miss_cache_store((CvmCodeObject *)co, pc, inst, name);
                }
                cvm_decref(vm, obj);
                cvm_decref(vm, name);
                if (callee_on_stack) cvm_decref(vm, callee);
                *ret_slot = CVM_FALSE;
                sp = ret_slot + 1;
                CVM_DISPATCH_NEXT();
            }
        }
    }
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
    if (bf->fn != vm->builtin_getattr_fn) {
        char tmp[8];
        const char *p;
        uint32_t len;
        if (!cvm_str_view(bf->name, tmp, &p, &len) || len != 7 || memcmp(p, "getattr", 7) != 0) {
            return false;
        }
    }
    if (!cvm_is_sstr(name) && !(cvm_is_obj(name) && cvm_as_obj(name)->kind == CVM_OBJ_STRING)) {
        return false;
    }
    if (cvm_is_obj(obj)) {
        uint8_t kind = cvm_as_obj(obj)->kind;
        if (kind == CVM_OBJ_INSTANCE) {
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
        /* Immutable builtin types (e.g. Jinja2's Environment.getattr probing dict.score) */
        if (kind == CVM_OBJ_DICT || kind == CVM_OBJ_LIST || kind == CVM_OBJ_TUPLE ||
            kind == CVM_OBJ_STRING || kind == CVM_OBJ_SET || kind == CVM_OBJ_FROZENSET ||
            kind == CVM_OBJ_BYTES || kind == CVM_OBJ_INT64 || kind == CVM_OBJ_FLOAT ||
            kind == CVM_OBJ_BIGINT) {
            char ntmp[8]; const char *np = NULL; uint32_t nl = 0;
            if (cvm_str_view(name, ntmp, &np, &nl) && nl == 9 && memcmp(np, "__class__", 9) == 0) {
                return false;
            }
            CvmType *tp = cvm_val_type(vm, obj);
            if (tp == NULL || cvm_type_lookup_mro(tp, name) != CVM_UNBOUND) {
                return false;
            }
            return cvm_tier_a_check_attr_miss(vm, co, pc, globals, out_target_ip, out_stack_depth);
        }
        return false;
    }
    /* Non-obj immediates (SMI, None, bool, SSTR) */
    {
        char ntmp[8]; const char *np = NULL; uint32_t nl = 0;
        if (cvm_str_view(name, ntmp, &np, &nl) && nl == 9 && memcmp(np, "__class__", 9) == 0) {
            return false;
        }
        CvmType *tp = cvm_val_type(vm, obj);
        if (tp == NULL || cvm_type_lookup_mro(tp, name) != CVM_UNBOUND) {
            return false;
        }
        return cvm_tier_a_check_attr_miss(vm, co, pc, globals, out_target_ip, out_stack_depth);
    }
}

CVM_OP_CC CvmValue cvm_op_call_getattr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                             CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t argc = cvm_decode_argA(inst);
    if (argc == 3) {
        uint16_t bx = cvm_decode_argBx(inst);
        CvmValue *arg_base = sp - 3;
        CvmValue *ret_slot = arg_base - 1;
        CvmValue callee = *ret_slot;
        bool callee_on_stack = true;
        const CvmCodeObject *co = vm->frames[vm->fp - 1].code;
        if (bx != CVM_CALL_FROM_STACK && bx < co->consts_len) {
            callee = consts[bx];
            ret_slot = arg_base;
            callee_on_stack = false;
        }
        CvmValue obj = arg_base[0];
        CvmValue name = arg_base[1];
        if (cvm_builtin_name_is(callee, "getattr", 7) &&
            cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE) {
            const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(obj);
            uint32_t pc = (uint32_t)((ip - 1) - co->code);
            bool hit = cvm_attr_miss_cache_hit(co, pc, inst, name);
            if (hit || cvm_attr_confirm_miss(obj, name)) {
                if (!hit) {
                    cvm_attr_miss_cache_store((CvmCodeObject *)co, pc, inst, name);
                }
                CvmValue dflt = arg_base[2];
                cvm_incref(dflt);
                cvm_decref(vm, obj);
                cvm_decref(vm, name);
                cvm_decref(vm, arg_base[2]);
                if (callee_on_stack) cvm_decref(vm, callee);
                *ret_slot = dflt;
                sp = ret_slot + 1;
                CVM_DISPATCH_NEXT();
            }
        }
    }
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
            CvmValue *target_sp = locals + co->num_locals + cvm_frame_cells_pad(&vm->frames[vm->fp - 1]) + target_depth;
            while (sp > target_sp) {
                cvm_decref(vm, *--sp);
            }
            ip = co->code + target_ip;
            CVM_DISPATCH_NEXT();
        }
        {
            CvmValue obj = arg_base[0];
            CvmValue name = arg_base[1];
            if (cvm_builtin_name_is(callee, "getattr", 7) &&
                cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE) {
                const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(obj);
                bool hit = cvm_attr_miss_cache_hit(co, pc, inst, name);
                if (!hit && cvm_attr_confirm_miss(obj, name)) {
                    cvm_attr_miss_cache_store((CvmCodeObject *)co, pc, inst, name);
                }
                if (hit) {
                    char buf[192];
                    char ntmp[8]; const char *np = NULL; uint32_t nl = 0;
                    char ttmp[8]; const char *tpn = "object"; uint32_t tpl = 6;
                    cvm_str_view(inst->type->name, ttmp, &tpn, &tpl);
                    if (cvm_str_view(name, ntmp, &np, &nl)) {
                        snprintf(buf, sizeof(buf), "'%.*s' object has no attribute '%.*s'",
                                 (int)(tpl < 60 ? tpl : 60), tpn, (int)(nl < 80 ? nl : 80), np);
                    } else {
                        snprintf(buf, sizeof(buf), "'%.*s' object has no attribute",
                                 (int)(tpl < 60 ? tpl : 60), tpn);
                    }
                    cvm_decref(vm, obj);
                    cvm_decref(vm, name);
                    if (callee_on_stack) cvm_decref(vm, callee);
                    cvm_set_exception(vm, "AttributeError", buf);
                    sp = ret_slot;
                    [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
                }
            }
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
    CvmValue *stack_base = locals + nloc + cvm_frame_cells_pad(f);
    while (sp > stack_base) {
        cvm_decref(vm, *--sp);
    }
    for (uint16_t i = 0; i < nloc; i++) {
        cvm_decref(vm, locals[i]);
    }
    if (CVM_UNLIKELY(f->active_gen != NULL)) {
        CvmGenerator *gen = f->active_gen;
        cvm_gen_release_frame_buf(vm, gen);
        gen->state = CVM_GEN_CLOSED;
        /* Zero-StopIteration return channel: park the return value on the
         * generator (stealing the local ref). resume_dispatch either
         * hands it to an internal consumer (yield-from / await driver)
         * or materializes a real StopIteration for direct send/next. */
        gen->gen_return_val = ret;
        gen->has_return_val = 1;
        if (CVM_UNLIKELY(vm->exc_top_fp >= fp + 1U)) {
            cvm_exc_pop_owned(vm, fp + 1U);
        }
        return CVM_UNBOUND;
    }
    if (CVM_UNLIKELY(f->cells_owned)) {
        if (f->cells_owned == 3U) {
            f->cells = NULL;
            f->num_cells = 0;
            f->cells_owned = 0;
        } else {
            cvm_frame_free_cells(vm, f);
        }
    }
    if (CVM_UNLIKELY(vm->exc_top_fp >= fp + 1U)) {
        cvm_exc_pop_owned(vm, fp + 1U);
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
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_return(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                       CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    uint32_t fp = vm->fp - 1U;
    CvmCallFrame *f = &vm->frames[fp];
    uint16_t nloc = f->callee_num_locals;
    if (CVM_UNLIKELY(f->active_gen != NULL || f->cells_owned || f->stop_on_return ||
                     vm->exc_top_fp >= vm->fp ||
                     sp != locals + nloc + 1)) {
        [[clang::musttail]] return cvm_op_return_cold(vm, ip, sp, locals, consts, inst);
    }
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
                                   (h->flags & (CVM_FLAG_GC_TRACKED | CVM_FLAG_HAS_OBJ_ITEMS)) == 0 &&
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
    vm->sp_cursor = sp;
    vm->active_locals = locals;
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

    uint32_t nkw = 0;
    CvmTuple *kwt = NULL;
    if (cvm_is_obj(kwnames_val) && cvm_as_obj(kwnames_val)->kind == CVM_OBJ_TUPLE) {
        kwt = (CvmTuple *)cvm_as_obj(kwnames_val);
        nkw = kwt->len;
    }
    uint32_t npos = (total_args >= nkw) ? (uint32_t)(total_args - nkw) : 0U;

    /* Dict-free fast path for plain Python function calls with 1..4 keyword args. */
    if (nkw >= 1 && nkw <= 4 && cvm_is_obj(callee) && cvm_as_obj(callee)->kind == CVM_OBJ_FUNC) {
        CvmFunc *fn = (CvmFunc *)cvm_as_obj(callee);
        const CvmCodeObject *co = fn->code;
        if (co != NULL && co->code_len > 0 &&
            (co->co_flags & (CVM_CO_GENERATOR | CVM_CO_COROUTINE | CVM_CO_ASYNC_GENERATOR)) == 0 &&
            co->varargs_idx < 0 && co->varkw_idx < 0 &&
            co->cellvars_len == 0 && co->freevars_len == 0 &&
            co->direct_capture_count == 0 &&
            co->param_names_len <= 64 &&
            npos <= co->pos_param_count &&
            vm->fp < vm->max_frames &&
            sp + co->num_locals + co->max_stack <= vm->stack_limit) {
            int32_t kw_slot[4];
            uint64_t bound = (npos > 0) ? ((1ULL << npos) - 1ULL) : 0ULL;
            bool fast_ok = true;
            for (uint32_t i = 0; i < nkw; i++) {
                CvmValue kk = kwt->items[i];
                int32_t matched = -1;
                for (uint32_t p = co->posonly_argcount; p < co->param_names_len; p++) {
                    if (co->param_names[p] == kk || cvm_val_equal(co->param_names[p], kk)) {
                        matched = (int32_t)p;
                        break;
                    }
                }
                if (matched < 0 || ((bound >> (uint32_t)matched) & 1ULL) != 0) {
                    fast_ok = false;
                    break;
                }
                kw_slot[i] = matched;
                bound |= (1ULL << (uint32_t)matched);
            }
            uint16_t pos_total = co->pos_param_count;
            uint32_t ndef = (fn->defaults != NULL) ? fn->defaults->len : 0;
            uint16_t def_start = (pos_total >= ndef) ? (uint16_t)(pos_total - ndef) : 0;
            if (fast_ok) {
                for (uint16_t p = 0; p < def_start; p++) {
                    if (((bound >> p) & 1ULL) == 0) { fast_ok = false; break; }
                }
            }
            if (fast_ok) {
                CvmValue *base = sp;
                for (uint16_t i = 0; i < co->num_locals; i++) base[i] = CVM_UNBOUND;
                for (uint32_t i = 0; i < npos; i++) {
                    cvm_incref(arg_base[i]);
                    base[i] = arg_base[i];
                }
                for (uint32_t i = 0; i < nkw; i++) {
                    CvmValue kv = arg_base[npos + i];
                    cvm_incref(kv);
                    base[kw_slot[i]] = kv;
                }
                for (uint16_t p = def_start; p < pos_total; p++) {
                    if (((bound >> p) & 1ULL) == 0) {
                        CvmValue dv = fn->defaults->items[p - def_start];
                        cvm_incref(dv);
                        base[p] = dv;
                    }
                }
                bool kwdef_ok = true;
                for (uint32_t p = pos_total; p < co->param_names_len; p++) {
                    if (is_bare_star_param(co->param_names[p])) continue;
                    if (((bound >> p) & 1ULL) == 0) {
                        CvmValue dv = CVM_UNBOUND;
                        if (fn->kwdefaults != NULL &&
                            cvm_dict_get_str(fn->kwdefaults, co->param_names[p], &dv)) {
                            cvm_incref(dv);
                            base[p] = dv;
                        } else {
                            kwdef_ok = false;
                            break;
                        }
                    }
                }
                if (kwdef_ok) {
                    uint32_t fp = vm->fp;
                    CvmCallFrame *f = &vm->frames[fp];
                    f->ip = cvm_take_sync_ip(vm, fp);
                    f->code = co;
                    f->locals = locals;
                    f->consts = NULL;
                    f->globals = (fn->globals != NULL) ? fn->globals : vm->globals;
                    f->locals_dict = NULL;
                    f->locals_mapping = CVM_UNBOUND;
                    f->globals_obj = fn->globals_obj;
                    f->ret_slot = NULL;
                    f->cells = NULL;
                    f->active_gen = NULL;
                    f->callee_num_locals = co->num_locals;
                    f->num_cells = 0;
                    f->stop_on_return = 1;
                    f->cells_owned = 0;
                    vm->fp = fp + 1U;
                    CvmValue *new_sp = base + co->num_locals;
                    vm->sp_cursor = new_sp;
                    vm->active_locals = base;
                    const uint32_t *callee_ip = co->code;
                    uint32_t first = *callee_ip++;
                    CvmValue res = cvm_dispatch_table[first >> 24](vm, callee_ip, new_sp, base,
                                                                   co->consts, first);
                    for (uint8_t i = 0; i < total_args; i++) {
                        cvm_decref(vm, arg_base[i]);
                    }
                    cvm_decref(vm, callee);
                    vm->sp_cursor = prev_sp;
                    vm->active_locals = prev_loc;
                    return res;
                }
                for (uint16_t i = 0; i < co->num_locals; i++) {
                    if (base[i] != CVM_UNBOUND) {
                        cvm_decref(vm, base[i]);
                        base[i] = CVM_UNBOUND;
                    }
                }
            }
        }
    }

    CvmDict *kw = cvm_dict_new(vm, nkw > 0 ? nkw * 2U : 4U);
    for (uint32_t i = 0; i < nkw; i++) {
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
    vm->sync_return_ip = ip;
    vm->sync_return_fp = vm->fp;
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
    uint8_t argc = cvm_decode_argA(inst);
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue *arg_base = sp - argc;
    CvmValue *ret_slot = arg_base - 1;
    CvmValue callee = *ret_slot;
    bool callee_on_stack = true;
    if (bx != CVM_CALL_FROM_STACK && bx < vm->frames[vm->fp - 1].code->consts_len &&
        cvm_const_is_callable(consts[bx])) {
        callee = consts[bx];
        ret_slot = arg_base;
        callee_on_stack = false;
    }
    if (argc == 1 && cvm_is_obj(callee) &&
        cvm_as_obj(callee)->kind == CVM_OBJ_BUILTIN_FN &&
        ((const CvmBuiltinFn *)cvm_as_obj(callee))->fn == vm->builtin_len_fn) {
        CvmValue arg = arg_base[0];
        int64_t n = cvm_fast_len(arg);
        if (n >= 0) {
            *ret_slot = cvm_from_smi(n);
            cvm_decref(vm, arg);
            if (callee_on_stack) cvm_decref(vm, callee);
            sp = ret_slot + 1;
            CVM_DISPATCH_NEXT();
        }
    }
    [[clang::musttail]] return cvm_op_call(vm, ip, sp, locals, consts, inst);
}

CVM_OP_CC CvmValue cvm_op_call_isinstance(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t argc = cvm_decode_argA(inst);
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue *arg_base = sp - argc;
    CvmValue *ret_slot = arg_base - 1;
    CvmValue callee = *ret_slot;
    bool callee_on_stack = true;
    if (bx != CVM_CALL_FROM_STACK && bx < vm->frames[vm->fp - 1].code->consts_len &&
        cvm_const_is_callable(consts[bx])) {
        callee = consts[bx];
        ret_slot = arg_base;
        callee_on_stack = false;
    }
    if (argc == 2 && cvm_is_obj(callee) &&
        cvm_as_obj(callee)->kind == CVM_OBJ_BUILTIN_FN &&
        ((const CvmBuiltinFn *)cvm_as_obj(callee))->fn == vm->builtin_isinstance_fn) {
        CvmValue x = arg_base[0];
        CvmValue t = arg_base[1];
        /* Fast limb only for a plain type target: a custom metaclass may
         * override __instancecheck__ (e.g. ABCMeta) and must go cold, as
         * must proxies, spoofed __class__, unions, and tuple targets. */
        if (cvm_isinstance_fast_hit(vm, x, t)) {
            *ret_slot = CVM_TRUE;
            cvm_decref(vm, x);
            cvm_decref(vm, t);
            if (callee_on_stack) cvm_decref(vm, callee);
            sp = ret_slot + 1;
            CVM_DISPATCH_NEXT();
        }
    }
    [[clang::musttail]] return cvm_op_call(vm, ip, sp, locals, consts, inst);
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_jump_if_false_or_pop_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                           CvmValue *locals, const CvmValue *consts,
                                                           uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue v = sp[-1];
    CvmValue *prev_sp = vm->sp_cursor;
    vm->sp_cursor = sp;
    bool truth = cvm_val_truthy_vm(vm, v);
    vm->sp_cursor = prev_sp;
    if (CVM_UNLIKELY(vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    if (!truth) {
        ip = vm->frames[vm->fp - 1].code->code + target;
    } else {
        sp--;
        cvm_decref(vm, v);
    }
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_jump_if_false_or_pop(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                     CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue v = sp[-1];
    if (cvm_is_obj(v)) {
        uint8_t k = cvm_as_obj(v)->kind;
        if (CVM_UNLIKELY(k == CVM_OBJ_GO_PROXY || k == CVM_OBJ_INSTANCE || k == CVM_OBJ_WEAKREF)) {
            [[clang::musttail]] return cvm_op_jump_if_false_or_pop_cold(vm, ip, sp, locals, consts, inst);
        }
    }
    if (!cvm_val_truthy(v)) {
        ip = vm->frames[vm->fp - 1].code->code + target;
    } else {
        sp--;
        cvm_decref(vm, v);
    }
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_jump_if_true_or_pop_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                          CvmValue *locals, const CvmValue *consts,
                                                          uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue v = sp[-1];
    CvmValue *prev_sp = vm->sp_cursor;
    vm->sp_cursor = sp;
    bool truth = cvm_val_truthy_vm(vm, v);
    vm->sp_cursor = prev_sp;
    if (CVM_UNLIKELY(vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    if (truth) {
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
    if (cvm_is_obj(v)) {
        uint8_t k = cvm_as_obj(v)->kind;
        if (CVM_UNLIKELY(k == CVM_OBJ_GO_PROXY || k == CVM_OBJ_INSTANCE || k == CVM_OBJ_WEAKREF)) {
            [[clang::musttail]] return cvm_op_jump_if_true_or_pop_cold(vm, ip, sp, locals, consts, inst);
        }
    }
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
        CvmValue cv = cvm_compare_slow_at(vm, sp, locals, a, b, cmp_op);
        if (CVM_UNLIKELY(cv == CVM_UNBOUND && vm->exc_pending)) {
            [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
        }
        if (CVM_LIKELY(cv == CVM_TRUE || cv == CVM_FALSE)) {
            res = (cv == CVM_TRUE);
        } else {
            res = cvm_cmp_val_truthy_decref(vm, sp, locals, cv);
            if (CVM_UNLIKELY(vm->exc_pending)) {
                [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
            }
        }
    }
    if (res) {
        ip = vm->frames[vm->fp - 1].code->code + target;
    } else if ((*ip >> 24) == CVM_OP_NOP) {
        ip++;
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
    CvmValue b = consts[cidx]; /* borrowed */
    if (cmp_op == CVM_CMP_IN || cmp_op == CVM_CMP_NOT_IN) {
        if (cvm_is_obj(b)) {
            CvmObjHeader *hb = cvm_as_obj(b);
            if (hb->kind == CVM_OBJ_SET || hb->kind == CVM_OBJ_FROZENSET) {
                bool found = cvm_set_contains((const CvmSet *)hb, a);
                cvm_decref(vm, a);
                bool take = (cmp_op == CVM_CMP_IN) ? found : !found;
                if (!take) {
                    ip = (ip - 1) + rel;
                } else {
                    while ((*ip >> 24) == CVM_OP_NOP) ip++;
                }
                CVM_DISPATCH_NEXT();
            }
            if (hb->kind == CVM_OBJ_DICT) {
                CvmValue dummy = CVM_UNBOUND;
                bool found = (cvm_is_sstr(a) || (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_STRING))
                                 ? cvm_dict_get_str((CvmDict *)hb, a, &dummy)
                                 : cvm_dict_get((CvmDict *)hb, a, &dummy);
                cvm_decref(vm, a);
                bool take = (cmp_op == CVM_CMP_IN) ? found : !found;
                if (!take) {
                    ip = (ip - 1) + rel;
                } else {
                    while ((*ip >> 24) == CVM_OP_NOP) ip++;
                }
                CVM_DISPATCH_NEXT();
            }
            if (hb->kind == CVM_OBJ_TUPLE) {
                const CvmTuple *t = (const CvmTuple *)hb;
                uint32_t n = t->len;
                bool found = false;
                for (uint32_t i = 0; i < n; i++) {
                    if (a == t->items[i] || cvm_val_equal_vm(vm, a, t->items[i])) {
                        found = true;
                        break;
                    }
                }
                cvm_decref(vm, a);
                bool take = (cmp_op == CVM_CMP_IN) ? found : !found;
                if (!take) {
                    ip = (ip - 1) + rel;
                } else {
                    while ((*ip >> 24) == CVM_OP_NOP) ip++;
                }
                CVM_DISPATCH_NEXT();
            }
        }
    }
    if ((cmp_op == CVM_CMP_EQ || cmp_op == CVM_CMP_NEQ) &&
        cvm_is_obj(a) && cvm_is_obj(b) &&
        cvm_as_obj(a)->kind == CVM_OBJ_STRING && cvm_as_obj(b)->kind == CVM_OBJ_STRING) {
        const CvmString *sa = (const CvmString *)cvm_as_obj(a);
        const CvmString *sb = (const CvmString *)cvm_as_obj(b);
        bool eq = (sa == sb) || (sa->len == sb->len && sa->hash == sb->hash &&
                                 memcmp(sa->data, sb->data, sa->len) == 0);
        cvm_decref(vm, a);
        bool take = (cmp_op == CVM_CMP_EQ) ? eq : !eq;
        if (!take) {
            ip = (ip - 1) + rel;
        } else {
            while ((*ip >> 24) == CVM_OP_NOP) ip++;
        }
        CVM_DISPATCH_NEXT();
    }
    cvm_incref(b);
    CvmValue cv = cvm_compare_slow_at(vm, sp, locals, a, b, cmp_op);
    if (CVM_UNLIKELY(cv == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    bool take;
    if (CVM_LIKELY(cv == CVM_TRUE || cv == CVM_FALSE)) {
        take = (cv == CVM_TRUE);
    } else {
        take = cvm_cmp_val_truthy_decref(vm, sp, locals, cv);
        if (CVM_UNLIKELY(vm->exc_pending)) {
            [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
        }
    }
    if (!take) {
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
    CvmValue b = consts[cidx]; /* borrowed from consts[cidx]; zero incref/decref on hot limbs */
    bool res;
    if (cmp_op == CVM_CMP_IS || cmp_op == CVM_CMP_IS_NOT) {
        if (cvm_is_obj(a)) {
            CvmObjHeader *ha = cvm_as_obj(a);
            uint32_t rc = ha->refcnt;
            if (CVM_UNLIKELY((rc & CVM_OBJ_IMMORTAL) == 0 && rc == 1U)) {
                [[clang::musttail]] return cvm_op_cmp_const_jump_if_false_cold(vm, ip, sp, locals,
                                                                               consts, inst);
            }
            if ((rc & CVM_OBJ_IMMORTAL) == 0) {
                ha->refcnt = rc - 1U;
            }
        }
        sp--;
        res = (cmp_op == CVM_CMP_IS) ? (a == b) : (a != b);
        goto finish;
    }
    if (cvm_is_smi(a) && cvm_is_smi(b) && cmp_op <= CVM_CMP_GTE) {
        sp--;
        int64_t ia = cvm_as_smi(a), ib = cvm_as_smi(b);
        res = false;
        switch ((CvmCompareOp)cmp_op) {
        case CVM_CMP_LT:  res = (ia < ib); break;
        case CVM_CMP_LTE: res = (ia <= ib); break;
        case CVM_CMP_EQ:  res = (ia == ib); break;
        case CVM_CMP_NEQ: res = (ia != ib); break;
        case CVM_CMP_GT:  res = (ia > ib); break;
        case CVM_CMP_GTE: res = (ia >= ib); break;
        default:          break;
        }
        goto finish;
    }
    if ((cmp_op == CVM_CMP_EQ || cmp_op == CVM_CMP_NEQ) && !cvm_is_obj(a) && !cvm_is_obj(b)) {
        if (a == b) {
            sp--;
            res = (cmp_op == CVM_CMP_EQ);
            goto finish;
        }
        if ((cvm_is_smi(a) && cvm_is_smi(b)) ||
            cvm_is_sstr(a) || cvm_is_sstr(b) ||
            a == CVM_NONE || b == CVM_NONE ||
            (cvm_is_imm(a) && cvm_is_imm(b))) {
            sp--;
            res = (cmp_op == CVM_CMP_NEQ);
            goto finish;
        }
    }
    [[clang::musttail]] return cvm_op_cmp_const_jump_if_false_cold(vm, ip, sp, locals, consts, inst);
finish:
    if (!res) {
        ip = (ip - 1) + rel;
    } else if ((*ip >> 24) == CVM_OP_NOP) {
        ip++;
        if ((*ip >> 24) == CVM_OP_NOP) ip++;
    }
    CVM_DISPATCH_NEXT();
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
        CvmValue cv = cvm_compare_slow_at(vm, sp, locals, a, b, cmp_op);
        if (CVM_UNLIKELY(cv == CVM_UNBOUND && vm->exc_pending)) {
            [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
        }
        if (CVM_LIKELY(cv == CVM_TRUE || cv == CVM_FALSE)) {
            res = (cv == CVM_TRUE);
        } else {
            res = cvm_cmp_val_truthy_decref(vm, sp, locals, cv);
            if (CVM_UNLIKELY(vm->exc_pending)) {
                [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
            }
        }
    }
    if (res) {
        ip = (ip - 1) + rel;
    } else {
        while ((*ip >> 24) == CVM_OP_NOP) ip++;
    }
    CVM_DISPATCH_NEXT();
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_compare_fast_fast_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                        CvmValue *locals, const CvmValue *consts,
                                                        uint32_t inst) {
    uint8_t cmp_op = cvm_decode_argA(inst);
    uint8_t r1 = cvm_decode_argB(inst);
    uint8_t r2 = cvm_decode_argC(inst);
    CvmValue a = locals[r1];
    CvmValue b = locals[r2];
    if (CVM_UNLIKELY(a == CVM_UNBOUND)) {
        cvm_raise_unbound_local(vm, r1);
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    if (CVM_UNLIKELY(b == CVM_UNBOUND)) {
        cvm_raise_unbound_local(vm, r2);
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    cvm_incref(a);
    cvm_incref(b);
    CvmValue r = cvm_compare_slow_at(vm, sp, locals, a, b, cmp_op);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    *sp++ = r;
    while ((*ip >> 24) == CVM_OP_NOP) ip++;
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
        while ((*ip >> 24) == CVM_OP_NOP) ip++;
        CVM_DISPATCH_NEXT();
    }
    if (CVM_LIKELY(a != CVM_UNBOUND && b != CVM_UNBOUND)) {
        if (cmp_op == CVM_CMP_IS || cmp_op == CVM_CMP_IS_NOT) {
            bool eq = (a == b);
            *sp++ = cvm_from_bool(cmp_op == CVM_CMP_IS ? eq : !eq);
            while ((*ip >> 24) == CVM_OP_NOP) ip++;
            CVM_DISPATCH_NEXT();
        }
    }
    [[clang::musttail]] return cvm_op_compare_fast_fast_cold(vm, ip, sp, locals, consts, inst);
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_load_global_fast_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                       CvmValue *locals, const CvmValue *consts,
                                                       uint32_t inst) {
    uint8_t gidx = cvm_decode_argB(inst);
    uint8_t reg = cvm_decode_argC(inst);
    CvmValue name = consts[gidx];
    CvmCodeObject *co = (CvmCodeObject *)vm->frames[vm->fp - 1].code;
    CvmDict *gdict = vm->frames[vm->fp - 1].globals;
    CvmValue g = CVM_UNBOUND;
    if (gdict != NULL && cvm_dict_get_str(gdict, name, &g)) {
        if (CVM_UNLIKELY(cvm_val_is_lazy_import(g))) {
            CvmValue *rsp = vm->sp_cursor;
            CvmValue *rloc = vm->active_locals;
            vm->sp_cursor = sp;
            vm->active_locals = locals;
            g = cvm_resolve_lazy_import(vm, g, gdict, name);
            vm->sp_cursor = rsp;
            vm->active_locals = rloc;
            if (CVM_UNLIKELY(g == CVM_UNBOUND)) {
                if (vm->exc_pending) {
                    [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
                }
            }
        } else {
            cvm_incref(g);
        }
        cvm_global_ic_store(vm, ip, gdict, g);
    } else {
        CvmValue *prev_sp = vm->sp_cursor;
        CvmValue *prev_loc = vm->active_locals;
        vm->sp_cursor = sp;
        vm->active_locals = locals;
        g = cvm_load_global_slow(vm, name);
        vm->sp_cursor = prev_sp;
        vm->active_locals = prev_loc;
        if (CVM_UNLIKELY(g == CVM_UNBOUND && vm->exc_pending)) {
            [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
        }
        cvm_global_ic_store(vm, ip, gdict, g);
    }
    CvmValue lv = locals[reg];
    if (CVM_UNLIKELY(lv == CVM_UNBOUND && !cvm_local_is_comp_saved(co, reg))) {
        cvm_decref(vm, g);
        cvm_raise_unbound_local(vm, reg);
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    *sp++ = g;
    cvm_incref(lv);
    *sp++ = lv;
    if ((*ip >> 24) == CVM_OP_NOP) ip++;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_load_global_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                 CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    const CvmCallFrame *f = &vm->frames[vm->fp - 1];
    const CvmCodeObject *co = f->code;
    const CvmGlobalICEntry *ics = co->global_ic;
    if (CVM_LIKELY(ics != NULL)) {
        uint32_t pc = (uint32_t)((ip - 1) - co->code);
        const CvmGlobalICEntry *e = &ics[pc];
        CvmDict *gdict = f->globals;
        CvmValue lv = locals[cvm_decode_argC(inst)];
        if (CVM_LIKELY(lv != CVM_UNBOUND &&
                       e->valid &&
                       e->globals == gdict &&
                       e->gver == gdict->version &&
                       e->bver == ((vm->builtins != NULL) ? vm->builtins->version : 0))) {
            CvmValue g = e->cached_val;
            cvm_incref(g);
            cvm_incref(lv);
            sp[0] = g;
            sp[1] = lv;
            sp += 2;
            CVM_DISPATCH_NEXT_SKIP_NOP();
        }
    }
    [[clang::musttail]] return cvm_op_load_global_fast_cold(vm, ip, sp, locals, consts, inst);
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_subscr_fast_fast_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                       CvmValue *locals, const CvmValue *consts,
                                                       uint32_t inst) {
    uint8_t r1 = cvm_decode_argB(inst);
    uint8_t r2 = cvm_decode_argC(inst);
    CvmValue cont = locals[r1];
    CvmValue key = locals[r2];
    if (CVM_UNLIKELY(cont == CVM_UNBOUND)) {
        cvm_raise_unbound_local(vm, r1);
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    if (CVM_UNLIKELY(key == CVM_UNBOUND)) {
        cvm_raise_unbound_local(vm, r2);
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    cvm_incref(cont);
    cvm_incref(key);
    CvmValue r = cvm_call_binop_slow(vm, sp, locals, cvm_subscr_slow, cont, key);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    *sp++ = r;
    while ((*ip >> 24) == CVM_OP_NOP) ip++;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_subscr_fast_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                 CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    CvmValue cont = locals[cvm_decode_argB(inst)];
    CvmValue key = locals[cvm_decode_argC(inst)];
    if (CVM_LIKELY(cvm_is_obj(cont) && cvm_is_smi(key))) {
        int64_t idx = cvm_as_smi(key);
        const CvmObjHeader *h = cvm_as_obj(cont);
        if (CVM_LIKELY(idx >= 0)) {
            if (h->kind == CVM_OBJ_TUPLE && (uint64_t)idx < (uint64_t)((const CvmTuple *)h)->len) {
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
    [[clang::musttail]] return cvm_op_subscr_fast_fast_cold(vm, ip, sp, locals, consts, inst);
}

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_subscr_fast_const_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                        CvmValue *locals, const CvmValue *consts,
                                                        uint32_t inst) {
    uint8_t r1 = cvm_decode_argB(inst);
    CvmValue cont = locals[r1];
    if (CVM_UNLIKELY(cont == CVM_UNBOUND)) {
        cvm_raise_unbound_local(vm, r1);
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    CvmValue key = consts[cvm_decode_argC(inst)];
    cvm_incref(cont);
    cvm_incref(key);
    CvmValue r = cvm_call_binop_slow(vm, sp, locals, cvm_subscr_slow, cont, key);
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
            if (h->kind == CVM_OBJ_TUPLE && (uint64_t)idx < (uint64_t)((const CvmTuple *)h)->len) {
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
        else if (k == CVM_OBJ_MEMORYVIEW) {
            CvmMemoryView *sub = cvm_memoryview_slice(vm, (CvmMemoryView *)cvm_as_obj(cont), start, stop, CVM_NONE);
            r = (sub != NULL) ? cvm_from_obj(sub) : CVM_UNBOUND;
        } else if (k == CVM_OBJ_BYTES || k == CVM_OBJ_BYTEARRAY) {
            const uint8_t *bp = NULL; uint32_t blen = 0;
            cvm_bytes_view(cont, &bp, &blen);
            r = cvm_bytes_slice(vm, bp, blen, start, stop, CVM_NONE, k == CVM_OBJ_BYTEARRAY);
        } else if (k == CVM_OBJ_INSTANCE) {
            CvmSlice *sl = cvm_slice_new(vm, start, stop, CVM_NONE);
            cvm_incref(cont);
            r = cvm_subscr_slow(vm, cont, cvm_from_obj(sl));
        } else if (k == CVM_OBJ_GO_PROXY) {
            CvmSlice *sl = cvm_slice_new(vm, start, stop, CVM_NONE);
            r = cvm_proxy_getitem(vm, (CvmGoProxy *)cvm_as_obj(cont), cvm_from_obj(sl));
            cvm_decref(vm, cvm_from_obj(sl));
        } else cvm_set_exception(vm, "TypeError", "object is not sliceable");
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
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue r = cvm_binary_slice_helper(vm, cont, start, stop);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    *sp++ = r;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static bool cvm_delete_subscr_helper(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                    CvmValue cont, CvmValue key) {
    bool ok = false;
    if (cvm_is_obj(cont)) {
        uint8_t k = cvm_as_obj(cont)->kind;
        if (k == CVM_OBJ_LIST) {
            ok = cvm_list_delitem(vm, (CvmList *)cvm_as_obj(cont), key);
        } else if (k == CVM_OBJ_BYTEARRAY) {
            ok = cvm_bytearray_delitem(vm, (CvmByteArray *)cvm_as_obj(cont), key);
        } else if (k == CVM_OBJ_DICT) {
            if (dict_key_unhashable(key)) {
                cvm_set_exception(vm, "TypeError", "unhashable type");
            } else {
                ok = cvm_dict_del(vm, (CvmDict *)cvm_as_obj(cont), key);
                if (!ok) cvm_set_exception(vm, "KeyError", "key not found");
            }
        } else if (k == CVM_OBJ_GO_PROXY) {
            ok = cvm_proxy_delitem(vm, (CvmGoProxy *)cvm_as_obj(cont), key);
        } else if (k == CVM_OBJ_INSTANCE) {
            CvmInstance *inst = (CvmInstance *)cvm_as_obj(cont);
            CvmValue k_di = cvm_string_new(vm, "__delitem__", 11);
            CvmValue fn = cvm_type_lookup_mro(inst->type, k_di);
            cvm_decref(vm, k_di);
            if (fn != CVM_UNBOUND) {
                CvmValue *prev_sp = vm->sp_cursor;
                CvmValue *prev_loc = vm->active_locals;
                if (sp != NULL) {
                    vm->sp_cursor = sp;
                    vm->active_locals = locals;
                }
                CvmValue dargs[2] = { cont, key };
                CvmValue r = cvm_call_value(vm, fn, dargs, 2, NULL);
                vm->sp_cursor = prev_sp;
                vm->active_locals = prev_loc;
                cvm_decref(vm, cont);
                cvm_decref(vm, key);
                if (r == CVM_UNBOUND && vm->exc_pending) return false;
                if (r != CVM_UNBOUND) cvm_decref(vm, r);
                return true;
            }
            if (inst->base_val != CVM_UNBOUND) {
                CvmValue bv = inst->base_val;
                cvm_incref(bv);
                cvm_decref(vm, cont);
                return cvm_delete_subscr_helper(vm, sp, locals, bv, key);
            }
            cvm_set_exception(vm, "TypeError", "object does not support item deletion");
            ok = false;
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
    if (CVM_UNLIKELY(!cvm_delete_subscr_helper(vm, sp, locals, cont, key))) {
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

CVM_COLD_HELPER static bool cvm_list_extend_helper(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                   CvmValue lst_v, CvmValue iterable) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    bool ok = cvm_list_extend_iter(vm, (CvmList *)cvm_as_obj(lst_v), iterable);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    cvm_decref(vm, iterable);
    return ok;
}

CVM_OP_CC CvmValue cvm_op_list_extend(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t offset = cvm_decode_argBx(inst);
    CvmValue iterable = *--sp;
    CvmValue lst_v = sp[-offset];
    if (CVM_UNLIKELY(!cvm_list_extend_helper(vm, sp, locals, lst_v, iterable))) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_list_to_tuple_helper(CvmVM *vm, CvmValue lst_v) {
    CvmList *lst = (CvmList *)cvm_as_obj(lst_v);
    CvmTuple *t = cvm_tuple_new(vm, lst->len);
    for (uint32_t i = 0; i < lst->len; i++) {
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
        if (!cvm_dict_unpack_mapping(vm, d, m)) {
            for (uint16_t j = i; j < count; j++) cvm_decref(vm, base[j]);
            cvm_decref(vm, cvm_from_obj(d));
            return CVM_UNBOUND;
        }
        cvm_decref(vm, m);
    }
    return cvm_from_obj(d);
}

CVM_OP_CC CvmValue cvm_op_build_map_unpack(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                 CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t count = cvm_decode_argBx(inst);
    CvmValue *base = sp - count;
    CvmValue *prev_sp = vm->sp_cursor;
    vm->sp_cursor = sp;
    CvmValue r = cvm_build_map_unpack_helper(vm, base, count);
    vm->sp_cursor = prev_sp;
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
        char msg[96];
        snprintf(msg, sizeof(msg), "wrong number of values to unpack (got %u, expected %u)", tmp->len, (unsigned)count);
        cvm_decref(vm, cvm_from_obj(tmp));
        cvm_set_exception(vm, "ValueError", msg);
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
        if (h->kind == CVM_OBJ_TUPLE && ((const CvmTuple *)h)->len == count) {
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
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    bool ok = cvm_unpack_sequence_helper(vm, seq, sp, count);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    if (CVM_UNLIKELY(!ok)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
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
    if (CVM_LIKELY(cvm_is_obj(seq))) {
        const CvmObjHeader *h = cvm_as_obj(seq);
        if (h->kind == CVM_OBJ_TUPLE && ((const CvmTuple *)h)->len == 2U) {
            const CvmTuple *t = (const CvmTuple *)h;
            CvmValue v0 = t->items[0];
            CvmValue v1 = t->items[1];
            cvm_incref(v0);
            cvm_incref(v1);
            cvm_decref(vm, seq);
            CvmValue old0 = locals[r0]; locals[r0] = v0; cvm_decref(vm, old0);
            CvmValue old1 = locals[r1]; locals[r1] = v1; cvm_decref(vm, old1);
            while ((*ip >> 24) == CVM_OP_NOP) ip++;
            CVM_DISPATCH_NEXT();
        }
        if (h->kind == CVM_OBJ_LIST && ((const CvmList *)h)->len == 2U) {
            const CvmList *lst = (const CvmList *)h;
            CvmValue v0 = lst->items[0];
            CvmValue v1 = lst->items[1];
            cvm_incref(v0);
            cvm_incref(v1);
            cvm_decref(vm, seq);
            CvmValue old0 = locals[r0]; locals[r0] = v0; cvm_decref(vm, old0);
            CvmValue old1 = locals[r1]; locals[r1] = v1; cvm_decref(vm, old1);
            while ((*ip >> 24) == CVM_OP_NOP) ip++;
            CVM_DISPATCH_NEXT();
        }
    }
    CvmValue pair[2];
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    bool ok = cvm_unpack_sequence_helper(vm, seq, pair, 2);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    if (CVM_UNLIKELY(!ok)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    /* pair[1] is item 0, pair[0] is item 1 */
    CvmValue old0 = locals[r0]; locals[r0] = pair[1]; cvm_decref(vm, old0);
    CvmValue old1 = locals[r1]; locals[r1] = pair[0]; cvm_decref(vm, old1);
    while ((*ip >> 24) == CVM_OP_NOP) ip++;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_unpack_3_fast(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint8_t r0 = cvm_decode_argA(inst);
    uint8_t r1 = cvm_decode_argB(inst);
    uint8_t r2 = cvm_decode_argC(inst);
    CvmValue seq = *--sp;
    CvmValue triple[3];
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    bool ok = cvm_unpack_sequence_helper(vm, seq, triple, 3);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    if (CVM_UNLIKELY(!ok)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    CvmValue old0 = locals[r0]; locals[r0] = triple[2]; cvm_decref(vm, old0);
    CvmValue old1 = locals[r1]; locals[r1] = triple[1]; cvm_decref(vm, old1);
    CvmValue old2 = locals[r2]; locals[r2] = triple[0]; cvm_decref(vm, old2);
    while ((*ip >> 24) == CVM_OP_NOP) ip++;
    CVM_DISPATCH_NEXT();
}

/* --- f-string Formatting (OP_FORMAT_VALUE & OP_BUILD_STRING) --- */

CVM_COLD_HELPER static CvmValue cvm_format_value_helper(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                        CvmValue val, CvmValue spec, uint8_t conv) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue r = cvm_format_value(vm, val, spec, conv);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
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
    CvmValue r = cvm_format_value_helper(vm, sp, locals, val, spec, conv);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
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
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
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
    if (total <= 7U) {
        char buf[8];
        size_t pos = 0;
        for (uint16_t i = 0; i < count; i++) {
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            cvm_str_view(base[i], tmp, &p, &l);
            if (l > 0) memcpy(buf + pos, p, l);
            pos += l;
            cvm_decref(vm, base[i]);
        }
        return cvm_string_new(vm, buf, (uint32_t)pos);
    }
    char *data = NULL;
    CvmValue res = cvm_string_alloc_uninit(vm, (uint32_t)total, &data);
    size_t pos = 0;
    for (uint16_t i = 0; i < count; i++) {
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        cvm_str_view(base[i], tmp, &p, &l);
        if (l > 0) memcpy(data + pos, p, l);
        pos += l;
        cvm_decref(vm, base[i]);
    }
    cvm_string_finalize(res);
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

CVM_COLD_HELPER static CvmValue cvm_get_iter_helper(CvmVM *vm, CvmValue *sp, CvmValue *locals, CvmValue obj) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue it = cvm_get_iter(vm, obj);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    cvm_decref(vm, obj);
    return it;
}

CVM_OP_CC CvmValue cvm_op_get_iter(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                         CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue obj = *--sp;
    CvmValue it = cvm_get_iter_helper(vm, sp, locals, obj);
    if (CVM_UNLIKELY(it == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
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
        if (kind == CVM_ITER_TUPLE) {
            const CvmTuple *t = (const CvmTuple *)cvm_as_obj(it->target);
            if (it->index < (int64_t)t->len) {
                CvmValue v = t->items[it->index++];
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

__attribute__((noinline, cold))
CVM_OP_CC static CvmValue cvm_op_for_iter_unpack2_cold(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                                       CvmValue *locals, const CvmValue *consts,
                                                       uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue iter_v = sp[-1];
    bool exhausted = false;
    CvmValue item = cvm_for_iter_slow(vm, sp, locals, iter_v, &exhausted);
    if (exhausted) {
        sp--;
        cvm_decref(vm, iter_v);
        ip = vm->frames[vm->fp - 1].code->code + target;
        CVM_DISPATCH_NEXT();
    }
    if (CVM_UNLIKELY(item == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    if (CVM_LIKELY(cvm_is_obj(item))) {
        const CvmObjHeader *h = cvm_as_obj(item);
        if (h->kind == CVM_OBJ_TUPLE && ((const CvmTuple *)h)->len == 2U) {
            const CvmTuple *t = (const CvmTuple *)h;
            CvmValue v1 = t->items[1];
            CvmValue v0 = t->items[0];
            cvm_incref(v1);
            cvm_incref(v0);
            cvm_decref(vm, item);
            sp[0] = v1;
            sp[1] = v0;
            sp += 2;
            CVM_DISPATCH_NEXT_SKIP_NOP();
        }
    }
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    bool ok = cvm_unpack_sequence_helper(vm, item, sp, 2);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    if (CVM_UNLIKELY(!ok)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    sp += 2;
    CVM_DISPATCH_NEXT_SKIP_NOP();
}

CVM_OP_CC CvmValue cvm_op_for_iter_unpack2(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                           CvmValue *locals, const CvmValue *consts,
                                           uint32_t inst) {
    uint16_t target = cvm_decode_argBx(inst);
    CvmValue iter_v = sp[-1];
    if (CVM_LIKELY(cvm_is_obj(iter_v) && cvm_as_obj(iter_v)->kind == CVM_OBJ_ITER)) {
        CvmIter *it = (CvmIter *)cvm_as_obj(iter_v);
        uint8_t kind = (uint8_t)(it->hdr.aux & 0xFFU);
        if (kind == CVM_ITER_LIST) {
            const CvmList *lst = (const CvmList *)cvm_as_obj(it->target);
            if (CVM_LIKELY(it->index < (int64_t)lst->len)) {
                CvmValue item = lst->items[it->index];
                if (CVM_LIKELY(cvm_is_obj(item) && cvm_as_obj(item)->kind == CVM_OBJ_TUPLE &&
                               ((const CvmTuple *)cvm_as_obj(item))->len == 2U)) {
                    it->index++;
                    const CvmTuple *t = (const CvmTuple *)cvm_as_obj(item);
                    CvmValue v1 = t->items[1];
                    CvmValue v0 = t->items[0];
                    cvm_incref(v1);
                    cvm_incref(v0);
                    sp[0] = v1;
                    sp[1] = v0;
                    sp += 2;
                    CVM_DISPATCH_NEXT_SKIP_NOP();
                }
            } else {
                uint32_t rc = it->hdr.refcnt;
                if (CVM_LIKELY((rc & CVM_OBJ_IMMORTAL) != 0 || rc > 1U)) {
                    if ((rc & CVM_OBJ_IMMORTAL) == 0) it->hdr.refcnt = rc - 1U;
                    sp--;
                    ip = vm->frames[vm->fp - 1].code->code + target;
                    CVM_DISPATCH_NEXT();
                }
            }
        } else if (kind == CVM_ITER_TUPLE) {
            const CvmTuple *tp = (const CvmTuple *)cvm_as_obj(it->target);
            if (CVM_LIKELY(it->index < (int64_t)tp->len)) {
                CvmValue item = tp->items[it->index];
                if (CVM_LIKELY(cvm_is_obj(item) && cvm_as_obj(item)->kind == CVM_OBJ_TUPLE &&
                               ((const CvmTuple *)cvm_as_obj(item))->len == 2U)) {
                    it->index++;
                    const CvmTuple *t = (const CvmTuple *)cvm_as_obj(item);
                    CvmValue v1 = t->items[1];
                    CvmValue v0 = t->items[0];
                    cvm_incref(v1);
                    cvm_incref(v0);
                    sp[0] = v1;
                    sp[1] = v0;
                    sp += 2;
                    CVM_DISPATCH_NEXT_SKIP_NOP();
                }
            } else {
                uint32_t rc = it->hdr.refcnt;
                if (CVM_LIKELY((rc & CVM_OBJ_IMMORTAL) != 0 || rc > 1U)) {
                    if ((rc & CVM_OBJ_IMMORTAL) == 0) it->hdr.refcnt = rc - 1U;
                    sp--;
                    ip = vm->frames[vm->fp - 1].code->code + target;
                    CVM_DISPATCH_NEXT();
                }
            }
        }
    }
    [[clang::musttail]] return cvm_op_for_iter_unpack2_cold(vm, ip, sp, locals, consts, inst);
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

/* --- Module Imports (OP_IMPORT_NAME, OP_IMPORT_FROM, OP_IMPORT_STAR) --- */

CVM_COLD_HELPER static CvmValue cvm_import_name_helper(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                       CvmValue name, uint8_t argA) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    uint8_t level = argA & 0x7FU;
    bool return_leaf = (argA & 0x80U) != 0;
    CvmDict *g = (vm->fp > 0 && vm->frames[vm->fp - 1].globals != NULL)
                     ? vm->frames[vm->fp - 1].globals
                     : vm->globals;
    CvmValue mod = cvm_import_name_ex(vm, name, level, return_leaf, g);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return mod;
}

CVM_OP_CC CvmValue cvm_op_import_name(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    uint8_t argA = cvm_decode_argA(inst);
    CvmValue mod = cvm_import_name_helper(vm, sp, locals, consts[bx], argA);
    if (CVM_UNLIKELY(mod == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    *sp++ = mod;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_import_from_helper(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                       CvmValue mod, CvmValue sym) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmDict *g = (vm->fp > 0 && vm->frames[vm->fp - 1].globals != NULL)
                     ? vm->frames[vm->fp - 1].globals
                     : vm->globals;
    CvmValue v = cvm_import_from_ex(vm, mod, sym, g);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return v;
}

CVM_OP_CC CvmValue cvm_op_import_from(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    CvmValue v = cvm_import_from_helper(vm, sp, locals, sp[-1], consts[bx]);
    if (CVM_UNLIKELY(v == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static bool cvm_import_star_helper(CvmVM *vm, CvmValue *sp, CvmValue *locals,
                                                   CvmValue mod) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmDict *g = (vm->fp > 0 && vm->frames[vm->fp - 1].globals != NULL)
                     ? vm->frames[vm->fp - 1].globals
                     : vm->globals;
    bool ok = cvm_import_star_ex(vm, mod, g);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    cvm_decref(vm, mod);
    return ok;
}

CVM_OP_CC CvmValue cvm_op_import_star(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue mod = *--sp;
    if (CVM_UNLIKELY(!cvm_import_star_helper(vm, sp, locals, mod))) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    CVM_DISPATCH_NEXT();
}

/* --- Closure, Deletion, Exception, Call-Ex & Generator Opcode Handlers --- */

CVM_COLD_HELPER static void cvm_raise_unbound_deref(CvmVM *vm, uint16_t bx) {
    const CvmCodeObject *co = (vm->fp > 0) ? vm->frames[vm->fp - 1].code : NULL;
    if (co != NULL && bx < co->cellvars_len) {
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        if (cvm_str_view(co->cellvars[bx], tmp, &p, &l)) {
            char buf[192];
            snprintf(buf, sizeof(buf), "cannot access local variable '%.*s' where it is not associated with a value",
                     (int)(l < 100 ? l : 100), p);
            cvm_set_exception(vm, "UnboundLocalError", buf);
            return;
        }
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
    if (CVM_LIKELY(f->cells != NULL && bx < f->num_cells)) {
        CvmValue cell_v = f->cells[bx];
        if (CVM_LIKELY(cvm_is_obj(cell_v))) {
            CvmCell *cell = (CvmCell *)cvm_as_obj(cell_v);
            if (CVM_LIKELY(cell->hdr.kind == CVM_OBJ_CELL)) {
                CvmValue v = cell->val;
                if (CVM_LIKELY(v != CVM_UNBOUND)) {
                    cvm_incref(v);
                    *sp++ = v;
                    CVM_DISPATCH_NEXT();
                }
            }
        }
    }
    cvm_raise_unbound_deref(vm, bx);
    [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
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
        CvmDict *md = (CvmDict *)cvm_as_obj(mapping);
        if (cvm_dict_get(md, name, &out)) {
            if (CVM_UNLIKELY(cvm_val_is_lazy_import(out))) {
                CvmValue r = cvm_resolve_lazy_import(vm, out, md, name);
                cvm_decref(vm, mapping);
                return r;
            }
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
        if (CVM_UNLIKELY(cvm_val_is_lazy_import(out))) {
            return cvm_resolve_lazy_import(vm, out, g, name);
        }
        cvm_incref(out);
        return out;
    }
    if (vm->fp > 0) {
        CvmValue gobj = vm->frames[vm->fp - 1].globals_obj;
        if (gobj != CVM_UNBOUND && cvm_is_obj(gobj) && cvm_as_obj(gobj)->kind == CVM_OBJ_INSTANCE) {
            CvmValue km = cvm_string_new(vm, "__missing__", 11);
            CvmValue mfn = cvm_type_lookup_mro(((CvmInstance *)cvm_as_obj(gobj))->type, km);
            cvm_decref(vm, km);
            if (mfn != CVM_UNBOUND) {
                CvmValue margs[2] = { gobj, name };
                CvmValue r = cvm_call_value(vm, mfn, margs, 2, NULL);
                if (r != CVM_UNBOUND) return r;
                if (vm->exc_pending && vm->exc_val != CVM_UNBOUND &&
                    cvm_exc_matches(vm, vm->exc_val, cvm_from_obj(vm->type_key_error))) {
                    cvm_clear_exception(vm);
                } else if (vm->exc_pending) {
                    return CVM_UNBOUND;
                }
            }
        }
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
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue v = cvm_load_from_dict_or_globals_helper(vm, mapping, consts[bx]);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    if (CVM_UNLIKELY(v == CVM_UNBOUND && vm->exc_pending)) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
    }
    *sp++ = v;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_load_from_dict_or_deref_helper(CvmVM *vm, CvmValue mapping,
                                                                   CvmValue name, uint8_t cell_idx) {
    CvmValue out = CVM_UNBOUND;
    if (cvm_is_obj(mapping) && cvm_as_obj(mapping)->kind == CVM_OBJ_DICT) {
        CvmDict *md = (CvmDict *)cvm_as_obj(mapping);
        if (cvm_dict_get(md, name, &out)) {
            if (CVM_UNLIKELY(cvm_val_is_lazy_import(out))) {
                CvmValue r = cvm_resolve_lazy_import(vm, out, md, name);
                cvm_decref(vm, mapping);
                return r;
            }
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
    locals[bx] = CVM_UNBOUND;
    if (old != CVM_UNBOUND) {
        cvm_decref(vm, old);
    }
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static bool cvm_delete_global_helper(CvmVM *vm, CvmValue name) {
    CvmCallFrame *f = (vm->fp > 0) ? &vm->frames[vm->fp - 1] : NULL;
    CvmDict *g = (f != NULL && f->globals != NULL) ? f->globals : vm->globals;
    if (g != NULL && cvm_dict_del(vm, g, name)) {
        return true;
    }
    /* Compiler emits OP_DELETE_GLOBAL for `del` on nonlocal / cell variables. */
    if (f != NULL && f->cells != NULL && f->code != NULL) {
        const CvmCodeObject *co = f->code;
        for (uint32_t i = 0; i < co->cellvars_len && i < f->num_cells; i++) {
            if (cvm_val_equal(co->cellvars[i], name)) {
                CvmValue cv = f->cells[i];
                if (cvm_is_obj(cv) && cvm_as_obj(cv)->kind == CVM_OBJ_CELL) {
                    CvmCell *cell = (CvmCell *)cvm_as_obj(cv);
                    if (cell->val != CVM_UNBOUND) {
                        CvmValue old = cell->val;
                        cell->val = CVM_UNBOUND;
                        cvm_decref(vm, old);
                        return true;
                    }
                }
            }
        }
        for (uint32_t i = 0; i < co->freevars_len && (co->cellvars_len + i) < f->num_cells; i++) {
            if (cvm_val_equal(co->freevars[i], name)) {
                CvmValue cv = f->cells[co->cellvars_len + i];
                if (cvm_is_obj(cv) && cvm_as_obj(cv)->kind == CVM_OBJ_CELL) {
                    CvmCell *cell = (CvmCell *)cvm_as_obj(cv);
                    if (cell->val != CVM_UNBOUND) {
                        CvmValue old = cell->val;
                        cell->val = CVM_UNBOUND;
                        cvm_decref(vm, old);
                        return true;
                    }
                }
            }
        }
    }
    cvm_set_exception(vm, "NameError", "name is not defined");
    return false;
}

CVM_OP_CC CvmValue cvm_op_delete_global(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                              CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t bx = cvm_decode_argBx(inst);
    if (CVM_UNLIKELY(!cvm_delete_global_helper(vm, consts[bx]))) {
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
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
        [[clang::musttail]] return cvm_unwind_exception(vm, ip, sp, locals, consts, 0U);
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
        CvmInstance *einst = (CvmInstance *)cvm_as_obj(exc_inst);
        CvmValue k_cause = cvm_string_new(vm, "__cause__", 9);
        cvm_instance_set_slot(vm, einst, k_cause, cause_inst, NULL, NULL);
        cvm_decref(vm, k_cause);
        CvmValue k_sup = cvm_string_new(vm, "__suppress_context__", 20);
        cvm_instance_set_slot(vm, einst, k_sup, CVM_TRUE, NULL, NULL);
        cvm_decref(vm, k_sup);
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

CVM_COLD_HELPER static bool cvm_check_exc_match_star_helper(CvmVM *vm, CvmValue exc, CvmValue target,
                                                            CvmValue *out_rest, CvmValue *out_matched) {
    *out_rest = CVM_NONE;
    *out_matched = CVM_NONE;
    if (cvm_excgroup_is_group(vm, exc)) {
        CvmValue match = CVM_NONE, rest = CVM_NONE;
        if (!cvm_excgroup_split(vm, exc, target, &match, &rest)) return false;
        if (match == CVM_NONE) {
            if (rest != CVM_NONE) cvm_decref(vm, rest);
            return true;
        }
        *out_rest = rest;
        *out_matched = match;
        return true;
    }
    if (cvm_exc_matches(vm, exc, target)) {
        *out_rest = CVM_NONE;
        *out_matched = exc;
        cvm_incref(exc);
        return true;
    }
    return true;
}

CVM_OP_CC CvmValue cvm_op_check_exc_match_star(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                               CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)ip;
    (void)consts;
    (void)inst;
    CvmValue target = sp[-1];
    CvmValue exc = sp[-2];
    bool is_group = cvm_excgroup_is_group(vm, exc);
    CvmValue rest = CVM_NONE, matched = CVM_NONE;
    if (!cvm_check_exc_match_star_helper(vm, exc, target, &rest, &matched)) {
        cvm_decref(vm, exc);
        cvm_decref(vm, target);
        sp -= 2;
        return cvm_unwind_all(vm, sp, locals);
    }
    if (matched == CVM_NONE) {
        cvm_decref(vm, target);
        cvm_incref(CVM_FALSE);
        sp[-1] = CVM_FALSE;
        CVM_DISPATCH_NEXT();
    }
    (void)is_group;
    cvm_decref(vm, exc);
    cvm_decref(vm, target);
    cvm_incref(rest);
    sp[-2] = rest;
    sp[-1] = matched;
    cvm_incref(CVM_TRUE);
    *sp++ = CVM_TRUE;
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


typedef struct {
    CvmValue item;
    bool exhausted;
} CvmIterStep;

CVM_COLD_HELPER static CvmIterStep cvm_iter_step(CvmVM *vm, CvmValue it) {
    CvmIterStep s;
    s.exhausted = false;
    s.item = cvm_iter_next(vm, it, &s.exhausted);
    return s;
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
        pos_len = t->len;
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
            CvmIterStep step = cvm_iter_step(vm, it);
            if (step.exhausted) break;
            CvmValue item = step.item;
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

CVM_PRESERVE_MOST static CvmValue cvm_gen_yield_suspend(CvmVM *vm, const uint32_t *ip,
                                                         CvmValue *sp, CvmValue *locals,
                                                         CvmGenerator *gen, CvmValue yv) {
    CvmCallFrame *f = &vm->frames[vm->fp - 1];
    uint32_t nslots = (uint32_t)(sp - locals);
    CvmValue *buf = cvm_gen_ensure_frame_buf(vm, gen, nslots);
    if (nslots > 0) {
        memcpy(buf, locals, (size_t)nslots * sizeof(CvmValue));
    }
    gen->saved_sp_len = nslots;
    gen->saved_ip = (uint32_t)(ip - f->code->code);
    gen->suspend_await = 0;
    gen->state = CVM_GEN_SUSPENDED;
    if (CVM_UNLIKELY(vm->exc_top_fp == vm->fp || vm->active_exc != CVM_UNBOUND)) {
        cvm_gen_exc_detach(vm, gen);
    }
    vm->fp--;
    return yv;
}

CVM_OP_CC CvmValue cvm_op_yield_value(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                            CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue yv = *--sp;
    CvmGenerator *gen = vm->frames[vm->fp - 1].active_gen;
    if (CVM_LIKELY(gen != NULL)) {
        return cvm_gen_yield_suspend(vm, ip, sp, locals, gen, yv);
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
        gen->suspend_await = 0;
        gen->state = CVM_GEN_SUSPENDED;
        if (CVM_UNLIKELY(vm->exc_top_fp == vm->fp || vm->active_exc != CVM_UNBOUND)) {
            cvm_gen_exc_detach(vm, gen);
        }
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

/* --- Async/Await & Structural Pattern Matching Opcode Handlers --- */

CVM_COLD_HELPER static CvmValue cvm_get_awaitable_helper(CvmVM *vm, CvmValue *sp, CvmValue *locals, CvmValue obj) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue res = obj;
    if (cvm_is_obj(obj)) {
        uint8_t k = cvm_as_obj(obj)->kind;
        if (k == CVM_OBJ_COROUTINE || k == CVM_OBJ_GO_PROXY || k == CVM_OBJ_ASYNCGEN_STEP) {
            vm->sp_cursor = prev_sp;
            vm->active_locals = prev_loc;
            return obj;
        }
        if (k == CVM_OBJ_INSTANCE) {
            CvmValue ka = cvm_string_new(vm, "__await__", 9);
            CvmValue fn = cvm_type_lookup_mro(((CvmInstance *)cvm_as_obj(obj))->type, ka);
            cvm_decref(vm, ka);
            if (fn != CVM_UNBOUND) {
                res = cvm_call_value(vm, fn, &obj, 1, NULL);
                cvm_decref(vm, obj);
                vm->sp_cursor = prev_sp;
                vm->active_locals = prev_loc;
                return res;
            }
        }
    }
    cvm_decref(vm, obj);
    cvm_set_exception(vm, "TypeError", "object can't be used in 'await' expression");
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return CVM_UNBOUND;
}

CVM_OP_CC CvmValue cvm_op_get_awaitable(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                        CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue obj = *--sp;
    CvmValue aw = cvm_get_awaitable_helper(vm, sp, locals, obj);
    if (CVM_UNLIKELY(aw == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = aw;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_await_helper(CvmVM *vm, CvmValue *sp, CvmValue *locals, CvmValue aw) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue res = CVM_UNBOUND;
    if (cvm_is_obj(aw) && cvm_as_obj(aw)->kind == CVM_OBJ_COROUTINE) {
        res = cvm_coro_run_sync(vm, (CvmGenerator *)cvm_as_obj(aw));
    } else if (cvm_is_obj(aw) && cvm_as_obj(aw)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue kr = cvm_string_new(vm, "result", 6);
        CvmValue rfn = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(aw), kr);
        cvm_decref(vm, kr);
        if (rfn != CVM_UNBOUND) {
            res = cvm_call_value(vm, rfn, NULL, 0, NULL);
            cvm_decref(vm, rfn);
        }
    } else {
        bool ex = false;
        res = cvm_iter_next(vm, aw, &ex);
        if (ex) res = CVM_NONE;
    }
    cvm_decref(vm, aw);
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return res;
}

CVM_COLD_HELPER static CvmValue cvm_suspend_coro_await(CvmVM *vm, const uint32_t *ip,
                                                       CvmValue *sp, CvmValue *locals,
                                                       CvmGenerator *gen, CvmValue aw) {
    CvmCallFrame *f = &vm->frames[vm->fp - 1];
    uint32_t nslots = (uint32_t)(sp - locals);
    CvmValue *buf = cvm_gen_ensure_frame_buf(vm, gen, nslots);
    if (nslots > 0) {
        memcpy(buf, locals, (size_t)nslots * sizeof(CvmValue));
    }
    gen->saved_sp_len = nslots;
    gen->saved_ip = (uint32_t)(ip - f->code->code);
    gen->suspend_await = 1;
    gen->state = CVM_GEN_SUSPENDED;
    if (CVM_UNLIKELY(vm->exc_top_fp == vm->fp || vm->active_exc != CVM_UNBOUND)) {
        cvm_gen_exc_detach(vm, gen);
    }
    vm->fp--;
    return aw;
}

CVM_OP_CC CvmValue cvm_op_await(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue aw = *--sp;
    if (vm->fp > 0 && cvm_is_obj(aw)) {
        uint8_t ak = cvm_as_obj(aw)->kind;
        CvmCallFrame *cf = &vm->frames[vm->fp - 1];
        CvmGenerator *gen = cf->active_gen;
        if (gen != NULL && (gen->hdr.kind == CVM_OBJ_COROUTINE || gen->hdr.kind == CVM_OBJ_ASYNC_GEN) &&
            (ak == CVM_OBJ_COROUTINE || ak == CVM_OBJ_GO_PROXY || ak == CVM_OBJ_ASYNCGEN_STEP)) {
            return cvm_suspend_coro_await(vm, ip, sp, locals, gen, aw);
        }
    }
    CvmValue res = cvm_await_helper(vm, sp, locals, aw);
    if (CVM_UNLIKELY(res == CVM_UNBOUND && vm->exc_pending)) {
        return cvm_unwind_all(vm, sp, locals);
    }
    *sp++ = res;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_get_aiter_helper(CvmVM *vm, CvmValue *sp, CvmValue *locals, CvmValue obj) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue k = cvm_string_new(vm, "__aiter__", 9);
    CvmValue fn = cvm_getattr(vm, obj, k);
    cvm_decref(vm, k);
    cvm_decref(vm, obj);
    CvmValue res = CVM_UNBOUND;
    if (fn != CVM_UNBOUND) {
        res = cvm_call_value(vm, fn, NULL, 0, NULL);
        cvm_decref(vm, fn);
    }
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return res;
}

CVM_OP_CC CvmValue cvm_op_get_aiter(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                    CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue obj = *--sp;
    CvmValue r = cvm_get_aiter_helper(vm, sp, locals, obj);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) return cvm_unwind_all(vm, sp, locals);
    *sp++ = r;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_get_anext_helper(CvmVM *vm, CvmValue *sp, CvmValue *locals, CvmValue aiter) {
    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = sp;
    vm->active_locals = locals;
    CvmValue k = cvm_string_new(vm, "__anext__", 9);
    CvmValue fn = cvm_getattr(vm, aiter, k);
    cvm_decref(vm, k);
    CvmValue res = CVM_UNBOUND;
    if (fn != CVM_UNBOUND) {
        res = cvm_call_value(vm, fn, NULL, 0, NULL);
        cvm_decref(vm, fn);
    }
    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    return res;
}

CVM_OP_CC CvmValue cvm_op_get_anext(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                    CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue aiter = sp[-1];
    CvmValue r = cvm_get_anext_helper(vm, sp, locals, aiter);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        cvm_decref(vm, aiter);
        return cvm_unwind_all(vm, sp, locals);
    }
    cvm_decref(vm, aiter);
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_match_sequence(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                         CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue v = sp[-1];
    bool ok = cvm_is_obj(v) && (cvm_as_obj(v)->kind == CVM_OBJ_LIST || cvm_as_obj(v)->kind == CVM_OBJ_TUPLE);
    *sp++ = cvm_from_bool(ok);
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_match_mapping(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                        CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue v = sp[-1];
    bool ok = cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_DICT;
    *sp++ = cvm_from_bool(ok);
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_match_keys_helper(CvmVM *vm, CvmValue subj, CvmValue keys_tup) {
    if (!cvm_is_obj(subj) || cvm_as_obj(subj)->kind != CVM_OBJ_DICT ||
        !cvm_is_obj(keys_tup) || cvm_as_obj(keys_tup)->kind != CVM_OBJ_TUPLE) {
        return CVM_NONE;
    }
    CvmDict *d = (CvmDict *)cvm_as_obj(subj);
    CvmTuple *kt = (CvmTuple *)cvm_as_obj(keys_tup);
    CvmTuple *vals = cvm_tuple_new(vm, kt->len);
    for (uint32_t i = 0; i < kt->len; i++) {
        CvmValue v = CVM_UNBOUND;
        if (!cvm_dict_get(d, kt->items[i], &v)) {
            for (uint16_t j = 0; j < i; j++) {
                cvm_decref(vm, vals->items[j]);
                vals->items[j] = CVM_NONE;
            }
            cvm_decref(vm, cvm_from_obj(vals));
            return CVM_NONE;
        }
        cvm_incref(v);
        vals->items[i] = v;
    }
    return cvm_from_obj(vals);
}

CVM_OP_CC CvmValue cvm_op_match_keys(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                     CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue keys = *--sp;
    CvmValue subj = sp[-1];
    CvmValue vals = cvm_match_keys_helper(vm, subj, keys);
    cvm_decref(vm, keys);
    if (vals != CVM_NONE) {
        *sp++ = vals;
        *sp++ = CVM_TRUE;
    } else {
        *sp++ = CVM_NONE;
        *sp++ = CVM_FALSE;
    }
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_match_class_helper(CvmVM *vm, CvmValue subj, CvmValue cls,
                                                       CvmValue kwnames, uint16_t npos) {
    if (!cvm_is_obj(cls) || cvm_as_obj(cls)->kind != CVM_OBJ_TYPE) {
        return CVM_NONE;
    }
    CvmType *target_tp = (CvmType *)cvm_as_obj(cls);
    CvmType *subj_tp = cvm_val_type(vm, subj);
    if (!cvm_type_is_subclass(subj_tp, target_tp)) {
        return CVM_NONE;
    }
    bool self_match = false;
    {
        CvmType *builtins[] = { vm->type_bool, vm->type_bytearray, vm->type_bytes, vm->type_dict,
                                vm->type_float, vm->type_frozenset, vm->type_int, vm->type_list,
                                vm->type_set, vm->type_str, vm->type_tuple };
        for (size_t i = 0; i < sizeof(builtins) / sizeof(builtins[0]); i++) {
            if (cvm_type_is_subclass(target_tp, builtins[i])) {
                CvmValue km = cvm_string_new(vm, "__match_args__", 14);
                CvmValue ma = cvm_type_lookup_mro(target_tp, km);
                cvm_decref(vm, km);
                self_match = (ma == CVM_UNBOUND);
                break;
            }
        }
    }
    if (self_match && npos > 1) {
        char tmp2[8]; const char *p2 = "?"; uint32_t l2 = 1;
        cvm_str_view(target_tp->name, tmp2, &p2, &l2);
        char buf[160];
        snprintf(buf, sizeof(buf), "%.*s() accepts 1 positional sub-pattern (%u given)",
                 (int)(l2 < 80 ? l2 : 80), p2, (unsigned)npos);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    uint32_t nkw = (cvm_is_obj(kwnames) && cvm_as_obj(kwnames)->kind == CVM_OBJ_TUPLE)
                       ? ((const CvmTuple *)cvm_as_obj(kwnames))->len : 0;
    CvmList *attrs = cvm_list_new(vm, (uint32_t)(npos + nkw));
    if (self_match && npos == 1) {
        cvm_list_append(vm, attrs, subj);
    } else if (npos > 0) {
        CvmValue km = cvm_string_new(vm, "__match_args__", 14);
        CvmValue ma = cvm_type_lookup_mro(target_tp, km);
        cvm_decref(vm, km);
        uint32_t ma_len = 0;
        CvmTuple *mat = NULL;
        if (cvm_is_obj(ma) && cvm_as_obj(ma)->kind == CVM_OBJ_TUPLE) {
            mat = (CvmTuple *)cvm_as_obj(ma);
            ma_len = mat->len;
        }
        if (ma_len < npos) {
            cvm_decref(vm, cvm_from_obj(attrs));
            char tmp2[8]; const char *p2 = "?"; uint32_t l2 = 1;
            cvm_str_view(target_tp->name, tmp2, &p2, &l2);
            char buf[192];
            snprintf(buf, sizeof(buf), "%.*s() accepts %u positional sub-pattern%s (%u given)",
                     (int)(l2 < 80 ? l2 : 80), p2, (unsigned)ma_len,
                     ma_len == 1 ? "" : "s", (unsigned)npos);
            cvm_set_exception(vm, "TypeError", buf);
            return CVM_UNBOUND;
        }
        for (uint16_t i = 0; i < npos; i++) {
            CvmValue v = cvm_getattr(vm, subj, mat->items[i]);
            if (v == CVM_UNBOUND) {
                cvm_clear_exception(vm);
                cvm_decref(vm, cvm_from_obj(attrs));
                return CVM_NONE;
            }
            cvm_list_append(vm, attrs, v);
            cvm_decref(vm, v);
        }
    }
    if (nkw > 0) {
        CvmTuple *kwt = (CvmTuple *)cvm_as_obj(kwnames);
        for (uint32_t i = 0; i < nkw; i++) {
            CvmValue v = cvm_getattr(vm, subj, kwt->items[i]);
            if (v == CVM_UNBOUND) {
                cvm_clear_exception(vm);
                cvm_decref(vm, cvm_from_obj(attrs));
                return CVM_NONE;
            }
            cvm_list_append(vm, attrs, v);
            cvm_decref(vm, v);
        }
    }
    CvmTuple *res = cvm_tuple_new(vm, attrs->len);
    for (uint32_t i = 0; i < attrs->len; i++) {
        cvm_incref(attrs->items[i]);
        res->items[i] = attrs->items[i];
    }
    cvm_decref(vm, cvm_from_obj(attrs));
    return cvm_from_obj(res);
}

CVM_OP_CC CvmValue cvm_op_match_class(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                      CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    uint16_t npos = cvm_decode_argA(inst);
    CvmValue kwnames = *--sp;
    CvmValue cls = *--sp;
    CvmValue subj = *--sp;
    CvmValue res = cvm_match_class_helper(vm, subj, cls, kwnames, npos);
    cvm_decref(vm, kwnames);
    cvm_decref(vm, cls);
    cvm_decref(vm, subj);
    if (res == CVM_UNBOUND && vm->exc_pending) {
        return cvm_unwind_all(vm, sp, locals);
    }
    if (res != CVM_NONE) {
        *sp++ = res;
        *sp++ = CVM_TRUE;
    } else {
        *sp++ = CVM_NONE;
        *sp++ = CVM_FALSE;
    }
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_binary_matmul(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                        CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)inst;
    CvmValue b = *--sp;
    CvmValue a = *--sp;
    CvmValue r = cvm_matmul_slow(vm, a, b);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) return cvm_unwind_all(vm, sp, locals);
    *sp++ = r;
    CVM_DISPATCH_NEXT();
}

CVM_COLD_HELPER static CvmValue cvm_build_template_slow(CvmVM *vm, CvmValue *sp, uint32_t n) {
    uint32_t total = n * 5U + 1U;
    CvmValue *base = sp - total;
    CvmValue res = cvm_make_template_parts(vm, base, n);
    for (uint32_t i = 0; i < total; i++) cvm_decref(vm, base[i]);
    if (CVM_UNLIKELY(res == CVM_UNBOUND)) return CVM_UNBOUND;
    *base = res;
    return res;
}

CVM_OP_CC CvmValue cvm_op_build_template(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                         CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    (void)locals;
    (void)consts;
    uint16_t n = cvm_decode_argBx(inst);
    uint32_t total = (uint32_t)n * 5U + 1U;
    CvmValue r = cvm_build_template_slow(vm, sp, n);
    if (CVM_UNLIKELY(r == CVM_UNBOUND && vm->exc_pending)) {
        sp -= total;
        return cvm_unwind_all(vm, sp, locals);
    }
    sp -= total - 1U;
    sp[-1] = r;
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC __attribute__((noinline)) static CvmValue cvm_print_expr_slow(CvmVM *vm, const uint32_t *ip,
                                                                        CvmValue *sp, CvmValue *locals,
                                                                        const CvmValue *consts, uint32_t inst) {
    (void)inst;
    (void)consts;
    CvmValue v = sp[-1];
    CvmValue ksys = cvm_string_new_ascii(vm, "sys", 3);
    CvmValue sysmod = CVM_UNBOUND;
    bool found_sys = (vm->modules != NULL && cvm_dict_get(vm->modules, ksys, &sysmod));
    cvm_decref(vm, ksys);
    if (found_sys && cvm_is_obj(sysmod) && cvm_as_obj(sysmod)->kind == CVM_OBJ_MODULE) {
        CvmValue kh = cvm_string_new_ascii(vm, "displayhook", 11);
        CvmValue hook = cvm_getattr(vm, sysmod, kh);
        cvm_decref(vm, kh);
        if (hook != CVM_UNBOUND && hook != CVM_NONE) {
            CvmValue *prev_sp = vm->sp_cursor;
            vm->sp_cursor = sp;
            CvmValue r = cvm_call_value(vm, hook, &v, 1, NULL);
            vm->sp_cursor = prev_sp;
            cvm_decref(vm, hook);
            if (r == CVM_UNBOUND && vm->exc_pending) {
                sp--;
                cvm_decref(vm, v);
                return cvm_unwind_all(vm, sp, locals);
            }
            if (r != CVM_UNBOUND) cvm_decref(vm, r);
            sp--;
            cvm_decref(vm, v);
            CVM_DISPATCH_NEXT();
        } else if (hook != CVM_UNBOUND) {
            cvm_decref(vm, hook);
        } else if (vm->exc_pending) {
            cvm_clear_exception(vm);
        }
    }
    sp--;
    cvm_decref(vm, v);
    CVM_DISPATCH_NEXT();
}

CVM_OP_CC CvmValue cvm_op_print_expr(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                     CvmValue *locals, const CvmValue *consts, uint32_t inst) {
    CvmValue v = sp[-1];
    if (CVM_UNLIKELY(v != CVM_NONE)) {
        [[clang::musttail]] return cvm_print_expr_slow(vm, ip, sp, locals, consts, inst);
    }
    sp--;
    cvm_decref(vm, v);
    CVM_DISPATCH_NEXT();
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
    [CVM_OP_IMPORT_STAR]           = cvm_op_import_star,
    [CVM_OP_RAISE]                 = cvm_op_raise,
    [CVM_OP_YIELD_VALUE]           = cvm_op_yield_value,
    [CVM_OP_YIELD_FROM]            = cvm_op_yield_from,
    [CVM_OP_CHECK_EXC_MATCH]       = cvm_op_check_exc_match,
    [CVM_OP_CHECK_EXC_MATCH_STAR]  = cvm_op_check_exc_match_star,
    [CVM_OP_CLEANUP_EXC]           = cvm_op_cleanup_exc,
    [CVM_OP_GET_AWAITABLE]         = cvm_op_get_awaitable,
    [CVM_OP_AWAIT]                 = cvm_op_await,
    [CVM_OP_NOP]                   = cvm_op_nop,
    [CVM_OP_CALL_METHOD_PIC]       = cvm_op_call_method_pic,
    [CVM_OP_FORMAT_VALUE]          = cvm_op_format_value,
    [CVM_OP_BUILD_STRING]          = cvm_op_build_string,
    [CVM_OP_MATCH_SEQUENCE]        = cvm_op_match_sequence,
    [CVM_OP_MATCH_MAPPING]         = cvm_op_match_mapping,
    [CVM_OP_MATCH_KEYS]            = cvm_op_match_keys,
    [CVM_OP_MATCH_CLASS]           = cvm_op_match_class,
    [CVM_OP_UNPACK_EX]             = cvm_op_unpack_ex,
    [CVM_OP_CALL_FUNCTION_EX]      = cvm_op_call_function_ex,
    [CVM_OP_BINARY_AND]            = cvm_op_binary_and,
    [CVM_OP_BINARY_OR]             = cvm_op_binary_or,
    [CVM_OP_BINARY_XOR]            = cvm_op_binary_xor,
    [CVM_OP_BINARY_LSHIFT]         = cvm_op_binary_lshift,
    [CVM_OP_BINARY_RSHIFT]         = cvm_op_binary_rshift,
    [CVM_OP_UNARY_INVERT]          = cvm_op_unary_invert,
    [CVM_OP_BINARY_MATMUL]         = cvm_op_binary_matmul,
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
    [CVM_OP_BUILD_TEMPLATE]        = cvm_op_build_template,
    [CVM_OP_LOAD_LOCALS]           = cvm_op_load_locals,
    [CVM_OP_LOAD_FROM_DICT_OR_GLOBALS] = cvm_op_load_from_dict_or_globals,
    [CVM_OP_LOAD_FROM_DICT_OR_DEREF]   = cvm_op_load_from_dict_or_deref,
    [CVM_OP_UNARY_POSITIVE]        = cvm_op_unary_positive,
    [CVM_OP_PUSH_EXC_INFO]         = cvm_op_push_exc_info,
    [CVM_OP_POP_EXCEPT]            = cvm_op_pop_except,
    [CVM_OP_BINARY_SLICE]          = cvm_op_binary_slice,
    [CVM_OP_SETUP_RANGE]           = cvm_op_setup_range,
    [CVM_OP_FOR_ITER_RANGE]        = cvm_op_for_iter_range,
    [CVM_OP_PRINT_EXPR]            = cvm_op_print_expr,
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
    [CVM_OP_GET_AITER]             = cvm_op_get_aiter,
    [CVM_OP_GET_ANEXT]             = cvm_op_get_anext,
    [CVM_OP_CALL_METHOD_KW]        = cvm_op_call_method_kw,
    [CVM_OP_CALL_METHOD_EX]        = cvm_op_call_method_ex,
    [CVM_OP_FOR_ITER_UNPACK2]      = cvm_op_for_iter_unpack2,
    [CVM_OP_LOAD_FAST_ATTR_PROP]   = cvm_op_load_fast_attr_prop,
    [CVM_OP_CALL_METHOD_PIC_BUILTIN] = cvm_op_call_method_pic_builtin,
};
#if defined(__clang__)
#pragma clang diagnostic pop
#endif

static CvmValue cvm_exec_with_globals_impl(CvmVM *vm, CvmCodeObject *entry, CvmDict *globals,
                                           CvmDict *locals_dict, CvmValue locals_mapping) {
    if (entry == NULL || entry->code_len == 0) {
        return CVM_NONE;
    }
    uint32_t fp = vm->fp;
    CvmValue *base = (vm->sp_cursor != NULL) ? vm->sp_cursor : vm->stack;
    CvmValue *new_sp = base + entry->num_locals;
    if (fp >= vm->max_frames || new_sp + entry->max_stack + 4 > vm->stack_limit) {
        cvm_set_exception(vm, "RecursionError", "maximum recursion depth exceeded");
        return CVM_UNBOUND;
    }

    for (uint16_t i = 0; i < entry->num_locals; i++) {
        base[i] = CVM_UNBOUND;
    }

    uint16_t num_cells = 0;
    CvmValue *cells = cvm_frame_init_cells(vm, entry, NULL, base, NULL, &num_cells);

    CvmCallFrame *f = &vm->frames[fp];
    f->ip = cvm_take_sync_ip(vm, fp);
    f->code = entry;
    f->locals = NULL;
    f->consts = NULL;
    f->globals = (globals != NULL) ? globals : vm->globals;
    f->locals_dict = locals_dict;
    f->locals_mapping = locals_mapping;
    f->globals_obj = CVM_UNBOUND;
    f->ret_slot = NULL;
    f->cells = cells;
    f->active_gen = NULL;
    f->callee_num_locals = entry->num_locals;
    f->num_cells = num_cells;
    f->stop_on_return = 1;
    f->cells_owned = (cells != NULL) ? 1U : 0U;
    vm->fp = fp + 1;

    CvmValue *prev_sp = vm->sp_cursor;
    CvmValue *prev_loc = vm->active_locals;
    vm->sp_cursor = new_sp;
    vm->active_locals = base;

    const uint32_t *ip = entry->code;
    const CvmValue *consts = entry->consts;
    uint32_t first = *ip++;
    CvmValue ret = cvm_dispatch_table[first >> 24](vm, ip, new_sp, base, consts, first);

    vm->sp_cursor = prev_sp;
    vm->active_locals = prev_loc;
    if (!vm->destroying) {
        cvm_gen_finalize_drain(vm);
        cvm_weakref_drain_pending(vm);
    }
    return ret;
}

CvmValue cvm_exec_with_globals(CvmVM *vm, CvmCodeObject *entry, CvmDict *globals, CvmDict *locals_dict) {
    return cvm_exec_with_globals_impl(vm, entry, globals, locals_dict, CVM_UNBOUND);
}

CvmValue cvm_exec_with_globals_mapping(CvmVM *vm, CvmCodeObject *entry, CvmDict *globals,
                                       CvmDict *locals_dict, CvmValue locals_mapping) {
    return cvm_exec_with_globals_impl(vm, entry, globals, locals_dict, locals_mapping);
}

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
    CvmValue *cells = cvm_frame_init_cells(vm, entry, NULL, locals, NULL, &num_cells);

    vm->frames[0].ip = NULL;
    vm->frames[0].code = entry;
    vm->frames[0].locals = NULL;
    vm->frames[0].consts = NULL;
    vm->frames[0].globals = vm->globals;
    vm->frames[0].locals_dict = NULL;
    vm->frames[0].locals_mapping = CVM_UNBOUND;
    vm->frames[0].globals_obj = CVM_UNBOUND;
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
    CvmValue ret = cvm_dispatch_table[first >> 24](vm, ip, sp, locals, consts, first);
    if (!vm->destroying) {
        cvm_gen_finalize_drain(vm);
        cvm_weakref_drain_pending(vm);
    }
    return ret;
}

/* Non-consuming VM operation wrappers used by native extension modules (_operator). */
CvmValue cvm_vm_compare(CvmVM *vm, CvmValue a, CvmValue b, uint8_t cmp_op) {
    cvm_incref(a);
    cvm_incref(b);
    return cvm_compare_slow(vm, a, b, cmp_op);
}

CvmValue cvm_vm_binop(CvmVM *vm, uint8_t opcode, CvmValue a, CvmValue b) {
    cvm_incref(a);
    cvm_incref(b);
    switch (opcode) {
    case CVM_OP_BINARY_ADD:       return cvm_add_slow(vm, a, b);
    case CVM_OP_BINARY_SUB:       return cvm_sub_slow(vm, a, b);
    case CVM_OP_BINARY_MUL:       return cvm_mul_slow(vm, a, b);
    case CVM_OP_BINARY_MATMUL:    return cvm_matmul_slow(vm, a, b);
    case CVM_OP_BINARY_TRUE_DIV:  return cvm_truediv_slow(vm, a, b);
    case CVM_OP_BINARY_FLOOR_DIV: return cvm_floordiv_slow(vm, a, b);
    case CVM_OP_BINARY_MOD:       return cvm_mod_slow(vm, a, b);
    case CVM_OP_BINARY_POW:       return cvm_pow_slow(vm, a, b);
    case CVM_OP_BINARY_LSHIFT:    return cvm_lshift_slow(vm, a, b);
    case CVM_OP_BINARY_RSHIFT:    return cvm_rshift_slow(vm, a, b);
    case CVM_OP_BINARY_AND:       return cvm_and_slow(vm, a, b);
    case CVM_OP_BINARY_OR:        return cvm_or_slow(vm, a, b);
    case CVM_OP_BINARY_XOR:       return cvm_xor_slow(vm, a, b);
    default:
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        cvm_set_exception(vm, "TypeError", "unsupported binary operation");
        return CVM_UNBOUND;
    }
}

CvmValue cvm_vm_unary(CvmVM *vm, uint8_t opcode, CvmValue a) {
    cvm_incref(a);
    switch (opcode) {
    case CVM_OP_UNARY_NEGATIVE: return cvm_neg_slow(vm, a);
    case CVM_OP_UNARY_POSITIVE: return cvm_pos_slow(vm, a);
    case CVM_OP_UNARY_INVERT:   return cvm_invert_slow(vm, a);
    default:
        cvm_decref(vm, a);
        cvm_set_exception(vm, "TypeError", "unsupported unary operation");
        return CVM_UNBOUND;
    }
}

bool cvm_vm_truthy(CvmVM *vm, CvmValue v) {
    return cvm_val_truthy_vm(vm, v);
}

CvmValue cvm_vm_subscr_get(CvmVM *vm, CvmValue cont, CvmValue key) {
    cvm_incref(cont);
    cvm_incref(key);
    return cvm_subscr_slow(vm, cont, key);
}

bool cvm_vm_subscr_set(CvmVM *vm, CvmValue cont, CvmValue key, CvmValue val) {
    cvm_incref(val);
    cvm_incref(cont);
    cvm_incref(key);
    return cvm_store_subscr_slow(vm, val, cont, key);
}

bool cvm_vm_subscr_del(CvmVM *vm, CvmValue cont, CvmValue key) {
    cvm_incref(cont);
    cvm_incref(key);
    return cvm_delete_subscr_helper(vm, NULL, NULL, cont, key);
}
