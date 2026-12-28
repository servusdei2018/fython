#ifndef CVM_CGO_HELPERS_H
#define CVM_CGO_HELPERS_H

#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include "cvm_vm.h"

static inline uint64_t cvm_current_tid(void) {
    return (uint64_t)(uintptr_t)pthread_self();
}

CvmThreadExecState *cvm_thread_state_new(uint32_t ident);
void cvm_thread_state_save(CvmVM *vm, CvmThreadExecState *st);
void cvm_thread_state_restore(CvmVM *vm, const CvmThreadExecState *st);
void cvm_thread_state_free(CvmVM *vm, CvmThreadExecState *st);
void cvm_thread_state_free_buffers(CvmThreadExecState *st);
void cvm_thread_state_clear_exc(CvmVM *vm);
void cvm_thread_set_waiters(CvmVM *vm, uint32_t waiters);
int cvm_thread_exec_callable(CvmVM *vm, CvmValue target, CvmValue args, CvmValue kwargs);
void cvm_time_sleep_install(CvmVM *vm, CvmDict *d);

static inline CvmValue cvm_val_none(void)     { return CVM_NONE; }
static inline CvmValue cvm_val_false(void)    { return CVM_FALSE; }
static inline CvmValue cvm_val_true(void)     { return CVM_TRUE; }
static inline CvmValue cvm_val_not_impl(void) { return CVM_NOT_IMPL; }
static inline CvmValue cvm_val_ellipsis(void) { return CVM_ELLIPSIS; }
static inline CvmValue cvm_val_unbound(void)  { return CVM_UNBOUND; }

static inline void cvm_slice_parts(CvmValue v, CvmValue *start, CvmValue *stop, CvmValue *step) {
    const CvmSlice *s = (const CvmSlice *)cvm_as_obj(v);
    *start = s->start;
    *stop = s->stop;
    *step = s->step;
}

static inline CvmValue cvm_gc_get_objects_builtin(CvmVM *vm, CvmValue name) {
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, cvm_gc_m_get_objects, name);
    return cvm_from_obj(bf);
}

/* True when the pending exception is SystemExit with code None/0
 * (successful interpreter exit, not an error). */
static inline int cvm_exc_is_system_exit_zero(CvmVM *vm) {
    if (!vm->exc_pending || vm->exc_val == CVM_UNBOUND || !cvm_is_obj(vm->exc_val)) return 0;
    const CvmObjHeader *h = cvm_as_obj(vm->exc_val);
    if (h->kind != CVM_OBJ_EXC) return 0;
    const CvmException *e = (const CvmException *)h;
    if (e->exc_type == NULL) return 0;
    {
        char tmp[8];
        const char *p = NULL;
        uint32_t l = 0;
        if (!cvm_str_view(e->exc_type->name, tmp, &p, &l)) return 0;
        if (!(l == 10 && memcmp(p, "SystemExit", 10) == 0)) return 0;
    }
    if (e->args == NULL || e->args->len == 0) return 1;
    {
        CvmValue a = e->args->items[0];
        int64_t code = -1;
        if (a == CVM_NONE) return 1;
        return (cvm_val_as_i64(a, &code) && code == 0) ? 1 : 0;
    }
}

static inline int cvm_val_kind_go(CvmValue v) {
    if (cvm_is_smi(v))  return 100;
    if (cvm_is_sstr(v)) return 101;
    if (cvm_is_imm(v)) {
        if (v == CVM_NONE)     return 102;
        if (v == CVM_FALSE)    return 103;
        if (v == CVM_TRUE)     return 104;
        if (v == CVM_NOT_IMPL) return 105;
        if (v == CVM_ELLIPSIS) return 106;
        return 107;
    }
    return (int)cvm_as_obj(v)->kind;
}

static inline double cvm_float_val(CvmValue v) {
    return ((const CvmFloat *)cvm_as_obj(v))->val;
}

static inline uint32_t cvm_str_extract(CvmValue v, char *buf, uint32_t cap) {
    if (cvm_is_sstr(v)) {
        char tmp[8];
        cvm_sstr_bytes(v, tmp);
        uint32_t n = cvm_sstr_len(v);
        if (n > cap) n = cap;
        if (n > 0) memcpy(buf, tmp, n);
        return n;
    }
    const CvmString *ps = (const CvmString *)cvm_as_obj(v);
    uint32_t n = ps->len;
    if (n > cap) n = cap;
    if (n > 0) memcpy(buf, ps->data, n);
    return ps->len;
}

