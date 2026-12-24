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
