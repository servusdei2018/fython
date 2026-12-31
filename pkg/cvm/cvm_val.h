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
#define CVM_PRESERVE_MOST __attribute__((noinline)) [[clang::preserve_most]]
#else
#define CVM_COLD_HELPER __attribute__((noinline, cold))
#define CVM_PRESERVE_MOST __attribute__((noinline))
#endif
#else
#define CVM_COLD_HELPER __attribute__((noinline, cold))
#define CVM_PRESERVE_MOST __attribute__((noinline))
#endif

#define CVM_LIKELY(x)   __builtin_expect(!!(x), 1)
#define CVM_UNLIKELY(x) __builtin_expect(!!(x), 0)

/*
 * 8-byte tagged CvmValue (3-bit low tag on 8-byte aligned heap pointers):
 *   000 : Heap CvmObjHeader* (8-byte aligned)
 *   001 : 61-bit signed small integer (SMI)
 *   010 : Singletons (None, False, True, Unbound, NotImplemented, Ellipsis)
 *   011 : Inline short ASCII string (0..7 bytes in bits 8..63 + 3-bit length in bits 3..5)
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

/* Fill a short local-frame slice with CVM_UNBOUND without emitting a libc
 * memset_pattern16 call. The opaque pointer step keeps LoopIdiomRecognize
 * from lowering the loop back to a call. */
static inline void cvm_fill_unbound_range(CvmValue *p, CvmValue *end) {
    while (p < end) {
        *p++ = CVM_UNBOUND;
        __asm__ volatile("");
    }
}

enum : uint32_t {
    CVM_OBJ_IMMORTAL = 0x80000000U,
};

typedef enum : uint8_t {
    CVM_OBJ_INT64        = 1,
    CVM_OBJ_FLOAT        = 2,
    CVM_OBJ_STRING       = 3,
    CVM_OBJ_CODE         = 4,
    CVM_OBJ_GO_PROXY     = 5,
    CVM_OBJ_SHAPE        = 6,
    CVM_OBJ_BUILTIN_FN   = 7,
    CVM_OBJ_METHOD_DESCR = 8,
    CVM_OBJ_BIGINT       = 9,
    CVM_OBJ_RANGE        = 10,
    CVM_OBJ_BYTES        = 11,
    CVM_OBJ_BYTEARRAY    = 12,
    CVM_OBJ_MEMORYVIEW   = 13,
    CVM_OBJ_MEMBER_DESCR = 14,
    /* Cycle-capable containers (preceded by 16 B CvmGCHead) */
    CVM_OBJ_TUPLE        = 16,
    CVM_OBJ_LIST         = 17,
    CVM_OBJ_DICT         = 18,
    CVM_OBJ_SET          = 19,
    CVM_OBJ_INSTANCE     = 20,
    CVM_OBJ_FUNC         = 21,
    CVM_OBJ_GEN          = 22,
    CVM_OBJ_CELL         = 23,
    CVM_OBJ_TYPE         = 24,
    CVM_OBJ_BOUND_METHOD = 25,
    CVM_OBJ_PROPERTY     = 26,
    CVM_OBJ_STATICMETHOD = 27,
    CVM_OBJ_CLASSMETHOD  = 28,
    CVM_OBJ_SUPER        = 29,
    CVM_OBJ_MODULE       = 30,
    CVM_OBJ_DICT_VIEW    = 31,
    CVM_OBJ_FROZENSET    = 32,
    CVM_OBJ_SLICE        = 33,
    CVM_OBJ_ITER         = 34,
    CVM_OBJ_EXC          = 35,
    CVM_OBJ_TRACEBACK    = 36,
    CVM_OBJ_COROUTINE    = 37,
    CVM_OBJ_ASYNC_GEN    = 38,
    CVM_OBJ_SRE_PATTERN  = 39,
    CVM_OBJ_SRE_MATCH    = 40,
    CVM_OBJ_JSON_SCANNER = 41,
    CVM_OBJ_JSON_ENCODER = 42,
    CVM_OBJ_SRE_SCANNER  = 43,
    CVM_OBJ_PARTIAL      = 44,
    CVM_OBJ_LRU_CACHE    = 45,
    CVM_OBJ_MAPPINGPROXY = 46,
    CVM_OBJ_DEQUE        = 47,
    CVM_OBJ_STRINGIO     = 48,
    CVM_OBJ_BYTESIO      = 49,
    CVM_OBJ_FRAME        = 50,
    CVM_OBJ_WEAKREF      = 51,
    CVM_OBJ_LAZY_IMPORT  = 52,
    CVM_OBJ_ASYNCGEN_STEP = 53,
} CvmObjKind;

/* Header flags (low 4 bits); high 4 bits store slab size_cls (0..9, 0xF = malloc). */
enum : uint8_t {
    CVM_FLAG_GC_TRACKED     = 1U << 0,
    CVM_FLAG_GC_UNREACHABLE = 1U << 1,
    CVM_FLAG_INTERNED       = 1U << 2,
    /* Bit 3: on CVM_OBJ_TUPLE, indicates the tuple owns references to heap objects;
     * on CVM_OBJ_STRING, indicates a VM-side non-ASCII codepoint checkpoint entry exists;
     * on CVM_OBJ_DICT, indicates d->keys points to the contiguous inline CvmDictKeys in CvmSmallDict. */
    CVM_FLAG_HAS_OBJ_ITEMS     = 1U << 3,
    CVM_FLAG_HAS_CP_INDEX      = 1U << 3,
    CVM_FLAG_DICT_INLINE_KEYS  = 1U << 3,
    /* Bit 2 on CVM_OBJ_INSTANCE: instance has a lazy side-table identity hash. */
    CVM_FLAG_HAS_ID_HASH       = 1U << 2,
    CVM_FLAG_MASK           = 0x0FU,
    CVM_CLS_SHIFT           = 4U,
    CVM_CLS_MALLOC          = 0x0FU,
    CVM_SLAB_HEAP_CLS       = CVM_CLS_MALLOC,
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
    union {
        uintptr_t gc_prev_gen; /* aligned prev pointer | gen (bits 0..1) */
        int64_t   gc_refs;     /* live only during collect_generation */
    };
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
    uint32_t     cp_len; /* cached codepoint count; UINT32_MAX until computed for non-ASCII */
    uint8_t      ascii;  /* cached: all bytes < 0x80 (codepoint index == byte index) */
    uint8_t      pad[3];
    char         data[]; /* NUL-terminated UTF-8 bytes */
} CvmString;

static_assert(sizeof(CvmString) == 24, "CvmString header must be 24 bytes");

/* VM-side checkpoint table entry for non-ASCII strings > 64 bytes (byte offset every 64 codepoints). */
typedef struct CvmStrCpEntry {
    const CvmString *str;      /* NULL = empty, (const CvmString *)(uintptr_t)1 = tombstone */
    uint32_t        *offsets;  /* heap-allocated array of byte offsets */
    uint32_t         count;    /* number of checkpoints */
} CvmStrCpEntry;

typedef struct CvmBigInt {
    CvmObjHeader hdr; /* hdr.aux = sign (0 = positive, 1 = negative) */
    uint32_t     len; /* number of 32-bit limbs (>= 1, top limb != 0) */
    uint32_t     limbs[];
} CvmBigInt;

typedef struct CvmRange {
    CvmObjHeader hdr;
    int64_t      start;
    int64_t      stop;
    int64_t      step;
} CvmRange;

typedef struct CvmBytes {
    CvmObjHeader hdr;
    uint32_t     hash;
    uint32_t     len;
    uint8_t      data[]; /* NUL-terminated */
} CvmBytes;

typedef struct CvmByteArray {
    CvmObjHeader hdr;
    uint32_t     len;
    uint32_t     cap;
    uint8_t     *data;
} CvmByteArray;

typedef struct CvmMemoryView {
    CvmObjHeader hdr;
    CvmValue     owner;
    uint8_t     *ptr;
    int64_t      len;
    int64_t      stride;
    uint8_t      readonly;
    uint8_t      released;
} CvmMemoryView;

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

typedef struct CvmVM CvmVM;
typedef struct CvmType CvmType;
typedef struct CvmShape CvmShape;
typedef struct CvmInstance CvmInstance;
typedef struct CvmDict CvmDict;
typedef struct CvmDictKeys CvmDictKeys;
typedef struct CvmDictView CvmDictView;
typedef struct CvmSet CvmSet;
typedef struct CvmSlice CvmSlice;
typedef struct CvmIter CvmIter;
typedef struct CvmTuple CvmTuple;
typedef struct CvmCell CvmCell;
typedef struct CvmMonitoringState CvmMonitoringState;
typedef struct CvmException CvmException;
typedef struct CvmTraceback CvmTraceback;
typedef struct CvmGenerator CvmGenerator;
typedef struct CvmGenBufNode CvmGenBufNode;

/* CodeObject flags synchronized with pkg/vm/frame.go */
enum : uint32_t {
    CVM_CO_OPTIMIZED       = 0x0001U,
    CVM_CO_NEWLOCALS       = 0x0002U,
    CVM_CO_VARARGS         = 0x0004U,
    CVM_CO_VARKEYWORDS     = 0x0008U,
    CVM_CO_NESTED          = 0x0010U,
    CVM_CO_GENERATOR       = 0x0020U,
    CVM_CO_NOFREE          = 0x0040U,
    CVM_CO_COROUTINE       = 0x0080U,
    CVM_CO_ASYNC_GENERATOR = 0x0200U,
};

/* Lazily cached Tier A `except AttributeError: pass` fast-path metadata per PC. */
typedef struct CvmTierAAttrEntry {
    int32_t  target_ip;          /* -1 = no Tier A handler; >=0 = jump target IP */
    int32_t  target_stack_depth;
    uint32_t globals_ver;
    uint32_t builtins_ver;
    uint8_t  checked;
    uint8_t  ver_valid;
    uint8_t  check_type_error;   /* 1 when handler is `except (TypeError, AttributeError): pass` */
    uint8_t  pad;
} CvmTierAAttrEntry;

/* Inline-cache kinds for attr_pic on CvmCodeObject */
typedef enum : uint8_t {
    CVM_IC_NONE            = 0,
    CVM_IC_INSTANCE_SLOT   = 1,
    CVM_IC_CLASS_ATTR      = 2,
    CVM_IC_PROPERTY        = 3,
    CVM_IC_ATTR_MISS       = 4,
    CVM_IC_SLOT_TRANSITION = 5,
    CVM_IC_GLOBAL          = 6,
    CVM_IC_MODULE_ATTR     = 7,
    CVM_IC_TYPE_ATTR       = 8,
    CVM_IC_DICT_ATTR       = 9,
    CVM_IC_BUILTIN_ATTR    = 10,
} CvmICKind;

typedef struct CvmFunc CvmFunc;

/*
 * GUARDRAIL 3: cached_val, next_shape, cached_getter, and target_fn are
 * BORROWED pointers strictly guarded behind the 64-bit monotonic type_version
 * check (inst->type->type_version == pic->type_ver) or module mod_id +
 * dict_ver. Never decref them in cvm_code_dealloc.
 */
typedef struct CvmAttrPICEntry {
    uint64_t  type_ver;
    union {
        struct {
            uint16_t shape_id;
            uint16_t slot_idx;
        };
        uint32_t dict_ver;
    };
    uint8_t   kind;
    uint8_t   pad[3];
    CvmValue  cached_val;
    union {
        CvmShape *next_shape;
        CvmFunc  *cached_getter;
    };
} CvmAttrPICEntry;

typedef enum : uint8_t {
    CVM_METHOD_IC_NONE          = 0,
    CVM_METHOD_IC_FUNC          = 1,
    CVM_METHOD_IC_BUILTIN_DESCR = 2,
    CVM_METHOD_IC_MODULE_FN     = 3,
    CVM_METHOD_IC_SUPER         = 4,
    CVM_METHOD_IC_DICT_FUNC     = 5,
    CVM_METHOD_IC_SUPER_DESCR   = 6,
    CVM_METHOD_IC_SUPER_CALLABLE = 7,
} CvmMethodICKind;

typedef struct CvmMethodPICEntry {
    uint64_t type_ver;
    uint64_t extra_ver; /* this_class->type_version for SUPER; CvmCodeObject* for FUNC/DICT_FUNC */
    uint32_t dict_ver;
    uint16_t shape_id;
    uint8_t  kind;
    uint8_t  pad;
    CvmValue target_fn;
} CvmMethodPICEntry;

/* Per-PC OP_LOAD_GLOBAL cache, guarded by globals ptr + globals->version +
 * builtins->version. cached_val is borrowed (guarded by both versions). */
typedef struct CvmGlobalICEntry {
    CvmDict *globals;
    uint32_t gver;
    uint32_t bver;
    uint8_t  valid;
    uint8_t  pad[3];
    CvmValue cached_val;
} CvmGlobalICEntry;

/* Side-table entry mapping one emitted guard site back to interpreter state:
 * bytecode pc, operand depth before that pc, and exit kind
 * (0 = resume at pc, 1 = unwind with a pending exception, 2 = entry guard). */
typedef struct CvmJitSideEntry {
    uint32_t pc;
    uint16_t depth;
    uint16_t kind;
    uint16_t pad;
} CvmJitSideEntry;

/* Per-code-object native compilation record (lazily allocated on the first
 * cold-path call; cloned code objects start with none). The emitted bytes
 * live in a VM-owned arena and stay mapped until VM teardown. */
typedef struct CvmJitCode {
    void             *entry;
    void             *deopt_stub;
    CvmJitSideEntry  *deopt_map;
    uint32_t          deopt_len;
    uint32_t          call_count;
    uint16_t          emitted_bytes;
    int16_t           pinned_local;
    int16_t           pinned2_local;
    uint8_t           state; /* 0 = unseen, 1 = compiled, 2 = refused */
    uint8_t           pad[1];
} CvmJitCode;

/* One live native activation, indexed by native depth on the VM. */
typedef struct CvmJitCtx {
    CvmValue        *locals;
    struct CvmCodeObject *code;
    void            *saved_base;
    void            *saved_rsp;
} CvmJitCtx;

typedef struct CvmJitArena {
    void             *base;
    size_t            len;
    struct CvmJitArena *next;
} CvmJitArena;

typedef enum : uint8_t {
    CVM_JIT_NOT_HANDLED = 0,
    CVM_JIT_HANDLED     = 1,
    CVM_JIT_LANDED      = 2,
} CvmJitInvokeResult;

typedef void     (*CvmJitDecrefFn)(CvmVM *vm, CvmValue v);
typedef CvmValue (*CvmJitSetupRangeFn)(CvmVM *vm, CvmValue *args, uint16_t count);
typedef CvmValue (*CvmJitRange1Fn)(CvmVM *vm, int64_t stop);
typedef CvmValue (*CvmJitResumeFn)(CvmVM *vm, const uint32_t *ip, CvmValue *sp,
                                   CvmValue *locals, const CvmValue *consts, uint32_t inst);
typedef CvmValue (*CvmJitTeardownFn)(CvmVM *vm, CvmValue result, CvmValue *junk_top,
                                     CvmValue *locals);
typedef CvmValue (*CvmJitCallMethodPicFn)(CvmVM *vm, CvmValue *new_base, uint32_t argc,
                                          const struct CvmCodeObject *co, uint32_t pc);

/* Fixed-slot runtime stub table, pinned in a register inside emitted code so
 * helper calls are short indirect calls with no large-model address materialisation. */
