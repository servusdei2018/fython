//go:build cvm && cgo

#define _GNU_SOURCE
#include "../cvm_val.h"

#include <stdlib.h>
#include <sys/mman.h>
#if defined(__AVX2__)
#include <immintrin.h>
#endif

static const size_t kSlabSizes[CVM_SLAB_NUM_CLASSES] = {
    16, 32, 48, 64, 80, 96, 128, 160, 192, 256, 320, 384, 512,
};

static const size_t kSlabChunkBytes = 131072; /* 128 KiB chunks with lazy 64-slot carving */
static const size_t kSlabRefillSlots = 64;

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
    if (bytes <= 320) return 10;
    if (bytes <= 384) return 11;
    if (bytes <= 512) return 12;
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
        a->bump_cur[i] = NULL;
        a->bump_end[i] = NULL;
    }
}

CVM_COLD_HELPER static void *slab_refill_raw(CvmSlabAlloc *a, uint8_t cls) {
    size_t slot_size = kSlabSizes[cls];
    uint8_t *cur = a->bump_cur[cls];
    uint8_t *end = a->bump_end[cls];
    if (cur == NULL || (size_t)(end - cur) < slot_size) {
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
        cur = (uint8_t *)mem + offset;
        end = (uint8_t *)mem + kSlabChunkBytes;
        a->bump_end[cls] = end;
    }

    size_t avail_slots = (size_t)(end - cur) / slot_size;
    size_t count = (avail_slots < kSlabRefillSlots) ? avail_slots : kSlabRefillSlots;
    uint8_t *base = cur;
    a->bump_cur[cls] = cur + count * slot_size;

    void *head = a->freelist[cls];
    for (size_t i = count - 1; i >= 1; i--) {
        void *slot = base + i * slot_size;
        *(void **)slot = head;
        head = slot;
    }
    a->freelist[cls] = head;
    return base;
}

CVM_COLD_HELPER void *cvm_slab_refill_cls(CvmSlabAlloc *a, uint8_t cls) {
    void *base = slab_refill_raw(a, cls);
    a->live_objects++;
    a->live_bytes += kSlabSizes[cls];
    return base;
}

void *cvm_slab_alloc_buf(CvmVM *vm, size_t bytes, uint8_t *out_cls) {
#ifdef CVM_ASAN_MALLOC
    (void)vm;
    *out_cls = CVM_SLAB_HEAP_CLS;
    void *p = malloc(bytes > 0 ? bytes : 1U);
    if (p == NULL) abort();
    return p;
#else
    uint8_t cls = slab_class_for_size(bytes);
    *out_cls = cls;
    if (CVM_LIKELY(cls < CVM_SLAB_NUM_CLASSES)) {
        void *p = vm->alloc.freelist[cls];
        if (CVM_LIKELY(p != NULL)) {
            vm->alloc.freelist[cls] = *(void **)p;
            return p;
        }
        return slab_refill_raw(&vm->alloc, cls);
    }
    void *p = malloc(bytes > 0 ? bytes : 1U);
    if (p == NULL) abort();
    return p;
#endif
}

void cvm_slab_free_buf(CvmVM *vm, void *ptr, uint8_t cls) {
    if (ptr == NULL) return;
    if (CVM_LIKELY(cls < CVM_SLAB_NUM_CLASSES)) {
        *(void **)ptr = vm->alloc.freelist[cls];
        vm->alloc.freelist[cls] = ptr;
        return;
    }
    free(ptr);
}

void *cvm_raw_alloc(CvmSlabAlloc *a, size_t total_bytes, uint8_t *out_cls) {
#ifdef CVM_ASAN_MALLOC
    (void)slab_class_for_size;
    *out_cls = CVM_CLS_MALLOC;
    void *p = malloc(total_bytes);
    if (p == NULL) abort();
    a->live_objects++;
    a->live_bytes += total_bytes;
    return p;
#else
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
#endif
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
    case CVM_OBJ_INT64:        return sizeof(CvmInt64);
    case CVM_OBJ_FLOAT:        return sizeof(CvmFloat);
    case CVM_OBJ_STRING:       return sizeof(CvmString) + (size_t)((const CvmString *)h)->len + 1U;
    case CVM_OBJ_CODE:         return sizeof(CvmCodeObject);
    case CVM_OBJ_GO_PROXY:     return sizeof(CvmGoProxy);
    case CVM_OBJ_SHAPE:        return sizeof(CvmShape);
    case CVM_OBJ_BUILTIN_FN:   return sizeof(CvmBuiltinFn);
    case CVM_OBJ_METHOD_DESCR: return sizeof(CvmMethodDescr);
    case CVM_OBJ_BIGINT:
        return sizeof(CvmBigInt) + (size_t)((const CvmBigInt *)h)->len * sizeof(uint32_t);
    case CVM_OBJ_RANGE:        return sizeof(CvmRange);
    case CVM_OBJ_BYTES:        return sizeof(CvmBytes) + (size_t)((const CvmBytes *)h)->len + 1U;
    case CVM_OBJ_BYTEARRAY:    return sizeof(CvmByteArray);
    case CVM_OBJ_MEMORYVIEW:   return sizeof(CvmMemoryView);
    case CVM_OBJ_TUPLE:        return gc_pad + sizeof(CvmTuple) + (size_t)((const CvmTuple *)h)->len * sizeof(CvmValue);
    case CVM_OBJ_LIST:         return gc_pad + sizeof(CvmList);
    case CVM_OBJ_DICT:
        return gc_pad + (((h->flags & CVM_FLAG_DICT_INLINE_KEYS) != 0) ? sizeof(CvmSmallDict) : sizeof(CvmDict));
    case CVM_OBJ_DICT_VIEW:    return gc_pad + sizeof(CvmDictView);
    case CVM_OBJ_SET:
    case CVM_OBJ_FROZENSET:    return gc_pad + sizeof(CvmSet);
    case CVM_OBJ_SLICE:        return gc_pad + sizeof(CvmSlice);
    case CVM_OBJ_ITER:         return gc_pad + sizeof(CvmIter);
    case CVM_OBJ_FUNC:         return gc_pad + sizeof(CvmFunc);
    case CVM_OBJ_GEN:
    case CVM_OBJ_COROUTINE:
    case CVM_OBJ_ASYNC_GEN:    return gc_pad + sizeof(CvmGenerator);
    case CVM_OBJ_CELL:         return gc_pad + sizeof(CvmCell);
    case CVM_OBJ_MAPPINGPROXY: return gc_pad + sizeof(CvmMappingProxy);
    case CVM_OBJ_TYPE:         return gc_pad + sizeof(CvmType);
    case CVM_OBJ_INSTANCE:
        return gc_pad + sizeof(CvmInstance) +
               (size_t)((const CvmInstance *)h)->inline_cap * sizeof(CvmValue);
    case CVM_OBJ_BOUND_METHOD: return gc_pad + sizeof(CvmBoundMethod);
    case CVM_OBJ_PROPERTY:     return gc_pad + sizeof(CvmProperty);
    case CVM_OBJ_MEMBER_DESCR: return sizeof(CvmMemberDescr);
    case CVM_OBJ_STATICMETHOD: return gc_pad + sizeof(CvmStaticMethod);
    case CVM_OBJ_CLASSMETHOD:  return gc_pad + sizeof(CvmClassMethod);
    case CVM_OBJ_SUPER:        return gc_pad + sizeof(CvmSuper);
    case CVM_OBJ_MODULE:       return gc_pad + sizeof(CvmModule);
    case CVM_OBJ_SRE_PATTERN:  return gc_pad + sizeof(CvmSrePattern);
    case CVM_OBJ_SRE_MATCH:    return gc_pad + sizeof(CvmSreMatch);
    case CVM_OBJ_SRE_SCANNER:  return gc_pad + sizeof(CvmSreScanner);
    case CVM_OBJ_JSON_SCANNER: return gc_pad + sizeof(CvmJsonScanner);
    case CVM_OBJ_JSON_ENCODER: return gc_pad + sizeof(CvmJsonEncoder);
    case CVM_OBJ_PARTIAL:      return gc_pad + sizeof(CvmPartial);
    case CVM_OBJ_LRU_CACHE:    return gc_pad + sizeof(CvmLRUCache);
    case CVM_OBJ_DEQUE:        return gc_pad + sizeof(CvmDeque);
    case CVM_OBJ_STRINGIO:     return gc_pad + sizeof(CvmStringIO);
    case CVM_OBJ_BYTESIO:      return gc_pad + sizeof(CvmBytesIO);
    case CVM_OBJ_EXC:          return gc_pad + sizeof(CvmException);
    case CVM_OBJ_TRACEBACK:    return gc_pad + sizeof(CvmTraceback);
    case CVM_OBJ_FRAME:        return gc_pad + sizeof(CvmFrameObj);
    case CVM_OBJ_WEAKREF:      return gc_pad + sizeof(CvmWeakRef);
    case CVM_OBJ_LAZY_IMPORT:  return gc_pad + sizeof(CvmLazyImport);
    case CVM_OBJ_ASYNCGEN_STEP: return gc_pad + sizeof(CvmAsyncGenStep);
    default:                   return gc_pad + sizeof(CvmObjHeader);
    }
}

static inline void cvm_slab_free_fast(CvmSlabAlloc *a, void *raw_ptr, uint8_t cls,
                                      const CvmObjHeader *h) {
    if (CVM_LIKELY(cls < CVM_SLAB_NUM_CLASSES)) {
        *(void **)raw_ptr = a->freelist[cls];
        a->freelist[cls] = raw_ptr;
        a->live_objects--;
        a->live_bytes -= kSlabSizes[cls];
        return;
    }
    size_t total_bytes = cvm_obj_total_bytes(h);
    a->live_objects--;
    a->live_bytes -= total_bytes;
    free(raw_ptr);
}

