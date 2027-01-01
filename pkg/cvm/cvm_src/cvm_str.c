//go:build cvm && cgo

#include "../cvm_val.h"

#include <ctype.h>
#include <stdio.h>
#include <stdlib.h>

static bool uni_is_nd(uint32_t cp);
static bool utf8_decode_cp(const char *ps, uint32_t ls, uint32_t *io_pos, uint32_t *out_cp);

/* --- Dynamic byte buffer helper --- */

typedef struct StrBuf {
    char  *data;
    size_t len;
    size_t cap;
} StrBuf;

static void sb_init(StrBuf *sb, size_t init_cap) {
    sb->len = 0;
    sb->cap = init_cap > 32 ? init_cap : 32;
    sb->data = (char *)malloc(sb->cap);
    if (!sb->data) abort();
}

static void sb_reserve(StrBuf *sb, size_t extra) {
    if (sb->len + extra <= sb->cap) return;
    size_t nc = sb->cap * 2;
    while (nc < sb->len + extra) nc *= 2;
    sb->data = (char *)realloc(sb->data, nc);
    if (!sb->data) abort();
    sb->cap = nc;
}

static void sb_append(StrBuf *sb, const char *s, size_t n) {
    if (n == 0) return;
    sb_reserve(sb, n);
    memcpy(sb->data + sb->len, s, n);
    sb->len += n;
}

static void sb_append_char(StrBuf *sb, char c) {
    sb_reserve(sb, 1);
    sb->data[sb->len++] = c;
}

static void sb_append_cstr(StrBuf *sb, const char *s) {
    sb_append(sb, s, strlen(s));
}

static CvmValue sb_finish(CvmVM *vm, StrBuf *sb) {
    CvmValue v = cvm_string_new(vm, sb->data, (uint32_t)sb->len);
    free(sb->data);
    sb->data = NULL;
    sb->len = sb->cap = 0;
    return v;
}

static void sb_free(StrBuf *sb) {
    free(sb->data);
    sb->data = NULL;
    sb->len = sb->cap = 0;
}

/* --- Core String View & Comparison --- */

bool cvm_str_view(CvmValue v, char tmp[8], const char **out_ptr, uint32_t *out_len) {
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
        const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(v);
        if (inst->base_val != CVM_UNBOUND) {
            return cvm_str_view(inst->base_val, tmp, out_ptr, out_len);
        }
    }
    return false;
}

int cvm_str_cmp(CvmValue a, CvmValue b) {
    if (cvm_is_sstr(a) && cvm_is_sstr(b)) {
        uint32_t la = cvm_sstr_len(a);
        uint32_t lb = cvm_sstr_len(b);
        uint32_t minl = la < lb ? la : lb;
        for (uint32_t i = 0; i < minl; i++) {
            uint8_t ca = (uint8_t)((a >> (8U + 8U * i)) & 0xFFU);
            uint8_t cb = (uint8_t)((b >> (8U + 8U * i)) & 0xFFU);
            if (ca != cb) {
                return ca < cb ? -1 : 1;
            }
        }
        return (la > lb) - (la < lb);
    }
    char ta[8], tb[8];
    const char *pa = NULL, *pb = NULL;
    uint32_t la = 0, lb = 0;
    cvm_str_view(a, ta, &pa, &la);
    cvm_str_view(b, tb, &pb, &lb);
    uint32_t minl = la < lb ? la : lb;
    if (minl > 0) {
        int c = memcmp(pa, pb, minl);
        if (c != 0) return c < 0 ? -1 : 1;
    }
    return (la > lb) - (la < lb);
}

CvmValue cvm_str_repeat(CvmVM *vm, CvmValue s, int64_t n) {
    if (n <= 0) return cvm_string_new(vm, "", 0);
    char ts[8];
    const char *ps = NULL;
    uint32_t ls = 0;
    if (!cvm_str_view(s, ts, &ps, &ls)) {
        cvm_set_exception(vm, "TypeError", "expected str");
        return CVM_UNBOUND;
    }
    if (ls == 0) return cvm_string_new(vm, "", 0);
    if (n == 1) {
        cvm_incref(s);
        return s;
    }
    size_t total = (size_t)ls * (size_t)n;
    char *buf = (char *)malloc(total + 1);
    if (!buf) abort();
    for (int64_t i = 0; i < n; i++) {
        memcpy(buf + (size_t)i * ls, ps, ls);
    }
    CvmValue res = cvm_string_new(vm, buf, (uint32_t)total);
    free(buf);
    return res;
}

static int64_t utf8_cp_count(const char *p, uint32_t blen) {
    int64_t n = 0;
    for (uint32_t i = 0; i < blen; i++) {
        if (((uint8_t)p[i] & 0xC0U) != 0x80U) n++;
    }
    return n;
}

static bool str_val_is_ascii(CvmValue s) {
    if (cvm_is_sstr(s)) return true;
    if (cvm_is_obj(s)) {
        const CvmObjHeader *h = cvm_as_obj(s);
        if (h->kind == CVM_OBJ_STRING) return ((const CvmString *)h)->ascii != 0;
        if (h->kind == CVM_OBJ_INSTANCE) {
            const CvmInstance *inst = (const CvmInstance *)h;
            if (inst->base_val != CVM_UNBOUND) return str_val_is_ascii(inst->base_val);
        }
    }
    return false;
}

static uint32_t utf8_clen_at(const char *ps, uint32_t ls, uint32_t bi) {
    uint8_t lead = (uint8_t)ps[bi];
    uint32_t clen = 1;
    if ((lead & 0x80U) == 0) clen = 1;
    else if ((lead & 0xE0U) == 0xC0U) clen = 2;
    else if ((lead & 0xF0U) == 0xE0U) clen = 3;
    else if ((lead & 0xF8U) == 0xF0U) clen = 4;
    if (bi + clen > ls) clen = ls - bi;
    return clen;
}

enum {
    CVM_STR_CP_STRIDE = 64,
    CVM_STR_CP_SHIFT  = 6,
};

#define CVM_STR_CP_TOMBSTONE ((const CvmString *)(uintptr_t)1)

static inline uint32_t str_cp_ptr_hash(const CvmString *s) {
    uintptr_t p = (uintptr_t)s >> 4;
    p ^= p >> 16;
    p *= 0x45d9f3bU;
    p ^= p >> 16;
    return (uint32_t)p;
}

static void str_cp_index_grow(CvmVM *vm) {
    uint32_t new_cap = (vm->str_cp_cap == 0) ? 32U : (vm->str_cp_cap * 2U);
    CvmStrCpEntry *ne = (CvmStrCpEntry *)calloc(new_cap, sizeof(CvmStrCpEntry));
    if (ne == NULL) abort();
    uint32_t mask = new_cap - 1U;
    for (uint32_t i = 0; i < vm->str_cp_cap; i++) {
        const CvmString *k = vm->str_cp_entries[i].str;
        if (k != NULL && k != CVM_STR_CP_TOMBSTONE) {
            uint32_t slot = str_cp_ptr_hash(k) & mask;
            while (ne[slot].str != NULL) {
                slot = (slot + 1U) & mask;
            }
            ne[slot] = vm->str_cp_entries[i];
        }
    }
    free(vm->str_cp_entries);
    vm->str_cp_entries = ne;
    vm->str_cp_cap = new_cap;
}

static const uint32_t *str_cp_index_lookup(const CvmVM *vm, const CvmString *s, uint32_t *out_count) {
    if (vm->str_cp_cap == 0) return NULL;
    uint32_t mask = vm->str_cp_cap - 1U;
    uint32_t slot = str_cp_ptr_hash(s) & mask;
    for (;;) {
        const CvmStrCpEntry *e = &vm->str_cp_entries[slot];
        if (e->str == NULL) return NULL;
        if (e->str == s) {
            *out_count = e->count;
            return e->offsets;
        }
        slot = (slot + 1U) & mask;
    }
}

static void str_cp_index_insert(CvmVM *vm, const CvmString *s, uint32_t *offsets, uint32_t count) {
    if (vm->str_cp_cap == 0 || (vm->str_cp_len + 1U) * 3U >= vm->str_cp_cap * 2U) {
        str_cp_index_grow(vm);
    }
    for (;;) {
        uint32_t mask = vm->str_cp_cap - 1U;
        uint32_t slot = str_cp_ptr_hash(s) & mask;
        uint32_t first_tomb = UINT32_MAX;
        for (uint32_t probes = 0; probes < vm->str_cp_cap; probes++) {
            CvmStrCpEntry *e = &vm->str_cp_entries[slot];
            if (e->str == NULL) {
                uint32_t dst = (first_tomb != UINT32_MAX) ? first_tomb : slot;
                vm->str_cp_entries[dst].str = s;
                vm->str_cp_entries[dst].offsets = offsets;
                vm->str_cp_entries[dst].count = count;
                vm->str_cp_len++;
                return;
            }
            if (e->str == CVM_STR_CP_TOMBSTONE) {
                if (first_tomb == UINT32_MAX) first_tomb = slot;
            } else if (e->str == s) {
                free(e->offsets);
                e->offsets = offsets;
                e->count = count;
                return;
            }
            slot = (slot + 1U) & mask;
        }
        /* Every slot is live or a tombstone: rehash to restore empty slots. */
        str_cp_index_grow(vm);
    }
}

void cvm_str_cp_index_remove(CvmVM *vm, const CvmString *s) {
    if (vm->str_cp_cap == 0) return;
    uint32_t mask = vm->str_cp_cap - 1U;
    uint32_t slot = str_cp_ptr_hash(s) & mask;
    for (;;) {
        CvmStrCpEntry *e = &vm->str_cp_entries[slot];
        if (e->str == NULL) return;
        if (e->str == s) {
            free(e->offsets);
            e->offsets = NULL;
            e->count = 0;
            e->str = CVM_STR_CP_TOMBSTONE;
            vm->str_cp_len--;
            return;
        }
        slot = (slot + 1U) & mask;
    }
}

void cvm_str_cp_index_destroy(CvmVM *vm) {
    if (vm->str_cp_entries != NULL) {
        for (uint32_t i = 0; i < vm->str_cp_cap; i++) {
            const CvmString *k = vm->str_cp_entries[i].str;
            if (k != NULL && k != CVM_STR_CP_TOMBSTONE) {
                free(vm->str_cp_entries[i].offsets);
            }
        }
        free(vm->str_cp_entries);
        vm->str_cp_entries = NULL;
    }
    vm->str_cp_cap = 0;
    vm->str_cp_len = 0;
}

static const uint32_t *str_ensure_cp_index(CvmVM *vm, CvmString *st, uint32_t *out_count) {
    if ((st->hdr.flags & CVM_FLAG_HAS_CP_INDEX) != 0) {
        return str_cp_index_lookup(vm, st, out_count);
    }
    const char *ps = st->data;
    uint32_t ls = st->len;
    uint32_t cp = 0;
    uint32_t bi = 0;
    if (ls <= CVM_STR_CP_STRIDE) {
        while (bi < ls) {
            bi += utf8_clen_at(ps, ls, bi);
            cp++;
        }
        st->cp_len = cp;
        *out_count = 0;
        return NULL;
    }
    /* Upper bound on number of checkpoints: (ls / 64) + 1 */
    uint32_t max_chk = (ls >> CVM_STR_CP_SHIFT) + 1U;
    uint32_t *offsets = (uint32_t *)malloc((size_t)max_chk * sizeof(uint32_t));
    if (offsets == NULL) abort();
    uint32_t nchk = 0;
    while (bi < ls) {
        if ((cp & (CVM_STR_CP_STRIDE - 1U)) == 0) {
            offsets[nchk++] = bi;
        }
        bi += utf8_clen_at(ps, ls, bi);
        cp++;
    }
    st->cp_len = cp;
    str_cp_index_insert(vm, st, offsets, nchk);
    st->hdr.flags |= CVM_FLAG_HAS_CP_INDEX;
    *out_count = nchk;
    return offsets;
}

static CvmString *str_unwrap_heap(CvmValue s) {
    if (!cvm_is_obj(s)) return NULL;
    CvmObjHeader *h = cvm_as_obj(s);
    if (h->kind == CVM_OBJ_STRING) return (CvmString *)h;
    if (h->kind == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)h;
        if (inst->base_val != CVM_UNBOUND) return str_unwrap_heap(inst->base_val);
    }
    return NULL;
}

CvmValue cvm_str_getitem(CvmVM *vm, CvmValue s, int64_t idx) {
    char ts[8];
    const char *ps = NULL;
    uint32_t ls = 0;
    cvm_str_view(s, ts, &ps, &ls);
    if (str_val_is_ascii(s)) {
        int64_t n = (int64_t)ls;
        if (idx < 0) idx += n;
        if (idx < 0 || idx >= n) {
            cvm_set_exception(vm, "IndexError", "string index out of range");
            return CVM_UNBOUND;
        }
        return cvm_from_sstr(ps + idx, 1);
    }
    CvmString *st = str_unwrap_heap(s);
    uint32_t nchk = 0;
    const uint32_t *offsets = NULL;
    int64_t n = 0;
    if (st != NULL) {
        offsets = str_ensure_cp_index(vm, st, &nchk);
        n = (int64_t)st->cp_len;
    } else {
        n = (int64_t)utf8_cp_count(ps, ls);
    }
    int64_t i = idx;
    if (i < 0) i += n;
    if (i < 0 || i >= n) {
        cvm_set_exception(vm, "IndexError", "string index out of range");
        return CVM_UNBOUND;
    }
    uint32_t bi = 0;
    int64_t cp = 0;
    if (offsets != NULL) {
        uint32_t chk = (uint32_t)(i >> CVM_STR_CP_SHIFT);
        if (chk < nchk) {
            bi = offsets[chk];
            cp = (int64_t)chk << CVM_STR_CP_SHIFT;
        }
    }
    while (cp < i) {
        bi += utf8_clen_at(ps, ls, bi);
        cp++;
    }
    return cvm_string_new(vm, ps + bi, utf8_clen_at(ps, ls, bi));
}

CvmValue cvm_str_slice(CvmVM *vm, CvmValue s, CvmValue start_v, CvmValue stop_v, CvmValue step_v) {
    char ts[8];
    const char *ps = NULL;
    uint32_t ls = 0;
    cvm_str_view(s, ts, &ps, &ls);
    bool ascii = str_val_is_ascii(s);
    int64_t ncp = ascii ? (int64_t)ls : (int64_t)utf8_cp_count(ps, ls);
    int64_t start = 0, stop = 0, step = 1, slicelen = 0;
    if (!cvm_normalize_slice(vm, start_v, stop_v, step_v, ncp, &start, &stop, &step, &slicelen)) {
        return CVM_UNBOUND;
    }
    if (slicelen == 0) {
        return cvm_string_new(vm, "", 0);
    }
    if (ascii) {
        if (step == 1) {
            return cvm_string_new_ascii(vm, ps + start, (uint32_t)slicelen);
        }
        char *buf = (char *)malloc((size_t)slicelen + 1);
        if (!buf) abort();
        for (int64_t i = 0, cur = start; i < slicelen; i++, cur += step) {
            buf[i] = ps[cur];
        }
        CvmValue res = cvm_string_new_ascii(vm, buf, (uint32_t)slicelen);
        free(buf);
        return res;
    }
    /* Non-ASCII: walk codepoints, collecting selected ones (by cp index). */
    char *buf = (char *)malloc((size_t)ls + 1);
    if (!buf) abort();
    size_t out_len = 0;
    if (step > 0) {
        int64_t want = start;
        int64_t remaining = slicelen;
        uint32_t bi = 0;
        int64_t cp = 0;
        while (bi < ls && remaining > 0) {
            uint32_t clen = utf8_clen_at(ps, ls, bi);
            if (cp == want) {
                memcpy(buf + out_len, ps + bi, clen);
                out_len += clen;
                remaining--;
                want += step;
                if (want >= stop) break;
            }
            bi += clen;
            cp++;
        }
    } else {
        uint32_t *offs = (uint32_t *)malloc(((size_t)ncp + 1) * sizeof(uint32_t));
        if (!offs) {
            free(buf);
            abort();
        }
        uint32_t bi = 0;
        for (int64_t cp = 0; cp < ncp; cp++) {
            offs[cp] = bi;
            bi += utf8_clen_at(ps, ls, bi);
        }
        offs[ncp] = ls;
        for (int64_t i = 0, cur = start; i < slicelen; i++, cur += step) {
            uint32_t b0 = offs[cur];
            uint32_t clen = offs[cur + 1] - b0;
            memcpy(buf + out_len, ps + b0, clen);
            out_len += clen;
        }
        free(offs);
    }
    CvmValue res = cvm_string_new(vm, buf, (uint32_t)out_len);
    free(buf);
    return res;
}

static int64_t bytes_find(const char *hay, uint32_t hlen, const char *ndl, uint32_t nlen, uint32_t start, uint32_t end) {
    if (start > hlen) start = hlen;
    if (end > hlen) end = hlen;
    if (start > end) return -1;
    if (nlen == 0) return (int64_t)start;
    if (nlen > end - start) return -1;
    uint32_t limit = end - nlen;
    for (uint32_t i = start; i <= limit; i++) {
        if (hay[i] == ndl[0] && (nlen == 1 || memcmp(hay + i, ndl, nlen) == 0)) {
            return (int64_t)i;
        }
    }
    return -1;
}

static int64_t bytes_rfind(const char *hay, uint32_t hlen, const char *ndl, uint32_t nlen, uint32_t start, uint32_t end) {
    if (start > hlen) start = hlen;
    if (end > hlen) end = hlen;
    if (start > end) return -1;
    if (nlen == 0) return (int64_t)end;
    if (nlen > end - start) return -1;
    for (int64_t i = (int64_t)(end - nlen); i >= (int64_t)start; i--) {
        if (hay[i] == ndl[0] && (nlen == 1 || memcmp(hay + i, ndl, nlen) == 0)) {
            return i;
        }
    }
    return -1;
}

bool cvm_str_contains(CvmValue haystack, CvmValue needle) {
    char th[8], tn[8];
    const char *ph = NULL, *pn = NULL;
    uint32_t lh = 0, ln = 0;
    if (!cvm_str_view(haystack, th, &ph, &lh) || !cvm_str_view(needle, tn, &pn, &ln)) {
        return false;
    }
    return bytes_find(ph, lh, pn, ln, 0, lh) >= 0;
}

/* --- str() and repr() --- */

static void append_repr(CvmVM *vm, StrBuf *sb, CvmValue v, int depth,
                        CvmValue *anc, int nanc);

static void append_str_repr(StrBuf *sb, const char *p, uint32_t len) {
    bool has_single = false, has_double = false;
    for (uint32_t i = 0; i < len; i++) {
        if (p[i] == '\'') has_single = true;
        if (p[i] == '"') has_double = true;
    }
    char q = (has_single && !has_double) ? '"' : '\'';
    sb_append_char(sb, q);
    for (uint32_t i = 0; i < len; ) {
        unsigned char c = (unsigned char)p[i];
        if (c == 0xED && i + 2 < len &&
            (unsigned char)p[i+1] >= 0xA0 && (unsigned char)p[i+1] <= 0xBF &&
            ((unsigned char)p[i+2] & 0xC0) == 0x80) {
            uint32_t cp = ((uint32_t)(c & 0x0F) << 12) |
                          ((uint32_t)((unsigned char)p[i+1] & 0x3F) << 6) |
                          (uint32_t)((unsigned char)p[i+2] & 0x3F);
            char esc[8];
            snprintf(esc, sizeof(esc), "\\u%04x", cp);
            sb_append(sb, esc, 6);
            i += 3;
            continue;
        }
        if (c == '\\') { sb_append(sb, "\\\\", 2); }
        else if (c == '\n') { sb_append(sb, "\\n", 2); }
        else if (c == '\r') { sb_append(sb, "\\r", 2); }
        else if (c == '\t') { sb_append(sb, "\\t", 2); }
        else if (c == (unsigned char)q) { sb_append_char(sb, '\\'); sb_append_char(sb, q); }
        else if (c < 0x20 || c == 0x7f) {
            char esc[8];
            snprintf(esc, sizeof(esc), "\\x%02x", c);
            sb_append(sb, esc, 4);
        } else {
            sb_append_char(sb, (char)c);
        }
        i++;
    }
    sb_append_char(sb, q);
}

static void append_float(StrBuf *sb, double d) {
    if (d != d) { sb_append_cstr(sb, "nan"); return; }
    if (d == 1.0 / 0.0) { sb_append_cstr(sb, "inf"); return; }
    if (d == -1.0 / 0.0) { sb_append_cstr(sb, "-inf"); return; }
    char buf[64];
    /* Shortest representation that round-trips (CPython repr semantics):
     * try 15..17 significant digits and keep the first that parses back
     * to the identical double. */
    for (int prec = 15; prec <= 17; prec++) {
        snprintf(buf, sizeof(buf), "%.*g", prec, d);
        if (strtod(buf, NULL) == d) break;
    }
    bool has_dot_or_e = false;
    for (const char *c = buf; *c; c++) {
        if (*c == '.' || *c == 'e' || *c == 'E') { has_dot_or_e = true; break; }
    }
    sb_append_cstr(sb, buf);
    if (!has_dot_or_e) {
        sb_append(sb, ".0", 2);
    }
}

static uint32_t cvm_int64_to_ascii(int64_t val, char out[24]) {
    uint64_t uv;
    bool neg = val < 0;
    if (neg) {
        uv = (uint64_t)(-(val + 1)) + 1ULL;
    } else {
        uv = (uint64_t)val;
    }
    char rev[24];
    uint32_t n = 0;
    do {
        rev[n++] = (char)('0' + (uv % 10ULL));
        uv /= 10ULL;
    } while (uv != 0ULL);
    uint32_t pos = 0;
    if (neg) {
        out[pos++] = '-';
    }
    while (n > 0) {
        out[pos++] = rev[--n];
    }
    return pos;
}

/* Container identity already being repr'd on this path (cycle guard). */
static bool repr_is_ancestor(const CvmValue *anc, int nanc, CvmValue v) {
    for (int i = 0; i < nanc; i++) {
        if (anc[i] == v) return true;
    }
    return false;
}

CVM_COLD_HELPER static void append_slice_repr(CvmVM *vm, StrBuf *sb,
                                              const CvmSlice *sl, CvmValue v,
                                              int depth, CvmValue *anc,
                                              int nanc) {
    if (repr_is_ancestor(anc, nanc, v)) {
        sb_append_cstr(sb, "slice(...)");
        return;
    }
    if (nanc < 64) anc[nanc++] = v;
    sb_append_cstr(sb, "slice(");
    append_repr(vm, sb, sl->start, depth + 1, anc, nanc);
    if (vm->exc_pending) return;
    sb_append(sb, ", ", 2);
    append_repr(vm, sb, sl->stop, depth + 1, anc, nanc);
    if (vm->exc_pending) return;
    sb_append(sb, ", ", 2);
    append_repr(vm, sb, sl->step, depth + 1, anc, nanc);
    if (vm->exc_pending) return;
    sb_append_char(sb, ')');
}

