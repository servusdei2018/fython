//go:build cvm && cgo

#include "../cvm_val.h"

#include <stdlib.h>

/* --- Generic value rich comparison helper (<, ==, >) for sort/tuple/list --- */

CVM_COLD_HELPER int cvm_proxy_cmp_three_way(CvmVM *vm, CvmValue a, CvmValue b, bool *handled, bool *err);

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
        if ((ha->kind == CVM_OBJ_BYTES || ha->kind == CVM_OBJ_BYTEARRAY) &&
            (hb->kind == CVM_OBJ_BYTES || hb->kind == CVM_OBJ_BYTEARRAY)) {
            const uint8_t *ba = NULL, *bb = NULL; uint32_t bla = 0, blb = 0;
            cvm_bytes_view(a, &ba, &bla);
            cvm_bytes_view(b, &bb, &blb);
            return cvm_bytes_cmp(ba, bla, bb, blb);
        }
        if (ha->kind == CVM_OBJ_TUPLE && hb->kind == CVM_OBJ_TUPLE) {
            return cvm_tuple_richcmp(vm, (const CvmTuple *)ha, (const CvmTuple *)hb, err);
        }
        if (ha->kind == CVM_OBJ_LIST && hb->kind == CVM_OBJ_LIST) {
            return cvm_list_richcmp(vm, (const CvmList *)ha, (const CvmList *)hb, err);
        }
    }
    if ((cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY) ||
        (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY)) {
        bool handled = false;
        int c = cvm_proxy_cmp_three_way(vm, a, b, &handled, err);
        if (*err || handled) return c;
    }
    bool a_inst = cvm_is_obj(a) && (cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE || cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY);
    bool b_inst = cvm_is_obj(b) && (cvm_as_obj(b)->kind == CVM_OBJ_INSTANCE || cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY);
    if (a_inst || b_inst) {
        /* Instance rich comparison via __lt__ / reflected __gt__,
         * mirroring cvm_instance_richcmp in the VM compare path.
         * A three-way result needs both directions so classes that
         * define only __lt__ (URLPattern, sortable records) order
         * correctly. */
        CvmType *ta = cvm_val_type(vm, a);
        CvmType *tb = cvm_val_type(vm, b);
        CvmValue cargs_ab[2] = { a, b };
        CvmValue cargs_ba[2] = { b, a };
        bool tried = false;
        bool lt = false;
        CvmValue k_lt = cvm_string_new(vm, "__lt__", 6);
        CvmValue fn = (ta != NULL) ? cvm_type_lookup_mro(ta, k_lt) : CVM_UNBOUND;
        if (fn != CVM_UNBOUND && fn != CVM_NONE) {
            CvmValue r = cvm_call_value(vm, fn, cargs_ab, 2, NULL);
            if (r == CVM_UNBOUND) { cvm_decref(vm, k_lt); *err = true; return 0; }
            if (r != CVM_NOT_IMPL) {
                tried = true;
                lt = cvm_val_truthy(r);
            }
            cvm_decref(vm, r);
        }
        if (!tried) {
            CvmValue k_gt = cvm_string_new(vm, "__gt__", 6);
            CvmValue gfn = (tb != NULL) ? cvm_type_lookup_mro(tb, k_gt) : CVM_UNBOUND;
            cvm_decref(vm, k_gt);
            if (gfn != CVM_UNBOUND && gfn != CVM_NONE) {
                CvmValue r = cvm_call_value(vm, gfn, cargs_ba, 2, NULL);
                if (r == CVM_UNBOUND) { cvm_decref(vm, k_lt); *err = true; return 0; }
                if (r != CVM_NOT_IMPL) {
                    tried = true;
                    lt = cvm_val_truthy(r);
                }
                cvm_decref(vm, r);
            }
        }
        if (tried) {
            if (lt) { cvm_decref(vm, k_lt); return -1; }
            bool tried_rev = false;
            bool lt_rev = false;
            CvmValue fnb = (tb != NULL) ? cvm_type_lookup_mro(tb, k_lt) : CVM_UNBOUND;
            if (fnb != CVM_UNBOUND && fnb != CVM_NONE) {
                CvmValue r = cvm_call_value(vm, fnb, cargs_ba, 2, NULL);
                if (r == CVM_UNBOUND) { cvm_decref(vm, k_lt); *err = true; return 0; }
                if (r != CVM_NOT_IMPL) {
                    tried_rev = true;
                    lt_rev = cvm_val_truthy(r);
                }
                cvm_decref(vm, r);
            }
            if (!tried_rev) {
                CvmValue k_gt = cvm_string_new(vm, "__gt__", 6);
                CvmValue gfn = (ta != NULL) ? cvm_type_lookup_mro(ta, k_gt) : CVM_UNBOUND;
                cvm_decref(vm, k_gt);
                if (gfn != CVM_UNBOUND && gfn != CVM_NONE) {
                    CvmValue r = cvm_call_value(vm, gfn, cargs_ab, 2, NULL);
                    if (r == CVM_UNBOUND) { cvm_decref(vm, k_lt); *err = true; return 0; }
                    if (r != CVM_NOT_IMPL) {
                        tried_rev = true;
                        lt_rev = cvm_val_truthy(r);
                    }
                    cvm_decref(vm, r);
                }
            }
            cvm_decref(vm, k_lt);
            if (lt_rev) return 1;
            return 0;
        }
        cvm_decref(vm, k_lt);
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
        if (!cvm_val_as_index_i64(vm, step_v, &step)) {
            if (!vm->exc_pending) {
                cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
            }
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
        if (!cvm_val_as_index_i64(vm, start_v, &start)) {
            if (!vm->exc_pending) {
                cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
            }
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
        if (!cvm_val_as_index_i64(vm, stop_v, &stop)) {
            if (!vm->exc_pending) {
                cvm_set_exception(vm, "TypeError", "slice indices must be integers or None");
            }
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
            for (uint32_t i = 0; i < t->len; i++) {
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

/* Structural equality with CPython's identity-before-equality rule
 * (PyObject_RichCompareBool): identical elements compare equal without
 * invoking value equality, so (nan,) == (nan,) is True for the same nan
 * object while nan == nan stays False. Cold mismatch-path helper for
 * the == operator; recurses into nested tuples/lists. */
bool cvm_seq_equal_identity_aware(CvmValue a, CvmValue b) {
    /* Identity shortcut applies to elements inside containers only;
     * a bare nan == nan comparison stays value-based (False). */
    if (!cvm_is_obj(a) || !cvm_is_obj(b)) return cvm_val_equal(a, b);
    const CvmObjHeader *ha = cvm_as_obj(a);
    const CvmObjHeader *hb = cvm_as_obj(b);
    if (ha->kind == CVM_OBJ_TUPLE && hb->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *ta = (const CvmTuple *)ha;
        const CvmTuple *tb = (const CvmTuple *)hb;
        if (ta->len != tb->len) return false;
        for (uint32_t i = 0; i < ta->len; i++) {
            if (ta->items[i] == tb->items[i]) continue;
            if (!cvm_seq_equal_identity_aware(ta->items[i], tb->items[i])) return false;
        }
        return true;
    }
    if (ha->kind == CVM_OBJ_LIST && hb->kind == CVM_OBJ_LIST) {
        const CvmList *la = (const CvmList *)ha;
        const CvmList *lb = (const CvmList *)hb;
        if (la->len != lb->len) return false;
        for (uint32_t i = 0; i < la->len; i++) {
            if (la->items[i] == lb->items[i]) continue;
            if (!cvm_seq_equal_identity_aware(la->items[i], lb->items[i])) return false;
        }
        return true;
    }
    return cvm_val_equal(a, b);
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
    if (!cvm_val_as_index_i64(vm, key, &idx)) {
        if (!vm->exc_pending) {
            cvm_set_exception(vm, "TypeError", "list indices must be integers or slices");
        }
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
    if (!cvm_val_as_index_i64(vm, key, &idx)) {
        if (!vm->exc_pending) {
            cvm_set_exception(vm, "TypeError", "tuple indices must be integers or slices");
        }
        return CVM_UNBOUND;
    }
    int64_t n = (int64_t)t->len;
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
    uint32_t len = t->len;
    if (n <= 0 || len == 0) return cvm_from_obj(cvm_tuple_new(vm, 0));
    CvmTuple *res = cvm_tuple_new(vm, (len * (uint32_t)n));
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
    CvmTuple *res = cvm_tuple_new(vm, (a->len + b->len));
    uint32_t pos = 0;
    for (uint32_t i = 0; i < a->len; i++) { cvm_incref(a->items[i]); res->items[pos++] = a->items[i]; }
    for (uint32_t i = 0; i < b->len; i++) { cvm_incref(b->items[i]); res->items[pos++] = b->items[i]; }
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

static CvmValue tuple_m_hash(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 1) return CVM_NOT_IMPL;
    CvmTuple *t = unwrap_tuple_val(args[0]);
    if (t == NULL) return CVM_NOT_IMPL;
    return cvm_from_smi((int64_t)(int32_t)cvm_tuple_hash_vm(vm, t));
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
    return seq_m_ord_items(vm, a->items, a->len, b->items, b->len, op, &handled);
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
    uint32_t la = a->len, lb = b->len;
    CvmTuple *res = cvm_tuple_new(vm, (la + lb));
    for (uint32_t i = 0; i < la; i++) {
        cvm_incref(a->items[i]);
        res->items[i] = a->items[i];
    }
    for (uint32_t i = 0; i < lb; i++) {
        cvm_incref(b->items[i]);
        res->items[la + i] = b->items[i];
    }
    cvm_tuple_finalize_gc(vm, res);
    return cvm_from_obj(res);
}

CvmValue cvm_tuple_repeat(CvmVM *vm, CvmTuple *a, int64_t n) {
    if (n <= 0 || a->len == 0) {
        return cvm_from_obj(cvm_tuple_new(vm, 0));
    }
    uint32_t la = a->len;
    uint32_t total = (uint32_t)((int64_t)la * n);
    CvmTuple *res = cvm_tuple_new(vm, total);
    uint32_t pos = 0;
    for (int64_t r = 0; r < n; r++) {
        for (uint32_t i = 0; i < la; i++) {
            cvm_incref(a->items[i]);
            res->items[pos++] = a->items[i];
        }
    }
    cvm_tuple_finalize_gc(vm, res);
    return cvm_from_obj(res);
}

CvmValue cvm_tuple_slice(CvmVM *vm, CvmTuple *a, CvmValue start_v, CvmValue stop_v, CvmValue step_v) {
    int64_t start = 0, stop = 0, step = 1, slicelen = 0;
    if (!cvm_normalize_slice(vm, start_v, stop_v, step_v, (int64_t)a->len, &start, &stop, &step, &slicelen)) {
        return CVM_UNBOUND;
    }
    CvmTuple *res = cvm_tuple_new(vm, slicelen);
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
    uint32_t la = a->len, lb = b->len;
    uint32_t minl = la < lb ? la : lb;
    for (uint32_t i = 0; i < minl; i++) {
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
    uint32_t n = t->len;
    for (uint32_t i = 0; i < n; i++) {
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
    uint32_t n = t->len;
    for (uint32_t i = 0; i < n; i++) {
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
    int64_t n = (int64_t)t->len;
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
    for (uint32_t i = 0; i < t->len; i++) {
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

__attribute__((noinline)) bool cvm_set_contains(const CvmSet *s, CvmValue key) {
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
    CvmValue self = args[0];
    /* A set/frozenset subclass instance keeps its contents in base_val; the
     * inherited set methods must operate on that storage, exactly like
     * builtin_val_iter/builtin_val_len already do. */
    if (cvm_as_obj(self)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((const CvmInstance *)cvm_as_obj(self))->base_val;
        if (bv != CVM_UNBOUND) self = bv;
    }
    uint8_t k = cvm_as_obj(self)->kind;
    if (mut_only ? (k != CVM_OBJ_SET) : (k != CVM_OBJ_SET && k != CVM_OBJ_FROZENSET)) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'set' object");
        return NULL;
    }
    return (CvmSet *)cvm_as_obj(self);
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

__attribute__((noinline))
static CvmValue set_m_reduce(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc < 1 || !cvm_is_obj(args[0]) ||
        (cvm_as_obj(args[0])->kind != CVM_OBJ_SET && cvm_as_obj(args[0])->kind != CVM_OBJ_FROZENSET)) {
        cvm_set_exception(vm, "TypeError", "descriptor '__reduce__' of 'set' object needs an argument");
        return CVM_UNBOUND;
    }
    CvmSet *s = (CvmSet *)cvm_as_obj(args[0]);
    CvmList *items = cvm_list_new(vm, s->count);
    for (uint32_t i = 0; i < s->cap; i++) {
        if (s->entries[i].state == 1) cvm_list_append(vm, items, s->entries[i].key);
    }
    CvmTuple *rargs = cvm_tuple_new(vm, 1);
    rargs->items[0] = cvm_from_obj(items);
    CvmTuple *out = cvm_tuple_new(vm, 3);
    CvmType *tp = cvm_val_type(vm, args[0]);
    out->items[0] = cvm_from_obj(tp ? tp : vm->type_set);
    cvm_incref(out->items[0]);
    out->items[1] = cvm_from_obj(rargs);
    out->items[2] = CVM_NONE;
    cvm_tuple_finalize_gc(vm, out);
    return cvm_from_obj(out);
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

/* --- Native collections.deque (ring buffer backing, INSTANCE value) --- */

CvmDeque *cvm_deque_new(CvmVM *vm, int64_t maxlen) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmDeque);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmDeque *dq = (CvmDeque *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&dq->hdr, CVM_OBJ_DEQUE, 0, cls, 0);
    dq->buf = NULL;
    dq->cap = 0;
    dq->head = 0;
    dq->len = 0;
    dq->version = 0;
    dq->maxlen = maxlen;
    cvm_gc_track(vm, &dq->hdr);
    return dq;
}

void cvm_deque_dealloc(CvmVM *vm, CvmDeque *dq) {
    CvmValue *buf = dq->buf;
    uint32_t len = dq->len, cap = dq->cap, head = dq->head;
    dq->buf = NULL;
    dq->len = 0;
    dq->cap = 0;
    dq->head = 0;
    for (uint32_t i = 0; i < len; i++) {
        cvm_decref(vm, buf[(head + i) % cap]);
    }
    free(buf);
}

static inline CvmValue deque_at(const CvmDeque *dq, uint32_t i) {
    return dq->buf[(dq->head + i) % dq->cap];
}

static void deque_grow(CvmVM *vm, CvmDeque *dq, uint32_t need) {
    (void)vm;
    if (need <= dq->cap) return;
    uint32_t new_cap = (dq->cap == 0) ? 4U : dq->cap * 2U;
    if (new_cap < need) new_cap = need;
    CvmValue *nb = (CvmValue *)malloc((size_t)new_cap * sizeof(CvmValue));
    if (nb == NULL) abort();
    for (uint32_t i = 0; i < dq->len; i++) {
        nb[i] = deque_at(dq, i);
    }
    free(dq->buf);
    dq->buf = nb;
    dq->cap = new_cap;
    dq->head = 0;
}

static void deque_drop_left(CvmVM *vm, CvmDeque *dq) {
    CvmValue old = dq->buf[dq->head];
    dq->head = (dq->head + 1U) % dq->cap;
    dq->len--;
    cvm_decref(vm, old);
}

static void deque_drop_right(CvmVM *vm, CvmDeque *dq) {
    uint32_t idx = (dq->head + dq->len - 1U) % dq->cap;
    CvmValue old = dq->buf[idx];
    dq->len--;
    cvm_decref(vm, old);
}

static void deque_append_borrowed(CvmVM *vm, CvmDeque *dq, CvmValue v) {
    if (dq->maxlen == 0) return;
    if (dq->maxlen > 0 && dq->len >= (uint32_t)dq->maxlen) {
        deque_drop_left(vm, dq);
    }
    if (dq->len == dq->cap) deque_grow(vm, dq, dq->len + 1U);
    dq->buf[(dq->head + dq->len) % dq->cap] = v;
    cvm_incref(v);
    dq->len++;
    dq->version++;
}

static void deque_appendleft_borrowed(CvmVM *vm, CvmDeque *dq, CvmValue v) {
    if (dq->maxlen == 0) return;
    if (dq->maxlen > 0 && dq->len >= (uint32_t)dq->maxlen) {
        deque_drop_right(vm, dq);
    }
    if (dq->len == dq->cap) deque_grow(vm, dq, dq->len + 1U);
    dq->head = (dq->head + dq->cap - 1U) % dq->cap;
    dq->buf[dq->head] = v;
    cvm_incref(v);
    dq->len++;
    dq->version++;
}

static void deque_clear_items(CvmVM *vm, CvmDeque *dq) {
    for (uint32_t i = 0; i < dq->len; i++) {
        cvm_decref(vm, deque_at(dq, i));
    }
    dq->len = 0;
    dq->head = 0;
    dq->version++;
}

static CvmDeque *unwrap_deque_val(CvmValue v) {
    if (!cvm_is_obj(v)) return NULL;
    CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_DEQUE) return (CvmDeque *)h;
    if (h->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)h)->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_DEQUE) return (CvmDeque *)cvm_as_obj(bv);
    }
    return NULL;
}

static CvmValue deque_wrap_instance(CvmVM *vm, CvmType *cls, CvmDeque *dq) {
    /* dq refcount is 1 (fresh); the instance base_val steals it. */
    CvmInstance *inst = cvm_instance_new(vm, cls);
    inst->base_val = cvm_from_obj(dq);
    return cvm_from_obj(inst);
}

static CvmDeque *expect_deque_self(CvmVM *vm, const CvmValue *args, uint32_t argc) {
    if (argc < 1 || !cvm_is_obj(args[0])) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'deque' object");
        return NULL;
    }
    CvmDeque *dq = unwrap_deque_val(args[0]);
    if (dq == NULL) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'deque' object");
        return NULL;
    }
    return dq;
}

static bool deque_extend_iter(CvmVM *vm, CvmDeque *dq, CvmValue iterable, bool left) {
    if (unwrap_deque_val(iterable) == dq) {
        /* Self-extend: snapshot first (CPython block-copy semantics). */
        CvmList *tmp = cvm_list_new(vm, dq->len);
        for (uint32_t i = 0; i < dq->len; i++) {
            cvm_list_append(vm, tmp, deque_at(dq, i));
        }
        CvmValue tv = cvm_from_obj(tmp);
        bool ok = deque_extend_iter(vm, dq, tv, left);
        cvm_decref(vm, tv);
        return ok;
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
        if (left) deque_appendleft_borrowed(vm, dq, item);
        else deque_append_borrowed(vm, dq, item);
        cvm_decref(vm, item);
        if (vm->exc_pending) {
            cvm_decref(vm, it);
            return false;
        }
    }
    cvm_decref(vm, it);
    return true;
}

static bool deque_parse_maxlen(CvmVM *vm, CvmValue v, int64_t *out) {
    if (v == CVM_NONE) {
        *out = -1;
        return true;
    }
    if (v == CVM_TRUE) {
        *out = 1;
        return true;
    }
    if (v == CVM_FALSE) {
        *out = 0;
        return true;
    }
    int64_t n = 0;
    if (!cvm_val_as_i64(v, &n)) {
        cvm_set_exception(vm, "TypeError", "an integer is required");
        return false;
    }
    if (n < 0) {
        cvm_set_exception(vm, "ValueError", "maxlen must be non-negative");
        return false;
    }
    *out = n;
    return true;
}

typedef struct {
    bool       has_iter;
    CvmValue   iter;
    int64_t    maxlen;
    bool       has_maxlen;
} DequeCtorArgs;

/* Parses deque(iterable, maxlen) ctor args (no self/cls prefix). */
static bool deque_parse_ctor_args(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw, DequeCtorArgs *out) {
    out->has_iter = false;
    out->iter = CVM_NONE;
    out->maxlen = -1;
    out->has_maxlen = false;
    if (argc > 2) {
        char buf[96];
        snprintf(buf, sizeof(buf), "deque() takes at most 2 arguments (%u given)", argc);
        cvm_set_exception(vm, "TypeError", buf);
        return false;
    }
    if (argc >= 1) {
        out->has_iter = true;
        out->iter = args[0];
    }
    if (argc >= 2) {
        if (!deque_parse_maxlen(vm, args[1], &out->maxlen)) return false;
        out->has_maxlen = true;
    }
    if (kw != NULL && kw->count > 0) {
        uint32_t n = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kw, i, &k, &v)) continue;
            bool is_maxlen_kw = false;
            bool is_iterable_kw = false;
            {
                char ktmp0[8];
                const char *kp0 = NULL;
                uint32_t kl0 = 0;
                if (cvm_str_view(k, ktmp0, &kp0, &kl0) && kl0 == 6 && memcmp(kp0, "maxlen", 6) == 0) {
                    is_maxlen_kw = true;
                } else if (cvm_str_view(k, ktmp0, &kp0, &kl0) && kl0 == 8 && memcmp(kp0, "iterable", 8) == 0) {
                    is_iterable_kw = true;
                }
            }
            if (is_iterable_kw) {
                if (out->has_iter) {
                    char buf[96];
                    snprintf(buf, sizeof(buf), "deque() takes at most 2 arguments (%u given)", argc + 1);
                    cvm_set_exception(vm, "TypeError", buf);
                    return false;
                }
                out->has_iter = true;
                out->iter = v;
                continue;
            }
            if (!is_maxlen_kw) {
                char ktmp[8];
                const char *kp = NULL;
                uint32_t kl = 0;
                if (cvm_str_view(k, ktmp, &kp, &kl)) {
                    char buf[128];
                    snprintf(buf, sizeof(buf), "deque() got an unexpected keyword argument '%.*s'",
                             (int)(kl < 60 ? kl : 60), kp);
                    cvm_set_exception(vm, "TypeError", buf);
                } else {
                    cvm_set_exception(vm, "TypeError", "deque() got an unexpected keyword argument");
                }
                return false;
            }
            if (out->has_maxlen) {
                char buf[96];
                snprintf(buf, sizeof(buf), "deque() takes at most 2 arguments (%u given)", argc + 1);
                cvm_set_exception(vm, "TypeError", buf);
                return false;
            }
            if (!deque_parse_maxlen(vm, v, &out->maxlen)) return false;
            out->has_maxlen = true;
        }
    }
    return true;
}

