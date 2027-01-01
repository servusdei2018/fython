//go:build cvm && cgo

#include "../cvm_val.h"

#include <stdlib.h>

void cvm_vm_set_bridge_hooks(CvmVM *vm, CvmGoProxyOpFn proxy_op,
                             CvmGoImportFn import_fn, CvmGoCompileFn compile_fn) {
    vm->go_proxy_op = proxy_op;
    vm->go_import = import_fn;
    vm->go_compile = compile_fn;
}

void cvm_bridge_free_tables(CvmVM *vm) {
    if (vm == NULL) return;
    if (vm->proxy_ccall_table != NULL) {
        free(vm->proxy_ccall_table);
        vm->proxy_ccall_table = NULL;
    }
    vm->proxy_ccall_len = 0;
    vm->proxy_ccall_cap = 0;
}

uint32_t cvm_proxy_register_ccall(CvmVM *vm, const CvmProxyCCallEntry *entry) {
    if (vm == NULL || entry == NULL) return 0;
    if (vm->proxy_ccall_len == vm->proxy_ccall_cap) {
        uint32_t new_cap = vm->proxy_ccall_cap == 0 ? 64U : vm->proxy_ccall_cap * 2U;
        CvmProxyCCallEntry *np = (CvmProxyCCallEntry *)realloc(
            vm->proxy_ccall_table, (size_t)new_cap * sizeof(CvmProxyCCallEntry));
        if (np == NULL) return 0;
        vm->proxy_ccall_table = np;
        vm->proxy_ccall_cap = new_cap;
    }
    uint32_t idx = vm->proxy_ccall_len++;
    vm->proxy_ccall_table[idx] = *entry;
    return idx + 1U;
}

void cvm_proxy_set_ccall_idx(CvmValue proxy_val, uint32_t idx, uint8_t flags) {
    if (!cvm_is_obj(proxy_val) || cvm_as_obj(proxy_val)->kind != CVM_OBJ_GO_PROXY) return;
    CvmGoProxy *p = (CvmGoProxy *)cvm_as_obj(proxy_val);
    p->ccall_idx = idx;
    p->ccall_flags = flags;
}

uint32_t cvm_proxy_get_ccall_idx(CvmValue proxy_val) {
    if (!cvm_is_obj(proxy_val) || cvm_as_obj(proxy_val)->kind != CVM_OBJ_GO_PROXY) return 0;
    return ((const CvmGoProxy *)cvm_as_obj(proxy_val))->ccall_idx;
}

const CvmProxyCCallEntry *cvm_proxy_get_ccall_entry(CvmVM *vm, uint32_t idx) {
    if (vm == NULL || idx == 0 || idx > vm->proxy_ccall_len) return NULL;
    return &vm->proxy_ccall_table[idx - 1U];
}

/* Flatten one CvmValue into the bridge-side decode descriptor. Common values
 * are decoded without further C calls from Go; everything else carries the
 * original CvmValue in FALLBACK. */
