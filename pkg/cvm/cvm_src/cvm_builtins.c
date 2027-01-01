//go:build cvm && cgo

#define _GNU_SOURCE
#include "../cvm_val.h"

#include <math.h>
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

__attribute__((noinline))
static CvmValue range_get_start(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)argc; (void)kw;
    const CvmRange *r = (const CvmRange *)cvm_as_obj(args[0]);
    return cvm_int_from_i64(vm, r->start);
}
__attribute__((noinline))
static CvmValue range_get_stop(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)argc; (void)kw;
    const CvmRange *r = (const CvmRange *)cvm_as_obj(args[0]);
    return cvm_int_from_i64(vm, r->stop);
}
__attribute__((noinline))
static CvmValue range_get_step(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)argc; (void)kw;
    const CvmRange *r = (const CvmRange *)cvm_as_obj(args[0]);
    return cvm_int_from_i64(vm, r->step);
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
    if (kind != CVM_ITER_RANGE && kind != CVM_ITER_STR && kind != CVM_ITER_BYTES) {
        cvm_gc_track(vm, &it->hdr);
    }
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
    case CVM_OBJ_DEQUE: {
        const CvmDeque *dq = (const CvmDeque *)h;
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_DEQUE, 0, obj, CVM_NONE, 0, (int64_t)dq->version, 1));
    }
    case CVM_OBJ_LIST:
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_LIST, 0, obj, CVM_NONE, 0, 0, 1));
    case CVM_OBJ_TUPLE:
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_TUPLE, 0, obj, CVM_NONE, 0, (int64_t)((const CvmTuple *)h)->len, 1));
    case CVM_OBJ_STRING:
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_STR, 0, obj, CVM_NONE, 0, (int64_t)((const CvmString *)h)->len, 1));
    case CVM_OBJ_BYTES:
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_BYTES, 0, obj, CVM_NONE, 0, (int64_t)((const CvmBytes *)h)->len, 1));
    case CVM_OBJ_BYTEARRAY:
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_BYTES, 0, obj, CVM_NONE, 0, (int64_t)((const CvmByteArray *)h)->len, 1));
    case CVM_OBJ_MEMORYVIEW:
        return cvm_from_obj(iter_alloc(vm, CVM_ITER_BYTES, 0, obj, CVM_NONE, 0, ((const CvmMemoryView *)h)->len, 1));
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
    case CVM_OBJ_GO_PROXY:
        return cvm_proxy_iter(vm, (CvmGoProxy *)h);
    case CVM_OBJ_MAPPINGPROXY:
        return cvm_get_iter(vm, ((const CvmMappingProxy *)h)->mapping);
    case CVM_OBJ_TYPE: {
        const CvmType *t = (const CvmType *)h;
        if (t->metaclass != NULL && t->metaclass != vm->type_type) {
            CvmValue k_iter = cvm_string_new(vm, "__iter__", 8);
            CvmValue iter_fn = cvm_type_lookup_mro_vm(vm, t->metaclass, k_iter);
            cvm_decref(vm, k_iter);
            if (iter_fn != CVM_UNBOUND) {
                return cvm_call_value(vm, iter_fn, &obj, 1, NULL);
            }
        }
        break;
    }
    case CVM_OBJ_INSTANCE: {
        CvmValue k_iter = cvm_string_new(vm, "__iter__", 8);
        CvmValue iter_fn = cvm_type_lookup_mro_vm(vm, ((const CvmInstance *)h)->type, k_iter);
        cvm_decref(vm, k_iter);
        if (iter_fn != CVM_UNBOUND) {
            return cvm_call_value(vm, iter_fn, &obj, 1, NULL);
        }
        if (((const CvmInstance *)h)->base_val != CVM_UNBOUND) {
            return cvm_get_iter(vm, ((const CvmInstance *)h)->base_val);
        }
        {
            /* Sequence-protocol fallback: __getitem__(0..) until IndexError. */
            CvmValue k_gi = cvm_string_new(vm, "__getitem__", 11);
            CvmValue gi_fn = cvm_type_lookup_mro_vm(vm, ((const CvmInstance *)h)->type, k_gi);
            cvm_decref(vm, k_gi);
            if (gi_fn != CVM_UNBOUND) {
                return cvm_from_obj(iter_alloc(vm, CVM_ITER_SEQPROTO, 0, obj, CVM_NONE, 0, 0, 1));
            }
        }
        break;
    }
    default:
        break;
    }
    {
        CvmType *ot = cvm_val_type(vm, obj);
        char otmp[8]; const char *op = "object"; uint32_t ol = 6;
        if (ot != NULL) cvm_str_view(ot->name, otmp, &op, &ol);
        char msg[128];
        snprintf(msg, sizeof(msg), "'%.*s' object is not iterable", (int)(ol < 60 ? ol : 60), op);
        cvm_set_exception(vm, "TypeError", msg);
    }
    return CVM_UNBOUND;
}

CvmValue cvm_deque_iter(CvmVM *vm, CvmValue selfv, bool reversed) {
    CvmValue backing = selfv;
    if (cvm_is_obj(selfv) && cvm_as_obj(selfv)->kind == CVM_OBJ_INSTANCE) {
        backing = ((CvmInstance *)cvm_as_obj(selfv))->base_val;
    }
    if (!cvm_is_obj(backing) || cvm_as_obj(backing)->kind != CVM_OBJ_DEQUE) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'deque' object");
        return CVM_UNBOUND;
    }
    const CvmDeque *dq = (const CvmDeque *)cvm_as_obj(backing);
    return cvm_from_obj(iter_alloc(vm, CVM_ITER_DEQUE, reversed ? 1 : 0, backing, CVM_NONE, 0, (int64_t)dq->version, 1));
}

static CvmValue iter_m_iter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "__iter__() takes no arguments");
        return CVM_UNBOUND;
    }
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue iter_m_next(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_ITER) {
        cvm_set_exception(vm, "TypeError", "__next__() requires an iterator");
        return CVM_UNBOUND;
    }
    bool exhausted = false;
    CvmValue r = cvm_iter_next(vm, args[0], &exhausted);
    if (r == CVM_UNBOUND && exhausted && !vm->exc_pending) {
        cvm_set_exception(vm, "StopIteration", "");
    }
    return r;
}

void cvm_iter_register_methods(CvmVM *vm) {
    if (vm->type_iter == NULL) return;
    struct { const char *name; CvmNativeFn fn; } methods[] = {
        { "__iter__", iter_m_iter },
        { "__next__", iter_m_next },
    };
    for (uint32_t i = 0; i < sizeof(methods) / sizeof(methods[0]); i++) {
        CvmValue k = cvm_string_new(vm, methods[i].name, (uint32_t)strlen(methods[i].name));
        CvmMethodDescr *md = cvm_method_descr_new(vm, methods[i].fn, k, vm->type_iter);
        cvm_dict_set(vm, vm->type_iter->dict, k, cvm_from_obj(md));
        cvm_decref(vm, cvm_from_obj(md));
        cvm_decref(vm, k);
    }
}

static __attribute__((noinline)) CvmValue cvm_iter_next_itertools(CvmVM *vm, CvmIter *it, uint8_t kind, bool *exhausted) {
    switch ((CvmIterKind)kind) {
    case CVM_ITER_CHAIN: {
        for (;;) {
            if (it->extra == CVM_NONE) {
                bool ex = false;
                CvmValue next_iterable = cvm_iter_next(vm, it->target, &ex);
                if (ex) { *exhausted = true; return CVM_UNBOUND; }
                if (next_iterable == CVM_UNBOUND) return CVM_UNBOUND;
                CvmValue inner = cvm_get_iter(vm, next_iterable);
                cvm_decref(vm, next_iterable);
                if (inner == CVM_UNBOUND) return CVM_UNBOUND;
                it->extra = inner;
            }
            bool ex = false;
            CvmValue item = cvm_iter_next(vm, it->extra, &ex);
            if (!ex) return item;
            cvm_decref(vm, it->extra);
            it->extra = CVM_NONE;
        }
    }
    case CVM_ITER_GROUPBY: {
        CvmList *st = (CvmList *)cvm_as_obj(it->target);
        for (;;) {
            if (it->index == 2) {
                *exhausted = true;
                return CVM_UNBOUND;
            }
            if (it->index == 1) {
                if (it->stop > 0) {
                    bool eq = cvm_val_equal_vm(vm, st->items[3], st->items[4]);
                    if (vm->exc_pending) return CVM_UNBOUND;
                    if (eq) {
                        cvm_decref(vm, st->items[2]); st->items[2] = CVM_NONE;
                        cvm_decref(vm, st->items[3]); st->items[3] = CVM_NONE;
                        it->index = 0;
                        continue;
                    }
                }
                break;
            }
            bool ex = false;
            CvmValue val = cvm_iter_next(vm, st->items[0], &ex);
            if (ex) {
                it->index = 2;
                *exhausted = true;
                return CVM_UNBOUND;
            }
            if (val == CVM_UNBOUND) return CVM_UNBOUND;
            CvmValue key;
            if (st->items[1] == CVM_NONE) {
                cvm_incref(val);
                key = val;
            } else {
                key = cvm_call_value(vm, st->items[1], &val, 1, NULL);
                if (key == CVM_UNBOUND && vm->exc_pending) {
                    cvm_decref(vm, val);
                    return CVM_UNBOUND;
                }
            }
            if (it->stop > 0) {
                bool eq = cvm_val_equal_vm(vm, key, st->items[4]);
                if (vm->exc_pending) {
                    cvm_decref(vm, val);
                    cvm_decref(vm, key);
                    return CVM_UNBOUND;
                }
                if (eq) {
                    cvm_decref(vm, val);
                    cvm_decref(vm, key);
                    continue;
                }
            }
            cvm_decref(vm, st->items[2]); st->items[2] = val;
            cvm_decref(vm, st->items[3]); st->items[3] = key;
            it->index = 1;
            break;
        }
        CvmValue new_key = st->items[3];
        cvm_incref(new_key);
        cvm_decref(vm, st->items[4]);
        st->items[4] = new_key;
        it->stop++;
        CvmIter *grouper = iter_alloc(vm, CVM_ITER_GROUPER, 0, cvm_from_obj(it), new_key, 0, it->stop, 0);
        CvmTuple *pair = cvm_tuple_new(vm, 2);
        cvm_incref(new_key);
        pair->items[0] = new_key;
        pair->items[1] = cvm_from_obj(grouper);
        return cvm_from_obj(pair);
    }
    case CVM_ITER_GROUPER: {
        CvmIter *parent = (CvmIter *)cvm_as_obj(it->target);
        if (parent->stop != it->stop || parent->index == 2) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        CvmList *st = (CvmList *)cvm_as_obj(parent->target);
        if (parent->index == 1) {
            bool eq = cvm_val_equal_vm(vm, st->items[3], it->extra);
            if (vm->exc_pending) return CVM_UNBOUND;
            if (!eq) {
                *exhausted = true;
                return CVM_UNBOUND;
            }
            CvmValue val = st->items[2];
            st->items[2] = CVM_NONE;
            cvm_decref(vm, st->items[3]);
            st->items[3] = CVM_NONE;
            parent->index = 0;
            return val;
        }
        bool ex = false;
        CvmValue val = cvm_iter_next(vm, st->items[0], &ex);
        if (ex) {
            parent->index = 2;
            *exhausted = true;
            return CVM_UNBOUND;
        }
        if (val == CVM_UNBOUND) return CVM_UNBOUND;
        CvmValue key;
        if (st->items[1] == CVM_NONE) {
            cvm_incref(val);
            key = val;
        } else {
            key = cvm_call_value(vm, st->items[1], &val, 1, NULL);
            if (key == CVM_UNBOUND && vm->exc_pending) {
                cvm_decref(vm, val);
                return CVM_UNBOUND;
            }
        }
        bool eq = cvm_val_equal_vm(vm, key, it->extra);
        if (vm->exc_pending) {
            cvm_decref(vm, val);
            cvm_decref(vm, key);
            return CVM_UNBOUND;
        }
        if (eq) {
            cvm_decref(vm, key);
            return val;
        }
        cvm_decref(vm, st->items[2]); st->items[2] = val;
        cvm_decref(vm, st->items[3]); st->items[3] = key;
        parent->index = 1;
        *exhausted = true;
        return CVM_UNBOUND;
    }
    case CVM_ITER_REPEAT: {
        if (it->stop >= 0 && it->index >= it->stop) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        it->index++;
        cvm_incref(it->target);
        return it->target;
    }
    case CVM_ITER_PRODUCT: {
        if (it->index < 0) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        const CvmTuple *pools = (const CvmTuple *)cvm_as_obj(it->target);
        uint32_t np = pools->len;
        if (np == 0) {
            it->index = -1;
            return cvm_from_obj(cvm_tuple_new(vm, 0));
        }
        CvmList *idxs = (CvmList *)cvm_as_obj(it->extra);
        CvmTuple *out = cvm_tuple_new(vm, np);
        for (uint32_t i = 0; i < np; i++) {
            const CvmTuple *pool = (const CvmTuple *)cvm_as_obj(pools->items[i]);
            int64_t pos = cvm_as_smi(idxs->items[i]);
            CvmValue v = pool->items[pos];
            cvm_incref(v);
            out->items[i] = v;
        }
        bool done = true;
        for (int64_t i = (int64_t)np - 1; i >= 0; i--) {
            const CvmTuple *pool = (const CvmTuple *)cvm_as_obj(pools->items[i]);
            int64_t next_pos = cvm_as_smi(idxs->items[i]) + 1;
            if (next_pos < (int64_t)pool->len) {
                idxs->items[i] = cvm_from_smi(next_pos);
                done = false;
                break;
            }
            idxs->items[i] = cvm_from_smi(0);
        }
        if (done) it->index = -1;
        return cvm_from_obj(out);
    }
    default:
        *exhausted = true;
        return CVM_UNBOUND;
    }
}

