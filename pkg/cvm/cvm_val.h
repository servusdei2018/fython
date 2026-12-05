#ifndef CVM_VAL_H
#define CVM_VAL_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#if __STDC_HOSTED__
#include <string.h>
#else
static inline void *memset(void *dst, int c, size_t n) { return __builtin_memset(dst, c, n); }
static inline void *memcpy(void *dst, const void *src, size_t n) { return __builtin_memcpy(dst, src, n); }
#endif

/* Cold out-of-line helper annotation to prevent hot-register spills in dispatch handlers. */
#if defined(__clang__) && !defined(__SANITIZE_ADDRESS__)
#if !__has_feature(address_sanitizer)
#define CVM_COLD_HELPER __attribute__((noinline, cold)) [[clang::preserve_most]]
#else
#define CVM_COLD_HELPER __attribute__((noinline, cold))
#endif
#else
#define CVM_COLD_HELPER __attribute__((noinline, cold))
#endif

#define CVM_LIKELY(x)   __builtin_expect(!!(x), 1)
#define CVM_UNLIKELY(x) __builtin_expect(!!(x), 0)

/*
 * 8-byte tagged CvmValue (3-bit low tag on 8-byte aligned heap pointers):
 *   000 : Heap CvmObjHeader* (8-byte aligned)
 *   001 : 61-bit signed small integer (SMI)
 *   010 : Singletons (None, False, True, Unbound, NotImplemented, Ellipsis)
 *   011 : Inline short ASCII string (0..6 bytes + 3-bit length)
 */
typedef uint64_t CvmValue;

enum : uint64_t {
    CVM_TAG_MASK = 7ULL,
    CVM_TAG_OBJ  = 0ULL,
    CVM_TAG_SMI  = 1ULL,
    CVM_TAG_IMM  = 2ULL,
    CVM_TAG_SSTR = 3ULL,
};

enum : uint64_t {
    CVM_NONE     = (0ULL << 3) | CVM_TAG_IMM,
    CVM_FALSE    = (1ULL << 3) | CVM_TAG_IMM,
    CVM_TRUE     = (2ULL << 3) | CVM_TAG_IMM,
    CVM_UNBOUND  = (3ULL << 3) | CVM_TAG_IMM,
    CVM_NOT_IMPL = (4ULL << 3) | CVM_TAG_IMM,
    CVM_ELLIPSIS = (5ULL << 3) | CVM_TAG_IMM,
};

enum : int64_t {
    CVM_SMI_MAX = (1LL << 60) - 1,
    CVM_SMI_MIN = -(1LL << 60),
};

enum : uint32_t {
    CVM_OBJ_IMMORTAL = 0x80000000U,
};

typedef enum : uint8_t {
    CVM_OBJ_INT64    = 1,
    CVM_OBJ_FLOAT    = 2,
    CVM_OBJ_STRING   = 3,
    CVM_OBJ_CODE     = 4,
    CVM_OBJ_GO_PROXY = 5,
    /* Cycle-capable containers (preceded by 16 B CvmGCHead) */
    CVM_OBJ_TUPLE    = 16,
    CVM_OBJ_LIST     = 17,
    CVM_OBJ_DICT     = 18,
    CVM_OBJ_SET      = 19,
    CVM_OBJ_INSTANCE = 20,
    CVM_OBJ_FUNC     = 21,
    CVM_OBJ_GEN      = 22,
    CVM_OBJ_CELL     = 23,
} CvmObjKind;

/* Header flags (low 4 bits); high 4 bits store slab size_cls (0..9, 0xF = malloc). */
enum : uint8_t {
    CVM_FLAG_GC_TRACKED     = 1U << 0,
    CVM_FLAG_GC_UNREACHABLE = 1U << 1,
    CVM_FLAG_INTERNED       = 1U << 2,
    CVM_FLAG_MASK           = 0x0FU,
    CVM_CLS_SHIFT           = 4U,
    CVM_CLS_MALLOC          = 0x0FU,
};

/* Compact 8-byte object header. */
typedef struct CvmObjHeader {
    uint32_t refcnt; /* bit 31 = CVM_OBJ_IMMORTAL */
    uint8_t  kind;   /* CvmObjKind */
    uint8_t  flags;  /* low 4 bits: flags, high 4 bits: slab size class */
    uint16_t aux;    /* shape_id / tuple len / misc */
} CvmObjHeader;

static_assert(sizeof(CvmObjHeader) == 8, "CvmObjHeader must be 8 bytes");
static_assert(sizeof(CvmValue) == 8, "CvmValue must be 8 bytes");

