//go:build cvm && cgo

#include "../cvm_val.h"

#include <stdlib.h>

enum {
    CVM_DEAD_HANDLES_INIT_CAP = 64,
};

CvmValue cvm_go_proxy_new(CvmVM *vm, uint64_t handle_id, uint32_t proxy_flags) {
    uint8_t cls = 0;
    CvmGoProxy *p = (CvmGoProxy *)cvm_raw_alloc(&vm->alloc, sizeof(CvmGoProxy), &cls);
    cvm_hdr_init(&p->hdr, CVM_OBJ_GO_PROXY, 0, cls, 0);
    p->handle_id = handle_id;
    p->proxy_flags = proxy_flags;
    p->reserved = 0;
    p->cached_name = CVM_UNBOUND;
    p->cached_result = CVM_UNBOUND;
    p->cached_hash = 0;
    p->hash_valid = 0;
    p->cached_shadow = CVM_UNBOUND;
    return cvm_from_obj(p);
}

void cvm_push_dead_go_handle(CvmVM *vm, uint64_t handle_id) {
    if (vm->dead_go_len == vm->dead_go_cap) {
        uint32_t new_cap = (vm->dead_go_cap == 0) ? CVM_DEAD_HANDLES_INIT_CAP : (vm->dead_go_cap * 2U);
        uint64_t *nb = (uint64_t *)realloc(vm->dead_go_handles, (size_t)new_cap * sizeof(uint64_t));
        if (nb == NULL) {
            abort();
        }
        vm->dead_go_handles = nb;
        vm->dead_go_cap = new_cap;
    }
    vm->dead_go_handles[vm->dead_go_len++] = handle_id;
}

uint32_t cvm_drain_dead_go_handles(CvmVM *vm, uint64_t *out, uint32_t cap) {
    uint32_t n = vm->dead_go_len;
    if (n == 0) {
        return 0;
    }
    if (n > cap) {
        n = cap;
    }
    memcpy(out, vm->dead_go_handles, (size_t)n * sizeof(uint64_t));
    uint32_t rem = vm->dead_go_len - n;
    if (rem > 0) {
        memmove(vm->dead_go_handles, vm->dead_go_handles + n, (size_t)rem * sizeof(uint64_t));
    }
    vm->dead_go_len = rem;
    return n;
}

void cvm_vm_init(CvmVM *vm, uint64_t vm_id, CvmGoInvokeFn go_invoke) {
    memset(vm, 0, sizeof(*vm));
    vm->exc_val = CVM_UNBOUND;
    vm->active_exc = CVM_UNBOUND;
    vm->weakref_go_ref = CVM_UNBOUND;
    vm->weakref_go_proxy = CVM_UNBOUND;
    vm->codec_lookup_fallback = CVM_UNBOUND;
    vm->typing_nodefault = CVM_UNBOUND;
    cvm_slab_init(&vm->alloc);
    cvm_gc_init(vm);
    vm->vm_id = vm_id;
    vm->int_max_str_digits = 4300;
    vm->go_invoke = go_invoke;
    vm->max_frames = CVM_MAX_FRAMES;
    vm->stack_limit = vm->stack + CVM_STACK_CAP;
    cvm_jit_vm_init(vm);

    vm->dead_go_handles = (uint64_t *)malloc(CVM_DEAD_HANDLES_INIT_CAP * sizeof(uint64_t));
    if (vm->dead_go_handles == NULL) {
        abort();
    }
    vm->dead_go_cap = CVM_DEAD_HANDLES_INIT_CAP;
    vm->dead_go_len = 0;

    vm->globals = cvm_dict_new(vm, 16);
    vm->builtins = cvm_dict_new(vm, 64);
    cvm_types_init(vm);
    cvm_builtins_init(vm);
    cvm_immortalize_vm_singletons(vm);
    {
        CvmValue main_name = cvm_string_new(vm, "__main__", 8);
        CvmModule *main_mod = cvm_module_new(vm, main_name);
        cvm_decref(vm, cvm_from_obj(main_mod->dict));
        cvm_incref(cvm_from_obj(vm->globals));
        main_mod->dict = vm->globals;
        cvm_dict_set(vm, vm->modules, main_name, cvm_from_obj(main_mod));
        cvm_decref(vm, cvm_from_obj(main_mod));
        cvm_decref(vm, main_name);
    }
    vm->gc.enabled = true;
}