CvmValue cvm_iter_next(CvmVM *vm, CvmValue iter, bool *exhausted) {
    *exhausted = false;
    if (!cvm_is_obj(iter)) {
        cvm_set_exception(vm, "TypeError", "object is not an iterator");
        return CVM_UNBOUND;
    }
    CvmObjHeader *h = cvm_as_obj(iter);
    if (h->kind == CVM_OBJ_GO_PROXY) {
        return cvm_proxy_iternext(vm, (CvmGoProxy *)h, exhausted);
    }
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
        if (((const CvmInstance *)h)->base_val != CVM_UNBOUND) {
            return cvm_iter_next(vm, ((const CvmInstance *)h)->base_val, exhausted);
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
    case CVM_ITER_SEQPROTO: {
        CvmValue k_gi = cvm_string_new(vm, "__getitem__", 11);
        CvmValue gi_fn = cvm_getattr(vm, it->target, k_gi);
        cvm_decref(vm, k_gi);
        if (gi_fn == CVM_UNBOUND) return CVM_UNBOUND;
        CvmValue arg = cvm_from_smi(it->index);
        CvmValue r = cvm_call_value(vm, gi_fn, &arg, 1, NULL);
        cvm_decref(vm, gi_fn);
        if (r == CVM_UNBOUND) {
            if (vm->exc_pending && strcmp(vm->exc_type, "IndexError") == 0) {
                cvm_clear_exception(vm);
                *exhausted = true;
            }
            return CVM_UNBOUND;
        }
        it->index++;
        return r;
    }
    case CVM_ITER_RANGE: {
        int64_t cur = it->index;
        if ((it->step > 0 && cur >= it->stop) || (it->step < 0 && cur <= it->stop)) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        it->index = cur + it->step;
        return cvm_bigint_from_i64(vm, cur);
    }
    case CVM_ITER_ISLICE: {
        /* index = source position, extra = next yield position (SMI),
         * stop = stop position, step = step. */
        int64_t next_yield = cvm_as_smi(it->extra);
        while (it->index < it->stop) {
            bool ex = false;
            CvmValue v = cvm_iter_next(vm, it->target, &ex);
            if (ex) {
                it->index = it->stop;
                *exhausted = true;
                return CVM_UNBOUND;
            }
            if (v == CVM_UNBOUND) {
                return CVM_UNBOUND; /* propagate error */
            }
            int64_t cur = it->index++;
            if (cur >= next_yield) {
                it->extra = cvm_from_smi(next_yield + it->step);
                return v;
            }
            cvm_decref(vm, v);
        }
        *exhausted = true;
        return CVM_UNBOUND;
    }
    case CVM_ITER_BYTES: {
        const uint8_t *bp = NULL; uint32_t blen = 0;
        if (cvm_is_obj(it->target) && cvm_as_obj(it->target)->kind == CVM_OBJ_MEMORYVIEW) {
            const CvmMemoryView *mv = (const CvmMemoryView *)cvm_as_obj(it->target);
            if (mv->released || it->index >= mv->len) { *exhausted = true; return CVM_UNBOUND; }
            uint8_t byte = mv->ptr[it->index * mv->stride];
            it->index++;
            return cvm_from_smi((int64_t)byte);
        }
        if (!cvm_bytes_view(it->target, &bp, &blen) || it->index >= (int64_t)blen) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        uint8_t byte = bp[it->index++];
        return cvm_from_smi((int64_t)byte);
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
    case CVM_ITER_DEQUE: {
        const CvmDeque *dq = (const CvmDeque *)cvm_as_obj(it->target);
        if (dq->version != (uint32_t)it->stop) {
            cvm_set_exception(vm, "RuntimeError", "deque mutated during iteration");
            return CVM_UNBOUND;
        }
        if (it->index >= (int64_t)dq->len) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        uint32_t logical = (sub_kind == 1)
            ? (dq->len - 1U - (uint32_t)it->index)
            : (uint32_t)it->index;
        it->index++;
        CvmValue v = dq->buf[(dq->head + logical) % dq->cap];
        cvm_incref(v);
        return v;
    }
    case CVM_ITER_TUPLE: {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(it->target);
        if (it->index >= (int64_t)t->len) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        CvmValue v = t->items[it->index++];
        cvm_incref(v);
        return v;
    }
    case CVM_ITER_STR: {
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        cvm_str_view(it->target, tmp, &p, &l);
        if (it->index >= (int64_t)l) {
            *exhausted = true;
            return CVM_UNBOUND;
        }
        uint8_t lead = (uint8_t)p[it->index];
        uint32_t clen = 1;
        if ((lead & 0x80U) == 0) clen = 1;
        else if ((lead & 0xE0U) == 0xC0U) clen = 2;
        else if ((lead & 0xF0U) == 0xE0U) clen = 3;
        else if ((lead & 0xF8U) == 0xF0U) clen = 4;
        if (it->index + (int64_t)clen > (int64_t)l) {
            clen = (uint32_t)((int64_t)l - it->index);
        }
        CvmValue ch = cvm_string_new(vm, p + it->index, clen);
        it->index += (int64_t)clen;
        return ch;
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
        uint32_t n = iters->len;
        if (n == 0) { *exhausted = true; return CVM_UNBOUND; }
        CvmTuple *tup = cvm_tuple_new(vm, n);
        for (uint32_t i = 0; i < n; i++) {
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
    case CVM_ITER_DICT_VIEW_REV: {
        const CvmDict *d = (const CvmDict *)cvm_as_obj(it->target);
        if ((int64_t)d->count != it->stop) {
            cvm_set_exception(vm, "RuntimeError", "dictionary changed size during iteration");
            return CVM_UNBOUND;
        }
        uint32_t n = cvm_dict_nentries(d);
        while (it->index < n) {
            int64_t pos = (int64_t)n - 1 - it->index++;
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(d, (uint32_t)pos, &k, &v)) continue;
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
    case CVM_ITER_SENTINEL: {
        CvmValue r = cvm_call_value(vm, it->extra, NULL, 0, NULL);
        if (r == CVM_UNBOUND) {
            /* StopIteration from the callable means exhaustion (CPython
             * callable-iterator semantics; tokenize relies on it). */
            if (vm->exc_pending && vm->type_stop_iteration != NULL &&
                (strcmp(vm->exc_type, "StopIteration") == 0 ||
                 (vm->exc_val != CVM_UNBOUND &&
                  cvm_exc_matches(vm, vm->exc_val, cvm_from_obj(vm->type_stop_iteration))))) {
                cvm_clear_exception(vm);
                *exhausted = true;
            }
            return CVM_UNBOUND;
        }
        bool eq = (r == it->target) || cvm_val_equal_vm(vm, r, it->target);
        if (vm->exc_pending) {
            cvm_decref(vm, r);
            return CVM_UNBOUND;
        }
        if (eq) {
            cvm_decref(vm, r);
            *exhausted = true;
            return CVM_UNBOUND;
        }
        return r;
    }
    case CVM_ITER_MAP: {
        const CvmTuple *iters = (const CvmTuple *)cvm_as_obj(it->target);
        uint32_t n = iters->len;
        CvmValue stack_args[8];
        CvmValue *call_args = (n <= 8) ? stack_args : (CvmValue *)malloc((size_t)n * sizeof(CvmValue));
        if (!call_args) abort();
        uint16_t got = 0;
        for (uint32_t i = 0; i < n; i++) {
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
    case CVM_ITER_CHAIN:
    case CVM_ITER_GROUPBY:
    case CVM_ITER_GROUPER:
    case CVM_ITER_PRODUCT:
    case CVM_ITER_REPEAT:
        return cvm_iter_next_itertools(vm, it, kind, exhausted);
    }
    *exhausted = true;
    return CVM_UNBOUND;
}

/* --- Common Container Helpers (len, in) --- */

static inline int64_t cvm_utf8_char_len(const char *p, uint32_t blen) {
    int64_t n = 0;
    for (uint32_t i = 0; i < blen; i++) {
        if (((uint8_t)p[i] & 0xC0U) != 0x80U) n++;
    }
    return n;
}

int64_t cvm_val_len(CvmVM *vm, CvmValue obj) {
    if (cvm_is_sstr(obj)) {
        char tmp[8];
        cvm_sstr_bytes(obj, tmp);
        return cvm_utf8_char_len(tmp, cvm_sstr_len(obj));
    }
    if (cvm_is_obj(obj)) {
        const CvmObjHeader *h = cvm_as_obj(obj);
        switch ((CvmObjKind)h->kind) {
        case CVM_OBJ_STRING: {
            const CvmString *s = (const CvmString *)h;
            return cvm_utf8_char_len(s->data, s->len);
        }
        case CVM_OBJ_BYTES:     return (int64_t)((const CvmBytes *)h)->len;
        case CVM_OBJ_BYTEARRAY: return (int64_t)((const CvmByteArray *)h)->len;
        case CVM_OBJ_MEMORYVIEW: {
            const CvmMemoryView *mv = (const CvmMemoryView *)h;
            if (mv->released) {
                cvm_set_exception(vm, "ValueError", "operation forbidden on released memoryview object");
                return -1;
            }
            return mv->len;
        }
        case CVM_OBJ_TUPLE:     return (int64_t)((const CvmTuple *)h)->len;
        case CVM_OBJ_LIST:      return (int64_t)((const CvmList *)h)->len;
        case CVM_OBJ_DICT:      return (int64_t)((const CvmDict *)h)->count;
        case CVM_OBJ_DICT_VIEW: return (int64_t)((const CvmDictView *)h)->dict->count;
        case CVM_OBJ_SET:
        case CVM_OBJ_FROZENSET: return (int64_t)((const CvmSet *)h)->count;
        case CVM_OBJ_RANGE:     return cvm_range_len((const CvmRange *)h);
        case CVM_OBJ_MAPPINGPROXY:
            return cvm_val_len(vm, ((const CvmMappingProxy *)h)->mapping);
        case CVM_OBJ_GO_PROXY:
            return cvm_proxy_len(vm, (CvmGoProxy *)h);
        case CVM_OBJ_TYPE: {
            const CvmType *t = (const CvmType *)h;
            if (t->metaclass != NULL && t->metaclass != vm->type_type) {
                CvmValue k = cvm_string_new(vm, "__len__", 7);
                CvmValue fn = cvm_type_lookup_mro(t->metaclass, k);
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
            }
            break;
        }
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
            if (((const CvmInstance *)h)->base_val != CVM_UNBOUND) {
                return cvm_val_len(vm, ((const CvmInstance *)h)->base_val);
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
    case CVM_OBJ_GO_PROXY:
        return cvm_proxy_contains(vm, (CvmGoProxy *)h, item, err);
    case CVM_OBJ_DICT: {
        if (dict_key_unhashable(item)) {
            *err = true;
            cvm_set_exception(vm, "TypeError", "unhashable type");
            return false;
        }
        CvmValue dummy = CVM_UNBOUND;
        if (cvm_is_sstr(item) || (cvm_is_obj(item) && cvm_as_obj(item)->kind == CVM_OBJ_STRING)) {
            return cvm_dict_get_str((CvmDict *)h, item, &dummy);
        }
        return cvm_dict_get((CvmDict *)h, item, &dummy);
    }
    case CVM_OBJ_DICT_VIEW: {
        const CvmDictView *dv = (const CvmDictView *)h;
        if (dv->hdr.aux == CVM_DICT_VIEW_KEYS) {
            if (dict_key_unhashable(item)) {
                *err = true;
                cvm_set_exception(vm, "TypeError", "unhashable type");
                return false;
            }
            CvmValue dummy = CVM_UNBOUND;
            return cvm_dict_get(dv->dict, item, &dummy);
        }
        if (dv->hdr.aux == CVM_DICT_VIEW_VALUES) {
            uint32_t n = cvm_dict_nentries(dv->dict);
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                if (cvm_dict_entry_at_idx(dv->dict, i, &k, &v) && cvm_val_equal_vm(vm, v, item)) return true;
            }
            return false;
        }
        if (cvm_is_obj(item) && cvm_as_obj(item)->kind == CVM_OBJ_TUPLE && ((const CvmTuple *)cvm_as_obj(item))->len == 2) {
            const CvmTuple *t = (const CvmTuple *)cvm_as_obj(item);
            if (dict_key_unhashable(t->items[0])) {
                *err = true;
                cvm_set_exception(vm, "TypeError", "unhashable type");
                return false;
            }
            CvmValue v = CVM_UNBOUND;
            return cvm_dict_get(dv->dict, t->items[0], &v) && cvm_val_equal_vm(vm, v, t->items[1]);
        }
        return false;
    }
    case CVM_OBJ_BYTES:
    case CVM_OBJ_BYTEARRAY: {
        const uint8_t *hs = NULL;
        uint32_t hl = 0;
        if (h->kind == CVM_OBJ_BYTES) {
            const CvmBytes *bs = (const CvmBytes *)h;
            hs = bs->data; hl = bs->len;
        } else {
            const CvmByteArray *ba = (const CvmByteArray *)h;
            hs = ba->data; hl = ba->len;
        }
        int64_t iv = 0;
        if (cvm_val_as_i64(item, &iv)) {
            if (iv < 0 || iv > 255) {
                *err = true;
                cvm_set_exception(vm, "ValueError", "byte must be in range(0, 256)");
                return false;
            }
            for (uint32_t i = 0; i < hl; i++) if (hs[i] == (uint8_t)iv) return true;
            return false;
        }
        const uint8_t *ip = NULL;
        uint32_t il = 0;
        if (!cvm_bytes_view(item, &ip, &il)) {
            *err = true;
            cvm_set_exception(vm, "TypeError", "a bytes-like object is required");
            return false;
        }
        if (il == 0) return true;
        if (il > hl) return false;
        for (uint32_t i = 0; i + il <= hl; i++) {
            if (memcmp(hs + i, ip, il) == 0) return true;
        }
        return false;
    }
    case CVM_OBJ_SET:
    case CVM_OBJ_FROZENSET:
        return cvm_set_contains((const CvmSet *)h, item);
    case CVM_OBJ_LIST: {
        const CvmList *lst = (const CvmList *)h;
        bool item_is_str = cvm_is_sstr(item) ||
                           (cvm_is_obj(item) && cvm_as_obj(item)->kind == CVM_OBJ_STRING);
        for (uint32_t i = 0; i < lst->len; i++) {
            CvmValue cur = lst->items[i];
            if (cur == item && (!cvm_is_obj(cur) || cvm_as_obj(cur)->kind != CVM_OBJ_FLOAT)) {
                return true;
            }
            if (item_is_str && cvm_is_sstr(item) && cvm_is_sstr(cur)) {
                continue;
            }
            if (cvm_val_equal_vm(vm, cur, item)) return true;
        }
        return false;
    }
    case CVM_OBJ_TUPLE: {
        const CvmTuple *t = (const CvmTuple *)h;
        bool item_is_str = cvm_is_sstr(item) ||
                           (cvm_is_obj(item) && cvm_as_obj(item)->kind == CVM_OBJ_STRING);
        for (uint32_t i = 0; i < t->len; i++) {
            CvmValue cur = t->items[i];
            if (cur == item && (!cvm_is_obj(cur) || cvm_as_obj(cur)->kind != CVM_OBJ_FLOAT)) {
                return true;
            }
            if (item_is_str && cvm_is_sstr(item) && cvm_is_sstr(cur)) {
                continue;
            }
            if (cvm_val_equal_vm(vm, cur, item)) return true;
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
        if (cvm_is_obj(container) && cvm_as_obj(container)->kind == CVM_OBJ_TYPE) {
            const CvmType *t = (const CvmType *)cvm_as_obj(container);
            if (t->metaclass != NULL && t->metaclass != vm->type_type) {
                CvmValue kc = cvm_string_new(vm, "__contains__", 12);
                CvmValue cf = cvm_type_lookup_mro(t->metaclass, kc);
                cvm_decref(vm, kc);
                if (cf != CVM_UNBOUND) {
                    CvmValue cargs[2] = { container, item };
                    CvmValue cr = cvm_call_value(vm, cf, cargs, 2, NULL);
                    if (cr == CVM_UNBOUND && vm->exc_pending) { *err = true; return false; }
                    bool res = cvm_val_truthy(cr);
                    cvm_decref(vm, cr);
                    return res;
                }
            }
        }
        if (cvm_is_obj(container) && cvm_as_obj(container)->kind == CVM_OBJ_INSTANCE) {
            const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(container);
            CvmValue cf = inst->type->cached_contains_fn;
            if (cf == CVM_NONE) {
                cf = cvm_type_lookup_mro(inst->type, vm->str___contains__);
            }
            if (cf != CVM_UNBOUND) {
                CvmValue cargs[2] = { container, item };
                CvmValue cr = cvm_call_value(vm, cf, cargs, 2, NULL);
                if (cr == CVM_UNBOUND && vm->exc_pending) { *err = true; return false; }
                bool t = cvm_val_truthy(cr);
                cvm_decref(vm, cr);
                return t;
            }
            if (inst->base_val != CVM_UNBOUND) {
                return cvm_val_contains(vm, inst->base_val, item, err);
            }
        }
        CvmValue it = cvm_get_iter(vm, container);
        if (it == CVM_UNBOUND) { *err = true; return false; }
        for (;;) {
            bool ex = false;
            CvmValue cur = cvm_iter_next(vm, it, &ex);
            if (ex) { cvm_decref(vm, it); return false; }
            if (cur == CVM_UNBOUND) { cvm_decref(vm, it); *err = true; return false; }
            bool eq = cvm_val_equal_vm(vm, cur, item);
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
    if (argc == 2) {
        /* iter(callable, sentinel): call until the sentinel is returned. */
        CvmValue f = args[0];
        bool callable_ok = false;
        if (cvm_is_obj(f)) {
            uint8_t k = cvm_as_obj(f)->kind;
            if (k == CVM_OBJ_FUNC || k == CVM_OBJ_BUILTIN_FN || k == CVM_OBJ_METHOD_DESCR ||
                k == CVM_OBJ_BOUND_METHOD || k == CVM_OBJ_TYPE ||
                k == CVM_OBJ_PARTIAL || k == CVM_OBJ_LRU_CACHE) {
                callable_ok = true;
            } else if (k == CVM_OBJ_GO_PROXY) {
                callable_ok = cvm_proxy_callable(vm, (CvmGoProxy *)cvm_as_obj(f));
            } else if (k == CVM_OBJ_INSTANCE) {
                CvmValue ck = cvm_string_new(vm, "__call__", 8);
                callable_ok = cvm_type_lookup_mro(((const CvmInstance *)cvm_as_obj(f))->type, ck) != CVM_UNBOUND;
                cvm_decref(vm, ck);
            }
        }
        if (!callable_ok) {
            cvm_set_exception(vm, "TypeError", "iter(v, w): v must be callable");
            return CVM_UNBOUND;
        }
        CvmIter *it = iter_alloc(vm, CVM_ITER_SENTINEL, 0, args[1], args[0], 0, 0, 0);
        return cvm_from_obj(it);
    }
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
        /* Direct next() must preserve StopIteration.value: the exhausted
         * protocol leaves the generator's parked return value in place,
         * so take it here and materialize a real StopIteration carrying
         * it (matching CPython; send() already does this). */
        CvmValue rv = CVM_UNBOUND;
        bool has_rv = false;
        if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_GEN) {
            has_rv = cvm_gen_take_return((CvmGenerator *)cvm_as_obj(args[0]), &rv);
        }
        if (argc == 2) {
            if (has_rv) cvm_decref(vm, rv);
            cvm_incref(args[1]);
            return args[1];
        }
        if (has_rv) {
            cvm_raise_stop_iteration(vm, rv);
            cvm_decref(vm, rv);
        } else {
            cvm_set_exception(vm, "StopIteration", "");
        }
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

__attribute__((noinline))
static void cvm_hash_type_error(CvmVM *vm, CvmValue v) {
    char buf[128];
    CvmType *tp = cvm_val_type(vm, v);
    if (tp != NULL) {
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        if (cvm_str_view(tp->name, tmp, &p, &l)) {
            snprintf(buf, sizeof(buf), "unhashable type: '%.*s'", (int)(l < 80 ? l : 80), p);
            cvm_set_exception(vm, "TypeError", buf);
            return;
        }
    }
    cvm_set_exception(vm, "TypeError", "unhashable type");
}

static CvmValue bi_hash(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "hash() takes exactly one argument");
        return CVM_UNBOUND;
    }
    if (cvm_is_obj(args[0])) {
        uint8_t k = cvm_as_obj(args[0])->kind;
        if (k == CVM_OBJ_GO_PROXY) {
            int64_t h = cvm_proxy_hash(vm, (CvmGoProxy *)cvm_as_obj(args[0]));
            if (vm->exc_pending) return CVM_UNBOUND;
            return cvm_int_from_i64(vm, h);
        }
        if (k == CVM_OBJ_INSTANCE) {
            CvmInstance *inst = (CvmInstance *)cvm_as_obj(args[0]);
            CvmValue kh = cvm_string_new(vm, "__hash__", 8);
            CvmValue hfn = cvm_type_lookup_mro(inst->type, kh);
            cvm_decref(vm, kh);
            if (hfn == CVM_NONE) {
                cvm_hash_type_error(vm, args[0]);
                return CVM_UNBOUND;
            }
            if (hfn != CVM_UNBOUND &&
                !(cvm_is_obj(hfn) && cvm_as_obj(hfn)->kind == CVM_OBJ_METHOD_DESCR &&
                  ((CvmMethodDescr *)cvm_as_obj(hfn))->owner_type == vm->type_object)) {
                CvmValue hargs[1] = { args[0] };
                return cvm_call_value(vm, hfn, hargs, 1, NULL);
            }
            CvmValue prox = cvm_proxy_base_of(args[0]);
            if (prox != CVM_UNBOUND) {
                int64_t h = cvm_proxy_hash(vm, (CvmGoProxy *)cvm_as_obj(prox));
                if (vm->exc_pending) return CVM_UNBOUND;
                return cvm_int_from_i64(vm, h);
            }
            if (inst->base_val != CVM_UNBOUND) {
                return cvm_from_smi((int64_t)(int32_t)cvm_val_hash_vm(vm, inst->base_val));
            }
        }
        if (dict_key_unhashable(args[0])) {
            cvm_hash_type_error(vm, args[0]);
            return CVM_UNBOUND;
        }
    }
    return cvm_from_smi((int64_t)(int32_t)cvm_val_hash_vm(vm, args[0]));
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
    if (cvm_is_obj(args[0])) {
        uint8_t kind = cvm_as_obj(args[0])->kind;
        CvmValue kabs = cvm_string_new(vm, "__abs__", 7);
        if (kind != CVM_OBJ_GO_PROXY) {
            CvmType *t = cvm_val_type(vm, args[0]);
            if (t != NULL) {
                CvmValue fn = cvm_type_lookup_mro(t, kabs);
                if (fn != CVM_UNBOUND) {
                    cvm_decref(vm, kabs);
                    return cvm_call_value(vm, fn, args, 1, NULL);
                }
            }
        }
        CvmValue prox = (kind == CVM_OBJ_GO_PROXY) ? args[0] : cvm_proxy_base_of(args[0]);
        if (prox != CVM_UNBOUND) {
            CvmValue fn = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(prox), kabs);
            cvm_decref(vm, kabs);
            if (fn == CVM_UNBOUND) {
                if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") == 0) {
                    cvm_clear_exception(vm);
                } else if (vm->exc_pending) {
                    return CVM_UNBOUND;
                }
            } else {
                CvmValue res = cvm_call_value(vm, fn, NULL, 0, NULL);
                cvm_decref(vm, fn);
                return res;
            }
        } else {
            cvm_decref(vm, kabs);
        }
    }
    cvm_set_exception(vm, "TypeError", "bad operand type for abs()");
    return CVM_UNBOUND;
}

CVM_COLD_HELPER int cvm_proxy_cmp_three_way(CvmVM *vm, CvmValue a, CvmValue b, bool *handled, bool *err);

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
        if ((ka == CVM_OBJ_BYTES || ka == CVM_OBJ_BYTEARRAY) &&
            (kb == CVM_OBJ_BYTES || kb == CVM_OBJ_BYTEARRAY)) {
            const uint8_t *ba = NULL, *bb = NULL; uint32_t bla = 0, blb = 0;
            cvm_bytes_view(a, &ba, &bla);
            cvm_bytes_view(b, &bb, &blb);
            return cvm_bytes_cmp(ba, bla, bb, blb);
        }
        if (ka == CVM_OBJ_TUPLE && kb == CVM_OBJ_TUPLE) {
            return cvm_tuple_richcmp(vm, (const CvmTuple *)cvm_as_obj(a), (const CvmTuple *)cvm_as_obj(b), err);
        }
        if (ka == CVM_OBJ_LIST && kb == CVM_OBJ_LIST) {
            return cvm_list_richcmp(vm, (const CvmList *)cvm_as_obj(a), (const CvmList *)cvm_as_obj(b), err);
        }
    }
    if ((cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY) ||
        (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY)) {
        bool handled = false;
        int c = cvm_proxy_cmp_three_way(vm, a, b, &handled, err);
        if (*err || handled) return c;
    }
    {
        bool a_inst = cvm_is_obj(a) &&
            (cvm_as_obj(a)->kind == CVM_OBJ_INSTANCE || cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY);
        bool b_inst = cvm_is_obj(b) &&
            (cvm_as_obj(b)->kind == CVM_OBJ_INSTANCE || cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY);
        if (a_inst || b_inst) {
            /* Instance rich comparison via __lt__/__gt__/__eq__ dunders and reflected
             * __gt__/__lt__, mirroring cvm_instance_richcmp in the VM compare path. */
            CvmType *ta = cvm_val_type(vm, a);
            CvmType *tb = cvm_val_type(vm, b);
            const char *names[3] = { "__lt__", "__gt__", "__eq__" };
            bool any_tried = false;
            for (int step = 0; step < 3; step++) {
                CvmValue k = cvm_string_new(vm, names[step], (uint32_t)strlen(names[step]));
                CvmValue fn = (ta != NULL) ? cvm_type_lookup_mro(ta, k) : CVM_UNBOUND;
                cvm_decref(vm, k);
                if (fn == CVM_UNBOUND) continue;
                CvmValue cargs[2] = { a, b };
                CvmValue r = cvm_call_value(vm, fn, cargs, 2, NULL);
                if (r == CVM_UNBOUND) { *err = true; return 0; }
                if (r == CVM_NOT_IMPL) { cvm_decref(vm, r); continue; }
                any_tried = true;
                bool t = cvm_val_truthy_full(vm, r);
                cvm_decref(vm, r);
                if (vm->exc_pending) { *err = true; return 0; }
                if (step == 0 && t) return -1;
                if (step == 1 && t) return 1;
                if (step == 2) return t ? 0 : 1;
            }
            /* Reflected __gt__ on the right operand's type (a < b iff b > a). */
            {
                CvmValue k = cvm_string_new(vm, "__gt__", 6);
                CvmValue fn = (tb != NULL) ? cvm_type_lookup_mro(tb, k) : CVM_UNBOUND;
                cvm_decref(vm, k);
                if (fn != CVM_UNBOUND) {
                    CvmValue cargs[2] = { b, a };
                    CvmValue r = cvm_call_value(vm, fn, cargs, 2, NULL);
                    if (r == CVM_UNBOUND) { *err = true; return 0; }
                    if (r != CVM_NOT_IMPL) {
                        any_tried = true;
                        bool t = cvm_val_truthy_full(vm, r);
                        cvm_decref(vm, r);
                        if (vm->exc_pending) { *err = true; return 0; }
                        if (t) return -1;
                    } else {
                        cvm_decref(vm, r);
                    }
                }
            }
            /* Reflected __lt__ on the right operand's type (a > b iff b < a). */
            {
                CvmValue k = cvm_string_new(vm, "__lt__", 6);
                CvmValue fn = (tb != NULL) ? cvm_type_lookup_mro(tb, k) : CVM_UNBOUND;
                cvm_decref(vm, k);
                if (fn != CVM_UNBOUND) {
                    CvmValue cargs[2] = { b, a };
                    CvmValue r = cvm_call_value(vm, fn, cargs, 2, NULL);
                    if (r == CVM_UNBOUND) { *err = true; return 0; }
                    if (r != CVM_NOT_IMPL) {
                        any_tried = true;
                        bool t = cvm_val_truthy_full(vm, r);
                        cvm_decref(vm, r);
                        if (vm->exc_pending) { *err = true; return 0; }
                        return t ? 1 : 0;
                    }
                    cvm_decref(vm, r);
                }
            }
            if (any_tried) {
                return 0;
            }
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
    if (argc < 1 || argc > 2) {
        cvm_set_exception(vm, "TypeError", "sum() expected 1 or 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue acc = (argc == 2) ? args[1] : cvm_from_smi(0);
    if (kw != NULL && kw->count > 0) {
        if (kw->count > 1) {
            cvm_set_exception(vm, "TypeError", "sum() takes at most 1 keyword argument");
            return CVM_UNBOUND;
        }
        CvmValue k_start = cvm_string_new(vm, "start", 5);
        CvmValue kw_start = CVM_UNBOUND;
        bool found = cvm_dict_get_str(kw, k_start, &kw_start);
        cvm_decref(vm, k_start);
        if (!found) {
            cvm_set_exception(vm, "TypeError", "sum() got an unexpected keyword argument");
            return CVM_UNBOUND;
        }
        if (argc == 2) {
            cvm_set_exception(vm, "TypeError", "sum() got multiple values for argument 'start'");
            return CVM_UNBOUND;
        }
        acc = kw_start;
        cvm_incref(acc);
    } else {
        cvm_incref(acc);
    }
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
            /* Generic path: CPython rejects summing str/bytes/bytearray
             * when accumulator and item share that type, and otherwise
             * falls back to PyNumber_Add for any operand types (lists,
             * tuples, instances with __add__/__radd__, proxies, ...). */
            uint8_t acc_kind = cvm_is_obj(acc) ? cvm_as_obj(acc)->kind : 0;
            uint8_t item_kind = cvm_is_obj(item) ? cvm_as_obj(item)->kind : 0;
            bool acc_str = cvm_is_sstr(acc) || acc_kind == CVM_OBJ_STRING;
            bool item_str = cvm_is_sstr(item) || item_kind == CVM_OBJ_STRING;
            const char *sum_msg = NULL;
            if (acc_str && item_str) {
                sum_msg = "sum() can't sum strings [use ''.join(seq) instead]";
            } else if (acc_kind == CVM_OBJ_BYTES && item_kind == CVM_OBJ_BYTES) {
                sum_msg = "sum() can't sum bytes [use b''.join(seq) instead]";
            } else if (acc_kind == CVM_OBJ_BYTEARRAY && item_kind == CVM_OBJ_BYTEARRAY) {
                sum_msg = "sum() can't sum bytearray [use b''.join(seq) instead]";
            }
            if (sum_msg != NULL) {
                cvm_decref(vm, item);
                cvm_decref(vm, acc);
                cvm_decref(vm, it);
                cvm_set_exception(vm, "TypeError", sum_msg);
                return CVM_UNBOUND;
            }
            next = cvm_add_slow(vm, acc, item); /* consumes both operands */
            if (next == CVM_UNBOUND) {
                cvm_decref(vm, it);
                if (!vm->exc_pending) {
                    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for + in sum()");
                }
                return CVM_UNBOUND;
            }
            acc = next;
            continue;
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
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "ord() expected a character");
        return CVM_UNBOUND;
    }
    /* bytes/bytearray of length 1 */
    {
        const uint8_t *bp = NULL;
        uint32_t bl = 0;
        if (cvm_bytes_view(args[0], &bp, &bl)) {
            if (bl != 1) {
                char buf[96];
                snprintf(buf, sizeof(buf), "ord() expected a character, but string of length %u found", bl);
                cvm_set_exception(vm, "TypeError", buf);
                return CVM_UNBOUND;
            }
            return cvm_from_smi((int64_t)bp[0]);
        }
    }
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (!cvm_str_view(args[0], tmp, &p, &l)) {
        cvm_set_exception(vm, "TypeError", "ord() expected string of length 1, but int found");
        return CVM_UNBOUND;
    }
    /* count codepoints */
    int64_t ncp = 0;
    for (uint32_t i = 0; i < l; i++) {
        if (((uint8_t)p[i] & 0xC0U) != 0x80U) ncp++;
    }
    if (ncp != 1) {
        char buf[96];
        snprintf(buf, sizeof(buf), "ord() expected a character, but string of length %lld found",
                 (long long)ncp);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    uint8_t c = (uint8_t)p[0];
    uint32_t cp;
    if (c < 0x80) cp = c;
    else if ((c & 0xE0) == 0xC0 && l >= 2) cp = ((uint32_t)(c & 0x1F) << 6) | (uint32_t)((uint8_t)p[1] & 0x3F);
    else if ((c & 0xF0) == 0xE0 && l >= 3) cp = ((uint32_t)(c & 0x0F) << 12) | ((uint32_t)((uint8_t)p[1] & 0x3F) << 6) | (uint32_t)((uint8_t)p[2] & 0x3F);
    else if ((c & 0xF8) == 0xF0 && l >= 4) cp = ((uint32_t)(c & 0x07) << 18) | ((uint32_t)((uint8_t)p[1] & 0x3F) << 12) | ((uint32_t)((uint8_t)p[2] & 0x3F) << 6) | (uint32_t)((uint8_t)p[3] & 0x3F);
    else cp = c;
    return cvm_from_smi((int64_t)cp);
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

static bool bi_to_double(CvmValue v, double *out) {
    if (cvm_is_int_like(v)) {
        *out = cvm_int_to_double(v);
        return true;
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_FLOAT) {
        *out = ((const CvmFloat *)cvm_as_obj(v))->val;
        return true;
    }
    return false;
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
    /* __divmod__ / __rdivmod__ slot dispatch (Fraction, Decimal, custom). */
    for (int side = 0; side < 2; side++) {
        CvmValue target = (side == 0) ? args[0] : args[1];
        if (!cvm_is_obj(target)) continue;
        CvmType *t = cvm_val_type(vm, target);
        if (t == NULL) continue;
        const char *slot_name = (side == 0) ? "__divmod__" : "__rdivmod__";
        CvmValue k = cvm_string_new(vm, slot_name, (uint32_t)strlen(slot_name));
        CvmValue fn = cvm_type_lookup_mro(t, k);
        cvm_decref(vm, k);
        if (fn == CVM_UNBOUND) continue;
        CvmValue call_args[2] = { args[0], args[1] };
        if (side == 1) {
            call_args[0] = args[1];
            call_args[1] = args[0];
        }
        CvmValue r = cvm_call_value(vm, fn, call_args, 2, NULL);
        if (r == CVM_UNBOUND) return CVM_UNBOUND;
        if (r != CVM_NOT_IMPL) return r;
        cvm_decref(vm, r);
    }
    {
        double da = 0.0, db = 0.0;
        if (bi_to_double(args[0], &da) && bi_to_double(args[1], &db)) {
            if (db == 0.0) {
                cvm_set_exception(vm, "ZeroDivisionError", "float divmod()");
                return CVM_UNBOUND;
            }
            double qd = da / db;
            if (qd > -9.0e18 && qd < 9.0e18) {
                double trunc_q = (double)(int64_t)qd;
                if (trunc_q > qd) trunc_q -= 1.0;
                qd = trunc_q;
            }
            double rd = da - qd * db;
            CvmTuple *t = cvm_tuple_new(vm, 2);
            t->items[0] = cvm_float_new(vm, qd);
            t->items[1] = cvm_float_new(vm, rd);
            return cvm_from_obj(t);
        }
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
    if (mod == CVM_NONE) {
        cvm_incref(args[0]);
        cvm_incref(args[1]);
        return cvm_pow_slow(vm, args[0], args[1]);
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
    if (cvm_is_obj(args[0]) && !cvm_is_int_like(args[0]) &&
        !(cvm_as_obj(args[0])->kind == CVM_OBJ_FLOAT)) {
        CvmValue kr = cvm_string_new_ascii(vm, "__round__", 9);
        CvmValue fn = cvm_getattr(vm, args[0], kr);
        cvm_decref(vm, kr);
        if (fn != CVM_UNBOUND) {
            CvmValue r = cvm_call_value(vm, fn, argc == 2 ? &args[1] : NULL, argc == 2 ? 1 : 0, NULL);
            cvm_decref(vm, fn);
            return r;
        }
        if (vm->exc_pending) {
            if (strcmp(vm->exc_type, "AttributeError") != 0) return CVM_UNBOUND;
            cvm_clear_exception(vm);
        }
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
        k == CVM_OBJ_BOUND_METHOD || k == CVM_OBJ_TYPE ||
        k == CVM_OBJ_PARTIAL || k == CVM_OBJ_LRU_CACHE) {
        return CVM_TRUE;
    }
    if (k == CVM_OBJ_GO_PROXY) {
        return cvm_from_bool(cvm_proxy_callable(vm, (CvmGoProxy *)cvm_as_obj(args[0])));
    }
    if (k == CVM_OBJ_INSTANCE) {
        CvmValue ck = cvm_string_new(vm, "__call__", 8);
        bool has = cvm_type_lookup_mro(((const CvmInstance *)cvm_as_obj(args[0]))->type, ck) != CVM_UNBOUND;
        cvm_decref(vm, ck);
        return cvm_from_bool(has);
    }
    return CVM_FALSE;
}

/* Materialize the innermost Python frame's locals as a dict (owned ref).
 * Optimized function frames keep locals in the fast array, so a snapshot
 * dict is built from varnames (+ freevars); module/class-body frames
 * return their live namespace dict. */
__attribute__((noinline))
CvmDict *cvm_frame_locals_dict(CvmVM *vm) {
    if (vm->fp == 0) {
        cvm_incref(cvm_from_obj(vm->globals));
        return vm->globals;
    }
    CvmCallFrame *f = &vm->frames[vm->fp - 1];
    if (f->locals_dict != NULL) {
        cvm_incref(cvm_from_obj(f->locals_dict));
        return f->locals_dict;
    }
    const CvmCodeObject *code = f->code;
    if (code == NULL || (code->co_flags & (CVM_CO_OPTIMIZED | CVM_CO_NEWLOCALS)) !=
                             (CVM_CO_OPTIMIZED | CVM_CO_NEWLOCALS) ||
        vm->active_locals == NULL) {
        CvmDict *g = (f->globals != NULL) ? f->globals : vm->globals;
        cvm_incref(cvm_from_obj(g));
        return g;
    }
    CvmDict *d = cvm_dict_new(vm, 8);
    uint32_t n = code->varnames_len;
    if (code->num_locals > 0 && n > code->num_locals) n = code->num_locals;
    for (uint32_t i = 0; i < n; i++) {
        CvmValue v = vm->active_locals[i];
        if (v == CVM_UNBOUND) continue;
        cvm_dict_set(vm, d, code->varnames[i], v);
        if (vm->exc_pending) {
            cvm_clear_exception(vm);
            break;
        }
    }
    if (f->cells != NULL) {
        /* Cell variables live in f->cells[0 .. cellvars_len); CPython's
         * function-scope locals() exposes them (e.g. a closure variable that
         * is referenced by a nested function). Each cell is a boxed CvmCell,
         * so unwrap cell->val rather than inserting the cell object. */
        for (uint32_t i = 0; i < code->cellvars_len; i++) {
            if (i >= f->num_cells) break;
            CvmValue cv = f->cells[i];
            if (!cvm_is_obj(cv) || cvm_as_obj(cv)->kind != CVM_OBJ_CELL) continue;
            CvmValue v = ((CvmCell *)cvm_as_obj(cv))->val;
            if (v == CVM_UNBOUND) continue;
            cvm_dict_set(vm, d, code->cellvars[i], v);
            if (vm->exc_pending) {
                cvm_clear_exception(vm);
                break;
            }
        }
        for (uint32_t j = 0; j < code->freevars_len; j++) {
            uint32_t idx = code->cellvars_len + j;
            if (idx >= f->num_cells) break;
            CvmValue cv = f->cells[idx];
            CvmValue v = cvm_is_obj(cv) && cvm_as_obj(cv)->kind == CVM_OBJ_CELL
                             ? ((CvmCell *)cvm_as_obj(cv))->val
                             : cv;
            if (v == CVM_UNBOUND) continue;
            cvm_dict_set(vm, d, code->freevars[j], v);
            if (vm->exc_pending) {
                cvm_clear_exception(vm);
                break;
            }
        }
    }
    return d;
}

static CvmValue bi_vars(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc == 0) {
        return cvm_from_obj(cvm_frame_locals_dict(vm));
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
        if (h->kind == CVM_OBJ_PARTIAL) {
            CvmPartial *p = (CvmPartial *)h;
            if (p->attrs == NULL) p->attrs = cvm_dict_new(vm, 4);
            cvm_incref(cvm_from_obj(p->attrs));
            return cvm_from_obj(p->attrs);
        }
        if (h->kind == CVM_OBJ_LRU_CACHE) {
            CvmLRUCache *c = (CvmLRUCache *)h;
            if (c->attrs == NULL) c->attrs = cvm_dict_new(vm, 8);
            cvm_incref(cvm_from_obj(c->attrs));
            return cvm_from_obj(c->attrs);
        }
    }
    cvm_set_exception(vm, "TypeError", "vars() argument must have __dict__ attribute");
    return CVM_UNBOUND;
}

static CvmValue bi_dir(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmSet *names = cvm_set_new(vm, 16, false);
    if (argc == 0) {
        CvmDict *ld = cvm_frame_locals_dict(vm);
        uint32_t n = cvm_dict_nentries(ld);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (cvm_dict_entry_at_idx(ld, i, &k, &v)) cvm_set_add(vm, names, k);
        }
        cvm_decref(vm, cvm_from_obj(ld));
    } else {
        /* Custom __dir__: CPython dir() delegates to it (sorted result).
         * Modules define a no-arg __dir__ in their dict; instances/classes
         * use the type's __dir__ method (excluding object's default). */
        {
            CvmValue kdir2 = cvm_string_new(vm, "__dir__", 7);
            CvmValue dir_fn = CVM_UNBOUND;
            bool dir_owned = false;
            bool dir_noargs = false;
            if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_MODULE) {
                CvmModule *mod2 = (CvmModule *)cvm_as_obj(args[0]);
                if (mod2->dict != NULL && cvm_dict_get(mod2->dict, kdir2, &dir_fn)) {
                    cvm_incref(dir_fn);
                    dir_owned = true;
                    dir_noargs = true;
                }
            } else {
                CvmType *otp = cvm_val_type(vm, args[0]);
                if (otp != NULL) {
                    dir_fn = cvm_type_lookup_mro(otp, kdir2);
                    if (dir_fn != CVM_UNBOUND && cvm_is_obj(dir_fn) &&
                        cvm_as_obj(dir_fn)->kind == CVM_OBJ_METHOD_DESCR &&
                        ((const CvmMethodDescr *)cvm_as_obj(dir_fn))->owner_type == vm->type_object) {
                        dir_fn = CVM_UNBOUND;
                    }
                }
            }
            cvm_decref(vm, kdir2);
            if (dir_fn != CVM_UNBOUND) {
                CvmValue r = dir_noargs ? cvm_call_value(vm, dir_fn, NULL, 0, NULL)
                                        : cvm_call_value(vm, dir_fn, args, 1, NULL);
                if (dir_owned) cvm_decref(vm, dir_fn);
                cvm_decref(vm, cvm_from_obj(names));
                if (r == CVM_UNBOUND) return CVM_UNBOUND;
                if (!cvm_is_obj(r) || cvm_as_obj(r)->kind != CVM_OBJ_LIST) {
                    cvm_decref(vm, r);
                    cvm_set_exception(vm, "TypeError", "__dir__() must return a list");
                    return CVM_UNBOUND;
                }
                CvmValue sr = bi_sorted(vm, &r, 1, NULL);
                cvm_decref(vm, r);
                return sr;
            }
        }
        /* Modules: dir() returns the module dict keys only (CPython
         * module __dir__ semantics), unless the module defines __dir__. */
        bool is_module_plain = false;
        if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_MODULE) {
            CvmModule *mod = (CvmModule *)cvm_as_obj(args[0]);
            CvmValue kdir = cvm_string_new(vm, "__dir__", 7);
            CvmValue dv = CVM_UNBOUND;
            bool has_dir = (mod->dict != NULL && cvm_dict_get(mod->dict, kdir, &dv));
            cvm_decref(vm, kdir);
            is_module_plain = !has_dir;
        }
        /* Type objects: walk the class's own MRO (CPython type.__dir__
         * semantics; metaclass attributes are not included). */
        bool obj_is_type = cvm_is_obj(args[0]) &&
                           cvm_as_obj(args[0])->kind == CVM_OBJ_TYPE;
        CvmType *tp = obj_is_type ? (CvmType *)cvm_as_obj(args[0])
                                  : cvm_val_type(vm, args[0]);
        if (!is_module_plain && tp != NULL && tp->mro != NULL) {
            for (uint32_t m = 0; m < tp->mro->len; m++) {
                CvmType *mt = (CvmType *)cvm_as_obj(tp->mro->items[m]);
                if (mt->dict != NULL) {
                    uint32_t n = cvm_dict_nentries(mt->dict);
                    for (uint32_t i = 0; i < n; i++) {
                        CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                        if (cvm_dict_entry_at_idx(mt->dict, i, &k, &v)) {
                            /* CPython keeps __qualname__ out of type dicts
                             * (tp_qualname slot); dir() must not list it. */
                            if (obj_is_type) {
                                char qt[8]; const char *qp = NULL; uint32_t ql = 0;
                                if (cvm_str_view(k, qt, &qp, &ql) && ql == 12 &&
                                    memcmp(qp, "__qualname__", 12) == 0) continue;
                            }
                            cvm_set_add(vm, names, k);
                        }
                    }
                }
            }
        }
        if (obj_is_type) {
            CvmType *cls = (CvmType *)cvm_as_obj(args[0]);
            {
                CvmValue k = cvm_string_new(vm, "__weakref__", 11);
                cvm_set_add(vm, names, k);
                cvm_decref(vm, k);
            }
            if ((cls->tp_flags & CVM_TPFLAG_HAS_SLOTS) == 0) {
                CvmValue k = cvm_string_new(vm, "__dict__", 8);
                cvm_set_add(vm, names, k);
                cvm_decref(vm, k);
            }
            if ((cls->tp_flags & CVM_TPFLAG_HEAPTYPE) != 0) {
                CvmValue k = cvm_string_new(vm, "__static_attributes__", 21);
                cvm_set_add(vm, names, k);
                cvm_decref(vm, k);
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
                if ((inst->type->tp_flags & CVM_TPFLAG_HAS_SLOTS) == 0) {
                    CvmValue k = cvm_string_new(vm, "__dict__", 8);
                    cvm_set_add(vm, names, k);
                    cvm_decref(vm, k);
                }
            } else if (h->kind == CVM_OBJ_MODULE) {
                CvmDict *md = ((CvmModule *)h)->dict;
                uint32_t n = cvm_dict_nentries(md);
                for (uint32_t i = 0; i < n; i++) {
                    CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                    if (cvm_dict_entry_at_idx(md, i, &k, &v)) cvm_set_add(vm, names, k);
                }
            } else if (h->kind == CVM_OBJ_FUNC) {
                /* Function attributes are served by special getattr paths,
                 * not the type dict; dir() must still enumerate them. */
                static const char *const func_attrs[] = {
                    "__annotate__", "__annotations__", "__builtins__", "__closure__",
                    "__code__", "__defaults__", "__dict__", "__doc__", "__globals__",
                    "__kwdefaults__", "__module__", "__name__", "__qualname__",
                    "__type_params__",
                };
                for (size_t ai = 0; ai < sizeof(func_attrs) / sizeof(func_attrs[0]); ai++) {
                    CvmValue k = cvm_string_new(vm, func_attrs[ai], (uint32_t)strlen(func_attrs[ai]));
                    cvm_set_add(vm, names, k);
                    cvm_decref(vm, k);
                }
                CvmFunc *fn = (CvmFunc *)h;
                if (fn->attrs != NULL) {
                    uint32_t n = cvm_dict_nentries(fn->attrs);
                    for (uint32_t i = 0; i < n; i++) {
                        CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                        if (cvm_dict_entry_at_idx(fn->attrs, i, &k, &v)) cvm_set_add(vm, names, k);
                    }
                }
            } else if (h->kind == CVM_OBJ_BOUND_METHOD) {
                static const char *const meth_attrs[] = { "__func__", "__self__" };
                for (size_t ai = 0; ai < sizeof(meth_attrs) / sizeof(meth_attrs[0]); ai++) {
                    CvmValue k = cvm_string_new(vm, meth_attrs[ai], (uint32_t)strlen(meth_attrs[ai]));
                    cvm_set_add(vm, names, k);
                    cvm_decref(vm, k);
                }
            } else if (h->kind == CVM_OBJ_CODE) {
                static const char *const code_attrs[] = {
                    "co_name", "co_qualname", "co_filename", "co_firstlineno",
                    "co_argcount", "co_posonlyargcount", "co_kwonlyargcount",
                    "co_nlocals", "co_stacksize", "co_flags", "co_code", "co_consts",
                    "co_names", "co_varnames", "co_freevars", "co_cellvars",
                    "co_linetable", "co_exceptiontable", "co_positions", "replace",
                };
                for (size_t ai = 0; ai < sizeof(code_attrs) / sizeof(code_attrs[0]); ai++) {
                    CvmValue k = cvm_string_new(vm, code_attrs[ai], (uint32_t)strlen(code_attrs[ai]));
                    cvm_set_add(vm, names, k);
                    cvm_decref(vm, k);
                }
            }
        }
    }
    if (argc >= 1 &&
        (cvm_is_sstr(args[0]) ||
         (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_STRING))) {
        const char *extra[] = { "__getnewargs__" };
        for (size_t ei = 0; ei < sizeof(extra) / sizeof(extra[0]); ei++) {
            CvmValue k = cvm_string_new(vm, extra[ei], (uint32_t)strlen(extra[ei]));
            cvm_set_add(vm, names, k);
            cvm_decref(vm, k);
        }
    }
    CvmValue sv = cvm_from_obj(names);
    CvmValue res = bi_sorted(vm, &sv, 1, NULL);
    cvm_decref(vm, sv);
    return res;
}

CvmValue cvm_builtin_dir(CvmVM *vm, CvmValue obj) {
    CvmValue a[1] = { obj };
    return bi_dir(vm, a, 1, NULL);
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
    CvmTuple *iters = cvm_tuple_new(vm, argc);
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

CvmValue cvm_dictview_reversed(CvmVM *vm, CvmValue view) {
    if (!cvm_is_obj(view) || cvm_as_obj(view)->kind != CVM_OBJ_DICT_VIEW) return CVM_UNBOUND;
    const CvmDictView *dv = (const CvmDictView *)cvm_as_obj(view);
    return cvm_from_obj(iter_alloc(vm, CVM_ITER_DICT_VIEW_REV, (uint8_t)dv->hdr.aux,
                                    cvm_from_obj(dv->dict), CVM_NONE, 0,
                                    (int64_t)dv->dict->count, 1));
}

static CvmValue bi_reversed(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "reversed expected 1 argument"); return CVM_UNBOUND; }
    CvmValue obj = args[0];
    {
        CvmValue rev = cvm_dictview_reversed(vm, obj);
        if (rev != CVM_UNBOUND) return rev;
    }
    if (cvm_is_obj(obj) && (cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE || cvm_as_obj(obj)->kind == CVM_OBJ_MAPPINGPROXY || cvm_as_obj(obj)->kind == CVM_OBJ_GO_PROXY)) {
        CvmInstance *inst = (cvm_as_obj(obj)->kind == CVM_OBJ_INSTANCE)
            ? (CvmInstance *)cvm_as_obj(obj)
            : NULL;
        /* A Python-defined __reversed__ descriptor wins (CPython precedence).
         * Builtin __reversed__ slots on native base values are still reached
         * via base_val below. */
        CvmValue k_rev = cvm_string_new(vm, "__reversed__", 12);
        CvmValue fn = cvm_getattr(vm, obj, k_rev);
        cvm_decref(vm, k_rev);
        if (fn != CVM_UNBOUND) {
            if (fn != CVM_NONE) {
                CvmValue r = cvm_call_value(vm, fn, NULL, 0, NULL);
                cvm_decref(vm, fn);
                if (r == CVM_UNBOUND) return CVM_UNBOUND;
                if (r != CVM_NOT_IMPL) return r;
                cvm_decref(vm, r);
            } else {
                cvm_decref(vm, fn);
            }
        } else if (vm->exc_pending) {
            if (strcmp(vm->exc_type, "AttributeError") == 0) cvm_clear_exception(vm);
            else return CVM_UNBOUND;
        }
        if (inst != NULL && inst->base_val != CVM_UNBOUND) {
            obj = inst->base_val;
        }
    }
    if (cvm_is_obj(obj) && cvm_as_obj(obj)->kind == CVM_OBJ_DEQUE) {
        return cvm_deque_iter(vm, obj, true);
    }
    int64_t len = 0;
    if (cvm_is_sstr(obj)) {
        char tmp[8];
        cvm_sstr_bytes(obj, tmp);
        len = cvm_utf8_char_len(tmp, cvm_sstr_len(obj));
    } else if (cvm_is_obj(obj)) {
        const CvmObjHeader *h = cvm_as_obj(obj);
        if (h->kind == CVM_OBJ_LIST) len = (int64_t)((const CvmList *)h)->len;
        else if (h->kind == CVM_OBJ_TUPLE) len = (int64_t)((const CvmTuple *)h)->len;
        else if (h->kind == CVM_OBJ_STRING) {
            const CvmString *s = (const CvmString *)h;
            len = cvm_utf8_char_len(s->data, s->len);
        }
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
    for (uint32_t i = 0; i < n; i++) {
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

/* --- Native itertools.islice over CVM iterators --- */

CvmValue cvm_islice_new(CvmVM *vm, CvmValue iterable, int64_t start, int64_t stop, int64_t step) {
    if (start < 0 || stop < 0 || step <= 0) {
        cvm_set_exception(vm, "ValueError",
                          "Indices for islice() must be None or an integer: 0 <= x <= sys.maxsize.");
        return CVM_UNBOUND;
    }
    CvmValue it = cvm_get_iter(vm, iterable);
    if (it == CVM_UNBOUND) {
        return CVM_UNBOUND;
    }
    CvmIter *isl = iter_alloc(vm, CVM_ITER_ISLICE, 0, it, cvm_from_smi(start), 0, stop, step);
    cvm_decref(vm, it);
    return cvm_from_obj(isl);
}

static bool islice_arg(CvmVM *vm, CvmValue v, int64_t dflt, const char *what, int64_t *out) {
    if (v == CVM_NONE) {
        *out = dflt;
        return true;
    }
    if (!cvm_val_as_i64(v, out) || *out < 0) {
        char buf[128];
        snprintf(buf, sizeof(buf),
                 "%s must be None or an integer: 0 <= x <= sys.maxsize.", what);
        cvm_set_exception(vm, "ValueError", buf);
        return false;
    }
    return true;
}

static CvmValue bi_islice(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    if (kwargs != NULL && kwargs->count > 0) {
        cvm_set_exception(vm, "TypeError", "islice() takes no keyword arguments");
        return CVM_UNBOUND;
    }
    if (argc < 2 || argc > 4) {
        char buf[64];
        snprintf(buf, sizeof(buf), "islice expected %s %d arguments, got %u",
                 argc < 2 ? "at least" : "at most", argc < 2 ? 2 : 4, argc);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    int64_t start = 0, stop = INT64_MAX, step = 1;
    if (argc == 2) {
        if (!islice_arg(vm, args[1], INT64_MAX, "Stop argument for islice()", &stop)) return CVM_UNBOUND;
    } else {
        if (!islice_arg(vm, args[1], 0, "Indices for islice()", &start)) return CVM_UNBOUND;
        if (!islice_arg(vm, args[2], INT64_MAX, "Stop argument for islice()", &stop)) return CVM_UNBOUND;
        if (argc == 4) {
            CvmValue sv = args[3];
            if (sv == CVM_NONE) {
                step = 1;
            } else if (!cvm_val_as_i64(sv, &step) || step <= 0) {
                cvm_set_exception(vm, "ValueError",
                                  "Step for islice() must be a positive integer or None.");
                return CVM_UNBOUND;
            }
        }
    }
    return cvm_islice_new(vm, args[0], start, stop, step);
}

static CvmDict *module_dict_of(CvmValue module) {
    if (cvm_is_obj(module) && cvm_as_obj(module)->kind == CVM_OBJ_MODULE) {
        return ((CvmModule *)cvm_as_obj(module))->dict;
    }
    return NULL;
}

static void module_set_str(CvmVM *vm, CvmValue module, const char *name, CvmValue val) {
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmDict *d = module_dict_of(module);
    if (d != NULL) {
        cvm_dict_set(vm, d, k, val);
    } else {
        cvm_setattr(vm, module, k, val);
    }
    cvm_decref(vm, k);
}

static CvmValue bi_chain(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    if (kwargs != NULL && kwargs->count > 0) {
        cvm_set_exception(vm, "TypeError", "chain() takes no keyword arguments");
        return CVM_UNBOUND;
    }
    CvmTuple *tup = cvm_tuple_new(vm, argc);
    for (uint32_t i = 0; i < argc; i++) {
        cvm_incref(args[i]);
        tup->items[i] = args[i];
    }
    CvmValue outer = cvm_get_iter(vm, cvm_from_obj(tup));
    cvm_decref(vm, cvm_from_obj(tup));
    if (outer == CVM_UNBOUND) return CVM_UNBOUND;
    CvmIter *it = iter_alloc(vm, CVM_ITER_CHAIN, 0, outer, CVM_NONE, 0, 0, 0);
    cvm_decref(vm, outer);
    return cvm_from_obj(it);
}

static CvmValue bi_chain_tp_call(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)cls;
    return bi_chain(vm, args, argc, kwargs);
}

static CvmValue bi_chain_from_iterable(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    if (kwargs != NULL && kwargs->count > 0) {
        cvm_set_exception(vm, "TypeError", "from_iterable() takes no keyword arguments");
        return CVM_UNBOUND;
    }
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "from_iterable() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmValue outer = cvm_get_iter(vm, args[0]);
    if (outer == CVM_UNBOUND) return CVM_UNBOUND;
    CvmIter *it = iter_alloc(vm, CVM_ITER_CHAIN, 0, outer, CVM_NONE, 0, 0, 0);
    cvm_decref(vm, outer);
    return cvm_from_obj(it);
}

static CvmValue bi_groupby(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    CvmValue iterable = CVM_UNBOUND;
    CvmValue keyfunc = CVM_NONE;
    if (argc >= 1) iterable = args[0];
    if (argc >= 2) keyfunc = args[1];
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "groupby() takes at most 2 arguments");
        return CVM_UNBOUND;
    }
    if (kwargs != NULL && kwargs->count > 0) {
        uint32_t n = cvm_dict_nentries(kwargs);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kwargs, i, &k, &v)) continue;
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(k, tmp, &p, &l) && l == 3 && memcmp(p, "key", 3) == 0) {
                if (argc >= 2) {
                    cvm_set_exception(vm, "TypeError", "groupby() got multiple values for argument 'key'");
                    return CVM_UNBOUND;
                }
                keyfunc = v;
            } else if (cvm_str_view(k, tmp, &p, &l) && l == 8 && memcmp(p, "iterable", 8) == 0) {
                if (argc >= 1) {
                    cvm_set_exception(vm, "TypeError", "groupby() got multiple values for argument 'iterable'");
                    return CVM_UNBOUND;
                }
                iterable = v;
            } else {
                cvm_set_exception(vm, "TypeError", "groupby() got an unexpected keyword argument");
                return CVM_UNBOUND;
            }
        }
    }
    if (iterable == CVM_UNBOUND) {
        cvm_set_exception(vm, "TypeError", "groupby() missing required argument 'iterable'");
        return CVM_UNBOUND;
    }
    CvmValue src_it = cvm_get_iter(vm, iterable);
    if (src_it == CVM_UNBOUND) return CVM_UNBOUND;
    CvmList *st = cvm_list_new(vm, 5);
    cvm_list_append(vm, st, src_it);
    cvm_decref(vm, src_it);
    cvm_list_append(vm, st, keyfunc);
    cvm_list_append(vm, st, CVM_NONE);
    cvm_list_append(vm, st, CVM_NONE);
    cvm_list_append(vm, st, CVM_NONE);
    CvmIter *it = iter_alloc(vm, CVM_ITER_GROUPBY, 0, cvm_from_obj(st), CVM_NONE, 0, 0, 0);
    cvm_decref(vm, cvm_from_obj(st));
    return cvm_from_obj(it);
}

static CvmValue bi_product(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    int64_t repeat = 1;
    if (kwargs != NULL && kwargs->count > 0) {
        uint32_t n = cvm_dict_nentries(kwargs);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kwargs, i, &k, &v)) continue;
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(k, tmp, &p, &l) && l == 6 && memcmp(p, "repeat", 6) == 0) {
                if (!cvm_val_as_i64(v, &repeat)) {
                    cvm_set_exception(vm, "TypeError", "product() repeat argument must be an integer");
                    return CVM_UNBOUND;
                }
                if (repeat < 0) {
                    cvm_set_exception(vm, "ValueError", "repeat argument cannot be negative");
                    return CVM_UNBOUND;
                }
            } else {
                cvm_set_exception(vm, "TypeError", "product() got an unexpected keyword argument");
                return CVM_UNBOUND;
            }
        }
    }
    uint32_t total_pools = (uint32_t)((uint64_t)argc * (uint64_t)repeat);
    CvmTuple *base_pools = cvm_tuple_new(vm, argc);
    bool empty = false;
    for (uint32_t i = 0; i < argc; i++) {
        CvmValue seq = CVM_UNBOUND;
        if (cvm_is_obj(args[i]) && cvm_as_obj(args[i])->kind == CVM_OBJ_TUPLE) {
            cvm_incref(args[i]);
            seq = args[i];
        } else {
            CvmValue sub_it = cvm_get_iter(vm, args[i]);
            if (sub_it == CVM_UNBOUND) {
                cvm_decref(vm, cvm_from_obj(base_pools));
                return CVM_UNBOUND;
            }
            CvmList *tmp_lst = cvm_list_new(vm, 8);
            for (;;) {
                bool ex = false;
                CvmValue v = cvm_iter_next(vm, sub_it, &ex);
                if (ex) break;
                if (v == CVM_UNBOUND) {
                    cvm_decref(vm, sub_it);
                    cvm_decref(vm, cvm_from_obj(tmp_lst));
                    cvm_decref(vm, cvm_from_obj(base_pools));
                    return CVM_UNBOUND;
                }
                cvm_list_append(vm, tmp_lst, v);
                cvm_decref(vm, v);
            }
            cvm_decref(vm, sub_it);
            CvmTuple *t = cvm_tuple_new(vm, tmp_lst->len);
            for (uint32_t j = 0; j < tmp_lst->len; j++) {
                cvm_incref(tmp_lst->items[j]);
                t->items[j] = tmp_lst->items[j];
            }
            cvm_decref(vm, cvm_from_obj(tmp_lst));
            seq = cvm_from_obj(t);
        }
        if (((const CvmTuple *)cvm_as_obj(seq))->len == 0) empty = true;
        base_pools->items[i] = seq; /* steals ref */
    }
    CvmTuple *pools = cvm_tuple_new(vm, total_pools);
    uint32_t idx = 0;
    for (int64_t r = 0; r < repeat; r++) {
        for (uint32_t i = 0; i < argc; i++) {
            cvm_incref(base_pools->items[i]);
            pools->items[idx++] = base_pools->items[i];
        }
    }
    cvm_decref(vm, cvm_from_obj(base_pools));
    CvmList *idxs = cvm_list_new(vm, total_pools > 0 ? total_pools : 1);
    for (uint32_t i = 0; i < total_pools; i++) {
        cvm_list_append(vm, idxs, cvm_from_smi(0));
    }
    CvmIter *it = iter_alloc(vm, CVM_ITER_PRODUCT, 0, cvm_from_obj(pools), cvm_from_obj(idxs),
                             (empty && total_pools > 0) ? -1 : 0, 0, 0);
    cvm_decref(vm, cvm_from_obj(pools));
    cvm_decref(vm, cvm_from_obj(idxs));
    return cvm_from_obj(it);
}

