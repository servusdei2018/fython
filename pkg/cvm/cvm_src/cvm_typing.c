/*
 * CVM-native _typing core module (CPython 3.15 semantics).
 * All functions are marked __attribute__((noinline, cold)) so hot dispatch
 * and attribute-lookup register allocation remain unaffected.
 */

__attribute__((noinline, cold))
static CvmValue typing_get_attr_cstr(CvmVM *vm, CvmValue obj, const char *name) {
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmValue v = cvm_getattr(vm, obj, k);
    cvm_decref(vm, k);
    return v;
}

__attribute__((noinline, cold))
static void typing_set_attr_cstr(CvmVM *vm, CvmValue obj, const char *name, CvmValue val) {
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    cvm_setattr(vm, obj, k, val);
    cvm_decref(vm, k);
}

__attribute__((noinline, cold))
static void typing_reg_method(CvmVM *vm, CvmType *tp, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, nv, tp);
    cvm_dict_set(vm, tp->dict, nv, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, nv);
}

__attribute__((noinline, cold))
static void typing_reg_classmethod(CvmVM *vm, CvmType *tp, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, fn, nv);
    CvmClassMethod *cm = cvm_classmethod_new(vm, cvm_from_obj(bf));
    cvm_dict_set(vm, tp->dict, nv, cvm_from_obj(cm));
    cvm_decref(vm, cvm_from_obj(cm));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, nv);
}

__attribute__((noinline, cold))
static void typing_reg_property(CvmVM *vm, CvmType *tp, const char *name, CvmNativeFn getter) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, getter, nv);
    CvmProperty *pr = cvm_property_new(vm, cvm_from_obj(bf), CVM_NONE, CVM_NONE, CVM_NONE);
    cvm_dict_set(vm, tp->dict, nv, cvm_from_obj(pr));
    cvm_decref(vm, cvm_from_obj(pr));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, nv);
}

__attribute__((noinline, cold))
static CvmValue typing_caller_module(CvmVM *vm) {
    CvmDict *g = (vm->fp > 0 && vm->frames[vm->fp - 1].globals != NULL)
                     ? vm->frames[vm->fp - 1].globals
                     : vm->globals;
    if (g != NULL) {
        CvmValue k = cvm_string_new(vm, "__name__", 8);
        CvmValue mv = CVM_UNBOUND;
        bool ok = cvm_dict_get(g, k, &mv);
        cvm_decref(vm, k);
        if (ok && mv != CVM_UNBOUND) {
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(mv, tmp, &p, &l) && l > 0) {
                cvm_incref(mv);
                return mv;
            }
        }
    }
    return cvm_string_new(vm, "typing", 6);
}

__attribute__((noinline, cold))
static CvmValue typing_call_mod_fn(CvmVM *vm, const char *fn_name,
                                   const CvmValue *args, uint32_t argc, CvmDict *kw,
                                   bool *found_out) {
    *found_out = false;
    if (vm->modules == NULL) return CVM_UNBOUND;
    CvmValue km = cvm_string_new(vm, "typing", 6);
    CvmValue tymod = CVM_UNBOUND;
    bool ok = cvm_dict_get(vm->modules, km, &tymod);
    cvm_decref(vm, km);
    if (!ok || !cvm_is_obj(tymod) || cvm_as_obj(tymod)->kind != CVM_OBJ_MODULE) return CVM_UNBOUND;
    CvmValue kf = cvm_string_new(vm, fn_name, (uint32_t)strlen(fn_name));
    CvmValue fn = CVM_UNBOUND;
    bool got = cvm_dict_get(((CvmModule *)cvm_as_obj(tymod))->dict, kf, &fn);
    cvm_decref(vm, kf);
    if (!got || fn == CVM_UNBOUND) return CVM_UNBOUND;
    *found_out = true;
    return cvm_call_value(vm, fn, args, argc, kw);
}

__attribute__((noinline, cold))
static bool typing_is_type_param(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v) || cvm_as_obj(v)->kind != CVM_OBJ_INSTANCE) return false;
    CvmType *t = ((const CvmInstance *)cvm_as_obj(v))->type;
    return t == vm->type_typing_typevar ||
           t == vm->type_typing_paramspec ||
           t == vm->type_typing_typevartuple;
}

/* --- _idfunc --- */

__attribute__((noinline, cold))
static CvmValue typing_idfunc(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "_idfunc() missing 1 required positional argument");
        return CVM_UNBOUND;
    }
    cvm_incref(args[0]);
    return args[0];
}

/* --- NoDefault --- */

__attribute__((noinline, cold))
static CvmValue nodefault_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    return cvm_string_new(vm, "typing.NoDefault", 16);
}

__attribute__((noinline, cold))
static CvmValue nodefault_m_reduce(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    return cvm_string_new(vm, "NoDefault", 9);
}

/* --- Union extensions on vm->type_union --- */

__attribute__((noinline, cold))
static void typing_union_collect_one(CvmVM *vm, CvmValue v, CvmValue k_args,
                                     CvmValue **items_io, uint32_t *n_io, uint32_t *cap_io) {
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE &&
        ((CvmInstance *)cvm_as_obj(v))->type == vm->type_union) {
        CvmValue av = CVM_UNBOUND;
        if (cvm_instance_get_slot((CvmInstance *)cvm_as_obj(v), k_args, &av, NULL) &&
            cvm_is_obj(av) && cvm_as_obj(av)->kind == CVM_OBJ_TUPLE) {
            CvmTuple *t = (CvmTuple *)cvm_as_obj(av);
            for (uint32_t i = 0; i < t->len; i++) {
                typing_union_collect_one(vm, t->items[i], k_args, items_io, n_io, cap_io);
            }
            return;
        }
    }
    CvmValue item = (v == CVM_NONE) ? cvm_from_obj(vm->type_none) : v;
    for (uint32_t i = 0; i < *n_io; i++) {
        if ((*items_io)[i] == item) return;
        if (cvm_val_equal_vm(vm, (*items_io)[i], item)) {
            if (vm->exc_pending) cvm_clear_exception(vm);
            return;
        }
        if (vm->exc_pending) cvm_clear_exception(vm);
    }
    if (*n_io == *cap_io) {
        uint32_t ncap = *cap_io ? *cap_io * 2U : 8U;
        CvmValue *nb = (CvmValue *)realloc(*items_io, (size_t)ncap * sizeof(CvmValue));
        if (!nb) abort();
        *items_io = nb;
        *cap_io = ncap;
    }
    (*items_io)[(*n_io)++] = item;
}

__attribute__((noinline, cold))
static CvmValue typing_union_from_items(CvmVM *vm, const CvmValue *raw, uint32_t raw_n) {
    if (raw_n == 0) {
        cvm_set_exception(vm, "TypeError", "Cannot take a Union of no types.");
        return CVM_UNBOUND;
    }
    CvmValue k_args = cvm_string_new(vm, "__args__", 8);
    CvmValue *items = NULL;
    uint32_t n = 0, cap = 0;
    for (uint32_t i = 0; i < raw_n; i++) {
        typing_union_collect_one(vm, raw[i], k_args, &items, &n, &cap);
    }
    cvm_decref(vm, k_args);
    if (n == 0) {
        free(items);
        cvm_set_exception(vm, "TypeError", "Cannot take a Union of no types.");
        return CVM_UNBOUND;
    }
    if (n == 1) {
        CvmValue r = items[0];
        cvm_incref(r);
        free(items);
        return r;
    }
    CvmInstance *u = cvm_instance_new(vm, vm->type_union);
    CvmTuple *args_t = cvm_tuple_new(vm, n);
    for (uint32_t i = 0; i < n; i++) {
        cvm_incref(items[i]);
        args_t->items[i] = items[i];
    }
    cvm_tuple_finalize_gc(vm, args_t);
    free(items);
    typing_set_attr_cstr(vm, cvm_from_obj(u), "__args__", cvm_from_obj(args_t));
    cvm_decref(vm, cvm_from_obj(args_t));
    typing_set_attr_cstr(vm, cvm_from_obj(u), "__origin__", cvm_from_obj(vm->type_union));
    return cvm_from_obj(u);
}