void cvm_vm_destroy(CvmVM *vm) {
    vm->destroying = true;
    cvm_mro_cache_destroy(vm);
    cvm_monitoring_destroy(vm);
    cvm_id_hash_destroy(vm);
    free(vm->repr_active);
    vm->repr_active = NULL;
    vm->repr_active_len = 0;
    vm->repr_active_cap = 0;
    if (vm->weakref_go_ref != CVM_UNBOUND) {
        CvmValue v = vm->weakref_go_ref;
        vm->weakref_go_ref = CVM_UNBOUND;
        cvm_decref(vm, v);
    }
    if (vm->weakref_go_proxy != CVM_UNBOUND) {
        CvmValue v = vm->weakref_go_proxy;
        vm->weakref_go_proxy = CVM_UNBOUND;
        cvm_decref(vm, v);
    }
    /* Release Go bridge heap-string cache pins so teardown settles to
     * live_objects == 0. */
    for (int i = 0; i < 8; i++) {
        CvmValue v = vm->str_bridge_pins[i];
        vm->str_bridge_pins[i] = 0;
        if (v != 0 && v != CVM_UNBOUND) {
            cvm_decref(vm, v);
        }
    }
    /* Release deferred-finalize pins without closing (teardown path:
     * dealloc_slow skips finalization while destroying is set). */
    while (vm->fin_len > 0) {
        CvmGenerator *gen = vm->fin_queue[--vm->fin_len];
        cvm_decref(vm, cvm_from_obj(gen));
    }
    free(vm->fin_queue);
    vm->fin_queue = NULL;
    vm->fin_cap = 0;
    if (vm->codec_error_handlers != NULL) {
        cvm_decref(vm, cvm_from_obj(vm->codec_error_handlers));
        vm->codec_error_handlers = NULL;
    }
    if (vm->codec_lookup_fallback != CVM_UNBOUND) {
        CvmValue v = vm->codec_lookup_fallback;
        vm->codec_lookup_fallback = CVM_UNBOUND;
        cvm_decref(vm, v);
    }
    cvm_typing_destroy(vm);
    cvm_exc_destroy(vm);
    if (vm->globals != NULL) {
        cvm_decref(vm, cvm_from_obj(vm->globals));
        vm->globals = NULL;
    }
    if (vm->builtins != NULL) {
        cvm_decref(vm, cvm_from_obj(vm->builtins));
        vm->builtins = NULL;
    }
    cvm_builtins_destroy(vm);
    cvm_types_destroy(vm);
    while (cvm_gc_collect(vm) > 0) {}
    cvm_intern_table_destroy(vm);
    /* Release immortal outgoing refs first (immortals stay allocated with
     * the IMMORTAL bit set), then sweep surviving mortals, then free the
     * immortals themselves. Sweeping after the free would decref freed
     * immortal objects referenced by surviving mortals (use-after-free);
     * sweeping before the release could free mortals still referenced
     * by immortals. */
    cvm_immortals_release_refs(vm);
    /* Teardown sweep: dismantle any remaining non-immortal GC objects
     * (e.g. graphs retained only by Go-side handles cleared after
     * destroy) so allocator accounting settles instead of leaking
     * teardown-owned objects. Goes through the pinned clear pass:
     * decref-ing arbitrary gen-list members in slot order can free an
     * owned child (e.g. a type's bases tuple) while its owner still
     * points at it, which the next owner's dealloc then reads. */
    cvm_gc_force_collect_all(vm);
    free(vm->gc_scratch_objs);
    free(vm->gc_scratch_queue);
    vm->gc_scratch_objs = NULL;
    vm->gc_scratch_queue = NULL;
    vm->gc_scratch_cap = 0;
    free(vm->bridge_items);
    vm->bridge_items = NULL;
    vm->bridge_items_cap = 0;
    cvm_immortals_free(vm);
    cvm_gen_pool_destroy(vm);
    cvm_str_cp_index_destroy(vm);
    cvm_jit_vm_teardown(vm); /* stats print, then arena release (last: teardown-era calls still find RX code) */
    free(vm->dead_go_handles);
    vm->dead_go_handles = NULL;
    vm->dead_go_len = 0;
    vm->dead_go_cap = 0;
    while (vm->weak_pending_len > 0) {
        CvmWeakRef *wr = vm->weak_pending[--vm->weak_pending_len];
        cvm_decref(vm, cvm_from_obj(wr));
    }
    free(vm->weak_pending);
    vm->weak_pending = NULL;
    vm->weak_pending_len = 0;
    vm->weak_pending_cap = 0;
    free(vm->weak_buckets);
    vm->weak_buckets = NULL;
    vm->weak_bucket_count = 0;
    vm->weak_live = 0;
    cvm_slab_destroy(&vm->alloc);
#ifdef CVM_PGO_GEN
    extern int __llvm_profile_write_file(void);
    __llvm_profile_write_file();
#endif
}

