//go:build cvm && cgo

#define _GNU_SOURCE
#include "cvm_val.h"

#include <stdio.h>
#include <stdlib.h>
#include <time.h>

/* --- Range Object --- */

CvmRange *cvm_range_new(CvmVM *vm, int64_t start, int64_t stop, int64_t step) {
    uint8_t cls = 0;
    CvmRange *r = (CvmRange *)cvm_raw_alloc(&vm->alloc, sizeof(CvmRange), &cls);
    cvm_hdr_init(&r->hdr, CVM_OBJ_RANGE, 0, cls, 0);
    r->start = start;
    r->stop = stop;
    r->step = step;
    return r;
}

int64_t cvm_range_len(const CvmRange *r) {
    if (r->step > 0) {
        if (r->start >= r->stop) return 0;
        return (r->stop - r->start - 1) / r->step + 1;
    }
    if (r->start <= r->stop) return 0;
    return (r->start - r->stop - 1) / (-r->step) + 1;
}

/* --- Unified Native Iterator --- */

static CvmIter *iter_alloc(CvmVM *vm, CvmIterKind kind, uint8_t sub_kind,
                           CvmValue target, CvmValue extra,
                           int64_t index, int64_t stop, int64_t step) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmIter);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmIter *it = (CvmIter *)cvm_gc_to_obj(gc);
    uint16_t aux = (uint16_t)(((uint16_t)sub_kind << 8) | (uint16_t)kind);
    cvm_hdr_init(&it->hdr, CVM_OBJ_ITER, 0, cls, aux);
    it->target = target;
    it->extra = extra;
    it->index = index;
    it->stop = stop;
    it->step = step;
    cvm_incref(target);
    cvm_incref(extra);
    cvm_gc_track(vm, &it->hdr);
    return it;
}

CvmValue cvm_get_iter(CvmVM *vm, CvmValue obj) {
    if (cvm_is_sstr(obj)) {
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_STR, 0, obj, CVM_NONE, 0, (int64_t)cvm_sstr_len(obj), 1));
    }
    if (!cvm_is_obj(obj)) {
        cvm_set_exception(vm, "TypeError", "object is not iterable");
        return CVM_UNBOUND;
    }
    CvmObjHeader *h = cvm_as_obj(obj);
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_ITER:
    case CVM_OBJ_GEN:
        cvm_incref(obj);
        return obj;
    case CVM_OBJ_LIST:
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_LIST, 0, obj, CVM_NONE, 0, 0, 1));
    case CVM_OBJ_TUPLE:
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_TUPLE, 0, obj, CVM_NONE, 0, (int64_t)h->aux, 1));
    case CVM_OBJ_STRING:
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_STR, 0, obj, CVM_NONE, 0, (int64_t)((const CvmString *)h)->len, 1));
    case CVM_OBJ_DICT: {
        const CvmDict *d = (const CvmDict *)h;
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_DICT, CVM_DICT_VIEW_KEYS, obj, CVM_NONE, 0, (int64_t)d->count, 1));
    }
    case CVM_OBJ_DICT_VIEW: {
        const CvmDictView *dv = (const CvmDictView *)h;
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_DICT_VIEW, (uint8_t)dv->hdr.aux,
                                       cvm_from_obj(dv->dict), CVM_NONE, 0, (int64_t)dv->dict->count, 1));
    }
    case CVM_OBJ_SET:
    case CVM_OBJ_FROZENSET: {
        const CvmSet *s = (const CvmSet *)h;
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_SET, 0, obj, CVM_NONE, 0, (int64_t)s->count, 1));
    }
    case CVM_OBJ_RANGE: {
        const CvmRange *r = (const CvmRange *)h;
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_RANGE, 0, CVM_NONE, CVM_NONE, r->start, r->stop, r->step));
    }
    case CVM_OBJ_INSTANCE: {
        CvmValue iter_fn = cvm_type_lookup_mro(((const CvmInstance *)h)->type, cvm_string_new(vm, "__iter__", 8));
        if (iter_fn != CVM_UNBOUND) {
            return cvm_call_value(vm, iter_fn, &obj, 1, NULL);
        }
        break;
    }
    default:
        break;
    }
    cvm_set_exception(vm, "TypeError", "object is not iterable");
    return CVM_UNBOUND;
}

