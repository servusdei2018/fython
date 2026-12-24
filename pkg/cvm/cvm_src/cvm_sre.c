//go:build cvm && cgo

/* Native C _sre extension: CPython SRE bytecode interpreter.
 * _sre.compile() receives the opcode program produced by re/_compiler.py
 * (pure Python, running in CVM) and executes it here with a recursive
 * backtracking engine. Pattern/Match/Scanner are C-native object kinds;
 * Lib/re runs on top with 0 CGO crossings. */

#include "../cvm_val.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

/* SRE opcodes (re/_constants.py order). */
enum {
    SRE_FAILURE = 0,
    SRE_SUCCESS = 1,
    SRE_ANY = 2,
    SRE_ANY_ALL = 3,
    SRE_ASSERT = 4,
    SRE_ASSERT_NOT = 5,
    SRE_AT = 6,
    SRE_BRANCH = 7,
    SRE_CATEGORY = 8,
    SRE_CHARSET = 9,
    SRE_BIGCHARSET = 10,
    SRE_GROUPREF = 11,
    SRE_GROUPREF_EXISTS = 12,
    SRE_IN = 13,
    SRE_INFO = 14,
    SRE_JUMP = 15,
    SRE_LITERAL = 16,
    SRE_MARK = 17,
    SRE_MAX_UNTIL = 18,
    SRE_MIN_UNTIL = 19,
    SRE_NOT_LITERAL = 20,
    SRE_NEGATE = 21,
    SRE_RANGE = 22,
    SRE_REPEAT = 23,
    SRE_REPEAT_ONE = 24,
    SRE_SUBPATTERN = 25,
    SRE_MIN_REPEAT_ONE = 26,
    SRE_ATOMIC_GROUP = 27,
    SRE_POSSESSIVE_REPEAT = 28,
    SRE_POSSESSIVE_REPEAT_ONE = 29,
    SRE_GROUPREF_IGNORE = 30,
    SRE_IN_IGNORE = 31,
    SRE_LITERAL_IGNORE = 32,
    SRE_NOT_LITERAL_IGNORE = 33,
    SRE_GROUPREF_LOC_IGNORE = 34,
    SRE_IN_LOC_IGNORE = 35,
    SRE_LITERAL_LOC_IGNORE = 36,
    SRE_NOT_LITERAL_LOC_IGNORE = 37,
    SRE_GROUPREF_UNI_IGNORE = 38,
    SRE_IN_UNI_IGNORE = 39,
    SRE_LITERAL_UNI_IGNORE = 40,
    SRE_NOT_LITERAL_UNI_IGNORE = 41,
    SRE_RANGE_UNI_IGNORE = 42,
};

/* AT codes */
enum {
    AT_BEGINNING = 0,
    AT_BEGINNING_LINE = 1,
    AT_BEGINNING_STRING = 2,
    AT_BOUNDARY = 3,
    AT_NON_BOUNDARY = 4,
    AT_END = 5,
    AT_END_LINE = 6,
    AT_END_STRING = 7,
    AT_LOC_BOUNDARY = 8,
    AT_LOC_NON_BOUNDARY = 9,
    AT_UNI_BOUNDARY = 10,
    AT_UNI_NON_BOUNDARY = 11,
};

/* CATEGORY codes */
enum {
    CAT_DIGIT = 0,
    CAT_NOT_DIGIT = 1,
    CAT_SPACE = 2,
    CAT_NOT_SPACE = 3,
    CAT_WORD = 4,
    CAT_NOT_WORD = 5,
    CAT_LINEBREAK = 6,
    CAT_NOT_LINEBREAK = 7,
    CAT_LOC_WORD = 8,
    CAT_LOC_NOT_WORD = 9,
    CAT_UNI_DIGIT = 10,
    CAT_UNI_NOT_DIGIT = 11,
    CAT_UNI_SPACE = 12,
    CAT_UNI_NOT_SPACE = 13,
    CAT_UNI_WORD = 14,
    CAT_UNI_NOT_WORD = 15,
    CAT_UNI_LINEBREAK = 16,
    CAT_UNI_NOT_LINEBREAK = 17,
};

/* ---------------- Unicode helpers ---------------- */

static uint32_t sre_ascii_lower(uint32_t cp) {
    if (cp >= 'A' && cp <= 'Z') return cp + 32;
    return cp;
}

static uint32_t sre_uni_lower(uint32_t cp) {
    if (cp >= 'A' && cp <= 'Z') return cp + 32;
    if (cp >= 0xC0 && cp <= 0xDE && cp != 0xD7) return cp + 32;
    if (cp >= 0x391 && cp <= 0x3A1) return cp + 32;
    if (cp >= 0x3A3 && cp <= 0x3AB) return cp + 32;
    if (cp >= 0x410 && cp <= 0x42F) return cp + 32;
    if (cp == 0x212A) return 'k';       /* Kelvin sign */
    if (cp == 0x212B) return 0xE5;      /* Angstrom sign */
    if (cp >= 0xFF21 && cp <= 0xFF3A) return cp + 32;
    return cp;
}

static uint32_t sre_uni_upper(uint32_t cp) {
    if (cp >= 'a' && cp <= 'z') return cp - 32;
    if (cp >= 0xE0 && cp <= 0xFE && cp != 0xF7) return cp - 32;
    if (cp >= 0x3B1 && cp <= 0x3C1) return cp - 32;
    if (cp >= 0x3C3 && cp <= 0x3CB) return cp - 32;
    if (cp >= 0x430 && cp <= 0x44F) return cp - 32;
    if (cp == 0xB5) return 0x39C;
    if (cp >= 0xFF41 && cp <= 0xFF5A) return cp - 32;
    return cp;
}

/* ASCII bit tests for cp < 128 (unicode semantics coincide there:
 * word = [A-Za-z0-9_], digit = [0-9], uni space adds 0x1c..0x1f).
 * Non-ASCII codepoints always take the full unicode tables below. */
static inline bool sre_ascii_bit(const uint64_t lo, const uint64_t hi, uint32_t cp) {
    return cp < 64 ? ((lo >> cp) & 1U) != 0 : ((hi >> (cp - 64U)) & 1U) != 0;
}

static bool sre_uni_is_digit(uint32_t cp) {
    if (cp < 128U) return sre_ascii_bit(0x3FF000000000000ULL, 0ULL, cp);
    if (cp >= '0' && cp <= '9') return true;
    if (cp >= 0xFF10 && cp <= 0xFF19) return true;
    if (cp >= 0x660 && cp <= 0x669) return true;
    if (cp >= 0x6F0 && cp <= 0x6F9) return true;
    if (cp >= 0x7C0 && cp <= 0x7C9) return true;
    if (cp >= 0x966 && cp <= 0x96F) return true;
    if (cp >= 0x9E6 && cp <= 0x9EF) return true;
    if (cp >= 0xA66 && cp <= 0xA6F) return true;
    if (cp >= 0xAE6 && cp <= 0xAEF) return true;
    if (cp >= 0xB66 && cp <= 0xB6F) return true;
    if (cp >= 0xBE6 && cp <= 0xBEF) return true;
    if (cp >= 0xC66 && cp <= 0xC6F) return true;
    if (cp >= 0xCE6 && cp <= 0xCEF) return true;
    if (cp >= 0xD66 && cp <= 0xD6F) return true;
    if (cp >= 0xDE6 && cp <= 0xDEF) return true;
    if (cp >= 0xE50 && cp <= 0xE59) return true;
    if (cp >= 0xED0 && cp <= 0xED9) return true;
    if (cp >= 0xF20 && cp <= 0xF29) return true;
    if (cp >= 0x1040 && cp <= 0x1049) return true;
    if (cp >= 0x1090 && cp <= 0x1099) return true;
    if (cp >= 0x17E0 && cp <= 0x17E9) return true;
    if (cp >= 0x1810 && cp <= 0x1819) return true;
    if (cp >= 0x1946 && cp <= 0x194F) return true;
    if (cp >= 0x19D0 && cp <= 0x19D9) return true;
    if (cp >= 0x1A80 && cp <= 0x1A99) return cp <= 0x1A89 || cp >= 0x1A90;
    if (cp >= 0x1B50 && cp <= 0x1B59) return true;
    if (cp >= 0x1BB0 && cp <= 0x1BB9) return true;
    if (cp >= 0x1C40 && cp <= 0x1C59) return cp <= 0x1C49 || cp >= 0x1C50;
    if (cp >= 0xA620 && cp <= 0xA629) return true;
    if (cp >= 0xA8D0 && cp <= 0xA8D9) return true;
    if (cp >= 0xA900 && cp <= 0xA909) return true;
    if (cp >= 0xA9D0 && cp <= 0xA9D9) return true;
    if (cp >= 0xA9F0 && cp <= 0xA9F9) return true;
    if (cp >= 0xAA50 && cp <= 0xAA59) return true;
    if (cp >= 0xABF0 && cp <= 0xABF9) return true;
    if (cp >= 0x1D7CE && cp <= 0x1D7FF) return true;
    return false;
}

static bool sre_uni_is_space(uint32_t cp) {
    if (cp < 128U) return sre_ascii_bit(0x1F0003E00ULL, 0ULL, cp);
    if (cp == ' ' || cp == '\t' || cp == '\n' || cp == '\r' || cp == '\f' || cp == '\v') return true;
    if (cp >= 0x1C && cp <= 0x1F) return true;
    if (cp == 0x85 || cp == 0xA0 || cp == 0x1680) return true;
    if (cp >= 0x2000 && cp <= 0x200A) return true;
    if (cp == 0x2028 || cp == 0x2029 || cp == 0x202F || cp == 0x205F || cp == 0x3000) return true;
    return false;
}

static bool sre_uni_is_word(uint32_t cp) {
    if (cp < 128U) return sre_ascii_bit(0x3FF000000000000ULL, 0x7FFFFFE87FFFFFEULL, cp);
    return cvm_uni_is_word(cp);
}

static bool sre_ascii_is_word(uint32_t cp) {
    return (cp >= 'A' && cp <= 'Z') || (cp >= 'a' && cp <= 'z') ||
           (cp >= '0' && cp <= '9') || cp == '_';
}

static bool sre_match_category(uint32_t cp, uint32_t cat) {
    switch (cat) {
    case CAT_DIGIT: return cp >= '0' && cp <= '9';
    case CAT_NOT_DIGIT: return !(cp >= '0' && cp <= '9');
    case CAT_SPACE: return cp == ' ' || cp == '\t' || cp == '\n' || cp == '\r' || cp == '\f' || cp == '\v';
    case CAT_NOT_SPACE: return !(cp == ' ' || cp == '\t' || cp == '\n' || cp == '\r' || cp == '\f' || cp == '\v');
    case CAT_WORD:
    case CAT_LOC_WORD: return sre_ascii_is_word(cp);
    case CAT_NOT_WORD:
    case CAT_LOC_NOT_WORD: return !sre_ascii_is_word(cp);
    case CAT_LINEBREAK: return cp == '\n';
    case CAT_NOT_LINEBREAK: return cp != '\n';
    case CAT_UNI_DIGIT: return sre_uni_is_digit(cp);
    case CAT_UNI_NOT_DIGIT: return !sre_uni_is_digit(cp);
    case CAT_UNI_SPACE: return sre_uni_is_space(cp);
    case CAT_UNI_NOT_SPACE: return !sre_uni_is_space(cp);
    case CAT_UNI_WORD: return sre_uni_is_word(cp);
    case CAT_UNI_NOT_WORD: return !sre_uni_is_word(cp);
    case CAT_UNI_LINEBREAK: return cp == '\n';
    case CAT_UNI_NOT_LINEBREAK: return cp != '\n';
    default: return false;
    }
}

/* ---------------- subject text ---------------- */

typedef struct {
    const char *bytes;
    uint32_t nbytes;
    uint32_t ncps;
    const uint32_t *cps; /* decoded codepoints when !ascii and !is_bytes */
    int is_ascii;
    int is_bytes;
    uint32_t *owned_cps;
} SreText;

static uint32_t sre_utf8_decode(const char *s, uint32_t len, uint32_t *adv) {
    if (len == 0) { *adv = 0; return 0; }
    uint8_t c = (uint8_t)s[0];
    if (c < 0x80) { *adv = 1; return c; }
    if ((c & 0xE0) == 0xC0 && len >= 2) {
        *adv = 2;
        return ((uint32_t)(c & 0x1F) << 6) | (uint32_t)((uint8_t)s[1] & 0x3F);
    }
    if ((c & 0xF0) == 0xE0 && len >= 3) {
        *adv = 3;
        return ((uint32_t)(c & 0x0F) << 12) | ((uint32_t)((uint8_t)s[1] & 0x3F) << 6) |
               (uint32_t)((uint8_t)s[2] & 0x3F);
    }
    if ((c & 0xF8) == 0xF0 && len >= 4) {
        *adv = 4;
        return ((uint32_t)(c & 0x07) << 18) | ((uint32_t)((uint8_t)s[1] & 0x3F) << 12) |
               ((uint32_t)((uint8_t)s[2] & 0x3F) << 6) | (uint32_t)((uint8_t)s[3] & 0x3F);
    }
    *adv = 1;
    return c;
}

/* Extract subject bytes. tmp must hold 7 bytes. Returns false if not str/bytes. */
static bool sre_subject_view(CvmValue v, char tmp[8], const char **out, uint32_t *out_len,
                             int *out_ascii, int *out_is_bytes) {
    *out_is_bytes = 0;
    *out_ascii = 1;
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_BYTES) {
        const CvmBytes *b = (const CvmBytes *)cvm_as_obj(v);
        *out = (const char *)b->data;
        *out_len = b->len;
        *out_is_bytes = 1;
        return true;
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_BYTEARRAY) {
        const CvmByteArray *b = (const CvmByteArray *)cvm_as_obj(v);
        *out = (const char *)b->data;
        *out_len = b->len;
        *out_is_bytes = 1;
        return true;
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_MEMORYVIEW) {
        const CvmMemoryView *mv = (const CvmMemoryView *)cvm_as_obj(v);
        if (mv->released) return false;
        int64_t itemsize = (int64_t)(mv->hdr.aux & 0xFFU);
        if (itemsize == 0) itemsize = 1;
        if (mv->stride != 1 && mv->stride != itemsize) return false;
        int64_t total = mv->len * (mv->stride == 1 ? 1 : itemsize);
        if (total < 0 || total > 0x7FFFFFFFLL) return false;
        *out = (const char *)mv->ptr;
        *out_len = (uint32_t)total;
        *out_is_bytes = 1;
        return true;
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
        const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(v);
        if (inst->base_val != CVM_UNBOUND) {
            return sre_subject_view(inst->base_val, tmp, out, out_len, out_ascii, out_is_bytes);
        }
        return false;
    }
    if (cvm_is_sstr(v)) {
        cvm_sstr_bytes(v, tmp);
        *out = tmp;
        *out_len = cvm_sstr_len(v);
        return true;
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_STRING) {
        const CvmString *ps = (const CvmString *)cvm_as_obj(v);
        *out = ps->data;
        *out_len = ps->len;
        *out_ascii = ps->ascii ? 1 : 0;
        return true;
    }
    return false;
}

static void sre_text_init(SreText *t, const char *bytes, uint32_t nbytes, int is_ascii, int is_bytes) {
    t->bytes = bytes;
    t->nbytes = nbytes;
    t->is_ascii = is_ascii;
    t->is_bytes = is_bytes;
    t->cps = NULL;
    t->owned_cps = NULL;
    if (is_bytes || is_ascii) {
        t->ncps = nbytes;
        return;
    }
    uint32_t cap = 64, n = 0;
    uint32_t *cps = (uint32_t *)malloc(cap * sizeof(uint32_t));
    if (!cps) abort();
    uint32_t i = 0;
    while (i < nbytes) {
        uint32_t adv = 0;
        uint32_t cp = sre_utf8_decode(bytes + i, nbytes - i, &adv);
        if (n == cap) {
            cap *= 2;
            uint32_t *nd = (uint32_t *)realloc(cps, cap * sizeof(uint32_t));
            if (!nd) abort();
            cps = nd;
        }
        cps[n++] = cp;
        i += adv;
    }
    t->cps = cps;
    t->owned_cps = cps;
    t->ncps = n;
}

static void sre_text_free(SreText *t) {
    free(t->owned_cps);
    t->owned_cps = NULL;
    t->cps = NULL;
}

static inline uint32_t sre_text_at(const SreText *t, uint32_t i) {
    if (t->cps != NULL) return t->cps[i];
    return (uint8_t)t->bytes[i];
}

static uint32_t sre_text_byte_at_cp(const SreText *t, uint32_t cp) {
    if (t->is_ascii || t->is_bytes) return cp;
    uint32_t bi = 0;
    uint32_t c = 0;
    while (c < cp && bi < t->nbytes) {
        uint32_t adv = 0;
        (void)sre_utf8_decode(t->bytes + bi, t->nbytes - bi, &adv);
        bi += adv;
        c++;
    }
    return bi;
}

/* ---------------- charset evaluation ---------------- */