__attribute__((noinline))
static CvmValue bi_repeat(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    CvmValue obj = CVM_UNBOUND;
    CvmValue times_v = CVM_UNBOUND;
    if (argc >= 1) obj = args[0];
    if (argc >= 2) times_v = args[1];
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "repeat() takes at most 2 arguments");
        return CVM_UNBOUND;
    }
    if (kwargs != NULL && kwargs->count > 0) {
        uint32_t n = cvm_dict_nentries(kwargs);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kwargs, i, &k, &v)) continue;
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(k, tmp, &p, &l) && l == 6 && memcmp(p, "object", 6) == 0) {
                if (argc >= 1) {
                    cvm_set_exception(vm, "TypeError", "repeat() got multiple values for argument 'object'");
                    return CVM_UNBOUND;
                }
                obj = v;
            } else if (cvm_str_view(k, tmp, &p, &l) && l == 5 && memcmp(p, "times", 5) == 0) {
                if (argc >= 2) {
                    cvm_set_exception(vm, "TypeError", "repeat() got multiple values for argument 'times'");
                    return CVM_UNBOUND;
                }
                times_v = v;
            } else {
                cvm_set_exception(vm, "TypeError", "repeat() got an unexpected keyword argument");
                return CVM_UNBOUND;
            }
        }
    }
    if (obj == CVM_UNBOUND) {
        cvm_set_exception(vm, "TypeError", "repeat() missing required argument 'object'");
        return CVM_UNBOUND;
    }
    int64_t times = -1;
    if (times_v != CVM_UNBOUND) {
        if (!cvm_val_as_i64(times_v, &times)) {
            cvm_set_exception(vm, "TypeError", "repeat() times argument must be an integer");
            return CVM_UNBOUND;
        }
        if (times < 0) times = 0;
    }
    CvmIter *it = iter_alloc(vm, CVM_ITER_REPEAT, 0, obj, CVM_NONE, 0, times, 0);
    return cvm_from_obj(it);
}

