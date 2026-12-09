//go:build cvm && cgo

#include "../cvm_val.h"

#include <stdlib.h>

enum : int32_t {
    DKIX_EMPTY = -1,
    DKIX_DUMMY = -2,
};

static uint32_t dict_next_pow2(uint32_t n) {
    uint32_t p = 8;
    while (p < n) {
        p <<= 1;
    }
    return p;
}

static uint32_t dict_usable_for_size(uint32_t size) {
    return (size * 2U) / 3U;
}

static inline size_t dk_ix_bytes(uint32_t size) {
    if (size <= 128U) return (size_t)size;
    if (size <= 32768U) return (size_t)size * 2U;
    return (size_t)size * 4U;
}

static inline int32_t dk_get_index(const CvmDictKeys *dk, uint32_t i) {
    if (CVM_LIKELY(dk->dk_size <= 128U)) {
        return (int32_t)((const int8_t *)dk->dk_indices)[i];
    }
    if (dk->dk_size <= 32768U) {
        return (int32_t)((const int16_t *)dk->dk_indices)[i];
    }
    return ((const int32_t *)dk->dk_indices)[i];
}

static inline void dk_set_index(CvmDictKeys *dk, uint32_t i, int32_t val) {
    if (CVM_LIKELY(dk->dk_size <= 128U)) {
        ((int8_t *)dk->dk_indices)[i] = (int8_t)val;
    } else if (dk->dk_size <= 32768U) {
        ((int16_t *)dk->dk_indices)[i] = (int16_t)val;
    } else {
        ((int32_t *)dk->dk_indices)[i] = val;
    }
}

CvmDictKeys *cvm_dict_keys_new(CvmVM *vm, uint32_t min_size) {
    uint32_t size = dict_next_pow2(min_size);
    uint32_t usable = dict_usable_for_size(size);
    size_t ix_bytes = dk_ix_bytes(size);
    /* size >= 8 is a power of 2, so ix_bytes is always a multiple of 8. */
    size_t total = sizeof(CvmDictKeys) + ix_bytes + (size_t)usable * sizeof(CvmDictKeyEntry);
    uint8_t cls = CVM_SLAB_HEAP_CLS;
    CvmDictKeys *dk = (CvmDictKeys *)cvm_slab_alloc_buf(vm, total, &cls);
    dk->refcnt = 1;
    dk->dk_size = size;
    dk->dk_nentries = 0;
    dk->dk_usable = usable;
    dk->dk_entries_cap = usable;
    dk->dk_is_shared = 0;
    dk->dk_slab_cls = cls;
    dk->dk_inline = 0;
    dk->dk_pad = 0;
    uint8_t *base = (uint8_t *)(dk + 1);
    dk->dk_indices = (void *)base;
    dk->dk_entries = (CvmDictKeyEntry *)(base + ix_bytes);
    /* 0xFF fills int8_t/int16_t/int32_t slots with -1 (DKIX_EMPTY). */
    memset(dk->dk_indices, 0xFF, ix_bytes);
    return dk;
}

static inline bool dict_key_equal(CvmValue a, CvmValue b) {
    if (a == b) {
        return true;
    }
    if (cvm_is_obj(a) && cvm_is_obj(b)) {
        const CvmObjHeader *ha = cvm_as_obj(a);
        const CvmObjHeader *hb = cvm_as_obj(b);
        if (ha->kind == CVM_OBJ_STRING && hb->kind == CVM_OBJ_STRING) {
            const CvmString *sa = (const CvmString *)ha;
            const CvmString *sb = (const CvmString *)hb;
            return sa->len == sb->len && sa->hash == sb->hash &&
                   (sa->len == 0 || memcmp(sa->data, sb->data, sa->len) == 0);
        }
    }
    return cvm_val_equal(a, b);
}

static int32_t dk_lookup_index(const CvmDictKeys *dk, CvmValue key, uint32_t hash) {
    uint32_t mask = dk->dk_size - 1U;
    uint32_t i = hash & mask;
    uint32_t perturb = hash;
    const CvmDictKeyEntry *entries = dk->dk_entries;
    for (;;) {
        int32_t ix = dk_get_index(dk, i);
        if (ix == DKIX_EMPTY) {
            return DKIX_EMPTY;
        }
        if (ix >= 0) {
            const CvmDictKeyEntry *ep = &entries[ix];
            CvmValue ek = ep->key;
            /* Fast path: interned / identical key pointer or inline-string bit match */
            if (CVM_LIKELY(ek == key)) {
                return ix;
            }
            if (ek != CVM_UNBOUND && ep->hash == hash && dict_key_equal(ek, key)) {
                return ix;
            }
        }
        perturb >>= 5;
        i = (i * 5U + perturb + 1U) & mask;
    }
}

static inline uint32_t dict_str_hash_fast(CvmValue key) {
    if (cvm_is_obj(key)) {
        const CvmObjHeader *h = cvm_as_obj(key);
        if (CVM_LIKELY(h->kind == CVM_OBJ_STRING)) {
            return ((const CvmString *)h)->hash;
        }
    }
    if (cvm_is_sstr(key)) {
        uint64_t x = (uint64_t)key;
        x ^= x >> 33;
        x *= 0xff51afd7ed558ccdULL;
        x ^= x >> 33;
        return (uint32_t)x;
    }
    return cvm_val_hash(key);
}

static uint32_t dk_find_empty_slot(const CvmDictKeys *dk, uint32_t hash) {
    uint32_t mask = dk->dk_size - 1U;
    uint32_t i = hash & mask;
    uint32_t perturb = hash;
    for (;;) {
        if (dk_get_index(dk, i) == DKIX_EMPTY) {
            return i;
        }
        perturb >>= 5;
        i = (i * 5U + perturb + 1U) & mask;
    }
}

