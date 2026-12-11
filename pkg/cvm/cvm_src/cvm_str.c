//go:build cvm && cgo

#include "../cvm_val.h"

#include <ctype.h>
#include <stdio.h>
#include <stdlib.h>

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
    uint32_t mask = vm->str_cp_cap - 1U;
    uint32_t slot = str_cp_ptr_hash(s) & mask;
    uint32_t first_tomb = UINT32_MAX;
    for (;;) {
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
            if (step > 0 && want >= stop) break;
            if (step < 0 && want <= stop) break;
        }
        bi += clen;
        cp++;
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

static void append_repr(CvmVM *vm, StrBuf *sb, CvmValue v, int depth);

static void append_str_repr(StrBuf *sb, const char *p, uint32_t len) {
    bool has_single = false, has_double = false;
    for (uint32_t i = 0; i < len; i++) {
        if (p[i] == '\'') has_single = true;
        if (p[i] == '"') has_double = true;
    }
    char q = (has_single && !has_double) ? '"' : '\'';
    sb_append_char(sb, q);
    for (uint32_t i = 0; i < len; i++) {
        unsigned char c = (unsigned char)p[i];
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
    }
    sb_append_char(sb, q);
}

static void append_float(StrBuf *sb, double d) {
    if (d != d) { sb_append_cstr(sb, "nan"); return; }
    if (d == 1.0 / 0.0) { sb_append_cstr(sb, "inf"); return; }
    if (d == -1.0 / 0.0) { sb_append_cstr(sb, "-inf"); return; }
    char buf[64];
    snprintf(buf, sizeof(buf), "%.16g", d);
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

static void append_repr(CvmVM *vm, StrBuf *sb, CvmValue v, int depth) {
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
        const CvmTuple *t = (const CvmTuple *)h;
        uint16_t n = t->hdr.aux;
        sb_append_char(sb, '(');
        for (uint16_t i = 0; i < n; i++) {
            if (i > 0) sb_append(sb, ", ", 2);
            append_repr(vm, sb, t->items[i], depth + 1);
        }
        if (n == 1) sb_append_char(sb, ',');
        sb_append_char(sb, ')');
        return;
    }
    case CVM_OBJ_LIST: {
        const CvmList *lst = (const CvmList *)h;
        sb_append_char(sb, '[');
        for (uint32_t i = 0; i < lst->len; i++) {
            if (i > 0) sb_append(sb, ", ", 2);
            append_repr(vm, sb, lst->items[i], depth + 1);
        }
        sb_append_char(sb, ']');
        return;
    }
    case CVM_OBJ_DICT: {
        const CvmDict *d = (const CvmDict *)h;
        sb_append_char(sb, '{');
        uint32_t n = cvm_dict_nentries(d);
        bool first = true;
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, val = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(d, i, &k, &val)) continue;
            if (!first) sb_append(sb, ", ", 2);
            first = false;
            append_repr(vm, sb, k, depth + 1);
            sb_append(sb, ": ", 2);
            append_repr(vm, sb, val, depth + 1);
        }
        sb_append_char(sb, '}');
        return;
    }
    case CVM_OBJ_SET:
    case CVM_OBJ_FROZENSET: {
        const CvmSet *s = (const CvmSet *)h;
        bool frozen = (h->kind == CVM_OBJ_FROZENSET);
        if (s->count == 0) {
            sb_append_cstr(sb, frozen ? "frozenset()" : "set()");
            return;
        }
        sb_append_cstr(sb, frozen ? "frozenset({" : "{");
        bool first = true;
        for (uint32_t i = 0; i < s->cap; i++) {
            if (s->entries[i].state == 1) {
                if (!first) sb_append(sb, ", ", 2);
                first = false;
                append_repr(vm, sb, s->entries[i].key, depth + 1);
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
                append_repr(vm, sb, k, depth + 1);
            } else if (dv->hdr.aux == CVM_DICT_VIEW_VALUES) {
                append_repr(vm, sb, val, depth + 1);
            } else {
                sb_append_char(sb, '(');
                append_repr(vm, sb, k, depth + 1);
                sb_append(sb, ", ", 2);
                append_repr(vm, sb, val, depth + 1);
                sb_append_char(sb, ')');
            }
        }
        sb_append_cstr(sb, "])");
        return;
    }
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
            CvmValue rv = cvm_call_value(vm, fn, &v, 1, NULL);
            if (rv != CVM_UNBOUND) {
                char tmp[8]; const char *p = NULL; uint32_t l = 0;
                if (cvm_str_view(rv, tmp, &p, &l)) sb_append(sb, p, l);
                cvm_decref(vm, rv);
                return;
            }
            if (vm->exc_pending) return;
        }
        if (inst->base_val != CVM_UNBOUND) {
            append_repr(vm, sb, inst->base_val, depth + 1);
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
            for (uint16_t i = 0; i < exc->args->hdr.aux; i++) {
                if (i > 0) sb_append_cstr(sb, ", ");
                append_repr(vm, sb, exc->args->items[i], depth + 1);
            }
        }
        sb_append_char(sb, ')');
        return;
    }
    case CVM_OBJ_TYPE: {
        const CvmType *t = (const CvmType *)h;
        sb_append_cstr(sb, "<class '");
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        if (cvm_str_view(t->name, tmp, &p, &l)) sb_append(sb, p, l);
        sb_append_cstr(sb, "'>");
        return;
    }
    case CVM_OBJ_FUNC: {
        const CvmFunc *fn = (const CvmFunc *)h;
        sb_append_cstr(sb, "<function ");
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        if (fn->name != CVM_UNBOUND && cvm_str_view(fn->name, tmp, &p, &l)) sb_append(sb, p, l);
        sb_append_char(sb, '>');
        return;
    }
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

