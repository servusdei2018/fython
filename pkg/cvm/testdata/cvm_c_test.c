#include "../cvm_vm.h"
#include "../cvm_ext.c"

#include <assert.h>
#include <stdio.h>
#include <stdlib.h>

static void test_slab_size_classes(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);
    /* Exercise all 10 slab size classes (16..256 B) plus >256 B malloc fallback. */
    static const uint32_t kLens[] = { 8, 15, 31, 47, 63, 79, 110, 140, 170, 230, 400 };
    char buf[401];
    memset(buf, 'a', sizeof(buf) - 1);
    buf[400] = '\0';

    for (int iter = 0; iter < 500; iter++) {
        CvmValue vals[sizeof(kLens) / sizeof(kLens[0])];
        for (size_t i = 0; i < sizeof(kLens) / sizeof(kLens[0]); i++) {
            vals[i] = cvm_string_new(vm, buf, kLens[i]);
            assert(cvm_is_obj(vals[i]));
        }
        for (size_t i = 0; i < sizeof(kLens) / sizeof(kLens[0]); i++) {
            cvm_decref(vm, vals[i]);
        }
    }
    assert(cvm_live_objects(vm) == base_live);
}

static void test_gc_cycles(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* 1. Self-referential list cycle: a = []; a.append(a) */
    CvmList *a = cvm_list_new(vm, 2);
    cvm_list_append(vm, a, cvm_from_obj(a));
    cvm_decref(vm, cvm_from_obj(a));

    /* 2. Self-referential dict cycle: d = {}; d["self"] = d */
    CvmDict *d = cvm_dict_new(vm, 4);
    CvmValue k_self = cvm_string_new(vm, "self", 4);
    cvm_dict_set(vm, d, k_self, cvm_from_obj(d));
    cvm_decref(vm, k_self);
    cvm_decref(vm, cvm_from_obj(d));

    /* 3. Tuple-list cycle: t = ([],); t[0].append(t) */
    CvmList *inner = cvm_list_new(vm, 2);
    CvmTuple *t = cvm_tuple_new(vm, 1);
    t->items[0] = cvm_from_obj(inner); /* steals inner ref */
    cvm_list_append(vm, inner, cvm_from_obj(t));
    cvm_decref(vm, cvm_from_obj(t));

    /* 4. Multi-node 3-way cycle: list -> tuple -> dict -> list */
    CvmList *l3 = cvm_list_new(vm, 2);
    CvmDict *d3 = cvm_dict_new(vm, 4);
    CvmValue k_a = cvm_string_new(vm, "a", 1);
    cvm_dict_set(vm, d3, k_a, cvm_from_obj(l3));
    CvmTuple *t3 = cvm_tuple_new(vm, 1);
    t3->items[0] = cvm_from_obj(d3); /* steals d3 ref */
    cvm_list_append(vm, l3, cvm_from_obj(t3));
    cvm_decref(vm, k_a);
    cvm_decref(vm, cvm_from_obj(t3));
    cvm_decref(vm, cvm_from_obj(l3));

    assert(cvm_live_objects(vm) > base_live);
    uint64_t collected = cvm_gc_collect(vm);
    assert(collected == 7); /* a, d, inner, t, l3, d3, t3 */
    assert(cvm_live_objects(vm) == base_live);
}

static void test_go_proxy_deferred_handles(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);
    /* Allocate & release 200 proxies (> initial cap 64) to exercise growable buffer. */
    enum { N = 200 };
    for (uint64_t i = 1; i <= N; i++) {
        CvmValue p = cvm_go_proxy_new(vm, (i << 32) | i, 0);
        cvm_decref(vm, p);
    }
    assert(cvm_live_objects(vm) == base_live);

    uint64_t drained[64];
    uint64_t seen = 0;
    for (;;) {
        uint32_t got = cvm_drain_dead_go_handles(vm, drained, 64);
        if (got == 0) break;
        for (uint32_t j = 0; j < got; j++) {
            seen++;
            assert(drained[j] == ((seen << 32) | seen));
        }
    }
    assert(seen == N);
}

static CvmType *make_test_class(CvmVM *vm, const char *name, CvmType **bases, uint16_t nbases) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmTuple *bt = cvm_tuple_new(vm, nbases);
    for (uint16_t i = 0; i < nbases; i++) {
        cvm_incref(cvm_from_obj(bases[i]));
        bt->items[i] = cvm_from_obj(bases[i]);
    }
    CvmType *t = cvm_type_new(vm, nv, bt, NULL, vm->type_type,
                              CVM_TPFLAG_HEAPTYPE | CVM_TPFLAG_BASETYPE);
    cvm_decref(vm, nv);
    cvm_decref(vm, cvm_from_obj(bt));
    return t;
}