__attribute__((noinline, cold))
static CvmValue typing_union_class_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__class_getitem__() takes exactly 1 argument");
        return CVM_UNBOUND;
    }
    CvmValue key = args[1];
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(key);
        return typing_union_from_items(vm, t->items, t->len);
    }
    return typing_union_from_items(vm, &key, 1);
}

__attribute__((noinline, cold))
static CvmValue typing_union_parameters(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return cvm_from_obj(cvm_tuple_new(vm, 0));
    CvmValue av = typing_get_attr_cstr(vm, args[0], "__args__");
    if (av == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return cvm_from_obj(cvm_tuple_new(vm, 0));
    }
    if (!cvm_is_obj(av) || cvm_as_obj(av)->kind != CVM_OBJ_TUPLE) {
        cvm_decref(vm, av);
        return cvm_from_obj(cvm_tuple_new(vm, 0));
    }
    CvmTuple *at = (CvmTuple *)cvm_as_obj(av);
    CvmList *params = cvm_list_new(vm, 4);
    for (uint32_t i = 0; i < at->len; i++) {
        CvmValue item = at->items[i];
        if (typing_is_type_param(vm, item)) {
            bool seen = false;
            for (uint32_t j = 0; j < params->len; j++) {
                if (params->items[j] == item) { seen = true; break; }
            }
            if (!seen) cvm_list_append(vm, params, item);
        } else {
            CvmValue subp = typing_get_attr_cstr(vm, item, "__parameters__");
            if (subp == CVM_UNBOUND) {
                if (vm->exc_pending) cvm_clear_exception(vm);
                continue;
            }
            if (cvm_is_obj(subp) && cvm_as_obj(subp)->kind == CVM_OBJ_TUPLE) {
                CvmTuple *st = (CvmTuple *)cvm_as_obj(subp);
                for (uint32_t k = 0; k < st->len; k++) {
                    bool seen = false;
                    for (uint32_t j = 0; j < params->len; j++) {
                        if (params->items[j] == st->items[k]) { seen = true; break; }
                    }
                    if (!seen) cvm_list_append(vm, params, st->items[k]);
                }
            }
            cvm_decref(vm, subp);
        }
    }
    cvm_decref(vm, av);
    CvmTuple *out = cvm_tuple_new(vm, params->len);
    for (uint32_t i = 0; i < params->len; i++) {
        cvm_incref(params->items[i]);
        out->items[i] = params->items[i];
    }
    cvm_tuple_finalize_gc(vm, out);
    cvm_decref(vm, cvm_from_obj(params));
    return cvm_from_obj(out);
}

__attribute__((noinline, cold))
static CvmValue typing_union_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__getitem__() takes 1 argument");
        return CVM_UNBOUND;
    }
    CvmValue params_v = typing_union_parameters(vm, args, 1, NULL);
    if (params_v == CVM_UNBOUND) return CVM_UNBOUND;
    CvmTuple *pt = (CvmTuple *)cvm_as_obj(params_v);
    if (pt->len == 0) {
        cvm_decref(vm, params_v);
        cvm_set_exception(vm, "TypeError", "There are no type variables left in Union");
        return CVM_UNBOUND;
    }
    CvmValue key = args[1];
    const CvmValue *sub_vals = &key;
    uint32_t sub_n = 1;
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *kt = (const CvmTuple *)cvm_as_obj(key);
        sub_vals = kt->items;
        sub_n = kt->len;
    }
    if (sub_n != pt->len) {
        cvm_decref(vm, params_v);
        cvm_set_exception(vm, "TypeError", "Too many or too few arguments for Union");
        return CVM_UNBOUND;
    }
    CvmValue av = typing_get_attr_cstr(vm, args[0], "__args__");
    if (av == CVM_UNBOUND) {
        cvm_decref(vm, params_v);
        return CVM_UNBOUND;
    }
    CvmTuple *at = (CvmTuple *)cvm_as_obj(av);
    CvmValue *new_args = (CvmValue *)malloc((size_t)at->len * sizeof(CvmValue));
    if (!new_args) abort();
    for (uint32_t i = 0; i < at->len; i++) {
        CvmValue item = at->items[i];
        CvmValue repl = CVM_UNBOUND;
        for (uint32_t j = 0; j < pt->len; j++) {
            if (item == pt->items[j]) {
                repl = sub_vals[j];
                cvm_incref(repl);
                break;
            }
        }
        if (repl == CVM_UNBOUND) {
            CvmValue subp = typing_get_attr_cstr(vm, item, "__parameters__");
            if (subp == CVM_UNBOUND) {
                if (vm->exc_pending) cvm_clear_exception(vm);
            } else {
                if (cvm_is_obj(subp) && cvm_as_obj(subp)->kind == CVM_OBJ_TUPLE &&
                    ((CvmTuple *)cvm_as_obj(subp))->len > 0) {
                    CvmTuple *st = (CvmTuple *)cvm_as_obj(subp);
                    CvmTuple *sub_arg = cvm_tuple_new(vm, st->len);
                    for (uint32_t k = 0; k < st->len; k++) {
                        CvmValue sv = st->items[k];
                        for (uint32_t j = 0; j < pt->len; j++) {
                            if (st->items[k] == pt->items[j]) {
                                sv = sub_vals[j];
                                break;
                            }
                        }
                        cvm_incref(sv);
                        sub_arg->items[k] = sv;
                    }
                    cvm_tuple_finalize_gc(vm, sub_arg);
                    CvmValue key_arg = (st->len == 1) ? sub_arg->items[0] : cvm_from_obj(sub_arg);
                    CvmValue gi = typing_get_attr_cstr(vm, item, "__getitem__");
                    if (gi != CVM_UNBOUND) {
                        repl = cvm_call_value(vm, gi, &key_arg, 1, NULL);
                        cvm_decref(vm, gi);
                        if (repl == CVM_UNBOUND && vm->exc_pending) cvm_clear_exception(vm);
                    } else if (vm->exc_pending) {
                        cvm_clear_exception(vm);
                    }
                    cvm_decref(vm, cvm_from_obj(sub_arg));
                }
                cvm_decref(vm, subp);
            }
        }
        if (repl == CVM_UNBOUND) {
            cvm_incref(item);
            repl = item;
        }
        new_args[i] = repl;
    }
    CvmValue res = typing_union_from_items(vm, new_args, at->len);
    for (uint32_t i = 0; i < at->len; i++) cvm_decref(vm, new_args[i]);
    free(new_args);
    cvm_decref(vm, av);
    cvm_decref(vm, params_v);
    return res;
}

/* --- Shared helpers for TypeVar / ParamSpec / TypeVarTuple / TypeAliasType --- */

__attribute__((noinline, cold))
static CvmValue typing_m_or(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) return CVM_NOT_IMPL;
    return cvm_make_union2(vm, args[0], args[1]);
}

__attribute__((noinline, cold))
static CvmValue typing_m_ror(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) return CVM_NOT_IMPL;
    return cvm_make_union2(vm, args[1], args[0]);
}

__attribute__((noinline, cold))
static CvmValue typing_m_has_default(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_FALSE;
    CvmValue dv = typing_get_attr_cstr(vm, args[0], "__default__");
    if (dv == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return CVM_FALSE;
    }
    bool has = (dv != vm->typing_nodefault);
    cvm_decref(vm, dv);
    return cvm_from_bool(has);
}