static bool deque_fill_from_ctor_args(CvmVM *vm, CvmDeque *dq, const DequeCtorArgs *ca) {
    dq->maxlen = ca->maxlen;
    deque_clear_items(vm, dq);
    if (ca->has_iter) {
        return deque_extend_iter(vm, dq, ca->iter, false);
    }
    return true;
}

CvmValue ctor_deque(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    DequeCtorArgs ca;
    if (!deque_parse_ctor_args(vm, args, argc, kw, &ca)) return CVM_UNBOUND;
    CvmType *t = vm->type_deque;
    if (cvm_is_obj(cls) && cvm_as_obj(cls)->kind == CVM_OBJ_TYPE) t = (CvmType *)cvm_as_obj(cls);
    CvmDeque *dq = cvm_deque_new(vm, ca.maxlen);
    CvmValue obj = deque_wrap_instance(vm, t, dq);
    if (ca.has_iter && !deque_extend_iter(vm, dq, ca.iter, false)) {
        cvm_decref(vm, obj);
        return CVM_UNBOUND;
    }
    return obj;
}

CvmValue builtin_deque_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)argc;
    (void)kw;
    CvmType *t = vm->type_deque;
    if (argc >= 1 && cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_TYPE) {
        t = (CvmType *)cvm_as_obj(args[0]);
    }
    CvmDeque *dq = cvm_deque_new(vm, -1);
    return deque_wrap_instance(vm, t, dq);
}