/* ignore_mode: 0 = exact, 1 = ascii-ignore (try lowered), 2 = unicode-ignore */
static bool sre_bigcharset_test(const uint32_t *data, uint32_t cp) {
    if (cp >= 0x10000) return false;
    uint32_t nblocks = data[0];
    (void)nblocks;
    uint32_t chunk_idx = cp >> 8;
    uint32_t word = data[1 + (chunk_idx >> 2)];
    uint32_t block = (word >> ((chunk_idx & 3) * 8)) & 0xFF;
    const uint32_t *bm = data + 1 + 64 + block * 8;
    uint32_t bit = cp & 0xFF;
    return ((bm[bit >> 5] >> (bit & 31)) & 1) != 0;
}

static bool sre_charset_test_one(const uint32_t *set, uint32_t cp) {
    bool negate = false;
    const uint32_t *ip = set;
    if (*ip == SRE_NEGATE) {
        negate = true;
        ip++;
    }
    bool found = false;
    for (;;) {
        uint32_t op = *ip++;
        if (op == SRE_FAILURE) break;
        if (op == SRE_LITERAL) {
            uint32_t lit = *ip++;
            if (cp == lit) { found = true; break; }
        } else if (op == SRE_RANGE || op == SRE_RANGE_UNI_IGNORE) {
            uint32_t lo = *ip++;
            uint32_t hi = *ip++;
            if (cp >= lo && cp <= hi) { found = true; break; }
        } else if (op == SRE_CATEGORY) {
            uint32_t cat = *ip++;
            if (sre_match_category(cp, cat)) { found = true; break; }
        } else if (op == SRE_CHARSET) {
            if (cp < 256 && ((ip[cp >> 5] >> (cp & 31)) & 1)) { found = true; break; }
            ip += 8;
        } else if (op == SRE_BIGCHARSET) {
            uint32_t nblocks = ip[0];
            if (sre_bigcharset_test(ip, cp)) { found = true; break; }
            ip += 1 + 64 + (size_t)nblocks * 8;
        } else {
            /* Unknown charset op: cannot evaluate further. */
            break;
        }
    }
    return negate ? !found : found;
}

static bool sre_charset_match(const uint32_t *set, uint32_t cp, int ignore_mode) {
    if (sre_charset_test_one(set, cp)) return true;
    if (ignore_mode == 1) {
        uint32_t lo = sre_ascii_lower(cp);
        if (lo != cp && sre_charset_test_one(set, lo)) return true;
    } else if (ignore_mode == 2) {
        uint32_t lo = sre_uni_lower(cp);
        if (lo != cp && sre_charset_test_one(set, lo)) return true;
        uint32_t up = sre_uni_upper(cp);
        if (up != cp && up != lo && sre_charset_test_one(set, up)) return true;
    }
    return false;
}

/* ---------------- exec engine ---------------- */

typedef struct {
    CvmVM *vm;
    CvmSrePattern *pat;
    SreText text;
    int32_t *marks; /* 2*(ngroups+1) */
    uint32_t mark_words;
    int32_t lastindex;
    int32_t endpos; /* cp index limit */
    int32_t require_end; /* -1: any end; else a top-level match must end here */
    uint64_t steps;
    int hard_fail;
} SreCtx;

static int sre_exec(SreCtx *c, const uint32_t *ip, const uint32_t *stop, int32_t sp, int32_t *out_sp);

static inline uint32_t sre_cp_at(SreCtx *c, int32_t sp) {
    return sre_text_at(&c->text, (uint32_t)sp);
}

static bool sre_at_check(SreCtx *c, int32_t sp, uint32_t atc) {
    SreText *t = &c->text;
    switch (atc) {
    case AT_BEGINNING:
    case AT_BEGINNING_STRING:
        return sp == 0;
    case AT_BEGINNING_LINE:
        return sp == 0 || sre_text_at(t, (uint32_t)sp - 1) == '\n';
    case AT_BOUNDARY:
    case AT_LOC_BOUNDARY: {
        bool lw = sp > 0 && sre_ascii_is_word(sre_text_at(t, (uint32_t)sp - 1));
        bool rw = sp < (int32_t)t->ncps && sre_ascii_is_word(sre_text_at(t, (uint32_t)sp));
        return lw != rw;
    }
    case AT_UNI_BOUNDARY: {
        bool lw = sp > 0 && sre_uni_is_word(sre_text_at(t, (uint32_t)sp - 1));
        bool rw = sp < (int32_t)t->ncps && sre_uni_is_word(sre_text_at(t, (uint32_t)sp));
        return lw != rw;
    }
    case AT_NON_BOUNDARY:
    case AT_LOC_NON_BOUNDARY: {
        bool lw = sp > 0 && sre_ascii_is_word(sre_text_at(t, (uint32_t)sp - 1));
        bool rw = sp < (int32_t)t->ncps && sre_ascii_is_word(sre_text_at(t, (uint32_t)sp));
        return lw == rw;
    }
    case AT_UNI_NON_BOUNDARY: {
        bool lw = sp > 0 && sre_uni_is_word(sre_text_at(t, (uint32_t)sp - 1));
        bool rw = sp < (int32_t)t->ncps && sre_uni_is_word(sre_text_at(t, (uint32_t)sp));
        return lw == rw;
    }
    case AT_END:
        if (sp == c->endpos) return true;
        return sp == c->endpos - 1 && sp >= 0 && sp < (int32_t)t->ncps &&
               sre_text_at(t, (uint32_t)sp) == '\n';
    case AT_END_LINE:
        return sp == c->endpos ||
               (sp < (int32_t)t->ncps && sre_text_at(t, (uint32_t)sp) == '\n');
    case AT_END_STRING:
        return sp == c->endpos;
    default:
        return false;
    }
}

#define SRE_SNAP_INLINE_WORDS 16U
#define SRE_REPEAT_STACK_SNAPS 8U

static __attribute__((noinline)) void sre_copy_marks_large(int32_t *dst, const int32_t *src,
                                                           uint32_t words) {
    memcpy(dst, src, (size_t)words * sizeof(int32_t));
}

/* Copy up to SRE_SNAP_INLINE_WORDS mark slots without a libc call. */
static inline void sre_copy_marks_small(int32_t *dst, const int32_t *src, uint32_t words) {
    if (words == SRE_SNAP_INLINE_WORDS) {
        memcpy(dst, src, SRE_SNAP_INLINE_WORDS * sizeof(int32_t));
        return;
    }
    uint32_t off = 0;
    if (words >= 8) {
        memcpy(dst, src, 8 * sizeof(int32_t));
        off = 8;
    }
    if (words - off >= 4) {
        memcpy(dst + off, src + off, 4 * sizeof(int32_t));
        off += 4;
    }
    if (words - off >= 2) {
        memcpy(dst + off, src + off, 2 * sizeof(int32_t));
        off += 2;
    }
    if (words > off) {
        dst[off] = src[off];
    }
}

typedef struct {
    int32_t sp;
    int32_t lastindex;
    int32_t *heap_marks; /* NULL when mark_words <= SRE_SNAP_INLINE_WORDS */
    int32_t inline_marks[SRE_SNAP_INLINE_WORDS];
} SreSnap;

static inline SreSnap sre_snap_save(SreCtx *c, int32_t sp) {
    SreSnap s;
    s.sp = sp;
    s.lastindex = c->lastindex;
    if (CVM_LIKELY(c->mark_words <= SRE_SNAP_INLINE_WORDS)) {
        s.heap_marks = NULL;
        sre_copy_marks_small(s.inline_marks, c->marks, c->mark_words);
    } else {
        s.heap_marks = (int32_t *)malloc(c->mark_words * sizeof(int32_t));
        if (!s.heap_marks) abort();
        sre_copy_marks_large(s.heap_marks, c->marks, c->mark_words);
    }
    return s;
}

static inline void sre_snap_restore(SreCtx *c, const SreSnap *s) {
    if (CVM_LIKELY(s->heap_marks == NULL)) {
        sre_copy_marks_small(c->marks, s->inline_marks, c->mark_words);
    } else {
        sre_copy_marks_large(c->marks, s->heap_marks, c->mark_words);
    }
    c->lastindex = s->lastindex;
}

static inline void sre_snap_free(SreSnap *s) {
    if (CVM_UNLIKELY(s->heap_marks != NULL)) {
        free(s->heap_marks);
        s->heap_marks = NULL;
    }
}

static __attribute__((noinline)) SreSnap *sre_repeat_snaps_grow(SreSnap *snaps, bool *on_heap,
                                                                size_t *cap, size_t n) {
    size_t new_cap = *cap * 2U;
    if (*on_heap) {
        SreSnap *grown = (SreSnap *)realloc(snaps, new_cap * sizeof(SreSnap));
        if (!grown) abort();
        *cap = new_cap;
        return grown;
    }
    SreSnap *grown = (SreSnap *)malloc(new_cap * sizeof(SreSnap));
    if (!grown) abort();
    memcpy(grown, snaps, n * sizeof(SreSnap));
    *on_heap = true;
    *cap = new_cap;
    return grown;
}

/* REPEAT_ONE family: body is a unit segment ending at a SUCCESS op.
 * seg_end points just past that SUCCESS (start of following code). */
static int sre_exec_repeat_one(SreCtx *c, const uint32_t *body, const uint32_t *seg_success,
                               const uint32_t *rest, int32_t sp, uint32_t mn, uint32_t mx,
                               int mode, const uint32_t *stop, int32_t *out_sp) {
    /* mode: 0 greedy, 1 lazy, 2 possessive */
    int32_t cur = sp;
    uint32_t count = 0;
    if (mode == 1) {
        /* lazy: consume min, then try rest, giving more on failure */
        while (count < mn) {
            int32_t nsp = cur;
            if (cur >= c->endpos) return 0;
            if (!sre_exec(c, body, seg_success, cur, &nsp)) return 0;
            if (nsp == cur) return 0;
            cur = nsp;
            count++;
        }
        for (;;) {
            SreSnap snap = sre_snap_save(c, cur);
            int r = sre_exec(c, rest, stop, cur, out_sp);
            if (r) {
                sre_snap_free(&snap);
                return 1;
            }
            sre_snap_restore(c, &snap);
            sre_snap_free(&snap);
            if (count >= mx) return 0;
            int32_t nsp = cur;
            if (cur >= c->endpos) return 0;
            if (!sre_exec(c, body, seg_success, cur, &nsp)) return 0;
            if (nsp == cur) return 0;
            cur = nsp;
            count++;
        }
    }
    /* Mark-free single-unit greedy/possessive fast paths (ASCII byte-indexed
     * kernel when c->text.cps == NULL; wide subjects keep general path). */
    bool fast_unit = false;
    if (body < seg_success) {
        uint32_t bop = body[0];
        if (c->text.cps == NULL) {
            const uint8_t *bs = (const uint8_t *)c->text.bytes;
            int32_t avail = c->endpos - cur;
            int32_t lim = (avail > 0)
                              ? (cur + (((uint32_t)avail < mx) ? avail : (int32_t)mx))
                              : cur;
            if (bop == SRE_LITERAL && body + 2 == seg_success) {
                uint32_t lit = body[1];
                if (lit < 256U) {
                    uint8_t lb = (uint8_t)lit;
                    while (cur < lim && bs[cur] == lb) cur++;
                }
                count = (uint32_t)(cur - sp);
                fast_unit = true;
            } else if (bop == SRE_NOT_LITERAL && body + 2 == seg_success) {
                uint32_t lit = body[1];
                if (lit < 256U) {
                    uint8_t lb = (uint8_t)lit;
                    while (cur < lim && bs[cur] != lb) cur++;
                } else {
                    cur = lim;
                }
                count = (uint32_t)(cur - sp);
                fast_unit = true;
            } else if (bop == SRE_ANY && body + 1 == seg_success) {
                while (cur < lim && bs[cur] != '\n') cur++;
                count = (uint32_t)(cur - sp);
                fast_unit = true;
            } else if (bop == SRE_ANY_ALL && body + 1 == seg_success) {
                cur = lim;
                count = (uint32_t)(cur - sp);
                fast_unit = true;
            } else if (bop == SRE_CATEGORY && body + 2 == seg_success) {
                uint32_t cat = body[1];
                while (cur < lim && sre_match_category(bs[cur], cat)) cur++;
                count = (uint32_t)(cur - sp);
                fast_unit = true;
            } else if ((bop == SRE_IN || bop == SRE_IN_IGNORE ||
                        bop == SRE_IN_LOC_IGNORE || bop == SRE_IN_UNI_IGNORE) &&
                       body + 1 + body[1] == seg_success) {
                int32_t mi = (c->pat->branch_lut != NULL)
                                 ? c->pat->branch_lut[(body + 1) - c->pat->code]
                                 : -1;
                if (mi >= 0) {
                    const uint64_t *m = c->pat->branch_masks[mi].bits;
                    while (cur < lim) {
                        uint8_t b = bs[cur];
                        if (((m[b >> 6] >> (b & 63U)) & 1ULL) == 0) break;
                        cur++;
                    }
                } else {
                    const uint32_t *cs = body + 2;
                    int imode = (bop == SRE_IN_UNI_IGNORE) ? 2 : (bop == SRE_IN) ? 0 : 1;
                    while (cur < lim && sre_charset_match(cs, bs[cur], imode)) cur++;
                }
                count = (uint32_t)(cur - sp);
                fast_unit = true;
            }
        } else if (bop == SRE_LITERAL && body + 2 == seg_success) {
            uint32_t lit = body[1];
            while (count < mx && cur < c->endpos && sre_cp_at(c, cur) == lit) {
                cur++;
                count++;
            }
            fast_unit = true;
        } else if (bop == SRE_NOT_LITERAL && body + 2 == seg_success) {
            uint32_t lit = body[1];
            while (count < mx && cur < c->endpos && sre_cp_at(c, cur) != lit) {
                cur++;
                count++;
            }
            fast_unit = true;
        } else if (bop == SRE_ANY && body + 1 == seg_success) {
            while (count < mx && cur < c->endpos && sre_cp_at(c, cur) != '\n') {
                cur++;
                count++;
            }
            fast_unit = true;
        } else if (bop == SRE_ANY_ALL && body + 1 == seg_success) {
            int32_t avail = c->endpos - cur;
            if (avail > 0) {
                uint32_t take = ((uint32_t)avail < mx) ? (uint32_t)avail : mx;
                cur += (int32_t)take;
                count += take;
            }
            fast_unit = true;
        } else if (bop == SRE_CATEGORY && body + 2 == seg_success) {
            uint32_t cat = body[1];
            while (count < mx && cur < c->endpos && sre_match_category(sre_cp_at(c, cur), cat)) {
                cur++;
                count++;
            }
            fast_unit = true;
        } else if (bop == SRE_IN && body + 1 + body[1] == seg_success) {
            const uint32_t *cs = body + 2;
            while (count < mx && cur < c->endpos && sre_charset_match(cs, sre_cp_at(c, cur), 0)) {
                cur++;
                count++;
            }
            fast_unit = true;
        }
    }
    if (!fast_unit) {
        /* greedy / possessive: consume as many as possible */
        while (count < mx) {
            int32_t nsp = cur;
            SreSnap snap = sre_snap_save(c, cur);
            int r = sre_exec(c, body, seg_success, cur, &nsp);
            if (!r || nsp == cur) {
                sre_snap_restore(c, &snap);
                sre_snap_free(&snap);
                break;
            }
            sre_snap_free(&snap);
            cur = nsp;
            count++;
            if (c->hard_fail) return 0;
        }
    }
    if (count < mn) return 0;
    if (mode == 2) {
        return sre_exec(c, rest, stop, cur, out_sp);
    }
    for (;;) {
        SreSnap snap = sre_snap_save(c, cur);
        if (sre_exec(c, rest, stop, cur, out_sp)) {
            sre_snap_free(&snap);
            return 1;
        }
        sre_snap_restore(c, &snap);
        sre_snap_free(&snap);
        if (count <= mn) return 0;
        count--;
        cur--;
    }
}

/* REPEAT general: body segment ends at until_ptr (MAX_UNTIL/MIN_UNTIL op);
 * rest starts at until_ptr+1. mode: 0 greedy, 1 lazy, 2 possessive(general layout differs). */