/* Run gen.close() for a suspended generator whose refcount reached 0.
 * The caller (deferred-finalize queue) holds one pin reference, so close
 * cannot re-entrantly free the generator; that pin is released at the end
 * via decref, which frees the object unless finally resurrected it.
 * The caller's exception state, exc_stack, frame depth, and stack cursors
 * are deep-snapshotted and restored so a decref issued mid-opcode or
 * mid-unwind cannot be clobbered by close (or by a raising finally). */
static void cvm_gen_finalize_suspended(CvmVM *vm, CvmGenerator *gen) {
    const bool saved_pending = vm->exc_pending;
    CvmValue saved_exc_val = vm->exc_val;
    cvm_incref(saved_exc_val);
    CvmValue saved_active = vm->active_exc;
    cvm_incref(saved_active);
    char saved_type[64];
    char saved_msg[256];
    memcpy(saved_type, vm->exc_type, sizeof(saved_type));
    memcpy(saved_msg, vm->exc_msg, sizeof(saved_msg));
    const uint32_t saved_fp = vm->fp;
    CvmValue *saved_sp = vm->sp_cursor;
    CvmValue *saved_locals = vm->active_locals;
    const uint32_t saved_len = vm->exc_stack_len;
    const uint32_t saved_top_fp = vm->exc_top_fp;
    CvmExcStackEntry *saved_entries = NULL;
    if (saved_len > 0) {
        saved_entries = (CvmExcStackEntry *)malloc((size_t)saved_len * sizeof(CvmExcStackEntry));
        if (saved_entries == NULL) abort();
        memcpy(saved_entries, vm->exc_stack, (size_t)saved_len * sizeof(CvmExcStackEntry));
        for (uint32_t i = 0; i < saved_len; i++) {
            cvm_incref(saved_entries[i].val);
        }
    }

    (void)cvm_gen_close(vm, gen);

    /* close() runs a nested dispatch that saves/restores sp_cursor and
     * active_locals itself; restore them here as well so the caller's
     * frame cursors are exactly as they were on entry. */
    vm->sp_cursor = saved_sp;
    vm->active_locals = saved_locals;
    vm->fp = saved_fp;

    /* Drop whatever exception state close left behind, then restore the
     * caller's snapshot (transferring the snapshot references). */
    if (vm->exc_pending && vm->exc_val != CVM_UNBOUND) {
        cvm_decref(vm, vm->exc_val);
    }
    vm->exc_val = CVM_UNBOUND;
    vm->exc_pending = false;
    for (uint32_t i = 0; i < vm->exc_stack_len; i++) {
        cvm_decref(vm, vm->exc_stack[i].val);
    }
    if (vm->exc_stack_cap < saved_len) {
        CvmExcStackEntry *nb = (CvmExcStackEntry *)realloc(
            vm->exc_stack, (size_t)saved_len * sizeof(CvmExcStackEntry));
        if (nb == NULL) abort();
        vm->exc_stack = nb;
        vm->exc_stack_cap = saved_len;
    }
    if (saved_len > 0) {
        memcpy(vm->exc_stack, saved_entries, (size_t)saved_len * sizeof(CvmExcStackEntry));
    }
    free(saved_entries);
    vm->exc_stack_len = saved_len;
    vm->exc_top_fp = saved_top_fp;
    {
        CvmValue cur_active = vm->active_exc;
        vm->active_exc = saved_active;
        if (cur_active != CVM_UNBOUND) {
            cvm_decref(vm, cur_active);
        }
    }
    vm->exc_val = saved_exc_val;
    vm->exc_pending = saved_pending;
    memcpy(vm->exc_type, saved_type, sizeof(saved_type));
    memcpy(vm->exc_msg, saved_msg, sizeof(saved_msg));

    /* One close attempt only: if close left the generator suspended (it
     * yielded in response to GeneratorExit, or failed to start), force it
     * closed so the pin release below cannot re-queue it. */
    if (gen->state == CVM_GEN_SUSPENDED) {
        gen->state = CVM_GEN_CLOSED;
    }
    cvm_decref(vm, cvm_from_obj(gen)); /* release the queue pin */
}

/* Drain the deferred-finalize queue: close each queued generator. Runs
 * only at dispatch-safe boundaries (the dispatch loop syncs sp_cursor
 * first; exec entry/exit and GC collect run outside handlers) because a
 * mid-opcode decref can fire while handler sp/locals live in registers
 * and vm->sp_cursor is stale. Re-entrant calls (a finally dropping
 * another generator) just enqueue; the outer loop picks them up. */
void cvm_gen_finalize_drain(CvmVM *vm) {
    if (vm->fin_draining || vm->fin_len == 0) {
        return;
    }
    vm->fin_draining = true;
    while (vm->fin_len > 0) {
        CvmGenerator *gen = vm->fin_queue[--vm->fin_len];
        cvm_gen_finalize_suspended(vm, gen);
    }
    vm->fin_draining = false;
}

static CvmIdHashEntry *cvm_id_hash_probe(CvmVM *vm, CvmValue key, bool insert, uint32_t hash, uint32_t *out_idx) {
    (void)hash;
    if (vm->id_hash_cap == 0) return NULL;
    uint32_t mask = vm->id_hash_cap - 1U;
    uint32_t idx = (uint32_t)((uintptr_t)key >> 3) * 2654435761U & mask;
    uint32_t first_tomb = UINT32_MAX;
    for (uint32_t step = 0; step < vm->id_hash_cap; step++) {
        CvmIdHashEntry *e = &vm->id_hash_entries[idx];
        if (e->state == 0) {
            if (out_idx != NULL) *out_idx = (first_tomb != UINT32_MAX) ? first_tomb : idx;
            return e;
        }
        if (e->state == 2) {
            if (first_tomb == UINT32_MAX) first_tomb = idx;
        } else if (e->key == key) {
            if (out_idx != NULL) *out_idx = idx;
            return e;
        }
        idx = (idx + 1U) & mask;
    }
    (void)insert;
    if (first_tomb != UINT32_MAX) {
        if (out_idx != NULL) *out_idx = first_tomb;
        return &vm->id_hash_entries[first_tomb];
    }
    return NULL;
}

static void cvm_id_hash_rehash(CvmVM *vm, uint32_t new_cap) {
    CvmIdHashEntry *old = vm->id_hash_entries;
    uint32_t old_cap = vm->id_hash_cap;
    CvmIdHashEntry *fresh = (CvmIdHashEntry *)calloc((size_t)new_cap, sizeof(CvmIdHashEntry));
    if (fresh == NULL) abort();
    vm->id_hash_entries = fresh;
    vm->id_hash_cap = new_cap;
    vm->id_hash_len = 0;
    vm->id_hash_tombs = 0;
    if (old != NULL) {
        for (uint32_t i = 0; i < old_cap; i++) {
            if (old[i].state != 1) continue;
            uint32_t dst = 0;
            CvmIdHashEntry *slot = cvm_id_hash_probe(vm, old[i].key, true, old[i].hash, &dst);
            if (slot == NULL) abort();
            slot->key = old[i].key;
            slot->hash = old[i].hash;
            slot->state = 1;
            vm->id_hash_len++;
        }
        free(old);
    }
}

uint32_t cvm_identity_hash(CvmVM *vm, CvmValue key) {
    if (!cvm_is_obj(key)) return cvm_val_hash(key);
    CvmObjHeader *h = cvm_as_obj(key);
    if (h->kind != CVM_OBJ_INSTANCE) return cvm_val_hash(key);
    if ((h->flags & CVM_FLAG_HAS_ID_HASH) == 0) {
        uint64_t seq = ++vm->id_hash_seq;
        uint64_t x = seq * 0x9e3779b97f4a7c15ULL;
        x ^= (uint64_t)(uintptr_t)h;
        x ^= x >> 33;
        x *= 0xff51afd7ed558ccdULL;
        x ^= x >> 33;
        uint32_t hv = (uint32_t)(x ^ (x >> 32));
        if (hv == 0) hv = 1;
        if (vm->id_hash_cap == 0) {
            cvm_id_hash_rehash(vm, 16);
        } else if ((uint64_t)(vm->id_hash_len + vm->id_hash_tombs + 1U) * 4U >= (uint64_t)vm->id_hash_cap * 3U) {
            uint32_t ncap = vm->id_hash_cap * 2U;
            cvm_id_hash_rehash(vm, ncap);
        }
        uint32_t idx = 0;
        CvmIdHashEntry *slot = cvm_id_hash_probe(vm, key, true, hv, &idx);
        if (slot == NULL) abort();
        if (slot->state == 0) {
            slot->key = key;
            slot->hash = hv;
            slot->state = 1;
            vm->id_hash_len++;
        }
        h->flags |= CVM_FLAG_HAS_ID_HASH;
        return hv;
    }
    uint32_t idx = 0;
    CvmIdHashEntry *slot = cvm_id_hash_probe(vm, key, false, 0, &idx);
    if (slot != NULL && slot->state == 1 && slot->key == key) return slot->hash;
    /* Flag set but entry missing (defensive): assign a fresh stable hash. */
    uint64_t seq = ++vm->id_hash_seq;
    uint64_t x = (seq * 0x9e3779b97f4a7c15ULL) ^ (uint64_t)(uintptr_t)h;
    x ^= x >> 33;
    uint32_t hv = (uint32_t)x;
    if (hv == 0) hv = 1;
    if (vm->id_hash_cap == 0) cvm_id_hash_rehash(vm, 16);
    if (slot == NULL) slot = cvm_id_hash_probe(vm, key, true, hv, &idx);
    if (slot != NULL) {
        if (slot->state == 0) vm->id_hash_len++;
        slot->key = key;
        slot->hash = hv;
        slot->state = 1;
    }
    return hv;
}