typedef struct CvmStrView {
    const char *ptr;
    uint32_t len;
    uint8_t ascii;
} CvmStrView;

static inline CvmStrView cvm_heap_str_view(CvmValue v) {
    const CvmString *ps = (const CvmString *)cvm_as_obj(v);
    CvmStrView out;
    out.ptr = ps->data;
    out.len = ps->len;
    out.ascii = ps->ascii;
    return out;
}

/* Pin a heap string in slot, releasing the evicted pin after retaining the new one. */
static inline void cvm_str_cache_pin(CvmVM *vm, uint8_t slot, CvmValue new_val) {
    CvmValue old = vm->str_bridge_pins[slot];
    cvm_incref(new_val);
    vm->str_bridge_pins[slot] = new_val;
    if (old != 0 && old != CVM_UNBOUND) {
        cvm_decref(vm, old);
    }
}

static inline uint32_t cvm_tuple_len(CvmValue v) {
    return ((const CvmTuple *)cvm_as_obj(v))->len;
}

static inline CvmValue cvm_tuple_item(CvmValue v, uint32_t idx) {
    return ((const CvmTuple *)cvm_as_obj(v))->items[idx];
}

static inline uint32_t cvm_list_len(CvmValue v) {
    return ((const CvmList *)cvm_as_obj(v))->len;
}

static inline CvmValue cvm_list_item(CvmValue v, uint32_t idx) {
    return ((const CvmList *)cvm_as_obj(v))->items[idx];
}

static inline uint32_t cvm_dict_cap(CvmValue v) {
    return cvm_dict_nentries((const CvmDict *)cvm_as_obj(v));
}

static inline uint32_t cvm_dict_version_go(CvmValue v) {
    return ((const CvmDict *)cvm_as_obj(v))->version;
}

static inline int cvm_dict_entry_at(CvmValue v, uint32_t idx, CvmValue *out_k, CvmValue *out_v) {
    return cvm_dict_entry_at_idx((const CvmDict *)cvm_as_obj(v), idx, out_k, out_v) ? 1 : 0;
}

static inline int cvm_bigint_extract_i64(CvmValue v, int64_t *out) {
    return cvm_bigint_to_i64((const CvmBigInt *)cvm_as_obj(v), out) ? 1 : 0;
}

static inline uint32_t cvm_bigint_limbs_len(CvmValue v) {
    return ((const CvmBigInt *)cvm_as_obj(v))->len;
}

static inline uint32_t cvm_bigint_limb_at(CvmValue v, uint32_t idx) {
    return ((const CvmBigInt *)cvm_as_obj(v))->limbs[idx];
}

static inline int cvm_bigint_is_neg(CvmValue v) {
    return ((const CvmBigInt *)cvm_as_obj(v))->hdr.aux != 0 ? 1 : 0;
}

static inline CvmValue cvm_arg_at(const CvmValue *args, uint32_t idx) {
    return args[idx];
}

static inline void cvm_set_global_c(CvmVM *vm, const char *name, uint32_t name_len, CvmValue val) {
    CvmValue k = cvm_string_new(vm, name, name_len);
    cvm_dict_set(vm, vm->globals, k, val);
    cvm_decref(vm, k);
}

static inline void cvm_set_builtin_c(CvmVM *vm, const char *name, uint32_t name_len, CvmValue val) {
    CvmValue k = cvm_string_new(vm, name, name_len);
    cvm_dict_set(vm, vm->builtins, k, val);
    cvm_decref(vm, k);
}

static inline CvmValue cvm_get_global_c(CvmVM *vm, const char *name, uint32_t name_len, int *found) {
    CvmValue k = cvm_string_new(vm, name, name_len);
    CvmValue out = CVM_UNBOUND;
    *found = cvm_dict_get(vm->globals, k, &out) ? 1 : 0;
    if (*found) {
        cvm_incref(out);
    }
    cvm_decref(vm, k);
    return out;
}

static inline int cvm_vm_has_exc(const CvmVM *vm) {
    return vm->exc_pending ? 1 : 0;
}

/* Transfer ownership of the pending exception value out of the VM and clear
 * the pending exception state. Returns CVM_UNBOUND when no value is stored. */
static inline CvmValue cvm_take_exc_val(CvmVM *vm) {
    if (!vm->exc_pending) return CVM_UNBOUND;
    CvmValue v = vm->exc_val;
    vm->exc_val = CVM_UNBOUND;
    vm->exc_pending = false;
    vm->exc_type[0] = '\0';
    vm->exc_msg[0] = '\0';
    return v;
}