CvmDictKeys *cvm_dict_keys_new_split(CvmVM *vm, const CvmValue *keys, uint32_t n) {
    uint32_t min_size = (n * 3U) / 2U + 2U;
    CvmDictKeys *dk = cvm_dict_keys_new(vm, min_size);
    dk->dk_is_shared = 1;
    for (uint32_t idx = 0; idx < n; idx++) {
        CvmValue k = keys[idx];
        uint32_t h = cvm_val_hash(k);
        int32_t existing = dk_lookup_index(dk, k, h);
        if (existing >= 0) {
            /* Duplicate key in const-key tuple: cannot represent as pure 1:1 split table */
            cvm_dict_keys_decref(vm, dk);
            return NULL;
        }
        uint32_t slot = dk_find_empty_slot(dk, h);
        uint32_t eidx = dk->dk_nentries++;
        dk->dk_usable--;
        dk_set_index(dk, slot, (int32_t)eidx);
        cvm_incref(k);
        dk->dk_entries[eidx].hash = h;
        dk->dk_entries[eidx].pad = 0;
        dk->dk_entries[eidx].key = k;
        dk->dk_entries[eidx].val = CVM_UNBOUND;
    }
    return dk;
}

void cvm_dict_keys_incref(CvmDictKeys *dk) {
    if (dk != NULL && !dk->dk_inline) {
        dk->refcnt++;
    }
}

void cvm_dict_keys_decref(CvmVM *vm, CvmDictKeys *dk) {
    if (dk == NULL || dk->dk_inline) return;
    if (--dk->refcnt > 0) return;
    for (uint32_t i = 0; i < dk->dk_nentries; i++) {
        if (dk->dk_entries[i].key != CVM_UNBOUND) {
            cvm_decref(vm, dk->dk_entries[i].key);
        }
        if (!dk->dk_is_shared && dk->dk_entries[i].val != CVM_UNBOUND) {
            cvm_decref(vm, dk->dk_entries[i].val);
        }
    }
    cvm_slab_free_buf(vm, dk, dk->dk_slab_cls);
}

CvmDict *cvm_dict_new(CvmVM *vm, uint32_t cap) {
    if (CVM_LIKELY(cap <= 5U)) {
        size_t total = sizeof(CvmGCHead) + sizeof(CvmSmallDict);
        uint8_t cls = 0;
        CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
        gc->gc_next = NULL;
        gc->gc_prev_gen = 0;
        CvmSmallDict *sd = (CvmSmallDict *)cvm_gc_to_obj(gc);
        CvmDict *d = &sd->base;
        cvm_hdr_init(&d->hdr, CVM_OBJ_DICT, CVM_FLAG_DICT_INLINE_KEYS, cls, CVM_SLAB_HEAP_CLS);
        d->count = 0;
        d->version = cvm_next_dict_version(vm);
        CvmDictKeys *dk = &sd->inline_keys;
        dk->refcnt = 1;
        dk->dk_size = 8U;
        dk->dk_nentries = 0;
        dk->dk_usable = 5U;
        dk->dk_entries_cap = 5U;
        dk->dk_is_shared = 0;
        dk->dk_slab_cls = CVM_SLAB_HEAP_CLS;
        dk->dk_inline = 1;
        dk->dk_pad = 0;
        dk->dk_indices = (void *)sd->inline_indices;
        dk->dk_entries = sd->inline_entries;
        memset(sd->inline_indices, 0xFF, sizeof(sd->inline_indices));
        d->keys = dk;
        d->values = NULL;
        cvm_gc_track(vm, &d->hdr);
        return d;
    }
    size_t total = sizeof(CvmGCHead) + sizeof(CvmDict);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmDict *d = (CvmDict *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&d->hdr, CVM_OBJ_DICT, 0, cls, CVM_SLAB_HEAP_CLS);
    d->count = 0;
    d->version = cvm_next_dict_version(vm);
    uint32_t min_size = (cap * 3U) / 2U + 1U;
    d->keys = cvm_dict_keys_new(vm, min_size);
    d->values = NULL;
    cvm_gc_track(vm, &d->hdr);
    return d;
}

CvmDict *cvm_dict_new_split(CvmVM *vm, CvmDictKeys *keys, const CvmValue *vals) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmDict);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmDict *d = (CvmDict *)cvm_gc_to_obj(gc);
    uint32_t n = keys->dk_nentries;
    uint8_t vcls = CVM_SLAB_HEAP_CLS;
    d->values = (CvmValue *)cvm_slab_alloc_buf(vm, (size_t)(n > 0 ? n : 1U) * sizeof(CvmValue), &vcls);
    cvm_hdr_init(&d->hdr, CVM_OBJ_DICT, 0, cls, vcls);
    d->version = cvm_next_dict_version(vm);
    d->keys = keys;
    cvm_dict_keys_incref(keys);
    uint32_t live = 0;
    for (uint32_t i = 0; i < n; i++) {
        CvmValue v = (vals != NULL) ? vals[i] : CVM_UNBOUND;
        if (v != CVM_UNBOUND) {
            cvm_incref(v);
            live++;
        }
        d->values[i] = v;
    }
    d->count = live;
    cvm_gc_track(vm, &d->hdr);
    return d;
}

static void dict_resize_combined(CvmVM *vm, CvmDict *d, uint32_t min_size) {
    CvmDictKeys *old_dk = d->keys;
    bool was_inline = (d->hdr.flags & CVM_FLAG_DICT_INLINE_KEYS) != 0;
    CvmDictKeys *new_dk = cvm_dict_keys_new(vm, min_size);
    if (old_dk != NULL) {
        for (uint32_t i = 0; i < old_dk->dk_nentries; i++) {
            CvmDictKeyEntry *ep = &old_dk->dk_entries[i];
            if (ep->key != CVM_UNBOUND) {
                uint32_t slot = dk_find_empty_slot(new_dk, ep->hash);
                uint32_t eidx = new_dk->dk_nentries++;
                new_dk->dk_usable--;
                dk_set_index(new_dk, slot, (int32_t)eidx);
                new_dk->dk_entries[eidx] = *ep;
                /* Transfer ownership of key & val from old_dk to new_dk */
                ep->key = CVM_UNBOUND;
                ep->val = CVM_UNBOUND;
            }
        }
        if (was_inline) {
            /* Clear inline flag while preserving hdr.size_cls (high 4 bits) for slab free. */
            d->hdr.flags &= (uint8_t)~CVM_FLAG_DICT_INLINE_KEYS;
            old_dk->dk_nentries = 0;
        } else {
            cvm_dict_keys_decref(vm, old_dk);
        }
    }
    d->keys = new_dk;
}

