//go:build cvm && cgo

#include "../cvm_val.h"

#include <stdlib.h>

/* --- Generic value rich comparison helper (<, ==, >) for sort/tuple/list --- */

static int seq_val_cmp(CvmVM *vm, CvmValue a, CvmValue b, bool *err) {
    /* Ultra-fast SMI path */
    if (CVM_LIKELY(cvm_is_smi(a) && cvm_is_smi(b))) {
        int64_t ia = cvm_as_smi(a), ib = cvm_as_smi(b);
        return (ia > ib) - (ia < ib);
    }
    /* Fast inline short string path */
    if (cvm_is_sstr(a) && cvm_is_sstr(b)) {
        return cvm_str_cmp(a, b);
    }
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        return cvm_int_cmp(a, b);
    }
    /* Numeric int/float comparison */
    bool a_int = cvm_is_int_like(a);
    bool b_int = cvm_is_int_like(b);
    bool a_flt = cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT;
    bool b_flt = cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_FLOAT;
    if ((a_int || a_flt) && (b_int || b_flt)) {
        double da = a_flt ? ((const CvmFloat *)cvm_as_obj(a))->val : cvm_int_to_double(a);
        double db = b_flt ? ((const CvmFloat *)cvm_as_obj(b))->val : cvm_int_to_double(b);
        return (da > db) - (da < db);
    }
    /* String comparison */
    if ((cvm_is_sstr(a) || (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_STRING)) &&
        (cvm_is_sstr(b) || (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_STRING))) {
        return cvm_str_cmp(a, b);
    }
    if (cvm_is_obj(a) && cvm_is_obj(b)) {
        const CvmObjHeader *ha = cvm_as_obj(a);
        const CvmObjHeader *hb = cvm_as_obj(b);
        if (ha->kind == CVM_OBJ_TUPLE && hb->kind == CVM_OBJ_TUPLE) {
            return cvm_tuple_richcmp(vm, (const CvmTuple *)ha, (const CvmTuple *)hb, err);
        }
        if (ha->kind == CVM_OBJ_LIST && hb->kind == CVM_OBJ_LIST) {
            return cvm_list_richcmp(vm, (const CvmList *)ha, (const CvmList *)hb, err);
        }
        if (ha->kind == CVM_OBJ_INSTANCE || hb->kind == CVM_OBJ_INSTANCE ||
            ha->kind == CVM_OBJ_GO_PROXY || hb->kind == CVM_OBJ_GO_PROXY) {
            /* Instance rich comparison via __lt__ / reflected __gt__,
             * mirroring cvm_instance_richcmp in the VM compare path. */
            CvmType *ta = cvm_val_type(vm, a);
            CvmValue k_lt = cvm_string_new(vm, "__lt__", 6);
            CvmValue fn = (ta != NULL) ? cvm_type_lookup_mro(ta, k_lt) : CVM_UNBOUND;
            cvm_decref(vm, k_lt);
            if (fn != CVM_UNBOUND) {
                CvmValue cargs[2] = { a, b };
                CvmValue r = cvm_call_value(vm, fn, cargs, 2, NULL);
                if (r == CVM_UNBOUND) { *err = true; return 0; }
                if (r != CVM_NOT_IMPL) {
                    bool lt = cvm_val_truthy(r);
                    cvm_decref(vm, r);
                    if (lt) return -1;
                    CvmValue k_gt = cvm_string_new(vm, "__gt__", 6);
                    CvmValue gfn = (ta != NULL) ? cvm_type_lookup_mro(ta, k_gt) : CVM_UNBOUND;
                    cvm_decref(vm, k_gt);
                    if (gfn != CVM_UNBOUND) {
                        CvmValue gr = cvm_call_value(vm, gfn, cargs, 2, NULL);
                        if (gr == CVM_UNBOUND) { *err = true; return 0; }
                        bool gt = (gr != CVM_NOT_IMPL) && cvm_val_truthy(gr);
                        cvm_decref(vm, gr);
                        return gt ? 1 : 0;
                    }
                    return 0;
                }
                cvm_decref(vm, r);
            }
            CvmType *tb = cvm_val_type(vm, b);
            CvmValue k_gt = cvm_string_new(vm, "__gt__", 6);
            CvmValue gfn = (tb != NULL) ? cvm_type_lookup_mro(tb, k_gt) : CVM_UNBOUND;
            cvm_decref(vm, k_gt);
            if (gfn != CVM_UNBOUND) {
                CvmValue cargs[2] = { b, a };
                CvmValue r = cvm_call_value(vm, gfn, cargs, 2, NULL);
                if (r == CVM_UNBOUND) { *err = true; return 0; }
                if (r != CVM_NOT_IMPL) {
                    bool gt = cvm_val_truthy(r);
                    cvm_decref(vm, r);
                    return gt ? -1 : 0;
                }
                cvm_decref(vm, r);
            }
        }
    }
    *err = true;
    cvm_set_exception(vm, "TypeError", "'<' not supported between instances");
    return 0;
}

/* --- CvmSlice & Index Normalization --- */

CvmSlice *cvm_slice_new(CvmVM *vm, CvmValue start, CvmValue stop, CvmValue step) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmSlice);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmSlice *sl = (CvmSlice *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&sl->hdr, CVM_OBJ_SLICE, 0, cls, 0);
    sl->start = start;
    sl->stop = stop;
    sl->step = step;
    cvm_incref(start);
    cvm_incref(stop);
    cvm_incref(step);
    cvm_gc_track(vm, &sl->hdr);
    return sl;
}

bool cvm_normalize_slice(CvmVM *vm, CvmValue start_v, CvmValue stop_v, CvmValue step_v,
                         int64_t length, int64_t *out_start, int64_t *out_stop,
                         int64_t *out_step, int64_t *out_slicelen) {
    int64_t step = 1;
    if (step_v != CVM_NONE && step_v != CVM_UNBOUND) {
        if (!cvm_val_as_i64(step_v, &step)) {
            cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
            return false;
        }
        if (step == 0) {
            cvm_set_exception(vm, "ValueError", "slice step cannot be zero");
            return false;
        }
    }

    int64_t start = 0;
    if (start_v == CVM_NONE || start_v == CVM_UNBOUND) {
        start = (step < 0) ? (length - 1) : 0;
    } else {
        if (!cvm_val_as_i64(start_v, &start)) {
            cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
            return false;
        }
        if (start < 0) {
            start += length;
            if (start < 0) start = (step < 0) ? -1 : 0;
        } else if (start >= length) {
            start = (step < 0) ? (length - 1) : length;
        }
    }

    int64_t stop = 0;
    if (stop_v == CVM_NONE || stop_v == CVM_UNBOUND) {
        stop = (step < 0) ? -1 : length;
    } else {
        if (!cvm_val_as_i64(stop_v, &stop)) {
            cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
            return false;
        }
        if (stop < 0) {
            stop += length;
            if (stop < 0) stop = (step < 0) ? -1 : 0;
        } else if (stop >= length) {
            stop = (step < 0) ? (length - 1) : length;
        }
    }

    int64_t slicelen = 0;
    if (step > 0) {
        if (start < stop) slicelen = (stop - start - 1) / step + 1;
    } else {
        if (stop < start) slicelen = (start - stop - 1) / (-step) + 1;
    }

    *out_start = start;
    *out_stop = stop;
    *out_step = step;
    *out_slicelen = slicelen;
    return true;
}

/* --- List Operations & Methods --- */

CvmValue cvm_list_concat(CvmVM *vm, CvmList *a, CvmList *b) {
    uint32_t total = a->len + b->len;
    CvmList *res = cvm_list_new(vm, total);
    for (uint32_t i = 0; i < a->len; i++) {
        cvm_incref(a->items[i]);
        res->items[res->len++] = a->items[i];
    }
    for (uint32_t i = 0; i < b->len; i++) {
        cvm_incref(b->items[i]);
        res->items[res->len++] = b->items[i];
    }
    return cvm_from_obj(res);
}

CvmValue cvm_list_repeat(CvmVM *vm, CvmList *a, int64_t n) {
    if (n <= 0 || a->len == 0) {
        return cvm_from_obj(cvm_list_new(vm, 0));
    }
    uint32_t total = (uint32_t)((int64_t)a->len * n);
    CvmList *res = cvm_list_new(vm, total);
    for (int64_t r = 0; r < n; r++) {
        for (uint32_t i = 0; i < a->len; i++) {
            cvm_incref(a->items[i]);
            res->items[res->len++] = a->items[i];
        }
    }
    return cvm_from_obj(res);
}