static CvmValue deque_m_init(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (dq == NULL) return CVM_UNBOUND;
    DequeCtorArgs ca;
    if (!deque_parse_ctor_args(vm, argc > 0 ? args + 1 : args, argc > 0 ? argc - 1 : 0, kw, &ca)) {
        return CVM_UNBOUND;
    }
    if (!deque_fill_from_ctor_args(vm, dq, &ca)) return CVM_UNBOUND;
    return CVM_NONE;
}

static CvmValue deque_m_append(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 2) {
        char buf[96];
        snprintf(buf, sizeof(buf), "deque.append() takes exactly one argument (%u given)", argc > 0 ? argc - 1 : 0);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    deque_append_borrowed(vm, dq, args[1]);
    return CVM_NONE;
}

static CvmValue deque_m_appendleft(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 2) {
        char buf[96];
        snprintf(buf, sizeof(buf), "deque.appendleft() takes exactly one argument (%u given)", argc > 0 ? argc - 1 : 0);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    deque_appendleft_borrowed(vm, dq, args[1]);
    return CVM_NONE;
}

static CvmValue deque_m_pop(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 1) {
        char buf[96];
        snprintf(buf, sizeof(buf), "deque.pop() takes no arguments (%u given)", argc - 1);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    if (dq->len == 0) {
        cvm_set_exception(vm, "IndexError", "pop from an empty deque");
        return CVM_UNBOUND;
    }
    CvmValue out = dq->buf[(dq->head + dq->len - 1U) % dq->cap]; /* steals ref */
    dq->len--;
    dq->version++;
    return out;
}

