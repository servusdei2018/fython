//go:build cvm && cgo

#include "cvm_val.h"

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

static void copy_cstr(char *dst, size_t dst_cap, const char *src) {
    if (dst_cap == 0) return;
    if (src == NULL) {
        dst[0] = '\0';
        return;
    }
    size_t n = strlen(src);
    if (n >= dst_cap) {
        n = dst_cap - 1;
    }
    memcpy(dst, src, n);
    dst[n] = '\0';
}

void cvm_set_exception(CvmVM *vm, const char *exc_type, const char *msg) {
    vm->exc_pending = true;
    copy_cstr(vm->exc_type, sizeof(vm->exc_type), exc_type);
    copy_cstr(vm->exc_msg, sizeof(vm->exc_msg), msg);
}

void cvm_clear_exception(CvmVM *vm) {
    vm->exc_pending = false;
    vm->exc_type[0] = '\0';
    vm->exc_msg[0] = '\0';
}

void cvm_vm_init(CvmVM *vm, uint64_t vm_id, CvmGoInvokeFn go_invoke) {
    memset(vm, 0, sizeof(*vm));
    cvm_slab_init(&vm->alloc);
    cvm_gc_init(vm);
    vm->vm_id = vm_id;
    vm->go_invoke = go_invoke;
    vm->max_frames = CVM_MAX_FRAMES;
    vm->stack_limit = vm->stack + CVM_STACK_CAP;

    vm->dead_go_handles = (uint64_t *)malloc(CVM_DEAD_HANDLES_INIT_CAP * sizeof(uint64_t));
    if (vm->dead_go_handles == NULL) {
        abort();
    }
    vm->dead_go_cap = CVM_DEAD_HANDLES_INIT_CAP;
    vm->dead_go_len = 0;

    vm->globals = cvm_dict_new(vm, 16);
    vm->builtins = cvm_dict_new(vm, 16);
}

void cvm_vm_destroy(CvmVM *vm) {
    if (vm->globals != NULL) {
        cvm_decref(vm, cvm_from_obj(vm->globals));
        vm->globals = NULL;
    }
    if (vm->builtins != NULL) {
        cvm_decref(vm, cvm_from_obj(vm->builtins));
        vm->builtins = NULL;
    }
    cvm_gc_collect(vm);
    free(vm->dead_go_handles);
    vm->dead_go_handles = NULL;
    vm->dead_go_len = 0;
    vm->dead_go_cap = 0;
    cvm_slab_destroy(&vm->alloc);
}