typedef struct CvmJitHelpers {
    CvmJitDecrefFn      decref;
    CvmJitSetupRangeFn  setup_range;
    CvmJitTeardownFn    return_teardown;
    const void         *dispatch_table;
    void               *unwind_exception;
    CvmJitRange1Fn      range1;
    CvmJitResumeFn      resume_dispatch;
} CvmJitHelpers;

typedef struct CvmCodeObject {
    CvmObjHeader       hdr;
    uint32_t          *code;
    CvmValue          *consts;
    CvmValue          *varnames;
    CvmValue          *param_names;
    CvmValue          *cellvars;
    CvmValue          *freevars;
    int32_t           *cell_param_indices;
    CvmExcEntry       *exc_table;
    CvmLineSpan       *line_table;
    CvmAttrPICEntry   *attr_pic;       /* lazily allocated on first miss */
    CvmMethodPICEntry *method_pic;     /* lazily allocated on first miss */
    CvmGlobalICEntry  *global_ic;      /* lazily allocated on first global miss */
    CvmDictKeys      **const_key_pic;  /* lazily allocated cache for OP_BUILD_CONST_KEY_MAP */
    CvmTierAAttrEntry *tier_a_attr;    /* lazily allocated Tier A AttributeError pass cache */
    CvmValue           name;
    CvmValue           qualname;
    CvmValue           filename;
    uint32_t           code_len;
    uint32_t           consts_len;
    uint32_t           varnames_len;
    uint32_t           param_names_len;
    uint32_t           cellvars_len;
    uint32_t           freevars_len;
    uint32_t           cell_param_indices_len;
    uint32_t           exc_len;
    uint32_t           line_len;
    uint16_t           num_locals;
    uint16_t           num_params;
    uint16_t           posonly_argcount;
    uint16_t           kwonly_argcount;
    uint16_t           pos_param_count;
    uint16_t           direct_capture_base;
    uint16_t           direct_capture_count;
    int16_t            varargs_idx;
    int16_t            varkw_idx;
    uint16_t           max_stack;
    uint16_t           first_lineno;
    uint8_t            fast_call_ok;
    uint8_t            reserved_pad;
    uint32_t           co_flags;
    /* Appended last so every pre-existing field keeps its offset. */
    CvmJitCode       *jit;             /* lazily allocated native compilation record */
} CvmCodeObject;

typedef struct CvmGoProxy {
    CvmObjHeader hdr;
    uint64_t     handle_id;
    uint32_t     proxy_flags;
    uint32_t     reserved;
    /* Lightweight bound-method cache (owned refs): last callable getattr
     * result by name. Only BUILTIN_FN/FUNC/BOUNDED results are cached. */
    CvmValue     cached_name;
    CvmValue     cached_result;
    /* Cached Go-host hash (valid when hash_valid): avoids a bridge
     * crossing per dict/set operation on proxy keys (weakrefs, types). */
    int64_t      cached_hash;
    uint8_t      hash_valid;
    uint8_t      ccall_flags;
    uint16_t     ccall_pad;
    uint32_t     ccall_idx;   /* 1-based index into vm->proxy_ccall_table; 0 = none */
    CvmValue     cached_shadow;
} CvmGoProxy;
_Static_assert(sizeof(CvmGoProxy) == 64, "CvmGoProxy must stay in 64-byte slab class 3");

typedef enum : uint8_t {
    CVM_CCALL_NONE        = 0,
    CVM_CCALL_NOARGS      = 1,
    CVM_CCALL_O           = 2,
    CVM_CCALL_FASTCALL    = 3,
    CVM_CCALL_FASTCALL_KW = 4,
    CVM_CCALL_MAPPING     = 5,
} CvmProxyCCallKind;

typedef struct CvmProxyCCallEntry {
    void    *fn;
    void    *self_stub;
    void    *mp_sub;
    void    *mp_ass_sub;
    void    *mp_len;
    uint8_t  kind;
    uint8_t  flags;
    uint16_t pad;
    uint32_t handle_id;
} CvmProxyCCallEntry;

/* Compile-time 256-bit ASCII first-byte mask for one SRE_BRANCH arm. */
typedef struct CvmSreBranchMask {
    uint64_t bits[4];   /* bits[b >> 6] & (1ULL << (b & 63)) */
} CvmSreBranchMask;

/* Native _sre pattern (CPython SRE bytecode program). */
typedef struct CvmSrePattern {
    CvmObjHeader hdr;
    CvmValue     pattern_str;  /* original pattern (str/bytes) or None */
    CvmValue     groupindex;   /* dict name->int, owned */
    CvmValue     indexgroup;   /* tuple name-or-None per group, owned (or template parts) */
    uint32_t    *code;
    uint32_t     code_len;
    uint32_t     flags;
    uint32_t     ngroups;      /* capturing groups excluding group 0 */
    uint8_t      is_bytes;
    uint8_t      pad[3];
    /* Parsed INFO block (first-char fast reject). */
    uint32_t     info_mask;
    uint32_t     info_lo;
    uint32_t     info_hi;
    uint32_t    *info_prefix;     /* codepoints, malloc'd */
    uint32_t     info_prefix_len;
    uint32_t     info_prefix_skip;
    int32_t     *info_overlap;    /* malloc'd, prefix_len entries */
    uint32_t    *info_charset;    /* copied charset program, malloc'd */
    uint32_t     info_charset_len;
    uint64_t     info_ascii_bits[4]; /* precomputed info_charset test for cp < 256 */
    uint8_t      info_ascii_bits_valid;
    uint8_t      info_pad[7];
    /* Precomputed per-arm ASCII first-byte masks for SRE_BRANCH (O(1) LUT). */
    int32_t          *branch_lut;        /* code_len entries: -1 or index into branch_masks */
    CvmSreBranchMask *branch_masks;      /* packed exact masks */
    uint32_t          branch_mask_count;
    uint32_t          branch_pad;
} CvmSrePattern;

/* Native _sre match (also used for scanner with code==NULL pattern refs). */
typedef struct CvmSreMatch {
    CvmObjHeader hdr;
    CvmValue     pattern;  /* owned CvmSrePattern value */
    CvmValue     string;   /* owned subject (str/bytes) */
    int32_t     *spans;    /* 2*(ngroups+1) codepoint indices, -1 unset, malloc'd */
    uint32_t     ngroups;
    int32_t      pos;
    int32_t      endpos;
    int32_t      lastindex; /* 0 = none set yet */
} CvmSreMatch;

/* Native _sre scanner (stateful search cursor over a subject). */
typedef struct CvmSreScanner {
    CvmObjHeader hdr;
    CvmValue     pattern; /* owned CvmSrePattern value */
    CvmValue     string;  /* owned subject */
    int32_t      pos;
    int32_t      endpos;
} CvmSreScanner;

/* Native _json scanner callable state. */
typedef struct CvmJsonScanner {
    CvmObjHeader hdr;
    CvmValue     context;
    CvmValue     object_hook;
    CvmValue     object_pairs_hook;
    CvmValue     parse_int;
    CvmValue     parse_float;
    CvmValue     parse_constant;
    CvmValue     memo;
    bool         strict;
} CvmJsonScanner;

/* Native _json encoder callable state. */
typedef struct CvmJsonEncoder {
    CvmObjHeader hdr;
    CvmValue     default_fn;
    CvmValue     encoder_fn;  /* encode_basestring[_ascii] */
    CvmValue     indent;      /* None or string */
    CvmValue     key_sep;
    CvmValue     item_sep;
    bool         sort_keys;
    bool         skipkeys;
    bool         allow_nan;
    bool         check_circular;
} CvmJsonEncoder;

/* Forward declarations for structs referenced by _functools types */
typedef struct CvmTuple CvmTuple;
typedef struct CvmDict CvmDict;

/* Native _functools.partial callable object (GC-tracked). */
typedef struct CvmPartial {
    CvmObjHeader hdr;
    CvmType     *type;
    CvmValue     func;
    CvmTuple    *args;
    CvmDict     *keywords;
    CvmDict     *attrs;
    uint32_t     phcount;
} CvmPartial;

/* Native weak reference (ref or proxy) to a CVM-owned referent. The
 * referent is borrowed (never incref'd) so it can die while references
 * exist; live objects are chained on vm->weakref_head and are marked
 * dead (referent = CVM_UNBOUND) by cvm_weakrefs_fire_for when the
 * referent is deallocated. The callback, when not CVM_NONE, is owned. */
/* PEP 810 lazy import placeholder. Owns its string values; resolution is
 * driven by cold load/attribute paths and replaces the owner dict slot. */
typedef struct CvmLazyImport {
    CvmObjHeader hdr;
    CvmValue     module;
    CvmValue     symbol;
    CvmValue     package;
    int32_t      level;
    uint8_t      return_leaf;
} CvmLazyImport;

typedef struct CvmWeakRef CvmWeakRef;
struct CvmWeakRef {
    CvmObjHeader hdr;
    CvmValue     referent; /* borrowed; CVM_UNBOUND once dead */
    CvmValue     callback; /* owned; CVM_NONE when absent */
    CvmWeakRef  *next;        /* vm->weakref_head all-live chain */
    CvmWeakRef  *prev;        /* all-live chain back-link */
    CvmWeakRef  *bucket_next; /* referent-pointer hash bucket chain */
    CvmType     *sub_type;    /* owned subclass type; NULL for base ReferenceType */
    CvmDict     *sub_dict;    /* owned lazy subclass __dict__; NULL when unset/absent */
    uint32_t     hash;     /* referent hash captured at creation */
    uint8_t      is_proxy;
};

/* Doubly-linked LRU ring node for bounded CvmLRUCache. */
typedef struct CvmLRUNode {
    struct CvmLRUNode *prev;
    struct CvmLRUNode *next;
    CvmValue           key;
    CvmValue           result;
    uint32_t           hash;
} CvmLRUNode;

/* Native _functools._lru_cache_wrapper callable object (GC-tracked). */
typedef struct CvmLRUCache {
    CvmObjHeader  hdr;
    CvmValue      user_func;
    CvmValue      cache_info_type;
    CvmDict      *cache;      /* Used for unbounded (maxsize < 0) caches */
    CvmDict      *attrs;      /* Writable __dict__ for update_wrapper / user attrs */
    CvmLRUNode    root;       /* Circular doubly-linked ring sentinel (maxsize > 0) */
    CvmLRUNode  **buckets;    /* Open-addressing hash table with backward-shift deletion */
    uint32_t      bucket_cap; /* Power of 2, or 0 when unallocated */
    uint32_t      currsize;   /* Active entries in bounded cache */
    int64_t       maxsize;    /* -1 = None (unbounded), 0 = disabled, > 0 = bounded */
    uint64_t      hits;
    uint64_t      misses;
    bool          typed;
} CvmLRUCache;

/* Descriptor & protocol function pointers on CvmType */
typedef CvmValue (*CvmDescrGetFn)(CvmVM *vm, CvmValue descr, CvmValue obj, CvmType *obj_type);
typedef bool     (*CvmDescrSetFn)(CvmVM *vm, CvmValue descr, CvmValue obj, CvmValue val);
typedef CvmValue (*CvmCallFn)(CvmVM *vm, CvmValue callable, const CvmValue *args, uint32_t argc, CvmDict *kwargs);
typedef CvmValue (*CvmIterFn)(CvmVM *vm, CvmValue obj);
typedef CvmValue (*CvmIterNextFn)(CvmVM *vm, CvmValue iter);
typedef CvmValue (*CvmRichCmpFn)(CvmVM *vm, CvmValue a, CvmValue b, uint8_t cmp_op);
typedef uint32_t (*CvmHashFn)(CvmVM *vm, CvmValue obj, bool *ok);
typedef CvmValue (*CvmReprFn)(CvmVM *vm, CvmValue obj);
typedef CvmValue (*CvmNativeFn)(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs);

/* Non-GC leaf structs for shapes and native callables */
typedef struct CvmShapeTransition {
    CvmValue  attr_name;
    CvmShape *next;
} CvmShapeTransition;

struct CvmShape {
    CvmObjHeader        hdr;
    uint16_t            shape_id;
    uint16_t            slot_idx;   /* 0xFFFF for root shape */
    uint16_t            num_slots;
    uint16_t            trans_len;
    uint16_t            trans_cap;
    uint16_t            reserved_pad;
    CvmShape           *parent;     /* borrowed pointer to parent shape */
    CvmValue            attr_name;  /* owned string (CVM_NONE for root) */
    CvmType            *owner_type; /* borrowed pointer to owning CvmType */
    CvmShapeTransition *transitions;
};

typedef struct CvmBuiltinFn {
    CvmObjHeader hdr;
    CvmNativeFn  fn;
    CvmValue     name;
    CvmValue     module; /* owning module name, or CVM_UNBOUND for builtins */
} CvmBuiltinFn;

typedef struct CvmMethodDescr {
    CvmObjHeader hdr;
    CvmNativeFn  fn;
    CvmValue     name;
    CvmType     *owner_type; /* borrowed */
} CvmMethodDescr;

/* CvmType tp_flags */
enum : uint32_t {
    CVM_TPFLAG_HEAPTYPE        = 1U << 0,
    CVM_TPFLAG_BASETYPE        = 1U << 1,
    CVM_TPFLAG_DEFAULT_GETATTR = 1U << 2,
    CVM_TPFLAG_HAS_SLOTS       = 1U << 3,
    CVM_TPFLAG_IS_EXC          = 1U << 4,
    CVM_TPFLAG_CUSTOM_SETATTR  = 1U << 5,
    CVM_TPFLAG_CUSTOM_DELATTR  = 1U << 6,
    CVM_TPFLAG_BUILTIN_SUBCLASS = 1U << 7,
    CVM_TPFLAG_DEFAULT_NEW     = 1U << 8,
    CVM_TPFLAG_NO_DATA_DESCR   = 1U << 9,
    CVM_TPFLAG_TYPING_GENERIC  = 1U << 10,
    CVM_TPFLAG_ABSTRACT        = 1U << 11,
};

enum : uint16_t {
    CVM_INSTANCE_MAX_INLINE_SLOTS = 12,
};

/* Cycle-capable container structs (allocated with 16 B CvmGCHead immediately preceding hdr) */
typedef struct CvmTuple {
    CvmObjHeader hdr;
    uint32_t     len; /* element count (hdr.aux unused for tuples) */
    CvmValue     items[];
} CvmTuple;

typedef struct CvmList {
    CvmObjHeader hdr; /* hdr.aux stores backing buffer slab class (CVM_SLAB_HEAP_CLS if heap/NULL) */
    uint32_t     len;
    uint32_t     cap;
    CvmValue    *items;
} CvmList;

static_assert(sizeof(CvmList) == 24, "CvmList must remain 24 bytes");

/* Native collections.deque backing store (ring buffer). The Python-visible
 * object is a CvmInstance of type_deque (or a subclass) holding this in
 * base_val, mirroring the defaultdict pattern. hdr.aux bit 0 is the
 * repr recursion guard. */
typedef struct CvmDeque {
    CvmObjHeader hdr;
    CvmValue    *buf;
    uint32_t     cap;
    uint32_t     head; /* slot of logical element 0 */
    uint32_t     len;
    uint32_t     version; /* bumped on mutation (iteration guard) */
    int64_t      maxlen;  /* -1 = unbounded */
} CvmDeque;