__attribute__((noinline, cold))
static CvmValue typing_m_eval_default(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    CvmValue dv = typing_get_attr_cstr(vm, args[0], "__default__");
    if (dv == CVM_UNBOUND) return CVM_UNBOUND;
    return dv;
}

__attribute__((noinline, cold))
static CvmValue typing_m_reduce_name(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    return typing_get_attr_cstr(vm, args[0], "__name__");
}

__attribute__((noinline, cold))
static CvmValue typing_m_repr_var(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return cvm_string_new(vm, "~?", 2);
    CvmValue nv = typing_get_attr_cstr(vm, args[0], "__name__");
    if (nv == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue cov = typing_get_attr_cstr(vm, args[0], "__covariant__");
    CvmValue contra = typing_get_attr_cstr(vm, args[0], "__contravariant__");
    if (vm->exc_pending) cvm_clear_exception(vm);
    char prefix = '~';
    if (cov == CVM_TRUE) prefix = '+';
    else if (contra == CVM_TRUE) prefix = '-';
    if (cov != CVM_UNBOUND) cvm_decref(vm, cov);
    if (contra != CVM_UNBOUND) cvm_decref(vm, contra);
    char tmp[8]; const char *np = NULL; uint32_t nl = 0;
    if (!cvm_str_view(nv, tmp, &np, &nl)) {
        cvm_decref(vm, nv);
        return cvm_string_new(vm, "~", 1);
    }
    char *buf = (char *)malloc((size_t)nl + 2);
    if (!buf) abort();
    buf[0] = prefix;
    memcpy(buf + 1, np, nl);
    CvmValue out = cvm_string_new(vm, buf, nl + 1);
    free(buf);
    cvm_decref(vm, nv);
    return out;
}

/* --- TypeVar --- */

__attribute__((noinline, cold))
static CvmValue typevar_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "TypeVar() missing required argument 'name'");
        return CVM_UNBOUND;
    }
    char tmp[8]; const char *np = NULL; uint32_t nl = 0;
    if (!cvm_str_view(args[0], tmp, &np, &nl)) {
        cvm_set_exception(vm, "TypeError", "TypeVar() name must be a str");
        return CVM_UNBOUND;
    }
    CvmValue bound = CVM_NONE;
    bool covariant = false;
    bool contravariant = false;
    bool infer_variance = false;
    CvmValue defval = vm->typing_nodefault;
    if (kw != NULL && kw->count > 0) {
        uint32_t nk = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < nk; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kw, i, &k, &v)) continue;
            char kt[8]; const char *kp = NULL; uint32_t kl = 0;
            if (!cvm_str_view(k, kt, &kp, &kl)) continue;
            if (kl == 5 && memcmp(kp, "bound", 5) == 0) {
                bound = v;
            } else if (kl == 9 && memcmp(kp, "covariant", 9) == 0) {
                covariant = cvm_val_truthy_full(vm, v);
                if (vm->exc_pending) return CVM_UNBOUND;
            } else if (kl == 13 && memcmp(kp, "contravariant", 13) == 0) {
                contravariant = cvm_val_truthy_full(vm, v);
                if (vm->exc_pending) return CVM_UNBOUND;
            } else if (kl == 14 && memcmp(kp, "infer_variance", 14) == 0) {
                infer_variance = cvm_val_truthy_full(vm, v);
                if (vm->exc_pending) return CVM_UNBOUND;
            } else if (kl == 7 && memcmp(kp, "default", 7) == 0) {
                defval = v;
            } else {
                cvm_set_exception(vm, "TypeError", "TypeVar() got an unexpected keyword argument");
                return CVM_UNBOUND;
            }
        }
    }
    if (covariant && contravariant) {
        cvm_set_exception(vm, "ValueError", "Bivariant types are not supported.");
        return CVM_UNBOUND;
    }
    if (infer_variance && (covariant || contravariant)) {
        cvm_set_exception(vm, "ValueError", "Variance cannot be specified with infer_variance.");
        return CVM_UNBOUND;
    }
    uint32_t ncons = argc - 1;
    if (ncons == 1) {
        cvm_set_exception(vm, "TypeError", "A single constraint is not allowed");
        return CVM_UNBOUND;
    }
    if (ncons > 0 && bound != CVM_NONE) {
        cvm_set_exception(vm, "TypeError", "Constraints cannot be combined with bound=...");
        return CVM_UNBOUND;
    }

    CvmTuple *cons = cvm_tuple_new(vm, ncons);
    for (uint32_t i = 0; i < ncons; i++) {
        CvmValue c = (args[i + 1] == CVM_NONE) ? cvm_from_obj(vm->type_none) : args[i + 1];
        cvm_incref(c);
        cons->items[i] = c;
    }
    cvm_tuple_finalize_gc(vm, cons);

    CvmType *t = (CvmType *)cvm_as_obj(cls);
    CvmInstance *inst = cvm_instance_new(vm, t);
    CvmValue self = cvm_from_obj(inst);
    CvmValue mod = typing_caller_module(vm);
    typing_set_attr_cstr(vm, self, "__name__", args[0]);
    typing_set_attr_cstr(vm, self, "__bound__", bound);
    typing_set_attr_cstr(vm, self, "__constraints__", cvm_from_obj(cons));
    typing_set_attr_cstr(vm, self, "__covariant__", cvm_from_bool(covariant));
    typing_set_attr_cstr(vm, self, "__contravariant__", cvm_from_bool(contravariant));
    typing_set_attr_cstr(vm, self, "__infer_variance__", cvm_from_bool(infer_variance));
    typing_set_attr_cstr(vm, self, "__default__", defval);
    typing_set_attr_cstr(vm, self, "__module__", mod);
    cvm_decref(vm, mod);
    cvm_decref(vm, cvm_from_obj(cons));
    return self;
}

__attribute__((noinline, cold))
static CvmValue typevar_m_eval_bound(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    return typing_get_attr_cstr(vm, args[0], "__bound__");
}

__attribute__((noinline, cold))
static CvmValue typevar_m_eval_cons(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return cvm_from_obj(cvm_tuple_new(vm, 0));
    return typing_get_attr_cstr(vm, args[0], "__constraints__");
}

__attribute__((noinline, cold))
static CvmValue typevar_m_subst(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__typing_subst__() takes 1 argument");
        return CVM_UNBOUND;
    }
    bool found = false;
    CvmValue res = typing_call_mod_fn(vm, "_typevar_subst", args, argc, NULL, &found);
    if (found) return res;
    cvm_incref(args[1]);
    return args[1];
}

__attribute__((noinline, cold))
static CvmValue typevar_m_prepare_subst(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 3) {
        cvm_set_exception(vm, "TypeError", "__typing_prepare_subst__() takes 2 arguments");
        return CVM_UNBOUND;
    }
    cvm_incref(args[2]);
    return args[2];
}

/* --- ParamSpecArgs / ParamSpecKwargs --- */

__attribute__((noinline, cold))
static CvmValue ps_part_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "ParamSpecArgs/ParamSpecKwargs takes 1 argument");
        return CVM_UNBOUND;
    }
    CvmType *t = (CvmType *)cvm_as_obj(cls);
    CvmInstance *inst = cvm_instance_new(vm, t);
    CvmValue self = cvm_from_obj(inst);
    typing_set_attr_cstr(vm, self, "__origin__", args[0]);
    return self;
}