static inline void cvm_exc_top_frame(const CvmVM *vm, char *buf, uint32_t cap) {
    if (cap == 0) return;
    buf[0] = '\0';
    if (vm->exc_val == CVM_UNBOUND || !cvm_is_obj(vm->exc_val) ||
        cvm_as_obj(vm->exc_val)->kind != CVM_OBJ_EXC) {
        return;
    }
    const CvmException *exc = (const CvmException *)cvm_as_obj(vm->exc_val);
    CvmValue tbv = exc->tb;
    /* Walk to deepest frame (closest to raise site). */
    const CvmTraceback *last = NULL;
    int guard = 0;
    while (cvm_is_obj(tbv) && cvm_as_obj(tbv)->kind == CVM_OBJ_TRACEBACK && guard++ < 64) {
        last = (const CvmTraceback *)cvm_as_obj(tbv);
        tbv = last->tb_next;
    }
    if (last == NULL) return;
    char ft[8], nt[8];
    const char *fp = "?"; uint32_t fl = 1;
    const char *np = "?"; uint32_t nl = 1;
    cvm_str_view(last->tb_filename, ft, &fp, &fl);
    cvm_str_view(last->tb_funcname, nt, &np, &nl);
    snprintf(buf, cap, " at %.*s:%u in %.*s",
             (int)(fl < 80 ? fl : 80), fp, last->tb_lineno, (int)(nl < 48 ? nl : 48), np);
}

static inline CvmValue cvm_iter_drain_to_list(CvmVM *vm, CvmValue iterable) {
    CvmValue it = cvm_get_iter(vm, iterable);
    if (it == CVM_UNBOUND) return CVM_UNBOUND;
    CvmList *lst = cvm_list_new(vm, 8);
    for (;;) {
        bool exhausted = false;
        CvmValue item = cvm_iter_next(vm, it, &exhausted);
        if (exhausted) break;
        if (item == CVM_UNBOUND) {
            cvm_decref(vm, it);
            cvm_decref(vm, cvm_from_obj(lst));
            return CVM_UNBOUND;
        }
        cvm_list_append(vm, lst, item);
        cvm_decref(vm, item);
    }
    cvm_decref(vm, it);
    return cvm_from_obj(lst);
}

static inline CvmValue cvm_bound_self(CvmValue v) {
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_BOUND_METHOD) {
        return ((const CvmBoundMethod *)cvm_as_obj(v))->self;
    }
    return CVM_UNBOUND;
}

static inline CvmValue cvm_instance_base_val(CvmValue v) {
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
        return ((const CvmInstance *)cvm_as_obj(v))->base_val;
    }
    return CVM_UNBOUND;
}

static inline CvmType *cvm_instance_type_of(CvmValue v) {
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
        return ((const CvmInstance *)cvm_as_obj(v))->type;
    }
    return NULL;
}

/* Returns the shadow CvmType cached on a Go-proxy value (the materialized
 * CVM type created for a Go-proxy base), or CVM_UNBOUND when v is not a proxy
 * or has no shadow yet. Lets the Go bridge recover the owning Go type for a
 * shadow CvmType that appears in a subclass MRO. */
static inline CvmValue cvm_go_proxy_cached_shadow(CvmValue v) {
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_GO_PROXY) {
        return ((const CvmGoProxy *)cvm_as_obj(v))->cached_shadow;
    }
    return CVM_UNBOUND;
}

static inline uint32_t cvm_type_name_copy(CvmType *t, char *buf, uint32_t cap) {
    if (t == NULL) return 0;
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    if (!cvm_str_view(t->name, tmp, &p, &len)) return 0;
    uint32_t n = len < cap ? len : cap;
    if (n > 0) memcpy(buf, p, n);
    return len;
}

static inline CvmValue cvm_instance_dict_val(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v) || cvm_as_obj(v)->kind != CVM_OBJ_INSTANCE) return CVM_UNBOUND;
    CvmDict *d = cvm_instance_get_dict(vm, (CvmInstance *)cvm_as_obj(v));
    if (d == NULL) return CVM_UNBOUND;
    return cvm_from_obj(d);
}