static int sre_exec_repeat_gen(SreCtx *c, const uint32_t *body, const uint32_t *until_ptr,
                               int32_t sp, uint32_t mn, uint32_t mx, int lazy,
                               const uint32_t *stop, int32_t *out_sp) {
    const uint32_t *rest = until_ptr + 1;
    if (mx == 1) {
        if (mn == 1) {
            return sre_exec(c, body, stop, sp, out_sp);
        }
        if (lazy) {
            SreSnap snap = sre_snap_save(c, sp);
            if (sre_exec(c, rest, stop, sp, out_sp)) {
                sre_snap_free(&snap);
                return 1;
            }
            sre_snap_restore(c, &snap);
            sre_snap_free(&snap);
            return sre_exec(c, body, stop, sp, out_sp);
        } else {
            SreSnap snap = sre_snap_save(c, sp);
            if (sre_exec(c, body, stop, sp, out_sp)) {
                sre_snap_free(&snap);
                return 1;
            }
            sre_snap_restore(c, &snap);
            sre_snap_free(&snap);
            return sre_exec(c, rest, stop, sp, out_sp);
        }
    }
    int32_t cur = sp;
    uint32_t count = 0;
    if (!lazy) {
        /* Snapshot vector: index = rep count. */
        SreSnap stack_snaps[SRE_REPEAT_STACK_SNAPS];
        SreSnap *snaps = stack_snaps;
        size_t cap = SRE_REPEAT_STACK_SNAPS, n = 0;
        bool snaps_on_heap = false;
        snaps[n++] = sre_snap_save(c, cur);
        while (count < mx) {
            int32_t nsp = cur;
            SreSnap before = sre_snap_save(c, cur);
            int r = sre_exec(c, body, until_ptr, cur, &nsp);
            if (!r) {
                sre_snap_restore(c, &before);
                sre_snap_free(&before);
                break;
            }
            sre_snap_free(&before);
            if (nsp == cur) {
                /* empty match: count it once toward min (marks retained), then stop */
                if (count < mn) {
                    if (n >= cap) {
                        snaps = sre_repeat_snaps_grow(snaps, &snaps_on_heap, &cap, n);
                    }
                    snaps[n++] = sre_snap_save(c, nsp);
                    count++;
                }
                break;
            }
            if (n >= cap) {
                snaps = sre_repeat_snaps_grow(snaps, &snaps_on_heap, &cap, n);
            }
            snaps[n++] = sre_snap_save(c, nsp);
            cur = nsp;
            count++;
            if (c->hard_fail) break;
        }
        int done = 0;
        if (count >= mn) {
            for (uint32_t k = count;; k--) {
                sre_snap_restore(c, &snaps[k]);
                if (sre_exec(c, rest, stop, snaps[k].sp, out_sp)) { done = 1; break; }
                if (k <= mn) break;
                if (c->hard_fail) break;
            }
        }
        for (size_t i = 0; i < n; i++) sre_snap_free(&snaps[i]);
        if (snaps_on_heap) free(snaps);
        return done;
    }
    /* lazy */
    int done = 0;
    for (;;) {
        if (count >= mn) {
            SreSnap cur_snap = sre_snap_save(c, cur);
            if (sre_exec(c, rest, stop, cur, out_sp)) {
                sre_snap_free(&cur_snap);
                done = 1;
                break;
            }
            sre_snap_restore(c, &cur_snap);
            sre_snap_free(&cur_snap);
            if (c->hard_fail) break;
        }
        if (count >= mx) break;
        int32_t nsp = cur;
        if (!sre_exec(c, body, until_ptr, cur, &nsp)) break;
        if (nsp == cur) {
            if (count < mn) count = mn;
            /* avoid infinite loop: after empty rep, try rest once more via loop top,
             * then break by forcing count>=mx when min satisfied */
            cur = nsp;
            count++;
            if (count > mn) {
                /* one empty rep consumed; if rest still fails next round we exit by mx check */
                if (count >= mx) break;
                /* Prevent spin: empty reps stop here */
                SreSnap cur_snap = sre_snap_save(c, cur);
                if (sre_exec(c, rest, stop, cur, out_sp)) { done = 1; }
                sre_snap_free(&cur_snap);
                break;
            }
            continue;
        }
        cur = nsp;
        count++;
        if (c->hard_fail) break;
    }
    return done;
}

/* ---------------- compile-time SRE_BRANCH 256-bit ASCII masks ---------------- */

static __attribute__((noinline)) int sre_branch_mask_test(const CvmSrePattern *pat,
                                                          const char *bytes,
                                                          int32_t endpos, int32_t sp,
                                                          uint32_t skip_off) {
    int32_t mi = pat->branch_lut[skip_off];
    if (mi < 0) return -1;
    if (sp >= endpos) return 0;
    uint8_t b = (uint8_t)bytes[sp];
    return (int)(((pat->branch_masks[mi].bits[b >> 6] >> (b & 63U)) & 1ULL) != 0);
}

static inline void sre_mask_set(uint64_t m[4], uint32_t b) {
    m[b >> 6] |= 1ULL << (b & 63U);
}

static __attribute__((noinline)) bool sre_arm_first_mask(const uint32_t *ip, const uint32_t *end,
                                                         uint64_t out[4], int depth) {
    out[0] = out[1] = out[2] = out[3] = 0;
    while (ip + 2 <= end && *ip == SRE_MARK) {
        ip += 2;
    }
    if (ip >= end) return false;
    uint32_t op = *ip++;
    switch (op) {
    case SRE_LITERAL: {
        if (ip >= end) return false;
        uint32_t lit = *ip;
        if (lit < 256U) sre_mask_set(out, lit);
        return true;
    }
    case SRE_LITERAL_IGNORE:
    case SRE_LITERAL_LOC_IGNORE: {
        if (ip >= end) return false;
        uint32_t lit = *ip;
        for (uint32_t b = 0; b < 256U; b++) {
            if (sre_ascii_lower(b) == lit) sre_mask_set(out, b);
        }
        return true;
    }
    case SRE_LITERAL_UNI_IGNORE: {
        if (ip >= end) return false;
        uint32_t lit = *ip;
        for (uint32_t b = 0; b < 256U; b++) {
            if (sre_uni_lower(b) == lit) sre_mask_set(out, b);
        }
        /* Conservative ASCII fold equivalents for wide fold chars. */
        if (lit == 0x212AU) {
            sre_mask_set(out, 'k');
            sre_mask_set(out, 'K');
        } else if (lit == 0x017FU) {
            sre_mask_set(out, 's');
            sre_mask_set(out, 'S');
        }
        return true;
    }
    case SRE_IN:
    case SRE_IN_IGNORE:
    case SRE_IN_LOC_IGNORE:
    case SRE_IN_UNI_IGNORE: {
        if (ip >= end) return false;
        uint32_t skip = *ip;
        if (skip < 2 || ip + skip > end) return false;
        const uint32_t *cs = ip + 1;
        int mode = (op == SRE_IN_UNI_IGNORE) ? 2 : (op == SRE_IN) ? 0 : 1;
        for (uint32_t b = 0; b < 256U; b++) {
            if (sre_charset_match(cs, b, mode)) sre_mask_set(out, b);
        }
        return true;
    }
    case SRE_RANGE:
    case SRE_RANGE_UNI_IGNORE: {
        if (ip + 2 > end) return false;
        uint32_t lo = ip[0], hi = ip[1];
        for (uint32_t b = 0; b < 256U; b++) {
            if (b >= lo && b <= hi) {
                sre_mask_set(out, b);
            } else if (op == SRE_RANGE_UNI_IGNORE) {
                uint32_t bl = sre_uni_lower(b);
                if (bl >= lo && bl <= hi) sre_mask_set(out, b);
            }
        }
        return true;
    }
    case SRE_CATEGORY: {
        if (ip >= end) return false;
        uint32_t cat = *ip;
        for (uint32_t b = 0; b < 256U; b++) {
            if (sre_match_category(b, cat)) sre_mask_set(out, b);
        }
        return true;
    }
    case SRE_ANY:
        out[0] = ~0ULL;
        out[1] = ~0ULL;
        out[2] = ~0ULL;
        out[3] = ~0ULL;
        out[0] &= ~(1ULL << (uint32_t)'\n');
        return true;
    case SRE_ANY_ALL:
        out[0] = out[1] = out[2] = out[3] = ~0ULL;
        return true;
    case SRE_BRANCH: {
        if (depth <= 0) return false;
        const uint32_t *skip_ptr = ip;
        for (;;) {
            if (skip_ptr >= end) return false;
            uint32_t alt_skip = *skip_ptr;
            if (alt_skip == 0 || skip_ptr + alt_skip >= end) return false;
            const uint32_t *alt_ip = skip_ptr + 1;
            const uint32_t *next_skip_ptr = skip_ptr + alt_skip;
            const uint32_t *jptr = next_skip_ptr - 2;
            if (jptr < alt_ip || *jptr != SRE_JUMP) return false;
            uint64_t sub[4];
            if (!sre_arm_first_mask(alt_ip, jptr, sub, depth - 1)) return false;
            out[0] |= sub[0];
            out[1] |= sub[1];
            out[2] |= sub[2];
            out[3] |= sub[3];
            if (*next_skip_ptr == SRE_FAILURE) return true;
            skip_ptr = next_skip_ptr;
        }
    }
    case SRE_REPEAT_ONE:
    case SRE_MIN_REPEAT_ONE:
    case SRE_POSSESSIVE_REPEAT_ONE: {
        if (depth <= 0 || ip + 3 > end) return false;
        uint32_t skipv = ip[0];
        uint32_t mn = ip[1];
        if (mn == 0 || skipv < 4 || ip + skipv > end) return false;
        const uint32_t *body = ip + 3;
        const uint32_t *succ = ip + skipv - 1;
        return sre_arm_first_mask(body, succ, out, depth - 1);
    }
    default:
        return false;
    }
}

static __attribute__((noinline, cold)) void sre_branch_mask_push(CvmSreBranchMask **arr,
                                                                 int32_t *lut,
                                                                 uint32_t *count, uint32_t *cap,
                                                                 uint32_t skip_off,
                                                                 const uint64_t bits[4]) {
    if (*count == *cap) {
        uint32_t ncap = (*cap == 0) ? 16U : (*cap * 2U);
        CvmSreBranchMask *na = (CvmSreBranchMask *)realloc(*arr, ncap * sizeof(CvmSreBranchMask));
        if (!na) return;
        *arr = na;
        *cap = ncap;
    }
    uint32_t idx = (*count)++;
    CvmSreBranchMask *e = &(*arr)[idx];
    e->bits[0] = bits[0];
    e->bits[1] = bits[1];
    e->bits[2] = bits[2];
    e->bits[3] = bits[3];
    lut[skip_off] = (int32_t)idx;
}

static __attribute__((noinline)) void sre_scan_branches(const uint32_t *code, const uint32_t *ip,
                                                        const uint32_t *end,
                                                        CvmSreBranchMask **arr, int32_t *lut,
                                                        uint32_t *count, uint32_t *cap,
                                                        int depth) {
    if (depth <= 0) return;
    while (ip < end) {
        uint32_t op = *ip++;
        switch (op) {
        case SRE_FAILURE:
        case SRE_SUCCESS:
        case SRE_ANY:
        case SRE_ANY_ALL:
        case SRE_MAX_UNTIL:
        case SRE_MIN_UNTIL:
            break;
        case SRE_INFO: {
            if (ip >= end || *ip == 0) return;
            ip += *ip;
            break;
        }
        case SRE_IN:
        case SRE_IN_IGNORE:
        case SRE_IN_LOC_IGNORE:
        case SRE_IN_UNI_IGNORE: {
            if (ip >= end || *ip == 0) return;
            uint32_t skip = *ip;
            if (skip >= 2 && ip + skip <= end) {
                uint64_t bits[4] = {0, 0, 0, 0};
                const uint32_t *cs = ip + 1;
                int mode = (op == SRE_IN_UNI_IGNORE) ? 2 : (op == SRE_IN) ? 0 : 1;
                for (uint32_t b = 0; b < 256U; b++) {
                    if (sre_charset_match(cs, b, mode)) sre_mask_set(bits, b);
                }
                sre_branch_mask_push(arr, lut, count, cap,
                                     (uint32_t)(ip - code), bits);
            }
            ip += skip;
            break;
        }
        case SRE_LITERAL:
        case SRE_LITERAL_IGNORE:
        case SRE_LITERAL_LOC_IGNORE:
        case SRE_LITERAL_UNI_IGNORE:
        case SRE_NOT_LITERAL:
        case SRE_NOT_LITERAL_IGNORE:
        case SRE_NOT_LITERAL_LOC_IGNORE:
        case SRE_NOT_LITERAL_UNI_IGNORE:
        case SRE_CATEGORY:
        case SRE_AT:
        case SRE_MARK:
        case SRE_JUMP:
        case SRE_GROUPREF:
        case SRE_GROUPREF_IGNORE:
        case SRE_GROUPREF_LOC_IGNORE:
        case SRE_GROUPREF_UNI_IGNORE:
            if (ip >= end) return;
            ip += 1;
            break;
        case SRE_GROUPREF_EXISTS:
            if (ip + 2 > end) return;
            ip += 2;
            break;
        case SRE_BRANCH: {
            const uint32_t *skip_ptr = ip;
            const uint32_t *after_branch = NULL;
            for (;;) {
                if (skip_ptr >= end) return;
                uint32_t alt_skip = *skip_ptr;
                if (alt_skip == 0 || skip_ptr + alt_skip >= end) return;
                const uint32_t *alt_ip = skip_ptr + 1;
                const uint32_t *next_skip_ptr = skip_ptr + alt_skip;
                const uint32_t *jptr = next_skip_ptr - 2;
                if (jptr >= alt_ip && *jptr == SRE_JUMP) {
                    uint64_t bits[4] = {~0ULL, ~0ULL, ~0ULL, ~0ULL};
                    bool exact = sre_arm_first_mask(alt_ip, jptr, bits, 16);
                    if (exact && (bits[0] & bits[1] & bits[2] & bits[3]) != ~0ULL) {
                        sre_branch_mask_push(arr, lut, count, cap,
                                             (uint32_t)(skip_ptr - code), bits);
                    }
                    sre_scan_branches(code, alt_ip, jptr, arr, lut, count, cap, depth - 1);
                    const uint32_t *jarg = jptr + 1;
                    const uint32_t *cand_end = jarg + *jarg;
                    if (cand_end > after_branch && cand_end <= end) after_branch = cand_end;
                }
                if (*next_skip_ptr == SRE_FAILURE) {
                    ip = (after_branch != NULL) ? after_branch : (next_skip_ptr + 1);
                    break;
                }
                skip_ptr = next_skip_ptr;
            }
            break;
        }
        case SRE_ASSERT:
        case SRE_ASSERT_NOT: {
            if (ip + 2 > end || ip[0] < 3 || ip + ip[0] > end) return;
            const uint32_t *rest = ip + ip[0];
            sre_scan_branches(code, ip + 2, rest - 1, arr, lut, count, cap, depth - 1);
            ip = rest;
            break;
        }
        case SRE_ATOMIC_GROUP: {
            if (ip >= end || ip[0] < 2 || ip + ip[0] > end) return;
            const uint32_t *rest = ip + ip[0];
            sre_scan_branches(code, ip + 1, rest - 1, arr, lut, count, cap, depth - 1);
            ip = rest;
            break;
        }
        case SRE_REPEAT_ONE:
        case SRE_MIN_REPEAT_ONE:
        case SRE_POSSESSIVE_REPEAT_ONE: {
            if (ip + 3 > end || ip[0] < 4 || ip + ip[0] > end) return;
            const uint32_t *rest = ip + ip[0];
            sre_scan_branches(code, ip + 3, rest - 1, arr, lut, count, cap, depth - 1);
            ip = rest;
            break;
        }
        case SRE_REPEAT:
        case SRE_POSSESSIVE_REPEAT: {
            if (ip + 3 > end || ip[0] < 4 || ip + ip[0] >= end) return;
            const uint32_t *until_ptr = ip + ip[0];
            sre_scan_branches(code, ip + 3, until_ptr, arr, lut, count, cap, depth - 1);
            ip = until_ptr + 1;
            break;
        }
        default:
            return;
        }
    }
}

static __attribute__((noinline)) void sre_compile_branch_masks(CvmSrePattern *pat) {
    if (!pat || !pat->code || pat->code_len == 0) return;
    int32_t *lut = (int32_t *)malloc(pat->code_len * sizeof(int32_t));
    if (!lut) return;
    for (uint32_t i = 0; i < pat->code_len; i++) lut[i] = -1;
    CvmSreBranchMask *arr = NULL;
    uint32_t count = 0, cap = 0;
    sre_scan_branches(pat->code, pat->code, pat->code + pat->code_len,
                      &arr, lut, &count, &cap, 24);
    if (count == 0) {
        free(lut);
        free(arr);
        return;
    }
    pat->branch_lut = lut;
    pat->branch_masks = arr;
    pat->branch_mask_count = count;
}

