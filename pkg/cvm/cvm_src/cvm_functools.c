//go:build cvm && cgo

/*
 * Native C _functools module for CvmVM:
 *   - partial (with nested flattening, Placeholder support, stack-allocated fast call)
 *   - Placeholder / _PlaceholderType
 *   - reduce
 *   - _lru_cache_wrapper (unbounded, disabled, and bounded intrusive-table LRU ring)
 */

#include "../cvm_val.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

/* ---------------- internal allocation & helper utilities ---------------- */

static void *ft_gc_new(CvmVM *vm, size_t obj_size, uint8_t kind) {
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, sizeof(CvmGCHead) + obj_size, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    void *obj = (void *)cvm_gc_to_obj(gc);
    memset(obj, 0, obj_size);
    cvm_hdr_init((CvmObjHeader *)obj, kind, 0, cls, 0);
    cvm_gc_track(vm, (CvmObjHeader *)obj);
    return obj;
}

static bool ft_is_callable(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v)) return false;
    uint8_t k = cvm_as_obj(v)->kind;
    if (k == CVM_OBJ_FUNC || k == CVM_OBJ_BUILTIN_FN || k == CVM_OBJ_METHOD_DESCR ||
        k == CVM_OBJ_BOUND_METHOD || k == CVM_OBJ_TYPE || k == CVM_OBJ_GO_PROXY ||
        k == CVM_OBJ_PARTIAL || k == CVM_OBJ_LRU_CACHE ||
        k == CVM_OBJ_JSON_SCANNER || k == CVM_OBJ_JSON_ENCODER) {
        return true;
    }
    if (k == CVM_OBJ_INSTANCE) {
        CvmValue ck = cvm_string_new_ascii(vm, "__call__", 8);
        bool has = cvm_type_lookup_mro(((const CvmInstance *)cvm_as_obj(v))->type, ck) != CVM_UNBOUND;
        cvm_decref(vm, ck);
        return has;
    }
    return false;
}

static void ft_dict_set_cstr(CvmVM *vm, CvmDict *d, const char *k, CvmValue v) {
    CvmValue kv = cvm_string_new_ascii(vm, k, (uint32_t)strlen(k));
    cvm_dict_set(vm, d, kv, v);
    cvm_decref(vm, kv);
}

static void ft_type_add_method(CvmVM *vm, CvmType *t, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new_ascii(vm, name, (uint32_t)strlen(name));
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, nv, t);
    cvm_dict_set(vm, t->dict, nv, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, nv);
}

static void ft_type_add_static(CvmVM *vm, CvmType *t, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new_ascii(vm, name, (uint32_t)strlen(name));
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, fn, nv);
    CvmStaticMethod *sm = cvm_staticmethod_new(vm, cvm_from_obj(bf));
    cvm_dict_set(vm, t->dict, nv, cvm_from_obj(sm));
    cvm_decref(vm, cvm_from_obj(sm));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, nv);
}

static CvmType *ft_make_type(CvmVM *vm, const char *name, const char *module_name, uint32_t flags) {
    CvmValue nv = cvm_string_new_ascii(vm, name, (uint32_t)strlen(name));
    CvmTuple *bases = cvm_tuple_new(vm, 1);
    cvm_incref(cvm_from_obj(vm->type_object));
    bases->items[0] = cvm_from_obj(vm->type_object);
    CvmType *t = cvm_type_new(vm, nv, bases, NULL, vm->type_type, flags);
    cvm_decref(vm, nv);
    cvm_decref(vm, cvm_from_obj(bases));
    if (module_name != NULL) {
        CvmValue mv = cvm_string_new_ascii(vm, module_name, (uint32_t)strlen(module_name));
        ft_dict_set_cstr(vm, t->dict, "__module__", mv);
        cvm_decref(vm, mv);
    }
    return t;
}

/* ---------------- Placeholder / _PlaceholderType ---------------- */

static CvmValue ft_placeholder_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc != 1 || (kw != NULL && kw->count > 0)) {
        cvm_set_exception(vm, "TypeError", "_PlaceholderType takes no arguments");
        return CVM_UNBOUND;
    }
    (void)args;
    cvm_incref(vm->placeholder_singleton);
    return vm->placeholder_singleton;
}

static CvmValue ft_placeholder_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    return cvm_string_new_ascii(vm, "Placeholder", 11);
}

static CvmValue ft_placeholder_reduce(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    return cvm_string_new_ascii(vm, "Placeholder", 11);
}

/* ---------------- partial ---------------- */

static inline bool ft_is_placeholder(const CvmVM *vm, CvmValue v) {
    return vm->placeholder_singleton != CVM_UNBOUND && v == vm->placeholder_singleton;
}

static uint32_t ft_count_placeholders(const CvmVM *vm, const CvmValue *items, uint32_t len) {
    uint32_t count = 0;
    for (uint32_t i = 0; i < len; i++) {
        if (ft_is_placeholder(vm, items[i])) count++;
    }
    return count;
}

static CvmPartial *ft_partial_alloc(CvmVM *vm, CvmType *cls, CvmValue func,
                                    CvmTuple *args_tup, CvmDict *kw_dict, uint32_t phcount) {
    CvmPartial *p = (CvmPartial *)ft_gc_new(vm, sizeof(CvmPartial), CVM_OBJ_PARTIAL);
    cvm_incref(cvm_from_obj(cls));
    p->type = cls;
    cvm_incref(func);
    p->func = func;
    cvm_incref(cvm_from_obj(args_tup));
    p->args = args_tup;
    cvm_incref(cvm_from_obj(kw_dict));
    p->keywords = kw_dict;
    p->attrs = NULL;
    p->phcount = phcount;
    return p;
}

