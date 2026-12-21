//go:build cvm && cgo

#include "../cvm_val.h"

#include <stdlib.h>

static uint16_t alloc_shape_id(CvmVM *vm) {
    uint16_t id = ++vm->next_shape_id;
    if (id == 0) {
        id = ++vm->next_shape_id;
    }
    return id;
}

/* Slow path for mixed string representations, heap strings, and non-strings.
 * The dominant both-sstr case is handled inline by shape_attr_name_equal. */
__attribute__((noinline)) static bool shape_attr_name_equal_slow(CvmValue a, CvmValue b) {
    if (cvm_is_sstr(a)) {
        uint8_t la = cvm_sstr_len(a);
        if (cvm_is_sstr(b)) return false;
        if (!cvm_is_obj(b) || cvm_as_obj(b)->kind != CVM_OBJ_STRING) return cvm_val_equal(a, b);
        const CvmString *sb = (const CvmString *)cvm_as_obj(b);
        if (sb->len != la) return false;
        char ta[8];
        cvm_sstr_bytes(a, ta);
        return la == 0 || memcmp(ta, sb->data, la) == 0;
    }
    if (!cvm_is_obj(a) || cvm_as_obj(a)->kind != CVM_OBJ_STRING) return cvm_val_equal(a, b);
    const CvmString *sa = (const CvmString *)cvm_as_obj(a);
    if (cvm_is_sstr(b)) {
        uint8_t lb = cvm_sstr_len(b);
        if (sa->len != lb) return false;
        char tb[8];
        cvm_sstr_bytes(b, tb);
        return lb == 0 || memcmp(sa->data, tb, lb) == 0;
    }
    if (!cvm_is_obj(b) || cvm_as_obj(b)->kind != CVM_OBJ_STRING) return cvm_val_equal(a, b);
    const CvmString *sb = (const CvmString *)cvm_as_obj(b);
    return sa->len == sb->len && (sa->len == 0 || memcmp(sa->data, sb->data, sa->len) == 0);
}

/* Exact-name comparison for attribute keys stored in shapes and slots.
 * Equal sstr values have identical canonical CvmValue encodings, so the
 * common short-name path stays inline; everything else is outlined. */
static inline bool shape_attr_name_equal(CvmValue a, CvmValue b) {
    if (a == b) return true;
    if (cvm_is_sstr(a) && cvm_is_sstr(b)) return false;
    return shape_attr_name_equal_slow(a, b);
}

CvmShape *cvm_shape_new_root(CvmVM *vm, CvmType *owner_type) {
    uint8_t cls = 0;
    CvmShape *s = (CvmShape *)cvm_raw_alloc(&vm->alloc, sizeof(CvmShape), &cls);
    memset(s, 0, sizeof(*s));
    cvm_hdr_init(&s->hdr, CVM_OBJ_SHAPE, 0, cls, 0);
    s->shape_id = alloc_shape_id(vm);
    s->slot_idx = 0xFFFFU;
    s->num_slots = 0;
    s->parent = NULL;
    s->attr_name = CVM_NONE;
    s->owner_type = owner_type;
    s->transitions = NULL;
    s->trans_len = 0;
    s->trans_cap = 0;
    return s;
}

CvmShape *cvm_shape_transition(CvmVM *vm, CvmShape *shape, CvmValue attr_name) {
    for (uint16_t i = 0; i < shape->trans_len; i++) {
        if (shape_attr_name_equal(shape->transitions[i].attr_name, attr_name)) {
            return shape->transitions[i].next;
        }
    }

    uint8_t cls = 0;
    CvmShape *child = (CvmShape *)cvm_raw_alloc(&vm->alloc, sizeof(CvmShape), &cls);
    memset(child, 0, sizeof(*child));
    cvm_hdr_init(&child->hdr, CVM_OBJ_SHAPE, 0, cls, 0);
    child->shape_id = alloc_shape_id(vm);
    child->slot_idx = shape->num_slots;
    child->num_slots = (uint16_t)(shape->num_slots + 1U);
    child->parent = shape;
    cvm_incref(attr_name);
    child->attr_name = attr_name;
    child->owner_type = shape->owner_type;

    if (shape->trans_len == shape->trans_cap) {
        uint16_t new_cap = (shape->trans_cap == 0) ? 4U : (uint16_t)(shape->trans_cap * 2U);
        CvmShapeTransition *nt = (CvmShapeTransition *)realloc(
            shape->transitions, (size_t)new_cap * sizeof(CvmShapeTransition));
        if (nt == NULL) {
            abort();
        }
        shape->transitions = nt;
        shape->trans_cap = new_cap;
    }

    cvm_incref(attr_name);
    shape->transitions[shape->trans_len].attr_name = attr_name;
    shape->transitions[shape->trans_len].next = child; /* parent owns refcnt=1 */
    shape->trans_len++;

    /* Track observed slot count on owner_type for adaptive inline bundle sizing. */
    if (shape->owner_type != NULL &&
        (shape->owner_type->tp_flags & CVM_TPFLAG_HAS_SLOTS) == 0 &&
        shape->owner_type->slot_names == NULL &&
        child->num_slots > shape->owner_type->num_fixed_slots &&
        child->num_slots <= CVM_INSTANCE_MAX_INLINE_SLOTS) {
        shape->owner_type->num_fixed_slots = child->num_slots;
    }
    return child;
}

