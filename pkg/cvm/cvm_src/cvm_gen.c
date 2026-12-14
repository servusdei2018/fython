//go:build cvm && cgo

#include "../cvm_val.h"

#include <stdlib.h>

enum {
    CVM_GEN_BUF_POOL_MAX = 64,
};

static CvmValue *gen_buf_acquire(CvmVM *vm, uint16_t min_cap, uint16_t *out_cap) {
    CvmGenBufNode **pp = &vm->gen_buf_pool;
    while (*pp != NULL) {
        CvmGenBufNode *node = *pp;
        if (node->cap >= min_cap) {
            *pp = node->next;
            if (vm->gen_buf_pool_len > 0) vm->gen_buf_pool_len--;
            CvmValue *buf = node->buf;
            *out_cap = node->cap;
            free(node);
            return buf;
        }
        pp = &node->next;
    }
    uint16_t cap = (min_cap < 16) ? 16 : min_cap;
    CvmValue *buf = (CvmValue *)malloc((size_t)cap * sizeof(CvmValue));
    if (!buf) abort();
    *out_cap = cap;
    return buf;
}

static void gen_buf_release(CvmVM *vm, CvmValue *buf, uint16_t cap) {
    if (buf == NULL) return;
    if (vm->gen_buf_pool_len >= CVM_GEN_BUF_POOL_MAX) {
        free(buf);
        return;
    }
    CvmGenBufNode *node = (CvmGenBufNode *)malloc(sizeof(CvmGenBufNode));
    if (!node) {
        free(buf);
        return;
    }
    node->buf = buf;
    node->cap = cap;
    node->next = vm->gen_buf_pool;
    vm->gen_buf_pool = node;
    vm->gen_buf_pool_len++;
}

void cvm_gen_pool_destroy(CvmVM *vm) {
    CvmGenBufNode *cur = vm->gen_buf_pool;
    vm->gen_buf_pool = NULL;
    vm->gen_buf_pool_len = 0;
    while (cur != NULL) {
        CvmGenBufNode *next = cur->next;
        free(cur->buf);
        free(cur);
        cur = next;
    }
}

void cvm_gen_release_frame_buf(CvmVM *vm, CvmGenerator *gen) {
    if (gen->frame_buf != NULL) {
        for (uint32_t i = 0; i < gen->saved_sp_len; i++) {
            CvmValue v = gen->frame_buf[i];
            gen->frame_buf[i] = CVM_UNBOUND;
            if (v != CVM_UNBOUND) cvm_decref(vm, v);
        }
        CvmValue *buf = gen->frame_buf;
        uint16_t cap = gen->frame_buf_cap;
        gen->frame_buf = NULL;
        gen->frame_buf_cap = 0;
        gen->saved_sp_len = 0;
        gen_buf_release(vm, buf, cap);
    }
}

CvmValue *cvm_gen_ensure_frame_buf(CvmVM *vm, CvmGenerator *gen, uint32_t needed) {
    if (gen->frame_buf != NULL && (uint32_t)gen->frame_buf_cap >= needed) {
        return gen->frame_buf;
    }
    uint16_t new_cap = (needed > 65535U) ? 65535U : (uint16_t)needed;
    uint16_t actual_cap = 0;
    CvmValue *nb = gen_buf_acquire(vm, new_cap, &actual_cap);
    if (gen->frame_buf != NULL) {
        if (gen->saved_sp_len > 0) {
            memcpy(nb, gen->frame_buf, (size_t)gen->saved_sp_len * sizeof(CvmValue));
        }
        gen_buf_release(vm, gen->frame_buf, gen->frame_buf_cap);
    }
    gen->frame_buf = nb;
    gen->frame_buf_cap = actual_cap;
    return nb;
}

