//go:build cvm && cgo

#include "cvm_val.h"

#include <stdlib.h>

static inline CvmGCHead *gc_prev(const CvmGCHead *n) {
    return (CvmGCHead *)(n->gc_prev_gen & ~(uintptr_t)3U);
}

static inline uint32_t gc_gen(const CvmGCHead *n) {
    return (uint32_t)(n->gc_prev_gen & (uintptr_t)3U);
}

static inline void gc_set_prev_gen(CvmGCHead *n, CvmGCHead *prev, uint32_t gen) {
    n->gc_prev_gen = ((uintptr_t)prev & ~(uintptr_t)3U) | (uintptr_t)(gen & 3U);
}

static void gc_list_init(CvmGCHead *head, uint32_t gen) {
    head->gc_next = head;
    gc_set_prev_gen(head, head, gen);
}

static void gc_list_append(CvmGCHead *head, CvmGCHead *node, uint32_t gen) {
    CvmGCHead *tail = gc_prev(head);
    node->gc_next = head;
    gc_set_prev_gen(node, tail, gen);
    tail->gc_next = node;
    gc_set_prev_gen(head, node, gen);
}

static void gc_list_remove(CvmGCHead *node) {
    CvmGCHead *prev = gc_prev(node);
    CvmGCHead *next = node->gc_next;
    prev->gc_next = next;
    gc_set_prev_gen(next, prev, gc_gen(next));
    node->gc_next = NULL;
    node->gc_prev_gen = 0;
}

void cvm_gc_init(CvmVM *vm) {
    static const uint32_t kThresholds[CVM_GC_NUM_GENS] = { 700, 10, 10 };
    vm->gc.collecting = false;
    vm->gc.enabled = true;
    for (uint32_t g = 0; g < CVM_GC_NUM_GENS; g++) {
        gc_list_init(&vm->gc.gens[g].head, g);
        vm->gc.gens[g].count = 0;
        vm->gc.gens[g].threshold = kThresholds[g];
    }
}

void cvm_gc_track(CvmVM *vm, CvmObjHeader *h) {
    if ((h->flags & CVM_FLAG_GC_TRACKED) != 0) {
        return;
    }
    h->flags |= CVM_FLAG_GC_TRACKED;
    CvmGCHead *node = cvm_obj_to_gc(h);
    gc_list_append(&vm->gc.gens[0].head, node, 0);
    vm->gc.gens[0].count++;
}

void cvm_gc_untrack(CvmVM *vm, CvmObjHeader *h) {
    if ((h->flags & CVM_FLAG_GC_TRACKED) == 0) {
        return;
    }
    CvmGCHead *node = cvm_obj_to_gc(h);
    uint32_t gen = gc_gen(node);
    gc_list_remove(node);
    if (gen < CVM_GC_NUM_GENS && vm->gc.gens[gen].count > 0) {
        vm->gc.gens[gen].count--;
    }
    h->flags &= (uint8_t)~CVM_FLAG_GC_TRACKED;
}

/* --- Per-kind tp_traverse and tp_clear --- */

typedef void (*CvmVisitFn)(CvmValue child, void *ctx);

static void tp_traverse(CvmObjHeader *h, CvmVisitFn visit, void *ctx) {
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_TUPLE: {
        CvmTuple *t = (CvmTuple *)h;
        uint16_t n = h->aux;
        for (uint16_t i = 0; i < n; i++) {
            visit(t->items[i], ctx);
        }
        break;
    }
    case CVM_OBJ_LIST: {
        CvmList *lst = (CvmList *)h;
        for (uint32_t i = 0; i < lst->len; i++) {
            visit(lst->items[i], ctx);
        }
        break;
    }
    case CVM_OBJ_DICT: {
        CvmDict *d = (CvmDict *)h;
        for (uint32_t i = 0; i < d->cap; i++) {
            if (d->entries[i].state == 1) {
                visit(d->entries[i].key, ctx);
                visit(d->entries[i].val, ctx);
            }
        }
        break;
    }
    case CVM_OBJ_FUNC: {
        CvmFunc *fn = (CvmFunc *)h;
        if (fn->globals != NULL) {
            visit(cvm_from_obj(fn->globals), ctx);
        }
        break;
    }
    default:
        break;
    }
}