static void module_reg_builtin(CvmVM *vm, CvmValue module, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, fn, nv);
    module_set_str(vm, module, name, cvm_from_obj(bf));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, nv);
}

/* --- Native itertools.permutations --- */

__attribute__((noinline, cold))
static CvmValue perm_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    CvmValue iter_v = CVM_UNBOUND;
    CvmValue r_v = CVM_UNBOUND;
    if (argc >= 1) iter_v = args[0];
    if (argc >= 2) r_v = args[1];
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "permutations() takes at most 2 arguments");
        return CVM_UNBOUND;
    }
    if (kwargs != NULL && kwargs->count > 0) {
        uint32_t nk = cvm_dict_nentries(kwargs);
        for (uint32_t i = 0; i < nk; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kwargs, i, &k, &v)) continue;
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(k, tmp, &p, &l) && l == 8 && memcmp(p, "iterable", 8) == 0) {
                if (iter_v != CVM_UNBOUND) {
                    cvm_set_exception(vm, "TypeError", "permutations() got multiple values for argument 'iterable'");
                    return CVM_UNBOUND;
                }
                iter_v = v;
            } else if (cvm_str_view(k, tmp, &p, &l) && l == 1 && p[0] == 'r') {
                if (r_v != CVM_UNBOUND) {
                    cvm_set_exception(vm, "TypeError", "permutations() got multiple values for argument 'r'");
                    return CVM_UNBOUND;
                }
                r_v = v;
            } else {
                cvm_set_exception(vm, "TypeError", "permutations() got an unexpected keyword argument");
                return CVM_UNBOUND;
            }
        }
    }
    if (iter_v == CVM_UNBOUND) {
        cvm_set_exception(vm, "TypeError", "permutations() missing required argument 'iterable'");
        return CVM_UNBOUND;
    }

    /* Materialize iterable into pool tuple. */
    CvmTuple *pool = NULL;
    if (cvm_is_obj(iter_v) && cvm_as_obj(iter_v)->kind == CVM_OBJ_TUPLE) {
        cvm_incref(iter_v);
        pool = (CvmTuple *)cvm_as_obj(iter_v);
    } else {
        CvmValue sub_it = cvm_get_iter(vm, iter_v);
        if (sub_it == CVM_UNBOUND) return CVM_UNBOUND;
        CvmList *tmp_lst = cvm_list_new(vm, 8);
        for (;;) {
            bool ex = false;
            CvmValue v = cvm_iter_next(vm, sub_it, &ex);
            if (ex) break;
            if (v == CVM_UNBOUND) {
                cvm_decref(vm, sub_it);
                cvm_decref(vm, cvm_from_obj(tmp_lst));
                return CVM_UNBOUND;
            }
            cvm_list_append(vm, tmp_lst, v);
            cvm_decref(vm, v);
        }
        cvm_decref(vm, sub_it);
        pool = cvm_tuple_new(vm, tmp_lst->len);
        for (uint32_t i = 0; i < tmp_lst->len; i++) {
            cvm_incref(tmp_lst->items[i]);
            pool->items[i] = tmp_lst->items[i];
        }
        cvm_tuple_finalize_gc(vm, pool);
        cvm_decref(vm, cvm_from_obj(tmp_lst));
    }

    int64_t n = (int64_t)pool->len;
    int64_t r = n;
    if (r_v != CVM_UNBOUND && r_v != CVM_NONE) {
        if (!cvm_val_as_i64(r_v, &r)) {
            cvm_decref(vm, cvm_from_obj(pool));
            cvm_set_exception(vm, "TypeError", "Expected int as r");
            return CVM_UNBOUND;
        }
        if (r < 0) {
            cvm_decref(vm, cvm_from_obj(pool));
            cvm_set_exception(vm, "ValueError", "r must be non-negative");
            return CVM_UNBOUND;
        }
    }

    CvmType *t = (CvmType *)cvm_as_obj(cls);
    CvmInstance *inst = cvm_instance_new(vm, t);
    if (r > n) {
        cvm_decref(vm, cvm_from_obj(pool));
        inst->slots[0] = cvm_from_smi(-1);
        inst->base_val = CVM_NONE;
        return cvm_from_obj(inst);
    }

    CvmList *indices = cvm_list_new(vm, n > 0 ? (uint32_t)n : 1U);
    for (int64_t i = 0; i < n; i++) {
        cvm_list_append(vm, indices, cvm_from_smi(i));
    }
    CvmList *cycles = cvm_list_new(vm, r > 0 ? (uint32_t)r : 1U);
    for (int64_t i = 0; i < r; i++) {
        cvm_list_append(vm, cycles, cvm_from_smi(n - i));
    }
    CvmTuple *state = cvm_tuple_new(vm, 3);
    state->items[0] = cvm_from_obj(pool);    /* steals ref */
    state->items[1] = cvm_from_obj(indices); /* steals ref */
    state->items[2] = cvm_from_obj(cycles);  /* steals ref */
    cvm_tuple_finalize_gc(vm, state);
    inst->base_val = cvm_from_obj(state);
    inst->slots[0] = cvm_from_smi(0);
    return cvm_from_obj(inst);
}

__attribute__((noinline, cold))
static CvmValue perm_m_iter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw;
    if (argc < 1) return CVM_NONE;
    cvm_incref(args[0]);
    return args[0];
}

__attribute__((noinline, cold))
static CvmValue perm_m_next(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_INSTANCE) {
        cvm_set_exception(vm, "StopIteration", "");
        return CVM_UNBOUND;
    }
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(args[0]);
    int64_t st = (inst->slots != NULL && inst->slot_cap > 0 && cvm_is_smi(inst->slots[0]))
                 ? cvm_as_smi(inst->slots[0]) : -1;
    if (st < 0 || !cvm_is_obj(inst->base_val) || cvm_as_obj(inst->base_val)->kind != CVM_OBJ_TUPLE) {
        cvm_set_exception(vm, "StopIteration", "");
        return CVM_UNBOUND;
    }
    CvmTuple *state = (CvmTuple *)cvm_as_obj(inst->base_val);
    CvmTuple *pool = (CvmTuple *)cvm_as_obj(state->items[0]);
    CvmList *indices = (CvmList *)cvm_as_obj(state->items[1]);
    CvmList *cycles = (CvmList *)cvm_as_obj(state->items[2]);
    int64_t n = (int64_t)pool->len;
    int64_t r = (int64_t)cycles->len;

    if (st == 0) {
        CvmTuple *out = cvm_tuple_new(vm, (uint32_t)r);
        for (int64_t k = 0; k < r; k++) {
            int64_t idx = cvm_as_smi(indices->items[k]);
            CvmValue item = pool->items[idx];
            cvm_incref(item);
            out->items[k] = item;
        }
        cvm_tuple_finalize_gc(vm, out);
        inst->slots[0] = cvm_from_smi(r == 0 ? -1 : 1);
        return cvm_from_obj(out);
    }

    for (int64_t i = r - 1; i >= 0; i--) {
        int64_t cyc = cvm_as_smi(cycles->items[i]) - 1;
        if (cyc == 0) {
            CvmValue tmp = indices->items[i];
            for (int64_t k = i; k < n - 1; k++) {
                indices->items[k] = indices->items[k + 1];
            }
            indices->items[n - 1] = tmp;
            cycles->items[i] = cvm_from_smi(n - i);
        } else {
            cycles->items[i] = cvm_from_smi(cyc);
            int64_t j = n - cyc;
            CvmValue tmp = indices->items[i];
            indices->items[i] = indices->items[j];
            indices->items[j] = tmp;
            CvmTuple *out = cvm_tuple_new(vm, (uint32_t)r);
            for (int64_t k = 0; k < r; k++) {
                int64_t idx = cvm_as_smi(indices->items[k]);
                CvmValue item = pool->items[idx];
                cvm_incref(item);
                out->items[k] = item;
            }
            cvm_tuple_finalize_gc(vm, out);
            return cvm_from_obj(out);
        }
    }

    inst->slots[0] = cvm_from_smi(-1);
    cvm_set_exception(vm, "StopIteration", "");
    return CVM_UNBOUND;
}

__attribute__((noinline, cold))
static CvmType *perm_make_type(CvmVM *vm) {
    CvmValue nv = cvm_string_new(vm, "permutations", 12);
    CvmTuple *bases = cvm_tuple_new(vm, 1);
    cvm_incref(cvm_from_obj(vm->type_object));
    bases->items[0] = cvm_from_obj(vm->type_object);
    CvmType *t = cvm_type_new(vm, nv, bases, NULL, vm->type_type, 0);
    cvm_decref(vm, nv);
    cvm_decref(vm, cvm_from_obj(bases));
    if (t == NULL) return NULL;
    t->tp_call = perm_ctor;
    CvmValue km = cvm_string_new(vm, "__module__", 10);
    CvmValue vm_s = cvm_string_new(vm, "itertools", 9);
    cvm_dict_set(vm, t->dict, km, vm_s);
    cvm_decref(vm, vm_s);
    cvm_decref(vm, km);
    CvmValue ki = cvm_string_new(vm, "__iter__", 8);
    CvmMethodDescr *mdi = cvm_method_descr_new(vm, perm_m_iter, ki, t);
    cvm_dict_set(vm, t->dict, ki, cvm_from_obj(mdi));
    cvm_decref(vm, cvm_from_obj(mdi));
    cvm_decref(vm, ki);
    CvmValue kn = cvm_string_new(vm, "__next__", 8);
    CvmMethodDescr *mdn = cvm_method_descr_new(vm, perm_m_next, kn, t);
    cvm_dict_set(vm, t->dict, kn, cvm_from_obj(mdn));
    cvm_decref(vm, cvm_from_obj(mdn));
    cvm_decref(vm, kn);
    return t;
}

void cvm_itertools_install(CvmVM *vm, CvmValue module) {
    module_reg_builtin(vm, module, "islice", bi_islice);
    module_reg_builtin(vm, module, "groupby", bi_groupby);
    module_reg_builtin(vm, module, "product", bi_product);
    module_reg_builtin(vm, module, "repeat", bi_repeat);

    CvmType *perm_tp = perm_make_type(vm);
    if (perm_tp != NULL) {
        module_set_str(vm, module, "permutations", cvm_from_obj(perm_tp));
        cvm_decref(vm, cvm_from_obj(perm_tp));
    }

    CvmValue cname = cvm_string_new(vm, "chain", 5);
    CvmType *chain_tp = cvm_type_new(vm, cname, NULL, NULL, vm->type_type, 0);
    chain_tp->tp_call = bi_chain_tp_call;
    CvmValue fi_name = cvm_string_new(vm, "from_iterable", 13);
    CvmBuiltinFn *fi_bf = cvm_builtin_fn_new(vm, bi_chain_from_iterable, fi_name);
    CvmStaticMethod *fi_sm = cvm_staticmethod_new(vm, cvm_from_obj(fi_bf));
    cvm_dict_set(vm, chain_tp->dict, fi_name, cvm_from_obj(fi_sm));
    cvm_decref(vm, cvm_from_obj(fi_sm));
    cvm_decref(vm, cvm_from_obj(fi_bf));
    cvm_decref(vm, fi_name);
    module_set_str(vm, module, "chain", cvm_from_obj(chain_tp));
    cvm_decref(vm, cvm_from_obj(chain_tp));
    cvm_decref(vm, cname);
}

/* --- Native _thread.RLock --- */

/* Recursion count lives in instance slot 0 (single-threaded CVM: ownership is
 * implicit, so acquire always succeeds and only the recursion depth matters). */
static int64_t rlock_count(CvmValue self) {
    if (!cvm_is_obj(self) || cvm_as_obj(self)->kind != CVM_OBJ_INSTANCE) return 0;
    const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(self);
    if (inst->slots == NULL || inst->slot_cap == 0) return 0;
    CvmValue c = inst->slots[0];
    return cvm_is_smi(c) ? cvm_as_smi(c) : 0;
}

static void rlock_set_count(CvmValue self, int64_t n) {
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(self);
    inst->slots[0] = cvm_from_smi(n);
}

static CvmValue rlock_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    CvmType *t = (CvmType *)cvm_as_obj(cls);
    CvmInstance *inst = cvm_instance_new(vm, t);
    inst->slots[0] = cvm_from_smi(0);
    if (vm->go_thread_lock_op != NULL) {
        vm->go_thread_lock_op(vm->vm_id, (uint64_t)(uintptr_t)inst, 7U, 0U, -1.0, NULL);
    }
    return cvm_from_obj(inst);
}

static CvmValue rlock_m_acquire(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) return CVM_FALSE;
    bool blocking = true;
    double timeout = -1.0;
    if (argc >= 2) {
        blocking = cvm_val_truthy_full(vm, args[1]);
        if (vm->exc_pending) return CVM_UNBOUND;
    }
    if (argc >= 3) {
        if (cvm_is_obj(args[2]) && cvm_as_obj(args[2])->kind == CVM_OBJ_FLOAT) {
            timeout = ((const CvmFloat *)cvm_as_obj(args[2]))->val;
        } else {
            int64_t iv = 0;
            if (!cvm_val_as_i64(args[2], &iv)) {
                cvm_set_exception(vm, "TypeError", "timeout must be a number");
                return CVM_UNBOUND;
            }
            timeout = (double)iv;
        }
    }
    if (kw != NULL && kw->count > 0) {
        uint32_t nk = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < nk; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kw, i, &k, &v)) continue;
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(k, tmp, &p, &l) && l == 8 && memcmp(p, "blocking", 8) == 0) {
                blocking = cvm_val_truthy_full(vm, v);
                if (vm->exc_pending) return CVM_UNBOUND;
            } else if (cvm_str_view(k, tmp, &p, &l) && l == 7 && memcmp(p, "timeout", 7) == 0) {
                if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_FLOAT) {
                    timeout = ((const CvmFloat *)cvm_as_obj(v))->val;
                } else {
                    int64_t iv = 0;
                    if (cvm_val_as_i64(v, &iv)) timeout = (double)iv;
                }
            }
        }
    }
    if (vm->go_thread_lock_op != NULL) {
        int64_t out_cnt = 0;
        int rc = vm->go_thread_lock_op(vm->vm_id, (uint64_t)(uintptr_t)cvm_as_obj(args[0]),
                                       3U, blocking ? 1U : 0U, timeout, &out_cnt);
        if (rc < 0) {
            cvm_set_exception(vm, "SystemExit", "VM shutdown");
            return CVM_UNBOUND;
        }
        if (rc == 1) {
            rlock_set_count(args[0], out_cnt);
            return CVM_TRUE;
        }
        return CVM_FALSE;
    }
    rlock_set_count(args[0], rlock_count(args[0]) + 1);
    return CVM_TRUE;
}

static CvmValue rlock_m_release(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    if (vm->go_thread_lock_op != NULL) {
        int64_t out_cnt = 0;
        int rc = vm->go_thread_lock_op(vm->vm_id, (uint64_t)(uintptr_t)cvm_as_obj(args[0]),
                                       4U, 0U, -1.0, &out_cnt);
        if (rc < 0) {
            cvm_set_exception(vm, "RuntimeError", "cannot release un-acquired lock");
            return CVM_UNBOUND;
        }
        rlock_set_count(args[0], out_cnt);
        return CVM_NONE;
    }
    int64_t n = rlock_count(args[0]);
    if (n <= 0) {
        cvm_set_exception(vm, "RuntimeError", "cannot release un-acquired lock");
        return CVM_UNBOUND;
    }
    rlock_set_count(args[0], n - 1);
    return CVM_NONE;
}

static CvmValue rlock_m_enter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) return CVM_UNBOUND;
    CvmValue r = rlock_m_acquire(vm, args, 1, kw);
    if (r == CVM_UNBOUND) return CVM_UNBOUND;
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue rlock_m_exit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) return CVM_FALSE;
    if (vm->go_thread_lock_op != NULL) {
        int64_t out_cnt = 0;
        int rc = vm->go_thread_lock_op(vm->vm_id, (uint64_t)(uintptr_t)cvm_as_obj(args[0]),
                                       4U, 0U, -1.0, &out_cnt);
        if (rc >= 0) rlock_set_count(args[0], out_cnt);
        return CVM_FALSE;
    }
    (void)kw;
    int64_t n = rlock_count(args[0]);
    if (n > 0) rlock_set_count(args[0], n - 1);
    return CVM_FALSE;
}

static CvmValue rlock_m_locked(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw;
    return cvm_from_bool(argc >= 1 && rlock_count(args[0]) > 0);
}

static CvmValue rlock_m_save(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    int64_t n = (argc >= 1) ? rlock_count(args[0]) : 0;
    if (argc >= 1) {
        if (vm->go_thread_lock_op != NULL) {
            int64_t saved = 0;
            if (vm->go_thread_lock_op(vm->vm_id, (uint64_t)(uintptr_t)cvm_as_obj(args[0]),
                                      5U, 0U, -1.0, &saved) < 0) {
                cvm_set_exception(vm, "RuntimeError", "cannot release un-acquired lock");
                return CVM_UNBOUND;
            }
            n = saved;
        }
        rlock_set_count(args[0], 0);
    }
    CvmTuple *t = cvm_tuple_new(vm, 2);
    t->items[0] = cvm_from_smi(n);
    t->items[1] = cvm_from_smi(0);
    cvm_tuple_finalize_gc(vm, t);
    return cvm_from_obj(t);
}

static CvmValue rlock_m_restore(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc >= 2) {
        int64_t cnt = 1;
        CvmValue st = args[1];
        if (cvm_is_obj(st) && cvm_as_obj(st)->kind == CVM_OBJ_TUPLE) {
            const CvmTuple *t = (const CvmTuple *)cvm_as_obj(st);
            if (t->len >= 1 && cvm_is_smi(t->items[0])) {
                cnt = cvm_as_smi(t->items[0]);
            }
        } else if (cvm_is_smi(st)) {
            cnt = cvm_as_smi(st);
        }
        if (vm->go_thread_lock_op != NULL) {
            int64_t out_cnt = cnt;
            if (vm->go_thread_lock_op(vm->vm_id, (uint64_t)(uintptr_t)cvm_as_obj(args[0]),
                                      6U, 1U, -1.0, &out_cnt) < 0) {
                cvm_set_exception(vm, "SystemExit", "VM shutdown");
                return CVM_UNBOUND;
            }
            rlock_set_count(args[0], out_cnt);
        } else {
            rlock_set_count(args[0], cnt);
        }
    }
    return CVM_NONE;
}

static CvmValue rlock_m_count(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw;
    return cvm_from_smi(argc >= 1 ? rlock_count(args[0]) : 0);
}

static CvmValue rlock_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    int64_t n = (argc >= 1) ? rlock_count(args[0]) : 0;
    char buf[80];
    snprintf(buf, sizeof(buf), "<%s _thread.RLock object count=%lld>",
             n > 0 ? "locked" : "unlocked", (long long)n);
    return cvm_string_new(vm, buf, (uint32_t)strlen(buf));
}

static void rlock_reg(CvmVM *vm, CvmType *tp, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, nv, tp);
    cvm_dict_set(vm, tp->dict, nv, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, nv);
}

static CvmType *rlock_make_type(CvmVM *vm) {
    CvmValue nv = cvm_string_new(vm, "RLock", 5);
    CvmTuple *bases = cvm_tuple_new(vm, 1);
    cvm_incref(cvm_from_obj(vm->type_object));
    bases->items[0] = cvm_from_obj(vm->type_object);
    CvmType *t = cvm_type_new(vm, nv, bases, NULL, vm->type_type, 0);
    cvm_decref(vm, nv);
    cvm_decref(vm, cvm_from_obj(bases));
    if (t == NULL) return NULL;
    t->tp_call = rlock_ctor;
    rlock_reg(vm, t, "acquire", rlock_m_acquire);
    rlock_reg(vm, t, "release", rlock_m_release);
    rlock_reg(vm, t, "__enter__", rlock_m_enter);
    rlock_reg(vm, t, "__exit__", rlock_m_exit);
    rlock_reg(vm, t, "locked", rlock_m_locked);
    rlock_reg(vm, t, "_is_owned", rlock_m_locked);
    rlock_reg(vm, t, "_release_save", rlock_m_save);
    rlock_reg(vm, t, "_acquire_restore", rlock_m_restore);
    rlock_reg(vm, t, "_recursion_count", rlock_m_count);
    rlock_reg(vm, t, "__repr__", rlock_m_repr);
    return t;
}

/* --- Native non-reentrant _thread.lock / threading.Lock --- */

__attribute__((noinline, cold))
static CvmValue lock_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args;
    if (argc != 0 || (kw != NULL && kw->count > 0)) {
        cvm_set_exception(vm, "TypeError", "Lock() takes no arguments");
        return CVM_UNBOUND;
    }
    CvmType *t = (CvmType *)cvm_as_obj(cls);
    CvmInstance *inst = cvm_instance_new(vm, t);
    inst->slots[0] = cvm_from_smi(0);
    if (vm->go_thread_lock_op != NULL) {
        vm->go_thread_lock_op(vm->vm_id, (uint64_t)(uintptr_t)inst, 7U, 0U, -1.0, NULL);
    }
    return cvm_from_obj(inst);
}

static bool lock_val_as_f64(CvmValue v, double *out) {
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_FLOAT) {
        *out = ((const CvmFloat *)cvm_as_obj(v))->val;
        return true;
    }
    int64_t iv = 0;
    if (cvm_val_as_i64(v, &iv)) {
        *out = (double)iv;
        return true;
    }
    return false;
}

__attribute__((noinline, cold))
static CvmValue lock_m_acquire(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) return CVM_FALSE;
    if (argc > 3) {
        cvm_set_exception(vm, "TypeError", "acquire() takes at most 2 arguments");
        return CVM_UNBOUND;
    }
    bool blocking = true;
    bool has_blocking = false;
    double timeout = -1.0;
    bool has_timeout = false;
    if (argc >= 2) {
        blocking = cvm_val_truthy_full(vm, args[1]);
        if (vm->exc_pending) return CVM_UNBOUND;
        has_blocking = true;
    }
    if (argc >= 3) {
        if (!lock_val_as_f64(args[2], &timeout)) {
            cvm_set_exception(vm, "TypeError", "timeout must be a number");
            return CVM_UNBOUND;
        }
        has_timeout = true;
    }
    if (kw != NULL && kw->count > 0) {
        uint32_t nk = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < nk; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kw, i, &k, &v)) continue;
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(k, tmp, &p, &l) && l == 8 && memcmp(p, "blocking", 8) == 0) {
                if (has_blocking) {
                    cvm_set_exception(vm, "TypeError", "acquire() got multiple values for argument 'blocking'");
                    return CVM_UNBOUND;
                }
                blocking = cvm_val_truthy_full(vm, v);
                if (vm->exc_pending) return CVM_UNBOUND;
                has_blocking = true;
            } else if (cvm_str_view(k, tmp, &p, &l) && l == 7 && memcmp(p, "timeout", 7) == 0) {
                if (has_timeout) {
                    cvm_set_exception(vm, "TypeError", "acquire() got multiple values for argument 'timeout'");
                    return CVM_UNBOUND;
                }
                if (!lock_val_as_f64(v, &timeout)) {
                    cvm_set_exception(vm, "TypeError", "timeout must be a number");
                    return CVM_UNBOUND;
                }
                has_timeout = true;
            } else {
                cvm_set_exception(vm, "TypeError", "acquire() got an unexpected keyword argument");
                return CVM_UNBOUND;
            }
        }
    }
    if (!blocking && timeout != -1.0) {
        cvm_set_exception(vm, "ValueError", "can't specify a timeout for a non-blocking call");
        return CVM_UNBOUND;
    }
    if (timeout < 0.0 && timeout != -1.0) {
        cvm_set_exception(vm, "ValueError", "timeout value must be a positive value");
        return CVM_UNBOUND;
    }
    if (vm->go_thread_lock_op != NULL) {
        int64_t out_val = 0;
        int rc = vm->go_thread_lock_op(vm->vm_id, (uint64_t)(uintptr_t)cvm_as_obj(args[0]),
                                       0U, blocking ? 1U : 0U, timeout, &out_val);
        if (rc < 0) {
            cvm_set_exception(vm, "SystemExit", "VM shutdown");
            return CVM_UNBOUND;
        }
        if (rc == 1) {
            rlock_set_count(args[0], 1);
            return CVM_TRUE;
        }
        return CVM_FALSE;
    }
    if (rlock_count(args[0]) != 0) {
        return CVM_FALSE;
    }
    rlock_set_count(args[0], 1);
    return CVM_TRUE;
}

__attribute__((noinline, cold))
static CvmValue lock_m_release(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    if (vm->go_thread_lock_op != NULL) {
        int64_t out_val = 0;
        int rc = vm->go_thread_lock_op(vm->vm_id, (uint64_t)(uintptr_t)cvm_as_obj(args[0]),
                                       1U, 0U, -1.0, &out_val);
        if (rc < 0) {
            cvm_set_exception(vm, "RuntimeError", "release unlocked lock");
            return CVM_UNBOUND;
        }
        rlock_set_count(args[0], 0);
        return CVM_NONE;
    }
    if (rlock_count(args[0]) == 0) {
        cvm_set_exception(vm, "RuntimeError", "release unlocked lock");
        return CVM_UNBOUND;
    }
    rlock_set_count(args[0], 0);
    return CVM_NONE;
}