int32_t cvm_shape_lookup(const CvmShape *shape, CvmValue attr_name) {
    for (const CvmShape *s = shape; s != NULL && s->slot_idx != 0xFFFFU; s = s->parent) {
        if (shape_attr_name_equal(s->attr_name, attr_name)) {
            return (int32_t)s->slot_idx;
        }
    }
    return -1;
}

void cvm_shape_dealloc(CvmVM *vm, CvmShape *shape) {
    cvm_decref(vm, shape->attr_name);
    shape->attr_name = CVM_NONE;
    for (uint16_t i = 0; i < shape->trans_len; i++) {
        cvm_decref(vm, shape->transitions[i].attr_name);
        if (shape->transitions[i].next != NULL) {
            cvm_decref(vm, cvm_from_obj(shape->transitions[i].next));
        }
    }
    free(shape->transitions);
    shape->transitions = NULL;
    shape->trans_len = 0;
    shape->trans_cap = 0;
}

static bool instance_ensure_slot_cap(CvmInstance *inst, uint16_t need) {
    if (need <= inst->slot_cap) {
        return true;
    }
    uint16_t new_cap = (inst->slot_cap == 0) ? 4U : (uint16_t)(inst->slot_cap * 2U);
    while (new_cap < need) {
        new_cap = (uint16_t)(new_cap * 2U);
    }
    CvmValue *arr = (CvmValue *)malloc((size_t)new_cap * sizeof(CvmValue));
    if (arr == NULL) {
        abort();
    }
    for (uint16_t i = 0; i < inst->slot_cap; i++) {
        arr[i] = inst->slots[i];
    }
    for (uint16_t i = inst->slot_cap; i < new_cap; i++) {
        arr[i] = CVM_UNBOUND;
    }
    if (inst->slots != NULL && inst->slots != inst->inline_slots) {
        free(inst->slots);
    }
    inst->slots = arr;
    inst->slot_cap = new_cap;
    return true;
}

CvmInstance *cvm_instance_new(CvmVM *vm, CvmType *type) {
    uint16_t inline_cap = 0;
    uint16_t heap_cap = 0;

    if ((type->tp_flags & CVM_TPFLAG_HAS_SLOTS) != 0) {
        if (type->num_fixed_slots <= CVM_INSTANCE_MAX_INLINE_SLOTS) {
            inline_cap = type->num_fixed_slots;
        } else {
            inline_cap = 0;
            heap_cap = type->num_fixed_slots;
        }
    } else {
        /* Fused single-allocation slab bundles for 1..12 slots. */
        uint16_t hint = type->num_fixed_slots;
        if (hint < 4U) {
            hint = 4U;
        }
        if (hint > CVM_INSTANCE_MAX_INLINE_SLOTS) {
            hint = CVM_INSTANCE_MAX_INLINE_SLOTS;
        }
        inline_cap = hint;
    }

    size_t total = sizeof(CvmGCHead) + sizeof(CvmInstance) + (size_t)inline_cap * sizeof(CvmValue);
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;

    CvmInstance *inst = (CvmInstance *)cvm_gc_to_obj(gc);
    CvmShape *root = type->root_shape;
    uint16_t sid = (root != NULL) ? root->shape_id : 0U;
    cvm_hdr_init(&inst->hdr, CVM_OBJ_INSTANCE, 0, cls, sid);

    inst->type = type;
    cvm_incref(cvm_from_obj(type));
    inst->shape = root;
    if (root != NULL) {
        cvm_incref(cvm_from_obj(root));
    }
    inst->dict = NULL;
    inst->base_val = CVM_UNBOUND;
    inst->inline_cap = inline_cap;
    inst->inst_flags = 0;

    if (inline_cap > 0) {
        inst->slots = inst->inline_slots;
        inst->slot_cap = inline_cap;
        for (uint16_t i = 0; i < inline_cap; i++) {
            inst->inline_slots[i] = CVM_UNBOUND;
        }
    } else if (heap_cap > 0) {
        inst->slots = (CvmValue *)malloc((size_t)heap_cap * sizeof(CvmValue));
        if (inst->slots == NULL) {
            abort();
        }
        inst->slot_cap = heap_cap;
        for (uint16_t i = 0; i < heap_cap; i++) {
            inst->slots[i] = CVM_UNBOUND;
        }
    } else {
        inst->slots = NULL;
        inst->slot_cap = 0;
    }

    cvm_gc_track(vm, &inst->hdr);
    return inst;
}

