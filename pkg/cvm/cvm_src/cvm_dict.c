//go:build cvm && cgo

#include "../cvm_val.h"
#include "../cvm_opcodes.h"

#include <stdlib.h>

enum : int32_t {
    DKIX_EMPTY = -1,
    DKIX_DUMMY = -2,
};

bool dict_key_unhashable(CvmValue key);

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

static inline bool dict_key_equal(CvmVM *vm, CvmValue a, CvmValue b) {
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
    if (vm != NULL) return cvm_val_equal_vm(vm, a, b);
    return cvm_val_equal(a, b);
}

static int32_t dk_lookup_index(CvmVM *vm, const CvmDictKeys *dk, CvmValue key, uint32_t hash) {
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
            if (ek != CVM_UNBOUND && ep->hash == hash && dict_key_equal(vm, ek, key)) {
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

static inline uint32_t dict_key_hash_vm(CvmVM *vm, CvmValue key) {
    if (cvm_is_sstr(key)) return dict_str_hash_fast(key);
    if (CVM_LIKELY(cvm_is_obj(key)) && cvm_as_obj(key)->kind == CVM_OBJ_STRING) {
        return dict_str_hash_fast(key);
    }
    return cvm_val_hash_vm(vm, key);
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
        uint32_t h = cvm_val_hash_vm(vm, k);
        int32_t existing = dk_lookup_index(vm, dk, k, h);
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
        d->vm = vm;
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
    d->vm = vm;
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
    d->vm = vm;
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
    uint32_t h = dict_key_hash_vm(d->vm, key);
    int32_t ix = dk_lookup_index(d->vm, d->keys, key, h);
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
    /* Small inline dicts (entries held in the allocation itself): for an
     * inline-string or interned lookup key, a direct pointer scan over
     * the entry array avoids the hash, mask, and index-table load. The
     * scan is exact for hits (word equality is content equality for
     * inline strings and canonical identity for interned strings). On a
     * miss it proves absence only when every live entry is also an
     * inline or interned string of a length that cannot content-match;
     * anything else falls through to the hashed probe below. */
    if ((d->hdr.flags & CVM_FLAG_DICT_INLINE_KEYS) != 0) {
        bool key_eligible = cvm_is_sstr(key) ||
            (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_STRING &&
             (cvm_as_obj(key)->flags & CVM_FLAG_INTERNED) != 0);
        if (key_eligible) {
            const CvmDictKeys *dk0 = d->keys;
            const CvmDictKeyEntry *entries0 = dk0->dk_entries;
            uint32_t n0 = dk0->dk_nentries;
            bool may_match = false;
            for (uint32_t ei = 0; ei < n0; ei++) {
                CvmValue ek = entries0[ei].key;
                if (ek == key) {
                    CvmValue v = (d->values != NULL) ? d->values[ei] : entries0[ei].val;
                    if (CVM_UNLIKELY(v == CVM_UNBOUND)) return false;
                    *out_val = v;
                    return true;
                }
                if (ek == CVM_UNBOUND) continue;
                if (cvm_is_sstr(ek)) {
                    if (cvm_is_obj(key) &&
                        cvm_sstr_len(ek) == ((const CvmString *)cvm_as_obj(key))->len) {
                        may_match = true;
                    }
                } else if (cvm_is_obj(ek) && cvm_as_obj(ek)->kind == CVM_OBJ_STRING) {
                    if ((cvm_as_obj(ek)->flags & CVM_FLAG_INTERNED) == 0) {
                        may_match = true;
                    } else if (cvm_is_sstr(key) &&
                               ((const CvmString *)cvm_as_obj(ek))->len == cvm_sstr_len(key)) {
                        may_match = true;
                    }
                } else {
                    may_match = true;
                }
            }
            if (!may_match) return false;
        }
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
                } else if (dict_key_equal(d->vm, ek, key)) {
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
                    } else if (dict_key_equal(d->vm, ek, key)) {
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
                } else if (dict_key_equal(d->vm, ek, key)) {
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
    uint32_t h = dict_key_hash_vm(vm, key);

    if (CVM_UNLIKELY(d->values != NULL)) {
        int32_t ix = dk_lookup_index(d->vm, d->keys, key, h);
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
                    match = dict_key_equal(vm, ek, key);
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

bool dict_key_unhashable(CvmValue key) {
    if (!cvm_is_obj(key)) return false;
    uint8_t k = cvm_as_obj(key)->kind;
    if (k == CVM_OBJ_STRING) return false;
    if (k == CVM_OBJ_LIST || k == CVM_OBJ_DICT || k == CVM_OBJ_SET ||
        k == CVM_OBJ_BYTEARRAY) return true;
    if (k == CVM_OBJ_DICT_VIEW) {
        const CvmDictView *dv = (const CvmDictView *)cvm_as_obj(key);
        return dv->hdr.aux != CVM_DICT_VIEW_VALUES;
    }
    if (k == CVM_OBJ_TUPLE) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(key);
        for (uint32_t i = 0; i < t->len; i++) {
            if (dict_key_unhashable(t->items[i])) return true;
        }
    }
    return false;
}

void cvm_dict_set(CvmVM *vm, CvmDict *d, CvmValue key, CvmValue val) {
    if (dict_key_unhashable(key)) {
        cvm_set_exception(vm, "TypeError", "unhashable type");
        return;
    }
    if (d->keys == NULL) {
        d->keys = cvm_dict_keys_new(vm, 8);
        d->values = NULL;
        d->hdr.aux = CVM_SLAB_HEAP_CLS;
    }
    uint32_t h = dict_key_hash_vm(vm, key);

    /* Split-table fast path: update existing key in-place without combining. */
    if (d->values != NULL) {
        int32_t ix = dk_lookup_index(d->vm, d->keys, key, h);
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
                (ep->key != CVM_UNBOUND && ep->hash == h && dict_key_equal(vm, ep->key, key))) {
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
        uint32_t h = cvm_val_hash_vm(vm, key);
        int32_t ix = dk_lookup_index(d->vm, d->keys, key, h);
        if (ix < 0 || d->values[ix] == CVM_UNBOUND) {
            return false;
        }
        cvm_dict_combine(vm, d);
    }

    CvmDictKeys *dk = d->keys;
    uint32_t h = cvm_val_hash_vm(vm, key);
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
            if (ep->key != CVM_UNBOUND && ep->hash == h && dict_key_equal(vm, ep->key, key)) {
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

/* VM-aware dict equality: values compare through cvm_val_equal_vm so
 * Python-level __eq__ on values (and nested containers) is honored,
 * matching CPython dict.__eq__. Keys go through cvm_dict_get, which is
 * already VM-aware via the dict's vm pointer. */
bool cvm_dict_equal_vm(CvmVM *vm, CvmDict *a, CvmDict *b) {
    if (a == b) return true;
    if (a == NULL || b == NULL) return false;
    if (a->count != b->count) return false;
    if (a->count == 0) return true;
    uint32_t n = cvm_dict_nentries(a);
    for (uint32_t i = 0; i < n; i++) {
        CvmValue k = CVM_UNBOUND, va = CVM_UNBOUND, vb = CVM_UNBOUND;
        if (!cvm_dict_entry_at_idx(a, i, &k, &va)) continue;
        if (!cvm_dict_get(b, k, &vb)) return false;
        if (!cvm_val_equal_vm(vm, va, vb)) return false;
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
    if (dict_key_unhashable(key)) { cvm_set_exception(vm, "TypeError", "unhashable type"); return CVM_UNBOUND; }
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
    if (dict_key_unhashable(args[1])) { cvm_set_exception(vm, "TypeError", "unhashable type"); return CVM_UNBOUND; }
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
    if (vm->exc_pending) return CVM_UNBOUND;
    cvm_incref(def);
    return def;
}

static bool dict_subclass_custom_iter(CvmVM *vm, CvmValue v) {
    if (!cvm_is_obj(v) || cvm_as_obj(v)->kind != CVM_OBJ_INSTANCE) return false;
    CvmType *tp = ((const CvmInstance *)cvm_as_obj(v))->type;
    if (tp == NULL || tp->mro == NULL) return false;
    for (uint32_t i = 0; i < tp->mro->len; i++) {
        CvmValue mv = tp->mro->items[i];
        if (!cvm_is_obj(mv) || cvm_as_obj(mv)->kind != CVM_OBJ_TYPE) continue;
        CvmType *c = (CvmType *)cvm_as_obj(mv);
        if (c == vm->type_dict) return false;
        if (c->dict != NULL) {
            CvmValue name = cvm_string_new(vm, "__iter__", 8);
            CvmValue tmp = CVM_UNBOUND;
            bool found = cvm_dict_get_str(c->dict, name, &tmp);
            cvm_decref(vm, name);
            if (found) return true;
        }
    }
    return false;
}

bool cvm_dict_update_val(CvmVM *vm, CvmDict *d, CvmValue other) {
    CvmDict *od = unwrap_dict_val(other);
    if (od != NULL && !dict_subclass_custom_iter(vm, other)) {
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

bool cvm_dict_unpack_mapping(CvmVM *vm, CvmDict *d, CvmValue other) {
    if (!cvm_is_obj(other)) {
        cvm_set_exception(vm, "TypeError", "mapping expected for ** unpacking");
        return false;
    }
    if (unwrap_dict_val(other) == NULL) {
        CvmValue kk = cvm_string_new(vm, "keys", 4);
        CvmValue keys_fn = cvm_getattr(vm, other, kk);
        cvm_decref(vm, kk);
        if (keys_fn == CVM_UNBOUND) {
            if (vm->exc_pending) cvm_clear_exception(vm);
            cvm_set_exception(vm, "TypeError", "mapping expected for ** unpacking");
            return false;
        }
        cvm_decref(vm, keys_fn);
    }
    return cvm_dict_update_val(vm, d, other);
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

static CvmValue dict_merge_plain(CvmVM *vm, CvmDict *left, CvmDict *right) {
    CvmDict *res = cvm_dict_copy(vm, left);
    uint32_t n = cvm_dict_nentries(right);
    for (uint32_t i = 0; i < n; i++) {
        CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
        if (cvm_dict_entry_at_idx(right, i, &k, &v)) {
            cvm_dict_set(vm, res, k, v);
            if (vm->exc_pending) {
                cvm_decref(vm, cvm_from_obj(res));
                return CVM_UNBOUND;
            }
        }
    }
    return cvm_from_obj(res);
}

static CvmValue dict_m_or(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) return CVM_NOT_IMPL;
    CvmDict *left = unwrap_dict_val(args[0]);
    CvmDict *right = unwrap_dict_val(args[1]);
    if (left == NULL || right == NULL) return CVM_NOT_IMPL;
    return dict_merge_plain(vm, left, right);
}

static CvmValue dict_m_ror(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) return CVM_NOT_IMPL;
    CvmDict *right = unwrap_dict_val(args[0]);
    CvmDict *left = unwrap_dict_val(args[1]);
    if (left == NULL || right == NULL) return CVM_NOT_IMPL;
    return dict_merge_plain(vm, left, right);
}

static CvmValue dict_m_ior(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) return CVM_NOT_IMPL;
    CvmDict *dst = unwrap_dict_val(args[0]);
    if (dst == NULL) return CVM_NOT_IMPL;
    if (!cvm_dict_update_val(vm, dst, args[1])) return CVM_UNBOUND;
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue dict_m_clear(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmDict *d = expect_dict_self(vm, args, argc, "clear");
    if (!d) return CVM_UNBOUND;
    cvm_dict_clear(vm, d);
    return CVM_NONE;
}

static CvmValue dict_m_popitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmDict *d = expect_dict_self(vm, args, argc, "popitem");
    if (!d) return CVM_UNBOUND;
    if (d->count == 0) {
        cvm_set_exception(vm, "KeyError", "popitem(): dictionary is empty");
        return CVM_UNBOUND;
    }
    CvmValue last_k = CVM_UNBOUND, last_v = CVM_UNBOUND;
    uint32_t n = cvm_dict_nentries(d);
    for (uint32_t i = 0; i < n; i++) {
        CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
        if (cvm_dict_entry_at_idx(d, i, &k, &v)) {
            last_k = k;
            last_v = v;
        }
    }
    if (last_k == CVM_UNBOUND) {
        cvm_set_exception(vm, "KeyError", "popitem(): dictionary is empty");
        return CVM_UNBOUND;
    }
    CvmTuple *t = cvm_tuple_new(vm, 2);
    cvm_incref(last_k);
    cvm_incref(last_v);
    t->items[0] = last_k;
    t->items[1] = last_v;
    cvm_dict_del(vm, d, last_k);
    return cvm_from_obj(t);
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
    if (dict_key_unhashable(args[1])) { cvm_set_exception(vm, "TypeError", "unhashable type"); return CVM_UNBOUND; }
    CvmValue out = CVM_UNBOUND;
    if (cvm_dict_get(d, args[1], &out)) {
        cvm_incref(out);
        return out;
    }
    /* Subclass instances dispatch __missing__ (CPython dict semantics);
     * the subscript opcode path handles this too, but a bound
     * __getitem__method (e.g. map(d.__getitem__, ...)) lands here. */
    if (cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_INSTANCE) {
        CvmType *tp = ((const CvmInstance *)cvm_as_obj(args[0]))->type;
        CvmValue km = cvm_string_new(vm, "__missing__", 11);
        CvmValue mfn = cvm_type_lookup_mro(tp, km);
        cvm_decref(vm, km);
        if (mfn != CVM_UNBOUND && mfn != CVM_NONE) {
            CvmValue margs[2] = { args[0], args[1] };
            return cvm_call_value(vm, mfn, margs, 2, NULL);
        }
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
    if (vm->exc_pending) return CVM_UNBOUND;
    return CVM_NONE;
}

static CvmValue dict_m_delitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    CvmDict *d = expect_dict_self(vm, args, argc, "__delitem__");
    if (!d) return CVM_UNBOUND;
    if (argc != 2) { cvm_set_exception(vm, "TypeError", "__delitem__() takes 1 argument"); return CVM_UNBOUND; }
    if (dict_key_unhashable(args[1])) { cvm_set_exception(vm, "TypeError", "unhashable type"); return CVM_UNBOUND; }
    if (!cvm_dict_del(vm, d, args[1])) {
        cvm_set_exception(vm, "KeyError", "key not found");
        return CVM_UNBOUND;
    }
    return CVM_NONE;
}

/* --- Dict-view set operations & rich comparisons --- */

static bool dv_is_view(CvmValue v) {
    return cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_DICT_VIEW;
}

static bool dv_is_setlike(CvmValue v) {
    if (!cvm_is_obj(v)) return false;
    uint8_t k = cvm_as_obj(v)->kind;
    if (k == CVM_OBJ_SET || k == CVM_OBJ_FROZENSET) return true;
    if (k == CVM_OBJ_DICT_VIEW) {
        uint16_t w = ((const CvmDictView *)cvm_as_obj(v))->hdr.aux;
        return w == CVM_DICT_VIEW_KEYS || w == CVM_DICT_VIEW_ITEMS;
    }
    return false;
}

static uint32_t dv_len(CvmValue v) {
    const CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_DICT_VIEW) return ((const CvmDictView *)h)->dict->count;
    return ((const CvmSet *)h)->count;
}

static bool dv_contains(CvmVM *vm, CvmValue view, CvmValue item) {
    if (!dv_is_view(view)) return false;
    CvmDictView *dv = (CvmDictView *)cvm_as_obj(view);
    if (dv->hdr.aux == CVM_DICT_VIEW_KEYS) {
        if (cvm_is_obj(item)) {
            uint8_t k = cvm_as_obj(item)->kind;
            if (k == CVM_OBJ_LIST || k == CVM_OBJ_DICT || k == CVM_OBJ_SET || k == CVM_OBJ_DICT_VIEW) return false;
        }
        CvmValue dummy = CVM_UNBOUND;
        return cvm_dict_get(dv->dict, item, &dummy);
    }
    if (dv->hdr.aux == CVM_DICT_VIEW_VALUES) {
        uint32_t n = cvm_dict_nentries(dv->dict);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (cvm_dict_entry_at_idx(dv->dict, i, &k, &v) && (v == item || cvm_val_equal_vm(vm, v, item))) return true;
        }
        return false;
    }
    if (cvm_is_obj(item) && cvm_as_obj(item)->kind == CVM_OBJ_TUPLE && ((const CvmTuple *)cvm_as_obj(item))->len == 2) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(item);
        CvmValue v = CVM_UNBOUND;
        if (!cvm_dict_get(dv->dict, t->items[0], &v)) return false;
        return v == t->items[1] || cvm_val_equal_vm(vm, v, t->items[1]);
    }
    (void)vm;
    return false;
}

static bool dv_all_in_view(CvmVM *vm, CvmDictView *a, CvmValue b) {
    uint16_t wk = a->hdr.aux;
    uint32_t n = cvm_dict_nentries(a->dict);
    if (dv_is_view(b)) {
        CvmDictView *bdv = (CvmDictView *)cvm_as_obj(b);
        uint16_t bk = bdv->hdr.aux;
        if (wk == CVM_DICT_VIEW_KEYS && bk == CVM_DICT_VIEW_KEYS) {
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                if (!cvm_dict_entry_at_idx(a->dict, i, &k, &v)) continue;
                CvmValue dummy = CVM_UNBOUND;
                if (!cvm_dict_get(bdv->dict, k, &dummy)) return false;
            }
            return true;
        }
        if (wk == CVM_DICT_VIEW_KEYS) {
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                if (!cvm_dict_entry_at_idx(a->dict, i, &k, &v)) continue;
                if (!dv_contains(NULL, b, k)) return false;
            }
            return true;
        }
        if (bk == CVM_DICT_VIEW_ITEMS) {
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                if (!cvm_dict_entry_at_idx(a->dict, i, &k, &v)) continue;
                CvmValue bv = CVM_UNBOUND;
                if (!cvm_dict_get(bdv->dict, k, &bv)) return false;
                if (!(v == bv || cvm_val_equal_vm(vm, v, bv))) return false;
            }
            return true;
        }
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(a->dict, i, &k, &v)) continue;
            CvmTuple *pair = cvm_tuple_new(vm, 2);
            cvm_incref(k);
            cvm_incref(v);
            pair->items[0] = k;
            pair->items[1] = v;
            CvmValue dummy = CVM_UNBOUND;
            bool ok = cvm_dict_get(bdv->dict, cvm_from_obj(pair), &dummy);
            cvm_decref(vm, cvm_from_obj(pair));
            if (!ok) return false;
        }
        return true;
    }
    const CvmSet *bs = (const CvmSet *)cvm_as_obj(b);
    if (wk == CVM_DICT_VIEW_KEYS) {
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(a->dict, i, &k, &v)) continue;
            if (!cvm_set_contains(bs, k)) return false;
        }
        return true;
    }
    for (uint32_t i = 0; i < n; i++) {
        CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
        if (!cvm_dict_entry_at_idx(a->dict, i, &k, &v)) continue;
        CvmTuple *pair = cvm_tuple_new(vm, 2);
        cvm_incref(k);
        cvm_incref(v);
        pair->items[0] = k;
        pair->items[1] = v;
        bool ok = cvm_set_contains(bs, cvm_from_obj(pair));
        cvm_decref(vm, cvm_from_obj(pair));
        if (!ok) return false;
    }
    return true;
}

