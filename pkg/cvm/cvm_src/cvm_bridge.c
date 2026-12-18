//go:build cvm && cgo

#include "../cvm_val.h"

#include <stdlib.h>

void cvm_vm_set_bridge_hooks(CvmVM *vm, CvmGoProxyOpFn proxy_op,
                             CvmGoImportFn import_fn, CvmGoCompileFn compile_fn) {
    vm->go_proxy_op = proxy_op;
    vm->go_import = import_fn;
    vm->go_compile = compile_fn;
}

static inline int cvm_proxy_dispatch(CvmVM *vm, CvmGoProxy *p, CvmProxyOp op,
                                     uint8_t sub_op, CvmValue arg1, CvmValue arg2,
                                     const CvmValue *args, uint32_t argc, CvmDict *kwargs,
                                     CvmValue *out_res) {
    if (CVM_UNLIKELY(vm->go_proxy_op == NULL)) {
        cvm_set_exception(vm, "RuntimeError", "Go proxy bridge not initialized");
        return -1;
    }
    return vm->go_proxy_op(vm->vm_id, p->handle_id, (uint8_t)op, sub_op,
                           arg1, arg2, args, argc, kwargs, out_res);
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
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_GETITEM, 0, key, CVM_NONE, NULL, 0, NULL, &out);
    if (rc != 0) {
        return CVM_UNBOUND;
    }
    return out;
}

CVM_COLD_HELPER bool cvm_proxy_setitem(CvmVM *vm, CvmGoProxy *p, CvmValue key, CvmValue val) {
    CvmValue out = CVM_NONE;
    int rc = cvm_proxy_dispatch(vm, p, CVM_PROXY_SETITEM, 0, key, val, NULL, 0, NULL, &out);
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

CVM_COLD_HELPER uint32_t cvm_proxy_hash(CvmVM *vm, CvmGoProxy *p) {
    if (p->hash_valid) return (uint32_t)p->cached_hash;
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
    return (uint32_t)h;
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