static CvmValue ft_partial_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "type 'functools.partial' takes at least one argument");
        return CVM_UNBOUND;
    }
    if (!cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "partial.__new__(X): X is not a type object");
        return CVM_UNBOUND;
    }
    CvmType *cls = (CvmType *)cvm_as_obj(args[0]);
    CvmValue func = args[1];
    const CvmValue *pargs = args + 2;
    uint32_t pargc = argc - 2U;

    if (!ft_is_callable(vm, func)) {
        cvm_set_exception(vm, "TypeError", "the first argument must be callable");
        return CVM_UNBOUND;
    }
    if (pargc > 0 && ft_is_placeholder(vm, pargs[pargc - 1U])) {
        cvm_set_exception(vm, "TypeError", "trailing Placeholders are not allowed");
        return CVM_UNBOUND;
    }
    if (kw != NULL && kw->count > 0) {
        uint32_t n = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k, v;
            if (cvm_dict_entry_at_idx(kw, i, &k, &v) && ft_is_placeholder(vm, v)) {
                cvm_set_exception(vm, "TypeError", "Placeholder cannot be passed as a keyword argument");
                return CVM_UNBOUND;
            }
        }
    }

    CvmTuple *merged_args = NULL;
    CvmDict *merged_kw = NULL;
    uint32_t phcount = 0;

    if (cvm_is_obj(func) && cvm_as_obj(func)->kind == CVM_OBJ_PARTIAL) {
        /* Flatten nested partial: merge inner args + outer args, inner keywords + outer keywords. */
        CvmPartial *inner = (CvmPartial *)cvm_as_obj(func);
        uint32_t in_len = (inner->args != NULL) ? (uint32_t)inner->args->hdr.aux : 0U;
        if (inner->phcount == 0U || pargc == 0U) {
            uint32_t total = in_len + pargc;
            merged_args = cvm_tuple_new(vm, (uint16_t)total);
            for (uint32_t i = 0; i < in_len; i++) {
                CvmValue v = inner->args->items[i];
                cvm_incref(v);
                merged_args->items[i] = v;
            }
            for (uint32_t i = 0; i < pargc; i++) {
                CvmValue v = pargs[i];
                cvm_incref(v);
                merged_args->items[in_len + i] = v;
            }
        } else {
            /* Fill inner placeholders with outer pargs in order, then append surplus pargs. */
            uint32_t extra = (pargc > inner->phcount) ? (pargc - inner->phcount) : 0U;
            uint32_t total = in_len + extra;
            merged_args = cvm_tuple_new(vm, (uint16_t)total);
            uint32_t p_idx = 0;
            for (uint32_t i = 0; i < in_len; i++) {
                CvmValue v = inner->args->items[i];
                if (ft_is_placeholder(vm, v) && p_idx < pargc) {
                    v = pargs[p_idx++];
                }
                cvm_incref(v);
                merged_args->items[i] = v;
            }
            for (uint32_t i = 0; i < extra; i++) {
                CvmValue v = pargs[p_idx + i];
                cvm_incref(v);
                merged_args->items[in_len + i] = v;
            }
        }
        phcount = ft_count_placeholders(vm, merged_args->items, (uint32_t)merged_args->hdr.aux);

        merged_kw = (inner->keywords != NULL && inner->keywords->count > 0)
                        ? cvm_dict_copy(vm, inner->keywords)
                        : cvm_dict_new(vm, 4);
        if (kw != NULL && kw->count > 0) {
            uint32_t n = cvm_dict_nentries(kw);
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k, v;
                if (cvm_dict_entry_at_idx(kw, i, &k, &v)) {
                    cvm_dict_set(vm, merged_kw, k, v);
                }
            }
        }
        func = inner->func;
    } else {
        merged_args = cvm_tuple_new(vm, (uint16_t)pargc);
        for (uint32_t i = 0; i < pargc; i++) {
            cvm_incref(pargs[i]);
            merged_args->items[i] = pargs[i];
        }
        phcount = ft_count_placeholders(vm, merged_args->items, pargc);
        merged_kw = (kw != NULL && kw->count > 0) ? cvm_dict_copy(vm, kw) : cvm_dict_new(vm, 4);
    }

    CvmPartial *p = ft_partial_alloc(vm, cls, func, merged_args, merged_kw, phcount);
    cvm_decref(vm, cvm_from_obj(merged_args));
    cvm_decref(vm, cvm_from_obj(merged_kw));
    return cvm_from_obj(p);
}