CvmValue cvm_list_slice(CvmVM *vm, CvmList *a, CvmValue start_v, CvmValue stop_v, CvmValue step_v) {
    int64_t start = 0, stop = 0, step = 1, slicelen = 0;
    if (!cvm_normalize_slice(vm, start_v, stop_v, step_v, (int64_t)a->len, &start, &stop, &step, &slicelen)) {
        return CVM_UNBOUND;
    }
    CvmList *res = cvm_list_new(vm, (uint32_t)slicelen);
    for (int64_t i = 0, cur = start; i < slicelen; i++, cur += step) {
        CvmValue item = a->items[cur];
        cvm_incref(item);
        res->items[res->len++] = item;
    }
    return cvm_from_obj(res);
}

bool cvm_list_delitem(CvmVM *vm, CvmList *a, CvmValue key) {
    int64_t idx = 0;
    if (cvm_val_as_i64(key, &idx)) {
        int64_t n = (int64_t)a->len;
        if (idx < 0) idx += n;
        if (idx < 0 || idx >= n) {
            cvm_set_exception(vm, "IndexError", "list assignment index out of range");
            return false;
        }
        CvmValue old = a->items[idx];
        for (uint32_t i = (uint32_t)idx; i + 1 < a->len; i++) {
            a->items[i] = a->items[i + 1];
        }
        a->len--;
        cvm_decref(vm, old);
        return true;
    }
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
        CvmSlice *sl = (CvmSlice *)cvm_as_obj(key);
        int64_t start = 0, stop = 0, step = 1, slicelen = 0;
        if (!cvm_normalize_slice(vm, sl->start, sl->stop, sl->step, (int64_t)a->len, &start, &stop, &step, &slicelen)) {
            return false;
        }
        if (slicelen == 0) return true;
        if (step == 1) {
            for (int64_t i = start; i < start + slicelen; i++) {
                cvm_decref(vm, a->items[i]);
            }
            uint32_t tail = a->len - (uint32_t)(start + slicelen);
            if (tail > 0) {
                memmove(a->items + start, a->items + start + slicelen, (size_t)tail * sizeof(CvmValue));
            }
            a->len -= (uint32_t)slicelen;
            return true;
        }
        /* General step deletion: mark indices and compact */
        uint8_t *del = (uint8_t *)calloc(a->len, 1);
        if (!del) abort();
        for (int64_t i = 0, cur = start; i < slicelen; i++, cur += step) {
            del[cur] = 1;
        }
        uint32_t w = 0;
        for (uint32_t i = 0; i < a->len; i++) {
            if (del[i]) {
                cvm_decref(vm, a->items[i]);
            } else {
                a->items[w++] = a->items[i];
            }
        }
        a->len = w;
        free(del);
        return true;
    }
    cvm_set_exception(vm, "TypeError", "list indices must be integers or slices");
    return false;
}

bool cvm_list_extend_iter(CvmVM *vm, CvmList *lst, CvmValue iterable) {
    /* Fast paths for list/tuple */
    if (cvm_is_obj(iterable)) {
        const CvmObjHeader *h = cvm_as_obj(iterable);
        if (h->kind == CVM_OBJ_LIST) {
            CvmList *other = (CvmList *)h;
            uint32_t n = other->len; /* snapshot for self-extend lst.extend(lst) */
            for (uint32_t i = 0; i < n; i++) {
                cvm_list_append(vm, lst, other->items[i]);
            }
            return true;
        }
        if (h->kind == CVM_OBJ_TUPLE) {
            const CvmTuple *t = (const CvmTuple *)h;
            for (uint16_t i = 0; i < t->hdr.aux; i++) {
                cvm_list_append(vm, lst, t->items[i]);
            }
            return true;
        }
    }
    CvmValue it = cvm_get_iter(vm, iterable);
    if (it == CVM_UNBOUND) return false;
    for (;;) {
        bool ex = false;
        CvmValue item = cvm_iter_next(vm, it, &ex);
        if (ex) break;
        if (item == CVM_UNBOUND) {
            cvm_decref(vm, it);
            return false;
        }
        cvm_list_append(vm, lst, item);
        cvm_decref(vm, item);
    }
    cvm_decref(vm, it);
    return true;
}

int cvm_list_richcmp(CvmVM *vm, const CvmList *a, const CvmList *b, bool *err) {
    uint32_t minl = a->len < b->len ? a->len : b->len;
    for (uint32_t i = 0; i < minl; i++) {
        if (a->items[i] == b->items[i]) continue;
        if (cvm_val_equal_vm(vm, a->items[i], b->items[i])) continue;
        return seq_val_cmp(vm, a->items[i], b->items[i], err);
    }
    return (a->len > b->len) - (a->len < b->len);
}

/* Stable top-down merge sort for list.sort(key=..., reverse=...) */
typedef struct SortEntry {
    CvmValue key;
    CvmValue val;
} SortEntry;

static bool merge_sort_rec(CvmVM *vm, SortEntry *arr, SortEntry *tmp,
                           uint32_t lo, uint32_t hi, bool reverse) {
    if (hi - lo <= 1) return true;
    uint32_t mid = lo + (hi - lo) / 2;
    if (!merge_sort_rec(vm, arr, tmp, lo, mid, reverse)) return false;
    if (!merge_sort_rec(vm, arr, tmp, mid, hi, reverse)) return false;

    uint32_t i = lo, j = mid, k = lo;
    while (i < mid && j < hi) {
        bool err = false;
        int c = seq_val_cmp(vm, arr[i].key, arr[j].key, &err);
        if (err) return false;
        bool take_left = reverse ? (c >= 0) : (c <= 0);
        if (take_left) {
            tmp[k++] = arr[i++];
        } else {
            tmp[k++] = arr[j++];
        }
    }
    while (i < mid) tmp[k++] = arr[i++];
    while (j < hi)  tmp[k++] = arr[j++];
    memcpy(arr + lo, tmp + lo, (size_t)(hi - lo) * sizeof(SortEntry));
    return true;
}

static CvmList *expect_list_self(CvmVM *vm, const CvmValue *args, uint32_t argc) {
    if (argc < 1 || !cvm_is_obj(args[0])) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'list' object");
        return NULL;
    }
    CvmObjHeader *h = cvm_as_obj(args[0]);
    if (h->kind == CVM_OBJ_LIST) return (CvmList *)h;
    /* Subclass instances (e.g. via super().__method__) carry the list in base_val. */
    if (h->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)h)->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_LIST) return (CvmList *)cvm_as_obj(bv);
    }
    cvm_set_exception(vm, "TypeError", "descriptor requires a 'list' object");
    return NULL;
}

static CvmValue list_m_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmList *lst = expect_list_self(vm, args, argc);
    if (!lst) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "list.__getitem__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmValue key = args[1];
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
        CvmSlice *sl = (CvmSlice *)cvm_as_obj(key);
        return cvm_list_slice(vm, lst, sl->start, sl->stop, sl->step);
    }
    int64_t idx = 0;
    if (!cvm_val_as_i64(key, &idx)) {
        cvm_set_exception(vm, "TypeError", "list indices must be integers or slices");
        return CVM_UNBOUND;
    }
    int64_t n = (int64_t)lst->len;
    if (idx < 0) idx += n;
    if (idx < 0 || idx >= n) {
        cvm_set_exception(vm, "IndexError", "list index out of range");
        return CVM_UNBOUND;
    }
    CvmValue item = lst->items[idx];
    cvm_incref(item);
    return item;
}

static CvmValue tuple_m_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc < 1 || !cvm_is_obj(args[0])) {
        if (argc >= 1) cvm_set_exception(vm, "TypeError", "descriptor requires a 'tuple' object");
        return CVM_UNBOUND;
    }
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "tuple.__getitem__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmValue selfv = args[0];
    if (cvm_as_obj(selfv)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(selfv))->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_TUPLE) selfv = bv;
    }
    if (cvm_as_obj(selfv)->kind != CVM_OBJ_TUPLE) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'tuple' object");
        return CVM_UNBOUND;
    }
    CvmTuple *t = (CvmTuple *)cvm_as_obj(selfv);
    CvmValue key = args[1];
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
        CvmSlice *sl = (CvmSlice *)cvm_as_obj(key);
        return cvm_tuple_slice(vm, t, sl->start, sl->stop, sl->step);
    }
    int64_t idx = 0;
    if (!cvm_val_as_i64(key, &idx)) {
        cvm_set_exception(vm, "TypeError", "tuple indices must be integers or slices");
        return CVM_UNBOUND;
    }
    int64_t n = (int64_t)t->hdr.aux;
    if (idx < 0) idx += n;
    if (idx < 0 || idx >= n) {
        cvm_set_exception(vm, "IndexError", "tuple index out of range");
        return CVM_UNBOUND;
    }
    CvmValue item = t->items[idx];
    cvm_incref(item);
    return item;
}