static int sre_exec(SreCtx *c, const uint32_t *ip, const uint32_t *stop, int32_t sp, int32_t *out_sp) {
    const uint32_t *code_end = c->pat->code + c->pat->code_len;
    for (;;) {
        if (c->hard_fail) return 0;
        if (++c->steps > 200000000ULL) {
            c->hard_fail = 1;
            cvm_set_exception(c->vm, "RecursionError", "maximum recursion depth exceeded in regex");
            return 0;
        }
        if (stop != NULL && ip >= stop) {
            *out_sp = sp;
            return 1;
        }
        if (ip >= code_end) return 0;
        uint32_t op = *ip++;
        switch (op) {
        case SRE_FAILURE:
            return 0;
        case SRE_SUCCESS:
            if (c->require_end >= 0 && sp != c->require_end) return 0;
            *out_sp = sp;
            return 1;
        case SRE_INFO: {
            const uint32_t *skip_ptr = ip;
            ip = skip_ptr + *skip_ptr;
            break;
        }
        case SRE_LITERAL:
        case SRE_LITERAL_IGNORE:
        case SRE_LITERAL_LOC_IGNORE:
        case SRE_LITERAL_UNI_IGNORE: {
            uint32_t lit = *ip++;
            if (sp >= c->endpos) return 0;
            uint32_t cp = sre_cp_at(c, sp);
            bool ok;
            if (op == SRE_LITERAL) ok = (cp == lit);
            else if (op == SRE_LITERAL_UNI_IGNORE) ok = (sre_uni_lower(cp) == lit);
            else ok = (sre_ascii_lower(cp) == lit);
            if (!ok) return 0;
            sp++;
            break;
        }
        case SRE_NOT_LITERAL:
        case SRE_NOT_LITERAL_IGNORE:
        case SRE_NOT_LITERAL_LOC_IGNORE:
        case SRE_NOT_LITERAL_UNI_IGNORE: {
            uint32_t lit = *ip++;
            if (sp >= c->endpos) return 0;
            uint32_t cp = sre_cp_at(c, sp);
            bool eq;
            if (op == SRE_NOT_LITERAL) eq = (cp == lit);
            else if (op == SRE_NOT_LITERAL_UNI_IGNORE) eq = (sre_uni_lower(cp) == lit);
            else eq = (sre_ascii_lower(cp) == lit);
            if (eq) return 0;
            sp++;
            break;
        }
        case SRE_ANY:
            if (sp >= c->endpos || sre_cp_at(c, sp) == '\n') return 0;
            sp++;
            break;
        case SRE_ANY_ALL:
            if (sp >= c->endpos) return 0;
            sp++;
            break;
        case SRE_IN:
        case SRE_IN_IGNORE:
        case SRE_IN_LOC_IGNORE:
        case SRE_IN_UNI_IGNORE: {
            const uint32_t *skip_ptr = ip;
            uint32_t skip = *ip++;
            if (sp >= c->endpos) return 0;
            if (c->text.cps == NULL && c->pat->branch_lut != NULL) {
                int mr = sre_branch_mask_test(c->pat, c->text.bytes, c->endpos, sp,
                                              (uint32_t)(skip_ptr - c->pat->code));
                if (mr == 0) return 0;
                if (mr < 0) {
                    int mode = (op == SRE_IN_UNI_IGNORE) ? 2 : (op == SRE_IN) ? 0 : 1;
                    if (!sre_charset_match(ip, sre_cp_at(c, sp), mode)) return 0;
                }
            } else {
                int mode = (op == SRE_IN_UNI_IGNORE) ? 2 : (op == SRE_IN) ? 0 : 1;
                if (!sre_charset_match(ip, sre_cp_at(c, sp), mode)) return 0;
            }
            sp++;
            ip = skip_ptr + skip;
            break;
        }
        case SRE_CATEGORY: {
            uint32_t cat = *ip++;
            if (sp >= c->endpos) return 0;
            if (!sre_match_category(sre_cp_at(c, sp), cat)) return 0;
            sp++;
            break;
        }
        case SRE_AT: {
            uint32_t atc = *ip++;
            if (!sre_at_check(c, sp, atc)) return 0;
            break;
        }
        case SRE_MARK: {
            uint32_t idx = *ip++;
            if (idx < c->mark_words) {
                c->marks[idx] = sp;
                if (idx & 1) c->lastindex = (int32_t)(idx / 2 + 1);
            }
            break;
        }
        case SRE_JUMP:
            ip += *ip;
            break;
        case SRE_GROUPREF:
        case SRE_GROUPREF_IGNORE:
        case SRE_GROUPREF_LOC_IGNORE:
        case SRE_GROUPREF_UNI_IGNORE: {
            uint32_t g = *ip++; /* 0-based group index */
            uint32_t mi = g * 2;
            if (mi + 1 >= c->mark_words) return 0;
            int32_t gs = c->marks[mi];
            int32_t ge = c->marks[mi + 1];
            if (gs < 0 || ge < gs) return 0;
            int32_t glen = ge - gs;
            if (sp + glen > c->endpos) return 0;
            for (int32_t i = 0; i < glen; i++) {
                uint32_t a = sre_text_at(&c->text, (uint32_t)(gs + i));
                uint32_t b = sre_text_at(&c->text, (uint32_t)(sp + i));
                bool eq;
                if (op == SRE_GROUPREF) eq = (a == b);
                else if (op == SRE_GROUPREF_UNI_IGNORE) eq = (sre_uni_lower(a) == sre_uni_lower(b));
                else eq = (sre_ascii_lower(a) == sre_ascii_lower(b));
                if (!eq) return 0;
            }
            sp += glen;
            break;
        }
        case SRE_GROUPREF_EXISTS: {
            uint32_t g = *ip++;
            uint32_t skipyes = *ip;
            uint32_t mi = g * 2;
            bool exists = mi + 1 < c->mark_words && c->marks[mi] >= 0 && c->marks[mi + 1] >= 0;
            if (exists) {
                ip += 1; /* move to yes-branch start (past skipyes field) */
            } else {
                ip += (int32_t)skipyes - 1; /* land on no-branch start */
            }
            break;
        }
        case SRE_BRANCH: {
            /* Each alternative is tried together with the rest of the
             * program (backtracking into later alternatives on rest failure).
             * Layout: [BRANCH][s0][alt0][JUMP][j0][s1][alt1][JUMP][j1]..[FAILURE] */
            const uint32_t *skip_ptr = ip;
            const uint32_t *alt_ip = ip + 1;
            int32_t save_sp = sp;
            for (;;) {
                uint32_t alt_skip = *skip_ptr;
                const uint32_t *next_skip_ptr = skip_ptr + alt_skip;
                const uint32_t *jptr = next_skip_ptr - 2;
                if (jptr >= alt_ip && *jptr == SRE_JUMP) {
                    /* Compile-time 256-bit ASCII first-byte mask filter (O(1) LUT). */
                    if (c->text.cps == NULL && c->pat->branch_lut != NULL) {
                        if (sre_branch_mask_test(c->pat, c->text.bytes, c->endpos, save_sp,
                                                 (uint32_t)(skip_ptr - c->pat->code)) == 0) {
                            if (*next_skip_ptr == SRE_FAILURE) return 0;
                            skip_ptr = next_skip_ptr;
                            alt_ip = skip_ptr + 1;
                            continue;
                        }
                    } else {
                        /* Fallback conservative first-literal skip on wide subjects. */
                        const uint32_t *probe = alt_ip;
                        if (probe + 2 < jptr && *probe == SRE_MARK) probe += 2;
                        if (probe + 1 < jptr && *probe == SRE_LITERAL) {
                            if (save_sp >= c->endpos || sre_cp_at(c, save_sp) != probe[1]) {
                                if (*next_skip_ptr == SRE_FAILURE) return 0;
                                skip_ptr = next_skip_ptr;
                                alt_ip = skip_ptr + 1;
                                continue;
                            }
                        }
                    }
                    const uint32_t *jarg = jptr + 1;
                    const uint32_t *rest = jarg + *jarg;
                    SreSnap snap = sre_snap_save(c, save_sp);
                    int32_t osp = save_sp;
                    if (sre_exec(c, alt_ip, jptr, save_sp, &osp) &&
                        sre_exec(c, rest, stop, osp, out_sp)) {
                        sre_snap_free(&snap);
                        return 1;
                    }
                    sre_snap_restore(c, &snap);
                    sre_snap_free(&snap);
                    if (c->hard_fail) return 0;
                }
                if (*next_skip_ptr == SRE_FAILURE) {
                    return 0;
                }
                skip_ptr = next_skip_ptr;
                alt_ip = skip_ptr + 1;
            }
        }
        case SRE_ASSERT:
        case SRE_ASSERT_NOT: {
            const uint32_t *skip_ptr = ip;
            uint32_t skipv = *ip++;
            uint32_t dir = *ip++;
            const uint32_t *rest = skip_ptr + skipv;
            const uint32_t *succ = rest - 1;
            SreSnap snap = sre_snap_save(c, sp);
            int32_t osp = sp;
            int r;
            if (dir == 0) {
                r = sre_exec(c, ip, succ, sp, &osp);
            } else {
                int32_t start = sp - (int32_t)dir;
                if (start < 0) {
                    r = 0;
                } else {
                    r = sre_exec(c, ip, succ, start, &osp) && osp == sp;
                }
            }
            sre_snap_restore(c, &snap);
            sre_snap_free(&snap);
            bool pass = (op == SRE_ASSERT) ? (r != 0) : (r == 0);
            if (!pass) return 0;
            ip = rest;
            break;
        }
        case SRE_ATOMIC_GROUP: {
            const uint32_t *skip_ptr = ip;
            uint32_t skipv = *ip++;
            const uint32_t *rest = skip_ptr + skipv;
            const uint32_t *succ = rest - 1;
            int32_t osp = sp;
            if (!sre_exec(c, ip, succ, sp, &osp)) return 0;
            sp = osp;
            ip = rest;
            break;
        }
        case SRE_REPEAT_ONE:
        case SRE_MIN_REPEAT_ONE:
        case SRE_POSSESSIVE_REPEAT_ONE: {
            const uint32_t *skip_ptr = ip;
            uint32_t skipv = *ip++;
            uint32_t mn = *ip++;
            uint32_t mx = *ip++;
            const uint32_t *rest = skip_ptr + skipv;
            const uint32_t *succ = rest - 1;
            int mode = (op == SRE_MIN_REPEAT_ONE) ? 1 : (op == SRE_POSSESSIVE_REPEAT_ONE) ? 2 : 0;
            int32_t osp = sp;
            if (!sre_exec_repeat_one(c, ip, succ, rest, sp, mn, mx, mode, stop, &osp)) return 0;
            sp = osp;
            ip = rest;
            /* repeat handler already executed rest via recursion when it succeeded
             * through the rest path; but our sre_exec_repeat_one returns with out_sp
             * at final end. To avoid double execution we must NOT continue into rest:
             * the recursive design already consumed rest. Signal by returning osp. */
            *out_sp = sp;
            return 1;
        }
        case SRE_REPEAT:
        case SRE_POSSESSIVE_REPEAT: {
            const uint32_t *skip_ptr = ip;
            uint32_t skipv = *ip++;
            uint32_t mn = *ip++;
            uint32_t mx = *ip++;
            const uint32_t *until_ptr = skip_ptr + skipv;
            int lazy = 0;
            if (op == SRE_POSSESSIVE_REPEAT) {
                /* Layout: [POSSESSIVE_REPEAT][skip][min][max][body][SUCCESS][rest]
                 * until_ptr points at SUCCESS (skip target). possessive = greedy
                 * consume then rest once (no giveback). Reuse gen with lazy=0 but
                 * rest execution semantics differ: gen handler tries rest at each
                 * count (giveback) — not possessive. Handle inline: */
                const uint32_t *succ = until_ptr;
                const uint32_t *rest = until_ptr + 1;
                int32_t cur = sp;
                uint32_t count = 0;
                while (count < mx) {
                    int32_t nsp = cur;
                    if (!sre_exec(c, ip, succ, cur, &nsp)) break;
                    if (nsp == cur) {
                        if (count < mn) count++;
                        cur = nsp;
                        break;
                    }
                    cur = nsp;
                    count++;
                    if (c->hard_fail) return 0;
                }
                if (count < mn) return 0;
                int32_t osp = cur;
                int r = sre_exec(c, rest, stop, cur, &osp);
                if (r) *out_sp = osp;
                return r;
            }
            /* peek UNTIL op to decide lazy */
            if (until_ptr < code_end && *until_ptr == SRE_MIN_UNTIL) lazy = 1;
            int32_t osp = sp;
            if (!sre_exec_repeat_gen(c, ip, until_ptr, sp, mn, mx, lazy, stop, &osp)) return 0;
            *out_sp = osp;
            return 1;
        }
        case SRE_MAX_UNTIL:
        case SRE_MIN_UNTIL:
            /* Continuation from single-iteration optional/required group:
             * proceed directly into the instructions following the repeat. */
            break;
        default:
            return 0;
        }
    }
}

/* ---------------- object allocation ---------------- */

static void *sre_gc_new(CvmVM *vm, size_t obj_size, uint8_t kind) {
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, sizeof(CvmGCHead) + obj_size, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    void *obj = (void *)cvm_gc_to_obj(gc);
    memset(obj, 0, obj_size);
    cvm_hdr_init((CvmObjHeader *)obj, kind, 0, cls, 0);
    cvm_gc_track(vm, (CvmObjHeader *)obj);
    return obj;
}

static CvmType *sre_make_type(CvmVM *vm, const char *name) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmTuple *bases = cvm_tuple_new(vm, 1);
    cvm_incref(cvm_from_obj(vm->type_object));
    bases->items[0] = cvm_from_obj(vm->type_object);
    CvmType *t = cvm_type_new(vm, nv, bases, NULL, vm->type_type, 0);
    cvm_decref(vm, nv);
    cvm_decref(vm, cvm_from_obj(bases));
    return t;
}

static void sre_reg_method(CvmVM *vm, CvmType *tp, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, nv, tp);
    cvm_dict_set(vm, tp->dict, nv, cvm_from_obj((void *)md));
    cvm_decref(vm, cvm_from_obj((void *)md));
    cvm_decref(vm, nv);
}

static CvmValue sre_match_new(CvmVM *vm, CvmSrePattern *pat, CvmValue pat_val, CvmValue subject,
                              const int32_t *marks, int32_t lastindex, int32_t pos, int32_t endpos,
                              int32_t match_start, int32_t match_end) {
    uint8_t cls = 0;
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, sizeof(CvmGCHead) + sizeof(CvmSreMatch), &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmSreMatch *m = (CvmSreMatch *)cvm_gc_to_obj(gc);
    cvm_hdr_init(&m->hdr, CVM_OBJ_SRE_MATCH, 0, cls, 0);
    uint32_t words = 2 * (pat->ngroups + 1);
    m->spans = (int32_t *)malloc(words * sizeof(int32_t));
    if (!m->spans) abort();
    /* Engine marks are offset: group g (1-based) lives at marks[2(g-1)],
     * marks[2(g-1)+1]. Group 0 span is (match_start, match_end). */
    m->spans[0] = match_start;
    m->spans[1] = match_end;
    for (uint32_t g = 1; g <= pat->ngroups; g++) {
        m->spans[g * 2] = marks[(g - 1) * 2];
        m->spans[g * 2 + 1] = marks[(g - 1) * 2 + 1];
    }
    m->ngroups = pat->ngroups;
    m->pos = pos;
    m->endpos = endpos;
    m->lastindex = lastindex;
    cvm_incref(pat_val);
    cvm_incref(subject);
    m->pattern = pat_val;
    m->string = subject;
    return cvm_from_obj((void *)m);
}

/* ---------------- match execution entry ---------------- */

typedef struct {
    int32_t *marks;
    int32_t lastindex;
    int32_t end_sp;
    bool matched;
} SreRunResult;

/* Try to match pat against text at exactly start_pos (cp index).
 * Text/subject buffers are owned by caller frame. If mark_words <= marks_cap,
 * writes directly into marks_buf and sets res->marks = marks_buf (no heap alloc).
 * Otherwise allocates res->marks on the heap; caller frees when res->marks != marks_buf. */
static bool sre_try_at(CvmVM *vm, CvmSrePattern *pat, SreText *text, int32_t start_pos,
                       int32_t endpos, int32_t require_end, int32_t *marks_buf,
                       uint32_t marks_cap, SreRunResult *res) {
    SreCtx ctx;
    ctx.vm = vm;
    ctx.pat = pat;
    ctx.text = *text;
    ctx.mark_words = 2 * (pat->ngroups + 1);
    bool use_heap = (ctx.mark_words > marks_cap);
    ctx.marks = use_heap ? (int32_t *)malloc(ctx.mark_words * sizeof(int32_t)) : marks_buf;
    if (!ctx.marks) abort();
    for (uint32_t i = 0; i < ctx.mark_words; i++) ctx.marks[i] = -1;
    ctx.lastindex = 0;
    ctx.endpos = endpos;
    ctx.require_end = require_end;
    ctx.steps = 0;
    ctx.hard_fail = 0;
    int32_t out_sp = start_pos;
    const uint32_t *code = pat->code;
    int r = sre_exec(&ctx, code, NULL, start_pos, &out_sp);
    res->matched = (r != 0);
    res->lastindex = ctx.lastindex;
    res->end_sp = out_sp;
    if (r) {
        res->marks = ctx.marks; /* borrowed marks_buf or transferred heap buffer */
    } else {
        if (use_heap) free(ctx.marks);
        res->marks = NULL;
    }
    return res->matched;
}