CvmGenerator *cvm_gen_new(CvmVM *vm, CvmFunc *fn, const CvmValue *bound_locals,
                          CvmValue *cells, uint16_t num_cells) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmGenerator);
    uint8_t cls = 0;
    void *raw = cvm_raw_alloc(&vm->alloc, total, &cls);
    memset(raw, 0, total);
    CvmObjHeader *h = (CvmObjHeader *)((uint8_t *)raw + sizeof(CvmGCHead));
    cvm_hdr_init(h, CVM_OBJ_GEN, 0, cls, 0);
    cvm_gc_track(vm, h);

    CvmGenerator *gen = (CvmGenerator *)h;
    CvmCodeObject *co = fn->code;
    gen->code = co;
    if (co != NULL) cvm_incref(cvm_from_obj(co));
    gen->globals = (fn->globals != NULL) ? fn->globals : vm->globals;
    if (gen->globals != NULL) cvm_incref(cvm_from_obj(gen->globals));
    gen->closure = fn->closure;
    if (gen->closure != NULL) cvm_incref(cvm_from_obj(gen->closure));
    gen->cells = cells;
    gen->num_cells = num_cells;
    gen->yield_from_sub = CVM_NONE;
    gen->gen_return_val = CVM_NONE;
    gen->has_return_val = 0;
    gen->exc_stack_saved = CVM_NONE;
    gen->saved_ip = 0;
    gen->state = CVM_GEN_CREATED;
    gen->yield_from_primed = 0;

    uint16_t nloc = (co != NULL) ? co->num_locals : 0;
    uint16_t need = (uint16_t)(nloc + ((co != NULL) ? co->max_stack : 16));
    uint16_t actual_cap = 0;
    gen->frame_buf = gen_buf_acquire(vm, need, &actual_cap);
    gen->frame_buf_cap = actual_cap;
    gen->saved_sp_len = nloc;
    for (uint16_t i = 0; i < nloc; i++) {
        gen->frame_buf[i] = bound_locals[i]; /* steals ownership of bound_locals[i] */
    }
    return gen;
}

void cvm_gen_clear(CvmVM *vm, CvmGenerator *gen) {
    cvm_gen_release_frame_buf(vm, gen);
    if (gen->cells != NULL) {
        CvmValue *cells = gen->cells;
        uint16_t n = gen->num_cells;
        gen->cells = NULL;
        gen->num_cells = 0;
        for (uint16_t i = 0; i < n; i++) {
            if (cells[i] != CVM_UNBOUND) cvm_decref(vm, cells[i]);
        }
        free(cells);
    }
    CvmValue sub = gen->yield_from_sub;
    gen->yield_from_sub = CVM_NONE;
    cvm_decref(vm, sub);

    if (gen->has_return_val) {
        gen->has_return_val = 0;
        CvmValue rv = gen->gen_return_val;
        gen->gen_return_val = CVM_NONE;
        cvm_decref(vm, rv);
    }

    CvmValue es = gen->exc_stack_saved;
    gen->exc_stack_saved = CVM_NONE;
    cvm_decref(vm, es);
    /* Detached exc entries 1..n-1 still own their refs here; entry 0's
     * ref was transferred to vm->active_exc at detach and is accounted
     * by the VM exc_stack/active teardown, so it is not decref'd.
     * Detach the array into locals first: a decref below can cascade
     * back into this generator, so gen fields must not be read again. */
    {
        CvmValue *exc_stack = gen->saved_exc_stack;
        uint32_t exc_len = gen->saved_exc_len;
        gen->saved_exc_stack = NULL;
        gen->saved_exc_len = 0;
        gen->saved_exc_cap = 0;
        for (uint32_t i = 1; i < exc_len; i++) {
            if (exc_stack[i] != CVM_UNBOUND) cvm_decref(vm, exc_stack[i]);
        }
        free(exc_stack);
    }

    CvmDict *g = gen->globals;
    gen->globals = NULL;
    if (g != NULL) cvm_decref(vm, cvm_from_obj(g));

    CvmTuple *cl = gen->closure;
    gen->closure = NULL;
    if (cl != NULL) cvm_decref(vm, cvm_from_obj(cl));

    gen->state = CVM_GEN_CLOSED;
}

void cvm_gen_dealloc(CvmVM *vm, CvmGenerator *gen) {
    cvm_gen_clear(vm, gen);
    if (gen->code != NULL) {
        CvmCodeObject *co = gen->code;
        gen->code = NULL;
        cvm_decref(vm, cvm_from_obj(co));
    }
}

bool cvm_gen_take_return(CvmGenerator *gen, CvmValue *out) {
    if (!gen->has_return_val) return false;
    gen->has_return_val = 0;
    *out = gen->gen_return_val; /* transfers the owned reference */
    gen->gen_return_val = CVM_NONE;
    return true;
}

CvmValue cvm_gen_send(CvmVM *vm, CvmGenerator *gen, CvmValue send_val, bool *exhausted) {
    return cvm_gen_resume_dispatch(vm, gen, send_val, false, CVM_UNBOUND, exhausted);
}

CvmValue cvm_gen_throw(CvmVM *vm, CvmGenerator *gen, CvmValue exc_val, bool *exhausted) {
    return cvm_gen_resume_dispatch(vm, gen, CVM_NONE, true, exc_val, exhausted);
}