static void append_repr(CvmVM *vm, StrBuf *sb, CvmValue v, int depth,
                        CvmValue *anc, int nanc) {
    if (depth > 16) {
        sb_append_cstr(sb, "...");
        return;
    }
    if (v == CVM_NONE) { sb_append_cstr(sb, "None"); return; }
    if (v == CVM_TRUE) { sb_append_cstr(sb, "True"); return; }
    if (v == CVM_FALSE) { sb_append_cstr(sb, "False"); return; }
    if (v == CVM_ELLIPSIS) { sb_append_cstr(sb, "Ellipsis"); return; }
    if (v == CVM_NOT_IMPL) { sb_append_cstr(sb, "NotImplemented"); return; }
    if (cvm_is_smi(v)) {
        char buf[24];
        uint32_t n = cvm_int64_to_ascii(cvm_as_smi(v), buf);
        sb_append(sb, buf, n);
        return;
    }
    if (cvm_is_sstr(v)) {
        char tmp[8];
        cvm_sstr_bytes(v, tmp);
        append_str_repr(sb, tmp, cvm_sstr_len(v));
        return;
    }
    if (!cvm_is_obj(v)) {
        sb_append_cstr(sb, "<value>");
        return;
    }
    const CvmObjHeader *h = cvm_as_obj(v);
    switch ((CvmObjKind)h->kind) {
    case CVM_OBJ_INT64: {
        char buf[24];
        uint32_t n = cvm_int64_to_ascii(((const CvmInt64 *)h)->val, buf);
        sb_append(sb, buf, n);
        return;
    }
    case CVM_OBJ_BIGINT: {
        CvmValue s = cvm_bigint_to_str(vm, v, 10);
        if (s != CVM_UNBOUND) {
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            cvm_str_view(s, tmp, &p, &l);
            sb_append(sb, p, l);
            cvm_decref(vm, s);
        }
        return;
    }
    case CVM_OBJ_FLOAT:
        append_float(sb, ((const CvmFloat *)h)->val);
        return;
    case CVM_OBJ_STRING: {
        const CvmString *ps = (const CvmString *)h;
        append_str_repr(sb, ps->data, ps->len);
        return;
    }
    case CVM_OBJ_TUPLE: {
        if (repr_is_ancestor(anc, nanc, v)) { sb_append_cstr(sb, "(...)"); return; }
        const CvmTuple *t = (const CvmTuple *)h;
        uint32_t n = t->len;
        if (nanc < 64) anc[nanc++] = v;
        sb_append_char(sb, '(');
        for (uint32_t i = 0; i < n; i++) {
            if (i > 0) sb_append(sb, ", ", 2);
            append_repr(vm, sb, t->items[i], depth + 1, anc, nanc);
            if (vm->exc_pending) return;
        }
        if (n == 1) sb_append_char(sb, ',');
        sb_append_char(sb, ')');
        return;
    }
    case CVM_OBJ_LIST: {
        if (repr_is_ancestor(anc, nanc, v)) { sb_append_cstr(sb, "[...]"); return; }
        const CvmList *lst = (const CvmList *)h;
        if (nanc < 64) anc[nanc++] = v;
        sb_append_char(sb, '[');
        for (uint32_t i = 0; i < lst->len; i++) {
            if (i > 0) sb_append(sb, ", ", 2);
            append_repr(vm, sb, lst->items[i], depth + 1, anc, nanc);
            if (vm->exc_pending) return;
        }
        sb_append_char(sb, ']');
        return;
    }
    case CVM_OBJ_DICT: {
        if (repr_is_ancestor(anc, nanc, v)) { sb_append_cstr(sb, "{...}"); return; }
        const CvmDict *d = (const CvmDict *)h;
        if (nanc < 64) anc[nanc++] = v;
        sb_append_char(sb, '{');
        uint32_t n = cvm_dict_nentries(d);
        bool first = true;
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, val = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(d, i, &k, &val)) continue;
            if (!first) sb_append(sb, ", ", 2);
            first = false;
            append_repr(vm, sb, k, depth + 1, anc, nanc);
            if (vm->exc_pending) return;
            sb_append(sb, ": ", 2);
            append_repr(vm, sb, val, depth + 1, anc, nanc);
            if (vm->exc_pending) return;
        }
        sb_append_char(sb, '}');
        return;
    }
    case CVM_OBJ_MAPPINGPROXY: {
        if (repr_is_ancestor(anc, nanc, v)) {
            sb_append_cstr(sb, "mappingproxy(...)");
            return;
        }
        const CvmMappingProxy *mp = (const CvmMappingProxy *)h;
        if (nanc < 64) anc[nanc++] = v;
        sb_append_cstr(sb, "mappingproxy(");
        if (mp->mapping != CVM_UNBOUND) {
            append_repr(vm, sb, mp->mapping, depth + 1, anc, nanc);
        } else {
            sb_append_cstr(sb, "{}");
        }
        sb_append_char(sb, ')');
        return;
    }
    case CVM_OBJ_SET:
    case CVM_OBJ_FROZENSET: {
        const CvmSet *s = (const CvmSet *)h;
        bool frozen = (h->kind == CVM_OBJ_FROZENSET);
        if (repr_is_ancestor(anc, nanc, v)) {
            sb_append_cstr(sb, frozen ? "frozenset({...})" : "{...}");
            return;
        }
        if (s->count == 0) {
            sb_append_cstr(sb, frozen ? "frozenset()" : "set()");
            return;
        }
        if (nanc < 64) anc[nanc++] = v;
        sb_append_cstr(sb, frozen ? "frozenset({" : "{");
        bool first = true;
        for (uint32_t i = 0; i < s->cap; i++) {
            if (s->entries[i].state == 1) {
                if (!first) sb_append(sb, ", ", 2);
                first = false;
                append_repr(vm, sb, s->entries[i].key, depth + 1, anc, nanc);
                if (vm->exc_pending) return;
            }
        }
        sb_append_cstr(sb, frozen ? "})" : "}");
        return;
    }
    case CVM_OBJ_DICT_VIEW: {
        const CvmDictView *dv = (const CvmDictView *)h;
        sb_append_cstr(sb, dv->hdr.aux == CVM_DICT_VIEW_VALUES ? "dict_values(["
                          : dv->hdr.aux == CVM_DICT_VIEW_ITEMS  ? "dict_items(["
                                                                : "dict_keys([");
        uint32_t n = cvm_dict_nentries(dv->dict);
        bool first = true;
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, val = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(dv->dict, i, &k, &val)) continue;
            if (!first) sb_append(sb, ", ", 2);
            first = false;
            if (dv->hdr.aux == CVM_DICT_VIEW_KEYS) {
                append_repr(vm, sb, k, depth + 1, anc, nanc);
            } else if (dv->hdr.aux == CVM_DICT_VIEW_VALUES) {
                append_repr(vm, sb, val, depth + 1, anc, nanc);
            } else {
                sb_append_char(sb, '(');
                append_repr(vm, sb, k, depth + 1, anc, nanc);
                sb_append(sb, ", ", 2);
                append_repr(vm, sb, val, depth + 1, anc, nanc);
                sb_append_char(sb, ')');
            }
            if (vm->exc_pending) return;
        }
        sb_append_cstr(sb, "])");
        return;
    }
    case CVM_OBJ_SLICE:
        append_slice_repr(vm, sb, (const CvmSlice *)h, v, depth, anc, nanc);
        return;
    case CVM_OBJ_RANGE: {
        const CvmRange *r = (const CvmRange *)h;
        char buf[96];
        int n = (r->step == 1)
            ? snprintf(buf, sizeof(buf), "range(%lld, %lld)", (long long)r->start, (long long)r->stop)
            : snprintf(buf, sizeof(buf), "range(%lld, %lld, %lld)", (long long)r->start, (long long)r->stop, (long long)r->step);
        sb_append(sb, buf, (size_t)n);
        return;
    }
    case CVM_OBJ_GO_PROXY: {
        CvmValue rv = cvm_proxy_repr(vm, (CvmGoProxy *)h);
        if (rv != CVM_UNBOUND) {
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(rv, tmp, &p, &l)) sb_append(sb, p, l);
            cvm_decref(vm, rv);
            return;
        }
        if (vm->exc_pending) return;
        sb_append_cstr(sb, "<go_proxy>");
        return;
    }
    case CVM_OBJ_BYTES:
    case CVM_OBJ_BYTEARRAY: {
        const uint8_t *bp = NULL;
        uint32_t blen = 0;
        cvm_bytes_view(v, &bp, &blen);
        if (h->kind == CVM_OBJ_BYTEARRAY) sb_append_cstr(sb, "bytearray(");
        sb_append_cstr(sb, "b'");
        for (uint32_t i = 0; i < blen; i++) {
            uint8_t c = bp[i];
            if (c == '\\') sb_append_cstr(sb, "\\\\");
            else if (c == '\'') sb_append_cstr(sb, "\\'");
            else if (c == '\n') sb_append_cstr(sb, "\\n");
            else if (c == '\r') sb_append_cstr(sb, "\\r");
            else if (c == '\t') sb_append_cstr(sb, "\\t");
            else if (c >= 32 && c < 127) sb_append_char(sb, (char)c);
            else {
                char hex[8];
                snprintf(hex, sizeof(hex), "\\x%02x", c);
                sb_append(sb, hex, 4);
            }
        }
        sb_append_char(sb, '\'');
        if (h->kind == CVM_OBJ_BYTEARRAY) sb_append_char(sb, ')');
        return;
    }
    case CVM_OBJ_MEMORYVIEW:
        sb_append_cstr(sb, "<memory>");
        return;
    case CVM_OBJ_INSTANCE: {
        const CvmInstance *inst = (const CvmInstance *)h;
        CvmValue k_repr = cvm_string_new(vm, "__repr__", 8);
        CvmValue fn = cvm_type_lookup_mro(inst->type, k_repr);
        cvm_decref(vm, k_repr);
        if (fn != CVM_UNBOUND) {
            CvmValue rv = cvm_call_type_dunder(vm, v, fn, NULL, 0);
            if (rv != CVM_UNBOUND) {
                char tmp[8]; const char *p = NULL; uint32_t l = 0;
                if (cvm_str_view(rv, tmp, &p, &l)) sb_append(sb, p, l);
                cvm_decref(vm, rv);
                return;
            }
            if (vm->exc_pending) return;
        }
        if (inst->base_val != CVM_UNBOUND) {
            append_repr(vm, sb, inst->base_val, depth + 1, anc, nanc);
            return;
        }
        sb_append_cstr(sb, "<");
        if (inst->type != NULL) {
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(inst->type->name, tmp, &p, &l)) sb_append(sb, p, l);
        }
        sb_append_cstr(sb, " object>");
        return;
    }
    case CVM_OBJ_EXC: {
        const CvmException *exc = (const CvmException *)h;
        if (exc->exc_type != NULL) {
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(exc->exc_type->name, tmp, &p, &l)) sb_append(sb, p, l);
        } else {
            sb_append_cstr(sb, "Exception");
        }
        sb_append_char(sb, '(');
        if (exc->args != NULL) {
            for (uint32_t i = 0; i < exc->args->len; i++) {
                if (i > 0) sb_append_cstr(sb, ", ");
                append_repr(vm, sb, exc->args->items[i], depth + 1, anc, nanc);
                if (vm->exc_pending) return;
            }
        }
        sb_append_char(sb, ')');
        return;
    }
    case CVM_OBJ_TYPE: {
        const CvmType *t = (const CvmType *)h;
        sb_append_cstr(sb, "<class '");
        /* CPython type repr: '<module.qualname>' (module omitted for
         * builtins). __module__/__qualname__ live in the type dict. */
        CvmValue modv = CVM_UNBOUND, qualv = CVM_UNBOUND;
        if (t->dict != NULL) {
            CvmValue k1 = cvm_string_new(vm, "__module__", 10);
            cvm_dict_get(t->dict, k1, &modv);
            cvm_decref(vm, k1);
            if (t->qualname == CVM_UNBOUND || t->qualname == CVM_NONE) {
                CvmValue k2 = cvm_string_new(vm, "__qualname__", 12);
                cvm_dict_get(t->dict, k2, &qualv);
                cvm_decref(vm, k2);
            }
        }
        if (t->qualname != CVM_UNBOUND && t->qualname != CVM_NONE) qualv = t->qualname;
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        bool builtin_mod = true;
        if (modv != CVM_UNBOUND && cvm_str_view(modv, tmp, &p, &l)) {
            builtin_mod = (l == 8 && memcmp(p, "builtins", 8) == 0);
            if (!builtin_mod) {
                sb_append(sb, p, l);
                sb_append_char(sb, '.');
            }
        }
        CvmValue namev = (qualv != CVM_UNBOUND) ? qualv : t->name;
        if (cvm_str_view(namev, tmp, &p, &l)) sb_append(sb, p, l);
        sb_append_cstr(sb, "'>");
        return;
    }
    case CVM_OBJ_FUNC: {
        const CvmFunc *fn = (const CvmFunc *)h;
        sb_append_cstr(sb, "<function ");
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        CvmValue qn = (fn->code != NULL && fn->code->qualname != CVM_UNBOUND &&
                       fn->code->qualname != CVM_NONE) ? fn->code->qualname : fn->name;
        if (qn != CVM_UNBOUND && cvm_str_view(qn, tmp, &p, &l)) sb_append(sb, p, l);
        char abuf[32];
        int an = snprintf(abuf, sizeof(abuf), " at 0x%llx", (unsigned long long)(uintptr_t)h);
        sb_append(sb, abuf, (size_t)an);
        sb_append_char(sb, '>');
        return;
    }
    case CVM_OBJ_GEN:
    case CVM_OBJ_COROUTINE:
    case CVM_OBJ_ASYNC_GEN: {
        const CvmGenerator *gen = (const CvmGenerator *)h;
        const char *kind_name = (h->kind == CVM_OBJ_GEN) ? "generator"
                              : (h->kind == CVM_OBJ_COROUTINE) ? "coroutine"
                                                               : "async_generator";
        char abuf[64];
        int an = snprintf(abuf, sizeof(abuf), "<%s object ", kind_name);
        sb_append(sb, abuf, (size_t)an);
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        CvmValue qn = CVM_UNBOUND;
        if (gen->code != NULL && gen->code->qualname != CVM_UNBOUND &&
            gen->code->qualname != CVM_NONE) {
            qn = gen->code->qualname;
        } else if (gen->code != NULL) {
            qn = gen->code->name;
        }
        if (qn != CVM_UNBOUND && cvm_str_view(qn, tmp, &p, &l)) sb_append(sb, p, l);
        an = snprintf(abuf, sizeof(abuf), " at 0x%llx>",
                      (unsigned long long)(uintptr_t)h);
        sb_append(sb, abuf, (size_t)an);
        return;
    }
    case CVM_OBJ_ASYNCGEN_STEP: {
        char abuf[64];
        int an = snprintf(abuf, sizeof(abuf), "<async_generator_step at 0x%llx>",
                          (unsigned long long)(uintptr_t)h);
        if (an > 0) sb_append(sb, abuf, (size_t)an);
        return;
    }
    case CVM_OBJ_LAZY_IMPORT: {
        const CvmLazyImport *li = (const CvmLazyImport *)h;
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        sb_append_cstr(sb, "<lazy_import '");
        if (cvm_str_view(li->module, tmp, &p, &l)) sb_append(sb, p, l);
        if (cvm_str_view(li->symbol, tmp, &p, &l) && l > 0) {
            sb_append_char(sb, '.');
            sb_append(sb, p, l);
        }
        sb_append_cstr(sb, "'>");
        return;
    }
    case CVM_OBJ_PROPERTY: {
        char abuf[48];
        int an = snprintf(abuf, sizeof(abuf), "<property object at 0x%llx>",
                          (unsigned long long)(uintptr_t)h);
        sb_append(sb, abuf, (size_t)an);
        return;
    }
    case CVM_OBJ_MEMBER_DESCR: {
        CvmMemberDescr *m = (CvmMemberDescr *)h;
        char ntmp[8];
        const char *np = NULL;
        uint32_t nl = 0;
        sb_append_cstr(sb, "<member '");
        if (cvm_str_view(m->name, ntmp, &np, &nl)) sb_append(sb, np, nl);
        sb_append_cstr(sb, "'>");
        return;
    }
    case CVM_OBJ_MODULE:
    case CVM_OBJ_SRE_MATCH:
    case CVM_OBJ_SRE_PATTERN:
    case CVM_OBJ_SRE_SCANNER:
    case CVM_OBJ_JSON_SCANNER:
    case CVM_OBJ_JSON_ENCODER:
    case CVM_OBJ_PARTIAL:
    case CVM_OBJ_LRU_CACHE: {
        CvmType *tp = cvm_val_type(vm, v);
        if (tp != NULL) {
            CvmValue k_repr = cvm_string_new(vm, "__repr__", 8);
            CvmValue fn = cvm_type_lookup_mro(tp, k_repr);
            cvm_decref(vm, k_repr);
            if (fn != CVM_UNBOUND) {
                CvmValue rv = cvm_call_value(vm, fn, &v, 1, NULL);
                if (rv != CVM_UNBOUND) {
                    char tmp[8]; const char *p = NULL; uint32_t l = 0;
                    if (cvm_str_view(rv, tmp, &p, &l)) sb_append(sb, p, l);
                    cvm_decref(vm, rv);
                    vm->exc_pending = 0;
                    return;
                }
                vm->exc_pending = 0;
            }
        }
        sb_append_cstr(sb, "<object>");
        return;
    }
    default:
        sb_append_cstr(sb, "<object>");
        return;
    }
}

__attribute__((noinline))
static CvmValue cvm_val_to_repr_inner(CvmVM *vm, CvmValue v) {
    StrBuf sb;
    sb_init(&sb, 32);
    CvmValue anc[64];
    append_repr(vm, &sb, v, 0, anc, 0);
    if (vm->exc_pending) {
        /* A nested __repr__ raised: propagate instead of returning the
         * partial buffer as an empty/partial string. */
        sb_free(&sb);
        return CVM_UNBOUND;
    }
    return sb_finish(vm, &sb);
}

/* Container identity currently being rendered; recursive container repr
 * returns CPython's placeholder instead of re-entering the elements. */
__attribute__((noinline))
static bool cvm_repr_guard_enter(CvmVM *vm, CvmValue v, const char **marker,
                                 uint32_t *mlen, bool *already) {
    *already = false;
    if (!cvm_is_obj(v)) return false;
    uint8_t kind = cvm_as_obj(v)->kind;
    switch (kind) {
    case CVM_OBJ_LIST: *marker = "[...]"; *mlen = 5; break;
    case CVM_OBJ_TUPLE: *marker = "(...)"; *mlen = 5; break;
    case CVM_OBJ_DICT: *marker = "{...}"; *mlen = 5; break;
    case CVM_OBJ_SET: *marker = "set(...)"; *mlen = 8; break;
    case CVM_OBJ_FROZENSET: *marker = "frozenset(...)"; *mlen = 14; break;
    case CVM_OBJ_DICT_VIEW: *marker = "..."; *mlen = 3; break;
    case CVM_OBJ_MAPPINGPROXY: *marker = "mappingproxy(...)"; *mlen = 17; break;
    default: return false;
    }
    for (uint32_t i = 0; i < vm->repr_active_len; i++) {
        if (vm->repr_active[i] == v) { *already = true; return true; }
    }
    if (vm->repr_active_len == vm->repr_active_cap) {
        uint32_t nc = vm->repr_active_cap ? vm->repr_active_cap * 2 : 8;
        CvmValue *na = (CvmValue *)realloc(vm->repr_active, (size_t)nc * sizeof(CvmValue));
        if (na == NULL) abort();
        vm->repr_active = na;
        vm->repr_active_cap = nc;
    }
    vm->repr_active[vm->repr_active_len++] = v;
    return true;
}

__attribute__((noinline))
static void cvm_repr_guard_leave(CvmVM *vm) {
    if (vm->repr_active_len > 0) vm->repr_active_len--;
}

__attribute__((noinline))
CvmValue cvm_val_to_repr(CvmVM *vm, CvmValue v) {
    const char *marker = "...";
    uint32_t mlen = 3;
    bool already = false;
    bool guarded = cvm_repr_guard_enter(vm, v, &marker, &mlen, &already);
    if (guarded && already) {
        return cvm_string_new(vm, marker, mlen);
    }
    CvmValue res = cvm_val_to_repr_inner(vm, v);
    if (guarded) cvm_repr_guard_leave(vm);
    return res;
}

__attribute__((noinline))
static CvmValue cvm_unicode_decode_error_str(CvmVM *vm, CvmValue self) {
    CvmValue k_enc = cvm_string_new(vm, "encoding", 8);
    CvmValue v_enc = cvm_getattr(vm, self, k_enc);
    cvm_decref(vm, k_enc);
    if (v_enc == CVM_UNBOUND) { if (vm->exc_pending) cvm_clear_exception(vm); return CVM_UNBOUND; }
    CvmValue k_reason = cvm_string_new(vm, "reason", 6);
    CvmValue v_reason = cvm_getattr(vm, self, k_reason);
    cvm_decref(vm, k_reason);
    if (v_reason == CVM_UNBOUND) { cvm_decref(vm, v_enc); if (vm->exc_pending) cvm_clear_exception(vm); return CVM_UNBOUND; }
    CvmValue k_start = cvm_string_new(vm, "start", 5);
    CvmValue v_start = cvm_getattr(vm, self, k_start);
    cvm_decref(vm, k_start);
    CvmValue k_end = cvm_string_new(vm, "end", 3);
    CvmValue v_end = cvm_getattr(vm, self, k_end);
    cvm_decref(vm, k_end);
    CvmValue k_obj = cvm_string_new(vm, "object", 6);
    CvmValue v_obj = cvm_getattr(vm, self, k_obj);
    cvm_decref(vm, k_obj);
    if (v_start == CVM_UNBOUND || v_end == CVM_UNBOUND || v_obj == CVM_UNBOUND) {
        if (v_enc != CVM_UNBOUND) cvm_decref(vm, v_enc);
        if (v_reason != CVM_UNBOUND) cvm_decref(vm, v_reason);
        if (v_start != CVM_UNBOUND) cvm_decref(vm, v_start);
        if (v_end != CVM_UNBOUND) cvm_decref(vm, v_end);
        if (v_obj != CVM_UNBOUND) cvm_decref(vm, v_obj);
        if (vm->exc_pending) cvm_clear_exception(vm);
        return CVM_UNBOUND;
    }
    char etmp[8], rtmp[8]; const char *ep = "ascii", *rp = "ordinal not in range(128)";
    uint32_t el = 5, rl = 25;
    if (!cvm_str_view(v_enc, etmp, &ep, &el)) { ep = "ascii"; el = 5; }
    if (!cvm_str_view(v_reason, rtmp, &rp, &rl)) { rp = "ordinal not in range(128)"; rl = 25; }
    int64_t start = 0, end = 0;
    if (!cvm_val_as_i64(v_start, &start)) start = 0;
    if (!cvm_val_as_i64(v_end, &end)) end = start;
    const uint8_t *objp = NULL; uint32_t objl = 0;
    if (!cvm_bytes_view(v_obj, &objp, &objl)) { objp = NULL; objl = 0; }
    char buf[1024];
    int n;
    if (end - start > 1) {
        n = snprintf(buf, sizeof(buf), "'%.*s' codec can't decode bytes in position %lld-%lld: %.*s",
                     (int)(el < 128 ? el : 128), ep, (long long)start, (long long)(end - 1),
                     (int)(rl < 512 ? rl : 512), rp);
    } else {
        unsigned b = (start >= 0 && (uint64_t)start < (uint64_t)objl) ? objp[start] : 0U;
        n = snprintf(buf, sizeof(buf), "'%.*s' codec can't decode byte 0x%02x in position %lld: %.*s",
                     (int)(el < 128 ? el : 128), ep, b, (long long)start,
                     (int)(rl < 512 ? rl : 512), rp);
    }
    cvm_decref(vm, v_enc); cvm_decref(vm, v_reason); cvm_decref(vm, v_start);
    cvm_decref(vm, v_end); cvm_decref(vm, v_obj);
    if (n < 0) n = 0;
    if ((size_t)n >= sizeof(buf)) n = (int)(sizeof(buf) - 1);
    return cvm_string_new(vm, buf, (uint32_t)n);
}

__attribute__((noinline))
static CvmValue cvm_unicode_encode_error_str(CvmVM *vm, CvmValue self) {
    CvmValue k_enc = cvm_string_new(vm, "encoding", 8);
    CvmValue v_enc = cvm_getattr(vm, self, k_enc);
    cvm_decref(vm, k_enc);
    if (v_enc == CVM_UNBOUND) { if (vm->exc_pending) cvm_clear_exception(vm); return CVM_UNBOUND; }
    CvmValue k_reason = cvm_string_new(vm, "reason", 6);
    CvmValue v_reason = cvm_getattr(vm, self, k_reason);
    cvm_decref(vm, k_reason);
    if (v_reason == CVM_UNBOUND) { cvm_decref(vm, v_enc); if (vm->exc_pending) cvm_clear_exception(vm); return CVM_UNBOUND; }
    CvmValue k_start = cvm_string_new(vm, "start", 5);
    CvmValue v_start = cvm_getattr(vm, self, k_start);
    cvm_decref(vm, k_start);
    CvmValue k_end = cvm_string_new(vm, "end", 3);
    CvmValue v_end = cvm_getattr(vm, self, k_end);
    cvm_decref(vm, k_end);
    CvmValue k_obj = cvm_string_new(vm, "object", 6);
    CvmValue v_obj = cvm_getattr(vm, self, k_obj);
    cvm_decref(vm, k_obj);
    if (v_start == CVM_UNBOUND || v_end == CVM_UNBOUND || v_obj == CVM_UNBOUND) {
        if (v_enc != CVM_UNBOUND) cvm_decref(vm, v_enc);
        if (v_reason != CVM_UNBOUND) cvm_decref(vm, v_reason);
        if (v_start != CVM_UNBOUND) cvm_decref(vm, v_start);
        if (v_end != CVM_UNBOUND) cvm_decref(vm, v_end);
        if (v_obj != CVM_UNBOUND) cvm_decref(vm, v_obj);
        if (vm->exc_pending) cvm_clear_exception(vm);
        return CVM_UNBOUND;
    }
    char etmp[8], rtmp[8], otmp[8]; const char *ep = "ascii", *rp = "ordinal not in range(128)", *op = NULL;
    uint32_t el = 5, rl = 25, ol = 0;
    if (!cvm_str_view(v_enc, etmp, &ep, &el)) { ep = "ascii"; el = 5; }
    if (!cvm_str_view(v_reason, rtmp, &rp, &rl)) { rp = "ordinal not in range(128)"; rl = 25; }
    if (!cvm_str_view(v_obj, otmp, &op, &ol)) { op = NULL; ol = 0; }
    int64_t start = 0, end = 0;
    if (!cvm_val_as_i64(v_start, &start)) start = 0;
    if (!cvm_val_as_i64(v_end, &end)) end = start;
    char buf[1024];
    int n;
    if (end - start > 1) {
        n = snprintf(buf, sizeof(buf), "'%.*s' codec can't encode characters in position %lld-%lld: %.*s",
                     (int)(el < 128 ? el : 128), ep, (long long)start, (long long)(end - 1),
                     (int)(rl < 512 ? rl : 512), rp);
    } else {
        uint32_t cp = 0;
        if (op != NULL && start >= 0) {
            uint32_t bp = 0;
            for (int64_t ci = 0; ci < start && bp < ol; ci++) {
                bp += utf8_clen_at(op, ol, bp);
            }
            if (bp < ol) {
                uint32_t pos = bp;
                if (!utf8_decode_cp(op, ol, &pos, &cp)) cp = (uint8_t)op[bp];
            }
        }
        char esc[16];
        if (cp < 0x100U) snprintf(esc, sizeof(esc), "\\x%02x", cp);
        else if (cp < 0x10000U) snprintf(esc, sizeof(esc), "\\u%04x", cp);
        else snprintf(esc, sizeof(esc), "\\U%08x", cp);
        n = snprintf(buf, sizeof(buf), "'%.*s' codec can't encode character '%s' in position %lld: %.*s",
                     (int)(el < 128 ? el : 128), ep, esc, (long long)start,
                     (int)(rl < 512 ? rl : 512), rp);
    }
    cvm_decref(vm, v_enc); cvm_decref(vm, v_reason); cvm_decref(vm, v_start);
    cvm_decref(vm, v_end); cvm_decref(vm, v_obj);
    if (n < 0) n = 0;
    if ((size_t)n >= sizeof(buf)) n = (int)(sizeof(buf) - 1);
    return cvm_string_new(vm, buf, (uint32_t)n);
}

CvmValue cvm_val_to_str(CvmVM *vm, CvmValue v) {
    if (cvm_is_sstr(v) || (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_STRING)) {
        cvm_incref(v);
        return v;
    }
    if (cvm_is_smi(v)) {
        char buf[24];
        uint32_t n = cvm_int64_to_ascii(cvm_as_smi(v), buf);
        if (n <= 7U) {
            return cvm_from_sstr(buf, (uint8_t)n);
        }
        return cvm_string_new_ascii(vm, buf, n);
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INT64) {
        char buf[24];
        uint32_t n = cvm_int64_to_ascii(((const CvmInt64 *)cvm_as_obj(v))->val, buf);
        if (n <= 7U) {
            return cvm_from_sstr(buf, (uint8_t)n);
        }
        return cvm_string_new_ascii(vm, buf, n);
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_GO_PROXY) {
        return cvm_proxy_str(vm, (CvmGoProxy *)cvm_as_obj(v));
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_INSTANCE) {
        const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(v);
        CvmValue fn = inst->type->cached_str_fn;
        if (fn == CVM_NONE) {
            CvmValue k_str = cvm_string_new(vm, "__str__", 7);
            fn = cvm_type_lookup_mro(inst->type, k_str);
            cvm_decref(vm, k_str);
        }
        if (fn != CVM_UNBOUND) {
            return cvm_call_type_dunder(vm, v, fn, NULL, 0);
        }
        /* No __str__ override below object: object.__str__ dispatches
         * through the instance's resolved __repr__, including a subclass
         * override, rather than the builtin base value's representation. */
        return cvm_val_to_repr(vm, v);
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_EXC) {
        const CvmException *exc = (const CvmException *)cvm_as_obj(v);
        if (exc->exc_type != NULL && vm->type_unicode_decode_error != NULL &&
            (exc->exc_type == vm->type_unicode_decode_error ||
             cvm_type_is_subclass(exc->exc_type, vm->type_unicode_decode_error))) {
            CvmValue us = cvm_unicode_decode_error_str(vm, v);
            if (us != CVM_UNBOUND) return us;
        }
        if (exc->exc_type != NULL && vm->type_unicode_encode_error != NULL &&
            (exc->exc_type == vm->type_unicode_encode_error ||
             cvm_type_is_subclass(exc->exc_type, vm->type_unicode_encode_error))) {
            CvmValue us = cvm_unicode_encode_error_str(vm, v);
            if (us != CVM_UNBOUND) return us;
        }
        if (exc->exc_type != NULL && vm->type_os_error != NULL &&
            cvm_type_is_subclass(exc->exc_type, vm->type_os_error)) {
            CvmValue os = cvm_oserror_format_str(vm, v);
            if (os != CVM_UNBOUND) return os;
        }
        if (exc->args == NULL || exc->args->len == 0) {
            return cvm_string_new(vm, "", 0);
        }
        if (exc->args->len == 1) {
            /* KeyError.__str__ is repr(args[0]) for a single argument. */
            if (exc->exc_type != NULL && vm->type_key_error != NULL &&
                cvm_type_is_subclass(exc->exc_type, vm->type_key_error)) {
                return cvm_val_to_repr(vm, exc->args->items[0]);
            }
            return cvm_val_to_str(vm, exc->args->items[0]);
        }
        return cvm_val_to_repr(vm, cvm_from_obj(exc->args));
    }
    return cvm_val_to_repr(vm, v);
}

