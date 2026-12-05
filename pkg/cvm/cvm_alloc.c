//go:build cvm && cgo

#define _GNU_SOURCE
#include "cvm_val.h"

#include <stdlib.h>
#include <sys/mman.h>

static const size_t kSlabSizes[CVM_SLAB_NUM_CLASSES] = {
    16, 32, 48, 64, 80, 96, 128, 160, 192, 256,
};

static const size_t kSlabChunkBytes = 65536;

static uint8_t slab_class_for_size(size_t bytes) {
    if (bytes <= 16)  return 0;
    if (bytes <= 32)  return 1;
    if (bytes <= 48)  return 2;
    if (bytes <= 64)  return 3;
    if (bytes <= 80)  return 4;
    if (bytes <= 96)  return 5;
    if (bytes <= 128) return 6;
    if (bytes <= 160) return 7;
    if (bytes <= 192) return 8;
    if (bytes <= 256) return 9;
    return CVM_CLS_MALLOC;
}

void cvm_slab_init(CvmSlabAlloc *a) {
    memset(a, 0, sizeof(*a));
}

void cvm_slab_destroy(CvmSlabAlloc *a) {
    CvmSlabChunk *c = a->chunks;
    while (c != NULL) {
        CvmSlabChunk *next = c->next;
        munmap(c, c->bytes);
        c = next;
    }
    a->chunks = NULL;
    for (int i = 0; i < CVM_SLAB_NUM_CLASSES; i++) {
        a->freelist[i] = NULL;
    }
}

CVM_COLD_HELPER void *cvm_slab_refill_cls(CvmSlabAlloc *a, uint8_t cls) {
    size_t slot_size = kSlabSizes[cls];
    void *mem = mmap(NULL, kSlabChunkBytes, PROT_READ | PROT_WRITE,
                     MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    if (mem == MAP_FAILED) {
        abort();
    }

    CvmSlabChunk *chunk = (CvmSlabChunk *)mem;
    chunk->next = a->chunks;
    chunk->bytes = kSlabChunkBytes;
    a->chunks = chunk;

    size_t offset = (sizeof(CvmSlabChunk) + 15U) & ~15U;
    uint8_t *base = (uint8_t *)mem + offset;
    size_t avail = kSlabChunkBytes - offset;
    size_t count = avail / slot_size;

    void *head = a->freelist[cls];
    for (size_t i = count - 1; i >= 1; i--) {
        void *slot = base + i * slot_size;
        *(void **)slot = head;
        head = slot;
    }
    a->freelist[cls] = head;
    a->live_objects++;
    a->live_bytes += slot_size;
    return base;
}

void *cvm_raw_alloc(CvmSlabAlloc *a, size_t total_bytes, uint8_t *out_cls) {
    uint8_t cls = slab_class_for_size(total_bytes);
    *out_cls = cls;
    if (CVM_LIKELY(cls < CVM_SLAB_NUM_CLASSES)) {
        void *p = a->freelist[cls];
        if (CVM_LIKELY(p != NULL)) {
            a->freelist[cls] = *(void **)p;
            a->live_objects++;
            a->live_bytes += kSlabSizes[cls];
            return p;
        }
        return cvm_slab_refill_cls(a, cls);
    }
    void *p = malloc(total_bytes);
    if (p == NULL) {
        abort();
    }
    a->live_objects++;
    a->live_bytes += total_bytes;
    return p;
}

void cvm_raw_free(CvmSlabAlloc *a, void *ptr, uint8_t cls, size_t total_bytes) {
    if (CVM_LIKELY(cls < CVM_SLAB_NUM_CLASSES)) {
        *(void **)ptr = a->freelist[cls];
        a->freelist[cls] = ptr;
        a->live_objects--;
        a->live_bytes -= kSlabSizes[cls];
        return;
    }
    a->live_objects--;
    a->live_bytes -= total_bytes;
    free(ptr);
}

static size_t cvm_obj_total_bytes(const CvmObjHeader *h) {
    size_t gc_pad = cvm_kind_is_gc(h->kind) ? sizeof(CvmGCHead) : 0;
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_INT64:    return sizeof(CvmInt64);
    case CVM_OBJ_FLOAT:    return sizeof(CvmFloat);
    case CVM_OBJ_STRING:   return sizeof(CvmString) + (size_t)((const CvmString *)h)->len + 1U;
    case CVM_OBJ_CODE:     return sizeof(CvmCodeObject);
    case CVM_OBJ_GO_PROXY: return sizeof(CvmGoProxy);
    case CVM_OBJ_TUPLE:    return gc_pad + sizeof(CvmTuple) + (size_t)h->aux * sizeof(CvmValue);
    case CVM_OBJ_LIST:     return gc_pad + sizeof(CvmList);
    case CVM_OBJ_DICT:     return gc_pad + sizeof(CvmDict);
    case CVM_OBJ_FUNC:     return gc_pad + sizeof(CvmFunc);
    default:               return gc_pad + sizeof(CvmObjHeader);
    }
}