static void test_type_c3_mro_and_version_propagation(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* Diamond: A(object), B(A), C(A), D(B, C) -> MRO(D) = (D, B, C, A, object) */
    CvmType *b_obj[1] = { vm->type_object };
    CvmType *A = make_test_class(vm, "A", b_obj, 1);
    assert(A != NULL);

    CvmType *b_A[1] = { A };
    CvmType *B = make_test_class(vm, "B", b_A, 1);
    CvmType *C = make_test_class(vm, "C", b_A, 1);
    assert(B != NULL && C != NULL);

    CvmType *b_BC[2] = { B, C };
    CvmType *D = make_test_class(vm, "D", b_BC, 2);
    assert(D != NULL);

    assert(D->mro != NULL && D->mro->len == 5);
    assert(D->mro->items[0] == cvm_from_obj(D));
    assert(D->mro->items[1] == cvm_from_obj(B));
    assert(D->mro->items[2] == cvm_from_obj(C));
    assert(D->mro->items[3] == cvm_from_obj(A));
    assert(D->mro->items[4] == cvm_from_obj(vm->type_object));

    assert(cvm_type_is_subclass(D, A));
    assert(cvm_type_is_subclass(D, vm->type_object));
    assert(!cvm_type_is_subclass(A, D));

    /* Subclass version propagation */
    uint64_t va = A->type_version;
    uint64_t vb = B->type_version;
    uint64_t vc = C->type_version;
    uint64_t vd = D->type_version;
    cvm_type_modified(vm, A);
    assert(A->type_version > va);
    assert(B->type_version > vb);
    assert(C->type_version > vc);
    assert(D->type_version > vd);

    /* Inconsistent MRO: Bad(A, B) where B(A) should fail with TypeError */
    CvmType *b_AB[2] = { A, B };
    CvmType *Bad = make_test_class(vm, "Bad", b_AB, 2);
    assert(Bad == NULL);
    assert(vm->exc_pending);
    assert(strcmp(vm->exc_type, "TypeError") == 0);
    cvm_clear_exception(vm);

    cvm_decref(vm, cvm_from_obj(D));
    cvm_decref(vm, cvm_from_obj(C));
    cvm_decref(vm, cvm_from_obj(B));
    cvm_decref(vm, cvm_from_obj(A));
    cvm_gc_collect(vm);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_weak_subclass_unregistration(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    CvmType *b_obj[1] = { vm->type_object };
    CvmType *Base = make_test_class(vm, "Base", b_obj, 1);
    assert(Base != NULL);
    assert(Base->subclasses_len == 0);

    /* Create a local subclass, drop it, collect, verify Base->subclasses_len == 0 */
    {
        CvmType *b_base[1] = { Base };
        CvmType *LocalSub = make_test_class(vm, "LocalSub", b_base, 1);
        assert(LocalSub != NULL);
        assert(Base->subclasses_len == 1);
        assert(Base->subclasses[0] == LocalSub);
        cvm_decref(vm, cvm_from_obj(LocalSub));
    }
    cvm_gc_collect(vm);
    assert(Base->subclasses_len == 0);

    /* Modifying Base must not touch any freed subclass pointer (ASan-verified). */
    uint64_t v0 = Base->type_version;
    cvm_type_modified(vm, Base);
    assert(Base->type_version > v0);

    cvm_decref(vm, cvm_from_obj(Base));
    cvm_gc_collect(vm);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_shape_transitions_and_fused_bundles(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    CvmType *b_obj[1] = { vm->type_object };
    CvmType *Pt = make_test_class(vm, "Point", b_obj, 1);
    assert(Pt != NULL);

    /* Fused inline slots for 1..12 attrs, then heap growth at attr 13..16 */
    CvmInstance *p1 = cvm_instance_new(vm, Pt);
    assert(p1->slots == p1->inline_slots);
    assert(p1->inline_cap >= 4);

    CvmValue kx = cvm_string_new(vm, "x", 1);
    CvmValue ky = cvm_string_new(vm, "y", 1);
    assert(cvm_instance_set_slot(vm, p1, kx, cvm_from_smi(10), NULL, NULL));
    assert(cvm_instance_set_slot(vm, p1, ky, cvm_from_smi(20), NULL, NULL));
    assert(p1->slots == p1->inline_slots);

    /* Second instance following same transition path gets identical shape_id */
    CvmInstance *p2 = cvm_instance_new(vm, Pt);
    assert(cvm_instance_set_slot(vm, p2, kx, cvm_from_smi(30), NULL, NULL));
    assert(cvm_instance_set_slot(vm, p2, ky, cvm_from_smi(40), NULL, NULL));
    assert(p2->shape == p1->shape);
    assert(p2->hdr.aux == p1->hdr.aux);

    CvmValue out = CVM_UNBOUND;
    assert(cvm_instance_get_slot(p1, kx, &out, NULL) && out == cvm_from_smi(10));
    assert(cvm_instance_get_slot(p2, ky, &out, NULL) && out == cvm_from_smi(40));

    /* Grow p1 past 12 slots to trigger heap slot array transition */
    for (int i = 0; i < 16; i++) {
        char buf[16];
        snprintf(buf, sizeof(buf), "attr_%d", i);
        CvmValue ka = cvm_string_new(vm, buf, (uint32_t)strlen(buf));
        assert(cvm_instance_set_slot(vm, p1, ka, cvm_from_smi(i * 100), NULL, NULL));
        cvm_decref(vm, ka);
    }
    assert(p1->slots != p1->inline_slots);
    assert(p1->slot_cap >= 18);

    /* Materialize lazy __dict__ */
    CvmDict *d = cvm_instance_get_dict(vm, p2);
    assert(d != NULL);
    assert(cvm_dict_get(d, kx, &out) && out == cvm_from_smi(30));

    cvm_decref(vm, kx);
    cvm_decref(vm, ky);
    cvm_decref(vm, cvm_from_obj(p1));
    cvm_decref(vm, cvm_from_obj(p2));
    cvm_decref(vm, cvm_from_obj(Pt));
    cvm_gc_collect(vm);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_instance_and_type_cycles(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    CvmType *b_obj[1] = { vm->type_object };
    CvmType *Node = make_test_class(vm, "Node", b_obj, 1);
    CvmInstance *n1 = cvm_instance_new(vm, Node);
    CvmInstance *n2 = cvm_instance_new(vm, Node);

    CvmValue k_next = cvm_string_new(vm, "next", 4);
    CvmValue k_inst = cvm_string_new(vm, "inst", 4);
    assert(cvm_instance_set_slot(vm, n1, k_next, cvm_from_obj(n2), NULL, NULL));
    assert(cvm_instance_set_slot(vm, n2, k_next, cvm_from_obj(n1), NULL, NULL));
    /* Also create a type <-> instance cycle */
    cvm_dict_set(vm, Node->dict, k_inst, cvm_from_obj(n1));

    cvm_decref(vm, k_next);
    cvm_decref(vm, k_inst);
    cvm_decref(vm, cvm_from_obj(n1));
    cvm_decref(vm, cvm_from_obj(n2));
    cvm_decref(vm, cvm_from_obj(Node));

    assert(cvm_live_objects(vm) > base_live);
    uint64_t collected = cvm_gc_collect(vm);
    assert(collected >= 3);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_split_table_dict_and_32b_view(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* Verify 32-byte CvmDictView slab size */
    static_assert(sizeof(CvmGCHead) + sizeof(CvmDictView) == 32, "CvmDictView must be 32 B");

    CvmValue k_x = cvm_string_new(vm, "x", 1);
    CvmValue k_y = cvm_string_new(vm, "y", 1);
    CvmValue k_z = cvm_string_new(vm, "z", 1);
    CvmValue keys_arr[2] = { k_x, k_y };

    CvmDictKeys *shared = cvm_dict_keys_new_split(vm, keys_arr, 2);
    assert(shared != NULL && shared->refcnt == 1);

    CvmValue vals1[2] = { cvm_from_smi(10), cvm_from_smi(20) };
    CvmValue vals2[2] = { cvm_from_smi(30), cvm_from_smi(40) };
    CvmDict *d1 = cvm_dict_new_split(vm, shared, vals1);
    CvmDict *d2 = cvm_dict_new_split(vm, shared, vals2);
    assert(shared->refcnt == 3);
    assert(d1->values != NULL && d2->values != NULL);
    assert(d1->keys == d2->keys);

    /* In-place update on existing key preserves split mode */
    cvm_dict_set(vm, d1, k_x, cvm_from_smi(100));
    assert(d1->values != NULL);
    CvmValue out = CVM_UNBOUND;
    assert(cvm_dict_get(d1, k_x, &out) && out == cvm_from_smi(100));
    assert(cvm_dict_get(d2, k_x, &out) && out == cvm_from_smi(30));

    /* Key mismatch triggers automatic split -> combined fallback on d1 only */
    cvm_dict_set(vm, d1, k_z, cvm_from_smi(999));
    assert(d1->values == NULL);
    assert(d2->values != NULL);
    assert(d1->count == 3);
    assert(cvm_dict_get(d1, k_z, &out) && out == cvm_from_smi(999));

    /* Deletion triggers automatic split -> combined fallback on d2 */
    assert(cvm_dict_del(vm, d2, k_y));
    assert(d2->values == NULL);
    assert(d2->count == 1);
    assert(!cvm_dict_get(d2, k_y, &out));

    /* DictView iteration & mutation detection */
    CvmDictView *kv = cvm_dict_view_new(vm, d1, CVM_DICT_VIEW_KEYS);
    CvmValue it = cvm_get_iter(vm, cvm_from_obj(kv));
    bool ex = false;
    CvmValue first = cvm_iter_next(vm, it, &ex);
    assert(!ex && cvm_val_equal(first, k_x));
    cvm_decref(vm, first);

    /* Mutate dict size during iteration -> RuntimeError */
    cvm_dict_del(vm, d1, k_z);
    CvmValue second = cvm_iter_next(vm, it, &ex);
    assert(second == CVM_UNBOUND && vm->exc_pending);
    assert(strcmp(vm->exc_type, "RuntimeError") == 0);
    cvm_clear_exception(vm);

    cvm_decref(vm, it);
    cvm_decref(vm, cvm_from_obj(kv));

    /* Cycle between dict and dict_view */
    CvmDict *dc = cvm_dict_new(vm, 4);
    CvmDictView *dvc = cvm_dict_view_new(vm, dc, CVM_DICT_VIEW_ITEMS);
    cvm_dict_set(vm, dc, k_x, cvm_from_obj(dvc));
    cvm_decref(vm, cvm_from_obj(dvc));
    cvm_decref(vm, cvm_from_obj(dc));

    cvm_dict_keys_decref(vm, shared);
    cvm_decref(vm, cvm_from_obj(d1));
    cvm_decref(vm, cvm_from_obj(d2));
    cvm_decref(vm, k_x);
    cvm_decref(vm, k_y);
    cvm_decref(vm, k_z);

    cvm_gc_collect(vm);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_bigint_arithmetic_and_smi_norm(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* SMI max overflow -> CvmBigInt, then subtract 1 -> back to SMI */
    CvmValue smax = cvm_from_smi(CVM_SMI_MAX);
    CvmValue big1 = cvm_int_add(vm, smax, cvm_from_smi(1));
    assert(cvm_is_obj(big1) && cvm_as_obj(big1)->kind == CVM_OBJ_BIGINT);
    CvmValue back1 = cvm_int_sub(vm, big1, cvm_from_smi(1));
    assert(cvm_is_smi(back1) && back1 == smax);

    /* SMI min underflow -> CvmBigInt, then add 1 -> back to SMI */
    CvmValue smin = cvm_from_smi(CVM_SMI_MIN);
    CvmValue big2 = cvm_int_sub(vm, smin, cvm_from_smi(1));
    assert(cvm_is_obj(big2) && cvm_as_obj(big2)->kind == CVM_OBJ_BIGINT);
    CvmValue back2 = cvm_int_add(vm, big2, cvm_from_smi(1));
    assert(cvm_is_smi(back2) && back2 == smin);

    /* Hash consistency between CvmBigInt and CvmInt64 for int64-range values */
    CvmValue i64 = cvm_int_from_i64(vm, CVM_SMI_MAX + 1);
    assert(cvm_val_hash(big1) == cvm_val_hash(i64));
    assert(cvm_val_equal(big1, i64));
    cvm_decref(vm, i64);

    /* 2**100, divmod, pow(..., mod), from_str / to_str */
    CvmValue p100 = cvm_int_lshift(vm, cvm_from_smi(1), cvm_from_smi(100));
    CvmValue s100 = cvm_bigint_to_str(vm, p100, 10);
    CvmValue expected = cvm_string_new(vm, "1267650600228229401496703205376", 31);
    assert(cvm_val_equal(s100, expected));
    CvmValue parsed = cvm_bigint_from_str(vm, "1267650600228229401496703205376", 31, 10);
    assert(cvm_int_cmp(p100, parsed) == 0);

    /* Python negative floor division & modulo */
    CvmValue q = CVM_UNBOUND, r = CVM_UNBOUND;
    assert(cvm_int_divmod(vm, cvm_from_smi(-7), cvm_from_smi(3), &q, &r));
    assert(q == cvm_from_smi(-3) && r == cvm_from_smi(2));

    /* 3-arg modular exponentiation */
    CvmValue mp = cvm_int_pow(vm, cvm_from_smi(2), cvm_from_smi(100), cvm_from_smi(1000000007));
    assert(mp == cvm_from_smi(976371285));

    cvm_decref(vm, mp);
    cvm_decref(vm, parsed);
    cvm_decref(vm, expected);
    cvm_decref(vm, s100);
    cvm_decref(vm, p100);
    cvm_decref(vm, big1);
    cvm_decref(vm, big2);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_set_and_frozenset_cycles_and_hash(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    CvmSet *fs1 = cvm_set_new(vm, 4, true);
    CvmSet *fs2 = cvm_set_new(vm, 4, true);
    cvm_set_add(vm, fs1, cvm_from_smi(1));
    cvm_set_add(vm, fs1, cvm_from_smi(2));
    cvm_set_add(vm, fs2, cvm_from_smi(2));
    cvm_set_add(vm, fs2, cvm_from_smi(1));
    assert(cvm_set_equal(fs1, fs2));
    assert(cvm_val_hash(cvm_from_obj(fs1)) == cvm_val_hash(cvm_from_obj(fs2)));

    /* Use frozenset as dict key */
    CvmDict *d = cvm_dict_new(vm, 4);
    cvm_dict_set(vm, d, cvm_from_obj(fs1), cvm_from_smi(42));
    CvmValue out = CVM_UNBOUND;
    assert(cvm_dict_get(d, cvm_from_obj(fs2), &out) && out == cvm_from_smi(42));

    /* GC cycle: set -> tuple -> list -> set */
    CvmSet *sc = cvm_set_new(vm, 4, false);
    CvmList *lc = cvm_list_new(vm, 2);
    cvm_list_append(vm, lc, cvm_from_obj(sc));
    CvmDict *dc = cvm_dict_new(vm, 4);
    cvm_dict_set(vm, dc, cvm_from_obj(fs1), cvm_from_obj(lc));
    cvm_decref(vm, cvm_from_obj(dc));
    cvm_decref(vm, cvm_from_obj(lc));
    cvm_decref(vm, cvm_from_obj(sc));

    cvm_decref(vm, cvm_from_obj(d));
    cvm_decref(vm, cvm_from_obj(fs1));
    cvm_decref(vm, cvm_from_obj(fs2));
    cvm_gc_collect(vm);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_cell_closure_cycles(CvmVM *vm) {
    assert(sizeof(CvmGCHead) + sizeof(CvmCell) == 32);
    uint64_t base_live = cvm_live_objects(vm);

    /* Create cycle: cell -> func -> closure(tuple) -> cell */
    CvmCell *cell = cvm_cell_new(vm, CVM_UNBOUND);
    CvmTuple *clos = cvm_tuple_new(vm, 1);
    cvm_incref(cvm_from_obj(cell));
    clos->items[0] = cvm_from_obj(cell);

    CvmValue name = cvm_string_new(vm, "rec_fn", 6);
    CvmCodeObject *co = cvm_code_new(vm, NULL, 0, 0, 0, 0, 0, 0, 0, 16, 1, 0, name);
    CvmFunc *fn = cvm_func_new_ex(vm, co, vm->globals, name, NULL, NULL, clos, NULL);
    cvm_decref(vm, cvm_from_obj(co));
    cvm_decref(vm, name);

    /* Close the cycle: cell->val = fn */
    cvm_incref(cvm_from_obj(fn));
    cell->val = cvm_from_obj(fn);

    cvm_decref(vm, cvm_from_obj(clos));
    cvm_decref(vm, cvm_from_obj(fn));
    cvm_decref(vm, cvm_from_obj(cell));

    uint64_t freed = cvm_gc_collect(vm);
    assert(freed >= 3);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_generator_frame_pool_and_cleanup(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* Build bytecode for a simple 2-yield generator:
     *   0: LOAD_CONST 0 (10)
     *   1: YIELD_VALUE
     *   2: POP_TOP
     *   3: LOAD_CONST 1 (20)
     *   4: YIELD_VALUE
     *   5: POP_TOP
     *   6: LOAD_CONST 2 (99)
     *   7: RETURN
     */
    uint32_t bc[8] = {
        ((uint32_t)CVM_OP_LOAD_CONST << 24) | 0U,
        ((uint32_t)CVM_OP_YIELD_VALUE << 24),
        ((uint32_t)CVM_OP_POP_TOP << 24),
        ((uint32_t)CVM_OP_LOAD_CONST << 24) | 1U,
        ((uint32_t)CVM_OP_YIELD_VALUE << 24),
        ((uint32_t)CVM_OP_POP_TOP << 24),
        ((uint32_t)CVM_OP_LOAD_CONST << 24) | 2U,
        ((uint32_t)CVM_OP_RETURN << 24),
    };
    CvmValue gname = cvm_string_new(vm, "gen_fn", 6);
    CvmCodeObject *co = cvm_code_new(vm, bc, 8, 3, 0, 0, 0, 1, 0, 16, 1, CVM_CO_GENERATOR, gname);
    cvm_code_set_const(vm, co, 0, cvm_from_smi(10));
    cvm_code_set_const(vm, co, 1, cvm_from_smi(20));
    cvm_code_set_const(vm, co, 2, cvm_from_smi(99));
    CvmFunc *fn = cvm_func_new(vm, co, vm->globals, gname);
    cvm_decref(vm, cvm_from_obj(co));
    cvm_decref(vm, gname);

    /* 1. Suspended & abandoned generator: verify frame_buf returns to pool on dealloc. */
    CvmValue g1_v = cvm_call_value(vm, cvm_from_obj(fn), NULL, 0, NULL);
    assert(cvm_is_obj(g1_v) && cvm_as_obj(g1_v)->kind == CVM_OBJ_GEN);
    CvmGenerator *g1 = (CvmGenerator *)cvm_as_obj(g1_v);
    bool ex = false;
    CvmValue y1 = cvm_gen_send(vm, g1, CVM_NONE, &ex);
    assert(!ex && cvm_is_smi(y1) && cvm_as_smi(y1) == 10);
    assert(g1->state == CVM_GEN_SUSPENDED);
    cvm_decref(vm, g1_v);
    assert(vm->gen_buf_pool_len >= 1);

    /* 2. Closed generator reuses pooled frame_buf, then closes cleanly. */
    CvmValue g2_v = cvm_call_value(vm, cvm_from_obj(fn), NULL, 0, NULL);
    CvmGenerator *g2 = (CvmGenerator *)cvm_as_obj(g2_v);
    CvmValue y2 = cvm_gen_send(vm, g2, CVM_NONE, &ex);
    assert(!ex && cvm_as_smi(y2) == 10);
    assert(cvm_gen_close(vm, g2));
    assert(g2->state == CVM_GEN_CLOSED);
    cvm_decref(vm, g2_v);

    /* 3. Exhausted generator raises StopIteration with .value == 99. */
    CvmValue g3_v = cvm_call_value(vm, cvm_from_obj(fn), NULL, 0, NULL);
    CvmGenerator *g3 = (CvmGenerator *)cvm_as_obj(g3_v);
    assert(cvm_as_smi(cvm_gen_send(vm, g3, CVM_NONE, NULL)) == 10);
    assert(cvm_as_smi(cvm_gen_send(vm, g3, CVM_NONE, NULL)) == 20);
    CvmValue done = cvm_gen_send(vm, g3, CVM_NONE, NULL);
    assert(done == CVM_UNBOUND && vm->exc_pending);
    assert(cvm_is_obj(vm->exc_val) && cvm_as_obj(vm->exc_val)->kind == CVM_OBJ_EXC);
    CvmException *si = (CvmException *)cvm_as_obj(vm->exc_val);
    assert(si->exc_type == vm->type_stop_iteration);
    assert(cvm_is_smi(si->stop_val) && cvm_as_smi(si->stop_val) == 99);
    cvm_clear_exception(vm);
    cvm_decref(vm, g3_v);

    /* 4. Generator self-reference cycle in frame_buf collected by GC. */
    CvmValue g4_v = cvm_call_value(vm, cvm_from_obj(fn), NULL, 0, NULL);
    CvmGenerator *g4 = (CvmGenerator *)cvm_as_obj(g4_v);
    cvm_incref(g4_v);
    g4->frame_buf[0] = g4_v;
    cvm_decref(vm, g4_v);

    cvm_decref(vm, cvm_from_obj(fn));
    cvm_gc_collect(vm);
    /* Pooled generator shells legitimately remain allocated until pool
     * drain; release them before the leak assertion. */
    cvm_gen_pool_destroy(vm);
    assert(cvm_live_objects(vm) == base_live);
}

/* Large tuple past the old uint16_t length ceiling: build, index,
 * compare, slice, and free a 70,000-element tuple. */
static void test_large_tuple_over_64k(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);
    const uint32_t n = 70000;
    CvmTuple *t = cvm_tuple_new(vm, n);
    assert(t->len == n);
    for (uint32_t i = 0; i < n; i++) {
        t->items[i] = cvm_from_smi((int64_t)i);
    }
    cvm_tuple_finalize_gc(vm, t);
    assert(t->len == n);
    assert(cvm_as_smi(t->items[0]) == 0);
    assert(cvm_as_smi(t->items[65535]) == 65535);
    assert(cvm_as_smi(t->items[65536]) == 65536);
    assert(cvm_as_smi(t->items[n - 1]) == (int64_t)(n - 1));

    CvmTuple *t2 = cvm_tuple_new(vm, n);
    for (uint32_t i = 0; i < n; i++) {
        t2->items[i] = cvm_from_smi((int64_t)i);
    }
    cvm_tuple_finalize_gc(vm, t2);
    bool err = false;
    assert(cvm_tuple_richcmp(vm, t, t2, &err) == 0 && !err);
    cvm_decref(vm, cvm_from_obj(t2));

    CvmValue sl = cvm_tuple_slice(vm, t, cvm_from_smi(60000), CVM_NONE, CVM_NONE);
    assert(cvm_is_obj(sl) && cvm_as_obj(sl)->kind == CVM_OBJ_TUPLE);
    CvmTuple *st = (CvmTuple *)cvm_as_obj(sl);
    assert(st->len == 10000);
    assert(cvm_as_smi(st->items[0]) == 60000);
    assert(cvm_as_smi(st->items[st->len - 1]) == 69999);
    cvm_decref(vm, sl);
    cvm_decref(vm, cvm_from_obj(t));
    assert(cvm_live_objects(vm) == base_live);
}

/* Suspended generator dropped to refcount 0 (outside dispatch) must run
 * its finally handler via the deferred-finalize drain. Bytecode:
 *   0 LOAD_CONST 0 (10)   1 YIELD_VALUE   2 POP_TOP
 *   3 LOAD_CONST 1 (99)   4 RETURN
 *   5 LOAD_CONST 2 (77)   6 STORE_GLOBAL 3 ("finmark")  7 LOAD_CONST 1 (99)  8 RETURN
 * exc entry [0,5) -> target 5 (finally body stores 77 to globals). */
static void test_generator_finalize_on_decref(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);
    uint32_t bc[9] = {
        ((uint32_t)CVM_OP_LOAD_CONST << 24) | 0U,
        ((uint32_t)CVM_OP_YIELD_VALUE << 24),
        ((uint32_t)CVM_OP_POP_TOP << 24),
        ((uint32_t)CVM_OP_LOAD_CONST << 24) | 1U,
        ((uint32_t)CVM_OP_RETURN << 24),
        ((uint32_t)CVM_OP_LOAD_CONST << 24) | 2U,
        ((uint32_t)CVM_OP_STORE_GLOBAL << 24) | 3U,
        ((uint32_t)CVM_OP_LOAD_CONST << 24) | 1U,
        ((uint32_t)CVM_OP_RETURN << 24),
    };
    CvmValue gname = cvm_string_new(vm, "gen_fin", 7);
    CvmCodeObject *co = cvm_code_new(vm, bc, 9, 4, 0, 1, 0, 1, 0, 16, 1, CVM_CO_GENERATOR, gname);
    cvm_code_set_const(vm, co, 0, cvm_from_smi(10));
    cvm_code_set_const(vm, co, 1, cvm_from_smi(99));
    cvm_code_set_const(vm, co, 2, cvm_from_smi(77));
    cvm_code_set_const(vm, co, 3, cvm_string_new(vm, "finmark", 7));
    cvm_code_set_exc(co, 0, 0, 5, 5, 0, 0);
    CvmFunc *fn = cvm_func_new(vm, co, vm->globals, gname);
    cvm_decref(vm, cvm_from_obj(co));
    cvm_decref(vm, gname);

    CvmValue g_v = cvm_call_value(vm, cvm_from_obj(fn), NULL, 0, NULL);
    assert(cvm_is_obj(g_v) && cvm_as_obj(g_v)->kind == CVM_OBJ_GEN);
    CvmGenerator *g = (CvmGenerator *)cvm_as_obj(g_v);
    CvmValue y = cvm_gen_send(vm, g, CVM_NONE, NULL);
    assert(cvm_is_smi(y) && cvm_as_smi(y) == 10);
    assert(g->state == CVM_GEN_SUSPENDED);

    cvm_decref(vm, g_v); /* refcount 0 at fp==0: drain runs close() now */
    assert(!vm->exc_pending);
    CvmValue mark_key = cvm_string_new(vm, "finmark", 7);
    CvmValue mark = CVM_UNBOUND;
    assert(cvm_dict_get(vm->globals, mark_key, &mark));
    assert(cvm_is_smi(mark) && cvm_as_smi(mark) == 77);
    cvm_decref(vm, mark_key);
    cvm_decref(vm, cvm_from_obj(fn));
    {
        CvmValue k2 = cvm_string_new(vm, "finmark", 7);
        assert(cvm_dict_del(vm, vm->globals, k2));
        cvm_decref(vm, k2);
    }
    cvm_gen_pool_destroy(vm);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_atomic_tuple_untracking(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* All-leaf tuple: SMI + inline string + heap string. */
    CvmValue hs = cvm_string_new(vm, "hello world", 11);
    CvmTuple *t = cvm_tuple_new(vm, 3);
    t->items[0] = cvm_from_smi(7);
    t->items[1] = cvm_from_sstr("ab", 2);
    t->items[2] = hs; /* steals */
    cvm_tuple_finalize_gc(vm, t);
    assert((t->hdr.flags & CVM_FLAG_GC_TRACKED) == 0);
    cvm_decref(vm, cvm_from_obj(t));
    assert(cvm_live_objects(vm) == base_live);

    /* Empty tuple is born untracked. */
    CvmTuple *e = cvm_tuple_new(vm, 0);
    assert((e->hdr.flags & CVM_FLAG_GC_TRACKED) == 0);
    cvm_decref(vm, cvm_from_obj(e));

    /* A tuple holding a container stays a GC candidate even after finalize. */
    CvmList *l = cvm_list_new(vm, 1);
    CvmTuple *m = cvm_tuple_new(vm, 1);
    m->items[0] = cvm_from_obj(l);
    cvm_tuple_finalize_gc(vm, m);
    assert((m->hdr.flags & CVM_FLAG_GC_TRACKED) != 0);
    cvm_decref(vm, cvm_from_obj(m));
    assert(cvm_live_objects(vm) == base_live);

    /* An untracked tuple that owns heap-object items is flagged so inline
     * fast-release paths cannot skip their decrefs. */
    CvmValue hs2 = cvm_string_new(vm, "owned heap string", 17);
    CvmTuple *o = cvm_tuple_new(vm, 1);
    o->items[0] = hs2;
    cvm_tuple_finalize_gc(vm, o);
    assert((o->hdr.flags & CVM_FLAG_GC_TRACKED) == 0);
    assert((o->hdr.flags & CVM_FLAG_HAS_OBJ_ITEMS) != 0);
    cvm_decref(vm, cvm_from_obj(o));
    assert(cvm_live_objects(vm) == base_live);

    /* Immediate-only tuples carry no owned object refs. */
    CvmTuple *im = cvm_tuple_new(vm, 2);
    im->items[0] = cvm_from_smi(1);
    im->items[1] = cvm_from_sstr("xy", 2);
    cvm_tuple_finalize_gc(vm, im);
    assert((im->hdr.flags & CVM_FLAG_GC_TRACKED) == 0);
    assert((im->hdr.flags & CVM_FLAG_HAS_OBJ_ITEMS) == 0);
    cvm_decref(vm, cvm_from_obj(im));
    assert(cvm_live_objects(vm) == base_live);
}

static void test_items_aware_tuple(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* GC-unlisted inner tuples are GC leaves: the outer tuple stays unlisted. */
    CvmValue inner_items[2] = { cvm_from_smi(3), cvm_from_sstr("zz", 2) };
    CvmTuple *inner = cvm_tuple_new_items(vm, inner_items, 2);
    assert((inner->hdr.flags & CVM_FLAG_GC_TRACKED) == 0);
    CvmValue outer_items[2] = { cvm_from_obj(inner), cvm_from_smi(9) };
    CvmTuple *outer = cvm_tuple_new_items(vm, outer_items, 2);
    assert((outer->hdr.flags & CVM_FLAG_GC_TRACKED) == 0);
    assert((outer->hdr.flags & CVM_FLAG_HAS_OBJ_ITEMS) != 0);
    cvm_decref(vm, cvm_from_obj(outer));
    assert(cvm_live_objects(vm) == base_live);

    /* finalize_gc agrees: a tuple over a GC-unlisted tuple unlists. */
    CvmTuple *inner2 = cvm_tuple_new_items(vm, inner_items, 2);
    CvmTuple *outer2 = cvm_tuple_new(vm, 1);
    outer2->items[0] = cvm_from_obj(inner2);
    cvm_tuple_finalize_gc(vm, outer2);
    assert((outer2->hdr.flags & CVM_FLAG_GC_TRACKED) == 0);
    cvm_decref(vm, cvm_from_obj(outer2));
    assert(cvm_live_objects(vm) == base_live);

    /* An item that can cycle keeps the items-aware tuple tracked. */
    CvmList *l = cvm_list_new(vm, 1);
    CvmValue cyc_items[1] = { cvm_from_obj(l) };
    CvmTuple *ct = cvm_tuple_new_items(vm, cyc_items, 1);
    assert((ct->hdr.flags & CVM_FLAG_GC_TRACKED) != 0);
    cvm_decref(vm, cvm_from_obj(ct));
    assert(cvm_live_objects(vm) == base_live);
}

static void test_finalized_tuple_cycle(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* t = ([],); t[0].append(t) - the tuple must remain a GC candidate. */
    CvmList *inner = cvm_list_new(vm, 2);
    CvmTuple *t = cvm_tuple_new(vm, 1);
    t->items[0] = cvm_from_obj(inner);
    cvm_tuple_finalize_gc(vm, t);
    assert((t->hdr.flags & CVM_FLAG_GC_TRACKED) != 0);
    cvm_list_append(vm, inner, cvm_from_obj(t));
    cvm_decref(vm, cvm_from_obj(t));

    assert(cvm_live_objects(vm) > base_live);
    uint64_t freed = cvm_gc_collect(vm);
    assert(freed == 2);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_long_lived_growth_gate(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* Stable long-lived heap, then a full pass establishes the baseline. */
    enum { N = 2000, GROUP = 700, ROUNDS = 50 };
    CvmList *keep[N];
    for (int i = 0; i < N; i++) {
        keep[i] = cvm_list_new(vm, 0);
    }
    cvm_gc_collect(vm);
    uint32_t baseline_full = vm->gc.full_collections;
    assert(vm->gc.long_lived_total >= N);

    /* Short-lived churn: each group is alive for exactly one gen0 pass
     * (promoted to gen1) and released before the next gen1 pass, so the
     * oldest generation does not grow. */
    for (int r = 0; r < ROUNDS; r++) {
        CvmList *churn[GROUP];
        for (int i = 0; i < GROUP; i++) {
            churn[i] = cvm_list_new(vm, 0);
        }
        for (int i = 0; i < GROUP; i++) {
            cvm_decref(vm, cvm_from_obj(churn[i]));
        }
    }
    assert(vm->gc.full_collections == baseline_full);

    /* A real long-lived growth burst (>25% of the oldest generation)
     * re-enables the full pass. Drive threshold0 * threshold1 * threshold2
     * kept allocations so pending2 reaches its threshold. */
    uint32_t grow_n = vm->gc.gens[0].threshold * vm->gc.gens[1].threshold * vm->gc.gens[2].threshold;
    CvmList **grow = (CvmList **)malloc((size_t)grow_n * sizeof(CvmList *));
    assert(grow != NULL);
    for (uint32_t i = 0; i < grow_n; i++) {
        grow[i] = cvm_list_new(vm, 0);
    }
    assert(vm->gc.full_collections > baseline_full);
    for (uint32_t i = 0; i < grow_n; i++) {
        cvm_decref(vm, cvm_from_obj(grow[i]));
    }
    free(grow);

    for (int i = 0; i < N; i++) {
        cvm_decref(vm, cvm_from_obj(keep[i]));
    }
    cvm_gc_collect(vm);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_throttled_gc_cycles(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* Self-referential cycle with no external refs after decref. */
    CvmList *a = cvm_list_new(vm, 2);
    cvm_list_append(vm, a, cvm_from_obj(a));
    cvm_decref(vm, cvm_from_obj(a));

    /* Drive >2500 tracked allocations so the throttled gen0 collector runs
     * automatically from cvm_gc_track (no explicit cvm_gc_collect call). */
    CvmList *keep[2600];
    for (int i = 0; i < 2600; i++) {
        keep[i] = cvm_list_new(vm, 0);
    }
    for (int i = 0; i < 2600; i++) {
        cvm_decref(vm, cvm_from_obj(keep[i]));
    }
    /* The unreachable cycle must have been reclaimed by automatic collection. */
    assert(cvm_live_objects(vm) == base_live);
}

static CvmValue test_lru_echo_fn(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc == 1 && cvm_is_smi(args[0])) {
        return cvm_from_smi(cvm_as_smi(args[0]) * 2);
    }
    CvmList *lst = cvm_list_new(vm, 1);
    if (argc >= 1) cvm_list_append(vm, lst, args[0]);
    return cvm_from_obj(lst);
}

static CvmValue test_lru_cacheinfo_fn(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    CvmTuple *t = cvm_tuple_new(vm, (uint16_t)argc);
    for (uint32_t i = 0; i < argc; i++) {
        cvm_incref(args[i]);
        t->items[i] = args[i];
    }
    return cvm_from_obj(t);
}

static void test_functools_partial_and_lru_cycles(CvmVM *vm) {
    /* Ensure _functools types are initialized before recording base_live. */
    CvmValue mod = cvm_functools_module_new(vm);
    cvm_decref(vm, mod);
    cvm_gc_collect(vm);
    uint64_t base_live = cvm_live_objects(vm);

    /* 1. CvmPartial self-referential cycle via bound arg list and __dict__. */
    CvmValue fname = cvm_string_new_ascii(vm, "echo", 4);
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, test_lru_echo_fn, fname);
    cvm_decref(vm, fname);

    CvmList *holder = cvm_list_new(vm, 1);
    CvmValue p_args[2] = { cvm_from_obj(bf), cvm_from_obj(holder) };
    CvmValue p_val = cvm_type_call(vm, vm->type_partial, p_args, 2, NULL);
    assert(p_val != CVM_UNBOUND);
    cvm_list_append(vm, holder, p_val);
    CvmValue k_self = cvm_string_new_ascii(vm, "self_ref", 8);
    assert(cvm_setattr(vm, p_val, k_self, p_val));
    cvm_decref(vm, k_self);
    cvm_decref(vm, cvm_from_obj(holder));
    cvm_decref(vm, p_val);
    cvm_gc_collect(vm);
    assert(cvm_live_objects(vm) == base_live + 1U); /* only bf remains */

    /* 2. CvmLRUCache bounded eviction + steady-state backward-shift + clear + self-cycle. */
    CvmValue ciname = cvm_string_new_ascii(vm, "CI", 2);
    CvmBuiltinFn *ci_fn = cvm_builtin_fn_new(vm, test_lru_cacheinfo_fn, ciname);
    cvm_decref(vm, ciname);

    CvmValue lru_args[4] = { cvm_from_obj(bf), cvm_from_smi(2), CVM_FALSE, cvm_from_obj(ci_fn) };
    CvmValue lru_val = cvm_type_call(vm, vm->type_lru_cache, lru_args, 4, NULL);
    assert(lru_val != CVM_UNBOUND);
    CvmLRUCache *lru = (CvmLRUCache *)cvm_as_obj(lru_val);

    /* Exercise 30 distinct keys with maxsize=2 to stress eviction & backward-shift deletion. */
    for (int64_t i = 0; i < 30; i++) {
        CvmValue a = cvm_from_smi(i);
        CvmValue r = cvm_lru_cache_call(vm, lru, &a, 1, NULL);
        assert(r == cvm_from_smi(i * 2));
        CvmValue r2 = cvm_lru_cache_call(vm, lru, &a, 1, NULL);
        assert(r2 == cvm_from_smi(i * 2));
    }
    assert(lru->currsize == 2U);
    assert(lru->hits == 30U);
    assert(lru->misses == 30U);

    /* Clear cache and verify empty. */
    cvm_lru_cache_detach_and_clear(vm, lru);
    assert(lru->currsize == 0U);

    /* Create a self-referential cycle: cached result list holds lru_val, plus lru->attrs holds lru_val. */
    CvmValue key_s = cvm_string_new_ascii(vm, "cyc", 3);
    CvmValue r_cyc = cvm_lru_cache_call(vm, lru, &key_s, 1, NULL);
    assert(cvm_is_obj(r_cyc) && cvm_as_obj(r_cyc)->kind == CVM_OBJ_LIST);
    cvm_list_append(vm, (CvmList *)cvm_as_obj(r_cyc), lru_val);
    cvm_decref(vm, r_cyc);
    cvm_decref(vm, key_s);

    CvmValue k_loop = cvm_string_new_ascii(vm, "loop", 4);
    assert(cvm_setattr(vm, lru_val, k_loop, lru_val));
    cvm_decref(vm, k_loop);

    cvm_decref(vm, lru_val);
    cvm_decref(vm, cvm_from_obj(ci_fn));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_gc_collect(vm);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_native_ast_literal_parser(CvmVM *vm) {
    CvmValue mod = cvm_ast_module_new(vm);
    assert(cvm_is_obj(mod) && cvm_as_obj(mod)->kind == CVM_OBJ_MODULE);
    cvm_decref(vm, mod);

    const char *good[] = {
        "'linux'",
        "\"3.15\\n\\t\\x41\\u00e9\"",
        "r'raw\\npath'",
        "b'bytes\\x00\\x7f'",
        "'hello ' 'world'",
        "123_456",
        "-42",
        "+3.14e-2",
        "0xff",
        "0o77",
        "0b1010",
        "True",
        "False",
        "None",
        "()",
        "(1,)",
        "(1, 2, [3, {'a': {4, 5}}])",
        "1, 2",
    };
    const char *bail[] = {
        "",
        "foo",
        "1 + 2",
        "'a' trailing",
        "1 2",
        "[1, 2",
        "1j",
        "{1: 2, 3}",
    };
    /* Warm shape transitions on _ast types, then assert steady-state zero leaks. */
    for (int pass = 0; pass < 2; pass++) {
        uint64_t base_live = cvm_live_objects(vm);
        for (size_t i = 0; i < sizeof(good) / sizeof(good[0]); i++) {
            CvmValue out = CVM_UNBOUND;
            int ok = cvm_ast_try_parse_literal_eval(vm, good[i], (uint32_t)strlen(good[i]), &out);
            assert(ok == 1);
            assert(cvm_is_obj(out) && cvm_as_obj(out)->kind == CVM_OBJ_INSTANCE);
            cvm_decref(vm, out);
        }
        for (size_t i = 0; i < sizeof(bail) / sizeof(bail[0]); i++) {
            CvmValue out = CVM_UNBOUND;
            int ok = cvm_ast_try_parse_literal_eval(vm, bail[i], (uint32_t)strlen(bail[i]), &out);
            assert(ok == 0);
            assert(out == CVM_UNBOUND);
        }
        cvm_gc_collect(vm);
        if (pass == 1) {
            assert(cvm_live_objects(vm) == base_live);
        }
    }
}

static uint32_t mk_abx(uint8_t op, uint8_t a, uint16_t bx) {
    return ((uint32_t)op << 24) | ((uint32_t)a << 16) | (uint32_t)bx;
}

static void test_peephole_fusion_boundaries(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* Case 1: Jump target and exc_table boundary block interior fusion. */
    uint32_t bc1[] = {
        mk_abx(CVM_OP_JUMP, 0, 2),          /* 0: jump to PC 2 */
        mk_abx(CVM_OP_LOAD_FAST, 0, 0),     /* 1 */
        mk_abx(CVM_OP_LOAD_CONST, 0, 0),    /* 2: jump target! must not fuse 1+2 */
        mk_abx(CVM_OP_POP_TOP, 0, 0),       /* 3 */
        mk_abx(CVM_OP_LOAD_FAST, 0, 0),     /* 4: exc start */
        mk_abx(CVM_OP_LOAD_CONST, 0, 0),    /* 5: exc end! must not fuse 4+5 */
        mk_abx(CVM_OP_RETURN, 0, 0),        /* 6: exc target */
    };
    CvmValue nm = cvm_string_new(vm, "fuse_bounds", 11);
    CvmCodeObject *co1 = cvm_code_new(vm, bc1, 7, 1, 1, 1, 0, 1, 0, 4, 1, 0, nm);
    cvm_code_set_const(vm, co1, 0, cvm_from_smi(42));
    cvm_code_set_exc(co1, 0, 4, 5, 6, 0, 0);
    cvm_code_fuse_peephole(co1);
    assert(cvm_decode_op(co1->code[1]) == CVM_OP_LOAD_FAST);
    assert(cvm_decode_op(co1->code[2]) == CVM_OP_LOAD_CONST);
    assert(cvm_decode_op(co1->code[4]) == CVM_OP_LOAD_FAST);
    assert(cvm_decode_op(co1->code[5]) == CVM_OP_LOAD_CONST);
    cvm_decref(vm, cvm_from_obj(co1));

    /* Case 2: Fused FOR_ITER_UNPACK2 + CMP_CONST_JUMP_IF_FALSE execution parity. */
    /* Sum second elements of [(1, 10), (2, 20), (3, 30)] where first != 2 -> 40. */
    uint32_t bc2[] = {
        mk_abx(CVM_OP_LOAD_CONST, 0, 0),                /* 0: acc = 0 */
        mk_abx(CVM_OP_STORE_FAST, 0, 0),                /* 1 */
        mk_abx(CVM_OP_LOAD_CONST, 0, 1),                /* 2: pairs tuple */
        mk_abx(CVM_OP_GET_ITER, 0, 0),                  /* 3 */
        mk_abx(CVM_OP_FOR_ITER, 0, 16),                 /* 4: loop header -> fuses 4+5 */
        mk_abx(CVM_OP_UNPACK_SEQUENCE, 0, 2),           /* 5 */
        mk_abx(CVM_OP_STORE_FAST, 0, 1),                /* 6: k */
        mk_abx(CVM_OP_STORE_FAST, 0, 2),                /* 7: v */
        mk_abx(CVM_OP_LOAD_FAST, 0, 1),                 /* 8: k */
        mk_abx(CVM_OP_LOAD_CONST, 0, 2),                /* 9: 2 -> fuses 9+10+11 */
        mk_abx(CVM_OP_COMPARE_OP, CVM_CMP_NEQ, 0),      /* 10 */
        mk_abx(CVM_OP_JUMP_IF_FALSE, 0, 4),             /* 11 -> backward? no, jump to 15 */
        mk_abx(CVM_OP_LOAD_FAST, 0, 0),                 /* 12: acc */
        mk_abx(CVM_OP_LOAD_FAST, 0, 2),                 /* 13: v */
        mk_abx(CVM_OP_BINARY_ADD, 0, 0),                /* 14 */
        mk_abx(CVM_OP_STORE_FAST, 0, 0),                /* 15 */
        mk_abx(CVM_OP_LOAD_FAST, 0, 0),                 /* 16: exit: return acc */
        mk_abx(CVM_OP_RETURN, 0, 0),                    /* 17 */
    };
    /* Adjust jump at PC 11 to forward target 16? Wait: PC 15 is STORE_FAST; add JUMP 4 at 16, exit at 17. */
    uint32_t bc3[] = {
        mk_abx(CVM_OP_LOAD_CONST, 0, 0),                /* 0: acc = 0 */
        mk_abx(CVM_OP_STORE_FAST, 0, 0),                /* 1 */
        mk_abx(CVM_OP_LOAD_CONST, 0, 1),                /* 2: pairs tuple */
        mk_abx(CVM_OP_GET_ITER, 0, 0),                  /* 3 */
        mk_abx(CVM_OP_FOR_ITER, 0, 17),                 /* 4: fuses 4+5 -> FOR_ITER_UNPACK2 */
        mk_abx(CVM_OP_UNPACK_SEQUENCE, 0, 2),           /* 5 */
        mk_abx(CVM_OP_STORE_FAST, 0, 1),                /* 6: k */
        mk_abx(CVM_OP_STORE_FAST, 0, 2),                /* 7: v */
        mk_abx(CVM_OP_LOAD_FAST, 0, 1),                 /* 8: k */
        mk_abx(CVM_OP_LOAD_CONST, 0, 2),                /* 9: fuses 9+10+11 -> CMP_CONST_JUMP_IF_FALSE */
        mk_abx(CVM_OP_COMPARE_OP, CVM_CMP_NEQ, 0),      /* 10 */
        mk_abx(CVM_OP_JUMP_IF_FALSE, 0, 16),            /* 11: forward to 16 (rel = 7) */
        mk_abx(CVM_OP_LOAD_FAST, 0, 0),                 /* 12: acc */
        mk_abx(CVM_OP_LOAD_FAST, 0, 2),                 /* 13: v */
        mk_abx(CVM_OP_BINARY_ADD, 0, 0),                /* 14 */
        mk_abx(CVM_OP_STORE_FAST, 0, 0),                /* 15 */
        mk_abx(CVM_OP_JUMP, 0, 4),                      /* 16 */
        mk_abx(CVM_OP_LOAD_FAST, 0, 0),                 /* 17: return acc */
        mk_abx(CVM_OP_RETURN, 0, 0),                    /* 18 */
    };
    (void)bc2;
    CvmCodeObject *co3 = cvm_code_new(vm, bc3, 19, 3, 3, 0, 0, 3, 0, 8, 1, 0, nm);
    CvmTuple *p0 = cvm_tuple_new(vm, 2); p0->items[0] = cvm_from_smi(1); p0->items[1] = cvm_from_smi(10); cvm_tuple_finalize_gc(vm, p0);
    CvmTuple *p1 = cvm_tuple_new(vm, 2); p1->items[0] = cvm_from_smi(2); p1->items[1] = cvm_from_smi(20); cvm_tuple_finalize_gc(vm, p1);
    CvmTuple *p2 = cvm_tuple_new(vm, 2); p2->items[0] = cvm_from_smi(3); p2->items[1] = cvm_from_smi(30); cvm_tuple_finalize_gc(vm, p2);
    CvmTuple *pairs = cvm_tuple_new(vm, 3);
    pairs->items[0] = cvm_from_obj(p0);
    pairs->items[1] = cvm_from_obj(p1);
    pairs->items[2] = cvm_from_obj(p2);
    cvm_code_set_const(vm, co3, 0, cvm_from_smi(0));
    cvm_code_set_const(vm, co3, 1, cvm_from_obj(pairs));
    cvm_code_set_const(vm, co3, 2, cvm_from_smi(2));
    cvm_decref(vm, cvm_from_obj(pairs));

    cvm_code_fuse_peephole(co3);
    assert(cvm_decode_op(co3->code[4]) == CVM_OP_FOR_ITER_UNPACK2);
    assert(cvm_decode_op(co3->code[5]) == CVM_OP_NOP);
    assert(cvm_decode_op(co3->code[9]) == CVM_OP_CMP_CONST_JUMP_IF_FALSE);
    assert(cvm_decode_op(co3->code[10]) == CVM_OP_NOP);
    assert(cvm_decode_op(co3->code[11]) == CVM_OP_NOP);
    assert(cvm_decode_op(co3->code[17]) == CVM_OP_RETURN_FAST);

    CvmValue res = cvm_exec_with_globals(vm, co3, vm->globals, NULL);
    assert(!vm->exc_pending);
    assert(cvm_is_smi(res) && cvm_as_smi(res) == 40);
    cvm_decref(vm, res);
    cvm_decref(vm, cvm_from_obj(co3));
    cvm_decref(vm, nm);
    cvm_gc_collect(vm);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_quickening_property_and_builtin_deopt(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* Build a simple getter: def fget(self): return 77 */
    CvmValue gnm = cvm_string_new(vm, "fget", 4);
    uint32_t gcode[] = { mk_abx(CVM_OP_RETURN_CONST, 0, 0) };
    CvmCodeObject *gco = cvm_code_new(vm, gcode, 1, 1, 1, 0, 0, 1, 1, 2, 1, 0, gnm);
    cvm_code_set_const(vm, gco, 0, cvm_from_smi(77));
    CvmFunc *gfn = cvm_func_new(vm, gco, vm->globals, gnm);
    CvmProperty *prop = cvm_property_new(vm, cvm_from_obj(gfn), CVM_NONE, CVM_NONE, CVM_NONE);

    CvmDict *cdict = cvm_dict_new(vm, 4);
    CvmValue attr_name = cvm_string_new(vm, "val", 3);
    cvm_dict_set(vm, cdict, attr_name, cvm_from_obj(prop));
    CvmTuple *bases = cvm_tuple_new(vm, 1);
    bases->items[0] = cvm_from_obj(vm->type_object);
    cvm_incref(bases->items[0]);
    CvmValue tnm = cvm_string_new(vm, "QProp", 5);
    CvmType *tp = cvm_type_new(vm, tnm, bases, cdict, vm->type_type,
                               CVM_TPFLAG_HEAPTYPE | CVM_TPFLAG_BASETYPE | CVM_TPFLAG_DEFAULT_GETATTR);
    CvmInstance *inst = cvm_instance_new(vm, tp);

    /* Driver: def read_val(obj): return obj.val (LOAD_FAST_ATTR + NOP + RETURN) */
    uint32_t rcode[] = {
        mk_abx(CVM_OP_LOAD_FAST_ATTR, 0, 0),
        mk_abx(CVM_OP_NOP, 0, 0),
        mk_abx(CVM_OP_RETURN, 0, 0),
    };
    CvmCodeObject *rco = cvm_code_new(vm, rcode, 3, 1, 1, 0, 0, 1, 1, 4, 1, 0, tnm);
    cvm_code_set_const(vm, rco, 0, attr_name);
    CvmFunc *rfn = cvm_func_new(vm, rco, vm->globals, tnm);
    CvmValue arg = cvm_from_obj(inst);

    /* Call 1 populates attr_pic with CVM_IC_PROPERTY; Call 2 quickens to CVM_OP_LOAD_FAST_ATTR_PROP. */
    CvmValue v1 = cvm_call_value(vm, cvm_from_obj(rfn), &arg, 1, NULL);
    assert(cvm_is_smi(v1) && cvm_as_smi(v1) == 77);
    CvmValue v2 = cvm_call_value(vm, cvm_from_obj(rfn), &arg, 1, NULL);
    assert(cvm_is_smi(v2) && cvm_as_smi(v2) == 77);
    assert(cvm_decode_op(rco->code[0]) == CVM_OP_LOAD_FAST_ATTR_PROP);
    /* Call 3 hits the quickened handler directly. */
    CvmValue v3 = cvm_call_value(vm, cvm_from_obj(rfn), &arg, 1, NULL);
    assert(cvm_is_smi(v3) && cvm_as_smi(v3) == 77);

    /* Monkey-patch QProp.val = 99 and bump type_version -> must deopt cleanly! */
    cvm_dict_set(vm, tp->dict, attr_name, cvm_from_smi(99));
    cvm_type_modified(vm, tp);
    CvmValue v4 = cvm_call_value(vm, cvm_from_obj(rfn), &arg, 1, NULL);
    assert(cvm_is_smi(v4) && cvm_as_smi(v4) == 99);
    assert(cvm_decode_op(rco->code[0]) == CVM_OP_LOAD_FAST_ATTR);

    /* Test CALL_METHOD_PIC quickening to CVM_OP_CALL_METHOD_PIC_BUILTIN and deopt on receiver change. */
    uint32_t mcode[] = {
        mk_abx(CVM_OP_LOAD_FAST, 0, 0),
        mk_abx(CVM_OP_CALL_METHOD_PIC, 0, 0),
        mk_abx(CVM_OP_RETURN, 0, 0),
    };
    CvmValue mnm = cvm_string_new(vm, "upper", 5);
    CvmCodeObject *mco = cvm_code_new(vm, mcode, 3, 1, 1, 0, 0, 1, 1, 4, 1, 0, mnm);
    cvm_code_set_const(vm, mco, 0, mnm);
    CvmFunc *mfn = cvm_func_new(vm, mco, vm->globals, mnm);
    CvmValue s_in = cvm_string_new(vm, "abc", 3);
    CvmValue s1 = cvm_call_value(vm, cvm_from_obj(mfn), &s_in, 1, NULL);
    CvmValue s2 = cvm_call_value(vm, cvm_from_obj(mfn), &s_in, 1, NULL);
    assert(cvm_decode_op(mco->code[1]) == CVM_OP_CALL_METHOD_PIC_BUILTIN);
    CvmValue s3 = cvm_call_value(vm, cvm_from_obj(mfn), &s_in, 1, NULL);
    CvmValue expected = cvm_string_new(vm, "ABC", 3);
    assert(cvm_val_equal(s1, expected) && cvm_val_equal(s2, expected) && cvm_val_equal(s3, expected));
    cvm_decref(vm, s1); cvm_decref(vm, s2); cvm_decref(vm, s3); cvm_decref(vm, expected);
    /* Deopt when receiver changes to bytes. */
    CvmValue b_in = cvm_from_obj(cvm_bytes_new(vm, (const uint8_t *)"xyz", 3));
    CvmValue b1 = cvm_call_value(vm, cvm_from_obj(mfn), &b_in, 1, NULL);
    assert(!vm->exc_pending && cvm_is_obj(b1) && cvm_as_obj(b1)->kind == CVM_OBJ_BYTES);
    assert(cvm_decode_op(mco->code[1]) == CVM_OP_CALL_METHOD_PIC);
    cvm_decref(vm, b1);
    cvm_decref(vm, b_in);
    cvm_decref(vm, s_in);
    cvm_decref(vm, cvm_from_obj(mfn));
    cvm_decref(vm, cvm_from_obj(mco));
    cvm_decref(vm, mnm);

    cvm_decref(vm, cvm_from_obj(rfn));
    cvm_decref(vm, cvm_from_obj(rco));
    cvm_decref(vm, cvm_from_obj(inst));
    cvm_decref(vm, cvm_from_obj(tp));
    cvm_decref(vm, tnm);
    cvm_decref(vm, cvm_from_obj(bases));
    cvm_decref(vm, cvm_from_obj(cdict));
    cvm_decref(vm, attr_name);
    cvm_decref(vm, cvm_from_obj(prop));
    cvm_decref(vm, cvm_from_obj(gfn));
    cvm_decref(vm, cvm_from_obj(gco));
    cvm_decref(vm, gnm);
    cvm_gc_collect(vm);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_immortal_singletons_and_const_leaves(CvmVM *vm) {
    /* Builtin types and VM singletons must have CVM_OBJ_IMMORTAL set. */
    assert((vm->type_str->hdr.refcnt & CVM_OBJ_IMMORTAL) != 0);
    assert((vm->type_dict->hdr.refcnt & CVM_OBJ_IMMORTAL) != 0);
    assert((vm->type_object->hdr.refcnt & CVM_OBJ_IMMORTAL) != 0);
    assert(cvm_is_obj(vm->str___contains__));
    assert((cvm_as_obj(vm->str___contains__)->refcnt & CVM_OBJ_IMMORTAL) != 0);

    uint32_t rc_before = vm->type_str->hdr.refcnt;
    cvm_incref(cvm_from_obj(vm->type_str));
    cvm_decref(vm, cvm_from_obj(vm->type_str));
    cvm_decref(vm, cvm_from_obj(vm->type_str));
    assert(vm->type_str->hdr.refcnt == rc_before);

    /* Immortalize a heap string and leaf tuple; cvm_vm_destroy must free them to live_objects==0. */
    CvmValue s = cvm_string_new(vm, "immortal_test_const_str", 23);
    cvm_as_obj(s)->flags |= CVM_FLAG_INTERNED;
    cvm_immortalize(vm, cvm_as_obj(s));
    assert((cvm_as_obj(s)->refcnt & CVM_OBJ_IMMORTAL) != 0);
    CvmTuple *t = cvm_tuple_new(vm, 2);
    t->items[0] = s;
    t->items[1] = cvm_from_smi(123);
    cvm_immortalize(vm, &t->hdr);
    assert((t->hdr.refcnt & CVM_OBJ_IMMORTAL) != 0);
    /* Calling decref on immortal objects is a no-op; vm->immortals owns final teardown. */
    cvm_decref(vm, cvm_from_obj(t));
    cvm_decref(vm, s);
}

static void test_fused_small_dict_and_slab_list(CvmVM *vm) {
    /* 1. Fused CvmSmallDict lifecycle: create -> inline lookup -> clear -> re-insert -> copy -> grow -> cycle GC */
    CvmDict *d = cvm_dict_new(vm, 0);
    assert((d->hdr.flags & CVM_FLAG_DICT_INLINE_KEYS) != 0);
    uint8_t orig_cls = cvm_hdr_size_cls(&d->hdr);
#ifndef CVM_ASAN_MALLOC
    assert(orig_cls < CVM_SLAB_NUM_CLASSES);
#endif
    assert(d->keys == &((CvmSmallDict *)d)->inline_keys);
    assert(d->keys->dk_inline == 1);

    CvmValue k1 = cvm_string_new(vm, "alpha", 5);
    CvmValue k2 = cvm_string_new(vm, "beta_long_key", 13);
    CvmValue k3 = cvm_string_new(vm, "gamma", 5);
    CvmValue k4 = cvm_string_new(vm, "delta_long_key", 14);
    CvmValue k5 = cvm_string_new(vm, "eps", 3);
    cvm_dict_set_str(vm, d, k1, cvm_from_smi(10));
    cvm_dict_set_str(vm, d, k2, cvm_from_smi(20));
    cvm_dict_set_str(vm, d, k3, cvm_from_smi(30));
    cvm_dict_set_str(vm, d, k4, cvm_from_smi(40));
    cvm_dict_set_str(vm, d, k5, cvm_from_smi(50));
    assert(d->count == 5);
    assert((d->hdr.flags & CVM_FLAG_DICT_INLINE_KEYS) != 0);

    CvmValue out = CVM_UNBOUND;
    assert(cvm_dict_get_str(d, k2, &out) && cvm_as_smi(out) == 20);
    CvmValue k2_dup = cvm_string_new(vm, "beta_long_key", 13);
    assert(cvm_dict_get_str(d, k2_dup, &out) && cvm_as_smi(out) == 20);
    cvm_decref(vm, k2_dup);
    CvmValue kmiss = cvm_string_new(vm, "missing_key", 11);
    assert(!cvm_dict_get_str(d, kmiss, &out));
    cvm_decref(vm, kmiss);

    /* Inline clear() stays inline with zero realloc/free */
    cvm_dict_clear(vm, d);
    assert(d->count == 0);
    assert((d->hdr.flags & CVM_FLAG_DICT_INLINE_KEYS) != 0);
    assert(d->keys == &((CvmSmallDict *)d)->inline_keys);
    assert(!cvm_dict_get_str(d, k1, &out));

    /* Re-insert & copy: copy must have independent inline keys */
    cvm_dict_set_str(vm, d, k1, cvm_from_smi(101));
    cvm_dict_set_str(vm, d, k2, cvm_from_smi(202));
    CvmDict *cp = cvm_dict_copy(vm, d);
    assert((cp->hdr.flags & CVM_FLAG_DICT_INLINE_KEYS) != 0);
    assert(cp->keys != d->keys);
    assert(cvm_dict_get_str(cp, k1, &out) && cvm_as_smi(out) == 101);
    assert(cvm_dict_get_str(cp, k2, &out) && cvm_as_smi(out) == 202);
    cvm_decref(vm, cvm_from_obj(cp));

    /* Grow past 5 entries -> clears CVM_FLAG_DICT_INLINE_KEYS, preserves hdr.size_cls */
    cvm_dict_set_str(vm, d, k3, cvm_from_smi(303));
    cvm_dict_set_str(vm, d, k4, cvm_from_smi(404));
    cvm_dict_set_str(vm, d, k5, cvm_from_smi(505));
    CvmValue k6 = cvm_string_new(vm, "zeta_long_key", 13);
    cvm_dict_set_str(vm, d, k6, cvm_from_smi(606));
    assert(d->count == 6);
    assert((d->hdr.flags & CVM_FLAG_DICT_INLINE_KEYS) == 0);
    assert(cvm_hdr_size_cls(&d->hdr) == orig_cls);
    assert(d->keys->dk_inline == 0);
#ifndef CVM_ASAN_MALLOC
    assert(d->keys->dk_slab_cls < CVM_SLAB_NUM_CLASSES);
#endif
    assert(cvm_dict_get_str(d, k6, &out) && cvm_as_smi(out) == 606);

    /* Grow past 128 slots to exercise signed int16_t compact index reads */
    for (int i = 0; i < 150; i++) {
        char buf[32];
        int n = snprintf(buf, sizeof(buf), "key_large_%d", i);
        CvmValue ks = cvm_string_new(vm, buf, (uint32_t)n);
        cvm_dict_set_str(vm, d, ks, cvm_from_smi(i));
        cvm_decref(vm, ks);
    }
    assert(d->keys->dk_size >= 256U);
    CvmValue probe = cvm_string_new(vm, "key_large_149", 13);
    assert(cvm_dict_get_str(d, probe, &out) && cvm_as_smi(out) == 149);
    cvm_decref(vm, probe);
    cvm_dict_clear(vm, d);
    assert(d->count == 0);
    cvm_dict_set_str(vm, d, k1, cvm_from_smi(7));
    assert(cvm_dict_get_str(d, k1, &out) && cvm_as_smi(out) == 7);

    cvm_decref(vm, k1);
    cvm_decref(vm, k2);
    cvm_decref(vm, k3);
    cvm_decref(vm, k4);
    cvm_decref(vm, k5);
    cvm_decref(vm, k6);
    cvm_decref(vm, cvm_from_obj(d));

    /* 2. Cycle GC teardown on an inline small dict */
    CvmDict *cyc = cvm_dict_new(vm, 0);
    assert((cyc->hdr.flags & CVM_FLAG_DICT_INLINE_KEYS) != 0);
    CvmValue kself = cvm_string_new(vm, "self", 4);
    cvm_dict_set_str(vm, cyc, kself, cvm_from_obj(cyc));
    cvm_decref(vm, kself);
    cvm_decref(vm, cvm_from_obj(cyc));
    assert(cvm_gc_collect(vm) >= 1);

    /* 3. Split-table dict with slab-backed d->values -> combine -> dealloc */
    CvmValue skeys[3] = {
        cvm_string_new(vm, "type", 4),
        cvm_string_new(vm, "method", 6),
        cvm_string_new(vm, "path_info", 9),
    };
    CvmValue svals[3] = {
        cvm_string_new(vm, "http", 4),
        cvm_string_new(vm, "GET", 3),
        cvm_string_new(vm, "/index", 6),
    };
    CvmDictKeys *sdk = cvm_dict_keys_new_split(vm, skeys, 3);
    assert(sdk != NULL);
#ifndef CVM_ASAN_MALLOC
    assert(sdk->dk_slab_cls < CVM_SLAB_NUM_CLASSES);
#endif
    CvmDict *sd = cvm_dict_new_split(vm, sdk, svals);
#ifndef CVM_ASAN_MALLOC
    assert((uint8_t)sd->hdr.aux < CVM_SLAB_NUM_CLASSES);
#endif
    assert(cvm_dict_get_str(sd, skeys[2], &out) && cvm_val_equal(out, svals[2]));
    CvmValue extra_k = cvm_string_new(vm, "extra_key", 9);
    cvm_dict_set_str(vm, sd, extra_k, cvm_from_smi(99));
    assert(sd->values == NULL && (uint8_t)sd->hdr.aux == CVM_SLAB_HEAP_CLS);
    assert(cvm_dict_get_str(sd, extra_k, &out) && cvm_as_smi(out) == 99);
    cvm_decref(vm, extra_k);
    cvm_decref(vm, cvm_from_obj(sd));
    cvm_dict_keys_decref(vm, sdk);
    for (int i = 0; i < 3; i++) {
        cvm_decref(vm, skeys[i]);
        cvm_decref(vm, svals[i]);
    }

    /* 4. Slab-backed CvmList: create -> grow within slab -> grow to heap -> clear -> cycle GC */
    CvmList *lst = cvm_list_new(vm, 4);
#ifndef CVM_ASAN_MALLOC
    assert(cvm_list_buf_cls(lst) < CVM_SLAB_NUM_CLASSES);
#endif
    for (int i = 0; i < 16; i++) {
        cvm_list_append(vm, lst, cvm_from_smi(i));
    }
    assert(lst->len == 16 && lst->cap <= 32);
#ifndef CVM_ASAN_MALLOC
    assert(cvm_list_buf_cls(lst) < CVM_SLAB_NUM_CLASSES);
#endif
    for (int i = 16; i < 40; i++) {
        cvm_list_append(vm, lst, cvm_from_smi(i));
    }
    assert(lst->len == 40 && lst->cap >= 40 && cvm_list_buf_cls(lst) == CVM_SLAB_HEAP_CLS);
    for (int i = 0; i < 40; i++) {
        assert(cvm_as_smi(lst->items[i]) == i);
    }
    cvm_list_clear(vm, lst);
    assert(lst->len == 0 && lst->cap == 0 && lst->items == NULL);
    cvm_list_append(vm, lst, cvm_from_smi(123));
    assert(lst->len == 1);
#ifndef CVM_ASAN_MALLOC
    assert(cvm_list_buf_cls(lst) < CVM_SLAB_NUM_CLASSES);
#endif
    cvm_list_append(vm, lst, cvm_from_obj(lst)); /* self cycle */
    cvm_decref(vm, cvm_from_obj(lst));
    assert(cvm_gc_collect(vm) >= 1);
}

static void test_global_string_interning(CvmVM *vm) {
    CvmValue s1 = cvm_string_new(vm, "cross_module_identifier_key", 27);
    CvmValue s2 = cvm_string_new(vm, "cross_module_identifier_key", 27);
    assert(s1 != s2);

    CvmValue i1 = cvm_string_intern_take(vm, s1);
    assert(i1 == s1);
    assert((cvm_as_obj(i1)->flags & CVM_FLAG_INTERNED) != 0);
    assert((cvm_as_obj(i1)->refcnt & CVM_OBJ_IMMORTAL) != 0);

    /* Second intern hit must decref s2 and return canonical pointer i1. */
    CvmValue i2 = cvm_string_intern_take(vm, s2);
    assert(i2 == i1);

    /* Dict lookup hits pointer-equality fast path and non-interned fallback. */
    CvmDict *d = cvm_dict_new(vm, 8);
    cvm_dict_set_str(vm, d, i1, cvm_from_smi(42));
    CvmValue out = CVM_UNBOUND;
    assert(cvm_dict_get_str(d, i2, &out) && out == cvm_from_smi(42));
    CvmValue s3 = cvm_string_new(vm, "cross_module_identifier_key", 27);
    assert(s3 != i1);
    out = CVM_UNBOUND;
    assert(cvm_dict_get_str(d, s3, &out) && out == cvm_from_smi(42));
    cvm_decref(vm, s3);
    cvm_decref(vm, cvm_from_obj(d));
}

static void test_sstr_7byte_and_simd_scan(CvmVM *vm) {
    /* 7-byte ASCII stays inline SSTR; 8-byte ASCII allocates heap CvmString. */
    CvmValue s7 = cvm_string_new(vm, "__str__", 7);
    assert(cvm_is_sstr(s7));
    assert(cvm_sstr_len(s7) == 7);
    char buf[8];
    cvm_sstr_bytes(s7, buf);
    assert(strcmp(buf, "__str__") == 0);

    CvmValue s7b = cvm_string_new_ascii(vm, "version", 7);
    assert(cvm_is_sstr(s7b));
    assert(cvm_str_cmp(s7, s7b) < 0);
    assert(cvm_str_cmp(s7b, s7) > 0);
    assert(cvm_str_cmp(s7, s7) == 0);

    /* Concat 3 + 4 = 7 stays inline SSTR; 4 + 4 = 8 allocates heap. */
    CvmValue a3 = cvm_string_new(vm, "abc", 3);
    CvmValue b4 = cvm_string_new(vm, "defg", 4);
    CvmValue c7 = cvm_string_concat(vm, a3, b4);
    assert(cvm_is_sstr(c7));
    assert(cvm_sstr_len(c7) == 7);
    cvm_sstr_bytes(c7, buf);
    assert(strcmp(buf, "abcdefg") == 0);

    CvmValue c8 = cvm_string_concat(vm, b4, b4);
    assert(cvm_is_obj(c8) && cvm_as_obj(c8)->kind == CVM_OBJ_STRING);
    assert(((CvmString *)cvm_as_obj(c8))->len == 8);
    cvm_decref(vm, c8);

    /* Non-ASCII <= 7 bytes must stay heap CvmString (never SSTR). */
    CvmValue utf = cvm_string_new(vm, "caf\xc3\xa9", 5);
    assert(cvm_is_obj(utf) && cvm_as_obj(utf)->kind == CVM_OBJ_STRING);
    cvm_decref(vm, utf);

    /* Int-to-str up to 7 digits stays inline SSTR. */
    CvmValue num7 = cvm_val_to_str(vm, cvm_from_smi(1234567));
    assert(cvm_is_sstr(num7) && cvm_sstr_len(num7) == 7);
    cvm_sstr_bytes(num7, buf);
    assert(strcmp(buf, "1234567") == 0);
}

/* Regression: a type whose __slots__ contains "__dict__" keeps its inline
 * slot_names allocation sized to the declared slots; shape transitions must
 * not inflate num_fixed_slots past that allocation (heap-buffer-overflow
 * detected by ASan in cvm_type_dealloc). */
static void test_slots_with_dict_no_slot_inflation(CvmVM *vm) {
    CvmValue nv = cvm_string_new(vm, "S", 1);
    CvmTuple *bases = cvm_tuple_new(vm, 1);
    bases->items[0] = cvm_from_obj(vm->type_object);
    cvm_incref(bases->items[0]);
    CvmDict *ns = cvm_dict_new(vm, 8);
    CvmValue k_slots = cvm_string_new(vm, "__slots__", 9);
    CvmValue slots_s = cvm_string_new(vm, "__dict__", 8);
    cvm_dict_set(vm, ns, k_slots, slots_s);
    cvm_decref(vm, k_slots);
    cvm_decref(vm, slots_s);
    CvmType *t = cvm_type_new(vm, nv, bases, ns, vm->type_type, CVM_TPFLAG_HEAPTYPE);
    cvm_decref(vm, nv);
    cvm_decref(vm, cvm_from_obj(bases));
    cvm_decref(vm, cvm_from_obj(ns));
    assert(t != NULL);
    uint16_t declared = t->num_fixed_slots;
    CvmInstance *inst = cvm_instance_new(vm, t);
    CvmValue self = cvm_from_obj(inst);
    const char *names[] = { "a", "b", "c", "d", "e" };
    for (int i = 0; i < 5; i++) {
        CvmValue k = cvm_string_new(vm, names[i], 1);
        CvmValue val = cvm_from_smi(i);
        assert(cvm_setattr(vm, self, k, val));
        cvm_decref(vm, k);
    }
    assert(t->num_fixed_slots == declared);
    cvm_decref(vm, self);
    cvm_decref(vm, cvm_from_obj(t));
    /* Freed by VM teardown: assert only the final zero-live invariant. */
}

/* Regression: ExceptionGroup construction/split and Template/Interpolation
 * attribute round-trip (native types added for pytest parity). */
static void test_excgroup_and_template_types(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);
    CvmValue ve = cvm_from_obj(cvm_exception_from_cstr(vm, vm->type_value_error, "v"));
    CvmValue items[1] = { ve };
    CvmValue msg = cvm_string_new(vm, "g", 1);
    CvmValue eg = cvm_excgroup_new(vm, vm->type_excgroup, msg, items, 1);
    cvm_decref(vm, msg);
    cvm_decref(vm, ve);
    assert(cvm_excgroup_is_group(vm, eg));
    CvmValue match = CVM_NONE, rest = CVM_NONE;
    CvmValue cond = cvm_from_obj(vm->type_value_error);
    assert(cvm_excgroup_split(vm, eg, cond, &match, &rest));
    assert(match != CVM_NONE);
    assert(rest == CVM_NONE);
    cvm_decref(vm, match);
    cvm_decref(vm, eg);

    CvmValue interp = cvm_make_interpolation_obj(vm, cvm_from_smi(42),
                                                cvm_from_sstr("x", 1), CVM_NONE,
                                                cvm_from_sstr("", 0));
    CvmValue parts[6] = { cvm_from_sstr("v=", 2), cvm_from_smi(42), cvm_from_sstr("x", 1),
                         CVM_NONE, cvm_from_sstr("", 0), cvm_from_sstr("!", 1) };
    CvmValue tpl = cvm_make_template_parts(vm, parts, 1);
    CvmValue k_i = cvm_string_new(vm, "interpolations", 14);
    CvmValue got_i = cvm_getattr(vm, tpl, k_i);
    cvm_decref(vm, k_i);
    assert(cvm_is_obj(got_i) && cvm_as_obj(got_i)->kind == CVM_OBJ_TUPLE);
    assert(((CvmTuple *)cvm_as_obj(got_i))->len == 1);
    cvm_decref(vm, got_i);
    cvm_decref(vm, interp);
    cvm_decref(vm, tpl);
    (void)base_live; /* shape chains hang off VM-singleton types until teardown */
}

static bool c_test_str_eq(CvmValue v, const char *want) {
    if (cvm_is_sstr(v)) {
        char buf[8];
        cvm_sstr_bytes(v, buf);
        return strcmp(buf, want) == 0;
    }
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    if (!cvm_is_obj(v)) return false;
    if (!cvm_str_view(v, tmp, &p, &len)) return false;
    size_t wl = strlen(want);
    return len == wl && memcmp(p, want, wl) == 0;
}

static void test_mappingproxy_and_code_metadata(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* Code metadata: stored varnames are in source order
     * (a, b, args, c, kw, x, y); co_varnames must present CPython order
     * (a, b, c, args, kw, x, y) and co_argcount must exclude
     * kwonly, var-positional, and var-keyword parameters. */
    CvmValue name = cvm_string_new(vm, "f", 1);
    CvmValue fname = cvm_string_new(vm, "t.py", 4);
    CvmCodeObject *co = cvm_code_new(vm, NULL, 0, 0, 7, 0, 0, 7, 5, 9, 3,
                                     CVM_CO_OPTIMIZED | CVM_CO_NEWLOCALS |
                                         CVM_CO_VARARGS | CVM_CO_VARKEYWORDS,
                                     name);
    cvm_code_set_metadata(vm, co, fname, name, 1, 1, 2, 0, 0, 2, 4, 5, 0, 0, 0);
    const char *src_names[7] = { "a", "b", "args", "c", "kw", "x", "y" };
    for (uint32_t i = 0; i < 7; i++) {
        CvmValue nv = cvm_string_new(vm, src_names[i], (uint32_t)strlen(src_names[i]));
        cvm_code_set_varname(vm, co, i, nv);
        cvm_decref(vm, nv);
    }
    CvmValue cov = cvm_from_obj(co);

    CvmValue k_arg = cvm_string_new(vm, "co_argcount", 11);
    CvmValue v_arg = cvm_getattr(vm, cov, k_arg);
    cvm_decref(vm, k_arg);
    assert(cvm_is_smi(v_arg) && cvm_as_smi(v_arg) == 2);
    cvm_decref(vm, v_arg);

    CvmValue k_vn = cvm_string_new(vm, "co_varnames", 11);
    CvmValue v_vn = cvm_getattr(vm, cov, k_vn);
    cvm_decref(vm, k_vn);
    assert(cvm_is_obj(v_vn) && cvm_as_obj(v_vn)->kind == CVM_OBJ_TUPLE);
    CvmTuple *vt = (CvmTuple *)cvm_as_obj(v_vn);
    assert(vt->len == 7);
    const char *want_names[7] = { "a", "b", "c", "args", "kw", "x", "y" };
    for (uint32_t i = 0; i < 7; i++) {
        assert(c_test_str_eq(vt->items[i], want_names[i]));
    }
    cvm_decref(vm, v_vn);

    CvmValue k_nl = cvm_string_new(vm, "co_nlocals", 10);
    CvmValue v_nl = cvm_getattr(vm, cov, k_nl);
    cvm_decref(vm, k_nl);
    assert(cvm_is_smi(v_nl) && cvm_as_smi(v_nl) == 7);
    cvm_decref(vm, v_nl);

    /* mappingproxy over a plain dict: type call, item access, len,
     * iteration, and read-only enforcement. */
    CvmDict *d = cvm_dict_new(vm, 4);
    CvmValue ka = cvm_string_new(vm, "a", 1);
    cvm_dict_set(vm, d, ka, cvm_from_smi(1));
    cvm_decref(vm, ka);
    CvmValue dv = cvm_from_obj(d);
    CvmValue mpv = cvm_type_call(vm, vm->type_mappingproxy, &dv, 1, NULL);
    assert(cvm_is_obj(mpv) && cvm_as_obj(mpv)->kind == CVM_OBJ_MAPPINGPROXY);
    assert(cvm_val_len(vm, mpv) == 1);

    CvmValue k_gi = cvm_string_new(vm, "__getitem__", 11);
    CvmValue gi = cvm_getattr(vm, mpv, k_gi);
    cvm_decref(vm, k_gi);
    assert(gi != CVM_UNBOUND);
    CvmValue key = cvm_string_new(vm, "a", 1);
    CvmValue got = cvm_call_value(vm, gi, &key, 1, NULL);
    cvm_decref(vm, gi);
    assert(cvm_is_smi(got) && cvm_as_smi(got) == 1);
    cvm_decref(vm, got);

    CvmValue it = cvm_get_iter(vm, mpv);
    assert(it != CVM_UNBOUND);
    bool exhausted = false;
    CvmValue first = cvm_iter_next(vm, it, &exhausted);
    assert(!exhausted && c_test_str_eq(first, "a"));
    cvm_decref(vm, first);
    cvm_decref(vm, it);

    CvmValue k_si = cvm_string_new(vm, "__setitem__", 11);
    CvmValue si = cvm_getattr(vm, mpv, k_si);
    cvm_decref(vm, k_si);
    CvmValue sargs[2] = { key, cvm_from_smi(2) };
    CvmValue sr = cvm_call_value(vm, si, sargs, 2, NULL);
    cvm_decref(vm, si);
    assert(sr == CVM_UNBOUND && vm->exc_pending);
    assert(strcmp(vm->exc_type, "TypeError") == 0);
    cvm_clear_exception(vm);
    cvm_decref(vm, key);

    cvm_decref(vm, mpv);
    cvm_decref(vm, dv);
    cvm_decref(vm, cov);
    cvm_decref(vm, name);
    cvm_decref(vm, fname);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_complex_and_code_replace(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* Complex constants: repr, real/imag attrs, equality via __eq__. */
    CvmValue z = cvm_complex_new(vm, 1.0, 2.0);
    CvmValue zr = cvm_val_to_repr(vm, z);
    assert(c_test_str_eq(zr, "(1+2j)"));
    cvm_decref(vm, zr);
    CvmValue k_real = cvm_string_new(vm, "real", 4);
    CvmValue vre = cvm_getattr(vm, z, k_real);
    cvm_decref(vm, k_real);
    assert(cvm_is_obj(vre) && cvm_as_obj(vre)->kind == CVM_OBJ_FLOAT);
    assert(((const CvmFloat *)cvm_as_obj(vre))->val == 1.0);
    cvm_decref(vm, vre);
    CvmValue k_imag = cvm_string_new(vm, "imag", 4);
    CvmValue vim = cvm_getattr(vm, z, k_imag);
    cvm_decref(vm, k_imag);
    assert(cvm_is_obj(vim) && cvm_as_obj(vim)->kind == CVM_OBJ_FLOAT);
    assert(((const CvmFloat *)cvm_as_obj(vim))->val == 2.0);
    cvm_decref(vm, vim);
    CvmValue z2 = cvm_complex_new(vm, 1.0, 2.0);
    CvmValue k_eq = cvm_string_new(vm, "__eq__", 6);
    CvmValue eqfn = cvm_getattr(vm, z, k_eq);
    cvm_decref(vm, k_eq);
    assert(eqfn != CVM_UNBOUND);
    CvmValue eqargs[1] = { z2 };
    CvmValue eqr = cvm_call_value(vm, eqfn, eqargs, 1, NULL);
    cvm_decref(vm, eqfn);
    assert(eqr == CVM_TRUE);
    cvm_decref(vm, z);
    cvm_decref(vm, z2);

    /* code.replace(co_name=...): clone with new name, qualname preserved,
     * original untouched. */
    CvmValue name = cvm_string_new(vm, "f", 1);
    CvmValue fname = cvm_string_new(vm, "t.py", 4);
    CvmCodeObject *co = cvm_code_new(vm, NULL, 0, 0, 0, 0, 0, 0, 0, 1, 1,
                                     CVM_CO_OPTIMIZED | CVM_CO_NEWLOCALS, name);
    cvm_code_set_metadata(vm, co, fname, name, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0);
    CvmValue cov = cvm_from_obj(co);
    CvmValue k_rep = cvm_string_new(vm, "replace", 7);
    CvmValue rep = cvm_getattr(vm, cov, k_rep);
    cvm_decref(vm, k_rep);
    assert(rep != CVM_UNBOUND);
    CvmDict *kw = cvm_dict_new(vm, 4);
    CvmValue kk = cvm_string_new(vm, "co_name", 7);
    CvmValue nv = cvm_string_new(vm, "renamed", 7);
    cvm_dict_set(vm, kw, kk, nv);
    cvm_decref(vm, kk);
    cvm_decref(vm, nv);
    CvmValue newco = cvm_call_value(vm, rep, NULL, 0, kw);
    cvm_decref(vm, rep);
    cvm_decref(vm, cvm_from_obj(kw));
    assert(newco != CVM_UNBOUND && !vm->exc_pending);
    CvmValue k_name = cvm_string_new(vm, "co_name", 7);
    CvmValue got_name = cvm_getattr(vm, newco, k_name);
    assert(c_test_str_eq(got_name, "renamed"));
    cvm_decref(vm, got_name);
    CvmValue k_qual = cvm_string_new(vm, "co_qualname", 11);
    CvmValue got_qual = cvm_getattr(vm, newco, k_qual);
    cvm_decref(vm, k_qual);
    assert(c_test_str_eq(got_qual, "f"));
    cvm_decref(vm, got_qual);
    CvmValue orig_name = cvm_getattr(vm, cov, k_name);
    cvm_decref(vm, k_name);
    assert(c_test_str_eq(orig_name, "f"));
    cvm_decref(vm, orig_name);
    cvm_decref(vm, newco);
    cvm_decref(vm, cov);
    cvm_decref(vm, name);
    cvm_decref(vm, fname);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_unicode_classification_and_code_type(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);
    /* XID_Start / XID_Continue / word classification on key codepoints. */
    assert(cvm_uni_is_xid_start('a'));
    assert(cvm_uni_is_xid_start('_'));
    assert(cvm_uni_is_xid_start(0x00E9));   /* e-acute */
    assert(cvm_uni_is_xid_start(0x1885));   /* Mongolian (jinja lexer case) */
    assert(cvm_uni_is_xid_start(0x2118));   /* script capital P */
    assert(cvm_uni_is_xid_start(0x212E));   /* estimated symbol (Ll) */
    assert(cvm_uni_is_xid_start(0x4E2D));   /* CJK */
    assert(cvm_uni_is_xid_start(0x3042));   /* Hiragana */
    assert(!cvm_uni_is_xid_start('1'));
    assert(!cvm_uni_is_xid_start(0x00B7));  /* middle dot: continue only */
    assert(!cvm_uni_is_xid_start(0x1F40D)); /* snake emoji */
    assert(cvm_uni_is_xid_continue(0x00B7));
    assert(cvm_uni_is_xid_continue('5'));
    assert(cvm_uni_is_xid_continue(0x0301)); /* combining acute */
    assert(!cvm_uni_is_xid_continue(0x1F40D));
    assert(!cvm_uni_is_xid_continue('-'));
    assert(cvm_uni_is_word('a'));
    assert(cvm_uni_is_word(0x0660));  /* Arabic-Indic digit */
    assert(cvm_uni_is_word(0x2460));  /* circled digit one (No) */
    assert(!cvm_uni_is_word(0x1F40D));
    assert(!cvm_uni_is_word(0x00B7));
    assert(!cvm_uni_is_word(' '));
    /* Native code type exists and reports code objects. */
    assert(vm->type_code != NULL);
    {
        char nbuf[16];
        const char *np = NULL;
        uint32_t nl = 0;
        assert(cvm_str_view(vm->type_code->name, nbuf, &np, &nl));
        assert(nl == 4 && memcmp(np, "code", 4) == 0);
        CvmValue coname = cvm_string_new(vm, "<test>", 6);
        CvmCodeObject *co = cvm_code_new(vm, NULL, 0, 0, 0, 0, 0, 0, 0, 0, 1,
                                         CVM_CO_OPTIMIZED | CVM_CO_NEWLOCALS, coname);
        assert(co != NULL);
        assert(cvm_val_type(vm, cvm_from_obj(co)) == vm->type_code);
        cvm_decref(vm, cvm_from_obj(co));
        cvm_decref(vm, coname);
    }
    assert(cvm_live_objects(vm) == base_live);
}

static void test_module_make_spec_borrowed_refs(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* Machinery stand-in owned solely by vm->modules. */
    CvmValue mach_name = cvm_string_new(vm, "importlib.machinery", 19);
    CvmModule *mach_mod = cvm_module_new(vm, mach_name);
    cvm_decref(vm, mach_name);
    CvmValue mach_key = cvm_string_new(vm, "importlib.machinery", 19);
    cvm_dict_set(vm, vm->modules, mach_key, cvm_from_obj(mach_mod));
    cvm_decref(vm, mach_key);
    cvm_decref(vm, cvm_from_obj(mach_mod));
    assert(cvm_as_obj(cvm_from_obj(mach_mod))->refcnt == 1);

    /* Target module whose dict solely owns __file__ and __path__. */
    CvmValue tname = cvm_string_new(vm, "fakemod", 7);
    CvmModule *tmod = cvm_module_new(vm, tname);
    cvm_decref(vm, tname);
    CvmValue filev = cvm_string_new(vm, "fakemod.py", 10);
    CvmValue kf = cvm_string_new(vm, "__file__", 8);
    cvm_dict_set(vm, tmod->dict, kf, filev);
    cvm_decref(vm, kf);
    cvm_decref(vm, filev);
    CvmList *path = cvm_list_new(vm, 1);
    CvmValue kp = cvm_string_new(vm, "__path__", 8);
    cvm_dict_set(vm, tmod->dict, kp, cvm_from_obj(path));
    cvm_decref(vm, kp);
    cvm_decref(vm, cvm_from_obj(path));
    assert(cvm_as_obj(cvm_from_obj(path))->refcnt == 1);

    uint64_t before = cvm_live_objects(vm);
    /* The stand-in has no SourceFileLoader, so construction fails soft;
     * none of the borrowed values may be released by the attempt. */
    bool made = cvm_module_make_spec(vm, tmod);
    assert(!made);
    assert(cvm_as_obj(cvm_from_obj(mach_mod))->refcnt == 1);
    assert(cvm_as_obj(cvm_from_obj(path))->refcnt == 1);
    assert(cvm_live_objects(vm) == before);

    cvm_decref(vm, cvm_from_obj(tmod));
    CvmValue cleanup_key = cvm_string_new(vm, "importlib.machinery", 19);
    cvm_dict_del(vm, vm->modules, cleanup_key);
    cvm_decref(vm, cleanup_key);
    assert(cvm_live_objects(vm) == base_live);
}

static void test_gc_teardown_borrowed_owner(CvmVM *vm) {
    /* Reap any unreachable garbage left by earlier cases so the snapshot
     * below measures only this scenario. */
    while (cvm_gc_collect(vm) > 0) {}
    uint64_t base_live = cvm_live_objects(vm);

    /* Mirrors the sys.modules shape at VM destroy: a modules dict and a
     * parent package dict both own the child module, and the child dict
     * points back at the modules dict, closing an unreachable cycle once
     * the creator references are dropped. */
    CvmDict *modules = cvm_dict_new(vm, 64);
    CvmValue pname = cvm_string_new(vm, "pkg", 3);
    CvmModule *parent = cvm_module_new(vm, pname);
    cvm_decref(vm, pname);
    CvmValue cname = cvm_string_new(vm, "pkg.child", 9);
    CvmModule *child = cvm_module_new(vm, cname);
    cvm_decref(vm, cname);

    CvmValue kchild = cvm_string_new(vm, "pkg.child", 9);
    cvm_dict_set(vm, modules, kchild, cvm_from_obj(child));
    cvm_decref(vm, kchild);
    CvmValue kpkg = cvm_string_new(vm, "pkg", 3);
    cvm_dict_set(vm, modules, kpkg, cvm_from_obj(parent));
    cvm_decref(vm, kpkg);
    CvmValue kattr = cvm_string_new(vm, "child", 5);
    cvm_dict_set(vm, parent->dict, kattr, cvm_from_obj(child));
    cvm_decref(vm, kattr);
    CvmValue kmod = cvm_string_new(vm, "modules", 7);
    cvm_dict_set(vm, child->dict, kmod, cvm_from_obj(modules));
    cvm_decref(vm, kmod);
    CvmValue kself = cvm_string_new(vm, "parent", 6);
    cvm_dict_set(vm, child->dict, kself, cvm_from_obj(parent));
    cvm_decref(vm, kself);

    /* Drop creator references; the cycle keeps every member alive. */
    cvm_decref(vm, cvm_from_obj(modules));
    cvm_decref(vm, cvm_from_obj(parent));
    cvm_decref(vm, cvm_from_obj(child));
    assert(cvm_as_obj(cvm_from_obj(child))->refcnt == 2);

    /* Simulate one owner holding the child through a borrowed store: the
     * refcount now covers only one of the two owning dicts. The clear
     * pass must still not free the child before its own clear runs
     * (heap-use-after-free under CVM_ASAN_MALLOC on the old pin). */
    cvm_decref(vm, cvm_from_obj(child));
    assert(cvm_as_obj(cvm_from_obj(child))->refcnt == 1);

    assert(cvm_gc_collect(vm) >= 5);
    assert(cvm_live_objects(vm) == base_live);
}

/* Flat-buffer helpers mirroring appendFlatCode / flat_read_code layout. */
static size_t flat_put_u8(uint8_t *dst, uint8_t v) { memcpy(dst, &v, 1); return 1; }
static size_t flat_put_u16(uint8_t *dst, uint16_t v) { memcpy(dst, &v, 2); return 2; }
static size_t flat_put_i16(uint8_t *dst, int16_t v) { memcpy(dst, &v, 2); return 2; }
static size_t flat_put_u32(uint8_t *dst, uint32_t v) { memcpy(dst, &v, 4); return 4; }
static size_t flat_put_i32(uint8_t *dst, int32_t v) { memcpy(dst, &v, 4); return 4; }
static size_t flat_put_i64(uint8_t *dst, int64_t v) { memcpy(dst, &v, 8); return 8; }
static size_t flat_put_f64(uint8_t *dst, double v) { memcpy(dst, &v, 8); return 8; }
static size_t flat_put_str(uint8_t *dst, const char *s, uint32_t n) {
    size_t o = flat_put_u32(dst, n);
    memcpy(dst + o, s, n);
    return o + n;
}

static const uint32_t kFlatWords[3] = { 0xF1010203U, 0xF2A0B0C0U, 0xF30BADF0U };

static size_t build_flat_code(uint8_t *dst, const char *name, uint32_t name_len,
                              const char *file, uint32_t file_len,
                              const char *qual, uint32_t qual_len) {
    size_t o = 0;
    o += flat_put_str(dst + o, name, name_len);
    o += flat_put_str(dst + o, file, file_len);
    o += flat_put_str(dst + o, qual, qual_len);
    o += flat_put_u32(dst + o, 3); /* code_len */
    o += flat_put_u32(dst + o, 3); /* consts_len */
    o += flat_put_u32(dst + o, 1); /* varnames_len */
    o += flat_put_u32(dst + o, 1); /* exc_len */
    o += flat_put_u32(dst + o, 1); /* line_len */
    o += flat_put_u32(dst + o, 0); /* param_names_len */
    o += flat_put_u32(dst + o, 0); /* cellvars_len */
    o += flat_put_u32(dst + o, 0); /* freevars_len */
    o += flat_put_u32(dst + o, 1); /* cell_param_len */
    o += flat_put_u16(dst + o, 1);  /* num_locals */
    o += flat_put_u16(dst + o, 0);  /* num_params */
    o += flat_put_u16(dst + o, 16); /* max_stack */
    o += flat_put_u16(dst + o, 1);  /* first_lineno */
    o += flat_put_u32(dst + o, 0);  /* co_flags */
    o += flat_put_u16(dst + o, 0);  /* posonly */
    o += flat_put_u16(dst + o, 0);  /* kwonly */
    o += flat_put_u16(dst + o, 0);  /* pos_param_cnt */
    o += flat_put_u16(dst + o, 0);  /* dc_base */
    o += flat_put_u16(dst + o, 0);  /* dc_cnt */
    o += flat_put_i16(dst + o, -1); /* varargs_idx */
    o += flat_put_i16(dst + o, -1); /* varkw_idx */
    for (uint32_t i = 0; i < 3; i++) {
        o += flat_put_u32(dst + o, kFlatWords[i]);
    }
    /* exc entry: start=0 end=1 target=2 depth=0 push_lasti=0 */
    o += flat_put_i32(dst + o, 0);
    o += flat_put_i32(dst + o, 1);
    o += flat_put_i32(dst + o, 2);
    o += flat_put_i32(dst + o, 0);
    o += flat_put_u8(dst + o, 0);
    /* line entry: start=0 end=3 line=1 col=0 */
    o += flat_put_u32(dst + o, 0);
    o += flat_put_u32(dst + o, 3);
    o += flat_put_u32(dst + o, 1);
    o += flat_put_u32(dst + o, 0);
    /* cell_param_indices[0] = -1 */
    o += flat_put_i32(dst + o, -1);
    /* varnames[0]: STRING "loc" */
    o += flat_put_u8(dst + o, 8);
    o += flat_put_str(dst + o, "loc", 3);
    /* consts[0]: INT64 -1234567890123 */
    o += flat_put_u8(dst + o, 5);
    o += flat_put_i64(dst + o, (int64_t)-1234567890123LL);
    /* consts[1]: FLOAT64 2.5 */
    o += flat_put_u8(dst + o, 7);
    o += flat_put_f64(dst + o, 2.5);
    /* consts[2]: STRING "oddstr!" */
    o += flat_put_u8(dst + o, 8);
    o += flat_put_str(dst + o, "oddstr!", 7);
    return o;
}

static void test_flat_code_unaligned_reads(CvmVM *vm) {
    /* String-length sums steer the code array to byte offsets 1 and 3
     * (mod 4) inside the flat buffer; an extra placement pad of 1 shifts
     * the absolute address too. Reading the code words, header fields and
     * constants must stay free of alignment UB (regression coverage for
     * the misaligned uint32_t read in cvm_code_new). */
    static const struct {
        const char *name; uint32_t name_len;
        const char *file; uint32_t file_len;
        const char *qual; uint32_t qual_len;
        size_t pad;
    } cases[] = {
        { "mod", 3, "f.py", 4, "m.fx", 4, 0 },
        { "mod", 3, "f.py", 4, "mod.fx", 6, 0 },
        { "mod", 3, "f.py", 4, "m.fx", 4, 1 },
    };
    uint8_t storage[512];
    for (size_t c = 0; c < sizeof(cases) / sizeof(cases[0]); c++) {
        memset(storage, 0, sizeof(storage));
        size_t len = build_flat_code(storage + cases[c].pad, cases[c].name, cases[c].name_len,
                                     cases[c].file, cases[c].file_len,
                                     cases[c].qual, cases[c].qual_len);
        CvmCodeObject *co = cvm_lower_code_flat(vm, storage + cases[c].pad, len);
        assert(co != NULL);
        assert(co->code_len == 3);
        for (uint32_t i = 0; i < 3; i++) {
            assert(co->code[i] == kFlatWords[i]);
        }
        assert(co->exc_len == 1 && co->exc_table[0].target_ip == 2);
        assert(co->line_len == 1 && co->line_table[0].line == 1);
        int64_t ival = 0;
        assert(cvm_val_as_i64(co->consts[0], &ival));
        assert(ival == (int64_t)-1234567890123LL);
        assert(cvm_is_obj(co->consts[1]));
        assert(((CvmFloat *)cvm_as_obj(co->consts[1]))->val == 2.5);
        char stmp[8];
        const char *sptr = NULL;
        uint32_t slen = 0;
        assert(cvm_str_view(co->consts[2], stmp, &sptr, &slen));
        assert(slen == 7 && memcmp(sptr, "oddstr!", 7) == 0);
        cvm_decref(vm, cvm_from_obj(co));
    }

    /* Direct cvm_code_new from a deliberately misaligned byte source. */
    uint8_t raw[16];
    memset(raw, 0, sizeof(raw));
    memcpy(raw + 1, &kFlatWords[0], sizeof(kFlatWords));
    CvmValue nm = cvm_string_new(vm, "unaligned", 9);
    CvmCodeObject *co = cvm_code_new(vm, raw + 1, 3, 0, 0, 0, 0, 0, 0, 16, 1, 0, nm);
    cvm_decref(vm, nm);
    assert(co != NULL && co->code_len == 3);
    for (uint32_t i = 0; i < 3; i++) {
        assert(co->code[i] == kFlatWords[i]);
    }
    cvm_decref(vm, cvm_from_obj(co));

    /* Empty code object: no copy is performed for a NULL source. */
    CvmValue enm = cvm_string_new(vm, "empty", 5);
    CvmCodeObject *eco = cvm_code_new(vm, NULL, 0, 0, 0, 0, 0, 0, 0, 16, 1, 0, enm);
    cvm_decref(vm, enm);
    assert(eco != NULL && eco->code_len == 0 && eco->code == NULL);
    cvm_decref(vm, cvm_from_obj(eco));
}

/* Direct .fyc v14 builder mirroring pkg/vm/fyc.go wire layout. */
static const char *const kFycStrings[] = {
    "mod", "m.py", "a", "*args", "**kw", "loc", "cell_a", "free_a",
    "hello-const-string", "inner", "inner.py",
};
enum { FYC_STR_COUNT = 11 };

static size_t fyc_put_u32(uint8_t *dst, uint32_t v) { memcpy(dst, &v, 4); return 4; }
static size_t fyc_put_i64(uint8_t *dst, int64_t v) { memcpy(dst, &v, 8); return 8; }
static size_t fyc_put_f64(uint8_t *dst, double v) { memcpy(dst, &v, 8); return 8; }

static void fyc_write_header(uint8_t *dst, uint32_t version, uint64_t src_size,
                             int64_t src_mtime, const uint8_t *src_hash) {
    uint32_t magic = 0x48545946U;
    memcpy(dst + 0, &magic, 4);
    memcpy(dst + 4, &version, 4);
    uint32_t zeros = 0;
    memcpy(dst + 8, &zeros, 4);   /* flags */
    uint32_t hsz = 64;
    memcpy(dst + 12, &hsz, 4);
    memcpy(dst + 16, &src_size, 8);
    memcpy(dst + 24, &src_mtime, 8);
    memcpy(dst + 32, src_hash, 32);
}

enum {
    FYC_VAR_VALID = 0,
    FYC_VAR_BAD_TAG = 1,
    FYC_VAR_BAD_STRIDX = 2,
    FYC_VAR_HUGE_CONSTS = 3,
    FYC_VAR_DEEP_NEST = 4,
};

/* Builds one payload; returns total length. Variant selects the defect
 * injected for the rejection cases (FYC_VAR_VALID builds the good tree). */
static size_t build_fyc_payload(uint8_t *dst, int variant) {
    static const uint8_t kHash[32] = {
        1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16,
        17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32,
    };
    size_t o = 0;
    fyc_write_header(dst + o, 14, 1234, 999, kHash);
    o += 64;
    /* string table */
    uint32_t blob_size = 0;
    for (uint32_t i = 0; i < (uint32_t)FYC_STR_COUNT; i++) blob_size += (uint32_t)strlen(kFycStrings[i]);
    o += fyc_put_u32(dst + o, (uint32_t)FYC_STR_COUNT);
    o += fyc_put_u32(dst + o, blob_size);
    for (uint32_t i = 0; i < (uint32_t)FYC_STR_COUNT; i++) {
        o += fyc_put_u32(dst + o, (uint32_t)strlen(kFycStrings[i]));
    }
    for (uint32_t i = 0; i < (uint32_t)FYC_STR_COUNT; i++) {
        size_t n = strlen(kFycStrings[i]);
        memcpy(dst + o, kFycStrings[i], n);
        o += n;
    }
    if (variant == FYC_VAR_DEEP_NEST) {
        /* root code object whose single const nests tuples 300 deep */
        o += fyc_put_u32(dst + o, 0); /* name idx */
        o += fyc_put_u32(dst + o, 0); /* qual idx */
        o += fyc_put_u32(dst + o, 1); /* file idx */
        o += fyc_put_u32(dst + o, 1); /* first line */
        o += fyc_put_u32(dst + o, 0);
        o += fyc_put_u32(dst + o, 0);
        o += fyc_put_u32(dst + o, 1); /* num locals */
        o += fyc_put_u32(dst + o, 0);
        o += fyc_put_u32(dst + o, 16); /* max stack */
        o += fyc_put_u32(dst + o, 0);  /* flags */
        dst[o++] = 0;                  /* doc None */
        o += fyc_put_u32(dst + o, 1);
        o += fyc_put_u32(dst + o, kFlatWords[0]);
        o += fyc_put_u32(dst + o, 1); /* consts len */
        for (int d = 0; d < 300; d++) {
            dst[o++] = 6; /* tuple tag */
            o += fyc_put_u32(dst + o, 1);
        }
        dst[o++] = 0; /* innermost None */
        o += fyc_put_u32(dst + o, 0); /* params */
        o += fyc_put_u32(dst + o, 0); /* vars */
        o += fyc_put_u32(dst + o, 0); /* cells */
        o += fyc_put_u32(dst + o, 0); /* frees */
        o += fyc_put_u32(dst + o, 0);
        o += fyc_put_u32(dst + o, 0);
        o += fyc_put_u32(dst + o, 0); /* exc */
        o += fyc_put_u32(dst + o, 0); /* lines */
        return o;
    }
    /* root code object */
    o += fyc_put_u32(dst + o, 0); /* name "mod" */
    o += fyc_put_u32(dst + o, 0); /* qual "mod" */
    o += fyc_put_u32(dst + o, 1); /* file "m.py" */
    o += fyc_put_u32(dst + o, 1); /* first line */
    o += fyc_put_u32(dst + o, 0); /* posonly */
    o += fyc_put_u32(dst + o, 0); /* kwonly */
    o += fyc_put_u32(dst + o, 3); /* num locals */
    o += fyc_put_u32(dst + o, 3); /* num params */
    o += fyc_put_u32(dst + o, 4); /* max stack (clamps to 16) */
    o += fyc_put_u32(dst + o, 0); /* flags */
    dst[o++] = 0;                 /* doc None */
    o += fyc_put_u32(dst + o, 3);
    for (uint32_t i = 0; i < 3; i++) o += fyc_put_u32(dst + o, kFlatWords[i]);
    o += fyc_put_u32(dst + o, (variant == FYC_VAR_HUGE_CONSTS) ? 0xFFFFFFF0U : 8U);
    if (variant != FYC_VAR_HUGE_CONSTS) {
        /* const 0: int64 */
        dst[o++] = (variant == FYC_VAR_BAD_TAG) ? 99 : 3;
        o += fyc_put_i64(dst + o, (int64_t)-1234567890123LL);
        /* const 1: float */
        dst[o++] = 4;
        o += fyc_put_f64(dst + o, 2.5);
        /* const 2: string idx 8 */
        dst[o++] = 5;
        o += fyc_put_u32(dst + o, (variant == FYC_VAR_BAD_STRIDX) ? 999U : 8U);
        /* const 3: tuple(string idx 8, int64 42) */
        dst[o++] = 6;
        o += fyc_put_u32(dst + o, 2);
        dst[o++] = 5;
        o += fyc_put_u32(dst + o, 8);
        dst[o++] = 3;
        o += fyc_put_i64(dst + o, 42);
        /* const 4: bytes B,0,C */
        dst[o++] = 8;
        o += fyc_put_u32(dst + o, 3);
        dst[o++] = 'B'; dst[o++] = 0; dst[o++] = 'C';
        /* const 5: complex 1.5-2.5j */
        dst[o++] = 9;
        o += fyc_put_f64(dst + o, 1.5);
        o += fyc_put_f64(dst + o, -2.5);
        /* const 6: frozenset {7} */
        dst[o++] = 11;
        o += fyc_put_u32(dst + o, 1);
        dst[o++] = 3;
        o += fyc_put_i64(dst + o, 7);
        /* const 7: nested code object */
        dst[o++] = 7;
        o += fyc_put_u32(dst + o, 9);  /* name "inner" */
        o += fyc_put_u32(dst + o, 9);  /* qual */
        o += fyc_put_u32(dst + o, 10); /* file "inner.py" */
        o += fyc_put_u32(dst + o, 2);
        o += fyc_put_u32(dst + o, 0);
        o += fyc_put_u32(dst + o, 0);
        o += fyc_put_u32(dst + o, 1);
        o += fyc_put_u32(dst + o, 0);
        o += fyc_put_u32(dst + o, 4);
        o += fyc_put_u32(dst + o, 0);
        dst[o++] = 0; /* doc */
        o += fyc_put_u32(dst + o, 1);
        o += fyc_put_u32(dst + o, kFlatWords[0]);
        o += fyc_put_u32(dst + o, 1); /* consts: string idx 0 */
        dst[o++] = 5;
        o += fyc_put_u32(dst + o, 0);
        o += fyc_put_u32(dst + o, 0); /* params */
        o += fyc_put_u32(dst + o, 1); /* vars */
        o += fyc_put_u32(dst + o, 5); /* "loc" */
        o += fyc_put_u32(dst + o, 0); /* cells */
        o += fyc_put_u32(dst + o, 0); /* frees */
        o += fyc_put_u32(dst + o, 0);
        o += fyc_put_u32(dst + o, 0);
        o += fyc_put_u32(dst + o, 0); /* exc */
        o += fyc_put_u32(dst + o, 0); /* lines */
    }
    /* params: a, *args, **kw */
    o += fyc_put_u32(dst + o, 3);
    o += fyc_put_u32(dst + o, 2);
    o += fyc_put_u32(dst + o, 3);
    o += fyc_put_u32(dst + o, 4);
    /* vars: loc */
    o += fyc_put_u32(dst + o, 1);
    o += fyc_put_u32(dst + o, 5);
    /* cells: a (param 0) */
    o += fyc_put_u32(dst + o, 1);
    o += fyc_put_u32(dst + o, 2);
    /* frees: free_a */
    o += fyc_put_u32(dst + o, 1);
    o += fyc_put_u32(dst + o, 7);
    o += fyc_put_u32(dst + o, 0); /* dc base */
    o += fyc_put_u32(dst + o, 0); /* dc count */
    /* exc: one entry start0 end2 target3 depth1 push1 */
    o += fyc_put_u32(dst + o, 1);
    o += fyc_put_u32(dst + o, 0);
    o += fyc_put_u32(dst + o, 2);
    o += fyc_put_u32(dst + o, 3);
    o += fyc_put_u32(dst + o, 1);
    dst[o++] = 1;
    /* lines: one entry 0,3,5,2 */
    o += fyc_put_u32(dst + o, 1);
    o += fyc_put_u32(dst + o, 0);
    o += fyc_put_u32(dst + o, 3);
    o += fyc_put_u32(dst + o, 5);
    o += fyc_put_u32(dst + o, 2);
    return o;
}

static bool c_test_str_eq2(CvmValue v, const char *want, uint32_t want_len) {
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    return cvm_str_view(v, tmp, &p, &len) && len == want_len && memcmp(p, want, len) == 0;
}

static void test_fyc_direct_loader(CvmVM *vm) {
    static const uint8_t kHash[32] = {
        1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16,
        17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32,
    };
    uint64_t base_live = cvm_live_objects(vm);
    static uint8_t buf[8192];
    size_t len = build_fyc_payload(buf, FYC_VAR_VALID);
    assert(len > 64 && len <= sizeof(buf));

    /* Rejection cases first: every one must return NULL with the live
     * count untouched (finalize runs only after a clean decode). */
    static const size_t truncs[] = { 10, 63, 64, 100 };
    for (size_t i = 0; i < sizeof(truncs) / sizeof(truncs[0]); i++) {
        assert(cvm_load_fyc_bytes(vm, buf, truncs[i], kHash, 32, 999, 1234) == NULL);
        assert(cvm_live_objects(vm) == base_live);
    }
    assert(cvm_load_fyc_bytes(vm, buf, len - 1, kHash, 32, 999, 1234) == NULL);
    assert(cvm_live_objects(vm) == base_live);
    assert(cvm_load_fyc_bytes(vm, buf, len / 2, kHash, 32, 999, 1234) == NULL);
    assert(cvm_live_objects(vm) == base_live);

    uint8_t scratch[8192];
    memcpy(scratch, buf, len);
    scratch[0] ^= 0xFF; /* bad magic */
    assert(cvm_load_fyc_bytes(vm, scratch, len, kHash, 32, 999, 1234) == NULL);
    assert(cvm_live_objects(vm) == base_live);
    memcpy(scratch, buf, len);
    uint32_t ver13 = 13;
    memcpy(scratch + 4, &ver13, 4);
    assert(cvm_load_fyc_bytes(vm, scratch, len, kHash, 32, 999, 1234) == NULL);
    assert(cvm_live_objects(vm) == base_live);

    assert(cvm_load_fyc_bytes(vm, buf, len, kHash, 32, 999, 1235) == NULL); /* size */
    assert(cvm_load_fyc_bytes(vm, buf, len, kHash, 32, 1000, 1234) == NULL); /* mtime */
    uint8_t bad_hash[32];
    memset(bad_hash, 0xAA, sizeof(bad_hash));
    assert(cvm_load_fyc_bytes(vm, buf, len, bad_hash, 32, 999, 1234) == NULL);
    assert(cvm_live_objects(vm) == base_live);

    static const int bad_variants[] = { FYC_VAR_BAD_TAG, FYC_VAR_BAD_STRIDX, FYC_VAR_HUGE_CONSTS, FYC_VAR_DEEP_NEST };
    for (size_t i = 0; i < sizeof(bad_variants) / sizeof(bad_variants[0]); i++) {
        size_t blen = build_fyc_payload(scratch, bad_variants[i]);
        assert(cvm_load_fyc_bytes(vm, scratch, blen, kHash, 32, 999, 1234) == NULL);
        assert(cvm_live_objects(vm) == base_live);
    }

    /* Valid payload: full field and constant checks. */
    CvmCodeObject *co = cvm_load_fyc_bytes(vm, buf, len, kHash, 32, 999, 1234);
    assert(co != NULL);
    assert(c_test_str_eq2(co->name, "mod", 3));
    assert(c_test_str_eq2(co->qualname, "mod", 3));
    assert(c_test_str_eq2(co->filename, "m.py", 4));
    assert(co->code_len == 3);
    for (uint32_t i = 0; i < 3; i++) assert(co->code[i] == kFlatWords[i]);
    assert(co->max_stack == 16); /* wire value 4 clamps to 16 */
    assert(co->num_locals == 3 && co->num_params == 3);
    assert(co->pos_param_count == 1);
    assert(co->varargs_idx == 1 && co->varkw_idx == 2);
    assert(co->param_names_len == 3);
    assert(c_test_str_eq2(co->param_names[0], "a", 1));
    assert(c_test_str_eq2(co->param_names[1], "*args", 5));
    assert(c_test_str_eq2(co->param_names[2], "**kw", 4));
    assert(co->varnames_len == 1 && c_test_str_eq2(co->varnames[0], "loc", 3));
    assert(co->cellvars_len == 1 && c_test_str_eq2(co->cellvars[0], "a", 1));
    assert(co->cell_param_indices_len == 1 && co->cell_param_indices[0] == 0);
    assert(co->freevars_len == 1 && c_test_str_eq2(co->freevars[0], "free_a", 6));
    assert(co->exc_len == 1);
    assert(co->exc_table[0].start_ip == 0 && co->exc_table[0].end_ip == 2);
    assert(co->exc_table[0].target_ip == 3 && co->exc_table[0].target_stack_depth == 1);
    assert(co->exc_table[0].push_lasti == 1);
    assert(co->line_len == 1 && co->line_table[0].line == 5 && co->line_table[0].col == 2);

    assert(co->consts_len == 8);
    int64_t ival = 0;
    assert(cvm_val_as_i64(co->consts[0], &ival) && ival == (int64_t)-1234567890123LL);
    assert(cvm_is_obj(co->consts[1]) && ((CvmFloat *)cvm_as_obj(co->consts[1]))->val == 2.5);
    assert(c_test_str_eq2(co->consts[2], "hello-const-string", 18));
    assert(cvm_is_obj(co->consts[3]) && cvm_as_obj(co->consts[3])->kind == CVM_OBJ_TUPLE);
    {
        CvmTuple *tup = (CvmTuple *)cvm_as_obj(co->consts[3]);
        assert(tup->len == 2);
        assert(c_test_str_eq2(tup->items[0], "hello-const-string", 18));
        assert(cvm_val_as_i64(tup->items[1], &ival) && ival == 42);
    }
    assert(cvm_is_obj(co->consts[4]) && cvm_as_obj(co->consts[4])->kind == CVM_OBJ_BYTES);
    {
        CvmBytes *bs = (CvmBytes *)cvm_as_obj(co->consts[4]);
        assert(bs->len == 3 && bs->data[0] == 'B' && bs->data[1] == 0 && bs->data[2] == 'C');
    }
    assert(cvm_is_obj(co->consts[5]) && cvm_as_obj(co->consts[5])->kind == CVM_OBJ_INSTANCE);
    {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(co->consts[5]);
        assert(inst->base_val != CVM_UNBOUND && cvm_is_obj(inst->base_val));
        CvmTuple *parts = (CvmTuple *)cvm_as_obj(inst->base_val);
        assert(parts->len == 2);
        assert(((CvmFloat *)cvm_as_obj(parts->items[0]))->val == 1.5);
        assert(((CvmFloat *)cvm_as_obj(parts->items[1]))->val == -2.5);
    }
    assert(cvm_is_obj(co->consts[6]) && cvm_as_obj(co->consts[6])->kind == CVM_OBJ_FROZENSET);
    assert(cvm_set_contains((CvmSet *)cvm_as_obj(co->consts[6]), cvm_from_smi(7)));
    assert(cvm_is_obj(co->consts[7]) && cvm_as_obj(co->consts[7])->kind == CVM_OBJ_CODE);
    {
        CvmCodeObject *sub = (CvmCodeObject *)cvm_as_obj(co->consts[7]);
        assert(c_test_str_eq2(sub->name, "inner", 5));
        assert(c_test_str_eq2(sub->filename, "inner.py", 8));
        assert(sub->consts_len == 1 && c_test_str_eq2(sub->consts[0], "mod", 3));
        assert(sub->varnames_len == 1 && c_test_str_eq2(sub->varnames[0], "loc", 3));
        assert(sub->max_stack == 16);
    }
    cvm_decref(vm, cvm_from_obj(co));
}

static void test_step25_dict_set_cycles(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* d1[0]=d2; d2[0]=d1 cycle must be collected (guardrail pin: mutable
     * containers must never be treated as GC leaves on insert). */
    {
        CvmDict *d1 = cvm_dict_new(vm, 4);
        CvmDict *d2 = cvm_dict_new(vm, 4);
        cvm_dict_set(vm, d1, cvm_from_smi(0), cvm_from_obj(d2));
        cvm_dict_set(vm, d2, cvm_from_smi(0), cvm_from_obj(d1));
        cvm_decref(vm, cvm_from_obj(d1));
        cvm_decref(vm, cvm_from_obj(d2));
        cvm_gc_collect(vm);
        assert(cvm_live_objects(vm) == base_live);
    }

    /* Set containing a tuple-of-list cycle is collected */
    {
        CvmSet *s = cvm_set_new(vm, 4, false);
        assert(cvm_set_add(vm, s, cvm_from_smi(7)));
        CvmList *lst = cvm_list_new(vm, 2);
        CvmTuple *t = cvm_tuple_new(vm, 1);
        t->items[0] = cvm_from_obj(lst); /* steals lst ref */
        cvm_tuple_finalize_gc(vm, t);
        cvm_list_append(vm, lst, cvm_from_obj(t));
        assert(cvm_set_add(vm, s, cvm_from_obj(t)));
        cvm_decref(vm, cvm_from_obj(t));
        cvm_decref(vm, cvm_from_obj(s));
        cvm_gc_collect(vm);
        assert(cvm_live_objects(vm) == base_live);
    }
}

static void test_step25_frame_and_repr(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* Cyclic list repr terminates with ancestor ellipsis */
    {
        CvmList *l = cvm_list_new(vm, 1);
        cvm_list_append(vm, l, cvm_from_obj(l));
        CvmValue r = cvm_val_to_repr(vm, cvm_from_obj(l));
        assert(r != CVM_UNBOUND && !vm->exc_pending);
        char tmp[8]; const char *p = NULL; uint32_t len = 0;
        assert(cvm_str_view(r, tmp, &p, &len));
        assert(len == 7 && memcmp(p, "[[...]]", 7) == 0);
        cvm_decref(vm, r);
        cvm_decref(vm, cvm_from_obj(l));
        cvm_gc_collect(vm);
        assert(cvm_live_objects(vm) == base_live);
    }

    /* Frame object lifecycle: create, cycle back-edge to self, collect */
    {
        CvmDict *g = cvm_dict_new(vm, 4);
        CvmDict *loc = cvm_dict_new(vm, 4);
        CvmFrameObj *fr = cvm_frame_obj_new(vm, CVM_NONE, cvm_from_obj(g),
                                            cvm_from_obj(loc), CVM_NONE, 42, 8);
        fr->back = cvm_from_obj(fr);
        cvm_incref(cvm_from_obj(fr));
        assert(fr->lineno == 42 && fr->lasti == 8);
        cvm_decref(vm, cvm_from_obj(g));
        cvm_decref(vm, cvm_from_obj(loc));
        cvm_decref(vm, cvm_from_obj(fr));
        /* the self back-edge keeps one ref; GC clear must break it */
        cvm_gc_collect(vm);
        assert(cvm_live_objects(vm) == base_live);
    }

    /* int.real / float.imag property dispatch */
    {
        CvmValue kreal = cvm_string_new(vm, "real", 4);
        CvmValue v = cvm_getattr(vm, cvm_from_smi(5), kreal);
        assert(v != CVM_UNBOUND && !vm->exc_pending);
        assert(cvm_is_smi(v) && cvm_as_smi(v) == 5);
        cvm_decref(vm, v);
        cvm_decref(vm, kreal);

        CvmValue kimag = cvm_string_new(vm, "imag", 4);
        CvmValue fv = cvm_float_new(vm, 1.5);
        CvmValue iv = cvm_getattr(vm, fv, kimag);
        assert(iv != CVM_UNBOUND && !vm->exc_pending);
        assert(cvm_is_obj(iv) && cvm_as_obj(iv)->kind == CVM_OBJ_FLOAT);
        assert(((const CvmFloat *)cvm_as_obj(iv))->val == 0.0);
        cvm_decref(vm, iv);
        cvm_decref(vm, fv);
        cvm_decref(vm, kimag);
        assert(cvm_live_objects(vm) == base_live);
    }
}

static void test_deque_and_io_native(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);

    /* deque: ctor with iterable + maxlen, snapshot truncation */
    {
        CvmList *lst = cvm_list_new(vm, 4);
        for (int i = 1; i <= 4; i++) {
            cvm_list_append(vm, lst, cvm_from_smi(i));
        }
        CvmValue args[2] = { cvm_from_obj(lst), cvm_from_smi(3) };
        CvmValue obj = ctor_deque(vm, cvm_from_obj(vm->type_deque), args, 2, NULL);
        assert(obj != CVM_UNBOUND && !vm->exc_pending);
        cvm_decref(vm, cvm_from_obj(lst));
        CvmValue *items = NULL;
        uint32_t n = 0;
        int64_t maxlen = 0;
        assert(cvm_deque_snapshot_items(vm, obj, &items, &n, &maxlen));
        assert(maxlen == 3 && n == 3);
        assert(cvm_as_smi(items[0]) == 2 && cvm_as_smi(items[1]) == 3 && cvm_as_smi(items[2]) == 4);
        for (uint32_t i = 0; i < n; i++) cvm_decref(vm, items[i]);
        free(items);
        /* push_owned beyond maxlen drops the leftmost */
        cvm_deque_push_owned(vm, obj, cvm_from_smi(5));
        assert(cvm_deque_snapshot_items(vm, obj, &items, &n, &maxlen));
        assert(n == 3 && cvm_as_smi(items[0]) == 3 && cvm_as_smi(items[2]) == 5);
        for (uint32_t i = 0; i < n; i++) cvm_decref(vm, items[i]);
        free(items);
        cvm_decref(vm, obj);
    }
    assert(cvm_live_objects(vm) == base_live);

    /* deque self-cycle is collected by GC (traverse/clear coverage) */
    {
        CvmValue inst = cvm_deque_empty_instance(vm, -1);
        cvm_incref(inst); /* owned ref transferred to the deque by push_owned */
        cvm_deque_push_owned(vm, inst, inst);
        cvm_decref(vm, inst);
        uint64_t before = cvm_live_objects(vm);
        assert(before > base_live);
        cvm_gc_collect(vm);
        assert(cvm_live_objects(vm) == base_live);
    }

    /* StringIO snapshot round-trip (UTF-8 bytes + char position) */
    {
        const char *txt = "héllo";
        uint32_t tlen = 6; /* h + é(2) + l + l + o */
        CvmValue obj = cvm_stringio_from_snapshot(vm, (const uint8_t *)txt, tlen, 2);
        uint8_t *buf = NULL;
        uint32_t n = 0;
        int64_t charpos = -1;
        assert(cvm_stringio_snapshot(vm, obj, &buf, &n, &charpos));
        assert(n == tlen && charpos == 2);
        assert(memcmp(buf, txt, tlen) == 0);
        free(buf);
        cvm_decref(vm, obj);
    }
    assert(cvm_live_objects(vm) == base_live);

    /* BytesIO snapshot round-trip */
    {
        const uint8_t data[5] = { 0, 1, 2, 250, 255 };
        CvmValue obj = cvm_bytesio_from_snapshot(vm, data, 5, 3);
        uint8_t *buf = NULL;
        uint32_t n = 0;
        int64_t pos = -1;
        assert(cvm_bytesio_snapshot(vm, obj, &buf, &n, &pos));
        assert(n == 5 && pos == 3);
        assert(memcmp(buf, data, 5) == 0);
        free(buf);
        cvm_decref(vm, obj);
    }
    assert(cvm_live_objects(vm) == base_live);
}

/* ---- Native compilation tests (x86_64 Linux; inert elsewhere) ---- */

static uint32_t jit_w(uint8_t op, uint32_t a, uint32_t bx) {
    return ((uint32_t)op << 24) | ((a & 0xFFU) << 16) | (bx & 0xFFFFU);
}

/* Build rec(n) closure function:
 *   counter[0] += 1
 *   if n == 0: return 1
 *   return n * rec(n - 1)
 * freevars: 0 = self cell, 1 = counter list cell.
 * Returns fn with one owned reference for the caller. */
static CvmFunc *jit_make_fact(CvmVM *vm, CvmCell **out_self, CvmCell **out_counter) {
    uint32_t bc[22];
    bc[0] = jit_w(CVM_OP_LOAD_DEREF, 0, 1);
    bc[1] = jit_w(CVM_OP_LOAD_CONST, 0, 0);
    bc[2] = jit_w(CVM_OP_BINARY_SUBSCR, 0, 0);
    bc[3] = jit_w(CVM_OP_LOAD_CONST, 0, 1);
    bc[4] = jit_w(CVM_OP_BINARY_ADD, 0, 0);
    bc[5] = jit_w(CVM_OP_LOAD_DEREF, 0, 1);
    bc[6] = jit_w(CVM_OP_LOAD_CONST, 0, 0);
    bc[7] = jit_w(CVM_OP_STORE_SUBSCR, 0, 0);
    bc[8] = jit_w(CVM_OP_LOAD_FAST, 0, 0);
    bc[9] = jit_w(CVM_OP_LOAD_CONST, 0, 0);
    bc[10] = jit_w(CVM_OP_COMPARE_OP, 2, 0);
    bc[11] = jit_w(CVM_OP_JUMP_IF_FALSE, 0, 14);
    bc[12] = jit_w(CVM_OP_LOAD_CONST, 0, 1);
    bc[13] = jit_w(CVM_OP_RETURN, 0, 0);
    bc[14] = jit_w(CVM_OP_LOAD_DEREF, 0, 0);
    bc[15] = jit_w(CVM_OP_LOAD_FAST, 0, 0);
    bc[16] = jit_w(CVM_OP_LOAD_CONST, 0, 1);
    bc[17] = jit_w(CVM_OP_BINARY_SUB, 0, 0);
    bc[18] = jit_w(CVM_OP_CALL, 1, 0xFFFFU);
    bc[19] = jit_w(CVM_OP_LOAD_FAST, 0, 0);
    bc[20] = jit_w(CVM_OP_BINARY_MUL, 0, 0);
    bc[21] = jit_w(CVM_OP_RETURN, 0, 0);

    CvmValue name = cvm_string_new(vm, "rec", 3);
    CvmValue fname = cvm_string_new(vm, "jit_test.py", 11);
    CvmCodeObject *co = cvm_code_new(vm, bc, 22, 2, 1, 0, 0, 1, 1, 16, 1,
                                     CVM_CO_OPTIMIZED | CVM_CO_NEWLOCALS | CVM_CO_NESTED, name);
    cvm_code_set_const(vm, co, 0, cvm_from_smi(0));
    cvm_code_set_const(vm, co, 1, cvm_from_smi(1));
    cvm_code_set_metadata(vm, co, fname, name, 0, 0, 1, 0, 0, -1, -1, 1, 0, 2, 0);
    CvmValue vn = cvm_string_new(vm, "n", 1);
    cvm_code_set_varname(vm, co, 0, vn);
    cvm_code_set_param_name(vm, co, 0, vn);
    cvm_decref(vm, vn);
    CvmValue f0 = cvm_string_new(vm, "self", 4);
    cvm_code_set_freevar(vm, co, 0, f0);
    cvm_decref(vm, f0);
    CvmValue f1 = cvm_string_new(vm, "counter", 7);
    cvm_code_set_freevar(vm, co, 1, f1);
    cvm_decref(vm, f1);

    CvmList *counter = cvm_list_new(vm, 1);
    cvm_list_append(vm, counter, cvm_from_smi(0));
    CvmCell *counter_cell = cvm_cell_new(vm, cvm_from_obj(counter));
    cvm_decref(vm, cvm_from_obj(counter));
    CvmCell *self_cell = cvm_cell_new(vm, CVM_UNBOUND);
    CvmTuple *clos = cvm_tuple_new(vm, 2);
    clos->items[0] = cvm_from_obj(self_cell);
    cvm_incref(cvm_from_obj(self_cell));
    clos->items[1] = cvm_from_obj(counter_cell);
    cvm_incref(cvm_from_obj(counter_cell));
    cvm_tuple_finalize_gc(vm, clos);

    CvmFunc *fn = cvm_func_new_ex(vm, co, vm->globals, name, NULL, NULL, clos, NULL);
    cvm_incref(cvm_from_obj(fn));
    self_cell->val = cvm_from_obj(fn);
    cvm_decref(vm, cvm_from_obj(co));
    cvm_decref(vm, name);
    cvm_decref(vm, fname);
    cvm_decref(vm, cvm_from_obj(clos));
    *out_self = self_cell;
    *out_counter = counter_cell;
    return fn;
}

/* Caller: ncalls unrolled fn(arg) calls (arg = const 1, or const 2 when the
 * index equals float_at), then a final fn(arg_final) whose value returns. */
static CvmCodeObject *jit_make_caller(CvmVM *vm, CvmValue fnv, int ncalls, int float_at,
                                      uint32_t final_const) {
    uint32_t nwords = (uint32_t)ncalls * 4U + 4U;
    uint32_t *bc = (uint32_t *)malloc(nwords * sizeof(uint32_t));
    assert(bc != NULL);
    uint32_t w = 0;
    for (int i = 0; i < ncalls; i++) {
        uint32_t argc_const = (i == float_at) ? 2U : 1U;
        bc[w++] = jit_w(CVM_OP_LOAD_CONST, 0, 0);
        bc[w++] = jit_w(CVM_OP_LOAD_CONST, 0, argc_const);
        bc[w++] = jit_w(CVM_OP_CALL, 1, 0xFFFFU);
        bc[w++] = jit_w(CVM_OP_POP_TOP, 0, 0);
    }
    bc[w++] = jit_w(CVM_OP_LOAD_CONST, 0, 0);
    bc[w++] = jit_w(CVM_OP_LOAD_CONST, 0, final_const);
    bc[w++] = jit_w(CVM_OP_CALL, 1, 0xFFFFU);
    bc[w++] = jit_w(CVM_OP_RETURN, 0, 0);
    CvmValue name = cvm_string_new(vm, "caller", 6);
    CvmCodeObject *co = cvm_code_new(vm, bc, nwords, 4, 0, 0, 0, 0, 0, 8, 1, 0, name);
    free(bc);
    cvm_code_set_const(vm, co, 0, fnv);
    cvm_code_set_const(vm, co, 1, cvm_from_smi(10));
    CvmValue fv = cvm_float_new(vm, 10.0);
    cvm_code_set_const(vm, co, 2, fv);
    cvm_decref(vm, fv);
    cvm_code_set_const(vm, co, 3, cvm_from_smi(CVM_MAX_FRAMES + 100));
    cvm_decref(vm, name);
    return co;
}

static void test_jit_fact(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);
    CvmCell *self_cell = NULL, *counter_cell = NULL;
    CvmFunc *fn = jit_make_fact(vm, &self_cell, &counter_cell);
    CvmList *counter = (CvmList *)cvm_as_obj(counter_cell->val);

    CvmCodeObject *caller = jit_make_caller(vm, cvm_from_obj(fn), 100, -1, 1);
    CvmValue res = cvm_exec_with_globals(vm, caller, vm->globals, NULL);
    assert(!vm->exc_pending);
    assert(cvm_is_smi(res) && cvm_as_smi(res) == 3628800);
    cvm_decref(vm, res);
    assert(cvm_is_smi(counter->items[0]) && cvm_as_smi(counter->items[0]) == 1111);
    cvm_decref(vm, cvm_from_obj(caller));

    /* One float argument in the middle forces guard-miss deopts. */
    CvmCodeObject *caller2 = jit_make_caller(vm, cvm_from_obj(fn), 100, 70, 1);
    CvmValue res2 = cvm_exec_with_globals(vm, caller2, vm->globals, NULL);
    assert(!vm->exc_pending);
    assert(cvm_is_smi(res2) && cvm_as_smi(res2) == 3628800);
    cvm_decref(vm, res2);
    assert(cvm_is_smi(counter->items[0]) && cvm_as_smi(counter->items[0]) == 2222);
    cvm_decref(vm, cvm_from_obj(caller2));

    /* Deep recursion raises RecursionError through native frames. */
    CvmCodeObject *caller3 = jit_make_caller(vm, cvm_from_obj(fn), 0, -1, 3);
    CvmValue res3 = cvm_exec_with_globals(vm, caller3, vm->globals, NULL);
    assert(vm->exc_pending && strncmp(vm->exc_type, "RecursionError", 14) == 0);
    cvm_clear_exception(vm);
    (void)res3;
    cvm_decref(vm, cvm_from_obj(caller3));

    cvm_decref(vm, cvm_from_obj(fn));
    cvm_decref(vm, cvm_from_obj(self_cell));
    cvm_decref(vm, cvm_from_obj(counter_cell));
    cvm_gc_collect(vm);
    assert(cvm_live_objects(vm) == base_live);
}

/* rec(n) variant that rebinds its own cell to None at n == 3, then calls
 * through the freed slot: TypeError must surface exactly as interpreted. */
static void test_jit_cell_rebind(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);
    uint32_t bc[26];
    bc[0] = jit_w(CVM_OP_LOAD_FAST, 0, 0);
    bc[1] = jit_w(CVM_OP_LOAD_CONST, 0, 2);
    bc[2] = jit_w(CVM_OP_COMPARE_OP, 2, 0);
    bc[3] = jit_w(CVM_OP_JUMP_IF_FALSE, 0, 12);
    bc[4] = jit_w(CVM_OP_LOAD_CONST, 0, 3);
    bc[5] = jit_w(CVM_OP_STORE_DEREF, 0, 0);
    bc[6] = jit_w(CVM_OP_LOAD_DEREF, 0, 0);
    bc[7] = jit_w(CVM_OP_LOAD_FAST, 0, 0);
    bc[8] = jit_w(CVM_OP_LOAD_CONST, 0, 1);
    bc[9] = jit_w(CVM_OP_BINARY_SUB, 0, 0);
    bc[10] = jit_w(CVM_OP_CALL, 1, 0xFFFFU);
    bc[11] = jit_w(CVM_OP_RETURN, 0, 0);
    bc[12] = jit_w(CVM_OP_LOAD_FAST, 0, 0);
    bc[13] = jit_w(CVM_OP_LOAD_CONST, 0, 0);
    bc[14] = jit_w(CVM_OP_COMPARE_OP, 2, 0);
    bc[15] = jit_w(CVM_OP_JUMP_IF_FALSE, 0, 18);
    bc[16] = jit_w(CVM_OP_LOAD_CONST, 0, 1);
    bc[17] = jit_w(CVM_OP_RETURN, 0, 0);
    bc[18] = jit_w(CVM_OP_LOAD_DEREF, 0, 0);
    bc[19] = jit_w(CVM_OP_LOAD_FAST, 0, 0);
    bc[20] = jit_w(CVM_OP_LOAD_CONST, 0, 1);
    bc[21] = jit_w(CVM_OP_BINARY_SUB, 0, 0);
    bc[22] = jit_w(CVM_OP_CALL, 1, 0xFFFFU);
    bc[23] = jit_w(CVM_OP_LOAD_CONST, 0, 1);
    bc[24] = jit_w(CVM_OP_BINARY_ADD, 0, 0);
    bc[25] = jit_w(CVM_OP_RETURN, 0, 0);

    CvmValue name = cvm_string_new(vm, "rec2", 4);
    CvmValue fname = cvm_string_new(vm, "jit_test.py", 11);
    CvmCodeObject *co = cvm_code_new(vm, bc, 26, 4, 1, 0, 0, 1, 1, 16, 1,
                                     CVM_CO_OPTIMIZED | CVM_CO_NEWLOCALS | CVM_CO_NESTED, name);
    cvm_code_set_const(vm, co, 0, cvm_from_smi(0));
    cvm_code_set_const(vm, co, 1, cvm_from_smi(1));
    cvm_code_set_const(vm, co, 2, cvm_from_smi(3));
    cvm_code_set_const(vm, co, 3, CVM_NONE);
    cvm_code_set_metadata(vm, co, fname, name, 0, 0, 1, 0, 0, -1, -1, 1, 0, 1, 0);
    CvmValue vn = cvm_string_new(vm, "n", 1);
    cvm_code_set_varname(vm, co, 0, vn);
    cvm_code_set_param_name(vm, co, 0, vn);
    cvm_decref(vm, vn);
    CvmValue f0 = cvm_string_new(vm, "self", 4);
    cvm_code_set_freevar(vm, co, 0, f0);
    cvm_decref(vm, f0);

    CvmCell *self_cell = cvm_cell_new(vm, CVM_UNBOUND);
    CvmTuple *clos = cvm_tuple_new(vm, 1);
    clos->items[0] = cvm_from_obj(self_cell);
    cvm_incref(cvm_from_obj(self_cell));
    cvm_tuple_finalize_gc(vm, clos);
    CvmFunc *fn = cvm_func_new_ex(vm, co, vm->globals, name, NULL, NULL, clos, NULL);
    cvm_incref(cvm_from_obj(fn));
    self_cell->val = cvm_from_obj(fn);
    cvm_decref(vm, cvm_from_obj(co));
    cvm_decref(vm, name);
    cvm_decref(vm, fname);
    cvm_decref(vm, cvm_from_obj(clos));

    uint32_t cbc[4];
    cbc[0] = jit_w(CVM_OP_LOAD_CONST, 0, 0);
    cbc[1] = jit_w(CVM_OP_LOAD_CONST, 0, 1);
    cbc[2] = jit_w(CVM_OP_CALL, 1, 0xFFFFU);
    cbc[3] = jit_w(CVM_OP_RETURN, 0, 0);
    CvmValue cname = cvm_string_new(vm, "caller2", 7);
    CvmCodeObject *caller = cvm_code_new(vm, cbc, 4, 2, 0, 0, 0, 0, 0, 8, 1, 0, cname);
    cvm_code_set_const(vm, caller, 0, cvm_from_obj(fn));
    cvm_code_set_const(vm, caller, 1, cvm_from_smi(10));
    cvm_decref(vm, cname);

    /* Warm the hotness counter so the fn is natively compiled, then the
     * rebind at depth 3 must raise TypeError through native frames. */
    uint32_t wbc[300];
    uint32_t wn = 0;
    for (int i = 0; i < 74; i++) {
        wbc[wn++] = jit_w(CVM_OP_LOAD_CONST, 0, 0);
        wbc[wn++] = jit_w(CVM_OP_LOAD_CONST, 0, 1);
        wbc[wn++] = jit_w(CVM_OP_CALL, 1, 0xFFFFU);
        wbc[wn++] = jit_w(CVM_OP_POP_TOP, 0, 0);
    }
    wbc[wn++] = jit_w(CVM_OP_LOAD_CONST, 0, 0);
    wbc[wn++] = jit_w(CVM_OP_LOAD_CONST, 0, 1);
    wbc[wn++] = jit_w(CVM_OP_CALL, 1, 0xFFFFU);
    wbc[wn++] = jit_w(CVM_OP_RETURN, 0, 0);
    CvmValue wname = cvm_string_new(vm, "warm", 4);
    CvmCodeObject *warm = cvm_code_new(vm, wbc, wn, 2, 0, 0, 0, 0, 0, 8, 1, 0, wname);
    cvm_code_set_const(vm, warm, 0, cvm_from_obj(fn));
    cvm_code_set_const(vm, warm, 1, cvm_from_smi(2));
    cvm_decref(vm, wname);
    /* Warm calls use n=2 (never hits the rebind branch at n==3). */
    CvmValue wres = cvm_exec_with_globals(vm, warm, vm->globals, NULL);
    assert(!vm->exc_pending);
    cvm_decref(vm, wres);
    cvm_decref(vm, cvm_from_obj(warm));

    CvmValue res = cvm_exec_with_globals(vm, caller, vm->globals, NULL);
    assert(vm->exc_pending && strncmp(vm->exc_type, "TypeError", 9) == 0);
    assert(self_cell->val == CVM_NONE);
    cvm_clear_exception(vm);
    (void)res;
    cvm_decref(vm, cvm_from_obj(caller));
    cvm_decref(vm, cvm_from_obj(fn));
    cvm_decref(vm, cvm_from_obj(self_cell));
    cvm_gc_collect(vm);
    assert(cvm_live_objects(vm) == base_live);
}

/* rec(n): if n == 0: return 0; return rec(n-1) + (n % -3) + (n // -3).
 * Exercises the SMI floor-div/mod sign-adjust limbs in compiled code;
 * rec(10) == -33 under Python floor semantics. */
static void test_jit_moddiv(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);
    uint32_t bc[20];
    bc[0] = jit_w(CVM_OP_LOAD_FAST, 0, 0);
    bc[1] = jit_w(CVM_OP_LOAD_CONST, 0, 0);
    bc[2] = jit_w(CVM_OP_COMPARE_OP, 2, 0);
    bc[3] = jit_w(CVM_OP_JUMP_IF_FALSE, 0, 6);
    bc[4] = jit_w(CVM_OP_LOAD_CONST, 0, 0);
    bc[5] = jit_w(CVM_OP_RETURN, 0, 0);
    bc[6] = jit_w(CVM_OP_LOAD_DEREF, 0, 0);
    bc[7] = jit_w(CVM_OP_LOAD_FAST, 0, 0);
    bc[8] = jit_w(CVM_OP_LOAD_CONST, 0, 1);
    bc[9] = jit_w(CVM_OP_BINARY_SUB, 0, 0);
    bc[10] = jit_w(CVM_OP_CALL, 1, 0xFFFFu);
    bc[11] = jit_w(CVM_OP_LOAD_FAST, 0, 0);
    bc[12] = jit_w(CVM_OP_LOAD_CONST, 0, 2);
    bc[13] = jit_w(CVM_OP_BINARY_MOD, 0, 0);
    bc[14] = jit_w(CVM_OP_BINARY_ADD, 0, 0);
    bc[15] = jit_w(CVM_OP_LOAD_FAST, 0, 0);
    bc[16] = jit_w(CVM_OP_LOAD_CONST, 0, 2);
    bc[17] = jit_w(CVM_OP_BINARY_FLOOR_DIV, 0, 0);
    bc[18] = jit_w(CVM_OP_BINARY_ADD, 0, 0);
    bc[19] = jit_w(CVM_OP_RETURN, 0, 0);

    CvmValue name = cvm_string_new(vm, "rec3", 4);
    CvmValue fname = cvm_string_new(vm, "jit_test.py", 11);
    CvmCodeObject *co = cvm_code_new(vm, bc, 20, 3, 1, 0, 0, 1, 1, 16, 1,
                                     CVM_CO_OPTIMIZED | CVM_CO_NEWLOCALS | CVM_CO_NESTED, name);
    cvm_code_set_const(vm, co, 0, cvm_from_smi(0));
    cvm_code_set_const(vm, co, 1, cvm_from_smi(1));
    cvm_code_set_const(vm, co, 2, cvm_from_smi(-3));
    cvm_code_set_metadata(vm, co, fname, name, 0, 0, 1, 0, 0, -1, -1, 1, 0, 1, 0);
    CvmValue vn = cvm_string_new(vm, "n", 1);
    cvm_code_set_varname(vm, co, 0, vn);
    cvm_code_set_param_name(vm, co, 0, vn);
    cvm_decref(vm, vn);
    CvmValue f0 = cvm_string_new(vm, "self", 4);
    cvm_code_set_freevar(vm, co, 0, f0);
    cvm_decref(vm, f0);

    CvmCell *self_cell = cvm_cell_new(vm, CVM_UNBOUND);
    CvmTuple *clos = cvm_tuple_new(vm, 1);
    clos->items[0] = cvm_from_obj(self_cell);
    cvm_incref(cvm_from_obj(self_cell));
    cvm_tuple_finalize_gc(vm, clos);
    CvmFunc *fn = cvm_func_new_ex(vm, co, vm->globals, name, NULL, NULL, clos, NULL);
    cvm_incref(cvm_from_obj(fn));
    self_cell->val = cvm_from_obj(fn);
    cvm_decref(vm, cvm_from_obj(co));
    cvm_decref(vm, name);
    cvm_decref(vm, fname);
    cvm_decref(vm, cvm_from_obj(clos));

    CvmCodeObject *caller = jit_make_caller(vm, cvm_from_obj(fn), 100, -1, 1);
    CvmValue res = cvm_exec_with_globals(vm, caller, vm->globals, NULL);
    assert(!vm->exc_pending);
    assert(cvm_is_smi(res) && cvm_as_smi(res) == -33);
    cvm_decref(vm, res);
    cvm_decref(vm, cvm_from_obj(caller));
    cvm_decref(vm, cvm_from_obj(fn));
    cvm_decref(vm, cvm_from_obj(self_cell));
    cvm_gc_collect(vm);
    assert(cvm_live_objects(vm) == base_live);
}

int main(void) {
    CvmVM vm;
    cvm_vm_init(&vm, 1, NULL);

    test_slab_size_classes(&vm);
    test_gc_cycles(&vm);
    test_go_proxy_deferred_handles(&vm);
    test_type_c3_mro_and_version_propagation(&vm);
    test_weak_subclass_unregistration(&vm);
    test_shape_transitions_and_fused_bundles(&vm);
    test_instance_and_type_cycles(&vm);
    test_split_table_dict_and_32b_view(&vm);
    test_bigint_arithmetic_and_smi_norm(&vm);
    test_set_and_frozenset_cycles_and_hash(&vm);
    test_cell_closure_cycles(&vm);
    test_generator_frame_pool_and_cleanup(&vm);
    test_large_tuple_over_64k(&vm);
    test_generator_finalize_on_decref(&vm);
    test_atomic_tuple_untracking(&vm);
    test_items_aware_tuple(&vm);
    test_finalized_tuple_cycle(&vm);
    test_long_lived_growth_gate(&vm);
    test_throttled_gc_cycles(&vm);
    test_functools_partial_and_lru_cycles(&vm);
    test_native_ast_literal_parser(&vm);
    test_peephole_fusion_boundaries(&vm);
    test_quickening_property_and_builtin_deopt(&vm);
    test_immortal_singletons_and_const_leaves(&vm);
    test_fused_small_dict_and_slab_list(&vm);
    test_global_string_interning(&vm);
    test_sstr_7byte_and_simd_scan(&vm);
    test_slots_with_dict_no_slot_inflation(&vm);
    test_excgroup_and_template_types(&vm);
    test_mappingproxy_and_code_metadata(&vm);
    test_complex_and_code_replace(&vm);
    test_unicode_classification_and_code_type(&vm);
    test_module_make_spec_borrowed_refs(&vm);
    test_gc_teardown_borrowed_owner(&vm);
    test_flat_code_unaligned_reads(&vm);
    test_fyc_direct_loader(&vm);
    test_step25_dict_set_cycles(&vm);
    test_step25_frame_and_repr(&vm);
    test_deque_and_io_native(&vm);
    test_jit_fact(&vm);
    test_jit_cell_rebind(&vm);
    test_jit_moddiv(&vm);

    cvm_vm_destroy(&vm);
    assert(cvm_live_objects(&vm) == 0);
    assert(cvm_jit_live_arenas(&vm) == 0);
    printf("cvm_c_test PASS: live_objects=0\n");
    return 0;
}