__attribute__((noinline, cold))
static CvmValue lock_m_enter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_FALSE;
    if (vm->go_thread_lock_op != NULL) {
        int64_t out_val = 0;
        int rc = vm->go_thread_lock_op(vm->vm_id, (uint64_t)(uintptr_t)cvm_as_obj(args[0]),
                                       0U, 1U, -1.0, &out_val);
        if (rc < 0) {
            cvm_set_exception(vm, "SystemExit", "VM shutdown");
            return CVM_UNBOUND;
        }
        if (rc == 1) {
            rlock_set_count(args[0], 1);
            return CVM_TRUE;
        }
        return CVM_FALSE;
    }
    if (rlock_count(args[0]) == 0) {
        rlock_set_count(args[0], 1);
    }
    return CVM_TRUE;
}

__attribute__((noinline, cold))
static CvmValue lock_m_exit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return lock_m_release(vm, args, argc >= 1 ? 1 : 0, kw);
}

__attribute__((noinline, cold))
static CvmValue lock_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    int64_t n = (argc >= 1) ? rlock_count(args[0]) : 0;
    const char *s = n > 0 ? "<locked _thread.lock object>" : "<unlocked _thread.lock object>";
    return cvm_string_new(vm, s, (uint32_t)strlen(s));
}

__attribute__((noinline, cold))
static CvmType *lock_make_type(CvmVM *vm) {
    CvmValue nv = cvm_string_new(vm, "lock", 4);
    CvmTuple *bases = cvm_tuple_new(vm, 1);
    cvm_incref(cvm_from_obj(vm->type_object));
    bases->items[0] = cvm_from_obj(vm->type_object);
    CvmType *t = cvm_type_new(vm, nv, bases, NULL, vm->type_type, 0);
    cvm_decref(vm, nv);
    cvm_decref(vm, cvm_from_obj(bases));
    if (t == NULL) return NULL;
    t->tp_call = lock_ctor;
    CvmValue km = cvm_string_new(vm, "__module__", 10);
    CvmValue vm_s = cvm_string_new(vm, "_thread", 7);
    cvm_dict_set(vm, t->dict, km, vm_s);
    cvm_decref(vm, vm_s);
    cvm_decref(vm, km);
    rlock_reg(vm, t, "acquire", lock_m_acquire);
    rlock_reg(vm, t, "acquire_lock", lock_m_acquire);
    rlock_reg(vm, t, "release", lock_m_release);
    rlock_reg(vm, t, "release_lock", lock_m_release);
    rlock_reg(vm, t, "__enter__", lock_m_enter);
    rlock_reg(vm, t, "__exit__", lock_m_exit);
    rlock_reg(vm, t, "locked", rlock_m_locked);
    rlock_reg(vm, t, "locked_lock", rlock_m_locked);
    rlock_reg(vm, t, "__repr__", lock_m_repr);
    return t;
}

__attribute__((noinline, cold))
static CvmValue bi_cvm_thread_spawn(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || vm->go_thread_spawn == NULL) {
        cvm_set_exception(vm, "RuntimeError", "threading unavailable");
        return CVM_UNBOUND;
    }
    CvmValue t_args = (argc >= 2) ? args[1] : CVM_NONE;
    CvmValue t_kw = (argc >= 3) ? args[2] : CVM_NONE;
    uint8_t daemon = (argc >= 4 && cvm_val_truthy_full(vm, args[3])) ? 1U : 0U;
    uint64_t ident = 0;
    int rc = vm->go_thread_spawn(vm->vm_id, args[0], t_args, t_kw, daemon, &ident);
    if (rc < 0) {
        cvm_set_exception(vm, "RuntimeError", "can't start new thread");
        return CVM_UNBOUND;
    }
    return cvm_int_from_i64(vm, (int64_t)ident);
}

__attribute__((noinline, cold))
static CvmValue bi_cvm_thread_join(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || vm->go_thread_join == NULL) return CVM_NONE;
    int64_t ident = 0;
    if (!cvm_val_as_i64(args[0], &ident)) return CVM_NONE;
    double timeout = -1.0;
    if (argc >= 2 && args[1] != CVM_NONE) {
        if (!lock_val_as_f64(args[1], &timeout)) {
            cvm_set_exception(vm, "TypeError", "timeout must be a number");
            return CVM_UNBOUND;
        }
    }
    vm->go_thread_join(vm->vm_id, (uint64_t)ident, timeout);
    return CVM_NONE;
}

__attribute__((noinline, cold))
static CvmValue bi_cvm_thread_is_alive(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || vm->go_thread_is_alive == NULL) return CVM_FALSE;
    int64_t ident = 0;
    if (!cvm_val_as_i64(args[0], &ident)) return CVM_FALSE;
    return cvm_from_bool(vm->go_thread_is_alive(vm->vm_id, (uint64_t)ident) != 0);
}

__attribute__((noinline, cold))
static CvmValue bi_cvm_thread_ident(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    if (vm->go_thread_ident != NULL) {
        return cvm_int_from_i64(vm, (int64_t)vm->go_thread_ident(vm->vm_id));
    }
    return cvm_from_smi(1);
}

void cvm_thread_install(CvmVM *vm, CvmValue module) {
    CvmType *t = rlock_make_type(vm);
    if (t != NULL) {
        module_set_str(vm, module, "RLock", cvm_from_obj(t));
        cvm_decref(vm, cvm_from_obj(t));
    }
    CvmType *lt = lock_make_type(vm);
    if (lt != NULL) {
        module_set_str(vm, module, "Lock", cvm_from_obj(lt));
        module_set_str(vm, module, "allocate_lock", cvm_from_obj(lt));
        module_set_str(vm, module, "allocate", cvm_from_obj(lt));
        module_set_str(vm, module, "LockType", cvm_from_obj(lt));
        cvm_decref(vm, cvm_from_obj(lt));
    }
    module_reg_builtin(vm, module, "_cvm_spawn", bi_cvm_thread_spawn);
    module_reg_builtin(vm, module, "_cvm_join", bi_cvm_thread_join);
    module_reg_builtin(vm, module, "_cvm_is_alive", bi_cvm_thread_is_alive);
    module_reg_builtin(vm, module, "_cvm_get_ident", bi_cvm_thread_ident);
}

/* --- Builtin Type Constructors (tp_call) --- */

static CvmValue ctor_bool(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    if (argc == 0) return CVM_FALSE;
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_GO_PROXY) {
        bool t = cvm_proxy_bool(vm, (CvmGoProxy *)cvm_as_obj(args[0]));
        if (vm->exc_pending) return CVM_UNBOUND;
        return cvm_from_bool(t);
    }
    if (cvm_is_obj(args[0])) {
        bool t = cvm_val_truthy_full(vm, args[0]);
        if (vm->exc_pending) return CVM_UNBOUND;
        return cvm_from_bool(t);
    }
    return cvm_from_bool(cvm_val_truthy(args[0]));
}

static CvmValue ctor_int(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (kw != NULL && kw->count > 0 && argc <= 1) {
        CvmValue kb = cvm_string_new(vm, "base", 4);
        CvmValue bv = CVM_UNBOUND;
        bool has_base = cvm_dict_get(kw, kb, &bv);
        cvm_decref(vm, kb);
        if (has_base) {
            int64_t base = 10;
            if (!cvm_val_as_i64(bv, &base)) {
                cvm_set_exception(vm, "TypeError", "int() can't convert non-string with explicit base");
                return CVM_UNBOUND;
            }
            if (argc == 0) {
                cvm_set_exception(vm, "TypeError", "int() missing string argument");
                return CVM_UNBOUND;
            }
            char tmp[8];
            const char *p = NULL;
            uint32_t l = 0;
            if (cvm_str_view(args[0], tmp, &p, &l)) {
                return cvm_bigint_from_str(vm, p, l, (int)base);
            }
            const uint8_t *bp = NULL;
            uint32_t bl = 0;
            if (cvm_bytes_view(args[0], &bp, &bl)) {
                return cvm_bigint_from_str(vm, (const char *)bp, bl, (int)base);
            }
            cvm_set_exception(vm, "TypeError", "int() can't convert non-string with explicit base");
            return CVM_UNBOUND;
        }
    }
    if (argc == 0) return cvm_from_smi(0);
    if (argc == 1) {
        if (cvm_is_int_like(args[0])) {
            if (args[0] == CVM_TRUE) return cvm_from_smi(1);
            if (args[0] == CVM_FALSE) return cvm_from_smi(0);
            if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_INSTANCE) {
                CvmValue bv = ((const CvmInstance *)cvm_as_obj(args[0]))->base_val;
                (void)cls;
                (void)kw;
                return ctor_int(vm, cls, &bv, 1, NULL);
            }
            cvm_incref(args[0]);
            return args[0];
        }
        if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_FLOAT) {
            double d = ((const CvmFloat *)cvm_as_obj(args[0]))->val;
            if (isnan(d)) {
                cvm_set_exception(vm, "ValueError", "cannot convert float NaN to integer");
                return CVM_UNBOUND;
            }
            if (isinf(d)) {
                cvm_set_exception(vm, "OverflowError", "cannot convert float infinity to integer");
                return CVM_UNBOUND;
            }
            if (d >= -9223372036854775808.0 && d < 9223372036854775808.0) {
                return cvm_bigint_from_i64(vm, (int64_t)d);
            }
            /* Exact conversion for |d| >= 2^63: decompose d = m * 2^e with
             * an integral 53-bit mantissa and shift into a bigint. */
            int exp2 = 0;
            double frac = frexp(d, &exp2);
            uint64_t mant = (uint64_t)ldexp(frac < 0 ? -frac : frac, 53);
            CvmValue base = cvm_bigint_from_u64(vm, mant, d < 0);
            if (base == CVM_UNBOUND) return CVM_UNBOUND;
            if (exp2 <= 53) {
                return base;
            }
            CvmValue shift = cvm_from_smi((int64_t)(exp2 - 53));
            CvmValue r = cvm_int_lshift(vm, base, shift);
            cvm_decref(vm, base);
            return r;
        }
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        if (cvm_str_view(args[0], tmp, &p, &l)) {
            return cvm_bigint_from_str(vm, p, l, 10);
        }
        {
            const uint8_t *bp = NULL;
            uint32_t bl = 0;
            if (cvm_bytes_view(args[0], &bp, &bl)) {
                return cvm_bigint_from_str(vm, (const char *)bp, bl, 10);
            }
        }
        if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_INSTANCE) {
            CvmInstance *inst = (CvmInstance *)cvm_as_obj(args[0]);
            CvmValue ki = cvm_string_new(vm, "__int__", 7);
            CvmValue fn = cvm_type_lookup_mro(inst->type, ki);
            cvm_decref(vm, ki);
            if (fn == CVM_UNBOUND) {
                CvmValue kx = cvm_string_new(vm, "__index__", 9);
                fn = cvm_type_lookup_mro(inst->type, kx);
                cvm_decref(vm, kx);
            }
            if (fn != CVM_UNBOUND) {
                return cvm_call_value(vm, fn, &args[0], 1, NULL);
            }
            if (inst->base_val != CVM_UNBOUND) {
                return ctor_int(vm, cls, &inst->base_val, 1, NULL);
            }
        }
        if (cvm_is_obj(args[0])) {
            static const char *const dunders[2] = {"__int__", "__index__"};
            for (int di = 0; di < 2; di++) {
                CvmValue k = cvm_string_new(vm, dunders[di], (uint32_t)strlen(dunders[di]));
                CvmValue fn = cvm_getattr(vm, args[0], k);
                cvm_decref(vm, k);
                if (fn == CVM_UNBOUND) {
                    if (vm->exc_pending) cvm_clear_exception(vm);
                    continue;
                }
                CvmValue r = cvm_call_value(vm, fn, NULL, 0, NULL);
                cvm_decref(vm, fn);
                if (r == CVM_UNBOUND) return CVM_UNBOUND;
                if (cvm_is_int_like(r)) {
                    if (cvm_is_obj(r) && cvm_as_obj(r)->kind == CVM_OBJ_INSTANCE) {
                        CvmValue bv = ((const CvmInstance *)cvm_as_obj(r))->base_val;
                        cvm_decref(vm, r);
                        return ctor_int(vm, cls, &bv, 1, NULL);
                    }
                    return r;
                }
                cvm_decref(vm, r);
                cvm_set_exception(vm, "TypeError", "int() argument must be a string or a number");
                return CVM_UNBOUND;
            }
        }
        cvm_set_exception(vm, "TypeError", "int() argument must be a string or a number");
        return CVM_UNBOUND;
    }
    if (argc == 2) {
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        int64_t base = 10;
        if (!cvm_val_as_i64(args[1], &base)) {
            cvm_set_exception(vm, "TypeError", "int() can't convert non-string with explicit base");
            return CVM_UNBOUND;
        }
        if (cvm_str_view(args[0], tmp, &p, &l)) {
            return cvm_bigint_from_str(vm, p, l, (int)base);
        }
        {
            const uint8_t *bp = NULL;
            uint32_t bl = 0;
            if (cvm_bytes_view(args[0], &bp, &bl)) {
                return cvm_bigint_from_str(vm, (const char *)bp, bl, (int)base);
            }
        }
        cvm_set_exception(vm, "TypeError", "int() can't convert non-string with explicit base");
        return CVM_UNBOUND;
    }
    cvm_set_exception(vm, "TypeError", "int() takes at most 2 arguments");
    return CVM_UNBOUND;
}

static bool cvm_parse_float_str(const char *p, uint32_t l, double *out) {
    uint32_t s = 0, e = l;
    while (s < e && (p[s] == ' ' || p[s] == '\t' || p[s] == '\n' ||
                     p[s] == '\r' || p[s] == '\v' || p[s] == '\f')) {
        s++;
    }
    while (e > s && (p[e - 1] == ' ' || p[e - 1] == '\t' || p[e - 1] == '\n' ||
                     p[e - 1] == '\r' || p[e - 1] == '\v' || p[e - 1] == '\f')) {
        e--;
    }
    if (s == e) return false;
    uint32_t n = e - s;
    const char *src = p + s;

    /* Reject C hex floats (0x... / +0x... / -0x...) which Python float() forbids. */
    uint32_t k0 = (src[0] == '+' || src[0] == '-') ? 1U : 0U;
    if (k0 + 1U < n && src[k0] == '0' && (src[k0 + 1U] == 'x' || src[k0 + 1U] == 'X')) {
        return false;
    }

    /* Validate PEP 515 underscores: '_' is only valid strictly between two ASCII digits. */
    char sbuf[256];
    char *buf = (n < sizeof(sbuf)) ? sbuf : (char *)malloc((size_t)n + 1U);
    if (!buf) abort();
    uint32_t w = 0;
    bool ok = true;
    for (uint32_t i = 0; i < n; i++) {
        char ch = src[i];
        if (ch == '_') {
            if (i == 0 || i + 1U >= n) { ok = false; break; }
            char prev = src[i - 1U];
            char next = src[i + 1U];
            if (prev < '0' || prev > '9' || next < '0' || next > '9') {
                ok = false;
                break;
            }
            continue;
        }
        buf[w++] = ch;
    }
    buf[w] = '\0';
    double d = 0.0;
    if (ok && w > 0) {
        char *end = NULL;
        d = strtod(buf, &end);
        ok = (end == buf + w);
    } else {
        ok = false;
    }
    if (buf != sbuf) free(buf);
    if (ok) *out = d;
    return ok;
}

static CvmValue ctor_float(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    if (argc == 0) return cvm_float_new(vm, 0.0);
    if (cvm_is_int_like(args[0])) return cvm_float_new(vm, cvm_int_to_double(args[0]));
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_FLOAT) {
        cvm_incref(args[0]);
        return args[0];
    }
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (cvm_str_view(args[0], tmp, &p, &l)) {
        double d = 0.0;
        if (cvm_parse_float_str(p, l, &d)) return cvm_float_new(vm, d);
        cvm_set_exception(vm, "ValueError", "could not convert string to float");
        return CVM_UNBOUND;
    }
    {
        const uint8_t *bp = NULL;
        uint32_t bl = 0;
        if (cvm_bytes_view(args[0], &bp, &bl)) {
            double d = 0.0;
            if (cvm_parse_float_str((const char *)bp, bl, &d)) return cvm_float_new(vm, d);
            cvm_set_exception(vm, "ValueError", "could not convert string to float");
            return CVM_UNBOUND;
        }
    }
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(args[0]);
        CvmValue kf = cvm_string_new_ascii(vm, "__float__", 9);
        CvmValue fn = cvm_type_lookup_mro(inst->type, kf);
        cvm_decref(vm, kf);
        if (fn != CVM_UNBOUND) {
            return cvm_call_value(vm, fn, &args[0], 1, NULL);
        }
        CvmValue kx = cvm_string_new_ascii(vm, "__index__", 9);
        fn = cvm_type_lookup_mro(inst->type, kx);
        cvm_decref(vm, kx);
        if (fn != CVM_UNBOUND) {
            CvmValue iv = cvm_call_value(vm, fn, &args[0], 1, NULL);
            if (iv == CVM_UNBOUND) return CVM_UNBOUND;
            double d = cvm_int_to_double(iv);
            cvm_decref(vm, iv);
            return cvm_float_new(vm, d);
        }
    }
    if (cvm_is_obj(args[0])) {
        static const char *const dunders[3] = {"__float__", "__int__", "__index__"};
        for (int di = 0; di < 3; di++) {
            CvmValue k = cvm_string_new(vm, dunders[di], (uint32_t)strlen(dunders[di]));
            CvmValue fn = cvm_getattr(vm, args[0], k);
            cvm_decref(vm, k);
            if (fn == CVM_UNBOUND) {
                if (vm->exc_pending) cvm_clear_exception(vm);
                continue;
            }
            CvmValue r = cvm_call_value(vm, fn, NULL, 0, NULL);
            cvm_decref(vm, fn);
            if (r == CVM_UNBOUND) return CVM_UNBOUND;
            if (cvm_is_obj(r) && cvm_as_obj(r)->kind == CVM_OBJ_FLOAT) {
                return r;
            }
            if (cvm_is_int_like(r)) {
                double d = cvm_int_to_double(r);
                cvm_decref(vm, r);
                return cvm_float_new(vm, d);
            }
            cvm_decref(vm, r);
            break;
        }
    }
    cvm_set_exception(vm, "TypeError", "float() argument must be a string or a number");
    return CVM_UNBOUND;
}

static CvmValue ctor_str(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls;
    if (argc == 0) return cvm_string_new(vm, "", 0);
    if (argc >= 2) {
        const uint8_t *bp = NULL;
        uint32_t bl = 0;
        if (cvm_bytes_view(args[0], &bp, &bl)) {
            char etmp[8];
            const char *ep = NULL;
            uint32_t el = 0;
            char enc_buf[64];
            const char *enc = "utf-8";
            CvmValue enc_val = args[1];
            if (enc_val == CVM_UNBOUND && kw != NULL) {
                CvmValue k = cvm_string_new(vm, "encoding", 8);
                CvmValue ev = CVM_UNBOUND;
                if (cvm_dict_get(kw, k, &ev)) enc_val = ev;
                cvm_decref(vm, k);
            }
            if (cvm_str_view(enc_val, etmp, &ep, &el)) {
                if (el >= sizeof(enc_buf)) el = sizeof(enc_buf) - 1;
                memcpy(enc_buf, ep, el);
                enc_buf[el] = '\0';
                enc = enc_buf;
            }
            char err_buf[64];
            const char *errs = "strict";
            CvmValue err_val = (argc >= 3) ? args[2] : CVM_UNBOUND;
            if (err_val == CVM_UNBOUND && kw != NULL) {
                CvmValue k2 = cvm_string_new(vm, "errors", 6);
                CvmValue ev2 = CVM_UNBOUND;
                if (cvm_dict_get(kw, k2, &ev2)) err_val = ev2;
                cvm_decref(vm, k2);
            }
            if (err_val != CVM_UNBOUND && cvm_str_view(err_val, etmp, &ep, &el)) {
                if (el >= sizeof(err_buf)) el = sizeof(err_buf) - 1;
                memcpy(err_buf, ep, el);
                err_buf[el] = '\0';
                errs = err_buf;
            }
            return cvm_bytes_decode_val_errs(vm, bp, bl, enc, errs);
        }
    }
    (void)kw;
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
    CvmTuple *t = cvm_tuple_new(vm, tmp->len);
    for (uint32_t i = 0; i < tmp->len; i++) {
        cvm_incref(tmp->items[i]);
        t->items[i] = tmp->items[i];
    }
    cvm_tuple_finalize_gc(vm, t);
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
            if (cvm_is_int_like(args[0])) {
                stop = (cvm_int_cmp(args[0], cvm_from_smi(0)) < 0) ? 0 : INT64_MAX;
            } else {
                cvm_set_exception(vm, "TypeError", "range() integer end argument expected");
                return CVM_UNBOUND;
            }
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

static CvmValue time_perf_counter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return cvm_float_new(vm, (double)ts.tv_sec + (double)ts.tv_nsec * 1e-9);
}

static CvmValue time_wall_time(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    struct timespec ts;
    clock_gettime(CLOCK_REALTIME, &ts);
    return cvm_float_new(vm, (double)ts.tv_sec + (double)ts.tv_nsec * 1e-9);
}

static CvmValue time_time_ns(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    struct timespec ts;
    clock_gettime(CLOCK_REALTIME, &ts);
    int64_t ns = (int64_t)ts.tv_sec * 1000000000LL + (int64_t)ts.tv_nsec;
    return cvm_int_from_i64(vm, ns);
}

static CvmValue time_sleep(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "sleep() takes exactly 1 argument");
        return CVM_UNBOUND;
    }
    double secs = 0.0;
    int64_t isecs = 0;
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_FLOAT) {
        secs = ((const CvmFloat *)cvm_as_obj(args[0]))->val;
    } else if (cvm_val_as_i64(args[0], &isecs)) {
        secs = (double)isecs;
    } else {
        cvm_set_exception(vm, "TypeError", "a real number is required");
        return CVM_UNBOUND;
    }
    if (secs < 0.0) {
        cvm_set_exception(vm, "ValueError", "sleep length must be non-negative");
        return CVM_UNBOUND;
    }
    if (secs > 0.0) {
        if (vm->go_thread_sleep != NULL) {
            if (vm->go_thread_sleep(vm->vm_id, secs) < 0) {
                cvm_set_exception(vm, "SystemExit", "VM shutdown");
                return CVM_UNBOUND;
            }
        } else {
            struct timespec req;
            req.tv_sec = (time_t)secs;
            req.tv_nsec = (long)((secs - (double)req.tv_sec) * 1e9);
            nanosleep(&req, NULL);
        }
    }
    return CVM_NONE;
}

__attribute__((noinline, cold))
void cvm_time_sleep_install(CvmVM *vm, CvmDict *d) {
    CvmValue nv = cvm_string_new(vm, "sleep", 5);
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, time_sleep, nv);
    cvm_dict_set(vm, d, nv, cvm_from_obj(bf));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, nv);
}

static CvmValue mon_noop(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm;
    (void)args;
    (void)argc;
    (void)kw;
    cvm_incref(CVM_NONE);
    return CVM_NONE;
}

enum {
    CVM_MONITORING_TOOLS = 6,
    CVM_MONITORING_EVENT_SLOTS = 19,
};

typedef struct CvmMonitoringTool {
    bool in_use;
    CvmValue name;
    uint32_t events;
    CvmValue callbacks[CVM_MONITORING_EVENT_SLOTS];
    CvmValue *local_codes;
    uint32_t *local_masks;
    uint32_t local_len;
    uint32_t local_cap;
} CvmMonitoringTool;

struct CvmMonitoringState {
    CvmMonitoringTool tools[CVM_MONITORING_TOOLS];
    uint64_t generation;
    CvmValue disable;
    CvmValue missing;
};

static CvmMonitoringState *cvm_monitoring_state(CvmVM *vm) {
    if (vm->monitoring_state != NULL) return vm->monitoring_state;
    CvmMonitoringState *st = (CvmMonitoringState *)calloc(1, sizeof(CvmMonitoringState));
    if (st == NULL) abort();
    for (int i = 0; i < CVM_MONITORING_TOOLS; i++) {
        st->tools[i].name = CVM_UNBOUND;
        for (int j = 0; j < CVM_MONITORING_EVENT_SLOTS; j++) {
            st->tools[i].callbacks[j] = CVM_UNBOUND;
        }
    }
    st->disable = cvm_from_obj(cvm_instance_new(vm, vm->type_object));
    st->missing = cvm_from_obj(cvm_instance_new(vm, vm->type_object));
    vm->monitoring_state = st;
    return st;
}

static void mon_release_value(CvmVM *vm, CvmValue *v) {
    if (*v != CVM_UNBOUND) {
        CvmValue old = *v;
        *v = CVM_UNBOUND;
        cvm_decref(vm, old);
    }
}

static void mon_clear_tool_storage(CvmVM *vm, CvmMonitoringTool *t) {
    for (int j = 0; j < CVM_MONITORING_EVENT_SLOTS; j++) {
        mon_release_value(vm, &t->callbacks[j]);
    }
    for (uint32_t i = 0; i < t->local_len; i++) {
        mon_release_value(vm, &t->local_codes[i]);
    }
    free(t->local_codes);
    free(t->local_masks);
    t->local_codes = NULL;
    t->local_masks = NULL;
    t->local_len = 0;
    t->local_cap = 0;
    t->events = 0;
}

void cvm_monitoring_destroy(CvmVM *vm) {
    CvmMonitoringState *st = vm->monitoring_state;
    if (st == NULL) return;
    vm->monitoring_state = NULL;
    for (int i = 0; i < CVM_MONITORING_TOOLS; i++) {
        CvmMonitoringTool *t = &st->tools[i];
        mon_clear_tool_storage(vm, t);
        mon_release_value(vm, &t->name);
        t->in_use = false;
    }
    mon_release_value(vm, &st->disable);
    mon_release_value(vm, &st->missing);
    free(st);
}

static bool mon_check_argc(CvmVM *vm, uint32_t argc, uint32_t want, const char *name) {
    if (argc != want) {
        char buf[128];
        snprintf(buf, sizeof(buf), "%s expected %u arguments, got %u", name, want, (unsigned)argc);
        cvm_set_exception(vm, "TypeError", buf);
        return false;
    }
    return true;
}