/* --- Format value (OP_FORMAT_VALUE) & % formatting --- */

/* Try obj.__float__()/__int__() for numeric formatting (e.g. Markup's
 * escape helper). Returns owned result or UNBOUND. */
static CvmValue cvm_try_num_dunder(CvmVM *vm, CvmValue v, const char *name) {
    if (!cvm_is_obj(v)) return CVM_UNBOUND;
    uint8_t k = cvm_as_obj(v)->kind;
    if (k != CVM_OBJ_INSTANCE) return CVM_UNBOUND;
    CvmType *t = cvm_val_type(vm, v);
    if (t == NULL) return CVM_UNBOUND;
    CvmValue kn = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmValue fn = cvm_type_lookup_mro(t, kn);
    cvm_decref(vm, kn);
    if (fn == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue r = cvm_call_value(vm, fn, &v, 1, NULL);
    if (r == CVM_UNBOUND) {
        cvm_clear_exception(vm);
        return CVM_UNBOUND;
    }
    return r;
}

static bool cvm_is_str_or_sub(CvmVM *vm, CvmValue v) {
    if (cvm_is_sstr(v)) return true;
    if (!cvm_is_obj(v)) return false;
    uint8_t k = cvm_as_obj(v)->kind;
    if (k == CVM_OBJ_STRING) return true;
    if (k == CVM_OBJ_INSTANCE && vm->type_str != NULL) {
        CvmType *t = ((CvmInstance *)cvm_as_obj(v))->type;
        return t != NULL && cvm_type_is_subclass(t, vm->type_str);
    }
    return false;
}

static CvmValue cvm_check_format_str_result(CvmVM *vm, CvmValue r) {
    if (r == CVM_UNBOUND || cvm_is_str_or_sub(vm, r)) return r;
    CvmType *rt = cvm_val_type(vm, r);
    char rtmp[8];
    const char *rp = "object";
    uint32_t rl = 6;
    if (rt != NULL) cvm_str_view(rt->name, rtmp, &rp, &rl);
    char buf[128];
    snprintf(buf, sizeof(buf), "__format__ must return str, not %.*s",
             (int)(rl < 60 ? rl : 60), rp);
    cvm_decref(vm, r);
    cvm_set_exception(vm, "TypeError", buf);
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static CvmValue cvm_format_via_dunder_cold(CvmVM *vm, CvmValue v, CvmValue spec) {
    CvmValue spec_arg = (spec == CVM_NONE || spec == CVM_UNBOUND) ? cvm_from_sstr("", 0) : spec;
    uint8_t vk = cvm_as_obj(v)->kind;
    if (vk == CVM_OBJ_GO_PROXY) {
        CvmGoProxy *gp = (CvmGoProxy *)cvm_as_obj(v);
        if ((gp->proxy_flags & CVM_PROXY_FLAG_TYPE) != 0) {
            return CVM_UNBOUND;
        }
        CvmValue k_fmt = cvm_string_new(vm, "__format__", 10);
        CvmValue pfn = cvm_proxy_getattr(vm, gp, k_fmt);
        cvm_decref(vm, k_fmt);
        if (pfn == CVM_UNBOUND) {
            if (vm->exc_pending) cvm_clear_exception(vm);
            return CVM_UNBOUND;
        }
        CvmValue r = cvm_call_value(vm, pfn, &spec_arg, 1, NULL);
        cvm_decref(vm, pfn);
        return cvm_check_format_str_result(vm, r);
    }
    if (vk == CVM_OBJ_INSTANCE) {
        CvmInstance *inst = (CvmInstance *)cvm_as_obj(v);
        CvmType *tp = inst->type;
        if (tp != NULL && tp->mro != NULL) {
            CvmValue k_fmt = cvm_string_new(vm, "__format__", 10);
            CvmValue fn = CVM_UNBOUND;
            uint32_t n = tp->mro->len;
            for (uint32_t i = 0; i < n; i++) {
                CvmType *c = (CvmType *)cvm_as_obj(tp->mro->items[i]);
                if (c == vm->type_object) break;
                if (c->dict != NULL) {
                    CvmValue found = CVM_UNBOUND;
                    if (cvm_dict_get_str(c->dict, k_fmt, &found)) {
                        fn = found;
                        break;
                    }
                }
            }
            cvm_decref(vm, k_fmt);
            if (fn != CVM_UNBOUND) {
                CvmValue r = cvm_call_type_dunder(vm, v, fn, &spec_arg, 1);
                return cvm_check_format_str_result(vm, r);
            }
        }
        CvmValue prox = cvm_proxy_base_of(v);
        if (prox != CVM_UNBOUND && cvm_is_obj(prox) && cvm_as_obj(prox)->kind == CVM_OBJ_GO_PROXY) {
            CvmValue k_fmt = cvm_string_new(vm, "__format__", 10);
            CvmValue pfn = cvm_proxy_getattr(vm, (CvmGoProxy *)cvm_as_obj(prox), k_fmt);
            cvm_decref(vm, k_fmt);
            if (pfn == CVM_UNBOUND) {
                if (vm->exc_pending) cvm_clear_exception(vm);
                return CVM_UNBOUND;
            }
            CvmValue r = cvm_call_value(vm, pfn, &spec_arg, 1, NULL);
            cvm_decref(vm, pfn);
            return cvm_check_format_str_result(vm, r);
        }
    }
    return CVM_UNBOUND;
}

CVM_COLD_HELPER static bool cvm_format_complex_cold(CvmVM *vm, CvmValue v, StrBuf *core,
                                                    char type, int precision, char sign) {
    if (!cvm_is_obj(v) || cvm_as_obj(v)->kind != CVM_OBJ_INSTANCE) return false;
    CvmInstance *inst = (CvmInstance *)cvm_as_obj(v);
    if (vm->type_complex == NULL || inst->type != vm->type_complex) {
        if (vm->type_complex == NULL || !cvm_type_is_subclass(inst->type, vm->type_complex)) {
            return false;
        }
    }
    CvmValue bv = inst->base_val;
    while (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_INSTANCE) {
        bv = ((CvmInstance *)cvm_as_obj(bv))->base_val;
    }
    if (!cvm_is_obj(bv) || cvm_as_obj(bv)->kind != CVM_OBJ_TUPLE) return false;
    const CvmTuple *t = (const CvmTuple *)cvm_as_obj(bv);
    if (t->len != 2) return false;
    if (!cvm_is_obj(t->items[0]) || cvm_as_obj(t->items[0])->kind != CVM_OBJ_FLOAT) return false;
    if (!cvm_is_obj(t->items[1]) || cvm_as_obj(t->items[1])->kind != CVM_OBJ_FLOAT) return false;
    double re = ((const CvmFloat *)cvm_as_obj(t->items[0]))->val;
    double im = ((const CvmFloat *)cvm_as_obj(t->items[1]))->val;
    if (type == '%') {
        cvm_set_exception(vm, "ValueError", "Unknown format code '%' for object of type 'complex'");
        return false;
    }
    int prec = (precision >= 0) ? precision : 6;
    char cfmt[16];
    snprintf(cfmt, sizeof(cfmt), "%%.%d%c", prec, type);
    char nbuf[128];
    if (!__builtin_signbit(re) && sign == '+') sb_append_char(core, '+');
    else if (!__builtin_signbit(re) && sign == ' ') sb_append_char(core, ' ');
    int nr = snprintf(nbuf, sizeof(nbuf), cfmt, re);
    if (nr > 0) sb_append(core, nbuf, (size_t)nr);
    if (!__builtin_signbit(im)) sb_append_char(core, '+');
    int ni = snprintf(nbuf, sizeof(nbuf), cfmt, im);
    if (ni > 0) sb_append(core, nbuf, (size_t)ni);
    sb_append_char(core, 'j');
    return true;
}

CvmValue cvm_format_value(CvmVM *vm, CvmValue val, CvmValue spec, uint8_t conversion) {
    CvmValue v = val;
    bool owned = false;
    if (conversion == 's') {
        v = cvm_val_to_str(vm, val);
        owned = true;
    } else if (conversion == 'r' || conversion == 'a') {
        v = cvm_val_to_repr(vm, val);
        owned = true;
    }
    if (v == CVM_UNBOUND) return CVM_UNBOUND;

    if (conversion == 0 && CVM_UNLIKELY(cvm_is_obj(v))) {
        uint8_t vk = cvm_as_obj(v)->kind;
        if (vk == CVM_OBJ_GO_PROXY || vk == CVM_OBJ_INSTANCE) {
            CvmValue dr = cvm_format_via_dunder_cold(vm, v, spec);
            if (dr != CVM_UNBOUND || vm->exc_pending) return dr;
        }
    }

    char tspec[8];
    const char *pspec = "";
    uint32_t lspec = 0;
    if (spec != CVM_NONE && spec != CVM_UNBOUND) {
        cvm_str_view(spec, tspec, &pspec, &lspec);
    }

    if (lspec == 0) {
        CvmValue res = cvm_val_to_str(vm, v);
        if (owned) cvm_decref(vm, v);
        return res;
    }

    /* Parse [[fill]align][sign][0][width][,][.precision][type] */
    uint32_t i = 0;
    char fill = ' ';
    char align = 0;
    if (i + 1 < lspec && (pspec[i + 1] == '<' || pspec[i + 1] == '>' || pspec[i + 1] == '^' || pspec[i + 1] == '=')) {
        fill = pspec[i];
        align = pspec[i + 1];
        i += 2;
    } else if (i < lspec && (pspec[i] == '<' || pspec[i] == '>' || pspec[i] == '^' || pspec[i] == '=')) {
        align = pspec[i++];
    }
    char sign = 0;
    if (i < lspec && (pspec[i] == '+' || pspec[i] == '-' || pspec[i] == ' ')) {
        sign = pspec[i++];
    }
    bool zero_pad = false;
    if (i < lspec && pspec[i] == '0') {
        zero_pad = true;
        i++;
    }
    uint32_t width = 0;
    while (i < lspec && pspec[i] >= '0' && pspec[i] <= '9') {
        width = width * 10U + (uint32_t)(pspec[i++] - '0');
    }
    bool grouping = false;
    if (i < lspec && pspec[i] == ',') {
        grouping = true;
        i++;
    }
    int precision = -1;
    if (i < lspec && pspec[i] == '.') {
        i++;
        precision = 0;
        while (i < lspec && pspec[i] >= '0' && pspec[i] <= '9') {
            precision = precision * 10 + (pspec[i++] - '0');
        }
    }
    char type = (i < lspec) ? pspec[i] : 0;

    StrBuf core;
    sb_init(&core, 32);
    bool is_num = false;

    /* Numeric conversion via __float__/__int__ for non-numeric objects. */
    CvmValue nv = v;
    bool nv_owned = false;
    if (type == 'f' || type == 'F' || type == 'e' || type == 'E' || type == 'g' || type == 'G' || type == '%') {
        if (!(cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_FLOAT) && !cvm_is_int_like(v)) {
            CvmValue cv = cvm_try_num_dunder(vm, v, "__float__");
            if (cv != CVM_UNBOUND) { nv = cv; nv_owned = true; }
        }
    } else if (type == 'd' || type == 'x' || type == 'X' || type == 'o' || type == 'b' || type == 'c') {
        if (!cvm_is_int_like(v)) {
            CvmValue cv = cvm_try_num_dunder(vm, v, "__int__");
            if (cv == CVM_UNBOUND) cv = cvm_try_num_dunder(vm, v, "__index__");
            if (cv != CVM_UNBOUND) { nv = cv; nv_owned = true; }
        }
    }

    if (type == 'f' || type == 'F' || type == 'e' || type == 'E' || type == 'g' || type == 'G' || type == '%') {
        is_num = true;
        if (cvm_format_complex_cold(vm, nv, &core, type, precision, sign)) {
            /* handled */
        } else if (vm->exc_pending) {
            free(core.data);
            if (nv_owned) cvm_decref(vm, nv);
            if (owned) cvm_decref(vm, v);
            return CVM_UNBOUND;
        } else {
            double d = 0.0;
            if (cvm_is_obj(nv) && cvm_as_obj(nv)->kind == CVM_OBJ_FLOAT) {
                d = ((const CvmFloat *)cvm_as_obj(nv))->val;
            } else if (cvm_is_int_like(nv)) {
                d = cvm_int_to_double(nv);
            }
            if (type == '%') d *= 100.0;
            int prec = (precision >= 0) ? precision : 6;
            char cfmt[16];
            char ct = (type == '%') ? 'f' : type;
            snprintf(cfmt, sizeof(cfmt), "%%.%d%c", prec, ct);
            char nbuf[128];
            if (d >= 0.0 && sign == '+') sb_append_char(&core, '+');
            else if (d >= 0.0 && sign == ' ') sb_append_char(&core, ' ');
            int n = snprintf(nbuf, sizeof(nbuf), cfmt, d);
            sb_append(&core, nbuf, (size_t)n);
            if (type == '%') sb_append_char(&core, '%');
        }
    } else if (cvm_is_int_like(nv) && (type == 0 || type == 'd' || type == 'x' || type == 'X' || type == 'o' || type == 'b')) {
        is_num = true;
        int base = (type == 'x' || type == 'X') ? 16 : (type == 'o' ? 8 : (type == 'b' ? 2 : 10));
        CvmValue sv = cvm_bigint_to_str(vm, nv, base);
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        cvm_str_view(sv, tmp, &p, &l);
        bool neg = (l > 0 && p[0] == '-');
        if (neg) { p++; l--; }
        if (base != 10 && l >= 2 && p[0] == '0') { p += 2; l -= 2; } /* strip 0x/0o/0b */
        if (neg) sb_append_char(&core, '-');
        else if (sign == '+') sb_append_char(&core, '+');
        else if (sign == ' ') sb_append_char(&core, ' ');
        if (grouping && base == 10 && l > 3) {
            for (uint32_t j = 0; j < l; j++) {
                if (j > 0 && ((l - j) % 3) == 0) sb_append_char(&core, ',');
                sb_append_char(&core, p[j]);
            }
        } else {
            for (uint32_t j = 0; j < l; j++) {
                char c = p[j];
                if (type == 'X' && c >= 'a' && c <= 'f') c = (char)(c - 'a' + 'A');
                sb_append_char(&core, c);
            }
        }
        cvm_decref(vm, sv);
    } else {
        CvmValue sv = cvm_val_to_str(vm, v);
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        cvm_str_view(sv, tmp, &p, &l);
        if (precision >= 0 && (uint32_t)precision < l) l = (uint32_t)precision;
        sb_append(&core, p, l);
        cvm_decref(vm, sv);
    }

    if (nv_owned) cvm_decref(vm, nv);
    if (owned) cvm_decref(vm, v);

    if (width <= core.len) {
        return sb_finish(vm, &core);
    }

    size_t pad = width - core.len;
    if (align == 0) {
        if (zero_pad && is_num) {
            fill = '0';
            align = '=';
        } else {
            align = is_num ? '>' : '<';
        }
    }

    StrBuf out;
    sb_init(&out, width + 1);
    if (align == '<') {
        sb_append(&out, core.data, core.len);
        for (size_t k = 0; k < pad; k++) sb_append_char(&out, fill);
    } else if (align == '>') {
        for (size_t k = 0; k < pad; k++) sb_append_char(&out, fill);
        sb_append(&out, core.data, core.len);
    } else if (align == '=') {
        size_t prefix = (core.len > 0 && (core.data[0] == '-' || core.data[0] == '+' || core.data[0] == ' ')) ? 1 : 0;
        if (prefix) sb_append(&out, core.data, prefix);
        for (size_t k = 0; k < pad; k++) sb_append_char(&out, fill);
        sb_append(&out, core.data + prefix, core.len - prefix);
    } else { /* '^' */
        size_t left = pad / 2;
        size_t right = pad - left;
        for (size_t k = 0; k < left; k++) sb_append_char(&out, fill);
        sb_append(&out, core.data, core.len);
        for (size_t k = 0; k < right; k++) sb_append_char(&out, fill);
    }
    free(core.data);
    return sb_finish(vm, &out);
}

CvmValue cvm_str_mod_format(CvmVM *vm, CvmValue fmt, CvmValue arg) {
    char tf[8];
    const char *pf = NULL;
    uint32_t lf = 0;
    if (!cvm_str_view(fmt, tf, &pf, &lf)) {
        cvm_set_exception(vm, "TypeError", "expected str for % formatting");
        return CVM_UNBOUND;
    }

    const CvmValue *args = &arg;
    uint32_t nargs = 1;
    CvmDict *mapping = NULL;
    CvmValue eff_arg = arg;
    if (cvm_is_obj(eff_arg) && cvm_as_obj(eff_arg)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(eff_arg))->base_val;
        if (bv != CVM_UNBOUND) eff_arg = bv;
    }
    if (cvm_is_obj(eff_arg)) {
        uint8_t k = cvm_as_obj(eff_arg)->kind;
        if (k == CVM_OBJ_TUPLE) {
            const CvmTuple *t = (const CvmTuple *)cvm_as_obj(eff_arg);
            args = t->items;
            nargs = t->len;
        } else if (k == CVM_OBJ_DICT && cvm_as_obj(arg)->kind == CVM_OBJ_DICT) {
            mapping = (CvmDict *)cvm_as_obj(eff_arg);
        }
    }
    /* Generic mapping arg (e.g. Markup's escape helper wrapping a dict):
     * resolved via subscript when a %(key)s placeholder appears. */
    CvmValue mapping_val = CVM_UNBOUND;
    if (mapping == NULL && cvm_is_obj(arg) &&
        (cvm_as_obj(arg)->kind == CVM_OBJ_INSTANCE || cvm_as_obj(arg)->kind == CVM_OBJ_GO_PROXY)) {
        CvmType *at = cvm_val_type(vm, arg);
        CvmValue kgi = cvm_string_new(vm, "__getitem__", 11);
        CvmValue gifn = (at != NULL) ? cvm_type_lookup_mro(at, kgi) : CVM_UNBOUND;
        cvm_decref(vm, kgi);
        if (gifn != CVM_UNBOUND) mapping_val = arg;
    }

    StrBuf sb;
    sb_init(&sb, lf + 16);
    uint32_t arg_idx = 0;

    for (uint32_t i = 0; i < lf; i++) {
        if (pf[i] != '%') {
            sb_append_char(&sb, pf[i]);
            continue;
        }
        if (i + 1 < lf && pf[i + 1] == '%') {
            sb_append_char(&sb, '%');
            i++;
            continue;
        }
        i++;
        /* Optional mapping key %(name)s */
        CvmValue cur = CVM_UNBOUND;
        bool cur_owned = false;
        bool have_key = false;
        if (i < lf && pf[i] == '(') {
            i++;
            uint32_t kstart = i;
            while (i < lf && pf[i] != ')') i++;
            if (i >= lf || (mapping == NULL && mapping_val == CVM_UNBOUND)) {
                free(sb.data);
                cvm_set_exception(vm, "TypeError", "format requires a mapping");
                return CVM_UNBOUND;
            }
            CvmValue kv = cvm_string_new(vm, pf + kstart, i - kstart);
            if (mapping != NULL) {
                bool found = cvm_dict_get(mapping, kv, &cur);
                cvm_decref(vm, kv);
                if (!found) {
                    free(sb.data);
                    cvm_set_exception(vm, "KeyError", "format key not found");
                    return CVM_UNBOUND;
                }
            } else {
                cur = cvm_vm_subscr_get(vm, mapping_val, kv);
                cur_owned = true;
                cvm_decref(vm, kv);
                if (cur == CVM_UNBOUND) {
                    free(sb.data);
                    return CVM_UNBOUND;
                }
            }
            have_key = true;
            i++; /* skip ')' */
        }

        /* Collect flags/width/precision into a spec string, supporting
         * dynamic `*` width/precision arguments (printf order: width,
         * precision, value). */
        char spec_buf[128];
        size_t sp_len = 0;
        while (i < lf && (pf[i] == '-' || pf[i] == '+' || pf[i] == ' ' || pf[i] == '0' || pf[i] == '#')) {
            if (sp_len + 2 < sizeof(spec_buf)) spec_buf[sp_len++] = (pf[i] == '-') ? '<' : pf[i];
            i++;
        }
        if (i < lf && pf[i] == '*') {
            i++;
            if (!have_key) {
                if (arg_idx >= nargs) {
                    free(sb.data);
                    cvm_set_exception(vm, "TypeError", "not enough arguments for format string");
                    return CVM_UNBOUND;
                }
                int64_t w = 0;
                if (!cvm_val_as_i64(args[arg_idx++], &w)) {
                    free(sb.data);
                    cvm_set_exception(vm, "TypeError", "* wants int");
                    return CVM_UNBOUND;
                }
                if (w < 0) {
                    if (sp_len + 2 < sizeof(spec_buf)) spec_buf[sp_len++] = '<';
                    w = -w;
                }
                char wb[32];
                int wn = snprintf(wb, sizeof(wb), "%lld", (long long)w);
                if (wn > 0) {
                    if (sp_len + (size_t)wn + 2 < sizeof(spec_buf)) {
                        memcpy(spec_buf + sp_len, wb, (size_t)wn);
                        sp_len += (size_t)wn;
                    }
                }
            }
        } else {
            while (i < lf && pf[i] >= '0' && pf[i] <= '9') {
                if (sp_len + 2 < sizeof(spec_buf)) spec_buf[sp_len++] = pf[i];
                i++;
            }
        }
        if (i < lf && pf[i] == '.') {
            i++;
            if (i < lf && pf[i] == '*') {
                i++;
                if (!have_key) {
                    if (arg_idx >= nargs) {
                        free(sb.data);
                        cvm_set_exception(vm, "TypeError", "not enough arguments for format string");
                        return CVM_UNBOUND;
                    }
                    int64_t p = 0;
                    if (!cvm_val_as_i64(args[arg_idx++], &p)) {
                        free(sb.data);
                        cvm_set_exception(vm, "TypeError", ".* wants int");
                        return CVM_UNBOUND;
                    }
                    if (p >= 0) {
                        char pb[32];
                        int pn = snprintf(pb, sizeof(pb), ".%lld", (long long)p);
                        if (pn > 0 && sp_len + (size_t)pn + 2 < sizeof(spec_buf)) {
                            memcpy(spec_buf + sp_len, pb, (size_t)pn);
                            sp_len += (size_t)pn;
                        }
                    }
                }
            } else {
                if (sp_len + 2 < sizeof(spec_buf)) spec_buf[sp_len++] = '.';
                while (i < lf && pf[i] >= '0' && pf[i] <= '9') {
                    if (sp_len + 2 < sizeof(spec_buf)) spec_buf[sp_len++] = pf[i];
                    i++;
                }
            }
        }
        if (i >= lf) {
            free(sb.data);
            if (cur_owned) cvm_decref(vm, cur);
            cvm_set_exception(vm, "ValueError", "incomplete format");
            return CVM_UNBOUND;
        }
        char conv = pf[i];
        uint8_t fconv = 0;
        if (!have_key) {
            if (arg_idx >= nargs) {
                free(sb.data);
                cvm_set_exception(vm, "TypeError", "not enough arguments for format string");
                return CVM_UNBOUND;
            }
            cur = args[arg_idx++];
        }
        /* %d/%i/%u of a float truncate toward zero in CPython. */
        if ((conv == 'd' || conv == 'i' || conv == 'u') &&
            cvm_is_obj(cur) && cvm_as_obj(cur)->kind == CVM_OBJ_FLOAT) {
            double dv = ((const CvmFloat *)cvm_as_obj(cur))->val;
            if (dv >= -9.0e18 && dv <= 9.0e18) {
                CvmValue niv = cvm_int_from_i64(vm, (int64_t)dv);
                if (cur_owned) cvm_decref(vm, cur);
                cur = niv;
                cur_owned = true;
            }
        }
        if (conv == 's') { fconv = 's'; }
        else if (conv == 'r') { fconv = 'r'; }
        else if (conv == 'i' || conv == 'u') { spec_buf[sp_len++] = 'd'; }
        else { spec_buf[sp_len++] = conv; }
        spec_buf[sp_len] = '\0';

        CvmValue spv = cvm_string_new(vm, spec_buf, (uint32_t)sp_len);
        CvmValue formatted = cvm_format_value(vm, cur, spv, fconv);
        cvm_decref(vm, spv);
        if (formatted == CVM_UNBOUND) {
            free(sb.data);
            if (cur_owned) cvm_decref(vm, cur);
            return CVM_UNBOUND;
        }
        char tmp[8]; const char *fp = NULL; uint32_t fl = 0;
        cvm_str_view(formatted, tmp, &fp, &fl);
        sb_append(&sb, fp, fl);
        cvm_decref(vm, formatted);
        if (cur_owned) cvm_decref(vm, cur);
    }
    if (mapping == NULL && mapping_val == CVM_UNBOUND && arg_idx < nargs) {
        free(sb.data);
        cvm_set_exception(vm, "TypeError", "not all arguments converted during string formatting");
        return CVM_UNBOUND;
    }
    return sb_finish(vm, &sb);
}

/* --- Native str methods --- */

static bool expect_str_self(CvmVM *vm, const CvmValue *args, uint32_t argc,
                            char tmp[8], const char **out_p, uint32_t *out_l) {
    if (argc < 1 || !cvm_str_view(args[0], tmp, out_p, out_l)) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'str' object");
        return false;
    }
    return true;
}

static CvmValue str_m_getitem(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char tself[8]; const char *pself = NULL; uint32_t lself = 0;
    if (!expect_str_self(vm, args, argc, tself, &pself, &lself)) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "str.__getitem__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmValue key = args[1];
    CvmValue selfv = args[0];
    if (cvm_is_obj(selfv) && cvm_as_obj(selfv)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(selfv))->base_val;
        if (bv != CVM_UNBOUND && (cvm_is_sstr(bv) || (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_STRING))) {
            selfv = bv;
        }
    }
    if (cvm_is_obj(key) && cvm_as_obj(key)->kind == CVM_OBJ_SLICE) {
        CvmSlice *sl = (CvmSlice *)cvm_as_obj(key);
        return cvm_str_slice(vm, selfv, sl->start, sl->stop, sl->step);
    }
    int64_t idx = 0;
    if (!cvm_val_as_index_i64(vm, key, &idx)) {
        if (!vm->exc_pending) {
            cvm_set_exception(vm, "TypeError", "string indices must be integers or slices");
        }
        return CVM_UNBOUND;
    }
    return cvm_str_getitem(vm, selfv, idx);
}