/* --- GIL-Serialized Cooperative Thread Execution State --- */

struct CvmThreadExecState {
    bool               exc_pending;
    CvmValue           exc_val;
    CvmValue           active_exc;
    CvmExcStackEntry  *exc_stack;
    uint32_t           exc_stack_len;
    uint32_t           exc_stack_cap;
    uint32_t           exc_top_fp;
    char               exc_type[64];
    char               exc_msg[256];
    uint32_t           fp;
    uint32_t           dunder_reserve;
    uint32_t           active_thread_ident;
    CvmValue          *sp_cursor;
    CvmValue          *active_locals;
    const uint32_t    *sync_return_ip;
    uint32_t           sync_return_fp;
    uint32_t           saved_frames_len;
    CvmCallFrame      *saved_frames;
    uint32_t           saved_frames_cap;
    uint32_t           saved_stack_len;
    CvmValue          *saved_stack;
    uint32_t           saved_stack_cap;
};

static uint32_t cvm_thread_stack_used(const CvmVM *vm) {
    size_t max_used = 0;
    if (vm->sp_cursor != NULL && vm->sp_cursor >= vm->stack) {
        size_t cur = (size_t)(vm->sp_cursor - vm->stack);
        if (cur > max_used) max_used = cur;
    }
    if (vm->active_locals != NULL && vm->active_locals >= vm->stack) {
        size_t cur = (size_t)(vm->active_locals - vm->stack);
        if (cur > max_used) max_used = cur;
    }
    for (uint32_t i = 0; i < vm->fp && i < CVM_MAX_FRAMES; i++) {
        const CvmCallFrame *f = &vm->frames[i];
        if (f->code != NULL) {
            size_t extra = (size_t)f->code->num_locals + (size_t)f->code->max_stack + 16U;
            if (f->locals != NULL && f->locals >= vm->stack) {
                size_t end = (size_t)(f->locals - vm->stack) + extra;
                if (end > max_used) max_used = end;
            }
            if (f->ret_slot != NULL && f->ret_slot >= vm->stack) {
                size_t end = (size_t)(f->ret_slot - vm->stack) + 16U;
                if (end > max_used) max_used = end;
            }
        }
    }
    if (vm->fp > 0) {
        const CvmCallFrame *top = &vm->frames[vm->fp - 1];
        if (top->code != NULL) {
            size_t extra = (size_t)top->code->num_locals + (size_t)top->code->max_stack + 32U;
            if (max_used + extra > max_used) {
                max_used += extra;
            }
        }
    }
    if (max_used > CVM_STACK_CAP) max_used = CVM_STACK_CAP;
    return (uint32_t)max_used;
}

