//go:build cvm && cgo

#include "cvm_val.h"

#include <stdio.h>
#include <stdlib.h>

/* --- Small helpers --- */

static CvmValue make_cstr(CvmVM *vm, const char *s) {
    return cvm_string_new(vm, s, (uint32_t)strlen(s));
}

static bool val_eq_cstr(CvmValue v, const char *s) {
    size_t len = strlen(s);
    if (cvm_is_sstr(v)) {
        if (cvm_sstr_len(v) != len) return false;
        char buf[7];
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

/* --- Non-GC leaf & GC descriptor constructors --- */

CvmBuiltinFn *cvm_builtin_fn_new(CvmVM *vm, CvmNativeFn fn, CvmValue name) {
    uint8_t cls = 0;
    CvmBuiltinFn *b = (CvmBuiltinFn *)cvm_raw_alloc(&vm->alloc, sizeof(CvmBuiltinFn), &cls);
    cvm_hdr_init(&b->hdr, CVM_OBJ_BUILTIN_FN, 0, cls, 0);
    b->fn = fn;
    b->name = name;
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
    cvm_incref(fget);
    cvm_incref(fset);
    cvm_incref(fdel);
    cvm_incref(doc);
    cvm_gc_track(vm, &p->hdr);
    return p;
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
    cvm_gc_track(vm, &m->hdr);
    return m;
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
    uint16_t n = t->bases->hdr.aux;
    for (uint16_t i = 0; i < n; i++) {
        CvmValue bv = t->bases->items[i];
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_TYPE) {
            type_unregister_subclass((CvmType *)cvm_as_obj(bv), t);
        }
    }
}

/* --- C3 MRO Linearization --- */

bool cvm_type_compute_mro(CvmVM *vm, CvmType *t) {
    uint16_t nbases = (t->bases != NULL) ? t->bases->hdr.aux : 0;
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
    uint32_t nseqs = (uint32_t)nbases + 1U;
    CvmType ***seqs = (CvmType ***)calloc(nseqs, sizeof(CvmType **));
    uint32_t *lens = (uint32_t *)calloc(nseqs, sizeof(uint32_t));
    uint32_t *pos = (uint32_t *)calloc(nseqs, sizeof(uint32_t));
    if (!seqs || !lens || !pos) abort();

    uint32_t max_out = 1;
    for (uint16_t i = 0; i < nbases; i++) {
        CvmValue bv = t->bases->items[i];
        if (!cvm_is_obj(bv) || cvm_as_obj(bv)->kind != CVM_OBJ_TYPE) {
            free(seqs); free(lens); free(pos);
            cvm_set_exception(vm, "TypeError", "base must be a type");
            return false;
        }
        CvmType *b = (CvmType *)cvm_as_obj(bv);
        uint32_t blen = (b->mro != NULL) ? (uint32_t)b->mro->hdr.aux : 1U;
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

    seqs[nbases] = (CvmType **)malloc((size_t)nbases * sizeof(CvmType *));
    if (!seqs[nbases]) abort();
    for (uint16_t i = 0; i < nbases; i++) {
        seqs[nbases][i] = (CvmType *)cvm_as_obj(t->bases->items[i]);
    }
    lens[nbases] = nbases;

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
        CvmTuple *mro = cvm_tuple_new(vm, (uint16_t)out_len);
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
    free(seqs);
    free(lens);
    free(pos);
    free(out);
    return ok;
}

static void type_refresh_flags(CvmVM *vm, CvmType *t) {
    bool custom_getattr = false;
    bool custom_setattr = false;
    bool custom_delattr = false;

    if (t->mro != NULL) {
        uint16_t n = t->mro->hdr.aux;
        for (uint16_t i = 0; i < n; i++) {
            CvmType *c = (CvmType *)cvm_as_obj(t->mro->items[i]);
            if (c == vm->type_object || c->dict == NULL) continue;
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
}

static bool init_type_slots(CvmVM *vm, CvmType *t, CvmValue slots_val) {
    uint16_t count = 0;
    CvmValue *names = NULL;

    if (cvm_is_sstr(slots_val) || (cvm_is_obj(slots_val) && cvm_as_obj(slots_val)->kind == CVM_OBJ_STRING)) {
        count = 1;
        names = (CvmValue *)malloc(sizeof(CvmValue));
        if (!names) abort();
        cvm_incref(slots_val);
        names[0] = slots_val;
    } else if (cvm_is_obj(slots_val) && cvm_as_obj(slots_val)->kind == CVM_OBJ_TUPLE) {
        CvmTuple *tup = (CvmTuple *)cvm_as_obj(slots_val);
        count = tup->hdr.aux;
        if (count > 0) {
            names = (CvmValue *)malloc((size_t)count * sizeof(CvmValue));
            if (!names) abort();
            for (uint16_t i = 0; i < count; i++) {
                cvm_incref(tup->items[i]);
                names[i] = tup->items[i];
            }
        }
    } else if (cvm_is_obj(slots_val) && cvm_as_obj(slots_val)->kind == CVM_OBJ_LIST) {
        CvmList *lst = (CvmList *)cvm_as_obj(slots_val);
        count = (uint16_t)lst->len;
        if (count > 0) {
            names = (CvmValue *)malloc((size_t)count * sizeof(CvmValue));
            if (!names) abort();
            for (uint16_t i = 0; i < count; i++) {
                cvm_incref(lst->items[i]);
                names[i] = lst->items[i];
            }
        }
    } else {
        cvm_set_exception(vm, "TypeError", "__slots__ must be a string or sequence of strings");
        return false;
    }

    t->tp_flags |= CVM_TPFLAG_HAS_SLOTS;
    t->num_fixed_slots = count;
    t->slot_names = names;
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

    t->metaclass = (metaclass != NULL) ? metaclass : vm->type_type;
    if (t->metaclass != NULL) {
        cvm_incref(cvm_from_obj(t->metaclass));
    }

    if (bases != NULL) {
        t->bases = bases;
        cvm_incref(cvm_from_obj(bases));
        if (bases->hdr.aux > 0 && cvm_is_obj(bases->items[0]) &&
            cvm_as_obj(bases->items[0])->kind == CVM_OBJ_TYPE) {
            t->base = (CvmType *)cvm_as_obj(bases->items[0]);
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
        for (uint16_t i = 0; i < t->bases->hdr.aux; i++) {
            CvmType *b = (CvmType *)cvm_as_obj(t->bases->items[i]);
            if ((b->tp_flags & CVM_TPFLAG_IS_EXC) != 0) {
                t->tp_flags |= CVM_TPFLAG_IS_EXC;
            }
            type_register_subclass(b, t);
        }
    }

    /* Check for __slots__ in dict. */
    CvmValue slots_val = CVM_UNBOUND;
    if (dict_get_cstr(vm, t->dict, "__slots__", &slots_val)) {
        if (!init_type_slots(vm, t, slots_val)) {
            cvm_decref(vm, cvm_from_obj(t));
            return NULL;
        }
    }

    type_refresh_flags(vm, t);
    return t;
}

bool cvm_type_is_subclass(const CvmType *sub, const CvmType *base) {
    if (sub == NULL || base == NULL) return false;
    if (sub == base) return true;
    if (sub->mro != NULL) {
        uint16_t n = sub->mro->hdr.aux;
        for (uint16_t i = 0; i < n; i++) {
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
    case CVM_OBJ_TUPLE:     return vm->type_tuple;
    case CVM_OBJ_LIST:      return vm->type_list;
    case CVM_OBJ_DICT:      return vm->type_dict;
    case CVM_OBJ_DICT_VIEW: return vm->type_dict_view;
    case CVM_OBJ_SET:       return vm->type_set;
    case CVM_OBJ_FROZENSET: return vm->type_frozenset;
    case CVM_OBJ_RANGE:     return vm->type_range;
    case CVM_OBJ_SLICE:     return vm->type_slice;
    case CVM_OBJ_ITER:      return vm->type_iter;
    case CVM_OBJ_MODULE:    return vm->type_module;
    case CVM_OBJ_FUNC:      return vm->type_function;
    case CVM_OBJ_GEN:       return vm->type_generator;
    case CVM_OBJ_EXC:       return ((const CvmException *)h)->exc_type;
    case CVM_OBJ_TRACEBACK: return vm->type_traceback;
    case CVM_OBJ_INSTANCE:  return ((const CvmInstance *)h)->type;
    case CVM_OBJ_TYPE: {
        const CvmType *t = (const CvmType *)h;
        return (t->metaclass != NULL) ? t->metaclass : vm->type_type;
    }
    default:               return vm->type_object;
    }
}

CvmValue cvm_type_lookup_mro(const CvmType *t, CvmValue name) {
    if (t == NULL || t->mro == NULL) return CVM_UNBOUND;
    uint16_t n = t->mro->hdr.aux;
    for (uint16_t i = 0; i < n; i++) {
        const CvmType *c = (const CvmType *)cvm_as_obj(t->mro->items[i]);
        if (c->dict != NULL) {
            CvmValue found = CVM_UNBOUND;
            if (cvm_dict_get(c->dict, name, &found)) {
                return found;
            }
        }
    }
    return CVM_UNBOUND;
}

static CvmValue lookup_mro_cstr(CvmVM *vm, const CvmType *t, const char *name) {
    CvmValue k = make_cstr(vm, name);
    CvmValue v = cvm_type_lookup_mro(t, k);
    cvm_decref(vm, k);
    return v;
}

/* --- Descriptor protocol helpers --- */

static bool is_data_descriptor(CvmVM *vm, CvmValue d) {
    if (!cvm_is_obj(d)) return false;
    CvmObjKind k = (CvmObjKind)cvm_as_obj(d)->kind;
    if (k == CVM_OBJ_PROPERTY) return true;
    if (k == CVM_OBJ_INSTANCE) {
        CvmType *dt = ((CvmInstance *)cvm_as_obj(d))->type;
        if (lookup_mro_cstr(vm, dt, "__set__") != CVM_UNBOUND ||
            lookup_mro_cstr(vm, dt, "__delete__") != CVM_UNBOUND) {
            return true;
        }
    }
    return false;
}

static bool descr_get(CvmVM *vm, CvmValue descr, CvmValue obj, CvmType *obj_type, CvmValue *out) {
    if (!cvm_is_obj(descr)) return false;
    CvmObjHeader *h = cvm_as_obj(descr);
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_FUNC:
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
    default:
        return false;
    }
}

static bool descr_set(CvmVM *vm, CvmValue descr, CvmValue obj, CvmValue val, bool *handled) {
    *handled = false;
    if (!cvm_is_obj(descr)) return true;
    CvmObjHeader *h = cvm_as_obj(descr);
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

static CvmValue super_getattr(CvmVM *vm, CvmSuper *sup, CvmValue name) {
    if (sup->obj_type == NULL || sup->obj_type->mro == NULL) {
        cvm_set_exception(vm, "AttributeError", "super object has no attribute");
        return CVM_UNBOUND;
    }
    CvmTuple *mro = sup->obj_type->mro;
    uint16_t n = mro->hdr.aux;
    uint16_t start = n;
    for (uint16_t i = 0; i < n; i++) {
        if ((CvmType *)cvm_as_obj(mro->items[i]) == sup->this_class) {
            start = (uint16_t)(i + 1U);
            break;
        }
    }
    for (uint16_t i = start; i < n; i++) {
        CvmType *c = (CvmType *)cvm_as_obj(mro->items[i]);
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
    cvm_set_exception(vm, "AttributeError", "'super' object has no attribute");
    return CVM_UNBOUND;
}

CvmValue cvm_getattr(CvmVM *vm, CvmValue obj, CvmValue name) {
    if (val_eq_cstr(name, "__class__")) {
        CvmType *tp = cvm_val_type(vm, obj);
        cvm_incref(cvm_from_obj(tp));
        return cvm_from_obj(tp);
    }

    if (cvm_is_obj(obj)) {
        CvmObjHeader *h = cvm_as_obj(obj);

        if (h->kind == CVM_OBJ_SUPER) {
            return super_getattr(vm, (CvmSuper *)h, name);
        }

        if (h->kind == CVM_OBJ_EXC) {
            return cvm_exc_getattr(vm, (CvmException *)h, name);
        }

        if (h->kind == CVM_OBJ_TRACEBACK) {
            return cvm_tb_getattr(vm, (CvmTraceback *)h, name);
        }

        if (h->kind == CVM_OBJ_MODULE) {
            CvmModule *m = (CvmModule *)h;
            if (val_eq_cstr(name, "__dict__")) {
                cvm_incref(cvm_from_obj(m->dict));
                return cvm_from_obj(m->dict);
            }
            if (val_eq_cstr(name, "__name__")) {
                cvm_incref(m->name);
                return m->name;
            }
            CvmValue v = CVM_UNBOUND;
            if (cvm_dict_get(m->dict, name, &v)) {
                cvm_incref(v);
                return v;
            }
            cvm_set_exception(vm, "AttributeError", "module has no such attribute");
            return CVM_UNBOUND;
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
        }

        if (h->kind == CVM_OBJ_TYPE) {
            CvmType *t = (CvmType *)h;
            if (val_eq_cstr(name, "__name__")) { cvm_incref(t->name); return t->name; }
            if (val_eq_cstr(name, "__bases__") && t->bases != NULL) {
                cvm_incref(cvm_from_obj(t->bases));
                return cvm_from_obj(t->bases);
            }
            if (val_eq_cstr(name, "__mro__") && t->mro != NULL) {
                cvm_incref(cvm_from_obj(t->mro));
                return cvm_from_obj(t->mro);
            }
            if (val_eq_cstr(name, "__dict__") && t->dict != NULL) {
                cvm_incref(cvm_from_obj(t->dict));
                return cvm_from_obj(t->dict);
            }

            /* Metaclass data descriptor check */
            CvmType *meta = (t->metaclass != NULL) ? t->metaclass : vm->type_type;
            CvmValue meta_attr = cvm_type_lookup_mro(meta, name);
            if (meta_attr != CVM_UNBOUND && is_data_descriptor(vm, meta_attr)) {
                CvmValue out = CVM_UNBOUND;
                if (descr_get(vm, meta_attr, obj, meta, &out)) return out;
            }

            /* Type MRO lookup */
            CvmValue found = cvm_type_lookup_mro(t, name);
            if (found != CVM_UNBOUND) {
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

            cvm_set_exception(vm, "AttributeError", "type object has no such attribute");
            return CVM_UNBOUND;
        }

        if (h->kind == CVM_OBJ_INSTANCE) {
            CvmInstance *inst = (CvmInstance *)h;
            CvmType *tp = inst->type;

            if (val_eq_cstr(name, "__dict__")) {
                CvmDict *d = cvm_instance_get_dict(vm, inst);
                if (d == NULL) {
                    cvm_set_exception(vm, "AttributeError", "object has no attribute '__dict__'");
                    return CVM_UNBOUND;
                }
                cvm_incref(cvm_from_obj(d));
                return cvm_from_obj(d);
            }

            /* Custom __getattribute__ */
            if ((tp->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) == 0) {
                CvmValue ga = lookup_mro_cstr(vm, tp, "__getattribute__");
                if (ga != CVM_UNBOUND) {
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
                    cvm_set_exception(vm, "AttributeError", "object has no such attribute");
                    return CVM_UNBOUND;
                }
            }

            /* 1. Data descriptor on type MRO */
            CvmValue cls_attr = cvm_type_lookup_mro(tp, name);
            if (cls_attr != CVM_UNBOUND && is_data_descriptor(vm, cls_attr)) {
                CvmValue out = CVM_UNBOUND;
                if (descr_get(vm, cls_attr, obj, tp, &out)) return out;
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

            /* 4. Custom __getattr__ fallback */
            if ((tp->tp_flags & CVM_TPFLAG_DEFAULT_GETATTR) == 0) {
                CvmValue fb = lookup_mro_cstr(vm, tp, "__getattr__");
                if (fb != CVM_UNBOUND) {
                    CvmValue args[2] = { obj, name };
                    return cvm_call_value(vm, fb, args, 2, NULL);
                }
            }

            cvm_set_exception(vm, "AttributeError", "object has no such attribute");
            return CVM_UNBOUND;
        }
    }

    /* Builtin/primitive value lookup via its CvmType MRO */
    CvmType *tp = cvm_val_type(vm, obj);
    CvmValue cls_attr = cvm_type_lookup_mro(tp, name);
    if (cls_attr != CVM_UNBOUND) {
        CvmValue out = CVM_UNBOUND;
        if (descr_get(vm, cls_attr, obj, tp, &out)) return out;
        cvm_incref(cls_attr);
        return cls_attr;
    }

    cvm_set_exception(vm, "AttributeError", "object has no such attribute");
    return CVM_UNBOUND;
}

bool cvm_setattr(CvmVM *vm, CvmValue obj, CvmValue name, CvmValue val) {
    if (!cvm_is_obj(obj)) {
        cvm_set_exception(vm, "AttributeError", "cannot set attribute on immutable object");
        return false;
    }
    CvmObjHeader *h = cvm_as_obj(obj);

    if (h->kind == CVM_OBJ_TYPE) {
        CvmType *t = (CvmType *)h;
        if ((t->tp_flags & CVM_TPFLAG_HEAPTYPE) == 0) {
            cvm_set_exception(vm, "TypeError", "cannot set attributes of built-in/extension type");
            return false;
        }
        cvm_dict_set(vm, t->dict, name, val);
        cvm_type_modified(vm, t);
        return true;
    }

    if (h->kind == CVM_OBJ_MODULE) {
        CvmModule *m = (CvmModule *)h;
        cvm_dict_set(vm, m->dict, name, val);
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

        CvmValue cls_attr = cvm_type_lookup_mro(tp, name);
        if (cls_attr != CVM_UNBOUND) {
            bool handled = false;
            bool ok = descr_set(vm, cls_attr, obj, val, &handled);
            if (handled) return ok;
        }

        return cvm_instance_set_slot(vm, inst, name, val, NULL, NULL);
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

        CvmValue cls_attr = cvm_type_lookup_mro(tp, name);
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

/* --- Calling a CvmType (instantiation & type()) --- */

CvmValue cvm_type_call(CvmVM *vm, CvmType *t, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    if (t == vm->type_type) {
        if (argc == 1 && (kwargs == NULL || kwargs->count == 0)) {
            CvmType *res = cvm_val_type(vm, args[0]);
            cvm_incref(cvm_from_obj(res));
            return cvm_from_obj(res);
        }
        if (argc == 3 && (kwargs == NULL || kwargs->count == 0)) {
            if (!cvm_is_obj(args[1]) || cvm_as_obj(args[1])->kind != CVM_OBJ_TUPLE ||
                !cvm_is_obj(args[2]) || cvm_as_obj(args[2])->kind != CVM_OBJ_DICT) {
                cvm_set_exception(vm, "TypeError", "type() expects (name, bases_tuple, dict)");
                return CVM_UNBOUND;
            }
            CvmTuple *bases = (CvmTuple *)cvm_as_obj(args[1]);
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

    if ((t->tp_flags & CVM_TPFLAG_IS_EXC) != 0 && (t->tp_flags & CVM_TPFLAG_HEAPTYPE) == 0) {
        CvmTuple *arg_tup = cvm_tuple_new(vm, (uint16_t)argc);
        for (uint32_t i = 0; i < argc; i++) {
            cvm_incref(args[i]);
            arg_tup->items[i] = args[i];
        }
        CvmException *exc = cvm_exception_new(vm, t, arg_tup);
        cvm_decref(vm, cvm_from_obj(arg_tup));
        return cvm_from_obj(exc);
    }

    /* 1. __new__ */
    CvmValue obj = CVM_UNBOUND;
    CvmValue new_fn = lookup_mro_cstr(vm, t, "__new__");
    if (new_fn != CVM_UNBOUND) {
        CvmValue *new_args = (CvmValue *)malloc((size_t)(argc + 1U) * sizeof(CvmValue));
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
        free(new_args);
        if (obj == CVM_UNBOUND && vm->exc_pending) {
            return CVM_UNBOUND;
        }
    } else {
        obj = cvm_from_obj(cvm_instance_new(vm, t));
        if ((t->tp_flags & CVM_TPFLAG_IS_EXC) != 0) {
            CvmTuple *arg_tup = cvm_tuple_new(vm, (uint16_t)argc);
            for (uint32_t i = 0; i < argc; i++) {
                cvm_incref(args[i]);
                arg_tup->items[i] = args[i];
            }
            CvmValue k_args = make_cstr(vm, "args");
            cvm_setattr(vm, obj, k_args, cvm_from_obj(arg_tup));
            cvm_decref(vm, k_args);
            cvm_decref(vm, cvm_from_obj(arg_tup));
            CvmValue k_tb = make_cstr(vm, "__traceback__");
            cvm_setattr(vm, obj, k_tb, CVM_NONE);
            cvm_decref(vm, k_tb);
        }
    }

    /* 2. __init__ if obj is an instance of t */
    CvmType *obj_type = cvm_val_type(vm, obj);
    if (cvm_type_is_subclass(obj_type, t)) {
        CvmValue init_fn = lookup_mro_cstr(vm, obj_type, "__init__");
        if (init_fn != CVM_UNBOUND) {
            CvmValue *init_args = (CvmValue *)malloc((size_t)(argc + 1U) * sizeof(CvmValue));
            if (!init_args) abort();
            init_args[0] = obj;
            for (uint32_t i = 0; i < argc; i++) {
                init_args[i + 1U] = args[i];
            }
            CvmValue res = cvm_call_value(vm, init_fn, init_args, argc + 1U, kwargs);
            free(init_args);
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
        bases_tup = cvm_tuple_new(vm, (uint16_t)lst->len);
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

    /* Default base is (object,) when no bases are specified */
    if (bases_tup->hdr.aux == 0) {
        cvm_decref(vm, cvm_from_obj(bases_tup));
        bases_tup = cvm_tuple_new(vm, 1);
        cvm_incref(cvm_from_obj(vm->type_object));
        bases_tup->items[0] = cvm_from_obj(vm->type_object);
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
    for (uint16_t i = 0; i < bases_tup->hdr.aux; i++) {
        CvmValue bv = bases_tup->items[i];
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_TYPE) {
            CvmType *bm = ((CvmType *)cvm_as_obj(bv))->metaclass;
            if (bm != NULL && cvm_type_is_subclass(bm, meta)) {
                meta = bm;
            }
        }
    }

    /* Create class namespace dict */
    CvmDict *ns = cvm_dict_new(vm, 16);

    /* Execute class body (either CvmFunc* or raw CvmCodeObject*) with locals_dict = ns */
    CvmFunc *body_func = NULL;
    bool temp_func = false;
    if (cvm_is_obj(body_fn) && cvm_as_obj(body_fn)->kind == CVM_OBJ_FUNC) {
        body_func = (CvmFunc *)cvm_as_obj(body_fn);
    } else if (cvm_is_obj(body_fn) && cvm_as_obj(body_fn)->kind == CVM_OBJ_CODE) {
        CvmCodeObject *co = (CvmCodeObject *)cvm_as_obj(body_fn);
        body_func = cvm_func_new(vm, co, globals, co->name);
        temp_func = true;
    } else {
        cvm_decref(vm, cvm_from_obj(ns));
        cvm_decref(vm, cvm_from_obj(bases_tup));
        if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
        cvm_set_exception(vm, "TypeError", "class body must be a function or code object");
        return CVM_UNBOUND;
    }

    CvmValue body_res = cvm_call_func_sync(vm, body_func, NULL, 0, ns);
    if (temp_func) {
        cvm_decref(vm, cvm_from_obj(body_func));
    }
    if (body_res == CVM_UNBOUND && vm->exc_pending) {
        cvm_decref(vm, cvm_from_obj(ns));
        cvm_decref(vm, cvm_from_obj(bases_tup));
        if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
        return CVM_UNBOUND;
    }
    cvm_decref(vm, body_res);

    /* Build type object (or invoke custom metaclass) */
    CvmValue cls_val = CVM_UNBOUND;
    if (meta != vm->type_type) {
        CvmValue margs[3] = { name, cvm_from_obj(bases_tup), cvm_from_obj(ns) };
        cls_val = cvm_call_value(vm, cvm_from_obj(meta), margs, 3, init_sub_kw);
        cvm_decref(vm, cvm_from_obj(ns));
        cvm_decref(vm, cvm_from_obj(bases_tup));
        if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
        return cls_val;
    }

    CvmType *cls = cvm_type_new(vm, name, bases_tup, ns, meta,
                                CVM_TPFLAG_HEAPTYPE | CVM_TPFLAG_BASETYPE);
    cvm_decref(vm, cvm_from_obj(ns));
    cvm_decref(vm, cvm_from_obj(bases_tup));
    if (cls == NULL) {
        if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
        return CVM_UNBOUND;
    }
    cls_val = cvm_from_obj(cls);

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
                        if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
                        cvm_decref(vm, cls_val);
                        return CVM_UNBOUND;
                    }
                    cvm_decref(vm, r);
                }
            }
        }
    }

    /* Invoke __init_subclass__(cls, **init_sub_kw) on first base in mro[1:] that defines it */
    if (cls->mro != NULL && cls->mro->hdr.aux > 1) {
        for (uint16_t i = 1; i < cls->mro->hdr.aux; i++) {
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
                    if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
                    cvm_decref(vm, cls_val);
                    return CVM_UNBOUND;
                }
                cvm_decref(vm, r);
                break;
            }
        }
    }

    if (init_sub_kw != NULL) cvm_decref(vm, cvm_from_obj(init_sub_kw));
    return cls_val;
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
    (void)kwargs;
    if (argc > 4) {
        cvm_set_exception(vm, "TypeError", "property() takes at most 4 arguments");
        return CVM_UNBOUND;
    }
    CvmValue fget = (argc >= 1) ? args[0] : CVM_NONE;
    CvmValue fset = (argc >= 2) ? args[1] : CVM_NONE;
    CvmValue fdel = (argc >= 3) ? args[2] : CVM_NONE;
    CvmValue doc  = (argc >= 4) ? args[3] : CVM_NONE;
    return cvm_from_obj(cvm_property_new(vm, fget, fset, fdel, doc));
}

static CvmValue builtin_super(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc == 2) {
        if (!cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
            cvm_set_exception(vm, "TypeError", "super() argument 1 must be type");
            return CVM_UNBOUND;
        }
        CvmType *this_cls = (CvmType *)cvm_as_obj(args[0]);
        CvmValue obj = args[1];
        CvmType *obj_type = NULL;
        if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_TYPE &&
            cvm_type_is_subclass((CvmType *)cvm_as_obj(obj), this_cls)) {
            obj_type = (CvmType *)cvm_as_obj(obj);
        } else {
            obj_type = cvm_val_type(vm, obj);
            if (!cvm_type_is_subclass(obj_type, this_cls)) {
                cvm_set_exception(vm, "TypeError",
                                  "super(type, obj): obj must be an instance or subtype of type");
                return CVM_UNBOUND;
            }
        }
        return cvm_from_obj(cvm_super_new(vm, this_cls, obj, obj_type));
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
        CvmType *obj_type = (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_TYPE)
                                ? (CvmType *)cvm_as_obj(self)
                                : cvm_val_type(vm, self);
        return cvm_from_obj(cvm_super_new(vm, obj_type, self, obj_type));
    }
    cvm_set_exception(vm, "TypeError", "super() takes 0 or 2 arguments");
    return CVM_UNBOUND;
}

static bool isinstance_check(CvmVM *vm, CvmType *obj_type, CvmValue cls_arg) {
    if (cvm_is_obj(cls_arg)) {
        CvmObjHeader *h = cvm_as_obj(cls_arg);
        if (h->kind == CVM_OBJ_TYPE) {
            return cvm_type_is_subclass(obj_type, (const CvmType *)h);
        }
        if (h->kind == CVM_OBJ_TUPLE) {
            const CvmTuple *t = (const CvmTuple *)h;
            for (uint16_t i = 0; i < t->hdr.aux; i++) {
                if (isinstance_check(vm, obj_type, t->items[i])) return true;
                if (vm->exc_pending) return false;
            }
            return false;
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
    bool ok = isinstance_check(vm, tp, args[1]);
    if (vm->exc_pending) return CVM_UNBOUND;
    return cvm_from_bool(ok);
}

static CvmValue builtin_issubclass(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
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
    vm->type_dict_view = make_builtin_type(vm, "dict_view", vm->type_object, 0);
    vm->type_iter      = make_builtin_type(vm, "iterator", vm->type_object, 0);
    vm->type_module    = make_builtin_type(vm, "module", vm->type_object, 0);

    /* Exception hierarchy */
    uint32_t exc_flags = CVM_TPFLAG_BASETYPE | CVM_TPFLAG_IS_EXC;
    vm->type_base_exception       = make_builtin_type(vm, "BaseException", vm->type_object, exc_flags);
    vm->type_exception            = make_builtin_type(vm, "Exception", vm->type_base_exception, exc_flags);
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
    vm->type_generator_exit       = make_builtin_type(vm, "GeneratorExit", vm->type_base_exception, exc_flags);
    vm->type_traceback            = make_builtin_type(vm, "traceback", vm->type_object, 0);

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
    register_builtin_type(vm, "set", vm->type_set);
    register_builtin_type(vm, "frozenset", vm->type_frozenset);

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
    register_builtin_type(vm, "GeneratorExit", vm->type_generator_exit);

    cvm_gen_register_methods(vm);

    /* Register descriptor & attribute builtins */
    register_builtin_fn(vm, "staticmethod", builtin_staticmethod);
    register_builtin_fn(vm, "classmethod", builtin_classmethod);
    register_builtin_fn(vm, "property", builtin_property);
    register_builtin_fn(vm, "super", builtin_super);
    register_builtin_fn(vm, "isinstance", builtin_isinstance);
    register_builtin_fn(vm, "issubclass", builtin_issubclass);
    register_builtin_fn(vm, "getattr", builtin_getattr);
    register_builtin_fn(vm, "setattr", builtin_setattr);
    register_builtin_fn(vm, "delattr", builtin_delattr);
    register_builtin_fn(vm, "hasattr", builtin_hasattr);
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
    RELEASE_TYPE_SLOT(vm, type_traceback);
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

    RELEASE_TYPE_SLOT(vm, type_module);
    RELEASE_TYPE_SLOT(vm, type_iter);
    RELEASE_TYPE_SLOT(vm, type_dict_view);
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
    RELEASE_TYPE_SLOT(vm, type_bool);
    RELEASE_TYPE_SLOT(vm, type_int);
    RELEASE_TYPE_SLOT(vm, type_type);
    RELEASE_TYPE_SLOT(vm, type_object);
}

#undef RELEASE_TYPE_SLOT