static CvmValue str_m_add(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "str.__add__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    char t1[8], t2[8];
    const char *p1 = NULL, *p2 = NULL;
    uint32_t l1 = 0, l2 = 0;
    if (!cvm_str_view(args[0], t1, &p1, &l1) || !cvm_str_view(args[1], t2, &p2, &l2)) {
        return CVM_NOT_IMPL;
    }
    char *buf = (char *)malloc((size_t)l1 + l2 + 1U);
    if (!buf) abort();
    memcpy(buf, p1, l1);
    memcpy(buf + l1, p2, l2);
    CvmValue r = cvm_string_new(vm, buf, l1 + l2);
    free(buf);
    return r;
}

static CvmValue str_m_mul(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "str.__mul__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    /* Reflected form: int.__mul__ returned NotImplemented, self is the int. */
    CvmValue str_v = args[0], n_v = args[1];
    int64_t n = 0;
    if (!cvm_val_as_i64(n_v, &n)) {
        if (cvm_val_as_i64(str_v, &n)) {
            CvmValue tv = str_v;
            str_v = n_v;
            n_v = tv;
            if (!cvm_val_as_i64(n_v, &n)) return CVM_NOT_IMPL;
        } else {
            return CVM_NOT_IMPL;
        }
    }
    char t1[8];
    const char *p1 = NULL;
    uint32_t l1 = 0;
    if (!cvm_str_view(str_v, t1, &p1, &l1)) return CVM_NOT_IMPL;
    if (n <= 0 || l1 == 0) return cvm_string_new(vm, "", 0);
    if ((uint64_t)n > (uint64_t)(0xFFFFFFFFU / (l1 ? l1 : 1U))) {
        cvm_set_exception(vm, "OverflowError", "repeated string is too long");
        return CVM_UNBOUND;
    }
    uint32_t total = l1 * (uint32_t)n;
    char *buf = (char *)malloc((size_t)total + 1U);
    if (!buf) abort();
    for (int64_t i = 0; i < n; i++) memcpy(buf + (size_t)i * l1, p1, l1);
    CvmValue r = cvm_string_new(vm, buf, total);
    free(buf);
    return r;
}

static CvmValue str_m_mod(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "str.__mod__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    return cvm_str_mod_format(vm, args[0], args[1]);
}

static CvmValue str_m_rmod(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "str.__rmod__() takes exactly one argument");
        return CVM_UNBOUND;
    }
    if (!cvm_is_str_or_sub(vm, args[1])) {
        return CVM_NOT_IMPL;
    }
    return cvm_str_mod_format(vm, args[1], args[0]);
}

__attribute__((noinline))
CvmValue cvm_bytes_mod_format(CvmVM *vm, CvmValue fmt, CvmValue arg) {
    const uint8_t *pf = NULL;
    uint32_t lf = 0;
    if (!cvm_bytes_view(fmt, &pf, &lf)) {
        cvm_set_exception(vm, "TypeError", "expected bytes for % formatting");
        return CVM_UNBOUND;
    }
    bool as_ba = cvm_is_obj(fmt) && cvm_as_obj(fmt)->kind == CVM_OBJ_BYTEARRAY;

    const CvmValue *args = &arg;
    uint32_t nargs = 1;
    CvmDict *mapping = NULL;
    CvmValue eff_arg = arg;
    if (cvm_is_obj(eff_arg) && cvm_as_obj(eff_arg)->kind == CVM_OBJ_INSTANCE) {
        CvmValue bv = ((CvmInstance *)cvm_as_obj(eff_arg))->base_val;
        if (bv != CVM_UNBOUND) eff_arg = bv;
    }
    if (cvm_is_obj(eff_arg)) {
        uint8_t k = cvm_as_obj(eff_arg)->kind;
        if (k == CVM_OBJ_TUPLE) {
            const CvmTuple *t = (const CvmTuple *)cvm_as_obj(eff_arg);
            args = t->items;
            nargs = t->len;
        } else if (k == CVM_OBJ_DICT && cvm_as_obj(arg)->kind == CVM_OBJ_DICT) {
            mapping = (CvmDict *)cvm_as_obj(eff_arg);
        }
    }

    StrBuf sb;
    sb_init(&sb, lf + 16);
    uint32_t arg_idx = 0;

    for (uint32_t i = 0; i < lf; i++) {
        if (pf[i] != '%') {
            sb_append_char(&sb, (char)pf[i]);
            continue;
        }
        if (i + 1 < lf && pf[i + 1] == '%') {
            sb_append_char(&sb, '%');
            i++;
            continue;
        }
        i++;
        CvmValue cur = CVM_UNBOUND;
        bool cur_owned = false;
        if (i < lf && pf[i] == '(') {
            i++;
            uint32_t kstart = i;
            while (i < lf && pf[i] != ')') i++;
            if (i >= lf || mapping == NULL) {
                free(sb.data);
                cvm_set_exception(vm, "TypeError", "format requires a mapping");
                return CVM_UNBOUND;
            }
            CvmValue kv = cvm_from_obj(cvm_bytes_new(vm, pf + kstart, i - kstart));
            bool found = cvm_dict_get(mapping, kv, &cur);
            cvm_decref(vm, kv);
            if (!found) {
                free(sb.data);
                cvm_set_exception(vm, "KeyError", "format key not found");
                return CVM_UNBOUND;
            }
            i++; /* skip ')' */
        }

        /* Parse flags: #, 0, -, space, + */
        bool flag_alt = false, flag_zero = false, flag_left = false, flag_space = false, flag_plus = false;
        while (i < lf) {
            uint8_t fc = pf[i];
            if (fc == '#') flag_alt = true;
            else if (fc == '0') flag_zero = true;
            else if (fc == '-') flag_left = true;
            else if (fc == ' ') flag_space = true;
            else if (fc == '+') flag_plus = true;
            else break;
            i++;
        }
        int width = 0;
        if (i < lf && pf[i] == '*') {
            i++;
            if (arg_idx >= nargs) {
                free(sb.data);
                cvm_set_exception(vm, "TypeError", "not enough arguments for format string");
                return CVM_UNBOUND;
            }
            int64_t w = 0;
            if (!cvm_val_as_i64(args[arg_idx++], &w)) {
                free(sb.data);
                cvm_set_exception(vm, "TypeError", "* wants int");
                return CVM_UNBOUND;
            }
            if (w < 0) { flag_left = true; w = -w; }
            width = (int)w;
        } else {
            while (i < lf && pf[i] >= '0' && pf[i] <= '9') {
                width = width * 10 + (int)(pf[i] - '0');
                i++;
            }
        }
        int prec = -1;
        if (i < lf && pf[i] == '.') {
            i++;
            if (i < lf && pf[i] == '*') {
                i++;
                if (arg_idx >= nargs) {
                    free(sb.data);
                    cvm_set_exception(vm, "TypeError", "not enough arguments for format string");
                    return CVM_UNBOUND;
                }
                int64_t p = 0;
                if (!cvm_val_as_i64(args[arg_idx++], &p)) {
                    free(sb.data);
                    cvm_set_exception(vm, "TypeError", "* wants int");
                    return CVM_UNBOUND;
                }
                prec = p < 0 ? 0 : (int)p;
            } else {
                prec = 0;
                while (i < lf && pf[i] >= '0' && pf[i] <= '9') {
                    prec = prec * 10 + (int)(pf[i] - '0');
                    i++;
                }
            }
        }
        if (i < lf && (pf[i] == 'h' || pf[i] == 'l' || pf[i] == 'L')) i++;
        if (i >= lf) {
            free(sb.data);
            if (cur_owned) cvm_decref(vm, cur);
            cvm_set_exception(vm, "ValueError", "incomplete format");
            return CVM_UNBOUND;
        }
        uint8_t conv = pf[i];
        if (cur == CVM_UNBOUND) {
            if (arg_idx >= nargs) {
                free(sb.data);
                cvm_set_exception(vm, "TypeError", "not enough arguments for format string");
                return CVM_UNBOUND;
            }
            cur = args[arg_idx++];
        }

        if (conv == 'b' || conv == 's') {
            const uint8_t *bp = NULL;
            uint32_t bl = 0;
            if (!cvm_bytes_view(cur, &bp, &bl)) {
                if (cur_owned) cvm_decref(vm, cur);
                free(sb.data);
                cvm_set_exception(vm, "TypeError", "%b requires a bytes-like object, or an object that implements __bytes__");
                return CVM_UNBOUND;
            }
            uint32_t out_len = (prec >= 0 && (uint32_t)prec < bl) ? (uint32_t)prec : bl;
            int pad = (width > (int)out_len) ? (width - (int)out_len) : 0;
            if (!flag_left) { for (int k = 0; k < pad; k++) sb_append_char(&sb, ' '); }
            if (out_len > 0) sb_append(&sb, (const char *)bp, out_len);
            if (flag_left)  { for (int k = 0; k < pad; k++) sb_append_char(&sb, ' '); }
        } else if (conv == 'a' || conv == 'r') {
            CvmValue rv = cvm_val_to_repr(vm, cur);
            if (rv == CVM_UNBOUND) {
                if (cur_owned) cvm_decref(vm, cur);
                free(sb.data);
                return CVM_UNBOUND;
            }
            char tmp[8]; const char *rp = NULL; uint32_t rl = 0;
            cvm_str_view(rv, tmp, &rp, &rl);
            uint32_t out_len = (prec >= 0 && (uint32_t)prec < rl) ? (uint32_t)prec : rl;
            int pad = (width > (int)out_len) ? (width - (int)out_len) : 0;
            if (!flag_left) { for (int k = 0; k < pad; k++) sb_append_char(&sb, ' '); }
            if (out_len > 0) sb_append(&sb, rp, out_len);
            if (flag_left)  { for (int k = 0; k < pad; k++) sb_append_char(&sb, ' '); }
            cvm_decref(vm, rv);
        } else if (conv == 'c') {
            uint8_t ch = 0;
            int64_t iv = 0;
            const uint8_t *bp = NULL; uint32_t bl = 0;
            if (cvm_val_as_i64(cur, &iv)) {
                if (iv < 0 || iv > 255) {
                    if (cur_owned) cvm_decref(vm, cur);
                    free(sb.data);
                    cvm_set_exception(vm, "OverflowError", "%c arg not in range(256)");
                    return CVM_UNBOUND;
                }
                ch = (uint8_t)iv;
            } else if (cvm_bytes_view(cur, &bp, &bl) && bl == 1) {
                ch = bp[0];
            } else {
                if (cur_owned) cvm_decref(vm, cur);
                free(sb.data);
                cvm_set_exception(vm, "TypeError", "%c requires an integer in range(256) or a single byte");
                return CVM_UNBOUND;
            }
            int pad = (width > 1) ? (width - 1) : 0;
            if (!flag_left) { for (int k = 0; k < pad; k++) sb_append_char(&sb, ' '); }
            sb_append_char(&sb, (char)ch);
            if (flag_left)  { for (int k = 0; k < pad; k++) sb_append_char(&sb, ' '); }
        } else if (conv == 'd' || conv == 'i' || conv == 'u' || conv == 'o' || conv == 'x' || conv == 'X') {
            int64_t iv = 0;
            if (!cvm_val_as_i64(cur, &iv)) {
                if (cvm_is_obj(cur) && cvm_as_obj(cur)->kind == CVM_OBJ_FLOAT) {
                    iv = (int64_t)((const CvmFloat *)cvm_as_obj(cur))->val;
                } else {
                    if (cur_owned) cvm_decref(vm, cur);
                    free(sb.data);
                    cvm_set_exception(vm, "TypeError", "%d format: a real number is required");
                    return CVM_UNBOUND;
                }
            }
            char cfmt[32];
            int fi = 0;
            cfmt[fi++] = '%';
            if (flag_alt) cfmt[fi++] = '#';
            if (flag_left) cfmt[fi++] = '-';
            else if (flag_zero && prec < 0) cfmt[fi++] = '0';
            if (flag_plus) cfmt[fi++] = '+';
            else if (flag_space) cfmt[fi++] = ' ';
            if (width > 0) fi += snprintf(cfmt + fi, sizeof(cfmt) - (size_t)fi, "%d", width);
            if (prec >= 0) fi += snprintf(cfmt + fi, sizeof(cfmt) - (size_t)fi, ".%d", prec);
            char buf[128];
            int n = 0;
            if (conv == 'o' || conv == 'x' || conv == 'X') {
                bool neg = iv < 0;
                uint64_t uv = neg ? (uint64_t)(-(iv + 1)) + 1ULL : (uint64_t)iv;
                cfmt[fi++] = 'l'; cfmt[fi++] = 'l'; cfmt[fi++] = (char)conv; cfmt[fi] = '\0';
                if (neg) {
                    char tmp2[128];
                    int m = snprintf(tmp2, sizeof(tmp2), "%c%s", '-', "");
                    (void)m;
                    char num[96];
                    int nn = snprintf(num, sizeof(num), (conv == 'o') ? "%llo" : (conv == 'x' ? "%llx" : "%llX"), (unsigned long long)uv);
                    n = snprintf(buf, sizeof(buf), "-%.*s", nn, num);
                } else {
                    n = snprintf(buf, sizeof(buf), cfmt, (unsigned long long)uv);
                }
            } else {
                cfmt[fi++] = 'l'; cfmt[fi++] = 'l'; cfmt[fi++] = 'd'; cfmt[fi] = '\0';
                n = snprintf(buf, sizeof(buf), cfmt, (long long)iv);
            }
            if (n > 0) sb_append(&sb, buf, (uint32_t)n);
        } else if (conv == 'f' || conv == 'F' || conv == 'e' || conv == 'E' || conv == 'g' || conv == 'G') {
            double dv = 0.0;
            int64_t iv = 0;
            if (cvm_is_obj(cur) && cvm_as_obj(cur)->kind == CVM_OBJ_FLOAT) {
                dv = ((const CvmFloat *)cvm_as_obj(cur))->val;
            } else if (cvm_val_as_i64(cur, &iv)) {
                dv = (double)iv;
            } else {
                if (cur_owned) cvm_decref(vm, cur);
                free(sb.data);
                cvm_set_exception(vm, "TypeError", "must be real number");
                return CVM_UNBOUND;
            }
            char cfmt[32];
            int fi = 0;
            cfmt[fi++] = '%';
            if (flag_alt) cfmt[fi++] = '#';
            if (flag_left) cfmt[fi++] = '-';
            else if (flag_zero) cfmt[fi++] = '0';
            if (flag_plus) cfmt[fi++] = '+';
            else if (flag_space) cfmt[fi++] = ' ';
            if (width > 0) fi += snprintf(cfmt + fi, sizeof(cfmt) - (size_t)fi, "%d", width);
            if (prec >= 0) fi += snprintf(cfmt + fi, sizeof(cfmt) - (size_t)fi, ".%d", prec);
            cfmt[fi++] = (char)conv; cfmt[fi] = '\0';
            char buf[256];
            int n = snprintf(buf, sizeof(buf), cfmt, dv);
            if (n > 0) sb_append(&sb, buf, (uint32_t)n);
        } else {
            if (cur_owned) cvm_decref(vm, cur);
            free(sb.data);
            cvm_set_exception(vm, "ValueError", "unsupported format character");
            return CVM_UNBOUND;
        }
        if (cur_owned) cvm_decref(vm, cur);
    }

    if (mapping == NULL && arg_idx < nargs) {
        free(sb.data);
        cvm_set_exception(vm, "TypeError", "not all arguments converted during bytes formatting");
        return CVM_UNBOUND;
    }

    CvmValue res = as_ba ? cvm_from_obj(cvm_bytearray_new(vm, (const uint8_t *)sb.data, sb.len))
                         : cvm_from_obj(cvm_bytes_new(vm, (const uint8_t *)sb.data, sb.len));
    free(sb.data);
    return res;
}

static CvmValue str_m_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)vm; (void)kwargs;
    if (argc != 2) return CVM_NOT_IMPL;
    char t1[8], t2[8];
    const char *p1 = NULL, *p2 = NULL;
    uint32_t l1 = 0, l2 = 0;
    if (!cvm_str_view(args[0], t1, &p1, &l1) || !cvm_str_view(args[1], t2, &p2, &l2)) {
        return CVM_NOT_IMPL;
    }
    bool eq = (l1 == l2) && (l1 == 0 || memcmp(p1, p2, l1) == 0);
    return cvm_from_bool(eq);
}

static CvmValue str_m_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    CvmValue r = str_m_eq(vm, args, argc, kwargs);
    if (r == CVM_NOT_IMPL || r == CVM_UNBOUND) return r;
    return cvm_from_bool(r == CVM_FALSE);
}

enum CvmStrOrdOp { CVM_STR_LT, CVM_STR_LE, CVM_STR_GT, CVM_STR_GE };

static CvmValue str_m_ord(CvmVM *vm, const CvmValue *args, uint32_t argc, int op) {
    (void)vm;
    if (argc != 2) return CVM_NOT_IMPL;
    char t1[8], t2[8];
    const char *p1 = NULL, *p2 = NULL;
    uint32_t l1 = 0, l2 = 0;
    if (!cvm_str_view(args[0], t1, &p1, &l1) || !cvm_str_view(args[1], t2, &p2, &l2)) {
        return CVM_NOT_IMPL;
    }
    int c = cvm_str_cmp(args[0], args[1]);
    switch (op) {
    case CVM_STR_LT: return cvm_from_bool(c < 0);
    case CVM_STR_LE: return cvm_from_bool(c <= 0);
    case CVM_STR_GT: return cvm_from_bool(c > 0);
    default: return cvm_from_bool(c >= 0);
    }
}

static CvmValue str_m_lt(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return str_m_ord(vm, a, n, CVM_STR_LT); }
static CvmValue str_m_le(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return str_m_ord(vm, a, n, CVM_STR_LE); }
static CvmValue str_m_gt(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return str_m_ord(vm, a, n, CVM_STR_GT); }
static CvmValue str_m_ge(CvmVM *vm, const CvmValue *a, uint32_t n, CvmDict *k) { (void)k; return str_m_ord(vm, a, n, CVM_STR_GE); }

static CvmValue str_m_join(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char tsep[8]; const char *psep = NULL; uint32_t lsep = 0;
    if (!expect_str_self(vm, args, argc, tsep, &psep, &lsep)) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "str.join() takes exactly one argument");
        return CVM_UNBOUND;
    }
    /* Fast path: list/tuple of plain strings joined into one exact-size
     * allocation (no iterator churn, no doubling-copy growth). */
    {
        CvmValue cont = args[1];
        const CvmValue *items = NULL;
        uint32_t nitems = 0;
        if (cvm_is_obj(cont)) {
            const CvmObjHeader *h = cvm_as_obj(cont);
            if (h->kind == CVM_OBJ_LIST) {
                const CvmList *lst = (const CvmList *)h;
                items = lst->items;
                nitems = lst->len;
            } else if (h->kind == CVM_OBJ_TUPLE) {
                const CvmTuple *t = (const CvmTuple *)h;
                items = t->items;
                nitems = t->len;
            }
        }
        if (items != NULL) {
            if (nitems == 0) {
                return cvm_from_sstr("", 0);
            }
            if (nitems == 1) {
                CvmValue only = items[0];
                if (cvm_is_sstr(only) ||
                    (cvm_is_obj(only) && cvm_as_obj(only)->kind == CVM_OBJ_STRING)) {
                    cvm_incref(only);
                    return only;
                }
            }
            uint64_t total = 0;
            bool ok = true;
            for (uint32_t i = 0; i < nitems; i++) {
                char ti[8]; const char *pi = NULL; uint32_t li = 0;
                if (!cvm_str_view(items[i], ti, &pi, &li)) { ok = false; break; }
                total += li + (i > 0 ? lsep : 0);
                if (total > 0x7fffffffULL) { ok = false; break; }
            }
            if (ok) {
                if (total <= 7U) {
                    char buf[8];
                    size_t pos = 0;
                    for (uint32_t i = 0; i < nitems; i++) {
                        char ti[8]; const char *pi = NULL; uint32_t li = 0;
                        if (i > 0 && lsep > 0) { memcpy(buf + pos, psep, lsep); pos += lsep; }
                        cvm_str_view(items[i], ti, &pi, &li);
                        if (li > 0) memcpy(buf + pos, pi, li);
                        pos += li;
                    }
                    return cvm_string_new(vm, buf, (uint32_t)pos);
                }
                char *data = NULL;
                CvmValue res = cvm_string_alloc_uninit(vm, (uint32_t)total, &data);
                size_t pos = 0;
                if (lsep == 0) {
                    for (uint32_t i = 0; i < nitems; i++) {
                        CvmValue itv = items[i];
                        if (cvm_is_sstr(itv)) {
                            uint32_t li = cvm_sstr_len(itv);
                            if (li > 0) {
                                char ti[8];
                                cvm_sstr_bytes(itv, ti);
                                memcpy(data + pos, ti, li);
                                pos += li;
                            }
                        } else if (cvm_is_obj(itv) && cvm_as_obj(itv)->kind == CVM_OBJ_STRING) {
                            const CvmString *ps_i = (const CvmString *)cvm_as_obj(itv);
                            if (ps_i->len > 0) {
                                memcpy(data + pos, ps_i->data, ps_i->len);
                                pos += ps_i->len;
                            }
                        } else {
                            char ti[8]; const char *pi = NULL; uint32_t li = 0;
                            cvm_str_view(itv, ti, &pi, &li);
                            if (li > 0) { memcpy(data + pos, pi, li); pos += li; }
                        }
                    }
                } else {
                    for (uint32_t i = 0; i < nitems; i++) {
                        if (i > 0) { memcpy(data + pos, psep, lsep); pos += lsep; }
                        CvmValue itv = items[i];
                        if (cvm_is_sstr(itv)) {
                            uint32_t li = cvm_sstr_len(itv);
                            if (li > 0) {
                                char ti[8];
                                cvm_sstr_bytes(itv, ti);
                                memcpy(data + pos, ti, li);
                                pos += li;
                            }
                        } else if (cvm_is_obj(itv) && cvm_as_obj(itv)->kind == CVM_OBJ_STRING) {
                            const CvmString *ps_i = (const CvmString *)cvm_as_obj(itv);
                            if (ps_i->len > 0) {
                                memcpy(data + pos, ps_i->data, ps_i->len);
                                pos += ps_i->len;
                            }
                        } else {
                            char ti[8]; const char *pi = NULL; uint32_t li = 0;
                            cvm_str_view(itv, ti, &pi, &li);
                            if (li > 0) { memcpy(data + pos, pi, li); pos += li; }
                        }
                    }
                }
                cvm_string_finalize(res);
                return res;
            }
        }
    }
    /* Fast path: direct CvmGenerator -> StrBuf drain (e.g. Jinja2 "".join(root()))
     * without cvm_get_iter / cvm_iter_next boxing. Unwraps str subclasses (e.g. Markup). */
    if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_GEN) {
        CvmGenerator *gen = (CvmGenerator *)cvm_as_obj(args[1]);
        StrBuf sb;
        sb_init(&sb, 512);
        bool first = true;
        for (;;) {
            bool ex = false;
            CvmValue item = cvm_gen_resume_dispatch(vm, gen, CVM_NONE, false, CVM_UNBOUND, &ex);
            if (ex) break;
            if (CVM_UNLIKELY(item == CVM_UNBOUND)) {
                free(sb.data);
                return CVM_UNBOUND;
            }
            if (cvm_is_sstr(item)) {
                char ti[8];
                uint8_t li = cvm_sstr_len(item);
                cvm_sstr_bytes(item, ti);
                if (!first && lsep > 0) sb_append(&sb, psep, lsep);
                first = false;
                if (li > 0) {
                    if (CVM_LIKELY(sb.len + li <= sb.cap)) {
                        memcpy(sb.data + sb.len, ti, li);
                        sb.len += li;
                    } else {
                        sb_append(&sb, ti, li);
                    }
                }
            } else if (cvm_is_obj(item)) {
                CvmObjHeader *ih = cvm_as_obj(item);
                if (ih->kind == CVM_OBJ_STRING) {
                    const CvmString *ps = (const CvmString *)ih;
                    if (!first && lsep > 0) sb_append(&sb, psep, lsep);
                    first = false;
                    if (ps->len > 0) {
                        if (CVM_LIKELY(sb.len + ps->len <= sb.cap)) {
                            memcpy(sb.data + sb.len, ps->data, ps->len);
                            sb.len += ps->len;
                        } else {
                            sb_append(&sb, ps->data, ps->len);
                        }
                    }
                } else if (ih->kind == CVM_OBJ_INSTANCE) {
                    CvmValue bv = ((const CvmInstance *)ih)->base_val;
                    char ti[8]; const char *pi = NULL; uint32_t li = 0;
                    if (bv != CVM_UNBOUND && cvm_str_view(bv, ti, &pi, &li)) {
                        if (!first && lsep > 0) sb_append(&sb, psep, lsep);
                        first = false;
                        if (li > 0) {
                            if (CVM_LIKELY(sb.len + li <= sb.cap)) {
                                memcpy(sb.data + sb.len, pi, li);
                                sb.len += li;
                            } else {
                                sb_append(&sb, pi, li);
                            }
                        }
                    } else {
                        cvm_decref(vm, item);
                        free(sb.data);
                        cvm_set_exception(vm, "TypeError", "sequence item: expected str instance");
                        return CVM_UNBOUND;
                    }
                } else {
                    cvm_decref(vm, item);
                    free(sb.data);
                    cvm_set_exception(vm, "TypeError", "sequence item: expected str instance");
                    return CVM_UNBOUND;
                }
            } else {
                free(sb.data);
                cvm_set_exception(vm, "TypeError", "sequence item: expected str instance");
                return CVM_UNBOUND;
            }
            cvm_decref(vm, item);
        }
        return sb_finish(vm, &sb);
    }
    CvmValue it = cvm_get_iter(vm, args[1]);
    if (it == CVM_UNBOUND) return CVM_UNBOUND;
    StrBuf sb;
    sb_init(&sb, 64);
    bool first = true;
    for (;;) {
        bool ex = false;
        CvmValue item = cvm_iter_next(vm, it, &ex);
        if (ex) break;
        if (item == CVM_UNBOUND) {
            free(sb.data);
            cvm_decref(vm, it);
            return CVM_UNBOUND;
        }
        char ti[8]; const char *pi = NULL; uint32_t li = 0;
        if (!cvm_str_view(item, ti, &pi, &li)) {
            cvm_decref(vm, item);
            cvm_decref(vm, it);
            free(sb.data);
            cvm_set_exception(vm, "TypeError", "sequence item: expected str instance");
            return CVM_UNBOUND;
        }
        if (!first && lsep > 0) sb_append(&sb, psep, lsep);
        first = false;
        sb_append(&sb, pi, li);
        cvm_decref(vm, item);
    }
    cvm_decref(vm, it);
    return sb_finish(vm, &sb);
}

static bool is_py_space(unsigned char c) {
    return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f';
}