CvmValue cvm_partial_call(CvmVM *vm, CvmPartial *p, const CvmValue *args, uint32_t argc,
                          CvmDict *kwargs) {
    uint32_t bound_len = (p->args != NULL) ? (uint32_t)p->args->hdr.aux : 0U;
    CvmValue arg_buf[16];
    CvmValue *call_args = NULL;
    uint32_t total_argc = 0;

    if (CVM_LIKELY(p->phcount == 0U)) {
        total_argc = bound_len + argc;
        if (total_argc == 0U) {
            call_args = arg_buf;
        } else if (bound_len == 0U) {
            call_args = (CvmValue *)args;
        } else if (argc == 0U) {
            call_args = p->args->items;
        } else {
            call_args = (total_argc <= 16U)
                            ? arg_buf
                            : (CvmValue *)malloc((size_t)total_argc * sizeof(CvmValue));
            if (!call_args) abort();
            for (uint32_t i = 0; i < bound_len; i++) call_args[i] = p->args->items[i];
            for (uint32_t i = 0; i < argc; i++) call_args[bound_len + i] = args[i];
        }
    } else {
        if (argc < p->phcount) {
            char msg[128];
            snprintf(msg, sizeof(msg),
                     "missing positional arguments in 'partial' call; expected at least %u, got %u",
                     p->phcount, argc);
            cvm_set_exception(vm, "TypeError", msg);
            return CVM_UNBOUND;
        }
        uint32_t extra = argc - p->phcount;
        total_argc = bound_len + extra;
        call_args = (total_argc <= 16U)
                        ? arg_buf
                        : (CvmValue *)malloc((size_t)total_argc * sizeof(CvmValue));
        if (!call_args) abort();
        uint32_t a_idx = 0;
        for (uint32_t i = 0; i < bound_len; i++) {
            CvmValue v = p->args->items[i];
            call_args[i] = ft_is_placeholder(vm, v) ? args[a_idx++] : v;
        }
        for (uint32_t i = 0; i < extra; i++) {
            call_args[bound_len + i] = args[a_idx + i];
        }
    }

    CvmDict *call_kw = NULL;
    bool free_kw = false;
    bool has_bound_kw = (p->keywords != NULL && p->keywords->count > 0);
    bool has_call_kw = (kwargs != NULL && kwargs->count > 0);

    if (!has_bound_kw) {
        call_kw = has_call_kw ? kwargs : NULL;
    } else if (!has_call_kw) {
        call_kw = p->keywords;
    } else {
        call_kw = cvm_dict_copy(vm, p->keywords);
        free_kw = true;
        uint32_t n = cvm_dict_nentries(kwargs);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k, v;
            if (cvm_dict_entry_at_idx(kwargs, i, &k, &v)) {
                cvm_dict_set(vm, call_kw, k, v);
            }
        }
    }

    CvmValue res = cvm_call_value(vm, p->func, call_args, total_argc, call_kw);

    if (free_kw) cvm_decref(vm, cvm_from_obj(call_kw));
    if (call_args != arg_buf && call_args != args &&
        (p->args == NULL || call_args != p->args->items)) {
        free(call_args);
    }
    return res;
}

static CvmValue ft_partial_m_call(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_PARTIAL) {
        cvm_set_exception(vm, "TypeError", "partial.__call__ expected partial instance");
        return CVM_UNBOUND;
    }
    return cvm_partial_call(vm, (CvmPartial *)cvm_as_obj(args[0]), args + 1, argc - 1U, kw);
}

static CvmValue ft_partial_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_PARTIAL) {
        cvm_set_exception(vm, "TypeError", "partial.__repr__ expected partial instance");
        return CVM_UNBOUND;
    }
    CvmPartial *p = (CvmPartial *)cvm_as_obj(args[0]);
    CvmType *cls = (p->type != NULL) ? p->type : vm->type_partial;

    /* Build "{module}.{qualname}({func!r}, ...)" */
    CvmValue k_mod = cvm_string_new_ascii(vm, "__module__", 10);
    CvmValue mod_v = cvm_type_lookup_mro(cls, k_mod);
    cvm_decref(vm, k_mod);
    if (mod_v == CVM_UNBOUND) {
        mod_v = cvm_string_new_ascii(vm, "functools", 9);
    } else {
        cvm_incref(mod_v);
    }

    char mtmp[7], ntmp[7];
    const char *mp = "functools";
    uint32_t ml = 9;
    cvm_str_view(mod_v, mtmp, &mp, &ml);
    const char *np = "partial";
    uint32_t nl = 7;
    if (cls != NULL) cvm_str_view(cls->name, ntmp, &np, &nl);

    /* Dynamic string buffer */
    size_t cap = (size_t)ml + (size_t)nl + 64U;
    char *buf = (char *)malloc(cap);
    if (!buf) abort();
    size_t len = 0;

    #define FT_APPEND(ptr, sz) do { \
        size_t _sz = (sz); \
        if (len + _sz + 1U > cap) { \
            while (len + _sz + 1U > cap) cap *= 2U; \
            buf = (char *)realloc(buf, cap); \
            if (!buf) abort(); \
        } \
        memcpy(buf + len, (ptr), _sz); \
        len += _sz; \
    } while (0)

    FT_APPEND(mp, ml);
    FT_APPEND(".", 1);
    FT_APPEND(np, nl);
    FT_APPEND("(", 1);
    cvm_decref(vm, mod_v);

    CvmValue fr = cvm_val_to_repr(vm, p->func);
    if (fr == CVM_UNBOUND) { free(buf); return CVM_UNBOUND; }
    char rtmp[7]; const char *rp = NULL; uint32_t rl = 0;
    if (cvm_str_view(fr, rtmp, &rp, &rl)) FT_APPEND(rp, rl);
    cvm_decref(vm, fr);

    if (p->args != NULL) {
        uint16_t nargs = p->args->hdr.aux;
        for (uint16_t i = 0; i < nargs; i++) {
            FT_APPEND(", ", 2);
            CvmValue ar = cvm_val_to_repr(vm, p->args->items[i]);
            if (ar == CVM_UNBOUND) { free(buf); return CVM_UNBOUND; }
            if (cvm_str_view(ar, rtmp, &rp, &rl)) FT_APPEND(rp, rl);
            cvm_decref(vm, ar);
        }
    }

    if (p->keywords != NULL && p->keywords->count > 0) {
        uint32_t n = cvm_dict_nentries(p->keywords);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k, v;
            if (!cvm_dict_entry_at_idx(p->keywords, i, &k, &v)) continue;
            FT_APPEND(", ", 2);
            char ktmp[7]; const char *kp = NULL; uint32_t kl = 0;
            if (cvm_str_view(k, ktmp, &kp, &kl)) {
                FT_APPEND(kp, kl);
            } else {
                CvmValue ks = cvm_val_to_str(vm, k);
                if (ks != CVM_UNBOUND) {
                    if (cvm_str_view(ks, ktmp, &kp, &kl)) FT_APPEND(kp, kl);
                    cvm_decref(vm, ks);
                }
            }
            FT_APPEND("=", 1);
            CvmValue vr = cvm_val_to_repr(vm, v);
            if (vr == CVM_UNBOUND) { free(buf); return CVM_UNBOUND; }
            if (cvm_str_view(vr, rtmp, &rp, &rl)) FT_APPEND(rp, rl);
            cvm_decref(vm, vr);
        }
    }

    FT_APPEND(")", 1);
    #undef FT_APPEND

    CvmValue out = cvm_string_new(vm, buf, (uint32_t)len);
    free(buf);
    return out;
}