static bool sre_prefix_check(CvmSrePattern *pat, SreText *text, int32_t pos) {
    if (pat->info_prefix_len == 0) return true;
    /* _compiler emits skip==len(prefix) when the prefix starts at the
     * pattern start (skip None case); explicit skip is the width before
     * the prefix. skip>len is ambiguous here — disable the filter then. */
    int32_t offset;
    if (pat->info_prefix_skip == pat->info_prefix_len) {
        offset = 0;
    } else if (pat->info_prefix_skip < pat->info_prefix_len) {
        offset = (int32_t)pat->info_prefix_skip;
    } else {
        return true;
    }
    int32_t at = pos + offset;
    if (at < 0 || at + (int32_t)pat->info_prefix_len > (int32_t)text->ncps) return false;
    for (uint32_t i = 0; i < pat->info_prefix_len; i++) {
        if (sre_text_at(text, (uint32_t)(at + (int32_t)i)) != pat->info_prefix[i]) return false;
    }
    return true;
}

static bool sre_charset_check(CvmSrePattern *pat, SreText *text, int32_t pos) {
    if (pat->info_charset == NULL || pat->info_lo == 0) return true;
    if (pos < 0 || pos >= (int32_t)text->ncps) return false;
    uint32_t cp = sre_text_at(text, (uint32_t)pos);
    if (cp < 128U && pat->info_ascii_bits_valid != 0) {
        return ((pat->info_ascii_bits[cp >> 6] >> (cp & 63U)) & 1U) != 0;
    }
    return sre_charset_test_one(pat->info_charset, cp);
}

/* Search from pos_from; mode 0=search 1=match(at pos_from) 2=fullmatch */
static CvmValue sre_do_match(CvmVM *vm, CvmValue pat_val, CvmValue subject, int32_t pos_from,
                             int32_t endpos, int mode) {
    CvmSrePattern *pat = (CvmSrePattern *)cvm_as_obj(pat_val);
    char tmp[8];
    const char *bytes = NULL;
    uint32_t nbytes = 0;
    int is_ascii = 1, is_bytes = 0;
    if (!sre_subject_view(subject, tmp, &bytes, &nbytes, &is_ascii, &is_bytes)) {
        cvm_set_exception(vm, "TypeError", "expected string or bytes-like object");
        return CVM_UNBOUND;
    }
    if (pat->is_bytes && !is_bytes) {
        cvm_set_exception(vm, "TypeError", "cannot use a bytes pattern on a string-like object");
        return CVM_UNBOUND;
    }
    if (!pat->is_bytes && is_bytes) {
        cvm_set_exception(vm, "TypeError", "cannot use a string pattern on a bytes-like object");
        return CVM_UNBOUND;
    }
    SreText text;
    sre_text_init(&text, bytes, nbytes, is_ascii, is_bytes);
    if (endpos < 0) endpos = (int32_t)text.ncps;
    if (pos_from < 0) pos_from = 0;
    if (pos_from > (int32_t)text.ncps) pos_from = (int32_t)text.ncps;
    if (endpos > (int32_t)text.ncps) endpos = (int32_t)text.ncps;
    CvmValue result = CVM_NONE;
    int32_t marks_buf[64];
    if (endpos >= pos_from) {
        /* memchr-backed literal-prefix scan for ASCII/bytes search:
         * any start position passing sre_prefix_check has the prefix's
         * first byte at pos+offset, so memchr enumerates every candidate
         * the slow loop below would accept, within [pos_from, endpos). */
        bool scan_done = false;
        if (mode == 0 && text.cps == NULL && pat->info_prefix != NULL &&
            pat->info_prefix_len > 0 && pat->info_prefix_skip <= pat->info_prefix_len) {
            bool all_ascii = true;
            for (uint32_t i = 0; i < pat->info_prefix_len; i++) {
                if (pat->info_prefix[i] >= 128U) { all_ascii = false; break; }
            }
            if (all_ascii) {
                scan_done = true;
                int32_t offset = (pat->info_prefix_skip == pat->info_prefix_len)
                                     ? 0
                                     : (int32_t)pat->info_prefix_skip;
                int32_t at_min = pos_from + offset;
                int32_t at_max = endpos - (int32_t)pat->info_prefix_len;
                if (at_max >= at_min && at_min >= 0) {
                    uint32_t cur = (uint32_t)at_min;
                    uint8_t first = (uint8_t)pat->info_prefix[0];
                    while (cur <= (uint32_t)at_max) {
                        const char *hit = (const char *)memchr(
                            text.bytes + cur, (int)first,
                            (size_t)((uint32_t)at_max - cur + 1U));
                        if (hit == NULL) break;
                        int32_t at = (int32_t)(hit - text.bytes);
                        int32_t p = at - offset;
                        cur = (uint32_t)at + 1U;
                        if (pat->info_lo > 0 && (uint32_t)(endpos - p) < pat->info_lo) break;
                        if (!sre_charset_check(pat, &text, p)) continue;
                        if (!sre_prefix_check(pat, &text, p)) continue;
                        SreRunResult res;
                        if (sre_try_at(vm, pat, &text, p, endpos, -1, marks_buf, 64U, &res)) {
                            result = sre_match_new(vm, pat, pat_val, subject, res.marks,
                                                   res.lastindex, pos_from, endpos, p, res.end_sp);
                            if (res.marks != marks_buf) free(res.marks);
                            break;
                        }
                        if (vm->exc_pending) break;
                    }
                }
            }
        }
        int32_t last_try = (mode == 0) ? endpos : pos_from;
        for (int32_t p = pos_from; !scan_done && p <= last_try; p++) {
            if (pat->info_lo > 0 && (uint32_t)(endpos - p) < pat->info_lo) break;
            if (pat->info_hi != 0xFFFFFFFFu && pat->info_hi > 0 &&
                (uint32_t)(endpos - p) < pat->info_lo) break;
            if (!sre_charset_check(pat, &text, p)) {
                if (mode != 0) break;
                continue;
            }
            if (!sre_prefix_check(pat, &text, p)) {
                if (mode != 0) break;
                continue;
            }
            SreRunResult res;
            if (sre_try_at(vm, pat, &text, p, endpos, (mode == 2) ? endpos : -1,
                           marks_buf, 64U, &res)) {
                if (mode == 2 && res.end_sp != endpos) {
                    if (res.marks != marks_buf) free(res.marks);
                    if (mode != 0) break;
                    continue;
                }
                result = sre_match_new(vm, pat, pat_val, subject, res.marks, res.lastindex,
                                       pos_from, endpos, p, res.end_sp);
                if (res.marks != marks_buf) free(res.marks);
                break;
            }
            if (vm->exc_pending) break;
            if (mode != 0) break;
        }
    }
    sre_text_free(&text);
    return result;
}

static bool sre_parse_pos_args(CvmVM *vm, const CvmValue *args, uint32_t argc, uint32_t base,
                               int32_t *pos_out, int32_t *endpos_out) {
    *pos_out = 0;
    *endpos_out = -1;
    if (argc > base) {
        int64_t v = 0;
        if (!cvm_val_as_i64(args[base], &v)) {
            cvm_set_exception(vm, "TypeError", "expected integer");
            return false;
        }
        *pos_out = (int32_t)v;
    }
    if (argc > base + 1) {
        int64_t v = 0;
        if (!cvm_val_as_i64(args[base + 1], &v)) {
            cvm_set_exception(vm, "TypeError", "expected integer");
            return false;
        }
        *endpos_out = (int32_t)v;
    }
    return true;
}

static CvmValue sre_resolve_endpos(CvmVM *vm, CvmValue subject, int32_t endpos) {
    (void)vm;
    if (endpos >= 0) return cvm_from_smi((int64_t)endpos);
    char tmp[8];
    const char *bytes = NULL;
    uint32_t nbytes = 0;
    int is_ascii = 1, is_bytes = 0;
    if (!sre_subject_view(subject, tmp, &bytes, &nbytes, &is_ascii, &is_bytes)) return CVM_NONE;
    if (is_ascii || is_bytes) return cvm_from_smi((int64_t)nbytes);
    uint32_t cps = 0, i = 0;
    while (i < nbytes) {
        uint32_t adv = 0;
        (void)sre_utf8_decode(bytes + i, nbytes - i, &adv);
        i += adv;
        cps++;
    }
    return cvm_from_smi((int64_t)cps);
}

/* ---------------- group extraction ---------------- */

static int sre_group_index(CvmVM *vm, CvmSrePattern *pat, CvmValue arg, uint32_t *out_idx) {
    int64_t v = 0;
    if (cvm_val_as_i64(arg, &v)) {
        if (v < 0 || v > (int64_t)pat->ngroups) {
            char buf[96];
            snprintf(buf, sizeof(buf), "no such group");
            cvm_set_exception(vm, "IndexError", buf);
            return 0;
        }
        *out_idx = (uint32_t)v;
        return 1;
    }
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    if (cvm_str_view(arg, tmp, &p, &len)) {
        if (pat->groupindex != CVM_UNBOUND && cvm_is_obj(pat->groupindex) &&
            cvm_as_obj(pat->groupindex)->kind == CVM_OBJ_DICT) {
            CvmValue hit = CVM_UNBOUND;
            if (cvm_dict_get((CvmDict *)cvm_as_obj(pat->groupindex), arg, &hit)) {
                int64_t gv = 0;
                if (cvm_val_as_i64(hit, &gv)) {
                    *out_idx = (uint32_t)gv;
                    return 1;
                }
            }
        }
        cvm_set_exception(vm, "IndexError", "no such group");
        return 0;
    }
    cvm_set_exception(vm, "TypeError", "group indices must be integers or strings");
    return 0;
}

static CvmValue sre_group_slice(CvmVM *vm, CvmSreMatch *m, uint32_t gidx,
                                const char *bytes, uint32_t nbytes, int is_bytes, int is_ascii) {
    int32_t gs = m->spans[gidx * 2];
    int32_t ge = m->spans[gidx * 2 + 1];
    if (gs < 0 || ge < gs) {
        return CVM_NONE;
    }
    uint32_t bs, be;
    if (is_ascii || is_bytes) {
        bs = (uint32_t)gs;
        be = (uint32_t)ge;
    } else {
        SreText t;
        t.bytes = bytes;
        t.nbytes = nbytes;
        t.ncps = 0;
        t.cps = NULL;
        t.is_ascii = 0;
        t.is_bytes = 0;
        t.owned_cps = NULL;
        bs = sre_text_byte_at_cp(&t, (uint32_t)gs);
        be = sre_text_byte_at_cp(&t, (uint32_t)ge);
    }
    if (be > nbytes) be = nbytes;
    if (bs > be) bs = be;
    if (is_bytes) {
        CvmBytes *b = cvm_bytes_new(vm, (const uint8_t *)(bytes + bs), be - bs);
        return cvm_from_obj((void *)b);
    }
    return cvm_string_new(vm, bytes + bs, be - bs);
}

static bool sre_match_subject(CvmSreMatch *m, char tmp[8], const char **bytes, uint32_t *nbytes,
                              int *is_ascii, int *is_bytes) {
    return sre_subject_view(m->string, tmp, bytes, nbytes, is_ascii, is_bytes);
}

static bool sre_name_eq(CvmValue name, const char *s) {
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    return cvm_str_view(name, tmp, &p, &len) && len == strlen(s) && memcmp(p, s, len) == 0;
}

CvmValue cvm_sre_pattern_getattr(CvmVM *vm, CvmSrePattern *p, CvmValue name) {
    (void)vm;
    if (sre_name_eq(name, "pattern")) {
        if (p->pattern_str == CVM_UNBOUND) return CVM_NONE;
        cvm_incref(p->pattern_str);
        return p->pattern_str;
    }
    if (sre_name_eq(name, "flags")) {
        return cvm_from_smi((int64_t)p->flags);
    }
    if (sre_name_eq(name, "groups")) {
        return cvm_from_smi((int64_t)p->ngroups);
    }
    if (sre_name_eq(name, "groupindex")) {
        if (p->groupindex == CVM_UNBOUND) {
            CvmDict *d = cvm_dict_new(vm, 4);
            return cvm_from_obj((void *)d);
        }
        cvm_incref(p->groupindex);
        return p->groupindex;
    }
    return CVM_UNBOUND;
}

CvmValue cvm_sre_match_getattr(CvmVM *vm, CvmSreMatch *m, CvmValue name) {
    (void)vm;
    if (sre_name_eq(name, "re")) {
        cvm_incref(m->pattern);
        return m->pattern;
    }
    if (sre_name_eq(name, "string")) {
        cvm_incref(m->string);
        return m->string;
    }
    if (sre_name_eq(name, "pos")) {
        return cvm_from_smi((int64_t)m->pos);
    }
    if (sre_name_eq(name, "endpos")) {
        return cvm_from_smi((int64_t)m->endpos);
    }
    if (sre_name_eq(name, "lastindex")) {
        if (m->lastindex <= 0) return CVM_NONE;
        return cvm_from_smi((int64_t)m->lastindex);
    }
    if (sre_name_eq(name, "lastgroup")) {
        CvmSrePattern *pat =
            (m->pattern != CVM_UNBOUND && cvm_is_obj(m->pattern))
                ? (CvmSrePattern *)cvm_as_obj(m->pattern)
                : NULL;
        if (pat == NULL || m->lastindex <= 0 || pat->indexgroup == CVM_UNBOUND ||
            !cvm_is_obj(pat->indexgroup) ||
            cvm_as_obj(pat->indexgroup)->kind != CVM_OBJ_TUPLE) {
            return CVM_NONE;
        }
        CvmTuple *t = (CvmTuple *)cvm_as_obj(pat->indexgroup);
        if ((uint32_t)m->lastindex < t->len) {
            CvmValue gn = t->items[m->lastindex];
            if (gn != CVM_NONE && gn != CVM_UNBOUND) {
                cvm_incref(gn);
                return gn;
            }
        }
        return CVM_NONE;
    }
    return CVM_UNBOUND;
}

/* ---------------- Pattern methods ---------------- */

static CvmValue sre_pat_match_impl(CvmVM *vm, const CvmValue *args, uint32_t argc, int mode) {
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "expected string or bytes-like object");
        return CVM_UNBOUND;
    }
    int32_t pos = 0, endpos = -1;
    if (!sre_parse_pos_args(vm, args, argc, 2, &pos, &endpos)) return CVM_UNBOUND;
    return sre_do_match(vm, args[0], args[1], pos, endpos, mode);
}

static CvmValue sre_m_match(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return sre_pat_match_impl(vm, args, argc, 1);
}

static CvmValue sre_m_search(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return sre_pat_match_impl(vm, args, argc, 0);
}

static CvmValue sre_m_fullmatch(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return sre_pat_match_impl(vm, args, argc, 2);
}

/* Iterate matches from pos; cb(match_val) -> bool continue. Returns false on error. */
typedef bool (*SreMatchCb)(CvmVM *vm, CvmValue match, void *ctx);

static bool sre_iter_matches(CvmVM *vm, CvmValue pat_val, CvmValue subject, int32_t pos_from,
                             int32_t endpos, SreMatchCb cb, void *ctx) {
    int32_t pos = pos_from;
    CvmSrePattern *pat = (CvmSrePattern *)cvm_as_obj(pat_val);
    (void)pat;
    for (;;) {
        if (pos > endpos) return true;
        CvmValue m = sre_do_match(vm, pat_val, subject, pos, endpos, 0);
        if (m == CVM_UNBOUND) return false;
        if (m == CVM_NONE) return true;
        CvmSreMatch *mm = (CvmSreMatch *)cvm_as_obj(m);
        int32_t ms = mm->spans[0];
        int32_t me = mm->spans[1];
        bool cont = cb(vm, m, ctx);
        cvm_decref(vm, m);
        if (!cont || vm->exc_pending) return cont && !vm->exc_pending;
        pos = (me > ms) ? me : me + 1;
    }
}

typedef struct {
    CvmValue list;
} SreCollectCtx;

static bool sre_collect_cb(CvmVM *vm, CvmValue match, void *vctx) {
    (void)vm;
    SreCollectCtx *c = (SreCollectCtx *)vctx;
    cvm_list_append(vm, (CvmList *)cvm_as_obj(c->list), match);
    return true;
}

static CvmValue sre_m_finditer(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "expected string or bytes-like object");
        return CVM_NONE;
    }
    int32_t pos = 0, endpos = -1;
    if (!sre_parse_pos_args(vm, args, argc, 2, &pos, &endpos)) return CVM_UNBOUND;
    CvmValue ep = sre_resolve_endpos(vm, args[1], endpos);
    int64_t epv = 0;
    (void)cvm_val_as_i64(ep, &epv);
    CvmList *lst = cvm_list_new(vm, 0);
    SreCollectCtx ctx;
    ctx.list = cvm_from_obj((void *)lst);
    if (!sre_iter_matches(vm, args[0], args[1], pos, (int32_t)epv, sre_collect_cb, &ctx)) {
        cvm_decref(vm, ctx.list);
        return CVM_UNBOUND;
    }
    CvmValue it = cvm_get_iter(vm, ctx.list);
    cvm_decref(vm, ctx.list);
    return it;
}