static bool dv_set_all_in_view(CvmSet *s, CvmDictView *dv) {
    for (uint32_t i = 0; i < s->cap; i++) {
        if (s->entries[i].state == 1 && !dv_contains(NULL, cvm_from_obj(dv), s->entries[i].key)) return false;
    }
    return true;
}

CvmValue cvm_dictview_richcmp(CvmVM *vm, CvmValue a, CvmValue b, uint8_t cmp_op, bool *handled) {
    *handled = false;
    if (!dv_is_view(a) || !dv_is_setlike(b)) return CVM_NOT_IMPL;
    CvmDictView *adv = (CvmDictView *)cvm_as_obj(a);
    if (adv->hdr.aux == CVM_DICT_VIEW_VALUES) return CVM_NOT_IMPL;
    *handled = true;
    uint32_t len_a = adv->dict->count;
    uint32_t len_b = dv_len(b);
    switch (cmp_op) {
    case CVM_CMP_EQ:
        if (len_a != len_b) return CVM_FALSE;
        return cvm_from_bool(dv_all_in_view(vm, adv, b));
    case CVM_CMP_NEQ:
        if (len_a != len_b) return CVM_TRUE;
        return cvm_from_bool(!dv_all_in_view(vm, adv, b));
    case CVM_CMP_LT:
        if (len_a >= len_b) return CVM_FALSE;
        return cvm_from_bool(dv_all_in_view(vm, adv, b));
    case CVM_CMP_LTE:
        if (len_a > len_b) return CVM_FALSE;
        return cvm_from_bool(dv_all_in_view(vm, adv, b));
    case CVM_CMP_GT:
        if (len_a <= len_b) return CVM_FALSE;
        return cvm_from_bool(dv_is_view(b) ? dv_all_in_view(vm, (CvmDictView *)cvm_as_obj(b), a)
                                           : dv_set_all_in_view((CvmSet *)cvm_as_obj(b), adv));
    case CVM_CMP_GTE:
        if (len_a < len_b) return CVM_FALSE;
        return cvm_from_bool(dv_is_view(b) ? dv_all_in_view(vm, (CvmDictView *)cvm_as_obj(b), a)
                                           : dv_set_all_in_view((CvmSet *)cvm_as_obj(b), adv));
    default:
        *handled = false;
        return CVM_NOT_IMPL;
    }
}