void cvm_id_hash_remove(CvmVM *vm, const CvmObjHeader *h) {
    if (vm->id_hash_cap == 0 || h->kind != CVM_OBJ_INSTANCE) return;
    uint32_t idx = 0;
    CvmIdHashEntry *slot = cvm_id_hash_probe(vm, (CvmValue)(uintptr_t)h, false, 0, &idx);
    if (slot != NULL && slot->state == 1 && slot->key == (CvmValue)(uintptr_t)h) {
        slot->state = 2;
        slot->key = CVM_UNBOUND;
        if (vm->id_hash_len > 0) vm->id_hash_len--;
        vm->id_hash_tombs++;
    }
}

void cvm_id_hash_destroy(CvmVM *vm) {
    free(vm->id_hash_entries);
    vm->id_hash_entries = NULL;
    vm->id_hash_cap = 0;
    vm->id_hash_len = 0;
    vm->id_hash_tombs = 0;
}

CVM_COLD_HELPER void cvm_dealloc_slow(CvmVM *vm, CvmObjHeader *h) {
    uint8_t kind = h->kind;
    uint8_t cls = cvm_hdr_size_cls(h);

    /* Fast release for non-GC leaf objects: skips GC untrack check and
     * avoids the cvm_obj_total_bytes switch for slab-allocated objects. */
    if (CVM_LIKELY(kind == CVM_OBJ_STRING)) {
        if (CVM_UNLIKELY((h->flags & CVM_FLAG_HAS_CP_INDEX) != 0)) {
            cvm_str_cp_index_remove(vm, (const CvmString *)h);
        }
        cvm_slab_free_fast(&vm->alloc, (void *)h, cls, h);
        return;
    }
    if (kind == CVM_OBJ_INT64 || kind == CVM_OBJ_FLOAT ||
        kind == CVM_OBJ_BIGINT || kind == CVM_OBJ_RANGE || kind == CVM_OBJ_BYTES) {
        cvm_slab_free_fast(&vm->alloc, (void *)h, cls, h);
        return;
    }

    /* Suspended generator reaching refcount 0 outside VM teardown: pin
     * it in the deferred-finalize queue so gen.close() runs its finally
     * blocks at the next dispatch-safe boundary. Running close inline
     * here is unsafe mid-opcode (handler sp/locals may live in registers
     * while vm->sp_cursor is stale, and the generator frame would be
     * written over the caller's live operand stack). The pin keeps the
     * object retained and alive until the drain releases it. */
    if (kind == CVM_OBJ_GEN && !vm->destroying) {
        CvmGenerator *gen = (CvmGenerator *)h;
        if (gen->state == CVM_GEN_SUSPENDED) {
            gen->hdr.refcnt = 1U; /* queue pin */
            if (vm->fin_len == vm->fin_cap) {
                uint32_t new_cap = (vm->fin_cap == 0) ? 16U : vm->fin_cap * 2U;
                CvmGenerator **nb = (CvmGenerator **)realloc(
                    vm->fin_queue, (size_t)new_cap * sizeof(CvmGenerator *));
                if (nb == NULL) abort();
                vm->fin_queue = nb;
                vm->fin_cap = new_cap;
            }
            vm->fin_queue[vm->fin_len++] = gen;
            if (vm->fp == 0) {
                cvm_gen_finalize_drain(vm);
            }
            return;
        }
    }

    /* Snapshot flags before untrack clears GC_TRACKED: the tuple fast
     * release below must distinguish tracked-at-entry tuples (always
     * walk items) from born-unlisted immediate-only tuples. */
    uint8_t entry_flags = h->flags;
    if ((h->flags & CVM_FLAG_GC_TRACKED) != 0) {
        cvm_gc_untrack(vm, h);
    }
    void *raw_ptr = cvm_kind_is_gc(kind) ? (void *)cvm_obj_to_gc(h) : (void *)h;

    if (kind == CVM_OBJ_TUPLE) {
        CvmTuple *t = (CvmTuple *)h;
        uint32_t n = ((const CvmTuple *)h)->len;
        /* Untracked tuples with no owned heap items hold immediates only:
         * the decref loop is provably empty. GC-listed tuples (incl. ones
         * never finalized) always walk items. */
        if ((entry_flags & (CVM_FLAG_GC_TRACKED | CVM_FLAG_HAS_OBJ_ITEMS)) == 0) {
            cvm_slab_free_fast(&vm->alloc, raw_ptr, cls, h);
            return;
        }
        for (uint32_t i = 0; i < n; i++) {
            CvmValue item = t->items[i];
            if (cvm_is_obj(item)) {
                cvm_decref(vm, item);
            }
        }
        cvm_slab_free_fast(&vm->alloc, raw_ptr, cls, h);
        return;
    }
    if (kind == CVM_OBJ_LIST) {
        CvmList *lst = (CvmList *)h;
        uint32_t n = lst->len;
        CvmValue *items = lst->items;
        uint8_t bcls = cvm_list_buf_cls(lst);
        lst->items = NULL;
        lst->len = 0;
        lst->cap = 0;
        cvm_list_set_buf_cls(lst, CVM_SLAB_HEAP_CLS);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue item = items[i];
            if (cvm_is_obj(item)) {
                cvm_decref(vm, item);
            }
        }
        if (items != NULL) {
            if (CVM_LIKELY(bcls < CVM_SLAB_NUM_CLASSES)) {
                *(void **)items = vm->alloc.freelist[bcls];
                vm->alloc.freelist[bcls] = items;
            } else {
                free(items);
            }
        }
        cvm_slab_free_fast(&vm->alloc, raw_ptr, cls, h);
        return;
    }
    if (kind == CVM_OBJ_DICT) {
        CvmDict *d = (CvmDict *)h;
        if (CVM_LIKELY((h->flags & CVM_FLAG_DICT_INLINE_KEYS) != 0)) {
            h->flags &= (uint8_t)~CVM_FLAG_DICT_INLINE_KEYS;
            CvmDictKeys *dk = d->keys;
            d->keys = NULL;
            d->count = 0;
            if (CVM_LIKELY(dk != NULL)) {
                uint32_t n = dk->dk_nentries;
                dk->dk_nentries = 0;
                CvmDictKeyEntry *entries = dk->dk_entries;
                for (uint32_t i = 0; i < n; i++) {
                    CvmValue k = entries[i].key;
                    CvmValue v = entries[i].val;
                    entries[i].key = CVM_UNBOUND;
                    entries[i].val = CVM_UNBOUND;
                    if (cvm_is_obj(k)) cvm_decref(vm, k);
                    if (cvm_is_obj(v)) cvm_decref(vm, v);
                }
            }
            cvm_slab_free_fast(&vm->alloc, raw_ptr, cls, h);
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
                CvmValue v = vals[i];
                if (cvm_is_obj(v)) cvm_decref(vm, v);
            }
            if (CVM_LIKELY(vcls < CVM_SLAB_NUM_CLASSES)) {
                *(void **)vals = vm->alloc.freelist[vcls];
                vm->alloc.freelist[vcls] = vals;
            } else {
                free(vals);
            }
        }
        if (dk != NULL && !dk->dk_inline && --dk->refcnt == 0) {
            CvmDictKeyEntry *entries = dk->dk_entries;
            bool shared = (dk->dk_is_shared != 0);
            for (uint32_t i = 0; i < n; i++) {
                CvmValue k = entries[i].key;
                if (cvm_is_obj(k)) cvm_decref(vm, k);
                if (!shared) {
                    CvmValue v = entries[i].val;
                    if (cvm_is_obj(v)) cvm_decref(vm, v);
                }
            }
            uint8_t dk_cls = dk->dk_slab_cls;
            if (CVM_LIKELY(dk_cls < CVM_SLAB_NUM_CLASSES)) {
                *(void **)dk = vm->alloc.freelist[dk_cls];
                vm->alloc.freelist[dk_cls] = dk;
            } else {
                free(dk);
            }
        }
        cvm_slab_free_fast(&vm->alloc, raw_ptr, cls, h);
        return;
    }
    if (kind == CVM_OBJ_ITER) {
        CvmIter *it = (CvmIter *)h;
        if (cvm_is_obj(it->target)) cvm_decref(vm, it->target);
        if (cvm_is_obj(it->extra)) cvm_decref(vm, it->extra);
        cvm_slab_free_fast(&vm->alloc, raw_ptr, cls, h);
        return;
    }
    if (kind == CVM_OBJ_SRE_MATCH) {
        CvmSreMatch *m = (CvmSreMatch *)h;
        free(m->spans);
        CvmValue mp = m->pattern; m->pattern = CVM_UNBOUND;
        CvmValue ms = m->string; m->string = CVM_UNBOUND;
        if (cvm_is_obj(mp)) cvm_decref(vm, mp);
        if (cvm_is_obj(ms)) cvm_decref(vm, ms);
        cvm_slab_free_fast(&vm->alloc, raw_ptr, cls, h);
        return;
    }

    size_t total_bytes = (cls >= CVM_SLAB_NUM_CLASSES) ? cvm_obj_total_bytes(h) : 0;

    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_INT64:
    case CVM_OBJ_FLOAT:
    case CVM_OBJ_STRING:
    case CVM_OBJ_BIGINT:
    case CVM_OBJ_RANGE:
    case CVM_OBJ_BYTES:
        break;
    case CVM_OBJ_BYTEARRAY:
    case CVM_OBJ_MEMORYVIEW:
        cvm_bytes_dealloc(vm, h);
        break;
    case CVM_OBJ_DEQUE:
        cvm_deque_dealloc(vm, (CvmDeque *)h);
        break;
    case CVM_OBJ_STRINGIO:
        cvm_stringio_dealloc(vm, (CvmStringIO *)h);
        break;
    case CVM_OBJ_BYTESIO:
        cvm_bytesio_dealloc(vm, (CvmBytesIO *)h);
        break;
    case CVM_OBJ_CODE:
        cvm_code_dealloc(vm, (CvmCodeObject *)h);
        break;
    case CVM_OBJ_GO_PROXY: {
        CvmGoProxy *gp = (CvmGoProxy *)h;
        CvmValue cn = gp->cached_name; gp->cached_name = CVM_UNBOUND;
        CvmValue cr = gp->cached_result; gp->cached_result = CVM_UNBOUND;
        CvmValue cs = gp->cached_shadow; gp->cached_shadow = CVM_UNBOUND;
        if (cn != CVM_UNBOUND) cvm_decref(vm, cn);
        if (cr != CVM_UNBOUND) cvm_decref(vm, cr);
        if (cs != CVM_UNBOUND) cvm_decref(vm, cs);
        cvm_push_dead_go_handle(vm, gp->handle_id);
        break;
    }
    case CVM_OBJ_SRE_PATTERN: {
        CvmSrePattern *p = (CvmSrePattern *)h;
        free(p->code);
        free(p->info_prefix);
        free(p->info_overlap);
        free(p->info_charset);
        free(p->branch_lut);
        free(p->branch_masks);
        {
            CvmValue ps = p->pattern_str; p->pattern_str = CVM_UNBOUND;
            CvmValue gi = p->groupindex; p->groupindex = CVM_UNBOUND;
            CvmValue ig = p->indexgroup; p->indexgroup = CVM_UNBOUND;
            if (ps != CVM_UNBOUND) cvm_decref(vm, ps);
            if (gi != CVM_UNBOUND) cvm_decref(vm, gi);
            if (ig != CVM_UNBOUND) cvm_decref(vm, ig);
        }
        break;
    }
    case CVM_OBJ_SRE_MATCH: {
        CvmSreMatch *m = (CvmSreMatch *)h;
        free(m->spans);
        {
            CvmValue mp = m->pattern; m->pattern = CVM_UNBOUND;
            CvmValue ms = m->string; m->string = CVM_UNBOUND;
            if (mp != CVM_UNBOUND) cvm_decref(vm, mp);
            if (ms != CVM_UNBOUND) cvm_decref(vm, ms);
        }
        break;
    }
    case CVM_OBJ_SRE_SCANNER: {
        CvmSreScanner *s = (CvmSreScanner *)h;
        CvmValue sp = s->pattern; s->pattern = CVM_UNBOUND;
        CvmValue ss = s->string; s->string = CVM_UNBOUND;
        if (sp != CVM_UNBOUND) cvm_decref(vm, sp);
        if (ss != CVM_UNBOUND) cvm_decref(vm, ss);
        break;
    }
    case CVM_OBJ_JSON_SCANNER: {
        CvmJsonScanner *s = (CvmJsonScanner *)h;
        CvmValue vals[] = { s->context, s->object_hook, s->object_pairs_hook,
                            s->parse_int, s->parse_float, s->parse_constant, s->memo };
        s->context = CVM_UNBOUND; s->object_hook = CVM_UNBOUND; s->object_pairs_hook = CVM_UNBOUND;
        s->parse_int = CVM_UNBOUND; s->parse_float = CVM_UNBOUND; s->parse_constant = CVM_UNBOUND;
        s->memo = CVM_UNBOUND;
        for (size_t i = 0; i < sizeof(vals) / sizeof(vals[0]); i++) {
            if (vals[i] != CVM_UNBOUND) cvm_decref(vm, vals[i]);
        }
        break;
    }
    case CVM_OBJ_JSON_ENCODER: {
        CvmJsonEncoder *e = (CvmJsonEncoder *)h;
        CvmValue vals[] = { e->default_fn, e->encoder_fn, e->indent, e->key_sep, e->item_sep };
        e->default_fn = CVM_UNBOUND; e->encoder_fn = CVM_UNBOUND; e->indent = CVM_UNBOUND;
        e->key_sep = CVM_UNBOUND; e->item_sep = CVM_UNBOUND;
        for (size_t i = 0; i < sizeof(vals) / sizeof(vals[0]); i++) {
            if (vals[i] != CVM_UNBOUND) cvm_decref(vm, vals[i]);
        }
        break;
    }
    case CVM_OBJ_PARTIAL: {
        CvmPartial *p = (CvmPartial *)h;
        CvmType *tp = p->type;
        CvmValue fn = p->func;
        CvmTuple *args = p->args;
        CvmDict *kw = p->keywords;
        CvmDict *attrs = p->attrs;
        p->type = NULL;
        p->func = CVM_UNBOUND;
        p->args = NULL;
        p->keywords = NULL;
        p->attrs = NULL;
        if (tp != NULL) cvm_decref(vm, cvm_from_obj(tp));
        if (fn != CVM_UNBOUND) cvm_decref(vm, fn);
        if (args != NULL) cvm_decref(vm, cvm_from_obj(args));
        if (kw != NULL) cvm_decref(vm, cvm_from_obj(kw));
        if (attrs != NULL) cvm_decref(vm, cvm_from_obj(attrs));
        break;
    }
    case CVM_OBJ_LRU_CACHE: {
        CvmLRUCache *c = (CvmLRUCache *)h;
        cvm_lru_cache_detach_and_clear(vm, c);
        CvmValue uf = c->user_func;
        CvmValue ci = c->cache_info_type;
        CvmDict *cache = c->cache;
        CvmDict *attrs = c->attrs;
        c->user_func = CVM_UNBOUND;
        c->cache_info_type = CVM_UNBOUND;
        c->cache = NULL;
        c->attrs = NULL;
        if (uf != CVM_UNBOUND) cvm_decref(vm, uf);
        if (ci != CVM_UNBOUND) cvm_decref(vm, ci);
        if (cache != NULL) cvm_decref(vm, cvm_from_obj(cache));
        if (attrs != NULL) cvm_decref(vm, cvm_from_obj(attrs));
        break;
    }
    case CVM_OBJ_LAZY_IMPORT: {
        CvmLazyImport *li = (CvmLazyImport *)h;
        CvmValue mv = li->module, sv = li->symbol, pv = li->package;
        li->module = CVM_UNBOUND;
        li->symbol = CVM_UNBOUND;
        li->package = CVM_UNBOUND;
        if (mv != CVM_UNBOUND) cvm_decref(vm, mv);
        if (sv != CVM_UNBOUND) cvm_decref(vm, sv);
        if (pv != CVM_UNBOUND) cvm_decref(vm, pv);
        break;
    }
    case CVM_OBJ_ASYNCGEN_STEP: {
        cvm_asyncgen_step_clear(vm, (CvmAsyncGenStep *)h);
        break;
    }
    case CVM_OBJ_SHAPE:
        cvm_shape_dealloc(vm, (CvmShape *)h);
        break;
    case CVM_OBJ_BUILTIN_FN: {
        CvmBuiltinFn *bf = (CvmBuiltinFn *)h;
        cvm_decref(vm, bf->name);
        if (bf->module != CVM_UNBOUND) cvm_decref(vm, bf->module);
        break;
    }
    case CVM_OBJ_METHOD_DESCR:
        cvm_decref(vm, ((CvmMethodDescr *)h)->name);
        break;
    case CVM_OBJ_TUPLE: {
        CvmTuple *t = (CvmTuple *)h;
        uint32_t n = ((const CvmTuple *)h)->len;
        for (uint32_t i = 0; i < n; i++) {
            cvm_decref(vm, t->items[i]);
        }
        break;
    }
    case CVM_OBJ_LIST: {
        CvmList *lst = (CvmList *)h;
        CvmValue *items = lst->items;
        uint32_t n = lst->len;
        uint8_t bcls = cvm_list_buf_cls(lst);
        lst->items = NULL;
        lst->len = 0;
        lst->cap = 0;
        cvm_list_set_buf_cls(lst, CVM_SLAB_HEAP_CLS);
        for (uint32_t i = 0; i < n; i++) {
            cvm_decref(vm, items[i]);
        }
        cvm_slab_free_buf(vm, items, bcls);
        break;
    }
    case CVM_OBJ_DICT:
        cvm_dict_dealloc(vm, (CvmDict *)h);
        break;
    case CVM_OBJ_DICT_VIEW: {
        CvmDictView *dv = (CvmDictView *)h;
        if (dv->dict != NULL) {
            CvmDict *d = dv->dict;
            dv->dict = NULL;
            cvm_decref(vm, cvm_from_obj(d));
        }
        break;
    }
    case CVM_OBJ_SET:
    case CVM_OBJ_FROZENSET:
        cvm_set_dealloc(vm, (CvmSet *)h);
        break;
    case CVM_OBJ_SLICE: {
        CvmSlice *sl = (CvmSlice *)h;
        cvm_decref(vm, sl->start);
        cvm_decref(vm, sl->stop);
        cvm_decref(vm, sl->step);
        break;
    }
    case CVM_OBJ_ITER: {
        CvmIter *it = (CvmIter *)h;
        cvm_decref(vm, it->target);
        cvm_decref(vm, it->extra);
        break;
    }
    case CVM_OBJ_FUNC: {
        CvmFunc *fn = (CvmFunc *)h;
        cvm_weakrefs_fire_for(vm, h);
        if (fn->code != NULL) {
            cvm_decref(vm, cvm_from_obj(fn->code));
        }
        if (fn->globals != NULL) {
            cvm_decref(vm, cvm_from_obj(fn->globals));
        }
        if (fn->defaults != NULL) {
            cvm_decref(vm, cvm_from_obj(fn->defaults));
        }
        if (fn->kwdefaults != NULL) {
            cvm_decref(vm, cvm_from_obj(fn->kwdefaults));
        }
        if (fn->closure != NULL) {
            cvm_decref(vm, cvm_from_obj(fn->closure));
        }
        if (fn->direct_captures != NULL) {
            cvm_decref(vm, cvm_from_obj(fn->direct_captures));
        }
        if (fn->attrs != NULL) {
            cvm_decref(vm, cvm_from_obj(fn->attrs));
        }
        if (fn->globals_obj != CVM_UNBOUND) {
            cvm_decref(vm, fn->globals_obj);
        }
        cvm_decref(vm, fn->name);
        break;
    }
    case CVM_OBJ_GEN:
    case CVM_OBJ_COROUTINE:
    case CVM_OBJ_ASYNC_GEN:
        cvm_gen_dealloc(vm, (CvmGenerator *)h);
        break;
    case CVM_OBJ_CELL: {
        CvmCell *cell = (CvmCell *)h;
        if (cell->val != CVM_UNBOUND) {
            cvm_decref(vm, cell->val);
        }
        break;
    }
    case CVM_OBJ_MAPPINGPROXY: {
        CvmMappingProxy *mp = (CvmMappingProxy *)h;
        if (mp->mapping != CVM_UNBOUND) {
            cvm_decref(vm, mp->mapping);
        }
        break;
    }
    case CVM_OBJ_EXC: {
        CvmException *exc = (CvmException *)h;
        if (exc->exc_type != NULL) cvm_decref(vm, cvm_from_obj(exc->exc_type));
        if (exc->args != NULL)     cvm_decref(vm, cvm_from_obj(exc->args));
        cvm_decref(vm, exc->tb);
        cvm_decref(vm, exc->cause);
        cvm_decref(vm, exc->context);
        cvm_decref(vm, exc->stop_val);
        if (exc->dict != NULL) cvm_decref(vm, cvm_from_obj(exc->dict));
        break;
    }
    case CVM_OBJ_TRACEBACK: {
        CvmTraceback *tb = (CvmTraceback *)h;
        cvm_decref(vm, tb->tb_next);
        cvm_decref(vm, tb->tb_funcname);
        cvm_decref(vm, tb->tb_filename);
        cvm_decref(vm, tb->code);
        if (tb->tb_globals != CVM_UNBOUND) cvm_decref(vm, tb->tb_globals);
        if (tb->tb_locals != CVM_UNBOUND) cvm_decref(vm, tb->tb_locals);
        break;
    }
    case CVM_OBJ_FRAME: {
        CvmFrameObj *fr = (CvmFrameObj *)h;
        if (fr->code != CVM_UNBOUND) cvm_decref(vm, fr->code);
        if (fr->globals != CVM_UNBOUND) cvm_decref(vm, fr->globals);
        if (fr->locals != CVM_UNBOUND) cvm_decref(vm, fr->locals);
        if (fr->back != CVM_UNBOUND) cvm_decref(vm, fr->back);
        break;
    }
    case CVM_OBJ_TYPE:
        cvm_type_dealloc(vm, (CvmType *)h);
        break;
    case CVM_OBJ_INSTANCE:
        if (CVM_UNLIKELY((h->flags & CVM_FLAG_HAS_ID_HASH) != 0)) {
            cvm_id_hash_remove(vm, h);
        }
        cvm_instance_dealloc(vm, (CvmInstance *)h);
        break;
    case CVM_OBJ_BOUND_METHOD: {
        CvmBoundMethod *bm = (CvmBoundMethod *)h;
        cvm_decref(vm, bm->func);
        cvm_decref(vm, bm->self);
        break;
    }
    case CVM_OBJ_PROPERTY: {
        CvmProperty *p = (CvmProperty *)h;
        cvm_decref(vm, p->fget);
        cvm_decref(vm, p->fset);
        cvm_decref(vm, p->fdel);
        cvm_decref(vm, p->doc);
        cvm_decref(vm, p->owner);
        break;
    }
    case CVM_OBJ_MEMBER_DESCR: {
        CvmMemberDescr *m = (CvmMemberDescr *)h;
        cvm_decref(vm, m->name);
        break;
    }
    case CVM_OBJ_STATICMETHOD:
        cvm_decref(vm, ((CvmStaticMethod *)h)->callable);
        break;
    case CVM_OBJ_CLASSMETHOD:
        cvm_decref(vm, ((CvmClassMethod *)h)->callable);
        break;
    case CVM_OBJ_SUPER: {
        CvmSuper *sup = (CvmSuper *)h;
        if (sup->this_class != NULL) cvm_decref(vm, cvm_from_obj(sup->this_class));
        if (sup->obj != CVM_UNBOUND) cvm_decref(vm, sup->obj);
        if (sup->obj_type != NULL) cvm_decref(vm, cvm_from_obj(sup->obj_type));
        break;
    }
    case CVM_OBJ_WEAKREF:
        cvm_weakref_dealloc(vm, (CvmWeakRef *)h);
        break;
    case CVM_OBJ_MODULE: {
        CvmModule *m = (CvmModule *)h;
        cvm_weakrefs_fire_for(vm, h);
        cvm_decref(vm, m->name);
        if (m->dict != NULL) cvm_decref(vm, cvm_from_obj(m->dict));
        break;
    }
    default:
        break;
    }

    cvm_raw_free(&vm->alloc, raw_ptr, cls, total_bytes);
}