typedef struct {
    CvmSrePattern *pat;
    CvmValue list;
    bool substrict;
} SreFindallCtx;

static bool sre_findall_cb(CvmVM *vm, CvmValue match, void *vctx) {
    SreFindallCtx *c = (SreFindallCtx *)vctx;
    CvmSreMatch *m = (CvmSreMatch *)cvm_as_obj(match);
    char tmp[8];
    const char *bytes = NULL;
    uint32_t nbytes = 0;
    int is_ascii = 1, is_bytes = 0;
    if (!sre_match_subject(m, tmp, &bytes, &nbytes, &is_ascii, &is_bytes)) return false;
    CvmValue item;
    if (c->pat->ngroups == 0) {
        item = sre_group_slice(vm, m, 0, bytes, nbytes, is_bytes, is_ascii);
    } else if (c->pat->ngroups == 1) {
        item = sre_group_slice(vm, m, 1, bytes, nbytes, is_bytes, is_ascii);
        if (item == CVM_NONE) {
            item = is_bytes ? cvm_from_obj((void *)cvm_bytes_new(vm, (const uint8_t *)"", 0))
                            : cvm_string_new(vm, "", 0);
        }
    } else {
        CvmTuple *t = cvm_tuple_new(vm, c->pat->ngroups);
        for (uint32_t g = 1; g <= c->pat->ngroups; g++) {
            CvmValue gv = sre_group_slice(vm, m, g, bytes, nbytes, is_bytes, is_ascii);
            if (gv == CVM_NONE) {
                gv = is_bytes ? cvm_from_obj((void *)cvm_bytes_new(vm, (const uint8_t *)"", 0))
                              : cvm_string_new(vm, "", 0);
            }
            t->items[g - 1] = gv;
        }
        item = cvm_from_obj((void *)t);
    }
    cvm_list_append(vm, (CvmList *)cvm_as_obj(c->list), item);
    cvm_decref(vm, item);
    return true;
}

static CvmValue sre_m_findall(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "expected string or bytes-like object");
        return CVM_NONE;
    }
    int32_t pos = 0, endpos = -1;
    if (!sre_parse_pos_args(vm, args, argc, 2, &pos, &endpos)) return CVM_UNBOUND;
    CvmValue ep = sre_resolve_endpos(vm, args[1], endpos);
    int64_t epv = 0;
    (void)cvm_val_as_i64(ep, &epv);
    CvmSrePattern *pat = (CvmSrePattern *)cvm_as_obj(args[0]);
    CvmList *lst = cvm_list_new(vm, 0);
    SreFindallCtx ctx;
    ctx.pat = pat;
    ctx.list = cvm_from_obj((void *)lst);
    ctx.substrict = false;
    if (!sre_iter_matches(vm, args[0], args[1], pos, (int32_t)epv, sre_findall_cb, &ctx)) {
        cvm_decref(vm, ctx.list);
        return CVM_UNBOUND;
    }
    return ctx.list;
}

/* ---------------- sub / split ---------------- */

typedef struct {
    char *data;
    size_t len;
    size_t cap;
} SreBuf;

static void sbuf_init(SreBuf *b) {
    b->cap = 256;
    b->len = 0;
    b->data = (char *)malloc(b->cap);
    if (!b->data) abort();
}

static void sbuf_putn(SreBuf *b, const char *p, size_t n) {
    if (b->len + n > b->cap) {
        while (b->len + n > b->cap) b->cap *= 2;
        char *nd = (char *)realloc(b->data, b->cap);
        if (!nd) abort();
        b->data = nd;
    }
    if (n) memcpy(b->data + b->len, p, n);
    b->len += n;
}

static void sbuf_put_cp_bytes(SreBuf *b, const char *bytes, uint32_t byte_lo, uint32_t byte_hi) {
    if (byte_hi > byte_lo) sbuf_putn(b, bytes + byte_lo, byte_hi - byte_lo);
    else if (byte_hi == byte_lo) { /* empty */ }
}

/* Append the text of match m span [g0] sliced by cp range via byte offsets. */
static void sbuf_put_span(SreBuf *b, CvmSreMatch *m, const char *bytes, uint32_t nbytes,
                          int is_ascii, int32_t cp_lo, int32_t cp_hi) {
    if (cp_lo < 0 || cp_hi < cp_lo) return;
    uint32_t blo, bhi;
    if (is_ascii) {
        blo = (uint32_t)cp_lo;
        bhi = (uint32_t)cp_hi;
    } else {
        SreText t;
        t.bytes = bytes;
        t.nbytes = nbytes;
        t.ncps = 0;
        t.cps = NULL;
        t.is_ascii = 0;
        t.is_bytes = 0;
        t.owned_cps = NULL;
        blo = sre_text_byte_at_cp(&t, (uint32_t)cp_lo);
        bhi = sre_text_byte_at_cp(&t, (uint32_t)cp_hi);
    }
    if (bhi > nbytes) bhi = nbytes;
    if (blo > bhi) blo = bhi;
    sbuf_put_cp_bytes(b, bytes, blo, bhi);
    (void)m;
}

/* Expand a replacement template (str/bytes) against match m.
 * Appends to out. Returns false on error (exception set). */
static bool sre_expand_template(CvmVM *vm, CvmSreMatch *m, CvmValue repl, SreBuf *out,
                                const char *bytes, uint32_t nbytes, int is_ascii, int is_bytes) {
    CvmSrePattern *pat = (CvmSrePattern *)cvm_as_obj(m->pattern);
    char rtmp[8];
    const char *rp = NULL;
    uint32_t rlen = 0;
    int r_ascii = 1, r_bytes = 0;
    if (!sre_subject_view(repl, rtmp, &rp, &rlen, &r_ascii, &r_bytes)) {
        cvm_set_exception(vm, "TypeError", "expected string or bytes-like object");
        return false;
    }
    (void)r_ascii;
    uint32_t i = 0;
    while (i < rlen) {
        uint32_t adv = 0;
        uint32_t cp = is_bytes ? (uint8_t)rp[i] : 0;
        if (!is_bytes) {
            cp = sre_utf8_decode(rp + i, rlen - i, &adv);
        } else {
            adv = 1;
        }
        if (cp != '\\') {
            sbuf_putn(out, rp + i, adv);
            i += adv;
            continue;
        }
        /* escape sequence */
        i += adv;
        if (i >= rlen) {
            cvm_set_exception(vm, "PatternError", "bad escape (end of pattern) at position 0");
            return false;
        }
        char e = rp[i];
        i++;
        bool handled = true;
        if (e >= '0' && e <= '9') {
            /* group reference (\1 .. \99) */
            uint64_t gnum = (uint64_t)(e - '0');
            if (i < rlen && rp[i] >= '0' && rp[i] <= '9') {
                uint64_t g2 = gnum * 10 + (uint64_t)(rp[i] - '0');
                if (g2 <= pat->ngroups) {
                    gnum = g2;
                    i++;
                }
            }
            if (gnum > pat->ngroups) {
                char buf[128];
                snprintf(buf, sizeof(buf), "invalid group reference %llu at position 0",
                         (unsigned long long)gnum);
                cvm_set_exception(vm, "PatternError", buf);
                return false;
            }
            int32_t gs = m->spans[gnum * 2];
            int32_t ge = m->spans[gnum * 2 + 1];
            if (gs >= 0 && ge >= gs) {
                sbuf_put_span(out, m, bytes, nbytes, is_ascii || is_bytes, gs, ge);
            }
        } else if (e == 'g') {
            if (i >= rlen || rp[i] != '<') {
                cvm_set_exception(vm, "PatternError", "missing < in replacement template at position 0");
                return false;
            }
            i++;
            uint32_t start = i;
            while (i < rlen && rp[i] != '>') i++;
            if (i >= rlen) {
                cvm_set_exception(vm, "PatternError", "unterminated name in replacement template at position 0");
                return false;
            }
            uint32_t nlen = i - start;
            i++; /* > */
            CvmValue name_val = cvm_string_new(vm, rp + start, nlen);
            uint32_t gidx = 0;
            bool ok = sre_group_index(vm, pat, name_val, &gidx);
            /* also allow numeric \g<1> */
            if (!ok) {
                cvm_clear_exception(vm);
                bool numeric = nlen > 0;
                uint64_t gv = 0;
                for (uint32_t k = 0; k < nlen; k++) {
                    if (rp[start + k] < '0' || rp[start + k] > '9') { numeric = false; break; }
                    gv = gv * 10 + (uint64_t)(rp[start + k] - '0');
                }
                if (numeric && gv <= pat->ngroups) {
                    gidx = (uint32_t)gv;
                    ok = true;
                }
            }
            cvm_decref(vm, name_val);
            if (!ok) return false;
            int32_t gs = m->spans[gidx * 2];
            int32_t ge = m->spans[gidx * 2 + 1];
            if (gs >= 0 && ge >= gs) {
                sbuf_put_span(out, m, bytes, nbytes, is_ascii || is_bytes, gs, ge);
            }
        } else if (e == '\\') {
            sbuf_putn(out, "\\", 1);
        } else {
            handled = false;
        }
        if (!handled) {
            char buf[128];
            snprintf(buf, sizeof(buf), "bad escape \\%c at position 0", e);
            cvm_set_exception(vm, "PatternError", buf);
            return false;
        }
    }
    return true;
}

/* Expand re._parser.parse_template parts list (str literals / int groups)
 * as produced for our _sre.template objects. */
static bool sre_expand_parts(CvmVM *vm, CvmSreMatch *m, CvmValue parts, SreBuf *out,
                             const char *bytes, uint32_t nbytes, int is_ascii, int is_bytes) {
    if (!cvm_is_obj(parts) || cvm_as_obj(parts)->kind != CVM_OBJ_LIST) return false;
    CvmList *lst = (CvmList *)cvm_as_obj(parts);
    for (uint32_t i = 0; i < lst->len; i++) {
        CvmValue item = lst->items[i];
        char tmp[8];
        const char *p = NULL;
        uint32_t len = 0;
        int ia = 1, ib = 0;
        if (sre_subject_view(item, tmp, &p, &len, &ia, &ib)) {
            sbuf_putn(out, p, len);
        } else {
            int64_t g = 0;
            if (!cvm_val_as_i64(item, &g)) return false;
            if (g < 0 || g > (int64_t)m->ngroups) {
                cvm_set_exception(vm, "PatternError", "invalid group reference");
                return false;
            }
            int32_t gs = m->spans[g * 2];
            int32_t ge = m->spans[g * 2 + 1];
            if (gs >= 0 && ge >= gs) {
                sbuf_put_span(out, m, bytes, nbytes, is_ascii || is_bytes, gs, ge);
            }
        }
    }
    return true;
}

typedef struct {
    CvmValue repl;
    bool is_callable;
    bool is_template_obj;
    CvmSrePattern *pat;
    SreBuf out;
    int32_t last_end;
    uint32_t count;
    uint32_t maxcount;
    bool failed;
} SreSubCtx;

static bool sre_sub_cb(CvmVM *vm, CvmValue match, void *vctx) {
    SreSubCtx *c = (SreSubCtx *)vctx;
    CvmSreMatch *m = (CvmSreMatch *)cvm_as_obj(match);
    char tmp[8];
    const char *bytes = NULL;
    uint32_t nbytes = 0;
    int is_ascii = 1, is_bytes = 0;
    if (!sre_match_subject(m, tmp, &bytes, &nbytes, &is_ascii, &is_bytes)) {
        c->failed = true;
        return false;
    }
    int32_t ms = m->spans[0];
    int32_t me = m->spans[1];
    if (c->count >= c->maxcount) {
        /* beyond count: still need to copy the remainder verbatim at end;
         * signal stop iteration but track that tail copy starts at ms. */
        return false;
    }
    sbuf_put_span(&c->out, m, bytes, nbytes, is_ascii || is_bytes, c->last_end, ms);
    c->count++;
    if (c->is_callable) {
        CvmValue args[1] = { match };
        CvmValue r = cvm_call_value(vm, c->repl, args, 1, NULL);
        if (r == CVM_UNBOUND) {
            c->failed = true;
            return false;
        }
        char rtmp[8];
        const char *rp = NULL;
        uint32_t rlen = 0;
        int ra = 1, rb = 0;
        if (!sre_subject_view(r, rtmp, &rp, &rlen, &ra, &rb) || rb != is_bytes) {
            cvm_decref(vm, r);
            cvm_set_exception(vm, "TypeError", "expected string or bytes-like object");
            c->failed = true;
            return false;
        }
        sbuf_putn(&c->out, rp, rlen);
        cvm_decref(vm, r);
    } else if (c->is_template_obj) {
        CvmSrePattern *tp = (CvmSrePattern *)cvm_as_obj(c->repl);
        if (!sre_expand_parts(vm, m, tp->indexgroup, &c->out, bytes, nbytes, is_ascii, is_bytes)) {
            c->failed = true;
            return false;
        }
    } else {
        if (!sre_expand_template(vm, m, c->repl, &c->out, bytes, nbytes, is_ascii, is_bytes)) {
            c->failed = true;
            return false;
        }
    }
    c->last_end = me;
    return true;
}

static CvmValue sre_sub_common(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw, int want_n) {
    (void)kw;
    if (argc < 3) {
        cvm_set_exception(vm, "TypeError", "expected string or bytes-like object");
        return CVM_NONE;
    }
    CvmValue repl = args[1];
    CvmValue subject = args[2];
    uint32_t maxcount = 0xFFFFFFFFu;
    if (argc >= 4) {
        int64_t v = 0;
        if (cvm_val_as_i64(args[3], &v) && v > 0) maxcount = (uint32_t)v;
        else if (cvm_val_as_i64(args[3], &v) && v == 0) maxcount = 0xFFFFFFFFu;
    }
    CvmSrePattern *pat = (CvmSrePattern *)cvm_as_obj(args[0]);
    char tmp[8];
    const char *bytes = NULL;
    uint32_t nbytes = 0;
    int is_ascii = 1, is_bytes = 0;
    if (!sre_subject_view(subject, tmp, &bytes, &nbytes, &is_ascii, &is_bytes)) {
        cvm_set_exception(vm, "TypeError", "expected string or bytes-like object");
        return CVM_UNBOUND;
    }
    if (pat->is_bytes && !is_bytes) {
        cvm_set_exception(vm, "TypeError", "cannot use a bytes pattern on a string-like object");
        return CVM_UNBOUND;
    }
    if (!pat->is_bytes && is_bytes) {
        cvm_set_exception(vm, "TypeError", "cannot use a string pattern on a bytes-like object");
        return CVM_UNBOUND;
    }
    SreSubCtx ctx;
    memset(&ctx, 0, sizeof(ctx));
    ctx.repl = repl;
    ctx.pat = pat;
    ctx.last_end = 0;
    ctx.count = 0;
    ctx.maxcount = maxcount;
    ctx.failed = false;
    sbuf_init(&ctx.out);
    if (cvm_is_obj(repl) && cvm_as_obj(repl)->kind == CVM_OBJ_SRE_PATTERN &&
        ((CvmSrePattern *)cvm_as_obj(repl))->code == NULL) {
        ctx.is_template_obj = true;
    } else {
        /* callable if not str/bytes */
        char t2[8];
        const char *p2 = NULL;
        uint32_t l2 = 0;
        int ia = 1, ib = 0;
        ctx.is_callable = !sre_subject_view(repl, t2, &p2, &l2, &ia, &ib);
    }
    int32_t total_cps;
    if (is_ascii || is_bytes) {
        total_cps = (int32_t)nbytes;
    } else {
        uint32_t ncps = 0, i2 = 0;
        while (i2 < nbytes) {
            uint32_t adv = 0;
            (void)sre_utf8_decode(bytes + i2, nbytes - i2, &adv);
            i2 += adv;
            ncps++;
        }
        total_cps = (int32_t)ncps;
    }
    bool ok = sre_iter_matches(vm, args[0], subject, 0, total_cps, sre_sub_cb, &ctx);
    (void)ok; /* false also means count-limit stop (not an error) */
    if (ctx.failed || vm->exc_pending) {
        free(ctx.out.data);
        return CVM_UNBOUND;
    }
    sbuf_put_span(&ctx.out, NULL, bytes, nbytes, is_ascii || is_bytes, ctx.last_end, total_cps);
    CvmValue res;
    if (is_bytes) {
        res = cvm_from_obj((void *)cvm_bytes_new(vm, (const uint8_t *)ctx.out.data, (uint32_t)ctx.out.len));
    } else {
        res = cvm_string_new(vm, ctx.out.data, (uint32_t)ctx.out.len);
    }
    free(ctx.out.data);
    if (want_n) {
        CvmTuple *t = cvm_tuple_new(vm, 2);
        t->items[0] = res;
        t->items[1] = cvm_from_smi((int64_t)ctx.count);
        return cvm_from_obj((void *)t);
    }
    return res;
}

static CvmValue sre_m_sub(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return sre_sub_common(vm, args, argc, kw, 0);
}

static CvmValue sre_m_subn(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return sre_sub_common(vm, args, argc, kw, 1);
}