static CvmValue str_m_split(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    CvmValue sep_v = (argc >= 2) ? args[1] : CVM_NONE;
    int64_t maxsplit = -1;
    if (argc >= 3 && !cvm_val_as_i64(args[2], &maxsplit)) {
        cvm_set_exception(vm, "TypeError", "maxsplit must be an integer");
        return CVM_UNBOUND;
    }

    CvmList *out = cvm_list_new(vm, 8);
    if (sep_v == CVM_NONE) {
        uint32_t i = 0;
        int64_t splits = 0;
        while (i < ls) {
            while (i < ls && is_py_space((unsigned char)ps[i])) i++;
            if (i >= ls) break;
            if (maxsplit >= 0 && splits >= maxsplit) {
                uint32_t end = ls;
                while (end > i && is_py_space((unsigned char)ps[end - 1])) end--;
                CvmValue tok = cvm_string_new(vm, ps + i, end - i);
                cvm_list_append(vm, out, tok);
                cvm_decref(vm, tok);
                break;
            }
            uint32_t start = i;
            while (i < ls && !is_py_space((unsigned char)ps[i])) i++;
            CvmValue tok = cvm_string_new(vm, ps + start, i - start);
            cvm_list_append(vm, out, tok);
            cvm_decref(vm, tok);
            splits++;
        }
        return cvm_from_obj(out);
    }

    char tsep[8]; const char *psep = NULL; uint32_t lsep = 0;
    if (!cvm_str_view(sep_v, tsep, &psep, &lsep)) {
        cvm_decref(vm, cvm_from_obj(out));
        cvm_set_exception(vm, "TypeError", "sep must be str or None");
        return CVM_UNBOUND;
    }
    if (lsep == 0) {
        cvm_decref(vm, cvm_from_obj(out));
        cvm_set_exception(vm, "ValueError", "empty separator");
        return CVM_UNBOUND;
    }

    uint32_t pos = 0;
    int64_t splits = 0;
    while (maxsplit < 0 || splits < maxsplit) {
        int64_t found = bytes_find(ps, ls, psep, lsep, pos, ls);
        if (found < 0) break;
        CvmValue tok = cvm_string_new(vm, ps + pos, (uint32_t)(found - (int64_t)pos));
        cvm_list_append(vm, out, tok);
        cvm_decref(vm, tok);
        pos = (uint32_t)found + lsep;
        splits++;
    }
    CvmValue rem = cvm_string_new(vm, ps + pos, ls - pos);
    cvm_list_append(vm, out, rem);
    cvm_decref(vm, rem);
    return cvm_from_obj(out);
}

static CvmValue str_m_rsplit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    CvmValue sep_v = (argc >= 2) ? args[1] : CVM_NONE;
    int64_t maxsplit = -1;
    if (argc >= 3 && !cvm_val_as_i64(args[2], &maxsplit)) {
        cvm_set_exception(vm, "TypeError", "maxsplit must be an integer");
        return CVM_UNBOUND;
    }
    if (maxsplit < 0) {
        return str_m_split(vm, args, argc, kwargs);
    }

    CvmList *rev = cvm_list_new(vm, 8);
    if (sep_v == CVM_NONE) {
        uint32_t end = ls;
        int64_t splits = 0;
        while (end > 0) {
            while (end > 0 && is_py_space((unsigned char)ps[end - 1])) end--;
            if (end == 0) break;
            if (splits >= maxsplit) {
                uint32_t start = 0;
                while (start < end && is_py_space((unsigned char)ps[start])) start++;
                CvmValue tok = cvm_string_new(vm, ps + start, end - start);
                cvm_list_append(vm, rev, tok);
                cvm_decref(vm, tok);
                break;
            }
            uint32_t tok_end = end;
            while (end > 0 && !is_py_space((unsigned char)ps[end - 1])) end--;
            CvmValue tok = cvm_string_new(vm, ps + end, tok_end - end);
            cvm_list_append(vm, rev, tok);
            cvm_decref(vm, tok);
            splits++;
        }
    } else {
        char tsep[8]; const char *psep = NULL; uint32_t lsep = 0;
        if (!cvm_str_view(sep_v, tsep, &psep, &lsep)) {
            cvm_decref(vm, cvm_from_obj(rev));
            cvm_set_exception(vm, "TypeError", "sep must be str or None");
            return CVM_UNBOUND;
        }
        if (lsep == 0) {
            cvm_decref(vm, cvm_from_obj(rev));
            cvm_set_exception(vm, "ValueError", "empty separator");
            return CVM_UNBOUND;
        }
        uint32_t end = ls;
        int64_t splits = 0;
        while (splits < maxsplit) {
            int64_t found = bytes_rfind(ps, ls, psep, lsep, 0, end);
            if (found < 0) break;
            uint32_t tok_start = (uint32_t)found + lsep;
            CvmValue tok = cvm_string_new(vm, ps + tok_start, end - tok_start);
            cvm_list_append(vm, rev, tok);
            cvm_decref(vm, tok);
            end = (uint32_t)found;
            splits++;
        }
        CvmValue head = cvm_string_new(vm, ps, end);
        cvm_list_append(vm, rev, head);
        cvm_decref(vm, head);
    }

    /* Reverse rev in-place */
    for (uint32_t i = 0; i < rev->len / 2; i++) {
        CvmValue t = rev->items[i];
        rev->items[i] = rev->items[rev->len - 1 - i];
        rev->items[rev->len - 1 - i] = t;
    }
    return cvm_from_obj(rev);
}

static CvmValue str_m_splitlines(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    bool keepends = (argc >= 2) ? cvm_val_truthy(args[1]) : false;

    CvmList *out = cvm_list_new(vm, 8);
    uint32_t i = 0;
    while (i < ls) {
        uint32_t start = i;
        while (i < ls && ps[i] != '\n' && ps[i] != '\r') i++;
        uint32_t eol = i;
        if (i < ls) {
            if (ps[i] == '\r' && i + 1 < ls && ps[i + 1] == '\n') i += 2;
            else i++;
        }
        uint32_t end = keepends ? i : eol;
        CvmValue line = cvm_string_new(vm, ps + start, end - start);
        cvm_list_append(vm, out, line);
        cvm_decref(vm, line);
    }
    return cvm_from_obj(out);
}

static bool char_in_set(char c, const char *chars, uint32_t clen) {
    for (uint32_t i = 0; i < clen; i++) {
        if (chars[i] == c) return true;
    }
    return false;
}

static CvmValue str_strip_impl(CvmVM *vm, const CvmValue *args, uint32_t argc, bool do_left, bool do_right) {
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    bool use_chars = (argc >= 2 && args[1] != CVM_NONE);
    char tc[8]; const char *pc = NULL; uint32_t lc = 0;
    if (use_chars && !cvm_str_view(args[1], tc, &pc, &lc)) {
        cvm_set_exception(vm, "TypeError", "strip arg must be None or str");
        return CVM_UNBOUND;
    }
    uint32_t start = 0, end = ls;
    if (do_left) {
        while (start < end && (use_chars ? char_in_set(ps[start], pc, lc) : is_py_space((unsigned char)ps[start]))) {
            start++;
        }
    }
    if (do_right) {
        while (end > start && (use_chars ? char_in_set(ps[end - 1], pc, lc) : is_py_space((unsigned char)ps[end - 1]))) {
            end--;
        }
    }
    if (str_val_is_ascii(args[0])) {
        return cvm_string_new_ascii(vm, ps + start, end - start);
    }
    return cvm_string_new(vm, ps + start, end - start);
}

static CvmValue str_m_strip (CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { (void)kw; return str_strip_impl(vm, args, argc, true, true); }
static CvmValue str_m_lstrip(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { (void)kw; return str_strip_impl(vm, args, argc, true, false); }
static CvmValue str_m_rstrip(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { (void)kw; return str_strip_impl(vm, args, argc, false, true); }


/* CPython str indices are character indices; CVM string views are
 * UTF-8 bytes. Convert between the two for bounds-taking methods. */
static uint32_t str_byte_from_char(const char *ps, uint32_t ls, uint32_t ci) {
    uint32_t count = 0;
    for (uint32_t i = 0; i < ls;) {
        if (count == ci) return i;
        unsigned char c = (unsigned char)ps[i];
        uint32_t adv = (c < 0x80U) ? 1U : (c < 0xC0U) ? 1U : (c < 0xE0U) ? 2U : (c < 0xF0U) ? 3U : 4U;
        if (i + adv > ls) adv = ls - i;
        i += adv;
        count++;
    }
    return ls;
}

static uint32_t str_char_from_byte(const char *ps, uint32_t bytepos) {
    uint32_t count = 0;
    for (uint32_t i = 0; i < bytepos; i++) {
        if (((unsigned char)ps[i] & 0xC0U) != 0x80U) count++;
    }
    return count;
}

static void clamp_str_bounds(uint32_t len, const CvmValue *args, uint32_t argc, uint32_t *out_start, uint32_t *out_end);

static void clamp_str_bounds_char(const char *ps, uint32_t ls, const CvmValue *args,
                                  uint32_t argc, uint32_t *out_start_b, uint32_t *out_end_b) {
    if (argc <= 2 || (args[2] == CVM_NONE && (argc < 4 || args[3] == CVM_NONE))) {
        *out_start_b = 0;
        *out_end_b = ls;
        return;
    }
    if (str_val_is_ascii(args[0])) {
        clamp_str_bounds(ls, args, argc, out_start_b, out_end_b);
        return;
    }
    uint32_t clen = 0;
    for (uint32_t i = 0; i < ls; i++) {
        if (((unsigned char)ps[i] & 0xC0U) != 0x80U) clen++;
    }
    uint32_t cs = 0, ce = clen;
    clamp_str_bounds(clen, args, argc, &cs, &ce);
    *out_start_b = str_byte_from_char(ps, ls, cs);
    *out_end_b = str_byte_from_char(ps, ls, ce);
}

static void clamp_str_bounds(uint32_t len, const CvmValue *args, uint32_t argc, uint32_t *out_start, uint32_t *out_end) {
    int64_t s = 0, e = (int64_t)len;
    if (argc >= 3 && args[2] != CVM_NONE) {
        cvm_val_as_i64(args[2], &s);
        if (s < 0) s += (int64_t)len;
        if (s < 0) s = 0;
        if (s > (int64_t)len) s = (int64_t)len;
    }
    if (argc >= 4 && args[3] != CVM_NONE) {
        cvm_val_as_i64(args[3], &e);
        if (e < 0) e += (int64_t)len;
        if (e < 0) e = 0;
        if (e > (int64_t)len) e = (int64_t)len;
    }
    *out_start = (uint32_t)s;
    *out_end = (uint32_t)e;
}

static int match_prefix_single(CvmVM *vm, const char *ps, uint32_t start, uint32_t end, CvmValue pref) {
    char tp[8]; const char *pp = NULL; uint32_t lp = 0;
    if (!cvm_str_view(pref, tp, &pp, &lp)) {
        cvm_set_exception(vm, "TypeError", "startswith first arg must be str or a tuple of str");
        return -1;
    }
    if (end < start || lp > end - start) return 0;
    return (lp == 0 || memcmp(ps + start, pp, lp) == 0) ? 1 : 0;
}

static int match_suffix_single(CvmVM *vm, const char *ps, uint32_t start, uint32_t end, CvmValue suff) {
    char tp[8]; const char *pp = NULL; uint32_t lp = 0;
    if (!cvm_str_view(suff, tp, &pp, &lp)) {
        cvm_set_exception(vm, "TypeError", "endswith first arg must be str or a tuple of str");
        return -1;
    }
    if (end < start || lp > end - start) return 0;
    return (lp == 0 || memcmp(ps + end - lp, pp, lp) == 0) ? 1 : 0;
}

static CvmValue str_m_startswith(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "startswith() takes at least 1 argument");
        return CVM_UNBOUND;
    }
    uint32_t start = 0, end = ls;
    if (argc > 2) {
        clamp_str_bounds_char(ps, ls, args, argc, &start, &end);
    }
    if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(args[1]);
        for (uint32_t i = 0; i < t->len; i++) {
            int m = match_prefix_single(vm, ps, start, end, t->items[i]);
            if (m < 0) return CVM_UNBOUND;
            if (m > 0) return CVM_TRUE;
        }
        return CVM_FALSE;
    }
    int m = match_prefix_single(vm, ps, start, end, args[1]);
    if (m < 0) return CVM_UNBOUND;
    return cvm_from_bool(m > 0);
}

static CvmValue str_m_endswith(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "endswith() takes at least 1 argument");
        return CVM_UNBOUND;
    }
    uint32_t start = 0, end = ls;
    if (argc > 2) {
        clamp_str_bounds_char(ps, ls, args, argc, &start, &end);
    }
    if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(args[1]);
        for (uint32_t i = 0; i < t->len; i++) {
            int m = match_suffix_single(vm, ps, start, end, t->items[i]);
            if (m < 0) return CVM_UNBOUND;
            if (m > 0) return CVM_TRUE;
        }
        return CVM_FALSE;
    }
    int m = match_suffix_single(vm, ps, start, end, args[1]);
    if (m < 0) return CVM_UNBOUND;
    return cvm_from_bool(m > 0);
}

static CvmValue str_m_replace(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8], to[8], tn[8];
    const char *ps = NULL, *po = NULL, *pn = NULL;
    uint32_t ls = 0, lo = 0, ln = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (argc < 3 || !cvm_str_view(args[1], to, &po, &lo) || !cvm_str_view(args[2], tn, &pn, &ln)) {
        cvm_set_exception(vm, "TypeError", "replace() arguments must be str");
        return CVM_UNBOUND;
    }
    int64_t count = -1;
    if (argc >= 4) cvm_val_as_i64(args[3], &count);

    if (count == 0) {
        cvm_incref(args[0]);
        return args[0];
    }

    if (lo > 0) {
        /* Fast no-match check before allocating StrBuf: covers Jinja2 HTML escape
         * chains where 4-5 .replace() calls find nothing in most strings. */
        int64_t first = -1;
        if (lo == 1) {
            const void *hit = (ls > 0) ? memchr(ps, (unsigned char)po[0], ls) : NULL;
            if (hit == NULL) {
                cvm_incref(args[0]);
                return args[0];
            }
            first = (int64_t)((const char *)hit - ps);
        } else {
            first = bytes_find(ps, ls, po, lo, 0, ls);
            if (first < 0) {
                cvm_incref(args[0]);
                return args[0];
            }
        }
        /* Stack-buffered fast path for small replacements (avoids malloc/free). */
        char sbuf[256];
        size_t slen = 0;
        bool use_heap = false;
        StrBuf sb;
        size_t first_len = (size_t)first;
        if (first_len + ln <= sizeof(sbuf)) {
            if (first_len > 0) memcpy(sbuf, ps, first_len);
            if (ln > 0) memcpy(sbuf + first_len, pn, ln);
            slen = first_len + ln;
        } else {
            use_heap = true;
            sb_init(&sb, ls + (ln > lo ? (ln - lo) * 2U : 0U) + 16U);
            sb_append(&sb, ps, first_len);
            sb_append(&sb, pn, ln);
        }
        uint32_t pos = (uint32_t)first + lo;
        int64_t reps = 1;
        while (pos <= ls && (count < 0 || reps < count)) {
            int64_t f = -1;
            if (lo == 1) {
                if (pos < ls) {
                    const void *hit = memchr(ps + pos, (unsigned char)po[0], ls - pos);
                    if (hit != NULL) f = (int64_t)((const char *)hit - ps);
                }
            } else {
                f = bytes_find(ps, ls, po, lo, pos, ls);
            }
            if (f < 0) break;
            size_t gap = (size_t)(f - (int64_t)pos);
            if (!use_heap) {
                if (slen + gap + ln <= sizeof(sbuf)) {
                    if (gap > 0) memcpy(sbuf + slen, ps + pos, gap);
                    slen += gap;
                    if (ln > 0) memcpy(sbuf + slen, pn, ln);
                    slen += ln;
                } else {
                    use_heap = true;
                    sb_init(&sb, slen + gap + ln + (ls - pos) + 32U);
                    sb_append(&sb, sbuf, slen);
                    sb_append(&sb, ps + pos, gap);
                    sb_append(&sb, pn, ln);
                }
            } else {
                sb_append(&sb, ps + pos, gap);
                sb_append(&sb, pn, ln);
            }
            pos = (uint32_t)f + lo;
            reps++;
        }
        size_t tail = ls - pos;
        if (!use_heap) {
            if (slen + tail <= sizeof(sbuf)) {
                if (tail > 0) memcpy(sbuf + slen, ps + pos, tail);
                slen += tail;
                return cvm_string_new(vm, sbuf, (uint32_t)slen);
            }
            sb_init(&sb, slen + tail + 1U);
            sb_append(&sb, sbuf, slen);
            sb_append(&sb, ps + pos, tail);
            return sb_finish(vm, &sb);
        }
        sb_append(&sb, ps + pos, tail);
        return sb_finish(vm, &sb);
    }

    StrBuf sb;
    sb_init(&sb, ls + 16);
    {
        int64_t reps = 0;
        for (uint32_t i = 0; i <= ls; i++) {
            if (count < 0 || reps < count) {
                sb_append(&sb, pn, ln);
                reps++;
            }
            if (i < ls) sb_append_char(&sb, ps[i]);
        }
        return sb_finish(vm, &sb);
    }
}

static CvmValue str_m_find(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8], tn[8]; const char *ps = NULL, *pn = NULL; uint32_t ls = 0, ln = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls) || argc < 2 || !cvm_str_view(args[1], tn, &pn, &ln)) {
        cvm_set_exception(vm, "TypeError", "find() requires str argument");
        return CVM_UNBOUND;
    }
    uint32_t start = 0, end = ls;
    clamp_str_bounds_char(ps, ls, args, argc, &start, &end);
    int64_t found = bytes_find(ps, ls, pn, ln, start, end);
    if (found < 0) return cvm_from_smi(-1);
    return cvm_from_smi((int64_t)str_char_from_byte(ps, (uint32_t)found));
}

static CvmValue str_m_rfind(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8], tn[8]; const char *ps = NULL, *pn = NULL; uint32_t ls = 0, ln = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls) || argc < 2 || !cvm_str_view(args[1], tn, &pn, &ln)) {
        cvm_set_exception(vm, "TypeError", "rfind() requires str argument");
        return CVM_UNBOUND;
    }
    uint32_t start = 0, end = ls;
    clamp_str_bounds_char(ps, ls, args, argc, &start, &end);
    int64_t found = bytes_rfind(ps, ls, pn, ln, start, end);
    if (found < 0) return cvm_from_smi(-1);
    return cvm_from_smi((int64_t)str_char_from_byte(ps, (uint32_t)found));
}

static CvmValue str_m_index(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    CvmValue r = str_m_find(vm, args, argc, kwargs);
    if (r == CVM_UNBOUND) return CVM_UNBOUND;
    if (cvm_as_smi(r) < 0) {
        cvm_set_exception(vm, "ValueError", "substring not found");
        return CVM_UNBOUND;
    }
    return r;
}

static CvmValue str_m_rindex(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    CvmValue r = str_m_rfind(vm, args, argc, kwargs);
    if (r == CVM_UNBOUND) return CVM_UNBOUND;
    if (cvm_as_smi(r) < 0) {
        cvm_set_exception(vm, "ValueError", "substring not found");
        return CVM_UNBOUND;
    }
    return r;
}

static CvmValue str_m_count(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8], tn[8]; const char *ps = NULL, *pn = NULL; uint32_t ls = 0, ln = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls) || argc < 2 || !cvm_str_view(args[1], tn, &pn, &ln)) {
        cvm_set_exception(vm, "TypeError", "count() requires str argument");
        return CVM_UNBOUND;
    }
    uint32_t start = 0, end = ls;
    clamp_str_bounds_char(ps, ls, args, argc, &start, &end);
    if (ln == 0) {
        uint32_t cs = str_char_from_byte(ps, start);
        uint32_t ce = str_char_from_byte(ps, end);
        return cvm_from_smi((int64_t)(ce >= cs ? (ce - cs + 1) : 0));
    }
    int64_t cnt = 0;
    uint32_t pos = start;
    while (pos <= end) {
        int64_t f = bytes_find(ps, ls, pn, ln, pos, end);
        if (f < 0) break;
        cnt++;
        pos = (uint32_t)f + ln;
    }
    return cvm_from_smi(cnt);
}


/* --- Unicode case mapping and classification (shared by string methods) --- */

__attribute__((noinline))
static uint32_t cvm_uni_lower_cp(uint32_t cp) {
    if (cp >= 'A' && cp <= 'Z') return cp + 32;
    if (cp >= 0x00C0 && cp <= 0x00DE && cp != 0x00D7) return cp + 32;
    if (cp == 0x0178) return 0x00FF;
    if ((cp >= 0x0100 && cp <= 0x0137) || (cp >= 0x014A && cp <= 0x0177) ||
        (cp >= 0x0460 && cp <= 0x0481) || (cp >= 0x048A && cp <= 0x04BF) ||
        (cp >= 0x04D0 && cp <= 0x052F)) {
        if ((cp & 1U) == 0) return cp + 1;
        return cp;
    }
    if ((cp >= 0x0139 && cp <= 0x0148) || (cp >= 0x0179 && cp <= 0x017E) ||
        (cp >= 0x04C1 && cp <= 0x04CE)) {
        if ((cp & 1U) == 1) return cp + 1;
        return cp;
    }
    if (cp >= 0x0391 && cp <= 0x03A9 && cp != 0x03A2) return cp + 32;
    if (cp == 0x03A3) return 0x03C3;
    if (cp >= 0x0400 && cp <= 0x040F) return cp + 0x50;
    if (cp >= 0x0410 && cp <= 0x042F) return cp + 0x20;
    if (cp >= 0x0531 && cp <= 0x0556) return cp + 0x30;
    if (cp >= 0x1E00 && cp <= 0x1E95) { if ((cp & 1U) == 0) return cp + 1; return cp; }
    if (cp >= 0x1EA0 && cp <= 0x1EFF) { if ((cp & 1U) == 0) return cp + 1; return cp; }
    if (cp == 0x1E9E) return 0x00DF;
    if (cp == 0x212A) return 'k';
    if (cp == 0x212B) return 0x00E5;
    if (cp >= 0xFF21 && cp <= 0xFF3A) return cp + 32;
    return cp;
}

__attribute__((noinline))
static uint32_t cvm_uni_upper_cp(uint32_t cp) {
    if (cp >= 'a' && cp <= 'z') return cp - 32;
    if (cp >= 0x00E0 && cp <= 0x00FE && cp != 0x00F7) return cp - 32;
    if (cp == 0x00FF) return 0x0178;
    if (cp == 0x00DF) return 0x1E9E;
    if ((cp >= 0x0100 && cp <= 0x0137) || (cp >= 0x014A && cp <= 0x0177) ||
        (cp >= 0x0460 && cp <= 0x0481) || (cp >= 0x048A && cp <= 0x04BF) ||
        (cp >= 0x04D0 && cp <= 0x052F)) {
        if ((cp & 1U) == 1) return cp - 1;
        return cp;
    }
    if ((cp >= 0x0139 && cp <= 0x0148) || (cp >= 0x0179 && cp <= 0x017E) ||
        (cp >= 0x04C1 && cp <= 0x04CE)) {
        if ((cp & 1U) == 0) return cp - 1;
        return cp;
    }
    if (cp >= 0x03B1 && cp <= 0x03C1) return cp - 32;
    if (cp == 0x03C2 || cp == 0x03C3) return 0x03A3;
    if (cp >= 0x03C4 && cp <= 0x03C9) return cp - 32;
    if (cp >= 0x0430 && cp <= 0x044F) return cp - 0x20;
    if (cp >= 0x0450 && cp <= 0x045F) return cp - 0x50;
    if (cp >= 0x0561 && cp <= 0x0586) return cp - 0x30;
    if (cp >= 0x1E01 && cp <= 0x1E95) { if ((cp & 1U) == 1) return cp - 1; return cp; }
    if (cp >= 0x1EA1 && cp <= 0x1EFF) { if ((cp & 1U) == 1) return cp - 1; return cp; }
    if (cp == 0x1E9E) return cp;
    if (cp >= 0xFF41 && cp <= 0xFF5A) return cp - 32;
    return cp;
}

__attribute__((noinline))
static bool cvm_uni_cp_is_alpha(uint32_t cp) {
    if (cp < 128U) return (cp >= 'A' && cp <= 'Z') || (cp >= 'a' && cp <= 'z');
    if (cp == '_') return false;
    return cvm_uni_is_xid_start(cp);
}

__attribute__((noinline))
static bool cvm_uni_cp_is_digit(uint32_t cp) {
    return uni_is_nd(cp);
}

__attribute__((noinline))
static bool cvm_uni_cp_is_numeric(uint32_t cp) {
    if (uni_is_nd(cp)) return true;
    return (cp == 0x00B2 || cp == 0x00B3 || cp == 0x00B9 ||
            (cp >= 0x00BC && cp <= 0x00BE) ||
            (cp >= 0x09F4 && cp <= 0x09F9) ||
            (cp >= 0x0C78 && cp <= 0x0C7E) ||
            (cp >= 0x0D70 && cp <= 0x0D75) ||
            (cp >= 0x1369 && cp <= 0x1371) ||
            (cp >= 0x17F0 && cp <= 0x17F9) ||
            (cp >= 0x2070 && cp <= 0x2079) ||
            (cp >= 0x2080 && cp <= 0x2089) ||
            (cp >= 0x2150 && cp <= 0x218B) ||
            (cp >= 0x2460 && cp <= 0x249B) ||
            cp == 0x24EA || cp == 0x3007 ||
            (cp >= 0x3021 && cp <= 0x3029) ||
            (cp >= 0x3038 && cp <= 0x303A) ||
            (cp >= 0x3220 && cp <= 0x3229) ||
            (cp >= 0x3230 && cp <= 0x3239) ||
            (cp >= 0x3280 && cp <= 0x3289) ||
            (cp >= 0x32B1 && cp <= 0x32BF));
}

__attribute__((noinline))
static bool cvm_uni_cp_is_space(uint32_t cp) {
    if (cp < 128U) return cp == ' ' || cp == '\t' || cp == '\n' || cp == '\r' || cp == '\f' || cp == '\v';
    if (cp >= 0x1C && cp <= 0x1F) return true;
    if (cp == 0x85 || cp == 0xA0 || cp == 0x1680) return true;
    if (cp >= 0x2000 && cp <= 0x200A) return true;
    return cp == 0x2028 || cp == 0x2029 || cp == 0x202F || cp == 0x205F || cp == 0x3000;
}

__attribute__((noinline))
static bool cvm_uni_cp_is_upper(uint32_t cp) {
    if (cp < 128U) return cp >= 'A' && cp <= 'Z';
    return cvm_uni_upper_cp(cp) == cp && cvm_uni_lower_cp(cp) != cp;
}

__attribute__((noinline))
static bool cvm_uni_cp_is_lower(uint32_t cp) {
    if (cp < 128U) return cp >= 'a' && cp <= 'z';
    return cvm_uni_lower_cp(cp) == cp && cvm_uni_upper_cp(cp) != cp;
}