bool cvm_gen_close(CvmVM *vm, CvmGenerator *gen) {
    if (gen->state == CVM_GEN_CLOSED) {
        return true;
    }
    if (gen->state == CVM_GEN_RUNNING) {
        cvm_set_exception(vm, "ValueError", "generator already executing");
        return false;
    }
    if (gen->state == CVM_GEN_CREATED) {
        cvm_gen_release_frame_buf(vm, gen);
        gen->state = CVM_GEN_CLOSED;
        return true;
    }
    /* Suspended: throw GeneratorExit into the generator. */
    CvmException *gexit = cvm_exception_new(vm, vm->type_generator_exit, NULL);
    bool ex = false;
    CvmValue r = cvm_gen_throw(vm, gen, cvm_from_obj(gexit), &ex);
    cvm_decref(vm, cvm_from_obj(gexit));
    if (ex) {
        return true;
    }
    if (r == CVM_UNBOUND && vm->exc_pending) {
        if (vm->exc_val != CVM_UNBOUND &&
            (cvm_exc_matches(vm, vm->exc_val, cvm_from_obj(vm->type_generator_exit)) ||
             cvm_exc_matches(vm, vm->exc_val, cvm_from_obj(vm->type_stop_iteration)))) {
            cvm_clear_exception(vm);
            return true;
        }
        return false;
    }
    /* Generator yielded a value in response to GeneratorExit -> RuntimeError */
    cvm_decref(vm, r);
    cvm_set_exception(vm, "RuntimeError", "generator ignored GeneratorExit");
    return false;
}

/* --- Generator Methods --- */

static CvmValue gen_method_iter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "__iter__() takes no arguments");
        return CVM_UNBOUND;
    }
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue gen_method_next(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_GEN) {
        cvm_set_exception(vm, "TypeError", "__next__() requires a generator");
        return CVM_UNBOUND;
    }
    CvmGenerator *gen = (CvmGenerator *)cvm_as_obj(args[0]);
    return cvm_gen_send(vm, gen, CVM_NONE, NULL);
}

static CvmValue gen_method_send(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_GEN) {
        cvm_set_exception(vm, "TypeError", "send() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmGenerator *gen = (CvmGenerator *)cvm_as_obj(args[0]);
    return cvm_gen_send(vm, gen, args[1], NULL);
}

static CvmValue gen_method_throw(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || argc > 4 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_GEN) {
        cvm_set_exception(vm, "TypeError", "throw() expected 1 to 3 arguments");
        return CVM_UNBOUND;
    }
    CvmGenerator *gen = (CvmGenerator *)cvm_as_obj(args[0]);
    CvmValue exc_obj = args[1];
    bool owned = false;
    if (cvm_is_obj(exc_obj) && cvm_as_obj(exc_obj)->kind == CVM_OBJ_TYPE) {
        CvmType *tp = (CvmType *)cvm_as_obj(exc_obj);
        if (argc >= 3 && args[2] != CVM_NONE) {
            exc_obj = cvm_type_call(vm, tp, &args[2], 1, NULL);
        } else {
            exc_obj = cvm_type_call(vm, tp, NULL, 0, NULL);
        }
        if (exc_obj == CVM_UNBOUND) return CVM_UNBOUND;
        owned = true;
    }
    CvmValue r = cvm_gen_throw(vm, gen, exc_obj, NULL);
    if (owned) cvm_decref(vm, exc_obj);
    return r;
}

static CvmValue gen_method_close(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_GEN) {
        cvm_set_exception(vm, "TypeError", "close() takes no arguments");
        return CVM_UNBOUND;
    }
    CvmGenerator *gen = (CvmGenerator *)cvm_as_obj(args[0]);
    if (!cvm_gen_close(vm, gen)) {
        return CVM_UNBOUND;
    }
    return CVM_NONE;
}

static void reg_gen_method(CvmVM *vm, const char *name, CvmNativeFn fn) {
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, k, vm->type_generator);
    cvm_dict_set(vm, vm->type_generator->dict, k, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, k);
}

void cvm_gen_register_methods(CvmVM *vm) {
    if (vm->type_generator == NULL) return;
    reg_gen_method(vm, "__iter__", gen_method_iter);
    reg_gen_method(vm, "__next__", gen_method_next);
    reg_gen_method(vm, "send", gen_method_send);
    reg_gen_method(vm, "throw", gen_method_throw);
    reg_gen_method(vm, "close", gen_method_close);
}
