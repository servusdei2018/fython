//go:build cvm && cgo

#include "../cvm_val.h"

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

static uint64_t collect_generation(CvmVM *vm, uint32_t max_gen);

void cvm_gc_init(CvmVM *vm) {
    static const uint32_t kThresholds[CVM_GC_NUM_GENS] = { 2500, 40, 10 };
    vm->gc.collecting = false;
    vm->gc.enabled = false; /* enabled by cvm_vm_init once fully built */
    vm->gc.pending0 = 0;
    vm->gc.pending1 = 0;
    vm->gc.pending2 = 0;
    vm->gc.long_lived_pending = 0;
    vm->gc.long_lived_total = 0;
    vm->gc.full_collections = 0;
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
    /* Throttled automatic collection (CPython-style generational counters):
     * gen0 every threshold[0] tracked allocations, gen1 every threshold[1]
     * gen0 collections, gen2 every threshold[2] gen1 collections - but the
     * oldest generation additionally requires >25% growth of the long-lived
     * set since the last full pass, so a steady-state heap stops thrashing. */
    if (vm->gc.enabled && !vm->gc.collecting) {
        if (++vm->gc.pending0 >= vm->gc.gens[0].threshold) {
            vm->gc.pending0 = 0;
            collect_generation(vm, 0);
            if (++vm->gc.pending1 >= vm->gc.gens[1].threshold) {
                vm->gc.pending1 = 0;
                collect_generation(vm, 1);
                if (vm->gc.pending2 < vm->gc.gens[2].threshold) {
                    vm->gc.pending2++;
                }
                if (vm->gc.pending2 >= vm->gc.gens[2].threshold &&
                    vm->gc.long_lived_pending > vm->gc.long_lived_total / 4) {
                    vm->gc.pending2 = 0;
                    collect_generation(vm, 2);
                }
            }
        }
    }
}