__attribute__((noinline, cold))
static CvmValue ps_part_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) return CVM_NOT_IMPL;
    if (!cvm_is_obj(args[0]) || !cvm_is_obj(args[1]) ||
        cvm_as_obj(args[0])->kind != CVM_OBJ_INSTANCE ||
        cvm_as_obj(args[1])->kind != CVM_OBJ_INSTANCE) {
        return CVM_NOT_IMPL;
    }
    CvmInstance *a = (CvmInstance *)cvm_as_obj(args[0]);
    CvmInstance *b = (CvmInstance *)cvm_as_obj(args[1]);
    if (a->type != b->type) return CVM_NOT_IMPL;
    CvmValue oa = typing_get_attr_cstr(vm, args[0], "__origin__");
    CvmValue ob = typing_get_attr_cstr(vm, args[1], "__origin__");
    if (oa == CVM_UNBOUND || ob == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        if (oa != CVM_UNBOUND) cvm_decref(vm, oa);
        if (ob != CVM_UNBOUND) cvm_decref(vm, ob);
        return CVM_FALSE;
    }
    bool eq = cvm_val_equal_vm(vm, oa, ob);
    cvm_decref(vm, oa);
    cvm_decref(vm, ob);
    return cvm_from_bool(eq);
}

__attribute__((noinline, cold))
static CvmValue ps_part_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return cvm_string_new(vm, "P.args", 6);
    bool is_kw = (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_INSTANCE &&
                  ((const CvmInstance *)cvm_as_obj(args[0]))->type == vm->type_typing_paramspec_kwargs);
    const char *suf = is_kw ? ".kwargs" : ".args";
    size_t sufl = is_kw ? 7 : 5;
    CvmValue orig = typing_get_attr_cstr(vm, args[0], "__origin__");
    if (orig == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue oname = typing_get_attr_cstr(vm, orig, "__name__");
    cvm_decref(vm, orig);
    if (oname == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return cvm_string_new(vm, is_kw ? "?.kwargs" : "?.args", (uint32_t)(1 + sufl));
    }
    char tmp[8]; const char *np = NULL; uint32_t nl = 0;
    if (!cvm_str_view(oname, tmp, &np, &nl)) {
        cvm_decref(vm, oname);
        return cvm_string_new(vm, is_kw ? "?.kwargs" : "?.args", (uint32_t)(1 + sufl));
    }
    char *buf = (char *)malloc((size_t)nl + sufl + 1);
    if (!buf) abort();
    memcpy(buf, np, nl);
    memcpy(buf + nl, suf, sufl);
    CvmValue out = cvm_string_new(vm, buf, (uint32_t)(nl + sufl));
    free(buf);
    cvm_decref(vm, oname);
    return out;
}

/* --- ParamSpec --- */

__attribute__((noinline, cold))
static CvmValue paramspec_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "ParamSpec() takes exactly 1 positional argument");
        return CVM_UNBOUND;
    }
    char tmp[8]; const char *np = NULL; uint32_t nl = 0;
    if (!cvm_str_view(args[0], tmp, &np, &nl)) {
        cvm_set_exception(vm, "TypeError", "ParamSpec() name must be a str");
        return CVM_UNBOUND;
    }
    CvmValue bound = CVM_NONE;
    bool covariant = false;
    bool contravariant = false;
    bool infer_variance = false;
    CvmValue defval = vm->typing_nodefault;
    if (kw != NULL && kw->count > 0) {
        uint32_t nk = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < nk; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kw, i, &k, &v)) continue;
            char kt[8]; const char *kp = NULL; uint32_t kl = 0;
            if (!cvm_str_view(k, kt, &kp, &kl)) continue;
            if (kl == 5 && memcmp(kp, "bound", 5) == 0) bound = v;
            else if (kl == 9 && memcmp(kp, "covariant", 9) == 0) {
                covariant = cvm_val_truthy_full(vm, v);
                if (vm->exc_pending) return CVM_UNBOUND;
            } else if (kl == 13 && memcmp(kp, "contravariant", 13) == 0) {
                contravariant = cvm_val_truthy_full(vm, v);
                if (vm->exc_pending) return CVM_UNBOUND;
            } else if (kl == 14 && memcmp(kp, "infer_variance", 14) == 0) {
                infer_variance = cvm_val_truthy_full(vm, v);
                if (vm->exc_pending) return CVM_UNBOUND;
            } else if (kl == 7 && memcmp(kp, "default", 7) == 0) {
                defval = v;
            } else {
                cvm_set_exception(vm, "TypeError", "ParamSpec() got an unexpected keyword argument");
                return CVM_UNBOUND;
            }
        }
    }
    if (covariant && contravariant) {
        cvm_set_exception(vm, "ValueError", "Bivariant types are not supported.");
        return CVM_UNBOUND;
    }
    CvmType *t = (CvmType *)cvm_as_obj(cls);
    CvmInstance *inst = cvm_instance_new(vm, t);
    CvmValue self = cvm_from_obj(inst);
    CvmValue mod = typing_caller_module(vm);
    typing_set_attr_cstr(vm, self, "__name__", args[0]);
    typing_set_attr_cstr(vm, self, "__bound__", bound);
    typing_set_attr_cstr(vm, self, "__covariant__", cvm_from_bool(covariant));
    typing_set_attr_cstr(vm, self, "__contravariant__", cvm_from_bool(contravariant));
    typing_set_attr_cstr(vm, self, "__infer_variance__", cvm_from_bool(infer_variance));
    typing_set_attr_cstr(vm, self, "__default__", defval);
    typing_set_attr_cstr(vm, self, "__module__", mod);
    cvm_decref(vm, mod);
    return self;
}

__attribute__((noinline, cold))
static CvmValue paramspec_get_args(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    return ps_part_ctor(vm, cvm_from_obj(vm->type_typing_paramspec_args), args, 1, NULL);
}

__attribute__((noinline, cold))
static CvmValue paramspec_get_kwargs(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    return ps_part_ctor(vm, cvm_from_obj(vm->type_typing_paramspec_kwargs), args, 1, NULL);
}

__attribute__((noinline, cold))
static CvmValue paramspec_m_subst(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__typing_subst__() takes 1 argument");
        return CVM_UNBOUND;
    }
    bool found = false;
    CvmValue res = typing_call_mod_fn(vm, "_paramspec_subst", args, argc, NULL, &found);
    if (found) return res;
    cvm_incref(args[1]);
    return args[1];
}

__attribute__((noinline, cold))
static CvmValue paramspec_m_prepare_subst(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    bool found = false;
    CvmValue res = typing_call_mod_fn(vm, "_paramspec_prepare_subst", args, argc, NULL, &found);
    if (found) return res;
    if (argc >= 3) { cvm_incref(args[2]); return args[2]; }
    return CVM_NONE;
}

/* --- TypeVarTuple --- */

__attribute__((noinline, cold))
static CvmValue typevartuple_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "TypeVarTuple() takes exactly 1 positional argument");
        return CVM_UNBOUND;
    }
    char tmp[8]; const char *np = NULL; uint32_t nl = 0;
    if (!cvm_str_view(args[0], tmp, &np, &nl)) {
        cvm_set_exception(vm, "TypeError", "TypeVarTuple() name must be a str");
        return CVM_UNBOUND;
    }
    CvmValue defval = vm->typing_nodefault;
    if (kw != NULL && kw->count > 0) {
        uint32_t nk = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < nk; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kw, i, &k, &v)) continue;
            char kt[8]; const char *kp = NULL; uint32_t kl = 0;
            if (cvm_str_view(k, kt, &kp, &kl) && kl == 7 && memcmp(kp, "default", 7) == 0) {
                defval = v;
            } else {
                cvm_set_exception(vm, "TypeError", "TypeVarTuple() got an unexpected keyword argument");
                return CVM_UNBOUND;
            }
        }
    }
    CvmType *t = (CvmType *)cvm_as_obj(cls);
    CvmInstance *inst = cvm_instance_new(vm, t);
    CvmValue self = cvm_from_obj(inst);
    CvmValue mod = typing_caller_module(vm);
    typing_set_attr_cstr(vm, self, "__name__", args[0]);
    typing_set_attr_cstr(vm, self, "__default__", defval);
    typing_set_attr_cstr(vm, self, "__module__", mod);
    cvm_decref(vm, mod);
    return self;
}