static bool mon_as_i64(CvmVM *vm, CvmValue v, int64_t *out) {
    if (cvm_val_as_i64(v, out)) return true;
    char tmp[8];
    const char *p = "object";
    uint32_t l = 6;
    CvmType *tp = cvm_val_type(vm, v);
    if (tp != NULL) cvm_str_view(tp->name, tmp, &p, &l);
    char buf[128];
    snprintf(buf, sizeof(buf), "'%.*s' object cannot be interpreted as an integer",
             (int)(l < 80 ? l : 80), p);
    cvm_set_exception(vm, "TypeError", buf);
    return false;
}

static bool mon_tool_id(CvmVM *vm, CvmValue v, int *out) {
    int64_t n = 0;
    if (!mon_as_i64(vm, v, &n)) return false;
    if (n < 0 || n >= CVM_MONITORING_TOOLS) {
        char buf[128];
        snprintf(buf, sizeof(buf), "invalid tool %lld (must be between 0 and 5)", (long long)n);
        cvm_set_exception(vm, "ValueError", buf);
        return false;
    }
    *out = (int)n;
    return true;
}

static bool mon_event_mask(CvmVM *vm, CvmValue v, uint32_t *out) {
    int64_t n = 0;
    if (!mon_as_i64(vm, v, &n)) return false;
    if (n < 0 || n > ((1LL << 19) - 1LL)) {
        char buf[128];
        snprintf(buf, sizeof(buf), "invalid event set 0x%x", (unsigned)(uint32_t)n);
        cvm_set_exception(vm, "ValueError", buf);
        return false;
    }
    *out = (uint32_t)n;
    return true;
}

static bool mon_one_event(CvmVM *vm, CvmValue v, int *out) {
    int64_t n = 0;
    if (!cvm_val_as_i64(v, &n)) {
        cvm_set_exception(vm, "ValueError", "The callback can only be set for one event at a time");
        return false;
    }
    if (n <= 0 || n > ((1LL << 19) - 1LL) || (n & (n - 1)) != 0) {
        cvm_set_exception(vm, "ValueError", "The callback can only be set for one event at a time");
        return false;
    }
    int idx = 0;
    while (((n >> idx) & 1LL) == 0) idx++;
    if (idx < 0 || idx >= CVM_MONITORING_EVENT_SLOTS) {
        cvm_set_exception(vm, "ValueError", "The callback can only be set for one event at a time");
        return false;
    }
    *out = idx;
    return true;
}

static CvmValue mon_use_tool_id(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!mon_check_argc(vm, argc, 2, "use_tool_id")) return CVM_UNBOUND;
    int id = 0;
    if (!mon_tool_id(vm, args[0], &id)) return CVM_UNBOUND;
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (!cvm_str_view(args[1], tmp, &p, &l)) {
        cvm_set_exception(vm, "ValueError", "tool name must be a str");
        return CVM_UNBOUND;
    }
    CvmMonitoringState *st = cvm_monitoring_state(vm);
    CvmMonitoringTool *t = &st->tools[id];
    if (t->in_use) {
        char buf[96];
        snprintf(buf, sizeof(buf), "tool %d is already in use", id);
        cvm_set_exception(vm, "ValueError", buf);
        return CVM_UNBOUND;
    }
    mon_clear_tool_storage(vm, t);
    t->in_use = true;
    t->name = args[1];
    cvm_incref(t->name);
    return CVM_NONE;
}

static CvmValue mon_free_tool_id(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!mon_check_argc(vm, argc, 1, "free_tool_id")) return CVM_UNBOUND;
    int id = 0;
    if (!mon_tool_id(vm, args[0], &id)) return CVM_UNBOUND;
    CvmMonitoringState *st = cvm_monitoring_state(vm);
    CvmMonitoringTool *t = &st->tools[id];
    mon_clear_tool_storage(vm, t);
    mon_release_value(vm, &t->name);
    t->in_use = false;
    return CVM_NONE;
}

static CvmValue mon_clear_tool_id(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!mon_check_argc(vm, argc, 1, "clear_tool_id")) return CVM_UNBOUND;
    int id = 0;
    if (!mon_tool_id(vm, args[0], &id)) return CVM_UNBOUND;
    CvmMonitoringState *st = cvm_monitoring_state(vm);
    mon_clear_tool_storage(vm, &st->tools[id]);
    return CVM_NONE;
}

static CvmValue mon_get_tool(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!mon_check_argc(vm, argc, 1, "get_tool")) return CVM_UNBOUND;
    int id = 0;
    if (!mon_tool_id(vm, args[0], &id)) return CVM_UNBOUND;
    CvmMonitoringState *st = cvm_monitoring_state(vm);
    CvmMonitoringTool *t = &st->tools[id];
    if (!t->in_use || t->name == CVM_UNBOUND) return CVM_NONE;
    cvm_incref(t->name);
    return t->name;
}

static CvmValue mon_register_callback(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!mon_check_argc(vm, argc, 3, "register_callback")) return CVM_UNBOUND;
    int id = 0;
    if (!mon_tool_id(vm, args[0], &id)) return CVM_UNBOUND;
    int idx = 0;
    if (!mon_one_event(vm, args[1], &idx)) return CVM_UNBOUND;
    CvmMonitoringState *st = cvm_monitoring_state(vm);
    CvmMonitoringTool *t = &st->tools[id];
    if (!t->in_use) return CVM_NONE;
    CvmValue old = t->callbacks[idx];
    CvmValue ret = CVM_NONE;
    if (old != CVM_UNBOUND) {
        ret = old;
        cvm_incref(ret);
        cvm_decref(vm, old);
    }
    t->callbacks[idx] = args[2];
    cvm_incref(t->callbacks[idx]);
    return ret;
}

static CvmValue mon_set_events(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!mon_check_argc(vm, argc, 2, "set_events")) return CVM_UNBOUND;
    int id = 0;
    if (!mon_tool_id(vm, args[0], &id)) return CVM_UNBOUND;
    uint32_t mask = 0;
    if (!mon_event_mask(vm, args[1], &mask)) return CVM_UNBOUND;
    CvmMonitoringState *st = cvm_monitoring_state(vm);
    CvmMonitoringTool *t = &st->tools[id];
    if (!t->in_use) {
        char buf[96];
        snprintf(buf, sizeof(buf), "tool %d is not in use", id);
        cvm_set_exception(vm, "ValueError", buf);
        return CVM_UNBOUND;
    }
    t->events = mask;
    return CVM_NONE;
}

static CvmValue mon_get_events(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!mon_check_argc(vm, argc, 1, "get_events")) return CVM_UNBOUND;
    int id = 0;
    if (!mon_tool_id(vm, args[0], &id)) return CVM_UNBOUND;
    CvmMonitoringState *st = cvm_monitoring_state(vm);
    CvmMonitoringTool *t = &st->tools[id];
    return cvm_from_smi(t->in_use ? (int64_t)t->events : 0);
}

static bool mon_code_arg(CvmVM *vm, CvmValue v) {
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_CODE) return true;
    cvm_set_exception(vm, "TypeError", "expected a code object");
    return false;
}

static CvmValue mon_set_local_events(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!mon_check_argc(vm, argc, 3, "set_local_events")) return CVM_UNBOUND;
    int id = 0;
    if (!mon_tool_id(vm, args[0], &id)) return CVM_UNBOUND;
    if (!mon_code_arg(vm, args[1])) return CVM_UNBOUND;
    uint32_t mask = 0;
    if (!mon_event_mask(vm, args[2], &mask)) return CVM_UNBOUND;
    CvmMonitoringState *st = cvm_monitoring_state(vm);
    CvmMonitoringTool *t = &st->tools[id];
    if (!t->in_use) {
        char buf[96];
        snprintf(buf, sizeof(buf), "tool %d is not in use", id);
        cvm_set_exception(vm, "ValueError", buf);
        return CVM_UNBOUND;
    }
    uint32_t i = 0;
    while (i < t->local_len && t->local_codes[i] != args[1]) i++;
    if (mask == 0) {
        if (i < t->local_len) {
            mon_release_value(vm, &t->local_codes[i]);
            t->local_codes[i] = t->local_codes[t->local_len - 1];
            t->local_masks[i] = t->local_masks[t->local_len - 1];
            t->local_len--;
        }
        return CVM_NONE;
    }
    if (i < t->local_len) {
        t->local_masks[i] = mask;
        return CVM_NONE;
    }
    if (t->local_len == t->local_cap) {
        uint32_t ncap = t->local_cap ? t->local_cap * 2U : 4U;
        CvmValue *nc = (CvmValue *)realloc(t->local_codes, (size_t)ncap * sizeof(CvmValue));
        uint32_t *nm = (uint32_t *)realloc(t->local_masks, (size_t)ncap * sizeof(uint32_t));
        if (nc == NULL || nm == NULL) abort();
        t->local_codes = nc;
        t->local_masks = nm;
        t->local_cap = ncap;
    }
    t->local_codes[t->local_len] = args[1];
    cvm_incref(args[1]);
    t->local_masks[t->local_len] = mask;
    t->local_len++;
    return CVM_NONE;
}

static CvmValue mon_get_local_events(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (!mon_check_argc(vm, argc, 2, "get_local_events")) return CVM_UNBOUND;
    int id = 0;
    if (!mon_tool_id(vm, args[0], &id)) return CVM_UNBOUND;
    CvmMonitoringState *st = cvm_monitoring_state(vm);
    CvmMonitoringTool *t = &st->tools[id];
    if (!t->in_use) return cvm_from_smi(0);
    for (uint32_t i = 0; i < t->local_len; i++) {
        if (t->local_codes[i] == args[1]) return cvm_from_smi((int64_t)t->local_masks[i]);
    }
    return cvm_from_smi(0);
}

static CvmValue mon_restart_events(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args;
    (void)kw;
    if (argc != 0) {
        char buf[128];
        snprintf(buf, sizeof(buf), "sys.monitoring.restart_events() takes no arguments (%u given)", (unsigned)argc);
        cvm_set_exception(vm, "TypeError", buf);
        return CVM_UNBOUND;
    }
    CvmMonitoringState *st = cvm_monitoring_state(vm);
    st->generation++;
    return CVM_NONE;
}

static CvmValue sys_intern(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "intern() takes exactly 1 argument"); return CVM_UNBOUND; }
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue sys_get_int_max_str_digits(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    return cvm_from_smi((int64_t)vm->int_max_str_digits);
}

static CvmValue sys_set_int_max_str_digits(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "set_int_max_str_digits() takes exactly one argument");
        return CVM_UNBOUND;
    }
    int64_t v = 0;
    if (!cvm_val_as_i64(args[0], &v)) {
        cvm_set_exception(vm, "TypeError", "set_int_max_str_digits() argument must be an integer");
        return CVM_UNBOUND;
    }
    if (v < 0 || v > 2147483647LL) {
        cvm_set_exception(vm, "OverflowError", "int_max_str_digits is too large");
        return CVM_UNBOUND;
    }
    if (v != 0 && v < 640) {
        cvm_set_exception(vm, "ValueError", "int_max_str_digits must be either 0 or >= 640");
        return CVM_UNBOUND;
    }
    vm->int_max_str_digits = (int32_t)v;
    return CVM_NONE;
}

static CvmValue sys_audit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)args; (void)argc; (void)kw;
    return CVM_NONE;
}

__attribute__((noinline))
static CvmValue sys_getrefcount(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "sys.getrefcount() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmValue v = args[0];
    if (cvm_is_obj(v)) {
        CvmObjHeader *h = (CvmObjHeader *)cvm_as_obj(v);
        if (h != NULL) {
            return cvm_from_smi((int64_t)(h->refcnt & ~CVM_OBJ_IMMORTAL));
        }
    }
    return cvm_from_smi(1);
}

__attribute__((noinline))
static CvmValue sys_getsizeof(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (kw != NULL && cvm_dict_nentries(kw) != 0) {
        cvm_set_exception(vm, "TypeError", "getsizeof() takes no keyword arguments");
        return CVM_UNBOUND;
    }
    if (argc < 1 || argc > 2) {
        cvm_set_exception(vm, "TypeError", "getsizeof() expected 1 or 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue obj = args[0];
    bool has_default = (argc == 2);
    CvmValue def_val = has_default ? args[1] : CVM_UNBOUND;
    CvmType *tp = cvm_val_type(vm, obj);
    if (tp == NULL) {
        if (has_default) {
            cvm_incref(def_val);
            return def_val;
        }
        cvm_set_exception(vm, "TypeError", "Type does not define __sizeof__");
        return CVM_UNBOUND;
    }
    CvmValue k_sizeof = cvm_string_new(vm, "__sizeof__", 10);
    CvmValue method = cvm_type_lookup_mro(tp, k_sizeof);
    cvm_decref(vm, k_sizeof);
    if (method == CVM_UNBOUND) {
        if (has_default) {
            cvm_incref(def_val);
            return def_val;
        }
        cvm_set_exception(vm, "TypeError", "Type does not define __sizeof__");
        return CVM_UNBOUND;
    }
    /* method is borrowed from tp->mro; hold a ref across the call. */
    cvm_incref(method);
    CvmValue res = cvm_call_value(vm, method, &obj, 1, NULL);
    cvm_decref(vm, method);
    if (res == CVM_UNBOUND) {
        if (has_default && vm->exc_pending &&
            (strcmp(vm->exc_type, "TypeError") == 0 ||
             (vm->type_type_error != NULL && vm->exc_val != CVM_UNBOUND &&
              cvm_exc_matches(vm, vm->exc_val, cvm_from_obj(vm->type_type_error))))) {
            cvm_clear_exception(vm);
            cvm_incref(def_val);
            return def_val;
        }
        return CVM_UNBOUND;
    }
    CvmValue num = res;
    if (cvm_is_obj(res) && cvm_as_obj(res)->kind == CVM_OBJ_INSTANCE) {
        const CvmInstance *ri = (const CvmInstance *)cvm_as_obj(res);
        bool is_int_sub = false;
        if (ri->type != NULL && ri->type->mro != NULL && vm->type_int != NULL) {
            CvmValue int_tv = cvm_from_obj(vm->type_int);
            for (uint32_t i = 0; i < ri->type->mro->len; i++) {
                if (ri->type->mro->items[i] == int_tv) {
                    is_int_sub = true;
                    break;
                }
            }
        }
        if (is_int_sub && ri->base_val != CVM_UNBOUND) {
            num = ri->base_val;
        } else {
            cvm_decref(vm, res);
            if (has_default) {
                cvm_incref(def_val);
                return def_val;
            }
            cvm_set_exception(vm, "TypeError", "an integer is required");
            return CVM_UNBOUND;
        }
    }
    int64_t sz = 0;
    bool is_neg = false;
    bool is_big = false;
    if (cvm_is_smi(num)) {
        sz = cvm_as_smi(num);
        is_neg = (sz < 0);
    } else if (num == CVM_TRUE || num == CVM_FALSE) {
        sz = (num == CVM_TRUE) ? 1 : 0;
    } else if (cvm_is_obj(num) && cvm_as_obj(num)->kind == CVM_OBJ_BIGINT) {
        const CvmBigInt *bi = (const CvmBigInt *)cvm_as_obj(num);
        if (bi->hdr.aux != 0) {
            is_neg = true;
        } else if (cvm_bigint_to_i64(bi, &sz)) {
            is_neg = (sz < 0);
        } else {
            is_big = true;
        }
    } else {
        cvm_decref(vm, res);
        if (has_default) {
            cvm_incref(def_val);
            return def_val;
        }
        cvm_set_exception(vm, "TypeError", "an integer is required");
        return CVM_UNBOUND;
    }
    if (is_neg) {
        cvm_decref(vm, res);
        cvm_set_exception(vm, "ValueError", "__sizeof__() should return >= 0");
        return CVM_UNBOUND;
    }
    if (is_big) {
        if (num == res) {
            return res;
        }
        cvm_incref(num);
        cvm_decref(vm, res);
        return num;
    }
    cvm_decref(vm, res);
    /* Add GC header overhead for GC-tracked containers and user instances. */
    if (cvm_is_obj(obj)) {
        uint8_t k = cvm_as_obj(obj)->kind;
        if (k == CVM_OBJ_LIST || k == CVM_OBJ_DICT ||
            k == CVM_OBJ_SET || k == CVM_OBJ_FROZENSET ||
            k == CVM_OBJ_INSTANCE) {
            sz += 16;
        }
    }
    return cvm_from_smi(sz);
}

static CvmValue sys_getrecursionlimit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    return cvm_from_smi((int64_t)vm->max_frames);
}

static CvmValue sys_setrecursionlimit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "setrecursionlimit() takes 1 argument"); return CVM_UNBOUND; }
    return CVM_NONE;
}

static CvmValue sys_exit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc > 1) {
        cvm_set_exception(vm, "TypeError", "exit() takes at most 1 argument");
        return CVM_UNBOUND;
    }
    CvmTuple *targs = cvm_tuple_new(vm, 1);
    if (argc == 1) {
        cvm_incref(args[0]);
        targs->items[0] = args[0];
    } else {
        cvm_incref(CVM_NONE);
        targs->items[0] = CVM_NONE;
    }
    CvmException *exc = cvm_exception_new(vm, vm->type_system_exit, targs);
    cvm_decref(vm, cvm_from_obj(targs));
    cvm_raise_exc(vm, cvm_from_obj(exc));
    cvm_decref(vm, cvm_from_obj(exc));
    return CVM_UNBOUND;
}

static CvmValue sys_exception(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    if (vm->active_exc != CVM_UNBOUND && cvm_is_obj(vm->active_exc) &&
        (cvm_as_obj(vm->active_exc)->kind == CVM_OBJ_EXC ||
         cvm_as_obj(vm->active_exc)->kind == CVM_OBJ_INSTANCE)) {
        cvm_incref(vm->active_exc);
        return vm->active_exc;
    }
    return CVM_NONE;
}

static CvmValue sys_exc_info(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    CvmTuple *t = cvm_tuple_new(vm, 3);
    if (vm->active_exc != CVM_UNBOUND && cvm_is_obj(vm->active_exc) &&
        cvm_as_obj(vm->active_exc)->kind == CVM_OBJ_EXC) {
        CvmException *exc = (CvmException *)cvm_as_obj(vm->active_exc);
        if (exc->exc_type != NULL) {
            cvm_incref(cvm_from_obj(exc->exc_type));
            t->items[0] = cvm_from_obj(exc->exc_type);
        } else {
            t->items[0] = CVM_NONE;
        }
        cvm_incref(vm->active_exc);
        t->items[1] = vm->active_exc;
        cvm_incref(exc->tb);
        t->items[2] = exc->tb;
    } else if (vm->active_exc != CVM_UNBOUND && cvm_is_obj(vm->active_exc) &&
               cvm_as_obj(vm->active_exc)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(vm->active_exc);
        cvm_incref(cvm_from_obj(inst->type));
        t->items[0] = cvm_from_obj(inst->type);
        cvm_incref(vm->active_exc);
        t->items[1] = vm->active_exc;
        CvmValue ktb = cvm_string_new(vm, "__traceback__", 13);
        CvmValue tbv = CVM_NONE;
        if (!cvm_instance_get_slot(inst, ktb, &tbv, NULL)) tbv = CVM_NONE;
        cvm_decref(vm, ktb);
        cvm_incref(tbv);
        t->items[2] = tbv;
    } else {
        t->items[0] = CVM_NONE;
        t->items[1] = CVM_NONE;
        t->items[2] = CVM_NONE;
    }
    return cvm_from_obj(t);
}

static void mod_set_cstr(CvmVM *vm, CvmDict *d, const char *k, CvmValue v) {
    CvmValue kv = cvm_string_new(vm, k, (uint32_t)strlen(k));
    cvm_dict_set(vm, d, kv, v);
    cvm_decref(vm, kv);
}

static void mod_set_fn(CvmVM *vm, CvmDict *d, const char *name, CvmNativeFn fn) {
    CvmValue kv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, fn, kv);
    cvm_dict_set(vm, d, kv, cvm_from_obj(bf));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, kv);
}

static CvmValue make_frame_obj(CvmVM *vm, uint32_t idx) {
    CvmCallFrame *f = &vm->frames[idx];
    CvmDict *g = (f->globals != NULL) ? f->globals : vm->globals;
    CvmValue globals_v = cvm_from_obj(g);
    CvmValue locals_v = (f->locals_dict != NULL) ? cvm_from_obj(f->locals_dict) : globals_v;
    /* Materialize optimized-frame locals as a snapshot dict (CPython
     * f_locals semantics for function frames). Safe here: sys._getframe
     * runs with live stack cursors, unlike exception unwinding. */
    bool snap_owned = false;
    if (f->locals_dict == NULL && f->code != NULL &&
        f->code->varnames != NULL && f->code->varnames_len > 0) {
        CvmValue *loc_base = (idx + 1 < vm->fp) ? vm->frames[idx + 1].locals
                                                : vm->active_locals;
        if (loc_base != NULL) {
            uint32_t nmap = f->code->varnames_len < (uint32_t)f->callee_num_locals
                                ? f->code->varnames_len
                                : (uint32_t)f->callee_num_locals;
            CvmDict *snap = cvm_dict_new(vm, nmap > 0 ? nmap : 1);
            for (uint32_t i = 0; i < nmap; i++) {
                CvmValue v = loc_base[i];
                if (v == CVM_UNBOUND) continue;
                /* Compiler temporaries are not part of CPython f_locals. */
                char tt[8]; const char *tp2 = NULL; uint32_t tl2 = 0;
                if (cvm_str_view(f->code->varnames[i], tt, &tp2, &tl2) &&
                    tl2 >= 6 && memcmp(tp2, ".temp_", 6) == 0) continue;
                cvm_dict_set(vm, snap, f->code->varnames[i], v);
            }
            /* Closure/cell variables are part of CPython's f_locals too. */
            if (f->cells != NULL) {
                for (uint32_t ci = 0; ci < f->code->cellvars_len; ci++) {
                    if (ci >= f->num_cells) break;
                    CvmValue cv = f->cells[ci];
                    if (!cvm_is_obj(cv) || cvm_as_obj(cv)->kind != CVM_OBJ_CELL) continue;
                    CvmValue v = ((CvmCell *)cvm_as_obj(cv))->val;
                    if (v == CVM_UNBOUND) continue;
                    cvm_dict_set(vm, snap, f->code->cellvars[ci], v);
                }
            }
            if (!vm->exc_pending) {
                locals_v = cvm_from_obj(snap);
                snap_owned = true;
            } else {
                cvm_clear_exception(vm);
                cvm_decref(vm, cvm_from_obj(snap));
            }
        }
    }
    CvmValue back = CVM_NONE;
    if (idx > 0) back = make_frame_obj(vm, idx - 1);
    int64_t lineno = 0;
    int64_t lasti = -1;
    CvmValue code_v = CVM_NONE;
    if (f->code != NULL) {
        code_v = cvm_from_obj((void *)f->code);
        /* A frame's own saved ip lives in its callee frame's ip field
         * (return address written at call time). The top frame's current
         * ip is register-resident in dispatch and unavailable here:
         * report lasti=-1 (unknown position) for it. */
        const uint32_t *own_ip = (idx + 1 < vm->fp) ? vm->frames[idx + 1].ip : NULL;
        if (own_ip == NULL && idx + 1 == vm->fp && vm->sync_return_ip != NULL &&
            vm->sync_return_fp == vm->fp) {
            own_ip = vm->sync_return_ip;
        }
        if (own_ip != NULL && own_ip > f->code->code) {
            uint32_t pc = (uint32_t)(own_ip - f->code->code - 1);
            lineno = (int64_t)cvm_code_ip_to_lineno(f->code, pc);
            lasti = (int64_t)pc * 2;
        } else {
            lineno = (int64_t)cvm_code_ip_to_lineno(f->code, 0);
        }
    }
    CvmFrameObj *fr = cvm_frame_obj_new(vm, code_v, globals_v, locals_v, back, lineno, lasti);
    if (snap_owned) cvm_decref(vm, locals_v);
    if (back != CVM_NONE) cvm_decref(vm, back);
    return cvm_from_obj(fr);
}