CvmValue cvm_iter_next(CvmVM *vm, CvmValue iter, bool *exhausted) {
    *exhausted = false;
    if (!cvm_is_obj(iter)) {
        cvm_set_exception(vm, "TypeError", "object is not an iterator");
        return CVM_UNBOUND;
    }
    CvmObjHeader *h = cvm_as_obj(iter);
    if (h->kind == CVM_OBJ_GEN) {
        return cvm_gen_send(vm, (CvmGenerator *)h, CVM_NONE, exhausted);
    }
    if (h->kind == CVM_OBJ_INSTANCE) {
        CvmValue k = cvm_string_new(vm, "__next__", 8);
        CvmValue next_fn = cvm_type_lookup_mro(((const CvmInstance *)h)->type, k);
        cvm_decref(vm, k);
        if (next_fn != CVM_UNBOUND) {
            CvmValue r = cvm_call_value(vm, next_fn, &iter, 1, NULL);
            if (r == CVM_UNBOUND && vm->exc_pending && strcmp(vm->exc_type, "StopIteration") == 0) {
                cvm_clear_exception(vm);
                *exhausted = true;
                return CVM_UNBOUND;
            }
            return r;
        }
        cvm_set_exception(vm, "TypeError", "object is not an iterator");
        return CVM_UNBOUND;
    }
    if (h->kind != CVM_OBJ_ITER) {
        cvm_set_exception(vm, "TypeError", "object is not an iterator");
        return CVM_UNBOUND;
    }

    CvmIter *it = (CvmIter *)h;
    CvmIterKind kind = (CvmIterKind)(it->hdr.aux & 0xFFU);
    uint8_t sub_kind = (uint8_t)(it->hdr.aux >> 8);

    switch (kind) {
    case CVM_ITER_RANGE: {
        int64_t cur = it->index;
        if ((it->step > 0 && cur >= it->stop) || (it->step < 0 && cur <= it->stop)) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        it->index = cur + it->step;
        return cvm_bigint_from_i64(vm, cur);
    }
    case CVM_ITER_LIST: {
        const CvmList *lst = (const CvmList *)cvm_as_obj(it->target);
        if (it->index >= (int64_t)lst->len) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        CvmValue v = lst->items[it->index++];
        cvm_incref(v);
        return v;
    }
    case CVM_ITER_TUPLE: {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(it->target);
        if (it->index >= (int64_t)t->hdr.aux) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        CvmValue v = t->items[it->index++];
        cvm_incref(v);
        return v;
    }
    case CVM_ITER_STR: {
        char tmp[7]; const char *p = NULL; uint32_t l = 0;
        cvm_str_view(it->target, tmp, &p, &l);
        if (it->index >= (int64_t)l) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        return cvm_string_new(vm, p + it->index++, 1);
    }
    case CVM_ITER_DICT:
    case CVM_ITER_DICT_VIEW: {
        const CvmDict *d = (const CvmDict *)cvm_as_obj(it->target);
        if ((int64_t)d->count != it->stop) {
            cvm_set_exception(vm, "RuntimeError", "dictionary changed size during iteration");
            return CVM_UNBOUND;
        }
        uint32_t n = cvm_dict_nentries(d);
        while ((uint32_t)it->index < n) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            uint32_t idx = (uint32_t)it->index++;
            if (!cvm_dict_entry_at_idx(d, idx, &k, &v)) continue;
            if (sub_kind == CVM_DICT_VIEW_KEYS) {
                cvm_incref(k);
                return k;
            }
            if (sub_kind == CVM_DICT_VIEW_VALUES) {
                cvm_incref(v);
                return v;
            }
            CvmTuple *pair = cvm_tuple_new(vm, 2);
            cvm_incref(k);
            cvm_incref(v);
            pair->items[0] = k;
            pair->items[1] = v;
            return cvm_from_obj(pair);
        }
        *exhausted = true;
        return CVM_UNBOUND;
    }
    case CVM_ITER_SET: {
        const CvmSet *s = (const CvmSet *)cvm_as_obj(it->target);
        if ((int64_t)s->count != it->stop) {
            cvm_set_exception(vm, "RuntimeError", "Set changed size during iteration");
            return CVM_UNBOUND;
        }
        while ((uint32_t)it->index < s->cap) {
            uint32_t idx = (uint32_t)it->index++;
            if (s->entries[idx].state == 1) {
                CvmValue k = s->entries[idx].key;
                cvm_incref(k);
                return k;
            }
        }
        *exhausted = true;
        return CVM_UNBOUND;
    }
    case CVM_ITER_ENUMERATE: {
        bool ex = false;
        CvmValue item = cvm_iter_next(vm, it->target, &ex);
        if (ex) { *exhausted = true; return CVM_UNBOUND; }
        if (item == CVM_UNBOUND) return CVM_UNBOUND;
        CvmTuple *pair = cvm_tuple_new(vm, 2);
        pair->items[0] = cvm_bigint_from_i64(vm, it->index++);
        pair->items[1] = item; /* steals ref */
        return cvm_from_obj(pair);
    }
    case CVM_ITER_ZIP: {
        const CvmTuple *iters = (const CvmTuple *)cvm_as_obj(it->target);
        uint16_t n = iters->hdr.aux;
        if (n == 0) { *exhausted = true; return CVM_UNBOUND; }
        CvmTuple *tup = cvm_tuple_new(vm, n);
        for (uint16_t i = 0; i < n; i++) {
            bool ex = false;
            CvmValue v = cvm_iter_next(vm, iters->items[i], &ex);
            if (ex) {
                cvm_decref(vm, cvm_from_obj(tup));
                *exhausted = true;
                return CVM_UNBOUND;
            }
            if (v == CVM_UNBOUND) {
                cvm_decref(vm, cvm_from_obj(tup));
                return CVM_UNBOUND;
            }
            tup->items[i] = v; /* steals ref */
        }
        return cvm_from_obj(tup);
    }
    case CVM_ITER_REVERSED: {
        if (it->index < 0) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        int64_t idx = it->index--;
        if (cvm_is_sstr(it->target) || (cvm_is_obj(it->target) && cvm_as_obj(it->target)->kind == CVM_OBJ_STRING)) {
            return cvm_str_getitem(vm, it->target, idx);
        }
        const CvmObjHeader *th = cvm_as_obj(it->target);
        if (th->kind == CVM_OBJ_LIST) {
            const CvmList *lst = (const CvmList *)th;
            if (idx >= (int64_t)lst->len) { *exhausted = true; return CVM_UNBOUND; }
            CvmValue v = lst->items[idx];
            cvm_incref(v);
            return v;
        }
        if (th->kind == CVM_OBJ_TUPLE) {
            const CvmTuple *t = (const CvmTuple *)th;
            CvmValue v = t->items[idx];
            cvm_incref(v);
            return v;
        }
        if (th->kind == CVM_OBJ_RANGE) {
            const CvmRange *r = (const CvmRange *)th;
            return cvm_bigint_from_i64(vm, r->start + idx * r->step);
        }
        *exhausted = true;
        return CVM_UNBOUND;
    }
    case CVM_ITER_MAP: {
        const CvmTuple *iters = (const CvmTuple *)cvm_as_obj(it->target);
        uint16_t n = iters->hdr.aux;
        CvmValue stack_args[8];
        CvmValue *call_args = (n <= 8) ? stack_args : (CvmValue *)malloc((size_t)n * sizeof(CvmValue));
        if (!call_args) abort();
        uint16_t got = 0;
        for (uint16_t i = 0; i < n; i++) {
            bool ex = false;
            CvmValue v = cvm_iter_next(vm, iters->items[i], &ex);
            if (ex || v == CVM_UNBOUND) {
                for (uint16_t j = 0; j < got; j++) cvm_decref(vm, call_args[j]);
                if (call_args != stack_args) free(call_args);
                if (ex) *exhausted = true;
                return CVM_UNBOUND;
            }
            call_args[got++] = v;
        }
        CvmValue res = cvm_call_value(vm, it->extra, call_args, n, NULL);
        for (uint16_t j = 0; j < got; j++) cvm_decref(vm, call_args[j]);
        if (call_args != stack_args) free(call_args);
        return res;
    }
    case CVM_ITER_FILTER: {
        for (;;) {
            bool ex = false;
            CvmValue item = cvm_iter_next(vm, it->target, &ex);
            if (ex) { *exhausted = true; return CVM_UNBOUND; }
            if (item == CVM_UNBOUND) return CVM_UNBOUND;
            bool keep = false;
            if (it->extra == CVM_NONE) {
                keep = cvm_val_truthy(item);
            } else {
                CvmValue pred = cvm_call_value(vm, it->extra, &item, 1, NULL);
                if (pred == CVM_UNBOUND && vm->exc_pending) {
                    cvm_decref(vm, item);
                    return CVM_UNBOUND;
                }
                keep = cvm_val_truthy(pred);
                cvm_decref(vm, pred);
            }
            if (keep) return item;
            cvm_decref(vm, item);
        }
    }
    }
    *exhausted = true;
    return CVM_UNBOUND;
}

/* --- Common Container Helpers (len, in) --- */

int64_t cvm_val_len(CvmVM *vm, CvmValue obj) {
    if (cvm_is_sstr(obj)) return (int64_t)cvm_sstr_len(obj);
    if (cvm_is_obj(obj)) {
        const CvmObjHeader *h = cvm_as_obj(obj);
        switch ((CvmObjKind)h->kind) {
        case CVM_OBJ_STRING:    return (int64_t)((const CvmString *)h)->len;
        case CVM_OBJ_TUPLE:     return (int64_t)h->aux;
        case CVM_OBJ_LIST:      return (int64_t)((const CvmList *)h)->len;
        case CVM_OBJ_DICT:      return (int64_t)((const CvmDict *)h)->count;
        case CVM_OBJ_DICT_VIEW: return (int64_t)((const CvmDictView *)h)->dict->count;
        case CVM_OBJ_SET:
        case CVM_OBJ_FROZENSET: return (int64_t)((const CvmSet *)h)->count;
        case CVM_OBJ_RANGE:     return cvm_range_len((const CvmRange *)h);
        case CVM_OBJ_INSTANCE: {
            CvmValue k = cvm_string_new(vm, "__len__", 7);
            CvmValue fn = cvm_type_lookup_mro(((const CvmInstance *)h)->type, k);
            cvm_decref(vm, k);
            if (fn != CVM_UNBOUND) {
                CvmValue r = cvm_call_value(vm, fn, &obj, 1, NULL);
                if (r == CVM_UNBOUND) return -1;
                int64_t n = 0;
                bool ok = cvm_val_as_i64(r, &n);
                cvm_decref(vm, r);
                if (!ok || n < 0) {
                    cvm_set_exception(vm, "ValueError", "__len__() should return >= 0");
                    return -1;
                }
                return n;
            }
            break;
        }
        default: break;
        }
    }
    cvm_set_exception(vm, "TypeError", "object has no len()");
    return -1;
}