static CvmList *unwrap_list_val(CvmValue v) {
    if (!cvm_is_obj(v)) return NULL;
    CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_LIST) return (CvmList *)h;
    if (h->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)h)->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_LIST) return (CvmList *)cvm_as_obj(bv);
    }
    return NULL;
}

static CvmTuple *unwrap_tuple_val(CvmValue v) {
    if (!cvm_is_obj(v)) return NULL;
    CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_TUPLE) return (CvmTuple *)h;
    if (h->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)h)->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_TUPLE) return (CvmTuple *)cvm_as_obj(bv);
    }
    return NULL;
}

static CvmValue list_m_add(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "list.__add__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmList *a = unwrap_list_val(args[0]);
    CvmList *b = unwrap_list_val(args[1]);
    if (a == NULL || b == NULL) return CVM_NOT_IMPL;
    CvmList *res = cvm_list_new(vm, a->len + b->len);
    for (uint32_t i = 0; i < a->len; i++) cvm_list_append(vm, res, a->items[i]);
    for (uint32_t i = 0; i < b->len; i++) cvm_list_append(vm, res, b->items[i]);
    return cvm_from_obj(res);
}

static CvmValue seq_repeat_common(CvmVM *vm, CvmValue selfv, CvmValue n_v, bool is_list) {
    int64_t n = 0;
    if (!cvm_val_as_i64(n_v, &n)) return CVM_NOT_IMPL;
    if (is_list) {
        CvmList *a = unwrap_list_val(selfv);
        if (a == NULL) return CVM_NOT_IMPL;
        CvmList *res = cvm_list_new(vm, 4);
        if (n > 0) {
            for (int64_t r = 0; r < n; r++) {
                for (uint32_t i = 0; i < a->len; i++) cvm_list_append(vm, res, a->items[i]);
            }
        }
        return cvm_from_obj(res);
    }
    CvmTuple *t = unwrap_tuple_val(selfv);
    if (t == NULL) return CVM_NOT_IMPL;
    uint32_t len = t->hdr.aux;
    if (n <= 0 || len == 0) return cvm_from_obj(cvm_tuple_new(vm, 0));
    CvmTuple *res = cvm_tuple_new(vm, (uint16_t)(len * (uint32_t)n));
    uint32_t pos = 0;
    for (int64_t r = 0; r < n; r++) {
        for (uint32_t i = 0; i < len; i++) {
            cvm_incref(t->items[i]);
            res->items[pos++] = t->items[i];
        }
    }
    return cvm_from_obj(res);
}

static CvmValue list_m_mul(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "list.__mul__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    {
        int64_t dummy = 0;
        if (unwrap_list_val(args[0]) == NULL && cvm_val_as_i64(args[0], &dummy)) {
            return seq_repeat_common(vm, args[1], args[0], true);
        }
    }
    return seq_repeat_common(vm, args[0], args[1], true);
}

static CvmValue tuple_m_add(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "tuple.__add__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmTuple *a = unwrap_tuple_val(args[0]);
    CvmTuple *b = unwrap_tuple_val(args[1]);
    if (a == NULL || b == NULL) return CVM_NOT_IMPL;
    CvmTuple *res = cvm_tuple_new(vm, (uint16_t)(a->hdr.aux + b->hdr.aux));
    uint32_t pos = 0;
    for (uint32_t i = 0; i < a->hdr.aux; i++) { cvm_incref(a->items[i]); res->items[pos++] = a->items[i]; }
    for (uint32_t i = 0; i < b->hdr.aux; i++) { cvm_incref(b->items[i]); res->items[pos++] = b->items[i]; }
    return cvm_from_obj(res);
}

static CvmValue tuple_m_mul(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "tuple.__mul__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    if (unwrap_tuple_val(args[0]) == NULL) {
        return seq_repeat_common(vm, args[1], args[0], false);
    }
    return seq_repeat_common(vm, args[0], args[1], false);
}

static CvmValue list_m_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) return CVM_NOT_IMPL;
    CvmList *a = unwrap_list_val(args[0]);
    CvmList *b = unwrap_list_val(args[1]);
    if (a == NULL || b == NULL) return CVM_NOT_IMPL;
    if (a->len != b->len) return CVM_FALSE;
    for (uint32_t i = 0; i < a->len; i++) {
        if (!cvm_val_equal_vm(vm, a->items[i], b->items[i])) {
            if (vm->exc_pending) return CVM_UNBOUND;
            return CVM_FALSE;
        }
        if (vm->exc_pending) return CVM_UNBOUND;
    }
    return CVM_TRUE;
}

static CvmValue list_m_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    CvmValue r = list_m_eq(vm, args, argc, kwargs);
    if (r == CVM_NOT_IMPL || r == CVM_UNBOUND) return r;
    return cvm_from_bool(r == CVM_FALSE);
}

static CvmValue tuple_m_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) return CVM_NOT_IMPL;
    CvmTuple *a = unwrap_tuple_val(args[0]);
    CvmTuple *b = unwrap_tuple_val(args[1]);
    if (a == NULL || b == NULL) return CVM_NOT_IMPL;
    if (a->hdr.aux != b->hdr.aux) return CVM_FALSE;
    for (uint32_t i = 0; i < a->hdr.aux; i++) {
        if (!cvm_val_equal_vm(vm, a->items[i], b->items[i])) {
            if (vm->exc_pending) return CVM_UNBOUND;
            return CVM_FALSE;
        }
        if (vm->exc_pending) return CVM_UNBOUND;
    }
    return CVM_TRUE;
}

static CvmValue tuple_m_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    CvmValue r = tuple_m_eq(vm, args, argc, kwargs);
    if (r == CVM_NOT_IMPL || r == CVM_UNBOUND) return r;
    return cvm_from_bool(r == CVM_FALSE);
}

enum CvmSeqOrdOp { CVM_SEQ_LT, CVM_SEQ_LE, CVM_SEQ_GT, CVM_SEQ_GE };

static CvmValue seq_m_ord_items(CvmVM *vm, const CvmValue *a_items, uint32_t na,
                                const CvmValue *b_items, uint32_t nb, int op, bool *handled) {
    *handled = false;
    uint32_t minl = na < nb ? na : nb;
    for (uint32_t i = 0; i < minl; i++) {
        bool err = false;
        int c = seq_val_cmp(vm, a_items[i], b_items[i], &err);
        if (err) return CVM_UNBOUND;
        if (c != 0) {
            *handled = true;
            switch (op) {
            case CVM_SEQ_LT: return cvm_from_bool(c < 0);
            case CVM_SEQ_LE: return cvm_from_bool(c < 0);
            case CVM_SEQ_GT: return cvm_from_bool(c > 0);
            default: return cvm_from_bool(c > 0);
            }
        }
    }
    *handled = true;
    int c = (na > nb) - (na < nb);
    switch (op) {
    case CVM_SEQ_LT: return cvm_from_bool(c < 0);
    case CVM_SEQ_LE: return cvm_from_bool(c <= 0);
    case CVM_SEQ_GT: return cvm_from_bool(c > 0);
    default: return cvm_from_bool(c >= 0);
    }
}

static CvmValue list_m_ord(CvmVM *vm, const CvmValue *args, uint32_t argc, int op) {
    if (argc != 2) return CVM_NOT_IMPL;
    CvmList *a = unwrap_list_val(args[0]);
    CvmList *b = unwrap_list_val(args[1]);
    if (a == NULL || b == NULL) return CVM_NOT_IMPL;
    bool handled = false;
    return seq_m_ord_items(vm, a->items, a->len, b->items, b->len, op, &handled);
}

static CvmValue list_m_lt(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return list_m_ord(vm, a, n, CVM_SEQ_LT); }
static CvmValue list_m_le(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return list_m_ord(vm, a, n, CVM_SEQ_LE); }
static CvmValue list_m_gt(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return list_m_ord(vm, a, n, CVM_SEQ_GT); }
static CvmValue list_m_ge(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return list_m_ord(vm, a, n, CVM_SEQ_GE); }