__attribute__((noinline))
static bool cvm_uni_cp_is_titlecase(uint32_t cp) {
    (void)cp;
    return false;
}

__attribute__((noinline))
static void str_buf_append_cp(StrBuf *sb, uint32_t cp) {
    char b[4];
    if (cp < 0x80U) {
        b[0] = (char)cp;
        sb_append(sb, b, 1);
    } else if (cp < 0x800U) {
        b[0] = (char)(0xC0U | (cp >> 6));
        b[1] = (char)(0x80U | (cp & 0x3FU));
        sb_append(sb, b, 2);
    } else if (cp < 0x10000U) {
        b[0] = (char)(0xE0U | (cp >> 12));
        b[1] = (char)(0x80U | ((cp >> 6) & 0x3FU));
        b[2] = (char)(0x80U | (cp & 0x3FU));
        sb_append(sb, b, 3);
    } else {
        b[0] = (char)(0xF0U | (cp >> 18));
        b[1] = (char)(0x80U | ((cp >> 12) & 0x3FU));
        b[2] = (char)(0x80U | ((cp >> 6) & 0x3FU));
        b[3] = (char)(0x80U | (cp & 0x3FU));
        sb_append(sb, b, 4);
    }
}

static CvmValue str_m_lower(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (str_val_is_ascii(args[0])) {
        char *buf = (char *)malloc((size_t)ls + 1);
        if (!buf) abort();
        for (uint32_t i = 0; i < ls; i++) buf[i] = (char)tolower((unsigned char)ps[i]);
        CvmValue res = cvm_string_new_ascii(vm, buf, ls);
        free(buf);
        return res;
    }
    StrBuf sb; sb_init(&sb, ls + 4U);
    uint32_t pos = 0;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp)) { sb_append_char(&sb, ps[pos - 1]); continue; }
        str_buf_append_cp(&sb, cvm_uni_lower_cp(cp));
    }
    return sb_finish(vm, &sb);
}

static CvmValue str_m_upper(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (str_val_is_ascii(args[0])) {
        char *buf = (char *)malloc((size_t)ls + 1);
        if (!buf) abort();
        for (uint32_t i = 0; i < ls; i++) buf[i] = (char)toupper((unsigned char)ps[i]);
        CvmValue res = cvm_string_new_ascii(vm, buf, ls);
        free(buf);
        return res;
    }
    StrBuf sb; sb_init(&sb, ls + 8U);
    uint32_t pos = 0;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp)) { sb_append_char(&sb, ps[pos - 1]); continue; }
        if (cp == 0x00DF) { sb_append_char(&sb, 'S'); sb_append_char(&sb, 'S'); }
        else str_buf_append_cp(&sb, cvm_uni_upper_cp(cp));
    }
    return sb_finish(vm, &sb);
}

static CvmValue str_m_swapcase(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    StrBuf sb; sb_init(&sb, ls + 8U);
    uint32_t pos = 0;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp)) { sb_append_char(&sb, ps[pos - 1]); continue; }
        if (cvm_uni_cp_is_lower(cp)) str_buf_append_cp(&sb, cvm_uni_upper_cp(cp));
        else if (cvm_uni_cp_is_upper(cp)) str_buf_append_cp(&sb, cvm_uni_lower_cp(cp));
        else str_buf_append_cp(&sb, cp);
    }
    return sb_finish(vm, &sb);
}

static CvmValue str_m_casefold(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    StrBuf sb; sb_init(&sb, ls + 8U);
    uint32_t pos = 0;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp)) { sb_append_char(&sb, ps[pos - 1]); continue; }
        if (cp == 0x00DF || cp == 0x1E9E) { sb_append_char(&sb, 's'); sb_append_char(&sb, 's'); }
        else str_buf_append_cp(&sb, cvm_uni_lower_cp(cp));
    }
    return sb_finish(vm, &sb);
}

static CvmValue str_m_title(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    StrBuf sb; sb_init(&sb, ls + 8U);
    uint32_t pos = 0;
    bool prev_cased = false;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp)) { sb_append_char(&sb, ps[pos - 1]); continue; }
        if (prev_cased) str_buf_append_cp(&sb, cvm_uni_lower_cp(cp));
        else {
            if (cp == 0x00DF) { sb_append_char(&sb, 'S'); sb_append_char(&sb, 'S'); }
            else str_buf_append_cp(&sb, cvm_uni_upper_cp(cp));
        }
        prev_cased = cvm_uni_cp_is_alpha(cp);
    }
    return sb_finish(vm, &sb);
}

static CvmValue str_m_istitle(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    bool seen_cased = false;
    bool prev_cased = false;
    uint32_t pos = 0;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp)) return CVM_FALSE;
        if (cvm_uni_cp_is_upper(cp)) {
            if (prev_cased) return CVM_FALSE;
            seen_cased = true; prev_cased = true;
        } else if (cvm_uni_cp_is_lower(cp)) {
            if (!prev_cased) return CVM_FALSE;
            seen_cased = true; prev_cased = true;
        } else if (cvm_uni_cp_is_titlecase(cp)) {
            if (prev_cased) return CVM_FALSE;
            seen_cased = true; prev_cased = true;
        } else {
            prev_cased = false;
        }
    }
    return cvm_from_bool(seen_cased);
}

static CvmValue str_m_isprintable(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    for (uint32_t i = 0; i < ls; i++) {
        unsigned char c = (unsigned char)ps[i];
        if (c >= 0x80) continue;
        if (c < 0x20 || c == 0x7f) return CVM_FALSE;
    }
    return CVM_TRUE;
}

static CvmValue str_m_isdigit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    uint32_t pos = 0;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp) || !cvm_uni_cp_is_digit(cp)) return CVM_FALSE;
    }
    return CVM_TRUE;
}

static CvmValue str_m_isdecimal(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    uint32_t pos = 0;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp) || !uni_is_nd(cp)) return CVM_FALSE;
    }
    return CVM_TRUE;
}

static CvmValue str_m_isnumeric(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    uint32_t pos = 0;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp) || !cvm_uni_cp_is_numeric(cp)) return CVM_FALSE;
    }
    return CVM_TRUE;
}

static CvmValue str_m_isalpha(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    uint32_t pos = 0;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp) || !cvm_uni_cp_is_alpha(cp)) return CVM_FALSE;
    }
    return CVM_TRUE;
}

static CvmValue str_m_isalnum(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    uint32_t pos = 0;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp) ||
            !(cvm_uni_cp_is_alpha(cp) || cvm_uni_cp_is_numeric(cp))) return CVM_FALSE;
    }
    return CVM_TRUE;
}

static CvmValue str_m_isspace(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    uint32_t pos = 0;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp) || !cvm_uni_cp_is_space(cp)) return CVM_FALSE;
    }
    return CVM_TRUE;
}

__attribute__((noinline))
static CvmValue str_format_expand_spec(CvmVM *vm, const char *spec, uint32_t spec_l,
                                       uint32_t *auto_idx, const CvmValue *fargs, uint32_t fargc,
                                       CvmDict *kwargs, bool use_map, CvmValue map_obj) {
    StrBuf sb;
    sb_init(&sb, spec_l + 16U);
    uint32_t i = 0;
    while (i < spec_l) {
        if (spec[i] == '{') {
            if (i + 1 < spec_l && spec[i + 1] == '{') {
                sb_append_char(&sb, '{');
                i += 2;
                continue;
            }
            uint32_t start = i + 1;
            uint32_t j = start;
            while (j < spec_l && spec[j] != '}') j++;
            if (j >= spec_l) {
                free(sb.data);
                cvm_set_exception(vm, "ValueError", "Single '{' encountered in format string");
                return CVM_UNBOUND;
            }
            const char *nf = spec + start;
            uint32_t nfl = j - start;
            const char *nspec_p = "";
            uint32_t nspec_l = 0;
            uint8_t conv = 0;
            const char *colon = (const char *)memchr(nf, ':', nfl);
            if (colon != NULL) {
                nspec_p = colon + 1;
                nspec_l = (uint32_t)((nf + nfl) - nspec_p);
                nfl = (uint32_t)(colon - nf);
            }
            const char *bang = (const char *)memchr(nf, '!', nfl);
            if (bang != NULL && (bang + 1) < (nf + nfl)) {
                conv = (uint8_t)bang[1];
                nfl = (uint32_t)(bang - nf);
            }
            CvmValue val = CVM_UNBOUND;
            uint32_t base_end = 0;
            while (base_end < nfl && nf[base_end] != '.' && nf[base_end] != '[') base_end++;
            if (base_end == 0) {
                if (*auto_idx >= fargc) {
                    free(sb.data);
                    cvm_set_exception(vm, "IndexError", "Replacement index out of range");
                    return CVM_UNBOUND;
                }
                val = fargs[(*auto_idx)++];
                cvm_incref(val);
            } else {
                bool all_digits = true;
                for (uint32_t k = 0; k < base_end; k++) {
                    if (nf[k] < '0' || nf[k] > '9') { all_digits = false; break; }
                }
                if (all_digits) {
                    uint32_t idx = 0;
                    for (uint32_t k = 0; k < base_end; k++) idx = idx * 10U + (uint32_t)(nf[k] - '0');
                    if (idx >= fargc) {
                        free(sb.data);
                        cvm_set_exception(vm, "IndexError", "Replacement index out of range");
                        return CVM_UNBOUND;
                    }
                    val = fargs[idx];
                    cvm_incref(val);
                } else if (use_map) {
                    CvmValue kv = cvm_string_new(vm, nf, base_end);
                    CvmValue k_gi = cvm_string_new(vm, "__getitem__", 11);
                    CvmValue gi_fn = cvm_getattr(vm, map_obj, k_gi);
                    cvm_decref(vm, k_gi);
                    if (gi_fn == CVM_UNBOUND) {
                        cvm_decref(vm, kv);
                        free(sb.data);
                        return CVM_UNBOUND;
                    }
                    val = cvm_call_value(vm, gi_fn, &kv, 1, NULL);
                    cvm_decref(vm, gi_fn);
                    cvm_decref(vm, kv);
                    if (val == CVM_UNBOUND && vm->exc_pending) {
                        free(sb.data);
                        return CVM_UNBOUND;
                    }
                } else {
                    if (kwargs == NULL) {
                        free(sb.data);
                        cvm_set_exception(vm, "KeyError", "keyword argument not found");
                        return CVM_UNBOUND;
                    }
                    CvmValue kv = cvm_string_new(vm, nf, base_end);
                    bool found = cvm_dict_get(kwargs, kv, &val);
                    cvm_decref(vm, kv);
                    if (!found) {
                        free(sb.data);
                        cvm_set_exception(vm, "KeyError", "keyword argument not found");
                        return CVM_UNBOUND;
                    }
                    cvm_incref(val);
                }
            }
            uint32_t pos = base_end;
            while (pos < nfl) {
                if (nf[pos] == '.') {
                    pos++;
                    uint32_t astart = pos;
                    while (pos < nfl && nf[pos] != '.' && nf[pos] != '[') pos++;
                    CvmValue an = cvm_string_new(vm, nf + astart, pos - astart);
                    CvmValue next = cvm_getattr(vm, val, an);
                    cvm_decref(vm, an);
                    cvm_decref(vm, val);
                    if (next == CVM_UNBOUND && vm->exc_pending) { free(sb.data); return CVM_UNBOUND; }
                    val = next;
                } else if (nf[pos] == '[') {
                    pos++;
                    uint32_t kstart = pos;
                    while (pos < nfl && nf[pos] != ']') pos++;
                    uint32_t klen = pos - kstart;
                    if (pos < nfl && nf[pos] == ']') pos++;
                    CvmValue key_v = cvm_string_new(vm, nf + kstart, klen);
                    CvmValue k_gi = cvm_string_new(vm, "__getitem__", 11);
                    CvmValue gi_fn = cvm_getattr(vm, val, k_gi);
                    cvm_decref(vm, k_gi);
                    CvmValue next = CVM_UNBOUND;
                    if (gi_fn != CVM_UNBOUND) {
                        next = cvm_call_value(vm, gi_fn, &key_v, 1, NULL);
                        cvm_decref(vm, gi_fn);
                    }
                    cvm_decref(vm, key_v);
                    cvm_decref(vm, val);
                    if (next == CVM_UNBOUND && vm->exc_pending) { free(sb.data); return CVM_UNBOUND; }
                    val = next;
                } else {
                    break;
                }
            }
            CvmValue sv;
            if (nspec_l > 0 || conv != 0) {
                CvmValue nspec_v = cvm_string_new(vm, nspec_p, nspec_l);
                sv = cvm_format_value(vm, val, nspec_v, conv);
                cvm_decref(vm, nspec_v);
            } else {
                sv = cvm_val_to_str(vm, val);
            }
            cvm_decref(vm, val);
            if (sv == CVM_UNBOUND) {
                free(sb.data);
                return CVM_UNBOUND;
            }
            char ft[8]; const char *fp = NULL; uint32_t fl = 0;
            if (cvm_str_view(sv, ft, &fp, &fl)) sb_append(&sb, fp, fl);
            cvm_decref(vm, sv);
            i = j + 1;
        } else if (spec[i] == '}' && i + 1 < spec_l && spec[i + 1] == '}') {
            sb_append_char(&sb, '}');
            i += 2;
        } else {
            sb_append_char(&sb, spec[i++]);
        }
    }
    return sb_finish(vm, &sb);
}

static CvmValue str_format_impl(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs, bool use_map, CvmValue map_obj) {
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    const CvmValue *fargs = args + 1;
    uint32_t fargc = use_map ? 0 : argc - 1;
    uint32_t auto_idx = 0;

    StrBuf sb;
    sb_init(&sb, ls + 16U);

    uint32_t i = 0;
    while (i < ls) {
        if (ps[i] == '{') {
            if (i + 1 < ls && ps[i + 1] == '{') {
                sb_append_char(&sb, '{');
                i += 2;
                continue;
            }
            uint32_t start = i + 1;
            uint32_t depth = 1;
            uint32_t j = start;
            while (j < ls && depth > 0) {
                if (ps[j] == '{') depth++;
                else if (ps[j] == '}') depth--;
                if (depth > 0) j++;
            }
            if (depth != 0) {
                free(sb.data);
                cvm_set_exception(vm, "ValueError", "Single '{' encountered in format string");
                return CVM_UNBOUND;
            }
            /* Parse field_name [!conv] [:spec] inside ps[start..j] */
            const char *field = ps + start;
            uint32_t flen = j - start;
            const char *spec_p = "";
            uint32_t spec_l = 0;
            uint8_t conv = 0;

            const char *colon = (const char *)memchr(field, ':', flen);
            if (colon != NULL) {
                spec_p = colon + 1;
                spec_l = (uint32_t)((field + flen) - spec_p);
                flen = (uint32_t)(colon - field);
            }
            const char *bang = (const char *)memchr(field, '!', flen);
            if (bang != NULL && (bang + 1) < (field + flen)) {
                conv = (uint8_t)bang[1];
                flen = (uint32_t)(bang - field);
            }

            /* Resolve base argument (positional or keyword) */
            uint32_t base_end = 0;
            while (base_end < flen && field[base_end] != '.' && field[base_end] != '[') {
                base_end++;
            }
            CvmValue val = CVM_UNBOUND;
            if (base_end == 0) {
                if (auto_idx >= fargc) {
                    free(sb.data);
                    cvm_set_exception(vm, "IndexError", "Replacement index out of range");
                    return CVM_UNBOUND;
                }
                val = fargs[auto_idx++];
                cvm_incref(val);
            } else {
                bool all_digits = true;
                for (uint32_t k = 0; k < base_end; k++) {
                    if (field[k] < '0' || field[k] > '9') { all_digits = false; break; }
                }
                if (all_digits) {
                    uint32_t idx = 0;
                    for (uint32_t k = 0; k < base_end; k++) idx = idx * 10U + (uint32_t)(field[k] - '0');
                    if (idx >= fargc) {
                        free(sb.data);
                        cvm_set_exception(vm, "IndexError", "Replacement index out of range");
                        return CVM_UNBOUND;
                    }
                    val = fargs[idx];
                    cvm_incref(val);
                } else {
                    if (use_map) {
                        CvmValue kv = cvm_string_new(vm, field, base_end);
                        CvmValue k_gi = cvm_string_new(vm, "__getitem__", 11);
                        CvmValue gi_fn = cvm_getattr(vm, map_obj, k_gi);
                        cvm_decref(vm, k_gi);
                        if (gi_fn == CVM_UNBOUND) {
                            cvm_decref(vm, kv);
                            free(sb.data);
                            return CVM_UNBOUND;
                        }
                        val = cvm_call_value(vm, gi_fn, &kv, 1, NULL);
                        cvm_decref(vm, gi_fn);
                        cvm_decref(vm, kv);
                        if (val == CVM_UNBOUND && vm->exc_pending) {
                            free(sb.data);
                            return CVM_UNBOUND;
                        }
                        /* Balance the shared incref below (call result is owned). */
                        cvm_decref(vm, val);
                    } else {
                        if (kwargs == NULL) {
                            free(sb.data);
                            cvm_set_exception(vm, "KeyError", "keyword argument not found");
                            return CVM_UNBOUND;
                        }
                        CvmValue kv = cvm_string_new(vm, field, base_end);
                        bool found = cvm_dict_get(kwargs, kv, &val);
                        cvm_decref(vm, kv);
                        if (!found) {
                            free(sb.data);
                            cvm_set_exception(vm, "KeyError", "keyword argument not found");
                            return CVM_UNBOUND;
                        }
                    }
                    cvm_incref(val);
                }
            }

            /* Resolve .attr and [key] suffixes if any */
            uint32_t pos = base_end;
            while (pos < flen) {
                if (field[pos] == '.') {
                    pos++;
                    uint32_t astart = pos;
                    while (pos < flen && field[pos] != '.' && field[pos] != '[') pos++;
                    CvmValue an = cvm_string_new(vm, field + astart, pos - astart);
                    CvmValue next = cvm_getattr(vm, val, an);
                    cvm_decref(vm, an);
                    cvm_decref(vm, val);
                    if (next == CVM_UNBOUND && vm->exc_pending) { free(sb.data); return CVM_UNBOUND; }
                    val = next;
                } else if (field[pos] == '[') {
                    pos++;
                    uint32_t kstart = pos;
                    while (pos < flen && field[pos] != ']') pos++;
                    uint32_t klen = pos - kstart;
                    if (pos < flen && field[pos] == ']') pos++;
                    CvmValue key_v = cvm_string_new(vm, field + kstart, klen);
                    CvmValue k_gi = cvm_string_new(vm, "__getitem__", 11);
                    CvmValue gi_fn = cvm_getattr(vm, val, k_gi);
                    cvm_decref(vm, k_gi);
                    CvmValue next = CVM_UNBOUND;
                    if (gi_fn != CVM_UNBOUND) {
                        next = cvm_call_value(vm, gi_fn, &key_v, 1, NULL);
                        cvm_decref(vm, gi_fn);
                    }
                    cvm_decref(vm, key_v);
                    cvm_decref(vm, val);
                    if (next == CVM_UNBOUND && vm->exc_pending) { free(sb.data); return CVM_UNBOUND; }
                    val = next;
                } else {
                    break;
                }
            }

            CvmValue spec_v;
            if (spec_l > 0 && memchr(spec_p, '{', spec_l) != NULL) {
                spec_v = str_format_expand_spec(vm, spec_p, spec_l, &auto_idx, fargs, fargc,
                                                kwargs, use_map, map_obj);
                if (spec_v == CVM_UNBOUND) {
                    cvm_decref(vm, val);
                    free(sb.data);
                    return CVM_UNBOUND;
                }
            } else {
                spec_v = cvm_string_new(vm, spec_p, spec_l);
            }
            CvmValue formatted = cvm_format_value(vm, val, spec_v, conv);
            cvm_decref(vm, spec_v);
            cvm_decref(vm, val);
            if (formatted == CVM_UNBOUND && vm->exc_pending) {
                free(sb.data);
                return CVM_UNBOUND;
            }
            char ft[8]; const char *fp = NULL; uint32_t fl = 0;
            if (cvm_str_view(formatted, ft, &fp, &fl)) sb_append(&sb, fp, fl);
            cvm_decref(vm, formatted);
            i = j + 1;
        } else if (ps[i] == '}') {
            if (i + 1 < ls && ps[i + 1] == '}') {
                sb_append_char(&sb, '}');
                i += 2;
                continue;
            }
            free(sb.data);
            cvm_set_exception(vm, "ValueError", "Single '}' encountered in format string");
            return CVM_UNBOUND;
        } else {
            sb_append_char(&sb, ps[i++]);
        }
    }
    return sb_finish(vm, &sb);
}

static CvmValue str_m_format(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    return str_format_impl(vm, args, argc, kwargs, false, CVM_UNBOUND);
}

static CvmValue str_m_format_map(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "format_map() takes exactly one argument");
        return CVM_UNBOUND;
    }
    return str_format_impl(vm, args, argc, NULL, true, args[1]);
}

static CvmValue str_m_maketrans(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc == 1 && cvm_is_obj(args[0]) && cvm_as_obj(args[0])->kind == CVM_OBJ_DICT) {
        CvmDict *src = (CvmDict *)cvm_as_obj(args[0]);
        CvmDict *res = cvm_dict_new(vm, cvm_dict_nentries(src) * 2U + 4U);
        uint32_t n = cvm_dict_nentries(src);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(src, i, &k, &v)) continue;
            char kt[8]; const char *kp = NULL; uint32_t kl = 0;
            if (cvm_str_view(k, kt, &kp, &kl) && kl == 1) {
                cvm_dict_set(vm, res, cvm_from_smi((int64_t)(unsigned char)kp[0]), v);
            } else {
                cvm_dict_set(vm, res, k, v);
            }
        }
        return cvm_from_obj(res);
    }
    if (argc == 2 || argc == 3) {
        char t1[8], t2[8]; const char *p1 = NULL, *p2 = NULL; uint32_t l1 = 0, l2 = 0;
        if (!cvm_str_view(args[0], t1, &p1, &l1) || !cvm_str_view(args[1], t2, &p2, &l2) || l1 != l2) {
            cvm_set_exception(vm, "ValueError", "the first two maketrans arguments must have equal length");
            return CVM_UNBOUND;
        }
        CvmDict *res = cvm_dict_new(vm, l1 * 2U + 8U);
        for (uint32_t i = 0; i < l1; i++) {
            cvm_dict_set(vm, res, cvm_from_smi((int64_t)(unsigned char)p1[i]),
                         cvm_from_smi((int64_t)(unsigned char)p2[i]));
        }
        if (argc == 3) {
            char t3[8]; const char *p3 = NULL; uint32_t l3 = 0;
            if (cvm_str_view(args[2], t3, &p3, &l3)) {
                for (uint32_t i = 0; i < l3; i++) {
                    cvm_dict_set(vm, res, cvm_from_smi((int64_t)(unsigned char)p3[i]), CVM_NONE);
                }
            }
        }
        return cvm_from_obj(res);
    }
    cvm_set_exception(vm, "TypeError", "maketrans expected 1, 2, or 3 arguments");
    return CVM_UNBOUND;
}

static CvmValue str_m_translate(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (argc != 2) { cvm_set_exception(vm, "TypeError", "translate() takes 1 argument"); return CVM_UNBOUND; }
    if (!cvm_is_obj(args[1]) || cvm_as_obj(args[1])->kind != CVM_OBJ_DICT) {
        cvm_incref(args[0]);
        return args[0];
    }
    CvmDict *tbl = (CvmDict *)cvm_as_obj(args[1]);
    StrBuf sb;
    sb_init(&sb, ls + 8U);
    for (uint32_t i = 0; i < ls; i++) {
        CvmValue mapped = CVM_UNBOUND;
        if (cvm_dict_get(tbl, cvm_from_smi((int64_t)(unsigned char)ps[i]), &mapped)) {
            if (mapped == CVM_NONE) continue;
            int64_t cp = 0;
            if (cvm_val_as_i64(mapped, &cp) && cp >= 0 && cp <= 127) {
                sb_append_char(&sb, (char)cp);
            } else {
                char mt[8]; const char *mp = NULL; uint32_t ml = 0;
                if (cvm_str_view(mapped, mt, &mp, &ml)) sb_append(&sb, mp, ml);
            }
        } else {
            sb_append_char(&sb, ps[i]);
        }
    }
    return sb_finish(vm, &sb);
}

/* --- Unicode identifier / word classification (shared with cvm_sre) --- */

static bool uni_in_ranges(uint32_t cp, const uint32_t (*ranges)[2], uint32_t n) {
    for (uint32_t i = 0; i < n; i++) {
        if (cp >= ranges[i][0] && cp <= ranges[i][1]) return true;
    }
    return false;
}

/* Decimal digits (Nd), BMP + astral blocks. */
static bool uni_is_nd(uint32_t cp) {
    if (cp >= '0' && cp <= '9') return true;
    static const uint32_t ranges[][2] = {
        {0x0660,0x0669},{0x06F0,0x06F9},{0x07C0,0x07C9},{0x0966,0x096F},{0x09E6,0x09EF},
        {0x0A66,0x0A6F},{0x0AE6,0x0AEF},{0x0B66,0x0B6F},{0x0BE6,0x0BEF},{0x0C66,0x0C6F},
        {0x0CE6,0x0CEF},{0x0D66,0x0D6F},{0x0DE6,0x0DEF},{0x0E50,0x0E59},{0x0ED0,0x0ED9},
        {0x0F20,0x0F29},{0x1040,0x1049},{0x1090,0x1099},{0x17E0,0x17E9},{0x1810,0x1819},
        {0x1946,0x194F},{0x19D0,0x19D9},{0x1A80,0x1A89},{0x1A90,0x1A99},{0x1B50,0x1B59},
        {0x1BB0,0x1BB9},{0x1C40,0x1C49},{0x1C50,0x1C59},{0xA620,0xA629},{0xA8D0,0xA8D9},
        {0xA900,0xA909},{0xA9D0,0xA9D9},{0xA9F0,0xA9F9},{0xAA50,0xAA59},{0xABF0,0xABF9},
        {0xFF10,0xFF19},
        {0x104A0,0x104A9},{0x10D30,0x10D39},{0x11066,0x1106F},{0x110F0,0x110F9},
        {0x11136,0x1113F},{0x111D0,0x111D9},{0x112F0,0x112F9},{0x11450,0x11459},
        {0x114D0,0x114D9},{0x11650,0x11659},{0x116C0,0x116C9},{0x11730,0x11739},
        {0x118E0,0x118E9},{0x11950,0x11959},{0x11C50,0x11C59},{0x11D50,0x11D59},
        {0x11DA0,0x11DA9},{0x11F50,0x11F59},{0x16A60,0x16A69},{0x16AC0,0x16AC9},
        {0x16B50,0x16B59},{0x1D7CE,0x1D7FF},{0x1E140,0x1E149},{0x1E2F0,0x1E2F9},
    };
    return uni_in_ranges(cp, ranges, sizeof(ranges) / sizeof(ranges[0]));
}