CvmValue cvm_val_to_repr(CvmVM *vm, CvmValue v) {
    StrBuf sb;
    sb_init(&sb, 32);
    append_repr(vm, &sb, v, 0);
    return sb_finish(vm, &sb);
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
            return cvm_call_value(vm, fn, &v, 1, NULL);
        }
        if (inst->base_val != CVM_UNBOUND) {
            CvmValue bv = inst->base_val;
            if (cvm_is_sstr(bv) || (cvm_is_obj(bv) && cvm_as_obj(bv)->kind == CVM_OBJ_STRING)) {
                cvm_incref(bv);
                return bv;
            }
            return cvm_val_to_str(vm, bv);
        }
    }
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_EXC) {
        const CvmException *exc = (const CvmException *)cvm_as_obj(v);
        if (exc->args == NULL || exc->args->hdr.aux == 0) {
            return cvm_string_new(vm, "", 0);
        }
        if (exc->args->hdr.aux == 1) {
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
            nargs = t->hdr.aux;
        } else if (k == CVM_OBJ_DICT) {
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
            i++; /* skip ')' */
        } else {
            if (arg_idx >= nargs) {
                free(sb.data);
                cvm_set_exception(vm, "TypeError", "not enough arguments for format string");
                return CVM_UNBOUND;
            }
            cur = args[arg_idx++];
        }

        /* Collect flags/width/precision into a spec string */
        uint32_t spec_start = i;
        while (i < lf && (pf[i] == '-' || pf[i] == '+' || pf[i] == ' ' || pf[i] == '0' || pf[i] == '#')) i++;
        while (i < lf && pf[i] >= '0' && pf[i] <= '9') i++;
        if (i < lf && pf[i] == '.') {
            i++;
            while (i < lf && pf[i] >= '0' && pf[i] <= '9') i++;
        }
        if (i >= lf) {
            free(sb.data);
            cvm_set_exception(vm, "ValueError", "incomplete format");
            return CVM_UNBOUND;
        }
        char conv = pf[i];
        uint8_t fconv = 0;
        char spec_buf[64];
        size_t sp_len = 0;
        /* Convert '-' flag to '<' alignment */
        for (uint32_t k = spec_start; k < i && sp_len + 2 < sizeof(spec_buf); k++) {
            spec_buf[sp_len++] = (pf[k] == '-') ? '<' : pf[k];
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
    if (!cvm_val_as_i64(key, &idx)) {
        cvm_set_exception(vm, "TypeError", "string indices must be integers or slices");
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
                nitems = h->aux;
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
                for (uint32_t i = 0; i < nitems; i++) {
                    char ti[8]; const char *pi = NULL; uint32_t li = 0;
                    if (i > 0 && lsep > 0) { memcpy(data + pos, psep, lsep); pos += lsep; }
                    cvm_str_view(items[i], ti, &pi, &li);
                    if (li > 0) memcpy(data + pos, pi, li);
                    pos += li;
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

static bool match_prefix_single(const char *ps, uint32_t start, uint32_t end, CvmValue pref) {
    char tp[8]; const char *pp = NULL; uint32_t lp = 0;
    if (!cvm_str_view(pref, tp, &pp, &lp)) return false;
    if (end < start || lp > end - start) return false;
    return lp == 0 || memcmp(ps + start, pp, lp) == 0;
}

static bool match_suffix_single(const char *ps, uint32_t start, uint32_t end, CvmValue suff) {
    char tp[8]; const char *pp = NULL; uint32_t lp = 0;
    if (!cvm_str_view(suff, tp, &pp, &lp)) return false;
    if (end < start || lp > end - start) return false;
    return lp == 0 || memcmp(ps + end - lp, pp, lp) == 0;
}

static CvmValue str_m_startswith(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls) || argc < 2) return CVM_UNBOUND;
    uint32_t start = 0, end = ls;
    clamp_str_bounds_char(ps, ls, args, argc, &start, &end);
    if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(args[1]);
        for (uint16_t i = 0; i < t->hdr.aux; i++) {
            if (match_prefix_single(ps, start, end, t->items[i])) return CVM_TRUE;
        }
        return CVM_FALSE;
    }
    return cvm_from_bool(match_prefix_single(ps, start, end, args[1]));
}

static CvmValue str_m_endswith(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls) || argc < 2) return CVM_UNBOUND;
    uint32_t start = 0, end = ls;
    clamp_str_bounds_char(ps, ls, args, argc, &start, &end);
    if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(args[1]);
        for (uint16_t i = 0; i < t->hdr.aux; i++) {
            if (match_suffix_single(ps, start, end, t->items[i])) return CVM_TRUE;
        }
        return CVM_FALSE;
    }
    return cvm_from_bool(match_suffix_single(ps, start, end, args[1]));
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