void cvm_dict_combine(CvmVM *vm, CvmDict *d) {
    if (d->values == NULL) {
        return;
    }
    CvmDictKeys *old_dk = d->keys;
    CvmValue *old_vals = d->values;
    uint8_t old_vcls = (uint8_t)d->hdr.aux;
    uint32_t min_size = (d->count * 3U) / 2U + 4U;
    CvmDictKeys *new_dk = cvm_dict_keys_new(vm, min_size);

    for (uint32_t i = 0; i < old_dk->dk_nentries; i++) {
        CvmValue v = old_vals[i];
        if (v != CVM_UNBOUND && old_dk->dk_entries[i].key != CVM_UNBOUND) {
            CvmValue k = old_dk->dk_entries[i].key;
            uint32_t h = old_dk->dk_entries[i].hash;
            uint32_t slot = dk_find_empty_slot(new_dk, h);
            uint32_t eidx = new_dk->dk_nentries++;
            new_dk->dk_usable--;
            dk_set_index(new_dk, slot, (int32_t)eidx);
            cvm_incref(k);
            new_dk->dk_entries[eidx].hash = h;
            new_dk->dk_entries[eidx].pad = 0;
            new_dk->dk_entries[eidx].key = k;
            new_dk->dk_entries[eidx].val = v; /* steals ref from old_vals[i] */
        }
    }
    d->values = NULL;
    d->hdr.aux = CVM_SLAB_HEAP_CLS;
    d->keys = new_dk;
    cvm_slab_free_buf(vm, old_vals, old_vcls);
    cvm_dict_keys_decref(vm, old_dk);
}

bool cvm_dict_get(CvmDict *d, CvmValue key, CvmValue *out_val) {
    if (d == NULL || d->count == 0 || d->keys == NULL) {
        return false;
    }
    uint32_t h = dict_str_hash_fast(key);
    int32_t ix = dk_lookup_index(d->keys, key, h);
    if (ix < 0) {
        return false;
    }
    CvmValue v = (d->values != NULL) ? d->values[ix] : d->keys->dk_entries[ix].val;
    if (v == CVM_UNBOUND) {
        return false;
    }
    *out_val = v;
    return true;
}

bool cvm_dict_get_str(CvmDict *d, CvmValue key, CvmValue *out_val) {
    if (CVM_UNLIKELY(d == NULL || d->count == 0 || d->keys == NULL)) {
        return false;
    }
    uint32_t h = dict_str_hash_fast(key);
    const CvmDictKeys *dk = d->keys;
    uint32_t mask = dk->dk_size - 1U;
    uint32_t i = h & mask;
    const CvmDictKeyEntry *entries = dk->dk_entries;
    const CvmValue *values = d->values;

    if (CVM_LIKELY(dk->dk_size <= 128U)) {
        const int8_t *indices = (const int8_t *)dk->dk_indices;
        int32_t ix = (int32_t)indices[i];
        if (CVM_LIKELY(ix >= 0)) {
            const CvmDictKeyEntry *ep = &entries[ix];
            CvmValue ek = ep->key;
            if (CVM_LIKELY(ek == key)) {
                CvmValue v = (values != NULL) ? values[ix] : ep->val;
                if (CVM_UNLIKELY(v == CVM_UNBOUND)) return false;
                *out_val = v;
                return true;
            }
            if (ep->hash == h && ek != CVM_UNBOUND) {
                if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_STRING &&
                    cvm_is_obj(ek) && cvm_as_obj(ek)->kind == CVM_OBJ_STRING) {
                    const CvmString *ks = (const CvmString *)cvm_as_obj(key);
                    const CvmString *es = (const CvmString *)cvm_as_obj(ek);
                    if (es->len == ks->len && (ks->len == 0 || memcmp(es->data, ks->data, ks->len) == 0)) {
                        CvmValue v = (values != NULL) ? values[ix] : ep->val;
                        if (CVM_UNLIKELY(v == CVM_UNBOUND)) return false;
                        *out_val = v;
                        return true;
                    }
                } else if (dict_key_equal(ek, key)) {
                    CvmValue v = (values != NULL) ? values[ix] : ep->val;
                    if (CVM_UNLIKELY(v == CVM_UNBOUND)) return false;
                    *out_val = v;
                    return true;
                }
            }
        } else if (CVM_LIKELY(ix == DKIX_EMPTY)) {
            return false;
        }

        uint32_t perturb = h;
        const CvmString *ks = (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_STRING)
                                  ? (const CvmString *)cvm_as_obj(key)
                                  : NULL;
        for (;;) {
            perturb >>= 5;
            i = (i * 5U + perturb + 1U) & mask;
            ix = (int32_t)indices[i];
            if (ix == DKIX_EMPTY) {
                return false;
            }
            if (ix >= 0) {
                const CvmDictKeyEntry *ep = &entries[ix];
                CvmValue ek = ep->key;
                if (CVM_LIKELY(ek == key)) {
                    CvmValue v = (values != NULL) ? values[ix] : ep->val;
                    if (v == CVM_UNBOUND) return false;
                    *out_val = v;
                    return true;
                }
                if (ep->hash == h && ek != CVM_UNBOUND) {
                    if (ks != NULL && cvm_is_obj(ek) && cvm_as_obj(ek)->kind == CVM_OBJ_STRING) {
                        const CvmString *es = (const CvmString *)cvm_as_obj(ek);
                        if (es->len == ks->len && (ks->len == 0 || memcmp(es->data, ks->data, ks->len) == 0)) {
                            CvmValue v = (values != NULL) ? values[ix] : ep->val;
                            if (v == CVM_UNBOUND) return false;
                            *out_val = v;
                            return true;
                        }
                    } else if (dict_key_equal(ek, key)) {
                        CvmValue v = (values != NULL) ? values[ix] : ep->val;
                        if (v == CVM_UNBOUND) return false;
                        *out_val = v;
                        return true;
                    }
                }
            }
        }
    }

    /* Large table path (dk_size > 128) */
    uint32_t perturb = h;
    const CvmString *ks = (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_STRING)
                              ? (const CvmString *)cvm_as_obj(key)
                              : NULL;
    for (;;) {
        int32_t ix = dk_get_index(dk, i);
        if (ix == DKIX_EMPTY) {
            return false;
        }
        if (ix >= 0) {
            const CvmDictKeyEntry *ep = &entries[ix];
            CvmValue ek = ep->key;
            if (CVM_LIKELY(ek == key)) {
                CvmValue v = (values != NULL) ? values[ix] : ep->val;
                if (v == CVM_UNBOUND) return false;
                *out_val = v;
                return true;
            }
            if (ep->hash == h && ek != CVM_UNBOUND) {
                if (ks != NULL && cvm_is_obj(ek) && cvm_as_obj(ek)->kind == CVM_OBJ_STRING) {
                    const CvmString *es = (const CvmString *)cvm_as_obj(ek);
                    if (es->len == ks->len && (ks->len == 0 || memcmp(es->data, ks->data, ks->len) == 0)) {
                        CvmValue v = (values != NULL) ? values[ix] : ep->val;
                        if (v == CVM_UNBOUND) return false;
                        *out_val = v;
                        return true;
                    }
                } else if (dict_key_equal(ek, key)) {
                    CvmValue v = (values != NULL) ? values[ix] : ep->val;
                    if (v == CVM_UNBOUND) return false;
                    *out_val = v;
                    return true;
                }
            }
        }
        perturb >>= 5;
        i = (i * 5U + perturb + 1U) & mask;
    }
}