static CvmValue ft_partial_m_reduce(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_PARTIAL) {
        cvm_set_exception(vm, "TypeError", "partial.__reduce__ expected partial instance");
        return CVM_UNBOUND;
    }
    CvmPartial *p = (CvmPartial *)cvm_as_obj(args[0]);
    CvmType *cls = (p->type != NULL) ? p->type : vm->type_partial;

    CvmTuple *ctor_args = cvm_tuple_new(vm, 1);
    cvm_incref(p->func);
    ctor_args->items[0] = p->func;

    CvmTuple *state = cvm_tuple_new(vm, 4);
    cvm_incref(p->func);
    state->items[0] = p->func;
    cvm_incref(cvm_from_obj(p->args));
    state->items[1] = cvm_from_obj(p->args);
    if (p->keywords != NULL) {
        cvm_incref(cvm_from_obj(p->keywords));
        state->items[2] = cvm_from_obj(p->keywords);
    } else {
        state->items[2] = cvm_from_obj(cvm_dict_new(vm, 4));
    }
    if (p->attrs != NULL && p->attrs->count > 0) {
        cvm_incref(cvm_from_obj(p->attrs));
        state->items[3] = cvm_from_obj(p->attrs);
    } else {
        state->items[3] = CVM_NONE;
    }

    CvmTuple *res = cvm_tuple_new(vm, 3);
    cvm_incref(cvm_from_obj(cls));
    res->items[0] = cvm_from_obj(cls);
    res->items[1] = cvm_from_obj(ctor_args);
    res->items[2] = cvm_from_obj(state);
    return cvm_from_obj(res);
}

static CvmValue ft_partial_m_setstate(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_PARTIAL) {
        cvm_set_exception(vm, "TypeError", "partial.__setstate__ expects 1 argument");
        return CVM_UNBOUND;
    }
    CvmPartial *p = (CvmPartial *)cvm_as_obj(args[0]);
    CvmValue st = args[1];
    if (!cvm_is_obj(st) || cvm_as_obj(st)->kind != CVM_OBJ_TUPLE) {
        cvm_set_exception(vm, "TypeError", "argument to __setstate__ must be a tuple");
        return CVM_UNBOUND;
    }
    CvmTuple *t = (CvmTuple *)cvm_as_obj(st);
    if (t->hdr.aux != 4) {
        char msg[64];
        snprintf(msg, sizeof(msg), "expected 4 items in state, got %u", (unsigned)t->hdr.aux);
        cvm_set_exception(vm, "TypeError", msg);
        return CVM_UNBOUND;
    }
    CvmValue fn = t->items[0];
    CvmValue a = t->items[1];
    CvmValue kwds = t->items[2];
    CvmValue ns = t->items[3];
    if (!ft_is_callable(vm, fn) ||
        !cvm_is_obj(a) || cvm_as_obj(a)->kind != CVM_OBJ_TUPLE ||
        (kwds != CVM_NONE && (!cvm_is_obj(kwds) || cvm_as_obj(kwds)->kind != CVM_OBJ_DICT)) ||
        (ns != CVM_NONE && (!cvm_is_obj(ns) || cvm_as_obj(ns)->kind != CVM_OBJ_DICT))) {
        cvm_set_exception(vm, "TypeError", "invalid partial state");
        return CVM_UNBOUND;
    }
    CvmTuple *atup = (CvmTuple *)cvm_as_obj(a);
    if (atup->hdr.aux > 0 && ft_is_placeholder(vm, atup->items[atup->hdr.aux - 1U])) {
        cvm_set_exception(vm, "TypeError", "trailing Placeholders are not allowed");
        return CVM_UNBOUND;
    }
    uint32_t ph = ft_count_placeholders(vm, atup->items, (uint32_t)atup->hdr.aux);

    CvmValue old_fn = p->func;
    CvmTuple *old_args = p->args;
    CvmDict *old_kw = p->keywords;
    CvmDict *old_attrs = p->attrs;

    cvm_incref(fn);
    p->func = fn;
    cvm_incref(a);
    p->args = atup;
    if (kwds == CVM_NONE) {
        p->keywords = cvm_dict_new(vm, 4);
    } else {
        cvm_incref(kwds);
        p->keywords = (CvmDict *)cvm_as_obj(kwds);
    }
    if (ns == CVM_NONE) {
        p->attrs = NULL;
    } else {
        cvm_incref(ns);
        p->attrs = (CvmDict *)cvm_as_obj(ns);
    }
    p->phcount = ph;

    if (old_fn != CVM_UNBOUND) cvm_decref(vm, old_fn);
    if (old_args != NULL) cvm_decref(vm, cvm_from_obj(old_args));
    if (old_kw != NULL) cvm_decref(vm, cvm_from_obj(old_kw));
    if (old_attrs != NULL) cvm_decref(vm, cvm_from_obj(old_attrs));
    return CVM_NONE;
}

static CvmValue ft_partial_m_get(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || argc > 3) {
        cvm_set_exception(vm, "TypeError", "__get__ expected 2 or 3 arguments");
        return CVM_UNBOUND;
    }
    if (args[1] == CVM_NONE) {
        cvm_incref(args[0]);
        return args[0];
    }
    return cvm_from_obj(cvm_bound_method_new(vm, args[0], args[1]));
}

/* ---------------- reduce ---------------- */

