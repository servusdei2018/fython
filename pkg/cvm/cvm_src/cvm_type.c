//go:build cvm && cgo

#include "../cvm_val.h"
#include "../cvm_opcodes.h"

#include <math.h>
#include <stdio.h>
#include <stdlib.h>

CvmValue cvm_import_error_new(CvmVM *vm, CvmType *cls, const CvmValue *args,
                              uint32_t argc, CvmDict *kwargs);

static CvmValue builtin_generic_class_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw);

/* --- Small helpers --- */

static CvmValue make_cstr(CvmVM *vm, const char *s) {
    return cvm_string_new(vm, s, (uint32_t)strlen(s));
}

static bool val_eq_cstr(CvmValue v, const char *s) {
    size_t len = strlen(s);
    if (cvm_is_sstr(v)) {
        if (cvm_sstr_len(v) != len) return false;
        char buf[8];
        cvm_sstr_bytes(v, buf);
        return memcmp(buf, s, len) == 0;
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_STRING) {
        const CvmString *ps = (const CvmString *)cvm_as_obj(v);
        return ps->len == len && (len == 0 || memcmp(ps->data, s, len) == 0);
    }
    return false;
}

static bool dict_get_cstr(CvmVM *vm, CvmDict *d, const char *name, CvmValue *out) {
    if (d == NULL || d->count == 0) return false;
    CvmValue k = make_cstr(vm, name);
    bool ok = cvm_dict_get(d, k, out);
    cvm_decref(vm, k);
    return ok;
}

static void dict_set_cstr(CvmVM *vm, CvmDict *d, const char *name, CvmValue val) {
    CvmValue k = make_cstr(vm, name);
    cvm_dict_set(vm, d, k, val);
    cvm_decref(vm, k);
}

static void cvm_set_missing_attr_exc(CvmVM *vm, CvmType *tp, CvmValue name);
static void cvm_set_missing_slot_exc(CvmVM *vm, CvmType *tp, CvmValue name);
static bool cvm_run_typing_init_subclass(CvmVM *vm, CvmValue cls_val, CvmDict *init_sub_kw);

/* --- Non-GC leaf & GC descriptor constructors --- */

CvmBuiltinFn *cvm_builtin_fn_new(CvmVM *vm, CvmNativeFn fn, CvmValue name) {
    uint8_t cls = 0;
    CvmBuiltinFn *b = (CvmBuiltinFn *)cvm_raw_alloc(&vm->alloc, sizeof(CvmBuiltinFn), &cls);
    cvm_hdr_init(&b->hdr, CVM_OBJ_BUILTIN_FN, 0, cls, 0);
    b->fn = fn;
    b->name = name;
    b->module = CVM_UNBOUND;
    cvm_incref(name);
    return b;
}

CvmMethodDescr *cvm_method_descr_new(CvmVM *vm, CvmNativeFn fn, CvmValue name, CvmType *owner_type) {
    uint8_t cls = 0;
    CvmMethodDescr *m = (CvmMethodDescr *)cvm_raw_alloc(&vm->alloc, sizeof(CvmMethodDescr), &cls);
    cvm_hdr_init(&m->hdr, CVM_OBJ_METHOD_DESCR, 0, cls, 0);
    m->fn = fn;
    m->name = name;
    m->owner_type = owner_type;
    cvm_incref(name);
    return m;
}

CvmBoundMethod *cvm_bound_method_new(CvmVM *vm, CvmValue func, CvmValue self) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmBoundMethod);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmBoundMethod *bm = (CvmBoundMethod *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&bm->hdr, CVM_OBJ_BOUND_METHOD, 0, cls, 0);
    bm->func = func;
    bm->self = self;
    cvm_incref(func);
    cvm_incref(self);
    cvm_gc_track(vm, &bm->hdr);
    return bm;
}

CvmProperty *cvm_property_new(CvmVM *vm, CvmValue fget, CvmValue fset, CvmValue fdel, CvmValue doc) {
    if (doc == CVM_NONE && cvm_is_obj(fget)) {
        CvmObjHeader *fh = cvm_as_obj(fget);
        if (fh->kind == CVM_OBJ_FUNC) {
            const CvmFunc *fn = (const CvmFunc *)fh;
            if (fn->code != NULL && fn->code->consts_len > 0 &&
                (cvm_is_sstr(fn->code->consts[0]) ||
                 (cvm_is_obj(fn->code->consts[0]) && cvm_as_obj(fn->code->consts[0])->kind == CVM_OBJ_STRING))) {
                doc = fn->code->consts[0];
            }
        }
    }
    size_t total = sizeof(CvmGCHead) + sizeof(CvmProperty);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmProperty *p = (CvmProperty *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&p->hdr, CVM_OBJ_PROPERTY, 0, cls, 0);
    p->fget = fget;
    p->fset = fset;
    p->fdel = fdel;
    p->doc = doc;
    p->owner = CVM_NONE;
    cvm_incref(fget);
    cvm_incref(fset);
    cvm_incref(fdel);
    cvm_incref(doc);
    cvm_gc_track(vm, &p->hdr);
    return p;
}

CvmMemberDescr *cvm_member_descr_new(CvmVM *vm, CvmValue name, CvmType *owner) {
    uint8_t cls = 0;
    CvmMemberDescr *m = (CvmMemberDescr *)cvm_raw_alloc(&vm->alloc, sizeof(CvmMemberDescr), &cls);
    cvm_hdr_init(&m->hdr, CVM_OBJ_MEMBER_DESCR, 0, cls, 0);
    m->name = name;
    cvm_incref(name);
    m->owner = owner;
    m->slot_idx = 0xFFFFU;
    m->pad = 0;
    return m;
}

CvmStaticMethod *cvm_staticmethod_new(CvmVM *vm, CvmValue callable) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmStaticMethod);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmStaticMethod *sm = (CvmStaticMethod *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&sm->hdr, CVM_OBJ_STATICMETHOD, 0, cls, 0);
    sm->callable = callable;
    cvm_incref(callable);
    cvm_gc_track(vm, &sm->hdr);
    return sm;
}

CvmClassMethod *cvm_classmethod_new(CvmVM *vm, CvmValue callable) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmClassMethod);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmClassMethod *cm = (CvmClassMethod *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&cm->hdr, CVM_OBJ_CLASSMETHOD, 0, cls, 0);
    cm->callable = callable;
    cvm_incref(callable);
    cvm_gc_track(vm, &cm->hdr);
    return cm;
}

CvmSuper *cvm_super_new(CvmVM *vm, CvmType *this_class, CvmValue obj, CvmType *obj_type) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmSuper);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmSuper *sup = (CvmSuper *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&sup->hdr, CVM_OBJ_SUPER, 0, cls, 0);
    sup->this_class = this_class;
    sup->obj = obj;
    sup->obj_type = obj_type;
    if (this_class != NULL) cvm_incref(cvm_from_obj(this_class));
    if (obj != CVM_UNBOUND) cvm_incref(obj);
    if (obj_type != NULL) cvm_incref(cvm_from_obj(obj_type));
    cvm_gc_track(vm, &sup->hdr);
    return sup;
}

CvmModule *cvm_module_new(CvmVM *vm, CvmValue name) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmModule);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmModule *m = (CvmModule *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&m->hdr, CVM_OBJ_MODULE, 0, cls, 0);
    m->name = name;
    cvm_incref(name);
    m->dict = cvm_dict_new(vm, 16);
    m->mod_id = ++vm->next_type_version;
    cvm_gc_track(vm, &m->hdr);
    return m;
}

/* Alias module sharing the base module's dict entries (same callable
 * objects) under a different __name__ (e.g. operator -> _operator). */
CvmValue cvm_module_alias_of(CvmVM *vm, CvmValue base_mod, const char *alias_name) {
    if (!cvm_is_obj(base_mod) || cvm_as_obj(base_mod)->kind != CVM_OBJ_MODULE) {
        return CVM_UNBOUND;
    }
    CvmModule *base = (CvmModule *)cvm_as_obj(base_mod);
    CvmValue nv = cvm_string_new(vm, alias_name, (uint32_t)strlen(alias_name));
    CvmModule *alias = cvm_module_new(vm, nv);
    cvm_decref(vm, nv);
    if (base->dict != NULL) {
        CvmDict *copy = cvm_dict_copy(vm, base->dict);
        cvm_decref(vm, cvm_from_obj(alias->dict));
        alias->dict = copy;
        CvmValue kn = make_cstr(vm, "__name__");
        cvm_dict_set(vm, alias->dict, kn, alias->name);
        cvm_decref(vm, kn);
    }
    return cvm_from_obj(alias);
}

/* --- GUARDRAIL 2: Weak subclass registration & explicit unregistration --- */

static void type_register_subclass(CvmType *base, CvmType *sub) {
    if (base == NULL || sub == NULL) return;
    for (uint32_t i = 0; i < base->subclasses_len; i++) {
        if (base->subclasses[i] == sub) {
            return;
        }
    }
    if (base->subclasses_len == base->subclasses_cap) {
        uint32_t new_cap = (base->subclasses_cap == 0) ? 4U : (base->subclasses_cap * 2U);
        CvmType **arr = (CvmType **)realloc(base->subclasses, (size_t)new_cap * sizeof(CvmType *));
        if (arr == NULL) abort();
        base->subclasses = arr;
        base->subclasses_cap = new_cap;
    }
    base->subclasses[base->subclasses_len++] = sub; /* weak pointer */
}

static void type_unregister_subclass(CvmType *base, CvmType *sub) {
    if (base == NULL || sub == NULL || base->subclasses == NULL) return;
    for (uint32_t i = 0; i < base->subclasses_len; i++) {
        if (base->subclasses[i] == sub) {
            base->subclasses[i] = base->subclasses[--base->subclasses_len];
            return;
        }
    }
}

void cvm_type_unregister_from_bases(CvmType *t) {
    if (t == NULL || t->bases == NULL) return;
    uint32_t n = t->bases->len;
    for (uint32_t i = 0; i < n; i++) {
        CvmValue bv = t->bases->items[i];
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_TYPE) {
            type_unregister_subclass((CvmType *)cvm_as_obj(bv), t);
        }
    }
}

/* --- C3 MRO Linearization --- */

__attribute__((noinline))
static bool cvm_go_proxy_shadow_meta(CvmVM *vm, CvmValue prox,
                                     char *namebuf, size_t namecap,
                                     char *modbuf, size_t modcap) {
    if (!cvm_is_obj(prox) || cvm_as_obj(prox)->kind != CVM_OBJ_GO_PROXY) return false;
    CvmGoProxy *gp = (CvmGoProxy *)cvm_as_obj(prox);
    if (gp->cached_shadow == CVM_UNBOUND) return false;
    CvmType *sh = (CvmType *)cvm_as_obj(gp->cached_shadow);
    char nt[8];
    const char *np = NULL;
    uint32_t nl = 0;
    if (!cvm_str_view(sh->name, nt, &np, &nl)) return false;
    if (nl >= namecap) nl = (uint32_t)namecap - 1U;
    memcpy(namebuf, np, nl);
    namebuf[nl] = '\0';
    modbuf[0] = '\0';
    CvmValue mv = CVM_UNBOUND;
    if (sh->dict != NULL && dict_get_cstr(vm, sh->dict, "__module__", &mv)) {
        char mt[8];
        const char *mp = NULL;
        uint32_t ml = 0;
        if (cvm_str_view(mv, mt, &mp, &ml)) {
            if (ml >= modcap) ml = (uint32_t)modcap - 1U;
            memcpy(modbuf, mp, ml);
            modbuf[ml] = '\0';
        }
    }
    return true;
}

__attribute__((noinline))
static CvmValue cvm_go_shadow_attr_convert(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v) || cvm_as_obj(v)->kind != CVM_OBJ_GO_PROXY) return CVM_UNBOUND;
    CvmGoProxy *p = (CvmGoProxy *)cvm_as_obj(v);
    CvmValue kc = make_cstr(vm, "__class__");
    CvmValue cls = cvm_proxy_getattr(vm, p, kc);
    cvm_decref(vm, kc);
    if (cls == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return CVM_UNBOUND;
    }
    char cname[24];
    cname[0] = '\0';
    if (cvm_is_obj(cls) && cvm_as_obj(cls)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue kn = make_cstr(vm, "__name__");
        CvmValue nv = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(cls), kn);
        cvm_decref(vm, kn);
        if (nv != CVM_UNBOUND) {
            char tmp[8]; const char *sp = NULL; uint32_t sl = 0;
            if (cvm_str_view(nv, tmp, &sp, &sl) && sl < sizeof(cname)) {
                memcpy(cname, sp, sl);
                cname[sl] = '\0';
            }
            cvm_decref(vm, nv);
        } else if (vm->exc_pending) {
            cvm_clear_exception(vm);
        }
    }
    cvm_decref(vm, cls);
    if (strcmp(cname, "classmethod") == 0 || strcmp(cname, "staticmethod") == 0) {
        CvmValue kf = make_cstr(vm, "__func__");
        CvmValue fn = cvm_proxy_getattr(vm, p, kf);
        cvm_decref(vm, kf);
        if (fn == CVM_UNBOUND) {
            if (vm->exc_pending) cvm_clear_exception(vm);
            return CVM_UNBOUND;
        }
        CvmValue wrapped;
        if (cname[0] == 'c') {
            CvmClassMethod *cm = cvm_classmethod_new(vm, fn);
            wrapped = cvm_from_obj(cm);
        } else {
            CvmStaticMethod *sm = cvm_staticmethod_new(vm, fn);
            wrapped = cvm_from_obj(sm);
        }
        cvm_decref(vm, fn);
        return wrapped;
    }
    if (strcmp(cname, "property") == 0) {
        static const char *const pnames[4] = { "fget", "fset", "fdel", "__doc__" };
        CvmValue pv[4] = { CVM_NONE, CVM_NONE, CVM_NONE, CVM_NONE };
        bool pown[4] = { false, false, false, false };
        for (int i = 0; i < 4; i++) {
            CvmValue ka = make_cstr(vm, pnames[i]);
            CvmValue av = cvm_proxy_getattr(vm, p, ka);
            cvm_decref(vm, ka);
            if (av != CVM_UNBOUND) {
                pv[i] = av;
                pown[i] = true;
            } else if (vm->exc_pending) {
                cvm_clear_exception(vm);
            }
        }
        CvmProperty *prop = cvm_property_new(vm, pv[0], pv[1], pv[2], pv[3]);
        for (int i = 0; i < 4; i++) {
            if (pown[i]) cvm_decref(vm, pv[i]);
        }
        return cvm_from_obj(prop);
    }
    return CVM_UNBOUND;
}

__attribute__((noinline))
static CvmType *cvm_go_base_shadow_depth(CvmVM *vm, CvmValue prox, int depth) {
    if (depth >= 64) {
        cvm_incref(cvm_from_obj(vm->type_object));
        return vm->type_object;
    }
    CvmGoProxy *gp = (CvmGoProxy *)cvm_as_obj(prox);
    if (gp->cached_shadow != CVM_UNBOUND) {
        cvm_incref(gp->cached_shadow);
        return (CvmType *)cvm_as_obj(gp->cached_shadow);
    }
    const char *np = "object";
    uint32_t nl = 6;
    CvmValue kn = make_cstr(vm, "__name__");
    CvmValue nv = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(prox), kn);
    cvm_decref(vm, kn);
    CvmValue nm = CVM_UNBOUND;
    if (nv != CVM_UNBOUND) {
        char tmp[8];
        const char *p = NULL;
        uint32_t l = 0;
        if (cvm_str_view(nv, tmp, &p, &l)) nm = cvm_string_new(vm, p, l);
        cvm_decref(vm, nv);
    } else if (vm->exc_pending) {
        cvm_clear_exception(vm);
    }
    if (nm == CVM_UNBOUND) nm = cvm_string_new(vm, np, nl);
    bool name_generic = false;
    bool name_object = false;
    {
        char ntmp[8];
        const char *nsp = NULL;
        uint32_t nsl = 0;
        if (cvm_str_view(nm, ntmp, &nsp, &nsl)) {
            name_generic = (nsl == 7 && memcmp(nsp, "Generic", 7) == 0) ||
                           (nsl == 8 && memcmp(nsp, "Protocol", 8) == 0);
            name_object = (nsl == 6 && memcmp(nsp, "object", 6) == 0);
        }
    }
    CvmValue mod_str = CVM_UNBOUND;
    bool is_typing_generic = false;
    bool is_builtins_object = false;
    {
        CvmValue kmod = make_cstr(vm, "__module__");
        CvmValue modv = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(prox), kmod);
        cvm_decref(vm, kmod);
        if (modv != CVM_UNBOUND) {
            char mtmp[8]; const char *mp = NULL; uint32_t ml = 0;
            if (cvm_str_view(modv, mtmp, &mp, &ml)) {
                is_typing_generic = name_generic && ml == 6 && memcmp(mp, "typing", 6) == 0;
                is_builtins_object = name_object && ml == 8 && memcmp(mp, "builtins", 8) == 0;
                mod_str = cvm_string_new(vm, mp, ml);
            }
            cvm_decref(vm, modv);
        } else if (vm->exc_pending) {
            cvm_clear_exception(vm);
        }
    }
    if (is_builtins_object) {
        if (mod_str != CVM_UNBOUND) cvm_decref(vm, mod_str);
        cvm_decref(vm, nm);
        cvm_incref(cvm_from_obj(vm->type_object));
        return vm->type_object;
    }

    CvmTuple *bases = NULL;
    if (!is_typing_generic) {
        CvmValue kb = make_cstr(vm, "__bases__");
        CvmValue bv = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(prox), kb);
        cvm_decref(vm, kb);
        if (bv != CVM_UNBOUND) {
            if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_TUPLE) {
                CvmTuple *bt = (CvmTuple *)cvm_as_obj(bv);
                uint32_t blen = bt->len;
                if (blen > 0) {
                    CvmType **collected = (CvmType **)malloc((size_t)blen * sizeof(CvmType *));
                    if (!collected) abort();
                    uint32_t ncoll = 0;
                    for (uint32_t bi = 0; bi < blen; bi++) {
                        CvmValue be = bt->items[bi];
                        if (be == prox) continue;
                        CvmType *psh = NULL;
                        if (cvm_is_obj(be) && cvm_as_obj(be)->kind == CVM_OBJ_TYPE) {
                            psh = (CvmType *)cvm_as_obj(be);
                            cvm_incref(be);
                        } else if (cvm_is_obj(be) && cvm_as_obj(be)->kind == CVM_OBJ_GO_PROXY) {
                            psh = cvm_go_base_shadow_depth(vm, be, depth + 1);
                        }
                        if (psh == NULL) continue;
                        /* Guard against self-referential proxy base chains where a Go
                         * type's __bases__ reflects its own CVM shadow/counterpart
                         * (either same module or a builtin-module re-export). */
                        if (psh != vm->type_object && cvm_val_equal(psh->name, nm)) {
                            CvmValue bmv = CVM_UNBOUND;
                            bool skip_self = (mod_str == CVM_UNBOUND);
                            if (!skip_self && psh->dict != NULL &&
                                dict_get_cstr(vm, psh->dict, "__module__", &bmv)) {
                                if (cvm_val_equal(bmv, mod_str)) {
                                    skip_self = true;
                                } else {
                                    char mt[8]; const char *mp = NULL; uint32_t ml = 0;
                                    if (cvm_str_view(bmv, mt, &mp, &ml) &&
                                        ml == 8 && memcmp(mp, "builtins", 8) == 0) {
                                        skip_self = true;
                                    }
                                }
                            } else if (!skip_self) {
                                skip_self = true;
                            }
                            if (skip_self) {
                                cvm_decref(vm, cvm_from_obj(psh));
                                continue;
                            }
                        }
                        collected[ncoll++] = psh;
                    }
                    if (ncoll > 0) {
                        bases = cvm_tuple_new(vm, ncoll);
                        for (uint32_t bi = 0; bi < ncoll; bi++) {
                            bases->items[bi] = cvm_from_obj(collected[bi]);
                        }
                    }
                    free(collected);
                }
            }
            cvm_decref(vm, bv);
        } else if (vm->exc_pending) {
            cvm_clear_exception(vm);
        }
    }
    if (bases == NULL) {
        bases = cvm_tuple_new(vm, 1);
        cvm_incref(cvm_from_obj(vm->type_object));
        bases->items[0] = cvm_from_obj(vm->type_object);
    }

    CvmType *sh = cvm_type_new(vm, nm, bases, NULL, vm->type_type,
                               CVM_TPFLAG_HEAPTYPE | CVM_TPFLAG_BASETYPE);
    if (sh != NULL) {
        if (mod_str != CVM_UNBOUND) {
            CvmValue kmstr = make_cstr(vm, "__module__");
            cvm_dict_set(vm, sh->dict, kmstr, mod_str);
            cvm_decref(vm, kmstr);
        }
        if (is_typing_generic) {
            /* CPython's typing.Generic/Protocol define __slots__ = (), so a
             * subclass declaring __slots__ remains dict-less. Also mark the
             * shadow so classes store this shadow (not the raw Go type proxy)
             * in their base tuple, avoiding type-level attribute leakage. */
            sh->tp_flags |= CVM_TPFLAG_HAS_SLOTS | CVM_TPFLAG_TYPING_GENERIC;
            sh->num_fixed_slots = 0;
            sh->slot_names = NULL;
        }
        /* Mirror the Go-proxy base's class dictionary onto the shadow type
         * so inherited methods/properties resolve from the CVM MRO for
         * class-level lookups, dir(), inspect.getattr_static(), and specs.
         * typing Generic/Protocol keep their dispatch on the dedicated
         * typing paths, so skip the proxy dictionary walk for them. */
        if (!is_typing_generic) {
            CvmValue kdict = make_cstr(vm, "__dict__");
            CvmValue dval = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(prox), kdict);
            cvm_decref(vm, kdict);
            if (dval != CVM_UNBOUND) {
                CvmValue mapping = dval;
                if (cvm_is_obj(mapping) && cvm_as_obj(mapping)->kind == CVM_OBJ_MAPPINGPROXY) {
                    mapping = ((CvmMappingProxy *)cvm_as_obj(mapping))->mapping;
                }
                if (cvm_is_obj(mapping) && cvm_as_obj(mapping)->kind == CVM_OBJ_DICT) {
                    CvmDict *md = (CvmDict *)cvm_as_obj(mapping);
                    uint32_t mn = cvm_dict_nentries(md);
                    for (uint32_t mi = 0; mi < mn; mi++) {
                        CvmValue mk = CVM_UNBOUND, mv = CVM_UNBOUND;
                        if (cvm_dict_entry_at_idx(md, mi, &mk, &mv)) {
                            CvmValue conv = cvm_go_shadow_attr_convert(vm, mv);
                            if (conv != CVM_UNBOUND) {
                                cvm_dict_set(vm, sh->dict, mk, conv);
                                cvm_decref(vm, conv);
                            } else {
                                cvm_dict_set(vm, sh->dict, mk, mv);
                            }
                        }
                    }
                }
                cvm_decref(vm, dval);
            } else if (vm->exc_pending) {
                cvm_clear_exception(vm);
            }
        }
        gp->cached_shadow = cvm_from_obj(sh);
        cvm_incref(gp->cached_shadow);
    }
    if (mod_str != CVM_UNBOUND) cvm_decref(vm, mod_str);
    cvm_decref(vm, nm);
    cvm_decref(vm, cvm_from_obj(bases));
    return sh;
}

__attribute__((noinline))
static CvmType *cvm_go_base_shadow(CvmVM *vm, CvmValue prox) {
    return cvm_go_base_shadow_depth(vm, prox, 0);
}

bool cvm_type_compute_mro(CvmVM *vm, CvmType *t) {
    uint32_t nbases = (t->bases != NULL) ? t->bases->len : 0;
    if (nbases == 0) {
        CvmTuple *mro = cvm_tuple_new(vm, 1);
        cvm_incref(cvm_from_obj(t));
        mro->items[0] = cvm_from_obj(t);
        if (t->mro != NULL) cvm_decref(vm, cvm_from_obj(t->mro));
        t->mro = mro;
        return true;
    }

    /*
     * Sequences to merge: [mro(B0), mro(B1), ..., mro(Bn-1), [B0, ..., Bn-1]]
     * Total seqs = nbases + 1.
     */
    /* Materialize Go-proxy bases (e.g. io.TextIOWrapper) as shadow CvmTypes
     * so subclass MRO, super(), isinstance() and inherited __dict__ slots see
     * the host base while direct Go-proxy base fallback stays intact. */
    CvmType **real_bases = (CvmType **)malloc((size_t)nbases * sizeof(CvmType *));
    CvmType **shadow_refs = (CvmType **)calloc((size_t)nbases, sizeof(CvmType *));
    if (!real_bases || !shadow_refs) abort();
    uint16_t nreal = 0, nshadows = 0;
    for (uint32_t i = 0; i < nbases; i++) {
        CvmValue bv = t->bases->items[i];
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_TYPE) {
            real_bases[nreal++] = (CvmType *)cvm_as_obj(bv);
        } else if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY) {
            CvmType *sh = cvm_go_base_shadow(vm, bv);
            if (sh == NULL) {
                for (uint16_t si = 0; si < nshadows; si++)
                    cvm_decref(vm, cvm_from_obj(shadow_refs[si]));
                free(shadow_refs);
                free(real_bases);
                return false;
            }
            real_bases[nreal++] = sh;
            shadow_refs[nshadows++] = sh;
        } else {
            for (uint16_t si = 0; si < nshadows; si++)
                cvm_decref(vm, cvm_from_obj(shadow_refs[si]));
            free(shadow_refs);
            free(real_bases);
            char msg[128];
            CvmType *bt = cvm_val_type(vm, bv);
            char btmp[8]; const char *bp = "unknown"; uint32_t bl = 7;
            if (bt != NULL) cvm_str_view(bt->name, btmp, &bp, &bl);
            snprintf(msg, sizeof(msg), "base must be a type (got %.*s kind=%d)",
                     (int)(bl < 60 ? bl : 60), bp, cvm_is_obj(bv) ? (int)cvm_as_obj(bv)->kind : -1);
            cvm_set_exception(vm, "TypeError", msg);
            return false;
        }
    }
    if (nreal == 0) {
        real_bases[nreal++] = vm->type_object;
    }

    uint32_t nseqs = (uint32_t)nreal + 1U;
    CvmType ***seqs = (CvmType ***)calloc(nseqs, sizeof(CvmType **));
    uint32_t *lens = (uint32_t *)calloc(nseqs, sizeof(uint32_t));
    uint32_t *pos = (uint32_t *)calloc(nseqs, sizeof(uint32_t));
    if (!seqs || !lens || !pos) abort();

    uint32_t max_out = 1;
    for (uint16_t i = 0; i < nreal; i++) {
        CvmType *b = real_bases[i];
        uint32_t blen = (b->mro != NULL) ? (uint32_t)b->mro->len : 1U;
        seqs[i] = (CvmType **)malloc((size_t)blen * sizeof(CvmType *));
        if (!seqs[i]) abort();
        if (b->mro != NULL) {
            for (uint32_t j = 0; j < blen; j++) {
                seqs[i][j] = (CvmType *)cvm_as_obj(b->mro->items[j]);
            }
        } else {
            seqs[i][0] = b;
        }
        lens[i] = blen;
        max_out += blen;
    }

    seqs[nreal] = real_bases;
    lens[nreal] = nreal;

    CvmType **out = (CvmType **)malloc((size_t)(max_out + 1U) * sizeof(CvmType *));
    if (!out) abort();
    uint32_t out_len = 0;
    out[out_len++] = t;

    bool ok = true;
    for (;;) {
        bool any_left = false;
        CvmType *cand = NULL;
        for (uint32_t s = 0; s < nseqs; s++) {
            if (pos[s] >= lens[s]) continue;
            any_left = true;
            CvmType *head = seqs[s][pos[s]];
            bool in_tail = false;
            for (uint32_t k = 0; k < nseqs; k++) {
                for (uint32_t j = pos[k] + 1U; j < lens[k]; j++) {
                    if (seqs[k][j] == head) {
                        in_tail = true;
                        break;
                    }
                }
                if (in_tail) break;
            }
            if (!in_tail) {
                cand = head;
                break;
            }
        }
        if (!any_left) {
            break;
        }
        if (cand == NULL) {
            ok = false;
            cvm_set_exception(vm, "TypeError",
                              "Cannot create a consistent method resolution order (MRO)");
            break;
        }
        out[out_len++] = cand;
        for (uint32_t s = 0; s < nseqs; s++) {
            if (pos[s] < lens[s] && seqs[s][pos[s]] == cand) {
                pos[s]++;
            }
        }
    }

    if (ok) {
        CvmTuple *mro = cvm_tuple_new(vm, out_len);
        for (uint32_t i = 0; i < out_len; i++) {
            cvm_incref(cvm_from_obj(out[i]));
            mro->items[i] = cvm_from_obj(out[i]);
        }
        if (t->mro != NULL) {
            cvm_decref(vm, cvm_from_obj(t->mro));
        }
        t->mro = mro;
    }

    for (uint32_t s = 0; s < nseqs; s++) {
        free(seqs[s]);
    }
    for (uint16_t si = 0; si < nshadows; si++) {
        cvm_decref(vm, cvm_from_obj(shadow_refs[si]));
    }
    free(shadow_refs);
    free(seqs);
    free(lens);
    free(pos);
    free(out);
    return ok;
}

static inline bool cvm_is_cacheable_dunder(CvmValue v) {
    if (!cvm_is_obj(v)) return false;
    uint8_t k = cvm_as_obj(v)->kind;
    return k == CVM_OBJ_FUNC || k == CVM_OBJ_METHOD_DESCR || k == CVM_OBJ_BUILTIN_FN;
}

static bool type_mro_has_data_dunder(CvmVM *vm, const CvmType *tp) {
    if (tp == NULL || tp->mro == NULL) return false;
    CvmValue k_set = make_cstr(vm, "__set__");
    CvmValue k_del = make_cstr(vm, "__delete__");
    bool found = false;
    for (uint32_t i = 0; i < tp->mro->len && !found; i++) {
        const CvmType *c = (const CvmType *)cvm_as_obj(tp->mro->items[i]);
        if (c->dict == NULL) continue;
        CvmValue tmp = CVM_UNBOUND;
        if (cvm_dict_get(c->dict, k_set, &tmp) || cvm_dict_get(c->dict, k_del, &tmp)) found = true;
    }
    cvm_decref(vm, k_set);
    cvm_decref(vm, k_del);
    return found;
}

static bool dict_value_is_data_descriptor(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v)) return false;
    CvmObjHeader *h = cvm_as_obj(v);
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_PROPERTY:
    case CVM_OBJ_MEMBER_DESCR:
    case CVM_OBJ_METHOD_DESCR:
    case CVM_OBJ_GO_PROXY:
    case CVM_OBJ_TYPE:
        return true;
    case CVM_OBJ_INSTANCE: {
        CvmInstance *inst = (CvmInstance *)h;
        if (inst->base_val != CVM_UNBOUND && cvm_is_obj(inst->base_val) &&
            cvm_as_obj(inst->base_val)->kind == CVM_OBJ_GO_PROXY) {
            return true;
        }
        return type_mro_has_data_dunder(vm, inst->type);
    }
    default:
        return false;
    }
}

static void type_refresh_flags(CvmVM *vm, CvmType *t) {
    bool custom_getattr = false;
    bool custom_setattr = false;
    bool custom_delattr = false;
    bool custom_new = false;
    bool builtin_base = false;
    CvmValue init_fn = CVM_UNBOUND;
    CvmValue new_fn = CVM_UNBOUND;
    CvmValue str_fn = CVM_UNBOUND;
    CvmValue contains_fn = CVM_UNBOUND;
    CvmValue getitem_fn = CVM_UNBOUND;
    CvmValue lt_fn = CVM_UNBOUND;
    CvmValue le_fn = CVM_UNBOUND;
    CvmValue gt_fn = CVM_UNBOUND;
    CvmValue ge_fn = CVM_UNBOUND;
    CvmValue eq_fn = CVM_UNBOUND;
    CvmValue ne_fn = CVM_UNBOUND;
    CvmValue hash_fn = CVM_UNBOUND;
    CvmValue bool_fn = CVM_UNBOUND;
    CvmValue len_fn = CVM_UNBOUND;
    bool seen_new = false, seen_str = false, seen_contains = false, seen_getitem = false;
    bool seen_lt = false, seen_le = false, seen_gt = false, seen_ge = false;
    bool seen_eq = false, seen_ne = false, seen_hash = false;
    bool seen_bool = false, seen_len = false;
    bool has_data_descr = false;

    if (t->mro != NULL) {
        uint32_t n = t->mro->len;
        for (uint32_t i = 0; i < n; i++) {
            CvmType *c = (CvmType *)cvm_as_obj(t->mro->items[i]);
            if (c == vm->type_object) continue;
            if (c == vm->type_str || c == vm->type_int || c == vm->type_tuple ||
                c == vm->type_bytes || c == vm->type_list || c == vm->type_dict ||
                c == vm->type_set || c == vm->type_frozenset) {
                builtin_base = true;
            }
            if (c->dict == NULL) continue;
            if (!has_data_descr) {
                uint32_t dn = cvm_dict_nentries(c->dict);
                for (uint32_t di = 0; di < dn; di++) {
                    CvmValue dk = CVM_UNBOUND, dv = CVM_UNBOUND;
                    if (!cvm_dict_entry_at_idx(c->dict, di, &dk, &dv)) continue;
                    if (dict_value_is_data_descriptor(vm, dv)) {
                        has_data_descr = true;
                        break;
                    }
                }
            }
            CvmValue tmp;
            if (!custom_getattr &&
                (dict_get_cstr(vm, c->dict, "__getattribute__", &tmp) ||
                 dict_get_cstr(vm, c->dict, "__getattr__", &tmp))) {
                custom_getattr = true;
            }
            if (!custom_setattr && dict_get_cstr(vm, c->dict, "__setattr__", &tmp)) {
                custom_setattr = true;
            }
            if (!custom_delattr && dict_get_cstr(vm, c->dict, "__delattr__", &tmp)) {
                custom_delattr = true;
            }
            if (!seen_new && dict_get_cstr(vm, c->dict, "__new__", &tmp)) {
                seen_new = true;
                custom_new = true;
                CvmValue unwrapped = tmp;
                if (cvm_is_obj(unwrapped) && cvm_as_obj(unwrapped)->kind == CVM_OBJ_STATICMETHOD) {
                    unwrapped = ((CvmStaticMethod *)cvm_as_obj(unwrapped))->callable;
                }
                new_fn = cvm_is_cacheable_dunder(unwrapped) ? unwrapped : CVM_NONE;
            }
            if (init_fn == CVM_UNBOUND && dict_get_cstr(vm, c->dict, "__init__", &tmp)) {
                init_fn = tmp;
            }
            if (!seen_str && dict_get_cstr(vm, c->dict, "__str__", &tmp)) {
                seen_str = true;
                str_fn = cvm_is_cacheable_dunder(tmp) ? tmp : CVM_NONE;
            }
            if (!seen_contains && dict_get_cstr(vm, c->dict, "__contains__", &tmp)) {
                seen_contains = true;
                contains_fn = cvm_is_cacheable_dunder(tmp) ? tmp : CVM_NONE;
            }
            if (!seen_getitem && dict_get_cstr(vm, c->dict, "__getitem__", &tmp)) {
                seen_getitem = true;
                getitem_fn = cvm_is_cacheable_dunder(tmp) ? tmp : CVM_NONE;
            }
            if (!seen_lt && dict_get_cstr(vm, c->dict, "__lt__", &tmp)) {
                seen_lt = true;
                lt_fn = cvm_is_cacheable_dunder(tmp) ? tmp : CVM_NONE;
            }
            if (!seen_le && dict_get_cstr(vm, c->dict, "__le__", &tmp)) {
                seen_le = true;
                le_fn = cvm_is_cacheable_dunder(tmp) ? tmp : CVM_NONE;
            }
            if (!seen_gt && dict_get_cstr(vm, c->dict, "__gt__", &tmp)) {
                seen_gt = true;
                gt_fn = cvm_is_cacheable_dunder(tmp) ? tmp : CVM_NONE;
            }
            if (!seen_ge && dict_get_cstr(vm, c->dict, "__ge__", &tmp)) {
                seen_ge = true;
                ge_fn = cvm_is_cacheable_dunder(tmp) ? tmp : CVM_NONE;
            }
            if (!seen_eq && dict_get_cstr(vm, c->dict, "__eq__", &tmp)) {
                seen_eq = true;
                eq_fn = cvm_is_cacheable_dunder(tmp) ? tmp : CVM_NONE;
            }
            if (!seen_ne && dict_get_cstr(vm, c->dict, "__ne__", &tmp)) {
                seen_ne = true;
                ne_fn = cvm_is_cacheable_dunder(tmp) ? tmp : CVM_NONE;
            }
            if (!seen_hash && dict_get_cstr(vm, c->dict, "__hash__", &tmp)) {
                seen_hash = true;
                hash_fn = cvm_is_cacheable_dunder(tmp) ? tmp : CVM_NONE;
            }
            if (!seen_bool && dict_get_cstr(vm, c->dict, "__bool__", &tmp)) {
                seen_bool = true;
                bool_fn = cvm_is_cacheable_dunder(tmp) ? tmp : CVM_NONE;
            }
            if (!seen_len && dict_get_cstr(vm, c->dict, "__len__", &tmp)) {
                seen_len = true;
                len_fn = cvm_is_cacheable_dunder(tmp) ? tmp : CVM_NONE;
            }
        }
    }

    if (!custom_getattr) {
        t->tp_flags |= CVM_TPFLAG_DEFAULT_GETATTR;
    } else {
        t->tp_flags &= ~CVM_TPFLAG_DEFAULT_GETATTR;
    }
    if (custom_setattr) {
        t->tp_flags |= CVM_TPFLAG_CUSTOM_SETATTR;
    } else {
        t->tp_flags &= ~CVM_TPFLAG_CUSTOM_SETATTR;
    }
    if (custom_delattr) {
        t->tp_flags |= CVM_TPFLAG_CUSTOM_DELATTR;
    } else {
        t->tp_flags &= ~CVM_TPFLAG_CUSTOM_DELATTR;
    }
    bool is_abstract = false;
    if (t->dict != NULL) {
        CvmValue abs_methods = CVM_UNBOUND;
        CvmValue kab = make_cstr(vm, "__abstractmethods__");
        bool has_abs = cvm_dict_get(t->dict, kab, &abs_methods);
        cvm_decref(vm, kab);
        if (has_abs && abs_methods != CVM_UNBOUND && cvm_val_len(vm, abs_methods) > 0) {
            is_abstract = true;
        }
    }
    if (is_abstract) {
        t->tp_flags |= CVM_TPFLAG_ABSTRACT;
    } else {
        t->tp_flags &= ~CVM_TPFLAG_ABSTRACT;
    }
    if (!custom_new && !builtin_base && !is_abstract && (t->tp_flags & CVM_TPFLAG_IS_EXC) == 0) {
        t->tp_flags |= CVM_TPFLAG_DEFAULT_NEW;
    } else {
        t->tp_flags &= ~CVM_TPFLAG_DEFAULT_NEW;
    }
    if (has_data_descr) {
        t->tp_flags &= ~CVM_TPFLAG_NO_DATA_DESCR;
    } else {
        t->tp_flags |= CVM_TPFLAG_NO_DATA_DESCR;
    }
    t->cached_init_fn = init_fn;
    t->cached_new_fn = new_fn;
    t->cached_str_fn = str_fn;
    t->cached_contains_fn = contains_fn;
    t->cached_getitem_fn = getitem_fn;
    t->cached_lt_fn = lt_fn;
    t->cached_le_fn = le_fn;
    t->cached_gt_fn = gt_fn;
    t->cached_ge_fn = ge_fn;
    t->cached_eq_fn = eq_fn;
    t->cached_ne_fn = ne_fn;
    t->cached_hash_fn = hash_fn;
    t->cached_bool_fn = bool_fn;
    t->cached_len_fn = len_fn;
}

void cvm_type_modified(CvmVM *vm, CvmType *t) {
    if (t == NULL) return;
    t->type_version = ++vm->next_type_version;
    type_refresh_flags(vm, t);
    for (uint32_t i = 0; i < t->subclasses_len; i++) {
        cvm_type_modified(vm, t->subclasses[i]);
    }
}

void cvm_type_dealloc(CvmVM *vm, CvmType *t) {
    cvm_weakrefs_fire_for(vm, t);
    cvm_type_unregister_from_bases(t);
    if (t->bases != NULL) {
        CvmTuple *b = t->bases;
        t->bases = NULL;
        cvm_decref(vm, cvm_from_obj(b));
    }
    if (t->base != NULL) {
        CvmType *b = t->base;
        t->base = NULL;
        cvm_decref(vm, cvm_from_obj(b));
    }
    if (t->mro != NULL) {
        CvmTuple *m = t->mro;
        t->mro = NULL;
        cvm_decref(vm, cvm_from_obj(m));
    }
    if (t->metaclass != NULL) {
        CvmType *mc = t->metaclass;
        t->metaclass = NULL;
        cvm_decref(vm, cvm_from_obj(mc));
    }
    if (t->dict != NULL) {
        CvmDict *d = t->dict;
        t->dict = NULL;
        cvm_decref(vm, cvm_from_obj(d));
    }
    if (t->root_shape != NULL) {
        CvmShape *s = t->root_shape;
        t->root_shape = NULL;
        cvm_decref(vm, cvm_from_obj(s));
    }
    cvm_decref(vm, t->name);
    t->name = CVM_NONE;
    if (t->qualname != CVM_UNBOUND) {
        cvm_decref(vm, t->qualname);
        t->qualname = CVM_UNBOUND;
    }

    if (t->slot_names != NULL) {
        for (uint16_t i = 0; i < t->num_fixed_slots; i++) {
            cvm_decref(vm, t->slot_names[i]);
        }
        free(t->slot_names);
        t->slot_names = NULL;
        t->num_fixed_slots = 0;
    }
    free(t->subclasses);
    t->subclasses = NULL;
    t->subclasses_len = 0;
    t->subclasses_cap = 0;
    t->cached_init_fn = CVM_UNBOUND;
    t->cached_new_fn = CVM_UNBOUND;
    t->cached_str_fn = CVM_UNBOUND;
    t->cached_contains_fn = CVM_UNBOUND;
    t->cached_getitem_fn = CVM_UNBOUND;
    t->cached_lt_fn = CVM_UNBOUND;
    t->cached_le_fn = CVM_UNBOUND;
    t->cached_gt_fn = CVM_UNBOUND;
    t->cached_ge_fn = CVM_UNBOUND;
    t->cached_eq_fn = CVM_UNBOUND;
    t->cached_ne_fn = CVM_UNBOUND;
    t->cached_hash_fn = CVM_UNBOUND;
    t->cached_bool_fn = CVM_UNBOUND;
    t->cached_len_fn = CVM_UNBOUND;
}

static CvmValue mangle_slot_name(CvmVM *vm, CvmType *t, CvmValue name) {
    char ntmp[8], ctmp[8];
    const char *np = NULL, *cp = NULL;
    uint32_t nl = 0, cl = 0;
    if (!cvm_str_view(name, ntmp, &np, &nl)) return name;
    if (nl < 3 || np[0] != '_' || np[1] != '_' ||
        (np[nl - 2] == '_' && np[nl - 1] == '_')) {
        return name;
    }
    if (!cvm_str_view(t->name, ctmp, &cp, &cl)) return name;
    uint32_t lead = 0;
    while (lead < cl && cp[lead] == '_') lead++;
    if (lead >= cl) return name;
    uint32_t plen = cl - lead;
    size_t out_len = 1U + (size_t)plen + (size_t)nl;
    char *out = (char *)malloc(out_len + 1U);
    if (!out) abort();
    out[0] = '_';
    memcpy(out + 1U, cp + lead, plen);
    memcpy(out + 1U + plen, np, nl);
    out[out_len] = '\0';
    CvmValue mangled = cvm_string_new(vm, out, (uint32_t)out_len);
    free(out);
    return mangled;
}

static bool slot_name_equal(CvmValue a, CvmValue b) {
    char ta[8], tb[8];
    const char *pa = NULL, *pb = NULL;
    uint32_t la = 0, lb = 0;
    if (!cvm_str_view(a, ta, &pa, &la)) return a == b;
    if (!cvm_str_view(b, tb, &pb, &lb)) return a == b;
    return la == lb && (la == 0 || memcmp(pa, pb, la) == 0);
}

static bool init_type_slots(CvmVM *vm, CvmType *t, CvmValue slots_val) {
    uint32_t count = 0;
    CvmValue *names = NULL;

    if (cvm_is_sstr(slots_val) || (cvm_is_obj(slots_val) && cvm_as_obj(slots_val)->kind == CVM_OBJ_STRING)) {
        count = 1;
        names = (CvmValue *)malloc(sizeof(CvmValue));
        if (!names) abort();
        cvm_incref(slots_val);
        names[0] = slots_val;
    } else if (cvm_is_obj(slots_val) && cvm_as_obj(slots_val)->kind == CVM_OBJ_TUPLE) {
        CvmTuple *tup = (CvmTuple *)cvm_as_obj(slots_val);
        count = tup->len;
        if (count > 0) {
            names = (CvmValue *)malloc((size_t)count * sizeof(CvmValue));
            if (!names) abort();
            for (uint32_t i = 0; i < count; i++) {
                cvm_incref(tup->items[i]);
                names[i] = tup->items[i];
            }
        }
    } else if (cvm_is_obj(slots_val) && cvm_as_obj(slots_val)->kind == CVM_OBJ_LIST) {
        CvmList *lst = (CvmList *)cvm_as_obj(slots_val);
        count = lst->len;
        if (count > 0) {
            names = (CvmValue *)malloc((size_t)count * sizeof(CvmValue));
            if (!names) abort();
            for (uint32_t i = 0; i < count; i++) {
                cvm_incref(lst->items[i]);
                names[i] = lst->items[i];
            }
        }
    } else if (cvm_is_obj(slots_val) && cvm_as_obj(slots_val)->kind == CVM_OBJ_DICT) {
        /* PEP 681/3.15 allows a mapping of slot names to docstrings. */
        CvmDict *d = (CvmDict *)cvm_as_obj(slots_val);
        uint32_t n = cvm_dict_nentries(d);
        count = n;
        if (count > 0) {
            names = (CvmValue *)malloc((size_t)count * sizeof(CvmValue));
            if (!names) abort();
            uint32_t out = 0;
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                if (cvm_dict_entry_at_idx(d, i, &k, &v)) {
                    cvm_incref(k);
                    names[out++] = k;
                }
            }
            count = out;
        }
    } else {
        cvm_set_exception(vm, "TypeError", "__slots__ must be a string or sequence of strings");
        return false;
    }

    for (uint32_t i = 0; i < count; i++) {
        CvmValue mangled = mangle_slot_name(vm, t, names[i]);
        if (mangled != names[i]) {
            cvm_decref(vm, names[i]);
            names[i] = mangled;
        }
    }
    uint32_t own_count = count;
    CvmMemberDescr **created_descs = NULL;
    if (own_count > 0) {
        created_descs = (CvmMemberDescr **)calloc((size_t)own_count, sizeof(CvmMemberDescr *));
        if (created_descs == NULL) abort();
    }
    for (uint32_t i = 0; i < count; i++) {
        char stmp[8];
        const char *sp = NULL;
        uint32_t sl = 0;
        if (!cvm_str_view(names[i], stmp, &sp, &sl)) continue;
        if (sl == 8 && memcmp(sp, "__dict__", 8) == 0) {
            continue;
        }
        CvmValue existing = CVM_UNBOUND;
        if (t->dict != NULL && cvm_dict_get_str(t->dict, names[i], &existing)) continue;
        CvmMemberDescr *md = cvm_member_descr_new(vm, names[i], t);
        created_descs[i] = md;
        CvmValue mdv = cvm_from_obj(md);
        if (t->dict == NULL) t->dict = cvm_dict_new(vm, 8);
        cvm_dict_set(vm, t->dict, names[i], mdv);
        cvm_decref(vm, mdv);
    }

    /* Collect inherited slots from MRO bases (e.g., KeysView(__slots__=()) inheriting MappingView._mapping). */
    uint16_t inherited = 0;
    bool has_dict_slot = false;
    for (uint32_t i = 0; i < count; i++) {
        if (val_eq_cstr(names[i], "__dict__")) has_dict_slot = true;
    }
    if (t->mro != NULL) {
        for (uint32_t m = 1; m < t->mro->len; m++) {
            CvmValue mv = t->mro->items[m];
            if (!cvm_is_obj(mv) || cvm_as_obj(mv)->kind != CVM_OBJ_TYPE) continue;
            const CvmType *base = (const CvmType *)cvm_as_obj(mv);
            if (base != vm->type_object &&
                (((base->tp_flags & CVM_TPFLAG_HEAPTYPE) != 0 && (base->tp_flags & CVM_TPFLAG_HAS_SLOTS) == 0) ||
                 (base->tp_flags & CVM_TPFLAG_IS_EXC) != 0 ||
                 base == vm->type_generic_alias)) {
                has_dict_slot = true;
            }
            if ((base->tp_flags & CVM_TPFLAG_HAS_SLOTS) != 0 && base->num_fixed_slots > 0) {
                inherited = (uint16_t)(inherited + base->num_fixed_slots);
            }
        }
    }
    if (inherited > 0) {
        uint16_t total = (uint16_t)(inherited + count);
        CvmValue *merged = (CvmValue *)malloc((size_t)total * sizeof(CvmValue));
        if (!merged) abort();
        uint16_t pos = 0;
        for (uint32_t m = 1; m < t->mro->len; m++) {
            CvmValue mv = t->mro->items[m];
            if (!cvm_is_obj(mv) || cvm_as_obj(mv)->kind != CVM_OBJ_TYPE) continue;
            const CvmType *base = (const CvmType *)cvm_as_obj(mv);
            if ((base->tp_flags & CVM_TPFLAG_HAS_SLOTS) != 0) {
                for (uint16_t k = 0; k < base->num_fixed_slots; k++) {
                    cvm_incref(base->slot_names[k]);
                    merged[pos++] = base->slot_names[k];
                }
            }
        }
        for (uint32_t i = 0; i < count; i++) {
            merged[pos++] = names[i];
        }
        free(names);
        names = merged;
        count = pos;
    }

    if (!has_dict_slot) {
        t->tp_flags |= CVM_TPFLAG_HAS_SLOTS;
    }
    t->num_fixed_slots = count;
    t->slot_names = names;
    for (uint32_t i = 0; i < own_count; i++) {
        CvmMemberDescr *md = created_descs[i];
        if (md == NULL) continue;
        md->slot_idx = 0xFFFFU;
        {
            char ctmp[8];
            const char *cp = NULL;
            uint32_t cl = 0;
            /* `__class__` keeps its generic class-assignment semantics. */
            if (cvm_str_view(md->name, ctmp, &cp, &cl) &&
                cl == 9 && memcmp(cp, "__class__", 9) == 0) continue;
        }
        for (uint32_t j = 0; j < count; j++) {
            if (slot_name_equal(md->name, names[j])) {
                md->slot_idx = (uint16_t)j;
                break;
            }
        }
    }
    free(created_descs);
    return true;
}

CvmType *cvm_type_new(CvmVM *vm, CvmValue name, CvmTuple *bases, CvmDict *dict,
                      CvmType *metaclass, uint32_t tp_flags) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmType);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;

    CvmType *t = (CvmType *)cvm_gc_to_obj(gc);
    memset(t, 0, sizeof(*t));
    cvm_hdr_init(&t->hdr, CVM_OBJ_TYPE, 0, cls, 0);

    t->name = name;
    cvm_incref(name);
    t->qualname = name;
    cvm_incref(name);

    t->metaclass = (metaclass != NULL) ? metaclass : vm->type_type;
    if (t->metaclass != NULL) {
        cvm_incref(cvm_from_obj(t->metaclass));
    }

    if (bases != NULL) {
        t->bases = bases;
        cvm_incref(cvm_from_obj(bases));
        if (t->bases->len > 0 && cvm_is_obj(t->bases->items[0]) &&
            cvm_as_obj(t->bases->items[0])->kind == CVM_OBJ_TYPE) {
            t->base = (CvmType *)cvm_as_obj(t->bases->items[0]);
            cvm_incref(cvm_from_obj(t->base));
        }
    } else if (vm->type_object != NULL) {
        t->bases = cvm_tuple_new(vm, 1);
        cvm_incref(cvm_from_obj(vm->type_object));
        t->bases->items[0] = cvm_from_obj(vm->type_object);
        t->base = vm->type_object;
        cvm_incref(cvm_from_obj(t->base));
    }

    if (dict != NULL) {
        t->dict = dict;
        cvm_incref(cvm_from_obj(dict));
        /* CPython keeps __qualname__ in the type object, not in __dict__. */
        CvmValue kqn = make_cstr(vm, "__qualname__");
        CvmValue qv = CVM_UNBOUND;
        if (cvm_dict_get(t->dict, kqn, &qv) && qv != CVM_UNBOUND) {
            cvm_incref(qv);
            cvm_decref(vm, t->qualname);
            t->qualname = qv;
            cvm_dict_del(vm, t->dict, kqn);
        }
        cvm_decref(vm, kqn);
        /* CPython: plain function __new__ in class namespace is implicitly
         * wrapped in a staticmethod during class creation. */
        CvmValue knew = make_cstr(vm, "__new__");
        CvmValue nf = CVM_UNBOUND;
        if (cvm_dict_get(t->dict, knew, &nf) && cvm_is_obj(nf) &&
            cvm_as_obj(nf)->kind == CVM_OBJ_FUNC) {
            CvmStaticMethod *sm = cvm_staticmethod_new(vm, nf);
            cvm_dict_set(vm, t->dict, knew, cvm_from_obj(sm));
            cvm_decref(vm, cvm_from_obj(sm));
        }
        cvm_decref(vm, knew);
        /* PEP 649: expose compiler-emitted __annotate_func__ as __annotate__ in cls.__dict__ */
        CvmValue kaf = make_cstr(vm, "__annotate_func__");
        CvmValue af = CVM_UNBOUND;
        if (cvm_dict_get(t->dict, kaf, &af) && af != CVM_UNBOUND) {
            CvmValue ka = make_cstr(vm, "__annotate__");
            CvmValue existing = CVM_UNBOUND;
            if (!cvm_dict_get(t->dict, ka, &existing)) {
                cvm_dict_set(vm, t->dict, ka, af);
            }
            cvm_decref(vm, ka);
        }
        cvm_decref(vm, kaf);
    } else {
        t->dict = cvm_dict_new(vm, 8);
    }

    t->root_shape = cvm_shape_new_root(vm, t);
    t->tp_flags = tp_flags | CVM_TPFLAG_DEFAULT_GETATTR;
    t->type_version = ++vm->next_type_version;

    cvm_gc_track(vm, &t->hdr);

    if (!cvm_type_compute_mro(vm, t)) {
        cvm_decref(vm, cvm_from_obj(t));
        return NULL;
    }

    /* Inherit CVM_TPFLAG_IS_EXC if any base is an exception type. */
    if (t->bases != NULL) {
        for (uint32_t i = 0; i < t->bases->len; i++) {
            CvmValue bv = t->bases->items[i];
            if (!cvm_is_obj(bv) || cvm_as_obj(bv)->kind != CVM_OBJ_TYPE) continue;
            CvmType *b = (CvmType *)cvm_as_obj(bv);
            if ((b->tp_flags & CVM_TPFLAG_IS_EXC) != 0) {
                t->tp_flags |= CVM_TPFLAG_IS_EXC;
            }
            type_register_subclass(b, t);
        }
    }

    /* Heap types inheriting typing.Generic/Protocol get a native
     * __class_getitem__ so subscripting produces a CVM GenericAlias
     * whose __origin__ is this exact type (the Go proxy Generic
     * classmethod would wrap the origin as an opaque callback). */
    if (t->bases != NULL && (tp_flags & CVM_TPFLAG_HEAPTYPE) != 0) {
        bool want_cgi = false;
        for (uint32_t i = 0; i < t->bases->len && !want_cgi; i++) {
            CvmValue bv = t->bases->items[i];
            if (!cvm_is_obj(bv) || cvm_as_obj(bv)->kind != CVM_OBJ_GO_PROXY) continue;
            char nmbuf[32], modbuf[32];
            if (cvm_go_proxy_shadow_meta(vm, bv, nmbuf, sizeof(nmbuf), modbuf, sizeof(modbuf))) {
                bool isname = (strcmp(nmbuf, "Generic") == 0 || strcmp(nmbuf, "Protocol") == 0);
                if (isname && strcmp(modbuf, "typing") == 0) {
                    want_cgi = true;
                }
                continue;
            }
            CvmValue kn = make_cstr(vm, "__name__");
            CvmValue nv = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(bv), kn);
            cvm_decref(vm, kn);
            if (nv == CVM_UNBOUND) {
                cvm_clear_exception(vm);
                continue;
            }
            char tmp[8];
            const char *p = NULL;
            uint32_t l = 0;
            bool isname = cvm_str_view(nv, tmp, &p, &l) &&
                          ((l == 7 && memcmp(p, "Generic", 7) == 0) ||
                           (l == 8 && memcmp(p, "Protocol", 8) == 0));
            cvm_decref(vm, nv);
            if (!isname) continue;
            CvmValue km = make_cstr(vm, "__module__");
            CvmValue mv = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(bv), km);
            cvm_decref(vm, km);
            if (mv == CVM_UNBOUND) {
                cvm_clear_exception(vm);
                continue;
            }
            bool ismod = cvm_str_view(mv, tmp, &p, &l) && l == 6 && memcmp(p, "typing", 6) == 0;
            cvm_decref(vm, mv);
            want_cgi = ismod;
        }
        if (want_cgi) {
            CvmValue k = make_cstr(vm, "__class_getitem__");
            CvmValue existing = CVM_UNBOUND;
            if (!cvm_dict_get(t->dict, k, &existing)) {
                CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, builtin_generic_class_getitem, k);
                CvmClassMethod *cm = cvm_classmethod_new(vm, cvm_from_obj(bf));
                cvm_dict_set(vm, t->dict, k, cvm_from_obj(cm));
                cvm_decref(vm, cvm_from_obj(cm));
                cvm_decref(vm, cvm_from_obj(bf));
            }
            cvm_decref(vm, k);
        }
    }

    /* Check for __slots__ in dict. */
    CvmValue slots_val = CVM_UNBOUND;
    bool has_slots_decl = dict_get_cstr(vm, t->dict, "__slots__", &slots_val);
    if (has_slots_decl) {
        if (!init_type_slots(vm, t, slots_val)) {
            cvm_decref(vm, cvm_from_obj(t));
            return NULL;
        }
    } else if ((tp_flags & CVM_TPFLAG_HEAPTYPE) != 0 && t->dict != NULL) {
        CvmValue existing = CVM_UNBOUND;
        if (vm->type_type == NULL || !cvm_type_is_subclass(t, vm->type_type)) {
            CvmValue kd = cvm_string_new(vm, "__dict__", 8);
            if (!cvm_dict_get(t->dict, kd, &existing)) {
                CvmMemberDescr *md = cvm_member_descr_new(vm, kd, t);
                cvm_dict_set(vm, t->dict, kd, cvm_from_obj(md));
                cvm_decref(vm, cvm_from_obj(md));
            }
            cvm_decref(vm, kd);
        }
        CvmValue kw = cvm_string_new(vm, "__weakref__", 11);
        existing = CVM_UNBOUND;
        if (!cvm_dict_get(t->dict, kw, &existing)) {
            CvmMemberDescr *md = cvm_member_descr_new(vm, kw, t);
            cvm_dict_set(vm, t->dict, kw, cvm_from_obj(md));
            cvm_decref(vm, cvm_from_obj(md));
        }
        cvm_decref(vm, kw);
    }

    type_refresh_flags(vm, t);
    return t;
}

bool cvm_type_is_subclass(const CvmType *sub, const CvmType *base) {
    if (sub == NULL || base == NULL) return false;
    if (sub == base) return true;
    if (sub->mro != NULL) {
        uint32_t n = sub->mro->len;
        for (uint32_t i = 0; i < n; i++) {
            if (cvm_as_obj(sub->mro->items[i]) == &base->hdr) {
                return true;
            }
        }
    }
    return false;
}

CvmType *cvm_val_type(CvmVM *vm, CvmValue v) {
    if (cvm_is_smi(v)) return vm->type_int;
    if (cvm_is_sstr(v)) return vm->type_str;
    if (cvm_is_imm(v)) {
        if (v == CVM_TRUE || v == CVM_FALSE) return vm->type_bool;
        return vm->type_none;
    }
    const CvmObjHeader *h = cvm_as_obj(v);
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_INT64:
    case CVM_OBJ_BIGINT:    return vm->type_int;
    case CVM_OBJ_FLOAT:     return vm->type_float;
    case CVM_OBJ_STRING:    return vm->type_str;
    case CVM_OBJ_BYTES:     return vm->type_bytes;
    case CVM_OBJ_BYTEARRAY: return vm->type_bytearray;
    case CVM_OBJ_MEMORYVIEW: return vm->type_memoryview;
    case CVM_OBJ_TUPLE:     return vm->type_tuple;
    case CVM_OBJ_LIST:      return vm->type_list;
    case CVM_OBJ_DICT:      return vm->type_dict;
    case CVM_OBJ_DICT_VIEW: {
        const CvmDictView *dv = (const CvmDictView *)h;
        if (dv->hdr.aux == CVM_DICT_VIEW_VALUES) return vm->type_dict_values;
        if (dv->hdr.aux == CVM_DICT_VIEW_ITEMS) return vm->type_dict_items;
        return vm->type_dict_keys;
    }
    case CVM_OBJ_SET:       return vm->type_set;
    case CVM_OBJ_FROZENSET: return vm->type_frozenset;
    case CVM_OBJ_RANGE:     return vm->type_range;
    case CVM_OBJ_SRE_PATTERN:  return (vm->type_sre_pattern != NULL) ? vm->type_sre_pattern : vm->type_object;
    case CVM_OBJ_SRE_MATCH:    return (vm->type_sre_match != NULL) ? vm->type_sre_match : vm->type_object;
    case CVM_OBJ_SRE_SCANNER:  return (vm->type_sre_scanner != NULL) ? vm->type_sre_scanner : vm->type_object;
    case CVM_OBJ_JSON_SCANNER: return (vm->type_json_scanner != NULL) ? vm->type_json_scanner : vm->type_object;
    case CVM_OBJ_JSON_ENCODER: return (vm->type_json_encoder != NULL) ? vm->type_json_encoder : vm->type_object;
    case CVM_OBJ_PARTIAL: {
        CvmType *pt = ((const CvmPartial *)h)->type;
        return (pt != NULL) ? pt : ((vm->type_partial != NULL) ? vm->type_partial : vm->type_object);
    }
    case CVM_OBJ_WEAKREF: {
        const CvmWeakRef *wr = (const CvmWeakRef *)h;
        if (wr->is_proxy) {
            return (vm->type_weakref_proxy != NULL) ? vm->type_weakref_proxy : vm->type_object;
        }
        if (wr->sub_type != NULL) return wr->sub_type;
        return (vm->type_weakref_ref != NULL) ? vm->type_weakref_ref : vm->type_object;
    }
    case CVM_OBJ_LAZY_IMPORT:
        return (vm->type_lazy_import != NULL) ? vm->type_lazy_import : vm->type_object;
    case CVM_OBJ_ASYNCGEN_STEP:
        return (vm->type_coroutine != NULL) ? vm->type_coroutine : vm->type_object;
    case CVM_OBJ_LRU_CACHE: return (vm->type_lru_cache != NULL) ? vm->type_lru_cache : vm->type_object;
    case CVM_OBJ_SLICE:     return vm->type_slice;
    case CVM_OBJ_ITER:      return vm->type_iter;
    case CVM_OBJ_MODULE:    return vm->type_module;
    case CVM_OBJ_FUNC:      return vm->type_function;
    case CVM_OBJ_BUILTIN_FN:
        return (vm->type_builtin_function != NULL) ? vm->type_builtin_function : vm->type_object;
    case CVM_OBJ_METHOD_DESCR:
        return (vm->type_method_descriptor != NULL) ? vm->type_method_descriptor : vm->type_object;
    case CVM_OBJ_BOUND_METHOD: {
        /* Bound builtin methods report as builtin_function_or_method
         * (types.BuiltinFunctionType), matching CPython; bound Python
         * methods remain type 'method'. */
        const CvmBoundMethod *bm = (const CvmBoundMethod *)h;
        if (vm->type_builtin_function != NULL && cvm_is_obj(bm->func)) {
            uint8_t fk = cvm_as_obj(bm->func)->kind;
            if (fk == CVM_OBJ_BUILTIN_FN || fk == CVM_OBJ_METHOD_DESCR) {
                return vm->type_builtin_function;
            }
        }
        return vm->type_bound_method;
    }
    case CVM_OBJ_CELL:      return vm->type_cell;
    case CVM_OBJ_MAPPINGPROXY: return (vm->type_mappingproxy != NULL) ? vm->type_mappingproxy : vm->type_object;
    case CVM_OBJ_DEQUE:       return (vm->type_deque != NULL) ? vm->type_deque : vm->type_object;
    case CVM_OBJ_STRINGIO:    return (vm->type_stringio != NULL) ? vm->type_stringio : vm->type_object;
    case CVM_OBJ_BYTESIO:     return (vm->type_bytesio != NULL) ? vm->type_bytesio : vm->type_object;
    case CVM_OBJ_GEN:       return vm->type_generator;
    case CVM_OBJ_COROUTINE: return vm->type_coroutine;
    case CVM_OBJ_ASYNC_GEN: return vm->type_async_gen;
    case CVM_OBJ_PROPERTY:  return vm->type_property;
    case CVM_OBJ_MEMBER_DESCR: return (vm->type_member_descriptor != NULL) ? vm->type_member_descriptor : vm->type_object;
    case CVM_OBJ_STATICMETHOD: return vm->type_staticmethod;
    case CVM_OBJ_CLASSMETHOD:  return vm->type_classmethod;
    case CVM_OBJ_EXC:       return ((const CvmException *)h)->exc_type;
    case CVM_OBJ_TRACEBACK: return vm->type_traceback;
    case CVM_OBJ_FRAME:     return (vm->type_frame != NULL) ? vm->type_frame : vm->type_object;
    case CVM_OBJ_CODE:      return (vm->type_code != NULL) ? vm->type_code : vm->type_object;
    case CVM_OBJ_SUPER:     return (vm->type_super != NULL) ? vm->type_super : vm->type_object;
    case CVM_OBJ_INSTANCE:  return ((const CvmInstance *)h)->type;
    case CVM_OBJ_TYPE: {
        const CvmType *t = (const CvmType *)h;
        return (t->metaclass != NULL) ? t->metaclass : vm->type_type;
    }
    default:               return vm->type_object;
    }
}

static inline uint64_t mro_name_hash(CvmValue name, const char **out_ptr, uint32_t *out_len, uint8_t *out_sstr) {
    if (cvm_is_sstr(name)) {
        *out_ptr = NULL;
        *out_len = (uint32_t)cvm_sstr_len(name);
        *out_sstr = 1;
        return (uint64_t)name * 0x9E3779B97F4A7C15ULL;
    }
    if (cvm_is_obj(name) && cvm_as_obj(name)->kind == CVM_OBJ_STRING) {
        const CvmString *s = (const CvmString *)cvm_as_obj(name);
        if (s->len <= CVM_MRO_CACHE_KEY_MAX) {
            *out_ptr = s->data;
            *out_len = s->len;
            *out_sstr = 0;
            return (uint64_t)s->hash;
        }
    }
    return 0ULL;
}

void cvm_mro_cache_destroy(CvmVM *vm) {
    CvmMroCacheEntry *cache = vm->mro_cache;
    if (cache == NULL) return;
    vm->mro_cache = NULL;
    free(cache);
}

__attribute__((noinline)) CvmValue cvm_type_lookup_mro(const CvmType *t, CvmValue name) {
    if (t == NULL || t->mro == NULL) return CVM_UNBOUND;
    uint32_t n = t->mro->len;
    for (uint32_t i = 0; i < n; i++) {
        const CvmType *c = (const CvmType *)cvm_as_obj(t->mro->items[i]);
        if (c->dict != NULL) {
            CvmValue found = CVM_UNBOUND;
            if (cvm_dict_get_str(c->dict, name, &found)) {
                return found;
            }
        }
    }
    return CVM_UNBOUND;
}

__attribute__((noinline)) CvmValue cvm_type_lookup_mro_vm(CvmVM *vm, const CvmType *t, CvmValue name) {
    if (t == NULL || t->mro == NULL) return CVM_UNBOUND;
    if (vm == NULL || vm->destroying || t->type_version == 0) {
        return cvm_type_lookup_mro(t, name);
    }
    const char *kptr = NULL;
    uint32_t klen = 0;
    uint8_t is_sstr = 0;
    uint64_t nh = mro_name_hash(name, &kptr, &klen, &is_sstr);
    if (nh != 0ULL) {
        CvmMroCacheEntry *cache = vm->mro_cache;
        if (cache == NULL) {
            cache = (CvmMroCacheEntry *)calloc(CVM_MRO_CACHE_SIZE, sizeof(CvmMroCacheEntry));
            if (cache == NULL) return cvm_type_lookup_mro(t, name);
            vm->mro_cache = cache;
        }
        uint32_t idx = (uint32_t)((t->type_version * 0x9E3779B97F4A7C15ULL) ^
                                  (nh * 0xBF58476D1CE4E5B9ULL)) & (CVM_MRO_CACHE_SIZE - 1U);
        CvmMroCacheEntry *e = &cache[idx];
        if (e->type_ver == t->type_version && e->name_hash == nh && e->is_sstr == is_sstr && e->key_len == (uint8_t)klen) {
            if (is_sstr) {
                CvmValue stored;
                memcpy(&stored, e->key, sizeof(CvmValue));
                if (stored == name) return e->result;
            } else if (klen == 0 || memcmp(e->key, kptr, klen) == 0) {
                return e->result;
            }
        }
        CvmValue found = cvm_type_lookup_mro(t, name);
        e->type_ver = t->type_version;
        e->name_hash = nh;
        e->result = found;
        e->is_sstr = is_sstr;
        e->key_len = (uint8_t)klen;
        if (is_sstr) {
            memcpy(e->key, &name, sizeof(CvmValue));
        } else if (klen > 0) {
            memcpy(e->key, kptr, klen);
        }
        return found;
    }
    return cvm_type_lookup_mro(t, name);
}

static CvmValue lookup_mro_cstr(CvmVM *vm, const CvmType *t, const char *name) {
    CvmValue k = make_cstr(vm, name);
    CvmValue v = cvm_type_lookup_mro_vm(vm, t, k);
    cvm_decref(vm, k);
    return v;
}

/* --- Descriptor protocol helpers --- */

static bool is_data_descriptor(CvmVM *vm, CvmValue d) {
    if (!cvm_is_obj(d)) return false;
    CvmObjKind k = (CvmObjKind)cvm_as_obj(d)->kind;
    if (k == CVM_OBJ_PROPERTY || k == CVM_OBJ_MEMBER_DESCR) return true;
    if (k == CVM_OBJ_INSTANCE) {
        CvmType *dt = ((CvmInstance *)cvm_as_obj(d))->type;
        if (lookup_mro_cstr(vm, dt, "__set__") != CVM_UNBOUND ||
            lookup_mro_cstr(vm, dt, "__delete__") != CVM_UNBOUND) {
            return true;
        }
    }
    return false;
}

bool cvm_member_descr_get_slot(const CvmInstance *inst, const CvmMemberDescr *m,
                               CvmValue *out_val, uint16_t *out_slot_idx) {
    CvmType *it = inst->type;
    if ((it->tp_flags & CVM_TPFLAG_HAS_SLOTS) != 0 &&
        m->owner == it && m->slot_idx != 0xFFFFU && m->slot_idx < inst->slot_cap) {
        CvmValue v = inst->slots[m->slot_idx];
        if (v != CVM_UNBOUND) {
            *out_val = v;
            if (out_slot_idx != NULL) *out_slot_idx = m->slot_idx;
            return true;
        }
    }
    return cvm_instance_get_slot(inst, m->name, out_val, out_slot_idx);
}

bool cvm_member_descr_set_slot(CvmVM *vm, CvmInstance *inst, const CvmMemberDescr *m,
                               CvmValue val, uint16_t *out_slot_idx,
                               CvmShape **out_next_shape) {
    CvmType *it = inst->type;
    if ((it->tp_flags & CVM_TPFLAG_HAS_SLOTS) != 0 &&
        m->owner == it && m->slot_idx != 0xFFFFU && m->slot_idx < inst->slot_cap) {
        CvmValue old = inst->slots[m->slot_idx];
        cvm_incref(val);
        inst->slots[m->slot_idx] = val;
        if (old != CVM_UNBOUND) cvm_decref(vm, old);
        if (out_slot_idx != NULL) *out_slot_idx = m->slot_idx;
        if (out_next_shape != NULL) *out_next_shape = inst->shape;
        return true;
    }
    return cvm_instance_set_slot(vm, inst, m->name, val, out_slot_idx, out_next_shape);
}

bool cvm_member_descr_del_slot(CvmVM *vm, CvmInstance *inst, const CvmMemberDescr *m) {
    CvmType *it = inst->type;
    if ((it->tp_flags & CVM_TPFLAG_HAS_SLOTS) != 0 &&
        m->owner == it && m->slot_idx != 0xFFFFU && m->slot_idx < inst->slot_cap) {
        CvmValue old = inst->slots[m->slot_idx];
        if (old == CVM_UNBOUND) return false;
        inst->slots[m->slot_idx] = CVM_UNBOUND;
        cvm_decref(vm, old);
        return true;
    }
    return cvm_instance_del_slot(vm, inst, m->name);
}

CVM_PRESERVE_MOST static bool member_descr_get_dict(CvmVM *vm, CvmValue obj, CvmValue *out) {
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(obj);
    CvmDict *d = cvm_instance_get_dict(vm, inst);
    if (d != NULL) {
        cvm_incref(cvm_from_obj(d));
        *out = cvm_from_obj(d);
        return true;
    }
    return false;
}

CVM_PRESERVE_MOST static CvmValue member_descr_get_miss_or_dict(CvmVM *vm, const CvmMemberDescr *m, CvmValue obj) {
    CvmValue out = CVM_UNBOUND;
    if (val_eq_cstr(m->name, "__dict__") && member_descr_get_dict(vm, obj, &out)) {
        return out;
    }
    char ntmp[8], mtmp[8];
    const char *np = NULL, *mp = NULL;
    uint32_t nl = 0, ml = 0;
    CvmType *it = ((const CvmInstance *)cvm_as_obj(obj))->type;
    if (it != NULL && cvm_str_view(it->name, ntmp, &np, &nl)) {
        cvm_str_view(m->name, mtmp, &mp, &ml);
        if (mp != NULL) {
            cvm_set_missing_slot_exc(vm, it, m->name);
        } else {
            cvm_set_exception(vm, "AttributeError", "object has no such attribute");
        }
    } else {
        cvm_set_exception(vm, "AttributeError", "object has no such attribute");
    }
    return CVM_UNBOUND;
}

CVM_PRESERVE_MOST static bool member_descr_set_dict(CvmVM *vm, CvmInstance *inst, CvmValue val) {
    if (!cvm_is_obj(val) || cvm_as_obj(val)->kind != CVM_OBJ_DICT) {
        cvm_set_exception(vm, "TypeError", "__dict__ must be set to a dictionary");
        return false;
    }
    if (inst->dict != NULL) {
        cvm_decref(vm, cvm_from_obj(inst->dict));
    }
    cvm_incref(val);
    inst->dict = (CvmDict *)cvm_as_obj(val);
    inst->hdr.aux = 0;
    return true;
}

static __attribute__((always_inline)) inline bool descr_get(CvmVM *vm, CvmValue descr, CvmValue obj, CvmType *obj_type, CvmValue *out) {
    if (!cvm_is_obj(descr)) return false;
    CvmObjHeader *h = cvm_as_obj(descr);
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_FUNC:
    case CVM_OBJ_PARTIAL:
    case CVM_OBJ_LRU_CACHE:
        if (obj == CVM_UNBOUND) {
            cvm_incref(descr);
            *out = descr;
        } else {
            *out = cvm_from_obj(cvm_bound_method_new(vm, descr, obj));
        }
        return true;
    case CVM_OBJ_METHOD_DESCR:
        if (obj == CVM_UNBOUND) {
            cvm_incref(descr);
            *out = descr;
        } else {
            *out = cvm_from_obj(cvm_bound_method_new(vm, descr, obj));
        }
        return true;
    case CVM_OBJ_STATICMETHOD: {
        CvmStaticMethod *sm = (CvmStaticMethod *)h;
        cvm_incref(sm->callable);
        *out = sm->callable;
        return true;
    }
    case CVM_OBJ_CLASSMETHOD: {
        CvmClassMethod *cm = (CvmClassMethod *)h;
        CvmValue owner = (obj_type != NULL) ? cvm_from_obj(obj_type) : cvm_from_obj(cvm_val_type(vm, obj));
        *out = cvm_from_obj(cvm_bound_method_new(vm, cm->callable, owner));
        return true;
    }
    case CVM_OBJ_PROPERTY: {
        CvmProperty *p = (CvmProperty *)h;
        if (obj == CVM_UNBOUND) {
            cvm_incref(descr);
            *out = descr;
            return true;
        }
        if (p->fget == CVM_NONE || p->fget == CVM_UNBOUND) {
            cvm_set_exception(vm, "AttributeError", "unreadable attribute");
            *out = CVM_UNBOUND;
            return true;
        }
        CvmValue args[1] = { obj };
        *out = cvm_call_value(vm, p->fget, args, 1, NULL);
        return true;
    }
    case CVM_OBJ_MEMBER_DESCR: {
        CvmMemberDescr *m = (CvmMemberDescr *)h;
        if (obj == CVM_UNBOUND) {
            cvm_incref(descr);
            *out = descr;
            return true;
        }
        if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE) {
            CvmValue sv = CVM_UNBOUND;
            if (cvm_member_descr_get_slot((const CvmInstance *)cvm_as_obj(obj), m, &sv, NULL)) {
                cvm_incref(sv);
                *out = sv;
                return true;
            }
            *out = member_descr_get_miss_or_dict(vm, m, obj);
            return true;
        }
        cvm_set_exception(vm, "TypeError", "descriptor requires an instance");
        *out = CVM_UNBOUND;
        return true;
    }
    case CVM_OBJ_INSTANCE: {
        CvmType *dt = ((CvmInstance *)h)->type;
        CvmValue get_fn = lookup_mro_cstr(vm, dt, "__get__");
        if (get_fn != CVM_UNBOUND) {
            CvmValue inst_arg = (obj == CVM_UNBOUND) ? CVM_NONE : obj;
            CvmValue owner_arg = (obj_type != NULL) ? cvm_from_obj(obj_type) : CVM_NONE;
            CvmValue args[3] = { descr, inst_arg, owner_arg };
            *out = cvm_call_value(vm, get_fn, args, 3, NULL);
            return true;
        }
        return false;
    }
    case CVM_OBJ_GO_PROXY: {
        if ((((CvmGoProxy *)h)->proxy_flags & CVM_PROXY_FLAG_BOUND_METHOD) != 0) {
            return false;
        }
        CvmValue k_get = make_cstr(vm, "__get__");
        CvmValue get_fn = cvm_proxy_getattr(vm, (CvmGoProxy *)h, k_get);
        cvm_decref(vm, k_get);
        if (get_fn != CVM_UNBOUND) {
            CvmValue inst_arg = (obj == CVM_UNBOUND) ? CVM_NONE : obj;
            CvmValue owner_arg = (obj_type != NULL) ? cvm_from_obj(obj_type) : CVM_NONE;
            CvmValue args[2] = { inst_arg, owner_arg };
            *out = cvm_call_value(vm, get_fn, args, 2, NULL);
            cvm_decref(vm, get_fn);
            return true;
        }
        cvm_clear_exception(vm);
        /* Go module funcs (NoBind) have no __get__: accessed via an
         * instance they must be returned unbound (CPython module-level
         * builtin semantics, e.g. logging.Formatter.converter =
         * time.localtime). Manual binding is only for class-level access
         * (PathFinder.find_distributions), where obj is a type. */
        {
            bool bindable = false;
            if (obj != CVM_UNBOUND && cvm_is_obj(obj) &&
                cvm_as_obj(obj)->kind == CVM_OBJ_TYPE) {
                bindable = true;
            }
            if (bindable) {
                *out = cvm_from_obj(cvm_bound_method_new(vm, descr, obj));
                return true;
            }
        }
        return false;
    }
    default:
        return false;
    }
}

__attribute__((noinline))
CVM_COLD_HELPER static bool cvm_instance_assign_class(CvmVM *vm, CvmInstance *inst, CvmValue val) {
    if (!cvm_is_obj(val) || cvm_as_obj(val)->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "__class__ must be set to a class");
        return false;
    }
    CvmType *old_tp = inst->type;
    CvmType *new_tp = (CvmType *)cvm_as_obj(val);
    if ((old_tp->tp_flags & CVM_TPFLAG_HEAPTYPE) == 0 ||
        (new_tp->tp_flags & CVM_TPFLAG_HEAPTYPE) == 0) {
        cvm_set_exception(vm, "TypeError",
                          "__class__ assignment only supported for mutable types or ModuleType subclasses");
        return false;
    }
    bool old_slots = (old_tp->tp_flags & CVM_TPFLAG_HAS_SLOTS) != 0;
    bool new_slots = (new_tp->tp_flags & CVM_TPFLAG_HAS_SLOTS) != 0;
    bool layout_ok = (old_slots == new_slots) &&
                     (!old_slots || old_tp->num_fixed_slots == new_tp->num_fixed_slots);
    if (layout_ok && old_slots) {
        for (uint16_t i = 0; i < old_tp->num_fixed_slots; i++) {
            if (old_tp->slot_names[i] != new_tp->slot_names[i]) {
                layout_ok = false;
                break;
            }
        }
    }
    if (layout_ok) {
        CvmValue ob = inst->base_val;
        if (ob != CVM_UNBOUND && cvm_is_obj(ob)) {
            uint8_t ok = cvm_as_obj(ob)->kind;
            if (ok == CVM_OBJ_DICT) {
                layout_ok = cvm_type_is_subclass(new_tp, vm->type_dict);
            } else if (ok == CVM_OBJ_LIST) {
                layout_ok = cvm_type_is_subclass(new_tp, vm->type_list);
            }
        }
    }
    if (!layout_ok) {
        char ntmp[8];
        const char *np = "object";
        uint32_t nl = 6;
        cvm_str_view(new_tp->name, ntmp, &np, &nl);
        char otmp[8];
        const char *op = "object";
        uint32_t ol = 6;
        cvm_str_view(old_tp->name, otmp, &op, &ol);
        char msg[160];
        snprintf(msg, sizeof(msg), "__class__ assignment: '%.*s' object layout differs from '%.*s'",
                 (int)(nl < 60 ? nl : 60), np, (int)(ol < 60 ? ol : 60), op);
        cvm_set_exception(vm, "TypeError", msg);
        return false;
    }
    cvm_incref(val);
    cvm_decref(vm, cvm_from_obj(inst->type));
    inst->type = new_tp;
    if (new_slots && new_tp->root_shape != NULL) {
        cvm_incref(cvm_from_obj(new_tp->root_shape));
        if (inst->shape != NULL) cvm_decref(vm, cvm_from_obj(inst->shape));
        inst->shape = new_tp->root_shape;
        inst->hdr.aux = new_tp->root_shape->shape_id;
    }
    return true;
}

CvmValue cvm_call_type_dunder(CvmVM *vm, CvmValue obj, CvmValue fn,
                              const CvmValue *extra_args, uint32_t extra_argc) {
    if (cvm_is_obj(fn)) {
        CvmObjKind k = (CvmObjKind)cvm_as_obj(fn)->kind;
        if (k == CVM_OBJ_FUNC || k == CVM_OBJ_BUILTIN_FN || k == CVM_OBJ_METHOD_DESCR) {
            CvmValue argv[8];
            if (extra_argc < 7U) {
                argv[0] = obj;
                for (uint32_t i = 0; i < extra_argc; i++) argv[i + 1U] = extra_args[i];
                return cvm_call_value(vm, fn, argv, extra_argc + 1U, NULL);
            }
            CvmValue *heap = (CvmValue *)malloc((size_t)(extra_argc + 1U) * sizeof(CvmValue));
            if (!heap) abort();
            heap[0] = obj;
            for (uint32_t i = 0; i < extra_argc; i++) heap[i + 1U] = extra_args[i];
            CvmValue r = cvm_call_value(vm, fn, heap, extra_argc + 1U, NULL);
            free(heap);
            return r;
        }
    }
    CvmType *obj_type = cvm_val_type(vm, obj);
    CvmValue bound = CVM_UNBOUND;
    if (descr_get(vm, fn, obj, obj_type, &bound)) {
        if (bound == CVM_UNBOUND) return CVM_UNBOUND;
        CvmValue r = cvm_call_value(vm, bound, extra_args, extra_argc, NULL);
        cvm_decref(vm, bound);
        return r;
    }
    return cvm_call_value(vm, fn, extra_args, extra_argc, NULL);
}

static bool descr_set(CvmVM *vm, CvmValue descr, CvmValue obj, CvmValue val, bool *handled) {
    *handled = false;
    if (!cvm_is_obj(descr)) return true;
    CvmObjHeader *h = cvm_as_obj(descr);
    if (h->kind == CVM_OBJ_MEMBER_DESCR) {
        *handled = true;
        if (!cvm_is_obj(obj) || cvm_as_obj(obj)->kind != CVM_OBJ_INSTANCE) {
            cvm_set_exception(vm, "TypeError", "descriptor requires an instance");
            return false;
        }
        CvmMemberDescr *m = (CvmMemberDescr *)h;
        if (val_eq_cstr(m->name, "__dict__")) {
            return member_descr_set_dict(vm, (CvmInstance *)cvm_as_obj(obj), val);
        }
        return cvm_member_descr_set_slot(vm, (CvmInstance *)cvm_as_obj(obj), m, val, NULL, NULL);
    }
    if (h->kind == CVM_OBJ_PROPERTY) {
        *handled = true;
        CvmProperty *p = (CvmProperty *)h;
        if (p->fset == CVM_NONE || p->fset == CVM_UNBOUND) {
            cvm_set_exception(vm, "AttributeError", "can't set attribute");
            return false;
        }
        CvmValue args[2] = { obj, val };
        CvmValue res = cvm_call_value(vm, p->fset, args, 2, NULL);
        if (res == CVM_UNBOUND && vm->exc_pending) return false;
        cvm_decref(vm, res);
        return true;
    }
    if (h->kind == CVM_OBJ_INSTANCE) {
        CvmType *dt = ((CvmInstance *)h)->type;
        CvmValue set_fn = lookup_mro_cstr(vm, dt, "__set__");
        if (set_fn != CVM_UNBOUND) {
            *handled = true;
            CvmValue args[3] = { descr, obj, val };
            CvmValue res = cvm_call_value(vm, set_fn, args, 3, NULL);
            if (res == CVM_UNBOUND && vm->exc_pending) return false;
            cvm_decref(vm, res);
            return true;
        }
    }
    return true;
}

static bool descr_delete(CvmVM *vm, CvmValue descr, CvmValue obj, bool *handled) {
    *handled = false;
    if (!cvm_is_obj(descr)) return true;
    CvmObjHeader *h = cvm_as_obj(descr);
    if (h->kind == CVM_OBJ_MEMBER_DESCR) {
        *handled = true;
        if (!cvm_is_obj(obj) || cvm_as_obj(obj)->kind != CVM_OBJ_INSTANCE) {
            cvm_set_exception(vm, "TypeError", "descriptor requires an instance");
            return false;
        }
        CvmMemberDescr *m = (CvmMemberDescr *)h;
        if (!cvm_member_descr_del_slot(vm, (CvmInstance *)cvm_as_obj(obj), m)) {
            cvm_set_exception(vm, "AttributeError", "attribute not set");
            return false;
        }
        return true;
    }
    if (h->kind == CVM_OBJ_PROPERTY) {
        *handled = true;
        CvmProperty *p = (CvmProperty *)h;
        if (p->fdel == CVM_NONE || p->fdel == CVM_UNBOUND) {
            cvm_set_exception(vm, "AttributeError", "can't delete attribute");
            return false;
        }
        CvmValue args[1] = { obj };
        CvmValue res = cvm_call_value(vm, p->fdel, args, 1, NULL);
        if (res == CVM_UNBOUND && vm->exc_pending) return false;
        cvm_decref(vm, res);
        return true;
    }
    if (h->kind == CVM_OBJ_INSTANCE) {
        CvmType *dt = ((CvmInstance *)h)->type;
        CvmValue del_fn = lookup_mro_cstr(vm, dt, "__delete__");
        if (del_fn != CVM_UNBOUND) {
            *handled = true;
            CvmValue args[2] = { descr, obj };
            CvmValue res = cvm_call_value(vm, del_fn, args, 2, NULL);
            if (res == CVM_UNBOUND && vm->exc_pending) return false;
            cvm_decref(vm, res);
            return true;
        }
    }
    return true;
}

/* --- Property helper methods (.getter / .setter / .deleter) --- */

static CvmValue prop_getter_fn(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_PROPERTY) {
        cvm_set_exception(vm, "TypeError", "property.getter expects 1 argument");
        return CVM_UNBOUND;
    }
    CvmProperty *p = (CvmProperty *)cvm_as_obj(args[0]);
    return cvm_from_obj(cvm_property_new(vm, args[1], p->fset, p->fdel, p->doc));
}

static CvmValue prop_setter_fn(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_PROPERTY) {
        cvm_set_exception(vm, "TypeError", "property.setter expects 1 argument");
        return CVM_UNBOUND;
    }
    CvmProperty *p = (CvmProperty *)cvm_as_obj(args[0]);
    return cvm_from_obj(cvm_property_new(vm, p->fget, args[1], p->fdel, p->doc));
}

static CvmValue prop_deleter_fn(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_PROPERTY) {
        cvm_set_exception(vm, "TypeError", "property.deleter expects 1 argument");
        return CVM_UNBOUND;
    }
    CvmProperty *p = (CvmProperty *)cvm_as_obj(args[0]);
    return cvm_from_obj(cvm_property_new(vm, p->fget, p->fset, args[1], p->doc));
}

/* --- Full Attribute Protocol --- */

/* --- complex: minimal native type ---
 * Instances are CVM_OBJ_INSTANCE of type_complex with base_val a
 * (real, imag) float tuple, so existing instance dispatch (binop,
 * richcompare, hash-via-base) applies. Exists so code objects may carry
 * complex constants (e.g. unittest.mock's 1j default). */
CvmValue cvm_complex_new(CvmVM *vm, double re, double im) {
    CvmInstance *inst = cvm_instance_new(vm, vm->type_complex);
    CvmTuple *t = cvm_tuple_new(vm, 2);
    t->items[0] = cvm_float_new(vm, re);
    t->items[1] = cvm_float_new(vm, im);
    cvm_tuple_finalize_gc(vm, t);
    inst->base_val = cvm_from_obj(t);
    return cvm_from_obj(inst);
}

static bool cvm_complex_parts(CvmVM *vm, CvmValue v, double *re, double *im) {
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_FLOAT) {
        *re = ((const CvmFloat *)cvm_as_obj(v))->val;
        *im = 0.0;
        return true;
    }
    if (cvm_is_int_like(v)) {
        *re = cvm_int_to_double(v);
        *im = 0.0;
        return true;
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(v);
        if (vm->type_complex == NULL || !cvm_type_is_subclass(inst->type, vm->type_complex)) return false;
        CvmValue bv = inst->base_val;
        if (bv == CVM_UNBOUND) return false;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_INSTANCE) {
            return cvm_complex_parts(vm, bv, re, im);
        }
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_TUPLE) {
            CvmTuple *t = (CvmTuple *)cvm_as_obj(bv);
            if (t->len != 2) return false;
            double r2 = 0.0, i2 = 0.0;
            if (!cvm_complex_parts(vm, t->items[0], &r2, &i2) || i2 != 0.0) return false;
            if (!cvm_complex_parts(vm, t->items[1], &r2, &i2)) return false;
            /* items are plain floats in practice; recompute directly */
            *re = (cvm_is_obj(t->items[0]) && cvm_as_obj(t->items[0])->kind == CVM_OBJ_FLOAT)
                      ? ((const CvmFloat *)cvm_as_obj(t->items[0]))->val : r2;
            *im = (cvm_is_obj(t->items[1]) && cvm_as_obj(t->items[1])->kind == CVM_OBJ_FLOAT)
                      ? ((const CvmFloat *)cvm_as_obj(t->items[1]))->val : i2;
            return true;
        }
    }
    return false;
}

enum CxOp { CX_ADD, CX_SUB, CX_MUL, CX_DIV };

static CvmValue cx_binary(CvmVM *vm, const CvmValue *args, uint32_t argc, int op, bool reflected) {
    if (argc != 2) return CVM_NOT_IMPL;
    double are = 0, aim = 0, bre = 0, bim = 0;
    CvmValue left = reflected ? args[1] : args[0];
    CvmValue right = reflected ? args[0] : args[1];
    if (!cvm_complex_parts(vm, left, &are, &aim) || !cvm_complex_parts(vm, right, &bre, &bim)) {
        return CVM_NOT_IMPL;
    }
    double rre = 0.0, rim = 0.0;
    switch (op) {
    case CX_ADD: rre = are + bre; rim = aim + bim; break;
    case CX_SUB: rre = are - bre; rim = aim - bim; break;
    case CX_MUL: rre = are * bre - aim * bim; rim = are * bim + aim * bre; break;
    case CX_DIV: {
        double den = bre * bre + bim * bim;
        if (den == 0.0) {
            cvm_set_exception(vm, "ZeroDivisionError", "complex division by zero");
            return CVM_UNBOUND;
        }
        rre = (are * bre + aim * bim) / den;
        rim = (aim * bre - are * bim) / den;
        break;
    }
    }
    return cvm_complex_new(vm, rre, rim);
}

static CvmValue cx_m_add(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return cx_binary(vm, a, n, CX_ADD, false); }
static CvmValue cx_m_radd(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return cx_binary(vm, a, n, CX_ADD, true); }
static CvmValue cx_m_sub(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return cx_binary(vm, a, n, CX_SUB, false); }
static CvmValue cx_m_rsub(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return cx_binary(vm, a, n, CX_SUB, true); }
static CvmValue cx_m_mul(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return cx_binary(vm, a, n, CX_MUL, false); }
static CvmValue cx_m_rmul(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return cx_binary(vm, a, n, CX_MUL, true); }
static CvmValue cx_m_div(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return cx_binary(vm, a, n, CX_DIV, false); }
static CvmValue cx_m_rdiv(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return cx_binary(vm, a, n, CX_DIV, true); }

static CvmValue cx_m_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) return CVM_NOT_IMPL;
    double are = 0, aim = 0, bre = 0, bim = 0;
    if (!cvm_complex_parts(vm, args[0], &are, &aim) || !cvm_complex_parts(vm, args[1], &bre, &bim)) {
        return CVM_NOT_IMPL;
    }
    return cvm_from_bool(are == bre && aim == bim);
}

static CvmValue cx_m_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    CvmValue r = cx_m_eq(vm, args, argc, kw);
    if (r == CVM_NOT_IMPL || r == CVM_UNBOUND) return r;
    return cvm_from_bool(r == CVM_FALSE);
}

static CvmValue cx_m_neg(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    double re = 0, im = 0;
    if (argc != 1 || !cvm_complex_parts(vm, args[0], &re, &im)) return CVM_NOT_IMPL;
    return cvm_complex_new(vm, -re, -im);
}

static CvmValue cx_m_pos(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    double re = 0, im = 0;
    if (argc != 1 || !cvm_complex_parts(vm, args[0], &re, &im)) return CVM_NOT_IMPL;
    return cvm_complex_new(vm, re, im);
}

static CvmValue cx_m_abs(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    double re = 0, im = 0;
    if (argc != 1 || !cvm_complex_parts(vm, args[0], &re, &im)) return CVM_NOT_IMPL;
    return cvm_float_new(vm, sqrt(re * re + im * im));
}

static CvmValue cx_m_bool(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    double re = 0, im = 0;
    if (argc != 1 || !cvm_complex_parts(vm, args[0], &re, &im)) return CVM_NOT_IMPL;
    return cvm_from_bool(re != 0.0 || im != 0.0);
}

static CvmValue cx_m_conjugate(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    double re = 0, im = 0;
    if (argc != 1 || !cvm_complex_parts(vm, args[0], &re, &im)) return CVM_NOT_IMPL;
    return cvm_complex_new(vm, re, -im);
}

static CvmValue cx_m_complex(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw;
    if (argc != 1) return CVM_NOT_IMPL;
    cvm_incref(args[0]);
    return args[0];
}

static void cx_format_part(CvmVM *vm, char *buf, size_t cap, double d) {
    CvmValue fv = cvm_float_new(vm, d);
    CvmValue rv = cvm_val_to_repr(vm, fv);
    cvm_decref(vm, fv);
    char tmp[8];
    const char *p = NULL;
    uint32_t l = 0;
    cvm_str_view(rv, tmp, &p, &l);
    /* CPython complex repr omits a trailing ".0" on each part. */
    if (l >= 2 && p[l - 2] == '.' && p[l - 1] == '0') l -= 2;
    if ((size_t)l >= cap) l = (uint32_t)(cap - 1);
    memcpy(buf, p, l);
    buf[l] = '\0';
    cvm_decref(vm, rv);
}

static CvmValue cx_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    double re = 0, im = 0;
    if (argc != 1 || !cvm_complex_parts(vm, args[0], &re, &im)) return CVM_NOT_IMPL;
    char reb[64], imb[64];
    cx_format_part(vm, reb, sizeof(reb), re);
    cx_format_part(vm, imb, sizeof(imb), fabs(im));
    char buf[160];
    if (re == 0.0 && !signbit(re)) {
        snprintf(buf, sizeof(buf), "%s%sj", im < 0 || signbit(im) ? "-" : "", imb);
    } else {
        snprintf(buf, sizeof(buf), "(%s%c%sj)", reb, (im < 0 || signbit(im)) ? '-' : '+', imb);
    }
    return cvm_string_new(vm, buf, (uint32_t)strlen(buf));
}

static bool cx_parse_str(const char *s, double *re, double *im) {
    while (*s == ' ' || *s == '\t') s++;
    const char *end = s + strlen(s);
    while (end > s && (end[-1] == ' ' || end[-1] == '\t')) end--;
    if (end > s && s[0] == '(' && end[-1] == ')') { s++; end--; }
    if (s >= end) return false;
    char buf[128];
    size_t n = (size_t)(end - s);
    if (n >= sizeof(buf)) return false;
    memcpy(buf, s, n);
    buf[n] = '\0';
    char *endp = NULL;
    if (n > 0 && (buf[n - 1] == 'j' || buf[n - 1] == 'J')) {
        buf[n - 1] = '\0';
        /* split at last + or - that is not exponent sign or leading */
        long split = -1;
        for (long i = (long)strlen(buf) - 1; i > 0; i--) {
            if ((buf[i] == '+' || buf[i] == '-') && buf[i - 1] != 'e' && buf[i - 1] != 'E') { split = i; break; }
        }
        if (split < 0) {
            double iv = strtod(buf, &endp);
            if (endp == buf || *endp != '\0') return false;
            *re = 0.0;
            *im = iv;
            return true;
        }
        char saved = buf[split];
        buf[split] = '\0';
        double rv = strtod(buf, &endp);
        if (endp == buf || *endp != '\0') return false;
        char ibuf[64];
        snprintf(ibuf, sizeof(ibuf), "%c%s", saved, buf + split + 1);
        double iv = strtod(ibuf, &endp);
        if (endp == ibuf || *endp != '\0') return false;
        *re = rv;
        *im = iv;
        return true;
    }
    double rv = strtod(buf, &endp);
    if (endp == buf || *endp != '\0') return false;
    *re = rv;
    *im = 0.0;
    return true;
}

static CvmValue ctor_complex(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls;
    double re = 0.0, im = 0.0;
    if (kw != NULL && kw->count > 0) {
        CvmValue kreal = make_cstr(vm, "real");
        CvmValue kimag = make_cstr(vm, "imag");
        CvmValue v = CVM_UNBOUND;
        if (argc > 0) {
            cvm_decref(vm, kreal);
            cvm_decref(vm, kimag);
            cvm_set_exception(vm, "TypeError", "complex() takes no keyword arguments");
            return CVM_UNBOUND;
        }
        if (cvm_dict_get(kw, kreal, &v)) {
            double r2 = 0, i2 = 0;
            if (!cvm_complex_parts(vm, v, &r2, &i2) || i2 != 0.0) {
                cvm_decref(vm, kreal); cvm_decref(vm, kimag);
                cvm_set_exception(vm, "TypeError", "complex() real argument must be a real number");
                return CVM_UNBOUND;
            }
            re = r2;
        }
        if (cvm_dict_get(kw, kimag, &v)) {
            double r2 = 0, i2 = 0;
            if (!cvm_complex_parts(vm, v, &r2, &i2) || i2 != 0.0) {
                cvm_decref(vm, kreal); cvm_decref(vm, kimag);
                cvm_set_exception(vm, "TypeError", "complex() imag argument must be a real number");
                return CVM_UNBOUND;
            }
            im = r2;
        }
        cvm_decref(vm, kreal);
        cvm_decref(vm, kimag);
        return cvm_complex_new(vm, re, im);
    }
    if (argc == 0) return cvm_complex_new(vm, 0.0, 0.0);
    if (argc == 1) {
        CvmValue a0 = args[0];
        char tmp[8];
        const char *sp = NULL;
        uint32_t sl = 0;
        if (cvm_str_view(a0, tmp, &sp, &sl)) {
            char *copy = (char *)malloc((size_t)sl + 1U);
            if (!copy) abort();
            memcpy(copy, sp, sl);
            copy[sl] = '\0';
            bool ok = cx_parse_str(copy, &re, &im);
            free(copy);
            if (!ok) {
                cvm_set_exception(vm, "ValueError", "complex() arg is a malformed string");
                return CVM_UNBOUND;
            }
            return cvm_complex_new(vm, re, im);
        }
        if (!cvm_complex_parts(vm, a0, &re, &im)) {
            if (cvm_is_obj(a0)) {
                CvmValue kcx = cvm_string_new_ascii(vm, "__complex__", 11);
                CvmValue fn = cvm_getattr(vm, a0, kcx);
                cvm_decref(vm, kcx);
                if (fn != CVM_UNBOUND) {
                    CvmValue r = cvm_call_value(vm, fn, NULL, 0, NULL);
                    cvm_decref(vm, fn);
                    if (r == CVM_UNBOUND) return CVM_UNBOUND;
                    bool ok = cvm_complex_parts(vm, r, &re, &im);
                    cvm_decref(vm, r);
                    if (ok) return cvm_complex_new(vm, re, im);
                    cvm_set_exception(vm, "TypeError", "__complex__ returned non-complex");
                    return CVM_UNBOUND;
                }
                if (vm->exc_pending) {
                    if (strcmp(vm->exc_type, "AttributeError") != 0) return CVM_UNBOUND;
                    cvm_clear_exception(vm);
                }
            }
            cvm_set_exception(vm, "TypeError", "complex() argument must be a string or a number");
            return CVM_UNBOUND;
        }
        return cvm_complex_new(vm, re, im);
    }
    if (argc == 2) {
        double r2 = 0, i2 = 0, r3 = 0, i3 = 0;
        if (!cvm_complex_parts(vm, args[0], &r2, &i2) || i2 != 0.0 ||
            !cvm_complex_parts(vm, args[1], &r3, &i3) || i3 != 0.0) {
            cvm_set_exception(vm, "TypeError", "complex() requires real arguments");
            return CVM_UNBOUND;
        }
        return cvm_complex_new(vm, r2, r3);
    }
    cvm_set_exception(vm, "TypeError", "complex() takes at most 2 arguments");
    return CVM_UNBOUND;
}

/* VM-aware hash/eq for plain Python-class instances (base_val UNBOUND)
 * that define custom __hash__/__eq__ (e.g. pathlib.Path, packaging
 * Version/Specifier). Dict/set internals use these so Python-level
 * hash/eq identity governs membership, matching CPython. Falls back to
 * the internal hash/equality on any failure (preserving prior behavior
 * for unhashable-by-design types). */
static bool cvm_is_plain_instance(CvmValue v) {
    return cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE &&
           ((const CvmInstance *)cvm_as_obj(v))->base_val == CVM_UNBOUND;
}

static CvmValue cvm_lookup_dunder(CvmVM *vm, CvmType *t, const char *name) {
    if (t == NULL) return CVM_UNBOUND;
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmValue fn = cvm_type_lookup_mro(t, k);
    cvm_decref(vm, k);
    return fn;
}

static bool cvm_dunder_is_object_default(CvmValue fn, CvmType *object_type) {
    if (!cvm_is_obj(fn)) return false;
    if (cvm_as_obj(fn)->kind != CVM_OBJ_METHOD_DESCR) return false;
    return ((const CvmMethodDescr *)cvm_as_obj(fn))->owner_type == object_type;
}

/* Call a Python-defined dunder from dict/set internals. The caller may be
 * mid-op with live values on the VM stack and vm->sp_cursor not pointing
 * at the current sp, so park sp_cursor in a reserved region at the top of
 * the stack for the nested call and restore it afterwards. Only plain
 * Python functions are dispatched (builtin slot wrappers keep the
 * internal hash/equality, which matches their semantics). */
static CvmValue cvm_call_dunder_safe(CvmVM *vm, CvmValue fn, CvmValue *args, uint32_t argc) {
    if (!cvm_is_obj(fn) || cvm_as_obj(fn)->kind != CVM_OBJ_FUNC) return CVM_UNBOUND;
    CvmFunc *f = (CvmFunc *)cvm_as_obj(fn);
    const CvmCodeObject *target = f->code;
    if (target == NULL) return CVM_UNBOUND;
    uint32_t needed = (uint32_t)target->num_locals + target->cellvars_len + target->freevars_len +
                      target->max_stack + 128U;
    CvmValue *saved_cursor = vm->sp_cursor;
    if (vm->stack_limit <= vm->stack || (size_t)(vm->stack_limit - vm->stack) <= needed) {
        return CVM_UNBOUND;
    }
    /* Reserve cumulatively from the stack top so nested safe calls (e.g.
     * __eq__ comparing tuples whose elements dispatch __eq__ again) do
     * not overlap the outer frame's stack region. */
    vm->dunder_reserve += needed;
    if ((size_t)(vm->stack_limit - vm->stack) <= vm->dunder_reserve) {
        vm->dunder_reserve -= needed;
        return CVM_UNBOUND;
    }
    vm->sp_cursor = vm->stack_limit - vm->dunder_reserve;
    CvmValue r = cvm_call_value(vm, fn, args, argc, NULL);
    vm->dunder_reserve -= needed;
    vm->sp_cursor = saved_cursor;
    return r;
}

static bool cvm_dunder_truthy(CvmVM *vm, CvmValue r) {
    if (r == CVM_TRUE) return true;
    if (r == CVM_FALSE || r == CVM_NONE || r == CVM_UNBOUND) return false;
    int64_t iv = 0;
    if (cvm_val_as_i64(r, &iv)) return iv != 0;
    /* Custom truth value: evaluate with sp_cursor parked in the same
     * cumulative top-of-stack reserve used by cvm_call_dunder_safe. */
    CvmValue *saved_cursor = vm->sp_cursor;
    bool parked = false;
    if (vm->stack_limit > vm->stack &&
        (size_t)(vm->stack_limit - vm->stack) > vm->dunder_reserve + 256U) {
        vm->dunder_reserve += 256U;
        vm->sp_cursor = vm->stack_limit - vm->dunder_reserve;
        parked = true;
    }
    bool t = cvm_val_truthy_full(vm, r);
    if (parked) vm->dunder_reserve -= 256U;
    vm->sp_cursor = saved_cursor;
    return t;
}

/* The Go-proxy value backing v (itself, or an instance's base_val), or
 * CVM_UNBOUND when v is not proxy-backed. Cold hash/eq delegation only. */
CvmValue cvm_proxy_base_of(CvmValue v) {
    if (!cvm_is_obj(v)) return CVM_UNBOUND;
    const CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_GO_PROXY) return v;
    if (h->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((const CvmInstance *)h)->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY) return bv;
    }
    return CVM_UNBOUND;
}

static bool type_chain_contains(CvmType *tp, CvmType *target);
static bool cvm_weakref_hash_vm(CvmVM *vm, CvmValue key, uint32_t *out);

uint32_t cvm_val_hash_vm(CvmVM *vm, CvmValue key) {
    if (CVM_LIKELY(cvm_is_obj(key)) && cvm_as_obj(key)->kind == CVM_OBJ_STRING) {
        return ((const CvmString *)cvm_as_obj(key))->hash;
    }
    if (cvm_is_sstr(key)) {
        uint64_t x = (uint64_t)key;
        x ^= x >> 33;
        x *= 0xff51afd7ed558ccdULL;
        x ^= x >> 33;
        return (uint32_t)x;
    }
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_WEAKREF) {
        uint32_t wh = 0;
        if (cvm_weakref_hash_vm(vm, key, &wh)) return wh;
    }
    /* Mirrored subclass of a Go-host base with a Python-level __hash__
     * must dispatch its own hash instead of delegating to the base proxy. */
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_INSTANCE) {
        const CvmInstance *inst0 = (const CvmInstance *)cvm_as_obj(key);
        CvmValue bv0 = inst0->base_val;
        if (bv0 != CVM_UNBOUND && cvm_is_obj(bv0) && cvm_as_obj(bv0)->kind == CVM_OBJ_GO_PROXY) {
            CvmValue fn0 = inst0->type->cached_hash_fn;
            if (fn0 == CVM_NONE) fn0 = cvm_lookup_dunder(vm, inst0->type, "__hash__");
            if (fn0 != CVM_UNBOUND && fn0 != CVM_NONE &&
                !cvm_dunder_is_object_default(fn0, vm->type_object)) {
                CvmValue r0 = (cvm_is_obj(fn0) && cvm_as_obj(fn0)->kind == CVM_OBJ_FUNC)
                                  ? cvm_call_dunder_safe(vm, fn0, &key, 1)
                                  : cvm_call_type_dunder(vm, key, fn0, NULL, 0);
                if (r0 != CVM_UNBOUND) {
                    int64_t hv0 = 0;
                    if (cvm_val_as_i64(r0, &hv0)) {
                        cvm_decref(vm, r0);
                        return (uint32_t)(uint64_t)hv0;
                    }
                    cvm_decref(vm, r0);
                }
                cvm_clear_exception(vm);
            }
        }
    }
    {
        CvmValue prox = cvm_proxy_base_of(key);
        if (prox != CVM_UNBOUND) {
            uint32_t h = (uint32_t)cvm_proxy_hash(vm, (CvmGoProxy *)cvm_as_obj(prox));
            if (!vm->exc_pending) return h;
            cvm_clear_exception(vm);
        }
    }
    if (cvm_is_plain_instance(key)) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(key);
        /* Cached per-type resolution (refreshed by cvm_type_modified):
         * CVM_UNBOUND = no custom __hash__ in MRO, CVM_NONE = non-cacheable
         * (fall back to lookup). Avoids an MRO walk + string alloc per
         * dict/set operation on instance keys. */
        CvmValue fn = inst->type->cached_hash_fn;
        if (fn == CVM_NONE) fn = cvm_lookup_dunder(vm, inst->type, "__hash__");
        if (fn != CVM_UNBOUND && fn != CVM_NONE && !cvm_dunder_is_object_default(fn, vm->type_object)) {
            CvmValue r = (cvm_is_obj(fn) && cvm_as_obj(fn)->kind == CVM_OBJ_FUNC)
                             ? cvm_call_dunder_safe(vm, fn, &key, 1)
                             : cvm_call_type_dunder(vm, key, fn, NULL, 0);
            if (r != CVM_UNBOUND) {
                int64_t hv = 0;
                if (cvm_val_as_i64(r, &hv)) {
                    cvm_decref(vm, r);
                    return (uint32_t)(uint64_t)hv;
                }
                cvm_decref(vm, r);
            }
            cvm_clear_exception(vm);
        } else {
            /* No custom __hash__ slot dispatched: builtin-subclass
             * instances hash by their base_val / field sequence
             * (tuple/list/str slots). */
            CvmValue bv = inst->base_val;
            if (bv != CVM_UNBOUND && bv != CVM_NONE) {
                return cvm_val_hash_vm(vm, bv);
            }
            if (!type_chain_contains(inst->type, vm->type_tuple) &&
                !type_chain_contains(inst->type, vm->type_list)) {
                /* Drain only for tuple/list subclasses (NamedTuple field
                 * hashing); arbitrary instances keep identity hash. */
                return cvm_identity_hash(vm, key);
            }
            CvmValue itv = cvm_get_iter(vm, key);
            if (itv != CVM_UNBOUND) {
                CvmList *lst = cvm_list_new(vm, 4);
                for (;;) {
                    bool exhausted = false;
                    CvmValue item = cvm_iter_next(vm, itv, &exhausted);
                    if (exhausted) break;
                    if (item == CVM_UNBOUND) break;
                    cvm_list_append(vm, lst, item);
                    cvm_decref(vm, item);
                }
                cvm_decref(vm, itv);
                if (vm->exc_pending) cvm_clear_exception(vm);
                uint32_t acc = 0x345678U;
                uint32_t mult = 1000003U;
                uint32_t nn = lst->len;
                for (uint32_t i = 0; i < nn; i++) {
                    uint32_t eh = cvm_val_hash_vm(vm, lst->items[i]);
                    acc = (acc ^ eh) * mult;
                    mult += 82520U + (uint32_t)nn + (uint32_t)nn;
                }
                cvm_decref(vm, cvm_from_obj(lst));
                return acc + 97531U;
            }
            cvm_clear_exception(vm);
        }
    }
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_TUPLE) {
        return cvm_tuple_hash_vm(vm, (const CvmTuple *)cvm_as_obj(key));
    }
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_INSTANCE) {
        /* Non-plain (base_val-carrying) instances skipped above: hash by
         * base_val unless a Python-level __hash__ exists. */
        const CvmInstance *inst2 = (const CvmInstance *)cvm_as_obj(key);
        CvmValue bv = inst2->base_val;
        if (bv != CVM_UNBOUND && bv != CVM_NONE) {
            CvmValue hfn = cvm_lookup_dunder(vm, inst2->type, "__hash__");
            bool custom_py_hash = cvm_is_obj(hfn) && cvm_as_obj(hfn)->kind == CVM_OBJ_FUNC;
            if (!custom_py_hash && hfn != CVM_NONE) {
                return cvm_val_hash_vm(vm, bv);
            }
        }
    }
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_INSTANCE) {
        return cvm_identity_hash(vm, key);
    }
    return cvm_val_hash(key);
}

static bool type_chain_contains(CvmType *tp, CvmType *target) {
    if (tp == NULL || tp->mro == NULL || target == NULL) return false;
    for (uint32_t i = 0; i < tp->mro->len; i++) {
        if ((const CvmType *)cvm_as_obj(tp->mro->items[i]) == target) return true;
    }
    return false;
}

/* Dispatch an __eq__ slot: Python functions need the stack-parking safe
 * path; builtin slot wrappers (method descriptors, e.g. tuple.__eq__ on
 * tuple-subclass instances) dispatch directly. */
static CvmValue call_eq_slot(CvmVM *vm, CvmValue fn, CvmValue *cargs) {
    CvmValue obj = cargs[0], other = cargs[1];
    if (cvm_is_obj(fn)) {
        uint8_t k = cvm_as_obj(fn)->kind;
        if (k == CVM_OBJ_FUNC) {
            return cvm_call_dunder_safe(vm, fn, cargs, 2);
        }
        if (k == CVM_OBJ_BUILTIN_FN || k == CVM_OBJ_METHOD_DESCR) {
            return cvm_call_value(vm, fn, cargs, 2, NULL);
        }
    }
    CvmType *tp = cvm_val_type(vm, obj);
    CvmValue bound = CVM_UNBOUND;
    if (descr_get(vm, fn, obj, tp, &bound)) {
        if (bound == CVM_UNBOUND) return CVM_UNBOUND;
        CvmValue r = (cvm_is_obj(bound) && cvm_as_obj(bound)->kind == CVM_OBJ_FUNC)
                         ? cvm_call_dunder_safe(vm, bound, &other, 1)
                         : cvm_call_value(vm, bound, &other, 1, NULL);
        cvm_decref(vm, bound);
        return r;
    }
    return cvm_call_value(vm, fn, cargs, 2, NULL);
}

bool cvm_val_equal_vm(CvmVM *vm, CvmValue a, CvmValue b) {
    if (a == b) return true;
    if ((cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_WEAKREF) ||
        (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_WEAKREF)) {
        return cvm_weakref_equal_vm(vm, a, b);
    }
    if (cvm_is_obj(a) && cvm_is_obj(b) &&
        cvm_as_obj(a)->kind == CVM_OBJ_BOUND_METHOD &&
        cvm_as_obj(b)->kind == CVM_OBJ_BOUND_METHOD) {
        const CvmBoundMethod *ma = (const CvmBoundMethod *)cvm_as_obj(a);
        const CvmBoundMethod *mb = (const CvmBoundMethod *)cvm_as_obj(b);
        return cvm_val_equal_vm(vm, ma->self, mb->self) &&
               cvm_val_equal_vm(vm, ma->func, mb->func);
    }
    if ((cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE) ||
        (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_INSTANCE)) {
        CvmType *ta = cvm_val_type(vm, a);
        CvmValue fn = (ta != NULL) ? ta->cached_eq_fn : CVM_NONE;
        if (fn == CVM_NONE) fn = cvm_lookup_dunder(vm, ta, "__eq__");

        if (fn != CVM_UNBOUND && fn != CVM_NONE && !cvm_dunder_is_object_default(fn, vm->type_object)) {
            CvmValue cargs[2] = { a, b };
            CvmValue r = call_eq_slot(vm, fn, cargs);
            if (r == CVM_UNBOUND) {
                cvm_clear_exception(vm);
            } else if (r != CVM_NOT_IMPL) {
                bool t = cvm_dunder_truthy(vm, r);
                cvm_decref(vm, r);
                if (!vm->exc_pending) return t;
                cvm_clear_exception(vm);
            } else {
                cvm_decref(vm, r);
            }
        }
        CvmType *tb = cvm_val_type(vm, b);
        if (tb != ta) {
            CvmValue rfn = (tb != NULL) ? tb->cached_eq_fn : CVM_NONE;
            if (rfn == CVM_NONE) rfn = cvm_lookup_dunder(vm, tb, "__eq__");
            if (rfn != CVM_UNBOUND && rfn != CVM_NONE && !cvm_dunder_is_object_default(rfn, vm->type_object)) {
                CvmValue cargs[2] = { b, a };
                CvmValue r = call_eq_slot(vm, rfn, cargs);
                if (r == CVM_UNBOUND) {
                    cvm_clear_exception(vm);
                } else if (r != CVM_NOT_IMPL) {
                    bool t = cvm_dunder_truthy(vm, r);
                    cvm_decref(vm, r);
                    if (!vm->exc_pending) return t;
                    cvm_clear_exception(vm);
                } else {
                    cvm_decref(vm, r);
                }
            }
        }
    }
    {
        CvmValue pa = cvm_proxy_base_of(a);
        CvmValue pb = cvm_proxy_base_of(b);
        if (pa != CVM_UNBOUND || pb != CVM_UNBOUND) {
            CvmValue r = (pa != CVM_UNBOUND)
                             ? cvm_proxy_richcmp_p(vm, pa, b, CVM_CMP_EQ, true)
                             : cvm_proxy_richcmp_p(vm, pb, a, CVM_CMP_EQ, false);
            if (r == CVM_UNBOUND) {
                cvm_clear_exception(vm);
                return false;
            }
            if (r == CVM_NOT_IMPL) return false;
            bool t = cvm_val_truthy(r);
            cvm_decref(vm, r);
            if (vm->exc_pending) cvm_clear_exception(vm);
            return t;
        }
    }
    /* Container recursion stays VM-aware so nested Python-level __eq__
     * (instances inside tuples/lists/dict values) matches CPython;
     * cvm_val_equal alone compares elements by identity/structural
     * equality only and silently returns false for equal-but-distinct
     * instances (this broke packaging SpecifierSet equality). */
    if (cvm_is_obj(a) && cvm_is_obj(b)) {
        const CvmObjHeader *ha = cvm_as_obj(a);
        const CvmObjHeader *hb = cvm_as_obj(b);
        if (ha->kind == CVM_OBJ_TUPLE && hb->kind == CVM_OBJ_TUPLE) {
            const CvmTuple *t1 = (const CvmTuple *)ha;
            const CvmTuple *t2 = (const CvmTuple *)hb;
            if (t1->len != t2->len) return false;
            for (uint32_t i = 0; i < t1->len; i++) {
                if (!cvm_val_equal_vm(vm, t1->items[i], t2->items[i])) return false;
            }
            return true;
        }
        if (ha->kind == CVM_OBJ_LIST && hb->kind == CVM_OBJ_LIST) {
            const CvmList *l1 = (const CvmList *)ha;
            const CvmList *l2 = (const CvmList *)hb;
            if (l1->len != l2->len) return false;
            for (uint32_t i = 0; i < l1->len; i++) {
                if (!cvm_val_equal_vm(vm, l1->items[i], l2->items[i])) return false;
            }
            return true;
        }
        if (ha->kind == CVM_OBJ_DICT && hb->kind == CVM_OBJ_DICT) {
            return cvm_dict_equal_vm(vm, (CvmDict *)ha, (CvmDict *)hb);
        }
        if ((ha->kind == CVM_OBJ_INSTANCE || hb->kind == CVM_OBJ_INSTANCE) &&
            (ha->kind == CVM_OBJ_INSTANCE || ha->kind == CVM_OBJ_TUPLE || ha->kind == CVM_OBJ_LIST) &&
            (hb->kind == CVM_OBJ_INSTANCE || hb->kind == CVM_OBJ_TUPLE || hb->kind == CVM_OBJ_LIST)) {
            /* Builtin-subclass instances (e.g. NamedTuple segments) whose
             * __eq__ is a builtin slot (cached as UNBOUND): compare their
             * field sequences (via iteration) with VM-aware recursion.
             * Skipped when a Python-level __eq__ exists (handled above). */
            CvmValue inst_side = (ha->kind == CVM_OBJ_INSTANCE) ? a : b;
            CvmType *ta2 = cvm_val_type(vm, inst_side);
            CvmValue efn = (ta2 != NULL) ? cvm_lookup_dunder(vm, ta2, "__eq__") : CVM_UNBOUND;
            bool custom_py_eq = cvm_is_obj(efn) && cvm_as_obj(efn)->kind == CVM_OBJ_FUNC;
            if (!custom_py_eq) {
                bool ba_owned = false, bb_owned = false;
                CvmValue ba = a, bb = b;
                if (ha->kind == CVM_OBJ_INSTANCE) {
                    CvmValue bv = ((const CvmInstance *)ha)->base_val;
                    if (bv != CVM_UNBOUND) {
                        ba = bv;
                    } else if (type_chain_contains(cvm_val_type(vm, a), vm->type_tuple) ||
                               type_chain_contains(cvm_val_type(vm, a), vm->type_list)) {
                        /* Drain only for builtin container subclasses
                         * (NamedTuple/list subclasses): draining arbitrary
                         * proxy-backed instances during import-time equality
                         * checks costs a Go crossing per element. */
                        CvmValue it = cvm_get_iter(vm, a);
                        if (it == CVM_UNBOUND) { cvm_clear_exception(vm); }
                        else {
                            CvmList *lst = cvm_list_new(vm, 4);
                            for (;;) {
                                bool exhausted = false;
                                CvmValue item = cvm_iter_next(vm, it, &exhausted);
                                if (exhausted) break;
                                if (item == CVM_UNBOUND) break;
                                cvm_list_append(vm, lst, item);
                                cvm_decref(vm, item);
                            }
                            cvm_decref(vm, it);
                            if (vm->exc_pending) cvm_clear_exception(vm);
                            ba = cvm_from_obj(lst);
                            ba_owned = true;
                        }
                    }
                }
                if (hb->kind == CVM_OBJ_INSTANCE) {
                    CvmValue bv2 = ((const CvmInstance *)hb)->base_val;
                    if (bv2 != CVM_UNBOUND) {
                        bb = bv2;
                    } else if ((!ba_owned || ba != bb) &&
                               (type_chain_contains(cvm_val_type(vm, b), vm->type_tuple) ||
                                type_chain_contains(cvm_val_type(vm, b), vm->type_list))) {
                        CvmValue it2 = cvm_get_iter(vm, b);
                        if (it2 == CVM_UNBOUND) { cvm_clear_exception(vm); }
                        else {
                            CvmList *lst2 = cvm_list_new(vm, 4);
                            for (;;) {
                                bool exhausted = false;
                                CvmValue item2 = cvm_iter_next(vm, it2, &exhausted);
                                if (exhausted) break;
                                if (item2 == CVM_UNBOUND) break;
                                cvm_list_append(vm, lst2, item2);
                                cvm_decref(vm, item2);
                            }
                            cvm_decref(vm, it2);
                            if (vm->exc_pending) cvm_clear_exception(vm);
                            bb = cvm_from_obj(lst2);
                            bb_owned = true;
                        }
                    }
                }
                if (ba_owned || bb_owned) {
                    bool r = (ba != CVM_UNBOUND && bb != CVM_UNBOUND) &&
                             cvm_val_equal_vm(vm, ba, bb);
                    if (ba_owned) cvm_decref(vm, ba);
                    if (bb_owned) cvm_decref(vm, bb);
                    return r;
                }
                if (ba != a || bb != b) {
                    return cvm_val_equal_vm(vm, ba, bb);
                }
            }
        }
    }
    return cvm_val_equal(a, b);
}

static CvmValue slice_m_indices(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_SLICE) {
        cvm_set_exception(vm, "TypeError", "indices() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmSlice *sl = (CvmSlice *)cvm_as_obj(args[0]);
    int64_t length = 0;
    if (!cvm_val_as_i64(args[1], &length) || length < 0) {
        cvm_set_exception(vm, "TypeError", "indices() argument must be a non-negative integer");
        return CVM_UNBOUND;
    }
    int64_t step = 1, start = 0, stop = 0;
    if (sl->step != CVM_NONE && !cvm_val_as_i64(sl->step, &step)) {
        cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
        return CVM_UNBOUND;
    }
    if (step == 0) {
        cvm_set_exception(vm, "ValueError", "slice step cannot be zero");
        return CVM_UNBOUND;
    }
    bool has_start = (sl->start != CVM_NONE);
    bool has_stop = (sl->stop != CVM_NONE);
    if (has_start && !cvm_val_as_i64(sl->start, &start)) {
        cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
        return CVM_UNBOUND;
    }
    if (has_stop && !cvm_val_as_i64(sl->stop, &stop)) {
        cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
        return CVM_UNBOUND;
    }
    if (step > 0) {
        if (!has_start) start = 0;
        else if (start < 0) { start += length; if (start < 0) start = 0; }
        else if (start > length) start = length;
        if (!has_stop) stop = length;
        else if (stop < 0) { stop += length; if (stop < 0) stop = 0; }
        else if (stop > length) stop = length;
    } else {
        if (!has_start) start = length - 1;
        else if (start < 0) { start += length; if (start < 0) start = -1; }
        else if (start >= length) start = length - 1;
        if (!has_stop) stop = -1;
        else if (stop < 0) { stop += length; if (stop < 0) stop = -1; }
        else if (stop >= length) stop = length - 1;
    }
    CvmTuple *t = cvm_tuple_new(vm, 3);
    t->items[0] = cvm_from_smi(start);
    t->items[1] = cvm_from_smi(stop);
    t->items[2] = cvm_from_smi(step);
    return cvm_from_obj(t);
}

CVM_COLD_HELPER
static CvmValue super_getattr_go_proxy_base(CvmVM *vm, CvmSuper *sup, CvmValue bv, CvmValue name) {
    if (!cvm_is_obj(bv) || cvm_as_obj(bv)->kind != CVM_OBJ_GO_PROXY) return CVM_UNBOUND;
    CvmValue pv = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(bv), name);
    if (pv == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return CVM_UNBOUND;
    }
    CvmValue out = CVM_UNBOUND;
    if (descr_get(vm, pv, sup->obj, sup->obj_type, &out)) {
        cvm_decref(vm, pv);
        return out;
    }
    if (cvm_is_obj(pv) && cvm_as_obj(pv)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue bm = cvm_from_obj(cvm_bound_method_new(vm, pv, sup->obj));
        cvm_decref(vm, pv);
        return bm;
    }
    return pv;
}

CVM_COLD_HELPER
static CvmValue super_getattr_go_proxy(CvmVM *vm, CvmSuper *sup, CvmValue name) {
    if (sup->this_class != NULL && sup->this_class->bases != NULL) {
        for (uint32_t bi = 0; bi < sup->this_class->bases->len; bi++) {
            CvmValue r = super_getattr_go_proxy_base(vm, sup, sup->this_class->bases->items[bi], name);
            if (r != CVM_UNBOUND) return r;
        }
    }
    /* Multiple-inheritance mixin case (e.g. HtmlMixin.set calling super().set()
     * on an HtmlElement instance): walk the instance's actual __mro__ past
     * sup->this_class to locate Go-proxy base classes. */
    if (!cvm_is_obj(sup->obj) || cvm_as_obj(sup->obj)->kind != CVM_OBJ_GO_PROXY) {
        return CVM_UNBOUND;
    }
    CvmValue k_cls = make_cstr(vm, "__class__");
    CvmValue cls = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(sup->obj), k_cls);
    cvm_decref(vm, k_cls);
    if (cls == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return CVM_UNBOUND;
    }
    CvmValue mro = CVM_UNBOUND;
    if (cvm_is_obj(cls) && cvm_as_obj(cls)->kind == CVM_OBJ_TYPE) {
        CvmType *ct = (CvmType *)cvm_as_obj(cls);
        if (ct->mro != NULL) {
            mro = cvm_from_obj(ct->mro);
            cvm_incref(mro);
        }
    } else if (cvm_is_obj(cls) && cvm_as_obj(cls)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue k_mro = make_cstr(vm, "__mro__");
        mro = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(cls), k_mro);
        cvm_decref(vm, k_mro);
    }
    cvm_decref(vm, cls);
    if (mro == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(mro) && cvm_as_obj(mro)->kind == CVM_OBJ_TUPLE) {
        CvmTuple *mt = (CvmTuple *)cvm_as_obj(mro);
        bool passed_self = (sup->this_class == NULL);
        for (uint32_t i = 0; i < mt->len; i++) {
            CvmValue entry = mt->items[i];
            if (!passed_self) {
                if (cvm_is_obj(entry) && cvm_as_obj(entry)->kind == CVM_OBJ_TYPE &&
                    (CvmType *)cvm_as_obj(entry) == sup->this_class) {
                    passed_self = true;
                } else if (cvm_is_obj(entry) && cvm_as_obj(entry)->kind == CVM_OBJ_GO_PROXY &&
                           sup->this_class != NULL) {
                    CvmValue k_name = make_cstr(vm, "__name__");
                    CvmValue ename = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(entry), k_name);
                    cvm_decref(vm, k_name);
                    if (ename != CVM_UNBOUND) {
                        bool eq = cvm_val_equal(ename, sup->this_class->name);
                        cvm_decref(vm, ename);
                        if (eq) passed_self = true;
                    } else if (vm->exc_pending) {
                        cvm_clear_exception(vm);
                    }
                }
                continue;
            }
            if (cvm_is_obj(entry) && cvm_as_obj(entry)->kind == CVM_OBJ_GO_PROXY) {
                CvmValue r = super_getattr_go_proxy_base(vm, sup, entry, name);
                if (r != CVM_UNBOUND) {
                    cvm_decref(vm, mro);
                    return r;
                }
            } else if (cvm_is_obj(entry) && cvm_as_obj(entry)->kind == CVM_OBJ_TYPE) {
                CvmType *et = (CvmType *)cvm_as_obj(entry);
                if (et != vm->type_object && et->dict != NULL) {
                    CvmValue found = CVM_UNBOUND;
                    if (cvm_dict_get(et->dict, name, &found)) {
                        CvmValue out = CVM_UNBOUND;
                        if (descr_get(vm, found, sup->obj, sup->obj_type, &out)) {
                            cvm_decref(vm, mro);
                            return out;
                        }
                        cvm_incref(found);
                        cvm_decref(vm, mro);
                        return found;
                    }
                }
                if (et->bases != NULL) {
                    for (uint32_t bi = 0; bi < et->bases->len; bi++) {
                        CvmValue r = super_getattr_go_proxy_base(vm, sup, et->bases->items[bi], name);
                        if (r != CVM_UNBOUND) {
                            cvm_decref(vm, mro);
                            return r;
                        }
                    }
                }
            }
        }
        /* For multiple-inheritance mixins whose subclass (mt[0]) holds the
         * Go-proxy base directly in its bases[] (e.g. HtmlElement(HtmlMixin,
         * ElementBase) where ElementBase in mro[] is a CvmType shadow). */
        if (mt->len > 0 && cvm_is_obj(mt->items[0]) && cvm_as_obj(mt->items[0])->kind == CVM_OBJ_TYPE) {
            CvmType *sub = (CvmType *)cvm_as_obj(mt->items[0]);
            if (sub->bases != NULL) {
                for (uint32_t bi = 0; bi < sub->bases->len; bi++) {
                    CvmValue bv = sub->bases->items[bi];
                    if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY) {
                        CvmValue r = super_getattr_go_proxy_base(vm, sup, bv, name);
                        if (r != CVM_UNBOUND) {
                            cvm_decref(vm, mro);
                            return r;
                        }
                    }
                }
            }
        }
    }
    cvm_decref(vm, mro);
    return CVM_UNBOUND;
}

static CvmValue super_getattr(CvmVM *vm, CvmSuper *sup, CvmValue name) {
    if (sup->obj_type == NULL || sup->obj_type->mro == NULL) {
        cvm_set_exception(vm, "AttributeError", "super object has no attribute");
        return CVM_UNBOUND;
    }
    CvmTuple *mro = sup->obj_type->mro;
    uint16_t n = mro->len;
    uint32_t start = n;
    for (uint32_t i = 0; i < n; i++) {
        if ((CvmType *)cvm_as_obj(mro->items[i]) == sup->this_class) {
            start = i + 1U;
            break;
        }
    }
    for (uint32_t i = start; i < n; i++) {
        CvmType *c = (CvmType *)cvm_as_obj(mro->items[i]);
        if (c == vm->type_object && cvm_is_obj(sup->obj) && !val_eq_cstr(name, "__init_subclass__")) {
            if (cvm_as_obj(sup->obj)->kind == CVM_OBJ_INSTANCE) {
                CvmValue bv = ((CvmInstance *)cvm_as_obj(sup->obj))->base_val;
                if (bv != CVM_UNBOUND && cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY) {
                    return cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(bv), name);
                }
            } else if (cvm_as_obj(sup->obj)->kind == CVM_OBJ_TYPE) {
                CvmType *st = (CvmType *)cvm_as_obj(sup->obj);
                if (st->bases != NULL) {
                    for (uint32_t bi = 0; bi < st->bases->len; bi++) {
                        CvmValue bv = st->bases->items[bi];
                        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY) {
                            CvmValue pv = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(bv), name);
                            if (pv != CVM_UNBOUND) return pv;
                            cvm_clear_exception(vm);
                        }
                    }
                }
            } else if (cvm_as_obj(sup->obj)->kind == CVM_OBJ_GO_PROXY) {
                CvmValue r = super_getattr_go_proxy(vm, sup, name);
                if (r != CVM_UNBOUND) return r;
            }
        }
        if (c->dict != NULL) {
            CvmValue found = CVM_UNBOUND;
            if (cvm_dict_get(c->dict, name, &found)) {
                CvmValue bind_obj = (cvm_is_obj(sup->obj) &&
                                     (CvmType *)cvm_as_obj(sup->obj) == sup->obj_type)
                                        ? CVM_UNBOUND
                                        : sup->obj;
                CvmValue out = CVM_UNBOUND;
                if (descr_get(vm, found, bind_obj, sup->obj_type, &out)) {
                    return out;
                }
                cvm_incref(found);
                return found;
            }
        }
    }
    if (cvm_is_obj(sup->obj) && cvm_as_obj(sup->obj)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(sup->obj))->base_val;
        if (bv != CVM_UNBOUND && cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY) {
            return cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(bv), name);
        }
    }
    if (cvm_is_obj(sup->obj) && cvm_as_obj(sup->obj)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue r = super_getattr_go_proxy(vm, sup, name);
        if (r != CVM_UNBOUND) return r;
    }
    cvm_set_exception(vm, "AttributeError", "'super' object has no attribute");
    return CVM_UNBOUND;
}

static CvmValue descr_m_get(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs);

static CvmValue code_m_attr_stub(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)args; (void)argc; (void)kw;
    return CVM_NONE;
}

static CvmValue code_m_replace(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_CODE) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a code object");
        return CVM_UNBOUND;
    }
    if (argc > 1) {
        cvm_set_exception(vm, "TypeError", "code.replace() takes no positional arguments");
        return CVM_UNBOUND;
    }
    CvmCodeObject *src = (CvmCodeObject *)cvm_as_obj(args[0]);
    CvmCodeObject *co = cvm_code_clone(vm, src);
    if (kw != NULL) {
        uint32_t n = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kw, i, &k, &v)) continue;
            char kt[8];
            const char *kp = NULL;
            uint32_t kl = 0;
            if (!cvm_str_view(k, kt, &kp, &kl)) continue;
            if (kl == 7 && memcmp(kp, "co_name", 7) == 0) {
                /* Preserve qualname (CPython code.replace(co_name=...)
                 * leaves co_qualname unchanged, even when it fell back
                 * to the old name). */
                CvmValue old_name = co->name;
                bool pin_qual = (co->qualname == CVM_NONE || co->qualname == CVM_UNBOUND ||
                                 co->qualname == old_name);
                if (pin_qual) cvm_incref(old_name);
                cvm_incref(v);
                cvm_decref(vm, co->name);
                co->name = v;
                if (pin_qual) {
                    cvm_decref(vm, co->qualname);
                    co->qualname = old_name;
                }
            } else if (kl == 11 && memcmp(kp, "co_qualname", 11) == 0) {
                cvm_incref(v);
                cvm_decref(vm, co->qualname);
                co->qualname = v;
            } else if (kl == 11 && memcmp(kp, "co_filename", 11) == 0) {
                cvm_incref(v);
                cvm_decref(vm, co->filename);
                co->filename = v;
            } else if (kl == 14 && memcmp(kp, "co_firstlineno", 14) == 0) {
                int64_t ln = 0;
                if (cvm_val_as_i64(v, &ln)) co->first_lineno = (uint16_t)ln;
            } else if (kl == 9 && memcmp(kp, "co_consts", 9) == 0) {
                CvmValue it = cvm_get_iter(vm, v);
                if (it == CVM_UNBOUND) {
                    cvm_decref(vm, cvm_from_obj(co));
                    return CVM_UNBOUND;
                }
                CvmValue *new_consts = NULL;
                uint32_t ncap = 0, ncount = 0;
                for (;;) {
                    bool ex = false;
                    CvmValue item = cvm_iter_next(vm, it, &ex);
                    if (ex) break;
                    if (item == CVM_UNBOUND) break;
                    if (ncount == ncap) {
                        uint32_t ncap2 = ncap ? ncap * 2U : 8U;
                        CvmValue *nb = (CvmValue *)realloc(new_consts, (size_t)ncap2 * sizeof(CvmValue));
                        if (!nb) abort();
                        new_consts = nb;
                        ncap = ncap2;
                    }
                    new_consts[ncount++] = item; /* transfer owned ref */
                }
                cvm_decref(vm, it);
                if (vm->exc_pending) {
                    for (uint32_t j = 0; j < ncount; j++) cvm_decref(vm, new_consts[j]);
                    free(new_consts);
                    cvm_decref(vm, cvm_from_obj(co));
                    return CVM_UNBOUND;
                }
                for (uint32_t j = 0; j < co->consts_len; j++) cvm_decref(vm, co->consts[j]);
                free(co->consts);
                co->consts = new_consts;
                co->consts_len = ncount;
            } else {
                char buf[128];
                snprintf(buf, sizeof(buf), "code.replace() got an unexpected keyword argument '%.*s'",
                         (int)(kl < 40 ? kl : 40), kp);
                cvm_decref(vm, cvm_from_obj(co));
                cvm_set_exception(vm, "TypeError", buf);
                return CVM_UNBOUND;
            }
        }
    }
    return cvm_from_obj(co);
}

static CvmValue code_m_co_positions(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_CODE) {
        return CVM_UNBOUND;
    }
    CvmCodeObject *co = (CvmCodeObject *)cvm_as_obj(args[0]);
    /* The line table stores only the start column of leaf instructions, not
     * full expression spans.  Reporting (col, col + 1) therefore draws bogus
     * one-character traceback carets.  Single-line code objects omit
     * column positions so tracebacks keep the no-caret rendering; multi-line
     * objects expose a line-wide span, preserving Rich's last_instruction
     * metadata without inventing partial-expression highlights. */
    bool multiline = false;
    if (co->line_table != NULL) {
        uint32_t first_line = 0;
        for (uint32_t s = 0; s < co->line_len; s++) {
            uint32_t sl = co->line_table[s].line;
            if (sl == 0) continue;
            if (first_line == 0) {
                first_line = sl;
            } else if (sl != first_line) {
                multiline = true;
                break;
            }
        }
    }
    CvmTuple *outer = cvm_tuple_new(vm, co->code_len);
    for (uint32_t i = 0; i < co->code_len; i++) {
        int64_t ln = (int64_t)cvm_code_ip_to_lineno(co, i);
        CvmTuple *pos = cvm_tuple_new(vm, 4);
        pos->items[0] = cvm_from_smi(ln);
        pos->items[1] = cvm_from_smi(ln);
        if (multiline) {
            pos->items[2] = cvm_from_smi(0);
            pos->items[3] = cvm_from_smi((int64_t)UINT32_MAX);
        } else {
            pos->items[2] = CVM_NONE;
            pos->items[3] = CVM_NONE;
        }
        outer->items[i] = cvm_from_obj(pos);
    }
    CvmValue it = cvm_get_iter(vm, cvm_from_obj(outer));
    cvm_decref(vm, cvm_from_obj(outer));
    return it;
}

/* Generic context-manager fallback for instances of Go-host proxy
 * subclasses (e.g. zipfile._ZipWriteFile(io.IOBase)) whose mirrored Go
 * base counterpart was declined: __enter__ returns self, __exit__ calls
 * close() when present (io.IOBase semantics). */
static CvmValue ctx_m_enter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "__enter__() missing self");
        return CVM_UNBOUND;
    }
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue ctx_m_exit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "__exit__() missing self");
        return CVM_UNBOUND;
    }
    CvmValue kc = make_cstr(vm, "close");
    CvmValue close_fn = cvm_getattr(vm, args[0], kc);
    cvm_decref(vm, kc);
    if (close_fn == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return CVM_NONE;
    }
    CvmValue r = cvm_call_value(vm, close_fn, NULL, 0, NULL);
    cvm_decref(vm, close_fn);
    if (r == CVM_UNBOUND) return CVM_UNBOUND;
    cvm_decref(vm, r);
    return CVM_NONE;
}

CVM_PRESERVE_MOST static CvmValue cvm_memoryview_getattr_all(CvmVM *vm, CvmMemoryView *mv, CvmValue name) {
    uint32_t mv_itemsize = mv->hdr.aux & 0xFFU;
    if (mv_itemsize == 0) mv_itemsize = 1;
    if (val_eq_cstr(name, "itemsize")) {
        return cvm_from_smi((int64_t)mv_itemsize);
    }
    if (val_eq_cstr(name, "nbytes")) {
        return cvm_from_smi(mv->len * (int64_t)mv_itemsize);
    }
    if (val_eq_cstr(name, "format")) {
        char fmtcode = (char)((mv->hdr.aux >> 8) & 0xFFU);
        if (fmtcode == 0) fmtcode = 'B';
        char fbuf[2] = { fmtcode, '\0' };
        return cvm_string_new(vm, fbuf, 1);
    }
    if (val_eq_cstr(name, "ndim")) {
        return cvm_from_smi(1);
    }
    if (val_eq_cstr(name, "readonly")) {
        return cvm_from_bool(mv->readonly != 0);
    }
    if (val_eq_cstr(name, "shape")) {
        CvmTuple *t = cvm_tuple_new(vm, 1);
        t->items[0] = cvm_from_smi(mv->len);
        return cvm_from_obj((void *)t);
    }
    if (val_eq_cstr(name, "strides")) {
        CvmTuple *t = cvm_tuple_new(vm, 1);
        t->items[0] = cvm_from_smi(mv->stride);
        return cvm_from_obj((void *)t);
    }
    if (val_eq_cstr(name, "c_contiguous") || val_eq_cstr(name, "f_contiguous") ||
        val_eq_cstr(name, "contiguous")) {
        if (mv->released) {
            cvm_set_exception(vm, "ValueError", "operation forbidden on released memoryview object");
            return CVM_UNBOUND;
        }
        return cvm_from_bool(mv->stride == 1 || mv->stride == (int64_t)mv_itemsize);
    }
    if (val_eq_cstr(name, "obj")) {
        if (mv->released) {
            cvm_set_exception(vm, "ValueError", "operation forbidden on released memoryview object");
            return CVM_UNBOUND;
        }
        cvm_incref(mv->owner);
        return mv->owner;
    }
    return CVM_UNBOUND;
}

CVM_PRESERVE_MOST static CvmValue cvm_member_descr_getattr(CvmVM *vm, CvmMemberDescr *m,
                                                         CvmValue obj, CvmValue name) {
    if (val_eq_cstr(name, "__name__") || val_eq_cstr(name, "__qualname__")) {
        cvm_incref(m->name);
        return m->name;
    }
    if (val_eq_cstr(name, "__objclass__") && m->owner != NULL) {
        cvm_incref(cvm_from_obj(m->owner));
        return cvm_from_obj(m->owner);
    }
    if (val_eq_cstr(name, "__get__")) {
        CvmMethodDescr *md = cvm_method_descr_new(vm, descr_m_get, name, NULL);
        CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(md), obj);
        cvm_decref(vm, cvm_from_obj(md));
        return cvm_from_obj(bm);
    }
    return CVM_UNBOUND;
}

CVM_PRESERVE_MOST static CvmValue cvm_generator_getattr_extra(CvmVM *vm, CvmGenerator *g, CvmValue name) {
    if (val_eq_cstr(name, "cr_state")) {
        const char *s = "CORO_SUSPENDED";
        switch (g->state) {
        case CVM_GEN_CREATED:   s = "CORO_CREATED"; break;
        case CVM_GEN_RUNNING:   s = "CORO_RUNNING"; break;
        case CVM_GEN_SUSPENDED: s = "CORO_SUSPENDED"; break;
        case CVM_GEN_CLOSED:    s = "CORO_CLOSED"; break;
        default: break;
        }
        return cvm_string_new(vm, s, (uint32_t)strlen(s));
    }
    if (val_eq_cstr(name, "cr_running") || val_eq_cstr(name, "ag_running") ||
        val_eq_cstr(name, "gi_running")) {
        return cvm_from_bool(g->state == CVM_GEN_RUNNING);
    }
    if (val_eq_cstr(name, "gi_suspended") || val_eq_cstr(name, "cr_await") ||
        val_eq_cstr(name, "gi_yieldfrom") || val_eq_cstr(name, "ag_await") ||
        val_eq_cstr(name, "gi_frame") || val_eq_cstr(name, "cr_frame") ||
        val_eq_cstr(name, "ag_frame")) {
        return CVM_NONE;
    }
    if (val_eq_cstr(name, "gi_code") || val_eq_cstr(name, "cr_code") ||
        val_eq_cstr(name, "ag_code")) {
        if (g->code != NULL) {
            cvm_incref(cvm_from_obj(g->code));
            return cvm_from_obj(g->code);
        }
        return CVM_NONE;
    }
    if (val_eq_cstr(name, "gi_qualname") || val_eq_cstr(name, "cr_qualname") ||
        val_eq_cstr(name, "ag_qualname")) {
        if (g->code != NULL && g->code->qualname != CVM_UNBOUND && g->code->qualname != CVM_NONE) {
            cvm_incref(g->code->qualname);
            return g->code->qualname;
        }
        return CVM_NONE;
    }
    if (val_eq_cstr(name, "gi_name") || val_eq_cstr(name, "cr_name") ||
        val_eq_cstr(name, "ag_name")) {
        if (g->code != NULL) {
            cvm_incref(g->code->name);
            return g->code->name;
        }
        return CVM_NONE;
    }
    return CVM_UNBOUND;
}

CVM_PRESERVE_MOST static CvmValue cvm_instance_doc_from_base(CvmVM *vm, CvmInstance *inst, CvmValue name) {
    if (inst->base_val == CVM_UNBOUND || !cvm_is_obj(inst->base_val) ||
        cvm_as_obj(inst->base_val)->kind != CVM_OBJ_PROPERTY) {
        return CVM_UNBOUND;
    }
    return cvm_getattr(vm, inst->base_val, name);
}

CVM_PRESERVE_MOST static bool cvm_go_reflection_attr_skip(CvmValue name) {
    char rtmp[8]; const char *rp = NULL; uint32_t rl = 0;
    if (!cvm_str_view(name, rtmp, &rp, &rl)) return false;
    return (rl == 8 && memcmp(rp, "__dict__", 8) == 0) ||
           (rl == 7 && memcmp(rp, "__mro__", 7) == 0) ||
           (rl == 9 && memcmp(rp, "__bases__", 9) == 0) ||
           (rl == 8 && memcmp(rp, "__base__", 8) == 0) ||
           (rl == 14 && memcmp(rp, "__subclasses__", 14) == 0) ||
           (rl == 8 && memcmp(rp, "__name__", 8) == 0) ||
           (rl == 12 && memcmp(rp, "__qualname__", 12) == 0) ||
           (rl == 10 && memcmp(rp, "__module__", 10) == 0);
}

CVM_PRESERVE_MOST static CvmValue cvm_proxy_getattr_base(CvmVM *vm, CvmGoProxy *p, CvmValue name) {
    if (cvm_go_reflection_attr_skip(name)) return CVM_UNBOUND;
    return cvm_proxy_getattr(vm, p, name);
}

CVM_PRESERVE_MOST static CvmValue cvm_instance_lookup_general(CvmVM *vm, CvmValue obj, CvmValue name, bool raw);

CVM_PRESERVE_MOST static CvmValue cvm_misc_getattr_all(CvmVM *vm, CvmObjHeader *h,
                                                         CvmValue obj, CvmValue name) {
        if (h->kind == CVM_OBJ_SLICE) {
            CvmSlice *sl = (CvmSlice *)h;
            if (val_eq_cstr(name, "start")) { cvm_incref(sl->start); return sl->start; }
            if (val_eq_cstr(name, "stop")) { cvm_incref(sl->stop); return sl->stop; }
            if (val_eq_cstr(name, "step")) { cvm_incref(sl->step); return sl->step; }
            if (val_eq_cstr(name, "indices")) {
                CvmMethodDescr *md = cvm_method_descr_new(vm, slice_m_indices, name, NULL);
                CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(md), obj);
                cvm_decref(vm, cvm_from_obj(md));
                return cvm_from_obj(bm);
            }
        }

        if (h->kind == CVM_OBJ_SUPER) {
            return super_getattr(vm, (CvmSuper *)h, name);
        }

        if (h->kind == CVM_OBJ_EXC) {
            return cvm_exc_getattr(vm, (CvmException *)h, name);
        }

        if (h->kind == CVM_OBJ_TRACEBACK) {
            return cvm_tb_getattr(vm, (CvmTraceback *)h, name);
        }
    return CVM_UNBOUND;
}

CVM_PRESERVE_MOST static CvmValue cvm_module_getattr_all(CvmVM *vm, CvmValue obj, CvmValue name) {
    CvmModule *m = (CvmModule *)cvm_as_obj(obj);
                if (val_eq_cstr(name, "__class__")) {
                    CvmType *mt = vm->type_module ? vm->type_module : vm->type_object;
                    cvm_incref(cvm_from_obj(mt));
                    return cvm_from_obj(mt);
                }
                if (val_eq_cstr(name, "__dict__")) {
                    CvmValue k_mat = make_cstr(vm, "_fython_lazy_materialize");
                    CvmValue mat_fn = CVM_UNBOUND;
                    if (cvm_dict_get_str(m->dict, k_mat, &mat_fn) && mat_fn != CVM_UNBOUND) {
                        cvm_incref(mat_fn);
                        cvm_dict_del(vm, m->dict, k_mat);
                        CvmValue r = cvm_call_value(vm, mat_fn, NULL, 0, NULL);
                        cvm_decref(vm, mat_fn);
                        if (r == CVM_UNBOUND && vm->exc_pending) {
                            cvm_decref(vm, k_mat);
                            return CVM_UNBOUND;
                        }
                        if (r != CVM_UNBOUND) cvm_decref(vm, r);
                    }
                    cvm_decref(vm, k_mat);
                    cvm_incref(cvm_from_obj(m->dict));
                    return cvm_from_obj(m->dict);
                }
                if (val_eq_cstr(name, "__name__")) {
                    cvm_incref(m->name);
                    return m->name;
                }
                /* _collections.defaultdict: return the native type so container
                 * identity is preserved (the Go-host defaultdict round-trips
                 * list values across the bridge as copies). Intercepted here
                 * rather than stored in the module dict. */
                if (vm->type_defaultdict != NULL && val_eq_cstr(name, "defaultdict")) {
                    char mtmp2[8];
                    const char *mp2 = NULL;
                    uint32_t ml2 = 0;
                    if (cvm_str_view(m->name, mtmp2, &mp2, &ml2) && ml2 == 12 &&
                        memcmp(mp2, "_collections", 12) == 0) {
                        cvm_incref(cvm_from_obj(vm->type_defaultdict));
                        return cvm_from_obj(vm->type_defaultdict);
                    }
                }
                /* _collections.deque / collections.deque: return the native
                 * type (same zero-leak intercept pattern as defaultdict:
                 * never stored in the module dict). */
                if (vm->type_deque != NULL && val_eq_cstr(name, "deque")) {
                    char mtmp3[16];
                    const char *mp3 = NULL;
                    uint32_t ml3 = 0;
                    if (cvm_str_view(m->name, mtmp3, &mp3, &ml3) &&
                        ((ml3 == 12 && memcmp(mp3, "_collections", 12) == 0) ||
                         (ml3 == 11 && memcmp(mp3, "collections", 11) == 0))) {
                        cvm_incref(cvm_from_obj(vm->type_deque));
                        return cvm_from_obj(vm->type_deque);
                    }
                }
                CvmValue v = CVM_UNBOUND;
                if (cvm_dict_get_str(m->dict, name, &v)) {
                    cvm_incref(v);
                    return v;
                }
                /* sys.meta_path and other Go-host sys extras: fill lazily on
                 * first access so Cold Startup stays pure-C. */
                {
                    char nmt[8];
                    const char *nmp = NULL;
                    uint32_t nml = 0;
                    if (vm->go_sys_extras != NULL && !vm->sys_extras_loaded &&
                        cvm_str_view(m->name, nmt, &nmp, &nml) && nml == 3 &&
                        memcmp(nmp, "sys", 3) == 0) {
                        vm->sys_extras_loaded = 1;
                        vm->go_sys_extras(vm->vm_id);
                        if (cvm_dict_get_str(m->dict, name, &v)) {
                            cvm_incref(v);
                            return v;
                        }
                        if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") == 0) {
                            cvm_clear_exception(vm);
                        }
                    }
                }
                /* Lazy __spec__/__loader__/__cached__ construction. */
                if (val_eq_cstr(name, "__spec__") || val_eq_cstr(name, "__loader__") ||
                    val_eq_cstr(name, "__cached__")) {
                    if (cvm_module_make_spec(vm, m) && cvm_dict_get_str(m->dict, name, &v)) {
                        cvm_incref(v);
                        return v;
                    }
                }
                /* PEP 562: module-level __getattr__(name) */
                if (!val_eq_cstr(name, "__getattr__")) {
                    CvmValue k_ga = make_cstr(vm, "__getattr__");
                    CvmValue ga_fn = CVM_UNBOUND;
                    bool has_ga = cvm_dict_get(m->dict, k_ga, &ga_fn);
                    cvm_decref(vm, k_ga);
                    if (has_ga && ga_fn != CVM_UNBOUND) {
                        cvm_incref(ga_fn);
                        CvmValue ga_args[1] = { name };
                        CvmValue ga_res = cvm_call_value(vm, ga_fn, ga_args, 1, NULL);
                        cvm_decref(vm, ga_fn);
                        if (ga_res != CVM_UNBOUND && !vm->exc_pending) {
                            CvmValue cached = CVM_UNBOUND;
                            if (cvm_dict_get_str(m->dict, name, &cached)) {
                                cvm_incref(cached);
                                cvm_decref(vm, ga_res);
                                return cached;
                            }
                        }
                        return ga_res;
                    }
                }
                {
                    CvmValue found = cvm_type_lookup_mro(vm->type_module, name);
                    if (found != CVM_UNBOUND) {
                        CvmValue out = CVM_UNBOUND;
                        if (descr_get(vm, found, obj, vm->type_module, &out)) return out;
                        if (vm->exc_pending) return CVM_UNBOUND;
                        cvm_incref(found);
                        return found;
                    }
                }
                char tmp[8]; const char *p = NULL; uint32_t l = 0;
                if (cvm_str_view(name, tmp, &p, &l)) {
                    char buf[192];
                    char mtmp[8]; const char *mp = "module"; uint32_t ml = 6;
                    cvm_str_view(m->name, mtmp, &mp, &ml);
                    snprintf(buf, sizeof(buf), "module '%.*s' has no attribute '%.*s'",
                             (int)(ml < 60 ? ml : 60), mp, (int)(l < 80 ? l : 80), p);
                    cvm_set_exception(vm, "AttributeError", buf);
                } else {
                    cvm_set_exception(vm, "AttributeError", "module has no such attribute");
                }
                return CVM_UNBOUND;
}

CVM_PRESERVE_MOST static CvmValue cvm_misc2_getattr_all(CvmVM *vm, CvmObjHeader *h,
                                                          CvmValue obj, CvmValue name) {
        if (h->kind == CVM_OBJ_METHOD_DESCR) {
            if (val_eq_cstr(name, "__get__")) {
                CvmMethodDescr *md = cvm_method_descr_new(vm, descr_m_get, name, NULL);
                CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(md), obj);
                cvm_decref(vm, cvm_from_obj(md));
                return cvm_from_obj(bm);
            }
            if (val_eq_cstr(name, "__name__")) {
                CvmValue mn = ((CvmMethodDescr *)h)->name;
                cvm_incref(mn);
                return mn;
            }
        }
        if (h->kind == CVM_OBJ_BUILTIN_FN) {
            if (val_eq_cstr(name, "__name__") || val_eq_cstr(name, "__qualname__")) {
                CvmValue bn = ((CvmBuiltinFn *)h)->name;
                cvm_incref(bn);
                return bn;
            }
            if (val_eq_cstr(name, "__module__")) {
                CvmValue mv = ((CvmBuiltinFn *)h)->module;
                if (mv != CVM_UNBOUND) {
                    cvm_incref(mv);
                    return mv;
                }
                return make_cstr(vm, "builtins");
            }
            if (val_eq_cstr(name, "__doc__")) {
                return CVM_NONE;
            }
            if (val_eq_cstr(name, "__get__")) {
                CvmMethodDescr *md = cvm_method_descr_new(vm, descr_m_get, name, NULL);
                CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(md), obj);
                cvm_decref(vm, cvm_from_obj(md));
                return cvm_from_obj(bm);
            }
        }
        if (h->kind == CVM_OBJ_STATICMETHOD || h->kind == CVM_OBJ_CLASSMETHOD) {
            CvmValue wrapped = (h->kind == CVM_OBJ_STATICMETHOD)
                                   ? ((CvmStaticMethod *)h)->callable
                                   : ((CvmClassMethod *)h)->callable;
            if (val_eq_cstr(name, "__func__") || val_eq_cstr(name, "__wrapped__")) {
                cvm_incref(wrapped);
                return wrapped;
            }
            if (val_eq_cstr(name, "__isabstractmethod__") || val_eq_cstr(name, "__name__") ||
                val_eq_cstr(name, "__qualname__") || val_eq_cstr(name, "__doc__")) {
                return cvm_getattr(vm, wrapped, name);
            }
        }
        if (h->kind == CVM_OBJ_PARTIAL) {
            CvmPartial *p = (CvmPartial *)h;
            if (val_eq_cstr(name, "func")) {
                cvm_incref(p->func);
                return p->func;
            }
            if (val_eq_cstr(name, "args")) {
                cvm_incref(cvm_from_obj(p->args));
                return cvm_from_obj(p->args);
            }
            if (val_eq_cstr(name, "keywords")) {
                cvm_incref(cvm_from_obj(p->keywords));
                return cvm_from_obj(p->keywords);
            }
            if (val_eq_cstr(name, "__dict__")) {
                if (p->attrs == NULL) p->attrs = cvm_dict_new(vm, 4);
                cvm_incref(cvm_from_obj(p->attrs));
                return cvm_from_obj(p->attrs);
            }
            if (p->attrs != NULL) {
                CvmValue v = CVM_UNBOUND;
                if (cvm_dict_get(p->attrs, name, &v)) {
                    cvm_incref(v);
                    return v;
                }
            }
        }
        if (h->kind == CVM_OBJ_LRU_CACHE) {
            CvmLRUCache *c = (CvmLRUCache *)h;
            if (val_eq_cstr(name, "__dict__")) {
                if (c->attrs == NULL) c->attrs = cvm_dict_new(vm, 8);
                cvm_incref(cvm_from_obj(c->attrs));
                return cvm_from_obj(c->attrs);
            }
            if (c->attrs != NULL) {
                CvmValue v = CVM_UNBOUND;
                if (cvm_dict_get(c->attrs, name, &v)) {
                    cvm_incref(v);
                    return v;
                }
            }
            if (val_eq_cstr(name, "__wrapped__")) {
                cvm_incref(c->user_func);
                return c->user_func;
            }
        }
        if (h->kind == CVM_OBJ_BOUND_METHOD) {
            CvmBoundMethod *bm = (CvmBoundMethod *)h;
            if (val_eq_cstr(name, "__func__")) { cvm_incref(bm->func); return bm->func; }
            if (val_eq_cstr(name, "__self__")) { cvm_incref(bm->self); return bm->self; }
            if (val_eq_cstr(name, "__name__") || val_eq_cstr(name, "__qualname__") || val_eq_cstr(name, "__doc__")) {
                CvmValue fname = (val_eq_cstr(name, "__doc__")) ? CVM_NONE : CVM_UNBOUND;
                if (cvm_is_obj(bm->func)) {
                    uint8_t fk = cvm_as_obj(bm->func)->kind;
                    if (fk == CVM_OBJ_FUNC) {
                        const CvmFunc *fn2 = (const CvmFunc *)cvm_as_obj(bm->func);
                        if (val_eq_cstr(name, "__doc__")) fname = CVM_NONE;
                        else fname = fn2->name;
                    } else if (fk == CVM_OBJ_BUILTIN_FN) {
                        fname = ((const CvmBuiltinFn *)cvm_as_obj(bm->func))->name;
                    } else if (fk == CVM_OBJ_METHOD_DESCR) {
                        fname = ((const CvmMethodDescr *)cvm_as_obj(bm->func))->name;
                    }
                }
                if (fname == CVM_UNBOUND) {
                    cvm_set_exception(vm, "AttributeError", "method object has no attribute");
                    return CVM_UNBOUND;
                }
                cvm_incref(fname);
                return fname;
            }
            if (val_eq_cstr(name, "__code__") || val_eq_cstr(name, "__defaults__") ||
                val_eq_cstr(name, "__kwdefaults__") || val_eq_cstr(name, "__annotations__") ||
                val_eq_cstr(name, "__annotate__") || val_eq_cstr(name, "__globals__") ||
                val_eq_cstr(name, "__closure__") || val_eq_cstr(name, "__dict__")) {
                return cvm_getattr(vm, bm->func, name);
            }
            /* Remaining attributes forward to the underlying function
             * (CPython method_getattro semantics). */
            return cvm_getattr(vm, bm->func, name);
        }
        if (h->kind == CVM_OBJ_CELL) {
            if (val_eq_cstr(name, "cell_contents")) {
                CvmCell *c = (CvmCell *)h;
                if (c->val == CVM_UNBOUND) {
                    cvm_set_exception(vm, "ValueError", "Cell is empty");
                    return CVM_UNBOUND;
                }
                cvm_incref(c->val);
                return c->val;
            }
        }
    return CVM_UNBOUND;
}

__attribute__((noinline))
static CvmValue cvm_try_descr_getattr_fallback(CvmVM *vm, CvmType *tp, CvmValue obj, CvmValue name) {
    if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") == 0 &&
        (tp->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) == 0) {
        CvmValue fb = lookup_mro_cstr(vm, tp, "__getattr__");
        if (fb != CVM_UNBOUND) {
            cvm_clear_exception(vm);
            CvmValue args[2] = { obj, name };
            return cvm_call_value(vm, fb, args, 2, NULL);
        }
    }
    return CVM_UNBOUND;
}

static bool weakref_tp_allows_instance(CvmType *tp) {
    if (tp == NULL) return false;
    if ((tp->tp_flags & CVM_TPFLAG_HAS_SLOTS) == 0) return true;
    if (tp->slot_names == NULL) return false;
    for (uint16_t i = 0; i < tp->num_fixed_slots; i++) {
        char tmp[8];
        const char *p = NULL;
        uint32_t l = 0;
        if (cvm_str_view(tp->slot_names[i], tmp, &p, &l) &&
            ((l == 11 && memcmp(p, "__weakref__", 11) == 0) ||
             (l == 8 && memcmp(p, "__dict__", 8) == 0))) {
            return true;
        }
    }
    return false;
}

static bool weakref_tp_allows_dict(CvmType *tp) {
    return tp == NULL || (tp->tp_flags & CVM_TPFLAG_HAS_SLOTS) == 0;
}

static CvmValue cvm_getattr_impl(CvmVM *vm, CvmValue obj, CvmValue name, bool raw) {
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_GO_PROXY) {
        CvmGoProxy *gp = (CvmGoProxy *)cvm_as_obj(obj);
        if ((gp->proxy_flags & CVM_PROXY_FLAG_TYPING_GENERIC) != 0 &&
            val_eq_cstr(name, "__class_getitem__")) {
            CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, builtin_generic_class_getitem, name);
            CvmValue bm = cvm_from_obj(cvm_bound_method_new(vm, cvm_from_obj(bf), obj));
            cvm_decref(vm, cvm_from_obj(bf));
            return bm;
        }
        if (val_eq_cstr(name, "__class__")) {
            int is_type = cvm_proxy_isinstance(vm, obj, cvm_from_obj(vm->type_type));
            if (is_type == 1) {
                cvm_incref(cvm_from_obj(vm->type_type));
                return cvm_from_obj(vm->type_type);
            }
            if (is_type < 0) return CVM_UNBOUND;
        }
        return cvm_proxy_getattr(vm, gp, name);
    }

    if (val_eq_cstr(name, "__class__")) {
        CvmType *tp = cvm_val_type(vm, obj);
        /* A user-defined __class__ property shadows the type getset
         * (e.g. proxy objects pretending to be another class). */
        bool shadowed = false;
        if (tp != NULL) {
            CvmValue found = cvm_type_lookup_mro_vm(vm, tp, name);
            if (found != CVM_UNBOUND && cvm_is_obj(found) &&
                cvm_as_obj(found)->kind == CVM_OBJ_PROPERTY) {
                shadowed = true;
            }
        }
        if (!shadowed) {
            cvm_incref(cvm_from_obj(tp));
            return cvm_from_obj(tp);
        }
    }

    if (cvm_is_obj(obj)) {
        CvmObjHeader *h = cvm_as_obj(obj);

        if (h->kind == CVM_OBJ_SRE_PATTERN) {
            CvmValue r = cvm_sre_pattern_getattr(vm, (CvmSrePattern *)h, name);
            if (r != CVM_UNBOUND || vm->exc_pending) return r;
        }

        if (h->kind == CVM_OBJ_SRE_MATCH) {
            CvmValue r = cvm_sre_match_getattr(vm, (CvmSreMatch *)h, name);
            if (r != CVM_UNBOUND || vm->exc_pending) return r;
        }

        if (h->kind == CVM_OBJ_MEMORYVIEW) {
            CvmValue mr = cvm_memoryview_getattr_all(vm, (CvmMemoryView *)h, name);
            if (mr != CVM_UNBOUND || vm->exc_pending) return mr;
        }

        if (h->kind == CVM_OBJ_METHOD_DESCR || h->kind == CVM_OBJ_BUILTIN_FN ||
            h->kind == CVM_OBJ_STATICMETHOD || h->kind == CVM_OBJ_CLASSMETHOD ||
            h->kind == CVM_OBJ_PARTIAL || h->kind == CVM_OBJ_LRU_CACHE ||
            h->kind == CVM_OBJ_BOUND_METHOD || h->kind == CVM_OBJ_CELL) {
            CvmValue mr = cvm_misc2_getattr_all(vm, h, obj, name);
            if (mr != CVM_UNBOUND || vm->exc_pending) return mr;
        }

        if (h->kind == CVM_OBJ_SLICE || h->kind == CVM_OBJ_SUPER ||
            h->kind == CVM_OBJ_EXC || h->kind == CVM_OBJ_TRACEBACK) {
            CvmValue mr = cvm_misc_getattr_all(vm, h, obj, name);
            if (mr != CVM_UNBOUND || vm->exc_pending) return mr;
        }

        if (h->kind == CVM_OBJ_FRAME) {
            CvmFrameObj *fr = (CvmFrameObj *)h;
            if (val_eq_cstr(name, "f_code")) {
                CvmValue v = (fr->code != CVM_UNBOUND) ? fr->code : CVM_NONE;
                cvm_incref(v);
                return v;
            }
            if (val_eq_cstr(name, "f_globals")) {
                CvmValue v = (fr->globals != CVM_UNBOUND) ? fr->globals : CVM_NONE;
                cvm_incref(v);
                return v;
            }
            if (val_eq_cstr(name, "f_locals")) {
                CvmValue v = (fr->locals != CVM_UNBOUND) ? fr->locals
                             : (fr->globals != CVM_UNBOUND) ? fr->globals : CVM_NONE;
                cvm_incref(v);
                return v;
            }
            if (val_eq_cstr(name, "f_lineno")) {
                if (fr->lasti >= 0 && fr->code != CVM_UNBOUND && cvm_is_obj(fr->code) &&
                    cvm_as_obj(fr->code)->kind == CVM_OBJ_CODE) {
                    const CvmCodeObject *co = (const CvmCodeObject *)cvm_as_obj(fr->code);
                    uint32_t pc = (uint32_t)(fr->lasti / 2);
                    if (pc < co->code_len) {
                        return cvm_from_smi((int64_t)cvm_code_ip_to_lineno(co, pc));
                    }
                }
                return cvm_from_smi(fr->lineno);
            }
            if (val_eq_cstr(name, "f_lasti")) {
                return cvm_from_smi(fr->lasti);
            }
            if (val_eq_cstr(name, "f_back")) {
                CvmValue v = (fr->back != CVM_UNBOUND) ? fr->back : CVM_NONE;
                cvm_incref(v);
                return v;
            }
            if (val_eq_cstr(name, "f_trace")) {
                return CVM_NONE;
            }
            if (val_eq_cstr(name, "f_builtins")) {
                cvm_incref(cvm_from_obj(vm->builtins));
                return cvm_from_obj(vm->builtins);
            }
            if (val_eq_cstr(name, "f_trace_lines")) {
                return CVM_TRUE;
            }
            if (val_eq_cstr(name, "f_trace_opcodes")) {
                return CVM_FALSE;
            }
            if (val_eq_cstr(name, "f_generator")) {
                return CVM_NONE;
            }
            if (vm->type_frame != NULL) {
                CvmValue found = cvm_type_lookup_mro(vm->type_frame, name);
                if (found != CVM_UNBOUND) {
                    CvmValue out = CVM_UNBOUND;
                    if (descr_get(vm, found, obj, vm->type_frame, &out)) return out;
                    if (vm->exc_pending) return CVM_UNBOUND;
                    cvm_incref(found);
                    return found;
                }
            }
            cvm_set_exception(vm, "AttributeError", "'frame' object has no attribute");
            return CVM_UNBOUND;
        }

        if (h->kind == CVM_OBJ_MODULE) {
            return cvm_module_getattr_all(vm, obj, name);
        }

        if (h->kind == CVM_OBJ_PROPERTY) {
            CvmProperty *p = (CvmProperty *)h;
            if (val_eq_cstr(name, "getter")) {
                CvmMethodDescr *md = cvm_method_descr_new(vm, prop_getter_fn, name, NULL);
                CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(md), obj);
                cvm_decref(vm, cvm_from_obj(md));
                return cvm_from_obj(bm);
            }
            if (val_eq_cstr(name, "setter")) {
                CvmMethodDescr *md = cvm_method_descr_new(vm, prop_setter_fn, name, NULL);
                CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(md), obj);
                cvm_decref(vm, cvm_from_obj(md));
                return cvm_from_obj(bm);
            }
            if (val_eq_cstr(name, "deleter")) {
                CvmMethodDescr *md = cvm_method_descr_new(vm, prop_deleter_fn, name, NULL);
                CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(md), obj);
                cvm_decref(vm, cvm_from_obj(md));
                return cvm_from_obj(bm);
            }
            if (val_eq_cstr(name, "fget")) { cvm_incref(p->fget); return p->fget; }
            if (val_eq_cstr(name, "fset")) { cvm_incref(p->fset); return p->fset; }
            if (val_eq_cstr(name, "fdel")) { cvm_incref(p->fdel); return p->fdel; }
            if (val_eq_cstr(name, "__doc__")) { cvm_incref(p->doc); return p->doc; }
            if (val_eq_cstr(name, "__objclass__") && p->owner != CVM_NONE) {
                cvm_incref(p->owner);
                return p->owner;
            }
            if (val_eq_cstr(name, "__name__")) {
                CvmValue fg = p->fget;
                if (cvm_is_obj(fg)) {
                    uint8_t fk = cvm_as_obj(fg)->kind;
                    if (fk == CVM_OBJ_FUNC) {
                        CvmValue nm = ((CvmFunc *)cvm_as_obj(fg))->name;
                        cvm_incref(nm);
                        return nm;
                    }
                    if (fk == CVM_OBJ_BUILTIN_FN) {
                        CvmValue nm = ((CvmBuiltinFn *)cvm_as_obj(fg))->name;
                        cvm_incref(nm);
                        return nm;
                    }
                    if (fk == CVM_OBJ_BOUND_METHOD) {
                        CvmValue inner = ((CvmBoundMethod *)cvm_as_obj(fg))->func;
                        if (cvm_is_obj(inner) && cvm_as_obj(inner)->kind == CVM_OBJ_FUNC) {
                            CvmValue nm = ((CvmFunc *)cvm_as_obj(inner))->name;
                            cvm_incref(nm);
                            return nm;
                        }
                    }
                }
            }
        }

        if (h->kind == CVM_OBJ_METHOD_DESCR) {
            if (val_eq_cstr(name, "__get__")) {
                CvmMethodDescr *md = cvm_method_descr_new(vm, descr_m_get, name, NULL);
                CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(md), obj);
                cvm_decref(vm, cvm_from_obj(md));
                return cvm_from_obj(bm);
            }
            if (val_eq_cstr(name, "__name__")) {
                CvmValue mn = ((CvmMethodDescr *)h)->name;
                cvm_incref(mn);
                return mn;
            }
        }

        if (h->kind == CVM_OBJ_BUILTIN_FN) {
            if (val_eq_cstr(name, "__name__") || val_eq_cstr(name, "__qualname__")) {
                CvmValue bn = ((CvmBuiltinFn *)h)->name;
                cvm_incref(bn);
                return bn;
            }
            if (val_eq_cstr(name, "__module__")) {
                CvmValue mv = ((CvmBuiltinFn *)h)->module;
                if (mv != CVM_UNBOUND) {
                    cvm_incref(mv);
                    return mv;
                }
                return make_cstr(vm, "builtins");
            }
            if (val_eq_cstr(name, "__doc__")) {
                return CVM_NONE;
            }
            if (val_eq_cstr(name, "__get__")) {
                CvmMethodDescr *md = cvm_method_descr_new(vm, descr_m_get, name, NULL);
                CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(md), obj);
                cvm_decref(vm, cvm_from_obj(md));
                return cvm_from_obj(bm);
            }
        }

        if (h->kind == CVM_OBJ_STATICMETHOD || h->kind == CVM_OBJ_CLASSMETHOD) {
            CvmValue wrapped = (h->kind == CVM_OBJ_STATICMETHOD)
                                   ? ((CvmStaticMethod *)h)->callable
                                   : ((CvmClassMethod *)h)->callable;
            if (val_eq_cstr(name, "__func__") || val_eq_cstr(name, "__wrapped__")) {
                cvm_incref(wrapped);
                return wrapped;
            }
            if (val_eq_cstr(name, "__isabstractmethod__") || val_eq_cstr(name, "__name__") ||
                val_eq_cstr(name, "__qualname__") || val_eq_cstr(name, "__doc__")) {
                return cvm_getattr(vm, wrapped, name);
            }
        }

        if (h->kind == CVM_OBJ_PARTIAL) {
            CvmPartial *p = (CvmPartial *)h;
            if (val_eq_cstr(name, "func")) {
                cvm_incref(p->func);
                return p->func;
            }
            if (val_eq_cstr(name, "args")) {
                cvm_incref(cvm_from_obj(p->args));
                return cvm_from_obj(p->args);
            }
            if (val_eq_cstr(name, "keywords")) {
                cvm_incref(cvm_from_obj(p->keywords));
                return cvm_from_obj(p->keywords);
            }
            if (val_eq_cstr(name, "__dict__")) {
                if (p->attrs == NULL) p->attrs = cvm_dict_new(vm, 4);
                cvm_incref(cvm_from_obj(p->attrs));
                return cvm_from_obj(p->attrs);
            }
            if (p->attrs != NULL) {
                CvmValue v = CVM_UNBOUND;
                if (cvm_dict_get(p->attrs, name, &v)) {
                    cvm_incref(v);
                    return v;
                }
            }
        }

        if (h->kind == CVM_OBJ_LRU_CACHE) {
            CvmLRUCache *c = (CvmLRUCache *)h;
            if (val_eq_cstr(name, "__dict__")) {
                if (c->attrs == NULL) c->attrs = cvm_dict_new(vm, 8);
                cvm_incref(cvm_from_obj(c->attrs));
                return cvm_from_obj(c->attrs);
            }
            if (c->attrs != NULL) {
                CvmValue v = CVM_UNBOUND;
                if (cvm_dict_get(c->attrs, name, &v)) {
                    cvm_incref(v);
                    return v;
                }
            }
            if (val_eq_cstr(name, "__wrapped__")) {
                cvm_incref(c->user_func);
                return c->user_func;
            }
        }

        if (h->kind == CVM_OBJ_FUNC) {
            CvmFunc *fn = (CvmFunc *)h;
            if (fn->attrs != NULL) {
                CvmValue v = CVM_UNBOUND;
                if (cvm_dict_get(fn->attrs, name, &v)) {
                    cvm_incref(v);
                    return v;
                }
            }
            if (val_eq_cstr(name, "__name__")) { cvm_incref(fn->name); return fn->name; }
            if (val_eq_cstr(name, "__qualname__")) {
                CvmValue q = (fn->code != NULL && fn->code->qualname != CVM_UNBOUND && fn->code->qualname != CVM_NONE)
                                 ? fn->code->qualname : fn->name;
                cvm_incref(q);
                return q;
            }
            if (val_eq_cstr(name, "__doc__")) {
                if (fn->code != NULL && fn->code->consts_len > 0 &&
                    (cvm_is_sstr(fn->code->consts[0]) ||
                     (cvm_is_obj(fn->code->consts[0]) && cvm_as_obj(fn->code->consts[0])->kind == CVM_OBJ_STRING))) {
                    cvm_incref(fn->code->consts[0]);
                    return fn->code->consts[0];
                }
                return CVM_NONE;
            }
            if (val_eq_cstr(name, "__module__")) {
                if (fn->globals != NULL) {
                    CvmValue kn = make_cstr(vm, "__name__");
                    CvmValue mv = CVM_UNBOUND;
                    bool ok = cvm_dict_get(fn->globals, kn, &mv);
                    cvm_decref(vm, kn);
                    if (ok) { cvm_incref(mv); return mv; }
                }
                return CVM_NONE;
            }
            if (val_eq_cstr(name, "__defaults__")) {
                if (fn->defaults != NULL) { cvm_incref(cvm_from_obj(fn->defaults)); return cvm_from_obj(fn->defaults); }
                return CVM_NONE;
            }
            if (val_eq_cstr(name, "__kwdefaults__")) {
                if (fn->kwdefaults != NULL) { cvm_incref(cvm_from_obj(fn->kwdefaults)); return cvm_from_obj(fn->kwdefaults); }
                return CVM_NONE;
            }
            if (val_eq_cstr(name, "__code__") && fn->code != NULL) {
                cvm_incref(cvm_from_obj(fn->code));
                return cvm_from_obj(fn->code);
            }
            if (val_eq_cstr(name, "__globals__") && fn->globals != NULL) {
                cvm_incref(cvm_from_obj(fn->globals));
                return cvm_from_obj(fn->globals);
            }
            if (val_eq_cstr(name, "__builtins__")) {
                cvm_incref(cvm_from_obj(vm->builtins));
                return cvm_from_obj(vm->builtins);
            }
            if (val_eq_cstr(name, "__closure__")) {
                if (fn->closure != NULL) { cvm_incref(cvm_from_obj(fn->closure)); return cvm_from_obj(fn->closure); }
                return CVM_NONE;
            }
            if (val_eq_cstr(name, "__type_params__")) {
                return cvm_from_obj(cvm_tuple_new(vm, 0));
            }
            if (val_eq_cstr(name, "__annotations__")) {
                if (fn->attrs != NULL) {
                    CvmValue kann = make_cstr(vm, "__annotate__");
                    CvmValue ann = CVM_UNBOUND;
                    bool has_ann = cvm_dict_get(fn->attrs, kann, &ann);
                    cvm_decref(vm, kann);
                    if (has_ann && ann != CVM_UNBOUND && ann != CVM_NONE) {
                        CvmValue one = cvm_from_smi(1);
                        CvmValue res = cvm_call_value(vm, ann, &one, 1, NULL);
                        if (res == CVM_UNBOUND) return CVM_UNBOUND;
                        if (!cvm_is_obj(res) || cvm_as_obj(res)->kind != CVM_OBJ_DICT) {
                            CvmType *rt = cvm_val_type(vm, res);
                            char rtmp[8];
                            const char *rp = "unknown";
                            uint32_t rl = 7;
                            if (rt != NULL) cvm_str_view(rt->name, rtmp, &rp, &rl);
                            char msg[128];
                            snprintf(msg, sizeof(msg), "__annotate__ returned non-dict of type '%.*s'",
                                     (int)(rl < 80 ? rl : 80), rp);
                            cvm_decref(vm, res);
                            cvm_set_exception(vm, "TypeError", msg);
                            return CVM_UNBOUND;
                        }
                        cvm_dict_set(vm, fn->attrs, name, res);
                        return res;
                    }
                }
                if (fn->attrs == NULL) fn->attrs = cvm_dict_new(vm, 4);
                CvmDict *ad = cvm_dict_new(vm, 4);
                cvm_dict_set(vm, fn->attrs, name, cvm_from_obj(ad));
                return cvm_from_obj(ad);
            }
            if (val_eq_cstr(name, "__annotate__")) {
                if (fn->attrs != NULL) {
                    CvmValue ann = CVM_UNBOUND;
                    if (cvm_dict_get(fn->attrs, name, &ann)) {
                        cvm_incref(ann);
                        return ann;
                    }
                }
                return CVM_NONE;
            }
            if (val_eq_cstr(name, "__dict__")) {
                if (fn->attrs == NULL) fn->attrs = cvm_dict_new(vm, 4);
                cvm_incref(cvm_from_obj(fn->attrs));
                return cvm_from_obj(fn->attrs);
            }
        }

        if (h->kind == CVM_OBJ_BOUND_METHOD) {
            CvmBoundMethod *bm = (CvmBoundMethod *)h;
            if (val_eq_cstr(name, "__func__")) { cvm_incref(bm->func); return bm->func; }
            if (val_eq_cstr(name, "__self__")) { cvm_incref(bm->self); return bm->self; }
            if (val_eq_cstr(name, "__name__") || val_eq_cstr(name, "__qualname__") || val_eq_cstr(name, "__doc__")) {
                CvmValue fname = (val_eq_cstr(name, "__doc__")) ? CVM_NONE : CVM_UNBOUND;
                if (cvm_is_obj(bm->func)) {
                    uint8_t fk = cvm_as_obj(bm->func)->kind;
                    if (fk == CVM_OBJ_FUNC) {
                        const CvmFunc *fn2 = (const CvmFunc *)cvm_as_obj(bm->func);
                        if (val_eq_cstr(name, "__doc__")) fname = CVM_NONE;
                        else fname = fn2->name;
                    } else if (fk == CVM_OBJ_BUILTIN_FN) {
                        fname = ((const CvmBuiltinFn *)cvm_as_obj(bm->func))->name;
                    } else if (fk == CVM_OBJ_METHOD_DESCR) {
                        fname = ((const CvmMethodDescr *)cvm_as_obj(bm->func))->name;
                    }
                }
                if (fname == CVM_UNBOUND) {
                    cvm_set_exception(vm, "AttributeError", "method object has no attribute");
                    return CVM_UNBOUND;
                }
                cvm_incref(fname);
                return fname;
            }
            if (val_eq_cstr(name, "__code__") || val_eq_cstr(name, "__defaults__") ||
                val_eq_cstr(name, "__kwdefaults__") || val_eq_cstr(name, "__annotations__") ||
                val_eq_cstr(name, "__annotate__") || val_eq_cstr(name, "__globals__") ||
                val_eq_cstr(name, "__closure__") || val_eq_cstr(name, "__dict__")) {
                return cvm_getattr(vm, bm->func, name);
            }
            /* Remaining attributes forward to the underlying function
             * (CPython method_getattro semantics). */
            return cvm_getattr(vm, bm->func, name);
        }

        if (h->kind == CVM_OBJ_CELL) {
            if (val_eq_cstr(name, "cell_contents")) {
                CvmCell *c = (CvmCell *)h;
                if (c->val == CVM_UNBOUND) {
                    cvm_set_exception(vm, "ValueError", "Cell is empty");
                    return CVM_UNBOUND;
                }
                cvm_incref(c->val);
                return c->val;
            }
        }

        if (h->kind == CVM_OBJ_CODE) {
            CvmCodeObject *co = (CvmCodeObject *)h;
            if (val_eq_cstr(name, "co_name")) { cvm_incref(co->name); return co->name; }
            if (val_eq_cstr(name, "co_qualname")) {
                CvmValue q = (co->qualname != CVM_UNBOUND && co->qualname != CVM_NONE) ? co->qualname : co->name;
                cvm_incref(q);
                return q;
            }
            if (val_eq_cstr(name, "co_filename")) { cvm_incref(co->filename); return co->filename; }
            if (val_eq_cstr(name, "co_firstlineno")) return cvm_from_smi((int64_t)co->first_lineno);
            if (val_eq_cstr(name, "co_argcount")) return cvm_from_smi((int64_t)co->pos_param_count);
            if (val_eq_cstr(name, "co_posonlyargcount")) return cvm_from_smi((int64_t)co->posonly_argcount);
            if (val_eq_cstr(name, "co_kwonlyargcount")) return cvm_from_smi((int64_t)co->kwonly_argcount);
            if (val_eq_cstr(name, "co_nlocals")) return cvm_from_smi((int64_t)co->varnames_len);
            if (val_eq_cstr(name, "co_stacksize")) return cvm_from_smi((int64_t)co->max_stack);
            if (val_eq_cstr(name, "co_flags")) return cvm_from_smi((int64_t)co->co_flags);
            if (val_eq_cstr(name, "replace")) {
                CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, code_m_replace, name);
                CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(bf), obj);
                cvm_decref(vm, cvm_from_obj(bf));
                return cvm_from_obj(bm);
            }
            if (val_eq_cstr(name, "co_positions")) {
                CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, code_m_co_positions, name);
                CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(bf), obj);
                cvm_decref(vm, cvm_from_obj(bf));
                return cvm_from_obj(bm);
            }
            if (val_eq_cstr(name, "co_varnames")) {
                /* Canonical CPython order: positional, keyword-only,
                 * *args, **kwargs, remaining locals. The stored array is
                 * in source order (positional, *args, keyword-only,
                 * **kwargs, locals); reorder with owned references. */
                uint32_t pos = co->pos_param_count;
                uint32_t kwonly = co->kwonly_argcount;
                bool has_args = (co->co_flags & CVM_CO_VARARGS) != 0;
                bool has_kw = (co->co_flags & CVM_CO_VARKEYWORDS) != 0;
                uint32_t kw_start = pos + (has_args ? 1U : 0U);
                uint32_t kw_end = kw_start + kwonly;
                uint32_t rest = kw_end + (has_kw ? 1U : 0U);
                CvmTuple *t = cvm_tuple_new(vm, co->varnames_len);
                uint32_t out = 0;
                if (pos <= co->varnames_len && kw_end <= co->varnames_len) {
                    for (uint32_t i = 0; i < pos; i++, out++) {
                        cvm_incref(co->varnames[i]);
                        t->items[out] = co->varnames[i];
                    }
                    for (uint32_t i = kw_start; i < kw_end; i++, out++) {
                        cvm_incref(co->varnames[i]);
                        t->items[out] = co->varnames[i];
                    }
                    if (has_args && pos < co->varnames_len) {
                        cvm_incref(co->varnames[pos]);
                        t->items[out++] = co->varnames[pos];
                    }
                    if (has_kw && kw_end < co->varnames_len) {
                        cvm_incref(co->varnames[kw_end]);
                        t->items[out++] = co->varnames[kw_end];
                    }
                    for (uint32_t i = rest; i < co->varnames_len; i++, out++) {
                        cvm_incref(co->varnames[i]);
                        t->items[out] = co->varnames[i];
                    }
                } else {
                    for (uint32_t i = 0; i < co->varnames_len; i++, out++) {
                        cvm_incref(co->varnames[i]);
                        t->items[out] = co->varnames[i];
                    }
                }
                return cvm_from_obj(t);
            }
            if (val_eq_cstr(name, "co_freevars")) {
                CvmTuple *t = cvm_tuple_new(vm, co->freevars_len);
                for (uint32_t i = 0; i < co->freevars_len; i++) {
                    cvm_incref(co->freevars[i]);
                    t->items[i] = co->freevars[i];
                }
                return cvm_from_obj(t);
            }
            if (val_eq_cstr(name, "co_cellvars")) {
                CvmTuple *t = cvm_tuple_new(vm, co->cellvars_len);
                for (uint32_t i = 0; i < co->cellvars_len; i++) {
                    cvm_incref(co->cellvars[i]);
                    t->items[i] = co->cellvars[i];
                }
                return cvm_from_obj(t);
            }
            if (val_eq_cstr(name, "co_consts")) {
                CvmTuple *t = cvm_tuple_new(vm, co->consts_len);
                for (uint32_t i = 0; i < co->consts_len; i++) {
                    cvm_incref(co->consts[i]);
                    t->items[i] = co->consts[i];
                }
                return cvm_from_obj(t);
            }
        }

        if (h->kind == CVM_OBJ_TYPE) {
            CvmType *t = (CvmType *)h;
            if (val_eq_cstr(name, "__name__")) { cvm_incref(t->name); return t->name; }
            if (val_eq_cstr(name, "__flags__")) {
                /* Map internal tp_flags to CPython Py_TPFLAGS bits for
                 * the consumers that test them (inspect.isabstract
                 * bit 20, copyreg heaptype bit 9). */
                int64_t flags = 0;
                if ((t->tp_flags & CVM_TPFLAG_HEAPTYPE) != 0) {
                    flags |= (int64_t)1 << 9;   /* Py_TPFLAGS_HEAPTYPE */
                    flags |= (int64_t)1 << 14;  /* Py_TPFLAGS_HAVE_GC */
                }
                if ((t->tp_flags & CVM_TPFLAG_BASETYPE) != 0) {
                    flags |= (int64_t)1 << 10;  /* Py_TPFLAGS_BASETYPE */
                }
                if ((t->tp_flags & CVM_TPFLAG_ABSTRACT) != 0) {
                    flags |= (int64_t)1 << 20;  /* Py_TPFLAGS_IS_ABSTRACT */
                }
                return cvm_from_smi(flags);
            }
            if (val_eq_cstr(name, "__bases__") && t->bases != NULL) {
                cvm_incref(cvm_from_obj(t->bases));
                return cvm_from_obj(t->bases);
            }
            if (val_eq_cstr(name, "__mro__") && t->mro != NULL) {
                cvm_incref(cvm_from_obj(t->mro));
                return cvm_from_obj(t->mro);
            }
            if (val_eq_cstr(name, "__type_params__")) {
                if (t->dict != NULL) {
                    CvmValue tpv = CVM_UNBOUND;
                    if (cvm_dict_get(t->dict, name, &tpv) && tpv != CVM_UNBOUND) {
                        cvm_incref(tpv);
                        return tpv;
                    }
                }
                return cvm_from_obj(cvm_tuple_new(vm, 0));
            }
            if (val_eq_cstr(name, "__dict__") && t->dict != NULL) {
                cvm_incref(cvm_from_obj(t->dict));
                return cvm_from_obj(t->dict);
            }
            if (val_eq_cstr(name, "__annotate__") && t->dict != NULL) {
                CvmValue kaf = make_cstr(vm, "__annotate_func__");
                CvmValue af = CVM_UNBOUND;
                bool ok = cvm_dict_get(t->dict, kaf, &af);
                cvm_decref(vm, kaf);
                if (ok && af != CVM_UNBOUND) {
                    cvm_incref(af);
                    return af;
                }
                CvmValue ka = make_cstr(vm, "__annotate__");
                ok = cvm_dict_get(t->dict, ka, &af);
                cvm_decref(vm, ka);
                if (ok && af != CVM_UNBOUND) {
                    cvm_incref(af);
                    return af;
                }
                return CVM_NONE;
            }
            if (val_eq_cstr(name, "__annotations__") && t->dict != NULL) {
                CvmValue ann = CVM_UNBOUND;
                if (cvm_dict_get(t->dict, name, &ann) && ann != CVM_UNBOUND) {
                    cvm_incref(ann);
                    return ann;
                }
                CvmValue kaf = make_cstr(vm, "__annotate_func__");
                CvmValue af = CVM_UNBOUND;
                bool ok = cvm_dict_get(t->dict, kaf, &af);
                cvm_decref(vm, kaf);
                if (ok && af != CVM_UNBOUND && af != CVM_NONE) {
                    cvm_incref(af);
                    CvmValue fmt_arg[1] = { cvm_from_smi(1) };
                    CvmValue res = cvm_call_value(vm, af, fmt_arg, 1, NULL);
                    cvm_decref(vm, af);
                    if (res != CVM_UNBOUND) {
                        cvm_dict_set(vm, t->dict, name, res);
                    }
                    return res;
                }
            }

            if (val_eq_cstr(name, "__static_attributes__") && t->dict != NULL) {
                CvmValue sa = CVM_UNBOUND;
                if (cvm_dict_get(t->dict, name, &sa) && sa != CVM_UNBOUND) {
                    cvm_incref(sa);
                    return sa;
                }
                return cvm_from_obj(cvm_tuple_new(vm, 0));
            }

            /* Metaclass data descriptor check */
            CvmType *meta = (t->metaclass != NULL) ? t->metaclass : vm->type_type;
            CvmValue meta_attr = cvm_type_lookup_mro_vm(vm, meta, name);
            if (meta_attr != CVM_UNBOUND && is_data_descriptor(vm, meta_attr)) {
                CvmValue out = CVM_UNBOUND;
                if (descr_get(vm, meta_attr, obj, meta, &out)) return out;
            }


            /* Type MRO lookup */
            CvmValue found = cvm_type_lookup_mro_vm(vm, t, name);
            if (found != CVM_UNBOUND) {
                /* Class-level access binds plain Go builtins (module funcs
                 * like PathFinder.find_distributions) to the class itself,
                 * matching CPython descriptor binding. Native functions and
                 * method descriptors keep their raw class-level form. */
                if (cvm_is_obj(found) && (cvm_as_obj(found)->kind == CVM_OBJ_BUILTIN_FN ||
                                          cvm_as_obj(found)->kind == CVM_OBJ_GO_PROXY) &&
                    (val_eq_cstr(name, "find_distributions") || val_eq_cstr(name, "find_spec") ||
                     val_eq_cstr(name, "invalidate_caches") || val_eq_cstr(name, "create_module") ||
                     val_eq_cstr(name, "exec_module") || val_eq_cstr(name, "get_code") ||
                     val_eq_cstr(name, "get_source") || val_eq_cstr(name, "is_package") ||
                     val_eq_cstr(name, "load_module"))) {
                    /* Only bind when the builtin is a Go-proxy-backed func:
                     * native CVM builtins have no Go handle; detect via the
                     * name cache path is unreliable, so check whether this
                     * type is a Go-mirrored type (bases contain a proxy). */
                    bool go_mirrored = false;
                    if (t->bases != NULL) {
                        for (uint32_t bi = 0; bi < t->bases->len; bi++) {
                            CvmValue bv2 = t->bases->items[bi];
                            if (cvm_is_obj(bv2) && cvm_as_obj(bv2)->kind == CVM_OBJ_GO_PROXY) { go_mirrored = true; break; }
                        }
                    }
                    if (!go_mirrored && t->mro != NULL) {
                        for (uint32_t mi = 0; mi < t->mro->len && !go_mirrored; mi++) {
                            const CvmType *mc = (const CvmType *)cvm_as_obj(t->mro->items[mi]);
                            if (mc->bases != NULL) {
                                for (uint32_t bi = 0; bi < mc->bases->len; bi++) {
                                    CvmValue bv2 = mc->bases->items[bi];
                                    if (cvm_is_obj(bv2) && cvm_as_obj(bv2)->kind == CVM_OBJ_GO_PROXY) { go_mirrored = true; break; }
                                }
                            }
                        }
                    }
                    (void)go_mirrored;
                    {
                        if (cvm_as_obj(found)->kind == CVM_OBJ_GO_PROXY) {
                            return cvm_from_obj(cvm_bound_method_new(vm, found, obj));
                        }
                        CvmValue out = CVM_UNBOUND;
                        if (descr_get(vm, found, obj, t, &out)) return out;
                    }
                }
                CvmValue out = CVM_UNBOUND;
                if (descr_get(vm, found, CVM_UNBOUND, t, &out)) return out;
                cvm_incref(found);
                return found;
            }

            /* Metaclass non-data descriptor / attribute */
            if (meta_attr != CVM_UNBOUND) {
                CvmValue out = CVM_UNBOUND;
                if (descr_get(vm, meta_attr, obj, meta, &out)) return out;
                cvm_incref(meta_attr);
                return meta_attr;
            }
            if (val_eq_cstr(name, "__qualname__")) { cvm_incref(t->name); return t->name; }
            if (val_eq_cstr(name, "__module__")) { return make_cstr(vm, "builtins"); }
            if (val_eq_cstr(name, "__doc__")) { return CVM_NONE; }
            if (val_eq_cstr(name, "__text_signature__")) {
                if (t == vm->type_object) return make_cstr(vm, "()");
                return CVM_NONE;
            }

            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(name, tmp, &p, &l)) {
                char buf[192];
                char ttmp[8]; const char *tp = "type"; uint32_t tl = 4;
                cvm_str_view(t->name, ttmp, &tp, &tl);
                snprintf(buf, sizeof(buf), "type object '%.*s' has no attribute '%.*s'",
                         (int)(tl < 60 ? tl : 60), tp, (int)(l < 80 ? l : 80), p);
                cvm_set_exception(vm, "AttributeError", buf);
            } else {
                cvm_set_exception(vm, "AttributeError", "type object has no such attribute");
            }
            return CVM_UNBOUND;
        }

        if (h->kind == CVM_OBJ_INSTANCE) {
            return cvm_instance_lookup_general(vm, obj, name, raw);
        }

    }

    /* Builtin/primitive value lookup via its CvmType MRO */
    CvmType *tp = cvm_val_type(vm, obj);
    CvmValue cls_attr = cvm_type_lookup_mro_vm(vm, tp, name);
    if (cls_attr != CVM_UNBOUND) {
        CvmValue out = CVM_UNBOUND;
        if (descr_get(vm, cls_attr, obj, tp, &out)) return out;
        cvm_incref(cls_attr);
        return cls_attr;
    }

    if (val_eq_cstr(name, "__doc__")) return CVM_NONE;

    cvm_set_missing_attr_exc(vm, cvm_val_type(vm, obj), name);
    return CVM_UNBOUND;
}

__attribute__((noinline))
static bool cvm_type_qualname_attr(CvmValue obj, CvmValue name, CvmValue *out) {
    if (!cvm_is_obj(obj) || cvm_as_obj(obj)->kind != CVM_OBJ_TYPE) return false;
    if (!val_eq_cstr(name, "__qualname__")) return false;
    CvmType *t = (CvmType *)cvm_as_obj(obj);
    CvmValue q = (t->qualname != CVM_UNBOUND && t->qualname != CVM_NONE) ? t->qualname : t->name;
    cvm_incref(q);
    *out = q;
    return true;
}

__attribute__((noinline))
static void cvm_set_missing_attr_exc(CvmVM *vm, CvmType *tp, CvmValue name) {
    char ntmp[8];
    const char *np = NULL;
    uint32_t nl = 0;
    if (!cvm_str_view(name, ntmp, &np, &nl)) {
        cvm_set_exception(vm, "AttributeError", "object has no such attribute");
        return;
    }
    char disp[240];
    uint32_t dl = 0;
    if (tp != NULL) {
        char qtmp[8];
        const char *qp = "object";
        uint32_t ql = 6;
        CvmValue qv = tp->name;
        if (!cvm_str_view(qv, qtmp, &qp, &ql)) { qp = "object"; ql = 6; }
        uint32_t take = ql < 200U ? ql : 200U;
        memcpy(disp + dl, qp, take); dl += take;
    } else {
        memcpy(disp, "object", 6); dl = 6;
    }
    char buf[384];
    snprintf(buf, sizeof(buf), "'%.*s' object has no attribute '%.*s'",
             (int)dl, disp, (int)(nl < 100U ? nl : 100U), np);
    cvm_set_exception(vm, "AttributeError", buf);
}

__attribute__((noinline))
static void cvm_set_missing_slot_exc(CvmVM *vm, CvmType *tp, CvmValue name) {
    char ntmp[8];
    const char *np = NULL;
    uint32_t nl = 0;
    if (!cvm_str_view(name, ntmp, &np, &nl)) {
        cvm_set_exception(vm, "AttributeError", "object has no such attribute");
        return;
    }
    char disp[240];
    uint32_t dl = 0;
    if (tp != NULL) {
        char qtmp[8], mtmp[8];
        const char *qp = "object", *mp = NULL;
        uint32_t ql = 6, ml = 0;
        CvmValue qv = tp->qualname;
        if (qv == CVM_UNBOUND || qv == CVM_NONE) qv = tp->name;
        if (!cvm_str_view(qv, qtmp, &qp, &ql)) { qp = "object"; ql = 6; }
        bool use_mod = false;
        if ((tp->tp_flags & CVM_TPFLAG_HEAPTYPE) != 0 && tp->dict != NULL) {
            CvmValue mv = CVM_UNBOUND;
            if (dict_get_cstr(vm, tp->dict, "__module__", &mv) &&
                cvm_str_view(mv, mtmp, &mp, &ml) && ml > 0 &&
                !(ml == 8 && memcmp(mp, "builtins", 8) == 0) &&
                !(ml == 8 && memcmp(mp, "__main__", 8) == 0)) {
                use_mod = true;
            }
        }
        if (use_mod) {
            uint32_t take = ml < 100U ? ml : 100U;
            memcpy(disp + dl, mp, take); dl += take;
            disp[dl++] = '.';
        }
        uint32_t take = ql < 120U ? ql : 120U;
        memcpy(disp + dl, qp, take); dl += take;
    } else {
        memcpy(disp, "object", 6); dl = 6;
    }
    char buf[384];
    snprintf(buf, sizeof(buf), "'%.*s' object has no attribute '%.*s'",
             (int)dl, disp, (int)(nl < 100U ? nl : 100U), np);
    cvm_set_exception(vm, "AttributeError", buf);
}

static bool cvm_exc_internal_attr(CvmValue name) {
    return val_eq_cstr(name, "args") ||
           val_eq_cstr(name, "__traceback__") ||
           val_eq_cstr(name, "__cause__") ||
           val_eq_cstr(name, "__context__") ||
           val_eq_cstr(name, "__suppress_context__") ||
           val_eq_cstr(name, "__weakref__");
}

static bool cvm_exc_slot_declared(CvmVM *vm, CvmType *tp, CvmValue name) {
    if (tp == NULL) return false;
    CvmValue k = make_cstr(vm, "__slots__");
    CvmValue sv = cvm_type_lookup_mro(tp, k);
    cvm_decref(vm, k);
    if (sv == CVM_UNBOUND || sv == CVM_NONE) return false;
    bool found = false;
    if (cvm_is_sstr(sv) || (cvm_is_obj(sv) && cvm_as_obj(sv)->kind == CVM_OBJ_STRING)) {
        found = slot_name_equal(name, sv);
    } else if (cvm_is_obj(sv) && cvm_as_obj(sv)->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(sv);
        for (uint32_t i = 0; i < t->len && !found; i++) found = slot_name_equal(name, t->items[i]);
    } else if (cvm_is_obj(sv) && cvm_as_obj(sv)->kind == CVM_OBJ_LIST) {
        const CvmList *l = (const CvmList *)cvm_as_obj(sv);
        for (uint32_t i = 0; i < l->len && !found; i++) found = slot_name_equal(name, l->items[i]);
    }
    return found;
}

static CvmDict *cvm_exc_instance_user_dict(CvmVM *vm, CvmInstance *inst) {
    CvmDict *d = cvm_dict_new(vm, 4);
    CvmType *tp = inst->type;
    for (CvmShape *s = inst->shape; s != NULL && s->slot_idx != 0xFFFFU; s = s->parent) {
        if (s->slot_idx >= inst->slot_cap) continue;
        CvmValue v = inst->slots[s->slot_idx];
        if (v == CVM_UNBOUND) continue;
        if (cvm_exc_internal_attr(s->attr_name)) continue;
        if (cvm_exc_slot_declared(vm, tp, s->attr_name)) continue;
        cvm_dict_set(vm, d, s->attr_name, v);
    }
    return d;
}

CVM_PRESERVE_MOST static CvmValue cvm_instance_lookup_general(CvmVM *vm, CvmValue obj,
                                                              CvmValue name, bool raw) {
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(obj);
    CvmType *tp = inst->type;

            if (val_eq_cstr(name, "__dict__")) {
                CvmDict *d = cvm_instance_get_dict(vm, inst);
                if (d != NULL) {
                    cvm_incref(cvm_from_obj(d));
                    return cvm_from_obj(d);
                }
                /* __slots__-only instances have no __dict__ descriptor;
                 * fall through so __getattr__ / base delegation can run. */
            }

            if (vm->type_complex != NULL && cvm_type_is_subclass(tp, vm->type_complex) &&
                (val_eq_cstr(name, "real") || val_eq_cstr(name, "imag"))) {
                double re = 0.0, im = 0.0;
                if (cvm_complex_parts(vm, obj, &re, &im)) {
                    return cvm_float_new(vm, val_eq_cstr(name, "real") ? re : im);
                }
            }

            /* Custom __getattribute__ (skip object.__getattribute__ to avoid recursion);
             * raw mode (object.__getattribute__ explicit call) bypasses it. */
            if (!raw && (tp->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) == 0) {
                CvmValue ga = lookup_mro_cstr(vm, tp, "__getattribute__");
                if (ga != CVM_UNBOUND &&
                    !(cvm_is_obj(ga) && cvm_as_obj(ga)->kind == CVM_OBJ_METHOD_DESCR &&
                      ((CvmMethodDescr *)cvm_as_obj(ga))->owner_type == vm->type_object)) {
                    CvmValue args[2] = { obj, name };
                    CvmValue res = cvm_call_value(vm, ga, args, 2, NULL);
                    if (!(res == CVM_UNBOUND && vm->exc_pending)) {
                        return res;
                    }
                    if (strcmp(vm->exc_type, "AttributeError") != 0) {
                        return CVM_UNBOUND;
                    }
                    cvm_clear_exception(vm);
                    CvmValue fb = lookup_mro_cstr(vm, tp, "__getattr__");
                    if (fb != CVM_UNBOUND) {
                        return cvm_call_value(vm, fb, args, 2, NULL);
                    }
                    if (val_eq_cstr(name, "__doc__")) {
                        return CVM_NONE;
                    }
                    {
                        char tmp[8]; const char *p = NULL; uint32_t l = 0;
                        if (cvm_str_view(name, tmp, &p, &l)) {
                            char buf[192];
                            char otmp[8]; const char *op = "object"; uint32_t ol = 6;
                            cvm_str_view(tp->name, otmp, &op, &ol);
                            snprintf(buf, sizeof(buf), "'%.*s' object has no attribute '%.*s'",
                                     (int)(ol < 60 ? ol : 60), op, (int)(l < 80 ? l : 80), p);
                            cvm_set_exception(vm, "AttributeError", buf);
                        } else {
                            cvm_set_exception(vm, "AttributeError", "object has no such attribute");
                        }
                    }
                    return CVM_UNBOUND;
                }
            }

            /* 1. Data descriptor on type MRO */
            CvmValue cls_attr = cvm_type_lookup_mro_vm(vm, tp, name);
            if (cls_attr != CVM_UNBOUND && is_data_descriptor(vm, cls_attr)) {
                CvmValue out = CVM_UNBOUND;
                if (descr_get(vm, cls_attr, obj, tp, &out)) {
                    if (!raw && out == CVM_UNBOUND) {
                        return cvm_try_descr_getattr_fallback(vm, tp, obj, name);
                    }
                    return out;
                }
            }

            /* 2a. Exception chaining attrs (stored slots must win over defaults) */
            if ((tp->tp_flags & CVM_TPFLAG_IS_EXC) != 0) {
                if (val_eq_cstr(name, "__suppress_context__") || val_eq_cstr(name, "__context__") || val_eq_cstr(name, "__cause__")) {
                    CvmValue slot_val = CVM_UNBOUND;
                    if (cvm_instance_get_slot(inst, name, &slot_val, NULL)) {
                        cvm_incref(slot_val);
                        return slot_val;
                    }
                    if (val_eq_cstr(name, "__suppress_context__")) { cvm_incref(CVM_FALSE); return CVM_FALSE; }
                    cvm_incref(CVM_NONE);
                    return CVM_NONE;
                }
            }

            /* 2. Instance slot / lazy __dict__ */
            CvmValue slot_val = CVM_UNBOUND;
            if (cvm_instance_get_slot(inst, name, &slot_val, NULL)) {
                cvm_incref(slot_val);
                return slot_val;
            }

            /* 3. Non-data descriptor or class attribute */
            if (cls_attr != CVM_UNBOUND) {
                CvmValue out = CVM_UNBOUND;
                if (descr_get(vm, cls_attr, obj, tp, &out)) return out;
                cvm_incref(cls_attr);
                return cls_attr;
            }

            /* 3a. Native property base (e.g. enum.property subclass
             * instances): fget/fset/fdel live on the base property
             * object, not in the subclass instance MRO. */
            if (inst->base_val != CVM_UNBOUND && cvm_is_obj(inst->base_val) &&
                cvm_as_obj(inst->base_val)->kind == CVM_OBJ_PROPERTY) {
                CvmValue pv = cvm_getattr(vm, inst->base_val, name);
                if (pv != CVM_UNBOUND) return pv;
                if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") != 0) return CVM_UNBOUND;
                cvm_clear_exception(vm);
            }

            /* 3c. Context-manager protocol for Go-proxy subclass instances:
             * return the Python instance itself (io.IOBase semantics),
             * ahead of mirrored-counterpart delegation. */
            if ((val_eq_cstr(name, "__enter__") || val_eq_cstr(name, "__exit__")) &&
                tp->bases != NULL) {
                bool has_proxy_base = false;
                for (uint32_t i = 0; i < tp->bases->len; i++) {
                    CvmValue bv = tp->bases->items[i];
                    if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY) {
                        has_proxy_base = true;
                        break;
                    }
                }
                if (has_proxy_base) {
                    CvmNativeFn ctxfn = val_eq_cstr(name, "__enter__") ? ctx_m_enter : ctx_m_exit;
                    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, ctxfn, name);
                    CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(bf), obj);
                    cvm_decref(vm, cvm_from_obj(bf));
                    return cvm_from_obj(bm);
                }
            }

            /* 3b. Mirrored Go base-class counterpart (base_val) */
            if (inst->base_val != CVM_UNBOUND && cvm_is_obj(inst->base_val) &&
                cvm_as_obj(inst->base_val)->kind == CVM_OBJ_GO_PROXY) {
                CvmValue pv = cvm_proxy_getattr_base(vm, (CvmGoProxy *)cvm_as_obj(inst->base_val), name);
                if (pv != CVM_UNBOUND) return pv;
                if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") != 0) return CVM_UNBOUND;
                cvm_clear_exception(vm);
            }

            /* 3b2. Go-proxy base type attributes (methods/properties/plain
             * class attrs) when mirrored-counterpart lookup missed. */
            if (tp->bases != NULL) {
                for (uint32_t i = 0; i < tp->bases->len; i++) {
                    CvmValue bv = tp->bases->items[i];
                    if (!cvm_is_obj(bv) || cvm_as_obj(bv)->kind != CVM_OBJ_GO_PROXY) continue;
                    CvmValue pv = cvm_proxy_getattr_base(vm, (CvmGoProxy *)cvm_as_obj(bv), name);
                    if (pv == CVM_UNBOUND) {
                        if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") != 0) return CVM_UNBOUND;
                        cvm_clear_exception(vm);
                        continue;
                    }
                    /* Property? Evaluate via __get__(obj, type). */
                    bool is_prop = false;
                    {
                        CvmValue kc = make_cstr(vm, "__class__");
                        CvmValue pcls = cvm_getattr(vm, pv, kc);
                        cvm_decref(vm, kc);
                        if (pcls != CVM_UNBOUND) {
                            CvmValue kn = make_cstr(vm, "__name__");
                            CvmValue pn = cvm_getattr(vm, pcls, kn);
                            cvm_decref(vm, kn);
                            if (pn != CVM_UNBOUND) {
                                is_prop = val_eq_cstr(pn, "property");
                                cvm_decref(vm, pn);
                            } else if (vm->exc_pending) {
                                cvm_clear_exception(vm);
                            }
                            cvm_decref(vm, pcls);
                        } else if (vm->exc_pending) {
                            cvm_clear_exception(vm);
                        }
                    }
                    if (is_prop) {
                        CvmValue kg = make_cstr(vm, "__get__");
                        CvmValue getfn = cvm_getattr(vm, pv, kg);
                        cvm_decref(vm, kg);
                        cvm_decref(vm, pv);
                        if (getfn == CVM_UNBOUND) return CVM_UNBOUND;
                        CvmValue gargs[2] = { obj, cvm_from_obj(tp) };
                        CvmValue r = cvm_call_value(vm, getfn, gargs, 2, NULL);
                        cvm_decref(vm, getfn);
                        return r;
                    }
                    if (!cvm_is_obj(pv) || cvm_as_obj(pv)->kind != CVM_OBJ_GO_PROXY) {
                        /* Plain class attribute value (e.g. IOBase.closed). */
                        return pv;
                    }
                    {
                        CvmBoundMethod *bm = cvm_bound_method_new(vm, pv, obj);
                        cvm_decref(vm, pv);
                        return cvm_from_obj(bm);
                    }
                }
            }

            /* 4. Custom __getattr__ fallback (raw object.__getattribute__ bypasses it). */
            if (!raw && (tp->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) == 0) {
                CvmValue fb = lookup_mro_cstr(vm, tp, "__getattr__");
                if (fb != CVM_UNBOUND) {
                    CvmValue args[2] = { obj, name };
                    return cvm_call_value(vm, fb, args, 2, NULL);
                }
            }

            /* __doc__ resolves via the type when the instance has none
             * (e.g. email._policybase inspects class-dict values' __doc__). */
            if (val_eq_cstr(name, "__doc__")) return CVM_NONE;

            cvm_set_missing_attr_exc(vm, tp, name);
            return CVM_UNBOUND;
}

CVM_PRESERVE_MOST static CvmValue cvm_module_lazy_getattr(CvmVM *vm, CvmValue obj, CvmValue name) {
    CvmModule *m = (CvmModule *)cvm_as_obj(obj);
    if (m->dict == NULL) return CVM_UNBOUND;
    CvmValue v = CVM_UNBOUND;
    if (!cvm_dict_get(m->dict, name, &v)) return CVM_UNBOUND;
    if (!cvm_val_is_lazy_import(v)) return CVM_UNBOUND;
    return cvm_resolve_lazy_import(vm, v, m->dict, name);
}

CVM_PRESERVE_MOST static CvmValue cvm_getattr_precheck(CvmVM *vm, CvmValue obj, CvmValue name, bool raw) {
    uint8_t kind = cvm_as_obj(obj)->kind;
    if (kind == CVM_OBJ_MODULE) {
        return cvm_module_lazy_getattr(vm, obj, name);
    }
    if (kind == CVM_OBJ_MEMORYVIEW) {
        return cvm_memoryview_getattr_all(vm, (CvmMemoryView *)cvm_as_obj(obj), name);
    }
    if (kind == CVM_OBJ_MEMBER_DESCR) {
        return cvm_member_descr_getattr(vm, (CvmMemberDescr *)cvm_as_obj(obj), obj, name);
    }
    if (kind == CVM_OBJ_BUILTIN_FN) {
        if (val_eq_cstr(name, "__get__")) {
            cvm_set_exception(vm, "AttributeError",
                              "'builtin_function_or_method' object has no attribute '__get__'");
        }
        return CVM_UNBOUND;
    }
    if (kind == CVM_OBJ_GEN || kind == CVM_OBJ_COROUTINE || kind == CVM_OBJ_ASYNC_GEN) {
        return cvm_generator_getattr_extra(vm, (CvmGenerator *)cvm_as_obj(obj), name);
    }
    if (kind != CVM_OBJ_INSTANCE) return CVM_UNBOUND;
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(obj);
    CvmType *tp = inst->type;
    if (val_eq_cstr(name, "__doc__")) {
        return cvm_instance_doc_from_base(vm, inst, name);
    }
    if (val_eq_cstr(name, "__dict__")) {
        if (cvm_instance_get_dict(vm, inst) == NULL) {
            return cvm_instance_lookup_general(vm, obj, name, raw);
        }
        return CVM_UNBOUND;
    }
    if (val_eq_cstr(name, "__class__")) {
        if (tp != NULL) {
            CvmValue found = cvm_type_lookup_mro_vm(vm, tp, name);
            if (found != CVM_UNBOUND && found != vm->object_class_descr &&
                !(cvm_is_obj(found) && cvm_as_obj(found)->kind == CVM_OBJ_PROPERTY)) {
                return cvm_instance_lookup_general(vm, obj, name, raw);
            }
        }
        return CVM_UNBOUND;
    }
    if (cvm_go_reflection_attr_skip(name)) {
        bool has_proxy = inst->base_val != CVM_UNBOUND && cvm_is_obj(inst->base_val) &&
                         cvm_as_obj(inst->base_val)->kind == CVM_OBJ_GO_PROXY;
        if (!has_proxy && tp->bases != NULL) {
            for (uint32_t i = 0; i < tp->bases->len; i++) {
                CvmValue bv = tp->bases->items[i];
                if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY) {
                    has_proxy = true;
                    break;
                }
            }
        }
        if (has_proxy) return cvm_instance_lookup_general(vm, obj, name, raw);
    }
    return CVM_UNBOUND;
}

static inline bool cvm_getattr_kind_precheck(uint8_t kind) {
    return kind == CVM_OBJ_INSTANCE || kind == CVM_OBJ_MODULE ||
           kind == CVM_OBJ_MEMORYVIEW || kind == CVM_OBJ_MEMBER_DESCR ||
           kind == CVM_OBJ_BUILTIN_FN || kind == CVM_OBJ_GEN ||
           kind == CVM_OBJ_COROUTINE || kind == CVM_OBJ_ASYNC_GEN;
}

static CvmValue cvm_weakref_subclass_getattr(CvmVM *vm, CvmValue obj, CvmValue name) {
    CvmWeakRef *wr = (CvmWeakRef *)cvm_as_obj(obj);
    CvmType *tp = wr->sub_type;
    if (val_eq_cstr(name, "__dict__")) {
        if (!weakref_tp_allows_dict(tp)) {
            cvm_set_missing_attr_exc(vm, tp, name);
            return CVM_UNBOUND;
        }
        if (wr->sub_dict == NULL) wr->sub_dict = cvm_dict_new(vm, 4);
        cvm_incref(cvm_from_obj(wr->sub_dict));
        return cvm_from_obj(wr->sub_dict);
    }
    CvmValue cls_attr = cvm_type_lookup_mro_vm(vm, tp, name);
    if (cls_attr != CVM_UNBOUND && is_data_descriptor(vm, cls_attr)) {
        CvmValue out = CVM_UNBOUND;
        if (descr_get(vm, cls_attr, obj, tp, &out)) return out;
    }
    if (wr->sub_dict != NULL) {
        CvmValue v = CVM_UNBOUND;
        if (cvm_dict_get(wr->sub_dict, name, &v)) {
            cvm_incref(v);
            return v;
        }
    }
    if (cls_attr != CVM_UNBOUND) {
        CvmValue out = CVM_UNBOUND;
        if (descr_get(vm, cls_attr, obj, tp, &out)) return out;
        cvm_incref(cls_attr);
        return cls_attr;
    }
    cvm_set_missing_attr_exc(vm, tp, name);
    return CVM_UNBOUND;
}

CvmValue cvm_getattr(CvmVM *vm, CvmValue obj, CvmValue name) {
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_WEAKREF) {
        CvmWeakRef *wr = (CvmWeakRef *)cvm_as_obj(obj);
        if (wr->is_proxy) {
            if (wr->referent == CVM_UNBOUND) {
                cvm_set_exception(vm, "ReferenceError", "weakly-referenced object no longer exists");
                return CVM_UNBOUND;
            }
            return cvm_getattr(vm, wr->referent, name);
        }
        if (wr->sub_type != NULL) return cvm_weakref_subclass_getattr(vm, obj, name);
    }
    if (cvm_is_obj(obj) && cvm_getattr_kind_precheck(cvm_as_obj(obj)->kind)) {
        CvmValue pre = cvm_getattr_precheck(vm, obj, name, false);
        if (pre != CVM_UNBOUND || vm->exc_pending) return pre;
    }
    CvmValue qv = CVM_UNBOUND;
    if (cvm_type_qualname_attr(obj, name, &qv)) return qv;
    return cvm_getattr_impl(vm, obj, name, false);
}

CVM_COLD_HELPER static CvmValue cvm_instance_lookup_raw(CvmVM *vm, CvmValue obj, CvmValue name) {
    return cvm_instance_lookup_general(vm, obj, name, true);
}

/* Raw attribute lookup bypassing a Python-level __getattribute__ override
 * (CPython object.__getattribute__ semantics). */
CvmValue cvm_getattr_raw(CvmVM *vm, CvmValue obj, CvmValue name) {
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_WEAKREF) {
        CvmWeakRef *wr = (CvmWeakRef *)cvm_as_obj(obj);
        if (wr->is_proxy) {
            if (wr->referent == CVM_UNBOUND) {
                cvm_set_exception(vm, "ReferenceError", "weakly-referenced object no longer exists");
                return CVM_UNBOUND;
            }
            return cvm_getattr_raw(vm, wr->referent, name);
        }
        if (wr->sub_type != NULL) return cvm_weakref_subclass_getattr(vm, obj, name);
    }
    if (cvm_is_obj(obj) && cvm_getattr_kind_precheck(cvm_as_obj(obj)->kind)) {
        CvmValue pre = cvm_getattr_precheck(vm, obj, name, true);
        if (pre != CVM_UNBOUND || vm->exc_pending) return pre;
    }
    CvmValue qv = CVM_UNBOUND;
    if (cvm_type_qualname_attr(obj, name, &qv)) return qv;
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE &&
        !val_eq_cstr(name, "__class__")) {
        return cvm_instance_lookup_raw(vm, obj, name);
    }
    return cvm_getattr_impl(vm, obj, name, true);
}

bool cvm_setattr(CvmVM *vm, CvmValue obj, CvmValue name, CvmValue val) {
    if (!cvm_is_obj(obj)) {
        cvm_set_exception(vm, "AttributeError", "cannot set attribute on immutable object");
        return false;
    }
    CvmObjHeader *h = cvm_as_obj(obj);

    if (h->kind == CVM_OBJ_GO_PROXY) {
        return cvm_proxy_setattr(vm, (CvmGoProxy *)h, name, val);
    }

    if (h->kind == CVM_OBJ_WEAKREF) {
        CvmWeakRef *wr = (CvmWeakRef *)h;
        if (wr->is_proxy) {
            if (wr->referent == CVM_UNBOUND) {
                cvm_set_exception(vm, "ReferenceError", "weakly-referenced object no longer exists");
                return false;
            }
            return cvm_setattr(vm, wr->referent, name, val);
        }
        if (wr->sub_type != NULL) {
            CvmType *tp = wr->sub_type;
            if ((tp->tp_flags & CVM_TPFLAG_CUSTOM_SETATTR) != 0) {
                CvmValue sa = lookup_mro_cstr(vm, tp, "__setattr__");
                if (sa != CVM_UNBOUND) {
                    CvmValue args[3] = { obj, name, val };
                    CvmValue res = cvm_call_value(vm, sa, args, 3, NULL);
                    if (res == CVM_UNBOUND && vm->exc_pending) return false;
                    cvm_decref(vm, res);
                    return true;
                }
            }
            if (val_eq_cstr(name, "__dict__")) {
                if (!weakref_tp_allows_dict(tp)) {
                    cvm_set_missing_attr_exc(vm, tp, name);
                    return false;
                }
                if (!cvm_is_obj(val) || cvm_as_obj(val)->kind != CVM_OBJ_DICT) {
                    cvm_set_exception(vm, "TypeError", "__dict__ must be set to a dictionary");
                    return false;
                }
                if (wr->sub_dict != NULL) cvm_decref(vm, cvm_from_obj(wr->sub_dict));
                cvm_incref(val);
                wr->sub_dict = (CvmDict *)cvm_as_obj(val);
                return true;
            }
            if ((tp->tp_flags & CVM_TPFLAG_NO_DATA_DESCR) == 0) {
                CvmValue cls_attr = cvm_type_lookup_mro_vm(vm, tp, name);
                if (cls_attr != CVM_UNBOUND) {
                    bool handled = false;
                    bool ok = descr_set(vm, cls_attr, obj, val, &handled);
                    if (handled) return ok;
                }
            }
            if (!weakref_tp_allows_dict(tp)) {
                cvm_set_missing_attr_exc(vm, tp, name);
                return false;
            }
            if (wr->sub_dict == NULL) wr->sub_dict = cvm_dict_new(vm, 4);
            cvm_dict_set(vm, wr->sub_dict, name, val);
            return true;
        }
    }

    if (h->kind == CVM_OBJ_TYPE) {
        CvmType *t = (CvmType *)h;
        if ((t->tp_flags & CVM_TPFLAG_HEAPTYPE) == 0) {
            cvm_set_exception(vm, "TypeError", "cannot set attributes of built-in/extension type");
            return false;
        }
        if (val_eq_cstr(name, "__qualname__")) {
            if (!cvm_is_obj(val) || cvm_as_obj(val)->kind != CVM_OBJ_STRING) {
                if (!cvm_is_sstr(val) && !(cvm_is_obj(val) && cvm_as_obj(val)->kind == CVM_OBJ_STRING)) {
                    cvm_set_exception(vm, "TypeError", "__qualname__ must be set to a string object");
                    return false;
                }
            }
            cvm_incref(val);
            if (t->qualname != CVM_UNBOUND) cvm_decref(vm, t->qualname);
            t->qualname = val;
            return true;
        }
        cvm_dict_set(vm, t->dict, name, val);
        cvm_type_modified(vm, t);
        return true;
    }

    if (h->kind == CVM_OBJ_TRACEBACK) {
        CvmTraceback *tb = (CvmTraceback *)h;
        if (val_eq_cstr(name, "tb_next")) {
            if (val != CVM_NONE && !(cvm_is_obj(val) && cvm_as_obj(val)->kind == CVM_OBJ_TRACEBACK)) {
                cvm_set_exception(vm, "TypeError", "tb_next must be set to a traceback object or None");
                return false;
            }
            cvm_decref(vm, tb->tb_next);
            cvm_incref(val);
            tb->tb_next = val;
            return true;
        }
        if (val_eq_cstr(name, "tb_lineno")) {
            int64_t ln = 0;
            if (cvm_val_as_i64(val, &ln)) {
                tb->tb_lineno = (uint32_t)ln;
                return true;
            }
        }
        cvm_set_exception(vm, "AttributeError", "readonly attribute");
        return false;
    }

    if (h->kind == CVM_OBJ_PARTIAL) {
        CvmPartial *p = (CvmPartial *)h;
        if (val_eq_cstr(name, "func") || val_eq_cstr(name, "args") || val_eq_cstr(name, "keywords")) {
            cvm_set_exception(vm, "AttributeError", "readonly attribute");
            return false;
        }
        if (val_eq_cstr(name, "__dict__")) {
            if (!cvm_is_obj(val) || cvm_as_obj(val)->kind != CVM_OBJ_DICT) {
                cvm_set_exception(vm, "TypeError", "__dict__ must be set to a dictionary");
                return false;
            }
            CvmDict *old = p->attrs;
            cvm_incref(val);
            p->attrs = (CvmDict *)cvm_as_obj(val);
            if (old != NULL) cvm_decref(vm, cvm_from_obj(old));
            return true;
        }
        if (p->attrs == NULL) p->attrs = cvm_dict_new(vm, 4);
        cvm_dict_set(vm, p->attrs, name, val);
        return true;
    }

    if (h->kind == CVM_OBJ_LRU_CACHE) {
        CvmLRUCache *c = (CvmLRUCache *)h;
        if (val_eq_cstr(name, "__dict__")) {
            if (!cvm_is_obj(val) || cvm_as_obj(val)->kind != CVM_OBJ_DICT) {
                cvm_set_exception(vm, "TypeError", "__dict__ must be set to a dictionary");
                return false;
            }
            CvmDict *old = c->attrs;
            cvm_incref(val);
            c->attrs = (CvmDict *)cvm_as_obj(val);
            if (old != NULL) cvm_decref(vm, cvm_from_obj(old));
            return true;
        }
        if (c->attrs == NULL) c->attrs = cvm_dict_new(vm, 8);
        cvm_dict_set(vm, c->attrs, name, val);
        return true;
    }

    if (h->kind == CVM_OBJ_FUNC) {
        CvmFunc *fn = (CvmFunc *)h;
        if (val_eq_cstr(name, "__name__")) {
            cvm_incref(val);
            cvm_decref(vm, fn->name);
            fn->name = val;
            return true;
        }
        if (val_eq_cstr(name, "__defaults__")) {
            CvmTuple *old = fn->defaults;
            if (val == CVM_NONE) {
                fn->defaults = NULL;
            } else if (cvm_is_obj(val) && cvm_as_obj(val)->kind == CVM_OBJ_TUPLE) {
                cvm_incref(val);
                fn->defaults = (CvmTuple *)cvm_as_obj(val);
            } else {
                cvm_set_exception(vm, "TypeError", "__defaults__ must be set to a tuple object");
                return false;
            }
            if (old != NULL) cvm_decref(vm, cvm_from_obj(old));
            return true;
        }
        if (val_eq_cstr(name, "__kwdefaults__")) {
            CvmDict *old = fn->kwdefaults;
            if (val == CVM_NONE) {
                fn->kwdefaults = NULL;
            } else if (cvm_is_obj(val) && cvm_as_obj(val)->kind == CVM_OBJ_DICT) {
                cvm_incref(val);
                fn->kwdefaults = (CvmDict *)cvm_as_obj(val);
            } else {
                cvm_set_exception(vm, "TypeError", "__kwdefaults__ must be set to a dict object");
                return false;
            }
            if (old != NULL) cvm_decref(vm, cvm_from_obj(old));
            return true;
        }
        if (fn->attrs == NULL) fn->attrs = cvm_dict_new(vm, 4);
        cvm_dict_set(vm, fn->attrs, name, val);
        return true;
    }

    if (h->kind == CVM_OBJ_PROPERTY) {
        CvmProperty *p = (CvmProperty *)h;
        if (val_eq_cstr(name, "__doc__")) {
            CvmValue old = p->doc;
            cvm_incref(val);
            p->doc = val;
            if (old != CVM_UNBOUND) cvm_decref(vm, old);
            return true;
        }
    }

    if (h->kind == CVM_OBJ_MODULE) {
        CvmModule *m = (CvmModule *)h;
        cvm_dict_set(vm, m->dict, name, val);
        return true;
    }

    if (h->kind == CVM_OBJ_PARTIAL) {
        CvmPartial *p = (CvmPartial *)h;
        if (p->attrs == NULL || !cvm_dict_del(vm, p->attrs, name)) {
            cvm_set_exception(vm, "AttributeError", "partial object has no such attribute");
            return false;
        }
        return true;
    }

    if (h->kind == CVM_OBJ_LRU_CACHE) {
        CvmLRUCache *c = (CvmLRUCache *)h;
        if (c->attrs == NULL || !cvm_dict_del(vm, c->attrs, name)) {
            cvm_set_exception(vm, "AttributeError", "_lru_cache_wrapper object has no such attribute");
            return false;
        }
        return true;
    }

    if (h->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)h;
        CvmType *tp = inst->type;

        if ((tp->tp_flags & CVM_TPFLAG_CUSTOM_SETATTR) != 0) {
            CvmValue sa = lookup_mro_cstr(vm, tp, "__setattr__");
            if (sa != CVM_UNBOUND) {
                CvmValue args[3] = { obj, name, val };
                CvmValue res = cvm_call_value(vm, sa, args, 3, NULL);
                if (res == CVM_UNBOUND && vm->exc_pending) return false;
                cvm_decref(vm, res);
                return true;
            }
        }

        bool name_is_class = val_eq_cstr(name, "__class__");
        if (name_is_class) {
            return cvm_instance_assign_class(vm, inst, val);
        }
        if ((tp->tp_flags & CVM_TPFLAG_NO_DATA_DESCR) == 0) {
            CvmValue cls_attr = cvm_type_lookup_mro_vm(vm, tp, name);
            if (cls_attr != CVM_UNBOUND) {
                bool handled = false;
                bool ok = descr_set(vm, cls_attr, obj, val, &handled);
                if (handled) return ok;
            }
        }

        if (val_eq_cstr(name, "__dict__")) {
            if (!cvm_is_obj(val) || cvm_as_obj(val)->kind != CVM_OBJ_DICT) {
                cvm_set_exception(vm, "TypeError", "__dict__ must be set to a dictionary");
                return false;
            }
            if (inst->dict != NULL) {
                cvm_decref(vm, cvm_from_obj(inst->dict));
            }
            cvm_incref(val);
            inst->dict = (CvmDict *)cvm_as_obj(val);
            /* Invalidate inline shape IC so attribute loads read inst->dict */
            inst->hdr.aux = 0;
            return true;
        }

        if (cvm_instance_set_slot(vm, inst, name, val, NULL, NULL)) {
            return true;
        }
        if (inst->base_val != CVM_UNBOUND && cvm_is_obj(inst->base_val) &&
            cvm_as_obj(inst->base_val)->kind == CVM_OBJ_GO_PROXY &&
            (tp->tp_flags & CVM_TPFLAG_HAS_SLOTS) != 0) {
            cvm_clear_exception(vm);
            return cvm_proxy_setattr(vm, (CvmGoProxy *)cvm_as_obj(inst->base_val), name, val);
        }
        return false;
    }

    if (h->kind == CVM_OBJ_CELL && val_eq_cstr(name, "cell_contents")) {
        CvmCell *c = (CvmCell *)h;
        if (c->val != CVM_UNBOUND) cvm_decref(vm, c->val);
        cvm_incref(val);
        c->val = val;
        return true;
    }

    if (h->kind == CVM_OBJ_EXC) {
        CvmException *exc = (CvmException *)h;
        if (val_eq_cstr(name, "__context__")) {
            cvm_incref(val);
            cvm_decref(vm, exc->context);
            exc->context = val;
            return true;
        }
        if (val_eq_cstr(name, "__cause__")) {
            cvm_incref(val);
            cvm_decref(vm, exc->cause);
            exc->cause = val;
            if (val != CVM_NONE) exc->suppress_context = 1;
            return true;
        }
        if (val_eq_cstr(name, "__suppress_context__")) {
            exc->suppress_context = cvm_val_truthy(val) ? 1 : 0;
            return true;
        }
        if (val_eq_cstr(name, "__traceback__")) {
            cvm_incref(val);
            cvm_decref(vm, exc->tb);
            exc->tb = val;
            return true;
        }
        if (val_eq_cstr(name, "args")) {
            if (!cvm_is_obj(val) || cvm_as_obj(val)->kind != CVM_OBJ_TUPLE) {
                cvm_set_exception(vm, "TypeError", "args must be a tuple");
                return false;
            }
            cvm_incref(val);
            if (exc->args != NULL) cvm_decref(vm, cvm_from_obj(exc->args));
            exc->args = (CvmTuple *)cvm_as_obj(val);
            return true;
        }
        if (exc->dict == NULL) exc->dict = cvm_dict_new(vm, 4);
        cvm_dict_set(vm, exc->dict, name, val);
        return true;
    }

    cvm_set_exception(vm, "AttributeError", "object does not support attribute assignment");
    return false;
}

bool cvm_delattr(CvmVM *vm, CvmValue obj, CvmValue name) {
    if (!cvm_is_obj(obj)) {
        cvm_set_exception(vm, "AttributeError", "cannot delete attribute on immutable object");
        return false;
    }
    CvmObjHeader *h = cvm_as_obj(obj);

    if (h->kind == CVM_OBJ_GO_PROXY) {
        return cvm_proxy_delattr(vm, (CvmGoProxy *)h, name);
    }

    if (h->kind == CVM_OBJ_WEAKREF) {
        CvmWeakRef *wr = (CvmWeakRef *)h;
        if (wr->is_proxy) {
            if (wr->referent == CVM_UNBOUND) {
                cvm_set_exception(vm, "ReferenceError", "weakly-referenced object no longer exists");
                return false;
            }
            return cvm_delattr(vm, wr->referent, name);
        }
        if (wr->sub_type != NULL) {
            CvmType *tp = wr->sub_type;
            if ((tp->tp_flags & CVM_TPFLAG_NO_DATA_DESCR) == 0 && (tp->tp_flags & CVM_TPFLAG_CUSTOM_DELATTR) == 0) {
                CvmValue cls_attr = cvm_type_lookup_mro_vm(vm, tp, name);
                if (cls_attr != CVM_UNBOUND) {
                    bool handled = false;
                    bool ok = descr_delete(vm, cls_attr, obj, &handled);
                    if (handled) return ok;
                }
            }
            if (wr->sub_dict != NULL && cvm_dict_del(vm, wr->sub_dict, name)) {
                return true;
            }
            cvm_set_missing_attr_exc(vm, tp, name);
            return false;
        }
    }

    if (h->kind == CVM_OBJ_TYPE) {
        CvmType *t = (CvmType *)h;
        if ((t->tp_flags & CVM_TPFLAG_HEAPTYPE) == 0) {
            cvm_set_exception(vm, "TypeError", "cannot delete attributes of built-in/extension type");
            return false;
        }
        if (!cvm_dict_del(vm, t->dict, name)) {
            cvm_set_exception(vm, "AttributeError", "type object has no such attribute");
            return false;
        }
        cvm_type_modified(vm, t);
        return true;
    }

    if (h->kind == CVM_OBJ_MODULE) {
        CvmModule *m = (CvmModule *)h;
        if (!cvm_dict_del(vm, m->dict, name)) {
            cvm_set_exception(vm, "AttributeError", "module has no such attribute");
            return false;
        }
        return true;
    }

    if (h->kind == CVM_OBJ_PARTIAL) {
        CvmPartial *p = (CvmPartial *)h;
        if (p->attrs == NULL || !cvm_dict_del(vm, p->attrs, name)) {
            cvm_set_exception(vm, "AttributeError", "partial object has no such attribute");
            return false;
        }
        return true;
    }

    if (h->kind == CVM_OBJ_LRU_CACHE) {
        CvmLRUCache *c = (CvmLRUCache *)h;
        if (c->attrs == NULL || !cvm_dict_del(vm, c->attrs, name)) {
            cvm_set_exception(vm, "AttributeError", "_lru_cache_wrapper object has no such attribute");
            return false;
        }
        return true;
    }

    if (h->kind == CVM_OBJ_FUNC) {
        CvmFunc *fn = (CvmFunc *)h;
        if (val_eq_cstr(name, "__code__")) {
            cvm_set_exception(vm, "TypeError", "__code__ must be set to a code object");
            return false;
        }
        if (val_eq_cstr(name, "__globals__") || val_eq_cstr(name, "__closure__")) {
            cvm_set_exception(vm, "AttributeError", "readonly attribute");
            return false;
        }
        if (val_eq_cstr(name, "__name__")) {
            cvm_set_exception(vm, "TypeError", "__name__ must be set to a string object");
            return false;
        }
        if (val_eq_cstr(name, "__qualname__")) {
            cvm_set_exception(vm, "TypeError", "__qualname__ must be set to a string object");
            return false;
        }
        if (val_eq_cstr(name, "__dict__")) {
            cvm_set_exception(vm, "TypeError", "cannot delete __dict__");
            return false;
        }
        if (val_eq_cstr(name, "__defaults__")) {
            if (fn->defaults != NULL) {
                cvm_decref(vm, cvm_from_obj(fn->defaults));
                fn->defaults = NULL;
            }
            return true;
        }
        if (val_eq_cstr(name, "__kwdefaults__")) {
            if (fn->kwdefaults != NULL) {
                cvm_decref(vm, cvm_from_obj(fn->kwdefaults));
                fn->kwdefaults = NULL;
            }
            return true;
        }
        if (val_eq_cstr(name, "__doc__") || val_eq_cstr(name, "__module__")) {
            if (fn->attrs == NULL) fn->attrs = cvm_dict_new(vm, 4);
            cvm_dict_set(vm, fn->attrs, name, CVM_NONE);
            return true;
        }
        if (val_eq_cstr(name, "__annotations__")) {
            if (fn->attrs != NULL) {
                cvm_dict_del(vm, fn->attrs, name);
                CvmValue kann = make_cstr(vm, "__annotate__");
                cvm_dict_del(vm, fn->attrs, kann);
                cvm_decref(vm, kann);
            }
            return true;
        }
        if (fn->attrs == NULL || !cvm_dict_del(vm, fn->attrs, name)) {
            cvm_set_exception(vm, "AttributeError", "'function' object has no attribute");
            return false;
        }
        return true;
    }

    if (h->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)h;
        CvmType *tp = inst->type;

        if ((tp->tp_flags & CVM_TPFLAG_CUSTOM_DELATTR) != 0) {
            CvmValue da = lookup_mro_cstr(vm, tp, "__delattr__");
            if (da != CVM_UNBOUND) {
                CvmValue args[2] = { obj, name };
                CvmValue res = cvm_call_value(vm, da, args, 2, NULL);
                if (res == CVM_UNBOUND && vm->exc_pending) return false;
                cvm_decref(vm, res);
                return true;
            }
        }

        CvmValue cls_attr = cvm_type_lookup_mro_vm(vm, tp, name);
        if (cls_attr != CVM_UNBOUND) {
            bool handled = false;
            bool ok = descr_delete(vm, cls_attr, obj, &handled);
            if (handled) return ok;
        }

        if (!cvm_instance_del_slot(vm, inst, name)) {
            cvm_set_exception(vm, "AttributeError", "object has no such attribute");
            return false;
        }
        return true;
    }

    cvm_set_exception(vm, "AttributeError", "object does not support attribute deletion");
    return false;
}

bool cvm_hasattr(CvmVM *vm, CvmValue obj, CvmValue name) {
    CvmValue v = cvm_getattr(vm, obj, name);
    if (v == CVM_UNBOUND && vm->exc_pending) {
        if (strcmp(vm->exc_type, "AttributeError") == 0) {
            cvm_clear_exception(vm);
            return false;
        }
        return false;
    }
    cvm_decref(vm, v);
    return true;
}

CvmValue cvm_getattr_default(CvmVM *vm, CvmValue obj, CvmValue name, CvmValue defval) {
    CvmValue v = cvm_getattr(vm, obj, name);
    if (v == CVM_UNBOUND && vm->exc_pending) {
        if (strcmp(vm->exc_type, "AttributeError") == 0) {
            cvm_clear_exception(vm);
            cvm_incref(defval);
            return defval;
        }
        return CVM_UNBOUND;
    }
    return v;
}

__attribute__((noinline))
static bool cvm_type_has_typing_generic_base(CvmVM *vm, CvmType *cls) {
    if (cls == NULL || cls->mro == NULL) return false;
    for (uint32_t i = 1; i < cls->mro->len; i++) {
        CvmValue bv = cls->mro->items[i];
        if (!cvm_is_obj(bv) || cvm_as_obj(bv)->kind != CVM_OBJ_TYPE) continue;
        CvmType *bt = (CvmType *)cvm_as_obj(bv);
        if (bt->dict == NULL) continue;
        char ntmp[8], mtmp[8];
        const char *np = NULL, *mp = NULL;
        uint32_t nl = 0, ml = 0;
        if (!cvm_str_view(bt->name, ntmp, &np, &nl)) continue;
        bool is_generic = (nl == 7 && memcmp(np, "Generic", 7) == 0) ||
                          (nl == 8 && memcmp(np, "Protocol", 8) == 0);
        if (!is_generic) continue;
        CvmValue mv = CVM_UNBOUND;
        if (dict_get_cstr(vm, bt->dict, "__module__", &mv) &&
            cvm_str_view(mv, mtmp, &mp, &ml) && ml == 6 && memcmp(mp, "typing", 6) == 0) {
            return true;
        }
    }
    return false;
}

__attribute__((noinline))
static CvmType *cvm_resolve_proxy_super_type(CvmVM *vm, CvmValue prox, CvmType *obj_type) {
    char ntmp[8], mtmp[8];
    const char *np = NULL, *mp = NULL;
    uint32_t nl = 0, ml = 0;
    char nbuf[64], mbuf[64];
    bool okn = false, okm = false;
    if (cvm_go_proxy_shadow_meta(vm, prox, nbuf, sizeof(nbuf), mbuf, sizeof(mbuf))) {
        np = nbuf;
        nl = (uint32_t)strlen(nbuf);
        okn = nl > 0;
        mp = mbuf;
        ml = (uint32_t)strlen(mbuf);
        okm = ml > 0;
    } else {
        CvmValue kn = make_cstr(vm, "__name__");
        CvmValue nv = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(prox), kn);
        cvm_decref(vm, kn);
        CvmValue km = make_cstr(vm, "__module__");
        CvmValue mv = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(prox), km);
        cvm_decref(vm, km);
        okn = nv != CVM_UNBOUND && cvm_str_view(nv, ntmp, &np, &nl);
        okm = mv != CVM_UNBOUND && cvm_str_view(mv, mtmp, &mp, &ml);
        if (nv != CVM_UNBOUND) cvm_decref(vm, nv);
        if (mv != CVM_UNBOUND) cvm_decref(vm, mv);
        if (vm->exc_pending) cvm_clear_exception(vm);
    }
    if (!okn || obj_type == NULL || obj_type->mro == NULL) return NULL;
    for (uint32_t i = 0; i < obj_type->mro->len; i++) {
        CvmValue bv = obj_type->mro->items[i];
        if (!cvm_is_obj(bv) || cvm_as_obj(bv)->kind != CVM_OBJ_TYPE) continue;
        CvmType *bt = (CvmType *)cvm_as_obj(bv);
        char btmp[8]; const char *bp = NULL; uint32_t bl = 0;
        if (!cvm_str_view(bt->name, btmp, &bp, &bl) || bl != nl || memcmp(bp, np, nl) != 0) continue;
        if (okm && bt->dict != NULL) {
            CvmValue bmv = CVM_UNBOUND;
            char bmt[8]; const char *bmp = NULL; uint32_t bml = 0;
            if (dict_get_cstr(vm, bt->dict, "__module__", &bmv) &&
                (bmp = NULL, cvm_str_view(bmv, bmt, &bmp, &bml))) {
                if (bml != ml || memcmp(bmp, mp, ml) != 0) continue;
            }
        }
        return bt;
    }
    return NULL;
}

/* --- Calling a CvmType (instantiation & type()) --- */

__attribute__((noinline))
CvmValue cvm_type_of_go_proxy(CvmVM *vm, CvmValue obj) {
    if (((CvmGoProxy *)cvm_as_obj(obj))->proxy_flags & CVM_PROXY_FLAG_BUILTIN_FN) {
        CvmValue tv = cvm_from_obj(vm->type_builtin_function);
        cvm_incref(tv);
        return tv;
    }
    int is_type = cvm_proxy_isinstance(vm, obj, cvm_from_obj(vm->type_type));
    if (is_type == 1) {
        CvmValue tv = cvm_from_obj(vm->type_type);
        cvm_incref(tv);
        return tv;
    }
    if (is_type < 0) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return CVM_UNBOUND;
    }
    CvmValue kcls = cvm_string_new(vm, "__class__", 9);
    CvmValue cls = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(obj), kcls);
    cvm_decref(vm, kcls);
    return cls;
}

static CvmValue cvm_type_call_direct(CvmVM *vm, CvmType *t, const CvmValue *args,
                                     uint32_t argc, CvmDict *kwargs);

CVM_PRESERVE_MOST CvmValue cvm_type_call(CvmVM *vm, CvmType *t, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    if (t == vm->type_type) {
        if (argc == 1 && (kwargs == NULL || kwargs->count == 0)) {
            if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_GO_PROXY) {
                CvmValue cls = cvm_type_of_go_proxy(vm, args[0]);
                if (cls != CVM_UNBOUND) return cls;
            }
            CvmType *res = cvm_val_type(vm, args[0]);
            cvm_incref(cvm_from_obj(res));
            return cvm_from_obj(res);
        }
        if (argc == 3) {
            if (!cvm_is_obj(args[1]) || cvm_as_obj(args[1])->kind != CVM_OBJ_TUPLE) {
                cvm_set_exception(vm, "TypeError", "type() argument 2 must be tuple");
                return CVM_UNBOUND;
            }
            CvmTuple *bases = (CvmTuple *)cvm_as_obj(args[1]);
            CvmType *winner = vm->type_type;
            for (uint32_t i = 0; i < bases->len; i++) {
                CvmValue bv = bases->items[i];
                if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_TYPE) {
                    CvmType *bm = ((CvmType *)cvm_as_obj(bv))->metaclass;
                    if (bm != NULL && cvm_type_is_subclass(bm, winner)) {
                        winner = bm;
                    }
                }
            }
            if (winner != vm->type_type) {
                return cvm_type_call(vm, winner, args, argc, kwargs);
            }
            CvmValue new_args[4] = { cvm_from_obj(vm->type_type), args[0], args[1], args[2] };
            CvmValue new_fn = lookup_mro_cstr(vm, vm->type_type, "__new__");
            if (new_fn != CVM_UNBOUND) {
                if (cvm_is_obj(new_fn) && cvm_as_obj(new_fn)->kind == CVM_OBJ_STATICMETHOD) {
                    new_fn = ((CvmStaticMethod *)cvm_as_obj(new_fn))->callable;
                }
                return cvm_call_value(vm, new_fn, new_args, 4, kwargs);
            }
            if (!cvm_is_obj(args[2]) || cvm_as_obj(args[2])->kind != CVM_OBJ_DICT) {
                cvm_set_exception(vm, "TypeError", "type() expects (name, bases_tuple, dict)");
                return CVM_UNBOUND;
            }
            CvmDict *ns = (CvmDict *)cvm_as_obj(args[2]);
            CvmType *nt = cvm_type_new(vm, args[0], bases, ns, vm->type_type,
                                       CVM_TPFLAG_HEAPTYPE | CVM_TPFLAG_BASETYPE);
            if (nt == NULL) return CVM_UNBOUND;
            return cvm_from_obj(nt);
        }
        cvm_set_exception(vm, "TypeError", "type() takes 1 or 3 arguments");
        return CVM_UNBOUND;
    }

    if (t == vm->type_object) {
        if (argc != 0 || (kwargs != NULL && kwargs->count != 0)) {
            cvm_set_exception(vm, "TypeError", "object() takes no arguments");
            return CVM_UNBOUND;
        }
        return cvm_from_obj(cvm_instance_new(vm, vm->type_object));
    }

    if (t->tp_call != NULL) {
        return t->tp_call(vm, cvm_from_obj(t), args, argc, kwargs);
    }

    /* Metaclass __call__ override (e.g., EnumType.__call__, LexerMeta.__call__) */
    if (t->metaclass != NULL && t->metaclass != vm->type_type) {
        CvmValue meta_call = lookup_mro_cstr(vm, t->metaclass, "__call__");
        if (meta_call != CVM_UNBOUND &&
            !(cvm_is_obj(meta_call) && cvm_as_obj(meta_call)->kind == CVM_OBJ_METHOD_DESCR &&
              ((CvmMethodDescr *)cvm_as_obj(meta_call))->owner_type == vm->type_type)) {
            if (cvm_is_obj(meta_call) && cvm_as_obj(meta_call)->kind == CVM_OBJ_TYPE &&
                (CvmType *)cvm_as_obj(meta_call) == vm->type_dict) {
                return cvm_call_value(vm, meta_call, args, argc, kwargs);
            }
            CvmValue *margs = (CvmValue *)malloc((size_t)(argc + 1U) * sizeof(CvmValue));
            if (!margs) abort();
            margs[0] = cvm_from_obj(t);
            for (uint32_t i = 0; i < argc; i++) margs[i + 1U] = args[i];
            CvmValue r = cvm_call_value(vm, meta_call, margs, argc + 1U, kwargs);
            free(margs);
            return r;
        }
    }

    return cvm_type_call_direct(vm, t, args, argc, kwargs);
}

static bool cvm_check_abstract_inst(CvmVM *vm, CvmType *cls);

CVM_COLD_HELPER
static bool cvm_go_proxy_matches_subclass(CvmVM *vm, CvmValue obj, CvmType *t) {
    int r = cvm_proxy_isinstance(vm, obj, cvm_from_obj(t));
    if (r < 0 && vm->exc_pending) {
        cvm_clear_exception(vm);
        return false;
    }
    return r == 1;
}

static CvmValue cvm_type_call_direct(CvmVM *vm, CvmType *t, const CvmValue *args,
                                     uint32_t argc, CvmDict *kwargs) {
    /* Fast path: plain user class with default object.__new__ (no custom __new__,
     * not an exception or builtin subclass). Avoids MRO lookup and malloc/free
     * for small argument lists. */
    if (CVM_LIKELY((t->tp_flags & CVM_TPFLAG_DEFAULT_NEW) != 0)) {
        if (CVM_UNLIKELY(t->metaclass != NULL && t->metaclass != vm->type_type)) {
            if (!cvm_check_abstract_inst(vm, t)) return CVM_UNBOUND;
        }
        CvmInstance *inst = cvm_instance_new(vm, t);
        CvmValue obj = cvm_from_obj(inst);
        if (inst->base_val == CVM_UNBOUND && t->bases != NULL) {
            for (uint32_t i = 0; i < t->bases->len; i++) {
                CvmValue bv = t->bases->items[i];
                if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_TYPE &&
                    (CvmType *)cvm_as_obj(bv) == vm->type_property) {
                    CvmValue nb = vm->type_property->tp_call(vm, cvm_from_obj(vm->type_property), args, argc, kwargs);
                    if (nb == CVM_UNBOUND) {
                        if (vm->exc_pending) { cvm_decref(vm, obj); return CVM_UNBOUND; }
                    } else {
                        inst->base_val = nb;
                    }
                    break;
                }
                if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY) {
                    CvmValue nb = cvm_proxy_new_instance(vm, (CvmGoProxy *)cvm_as_obj(bv));
                    if (nb == CVM_UNBOUND) {
                        cvm_clear_exception(vm);
                    } else {
                        inst->base_val = nb;
                    }
                    break;
                }
            }
        }
        CvmValue init_fn = t->cached_init_fn;
        if (inst->base_val != CVM_UNBOUND &&
            cvm_is_obj(inst->base_val) && cvm_as_obj(inst->base_val)->kind == CVM_OBJ_GO_PROXY) {
            bool use_deleg = (init_fn == CVM_UNBOUND);
            if (!use_deleg) {
                CvmValue k_init = make_cstr(vm, "__init__");
                CvmValue obj_init = cvm_type_lookup_mro(vm->type_object, k_init);
                cvm_decref(vm, k_init);
                use_deleg = (obj_init != CVM_UNBOUND && init_fn == obj_init);
            }
            if (use_deleg) {
                CvmValue k2 = make_cstr(vm, "__init__");
                CvmValue pv = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(inst->base_val), k2);
                cvm_decref(vm, k2);
                if (pv != CVM_UNBOUND) {
                    CvmValue res = cvm_call_value(vm, pv, args, argc, kwargs);
                    cvm_decref(vm, pv);
                    if (res == CVM_UNBOUND && vm->exc_pending) {
                        cvm_decref(vm, obj);
                        return CVM_UNBOUND;
                    }
                    if (res != CVM_UNBOUND) cvm_decref(vm, res);
                    return obj;
                }
                if (vm->exc_pending) cvm_clear_exception(vm);
            }
        }
        if (init_fn != CVM_UNBOUND) {
            CvmValue stack_args[16];
            CvmValue *init_args = (argc < 15U) ? stack_args
                                               : (CvmValue *)malloc((size_t)(argc + 1U) * sizeof(CvmValue));
            if (!init_args) abort();
            init_args[0] = obj;
            for (uint32_t i = 0; i < argc; i++) {
                init_args[i + 1U] = args[i];
            }
            CvmValue res = cvm_call_value(vm, init_fn, init_args, argc + 1U, kwargs);
            if (init_args != stack_args) free(init_args);
            if (res == CVM_UNBOUND && vm->exc_pending) {
                cvm_decref(vm, obj);
                return CVM_UNBOUND;
            }
            if (res != CVM_NONE) {
                cvm_decref(vm, res);
                cvm_decref(vm, obj);
                cvm_set_exception(vm, "TypeError", "__init__() should return None");
                return CVM_UNBOUND;
            }
            cvm_decref(vm, res);
        }
        return obj;
    }

    if ((t->tp_flags & CVM_TPFLAG_IS_EXC) != 0 && (t->tp_flags & CVM_TPFLAG_HEAPTYPE) == 0) {
        CvmValue import_err = cvm_try_import_error_call(vm, t, args, argc, kwargs);
        if (import_err != CVM_NOT_IMPL) return import_err;
        if (vm->type_os_error != NULL && cvm_type_is_subclass(t, vm->type_os_error)) {
            return cvm_oserror_call(vm, t, args, argc, kwargs);
        }
        CvmTuple *arg_tup = cvm_tuple_new(vm, argc);
        for (uint32_t i = 0; i < argc; i++) {
            cvm_incref(args[i]);
            arg_tup->items[i] = args[i];
        }
        CvmException *exc = cvm_exception_new(vm, t, arg_tup);
        cvm_decref(vm, cvm_from_obj(arg_tup));
        return cvm_from_obj(exc);
    }

    /* 1. __new__ (fast path via borrowed cached_new_fn, refreshed on cvm_type_modified) */
    CvmValue obj = CVM_UNBOUND;
    CvmValue new_fn = t->cached_new_fn;
    if (new_fn == CVM_NONE) {
        new_fn = lookup_mro_cstr(vm, t, "__new__");
    }
    if (new_fn != CVM_UNBOUND) {
        CvmValue new_stack[16];
        CvmValue *new_args = (argc < 15U) ? new_stack
                                          : (CvmValue *)malloc((size_t)(argc + 1U) * sizeof(CvmValue));
        if (!new_args) abort();
        new_args[0] = cvm_from_obj(t);
        for (uint32_t i = 0; i < argc; i++) {
            new_args[i + 1U] = args[i];
        }
        /* Unwrap staticmethod if stored as staticmethod */
        if (cvm_is_obj(new_fn) && cvm_as_obj(new_fn)->kind == CVM_OBJ_STATICMETHOD) {
            new_fn = ((CvmStaticMethod *)cvm_as_obj(new_fn))->callable;
        }
        obj = cvm_call_value(vm, new_fn, new_args, argc + 1U, kwargs);
        if (new_args != new_stack) free(new_args);
        if (obj == CVM_UNBOUND && vm->exc_pending) {
            return CVM_UNBOUND;
        }
    } else {
        if (!cvm_check_abstract_inst(vm, t)) return CVM_UNBOUND;
        obj = cvm_from_obj(cvm_instance_new(vm, t));
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(obj);
        if (cvm_type_is_subclass(t, vm->type_str) && t != vm->type_str) {
            CvmValue bv = vm->type_str->tp_call(vm, cvm_from_obj(vm->type_str), args, argc, kwargs);
            if (bv == CVM_UNBOUND && vm->exc_pending) { cvm_decref(vm, obj); return CVM_UNBOUND; }
            inst->base_val = bv;
        } else if (cvm_type_is_subclass(t, vm->type_int) && t != vm->type_int && t != vm->type_bool) {
            CvmValue bv = vm->type_int->tp_call(vm, cvm_from_obj(vm->type_int), args, argc, kwargs);
            if (bv == CVM_UNBOUND && vm->exc_pending) { cvm_decref(vm, obj); return CVM_UNBOUND; }
            inst->base_val = bv;
        } else if (cvm_type_is_subclass(t, vm->type_float) && t != vm->type_float) {
            CvmValue bv = vm->type_float->tp_call(vm, cvm_from_obj(vm->type_float), args, argc, kwargs);
            if (bv == CVM_UNBOUND && vm->exc_pending) { cvm_decref(vm, obj); return CVM_UNBOUND; }
            inst->base_val = bv;
        } else if (cvm_type_is_subclass(t, vm->type_tuple) && t != vm->type_tuple) {
            CvmValue bv = vm->type_tuple->tp_call(vm, cvm_from_obj(vm->type_tuple), args, argc, kwargs);
            if (bv == CVM_UNBOUND && vm->exc_pending) { cvm_decref(vm, obj); return CVM_UNBOUND; }
            inst->base_val = bv;
        } else if (cvm_type_is_subclass(t, vm->type_bytes) && t != vm->type_bytes) {
            CvmValue bv = vm->type_bytes->tp_call(vm, cvm_from_obj(vm->type_bytes), args, argc, kwargs);
            if (bv == CVM_UNBOUND && vm->exc_pending) { cvm_decref(vm, obj); return CVM_UNBOUND; }
            inst->base_val = bv;
        } else if (cvm_type_is_subclass(t, vm->type_list) && t != vm->type_list) {
            CvmValue bv = vm->type_list->tp_call(vm, cvm_from_obj(vm->type_list), args, argc, kwargs);
            if (bv == CVM_UNBOUND && vm->exc_pending) { cvm_decref(vm, obj); return CVM_UNBOUND; }
            inst->base_val = bv;
        } else if (cvm_type_is_subclass(t, vm->type_dict) && t != vm->type_dict) {
            CvmValue bv = vm->type_dict->tp_call(vm, cvm_from_obj(vm->type_dict), args, argc, kwargs);
            if (bv == CVM_UNBOUND && vm->exc_pending) { cvm_decref(vm, obj); return CVM_UNBOUND; }
            inst->base_val = bv;
        } else if (cvm_type_is_subclass(t, vm->type_set) && t != vm->type_set) {
            CvmValue bv = vm->type_set->tp_call(vm, cvm_from_obj(vm->type_set), args, argc, kwargs);
            if (bv == CVM_UNBOUND && vm->exc_pending) { cvm_decref(vm, obj); return CVM_UNBOUND; }
            inst->base_val = bv;
        } else if (cvm_type_is_subclass(t, vm->type_frozenset) && t != vm->type_frozenset) {
            CvmValue bv = vm->type_frozenset->tp_call(vm, cvm_from_obj(vm->type_frozenset), args, argc, kwargs);
            if (bv == CVM_UNBOUND && vm->exc_pending) { cvm_decref(vm, obj); return CVM_UNBOUND; }
            inst->base_val = bv;
        } else if (cvm_type_is_subclass(t, vm->type_property) && t != vm->type_property) {
            CvmValue bv = vm->type_property->tp_call(vm, cvm_from_obj(vm->type_property), args, argc, kwargs);
            if (bv == CVM_UNBOUND && vm->exc_pending) { cvm_decref(vm, obj); return CVM_UNBOUND; }
            inst->base_val = bv;
        }
    }
    if ((t->tp_flags & CVM_TPFLAG_IS_EXC) != 0 && cvm_is_obj(obj) &&
        cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *einst = (CvmInstance *)cvm_as_obj(obj);
        CvmTuple *arg_tup = cvm_tuple_new(vm, argc);
        for (uint32_t i = 0; i < argc; i++) {
            cvm_incref(args[i]);
            arg_tup->items[i] = args[i];
        }
        CvmValue k_args = make_cstr(vm, "args");
        cvm_instance_set_slot(vm, einst, k_args, cvm_from_obj(arg_tup), NULL, NULL);
        cvm_decref(vm, k_args);
        cvm_decref(vm, cvm_from_obj(arg_tup));
        CvmValue k_tb = make_cstr(vm, "__traceback__");
        cvm_instance_set_slot(vm, einst, k_tb, CVM_NONE, NULL, NULL);
        cvm_decref(vm, k_tb);
    }

    /* Mirrored Go-base counterpart for native subclass instances */
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE && t->bases != NULL) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(obj);
        if (inst->base_val == CVM_UNBOUND) {
            for (uint32_t i = 0; i < t->bases->len; i++) {
                CvmValue bv = t->bases->items[i];
                if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY) {
                    CvmValue nb = cvm_proxy_new_instance(vm, (CvmGoProxy *)cvm_as_obj(bv));
                    if (nb == CVM_UNBOUND) {
                        cvm_clear_exception(vm);
                    } else {
                        inst->base_val = nb;
                    }
                    break;
                }
            }
        }
    }

    /* 2. __init__ if obj is an instance of t */
    CvmType *obj_type = cvm_val_type(vm, obj);
    bool is_sub = cvm_type_is_subclass(obj_type, t);
    if (!is_sub && cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_GO_PROXY) {
        if (cvm_go_proxy_matches_subclass(vm, obj, t)) {
            obj_type = t;
            is_sub = true;
        }
    }
    if (is_sub) {
        CvmValue init_fn = obj_type->cached_init_fn;
        bool delegated_init = false;
        if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE) {
            CvmInstance *inst = (CvmInstance *)cvm_as_obj(obj);
            if (inst->base_val != CVM_UNBOUND && cvm_is_obj(inst->base_val) &&
                cvm_as_obj(inst->base_val)->kind == CVM_OBJ_GO_PROXY) {
                bool use_deleg = (init_fn == CVM_UNBOUND);
                if (!use_deleg) {
                    CvmValue k_init = make_cstr(vm, "__init__");
                    CvmValue obj_init = cvm_type_lookup_mro(vm->type_object, k_init);
                    cvm_decref(vm, k_init);
                    use_deleg = (obj_init != CVM_UNBOUND && init_fn == obj_init);
                }
                if (use_deleg) {
                    CvmValue k2 = make_cstr(vm, "__init__");
                    CvmValue pv = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(inst->base_val), k2);
                    cvm_decref(vm, k2);
                    if (pv != CVM_UNBOUND) {
                        CvmValue res = cvm_call_value(vm, pv, args, argc, kwargs);
                        cvm_decref(vm, pv);
                        if (res == CVM_UNBOUND && vm->exc_pending) {
                            cvm_decref(vm, obj);
                            return CVM_UNBOUND;
                        }
                        if (res != CVM_UNBOUND) cvm_decref(vm, res);
                        delegated_init = true;
                    } else if (vm->exc_pending) {
                        cvm_clear_exception(vm);
                    }
                }
            }
        }
        if (!delegated_init && init_fn != CVM_UNBOUND) {
            CvmValue init_stack[16];
            CvmValue *init_args = (argc < 15U) ? init_stack
                                               : (CvmValue *)malloc((size_t)(argc + 1U) * sizeof(CvmValue));
            if (!init_args) abort();
            init_args[0] = obj;
            for (uint32_t i = 0; i < argc; i++) {
                init_args[i + 1U] = args[i];
            }
            CvmValue res = cvm_call_value(vm, init_fn, init_args, argc + 1U, kwargs);
            if (init_args != init_stack) free(init_args);
            if (res == CVM_UNBOUND && vm->exc_pending) {
                cvm_decref(vm, obj);
                return CVM_UNBOUND;
            }
            if (res != CVM_NONE) {
                cvm_decref(vm, res);
                cvm_decref(vm, obj);
                cvm_set_exception(vm, "TypeError", "__init__() should return None");
                return CVM_UNBOUND;
            }
            cvm_decref(vm, res);
        }
    }

    return obj;
}

/* --- __build_class__ --- */

CVM_COLD_HELPER static bool cvm_call_set_name_proxy(CvmVM *vm, CvmValue v, CvmValue cls_val, CvmValue k) {
    CvmValue k_sn = cvm_string_new(vm, "__set_name__", 12);
    CvmValue sn = cvm_getattr(vm, v, k_sn);
    cvm_decref(vm, k_sn);
    if (sn == CVM_UNBOUND) {
        if (vm->exc_pending) {
            if (strcmp(vm->exc_type, "AttributeError") == 0) {
                cvm_clear_exception(vm);
                return true;
            }
            return false;
        }
        return true;
    }
    CvmValue sn_args[2] = { cls_val, k };
    CvmValue r = cvm_call_value(vm, sn, sn_args, 2, NULL);
    cvm_decref(vm, sn);
    if (r == CVM_UNBOUND && vm->exc_pending) {
        return false;
    }
    if (r != CVM_UNBOUND) {
        cvm_decref(vm, r);
    }
    return true;
}

CvmValue cvm_build_class(CvmVM *vm, CvmValue body_fn, CvmValue name,
                         CvmValue bases_val, CvmValue kwds_val, CvmDict *globals) {
    (void)globals;
    /* Normalize bases into a CvmTuple */
    CvmTuple *bases_tup = NULL;
    if (cvm_is_obj(bases_val) && cvm_as_obj(bases_val)->kind == CVM_OBJ_TUPLE) {
        bases_tup = (CvmTuple *)cvm_as_obj(bases_val);
        cvm_incref(bases_val);
    } else if (cvm_is_obj(bases_val) && cvm_as_obj(bases_val)->kind == CVM_OBJ_LIST) {
        CvmList *lst = (CvmList *)cvm_as_obj(bases_val);
        bases_tup = cvm_tuple_new(vm, lst->len);
        for (uint32_t i = 0; i < lst->len; i++) {
            cvm_incref(lst->items[i]);
            bases_tup->items[i] = lst->items[i];
        }
    } else if (bases_val == CVM_NONE) {
        bases_tup = cvm_tuple_new(vm, 0);
    } else {
        bases_tup = cvm_tuple_new(vm, 1);
        cvm_incref(bases_val);
        bases_tup->items[0] = bases_val;
    }

    /* Expand __mro_entries__ (PEP 560: Generic[T], NamedTuple, etc.) and normalize proxy bases */
    CvmValue orig_bases_val = CVM_UNBOUND;
    if (bases_tup->len > 0) {
        CvmList *resolved = cvm_list_new(vm, bases_tup->len);
        for (uint32_t i = 0; i < bases_tup->len; i++) {
            CvmValue bv = bases_tup->items[i];
            if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_TYPE) {
                cvm_list_append(vm, resolved, bv);
                continue;
            }
            if (vm->type_dynamic_class_attr != NULL && cvm_is_obj(bv) &&
                cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY) {
                /* Go-backed DynamicClassAttribute base: substitute the
                 * native type so subclass MRO and __init__ storage work
                 * (enum.property depends on this). */
                CvmValue k_nm = make_cstr(vm, "__name__");
                CvmValue nm = cvm_getattr(vm, bv, k_nm);
                cvm_decref(vm, k_nm);
                bool is_dca = false;
                if (nm != CVM_UNBOUND) {
                    char tmp[8];
                    const char *p = NULL;
                    uint32_t len = 0;
                    if (cvm_str_view(nm, tmp, &p, &len) && len == 21 &&
                        memcmp(p, "DynamicClassAttribute", 21) == 0) {
                        is_dca = true;
                    }
                    cvm_decref(vm, nm);
                } else {
                    cvm_clear_exception(vm);
                }
                if (is_dca) {
                    cvm_list_append(vm, resolved, cvm_from_obj(vm->type_dynamic_class_attr));
                    continue;
                }
            }
            CvmValue k_mro = make_cstr(vm, "__mro_entries__");
            CvmValue mro_fn = cvm_getattr(vm, bv, k_mro);
            cvm_decref(vm, k_mro);
            if (mro_fn != CVM_UNBOUND) {
                if (orig_bases_val == CVM_UNBOUND) {
                    orig_bases_val = cvm_from_obj(bases_tup);
                    cvm_incref(orig_bases_val);
                }
                CvmValue orig = cvm_from_obj(bases_tup);
                CvmValue entries = cvm_call_value(vm, mro_fn, &orig, 1, NULL);
                cvm_decref(vm, mro_fn);
                if (entries == CVM_UNBOUND && vm->exc_pending) {
                    cvm_decref(vm, cvm_from_obj(resolved));
                    cvm_decref(vm, cvm_from_obj(bases_tup));
                    if (orig_bases_val != CVM_UNBOUND) cvm_decref(vm, orig_bases_val);
                    return CVM_UNBOUND;
                }
                CvmValue it = cvm_get_iter(vm, entries);
                cvm_decref(vm, entries);
                if (it != CVM_UNBOUND) {
                    for (;;) {
                        bool ex = false;
                        CvmValue eb = cvm_iter_next(vm, it, &ex);
                        if (ex) break;
                        if (eb == CVM_UNBOUND && vm->exc_pending) {
                            cvm_decref(vm, it);
                            cvm_decref(vm, cvm_from_obj(resolved));
                            cvm_decref(vm, cvm_from_obj(bases_tup));
                            if (orig_bases_val != CVM_UNBOUND) cvm_decref(vm, orig_bases_val);
                            return CVM_UNBOUND;
                        }
                        cvm_list_append(vm, resolved, eb);
                        cvm_decref(vm, eb);
                    }
                    cvm_decref(vm, it);
                }
            } else {
                cvm_clear_exception(vm);
                cvm_list_append(vm, resolved, bv);
            }
        }
        CvmTuple *new_bases = cvm_tuple_new(vm, resolved->len);
        for (uint32_t i = 0; i < resolved->len; i++) {
            cvm_incref(resolved->items[i]);
            new_bases->items[i] = resolved->items[i];
        }
        cvm_decref(vm, cvm_from_obj(resolved));
        cvm_decref(vm, cvm_from_obj(bases_tup));
        bases_tup = new_bases;
    }

    /* Extract metaclass & remaining kwargs */
    CvmType *meta = vm->type_type;
    CvmDict *init_sub_kw = NULL;
    if (cvm_is_obj(kwds_val) && cvm_as_obj(kwds_val)->kind == CVM_OBJ_DICT) {
        CvmDict *kd = (CvmDict *)cvm_as_obj(kwds_val);
        uint32_t kn = cvm_dict_nentries(kd);
        init_sub_kw = cvm_dict_new(vm, kd->count + 4U);
        for (uint32_t i = 0; i < kn; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (cvm_dict_entry_at_idx(kd, i, &k, &v)) {
                if (val_eq_cstr(k, "metaclass")) {
                    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_TYPE) {
                        meta = (CvmType *)cvm_as_obj(v);
                    }
                } else {
                    cvm_dict_set(vm, init_sub_kw, k, v);
                }
            }
        }
    }

    /* Pick most-derived metaclass among bases */
    for (uint32_t i = 0; i < bases_tup->len; i++) {
        CvmValue bv = bases_tup->items[i];
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_TYPE) {
            CvmType *bm = ((CvmType *)cvm_as_obj(bv))->metaclass;
            if (bm != NULL && cvm_type_is_subclass(bm, meta)) {
                meta = bm;
            }
        }
    }

    /* Default base is (object,) only for plain type (custom metaclasses receive empty bases=()) */
    if (bases_tup->len == 0 && meta == vm->type_type) {
        cvm_decref(vm, cvm_from_obj(bases_tup));
        bases_tup = cvm_tuple_new(vm, 1);
        cvm_incref(cvm_from_obj(vm->type_object));
        bases_tup->items[0] = cvm_from_obj(vm->type_object);
    }

    /* Create class namespace dict (calling meta.__prepare__ when custom metaclass defines it) */
    CvmValue ns_val = CVM_UNBOUND;
    CvmDict *ns_dict = NULL;
    if (meta != vm->type_type) {
        CvmValue prep = lookup_mro_cstr(vm, meta, "__prepare__");
        if (prep != CVM_UNBOUND) {
            CvmValue pargs[2] = { name, cvm_from_obj(bases_tup) };
            CvmValue pfn = prep;
            if (cvm_is_obj(pfn) && cvm_as_obj(pfn)->kind == CVM_OBJ_CLASSMETHOD) {
                pfn = ((CvmClassMethod *)cvm_as_obj(pfn))->callable;
                CvmValue cargs[3] = { cvm_from_obj(meta), name, cvm_from_obj(bases_tup) };
                ns_val = cvm_call_value(vm, pfn, cargs, 3, init_sub_kw);
            } else {
                ns_val = cvm_call_value(vm, pfn, pargs, 2, init_sub_kw);
            }
            if (ns_val == CVM_UNBOUND && vm->exc_pending) {
                cvm_decref(vm, cvm_from_obj(bases_tup));
                if (orig_bases_val != CVM_UNBOUND) { cvm_decref(vm, orig_bases_val); orig_bases_val = CVM_UNBOUND; } if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
                return CVM_UNBOUND;
            }
            if (cvm_is_obj(ns_val) && cvm_as_obj(ns_val)->kind == CVM_OBJ_DICT) {
                ns_dict = (CvmDict *)cvm_as_obj(ns_val);
            } else if (cvm_is_obj(ns_val) && cvm_as_obj(ns_val)->kind == CVM_OBJ_INSTANCE) {
                CvmInstance *ni = (CvmInstance *)cvm_as_obj(ns_val);
                if (cvm_is_obj(ni->base_val) && cvm_as_obj(ni->base_val)->kind == CVM_OBJ_DICT) {
                    ns_dict = (CvmDict *)cvm_as_obj(ni->base_val);
                }
            }
        }
    }
    if (ns_val == CVM_UNBOUND) {
        ns_dict = cvm_dict_new(vm, 16);
        ns_val = cvm_from_obj(ns_dict);
    }

    /* Execute class body (either CvmFunc* or raw CvmCodeObject*) with locals_dict = ns_dict */
    CvmFunc *body_func = NULL;
    bool temp_func = false;
    if (cvm_is_obj(body_fn) && cvm_as_obj(body_fn)->kind == CVM_OBJ_FUNC) {
        body_func = (CvmFunc *)cvm_as_obj(body_fn);
    } else if (cvm_is_obj(body_fn) && cvm_as_obj(body_fn)->kind == CVM_OBJ_CODE) {
        CvmCodeObject *co = (CvmCodeObject *)cvm_as_obj(body_fn);
        body_func = cvm_func_new(vm, co, globals, co->name);
        temp_func = true;
    } else {
        cvm_decref(vm, ns_val);
        cvm_decref(vm, cvm_from_obj(bases_tup));
        if (orig_bases_val != CVM_UNBOUND) { cvm_decref(vm, orig_bases_val); orig_bases_val = CVM_UNBOUND; } if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
        cvm_set_exception(vm, "TypeError", "class body must be a function or code object");
        return CVM_UNBOUND;
    }

    CvmValue body_res = cvm_call_func_sync_ns(vm, body_func, ns_dict, ns_val);
    if (body_res == CVM_UNBOUND && vm->exc_pending) {
        if (temp_func) cvm_decref(vm, cvm_from_obj(body_func));
        cvm_decref(vm, ns_val);
        cvm_decref(vm, cvm_from_obj(bases_tup));
        if (orig_bases_val != CVM_UNBOUND) { cvm_decref(vm, orig_bases_val); orig_bases_val = CVM_UNBOUND; } if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
        return CVM_UNBOUND;
    }
    CvmValue class_cell = CVM_UNBOUND;
    if (cvm_is_obj(body_res) && cvm_as_obj(body_res)->kind == CVM_OBJ_CELL) {
        class_cell = body_res; /* keep ref until cls_val is built */
    } else {
        cvm_decref(vm, body_res);
    }
    if (class_cell == CVM_UNBOUND && ns_dict != NULL) {
        CvmValue kcc = make_cstr(vm, "__classcell__");
        CvmValue cc_v = CVM_UNBOUND;
        if (cvm_dict_get(ns_dict, kcc, &cc_v) && cvm_is_obj(cc_v) && cvm_as_obj(cc_v)->kind == CVM_OBJ_CELL) {
            cvm_incref(cc_v);
            class_cell = cc_v;
            cvm_dict_del(vm, ns_dict, kcc);
        }
        cvm_decref(vm, kcc);
    }

    if (ns_dict != NULL) {
        CvmValue kmod = make_cstr(vm, "__module__");
        CvmValue existing = CVM_UNBOUND;
        if (!cvm_dict_get(ns_dict, kmod, &existing)) {
            CvmValue kn = make_cstr(vm, "__name__");
            CvmValue mname = CVM_UNBOUND;
            if (globals != NULL && cvm_dict_get(globals, kn, &mname)) {
                cvm_dict_set(vm, ns_dict, kmod, mname);
            } else {
                CvmValue defm = make_cstr(vm, "__main__");
                cvm_dict_set(vm, ns_dict, kmod, defm);
                cvm_decref(vm, defm);
            }
            cvm_decref(vm, kn);
        }
        cvm_decref(vm, kmod);
        CvmValue kqn = make_cstr(vm, "__qualname__");
        if (!cvm_dict_get(ns_dict, kqn, &existing)) {
            /* Default from the class-body code object's qualname
             * (e.g. "Outer.Inner", "f.<locals>.Local") when the compiler
             * did not store one in the namespace. */
            CvmValue qv = name;
            if (body_func != NULL && body_func->code != NULL &&
                body_func->code->qualname != CVM_UNBOUND &&
                body_func->code->qualname != CVM_NONE) {
                qv = body_func->code->qualname;
            }
            cvm_dict_set(vm, ns_dict, kqn, qv);
        }
        cvm_decref(vm, kqn);
        CvmValue kdoc2 = make_cstr(vm, "__doc__");
        if (!cvm_dict_get(ns_dict, kdoc2, &existing)) {
            cvm_dict_set(vm, ns_dict, kdoc2, CVM_NONE);
        }
        cvm_decref(vm, kdoc2);
    }
    if (temp_func) {
        cvm_decref(vm, cvm_from_obj(body_func));
    }

    if (orig_bases_val != CVM_UNBOUND && ns_dict != NULL) {
        CvmValue kob = make_cstr(vm, "__orig_bases__");
        cvm_dict_set(vm, ns_dict, kob, orig_bases_val);
        cvm_decref(vm, kob);
    }

    /* PEP 487: __init_subclass__ and __class_getitem__ defined in a class
     * body are implicit classmethods (matching the Go engine). */
    if (ns_dict != NULL) {
        const char *implicit_cms[] = { "__init_subclass__", "__class_getitem__" };
        for (size_t ii = 0; ii < sizeof(implicit_cms) / sizeof(implicit_cms[0]); ii++) {
            CvmValue kk = make_cstr(vm, implicit_cms[ii]);
            CvmValue fv = CVM_UNBOUND;
            if (cvm_dict_get(ns_dict, kk, &fv) && fv != CVM_UNBOUND && cvm_is_obj(fv)) {
                uint8_t fk = cvm_as_obj(fv)->kind;
                if (fk == CVM_OBJ_FUNC || fk == CVM_OBJ_BUILTIN_FN) {
                    CvmClassMethod *cm = cvm_classmethod_new(vm, fv);
                    cvm_dict_set(vm, ns_dict, kk, cvm_from_obj(cm));
                    cvm_decref(vm, cvm_from_obj(cm));
                }
            }
            cvm_decref(vm, kk);
        }
    }

    /* Build type object (or invoke custom metaclass) */
    CvmValue cls_val = CVM_UNBOUND;
    if (meta != vm->type_type) {
        CvmValue margs[3] = { name, cvm_from_obj(bases_tup), ns_val };
        cls_val = cvm_call_value(vm, cvm_from_obj(meta), margs, 3, init_sub_kw);
        if (orig_bases_val != CVM_UNBOUND && cls_val != CVM_UNBOUND &&
            cvm_is_obj(cls_val) && cvm_as_obj(cls_val)->kind == CVM_OBJ_TYPE) {
            CvmValue kob = make_cstr(vm, "__orig_bases__");
            cvm_dict_set(vm, ((CvmType *)cvm_as_obj(cls_val))->dict, kob, orig_bases_val);
            cvm_decref(vm, kob);
        }
        if (cls_val != CVM_UNBOUND && cvm_is_obj(cls_val) &&
            cvm_as_obj(cls_val)->kind == CVM_OBJ_TYPE &&
            cvm_type_has_typing_generic_base(vm, (CvmType *)cvm_as_obj(cls_val))) {
            if (!cvm_run_typing_init_subclass(vm, cls_val, init_sub_kw)) {
                cvm_decref(vm, cls_val);
                cls_val = CVM_UNBOUND;
            }
        }
        if (cls_val != CVM_UNBOUND && cvm_is_obj(cls_val) &&
            cvm_as_obj(cls_val)->kind == CVM_OBJ_TYPE) {
            cvm_apply_pep695_type_params(vm, ns_dict, ((CvmType *)cvm_as_obj(cls_val))->dict);
        }
        cvm_decref(vm, ns_val);
        cvm_decref(vm, cvm_from_obj(bases_tup));
        if (orig_bases_val != CVM_UNBOUND) { cvm_decref(vm, orig_bases_val); orig_bases_val = CVM_UNBOUND; } if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
        if (class_cell != CVM_UNBOUND) {
            if (cls_val != CVM_UNBOUND && !vm->exc_pending) {
                CvmCell *cc = (CvmCell *)cvm_as_obj(class_cell);
                if (cc->val != CVM_UNBOUND) cvm_decref(vm, cc->val);
                cvm_incref(cls_val);
                cc->val = cls_val;
            }
            cvm_decref(vm, class_cell);
        }
        return cls_val;
    }

    CvmType *cls = cvm_type_new(vm, name, bases_tup, ns_dict, meta,
                                CVM_TPFLAG_HEAPTYPE | CVM_TPFLAG_BASETYPE);
    cvm_decref(vm, ns_val);
    cvm_decref(vm, cvm_from_obj(bases_tup));
    if (cls == NULL) {
        if (class_cell != CVM_UNBOUND) cvm_decref(vm, class_cell);
        if (orig_bases_val != CVM_UNBOUND) { cvm_decref(vm, orig_bases_val); orig_bases_val = CVM_UNBOUND; } if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
        return CVM_UNBOUND;
    }
    cls_val = cvm_from_obj(cls);
    cvm_apply_pep695_type_params(vm, ns_dict, cls->dict);
    if (orig_bases_val != CVM_UNBOUND) {
        CvmValue kob = make_cstr(vm, "__orig_bases__");
        cvm_dict_set(vm, cls->dict, kob, orig_bases_val);
        cvm_decref(vm, kob);
        cvm_decref(vm, orig_bases_val);
        orig_bases_val = CVM_UNBOUND;
    }
    if (class_cell != CVM_UNBOUND) {
        CvmCell *cc = (CvmCell *)cvm_as_obj(class_cell);
        if (cc->val != CVM_UNBOUND) cvm_decref(vm, cc->val);
        cvm_incref(cls_val);
        cc->val = cls_val;
        cvm_decref(vm, class_cell);
    }

    /* Invoke __set_name__(cls, attr_name) on descriptors in cls->dict */
    uint32_t dn = cvm_dict_nentries(cls->dict);
    for (uint32_t i = 0; i < dn; i++) {
        CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
        if (cvm_dict_entry_at_idx(cls->dict, i, &k, &v)) {
            if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
                CvmValue sn = lookup_mro_cstr(vm, ((CvmInstance *)cvm_as_obj(v))->type, "__set_name__");
                if (sn != CVM_UNBOUND) {
                    CvmValue sn_args[3] = { v, cls_val, k };
                    CvmValue r = cvm_call_value(vm, sn, sn_args, 3, NULL);
                    if (r == CVM_UNBOUND && vm->exc_pending) {
                                        if (orig_bases_val != CVM_UNBOUND) { cvm_decref(vm, orig_bases_val); orig_bases_val = CVM_UNBOUND; } if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
                        cvm_decref(vm, cls_val);
                        return CVM_UNBOUND;
                    }
                    cvm_decref(vm, r);
                }
            } else if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_GO_PROXY) {
                if (!cvm_call_set_name_proxy(vm, v, cls_val, k)) {
                                if (orig_bases_val != CVM_UNBOUND) { cvm_decref(vm, orig_bases_val); orig_bases_val = CVM_UNBOUND; } if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
                    cvm_decref(vm, cls_val);
                    return CVM_UNBOUND;
                }
            }
        }
    }

    /* Invoke __init_subclass__(cls, **init_sub_kw) on first base in mro[1:] that defines it */
    if (cls->mro != NULL && cls->mro->len > 1) {
        for (uint32_t i = 1; i < cls->mro->len; i++) {
            CvmType *base = (CvmType *)cvm_as_obj(cls->mro->items[i]);
            CvmValue isub = CVM_UNBOUND;
            if (base->dict != NULL && dict_get_cstr(vm, base->dict, "__init_subclass__", &isub)) {
                CvmValue fn = isub;
                if (cvm_is_obj(fn) && cvm_as_obj(fn)->kind == CVM_OBJ_CLASSMETHOD) {
                    fn = ((CvmClassMethod *)cvm_as_obj(fn))->callable;
                }
                CvmValue is_args[1] = { cls_val };
                CvmValue r = cvm_call_value(vm, fn, is_args, 1, init_sub_kw);
                if (r == CVM_UNBOUND && vm->exc_pending) {
                                if (orig_bases_val != CVM_UNBOUND) { cvm_decref(vm, orig_bases_val); orig_bases_val = CVM_UNBOUND; } if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
                    cvm_decref(vm, cls_val);
                    return CVM_UNBOUND;
                }
                cvm_decref(vm, r);
                break;
            }
        }
    }

    /* Go-hosted typing.Generic/Protocol bases have no CVM method table, so
     * run the Python typing initializer explicitly for those subclasses. */
    if (cvm_type_has_typing_generic_base(vm, cls)) {
        if (!cvm_run_typing_init_subclass(vm, cls_val, init_sub_kw)) {
                if (orig_bases_val != CVM_UNBOUND) cvm_decref(vm, orig_bases_val);
            if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
            cvm_decref(vm, cls_val);
            return CVM_UNBOUND;
        }
    }

    if (orig_bases_val != CVM_UNBOUND) { cvm_decref(vm, orig_bases_val); orig_bases_val = CVM_UNBOUND; } if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
    return cls_val;
}

__attribute__((noinline))
static bool cvm_run_typing_init_subclass(CvmVM *vm, CvmValue cls_val, CvmDict *init_sub_kw) {
    if (vm->modules == NULL) return true;
    CvmValue kty = make_cstr(vm, "typing");
    CvmValue tymod = CVM_UNBOUND;
    if (!cvm_dict_get(vm->modules, kty, &tymod)) {
        cvm_decref(vm, kty);
        return true;
    }
    cvm_decref(vm, kty);
    if (!cvm_is_obj(tymod) || cvm_as_obj(tymod)->kind != CVM_OBJ_MODULE) return true;
    CvmValue kfn = make_cstr(vm, "_generic_init_subclass");
    CvmValue fn = CVM_UNBOUND;
    bool got = cvm_dict_get(((CvmModule *)cvm_as_obj(tymod))->dict, kfn, &fn);
    cvm_decref(vm, kfn);
    if (!got) return true;
    CvmValue r = cvm_call_value(vm, fn, &cls_val, 1, init_sub_kw);
    if (r == CVM_UNBOUND && vm->exc_pending) return false;
    cvm_decref(vm, r);
    return true;
}

/* --- Builtin functions: staticmethod, classmethod, property, super, isinstance, etc. --- */

static CvmValue builtin_staticmethod(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "staticmethod expected 1 argument");
        return CVM_UNBOUND;
    }
    return cvm_from_obj(cvm_staticmethod_new(vm, args[0]));
}

static CvmValue builtin_classmethod(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "classmethod expected 1 argument");
        return CVM_UNBOUND;
    }
    return cvm_from_obj(cvm_classmethod_new(vm, args[0]));
}

static CvmValue builtin_property(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    if (argc > 4) {
        cvm_set_exception(vm, "TypeError", "property() takes at most 4 arguments");
        return CVM_UNBOUND;
    }
    CvmValue fget = (argc >= 1) ? args[0] : CVM_NONE;
    CvmValue fset = (argc >= 2) ? args[1] : CVM_NONE;
    CvmValue fdel = (argc >= 3) ? args[2] : CVM_NONE;
    CvmValue doc  = (argc >= 4) ? args[3] : CVM_NONE;
    bool has_fget = (argc >= 1);
    bool has_fset = (argc >= 2);
    bool has_fdel = (argc >= 3);
    bool has_doc  = (argc >= 4);
    if (kwargs != NULL && kwargs->count != 0) {
        uint32_t n = cvm_dict_nentries(kwargs);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue kk = CVM_UNBOUND, vv = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kwargs, i, &kk, &vv)) continue;
            char tmp[8];
            const char *kp = NULL;
            uint32_t kl = 0;
            if (!cvm_str_view(kk, tmp, &kp, &kl)) {
                cvm_set_exception(vm, "TypeError", "property() keywords must be strings");
                return CVM_UNBOUND;
            }
            if (kl == 4 && memcmp(kp, "fget", 4) == 0) {
                if (has_fget) {
                    cvm_set_exception(vm, "TypeError", "property() got multiple values for argument 'fget'");
                    return CVM_UNBOUND;
                }
                fget = vv;
                has_fget = true;
            } else if (kl == 4 && memcmp(kp, "fset", 4) == 0) {
                if (has_fset) {
                    cvm_set_exception(vm, "TypeError", "property() got multiple values for argument 'fset'");
                    return CVM_UNBOUND;
                }
                fset = vv;
                has_fset = true;
            } else if (kl == 4 && memcmp(kp, "fdel", 4) == 0) {
                if (has_fdel) {
                    cvm_set_exception(vm, "TypeError", "property() got multiple values for argument 'fdel'");
                    return CVM_UNBOUND;
                }
                fdel = vv;
                has_fdel = true;
            } else if (kl == 3 && memcmp(kp, "doc", 3) == 0) {
                if (has_doc) {
                    cvm_set_exception(vm, "TypeError", "property() got multiple values for argument 'doc'");
                    return CVM_UNBOUND;
                }
                doc = vv;
                has_doc = true;
            } else {
                char msg[128];
                snprintf(msg, sizeof(msg), "'%.*s' is an invalid keyword argument for property()",
                         (int)(kl < 64 ? kl : 64), kp);
                cvm_set_exception(vm, "TypeError", msg);
                return CVM_UNBOUND;
            }
        }
    }
    return cvm_from_obj(cvm_property_new(vm, fget, fset, fdel, doc));
}

CVM_COLD_HELPER
static CvmValue super_proxy_obj_class(CvmVM *vm, CvmValue obj, CvmType *this_cls) {
    if (!cvm_is_obj(obj) || cvm_as_obj(obj)->kind != CVM_OBJ_GO_PROXY) {
        return CVM_UNBOUND;
    }
    CvmValue k_cls = make_cstr(vm, "__class__");
    CvmValue cls = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(obj), k_cls);
    cvm_decref(vm, k_cls);
    if (cls == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(cls) && cvm_as_obj(cls)->kind == CVM_OBJ_TYPE) {
        CvmType *ct = (CvmType *)cvm_as_obj(cls);
        if (this_cls == NULL || cvm_type_is_subclass(ct, this_cls)) {
            return cls;
        }
        cvm_decref(vm, cls);
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(cls) && cvm_as_obj(cls)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue k_mro = make_cstr(vm, "__mro__");
        CvmValue mro = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(cls), k_mro);
        cvm_decref(vm, k_mro);
        cvm_decref(vm, cls);
        if (mro == CVM_UNBOUND) {
            if (vm->exc_pending) cvm_clear_exception(vm);
            return CVM_UNBOUND;
        }
        if (cvm_is_obj(mro) && cvm_as_obj(mro)->kind == CVM_OBJ_TUPLE) {
            CvmTuple *mt = (CvmTuple *)cvm_as_obj(mro);
            for (uint32_t i = 0; i < mt->len; i++) {
                CvmValue entry = mt->items[i];
                if (cvm_is_obj(entry) && cvm_as_obj(entry)->kind == CVM_OBJ_TYPE) {
                    CvmType *et = (CvmType *)cvm_as_obj(entry);
                    if (this_cls == NULL || cvm_type_is_subclass(et, this_cls)) {
                        cvm_incref(entry);
                        cvm_decref(vm, mro);
                        return entry;
                    }
                }
            }
        }
        cvm_decref(vm, mro);
        return CVM_UNBOUND;
    }
    cvm_decref(vm, cls);
    return CVM_UNBOUND;
}

static CvmValue builtin_super(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc == 2) {
        CvmValue obj = args[1];
        bool obj_is_type = cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_TYPE;
        CvmType *obj_type = NULL;
        CvmValue owned_obj_type = CVM_UNBOUND;
        CvmType *this_cls = NULL;
        bool this_is_proxy = false;
        if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_TYPE) {
            this_cls = (CvmType *)cvm_as_obj(args[0]);
        } else if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_GO_PROXY) {
            this_is_proxy = true;
        } else {
            cvm_set_exception(vm, "TypeError", "super() argument 1 must be type");
            return CVM_UNBOUND;
        }
        if (this_is_proxy) {
            CvmType *candidate = obj_is_type ? (CvmType *)cvm_as_obj(obj)
                                             : cvm_val_type(vm, obj);
            this_cls = cvm_resolve_proxy_super_type(vm, args[0], candidate);
            if (this_cls == NULL) {
                cvm_set_exception(vm, "TypeError", "super() argument 1 must be type");
                return CVM_UNBOUND;
            }
        }
        if (obj_is_type && cvm_type_is_subclass((CvmType *)cvm_as_obj(obj), this_cls)) {
            obj_type = (CvmType *)cvm_as_obj(obj);
        } else {
            if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_GO_PROXY) {
                owned_obj_type = super_proxy_obj_class(vm, obj, this_cls);
                if (owned_obj_type != CVM_UNBOUND) {
                    obj_type = (CvmType *)cvm_as_obj(owned_obj_type);
                }
            }
            if (obj_type == NULL) {
                obj_type = cvm_val_type(vm, obj);
            }
            if (!cvm_type_is_subclass(obj_type, this_cls)) {
                if (owned_obj_type != CVM_UNBOUND) cvm_decref(vm, owned_obj_type);
                cvm_set_exception(vm, "TypeError",
                                  "super(type, obj): obj must be an instance or subtype of type");
                return CVM_UNBOUND;
            }
        }
        CvmValue res = cvm_from_obj(cvm_super_new(vm, this_cls, obj, obj_type));
        if (owned_obj_type != CVM_UNBOUND) cvm_decref(vm, owned_obj_type);
        return res;
    }
    if (argc == 0) {
        if (vm->fp == 0) {
            cvm_set_exception(vm, "RuntimeError", "super(): no current frame");
            return CVM_UNBOUND;
        }
        /* Inspect active frame: active_locals[0] is self/cls */
        CvmCallFrame *f = &vm->frames[vm->fp - 1];
        if (f->callee_num_locals == 0 || vm->active_locals == NULL) {
            cvm_set_exception(vm, "RuntimeError", "super(): no arguments");
            return CVM_UNBOUND;
        }
        CvmValue self = vm->active_locals[0];
        if (self == CVM_UNBOUND) {
            cvm_set_exception(vm, "RuntimeError", "super(): arg[0] deleted");
            return CVM_UNBOUND;
        }
        CvmType *this_cls = NULL;
        if (f->code != NULL && f->cells != NULL) {
            for (uint32_t i = 0; i < f->code->freevars_len; i++) {
                if (val_eq_cstr(f->code->freevars[i], "__class__")) {
                    uint32_t cidx = f->code->cellvars_len + i;
                    if (cidx < f->num_cells && f->cells[cidx] != CVM_UNBOUND &&
                        cvm_is_obj(f->cells[cidx]) && cvm_as_obj(f->cells[cidx])->kind == CVM_OBJ_CELL) {
                        CvmValue cv = ((CvmCell *)cvm_as_obj(f->cells[cidx]))->val;
                        if (cv != CVM_UNBOUND && cvm_is_obj(cv) && cvm_as_obj(cv)->kind == CVM_OBJ_TYPE) {
                            this_cls = (CvmType *)cvm_as_obj(cv);
                        }
                    }
                    break;
                }
            }
        }
        CvmType *obj_type = NULL;
        CvmValue owned_obj_type = CVM_UNBOUND;
        if (this_cls != NULL) {
            if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_TYPE &&
                cvm_type_is_subclass((CvmType *)cvm_as_obj(self), this_cls)) {
                obj_type = (CvmType *)cvm_as_obj(self);
            } else {
                if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_GO_PROXY) {
                    owned_obj_type = super_proxy_obj_class(vm, self, this_cls);
                    if (owned_obj_type != CVM_UNBOUND) {
                        obj_type = (CvmType *)cvm_as_obj(owned_obj_type);
                    }
                }
                if (obj_type == NULL) {
                    obj_type = cvm_val_type(vm, self);
                }
            }
        } else {
            obj_type = (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_TYPE)
                           ? (CvmType *)cvm_as_obj(self)
                           : cvm_val_type(vm, self);
            this_cls = obj_type;
        }
        CvmValue res = cvm_from_obj(cvm_super_new(vm, this_cls, self, obj_type));
        if (owned_obj_type != CVM_UNBOUND) cvm_decref(vm, owned_obj_type);
        return res;
    }
    cvm_set_exception(vm, "TypeError", "super() takes 0 or 2 arguments");
    return CVM_UNBOUND;
}

static CvmValue super_tp_call(CvmVM *vm, CvmValue callable, const CvmValue *args,
                             uint32_t argc, CvmDict *kwargs) {
    (void)callable;
    return builtin_super(vm, args, argc, kwargs);
}

__attribute__((noinline))
static bool cvm_proxy_is_os_pathlike(CvmVM *vm, CvmGoProxy *p) {
    CvmValue k = make_cstr(vm, "__module__");
    CvmValue mv = cvm_proxy_getattr(vm, p, k);
    cvm_decref(vm, k);
    if (mv == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return false;
    }
    char mtmp[8]; const char *mp = NULL; uint32_t ml = 0;
    bool mod_ok = cvm_str_view(mv, mtmp, &mp, &ml) && ml == 2 && memcmp(mp, "os", 2) == 0;
    cvm_decref(vm, mv);
    if (!mod_ok) return false;
    k = make_cstr(vm, "__name__");
    CvmValue nv = cvm_proxy_getattr(vm, p, k);
    cvm_decref(vm, k);
    if (nv == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return false;
    }
    char ntmp[8]; const char *np = NULL; uint32_t nl = 0;
    bool name_ok = cvm_str_view(nv, ntmp, &np, &nl) && nl == 8 && memcmp(np, "PathLike", 8) == 0;
    cvm_decref(vm, nv);
    return name_ok;
}

__attribute__((noinline))
static bool cvm_type_has_fspath(CvmVM *vm, CvmType *tp) {
    if (tp == NULL) return false;
    CvmValue k = make_cstr(vm, "__fspath__");
    CvmValue found = cvm_type_lookup_mro(tp, k);
    cvm_decref(vm, k);
    return found != CVM_UNBOUND;
}

static bool isinstance_check(CvmVM *vm, CvmType *obj_type, CvmValue cls_arg) {
    if (cvm_is_obj(cls_arg)) {
        CvmObjHeader *h = cvm_as_obj(cls_arg);
        if (h->kind == CVM_OBJ_TYPE) {
            CvmType *target = (CvmType *)h;
            if (cvm_type_is_subclass(obj_type, target)) return true;
            if (target->metaclass != NULL && target->metaclass != vm->type_type) {
                CvmValue sub_fn = lookup_mro_cstr(vm, target->metaclass, "__subclasscheck__");
                if (sub_fn != CVM_UNBOUND) {
                    CvmValue argv[2] = { cls_arg, cvm_from_obj(obj_type) };
                    CvmValue callable = sub_fn;
                    if (cvm_is_obj(sub_fn) && cvm_as_obj(sub_fn)->kind == CVM_OBJ_CLASSMETHOD) {
                        callable = ((CvmClassMethod *)cvm_as_obj(sub_fn))->callable;
                        argv[0] = cvm_from_obj(target->metaclass);
                    }
                    CvmValue r = cvm_call_value(vm, callable, argv, 2, NULL);
                    if (r == CVM_UNBOUND && vm->exc_pending) return false;
                    bool ok = cvm_val_truthy(r);
                    cvm_decref(vm, r);
                    return ok;
                }
            }
            return false;
        }
        if (h->kind == CVM_OBJ_GO_PROXY) {
            if (cvm_proxy_is_os_pathlike(vm, (CvmGoProxy *)h)) {
                return cvm_type_has_fspath(vm, obj_type);
            }
            CvmGoProxy *gp = (CvmGoProxy *)h;
            if (gp->cached_shadow != CVM_UNBOUND && cvm_is_obj(gp->cached_shadow) &&
                cvm_as_obj(gp->cached_shadow)->kind == CVM_OBJ_TYPE) {
                if (cvm_type_is_subclass(obj_type, (const CvmType *)cvm_as_obj(gp->cached_shadow))) {
                    return true;
                }
            }
            if (obj_type->mro != NULL) {
                for (uint32_t i = 0; i < obj_type->mro->len; i++) {
                    CvmType *c = (CvmType *)cvm_as_obj(obj_type->mro->items[i]);
                    if (c->bases != NULL) {
                        for (uint32_t j = 0; j < c->bases->len; j++) {
                            if (cvm_val_equal(c->bases->items[j], cls_arg)) return true;
                        }
                    }
                }
            }
            return false;
        }
        if (h->kind == CVM_OBJ_INSTANCE && ((CvmInstance *)h)->type == vm->type_union) {
            CvmValue ka = make_cstr(vm, "__args__");
            CvmValue args_v = cvm_getattr(vm, cls_arg, ka);
            cvm_decref(vm, ka);
            if (args_v == CVM_UNBOUND) return false;
            bool ok = isinstance_check(vm, obj_type, args_v);
            cvm_decref(vm, args_v);
            return ok;
        }
        if (h->kind == CVM_OBJ_TUPLE) {
            const CvmTuple *t = (const CvmTuple *)h;
            for (uint32_t i = 0; i < t->len; i++) {
                if (isinstance_check(vm, obj_type, t->items[i])) return true;
                if (vm->exc_pending) return false;
            }
            return false;
        }
    }
    cvm_set_exception(vm, "TypeError", "issubclass() arg 2 must be a class or tuple of classes");
    return false;
}

static bool cvm_isinstance_has_spoofable_class(CvmValue obj) {
    if (!cvm_is_obj(obj)) return false;
    switch ((CvmObjKind)cvm_as_obj(obj)->kind) {
    case CVM_OBJ_STRING:
    case CVM_OBJ_INT64:
    case CVM_OBJ_FLOAT:
    case CVM_OBJ_BIGINT:
    case CVM_OBJ_BYTES:
    case CVM_OBJ_BYTEARRAY:
    case CVM_OBJ_TUPLE:
    case CVM_OBJ_LIST:
    case CVM_OBJ_DICT:
    case CVM_OBJ_SET:
    case CVM_OBJ_FROZENSET:
    case CVM_OBJ_RANGE:
    case CVM_OBJ_SLICE:
    case CVM_OBJ_MEMORYVIEW:
        return false;
    default:
        return true;
    }
}

static bool isinstance_check_val(CvmVM *vm, CvmValue obj, CvmType *obj_type, CvmValue cls_arg) {
    if (cvm_is_obj(cls_arg)) {
        CvmObjHeader *h = cvm_as_obj(cls_arg);
        if (h->kind == CVM_OBJ_TUPLE) {
            const CvmTuple *t = (const CvmTuple *)h;
            for (uint32_t i = 0; i < t->len; i++) {
                if (isinstance_check_val(vm, obj, obj_type, t->items[i])) return true;
                if (vm->exc_pending) return false;
            }
            return false;
        }
        if (h->kind == CVM_OBJ_INSTANCE && ((CvmInstance *)h)->type == vm->type_union) {
            CvmValue ka = make_cstr(vm, "__args__");
            CvmValue args_v = cvm_getattr(vm, cls_arg, ka);
            cvm_decref(vm, ka);
            if (args_v == CVM_UNBOUND) return false;
            bool ok = isinstance_check_val(vm, obj, obj_type, args_v);
            cvm_decref(vm, args_v);
            return ok;
        }
        if (h->kind == CVM_OBJ_GO_PROXY) {
            if (cvm_proxy_is_os_pathlike(vm, (CvmGoProxy *)h)) {
                return cvm_type_has_fspath(vm, obj_type);
            }
        }
        if (h->kind == CVM_OBJ_GO_PROXY) {
            int r = cvm_proxy_isinstance(vm, obj, cls_arg);
            if (r < 0) return false;
            return r != 0;
        }
        if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_GO_PROXY) {
            int r = cvm_proxy_isinstance(vm, obj, cls_arg);
            if (r < 0) return false;
            if (r != 0) return true;
        }
        if (h->kind == CVM_OBJ_TYPE) {
            CvmType *target = (CvmType *)h;
            if (cvm_type_is_subclass(obj_type, target)) return true;
            if (target->metaclass != NULL && target->metaclass != vm->type_type) {
                CvmValue inst_fn = lookup_mro_cstr(vm, target->metaclass, "__instancecheck__");
                if (inst_fn != CVM_UNBOUND) {
                    CvmValue argv[2] = { cls_arg, obj };
                    CvmValue callable = inst_fn;
                    if (cvm_is_obj(inst_fn) && cvm_as_obj(inst_fn)->kind == CVM_OBJ_CLASSMETHOD) {
                        callable = ((CvmClassMethod *)cvm_as_obj(inst_fn))->callable;
                        argv[0] = cvm_from_obj(target->metaclass);
                    }
                    CvmValue r = cvm_call_value(vm, callable, argv, 2, NULL);
                    if (r == CVM_UNBOUND && vm->exc_pending) return false;
                    bool ok = cvm_val_truthy(r);
                    cvm_decref(vm, r);
                    return ok;
                }
            }
            /* Slow path only (fast type/MRO check missed): honor a spoofed
             * __class__ attribute (proxy/mock objects), per CPython. */
            if (!vm->exc_pending && cvm_isinstance_has_spoofable_class(obj)) {
                CvmValue kc = make_cstr(vm, "__class__");
                CvmValue cv = cvm_getattr(vm, obj, kc);
                cvm_decref(vm, kc);
                if (cv == CVM_UNBOUND) {
                    if (vm->exc_pending) cvm_clear_exception(vm);
                } else {
                    bool ok = false;
                    if (cvm_is_obj(cv) && cvm_as_obj(cv)->kind == CVM_OBJ_TYPE &&
                        (CvmType *)cvm_as_obj(cv) != obj_type) {
                        ok = cvm_type_is_subclass((const CvmType *)cvm_as_obj(cv), target);
                    }
                    cvm_decref(vm, cv);
                    if (ok) return true;
                }
            }
            return false;
        }
        if (h->kind == CVM_OBJ_INSTANCE) {
            CvmType *ct = ((CvmInstance *)h)->type;
            CvmValue inst_fn = lookup_mro_cstr(vm, ct, "__instancecheck__");
            if (inst_fn != CVM_UNBOUND) {
                CvmValue argv[2] = { cls_arg, obj };
                CvmValue r = cvm_call_value(vm, inst_fn, argv, 2, NULL);
                if (r == CVM_UNBOUND && vm->exc_pending) return false;
                bool ok = cvm_val_truthy(r);
                cvm_decref(vm, r);
                return ok;
            }
        }
    }
    cvm_set_exception(vm, "TypeError", "isinstance() arg 2 must be a type or tuple of types");
    return false;
}

static CvmValue builtin_isinstance(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "isinstance() expects 2 arguments");
        return CVM_UNBOUND;
    }
    CvmType *tp = cvm_val_type(vm, args[0]);
    bool ok = isinstance_check_val(vm, args[0], tp, args[1]);
    if (vm->exc_pending) return CVM_UNBOUND;
    return cvm_from_bool(ok);
}

static CvmValue builtin_issubclass(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2 || !cvm_is_obj(args[0])) {
        cvm_set_exception(vm, "TypeError", "issubclass() arg 1 must be a class");
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(args[1])) {
        uint8_t c1k = cvm_as_obj(args[1])->kind;
        bool cls_like = c1k == CVM_OBJ_TYPE || c1k == CVM_OBJ_TUPLE || c1k == CVM_OBJ_GO_PROXY;
        if (c1k == CVM_OBJ_INSTANCE &&
            ((CvmInstance *)cvm_as_obj(args[1]))->type == vm->type_union) {
            cls_like = true;
        }
        if (!cls_like) {
            CvmValue k = cvm_string_new_ascii(vm, "__subclasscheck__", 17);
            CvmValue fn = cvm_getattr(vm, args[1], k);
            cvm_decref(vm, k);
            if (fn == CVM_UNBOUND) {
                if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") == 0) {
                    cvm_clear_exception(vm);
                    cvm_set_exception(vm, "TypeError", "issubclass() arg 2 must be a class or tuple of classes");
                }
                return CVM_UNBOUND;
            }
            CvmValue r = cvm_call_value(vm, fn, &args[0], 1, NULL);
            cvm_decref(vm, fn);
            if (r == CVM_UNBOUND && vm->exc_pending) return CVM_UNBOUND;
            bool truth = cvm_val_truthy(r);
            cvm_decref(vm, r);
            return cvm_from_bool(truth);
        }
    }
    if (cvm_as_obj(args[0])->kind == CVM_OBJ_GO_PROXY) {
        if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_TYPE) {
            CvmType *t2 = (CvmType *)cvm_as_obj(args[1]);
            if (t2 == vm->type_object) return CVM_TRUE;
            CvmValue sub_fn = lookup_mro_cstr(vm, t2->metaclass ? t2->metaclass : vm->type_type, "__subclasscheck__");
            if (sub_fn != CVM_UNBOUND && t2->metaclass != NULL && t2->metaclass != vm->type_type) {
                CvmValue argv[2] = { args[1], args[0] };
                CvmValue r = cvm_call_value(vm, sub_fn, argv, 2, NULL);
                if (r == CVM_UNBOUND && vm->exc_pending) return CVM_UNBOUND;
                bool truth = cvm_val_truthy(r);
                cvm_decref(vm, r);
                return cvm_from_bool(truth);
            }
            {
                int pr = cvm_proxy_issubclass(vm, args[0], args[1]);
                if (pr < 0) return CVM_UNBOUND;
                return cvm_from_bool(pr != 0);
            }
        }
        if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_GO_PROXY) {
            int pr = cvm_proxy_issubclass(vm, args[0], args[1]);
            if (pr < 0) return CVM_UNBOUND;
            return cvm_from_bool(pr != 0);
        }
        if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_TUPLE) {
            CvmTuple *tup = (CvmTuple *)cvm_as_obj(args[1]);
            for (uint32_t i = 0; i < tup->len; i++) {
                CvmValue sub_args[2] = { args[0], tup->items[i] };
                CvmValue r = builtin_issubclass(vm, sub_args, 2, NULL);
                if (r == CVM_UNBOUND) return CVM_UNBOUND;
                if (r == CVM_TRUE) return CVM_TRUE;
            }
            return CVM_FALSE;
        }
        return CVM_FALSE;
    }
    if (cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "issubclass() arg 1 must be a class");
        return CVM_UNBOUND;
    }
    bool ok = isinstance_check(vm, (CvmType *)cvm_as_obj(args[0]), args[1]);
    if (vm->exc_pending) return CVM_UNBOUND;
    return cvm_from_bool(ok);
}

static CvmValue builtin_getattr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc == 2) {
        return cvm_getattr(vm, args[0], args[1]);
    }
    if (argc == 3) {
        return cvm_getattr_default(vm, args[0], args[1], args[2]);
    }
    cvm_set_exception(vm, "TypeError", "getattr expected 2 or 3 arguments");
    return CVM_UNBOUND;
}

static CvmValue builtin_setattr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 3) {
        cvm_set_exception(vm, "TypeError", "setattr expected 3 arguments");
        return CVM_UNBOUND;
    }
    if (!cvm_setattr(vm, args[0], args[1], args[2])) {
        return CVM_UNBOUND;
    }
    return CVM_NONE;
}

static CvmValue builtin_delattr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "delattr expected 2 arguments");
        return CVM_UNBOUND;
    }
    if (!cvm_delattr(vm, args[0], args[1])) {
        return CVM_UNBOUND;
    }
    return CVM_NONE;
}

static CvmValue builtin_hasattr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "hasattr expected 2 arguments");
        return CVM_UNBOUND;
    }
    bool has = cvm_hasattr(vm, args[0], args[1]);
    if (vm->exc_pending) return CVM_UNBOUND;
    return cvm_from_bool(has);
}

/* --- Builtin Type Bootstrap & Teardown --- */

static CvmType *make_builtin_type(CvmVM *vm, const char *name, CvmType *base, uint32_t flags) {
    CvmValue nv = make_cstr(vm, name);
    CvmTuple *bases = NULL;
    if (base != NULL) {
        bases = cvm_tuple_new(vm, 1);
        cvm_incref(cvm_from_obj(base));
        bases->items[0] = cvm_from_obj(base);
    } else {
        bases = cvm_tuple_new(vm, 0);
    }
    CvmType *t = cvm_type_new(vm, nv, bases, NULL, vm->type_type, flags);
    cvm_decref(vm, nv);
    cvm_decref(vm, cvm_from_obj(bases));
    return t;
}

static CvmValue descr_m_get(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc < 2 || argc > 3) {
        cvm_set_exception(vm, "TypeError", "__get__() expects 1 or 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue self = args[0];
    CvmValue inst = args[1];
    CvmType *owner = NULL;
    if (argc == 3 && cvm_is_obj(args[2]) && cvm_as_obj(args[2])->kind == CVM_OBJ_TYPE) {
        owner = (CvmType *)cvm_as_obj(args[2]);
    } else if (inst != CVM_NONE) {
        owner = cvm_val_type(vm, inst);
    }
    CvmValue out = CVM_UNBOUND;
    if (inst == CVM_NONE && owner != NULL && cvm_is_obj(self)) {
        uint8_t sk = cvm_as_obj(self)->kind;
        if (sk == CVM_OBJ_FUNC || sk == CVM_OBJ_PARTIAL ||
            sk == CVM_OBJ_LRU_CACHE || sk == CVM_OBJ_METHOD_DESCR) {
            inst = CVM_UNBOUND;
        }
    }
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_MEMBER_DESCR &&
        val_eq_cstr(((const CvmMemberDescr *)cvm_as_obj(self))->name, "__dict__") &&
        cvm_is_obj(inst) && cvm_as_obj(inst)->kind == CVM_OBJ_INSTANCE) {
        if (member_descr_get_dict(vm, inst, &out)) return out;
    }
    if (descr_get(vm, self, inst, owner, &out)) return out;
    cvm_incref(self);
    return self;
}

static CvmValue prop_m_set(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 3) {
        cvm_set_exception(vm, "TypeError", "__set__() expects 2 arguments");
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_MEMBER_DESCR &&
        val_eq_cstr(((const CvmMemberDescr *)cvm_as_obj(args[0]))->name, "__dict__") &&
        cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_INSTANCE) {
        if (!member_descr_set_dict(vm, (CvmInstance *)cvm_as_obj(args[1]), args[2])) return CVM_UNBOUND;
        return CVM_NONE;
    }
    bool handled = false;
    if (!descr_set(vm, args[0], args[1], args[2], &handled)) return CVM_UNBOUND;
    return CVM_NONE;
}

static CvmValue prop_m_delete(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__delete__() expects 1 argument");
        return CVM_UNBOUND;
    }
    bool handled = false;
    if (!descr_delete(vm, args[0], args[1], &handled)) return CVM_UNBOUND;
    return CVM_NONE;
}

static CvmValue type_m_subclasses(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "__subclasses__() requires a type object");
        return CVM_UNBOUND;
    }
    CvmType *tp = (CvmType *)cvm_as_obj(args[0]);
    CvmList *res = cvm_list_new(vm, tp->subclasses_len);
    for (uint32_t i = 0; i < tp->subclasses_len; i++) {
        if (tp->subclasses[i] != NULL) {
            cvm_list_append(vm, res, cvm_from_obj(tp->subclasses[i]));
        }
    }
    return cvm_from_obj(res);
}

static CvmValue type_m_instancecheck(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "descriptor '__instancecheck__' of 'type' object needs a 'type' and an instance");
        return CVM_UNBOUND;
    }
    CvmType *target = (CvmType *)cvm_as_obj(args[0]);
    CvmType *obj_type = cvm_val_type(vm, args[1]);
    return cvm_from_bool(cvm_type_is_subclass(obj_type, target));
}

static CvmValue type_m_subclasscheck(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "descriptor '__subclasscheck__' of 'type' object needs a 'type' and a class");
        return CVM_UNBOUND;
    }
    if (!cvm_is_obj(args[1]) || cvm_as_obj(args[1])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "issubclass() arg 1 must be a class");
        return CVM_UNBOUND;
    }
    return cvm_from_bool(cvm_type_is_subclass((const CvmType *)cvm_as_obj(args[1]), (const CvmType *)cvm_as_obj(args[0])));
}

static CvmValue type_m_mro_get(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "descriptor '__mro__' requires a 'type' object");
        return CVM_UNBOUND;
    }
    CvmType *tp = (CvmType *)cvm_as_obj(args[0]);
    if (tp->mro != NULL) {
        cvm_incref(cvm_from_obj(tp->mro));
        return cvm_from_obj(tp->mro);
    }
    return cvm_from_obj(cvm_tuple_new(vm, 0));
}

static CvmValue type_m_mro(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "descriptor 'mro' requires a 'type' object");
        return CVM_UNBOUND;
    }
    CvmType *tp = (CvmType *)cvm_as_obj(args[0]);
    CvmList *res = cvm_list_new(vm, 8);
    if (tp->mro != NULL) {
        uint32_t n = tp->mro->len;
        for (uint32_t i = 0; i < n; i++) {
            cvm_list_append(vm, res, tp->mro->items[i]);
        }
    }
    return cvm_from_obj(res);
}

static CvmValue type_m_dict_get(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "descriptor '__dict__' requires a 'type' object");
        return CVM_UNBOUND;
    }
    CvmType *tp = (CvmType *)cvm_as_obj(args[0]);
    if (tp->dict != NULL) {
        cvm_incref(cvm_from_obj(tp->dict));
        return cvm_from_obj(tp->dict);
    }
    return cvm_from_obj(cvm_dict_new(vm, 4));
}

static CvmValue type_m_annotations_get(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "AttributeError", "__annotations__");
        return CVM_UNBOUND;
    }
    CvmType *tp = (CvmType *)cvm_as_obj(args[0]);
    if ((tp->tp_flags & CVM_TPFLAG_HEAPTYPE) == 0) {
        cvm_set_exception(vm, "AttributeError", "type object has no attribute '__annotations__'");
        return CVM_UNBOUND;
    }
    CvmValue v = CVM_UNBOUND;
    if (tp->dict != NULL && dict_get_cstr(vm, tp->dict, "__annotations__", &v)) {
        cvm_incref(v);
        return v;
    }
    if (tp->dict != NULL) {
        CvmValue af = CVM_UNBOUND;
        if ((dict_get_cstr(vm, tp->dict, "__annotate__", &af) ||
             dict_get_cstr(vm, tp->dict, "__annotate_func__", &af)) &&
            af != CVM_UNBOUND && af != CVM_NONE) {
            cvm_incref(af);
            CvmValue fmt_arg[1] = { cvm_from_smi(1) };
            CvmValue res = cvm_call_value(vm, af, fmt_arg, 1, NULL);
            cvm_decref(vm, af);
            if (res != CVM_UNBOUND) {
                dict_set_cstr(vm, tp->dict, "__annotations__", res);
            }
            return res;
        }
    }
    CvmDict *empty = cvm_dict_new(vm, 4);
    if (tp->dict != NULL) {
        dict_set_cstr(vm, tp->dict, "__annotations__", cvm_from_obj(empty));
    }
    return cvm_from_obj(empty);
}

static CvmValue type_m_call(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "descriptor '__call__' requires a 'type' object");
        return CVM_UNBOUND;
    }
    return cvm_type_call_direct(vm, (CvmType *)cvm_as_obj(args[0]), args + 1, argc - 1, kwargs);
}

static CvmValue type_m_init(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)vm; (void)args; (void)argc; (void)kwargs;
    return CVM_NONE;
}

static CvmValue type_m_prepare(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)args; (void)argc; (void)kwargs;
    return cvm_from_obj(cvm_dict_new(vm, 8));
}

static CvmValue builtin_type_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc == 2) {
        CvmType *res = cvm_val_type(vm, args[1]);
        cvm_incref(cvm_from_obj(res));
        return cvm_from_obj(res);
    }
    if (argc != 4) {
        cvm_set_exception(vm, "TypeError", "type.__new__() takes 1 or 3 arguments");
        return CVM_UNBOUND;
    }
    if (!cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "type.__new__(X): X is not a type object");
        return CVM_UNBOUND;
    }
    CvmType *mcls = (CvmType *)cvm_as_obj(args[0]);
    if (!cvm_is_obj(args[2]) || cvm_as_obj(args[2])->kind != CVM_OBJ_TUPLE) {
        cvm_set_exception(vm, "TypeError", "type() argument 2 must be tuple");
        return CVM_UNBOUND;
    }
    CvmDict *ns = NULL;
    if (cvm_is_obj(args[3]) && cvm_as_obj(args[3])->kind == CVM_OBJ_DICT) {
        ns = (CvmDict *)cvm_as_obj(args[3]);
    } else if (cvm_is_obj(args[3]) && cvm_as_obj(args[3])->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(args[3]))->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_DICT) {
            ns = (CvmDict *)cvm_as_obj(bv);
        }
    }
    if (ns == NULL) {
        cvm_set_exception(vm, "TypeError", "type() argument 3 must be dict");
        return CVM_UNBOUND;
    }
    CvmTuple *bases_arg = (CvmTuple *)cvm_as_obj(args[2]);
    CvmTuple *eff_bases = bases_arg;
    bool owned_bases = false;
    if (bases_arg->len == 0) {
        eff_bases = cvm_tuple_new(vm, 1);
        cvm_incref(cvm_from_obj(vm->type_object));
        eff_bases->items[0] = cvm_from_obj(vm->type_object);
        owned_bases = true;
    }
    CvmType *nt = cvm_type_new(vm, args[1], eff_bases, ns, mcls,
                               CVM_TPFLAG_HEAPTYPE | CVM_TPFLAG_BASETYPE);
    if (owned_bases) cvm_decref(vm, cvm_from_obj(eff_bases));
    if (nt == NULL) return CVM_UNBOUND;
    CvmValue nt_val = cvm_from_obj(nt);

    /* Snapshot entries before __set_name__ since __set_name__ may mutate nt->dict (e.g. enum._proto_member) */
    uint32_t dn = cvm_dict_nentries(nt->dict);
    if (dn > 0) {
        CvmList *snap_k = cvm_list_new(vm, dn);
        CvmList *snap_v = cvm_list_new(vm, dn);
        for (uint32_t i = 0; i < dn; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (cvm_dict_entry_at_idx(nt->dict, i, &k, &v) &&
                cvm_is_obj(v) &&
                (cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE || cvm_as_obj(v)->kind == CVM_OBJ_GO_PROXY)) {
                cvm_list_append(vm, snap_k, k);
                cvm_list_append(vm, snap_v, v);
            }
        }
        for (uint32_t i = 0; i < snap_k->len; i++) {
            CvmValue k = snap_k->items[i];
            CvmValue v = snap_v->items[i];
            if (cvm_as_obj(v)->kind == CVM_OBJ_GO_PROXY) {
                if (!cvm_call_set_name_proxy(vm, v, nt_val, k)) {
                    cvm_decref(vm, cvm_from_obj(snap_k));
                    cvm_decref(vm, cvm_from_obj(snap_v));
                    cvm_decref(vm, nt_val);
                    return CVM_UNBOUND;
                }
                continue;
            }
            CvmValue sn = lookup_mro_cstr(vm, ((CvmInstance *)cvm_as_obj(v))->type, "__set_name__");
            if (sn != CVM_UNBOUND) {
                CvmValue sn_args[3] = { v, nt_val, k };
                CvmValue r = cvm_call_value(vm, sn, sn_args, 3, NULL);
                if (r == CVM_UNBOUND && vm->exc_pending) {
                    cvm_decref(vm, cvm_from_obj(snap_k));
                    cvm_decref(vm, cvm_from_obj(snap_v));
                    cvm_decref(vm, nt_val);
                    return CVM_UNBOUND;
                }
                cvm_decref(vm, r);
            }
        }
        cvm_decref(vm, cvm_from_obj(snap_k));
        cvm_decref(vm, cvm_from_obj(snap_v));
    }

    /* Invoke __init_subclass__(nt, **kwargs) on first base in mro[1:] that defines it */
    if (nt->mro != NULL && nt->mro->len > 1) {
        for (uint32_t i = 1; i < nt->mro->len; i++) {
            CvmType *base = (CvmType *)cvm_as_obj(nt->mro->items[i]);
            CvmValue isub = CVM_UNBOUND;
            if (base->dict != NULL && dict_get_cstr(vm, base->dict, "__init_subclass__", &isub)) {
                CvmValue fn = isub;
                if (cvm_is_obj(fn) && cvm_as_obj(fn)->kind == CVM_OBJ_CLASSMETHOD) {
                    fn = ((CvmClassMethod *)cvm_as_obj(fn))->callable;
                }
                CvmValue is_args[1] = { nt_val };
                CvmValue r = cvm_call_value(vm, fn, is_args, 1, kwargs);
                if (r == CVM_UNBOUND && vm->exc_pending) {
                    cvm_decref(vm, nt_val);
                    return CVM_UNBOUND;
                }
                cvm_decref(vm, r);
                break;
            }
        }
    }
    return nt_val;
}

static int abstract_method_name_cmp(const void *a, const void *b) {
    return cvm_str_cmp(*(const CvmValue *)a, *(const CvmValue *)b);
}

static bool cvm_check_abstract_inst(CvmVM *vm, CvmType *cls) {
    if (cls == NULL || (cls->tp_flags & CVM_TPFLAG_ABSTRACT) == 0) return true;
    if (cls->dict == NULL) return true;
    CvmValue abs_methods = CVM_UNBOUND;
    CvmValue kab = make_cstr(vm, "__abstractmethods__");
    bool has_abs = cvm_dict_get(cls->dict, kab, &abs_methods);
    cvm_decref(vm, kab);
    if (!has_abs || abs_methods == CVM_UNBOUND) return true;
    int64_t n = cvm_val_len(vm, abs_methods);
    if (n <= 0) {
        if (n < 0 && vm->exc_pending) cvm_clear_exception(vm);
        return true;
    }
    CvmValue *names = NULL;
    int64_t name_count = 0;
    CvmValue single_name = CVM_UNBOUND;
    if (cvm_is_obj(abs_methods)) {
        uint8_t k = cvm_as_obj(abs_methods)->kind;
        if (k == CVM_OBJ_SET || k == CVM_OBJ_FROZENSET) {
            CvmSet *set = (CvmSet *)cvm_as_obj(abs_methods);
            if (n == 1) {
                for (uint32_t i = 0; i < set->cap; i++) {
                    if (set->entries[i].state == 1) {
                        single_name = set->entries[i].key;
                        name_count = 1;
                        break;
                    }
                }
            } else {
                names = (CvmValue *)malloc((size_t)n * sizeof(CvmValue));
                if (!names) abort();
                for (uint32_t i = 0; i < set->cap; i++) {
                    if (set->entries[i].state == 1) {
                        names[name_count++] = set->entries[i].key;
                    }
                }
                if (name_count > 1) {
                    qsort(names, (size_t)name_count, sizeof(CvmValue), abstract_method_name_cmp);
                }
            }
        }
    }
    char nt[8]; const char *np = "?"; uint32_t nl = 1;
    cvm_str_view(cls->name, nt, &np, &nl);
    char msg[512];
    int off = snprintf(msg, sizeof(msg),
                       "Can't instantiate abstract class %.*s without an implementation for abstract method%s",
                       (int)nl, np, (name_count == 1 || n == 1) ? "" : "s");
    if (off < 0) off = 0;
    if ((size_t)off >= sizeof(msg)) off = (int)sizeof(msg) - 1;
    if (name_count > 0) {
        for (int64_t i = 0; i < name_count; i++) {
            CvmValue nm = (names != NULL) ? names[i] : single_name;
            char ntmp[8]; const char *mp = NULL; uint32_t ml = 0;
            if (!cvm_str_view(nm, ntmp, &mp, &ml)) continue;
            int wrote = snprintf(msg + off, sizeof(msg) - (size_t)off, "%s'%.*s'",
                                 i == 0 ? " " : ", ", (int)(ml < 80U ? ml : 80U), mp);
            if (wrote < 0) break;
            off += wrote;
            if ((size_t)off >= sizeof(msg)) {
                off = (int)sizeof(msg) - 1;
                break;
            }
        }
    }
    free(names);
    cvm_set_exception(vm, "TypeError", msg);
    return false;
}

static CvmValue builtin_object_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "object.__new__(X): X is not a type object");
        return CVM_UNBOUND;
    }
    CvmType *cls = (CvmType *)cvm_as_obj(args[0]);
    if (!cvm_check_abstract_inst(vm, cls)) return CVM_UNBOUND;
    return cvm_from_obj(cvm_instance_new(vm, cls));
}

CvmValue cvm_instance_new_from_type(CvmVM *vm, CvmValue cls_val) {
    if (!cvm_is_obj(cls_val) || cvm_as_obj(cls_val)->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "object.__new__(X): X is not a type object");
        return CVM_UNBOUND;
    }
    CvmType *cls = (CvmType *)cvm_as_obj(cls_val);
    if (!cvm_check_abstract_inst(vm, cls)) return CVM_UNBOUND;
    return cvm_from_obj(cvm_instance_new(vm, cls));
}

static CvmValue builtin_subclass_new(CvmVM *vm, CvmType *base_type,
                                     const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "__new__(X): X is not a type object");
        return CVM_UNBOUND;
    }
    CvmType *cls = (CvmType *)cvm_as_obj(args[0]);
    CvmValue bv = base_type->tp_call(vm, cvm_from_obj(base_type), args + 1, argc - 1, kwargs);
    if (bv == CVM_UNBOUND && vm->exc_pending) return CVM_UNBOUND;
    if (cls == base_type) {
        return bv;
    }
    CvmInstance *inst = cvm_instance_new(vm, cls);
    inst->base_val = bv;
    return cvm_from_obj(inst);
}

static CvmValue builtin_str_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return builtin_subclass_new(vm, vm->type_str, args, argc, kw);
}
static CvmValue builtin_int_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return builtin_subclass_new(vm, vm->type_int, args, argc, kw);
}
static CvmValue builtin_float_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return builtin_subclass_new(vm, vm->type_float, args, argc, kw);
}
static CvmValue builtin_property_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return builtin_subclass_new(vm, vm->type_property, args, argc, kw);
}
static CvmValue builtin_tuple_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return builtin_subclass_new(vm, vm->type_tuple, args, argc, kw);
}
static CvmValue builtin_bytes_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return builtin_subclass_new(vm, vm->type_bytes, args, argc, kw);
}
static CvmValue builtin_complex_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return builtin_subclass_new(vm, vm->type_complex, args, argc, kw);
}

static CvmValue builtin_list_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "list.__new__(X): X is not a type object");
        return CVM_UNBOUND;
    }
    CvmType *cls = (CvmType *)cvm_as_obj(args[0]);
    CvmValue bv = cvm_from_obj(cvm_list_new(vm, 4));
    if (cls == vm->type_list) return bv;
    CvmInstance *inst = cvm_instance_new(vm, cls);
    inst->base_val = bv;
    return cvm_from_obj(inst);
}
static CvmValue builtin_dict_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "dict.__new__(X): X is not a type object");
        return CVM_UNBOUND;
    }
    CvmType *cls = (CvmType *)cvm_as_obj(args[0]);
    CvmValue bv = cvm_from_obj(cvm_dict_new(vm, 8));
    if (cls == vm->type_dict) return bv;
    CvmInstance *inst = cvm_instance_new(vm, cls);
    inst->base_val = bv;
    return cvm_from_obj(inst);
}
static CvmValue builtin_set_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    /* set/frozenset expose no __new__ of their own, so a set subclass would
     * otherwise resolve __new__ to object.__new__ and never materialize its
     * underlying CvmSet (base_val stays CVM_UNBOUND), which makes every
     * inherited set operation recurse. Mirror list/dict: build the base
     * container through its constructor and wrap it for subclasses. */
    return builtin_subclass_new(vm, vm->type_set, args, argc, kw);
}
static CvmValue builtin_frozenset_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return builtin_subclass_new(vm, vm->type_frozenset, args, argc, kw);
}
static CvmValue builtin_list_init(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    CvmList *lst = NULL;
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_LIST) {
        lst = (CvmList *)cvm_as_obj(args[0]);
    } else if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(args[0]))->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_LIST) lst = (CvmList *)cvm_as_obj(bv);
    }
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "list expected at most 1 argument");
        return CVM_UNBOUND;
    }
    if (lst == NULL) return CVM_NONE;
    /* CPython list.__init__ replaces existing contents. */
    for (uint32_t i = 0; i < lst->len; i++) cvm_decref(vm, lst->items[i]);
    lst->len = 0;
    if (argc >= 2 && !cvm_list_extend_iter(vm, lst, args[1])) return CVM_UNBOUND;
    return CVM_NONE;
}

static CvmValue builtin_dict_init(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) return CVM_NONE;
    CvmDict *d = NULL;
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_DICT) {
        d = (CvmDict *)cvm_as_obj(args[0]);
    } else if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(args[0]))->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_DICT) d = (CvmDict *)cvm_as_obj(bv);
    }
    if (d == NULL) return CVM_NONE;
    if (argc >= 2 && !cvm_dict_update_val(vm, d, args[1])) return CVM_UNBOUND;
    if (kw != NULL) {
        uint32_t n = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (cvm_dict_entry_at_idx(kw, i, &k, &v)) cvm_dict_set(vm, d, k, v);
        }
    }
    return CVM_NONE;
}
static CvmValue ctor_defaultdict(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    CvmValue factory = CVM_NONE;
    const CvmValue *dargs = args;
    uint32_t dargc = argc;
    if (argc >= 1) {
        factory = args[0];
        dargs = args + 1;
        dargc = argc - 1;
    }
    CvmType *t = vm->type_defaultdict;
    if (cvm_is_obj(cls) && cvm_as_obj(cls)->kind == CVM_OBJ_TYPE) t = (CvmType *)cvm_as_obj(cls);
    CvmValue bv = cvm_from_obj(cvm_dict_new(vm, 8));
    CvmValue obj;
    if (t == vm->type_defaultdict) {
        CvmInstance *inst = cvm_instance_new(vm, t);
        inst->base_val = bv;
        obj = cvm_from_obj(inst);
        CvmValue kdf = make_cstr(vm, "default_factory");
        cvm_setattr(vm, obj, kdf, factory);
        cvm_decref(vm, kdf);
    } else {
        CvmInstance *inst = cvm_instance_new(vm, t);
        inst->base_val = bv;
        obj = cvm_from_obj(inst);
        CvmValue kdf = make_cstr(vm, "default_factory");
        cvm_setattr(vm, obj, kdf, factory);
        cvm_decref(vm, kdf);
    }
    if (dargc >= 1 || (kw != NULL && kw->count > 0)) {
        CvmDict *d = (CvmDict *)cvm_as_obj(bv);
        if (dargc >= 1 && !cvm_dict_update_val(vm, d, dargs[0])) {
            cvm_decref(vm, obj);
            return CVM_UNBOUND;
        }
        if (kw != NULL) {
            uint32_t n = cvm_dict_nentries(kw);
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                if (cvm_dict_entry_at_idx(kw, i, &k, &v)) cvm_dict_set(vm, d, k, v);
            }
        }
        if (vm->exc_pending) {
            cvm_decref(vm, obj);
            return CVM_UNBOUND;
        }
    }
    return obj;
}

static CvmValue ddict_factory_of(CvmVM *vm, CvmValue self) {
    if (!cvm_is_obj(self)) return CVM_NONE;
    /* Instance attribute (set by ctor/init for native instances) wins. */
    {
        CvmValue kdf2 = make_cstr(vm, "default_factory");
        CvmValue av = cvm_getattr(vm, self, kdf2);
        cvm_decref(vm, kdf2);
        if (av != CVM_UNBOUND) return av;
        cvm_clear_exception(vm);
    }
    uint8_t k = cvm_as_obj(self)->kind;
    CvmDict *d = NULL;
    if (k == CVM_OBJ_DICT) {
        d = (CvmDict *)cvm_as_obj(self);
    } else if (k == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(self))->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_DICT) d = (CvmDict *)cvm_as_obj(bv);
    }
    if (d == NULL) return CVM_NONE;
    CvmValue f = CVM_UNBOUND;
    CvmValue kdf = make_cstr(vm, "default_factory");
    bool found = cvm_dict_get(d, kdf, &f);
    cvm_decref(vm, kdf);
    return found ? f : CVM_NONE;
}

static CvmValue ddict_m_missing(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__missing__() takes 1 argument");
        return CVM_UNBOUND;
    }
    CvmValue factory = ddict_factory_of(vm, args[0]);
    if (factory == CVM_NONE || factory == CVM_UNBOUND) {
        cvm_set_exception(vm, "KeyError", "key not found");
        return CVM_UNBOUND;
    }
    CvmValue new_val = cvm_call_value(vm, factory, NULL, 0, NULL);
    if (new_val == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue dval = args[0];
    CvmDict *d = NULL;
    if (cvm_is_obj(dval) && cvm_as_obj(dval)->kind == CVM_OBJ_DICT) {
        d = (CvmDict *)cvm_as_obj(dval);
    } else if (cvm_is_obj(dval) && cvm_as_obj(dval)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(dval))->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_DICT) d = (CvmDict *)cvm_as_obj(bv);
    }
    if (d != NULL) cvm_dict_set(vm, d, args[1], new_val);
    if (vm->exc_pending) {
        cvm_decref(vm, new_val);
        return CVM_UNBOUND;
    }
    return new_val;
}

static CvmValue ddict_m_init(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "descriptor '__init__' of 'defaultdict' object needs an argument");
        return CVM_UNBOUND;
    }
    CvmValue self = args[0];
    CvmDict *d = NULL;
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_DICT) {
        d = (CvmDict *)cvm_as_obj(self);
    } else if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(self))->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_DICT) d = (CvmDict *)cvm_as_obj(bv);
    }
    if (d == NULL) return CVM_NONE;
    uint32_t off = 1;
    if (argc >= 2) {
        CvmValue kdf = make_cstr(vm, "default_factory");
        cvm_setattr(vm, self, kdf, args[1]);
        cvm_decref(vm, kdf);
        if (vm->exc_pending) return CVM_UNBOUND;
        off = 2;
    }
    if (vm->exc_pending) return CVM_UNBOUND;
    if (argc > off && !cvm_dict_update_val(vm, d, args[off])) return CVM_UNBOUND;
    if (kw != NULL) {
        uint32_t n = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (cvm_dict_entry_at_idx(kw, i, &k, &v)) cvm_dict_set(vm, d, k, v);
        }
    }
    if (vm->exc_pending) return CVM_UNBOUND;
    return CVM_NONE;
}

static CvmValue ddict_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    CvmValue factory = ddict_factory_of(vm, args[0]);
    CvmValue fr = cvm_val_to_repr(vm, factory);
    CvmDict *d = NULL;
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_DICT) {
        d = (CvmDict *)cvm_as_obj(args[0]);
    } else if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(args[0]))->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_DICT) d = (CvmDict *)cvm_as_obj(bv);
    }
    CvmValue dr = (d != NULL) ? cvm_val_to_repr(vm, cvm_from_obj(d)) : cvm_val_to_repr(vm, args[0]);
    char tmp1[8], tmp2[8];
    const char *p1 = NULL, *p2 = NULL;
    uint32_t l1 = 0, l2 = 0;
    cvm_str_view(fr, tmp1, &p1, &l1);
    cvm_str_view(dr, tmp2, &p2, &l2);
    size_t cap = 16 + l1 + l2 + 1;
    char *buf = (char *)malloc(cap);
    if (!buf) abort();
    int n = snprintf(buf, cap, "defaultdict(%.*s, %.*s)", (int)l1, p1, (int)l2, p2);
    cvm_decref(vm, fr);
    cvm_decref(vm, dr);
    CvmValue out = cvm_string_new(vm, buf, (uint32_t)n);
    free(buf);
    return out;
}

/* --- SimpleNamespace: native types.SimpleNamespace replacement ---
 * The Go-bridged SimpleNamespace loses kwargs attributes when subclassed
 * in CVM (they land on a Go-side mirror invisible to vars()), so a plain
 * native type whose __init__ writes into the instance dict is used. */
static CvmValue sn_apply_kwargs(CvmVM *vm, CvmValue obj, CvmDict *kw) {
    if (kw == NULL) return CVM_NONE;
    /* CPython's SimpleNamespace.__init__ updates __dict__ directly, which
     * also preserves keyword insertion order in vars()/repr(). */
    CvmDict *d = NULL;
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE) {
        d = cvm_instance_get_dict(vm, (CvmInstance *)cvm_as_obj(obj));
    }
    uint32_t n = cvm_dict_nentries(kw);
    for (uint32_t i = 0; i < n; i++) {
        CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
        if (cvm_dict_entry_at_idx(kw, i, &k, &v)) {
            if (d != NULL) {
                cvm_dict_set(vm, d, k, v);
                if (vm->exc_pending) return CVM_UNBOUND;
            } else if (!cvm_setattr(vm, obj, k, v)) {
                return CVM_UNBOUND;
            }
        }
    }
    return CVM_NONE;
}

static CvmValue sn_m_init(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc > 1) {
        cvm_set_exception(vm, "TypeError", "SimpleNamespace() takes no positional arguments");
        return CVM_UNBOUND;
    }
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "SimpleNamespace.__init__ requires an argument");
        return CVM_UNBOUND;
    }
    return sn_apply_kwargs(vm, args[0], kw);
}

static CvmValue ctor_simple_namespace(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args;
    if (argc > 0) {
        cvm_set_exception(vm, "TypeError", "SimpleNamespace() takes no positional arguments");
        return CVM_UNBOUND;
    }
    CvmType *t = vm->type_simple_namespace;
    if (cvm_is_obj(cls) && cvm_as_obj(cls)->kind == CVM_OBJ_TYPE) t = (CvmType *)cvm_as_obj(cls);
    CvmInstance *inst = cvm_instance_new(vm, t);
    CvmValue obj = cvm_from_obj(inst);
    if (sn_apply_kwargs(vm, obj, kw) == CVM_UNBOUND) {
        cvm_decref(vm, obj);
        return CVM_UNBOUND;
    }
    return obj;
}

static bool sn_buf_append(char **buf, size_t *len, size_t *cap, const char *s, size_t n) {
    if (*len + n + 1 > *cap) {
        size_t ncap = *cap ? *cap : 64;
        while (*len + n + 1 > ncap) ncap *= 2;
        char *nb = (char *)realloc(*buf, ncap);
        if (!nb) return false;
        *buf = nb;
        *cap = ncap;
    }
    memcpy(*buf + *len, s, n);
    *len += n;
    (*buf)[*len] = '\0';
    return true;
}

static CvmValue sn_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    CvmValue self = args[0];
    CvmDict *d = NULL;
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_INSTANCE) {
        d = cvm_instance_get_dict(vm, (CvmInstance *)cvm_as_obj(self));
    }
    char *buf = NULL;
    size_t len = 0, cap = 0;
    if (!sn_buf_append(&buf, &len, &cap, "namespace(", 10)) abort();
    if (d != NULL) {
        uint32_t n = cvm_dict_nentries(d);
        bool first = true;
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(d, i, &k, &v)) continue;
            char kt[8]; const char *kp = NULL; uint32_t kl = 0;
            CvmValue vr = cvm_val_to_repr(vm, v);
            char vt[8]; const char *vp = NULL; uint32_t vl = 0;
            cvm_str_view(k, kt, &kp, &kl);
            cvm_str_view(vr, vt, &vp, &vl);
            if (!first && !sn_buf_append(&buf, &len, &cap, ", ", 2)) abort();
            first = false;
            if (!sn_buf_append(&buf, &len, &cap, kp, kl)) abort();
            if (!sn_buf_append(&buf, &len, &cap, "=", 1)) abort();
            if (!sn_buf_append(&buf, &len, &cap, vp, vl)) abort();
            cvm_decref(vm, vr);
        }
    }
    if (!sn_buf_append(&buf, &len, &cap, ")", 1)) abort();
    CvmValue out = cvm_string_new(vm, buf, (uint32_t)len);
    free(buf);
    return out;
}

static CvmValue sn_m_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) return CVM_NOT_IMPL;
    CvmValue a = args[0], b = args[1];
    if (!cvm_is_obj(b) || cvm_as_obj(b)->kind != CVM_OBJ_INSTANCE) return CVM_NOT_IMPL;
    CvmType *bt = ((CvmInstance *)cvm_as_obj(b))->type;
    if (!cvm_type_is_subclass(bt, vm->type_simple_namespace)) return CVM_NOT_IMPL;
    if (!cvm_is_obj(a) || cvm_as_obj(a)->kind != CVM_OBJ_INSTANCE) return CVM_NOT_IMPL;
    CvmDict *da = cvm_instance_get_dict(vm, (CvmInstance *)cvm_as_obj(a));
    CvmDict *db = cvm_instance_get_dict(vm, (CvmInstance *)cvm_as_obj(b));
    if (da == NULL || db == NULL) return cvm_from_bool(da == db);
    uint32_t na = cvm_dict_nentries(da), nb = cvm_dict_nentries(db);
    if (na != nb) return CVM_FALSE;
    for (uint32_t i = 0; i < na; i++) {
        CvmValue k = CVM_UNBOUND, va = CVM_UNBOUND, vb = CVM_UNBOUND;
        if (!cvm_dict_entry_at_idx(da, i, &k, &va)) continue;
        if (!cvm_dict_get(db, k, &vb)) return CVM_FALSE;
        if (a == b) continue;
        if (!cvm_val_equal_vm(vm, va, vb)) return CVM_FALSE;
        if (vm->exc_pending) return CVM_UNBOUND;
    }
    return CVM_TRUE;
}

static CvmValue ctor_method(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    if (argc != 2) {
        char buf[96];
        snprintf(buf, sizeof(buf), "method expected 2 arguments, got %u", argc);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    CvmValue func = args[0];
    if (cvm_is_obj(func) && cvm_as_obj(func)->kind == CVM_OBJ_BOUND_METHOD) {
        func = ((CvmBoundMethod *)cvm_as_obj(func))->func;
    }
    return cvm_from_obj(cvm_bound_method_new(vm, func, args[1]));
}

static CvmValue ctor_cell(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    CvmValue init_v = (argc >= 1) ? args[0] : CVM_UNBOUND;
    return cvm_from_obj(cvm_cell_new(vm, init_v));
}

/* --- mappingproxy: native types.MappingProxyType replacement ---
 * The Go-bridged mappingproxy value loses its mapping when wrapped as a
 * CVM proxy object (subscript/len/iter do not delegate), which empties
 * inspect.Signature.parameters. This native kind delegates every
 * mapping operation to the wrapped target in cold paths only. */

static CvmValue mp_target_of(CvmValue self) {
    if (!cvm_is_obj(self) || cvm_as_obj(self)->kind != CVM_OBJ_MAPPINGPROXY) return CVM_UNBOUND;
    return ((CvmMappingProxy *)cvm_as_obj(self))->mapping;
}

static CvmValue mp_call_method(CvmVM *vm, CvmValue target, const char *name,
                               const CvmValue *args, uint32_t argc) {
    CvmValue k = make_cstr(vm, name);
    CvmValue fn = cvm_getattr(vm, target, k);
    cvm_decref(vm, k);
    if (fn == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue r = cvm_call_value(vm, fn, args, argc, NULL);
    cvm_decref(vm, fn);
    if (r != CVM_UNBOUND && cvm_is_obj(r) && cvm_as_obj(r)->kind == CVM_OBJ_MAPPINGPROXY) {
        return r;
    }
    return r;
}

static CvmValue mp_snapshot_dict(CvmVM *vm, CvmValue target) {
    if (cvm_is_obj(target) && cvm_as_obj(target)->kind == CVM_OBJ_DICT) {
        return cvm_from_obj(cvm_dict_copy(vm, (CvmDict *)cvm_as_obj(target)));
    }
    CvmValue items = mp_call_method(vm, target, "items", NULL, 0);
    if (items == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue it = cvm_get_iter(vm, items);
    cvm_decref(vm, items);
    if (it == CVM_UNBOUND) return CVM_UNBOUND;
    CvmDict *d = cvm_dict_new(vm, 8);
    bool exhausted = false;
    for (;;) {
        CvmValue pair = cvm_iter_next(vm, it, &exhausted);
        if (pair == CVM_UNBOUND) break;
        if (cvm_is_obj(pair) && cvm_as_obj(pair)->kind == CVM_OBJ_TUPLE) {
            CvmTuple *t = (CvmTuple *)cvm_as_obj(pair);
            if (t->len >= 2) {
                cvm_dict_set(vm, d, t->items[0], t->items[1]);
            }
        }
        cvm_decref(vm, pair);
    }
    cvm_decref(vm, it);
    if (!exhausted && vm->exc_pending) return CVM_UNBOUND;
    return cvm_from_obj(d);
}

static CvmValue mappingproxy_tp_call(CvmVM *vm, CvmValue callable,
                                     const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)callable;
    if (kw != NULL && kw->count != 0) {
        cvm_set_exception(vm, "TypeError", "mappingproxy() takes no keyword arguments");
        return CVM_UNBOUND;
    }
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "mappingproxy() requires exactly one argument");
        return CVM_UNBOUND;
    }
    CvmValue target = args[0];
    if (cvm_is_obj(target) && cvm_as_obj(target)->kind == CVM_OBJ_MAPPINGPROXY) {
        target = ((CvmMappingProxy *)cvm_as_obj(target))->mapping;
    }
    bool acceptable = false;
    if (cvm_is_obj(target)) {
        uint8_t kind = cvm_as_obj(target)->kind;
        acceptable = (kind == CVM_OBJ_DICT || kind == CVM_OBJ_GO_PROXY ||
                      kind == CVM_OBJ_INSTANCE || kind == CVM_OBJ_DICT_VIEW);
    }
    if (!acceptable) {
        cvm_set_exception(vm, "TypeError", "mappingproxy() argument must be a mapping");
        return CVM_UNBOUND;
    }
    return cvm_from_obj(cvm_mappingproxy_new(vm, target));
}

static CvmValue mp_m_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "getitem expected 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue target = mp_target_of(args[0]);
    if (target == CVM_UNBOUND) return CVM_UNBOUND;
    if (cvm_is_obj(target) && cvm_as_obj(target)->kind == CVM_OBJ_DICT) {
        CvmValue v = CVM_UNBOUND;
        if (cvm_dict_get_str((CvmDict *)cvm_as_obj(target), args[1], &v)) {
            cvm_incref(v);
            return v;
        }
        cvm_set_exception(vm, "KeyError", "key not found");
        return CVM_UNBOUND;
    }
    return mp_call_method(vm, target, "__getitem__", &args[1], 1);
}

static CvmValue mp_m_len(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) return CVM_UNBOUND;
    CvmValue target = mp_target_of(args[0]);
    if (target == CVM_UNBOUND) return CVM_UNBOUND;
    int64_t n = cvm_val_len(vm, target);
    if (n < 0) return CVM_UNBOUND;
    return cvm_from_smi(n);
}

static CvmValue mp_m_iter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) return CVM_UNBOUND;
    CvmValue target = mp_target_of(args[0]);
    if (target == CVM_UNBOUND) return CVM_UNBOUND;
    return cvm_get_iter(vm, target);
}

static CvmValue mp_m_contains(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) return CVM_UNBOUND;
    CvmValue target = mp_target_of(args[0]);
    if (target == CVM_UNBOUND) return CVM_UNBOUND;
    if (cvm_is_obj(target) && cvm_as_obj(target)->kind == CVM_OBJ_DICT) {
        CvmValue v = CVM_UNBOUND;
        return cvm_dict_get_str((CvmDict *)cvm_as_obj(target), args[1], &v) ? CVM_TRUE : CVM_FALSE;
    }
    CvmValue r = mp_call_method(vm, target, "__contains__", &args[1], 1);
    if (r != CVM_UNBOUND) return r;
    if (!vm->exc_pending || strcmp(vm->exc_type, "AttributeError") != 0) return CVM_UNBOUND;
    cvm_clear_exception(vm);
    CvmValue gv[1] = { args[1] };
    r = mp_call_method(vm, target, "__getitem__", gv, 1);
    if (r != CVM_UNBOUND) {
        cvm_decref(vm, r);
        return CVM_TRUE;
    }
    if (vm->exc_pending && strcmp(vm->exc_type, "KeyError") == 0) {
        cvm_clear_exception(vm);
        return CVM_FALSE;
    }
    return CVM_UNBOUND;
}

static CvmValue mp_m_get(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || argc > 3) {
        cvm_set_exception(vm, "TypeError", "get expected 2 or 3 arguments");
        return CVM_UNBOUND;
    }
    CvmValue target = mp_target_of(args[0]);
    if (target == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue r = mp_call_method(vm, target, "get", &args[1], argc - 1);
    if (r != CVM_UNBOUND) return r;
    if (!vm->exc_pending || strcmp(vm->exc_type, "AttributeError") != 0) return CVM_UNBOUND;
    cvm_clear_exception(vm);
    CvmValue gv[1] = { args[1] };
    r = mp_call_method(vm, target, "__getitem__", gv, 1);
    if (r != CVM_UNBOUND) return r;
    if (vm->exc_pending && strcmp(vm->exc_type, "KeyError") == 0) {
        cvm_clear_exception(vm);
        if (argc == 3) {
            cvm_incref(args[2]);
            return args[2];
        }
        return CVM_NONE;
    }
    return CVM_UNBOUND;
}

static CvmValue mp_m_keys(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) return CVM_UNBOUND;
    CvmValue target = mp_target_of(args[0]);
    if (target == CVM_UNBOUND) return CVM_UNBOUND;
    return mp_call_method(vm, target, "keys", NULL, 0);
}

static CvmValue mp_m_values(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) return CVM_UNBOUND;
    CvmValue target = mp_target_of(args[0]);
    if (target == CVM_UNBOUND) return CVM_UNBOUND;
    return mp_call_method(vm, target, "values", NULL, 0);
}

static CvmValue mp_m_items(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) return CVM_UNBOUND;
    CvmValue target = mp_target_of(args[0]);
    if (target == CVM_UNBOUND) return CVM_UNBOUND;
    return mp_call_method(vm, target, "items", NULL, 0);
}

static CvmValue mp_m_copy(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) return CVM_UNBOUND;
    CvmValue target = mp_target_of(args[0]);
    if (target == CVM_UNBOUND) return CVM_UNBOUND;
    return mp_snapshot_dict(vm, target);
}

static CvmValue mp_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) return CVM_UNBOUND;
    CvmValue target = mp_target_of(args[0]);
    if (target == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue snap = mp_snapshot_dict(vm, target);
    if (snap == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue r = cvm_val_to_repr(vm, snap);
    cvm_decref(vm, snap);
    if (r == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue pre = cvm_string_new(vm, "mappingproxy(", 13);
    CvmValue mid = cvm_string_concat(vm, pre, r);
    cvm_decref(vm, pre);
    cvm_decref(vm, r);
    if (mid == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue suf = cvm_string_new(vm, ")", 1);
    CvmValue out = cvm_string_concat(vm, mid, suf);
    cvm_decref(vm, mid);
    cvm_decref(vm, suf);
    return out;
}

static CvmValue mp_m_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) return CVM_UNBOUND;
    CvmValue target = mp_target_of(args[0]);
    if (target == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue other = args[1];
    CvmValue otarget = other;
    if (cvm_is_obj(other) && cvm_as_obj(other)->kind == CVM_OBJ_MAPPINGPROXY) {
        otarget = ((CvmMappingProxy *)cvm_as_obj(other))->mapping;
    }
    if (!(cvm_is_obj(otarget) && cvm_as_obj(otarget)->kind == CVM_OBJ_DICT)) {
        if (cvm_is_obj(otarget) &&
            (cvm_as_obj(otarget)->kind == CVM_OBJ_GO_PROXY ||
             cvm_as_obj(otarget)->kind == CVM_OBJ_INSTANCE)) {
            CvmValue a = mp_snapshot_dict(vm, target);
            if (a == CVM_UNBOUND) return CVM_UNBOUND;
            CvmValue b = mp_snapshot_dict(vm, otarget);
            if (b == CVM_UNBOUND) {
                cvm_decref(vm, a);
                return CVM_UNBOUND;
            }
            bool eq = cvm_dict_equal_vm(vm, (CvmDict *)cvm_as_obj(a), (CvmDict *)cvm_as_obj(b));
            cvm_decref(vm, a);
            cvm_decref(vm, b);
            return eq ? CVM_TRUE : CVM_FALSE;
        }
        return CVM_NOT_IMPL;
    }
    CvmValue a = mp_snapshot_dict(vm, target);
    if (a == CVM_UNBOUND) return CVM_UNBOUND;
    bool eq = cvm_dict_equal_vm(vm, (CvmDict *)cvm_as_obj(a), (CvmDict *)cvm_as_obj(otarget));
    cvm_decref(vm, a);
    return eq ? CVM_TRUE : CVM_FALSE;
}

static CvmValue mp_m_setitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    cvm_set_exception(vm, "TypeError", "'mappingproxy' object does not support item assignment");
    return CVM_UNBOUND;
}

static CvmValue mp_m_delitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    cvm_set_exception(vm, "TypeError", "'mappingproxy' object does not support item deletion");
    return CVM_UNBOUND;
}

static CvmValue mp_m_or(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) return CVM_UNBOUND;
    CvmValue target = mp_target_of(args[0]);
    if (target == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue other = args[1];
    CvmValue otarget = other;
    if (cvm_is_obj(other) && cvm_as_obj(other)->kind == CVM_OBJ_MAPPINGPROXY) {
        otarget = ((CvmMappingProxy *)cvm_as_obj(other))->mapping;
    }
    bool other_is_map = cvm_is_obj(otarget) &&
        (cvm_as_obj(otarget)->kind == CVM_OBJ_DICT ||
         cvm_as_obj(otarget)->kind == CVM_OBJ_GO_PROXY);
    if (!other_is_map) return CVM_NOT_IMPL;
    CvmValue a = mp_snapshot_dict(vm, target);
    if (a == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue b = mp_snapshot_dict(vm, otarget);
    if (b == CVM_UNBOUND) {
        cvm_decref(vm, a);
        return CVM_UNBOUND;
    }
    CvmValue uargs[2] = { a, b };
    CvmValue r = mp_call_method(vm, a, "update", &uargs[1], 1);
    cvm_decref(vm, b);
    if (r == CVM_UNBOUND && vm->exc_pending) {
        cvm_decref(vm, a);
        return CVM_UNBOUND;
    }
    if (r != CVM_UNBOUND) cvm_decref(vm, r);
    return a;
}

static CvmValue mp_m_ror(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) return CVM_UNBOUND;
    CvmValue target = mp_target_of(args[0]);
    if (target == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue other = args[1];
    CvmValue otarget = other;
    if (cvm_is_obj(other) && cvm_as_obj(other)->kind == CVM_OBJ_MAPPINGPROXY) {
        otarget = ((CvmMappingProxy *)cvm_as_obj(other))->mapping;
    }
    bool other_is_map = cvm_is_obj(otarget) &&
        (cvm_as_obj(otarget)->kind == CVM_OBJ_DICT ||
         cvm_as_obj(otarget)->kind == CVM_OBJ_GO_PROXY);
    if (!other_is_map) return CVM_NOT_IMPL;
    CvmValue a = mp_snapshot_dict(vm, otarget);
    if (a == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue b = mp_snapshot_dict(vm, target);
    if (b == CVM_UNBOUND) {
        cvm_decref(vm, a);
        return CVM_UNBOUND;
    }
    CvmValue r = mp_call_method(vm, a, "update", &b, 1);
    cvm_decref(vm, b);
    if (r == CVM_UNBOUND && vm->exc_pending) {
        cvm_decref(vm, a);
        return CVM_UNBOUND;
    }
    if (r != CVM_UNBOUND) cvm_decref(vm, r);
    return a;
}

static CvmValue mp_m_reversed(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) return CVM_UNBOUND;
    CvmValue target = mp_target_of(args[0]);
    if (target == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue r = mp_call_method(vm, target, "__reversed__", NULL, 0);
    if (r != CVM_UNBOUND) return r;
    if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") == 0) {
        cvm_clear_exception(vm);
        CvmValue it = cvm_get_iter(vm, target);
        if (it == CVM_UNBOUND) return CVM_UNBOUND;
        CvmList *lst = cvm_list_new(vm, 0);
        for (;;) {
            bool exhausted = false;
            CvmValue item = cvm_iter_next(vm, it, &exhausted);
            if (exhausted) break;
            if (item == CVM_UNBOUND) {
                if (vm->exc_pending) {
                    cvm_decref(vm, it);
                    cvm_decref(vm, cvm_from_obj(lst));
                    return CVM_UNBOUND;
                }
                break;
            }
            cvm_list_append(vm, lst, item);
            cvm_decref(vm, item);
        }
        cvm_decref(vm, it);
        /* reverse in place */
        for (uint32_t i = 0, j = lst->len; i < j; ) {
            j--;
            if (i >= j) break;
            CvmValue tmp = lst->items[i];
            lst->items[i] = lst->items[j];
            lst->items[j] = tmp;
            i++;
        }
        CvmValue rit = cvm_get_iter(vm, cvm_from_obj(lst));
        cvm_decref(vm, cvm_from_obj(lst));
        return rit;
    }
    return CVM_UNBOUND;
}


/* --- DynamicClassAttribute: native replacement for the Go-bridged
 * types.DynamicClassAttribute. The bridged Go type drops out of the
 * CVM MRO when used as a Python base class (enum.property), so its
 * instances never get fget storage. This native type stores
 * fget/fset/fdel/doc in the instance dict, mirroring CPython. */

static bool dca_dict_get(CvmVM *vm, CvmValue self, const char *name, CvmValue *out) {
    if (!cvm_is_obj(self) || cvm_as_obj(self)->kind != CVM_OBJ_INSTANCE) return false;
    CvmDict *d = cvm_instance_get_dict(vm, (CvmInstance *)cvm_as_obj(self));
    if (d == NULL) return false;
    return dict_get_cstr(vm, d, name, out);
}

static CvmValue dca_m_init(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) return CVM_NONE;
    CvmValue self = args[0];
    CvmValue fget = CVM_NONE, fset = CVM_NONE, fdel = CVM_NONE, doc = CVM_NONE;
    if (argc > 1) fget = args[1];
    if (argc > 2) fset = args[2];
    if (argc > 3) fdel = args[3];
    if (argc > 4) doc = args[4];
    if (kw != NULL) {
        CvmValue kv = CVM_UNBOUND;
        if (dict_get_cstr(vm, kw, "fget", &kv)) fget = kv;
        if (dict_get_cstr(vm, kw, "fset", &kv)) fset = kv;
        if (dict_get_cstr(vm, kw, "fdel", &kv)) fdel = kv;
        if (dict_get_cstr(vm, kw, "doc", &kv)) doc = kv;
    }
    if (!cvm_is_obj(self) || cvm_as_obj(self)->kind != CVM_OBJ_INSTANCE) {
        return CVM_NONE;
    }
    CvmDict *d = cvm_instance_get_dict(vm, (CvmInstance *)cvm_as_obj(self));
    if (d == NULL) return CVM_NONE;
    dict_set_cstr(vm, d, "fget", fget);
    dict_set_cstr(vm, d, "fset", fset);
    dict_set_cstr(vm, d, "fdel", fdel);
    CvmValue docv = doc;
    if (docv == CVM_NONE) {
        docv = CVM_NONE;
        if (cvm_is_obj(fget) || cvm_is_smi(fget)) {
            CvmValue k = make_cstr(vm, "__doc__");
            CvmValue dv = cvm_getattr(vm, fget, k);
            cvm_decref(vm, k);
            if (dv != CVM_UNBOUND) {
                docv = dv;
            } else {
                cvm_clear_exception(vm);
            }
        }
    }
    dict_set_cstr(vm, d, "__doc__", docv);
    if (docv != doc) cvm_decref(vm, docv);
    dict_set_cstr(vm, d, "overwrite_doc", doc == CVM_NONE ? CVM_TRUE : CVM_FALSE);
    bool abstract = false;
    {
        CvmValue k = make_cstr(vm, "__isabstractmethod__");
        CvmValue av = cvm_getattr(vm, fget, k);
        cvm_decref(vm, k);
        if (av != CVM_UNBOUND) {
            abstract = cvm_val_truthy(av);
            cvm_decref(vm, av);
        } else {
            cvm_clear_exception(vm);
        }
    }
    dict_set_cstr(vm, d, "__isabstractmethod__", abstract ? CVM_TRUE : CVM_FALSE);
    return CVM_NONE;
}

static CvmValue dca_m_get(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) return CVM_UNBOUND;
    CvmValue self = args[0];
    CvmValue instance = args[1];
    CvmValue isabs = CVM_FALSE;
    dca_dict_get(vm, self, "__isabstractmethod__", &isabs);
    if (instance == CVM_NONE) {
        if (cvm_val_truthy(isabs)) {
            cvm_incref(self);
            return self;
        }
        cvm_set_exception(vm, "AttributeError", "");
        return CVM_UNBOUND;
    }
    CvmValue fget = CVM_NONE;
    dca_dict_get(vm, self, "fget", &fget);
    if (fget == CVM_NONE || fget == CVM_UNBOUND) {
        cvm_set_exception(vm, "AttributeError", "unreadable attribute");
        return CVM_UNBOUND;
    }
    return cvm_call_value(vm, fget, &instance, 1, NULL);
}

static CvmValue dca_m_set(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 3) return CVM_UNBOUND;
    CvmValue fset = CVM_NONE;
    dca_dict_get(vm, args[0], "fset", &fset);
    if (fset == CVM_NONE || fset == CVM_UNBOUND) {
        cvm_set_exception(vm, "AttributeError", "can't set attribute");
        return CVM_UNBOUND;
    }
    CvmValue cargs[2] = { args[1], args[2] };
    return cvm_call_value(vm, fset, cargs, 2, NULL);
}

static CvmValue dca_m_delete(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) return CVM_UNBOUND;
    CvmValue fdel = CVM_NONE;
    dca_dict_get(vm, args[0], "fdel", &fdel);
    if (fdel == CVM_NONE || fdel == CVM_UNBOUND) {
        cvm_set_exception(vm, "AttributeError", "can't delete attribute");
        return CVM_UNBOUND;
    }
    return cvm_call_value(vm, fdel, &args[1], 1, NULL);
}

static CvmValue dca_m_getter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) return CVM_UNBOUND;
    CvmValue self = args[0];
    CvmValue fset = CVM_NONE, fdel = CVM_NONE, curdoc = CVM_NONE;
    bool overwrite = false;
    CvmValue tmp;
    if (dca_dict_get(vm, self, "fset", &tmp)) fset = tmp;
    if (dca_dict_get(vm, self, "fdel", &tmp)) fdel = tmp;
    if (dca_dict_get(vm, self, "__doc__", &tmp)) curdoc = tmp;
    if (dca_dict_get(vm, self, "overwrite_doc", &tmp)) overwrite = cvm_val_truthy(tmp);
    CvmValue newdoc = overwrite ? args[1] : CVM_NONE;
    if (newdoc == CVM_NONE || overwrite) {
        CvmValue k = make_cstr(vm, "__doc__");
        CvmValue dv = cvm_getattr(vm, args[1], k);
        cvm_decref(vm, k);
        if (dv != CVM_UNBOUND) {
            newdoc = dv;
        } else {
            cvm_clear_exception(vm);
            newdoc = curdoc;
        }
    }
    if (newdoc == CVM_NONE) newdoc = curdoc;
    CvmType *tp = cvm_val_type(vm, self);
    CvmValue cargs[4] = { args[1], fset, fdel, newdoc };
    CvmValue r = cvm_type_call(vm, tp, cargs, 4, NULL);
    if (newdoc != curdoc && newdoc != args[1]) cvm_decref(vm, newdoc);
    return r;
}

CvmValue cvm_type_mappingproxy_val(CvmVM *vm) {
    if (vm->type_mappingproxy == NULL) return CVM_NONE;
    CvmValue v = cvm_from_obj(vm->type_mappingproxy);
    cvm_incref(v);
    return v;
}

static CvmValue ctor_function(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls;
    if (argc < 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_CODE) {
        cvm_set_exception(vm, "TypeError", "function() argument 1 must be code");
        return CVM_UNBOUND;
    }
    CvmCodeObject *co = (CvmCodeObject *)cvm_as_obj(args[0]);
    CvmDict *g = NULL;
    if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_DICT) {
        g = (CvmDict *)cvm_as_obj(args[1]);
    } else if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(args[1]))->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_DICT) g = (CvmDict *)cvm_as_obj(bv);
    }
    if (g == NULL) g = vm->globals;
    CvmValue name = (argc >= 3 && args[2] != CVM_NONE) ? args[2] : co->name;
    CvmValue argdefs = (argc >= 4) ? args[3] : CVM_NONE;
    CvmValue closure = (argc >= 5) ? args[4] : CVM_NONE;
    CvmValue kwdefaults = CVM_NONE;
    if (kw != NULL) {
        CvmValue v = CVM_UNBOUND;
        if (dict_get_cstr(vm, kw, "name", &v) && v != CVM_NONE) name = v;
        if (dict_get_cstr(vm, kw, "argdefs", &v)) argdefs = v;
        if (dict_get_cstr(vm, kw, "closure", &v)) closure = v;
        if (dict_get_cstr(vm, kw, "kwdefaults", &v)) kwdefaults = v;
    }
    CvmFunc *fn = cvm_func_new(vm, co, g, name);
    if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_INSTANCE) {
        cvm_incref(args[1]);
        fn->globals_obj = args[1];
    }
    if (cvm_is_obj(argdefs) && cvm_as_obj(argdefs)->kind == CVM_OBJ_TUPLE) {
        fn->defaults = (CvmTuple *)cvm_as_obj(argdefs);
        cvm_incref(argdefs);
    }
    if (cvm_is_obj(closure) && cvm_as_obj(closure)->kind == CVM_OBJ_TUPLE) {
        fn->closure = (CvmTuple *)cvm_as_obj(closure);
        cvm_incref(closure);
    }
    if (cvm_is_obj(kwdefaults) && cvm_as_obj(kwdefaults)->kind == CVM_OBJ_DICT) {
        fn->kwdefaults = (CvmDict *)cvm_as_obj(kwdefaults);
        cvm_incref(kwdefaults);
    }
    return cvm_from_obj(fn);
}

static CvmValue ctor_property_tp(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls;
    return builtin_property(vm, args, argc, kw);
}
static CvmValue ctor_staticmethod_tp(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls;
    return builtin_staticmethod(vm, args, argc, kw);
}
static CvmValue ctor_classmethod_tp(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls;
    return builtin_classmethod(vm, args, argc, kw);
}

__attribute__((noinline))
static bool ga_type_named(CvmVM *vm, CvmType *t, const char *name) {
    (void)vm;
    if (t == NULL) return false;
    char tmp[16];
    const char *p = NULL;
    uint32_t l = 0;
    if (!cvm_str_view(t->name, tmp, &p, &l)) return false;
    size_t nl = strlen(name);
    return l == nl && memcmp(p, name, nl) == 0;
}

__attribute__((noinline))
static bool ga_is_param_obj(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v)) return false;
    uint8_t k = cvm_as_obj(v)->kind;
    if (k == CVM_OBJ_INSTANCE) {
        CvmType *t = ((CvmInstance *)cvm_as_obj(v))->type;
        return ga_type_named(vm, t, "TypeVar") || ga_type_named(vm, t, "ParamSpec") ||
               ga_type_named(vm, t, "TypeVarTuple");
    }
    if (k == CVM_OBJ_GO_PROXY) {
        CvmValue kcls = make_cstr(vm, "__class__");
        CvmValue cls = cvm_getattr(vm, v, kcls);
        cvm_decref(vm, kcls);
        if (cls == CVM_UNBOUND) {
            if (vm->exc_pending) cvm_clear_exception(vm);
            return false;
        }
        CvmValue kn = make_cstr(vm, "__name__");
        CvmValue nm = cvm_getattr(vm, cls, kn);
        cvm_decref(vm, kn);
        cvm_decref(vm, cls);
        if (nm == CVM_UNBOUND) {
            if (vm->exc_pending) cvm_clear_exception(vm);
            return false;
        }
        bool ok = val_eq_cstr(nm, "TypeVar") || val_eq_cstr(nm, "ParamSpec") ||
                  val_eq_cstr(nm, "TypeVarTuple");
        cvm_decref(vm, nm);
        return ok;
    }
    return false;
}

__attribute__((noinline))
static void ga_params_add(CvmVM *vm, CvmValue v, CvmValue **items, uint32_t *n, uint32_t *cap) {
    if (ga_is_param_obj(vm, v)) {
        for (uint32_t i = 0; i < *n; i++) {
            if ((*items)[i] == v) return;
        }
        if (*n == *cap) {
            uint32_t nc = *cap ? *cap * 2U : 8U;
            CvmValue *nb = (CvmValue *)realloc(*items, (size_t)nc * sizeof(CvmValue));
            if (!nb) abort();
            *items = nb;
            *cap = nc;
        }
        (*items)[(*n)++] = v;
        return;
    }
    if (!cvm_is_obj(v)) return;
    uint8_t k = cvm_as_obj(v)->kind;
    if (k == CVM_OBJ_TUPLE) {
        CvmTuple *t = (CvmTuple *)cvm_as_obj(v);
        for (uint32_t i = 0; i < t->len; i++) ga_params_add(vm, t->items[i], items, n, cap);
        return;
    }
    if (k == CVM_OBJ_LIST) {
        CvmList *l = (CvmList *)cvm_as_obj(v);
        for (uint32_t i = 0; i < l->len; i++) ga_params_add(vm, l->items[i], items, n, cap);
        return;
    }
    if (k != CVM_OBJ_INSTANCE) return;
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(v);
    if (inst->type != NULL && cvm_type_is_subclass(inst->type, vm->type_generic_alias)) {
        CvmValue kargs = make_cstr(vm, "__args__");
        CvmValue av = CVM_UNBOUND;
        bool ok = cvm_instance_get_slot(inst, kargs, &av, NULL);
        cvm_decref(vm, kargs);
        if (ok && av != CVM_UNBOUND) ga_params_add(vm, av, items, n, cap);
    }
}

__attribute__((noinline))
static CvmValue ga_build_alias(CvmVM *vm, CvmType *tp, CvmValue origin, CvmValue args_val) {
    CvmValue tuple_v = CVM_UNBOUND;
    if (cvm_is_obj(args_val) && cvm_as_obj(args_val)->kind == CVM_OBJ_TUPLE) {
        cvm_incref(args_val);
        tuple_v = args_val;
    } else if (cvm_is_obj(args_val) && cvm_as_obj(args_val)->kind == CVM_OBJ_LIST) {
        CvmList *l = (CvmList *)cvm_as_obj(args_val);
        CvmTuple *t = cvm_tuple_new(vm, l->len);
        for (uint32_t i = 0; i < l->len; i++) {
            cvm_incref(l->items[i]);
            t->items[i] = l->items[i];
        }
        tuple_v = cvm_from_obj(t);
    } else {
        CvmTuple *t = cvm_tuple_new(vm, 1);
        cvm_incref(args_val);
        t->items[0] = args_val;
        tuple_v = cvm_from_obj(t);
    }
    CvmInstance *inst = cvm_instance_new(vm, tp);
    CvmValue korig = make_cstr(vm, "__origin__");
    cvm_instance_set_slot(vm, inst, korig, origin, NULL, NULL);
    cvm_decref(vm, korig);
    CvmValue kargs = make_cstr(vm, "__args__");
    cvm_instance_set_slot(vm, inst, kargs, tuple_v, NULL, NULL);
    cvm_decref(vm, kargs);
    CvmValue *params = NULL;
    uint32_t np = 0, pcap = 0;
    ga_params_add(vm, tuple_v, &params, &np, &pcap);
    CvmTuple *pt = cvm_tuple_new(vm, np);
    for (uint32_t i = 0; i < np; i++) {
        cvm_incref(params[i]);
        pt->items[i] = params[i];
    }
    free(params);
    CvmValue kparams = make_cstr(vm, "__parameters__");
    cvm_instance_set_slot(vm, inst, kparams, cvm_from_obj(pt), NULL, NULL);
    cvm_decref(vm, kparams);
    cvm_decref(vm, cvm_from_obj(pt));
    cvm_decref(vm, tuple_v);
    return cvm_from_obj(inst);
}

__attribute__((noinline))
static CvmValue ga_subst_value(CvmVM *vm, CvmValue v, CvmValue *params, uint32_t np,
                               const CvmValue *items, uint32_t ni) {
    for (uint32_t i = 0; i < np && i < ni; i++) {
        if (params[i] == v) {
            cvm_incref(items[i]);
            return items[i];
        }
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(v);
        if (inst->type != NULL && cvm_type_is_subclass(inst->type, vm->type_generic_alias)) {
            CvmValue kargs = make_cstr(vm, "__args__");
            CvmValue av = CVM_UNBOUND;
            bool has_args = cvm_instance_get_slot(inst, kargs, &av, NULL);
            cvm_decref(vm, kargs);
            if (has_args && av != CVM_UNBOUND && cvm_is_obj(av) && cvm_as_obj(av)->kind == CVM_OBJ_TUPLE) {
                CvmTuple *at = (CvmTuple *)cvm_as_obj(av);
                bool changed = false;
                CvmValue *new_items = (CvmValue *)malloc((size_t)(at->len ? at->len : 1U) * sizeof(CvmValue));
                if (!new_items) abort();
                for (uint32_t i = 0; i < at->len; i++) {
                    new_items[i] = ga_subst_value(vm, at->items[i], params, np, items, ni);
                    if (new_items[i] != at->items[i]) changed = true;
                }
                if (changed) {
                    CvmTuple *nt = cvm_tuple_new(vm, at->len);
                    for (uint32_t i = 0; i < at->len; i++) {
                        cvm_incref(new_items[i]);
                        nt->items[i] = new_items[i];
                        cvm_decref(vm, new_items[i]);
                    }
                    free(new_items);
                    CvmValue korig = make_cstr(vm, "__origin__");
                    CvmValue orig = CVM_UNBOUND;
                    bool has_orig = cvm_instance_get_slot(inst, korig, &orig, NULL);
                    cvm_decref(vm, korig);
                    if (has_orig && orig != CVM_UNBOUND) {
                        CvmValue nt_v = cvm_from_obj(nt);
                        CvmValue res = ga_build_alias(vm, inst->type, orig, nt_v);
                        cvm_decref(vm, nt_v);
                        return res;
                    }
                    cvm_decref(vm, cvm_from_obj(nt));
                } else {
                    for (uint32_t i = 0; i < at->len; i++) cvm_decref(vm, new_items[i]);
                    free(new_items);
                }
            }
        }
    }
    cvm_incref(v);
    return v;
}

__attribute__((noinline))
static CvmValue generic_alias_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 3 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "GenericAlias() takes exactly 2 arguments");
        return CVM_UNBOUND;
    }
    CvmType *cls = (CvmType *)cvm_as_obj(args[0]);
    if (!cvm_is_obj(args[2]) || cvm_as_obj(args[2])->kind != CVM_OBJ_TUPLE) {
        cvm_set_exception(vm, "TypeError", "args must be a tuple");
        return CVM_UNBOUND;
    }
    return ga_build_alias(vm, cls, args[1], args[2]);
}

__attribute__((noinline))
static CvmValue generic_alias_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__getitem__() takes 1 argument");
        return CVM_UNBOUND;
    }
    if (!cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_INSTANCE) {
        cvm_set_exception(vm, "TypeError", "object is not subscriptable");
        return CVM_UNBOUND;
    }
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(args[0]);
    CvmValue kparams = make_cstr(vm, "__parameters__");
    CvmValue pv = CVM_UNBOUND;
    bool has_params = cvm_instance_get_slot(inst, kparams, &pv, NULL);
    cvm_decref(vm, kparams);
    if (!has_params || !cvm_is_obj(pv) || cvm_as_obj(pv)->kind != CVM_OBJ_TUPLE ||
        ((CvmTuple *)cvm_as_obj(pv))->len == 0) {
        cvm_set_exception(vm, "TypeError", "is not a generic class");
        return CVM_UNBOUND;
    }
    CvmValue kargs = make_cstr(vm, "__args__");
    CvmValue av = CVM_UNBOUND;
    bool has_args = cvm_instance_get_slot(inst, kargs, &av, NULL);
    cvm_decref(vm, kargs);
    CvmValue korig = make_cstr(vm, "__origin__");
    CvmValue orig = CVM_UNBOUND;
    bool has_orig = cvm_instance_get_slot(inst, korig, &orig, NULL);
    cvm_decref(vm, korig);
    if (!has_args || !has_orig || !cvm_is_obj(av) || cvm_as_obj(av)->kind != CVM_OBJ_TUPLE) {
        cvm_set_exception(vm, "TypeError", "is not a generic class");
        return CVM_UNBOUND;
    }
    CvmTuple *pt = (CvmTuple *)cvm_as_obj(pv);
    CvmTuple *at = (CvmTuple *)cvm_as_obj(av);
    CvmValue single_item[1];
    const CvmValue *items = NULL;
    uint32_t ni = 0;
    if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_TUPLE) {
        CvmTuple *it = (CvmTuple *)cvm_as_obj(args[1]);
        items = it->items;
        ni = it->len;
    } else {
        single_item[0] = args[1];
        items = single_item;
        ni = 1;
    }
    if (ni > pt->len) {
        cvm_set_exception(vm, "TypeError", "too many arguments for type alias");
        return CVM_UNBOUND;
    }
    CvmTuple *nt = cvm_tuple_new(vm, at->len);
    for (uint32_t i = 0; i < at->len; i++) {
        CvmValue nv = ga_subst_value(vm, at->items[i], pt->items, pt->len, items, ni);
        nt->items[i] = nv;
    }
    CvmValue nt_v = cvm_from_obj(nt);
    CvmValue res = ga_build_alias(vm, inst->type, orig, nt_v);
    cvm_decref(vm, nt_v);
    return res;
}

CvmValue cvm_make_generic_alias(CvmVM *vm, CvmValue origin, CvmValue item) {
    CvmInstance *inst = cvm_instance_new(vm, vm->type_generic_alias);
    CvmValue k_orig = make_cstr(vm, "__origin__");
    cvm_instance_set_slot(vm, inst, k_orig, origin, NULL, NULL);
    cvm_decref(vm, k_orig);
    CvmValue args_t;
    if (cvm_is_obj(item) && cvm_as_obj(item)->kind == CVM_OBJ_TUPLE) {
        cvm_incref(item);
        args_t = item;
    } else {
        CvmTuple *t = cvm_tuple_new(vm, 1);
        cvm_incref(item);
        t->items[0] = item;
        args_t = cvm_from_obj(t);
    }
    CvmValue k_args = make_cstr(vm, "__args__");
    cvm_instance_set_slot(vm, inst, k_args, args_t, NULL, NULL);
    cvm_decref(vm, k_args);
    CvmValue *params = NULL;
    uint32_t np = 0, pcap = 0;
    ga_params_add(vm, args_t, &params, &np, &pcap);
    CvmTuple *pt = cvm_tuple_new(vm, np);
    for (uint32_t i = 0; i < np; i++) {
        cvm_incref(params[i]);
        pt->items[i] = params[i];
    }
    free(params);
    cvm_decref(vm, args_t);
    CvmValue k_params = make_cstr(vm, "__parameters__");
    cvm_instance_set_slot(vm, inst, k_params, cvm_from_obj(pt), NULL, NULL);
    cvm_decref(vm, k_params);
    cvm_decref(vm, cvm_from_obj(pt));
    return cvm_from_obj(inst);
}

static CvmValue generic_alias_getattr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__getattr__() takes 1 argument");
        return CVM_UNBOUND;
    }
    CvmValue name = args[1];
    /* CPython ga_getattro: never proxy GenericAlias internal attributes to __origin__. */
    if (val_eq_cstr(name, "__origin__") || val_eq_cstr(name, "__args__") ||
        val_eq_cstr(name, "__parameters__") || val_eq_cstr(name, "__mro_entries__") ||
        val_eq_cstr(name, "__reduce_ex__") || val_eq_cstr(name, "__reduce__") ||
        val_eq_cstr(name, "__copy__") || val_eq_cstr(name, "__deepcopy__") ||
        val_eq_cstr(name, "__class__") || val_eq_cstr(name, "__dict__") ||
        val_eq_cstr(name, "__typing_unpacked_tuple_args__")) {
        cvm_set_exception(vm, "AttributeError", "'types.GenericAlias' object has no attribute");
        return CVM_UNBOUND;
    }
    if (!cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_INSTANCE) {
        cvm_set_exception(vm, "AttributeError", "'types.GenericAlias' object has no attribute");
        return CVM_UNBOUND;
    }
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(args[0]);
    CvmValue k_orig = make_cstr(vm, "__origin__");
    CvmValue orig = CVM_UNBOUND;
    bool found = cvm_instance_get_slot(inst, k_orig, &orig, NULL);
    cvm_decref(vm, k_orig);
    if (!found || orig == CVM_UNBOUND) {
        cvm_set_exception(vm, "AttributeError", "'types.GenericAlias' object has no attribute");
        return CVM_UNBOUND;
    }
    return cvm_getattr(vm, orig, name);
}

static CvmValue frame_m_clear(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc >= 1 && cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_FRAME) {
        CvmFrameObj *fr = (CvmFrameObj *)cvm_as_obj(args[0]);
        if (fr->locals != CVM_UNBOUND && cvm_is_obj(fr->locals) &&
            cvm_as_obj(fr->locals)->kind == CVM_OBJ_DICT) {
            cvm_dict_clear(vm, (CvmDict *)cvm_as_obj(fr->locals));
        }
    }
    return CVM_NONE;
}

static CvmValue generic_alias_call(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) return CVM_NONE;
    CvmValue k_orig = make_cstr(vm, "__origin__");
    CvmValue orig = cvm_getattr(vm, args[0], k_orig);
    cvm_decref(vm, k_orig);
    if (orig == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue res = cvm_call_value(vm, orig, args + 1, argc - 1, kw);
    cvm_decref(vm, orig);
    return res;
}

static void union_collect(CvmVM *vm, CvmValue v, CvmValue k_args,
                          CvmValue **items_io, uint32_t *n_io, uint32_t *cap_io) {
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE &&
        ((CvmInstance *)cvm_as_obj(v))->type == vm->type_union) {
        CvmValue av = CVM_UNBOUND;
        if (cvm_instance_get_slot((CvmInstance *)cvm_as_obj(v), k_args, &av, NULL) &&
            cvm_is_obj(av) && cvm_as_obj(av)->kind == CVM_OBJ_TUPLE) {
            CvmTuple *t = (CvmTuple *)cvm_as_obj(av);
            for (uint32_t i = 0; i < t->len; i++) {
                union_collect(vm, t->items[i], k_args, items_io, n_io, cap_io);
            }
            return;
        }
    }
    CvmValue item = (v == CVM_NONE) ? cvm_from_obj(vm->type_none) : v;
    for (uint32_t i = 0; i < *n_io; i++) {
        if ((*items_io)[i] == item) return;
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

CvmValue cvm_make_union2(CvmVM *vm, CvmValue x, CvmValue y) {
    CvmValue k_args = make_cstr(vm, "__args__");
    CvmValue *items = NULL;
    uint32_t n = 0, cap = 0;
    union_collect(vm, x, k_args, &items, &n, &cap);
    union_collect(vm, y, k_args, &items, &n, &cap);
    cvm_decref(vm, k_args);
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
    free(items);
    CvmValue k = make_cstr(vm, "__args__");
    cvm_setattr(vm, cvm_from_obj(u), k, cvm_from_obj(args_t));
    cvm_decref(vm, k);
    cvm_decref(vm, cvm_from_obj(args_t));
    CvmValue ko = make_cstr(vm, "__origin__");
    cvm_setattr(vm, cvm_from_obj(u), ko, cvm_from_obj(vm->type_union));
    cvm_decref(vm, ko);
    return cvm_from_obj(u);
}

static CvmValue generic_alias_or(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__or__() takes 1 argument");
        return CVM_UNBOUND;
    }
    return cvm_make_union2(vm, args[0], args[1]);
}

static CvmValue generic_alias_ror(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__ror__() takes 1 argument");
        return CVM_UNBOUND;
    }
    return cvm_make_union2(vm, args[1], args[0]);
}

static CvmValue union_get_args(CvmVM *vm, CvmValue v) {
    CvmValue k = make_cstr(vm, "__args__");
    CvmValue a = cvm_getattr(vm, v, k);
    cvm_decref(vm, k);
    return a;
}

static CvmValue union_m_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) return CVM_NOT_IMPL;
    CvmValue a = union_get_args(vm, args[0]);
    if (a == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return CVM_NOT_IMPL;
    }
    CvmValue b = union_get_args(vm, args[1]);
    if (b == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        cvm_decref(vm, a);
        return CVM_NOT_IMPL;
    }
    bool eq = false;
    if (cvm_is_obj(a) && cvm_is_obj(b) &&
        cvm_as_obj(a)->kind == CVM_OBJ_TUPLE && cvm_as_obj(b)->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *ta = (const CvmTuple *)cvm_as_obj(a);
        const CvmTuple *tb = (const CvmTuple *)cvm_as_obj(b);
        if (ta->len == tb->len) {
            eq = true;
            for (uint32_t i = 0; i < ta->len && eq; i++) {
                bool found = false;
                for (uint32_t j = 0; j < tb->len; j++) {
                    if (cvm_val_equal_vm(vm, ta->items[i], tb->items[j])) {
                        found = true;
                        break;
                    }
                }
                if (!found) eq = false;
            }
        }
    }
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    return eq ? CVM_TRUE : CVM_FALSE;
}

static CvmValue union_m_hash(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) return CVM_UNBOUND;
    CvmValue a = union_get_args(vm, args[0]);
    if (a == CVM_UNBOUND) return CVM_UNBOUND;
    uint64_t acc = 0;
    if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *ta = (const CvmTuple *)cvm_as_obj(a);
        for (uint32_t i = 0; i < ta->len; i++) {
            acc ^= (uint64_t)cvm_val_hash_vm(vm, ta->items[i]) + 0x9e3779b9ULL;
        }
        acc ^= (uint64_t)ta->len * 0x9e3779b9ULL;
    }
    cvm_decref(vm, a);
    return cvm_from_smi((int64_t)(int32_t)(uint32_t)acc);
}

static CvmValue union_arg_repr(CvmVM *vm, CvmValue v) {
    if (v == CVM_NONE) return cvm_string_new(vm, "None", 4);
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_TYPE) {
        CvmType *t = (CvmType *)cvm_as_obj(v);
        if (t == vm->type_none) return cvm_string_new(vm, "None", 4);
        CvmValue km = make_cstr(vm, "__module__");
        CvmValue mod = cvm_getattr(vm, v, km);
        cvm_decref(vm, km);
        CvmValue kq = make_cstr(vm, "__qualname__");
        CvmValue qn = cvm_getattr(vm, v, kq);
        cvm_decref(vm, kq);
        if (vm->exc_pending) cvm_clear_exception(vm);
        const char *mp = "builtins"; uint32_t ml = 8;
        char mt[8]; const char *mtp = NULL; uint32_t mtl = 0;
        if (mod != CVM_UNBOUND && cvm_str_view(mod, mt, &mtp, &mtl)) { mp = mtp; ml = mtl; }
        const char *qp = NULL; uint32_t ql = 0;
        char qt[8];
        if (qn != CVM_UNBOUND) {
            cvm_str_view(qn, qt, &qp, &ql);
        } else {
            cvm_str_view(t->name, qt, &qp, &ql);
        }
        bool builtin = (ml == 8 && memcmp(mp, "builtins", 8) == 0);
        size_t total = (builtin ? 0 : (size_t)ml + 1) + (size_t)ql;
        char buf[512];
        if (total >= sizeof(buf)) total = sizeof(buf) - 1;
        size_t off = 0;
        if (!builtin && off + (size_t)ml + 1 < sizeof(buf)) {
            memcpy(buf + off, mp, ml); off += ml; buf[off++] = '.';
        }
        if (off + ql >= sizeof(buf)) ql = (uint32_t)(sizeof(buf) - 1 - off);
        memcpy(buf + off, qp, ql); off += ql;
        if (mod != CVM_UNBOUND) cvm_decref(vm, mod);
        if (qn != CVM_UNBOUND) cvm_decref(vm, qn);
        return cvm_string_new(vm, buf, (uint32_t)off);
    }
    return cvm_val_to_repr(vm, v);
}

static CvmValue union_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) return CVM_UNBOUND;
    CvmValue a = union_get_args(vm, args[0]);
    if (a == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue acc = CVM_UNBOUND;
    if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *ta = (const CvmTuple *)cvm_as_obj(a);
        for (uint32_t i = 0; i < ta->len; i++) {
            CvmValue part = union_arg_repr(vm, ta->items[i]);
            if (part == CVM_UNBOUND) { cvm_decref(vm, a); if (acc != CVM_UNBOUND) cvm_decref(vm, acc); return CVM_UNBOUND; }
            if (acc == CVM_UNBOUND) {
                acc = part;
            } else {
                CvmValue sep = cvm_string_new(vm, " | ", 3);
                CvmValue mid = cvm_string_concat(vm, acc, sep);
                cvm_decref(vm, sep);
                cvm_decref(vm, acc);
                if (mid == CVM_UNBOUND) { cvm_decref(vm, part); cvm_decref(vm, a); return CVM_UNBOUND; }
                acc = cvm_string_concat(vm, mid, part);
                cvm_decref(vm, mid);
                cvm_decref(vm, part);
                if (acc == CVM_UNBOUND) { cvm_decref(vm, a); return CVM_UNBOUND; }
            }
        }
    }
    cvm_decref(vm, a);
    if (acc == CVM_UNBOUND) return cvm_string_new(vm, "", 0);
    return acc;
}

static bool tpl_is_str(CvmValue v) {
    return cvm_is_sstr(v) ||
           (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_STRING);
}

static bool tpl_is_interp(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v) || cvm_as_obj(v)->kind != CVM_OBJ_INSTANCE) return false;
    return cvm_type_is_subclass(((CvmInstance *)cvm_as_obj(v))->type, vm->type_interpolation);
}

CvmValue cvm_make_interpolation_obj(CvmVM *vm, CvmValue value, CvmValue expr, CvmValue conv, CvmValue spec) {
    CvmInstance *inst = cvm_instance_new(vm, vm->type_interpolation);
    CvmValue self = cvm_from_obj(inst);
    CvmValue vals[4] = { value, expr, conv, spec };
    const char *names[4] = { "value", "expression", "conversion", "format_spec" };
    for (int i = 0; i < 4; i++) {
        CvmValue k = make_cstr(vm, names[i]);
        cvm_setattr(vm, self, k, vals[i]);
        cvm_decref(vm, k);
    }
    return self;
}

static CvmValue make_template_from_arrays(CvmVM *vm, CvmValue *strs, uint32_t nstrs,
                                          CvmValue *interps, uint32_t ninterps) {
    CvmTuple *strs_t = cvm_tuple_new(vm, nstrs);
    for (uint32_t i = 0; i < nstrs; i++) {
        cvm_incref(strs[i]);
        strs_t->items[i] = strs[i];
    }
    CvmTuple *interps_t = cvm_tuple_new(vm, ninterps);
    for (uint32_t i = 0; i < ninterps; i++) {
        cvm_incref(interps[i]);
        interps_t->items[i] = interps[i];
    }
    CvmTuple *values_t = cvm_tuple_new(vm, ninterps);
    for (uint32_t i = 0; i < ninterps; i++) {
        CvmValue k = make_cstr(vm, "value");
        CvmValue v = cvm_getattr(vm, interps[i], k);
        cvm_decref(vm, k);
        if (v == CVM_UNBOUND) {
            cvm_clear_exception(vm);
            v = CVM_NONE;
            cvm_incref(v);
        }
        values_t->items[i] = v;
    }
    CvmInstance *inst = cvm_instance_new(vm, vm->type_template);
    CvmValue self = cvm_from_obj(inst);
    struct { const char *name; CvmValue v; } attrs[3] = {
        { "strings", cvm_from_obj(strs_t) },
        { "interpolations", cvm_from_obj(interps_t) },
        { "values", cvm_from_obj(values_t) },
    };
    for (int i = 0; i < 3; i++) {
        CvmValue k = make_cstr(vm, attrs[i].name);
        cvm_setattr(vm, self, k, attrs[i].v);
        cvm_decref(vm, k);
        cvm_decref(vm, attrs[i].v);
    }
    return self;
}

CvmValue cvm_make_template_parts(CvmVM *vm, const CvmValue *items, uint32_t ninterps) {
    uint32_t nstrs = ninterps + 1;
    CvmValue *strs = (CvmValue *)malloc((size_t)nstrs * sizeof(CvmValue));
    CvmValue *interps = (CvmValue *)malloc((size_t)(ninterps ? ninterps : 1) * sizeof(CvmValue));
    if (!strs || !interps) abort();
    for (uint32_t i = 0; i < nstrs; i++) strs[i] = items[i * 5];
    for (uint32_t i = 0; i < ninterps; i++) {
        const CvmValue *o = items + i * 5 + 1;
        interps[i] = cvm_make_interpolation_obj(vm, o[0], o[1], o[2], o[3]);
    }
    CvmValue res = make_template_from_arrays(vm, strs, nstrs, interps, ninterps);
    for (uint32_t i = 0; i < ninterps; i++) cvm_decref(vm, interps[i]);
    free(strs);
    free(interps);
    return res;
}

static CvmValue template_tp_call(CvmVM *vm, CvmValue callable,
                                 const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)callable;
    if (kw != NULL && kw->count != 0) {
        cvm_set_exception(vm, "TypeError", "Template() takes no keyword arguments");
        return CVM_UNBOUND;
    }
    CvmValue *strs = (CvmValue *)malloc((size_t)(argc + 1) * sizeof(CvmValue));
    CvmValue *interps = (CvmValue *)malloc((size_t)(argc ? argc : 1) * sizeof(CvmValue));
    if (!strs || !interps) abort();
    uint32_t nstrs = 0, ninterps = 0;
    CvmValue pending = CVM_UNBOUND;
    bool has_pending = false;
    for (uint32_t i = 0; i < argc; i++) {
        CvmValue arg = args[i];
        if (tpl_is_interp(vm, arg)) {
            if (has_pending) {
                strs[nstrs++] = pending;
                has_pending = false;
                pending = CVM_UNBOUND;
            } else {
                strs[nstrs++] = cvm_string_new(vm, "", 0);
            }
            interps[ninterps++] = arg;
            continue;
        }
        if (!tpl_is_str(arg)) {
            if (has_pending) cvm_decref(vm, pending);
            for (uint32_t j = 0; j < nstrs; j++) cvm_decref(vm, strs[j]);
            free(strs);
            free(interps);
            cvm_set_exception(vm, "TypeError", "Template() arguments must be str or Interpolation");
            return CVM_UNBOUND;
        }
        if (has_pending) {
            CvmValue np = cvm_string_concat(vm, pending, arg);
            cvm_decref(vm, pending);
            pending = np;
        } else {
            pending = arg;
            cvm_incref(pending);
            has_pending = true;
        }
    }
    if (has_pending) {
        strs[nstrs++] = pending;
    } else {
        strs[nstrs++] = cvm_string_new(vm, "", 0);
    }
    CvmValue res = make_template_from_arrays(vm, strs, nstrs, interps, ninterps);
    for (uint32_t j = 0; j < nstrs; j++) cvm_decref(vm, strs[j]);
    free(strs);
    free(interps);
    return res;
}

static CvmValue interpolation_tp_call(CvmVM *vm, CvmValue callable,
                                      const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)callable;
    CvmValue value = CVM_UNBOUND;
    CvmValue expr = cvm_string_new(vm, "", 0);
    CvmValue conv = CVM_NONE;
    CvmValue spec = cvm_string_new(vm, "", 0);
    bool expr_owned = true, spec_owned = true;
    const char *err = NULL;
    const char *err_kind = "TypeError";
    if (argc > 4) err = "Interpolation() takes at most 4 positional arguments";
    if (!err && argc > 0) value = args[0];
    if (!err && argc > 1) { expr = args[1]; expr_owned = false; }
    if (!err && argc > 2) conv = args[2];
    if (!err && argc > 3) { spec = args[3]; spec_owned = false; }
    if (!err && kw != NULL && kw->count != 0) {
        uint32_t n = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < n && !err; i++) {
            CvmValue kk = CVM_UNBOUND, vv = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kw, i, &kk, &vv)) continue;
            char tmp[16];
            const char *p = NULL;
            uint32_t l = 0;
            if (!cvm_str_view(kk, tmp, &p, &l) || l >= sizeof(tmp)) {
                err = "Interpolation() got an unexpected keyword argument";
                break;
            }
            (void)tmp;
            if (l == 5 && memcmp(p, "value", 5) == 0) value = vv;
            else if (l == 10 && memcmp(p, "expression", 10) == 0) { expr = vv; expr_owned = false; }
            else if (l == 10 && memcmp(p, "conversion", 10) == 0) conv = vv;
            else if (l == 11 && memcmp(p, "format_spec", 11) == 0) { spec = vv; spec_owned = false; }
            else err = "Interpolation() got an unexpected keyword argument";
        }
    }
    if (!err && value == CVM_UNBOUND) err = "Interpolation() missing required argument: 'value'";
    if (!err && !tpl_is_str(expr)) err = "Interpolation() argument 'expression' must be str";
    if (!err && !tpl_is_str(spec)) err = "Interpolation() argument 'format_spec' must be str";
    if (!err && conv != CVM_NONE) {
        char tmp[8];
        const char *p = NULL;
        uint32_t l = 0;
        if (!tpl_is_str(conv)) {
            err = "Interpolation() argument 'conversion' must be str or None";
        } else if (!cvm_str_view(conv, tmp, &p, &l) || l != 1 ||
                   (p[0] != 's' && p[0] != 'r' && p[0] != 'a')) {
            err = "Interpolation() conversion must be None, 's', 'r', or 'a'";
            err_kind = "ValueError";
        }
    }
    CvmValue res;
    if (err) {
        cvm_set_exception(vm, err_kind, err);
        res = CVM_UNBOUND;
    } else {
        res = cvm_make_interpolation_obj(vm, value, expr, conv, spec);
    }
    if (expr_owned) cvm_decref(vm, expr);
    if (spec_owned) cvm_decref(vm, spec);
    return res;
}

static CvmValue tpl_append_repr(CvmVM *vm, CvmValue res, CvmValue val) {
    CvmValue rv = cvm_val_to_repr(vm, val);
    if (rv == CVM_UNBOUND) {
        cvm_decref(vm, res);
        return CVM_UNBOUND;
    }
    CvmValue nr = cvm_string_concat(vm, res, rv);
    cvm_decref(vm, res);
    cvm_decref(vm, rv);
    return nr;
}

static CvmValue tpl_append_lit(CvmVM *vm, CvmValue res, const char *s, uint32_t l) {
    CvmValue lit = cvm_string_new(vm, s, l);
    CvmValue nr = cvm_string_concat(vm, res, lit);
    cvm_decref(vm, res);
    cvm_decref(vm, lit);
    return nr;
}

static CvmValue interpolation_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return cvm_string_new(vm, "Interpolation()", 15);
    const char *names[4] = { "value", "expression", "conversion", "format_spec" };
    CvmValue res = cvm_string_new(vm, "Interpolation(", 14);
    for (int i = 0; i < 4; i++) {
        CvmValue k = make_cstr(vm, names[i]);
        CvmValue av = cvm_getattr(vm, args[0], k);
        cvm_decref(vm, k);
        if (av == CVM_UNBOUND) {
            cvm_clear_exception(vm);
            av = CVM_NONE;
            cvm_incref(av);
        }
        if (i > 0) res = tpl_append_lit(vm, res, ", ", 2);
        res = tpl_append_repr(vm, res, av);
        cvm_decref(vm, av);
        if (res == CVM_UNBOUND) return res;
    }
    return tpl_append_lit(vm, res, ")", 1);
}

static CvmValue template_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return cvm_string_new(vm, "Template()", 10);
    const char *names[2] = { "strings", "interpolations" };
    CvmValue res = cvm_string_new(vm, "Template(strings=", 17);
    for (int i = 0; i < 2; i++) {
        if (i > 0) res = tpl_append_lit(vm, res, ", interpolations=", 17);
        CvmValue k = make_cstr(vm, names[i]);
        CvmValue av = cvm_getattr(vm, args[0], k);
        cvm_decref(vm, k);
        if (av == CVM_UNBOUND) {
            cvm_clear_exception(vm);
            av = CVM_NONE;
            cvm_incref(av);
        }
        res = tpl_append_repr(vm, res, av);
        cvm_decref(vm, av);
        if (res == CVM_UNBOUND) return res;
    }
    return tpl_append_lit(vm, res, ")", 1);
}

static CvmValue template_m_iter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    CvmValue ks = make_cstr(vm, "strings");
    CvmValue strs = cvm_getattr(vm, args[0], ks);
    cvm_decref(vm, ks);
    CvmValue ki = make_cstr(vm, "interpolations");
    CvmValue interps = cvm_getattr(vm, args[0], ki);
    cvm_decref(vm, ki);
    CvmTuple *st = (strs != CVM_UNBOUND && cvm_is_obj(strs) && cvm_as_obj(strs)->kind == CVM_OBJ_TUPLE)
                       ? (CvmTuple *)cvm_as_obj(strs) : NULL;
    CvmTuple *it = (interps != CVM_UNBOUND && cvm_is_obj(interps) && cvm_as_obj(interps)->kind == CVM_OBJ_TUPLE)
                       ? (CvmTuple *)cvm_as_obj(interps) : NULL;
    uint32_t ns = st ? st->len : 0;
    uint32_t ni = it ? it->len : 0;
    uint32_t cap = ns + ni;
    CvmValue *parts = (CvmValue *)malloc((size_t)(cap ? cap : 1) * sizeof(CvmValue));
    if (!parts) abort();
    uint32_t np = 0;
    for (uint32_t i = 0; i < ni; i++) {
        if (i < ns) {
            char tmp[8];
            const char *p = NULL;
            uint32_t l = 0;
            if (cvm_str_view(st->items[i], tmp, &p, &l) && l > 0) parts[np++] = st->items[i];
        }
        parts[np++] = it->items[i];
    }
    if (ns > ni) {
        char tmp[8];
        const char *p = NULL;
        uint32_t l = 0;
        if (cvm_str_view(st->items[ns - 1], tmp, &p, &l) && l > 0) parts[np++] = st->items[ns - 1];
    }
    CvmTuple *tup = cvm_tuple_new(vm, np);
    for (uint32_t i = 0; i < np; i++) {
        cvm_incref(parts[i]);
        tup->items[i] = parts[i];
    }
    free(parts);
    CvmValue res = cvm_get_iter(vm, cvm_from_obj(tup));
    cvm_decref(vm, cvm_from_obj(tup));
    if (strs != CVM_UNBOUND) cvm_decref(vm, strs);
    if (interps != CVM_UNBOUND) cvm_decref(vm, interps);
    return res;
}

static CvmValue generic_alias_mro_entries(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    CvmValue k = make_cstr(vm, "__origin__");
    CvmValue orig = cvm_getattr(vm, args[0], k);
    cvm_decref(vm, k);
    if (orig == CVM_UNBOUND) return CVM_UNBOUND;
    CvmTuple *t = cvm_tuple_new(vm, 1);
    t->items[0] = orig;
    return cvm_from_obj(t);
}

static CvmValue generic_alias_tp_call(CvmVM *vm, CvmValue callable,
                                      const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)callable; (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "GenericAlias() takes exactly 2 arguments");
        return CVM_UNBOUND;
    }
    return cvm_make_generic_alias(vm, args[0], args[1]);
}

__attribute__((noinline))
static CvmValue typing_call_generic_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc) {
    (void)argc;
    if (vm->modules == NULL) return CVM_UNBOUND;
    {
        CvmValue kp = make_cstr(vm, "__parameters__");
        CvmValue pv = cvm_getattr(vm, args[0], kp);
        cvm_decref(vm, kp);
        if (pv == CVM_UNBOUND) {
            if (vm->exc_pending) cvm_clear_exception(vm);
            return CVM_UNBOUND;
        }
        cvm_decref(vm, pv);
    }
    CvmValue kty = make_cstr(vm, "typing");
    CvmValue tymod = CVM_UNBOUND;
    if (!cvm_dict_get(vm->modules, kty, &tymod)) {
        cvm_decref(vm, kty);
        return CVM_UNBOUND;
    }
    cvm_decref(vm, kty);
    if (!cvm_is_obj(tymod) || cvm_as_obj(tymod)->kind != CVM_OBJ_MODULE) return CVM_UNBOUND;
    CvmValue kfn = make_cstr(vm, "_generic_class_getitem");
    CvmValue fn = CVM_UNBOUND;
    bool got = cvm_dict_get(((CvmModule *)cvm_as_obj(tymod))->dict, kfn, &fn);
    cvm_decref(vm, kfn);
    if (!got) return CVM_UNBOUND;
    return cvm_call_value(vm, fn, args, 2, NULL);
}

CVM_COLD_HELPER CvmValue cvm_typing_generic_getitem(CvmVM *vm, CvmValue cls, CvmValue key) {
    CvmValue args[2] = { cls, key };
    return typing_call_generic_getitem(vm, args, 2);
}

__attribute__((noinline))
static CvmValue typing_prepare_generic_args(CvmVM *vm, CvmValue cls, CvmValue item, bool *owned_out) {
    *owned_out = false;
    CvmValue kp = make_cstr(vm, "__parameters__");
    CvmValue params = cvm_getattr(vm, cls, kp);
    cvm_decref(vm, kp);
    if (params == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return item;
    }
    if (!cvm_is_obj(params) || cvm_as_obj(params)->kind != CVM_OBJ_TUPLE) {
        cvm_decref(vm, params);
        return item;
    }
    CvmTuple *pt = (CvmTuple *)cvm_as_obj(params);
    uint32_t nparams = pt->len;
    bool item_tuple = cvm_is_obj(item) && cvm_as_obj(item)->kind == CVM_OBJ_TUPLE;
    uint32_t ngiven = item_tuple ? ((const CvmTuple *)cvm_as_obj(item))->len : 1U;
    if (nparams <= ngiven) {
        cvm_decref(vm, params);
        return item;
    }
    CvmValue *out_items = (CvmValue *)malloc((size_t)nparams * sizeof(CvmValue));
    if (out_items == NULL) abort();
    uint32_t outn = 0;
    if (item_tuple) {
        CvmTuple *it = (CvmTuple *)cvm_as_obj(item);
        for (uint32_t i = 0; i < it->len; i++) {
            cvm_incref(it->items[i]);
            out_items[outn++] = it->items[i];
        }
    } else {
        cvm_incref(item);
        out_items[outn++] = item;
    }
    for (uint32_t i = outn; i < nparams; i++) {
        CvmValue param = pt->items[i];
        CvmValue kh = make_cstr(vm, "has_default");
        CvmValue hf = cvm_getattr(vm, param, kh);
        cvm_decref(vm, kh);
        bool has = false;
        if (hf != CVM_UNBOUND) {
            CvmValue hr = cvm_call_value(vm, hf, NULL, 0, NULL);
            cvm_decref(vm, hf);
            if (hr == CVM_UNBOUND) {
                for (uint32_t j = 0; j < outn; j++) cvm_decref(vm, out_items[j]);
                free(out_items);
                cvm_decref(vm, params);
                return CVM_UNBOUND;
            }
            has = cvm_val_truthy(hr);
            cvm_decref(vm, hr);
        } else if (vm->exc_pending) {
            cvm_clear_exception(vm);
        }
        if (!has) break;
        CvmValue kd = make_cstr(vm, "__default__");
        CvmValue dv = cvm_getattr(vm, param, kd);
        cvm_decref(vm, kd);
        if (dv == CVM_UNBOUND) {
            if (vm->exc_pending) cvm_clear_exception(vm);
            break;
        }
        out_items[outn++] = dv;
    }
    cvm_decref(vm, params);
    if (outn == ngiven) {
        for (uint32_t j = 0; j < outn; j++) cvm_decref(vm, out_items[j]);
        free(out_items);
        return item;
    }
    CvmTuple *t = cvm_tuple_new(vm, outn);
    for (uint32_t j = 0; j < outn; j++) t->items[j] = out_items[j];
    free(out_items);
    *owned_out = true;
    return cvm_from_obj(t);
}

static CvmValue builtin_generic_class_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) {
        if (argc == 1) { cvm_incref(args[0]); return args[0]; }
        return CVM_NONE;
    }
    bool owned = false;
    CvmValue prepared = typing_prepare_generic_args(vm, args[0], args[1], &owned);
    if (prepared == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue call_args[2] = { args[0], prepared };
    CvmValue r = typing_call_generic_getitem(vm, call_args, 2);
    if (owned) cvm_decref(vm, prepared);
    if (r != CVM_UNBOUND) return r;
    if (vm->exc_pending) return CVM_UNBOUND;
    return cvm_make_generic_alias(vm, args[0], args[1]);
}

static void reg_class_getitem(CvmVM *vm, CvmType *tp) {
    CvmValue k = make_cstr(vm, "__class_getitem__");
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, builtin_generic_class_getitem, k);
    CvmClassMethod *cm = cvm_classmethod_new(vm, cvm_from_obj(bf));
    cvm_dict_set(vm, tp->dict, k, cvm_from_obj(cm));
    cvm_decref(vm, cvm_from_obj(cm));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, k);
}

static CvmValue builtin_val_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    CvmValue v = args[0];
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(v))->base_val;
        if (bv != CVM_UNBOUND) {
            v = bv;
        } else {
            const CvmType *t = ((const CvmInstance *)cvm_as_obj(v))->type;
            char ttmp[8]; const char *tp = "object"; uint32_t tl = 6;
            if (t != NULL) cvm_str_view(t->name, ttmp, &tp, &tl);
            char buf[160];
            int n = snprintf(buf, sizeof(buf), "<%.*s object>", (int)(tl < 120 ? tl : 120), tp);
            return cvm_string_new(vm, buf, (uint32_t)(n > 0 ? n : 0));
        }
    }
    return cvm_val_to_repr(vm, v);
}

static CvmValue builtin_val_str(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    CvmValue v = args[0];
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(v))->base_val;
        if (bv != CVM_UNBOUND) {
            v = bv;
        } else {
            const CvmType *t = ((const CvmInstance *)cvm_as_obj(v))->type;
            char ttmp[8]; const char *tp = "object"; uint32_t tl = 6;
            if (t != NULL) cvm_str_view(t->name, ttmp, &tp, &tl);
            char buf[160];
            int n = snprintf(buf, sizeof(buf), "<%.*s object>", (int)(tl < 120 ? tl : 120), tp);
            return cvm_string_new(vm, buf, (uint32_t)(n > 0 ? n : 0));
        }
    }
    return cvm_val_to_str(vm, v);
}

static CvmValue builtin_val_iter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) return CVM_UNBOUND;
    CvmValue v = args[0];
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(v))->base_val;
        if (bv != CVM_UNBOUND) v = bv;
    }
    return cvm_get_iter(vm, v);
}

static CvmValue builtin_val_len(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) return CVM_UNBOUND;
    CvmValue v = args[0];
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(v))->base_val;
        if (bv != CVM_UNBOUND) v = bv;
    }
    int64_t n = cvm_val_len(vm, v);
    if (n < 0) return CVM_UNBOUND;
    return cvm_from_smi(n);
}

static CvmValue baseexc_m_reduce(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || !cvm_is_obj(args[0])) return CVM_UNBOUND;
    CvmValue self = args[0];
    uint8_t kind = cvm_as_obj(self)->kind;
    CvmValue typev = CVM_UNBOUND;
    CvmValue argsv = CVM_UNBOUND;
    CvmValue state = CVM_NONE;
    if (kind == CVM_OBJ_EXC) {
        CvmException *exc = (CvmException *)cvm_as_obj(self);
        if (exc->exc_type == NULL) return CVM_UNBOUND;
        typev = cvm_from_obj(exc->exc_type);
        cvm_incref(typev);
        if (exc->args != NULL) {
            argsv = cvm_from_obj(exc->args);
            cvm_incref(argsv);
        } else {
            argsv = cvm_from_obj(cvm_tuple_new(vm, 0));
        }
        if (exc->dict != NULL && cvm_dict_nentries(exc->dict) > 0) {
            state = cvm_from_obj(cvm_dict_copy(vm, exc->dict));
        }
    } else if (kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(self);
        CvmType *tp = inst->type;
        if (tp == NULL) return CVM_UNBOUND;
        typev = cvm_from_obj(tp);
        cvm_incref(typev);
        CvmValue kargs = cvm_string_new(vm, "args", 4);
        CvmValue av = CVM_UNBOUND;
        bool has_args = cvm_instance_get_slot(inst, kargs, &av, NULL);
        cvm_decref(vm, kargs);
        if (has_args && cvm_is_obj(av) && cvm_as_obj(av)->kind == CVM_OBJ_TUPLE) {
            argsv = av;
            cvm_incref(argsv);
        } else {
            argsv = cvm_from_obj(cvm_tuple_new(vm, 0));
        }
        CvmDict *userd = cvm_exc_instance_user_dict(vm, inst);
        if (userd != NULL && cvm_dict_nentries(userd) > 0) {
            state = cvm_from_obj(userd);
        } else if (userd != NULL) {
            cvm_decref(vm, cvm_from_obj(userd));
        }
    } else {
        return CVM_UNBOUND;
    }
    bool has_state = state != CVM_NONE;
    CvmTuple *out = cvm_tuple_new(vm, has_state ? 3U : 2U);
    out->items[0] = typev;
    out->items[1] = argsv;
    if (has_state) out->items[2] = state;
    return cvm_from_obj(out);
}

/* BaseException.__init__: self.args = args (CPython semantics; the
 * type_call machinery pre-sets args from constructor arguments, and a
 * subclass __init__ calling super().__init__(formatted) must replace it). */
static CvmValue baseexc_m_init(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    CvmValue self = args[0];
    CvmTuple *t = cvm_tuple_new(vm, (argc - 1));
    for (uint32_t i = 1; i < argc; i++) {
        cvm_incref(args[i]);
        t->items[i - 1] = args[i];
    }
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_EXC) {
        CvmException *ce = (CvmException *)cvm_as_obj(self);
        if (ce->args != NULL) cvm_decref(vm, cvm_from_obj(ce->args));
        ce->args = t;
    } else if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_INSTANCE) {
        CvmValue k = cvm_string_new(vm, "args", 4);
        cvm_setattr(vm, self, k, cvm_from_obj((void *)t));
        cvm_decref(vm, k);
        cvm_clear_exception(vm);
    }
    cvm_decref(vm, cvm_from_obj((void *)t));
    return CVM_NONE;
}

/* BaseException.__str__/__repr__ for heap (Python-defined) exception
 * subclasses, whose instances are CVM_OBJ_INSTANCE rather than
 * CVM_OBJ_EXC and would otherwise fall through to object.__str__. */
static CvmValue baseexc_m_str(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return cvm_string_new(vm, "", 0);
    CvmValue k = cvm_string_new(vm, "args", 4);
    CvmValue av = cvm_getattr(vm, args[0], k);
    cvm_decref(vm, k);
    if (av == CVM_UNBOUND) {
        cvm_clear_exception(vm);
        return cvm_string_new(vm, "", 0);
    }
    if (!cvm_is_obj(av) || cvm_as_obj(av)->kind != CVM_OBJ_TUPLE) {
        CvmValue r = cvm_val_to_str(vm, av);
        cvm_decref(vm, av);
        return r;
    }
    CvmTuple *t = (CvmTuple *)cvm_as_obj(av);
    if (t->len == 0) {
        cvm_decref(vm, av);
        return cvm_string_new(vm, "", 0);
    }
    if (t->len == 1) {
        /* KeyError.__str__ is repr(args[0]) for a single argument. */
        CvmType *et = cvm_val_type(vm, args[0]);
        bool is_key_error = et != NULL && vm->type_key_error != NULL &&
                            cvm_type_is_subclass(et, vm->type_key_error);
        CvmValue r = is_key_error ? cvm_val_to_repr(vm, t->items[0])
                                  : cvm_val_to_str(vm, t->items[0]);
        cvm_decref(vm, av);
        return r;
    }
    CvmValue r = cvm_val_to_repr(vm, av);
    cvm_decref(vm, av);
    return r;
}

static CvmValue oserror_m_init(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) return CVM_NONE;
    if (!cvm_oserror_apply_args(vm, args[0], args + 1, argc - 1, kw)) return CVM_UNBOUND;
    return CVM_NONE;
}

static CvmValue oserror_m_str(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return cvm_string_new(vm, "", 0);
    return cvm_oserror_format_str(vm, args[0]);
}

static CvmValue baseexc_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return cvm_string_new(vm, "BaseException()", 15);
    CvmType *t = cvm_val_type(vm, args[0]);
    char tmp[8];
    const char *p = "BaseException";
    uint32_t l = 13;
    if (t != NULL) cvm_str_view(t->name, tmp, &p, &l);
    CvmValue res = cvm_string_new(vm, p, l);
    CvmValue lp = cvm_string_new(vm, "(", 1);
    CvmValue nr = cvm_string_concat(vm, res, lp);
    cvm_decref(vm, res);
    cvm_decref(vm, lp);
    res = nr;
    CvmValue k = cvm_string_new(vm, "args", 4);
    CvmValue av = cvm_getattr(vm, args[0], k);
    cvm_decref(vm, k);
    if (av != CVM_UNBOUND && cvm_is_obj(av) && cvm_as_obj(av)->kind == CVM_OBJ_TUPLE) {
        CvmTuple *tup = (CvmTuple *)cvm_as_obj(av);
        for (uint32_t i = 0; i < tup->len; i++) {
            if (i > 0) {
                CvmValue comma = cvm_string_new(vm, ", ", 2);
                CvmValue nr2 = cvm_string_concat(vm, res, comma);
                cvm_decref(vm, res);
                cvm_decref(vm, comma);
                res = nr2;
            }
            CvmValue rv = cvm_val_to_repr(vm, tup->items[i]);
            CvmValue nr2 = cvm_string_concat(vm, res, rv);
            cvm_decref(vm, res);
            cvm_decref(vm, rv);
            res = nr2;
            if (res == CVM_UNBOUND) break;
        }
    } else {
        cvm_clear_exception(vm);
    }
    if (av != CVM_UNBOUND) cvm_decref(vm, av);
    if (res == CVM_UNBOUND) return res;
    CvmValue rp = cvm_string_new(vm, ")", 1);
    CvmValue nr3 = cvm_string_concat(vm, res, rp);
    cvm_decref(vm, res);
    cvm_decref(vm, rp);
    return nr3;
}

static CvmValue ctor_module(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls;
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "module() missing required argument 'name' (pos 1)");
        return CVM_UNBOUND;
    }
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "module() takes at most 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue name = args[0];
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (!cvm_str_view(name, tmp, &p, &l)) {
        cvm_set_exception(vm, "TypeError", "module() argument 'name' must be str, not int");
        return CVM_UNBOUND;
    }
    CvmModule *m = cvm_module_new(vm, name);
    CvmValue kn = make_cstr(vm, "__name__");
    cvm_dict_set(vm, m->dict, kn, name);
    cvm_decref(vm, kn);
    CvmValue kd = make_cstr(vm, "__doc__");
    cvm_dict_set(vm, m->dict, kd, (argc > 1) ? args[1] : CVM_NONE);
    cvm_decref(vm, kd);
    const char *null_keys[] = { "__loader__", "__package__", "__spec__" };
    for (size_t i = 0; i < 3; i++) {
        CvmValue kk = make_cstr(vm, null_keys[i]);
        cvm_dict_set(vm, m->dict, kk, CVM_NONE);
        cvm_decref(vm, kk);
    }
    return cvm_from_obj(m);
}

/* module.__init__: seed the CPython module dict defaults on the instance.
 * Direct ModuleType(name) goes through ctor_module above, but subclasses
 * (e.g. jinja2's _TemplateModule(ModuleType)) create plain instances whose
 * __init__ resolves here through the MRO. */
static CvmValue module_m_init(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "module() missing required argument 'name' (pos 1)");
        return CVM_UNBOUND;
    }
    if (argc > 3) {
        cvm_set_exception(vm, "TypeError", "module() takes at most 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue self = args[0];
    CvmValue name = args[1];
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (!cvm_str_view(name, tmp, &p, &l)) {
        cvm_set_exception(vm, "TypeError", "module() argument 'name' must be str, not int");
        return CVM_UNBOUND;
    }
    CvmDict *md = NULL;
    if (cvm_is_obj(self)) {
        CvmObjHeader *h = cvm_as_obj(self);
        if (h->kind == CVM_OBJ_MODULE) {
            md = ((CvmModule *)h)->dict;
        } else if (h->kind == CVM_OBJ_INSTANCE) {
            CvmInstance *inst = (CvmInstance *)h;
            if (inst->dict == NULL) inst->dict = cvm_dict_new(vm, 8);
            md = inst->dict;
        }
    }
    const char *seed_keys[] = { "__name__", "__doc__", "__package__", "__loader__", "__spec__" };
    for (size_t i = 0; i < 5; i++) {
        CvmValue kk = make_cstr(vm, seed_keys[i]);
        CvmValue vv = CVM_NONE;
        if (i == 0) vv = name;
        else if (i == 1 && argc > 2) vv = args[2];
        if (md != NULL) {
            cvm_dict_set(vm, md, kk, vv);
        } else {
            cvm_setattr(vm, self, kk, vv);
        }
        cvm_decref(vm, kk);
        if (vm->exc_pending) return CVM_UNBOUND;
    }
    return CVM_NONE;
}

/* --- Native weak references -------------------------------------------
 * Live objects chain on vm->weakref_head. The referent is borrowed, so a
 * referent can deallocate while references exist; cvm_weakrefs_fire_for
 * (called from dealloc paths) marks them dead and fires callbacks. */
static void reg_obj_meth(CvmVM *vm, CvmType *tp, const char *name, CvmNativeFn fn);
static void reg_type_new(CvmVM *vm, CvmType *tp, CvmNativeFn fn);

static CvmValue weakref_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_WEAKREF) {
        return cvm_string_new(vm, "<weakref>", 9);
    }
    CvmWeakRef *wr = (CvmWeakRef *)cvm_as_obj(args[0]);
    char buf[96];
    if (wr->is_proxy) {
        if (wr->referent == CVM_UNBOUND) {
            snprintf(buf, sizeof(buf), "<weakproxy at %p (dead)>", (void *)wr);
        } else {
            snprintf(buf, sizeof(buf), "<weakproxy at %p; to %p>", (void *)wr, (void *)cvm_as_obj(wr->referent));
        }
    } else if (wr->referent == CVM_UNBOUND) {
        snprintf(buf, sizeof(buf), "<weakref at %p; dead>", (void *)wr);
    } else {
        snprintf(buf, sizeof(buf), "<weakref at %p>", (void *)wr);
    }
    return cvm_string_new(vm, buf, (uint32_t)strlen(buf));
}

static CvmValue weakref_m_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) return CVM_NOT_IMPL;
    return cvm_weakref_equal_vm(vm, args[0], args[1]) ? CVM_TRUE : CVM_FALSE;
}

static CvmValue weakref_m_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) return CVM_NOT_IMPL;
    return cvm_weakref_equal_vm(vm, args[0], args[1]) ? CVM_FALSE : CVM_TRUE;
}

static CvmValue weakref_m_hash(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_WEAKREF) {
        return cvm_from_smi(0);
    }
    uint32_t h = 0;
    if (cvm_weakref_hash_vm(vm, args[0], &h)) {
        return cvm_int_from_i64(vm, (int64_t)h);
    }
    return cvm_from_smi(0);
}

static CvmValue weakref_builtin_call(CvmVM *vm, bool is_proxy, CvmType *cls,
                                     const CvmValue *args, uint32_t argc, CvmDict *kw);

static CvmValue weakref_ref_tp_call(CvmVM *vm, CvmValue callable,
                                    const CvmValue *args, uint32_t argc, CvmDict *kw) {
    CvmType *cls = NULL;
    if (cvm_is_obj(callable) && cvm_as_obj(callable)->kind == CVM_OBJ_TYPE) {
        cls = (CvmType *)cvm_as_obj(callable);
    }
    return weakref_builtin_call(vm, false, cls, args, argc, kw);
}

static CvmValue weakref_ref_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "ReferenceType.__new__(X): X is not a type object");
        return CVM_UNBOUND;
    }
    CvmType *cls = (CvmType *)cvm_as_obj(args[0]);
    if (cls != vm->type_weakref_ref && !cvm_type_is_subclass(cls, vm->type_weakref_ref)) {
        cvm_set_exception(vm, "TypeError", "ReferenceType.__new__(X): X is not a subtype of ReferenceType");
        return CVM_UNBOUND;
    }
    return weakref_builtin_call(vm, false, cls, args + 1, argc - 1, kw);
}

static void weakref_ensure_types(CvmVM *vm) {
    if (vm->type_weakref_ref == NULL) {
        vm->type_weakref_ref = make_builtin_type(vm, "ReferenceType", vm->type_object, CVM_TPFLAG_BASETYPE);
        vm->type_weakref_ref->tp_call = weakref_ref_tp_call;
        CvmValue km = make_cstr(vm, "__module__");
        CvmValue kv = cvm_string_new(vm, "weakref", 7);
        cvm_dict_set(vm, vm->type_weakref_ref->dict, km, kv);
        cvm_decref(vm, km);
        cvm_decref(vm, kv);
        reg_obj_meth(vm, vm->type_weakref_ref, "__repr__", weakref_m_repr);
        reg_obj_meth(vm, vm->type_weakref_ref, "__eq__", weakref_m_eq);
        reg_obj_meth(vm, vm->type_weakref_ref, "__ne__", weakref_m_ne);
        reg_obj_meth(vm, vm->type_weakref_ref, "__hash__", weakref_m_hash);
        reg_type_new(vm, vm->type_weakref_ref, weakref_ref_new);
        reg_class_getitem(vm, vm->type_weakref_ref);
        cvm_type_modified(vm, vm->type_weakref_ref);
    }
    if (vm->type_weakref_proxy == NULL) {
        vm->type_weakref_proxy = make_builtin_type(vm, "ProxyType", vm->type_object, CVM_TPFLAG_BASETYPE);
        CvmValue km = make_cstr(vm, "__module__");
        CvmValue kv = cvm_string_new(vm, "weakref", 7);
        cvm_dict_set(vm, vm->type_weakref_proxy->dict, km, kv);
        cvm_decref(vm, km);
        cvm_decref(vm, kv);
        reg_obj_meth(vm, vm->type_weakref_proxy, "__repr__", weakref_m_repr);
        reg_obj_meth(vm, vm->type_weakref_proxy, "__eq__", weakref_m_eq);
        reg_obj_meth(vm, vm->type_weakref_proxy, "__ne__", weakref_m_ne);
        reg_obj_meth(vm, vm->type_weakref_proxy, "__hash__", weakref_m_hash);
        cvm_type_modified(vm, vm->type_weakref_proxy);
    }
}

static uint32_t weakref_ptr_hash(const void *p) {
    uint64_t x = (uint64_t)(uintptr_t)p;
    x ^= x >> 33;
    x *= 0xff51afd7ed558ccdULL;
    x ^= x >> 33;
    return (uint32_t)x;
}

static void weakref_buckets_grow(CvmVM *vm) {
    uint32_t newcap = (vm->weak_bucket_count > 0) ? vm->weak_bucket_count * 2U : 16U;
    CvmWeakRef **nb = (CvmWeakRef **)malloc((size_t)newcap * sizeof(CvmWeakRef *));
    if (nb == NULL) abort();
    memset(nb, 0, (size_t)newcap * sizeof(CvmWeakRef *));
    for (CvmWeakRef *wr = vm->weakref_head; wr != NULL; wr = wr->next) {
        wr->bucket_next = NULL;
        if (wr->referent == CVM_UNBOUND || !cvm_is_obj(wr->referent)) continue;
        uint32_t idx = weakref_ptr_hash((const void *)cvm_as_obj(wr->referent)) & (newcap - 1U);
        wr->bucket_next = nb[idx];
        nb[idx] = wr;
    }
    free(vm->weak_buckets);
    vm->weak_buckets = nb;
    vm->weak_bucket_count = newcap;
}

CvmWeakRef *cvm_weakref_new(CvmVM *vm, CvmValue referent, CvmValue callback, bool is_proxy,
                            CvmType *sub_type) {
    weakref_ensure_types(vm);
    size_t total = sizeof(CvmGCHead) + sizeof(CvmWeakRef);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmWeakRef *wr = (CvmWeakRef *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&wr->hdr, CVM_OBJ_WEAKREF, 0, cls, 0);
    wr->referent = referent; /* borrowed: never incref'd */
    wr->callback = (callback == CVM_UNBOUND) ? CVM_NONE : callback;
    if (wr->callback != CVM_NONE) cvm_incref(wr->callback);
    wr->sub_type = sub_type;
    wr->sub_dict = NULL;
    if (wr->sub_type != NULL) cvm_incref(cvm_from_obj(wr->sub_type));
    wr->hash = cvm_val_hash_vm(vm, referent);
    if (vm->exc_pending) cvm_clear_exception(vm);
    wr->is_proxy = is_proxy ? 1 : 0;
    if (vm->weak_bucket_count == 0 || (vm->weak_live + 1U) > vm->weak_bucket_count) {
        weakref_buckets_grow(vm);
    }
    uint32_t idx = weakref_ptr_hash((const void *)cvm_as_obj(referent)) & (vm->weak_bucket_count - 1U);
    wr->bucket_next = vm->weak_buckets[idx];
    vm->weak_buckets[idx] = wr;
    wr->prev = NULL;
    wr->next = vm->weakref_head;
    if (vm->weakref_head != NULL) vm->weakref_head->prev = wr;
    vm->weakref_head = wr;
    vm->weak_live++;
    cvm_gc_track(vm, &wr->hdr);
    return wr;
}

void cvm_weakref_dealloc(CvmVM *vm, CvmWeakRef *wr) {
    if (wr->prev != NULL) {
        wr->prev->next = wr->next;
    } else if (vm->weakref_head == wr) {
        vm->weakref_head = wr->next;
    }
    if (wr->next != NULL) wr->next->prev = wr->prev;
    wr->prev = NULL;
    wr->next = NULL;
    if (wr->referent != CVM_UNBOUND && cvm_is_obj(wr->referent) &&
        vm->weak_buckets != NULL && vm->weak_bucket_count > 0) {
        uint32_t idx = weakref_ptr_hash((const void *)cvm_as_obj(wr->referent)) & (vm->weak_bucket_count - 1U);
        CvmWeakRef **pp = &vm->weak_buckets[idx];
        while (*pp != NULL) {
            if (*pp == wr) {
                *pp = wr->bucket_next;
                break;
            }
            pp = &(*pp)->bucket_next;
        }
    }
    wr->bucket_next = NULL;
    if (vm->weak_live > 0) vm->weak_live--;
    CvmValue cb = wr->callback;
    wr->callback = CVM_NONE;
    wr->referent = CVM_UNBOUND;
    CvmType *st = wr->sub_type;
    CvmDict *sd = wr->sub_dict;
    wr->sub_type = NULL;
    wr->sub_dict = NULL;
    if (cb != CVM_NONE && cb != CVM_UNBOUND) cvm_decref(vm, cb);
    if (st != NULL) cvm_decref(vm, cvm_from_obj(st));
    if (sd != NULL) cvm_decref(vm, cvm_from_obj(sd));
}

/* Weakref module callables (C-native hot path for CVM-owned referents).
 * Non-CVM-owned referents fall back to the Go-hosted implementation so
 * Go proxies retain their existing behavior. */
static bool weakref_is_callable(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v)) return false;
    uint8_t k = cvm_as_obj(v)->kind;
    if (k == CVM_OBJ_FUNC || k == CVM_OBJ_BUILTIN_FN || k == CVM_OBJ_METHOD_DESCR ||
        k == CVM_OBJ_BOUND_METHOD || k == CVM_OBJ_TYPE || k == CVM_OBJ_GO_PROXY ||
        k == CVM_OBJ_PARTIAL || k == CVM_OBJ_LRU_CACHE || k == CVM_OBJ_STATICMETHOD) {
        return true;
    }
    if (k == CVM_OBJ_INSTANCE) {
        CvmType *t = ((CvmInstance *)cvm_as_obj(v))->type;
        if (t != NULL) {
            CvmValue kc = make_cstr(vm, "__call__");
            CvmValue fn = cvm_type_lookup_mro(t, kc);
            cvm_decref(vm, kc);
            return fn != CVM_UNBOUND;
        }
    }
    return false;
}

static CvmValue weakref_builtin_call(CvmVM *vm, bool is_proxy, CvmType *cls,
                                     const CvmValue *args, uint32_t argc, CvmDict *kw) {
    CvmType *sub_type = (!is_proxy && cls != NULL && cls != vm->type_weakref_ref) ? cls : NULL;
    CvmValue fallback = is_proxy ? vm->weakref_go_proxy : vm->weakref_go_ref;
    if (kw != NULL || argc < 1 || argc > 2) {
        if (sub_type != NULL) {
            if (kw != NULL) {
                cvm_set_exception(vm, "TypeError", "ref() takes no keyword arguments");
            } else {
                cvm_set_exception(vm, "TypeError", "ref() takes at least 1 argument");
            }
            return CVM_UNBOUND;
        }
        if (fallback != CVM_UNBOUND) return cvm_call_value(vm, fallback, args, argc, kw);
        cvm_set_exception(vm, "TypeError", is_proxy ? "weakref.proxy expected 1 or 2 arguments"
                                                    : "weakref.ref expected 1 or 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue referent = args[0];
    if (cvm_is_obj(referent)) {
        uint8_t k = cvm_as_obj(referent)->kind;
        if (k == CVM_OBJ_INSTANCE) {
            CvmInstance *inst = (CvmInstance *)cvm_as_obj(referent);
            if (!weakref_tp_allows_instance(inst->type)) {
                char ntmp[8];
                const char *np = "?";
                uint32_t nl = 1;
                if (inst->type != NULL) cvm_str_view(inst->type->name, ntmp, &np, &nl);
                char msg[160];
                snprintf(msg, sizeof(msg), "cannot create weak reference to '%.*s' object",
                         (int)(nl < 120 ? nl : 120), np);
                cvm_set_exception(vm, "TypeError", msg);
                return CVM_UNBOUND;
            }
        }
        if (k == CVM_OBJ_INSTANCE || k == CVM_OBJ_TYPE || k == CVM_OBJ_FUNC ||
            k == CVM_OBJ_MODULE || k == CVM_OBJ_CODE) {
            CvmValue cb = (argc >= 2) ? args[1] : CVM_NONE;
            if (cb != CVM_NONE && !weakref_is_callable(vm, cb)) {
                cvm_set_exception(vm, "TypeError", "callback must be callable or None");
                return CVM_UNBOUND;
            }
            CvmWeakRef *wr = cvm_weakref_new(vm, referent, cb, is_proxy, sub_type);
            if (wr == NULL) return CVM_UNBOUND;
            return cvm_from_obj(wr);
        }
    }
    if (fallback != CVM_UNBOUND) return cvm_call_value(vm, fallback, args, argc, kw);
    cvm_set_exception(vm, "TypeError", "cannot create weak reference to the given object");
    return CVM_UNBOUND;
}

static CvmValue weakref_proxy_m(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return weakref_builtin_call(vm, true, NULL, args, argc, kw);
}

CvmValue cvm_weakref_builtin(CvmVM *vm, int is_proxy, CvmValue fallback, CvmValue name) {
    CvmValue *slot = is_proxy ? &vm->weakref_go_proxy : &vm->weakref_go_ref;
    if (*slot != CVM_UNBOUND && *slot != fallback) {
        cvm_decref(vm, *slot);
        *slot = CVM_UNBOUND;
    }
    if (*slot == CVM_UNBOUND) {
        cvm_incref(fallback);
        *slot = fallback;
    }
    if (!is_proxy) {
        weakref_ensure_types(vm);
        CvmValue tv = cvm_from_obj(vm->type_weakref_ref);
        cvm_incref(tv);
        return tv;
    }
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, weakref_proxy_m, name);
    return cvm_from_obj(bf);
}

static void weakref_fire_one(CvmVM *vm, CvmWeakRef *wr) {
    CvmValue cb = wr->callback;
    if (cb != CVM_NONE && cb != CVM_UNBOUND) {
        CvmValue wv = cvm_from_obj(wr);
        cvm_incref(wv);
        CvmValue r = cvm_call_value(vm, cb, &wv, 1, NULL);
        if (r != CVM_UNBOUND) cvm_decref(vm, r);
        if (vm->exc_pending) cvm_clear_exception(vm);
        cvm_decref(vm, wv);
    }
}

static void weakref_enqueue_pending(CvmVM *vm, CvmWeakRef *wr) {
    if (vm->weak_pending_len == vm->weak_pending_cap) {
        uint32_t new_cap = (vm->weak_pending_cap == 0) ? 16U : vm->weak_pending_cap * 2U;
        CvmWeakRef **nb = (CvmWeakRef **)realloc(
            vm->weak_pending, (size_t)new_cap * sizeof(CvmWeakRef *));
        if (nb == NULL) abort();
        vm->weak_pending = nb;
        vm->weak_pending_cap = new_cap;
    }
    cvm_incref(cvm_from_obj(wr));
    vm->weak_pending[vm->weak_pending_len++] = wr;
}

void cvm_weakref_drain_pending(CvmVM *vm) {
    if (vm->weakref_draining) return;
    vm->weakref_draining = true;
    while (vm->weak_pending_len > 0) {
        CvmWeakRef **pending_set = vm->weak_pending;
        uint32_t n = vm->weak_pending_len;
        vm->weak_pending = NULL;
        vm->weak_pending_len = 0;
        vm->weak_pending_cap = 0;
        for (uint32_t i = 0; i < n; i++) {
            CvmWeakRef *wr = pending_set[i];
            weakref_fire_one(vm, wr);
            cvm_decref(vm, cvm_from_obj(wr));
        }
        free(pending_set);
    }
    vm->weakref_draining = false;
}

void cvm_weakrefs_fire_for(CvmVM *vm, const void *referent) {
    if (vm->weak_live == 0 || vm->weak_buckets == NULL || vm->weak_bucket_count == 0) return;
    uint32_t idx = weakref_ptr_hash(referent) & (vm->weak_bucket_count - 1U);
    CvmWeakRef *dead = NULL;
    CvmWeakRef **pp = &vm->weak_buckets[idx];
    while (*pp != NULL) {
        CvmWeakRef *wr = *pp;
        if (wr->referent != CVM_UNBOUND && cvm_is_obj(wr->referent) &&
            (const void *)cvm_as_obj(wr->referent) == referent) {
            *pp = wr->bucket_next;
            wr->referent = CVM_UNBOUND;
            wr->bucket_next = dead;
            dead = wr;
        } else {
            pp = &wr->bucket_next;
        }
    }
    if (dead == NULL) return;
    if (vm->destroying) {
        while (dead != NULL) {
            CvmWeakRef *wr = dead;
            dead = wr->bucket_next;
            wr->bucket_next = NULL;
        }
        return;
    }
    while (dead != NULL) {
        CvmWeakRef *wr = dead;
        dead = wr->bucket_next;
        wr->bucket_next = NULL;
        if (wr->callback == CVM_NONE || wr->callback == CVM_UNBOUND) continue;
        // Always defer: referents die inside deallocation/GC sweep, where
        // handler sp/locals may live in registers and vm->sp_cursor is
        // stale. Callbacks drain at dispatch-safe boundaries (and at the
        // end of explicit gc.collect(), which runs in a safe builtin call).
        weakref_enqueue_pending(vm, wr);
    }
}

CvmValue cvm_weakref_call(CvmVM *vm, CvmWeakRef *wr, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    if (wr->is_proxy) {
        if (wr->referent == CVM_UNBOUND) {
            cvm_set_exception(vm, "ReferenceError", "weakly-referenced object no longer exists");
            return CVM_UNBOUND;
        }
        return cvm_call_value(vm, wr->referent, args, argc, kwargs);
    }
    if (argc > 0 || kwargs != NULL) {
        char msg[64];
        snprintf(msg, sizeof(msg), "weakref expected 0 arguments, got %u", (unsigned)argc);
        cvm_set_exception(vm, "TypeError", msg);
        return CVM_UNBOUND;
    }
    if (wr->referent == CVM_UNBOUND) return CVM_NONE;
    cvm_incref(wr->referent);
    return wr->referent;
}

static bool cvm_weakref_hash_vm(CvmVM *vm, CvmValue key, uint32_t *out) {
    if (!cvm_is_obj(key) || cvm_as_obj(key)->kind != CVM_OBJ_WEAKREF) return false;
    CvmWeakRef *wr = (CvmWeakRef *)cvm_as_obj(key);
    if (wr->is_proxy && wr->referent != CVM_UNBOUND) {
        uint32_t h = cvm_val_hash_vm(vm, wr->referent);
        if (!vm->exc_pending) {
            *out = h;
            return true;
        }
        cvm_clear_exception(vm);
    }
    *out = wr->hash;
    return true;
}

static CvmValue weakref_unwrap_proxy(CvmValue v) {
    while (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_WEAKREF) {
        CvmWeakRef *wr = (CvmWeakRef *)cvm_as_obj(v);
        if (!wr->is_proxy || wr->referent == CVM_UNBOUND) break;
        v = wr->referent;
    }
    return v;
}

bool cvm_weakref_equal_vm(CvmVM *vm, CvmValue a, CvmValue b) {
    bool a_is_wr = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_WEAKREF;
    bool b_is_wr = cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_WEAKREF;
    bool a_is_ref = a_is_wr && !((CvmWeakRef *)cvm_as_obj(a))->is_proxy;
    bool b_is_ref = b_is_wr && !((CvmWeakRef *)cvm_as_obj(b))->is_proxy;
    if (a_is_ref && b_is_ref) {
        CvmWeakRef *wa = (CvmWeakRef *)cvm_as_obj(a);
        CvmWeakRef *wb = (CvmWeakRef *)cvm_as_obj(b);
        if (wa->referent == CVM_UNBOUND || wb->referent == CVM_UNBOUND) return a == b;
        return cvm_val_equal_vm(vm, wa->referent, wb->referent);
    }
    if (a_is_ref || b_is_ref) return false;
    {
        CvmValue ua = weakref_unwrap_proxy(a);
        CvmValue ub = weakref_unwrap_proxy(b);
        /* Dead proxies do not unwrap; only identical objects compare equal. */
        if ((cvm_is_obj(ua) && cvm_as_obj(ua)->kind == CVM_OBJ_WEAKREF) ||
            (cvm_is_obj(ub) && cvm_as_obj(ub)->kind == CVM_OBJ_WEAKREF)) {
            return ua == ub;
        }
        return cvm_val_equal_vm(vm, ua, ub);
    }
}

static CvmValue module_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_MODULE) {
        return cvm_string_new(vm, "<module ...>", 13);
    }
    CvmModule *m = (CvmModule *)cvm_as_obj(args[0]);
    /* CPython: <module 'name' from 'file'> / <module 'name'> */
    char *buf = NULL;
    size_t len = 0, cap = 0;
    if (!sn_buf_append(&buf, &len, &cap, "<module ", 8)) abort();
    char ntmp[8]; const char *np = NULL; uint32_t nl = 0;
    bool have_name = (m->name != CVM_UNBOUND && cvm_str_view(m->name, ntmp, &np, &nl));
    CvmValue filev = CVM_UNBOUND;
    if (m->dict != NULL) {
        CvmValue kf = make_cstr(vm, "__file__");
        cvm_dict_get(m->dict, kf, &filev);
        cvm_decref(vm, kf);
    }
    char ftmp[8]; const char *fp = NULL; uint32_t fl = 0;
    bool have_file = (filev != CVM_UNBOUND && filev != CVM_NONE &&
                      cvm_str_view(filev, ftmp, &fp, &fl));
    if (have_name) {
        if (!sn_buf_append(&buf, &len, &cap, "'", 1)) abort();
        if (!sn_buf_append(&buf, &len, &cap, np, nl)) abort();
        if (!sn_buf_append(&buf, &len, &cap, "'", 1)) abort();
        if (have_file) {
            if (!sn_buf_append(&buf, &len, &cap, " from '", 7)) abort();
            if (!sn_buf_append(&buf, &len, &cap, fp, fl)) abort();
            if (!sn_buf_append(&buf, &len, &cap, "'", 1)) abort();
        }
    } else {
        if (!sn_buf_append(&buf, &len, &cap, "...", 3)) abort();
    }
    if (!sn_buf_append(&buf, &len, &cap, ">", 1)) abort();
    /* filev is borrowed from the module dict (cvm_dict_get): do not decref. */
    CvmValue res = cvm_string_new(vm, buf, (uint32_t)len);
    free(buf);
    return res;
}

static CvmValue object_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    CvmType *t = cvm_val_type(vm, args[0]);
    char tmp[8]; const char *p = "object"; uint32_t l = 6;
    if (t != NULL) cvm_str_view(t->name, tmp, &p, &l);
    char mtmp[8]; const char *mp = NULL; uint32_t ml = 0;
    if (t != NULL && t->dict != NULL) {
        CvmValue mk = cvm_string_new(vm, "__module__", 10);
        CvmValue mv = CVM_UNBOUND;
        bool has_mod = cvm_dict_get_str(t->dict, mk, &mv);
        cvm_decref(vm, mk);
        if (has_mod && cvm_str_view(mv, mtmp, &mp, &ml)) {
            if (ml == 8 && memcmp(mp, "builtins", 8) == 0) {
                mp = NULL;
                ml = 0;
            }
        }
    }
    char buf[256];
    int n;
    if (mp != NULL && ml > 0) {
        n = snprintf(buf, sizeof(buf), "<%.*s.%.*s object at 0x%llx>",
                     (int)(ml < 120 ? ml : 120), mp,
                     (int)(l < 64 ? l : 64), p,
                     (unsigned long long)args[0]);
    } else {
        n = snprintf(buf, sizeof(buf), "<%.*s object at 0x%llx>",
                     (int)(l < 64 ? l : 64), p,
                     (unsigned long long)args[0]);
    }
    return cvm_string_new(vm, buf, (uint32_t)n);
}

static CvmValue object_m_str(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    return cvm_val_to_repr(vm, args[0]);
}

static CvmValue object_m_dir(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) { cvm_set_exception(vm, "TypeError", "__dir__() requires an object"); return CVM_UNBOUND; }
    return cvm_builtin_dir(vm, args[0]);
}

static CvmValue object_m_get_class(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) { cvm_set_exception(vm, "TypeError", "__class__ getter requires an object"); return CVM_UNBOUND; }
    CvmType *t = cvm_val_type(vm, args[0]);
    if (t == NULL) return CVM_NONE;
    cvm_incref(cvm_from_obj(t));
    return cvm_from_obj(t);
}

static CvmValue object_m_sizeof(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) { cvm_set_exception(vm, "TypeError", "__sizeof__() requires an object"); return CVM_UNBOUND; }
    (void)args;
    /* CPython object.__sizeof__ is header-size based; exact value is
     * implementation-defined (sys.getsizeof adds GC overhead). */
    return cvm_from_smi(48);
}

__attribute__((noinline))
static CvmValue object_default_state(CvmVM *vm, CvmInstance *inst) {
    CvmType *tp = inst->type;
    CvmValue dict_state = CVM_NONE;
    if ((tp->tp_flags & CVM_TPFLAG_HAS_SLOTS) == 0) {
        CvmDict *copy = NULL;
        if (inst->dict != NULL) {
            if (cvm_dict_nentries(inst->dict) > 0) copy = cvm_dict_copy(vm, inst->dict);
        } else if (inst->shape != NULL && inst->shape->num_slots > 0) {
            CvmDict *d = cvm_dict_new(vm, inst->shape->num_slots + 2U);
            uint32_t n = 0;
            for (const CvmShape *s = inst->shape; s != NULL && s->slot_idx != 0xFFFFU; s = s->parent) {
                if (s->slot_idx < inst->slot_cap && inst->slots[s->slot_idx] != CVM_UNBOUND) {
                    cvm_dict_set(vm, d, s->attr_name, inst->slots[s->slot_idx]);
                    n++;
                }
            }
            if (n > 0) copy = d; else cvm_decref(vm, cvm_from_obj(d));
        }
        if (copy != NULL) dict_state = cvm_from_obj(copy);
    } else if (inst->dict != NULL && cvm_dict_nentries(inst->dict) > 0) {
        dict_state = cvm_from_obj(cvm_dict_copy(vm, inst->dict));
    }
    CvmDict *slot_dict = NULL;
    if ((tp->tp_flags & CVM_TPFLAG_HAS_SLOTS) != 0 && tp->slot_names != NULL) {
        for (uint16_t i = 0; i < tp->num_fixed_slots && i < inst->slot_cap; i++) {
            CvmValue nm = tp->slot_names[i];
            if (val_eq_cstr(nm, "__dict__") || val_eq_cstr(nm, "__weakref__")) continue;
            CvmValue v = inst->slots[i];
            if (v == CVM_UNBOUND) continue;
            if (slot_dict == NULL) slot_dict = cvm_dict_new(vm, 4);
            cvm_dict_set(vm, slot_dict, nm, v);
        }
    }
    if (slot_dict != NULL) {
        CvmTuple *pair = cvm_tuple_new(vm, 2);
        cvm_incref(dict_state);
        pair->items[0] = dict_state;
        pair->items[1] = cvm_from_obj(slot_dict);
        return cvm_from_obj(pair);
    }
    return dict_state;
}

static CvmValue object_m_getstate(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) { cvm_set_exception(vm, "TypeError", "__getstate__() requires an object"); return CVM_UNBOUND; }
    CvmValue self = args[0];
    if (!cvm_is_obj(self) || cvm_as_obj(self)->kind != CVM_OBJ_INSTANCE) {
        cvm_incref(CVM_NONE);
        return CVM_NONE;
    }
    return object_default_state(vm, (CvmInstance *)cvm_as_obj(self));
}

static CvmValue object_m_ordering(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)args; (void)argc; (void)kw;
    return CVM_NOT_IMPL;
}

static CvmValue object_m_init(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)args; (void)argc; (void)kw;
    return CVM_NONE;
}

static CvmValue object_m_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw;
    if (argc != 2) return CVM_NOT_IMPL;
    return (args[0] == args[1]) ? CVM_TRUE : CVM_NOT_IMPL;
}

static CvmValue object_m_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw;
    if (argc != 2) return CVM_NOT_IMPL;
    return (args[0] == args[1]) ? CVM_FALSE : CVM_NOT_IMPL;
}

static CvmValue object_m_hash(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) return CVM_UNBOUND;
    return cvm_from_smi((int64_t)(int32_t)cvm_val_hash_vm(vm, args[0]));
}

/* __call__ slot wrapper for callable values (functions, bound methods,
 * builtin functions, method descriptors): CPython exposes a
 * method-wrapper __call__ on these types, and mock's _callable() helper
 * probes getattr(obj, '__call__', None). Forwards to the value itself. */
static CvmValue callable_m_call(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "__call__ expected at least 1 argument");
        return CVM_UNBOUND;
    }
    return cvm_call_value(vm, args[0], args + 1, argc - 1, kw);
}

CVM_COLD_HELPER
static CvmValue object_m_setattr_go_proxy(CvmVM *vm, CvmValue obj, CvmValue name, CvmValue val) {
    CvmValue k_cls = make_cstr(vm, "__class__");
    CvmValue cls = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(obj), k_cls);
    cvm_decref(vm, k_cls);
    if (cls == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return cvm_setattr(vm, obj, name, val) ? CVM_NONE : CVM_UNBOUND;
    }
    CvmValue mro = CVM_UNBOUND;
    if (cvm_is_obj(cls) && cvm_as_obj(cls)->kind == CVM_OBJ_TYPE) {
        CvmType *ct = (CvmType *)cvm_as_obj(cls);
        if (ct->mro != NULL) {
            mro = cvm_from_obj(ct->mro);
            cvm_incref(mro);
        }
    } else if (cvm_is_obj(cls) && cvm_as_obj(cls)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue k_mro = make_cstr(vm, "__mro__");
        mro = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(cls), k_mro);
        cvm_decref(vm, k_mro);
    }
    cvm_decref(vm, cls);
    if (mro == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        return cvm_setattr(vm, obj, name, val) ? CVM_NONE : CVM_UNBOUND;
    }
    if (cvm_is_obj(mro) && cvm_as_obj(mro)->kind == CVM_OBJ_TUPLE) {
        CvmTuple *mt = (CvmTuple *)cvm_as_obj(mro);
        CvmValue k_sa = make_cstr(vm, "__setattr__");
        for (uint32_t i = 1; i < mt->len; i++) {
            CvmValue entry = mt->items[i];
            if (cvm_is_obj(entry) && cvm_as_obj(entry)->kind == CVM_OBJ_GO_PROXY) {
                CvmValue sa = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(entry), k_sa);
                if (sa != CVM_UNBOUND) {
                    cvm_decref(vm, k_sa);
                    cvm_decref(vm, mro);
                    CvmValue cargs[3] = { obj, name, val };
                    CvmValue res = cvm_call_value(vm, sa, cargs, 3, NULL);
                    cvm_decref(vm, sa);
                    if (res == CVM_UNBOUND) return CVM_UNBOUND;
                    cvm_decref(vm, res);
                    return CVM_NONE;
                }
                if (vm->exc_pending) cvm_clear_exception(vm);
            } else if (cvm_is_obj(entry) && cvm_as_obj(entry)->kind == CVM_OBJ_TYPE) {
                CvmType *et = (CvmType *)cvm_as_obj(entry);
                if (et != vm->type_object && et->bases != NULL) {
                    for (uint32_t bi = 0; bi < et->bases->len; bi++) {
                        CvmValue bv = et->bases->items[bi];
                        if (!cvm_is_obj(bv) || cvm_as_obj(bv)->kind != CVM_OBJ_GO_PROXY) continue;
                        CvmValue sa = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(bv), k_sa);
                        if (sa != CVM_UNBOUND) {
                            cvm_decref(vm, k_sa);
                            cvm_decref(vm, mro);
                            CvmValue cargs[3] = { obj, name, val };
                            CvmValue res = cvm_call_value(vm, sa, cargs, 3, NULL);
                            cvm_decref(vm, sa);
                            if (res == CVM_UNBOUND) return CVM_UNBOUND;
                            cvm_decref(vm, res);
                            return CVM_NONE;
                        }
                        if (vm->exc_pending) cvm_clear_exception(vm);
                    }
                }
            }
        }
        cvm_decref(vm, k_sa);
    }
    cvm_decref(vm, mro);
    return cvm_setattr(vm, obj, name, val) ? CVM_NONE : CVM_UNBOUND;
}

static CvmValue object_m_setattr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 3) {
        cvm_set_exception(vm, "TypeError", "object.__setattr__ expected 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue obj = args[0], name = args[1], val = args[2];
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(obj);
        if (val_eq_cstr(name, "__class__")) {
            if (!cvm_instance_assign_class(vm, inst, val)) return CVM_UNBOUND;
            return CVM_NONE;
        }
        /* CPython object.__setattr__ bypasses a type's custom __setattr__
         * but still invokes data descriptors (property setters and
         * __set__ descriptors); mock's side_effect property relies on
         * this (NonCallableMock.__setattr__ forwards allowed names here).
         * Mirrors cvm_setattr's descriptor step without its dispatch. */
        /* CPython's object.__setattr__ assigns through the instance
         * __dict__ getset descriptor, which replaces the instance
         * dictionary wholesale. Storing __dict__ as an ordinary slot
         * instead would leave the instance holding a nested "__dict__"
         * entry, so native extensions that populate a model in place
         * (pydantic-core) would not see their fields. */
        if (val_eq_cstr(name, "__dict__")) {
            if (!cvm_is_obj(val) || cvm_as_obj(val)->kind != CVM_OBJ_DICT) {
                cvm_set_exception(vm, "TypeError", "__dict__ must be set to a dictionary");
                return CVM_UNBOUND;
            }
            if (inst->dict != NULL) {
                cvm_decref(vm, cvm_from_obj(inst->dict));
            }
            cvm_incref(val);
            inst->dict = (CvmDict *)cvm_as_obj(val);
            /* Invalidate inline shape IC so attribute loads read inst->dict */
            inst->hdr.aux = 0;
            return CVM_NONE;
        }
        if ((inst->type->tp_flags & CVM_TPFLAG_NO_DATA_DESCR) == 0) {
            CvmValue cls_attr = cvm_type_lookup_mro(inst->type, name);
            if (cls_attr != CVM_UNBOUND) {
                bool handled = false;
                bool ok = descr_set(vm, cls_attr, obj, val, &handled);
                if (handled) return ok ? CVM_NONE : CVM_UNBOUND;
            }
        }
        if (!cvm_instance_set_slot(vm, inst, name, val, NULL, NULL)) return CVM_UNBOUND;
        return CVM_NONE;
    }
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_GO_PROXY) {
        return object_m_setattr_go_proxy(vm, obj, name, val);
    }
    if (!cvm_setattr(vm, obj, name, val)) return CVM_UNBOUND;
    return CVM_NONE;
}

static CvmValue object_m_delattr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "object.__delattr__ expected 1 argument");
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(args[0]);
        CvmType *tp = inst->type;
        CvmValue cls_attr = cvm_type_lookup_mro(tp, args[1]);
        if (cls_attr != CVM_UNBOUND) {
            bool handled = false;
            bool ok = descr_delete(vm, cls_attr, args[0], &handled);
            if (handled) return ok ? CVM_NONE : CVM_UNBOUND;
        }
        if (!cvm_instance_del_slot(vm, inst, args[1])) {
            cvm_set_missing_attr_exc(vm, tp, args[1]);
            return CVM_UNBOUND;
        }
        return CVM_NONE;
    }
    if (!cvm_delattr(vm, args[0], args[1])) return CVM_UNBOUND;
    return CVM_NONE;
}

static CvmValue object_m_getattribute(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "object.__getattribute__ expected 1 argument");
        return CVM_UNBOUND;
    }
    return cvm_getattr_raw(vm, args[0], args[1]);
}

static CvmValue object_m_subclasshook(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)args; (void)argc; (void)kw;
    return CVM_NOT_IMPL;
}

static CvmValue object_m_init_subclass(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)args; (void)argc; (void)kw;
    return CVM_NONE;
}

static CvmValue object_m_format(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    CvmValue spec = (argc >= 2) ? args[1] : cvm_from_sstr("", 0);
    return cvm_format_value(vm, args[0], spec, 0);
}

static CvmValue object_m_reduce_ex(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)argc;
    (void)kw;
    if (argc < 1 || !cvm_is_obj(args[0])) {
        cvm_set_exception(vm, "TypeError", "cannot pickle object");
        return CVM_UNBOUND;
    }
    if (cvm_as_obj(args[0])->kind == CVM_OBJ_BUILTIN_FN) {
        /* CPython builtin_function_or_method.__reduce__ returns its name
         * for module-level builtins (pickle save_global by name). */
        CvmValue bn = ((CvmBuiltinFn *)cvm_as_obj(args[0]))->name;
        cvm_incref(bn);
        return bn;
    }
    if (cvm_as_obj(args[0])->kind == CVM_OBJ_FUNC) {
        CvmValue bn = ((CvmFunc *)cvm_as_obj(args[0]))->name;
        cvm_incref(bn);
        return bn;
    }
    if (cvm_as_obj(args[0])->kind == CVM_OBJ_EXC) {
        CvmException *exc = (CvmException *)cvm_as_obj(args[0]);
        if (exc->exc_type == NULL) {
            cvm_set_exception(vm, "TypeError", "cannot pickle object");
            return CVM_UNBOUND;
        }
        CvmValue state = CVM_NONE;
        if (exc->dict != NULL && cvm_dict_nentries(exc->dict) > 0) {
            state = cvm_from_obj(cvm_dict_copy(vm, exc->dict));
        }
        CvmValue args_v;
        if (exc->args != NULL) {
            args_v = cvm_from_obj(exc->args);
            cvm_incref(args_v);
        } else {
            CvmTuple *empty = cvm_tuple_new(vm, 0);
            args_v = cvm_from_obj(empty);
        }
        CvmTuple *out = (state != CVM_NONE) ? cvm_tuple_new(vm, 3) : cvm_tuple_new(vm, 2);
        cvm_incref(cvm_from_obj(exc->exc_type));
        out->items[0] = cvm_from_obj(exc->exc_type);
        out->items[1] = args_v;
        if (state != CVM_NONE) out->items[2] = state;
        return cvm_from_obj(out);
    }
    if (cvm_as_obj(args[0])->kind == CVM_OBJ_SET || cvm_as_obj(args[0])->kind == CVM_OBJ_FROZENSET) {
        CvmType *tp0 = cvm_val_type(vm, args[0]);
        CvmValue k_red0 = make_cstr(vm, "__reduce__");
        CvmValue fred0 = tp0 ? cvm_type_lookup_mro(tp0, k_red0) : CVM_UNBOUND;
        cvm_decref(vm, k_red0);
        if (fred0 != CVM_UNBOUND && fred0 != CVM_NONE) {
            return cvm_call_value(vm, fred0, args, 1, NULL);
        }
    }
    if (cvm_as_obj(args[0])->kind != CVM_OBJ_INSTANCE) {
        cvm_set_exception(vm, "TypeError", "cannot pickle object");
        return CVM_UNBOUND;
    }
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(args[0]);
    CvmType *tp = inst->type;
    /* A subclass __reduce__ override takes precedence over the default
     * object.__reduce_ex__ state construction (CPython semantics). */
    {
        CvmValue k_red = make_cstr(vm, "__reduce__");
        CvmValue fred = cvm_type_lookup_mro(tp, k_red);
        cvm_decref(vm, k_red);
        if (fred != CVM_UNBOUND && fred != CVM_NONE &&
            !cvm_dunder_is_object_default(fred, vm->type_object)) {
            return cvm_call_value(vm, fred, args, 1, NULL);
        }
    }
    /* A subclass __getstate__ replaces the default dict/slot state. */
    CvmValue state = CVM_NONE;
    bool have_custom_state = false;
    {
        CvmValue k_gs = make_cstr(vm, "__getstate__");
        CvmValue fgs = cvm_type_lookup_mro(tp, k_gs);
        cvm_decref(vm, k_gs);
        if (fgs != CVM_UNBOUND && fgs != CVM_NONE &&
            !cvm_dunder_is_object_default(fgs, vm->type_object)) {
            CvmValue self = args[0];
            state = cvm_call_value(vm, fgs, &self, 1, NULL);
            if (state == CVM_UNBOUND) return CVM_UNBOUND;
            have_custom_state = true;
        }
    }
    if (!have_custom_state) state = object_default_state(vm, inst);
    /* __newobj__ from copyreg */
    CvmValue mod_name = make_cstr(vm, "copyreg");
    CvmValue mod = cvm_import_name_ex(vm, mod_name, 0, true, NULL);
    cvm_decref(vm, mod_name);
    if (mod == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue k_newobj = make_cstr(vm, "__newobj__");
    CvmValue newobj = cvm_getattr(vm, mod, k_newobj);
    cvm_decref(vm, k_newobj);
    cvm_decref(vm, mod);
    if (newobj == CVM_UNBOUND) return CVM_UNBOUND;
    /* Builtin base value and collection items for subclasses. */
    CvmValue listitems = CVM_UNBOUND;
    CvmValue dictitems = CVM_UNBOUND;
    CvmValue base_arg = CVM_UNBOUND;
    if (inst->base_val != CVM_UNBOUND) {
        CvmValue bv = inst->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_LIST) {
            cvm_incref(bv);
            listitems = bv;
        } else if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_DICT) {
            CvmDict *bd = (CvmDict *)cvm_as_obj(bv);
            uint32_t n = cvm_dict_nentries(bd);
            CvmList *pairs = cvm_list_new(vm, n);
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                if (!cvm_dict_entry_at_idx(bd, i, &k, &v)) continue;
                CvmValue pair_items[2] = {k, v};
                cvm_incref(k);
                cvm_incref(v);
                CvmTuple *pair = cvm_tuple_new_items(vm, pair_items, 2);
                cvm_list_append(vm, pairs, cvm_from_obj(pair));
                cvm_decref(vm, cvm_from_obj(pair));
            }
            dictitems = cvm_from_obj(pairs);
        } else if (cvm_is_obj(bv) &&
                   (cvm_as_obj(bv)->kind == CVM_OBJ_BYTESIO ||
                    cvm_as_obj(bv)->kind == CVM_OBJ_STRINGIO ||
                    cvm_as_obj(bv)->kind == CVM_OBJ_GO_PROXY)) {
            /* Native io and mirrored Go-base instances serialize their
             * state through __getstate__/__setstate__; do not pass
             * base_val to __newobj__. */
        } else {
            cvm_incref(bv);
            base_arg = bv;
        }
    }
    /* Constructor args via __getnewargs_ex__/__getnewargs__ if defined. */
    CvmValue extra_args = CVM_UNBOUND;
    CvmValue extra_kwargs = CVM_UNBOUND;
    {
        CvmValue k_ex = make_cstr(vm, "__getnewargs_ex__");
        CvmValue fex = cvm_type_lookup_mro(tp, k_ex);
        cvm_decref(vm, k_ex);
        if (fex != CVM_UNBOUND && fex != CVM_NONE &&
            !cvm_dunder_is_object_default(fex, vm->type_object)) {
            CvmValue self = args[0];
            CvmValue r = cvm_call_value(vm, fex, &self, 1, NULL);
            if (r == CVM_UNBOUND) return CVM_UNBOUND;
            if (cvm_is_obj(r) && cvm_as_obj(r)->kind == CVM_OBJ_TUPLE &&
                ((const CvmTuple *)cvm_as_obj(r))->len == 2) {
                CvmTuple *rt = (CvmTuple *)cvm_as_obj(r);
                extra_args = rt->items[0];
                extra_kwargs = rt->items[1];
                cvm_incref(extra_args);
                cvm_incref(extra_kwargs);
            }
            cvm_decref(vm, r);
        } else {
            CvmValue k_na = make_cstr(vm, "__getnewargs__");
            CvmValue fna = cvm_type_lookup_mro(tp, k_na);
            cvm_decref(vm, k_na);
            if (fna != CVM_UNBOUND && fna != CVM_NONE &&
                !cvm_dunder_is_object_default(fna, vm->type_object)) {
                CvmValue self = args[0];
                CvmValue r = cvm_call_value(vm, fna, &self, 1, NULL);
                if (r == CVM_UNBOUND) return CVM_UNBOUND;
                if (cvm_is_obj(r) && cvm_as_obj(r)->kind == CVM_OBJ_TUPLE) {
                    extra_args = r;
                } else {
                    cvm_decref(vm, r);
                }
            }
        }
    }
    bool has_extra_args = extra_args != CVM_UNBOUND && cvm_is_obj(extra_args) &&
                          cvm_as_obj(extra_args)->kind == CVM_OBJ_TUPLE;
    uint32_t n_extra = has_extra_args ? ((const CvmTuple *)cvm_as_obj(extra_args))->len : 0;
    uint32_t n_added = has_extra_args ? n_extra : (base_arg != CVM_UNBOUND ? 1U : 0U);
    CvmTuple *cls_args = cvm_tuple_new(vm, (1 + n_added));
    cvm_incref(cvm_from_obj(tp));
    cls_args->items[0] = cvm_from_obj(tp);
    for (uint32_t i = 0; i < n_extra; i++) {
        CvmValue v = ((const CvmTuple *)cvm_as_obj(extra_args))->items[i];
        cvm_incref(v);
        cls_args->items[1 + i] = v;
    }
    if (extra_args != CVM_UNBOUND) cvm_decref(vm, extra_args);
    if (!has_extra_args && base_arg != CVM_UNBOUND) {
        cls_args->items[1] = base_arg;
        base_arg = CVM_UNBOUND;
    }
    if (base_arg != CVM_UNBOUND) cvm_decref(vm, base_arg);
    bool have_kwargs = extra_kwargs != CVM_UNBOUND && cvm_is_obj(extra_kwargs) &&
                       cvm_as_obj(extra_kwargs)->kind == CVM_OBJ_DICT &&
                       ((const CvmDict *)cvm_as_obj(extra_kwargs))->count > 0;
    if (have_kwargs) {
        CvmValue mod_name2 = make_cstr(vm, "copyreg");
        CvmValue mod2 = cvm_import_name_ex(vm, mod_name2, 0, true, NULL);
        cvm_decref(vm, mod_name2);
        if (mod2 == CVM_UNBOUND) return CVM_UNBOUND;
        CvmValue k_ex2 = make_cstr(vm, "__newobj_ex__");
        CvmValue newobj_ex = cvm_getattr(vm, mod2, k_ex2);
        cvm_decref(vm, k_ex2);
        cvm_decref(vm, mod2);
        if (newobj_ex == CVM_UNBOUND) return CVM_UNBOUND;
        CvmTuple *ex_args = cvm_tuple_new(vm, 3);
        cvm_incref(cvm_from_obj(tp));
        ex_args->items[0] = cvm_from_obj(tp);
        ex_args->items[1] = cvm_from_obj(cls_args);
        ex_args->items[2] = extra_kwargs;
        CvmTuple *out_ex = cvm_tuple_new(vm, 3);
        out_ex->items[0] = newobj_ex;
        out_ex->items[1] = cvm_from_obj(ex_args);
        out_ex->items[2] = state;
        if (base_arg != CVM_UNBOUND) cvm_decref(vm, base_arg);
        if (listitems != CVM_UNBOUND) cvm_decref(vm, listitems);
        if (dictitems != CVM_UNBOUND) cvm_decref(vm, dictitems);
        return cvm_from_obj(out_ex);
    }
    if (extra_kwargs != CVM_UNBOUND) cvm_decref(vm, extra_kwargs);
    if (listitems != CVM_UNBOUND || dictitems != CVM_UNBOUND) {
        CvmTuple *out = cvm_tuple_new(vm, 5);
        out->items[0] = newobj;
        out->items[1] = cvm_from_obj(cls_args);
        out->items[2] = state;
        out->items[3] = (listitems != CVM_UNBOUND) ? listitems : CVM_NONE;
        out->items[4] = (dictitems != CVM_UNBOUND) ? dictitems : CVM_NONE;
        return cvm_from_obj(out);
    }
    CvmTuple *out = cvm_tuple_new(vm, 3);
    out->items[0] = newobj;
    out->items[1] = cvm_from_obj(cls_args);
    out->items[2] = state;
    return cvm_from_obj(out);
}

static void reg_obj_meth(CvmVM *vm, CvmType *tp, const char *name, CvmNativeFn fn) {
    CvmValue k = make_cstr(vm, name);
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, k, tp);
    cvm_dict_set(vm, tp->dict, k, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, k);
}

static void reg_type_new(CvmVM *vm, CvmType *tp, CvmNativeFn fn) {
    CvmValue k = make_cstr(vm, "__new__");
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, fn, k);
    CvmStaticMethod *sm = cvm_staticmethod_new(vm, cvm_from_obj(bf));
    cvm_dict_set(vm, tp->dict, k, cvm_from_obj(sm));
    cvm_decref(vm, cvm_from_obj(sm));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, k);
}

static void register_builtin_fn(CvmVM *vm, const char *name, CvmNativeFn fn) {
    CvmValue nv = make_cstr(vm, name);
    CvmBuiltinFn *b = cvm_builtin_fn_new(vm, fn, nv);
    cvm_dict_set(vm, vm->builtins, nv, cvm_from_obj(b));
    cvm_decref(vm, cvm_from_obj(b));
    cvm_decref(vm, nv);
}

static void register_builtin_type(CvmVM *vm, const char *name, CvmType *t) {
    dict_set_cstr(vm, vm->builtins, name, cvm_from_obj(t));
}

void cvm_types_init(CvmVM *vm) {
    vm->next_type_version = 1;
    vm->next_shape_id = 0;

    /* Bootstrap object and type first */
    vm->type_object = make_builtin_type(vm, "object", NULL, CVM_TPFLAG_BASETYPE);
    vm->type_type   = make_builtin_type(vm, "type", vm->type_object, CVM_TPFLAG_BASETYPE);

    /* Wire metaclass pointers for object and type */
    vm->type_object->metaclass = vm->type_type;
    cvm_incref(cvm_from_obj(vm->type_type));
    vm->type_type->metaclass = vm->type_type;
    cvm_incref(cvm_from_obj(vm->type_type));

    /* Core builtin types */
    vm->type_int       = make_builtin_type(vm, "int", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_bool      = make_builtin_type(vm, "bool", vm->type_int, 0);
    vm->type_float     = make_builtin_type(vm, "float", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_complex   = make_builtin_type(vm, "complex", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_complex->tp_call = ctor_complex;
    vm->type_str       = make_builtin_type(vm, "str", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_tuple     = make_builtin_type(vm, "tuple", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_list      = make_builtin_type(vm, "list", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_dict      = make_builtin_type(vm, "dict", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_set       = make_builtin_type(vm, "set", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_frozenset = make_builtin_type(vm, "frozenset", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_function  = make_builtin_type(vm, "function", vm->type_object, 0);
    vm->type_generator = make_builtin_type(vm, "generator", vm->type_object, 0);
    vm->type_none      = make_builtin_type(vm, "NoneType", vm->type_object, 0);
    vm->type_range     = make_builtin_type(vm, "range", vm->type_object, 0);
    vm->type_slice     = make_builtin_type(vm, "slice", vm->type_object, 0);
    vm->type_dict_keys   = make_builtin_type(vm, "dict_keys", vm->type_object, 0);
    vm->type_dict_values = make_builtin_type(vm, "dict_values", vm->type_object, 0);
    vm->type_dict_items  = make_builtin_type(vm, "dict_items", vm->type_object, 0);
    vm->type_defaultdict = make_builtin_type(vm, "defaultdict", vm->type_dict, CVM_TPFLAG_BASETYPE);
    vm->type_dict_view   = vm->type_dict_keys;
    vm->type_defaultdict->tp_call = ctor_defaultdict;
    vm->type_deque = make_builtin_type(vm, "deque", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_deque->tp_call = ctor_deque;
    {
        CvmValue k = make_cstr(vm, "__module__");
        CvmValue v = make_cstr(vm, "collections");
        cvm_dict_set(vm, vm->type_deque->dict, k, v);
        cvm_decref(vm, k);
        cvm_decref(vm, v);
    }
    vm->type_iobase         = make_builtin_type(vm, "_IOBase", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_rawiobase      = make_builtin_type(vm, "_RawIOBase", vm->type_iobase, CVM_TPFLAG_BASETYPE);
    vm->type_textiobase     = make_builtin_type(vm, "_TextIOBase", vm->type_iobase, CVM_TPFLAG_BASETYPE);
    vm->type_bufferediobase = make_builtin_type(vm, "_BufferedIOBase", vm->type_iobase, CVM_TPFLAG_BASETYPE);
    vm->type_stringio = make_builtin_type(vm, "StringIO", vm->type_textiobase, CVM_TPFLAG_BASETYPE);
    vm->type_stringio->tp_call = ctor_stringio;
    vm->type_bytesio = make_builtin_type(vm, "BytesIO", vm->type_bufferediobase, CVM_TPFLAG_BASETYPE);
    vm->type_bytesio->tp_call = ctor_bytesio;
    {
        CvmType *io_types[6] = { vm->type_iobase, vm->type_rawiobase, vm->type_textiobase,
                                 vm->type_bufferediobase, vm->type_stringio, vm->type_bytesio };
        for (uint32_t i = 0; i < 6; i++) {
            CvmValue k = make_cstr(vm, "__module__");
            CvmValue v = make_cstr(vm, "_io");
            cvm_dict_set(vm, io_types[i]->dict, k, v);
            cvm_decref(vm, k);
            cvm_decref(vm, v);
        }
    }
    vm->type_iter      = make_builtin_type(vm, "iterator", vm->type_object, 0);
    vm->type_module    = make_builtin_type(vm, "module", vm->type_object, 0);
    vm->type_bytes     = make_builtin_type(vm, "bytes", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_bytearray = make_builtin_type(vm, "bytearray", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_memoryview = make_builtin_type(vm, "memoryview", vm->type_object, 0);
    vm->type_coroutine = make_builtin_type(vm, "coroutine", vm->type_object, 0);
    vm->type_lazy_import = make_builtin_type(vm, "lazy_import", vm->type_object, 0);
    vm->type_async_gen = make_builtin_type(vm, "async_generator", vm->type_object, 0);
    {
        CvmValue k = make_cstr(vm, "__module__");
        CvmValue v = make_cstr(vm, "types");
        cvm_dict_set(vm, vm->type_lazy_import->dict, k, v);
        cvm_decref(vm, k);
        cvm_decref(vm, v);
    }
    vm->type_property  = make_builtin_type(vm, "property", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_member_descriptor = make_builtin_type(vm, "member_descriptor", vm->type_object, 0);
    vm->type_staticmethod = make_builtin_type(vm, "staticmethod", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_classmethod  = make_builtin_type(vm, "classmethod", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_union        = make_builtin_type(vm, "UnionType", vm->type_object, 0);
    vm->type_super        = make_builtin_type(vm, "super", vm->type_object, 0);
    vm->type_super->tp_call = super_tp_call;
    vm->type_generic_alias = make_builtin_type(vm, "GenericAlias", vm->type_object, 0);
    vm->type_generic_alias->tp_call = generic_alias_tp_call;
    vm->type_thread_local = make_builtin_type(vm, "local", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_template = make_builtin_type(vm, "Template", vm->type_object, 0);
    vm->type_template->tp_call = template_tp_call;
    vm->type_interpolation = make_builtin_type(vm, "Interpolation", vm->type_object, 0);
    vm->type_interpolation->tp_call = interpolation_tp_call;
    {
        CvmValue k = make_cstr(vm, "__module__");
        CvmValue v = make_cstr(vm, "string.templatelib");
        cvm_dict_set(vm, vm->type_template->dict, k, v);
        cvm_dict_set(vm, vm->type_interpolation->dict, k, v);
        cvm_decref(vm, k);
        cvm_decref(vm, v);
    }
    vm->type_bound_method = make_builtin_type(vm, "method", vm->type_object, 0);
    vm->type_builtin_function = make_builtin_type(vm, "builtin_function_or_method", vm->type_object, 0);
    vm->type_method_descriptor = make_builtin_type(vm, "method_descriptor", vm->type_object, 0);
    vm->type_bound_method->tp_call = ctor_method;
    vm->type_cell         = make_builtin_type(vm, "cell", vm->type_object, 0);
    vm->type_cell->tp_call = ctor_cell;
    vm->type_mappingproxy = make_builtin_type(vm, "mappingproxy", vm->type_object, 0);
    vm->type_mappingproxy->tp_call = mappingproxy_tp_call;
    {
        CvmValue k = make_cstr(vm, "__module__");
        CvmValue v = make_cstr(vm, "types");
        cvm_dict_set(vm, vm->type_mappingproxy->dict, k, v);
        cvm_decref(vm, k);
        cvm_decref(vm, v);
    }
    vm->type_simple_namespace = make_builtin_type(vm, "SimpleNamespace", vm->type_object, CVM_TPFLAG_BASETYPE);
    vm->type_simple_namespace->tp_call = ctor_simple_namespace;
    {
        CvmValue k = make_cstr(vm, "__module__");
        CvmValue v = make_cstr(vm, "types");
        cvm_dict_set(vm, vm->type_simple_namespace->dict, k, v);
        cvm_decref(vm, k);
        cvm_decref(vm, v);
    }
    vm->type_dynamic_class_attr = make_builtin_type(vm, "DynamicClassAttribute", vm->type_object, 0);
    {
        CvmValue k = make_cstr(vm, "__module__");
        CvmValue v = make_cstr(vm, "types");
        cvm_dict_set(vm, vm->type_dynamic_class_attr->dict, k, v);
        cvm_decref(vm, k);
        cvm_decref(vm, v);
    }
    vm->type_property->tp_call     = ctor_property_tp;
    vm->type_function->tp_call     = ctor_function;
    vm->type_staticmethod->tp_call = ctor_staticmethod_tp;
    vm->type_classmethod->tp_call  = ctor_classmethod_tp;

    /* Exception hierarchy */
    uint32_t exc_flags = CVM_TPFLAG_BASETYPE | CVM_TPFLAG_IS_EXC;
    vm->type_base_exception       = make_builtin_type(vm, "BaseException", vm->type_object, exc_flags);
    vm->type_exception            = make_builtin_type(vm, "Exception", vm->type_base_exception, exc_flags);
    vm->type_base_excgroup        = make_builtin_type(vm, "BaseExceptionGroup", vm->type_base_exception, exc_flags);
    vm->type_base_excgroup->tp_call = cvm_excgroup_tp_call;
    {
        CvmValue nv = make_cstr(vm, "ExceptionGroup");
        CvmTuple *bases2 = cvm_tuple_new(vm, 2);
        cvm_incref(cvm_from_obj(vm->type_base_excgroup));
        bases2->items[0] = cvm_from_obj(vm->type_base_excgroup);
        cvm_incref(cvm_from_obj(vm->type_exception));
        bases2->items[1] = cvm_from_obj(vm->type_exception);
        vm->type_excgroup = cvm_type_new(vm, nv, bases2, NULL, vm->type_type, exc_flags);
        vm->type_excgroup->tp_call = cvm_excgroup_tp_call;
        cvm_decref(vm, nv);
        cvm_decref(vm, cvm_from_obj(bases2));
    }
    vm->type_lookup_error         = make_builtin_type(vm, "LookupError", vm->type_exception, exc_flags);
    vm->type_index_error          = make_builtin_type(vm, "IndexError", vm->type_lookup_error, exc_flags);
    vm->type_key_error            = make_builtin_type(vm, "KeyError", vm->type_lookup_error, exc_flags);
    vm->type_arithmetic_error     = make_builtin_type(vm, "ArithmeticError", vm->type_exception, exc_flags);
    vm->type_zero_division_error  = make_builtin_type(vm, "ZeroDivisionError", vm->type_arithmetic_error, exc_flags);
    vm->type_overflow_error       = make_builtin_type(vm, "OverflowError", vm->type_arithmetic_error, exc_flags);
    vm->type_attribute_error      = make_builtin_type(vm, "AttributeError", vm->type_exception, exc_flags);
    vm->type_type_error           = make_builtin_type(vm, "TypeError", vm->type_exception, exc_flags);
    vm->type_value_error          = make_builtin_type(vm, "ValueError", vm->type_exception, exc_flags);
    vm->type_name_error           = make_builtin_type(vm, "NameError", vm->type_exception, exc_flags);
    vm->type_unbound_local_error  = make_builtin_type(vm, "UnboundLocalError", vm->type_name_error, exc_flags);
    vm->type_stop_iteration       = make_builtin_type(vm, "StopIteration", vm->type_exception, exc_flags);
    vm->type_runtime_error        = make_builtin_type(vm, "RuntimeError", vm->type_exception, exc_flags);
    vm->type_recursion_error      = make_builtin_type(vm, "RecursionError", vm->type_runtime_error, exc_flags);
    vm->type_not_implemented_error = make_builtin_type(vm, "NotImplementedError", vm->type_runtime_error, exc_flags);
    vm->type_assertion_error      = make_builtin_type(vm, "AssertionError", vm->type_exception, exc_flags);
    vm->type_os_error             = make_builtin_type(vm, "OSError", vm->type_exception, exc_flags);
    dict_set_cstr(vm, vm->type_os_error->dict, "errno", CVM_NONE);
    dict_set_cstr(vm, vm->type_os_error->dict, "strerror", CVM_NONE);
    dict_set_cstr(vm, vm->type_os_error->dict, "filename", CVM_NONE);
    dict_set_cstr(vm, vm->type_os_error->dict, "filename2", CVM_NONE);
    vm->type_generator_exit       = make_builtin_type(vm, "GeneratorExit", vm->type_base_exception, exc_flags);
    vm->type_traceback            = make_builtin_type(vm, "traceback", vm->type_object, 0);
    vm->type_frame                = make_builtin_type(vm, "frame", vm->type_object, 0);
    vm->type_code                 = make_builtin_type(vm, "code", vm->type_object, 0);
    vm->type_import_error         = make_builtin_type(vm, "ImportError", vm->type_exception, exc_flags);
    vm->type_module_not_found_error = make_builtin_type(vm, "ModuleNotFoundError", vm->type_import_error, exc_flags);
    vm->type_syntax_error         = make_builtin_type(vm, "SyntaxError", vm->type_exception, exc_flags);
    vm->type_system_exit          = make_builtin_type(vm, "SystemExit", vm->type_base_exception, exc_flags);
    vm->type_keyboard_interrupt   = make_builtin_type(vm, "KeyboardInterrupt", vm->type_base_exception, exc_flags);
    vm->type_eof_error            = make_builtin_type(vm, "EOFError", vm->type_exception, exc_flags);
    vm->type_memory_error         = make_builtin_type(vm, "MemoryError", vm->type_exception, exc_flags);
    vm->type_unicode_error        = make_builtin_type(vm, "UnicodeError", vm->type_value_error, exc_flags);
    vm->type_unicode_decode_error = make_builtin_type(vm, "UnicodeDecodeError", vm->type_unicode_error, exc_flags);
    vm->type_unicode_encode_error = make_builtin_type(vm, "UnicodeEncodeError", vm->type_unicode_error, exc_flags);
    vm->type_file_not_found_error = make_builtin_type(vm, "FileNotFoundError", vm->type_os_error, exc_flags);
    vm->type_permission_error     = make_builtin_type(vm, "PermissionError", vm->type_os_error, exc_flags);
    vm->type_timeout_error        = make_builtin_type(vm, "TimeoutError", vm->type_os_error, exc_flags);
    vm->type_stop_async_iteration = make_builtin_type(vm, "StopAsyncIteration", vm->type_exception, exc_flags);
    vm->type_warning              = make_builtin_type(vm, "Warning", vm->type_exception, exc_flags);
    vm->type_deprecation_warning  = make_builtin_type(vm, "DeprecationWarning", vm->type_warning, exc_flags);
    vm->type_user_warning         = make_builtin_type(vm, "UserWarning", vm->type_warning, exc_flags);
    vm->type_runtime_warning      = make_builtin_type(vm, "RuntimeWarning", vm->type_warning, exc_flags);
    vm->type_future_warning       = make_builtin_type(vm, "FutureWarning", vm->type_warning, exc_flags);
    vm->type_buffer_error         = make_builtin_type(vm, "BufferError", vm->type_exception, exc_flags);
    vm->type_floating_point_error = make_builtin_type(vm, "FloatingPointError", vm->type_arithmetic_error, exc_flags);
    vm->type_reference_error      = make_builtin_type(vm, "ReferenceError", vm->type_exception, exc_flags);
    vm->type_system_error         = make_builtin_type(vm, "SystemError", vm->type_exception, exc_flags);
    vm->type_indentation_error    = make_builtin_type(vm, "IndentationError", vm->type_syntax_error, exc_flags);
    vm->type_tab_error            = make_builtin_type(vm, "TabError", vm->type_indentation_error, exc_flags);
    vm->type_unicode_translate_error = make_builtin_type(vm, "UnicodeTranslateError", vm->type_unicode_error, exc_flags);
    {
        CvmValue nv = make_cstr(vm, "UnsupportedOperation");
        CvmTuple *bases2 = cvm_tuple_new(vm, 2);
        cvm_incref(cvm_from_obj(vm->type_os_error));
        bases2->items[0] = cvm_from_obj(vm->type_os_error);
        cvm_incref(cvm_from_obj(vm->type_value_error));
        bases2->items[1] = cvm_from_obj(vm->type_value_error);
        vm->type_unsupported_operation = cvm_type_new(vm, nv, bases2, NULL, vm->type_type, exc_flags);
        CvmValue km = make_cstr(vm, "__module__");
        CvmValue kv = make_cstr(vm, "io");
        cvm_dict_set(vm, vm->type_unsupported_operation->dict, km, kv);
        cvm_decref(vm, km);
        cvm_decref(vm, kv);
        cvm_decref(vm, nv);
        cvm_decref(vm, cvm_from_obj(bases2));
    }

    /* Register types in builtins */
    register_builtin_type(vm, "object", vm->type_object);
    register_builtin_type(vm, "type", vm->type_type);
    register_builtin_type(vm, "int", vm->type_int);
    register_builtin_type(vm, "bool", vm->type_bool);
    register_builtin_type(vm, "float", vm->type_float);
    register_builtin_type(vm, "str", vm->type_str);
    register_builtin_type(vm, "tuple", vm->type_tuple);
    register_builtin_type(vm, "list", vm->type_list);
    register_builtin_type(vm, "dict", vm->type_dict);
    register_builtin_type(vm, "frozendict", vm->type_dict);
    {
        static const char *extra_warns[] = {"PendingDeprecationWarning", "SyntaxWarning", "ImportWarning",
                                            "ResourceWarning", "BytesWarning", "UnicodeWarning",
                                            "EncodingWarning"};
        for (size_t wi = 0; wi < sizeof(extra_warns) / sizeof(extra_warns[0]); wi++) {
            CvmType *wt = make_builtin_type(vm, extra_warns[wi], vm->type_warning, exc_flags);
            register_builtin_type(vm, extra_warns[wi], wt);
            cvm_decref(vm, cvm_from_obj(wt));
        }
    }
    register_builtin_type(vm, "complex", vm->type_complex);
    register_builtin_type(vm, "set", vm->type_set);
    register_builtin_type(vm, "frozenset", vm->type_frozenset);
    register_builtin_type(vm, "bytes", vm->type_bytes);
    register_builtin_type(vm, "bytearray", vm->type_bytearray);
    register_builtin_type(vm, "memoryview", vm->type_memoryview);
    register_builtin_type(vm, "slice", vm->type_slice);

    register_builtin_type(vm, "BaseExceptionGroup", vm->type_base_excgroup);
    register_builtin_type(vm, "ExceptionGroup", vm->type_excgroup);
    register_builtin_type(vm, "BaseException", vm->type_base_exception);
    register_builtin_type(vm, "Exception", vm->type_exception);
    register_builtin_type(vm, "LookupError", vm->type_lookup_error);
    register_builtin_type(vm, "IndexError", vm->type_index_error);
    register_builtin_type(vm, "KeyError", vm->type_key_error);
    register_builtin_type(vm, "ArithmeticError", vm->type_arithmetic_error);
    register_builtin_type(vm, "ZeroDivisionError", vm->type_zero_division_error);
    register_builtin_type(vm, "OverflowError", vm->type_overflow_error);
    register_builtin_type(vm, "AttributeError", vm->type_attribute_error);
    register_builtin_type(vm, "TypeError", vm->type_type_error);
    register_builtin_type(vm, "ValueError", vm->type_value_error);
    register_builtin_type(vm, "NameError", vm->type_name_error);
    register_builtin_type(vm, "UnboundLocalError", vm->type_unbound_local_error);
    register_builtin_type(vm, "StopIteration", vm->type_stop_iteration);
    register_builtin_type(vm, "RuntimeError", vm->type_runtime_error);
    register_builtin_type(vm, "RecursionError", vm->type_recursion_error);
    register_builtin_type(vm, "NotImplementedError", vm->type_not_implemented_error);
    register_builtin_type(vm, "AssertionError", vm->type_assertion_error);
    register_builtin_type(vm, "OSError", vm->type_os_error);
    register_builtin_type(vm, "IOError", vm->type_os_error);
    register_builtin_type(vm, "GeneratorExit", vm->type_generator_exit);
    register_builtin_type(vm, "ImportError", vm->type_import_error);
    register_builtin_type(vm, "ModuleNotFoundError", vm->type_module_not_found_error);
    register_builtin_type(vm, "SyntaxError", vm->type_syntax_error);
    register_builtin_type(vm, "SystemExit", vm->type_system_exit);
    register_builtin_type(vm, "KeyboardInterrupt", vm->type_keyboard_interrupt);
    register_builtin_type(vm, "EOFError", vm->type_eof_error);
    register_builtin_type(vm, "MemoryError", vm->type_memory_error);
    register_builtin_type(vm, "UnicodeError", vm->type_unicode_error);
    register_builtin_type(vm, "UnicodeDecodeError", vm->type_unicode_decode_error);
    register_builtin_type(vm, "UnicodeEncodeError", vm->type_unicode_encode_error);
    register_builtin_type(vm, "FileNotFoundError", vm->type_file_not_found_error);
    register_builtin_type(vm, "PermissionError", vm->type_permission_error);
    register_builtin_type(vm, "TimeoutError", vm->type_timeout_error);
    register_builtin_type(vm, "IOError", vm->type_os_error);
    register_builtin_type(vm, "EnvironmentError", vm->type_os_error);
    {
        const char *os_subs[] = {
            "BrokenPipeError", "ConnectionError", "ConnectionAbortedError",
            "ConnectionRefusedError", "ConnectionResetError", "FileExistsError",
            "IsADirectoryError", "NotADirectoryError", "InterruptedError",
            "BlockingIOError", "ChildProcessError", "ProcessLookupError",
        };
        for (size_t i = 0; i < sizeof(os_subs) / sizeof(os_subs[0]); i++) {
            CvmType *sub = make_builtin_type(vm, os_subs[i], vm->type_os_error, exc_flags);
            register_builtin_type(vm, os_subs[i], sub);
            cvm_decref(vm, cvm_from_obj(sub));
        }
    }
    register_builtin_type(vm, "StopAsyncIteration", vm->type_stop_async_iteration);
    register_builtin_type(vm, "Warning", vm->type_warning);
    register_builtin_type(vm, "DeprecationWarning", vm->type_deprecation_warning);
    register_builtin_type(vm, "UserWarning", vm->type_user_warning);
    register_builtin_type(vm, "RuntimeWarning", vm->type_runtime_warning);
    register_builtin_type(vm, "FutureWarning", vm->type_future_warning);
    register_builtin_type(vm, "BufferError", vm->type_buffer_error);
    register_builtin_type(vm, "FloatingPointError", vm->type_floating_point_error);
    register_builtin_type(vm, "ReferenceError", vm->type_reference_error);
    register_builtin_type(vm, "SystemError", vm->type_system_error);
    register_builtin_type(vm, "IndentationError", vm->type_indentation_error);
    register_builtin_type(vm, "TabError", vm->type_tab_error);
    register_builtin_type(vm, "UnicodeTranslateError", vm->type_unicode_translate_error);

    dict_set_cstr(vm, vm->builtins, "NotImplemented", CVM_NOT_IMPL);
    dict_set_cstr(vm, vm->builtins, "Ellipsis", CVM_ELLIPSIS);
    dict_set_cstr(vm, vm->builtins, "__debug__", CVM_TRUE);

    cvm_gen_register_methods(vm);
    cvm_iter_register_methods(vm);
    reg_obj_meth(vm, vm->type_mappingproxy, "__getitem__", mp_m_getitem);
    reg_obj_meth(vm, vm->type_mappingproxy, "__len__", mp_m_len);
    reg_obj_meth(vm, vm->type_mappingproxy, "__iter__", mp_m_iter);
    reg_obj_meth(vm, vm->type_mappingproxy, "__contains__", mp_m_contains);
    reg_obj_meth(vm, vm->type_mappingproxy, "get", mp_m_get);
    reg_obj_meth(vm, vm->type_mappingproxy, "keys", mp_m_keys);
    reg_obj_meth(vm, vm->type_mappingproxy, "values", mp_m_values);
    reg_obj_meth(vm, vm->type_mappingproxy, "items", mp_m_items);
    reg_obj_meth(vm, vm->type_mappingproxy, "copy", mp_m_copy);
    reg_obj_meth(vm, vm->type_mappingproxy, "__repr__", mp_m_repr);
    reg_obj_meth(vm, vm->type_mappingproxy, "__eq__", mp_m_eq);
    reg_obj_meth(vm, vm->type_mappingproxy, "__setitem__", mp_m_setitem);
    reg_obj_meth(vm, vm->type_mappingproxy, "__delitem__", mp_m_delitem);
    reg_obj_meth(vm, vm->type_mappingproxy, "__or__", mp_m_or);
    reg_obj_meth(vm, vm->type_mappingproxy, "__ror__", mp_m_ror);
    reg_obj_meth(vm, vm->type_mappingproxy, "__reversed__", mp_m_reversed);
    reg_class_getitem(vm, vm->type_mappingproxy);
    reg_obj_meth(vm, vm->type_union, "__eq__", union_m_eq);
    reg_obj_meth(vm, vm->type_union, "__hash__", union_m_hash);
    reg_obj_meth(vm, vm->type_union, "__repr__", union_m_repr);
    cvm_type_modified(vm, vm->type_union);
    reg_obj_meth(vm, vm->type_dynamic_class_attr, "__init__", dca_m_init);
    reg_obj_meth(vm, vm->type_dynamic_class_attr, "__get__", dca_m_get);
    reg_obj_meth(vm, vm->type_dynamic_class_attr, "__set__", dca_m_set);
    reg_obj_meth(vm, vm->type_dynamic_class_attr, "__delete__", dca_m_delete);
    reg_obj_meth(vm, vm->type_dynamic_class_attr, "getter", dca_m_getter);
    cvm_excgroup_register_methods(vm);
    cvm_bytes_register_methods(vm);
    cvm_async_register_methods(vm);

    /* Register __new__ on object, type, and subclassable builtins */
    reg_type_new(vm, vm->type_object, builtin_object_new);
    reg_obj_meth(vm, vm->type_object, "__init__", object_m_init);
    reg_obj_meth(vm, vm->type_object, "__repr__", object_m_repr);
    reg_obj_meth(vm, vm->type_object, "__str__", object_m_str);
    reg_obj_meth(vm, vm->type_base_exception, "__repr__", baseexc_m_repr);
    reg_obj_meth(vm, vm->type_base_exception, "__str__", baseexc_m_str);
    reg_obj_meth(vm, vm->type_base_exception, "__init__", baseexc_m_init);
    reg_obj_meth(vm, vm->type_os_error, "__init__", oserror_m_init);
    reg_obj_meth(vm, vm->type_os_error, "__str__", oserror_m_str);
    reg_obj_meth(vm, vm->type_base_exception, "__reduce__", baseexc_m_reduce);
    reg_obj_meth(vm, vm->type_base_exception, "with_traceback", cvm_exc_with_traceback);
    reg_obj_meth(vm, vm->type_base_exception, "add_note", cvm_exc_add_note);
    {
        CvmType *vtypes_a[] = {
            vm->type_int, vm->type_bool, vm->type_float, vm->type_str,
            vm->type_list, vm->type_tuple,
        };
        for (size_t i = 0; i < sizeof(vtypes_a) / sizeof(vtypes_a[0]); i++) {
            reg_obj_meth(vm, vtypes_a[i], "__repr__", builtin_val_repr);
        }
        CvmType *vtypes_b[] = {
            vm->type_dict, vm->type_set, vm->type_frozenset,
            vm->type_bytes, vm->type_bytearray,
        };
        for (size_t i = 0; i < sizeof(vtypes_b) / sizeof(vtypes_b[0]); i++) {
            reg_obj_meth(vm, vtypes_b[i], "__repr__", builtin_val_repr);
        }
        reg_obj_meth(vm, vm->type_str, "__str__", builtin_val_str);
        reg_obj_meth(vm, vm->type_bytes, "__str__", builtin_val_str);
        CvmType *itypes[] = {
            vm->type_str, vm->type_list, vm->type_tuple, vm->type_dict,
            vm->type_set, vm->type_frozenset, vm->type_bytes, vm->type_bytearray,
        };
        for (size_t i = 0; i < sizeof(itypes) / sizeof(itypes[0]); i++) {
            reg_obj_meth(vm, itypes[i], "__iter__", builtin_val_iter);
            reg_obj_meth(vm, itypes[i], "__len__", builtin_val_len);
        }
    }
    reg_obj_meth(vm, vm->type_object, "__eq__", object_m_eq);
    reg_obj_meth(vm, vm->type_object, "__ne__", object_m_ne);
    reg_obj_meth(vm, vm->type_object, "__hash__", object_m_hash);
    reg_obj_meth(vm, vm->type_object, "__format__", object_m_format);
    reg_obj_meth(vm, vm->type_object, "__reduce__", object_m_reduce_ex);
    reg_obj_meth(vm, vm->type_object, "__reduce_ex__", object_m_reduce_ex);
    reg_obj_meth(vm, vm->type_object, "__setattr__", object_m_setattr);
    reg_obj_meth(vm, vm->type_object, "__delattr__", object_m_delattr);
    reg_obj_meth(vm, vm->type_object, "__getattribute__", object_m_getattribute);
    {
    reg_obj_meth(vm, vm->type_object, "__ge__", object_m_ordering);
    reg_obj_meth(vm, vm->type_object, "__gt__", object_m_ordering);
    reg_obj_meth(vm, vm->type_object, "__le__", object_m_ordering);
    reg_obj_meth(vm, vm->type_object, "__lt__", object_m_ordering);
    reg_obj_meth(vm, vm->type_object, "__dir__", object_m_dir);
    reg_obj_meth(vm, vm->type_object, "__sizeof__", object_m_sizeof);
    reg_obj_meth(vm, vm->type_object, "__getstate__", object_m_getstate);
    }
    {
        CvmValue kcls = make_cstr(vm, "__class__");
        CvmValue kfn = make_cstr(vm, "__class__");
        CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, object_m_get_class, kfn);
        CvmProperty *pr = cvm_property_new(vm, cvm_from_obj(bf), CVM_NONE, CVM_NONE, CVM_NONE);
        vm->object_class_descr = cvm_from_obj(pr);
        cvm_dict_set(vm, vm->type_object->dict, kcls, cvm_from_obj(pr));
        cvm_decref(vm, cvm_from_obj(pr));
        cvm_decref(vm, cvm_from_obj(bf));
        cvm_decref(vm, kcls);
        cvm_decref(vm, kfn);
        CvmValue kdoc = make_cstr(vm, "__doc__");
        const char *odoc =
            "The base class of the class hierarchy.\n\n"
            "When called, it accepts no arguments and returns a new featureless\n"
            "instance that has no instance attributes but has a docstring.\n";
        CvmValue docv = cvm_string_new(vm, odoc, (uint32_t)strlen(odoc));
        cvm_dict_set(vm, vm->type_object->dict, kdoc, docv);
        cvm_decref(vm, docv);
        cvm_decref(vm, kdoc);
    }
    {
        CvmValue kis = make_cstr(vm, "__init_subclass__");
        CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, object_m_init_subclass, kis);
        CvmClassMethod *cm = cvm_classmethod_new(vm, cvm_from_obj(bf));
        cvm_dict_set(vm, vm->type_object->dict, kis, cvm_from_obj(cm));
        cvm_decref(vm, cvm_from_obj(cm));
        cvm_decref(vm, cvm_from_obj(bf));
        cvm_decref(vm, kis);
    }
    {
        CvmValue ksh = make_cstr(vm, "__subclasshook__");
        CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, object_m_subclasshook, ksh);
        CvmClassMethod *cm = cvm_classmethod_new(vm, cvm_from_obj(bf));
        cvm_dict_set(vm, vm->type_object->dict, ksh, cvm_from_obj(cm));
        cvm_decref(vm, cvm_from_obj(cm));
        cvm_decref(vm, cvm_from_obj(bf));
        cvm_decref(vm, ksh);
    }
    reg_type_new(vm, vm->type_type, builtin_type_new);
    reg_obj_meth(vm, vm->type_type, "__call__", type_m_call);
    reg_obj_meth(vm, vm->type_type, "__init__", type_m_init);
    reg_obj_meth(vm, vm->type_type, "__subclasses__", type_m_subclasses);
    reg_obj_meth(vm, vm->type_type, "__instancecheck__", type_m_instancecheck);
    reg_obj_meth(vm, vm->type_type, "__subclasscheck__", type_m_subclasscheck);
    reg_obj_meth(vm, vm->type_type, "mro", type_m_mro);
    {
        CvmValue kp = make_cstr(vm, "__prepare__");
        CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, type_m_prepare, kp);
        CvmClassMethod *cm = cvm_classmethod_new(vm, cvm_from_obj(bf));
        cvm_dict_set(vm, vm->type_type->dict, kp, cvm_from_obj(cm));
        cvm_decref(vm, cvm_from_obj(cm));
        cvm_decref(vm, cvm_from_obj(bf));
        cvm_decref(vm, kp);
    }
    {
        CvmValue ka = make_cstr(vm, "__annotations__");
        CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, type_m_annotations_get, ka);
        CvmProperty *pr = cvm_property_new(vm, cvm_from_obj(bf), CVM_NONE, CVM_NONE, CVM_NONE);
        cvm_dict_set(vm, vm->type_type->dict, ka, cvm_from_obj(pr));
        cvm_decref(vm, cvm_from_obj(pr));
        cvm_decref(vm, cvm_from_obj(bf));
        cvm_decref(vm, ka);
    }
    {
        CvmValue km = make_cstr(vm, "__mro__");
        CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, type_m_mro_get, km);
        CvmProperty *pr = cvm_property_new(vm, cvm_from_obj(bf), CVM_NONE, CVM_NONE, CVM_NONE);
        pr->owner = cvm_from_obj(vm->type_type);
        cvm_incref(pr->owner);
        cvm_dict_set(vm, vm->type_type->dict, km, cvm_from_obj(pr));
        cvm_decref(vm, cvm_from_obj(pr));
        cvm_decref(vm, cvm_from_obj(bf));
        cvm_decref(vm, km);
    }
    {
        CvmValue kd = make_cstr(vm, "__dict__");
        CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, type_m_dict_get, kd);
        CvmProperty *pr = cvm_property_new(vm, cvm_from_obj(bf), CVM_NONE, CVM_NONE, CVM_NONE);
        pr->owner = cvm_from_obj(vm->type_type);
        cvm_incref(pr->owner);
        cvm_dict_set(vm, vm->type_type->dict, kd, cvm_from_obj(pr));
        cvm_decref(vm, cvm_from_obj(pr));
        cvm_decref(vm, cvm_from_obj(bf));
        cvm_decref(vm, kd);
    }
    reg_type_new(vm, vm->type_str, builtin_str_new);
    reg_type_new(vm, vm->type_int, builtin_int_new);
    reg_type_new(vm, vm->type_float, builtin_float_new);
    reg_type_new(vm, vm->type_tuple, builtin_tuple_new);
    reg_type_new(vm, vm->type_bytes, builtin_bytes_new);
    reg_type_new(vm, vm->type_list, builtin_list_new);
    reg_type_new(vm, vm->type_dict, builtin_dict_new);
    reg_type_new(vm, vm->type_set, builtin_set_new);
    reg_type_new(vm, vm->type_frozenset, builtin_frozenset_new);
    reg_type_new(vm, vm->type_defaultdict, builtin_dict_new);
    reg_type_new(vm, vm->type_deque, builtin_deque_new);
    reg_type_new(vm, vm->type_stringio, builtin_stringio_new);
    reg_type_new(vm, vm->type_bytesio, builtin_bytesio_new);
    reg_type_new(vm, vm->type_property, builtin_property_new);
    reg_obj_meth(vm, vm->type_function, "__get__", descr_m_get);
    reg_obj_meth(vm, vm->type_function, "__call__", callable_m_call);
    reg_obj_meth(vm, vm->type_bound_method, "__call__", callable_m_call);
    reg_obj_meth(vm, vm->type_builtin_function, "__call__", callable_m_call);
    reg_obj_meth(vm, vm->type_method_descriptor, "__call__", callable_m_call);
    reg_obj_meth(vm, vm->type_method_descriptor, "__get__", descr_m_get);
    reg_obj_meth(vm, vm->type_staticmethod, "__get__", descr_m_get);
    reg_obj_meth(vm, vm->type_classmethod, "__get__", descr_m_get);
    reg_obj_meth(vm, vm->type_property, "__get__", descr_m_get);
    reg_obj_meth(vm, vm->type_property, "__set__", prop_m_set);
    reg_obj_meth(vm, vm->type_property, "__delete__", prop_m_delete);
    reg_obj_meth(vm, vm->type_member_descriptor, "__get__", descr_m_get);
    reg_obj_meth(vm, vm->type_member_descriptor, "__set__", prop_m_set);
    reg_obj_meth(vm, vm->type_member_descriptor, "__delete__", prop_m_delete);
    {
        CvmValue ki = make_cstr(vm, "__init__");
        CvmMethodDescr *md = cvm_method_descr_new(vm, builtin_dict_init, ki, vm->type_dict);
        cvm_dict_set(vm, vm->type_dict->dict, ki, cvm_from_obj(md));
        cvm_decref(vm, cvm_from_obj(md));
        cvm_decref(vm, ki);
    }
    {
        CvmValue ki = make_cstr(vm, "__init__");
        CvmMethodDescr *md = cvm_method_descr_new(vm, builtin_list_init, ki, vm->type_list);
        cvm_dict_set(vm, vm->type_list->dict, ki, cvm_from_obj(md));
        cvm_decref(vm, cvm_from_obj(md));
        cvm_decref(vm, ki);
    }
    reg_type_new(vm, vm->type_complex, builtin_complex_new);
    reg_obj_meth(vm, vm->type_complex, "__add__", cx_m_add);
    reg_obj_meth(vm, vm->type_complex, "__radd__", cx_m_radd);
    reg_obj_meth(vm, vm->type_complex, "__sub__", cx_m_sub);
    reg_obj_meth(vm, vm->type_complex, "__rsub__", cx_m_rsub);
    reg_obj_meth(vm, vm->type_complex, "__mul__", cx_m_mul);
    reg_obj_meth(vm, vm->type_complex, "__rmul__", cx_m_rmul);
    reg_obj_meth(vm, vm->type_complex, "__truediv__", cx_m_div);
    reg_obj_meth(vm, vm->type_complex, "__rtruediv__", cx_m_rdiv);
    reg_obj_meth(vm, vm->type_complex, "__eq__", cx_m_eq);
    reg_obj_meth(vm, vm->type_complex, "__ne__", cx_m_ne);
    reg_obj_meth(vm, vm->type_complex, "__neg__", cx_m_neg);
    reg_obj_meth(vm, vm->type_complex, "__pos__", cx_m_pos);
    reg_obj_meth(vm, vm->type_complex, "__abs__", cx_m_abs);
    reg_obj_meth(vm, vm->type_complex, "__bool__", cx_m_bool);
    reg_obj_meth(vm, vm->type_complex, "__complex__", cx_m_complex);
    reg_obj_meth(vm, vm->type_complex, "conjugate", cx_m_conjugate);
    reg_obj_meth(vm, vm->type_complex, "__repr__", cx_m_repr);
    reg_obj_meth(vm, vm->type_complex, "__str__", cx_m_repr);
    cvm_type_modified(vm, vm->type_complex);
    vm->type_module->tp_call = ctor_module;
    reg_obj_meth(vm, vm->type_module, "__init__", module_m_init);
    reg_obj_meth(vm, vm->type_module, "__repr__", module_m_repr);
    reg_obj_meth(vm, vm->type_module, "__str__", module_m_repr);
    cvm_type_modified(vm, vm->type_module);
    reg_obj_meth(vm, vm->type_simple_namespace, "__init__", sn_m_init);
    reg_obj_meth(vm, vm->type_simple_namespace, "__repr__", sn_m_repr);
    reg_obj_meth(vm, vm->type_simple_namespace, "__eq__", sn_m_eq);
    cvm_type_modified(vm, vm->type_simple_namespace);
    reg_obj_meth(vm, vm->type_defaultdict, "__init__", ddict_m_init);
    reg_obj_meth(vm, vm->type_defaultdict, "__missing__", ddict_m_missing);
    reg_obj_meth(vm, vm->type_defaultdict, "__repr__", ddict_m_repr);
    {
        CvmValue kdf0 = make_cstr(vm, "default_factory");
        cvm_dict_set(vm, vm->type_defaultdict->dict, kdf0, CVM_NONE);
        cvm_decref(vm, kdf0);
    }

    /* Register PEP 585 __class_getitem__ on builtin generic types */
    reg_type_new(vm, vm->type_generic_alias, generic_alias_new);
    reg_obj_meth(vm, vm->type_generic_alias, "__getitem__", generic_alias_getitem);
    reg_obj_meth(vm, vm->type_generic_alias, "__call__", generic_alias_call);
    reg_obj_meth(vm, vm->type_generic_alias, "__or__", generic_alias_or);
    reg_obj_meth(vm, vm->type_generic_alias, "__ror__", generic_alias_ror);
    reg_obj_meth(vm, vm->type_generic_alias, "__mro_entries__", generic_alias_mro_entries);
    reg_obj_meth(vm, vm->type_generic_alias, "__getattr__", generic_alias_getattr);
    vm->type_generic_alias->tp_flags &= ~CVM_TPFLAG_DEFAULT_GETATTR;
    reg_obj_meth(vm, vm->type_frame, "clear", frame_m_clear);
    {
        static const char *const code_attrs[] = {
            "co_name", "co_qualname", "co_filename", "co_firstlineno",
            "co_argcount", "co_posonlyargcount", "co_kwonlyargcount",
            "co_nlocals", "co_stacksize", "co_flags", "co_code", "co_consts",
            "co_names", "co_varnames", "co_freevars", "co_cellvars",
            "co_linetable", "co_exceptiontable",
        };
        for (size_t ci = 0; ci < sizeof(code_attrs) / sizeof(code_attrs[0]); ci++) {
            reg_obj_meth(vm, vm->type_code, code_attrs[ci], code_m_attr_stub);
        }
        reg_obj_meth(vm, vm->type_code, "co_positions", code_m_co_positions);
        reg_obj_meth(vm, vm->type_code, "replace", code_m_replace);
        cvm_type_modified(vm, vm->type_code);
    }
    reg_obj_meth(vm, vm->type_template, "__repr__", template_m_repr);
    reg_obj_meth(vm, vm->type_template, "__iter__", template_m_iter);
    reg_obj_meth(vm, vm->type_interpolation, "__repr__", interpolation_m_repr);
    reg_class_getitem(vm, vm->type_deque);
    reg_class_getitem(vm, vm->type_list);
    reg_class_getitem(vm, vm->type_dict);
    reg_class_getitem(vm, vm->type_tuple);
    reg_class_getitem(vm, vm->type_set);
    reg_class_getitem(vm, vm->type_frozenset);
    reg_class_getitem(vm, vm->type_type);
    reg_class_getitem(vm, vm->type_base_excgroup);
    reg_class_getitem(vm, vm->type_excgroup);

    /* Register descriptor & attribute builtins */
    register_builtin_type(vm, "staticmethod", vm->type_staticmethod);
    register_builtin_type(vm, "classmethod", vm->type_classmethod);
    register_builtin_type(vm, "property", vm->type_property);
    register_builtin_type(vm, "super", vm->type_super);
    register_builtin_fn(vm, "isinstance", builtin_isinstance);
    vm->builtin_isinstance_fn = builtin_isinstance;
    register_builtin_fn(vm, "issubclass", builtin_issubclass);
    register_builtin_fn(vm, "getattr", builtin_getattr);
    vm->builtin_getattr_fn = builtin_getattr;
    register_builtin_fn(vm, "setattr", builtin_setattr);
    register_builtin_fn(vm, "delattr", builtin_delattr);
    register_builtin_fn(vm, "hasattr", builtin_hasattr);

    {
        CvmType *unhashables[6] = {
            vm->type_list, vm->type_dict, vm->type_set,
            vm->type_bytearray, vm->type_dict_keys, vm->type_dict_items,
        };
        CvmValue kh = make_cstr(vm, "__hash__");
        for (int i = 0; i < 6; i++) {
            cvm_dict_set(vm, unhashables[i]->dict, kh, CVM_NONE);
            cvm_type_modified(vm, unhashables[i]);
        }
        cvm_decref(vm, kh);
    }
    vm->str___contains__ = cvm_string_new_ascii(vm, "__contains__", 12);
    vm->ast_module = CVM_UNBOUND;
    vm->ast_load_singleton = CVM_UNBOUND;
    vm->ast_uadd_singleton = CVM_UNBOUND;
    vm->ast_usub_singleton = CVM_UNBOUND;
    vm->ast_add_singleton = CVM_UNBOUND;
    vm->ast_sub_singleton = CVM_UNBOUND;
}

#define RELEASE_TYPE_SLOT(vm, field)                           \
    do {                                                       \
        if ((vm)->field != NULL) {                             \
            CvmType *_t = (vm)->field;                         \
            (vm)->field = NULL;                                \
            cvm_decref((vm), cvm_from_obj(_t));                \
        }                                                      \
    } while (0)

void cvm_types_destroy(CvmVM *vm) {
    RELEASE_TYPE_SLOT(vm, type_future_warning);
    RELEASE_TYPE_SLOT(vm, type_runtime_warning);
    RELEASE_TYPE_SLOT(vm, type_user_warning);
    RELEASE_TYPE_SLOT(vm, type_deprecation_warning);
    RELEASE_TYPE_SLOT(vm, type_warning);
    RELEASE_TYPE_SLOT(vm, type_stop_async_iteration);
    RELEASE_TYPE_SLOT(vm, type_timeout_error);
    RELEASE_TYPE_SLOT(vm, type_permission_error);
    RELEASE_TYPE_SLOT(vm, type_file_not_found_error);
    RELEASE_TYPE_SLOT(vm, type_unicode_encode_error);
    RELEASE_TYPE_SLOT(vm, type_unicode_decode_error);
    RELEASE_TYPE_SLOT(vm, type_unicode_error);
    RELEASE_TYPE_SLOT(vm, type_memory_error);
    RELEASE_TYPE_SLOT(vm, type_eof_error);
    RELEASE_TYPE_SLOT(vm, type_keyboard_interrupt);
    RELEASE_TYPE_SLOT(vm, type_system_exit);
    RELEASE_TYPE_SLOT(vm, type_syntax_error);
    RELEASE_TYPE_SLOT(vm, type_module_not_found_error);
    RELEASE_TYPE_SLOT(vm, type_import_error);
    RELEASE_TYPE_SLOT(vm, type_classmethod);
    RELEASE_TYPE_SLOT(vm, type_union);
    RELEASE_TYPE_SLOT(vm, type_super);
    RELEASE_TYPE_SLOT(vm, type_generic_alias);
    RELEASE_TYPE_SLOT(vm, type_thread_local);
    RELEASE_TYPE_SLOT(vm, type_template);
    RELEASE_TYPE_SLOT(vm, type_interpolation);
    RELEASE_TYPE_SLOT(vm, type_base_excgroup);
    RELEASE_TYPE_SLOT(vm, type_excgroup);
    RELEASE_TYPE_SLOT(vm, type_bound_method);
    RELEASE_TYPE_SLOT(vm, type_builtin_function);
    RELEASE_TYPE_SLOT(vm, type_method_descriptor);
    RELEASE_TYPE_SLOT(vm, type_cell);
    RELEASE_TYPE_SLOT(vm, type_mappingproxy);
    RELEASE_TYPE_SLOT(vm, type_dynamic_class_attr);
    RELEASE_TYPE_SLOT(vm, type_staticmethod);
    RELEASE_TYPE_SLOT(vm, type_property);
    RELEASE_TYPE_SLOT(vm, type_async_gen);
    RELEASE_TYPE_SLOT(vm, type_coroutine);
    RELEASE_TYPE_SLOT(vm, type_memoryview);
    RELEASE_TYPE_SLOT(vm, type_bytearray);
    RELEASE_TYPE_SLOT(vm, type_bytes);
    RELEASE_TYPE_SLOT(vm, type_traceback);
    RELEASE_TYPE_SLOT(vm, type_frame);
    RELEASE_TYPE_SLOT(vm, type_code);
    RELEASE_TYPE_SLOT(vm, type_generator_exit);
    RELEASE_TYPE_SLOT(vm, type_os_error);
    RELEASE_TYPE_SLOT(vm, type_assertion_error);
    RELEASE_TYPE_SLOT(vm, type_not_implemented_error);
    RELEASE_TYPE_SLOT(vm, type_recursion_error);
    RELEASE_TYPE_SLOT(vm, type_runtime_error);
    RELEASE_TYPE_SLOT(vm, type_stop_iteration);
    RELEASE_TYPE_SLOT(vm, type_unbound_local_error);
    RELEASE_TYPE_SLOT(vm, type_name_error);
    RELEASE_TYPE_SLOT(vm, type_value_error);
    RELEASE_TYPE_SLOT(vm, type_type_error);
    RELEASE_TYPE_SLOT(vm, type_attribute_error);
    RELEASE_TYPE_SLOT(vm, type_overflow_error);
    RELEASE_TYPE_SLOT(vm, type_zero_division_error);
    RELEASE_TYPE_SLOT(vm, type_arithmetic_error);
    RELEASE_TYPE_SLOT(vm, type_key_error);
    RELEASE_TYPE_SLOT(vm, type_index_error);
    RELEASE_TYPE_SLOT(vm, type_lookup_error);
    RELEASE_TYPE_SLOT(vm, type_exception);
    RELEASE_TYPE_SLOT(vm, type_base_exception);

    if (vm->placeholder_singleton != 0 && vm->placeholder_singleton != CVM_UNBOUND) {
        CvmValue ps = vm->placeholder_singleton;
        vm->placeholder_singleton = CVM_UNBOUND;
        cvm_decref(vm, ps);
    }
    if (vm->lru_kwd_mark != 0 && vm->lru_kwd_mark != CVM_UNBOUND) {
        CvmValue km = vm->lru_kwd_mark;
        vm->lru_kwd_mark = CVM_UNBOUND;
        cvm_decref(vm, km);
    }
    if (vm->str___contains__ != 0 && vm->str___contains__ != CVM_UNBOUND) {
        CvmValue sc = vm->str___contains__;
        vm->str___contains__ = CVM_UNBOUND;
        cvm_decref(vm, sc);
    }
    cvm_ast_destroy(vm);
    RELEASE_TYPE_SLOT(vm, type_placeholder);
    RELEASE_TYPE_SLOT(vm, type_lru_cache);
    RELEASE_TYPE_SLOT(vm, type_partial);
    RELEASE_TYPE_SLOT(vm, type_weakref_ref);
    RELEASE_TYPE_SLOT(vm, type_weakref_proxy);
    RELEASE_TYPE_SLOT(vm, type_lazy_import);
    RELEASE_TYPE_SLOT(vm, type_datetime);
    RELEASE_TYPE_SLOT(vm, type_time);
    RELEASE_TYPE_SLOT(vm, type_date);
    RELEASE_TYPE_SLOT(vm, type_timezone);
    RELEASE_TYPE_SLOT(vm, type_tzinfo);
    RELEASE_TYPE_SLOT(vm, type_timedelta);
    RELEASE_TYPE_SLOT(vm, type_json_encoder);
    RELEASE_TYPE_SLOT(vm, type_json_scanner);
    RELEASE_TYPE_SLOT(vm, type_sre_scanner);
    RELEASE_TYPE_SLOT(vm, type_sre_match);
    RELEASE_TYPE_SLOT(vm, type_sre_pattern);
    RELEASE_TYPE_SLOT(vm, type_module);
    RELEASE_TYPE_SLOT(vm, type_iter);
    RELEASE_TYPE_SLOT(vm, type_defaultdict);
    RELEASE_TYPE_SLOT(vm, type_deque);
    RELEASE_TYPE_SLOT(vm, type_member_descriptor);
    RELEASE_TYPE_SLOT(vm, type_unsupported_operation);
    RELEASE_TYPE_SLOT(vm, type_bytesio);
    RELEASE_TYPE_SLOT(vm, type_stringio);
    RELEASE_TYPE_SLOT(vm, type_bufferediobase);
    RELEASE_TYPE_SLOT(vm, type_textiobase);
    RELEASE_TYPE_SLOT(vm, type_rawiobase);
    RELEASE_TYPE_SLOT(vm, type_iobase);
    RELEASE_TYPE_SLOT(vm, type_simple_namespace);
    RELEASE_TYPE_SLOT(vm, type_dict_items);
    RELEASE_TYPE_SLOT(vm, type_dict_values);
    RELEASE_TYPE_SLOT(vm, type_dict_keys);
    vm->type_dict_view = NULL;
    RELEASE_TYPE_SLOT(vm, type_slice);
    RELEASE_TYPE_SLOT(vm, type_range);
    RELEASE_TYPE_SLOT(vm, type_none);
    RELEASE_TYPE_SLOT(vm, type_generator);
    RELEASE_TYPE_SLOT(vm, type_function);
    RELEASE_TYPE_SLOT(vm, type_frozenset);
    RELEASE_TYPE_SLOT(vm, type_set);
    RELEASE_TYPE_SLOT(vm, type_dict);
    RELEASE_TYPE_SLOT(vm, type_list);
    RELEASE_TYPE_SLOT(vm, type_tuple);
    RELEASE_TYPE_SLOT(vm, type_str);
    RELEASE_TYPE_SLOT(vm, type_float);
    RELEASE_TYPE_SLOT(vm, type_complex);
    RELEASE_TYPE_SLOT(vm, type_bool);
    RELEASE_TYPE_SLOT(vm, type_int);
    RELEASE_TYPE_SLOT(vm, type_type);
    RELEASE_TYPE_SLOT(vm, type_object);
}

#undef RELEASE_TYPE_SLOT

static void immortalize_type_and_methods(CvmVM *vm, CvmType *t) {
    if (t == NULL) {
        return;
    }
    cvm_immortalize(vm, &t->hdr);
    if (t->dict != NULL) {
        uint32_t n = cvm_dict_nentries(t->dict);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (cvm_dict_entry_at_idx(t->dict, i, &k, &v) && cvm_is_obj(v)) {
                uint8_t kind = cvm_as_obj(v)->kind;
                if (kind == CVM_OBJ_METHOD_DESCR || kind == CVM_OBJ_BUILTIN_FN) {
                    cvm_immortalize(vm, cvm_as_obj(v));
                }
            }
        }
    }
}

void cvm_immortalize_vm_singletons(CvmVM *vm) {
    CvmType *types[] = {
        vm->type_object, vm->type_type, vm->type_int, vm->type_bool,
        vm->type_float, vm->type_complex, vm->type_str, vm->type_tuple, vm->type_list,
        vm->type_dict, vm->type_set, vm->type_frozenset, vm->type_function,
        vm->type_generator, vm->type_none, vm->type_range, vm->type_slice,
        vm->type_dict_keys, vm->type_dict_values, vm->type_dict_items, vm->type_defaultdict,
        vm->type_deque, vm->type_iobase, vm->type_rawiobase, vm->type_textiobase, vm->type_bufferediobase,
        vm->type_stringio, vm->type_bytesio, vm->type_unsupported_operation,
        vm->type_iter, vm->type_module, vm->type_bytes,
        vm->type_bytearray, vm->type_memoryview, vm->type_coroutine, vm->type_lazy_import, vm->type_async_gen,
        vm->type_sre_pattern, vm->type_sre_match, vm->type_sre_scanner,
        vm->type_json_scanner, vm->type_json_encoder, vm->type_partial,
        vm->type_lru_cache, vm->type_placeholder,
        vm->type_tzinfo, vm->type_timezone, vm->type_timedelta,
        vm->type_date, vm->type_time, vm->type_datetime,
        vm->type_property, vm->type_member_descriptor, vm->type_staticmethod, vm->type_classmethod,
        vm->type_union, vm->type_super, vm->type_generic_alias, vm->type_thread_local, vm->type_bound_method, vm->type_builtin_function, vm->type_method_descriptor, vm->type_cell,
        vm->type_mappingproxy, vm->type_dynamic_class_attr, vm->type_simple_namespace,
        vm->type_template, vm->type_interpolation,
        vm->type_base_exception, vm->type_exception, vm->type_base_excgroup, vm->type_excgroup,
        vm->type_lookup_error,
        vm->type_index_error, vm->type_key_error, vm->type_arithmetic_error,
        vm->type_zero_division_error, vm->type_overflow_error, vm->type_attribute_error,
        vm->type_type_error, vm->type_value_error, vm->type_name_error,
        vm->type_unbound_local_error, vm->type_stop_iteration, vm->type_runtime_error,
        vm->type_recursion_error, vm->type_not_implemented_error, vm->type_assertion_error,
        vm->type_os_error, vm->type_generator_exit, vm->type_traceback, vm->type_frame, vm->type_code,
        vm->type_import_error, vm->type_module_not_found_error, vm->type_syntax_error,
        vm->type_system_exit, vm->type_keyboard_interrupt, vm->type_eof_error,
        vm->type_memory_error, vm->type_unicode_error, vm->type_unicode_decode_error,
        vm->type_unicode_encode_error, vm->type_file_not_found_error,
        vm->type_permission_error, vm->type_timeout_error,
        vm->type_stop_async_iteration, vm->type_warning, vm->type_deprecation_warning,
        vm->type_user_warning, vm->type_runtime_warning, vm->type_future_warning,
        vm->type_buffer_error, vm->type_floating_point_error, vm->type_reference_error,
        vm->type_system_error, vm->type_indentation_error, vm->type_tab_error,
        vm->type_unicode_translate_error,
    };
    for (size_t i = 0; i < sizeof(types) / sizeof(types[0]); i++) {
        immortalize_type_and_methods(vm, types[i]);
    }
    if (vm->builtins != NULL) {
        uint32_t n = cvm_dict_nentries(vm->builtins);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (cvm_dict_entry_at_idx(vm->builtins, i, &k, &v) && cvm_is_obj(v)) {
                uint8_t kind = cvm_as_obj(v)->kind;
                if (kind == CVM_OBJ_BUILTIN_FN || kind == CVM_OBJ_TYPE) {
                    cvm_immortalize(vm, cvm_as_obj(v));
                }
            }
        }
    }
    if (cvm_is_obj(vm->placeholder_singleton)) {
        cvm_immortalize(vm, cvm_as_obj(vm->placeholder_singleton));
    }
    if (cvm_is_obj(vm->lru_kwd_mark)) {
        cvm_immortalize(vm, cvm_as_obj(vm->lru_kwd_mark));
    }
    if (cvm_is_obj(vm->str___contains__)) {
        cvm_as_obj(vm->str___contains__)->flags |= CVM_FLAG_INTERNED;
        cvm_immortalize(vm, cvm_as_obj(vm->str___contains__));
    }
}