static CvmValue deque_m_popleft(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 1) {
        char buf[96];
        snprintf(buf, sizeof(buf), "deque.popleft() takes no arguments (%u given)", argc - 1);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    if (dq->len == 0) {
        cvm_set_exception(vm, "IndexError", "pop from an empty deque");
        return CVM_UNBOUND;
    }
    CvmValue out = dq->buf[dq->head]; /* steals ref */
    dq->head = (dq->head + 1U) % dq->cap;
    dq->len--;
    dq->version++;
    return out;
}

static CvmValue deque_m_extend(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "extend() takes exactly one argument");
        return CVM_UNBOUND;
    }
    if (!deque_extend_iter(vm, dq, args[1], false)) return CVM_UNBOUND;
    return CVM_NONE;
}

static CvmValue deque_m_extendleft(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "extendleft() takes exactly one argument");
        return CVM_UNBOUND;
    }
    if (!deque_extend_iter(vm, dq, args[1], true)) return CVM_UNBOUND;
    return CVM_NONE;
}

static void deque_set_int_error(CvmVM *vm, CvmValue v);

static CvmValue deque_m_rotate(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "rotate() takes at most one argument");
        return CVM_UNBOUND;
    }
    int64_t n = 1;
    if (argc == 2 && !cvm_val_as_i64(args[1], &n)) {
        deque_set_int_error(vm, args[1]);
        return CVM_UNBOUND;
    }
    if (dq->len == 0 || dq->cap == 0) return CVM_NONE;
    /* CPython bumps the iteration state on every rotate of a non-empty
     * deque, including rotate(0); iterators then raise RuntimeError. */
    dq->version++;
    if (dq->len <= 1) return CVM_NONE;
    int64_t len = (int64_t)dq->len;
    int64_t k = ((n % len) + len) % len; /* right rotation count */
    if (k == 0) return CVM_NONE;
    CvmValue *tmp = (CvmValue *)malloc((size_t)dq->len * sizeof(CvmValue));
    if (tmp == NULL) abort();
    for (uint32_t i = 0; i < dq->len; i++) tmp[i] = deque_at(dq, i);
    for (uint32_t i = 0; i < dq->len; i++) {
        uint32_t src = (uint32_t)(((int64_t)i - k + len) % len);
        dq->buf[(dq->head + i) % dq->cap] = tmp[src];
    }
    free(tmp);
    return CVM_NONE;
}