/* Native io.StringIO backing store: UTF-8 bytes with a byte-offset pos.
 * newline_mode: 0 = "\n" (default, no translation), 1 = "" (universal
 * split, no translation), 2 = None (universal-newline translation),
 * 3 = "\r", 4 = "\r\n" (write translation). */
typedef struct CvmStringIO {
    CvmObjHeader hdr;
    uint8_t     *buf;
    uint32_t     len;
    uint32_t     cap;
    int64_t      pos; /* byte offset */
    uint8_t      newline_mode;
    uint8_t      closed;
    uint8_t      pad[2];
} CvmStringIO;

/* Native io.BytesIO backing store. exports counts live memoryview
 * exports from getbuffer(); resizing while exports > 0 is a BufferError. */
typedef struct CvmBytesIO {
    CvmObjHeader hdr;
    uint8_t     *buf;
    uint32_t     len;
    uint32_t     cap;
    int64_t      pos;
    uint32_t     exports;
    uint8_t      closed;
    uint8_t      pad[3];
} CvmBytesIO;

static inline uint8_t cvm_list_buf_cls(const CvmList *lst) {
    return (uint8_t)lst->hdr.aux;
}

static inline void cvm_list_set_buf_cls(CvmList *lst, uint8_t cls) {
    lst->hdr.aux = (uint16_t)cls;
}

typedef struct CvmDictKeyEntry {
    uint32_t hash;
    uint32_t pad;
    CvmValue key;
    CvmValue val; /* used inline in combined mode (dict->values == NULL) */
} CvmDictKeyEntry;

struct CvmDictKeys {
    uint32_t         refcnt;
    uint32_t         dk_size;        /* hash table size (power of 2, >= 8) */
    uint32_t         dk_nentries;    /* used entries in dk_entries[] (insertion order) */
    uint32_t         dk_usable;      /* remaining usable slots before resize */
    uint32_t         dk_entries_cap; /* allocated capacity of dk_entries[] */
    uint8_t          dk_is_shared;   /* 1 if created as shared split-table keys */
    uint8_t          dk_slab_cls;    /* slab class for standalone CvmDictKeys, or CVM_SLAB_HEAP_CLS */
    uint8_t          dk_inline;      /* 1 if embedded inline inside CvmSmallDict */
    uint8_t          dk_pad;
    void            *dk_indices;     /* signed int8_t[] (size<=128), int16_t[] (<=32768), int32_t[] */
    CvmDictKeyEntry *dk_entries;
};

struct CvmDict {
    CvmObjHeader hdr; /* hdr.aux stores split-table values slab class (CVM_SLAB_HEAP_CLS if combined/heap) */
    uint32_t     count;
    uint32_t     version;
    CvmDictKeys *keys;
    CvmValue    *values; /* NULL = combined mode; non-NULL = split mode (CvmValue[keys->dk_nentries]) */
    CvmVM       *vm;     /* owning VM, for Python-level __hash__/__eq__ dispatch */
};

/* Fused inline small dict: CvmDict + contiguous 8-slot/5-entry CvmDictKeys in a single 256 B slab slot. */
typedef struct CvmSmallDict {
    CvmDict         base;
    CvmDictKeys     inline_keys;
    int8_t          inline_indices[8];
    CvmDictKeyEntry inline_entries[5];
} CvmSmallDict;

static_assert(sizeof(CvmGCHead) + sizeof(CvmSmallDict) <= 256,
              "CvmSmallDict with GC header must fit in 256-byte slab class");

enum : uint16_t {
    CVM_DICT_VIEW_KEYS   = 0,
    CVM_DICT_VIEW_VALUES = 1,
    CVM_DICT_VIEW_ITEMS  = 2,
};

struct CvmDictView {
    CvmObjHeader hdr; /* hdr.aux = CVM_DICT_VIEW_{KEYS,VALUES,ITEMS} */
    CvmDict     *dict;
};

static_assert(sizeof(CvmGCHead) + sizeof(CvmDictView) == 32,
              "CvmDictView must fit in 32-byte slab class");

typedef struct CvmSetEntry {
    uint32_t hash;
    uint8_t  state; /* 0 = empty, 1 = occupied, 2 = tombstone */
    CvmValue key;
} CvmSetEntry;

struct CvmSet {
    CvmObjHeader hdr;
    uint32_t     count;
    uint32_t     used;
    uint32_t     cap;
    uint32_t     hash; /* cached hash for frozenset (0 = uncomputed) */
    CvmSetEntry *entries;
    CvmVM       *vm;   /* owning VM, for Python-level __hash__/__eq__ dispatch */
};

struct CvmSlice {
    CvmObjHeader hdr;
    CvmValue     start;
    CvmValue     stop;
    CvmValue     step;
};

typedef enum : uint8_t {
    CVM_ITER_LIST       = 0,
    CVM_ITER_TUPLE      = 1,
    CVM_ITER_STR        = 2,
    CVM_ITER_DICT       = 3,
    CVM_ITER_DICT_VIEW  = 4,
    CVM_ITER_SET        = 5,
    CVM_ITER_RANGE      = 6,
    CVM_ITER_ENUMERATE  = 7,
    CVM_ITER_ZIP        = 8,
    CVM_ITER_REVERSED   = 9,
    CVM_ITER_MAP        = 10,
    CVM_ITER_FILTER     = 11,
    CVM_ITER_BYTES      = 12,
    CVM_ITER_SEQPROTO   = 13,
    CVM_ITER_ISLICE     = 14,
    CVM_ITER_DICT_VIEW_REV = 15,
    CVM_ITER_DEQUE      = 16,
    CVM_ITER_SENTINEL   = 17,
    CVM_ITER_CHAIN      = 18,
    CVM_ITER_GROUPBY    = 19,
    CVM_ITER_GROUPER    = 20,
    CVM_ITER_PRODUCT    = 21,
    CVM_ITER_REPEAT     = 22,
} CvmIterKind;

struct CvmIter {
    CvmObjHeader hdr;      /* hdr.aux = CvmIterKind (low byte) | view_kind (high byte) */
    CvmValue     target;   /* container, sub-iterator, or tuple of sub-iterators */
    CvmValue     extra;    /* callable for map/filter, or CVM_NONE */
    int64_t      index;    /* current position or range cur */
    int64_t      stop;     /* range stop or snapshot count for dict/set */
    int64_t      step;     /* range step or enumerate start */
};

struct CvmCell {
    CvmObjHeader hdr;
    CvmValue     val;
};

static_assert(sizeof(CvmGCHead) + sizeof(CvmCell) == 32,
              "CvmCell with GC header must be 32 bytes");

typedef struct CvmMappingProxy {
    CvmObjHeader hdr;
    CvmValue     mapping;
} CvmMappingProxy;

typedef struct CvmFunc {
    CvmObjHeader   hdr;
    CvmCodeObject *code;
    CvmDict       *globals;
    CvmValue       name;
    CvmTuple      *defaults;
    CvmDict       *kwdefaults;
    CvmTuple      *closure;
    CvmTuple      *direct_captures;
    CvmDict       *attrs; /* lazy function __dict__ for decorators/wraps */
    CvmValue       globals_obj; /* optional dict-subclass globals (e.g. annotationlib _StringifierDict) */
} CvmFunc;

struct CvmException {
    CvmObjHeader hdr;
    CvmType     *exc_type;
    CvmTuple    *args;
    CvmValue     tb;
    CvmValue     cause;
    CvmValue     context;
    CvmValue     stop_val;
    uint8_t      suppress_context;
    CvmDict     *dict;
};

struct CvmTraceback {
    CvmObjHeader hdr;
    CvmValue     tb_next;
    CvmValue     tb_funcname;
    CvmValue     tb_filename;
    CvmValue     code;
    uint32_t     tb_lineno;
    uint32_t     tb_lasti;
    CvmValue     tb_globals; /* owning frame's globals dict value, or CVM_UNBOUND */
    CvmValue     tb_locals;  /* owning frame's locals snapshot/dict, or CVM_UNBOUND */
};

/* Snapshot frame object (sys._getframe / tb_frame materialization).
 * Values are owned references; back is a frame value or CVM_NONE. */
typedef struct CvmFrameObj {
    CvmObjHeader hdr;
    CvmValue     code;
    CvmValue     globals;
    CvmValue     locals;
    CvmValue     back;
    int64_t      lineno;
    int64_t      lasti;
} CvmFrameObj;

typedef enum : uint8_t {
    CVM_GEN_CREATED   = 0,
    CVM_GEN_SUSPENDED = 1,
    CVM_GEN_RUNNING   = 2,
    CVM_GEN_CLOSED    = 3,
} CvmGenState;

struct CvmGenBufNode {
    CvmGenBufNode *next;
    uint16_t       cap;
    CvmValue      *buf;
};

struct CvmGenerator {
    CvmObjHeader   hdr;
    CvmCodeObject *code;
    CvmDict       *globals;
    CvmTuple      *closure;
    CvmValue      *cells;
    CvmValue      *frame_buf;
    CvmValue       yield_from_sub;
    CvmValue       gen_return_val; /* return value delivered via the zero-StopIteration channel */
    uint8_t        has_return_val; /* gen_return_val holds an owned value (gen finished) */
    CvmValue       exc_stack_saved; /* detached active_exc while suspended (NONE = none) */
    CvmValue      *saved_exc_stack; /* detached exc_stack entries in stack order */
    uint32_t       saved_exc_len;
    uint32_t       saved_exc_cap;
    uint32_t       saved_ip;
    uint32_t       saved_sp_len;
    uint16_t       frame_buf_cap;
    uint16_t       num_cells;
    uint8_t        state;
    uint8_t        yield_from_primed;
    uint8_t        suspend_await;
};

typedef struct CvmAsyncGenStep {
    CvmObjHeader   hdr;
    CvmGenerator  *gen;
    CvmValue       send_val;
    CvmValue       throw_exc;
    uint8_t        is_throw;
    uint8_t        begun;
    uint8_t        close_mode;
    uint8_t        pad;
} CvmAsyncGenStep;

struct CvmType {
    CvmObjHeader   hdr;
    CvmType       *metaclass;
    CvmType       *base;
    CvmTuple      *bases;
    CvmTuple      *mro;
    CvmValue       name;
    CvmDict       *dict;
    CvmShape      *root_shape;
    uint64_t       type_version;
    uint32_t       tp_flags;
    uint16_t       num_fixed_slots;
    uint16_t       reserved_pad;
    CvmValue      *slot_names;

    /* GUARDRAIL 2: Weak back-pointers to direct subclasses (never strong refs). */
    CvmType      **subclasses;
    uint32_t       subclasses_len;
    uint32_t       subclasses_cap;

    /* Descriptor / protocol function pointer slots */
    CvmDescrGetFn  tp_get;
    CvmDescrSetFn  tp_set;
    CvmCallFn      tp_call;
    CvmIterFn      tp_iter;
    CvmIterNextFn  tp_iternext;

    /* Borrowed dunders cached by type_refresh_flags / cvm_type_modified (never owned).
     * 3-state encoding for dunders: CVM_UNBOUND = absent on MRO, CVM_NONE = non-cacheable
     * (fall back to MRO lookup), otherwise plain CvmFunc / CvmMethodDescr / CvmBuiltinFn. */
    CvmValue       cached_init_fn;
    CvmValue       cached_new_fn;
    CvmValue       cached_str_fn;
    CvmValue       cached_contains_fn;
    CvmValue       cached_getitem_fn;
    CvmValue       cached_lt_fn;
    CvmValue       cached_le_fn;
    CvmValue       cached_gt_fn;
    CvmValue       cached_ge_fn;
    CvmValue       cached_eq_fn;
    CvmValue       cached_ne_fn;
    CvmValue       cached_hash_fn;
    CvmValue       cached_bool_fn;
    CvmValue       cached_len_fn;
    CvmRichCmpFn   tp_richcompare;
    CvmHashFn      tp_hash;
    CvmReprFn      tp_repr;
    /* CPython stores __qualname__ in a type slot, not in tp_dict. */
    CvmValue       qualname;
};

struct CvmInstance {
    CvmObjHeader hdr; /* hdr.aux stores shape_id for 1-load PIC guard */
    CvmType     *type;
    CvmShape    *shape;
    CvmValue    *slots;
    CvmDict     *dict;       /* lazy __dict__ */
    CvmValue     base_val;   /* underlying builtin value for builtin subclasses (CVM_UNBOUND if none) */
    uint16_t     slot_cap;
    uint16_t     inline_cap; /* 0..CVM_INSTANCE_MAX_INLINE_SLOTS */
    uint32_t     inst_flags;
    CvmValue     inline_slots[];
};

typedef struct CvmBoundMethod {
    CvmObjHeader hdr;
    CvmValue     func;
    CvmValue     self;
} CvmBoundMethod;

typedef struct CvmProperty {
    CvmObjHeader hdr;
    CvmValue     fget;
    CvmValue     fset;
    CvmValue     fdel;
    CvmValue     doc;
    CvmValue     owner;
} CvmProperty;

typedef struct CvmMemberDescr {
    CvmObjHeader hdr;
    CvmValue     name;
    CvmType     *owner; /* borrowed */
    uint16_t     slot_idx; /* index in owner->slot_names; 0xFFFF when unresolved */
    uint16_t     pad;
} CvmMemberDescr;

typedef struct CvmStaticMethod {
    CvmObjHeader hdr;
    CvmValue     callable;
} CvmStaticMethod;

typedef struct CvmClassMethod {
    CvmObjHeader hdr;
    CvmValue     callable;
} CvmClassMethod;

typedef struct CvmSuper {
    CvmObjHeader hdr;
    CvmType     *this_class;
    CvmValue     obj;
    CvmType     *obj_type;
} CvmSuper;

typedef struct CvmModule {
    CvmObjHeader hdr;
    CvmValue     name;
    CvmDict     *dict;
    uint64_t     mod_id;
} CvmModule;

/* 13 slab size classes: 16, 32, 48, 64, 80, 96, 128, 160, 192, 256, 320, 384, 512 B */
enum {
    CVM_SLAB_NUM_CLASSES = 13,
    CVM_GC_NUM_GENS      = 3,
    CVM_MAX_FRAMES       = 1024,
    CVM_STACK_CAP        = 32768,
};

typedef struct CvmSlabChunk {
    struct CvmSlabChunk *next;
    size_t               bytes;
} CvmSlabChunk;

typedef struct CvmSlabAlloc {
    void         *freelist[CVM_SLAB_NUM_CLASSES];
    uint8_t      *bump_cur[CVM_SLAB_NUM_CLASSES];
    uint8_t      *bump_end[CVM_SLAB_NUM_CLASSES];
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
    /* Throttled-collection counters (CPython-style generational triggers):
     * tracks since last gen0 collect, gen0 collects since last gen1
     * collect, gen1 collects since last gen2 collect. */
    uint32_t pending0;
    uint32_t pending1;
    uint32_t pending2;
    /* Long-lived growth gate for the oldest generation (CPython-style):
     * long_lived_pending counts objects promoted gen1 -> gen2 since the last
     * full collection; long_lived_total is the live oldest-generation size
     * at that collection. A gen2 pass only runs when the oldest generation
     * has grown by more than 25%. */
    uint64_t long_lived_pending;
    uint64_t long_lived_total;
    uint32_t full_collections; /* completed gen2 passes (diagnostics) */
} CvmGCState;