static void tp_clear(CvmVM *vm, CvmObjHeader *h) {
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_TUPLE: {
        CvmTuple *t = (CvmTuple *)h;
        uint16_t n = h->aux;
        for (uint16_t i = 0; i < n; i++) {
            CvmValue v = t->items[i];
            t->items[i] = CVM_NONE;
            cvm_decref(vm, v);
        }
        break;
    }
    case CVM_OBJ_LIST: {
        CvmList *lst = (CvmList *)h;
        CvmValue *items = lst->items;
        uint32_t len = lst->len;
        lst->items = NULL;
        lst->len = 0;
        lst->cap = 0;
        for (uint32_t i = 0; i < len; i++) {
            cvm_decref(vm, items[i]);
        }
        free(items);
        break;
    }
    case CVM_OBJ_DICT: {
        CvmDict *d = (CvmDict *)h;
        CvmDictEntry *entries = d->entries;
        uint32_t cap = d->cap;
        d->entries = NULL;
        d->cap = 0;
        d->count = 0;
        d->used = 0;
        for (uint32_t i = 0; i < cap; i++) {
            if (entries[i].state == 1) {
                cvm_decref(vm, entries[i].key);
                cvm_decref(vm, entries[i].val);
            }
        }
        free(entries);
        break;
    }
    case CVM_OBJ_FUNC: {
        CvmFunc *fn = (CvmFunc *)h;
        CvmDict *g = fn->globals;
        fn->globals = NULL;
        if (g != NULL) {
            cvm_decref(vm, cvm_from_obj(g));
        }
        break;
    }
    default:
        break;
    }
}

/* Open-addressing pointer -> candidate index map for O(N) trial deletion. */
typedef struct PtrMapEntry {
    CvmObjHeader *key;
    uint32_t      idx;
} PtrMapEntry;

typedef struct PtrMap {
    PtrMapEntry *slots;
    uint32_t     mask;
} PtrMap;

static uint32_t ptr_hash(const void *p) {
    uintptr_t x = (uintptr_t)p >> 3;
    x ^= x >> 17;
    x *= 0xbf58476d1ce4e5b9ULL;
    x ^= x >> 31;
    return (uint32_t)x;
}

static void ptr_map_put(PtrMap *m, CvmObjHeader *key, uint32_t idx) {
    uint32_t slot = ptr_hash(key) & m->mask;
    while (m->slots[slot].key != NULL) {
        slot = (slot + 1) & m->mask;
    }
    m->slots[slot].key = key;
    m->slots[slot].idx = idx;
}

static int64_t ptr_map_find(const PtrMap *m, CvmObjHeader *key) {
    uint32_t slot = ptr_hash(key) & m->mask;
    while (m->slots[slot].key != NULL) {
        if (m->slots[slot].key == key) {
            return (int64_t)m->slots[slot].idx;
        }
        slot = (slot + 1) & m->mask;
    }
    return -1;
}

typedef struct SubtractCtx {
    const PtrMap *map;
    int64_t      *gc_refs;
} SubtractCtx;

static void visit_subtract(CvmValue child, void *ctx) {
    if (!cvm_is_obj(child)) {
        return;
    }
    SubtractCtx *s = (SubtractCtx *)ctx;
    int64_t j = ptr_map_find(s->map, cvm_as_obj(child));
    if (j >= 0) {
        s->gc_refs[j]--;
    }
}

typedef struct MarkCtx {
    const PtrMap *map;
    uint8_t      *reachable;
    uint32_t     *queue;
    uint32_t     *qtail;
} MarkCtx;

static void visit_mark_reachable(CvmValue child, void *ctx) {
    if (!cvm_is_obj(child)) {
        return;
    }
    MarkCtx *mc = (MarkCtx *)ctx;
    int64_t j = ptr_map_find(mc->map, cvm_as_obj(child));
    if (j >= 0 && mc->reachable[j] == 0) {
        mc->reachable[j] = 1;
        mc->queue[(*mc->qtail)++] = (uint32_t)j;
    }
}