static CvmValue tuple_m_ord(CvmVM *vm, const CvmValue *args, uint32_t argc, int op) {
    if (argc != 2) return CVM_NOT_IMPL;
    CvmTuple *a = unwrap_tuple_val(args[0]);
    CvmTuple *b = unwrap_tuple_val(args[1]);
    if (a == NULL || b == NULL) return CVM_NOT_IMPL;
    bool handled = false;
    return seq_m_ord_items(vm, a->items, a->hdr.aux, b->items, b->hdr.aux, op, &handled);
}

static CvmValue tuple_m_lt(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return tuple_m_ord(vm, a, n, CVM_SEQ_LT); }
static CvmValue tuple_m_le(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return tuple_m_ord(vm, a, n, CVM_SEQ_LE); }
static CvmValue tuple_m_gt(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return tuple_m_ord(vm, a, n, CVM_SEQ_GT); }
static CvmValue tuple_m_ge(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return tuple_m_ord(vm, a, n, CVM_SEQ_GE); }

static CvmValue list_m_append(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmList *lst = expect_list_self(vm, args, argc);
    if (!lst || argc != 2) {
        if (lst) cvm_set_exception(vm, "TypeError", "list.append() takes exactly one argument");
        return CVM_UNBOUND;
    }
    cvm_list_append(vm, lst, args[1]);
    return CVM_NONE;
}

static CvmValue list_m_extend(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmList *lst = expect_list_self(vm, args, argc);
    if (!lst || argc != 2) {
        if (lst) cvm_set_exception(vm, "TypeError", "list.extend() takes exactly one argument");
        return CVM_UNBOUND;
    }
    if (!cvm_list_extend_iter(vm, lst, args[1])) return CVM_UNBOUND;
    return CVM_NONE;
}

static CvmValue list_m_pop(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmList *lst = expect_list_self(vm, args, argc);
    if (!lst) return CVM_UNBOUND;
    if (lst->len == 0) {
        cvm_set_exception(vm, "IndexError", "pop from empty list");
        return CVM_UNBOUND;
    }
    int64_t idx = (int64_t)lst->len - 1;
    if (argc >= 2) {
        if (!cvm_val_as_i64(args[1], &idx)) {
            cvm_set_exception(vm, "TypeError", "pop index must be an integer");
            return CVM_UNBOUND;
        }
        if (idx < 0) idx += (int64_t)lst->len;
        if (idx < 0 || idx >= (int64_t)lst->len) {
            cvm_set_exception(vm, "IndexError", "pop index out of range");
            return CVM_UNBOUND;
        }
    }
    CvmValue out = lst->items[idx]; /* steals ref */
    for (uint32_t i = (uint32_t)idx; i + 1 < lst->len; i++) {
        lst->items[i] = lst->items[i + 1];
    }
    lst->len--;
    return out;
}

static CvmValue list_m_insert(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmList *lst = expect_list_self(vm, args, argc);
    if (!lst || argc != 3) {
        if (lst) cvm_set_exception(vm, "TypeError", "list.insert() takes exactly 2 arguments");
        return CVM_UNBOUND;
    }
    int64_t idx = 0;
    if (!cvm_val_as_i64(args[1], &idx)) {
        cvm_set_exception(vm, "TypeError", "insert index must be an integer");
        return CVM_UNBOUND;
    }
    if (idx < 0) {
        idx += (int64_t)lst->len;
        if (idx < 0) idx = 0;
    }
    if (idx > (int64_t)lst->len) idx = (int64_t)lst->len;

    if (lst->len == lst->cap) {
        cvm_list_grow(vm, lst, lst->len + 1U);
    }
    for (uint32_t i = lst->len; i > (uint32_t)idx; i--) {
        lst->items[i] = lst->items[i - 1];
    }
    cvm_incref(args[2]);
    lst->items[idx] = args[2];
    lst->len++;
    return CVM_NONE;
}

static CvmValue list_m_remove(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmList *lst = expect_list_self(vm, args, argc);
    if (!lst || argc != 2) return CVM_UNBOUND;
    for (uint32_t i = 0; i < lst->len; i++) {
        if (cvm_val_equal_vm(vm, lst->items[i], args[1])) {
            CvmValue old = lst->items[i];
            for (uint32_t j = i; j + 1 < lst->len; j++) {
                lst->items[j] = lst->items[j + 1];
            }
            lst->len--;
            cvm_decref(vm, old);
            return CVM_NONE;
        }
    }
    cvm_set_exception(vm, "ValueError", "list.remove(x): x not in list");
    return CVM_UNBOUND;
}

static CvmValue list_m_index(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmList *lst = expect_list_self(vm, args, argc);
    if (!lst || argc < 2) return CVM_UNBOUND;
    int64_t start = 0, end = (int64_t)lst->len;
    if (argc >= 3 && cvm_val_as_i64(args[2], &start)) {
        if (start < 0) start += (int64_t)lst->len;
        if (start < 0) start = 0;
        if (start > (int64_t)lst->len) start = (int64_t)lst->len;
    }
    if (argc >= 4 && cvm_val_as_i64(args[3], &end)) {
        if (end < 0) end += (int64_t)lst->len;
        if (end < 0) end = 0;
        if (end > (int64_t)lst->len) end = (int64_t)lst->len;
    }
    for (int64_t i = start; i < end; i++) {
        if (cvm_val_equal_vm(vm, lst->items[i], args[1])) {
            return cvm_from_smi(i);
        }
    }
    cvm_set_exception(vm, "ValueError", "x is not in list");
    return CVM_UNBOUND;
}

static CvmValue list_m_count(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmList *lst = expect_list_self(vm, args, argc);
    if (!lst || argc != 2) return CVM_UNBOUND;
    int64_t cnt = 0;
    for (uint32_t i = 0; i < lst->len; i++) {
        if (cvm_val_equal_vm(vm, lst->items[i], args[1])) cnt++;
    }
    return cvm_from_smi(cnt);
}

static CvmValue list_m_clear(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmList *lst = expect_list_self(vm, args, argc);
    if (!lst) return CVM_UNBOUND;
    cvm_list_clear(vm, lst);
    return CVM_NONE;
}

static CvmValue list_m_copy(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmList *lst = expect_list_self(vm, args, argc);
    if (!lst) return CVM_UNBOUND;
    CvmList *cp = cvm_list_new(vm, lst->len);
    for (uint32_t i = 0; i < lst->len; i++) {
        cvm_incref(lst->items[i]);
        cp->items[cp->len++] = lst->items[i];
    }
    return cvm_from_obj(cp);
}

static CvmValue list_m_reverse(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmList *lst = expect_list_self(vm, args, argc);
    if (!lst) return CVM_UNBOUND;
    for (uint32_t i = 0; i < lst->len / 2; i++) {
        CvmValue t = lst->items[i];
        lst->items[i] = lst->items[lst->len - 1 - i];
        lst->items[lst->len - 1 - i] = t;
    }
    return CVM_NONE;
}

static CvmValue list_m_sort(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    CvmList *lst = expect_list_self(vm, args, argc);
    if (!lst) return CVM_UNBOUND;
    CvmValue key_fn = CVM_NONE;
    bool reverse = false;
    if (kwargs != NULL) {
        CvmValue k_key = cvm_string_new(vm, "key", 3);
        CvmValue k_rev = cvm_string_new(vm, "reverse", 7);
        CvmValue kv = CVM_NONE, rv = CVM_FALSE;
        if (cvm_dict_get(kwargs, k_key, &kv)) key_fn = kv;
        if (cvm_dict_get(kwargs, k_rev, &rv)) reverse = cvm_val_truthy(rv);
        cvm_decref(vm, k_key);
        cvm_decref(vm, k_rev);
    }
    uint32_t n = lst->len;
    if (n <= 1) return CVM_NONE;

    SortEntry *arr = (SortEntry *)malloc((size_t)n * sizeof(SortEntry));
    SortEntry *tmp = (SortEntry *)malloc((size_t)n * sizeof(SortEntry));
    if (!arr || !tmp) abort();

    bool has_key = (key_fn != CVM_NONE);
    uint32_t computed = 0;
    for (uint32_t i = 0; i < n; i++) {
        arr[i].val = lst->items[i];
        if (has_key) {
            CvmValue kv = cvm_call_value(vm, key_fn, &lst->items[i], 1, NULL);
            if (kv == CVM_UNBOUND && vm->exc_pending) {
                for (uint32_t j = 0; j < computed; j++) cvm_decref(vm, arr[j].key);
                free(arr);
                free(tmp);
                return CVM_UNBOUND;
            }
            arr[i].key = kv;
            computed++;
        } else {
            arr[i].key = lst->items[i];
        }
    }

    bool ok = merge_sort_rec(vm, arr, tmp, 0, n, reverse);
    if (ok) {
        for (uint32_t i = 0; i < n; i++) {
            lst->items[i] = arr[i].val;
        }
    }
    if (has_key) {
        for (uint32_t i = 0; i < n; i++) {
            cvm_decref(vm, arr[i].key);
        }
    }
    free(arr);
    free(tmp);
    return ok ? CVM_NONE : CVM_UNBOUND;
}