typedef struct CvmCallFrame {
    const uint32_t      *ip;
    const CvmCodeObject *code;
    CvmValue            *locals;
    const CvmValue      *consts;
    CvmDict             *globals;
    CvmDict             *locals_dict;    /* non-NULL during class body execution */
    CvmValue             locals_mapping; /* non-UNBOUND if class namespace is a custom dict subclass */
    CvmValue             globals_obj;    /* non-UNBOUND if globals is a custom dict subclass */
    CvmValue            *ret_slot;
    CvmValue            *cells;
    CvmGenerator        *active_gen;
    uint16_t             callee_num_locals;
    uint16_t             num_cells;
    uint8_t              stop_on_return;
    uint8_t              cells_owned;   /* 0 = borrowed, 1 = malloc-owned, 2 = inline in value stack */
} CvmCallFrame;

/* Go callback invoked by C when calling a legacy GoCallable proxy. Returns 0 on success, -1 on exception. */
typedef int (*CvmGoInvokeFn)(uint64_t vm_id, uint64_t handle_id,
                             const CvmValue *args, uint32_t argc, CvmValue *out_res);

/* Flattened argument descriptions passed alongside a CvmValue argument
 * vector so the Go proxy bridge can decode common arguments without
 * re-entering C per argument. */
typedef enum : uint8_t {
    CVM_ARG_NONE     = 0,
    CVM_ARG_BOOL     = 1,
    CVM_ARG_INT      = 2,
    CVM_ARG_FLOAT    = 3,
    CVM_ARG_STR      = 4,
    CVM_ARG_BYTES    = 5,
    CVM_ARG_GO_PROXY = 6,
    CVM_ARG_FALLBACK = 7,
} CvmArgKind;

enum : uint8_t {
    CVM_ARG_FLAG_ASCII = 1U << 0,
    CVM_ARG_FLAG_SSTR  = 1U << 1,
};

typedef struct CvmArgDesc {
    uint8_t     kind;
    uint8_t     flags;
    int32_t     len;
    uint64_t    raw;   /* INT/FLOAT bits, SSTR CvmValue, GO_PROXY handle, or FALLBACK CvmValue */
    const char *ptr;   /* heap STR/BYTES data; GO_PROXY fallback object pointer */
} CvmArgDesc;

static_assert(sizeof(CvmArgDesc) == 24, "CvmArgDesc layout");
static_assert(offsetof(CvmArgDesc, raw) == 8, "CvmArgDesc raw offset");
static_assert(offsetof(CvmArgDesc, ptr) == 16, "CvmArgDesc ptr offset");

/* Bulk container export for the CVM->Go bridge. Both fill the VM-owned
 * CvmArgDesc scratch (grown on demand, freed in cvm_vm_destroy) with one
 * flattened descriptor per element so Go decodes a whole dict/list/tuple in a
 * single C->Go crossing instead of one crossing per element. The sequence
 * exporters return the element count; the dict exporter returns the
 * interleaved key/value descriptor count (2 * entries). STR/BYTES descriptors
 * borrow the owning CVM object's bytes, which stay alive for the duration of
 * the crossing. Declared out of line so hot opcode dispatch is unaffected. */
uint32_t cvm_bridge_export_seq(CvmVM *vm, CvmValue v);
uint32_t cvm_bridge_export_dict(CvmVM *vm, CvmValue v);

/* Flat Go->CVM container transfer. The Go bridge encodes a whole plain
 * dict/list/tuple tree into a pointer-free postfix stream of CvmBridgeItem
 * records plus a side byte buffer holding string/bytes payloads, then asks C
 * to rebuild the tree in a single crossing. Records are child-before-parent,
 * so a container record pops its children off a build stack. `children` is the
 * element count (dict: entry count). Returns an owned CvmValue. */
typedef struct CvmBridgeItem {
    uint8_t  kind;
    uint8_t  flags;
    uint16_t children;
    uint32_t len;
    uint32_t data_off;
    uint64_t payload;
} CvmBridgeItem;

enum : uint8_t {
    CVM_BR_NONE  = 0,
    CVM_BR_BOOL  = 1,
    CVM_BR_INT   = 2,
    CVM_BR_FLOAT = 3,
    CVM_BR_STR   = 4,
    CVM_BR_BYTES = 5,
    CVM_BR_TUPLE = 6,
    CVM_BR_LIST  = 7,
    CVM_BR_DICT  = 8,
};

static_assert(sizeof(CvmBridgeItem) == 24, "CvmBridgeItem layout");

CvmValue cvm_bridge_import(CvmVM *vm, const CvmBridgeItem *items, uint32_t n,
                           const uint8_t *data, uint32_t data_len);

/* Protocol operations forwarded across the C -> Go boundary for CVM_OBJ_GO_PROXY. */
typedef enum : uint8_t {
    CVM_PROXY_GETATTR    = 1,
    CVM_PROXY_SETATTR    = 2,
    CVM_PROXY_DELATTR    = 3,
    CVM_PROXY_CALL       = 4,
    CVM_PROXY_ITER       = 5,
    CVM_PROXY_ITERNEXT   = 6,
    CVM_PROXY_GETITEM    = 7,
    CVM_PROXY_SETITEM    = 8,
    CVM_PROXY_DELITEM    = 9,
    CVM_PROXY_LEN        = 10,
    CVM_PROXY_BOOL       = 11,
    CVM_PROXY_RICHCMP    = 12,
    CVM_PROXY_REPR       = 13,
    CVM_PROXY_STR        = 14,
    CVM_PROXY_CONTAINS   = 15,
    CVM_PROXY_ISINSTANCE = 16,
    CVM_PROXY_HASH       = 17,
    CVM_PROXY_BINARY_OP  = 18,
    CVM_PROXY_NEW_INSTANCE = 19,
    CVM_PROXY_ISSUBCLASS   = 20,
    CVM_PROXY_MEMORYVIEW   = 21,
    CVM_PROXY_TOBYTES      = 22,
    CVM_PROXY_CALLABLE     = 23,
} CvmProxyOp;

/* Return codes for CvmGoProxyOpFn:
 *   0 = success (*out_res is owned CvmValue)
 *   1 = iterator exhausted (for CVM_PROXY_ITERNEXT) or NotImplemented (for binary/richcmp)
 *  -1 = exception pending on vm
 */
typedef int (*CvmGoProxyOpFn)(uint64_t vm_id, uint64_t handle_id, uint8_t op,
                              uint8_t sub_op, CvmValue arg1, CvmValue arg2,
                              const CvmArgDesc *args_desc,
                              const CvmValue *args, uint32_t argc, CvmDict *kwargs,
                              CvmValue *out_res);

typedef int (*CvmGoImportFn)(uint64_t vm_id, CvmValue name, uint8_t level,
                             uint8_t return_leaf, CvmDict *globals, CvmValue *out_mod);

typedef int (*CvmGoCompileFn)(uint64_t vm_id, CvmValue source, CvmValue filename,
                              CvmValue mode, int64_t flags, CvmValue *out_code);
typedef int (*CvmGoNormIdentFn)(uint64_t vm_id, const char *s, uint32_t n, char *out, uint32_t cap);
typedef void (*CvmGoSysExtrasFn)(uint64_t vm_id);
typedef int (*CvmGoExecModuleFileFn)(uint64_t vm_id, CvmValue mod, CvmValue origin, CvmValue loader);

/* Cold-tail cooperative thread-runner callbacks (NULL in standalone C builds). */
typedef void     (*CvmGoThreadYieldFn)(uint64_t vm_id);
typedef int      (*CvmGoThreadSleepFn)(uint64_t vm_id, double secs);
typedef int      (*CvmGoThreadLockOpFn)(uint64_t vm_id, uint64_t lock_key, uint8_t op,
                                        uint8_t blocking, double timeout, int64_t *out_val);
typedef int      (*CvmGoThreadSpawnFn)(uint64_t vm_id, CvmValue target, CvmValue args,
                                       CvmValue kwargs, uint8_t daemon, uint64_t *out_ident);
typedef int      (*CvmGoThreadJoinFn)(uint64_t vm_id, uint64_t ident, double timeout);
typedef int      (*CvmGoThreadIsAliveFn)(uint64_t vm_id, uint64_t ident);
typedef uint64_t (*CvmGoThreadIdentFn)(uint64_t vm_id);

typedef struct CvmThreadExecState CvmThreadExecState;

/* Proxy flags stored in CvmGoProxy.proxy_flags */
enum : uint32_t {
    CVM_PROXY_FLAG_LEGACY_FN = 0U,
    CVM_PROXY_FLAG_VAL       = 1U << 0,
    CVM_PROXY_FLAG_BUILTIN_FN = 1U << 1,
    CVM_PROXY_FLAG_TYPE      = 1U << 2,
    CVM_PROXY_FLAG_TYPING_GENERIC = 1U << 3,
    CVM_PROXY_FLAG_BOUND_METHOD  = 1U << 4,
};

/* One saved active_exc slot. owner_fp is the 1-based vm->fp of the frame
 * whose PUSH_EXC_INFO created the entry (0 = none). Frame exit pops every
 * entry with owner_fp >= the exiting frame's 1-based fp, so entry needs no
 * per-call snapshot: ownership is carried by the stack itself. */
typedef struct CvmExcStackEntry {
    CvmValue val;       /* previous active_exc (owned ref, stolen on push) */
    uint32_t owner_fp;
    uint32_t pad;
} CvmExcStackEntry;

typedef struct CvmIdHashEntry {
    CvmValue key;
    uint32_t hash;
    uint8_t  state; /* 0 empty, 1 used, 2 tombstone */
} CvmIdHashEntry;

struct CvmVM {
    CvmSlabAlloc       alloc;
    CvmGCState         gc;
    uint64_t           vm_id;
    CvmGoInvokeFn      go_invoke;
    CvmGoProxyOpFn     go_proxy_op;
    CvmGoImportFn      go_import;
    CvmGoCompileFn     go_compile;
    CvmDict           *globals;
    CvmDict           *builtins;
    volatile uint32_t  eval_breaker;
    uint32_t           fp;
    uint32_t           max_frames;
    CvmValue          *stack_limit;
    CvmValue          *sp_cursor;     /* top of active operand stack for nested C->Python calls */
    uint32_t           dunder_reserve; /* cumulative slots reserved at stack top by nested safe dunder calls */
    int32_t            int_max_str_digits; /* sys int->str / str->int digit limit (0 = disabled) */
    CvmValue          *active_locals; /* active frame locals for 0-arg super() */
    const uint32_t    *sync_return_ip; /* return ip stashed by cold dispatch for the next sync frame */
    uint32_t           sync_return_fp; /* fp the stashed return ip belongs to */

    /* Type & shape version generators */
    uint64_t           next_type_version;
    uint16_t           next_shape_id;

    /* Builtin type hierarchy */
    CvmType           *type_object;
    CvmType           *type_type;
    CvmType           *type_int;
    CvmType           *type_bool;
    CvmType           *type_float;
    CvmType           *type_str;
    CvmType           *type_tuple;
    CvmType           *type_list;
    CvmType           *type_dict;
    CvmType           *type_set;
    CvmType           *type_frozenset;
    CvmType           *type_function;
    CvmType           *type_generator;
    CvmType           *type_none;
    CvmType           *type_range;
    CvmType           *type_slice;
    CvmType           *type_dict_view; /* alias of type_dict_keys */
    CvmType           *type_dict_keys;
    CvmType           *type_dict_values;
    CvmType           *type_dict_items;
    CvmType           *type_defaultdict;
    CvmType           *type_deque;
    CvmType           *type_iobase;
    CvmType           *type_textiobase;
    CvmType           *type_bufferediobase;
    CvmType           *type_stringio;
    CvmType           *type_bytesio;
    CvmType           *type_simple_namespace;
    CvmType           *type_complex;
    CvmType           *type_builtin_function;
    CvmType           *type_method_descriptor;
    CvmType           *type_iter;
    CvmType           *type_module;
    CvmType           *type_bytes;
    CvmType           *type_bytearray;
    CvmType           *type_memoryview;
    CvmType           *type_coroutine;
    CvmType           *type_async_gen;
    CvmType           *type_sre_pattern;
    CvmType           *type_sre_match;
    CvmType           *type_sre_scanner;
    CvmType           *type_json_scanner;
    CvmType           *type_json_encoder;
    CvmType           *type_partial;
    CvmType           *type_lru_cache;
    CvmType           *type_placeholder;
    CvmValue           placeholder_singleton;
    CvmValue           lru_kwd_mark;
    CvmValue           str___contains__;
    CvmNativeFn        builtin_getattr_fn;
    CvmNativeFn        builtin_len_fn;
    CvmNativeFn        builtin_isinstance_fn;
    /* Lazily initialized native _ast module & core type pointers (owned refs). */
    CvmValue           ast_module;
    CvmType           *type_ast_base;
    CvmType           *type_ast_expression;
    CvmType           *type_ast_constant;
    CvmType           *type_ast_unaryop;
    CvmType           *type_ast_uadd;
    CvmType           *type_ast_usub;
    CvmType           *type_ast_binop;
    CvmType           *type_ast_add;
    CvmType           *type_ast_sub;
    CvmType           *type_ast_tuple;
    CvmType           *type_ast_list;
    CvmType           *type_ast_dict;
    CvmType           *type_ast_set;
    CvmType           *type_ast_load;
    CvmValue           ast_load_singleton;
    CvmValue           ast_uadd_singleton;
    CvmValue           ast_usub_singleton;
    CvmValue           ast_add_singleton;
    CvmValue           ast_sub_singleton;
    CvmType           *type_tzinfo;
    CvmType           *type_timezone;
    CvmType           *type_timedelta;
    CvmType           *type_date;
    CvmType           *type_time;
    CvmType           *type_datetime;
    CvmType           *type_property;
    CvmType           *type_staticmethod;
    CvmType           *type_classmethod;
    CvmType           *type_union;
    CvmType           *type_generic_alias;
    CvmType           *type_template;
    CvmType           *type_interpolation;
    CvmType           *type_bound_method;
    CvmType           *type_cell;
    CvmType           *type_mappingproxy;
    CvmType           *type_dynamic_class_attr;

    /* Loaded module cache (sys, time, etc.) */
    CvmDict           *modules;
    uint32_t           next_dict_version;

    /* Exception hierarchy */
    CvmType           *type_base_exception;
    CvmType           *type_exception;
    CvmType           *type_base_excgroup;
    CvmType           *type_excgroup;
    CvmType           *type_lookup_error;
    CvmType           *type_index_error;
    CvmType           *type_key_error;
    CvmType           *type_arithmetic_error;
    CvmType           *type_zero_division_error;
    CvmType           *type_overflow_error;
    CvmType           *type_attribute_error;
    CvmType           *type_type_error;
    CvmType           *type_value_error;
    CvmType           *type_name_error;
    CvmType           *type_unbound_local_error;
    CvmType           *type_stop_iteration;
    CvmType           *type_runtime_error;
    CvmType           *type_recursion_error;
    CvmType           *type_not_implemented_error;
    CvmType           *type_assertion_error;
    CvmType           *type_os_error;
    CvmType           *type_generator_exit;
    CvmType           *type_traceback;
    CvmType           *type_frame;
    CvmType           *type_markup; /* markupsafe.Markup class when installed */
    CvmType           *type_code;
    CvmType           *type_import_error;
    CvmType           *type_module_not_found_error;
    CvmType           *type_syntax_error;
    CvmType           *type_system_exit;
    CvmType           *type_keyboard_interrupt;
    CvmType           *type_eof_error;
    CvmType           *type_memory_error;
    CvmType           *type_unicode_error;
    CvmType           *type_unicode_decode_error;
    CvmType           *type_unicode_encode_error;
    CvmType           *type_file_not_found_error;
    CvmType           *type_permission_error;
    CvmType           *type_timeout_error;
    CvmType           *type_stop_async_iteration;
    CvmType           *type_warning;
    CvmType           *type_deprecation_warning;
    CvmType           *type_user_warning;
    CvmType           *type_runtime_warning;
    CvmType           *type_future_warning;
    CvmType           *type_buffer_error;
    CvmType           *type_floating_point_error;
    CvmType           *type_reference_error;
    CvmType           *type_system_error;
    CvmType           *type_indentation_error;
    CvmType           *type_tab_error;
    CvmType           *type_unicode_translate_error;