/* --- Constructors & Core Object Operations --- */

/* Fast 64-bit bit-mix string hash (cached on heap CvmString at creation;
 * SSTR values mix their tagged bits directly in cvm_val_hash). Also reports
 * whether every byte is ASCII in the same pass over the data. */
static uint32_t fnv1a_bytes_ex(const char *s, uint32_t len, bool *ascii_out) {
    uint64_t h = 0xcbf29ce484222325ULL ^ (uint64_t)len;
    bool ascii = true;
    while (len >= 8) {
        uint64_t w;
        memcpy(&w, s, 8);
        if (ascii && (w & 0x8080808080808080ULL) != 0) ascii = false;
        h ^= w;
        h *= 0xbf58476d1ce4e5b9ULL;
        h ^= h >> 27;
        s += 8;
        len -= 8;
    }
    if (len > 0) {
        uint64_t w = 0;
        for (uint32_t i = 0; i < len; i++) {
            w |= (uint64_t)(uint8_t)s[i] << (8U * i);
            if (((uint8_t)s[i] & 0x80U) != 0) ascii = false;
        }
        h ^= w;
        h *= 0xbf58476d1ce4e5b9ULL;
        h ^= h >> 27;
    }
    h ^= h >> 33;
    *ascii_out = ascii;
    return (uint32_t)h;
}