bool cvm_val_contains(CvmVM *vm, CvmValue container, CvmValue item, bool *err) {
    *err = false;
    if (cvm_is_sstr(container) || (cvm_is_obj(container) && cvm_as_obj(container)->kind == CVM_OBJ_STRING)) {
        if (!cvm_is_sstr(item) && !(cvm_is_obj(item) && cvm_as_obj(item)->kind == CVM_OBJ_STRING)) {
            *err = true;
            cvm_set_exception(vm, "TypeError", "'in <string>' requires string as left operand");
            return false;
        }
        return cvm_str_contains(container, item);
    }
    if (!cvm_is_obj(container)) {
        *err = true;
        cvm_set_exception(vm, "TypeError", "argument is not iterable");
        return false;
    }
    const CvmObjHeader *h = cvm_as_obj(container);
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_DICT: {
        CvmValue dummy = CVM_UNBOUND;
        return cvm_dict_get((CvmDict *)h, item, &dummy);
    }
    case CVM_OBJ_DICT_VIEW: {
        const CvmDictView *dv = (const CvmDictView *)h;
        if (dv->hdr.aux == CVM_DICT_VIEW_KEYS) {
            CvmValue dummy = CVM_UNBOUND;
            return cvm_dict_get(dv->dict, item, &dummy);
        }
        if (dv->hdr.aux == CVM_DICT_VIEW_VALUES) {
            uint32_t n = cvm_dict_nentries(dv->dict);
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                if (cvm_dict_entry_at_idx(dv->dict, i, &k, &v) && cvm_val_equal(v, item)) return true;
            }
            return false;
        }
        if (cvm_is_obj(item) && cvm_as_obj(item)->kind == CVM_OBJ_TUPLE && cvm_as_obj(item)->aux == 2) {
            const CvmTuple *t = (const CvmTuple *)cvm_as_obj(item);
            CvmValue v = CVM_UNBOUND;
            return cvm_dict_get(dv->dict, t->items[0], &v) && cvm_val_equal(v, t->items[1]);
        }
        return false;
    }
    case CVM_OBJ_SET:
    case CVM_OBJ_FROZENSET:
        return cvm_set_contains((const CvmSet *)h, item);
    case CVM_OBJ_LIST: {
        const CvmList *lst = (const CvmList *)h;
        for (uint32_t i = 0; i < lst->len; i++) {
            if (cvm_val_equal(lst->items[i], item)) return true;
        }
        return false;
    }
    case CVM_OBJ_TUPLE: {
        const CvmTuple *t = (const CvmTuple *)h;
        for (uint16_t i = 0; i < t->hdr.aux; i++) {
            if (cvm_val_equal(t->items[i], item)) return true;
        }
        return false;
    }
    case CVM_OBJ_RANGE: {
        int64_t x = 0;
        if (!cvm_val_as_i64(item, &x)) return false;
        const CvmRange *r = (const CvmRange *)h;
        if (r->step > 0) {
            return x >= r->start && x < r->stop && ((x - r->start) % r->step) == 0;
        }
        return x <= r->start && x > r->stop && ((r->start - x) % (-r->step)) == 0;
    }
    default: {
        CvmValue it = cvm_get_iter(vm, container);
        if (it == CVM_UNBOUND) { *err = true; return false; }
        for (;;) {
            bool ex = false;
            CvmValue cur = cvm_iter_next(vm, it, &ex);
            if (ex) { cvm_decref(vm, it); return false; }
            if (cur == CVM_UNBOUND) { cvm_decref(vm, it); *err = true; return false; }
            bool eq = cvm_val_equal(cur, item);
            cvm_decref(vm, cur);
            if (eq) { cvm_decref(vm, it); return true; }
        }
    }
    }
}

/* --- Builtin Functions --- */

static CvmValue bi_len(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "len() takes exactly one argument");
        return CVM_UNBOUND;
    }
    int64_t n = cvm_val_len(vm, args[0]);
    if (n < 0) return CVM_UNBOUND;
    return cvm_bigint_from_i64(vm, n);
}

static CvmValue bi_iter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "iter() expected 1 argument");
        return CVM_UNBOUND;
    }
    return cvm_get_iter(vm, args[0]);
}

static CvmValue bi_next(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || argc > 2) {
        cvm_set_exception(vm, "TypeError", "next expected 1 or 2 arguments");
        return CVM_UNBOUND;
    }
    bool ex = false;
    CvmValue v = cvm_iter_next(vm, args[0], &ex);
    if (ex) {
        if (argc == 2) {
            cvm_incref(args[1]);
            return args[1];
        }
        cvm_set_exception(vm, "StopIteration", "");
        return CVM_UNBOUND;
    }
    return v;
}

static CvmValue bi_id(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "id() takes exactly one argument");
        return CVM_UNBOUND;
    }
    return cvm_bigint_from_u64(vm, (uint64_t)args[0], false);
}

static CvmValue bi_hash(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "hash() takes exactly one argument");
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(args[0])) {
        uint8_t k = cvm_as_obj(args[0])->kind;
        if (k == CVM_OBJ_LIST || k == CVM_OBJ_DICT || k == CVM_OBJ_SET) {
            cvm_set_exception(vm, "TypeError", "unhashable type");
            return CVM_UNBOUND;
        }
    }
    return cvm_from_smi((int64_t)(int32_t)cvm_val_hash(args[0]));
}

static CvmValue bi_abs(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "abs() takes exactly one argument");
        return CVM_UNBOUND;
    }
    if (cvm_is_int_like(args[0])) {
        return cvm_int_abs(vm, args[0]);
    }
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_FLOAT) {
        double d = ((const CvmFloat *)cvm_as_obj(args[0]))->val;
        return cvm_float_new(vm, d < 0.0 ? -d : d);
    }
    cvm_set_exception(vm, "TypeError", "bad operand type for abs()");
    return CVM_UNBOUND;
}

static int bi_cmp_values(CvmVM *vm, CvmValue a, CvmValue b, bool *err) {
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) return cvm_int_cmp(a, b);
    bool af = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT;
    bool bf = cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_FLOAT;
    if ((af || cvm_is_int_like(a)) && (bf || cvm_is_int_like(b))) {
        double da = af ? ((const CvmFloat *)cvm_as_obj(a))->val : cvm_int_to_double(a);
        double db = bf ? ((const CvmFloat *)cvm_as_obj(b))->val : cvm_int_to_double(b);
        return (da > db) - (da < db);
    }
    if ((cvm_is_sstr(a) || (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_STRING)) &&
        (cvm_is_sstr(b) || (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_STRING))) {
        return cvm_str_cmp(a, b);
    }
    if (cvm_is_obj(a) && cvm_is_obj(b)) {
        uint8_t ka = cvm_as_obj(a)->kind, kb = cvm_as_obj(b)->kind;
        if (ka == CVM_OBJ_TUPLE && kb == CVM_OBJ_TUPLE) {
            return cvm_tuple_richcmp(vm, (const CvmTuple *)cvm_as_obj(a), (const CvmTuple *)cvm_as_obj(b), err);
        }
        if (ka == CVM_OBJ_LIST && kb == CVM_OBJ_LIST) {
            return cvm_list_richcmp(vm, (const CvmList *)cvm_as_obj(a), (const CvmList *)cvm_as_obj(b), err);
        }
    }
    *err = true;
    cvm_set_exception(vm, "TypeError", "'<' not supported between instances");
    return 0;
}