static int32_t find_fixed_slot(const CvmType *type, CvmValue attr_name) {
    for (uint16_t i = 0; i < type->num_fixed_slots; i++) {
        if (shape_attr_name_equal(type->slot_names[i], attr_name)) {
            return (int32_t)i;
        }
    }
    return -1;
}

bool cvm_instance_get_slot(const CvmInstance *inst, CvmValue attr_name,
                           CvmValue *out_val, uint16_t *out_slot_idx) {
    if ((inst->type->tp_flags & CVM_TPFLAG_HAS_SLOTS) != 0) {
        int32_t idx = find_fixed_slot(inst->type, attr_name);
        if (idx >= 0 && (uint16_t)idx < inst->slot_cap) {
            CvmValue v = inst->slots[idx];
            if (v != CVM_UNBOUND) {
                *out_val = v;
                if (out_slot_idx != NULL) *out_slot_idx = (uint16_t)idx;
                return true;
            }
        }
        if (inst->dict != NULL) {
            return cvm_dict_get(inst->dict, attr_name, out_val);
        }
        return false;
    }

    if (inst->dict != NULL) {
        return cvm_dict_get(inst->dict, attr_name, out_val);
    }

    int32_t idx = cvm_shape_lookup(inst->shape, attr_name);
    if (idx >= 0 && (uint16_t)idx < inst->slot_cap) {
        CvmValue v = inst->slots[idx];
        if (v != CVM_UNBOUND) {
            *out_val = v;
            if (out_slot_idx != NULL) *out_slot_idx = (uint16_t)idx;
            return true;
        }
    }
    return false;
}

bool cvm_instance_set_slot(CvmVM *vm, CvmInstance *inst, CvmValue attr_name, CvmValue val,
                           uint16_t *out_slot_idx, CvmShape **out_next_shape) {
    {
        char ctmp[8]; const char *cp = NULL; uint32_t cl = 0;
        if (cvm_str_view(attr_name, ctmp, &cp, &cl) && cl == 9 && memcmp(cp, "__class__", 9) == 0) {
            if (!cvm_is_obj(val) || cvm_as_obj(val)->kind != CVM_OBJ_TYPE) {
                cvm_set_exception(vm, "TypeError", "__class__ must be set to a class");
                return false;
            }
            CvmType *new_tp = (CvmType *)cvm_as_obj(val);
            cvm_incref(val);
            cvm_decref(vm, cvm_from_obj(inst->type));
            inst->type = new_tp;
            if (new_tp->root_shape != NULL) {
                cvm_incref(cvm_from_obj(new_tp->root_shape));
                if (inst->shape != NULL) cvm_decref(vm, cvm_from_obj(inst->shape));
                inst->shape = new_tp->root_shape;
                inst->hdr.aux = new_tp->root_shape->shape_id;
            }
            return true;
        }
    }
    if ((inst->type->tp_flags & CVM_TPFLAG_HAS_SLOTS) != 0) {
        int32_t idx = find_fixed_slot(inst->type, attr_name);
        if (idx < 0) {
            cvm_set_exception(vm, "AttributeError", "object has no such slot attribute");
            return false;
        }
        CvmValue old = inst->slots[idx];
        cvm_incref(val);
        inst->slots[idx] = val;
        if (old != CVM_UNBOUND) {
            cvm_decref(vm, old);
        }
        if (out_slot_idx != NULL) *out_slot_idx = (uint16_t)idx;
        if (out_next_shape != NULL) *out_next_shape = inst->shape;
        return true;
    }

    int32_t idx = cvm_shape_lookup(inst->shape, attr_name);
    if (idx >= 0) {
        instance_ensure_slot_cap(inst, (uint16_t)(idx + 1));
        CvmValue old = inst->slots[idx];
        cvm_incref(val);
        inst->slots[idx] = val;
        if (old != CVM_UNBOUND) {
            cvm_decref(vm, old);
        }
        if (inst->dict != NULL) {
            cvm_dict_set(vm, inst->dict, attr_name, val);
        }
        if (out_slot_idx != NULL) *out_slot_idx = (uint16_t)idx;
        if (out_next_shape != NULL) *out_next_shape = inst->shape;
        return true;
    }

    CvmShape *next = cvm_shape_transition(vm, inst->shape, attr_name);
    instance_ensure_slot_cap(inst, next->num_slots);
    cvm_incref(cvm_from_obj(next));
    CvmShape *old_shape = inst->shape;
    inst->shape = next;
    inst->hdr.aux = next->shape_id;
    if (old_shape != NULL) {
        cvm_decref(vm, cvm_from_obj(old_shape));
    }

    uint16_t sidx = next->slot_idx;
    CvmValue old = inst->slots[sidx];
    cvm_incref(val);
    inst->slots[sidx] = val;
    if (old != CVM_UNBOUND) {
        cvm_decref(vm, old);
    }
    if (inst->dict != NULL) {
        cvm_dict_set(vm, inst->dict, attr_name, val);
    }
    if (out_slot_idx != NULL) *out_slot_idx = sidx;
    if (out_next_shape != NULL) *out_next_shape = next;
    return true;
}