static uint32_t fnv1a_bytes(const char *s, uint32_t len) {
    bool ascii = true;
    return fnv1a_bytes_ex(s, len, &ascii);
}

static bool is_ascii_bytes(const char *s, uint32_t len) {
    uint32_t i = 0;
#if defined(__AVX2__)
    while (i + 32U <= len) {
        __m256i v = _mm256_loadu_si256((const __m256i *)(const void *)(s + i));
        if (_mm256_movemask_epi8(v) != 0) {
            return false;
        }
        i += 32U;
    }
#endif
    while (i + 8U <= len) {
        uint64_t w;
        memcpy(&w, s + i, 8U);
        if ((w & 0x8080808080808080ULL) != 0) {
            return false;
        }
        i += 8U;
    }
    for (; i < len; i++) {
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
    if (cvm_is_obj(v)) {
        const CvmObjHeader *h = cvm_as_obj(v);
        if (h->kind == CVM_OBJ_INT64) {
            *out = ((const CvmInt64 *)h)->val;
            return true;
        }
        if (h->kind == CVM_OBJ_BIGINT) {
            return cvm_bigint_to_i64((const CvmBigInt *)h, out);
        }
        if (h->kind == CVM_OBJ_INSTANCE) {
            const CvmInstance *inst = (const CvmInstance *)h;
            if (inst->base_val != CVM_UNBOUND) {
                return cvm_val_as_i64(inst->base_val, out);
            }
        }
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
    if (len <= 7U && is_ascii_bytes(s, len)) {
        return cvm_from_sstr(s, (uint8_t)len);
    }
    bool ascii = true;
    uint32_t h = fnv1a_bytes_ex(s, len, &ascii);
    size_t total = sizeof(CvmString) + (size_t)len + 1U;
    uint8_t cls = 0;
    CvmString *ps = (CvmString *)cvm_raw_alloc(&vm->alloc, total, &cls);
    cvm_hdr_init(&ps->hdr, CVM_OBJ_STRING, 0, cls, 0);
    ps->hash = h;
    ps->len = len;
    ps->cp_len = ascii ? len : UINT32_MAX;
    ps->ascii = ascii ? 1 : 0;
    if (len > 0) {
        memcpy(ps->data, s, len);
    }
    ps->data[len] = '\0';
    return cvm_from_obj(ps);
}

CvmValue cvm_string_new_ascii(CvmVM *vm, const char *s, uint32_t len) {
    if (len <= 7U) {
        return cvm_from_sstr(s, (uint8_t)len);
    }
    size_t total = sizeof(CvmString) + (size_t)len + 1U;
    uint8_t cls = 0;
    CvmString *ps = (CvmString *)cvm_raw_alloc(&vm->alloc, total, &cls);
    cvm_hdr_init(&ps->hdr, CVM_OBJ_STRING, 0, cls, 0);
    ps->hash = fnv1a_bytes(s, len);
    ps->len = len;
    ps->cp_len = len;
    ps->ascii = 1;
    memcpy(ps->data, s, len);
    ps->data[len] = '\0';
    return cvm_from_obj(ps);
}

CvmValue cvm_string_alloc_uninit(CvmVM *vm, uint32_t len, char **out_data) {
    size_t total = sizeof(CvmString) + (size_t)len + 1U;
    uint8_t cls = 0;
    CvmString *ps = (CvmString *)cvm_raw_alloc(&vm->alloc, total, &cls);
    cvm_hdr_init(&ps->hdr, CVM_OBJ_STRING, 0, cls, 0);
    ps->hash = 0;
    ps->len = len;
    ps->cp_len = len; /* recomputed in finalize */
    ps->ascii = 1; /* recomputed in finalize */
    ps->data[len] = '\0';
    *out_data = ps->data;
    return cvm_from_obj(ps);
}

void cvm_string_finalize(CvmValue v) {
    CvmString *ps = (CvmString *)cvm_as_obj(v);
    ps->data[ps->len] = '\0';
    bool ascii = true;
    ps->hash = fnv1a_bytes_ex(ps->data, ps->len, &ascii);
    ps->cp_len = ascii ? ps->len : UINT32_MAX;
    ps->ascii = ascii ? 1 : 0;
}

static bool extract_str_view(CvmValue v, char tmp[8], const char **out_ptr, uint32_t *out_len) {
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
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((const CvmInstance *)cvm_as_obj(v))->base_val;
        if (bv != CVM_UNBOUND) return extract_str_view(bv, tmp, out_ptr, out_len);
    }
    return false;
}

CvmValue cvm_string_concat(CvmVM *vm, CvmValue a, CvmValue b) {
    char ta[8], tb[8];
    const char *pa = NULL, *pb = NULL;
    uint32_t la = 0, lb = 0;
    if (!extract_str_view(a, ta, &pa, &la) || !extract_str_view(b, tb, &pb, &lb)) {
        cvm_set_exception(vm, "TypeError", "can only concatenate str to str");
        return CVM_UNBOUND;
    }
    uint32_t total = la + lb;
    if (total <= 7U) {
        char buf[8];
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
    bool ascii = (is_ascii_bytes(pa, la) && is_ascii_bytes(pb, lb));
    ps->cp_len = ascii ? total : UINT32_MAX;
    ps->ascii = ascii ? 1 : 0;
    ps->hash = fnv1a_bytes(ps->data, total);
    return cvm_from_obj(ps);
}

CvmTuple *cvm_tuple_new(CvmVM *vm, uint32_t len) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmTuple) + (size_t)len * sizeof(CvmValue);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmTuple *t = (CvmTuple *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&t->hdr, CVM_OBJ_TUPLE, 0, cls, 0);
    t->len = len;
    for (uint32_t i = 0; i < len; i++) {
        t->items[i] = CVM_NONE;
    }
    /* An empty tuple is trivially atomic: it can never close a cycle. */
    if (len > 0) {
        cvm_gc_track(vm, &t->hdr);
    }
    return t;
}

