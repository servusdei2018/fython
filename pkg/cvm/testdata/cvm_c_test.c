#include "../cvm_vm.h"

#include <assert.h>
#include <stdio.h>
#include <stdlib.h>

static void test_slab_size_classes(CvmVM *vm) {
    uint64_t base_live = cvm_live_objects(vm);
    /* Exercise all 10 slab size classes (16..256 B) plus >256 B malloc fallback. */
    static const uint32_t kLens[] = { 7, 15, 31, 47, 63, 79, 110, 140, 170, 230, 400 };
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

int main(void) {
    CvmVM vm;
    cvm_vm_init(&vm, 1, NULL);

    test_slab_size_classes(&vm);
    test_gc_cycles(&vm);
    test_go_proxy_deferred_handles(&vm);

    cvm_vm_destroy(&vm);
    assert(cvm_live_objects(&vm) == 0);
    printf("cvm_c_test PASS: live_objects=0\n");
    return 0;
}