CVM_COLD_HELPER void cvm_dealloc_slow(CvmVM *vm, CvmObjHeader *h) {
    if ((h->flags & CVM_FLAG_GC_TRACKED) != 0) {
        cvm_gc_untrack(vm, h);
    }

    size_t total_bytes = cvm_obj_total_bytes(h);
    uint8_t cls = cvm_hdr_size_cls(h);
    void *raw_ptr = cvm_kind_is_gc(h->kind) ? (void *)cvm_obj_to_gc(h) : (void *)h;

    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_INT64:
    case CVM_OBJ_FLOAT:
    case CVM_OBJ_STRING:
        break;
    case CVM_OBJ_CODE:
        cvm_code_dealloc(vm, (CvmCodeObject *)h);
        break;
    case CVM_OBJ_GO_PROXY:
        cvm_push_dead_go_handle(vm, ((CvmGoProxy *)h)->handle_id);
        break;
    case CVM_OBJ_TUPLE: {
        CvmTuple *t = (CvmTuple *)h;
        uint16_t n = h->aux;
        for (uint16_t i = 0; i < n; i++) {
            cvm_decref(vm, t->items[i]);
        }
        break;
    }
    case CVM_OBJ_LIST: {
        CvmList *lst = (CvmList *)h;
        for (uint32_t i = 0; i < lst->len; i++) {
            cvm_decref(vm, lst->items[i]);
        }
        free(lst->items);
        lst->items = NULL;
        lst->len = 0;
        lst->cap = 0;
        break;
    }
    case CVM_OBJ_DICT: {
        CvmDict *d = (CvmDict *)h;
        for (uint32_t i = 0; i < d->cap; i++) {
            if (d->entries[i].state == 1) {
                cvm_decref(vm, d->entries[i].key);
                cvm_decref(vm, d->entries[i].val);
            }
        }
        free(d->entries);
        d->entries = NULL;
        d->count = 0;
        d->cap = 0;
        break;
    }
    case CVM_OBJ_FUNC: {
        CvmFunc *fn = (CvmFunc *)h;
        if (fn->code != NULL) {
            cvm_decref(vm, cvm_from_obj(fn->code));
        }
        if (fn->globals != NULL) {
            cvm_decref(vm, cvm_from_obj(fn->globals));
        }
        cvm_decref(vm, fn->name);
        break;
    }
    default:
        break;
    }

    cvm_raw_free(&vm->alloc, raw_ptr, cls, total_bytes);
}

/* --- Constructors & Core Object Operations --- */

static uint32_t fnv1a_bytes(const char *s, uint32_t len) {
    uint32_t h = 2166136261U;
    for (uint32_t i = 0; i < len; i++) {
        h ^= (uint8_t)s[i];
        h *= 16777619U;
    }
    return h;
}

static bool is_ascii_bytes(const char *s, uint32_t len) {
    for (uint32_t i = 0; i < len; i++) {
        if (((uint8_t)s[i] & 0x80U) != 0) {
            return false;
        }
    }
    return true;
}

CvmValue cvm_int_from_i64(CvmVM *vm, int64_t n) {
    if (CVM_LIKELY(cvm_smi_fits(n))) {
        return cvm_from_smi(n);
    }
    uint8_t cls = 0;
    CvmInt64 *obj = (CvmInt64 *)cvm_raw_alloc(&vm->alloc, sizeof(CvmInt64), &cls);
    cvm_hdr_init(&obj->hdr, CVM_OBJ_INT64, 0, cls, 0);
    obj->val = n;
    return cvm_from_obj(obj);
}