static CvmValue str_m_lower(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    char *buf = (char *)malloc((size_t)ls + 1);
    if (!buf) abort();
    bool ascii = str_val_is_ascii(args[0]);
    for (uint32_t i = 0; i < ls; i++) buf[i] = (char)tolower((unsigned char)ps[i]);
    CvmValue res = ascii ? cvm_string_new_ascii(vm, buf, ls) : cvm_string_new(vm, buf, ls);
    free(buf);
    return res;
}

static CvmValue str_m_upper(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    char *buf = (char *)malloc((size_t)ls + 1);
    if (!buf) abort();
    bool ascii = str_val_is_ascii(args[0]);
    for (uint32_t i = 0; i < ls; i++) buf[i] = (char)toupper((unsigned char)ps[i]);
    CvmValue res = ascii ? cvm_string_new_ascii(vm, buf, ls) : cvm_string_new(vm, buf, ls);
    free(buf);
    return res;
}

static CvmValue str_m_isdigit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    for (uint32_t i = 0; i < ls; i++) if (!isdigit((unsigned char)ps[i])) return CVM_FALSE;
    return CVM_TRUE;
}

static CvmValue str_m_isalpha(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    for (uint32_t i = 0; i < ls; i++) if (!isalpha((unsigned char)ps[i])) return CVM_FALSE;
    return CVM_TRUE;
}

static CvmValue str_m_isalnum(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    for (uint32_t i = 0; i < ls; i++) if (!isalnum((unsigned char)ps[i])) return CVM_FALSE;
    return CVM_TRUE;
}

static CvmValue str_m_isspace(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    for (uint32_t i = 0; i < ls; i++) if (!is_py_space((unsigned char)ps[i])) return CVM_FALSE;
    return CVM_TRUE;
}

static CvmValue str_m_format(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    const CvmValue *fargs = args + 1;
    uint32_t fargc = argc - 1;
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

            CvmValue spec_v = cvm_string_new(vm, spec_p, spec_l);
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

static CvmValue str_m_isidentifier(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    unsigned char c0 = (unsigned char)ps[0];
    if (!(isalpha(c0) || c0 == '_' || c0 >= 128)) return CVM_FALSE;
    for (uint32_t i = 1; i < ls; i++) {
        unsigned char c = (unsigned char)ps[i];
        if (!(isalnum(c) || c == '_' || c >= 128)) return CVM_FALSE;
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
    for (uint32_t i = 0; i < ls; i++) {
        unsigned char c = (unsigned char)ps[i];
        if (isupper(c)) return CVM_FALSE;
        if (islower(c)) has_cased = true;
    }
    return cvm_from_bool(has_cased);
}

static CvmValue str_m_isupper(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    bool has_cased = false;
    for (uint32_t i = 0; i < ls; i++) {
        unsigned char c = (unsigned char)ps[i];
        if (islower(c)) return CVM_FALSE;
        if (isupper(c)) has_cased = true;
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
    sb_init(&sb, ls);
    sb_append_char(&sb, (char)toupper((unsigned char)ps[0]));
    for (uint32_t i = 1; i < ls; i++) sb_append_char(&sb, (char)tolower((unsigned char)ps[i]));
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
    reg_str_method(vm, "isdigit", str_m_isdigit);
    reg_str_method(vm, "isdecimal", str_m_isdigit);
    reg_str_method(vm, "isnumeric", str_m_isdigit);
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