static inline void cvm_arg_desc_fill(CvmValue v, CvmArgDesc *out) {
    out->kind = CVM_ARG_FALLBACK;
    out->flags = 0;
    out->len = 0;
    out->raw = (uint64_t)v;
    out->ptr = NULL;
    if (cvm_is_smi(v)) {
        out->kind = CVM_ARG_INT;
        out->raw = (uint64_t)(int64_t)cvm_as_smi(v);
        return;
    }
    if (cvm_is_sstr(v)) {
        out->kind = CVM_ARG_STR;
        out->flags = CVM_ARG_FLAG_SSTR;
        uint8_t n = cvm_sstr_len(v);
        char tmp[8];
        cvm_sstr_bytes(v, tmp);
        bool ascii = true;
        for (uint8_t i = 0; i < n; i++) {
            if ((uint8_t)tmp[i] >= 0x80U) {
                ascii = false;
                break;
            }
        }
        if (ascii) out->flags |= CVM_ARG_FLAG_ASCII;
        out->raw = (uint64_t)v;
        return;
    }
    if (cvm_is_imm(v)) {
        if (v == CVM_NONE) {
            out->kind = CVM_ARG_NONE;
            return;
        }
        if (v == CVM_TRUE || v == CVM_FALSE) {
            out->kind = CVM_ARG_BOOL;
            out->raw = (v == CVM_TRUE) ? 1U : 0U;
            return;
        }
        return;
    }
    const CvmObjHeader *hdr = cvm_as_obj(v);
    switch (hdr->kind) {
    case CVM_OBJ_STRING: {
        const CvmString *s = (const CvmString *)hdr;
        out->kind = CVM_ARG_STR;
        if (s->ascii != 0) out->flags = CVM_ARG_FLAG_ASCII;
        out->len = (int32_t)s->len;
        out->ptr = s->data;
        return;
    }
    case CVM_OBJ_BYTES: {
        const CvmBytes *b = (const CvmBytes *)hdr;
        out->kind = CVM_ARG_BYTES;
        out->len = (int32_t)b->len;
        out->ptr = (const char *)b->data;
        return;
    }
    case CVM_OBJ_FLOAT: {
        const CvmFloat *f = (const CvmFloat *)hdr;
        out->kind = CVM_ARG_FLOAT;
        memcpy(&out->raw, &f->val, sizeof(out->raw));
        return;
    }
    case CVM_OBJ_INT64:
        out->kind = CVM_ARG_INT;
        out->raw = (uint64_t)((const CvmInt64 *)hdr)->val;
        return;
    case CVM_OBJ_GO_PROXY: {
        const CvmGoProxy *p = (const CvmGoProxy *)hdr;
        if ((p->proxy_flags & CVM_PROXY_FLAG_VAL) != 0) {
            out->kind = CVM_ARG_GO_PROXY;
            out->raw = p->handle_id;
            /* Preserve the original object for the rare stale-handle
             * fallback path; not read on the fast path. */
            out->ptr = (const char *)hdr;
        }
        return;
    }
    default:
        return;
    }
}
static inline int cvm_proxy_dispatch(CvmVM *vm, CvmGoProxy *p, CvmProxyOp op,
                                     uint8_t sub_op, CvmValue arg1, CvmValue arg2,
                                     const CvmValue *args, uint32_t argc, CvmDict *kwargs,
                                     CvmValue *out_res) {
    if (CVM_UNLIKELY(vm->go_proxy_op == NULL)) {
        cvm_set_exception(vm, "RuntimeError", "Go proxy bridge not initialized");
        return -1;
    }
    CvmArgDesc stack_args[8];
    CvmArgDesc *args_desc = stack_args;
    if (CVM_UNLIKELY(argc > 8)) {
        args_desc = (CvmArgDesc *)malloc((size_t)argc * sizeof(CvmArgDesc));
        if (CVM_UNLIKELY(args_desc == NULL)) {
            cvm_set_exception(vm, "MemoryError", "out of memory");
            return -1;
        }
    }
    for (uint32_t i = 0; i < argc; i++) {
        cvm_arg_desc_fill(args[i], &args_desc[i]);
    }
    int rc = vm->go_proxy_op(vm->vm_id, p->handle_id, (uint8_t)op, sub_op,
                             arg1, arg2, args_desc, args, argc, kwargs, out_res);
    if (CVM_UNLIKELY(args_desc != stack_args)) {
        free(args_desc);
    }
    return rc;
}

__attribute__((noinline))
bool cvm_instance_is_iobase(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v) || cvm_as_obj(v)->kind != CVM_OBJ_INSTANCE) return false;
    if (vm->type_iobase == NULL) return false;
    CvmType *tp = ((const CvmInstance *)cvm_as_obj(v))->type;
    return cvm_type_is_subclass(tp, vm->type_iobase);
}