static CvmValue sre_m_prefixmatch(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return sre_pat_match_impl(vm, args, argc, 1);
}

typedef struct {
    CvmValue list;
    CvmSrePattern *pat;
    int32_t last_end;
    uint32_t maxsplit;
    uint32_t splits;
} SreSplitCtx;

static bool sre_split_cb(CvmVM *vm, CvmValue match, void *vctx) {
    SreSplitCtx *c = (SreSplitCtx *)vctx;
    if (c->splits >= c->maxsplit) return false;
    CvmSreMatch *m = (CvmSreMatch *)cvm_as_obj(match);
    char tmp[8];
    const char *bytes = NULL;
    uint32_t nbytes = 0;
    int is_ascii = 1, is_bytes = 0;
    if (!sre_match_subject(m, tmp, &bytes, &nbytes, &is_ascii, &is_bytes)) return false;
    int32_t ms = m->spans[0];
    int32_t me = m->spans[1];
    /* Skip empty match adjacent to previous match end (CPython split rule):
     * an empty match at the very start or right after a previous split point
     * is not a separator (handled by advancing in iter loop); here matches
     * arrive pre-filtered by sre_iter_matches advancement, so always split. */
    CvmValue head = sre_group_slice(vm, m, 0, bytes, nbytes, is_bytes, is_ascii);
    (void)head;
    /* head segment text[last_end:ms] */
    SreText t;
    t.bytes = bytes;
    t.nbytes = nbytes;
    t.ncps = 0;
    t.cps = NULL;
    t.is_ascii = is_ascii || is_bytes;
    t.is_bytes = is_bytes;
    t.owned_cps = NULL;
    uint32_t blo = (is_ascii || is_bytes) ? (uint32_t)c->last_end
                                         : sre_text_byte_at_cp(&t, (uint32_t)c->last_end);
    uint32_t bhi = (is_ascii || is_bytes) ? (uint32_t)ms : sre_text_byte_at_cp(&t, (uint32_t)ms);
    if (bhi > nbytes) bhi = nbytes;
    if (blo > bhi) blo = bhi;
    CvmValue seg = is_bytes ? cvm_from_obj((void *)cvm_bytes_new(vm, (const uint8_t *)(bytes + blo), bhi - blo))
                            : cvm_string_new(vm, bytes + blo, bhi - blo);
    cvm_list_append(vm, (CvmList *)cvm_as_obj(c->list), seg);
    cvm_decref(vm, seg);
    for (uint32_t g = 1; g <= c->pat->ngroups; g++) {
        CvmValue gv = sre_group_slice(vm, m, g, bytes, nbytes, is_bytes, is_ascii);
        cvm_list_append(vm, (CvmList *)cvm_as_obj(c->list), gv);
        cvm_decref(vm, gv);
    }
    c->splits++;
    c->last_end = me;
    return true;
}

static CvmValue sre_m_split(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "expected string or bytes-like object");
        return CVM_NONE;
    }
    int32_t maxsplit_v = 0;
    if (argc >= 3) {
        int64_t v = 0;
        if (cvm_val_as_i64(args[2], &v)) maxsplit_v = (int32_t)v;
    }
    CvmSrePattern *pat = (CvmSrePattern *)cvm_as_obj(args[0]);
    char tmp[8];
    const char *bytes = NULL;
    uint32_t nbytes = 0;
    int is_ascii = 1, is_bytes = 0;
    if (!sre_subject_view(args[1], tmp, &bytes, &nbytes, &is_ascii, &is_bytes)) {
        cvm_set_exception(vm, "TypeError", "expected string or bytes-like object");
        return CVM_UNBOUND;
    }
    if (pat->is_bytes && !is_bytes) {
        cvm_set_exception(vm, "TypeError", "cannot use a bytes pattern on a string-like object");
        return CVM_UNBOUND;
    }
    if (!pat->is_bytes && is_bytes) {
        cvm_set_exception(vm, "TypeError", "cannot use a string pattern on a bytes-like object");
        return CVM_UNBOUND;
    }
    int32_t total_cps;
    if (is_ascii || is_bytes) {
        total_cps = (int32_t)nbytes;
    } else {
        uint32_t ncps = 0, i2 = 0;
        while (i2 < nbytes) {
            uint32_t adv = 0;
            (void)sre_utf8_decode(bytes + i2, nbytes - i2, &adv);
            i2 += adv;
            ncps++;
        }
        total_cps = (int32_t)ncps;
    }
    CvmList *lst = cvm_list_new(vm, 0);
    SreSplitCtx ctx;
    memset(&ctx, 0, sizeof(ctx));
    ctx.list = cvm_from_obj((void *)lst);
    ctx.pat = pat;
    ctx.maxsplit = (maxsplit_v <= 0) ? 0xFFFFFFFFu : (uint32_t)maxsplit_v;
    ctx.splits = 0;
    ctx.last_end = 0;
    bool ok = sre_iter_matches(vm, args[0], args[1], 0, total_cps, sre_split_cb, &ctx);
    (void)ok;
    if (vm->exc_pending) {
        cvm_decref(vm, ctx.list);
        return CVM_UNBOUND;
    }
    /* tail */
    {
        SreText t;
        t.bytes = bytes;
        t.nbytes = nbytes;
        t.ncps = 0;
        t.cps = NULL;
        t.is_ascii = is_ascii || is_bytes;
        t.is_bytes = is_bytes;
        t.owned_cps = NULL;
        uint32_t blo = (is_ascii || is_bytes) ? (uint32_t)ctx.last_end
                                             : sre_text_byte_at_cp(&t, (uint32_t)ctx.last_end);
        if (blo > nbytes) blo = nbytes;
        CvmValue tail = is_bytes
                            ? cvm_from_obj((void *)cvm_bytes_new(vm, (const uint8_t *)(bytes + blo), nbytes - blo))
                            : cvm_string_new(vm, bytes + blo, nbytes - blo);
        cvm_list_append(vm, lst, tail);
        cvm_decref(vm, tail);
    }
    return ctx.list;
}

/* ---------------- Scanner ---------------- */

static CvmValue sre_scanner_run(CvmVM *vm, CvmSreScanner *sc, int mode) {
    CvmValue m = sre_do_match(vm, sc->pattern, sc->string, sc->pos, sc->endpos, mode);
    if (m != CVM_NONE && m != CVM_UNBOUND && cvm_is_obj(m)) {
        CvmSreMatch *mm = (CvmSreMatch *)cvm_as_obj(m);
        sc->pos = mm->spans[1];
    }
    return m;
}

static CvmValue sre_scan_m_search(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    CvmSreScanner *sc = (CvmSreScanner *)cvm_as_obj(args[0]);
    return sre_scanner_run(vm, sc, 0);
}

static CvmValue sre_scan_m_match(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    CvmSreScanner *sc = (CvmSreScanner *)cvm_as_obj(args[0]);
    return sre_scanner_run(vm, sc, 1);
}

static CvmValue sre_m_scanner(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "expected string or bytes-like object");
        return CVM_NONE;
    }
    int32_t pos = 0, endpos = -1;
    if (!sre_parse_pos_args(vm, args, argc, 2, &pos, &endpos)) return CVM_UNBOUND;
    CvmSreScanner *sc = (CvmSreScanner *)sre_gc_new(vm, sizeof(CvmSreScanner), CVM_OBJ_SRE_SCANNER);
    cvm_incref(args[0]);
    cvm_incref(args[1]);
    sc->pattern = args[0];
    sc->string = args[1];
    sc->pos = pos;
    CvmValue ep = sre_resolve_endpos(vm, args[1], endpos);
    int64_t epv = 0;
    (void)cvm_val_as_i64(ep, &epv);
    sc->endpos = (int32_t)epv;
    return cvm_from_obj((void *)sc);
}

static CvmValue sre_m_reduce(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    (void)argc;
    if (argc < 1) return CVM_NONE;
    CvmSrePattern *pat = (CvmSrePattern *)cvm_as_obj(args[0]);
    CvmValue mod_name = cvm_string_new(vm, "re", 2);
    CvmValue compile_fn = CVM_UNBOUND;
    if (vm->modules != NULL) {
        CvmValue modv = CVM_UNBOUND;
        if (cvm_dict_get(vm->modules, mod_name, &modv)) {
            CvmValue k = cvm_string_new(vm, "compile", 7);
            compile_fn = cvm_getattr(vm, modv, k);
            cvm_decref(vm, k);
        }
    }
    cvm_decref(vm, mod_name);
    if (compile_fn == CVM_UNBOUND || vm->exc_pending) {
        cvm_clear_exception(vm);
        cvm_set_exception(vm, "TypeError", "cannot pickle pattern");
        return CVM_UNBOUND;
    }
    CvmTuple *argt = cvm_tuple_new(vm, 2);
    if (pat->pattern_str == CVM_UNBOUND) {
        cvm_incref(CVM_NONE);
        argt->items[0] = CVM_NONE;
    } else {
        cvm_incref(pat->pattern_str);
        argt->items[0] = pat->pattern_str;
    }
    argt->items[1] = cvm_from_smi((int64_t)pat->flags);
    CvmTuple *pair = cvm_tuple_new(vm, 2);
    pair->items[0] = compile_fn;
    pair->items[1] = cvm_from_obj((void *)argt);
    cvm_decref(vm, cvm_from_obj((void *)argt));
    return cvm_from_obj((void *)pair);
}

/* ---------------- Match methods ---------------- */

static CvmValue sre_m_group(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    CvmSreMatch *m = (CvmSreMatch *)cvm_as_obj(args[0]);
    CvmSrePattern *pat = (CvmSrePattern *)cvm_as_obj(m->pattern);
    char tmp[8];
    const char *bytes = NULL;
    uint32_t nbytes = 0;
    int is_ascii = 1, is_bytes = 0;
    if (!sre_match_subject(m, tmp, &bytes, &nbytes, &is_ascii, &is_bytes)) return CVM_NONE;
    if (argc == 1) {
        return sre_group_slice(vm, m, 0, bytes, nbytes, is_bytes, is_ascii);
    }
    if (argc == 2) {
        uint32_t gidx = 0;
        if (!sre_group_index(vm, pat, args[1], &gidx)) return CVM_UNBOUND;
        return sre_group_slice(vm, m, gidx, bytes, nbytes, is_bytes, is_ascii);
    }
    CvmTuple *t = cvm_tuple_new(vm, (argc - 1));
    for (uint32_t i = 1; i < argc; i++) {
        uint32_t gidx = 0;
        if (!sre_group_index(vm, pat, args[i], &gidx)) {
            cvm_decref(vm, cvm_from_obj((void *)t));
            return CVM_UNBOUND;
        }
        t->items[i - 1] = sre_group_slice(vm, m, gidx, bytes, nbytes, is_bytes, is_ascii);
    }
    return cvm_from_obj((void *)t);
}

static CvmValue sre_m_groups(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    CvmSreMatch *m = (CvmSreMatch *)cvm_as_obj(args[0]);
    CvmSrePattern *pat = (CvmSrePattern *)cvm_as_obj(m->pattern);
    CvmValue dflt = (argc >= 2) ? args[1] : CVM_NONE;
    char tmp[8];
    const char *bytes = NULL;
    uint32_t nbytes = 0;
    int is_ascii = 1, is_bytes = 0;
    if (!sre_match_subject(m, tmp, &bytes, &nbytes, &is_ascii, &is_bytes)) return CVM_NONE;
    CvmTuple *t = cvm_tuple_new(vm, pat->ngroups);
    for (uint32_t g = 1; g <= pat->ngroups; g++) {
        CvmValue gv = sre_group_slice(vm, m, g, bytes, nbytes, is_bytes, is_ascii);
        if (gv == CVM_NONE) {
            cvm_incref(dflt);
            gv = dflt;
        }
        t->items[g - 1] = gv;
    }
    return cvm_from_obj((void *)t);
}

static CvmValue sre_m_groupdict(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_NONE;
    CvmSreMatch *m = (CvmSreMatch *)cvm_as_obj(args[0]);
    CvmSrePattern *pat = (CvmSrePattern *)cvm_as_obj(m->pattern);
    CvmValue dflt = (argc >= 2) ? args[1] : CVM_NONE;
    char tmp[8];
    const char *bytes = NULL;
    uint32_t nbytes = 0;
    int is_ascii = 1, is_bytes = 0;
    if (!sre_match_subject(m, tmp, &bytes, &nbytes, &is_ascii, &is_bytes)) return CVM_NONE;
    CvmDict *d = cvm_dict_new(vm, 8);
    if (pat->groupindex != CVM_UNBOUND && cvm_is_obj(pat->groupindex) &&
        cvm_as_obj(pat->groupindex)->kind == CVM_OBJ_DICT) {
        CvmDict *gd = (CvmDict *)cvm_as_obj(pat->groupindex);
        uint32_t n = cvm_dict_nentries(gd);
        for (uint32_t idx = 0; idx < n; idx++) {
            CvmValue k = CVM_UNBOUND, gv_v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(gd, idx, &k, &gv_v)) continue;
            int64_t gnum = 0;
            if (!cvm_val_as_i64(gv_v, &gnum)) continue;
            CvmValue gv = sre_group_slice(vm, m, (uint32_t)gnum, bytes, nbytes, is_bytes, is_ascii);
            if (gv == CVM_NONE) {
                cvm_incref(dflt);
                gv = dflt;
            }
            cvm_dict_set(vm, d, k, gv);
            cvm_decref(vm, gv);
        }
    }
    return cvm_from_obj((void *)d);
}

static CvmValue sre_m_span_impl(CvmVM *vm, const CvmValue *args, uint32_t argc, int which) {
    (void)which;
    if (argc < 1) return CVM_NONE;
    CvmSreMatch *m = (CvmSreMatch *)cvm_as_obj(args[0]);
    CvmSrePattern *pat = (CvmSrePattern *)cvm_as_obj(m->pattern);
    uint32_t gidx = 0;
    if (argc >= 2 && !sre_group_index(vm, pat, args[1], &gidx)) return CVM_UNBOUND;
    int32_t gs = m->spans[gidx * 2];
    int32_t ge = m->spans[gidx * 2 + 1];
    if (which == 0) return cvm_from_smi((int64_t)gs);
    if (which == 1) return cvm_from_smi((int64_t)ge);
    CvmTuple *t = cvm_tuple_new(vm, 2);
    t->items[0] = cvm_from_smi((int64_t)gs);
    t->items[1] = cvm_from_smi((int64_t)ge);
    return cvm_from_obj((void *)t);
}

static CvmValue sre_m_start(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return sre_m_span_impl(vm, args, argc, 0);
}

static CvmValue sre_m_end(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return sre_m_span_impl(vm, args, argc, 1);
}

static CvmValue sre_m_span(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    return sre_m_span_impl(vm, args, argc, 2);
}

static CvmValue sre_m_expand(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "expected string or bytes-like object");
        return CVM_NONE;
    }
    CvmSreMatch *m = (CvmSreMatch *)cvm_as_obj(args[0]);
    char tmp[8];
    const char *bytes = NULL;
    uint32_t nbytes = 0;
    int is_ascii = 1, is_bytes = 0;
    if (!sre_match_subject(m, tmp, &bytes, &nbytes, &is_ascii, &is_bytes)) return CVM_NONE;
    SreBuf out;
    sbuf_init(&out);
    if (!sre_expand_template(vm, m, args[1], &out, bytes, nbytes, is_ascii, is_bytes)) {
        free(out.data);
        return CVM_UNBOUND;
    }
    CvmValue res = is_bytes
                       ? cvm_from_obj((void *)cvm_bytes_new(vm, (const uint8_t *)out.data, (uint32_t)out.len))
                       : cvm_string_new(vm, out.data, (uint32_t)out.len);
    free(out.data);
    return res;
}

static CvmValue sre_m_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) return CVM_NONE;
    CvmSreMatch *m = (CvmSreMatch *)cvm_as_obj(args[0]);
    CvmSrePattern *pat = (CvmSrePattern *)cvm_as_obj(m->pattern);
    CvmValue key = args[1];
    int64_t iv = 0;
    uint32_t gidx = 0;
    if (cvm_val_as_i64(key, &iv)) {
        int64_t g = iv;
        if (g < 0 || g > (int64_t)pat->ngroups) {
            cvm_set_exception(vm, "IndexError", "no such group");
            return CVM_UNBOUND;
        }
        gidx = (uint32_t)g;
    } else if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
        cvm_set_exception(vm, "TypeError", "'slice' object is not subscriptable");
        return CVM_UNBOUND;
    } else {
        if (!sre_group_index(vm, pat, key, &gidx)) return CVM_UNBOUND;
    }
    char tmp[8];
    const char *bytes = NULL;
    uint32_t nbytes = 0;
    int is_ascii = 1, is_bytes = 0;
    if (!sre_match_subject(m, tmp, &bytes, &nbytes, &is_ascii, &is_bytes)) return CVM_NONE;
    return sre_group_slice(vm, m, gidx, bytes, nbytes, is_bytes, is_ascii);
}