static CvmValue ft_reduce(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (kw != NULL && kw->count > 0) {
        cvm_set_exception(vm, "TypeError", "reduce() takes no keyword arguments");
        return CVM_UNBOUND;
    }
    if (argc < 2 || argc > 3) {
        char msg[80];
        snprintf(msg, sizeof(msg), "reduce expected at most 3 arguments, got %u", argc);
        cvm_set_exception(vm, "TypeError", msg);
        return CVM_UNBOUND;
    }
    CvmValue fn = args[0];
    CvmValue iter = cvm_get_iter(vm, args[1]);
    if (iter == CVM_UNBOUND) return CVM_UNBOUND;

    CvmValue result = CVM_UNBOUND;
    bool exhausted = false;
    if (argc == 3) {
        result = args[2];
        cvm_incref(result);
    } else {
        result = cvm_iter_next(vm, iter, &exhausted);
        if (vm->exc_pending) {
            cvm_decref(vm, iter);
            return CVM_UNBOUND;
        }
        if (exhausted) {
            cvm_decref(vm, iter);
            cvm_set_exception(vm, "TypeError", "reduce() of empty iterable with no initial value");
            return CVM_UNBOUND;
        }
    }

    for (;;) {
        exhausted = false;
        CvmValue item = cvm_iter_next(vm, iter, &exhausted);
        if (vm->exc_pending) {
            cvm_decref(vm, result);
            cvm_decref(vm, iter);
            return CVM_UNBOUND;
        }
        if (exhausted) break;
        CvmValue call_args[2] = { result, item };
        CvmValue next_res = cvm_call_value(vm, fn, call_args, 2, NULL);
        cvm_decref(vm, result);
        cvm_decref(vm, item);
        if (next_res == CVM_UNBOUND && vm->exc_pending) {
            cvm_decref(vm, iter);
            return CVM_UNBOUND;
        }
        result = next_res;
    }

    cvm_decref(vm, iter);
    return result;
}

/* ---------------- _lru_cache_wrapper ---------------- */

/* Intrusive open-addressing hash table with backward-shift deletion (zero tombstones). */

static void lru_table_rehash(CvmLRUCache *c, uint32_t new_cap) {
    CvmLRUNode **nb = (CvmLRUNode **)calloc(new_cap, sizeof(CvmLRUNode *));
    if (!nb) abort();
    uint32_t mask = new_cap - 1U;
    if (c->buckets != NULL) {
        for (uint32_t i = 0; i < c->bucket_cap; i++) {
            CvmLRUNode *n = c->buckets[i];
            if (n == NULL) continue;
            uint32_t idx = n->hash & mask;
            while (nb[idx] != NULL) idx = (idx + 1U) & mask;
            nb[idx] = n;
        }
        free(c->buckets);
    }
    c->buckets = nb;
    c->bucket_cap = new_cap;
}

static inline CvmLRUNode *lru_table_find(const CvmLRUCache *c, CvmValue key, uint32_t h) {
    if (c->bucket_cap == 0U) return NULL;
    uint32_t mask = c->bucket_cap - 1U;
    uint32_t idx = h & mask;
    for (;;) {
        CvmLRUNode *n = c->buckets[idx];
        if (n == NULL) return NULL;
        if (n->hash == h && (n->key == key || cvm_val_equal(n->key, key))) {
            return n;
        }
        idx = (idx + 1U) & mask;
    }
}

static void lru_table_insert(CvmLRUCache *c, CvmLRUNode *node) {
    if (c->bucket_cap == 0U) {
        lru_table_rehash(c, 16U);
    } else if ((c->currsize + 1U) * 3U >= c->bucket_cap * 2U) {
        lru_table_rehash(c, c->bucket_cap * 2U);
    }
    uint32_t mask = c->bucket_cap - 1U;
    uint32_t idx = node->hash & mask;
    while (c->buckets[idx] != NULL) {
        idx = (idx + 1U) & mask;
    }
    c->buckets[idx] = node;
}

/* Backward-shift deletion: eliminates tombstones completely so steady eviction never degrades. */
static void lru_table_remove(CvmLRUCache *c, const CvmLRUNode *node) {
    if (c->bucket_cap == 0U) return;
    uint32_t mask = c->bucket_cap - 1U;
    uint32_t idx = node->hash & mask;
    while (c->buckets[idx] != NULL) {
        if (c->buckets[idx] == node) {
            uint32_t hole = idx;
            uint32_t cur = (hole + 1U) & mask;
            while (c->buckets[cur] != NULL) {
                uint32_t ideal = c->buckets[cur]->hash & mask;
                /* Check if `cur` can move backward into `hole` (cyclic distance). */
                uint32_t dist_cur = (cur - ideal) & mask;
                uint32_t dist_hole = (hole - ideal) & mask;
                if (dist_hole < dist_cur) {
                    c->buckets[hole] = c->buckets[cur];
                    hole = cur;
                }
                cur = (cur + 1U) & mask;
            }
            c->buckets[hole] = NULL;
            return;
        }
        idx = (idx + 1U) & mask;
    }
}

void cvm_lru_cache_detach_and_clear(CvmVM *vm, CvmLRUCache *c) {
    /* Detach ring and clear buckets BEFORE decref'ing keys/results (re-entrancy & ASan safe). */
    CvmLRUNode *head = NULL;
    if (c->root.next != NULL && c->root.next != &c->root) {
        head = c->root.next;
        c->root.prev->next = NULL;
    }
    c->root.prev = &c->root;
    c->root.next = &c->root;

    free(c->buckets);
    c->buckets = NULL;
    c->bucket_cap = 0;
    c->currsize = 0;

    if (c->cache != NULL) {
        cvm_dict_clear(vm, c->cache);
    }

    while (head != NULL) {
        CvmLRUNode *next = head->next;
        CvmValue k = head->key;
        CvmValue r = head->result;
        free(head);
        if (k != CVM_UNBOUND) cvm_decref(vm, k);
        if (r != CVM_UNBOUND) cvm_decref(vm, r);
        head = next;
    }
}