void cvm_dict_set_str(CvmVM *vm, CvmDict *d, CvmValue key, CvmValue val) {
    if (CVM_UNLIKELY(d->keys == NULL)) {
        d->keys = cvm_dict_keys_new(vm, 8);
        d->values = NULL;
        d->hdr.aux = CVM_SLAB_HEAP_CLS;
    }
    uint32_t h = dict_str_hash_fast(key);

    if (CVM_UNLIKELY(d->values != NULL)) {
        int32_t ix = dk_lookup_index(d->keys, key, h);
        if (ix >= 0) {
            CvmValue old = d->values[ix];
            cvm_incref(val);
            d->values[ix] = val;
            if (old == CVM_UNBOUND) {
                d->count++;
            } else {
                cvm_decref(vm, old);
            }
            d->version = cvm_next_dict_version(vm);
            return;
        }
        cvm_dict_combine(vm, d);
    }

    CvmDictKeys *dk = d->keys;
    uint32_t mask = dk->dk_size - 1U;
    uint32_t i = h & mask;
    uint32_t perturb = h;
    int64_t first_dummy = -1;
    const CvmString *ks = (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_STRING)
                              ? (const CvmString *)cvm_as_obj(key)
                              : NULL;
    for (;;) {
        int32_t ix = dk_get_index(dk, i);
        if (ix == DKIX_EMPTY) {
            if (CVM_UNLIKELY(dk->dk_usable == 0)) {
                uint32_t next_min = (d->count * 2U) + 2U;
                if (next_min < dk->dk_size) next_min = dk->dk_size;
                dict_resize_combined(vm, d, next_min);
                dk = d->keys;
                uint32_t slot = dk_find_empty_slot(dk, h);
                uint32_t eidx = dk->dk_nentries++;
                dk->dk_usable--;
                dk_set_index(dk, slot, (int32_t)eidx);
                cvm_incref(key);
                cvm_incref(val);
                dk->dk_entries[eidx].hash = h;
                dk->dk_entries[eidx].pad = 0;
                dk->dk_entries[eidx].key = key;
                dk->dk_entries[eidx].val = val;
                d->count++;
                d->version = cvm_next_dict_version(vm);
                return;
            }
            uint32_t dst_slot = (first_dummy >= 0) ? (uint32_t)first_dummy : i;
            uint32_t eidx = dk->dk_nentries++;
            dk->dk_usable--;
            dk_set_index(dk, dst_slot, (int32_t)eidx);
            cvm_incref(key);
            cvm_incref(val);
            dk->dk_entries[eidx].hash = h;
            dk->dk_entries[eidx].pad = 0;
            dk->dk_entries[eidx].key = key;
            dk->dk_entries[eidx].val = val;
            d->count++;
            d->version = cvm_next_dict_version(vm);
            return;
        }
        if (ix == DKIX_DUMMY) {
            if (first_dummy < 0) first_dummy = (int64_t)i;
        } else {
            CvmDictKeyEntry *ep = &dk->dk_entries[ix];
            CvmValue ek = ep->key;
            bool match = (ek == key);
            if (!match && ek != CVM_UNBOUND && ep->hash == h) {
                if (ks != NULL && cvm_is_obj(ek) && cvm_as_obj(ek)->kind == CVM_OBJ_STRING) {
                    const CvmString *es = (const CvmString *)cvm_as_obj(ek);
                    match = (es->len == ks->len && (ks->len == 0 || memcmp(es->data, ks->data, ks->len) == 0));
                } else {
                    match = dict_key_equal(ek, key);
                }
            }
            if (match) {
                CvmValue old = ep->val;
                cvm_incref(val);
                ep->val = val;
                if (old != CVM_UNBOUND) {
                    cvm_decref(vm, old);
                }
                d->version = cvm_next_dict_version(vm);
                return;
            }
        }
        perturb >>= 5;
        i = (i * 5U + perturb + 1U) & mask;
    }
}