static CvmValue sys_getframe(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    int64_t depth = 0;
    if (argc >= 1) {
        if (!cvm_val_as_i64(args[0], &depth) || depth < 0) {
            cvm_set_exception(vm, "ValueError", "call stack is not deep enough");
            return CVM_UNBOUND;
        }
    }
    if ((uint64_t)depth >= (uint64_t)vm->fp) {
        cvm_set_exception(vm, "ValueError", "call stack is not deep enough");
        return CVM_UNBOUND;
    }
    uint32_t idx = vm->fp - 1U - (uint32_t)depth;
    return make_frame_obj(vm, idx);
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
        mod_set_cstr(vm, m->dict, "__name__", nv);
        mod_set_cstr(vm, m->dict, "modules", cvm_from_obj(vm->modules));

        CvmList *argv = cvm_list_new(vm, 1);
        CvmValue empty = cvm_string_new(vm, "", 0);
        cvm_list_append(vm, argv, empty);
        cvm_decref(vm, empty);
        mod_set_cstr(vm, m->dict, "argv", cvm_from_obj(argv));
        cvm_decref(vm, cvm_from_obj(argv));

        CvmList *path = cvm_list_new(vm, 4);
        mod_set_cstr(vm, m->dict, "path", cvm_from_obj(path));
        cvm_decref(vm, cvm_from_obj(path));

        const char *vstr = "3.15.0 (main, Jan  1 2026, 00:00:00) [Clang 18.0.0]";
        CvmValue ver = cvm_string_new(vm, vstr, (uint32_t)strlen(vstr));
        mod_set_cstr(vm, m->dict, "version", ver);
        cvm_decref(vm, ver);

        CvmTuple *vi = cvm_tuple_new(vm, 5);
        vi->items[0] = cvm_from_smi(3);
        vi->items[1] = cvm_from_smi(15);
        vi->items[2] = cvm_from_smi(0);
        vi->items[3] = cvm_string_new(vm, "final", 5);
        vi->items[4] = cvm_from_smi(0);
        cvm_tuple_finalize_gc(vm, vi);
        mod_set_cstr(vm, m->dict, "version_info", cvm_from_obj(vi));
        cvm_decref(vm, cvm_from_obj(vi));

        mod_set_cstr(vm, m->dict, "hexversion", cvm_from_smi(0x030F00F0LL));
        CvmValue maxsz = cvm_int_from_i64(vm, 9223372036854775807LL);
        mod_set_cstr(vm, m->dict, "maxsize", maxsz);
        cvm_decref(vm, maxsz);
        mod_set_cstr(vm, m->dict, "maxunicode", cvm_from_smi(0x10FFFF));

        CvmValue bo = cvm_string_new(vm, "little", 6);
        mod_set_cstr(vm, m->dict, "byteorder", bo);
        cvm_decref(vm, bo);

#if defined(__APPLE__)
        CvmValue plat = cvm_string_new(vm, "darwin", 6);
#else
        CvmValue plat = cvm_string_new(vm, "linux", 5);
#endif
        mod_set_cstr(vm, m->dict, "platform", plat);
        cvm_decref(vm, plat);

        mod_set_fn(vm, m->dict, "intern", sys_intern);
        mod_set_fn(vm, m->dict, "get_int_max_str_digits", sys_get_int_max_str_digits);
        mod_set_fn(vm, m->dict, "set_int_max_str_digits", sys_set_int_max_str_digits);
        mod_set_fn(vm, m->dict, "audit", sys_audit);
        mod_set_fn(vm, m->dict, "getrefcount", sys_getrefcount);
        mod_set_fn(vm, m->dict, "getsizeof", sys_getsizeof);
        mod_set_fn(vm, m->dict, "gettrace", mon_noop);
        mod_set_fn(vm, m->dict, "getrecursionlimit", sys_getrecursionlimit);
        mod_set_fn(vm, m->dict, "setrecursionlimit", sys_setrecursionlimit);
        mod_set_fn(vm, m->dict, "exc_info", sys_exc_info);
        mod_set_fn(vm, m->dict, "exception", sys_exception);
        mod_set_fn(vm, m->dict, "_getframe", sys_getframe);
        mod_set_fn(vm, m->dict, "exit", sys_exit);

        {
            CvmValue mon_name = cvm_string_new(vm, "monitoring", 10);
            CvmModule *mon = cvm_module_new(vm, mon_name);
            mod_set_cstr(vm, mon->dict, "__name__", mon_name);
            cvm_decref(vm, mon_name);
            CvmValue ev_name = cvm_string_new(vm, "events", 6);
            CvmModule *ev = cvm_module_new(vm, ev_name);
            mod_set_cstr(vm, ev->dict, "__name__", ev_name);
            cvm_decref(vm, ev_name);
            mod_set_cstr(vm, ev->dict, "NO_EVENTS", cvm_from_smi(0));
            mod_set_cstr(vm, ev->dict, "PY_START", cvm_from_smi(1));
            mod_set_cstr(vm, ev->dict, "PY_RESUME", cvm_from_smi(2));
            mod_set_cstr(vm, ev->dict, "PY_RETURN", cvm_from_smi(4));
            mod_set_cstr(vm, ev->dict, "PY_YIELD", cvm_from_smi(8));
            mod_set_cstr(vm, ev->dict, "CALL", cvm_from_smi(16));
            mod_set_cstr(vm, ev->dict, "LINE", cvm_from_smi(32));
            mod_set_cstr(vm, ev->dict, "INSTRUCTION", cvm_from_smi(64));
            mod_set_cstr(vm, ev->dict, "JUMP", cvm_from_smi(128));
            mod_set_cstr(vm, ev->dict, "BRANCH_LEFT", cvm_from_smi(256));
            mod_set_cstr(vm, ev->dict, "BRANCH_RIGHT", cvm_from_smi(512));
            mod_set_cstr(vm, ev->dict, "STOP_ITERATION", cvm_from_smi(1024));
            mod_set_cstr(vm, ev->dict, "RAISE", cvm_from_smi(2048));
            mod_set_cstr(vm, ev->dict, "EXCEPTION_HANDLED", cvm_from_smi(4096));
            mod_set_cstr(vm, ev->dict, "PY_UNWIND", cvm_from_smi(8192));
            mod_set_cstr(vm, ev->dict, "PY_THROW", cvm_from_smi(16384));
            mod_set_cstr(vm, ev->dict, "RERAISE", cvm_from_smi(32768));
            mod_set_cstr(vm, ev->dict, "C_RETURN", cvm_from_smi(65536));
            mod_set_cstr(vm, ev->dict, "C_RAISE", cvm_from_smi(131072));
            mod_set_cstr(vm, ev->dict, "BRANCH", cvm_from_smi(262144));
            mod_set_cstr(vm, mon->dict, "events", cvm_from_obj(ev));
            cvm_decref(vm, cvm_from_obj(ev));
            CvmMonitoringState *mon_st = cvm_monitoring_state(vm);
            mod_set_cstr(vm, mon->dict, "DEBUGGER_ID", cvm_from_smi(0));
            mod_set_cstr(vm, mon->dict, "COVERAGE_ID", cvm_from_smi(1));
            mod_set_cstr(vm, mon->dict, "PROFILER_ID", cvm_from_smi(2));
            mod_set_cstr(vm, mon->dict, "OPTIMIZER_ID", cvm_from_smi(5));
            mod_set_cstr(vm, mon->dict, "DISABLE", mon_st->disable);
            mod_set_cstr(vm, mon->dict, "MISSING", mon_st->missing);
            mod_set_fn(vm, mon->dict, "use_tool_id", mon_use_tool_id);
            mod_set_fn(vm, mon->dict, "free_tool_id", mon_free_tool_id);
            mod_set_fn(vm, mon->dict, "clear_tool_id", mon_clear_tool_id);
            mod_set_fn(vm, mon->dict, "get_tool", mon_get_tool);
            mod_set_fn(vm, mon->dict, "register_callback", mon_register_callback);
            mod_set_fn(vm, mon->dict, "set_events", mon_set_events);
            mod_set_fn(vm, mon->dict, "get_events", mon_get_events);
            mod_set_fn(vm, mon->dict, "set_local_events", mon_set_local_events);
            mod_set_fn(vm, mon->dict, "get_local_events", mon_get_local_events);
            mod_set_fn(vm, mon->dict, "restart_events", mon_restart_events);
            mod_set_cstr(vm, m->dict, "monitoring", cvm_from_obj(mon));
            cvm_decref(vm, cvm_from_obj(mon));
        }

        cvm_dict_set(vm, vm->modules, nv, cvm_from_obj(m));
        cvm_decref(vm, nv);
        return m;
    }
    if (strcmp(name, "time") == 0 && vm->go_import == NULL) {
        CvmModule *m = cvm_module_new(vm, nv);
        mod_set_cstr(vm, m->dict, "__name__", nv);
        mod_set_fn(vm, m->dict, "perf_counter_ns", time_perf_counter_ns);
        mod_set_fn(vm, m->dict, "perf_counter", time_perf_counter);
        mod_set_fn(vm, m->dict, "monotonic", time_perf_counter);
        mod_set_fn(vm, m->dict, "monotonic_ns", time_perf_counter_ns);
        mod_set_fn(vm, m->dict, "time", time_wall_time);
        mod_set_fn(vm, m->dict, "time_ns", time_time_ns);
        mod_set_fn(vm, m->dict, "sleep", time_sleep);
        cvm_dict_set(vm, vm->modules, nv, cvm_from_obj(m));
        cvm_decref(vm, nv);
        return m;
    }

    cvm_decref(vm, nv);
    return NULL;
}

CvmValue cvm_import_name(CvmVM *vm, CvmValue name) {
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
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

static CvmValue bi_print(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    const char *sep = " ";
    uint32_t sep_len = 1;
    const char *end = "\n";
    uint32_t end_len = 1;
    char stmp[8], etmp[8];
    CvmValue sep_v = CVM_UNBOUND, end_v = CVM_UNBOUND, file_v = CVM_UNBOUND;
    bool flush_wanted = false;
    if (kw != NULL) {
        uint32_t nkw = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < nkw; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kw, i, &k, &v)) continue;
            char ktmp[8];
            const char *kp = NULL;
            uint32_t kl = 0;
            bool is_sep = cvm_str_view(k, ktmp, &kp, &kl) && kl == 3 && memcmp(kp, "sep", 3) == 0;
            bool is_end = false, is_file = false, is_flush = false;
            if (!is_sep && cvm_str_view(k, ktmp, &kp, &kl)) {
                is_end = (kl == 3 && memcmp(kp, "end", 3) == 0);
                is_file = (kl == 4 && memcmp(kp, "file", 4) == 0);
                is_flush = (kl == 5 && memcmp(kp, "flush", 5) == 0);
            }
            if (is_sep) {
                sep_v = v;
            } else if (is_end) {
                end_v = v;
            } else if (is_file) {
                file_v = v;
            } else if (is_flush) {
                flush_wanted = cvm_val_truthy(v);
            } else {
                char ktmp2[8];
                const char *kp2 = NULL;
                uint32_t kl2 = 0;
                char buf[128];
                if (cvm_str_view(k, ktmp2, &kp2, &kl2)) {
                    snprintf(buf, sizeof(buf), "print() got an unexpected keyword argument '%.*s'",
                             (int)(kl2 < 60 ? kl2 : 60), kp2);
                } else {
                    snprintf(buf, sizeof(buf), "print() got an unexpected keyword argument");
                }
                cvm_set_exception(vm, "TypeError", buf);
                return CVM_UNBOUND;
            }
        }
        if (sep_v != CVM_UNBOUND && sep_v != CVM_NONE) {
            cvm_str_view(sep_v, stmp, &sep, &sep_len);
        }
        if (end_v != CVM_UNBOUND && end_v != CVM_NONE) {
            cvm_str_view(end_v, etmp, &end, &end_len);
        }
    }
    /* Resolve the output target: explicit file= wins, otherwise the
     * current sys.stdout (looked up per call so redirect_stdout and
     * pytest capture replacements are honored). The default Go-host
     * stdout (a GO_PROXY) keeps the zero-crossing fwrite fast path. */
    CvmValue target = CVM_UNBOUND;
    bool explicit_file = false;
    if (file_v != CVM_UNBOUND && file_v != CVM_NONE) {
        target = file_v;
        explicit_file = true;
    } else if (vm->modules != NULL) {
        CvmValue ksys = cvm_string_new(vm, "sys", 3);
        CvmValue sysmod = CVM_UNBOUND;
        bool found = cvm_dict_get(vm->modules, ksys, &sysmod);
        cvm_decref(vm, ksys);
        if (found && cvm_is_obj(sysmod) && cvm_as_obj(sysmod)->kind == CVM_OBJ_MODULE) {
            CvmValue kout = cvm_string_new(vm, "stdout", 6);
            CvmValue out = CVM_UNBOUND;
            bool has_out = cvm_dict_get(((CvmModule *)cvm_as_obj(sysmod))->dict, kout, &out);
            cvm_decref(vm, kout);
            if (has_out) target = out;
        }
    }
    bool use_write_path = target != CVM_UNBOUND &&
        (explicit_file || !cvm_is_obj(target) || cvm_as_obj(target)->kind != CVM_OBJ_GO_PROXY);
    if (!use_write_path) {
        for (uint32_t i = 0; i < argc; i++) {
            if (i > 0 && sep_len > 0) fwrite(sep, 1, sep_len, stdout);
            CvmValue sv = cvm_val_to_str(vm, args[i]);
            if (sv == CVM_UNBOUND && vm->exc_pending) return CVM_UNBOUND;
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(sv, tmp, &p, &l) && l > 0) fwrite(p, 1, l, stdout);
            cvm_decref(vm, sv);
        }
        if (end_len > 0) fwrite(end, 1, end_len, stdout);
        fflush(stdout);
        return CVM_NONE;
    }
    /* Write path: call target.write(str) per piece (CPython semantics). */
    CvmValue kwkey = cvm_string_new(vm, "write", 5);
    CvmValue write_fn = cvm_getattr(vm, target, kwkey);
    cvm_decref(vm, kwkey);
    if (write_fn == CVM_UNBOUND) return CVM_UNBOUND;
    bool ok = true;
    for (uint32_t i = 0; ok && i < argc; i++) {
        if (i > 0 && sep_len > 0) {
            CvmValue piece = cvm_string_new(vm, sep, sep_len);
            CvmValue r = cvm_call_value(vm, write_fn, &piece, 1, NULL);
            cvm_decref(vm, piece);
            if (r == CVM_UNBOUND) { ok = false; break; }
            cvm_decref(vm, r);
        }
        CvmValue sv = cvm_val_to_str(vm, args[i]);
        if (sv == CVM_UNBOUND && vm->exc_pending) { ok = false; break; }
        CvmValue r = cvm_call_value(vm, write_fn, &sv, 1, NULL);
        cvm_decref(vm, sv);
        if (r == CVM_UNBOUND) { ok = false; break; }
        cvm_decref(vm, r);
    }
    if (ok && end_len > 0) {
        CvmValue piece = cvm_string_new(vm, end, end_len);
        CvmValue r = cvm_call_value(vm, write_fn, &piece, 1, NULL);
        cvm_decref(vm, piece);
        if (r == CVM_UNBOUND) ok = false;
        else cvm_decref(vm, r);
    }
    if (ok && flush_wanted) {
        CvmValue kfl = cvm_string_new(vm, "flush", 5);
        CvmValue flush_fn = cvm_getattr(vm, target, kfl);
        cvm_decref(vm, kfl);
        if (flush_fn == CVM_UNBOUND) {
            ok = false;
        } else {
            CvmValue r = cvm_call_value(vm, flush_fn, NULL, 0, NULL);
            cvm_decref(vm, flush_fn);
            if (r == CVM_UNBOUND) ok = false;
            else cvm_decref(vm, r);
        }
    }
    cvm_decref(vm, write_fn);
    return ok ? CVM_NONE : CVM_UNBOUND;
}

static CvmValue ctor_slice(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)cls; (void)kw;
    if (argc == 1) return cvm_from_obj(cvm_slice_new(vm, CVM_NONE, args[0], CVM_NONE));
    if (argc == 2) return cvm_from_obj(cvm_slice_new(vm, args[0], args[1], CVM_NONE));
    if (argc == 3) return cvm_from_obj(cvm_slice_new(vm, args[0], args[1], args[2]));
    cvm_set_exception(vm, "TypeError", "slice expected 1 to 3 arguments");
    return CVM_UNBOUND;
}

static CvmValue bi_format(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || argc > 2) {
        cvm_set_exception(vm, "TypeError", "format() takes 1 or 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue spec = (argc == 2) ? args[1] : cvm_from_sstr("", 0);
    return cvm_format_value(vm, args[0], spec, 0);
}

static CvmValue bi_ascii(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "ascii() takes 1 argument"); return CVM_UNBOUND; }
    return cvm_val_to_repr(vm, args[0]);
}

static bool bi_arg_to_index(CvmVM *vm, CvmValue v, int64_t *out) {
    if (cvm_val_as_i64(v, out)) return true;
    if (!cvm_is_obj(v)) return false;
    CvmValue k = cvm_string_new_ascii(vm, "__index__", 9);
    CvmValue fn = cvm_getattr(vm, v, k);
    cvm_decref(vm, k);
    if (fn == CVM_UNBOUND) {
        if (vm->exc_pending) {
            if (strcmp(vm->exc_type, "AttributeError") == 0) cvm_clear_exception(vm);
            else return false;
        }
        return false;
    }
    CvmValue r = cvm_call_value(vm, fn, NULL, 0, NULL);
    cvm_decref(vm, fn);
    if (r == CVM_UNBOUND) return false;
    bool ok = cvm_val_as_i64(r, out);
    if (!ok) {
        cvm_decref(vm, r);
        cvm_set_exception(vm, "TypeError", "__index__ returned non-int");
        return false;
    }
    cvm_decref(vm, r);
    return true;
}

static CvmValue bi_hex(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "hex() takes 1 argument"); return CVM_UNBOUND; }
    int64_t n = 0;
    if (!bi_arg_to_index(vm, args[0], &n)) {
        if (!vm->exc_pending) cvm_set_exception(vm, "TypeError", "hex() requires int");
        return CVM_UNBOUND;
    }
    char buf[32];
    int len = (n < 0) ? snprintf(buf, sizeof(buf), "-0x%llx", (unsigned long long)(-n))
                      : snprintf(buf, sizeof(buf), "0x%llx", (unsigned long long)n);
    return cvm_string_new(vm, buf, (uint32_t)len);
}

static CvmValue bi_bin(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "bin() takes 1 argument"); return CVM_UNBOUND; }
    int64_t n = 0;
    if (!bi_arg_to_index(vm, args[0], &n)) {
        if (!vm->exc_pending) cvm_set_exception(vm, "TypeError", "bin() requires int");
        return CVM_UNBOUND;
    }
    char buf[80];
    int pos = 0;
    uint64_t u = (n < 0) ? (uint64_t)(-n) : (uint64_t)n;
    if (n < 0) buf[pos++] = '-';
    buf[pos++] = '0'; buf[pos++] = 'b';
    if (u == 0) {
        buf[pos++] = '0';
    } else {
        char rev[64];
        int rlen = 0;
        while (u > 0) { rev[rlen++] = (char)('0' + (u & 1U)); u >>= 1; }
        for (int i = rlen - 1; i >= 0; i--) buf[pos++] = rev[i];
    }
    return cvm_string_new(vm, buf, (uint32_t)pos);
}

static CvmValue bi_oct(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "oct() takes 1 argument"); return CVM_UNBOUND; }
    int64_t n = 0;
    if (!bi_arg_to_index(vm, args[0], &n)) {
        if (!vm->exc_pending) cvm_set_exception(vm, "TypeError", "oct() requires int");
        return CVM_UNBOUND;
    }
    char buf[32];
    int len = (n < 0) ? snprintf(buf, sizeof(buf), "-0o%llo", (unsigned long long)(-n))
                      : snprintf(buf, sizeof(buf), "0o%llo", (unsigned long long)n);
    return cvm_string_new(vm, buf, (uint32_t)len);
}

static CvmValue bi_globals(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    CvmDict *g = (vm->fp > 0 && vm->frames[vm->fp - 1].globals != NULL)
                     ? vm->frames[vm->fp - 1].globals
                     : vm->globals;
    cvm_incref(cvm_from_obj(g));
    return cvm_from_obj(g);
}

static CvmValue bi_sentinel(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmInstance *inst = cvm_instance_new(vm, vm->type_object);
    if (argc >= 1) {
        CvmValue kn = cvm_string_new(vm, "__name__", 8);
        cvm_setattr(vm, cvm_from_obj(inst), kn, args[0]);
        cvm_decref(vm, kn);
    }
    return cvm_from_obj(inst);
}

static CvmValue bi_locals(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    return cvm_from_obj(cvm_frame_locals_dict(vm));
}

static CvmValue int_m_from_bytes(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    /* args[0]=cls, args[1]=bytes, optional args[2]=byteorder ('big'|'little'), kw: byteorder, signed */
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "from_bytes() missing required argument 'bytes'");
        return CVM_UNBOUND;
    }
    const uint8_t *p = NULL;
    uint32_t len = 0;
    CvmBytes *tmp_b = NULL;
    if (!cvm_bytes_view(args[1], &p, &len)) {
        /* Try converting iterable of ints */
        CvmList *lst = cvm_list_new(vm, 16);
        if (!cvm_list_extend_iter(vm, lst, args[1])) {
            cvm_decref(vm, cvm_from_obj(lst));
            return CVM_UNBOUND;
        }
        tmp_b = cvm_bytes_new(vm, NULL, lst->len);
        for (uint32_t i = 0; i < lst->len; i++) {
            int64_t v = 0;
            if (!cvm_val_as_i64(lst->items[i], &v) || v < 0 || v > 255) {
                cvm_decref(vm, cvm_from_obj(lst));
                cvm_decref(vm, cvm_from_obj(tmp_b));
                cvm_set_exception(vm, "ValueError", "bytes must be in range(0, 256)");
                return CVM_UNBOUND;
            }
            tmp_b->data[i] = (uint8_t)v;
        }
        cvm_decref(vm, cvm_from_obj(lst));
        p = tmp_b->data;
        len = tmp_b->len;
    }
    bool little = false;
    bool is_signed = false;
    CvmValue bo = CVM_UNBOUND;
    if (argc >= 3) bo = args[2];
    if (kw != NULL) {
        CvmValue kbo = cvm_string_new(vm, "byteorder", 9);
        CvmValue vbo = CVM_UNBOUND;
        if (cvm_dict_get(kw, kbo, &vbo)) bo = vbo;
        cvm_decref(vm, kbo);
        CvmValue ks = cvm_string_new(vm, "signed", 6);
        CvmValue vs = CVM_UNBOUND;
        if (cvm_dict_get(kw, ks, &vs)) is_signed = cvm_val_truthy(vs);
        cvm_decref(vm, ks);
    }
    if (bo != CVM_UNBOUND) {
        char bt[8]; const char *bp = NULL; uint32_t bl = 0;
        if (cvm_str_view(bo, bt, &bp, &bl)) {
            if (bl == 6 && memcmp(bp, "little", 6) == 0) little = true;
            else if (!(bl == 3 && memcmp(bp, "big", 3) == 0)) {
                if (tmp_b) cvm_decref(vm, cvm_from_obj(tmp_b));
                cvm_set_exception(vm, "ValueError", "byteorder must be either 'little' or 'big'");
                return CVM_UNBOUND;
            }
        }
    }
    if (len == 0) {
        if (tmp_b) cvm_decref(vm, cvm_from_obj(tmp_b));
        return cvm_from_smi(0);
    }
    if (len <= 7) {
        uint64_t u = 0;
        if (little) {
            for (int32_t i = (int32_t)len - 1; i >= 0; i--) u = (u << 8) | p[i];
        } else {
            for (uint32_t i = 0; i < len; i++) u = (u << 8) | p[i];
        }
        int64_t res = (int64_t)u;
        if (is_signed && ((little ? p[len - 1] : p[0]) & 0x80U) != 0) {
            res -= (int64_t)(1ULL << (len * 8U));
        }
        if (tmp_b) cvm_decref(vm, cvm_from_obj(tmp_b));
        return cvm_bigint_from_i64(vm, res);
    }
    /* General arbitrary-precision accumulation */
    CvmValue acc = cvm_from_smi(0);
    CvmValue shift8 = cvm_from_smi(8);
    if (little) {
        for (int32_t i = (int32_t)len - 1; i >= 0; i--) {
            CvmValue sh = cvm_int_lshift(vm, acc, shift8);
            cvm_decref(vm, acc);
            CvmValue next = cvm_int_or(vm, sh, cvm_from_smi((int64_t)p[i]));
            cvm_decref(vm, sh);
            acc = next;
        }
    } else {
        for (uint32_t i = 0; i < len; i++) {
            CvmValue sh = cvm_int_lshift(vm, acc, shift8);
            cvm_decref(vm, acc);
            CvmValue next = cvm_int_or(vm, sh, cvm_from_smi((int64_t)p[i]));
            cvm_decref(vm, sh);
            acc = next;
        }
    }
    if (is_signed && ((little ? p[len - 1] : p[0]) & 0x80U) != 0) {
        CvmValue one = cvm_from_smi(1);
        CvmValue bits = cvm_from_smi((int64_t)(len * 8U));
        CvmValue pow2 = cvm_int_lshift(vm, one, bits);
        CvmValue signed_acc = cvm_int_sub(vm, acc, pow2);
        cvm_decref(vm, acc);
        cvm_decref(vm, pow2);
        acc = signed_acc;
    }
    if (tmp_b) cvm_decref(vm, cvm_from_obj(tmp_b));
    return acc;
}

static CvmValue int_m_to_bytes(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    int64_t length = 1;
    bool little = false;
    if (argc >= 2 && !cvm_val_as_i64(args[1], &length)) {
        cvm_set_exception(vm, "TypeError", "to_bytes() length must be int");
        return CVM_UNBOUND;
    }
    CvmValue bo = (argc >= 3) ? args[2] : CVM_UNBOUND;
    if (kw != NULL) {
        CvmValue kl = cvm_string_new(vm, "length", 6);
        CvmValue vl = CVM_UNBOUND;
        if (cvm_dict_get(kw, kl, &vl)) cvm_val_as_i64(vl, &length);
        cvm_decref(vm, kl);
        CvmValue kbo = cvm_string_new(vm, "byteorder", 9);
        CvmValue vbo = CVM_UNBOUND;
        if (cvm_dict_get(kw, kbo, &vbo)) bo = vbo;
        cvm_decref(vm, kbo);
    }
    if (bo != CVM_UNBOUND) {
        char bt[8]; const char *bp = NULL; uint32_t bl = 0;
        if (cvm_str_view(bo, bt, &bp, &bl) && bl == 6 && memcmp(bp, "little", 6) == 0) little = true;
    }
    if (length < 0) {
        cvm_set_exception(vm, "ValueError", "length argument must be non-negative");
        return CVM_UNBOUND;
    }
    CvmBytes *out = cvm_bytes_new(vm, NULL, (uint32_t)length);
    CvmValue cur = args[0];
    if (cvm_is_obj(cur) && cvm_as_obj(cur)->kind == CVM_OBJ_INSTANCE &&
        ((CvmInstance *)cvm_as_obj(cur))->base_val != CVM_UNBOUND) {
        cur = ((CvmInstance *)cvm_as_obj(cur))->base_val;
    }
    cvm_incref(cur);
    for (int64_t i = 0; i < length; i++) {
        CvmValue bval = cvm_int_and(vm, cur, cvm_from_smi(0xFF));
        int64_t bv = 0;
        cvm_val_as_i64(bval, &bv);
        cvm_decref(vm, bval);
        out->data[little ? i : (length - 1 - i)] = (uint8_t)(bv & 0xFF);
        CvmValue shifted = cvm_int_rshift(vm, cur, cvm_from_smi(8));
        cvm_decref(vm, cur);
        cur = shifted;
    }
    cvm_decref(vm, cur);
    return cvm_from_obj(out);
}

__attribute__((noinline))
static bool sys_lookup_stream(CvmVM *vm, const char *name, uint32_t nlen, CvmValue *out) {
    *out = CVM_UNBOUND;
    if (vm->modules == NULL) return false;
    CvmValue ksys = cvm_string_new(vm, "sys", 3);
    CvmValue sysmod = CVM_UNBOUND;
    bool found = cvm_dict_get(vm->modules, ksys, &sysmod);
    cvm_decref(vm, ksys);
    if (!found || !cvm_is_obj(sysmod) || cvm_as_obj(sysmod)->kind != CVM_OBJ_MODULE) return false;
    CvmValue key = cvm_string_new(vm, name, nlen);
    CvmValue val = CVM_UNBOUND;
    bool has = cvm_dict_get(((CvmModule *)cvm_as_obj(sysmod))->dict, key, &val);
    cvm_decref(vm, key);
    if (!has) return false;
    *out = val;
    return true;
}