void cvm_gc_untrack(CvmVM *vm, CvmObjHeader *h) {
    if ((h->flags & CVM_FLAG_GC_TRACKED) == 0 ||
        (h->flags & CVM_FLAG_GC_UNREACHABLE) != 0) {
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
        uint32_t n = ((const CvmTuple *)h)->len;
        for (uint32_t i = 0; i < n; i++) {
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
    case CVM_OBJ_DEQUE: {
        CvmDeque *dq = (CvmDeque *)h;
        for (uint32_t i = 0; i < dq->len; i++) {
            visit(dq->buf[(dq->head + i) % dq->cap], ctx);
        }
        break;
    }
    case CVM_OBJ_DICT: {
        CvmDict *d = (CvmDict *)h;
        if (d->keys != NULL) {
            uint32_t n = d->keys->dk_nentries;
            if (d->values != NULL) {
                bool sole_keys = (d->keys->refcnt == 1);
                for (uint32_t i = 0; i < n; i++) {
                    if (d->values[i] != CVM_UNBOUND) {
                        if (sole_keys && d->keys->dk_entries[i].key != CVM_UNBOUND) {
                            visit(d->keys->dk_entries[i].key, ctx);
                        }
                        visit(d->values[i], ctx);
                    }
                }
            } else {
                for (uint32_t i = 0; i < n; i++) {
                    CvmDictKeyEntry *ep = &d->keys->dk_entries[i];
                    if (ep->key != CVM_UNBOUND) {
                        visit(ep->key, ctx);
                        if (ep->val != CVM_UNBOUND) {
                            visit(ep->val, ctx);
                        }
                    }
                }
            }
        }
        break;
    }
    case CVM_OBJ_DICT_VIEW: {
        CvmDictView *dv = (CvmDictView *)h;
        if (dv->dict != NULL) {
            visit(cvm_from_obj(dv->dict), ctx);
        }
        break;
    }
    case CVM_OBJ_SET:
    case CVM_OBJ_FROZENSET: {
        CvmSet *s = (CvmSet *)h;
        for (uint32_t i = 0; i < s->cap; i++) {
            if (s->entries[i].state == 1) {
                visit(s->entries[i].key, ctx);
            }
        }
        break;
    }
    case CVM_OBJ_SLICE: {
        CvmSlice *sl = (CvmSlice *)h;
        visit(sl->start, ctx);
        visit(sl->stop, ctx);
        visit(sl->step, ctx);
        break;
    }
    case CVM_OBJ_ITER: {
        CvmIter *it = (CvmIter *)h;
        visit(it->target, ctx);
        visit(it->extra, ctx);
        break;
    }
    case CVM_OBJ_FUNC: {
        CvmFunc *fn = (CvmFunc *)h;
        if (fn->globals != NULL)         visit(cvm_from_obj(fn->globals), ctx);
        if (fn->defaults != NULL)        visit(cvm_from_obj(fn->defaults), ctx);
        if (fn->kwdefaults != NULL)      visit(cvm_from_obj(fn->kwdefaults), ctx);
        if (fn->closure != NULL)         visit(cvm_from_obj(fn->closure), ctx);
        if (fn->direct_captures != NULL) visit(cvm_from_obj(fn->direct_captures), ctx);
        if (fn->attrs != NULL)           visit(cvm_from_obj(fn->attrs), ctx);
        if (fn->globals_obj != CVM_UNBOUND) visit(fn->globals_obj, ctx);
        break;
    }
    case CVM_OBJ_CELL: {
        CvmCell *cell = (CvmCell *)h;
        if (cell->val != CVM_UNBOUND) {
            visit(cell->val, ctx);
        }
        break;
    }
    case CVM_OBJ_MAPPINGPROXY: {
        CvmMappingProxy *mp = (CvmMappingProxy *)h;
        if (mp->mapping != CVM_UNBOUND) {
            visit(mp->mapping, ctx);
        }
        break;
    }
    case CVM_OBJ_WEAKREF: {
        /* Borrowed referent is not a GC edge; the owned callback and
         * optional subclass type/dict are. */
        CvmWeakRef *wr = (CvmWeakRef *)h;
        if (wr->callback != CVM_NONE && wr->callback != CVM_UNBOUND) {
            visit(wr->callback, ctx);
        }
        if (wr->sub_type != NULL) visit(cvm_from_obj(wr->sub_type), ctx);
        if (wr->sub_dict != NULL) visit(cvm_from_obj(wr->sub_dict), ctx);
        break;
    }
    case CVM_OBJ_GEN:
    case CVM_OBJ_COROUTINE:
    case CVM_OBJ_ASYNC_GEN: {
        CvmGenerator *gen = (CvmGenerator *)h;
        if (gen->globals != NULL) visit(cvm_from_obj(gen->globals), ctx);
        if (gen->closure != NULL) visit(cvm_from_obj(gen->closure), ctx);
        if (gen->cells != NULL) {
            for (uint16_t i = 0; i < gen->num_cells; i++) {
                if (gen->cells[i] != CVM_UNBOUND) visit(gen->cells[i], ctx);
            }
        }
        if (gen->frame_buf != NULL) {
            for (uint32_t i = 0; i < gen->saved_sp_len; i++) {
                if (gen->frame_buf[i] != CVM_UNBOUND) visit(gen->frame_buf[i], ctx);
            }
        }
        visit(gen->yield_from_sub, ctx);
        if (gen->has_return_val) visit(gen->gen_return_val, ctx);
        visit(gen->exc_stack_saved, ctx);
        /* Entry 0 aliases the ref transferred to vm->active_exc at
         * detach (still a valid visit); entries 1.. are owned here. */
        for (uint32_t i = 1; i < gen->saved_exc_len; i++) {
            if (gen->saved_exc_stack[i] != CVM_UNBOUND) visit(gen->saved_exc_stack[i], ctx);
        }
        break;
    }
    case CVM_OBJ_EXC: {
        CvmException *exc = (CvmException *)h;
        if (exc->exc_type != NULL) visit(cvm_from_obj(exc->exc_type), ctx);
        if (exc->args != NULL)     visit(cvm_from_obj(exc->args), ctx);
        visit(exc->tb, ctx);
        visit(exc->cause, ctx);
        visit(exc->context, ctx);
        visit(exc->stop_val, ctx);
        if (exc->dict != NULL) visit(cvm_from_obj(exc->dict), ctx);
        break;
    }
    case CVM_OBJ_TRACEBACK: {
        CvmTraceback *tb = (CvmTraceback *)h;
        visit(tb->tb_next, ctx);
        visit(tb->code, ctx);
        visit(tb->tb_globals, ctx);
        visit(tb->tb_locals, ctx);
        break;
    }
    case CVM_OBJ_FRAME: {
        CvmFrameObj *fr = (CvmFrameObj *)h;
        visit(fr->code, ctx);
        visit(fr->globals, ctx);
        visit(fr->locals, ctx);
        visit(fr->back, ctx);
        break;
    }
    case CVM_OBJ_TYPE: {
        /* GUARDRAIL 2: subclasses is a weak array and is NOT visited. */
        CvmType *t = (CvmType *)h;
        if (t->metaclass != NULL) visit(cvm_from_obj(t->metaclass), ctx);
        if (t->base != NULL)      visit(cvm_from_obj(t->base), ctx);
        if (t->bases != NULL)     visit(cvm_from_obj(t->bases), ctx);
        if (t->mro != NULL)       visit(cvm_from_obj(t->mro), ctx);
        if (t->dict != NULL)      visit(cvm_from_obj(t->dict), ctx);
        if (t->qualname != CVM_UNBOUND) visit(t->qualname, ctx);
        break;
    }
    case CVM_OBJ_INSTANCE: {
        CvmInstance *inst = (CvmInstance *)h;
        if (inst->type != NULL) visit(cvm_from_obj(inst->type), ctx);
        if (inst->dict != NULL) visit(cvm_from_obj(inst->dict), ctx);
        if (inst->base_val != CVM_UNBOUND) visit(inst->base_val, ctx);
        if (inst->slots != NULL) {
            for (uint16_t i = 0; i < inst->slot_cap; i++) {
                if (inst->slots[i] != CVM_UNBOUND) {
                    visit(inst->slots[i], ctx);
                }
            }
        }
        break;
    }
    case CVM_OBJ_BOUND_METHOD: {
        CvmBoundMethod *bm = (CvmBoundMethod *)h;
        visit(bm->func, ctx);
        visit(bm->self, ctx);
        break;
    }
    case CVM_OBJ_PROPERTY: {
        CvmProperty *p = (CvmProperty *)h;
        visit(p->fget, ctx);
        visit(p->fset, ctx);
        visit(p->fdel, ctx);
        visit(p->doc, ctx);
        visit(p->owner, ctx);
        break;
    }
    case CVM_OBJ_STATICMETHOD:
        visit(((CvmStaticMethod *)h)->callable, ctx);
        break;
    case CVM_OBJ_CLASSMETHOD:
        visit(((CvmClassMethod *)h)->callable, ctx);
        break;
    case CVM_OBJ_SUPER: {
        CvmSuper *sup = (CvmSuper *)h;
        if (sup->this_class != NULL) visit(cvm_from_obj(sup->this_class), ctx);
        if (sup->obj != CVM_UNBOUND) visit(sup->obj, ctx);
        if (sup->obj_type != NULL)   visit(cvm_from_obj(sup->obj_type), ctx);
        break;
    }
    case CVM_OBJ_MODULE: {
        CvmModule *m = (CvmModule *)h;
        if (m->dict != NULL) visit(cvm_from_obj(m->dict), ctx);
        break;
    }
    case CVM_OBJ_GO_PROXY: {
        CvmGoProxy *p = (CvmGoProxy *)h;
        if (p->cached_name != CVM_UNBOUND) visit(p->cached_name, ctx);
        if (p->cached_result != CVM_UNBOUND) visit(p->cached_result, ctx);
        if (p->cached_shadow != CVM_UNBOUND) visit(p->cached_shadow, ctx);
        break;
    }
    case CVM_OBJ_SRE_PATTERN: {
        CvmSrePattern *p = (CvmSrePattern *)h;
        if (p->pattern_str != CVM_UNBOUND) visit(p->pattern_str, ctx);
        if (p->groupindex != CVM_UNBOUND) visit(p->groupindex, ctx);
        if (p->indexgroup != CVM_UNBOUND) visit(p->indexgroup, ctx);
        break;
    }
    case CVM_OBJ_SRE_MATCH: {
        CvmSreMatch *m = (CvmSreMatch *)h;
        if (m->pattern != CVM_UNBOUND) visit(m->pattern, ctx);
        if (m->string != CVM_UNBOUND) visit(m->string, ctx);
        break;
    }
    case CVM_OBJ_SRE_SCANNER: {
        CvmSreScanner *s = (CvmSreScanner *)h;
        if (s->pattern != CVM_UNBOUND) visit(s->pattern, ctx);
        if (s->string != CVM_UNBOUND) visit(s->string, ctx);
        break;
    }
    case CVM_OBJ_JSON_SCANNER: {
        CvmJsonScanner *s = (CvmJsonScanner *)h;
        CvmValue vals[] = { s->context, s->object_hook, s->object_pairs_hook,
                            s->parse_int, s->parse_float, s->parse_constant, s->memo };
        for (size_t i = 0; i < sizeof(vals) / sizeof(vals[0]); i++) {
            if (vals[i] != CVM_UNBOUND) visit(vals[i], ctx);
        }
        break;
    }
    case CVM_OBJ_JSON_ENCODER: {
        CvmJsonEncoder *e = (CvmJsonEncoder *)h;
        CvmValue vals[] = { e->default_fn, e->encoder_fn, e->indent, e->key_sep, e->item_sep };
        for (size_t i = 0; i < sizeof(vals) / sizeof(vals[0]); i++) {
            if (vals[i] != CVM_UNBOUND) visit(vals[i], ctx);
        }
        break;
    }
    case CVM_OBJ_PARTIAL: {
        CvmPartial *p = (CvmPartial *)h;
        if (p->type != NULL) visit(cvm_from_obj(p->type), ctx);
        if (p->func != CVM_UNBOUND) visit(p->func, ctx);
        if (p->args != NULL) visit(cvm_from_obj(p->args), ctx);
        if (p->keywords != NULL) visit(cvm_from_obj(p->keywords), ctx);
        if (p->attrs != NULL) visit(cvm_from_obj(p->attrs), ctx);
        break;
    }
    case CVM_OBJ_LAZY_IMPORT: {
        CvmLazyImport *li = (CvmLazyImport *)h;
        if (li->module != CVM_UNBOUND) visit(li->module, ctx);
        if (li->symbol != CVM_UNBOUND) visit(li->symbol, ctx);
        if (li->package != CVM_UNBOUND) visit(li->package, ctx);
        break;
    }
    case CVM_OBJ_ASYNCGEN_STEP: {
        CvmAsyncGenStep *st = (CvmAsyncGenStep *)h;
        if (st->gen != NULL) visit(cvm_from_obj(st->gen), ctx);
        if (st->send_val != CVM_UNBOUND) visit(st->send_val, ctx);
        if (st->throw_exc != CVM_UNBOUND) visit(st->throw_exc, ctx);
        break;
    }
    case CVM_OBJ_LRU_CACHE: {
        CvmLRUCache *c = (CvmLRUCache *)h;
        if (c->user_func != CVM_UNBOUND) visit(c->user_func, ctx);
        if (c->cache_info_type != CVM_UNBOUND) visit(c->cache_info_type, ctx);
        if (c->cache != NULL) visit(cvm_from_obj(c->cache), ctx);
        if (c->attrs != NULL) visit(cvm_from_obj(c->attrs), ctx);
        if (c->root.next != NULL) {
            for (CvmLRUNode *n = c->root.next; n != &c->root; n = n->next) {
                if (n->key != CVM_UNBOUND) visit(n->key, ctx);
                if (n->result != CVM_UNBOUND) visit(n->result, ctx);
            }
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
        uint32_t n = ((const CvmTuple *)h)->len;
        for (uint32_t i = 0; i < n; i++) {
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
        uint8_t bcls = cvm_list_buf_cls(lst);
        lst->items = NULL;
        lst->len = 0;
        lst->cap = 0;
        cvm_list_set_buf_cls(lst, CVM_SLAB_HEAP_CLS);
        for (uint32_t i = 0; i < len; i++) {
            cvm_decref(vm, items[i]);
        }
        cvm_slab_free_buf(vm, items, bcls);
        break;
    }
    case CVM_OBJ_DEQUE: {
        CvmDeque *dq = (CvmDeque *)h;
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
        break;
    }
    case CVM_OBJ_DICT: {
        cvm_dict_dealloc(vm, (CvmDict *)h);
        break;
    }
    case CVM_OBJ_DICT_VIEW: {
        CvmDictView *dv = (CvmDictView *)h;
        CvmDict *d = dv->dict;
        dv->dict = NULL;
        if (d != NULL) {
            cvm_decref(vm, cvm_from_obj(d));
        }
        break;
    }
    case CVM_OBJ_SET:
    case CVM_OBJ_FROZENSET: {
        cvm_set_dealloc(vm, (CvmSet *)h);
        break;
    }
    case CVM_OBJ_SLICE: {
        CvmSlice *sl = (CvmSlice *)h;
        CvmValue a = sl->start; sl->start = CVM_NONE;
        CvmValue b = sl->stop;  sl->stop  = CVM_NONE;
        CvmValue c = sl->step;  sl->step  = CVM_NONE;
        cvm_decref(vm, a);
        cvm_decref(vm, b);
        cvm_decref(vm, c);
        break;
    }
    case CVM_OBJ_ITER: {
        CvmIter *it = (CvmIter *)h;
        CvmValue t = it->target; it->target = CVM_NONE;
        CvmValue e = it->extra;  it->extra  = CVM_NONE;
        cvm_decref(vm, t);
        cvm_decref(vm, e);
        break;
    }
    case CVM_OBJ_FUNC: {
        CvmFunc *fn = (CvmFunc *)h;
        CvmDict  *g  = fn->globals;         fn->globals = NULL;
        CvmTuple *df = fn->defaults;        fn->defaults = NULL;
        CvmDict  *kd = fn->kwdefaults;      fn->kwdefaults = NULL;
        CvmTuple *cl = fn->closure;         fn->closure = NULL;
        CvmTuple *dc = fn->direct_captures; fn->direct_captures = NULL;
        CvmDict  *at = fn->attrs;           fn->attrs = NULL;
        CvmValue  go = fn->globals_obj;     fn->globals_obj = CVM_UNBOUND;
        if (g != NULL)  cvm_decref(vm, cvm_from_obj(g));
        if (df != NULL) cvm_decref(vm, cvm_from_obj(df));
        if (kd != NULL) cvm_decref(vm, cvm_from_obj(kd));
        if (cl != NULL) cvm_decref(vm, cvm_from_obj(cl));
        if (dc != NULL) cvm_decref(vm, cvm_from_obj(dc));
        if (at != NULL) cvm_decref(vm, cvm_from_obj(at));
        if (go != CVM_UNBOUND) cvm_decref(vm, go);
        break;
    }
    case CVM_OBJ_CELL: {
        CvmCell *cell = (CvmCell *)h;
        CvmValue v = cell->val;
        cell->val = CVM_UNBOUND;
        if (v != CVM_UNBOUND) {
            cvm_decref(vm, v);
        }
        break;
    }
    case CVM_OBJ_MAPPINGPROXY: {
        CvmMappingProxy *mp = (CvmMappingProxy *)h;
        CvmValue v = mp->mapping;
        mp->mapping = CVM_UNBOUND;
        if (v != CVM_UNBOUND) {
            cvm_decref(vm, v);
        }
        break;
    }
    case CVM_OBJ_WEAKREF: {
        CvmWeakRef *wr = (CvmWeakRef *)h;
        CvmValue cb = wr->callback;
        wr->callback = CVM_NONE;
        CvmType *st = wr->sub_type;
        CvmDict *sd = wr->sub_dict;
        wr->sub_type = NULL;
        wr->sub_dict = NULL;
        if (cb != CVM_NONE && cb != CVM_UNBOUND) {
            cvm_decref(vm, cb);
        }
        if (st != NULL) cvm_decref(vm, cvm_from_obj(st));
        if (sd != NULL) cvm_decref(vm, cvm_from_obj(sd));
        break;
    }
    case CVM_OBJ_GEN:
    case CVM_OBJ_COROUTINE:
    case CVM_OBJ_ASYNC_GEN: {
        cvm_gen_clear(vm, (CvmGenerator *)h);
        break;
    }
    case CVM_OBJ_EXC: {
        CvmException *exc = (CvmException *)h;
        CvmType  *tp = exc->exc_type; exc->exc_type = NULL;
        CvmTuple *ar = exc->args;     exc->args = NULL;
        CvmValue  tb = exc->tb;       exc->tb = CVM_NONE;
        CvmValue  ca = exc->cause;    exc->cause = CVM_NONE;
        CvmValue  cx = exc->context;  exc->context = CVM_NONE;
        CvmValue  sv = exc->stop_val; exc->stop_val = CVM_NONE;
        CvmDict  *ed = exc->dict;     exc->dict = NULL;
        if (tp != NULL) cvm_decref(vm, cvm_from_obj(tp));
        if (ar != NULL) cvm_decref(vm, cvm_from_obj(ar));
        cvm_decref(vm, tb);
        cvm_decref(vm, ca);
        cvm_decref(vm, cx);
        cvm_decref(vm, sv);
        if (ed != NULL) cvm_decref(vm, cvm_from_obj(ed));
        break;
    }
    case CVM_OBJ_TRACEBACK: {
        CvmTraceback *tb = (CvmTraceback *)h;
        CvmValue nxt = tb->tb_next;
        tb->tb_next = CVM_NONE;
        CvmValue cd = tb->code;
        tb->code = CVM_NONE;
        CvmValue gl = tb->tb_globals;
        tb->tb_globals = CVM_UNBOUND;
        CvmValue lc = tb->tb_locals;
        tb->tb_locals = CVM_UNBOUND;
        cvm_decref(vm, nxt);
        cvm_decref(vm, cd);
        if (gl != CVM_UNBOUND) cvm_decref(vm, gl);
        if (lc != CVM_UNBOUND) cvm_decref(vm, lc);
        break;
    }
    case CVM_OBJ_FRAME: {
        CvmFrameObj *fr = (CvmFrameObj *)h;
        CvmValue cd = fr->code; fr->code = CVM_UNBOUND;
        CvmValue gl = fr->globals; fr->globals = CVM_UNBOUND;
        CvmValue lc = fr->locals; fr->locals = CVM_UNBOUND;
        CvmValue bk = fr->back; fr->back = CVM_UNBOUND;
        if (cd != CVM_UNBOUND) cvm_decref(vm, cd);
        if (gl != CVM_UNBOUND) cvm_decref(vm, gl);
        if (lc != CVM_UNBOUND) cvm_decref(vm, lc);
        if (bk != CVM_UNBOUND) cvm_decref(vm, bk);
        break;
    }
    case CVM_OBJ_TYPE: {
        CvmType *t = (CvmType *)h;
        /* GUARDRAIL 2: Unregister from all bases BEFORE clearing bases. */
        cvm_type_unregister_from_bases(t);
        CvmTuple *bases = t->bases;     t->bases = NULL;
        CvmType  *base  = t->base;      t->base = NULL;
        CvmTuple *mro   = t->mro;       t->mro = NULL;
        CvmType  *meta  = t->metaclass; t->metaclass = NULL;
        CvmDict  *dict  = t->dict;      t->dict = NULL;
        CvmValue  qual  = t->qualname;  t->qualname = CVM_NONE;
        if (bases != NULL) cvm_decref(vm, cvm_from_obj(bases));
        if (base != NULL)  cvm_decref(vm, cvm_from_obj(base));
        if (mro != NULL)   cvm_decref(vm, cvm_from_obj(mro));
        if (meta != NULL)  cvm_decref(vm, cvm_from_obj(meta));
        if (dict != NULL)  cvm_decref(vm, cvm_from_obj(dict));
        if (qual != CVM_NONE) cvm_decref(vm, qual);
        break;
    }
    case CVM_OBJ_INSTANCE: {
        CvmInstance *inst = (CvmInstance *)h;
        if (inst->slots != NULL) {
            for (uint16_t i = 0; i < inst->slot_cap; i++) {
                CvmValue v = inst->slots[i];
                inst->slots[i] = CVM_UNBOUND;
                if (v != CVM_UNBOUND) {
                    cvm_decref(vm, v);
                }
            }
        }
        CvmDict *d = inst->dict; inst->dict = NULL;
        CvmType *t = inst->type; inst->type = NULL;
        CvmValue bv = inst->base_val; inst->base_val = CVM_UNBOUND;
        if (d != NULL) cvm_decref(vm, cvm_from_obj(d));
        if (t != NULL) cvm_decref(vm, cvm_from_obj(t));
        if (bv != CVM_UNBOUND) cvm_decref(vm, bv);
        break;
    }
    case CVM_OBJ_BOUND_METHOD: {
        CvmBoundMethod *bm = (CvmBoundMethod *)h;
        CvmValue fn = bm->func;   bm->func = CVM_NONE;
        CvmValue sl = bm->self;   bm->self = CVM_NONE;
        cvm_decref(vm, fn);
        cvm_decref(vm, sl);
        break;
    }
    case CVM_OBJ_PROPERTY: {
        CvmProperty *p = (CvmProperty *)h;
        CvmValue fg = p->fget; p->fget = CVM_NONE;
        CvmValue fs = p->fset; p->fset = CVM_NONE;
        CvmValue fd = p->fdel; p->fdel = CVM_NONE;
        CvmValue dc = p->doc;  p->doc  = CVM_NONE;
        CvmValue ow = p->owner; p->owner = CVM_NONE;
        cvm_decref(vm, fg);
        cvm_decref(vm, fs);
        cvm_decref(vm, fd);
        cvm_decref(vm, dc);
        cvm_decref(vm, ow);
        break;
    }
    case CVM_OBJ_STATICMETHOD: {
        CvmStaticMethod *sm = (CvmStaticMethod *)h;
        CvmValue c = sm->callable; sm->callable = CVM_NONE;
        cvm_decref(vm, c);
        break;
    }
    case CVM_OBJ_CLASSMETHOD: {
        CvmClassMethod *cm = (CvmClassMethod *)h;
        CvmValue c = cm->callable; cm->callable = CVM_NONE;
        cvm_decref(vm, c);
        break;
    }
    case CVM_OBJ_SUPER: {
        CvmSuper *sup = (CvmSuper *)h;
        CvmType *tc = sup->this_class; sup->this_class = NULL;
        CvmValue ob = sup->obj;        sup->obj = CVM_UNBOUND;
        CvmType *ot = sup->obj_type;   sup->obj_type = NULL;
        if (tc != NULL) cvm_decref(vm, cvm_from_obj(tc));
        if (ob != CVM_UNBOUND) cvm_decref(vm, ob);
        if (ot != NULL) cvm_decref(vm, cvm_from_obj(ot));
        break;
    }
    case CVM_OBJ_MODULE: {
        CvmModule *m = (CvmModule *)h;
        CvmDict *d = m->dict; m->dict = NULL;
        if (d != NULL) cvm_decref(vm, cvm_from_obj(d));
        break;
    }
    case CVM_OBJ_GO_PROXY: {
        CvmGoProxy *p = (CvmGoProxy *)h;
        CvmValue cn = p->cached_name; p->cached_name = CVM_UNBOUND;
        CvmValue cr = p->cached_result; p->cached_result = CVM_UNBOUND;
        CvmValue cs = p->cached_shadow; p->cached_shadow = CVM_UNBOUND;
        if (cn != CVM_UNBOUND) cvm_decref(vm, cn);
        if (cr != CVM_UNBOUND) cvm_decref(vm, cr);
        if (cs != CVM_UNBOUND) cvm_decref(vm, cs);
        break;
    }
    case CVM_OBJ_SRE_PATTERN: {
        CvmSrePattern *p = (CvmSrePattern *)h;
        free(p->code); p->code = NULL;
        free(p->info_prefix); p->info_prefix = NULL;
        free(p->info_overlap); p->info_overlap = NULL;
        free(p->info_charset); p->info_charset = NULL;
        CvmValue ps = p->pattern_str; p->pattern_str = CVM_UNBOUND;
        CvmValue gi = p->groupindex; p->groupindex = CVM_UNBOUND;
        CvmValue ig = p->indexgroup; p->indexgroup = CVM_UNBOUND;
        if (ps != CVM_UNBOUND) cvm_decref(vm, ps);
        if (gi != CVM_UNBOUND) cvm_decref(vm, gi);
        if (ig != CVM_UNBOUND) cvm_decref(vm, ig);
        break;
    }
    case CVM_OBJ_SRE_MATCH: {
        CvmSreMatch *m = (CvmSreMatch *)h;
        free(m->spans); m->spans = NULL;
        CvmValue mp = m->pattern; m->pattern = CVM_UNBOUND;
        CvmValue ms = m->string; m->string = CVM_UNBOUND;
        if (mp != CVM_UNBOUND) cvm_decref(vm, mp);
        if (ms != CVM_UNBOUND) cvm_decref(vm, ms);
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
        CvmValue *vals[] = { &s->context, &s->object_hook, &s->object_pairs_hook,
                             &s->parse_int, &s->parse_float, &s->parse_constant, &s->memo };
        CvmValue held[sizeof(vals) / sizeof(vals[0])];
        for (size_t i = 0; i < sizeof(vals) / sizeof(vals[0]); i++) {
            held[i] = *vals[i];
            *vals[i] = CVM_UNBOUND;
        }
        for (size_t i = 0; i < sizeof(held) / sizeof(held[0]); i++) {
            if (held[i] != CVM_UNBOUND) cvm_decref(vm, held[i]);
        }
        break;
    }
    case CVM_OBJ_JSON_ENCODER: {
        CvmJsonEncoder *e = (CvmJsonEncoder *)h;
        CvmValue *vals[] = { &e->default_fn, &e->encoder_fn, &e->indent, &e->key_sep, &e->item_sep };
        CvmValue held[sizeof(vals) / sizeof(vals[0])];
        for (size_t i = 0; i < sizeof(vals) / sizeof(vals[0]); i++) {
            held[i] = *vals[i];
            *vals[i] = CVM_UNBOUND;
        }
        for (size_t i = 0; i < sizeof(held) / sizeof(held[0]); i++) {
            if (held[i] != CVM_UNBOUND) cvm_decref(vm, held[i]);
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
    default:
        break;
    }
}

static void visit_subtract(CvmValue child, void *ctx) {
    (void)ctx;
    if (!cvm_is_obj(child) || child == 0) {
        return;
    }
    CvmObjHeader *ch = cvm_as_obj(child);
    if ((ch->flags & CVM_FLAG_GC_UNREACHABLE) != 0) {
        cvm_obj_to_gc(ch)->gc_refs--;
    }
}

/* Pin bump for teardown: one extra ref per traversed edge arriving from an
 * unreachable holder, so the clear pass cannot free an unreachable sibling
 * before its own tp_clear, even if an owner stored it without an incref
 * (refcnt below the internal edge count). Refcounts are reset to 1 before
 * the final decref pass, so over-bumping cannot leak. */
static void visit_pin_unreachable(CvmValue child, void *ctx) {
    (void)ctx;
    if (!cvm_is_obj(child) || child == 0) {
        return;
    }
    CvmObjHeader *ch = cvm_as_obj(child);
    if ((ch->flags & CVM_FLAG_GC_UNREACHABLE) != 0 &&
        (ch->refcnt & CVM_OBJ_IMMORTAL) == 0) {
        ch->refcnt++;
    }
}

typedef struct MarkCtx {
    CvmObjHeader **queue;
    uint32_t      *qtail;
} MarkCtx;

static void visit_mark_reachable(CvmValue child, void *ctx) {
    if (!cvm_is_obj(child) || child == 0) {
        return;
    }
    CvmObjHeader *ch = cvm_as_obj(child);
    if ((ch->flags & CVM_FLAG_GC_UNREACHABLE) != 0) {
        ch->flags &= (uint8_t)~CVM_FLAG_GC_UNREACHABLE;
        MarkCtx *mc = (MarkCtx *)ctx;
        mc->queue[(*mc->qtail)++] = ch;
    }
}

static uint64_t collect_generation_impl(CvmVM *vm, uint32_t max_gen, bool force_all) {
    if (vm->gc.collecting) {
        return 0;
    }
    vm->gc.collecting = true;

    /* Count total candidates across generations [0 .. max_gen]. */
    uint32_t total = 0;
    for (uint32_t g = 0; g <= max_gen; g++) {
        total += vm->gc.gens[g].count;
    }
    if (total == 0) {
        vm->gc.collecting = false;
        return 0;
    }

    if (total > vm->gc_scratch_cap) {
        uint32_t new_cap = vm->gc_scratch_cap ? vm->gc_scratch_cap : 256U;
        while (new_cap < total) new_cap *= 2U;
        CvmObjHeader **no = (CvmObjHeader **)realloc(
            vm->gc_scratch_objs, (size_t)new_cap * sizeof(CvmObjHeader *));
        CvmObjHeader **nq = (CvmObjHeader **)realloc(
            vm->gc_scratch_queue, (size_t)new_cap * sizeof(CvmObjHeader *));
        if (!no || !nq) {
            abort();
        }
        vm->gc_scratch_objs = no;
        vm->gc_scratch_queue = nq;
        vm->gc_scratch_cap = new_cap;
    }
    CvmObjHeader **objs = vm->gc_scratch_objs;
    CvmObjHeader **queue = vm->gc_scratch_queue;

    /* Detach candidate generations [0 .. max_gen], mark CVM_FLAG_GC_UNREACHABLE,
     * and store initial gc_refs directly in CvmGCHead (aliasing gc_prev_gen). */
    uint32_t n = 0;
    for (uint32_t g = 0; g <= max_gen; g++) {
        CvmGCHead *head = &vm->gc.gens[g].head;
        for (CvmGCHead *node = head->gc_next; node != head; ) {
            CvmGCHead *next = node->gc_next;
            CvmObjHeader *h = cvm_gc_to_obj(node);
            objs[n++] = h;
            h->flags |= CVM_FLAG_GC_UNREACHABLE;
            node->gc_next = NULL;
            node->gc_refs = (int64_t)(h->refcnt & ~CVM_OBJ_IMMORTAL);
            node = next;
        }
        gc_list_init(head, g);
        vm->gc.gens[g].count = 0;
    }

    /* Trial deletion: subtract internal references within the candidate set in O(1). */
    for (uint32_t i = 0; i < n; i++) {
        tp_traverse(objs[i], visit_subtract, NULL);
    }

    /* Mark roots (gc_refs > 0 or immortal) and transitive closure as reachable.
     * force_all (VM destroy sweep) skips marking: every candidate is
     * treated as unreachable so the pinned clear pass dismantles the
     * whole remaining graph instead of decref-ing arbitrary members. */
    uint32_t qhead = 0, qtail = 0;
    if (!force_all) {
        for (uint32_t i = 0; i < n; i++) {
            CvmObjHeader *h = objs[i];
            if (cvm_obj_to_gc(h)->gc_refs > 0 || (h->refcnt & CVM_OBJ_IMMORTAL) != 0) {
                h->flags &= (uint8_t)~CVM_FLAG_GC_UNREACHABLE;
                queue[qtail++] = h;
            }
        }
        MarkCtx mctx = { .queue = queue, .qtail = &qtail };
        while (qhead < qtail) {
            tp_traverse(queue[qhead++], visit_mark_reachable, &mctx);
        }
    }

    /* Bump refcounts by one per internal edge from unreachable holders
     * (flags still describe the unreachable set at this point), so no
     * unreachable object can reach zero during the clear pass below. */
    for (uint32_t i = 0; i < n; i++) {
        if ((objs[i]->flags & CVM_FLAG_GC_UNREACHABLE) != 0) {
            tp_traverse(objs[i], visit_pin_unreachable, NULL);
        }
    }

    /* Partition BEFORE any tp_clear:
     *   - Re-link ALL survivors into target_gen (restoring gc_prev_gen).
     *   - Clear CVM_FLAG_GC_UNREACHABLE and CVM_FLAG_GC_TRACKED on ALL unreachable
     *     objects and zero their GC links (refcounts were pinned above).
     * This guarantees no recursive dealloc/untrack during tp_clear ever reads
     * gc_refs as a gc_prev_gen pointer. */
    uint32_t target_gen = (max_gen + 1 < CVM_GC_NUM_GENS) ? (max_gen + 1) : (CVM_GC_NUM_GENS - 1);
    bool count_promoted = (target_gen == CVM_GC_NUM_GENS - 1 && max_gen < CVM_GC_NUM_GENS - 1);
    uint32_t unreach_cnt = 0;
    uint32_t promoted_to_oldest = 0;
    CvmGCHead *target_head = &vm->gc.gens[target_gen].head;
    for (uint32_t i = 0; i < n; i++) {
        CvmObjHeader *h = objs[i];
        CvmGCHead *node = cvm_obj_to_gc(h);
        if ((h->flags & CVM_FLAG_GC_UNREACHABLE) == 0) {
            gc_list_append(target_head, node, target_gen);
            vm->gc.gens[target_gen].count++;
            if (count_promoted) {
                promoted_to_oldest++;
            }
        } else {
            h->flags &= (uint8_t)~(CVM_FLAG_GC_UNREACHABLE | CVM_FLAG_GC_TRACKED);
            node->gc_next = NULL;
            node->gc_prev_gen = 0;
            h->refcnt++; /* pin: absorb the clear-pass decrefs plus the final decref */
            queue[unreach_cnt++] = h;
        }
    }
    vm->gc.long_lived_pending += promoted_to_oldest;

    /* Safe teardown of unreachable cycle members (all pinned and untracked). */
    if (unreach_cnt > 0) {
        /* Pre-pass: unregister unreachable CvmType subclasses before any bases tuple is cleared. */
        for (uint32_t i = 0; i < unreach_cnt; i++) {
            if (queue[i]->kind == CVM_OBJ_TYPE) {
                cvm_type_unregister_from_bases((CvmType *)queue[i]);
            }
        }
        for (uint32_t i = 0; i < unreach_cnt; i++) {
            tp_clear(vm, queue[i]);
        }
        /* All internal edges are severed; normalize the pin bumps away so
         * the final decref frees each unreachable object exactly once. */
        for (uint32_t i = 0; i < unreach_cnt; i++) {
            queue[i]->refcnt = 1U | (queue[i]->refcnt & CVM_OBJ_IMMORTAL);
        }
        for (uint32_t i = 0; i < unreach_cnt; i++) {
            cvm_decref(vm, cvm_from_obj(queue[i]));
        }
    }

    if (max_gen == CVM_GC_NUM_GENS - 1) {
        vm->gc.long_lived_total = vm->gc.gens[CVM_GC_NUM_GENS - 1].count;
        vm->gc.long_lived_pending = 0;
        vm->gc.full_collections++;
    }

    vm->gc.collecting = false;
    return (uint64_t)unreach_cnt;
}

static uint64_t collect_generation(CvmVM *vm, uint32_t max_gen) {
    return collect_generation_impl(vm, max_gen, false);
}

uint64_t cvm_gc_collect(CvmVM *vm) {
    /* Queued generators are pinned (refcnt 1) and retained; finalize them
     * before partitioning so tp_clear never sees a pinned-clear target.
     * Cyclic generators still skip close() (disclosed limitation). */
    if (!vm->destroying) {
        cvm_gen_finalize_drain(vm);
    }
    uint64_t n = collect_generation(vm, CVM_GC_NUM_GENS - 1);
    if (!vm->destroying) {
        cvm_weakref_drain_pending(vm);
    }
    return n;
}

/* Destroy-time sweep: dismantle every remaining GC-list object through
 * the pinned clear pass. Used instead of decref-ing arbitrary gen-list
 * members, which can free an owned child (e.g. a type's bases tuple)
 * while its owner still points at it. */
void cvm_gc_force_collect_all(CvmVM *vm) {
    if (collect_generation_impl(vm, CVM_GC_NUM_GENS - 1, true) > 0) {
        collect_generation_impl(vm, CVM_GC_NUM_GENS - 1, true);
    }
}

uint64_t cvm_live_objects(const CvmVM *vm) {
    return vm->alloc.live_objects;
}

static CvmValue gc_m_collect(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)args; (void)argc; (void)kwargs;
    uint64_t n = cvm_gc_collect(vm);
    return cvm_int_from_i64(vm, (int64_t)n);
}

CvmValue cvm_gc_collect_builtin(CvmVM *vm, CvmValue name) {
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, gc_m_collect, name);
    if (bf == NULL) return CVM_UNBOUND;
    return cvm_from_obj(bf);
}

__attribute__((noinline))
static CvmValue gc_m_get_referrers(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)args; (void)argc; (void)kwargs;
    CvmList *lst = cvm_list_new(vm, 0);
    if (lst == NULL) return CVM_UNBOUND;
    return cvm_from_obj(lst);
}

__attribute__((noinline))
CvmValue cvm_gc_get_referrers_builtin(CvmVM *vm, CvmValue name) {
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, gc_m_get_referrers, name);
    if (bf == NULL) return CVM_UNBOUND;
    return cvm_from_obj(bf);
}

/* gc.get_objects(): snapshot list of live GC objects. */
CvmValue cvm_gc_m_get_objects(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)args; (void)argc; (void)kwargs;
    CvmList *lst = cvm_list_new(vm, 64);
    if (lst == NULL) return CVM_UNBOUND;
    for (uint32_t g = 0; g < CVM_GC_NUM_GENS; g++) {
        CvmGCHead *head = &vm->gc.gens[g].head;
        for (CvmGCHead *node = head->gc_next; node != head; node = node->gc_next) {
            CvmObjHeader *h = (CvmObjHeader *)((uint8_t *)node + sizeof(CvmGCHead));
            if ((h->refcnt & CVM_OBJ_IMMORTAL) == 0 && h->refcnt == 0) continue;
            cvm_list_append(vm, lst, cvm_from_obj(h));
        }
    }
    return cvm_from_obj(lst);
}