static bool dv_build_set(CvmVM *vm, CvmValue v, CvmSet *dst) {
    if (dv_is_view(v)) {
        CvmDictView *dv = (CvmDictView *)cvm_as_obj(v);
        uint32_t n = cvm_dict_nentries(dv->dict);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, val = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(dv->dict, i, &k, &val)) continue;
            if (dv->hdr.aux == CVM_DICT_VIEW_KEYS) {
                if (!cvm_set_add(vm, dst, k)) return false;
            } else if (dv->hdr.aux == CVM_DICT_VIEW_VALUES) {
                if (!cvm_set_add(vm, dst, val)) return false;
            } else {
                CvmTuple *pair = cvm_tuple_new(vm, 2);
                cvm_incref(k);
                cvm_incref(val);
                pair->items[0] = k;
                pair->items[1] = val;
                bool ok = cvm_set_add(vm, dst, cvm_from_obj(pair));
                cvm_decref(vm, cvm_from_obj(pair));
                if (!ok) return false;
            }
        }
        return true;
    }
    if (cvm_is_obj(v) && (cvm_as_obj(v)->kind == CVM_OBJ_SET || cvm_as_obj(v)->kind == CVM_OBJ_FROZENSET)) {
        const CvmSet *s = (const CvmSet *)cvm_as_obj(v);
        for (uint32_t i = 0; i < s->cap; i++) {
            if (s->entries[i].state == 1 && !cvm_set_add(vm, dst, s->entries[i].key)) return false;
        }
        return true;
    }
    CvmValue it = cvm_get_iter(vm, v);
    if (it == CVM_UNBOUND) return false;
    for (;;) {
        bool exhausted = false;
        CvmValue item = cvm_iter_next(vm, it, &exhausted);
        if (exhausted) break;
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

static bool dv_materialize(CvmVM *vm, CvmValue v, CvmSet **out, bool *owned) {
    if (dv_is_view(v)) {
        CvmSet *tmp = cvm_set_new(vm, ((const CvmDictView *)cvm_as_obj(v))->dict->count, false);
        if (!dv_build_set(vm, v, tmp)) {
            cvm_decref(vm, cvm_from_obj(tmp));
            return false;
        }
        *out = tmp;
        *owned = true;
        return true;
    }
    if (cvm_is_obj(v) && (cvm_as_obj(v)->kind == CVM_OBJ_SET || cvm_as_obj(v)->kind == CVM_OBJ_FROZENSET)) {
        *out = (CvmSet *)cvm_as_obj(v);
        *owned = false;
        return true;
    }
    CvmSet *tmp = cvm_set_new(vm, 8, false);
    if (!dv_build_set(vm, v, tmp)) {
        cvm_decref(vm, cvm_from_obj(tmp));
        return false;
    }
    *out = tmp;
    *owned = true;
    return true;
}

static bool dv_left_handled(CvmValue a) {
    if (!dv_is_view(a)) return false;
    uint16_t w = ((const CvmDictView *)cvm_as_obj(a))->hdr.aux;
    return w == CVM_DICT_VIEW_KEYS || w == CVM_DICT_VIEW_ITEMS;
}

CvmValue cvm_dictview_binop(CvmVM *vm, CvmValue a, CvmValue b, uint8_t op, bool *handled) {
    *handled = false;
    bool a_view = dv_is_view(a);
    bool b_view = dv_is_view(b);
    bool a_set = cvm_is_obj(a) && (cvm_as_obj(a)->kind == CVM_OBJ_SET || cvm_as_obj(a)->kind == CVM_OBJ_FROZENSET);
    if (a_view && dv_left_handled(a)) {
        /* left keys/items view takes priority */
    } else if (b_view && dv_left_handled(b)) {
        if (!dv_left_handled(b)) return CVM_NOT_IMPL;
        (void)a_set;
        if (op == CVM_DICTVIEW_OP_OR) {
            CvmSet *other = NULL;
            bool owned = false;
            if (!dv_materialize(vm, a, &other, &owned)) return CVM_UNBOUND;
            *handled = true;
            CvmSet *res = cvm_set_new(vm, other->count + ((const CvmDictView *)cvm_as_obj(b))->dict->count, false);
            bool ok = dv_build_set(vm, a, res);
            if (ok && dv_is_view(b)) {
                CvmDictView *bdv2 = (CvmDictView *)cvm_as_obj(b);
                if (bdv2->hdr.aux == CVM_DICT_VIEW_ITEMS) {
                    uint32_t nn = cvm_dict_nentries(bdv2->dict);
                    for (uint32_t i = 0; i < nn && ok; i++) {
                        CvmValue k = CVM_UNBOUND, val = CVM_UNBOUND;
                        if (!cvm_dict_entry_at_idx(bdv2->dict, i, &k, &val)) continue;
                        if (dict_key_unhashable(val)) {
                            cvm_set_exception(vm, "TypeError", "unhashable type");
                            ok = false;
                        }
                    }
                }
            }
            ok = ok && dv_build_set(vm, b, res);
            if (owned) cvm_decref(vm, cvm_from_obj(other));
            if (!ok) {
                cvm_decref(vm, cvm_from_obj(res));
                return CVM_UNBOUND;
            }
            return cvm_from_obj(res);
        }
        if (op == CVM_DICTVIEW_OP_AND) {
            CvmSet *other = NULL;
            bool owned = false;
            if (!dv_materialize(vm, a, &other, &owned)) return CVM_UNBOUND;
            *handled = true;
            CvmSet *res = cvm_set_new(vm, other->count, false);
            CvmDictView *bdv = (CvmDictView *)cvm_as_obj(b);
            uint32_t n = cvm_dict_nentries(bdv->dict);
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k = CVM_UNBOUND, val = CVM_UNBOUND;
                if (!cvm_dict_entry_at_idx(bdv->dict, i, &k, &val)) continue;
                CvmValue elem;
                CvmTuple *pair = NULL;
                if (bdv->hdr.aux == CVM_DICT_VIEW_KEYS) {
                    elem = k;
                } else {
                    if (dict_key_unhashable(val)) {
                        cvm_set_exception(vm, "TypeError", "unhashable type");
                        if (owned) cvm_decref(vm, cvm_from_obj(other));
                        cvm_decref(vm, cvm_from_obj(res));
                        return CVM_UNBOUND;
                    }
                    pair = cvm_tuple_new(vm, 2);
                    cvm_incref(k);
                    cvm_incref(val);
                    pair->items[0] = k;
                    pair->items[1] = val;
                    elem = cvm_from_obj(pair);
                }
                if (cvm_set_contains(other, elem)) cvm_set_add(vm, res, elem);
                if (pair) cvm_decref(vm, cvm_from_obj(pair));
                if (vm->exc_pending) {
                    if (owned) cvm_decref(vm, cvm_from_obj(other));
                    cvm_decref(vm, cvm_from_obj(res));
                    return CVM_UNBOUND;
                }
            }
            if (owned) cvm_decref(vm, cvm_from_obj(other));
            return cvm_from_obj(res);
        }
        if (op == CVM_DICTVIEW_OP_SUB || op == CVM_DICTVIEW_OP_XOR) {
            if (b_view) {
                CvmDictView *bdv0 = (CvmDictView *)cvm_as_obj(b);
                if (bdv0->hdr.aux == CVM_DICT_VIEW_ITEMS) {
                    uint32_t n0 = cvm_dict_nentries(bdv0->dict);
                    for (uint32_t i = 0; i < n0; i++) {
                        CvmValue k0 = CVM_UNBOUND, v0 = CVM_UNBOUND;
                        if (!cvm_dict_entry_at_idx(bdv0->dict, i, &k0, &v0)) continue;
                        if (dict_key_unhashable(v0)) {
                            cvm_set_exception(vm, "TypeError", "unhashable type");
                            return CVM_UNBOUND;
                        }
                    }
                }
            }
            CvmSet *other = NULL;
            bool owned = false;
            if (!dv_materialize(vm, a, &other, &owned)) return CVM_UNBOUND;
            *handled = true;
            CvmSet *res = cvm_set_new(vm, other->count, false);
            CvmDictView *bdv = (CvmDictView *)cvm_as_obj(b);
            uint32_t n = cvm_dict_nentries(bdv->dict);
            if (op == CVM_DICTVIEW_OP_SUB) {
                for (uint32_t i = 0; i < other->cap; i++) {
                    if (other->entries[i].state != 1) continue;
                    if (!dv_contains(NULL, b, other->entries[i].key)) cvm_set_add(vm, res, other->entries[i].key);
                }
            } else {
                for (uint32_t i = 0; i < other->cap; i++) {
                    if (other->entries[i].state == 1 && !dv_contains(NULL, b, other->entries[i].key)) {
                        cvm_set_add(vm, res, other->entries[i].key);
                    }
                }
                for (uint32_t i = 0; i < n; i++) {
                    CvmValue k = CVM_UNBOUND, val = CVM_UNBOUND;
                    if (!cvm_dict_entry_at_idx(bdv->dict, i, &k, &val)) continue;
                    CvmValue elem;
                    CvmTuple *pair = NULL;
                    if (bdv->hdr.aux == CVM_DICT_VIEW_KEYS) {
                        elem = k;
                    } else {
                        pair = cvm_tuple_new(vm, 2);
                        cvm_incref(k);
                        cvm_incref(val);
                        pair->items[0] = k;
                        pair->items[1] = val;
                        elem = cvm_from_obj(pair);
                    }
                    if (!cvm_set_contains(other, elem)) cvm_set_add(vm, res, elem);
                    if (pair) cvm_decref(vm, cvm_from_obj(pair));
                    if (vm->exc_pending) {
                        if (owned) cvm_decref(vm, cvm_from_obj(other));
                        cvm_decref(vm, cvm_from_obj(res));
                        return CVM_UNBOUND;
                    }
                }
            }
            if (owned) cvm_decref(vm, cvm_from_obj(other));
            return cvm_from_obj(res);
        }
        return CVM_NOT_IMPL;
    } else {
        return CVM_NOT_IMPL;
    }
    *handled = true;
    CvmDictView *adv = (CvmDictView *)cvm_as_obj(a);
    bool frozen = false;
    if (op == CVM_DICTVIEW_OP_OR) {
        CvmSet *other = NULL;
        bool owned = false;
        if (!dv_materialize(vm, b, &other, &owned)) return CVM_UNBOUND;
        CvmSet *res = cvm_set_new(vm, adv->dict->count + other->count, frozen);
        bool ok = true;
        {
            uint32_t n = cvm_dict_nentries(adv->dict);
            for (uint32_t i = 0; i < n && ok; i++) {
                CvmValue k = CVM_UNBOUND, val = CVM_UNBOUND;
                if (!cvm_dict_entry_at_idx(adv->dict, i, &k, &val)) continue;
                if (adv->hdr.aux == CVM_DICT_VIEW_KEYS) {
                    ok = cvm_set_add(vm, res, k);
                } else {
                    if (dict_key_unhashable(val)) {
                        cvm_set_exception(vm, "TypeError", "unhashable type");
                        ok = false;
                        break;
                    }
                    CvmTuple *pair = cvm_tuple_new(vm, 2);
                    cvm_incref(k);
                    cvm_incref(val);
                    pair->items[0] = k;
                    pair->items[1] = val;
                    ok = cvm_set_add(vm, res, cvm_from_obj(pair));
                    cvm_decref(vm, cvm_from_obj(pair));
                }
            }
        }
        ok = ok && dv_build_set(vm, b, res);
        if (owned) cvm_decref(vm, cvm_from_obj(other));
        if (!ok) {
            cvm_decref(vm, cvm_from_obj(res));
            return CVM_UNBOUND;
        }
        return cvm_from_obj(res);
    }
    if (op == CVM_DICTVIEW_OP_AND) {
        CvmSet *other = NULL;
        bool owned = false;
        if (!dv_materialize(vm, b, &other, &owned)) return CVM_UNBOUND;
        CvmSet *res = cvm_set_new(vm, adv->dict->count, frozen);
        uint32_t n = cvm_dict_nentries(adv->dict);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, val = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(adv->dict, i, &k, &val)) continue;
            CvmValue elem;
            CvmTuple *pair = NULL;
            if (adv->hdr.aux == CVM_DICT_VIEW_KEYS) {
                elem = k;
            } else {
                if (dict_key_unhashable(val)) {
                    cvm_set_exception(vm, "TypeError", "unhashable type");
                    if (owned) cvm_decref(vm, cvm_from_obj(other));
                    cvm_decref(vm, cvm_from_obj(res));
                    return CVM_UNBOUND;
                }
                pair = cvm_tuple_new(vm, 2);
                cvm_incref(k);
                cvm_incref(val);
                pair->items[0] = k;
                pair->items[1] = val;
                elem = cvm_from_obj(pair);
            }
            if (cvm_set_contains(other, elem)) cvm_set_add(vm, res, elem);
            if (pair) cvm_decref(vm, cvm_from_obj(pair));
            if (vm->exc_pending) {
                if (owned) cvm_decref(vm, cvm_from_obj(other));
                cvm_decref(vm, cvm_from_obj(res));
                return CVM_UNBOUND;
            }
        }
        if (owned) cvm_decref(vm, cvm_from_obj(other));
        return cvm_from_obj(res);
    }
    if (op == CVM_DICTVIEW_OP_SUB) {
        CvmSet *other = NULL;
        bool owned = false;
        if (!dv_materialize(vm, b, &other, &owned)) return CVM_UNBOUND;
        CvmSet *res = cvm_set_new(vm, adv->dict->count, frozen);
        uint32_t n = cvm_dict_nentries(adv->dict);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, val = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(adv->dict, i, &k, &val)) continue;
            CvmValue elem;
            CvmTuple *pair = NULL;
            if (adv->hdr.aux == CVM_DICT_VIEW_KEYS) {
                elem = k;
            } else {
                if (dict_key_unhashable(val)) {
                    cvm_set_exception(vm, "TypeError", "unhashable type");
                    if (owned) cvm_decref(vm, cvm_from_obj(other));
                    cvm_decref(vm, cvm_from_obj(res));
                    return CVM_UNBOUND;
                }
                pair = cvm_tuple_new(vm, 2);
                cvm_incref(k);
                cvm_incref(val);
                pair->items[0] = k;
                pair->items[1] = val;
                elem = cvm_from_obj(pair);
            }
            if (!cvm_set_contains(other, elem)) cvm_set_add(vm, res, elem);
            if (pair) cvm_decref(vm, cvm_from_obj(pair));
            if (vm->exc_pending) {
                if (owned) cvm_decref(vm, cvm_from_obj(other));
                cvm_decref(vm, cvm_from_obj(res));
                return CVM_UNBOUND;
            }
        }
        if (owned) cvm_decref(vm, cvm_from_obj(other));
        return cvm_from_obj(res);
    }
    CvmSet *other = NULL;
    bool owned = false;
    if (!dv_materialize(vm, b, &other, &owned)) return CVM_UNBOUND;
    CvmSet *res = cvm_set_new(vm, adv->dict->count + other->count, frozen);
    {
        uint32_t n = cvm_dict_nentries(adv->dict);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, val = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(adv->dict, i, &k, &val)) continue;
            CvmValue elem;
            CvmTuple *pair = NULL;
            if (adv->hdr.aux == CVM_DICT_VIEW_KEYS) {
                elem = k;
            } else {
                if (dict_key_unhashable(val)) {
                    cvm_set_exception(vm, "TypeError", "unhashable type");
                    if (owned) cvm_decref(vm, cvm_from_obj(other));
                    cvm_decref(vm, cvm_from_obj(res));
                    return CVM_UNBOUND;
                }
                pair = cvm_tuple_new(vm, 2);
                cvm_incref(k);
                cvm_incref(val);
                pair->items[0] = k;
                pair->items[1] = val;
                elem = cvm_from_obj(pair);
            }
            if (!cvm_set_contains(other, elem)) cvm_set_add(vm, res, elem);
            if (pair) cvm_decref(vm, cvm_from_obj(pair));
            if (vm->exc_pending) {
                if (owned) cvm_decref(vm, cvm_from_obj(other));
                cvm_decref(vm, cvm_from_obj(res));
                return CVM_UNBOUND;
            }
        }
    }
    for (uint32_t i = 0; i < other->cap; i++) {
        if (other->entries[i].state == 1 && !dv_contains(NULL, a, other->entries[i].key)) {
            cvm_set_add(vm, res, other->entries[i].key);
        }
    }
    if (owned) cvm_decref(vm, cvm_from_obj(other));
    if (vm->exc_pending) {
        cvm_decref(vm, cvm_from_obj(res));
        return CVM_UNBOUND;
    }
    return cvm_from_obj(res);
}