CVM_COLD_HELPER CvmValue cvm_proxy_getattr(CvmVM *vm, CvmGoProxy *p, CvmValue name) {
    /* PathFinder.find_distributions: delegate to the CVM-native
     * MetadataPathFinder (see cx_find_distributions in cvm_module.c). */
    {
        char ntmp[8];
        const char *np = NULL;
        uint32_t nl = 0;
        if (cvm_str_view(name, ntmp, &np, &nl) && nl == 18 && memcmp(np, "find_distributions", 18) == 0) {
            return cvm_pathfinder_find_distributions_bound(vm, name, cvm_from_obj(p));
        }
    }
    /* Bound-method cache: repeated `proxy.method` lookups (e.g. per-token
     * `pattern.match`) reuse the previously created callable binding. Only
     * callable results are cached; data attributes always re-dispatch. */
    if (p->cached_result != CVM_UNBOUND && cvm_val_equal(p->cached_name, name)) {
        CvmValue r = p->cached_result;
        cvm_incref(r);
        return r;
    }
    CvmValue out = CVM_UNBOUND;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_GETATTR, 0, name, CVM_NONE, NULL, 0, NULL, &out);
    if (rc != 0) {
        return CVM_UNBOUND;
    }
    bool cache_it = false;
    if (cvm_is_obj(out)) {
        uint8_t k = cvm_as_obj(out)->kind;
        if (k == CVM_OBJ_BUILTIN_FN || k == CVM_OBJ_FUNC || k == CVM_OBJ_BOUND_METHOD ||
            k == CVM_OBJ_METHOD_DESCR) {
            cache_it = true;
        } else if (k == CVM_OBJ_GO_PROXY) {
            /* Go-side attribute lookup returns a fresh Go bound method on
             * every access (e.g. a C-extension descriptor's __get__). Cache
             * the resulting callable proxy just like a CVM-native bound
             * method so repeated attribute lookups reuse it instead of
             * allocating a new Go method and proxy each time. */
            const CvmGoProxy *gp = (const CvmGoProxy *)cvm_as_obj(out);
            if ((gp->proxy_flags & CVM_PROXY_FLAG_BOUND_METHOD) != 0) {
                cache_it = true;
            }
        }
    }
    if (!cache_it && (p->proxy_flags & CVM_PROXY_FLAG_TYPE) != 0) {
        char ntmp[8];
        const char *np = NULL;
        uint32_t nl = 0;
        if (cvm_str_view(name, ntmp, &np, &nl)) {
            cache_it = (nl == 8 && memcmp(np, "__name__", 8) == 0) ||
                       (nl == 10 && memcmp(np, "__module__", 10) == 0) ||
                       (nl == 12 && memcmp(np, "__qualname__", 12) == 0) ||
                       (nl == 7 && memcmp(np, "__doc__", 7) == 0) ||
                       (nl == 14 && memcmp(np, "__parameters__", 14) == 0);
        }
    }
    if (cache_it) {
        CvmValue old_name = p->cached_name;
        CvmValue old_res = p->cached_result;
        cvm_incref(name);
        cvm_incref(out);
        p->cached_name = name;
        p->cached_result = out;
        if (old_name != CVM_UNBOUND) cvm_decref(vm, old_name);
        if (old_res != CVM_UNBOUND) cvm_decref(vm, old_res);
    }
    return out;
}

CVM_COLD_HELPER bool cvm_proxy_setattr(CvmVM *vm, CvmGoProxy *p, CvmValue name, CvmValue val) {
    CvmValue out = CVM_NONE;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_SETATTR, 0, name, val, NULL, 0, NULL, &out);
    if (out != CVM_NONE && out != CVM_UNBOUND) {
        cvm_decref(vm, out);
    }
    return rc == 0;
}

CVM_COLD_HELPER bool cvm_proxy_delattr(CvmVM *vm, CvmGoProxy *p, CvmValue name) {
    CvmValue out = CVM_NONE;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_DELATTR, 0, name, CVM_NONE, NULL, 0, NULL, &out);
    if (out != CVM_NONE && out != CVM_UNBOUND) {
        cvm_decref(vm, out);
    }
    return rc == 0;
}

CVM_COLD_HELPER CvmValue cvm_proxy_call(CvmVM *vm, CvmGoProxy *p, const CvmValue *args,
                                        uint32_t argc, CvmDict *kwargs) {
    CvmValue out = CVM_NONE;
    if ((p->proxy_flags & CVM_PROXY_FLAG_VAL) == 0 && kwargs == NULL && vm->go_invoke != NULL) {
        int rc = vm->go_invoke(vm->vm_id, p->handle_id, args, argc, &out);
        if (rc != 0) {
            return CVM_UNBOUND;
        }
        return out;
    }
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_CALL, 0, CVM_NONE, CVM_NONE, args, argc, kwargs, &out);
    if (rc != 0) {
        return CVM_UNBOUND;
    }
    return out;
}

CVM_COLD_HELPER CvmValue cvm_proxy_iter(CvmVM *vm, CvmGoProxy *p) {
    CvmValue out = CVM_UNBOUND;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_ITER, 0, CVM_NONE, CVM_NONE, NULL, 0, NULL, &out);
    if (rc != 0) {
        return CVM_UNBOUND;
    }
    return out;
}