CvmThreadExecState *cvm_thread_state_new(uint32_t ident) {
    CvmThreadExecState *st = (CvmThreadExecState *)calloc(1, sizeof(CvmThreadExecState));
    if (st == NULL) abort();
    st->exc_val = CVM_UNBOUND;
    st->active_exc = CVM_UNBOUND;
    st->active_thread_ident = ident;
    return st;
}

void cvm_thread_state_save(CvmVM *vm, CvmThreadExecState *st) {
    st->exc_pending = vm->exc_pending;
    st->exc_val = vm->exc_val;
    st->active_exc = vm->active_exc;
    st->exc_stack = vm->exc_stack;
    st->exc_stack_len = vm->exc_stack_len;
    st->exc_stack_cap = vm->exc_stack_cap;
    st->exc_top_fp = vm->exc_top_fp;
    memcpy(st->exc_type, vm->exc_type, sizeof(st->exc_type));
    memcpy(st->exc_msg, vm->exc_msg, sizeof(st->exc_msg));
    st->fp = vm->fp;
    st->dunder_reserve = vm->dunder_reserve;
    st->active_thread_ident = vm->active_thread_ident;
    st->sp_cursor = vm->sp_cursor;
    st->active_locals = vm->active_locals;
    st->sync_return_ip = vm->sync_return_ip;
    st->sync_return_fp = vm->sync_return_fp;

    uint32_t flen = vm->fp;
    if (flen > CVM_MAX_FRAMES) flen = CVM_MAX_FRAMES;
    if (flen > st->saved_frames_cap) {
        CvmCallFrame *nf = (CvmCallFrame *)realloc(st->saved_frames, (size_t)flen * sizeof(CvmCallFrame));
        if (nf == NULL) abort();
        st->saved_frames = nf;
        st->saved_frames_cap = flen;
    }
    st->saved_frames_len = flen;
    if (flen > 0) {
        memcpy(st->saved_frames, vm->frames, (size_t)flen * sizeof(CvmCallFrame));
    }

    uint32_t slen = cvm_thread_stack_used(vm);
    if (slen > st->saved_stack_cap) {
        CvmValue *ns = (CvmValue *)realloc(st->saved_stack, (size_t)slen * sizeof(CvmValue));
        if (ns == NULL) abort();
        st->saved_stack = ns;
        st->saved_stack_cap = slen;
    }
    st->saved_stack_len = slen;
    if (slen > 0) {
        memcpy(st->saved_stack, vm->stack, (size_t)slen * sizeof(CvmValue));
    }
}

void cvm_thread_state_restore(CvmVM *vm, const CvmThreadExecState *st) {
    vm->exc_pending = st->exc_pending;
    vm->exc_val = st->exc_val;
    vm->active_exc = st->active_exc;
    vm->exc_stack = st->exc_stack;
    vm->exc_stack_len = st->exc_stack_len;
    vm->exc_stack_cap = st->exc_stack_cap;
    vm->exc_top_fp = st->exc_top_fp;
    memcpy(vm->exc_type, st->exc_type, sizeof(vm->exc_type));
    memcpy(vm->exc_msg, st->exc_msg, sizeof(vm->exc_msg));
    vm->fp = st->fp;
    vm->dunder_reserve = st->dunder_reserve;
    vm->active_thread_ident = st->active_thread_ident;
    vm->sp_cursor = st->sp_cursor;
    vm->active_locals = st->active_locals;
    vm->sync_return_ip = st->sync_return_ip;
    vm->sync_return_fp = st->sync_return_fp;

    if (st->saved_frames_len > 0 && st->saved_frames != NULL) {
        memcpy(vm->frames, st->saved_frames, (size_t)st->saved_frames_len * sizeof(CvmCallFrame));
    }
    if (st->saved_stack_len > 0 && st->saved_stack != NULL) {
        memcpy(vm->stack, st->saved_stack, (size_t)st->saved_stack_len * sizeof(CvmValue));
    }
}