/* XID_Start approximation: letters (major blocks) + underscore. */
bool cvm_uni_is_xid_start(uint32_t cp) {
    if ((cp >= 'A' && cp <= 'Z') || (cp >= 'a' && cp <= 'z') || cp == '_') return true;
    if (cp < 0xAA) return false;
    static const uint32_t ranges[][2] = {
        {0x00AA,0x00AA},{0x00BA,0x00BA},{0x00C0,0x00D6},{0x00D8,0x00F6},{0x00F8,0x02FF},
        {0x0370,0x0373},{0x0375,0x0377},{0x037A,0x037D},{0x037F,0x037F},{0x0386,0x0386},
        {0x0388,0x038A},{0x038C,0x038C},{0x038E,0x03A1},{0x03A3,0x03CE},{0x03D0,0x03FF},
        {0x0400,0x0484},{0x0487,0x052F},
        {0x0531,0x0556},{0x0559,0x0559},{0x0561,0x0587},
        {0x05D0,0x05EA},{0x05F0,0x05F2},
        {0x0620,0x0620},{0x0640,0x0640},{0x0641,0x064A},{0x066E,0x06D3},{0x06D5,0x06D5},
        {0x06E5,0x06E6},{0x06EE,0x06FC},{0x06FF,0x06FF},
        {0x0710,0x0710},{0x074A,0x074A},{0x074D,0x07B1},{0x07C0,0x07EA},{0x07F4,0x07F5},
        {0x0800,0x083E},{0x0840,0x0858},{0x08A0,0x08B4},
        {0x0904,0x0939},{0x093D,0x093D},{0x0950,0x0950},{0x0958,0x0961},{0x0971,0x0977},
        {0x0979,0x097C},{0x0985,0x098C},{0x098F,0x0990},{0x0993,0x09A8},{0x09AA,0x09B0},
        {0x09B2,0x09B2},{0x09B6,0x09B9},{0x09DC,0x09DD},{0x09DF,0x09E1},{0x09F0,0x09F1},
        {0x0A05,0x0A0A},{0x0A0F,0x0A10},{0x0A13,0x0A28},{0x0A2A,0x0A30},{0x0A32,0x0A33},
        {0x0A35,0x0A36},{0x0A38,0x0A39},{0x0A59,0x0A5C},{0x0A5E,0x0A5E},{0x0A72,0x0A74},
        {0x0A85,0x0A8D},{0x0A8F,0x0A91},{0x0A93,0x0AA8},{0x0AAA,0x0AB0},{0x0AB2,0x0AB3},
        {0x0AB5,0x0AB9},{0x0ABD,0x0ABD},{0x0AD0,0x0AD0},{0x0AE0,0x0AE1},
        {0x0B05,0x0B0C},{0x0B0F,0x0B10},{0x0B13,0x0B28},{0x0B2A,0x0B30},{0x0B32,0x0B33},
        {0x0B35,0x0B39},{0x0B5C,0x0B5D},{0x0B5F,0x0B61},{0x0B71,0x0B71},{0x0B83,0x0B83},
        {0x0B85,0x0B8A},{0x0B8E,0x0B90},{0x0B92,0x0B95},{0x0B99,0x0B9A},{0x0B9C,0x0B9C},
        {0x0B9E,0x0B9F},{0x0BA3,0x0BA4},{0x0BA8,0x0BAA},{0x0BAE,0x0BB9},{0x0BD0,0x0BD0},
        {0x0C05,0x0C0C},{0x0C0E,0x0C10},{0x0C12,0x0C28},{0x0C2A,0x0C33},{0x0C35,0x0C39},
        {0x0C60,0x0C61},{0x0C85,0x0C8C},{0x0C8E,0x0C90},{0x0C92,0x0CA8},{0x0CAA,0x0CB3},
        {0x0CB5,0x0CB9},{0x0CDE,0x0CDE},{0x0CE0,0x0CE1},
        {0x0D05,0x0D0C},{0x0D0E,0x0D10},{0x0D12,0x0D3A},{0x0D60,0x0D61},
        {0x0D85,0x0D96},{0x0D9A,0x0DB1},{0x0DB3,0x0DBB},{0x0DBD,0x0DBD},{0x0DC0,0x0DC6},
        {0x0E01,0x0E30},{0x0E32,0x0E33},{0x0E40,0x0E46},
        {0x0E81,0x0E82},{0x0E84,0x0E84},{0x0E87,0x0E88},{0x0E8A,0x0E8A},{0x0E8D,0x0E8D},
        {0x0E94,0x0E97},{0x0E99,0x0E9F},{0x0EA1,0x0EA3},{0x0EA5,0x0EA5},{0x0EA7,0x0EA7},
        {0x0EAA,0x0EAB},{0x0EAD,0x0EB0},{0x0EB2,0x0EB3},{0x0EBD,0x0EBD},{0x0EC0,0x0EC4},
        {0x0EC6,0x0EC6},
        {0x0F00,0x0F00},{0x0F40,0x0F47},{0x0F49,0x0F6C},{0x0F88,0x0FBC},
        {0x1000,0x102A},{0x103F,0x103F},{0x1062,0x1064},{0x1067,0x106D},{0x1075,0x1081},
        {0x108E,0x108E},{0x10A0,0x10C5},{0x10C7,0x10C7},{0x10CD,0x10CD},
        {0x10D0,0x10FA},{0x10FC,0x10FF},
        {0x1100,0x115F},{0x11A3,0x11A7},{0x11A8,0x11FA},{0x11FB,0x11FF},
        {0x1200,0x1248},{0x124A,0x124D},{0x1250,0x1256},{0x1258,0x1258},{0x125A,0x125D},
        {0x1260,0x1288},{0x128A,0x128D},{0x1290,0x12B0},{0x12B2,0x12B5},{0x12B8,0x12BE},
        {0x12C0,0x12C0},{0x12C2,0x12C5},{0x12C8,0x12D6},{0x12D8,0x1310},{0x1312,0x1315},
        {0x1318,0x135A},{0x1380,0x138F},{0x13A0,0x13F4},{0x1401,0x166C},{0x166F,0x167F},
        {0x1681,0x169A},{0x16A0,0x16EA},{0x16EE,0x16F8},
        {0x1700,0x170C},{0x170E,0x1711},{0x1720,0x1731},{0x1740,0x1751},{0x1760,0x176C},
        {0x176E,0x1770},{0x1772,0x1773},
        {0x1780,0x17B3},{0x17D7,0x17D7},{0x17DC,0x17DC},
        {0x1820,0x1842},{0x1843,0x1843},{0x1844,0x1844},{0x185F,0x185F},{0x1860,0x186E},
        {0x1885,0x1886},
        {0x1877,0x1878},{0x1880,0x1884},{0x1887,0x1887},{0x1888,0x1889},{0x188E,0x18A8},
        {0x18AA,0x18AA},{0x18B0,0x18B0},{0x18D0,0x18D1},{0x18D8,0x18D8},
        {0x1900,0x191E},{0x1950,0x196D},{0x1970,0x1974},{0x1980,0x19AB},{0x19C1,0x19C1},
        {0x19C8,0x19C9},{0x19D9,0x19DA},{0x19E0,0x19FF},
        {0x1A00,0x1A16},{0x1A20,0x1A54},{0x1AA7,0x1AA7},{0x1B05,0x1B33},{0x1B45,0x1B45},
        {0x1B83,0x1BA0},{0x1BAE,0x1BAF},{0x1BC0,0x1BE5},{0x1C00,0x1C23},{0x1C2C,0x1C33},
        {0x1C5A,0x1C7D},{0x1CE9,0x1CEC},{0x1CEE,0x1CF1},{0x1CF2,0x1CF3},
        {0x1CF5,0x1CF6},
        {0x2102,0x2102},{0x2107,0x2107},{0x210A,0x2113},{0x2115,0x2115},{0x2118,0x211F},
        {0x2124,0x2124},{0x2126,0x2126},{0x2128,0x2128},{0x212A,0x212E},
        {0x212F,0x2134},{0x2135,0x2138},{0x2139,0x2139},{0x213C,0x213F},{0x2145,0x2149},
        {0x2160,0x2188},{0x2C00,0x2C2F},{0x2C30,0x2C5E},
        {0x2C60,0x2C7B},{0x2C80,0x2CE4},{0x2D00,0x2D25},{0x2D27,0x2D27},{0x2D2D,0x2D2D},
        {0x2D30,0x2D67},{0x2D80,0x2D96},{0x2DA0,0x2DA6},{0x2DA8,0x2DAE},{0x2DB0,0x2DB6},
        {0x2DB8,0x2DBE},{0x2DC0,0x2DC6},{0x2DC8,0x2DCE},{0x2DD0,0x2DD6},{0x2DD8,0x2DDE},
        {0x3005,0x3007},{0x3021,0x3029},{0x3031,0x3035},{0x3038,0x303C},{0x3041,0x3096},
        {0x309D,0x309F},{0x30A1,0x30FA},{0x30FC,0x30FF},
        {0x3105,0x312D},{0x3131,0x318E},{0x31A0,0x31BA},{0x31F0,0x31FF},
        {0x3400,0x4DBF},{0x4E00,0x9FFF},{0xA000,0xA48C},{0xA717,0xA71F},{0xA788,0xA788},
        {0xA7AA,0xA7AA},{0xA7AB,0xA7AD},{0xA7B0,0xA7B7},{0xA7F7,0xA801},{0xA803,0xA805},
        {0xA807,0xA80A},{0xA80C,0xA822},{0xA840,0xA873},{0xA882,0xA8B3},{0xA8F2,0xA8F7},
        {0xA8FB,0xA908},{0xA90A,0xA925},{0xA930,0xA946},{0xA960,0xA97C},{0xA984,0xA9B2},
        {0xA9E0,0xA9E4},{0xA9E6,0xA9EF},{0xA9FA,0xA9FE},{0xAA00,0xAA28},{0xAA40,0xAA42},
        {0xAA44,0xAA4B},{0xAA60,0xAA76},{0xAA7A,0xAA7A},{0xAAB0,0xAAB0},{0xAAB1,0xAAB1},
        {0xAAB5,0xAAB6},{0xAAB9,0xAABD},{0xAAC0,0xAAC0},{0xAAC2,0xAAC2},{0xAADB,0xAADD},
        {0xAB01,0xAB06},{0xAB09,0xAB0E},{0xAB11,0xAB16},{0xAB20,0xAB26},{0xAB28,0xAB2E},
        {0xABC0,0xABE2},{0xAC00,0xD7A3},{0xD7B0,0xD7FB},{0xF900,0xFAFF},
        {0xFE70,0xFE74},{0xFE76,0xFEFC},{0xFF21,0xFF3A},{0xFF41,0xFF5A},{0xFF66,0xFFBE},
        {0xFFC2,0xFFC7},{0xFFCA,0xFFCF},{0xFFD2,0xFFD7},{0xFFDA,0xFFDC},
        {0x10000,0x1000B},{0x1000D,0x10026},{0x10028,0x1003A},{0x1003C,0x1003D},
        {0x1003E,0x1003F},{0x10050,0x10059},{0x1005D,0x1005D},{0x1005E,0x1005E},
        {0x10060,0x1007C},{0x10080,0x100FA},{0x10100,0x10102},{0x10140,0x10174},
        {0x10190,0x1019A},{0x101A0,0x101A0},{0x101FD,0x101FD},{0x10280,0x1029C},
        {0x102A0,0x102D0},{0x10300,0x1031E},{0x10330,0x1034A},{0x10350,0x10375},
        {0x10376,0x1037A},{0x10380,0x1039A},{0x103A0,0x103C3},{0x103C6,0x103D5},
        {0x10400,0x1044F},{0x10450,0x1047F},{0x10480,0x104A8},{0x104B0,0x104D3},
        {0x10530,0x10563},{0x10600,0x10736},{0x10800,0x10805},{0x10808,0x10808},
        {0x1080A,0x1080C},{0x1080F,0x1080F},{0x108A0,0x108D2},{0x10900,0x10919},
        {0x10920,0x10939},{0x10980,0x1099F},{0x10A00,0x10A03},{0x10B00,0x10B35},
        {0x10B40,0x10B59},{0x10B60,0x10B7F},{0x10C00,0x10C48},{0x10C80,0x10CB2},
        {0x10D00,0x10D23},{0x10E80,0x10EA9},{0x10F00,0x10F2F},{0x10F70,0x10F70},
        {0x10FA0,0x10FA6},{0x11000,0x11001},{0x11013,0x11037},{0x11070,0x11070},
        {0x11080,0x110B9},{0x11100,0x11102},{0x11113,0x11133},{0x11173,0x11174},
        {0x11180,0x11181},{0x111B5,0x111B5},{0x111B6,0x111BE},{0x111C2,0x111C3},
        {0x111C5,0x111C5},{0x111C9,0x111CC},{0x11228,0x11228},{0x112B0,0x112B9},
        {0x112DF,0x112DF},{0x112E3,0x112EA},{0x11303,0x11303},{0x11305,0x1130C},
        {0x1130E,0x11310},{0x11313,0x11328},{0x1132A,0x11330},{0x11332,0x11333},
        {0x1133C,0x1133D},{0x11347,0x11347},{0x1134B,0x1134C},{0x1134F,0x11357},
        {0x1135D,0x1135D},{0x11361,0x11361},{0x11363,0x11363},{0x11366,0x1136C},
        {0x11370,0x11374},{0x1143F,0x1145F},{0x11470,0x1147C},{0x11480,0x11483},
        {0x11485,0x11489},{0x1148B,0x1148C},{0x11490,0x11493},{0x1149B,0x1149E},
        {0x114A0,0x114C0},{0x11580,0x115B1},{0x115B8,0x115B9},{0x115BC,0x115BD},
        {0x115BF,0x115C0},{0x115DC,0x115DD},{0x11680,0x116A7},{0x116AB,0x116AB},
        {0x116AD,0x116AD},{0x116B0,0x116B7},{0x11713,0x1171A},{0x1171D,0x1171D},
        {0x11720,0x1172B},{0x118A0,0x118DF},{0x11900,0x11930},{0x11932,0x11935},
        {0x11943,0x11943},{0x11947,0x11947},{0x1194B,0x1194B},{0x119D4,0x119D7},
        {0x119DA,0x119E0},{0x119E2,0x119E2},{0x119E4,0x119E4},{0x119E6,0x119E6},
        {0x119E8,0x119EA},{0x11A47,0x11A47},{0x11A51,0x11A56},{0x11A59,0x11A5B},
        {0x11A8A,0x11A96},{0x11A98,0x11A99},{0x11C2F,0x11C36},{0x11C38,0x11C3D},
        {0x11C3F,0x11C3F},{0x11C92,0x11CA7},{0x11CAA,0x11CB2},{0x11CB3,0x11CB5},
        {0x11D31,0x11D36},{0x11D5A,0x11D5B},{0x11D60,0x11D61},{0x11D62,0x11D65},
        {0x11D67,0x11D6A},{0x11D6C,0x11D6D},{0x11D6F,0x11D7E},{0x11D80,0x11D96},
        {0x11D98,0x11D9A},{0x11F00,0x11F0A},{0x11F12,0x11F33},{0x11F40,0x11F42},
        {0x11F50,0x11F50},{0x11F53,0x11F53},{0x11F55,0x11F59},{0x11F5A,0x11F5B},
        {0x16A0F,0x16A0F},{0x16A20,0x16A2F},{0x16A38,0x16A3E},{0x16A60,0x16A69},
        {0x16A70,0x16AC1},{0x16B30,0x16B36},{0x16F00,0x16F08},{0x16F2E,0x16F2E},
        {0x16F40,0x16F4F},{0x16F8F,0x16F92},{0x16FE4,0x16FE4},{0x16FF1,0x16FF1},
        {0x1B170,0x1B2FB},{0x1BC00,0x1BC9A},{0x1BC9D,0x1BC9E},{0x1BCA0,0x1BCA3},
        {0x1D167,0x1D169},{0x1D16D,0x1D172},{0x1D17B,0x1D182},{0x1D185,0x1D18B},
        {0x1D1AA,0x1D1AD},{0x1D242,0x1D244},{0x1E800,0x1E8C7},{0x1E900,0x1E943},
        {0x1EAD0,0x1EAD6},{0x1EB00,0x1EB3A},{0x1EC71,0x1EC72},
        {0x1EE00,0x1EE03},{0x1EE21,0x1EE22},{0x1EE24,0x1EE24},{0x1EE27,0x1EE27},
        {0x1EE29,0x1EE29},{0x1EE2B,0x1EE2B},{0x1EE2D,0x1EE2D},{0x1EE59,0x1EE5A},
        {0x1EE5D,0x1EE5D},{0x1EE5F,0x1EE5F},{0x1EE61,0x1EE61},{0x1EE63,0x1EE63},
        {0x1EE65,0x1EE65},{0x1EE6C,0x1EE7C},{0x1EE7F,0x1EE7F},{0x1EE81,0x1EE83},
        {0x1EE85,0x1EE85},{0x1EE88,0x1EE8B},{0x1EE8D,0x1EE8D},{0x1EE8F,0x1EE8F},
        {0x1EE91,0x1EE91},{0x1EE93,0x1EE94},{0x1EE97,0x1EE97},{0x1EE99,0x1EE99},
        {0x1EE9B,0x1EE9B},{0x1EEC3,0x1EEC3},{0x1EEC5,0x1EEC5},{0x1EF00,0x1EF12},
        {0x20000,0x2A6DF},{0x2A700,0x2B73F},
        {0x2B740,0x2B81F},{0x2B820,0x2CEAF},{0x2CEB0,0x2EBEF},{0x2F800,0x2FA1F},
        {0x30000,0x3134F},
    };
    return uni_in_ranges(cp, ranges, sizeof(ranges) / sizeof(ranges[0]));
}

bool cvm_uni_is_xid_continue(uint32_t cp) {
    if (cvm_uni_is_xid_start(cp)) return true;
    if (cp >= '0' && cp <= '9') return true;
    if (cp == 0x00B7 || cp == 0x0387 || cp == 0x200C || cp == 0x200D ||
        cp == 0x203F || cp == 0x2040 || cp == 0x2054 ||
        cp == 0x1369 || cp == 0x1370 || cp == 0x1371) return true;
    if (uni_is_nd(cp)) return true;
    static const uint32_t ranges[][2] = {
        {0x0300,0x036F},{0x0483,0x0489},{0x0591,0x05BD},{0x05BF,0x05BF},{0x05C1,0x05C2},
        {0x05C4,0x05C7},{0x0610,0x061A},{0x064B,0x065F},{0x0670,0x0670},{0x06D6,0x06DC},
        {0x06DF,0x06E4},{0x06E7,0x06E8},{0x06EA,0x06ED},{0x0711,0x0711},{0x0730,0x074A},
        {0x07A6,0x07B0},{0x07EB,0x07F3},{0x0816,0x082B},{0x0859,0x085B},{0x08D3,0x08E1},
        {0x08E3,0x0902},{0x093A,0x093A},{0x093C,0x093C},{0x0941,0x0948},{0x094D,0x094D},
        {0x0951,0x0957},{0x0962,0x0963},{0x0981,0x0981},{0x09BC,0x09BC},{0x09C1,0x09C4},
        {0x09CD,0x09CD},{0x09E2,0x09E3},{0x0A01,0x0A02},{0x0A3C,0x0A3C},{0x0A41,0x0A42},
        {0x0A47,0x0A48},{0x0A4B,0x0A4D},{0x0A51,0x0A51},{0x0A70,0x0A71},{0x0A75,0x0A75},
        {0x0A81,0x0A82},{0x0ABC,0x0ABC},{0x0AC1,0x0AC5},{0x0AC7,0x0AC8},{0x0ACD,0x0ACD},
        {0x0AE2,0x0AE3},{0x0B01,0x0B01},{0x0B3C,0x0B3C},{0x0B3F,0x0B3F},{0x0B41,0x0B44},
        {0x0B4D,0x0B4D},{0x0B56,0x0B56},{0x0B62,0x0B63},{0x0B82,0x0B82},{0x0BC0,0x0BC0},
        {0x0BCD,0x0BCD},{0x0C3E,0x0C40},{0x0C46,0x0C48},{0x0C4A,0x0C4D},{0x0C55,0x0C56},
        {0x0C62,0x0C63},{0x0C81,0x0C81},{0x0CBC,0x0CBC},{0x0CBF,0x0CBF},{0x0CC6,0x0CC6},
        {0x0CCC,0x0CCD},{0x0CE2,0x0CE3},{0x0D41,0x0D44},{0x0D4D,0x0D4D},{0x0D62,0x0D63},
        {0x0DCA,0x0DCA},{0x0DD2,0x0DD4},{0x0DD6,0x0DD6},
        {0x0E31,0x0E31},{0x0E34,0x0E3A},{0x0E47,0x0E4E},
        {0x0EB1,0x0EB1},{0x0EB4,0x0EB9},{0x0EBB,0x0EBC},{0x0EC8,0x0ECD},
        {0x0F18,0x0F19},{0x0F35,0x0F35},{0x0F37,0x0F37},{0x0F39,0x0F39},{0x0F71,0x0F7E},
        {0x0F80,0x0F84},{0x0F86,0x0F87},{0x0F8D,0x0F97},{0x0F99,0x0FBC},
        {0x0FC6,0x0FC6},{0x102D,0x1030},{0x1032,0x1037},{0x1039,0x103A},{0x103D,0x103E},
        {0x1058,0x1059},{0x105E,0x1060},{0x1071,0x1074},{0x1082,0x1082},{0x1085,0x1086},
        {0x108D,0x108D},{0x109D,0x109D},
        {0x135D,0x135F},{0x1712,0x1714},{0x1732,0x1734},{0x1752,0x1753},{0x1772,0x1773},
        {0x17B4,0x17B5},{0x17B7,0x17BD},{0x17C6,0x17C6},{0x17C9,0x17D3},{0x17DD,0x17DD},
        {0x180B,0x180D},{0x18A9,0x18A9},{0x1920,0x1922},{0x1927,0x1928},{0x1932,0x1932},
        {0x1939,0x193B},{0x1A17,0x1A18},{0x1A1B,0x1A1B},{0x1A56,0x1A56},{0x1A58,0x1A5E},
        {0x1A60,0x1A60},{0x1A62,0x1A65},{0x1A6B,0x1A72},{0x1A80,0x1A80},{0x1A82,0x1A82},
        {0x1B34,0x1B34},{0x1B36,0x1B3A},{0x1B3C,0x1B3C},{0x1B42,0x1B42},{0x1B6B,0x1B73},
        {0x1B80,0x1B81},{0x1BA2,0x1BA5},{0x1BA8,0x1BA9},{0x1BAB,0x1BAD},{0x1BE6,0x1BE6},
        {0x1BE8,0x1BE9},{0x1BED,0x1BED},{0x1BEF,0x1BF1},{0x1C2C,0x1C33},{0x1C36,0x1C37},
        {0x1CD0,0x1CD2},{0x1CD4,0x1CE0},{0x1CE2,0x1CE8},{0x1CED,0x1CED},{0x1CF4,0x1CF4},
        {0x1CF8,0x1CF9},{0x1DC0,0x1DF5},{0x1DFC,0x1DFF},{0x20D0,0x20F0},{0x2CEF,0x2CF1},
        {0x2D7F,0x2D7F},{0x2DE0,0x2DFF},{0x302A,0x302D},{0x3099,0x309A},
        {0xA66F,0xA672},{0xA674,0xA67D},{0xA69E,0xA69F},{0xA6F0,0xA6F1},{0xA802,0xA802},
        {0xA806,0xA806},{0xA80B,0xA80B},{0xA825,0xA826},{0xA8C4,0xA8C4},{0xA8E0,0xA8F1},
        {0xA926,0xA92D},{0xA947,0xA951},{0xA980,0xA982},{0xA9B3,0xA9B3},{0xA9B6,0xA9B9},
        {0xA9BC,0xA9BD},{0xA9E5,0xA9E5},{0xAA29,0xAA2E},{0xAA31,0xAA32},{0xAA35,0xAA36},
        {0xAA43,0xAA43},{0xAA4C,0xAA4D},{0xAA7C,0xAA7C},{0xAAB0,0xAAB0},{0xAAB2,0xAAB4},
        {0xAAB7,0xAAB8},{0xAABE,0xAABF},{0xAAC1,0xAAC1},{0xAAEC,0xAAED},{0xAAF6,0xAAF6},
        {0xABE5,0xABE7},{0xABE9,0xABE9},{0xABEC,0xABED},
        {0xFB1E,0xFB1E},{0xFE00,0xFE0F},{0xFE20,0xFE2F},
        {0x101FD,0x101FD},{0x102E0,0x102E0},{0x10376,0x1037A},{0x10A01,0x10A03},
        {0x10A05,0x10A06},{0x10A0C,0x10A0F},{0x10A38,0x10A3A},{0x10A3F,0x10A3F},
        {0x10AE5,0x10AE6},{0x11001,0x11001},{0x11038,0x11046},{0x1107F,0x11081},
        {0x110B3,0x110B6},{0x110B9,0x110B9},{0x11100,0x11102},{0x11127,0x1112B},
        {0x1112D,0x11134},{0x11173,0x11173},{0x11180,0x11181},{0x111B6,0x111BE},
        {0x111C2,0x111C3},{0x111C5,0x111C5},{0x111C9,0x111CC},{0x1122F,0x11231},
        {0x11234,0x11234},{0x11236,0x11237},{0x112DF,0x112DF},{0x112E3,0x112EA},
        {0x11300,0x11301},{0x1133C,0x1133D},{0x11340,0x11340},{0x11366,0x1136C},
        {0x11370,0x11374},{0x11438,0x1143F},{0x11442,0x11444},{0x11446,0x11446},
        {0x114B3,0x114B8},{0x114BA,0x114BA},{0x114BF,0x114C0},{0x114C2,0x114C3},
        {0x115B2,0x115B5},{0x115BC,0x115BD},{0x115BF,0x115C0},{0x115DC,0x115DD},
        {0x11633,0x1163A},{0x1163D,0x1163D},{0x1163F,0x11640},{0x116AB,0x116AB},
        {0x116AD,0x116AD},{0x116B0,0x116B7},{0x116B7,0x116B7},{0x1171D,0x1171D},
        {0x11722,0x11725},{0x11727,0x1172B},{0x1182F,0x11837},{0x11839,0x1183A},
        {0x1193B,0x1193C},{0x1193E,0x11943},{0x119D4,0x119D7},{0x119DA,0x119E2},
        {0x119E4,0x119E4},{0x119E6,0x119E6},{0x119E8,0x119EA},{0x11A01,0x11A0A},
        {0x11A33,0x11A38},{0x11A3B,0x11A3E},{0x11A47,0x11A47},{0x11A51,0x11A56},
        {0x11A59,0x11A5B},{0x11A8A,0x11A96},{0x11A98,0x11A99},{0x11C30,0x11C36},
        {0x11C38,0x11C3D},{0x11C3F,0x11C3F},{0x11C92,0x11CA7},{0x11CAA,0x11CB2},
        {0x11CAB,0x11CB2},{0x11CB3,0x11CB5},{0x11D31,0x11D36},{0x11D3A,0x11D3A},
        {0x11D3C,0x11D3D},{0x11D3F,0x11D45},{0x11D47,0x11D47},{0x11D90,0x11D91},
        {0x11D95,0x11D95},{0x11D97,0x11D97},{0x11EF3,0x11EF4},{0x16AF0,0x16AF4},
        {0x16B30,0x16B36},{0x16F4F,0x16F4F},{0x16F8F,0x16F92},{0x16FE4,0x16FE4},
        {0x1BC9D,0x1BC9E},{0x1BCA0,0x1BCA3},{0x1D173,0x1D17A},{0x1D17B,0x1D182},
        {0x1D185,0x1D18B},{0x1D1AA,0x1D1AD},{0x1D242,0x1D244},{0x1DA00,0x1DA36},
        {0x1DA3B,0x1DA6C},{0x1DA75,0x1DA75},{0x1DA84,0x1DA84},{0x1DA9B,0x1DA9F},
        {0x1DAA1,0x1DAAF},{0x1E8D0,0x1E8D6},{0x1E944,0x1E94A},{0x1E94B,0x1E94B},
        {0x1E8D0,0x1E8D6},{0xE0100,0xE01EF},
    };
    return uni_in_ranges(cp, ranges, sizeof(ranges) / sizeof(ranges[0]));
}