__attribute__((noinline))
static CvmValue bi_input(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmValue prompt_sv = CVM_UNBOUND;
    if (argc >= 1) {
        prompt_sv = cvm_val_to_str(vm, args[0]);
        if (prompt_sv == CVM_UNBOUND) return CVM_UNBOUND;
    }
    CvmValue out_stream = CVM_UNBOUND;
    bool has_out = sys_lookup_stream(vm, "stdout", 6, &out_stream);
    bool wrote_prompt = false;
    if (argc >= 1) {
        if (has_out && out_stream != CVM_NONE) {
            CvmValue kwrite = cvm_string_new(vm, "write", 5);
            CvmValue wfn = cvm_getattr(vm, out_stream, kwrite);
            cvm_decref(vm, kwrite);
            if (wfn == CVM_UNBOUND) { cvm_decref(vm, prompt_sv); return CVM_UNBOUND; }
            CvmValue r = cvm_call_value(vm, wfn, &prompt_sv, 1, NULL);
            cvm_decref(vm, wfn);
            if (r == CVM_UNBOUND) { cvm_decref(vm, prompt_sv); return CVM_UNBOUND; }
            cvm_decref(vm, r);
            CvmValue kflush = cvm_string_new(vm, "flush", 5);
            CvmValue ffn = cvm_getattr(vm, out_stream, kflush);
            cvm_decref(vm, kflush);
            if (ffn != CVM_UNBOUND) {
                CvmValue fr = cvm_call_value(vm, ffn, NULL, 0, NULL);
                cvm_decref(vm, ffn);
                if (fr == CVM_UNBOUND) { cvm_decref(vm, prompt_sv); return CVM_UNBOUND; }
                cvm_decref(vm, fr);
            } else if (vm->exc_pending) {
                cvm_decref(vm, prompt_sv);
                return CVM_UNBOUND;
            }
            wrote_prompt = true;
        } else {
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(prompt_sv, tmp, &p, &l)) fwrite(p, 1, l, stdout);
            fflush(stdout);
            wrote_prompt = true;
        }
        cvm_decref(vm, prompt_sv);
    }
    (void)wrote_prompt;
    CvmValue in_stream = CVM_UNBOUND;
    bool has_in = sys_lookup_stream(vm, "stdin", 5, &in_stream);
    if (has_in && in_stream != CVM_NONE) {
        CvmValue kread = cvm_string_new(vm, "readline", 8);
        CvmValue rfn = cvm_getattr(vm, in_stream, kread);
        cvm_decref(vm, kread);
        if (rfn == CVM_UNBOUND) return CVM_UNBOUND;
        CvmValue line = cvm_call_value(vm, rfn, NULL, 0, NULL);
        cvm_decref(vm, rfn);
        if (line == CVM_UNBOUND) return CVM_UNBOUND;
        if (!cvm_is_sstr(line) && (!cvm_is_obj(line) || cvm_as_obj(line)->kind != CVM_OBJ_STRING)) {
            cvm_decref(vm, line);
            cvm_set_exception(vm, "TypeError", "input() expects str from sys.stdin");
            return CVM_UNBOUND;
        }
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        if (!cvm_str_view(line, tmp, &p, &l)) {
            cvm_decref(vm, line);
            cvm_set_exception(vm, "EOFError", "EOF when reading a line");
            return CVM_UNBOUND;
        }
        if (l == 0) {
            cvm_decref(vm, line);
            cvm_set_exception(vm, "EOFError", "EOF when reading a line");
            return CVM_UNBOUND;
        }
        while (l > 0 && (p[l - 1] == '\n' || p[l - 1] == '\r')) l--;
        CvmValue res = cvm_string_new(vm, p, l);
        cvm_decref(vm, line);
        return res;
    }
    char buf[4096];
    if (fgets(buf, sizeof(buf), stdin) == NULL) {
        cvm_set_exception(vm, "EOFError", "EOF when reading a line");
        return CVM_UNBOUND;
    }
    size_t n = strlen(buf);
    while (n > 0 && (buf[n - 1] == '\n' || buf[n - 1] == '\r')) n--;
    return cvm_string_new(vm, buf, (uint32_t)n);
}

static CvmValue int_m_bit_length(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "bit_length() takes no arguments"); return CVM_UNBOUND; }
    CvmValue self = args[0];
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(self))->base_val;
        if (bv != CVM_UNBOUND) self = bv;
    }
    int64_t n = 0;
    if (cvm_val_as_i64(self, &n)) {
        uint64_t u = (n < 0) ? (uint64_t)(-(n + 1)) + 1ULL : (uint64_t)n;
        if (u == 0) return cvm_from_smi(0);
        return cvm_from_smi(64 - __builtin_clzll(u));
    }
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_BIGINT) {
        const CvmBigInt *bi = (const CvmBigInt *)cvm_as_obj(self);
        if (bi->len == 0) return cvm_from_smi(0);
        uint32_t top = bi->limbs[bi->len - 1];
        return cvm_from_smi((int64_t)(bi->len - 1) * 32 + (32 - __builtin_clz(top)));
    }
    cvm_set_exception(vm, "TypeError", "bit_length() requires int");
    return CVM_UNBOUND;
}

static CvmValue int_m_bit_count(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "bit_count() takes no arguments"); return CVM_UNBOUND; }
    CvmValue self = args[0];
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(self))->base_val;
        if (bv != CVM_UNBOUND) self = bv;
    }
    int64_t n = 0;
    if (cvm_val_as_i64(self, &n)) {
        uint64_t u = (n < 0) ? (uint64_t)(-(n + 1)) + 1ULL : (uint64_t)n;
        return cvm_from_smi(__builtin_popcountll(u));
    }
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_BIGINT) {
        const CvmBigInt *bi = (const CvmBigInt *)cvm_as_obj(self);
        int64_t cnt = 0;
        for (uint32_t i = 0; i < bi->len; i++) cnt += __builtin_popcount(bi->limbs[i]);
        return cvm_from_smi(cnt);
    }
    cvm_set_exception(vm, "TypeError", "bit_count() requires int");
    return CVM_UNBOUND;
}

/* --- Numeric tower attributes/methods (real/imag/numerator/denominator,
 * conjugate, is_integer, as_integer_ratio) --- */

static CvmValue num_unwrap_base(CvmValue self) {
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(self))->base_val;
        if (bv != CVM_UNBOUND) return bv;
    }
    return self;
}

static CvmValue num_m_int(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "descriptor '__int__' needs an argument"); return CVM_UNBOUND; }
    CvmValue self = num_unwrap_base(args[0]);
    if (self == CVM_TRUE) return cvm_from_smi(1);
    if (self == CVM_FALSE) return cvm_from_smi(0);
    if (cvm_is_int_like(self)) {
        cvm_incref(self);
        return self;
    }
    cvm_set_exception(vm, "TypeError", "descriptor '__int__' requires an 'int' object");
    return CVM_UNBOUND;
}

static CvmValue num_m_index(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "descriptor '__index__' needs an argument"); return CVM_UNBOUND; }
    CvmValue self = num_unwrap_base(args[0]);
    if (self == CVM_TRUE) return cvm_from_smi(1);
    if (self == CVM_FALSE) return cvm_from_smi(0);
    if (cvm_is_int_like(self)) {
        cvm_incref(self);
        return self;
    }
    cvm_set_exception(vm, "TypeError", "descriptor '__index__' requires an 'int' object");
    return CVM_UNBOUND;
}

static CvmValue int_m_float(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "descriptor '__float__' needs an argument"); return CVM_UNBOUND; }
    CvmValue self = num_unwrap_base(args[0]);
    if (self == CVM_TRUE) return cvm_float_new(vm, 1.0);
    if (self == CVM_FALSE) return cvm_float_new(vm, 0.0);
    if (cvm_is_int_like(self)) return cvm_float_new(vm, cvm_int_to_double(self));
    cvm_set_exception(vm, "TypeError", "descriptor '__float__' requires an 'int' object");
    return CVM_UNBOUND;
}

static CvmValue float_m_float(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "descriptor '__float__' needs an argument"); return CVM_UNBOUND; }
    CvmValue self = num_unwrap_base(args[0]);
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_FLOAT) {
        if (self == args[0]) { cvm_incref(self); return self; }
        return cvm_float_new(vm, ((const CvmFloat *)cvm_as_obj(self))->val);
    }
    cvm_set_exception(vm, "TypeError", "descriptor '__float__' requires a 'float' object");
    return CVM_UNBOUND;
}

static CvmValue float_m_int(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "descriptor '__int__' needs an argument"); return CVM_UNBOUND; }
    CvmValue self = num_unwrap_base(args[0]);
    if (!(cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_FLOAT)) {
        cvm_set_exception(vm, "TypeError", "descriptor '__int__' requires a 'float' object");
        return CVM_UNBOUND;
    }
    return ctor_int(vm, cvm_from_obj(vm->type_int), &self, 1, NULL);
}

static CvmValue int_m_hash(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "descriptor '__hash__' needs an argument"); return CVM_UNBOUND; }
    CvmValue self = num_unwrap_base(args[0]);
    if (self == CVM_TRUE) self = cvm_from_smi(1);
    else if (self == CVM_FALSE) self = cvm_from_smi(0);
    if (!cvm_is_int_like(self)) {
        cvm_set_exception(vm, "TypeError", "descriptor '__hash__' requires an 'int' object");
        return CVM_UNBOUND;
    }
    return cvm_from_smi((int64_t)(int32_t)cvm_val_hash_vm(vm, self));
}

static CvmValue num_m_conjugate(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "conjugate() takes no arguments"); return CVM_UNBOUND; }
    CvmValue self = num_unwrap_base(args[0]);
    if (self == CVM_TRUE) return cvm_from_smi(1);
    if (self == CVM_FALSE) return cvm_from_smi(0);
    cvm_incref(self);
    return self;
}

static CvmValue num_m_is_integer(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "is_integer() takes no arguments"); return CVM_UNBOUND; }
    CvmValue self = num_unwrap_base(args[0]);
    if (cvm_is_int_like(self)) return CVM_TRUE;
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_FLOAT) {
        double d = ((const CvmFloat *)cvm_as_obj(self))->val;
        if (!isfinite(d)) return CVM_FALSE;
        double intpart = 0.0;
        return cvm_from_bool(modf(d, &intpart) == 0.0);
    }
    cvm_set_exception(vm, "TypeError", "is_integer() requires numbers.Number");
    return CVM_UNBOUND;
}

static CvmValue num_m_as_integer_ratio(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "as_integer_ratio() takes no arguments"); return CVM_UNBOUND; }
    CvmValue self = num_unwrap_base(args[0]);
    CvmValue num = CVM_UNBOUND, den = CVM_UNBOUND;
    if (cvm_is_int_like(self)) {
        if (self == CVM_TRUE) self = cvm_from_smi(1);
        else if (self == CVM_FALSE) self = cvm_from_smi(0);
        cvm_incref(self);
        num = self;
        den = cvm_from_smi(1);
    } else if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_FLOAT) {
        double d = ((const CvmFloat *)cvm_as_obj(self))->val;
        if (isnan(d)) {
            cvm_set_exception(vm, "ValueError", "Cannot convert NaN to integer ratio");
            return CVM_UNBOUND;
        }
        if (isinf(d)) {
            cvm_set_exception(vm, "OverflowError", "Cannot convert Infinity to integer ratio");
            return CVM_UNBOUND;
        }
        if (d == 0.0) {
            num = cvm_from_smi(0);
            den = cvm_from_smi(1);
        } else {
            bool neg = d < 0.0;
            double ax = neg ? -d : d;
            int exp2 = 0;
            double frac = frexp(ax, &exp2);          /* ax = frac * 2^exp2, frac in [0.5,1) */
            double sigd = ldexp(frac, 53);           /* exact integer in [2^52, 2^53) */
            uint64_t sig = (uint64_t)sigd;
            if (exp2 >= 53) {
                num = cvm_bigint_from_u64(vm, sig, neg);
                CvmValue shift = cvm_from_smi(exp2 - 53);
                CvmValue shifted = cvm_int_lshift(vm, num, shift);
                cvm_decref(vm, shift);
                cvm_decref(vm, num);
                num = shifted;
                den = cvm_from_smi(1);
            } else {
                int den_exp = 53 - exp2;
                int tz = __builtin_ctzll(sig);
                int red = tz < den_exp ? tz : den_exp;
                sig >>= red;
                den_exp -= red;
                num = cvm_bigint_from_u64(vm, sig, neg);
                CvmValue one = cvm_from_smi(1);
                CvmValue shift = cvm_from_smi(den_exp);
                den = cvm_int_lshift(vm, one, shift);
                cvm_decref(vm, one);
                cvm_decref(vm, shift);
            }
            if (num == CVM_UNBOUND || den == CVM_UNBOUND) {
                if (num != CVM_UNBOUND) cvm_decref(vm, num);
                if (den != CVM_UNBOUND) cvm_decref(vm, den);
                return CVM_UNBOUND;
            }
        }
    } else {
        cvm_set_exception(vm, "TypeError", "as_integer_ratio() requires numbers.Rational or float");
        return CVM_UNBOUND;
    }
    CvmTuple *pair = cvm_tuple_new(vm, 2);
    pair->items[0] = num; /* steals ref */
    pair->items[1] = den; /* steals ref */
    return cvm_from_obj(pair);
}

static CvmValue num_get_real(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "real takes no arguments"); return CVM_UNBOUND; }
    CvmValue self = num_unwrap_base(args[0]);
    if (self == CVM_TRUE) return cvm_from_smi(1);
    if (self == CVM_FALSE) return cvm_from_smi(0);
    cvm_incref(self);
    return self;
}

static CvmValue num_get_imag(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "imag takes no arguments"); return CVM_UNBOUND; }
    CvmValue self = num_unwrap_base(args[0]);
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_FLOAT) {
        return cvm_float_new(vm, 0.0);
    }
    return cvm_from_smi(0);
}

static CvmValue num_get_numerator(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "numerator takes no arguments"); return CVM_UNBOUND; }
    CvmValue self = num_unwrap_base(args[0]);
    if (self == CVM_TRUE) return cvm_from_smi(1);
    if (self == CVM_FALSE) return cvm_from_smi(0);
    cvm_incref(self);
    return self;
}

static CvmValue num_get_denominator(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 1) { cvm_set_exception(vm, "TypeError", "denominator takes no arguments"); return CVM_UNBOUND; }
    (void)args;
    return cvm_from_smi(1);
}

static void reg_num_property(CvmVM *vm, CvmType *tp, const char *name, uint32_t nlen, CvmNativeFn getter) {
    CvmValue k = cvm_string_new(vm, name, nlen);
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, getter, k);
    CvmProperty *pr = cvm_property_new(vm, cvm_from_obj(bf), CVM_NONE, CVM_NONE, CVM_NONE);
    cvm_dict_set(vm, tp->dict, k, cvm_from_obj(pr));
    cvm_decref(vm, cvm_from_obj(pr));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, k);
}

static void reg_num_method(CvmVM *vm, CvmType *tp, const char *name, uint32_t nlen, CvmNativeFn fn) {
    CvmValue k = cvm_string_new(vm, name, nlen);
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, k, tp);
    cvm_dict_set(vm, tp->dict, k, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, k);
}

static void reg_type_doc(CvmVM *vm, CvmType *tp, const char *doc) {
    CvmValue k = cvm_string_new(vm, "__doc__", 7);
    CvmValue v = cvm_string_new(vm, doc, (uint32_t)strlen(doc));
    cvm_dict_set(vm, tp->dict, k, v);
    cvm_decref(vm, v);
    cvm_decref(vm, k);
}

static CvmValue container_m_contains(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "__contains__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmValue self = args[0];
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(self);
        if (inst->base_val != CVM_UNBOUND) self = inst->base_val;
    }
    bool err = false;
    bool found = cvm_val_contains(vm, self, args[1], &err);
    if (err) return CVM_UNBOUND;
    return cvm_from_bool(found);
}

static void reg_contains_on(CvmVM *vm, CvmType *tp) {
    CvmValue k = cvm_string_new(vm, "__contains__", 12);
    CvmMethodDescr *md = cvm_method_descr_new(vm, container_m_contains, k, tp);
    cvm_dict_set(vm, tp->dict, k, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, k);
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
    vm->type_slice->tp_call     = ctor_slice;

    /* Register type methods */
    cvm_dict_register_methods(vm);
    cvm_str_register_methods(vm);
    cvm_seq_register_methods(vm);
    cvm_io_register_methods(vm);
    reg_contains_on(vm, vm->type_set);
    reg_contains_on(vm, vm->type_frozenset);
    reg_contains_on(vm, vm->type_dict);
    reg_contains_on(vm, vm->type_list);
    reg_contains_on(vm, vm->type_tuple);
    reg_contains_on(vm, vm->type_str);
    reg_contains_on(vm, vm->type_bytes);
    reg_contains_on(vm, vm->type_bytearray);
    {
        CvmValue k1 = cvm_string_new(vm, "bit_length", 10);
        CvmMethodDescr *m1 = cvm_method_descr_new(vm, int_m_bit_length, k1, vm->type_int);
        cvm_dict_set(vm, vm->type_int->dict, k1, cvm_from_obj(m1));
        cvm_decref(vm, cvm_from_obj(m1));
        cvm_decref(vm, k1);
        CvmValue k2 = cvm_string_new(vm, "bit_count", 9);
        CvmMethodDescr *m2 = cvm_method_descr_new(vm, int_m_bit_count, k2, vm->type_int);
        cvm_dict_set(vm, vm->type_int->dict, k2, cvm_from_obj(m2));
        cvm_decref(vm, cvm_from_obj(m2));
        cvm_decref(vm, k2);
        CvmValue k3 = cvm_string_new(vm, "to_bytes", 8);
        CvmMethodDescr *m3 = cvm_method_descr_new(vm, int_m_to_bytes, k3, vm->type_int);
        cvm_dict_set(vm, vm->type_int->dict, k3, cvm_from_obj(m3));
        cvm_decref(vm, cvm_from_obj(m3));
        cvm_decref(vm, k3);
        CvmValue k4 = cvm_string_new(vm, "from_bytes", 10);
        CvmBuiltinFn *bf4 = cvm_builtin_fn_new(vm, int_m_from_bytes, k4);
        CvmClassMethod *cm4 = cvm_classmethod_new(vm, cvm_from_obj(bf4));
        cvm_dict_set(vm, vm->type_int->dict, k4, cvm_from_obj(cm4));
        cvm_decref(vm, cvm_from_obj(cm4));
        cvm_decref(vm, cvm_from_obj(bf4));
        cvm_decref(vm, k4);
    }
    /* Numeric tower surface on int/float (CPython parity for rich.inspect
     * and numbers.Rational consumers). */
    reg_num_property(vm, vm->type_int, "real", 4, num_get_real);
    reg_num_property(vm, vm->type_int, "imag", 4, num_get_imag);
    reg_num_property(vm, vm->type_int, "numerator", 9, num_get_numerator);
    reg_num_property(vm, vm->type_int, "denominator", 11, num_get_denominator);
    reg_num_property(vm, vm->type_range, "start", 5, range_get_start);
    reg_num_property(vm, vm->type_range, "stop", 4, range_get_stop);
    reg_num_property(vm, vm->type_range, "step", 4, range_get_step);
    reg_num_method(vm, vm->type_int, "conjugate", 9, num_m_conjugate);
    reg_num_method(vm, vm->type_int, "is_integer", 10, num_m_is_integer);
    reg_num_method(vm, vm->type_int, "as_integer_ratio", 16, num_m_as_integer_ratio);
    reg_num_method(vm, vm->type_int, "__int__", 7, num_m_int);
    reg_num_method(vm, vm->type_int, "__index__", 9, num_m_index);
    reg_num_method(vm, vm->type_int, "__float__", 9, int_m_float);
    reg_num_method(vm, vm->type_int, "__hash__", 8, int_m_hash);
    reg_num_property(vm, vm->type_float, "real", 4, num_get_real);
    reg_num_property(vm, vm->type_float, "imag", 4, num_get_imag);
    reg_num_method(vm, vm->type_float, "conjugate", 9, num_m_conjugate);
    reg_num_method(vm, vm->type_float, "is_integer", 10, num_m_is_integer);
    reg_num_method(vm, vm->type_float, "as_integer_ratio", 16, num_m_as_integer_ratio);
    reg_num_method(vm, vm->type_float, "__float__", 9, float_m_float);
    reg_num_method(vm, vm->type_float, "__int__", 7, float_m_int);
    /* Builtin type docstrings (CPython 3.15 parity; rich.inspect renders
     * type __doc__ and inspect.getdoc falls back to it). */
    reg_type_doc(vm, vm->type_int, "int([x]) -> integer\nint(x, base=10) -> integer\n\nConvert a number or string to an integer, or return 0 if no arguments\nare given.  If x is a number, return x.__int__().  For floating-point\nnumbers, this truncates towards zero.\n\nIf x is not a number or if base is given, then x must be a string,\nbytes, or bytearray instance representing an integer literal in the\ngiven base.  The literal can be preceded by '+' or '-' and be surrounded\nby whitespace.  The base defaults to 10.  Valid bases are 0 and 2-36.\nBase 0 means to interpret the base from the string as an integer\niteral.\n>>> int('0b100', base=0)\n4");
    reg_type_doc(vm, vm->type_float, "Convert a string or number to a floating-point number, if possible.");
    reg_type_doc(vm, vm->type_str, "str(object='') -> str\nstr(bytes_or_buffer[, encoding[, errors]]) -> str\n\nCreate a new string object from the given object. If encoding or\nerrors is specified, then the object must expose a data buffer\nthat will be decoded using the given encoding and error handler.\nOtherwise, returns the result of object.__str__() (if defined)\nor repr(object).\nencoding defaults to 'utf-8'.\nerrors defaults to 'strict'.");
    reg_type_doc(vm, vm->type_list, "Built-in mutable sequence.\n\nIf no argument is given, the constructor creates a new empty list.\nThe argument must be an iterable if specified.");
    reg_type_doc(vm, vm->type_dict, "dict() -> new empty dictionary\ndict(mapping) -> new dictionary initialized from a mapping object's\n    (key, value) pairs\ndict(iterable) -> new dictionary initialized as if via:\n    d = {}\n    for k, v in iterable:\n        d[k] = v\ndict(**kwargs) -> new dictionary initialized with the name=value pairs\n    in the keyword argument list.  For example:  dict(one=1, two=2)");
    reg_type_doc(vm, vm->type_tuple, "Built-in immutable sequence.\n\nIf no argument is given, the constructor returns an empty tuple.\nIf iterable is specified the tuple is initialized from iterable's items.\n\nIf the argument is a tuple, the return value is the same object.");
    reg_type_doc(vm, vm->type_set, "Build an unordered collection of unique elements.");
    reg_type_doc(vm, vm->type_frozenset, "Build an immutable unordered collection of unique elements.");
    reg_type_doc(vm, vm->type_bool, "Returns True when the argument is true, False otherwise.\nThe builtins True and False are the only two instances of the class bool.\nThe class bool is a subclass of the class int, and cannot be subclassed.");
    reg_type_doc(vm, vm->type_bytes, "bytes(iterable_of_ints) -> bytes\nbytes(string, encoding[, errors]) -> bytes\nbytes(bytes_or_buffer) -> immutable copy of bytes_or_buffer\nbytes(int) -> bytes object of size given by the parameter initialized with null bytes\nbytes() -> empty bytes object\n\nConstruct an immutable array of bytes from:\n  - an iterable yielding integers in range(256)\n  - a text string encoded using the specified encoding\n  - any object implementing the buffer API.\n  - an integer");
    reg_type_doc(vm, vm->type_bytearray, "bytearray(iterable_of_ints) -> bytearray\nbytearray(string, encoding[, errors]) -> bytearray\nbytearray(bytes_or_buffer) -> mutable copy of bytes_or_buffer\nbytearray(int) -> bytes array of size given by the parameter initialized with null bytes\nbytearray() -> empty bytes array\n\nConstruct a mutable bytearray object from:\n  - an iterable yielding integers in range(256)\n  - a text string encoded using the specified encoding\n  - a bytes or a buffer object\n  - any object implementing the buffer API.\n  - an integer");
    reg_type_doc(vm, vm->type_complex, "Create a complex number from a string or numbers.\n\nIf a string is given, parse it as a complex number.\nIf a single number is given, convert it to a complex number.\nIf the 'real' or 'imag' arguments are given, create a complex number\nwith the specified real and imaginary components.");
    reg_type_doc(vm, vm->type_range, "range(stop) -> range object\nrange(start, stop[, step]) -> range object\n\nReturn an object that produces a sequence of integers from start (inclusive)\nto stop (exclusive) by step.  range(i, j) produces i, i+1, i+2, ..., j-1.\nstart defaults to 0, and stop is omitted!  range(4) produces 0, 1, 2, 3.\nThese are exactly the valid indices for a list of 4 elements.\nWhen step is given, it specifies the increment (or decrement).");
    reg_type_doc(vm, vm->type_slice, "slice(stop)\nslice(start, stop[, step])\n\nCreate a slice object.\n\nThis is used for extended slicing (e.g. a[0:10:2]).");

    /* Register range type in builtins */
    CvmValue rname = cvm_string_new(vm, "range", 5);
    cvm_dict_set(vm, vm->builtins, rname, cvm_from_obj(vm->type_range));
    cvm_decref(vm, rname);

    /* Register hot builtin functions */
    reg_bi(vm, "len", bi_len);
    vm->builtin_len_fn = bi_len;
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
    reg_bi(vm, "print", bi_print);
    reg_bi(vm, "input", bi_input);
    reg_bi(vm, "format", bi_format);
    reg_bi(vm, "ascii", bi_ascii);
    reg_bi(vm, "hex", bi_hex);
    reg_bi(vm, "bin", bi_bin);
    reg_bi(vm, "oct", bi_oct);
    reg_bi(vm, "globals", bi_globals);
    reg_bi(vm, "locals", bi_locals);
    reg_bi(vm, "sentinel", bi_sentinel);
    cvm_module_register_builtins(vm);
    cvm_typing_register_builtins(vm);
}

void cvm_builtins_destroy(CvmVM *vm) {
    if (vm->modules != NULL) {
        CvmDict *m = vm->modules;
        vm->modules = NULL;
        cvm_decref(vm, cvm_from_obj(m));
    }
}