/* 16-byte GC header prepended exclusively before cycle-capable containers. */
typedef struct CvmGCHead {
    struct CvmGCHead *gc_next;
    uintptr_t         gc_prev_gen; /* aligned prev pointer | gen (bits 0..1) */
} CvmGCHead;

static_assert(sizeof(CvmGCHead) == 16, "CvmGCHead must be 16 bytes");

static inline bool cvm_kind_is_gc(uint8_t kind) {
    return kind >= CVM_OBJ_TUPLE;
}

static inline CvmGCHead *cvm_obj_to_gc(CvmObjHeader *h) {
    return ((CvmGCHead *)h) - 1;
}

static inline CvmObjHeader *cvm_gc_to_obj(CvmGCHead *gc) {
    return (CvmObjHeader *)(gc + 1);
}

static inline uint8_t cvm_hdr_size_cls(const CvmObjHeader *h) {
    return (uint8_t)(h->flags >> CVM_CLS_SHIFT);
}

static inline void cvm_hdr_init(CvmObjHeader *h, CvmObjKind kind, uint8_t flags,
                                uint8_t size_cls, uint16_t aux) {
    h->refcnt = 1U;
    h->kind = (uint8_t)kind;
    h->flags = (uint8_t)((flags & CVM_FLAG_MASK) | (uint8_t)(size_cls << CVM_CLS_SHIFT));
    h->aux = aux;
}

/* Leaf object structs (no CvmGCHead prefix) */
typedef struct CvmInt64 {
    CvmObjHeader hdr;
    int64_t      val;
} CvmInt64;

typedef struct CvmFloat {
    CvmObjHeader hdr;
    double       val;
} CvmFloat;

typedef struct CvmString {
    CvmObjHeader hdr;
    uint32_t     hash;
    uint32_t     len;
    char         data[]; /* NUL-terminated UTF-8 bytes */
} CvmString;

typedef struct CvmExcEntry {
    int32_t start_ip;
    int32_t end_ip;
    int32_t target_ip;
    int32_t target_stack_depth;
    uint8_t push_lasti;
} CvmExcEntry;

typedef struct CvmLineSpan {
    uint32_t start_ip;
    uint32_t end_ip;
    uint32_t line;
    uint32_t col;
} CvmLineSpan;

typedef struct CvmCodeObject {
    CvmObjHeader  hdr;
    uint32_t     *code;
    CvmValue     *consts;
    CvmValue     *varnames;
    CvmExcEntry  *exc_table;
    CvmLineSpan  *line_table;
    CvmValue      name;
    uint32_t      code_len;
    uint32_t      consts_len;
    uint32_t      varnames_len;
    uint32_t      exc_len;
    uint32_t      line_len;
    uint16_t      num_locals;
    uint16_t      num_params;
    uint16_t      max_stack;
    uint16_t      first_lineno;
    uint32_t      co_flags;
} CvmCodeObject;

typedef struct CvmGoProxy {
    CvmObjHeader hdr;
    uint64_t     handle_id;
    uint32_t     proxy_flags;
    uint32_t     reserved;
} CvmGoProxy;

/* Cycle-capable container structs (allocated with 16 B CvmGCHead immediately preceding hdr) */
typedef struct CvmTuple {
    CvmObjHeader hdr; /* hdr.aux holds tuple length */
    CvmValue     items[];
} CvmTuple;

typedef struct CvmList {
    CvmObjHeader hdr;
    uint32_t     len;
    uint32_t     cap;
    CvmValue    *items;
} CvmList;

typedef struct CvmDictEntry {
    uint32_t hash;
    uint8_t  state; /* 0 = empty, 1 = occupied, 2 = tombstone */
    CvmValue key;
    CvmValue val;
} CvmDictEntry;

typedef struct CvmDict {
    CvmObjHeader  hdr;
    uint32_t      count;
    uint32_t      used;
    uint32_t      cap;
    uint32_t      version;
    CvmDictEntry *entries;
} CvmDict;

typedef struct CvmFunc {
    CvmObjHeader   hdr;
    CvmCodeObject *code;
    CvmDict       *globals;
    CvmValue       name;
} CvmFunc;

/* 10 slab size classes: 16, 32, 48, 64, 80, 96, 128, 160, 192, 256 B */
enum {
    CVM_SLAB_NUM_CLASSES = 10,
    CVM_GC_NUM_GENS      = 3,
    CVM_MAX_FRAMES       = 128,
    CVM_STACK_CAP        = 8192,
};

typedef struct CvmSlabChunk {
    struct CvmSlabChunk *next;
    size_t               bytes;
} CvmSlabChunk;