void cvm_thread_state_free(CvmVM *vm, CvmThreadExecState *st) {
    if (st == NULL) return;
    if (vm != NULL) {
        if (st->exc_stack != NULL) {
            for (uint32_t i = 0; i < st->exc_stack_len; i++) {
                CvmValue v = st->exc_stack[i].val;
                if (v != CVM_UNBOUND && v != 0) cvm_decref(vm, v);
            }
            free(st->exc_stack);
        }
        if (st->exc_val != CVM_UNBOUND && st->exc_val != 0) {
            cvm_decref(vm, st->exc_val);
        }
        if (st->active_exc != CVM_UNBOUND && st->active_exc != 0) {
            cvm_decref(vm, st->active_exc);
        }
    } else {
        free(st->exc_stack);
    }
    free(st->saved_frames);
    free(st->saved_stack);
    free(st);
}

void cvm_thread_state_free_buffers(CvmThreadExecState *st) {
    if (st == NULL) return;
    free(st->saved_frames);
    free(st->saved_stack);
    free(st);
}

void cvm_thread_state_clear_exc(CvmVM *vm) {
    if (vm == NULL) return;
    if (vm->exc_stack != NULL) {
        for (uint32_t i = 0; i < vm->exc_stack_len; i++) {
            CvmValue v = vm->exc_stack[i].val;
            if (v != CVM_UNBOUND && v != 0) cvm_decref(vm, v);
        }
        free(vm->exc_stack);
        vm->exc_stack = NULL;
        vm->exc_stack_len = 0;
        vm->exc_stack_cap = 0;
        vm->exc_top_fp = 0;
    }
    if (vm->exc_val != CVM_UNBOUND && vm->exc_val != 0) {
        CvmValue v = vm->exc_val;
        vm->exc_val = CVM_UNBOUND;
        cvm_decref(vm, v);
    }
    if (vm->active_exc != CVM_UNBOUND && vm->active_exc != 0) {
        CvmValue v = vm->active_exc;
        vm->active_exc = CVM_UNBOUND;
        cvm_decref(vm, v);
    }
    vm->exc_pending = false;
    vm->exc_type[0] = '\0';
    vm->exc_msg[0] = '\0';
}

void cvm_thread_set_waiters(CvmVM *vm, uint32_t waiters) {
    __atomic_store_n(&vm->thread_waiters, waiters, __ATOMIC_RELEASE);
    if (waiters > 0) {
        __atomic_store_n(&vm->eval_breaker, 1U, __ATOMIC_RELEASE);
    } else {
        __atomic_store_n(&vm->eval_breaker, 0U, __ATOMIC_RELEASE);
    }
}

int cvm_thread_exec_callable(CvmVM *vm, CvmValue target, CvmValue args, CvmValue kwargs) {
    const CvmValue *argv = NULL;
    uint32_t argc = 0;
    if (args != CVM_UNBOUND && args != CVM_NONE && cvm_is_obj(args)) {
        CvmObjHeader *h = cvm_as_obj(args);
        if (h->kind == CVM_OBJ_TUPLE) {
            const CvmTuple *t = (const CvmTuple *)h;
            argv = t->items;
            argc = (uint32_t)t->len;
        } else if (h->kind == CVM_OBJ_LIST) {
            const CvmList *l = (const CvmList *)h;
            argv = l->items;
            argc = l->len;
        }
    }
    CvmDict *kw = NULL;
    if (kwargs != CVM_UNBOUND && kwargs != CVM_NONE && cvm_is_obj(kwargs) &&
        cvm_as_obj(kwargs)->kind == CVM_OBJ_DICT) {
        kw = (CvmDict *)cvm_as_obj(kwargs);
    }
    CvmValue res = cvm_call_value(vm, target, argv, argc, kw);
    if (res != CVM_UNBOUND) {
        cvm_decref(vm, res);
    }
    int failed = vm->exc_pending ? -1 : 0;
    if (vm->exc_pending) {
        cvm_clear_exception(vm);
    }
    return failed;
}