bool cvm_val_as_i64(CvmValue v, int64_t *out) {
    if (cvm_is_smi(v)) {
        *out = cvm_as_smi(v);
        return true;
    }
    if (v == CVM_FALSE) {
        *out = 0;
        return true;
    }
    if (v == CVM_TRUE) {
        *out = 1;
        return true;
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INT64) {
        *out = ((const CvmInt64 *)cvm_as_obj(v))->val;
        return true;
    }
    return false;
}

CvmValue cvm_float_new(CvmVM *vm, double d) {
    uint8_t cls = 0;
    CvmFloat *obj = (CvmFloat *)cvm_raw_alloc(&vm->alloc, sizeof(CvmFloat), &cls);
    cvm_hdr_init(&obj->hdr, CVM_OBJ_FLOAT, 0, cls, 0);
    obj->val = d;
    return cvm_from_obj(obj);
}

CvmValue cvm_string_new(CvmVM *vm, const char *s, uint32_t len) {
    if (len <= 6 && is_ascii_bytes(s, len)) {
        return cvm_from_sstr(s, (uint8_t)len);
    }
    size_t total = sizeof(CvmString) + (size_t)len + 1U;
    uint8_t cls = 0;
    CvmString *ps = (CvmString *)cvm_raw_alloc(&vm->alloc, total, &cls);
    cvm_hdr_init(&ps->hdr, CVM_OBJ_STRING, 0, cls, 0);
    ps->hash = fnv1a_bytes(s, len);
    ps->len = len;
    if (len > 0) {
        memcpy(ps->data, s, len);
    }
    ps->data[len] = '\0';
    return cvm_from_obj(ps);
}

static bool extract_str_view(CvmValue v, char tmp[7], const char **out_ptr, uint32_t *out_len) {
    if (cvm_is_sstr(v)) {
        cvm_sstr_bytes(v, tmp);
        *out_ptr = tmp;
        *out_len = cvm_sstr_len(v);
        return true;
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_STRING) {
        const CvmString *ps = (const CvmString *)cvm_as_obj(v);
        *out_ptr = ps->data;
        *out_len = ps->len;
        return true;
    }
    return false;
}

CvmValue cvm_string_concat(CvmVM *vm, CvmValue a, CvmValue b) {
    char ta[7], tb[7];
    const char *pa = NULL, *pb = NULL;
    uint32_t la = 0, lb = 0;
    if (!extract_str_view(a, ta, &pa, &la) || !extract_str_view(b, tb, &pb, &lb)) {
        cvm_set_exception(vm, "TypeError", "can only concatenate str to str");
        return CVM_UNBOUND;
    }
    uint32_t total = la + lb;
    if (total <= 6) {
        char buf[7];
        if (la > 0) memcpy(buf, pa, la);
        if (lb > 0) memcpy(buf + la, pb, lb);
        if (is_ascii_bytes(buf, total)) {
            return cvm_from_sstr(buf, (uint8_t)total);
        }
    }
    size_t alloc_bytes = sizeof(CvmString) + (size_t)total + 1U;
    uint8_t cls = 0;
    CvmString *ps = (CvmString *)cvm_raw_alloc(&vm->alloc, alloc_bytes, &cls);
    cvm_hdr_init(&ps->hdr, CVM_OBJ_STRING, 0, cls, 0);
    if (la > 0) memcpy(ps->data, pa, la);
    if (lb > 0) memcpy(ps->data + la, pb, lb);
    ps->data[total] = '\0';
    ps->len = total;
    ps->hash = fnv1a_bytes(ps->data, total);
    return cvm_from_obj(ps);
}

CvmTuple *cvm_tuple_new(CvmVM *vm, uint16_t len) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmTuple) + (size_t)len * sizeof(CvmValue);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmTuple *t = (CvmTuple *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&t->hdr, CVM_OBJ_TUPLE, 0, cls, len);
    for (uint16_t i = 0; i < len; i++) {
        t->items[i] = CVM_NONE;
    }
    cvm_gc_track(vm, &t->hdr);
    return t;
}

CvmList *cvm_list_new(CvmVM *vm, uint32_t cap) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmList);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmList *lst = (CvmList *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&lst->hdr, CVM_OBJ_LIST, 0, cls, 0);
    lst->len = 0;
    lst->cap = cap;
    lst->items = (cap > 0) ? (CvmValue *)malloc((size_t)cap * sizeof(CvmValue)) : NULL;
    if (cap > 0 && lst->items == NULL) {
        abort();
    }
    cvm_gc_track(vm, &lst->hdr);
    return lst;
}