static bool ft_check_hashable(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v)) return true;
    const CvmObjHeader *h = cvm_as_obj(v);
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_LIST:
    case CVM_OBJ_DICT:
    case CVM_OBJ_SET:
    case CVM_OBJ_BYTEARRAY:
        cvm_set_exception(vm, "TypeError", "unhashable type");
        return false;
    case CVM_OBJ_TUPLE: {
        const CvmTuple *t = (const CvmTuple *)h;
        for (uint16_t i = 0; i < t->hdr.aux; i++) {
            if (!ft_check_hashable(vm, t->items[i])) return false;
        }
        return true;
    }
    case CVM_OBJ_INSTANCE: {
        const CvmInstance *inst = (const CvmInstance *)h;
        CvmValue kh = cvm_string_new_ascii(vm, "__hash__", 8);
        CvmValue hfn = cvm_type_lookup_mro(inst->type, kh);
        cvm_decref(vm, kh);
        if (hfn == CVM_NONE) {
            cvm_set_exception(vm, "TypeError", "unhashable type");
            return false;
        }
        return true;
    }
    default:
        return true;
    }
}

/* Exact CPython fasttypes = {int, str} unwrapped as bare single-arg keys when typed=False.
 * Excludes bool, float, bytes, and tuple so 1 (int) is bare while 1.0 (float) and True (bool)
 * are wrapped as 1-tuples, matching CPython 3.15.2 _make_key / cache_info() parity exactly. */
static inline bool ft_is_lru_fast_scalar(CvmValue v) {
    if (cvm_is_smi(v) || cvm_is_sstr(v)) {
        return true;
    }
    if (cvm_is_obj(v)) {
        uint8_t k = cvm_as_obj(v)->kind;
        return k == CVM_OBJ_STRING || k == CVM_OBJ_INT64 || k == CVM_OBJ_BIGINT;
    }
    return false;
}

static CvmValue ft_lru_make_key(CvmVM *vm, const CvmValue *args, uint32_t argc,
                                CvmDict *kwargs, bool typed, bool *key_owned) {
    bool has_kw = (kwargs != NULL && kwargs->count > 0);

    /* Fast path: single scalar arg, no kwargs, typed=False -> zero tuple allocation. */
    if (CVM_LIKELY(argc == 1U && !has_kw && !typed && ft_is_lru_fast_scalar(args[0]))) {
        *key_owned = false;
        return args[0];
    }

    /* Validate hashability of all positional and keyword values. */
    for (uint32_t i = 0; i < argc; i++) {
        if (!ft_check_hashable(vm, args[i])) return CVM_UNBOUND;
    }
    uint32_t kw_count = 0;
    if (has_kw) {
        uint32_t n = cvm_dict_nentries(kwargs);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k, v;
            if (!cvm_dict_entry_at_idx(kwargs, i, &k, &v)) continue;
            if (!ft_check_hashable(vm, v)) return CVM_UNBOUND;
            kw_count++;
        }
    }

    /* Total tuple length:
     *   argc + (has_kw ? 1 + 2*kw_count : 0) + (typed ? argc + kw_count : 0) */
    uint32_t total = argc;
    if (has_kw) total += 1U + 2U * kw_count;
    if (typed) total += argc + kw_count;

    CvmTuple *tup = cvm_tuple_new(vm, (uint16_t)total);
    uint32_t pos = 0;
    for (uint32_t i = 0; i < argc; i++) {
        cvm_incref(args[i]);
        tup->items[pos++] = args[i];
    }
    if (has_kw) {
        cvm_incref(vm->lru_kwd_mark);
        tup->items[pos++] = vm->lru_kwd_mark;
        uint32_t n = cvm_dict_nentries(kwargs);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k, v;
            if (!cvm_dict_entry_at_idx(kwargs, i, &k, &v)) continue;
            cvm_incref(k);
            cvm_incref(v);
            tup->items[pos++] = k;
            tup->items[pos++] = v;
        }
    }
    if (typed) {
        for (uint32_t i = 0; i < argc; i++) {
            CvmType *tp = cvm_val_type(vm, args[i]);
            cvm_incref(cvm_from_obj(tp));
            tup->items[pos++] = cvm_from_obj(tp);
        }
        if (has_kw) {
            uint32_t n = cvm_dict_nentries(kwargs);
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k, v;
                if (!cvm_dict_entry_at_idx(kwargs, i, &k, &v)) continue;
                CvmType *tp = cvm_val_type(vm, v);
                cvm_incref(cvm_from_obj(tp));
                tup->items[pos++] = cvm_from_obj(tp);
            }
        }
    }

    *key_owned = true;
    return cvm_from_obj(tup);
}