/* --- Tuple Operations & Methods --- */

CvmValue cvm_tuple_concat(CvmVM *vm, CvmTuple *a, CvmTuple *b) {
    uint16_t la = a->hdr.aux, lb = b->hdr.aux;
    CvmTuple *res = cvm_tuple_new(vm, (uint16_t)(la + lb));
    for (uint16_t i = 0; i < la; i++) {
        cvm_incref(a->items[i]);
        res->items[i] = a->items[i];
    }
    for (uint16_t i = 0; i < lb; i++) {
        cvm_incref(b->items[i]);
        res->items[la + i] = b->items[i];
    }
    cvm_tuple_finalize_gc(vm, res);
    return cvm_from_obj(res);
}

CvmValue cvm_tuple_repeat(CvmVM *vm, CvmTuple *a, int64_t n) {
    if (n <= 0 || a->hdr.aux == 0) {
        return cvm_from_obj(cvm_tuple_new(vm, 0));
    }
    uint16_t la = a->hdr.aux;
    uint16_t total = (uint16_t)((int64_t)la * n);
    CvmTuple *res = cvm_tuple_new(vm, total);
    uint16_t pos = 0;
    for (int64_t r = 0; r < n; r++) {
        for (uint16_t i = 0; i < la; i++) {
            cvm_incref(a->items[i]);
            res->items[pos++] = a->items[i];
        }
    }
    cvm_tuple_finalize_gc(vm, res);
    return cvm_from_obj(res);
}

CvmValue cvm_tuple_slice(CvmVM *vm, CvmTuple *a, CvmValue start_v, CvmValue stop_v, CvmValue step_v) {
    int64_t start = 0, stop = 0, step = 1, slicelen = 0;
    if (!cvm_normalize_slice(vm, start_v, stop_v, step_v, (int64_t)a->hdr.aux, &start, &stop, &step, &slicelen)) {
        return CVM_UNBOUND;
    }
    CvmTuple *res = cvm_tuple_new(vm, (uint16_t)slicelen);
    for (int64_t i = 0, cur = start; i < slicelen; i++, cur += step) {
        CvmValue item = a->items[cur];
        cvm_incref(item);
        res->items[i] = item;
    }
    cvm_tuple_finalize_gc(vm, res);
    return cvm_from_obj(res);
}

/* Fast lexicographical tuple compare with SMI/string/nested-tuple fast path. */
int cvm_tuple_richcmp(CvmVM *vm, const CvmTuple *a, const CvmTuple *b, bool *err) {
    uint16_t la = a->hdr.aux, lb = b->hdr.aux;
    uint16_t minl = la < lb ? la : lb;
    for (uint16_t i = 0; i < minl; i++) {
        CvmValue xa = a->items[i];
        CvmValue xb = b->items[i];
        if (xa == xb) {
            if (!cvm_is_obj(xa) || cvm_as_obj(xa)->kind == CVM_OBJ_STRING) {
                continue;
            }
            uint8_t k = cvm_as_obj(xa)->kind;
            if (k != CVM_OBJ_FLOAT && k != CVM_OBJ_INSTANCE && k != CVM_OBJ_GO_PROXY) {
                continue;
            }
        }
        if (CVM_LIKELY(cvm_is_smi(xa) && cvm_is_smi(xb))) {
            int64_t ia = cvm_as_smi(xa), ib = cvm_as_smi(xb);
            return (ia > ib) - (ia < ib);
        }
        bool sa = cvm_is_sstr(xa) || (cvm_is_obj(xa) && cvm_as_obj(xa)->kind == CVM_OBJ_STRING);
        bool sb = cvm_is_sstr(xb) || (cvm_is_obj(xb) && cvm_as_obj(xb)->kind == CVM_OBJ_STRING);
        if (sa && sb) {
            int c = cvm_str_cmp(xa, xb);
            if (c != 0) return c;
            continue;
        }
        if (cvm_is_obj(xa) && cvm_is_obj(xb) &&
            cvm_as_obj(xa)->kind == CVM_OBJ_TUPLE && cvm_as_obj(xb)->kind == CVM_OBJ_TUPLE) {
            int c = cvm_tuple_richcmp(vm, (const CvmTuple *)cvm_as_obj(xa),
                                      (const CvmTuple *)cvm_as_obj(xb), err);
            if (*err) return 0;
            if (c != 0) return c;
            continue;
        }
        if (cvm_val_equal_vm(vm, xa, xb)) continue;
        return seq_val_cmp(vm, xa, xb, err);
    }
    return (la > lb) - (la < lb);
}

uint32_t cvm_tuple_hash(const CvmTuple *t) {
    uint32_t acc = 0x345678U;
    uint32_t mult = 1000003U;
    uint16_t n = t->hdr.aux;
    for (uint16_t i = 0; i < n; i++) {
        uint32_t eh = cvm_val_hash(t->items[i]);
        acc = (acc ^ eh) * mult;
        mult += 82520U + (uint32_t)n + (uint32_t)n;
    }
    return acc + 97531U;
}

/* VM-aware tuple hash: elements hash through cvm_val_hash_vm so
 * Python-level __hash__ on elements (and nested tuples) is honored,
 * matching CPython's requirement that equal tuples hash equal. */
uint32_t cvm_tuple_hash_vm(CvmVM *vm, const CvmTuple *t) {
    uint32_t acc = 0x345678U;
    uint32_t mult = 1000003U;
    uint16_t n = t->hdr.aux;
    for (uint16_t i = 0; i < n; i++) {
        uint32_t eh = cvm_val_hash_vm(vm, t->items[i]);
        acc = (acc ^ eh) * mult;
        mult += 82520U + (uint32_t)n + (uint32_t)n;
    }
    return acc + 97531U;
}

static CvmValue tuple_m_index(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc < 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TUPLE) {
        cvm_set_exception(vm, "TypeError", "tuple.index() requires a tuple and value");
        return CVM_UNBOUND;
    }
    const CvmTuple *t = (const CvmTuple *)cvm_as_obj(args[0]);
    int64_t n = (int64_t)t->hdr.aux;
    int64_t start = 0, end = n;
    if (argc >= 3 && cvm_val_as_i64(args[2], &start)) {
        if (start < 0) start += n;
        if (start < 0) start = 0;
        if (start > n) start = n;
    }
    if (argc >= 4 && cvm_val_as_i64(args[3], &end)) {
        if (end < 0) end += n;
        if (end < 0) end = 0;
        if (end > n) end = n;
    }
    for (int64_t i = start; i < end; i++) {
        if (cvm_val_equal_vm(vm, t->items[i], args[1])) return cvm_from_smi(i);
    }
    cvm_set_exception(vm, "ValueError", "tuple.index(x): x not in tuple");
    return CVM_UNBOUND;
}

static CvmValue tuple_m_count(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TUPLE) {
        cvm_set_exception(vm, "TypeError", "tuple.count() takes exactly one argument");
        return CVM_UNBOUND;
    }
    const CvmTuple *t = (const CvmTuple *)cvm_as_obj(args[0]);
    int64_t cnt = 0;
    for (uint16_t i = 0; i < t->hdr.aux; i++) {
        if (cvm_val_equal_vm(vm, t->items[i], args[1])) cnt++;
    }
    return cvm_from_smi(cnt);
}

/* --- Set & FrozenSet (compact key-only open-addressing table) --- */

static uint32_t set_next_pow2(uint32_t n) {
    uint32_t p = 8;
    while (p < n) p <<= 1;
    return p;
}

CvmSet *cvm_set_new(CvmVM *vm, uint32_t cap, bool is_frozen) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmSet);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmSet *s = (CvmSet *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&s->hdr, is_frozen ? CVM_OBJ_FROZENSET : CVM_OBJ_SET, 0, cls, 0);
    s->vm = vm;
    s->count = 0;
    s->used = 0;
    s->hash = 0;
    s->cap = (cap > 0) ? set_next_pow2((cap * 3U) / 2U + 1U) : 8U;
    s->entries = (CvmSetEntry *)calloc(s->cap, sizeof(CvmSetEntry));
    if (!s->entries) abort();
    cvm_gc_track(vm, &s->hdr);
    return s;
}