CVM_COLD_HELPER CvmValue cvm_proxy_iternext(CvmVM *vm, CvmGoProxy *p, bool *exhausted) {
    CvmValue out = CVM_UNBOUND;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_ITERNEXT, 0, CVM_NONE, CVM_NONE, NULL, 0, NULL, &out);
    if (rc == 1) {
        if (exhausted != NULL) {
            *exhausted = true;
        }
        return CVM_UNBOUND;
    }
    if (rc != 0) {
        return CVM_UNBOUND;
    }
    if (exhausted != NULL) {
        *exhausted = false;
    }
    return out;
}

CVM_COLD_HELPER CvmValue cvm_proxy_getitem(CvmVM *vm, CvmGoProxy *p, CvmValue key) {
    CvmValue out = CVM_UNBOUND;
    CvmValue karr[1] = { key };
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_GETITEM, 0, key, CVM_NONE, karr, 1, NULL, &out);
    if (rc != 0) {
        return CVM_UNBOUND;
    }
    return out;
}

CVM_COLD_HELPER bool cvm_proxy_setitem(CvmVM *vm, CvmGoProxy *p, CvmValue key, CvmValue val) {
    CvmValue out = CVM_NONE;
    CvmValue kvarr[2] = { key, val };
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_SETITEM, 0, key, val, kvarr, 2, NULL, &out);
    if (out != CVM_NONE && out != CVM_UNBOUND) {
        cvm_decref(vm, out);
    }
    return rc == 0;
}

CVM_COLD_HELPER bool cvm_proxy_delitem(CvmVM *vm, CvmGoProxy *p, CvmValue key) {
    CvmValue out = CVM_NONE;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_DELITEM, 0, key, CVM_NONE, NULL, 0, NULL, &out);
    if (out != CVM_NONE && out != CVM_UNBOUND) {
        cvm_decref(vm, out);
    }
    return rc == 0;
}

CVM_COLD_HELPER int64_t cvm_proxy_len(CvmVM *vm, CvmGoProxy *p) {
    CvmValue out = CVM_NONE;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_LEN, 0, CVM_NONE, CVM_NONE, NULL, 0, NULL, &out);
    if (rc != 0) {
        return -1;
    }
    int64_t n = 0;
    bool ok = cvm_val_as_i64(out, &n);
    cvm_decref(vm, out);
    if (!ok) {
        cvm_set_exception(vm, "TypeError", "__len__() should return >= 0");
        return -1;
    }
    return n;
}

CVM_COLD_HELPER CvmValue cvm_proxy_memoryview(CvmVM *vm, CvmGoProxy *p) {
    CvmValue out = CVM_UNBOUND;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_MEMORYVIEW, 0, CVM_NONE, CVM_NONE, NULL, 0, NULL, &out);
    if (rc != 0) {
        return CVM_UNBOUND;
    }
    return out;
}

__attribute__((noinline, cold)) CvmValue cvm_proxy_tobytes(CvmVM *vm, CvmGoProxy *p) {
    CvmValue out = CVM_UNBOUND;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_TOBYTES, 0, CVM_NONE, CVM_NONE, NULL, 0, NULL, &out);
    if (rc == 1) return CVM_NOT_IMPL;
    if (rc != 0) return CVM_UNBOUND;
    return out;
}

CVM_COLD_HELPER bool cvm_proxy_bool(CvmVM *vm, CvmGoProxy *p) {
    CvmValue out = CVM_TRUE;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_BOOL, 0, CVM_NONE, CVM_NONE, NULL, 0, NULL, &out);
    if (rc != 0) {
        return false;
    }
    bool res = (out == CVM_TRUE);
    cvm_decref(vm, out);
    return res;
}

CVM_COLD_HELPER bool cvm_proxy_callable(CvmVM *vm, CvmGoProxy *p) {
    if ((p->proxy_flags & CVM_PROXY_FLAG_VAL) == 0 ||
        (p->proxy_flags & (CVM_PROXY_FLAG_BUILTIN_FN | CVM_PROXY_FLAG_TYPE | CVM_PROXY_FLAG_BOUND_METHOD)) != 0) {
        return true;
    }
    CvmValue out = CVM_FALSE;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_CALLABLE, 0, CVM_NONE, CVM_NONE, NULL, 0, NULL, &out);
    if (rc != 0) {
        return false;
    }
    bool res = (out == CVM_TRUE);
    cvm_decref(vm, out);
    return res;
}

