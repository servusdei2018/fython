//go:build cvm && cgo

#include "cvm_val.h"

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

bool cvm_str_view(CvmValue v, char tmp[7], const char **out_ptr, uint32_t *out_len) {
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
    return false;
}

int cvm_str_cmp(CvmValue a, CvmValue b) {
    char ta[7], tb[7];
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
    char ts[7];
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

CvmValue cvm_str_getitem(CvmVM *vm, CvmValue s, int64_t idx) {
    char ts[7];
    const char *ps = NULL;
    uint32_t ls = 0;
    cvm_str_view(s, ts, &ps, &ls);
    int64_t n = (int64_t)ls;
    if (idx < 0) idx += n;
    if (idx < 0 || idx >= n) {
        cvm_set_exception(vm, "IndexError", "string index out of range");
        return CVM_UNBOUND;
    }
    return cvm_string_new(vm, ps + idx, 1);
}

CvmValue cvm_str_slice(CvmVM *vm, CvmValue s, CvmValue start_v, CvmValue stop_v, CvmValue step_v) {
    char ts[7];
    const char *ps = NULL;
    uint32_t ls = 0;
    cvm_str_view(s, ts, &ps, &ls);
    int64_t start = 0, stop = 0, step = 1, slicelen = 0;
    if (!cvm_normalize_slice(vm, start_v, stop_v, step_v, (int64_t)ls, &start, &stop, &step, &slicelen)) {
        return CVM_UNBOUND;
    }
    if (slicelen == 0) {
        return cvm_string_new(vm, "", 0);
    }
    if (step == 1) {
        return cvm_string_new(vm, ps + start, (uint32_t)slicelen);
    }
    char *buf = (char *)malloc((size_t)slicelen + 1);
    if (!buf) abort();
    for (int64_t i = 0, cur = start; i < slicelen; i++, cur += step) {
        buf[i] = ps[cur];
    }
    CvmValue res = cvm_string_new(vm, buf, (uint32_t)slicelen);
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
    char th[7], tn[7];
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
        char buf[32];
        int n = snprintf(buf, sizeof(buf), "%lld", (long long)cvm_as_smi(v));
        sb_append(sb, buf, (size_t)n);
        return;
    }
    if (cvm_is_sstr(v)) {
        char tmp[7];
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
        char buf[32];
        int n = snprintf(buf, sizeof(buf), "%lld", (long long)((const CvmInt64 *)h)->val);
        sb_append(sb, buf, (size_t)n);
        return;
    }
    case CVM_OBJ_BIGINT: {
        CvmValue s = cvm_bigint_to_str(vm, v, 10);
        if (s != CVM_UNBOUND) {
            char tmp[7]; const char *p = NULL; uint32_t l = 0;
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
    case CVM_OBJ_RANGE: {
        const CvmRange *r = (const CvmRange *)h;
        char buf[96];
        int n = (r->step == 1)
            ? snprintf(buf, sizeof(buf), "range(%lld, %lld)", (long long)r->start, (long long)r->stop)
            : snprintf(buf, sizeof(buf), "range(%lld, %lld, %lld)", (long long)r->start, (long long)r->stop, (long long)r->step);
        sb_append(sb, buf, (size_t)n);
        return;
    }
    case CVM_OBJ_TYPE: {
        const CvmType *t = (const CvmType *)h;
        sb_append_cstr(sb, "<class '");
        char tmp[7]; const char *p = NULL; uint32_t l = 0;
        if (cvm_str_view(t->name, tmp, &p, &l)) sb_append(sb, p, l);
        sb_append_cstr(sb, "'>");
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
    return cvm_val_to_repr(vm, v);
}

/* --- Format value (OP_FORMAT_VALUE) & % formatting --- */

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

    char tspec[7];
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

    if (type == 'f' || type == 'F' || type == 'e' || type == 'E' || type == 'g' || type == 'G' || type == '%') {
        is_num = true;
        double d = 0.0;
        if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_FLOAT) {
            d = ((const CvmFloat *)cvm_as_obj(v))->val;
        } else if (cvm_is_int_like(v)) {
            d = cvm_int_to_double(v);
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
    } else if (cvm_is_int_like(v) && (type == 0 || type == 'd' || type == 'x' || type == 'X' || type == 'o' || type == 'b')) {
        is_num = true;
        int base = (type == 'x' || type == 'X') ? 16 : (type == 'o' ? 8 : (type == 'b' ? 2 : 10));
        CvmValue sv = cvm_bigint_to_str(vm, v, base);
        char tmp[7]; const char *p = NULL; uint32_t l = 0;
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
        char tmp[7]; const char *p = NULL; uint32_t l = 0;
        cvm_str_view(sv, tmp, &p, &l);
        if (precision >= 0 && (uint32_t)precision < l) l = (uint32_t)precision;
        sb_append(&core, p, l);
        cvm_decref(vm, sv);
    }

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
    char tf[7];
    const char *pf = NULL;
    uint32_t lf = 0;
    if (!cvm_str_view(fmt, tf, &pf, &lf)) {
        cvm_set_exception(vm, "TypeError", "expected str for % formatting");
        return CVM_UNBOUND;
    }

    const CvmValue *args = &arg;
    uint32_t nargs = 1;
    CvmDict *mapping = NULL;
    if (cvm_is_obj(arg)) {
        uint8_t k = cvm_as_obj(arg)->kind;
        if (k == CVM_OBJ_TUPLE) {
            const CvmTuple *t = (const CvmTuple *)cvm_as_obj(arg);
            args = t->items;
            nargs = t->hdr.aux;
        } else if (k == CVM_OBJ_DICT) {
            mapping = (CvmDict *)cvm_as_obj(arg);
        }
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
        if (i < lf && pf[i] == '(') {
            i++;
            uint32_t kstart = i;
            while (i < lf && pf[i] != ')') i++;
            if (i >= lf || mapping == NULL) {
                free(sb.data);
                cvm_set_exception(vm, "TypeError", "format requires a mapping");
                return CVM_UNBOUND;
            }
            CvmValue kv = cvm_string_new(vm, pf + kstart, i - kstart);
            bool found = cvm_dict_get(mapping, kv, &cur);
            cvm_decref(vm, kv);
            if (!found) {
                free(sb.data);
                cvm_set_exception(vm, "KeyError", "format key not found");
                return CVM_UNBOUND;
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
        char tmp[7]; const char *fp = NULL; uint32_t fl = 0;
        cvm_str_view(formatted, tmp, &fp, &fl);
        sb_append(&sb, fp, fl);
        cvm_decref(vm, formatted);
    }
    return sb_finish(vm, &sb);
}

/* --- Native str methods --- */

static bool expect_str_self(CvmVM *vm, const CvmValue *args, uint32_t argc,
                            char tmp[7], const char **out_p, uint32_t *out_l) {
    if (argc < 1 || !cvm_str_view(args[0], tmp, out_p, out_l)) {
        cvm_set_exception(vm, "TypeError", "descriptor requires a 'str' object");
        return false;
    }
    return true;
}

static CvmValue str_m_join(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char tsep[7]; const char *psep = NULL; uint32_t lsep = 0;
    if (!expect_str_self(vm, args, argc, tsep, &psep, &lsep)) return CVM_UNBOUND;
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "str.join() takes exactly one argument");
        return CVM_UNBOUND;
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
        char ti[7]; const char *pi = NULL; uint32_t li = 0;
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
    char ts[7]; const char *ps = NULL; uint32_t ls = 0;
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

    char tsep[7]; const char *psep = NULL; uint32_t lsep = 0;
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
    char ts[7]; const char *ps = NULL; uint32_t ls = 0;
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
        char tsep[7]; const char *psep = NULL; uint32_t lsep = 0;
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
    char ts[7]; const char *ps = NULL; uint32_t ls = 0;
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
    char ts[7]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    bool use_chars = (argc >= 2 && args[1] != CVM_NONE);
    char tc[7]; const char *pc = NULL; uint32_t lc = 0;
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
    return cvm_string_new(vm, ps + start, end - start);
}

static CvmValue str_m_strip (CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { (void)kw; return str_strip_impl(vm, args, argc, true, true); }
static CvmValue str_m_lstrip(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { (void)kw; return str_strip_impl(vm, args, argc, true, false); }
static CvmValue str_m_rstrip(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) { (void)kw; return str_strip_impl(vm, args, argc, false, true); }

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
    char tp[7]; const char *pp = NULL; uint32_t lp = 0;
    if (!cvm_str_view(pref, tp, &pp, &lp)) return false;
    if (end < start || lp > end - start) return false;
    return lp == 0 || memcmp(ps + start, pp, lp) == 0;
}

static bool match_suffix_single(const char *ps, uint32_t start, uint32_t end, CvmValue suff) {
    char tp[7]; const char *pp = NULL; uint32_t lp = 0;
    if (!cvm_str_view(suff, tp, &pp, &lp)) return false;
    if (end < start || lp > end - start) return false;
    return lp == 0 || memcmp(ps + end - lp, pp, lp) == 0;
}

static CvmValue str_m_startswith(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[7]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls) || argc < 2) return CVM_UNBOUND;
    uint32_t start = 0, end = ls;
    clamp_str_bounds(ls, args, argc, &start, &end);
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
    char ts[7]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls) || argc < 2) return CVM_UNBOUND;
    uint32_t start = 0, end = ls;
    clamp_str_bounds(ls, args, argc, &start, &end);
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
    char ts[7], to[7], tn[7];
    const char *ps = NULL, *po = NULL, *pn = NULL;
    uint32_t ls = 0, lo = 0, ln = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (argc < 3 || !cvm_str_view(args[1], to, &po, &lo) || !cvm_str_view(args[2], tn, &pn, &ln)) {
        cvm_set_exception(vm, "TypeError", "replace() arguments must be str");
        return CVM_UNBOUND;
    }
    int64_t count = -1;
    if (argc >= 4) cvm_val_as_i64(args[3], &count);

    StrBuf sb;
    sb_init(&sb, ls + 16);
    if (lo == 0) {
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

    uint32_t pos = 0;
    int64_t reps = 0;
    while (pos <= ls && (count < 0 || reps < count)) {
        int64_t f = bytes_find(ps, ls, po, lo, pos, ls);
        if (f < 0) break;
        sb_append(&sb, ps + pos, (size_t)(f - (int64_t)pos));
        sb_append(&sb, pn, ln);
        pos = (uint32_t)f + lo;
        reps++;
    }
    sb_append(&sb, ps + pos, ls - pos);
    return sb_finish(vm, &sb);
}

static CvmValue str_m_find(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[7], tn[7]; const char *ps = NULL, *pn = NULL; uint32_t ls = 0, ln = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls) || argc < 2 || !cvm_str_view(args[1], tn, &pn, &ln)) {
        cvm_set_exception(vm, "TypeError", "find() requires str argument");
        return CVM_UNBOUND;
    }
    uint32_t start = 0, end = ls;
    clamp_str_bounds(ls, args, argc, &start, &end);
    return cvm_from_smi(bytes_find(ps, ls, pn, ln, start, end));
}