static void set_resize(CvmSet *s, uint32_t new_cap) {
    CvmSetEntry *ne = (CvmSetEntry *)calloc(new_cap, sizeof(CvmSetEntry));
    if (!ne) abort();
    uint32_t mask = new_cap - 1U;
    for (uint32_t i = 0; i < s->cap; i++) {
        if (s->entries[i].state == 1) {
            uint32_t idx = s->entries[i].hash & mask;
            while (ne[idx].state == 1) idx = (idx + 1U) & mask;
            ne[idx] = s->entries[i];
        }
    }
    free(s->entries);
    s->entries = ne;
    s->cap = new_cap;
    s->used = s->count;
}

static bool is_unhashable(CvmValue key) {
    if (!cvm_is_obj(key)) return false;
    uint8_t k = cvm_as_obj(key)->kind;
    return k == CVM_OBJ_LIST || k == CVM_OBJ_DICT || k == CVM_OBJ_SET || k == CVM_OBJ_DICT_VIEW;
}

bool cvm_set_add(CvmVM *vm, CvmSet *s, CvmValue key) {
    if (is_unhashable(key)) {
        cvm_set_exception(vm, "TypeError", "unhashable type");
        return false;
    }
    if ((s->used + 1U) * 3U >= s->cap * 2U) {
        set_resize(s, s->cap * 2U);
    }
    uint32_t h = cvm_val_hash_vm(vm, key);
    uint32_t mask = s->cap - 1U;
    uint32_t idx = h & mask;
    int64_t first_tomb = -1;
    for (;;) {
        CvmSetEntry *e = &s->entries[idx];
        if (e->state == 0) {
            uint32_t dst = (first_tomb >= 0) ? (uint32_t)first_tomb : idx;
            CvmSetEntry *slot = &s->entries[dst];
            if (slot->state == 0) s->used++;
            slot->hash = h;
            slot->state = 1;
            cvm_incref(key);
            slot->key = key;
            s->count++;
            return true;
        }
        if (e->state == 2 && first_tomb < 0) {
            first_tomb = (int64_t)idx;
        } else if (e->state == 1 && e->hash == h && cvm_val_equal_vm(vm, e->key, key)) {
            return true;
        }
        idx = (idx + 1U) & mask;
    }
}

bool cvm_set_contains(const CvmSet *s, CvmValue key) {
    if (s == NULL || s->count == 0) return false;
    uint32_t h = cvm_val_hash_vm(s->vm, key);
    uint32_t mask = s->cap - 1U;
    uint32_t idx = h & mask;
    for (;;) {
        const CvmSetEntry *e = &s->entries[idx];
        if (e->state == 0) return false;
        if (e->state == 1 && e->hash == h && cvm_val_equal_vm(s->vm, e->key, key)) return true;
        idx = (idx + 1U) & mask;
    }
}

bool cvm_set_discard(CvmVM *vm, CvmSet *s, CvmValue key) {
    if (s == NULL || s->count == 0) return false;
    uint32_t h = cvm_val_hash_vm(vm, key);
    uint32_t mask = s->cap - 1U;
    uint32_t idx = h & mask;
    for (;;) {
        CvmSetEntry *e = &s->entries[idx];
        if (e->state == 0) return false;
        if (e->state == 1 && e->hash == h && cvm_val_equal_vm(vm, e->key, key)) {
            CvmValue ok = e->key;
            e->state = 2;
            e->key = CVM_NONE;
            s->count--;
            cvm_decref(vm, ok);
            return true;
        }
        idx = (idx + 1U) & mask;
    }
}

void cvm_set_clear(CvmVM *vm, CvmSet *s) {
    for (uint32_t i = 0; i < s->cap; i++) {
        if (s->entries[i].state == 1) {
            CvmValue ok = s->entries[i].key;
            s->entries[i].state = 0;
            s->entries[i].key = CVM_NONE;
            cvm_decref(vm, ok);
        } else {
            s->entries[i].state = 0;
        }
    }
    s->count = 0;
    s->used = 0;
}

bool cvm_set_issubset(const CvmSet *a, const CvmSet *b) {
    if (a->count > b->count) return false;
    for (uint32_t i = 0; i < a->cap; i++) {
        if (a->entries[i].state == 1 && !cvm_set_contains(b, a->entries[i].key)) {
            return false;
        }
    }
    return true;
}

bool cvm_set_equal(const CvmSet *a, const CvmSet *b) {
    if (a == b) return true;
    if (a->count != b->count) return false;
    return cvm_set_issubset(a, b);
}

uint32_t cvm_frozenset_hash(CvmSet *s) {
    if (s->hash != 0) return s->hash;
    uint32_t h = 1927868237U ^ ((s->count + 1U) * 204731U);
    for (uint32_t i = 0; i < s->cap; i++) {
        if (s->entries[i].state == 1) {
            uint32_t eh = s->entries[i].hash;
            h ^= ((eh ^ 89869747U) ^ (eh << 16)) * 3644798167U;
        }
    }
    h = h * 69069U + 907133923U;
    if (h == 0) h = 1;
    s->hash = h;
    return h;
}

void cvm_set_dealloc(CvmVM *vm, CvmSet *s) {
    CvmSetEntry *entries = s->entries;
    uint32_t cap = s->cap;
    s->entries = NULL;
    s->cap = 0;
    s->count = 0;
    s->used = 0;
    for (uint32_t i = 0; i < cap; i++) {
        if (entries[i].state == 1) {
            cvm_decref(vm, entries[i].key);
        }
    }
    free(entries);
}

/* Set & FrozenSet methods */

static CvmSet *expect_set_any(CvmVM *vm, const CvmValue *args, uint32_t argc, bool mut_only) {
    if (argc < 1 || !cvm_is_obj(args[0])) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'set' object");
        return NULL;
    }
    uint8_t k = cvm_as_obj(args[0])->kind;
    if (mut_only ? (k != CVM_OBJ_SET) : (k != CVM_OBJ_SET && k != CVM_OBJ_FROZENSET)) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'set' object");
        return NULL;
    }
    return (CvmSet *)cvm_as_obj(args[0]);
}

static bool set_update_from_iter(CvmVM *vm, CvmSet *dst, CvmValue other) {
    if (cvm_is_obj(other)) {
        uint8_t k = cvm_as_obj(other)->kind;
        if (k == CVM_OBJ_SET || k == CVM_OBJ_FROZENSET) {
            const CvmSet *os = (const CvmSet *)cvm_as_obj(other);
            for (uint32_t i = 0; i < os->cap; i++) {
                if (os->entries[i].state == 1) {
                    if (!cvm_set_add(vm, dst, os->entries[i].key)) return false;
                }
            }
            return true;
        }
    }
    CvmValue it = cvm_get_iter(vm, other);
    if (it == CVM_UNBOUND) return false;
    for (;;) {
        bool ex = false;
        CvmValue item = cvm_iter_next(vm, it, &ex);
        if (ex) break;
        if (item == CVM_UNBOUND) {
            cvm_decref(vm, it);
            return false;
        }
        bool ok = cvm_set_add(vm, dst, item);
        cvm_decref(vm, item);
        if (!ok) {
            cvm_decref(vm, it);
            return false;
        }
    }
    cvm_decref(vm, it);
    return true;
}

static CvmValue set_m_add(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, true);
    if (!s || argc != 2) return CVM_UNBOUND;
    return cvm_set_add(vm, s, args[1]) ? CVM_NONE : CVM_UNBOUND;
}

static CvmValue set_m_discard(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, true);
    if (!s || argc != 2) return CVM_UNBOUND;
    cvm_set_discard(vm, s, args[1]);
    return CVM_NONE;
}

static CvmValue set_m_remove(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, true);
    if (!s || argc != 2) return CVM_UNBOUND;
    if (!cvm_set_discard(vm, s, args[1])) {
        cvm_set_exception(vm, "KeyError", "key not found in set");
        return CVM_UNBOUND;
    }
    return CVM_NONE;
}