static CvmValue deque_m_clear(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "clear() takes no arguments");
        return CVM_UNBOUND;
    }
    deque_clear_items(vm, dq);
    return CVM_NONE;
}

static CvmValue deque_copy_instance(CvmVM *vm, CvmValue selfv, CvmDeque *dq) {
    CvmType *t = cvm_val_type(vm, selfv);
    if (t == NULL) t = vm->type_deque;
    CvmDeque *nd = cvm_deque_new(vm, dq->maxlen);
    if (dq->len > 0) deque_grow(vm, nd, dq->len);
    for (uint32_t i = 0; i < dq->len; i++) {
        CvmValue v = deque_at(dq, i);
        cvm_incref(v);
        nd->buf[(nd->head + nd->len) % nd->cap] = v;
        nd->len++;
    }
    return deque_wrap_instance(vm, t, nd);
}

static CvmValue deque_m_copy(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "copy() takes no arguments");
        return CVM_UNBOUND;
    }
    return deque_copy_instance(vm, args[0], dq);
}

static CvmValue deque_m_len(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 1) {
        char buf[96];
        snprintf(buf, sizeof(buf), "expected 0 arguments, got %u", argc - 1);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    return cvm_from_smi((int64_t)dq->len);
}

static bool deque_elem_equal(CvmVM *vm, CvmValue a, CvmValue b) {
    if (a == b) return true;
    return cvm_val_equal_vm(vm, a, b);
}

static CvmValue deque_m_iter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    return cvm_deque_iter(vm, args[0], false);
}

static CvmValue deque_m_reversed(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    return cvm_deque_iter(vm, args[0], true);
}

static CvmValue deque_m_contains(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__contains__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    for (uint32_t i = 0; i < dq->len; i++) {
        CvmValue e = deque_at(dq, i);
        if (deque_elem_equal(vm, e, args[1])) {
            if (vm->exc_pending) return CVM_UNBOUND;
            return CVM_TRUE;
        }
        if (vm->exc_pending) return CVM_UNBOUND;
    }
    return CVM_FALSE;
}

static CvmValue deque_m_count(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "count() takes exactly one argument");
        return CVM_UNBOUND;
    }
    uint32_t n = 0;
    for (uint32_t i = 0; i < dq->len; i++) {
        if (deque_elem_equal(vm, deque_at(dq, i), args[1])) {
            if (vm->exc_pending) return CVM_UNBOUND;
            n++;
        }
        if (vm->exc_pending) return CVM_UNBOUND;
    }
    return cvm_from_smi((int64_t)n);
}

static bool deque_parse_range(CvmVM *vm, CvmValue v, int64_t len, int64_t dflt, int64_t *out) {
    if (v == CVM_UNBOUND) {
        *out = dflt;
        return true;
    }
    int64_t n = 0;
    if (!cvm_val_as_i64(v, &n)) {
        deque_set_int_error(vm, v);
        return false;
    }
    if (n < 0) n += len;
    if (n < 0) n = 0;
    if (n > len) n = len;
    *out = n;
    return true;
}

static CvmValue deque_m_index(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc < 2 || argc > 4) {
        cvm_set_exception(vm, "TypeError", "index() takes at least one argument");
        return CVM_UNBOUND;
    }
    int64_t start = 0, stop = (int64_t)dq->len;
    if (argc >= 3 && !deque_parse_range(vm, args[2], (int64_t)dq->len, 0, &start)) return CVM_UNBOUND;
    if (argc >= 4 && !deque_parse_range(vm, args[3], (int64_t)dq->len, (int64_t)dq->len, &stop)) return CVM_UNBOUND;
    for (int64_t i = start; i < stop; i++) {
        if (deque_elem_equal(vm, deque_at(dq, (uint32_t)i), args[1])) {
            if (vm->exc_pending) return CVM_UNBOUND;
            return cvm_from_smi(i);
        }
        if (vm->exc_pending) return CVM_UNBOUND;
    }
    cvm_set_exception(vm, "ValueError", "deque.index(x): x not in deque");
    return CVM_UNBOUND;
}

static CvmValue deque_m_remove(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "remove() takes exactly one argument");
        return CVM_UNBOUND;
    }
    for (uint32_t i = 0; i < dq->len; i++) {
        if (deque_elem_equal(vm, deque_at(dq, i), args[1])) {
            if (vm->exc_pending) return CVM_UNBOUND;
            CvmValue old = deque_at(dq, i);
            for (uint32_t j = i; j + 1 < dq->len; j++) {
                dq->buf[(dq->head + j) % dq->cap] = dq->buf[(dq->head + j + 1U) % dq->cap];
            }
            dq->len--;
            dq->version++;
            cvm_decref(vm, old);
            return CVM_NONE;
        }
        if (vm->exc_pending) return CVM_UNBOUND;
    }
    cvm_set_exception(vm, "ValueError", "deque.remove(x): x not in deque");
    return CVM_UNBOUND;
}

static CvmValue deque_m_insert(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 3) {
        cvm_set_exception(vm, "TypeError", "insert() takes exactly two arguments");
        return CVM_UNBOUND;
    }
    int64_t idx = 0;
    if (!cvm_val_as_i64(args[1], &idx)) {
        deque_set_int_error(vm, args[1]);
        return CVM_UNBOUND;
    }
    if (dq->maxlen >= 0 && dq->len >= (uint32_t)dq->maxlen) {
        cvm_set_exception(vm, "IndexError", "deque already at its maximum size");
        return CVM_UNBOUND;
    }
    int64_t len = (int64_t)dq->len;
    if (idx < 0) idx += len;
    if (idx < 0) idx = 0;
    if (idx > len) idx = len;
    if (dq->len == dq->cap) deque_grow(vm, dq, dq->len + 1U);
    for (uint32_t j = dq->len; j > (uint32_t)idx; j--) {
        dq->buf[(dq->head + j) % dq->cap] = dq->buf[(dq->head + j - 1U) % dq->cap];
    }
    cvm_incref(args[2]);
    dq->buf[(dq->head + (uint32_t)idx) % dq->cap] = args[2];
    dq->len++;
    dq->version++;
    return CVM_NONE;
}