static CvmValue sre_m_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return cvm_string_new(vm, "<re.Match object>", 17);
    CvmSreMatch *m = (CvmSreMatch *)cvm_as_obj(args[0]);
    CvmValue whole = sre_m_group(vm, args, 1, NULL);
    CvmValue wr = cvm_val_to_repr(vm, whole);
    cvm_decref(vm, whole);
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    char buf[512];
    const char *match_s = "";
    uint32_t match_len = 0;
    if (cvm_str_view(wr, tmp, &p, &len)) {
        match_s = p;
        match_len = len;
    }
    int n = snprintf(buf, sizeof(buf), "<re.Match object; span=(%d, %d), match=%.*s>",
                     (int)m->spans[0], (int)m->spans[1], (int)(match_len < 400 ? match_len : 400), match_s);
    cvm_decref(vm, wr);
    return cvm_string_new(vm, buf, (uint32_t)n);
}

/* ---------------- _sre.compile / template / case helpers ---------------- */

static CvmValue sre_p_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return cvm_string_new(vm, "re.compile('')", 14);
    CvmSrePattern *p = (CvmSrePattern *)cvm_as_obj(args[0]);
    CvmValue pr = cvm_val_to_repr(vm, p->pattern_str == CVM_UNBOUND ? CVM_NONE : p->pattern_str);
    char tmp[8];
    const char *ps = NULL;
    uint32_t pl = 0;
    if (!cvm_str_view(pr, tmp, &ps, &pl)) {
        cvm_decref(vm, pr);
        ps = "''"; pl = 2;
    }
    static const struct { uint32_t bit; const char *name; } flag_names[] = {
        {1U, "TEMPLATE"}, {2U, "IGNORECASE"}, {4U, "LOCALE"}, {8U, "MULTILINE"},
        {16U, "DOTALL"}, {64U, "VERBOSE"}, {128U, "DEBUG"}, {256U, "ASCII"},
    };
    char fbuf[160];
    uint32_t fpos = 0;
    uint32_t flags = p->flags & ~32U;
    for (size_t i = 0; i < sizeof(flag_names) / sizeof(flag_names[0]); i++) {
        if (flags & flag_names[i].bit) {
            int n = snprintf(fbuf + fpos, sizeof(fbuf) - fpos, "%sre.%s",
                             fpos == 0 ? "" : "|", flag_names[i].name);
            if (n > 0 && (size_t)n < sizeof(fbuf) - fpos) fpos += (uint32_t)n;
        }
    }
    size_t total = 11U + pl + (fpos ? 2U + fpos : 0U) + 2U;
    char *buf = (char *)malloc(total);
    if (!buf) abort();
    uint32_t out = 0;
    memcpy(buf, "re.compile(", 11); out += 11;
    memcpy(buf + out, ps, pl); out += pl;
    if (fpos) {
        buf[out++] = ','; buf[out++] = ' ';
        memcpy(buf + out, fbuf, fpos); out += fpos;
    }
    buf[out++] = ')';
    CvmValue res = cvm_string_new(vm, buf, out);
    free(buf);
    cvm_decref(vm, pr);
    return res;
}

static void sre_ensure_types(CvmVM *vm) {
    if (vm->type_sre_pattern == NULL) {
        vm->type_sre_pattern = sre_make_type(vm, "Pattern");
        sre_reg_method(vm, vm->type_sre_pattern, "match", sre_m_match);
        sre_reg_method(vm, vm->type_sre_pattern, "search", sre_m_search);
        sre_reg_method(vm, vm->type_sre_pattern, "fullmatch", sre_m_fullmatch);
        sre_reg_method(vm, vm->type_sre_pattern, "finditer", sre_m_finditer);
        sre_reg_method(vm, vm->type_sre_pattern, "findall", sre_m_findall);
        sre_reg_method(vm, vm->type_sre_pattern, "sub", sre_m_sub);
        sre_reg_method(vm, vm->type_sre_pattern, "subn", sre_m_subn);
        sre_reg_method(vm, vm->type_sre_pattern, "prefixmatch", sre_m_prefixmatch);
        sre_reg_method(vm, vm->type_sre_pattern, "split", sre_m_split);
        sre_reg_method(vm, vm->type_sre_pattern, "scanner", sre_m_scanner);
        sre_reg_method(vm, vm->type_sre_pattern, "__reduce__", sre_m_reduce);
        sre_reg_method(vm, vm->type_sre_pattern, "__getstate__", sre_m_reduce);
        sre_reg_method(vm, vm->type_sre_pattern, "__repr__", sre_p_repr);
    }
    if (vm->type_sre_match == NULL) {
        vm->type_sre_match = sre_make_type(vm, "Match");
        sre_reg_method(vm, vm->type_sre_match, "group", sre_m_group);
        sre_reg_method(vm, vm->type_sre_match, "groups", sre_m_groups);
        sre_reg_method(vm, vm->type_sre_match, "groupdict", sre_m_groupdict);
        sre_reg_method(vm, vm->type_sre_match, "start", sre_m_start);
        sre_reg_method(vm, vm->type_sre_match, "end", sre_m_end);
        sre_reg_method(vm, vm->type_sre_match, "span", sre_m_span);
        sre_reg_method(vm, vm->type_sre_match, "expand", sre_m_expand);
        sre_reg_method(vm, vm->type_sre_match, "__getitem__", sre_m_getitem);
        sre_reg_method(vm, vm->type_sre_match, "__repr__", sre_m_repr);
    }
    if (vm->type_sre_scanner == NULL) {
        vm->type_sre_scanner = sre_make_type(vm, "Scanner");
        sre_reg_method(vm, vm->type_sre_scanner, "search", sre_scan_m_search);
        sre_reg_method(vm, vm->type_sre_scanner, "match", sre_scan_m_match);
    }
}

static CvmValue sre_fn_compile(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 6) {
        cvm_set_exception(vm, "TypeError", "compile() takes at least 6 arguments");
        return CVM_UNBOUND;
    }
    sre_ensure_types(vm);
    CvmValue code_val = args[2];
    if (!cvm_is_obj(code_val) || cvm_as_obj(code_val)->kind != CVM_OBJ_LIST) {
        cvm_set_exception(vm, "TypeError", "code must be a list");
        return CVM_UNBOUND;
    }
    CvmList *cl = (CvmList *)cvm_as_obj(code_val);
    uint32_t ncode = cl->len;
    uint32_t *code = (uint32_t *)malloc((ncode ? ncode : 1) * sizeof(uint32_t));
    if (!code) abort();
    for (uint32_t i = 0; i < ncode; i++) {
        int64_t v = 0;
        if (!cvm_val_as_i64(cl->items[i], &v) || v < 0 || v > 0xFFFFFFFFLL) {
            free(code);
            cvm_set_exception(vm, "TypeError", "code entries must be unsigned integers");
            return CVM_UNBOUND;
        }
        code[i] = (uint32_t)v;
    }
    int64_t flags_v = 0, ngroups_v = 0;
    (void)cvm_val_as_i64(args[1], &flags_v);
    (void)cvm_val_as_i64(args[3], &ngroups_v);
    CvmSrePattern *pat = (CvmSrePattern *)sre_gc_new(vm, sizeof(CvmSrePattern), CVM_OBJ_SRE_PATTERN);
    pat->code = code;
    pat->code_len = ncode;
    pat->flags = (uint32_t)flags_v;
    pat->ngroups = (uint32_t)ngroups_v;
    pat->pattern_str = args[0];
    cvm_incref(args[0]);
    pat->groupindex = (args[4] == CVM_UNBOUND) ? CVM_NONE : args[4];
    if (pat->groupindex != CVM_UNBOUND) cvm_incref(args[4]);
    pat->indexgroup = (args[5] == CVM_UNBOUND) ? CVM_NONE : args[5];
    if (pat->indexgroup != CVM_UNBOUND) cvm_incref(args[5]);
    pat->is_bytes = 0;
    if (cvm_is_obj(args[0])) {
        uint8_t pk = cvm_as_obj(args[0])->kind;
        pat->is_bytes = (pk == CVM_OBJ_BYTES || pk == CVM_OBJ_BYTEARRAY || pk == CVM_OBJ_MEMORYVIEW) ? 1 : 0;
    }
    /* Parse INFO block. */
    pat->info_mask = 0;
    if (ncode >= 5 && code[0] == SRE_INFO) {
        uint32_t skip = code[1];
        pat->info_mask = code[2];
        pat->info_lo = code[3];
        pat->info_hi = code[4];
        uint32_t block_end = 1 + skip;
        if (block_end > ncode) block_end = ncode;
        if ((pat->info_mask & 1) != 0 && ncode >= 7) {
            uint32_t plen = code[5];
            uint32_t pskip = code[6];
            pat->info_prefix_len = plen;
            pat->info_prefix_skip = pskip;
            if (plen > 0 && 7 + plen <= ncode) {
                pat->info_prefix = (uint32_t *)malloc(plen * sizeof(uint32_t));
                if (pat->info_prefix) {
                    memcpy(pat->info_prefix, code + 7, plen * sizeof(uint32_t));
                }
                if (7 + plen + plen <= ncode) {
                    pat->info_overlap = (int32_t *)malloc(plen * sizeof(int32_t));
                    if (pat->info_overlap) {
                        for (uint32_t i = 0; i < plen; i++) {
                            pat->info_overlap[i] = (int32_t)code[7 + plen + i];
                        }
                    }
                }
            }
        } else if ((pat->info_mask & 4) != 0 && block_end > 5) {
            uint32_t clen = block_end - 5;
            pat->info_charset = (uint32_t *)malloc(clen * sizeof(uint32_t));
            if (pat->info_charset) {
                memcpy(pat->info_charset, code + 5, clen * sizeof(uint32_t));
                pat->info_charset_len = clen;
                for (uint32_t cp = 0; cp < 256U; cp++) {
                    if (sre_charset_test_one(pat->info_charset, cp)) {
                        pat->info_ascii_bits[cp >> 6] |= 1ULL << (cp & 63U);
                    }
                }
                pat->info_ascii_bits_valid = 1;
            }
        }
    }
    sre_compile_branch_masks(pat);
    return cvm_from_obj((void *)pat);
}

static CvmValue sre_fn_template(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "template() takes exactly 2 arguments");
        return CVM_UNBOUND;
    }
    sre_ensure_types(vm);
    CvmSrePattern *t = (CvmSrePattern *)sre_gc_new(vm, sizeof(CvmSrePattern), CVM_OBJ_SRE_PATTERN);
    t->code = NULL;
    t->code_len = 0;
    t->pattern_str = args[0];
    cvm_incref(args[0]);
    t->indexgroup = args[1];
    cvm_incref(args[1]);
    t->groupindex = CVM_NONE;
    t->is_bytes = 0;
    if (cvm_is_obj(args[0])) {
        uint8_t pk = cvm_as_obj(args[0])->kind;
        t->is_bytes = (pk == CVM_OBJ_BYTES || pk == CVM_OBJ_BYTEARRAY || pk == CVM_OBJ_MEMORYVIEW) ? 1 : 0;
    }
    return cvm_from_obj((void *)t);
}

static bool sre_arg_cp(CvmVM *vm, CvmValue v, uint32_t *out, bool *was_str) {
    *was_str = false;
    int64_t iv = 0;
    if (cvm_val_as_i64(v, &iv)) {
        *out = (uint32_t)iv;
        return true;
    }
    char tmp[8];
    const char *p = NULL;
    uint32_t len = 0;
    if (cvm_str_view(v, tmp, &p, &len)) {
        uint32_t adv = 1;
        *out = sre_utf8_decode(p, len, &adv);
        *was_str = true;
        return true;
    }
    (void)vm;
    return false;
}

static CvmValue sre_case_wrap(CvmVM *vm, CvmValue orig, uint32_t result, bool was_str) {
    (void)orig;
    if (!was_str) {
        return cvm_from_smi((int64_t)result);
    }
    /* single-codepoint string */
    char buf[4];
    uint32_t n = 0;
    uint32_t cp = result;
    if (cp < 0x80) {
        buf[n++] = (char)cp;
    } else if (cp < 0x800) {
        buf[n++] = (char)(0xC0 | (cp >> 6));
        buf[n++] = (char)(0x80 | (cp & 0x3F));
    } else if (cp < 0x10000) {
        buf[n++] = (char)(0xE0 | (cp >> 12));
        buf[n++] = (char)(0x80 | ((cp >> 6) & 0x3F));
        buf[n++] = (char)(0x80 | (cp & 0x3F));
    } else {
        buf[n++] = (char)(0xF0 | (cp >> 18));
        buf[n++] = (char)(0x80 | ((cp >> 12) & 0x3F));
        buf[n++] = (char)(0x80 | ((cp >> 6) & 0x3F));
        buf[n++] = (char)(0x80 | (cp & 0x3F));
    }
    return cvm_string_new(vm, buf, n);
}

static CvmValue sre_fn_ascii_iscased(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    uint32_t cp = 0;
    bool was = false;
    if (argc < 1 || !sre_arg_cp(vm, args[0], &cp, &was)) return CVM_FALSE;
    bool r = (cp >= 'A' && cp <= 'Z') || (cp >= 'a' && cp <= 'z');
    return r ? CVM_TRUE : CVM_FALSE;
}

static CvmValue sre_fn_unicode_iscased(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    uint32_t cp = 0;
    bool was = false;
    if (argc < 1 || !sre_arg_cp(vm, args[0], &cp, &was)) return CVM_FALSE;
    bool r = (cp >= 'A' && cp <= 'Z') || (cp >= 'a' && cp <= 'z') ||
             (cp >= 0xC0 && cp <= 0xFF && cp != 0xD7 && cp != 0xF7) ||
             (cp >= 0x100 && cp < 0x2FFF && sre_uni_is_word(cp) && !sre_uni_is_digit(cp) && cp != 0xB5) ||
             cp == 0xB5;
    return r ? CVM_TRUE : CVM_FALSE;
}

static CvmValue sre_fn_ascii_tolower(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    uint32_t cp = 0;
    bool was = false;
    if (argc < 1 || !sre_arg_cp(vm, args[0], &cp, &was)) return args[0];
    cvm_incref(args[0]);
    CvmValue r = sre_case_wrap(vm, args[0], sre_ascii_lower(cp), was);
    cvm_decref(vm, args[0]);
    return r;
}

static CvmValue sre_fn_unicode_tolower(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    uint32_t cp = 0;
    bool was = false;
    if (argc < 1 || !sre_arg_cp(vm, args[0], &cp, &was)) return args[0];
    cvm_incref(args[0]);
    CvmValue r = sre_case_wrap(vm, args[0], sre_uni_lower(cp), was);
    cvm_decref(vm, args[0]);
    return r;
}

static CvmValue sre_fn_getcodesize(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm;
    (void)args;
    (void)argc;
    (void)kw;
    return cvm_from_smi(4);
}

static void sre_mod_set_fn(CvmVM *vm, CvmDict *d, const char *name, CvmNativeFn fn) {
    CvmValue kv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, fn, kv);
    cvm_dict_set(vm, d, kv, cvm_from_obj((void *)bf));
    cvm_decref(vm, cvm_from_obj((void *)bf));
    cvm_decref(vm, kv);
}

static void sre_mod_set_int(CvmVM *vm, CvmDict *d, const char *name, int64_t v) {
    CvmValue kv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    cvm_dict_set(vm, d, kv, cvm_from_smi(v));
    cvm_decref(vm, kv);
}

CvmValue cvm_sre_module_new(CvmVM *vm) {
    sre_ensure_types(vm);
    CvmValue name = cvm_string_new(vm, "_sre", 4);
    CvmModule *mod = cvm_module_new(vm, name);
    CvmDict *d = mod->dict;
    sre_mod_set_int(vm, d, "MAGIC", 20230612);
    sre_mod_set_int(vm, d, "CODESIZE", 4);
    sre_mod_set_int(vm, d, "MAXREPEAT", 4294967295LL);
    sre_mod_set_int(vm, d, "MAXGROUPS", 2147483647LL);
    sre_mod_set_fn(vm, d, "compile", sre_fn_compile);
    sre_mod_set_fn(vm, d, "template", sre_fn_template);
    sre_mod_set_fn(vm, d, "getcodesize", sre_fn_getcodesize);
    sre_mod_set_fn(vm, d, "ascii_iscased", sre_fn_ascii_iscased);
    sre_mod_set_fn(vm, d, "ascii_tolower", sre_fn_ascii_tolower);
    sre_mod_set_fn(vm, d, "unicode_iscased", sre_fn_unicode_iscased);
    sre_mod_set_fn(vm, d, "unicode_tolower", sre_fn_unicode_tolower);
    {
        CvmValue kv = cvm_string_new(vm, "copyright", 9);
        CvmValue cv = cvm_string_new(vm, "Copyright (c) 1998 by Secret Labs AB", 36);
        cvm_dict_set(vm, d, kv, cv);
        cvm_decref(vm, kv);
        cvm_decref(vm, cv);
    }
    cvm_decref(vm, name);
    return cvm_from_obj((void *)mod);
}