/* Richcmp with an explicit proxy value (for instances wrapping a proxy
 * base_val, where the operand itself is not the proxy object). */
CVM_COLD_HELPER CvmValue cvm_proxy_richcmp_p(CvmVM *vm, CvmValue pval, CvmValue other,
                                             uint8_t cmp_op, bool proxy_is_a) {
    CvmGoProxy *p = (CvmGoProxy *)cvm_as_obj(pval);
    if ((p->proxy_flags & CVM_PROXY_FLAG_TYPE) != 0) {
        if (cmp_op <= CVM_CMP_GTE) {
            bool eq = (pval == other) ||
                      (cvm_is_obj(other) && cvm_as_obj(other)->kind == CVM_OBJ_GO_PROXY &&
                       ((CvmGoProxy *)cvm_as_obj(other))->handle_id == p->handle_id);
            if (cmp_op == CVM_CMP_EQ) return cvm_from_bool(eq);
            if (cmp_op == CVM_CMP_NEQ) return cvm_from_bool(!eq);
            return CVM_NOT_IMPL;
        }
    }
    uint8_t sub = (uint8_t)(cmp_op | (proxy_is_a ? 0U : 0x80U));
    CvmValue out = CVM_UNBOUND;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_RICHCMP, sub, other, CVM_NONE, NULL, 0, NULL, &out);
    if (rc == 1) return CVM_NOT_IMPL;
    if (rc != 0) return CVM_UNBOUND;
    return out;
}

CVM_COLD_HELPER CvmValue cvm_proxy_richcmp(CvmVM *vm, CvmValue a, CvmValue b,
                                           uint8_t cmp_op, bool a_is_proxy) {
    CvmGoProxy *p = a_is_proxy ? (CvmGoProxy *)cvm_as_obj(a) : (CvmGoProxy *)cvm_as_obj(b);
    CvmValue other = a_is_proxy ? b : a;
    if ((p->proxy_flags & CVM_PROXY_FLAG_TYPE) != 0 && cmp_op <= CVM_CMP_GTE) {
        CvmValue self = a_is_proxy ? a : b;
        bool eq = (self == other) ||
                  (cvm_is_obj(other) && cvm_as_obj(other)->kind == CVM_OBJ_GO_PROXY &&
                   ((CvmGoProxy *)cvm_as_obj(other))->handle_id == p->handle_id);
        if (cmp_op == CVM_CMP_EQ) return cvm_from_bool(eq);
        if (cmp_op == CVM_CMP_NEQ) return cvm_from_bool(!eq);
        return CVM_NOT_IMPL;
    }
    uint8_t sub = (uint8_t)(cmp_op | (a_is_proxy ? 0U : 0x80U));
    CvmValue out = CVM_UNBOUND;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_RICHCMP, sub, other, CVM_NONE, NULL, 0, NULL, &out);
    if (rc == 1) {
        return CVM_NOT_IMPL;
    }
    if (rc != 0) {
        return CVM_UNBOUND;
    }
    return out;
}

/* Three-way ordering (-1, 0, +1) for min/max/sort/sequence richcmp when at
 * least one operand is a CVM_OBJ_GO_PROXY. Sets *handled=true if the proxy
 * resolved either '<' or '>', or *err=true if an exception was raised. */
CVM_COLD_HELPER int cvm_proxy_cmp_three_way(CvmVM *vm, CvmValue a, CvmValue b,
                                            bool *handled, bool *err) {
    bool a_proxy = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY;
    *handled = false;
    CvmValue r_lt = cvm_proxy_richcmp(vm, a, b, CVM_CMP_LT, a_proxy);
    if (r_lt == CVM_UNBOUND) { *err = true; return 0; }
    if (r_lt != CVM_NOT_IMPL) {
        *handled = true;
        bool t = cvm_val_truthy_full(vm, r_lt);
        cvm_decref(vm, r_lt);
        if (vm->exc_pending) { *err = true; return 0; }
        if (t) return -1;
    }
    CvmValue r_gt = cvm_proxy_richcmp(vm, a, b, CVM_CMP_GT, a_proxy);
    if (r_gt == CVM_UNBOUND) { *err = true; return 0; }
    if (r_gt != CVM_NOT_IMPL) {
        *handled = true;
        bool t = cvm_val_truthy_full(vm, r_gt);
        cvm_decref(vm, r_gt);
        if (vm->exc_pending) { *err = true; return 0; }
        if (t) return 1;
    }
    return 0;
}