void cvm_dict_set(CvmVM *vm, CvmDict *d, CvmValue key, CvmValue val) {
    if (d->keys == NULL) {
        d->keys = cvm_dict_keys_new(vm, 8);
        d->values = NULL;
        d->hdr.aux = CVM_SLAB_HEAP_CLS;
    }
    uint32_t h = cvm_val_hash(key);

    /* Split-table fast path: update existing key in-place without combining. */
    if (d->values != NULL) {
        int32_t ix = dk_lookup_index(d->keys, key, h);
        if (ix >= 0) {
            CvmValue old = d->values[ix];
            cvm_incref(val);
            d->values[ix] = val;
            if (old == CVM_UNBOUND) {
                d->count++;
            } else {
                cvm_decref(vm, old);
            }
            d->version = cvm_next_dict_version(vm);
            return;
        }
        /* Key mismatch in split table -> automatic fallback to combined mode. */
        cvm_dict_combine(vm, d);
    }

    /* Combined mode */
    CvmDictKeys *dk = d->keys;
    uint32_t mask = dk->dk_size - 1U;
    uint32_t i = h & mask;
    uint32_t perturb = h;
    int64_t first_dummy = -1;
    for (;;) {
        int32_t ix = dk_get_index(dk, i);
        if (ix == DKIX_EMPTY) {
            if (dk->dk_usable == 0) {
                uint32_t next_min = (d->count * 2U) + 2U;
                if (next_min < dk->dk_size) next_min = dk->dk_size;
                dict_resize_combined(vm, d, next_min);
                dk = d->keys;
                uint32_t slot = dk_find_empty_slot(dk, h);
                uint32_t eidx = dk->dk_nentries++;
                dk->dk_usable--;
                dk_set_index(dk, slot, (int32_t)eidx);
                cvm_incref(key);
                cvm_incref(val);
                dk->dk_entries[eidx].hash = h;
                dk->dk_entries[eidx].pad = 0;
                dk->dk_entries[eidx].key = key;
                dk->dk_entries[eidx].val = val;
                d->count++;
                d->version = cvm_next_dict_version(vm);
                return;
            }
            uint32_t dst_slot = (first_dummy >= 0) ? (uint32_t)first_dummy : i;
            uint32_t eidx = dk->dk_nentries++;
            dk->dk_usable--;
            dk_set_index(dk, dst_slot, (int32_t)eidx);
            cvm_incref(key);
            cvm_incref(val);
            dk->dk_entries[eidx].hash = h;
            dk->dk_entries[eidx].pad = 0;
            dk->dk_entries[eidx].key = key;
            dk->dk_entries[eidx].val = val;
            d->count++;
            d->version = cvm_next_dict_version(vm);
            return;
        }
        if (ix == DKIX_DUMMY) {
            if (first_dummy < 0) first_dummy = (int64_t)i;
        } else {
            CvmDictKeyEntry *ep = &dk->dk_entries[ix];
            if (CVM_LIKELY(ep->key == key) ||
                (ep->key != CVM_UNBOUND && ep->hash == h && dict_key_equal(ep->key, key))) {
                CvmValue old = ep->val;
                cvm_incref(val);
                ep->val = val;
                if (old != CVM_UNBOUND) {
                    cvm_decref(vm, old);
                }
                d->version = cvm_next_dict_version(vm);
                return;
            }
        }
        perturb >>= 5;
        i = (i * 5U + perturb + 1U) & mask;
    }
}

bool cvm_dict_del(CvmVM *vm, CvmDict *d, CvmValue key) {
    if (d == NULL || d->count == 0 || d->keys == NULL) {
        return false;
    }
    /* Automatic fallback from split -> combined on deletion. */
    if (d->values != NULL) {
        uint32_t h = cvm_val_hash(key);
        int32_t ix = dk_lookup_index(d->keys, key, h);
        if (ix < 0 || d->values[ix] == CVM_UNBOUND) {
            return false;
        }
        cvm_dict_combine(vm, d);
    }

    CvmDictKeys *dk = d->keys;
    uint32_t h = cvm_val_hash(key);
    uint32_t mask = dk->dk_size - 1U;
    uint32_t i = h & mask;
    uint32_t perturb = h;
    for (;;) {
        int32_t ix = dk_get_index(dk, i);
        if (ix == DKIX_EMPTY) {
            return false;
        }
        if (ix >= 0) {
            CvmDictKeyEntry *ep = &dk->dk_entries[ix];
            if (ep->key != CVM_UNBOUND && ep->hash == h && dict_key_equal(ep->key, key)) {
                CvmValue ok = ep->key;
                CvmValue ov = ep->val;
                ep->key = CVM_UNBOUND;
                ep->val = CVM_UNBOUND;
                dk_set_index(dk, i, DKIX_DUMMY);
                d->count--;
                d->version = cvm_next_dict_version(vm);
                cvm_decref(vm, ok);
                if (ov != CVM_UNBOUND) {
                    cvm_decref(vm, ov);
                }
                return true;
            }
        }
        perturb >>= 5;
        i = (i * 5U + perturb + 1U) & mask;
    }
}

void cvm_dict_clear(CvmVM *vm, CvmDict *d) {
    if (d == NULL) return;
    if ((d->hdr.flags & CVM_FLAG_DICT_INLINE_KEYS) != 0 && d->keys != NULL) {
        CvmDictKeys *dk = d->keys;
        CvmValue old_kv[10];
        uint32_t old_n = 0;
        uint32_t n = dk->dk_nentries;
        for (uint32_t i = 0; i < n && i < 5U; i++) {
            CvmDictKeyEntry *ep = &dk->dk_entries[i];
            if (ep->key != CVM_UNBOUND) {
                old_kv[old_n++] = ep->key;
                ep->key = CVM_UNBOUND;
            }
            if (ep->val != CVM_UNBOUND) {
                old_kv[old_n++] = ep->val;
                ep->val = CVM_UNBOUND;
            }
        }
        d->count = 0;
        d->version = cvm_next_dict_version(vm);
        dk->dk_nentries = 0;
        dk->dk_usable = 5U;
        memset(dk->dk_indices, 0xFF, 8U);
        for (uint32_t i = 0; i < old_n; i++) {
            cvm_decref(vm, old_kv[i]);
        }
        return;
    }
    CvmValue *vals = d->values;
    uint8_t vcls = (uint8_t)d->hdr.aux;
    CvmDictKeys *old_dk = d->keys;
    uint32_t old_n = (old_dk != NULL) ? old_dk->dk_nentries : 0U;
    d->values = NULL;
    d->hdr.aux = CVM_SLAB_HEAP_CLS;
    d->keys = cvm_dict_keys_new(vm, 8);
    d->count = 0;
    d->version = cvm_next_dict_version(vm);
    if (vals != NULL) {
        for (uint32_t i = 0; i < old_n; i++) {
            if (vals[i] != CVM_UNBOUND) {
                cvm_decref(vm, vals[i]);
            }
        }
        cvm_slab_free_buf(vm, vals, vcls);
    }
    if (old_dk != NULL) {
        cvm_dict_keys_decref(vm, old_dk);
    }
}