static CvmValue bi_minmax(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs, bool is_max) {
    if (argc == 0) {
        cvm_set_exception(vm, "TypeError", is_max ? "max expected at least 1 argument" : "min expected at least 1 argument");
        return CVM_UNBOUND;
    }
    CvmValue key_fn = CVM_NONE;
    CvmValue defval = CVM_UNBOUND;
    if (kwargs != NULL) {
        CvmValue kk = cvm_string_new(vm, "key", 3);
        CvmValue kd = cvm_string_new(vm, "default", 7);
        CvmValue tmp = CVM_UNBOUND;
        if (cvm_dict_get(kwargs, kk, &tmp)) key_fn = tmp;
        if (cvm_dict_get(kwargs, kd, &tmp)) defval = tmp;
        cvm_decref(vm, kk);
        cvm_decref(vm, kd);
    }

    CvmValue best = CVM_UNBOUND;
    CvmValue best_key = CVM_UNBOUND;
    bool has_best = false;

    if (argc == 1) {
        CvmValue it = cvm_get_iter(vm, args[0]);
        if (it == CVM_UNBOUND) return CVM_UNBOUND;
        for (;;) {
            bool ex = false;
            CvmValue item = cvm_iter_next(vm, it, &ex);
            if (ex) break;
            if (item == CVM_UNBOUND) {
                if (has_best) { cvm_decref(vm, best); cvm_decref(vm, best_key); }
                cvm_decref(vm, it);
                return CVM_UNBOUND;
            }
            CvmValue cur_key = (key_fn != CVM_NONE) ? cvm_call_value(vm, key_fn, &item, 1, NULL) : item;
            if (key_fn == CVM_NONE) cvm_incref(cur_key);
            if (cur_key == CVM_UNBOUND) {
                cvm_decref(vm, item);
                if (has_best) { cvm_decref(vm, best); cvm_decref(vm, best_key); }
                cvm_decref(vm, it);
                return CVM_UNBOUND;
            }
            if (!has_best) {
                best = item;
                best_key = cur_key;
                has_best = true;
            } else {
                bool err = false;
                int c = bi_cmp_values(vm, cur_key, best_key, &err);
                if (err) {
                    cvm_decref(vm, item); cvm_decref(vm, cur_key);
                    cvm_decref(vm, best); cvm_decref(vm, best_key);
                    cvm_decref(vm, it);
                    return CVM_UNBOUND;
                }
                if (is_max ? (c > 0) : (c < 0)) {
                    cvm_decref(vm, best);
                    cvm_decref(vm, best_key);
                    best = item;
                    best_key = cur_key;
                } else {
                    cvm_decref(vm, item);
                    cvm_decref(vm, cur_key);
                }
            }
        }
        cvm_decref(vm, it);
        if (!has_best) {
            if (defval != CVM_UNBOUND) { cvm_incref(defval); return defval; }
            cvm_set_exception(vm, "ValueError", "min/max arg is an empty sequence");
            return CVM_UNBOUND;
        }
        cvm_decref(vm, best_key);
        return best;
    }

    for (uint32_t i = 0; i < argc; i++) {
        CvmValue item = args[i];
        cvm_incref(item);
        CvmValue cur_key = (key_fn != CVM_NONE) ? cvm_call_value(vm, key_fn, &item, 1, NULL) : item;
        if (key_fn == CVM_NONE) cvm_incref(cur_key);
        if (cur_key == CVM_UNBOUND) {
            cvm_decref(vm, item);
            if (has_best) { cvm_decref(vm, best); cvm_decref(vm, best_key); }
            return CVM_UNBOUND;
        }
        if (!has_best) {
            best = item;
            best_key = cur_key;
            has_best = true;
        } else {
            bool err = false;
            int c = bi_cmp_values(vm, cur_key, best_key, &err);
            if (err) {
                cvm_decref(vm, item); cvm_decref(vm, cur_key);
                cvm_decref(vm, best); cvm_decref(vm, best_key);
                return CVM_UNBOUND;
            }
            if (is_max ? (c > 0) : (c < 0)) {
                cvm_decref(vm, best);
                cvm_decref(vm, best_key);
                best = item;
                best_key = cur_key;
            } else {
                cvm_decref(vm, item);
                cvm_decref(vm, cur_key);
            }
        }
    }
    cvm_decref(vm, best_key);
    return best;
}

static CvmValue bi_min(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { return bi_minmax(vm, args, argc, kw, false); }
static CvmValue bi_max(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { return bi_minmax(vm, args, argc, kw, true); }

static CvmValue bi_sum(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || argc > 2) {
        cvm_set_exception(vm, "TypeError", "sum() expected 1 or 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue acc = (argc == 2) ? args[1] : cvm_from_smi(0);
    cvm_incref(acc);
    CvmValue it = cvm_get_iter(vm, args[0]);
    if (it == CVM_UNBOUND) { cvm_decref(vm, acc); return CVM_UNBOUND; }
    for (;;) {
        bool ex = false;
        CvmValue item = cvm_iter_next(vm, it, &ex);
        if (ex) break;
        if (item == CVM_UNBOUND) { cvm_decref(vm, acc); cvm_decref(vm, it); return CVM_UNBOUND; }
        CvmValue next = CVM_UNBOUND;
        if (cvm_is_int_like(acc) && cvm_is_int_like(item)) {
            next = cvm_int_add(vm, acc, item);
        } else if ((cvm_is_int_like(acc) || (cvm_is_obj(acc) && cvm_as_obj(acc)->kind == CVM_OBJ_FLOAT)) &&
                   (cvm_is_int_like(item) || (cvm_is_obj(item) && cvm_as_obj(item)->kind == CVM_OBJ_FLOAT))) {
            double da = cvm_is_int_like(acc) ? cvm_int_to_double(acc) : ((const CvmFloat *)cvm_as_obj(acc))->val;
            double db = cvm_is_int_like(item) ? cvm_int_to_double(item) : ((const CvmFloat *)cvm_as_obj(item))->val;
            next = cvm_float_new(vm, da + db);
        } else {
            cvm_decref(vm, item);
            cvm_decref(vm, acc);
            cvm_decref(vm, it);
            cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for + in sum()");
            return CVM_UNBOUND;
        }
        cvm_decref(vm, acc);
        cvm_decref(vm, item);
        acc = next;
    }
    cvm_decref(vm, it);
    return acc;
}

static CvmValue bi_any(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "any() takes exactly one argument"); return CVM_UNBOUND; }
    CvmValue it = cvm_get_iter(vm, args[0]);
    if (it == CVM_UNBOUND) return CVM_UNBOUND;
    for (;;) {
        bool ex = false;
        CvmValue item = cvm_iter_next(vm, it, &ex);
        if (ex) { cvm_decref(vm, it); return CVM_FALSE; }
        if (item == CVM_UNBOUND) { cvm_decref(vm, it); return CVM_UNBOUND; }
        bool t = cvm_val_truthy(item);
        cvm_decref(vm, item);
        if (t) { cvm_decref(vm, it); return CVM_TRUE; }
    }
}

static CvmValue bi_all(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "all() takes exactly one argument"); return CVM_UNBOUND; }
    CvmValue it = cvm_get_iter(vm, args[0]);
    if (it == CVM_UNBOUND) return CVM_UNBOUND;
    for (;;) {
        bool ex = false;
        CvmValue item = cvm_iter_next(vm, it, &ex);
        if (ex) { cvm_decref(vm, it); return CVM_TRUE; }
        if (item == CVM_UNBOUND) { cvm_decref(vm, it); return CVM_UNBOUND; }
        bool t = cvm_val_truthy(item);
        cvm_decref(vm, item);
        if (!t) { cvm_decref(vm, it); return CVM_FALSE; }
    }
}