typedef struct CvmSlabAlloc {
    void         *freelist[CVM_SLAB_NUM_CLASSES];
    CvmSlabChunk *chunks;
    uint64_t      live_objects;
    uint64_t      live_bytes;
} CvmSlabAlloc;

typedef struct CvmGCGen {
    CvmGCHead head;
    uint32_t  count;
    uint32_t  threshold;
} CvmGCGen;

typedef struct CvmGCState {
    CvmGCGen gens[CVM_GC_NUM_GENS];
    bool     collecting;
    bool     enabled;
} CvmGCState;

typedef struct CvmCallFrame {
    const uint32_t      *ip;
    const CvmCodeObject *code;
    CvmValue            *locals;
    const CvmValue      *consts;
    CvmDict             *globals;
    CvmValue            *ret_slot;
    uint16_t             callee_num_locals;
} CvmCallFrame;

typedef struct CvmVM CvmVM;

/* Go callback invoked by C when calling a CvmGoProxy. Returns 0 on success, -1 on exception. */
typedef int (*CvmGoInvokeFn)(uint64_t vm_id, uint64_t handle_id,
                             const CvmValue *args, uint32_t argc, CvmValue *out_res);

struct CvmVM {
    CvmSlabAlloc       alloc;
    CvmGCState         gc;
    uint64_t           vm_id;
    CvmGoInvokeFn      go_invoke;
    CvmDict           *globals;
    CvmDict           *builtins;
    volatile uint32_t  eval_breaker;
    uint32_t           fp;
    uint32_t           max_frames;
    CvmValue          *stack_limit;

    /* Growable deferred Go-handle release queue (drained by Go on boundary return). */
    uint64_t          *dead_go_handles;
    uint32_t           dead_go_len;
    uint32_t           dead_go_cap;

    /* Exception state */
    bool               exc_pending;
    char               exc_type[64];
    char               exc_msg[256];

    CvmCallFrame       frames[CVM_MAX_FRAMES];
    CvmValue           stack[CVM_STACK_CAP];
};

/* Value tag helpers */
static inline bool cvm_is_obj(CvmValue v)  { return (v & CVM_TAG_MASK) == CVM_TAG_OBJ; }
static inline bool cvm_is_smi(CvmValue v)  { return (v & CVM_TAG_MASK) == CVM_TAG_SMI; }
static inline bool cvm_is_imm(CvmValue v)  { return (v & CVM_TAG_MASK) == CVM_TAG_IMM; }
static inline bool cvm_is_sstr(CvmValue v) { return (v & CVM_TAG_MASK) == CVM_TAG_SSTR; }

static inline bool cvm_smi_fits(int64_t n) {
    return n >= CVM_SMI_MIN && n <= CVM_SMI_MAX;
}

static inline CvmValue cvm_from_smi(int64_t n) {
    return ((uint64_t)n << 3) | CVM_TAG_SMI;
}

static inline int64_t cvm_as_smi(CvmValue v) {
    return (int64_t)v >> 3;
}

static inline CvmValue cvm_from_bool(bool b) {
    return b ? CVM_TRUE : CVM_FALSE;
}

static inline CvmValue cvm_from_obj(void *p) {
    return (CvmValue)(uintptr_t)p;
}

static inline CvmObjHeader *cvm_as_obj(CvmValue v) {
    return (CvmObjHeader *)(uintptr_t)v;
}

static inline CvmValue cvm_from_sstr(const char *s, uint8_t len) {
    uint64_t payload = 0;
    for (uint8_t i = 0; i < len && i < 6; i++) {
        payload |= ((uint64_t)(uint8_t)s[i]) << (16U + 8U * i);
    }
    return payload | ((uint64_t)(len & 7U) << 3) | CVM_TAG_SSTR;
}

static inline uint8_t cvm_sstr_len(CvmValue v) {
    return (uint8_t)((v >> 3) & 7U);
}

static inline void cvm_sstr_bytes(CvmValue v, char out[7]) {
    uint8_t len = cvm_sstr_len(v);
    for (uint8_t i = 0; i < len && i < 6; i++) {
        out[i] = (char)((v >> (16U + 8U * i)) & 0xFFU);
    }
    out[len] = '\0';
}

/* Allocator & Refcounting API */
void cvm_slab_init(CvmSlabAlloc *a);
void cvm_slab_destroy(CvmSlabAlloc *a);
CVM_COLD_HELPER void *cvm_slab_refill_cls(CvmSlabAlloc *a, uint8_t cls);
CVM_COLD_HELPER void cvm_dealloc_slow(CvmVM *vm, CvmObjHeader *h);