static CvmValue str_m_rfind(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[7], tn[7]; const char *ps = NULL, *pn = NULL; uint32_t ls = 0, ln = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls) || argc < 2 || !cvm_str_view(args[1], tn, &pn, &ln)) {
        cvm_set_exception(vm, "TypeError", "rfind() requires str argument");
        return CVM_UNBOUND;
    }
    uint32_t start = 0, end = ls;
    clamp_str_bounds(ls, args, argc, &start, &end);
    return cvm_from_smi(bytes_rfind(ps, ls, pn, ln, start, end));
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

static CvmValue str_m_count(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[7], tn[7]; const char *ps = NULL, *pn = NULL; uint32_t ls = 0, ln = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls) || argc < 2 || !cvm_str_view(args[1], tn, &pn, &ln)) {
        cvm_set_exception(vm, "TypeError", "count() requires str argument");
        return CVM_UNBOUND;
    }
    uint32_t start = 0, end = ls;
    clamp_str_bounds(ls, args, argc, &start, &end);
    if (ln == 0) {
        return cvm_from_smi((int64_t)(end >= start ? (end - start + 1) : 0));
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
    char ts[7]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    char *buf = (char *)malloc((size_t)ls + 1);
    if (!buf) abort();
    for (uint32_t i = 0; i < ls; i++) buf[i] = (char)tolower((unsigned char)ps[i]);
    CvmValue res = cvm_string_new(vm, buf, ls);
    free(buf);
    return res;
}