    /* Pooled generator frame_buf freelist */
    CvmGenBufNode     *gen_buf_pool;
    uint32_t           gen_buf_pool_len;

    /* VM-side non-ASCII string codepoint checkpoint side-table (gated by CVM_FLAG_HAS_CP_INDEX) */
    CvmStrCpEntry     *str_cp_entries;
    uint32_t           str_cp_cap;
    uint32_t           str_cp_len;

    /* Growable deferred Go-handle release queue (drained by Go on boundary return). */
    uint64_t          *dead_go_handles;
    uint32_t           dead_go_len;
    uint32_t           dead_go_cap;

    /* VM-owned immortal object teardown registry (freed cleanly in cvm_vm_destroy). */
    CvmObjHeader     **immortals;
    uint32_t           immortals_len;
    uint32_t           immortals_cap;

    /* VM-wide open-addressing string intern table (capped at 32,768 entries). */
    CvmString        **intern_table;
    uint32_t           intern_cap;
    uint32_t           intern_len;

    /* Deferred generator finalization queue (refcount-0 suspended gens
     * pinned here until a dispatch-safe boundary runs their close()). */
    CvmGenerator      **fin_queue;
    uint32_t           fin_len;
    uint32_t           fin_cap;
    bool               fin_draining;

    /* Exception state */
    bool               destroying;      /* cvm_vm_destroy in progress: no generator finalization */
    bool               exc_pending;
    CvmValue           exc_val;         /* pending CvmException* (owned) or CVM_UNBOUND */
    CvmValue           active_exc;      /* currently handled exception for bare raise / __context__ */
    CvmExcStackEntry  *exc_stack;       /* saved active_exc stack for nested except blocks */
    uint32_t           exc_stack_len;
    uint32_t           exc_stack_cap;
    uint32_t           exc_top_fp;      /* owner_fp of top entry, 0 when empty */
    char               exc_type[64];
    char               exc_msg[256];

    CvmCallFrame       frames[CVM_MAX_FRAMES];
    CvmValue           stack[CVM_STACK_CAP];

    /* Native compilation state (x86_64 Linux only; inert elsewhere).
     * Appended last so every pre-existing field keeps its offset. */
    CvmJitHelpers      jit_helpers;
    CvmJitCtx          jit_ctx[CVM_MAX_FRAMES + 1];
    CvmJitArena       *jit_arenas;
    uint32_t           jit_depth;
    uint32_t           jit_invoke_depth;
    uint32_t           jit_no_enter;
    uint64_t           jit_saved_regs[64][6];
    uint32_t           jit_live_arenas;
    uint32_t           jit_enabled;
    uint32_t           jit_stats_enabled;
    uint32_t           jit_landed;
    uint32_t           jit_resume_valid;
    uint64_t           jit_emitted_bytes;
    uint64_t           jit_compiled_funcs;
    uint64_t           jit_compile_ns;
    uint64_t           jit_deopts;
    CvmValue           jit_resume_result;

    /* Native weakref support (appended last: hot field offsets unchanged). */
    CvmType           *type_weakref_ref;
    CvmType           *type_weakref_proxy;
    CvmWeakRef        *weakref_head;
    CvmValue           weakref_go_ref;
    CvmValue           weakref_go_proxy;
    CvmWeakRef       **weak_buckets;
    uint32_t           weak_bucket_count;
    uint32_t           weak_live;
    CvmWeakRef       **weak_pending;
    uint32_t           weak_pending_len;
    uint32_t           weak_pending_cap;
    bool               weakref_draining;

    /* Native threading.local type (appended last: hot field offsets unchanged). */
    CvmType           *type_thread_local;

    /* Active container repr stack (appended last: hot field offsets unchanged). */
    CvmValue          *repr_active;
    uint32_t           repr_active_len;
    uint32_t           repr_active_cap;

    /* PEP 810 lazy-import placeholder type (appended last: hot field offsets unchanged). */
    CvmType           *type_lazy_import;

    /* Native io subtype hierarchy fields (appended last: hot field offsets unchanged). */
    CvmType           *type_rawiobase;
    CvmType           *type_unsupported_operation;
    CvmType           *type_member_descriptor;

    /* Custom _codecs error-handler registry (appended last: hot field offsets unchanged). */
    CvmDict           *codec_error_handlers;
    CvmValue           codec_lookup_fallback;
    /* Borrowed root object.__class__ property descriptor (appended last). */
    CvmValue           object_class_descr;
    /* JIT method-PIC helper thunk (appended at strict tail: no pre-existing offset shifts). */
    CvmJitCallMethodPicFn jit_call_method_pic;
    /* Go bridge heap-string cache pins (appended at strict tail: no pre-existing offset shifts). */
    CvmValue str_bridge_pins[8];
    /* Inert sys.monitoring state (appended at strict tail: no pre-existing offset shifts). */
    CvmMonitoringState *monitoring_state;
    /* super type (appended at strict tail: no pre-existing offset shifts). */
    CvmType *type_super;
    /* Stable identity-hash side table (appended at strict tail: no offset shifts). */
    CvmIdHashEntry *id_hash_entries;
    uint32_t id_hash_cap;
    uint32_t id_hash_len;
    uint32_t id_hash_tombs;
    uint64_t id_hash_seq;
    /* Optional Go-hosted NFKC identifier normalizer (NULL in standalone C builds). */
    CvmGoNormIdentFn go_norm_ident;
    /* Optional lazy sys-extras initializer and module-file executor (appended at strict tail). */
    CvmGoSysExtrasFn go_sys_extras;
    CvmGoExecModuleFileFn go_exec_module_file;
    /* Native _typing module types and NoDefault singleton (appended at strict tail). */
    CvmType *type_typing_typevar;
    CvmType *type_typing_paramspec;
    CvmType *type_typing_paramspec_args;
    CvmType *type_typing_paramspec_kwargs;
    CvmType *type_typing_typevartuple;
    CvmType *type_typing_typealias;
    CvmType *type_typing_generic;
    CvmType *type_typing_nodefault;
    CvmValue typing_nodefault;
    uint8_t sys_extras_loaded;
    /* VM-scoped direct-mapped (type_version, name) MRO lookup cache (strict cold tail). */
    struct CvmMroCacheEntry *mro_cache;
    /* Reusable GC scratch arrays (strict cold tail; freed in cvm_vm_destroy). */
    CvmObjHeader **gc_scratch_objs;
    CvmObjHeader **gc_scratch_queue;
    uint32_t       gc_scratch_cap;
    /* Reusable container-export scratch for the flat CVM->Go bridge (strict
     * cold tail; grown on demand, freed in cvm_vm_destroy). */
    CvmArgDesc    *bridge_items;
    uint32_t       bridge_items_cap;
    /* GIL-serialized cooperative threading state (strict cold tail). */
    uint32_t              thread_waiters;      /* accessed with atomic builtins */
    uint32_t              active_thread_ident; /* 0 = main thread */
    CvmGoThreadYieldFn    go_thread_yield;
    CvmGoThreadSleepFn    go_thread_sleep;
    CvmGoThreadLockOpFn   go_thread_lock_op;
    CvmGoThreadSpawnFn    go_thread_spawn;
    CvmGoThreadJoinFn     go_thread_join;
    CvmGoThreadIsAliveFn  go_thread_is_alive;
    CvmGoThreadIdentFn    go_thread_ident;
    /* Direct CVM->C extension call side table (strict cold tail; freed in cvm_bridge_free_tables). */
    CvmProxyCCallEntry   *proxy_ccall_table;
    uint32_t              proxy_ccall_len;
    uint32_t              proxy_ccall_cap;
};

#define CVM_MRO_CACHE_SIZE 1024U
#define CVM_MRO_CACHE_KEY_MAX 32U
typedef struct CvmMroCacheEntry {
    uint64_t type_ver;
    uint64_t name_hash;
    CvmValue result;
    uint8_t  key_len;
    uint8_t  is_sstr;
    char     key[CVM_MRO_CACHE_KEY_MAX];
} CvmMroCacheEntry;

/* Value tag helpers */
static inline bool cvm_is_obj(CvmValue v)  { return (v & CVM_TAG_MASK) == CVM_TAG_OBJ; }
static inline bool cvm_is_smi(CvmValue v)  { return (v & CVM_TAG_MASK) == CVM_TAG_SMI; }
static inline bool cvm_is_imm(CvmValue v)  { return (v & CVM_TAG_MASK) == CVM_TAG_IMM; }
static inline bool cvm_is_sstr(CvmValue v) { return (v & CVM_TAG_MASK) == CVM_TAG_SSTR; }

static inline bool cvm_smi_fits(int64_t n) {
    return n >= CVM_SMI_MIN && n <= CVM_SMI_MAX;
}

/* CPython long_hash for a signed 64-bit integer, truncated to the 32-bit
 * table-hash width used by CVM containers. */
static inline uint32_t cvm_py_hash_i64_u32(int64_t n) {
    const uint64_t mod = (1ULL << 61) - 1ULL;
    bool neg = n < 0;
    uint64_t mag = neg ? ((uint64_t)(-(n + 1)) + 1ULL) : (uint64_t)n;
    uint64_t h = mag % mod;
    int64_t sh = (neg && h != 0) ? -(int64_t)h : (int64_t)h;
    if (sh == -1) sh = -2;
    return (uint32_t)(uint64_t)sh;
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
#if defined(__BYTE_ORDER__) && (__BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__)
    if (len > 0) {
        if (len > 7U) len = 7U;
        memcpy(&payload, s, len);
        payload <<= 8U;
    }
#else
    for (uint8_t i = 0; i < len && i < 7U; i++) {
        payload |= ((uint64_t)(uint8_t)s[i]) << (8U + 8U * i);
    }
#endif
    return payload | ((uint64_t)(len & 7U) << 3) | CVM_TAG_SSTR;
}

static inline uint8_t cvm_sstr_len(CvmValue v) {
    return (uint8_t)((v >> 3) & 7U);
}

static inline void cvm_sstr_bytes(CvmValue v, char out[8]) {
    uint8_t len = cvm_sstr_len(v);
#if defined(__BYTE_ORDER__) && (__BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__)
    uint64_t raw = v >> 8U;
    memcpy(out, &raw, 8U);
#else
    for (uint8_t i = 0; i < len && i < 7U; i++) {
        out[i] = (char)((v >> (8U + 8U * i)) & 0xFFU);
    }
#endif
    out[len] = '\0';
}

static inline uint32_t cvm_next_dict_version(CvmVM *vm) {
    uint32_t v = ++vm->next_dict_version;
    if (CVM_UNLIKELY(v == 0U)) {
        v = ++vm->next_dict_version;
    }
    return v;
}

/* Allocator & Refcounting API */
void cvm_slab_init(CvmSlabAlloc *a);
void cvm_slab_destroy(CvmSlabAlloc *a);
CVM_COLD_HELPER void *cvm_slab_refill_cls(CvmSlabAlloc *a, uint8_t cls);
CVM_COLD_HELPER void cvm_dealloc_slow(CvmVM *vm, CvmObjHeader *h);
void cvm_immortalize(CvmVM *vm, CvmObjHeader *h);
void cvm_immortalize_vm_singletons(CvmVM *vm);
void cvm_immortals_destroy(CvmVM *vm);
void cvm_immortals_release_refs(CvmVM *vm);
void cvm_immortals_free(CvmVM *vm);
CvmValue cvm_string_intern_take(CvmVM *vm, CvmValue s);
void cvm_intern_table_destroy(CvmVM *vm);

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
void     *cvm_slab_alloc_buf(CvmVM *vm, size_t bytes, uint8_t *out_cls);
void      cvm_slab_free_buf(CvmVM *vm, void *ptr, uint8_t cls);

CvmValue  cvm_int_from_i64(CvmVM *vm, int64_t n);
bool      cvm_val_as_i64(CvmValue v, int64_t *out);
bool      cvm_val_as_index_i64(CvmVM *vm, CvmValue v, int64_t *out);
CvmValue  cvm_float_new(CvmVM *vm, double d);
CvmValue  cvm_string_new(CvmVM *vm, const char *s, uint32_t len);
/* Caller guarantees every byte is ASCII; skips the ASCII scan. */
CvmValue  cvm_string_new_ascii(CvmVM *vm, const char *s, uint32_t len);
CvmValue  cvm_string_concat(CvmVM *vm, CvmValue a, CvmValue b);
/* Heap-string allocation with uninitialized data buffer (len must be > 6);
 * caller fills *out_data[0..len) then calls cvm_string_finalize. */
CvmValue  cvm_string_alloc_uninit(CvmVM *vm, uint32_t len, char **out_data);
void      cvm_string_finalize(CvmValue v);
void      cvm_str_cp_index_remove(CvmVM *vm, const CvmString *s);
void      cvm_str_cp_index_destroy(CvmVM *vm);

CvmTuple    *cvm_tuple_new(CvmVM *vm, uint32_t len);
CvmTuple    *cvm_tuple_new_items(CvmVM *vm, const CvmValue *items, uint32_t len);
/* Untrack a tuple once fully populated if every item is a non-GC leaf
 * (immediates or CvmFloat/CvmBigInt/CvmString/CvmBytes). Such a tuple can
 * never participate in a reference cycle, so the cycle collector may skip it. */
void         cvm_tuple_finalize_gc(CvmVM *vm, CvmTuple *t);
bool         cvm_value_is_gc_leaf(CvmValue v);
CvmList     *cvm_list_new(CvmVM *vm, uint32_t cap);
void         cvm_list_grow(CvmVM *vm, CvmList *lst, uint32_t min_cap);
void         cvm_list_clear(CvmVM *vm, CvmList *lst);
void         cvm_list_append(CvmVM *vm, CvmList *lst, CvmValue v);