static inline void cvm_incref(CvmValue v) {
    if (cvm_is_obj(v)) {
        CvmObjHeader *h = cvm_as_obj(v);
        if (CVM_LIKELY((h->refcnt & CVM_OBJ_IMMORTAL) == 0)) {
            h->refcnt++;
        }
    }
}

static inline void cvm_decref(CvmVM *vm, CvmValue v) {
    if (cvm_is_obj(v)) {
        CvmObjHeader *h = cvm_as_obj(v);
        if (CVM_LIKELY((h->refcnt & CVM_OBJ_IMMORTAL) == 0)) {
            if (CVM_UNLIKELY(--h->refcnt == 0)) {
                cvm_dealloc_slow(vm, h);
            }
        }
    }
}

/* Object allocation & container operations */
void     *cvm_raw_alloc(CvmSlabAlloc *a, size_t total_bytes, uint8_t *out_cls);
void      cvm_raw_free(CvmSlabAlloc *a, void *ptr, uint8_t cls, size_t total_bytes);

CvmValue  cvm_int_from_i64(CvmVM *vm, int64_t n);
bool      cvm_val_as_i64(CvmValue v, int64_t *out);
CvmValue  cvm_float_new(CvmVM *vm, double d);
CvmValue  cvm_string_new(CvmVM *vm, const char *s, uint32_t len);
CvmValue  cvm_string_concat(CvmVM *vm, CvmValue a, CvmValue b);

CvmTuple *cvm_tuple_new(CvmVM *vm, uint16_t len);
CvmList  *cvm_list_new(CvmVM *vm, uint32_t cap);
void      cvm_list_append(CvmVM *vm, CvmList *lst, CvmValue v);
CvmDict  *cvm_dict_new(CvmVM *vm, uint32_t cap);
bool      cvm_dict_get(CvmDict *d, CvmValue key, CvmValue *out_val);
void      cvm_dict_set(CvmVM *vm, CvmDict *d, CvmValue key, CvmValue val);
CvmFunc  *cvm_func_new(CvmVM *vm, CvmCodeObject *code, CvmDict *globals, CvmValue name);

uint32_t  cvm_val_hash(CvmValue v);
bool      cvm_val_equal(CvmValue a, CvmValue b);
bool      cvm_val_truthy(CvmValue v);

/* Cycle GC API */
void      cvm_gc_init(CvmVM *vm);
void      cvm_gc_track(CvmVM *vm, CvmObjHeader *h);
void      cvm_gc_untrack(CvmVM *vm, CvmObjHeader *h);
uint64_t  cvm_gc_collect(CvmVM *vm);
uint64_t  cvm_live_objects(const CvmVM *vm);

/* CodeObject API */
CvmCodeObject *cvm_code_new(CvmVM *vm, const uint32_t *code, uint32_t code_len,
                            uint32_t consts_len, uint32_t varnames_len,
                            uint32_t exc_len, uint32_t line_len,
                            uint16_t num_locals, uint16_t num_params,
                            uint16_t max_stack, uint16_t first_lineno,
                            uint32_t co_flags, CvmValue name);
void cvm_code_set_const(CvmVM *vm, CvmCodeObject *co, uint32_t idx, CvmValue v);
void cvm_code_set_varname(CvmVM *vm, CvmCodeObject *co, uint32_t idx, CvmValue v);
void cvm_code_set_exc(CvmCodeObject *co, uint32_t idx, int32_t start_ip, int32_t end_ip,
                      int32_t target_ip, int32_t target_stack_depth, uint8_t push_lasti);
void cvm_code_set_line(CvmCodeObject *co, uint32_t idx, uint32_t start_ip, uint32_t end_ip,
                       uint32_t line, uint32_t col);
void cvm_code_dealloc(CvmVM *vm, CvmCodeObject *co);

/* FFI & Exception API */
CvmValue cvm_go_proxy_new(CvmVM *vm, uint64_t handle_id, uint32_t proxy_flags);
void     cvm_push_dead_go_handle(CvmVM *vm, uint64_t handle_id);
uint32_t cvm_drain_dead_go_handles(CvmVM *vm, uint64_t *out, uint32_t cap);
void     cvm_set_exception(CvmVM *vm, const char *exc_type, const char *msg);
void     cvm_clear_exception(CvmVM *vm);

/* VM lifecycle */
void     cvm_vm_init(CvmVM *vm, uint64_t vm_id, CvmGoInvokeFn go_invoke);
void     cvm_vm_destroy(CvmVM *vm);

#endif /* CVM_VAL_H */