static CvmValue deque_m_reverse(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "reverse() takes no arguments");
        return CVM_UNBOUND;
    }
    for (uint32_t i = 0; i < dq->len / 2U; i++) {
        uint32_t a = (dq->head + i) % dq->cap;
        uint32_t b = (dq->head + dq->len - 1U - i) % dq->cap;
        CvmValue tmp = dq->buf[a];
        dq->buf[a] = dq->buf[b];
        dq->buf[b] = tmp;
    }
    dq->version++;
    return CVM_NONE;
}

static void deque_set_int_error(CvmVM *vm, CvmValue v) {
    CvmType *kt = cvm_val_type(vm, v);
    char ktmp[8];
    const char *kp = "object";
    uint32_t kl = 6;
    if (kt != NULL) cvm_str_view(kt->name, ktmp, &kp, &kl);
    char buf[128];
    snprintf(buf, sizeof(buf), "'%.*s' object cannot be interpreted as an integer",
             (int)(kl < 60 ? kl : 60), kp);
    cvm_set_exception(vm, "TypeError", buf);
}

static bool deque_parse_index(CvmVM *vm, CvmValue key, int64_t len, int64_t *out) {
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
        cvm_set_exception(vm, "TypeError", "sequence index must be integer, not 'slice'");
        return false;
    }
    int64_t idx = 0;
    if (!cvm_val_as_i64(key, &idx)) {
        CvmType *kt = cvm_val_type(vm, key);
        char ktmp[8];
        const char *kp = "object";
        uint32_t kl = 6;
        if (kt != NULL) cvm_str_view(kt->name, ktmp, &kp, &kl);
        char buf[128];
        snprintf(buf, sizeof(buf), "sequence index must be integer, not '%.*s'",
                 (int)(kl < 60 ? kl : 60), kp);
        cvm_set_exception(vm, "TypeError", buf);
        return false;
    }
    if (idx < 0) idx += len;
    if (idx < 0 || idx >= len) {
        cvm_set_exception(vm, "IndexError", "deque index out of range");
        return false;
    }
    *out = idx;
    return true;
}

static CvmValue deque_m_setitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 3) {
        cvm_set_exception(vm, "TypeError", "__setitem__() takes exactly two arguments");
        return CVM_UNBOUND;
    }
    int64_t idx = 0;
    if (!deque_parse_index(vm, args[1], (int64_t)dq->len, &idx)) return CVM_UNBOUND;
    uint32_t slot = (dq->head + (uint32_t)idx) % dq->cap;
    CvmValue old = dq->buf[slot];
    cvm_incref(args[2]);
    dq->buf[slot] = args[2];
    dq->version++;
    cvm_decref(vm, old);
    return CVM_NONE;
}

static CvmValue deque_m_delitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__delitem__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    int64_t idx = 0;
    if (!deque_parse_index(vm, args[1], (int64_t)dq->len, &idx)) return CVM_UNBOUND;
    CvmValue old = deque_at(dq, (uint32_t)idx);
    for (uint32_t j = (uint32_t)idx; j + 1 < dq->len; j++) {
        dq->buf[(dq->head + j) % dq->cap] = dq->buf[(dq->head + j + 1U) % dq->cap];
    }
    dq->len--;
    dq->version++;
    cvm_decref(vm, old);
    return CVM_NONE;
}

static CvmValue deque_m_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__getitem__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmValue key = args[1];
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
        cvm_set_exception(vm, "TypeError", "sequence index must be integer, not 'slice'");
        return CVM_UNBOUND;
    }
    int64_t idx = 0;
    if (!cvm_val_as_i64(key, &idx)) {
        CvmType *kt = cvm_val_type(vm, key);
        char ktmp[8];
        const char *kp = "object";
        uint32_t kl = 6;
        if (kt != NULL) cvm_str_view(kt->name, ktmp, &kp, &kl);
        char buf[128];
        snprintf(buf, sizeof(buf), "sequence index must be integer, not '%.*s'",
                 (int)(kl < 60 ? kl : 60), kp);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    int64_t n = (int64_t)dq->len;
    if (idx < 0) idx += n;
    if (idx < 0 || idx >= n) {
        cvm_set_exception(vm, "IndexError", "deque index out of range");
        return CVM_UNBOUND;
    }
    CvmValue item = deque_at(dq, (uint32_t)idx);
    cvm_incref(item);
    return item;
}

static bool dq_repr_append(char **buf, size_t *len, size_t *cap, const char *s, size_t n) {
    if (*len + n + 1 > *cap) {
        size_t nc = (*cap == 0) ? 64 : *cap * 2;
        while (nc < *len + n + 1) nc *= 2;
        char *nb = (char *)realloc(*buf, nc);
        if (nb == NULL) return false;
        *buf = nb;
        *cap = nc;
    }
    memcpy(*buf + *len, s, n);
    *len += n;
    (*buf)[*len] = '\0';
    return true;
}

static CvmValue deque_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if ((dq->hdr.aux & 1U) != 0) {
        return cvm_string_new(vm, "[...]", 5);
    }
    dq->hdr.aux = (uint16_t)(dq->hdr.aux | 1U);
    CvmType *t = cvm_val_type(vm, args[0]);
    char ttmp[8];
    const char *tp = "deque";
    uint32_t tl = 5;
    if (t != NULL) cvm_str_view(t->name, ttmp, &tp, &tl);
    char *buf = NULL;
    size_t len = 0, cap = 0;
    dq_repr_append(&buf, &len, &cap, tp, tl);
    dq_repr_append(&buf, &len, &cap, "([", 2);
    for (uint32_t i = 0; i < dq->len; i++) {
        if (i > 0) dq_repr_append(&buf, &len, &cap, ", ", 2);
        CvmValue er = cvm_val_to_repr(vm, deque_at(dq, i));
        if (er == CVM_UNBOUND) {
            dq->hdr.aux = (uint16_t)(dq->hdr.aux & ~1U);
            free(buf);
            return CVM_UNBOUND;
        }
        char etmp[8];
        const char *ep = NULL;
        uint32_t el = 0;
        cvm_str_view(er, etmp, &ep, &el);
        dq_repr_append(&buf, &len, &cap, ep, el);
        cvm_decref(vm, er);
    }
    dq_repr_append(&buf, &len, &cap, "])", 2);
    if (dq->maxlen >= 0) {
        char suffix[40];
        int sn = snprintf(suffix, sizeof(suffix), ", maxlen=%lld", (long long)dq->maxlen);
        /* insert before final ')' by rebuilding tail: simpler to trim and re-add */
        len -= 1; /* drop ')' */
        buf[len] = '\0';
        dq_repr_append(&buf, &len, &cap, suffix, (size_t)sn);
        dq_repr_append(&buf, &len, &cap, ")", 1);
    }
    dq->hdr.aux = (uint16_t)(dq->hdr.aux & ~1U);
    CvmValue out = cvm_string_new(vm, buf, (uint32_t)len);
    free(buf);
    return out;
}