static CvmValue dv_expect_self(CvmVM *vm, const CvmValue *args, uint32_t argc) {
    if (argc < 1 || !dv_is_view(args[0])) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a dict view object");
        return CVM_UNBOUND;
    }
    return args[0];
}

static CvmValue dv_m_binop(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs, uint8_t op, const char *dunder) {
    (void)kwargs;
    if (dv_expect_self(vm, args, argc) == CVM_UNBOUND) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "takes 1 argument");
        return CVM_UNBOUND;
    }
    bool handled = false;
    CvmValue r = cvm_dictview_binop(vm, args[0], args[1], op, &handled);
    if (!handled) {
        if (r == CVM_UNBOUND) return CVM_UNBOUND;
        return CVM_NOT_IMPL;
    }
    (void)dunder;
    return r;
}

static CvmValue dv_m_or(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { return dv_m_binop(vm, args, argc, kw, CVM_DICTVIEW_OP_OR, "__or__"); }
static CvmValue dv_m_ror(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (dv_expect_self(vm, args, argc) == CVM_UNBOUND) return CVM_UNBOUND;
    if (argc != 2) { cvm_set_exception(vm, "TypeError", "takes 1 argument"); return CVM_UNBOUND; }
    bool handled = false;
    CvmValue r = cvm_dictview_binop(vm, args[1], args[0], CVM_DICTVIEW_OP_OR, &handled);
    if (!handled) return (r == CVM_UNBOUND) ? CVM_UNBOUND : CVM_NOT_IMPL;
    return r;
}
static CvmValue dv_m_and(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { return dv_m_binop(vm, args, argc, kw, CVM_DICTVIEW_OP_AND, "__and__"); }
static CvmValue dv_m_rand(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (dv_expect_self(vm, args, argc) == CVM_UNBOUND) return CVM_UNBOUND;
    if (argc != 2) { cvm_set_exception(vm, "TypeError", "takes 1 argument"); return CVM_UNBOUND; }
    bool handled = false;
    CvmValue r = cvm_dictview_binop(vm, args[1], args[0], CVM_DICTVIEW_OP_AND, &handled);
    if (!handled) return (r == CVM_UNBOUND) ? CVM_UNBOUND : CVM_NOT_IMPL;
    return r;
}
static CvmValue dv_m_sub(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { return dv_m_binop(vm, args, argc, kw, CVM_DICTVIEW_OP_SUB, "__sub__"); }
static CvmValue dv_m_rsub(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (dv_expect_self(vm, args, argc) == CVM_UNBOUND) return CVM_UNBOUND;
    if (argc != 2) { cvm_set_exception(vm, "TypeError", "takes 1 argument"); return CVM_UNBOUND; }
    bool handled = false;
    CvmValue r = cvm_dictview_binop(vm, args[1], args[0], CVM_DICTVIEW_OP_SUB, &handled);
    if (!handled) return (r == CVM_UNBOUND) ? CVM_UNBOUND : CVM_NOT_IMPL;
    return r;
}
static CvmValue dv_m_xor(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { return dv_m_binop(vm, args, argc, kw, CVM_DICTVIEW_OP_XOR, "__xor__"); }
static CvmValue dv_m_rxor(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (dv_expect_self(vm, args, argc) == CVM_UNBOUND) return CVM_UNBOUND;
    if (argc != 2) { cvm_set_exception(vm, "TypeError", "takes 1 argument"); return CVM_UNBOUND; }
    bool handled = false;
    CvmValue r = cvm_dictview_binop(vm, args[1], args[0], CVM_DICTVIEW_OP_XOR, &handled);
    if (!handled) return (r == CVM_UNBOUND) ? CVM_UNBOUND : CVM_NOT_IMPL;
    return r;
}

static CvmValue dv_m_isdisjoint(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (dv_expect_self(vm, args, argc) == CVM_UNBOUND) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "isdisjoint() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmDictView *dv = (CvmDictView *)cvm_as_obj(args[0]);
    CvmValue other = args[1];
    if (dv->dict->count == 0) {
        CvmSet *tmp = cvm_set_new(vm, 0, false);
        if (!dv_build_set(vm, other, tmp)) {
            cvm_decref(vm, cvm_from_obj(tmp));
            return CVM_UNBOUND;
        }
        cvm_decref(vm, cvm_from_obj(tmp));
        return CVM_TRUE;
    }
    if (cvm_is_obj(other) && (cvm_as_obj(other)->kind == CVM_OBJ_SET || cvm_as_obj(other)->kind == CVM_OBJ_FROZENSET)) {
        const CvmSet *os = (const CvmSet *)cvm_as_obj(other);
        if (os->count == 0) return CVM_TRUE;
        if (dv->hdr.aux == CVM_DICT_VIEW_KEYS && dv->dict->count <= os->count) {
            uint32_t n = cvm_dict_nentries(dv->dict);
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                if (!cvm_dict_entry_at_idx(dv->dict, i, &k, &v)) continue;
                if (cvm_set_contains(os, k)) return CVM_FALSE;
            }
            return CVM_TRUE;
        }
        for (uint32_t i = 0; i < os->cap; i++) {
            if (os->entries[i].state == 1 && dv_contains(vm, args[0], os->entries[i].key)) return CVM_FALSE;
        }
        return CVM_TRUE;
    }
    if (dv_is_view(other)) {
        CvmDictView *odv = (CvmDictView *)cvm_as_obj(other);
        if (odv->dict->count == 0) return CVM_TRUE;
        if (dv->hdr.aux == CVM_DICT_VIEW_KEYS && odv->hdr.aux == CVM_DICT_VIEW_KEYS) {
            CvmDict *da = dv->dict, *db = odv->dict;
            if (da->count > db->count) { CvmDict *t = da; da = db; db = t; }
            uint32_t n = cvm_dict_nentries(da);
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
                if (!cvm_dict_entry_at_idx(da, i, &k, &v)) continue;
                CvmValue dummy = CVM_UNBOUND;
                if (cvm_dict_get(db, k, &dummy)) return CVM_FALSE;
            }
            return CVM_TRUE;
        }
    }
    CvmValue it = cvm_get_iter(vm, other);
    if (it == CVM_UNBOUND) return CVM_UNBOUND;
    for (;;) {
        bool exhausted = false;
        CvmValue item = cvm_iter_next(vm, it, &exhausted);
        if (exhausted) break;
        if (item == CVM_UNBOUND) {
            cvm_decref(vm, it);
            return CVM_UNBOUND;
        }
        bool found = dv_contains(vm, args[0], item);
        cvm_decref(vm, item);
        if (found) {
            cvm_decref(vm, it);
            return CVM_FALSE;
        }
    }
    cvm_decref(vm, it);
    return CVM_TRUE;
}

static CvmValue dv_m_cmp(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw, uint8_t cmp_op) {
    (void)kw;
    if (dv_expect_self(vm, args, argc) == CVM_UNBOUND) return CVM_UNBOUND;
    if (argc != 2) return CVM_NOT_IMPL;
    bool handled = false;
    CvmValue r = cvm_dictview_richcmp(vm, args[0], args[1], cmp_op, &handled);
    if (!handled) return CVM_NOT_IMPL;
    return r;
}

static CvmValue dv_m_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { return dv_m_cmp(vm, args, argc, kw, CVM_CMP_EQ); }
static CvmValue dv_m_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { return dv_m_cmp(vm, args, argc, kw, CVM_CMP_NEQ); }
static CvmValue dv_m_lt(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { return dv_m_cmp(vm, args, argc, kw, CVM_CMP_LT); }
static CvmValue dv_m_le(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { return dv_m_cmp(vm, args, argc, kw, CVM_CMP_LTE); }
static CvmValue dv_m_gt(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { return dv_m_cmp(vm, args, argc, kw, CVM_CMP_GT); }
static CvmValue dv_m_ge(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { return dv_m_cmp(vm, args, argc, kw, CVM_CMP_GTE); }

static CvmValue dv_m_contains(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (dv_expect_self(vm, args, argc) == CVM_UNBOUND) return CVM_UNBOUND;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "__contains__() takes 1 argument");
        return CVM_UNBOUND;
    }
    return cvm_from_bool(dv_contains(vm, args[0], args[1]));
}

static CvmValue dv_m_len(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (dv_expect_self(vm, args, argc) == CVM_UNBOUND) return CVM_UNBOUND;
    return cvm_from_smi((int64_t)((const CvmDictView *)cvm_as_obj(args[0]))->dict->count);
}

static CvmValue dv_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (dv_expect_self(vm, args, argc) == CVM_UNBOUND) return CVM_UNBOUND;
    return cvm_val_to_repr(vm, args[0]);
}

static CvmValue dv_m_mapping(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (dv_expect_self(vm, args, argc) == CVM_UNBOUND) return CVM_UNBOUND;
    CvmDictView *dv = (CvmDictView *)cvm_as_obj(args[0]);
    cvm_incref(cvm_from_obj(dv->dict));
    return cvm_from_obj(dv->dict);
}

static CvmValue dv_m_reversed(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (dv_expect_self(vm, args, argc) == CVM_UNBOUND) return CVM_UNBOUND;
    return cvm_dictview_reversed(vm, args[0]);
}

static CvmValue dv_m_iter(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (dv_expect_self(vm, args, argc) == CVM_UNBOUND) return CVM_UNBOUND;
    return cvm_get_iter(vm, args[0]);
}

static void reg_dictview_method(CvmVM *vm, CvmType *t, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, nv, t);
    cvm_dict_set(vm, t->dict, nv, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, nv);
}

static void reg_dictview_common(CvmVM *vm, CvmType *t, bool setops) {
    if (setops) reg_dictview_method(vm, t, "isdisjoint", dv_m_isdisjoint);
    if (setops) {
        reg_dictview_method(vm, t, "__or__", dv_m_or);
        reg_dictview_method(vm, t, "__ror__", dv_m_ror);
        reg_dictview_method(vm, t, "__and__", dv_m_and);
        reg_dictview_method(vm, t, "__rand__", dv_m_rand);
        reg_dictview_method(vm, t, "__sub__", dv_m_sub);
        reg_dictview_method(vm, t, "__rsub__", dv_m_rsub);
        reg_dictview_method(vm, t, "__xor__", dv_m_xor);
        reg_dictview_method(vm, t, "__rxor__", dv_m_rxor);
        reg_dictview_method(vm, t, "__eq__", dv_m_eq);
        reg_dictview_method(vm, t, "__ne__", dv_m_ne);
        reg_dictview_method(vm, t, "__lt__", dv_m_lt);
        reg_dictview_method(vm, t, "__le__", dv_m_le);
        reg_dictview_method(vm, t, "__gt__", dv_m_gt);
        reg_dictview_method(vm, t, "__ge__", dv_m_ge);
    }
    reg_dictview_method(vm, t, "__contains__", dv_m_contains);
    reg_dictview_method(vm, t, "__len__", dv_m_len);
    reg_dictview_method(vm, t, "__iter__", dv_m_iter);
    reg_dictview_method(vm, t, "__reversed__", dv_m_reversed);
    reg_dictview_method(vm, t, "__repr__", dv_m_repr);
    if (setops) {
        CvmValue kh = cvm_string_new(vm, "__hash__", 8);
        cvm_dict_set(vm, t->dict, kh, CVM_NONE);
        cvm_decref(vm, kh);
        cvm_type_modified(vm, t);
    }
    {
        CvmValue km = cvm_string_new(vm, "mapping", 7);
        CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, dv_m_mapping, km);
        CvmProperty *pr = cvm_property_new(vm, cvm_from_obj(bf), CVM_NONE, CVM_NONE, CVM_NONE);
        pr->owner = cvm_from_obj(t);
        cvm_incref(pr->owner);
        cvm_dict_set(vm, t->dict, km, cvm_from_obj(pr));
        cvm_decref(vm, cvm_from_obj(pr));
        cvm_decref(vm, cvm_from_obj(bf));
        cvm_decref(vm, km);
    }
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
    reg_dict_method(vm, "popitem", dict_m_popitem);
    reg_dict_method(vm, "__or__", dict_m_or);
    reg_dict_method(vm, "__ror__", dict_m_ror);
    reg_dict_method(vm, "__ior__", dict_m_ior);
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

    reg_dictview_common(vm, vm->type_dict_keys, true);
    reg_dictview_common(vm, vm->type_dict_values, false);
    reg_dictview_common(vm, vm->type_dict_items, true);
}