__attribute__((noinline, cold))
static CvmValue typevartuple_m_iter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    CvmValue item = args[0];
    bool owned = false;
    if (vm->modules != NULL) {
        CvmValue km = cvm_string_new(vm, "typing", 6);
        CvmValue tymod = CVM_UNBOUND;
        bool ok = cvm_dict_get(vm->modules, km, &tymod);
        cvm_decref(vm, km);
        if (ok && cvm_is_obj(tymod) && cvm_as_obj(tymod)->kind == CVM_OBJ_MODULE) {
            CvmValue ku = cvm_string_new(vm, "Unpack", 6);
            CvmValue unp = CVM_UNBOUND;
            if (cvm_dict_get(((CvmModule *)cvm_as_obj(tymod))->dict, ku, &unp) && unp != CVM_UNBOUND) {
                CvmValue kg = cvm_string_new(vm, "__getitem__", 11);
                CvmValue gf = cvm_getattr(vm, unp, kg);
                cvm_decref(vm, kg);
                if (gf != CVM_UNBOUND) {
                    CvmValue res = cvm_call_value(vm, gf, &args[0], 1, NULL);
                    cvm_decref(vm, gf);
                    if (res != CVM_UNBOUND) {
                        item = res;
                        owned = true;
                    } else if (vm->exc_pending) {
                        cvm_decref(vm, ku);
                        return CVM_UNBOUND;
                    }
                } else if (vm->exc_pending) {
                    cvm_clear_exception(vm);
                }
            }
            cvm_decref(vm, ku);
        }
    }
    CvmTuple *t = cvm_tuple_new(vm, 1);
    if (!owned) cvm_incref(item);
    t->items[0] = item;
    cvm_tuple_finalize_gc(vm, t);
    CvmValue it = cvm_get_iter(vm, cvm_from_obj(t));
    cvm_decref(vm, cvm_from_obj(t));
    return it;
}

__attribute__((noinline, cold))
static CvmValue typevartuple_m_prepare_subst(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    bool found = false;
    CvmValue res = typing_call_mod_fn(vm, "_typevartuple_prepare_subst", args, argc, NULL, &found);
    if (found) return res;
    if (argc >= 3) { cvm_incref(args[2]); return args[2]; }
    return CVM_NONE;
}

/* --- TypeAliasType --- */

__attribute__((noinline, cold))
static CvmValue typealias_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 2 || argc > 3) {
        cvm_set_exception(vm, "TypeError", "TypeAliasType() takes 2 or 3 positional arguments");
        return CVM_UNBOUND;
    }
    char tmp[8]; const char *np = NULL; uint32_t nl = 0;
    if (!cvm_str_view(args[0], tmp, &np, &nl)) {
        cvm_set_exception(vm, "TypeError", "TypeAliasType() name must be a str");
        return CVM_UNBOUND;
    }
    CvmValue tparams = (argc == 3) ? args[2] : CVM_UNBOUND;
    if (kw != NULL && kw->count > 0) {
        uint32_t nk = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < nk; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kw, i, &k, &v)) continue;
            char kt[8]; const char *kp = NULL; uint32_t kl = 0;
            if (cvm_str_view(k, kt, &kp, &kl) && kl == 11 && memcmp(kp, "type_params", 11) == 0) {
                tparams = v;
            } else {
                cvm_set_exception(vm, "TypeError", "TypeAliasType() got an unexpected keyword argument");
                return CVM_UNBOUND;
            }
        }
    }
    CvmTuple *tp_tup = NULL;
    if (tparams == CVM_UNBOUND) {
        tp_tup = cvm_tuple_new(vm, 0);
    } else if (cvm_is_obj(tparams) && cvm_as_obj(tparams)->kind == CVM_OBJ_TUPLE) {
        cvm_incref(tparams);
        tp_tup = (CvmTuple *)cvm_as_obj(tparams);
    } else {
        cvm_set_exception(vm, "TypeError", "type_params must be a tuple");
        return CVM_UNBOUND;
    }
    CvmType *t = (CvmType *)cvm_as_obj(cls);
    CvmInstance *inst = cvm_instance_new(vm, t);
    CvmValue self = cvm_from_obj(inst);
    CvmValue mod = typing_caller_module(vm);
    typing_set_attr_cstr(vm, self, "__name__", args[0]);
    typing_set_attr_cstr(vm, self, "__value__", args[1]);
    typing_set_attr_cstr(vm, self, "__type_params__", cvm_from_obj(tp_tup));
    typing_set_attr_cstr(vm, self, "__parameters__", cvm_from_obj(tp_tup));
    typing_set_attr_cstr(vm, self, "__module__", mod);
    cvm_decref(vm, mod);
    cvm_decref(vm, cvm_from_obj(tp_tup));
    return self;
}

__attribute__((noinline, cold))
static CvmValue typealias_m_eval_value(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    return typing_get_attr_cstr(vm, args[0], "__value__");
}

__attribute__((noinline, cold))
static CvmValue typealias_m_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__getitem__() takes 1 argument");
        return CVM_UNBOUND;
    }
    CvmValue tparams = typing_get_attr_cstr(vm, args[0], "__type_params__");
    if (tparams == CVM_UNBOUND) return CVM_UNBOUND;
    bool empty = (!cvm_is_obj(tparams) || cvm_as_obj(tparams)->kind != CVM_OBJ_TUPLE ||
                  ((const CvmTuple *)cvm_as_obj(tparams))->len == 0);
    cvm_decref(vm, tparams);
    if (empty) {
        cvm_set_exception(vm, "TypeError", "Only generic type aliases are subscriptable");
        return CVM_UNBOUND;
    }
    if (vm->type_generic_alias != NULL && vm->type_generic_alias->tp_call != NULL) {
        return vm->type_generic_alias->tp_call(vm, cvm_from_obj(vm->type_generic_alias), args, 2, NULL);
    }
    return cvm_typing_generic_getitem(vm, args[0], args[1]);
}

/* --- Generic --- */

__attribute__((noinline, cold))
static CvmValue generic_m_class_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__class_getitem__() takes 1 argument");
        return CVM_UNBOUND;
    }
    return cvm_typing_generic_getitem(vm, args[0], args[1]);
}

__attribute__((noinline, cold))
static CvmValue generic_m_init_subclass(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) return CVM_NONE;
    bool found = false;
    CvmValue res = typing_call_mod_fn(vm, "_generic_init_subclass", args, argc, kw, &found);
    if (found) return res;
    return CVM_NONE;
}

/* --- Module initialization & teardown --- */

__attribute__((noinline, cold))
static CvmType *typing_make_type(CvmVM *vm, const char *name, const char *mod, uint32_t flags) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmTuple *bases = cvm_tuple_new(vm, 1);
    cvm_incref(cvm_from_obj(vm->type_object));
    bases->items[0] = cvm_from_obj(vm->type_object);
    CvmType *t = cvm_type_new(vm, nv, bases, NULL, vm->type_type, flags);
    cvm_decref(vm, nv);
    cvm_decref(vm, cvm_from_obj(bases));
    if (t == NULL) return NULL;
    CvmValue km = cvm_string_new(vm, "__module__", 10);
    CvmValue vm_s = cvm_string_new(vm, mod, (uint32_t)strlen(mod));
    cvm_dict_set(vm, t->dict, km, vm_s);
    cvm_decref(vm, vm_s);
    cvm_decref(vm, km);
    return t;
}

__attribute__((noinline, cold))
static void cvm_typing_patch_generic_alias(CvmVM *vm);