/* Lexicographic compare over logical items; returns sign or sets *err. */
static int deque_cmp_items(CvmVM *vm, CvmDeque *a, CvmDeque *b, bool *err) {
    uint32_t minl = a->len < b->len ? a->len : b->len;
    for (uint32_t i = 0; i < minl; i++) {
        CvmValue ea = deque_at(a, i), eb = deque_at(b, i);
        if (ea == eb) continue;
        if (cvm_val_equal_vm(vm, ea, eb)) {
            if (vm->exc_pending) { *err = true; return 0; }
            continue;
        }
        if (vm->exc_pending) { *err = true; return 0; }
        return seq_val_cmp(vm, ea, eb, err);
    }
    return (a->len > b->len) - (a->len < b->len);
}

static CvmValue deque_m_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) return CVM_NOT_IMPL;
    CvmDeque *a = unwrap_deque_val(args[0]);
    CvmDeque *b = unwrap_deque_val(args[1]);
    if (a == NULL || b == NULL) return CVM_NOT_IMPL;
    if (a == b) return CVM_TRUE;
    if (a->len != b->len) return CVM_FALSE;
    bool err = false;
    int c = deque_cmp_items(vm, a, b, &err);
    if (err) return CVM_UNBOUND;
    return cvm_from_bool(c == 0);
}

static CvmValue deque_m_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    CvmValue r = deque_m_eq(vm, args, argc, kw);
    if (r == CVM_NOT_IMPL || r == CVM_UNBOUND) return r;
    return cvm_from_bool(r != CVM_TRUE);
}

static CvmValue deque_m_ord(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw, int op) {
    (void)kw;
    if (argc != 2) return CVM_NOT_IMPL;
    CvmDeque *a = unwrap_deque_val(args[0]);
    CvmDeque *b = unwrap_deque_val(args[1]);
    if (a == NULL || b == NULL) return CVM_NOT_IMPL;
    if (a == b) return cvm_from_bool(op == CVM_SEQ_LE || op == CVM_SEQ_GE);
    bool err = false;
    int c = deque_cmp_items(vm, a, b, &err);
    if (err) return CVM_UNBOUND;
    switch (op) {
    case CVM_SEQ_LT: return cvm_from_bool(c < 0);
    case CVM_SEQ_LE: return cvm_from_bool(c <= 0);
    case CVM_SEQ_GT: return cvm_from_bool(c > 0);
    default:         return cvm_from_bool(c >= 0);
    }
}