CvmDict *cvm_dict_copy(CvmVM *vm, CvmDict *d) {
    if (d->values != NULL && d->keys != NULL) {
        return cvm_dict_new_split(vm, d->keys, d->values);
    }
    CvmDict *cp = cvm_dict_new(vm, d->count);
    if (d->keys != NULL) {
        for (uint32_t i = 0; i < d->keys->dk_nentries; i++) {
            CvmDictKeyEntry *ep = &d->keys->dk_entries[i];
            if (ep->key != CVM_UNBOUND && ep->val != CVM_UNBOUND) {
                cvm_dict_set(vm, cp, ep->key, ep->val);
            }
        }
    }
    return cp;
}

bool cvm_dict_equal(CvmDict *a, CvmDict *b) {
    if (a == b) return true;
    if (a == NULL || b == NULL) return false;
    if (a->count != b->count) return false;
    if (a->count == 0) return true;
    uint32_t n = cvm_dict_nentries(a);
    for (uint32_t i = 0; i < n; i++) {
        CvmValue k = CVM_UNBOUND, va = CVM_UNBOUND, vb = CVM_UNBOUND;
        if (!cvm_dict_entry_at_idx(a, i, &k, &va)) continue;
        if (!cvm_dict_get(b, k, &vb)) return false;
        if (!cvm_val_equal(va, vb)) return false;
    }
    return true;
}

void cvm_dict_dealloc(CvmVM *vm, CvmDict *d) {
    if ((d->hdr.flags & CVM_FLAG_DICT_INLINE_KEYS) != 0) {
        d->hdr.flags &= (uint8_t)~CVM_FLAG_DICT_INLINE_KEYS;
        CvmDictKeys *dk = d->keys;
        d->keys = NULL;
        d->count = 0;
        if (dk != NULL) {
            uint32_t n = dk->dk_nentries;
            dk->dk_nentries = 0;
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k = dk->dk_entries[i].key;
                CvmValue v = dk->dk_entries[i].val;
                dk->dk_entries[i].key = CVM_UNBOUND;
                dk->dk_entries[i].val = CVM_UNBOUND;
                if (k != CVM_UNBOUND) cvm_decref(vm, k);
                if (v != CVM_UNBOUND) cvm_decref(vm, v);
            }
        }
        return;
    }
    CvmValue *vals = d->values;
    uint8_t vcls = (uint8_t)d->hdr.aux;
    CvmDictKeys *dk = d->keys;
    uint32_t n = (dk != NULL) ? dk->dk_nentries : 0U;
    d->values = NULL;
    d->hdr.aux = CVM_SLAB_HEAP_CLS;
    d->keys = NULL;
    d->count = 0;
    if (vals != NULL) {
        for (uint32_t i = 0; i < n; i++) {
            if (vals[i] != CVM_UNBOUND) {
                cvm_decref(vm, vals[i]);
            }
        }
        cvm_slab_free_buf(vm, vals, vcls);
    }
    if (dk != NULL) {
        cvm_dict_keys_decref(vm, dk);
    }
}

uint32_t cvm_dict_nentries(const CvmDict *d) {
    if (d == NULL || d->keys == NULL) return 0;
    return d->keys->dk_nentries;
}

bool cvm_dict_entry_at_idx(const CvmDict *d, uint32_t idx, CvmValue *out_k, CvmValue *out_v) {
    if (d == NULL || d->keys == NULL || idx >= d->keys->dk_nentries) {
        return false;
    }
    const CvmDictKeyEntry *ep = &d->keys->dk_entries[idx];
    if (ep->key == CVM_UNBOUND) {
        return false;
    }
    CvmValue v = (d->values != NULL) ? d->values[idx] : ep->val;
    if (v == CVM_UNBOUND) {
        return false;
    }
    *out_k = ep->key;
    *out_v = v;
    return true;
}

/* --- Lazy 32-byte CvmDictView --- */

CvmDictView *cvm_dict_view_new(CvmVM *vm, CvmDict *d, uint16_t kind) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmDictView);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmDictView *dv = (CvmDictView *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&dv->hdr, CVM_OBJ_DICT_VIEW, 0, cls, kind);
    dv->dict = d;
    cvm_incref(cvm_from_obj(d));
    cvm_gc_track(vm, &dv->hdr);
    return dv;
}

/* --- Dict Methods --- */

static CvmDict *unwrap_dict_val(CvmValue v) {
    if (!cvm_is_obj(v)) return NULL;
    CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_DICT) return (CvmDict *)h;
    if (h->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)h)->base_val;
        if (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_DICT) {
            return (CvmDict *)cvm_as_obj(bv);
        }
    }
    return NULL;
}

static CvmDict *expect_dict_self(CvmVM *vm, const CvmValue *args, uint32_t argc, const char *mname) {
    (void)mname;
    CvmDict *d = (argc >= 1) ? unwrap_dict_val(args[0]) : NULL;
    if (d == NULL) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'dict' object");
        return NULL;
    }
    return d;
}