__attribute__((noinline, cold))
static void cvm_typing_init_types(CvmVM *vm) {
    if (vm->type_typing_typevar != NULL) return;

    /* Patch vm->type_union with Union[...] support, __parameters__, and __getitem__. */
    if (vm->type_union != NULL) {
        typing_reg_classmethod(vm, vm->type_union, "__class_getitem__", typing_union_class_getitem);
        typing_reg_property(vm, vm->type_union, "__parameters__", typing_union_parameters);
        typing_reg_method(vm, vm->type_union, "__getitem__", typing_union_getitem);
        cvm_type_modified(vm, vm->type_union);
    }
    cvm_typing_patch_generic_alias(vm);

    /* NoDefaultType + NoDefault singleton */
    vm->type_typing_nodefault = typing_make_type(vm, "NoDefaultType", "typing", 0);
    if (vm->type_typing_nodefault != NULL) {
        typing_reg_method(vm, vm->type_typing_nodefault, "__repr__", nodefault_m_repr);
        typing_reg_method(vm, vm->type_typing_nodefault, "__reduce__", nodefault_m_reduce);
        cvm_type_modified(vm, vm->type_typing_nodefault);
        CvmInstance *nd = cvm_instance_new(vm, vm->type_typing_nodefault);
        vm->typing_nodefault = cvm_from_obj(nd);
    }

    /* TypeVar */
    vm->type_typing_typevar = typing_make_type(vm, "TypeVar", "typing", 0);
    if (vm->type_typing_typevar != NULL) {
        vm->type_typing_typevar->tp_call = typevar_ctor;
        typing_reg_method(vm, vm->type_typing_typevar, "has_default", typing_m_has_default);
        typing_reg_method(vm, vm->type_typing_typevar, "evaluate_bound", typevar_m_eval_bound);
        typing_reg_method(vm, vm->type_typing_typevar, "evaluate_constraints", typevar_m_eval_cons);
        typing_reg_method(vm, vm->type_typing_typevar, "evaluate_default", typing_m_eval_default);
        typing_reg_method(vm, vm->type_typing_typevar, "__or__", typing_m_or);
        typing_reg_method(vm, vm->type_typing_typevar, "__ror__", typing_m_ror);
        typing_reg_method(vm, vm->type_typing_typevar, "__repr__", typing_m_repr_var);
        typing_reg_method(vm, vm->type_typing_typevar, "__reduce__", typing_m_reduce_name);
        typing_reg_method(vm, vm->type_typing_typevar, "__typing_subst__", typevar_m_subst);
        typing_reg_method(vm, vm->type_typing_typevar, "__typing_prepare_subst__", typevar_m_prepare_subst);
        cvm_type_modified(vm, vm->type_typing_typevar);
    }

    /* ParamSpecArgs & ParamSpecKwargs */
    vm->type_typing_paramspec_args = typing_make_type(vm, "ParamSpecArgs", "typing", 0);
    if (vm->type_typing_paramspec_args != NULL) {
        vm->type_typing_paramspec_args->tp_call = ps_part_ctor;
        typing_reg_method(vm, vm->type_typing_paramspec_args, "__eq__", ps_part_eq);
        CvmValue kh = cvm_string_new(vm, "__hash__", 8);
        cvm_dict_set(vm, vm->type_typing_paramspec_args->dict, kh, CVM_NONE);
        cvm_decref(vm, kh);
        typing_reg_method(vm, vm->type_typing_paramspec_args, "__repr__", ps_part_repr);
        cvm_type_modified(vm, vm->type_typing_paramspec_args);
    }
    vm->type_typing_paramspec_kwargs = typing_make_type(vm, "ParamSpecKwargs", "typing", 0);
    if (vm->type_typing_paramspec_kwargs != NULL) {
        vm->type_typing_paramspec_kwargs->tp_call = ps_part_ctor;
        typing_reg_method(vm, vm->type_typing_paramspec_kwargs, "__eq__", ps_part_eq);
        CvmValue kh = cvm_string_new(vm, "__hash__", 8);
        cvm_dict_set(vm, vm->type_typing_paramspec_kwargs->dict, kh, CVM_NONE);
        cvm_decref(vm, kh);
        typing_reg_method(vm, vm->type_typing_paramspec_kwargs, "__repr__", ps_part_repr);
        cvm_type_modified(vm, vm->type_typing_paramspec_kwargs);
    }

    /* ParamSpec */
    vm->type_typing_paramspec = typing_make_type(vm, "ParamSpec", "typing", 0);
    if (vm->type_typing_paramspec != NULL) {
        vm->type_typing_paramspec->tp_call = paramspec_ctor;
        typing_reg_property(vm, vm->type_typing_paramspec, "args", paramspec_get_args);
        typing_reg_property(vm, vm->type_typing_paramspec, "kwargs", paramspec_get_kwargs);
        typing_reg_method(vm, vm->type_typing_paramspec, "has_default", typing_m_has_default);
        typing_reg_method(vm, vm->type_typing_paramspec, "evaluate_default", typing_m_eval_default);
        typing_reg_method(vm, vm->type_typing_paramspec, "__or__", typing_m_or);
        typing_reg_method(vm, vm->type_typing_paramspec, "__ror__", typing_m_ror);
        typing_reg_method(vm, vm->type_typing_paramspec, "__repr__", typing_m_repr_var);
        typing_reg_method(vm, vm->type_typing_paramspec, "__reduce__", typing_m_reduce_name);
        typing_reg_method(vm, vm->type_typing_paramspec, "__typing_subst__", paramspec_m_subst);
        typing_reg_method(vm, vm->type_typing_paramspec, "__typing_prepare_subst__", paramspec_m_prepare_subst);
        cvm_type_modified(vm, vm->type_typing_paramspec);
    }

    /* TypeVarTuple */
    vm->type_typing_typevartuple = typing_make_type(vm, "TypeVarTuple", "typing", 0);
    if (vm->type_typing_typevartuple != NULL) {
        vm->type_typing_typevartuple->tp_call = typevartuple_ctor;
        typing_reg_method(vm, vm->type_typing_typevartuple, "has_default", typing_m_has_default);
        typing_reg_method(vm, vm->type_typing_typevartuple, "evaluate_default", typing_m_eval_default);
        typing_reg_method(vm, vm->type_typing_typevartuple, "__iter__", typevartuple_m_iter);
        typing_reg_method(vm, vm->type_typing_typevartuple, "__repr__", typing_m_reduce_name);
        typing_reg_method(vm, vm->type_typing_typevartuple, "__reduce__", typing_m_reduce_name);
        typing_reg_method(vm, vm->type_typing_typevartuple, "__typing_prepare_subst__", typevartuple_m_prepare_subst);
        cvm_type_modified(vm, vm->type_typing_typevartuple);
    }

    /* TypeAliasType */
    vm->type_typing_typealias = typing_make_type(vm, "TypeAliasType", "typing", 0);
    if (vm->type_typing_typealias != NULL) {
        vm->type_typing_typealias->tp_call = typealias_ctor;
        typing_reg_method(vm, vm->type_typing_typealias, "evaluate_value", typealias_m_eval_value);
        typing_reg_method(vm, vm->type_typing_typealias, "__getitem__", typealias_m_getitem);
        typing_reg_method(vm, vm->type_typing_typealias, "__or__", typing_m_or);
        typing_reg_method(vm, vm->type_typing_typealias, "__ror__", typing_m_ror);
        typing_reg_method(vm, vm->type_typing_typealias, "__repr__", typing_m_reduce_name);
        typing_reg_method(vm, vm->type_typing_typealias, "__reduce__", typing_m_reduce_name);
        cvm_type_modified(vm, vm->type_typing_typealias);
    }

    /* Generic */
    vm->type_typing_generic = typing_make_type(vm, "Generic", "typing", CVM_TPFLAG_BASETYPE);
    if (vm->type_typing_generic != NULL) {
        CvmTuple *empty_t = cvm_tuple_new(vm, 0);
        CvmValue kp = cvm_string_new(vm, "__parameters__", 14);
        cvm_dict_set(vm, vm->type_typing_generic->dict, kp, cvm_from_obj(empty_t));
        cvm_decref(vm, kp);
        CvmValue ks = cvm_string_new(vm, "__slots__", 9);
        cvm_dict_set(vm, vm->type_typing_generic->dict, ks, cvm_from_obj(empty_t));
        cvm_decref(vm, ks);
        cvm_decref(vm, cvm_from_obj(empty_t));
        typing_reg_classmethod(vm, vm->type_typing_generic, "__class_getitem__", generic_m_class_getitem);
        typing_reg_classmethod(vm, vm->type_typing_generic, "__init_subclass__", generic_m_init_subclass);
        cvm_type_modified(vm, vm->type_typing_generic);
    }
}