/* Items-aware constructor: computes GC participation once from the final
 * items (which are never mutated after publication) instead of the
 * list/unlist churn of cvm_tuple_new + cvm_tuple_finalize_gc.
 * Steals the item references. */
CvmTuple *cvm_tuple_new_items(CvmVM *vm, const CvmValue *items, uint32_t len) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmTuple) + (size_t)len * sizeof(CvmValue);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmTuple *t = (CvmTuple *)cvm_gc_to_obj(gc);
    bool has_obj = false;
    bool needs_gc = false;
    for (uint32_t i = 0; i < len; i++) {
        CvmValue it = items[i];
        t->items[i] = it;
        if (cvm_is_obj(it)) {
            has_obj = true;
            if (!cvm_value_is_gc_leaf(it)) needs_gc = true;
        }
    }
    uint8_t flags = 0;
    if (has_obj) flags |= (uint8_t)CVM_FLAG_HAS_OBJ_ITEMS;
    cvm_hdr_init(&t->hdr, CVM_OBJ_TUPLE, flags, cls, 0);
    t->len = len;
    if (needs_gc) {
        cvm_gc_track(vm, &t->hdr); /* sets GC_TRACKED and links the GC head */
    }
    return t;
}

bool cvm_value_is_gc_leaf(CvmValue v) {
    if (!cvm_is_obj(v)) {
        return true; /* SMI / singleton / inline short string */
    }
    switch ((CvmObjKind)cvm_as_obj(v)->kind) {
    case CVM_OBJ_FLOAT:
    case CVM_OBJ_INT64:
    case CVM_OBJ_BIGINT:
    case CVM_OBJ_STRING:
    case CVM_OBJ_BYTES:
        return true;
    case CVM_OBJ_TUPLE:
        /* A GC-unlisted tuple is acyclic by construction invariant (tuples
         * are immutable after publication), so it is a GC leaf. */
        return (cvm_as_obj(v)->flags & CVM_FLAG_GC_TRACKED) == 0;
    default:
        return false;
    }
}

void cvm_tuple_finalize_gc(CvmVM *vm, CvmTuple *t) {
    if ((t->hdr.flags & CVM_FLAG_GC_TRACKED) == 0) {
        return;
    }
    uint32_t n = t->len;
    bool has_obj = false;
    for (uint32_t i = 0; i < n; i++) {
        CvmValue item = t->items[i];
        if (cvm_is_obj(item)) {
            if (!cvm_value_is_gc_leaf(item)) {
                return; /* may participate in a cycle: keep as a GC candidate */
            }
            has_obj = true;
        }
    }
    if (has_obj) {
        t->hdr.flags |= CVM_FLAG_HAS_OBJ_ITEMS;
    }
    cvm_gc_untrack(vm, &t->hdr);
}

CvmList *cvm_list_new(CvmVM *vm, uint32_t cap) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmList);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmList *lst = (CvmList *)cvm_gc_to_obj(gc);
    uint8_t bcls = CVM_SLAB_HEAP_CLS;
    CvmValue *items = NULL;
    if (cap > 0) {
        size_t nbytes = (size_t)cap * sizeof(CvmValue);
        if (cap <= 32U) {
            items = (CvmValue *)cvm_slab_alloc_buf(vm, nbytes, &bcls);
        } else {
            items = (CvmValue *)malloc(nbytes);
            if (items == NULL) abort();
        }
    }
    cvm_hdr_init(&lst->hdr, CVM_OBJ_LIST, 0, cls, bcls);
    lst->len = 0;
    lst->cap = cap;
    lst->items = items;
    cvm_gc_track(vm, &lst->hdr);
    return lst;
}

void cvm_list_grow(CvmVM *vm, CvmList *lst, uint32_t min_cap) {
    if (min_cap <= lst->cap) return;
    uint32_t new_cap = (lst->cap == 0) ? 4U : (lst->cap * 2U);
    if (new_cap < min_cap) new_cap = min_cap;
    uint8_t old_cls = cvm_list_buf_cls(lst);
    size_t new_bytes = (size_t)new_cap * sizeof(CvmValue);
    if (old_cls == CVM_SLAB_HEAP_CLS && new_cap > 32U) {
        CvmValue *ni = (CvmValue *)realloc(lst->items, new_bytes);
        if (ni == NULL) abort();
        lst->items = ni;
        lst->cap = new_cap;
        return;
    }
    uint8_t new_cls = CVM_SLAB_HEAP_CLS;
    CvmValue *ni = NULL;
    if (new_cap <= 32U) {
        ni = (CvmValue *)cvm_slab_alloc_buf(vm, new_bytes, &new_cls);
    } else {
        ni = (CvmValue *)malloc(new_bytes);
        if (ni == NULL) abort();
    }
    if (lst->len > 0 && lst->items != NULL) {
        memcpy(ni, lst->items, (size_t)lst->len * sizeof(CvmValue));
    }
    cvm_slab_free_buf(vm, lst->items, old_cls);
    lst->items = ni;
    lst->cap = new_cap;
    cvm_list_set_buf_cls(lst, new_cls);
}

void cvm_list_clear(CvmVM *vm, CvmList *lst) {
    if (lst == NULL) return;
    CvmValue *items = lst->items;
    uint32_t n = lst->len;
    uint8_t bcls = cvm_list_buf_cls(lst);
    lst->items = NULL;
    lst->len = 0;
    lst->cap = 0;
    cvm_list_set_buf_cls(lst, CVM_SLAB_HEAP_CLS);
    for (uint32_t i = 0; i < n; i++) {
        if (cvm_is_obj(items[i])) {
            cvm_decref(vm, items[i]);
        }
    }
    cvm_slab_free_buf(vm, items, bcls);
}

void cvm_list_append(CvmVM *vm, CvmList *lst, CvmValue v) {
    if (lst->len == lst->cap) {
        cvm_list_grow(vm, lst, lst->len + 1U);
    }
    cvm_incref(v);
    lst->items[lst->len++] = v;
}