/* re \w: alphanumeric (letters, Nd, Nl/No numerics, Other_Alphabetic
 * marks) plus underscore. XID_Continue-only chars (connector/middle-dot/
 * ZWJ/ZWNJ, Other_ID_Start symbols/marks, generic combining blocks) are
 * not word chars in CPython's sre. */
bool cvm_uni_is_word(uint32_t cp) {
    if (cp == 0x00B7 || cp == 0x0387 || cp == 0x200C || cp == 0x200D ||
        cp == 0x203F || cp == 0x2040 || cp == 0x2054 ||
        cp == 0x2118 || cp == 0x212E || cp == 0x1885 || cp == 0x1886) return false;
    if (cp >= 0x0300 && cp <= 0x036F && cp != 0x0345) return false;
    if ((cp >= 0x0483 && cp <= 0x0489) || (cp >= 0x0591 && cp <= 0x05AF) ||
        (cp >= 0x0610 && cp <= 0x061A) || (cp >= 0x06D6 && cp <= 0x06E4) ||
        (cp >= 0x08D3 && cp <= 0x0902) || (cp >= 0x1CD0 && cp <= 0x1CF4) ||
        (cp >= 0x1DC0 && cp <= 0x1DFF) || (cp >= 0x20D0 && cp <= 0x20F0) ||
        (cp >= 0xFE00 && cp <= 0xFE0F) || (cp >= 0xFE20 && cp <= 0xFE2F) ||
        (cp >= 0x1D160 && cp <= 0x1D1AD) || (cp >= 0x1DA00 && cp <= 0x1DAAF) ||
        (cp >= 0xE0100 && cp <= 0xE01EF)) return false;
    if (cvm_uni_is_xid_continue(cp)) return true;
    if (cp == 0x00B2 || cp == 0x00B3 || cp == 0x00B9 ||
        (cp >= 0x00BC && cp <= 0x00BE) ||
        (cp >= 0x09F4 && cp <= 0x09F9) ||
        (cp >= 0x0C78 && cp <= 0x0C7E) ||
        (cp >= 0x0D70 && cp <= 0x0D75) ||
        (cp >= 0x1369 && cp <= 0x1371) ||
        (cp >= 0x17F0 && cp <= 0x17F9) ||
        (cp >= 0x2070 && cp <= 0x2079) ||
        (cp >= 0x2080 && cp <= 0x2089) ||
        (cp >= 0x2150 && cp <= 0x218B) ||
        (cp >= 0x2460 && cp <= 0x249B) ||
        cp == 0x24EA ||
        cp == 0x3007 ||
        (cp >= 0x3021 && cp <= 0x3029) ||
        (cp >= 0x3038 && cp <= 0x303A) ||
        (cp >= 0x3220 && cp <= 0x3229) ||
        (cp >= 0x3230 && cp <= 0x3239) ||
        (cp >= 0x3280 && cp <= 0x3289) ||
        (cp >= 0x32B1 && cp <= 0x32BF) ||
        (cp >= 0xA820 && cp <= 0xA82C) ||
        (cp >= 0x10107 && cp <= 0x10133) ||
        (cp >= 0x10320 && cp <= 0x10323) ||
        (cp >= 0x10858 && cp <= 0x1085F) ||
        (cp >= 0x10916 && cp <= 0x1091B) ||
        (cp >= 0x10A40 && cp <= 0x10A47) ||
        (cp >= 0x10A7D && cp <= 0x10A7E) ||
        (cp >= 0x11052 && cp <= 0x11065) ||
        (cp >= 0x16F03 && cp <= 0x16F03) ||
        (cp >= 0x16F93 && cp <= 0x16F9F) ||
        (cp >= 0x1BC0 && cp <= 0x1BC9) ||
        (cp >= 0x1E140 && cp <= 0x1E149) ||
        (cp >= 0x1EC71 && cp <= 0x1EC72) ||
        (cp >= 0x1EDD0 && cp <= 0x1EDD9) ||
        (cp >= 0x1EEF0 && cp <= 0x1EEF9)) return true;
    return false;
}

static bool utf8_decode_cp(const char *ps, uint32_t ls, uint32_t *io_pos, uint32_t *out_cp) {
    uint32_t i = *io_pos;
    if (i >= ls) return false;
    unsigned char c = (unsigned char)ps[i];
    if (c < 0x80) {
        *out_cp = c;
        *io_pos = i + 1;
        return true;
    }
    uint32_t cp = 0;
    uint32_t extra = 0;
    if ((c & 0xE0) == 0xC0) { cp = c & 0x1F; extra = 1; }
    else if ((c & 0xF0) == 0xE0) { cp = c & 0x0F; extra = 2; }
    else if ((c & 0xF8) == 0xF0) { cp = c & 0x07; extra = 3; }
    else return false;
    if (i + extra >= ls) return false;
    for (uint32_t k = 1; k <= extra; k++) {
        unsigned char cc = (unsigned char)ps[i + k];
        if ((cc & 0xC0) != 0x80) return false;
        cp = (cp << 6) | (cc & 0x3F);
    }
    *out_cp = cp;
    *io_pos = i + extra + 1;
    return true;
}

static CvmValue str_m_isidentifier(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    uint32_t pos = 0;
    uint32_t cp = 0;
    if (!utf8_decode_cp(ps, ls, &pos, &cp)) return CVM_FALSE;
    if (!cvm_uni_is_xid_start(cp)) return CVM_FALSE;
    while (pos < ls) {
        if (!utf8_decode_cp(ps, ls, &pos, &cp)) return CVM_FALSE;
        if (!cvm_uni_is_xid_continue(cp)) return CVM_FALSE;
    }
    return CVM_TRUE;
}

static CvmValue str_m_partition(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (argc != 2) { cvm_set_exception(vm, "TypeError", "partition() takes 1 argument"); return CVM_UNBOUND; }
    char tsep[8]; const char *psep = NULL; uint32_t lsep = 0;
    if (!cvm_str_view(args[1], tsep, &psep, &lsep) || lsep == 0) {
        cvm_set_exception(vm, "ValueError", "empty separator");
        return CVM_UNBOUND;
    }
    CvmTuple *res = cvm_tuple_new(vm, 3);
    int64_t found_idx = -1;
    if (lsep <= ls) {
        for (uint32_t i = 0; i <= ls - lsep; i++) {
            if (memcmp(ps + i, psep, lsep) == 0) { found_idx = (int64_t)i; break; }
        }
    }
    if (found_idx < 0) {
        cvm_incref(args[0]);
        res->items[0] = args[0];
        res->items[1] = cvm_string_new(vm, "", 0);
        res->items[2] = cvm_string_new(vm, "", 0);
    } else {
        uint32_t idx = (uint32_t)found_idx;
        res->items[0] = cvm_string_new(vm, ps, idx);
        cvm_incref(args[1]);
        res->items[1] = args[1];
        res->items[2] = cvm_string_new(vm, ps + idx + lsep, ls - idx - lsep);
    }
    return cvm_from_obj(res);
}

static CvmValue str_m_rpartition(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (argc != 2) { cvm_set_exception(vm, "TypeError", "rpartition() takes 1 argument"); return CVM_UNBOUND; }
    char tsep[8]; const char *psep = NULL; uint32_t lsep = 0;
    if (!cvm_str_view(args[1], tsep, &psep, &lsep) || lsep == 0) {
        cvm_set_exception(vm, "ValueError", "empty separator");
        return CVM_UNBOUND;
    }
    CvmTuple *res = cvm_tuple_new(vm, 3);
    int64_t found_idx = -1;
    if (lsep <= ls) {
        for (int64_t i = (int64_t)(ls - lsep); i >= 0; i--) {
            if (memcmp(ps + i, psep, lsep) == 0) { found_idx = i; break; }
        }
    }
    if (found_idx < 0) {
        res->items[0] = cvm_string_new(vm, "", 0);
        res->items[1] = cvm_string_new(vm, "", 0);
        cvm_incref(args[0]);
        res->items[2] = args[0];
    } else {
        uint32_t idx = (uint32_t)found_idx;
        res->items[0] = cvm_string_new(vm, ps, idx);
        cvm_incref(args[1]);
        res->items[1] = args[1];
        res->items[2] = cvm_string_new(vm, ps + idx + lsep, ls - idx - lsep);
    }
    return cvm_from_obj(res);
}

static CvmValue str_m_isascii(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    for (uint32_t i = 0; i < ls; i++) if ((unsigned char)ps[i] >= 128) return CVM_FALSE;
    return CVM_TRUE;
}

static CvmValue str_m_islower(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    bool has_cased = false;
    uint32_t pos = 0;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp)) return CVM_FALSE;
        if (cvm_uni_cp_is_upper(cp) || cvm_uni_cp_is_titlecase(cp)) return CVM_FALSE;
        if (cvm_uni_cp_is_lower(cp)) has_cased = true;
    }
    return cvm_from_bool(has_cased);
}

static CvmValue str_m_isupper(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    bool has_cased = false;
    uint32_t pos = 0;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp)) return CVM_FALSE;
        if (cvm_uni_cp_is_lower(cp)) return CVM_FALSE;
        if (cvm_uni_cp_is_upper(cp) || cvm_uni_cp_is_titlecase(cp)) has_cased = true;
    }
    return cvm_from_bool(has_cased);
}

static CvmValue str_m_removeprefix(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (argc != 2) { cvm_set_exception(vm, "TypeError", "removeprefix() takes 1 argument"); return CVM_UNBOUND; }
    char tp[8]; const char *pp = NULL; uint32_t lp = 0;
    if (!cvm_str_view(args[1], tp, &pp, &lp)) { cvm_set_exception(vm, "TypeError", "removeprefix() requires str"); return CVM_UNBOUND; }
    if (lp <= ls && memcmp(ps, pp, lp) == 0) return cvm_string_new(vm, ps + lp, ls - lp);
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue str_m_removesuffix(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (argc != 2) { cvm_set_exception(vm, "TypeError", "removesuffix() takes 1 argument"); return CVM_UNBOUND; }
    char tp[8]; const char *pp = NULL; uint32_t lp = 0;
    if (!cvm_str_view(args[1], tp, &pp, &lp)) { cvm_set_exception(vm, "TypeError", "removesuffix() requires str"); return CVM_UNBOUND; }
    if (lp > 0 && lp <= ls && memcmp(ps + ls - lp, pp, lp) == 0) return cvm_string_new(vm, ps, ls - lp);
    cvm_incref(args[0]);
    return args[0];
}

static CvmValue str_m_capitalize(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return cvm_string_new(vm, "", 0);
    StrBuf sb;
    sb_init(&sb, ls + 4U);
    uint32_t pos = 0;
    bool first = true;
    while (pos < ls) {
        uint32_t cp = 0;
        if (!utf8_decode_cp(ps, ls, &pos, &cp)) { sb_append_char(&sb, ps[pos - 1]); first = false; continue; }
        if (first) {
            if (cp == 0x00DF) { sb_append_char(&sb, 'S'); sb_append_char(&sb, 'S'); }
            else str_buf_append_cp(&sb, cvm_uni_upper_cp(cp));
            first = false;
        } else {
            str_buf_append_cp(&sb, cvm_uni_lower_cp(cp));
        }
    }
    return sb_finish(vm, &sb);
}

static CvmValue str_m_zfill(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    int64_t width = 0;
    if (argc != 2 || !cvm_val_as_i64(args[1], &width)) { cvm_set_exception(vm, "TypeError", "zfill() requires int"); return CVM_UNBOUND; }
    if (width <= (int64_t)ls) { cvm_incref(args[0]); return args[0]; }
    uint32_t pad = (uint32_t)(width - (int64_t)ls);
    StrBuf sb;
    sb_init(&sb, (uint32_t)width);
    uint32_t start = 0;
    if (ls > 0 && (ps[0] == '+' || ps[0] == '-')) { sb_append_char(&sb, ps[0]); start = 1; }
    for (uint32_t i = 0; i < pad; i++) sb_append_char(&sb, '0');
    sb_append(&sb, ps + start, ls - start);
    return sb_finish(vm, &sb);
}

static CvmValue str_m_expandtabs(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (argc < 1 || !cvm_str_view(args[0], tmp, &p, &l)) {
        cvm_set_exception(vm, "TypeError", "expandtabs() requires str");
        return CVM_UNBOUND;
    }
    int64_t tabsize = 8;
    if (argc >= 2) {
        cvm_val_as_i64(args[1], &tabsize);
    } else if (kwargs != NULL) {
        CvmValue kt = cvm_string_new(vm, "tabsize", 7);
        CvmValue tv = CVM_UNBOUND;
        if (cvm_dict_get(kwargs, kt, &tv)) cvm_val_as_i64(tv, &tabsize);
        cvm_decref(vm, kt);
    }
    StrBuf sb;
    sb_init(&sb, l + 16);
    int64_t col = 0;
    for (uint32_t i = 0; i < l; i++) {
        char c = p[i];
        if (c == '\t') {
            if (tabsize > 0) {
                int64_t spaces = tabsize - (col % tabsize);
                for (int64_t j = 0; j < spaces; j++) sb_append_char(&sb, ' ');
                col += spaces;
            }
        } else {
            sb_append_char(&sb, c);
            if (c == '\n' || c == '\r') col = 0;
            else if (((uint8_t)c & 0xC0U) != 0x80U) col++;
        }
    }
    return sb_finish(vm, &sb);
}

static CvmValue str_m_just_common(CvmVM *vm, const CvmValue *args, uint32_t argc, int mode) {
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (argc < 2 || argc > 3 || !cvm_str_view(args[0], tmp, &p, &l)) {
        cvm_set_exception(vm, "TypeError", "justify requires (self, width[, fillchar])");
        return CVM_UNBOUND;
    }
    int64_t width = 0;
    if (!cvm_val_as_i64(args[1], &width)) {
        cvm_set_exception(vm, "TypeError", "width must be int");
        return CVM_UNBOUND;
    }
    char ftmp[8]; const char *fp = " "; uint32_t fl = 1;
    if (argc == 3) {
        if (!cvm_str_view(args[2], ftmp, &fp, &fl) || fl == 0) {
            cvm_set_exception(vm, "TypeError", "fillchar must be a character");
            return CVM_UNBOUND;
        }
    }
    int64_t cp_len = 0;
    for (uint32_t i = 0; i < l; i++) {
        if (((uint8_t)p[i] & 0xC0U) != 0x80U) cp_len++;
    }
    if (width <= cp_len) {
        cvm_incref(args[0]);
        return args[0];
    }
    int64_t pad = width - cp_len;
    int64_t left = (mode == 0) ? 0 : (mode == 1 ? pad : (pad / 2));
    int64_t right = pad - left;
    StrBuf sb;
    sb_init(&sb, l + (size_t)pad * fl + 8);
    for (int64_t i = 0; i < left; i++) sb_append(&sb, fp, fl);
    sb_append(&sb, p, l);
    for (int64_t i = 0; i < right; i++) sb_append(&sb, fp, fl);
    return sb_finish(vm, &sb);
}

static CvmValue str_m_ljust(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { (void)kw; return str_m_just_common(vm, args, argc, 0); }
static CvmValue str_m_rjust(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { (void)kw; return str_m_just_common(vm, args, argc, 1); }
static CvmValue str_m_center(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { (void)kw; return str_m_just_common(vm, args, argc, 2); }

static void reg_str_method(CvmVM *vm, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, nv, vm->type_str);
    cvm_dict_set(vm, vm->type_str->dict, nv, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, nv);
}

void cvm_str_register_methods(CvmVM *vm) {
    reg_str_method(vm, "__getitem__", str_m_getitem);
    reg_str_method(vm, "__add__", str_m_add);
    reg_str_method(vm, "__mul__", str_m_mul);
    reg_str_method(vm, "__rmul__", str_m_mul);
    reg_str_method(vm, "__mod__", str_m_mod);
    reg_str_method(vm, "__rmod__", str_m_rmod);
    reg_str_method(vm, "__eq__", str_m_eq);
    reg_str_method(vm, "__ne__", str_m_ne);
    reg_str_method(vm, "__lt__", str_m_lt);
    reg_str_method(vm, "__le__", str_m_le);
    reg_str_method(vm, "__gt__", str_m_gt);
    reg_str_method(vm, "__ge__", str_m_ge);
    reg_str_method(vm, "join", str_m_join);
    reg_str_method(vm, "split", str_m_split);
    reg_str_method(vm, "rsplit", str_m_rsplit);
    reg_str_method(vm, "splitlines", str_m_splitlines);
    reg_str_method(vm, "strip", str_m_strip);
    reg_str_method(vm, "lstrip", str_m_lstrip);
    reg_str_method(vm, "rstrip", str_m_rstrip);
    reg_str_method(vm, "startswith", str_m_startswith);
    reg_str_method(vm, "endswith", str_m_endswith);
    reg_str_method(vm, "replace", str_m_replace);
    reg_str_method(vm, "find", str_m_find);
    reg_str_method(vm, "rfind", str_m_rfind);
    reg_str_method(vm, "index", str_m_index);
    reg_str_method(vm, "rindex", str_m_rindex);
    reg_str_method(vm, "count", str_m_count);
    reg_str_method(vm, "lower", str_m_lower);
    reg_str_method(vm, "upper", str_m_upper);
    reg_str_method(vm, "swapcase", str_m_swapcase);
    reg_str_method(vm, "casefold", str_m_casefold);
    reg_str_method(vm, "title", str_m_title);
    reg_str_method(vm, "istitle", str_m_istitle);
    reg_str_method(vm, "isprintable", str_m_isprintable);
    reg_str_method(vm, "isdigit", str_m_isdigit);
    reg_str_method(vm, "isdecimal", str_m_isdecimal);
    reg_str_method(vm, "isnumeric", str_m_isnumeric);
    reg_str_method(vm, "isascii", str_m_isascii);
    reg_str_method(vm, "islower", str_m_islower);
    reg_str_method(vm, "isupper", str_m_isupper);
    reg_str_method(vm, "removeprefix", str_m_removeprefix);
    reg_str_method(vm, "removesuffix", str_m_removesuffix);
    reg_str_method(vm, "capitalize", str_m_capitalize);
    reg_str_method(vm, "zfill", str_m_zfill);
    reg_str_method(vm, "isalpha", str_m_isalpha);
    reg_str_method(vm, "isalnum", str_m_isalnum);
    reg_str_method(vm, "isspace", str_m_isspace);
    reg_str_method(vm, "format", str_m_format);
    reg_str_method(vm, "format_map", str_m_format_map);
    reg_str_method(vm, "translate", str_m_translate);
    reg_str_method(vm, "isidentifier", str_m_isidentifier);
    reg_str_method(vm, "partition", str_m_partition);
    reg_str_method(vm, "rpartition", str_m_rpartition);
    reg_str_method(vm, "expandtabs", str_m_expandtabs);
    reg_str_method(vm, "ljust", str_m_ljust);
    reg_str_method(vm, "rjust", str_m_rjust);
    reg_str_method(vm, "center", str_m_center);
    {
        CvmValue k = cvm_string_new(vm, "maketrans", 9);
        CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, str_m_maketrans, k);
        CvmStaticMethod *sm = cvm_staticmethod_new(vm, cvm_from_obj(bf));
        cvm_dict_set(vm, vm->type_str->dict, k, cvm_from_obj(sm));
        cvm_decref(vm, cvm_from_obj(sm));
        cvm_decref(vm, cvm_from_obj(bf));
        cvm_decref(vm, k);
    }
}

/* --- markupsafe.escape fast path (installed over the Python module attr) --- */

static bool markup_is_special(unsigned char c) {
    return c == '&' || c == '<' || c == '>' || c == '\'' || c == '"';
}

static const char *markup_escape_replacement(unsigned char c, uint32_t *out_len) {
    switch (c) {
    case '&': *out_len = 5; return "&amp;";
    case '<': *out_len = 4; return "&lt;";
    case '>': *out_len = 4; return "&gt;";
    case '\'': *out_len = 5; return "&#39;";
    default: *out_len = 5; return "&#34;";
    }
}

/* Escape a string value borrowed: returns owned ref (same string incref'd
 * when no specials), or UNBOUND on error. */
static CvmValue markup_escape_str(CvmVM *vm, CvmValue s) {
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (!cvm_str_view(s, tmp, &p, &l)) {
        cvm_set_exception(vm, "TypeError", "expected str");
        return CVM_UNBOUND;
    }
    uint32_t need = 0;
    bool any = false;
    for (uint32_t i = 0; i < l; i++) {
        unsigned char c = (unsigned char)p[i];
        if (markup_is_special(c)) {
            uint32_t rl = 0;
            markup_escape_replacement(c, &rl);
            need += rl;
            any = true;
        } else {
            need += 1;
        }
    }
    if (!any) {
        cvm_incref(s);
        return s;
    }
    char *buf = (char *)malloc((size_t)need);
    if (!buf) abort();
    uint32_t o = 0;
    for (uint32_t i = 0; i < l; i++) {
        unsigned char c = (unsigned char)p[i];
        if (markup_is_special(c)) {
            uint32_t rl = 0;
            const char *r = markup_escape_replacement(c, &rl);
            memcpy(buf + o, r, rl);
            o += rl;
        } else {
            buf[o++] = (char)c;
        }
    }
    CvmValue res = cvm_string_new(vm, buf, need);
    free(buf);
    return res;
}

static CvmValue markup_construct(CvmVM *vm, CvmValue str_owned) {
    CvmType *mt = vm->type_markup;
    if (mt == NULL) {
        /* Fallback: call the Markup class value if somehow unset. */
        cvm_decref(vm, str_owned);
        cvm_set_exception(vm, "RuntimeError", "markupsafe.Markup not installed");
        return CVM_UNBOUND;
    }
    CvmInstance *inst = cvm_instance_new(vm, mt);
    inst->base_val = str_owned; /* steals ref */
    return cvm_from_obj(inst);
}

static CvmValue markup_escape_impl(CvmVM *vm, const CvmValue *args, uint32_t argc,
                                   CvmDict *kw, bool silent) {
    if (kw != NULL && kw->count > 0) {
        cvm_set_exception(vm, "TypeError", "escape() takes no keyword arguments");
        return CVM_UNBOUND;
    }
    if (argc != 1) {
        cvm_set_exception(vm, "TypeError", "escape() takes exactly one argument");
        return CVM_UNBOUND;
    }
    CvmValue s = args[0];
    if (silent && s == CVM_NONE) {
        return markup_construct(vm, cvm_string_new(vm, "", 0));
    }
    /* Exact-str fast path (mirrors markupsafe.escape's type(s) is str). */
    if (cvm_is_obj(s) && cvm_val_type(vm, s) == vm->type_str) {
        CvmValue esc = markup_escape_str(vm, s);
        if (esc == CVM_UNBOUND) return CVM_UNBOUND;
        return markup_construct(vm, esc);
    }
    if (cvm_is_sstr(s)) {
        CvmValue esc = markup_escape_str(vm, s);
        if (esc == CVM_UNBOUND) return CVM_UNBOUND;
        return markup_construct(vm, esc);
    }
    /* __html__ protocol path: Markup(s.__html__()) via the class call. */
    CvmType *st = cvm_val_type(vm, s);
    if (st != NULL) {
        CvmValue kh = cvm_string_new(vm, "__html__", 8);
        CvmValue hfn = cvm_type_lookup_mro_vm(vm, st, kh);
        if (hfn != CVM_UNBOUND && hfn != CVM_NONE) {
            CvmValue html_fn = cvm_getattr(vm, s, kh);
            cvm_decref(vm, kh);
            if (html_fn == CVM_UNBOUND) return CVM_UNBOUND;
            CvmValue r = cvm_call_value(vm, html_fn, NULL, 0, NULL);
            cvm_decref(vm, html_fn);
            if (r == CVM_UNBOUND) return CVM_UNBOUND;
            CvmValue mv = cvm_from_obj(vm->type_markup);
            CvmValue out = cvm_call_value(vm, mv, &r, 1, NULL);
            cvm_decref(vm, r);
            return out;
        }
        cvm_decref(vm, kh);
    }
    CvmValue s2 = cvm_val_to_str(vm, s);
    if (s2 == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue esc = markup_escape_str(vm, s2);
    cvm_decref(vm, s2);
    if (esc == CVM_UNBOUND) return CVM_UNBOUND;
    return markup_construct(vm, esc);
}

static CvmValue markup_m_escape(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return markup_escape_impl(vm, args, argc, kw, false);
}

static CvmValue markup_m_escape_silent(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return markup_escape_impl(vm, args, argc, kw, true);
}

void cvm_markup_install_escape(CvmVM *vm, CvmDict *mod_dict) {
    if (mod_dict == NULL || vm->type_markup != NULL) return;
    CvmValue mk = cvm_string_new(vm, "Markup", 6);
    CvmValue mv = CVM_UNBOUND;
    if (!cvm_dict_get(mod_dict, mk, &mv) || !cvm_is_obj(mv) ||
        cvm_as_obj(mv)->kind != CVM_OBJ_TYPE) {
        cvm_decref(vm, mk);
        return;
    }
    vm->type_markup = (CvmType *)cvm_as_obj(mv);
    cvm_decref(vm, mk);

    CvmValue ke = cvm_string_new(vm, "escape", 6);
    CvmBuiltinFn *fe = cvm_builtin_fn_new(vm, markup_m_escape, ke);
    fe->module = cvm_string_new(vm, "markupsafe", 10);
    cvm_dict_set(vm, mod_dict, ke, cvm_from_obj(fe));
    cvm_decref(vm, cvm_from_obj(fe));
    cvm_decref(vm, ke);

    CvmValue ks = cvm_string_new(vm, "escape_silent", 13);
    CvmBuiltinFn *fs = cvm_builtin_fn_new(vm, markup_m_escape_silent, ks);
    fs->module = cvm_string_new(vm, "markupsafe", 10);
    cvm_dict_set(vm, mod_dict, ks, cvm_from_obj(fs));
    cvm_decref(vm, cvm_from_obj(fs));
    cvm_decref(vm, ks);
}