static CvmValue bi_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "repr() takes exactly one argument"); return CVM_UNBOUND; }
    return cvm_val_to_repr(vm, args[0]);
}

static CvmValue bi_ord(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    char tmp[7]; const char *p = NULL; uint32_t l = 0;
    if (argc != 1 || !cvm_str_view(args[0], tmp, &p, &l) || l != 1) {
        cvm_set_exception(vm, "TypeError", "ord() expected a character");
        return CVM_UNBOUND;
    }
    return cvm_from_smi((int64_t)(unsigned char)p[0]);
}

static CvmValue bi_chr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    int64_t code = 0;
    if (argc != 1 || !cvm_val_as_i64(args[0], &code) || code < 0 || code > 0x10FFFF) {
        cvm_set_exception(vm, "ValueError", "chr() arg not in range(0x110000)");
        return CVM_UNBOUND;
    }
    char buf[4];
    uint32_t len = 0;
    if (code < 0x80) {
        buf[0] = (char)code; len = 1;
    } else if (code < 0x800) {
        buf[0] = (char)(0xC0 | (code >> 6));
        buf[1] = (char)(0x80 | (code & 0x3F));
        len = 2;
    } else if (code < 0x10000) {
        buf[0] = (char)(0xE0 | (code >> 12));
        buf[1] = (char)(0x80 | ((code >> 6) & 0x3F));
        buf[2] = (char)(0x80 | (code & 0x3F));
        len = 3;
    } else {
        buf[0] = (char)(0xF0 | (code >> 18));
        buf[1] = (char)(0x80 | ((code >> 12) & 0x3F));
        buf[2] = (char)(0x80 | ((code >> 6) & 0x3F));
        buf[3] = (char)(0x80 | (code & 0x3F));
        len = 4;
    }
    return cvm_string_new(vm, buf, len);
}

static CvmValue bi_divmod(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) { cvm_set_exception(vm, "TypeError", "divmod expected 2 arguments"); return CVM_UNBOUND; }
    if (cvm_is_int_like(args[0]) && cvm_is_int_like(args[1])) {
        CvmValue q = CVM_UNBOUND, r = CVM_UNBOUND;
        if (!cvm_int_divmod(vm, args[0], args[1], &q, &r)) return CVM_UNBOUND;
        CvmTuple *t = cvm_tuple_new(vm, 2);
        t->items[0] = q;
        t->items[1] = r;
        return cvm_from_obj(t);
    }
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for divmod()");
    return CVM_UNBOUND;
}

static CvmValue bi_pow(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || argc > 3) { cvm_set_exception(vm, "TypeError", "pow expected 2 or 3 arguments"); return CVM_UNBOUND; }
    CvmValue mod = (argc == 3) ? args[2] : CVM_NONE;
    if (cvm_is_int_like(args[0]) && cvm_is_int_like(args[1]) && (mod == CVM_NONE || cvm_is_int_like(mod))) {
        return cvm_int_pow(vm, args[0], args[1], mod);
    }
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for pow()");
    return CVM_UNBOUND;
}

static CvmValue bi_round(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || argc > 2) { cvm_set_exception(vm, "TypeError", "round expected 1 or 2 arguments"); return CVM_UNBOUND; }
    if (cvm_is_int_like(args[0]) && argc == 1) {
        cvm_incref(args[0]);
        return args[0];
    }
    double d = 0.0;
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_FLOAT) {
        d = ((const CvmFloat *)cvm_as_obj(args[0]))->val;
    } else if (cvm_is_int_like(args[0])) {
        d = cvm_int_to_double(args[0]);
    } else {
        cvm_set_exception(vm, "TypeError", "round() argument must be a number");
        return CVM_UNBOUND;
    }
    if (argc == 1 || args[1] == CVM_NONE) {
        /* Round half to even */
        double fl = (double)(int64_t)d;
        if (d < 0.0 && fl > d) fl -= 1.0;
        double frac = d - fl;
        int64_t res = (int64_t)fl;
        if (frac > 0.5) res++;
        else if (frac == 0.5 && (res & 1LL) != 0) res++;
        return cvm_bigint_from_i64(vm, res);
    }
    int64_t ndigits = 0;
    if (!cvm_val_as_i64(args[1], &ndigits)) {
        cvm_set_exception(vm, "TypeError", "ndigits must be an integer");
        return CVM_UNBOUND;
    }
    double factor = 1.0;
    int64_t ad = ndigits < 0 ? -ndigits : ndigits;
    for (int64_t i = 0; i < ad; i++) factor *= 10.0;
    double scaled = (ndigits >= 0) ? (d * factor) : (d / factor);
    double fl = (double)(int64_t)scaled;
    if (scaled < 0.0 && fl > scaled) fl -= 1.0;
    double frac = scaled - fl;
    int64_t r = (int64_t)fl;
    if (frac > 0.5) r++;
    else if (frac == 0.5 && (r & 1LL) != 0) r++;
    double out = (ndigits >= 0) ? ((double)r / factor) : ((double)r * factor);
    return cvm_float_new(vm, out);
}

static CvmValue bi_sorted(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "sorted expected 1 positional argument"); return CVM_UNBOUND; }
    CvmList *lst = cvm_list_new(vm, 8);
    if (!cvm_list_extend_iter(vm, lst, args[0])) {
        cvm_decref(vm, cvm_from_obj(lst));
        return CVM_UNBOUND;
    }
    CvmValue sort_k = cvm_string_new(vm, "sort", 4);
    CvmValue sort_m = cvm_type_lookup_mro(vm->type_list, sort_k);
    cvm_decref(vm, sort_k);
    CvmValue lv = cvm_from_obj(lst);
    CvmValue r = cvm_call_value(vm, sort_m, &lv, 1, kwargs);
    if (r == CVM_UNBOUND && vm->exc_pending) {
        cvm_decref(vm, lv);
        return CVM_UNBOUND;
    }
    cvm_decref(vm, r);
    return lv;
}

static CvmValue bi_callable(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "callable() takes exactly one argument"); return CVM_UNBOUND; }
    if (!cvm_is_obj(args[0])) return CVM_FALSE;
    uint8_t k = cvm_as_obj(args[0])->kind;
    if (k == CVM_OBJ_FUNC || k == CVM_OBJ_BUILTIN_FN || k == CVM_OBJ_METHOD_DESCR ||
        k == CVM_OBJ_BOUND_METHOD || k == CVM_OBJ_TYPE || k == CVM_OBJ_GO_PROXY) {
        return CVM_TRUE;
    }
    if (k == CVM_OBJ_INSTANCE) {
        CvmValue ck = cvm_string_new(vm, "__call__", 8);
        bool has = cvm_type_lookup_mro(((const CvmInstance *)cvm_as_obj(args[0]))->type, ck) != CVM_UNBOUND;
        cvm_decref(vm, ck);
        return cvm_from_bool(has);
    }
    return CVM_FALSE;
}