void cvm_list_append(CvmVM *vm, CvmList *lst, CvmValue v) {
    (void)vm;
    if (lst->len == lst->cap) {
        uint32_t new_cap = (lst->cap == 0) ? 4U : (lst->cap * 2U);
        CvmValue *ni = (CvmValue *)realloc(lst->items, (size_t)new_cap * sizeof(CvmValue));
        if (ni == NULL) {
            abort();
        }
        lst->items = ni;
        lst->cap = new_cap;
    }
    cvm_incref(v);
    lst->items[lst->len++] = v;
}

static uint32_t next_pow2(uint32_t n) {
    uint32_t p = 8;
    while (p < n) {
        p <<= 1;
    }
    return p;
}

CvmDict *cvm_dict_new(CvmVM *vm, uint32_t cap) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmDict);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmDict *d = (CvmDict *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&d->hdr, CVM_OBJ_DICT, 0, cls, 0);
    d->count = 0;
    d->used = 0;
    d->version = 1;
    d->cap = (cap > 0) ? next_pow2(cap) : 8U;
    d->entries = (CvmDictEntry *)calloc(d->cap, sizeof(CvmDictEntry));
    if (d->entries == NULL) {
        abort();
    }
    cvm_gc_track(vm, &d->hdr);
    return d;
}

uint32_t cvm_val_hash(CvmValue v) {
    if (cvm_is_smi(v)) {
        uint64_t x = (uint64_t)cvm_as_smi(v);
        x ^= x >> 33;
        x *= 0xff51afd7ed558ccdULL;
        x ^= x >> 33;
        return (uint32_t)x;
    }
    if (cvm_is_sstr(v)) {
        char buf[7];
        cvm_sstr_bytes(v, buf);
        return fnv1a_bytes(buf, cvm_sstr_len(v));
    }
    if (cvm_is_imm(v)) {
        return (uint32_t)(v * 2654435761ULL);
    }
    const CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_STRING) {
        return ((const CvmString *)h)->hash;
    }
    if (h->kind == CVM_OBJ_INT64) {
        uint64_t x = (uint64_t)((const CvmInt64 *)h)->val;
        x ^= x >> 33;
        x *= 0xff51afd7ed558ccdULL;
        x ^= x >> 33;
        return (uint32_t)x;
    }
    return (uint32_t)((uintptr_t)h >> 3);
}

bool cvm_val_equal(CvmValue a, CvmValue b) {
    if (a == b) {
        return true;
    }
    int64_t ia = 0, ib = 0;
    if (cvm_val_as_i64(a, &ia) && cvm_val_as_i64(b, &ib)) {
        return ia == ib;
    }
    char ta[7], tb[7];
    const char *pa = NULL, *pb = NULL;
    uint32_t la = 0, lb = 0;
    if (extract_str_view(a, ta, &pa, &la) && extract_str_view(b, tb, &pb, &lb)) {
        return la == lb && (la == 0 || memcmp(pa, pb, la) == 0);
    }
    if (cvm_is_obj(a) && cvm_is_obj(b)) {
        const CvmObjHeader *ha = cvm_as_obj(a);
        const CvmObjHeader *hb = cvm_as_obj(b);
        if (ha->kind == CVM_OBJ_FLOAT && hb->kind == CVM_OBJ_FLOAT) {
            return ((const CvmFloat *)ha)->val == ((const CvmFloat *)hb)->val;
        }
        if (ha->kind == CVM_OBJ_TUPLE && hb->kind == CVM_OBJ_TUPLE) {
            const CvmTuple *t1 = (const CvmTuple *)ha;
            const CvmTuple *t2 = (const CvmTuple *)hb;
            if (t1->hdr.aux != t2->hdr.aux) return false;
            for (uint16_t i = 0; i < t1->hdr.aux; i++) {
                if (!cvm_val_equal(t1->items[i], t2->items[i])) return false;
            }
            return true;
        }
        if (ha->kind == CVM_OBJ_LIST && hb->kind == CVM_OBJ_LIST) {
            const CvmList *l1 = (const CvmList *)ha;
            const CvmList *l2 = (const CvmList *)hb;
            if (l1->len != l2->len) return false;
            for (uint32_t i = 0; i < l1->len; i++) {
                if (!cvm_val_equal(l1->items[i], l2->items[i])) return false;
            }
            return true;
        }
    }
    return false;
}