CVM_COLD_HELPER CvmValue cvm_proxy_repr(CvmVM *vm, CvmGoProxy *p) {
    CvmValue out = CVM_UNBOUND;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_REPR, 0, CVM_NONE, CVM_NONE, NULL, 0, NULL, &out);
    if (rc != 0) {
        return CVM_UNBOUND;
    }
    return out;
}

CVM_COLD_HELPER CvmValue cvm_proxy_str(CvmVM *vm, CvmGoProxy *p) {
    CvmValue out = CVM_UNBOUND;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_STR, 0, CVM_NONE, CVM_NONE, NULL, 0, NULL, &out);
    if (rc != 0) {
        return CVM_UNBOUND;
    }
    return out;
}

CVM_COLD_HELPER bool cvm_proxy_contains(CvmVM *vm, CvmGoProxy *p, CvmValue item, bool *err) {
    CvmValue out = CVM_FALSE;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_CONTAINS, 0, item, CVM_NONE, NULL, 0, NULL, &out);
    if (rc != 0) {
        if (err != NULL) *err = true;
        return false;
    }
    bool res = (out == CVM_TRUE);
    cvm_decref(vm, out);
    return res;
}

CVM_COLD_HELPER int cvm_proxy_isinstance(CvmVM *vm, CvmValue obj, CvmValue cls) {
    CvmGoProxy *p = NULL;
    uint8_t sub = 0;
    CvmValue other = CVM_NONE;
    if (cvm_is_obj(cls) && cvm_as_obj(cls)->kind == CVM_OBJ_GO_PROXY) {
        p = (CvmGoProxy *)cvm_as_obj(cls);
        other = obj;
        sub = 0; /* proxy is cls */
    } else if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_GO_PROXY) {
        p = (CvmGoProxy *)cvm_as_obj(obj);
        other = cls;
        sub = 1; /* proxy is obj */
    } else {
        return 0;
    }
    CvmValue out = CVM_FALSE;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_ISINSTANCE, sub, other, CVM_NONE, NULL, 0, NULL, &out);
    if (rc != 0) {
        return -1;
    }
    int res = (out == CVM_TRUE) ? 1 : 0;
    cvm_decref(vm, out);
    return res;
}

/* issubclass check where cls is a Go-host type proxy: delegates to the Go
 * host (sub=0: proxy is the subclass candidate, arg1 is the target). */
CVM_COLD_HELPER int cvm_proxy_issubclass(CvmVM *vm, CvmValue cls, CvmValue target) {
    if (!cvm_is_obj(cls) || cvm_as_obj(cls)->kind != CVM_OBJ_GO_PROXY) return 0;
    CvmGoProxy *p = (CvmGoProxy *)cvm_as_obj(cls);
    CvmValue out = CVM_FALSE;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_ISSUBCLASS, 0, target, CVM_NONE, NULL, 0, NULL, &out);
    if (rc != 0) return -1;
    int res = (out == CVM_TRUE) ? 1 : 0;
    cvm_decref(vm, out);
    return res;
}

CVM_COLD_HELPER CvmValue cvm_proxy_new_instance(CvmVM *vm, CvmGoProxy *base) {
    CvmValue out = CVM_UNBOUND;
    int rc = cvm_proxy_dispatch(vm, base, CVM_PROXY_NEW_INSTANCE, 0, CVM_NONE, CVM_NONE, NULL, 0, NULL, &out);
    if (rc != 0) return CVM_UNBOUND;
    return out;
}

CVM_COLD_HELPER int64_t cvm_proxy_hash(CvmVM *vm, CvmGoProxy *p) {
    if (p->hash_valid) return p->cached_hash;
    CvmValue out = CVM_NONE;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_HASH, 0, CVM_NONE, CVM_NONE, NULL, 0, NULL, &out);
    if (rc != 0) {
        return 0;
    }
    int64_t h = 0;
    cvm_val_as_i64(out, &h);
    cvm_decref(vm, out);
    p->cached_hash = h;
    p->hash_valid = 1;
    return h;
}