CvmValue cvm_lru_cache_call(CvmVM *vm, CvmLRUCache *c, const CvmValue *args, uint32_t argc,
                            CvmDict *kwargs) {
    /* Mode 1: maxsize == 0 (disabled; statistics only) */
    if (CVM_UNLIKELY(c->maxsize == 0)) {
        c->misses++;
        return cvm_call_value(vm, c->user_func, args, argc, kwargs);
    }

    bool key_owned = false;
    CvmValue key = ft_lru_make_key(vm, args, argc, kwargs, c->typed, &key_owned);
    if (key == CVM_UNBOUND) return CVM_UNBOUND;

    /* Mode 2: maxsize < 0 (unbounded dict cache) */
    if (c->maxsize < 0) {
        CvmValue hit = CVM_UNBOUND;
        if (c->cache != NULL && cvm_dict_get(c->cache, key, &hit)) {
            c->hits++;
            cvm_incref(hit);
            if (key_owned) cvm_decref(vm, key);
            return hit;
        }
        c->misses++;
        CvmValue res = cvm_call_value(vm, c->user_func, args, argc, kwargs);
        if (res == CVM_UNBOUND && vm->exc_pending) {
            if (key_owned) cvm_decref(vm, key);
            return CVM_UNBOUND;
        }
        /* Re-check in case user_func recursively populated or cleared cache. */
        if (c->cache != NULL) {
            cvm_dict_set(vm, c->cache, key, res);
        }
        if (key_owned) cvm_decref(vm, key);
        return res;
    }

    /* Mode 3: maxsize > 0 (bounded doubly-linked LRU ring + intrusive hash table) */
    uint32_t h = cvm_val_hash(key);
    CvmLRUNode *node = lru_table_find(c, key, h);
    if (CVM_LIKELY(node != NULL)) {
        /* Move hit node to MRU position (before root) if not already MRU. */
        if (node->next != &c->root) {
            node->prev->next = node->next;
            node->next->prev = node->prev;
            CvmLRUNode *last = c->root.prev;
            last->next = node;
            node->prev = last;
            node->next = &c->root;
            c->root.prev = node;
        }
        c->hits++;
        CvmValue res = node->result;
        cvm_incref(res);
        if (key_owned) cvm_decref(vm, key);
        return res;
    }

    c->misses++;
    /* Never hold bucket slot or CvmLRUNode* across cvm_call_value (re-entrancy safety). */
    CvmValue res = cvm_call_value(vm, c->user_func, args, argc, kwargs);
    if (res == CVM_UNBOUND && vm->exc_pending) {
        if (key_owned) cvm_decref(vm, key);
        return CVM_UNBOUND;
    }

    /* Re-probe after user_func returns (handles recursive calls & mid-call cache_clear). */
    if (lru_table_find(c, key, h) != NULL) {
        if (key_owned) cvm_decref(vm, key);
        return res;
    }

    if ((int64_t)c->currsize >= c->maxsize && c->root.next != &c->root) {
        /* Reuse the oldest LRU node in-place (zero malloc on steady-state eviction). */
        CvmLRUNode *evict = c->root.next;
        lru_table_remove(c, evict);
        /* Unlink from oldest position and re-link at MRU tail. */
        evict->prev->next = evict->next;
        evict->next->prev = evict->prev;
        CvmLRUNode *last = c->root.prev;
        last->next = evict;
        evict->prev = last;
        evict->next = &c->root;
        c->root.prev = evict;

        CvmValue old_key = evict->key;
        CvmValue old_res = evict->result;

        if (!key_owned) cvm_incref(key);
        cvm_incref(res);
        evict->key = key;
        evict->result = res;
        evict->hash = h;
        lru_table_insert(c, evict);

        /* Decref evicted key/result only after ring + table are 100% consistent. */
        cvm_decref(vm, old_key);
        cvm_decref(vm, old_res);
    } else {
        CvmLRUNode *nn = (CvmLRUNode *)malloc(sizeof(CvmLRUNode));
        if (!nn) abort();
        if (!key_owned) cvm_incref(key);
        cvm_incref(res);
        nn->key = key;
        nn->result = res;
        nn->hash = h;

        CvmLRUNode *last = c->root.prev;
        last->next = nn;
        nn->prev = last;
        nn->next = &c->root;
        c->root.prev = nn;

        lru_table_insert(c, nn);
        c->currsize++;
    }

    return res;
}

static CvmValue ft_lru_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    /* _lru_cache_wrapper(cls, user_function, maxsize, typed, _CacheInfo) */
    if (argc != 5) {
        char msg[80];
        snprintf(msg, sizeof(msg), "_lru_cache_wrapper expected 4 arguments, got %u",
                 argc > 0 ? argc - 1U : 0U);
        cvm_set_exception(vm, "TypeError", msg);
        return CVM_UNBOUND;
    }
    CvmValue user_func = args[1];
    CvmValue maxsize_v = args[2];
    CvmValue typed_v = args[3];
    CvmValue cache_info_type = args[4];

    if (!ft_is_callable(vm, user_func)) {
        cvm_set_exception(vm, "TypeError", "the first argument must be callable");
        return CVM_UNBOUND;
    }

    int64_t maxsize = -1;
    if (maxsize_v == CVM_NONE) {
        maxsize = -1;
    } else if (cvm_val_as_i64(maxsize_v, &maxsize)) {
        if (maxsize < 0) maxsize = 0;
    } else {
        cvm_set_exception(vm, "TypeError", "maxsize should be integer or None");
        return CVM_UNBOUND;
    }

    bool typed = cvm_val_truthy(typed_v);

    CvmLRUCache *c = (CvmLRUCache *)ft_gc_new(vm, sizeof(CvmLRUCache), CVM_OBJ_LRU_CACHE);
    cvm_incref(user_func);
    c->user_func = user_func;
    cvm_incref(cache_info_type);
    c->cache_info_type = cache_info_type;
    c->cache = (maxsize < 0) ? cvm_dict_new(vm, 8) : NULL;
    c->attrs = NULL;
    c->root.prev = &c->root;
    c->root.next = &c->root;
    c->root.key = CVM_UNBOUND;
    c->root.result = CVM_UNBOUND;
    c->buckets = NULL;
    c->bucket_cap = 0;
    c->currsize = 0;
    c->maxsize = maxsize;
    c->hits = 0;
    c->misses = 0;
    c->typed = typed;
    return cvm_from_obj(c);
}

static CvmValue ft_lru_m_call(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_LRU_CACHE) {
        cvm_set_exception(vm, "TypeError", "_lru_cache_wrapper.__call__ expected wrapper");
        return CVM_UNBOUND;
    }
    return cvm_lru_cache_call(vm, (CvmLRUCache *)cvm_as_obj(args[0]), args + 1, argc - 1U, kw);
}