static CvmValue str_m_upper(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[7]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    char *buf = (char *)malloc((size_t)ls + 1);
    if (!buf) abort();
    for (uint32_t i = 0; i < ls; i++) buf[i] = (char)toupper((unsigned char)ps[i]);
    CvmValue res = cvm_string_new(vm, buf, ls);
    free(buf);
    return res;
}

static CvmValue str_m_isdigit(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[7]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    for (uint32_t i = 0; i < ls; i++) if (!isdigit((unsigned char)ps[i])) return CVM_FALSE;
    return CVM_TRUE;
}

static CvmValue str_m_isalpha(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[7]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    for (uint32_t i = 0; i < ls; i++) if (!isalpha((unsigned char)ps[i])) return CVM_FALSE;
    return CVM_TRUE;
}

static CvmValue str_m_isalnum(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[7]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    for (uint32_t i = 0; i < ls; i++) if (!isalnum((unsigned char)ps[i])) return CVM_FALSE;
    return CVM_TRUE;
}

static CvmValue str_m_isspace(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    char ts[7]; const char *ps = NULL; uint32_t ls = 0;
    if (!expect_str_self(vm, args, argc, ts, &ps, &ls)) return CVM_UNBOUND;
    if (ls == 0) return CVM_FALSE;
    for (uint32_t i = 0; i < ls; i++) if (!is_py_space((unsigned char)ps[i])) return CVM_FALSE;
    return CVM_TRUE;
}

static void reg_str_method(CvmVM *vm, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, nv, vm->type_str);
    cvm_dict_set(vm, vm->type_str->dict, nv, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, nv);
}

void cvm_str_register_methods(CvmVM *vm) {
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
    reg_str_method(vm, "count", str_m_count);
    reg_str_method(vm, "lower", str_m_lower);
    reg_str_method(vm, "upper", str_m_upper);
    reg_str_method(vm, "isdigit", str_m_isdigit);
    reg_str_method(vm, "isalpha", str_m_isalpha);
    reg_str_method(vm, "isalnum", str_m_isalnum);
    reg_str_method(vm, "isspace", str_m_isspace);
}