static CvmValue bi_vars(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc == 0) {
        cvm_incref(cvm_from_obj(vm->globals));
        return cvm_from_obj(vm->globals);
    }
    if (argc == 1 && cvm_is_obj(args[0])) {
        CvmObjHeader *h = cvm_as_obj(args[0]);
        if (h->kind == CVM_OBJ_INSTANCE) {
            CvmDict *d = cvm_instance_get_dict(vm, (CvmInstance *)h);
            if (d == NULL) {
                cvm_set_exception(vm, "TypeError", "vars() argument must have __dict__ attribute");
                return CVM_UNBOUND;
            }
            cvm_incref(cvm_from_obj(d));
            return cvm_from_obj(d);
        }
        if (h->kind == CVM_OBJ_TYPE) {
            CvmDict *d = ((CvmType *)h)->dict;
            cvm_incref(cvm_from_obj(d));
            return cvm_from_obj(d);
        }
        if (h->kind == CVM_OBJ_MODULE) {
            CvmDict *d = ((CvmModule *)h)->dict;
            cvm_incref(cvm_from_obj(d));
            return cvm_from_obj(d);
        }
    }
    cvm_set_exception(vm, "TypeError", "vars() argument must have __dict__ attribute");
    return CVM_UNBOUND;
}

static CvmValue bi_dir(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmSet *names = cvm_set_new(vm, 16, false);
    if (argc == 0) {
        uint32_t n = cvm_dict_nentries(vm->globals);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (cvm_dict_entry_at_idx(vm->globals, i, &k, &v)) cvm_set_add(vm, names, k);
        }
    } else {
        CvmType *tp = cvm_val_type(vm, args[0]);
        if (tp != NULL && tp->mro != NULL) {
            for (uint16_t m = 0; m < tp->mro->hdr.aux; m++) {
                CvmType *mt = (CvmType *)cvm_as_obj(tp->mro->items[m]);
                if (mt->dict != NULL) {
                    uint32_t n = cvm_dict_nentries(mt->dict);
                    for (uint32_t i = 0; i < n; i++) {
                        CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                        if (cvm_dict_entry_at_idx(mt->dict, i, &k, &v)) cvm_set_add(vm, names, k);
                    }
                }
            }
        }
        if (cvm_is_obj(args[0])) {
            CvmObjHeader *h = cvm_as_obj(args[0]);
            if (h->kind == CVM_OBJ_INSTANCE) {
                CvmInstance *inst = (CvmInstance *)h;
                for (const CvmShape *s = inst->shape; s != NULL && s->slot_idx != 0xFFFFU; s = s->parent) {
                    if (s->slot_idx < inst->slot_cap && inst->slots[s->slot_idx] != CVM_UNBOUND) {
                        cvm_set_add(vm, names, s->attr_name);
                    }
                }
            } else if (h->kind == CVM_OBJ_MODULE) {
                CvmDict *md = ((CvmModule *)h)->dict;
                uint32_t n = cvm_dict_nentries(md);
                for (uint32_t i = 0; i < n; i++) {
                    CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                    if (cvm_dict_entry_at_idx(md, i, &k, &v)) cvm_set_add(vm, names, k);
                }
            }
        }
    }
    CvmValue sv = cvm_from_obj(names);
    CvmValue res = bi_sorted(vm, &sv, 1, NULL);
    cvm_decref(vm, sv);
    return res;
}

static CvmValue bi_enumerate(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    if (argc < 1 || argc > 2) {
        cvm_set_exception(vm, "TypeError", "enumerate expected 1 or 2 arguments");
        return CVM_UNBOUND;
    }
    int64_t start = 0;
    if (argc == 2) {
        if (!cvm_val_as_i64(args[1], &start)) {
            cvm_set_exception(vm, "TypeError", "enumerate start must be an integer");
            return CVM_UNBOUND;
        }
    } else if (kwargs != NULL) {
        CvmValue ks = cvm_string_new(vm, "start", 5);
        CvmValue sv = CVM_UNBOUND;
        if (cvm_dict_get(kwargs, ks, &sv)) cvm_val_as_i64(sv, &start);
        cvm_decref(vm, ks);
    }
    CvmValue it = cvm_get_iter(vm, args[0]);
    if (it == CVM_UNBOUND) return CVM_UNBOUND;
    CvmIter *en = iter_alloc(vm, CVM_ITER_ENUMERATE, 0, it, CVM_NONE, start, 0, 1);
    cvm_decref(vm, it);
    return cvm_from_obj(en);
}

static CvmValue bi_zip(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmTuple *iters = cvm_tuple_new(vm, (uint16_t)argc);
    for (uint32_t i = 0; i < argc; i++) {
        CvmValue it = cvm_get_iter(vm, args[i]);
        if (it == CVM_UNBOUND) {
            cvm_decref(vm, cvm_from_obj(iters));
            return CVM_UNBOUND;
        }
        iters->items[i] = it; /* steals ref */
    }
    CvmIter *z = iter_alloc(vm, CVM_ITER_ZIP, 0, cvm_from_obj(iters), CVM_NONE, 0, 0, 1);
    cvm_decref(vm, cvm_from_obj(iters));
    return cvm_from_obj(z);
}

static CvmValue bi_reversed(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "reversed expected 1 argument"); return CVM_UNBOUND; }
    CvmValue obj = args[0];
    int64_t len = 0;
    if (cvm_is_sstr(obj)) {
        len = (int64_t)cvm_sstr_len(obj);
    } else if (cvm_is_obj(obj)) {
        const CvmObjHeader *h = cvm_as_obj(obj);
        if (h->kind == CVM_OBJ_LIST) len = (int64_t)((const CvmList *)h)->len;
        else if (h->kind == CVM_OBJ_TUPLE) len = (int64_t)h->aux;
        else if (h->kind == CVM_OBJ_STRING) len = (int64_t)((const CvmString *)h)->len;
        else if (h->kind == CVM_OBJ_RANGE) len = cvm_range_len((const CvmRange *)h);
        else {
            cvm_set_exception(vm, "TypeError", "object is not reversible");
            return CVM_UNBOUND;
        }
    } else {
        cvm_set_exception(vm, "TypeError", "object is not reversible");
        return CVM_UNBOUND;
    }
    return cvm_from_obj(iter_alloc(vm, CVM_ITER_REVERSED, 0, obj, CVM_NONE, len - 1, 0, -1));
}

static CvmValue bi_map(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) { cvm_set_exception(vm, "TypeError", "map() must have at least two arguments"); return CVM_UNBOUND; }
    uint16_t n = (uint16_t)(argc - 1);
    CvmTuple *iters = cvm_tuple_new(vm, n);
    for (uint16_t i = 0; i < n; i++) {
        CvmValue it = cvm_get_iter(vm, args[i + 1]);
        if (it == CVM_UNBOUND) {
            cvm_decref(vm, cvm_from_obj(iters));
            return CVM_UNBOUND;
        }
        iters->items[i] = it;
    }
    CvmIter *m = iter_alloc(vm, CVM_ITER_MAP, 0, cvm_from_obj(iters), args[0], 0, 0, 1);
    cvm_decref(vm, cvm_from_obj(iters));
    return cvm_from_obj(m);
}