static uint64_t collect_generation(CvmVM *vm, uint32_t max_gen) {
    if (vm->gc.collecting) {
        return 0;
    }
    vm->gc.collecting = true;

    /* Count total candidates across generations [0 .. max_gen]. */
    uint32_t total = 0;
    for (uint32_t g = 0; g <= max_gen; g++) {
        CvmGCHead *head = &vm->gc.gens[g].head;
        for (CvmGCHead *n = head->gc_next; n != head; n = n->gc_next) {
            total++;
        }
    }
    if (total == 0) {
        vm->gc.collecting = false;
        return 0;
    }

    CvmObjHeader **objs = (CvmObjHeader **)malloc((size_t)total * sizeof(CvmObjHeader *));
    int64_t *gc_refs = (int64_t *)malloc((size_t)total * sizeof(int64_t));
    uint8_t *reachable = (uint8_t *)calloc(total, sizeof(uint8_t));
    uint32_t *queue = (uint32_t *)malloc((size_t)total * sizeof(uint32_t));
    uint32_t map_cap = 16;
    while (map_cap < total * 2) {
        map_cap <<= 1;
    }
    PtrMap pmap = {
        .slots = (PtrMapEntry *)calloc(map_cap, sizeof(PtrMapEntry)),
        .mask = map_cap - 1,
    };
    if (!objs || !gc_refs || !reachable || !queue || !pmap.slots) {
        abort();
    }

    uint32_t n = 0;
    for (uint32_t g = 0; g <= max_gen; g++) {
        CvmGCHead *head = &vm->gc.gens[g].head;
        for (CvmGCHead *node = head->gc_next; node != head; node = node->gc_next) {
            CvmObjHeader *h = cvm_gc_to_obj(node);
            objs[n] = h;
            gc_refs[n] = (int64_t)(h->refcnt & ~CVM_OBJ_IMMORTAL);
            ptr_map_put(&pmap, h, n);
            n++;
        }
    }

    /* Trial deletion: subtract internal references within the candidate set. */
    SubtractCtx sctx = { .map = &pmap, .gc_refs = gc_refs };
    for (uint32_t i = 0; i < n; i++) {
        tp_traverse(objs[i], visit_subtract, &sctx);
    }

    /* Mark roots (gc_refs > 0 or immortal) and transitive closure as reachable. */
    uint32_t qhead = 0, qtail = 0;
    for (uint32_t i = 0; i < n; i++) {
        if (gc_refs[i] > 0 || (objs[i]->refcnt & CVM_OBJ_IMMORTAL) != 0) {
            reachable[i] = 1;
            queue[qtail++] = i;
        }
    }
    MarkCtx mctx = { .map = &pmap, .reachable = reachable, .queue = queue, .qtail = &qtail };
    while (qhead < qtail) {
        uint32_t cur = queue[qhead++];
        tp_traverse(objs[cur], visit_mark_reachable, &mctx);
    }

    /* Partition reachable (promote to target_gen) vs. unreachable. */
    uint32_t target_gen = (max_gen + 1 < CVM_GC_NUM_GENS) ? (max_gen + 1) : (CVM_GC_NUM_GENS - 1);
    uint32_t unreach_cnt = 0;
    for (uint32_t i = 0; i < n; i++) {
        if (reachable[i]) {
            CvmGCHead *node = cvm_obj_to_gc(objs[i]);
            uint32_t old_gen = gc_gen(node);
            if (old_gen != target_gen) {
                gc_list_remove(node);
                if (vm->gc.gens[old_gen].count > 0) vm->gc.gens[old_gen].count--;
                gc_list_append(&vm->gc.gens[target_gen].head, node, target_gen);
                vm->gc.gens[target_gen].count++;
            }
        } else {
            unreach_cnt++;
        }
    }

    /*
     * Safe three-pass teardown of unreachable cycle members:
     *   Pass 1: untrack & pin refcounts so no peer can be freed mid-clear.
     *   Pass 2: invoke tp_clear on every unreachable object to break cycles.
     *   Pass 3: unpin via cvm_decref to cleanly deallocate every cycle member.
     */
    if (unreach_cnt > 0) {
        CvmObjHeader **unreach = (CvmObjHeader **)malloc((size_t)unreach_cnt * sizeof(CvmObjHeader *));
        if (unreach == NULL) {
            abort();
        }
        uint32_t u = 0;
        for (uint32_t i = 0; i < n; i++) {
            if (!reachable[i]) {
                CvmObjHeader *h = objs[i];
                cvm_gc_untrack(vm, h);
                h->refcnt++; /* pin */
                unreach[u++] = h;
            }
        }
        for (uint32_t i = 0; i < unreach_cnt; i++) {
            tp_clear(vm, unreach[i]);
        }
        for (uint32_t i = 0; i < unreach_cnt; i++) {
            cvm_decref(vm, cvm_from_obj(unreach[i]));
        }
        free(unreach);
    }

    free(pmap.slots);
    free(queue);
    free(reachable);
    free(gc_refs);
    free(objs);

    vm->gc.collecting = false;
    return (uint64_t)unreach_cnt;
}

uint64_t cvm_gc_collect(CvmVM *vm) {
    return collect_generation(vm, CVM_GC_NUM_GENS - 1);
}

uint64_t cvm_live_objects(const CvmVM *vm) {
    return vm->alloc.live_objects;
}