CVM_COLD_HELPER CvmValue cvm_proxy_binary_op(CvmVM *vm, CvmValue a, CvmValue b,
                                             uint8_t bin_op, bool a_is_proxy) {
    CvmGoProxy *p = a_is_proxy ? (CvmGoProxy *)cvm_as_obj(a) : (CvmGoProxy *)cvm_as_obj(b);
    CvmValue other = a_is_proxy ? b : a;
    uint8_t sub = (uint8_t)(bin_op | (a_is_proxy ? 0U : 0x80U));
    CvmValue out = CVM_UNBOUND;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_BINARY_OP, sub, other, CVM_NONE, NULL, 0, NULL, &out);
    if (rc == 1) {
        return CVM_NOT_IMPL;
    }
    if (rc != 0) {
        return CVM_UNBOUND;
    }
    return out;
}

/* Re-entrant C -> Go -> C entrypoint: saves/restores pending exception state and
 * invokes a CVM callable above vm->sp_cursor without clobbering outer frames. */
CvmValue cvm_call_value_from_go(CvmVM *vm, CvmValue callable, const CvmValue *args,
                                uint32_t argc, CvmDict *kwargs) {
    bool saved_pending = vm->exc_pending;
    CvmValue saved_exc_val = vm->exc_val;
    char saved_type[64];
    char saved_msg[256];
    if (saved_pending) {
        memcpy(saved_type, vm->exc_type, sizeof(saved_type));
        memcpy(saved_msg, vm->exc_msg, sizeof(saved_msg));
        vm->exc_pending = false;
        vm->exc_val = CVM_UNBOUND;
        vm->exc_type[0] = '\0';
        vm->exc_msg[0] = '\0';
    }

    CvmValue res = cvm_call_value(vm, callable, args, argc, kwargs);

    if (!vm->exc_pending && saved_pending) {
        vm->exc_pending = true;
        vm->exc_val = saved_exc_val;
        memcpy(vm->exc_type, saved_type, sizeof(saved_type));
        memcpy(vm->exc_msg, saved_msg, sizeof(saved_msg));
    } else if (saved_pending && saved_exc_val != CVM_UNBOUND) {
        cvm_decref(vm, saved_exc_val);
    }
    return res;
}

/* Grow the VM-owned descriptor scratch to hold at least n entries. Aborts on
 * allocation failure, matching the rest of the VM's out-of-memory policy. */
__attribute__((noinline))
static CvmArgDesc *cvm_bridge_reserve(CvmVM *vm, uint32_t n) {
    if (n <= vm->bridge_items_cap) {
        return vm->bridge_items;
    }
    uint32_t nc = (vm->bridge_items_cap == 0) ? 64 : vm->bridge_items_cap;
    while (nc < n) {
        nc *= 2;
    }
    CvmArgDesc *nb = (CvmArgDesc *)realloc(vm->bridge_items, (size_t)nc * sizeof(CvmArgDesc));
    if (nb == NULL) {
        abort();
    }
    vm->bridge_items = nb;
    vm->bridge_items_cap = nc;
    return nb;
}

/* Flatten every element of a tuple or list into the VM descriptor scratch in
 * one pass. Returns the element count (0 on allocation failure). */
__attribute__((noinline))
uint32_t cvm_bridge_export_seq(CvmVM *vm, CvmValue v) {
    const CvmObjHeader *hdr = cvm_as_obj(v);
    uint32_t n = (hdr->kind == CVM_OBJ_TUPLE)
                     ? ((const CvmTuple *)hdr)->len
                     : ((const CvmList *)hdr)->len;
    CvmArgDesc *buf = cvm_bridge_reserve(vm, (n == 0) ? 1 : n);
    if (hdr->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *t = (const CvmTuple *)hdr;
        for (uint32_t i = 0; i < n; i++) {
            cvm_arg_desc_fill(t->items[i], &buf[i]);
        }
    } else {
        const CvmList *l = (const CvmList *)hdr;
        for (uint32_t i = 0; i < n; i++) {
            cvm_arg_desc_fill(l->items[i], &buf[i]);
        }
    }
    return n;
}

/* Flatten every entry of a dict into the VM descriptor scratch as interleaved
 * key/value descriptors in insertion order. Returns the descriptor count
 * (2 * entries; 0 on allocation failure). */