static CvmValue dict_m_get(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmDict *d = expect_dict_self(vm, args, argc, "get");
    if (!d) return CVM_UNBOUND;
    if (argc < 2 || argc > 3) {
        cvm_set_exception(vm, "TypeError", "dict.get expected 1 or 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue key = args[1];
    CvmValue out = CVM_UNBOUND;
    bool found = (cvm_is_sstr(key) || (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_STRING))
                     ? cvm_dict_get_str(d, key, &out)
                     : cvm_dict_get(d, key, &out);
    if (found) {
        cvm_incref(out);
        return out;
    }
    CvmValue def = (argc == 3) ? args[2] : CVM_NONE;
    cvm_incref(def);
    return def;
}

static CvmValue dict_m_pop(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmDict *d = expect_dict_self(vm, args, argc, "pop");
    if (!d) return CVM_UNBOUND;
    if (argc < 2 || argc > 3) {
        cvm_set_exception(vm, "TypeError", "dict.pop expected 1 or 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue out = CVM_UNBOUND;
    if (cvm_dict_get(d, args[1], &out)) {
        cvm_incref(out);
        cvm_dict_del(vm, d, args[1]);
        return out;
    }
    if (argc == 3) {
        cvm_incref(args[2]);
        return args[2];
    }
    cvm_set_exception(vm, "KeyError", "key not found");
    return CVM_UNBOUND;
}

static CvmValue dict_m_setdefault(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmDict *d = expect_dict_self(vm, args, argc, "setdefault");
    if (!d) return CVM_UNBOUND;
    if (argc < 2 || argc > 3) {
        cvm_set_exception(vm, "TypeError", "dict.setdefault expected 1 or 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue out = CVM_UNBOUND;
    if (cvm_dict_get(d, args[1], &out)) {
        cvm_incref(out);
        return out;
    }
    CvmValue def = (argc == 3) ? args[2] : CVM_NONE;
    cvm_dict_set(vm, d, args[1], def);
    cvm_incref(def);
    return def;
}

bool cvm_dict_update_val(CvmVM *vm, CvmDict *d, CvmValue other) {
    CvmDict *od = unwrap_dict_val(other);
    if (od != NULL) {
        uint32_t n = cvm_dict_nentries(od);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (cvm_dict_entry_at_idx(od, i, &k, &v)) {
                cvm_dict_set(vm, d, k, v);
            }
        }
        return true;
    }
    /* Mapping protocol: if other has .keys(), iterate keys and fetch other[k]. */
    CvmValue kk = cvm_string_new(vm, "keys", 4);
    CvmValue keys_fn = cvm_getattr(vm, other, kk);
    cvm_decref(vm, kk);
    if (keys_fn != CVM_UNBOUND) {
        CvmValue keys_obj = cvm_call_value(vm, keys_fn, NULL, 0, NULL);
        cvm_decref(vm, keys_fn);
        if (keys_obj == CVM_UNBOUND && vm->exc_pending) return false;
        CvmValue kit = cvm_get_iter(vm, keys_obj);
        cvm_decref(vm, keys_obj);
        if (kit == CVM_UNBOUND) return false;
        CvmValue k_gi = cvm_string_new(vm, "__getitem__", 11);
        CvmValue gi_fn = cvm_getattr(vm, other, k_gi);
        cvm_decref(vm, k_gi);
        for (;;) {
            bool ex = false;
            CvmValue k = cvm_iter_next(vm, kit, &ex);
            if (ex) break;
            if (k == CVM_UNBOUND && vm->exc_pending) {
                if (gi_fn != CVM_UNBOUND) cvm_decref(vm, gi_fn);
                cvm_decref(vm, kit);
                return false;
            }
            CvmValue v = CVM_UNBOUND;
            if (gi_fn != CVM_UNBOUND) {
                v = cvm_call_value(vm, gi_fn, &k, 1, NULL);
            }
            if (v == CVM_UNBOUND && vm->exc_pending) {
                cvm_decref(vm, k);
                if (gi_fn != CVM_UNBOUND) cvm_decref(vm, gi_fn);
                cvm_decref(vm, kit);
                return false;
            }
            cvm_dict_set(vm, d, k, v);
            cvm_decref(vm, k);
            cvm_decref(vm, v);
        }
        if (gi_fn != CVM_UNBOUND) cvm_decref(vm, gi_fn);
        cvm_decref(vm, kit);
        return true;
    }
    if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") == 0) {
        cvm_clear_exception(vm);
    }
    CvmValue it = cvm_get_iter(vm, other);
    if (it == CVM_UNBOUND) return false;
    for (;;) {
        bool exhausted = false;
        CvmValue item = cvm_iter_next(vm, it, &exhausted);
        if (exhausted) break;
        if (item == CVM_UNBOUND) {
            cvm_decref(vm, it);
            return false;
        }
        /* Extract 2-element pair */
        CvmValue pair_it = cvm_get_iter(vm, item);
        cvm_decref(vm, item);
        if (pair_it == CVM_UNBOUND) {
            cvm_decref(vm, it);
            return false;
        }
        bool ex1 = false, ex2 = false, ex3 = false;
        CvmValue k = cvm_iter_next(vm, pair_it, &ex1);
        if (ex1 || k == CVM_UNBOUND) {
            cvm_decref(vm, pair_it);
            cvm_decref(vm, it);
            if (!vm->exc_pending) cvm_set_exception(vm, "ValueError", "dictionary update sequence element has length 0; 2 is required");
            return false;
        }
        CvmValue v = cvm_iter_next(vm, pair_it, &ex2);
        if (ex2 || v == CVM_UNBOUND) {
            cvm_decref(vm, k);
            cvm_decref(vm, pair_it);
            cvm_decref(vm, it);
            if (!vm->exc_pending) cvm_set_exception(vm, "ValueError", "dictionary update sequence element has length 1; 2 is required");
            return false;
        }
        CvmValue extra = cvm_iter_next(vm, pair_it, &ex3);
        cvm_decref(vm, pair_it);
        if (!ex3) {
            cvm_decref(vm, extra);
            cvm_decref(vm, k);
            cvm_decref(vm, v);
            cvm_decref(vm, it);
            cvm_set_exception(vm, "ValueError", "dictionary update sequence element has length > 2; 2 is required");
            return false;
        }
        cvm_dict_set(vm, d, k, v);
        cvm_decref(vm, k);
        cvm_decref(vm, v);
    }
    cvm_decref(vm, it);
    return true;
}

static CvmValue dict_m_update(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    CvmDict *d = expect_dict_self(vm, args, argc, "update");
    if (!d) return CVM_UNBOUND;
    if (argc > 2) {
        cvm_set_exception(vm, "TypeError", "dict.update expected at most 1 argument");
        return CVM_UNBOUND;
    }
    if (argc == 2) {
        if (!cvm_dict_update_val(vm, d, args[1])) {
            return CVM_UNBOUND;
        }
    }
    if (kwargs != NULL) {
        uint32_t n = cvm_dict_nentries(kwargs);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (cvm_dict_entry_at_idx(kwargs, i, &k, &v)) {
                cvm_dict_set(vm, d, k, v);
            }
        }
    }
    return CVM_NONE;
}

static CvmValue dict_m_keys(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmDict *d = expect_dict_self(vm, args, argc, "keys");
    if (!d) return CVM_UNBOUND;
    return cvm_from_obj(cvm_dict_view_new(vm, d, CVM_DICT_VIEW_KEYS));
}

static CvmValue dict_m_values(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmDict *d = expect_dict_self(vm, args, argc, "values");
    if (!d) return CVM_UNBOUND;
    return cvm_from_obj(cvm_dict_view_new(vm, d, CVM_DICT_VIEW_VALUES));
}

static CvmValue dict_m_items(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmDict *d = expect_dict_self(vm, args, argc, "items");
    if (!d) return CVM_UNBOUND;
    return cvm_from_obj(cvm_dict_view_new(vm, d, CVM_DICT_VIEW_ITEMS));
}

static CvmValue dict_m_copy(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmDict *d = expect_dict_self(vm, args, argc, "copy");
    if (!d) return CVM_UNBOUND;
    return cvm_from_obj(cvm_dict_copy(vm, d));
}

static CvmValue dict_m_clear(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmDict *d = expect_dict_self(vm, args, argc, "clear");
    if (!d) return CVM_UNBOUND;
    cvm_dict_clear(vm, d);
    return CVM_NONE;
}

static CvmValue dict_m_fromkeys(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    /* Called as classmethod: args[0] is cls, args[1] is iterable, optional args[2] is value */
    if (argc < 2 || argc > 3) {
        cvm_set_exception(vm, "TypeError", "fromkeys expected 1 or 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue fill = (argc == 3) ? args[2] : CVM_NONE;
    CvmValue it = cvm_get_iter(vm, args[1]);
    if (it == CVM_UNBOUND) return CVM_UNBOUND;
    CvmDict *d = cvm_dict_new(vm, 8);
    for (;;) {
        bool exhausted = false;
        CvmValue k = cvm_iter_next(vm, it, &exhausted);
        if (exhausted) break;
        if (k == CVM_UNBOUND) {
            cvm_decref(vm, it);
            cvm_decref(vm, cvm_from_obj(d));
            return CVM_UNBOUND;
        }
        cvm_dict_set(vm, d, k, fill);
        cvm_decref(vm, k);
    }
    cvm_decref(vm, it);
    return cvm_from_obj(d);
}

static CvmValue dict_m_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmDict *d = expect_dict_self(vm, args, argc, "__getitem__");
    if (!d) return CVM_UNBOUND;
    if (argc != 2) { cvm_set_exception(vm, "TypeError", "__getitem__() takes 1 argument"); return CVM_UNBOUND; }
    CvmValue out = CVM_UNBOUND;
    if (cvm_dict_get(d, args[1], &out)) {
        cvm_incref(out);
        return out;
    }
    cvm_set_exception(vm, "KeyError", "key not found");
    return CVM_UNBOUND;
}

static CvmValue dict_m_setitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmDict *d = expect_dict_self(vm, args, argc, "__setitem__");
    if (!d) return CVM_UNBOUND;
    if (argc != 3) { cvm_set_exception(vm, "TypeError", "__setitem__() takes 2 arguments"); return CVM_UNBOUND; }
    cvm_dict_set(vm, d, args[1], args[2]);
    return CVM_NONE;
}

static CvmValue dict_m_delitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmDict *d = expect_dict_self(vm, args, argc, "__delitem__");
    if (!d) return CVM_UNBOUND;
    if (argc != 2) { cvm_set_exception(vm, "TypeError", "__delitem__() takes 1 argument"); return CVM_UNBOUND; }
    if (!cvm_dict_del(vm, d, args[1])) {
        cvm_set_exception(vm, "KeyError", "key not found");
        return CVM_UNBOUND;
    }
    return CVM_NONE;
}

static void reg_dict_method(CvmVM *vm, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, nv, vm->type_dict);
    cvm_dict_set(vm, vm->type_dict->dict, nv, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, nv);
}

void cvm_dict_register_methods(CvmVM *vm) {
    reg_dict_method(vm, "get", dict_m_get);
    reg_dict_method(vm, "pop", dict_m_pop);
    reg_dict_method(vm, "setdefault", dict_m_setdefault);
    reg_dict_method(vm, "update", dict_m_update);
    reg_dict_method(vm, "keys", dict_m_keys);
    reg_dict_method(vm, "values", dict_m_values);
    reg_dict_method(vm, "items", dict_m_items);
    reg_dict_method(vm, "copy", dict_m_copy);
    reg_dict_method(vm, "clear", dict_m_clear);
    reg_dict_method(vm, "__getitem__", dict_m_getitem);
    reg_dict_method(vm, "__setitem__", dict_m_setitem);
    reg_dict_method(vm, "__delitem__", dict_m_delitem);

    /* fromkeys as classmethod */
    CvmValue nv = cvm_string_new(vm, "fromkeys", 8);
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, dict_m_fromkeys, nv);
    CvmClassMethod *cm = cvm_classmethod_new(vm, cvm_from_obj(bf));
    cvm_dict_set(vm, vm->type_dict->dict, nv, cvm_from_obj(cm));
    cvm_decref(vm, cvm_from_obj(cm));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, nv);
}