static CvmValue bi_filter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) { cvm_set_exception(vm, "TypeError", "filter expected 2 arguments"); return CVM_UNBOUND; }
    CvmValue it = cvm_get_iter(vm, args[1]);
    if (it == CVM_UNBOUND) return CVM_UNBOUND;
    CvmIter *f = iter_alloc(vm, CVM_ITER_FILTER, 0, it, args[0], 0, 0, 1);
    cvm_decref(vm, it);
    return cvm_from_obj(f);
}

/* --- Builtin Type Constructors (tp_call) --- */

static CvmValue ctor_bool(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)cls; (void)kw;
    if (argc == 0) return CVM_FALSE;
    return cvm_from_bool(cvm_val_truthy(args[0]));
}

static CvmValue ctor_int(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    if (argc == 0) return cvm_from_smi(0);
    if (argc == 1) {
        if (cvm_is_int_like(args[0])) {
            if (args[0] == CVM_TRUE) return cvm_from_smi(1);
            if (args[0] == CVM_FALSE) return cvm_from_smi(0);
            cvm_incref(args[0]);
            return args[0];
        }
        if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_FLOAT) {
            double d = ((const CvmFloat *)cvm_as_obj(args[0]))->val;
            return cvm_bigint_from_i64(vm, (int64_t)d);
        }
        char tmp[7]; const char *p = NULL; uint32_t l = 0;
        if (cvm_str_view(args[0], tmp, &p, &l)) {
            return cvm_bigint_from_str(vm, p, l, 10);
        }
        cvm_set_exception(vm, "TypeError", "int() argument must be a string or a number");
        return CVM_UNBOUND;
    }
    if (argc == 2) {
        char tmp[7]; const char *p = NULL; uint32_t l = 0;
        int64_t base = 10;
        if (!cvm_str_view(args[0], tmp, &p, &l) || !cvm_val_as_i64(args[1], &base)) {
            cvm_set_exception(vm, "TypeError", "int() can't convert non-string with explicit base");
            return CVM_UNBOUND;
        }
        return cvm_bigint_from_str(vm, p, l, (int)base);
    }
    cvm_set_exception(vm, "TypeError", "int() takes at most 2 arguments");
    return CVM_UNBOUND;
}

static CvmValue ctor_float(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    if (argc == 0) return cvm_float_new(vm, 0.0);
    if (cvm_is_int_like(args[0])) return cvm_float_new(vm, cvm_int_to_double(args[0]));
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_FLOAT) {
        cvm_incref(args[0]);
        return args[0];
    }
    char tmp[7]; const char *p = NULL; uint32_t l = 0;
    if (cvm_str_view(args[0], tmp, &p, &l)) {
        char *buf = (char *)malloc((size_t)l + 1);
        if (!buf) abort();
        memcpy(buf, p, l);
        buf[l] = '\0';
        char *end = NULL;
        double d = strtod(buf, &end);
        while (end && (*end == ' ' || *end == '\t' || *end == '\n' || *end == '\r')) end++;
        bool ok = (end != buf && *end == '\0');
        free(buf);
        if (ok) return cvm_float_new(vm, d);
        cvm_set_exception(vm, "ValueError", "could not convert string to float");
        return CVM_UNBOUND;
    }
    cvm_set_exception(vm, "TypeError", "float() argument must be a string or a number");
    return CVM_UNBOUND;
}

static CvmValue ctor_str(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    if (argc == 0) return cvm_string_new(vm, "", 0);
    return cvm_val_to_str(vm, args[0]);
}

static CvmValue ctor_list(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    CvmList *lst = cvm_list_new(vm, 8);
    if (argc == 1) {
        if (!cvm_list_extend_iter(vm, lst, args[0])) {
            cvm_decref(vm, cvm_from_obj(lst));
            return CVM_UNBOUND;
        }
    }
    return cvm_from_obj(lst);
}

static CvmValue ctor_tuple(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    if (argc == 0) return cvm_from_obj(cvm_tuple_new(vm, 0));
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_TUPLE) {
        cvm_incref(args[0]);
        return args[0];
    }
    CvmList *tmp = cvm_list_new(vm, 8);
    if (!cvm_list_extend_iter(vm, tmp, args[0])) {
        cvm_decref(vm, cvm_from_obj(tmp));
        return CVM_UNBOUND;
    }
    CvmTuple *t = cvm_tuple_new(vm, (uint16_t)tmp->len);
    for (uint16_t i = 0; i < (uint16_t)tmp->len; i++) {
        cvm_incref(tmp->items[i]);
        t->items[i] = tmp->items[i];
    }
    cvm_decref(vm, cvm_from_obj(tmp));
    return cvm_from_obj(t);
}

static CvmValue ctor_dict(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)cls;
    /* Split-table fast path for dict(k=v, ...) with no positional args */
    if (argc == 0 && kwargs != NULL && kwargs->count > 0) {
        return cvm_from_obj(cvm_dict_copy(vm, kwargs));
    }
    CvmDict *d = cvm_dict_new(vm, 8);
    if (argc == 1) {
        CvmValue uk = cvm_string_new(vm, "update", 6);
        CvmValue um = cvm_type_lookup_mro(vm->type_dict, uk);
        cvm_decref(vm, uk);
        CvmValue call_args[2] = { cvm_from_obj(d), args[0] };
        CvmValue r = cvm_call_value(vm, um, call_args, 2, kwargs);
        if (r == CVM_UNBOUND && vm->exc_pending) {
            cvm_decref(vm, cvm_from_obj(d));
            return CVM_UNBOUND;
        }
        cvm_decref(vm, r);
        return cvm_from_obj(d);
    }
    if (kwargs != NULL) {
        uint32_t n = cvm_dict_nentries(kwargs);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (cvm_dict_entry_at_idx(kwargs, i, &k, &v)) cvm_dict_set(vm, d, k, v);
        }
    }
    return cvm_from_obj(d);
}

static CvmValue ctor_set_impl(CvmVM *vm, const CvmValue *args, uint32_t argc, bool frozen) {
    CvmSet *s = cvm_set_new(vm, 8, frozen);
    if (argc == 1) {
        CvmValue it = cvm_get_iter(vm, args[0]);
        if (it == CVM_UNBOUND) { cvm_decref(vm, cvm_from_obj(s)); return CVM_UNBOUND; }
        for (;;) {
            bool ex = false;
            CvmValue item = cvm_iter_next(vm, it, &ex);
            if (ex) break;
            if (item == CVM_UNBOUND) {
                cvm_decref(vm, it);
                cvm_decref(vm, cvm_from_obj(s));
                return CVM_UNBOUND;
            }
            bool ok = cvm_set_add(vm, s, item);
            cvm_decref(vm, item);
            if (!ok) {
                cvm_decref(vm, it);
                cvm_decref(vm, cvm_from_obj(s));
                return CVM_UNBOUND;
            }
        }
        cvm_decref(vm, it);
    }
    return cvm_from_obj(s);
}

static CvmValue ctor_set(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    return ctor_set_impl(vm, args, argc, false);
}

static CvmValue ctor_frozenset(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    return ctor_set_impl(vm, args, argc, true);
}