/* PEP 412 Split-Table Dict & 32 B DictView API (cvm_dict.c) */
CvmDictKeys *cvm_dict_keys_new(CvmVM *vm, uint32_t min_size);
CvmDictKeys *cvm_dict_keys_new_split(CvmVM *vm, const CvmValue *keys, uint32_t n);
void         cvm_dict_keys_incref(CvmDictKeys *dk);
void         cvm_dict_keys_decref(CvmVM *vm, CvmDictKeys *dk);
CvmDict     *cvm_dict_new(CvmVM *vm, uint32_t cap);
CvmDict     *cvm_dict_new_split(CvmVM *vm, CvmDictKeys *keys, const CvmValue *vals);
void         cvm_dict_combine(CvmVM *vm, CvmDict *d);
bool         cvm_dict_get(CvmDict *d, CvmValue key, CvmValue *out_val);
bool         cvm_dict_get_str(CvmDict *d, CvmValue key, CvmValue *out_val);
bool         dict_key_unhashable(CvmValue key);
void         cvm_dict_set(CvmVM *vm, CvmDict *d, CvmValue key, CvmValue val);
void         cvm_dict_set_str(CvmVM *vm, CvmDict *d, CvmValue key, CvmValue val);
bool         cvm_dict_del(CvmVM *vm, CvmDict *d, CvmValue key);
void         cvm_dict_clear(CvmVM *vm, CvmDict *d);
CvmDict     *cvm_dict_copy(CvmVM *vm, CvmDict *d);
bool         cvm_dict_equal(CvmDict *a, CvmDict *b);
bool         cvm_dict_equal_vm(CvmVM *vm, CvmDict *a, CvmDict *b);
void         cvm_dict_dealloc(CvmVM *vm, CvmDict *d);
uint32_t     cvm_dict_nentries(const CvmDict *d);
bool         cvm_dict_entry_at_idx(const CvmDict *d, uint32_t idx, CvmValue *out_k, CvmValue *out_v);
bool         cvm_dict_update_val(CvmVM *vm, CvmDict *d, CvmValue other);
bool         cvm_dict_unpack_mapping(CvmVM *vm, CvmDict *d, CvmValue other);
CvmDictView *cvm_dict_view_new(CvmVM *vm, CvmDict *d, uint16_t kind);
void         cvm_dict_register_methods(CvmVM *vm);

enum : uint8_t {
    CVM_DICTVIEW_OP_OR  = 0,
    CVM_DICTVIEW_OP_AND = 1,
    CVM_DICTVIEW_OP_SUB = 2,
    CVM_DICTVIEW_OP_XOR = 3,
};
CvmValue     cvm_dictview_binop(CvmVM *vm, CvmValue a, CvmValue b, uint8_t op, bool *handled);
CvmValue     cvm_dictview_richcmp(CvmVM *vm, CvmValue a, CvmValue b, uint8_t cmp_op, bool *handled);
CvmValue     cvm_dictview_reversed(CvmVM *vm, CvmValue view);

/* CvmBigInt Arbitrary-Precision Arithmetic API (cvm_bigint.c) */
CvmValue     cvm_bigint_from_i64(CvmVM *vm, int64_t n);
CvmValue     cvm_bigint_from_u64(CvmVM *vm, uint64_t n, bool neg);
CvmValue     cvm_bigint_from_str(CvmVM *vm, const char *s, uint32_t len, int base);
CvmValue     cvm_bigint_to_str(CvmVM *vm, CvmValue v, int base);
bool         cvm_is_int_like(CvmValue v);
double       cvm_int_to_double(CvmValue v);
bool         cvm_bigint_to_i64(const CvmBigInt *bi, int64_t *out);
int          cvm_int_cmp(CvmValue a, CvmValue b);
uint32_t     cvm_bigint_hash(const CvmBigInt *bi);
CvmValue     cvm_int_add(CvmVM *vm, CvmValue a, CvmValue b);
CvmValue     cvm_int_sub(CvmVM *vm, CvmValue a, CvmValue b);
CvmValue     cvm_int_mul(CvmVM *vm, CvmValue a, CvmValue b);
CvmValue     cvm_int_floordiv(CvmVM *vm, CvmValue a, CvmValue b);
CvmValue     cvm_int_mod(CvmVM *vm, CvmValue a, CvmValue b);
bool         cvm_int_divmod(CvmVM *vm, CvmValue a, CvmValue b, CvmValue *out_q, CvmValue *out_r);
CvmValue     cvm_int_pow(CvmVM *vm, CvmValue base, CvmValue exp, CvmValue mod);
CvmValue     cvm_int_lshift(CvmVM *vm, CvmValue a, CvmValue b);
CvmValue     cvm_int_rshift(CvmVM *vm, CvmValue a, CvmValue b);
CvmValue     cvm_int_and(CvmVM *vm, CvmValue a, CvmValue b);
CvmValue     cvm_int_or(CvmVM *vm, CvmValue a, CvmValue b);
CvmValue     cvm_int_xor(CvmVM *vm, CvmValue a, CvmValue b);
CvmValue     cvm_int_invert(CvmVM *vm, CvmValue a);
CvmValue     cvm_int_neg(CvmVM *vm, CvmValue a);
CvmValue     cvm_int_abs(CvmVM *vm, CvmValue a);

/* String Methods & Formatting API (cvm_str.c) */
bool         cvm_str_view(CvmValue v, char tmp[8], const char **out_ptr, uint32_t *out_len);
bool         cvm_instance_is_iobase(CvmVM *vm, CvmValue v);
int          cvm_str_cmp(CvmValue a, CvmValue b);
CvmValue     cvm_str_repeat(CvmVM *vm, CvmValue s, int64_t n);
CvmValue     cvm_str_slice(CvmVM *vm, CvmValue s, CvmValue start, CvmValue stop, CvmValue step);
CvmValue     cvm_str_getitem(CvmVM *vm, CvmValue s, int64_t idx);
bool         cvm_str_contains(CvmValue haystack, CvmValue needle);
CvmValue     cvm_str_mod_format(CvmVM *vm, CvmValue fmt, CvmValue arg);
CvmValue     cvm_bytes_mod_format(CvmVM *vm, CvmValue fmt, CvmValue arg);
CvmValue     cvm_format_value(CvmVM *vm, CvmValue val, CvmValue spec, uint8_t conversion);
CvmValue     cvm_val_to_str(CvmVM *vm, CvmValue v);
CvmValue     cvm_val_to_repr(CvmVM *vm, CvmValue v);
void         cvm_str_register_methods(CvmVM *vm);

/* Sequence (list, tuple, slice) & Set/FrozenSet API (cvm_seq.c) */
CvmSlice    *cvm_slice_new(CvmVM *vm, CvmValue start, CvmValue stop, CvmValue step);
bool         cvm_normalize_slice(CvmVM *vm, CvmValue start_v, CvmValue stop_v, CvmValue step_v,
                                 int64_t length, int64_t *out_start, int64_t *out_stop,
                                 int64_t *out_step, int64_t *out_slicelen);
CVM_COLD_HELPER CvmValue cvm_add_slow(CvmVM *vm, CvmValue a, CvmValue b);
CVM_COLD_HELPER CvmValue cvm_pow_slow(CvmVM *vm, CvmValue a, CvmValue b);
CvmValue     cvm_list_concat(CvmVM *vm, CvmList *a, CvmList *b);
CvmValue     cvm_list_repeat(CvmVM *vm, CvmList *a, int64_t n);
CvmValue     cvm_list_slice(CvmVM *vm, CvmList *a, CvmValue start, CvmValue stop, CvmValue step);
bool         cvm_list_delitem(CvmVM *vm, CvmList *a, CvmValue key);
bool         cvm_list_extend_iter(CvmVM *vm, CvmList *lst, CvmValue iterable);
CvmValue     cvm_tuple_concat(CvmVM *vm, CvmTuple *a, CvmTuple *b);
CvmValue     cvm_tuple_repeat(CvmVM *vm, CvmTuple *a, int64_t n);
CvmValue     cvm_tuple_slice(CvmVM *vm, CvmTuple *a, CvmValue start, CvmValue stop, CvmValue step);
int          cvm_tuple_richcmp(CvmVM *vm, const CvmTuple *a, const CvmTuple *b, bool *err);
int          cvm_list_richcmp(CvmVM *vm, const CvmList *a, const CvmList *b, bool *err);
bool         cvm_seq_equal_identity_aware(CvmValue a, CvmValue b);
CvmDeque    *cvm_deque_new(CvmVM *vm, int64_t maxlen);
void         cvm_deque_dealloc(CvmVM *vm, CvmDeque *dq);
CvmValue     ctor_deque(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw);
CvmValue     builtin_deque_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw);
CvmStringIO *cvm_stringio_new(CvmVM *vm);
void         cvm_stringio_dealloc(CvmVM *vm, CvmStringIO *sio);
CvmValue     ctor_stringio(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw);
CvmValue     builtin_stringio_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw);
CvmBytesIO  *cvm_bytesio_new(CvmVM *vm);
void         cvm_bytesio_dealloc(CvmVM *vm, CvmBytesIO *bio);
CvmValue     ctor_bytesio(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw);
CvmValue     builtin_bytesio_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw);
void         cvm_io_register_methods(CvmVM *vm);
CvmValue     cvm_deque_iter(CvmVM *vm, CvmValue selfv, bool reversed);
int          cvm_native_backing_kind(CvmValue v);
CvmValue     cvm_deque_empty_instance(CvmVM *vm, int64_t maxlen);
void         cvm_deque_push_owned(CvmVM *vm, CvmValue inst, CvmValue item_owned);
bool         cvm_deque_snapshot_items(CvmVM *vm, CvmValue inst, CvmValue **out_items, uint32_t *out_n, int64_t *out_maxlen);
CvmValue     cvm_stringio_from_snapshot(CvmVM *vm, const uint8_t *buf, uint32_t len, int64_t charpos);
bool         cvm_stringio_snapshot(CvmVM *vm, CvmValue inst, uint8_t **out_buf, uint32_t *out_len, int64_t *out_charpos);
CvmValue     cvm_bytesio_from_snapshot(CvmVM *vm, const uint8_t *buf, uint32_t len, int64_t pos);
bool         cvm_bytesio_snapshot(CvmVM *vm, CvmValue inst, uint8_t **out_buf, uint32_t *out_len, int64_t *out_pos);
uint32_t     cvm_tuple_hash(const CvmTuple *t);
uint32_t     cvm_tuple_hash_vm(CvmVM *vm, const CvmTuple *t);
CvmSet      *cvm_set_new(CvmVM *vm, uint32_t cap, bool is_frozen);
bool         cvm_set_add(CvmVM *vm, CvmSet *s, CvmValue key);
bool         cvm_set_contains(const CvmSet *s, CvmValue key);
bool         cvm_set_discard(CvmVM *vm, CvmSet *s, CvmValue key);
void         cvm_set_clear(CvmVM *vm, CvmSet *s);
bool         cvm_set_equal(const CvmSet *a, const CvmSet *b);
bool         cvm_set_issubset(const CvmSet *a, const CvmSet *b);
uint32_t     cvm_frozenset_hash(CvmSet *s);
void         cvm_set_dealloc(CvmVM *vm, CvmSet *s);
void         cvm_seq_register_methods(CvmVM *vm);

/* Bytes, ByteArray & Zero-Copy MemoryView API (cvm_bytes.c) */
CvmBytes      *cvm_bytes_new(CvmVM *vm, const uint8_t *data, uint32_t len);
CvmByteArray  *cvm_bytearray_new(CvmVM *vm, const uint8_t *data, uint32_t len);
CvmMemoryView *cvm_memoryview_new(CvmVM *vm, CvmValue owner);
CvmMemoryView *cvm_memoryview_slice(CvmVM *vm, CvmMemoryView *mv, CvmValue start, CvmValue stop, CvmValue step);
CvmValue       cvm_bytes_concat(CvmVM *vm, const uint8_t *a, uint32_t alen, const uint8_t *b, uint32_t blen, bool as_ba);
CvmValue       cvm_bytes_repeat(CvmVM *vm, const uint8_t *a, uint32_t alen, int64_t n, bool as_ba);
CvmValue       cvm_bytes_slice(CvmVM *vm, const uint8_t *a, uint32_t alen, CvmValue start, CvmValue stop, CvmValue step, bool as_ba);
CvmValue       cvm_bytes_decode_val(CvmVM *vm, const uint8_t *data, uint32_t len, const char *encoding);
CvmValue       cvm_bytes_decode_val_errs(CvmVM *vm, const uint8_t *data, uint32_t len, const char *encoding, const char *errors);
bool           cvm_bytearray_delitem(CvmVM *vm, CvmByteArray *ba, CvmValue key);
void         cvm_codecs_install(CvmVM *vm, CvmValue module);
void         cvm_codecs_install_builtin_errs(CvmVM *vm);
bool           cvm_bytes_view(CvmValue v, const uint8_t **out_ptr, uint32_t *out_len);
bool           cvm_shared_buffer_info(CvmValue v, const uint8_t **out_ptr, int64_t *out_len,
                                      int64_t *out_stride, int *out_readonly,
                                      int64_t *out_avail, CvmValue *out_owner);
void           cvm_shared_buffer_release(CvmVM *vm, CvmValue owner);
uint32_t       cvm_bytes_hash(CvmBytes *b);
int            cvm_bytes_cmp(const uint8_t *a, uint32_t alen, const uint8_t *b, uint32_t blen);
void           cvm_bytes_dealloc(CvmVM *vm, CvmObjHeader *h);
void           cvm_bytes_register_methods(CvmVM *vm);

/* Coroutine & Async Generator API (cvm_async.c) */
CvmGenerator  *cvm_coro_new(CvmVM *vm, CvmFunc *fn, const CvmValue *bound_locals,
                            CvmValue *cells, uint16_t num_cells, bool is_async_gen);
CvmValue       cvm_coro_run_sync(CvmVM *vm, CvmGenerator *coro);
void           cvm_async_register_methods(CvmVM *vm);

/* Native Iterators, Builtins & Stdlib Modules API (cvm_builtins.c) */
CvmRange    *cvm_range_new(CvmVM *vm, int64_t start, int64_t stop, int64_t step);
int64_t      cvm_range_len(const CvmRange *r);
CvmValue     cvm_get_iter(CvmVM *vm, CvmValue obj);
CvmValue     cvm_iter_next(CvmVM *vm, CvmValue iter, bool *exhausted);
CvmValue     cvm_islice_new(CvmVM *vm, CvmValue iterable, int64_t start, int64_t stop, int64_t step);
void         cvm_itertools_install(CvmVM *vm, CvmValue module);
void         cvm_thread_install(CvmVM *vm, CvmValue module);
int64_t      cvm_val_len(CvmVM *vm, CvmValue obj);
bool         cvm_val_contains(CvmVM *vm, CvmValue container, CvmValue item, bool *err);
CvmValue     cvm_import_name(CvmVM *vm, CvmValue name);
CvmValue     cvm_importlib_import_module_fn(CvmVM *vm);
CvmValue     cvm_importlib_find_spec_fn(CvmVM *vm);
void         cvm_module_attach_loader_reader(CvmVM *vm, CvmValue loader);
CvmValue     cvm_oserror_format_str(CvmVM *vm, CvmValue self);
CvmValue     cvm_oserror_call(CvmVM *vm, CvmType *t, const CvmValue *args, uint32_t argc, CvmDict *kw);
bool         cvm_oserror_apply_args(CvmVM *vm, CvmValue self, const CvmValue *args, uint32_t argc, CvmDict *kw);
void         cvm_sys_install_encoding_fns(CvmVM *vm, CvmDict *sys_dict);
void         cvm_sys_install_displayhook(CvmVM *vm, CvmDict *sys_dict);
CvmValue     cvm_pathfinder_find_distributions_bound(CvmVM *vm, CvmValue name, CvmValue proxy);
CvmValue     cvm_import_from(CvmVM *vm, CvmValue mod, CvmValue sym);
CvmValue     cvm_import_name_ex(CvmVM *vm, CvmValue name, uint8_t level, bool return_leaf, CvmDict *globals);
bool         cvm_module_make_spec(CvmVM *vm, CvmModule *m);
CvmValue     cvm_import_from_ex(CvmVM *vm, CvmValue mod, CvmValue sym, CvmDict *globals);
bool         cvm_import_star_ex(CvmVM *vm, CvmValue mod, CvmDict *globals);
void         cvm_module_register_builtins(CvmVM *vm);
CvmValue     cvm_exec_with_globals(CvmVM *vm, CvmCodeObject *code, CvmDict *globals, CvmDict *locals_dict);
CvmValue     cvm_exec_with_globals_mapping(CvmVM *vm, CvmCodeObject *code, CvmDict *globals,
                                           CvmDict *locals_dict, CvmValue locals_mapping);