uint32_t cvm_val_hash(CvmValue v) {
    if (cvm_is_smi(v)) {
        return cvm_py_hash_i64_u32(cvm_as_smi(v));
    }
    if (v == CVM_FALSE) {
        return cvm_val_hash(cvm_from_smi(0));
    }
    if (v == CVM_TRUE) {
        return cvm_val_hash(cvm_from_smi(1));
    }
    if (cvm_is_sstr(v)) {
        uint64_t x = (uint64_t)v;
        x ^= x >> 33;
        x *= 0xff51afd7ed558ccdULL;
        x ^= x >> 33;
        return (uint32_t)x;
    }
    if (cvm_is_imm(v)) {
        return (uint32_t)(v * 2654435761ULL);
    }
    const CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_STRING) {
        return ((const CvmString *)h)->hash;
    }
    if (h->kind == CVM_OBJ_BYTES) {
        return cvm_bytes_hash((CvmBytes *)h);
    }
    if (h->kind == CVM_OBJ_INSTANCE) {
        const CvmInstance *inst = (const CvmInstance *)h;
        if (inst->base_val != CVM_UNBOUND) {
            return cvm_val_hash(inst->base_val);
        }
    }
    if (h->kind == CVM_OBJ_WEAKREF) {
        return ((const CvmWeakRef *)h)->hash;
    }
    if (h->kind == CVM_OBJ_INT64) {
        return cvm_py_hash_i64_u32(((const CvmInt64 *)h)->val);
    }
    if (h->kind == CVM_OBJ_BIGINT) {
        return cvm_bigint_hash((const CvmBigInt *)h);
    }
    if (h->kind == CVM_OBJ_TUPLE) {
        return cvm_tuple_hash((const CvmTuple *)h);
    }
    if (h->kind == CVM_OBJ_FROZENSET) {
        return cvm_frozenset_hash((CvmSet *)h);
    }
    if (h->kind == CVM_OBJ_FLOAT) {
        double d = ((const CvmFloat *)h)->val;
        int64_t iv = (int64_t)d;
        if ((double)iv == d && cvm_smi_fits(iv)) {
            return cvm_val_hash(cvm_from_smi(iv));
        }
        uint64_t bits = 0;
        memcpy(&bits, &d, sizeof(bits));
        bits ^= bits >> 33;
        bits *= 0xff51afd7ed558ccdULL;
        return (uint32_t)(bits ^ (bits >> 33));
    }
    return (uint32_t)((uintptr_t)h >> 3);
}

static bool cvm_val_str_view_ref(CvmValue v, CvmValue *out) {
    while (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((const CvmInstance *)cvm_as_obj(v))->base_val;
        if (bv == CVM_UNBOUND) return false;
        v = bv;
    }
    *out = v;
    return cvm_is_sstr(v) ||
           (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_STRING);
}

static bool cvm_val_sstr_eq_heap(CvmValue sv, const CvmString *hs) {
    uint32_t len = cvm_sstr_len(sv);
    if (len != hs->len) return false;
    for (uint32_t i = 0; i < len; i++) {
        if ((uint8_t)(sv >> (8U + i * 8U)) != (uint8_t)hs->data[i]) return false;
    }
    return true;
}

bool cvm_val_equal(CvmValue a, CvmValue b) {
    if (a == b) {
        if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT) {
            double d = ((const CvmFloat *)cvm_as_obj(a))->val;
            return d == d; /* NaN != NaN */
        }
        return true;
    }
    if (cvm_is_int_like(a) && cvm_is_int_like(b)) {
        return cvm_int_cmp(a, b) == 0;
    }
    /* Int vs Float equality */
    if (cvm_is_int_like(a) && cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_FLOAT) {
        return cvm_int_to_double(a) == ((const CvmFloat *)cvm_as_obj(b))->val;
    }
    if (cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_FLOAT && cvm_is_int_like(b)) {
        return ((const CvmFloat *)cvm_as_obj(a))->val == cvm_int_to_double(b);
    }
    CvmValue sa = CVM_UNBOUND, sb = CVM_UNBOUND;
    if (cvm_val_str_view_ref(a, &sa) && cvm_val_str_view_ref(b, &sb)) {
        if (sa == sb) return true;
        bool a_sstr = cvm_is_sstr(sa);
        bool b_sstr = cvm_is_sstr(sb);
        if (a_sstr && b_sstr) return false;
        if (a_sstr) return cvm_val_sstr_eq_heap(sa, (const CvmString *)cvm_as_obj(sb));
        if (b_sstr) return cvm_val_sstr_eq_heap(sb, (const CvmString *)cvm_as_obj(sa));
        const CvmString *ha = (const CvmString *)cvm_as_obj(sa);
        const CvmString *hb = (const CvmString *)cvm_as_obj(sb);
        return ha->len == hb->len &&
               (ha->len == 0 || memcmp(ha->data, hb->data, ha->len) == 0);
    }
    if (cvm_is_obj(a) && cvm_is_obj(b)) {
        const CvmObjHeader *ha = cvm_as_obj(a);
        const CvmObjHeader *hb = cvm_as_obj(b);
        if (ha->kind == CVM_OBJ_FLOAT && hb->kind == CVM_OBJ_FLOAT) {
            return ((const CvmFloat *)ha)->val == ((const CvmFloat *)hb)->val;
        }
        if (ha->kind == CVM_OBJ_BOUND_METHOD && hb->kind == CVM_OBJ_BOUND_METHOD) {
            const CvmBoundMethod *ma = (const CvmBoundMethod *)ha;
            const CvmBoundMethod *mb = (const CvmBoundMethod *)hb;
            return cvm_val_equal(ma->self, mb->self) && cvm_val_equal(ma->func, mb->func);
        }
        const uint8_t *ba = NULL, *bb = NULL;
        uint32_t bla = 0, blb = 0;
        if (cvm_bytes_view(a, &ba, &bla) && cvm_bytes_view(b, &bb, &blb)) {
            return bla == blb && (bla == 0 || memcmp(ba, bb, bla) == 0);
        }
        if (ha->kind == CVM_OBJ_INSTANCE && ((const CvmInstance *)ha)->base_val != CVM_UNBOUND) {
            return cvm_val_equal(((const CvmInstance *)ha)->base_val, b);
        }
        if (hb->kind == CVM_OBJ_INSTANCE && ((const CvmInstance *)hb)->base_val != CVM_UNBOUND) {
            return cvm_val_equal(a, ((const CvmInstance *)hb)->base_val);
        }
        if (ha->kind == CVM_OBJ_TUPLE && hb->kind == CVM_OBJ_TUPLE) {
            const CvmTuple *t1 = (const CvmTuple *)ha;
            const CvmTuple *t2 = (const CvmTuple *)hb;
            if (t1->len != t2->len) return false;
            for (uint32_t i = 0; i < t1->len; i++) {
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
        if (ha->kind == CVM_OBJ_DICT && hb->kind == CVM_OBJ_DICT) {
            return cvm_dict_equal((CvmDict *)ha, (CvmDict *)hb);
        }
        if ((ha->kind == CVM_OBJ_SET || ha->kind == CVM_OBJ_FROZENSET) &&
            (hb->kind == CVM_OBJ_SET || hb->kind == CVM_OBJ_FROZENSET)) {
            return cvm_set_equal((const CvmSet *)ha, (const CvmSet *)hb);
        }
    }
    return false;
}

#if defined(__clang__)
[[clang::preserve_most]]
#endif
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
    case CVM_OBJ_INT64:     return ((const CvmInt64 *)h)->val != 0;
    case CVM_OBJ_BIGINT:    return ((const CvmBigInt *)h)->len != 0;
    case CVM_OBJ_FLOAT:     return ((const CvmFloat *)h)->val != 0.0;
    case CVM_OBJ_STRING:     return ((const CvmString *)h)->len != 0;
    case CVM_OBJ_BYTES:      return ((const CvmBytes *)h)->len != 0;
    case CVM_OBJ_BYTEARRAY:  return ((const CvmByteArray *)h)->len != 0;
    case CVM_OBJ_MEMORYVIEW: return ((const CvmMemoryView *)h)->len != 0;
    case CVM_OBJ_INSTANCE:
        if (((const CvmInstance *)h)->base_val != CVM_UNBOUND) {
            return cvm_val_truthy(((const CvmInstance *)h)->base_val);
        }
        return true;
    case CVM_OBJ_TUPLE:     return ((const CvmTuple *)h)->len != 0;
    case CVM_OBJ_LIST:      return ((const CvmList *)h)->len != 0;
    case CVM_OBJ_DEQUE:     return ((const CvmDeque *)h)->len != 0;
    case CVM_OBJ_DICT:      return ((const CvmDict *)h)->count != 0;
    case CVM_OBJ_DICT_VIEW: return ((const CvmDictView *)h)->dict->count != 0;
    case CVM_OBJ_SET:
    case CVM_OBJ_FROZENSET: return ((const CvmSet *)h)->count != 0;
    case CVM_OBJ_RANGE:     return cvm_range_len((const CvmRange *)h) != 0;
    case CVM_OBJ_WEAKREF: {
        const CvmWeakRef *wr = (const CvmWeakRef *)h;
        if (!wr->is_proxy) return true;
        if (wr->referent == CVM_UNBOUND) return false;
        return cvm_val_truthy(wr->referent);
    }
    default:                return true;
    }
}

CvmCell *cvm_cell_new(CvmVM *vm, CvmValue initial_val) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmCell);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmCell *cell = (CvmCell *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&cell->hdr, CVM_OBJ_CELL, 0, cls, 0);
    cell->val = initial_val;
    if (initial_val != CVM_UNBOUND) cvm_incref(initial_val);
    cvm_gc_track(vm, &cell->hdr);
    return cell;
}

CvmMappingProxy *cvm_mappingproxy_new(CvmVM *vm, CvmValue mapping) {
    size_t total = sizeof(CvmGCHead) + sizeof(CvmMappingProxy);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmMappingProxy *mp = (CvmMappingProxy *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&mp->hdr, CVM_OBJ_MAPPINGPROXY, 0, cls, 0);
    mp->mapping = mapping;
    if (mapping != CVM_UNBOUND) cvm_incref(mapping);
    cvm_gc_track(vm, &mp->hdr);
    return mp;
}