static inline int cvm_instance_slot_count(CvmValue v) {
    if (!cvm_is_obj(v) || cvm_as_obj(v)->kind != CVM_OBJ_INSTANCE) return -1;
    return (int)((const CvmInstance *)cvm_as_obj(v))->hdr.aux;
}

static inline void cvm_tuple_set_item(CvmTuple *t, uint32_t idx, CvmValue val_owned) {
    t->items[idx] = val_owned;
}

static inline void cvm_instance_set_slot_c(CvmVM *vm, CvmInstance *inst,
                                           const char *name, uint32_t name_len,
                                           CvmValue val) {
    CvmValue k = cvm_string_new_ascii(vm, name, name_len);
    cvm_instance_set_slot(vm, inst, k, val, NULL, NULL);
    cvm_decref(vm, k);
}

/* Native io type values for the CVM-side io module intercept.
 * which: 0=StringIO 1=BytesIO 2=TextIOBase 3=IOBase 4=BufferedIOBase 5=deque.
 * Returns an owned (incref'd) type value or CVM_UNBOUND. */
static inline CvmValue cvm_native_io_type_val(CvmVM *vm, int which) {
    CvmType *t = NULL;
    switch (which) {
    case 0: t = vm->type_stringio; break;
    case 1: t = vm->type_bytesio; break;
    case 2: t = vm->type_textiobase; break;
    case 3: t = vm->type_iobase; break;
    case 4: t = vm->type_bufferediobase; break;
    case 5: t = vm->type_deque; break;
    case 6: t = vm->type_rawiobase; break;
    case 7: t = vm->type_unsupported_operation; break;
    default: break;
    }
    if (t == NULL) return CVM_UNBOUND;
    CvmValue v = cvm_from_obj(t);
    cvm_incref(v);
    return v;
}

static inline int cvm_val_complex_parts(CvmVM *vm, CvmValue v, double *re, double *im) {
    if (!cvm_is_obj(v) || cvm_as_obj(v)->kind != CVM_OBJ_INSTANCE) return 0;
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(v);
    if (vm->type_complex == NULL || !cvm_type_is_subclass(inst->type, vm->type_complex)) return 0;
    CvmValue bv = inst->base_val;
    if (!cvm_is_obj(bv) || cvm_as_obj(bv)->kind != CVM_OBJ_TUPLE) return 0;
    CvmTuple *t = (CvmTuple *)cvm_as_obj(bv);
    if (t->len != 2) return 0;
    if (!cvm_is_obj(t->items[0]) || cvm_as_obj(t->items[0])->kind != CVM_OBJ_FLOAT) return 0;
    if (!cvm_is_obj(t->items[1]) || cvm_as_obj(t->items[1])->kind != CVM_OBJ_FLOAT) return 0;
    *re = ((CvmFloat *)cvm_as_obj(t->items[0]))->val;
    *im = ((CvmFloat *)cvm_as_obj(t->items[1]))->val;
    return 1;
}

static inline int cvm_instance_mirror_needed(CvmValue v) {
    if (!cvm_is_obj(v) || cvm_as_obj(v)->kind != CVM_OBJ_INSTANCE) return 0;
    const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(v);
    if (cvm_is_obj(inst->base_val) &&
        cvm_as_obj(inst->base_val)->kind == CVM_OBJ_GO_PROXY) {
        return 1;
    }
    const CvmType *t = inst->type;
    if (t == NULL || t->mro == NULL) return 0;
    if ((t->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) == 0) return 1;
    uint32_t n = t->mro->len;
    for (uint32_t i = 0; i < n; i++) {
        CvmValue b = t->mro->items[i];
        if (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY) return 1;
    }
    return 0;
}

static inline int cvm_instance_has_fspath(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v)) return 0;
    CvmType *t = cvm_val_type(vm, v);
    if (t == NULL) return 0;
    CvmValue k = cvm_string_new(vm, "__fspath__", 10);
    CvmValue r = cvm_type_lookup_mro(t, k);
    int found = (r != CVM_UNBOUND);
    cvm_decref(vm, k);
    if (found) return 1;
    if (cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
        CvmDict *d = ((const CvmInstance *)cvm_as_obj(v))->dict;
        if (d != NULL) {
            CvmValue k2 = cvm_string_new(vm, "__fspath__", 10);
            CvmValue dv = CVM_UNBOUND;
            int has = cvm_dict_get(d, k2, &dv) ? 1 : 0;
            cvm_decref(vm, k2);
            return has;
        }
    }
    return 0;
}

#endif /* CVM_CGO_HELPERS_H */