__attribute__((noinline))
uint32_t cvm_bridge_export_dict(CvmVM *vm, CvmValue v) {
    const CvmDict *d = (const CvmDict *)cvm_as_obj(v);
    uint32_t cap = cvm_dict_nentries(d);
    CvmArgDesc *buf = cvm_bridge_reserve(vm, (cap == 0) ? 2 : cap * 2);
    uint32_t k = 0;
    for (uint32_t i = 0; i < cap; i++) {
        CvmValue ck, cv;
        if (cvm_dict_entry_at_idx(d, i, &ck, &cv)) {
            cvm_arg_desc_fill(ck, &buf[k++]);
            cvm_arg_desc_fill(cv, &buf[k++]);
        }
    }
    return k;
}

/* Rebuild a plain Go container tree from a postfix CvmBridgeItem stream in a
 * single crossing. Children precede their parent, so container records pop
 * their operands off the build stack and take ownership of them. */
__attribute__((noinline))
CvmValue cvm_bridge_import(CvmVM *vm, const CvmBridgeItem *items, uint32_t n,
                           const uint8_t *data, uint32_t data_len) {
    (void)data_len;
    CvmValue stack_local[64];
    CvmValue *stack = stack_local;
    uint32_t cap = 64;
    if (n > 64) {
        stack = (CvmValue *)malloc((size_t)n * sizeof(CvmValue));
        if (stack == NULL) {
            abort();
        }
        cap = n;
    }
    uint32_t sp = 0;
    CvmValue result = CVM_NONE;
    for (uint32_t i = 0; i < n; i++) {
        const CvmBridgeItem *it = &items[i];
        CvmValue v = CVM_NONE;
        switch (it->kind) {
        case CVM_BR_NONE:
            v = CVM_NONE;
            break;
        case CVM_BR_BOOL:
            v = it->payload ? CVM_TRUE : CVM_FALSE;
            break;
        case CVM_BR_INT:
            v = cvm_int_from_i64(vm, (int64_t)it->payload);
            break;
        case CVM_BR_FLOAT: {
            double d;
            memcpy(&d, &it->payload, sizeof(d));
            v = cvm_float_new(vm, d);
            break;
        }
        case CVM_BR_STR:
            v = cvm_string_new(vm, (const char *)(data + it->data_off), it->len);
            break;
        case CVM_BR_BYTES:
            v = cvm_from_obj(cvm_bytes_new(vm, data + it->data_off, it->len));
            break;
        case CVM_BR_TUPLE: {
            uint32_t c = it->children;
            CvmTuple *t = cvm_tuple_new(vm, c);
            for (uint32_t k = 0; k < c; k++) {
                t->items[k] = stack[sp - c + k];
            }
            sp -= c;
            cvm_tuple_finalize_gc(vm, t);
            v = cvm_from_obj(t);
            break;
        }
        case CVM_BR_LIST: {
            uint32_t c = it->children;
            CvmList *l = cvm_list_new(vm, c ? c : 1);
            for (uint32_t k = 0; k < c; k++) {
                CvmValue child = stack[sp - c + k];
                cvm_list_append(vm, l, child);
                cvm_decref(vm, child);
            }
            sp -= c;
            v = cvm_from_obj(l);
            break;
        }
        case CVM_BR_DICT: {
            uint32_t c = it->children;
            CvmDict *d = cvm_dict_new(vm, c * 2 + 4);
            for (uint32_t k = 0; k < c; k++) {
                CvmValue ck = stack[sp - 2 * c + 2 * k];
                CvmValue cv = stack[sp - 2 * c + 2 * k + 1];
                cvm_dict_set(vm, d, ck, cv);
                cvm_decref(vm, ck);
                cvm_decref(vm, cv);
            }
            sp -= 2 * c;
            v = cvm_from_obj(d);
            break;
        }
        default:
            v = CVM_NONE;
            break;
        }
        if (sp >= cap) {
            break;
        }
        stack[sp++] = v;
    }
    if (sp > 0) {
        result = stack[sp - 1];
        for (uint32_t k = 0; k + 1 < sp; k++) {
            cvm_decref(vm, stack[k]);
        }
    }
    if (stack != stack_local) {
        free(stack);
    }
    return result;
}