static CvmValue ctor_range(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    int64_t start = 0, stop = 0, step = 1;
    if (argc == 1) {
        if (!cvm_val_as_i64(args[0], &stop)) {
            cvm_set_exception(vm, "TypeError", "range() integer end argument expected");
            return CVM_UNBOUND;
        }
    } else if (argc == 2) {
        if (!cvm_val_as_i64(args[0], &start) || !cvm_val_as_i64(args[1], &stop)) {
            cvm_set_exception(vm, "TypeError", "range() integer arguments expected");
            return CVM_UNBOUND;
        }
    } else if (argc == 3) {
        if (!cvm_val_as_i64(args[0], &start) || !cvm_val_as_i64(args[1], &stop) || !cvm_val_as_i64(args[2], &step)) {
            cvm_set_exception(vm, "TypeError", "range() integer arguments expected");
            return CVM_UNBOUND;
        }
        if (step == 0) {
            cvm_set_exception(vm, "ValueError", "range() arg 3 must not be zero");
            return CVM_UNBOUND;
        }
    } else {
        cvm_set_exception(vm, "TypeError", "range expected 1 to 3 arguments");
        return CVM_UNBOUND;
    }
    return cvm_from_obj(cvm_range_new(vm, start, stop, step));
}

/* --- Lightweight Built-in Modules: sys & time --- */

static CvmValue time_perf_counter_ns(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    int64_t ns = (int64_t)ts.tv_sec * 1000000000LL + (int64_t)ts.tv_nsec;
    return cvm_bigint_from_i64(vm, ns);
}

static CvmModule *get_or_create_builtin_module(CvmVM *vm, const char *name) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmValue existing = CVM_UNBOUND;
    if (vm->modules != NULL && cvm_dict_get(vm->modules, nv, &existing)) {
        cvm_decref(vm, nv);
        cvm_incref(existing);
        return (CvmModule *)cvm_as_obj(existing);
    }

    if (strcmp(name, "sys") == 0) {
        CvmModule *m = cvm_module_new(vm, nv);
        CvmList *argv = cvm_list_new(vm, 1);
        CvmValue empty = cvm_string_new(vm, "", 0);
        cvm_list_append(vm, argv, empty);
        cvm_decref(vm, empty);
        CvmValue k_argv = cvm_string_new(vm, "argv", 4);
        cvm_dict_set(vm, m->dict, k_argv, cvm_from_obj(argv));
        cvm_decref(vm, k_argv);
        cvm_decref(vm, cvm_from_obj(argv));
        cvm_dict_set(vm, vm->modules, nv, cvm_from_obj(m));
        cvm_decref(vm, nv);
        return m;
    }
    if (strcmp(name, "time") == 0) {
        CvmModule *m = cvm_module_new(vm, nv);
        CvmValue k1 = cvm_string_new(vm, "perf_counter_ns", 15);
        CvmBuiltinFn *f1 = cvm_builtin_fn_new(vm, time_perf_counter_ns, k1);
        cvm_dict_set(vm, m->dict, k1, cvm_from_obj(f1));
        cvm_decref(vm, cvm_from_obj(f1));
        cvm_decref(vm, k1);

        CvmValue k2 = cvm_string_new(vm, "monotonic_ns", 12);
        CvmBuiltinFn *f2 = cvm_builtin_fn_new(vm, time_perf_counter_ns, k2);
        cvm_dict_set(vm, m->dict, k2, cvm_from_obj(f2));
        cvm_decref(vm, cvm_from_obj(f2));
        cvm_decref(vm, k2);

        cvm_dict_set(vm, vm->modules, nv, cvm_from_obj(m));
        cvm_decref(vm, nv);
        return m;
    }

    cvm_decref(vm, nv);
    return NULL;
}

CvmValue cvm_import_name(CvmVM *vm, CvmValue name) {
    char tmp[7]; const char *p = NULL; uint32_t l = 0;
    if (!cvm_str_view(name, tmp, &p, &l)) {
        cvm_set_exception(vm, "ImportError", "module name must be str");
        return CVM_UNBOUND;
    }
    char cname[64];
    if (l >= sizeof(cname)) l = sizeof(cname) - 1;
    memcpy(cname, p, l);
    cname[l] = '\0';
    CvmModule *m = get_or_create_builtin_module(vm, cname);
    if (m != NULL) {
        return cvm_from_obj(m);
    }
    cvm_set_exception(vm, "ModuleNotFoundError", "No module named");
    return CVM_UNBOUND;
}

CvmValue cvm_import_from(CvmVM *vm, CvmValue mod, CvmValue sym) {
    CvmValue v = cvm_getattr(vm, mod, sym);
    if (v == CVM_UNBOUND && vm->exc_pending) {
        cvm_set_exception(vm, "ImportError", "cannot import name");
        return CVM_UNBOUND;
    }
    return v;
}

/* --- Registration --- */

static void reg_bi(CvmVM *vm, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmBuiltinFn *b = cvm_builtin_fn_new(vm, fn, nv);
    cvm_dict_set(vm, vm->builtins, nv, cvm_from_obj(b));
    cvm_decref(vm, cvm_from_obj(b));
    cvm_decref(vm, nv);
}

void cvm_builtins_init(CvmVM *vm) {
    vm->modules = cvm_dict_new(vm, 8);

    /* Wire tp_call constructors on builtin types */
    vm->type_bool->tp_call      = ctor_bool;
    vm->type_int->tp_call       = ctor_int;
    vm->type_float->tp_call     = ctor_float;
    vm->type_str->tp_call       = ctor_str;
    vm->type_list->tp_call      = ctor_list;
    vm->type_tuple->tp_call     = ctor_tuple;
    vm->type_dict->tp_call      = ctor_dict;
    vm->type_set->tp_call       = ctor_set;
    vm->type_frozenset->tp_call = ctor_frozenset;
    vm->type_range->tp_call     = ctor_range;

    /* Register type methods */
    cvm_dict_register_methods(vm);
    cvm_str_register_methods(vm);
    cvm_seq_register_methods(vm);

    /* Register range type in builtins */
    CvmValue rname = cvm_string_new(vm, "range", 5);
    cvm_dict_set(vm, vm->builtins, rname, cvm_from_obj(vm->type_range));
    cvm_decref(vm, rname);

    /* Register hot builtin functions */
    reg_bi(vm, "len", bi_len);
    reg_bi(vm, "iter", bi_iter);
    reg_bi(vm, "next", bi_next);
    reg_bi(vm, "id", bi_id);
    reg_bi(vm, "hash", bi_hash);
    reg_bi(vm, "abs", bi_abs);
    reg_bi(vm, "min", bi_min);
    reg_bi(vm, "max", bi_max);
    reg_bi(vm, "sum", bi_sum);
    reg_bi(vm, "any", bi_any);
    reg_bi(vm, "all", bi_all);
    reg_bi(vm, "enumerate", bi_enumerate);
    reg_bi(vm, "zip", bi_zip);
    reg_bi(vm, "reversed", bi_reversed);
    reg_bi(vm, "map", bi_map);
    reg_bi(vm, "filter", bi_filter);
    reg_bi(vm, "repr", bi_repr);
    reg_bi(vm, "ord", bi_ord);
    reg_bi(vm, "chr", bi_chr);
    reg_bi(vm, "divmod", bi_divmod);
    reg_bi(vm, "pow", bi_pow);
    reg_bi(vm, "round", bi_round);
    reg_bi(vm, "sorted", bi_sorted);
    reg_bi(vm, "callable", bi_callable);
    reg_bi(vm, "vars", bi_vars);
    reg_bi(vm, "dir", bi_dir);
}

void cvm_builtins_destroy(CvmVM *vm) {
    if (vm->modules != NULL) {
        CvmDict *m = vm->modules;
        vm->modules = NULL;
        cvm_decref(vm, cvm_from_obj(m));
    }
}