CvmFunc *cvm_func_new_ex(CvmVM *vm, CvmCodeObject *code, CvmDict *globals, CvmValue name,
                         CvmTuple *defaults, CvmDict *kwdefaults,
                         CvmTuple *closure, CvmTuple *direct_captures) {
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
    fn->defaults = defaults;
    fn->kwdefaults = kwdefaults;
    fn->closure = closure;
    fn->direct_captures = direct_captures;
    fn->attrs = NULL;
    fn->globals_obj = CVM_UNBOUND;
    if (code != NULL) cvm_incref(cvm_from_obj(code));
    if (globals != NULL) cvm_incref(cvm_from_obj(globals));
    if (defaults != NULL) cvm_incref(cvm_from_obj(defaults));
    if (kwdefaults != NULL) cvm_incref(cvm_from_obj(kwdefaults));
    if (closure != NULL) cvm_incref(cvm_from_obj(closure));
    if (direct_captures != NULL) cvm_incref(cvm_from_obj(direct_captures));
    cvm_incref(name);
    cvm_gc_track(vm, &fn->hdr);
    return fn;
}

CvmFunc *cvm_func_new(CvmVM *vm, CvmCodeObject *code, CvmDict *globals, CvmValue name) {
    return cvm_func_new_ex(vm, code, globals, name, NULL, NULL, NULL, NULL);
}

enum {
    CVM_MAX_IMMORTALS = 65536,
};

void cvm_immortalize(CvmVM *vm, CvmObjHeader *h) {
    if (vm == NULL || h == NULL || (h->refcnt & CVM_OBJ_IMMORTAL) != 0) {
        return;
    }
    if (vm->immortals_len >= CVM_MAX_IMMORTALS) {
        return;
    }
    if (vm->immortals_len == vm->immortals_cap) {
        uint32_t new_cap = (vm->immortals_cap == 0) ? 256U : (vm->immortals_cap * 2U);
        if (new_cap > CVM_MAX_IMMORTALS) {
            new_cap = CVM_MAX_IMMORTALS;
        }
        CvmObjHeader **nb = (CvmObjHeader **)realloc(vm->immortals,
                                                     (size_t)new_cap * sizeof(CvmObjHeader *));
        if (nb == NULL) {
            abort();
        }
        vm->immortals = nb;
        vm->immortals_cap = new_cap;
    }
    h->refcnt |= CVM_OBJ_IMMORTAL;
    if (cvm_kind_is_gc(h->kind) && (h->flags & CVM_FLAG_GC_TRACKED) != 0) {
        cvm_gc_untrack(vm, h);
    }
    vm->immortals[vm->immortals_len++] = h;
}

/* Pass 1 of immortal teardown, split from the free pass so the VM
 * destroy sweep can run between them: after immortal outgoing refs are
 * released (and unreachable mortals collected), surviving mortals may
 * still reference immortals, which must remain allocated (with the
 * IMMORTAL bit set, making decrefs no-ops) until the sweep is done. */
void cvm_immortals_release_refs(CvmVM *vm) {
    if (vm == NULL || vm->immortals == NULL) {
        return;
    }
    uint32_t n = vm->immortals_len;

    /* Pass 1: release all outgoing references while every immortal object
     * remains allocated with CVM_OBJ_IMMORTAL set (so cross-decrefs between
     * immortal siblings are safe no-ops while mortal children are freed). */
    for (uint32_t i = 0; i < n; i++) {
        CvmObjHeader *h = vm->immortals[i];
        switch ((CvmObjKind)h->kind) {
        case CVM_OBJ_TYPE:
            cvm_type_dealloc(vm, (CvmType *)h);
            break;
        case CVM_OBJ_INSTANCE:
            cvm_instance_dealloc(vm, (CvmInstance *)h);
            break;
        case CVM_OBJ_TUPLE: {
            CvmTuple *t = (CvmTuple *)h;
            uint32_t len = ((const CvmTuple *)h)->len;
            for (uint32_t j = 0; j < len; j++) {
                CvmValue v = t->items[j];
                t->items[j] = CVM_NONE;
                if (cvm_is_obj(v)) {
                    cvm_decref(vm, v);
                }
            }
            break;
        }
        case CVM_OBJ_BUILTIN_FN: {
            CvmBuiltinFn *bf = (CvmBuiltinFn *)h;
            CvmValue nm = bf->name;
            bf->name = CVM_NONE;
            cvm_decref(vm, nm);
            if (bf->module != CVM_UNBOUND) {
                CvmValue mv = bf->module;
                bf->module = CVM_UNBOUND;
                cvm_decref(vm, mv);
            }
            break;
        }
        case CVM_OBJ_METHOD_DESCR: {
            CvmMethodDescr *md = (CvmMethodDescr *)h;
            CvmValue nm = md->name;
            md->name = CVM_NONE;
            cvm_decref(vm, nm);
            break;
        }
        case CVM_OBJ_MEMBER_DESCR: {
            CvmMemberDescr *md = (CvmMemberDescr *)h;
            CvmValue nm = md->name;
            md->name = CVM_NONE;
            cvm_decref(vm, nm);
            break;
        }
        case CVM_OBJ_MODULE: {
            CvmModule *m = (CvmModule *)h;
            if (m->dict != NULL) {
                CvmDict *d = m->dict;
                m->dict = NULL;
                cvm_decref(vm, cvm_from_obj(d));
            }
            CvmValue nm = m->name;
            m->name = CVM_NONE;
            cvm_decref(vm, nm);
            break;
        }
        default:
            break;
        }
    }

    while (cvm_gc_collect(vm) > 0) {}
}

void cvm_immortals_free(CvmVM *vm) {
    if (vm == NULL || vm->immortals == NULL) {
        return;
    }
    uint32_t n = vm->immortals_len;

    /* Pass 2: unmark and free every immortal object itself. */
    for (uint32_t i = 0; i < n; i++) {
        CvmObjHeader *h = vm->immortals[i];
        h->refcnt = 1U;
        cvm_decref(vm, cvm_from_obj(h));
    }

    free(vm->immortals);
    vm->immortals = NULL;
    vm->immortals_len = 0;
    vm->immortals_cap = 0;
}

void cvm_immortals_destroy(CvmVM *vm) {
    cvm_immortals_release_refs(vm);
    cvm_immortals_free(vm);
}

enum {
    CVM_INTERN_MAX = 32768U,
    CVM_INTERN_INIT_CAP = 2048U,
};

static void cvm_intern_table_grow(CvmVM *vm) {
    uint32_t new_cap = (vm->intern_cap == 0) ? CVM_INTERN_INIT_CAP : (vm->intern_cap * 2U);
    CvmString **nt = (CvmString **)calloc((size_t)new_cap, sizeof(CvmString *));
    if (nt == NULL) {
        abort();
    }
    uint32_t mask = new_cap - 1U;
    if (vm->intern_table != NULL) {
        for (uint32_t i = 0; i < vm->intern_cap; i++) {
            CvmString *e = vm->intern_table[i];
            if (e != NULL) {
                uint32_t slot = e->hash & mask;
                while (nt[slot] != NULL) {
                    slot = (slot + 1U) & mask;
                }
                nt[slot] = e;
            }
        }
        free(vm->intern_table);
    }
    vm->intern_table = nt;
    vm->intern_cap = new_cap;
}

CvmValue cvm_string_intern_take(CvmVM *vm, CvmValue s) {
    if (vm == NULL || !cvm_is_obj(s)) {
        return s;
    }
    CvmObjHeader *h = cvm_as_obj(s);
    if (h->kind != CVM_OBJ_STRING) {
        return s;
    }
    if ((h->flags & CVM_FLAG_INTERNED) != 0 && (h->refcnt & CVM_OBJ_IMMORTAL) != 0) {
        return s;
    }
    CvmString *ps = (CvmString *)h;
    if (vm->intern_cap > 0) {
        uint32_t mask = vm->intern_cap - 1U;
        uint32_t slot = ps->hash & mask;
        for (;;) {
            CvmString *e = vm->intern_table[slot];
            if (e == NULL) {
                break;
            }
            if (e == ps) {
                return s;
            }
            if (e->hash == ps->hash && e->len == ps->len &&
                (e->len == 0 || memcmp(e->data, ps->data, e->len) == 0)) {
                cvm_decref(vm, s);
                return cvm_from_obj(e);
            }
            slot = (slot + 1U) & mask;
        }
    }
    if (vm->intern_len >= CVM_INTERN_MAX) {
        return s;
    }
    /* Immortalize BEFORE inserting; if the global immortal cap is reached,
     * leave the string uninterned so teardown cannot dangle. */
    cvm_immortalize(vm, &ps->hdr);
    if ((ps->hdr.refcnt & CVM_OBJ_IMMORTAL) == 0) {
        return s;
    }
    if (vm->intern_cap == 0 || (vm->intern_len + 1U) * 2U > vm->intern_cap) {
        cvm_intern_table_grow(vm);
    }
    uint32_t mask = vm->intern_cap - 1U;
    uint32_t slot = ps->hash & mask;
    while (vm->intern_table[slot] != NULL) {
        slot = (slot + 1U) & mask;
    }
    ps->hdr.flags |= CVM_FLAG_INTERNED;
    vm->intern_table[slot] = ps;
    vm->intern_len++;
    return s;
}

void cvm_intern_table_destroy(CvmVM *vm) {
    if (vm == NULL) {
        return;
    }
    free(vm->intern_table);
    vm->intern_table = NULL;
    vm->intern_cap = 0;
    vm->intern_len = 0;
}