static CvmValue deque_m_lt(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { return deque_m_ord(vm, a, n, k, CVM_SEQ_LT); }
static CvmValue deque_m_le(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { return deque_m_ord(vm, a, n, k, CVM_SEQ_LE); }
static CvmValue deque_m_gt(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { return deque_m_ord(vm, a, n, k, CVM_SEQ_GT); }
static CvmValue deque_m_ge(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { return deque_m_ord(vm, a, n, k, CVM_SEQ_GE); }

static CvmValue deque_m_add(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) return CVM_NOT_IMPL;
    CvmDeque *a = unwrap_deque_val(args[0]);
    CvmDeque *b = unwrap_deque_val(args[1]);
    if (a == NULL || b == NULL) return CVM_NOT_IMPL;
    CvmType *t = cvm_val_type(vm, args[0]);
    if (t == NULL) t = vm->type_deque;
    CvmDeque *nd = cvm_deque_new(vm, a->maxlen);
    CvmValue obj = deque_wrap_instance(vm, t, nd);
    for (uint32_t i = 0; i < a->len; i++) deque_append_borrowed(vm, nd, deque_at(a, i));
    for (uint32_t i = 0; i < b->len; i++) deque_append_borrowed(vm, nd, deque_at(b, i));
    return obj;
}

static CvmValue deque_m_mul(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) return CVM_NOT_IMPL;
    CvmDeque *a = unwrap_deque_val(args[0]);
    if (a == NULL) return CVM_NOT_IMPL;
    int64_t n = 0;
    if (!cvm_val_as_i64(args[1], &n)) return CVM_NOT_IMPL;
    CvmType *t = cvm_val_type(vm, args[0]);
    if (t == NULL) t = vm->type_deque;
    CvmDeque *nd = cvm_deque_new(vm, a->maxlen);
    CvmValue obj = deque_wrap_instance(vm, t, nd);
    if (n > 0) {
        for (int64_t r = 0; r < n; r++) {
            for (uint32_t i = 0; i < a->len; i++) deque_append_borrowed(vm, nd, deque_at(a, i));
        }
    }
    return obj;
}

static CvmValue deque_m_rmul(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    /* Reflected call binds self=deque, args[1]=int: identical to __mul__. */
    return deque_m_mul(vm, args, argc, kw);
}

static CvmValue deque_m_reduce(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    CvmType *t = cvm_val_type(vm, args[0]);
    if (t == NULL) t = vm->type_deque;
    CvmTuple *args_tup;
    if (dq->maxlen < 0) {
        args_tup = cvm_tuple_new(vm, 0);
    } else {
        args_tup = cvm_tuple_new(vm, 2);
        CvmTuple *empty = cvm_tuple_new(vm, 0);
        args_tup->items[0] = cvm_from_obj(empty);
        args_tup->items[1] = cvm_from_smi(dq->maxlen);
    }
    CvmList *items = cvm_list_new(vm, dq->len);
    for (uint32_t i = 0; i < dq->len; i++) {
        cvm_list_append(vm, items, deque_at(dq, i));
    }
    CvmValue items_v = cvm_from_obj(items);
    CvmValue it = cvm_get_iter(vm, items_v);
    cvm_decref(vm, items_v);
    if (it == CVM_UNBOUND) {
        cvm_decref(vm, cvm_from_obj(args_tup));
        return CVM_UNBOUND;
    }
    CvmTuple *res = cvm_tuple_new(vm, 4);
    res->items[0] = cvm_from_obj(t);
    cvm_incref(res->items[0]);
    res->items[1] = cvm_from_obj(args_tup);
    res->items[2] = CVM_NONE;
    res->items[3] = it; /* steals ref */
    /* items[1] owns the args_tup refcount from cvm_tuple_new */
    cvm_tuple_finalize_gc(vm, res);
    return cvm_from_obj(res);
}

static CvmValue deque_m_maxlen(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmDeque *dq = expect_deque_self(vm, args, argc);
    if (!dq) return CVM_UNBOUND;
    if (dq->maxlen < 0) return CVM_NONE;
    return cvm_from_smi(dq->maxlen);
}

/* --- Bridge snapshot API (see cvm_bridge.go) --- */

int cvm_native_backing_kind(CvmValue v) {
    if (!cvm_is_obj(v) || cvm_as_obj(v)->kind != CVM_OBJ_INSTANCE) return 0;
    CvmValue bv = ((CvmInstance *)cvm_as_obj(v))->base_val;
    if (!cvm_is_obj(bv)) return 0;
    uint8_t k = cvm_as_obj(bv)->kind;
    if (k == CVM_OBJ_DEQUE || k == CVM_OBJ_STRINGIO || k == CVM_OBJ_BYTESIO) return (int)k;
    return 0;
}

CvmValue cvm_deque_empty_instance(CvmVM *vm, int64_t maxlen) {
    return deque_wrap_instance(vm, vm->type_deque, cvm_deque_new(vm, maxlen));
}

void cvm_deque_push_owned(CvmVM *vm, CvmValue inst, CvmValue item_owned) {
    CvmDeque *dq = unwrap_deque_val(inst);
    if (dq == NULL) {
        cvm_decref(vm, item_owned);
        return;
    }
    deque_append_borrowed(vm, dq, item_owned);
    cvm_decref(vm, item_owned);
}

bool cvm_deque_snapshot_items(CvmVM *vm, CvmValue inst, CvmValue **out_items, uint32_t *out_n, int64_t *out_maxlen) {
    (void)vm;
    CvmDeque *dq = unwrap_deque_val(inst);
    if (dq == NULL) return false;
    CvmValue *items = NULL;
    if (dq->len > 0) {
        items = (CvmValue *)malloc((size_t)dq->len * sizeof(CvmValue));
        if (items == NULL) return false;
        for (uint32_t i = 0; i < dq->len; i++) {
            items[i] = deque_at(dq, i);
            cvm_incref(items[i]);
        }
    }
    *out_items = items;
    *out_n = dq->len;
    *out_maxlen = dq->maxlen;
    return true;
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
    reg_type_method(vm, vm->type_tuple, "__hash__", tuple_m_hash);
    reg_type_method(vm, vm->type_tuple, "__ne__", tuple_m_ne);
    reg_type_method(vm, vm->type_tuple, "__lt__", tuple_m_lt);
    reg_type_method(vm, vm->type_tuple, "__le__", tuple_m_le);
    reg_type_method(vm, vm->type_tuple, "__gt__", tuple_m_gt);
    reg_type_method(vm, vm->type_tuple, "__ge__", tuple_m_ge);
    reg_type_method(vm, vm->type_tuple, "index", tuple_m_index);
    reg_type_method(vm, vm->type_tuple, "count", tuple_m_count);

    /* deque */
    reg_type_method(vm, vm->type_deque, "__init__", deque_m_init);
    reg_type_method(vm, vm->type_deque, "append", deque_m_append);
    reg_type_method(vm, vm->type_deque, "appendleft", deque_m_appendleft);
    reg_type_method(vm, vm->type_deque, "pop", deque_m_pop);
    reg_type_method(vm, vm->type_deque, "popleft", deque_m_popleft);
    reg_type_method(vm, vm->type_deque, "extend", deque_m_extend);
    reg_type_method(vm, vm->type_deque, "extendleft", deque_m_extendleft);
    reg_type_method(vm, vm->type_deque, "rotate", deque_m_rotate);
    reg_type_method(vm, vm->type_deque, "clear", deque_m_clear);
    reg_type_method(vm, vm->type_deque, "copy", deque_m_copy);
    reg_type_method(vm, vm->type_deque, "__copy__", deque_m_copy);
    reg_type_method(vm, vm->type_deque, "count", deque_m_count);
    reg_type_method(vm, vm->type_deque, "index", deque_m_index);
    reg_type_method(vm, vm->type_deque, "insert", deque_m_insert);
    reg_type_method(vm, vm->type_deque, "remove", deque_m_remove);
    reg_type_method(vm, vm->type_deque, "reverse", deque_m_reverse);
    reg_type_method(vm, vm->type_deque, "__len__", deque_m_len);
    reg_type_method(vm, vm->type_deque, "__getitem__", deque_m_getitem);
    reg_type_method(vm, vm->type_deque, "__setitem__", deque_m_setitem);
    reg_type_method(vm, vm->type_deque, "__delitem__", deque_m_delitem);
    reg_type_method(vm, vm->type_deque, "__contains__", deque_m_contains);
    reg_type_method(vm, vm->type_deque, "__iter__", deque_m_iter);
    reg_type_method(vm, vm->type_deque, "__reversed__", deque_m_reversed);
    reg_type_method(vm, vm->type_deque, "__repr__", deque_m_repr);
    reg_type_method(vm, vm->type_deque, "__eq__", deque_m_eq);
    reg_type_method(vm, vm->type_deque, "__ne__", deque_m_ne);
    reg_type_method(vm, vm->type_deque, "__lt__", deque_m_lt);
    reg_type_method(vm, vm->type_deque, "__le__", deque_m_le);
    reg_type_method(vm, vm->type_deque, "__gt__", deque_m_gt);
    reg_type_method(vm, vm->type_deque, "__ge__", deque_m_ge);
    reg_type_method(vm, vm->type_deque, "__add__", deque_m_add);
    reg_type_method(vm, vm->type_deque, "__mul__", deque_m_mul);
    reg_type_method(vm, vm->type_deque, "__rmul__", deque_m_rmul);
    reg_type_method(vm, vm->type_deque, "__reduce__", deque_m_reduce);
    {
        CvmValue kh = cvm_string_new(vm, "__hash__", 8);
        cvm_dict_set(vm, vm->type_deque->dict, kh, CVM_NONE);
        cvm_decref(vm, kh);
    }
    {
        CvmValue km = cvm_string_new(vm, "maxlen", 6);
        CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, deque_m_maxlen, km);
        CvmProperty *pr = cvm_property_new(vm, cvm_from_obj(bf), CVM_NONE, CVM_NONE, CVM_NONE);
        pr->owner = cvm_from_obj(vm->type_deque);
        cvm_incref(pr->owner);
        cvm_dict_set(vm, vm->type_deque->dict, km, cvm_from_obj(pr));
        cvm_decref(vm, cvm_from_obj(pr));
        cvm_decref(vm, cvm_from_obj(bf));
        cvm_decref(vm, km);
    }
    /* Refresh cached dunder slots (richcmp/len/eq) computed at type
     * creation time, before these methods were registered. */
    cvm_type_modified(vm, vm->type_deque);

    /* set */
    reg_type_method(vm, vm->type_set, "add", set_m_add);
    reg_type_method(vm, vm->type_set, "discard", set_m_discard);
    reg_type_method(vm, vm->type_set, "remove", set_m_remove);
    reg_type_method(vm, vm->type_set, "pop", set_m_pop);
    reg_type_method(vm, vm->type_set, "clear", set_m_clear);
    reg_type_method(vm, vm->type_set, "copy", set_m_copy);
    reg_type_method(vm, vm->type_set, "__reduce__", set_m_reduce);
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
    reg_type_method(vm, vm->type_frozenset, "__reduce__", set_m_reduce);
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