bool         cvm_val_is_lazy_import(CvmValue v);
CvmValue     cvm_lazy_import_new(CvmVM *vm, CvmValue module, CvmValue symbol, int32_t level,
                                 CvmValue package, bool return_leaf);
CVM_COLD_HELPER CvmValue cvm_resolve_lazy_import(CvmVM *vm, CvmValue lazy, CvmDict *owner,
                                                 CvmValue key);
void         cvm_builtins_init(CvmVM *vm);
void         cvm_builtins_destroy(CvmVM *vm);
void         cvm_monitoring_destroy(CvmVM *vm);

CvmFunc     *cvm_func_new(CvmVM *vm, CvmCodeObject *code, CvmDict *globals, CvmValue name);
CvmFunc     *cvm_func_new_ex(CvmVM *vm, CvmCodeObject *code, CvmDict *globals, CvmValue name,
                             CvmTuple *defaults, CvmDict *kwdefaults,
                             CvmTuple *closure, CvmTuple *direct_captures);
CvmCell     *cvm_cell_new(CvmVM *vm, CvmValue initial_val);
CvmMappingProxy *cvm_mappingproxy_new(CvmVM *vm, CvmValue mapping);
CvmWeakRef *cvm_weakref_new(CvmVM *vm, CvmValue referent, CvmValue callback, bool is_proxy, CvmType *sub_type);
void        cvm_weakrefs_fire_for(CvmVM *vm, const void *referent);
void        cvm_weakref_drain_pending(CvmVM *vm);
void        cvm_weakref_dealloc(CvmVM *vm, CvmWeakRef *wr);
CvmValue    cvm_weakref_call(CvmVM *vm, CvmWeakRef *wr, const CvmValue *args, uint32_t argc, CvmDict *kwargs);
bool        cvm_weakref_equal_vm(CvmVM *vm, CvmValue a, CvmValue b);
CvmValue    cvm_weakref_builtin(CvmVM *vm, int is_proxy, CvmValue fallback, CvmValue name);
CvmValue    cvm_gc_collect_builtin(CvmVM *vm, CvmValue name);
CvmValue    cvm_gc_get_referrers_builtin(CvmVM *vm, CvmValue name);
CvmValue     cvm_complex_new(CvmVM *vm, double re, double im);
CvmValue     cvm_type_mappingproxy_val(CvmVM *vm);
void         cvm_iter_register_methods(CvmVM *vm);

/* Shape & Instance API (cvm_shape.c) */
CvmShape    *cvm_shape_new_root(CvmVM *vm, CvmType *owner_type);
CvmShape    *cvm_shape_transition(CvmVM *vm, CvmShape *shape, CvmValue attr_name);
int32_t      cvm_shape_lookup(const CvmShape *shape, CvmValue attr_name);
void         cvm_shape_dealloc(CvmVM *vm, CvmShape *shape);
CvmInstance *cvm_instance_new(CvmVM *vm, CvmType *type);
CvmValue     cvm_instance_new_from_type(CvmVM *vm, CvmValue cls_val);
CvmValue     cvm_call_type_dunder(CvmVM *vm, CvmValue obj, CvmValue fn,
                                  const CvmValue *extra_args, uint32_t extra_argc);
CvmValue     cvm_make_interpolation_obj(CvmVM *vm, CvmValue value, CvmValue expr, CvmValue conv, CvmValue spec);
CvmValue     cvm_make_union2(CvmVM *vm, CvmValue x, CvmValue y);
CvmValue     cvm_make_generic_alias(CvmVM *vm, CvmValue origin, CvmValue item);
CvmValue     cvm_make_template_parts(CvmVM *vm, const CvmValue *items, uint32_t ninterps);
bool         cvm_instance_get_slot(const CvmInstance *inst, CvmValue attr_name, CvmValue *out_val, uint16_t *out_slot_idx);
bool         cvm_instance_set_slot(CvmVM *vm, CvmInstance *inst, CvmValue attr_name, CvmValue val,
                                   uint16_t *out_slot_idx, CvmShape **out_next_shape);
bool         cvm_instance_del_slot(CvmVM *vm, CvmInstance *inst, CvmValue attr_name);
bool         cvm_member_descr_get_slot(const CvmInstance *inst, const CvmMemberDescr *m,
                                       CvmValue *out_val, uint16_t *out_slot_idx);
bool         cvm_member_descr_set_slot(CvmVM *vm, CvmInstance *inst, const CvmMemberDescr *m,
                                       CvmValue val, uint16_t *out_slot_idx,
                                       CvmShape **out_next_shape);
bool         cvm_member_descr_del_slot(CvmVM *vm, CvmInstance *inst, const CvmMemberDescr *m);
CvmDict     *cvm_instance_get_dict(CvmVM *vm, CvmInstance *inst);
void         cvm_instance_dealloc(CvmVM *vm, CvmInstance *inst);

/* Type, Descriptor & Attribute Protocol API (cvm_type.c) */
void             cvm_types_init(CvmVM *vm);
void             cvm_types_destroy(CvmVM *vm);
CvmType         *cvm_val_type(CvmVM *vm, CvmValue v);
bool             cvm_type_is_subclass(const CvmType *sub, const CvmType *base);
bool             cvm_type_compute_mro(CvmVM *vm, CvmType *t);
void             cvm_type_modified(CvmVM *vm, CvmType *t);
void             cvm_type_unregister_from_bases(CvmType *t);
void             cvm_type_dealloc(CvmVM *vm, CvmType *t);
CvmType         *cvm_type_new(CvmVM *vm, CvmValue name, CvmTuple *bases, CvmDict *dict,
                              CvmType *metaclass, uint32_t tp_flags);
CvmValue         cvm_build_class(CvmVM *vm, CvmValue body_fn, CvmValue name,
                                 CvmValue bases_val, CvmValue kwds_val, CvmDict *globals);

CvmBuiltinFn    *cvm_builtin_fn_new(CvmVM *vm, CvmNativeFn fn, CvmValue name);
CvmMethodDescr  *cvm_method_descr_new(CvmVM *vm, CvmNativeFn fn, CvmValue name, CvmType *owner_type);
CvmBoundMethod  *cvm_bound_method_new(CvmVM *vm, CvmValue func, CvmValue self);
CvmProperty     *cvm_property_new(CvmVM *vm, CvmValue fget, CvmValue fset, CvmValue fdel, CvmValue doc);
CvmStaticMethod *cvm_staticmethod_new(CvmVM *vm, CvmValue callable);
CvmClassMethod  *cvm_classmethod_new(CvmVM *vm, CvmValue callable);
CvmSuper        *cvm_super_new(CvmVM *vm, CvmType *this_class, CvmValue obj, CvmType *obj_type);
CvmModule       *cvm_module_new(CvmVM *vm, CvmValue name);
CvmValue         cvm_module_alias_of(CvmVM *vm, CvmValue base_mod, const char *alias_name);
/* Native _json / _sre / _operator / _datetime extension modules. */
CvmValue         cvm_json_module_new(CvmVM *vm);
CvmValue         cvm_sre_module_new(CvmVM *vm);
CvmValue         cvm_operator_module_new(CvmVM *vm, const char *mod_name);
CvmValue         cvm_datetime_module_new(CvmVM *vm);
CvmValue         cvm_vm_compare(CvmVM *vm, CvmValue a, CvmValue b, uint8_t cmp_op);
CvmValue         cvm_vm_binop(CvmVM *vm, uint8_t opcode, CvmValue a, CvmValue b);
CvmValue         cvm_vm_unary(CvmVM *vm, uint8_t opcode, CvmValue a);
bool             cvm_vm_truthy(CvmVM *vm, CvmValue v);
CvmValue         cvm_vm_subscr_get(CvmVM *vm, CvmValue cont, CvmValue key);
bool             cvm_vm_subscr_set(CvmVM *vm, CvmValue cont, CvmValue key, CvmValue val);
bool             cvm_vm_subscr_del(CvmVM *vm, CvmValue cont, CvmValue key);
CvmValue         cvm_sre_pattern_getattr(CvmVM *vm, CvmSrePattern *p, CvmValue name);
CvmValue         cvm_sre_match_getattr(CvmVM *vm, CvmSreMatch *m, CvmValue name);
CvmValue         cvm_json_scanner_call(CvmVM *vm, CvmJsonScanner *sc, const CvmValue *args, uint32_t argc);
CvmValue         cvm_json_encoder_call(CvmVM *vm, CvmJsonEncoder *enc, const CvmValue *args, uint32_t argc);

CvmValue         cvm_type_lookup_mro(const CvmType *t, CvmValue name);
CvmValue         cvm_type_lookup_mro_vm(CvmVM *vm, const CvmType *t, CvmValue name);
void             cvm_mro_cache_destroy(CvmVM *vm);
CvmValue         cvm_getattr(CvmVM *vm, CvmValue obj, CvmValue name);
CvmValue         cvm_getattr_raw(CvmVM *vm, CvmValue obj, CvmValue name);
bool             cvm_setattr(CvmVM *vm, CvmValue obj, CvmValue name, CvmValue val);
bool             cvm_delattr(CvmVM *vm, CvmValue obj, CvmValue name);
bool             cvm_hasattr(CvmVM *vm, CvmValue obj, CvmValue name);
CvmValue         cvm_getattr_default(CvmVM *vm, CvmValue obj, CvmValue name, CvmValue defval);
CVM_PRESERVE_MOST CvmValue cvm_type_call(CvmVM *vm, CvmType *t, const CvmValue *args, uint32_t argc, CvmDict *kwargs);

/* Re-entrant VM call helpers (cvm_vm.c) */
CvmValue         cvm_call_value(CvmVM *vm, CvmValue callable, const CvmValue *args, uint32_t argc, CvmDict *kwargs);
CvmValue         cvm_call_func_sync(CvmVM *vm, CvmFunc *fn, const CvmValue *args, uint32_t argc, CvmDict *locals_dict);
CvmValue         cvm_call_func_sync_ns(CvmVM *vm, CvmFunc *fn, CvmDict *locals_dict, CvmValue locals_mapping);

uint32_t  cvm_val_hash(CvmValue v);
uint32_t  cvm_identity_hash(CvmVM *vm, CvmValue key);
void      cvm_id_hash_remove(CvmVM *vm, const CvmObjHeader *h);
void      cvm_id_hash_destroy(CvmVM *vm);
uint32_t  cvm_val_hash_vm(CvmVM *vm, CvmValue v);
bool      cvm_val_equal_vm(CvmVM *vm, CvmValue a, CvmValue b);
bool      cvm_val_equal(CvmValue a, CvmValue b);
#if defined(__clang__)
[[clang::preserve_most]]
#endif
bool      cvm_val_truthy(CvmValue v);
bool      cvm_val_truthy_full(CvmVM *vm, CvmValue v);
bool      cvm_uni_is_xid_start(uint32_t cp);
bool      cvm_uni_is_xid_continue(uint32_t cp);
bool      cvm_uni_is_word(uint32_t cp);

/* Cycle GC API */
void      cvm_gc_init(CvmVM *vm);
void      cvm_gc_track(CvmVM *vm, CvmObjHeader *h);
void      cvm_gc_untrack(CvmVM *vm, CvmObjHeader *h);
uint64_t  cvm_gc_collect(CvmVM *vm);
void      cvm_gc_force_collect_all(CvmVM *vm);
uint64_t  cvm_live_objects(const CvmVM *vm);
CvmValue cvm_gc_m_get_objects(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs);
void      cvm_debug_dump_live(CvmVM *vm);