bool cvm_instance_del_slot(CvmVM *vm, CvmInstance *inst, CvmValue attr_name) {
    if ((inst->type->tp_flags & CVM_TPFLAG_HAS_SLOTS) != 0) {
        int32_t idx = find_fixed_slot(inst->type, attr_name);
        if (idx >= 0 && (uint16_t)idx < inst->slot_cap && inst->slots[idx] != CVM_UNBOUND) {
            CvmValue old = inst->slots[idx];
            inst->slots[idx] = CVM_UNBOUND;
            cvm_decref(vm, old);
            return true;
        }
        return false;
    }

    int32_t idx = cvm_shape_lookup(inst->shape, attr_name);
    bool removed = false;
    if (idx >= 0 && (uint16_t)idx < inst->slot_cap && inst->slots[idx] != CVM_UNBOUND) {
        CvmValue old = inst->slots[idx];
        inst->slots[idx] = CVM_UNBOUND;
        cvm_decref(vm, old);
        removed = true;
    }
    if (inst->dict != NULL) {
        if (cvm_dict_del(vm, inst->dict, attr_name)) {
            removed = true;
        }
    }
    return removed;
}

CvmDict *cvm_instance_get_dict(CvmVM *vm, CvmInstance *inst) {
    if (inst->dict != NULL) {
        return inst->dict;
    }
    if ((inst->type->tp_flags & CVM_TPFLAG_HAS_SLOTS) != 0) {
        return NULL;
    }
    CvmDict *d = cvm_dict_new(vm, inst->shape != NULL ? (uint32_t)inst->shape->num_slots * 2U + 4U : 8U);
    for (const CvmShape *s = inst->shape; s != NULL && s->slot_idx != 0xFFFFU; s = s->parent) {
        if (s->slot_idx < inst->slot_cap && inst->slots[s->slot_idx] != CVM_UNBOUND) {
            cvm_dict_set(vm, d, s->attr_name, inst->slots[s->slot_idx]);
        }
    }
    inst->dict = d;
    inst->hdr.aux = 0; /* invalidate inline shape PIC so attribute loads read inst->dict */
    return d;
}

void cvm_instance_dealloc(CvmVM *vm, CvmInstance *inst) {
    cvm_weakrefs_fire_for(vm, inst);
    if (inst->slots != NULL) {
        for (uint16_t i = 0; i < inst->slot_cap; i++) {
            CvmValue v = inst->slots[i];
            inst->slots[i] = CVM_UNBOUND;
            if (v != CVM_UNBOUND) {
                cvm_decref(vm, v);
            }
        }
        if (inst->slots != inst->inline_slots) {
            free(inst->slots);
        }
        inst->slots = NULL;
        inst->slot_cap = 0;
    }
    if (inst->dict != NULL) {
        CvmDict *d = inst->dict;
        inst->dict = NULL;
        cvm_decref(vm, cvm_from_obj(d));
    }
    if (inst->base_val != CVM_UNBOUND) {
        CvmValue bv = inst->base_val;
        inst->base_val = CVM_UNBOUND;
        cvm_decref(vm, bv);
    }
    if (inst->shape != NULL) {
        CvmShape *s = inst->shape;
        inst->shape = NULL;
        cvm_decref(vm, cvm_from_obj(s));
    }
    if (inst->type != NULL) {
        CvmType *t = inst->type;
        inst->type = NULL;
        cvm_decref(vm, cvm_from_obj(t));
    }
}