__attribute__((noinline, cold))
CvmValue cvm_typing_module_new(CvmVM *vm) {
    cvm_typing_init_types(vm);
    CvmValue mname = cvm_string_new(vm, "_typing", 7);
    CvmModule *m = cvm_module_new(vm, mname);
    CvmValue mod = cvm_from_obj(m);
    CvmValue kn = cvm_string_new(vm, "__name__", 8);
    cvm_dict_set(vm, m->dict, kn, mname);
    cvm_decref(vm, kn);

    module_reg_builtin(vm, mod, "_idfunc", typing_idfunc);
    module_set_str(vm, mod, "TypeVar", cvm_from_obj(vm->type_typing_typevar));
    module_set_str(vm, mod, "ParamSpec", cvm_from_obj(vm->type_typing_paramspec));
    module_set_str(vm, mod, "ParamSpecArgs", cvm_from_obj(vm->type_typing_paramspec_args));
    module_set_str(vm, mod, "ParamSpecKwargs", cvm_from_obj(vm->type_typing_paramspec_kwargs));
    module_set_str(vm, mod, "TypeVarTuple", cvm_from_obj(vm->type_typing_typevartuple));
    module_set_str(vm, mod, "TypeAliasType", cvm_from_obj(vm->type_typing_typealias));
    module_set_str(vm, mod, "Generic", cvm_from_obj(vm->type_typing_generic));
    module_set_str(vm, mod, "Union", cvm_from_obj(vm->type_union));
    module_set_str(vm, mod, "NoDefault", vm->typing_nodefault);

    cvm_dict_set(vm, vm->modules, mname, mod);
    cvm_decref(vm, mname);
    return mod;
}

__attribute__((noinline, cold))
static bool ga_slot_get(CvmVM *vm, CvmInstance *inst, const char *name, CvmValue *out) {
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    bool ok = cvm_instance_get_slot(inst, k, out, NULL);
    cvm_decref(vm, k);
    return ok;
}

__attribute__((noinline, cold))
static CvmValue ga_item_repr(CvmVM *vm, CvmValue v) {
    if (v == CVM_NONE || v == cvm_from_obj(vm->type_none)) {
        return cvm_string_new(vm, "None", 4);
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_TYPE) {
        CvmType *t = (CvmType *)cvm_as_obj(v);
        /* Mirror CPython typing._type_repr: render a type argument as
         * "module.qualname", dropping a builtins/__main__ module prefix. This
         * keeps e.g. `list[typing.Any]` (Any lives in `typing`) identical to
         * CPython instead of the bare `list[Any]`. */
        CvmValue qv = t->qualname;
        if (qv == CVM_UNBOUND || qv == CVM_NONE || qv == 0) qv = t->name;
        char qtmp[8], mtmp[8];
        const char *qp = NULL, *mp = NULL;
        uint32_t ql = 0, ml = 0;
        if (qv == CVM_UNBOUND || qv == 0 || !cvm_str_view(qv, qtmp, &qp, &ql) || qp == NULL) {
            qp = "object";
            ql = 6;
        }
        bool use_mod = false;
        if (t->dict != NULL) {
            CvmValue mv = CVM_UNBOUND;
            if (dict_get_cstr(vm, t->dict, "__module__", &mv) &&
                cvm_str_view(mv, mtmp, &mp, &ml) && ml > 0 &&
                !(ml == 8 && memcmp(mp, "builtins", 8) == 0) &&
                !(ml == 8 && memcmp(mp, "__main__", 8) == 0)) {
                use_mod = true;
            }
        }
        if (use_mod) {
            CvmValue mpv = cvm_string_new(vm, mp, ml);
            CvmValue dot = cvm_string_new(vm, ".", 1);
            CvmValue a = cvm_string_concat(vm, mpv, dot);
            cvm_decref(vm, mpv);
            cvm_decref(vm, dot);
            if (a == CVM_UNBOUND) return CVM_UNBOUND;
            CvmValue qpv = cvm_string_new(vm, qp, ql);
            CvmValue res = cvm_string_concat(vm, a, qpv);
            cvm_decref(vm, a);
            cvm_decref(vm, qpv);
            return res;
        }
        return cvm_string_new(vm, qp, ql);
    }
    return cvm_val_to_repr(vm, v);
}

__attribute__((noinline, cold))
static CvmValue ga_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_INSTANCE) {
        return CVM_UNBOUND;
    }
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(args[0]);
    CvmValue orig = CVM_UNBOUND, av = CVM_UNBOUND, unpv = CVM_FALSE;
    if (!ga_slot_get(vm, inst, "__origin__", &orig) || !ga_slot_get(vm, inst, "__args__", &av)) {
        return cvm_string_new(vm, "GenericAlias", 12);
    }
    ga_slot_get(vm, inst, "__unpacked__", &unpv);
    CvmValue head = ga_item_repr(vm, orig);
    if (head == CVM_UNBOUND) return CVM_UNBOUND;
    if (unpv == CVM_TRUE) {
        CvmValue star = cvm_string_new(vm, "*", 1);
        CvmValue tmp = cvm_string_concat(vm, star, head);
        cvm_decref(vm, star);
        cvm_decref(vm, head);
        if (tmp == CVM_UNBOUND) return CVM_UNBOUND;
        head = tmp;
    }
    CvmValue lb = cvm_string_new(vm, "[", 1);
    CvmValue acc = cvm_string_concat(vm, head, lb);
    cvm_decref(vm, lb);
    cvm_decref(vm, head);
    if (acc == CVM_UNBOUND) return CVM_UNBOUND;
    bool any_args = false;
    if (cvm_is_obj(av) && cvm_as_obj(av)->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *ta = (const CvmTuple *)cvm_as_obj(av);
        for (uint32_t i = 0; i < ta->len; i++) {
            if (i > 0) {
                CvmValue sep = cvm_string_new(vm, ", ", 2);
                CvmValue mid = cvm_string_concat(vm, acc, sep);
                cvm_decref(vm, sep);
                cvm_decref(vm, acc);
                if (mid == CVM_UNBOUND) return CVM_UNBOUND;
                acc = mid;
            }
            CvmValue part = ga_item_repr(vm, ta->items[i]);
            if (part == CVM_UNBOUND) { cvm_decref(vm, acc); return CVM_UNBOUND; }
            CvmValue next = cvm_string_concat(vm, acc, part);
            cvm_decref(vm, part);
            cvm_decref(vm, acc);
            if (next == CVM_UNBOUND) return CVM_UNBOUND;
            acc = next;
            any_args = true;
        }
    }
    /* CPython renders an alias with no arguments as `origin[()]` so the repr
     * stays eval-able (e.g. `tuple[()]`, `list[()]`). */
    if (!any_args) {
        CvmValue par = cvm_string_new(vm, "()", 2);
        CvmValue mid = cvm_string_concat(vm, acc, par);
        cvm_decref(vm, par);
        cvm_decref(vm, acc);
        if (mid == CVM_UNBOUND) return CVM_UNBOUND;
        acc = mid;
    }
    CvmValue rb = cvm_string_new(vm, "]", 1);
    CvmValue res = cvm_string_concat(vm, acc, rb);
    cvm_decref(vm, rb);
    cvm_decref(vm, acc);
    return res;
}