static CvmValue set_m_pop(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, true);
    if (!s) return CVM_UNBOUND;
    for (uint32_t i = 0; i < s->cap; i++) {
        if (s->entries[i].state == 1) {
            CvmValue k = s->entries[i].key;
            s->entries[i].state = 2;
            s->entries[i].key = CVM_NONE;
            s->count--;
            return k; /* steals ref */
        }
    }
    cvm_set_exception(vm, "KeyError", "pop from an empty set");
    return CVM_UNBOUND;
}

static CvmValue set_m_clear(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, true);
    if (!s) return CVM_UNBOUND;
    cvm_set_clear(vm, s);
    return CVM_NONE;
}

static CvmValue set_m_copy(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, false);
    if (!s) return CVM_UNBOUND;
    bool frozen = (s->hdr.kind == CVM_OBJ_FROZENSET);
    CvmSet *cp = cvm_set_new(vm, s->count, frozen);
    for (uint32_t i = 0; i < s->cap; i++) {
        if (s->entries[i].state == 1) cvm_set_add(vm, cp, s->entries[i].key);
    }
    return cvm_from_obj(cp);
}

static CvmValue set_m_update(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, true);
    if (!s) return CVM_UNBOUND;
    for (uint32_t i = 1; i < argc; i++) {
        if (!set_update_from_iter(vm, s, args[i])) return CVM_UNBOUND;
    }
    return CVM_NONE;
}

static CvmValue set_m_union(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, false);
    if (!s) return CVM_UNBOUND;
    bool frozen = (s->hdr.kind == CVM_OBJ_FROZENSET);
    CvmSet *res = cvm_set_new(vm, s->count, frozen);
    for (uint32_t i = 0; i < s->cap; i++) {
        if (s->entries[i].state == 1) cvm_set_add(vm, res, s->entries[i].key);
    }
    for (uint32_t i = 1; i < argc; i++) {
        if (!set_update_from_iter(vm, res, args[i])) {
            cvm_decref(vm, cvm_from_obj(res));
            return CVM_UNBOUND;
        }
    }
    return cvm_from_obj(res);
}

static CvmSet *materialize_set(CvmVM *vm, CvmValue v, bool *owned) {
    if (cvm_is_obj(v)) {
        uint8_t k = cvm_as_obj(v)->kind;
        if (k == CVM_OBJ_SET || k == CVM_OBJ_FROZENSET) {
            *owned = false;
            return (CvmSet *)cvm_as_obj(v);
        }
    }
    CvmSet *tmp = cvm_set_new(vm, 8, false);
    if (!set_update_from_iter(vm, tmp, v)) {
        cvm_decref(vm, cvm_from_obj(tmp));
        return NULL;
    }
    *owned = true;
    return tmp;
}

static CvmValue set_m_intersection(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, false);
    if (!s) return CVM_UNBOUND;
    bool frozen = (s->hdr.kind == CVM_OBJ_FROZENSET);
    CvmSet *res = cvm_set_new(vm, s->count, frozen);
    for (uint32_t i = 0; i < s->cap; i++) {
        if (s->entries[i].state == 1) cvm_set_add(vm, res, s->entries[i].key);
    }
    for (uint32_t a = 1; a < argc; a++) {
        bool owned = false;
        CvmSet *other = materialize_set(vm, args[a], &owned);
        if (!other) {
            cvm_decref(vm, cvm_from_obj(res));
            return CVM_UNBOUND;
        }
        CvmSet *next = cvm_set_new(vm, res->count, frozen);
        for (uint32_t i = 0; i < res->cap; i++) {
            if (res->entries[i].state == 1 && cvm_set_contains(other, res->entries[i].key)) {
                cvm_set_add(vm, next, res->entries[i].key);
            }
        }
        if (owned) cvm_decref(vm, cvm_from_obj(other));
        cvm_decref(vm, cvm_from_obj(res));
        res = next;
    }
    return cvm_from_obj(res);
}

static CvmValue set_m_difference(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, false);
    if (!s) return CVM_UNBOUND;
    bool frozen = (s->hdr.kind == CVM_OBJ_FROZENSET);
    CvmSet *res = cvm_set_new(vm, s->count, frozen);
    for (uint32_t i = 0; i < s->cap; i++) {
        if (s->entries[i].state == 1) cvm_set_add(vm, res, s->entries[i].key);
    }
    for (uint32_t a = 1; a < argc; a++) {
        bool owned = false;
        CvmSet *other = materialize_set(vm, args[a], &owned);
        if (!other) {
            cvm_decref(vm, cvm_from_obj(res));
            return CVM_UNBOUND;
        }
        for (uint32_t i = 0; i < other->cap; i++) {
            if (other->entries[i].state == 1) {
                cvm_set_discard(vm, res, other->entries[i].key);
            }
        }
        if (owned) cvm_decref(vm, cvm_from_obj(other));
    }
    return cvm_from_obj(res);
}

static CvmValue set_m_symdiff(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, false);
    if (!s || argc != 2) return CVM_UNBOUND;
    bool owned = false;
    CvmSet *other = materialize_set(vm, args[1], &owned);
    if (!other) return CVM_UNBOUND;
    bool frozen = (s->hdr.kind == CVM_OBJ_FROZENSET);
    CvmSet *res = cvm_set_new(vm, s->count + other->count, frozen);
    for (uint32_t i = 0; i < s->cap; i++) {
        if (s->entries[i].state == 1 && !cvm_set_contains(other, s->entries[i].key)) {
            cvm_set_add(vm, res, s->entries[i].key);
        }
    }
    for (uint32_t i = 0; i < other->cap; i++) {
        if (other->entries[i].state == 1 && !cvm_set_contains(s, other->entries[i].key)) {
            cvm_set_add(vm, res, other->entries[i].key);
        }
    }
    if (owned) cvm_decref(vm, cvm_from_obj(other));
    return cvm_from_obj(res);
}

static CvmValue set_m_issubset(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, false);
    if (!s || argc != 2) return CVM_UNBOUND;
    bool owned = false;
    CvmSet *other = materialize_set(vm, args[1], &owned);
    if (!other) return CVM_UNBOUND;
    bool r = cvm_set_issubset(s, other);
    if (owned) cvm_decref(vm, cvm_from_obj(other));
    return cvm_from_bool(r);
}

static CvmValue set_m_issuperset(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, false);
    if (!s || argc != 2) return CVM_UNBOUND;
    bool owned = false;
    CvmSet *other = materialize_set(vm, args[1], &owned);
    if (!other) return CVM_UNBOUND;
    bool r = cvm_set_issubset(other, s);
    if (owned) cvm_decref(vm, cvm_from_obj(other));
    return cvm_from_bool(r);
}

static CvmValue set_m_isdisjoint(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, false);
    if (!s || argc != 2) return CVM_UNBOUND;
    bool owned = false;
    CvmSet *other = materialize_set(vm, args[1], &owned);
    if (!other) return CVM_UNBOUND;
    bool disj = true;
    for (uint32_t i = 0; i < s->cap; i++) {
        if (s->entries[i].state == 1 && cvm_set_contains(other, s->entries[i].key)) {
            disj = false;
            break;
        }
    }
    if (owned) cvm_decref(vm, cvm_from_obj(other));
    return cvm_from_bool(disj);
}

static CvmValue set_m_difference_update(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, true);
    if (!s) return CVM_UNBOUND;
    for (uint32_t i = 1; i < argc; i++) {
        CvmValue it = cvm_get_iter(vm, args[i]);
        if (it == CVM_UNBOUND) return CVM_UNBOUND;
        for (;;) {
            bool ex = false;
            CvmValue item = cvm_iter_next(vm, it, &ex);
            if (ex) break;
            if (item == CVM_UNBOUND) { cvm_decref(vm, it); return CVM_UNBOUND; }
            cvm_set_discard(vm, s, item);
            cvm_decref(vm, item);
        }
        cvm_decref(vm, it);
    }
    return CVM_NONE;
}

static CvmValue set_m_intersection_update(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, true);
    if (!s) return CVM_UNBOUND;
    for (uint32_t i = 1; i < argc; i++) {
        bool owned = false;
        CvmSet *other = materialize_set(vm, args[i], &owned);
        if (!other) return CVM_UNBOUND;
        CvmList *to_del = cvm_list_new(vm, 8);
        for (uint32_t j = 0; j < s->cap; j++) {
            if (s->entries[j].state == 1 && !cvm_set_contains(other, s->entries[j].key)) {
                cvm_list_append(vm, to_del, s->entries[j].key);
            }
        }
        if (owned) cvm_decref(vm, cvm_from_obj(other));
        for (uint32_t j = 0; j < to_del->len; j++) {
            cvm_set_discard(vm, s, to_del->items[j]);
        }
        cvm_decref(vm, cvm_from_obj(to_del));
    }
    return CVM_NONE;
}