bool cvm_val_truthy(CvmValue v) {
    if (cvm_is_smi(v)) {
        return v != CVM_TAG_SMI;
    }
    if (v == CVM_FALSE || v == CVM_NONE) {
        return false;
    }
    if (v == CVM_TRUE) {
        return true;
    }
    if (cvm_is_sstr(v)) {
        return cvm_sstr_len(v) != 0;
    }
    const CvmObjHeader *h = cvm_as_obj(v);
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_INT64:  return ((const CvmInt64 *)h)->val != 0;
    case CVM_OBJ_FLOAT:  return ((const CvmFloat *)h)->val != 0.0;
    case CVM_OBJ_STRING: return ((const CvmString *)h)->len != 0;
    case CVM_OBJ_TUPLE:  return h->aux != 0;
    case CVM_OBJ_LIST:   return ((const CvmList *)h)->len != 0;
    case CVM_OBJ_DICT:   return ((const CvmDict *)h)->count != 0;
    default:             return true;
    }
}

static void dict_resize(CvmDict *d, uint32_t new_cap) {
    CvmDictEntry *ne = (CvmDictEntry *)calloc(new_cap, sizeof(CvmDictEntry));
    if (ne == NULL) {
        abort();
    }
    uint32_t mask = new_cap - 1;
    for (uint32_t i = 0; i < d->cap; i++) {
        if (d->entries[i].state == 1) {
            uint32_t idx = d->entries[i].hash & mask;
            while (ne[idx].state == 1) {
                idx = (idx + 1) & mask;
            }
            ne[idx] = d->entries[i];
        }
    }
    free(d->entries);
    d->entries = ne;
    d->cap = new_cap;
    d->used = d->count;
}

bool cvm_dict_get(CvmDict *d, CvmValue key, CvmValue *out_val) {
    if (d == NULL || d->count == 0) {
        return false;
    }
    uint32_t h = cvm_val_hash(key);
    uint32_t mask = d->cap - 1;
    uint32_t idx = h & mask;
    for (;;) {
        CvmDictEntry *e = &d->entries[idx];
        if (e->state == 0) {
            return false;
        }
        if (e->state == 1 && e->hash == h && cvm_val_equal(e->key, key)) {
            *out_val = e->val;
            return true;
        }
        idx = (idx + 1) & mask;
    }
}

void cvm_dict_set(CvmVM *vm, CvmDict *d, CvmValue key, CvmValue val) {
    if ((d->used + 1) * 3 >= d->cap * 2) {
        dict_resize(d, d->cap * 2);
    }
    uint32_t h = cvm_val_hash(key);
    uint32_t mask = d->cap - 1;
    uint32_t idx = h & mask;
    int64_t first_tomb = -1;
    for (;;) {
        CvmDictEntry *e = &d->entries[idx];
        if (e->state == 0) {
            uint32_t dst = (first_tomb >= 0) ? (uint32_t)first_tomb : idx;
            CvmDictEntry *slot = &d->entries[dst];
            if (slot->state == 0) {
                d->used++;
            }
            slot->hash = h;
            slot->state = 1;
            cvm_incref(key);
            cvm_incref(val);
            slot->key = key;
            slot->val = val;
            d->count++;
            d->version++;
            return;
        }
        if (e->state == 2 && first_tomb < 0) {
            first_tomb = (int64_t)idx;
        } else if (e->state == 1 && e->hash == h && cvm_val_equal(e->key, key)) {
            CvmValue old = e->val;
            cvm_incref(val);
            e->val = val;
            cvm_decref(vm, old);
            d->version++;
            return;
        }
        idx = (idx + 1) & mask;
    }
}

CvmFunc *cvm_func_new(CvmVM *vm, CvmCodeObject *code, CvmDict *globals, CvmValue name) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmFunc);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmFunc *fn = (CvmFunc *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&fn->hdr, CVM_OBJ_FUNC, 0, cls, 0);
    fn->code = code;
    fn->globals = globals;
    fn->name = name;
    if (code != NULL) cvm_incref(cvm_from_obj(code));
    if (globals != NULL) cvm_incref(cvm_from_obj(globals));
    cvm_incref(name);
    cvm_gc_track(vm, &fn->hdr);
    return fn;
}