static CvmValue ft_lru_m_cache_info(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_LRU_CACHE) {
        cvm_set_exception(vm, "TypeError", "cache_info() takes no arguments");
        return CVM_UNBOUND;
    }
    CvmLRUCache *c = (CvmLRUCache *)cvm_as_obj(args[0]);
    uint64_t curr = (c->maxsize < 0 && c->cache != NULL) ? (uint64_t)c->cache->count
                                                         : (uint64_t)c->currsize;
    CvmValue ci_args[4] = {
        cvm_from_smi((int64_t)c->hits),
        cvm_from_smi((int64_t)c->misses),
        (c->maxsize < 0) ? CVM_NONE : cvm_from_smi(c->maxsize),
        cvm_from_smi((int64_t)curr),
    };
    return cvm_call_value(vm, c->cache_info_type, ci_args, 4, NULL);
}

static CvmValue ft_lru_m_cache_clear(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_LRU_CACHE) {
        cvm_set_exception(vm, "TypeError", "cache_clear() takes no arguments");
        return CVM_UNBOUND;
    }
    CvmLRUCache *c = (CvmLRUCache *)cvm_as_obj(args[0]);
    cvm_lru_cache_detach_and_clear(vm, c);
    c->hits = 0;
    c->misses = 0;
    return CVM_NONE;
}

static CvmValue ft_lru_m_cache_parameters(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_LRU_CACHE) {
        cvm_set_exception(vm, "TypeError", "cache_parameters() takes no arguments");
        return CVM_UNBOUND;
    }
    CvmLRUCache *c = (CvmLRUCache *)cvm_as_obj(args[0]);
    CvmDict *d = cvm_dict_new(vm, 4);
    ft_dict_set_cstr(vm, d, "maxsize", (c->maxsize < 0) ? CVM_NONE : cvm_from_smi(c->maxsize));
    ft_dict_set_cstr(vm, d, "typed", cvm_from_bool(c->typed));
    return cvm_from_obj(d);
}

static CvmValue ft_lru_m_get(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || argc > 3) {
        cvm_set_exception(vm, "TypeError", "__get__ expected 2 or 3 arguments");
        return CVM_UNBOUND;
    }
    if (args[1] == CVM_NONE) {
        cvm_incref(args[0]);
        return args[0];
    }
    return cvm_from_obj(cvm_bound_method_new(vm, args[0], args[1]));
}

/* ---------------- type initialization & module constructor ---------------- */

static void ft_ensure_types(CvmVM *vm) {
    if (vm->type_placeholder == NULL) {
        CvmType *pt = ft_make_type(vm, "_PlaceholderType", "functools", 0);
        ft_type_add_static(vm, pt, "__new__", ft_placeholder_new);
        ft_type_add_method(vm, pt, "__repr__", ft_placeholder_repr);
        ft_type_add_method(vm, pt, "__reduce__", ft_placeholder_reduce);
        cvm_type_modified(vm, pt);
        vm->type_placeholder = pt;
    }
    if (vm->placeholder_singleton == CVM_UNBOUND || vm->placeholder_singleton == 0) {
        vm->placeholder_singleton = cvm_from_obj(cvm_instance_new(vm, vm->type_placeholder));
    }
    if (vm->lru_kwd_mark == CVM_UNBOUND || vm->lru_kwd_mark == 0) {
        vm->lru_kwd_mark = cvm_from_obj(cvm_instance_new(vm, vm->type_object));
    }
    if (vm->type_partial == NULL) {
        CvmType *t = ft_make_type(vm, "partial", "functools", CVM_TPFLAG_BASETYPE);
        ft_type_add_static(vm, t, "__new__", ft_partial_new);
        ft_type_add_method(vm, t, "__call__", ft_partial_m_call);
        ft_type_add_method(vm, t, "__repr__", ft_partial_m_repr);
        ft_type_add_method(vm, t, "__reduce__", ft_partial_m_reduce);
        ft_type_add_method(vm, t, "__setstate__", ft_partial_m_setstate);
        ft_type_add_method(vm, t, "__get__", ft_partial_m_get);
        cvm_type_modified(vm, t);
        vm->type_partial = t;
    }
    if (vm->type_lru_cache == NULL) {
        CvmType *t = ft_make_type(vm, "_lru_cache_wrapper", "functools", 0);
        ft_type_add_static(vm, t, "__new__", ft_lru_new);
        ft_type_add_method(vm, t, "__call__", ft_lru_m_call);
        ft_type_add_method(vm, t, "cache_info", ft_lru_m_cache_info);
        ft_type_add_method(vm, t, "cache_clear", ft_lru_m_cache_clear);
        ft_type_add_method(vm, t, "cache_parameters", ft_lru_m_cache_parameters);
        ft_type_add_method(vm, t, "__get__", ft_lru_m_get);
        cvm_type_modified(vm, t);
        vm->type_lru_cache = t;
    }
}

CvmValue cvm_functools_module_new(CvmVM *vm) {
    ft_ensure_types(vm);

    CvmValue mod_name = cvm_string_new_ascii(vm, "_functools", 10);
    CvmModule *mod = cvm_module_new(vm, mod_name);
    cvm_decref(vm, mod_name);
    CvmDict *d = mod->dict;

    ft_dict_set_cstr(vm, d, "partial", cvm_from_obj(vm->type_partial));
    ft_dict_set_cstr(vm, d, "_PlaceholderType", cvm_from_obj(vm->type_placeholder));
    ft_dict_set_cstr(vm, d, "Placeholder", vm->placeholder_singleton);
    ft_dict_set_cstr(vm, d, "_lru_cache_wrapper", cvm_from_obj(vm->type_lru_cache));

    CvmValue rname = cvm_string_new_ascii(vm, "reduce", 6);
    CvmBuiltinFn *rbf = cvm_builtin_fn_new(vm, ft_reduce, rname);
    cvm_dict_set(vm, d, rname, cvm_from_obj(rbf));
    cvm_decref(vm, cvm_from_obj(rbf));
    cvm_decref(vm, rname);

    return cvm_from_obj(mod);
}