static CvmValue set_m_symdiff_update(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmSet *s = expect_set_any(vm, args, argc, true);
    if (!s || argc != 2) return CVM_UNBOUND;
    bool owned = false;
    CvmSet *other = materialize_set(vm, args[1], &owned);
    if (!other) return CVM_UNBOUND;
    for (uint32_t j = 0; j < other->cap; j++) {
        if (other->entries[j].state == 1) {
            CvmValue k = other->entries[j].key;
            if (cvm_set_contains(s, k)) {
                cvm_set_discard(vm, s, k);
            } else {
                cvm_set_add(vm, s, k);
            }
        }
    }
    if (owned) cvm_decref(vm, cvm_from_obj(other));
    return CVM_NONE;
}

static CvmValue set_m_d_or(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc == 2 && cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_DICT_VIEW) return CVM_NOT_IMPL;
    return set_m_union(vm, args, argc, kw);
}
static CvmValue set_m_d_and(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc == 2 && cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_DICT_VIEW) return CVM_NOT_IMPL;
    return set_m_intersection(vm, args, argc, kw);
}
static CvmValue set_m_d_sub(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc == 2 && cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_DICT_VIEW) return CVM_NOT_IMPL;
    return set_m_difference(vm, args, argc, kw);
}
static CvmValue set_m_d_xor(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc == 2 && cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_DICT_VIEW) return CVM_NOT_IMPL;
    return set_m_symdiff(vm, args, argc, kw);
}
static CvmValue set_m_d_ror(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw; (void)vm;
    return CVM_NOT_IMPL;
}
static CvmValue set_m_d_rand(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw; (void)vm;
    return CVM_NOT_IMPL;
}
static CvmValue set_m_d_rsub(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw; (void)vm;
    return CVM_NOT_IMPL;
}
static CvmValue set_m_d_rxor(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw; (void)vm;
    return CVM_NOT_IMPL;
}

static void reg_type_method(CvmVM *vm, CvmType *t, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, nv, t);
    cvm_dict_set(vm, t->dict, nv, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, nv);
}

void cvm_seq_register_methods(CvmVM *vm) {
    /* list */
    reg_type_method(vm, vm->type_list, "append", list_m_append);
    reg_type_method(vm, vm->type_list, "extend", list_m_extend);
    reg_type_method(vm, vm->type_list, "pop", list_m_pop);
    reg_type_method(vm, vm->type_list, "insert", list_m_insert);
    reg_type_method(vm, vm->type_list, "remove", list_m_remove);
    reg_type_method(vm, vm->type_list, "index", list_m_index);
    reg_type_method(vm, vm->type_list, "count", list_m_count);
    reg_type_method(vm, vm->type_list, "clear", list_m_clear);
    reg_type_method(vm, vm->type_list, "copy", list_m_copy);
    reg_type_method(vm, vm->type_list, "reverse", list_m_reverse);
    reg_type_method(vm, vm->type_list, "sort", list_m_sort);
    reg_type_method(vm, vm->type_list, "__getitem__", list_m_getitem);
    reg_type_method(vm, vm->type_list, "__add__", list_m_add);
    reg_type_method(vm, vm->type_list, "__mul__", list_m_mul);
    reg_type_method(vm, vm->type_list, "__rmul__", list_m_mul);
    reg_type_method(vm, vm->type_list, "__eq__", list_m_eq);
    reg_type_method(vm, vm->type_list, "__ne__", list_m_ne);
    reg_type_method(vm, vm->type_list, "__lt__", list_m_lt);
    reg_type_method(vm, vm->type_list, "__le__", list_m_le);
    reg_type_method(vm, vm->type_list, "__gt__", list_m_gt);
    reg_type_method(vm, vm->type_list, "__ge__", list_m_ge);

    /* tuple */
    reg_type_method(vm, vm->type_tuple, "__getitem__", tuple_m_getitem);
    reg_type_method(vm, vm->type_tuple, "__add__", tuple_m_add);
    reg_type_method(vm, vm->type_tuple, "__mul__", tuple_m_mul);
    reg_type_method(vm, vm->type_tuple, "__rmul__", tuple_m_mul);
    reg_type_method(vm, vm->type_tuple, "__eq__", tuple_m_eq);
    reg_type_method(vm, vm->type_tuple, "__ne__", tuple_m_ne);
    reg_type_method(vm, vm->type_tuple, "__lt__", tuple_m_lt);
    reg_type_method(vm, vm->type_tuple, "__le__", tuple_m_le);
    reg_type_method(vm, vm->type_tuple, "__gt__", tuple_m_gt);
    reg_type_method(vm, vm->type_tuple, "__ge__", tuple_m_ge);
    reg_type_method(vm, vm->type_tuple, "index", tuple_m_index);
    reg_type_method(vm, vm->type_tuple, "count", tuple_m_count);

    /* set */
    reg_type_method(vm, vm->type_set, "add", set_m_add);
    reg_type_method(vm, vm->type_set, "discard", set_m_discard);
    reg_type_method(vm, vm->type_set, "remove", set_m_remove);
    reg_type_method(vm, vm->type_set, "pop", set_m_pop);
    reg_type_method(vm, vm->type_set, "clear", set_m_clear);
    reg_type_method(vm, vm->type_set, "copy", set_m_copy);
    reg_type_method(vm, vm->type_set, "update", set_m_update);
    reg_type_method(vm, vm->type_set, "union", set_m_union);
    reg_type_method(vm, vm->type_set, "intersection", set_m_intersection);
    reg_type_method(vm, vm->type_set, "difference", set_m_difference);
    reg_type_method(vm, vm->type_set, "difference_update", set_m_difference_update);
    reg_type_method(vm, vm->type_set, "intersection_update", set_m_intersection_update);
    reg_type_method(vm, vm->type_set, "symmetric_difference", set_m_symdiff);
    reg_type_method(vm, vm->type_set, "symmetric_difference_update", set_m_symdiff_update);
    reg_type_method(vm, vm->type_set, "issubset", set_m_issubset);
    reg_type_method(vm, vm->type_set, "issuperset", set_m_issuperset);
    reg_type_method(vm, vm->type_set, "isdisjoint", set_m_isdisjoint);
    reg_type_method(vm, vm->type_set, "__or__", set_m_d_or);
    reg_type_method(vm, vm->type_set, "__and__", set_m_d_and);
    reg_type_method(vm, vm->type_set, "__sub__", set_m_d_sub);
    reg_type_method(vm, vm->type_set, "__xor__", set_m_d_xor);
    reg_type_method(vm, vm->type_set, "__ror__", set_m_d_ror);
    reg_type_method(vm, vm->type_set, "__rand__", set_m_d_rand);
    reg_type_method(vm, vm->type_set, "__rsub__", set_m_d_rsub);
    reg_type_method(vm, vm->type_set, "__rxor__", set_m_d_rxor);

    /* frozenset */
    reg_type_method(vm, vm->type_frozenset, "copy", set_m_copy);
    reg_type_method(vm, vm->type_frozenset, "union", set_m_union);
    reg_type_method(vm, vm->type_frozenset, "intersection", set_m_intersection);
    reg_type_method(vm, vm->type_frozenset, "difference", set_m_difference);
    reg_type_method(vm, vm->type_frozenset, "symmetric_difference", set_m_symdiff);
    reg_type_method(vm, vm->type_frozenset, "issubset", set_m_issubset);
    reg_type_method(vm, vm->type_frozenset, "issuperset", set_m_issuperset);
    reg_type_method(vm, vm->type_frozenset, "isdisjoint", set_m_isdisjoint);
    reg_type_method(vm, vm->type_frozenset, "__or__", set_m_d_or);
    reg_type_method(vm, vm->type_frozenset, "__and__", set_m_d_and);
    reg_type_method(vm, vm->type_frozenset, "__sub__", set_m_d_sub);
    reg_type_method(vm, vm->type_frozenset, "__xor__", set_m_d_xor);
    reg_type_method(vm, vm->type_frozenset, "__ror__", set_m_d_ror);
    reg_type_method(vm, vm->type_frozenset, "__rand__", set_m_d_rand);
    reg_type_method(vm, vm->type_frozenset, "__rsub__", set_m_d_rsub);
    reg_type_method(vm, vm->type_frozenset, "__rxor__", set_m_d_rxor);
}