/* CodeObject API */
CvmCodeObject *cvm_code_clone(CvmVM *vm, const CvmCodeObject *src);
CvmCodeObject *cvm_code_new(CvmVM *vm, const void *code, uint32_t code_len,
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
void cvm_code_set_metadata(CvmVM *vm, CvmCodeObject *co,
                           CvmValue filename, CvmValue qualname,
                           uint16_t posonly_argcount, uint16_t kwonly_argcount,
                           uint16_t pos_param_count,
                           uint16_t direct_capture_base, uint16_t direct_capture_count,
                           int16_t varargs_idx, int16_t varkw_idx,
                           uint32_t param_names_len, uint32_t cellvars_len,
                           uint32_t freevars_len, uint32_t cell_param_indices_len);
void cvm_code_set_param_name(CvmVM *vm, CvmCodeObject *co, uint32_t idx, CvmValue v);
void cvm_code_set_cellvar(CvmVM *vm, CvmCodeObject *co, uint32_t idx, CvmValue v);
void cvm_code_set_freevar(CvmVM *vm, CvmCodeObject *co, uint32_t idx, CvmValue v);
void cvm_code_set_cell_param_index(CvmCodeObject *co, uint32_t idx, int32_t param_idx);
void cvm_code_finalize_flags(CvmCodeObject *co);
void cvm_code_fuse_peephole(CvmCodeObject *co);
void cvm_code_dealloc(CvmVM *vm, CvmCodeObject *co);
CvmCodeObject *cvm_lower_code_flat(CvmVM *vm, const uint8_t *buf, size_t len);
/* Direct .fyc v14 deserializer: validates magic/version/source fields and
 * every length against the caller-supplied buffer, then decodes the full
 * code-object tree. Returns NULL (with no live-object delta and no partial
 * state retained) on any mismatch, truncation, or unsupported tag so the
 * caller can fall back to the Go loader or a fresh compile. Header source
 * size/mtime must match expected_size/expected_mtime exactly; when
 * hash_len is 32 the header hash must match expected_hash unless either
 * side is all-zero (mirroring vm.ValidateFyc). */
CvmCodeObject *cvm_load_fyc_bytes(CvmVM *vm, const uint8_t *buf, size_t len,
                                  const uint8_t *expected_hash, size_t hash_len,
                                  int64_t expected_mtime, int64_t expected_size);

/* Exception, Traceback & Tier A Fast Path API (cvm_exc.c) */
CvmException *cvm_exception_new(CvmVM *vm, CvmType *exc_type, CvmTuple *args);
CvmException *cvm_exception_from_cstr(CvmVM *vm, CvmType *exc_type, const char *msg);
CvmTraceback *cvm_traceback_new(CvmVM *vm, CvmValue tb_next, uint32_t lineno,
                                CvmValue funcname, CvmValue filename,
                                CvmValue code, uint32_t lasti,
                                CvmValue globals_v, CvmValue locals_v);
uint32_t      cvm_code_ip_to_lineno(const CvmCodeObject *co, uint32_t pc);
CvmType      *cvm_exc_type_by_name(CvmVM *vm, const char *name);
CvmType      *cvm_exc_type_lookup(CvmVM *vm, const char *name);
bool          cvm_exc_is_oserror(CvmVM *vm);
void          cvm_raise_exc(CvmVM *vm, CvmValue exc_obj);
void          cvm_raise_stop_iteration(CvmVM *vm, CvmValue stop_val);
bool          cvm_exc_matches(CvmVM *vm, CvmValue exc_val, CvmValue target);
void          cvm_exc_push_info(CvmVM *vm, CvmValue exc_val);
void          cvm_exc_pop_info(CvmVM *vm);
/* Zero-cost call entry: exc_stack entries carry the 1-based fp of the
 * frame that pushed them (see CvmExcStackEntry). Frame exit pops every
 * entry with owner_fp >= its own fp via cvm_exc_pop_owned (cold paths in
 * cvm_exc.c); the hot return path needs only vm->exc_top_fp >= vm->fp. */
void          cvm_exc_pop_owned(CvmVM *vm, uint32_t frame_no);
void          cvm_gen_exc_detach(CvmVM *vm, CvmGenerator *gen);
void          cvm_gen_exc_reattach(CvmVM *vm, CvmGenerator *gen, uint32_t frame_no);
void          cvm_exc_prepend_tb(CvmVM *vm, CvmValue exc_val, const CvmCodeObject *co, uint32_t pc,
                                 CvmValue globals_v, CvmValue locals_v);
/* Builds an f_locals snapshot dict from a frame's locals array using
 * co->varnames (only when varnames_len == nlocals); returns an owned
 * reference, or CVM_UNBOUND when no snapshot is safe. */
CvmValue      cvm_exc_tb_locals_snapshot(CvmVM *vm, const CvmCodeObject *co,
                                         const CvmValue *locals, uint16_t nlocals);
CvmValue      cvm_builtin_dir(CvmVM *vm, CvmValue obj);
CvmDict      *cvm_frame_locals_dict(CvmVM *vm);
CvmFrameObj  *cvm_frame_obj_new(CvmVM *vm, CvmValue code, CvmValue globals_v,
                                CvmValue locals_v, CvmValue back,
                                int64_t lineno, int64_t lasti);
void          cvm_markup_install_escape(CvmVM *vm, CvmDict *mod_dict);
void          cvm_marshal_install_file_io(CvmVM *vm, CvmDict *mod_dict);
CvmValue      cvm_exc_getattr(CvmVM *vm, CvmException *exc, CvmValue name);
CvmValue      cvm_exc_with_traceback(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw);
CvmValue      cvm_exc_add_note(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw);
CvmValue      cvm_excgroup_new(CvmVM *vm, CvmType *cls, CvmValue msg, const CvmValue *items, uint32_t n);
CvmValue      cvm_excgroup_tp_call(CvmVM *vm, CvmValue callable, const CvmValue *args, uint32_t argc, CvmDict *kwargs);
bool          cvm_excgroup_split(CvmVM *vm, CvmValue group, CvmValue cond, CvmValue *out_match, CvmValue *out_rest);
bool          cvm_excgroup_is_group(CvmVM *vm, CvmValue v);
bool          cvm_instance_exc_chain(CvmVM *vm, CvmValue obj, CvmValue active, bool is_cause);
void          cvm_excgroup_register_methods(CvmVM *vm);
CvmValue      cvm_tb_getattr(CvmVM *vm, CvmTraceback *tb, CvmValue name);
bool          cvm_tier_a_check_attr_miss(CvmVM *vm, CvmCodeObject *co, uint32_t pc,
                                         CvmDict *globals, int32_t *out_target_ip,
                                         int32_t *out_stack_depth);
void          cvm_exc_destroy(CvmVM *vm);

/* Generator Frame & Pool API (cvm_gen.c) */
CvmGenerator *cvm_gen_new(CvmVM *vm, CvmFunc *fn, const CvmValue *bound_locals,
                          CvmValue *cells, uint16_t num_cells);
bool          cvm_gen_take_return(CvmGenerator *gen, CvmValue *out);
CvmValue      cvm_gen_send(CvmVM *vm, CvmGenerator *gen, CvmValue send_val, bool *exhausted);
CvmValue      cvm_gen_throw(CvmVM *vm, CvmGenerator *gen, CvmValue exc_val, bool *exhausted);
bool          cvm_gen_close(CvmVM *vm, CvmGenerator *gen);
void          cvm_gen_finalize_drain(CvmVM *vm);
void          cvm_gen_dealloc(CvmVM *vm, CvmGenerator *gen);
void          cvm_gen_clear(CvmVM *vm, CvmGenerator *gen);
void          cvm_gen_release_frame_buf(CvmVM *vm, CvmGenerator *gen);
CvmValue     *cvm_gen_ensure_frame_buf(CvmVM *vm, CvmGenerator *gen, uint32_t needed);
void          cvm_gen_pool_destroy(CvmVM *vm);
void          cvm_gen_register_methods(CvmVM *vm);
CvmValue      cvm_gen_resume_dispatch(CvmVM *vm, CvmGenerator *gen, CvmValue send_val,
                                      bool is_throw, CvmValue throw_exc, bool *exhausted);
int           cvm_coro_step_stack(CvmVM *vm, CvmValue *stack, uint32_t *lenp, uint32_t cap,
                                  CvmValue send_val, int is_throw, CvmValue throw_exc,
                                  CvmValue *out, char *err_type, uint32_t err_type_cap,
                                  char *err_msg, uint32_t err_msg_cap);
CvmValue      cvm_asyncgen_step_new(CvmVM *vm, CvmGenerator *gen, CvmValue send_val,
                                    bool is_throw, CvmValue throw_exc, bool close_mode);
void          cvm_asyncgen_step_clear(CvmVM *vm, CvmAsyncGenStep *st);

/* Full Python argument binding helper (cvm_vm.c) */
CVM_COLD_HELPER bool cvm_bind_args(CvmVM *vm, CvmFunc *fn, const CvmValue *pos_args, uint32_t npos,
                                   CvmDict *kwargs, CvmValue *out_locals);

/* FFI, Go-Proxy Bridge & Exception API */
CvmValue cvm_go_proxy_new(CvmVM *vm, uint64_t handle_id, uint32_t proxy_flags);
void     cvm_push_dead_go_handle(CvmVM *vm, uint64_t handle_id);
uint32_t cvm_drain_dead_go_handles(CvmVM *vm, uint64_t *out, uint32_t cap);
void     cvm_set_exception(CvmVM *vm, const char *exc_type, const char *msg);
void     cvm_set_exception_val(CvmVM *vm, CvmValue exc_val, const char *exc_type, const char *msg);
void     cvm_clear_exception(CvmVM *vm);
void     cvm_vm_set_bridge_hooks(CvmVM *vm, CvmGoProxyOpFn proxy_op,
                                 CvmGoImportFn import_fn, CvmGoCompileFn compile_fn);
void     cvm_bridge_free_tables(CvmVM *vm);
uint32_t cvm_proxy_register_ccall(CvmVM *vm, const CvmProxyCCallEntry *entry);
void     cvm_proxy_set_ccall_idx(CvmValue proxy_val, uint32_t idx, uint8_t flags);
uint32_t cvm_proxy_get_ccall_idx(CvmValue proxy_val);
const CvmProxyCCallEntry *cvm_proxy_get_ccall_entry(CvmVM *vm, uint32_t idx);

/* Go-Proxy Protocol Forwarding API (cvm_bridge.c) */
CVM_COLD_HELPER CvmValue cvm_proxy_getattr(CvmVM *vm, CvmGoProxy *p, CvmValue name);
CVM_COLD_HELPER bool     cvm_proxy_setattr(CvmVM *vm, CvmGoProxy *p, CvmValue name, CvmValue val);
CVM_COLD_HELPER bool     cvm_proxy_delattr(CvmVM *vm, CvmGoProxy *p, CvmValue name);
CVM_COLD_HELPER CvmValue cvm_proxy_call(CvmVM *vm, CvmGoProxy *p, const CvmValue *args,
                                        uint32_t argc, CvmDict *kwargs);
CVM_COLD_HELPER CvmValue cvm_proxy_iter(CvmVM *vm, CvmGoProxy *p);
CVM_COLD_HELPER CvmValue cvm_proxy_iternext(CvmVM *vm, CvmGoProxy *p, bool *exhausted);
CVM_COLD_HELPER CvmValue cvm_proxy_getitem(CvmVM *vm, CvmGoProxy *p, CvmValue key);
CVM_COLD_HELPER bool     cvm_proxy_setitem(CvmVM *vm, CvmGoProxy *p, CvmValue key, CvmValue val);
CVM_COLD_HELPER bool     cvm_proxy_delitem(CvmVM *vm, CvmGoProxy *p, CvmValue key);
CVM_COLD_HELPER int64_t  cvm_proxy_len(CvmVM *vm, CvmGoProxy *p);
CVM_COLD_HELPER CvmValue cvm_proxy_memoryview(CvmVM *vm, CvmGoProxy *p);
__attribute__((noinline, cold)) CvmValue cvm_proxy_tobytes(CvmVM *vm, CvmGoProxy *p);
__attribute__((noinline, cold)) CvmValue cvm_try_import_error_call(CvmVM *vm, CvmType *t, const CvmValue *args, uint32_t argc, CvmDict *kwargs);
__attribute__((noinline, cold)) void cvm_apply_pep695_type_params(CvmVM *vm, CvmDict *ns, CvmDict *cls_dict);
__attribute__((noinline, cold)) void cvm_module_missing_name_msg(CvmVM *vm, const char *name, uint32_t len, const char *msg);
__attribute__((noinline, cold)) void cvm_module_import_halted_error(CvmVM *vm, const char *p, uint32_t l);
__attribute__((noinline, cold)) void cvm_module_missing_name(CvmVM *vm, const char *name, uint32_t len);
__attribute__((noinline, cold)) void cvm_module_missing_value(CvmVM *vm, CvmValue name, const char *msg);
__attribute__((noinline, cold)) void cvm_module_import_from_error(CvmVM *vm, CvmValue mod, CvmValue mod_name, CvmValue sym);
__attribute__((noinline, cold)) CvmValue cvm_import_error_new(CvmVM *vm, CvmType *cls, const CvmValue *args, uint32_t argc, CvmDict *kwargs);
__attribute__((noinline, cold)) void cvm_set_import_exception(CvmVM *vm, const char *exc_type, const char *msg, CvmValue name, CvmValue path);
__attribute__((noinline, cold)) CvmValue cvm_bytes_from_proxy(CvmVM *vm, CvmValue arg, bool as_ba);
__attribute__((noinline, cold)) void cvm_typing_init_types(CvmVM *vm);
__attribute__((noinline, cold)) CvmValue cvm_typevar_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw);
__attribute__((noinline, cold)) CvmValue cvm_builtin_typevar_ctor(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw);
__attribute__((noinline, cold)) void cvm_typing_register_builtins(CvmVM *vm);
CvmValue cvm_proxy_binop_try(CvmVM *vm, CvmValue a, CvmValue b, uint8_t op, const char *sym);
__attribute__((noinline, cold)) CvmValue cvm_matmul_proxy(CvmVM *vm, CvmValue a, CvmValue b);
CVM_COLD_HELPER CvmValue cvm_instance_binop(CvmVM *vm, CvmValue a, CvmValue b, const char *dunder, const char *rdunder);
CVM_COLD_HELPER CvmValue cvm_matmul_slow(CvmVM *vm, CvmValue a, CvmValue b);
CVM_COLD_HELPER bool     cvm_proxy_bool(CvmVM *vm, CvmGoProxy *p);
CVM_COLD_HELPER bool     cvm_proxy_callable(CvmVM *vm, CvmGoProxy *p);
CVM_COLD_HELPER CvmValue cvm_proxy_richcmp(CvmVM *vm, CvmValue a, CvmValue b,
                                           uint8_t cmp_op, bool a_is_proxy);
CVM_COLD_HELPER CvmValue cvm_proxy_richcmp_p(CvmVM *vm, CvmValue pval, CvmValue other,
                                             uint8_t cmp_op, bool proxy_is_a);
CVM_COLD_HELPER CvmValue cvm_proxy_repr(CvmVM *vm, CvmGoProxy *p);
CVM_COLD_HELPER CvmValue cvm_proxy_str(CvmVM *vm, CvmGoProxy *p);
CVM_COLD_HELPER bool     cvm_proxy_contains(CvmVM *vm, CvmGoProxy *p, CvmValue item, bool *err);
CVM_COLD_HELPER int      cvm_proxy_isinstance(CvmVM *vm, CvmValue obj, CvmValue cls);
CVM_COLD_HELPER CvmValue cvm_type_of_go_proxy(CvmVM *vm, CvmValue obj);
CVM_COLD_HELPER CvmValue cvm_typing_generic_getitem(CvmVM *vm, CvmValue cls, CvmValue key);
CVM_COLD_HELPER int      cvm_proxy_issubclass(CvmVM *vm, CvmValue cls, CvmValue target);
CVM_COLD_HELPER CvmValue cvm_proxy_new_instance(CvmVM *vm, CvmGoProxy *base);
CVM_COLD_HELPER int64_t cvm_proxy_hash(CvmVM *vm, CvmGoProxy *p);
CvmValue         cvm_proxy_base_of(CvmValue v);
CVM_COLD_HELPER CvmValue cvm_proxy_binary_op(CvmVM *vm, CvmValue a, CvmValue b,
                                             uint8_t bin_op, bool a_is_proxy);
CvmValue cvm_call_value_from_go(CvmVM *vm, CvmValue callable, const CvmValue *args,
                                uint32_t argc, CvmDict *kwargs);

/* Native _functools module API (cvm_functools.c) */
CvmValue cvm_functools_module_new(CvmVM *vm);
CvmValue cvm_partial_call(CvmVM *vm, CvmPartial *p, const CvmValue *args, uint32_t argc,
                          CvmDict *kwargs);
CvmValue cvm_lru_cache_call(CvmVM *vm, CvmLRUCache *c, const CvmValue *args, uint32_t argc,
                            CvmDict *kwargs);
void     cvm_lru_cache_detach_and_clear(CvmVM *vm, CvmLRUCache *c);

/* Native _ast module & literal parser API (cvm_ast.c) */
CvmValue cvm_ast_module_new(CvmVM *vm);
int      cvm_ast_try_parse_literal_eval(CvmVM *vm, const char *src, uint32_t len, CvmValue *out_expr);
CvmType *cvm_ast_get_type(CvmVM *vm, const char *name);
void     cvm_ast_destroy(CvmVM *vm);

/* Native _typing module (cvm_typing.c) */
CvmValue cvm_typing_module_new(CvmVM *vm);
void cvm_typing_register_builtins(CvmVM *vm);
void     cvm_typing_destroy(CvmVM *vm);

/* VM lifecycle */
void     cvm_vm_init(CvmVM *vm, uint64_t vm_id, CvmGoInvokeFn go_invoke);
void     cvm_vm_destroy(CvmVM *vm);

/* Native compilation hooks (defined in cvm_jit_x64.c on x86_64 Linux;
 * inert stubs on every other target). */
void     cvm_jit_vm_init(CvmVM *vm);
void     cvm_jit_vm_teardown(CvmVM *vm);
void    *cvm_jit_note_call(CvmVM *vm, CvmCodeObject *code);
CvmJitInvokeResult cvm_jit_invoke(CvmVM *vm, CvmFunc *fn, CvmValue *arg_base, uint32_t argc,
                                  CvmValue *ret_slot, bool callee_on_stack,
                                  const uint32_t *caller_ip, CvmValue *caller_locals,
                                  const CvmValue *caller_consts, CvmValue *out_result);
uint64_t cvm_jit_live_arenas(const CvmVM *vm);

#endif /* CVM_VAL_H */