__attribute__((noinline, cold))
static CvmValue ga_m_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_INSTANCE ||
        !cvm_is_obj(args[1]) || cvm_as_obj(args[1])->kind != CVM_OBJ_INSTANCE) {
        return CVM_NOT_IMPL;
    }
    CvmInstance *a = (CvmInstance *)cvm_as_obj(args[0]);
    CvmInstance *b = (CvmInstance *)cvm_as_obj(args[1]);
    if (b->type == NULL || !cvm_type_is_subclass(b->type, vm->type_generic_alias)) {
        return CVM_NOT_IMPL;
    }
    CvmValue ao = CVM_UNBOUND, aa = CVM_UNBOUND, au = CVM_FALSE;
    CvmValue bo = CVM_UNBOUND, ba = CVM_UNBOUND, bu = CVM_FALSE;
    if (!ga_slot_get(vm, a, "__origin__", &ao) || !ga_slot_get(vm, a, "__args__", &aa) ||
        !ga_slot_get(vm, b, "__origin__", &bo) || !ga_slot_get(vm, b, "__args__", &ba)) {
        return CVM_FALSE;
    }
    ga_slot_get(vm, a, "__unpacked__", &au);
    ga_slot_get(vm, b, "__unpacked__", &bu);
    if ((au == CVM_TRUE) != (bu == CVM_TRUE)) return CVM_FALSE;
    if (!cvm_val_equal_vm(vm, ao, bo)) return CVM_FALSE;
    if (vm->exc_pending) return CVM_UNBOUND;
    bool eq = cvm_val_equal_vm(vm, aa, ba);
    if (vm->exc_pending) return CVM_UNBOUND;
    return cvm_from_bool(eq);
}

__attribute__((noinline, cold))
static CvmValue ga_m_hash(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_INSTANCE) {
        return CVM_UNBOUND;
    }
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(args[0]);
    CvmValue orig = CVM_UNBOUND, av = CVM_UNBOUND, unpv = CVM_FALSE;
    if (!ga_slot_get(vm, inst, "__origin__", &orig) || !ga_slot_get(vm, inst, "__args__", &av)) {
        return cvm_from_smi(0);
    }
    ga_slot_get(vm, inst, "__unpacked__", &unpv);
    int64_t h1 = (int64_t)cvm_val_hash_vm(vm, orig);
    if (vm->exc_pending) return CVM_UNBOUND;
    int64_t h2 = (int64_t)cvm_val_hash_vm(vm, av);
    if (vm->exc_pending) return CVM_UNBOUND;
    int64_t h = h1 ^ h2 ^ (unpv == CVM_TRUE ? 1 : 0);
    if (h == -1) h = -2;
    return cvm_int_from_i64(vm, h);
}

__attribute__((noinline, cold))
static CvmValue ga_m_iter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_INSTANCE) {
        return CVM_UNBOUND;
    }
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(args[0]);
    CvmValue orig = CVM_UNBOUND, av = CVM_UNBOUND;
    if (!ga_slot_get(vm, inst, "__origin__", &orig) || !ga_slot_get(vm, inst, "__args__", &av)) {
        cvm_set_exception(vm, "TypeError", "'types.GenericAlias' object is not iterable");
        return CVM_UNBOUND;
    }
    CvmValue ga_args[2] = { orig, av };
    CvmValue copy = cvm_call_value(vm, cvm_from_obj(inst->type), ga_args, 2, NULL);
    if (copy == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue k_unp = cvm_string_new(vm, "__unpacked__", 12);
    cvm_instance_set_slot(vm, (CvmInstance *)cvm_as_obj(copy), k_unp, CVM_TRUE, NULL, NULL);
    cvm_decref(vm, k_unp);
    CvmTuple *t = cvm_tuple_new(vm, 1);
    t->items[0] = copy;
    cvm_tuple_finalize_gc(vm, t);
    CvmValue tv = cvm_from_obj(t);
    CvmValue it = cvm_get_iter(vm, tv);
    cvm_decref(vm, tv);
    return it;
}

__attribute__((noinline, cold))
static CvmValue ga_m_instancecheck(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    cvm_set_exception(vm, "TypeError", "isinstance() argument 2 cannot be a parameterized generic");
    return CVM_UNBOUND;
}

__attribute__((noinline, cold))
static CvmValue ga_m_subclasscheck(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    cvm_set_exception(vm, "TypeError", "issubclass() argument 2 cannot be a parameterized generic");
    return CVM_UNBOUND;
}

__attribute__((noinline, cold))
static CvmValue ga_m_unpacked(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_INSTANCE) {
        return CVM_FALSE;
    }
    CvmValue unpv = CVM_FALSE;
    ga_slot_get(vm, (CvmInstance *)cvm_as_obj(args[0]), "__unpacked__", &unpv);
    return (unpv == CVM_TRUE) ? CVM_TRUE : CVM_FALSE;
}

__attribute__((noinline, cold))
static CvmValue ga_m_unpacked_tuple_args(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_INSTANCE) {
        return CVM_NONE;
    }
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(args[0]);
    CvmValue orig = CVM_UNBOUND, av = CVM_UNBOUND, unpv = CVM_FALSE;
    ga_slot_get(vm, inst, "__unpacked__", &unpv);
    if (unpv != CVM_TRUE) return CVM_NONE;
    if (!ga_slot_get(vm, inst, "__origin__", &orig) || orig != cvm_from_obj(vm->type_tuple)) {
        return CVM_NONE;
    }
    if (!ga_slot_get(vm, inst, "__args__", &av)) return CVM_NONE;
    cvm_incref(av);
    return av;
}

__attribute__((noinline, cold))
static void cvm_typing_patch_generic_alias(CvmVM *vm) {
    if (vm->type_generic_alias == NULL) return;
    typing_reg_method(vm, vm->type_generic_alias, "__repr__", ga_m_repr);
    typing_reg_method(vm, vm->type_generic_alias, "__eq__", ga_m_eq);
    typing_reg_method(vm, vm->type_generic_alias, "__hash__", ga_m_hash);
    typing_reg_method(vm, vm->type_generic_alias, "__iter__", ga_m_iter);
    typing_reg_method(vm, vm->type_generic_alias, "__instancecheck__", ga_m_instancecheck);
    typing_reg_method(vm, vm->type_generic_alias, "__subclasscheck__", ga_m_subclasscheck);
    typing_reg_property(vm, vm->type_generic_alias, "__unpacked__", ga_m_unpacked);
    typing_reg_property(vm, vm->type_generic_alias, "__typing_unpacked_tuple_args__", ga_m_unpacked_tuple_args);
    cvm_type_modified(vm, vm->type_generic_alias);
}

__attribute__((noinline, cold))
void cvm_typing_destroy(CvmVM *vm) {
    if (vm->typing_nodefault != CVM_UNBOUND && vm->typing_nodefault != 0) {
        CvmValue v = vm->typing_nodefault;
        vm->typing_nodefault = CVM_UNBOUND;
        cvm_decref(vm, v);
    }
    CvmType **slots[8] = {
        &vm->type_typing_typevar,
        &vm->type_typing_paramspec,
        &vm->type_typing_paramspec_args,
        &vm->type_typing_paramspec_kwargs,
        &vm->type_typing_typevartuple,
        &vm->type_typing_typealias,
        &vm->type_typing_generic,
        &vm->type_typing_nodefault,
    };
    for (int i = 0; i < 8; i++) {
        if (*slots[i] != NULL) {
            CvmType *t = *slots[i];
            *slots[i] = NULL;
            cvm_decref(vm, cvm_from_obj(t));
        }
    }
}
