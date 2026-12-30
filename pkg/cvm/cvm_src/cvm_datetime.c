//go:build cvm && cgo

/*
 * Native C _datetime extension module for CvmVM.
 * Implements timedelta, date, time, datetime (subclass of date), tzinfo, and timezone
 * with CPython-exact fromisoformat / isoformat / timestamp / arithmetic / comparisons
 * and zero Go-bridge CGO crossings.
 */

#include "../cvm_val.h"

#include <ctype.h>
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

enum {
    DT_MINYEAR = 1,
    DT_MAXYEAR = 9999,
    DT_MAX_DELTA_DAYS = 999999999,
    DT_MIN_DELTA_DAYS = -999999999,
};

static const int dt_days_in_month_tbl[13] = {
    0, 31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31
};
static const int dt_days_before_month_tbl[13] = {
    0, 0, 31, 59, 90, 120, 151, 181, 212, 243, 273, 304, 334
};

static inline bool dt_is_leap(int y) {
    return (y % 4 == 0) && ((y % 100 != 0) || (y % 400 == 0));
}

static inline int dt_days_in_month(int y, int m) {
    if (m == 2 && dt_is_leap(y)) return 29;
    return dt_days_in_month_tbl[m];
}

static inline int64_t dt_days_before_year(int y) {
    int64_t ym1 = (int64_t)y - 1;
    return ym1 * 365 + ym1 / 4 - ym1 / 100 + ym1 / 400;
}

static inline int64_t dt_ymd_to_ord(int y, int m, int d) {
    int64_t dbm = dt_days_before_month_tbl[m] + ((m > 2 && dt_is_leap(y)) ? 1 : 0);
    return dt_days_before_year(y) + dbm + d;
}

static void dt_ord_to_ymd(int64_t n, int *out_y, int *out_m, int *out_d) {
    /* Gregorian calendar conversion matching CPython Lib/_pydatetime.py */
    const int64_t DI400Y = 146097;
    const int64_t DI100Y = 36524;
    const int64_t DI4Y   = 1461;
    n -= 1;
    int64_t n400 = n / DI400Y;
    n %= DI400Y;
    int64_t year = n400 * 400 + 1;
    int64_t n100 = n / DI100Y;
    n %= DI100Y;
    int64_t n4 = n / DI4Y;
    n %= DI4Y;
    int64_t n1 = n / 365;
    n %= 365;
    year += n100 * 100 + n4 * 4 + n1;
    if (n1 == 4 || n100 == 4) {
        *out_y = (int)(year - 1);
        *out_m = 12;
        *out_d = 31;
        return;
    }
    bool leap = dt_is_leap((int)year);
    int month = (int)((n + 50) >> 5);
    int preceding = dt_days_before_month_tbl[month] + ((month > 2 && leap) ? 1 : 0);
    if (preceding > n) {
        month -= 1;
        preceding = dt_days_before_month_tbl[month] + ((month > 2 && leap) ? 1 : 0);
    }
    int day = (int)(n - preceding + 1);
    *out_y = (int)year;
    *out_m = month;
    *out_d = day;
}

static inline int64_t dt_floor_div(int64_t a, int64_t b) {
    int64_t q = a / b;
    int64_t r = a % b;
    if (r != 0 && ((r < 0) != (b < 0))) q--;
    return q;
}

static inline int64_t dt_floor_mod(int64_t a, int64_t b) {
    int64_t r = a % b;
    if (r != 0 && ((r < 0) != (b < 0))) r += b;
    return r;
}

static bool dt_check_date(CvmVM *vm, int y, int m, int d) {
    if (y < DT_MINYEAR || y > DT_MAXYEAR) {
        char buf[96];
        snprintf(buf, sizeof(buf), "year %d is out of range", y);
        cvm_set_exception(vm, "ValueError", buf);
        return false;
    }
    if (m < 1 || m > 12) {
        char buf[96];
        snprintf(buf, sizeof(buf), "month must be in 1..12, not %d", m);
        cvm_set_exception(vm, "ValueError", buf);
        return false;
    }
    int dim = dt_days_in_month(y, m);
    if (d < 1 || d > dim) {
        char buf[96];
        snprintf(buf, sizeof(buf), "day %d must be in range 1..%d for month %d in year %d", d, dim, m, y);
        cvm_set_exception(vm, "ValueError", buf);
        return false;
    }
    return true;
}

static bool dt_check_time(CvmVM *vm, int h, int mi, int s, int us, int fold) {
    if (h < 0 || h > 23) {
        char buf[96];
        snprintf(buf, sizeof(buf), "hour must be in 0..23, not %d", h);
        cvm_set_exception(vm, "ValueError", buf);
        return false;
    }
    if (mi < 0 || mi > 59) {
        char buf[96];
        snprintf(buf, sizeof(buf), "minute must be in 0..59, not %d", mi);
        cvm_set_exception(vm, "ValueError", buf);
        return false;
    }
    if (s < 0 || s > 59) {
        char buf[96];
        snprintf(buf, sizeof(buf), "second must be in 0..59, not %d", s);
        cvm_set_exception(vm, "ValueError", buf);
        return false;
    }
    if (us < 0 || us > 999999) {
        char buf[96];
        snprintf(buf, sizeof(buf), "microsecond must be in 0..999999, not %d", us);
        cvm_set_exception(vm, "ValueError", buf);
        return false;
    }
    if (fold != 0 && fold != 1) {
        cvm_set_exception(vm, "ValueError", "fold must be either 0 or 1");
        return false;
    }
    return true;
}

/* ---------------- type checking & kwarg helpers ---------------- */

static inline bool dt_is_inst_of(CvmValue v, const CvmType *tp) {
    if (tp == NULL || !cvm_is_obj(v)) return false;
    const CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind != CVM_OBJ_INSTANCE) return false;
    return cvm_type_is_subclass(((const CvmInstance *)h)->type, tp);
}

__attribute__((noinline))
static bool dt_is_tzinfo_compatible(CvmVM *vm, CvmValue tz) {
    if (tz == CVM_NONE) return true;
    if (dt_is_inst_of(tz, vm->type_tzinfo)) return true;
    /* Go-host tzinfo objects (e.g. zoneinfo.ZoneInfo) cross the bridge as
     * proxies; accept them when they expose the tzinfo protocol. */
    if (cvm_is_obj(tz) && cvm_as_obj(tz)->kind == CVM_OBJ_GO_PROXY) {
        CvmValue k = cvm_string_new_ascii(vm, "utcoffset", 9);
        CvmValue fn = cvm_getattr(vm, tz, k);
        cvm_decref(vm, k);
        if (fn != CVM_UNBOUND) {
            cvm_decref(vm, fn);
            return true;
        }
        if (vm->exc_pending) cvm_clear_exception(vm);
    }
    return false;
}

static bool dt_kw_get(CvmVM *vm, CvmDict *kw, const char *name, CvmValue *out) {
    if (kw == NULL || kw->count == 0) return false;
    CvmValue k = cvm_string_new_ascii(vm, name, (uint32_t)strlen(name));
    bool found = cvm_dict_get(kw, k, out);
    cvm_decref(vm, k);
    return found;
}

static bool dt_val_to_int(CvmVM *vm, CvmValue v, int *out, const char *name) {
    int64_t n = 0;
    if (!cvm_val_as_i64(v, &n)) {
        if (cvm_is_int_like(v)) {
            cvm_set_exception(vm, "OverflowError", "Python int too large to convert to C int");
            return false;
        }
        char buf[96];
        snprintf(buf, sizeof(buf), "'%s' must be an integer", name);
        cvm_set_exception(vm, "TypeError", buf);
        return false;
    }
    if (n < INT32_MIN || n > INT32_MAX) {
        cvm_set_exception(vm, "OverflowError", "Python int too large to convert to C int");
        return false;
    }
    *out = (int)n;
    return true;
}

static bool dt_val_to_double(CvmVM *vm, CvmValue v, double *out) {
    if (cvm_is_smi(v)) { *out = (double)cvm_as_smi(v); return true; }
    if (v == CVM_TRUE) { *out = 1.0; return true; }
    if (v == CVM_FALSE) { *out = 0.0; return true; }
    if (cvm_is_obj(v)) {
        const CvmObjHeader *h = cvm_as_obj(v);
        if (h->kind == CVM_OBJ_FLOAT) { *out = ((const CvmFloat *)h)->val; return true; }
        if (h->kind == CVM_OBJ_INT64) { *out = (double)((const CvmInt64 *)h)->val; return true; }
    }
    cvm_set_exception(vm, "TypeError", "unsupported type for timedelta component");
    return false;
}

static void dt_reg_method(CvmVM *vm, CvmType *tp, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmMethodDescr *md = cvm_method_descr_new(vm, fn, nv, tp);
    cvm_dict_set(vm, tp->dict, nv, cvm_from_obj(md));
    cvm_decref(vm, cvm_from_obj(md));
    cvm_decref(vm, nv);
}

static void dt_reg_classmethod(CvmVM *vm, CvmType *tp, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, fn, nv);
    CvmClassMethod *cm = cvm_classmethod_new(vm, cvm_from_obj(bf));
    cvm_dict_set(vm, tp->dict, nv, cvm_from_obj(cm));
    cvm_decref(vm, cvm_from_obj(cm));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, nv);
}

static void dt_reg_prop(CvmVM *vm, CvmType *tp, const char *name, CvmNativeFn getter) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, getter, nv);
    CvmProperty *prop = cvm_property_new(vm, cvm_from_obj(bf), CVM_NONE, CVM_NONE, CVM_NONE);
    cvm_dict_set(vm, tp->dict, nv, cvm_from_obj(prop));
    cvm_decref(vm, cvm_from_obj(prop));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, nv);
}

/* ---------------- timedelta ---------------- */

/* CPython repr uses tp_name: the module-qualified builtin name for exact
 * instances, or the subclass short name for subclass instances. */
static const char *dt_repr_type_name(CvmValue self, const CvmType *base_tp,
                                     const char *base_name, char *buf, size_t bufsz) {
    if (cvm_is_obj(self) && cvm_as_obj(self)->kind == CVM_OBJ_INSTANCE) {
        const CvmType *tp = ((const CvmInstance *)cvm_as_obj(self))->type;
        if (tp != NULL && tp != base_tp) {
            char tmp[8];
            const char *p = NULL;
            uint32_t l = 0;
            if (cvm_str_view(tp->name, tmp, &p, &l)) {
                if (l >= bufsz) l = (uint32_t)(bufsz - 1);
                memcpy(buf, p, l);
                buf[l] = '\0';
                return buf;
            }
        }
    }
    return base_name;
}

static CvmValue dt_timedelta_make(CvmVM *vm, CvmType *tp, int64_t days, int64_t secs, int64_t usecs) {
    /* Normalize microseconds -> seconds -> days */
    int64_t extra_s = dt_floor_div(usecs, 1000000);
    usecs = dt_floor_mod(usecs, 1000000);
    secs += extra_s;
    int64_t extra_d = dt_floor_div(secs, 86400);
    secs = dt_floor_mod(secs, 86400);
    days += extra_d;
    if (days < DT_MIN_DELTA_DAYS || days > DT_MAX_DELTA_DAYS) {
        cvm_set_exception(vm, "OverflowError", "timedelta days out of range");
        return CVM_UNBOUND;
    }
    CvmInstance *inst = cvm_instance_new(vm, tp);
    CvmTuple *t = cvm_tuple_new(vm, 3);
    t->items[0] = cvm_from_smi(days);
    t->items[1] = cvm_from_smi(secs);
    t->items[2] = cvm_from_smi(usecs);
    cvm_tuple_finalize_gc(vm, t);
    inst->base_val = cvm_from_obj(t);
    return cvm_from_obj(inst);
}

static inline bool dt_base_tuple(CvmValue v, uint16_t want, const CvmTuple **out) {
    if (!cvm_is_obj(v) || cvm_as_obj(v)->kind != CVM_OBJ_INSTANCE) return false;
    CvmValue bv = ((const CvmInstance *)cvm_as_obj(v))->base_val;
    if (!cvm_is_obj(bv) || cvm_as_obj(bv)->kind != CVM_OBJ_TUPLE) return false;
    if (((const CvmTuple *)cvm_as_obj(bv))->len != want) return false;
    *out = (const CvmTuple *)cvm_as_obj(bv);
    return true;
}

static inline void dt_td_unpack(CvmValue v, int64_t *d, int64_t *s, int64_t *us) {
    const CvmTuple *t = NULL;
    if (!dt_base_tuple(v, 3, &t)) { *d = 0; *s = 0; *us = 0; return; }
    *d = cvm_as_smi(t->items[0]);
    *s = cvm_as_smi(t->items[1]);
    *us = cvm_as_smi(t->items[2]);
}

static inline int64_t dt_td_total_us(CvmValue v) {
    int64_t d, s, us;
    dt_td_unpack(v, &d, &s, &us);
    return (d * 86400LL + s) * 1000000LL + us;
}

static inline double dt_floor_d(double x) {
    int64_t i = (int64_t)x;
    return (x < (double)i) ? (double)(i - 1) : (double)i;
}

static inline int64_t dt_round_even_i64(double x) {
    double f = dt_floor_d(x);
    double diff = x - f;
    int64_t fi = (int64_t)f;
    if (diff > 0.5) return fi + 1;
    if (diff < 0.5) return fi;
    return ((fi & 1LL) != 0) ? (fi + 1) : fi;
}

static CvmValue dt_td_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    static const char *const kNames[7] = {
        "days", "seconds", "microseconds", "milliseconds", "minutes", "hours", "weeks"
    };
    if (argc > 7) {
        cvm_set_exception(vm, "TypeError", "timedelta takes at most 7 positional arguments");
        return CVM_UNBOUND;
    }
    double vals[7] = { 0, 0, 0, 0, 0, 0, 0 };
    bool seen[7] = { false };
    for (uint32_t i = 0; i < argc; i++) {
        if (!dt_val_to_double(vm, args[i], &vals[i])) return CVM_UNBOUND;
        seen[i] = true;
    }
    if (kw != NULL && kw->count > 0) {
        for (uint32_t i = 0; i < 7; i++) {
            CvmValue kv = CVM_UNBOUND;
            if (dt_kw_get(vm, kw, kNames[i], &kv)) {
                if (seen[i]) {
                    cvm_set_exception(vm, "TypeError", "timedelta got multiple values for argument");
                    return CVM_UNBOUND;
                }
                if (!dt_val_to_double(vm, kv, &vals[i])) return CVM_UNBOUND;
            }
        }
    }
    /* Compute total microseconds using round-half-to-even for fractional inputs */
    double total_days = vals[0] + vals[6] * 7.0;
    if (!isfinite(total_days)) {
        cvm_set_exception(vm, "OverflowError", "cannot convert float infinity or NaN to timedelta");
        return CVM_UNBOUND;
    }
    double whole_days = dt_floor_d(total_days);
    double rem_secs = (total_days - whole_days) * 86400.0 + vals[5] * 3600.0 + vals[4] * 60.0 + vals[1];
    if (!isfinite(rem_secs)) {
        cvm_set_exception(vm, "OverflowError", "cannot convert float infinity or NaN to timedelta");
        return CVM_UNBOUND;
    }
    double whole_secs = dt_floor_d(rem_secs);
    double total_us = (rem_secs - whole_secs) * 1000000.0 + vals[3] * 1000.0 + vals[2];
    if (!isfinite(total_us)) {
        cvm_set_exception(vm, "OverflowError", "cannot convert float infinity or NaN to timedelta");
        return CVM_UNBOUND;
    }
    int64_t us = dt_round_even_i64(total_us);
    int64_t s = (int64_t)whole_secs;
    int64_t d = (int64_t)whole_days;
    return dt_timedelta_make(vm, (CvmType *)cvm_as_obj(cls), d, s, us);
}

static CvmValue dt_td_days(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc;
    int64_t d, s, us; dt_td_unpack(args[0], &d, &s, &us);
    return cvm_from_smi(d);
}
static CvmValue dt_td_seconds(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc;
    int64_t d, s, us; dt_td_unpack(args[0], &d, &s, &us);
    return cvm_from_smi(s);
}
static CvmValue dt_td_microseconds(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc;
    int64_t d, s, us; dt_td_unpack(args[0], &d, &s, &us);
    return cvm_from_smi(us);
}
static CvmValue dt_td_total_seconds(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int64_t d, s, us; dt_td_unpack(args[0], &d, &s, &us);
    double total = ((double)d * 86400.0 + (double)s) + ((double)us / 1e6);
    return cvm_float_new(vm, total);
}

static int dt_td_cmp_raw(CvmValue a, CvmValue b) {
    int64_t d1, s1, u1, d2, s2, u2;
    dt_td_unpack(a, &d1, &s1, &u1);
    dt_td_unpack(b, &d2, &s2, &u2);
    if (d1 != d2) return (d1 < d2) ? -1 : 1;
    if (s1 != s2) return (s1 < s2) ? -1 : 1;
    if (u1 != u2) return (u1 < u2) ? -1 : 1;
    return 0;
}

static CvmValue dt_td_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_timedelta)) return CVM_NOT_IMPL;
    return cvm_from_bool(dt_td_cmp_raw(args[0], args[1]) == 0);
}
static CvmValue dt_td_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_timedelta)) return CVM_NOT_IMPL;
    return cvm_from_bool(dt_td_cmp_raw(args[0], args[1]) != 0);
}
static CvmValue dt_td_lt(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_timedelta)) return CVM_NOT_IMPL;
    return cvm_from_bool(dt_td_cmp_raw(args[0], args[1]) < 0);
}
static CvmValue dt_td_le(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_timedelta)) return CVM_NOT_IMPL;
    return cvm_from_bool(dt_td_cmp_raw(args[0], args[1]) <= 0);
}
static CvmValue dt_td_gt(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_timedelta)) return CVM_NOT_IMPL;
    return cvm_from_bool(dt_td_cmp_raw(args[0], args[1]) > 0);
}
static CvmValue dt_td_ge(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_timedelta)) return CVM_NOT_IMPL;
    return cvm_from_bool(dt_td_cmp_raw(args[0], args[1]) >= 0);
}

static CvmValue dt_td_add(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_timedelta)) return CVM_NOT_IMPL;
    int64_t d1, s1, u1, d2, s2, u2;
    dt_td_unpack(args[0], &d1, &s1, &u1);
    dt_td_unpack(args[1], &d2, &s2, &u2);
    return dt_timedelta_make(vm, vm->type_timedelta, d1 + d2, s1 + s2, u1 + u2);
}
static CvmValue dt_td_sub(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_timedelta)) return CVM_NOT_IMPL;
    int64_t d1, s1, u1, d2, s2, u2;
    dt_td_unpack(args[0], &d1, &s1, &u1);
    dt_td_unpack(args[1], &d2, &s2, &u2);
    return dt_timedelta_make(vm, vm->type_timedelta, d1 - d2, s1 - s2, u1 - u2);
}
static CvmValue dt_td_neg(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int64_t d, s, u; dt_td_unpack(args[0], &d, &s, &u);
    return dt_timedelta_make(vm, vm->type_timedelta, -d, -s, -u);
}
static CvmValue dt_td_pos(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int64_t d, s, u; dt_td_unpack(args[0], &d, &s, &u);
    return dt_timedelta_make(vm, vm->type_timedelta, d, s, u);
}
static CvmValue dt_td_abs(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int64_t d, s, u; dt_td_unpack(args[0], &d, &s, &u);
    if (d < 0) return dt_timedelta_make(vm, vm->type_timedelta, -d, -s, -u);
    return dt_timedelta_make(vm, vm->type_timedelta, d, s, u);
}
static CvmValue dt_td_mul(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) return CVM_NOT_IMPL;
    int64_t d, s, u; dt_td_unpack(args[0], &d, &s, &u);
    int64_t k = 0;
    if (cvm_val_as_i64(args[1], &k)) {
        return dt_timedelta_make(vm, vm->type_timedelta, d * k, s * k, u * k);
    }
    if (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_FLOAT) {
        double f = ((CvmFloat *)cvm_as_obj(args[1]))->val;
        double us = (double)dt_td_total_us(args[0]) * f;
        return dt_timedelta_make(vm, vm->type_timedelta, 0, 0, dt_round_even_i64(us));
    }
    return CVM_NOT_IMPL;
}
static CvmValue dt_td_truediv(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) return CVM_NOT_IMPL;
    int64_t u1 = dt_td_total_us(args[0]);
    if (dt_is_inst_of(args[1], vm->type_timedelta)) {
        int64_t u2 = dt_td_total_us(args[1]);
        if (u2 == 0) {
            cvm_set_exception(vm, "ZeroDivisionError", "division by zero");
            return CVM_UNBOUND;
        }
        return cvm_float_new(vm, (double)u1 / (double)u2);
    }
    double f = 0.0;
    if (cvm_is_smi(args[1]) || (cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_FLOAT)) {
        dt_val_to_double(vm, args[1], &f);
        if (f == 0.0) {
            cvm_set_exception(vm, "ZeroDivisionError", "division by zero");
            return CVM_UNBOUND;
        }
        return dt_timedelta_make(vm, vm->type_timedelta, 0, 0, dt_round_even_i64((double)u1 / f));
    }
    return CVM_NOT_IMPL;
}
static CvmValue dt_td_floordiv(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) return CVM_NOT_IMPL;
    int64_t u1 = dt_td_total_us(args[0]);
    if (dt_is_inst_of(args[1], vm->type_timedelta)) {
        int64_t u2 = dt_td_total_us(args[1]);
        if (u2 == 0) {
            cvm_set_exception(vm, "ZeroDivisionError", "integer division or modulo by zero");
            return CVM_UNBOUND;
        }
        return cvm_int_from_i64(vm, dt_floor_div(u1, u2));
    }
    int64_t k = 0;
    if (cvm_val_as_i64(args[1], &k)) {
        if (k == 0) {
            cvm_set_exception(vm, "ZeroDivisionError", "integer division or modulo by zero");
            return CVM_UNBOUND;
        }
        return dt_timedelta_make(vm, vm->type_timedelta, 0, 0, dt_floor_div(u1, k));
    }
    return CVM_NOT_IMPL;
}
static CvmValue dt_td_mod(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_timedelta)) return CVM_NOT_IMPL;
    int64_t u1 = dt_td_total_us(args[0]);
    int64_t u2 = dt_td_total_us(args[1]);
    if (u2 == 0) {
        cvm_set_exception(vm, "ZeroDivisionError", "integer division or modulo by zero");
        return CVM_UNBOUND;
    }
    return dt_timedelta_make(vm, vm->type_timedelta, 0, 0, dt_floor_mod(u1, u2));
}
static CvmValue dt_td_divmod(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_timedelta)) return CVM_NOT_IMPL;
    int64_t u1 = dt_td_total_us(args[0]);
    int64_t u2 = dt_td_total_us(args[1]);
    if (u2 == 0) {
        cvm_set_exception(vm, "ZeroDivisionError", "integer division or modulo by zero");
        return CVM_UNBOUND;
    }
    CvmTuple *t = cvm_tuple_new(vm, 2);
    t->items[0] = cvm_int_from_i64(vm, dt_floor_div(u1, u2));
    t->items[1] = dt_timedelta_make(vm, vm->type_timedelta, 0, 0, dt_floor_mod(u1, u2));
    return cvm_from_obj(t);
}
static CvmValue dt_td_bool(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc;
    int64_t d, s, u; dt_td_unpack(args[0], &d, &s, &u);
    return cvm_from_bool(d != 0 || s != 0 || u != 0);
}
static CvmValue dt_td_hash(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(args[0]);
    return cvm_int_from_i64(vm, (int64_t)cvm_val_hash(inst->base_val));
}
static CvmValue dt_td_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int64_t d, s, u; dt_td_unpack(args[0], &d, &s, &u);
    char nbuf[160];
    const char *tname = dt_repr_type_name(args[0], vm->type_timedelta, "datetime.timedelta", nbuf, sizeof(nbuf));
    char buf[256];
    int pos = snprintf(buf, sizeof(buf), "%s(", tname);
    bool any = false;
    if (d != 0) { pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, "days=%lld", (long long)d); any = true; }
    if (s != 0) { pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, "%sseconds=%lld", any ? ", " : "", (long long)s); any = true; }
    if (u != 0) { pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, "%smicroseconds=%lld", any ? ", " : "", (long long)u); any = true; }
    if (!any) pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, "0");
    snprintf(buf + pos, sizeof(buf) - (size_t)pos, ")");
    return cvm_string_new(vm, buf, (uint32_t)strlen(buf));
}
static CvmValue dt_td_str(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int64_t d, s, u; dt_td_unpack(args[0], &d, &s, &u);
    int64_t hh = s / 3600;
    int64_t mm = (s % 3600) / 60;
    int64_t ss = s % 60;
    char buf[128];
    int pos = 0;
    if (d != 0) {
        pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, "%lld day%s, ",
                        (long long)d, (d == 1 || d == -1) ? "" : "s");
    }
    pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, "%lld:%02lld:%02lld",
                    (long long)hh, (long long)mm, (long long)ss);
    if (u != 0) {
        snprintf(buf + pos, sizeof(buf) - (size_t)pos, ".%06lld", (long long)u);
    }
    return cvm_string_new(vm, buf, (uint32_t)strlen(buf));
}

/* ---------------- tzinfo & timezone ---------------- */

static CvmValue dt_tzinfo_notimpl(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    cvm_set_exception(vm, "NotImplementedError", "tzinfo subclass must override");
    return CVM_UNBOUND;
}

static CvmValue dt_timezone_make(CvmVM *vm, CvmType *tp, CvmValue offset_td, CvmValue name_val) {
    int64_t us = dt_td_total_us(offset_td);
    const int64_t MAX_OFF = 86400LL * 1000000LL;
    if (us <= -MAX_OFF || us >= MAX_OFF) {
        cvm_set_exception(vm, "ValueError",
                          "offset must be a timedelta strictly between -timedelta(hours=24) and timedelta(hours=24)");
        return CVM_UNBOUND;
    }
    CvmInstance *inst = cvm_instance_new(vm, tp);
    CvmTuple *t = cvm_tuple_new(vm, 2);
    cvm_incref(offset_td);
    cvm_incref(name_val);
    t->items[0] = offset_td;
    t->items[1] = name_val;
    inst->base_val = cvm_from_obj(t);
    return cvm_from_obj(inst);
}

static CvmValue dt_timezone_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    CvmValue offset = CVM_UNBOUND;
    CvmValue name = CVM_NONE;
    if (argc >= 1) offset = args[0];
    if (argc >= 2) name = args[1];
    if (kw != NULL && kw->count > 0) {
        CvmValue v = CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "offset", &v)) offset = v;
        if (dt_kw_get(vm, kw, "name", &v)) name = v;
    }
    if (offset == CVM_UNBOUND || !dt_is_inst_of(offset, vm->type_timedelta)) {
        cvm_set_exception(vm, "TypeError", "timezone() argument 'offset' must be datetime.timedelta");
        return CVM_UNBOUND;
    }
    if (name != CVM_NONE) {
        char tmp[8]; const char *p = NULL; uint32_t l = 0;
        if (!cvm_str_view(name, tmp, &p, &l)) {
            cvm_set_exception(vm, "TypeError", "timezone() argument 'name' must be str");
            return CVM_UNBOUND;
        }
    }
    return dt_timezone_make(vm, (CvmType *)cvm_as_obj(cls), offset, name);
}

static CvmValue dt_tz_utcoffset(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc;
    const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(args[0]);
    const CvmTuple *t = (const CvmTuple *)cvm_as_obj(inst->base_val);
    cvm_incref(t->items[0]);
    return t->items[0];
}

static CvmValue dt_tz_dst(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)args; (void)argc; (void)kw;
    return CVM_NONE;
}

static CvmValue dt_tz_format_offset(CvmVM *vm, int64_t total_us, bool with_utc) {
    if (total_us == 0) {
        return with_utc ? cvm_string_new_ascii(vm, "UTC", 3)
                        : cvm_string_new_ascii(vm, "+00:00", 6);
    }
    char sign = '+';
    if (total_us < 0) { sign = '-'; total_us = -total_us; }
    int64_t total_s = total_us / 1000000LL;
    int64_t us = total_us % 1000000LL;
    int64_t hh = total_s / 3600;
    int64_t mm = (total_s % 3600) / 60;
    int64_t ss = total_s % 60;
    char buf[48];
    const char *prefix = with_utc ? "UTC" : "";
    if (us != 0) {
        snprintf(buf, sizeof(buf), "%s%c%02lld:%02lld:%02lld.%06lld",
                 prefix, sign, (long long)hh, (long long)mm, (long long)ss, (long long)us);
    } else if (ss != 0) {
        snprintf(buf, sizeof(buf), "%s%c%02lld:%02lld:%02lld",
                 prefix, sign, (long long)hh, (long long)mm, (long long)ss);
    } else {
        snprintf(buf, sizeof(buf), "%s%c%02lld:%02lld",
                 prefix, sign, (long long)hh, (long long)mm);
    }
    return cvm_string_new(vm, buf, (uint32_t)strlen(buf));
}

static CvmValue dt_tz_tzname(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(args[0]);
    const CvmTuple *t = (const CvmTuple *)cvm_as_obj(inst->base_val);
    if (t->items[1] != CVM_NONE) {
        cvm_incref(t->items[1]);
        return t->items[1];
    }
    return dt_tz_format_offset(vm, dt_td_total_us(t->items[0]), true);
}

static CvmValue dt_tz_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_timezone)) return CVM_NOT_IMPL;
    const CvmTuple *t1 = (const CvmTuple *)cvm_as_obj(((const CvmInstance *)cvm_as_obj(args[0]))->base_val);
    const CvmTuple *t2 = (const CvmTuple *)cvm_as_obj(((const CvmInstance *)cvm_as_obj(args[1]))->base_val);
    return cvm_from_bool(dt_td_cmp_raw(t1->items[0], t2->items[0]) == 0);
}
static CvmValue dt_tz_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_timezone)) return CVM_NOT_IMPL;
    const CvmTuple *t1 = (const CvmTuple *)cvm_as_obj(((const CvmInstance *)cvm_as_obj(args[0]))->base_val);
    const CvmTuple *t2 = (const CvmTuple *)cvm_as_obj(((const CvmInstance *)cvm_as_obj(args[1]))->base_val);
    return cvm_from_bool(dt_td_cmp_raw(t1->items[0], t2->items[0]) != 0);
}
static CvmValue dt_tz_hash(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    const CvmTuple *t = (const CvmTuple *)cvm_as_obj(((const CvmInstance *)cvm_as_obj(args[0]))->base_val);
    return cvm_int_from_i64(vm, (int64_t)cvm_val_hash(((const CvmInstance *)cvm_as_obj(t->items[0]))->base_val));
}
static CvmValue dt_tz_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    const CvmTuple *t = (const CvmTuple *)cvm_as_obj(((const CvmInstance *)cvm_as_obj(args[0]))->base_val);
    if (dt_td_total_us(t->items[0]) == 0 && t->items[1] == CVM_NONE) {
        return cvm_string_new_ascii(vm, "datetime.timezone.utc", 21);
    }
    CvmValue td_r = dt_td_repr(vm, &t->items[0], 1, NULL);
    char tr[8]; const char *pr = NULL; uint32_t lr = 0;
    cvm_str_view(td_r, tr, &pr, &lr);
    char buf[192];
    if (t->items[1] == CVM_NONE) {
        snprintf(buf, sizeof(buf), "datetime.timezone(%.*s)", (int)lr, pr);
    } else {
        char tn[8]; const char *pn = NULL; uint32_t ln = 0;
        cvm_str_view(t->items[1], tn, &pn, &ln);
        snprintf(buf, sizeof(buf), "datetime.timezone(%.*s, '%.*s')", (int)lr, pr, (int)ln, pn);
    }
    cvm_decref(vm, td_r);
    return cvm_string_new(vm, buf, (uint32_t)strlen(buf));
}
static CvmValue dt_tz_str(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return dt_tz_tzname(vm, args, argc, kw);
}

/* Get UTC offset in microseconds for a tzinfo object. Returns true if aware (offset != None). */
static bool dt_get_utcoffset_us(CvmVM *vm, CvmValue tz, CvmValue dt_obj, int64_t *out_us, bool *out_err) {
    *out_err = false;
    if (tz == CVM_NONE || tz == CVM_UNBOUND) return false;
    /* Fast path for native timezone */
    if (dt_is_inst_of(tz, vm->type_timezone)) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(((const CvmInstance *)cvm_as_obj(tz))->base_val);
        *out_us = dt_td_total_us(t->items[0]);
        return true;
    }
    CvmValue k = cvm_string_new_ascii(vm, "utcoffset", 9);
    CvmValue fn = cvm_getattr(vm, tz, k);
    cvm_decref(vm, k);
    if (fn == CVM_UNBOUND) { *out_err = true; return false; }
    CvmValue cargs[1] = { dt_obj };
    CvmValue res = cvm_call_value(vm, fn, cargs, 1, NULL);
    cvm_decref(vm, fn);
    if (res == CVM_UNBOUND) { *out_err = true; return false; }
    if (res == CVM_NONE) { cvm_decref(vm, res); return false; }
    if (!dt_is_inst_of(res, vm->type_timedelta)) {
        cvm_decref(vm, res);
        cvm_set_exception(vm, "TypeError", "tzinfo.utcoffset() must return None or timedelta");
        *out_err = true;
        return false;
    }
    *out_us = dt_td_total_us(res);
    cvm_decref(vm, res);
    return true;
}

/* ---------------- ISO 8601 parsing helpers ---------------- */

static inline bool dt_parse_digits(const char *s, uint32_t len, uint32_t pos, uint32_t count, int *out) {
    if (pos + count > len) return false;
    int v = 0;
    for (uint32_t i = 0; i < count; i++) {
        unsigned char ch = (unsigned char)s[pos + i];
        if (ch < '0' || ch > '9') return false;
        v = v * 10 + (int)(ch - '0');
    }
    *out = v;
    return true;
}

static bool dt_parse_iso_date(const char *s, uint32_t len, uint32_t *pos_io, int *oy, int *om, int *od) {
    uint32_t p = *pos_io;
    int y = 0, m = 0, d = 0;
    if (!dt_parse_digits(s, len, p, 4, &y)) return false;
    p += 4;
    if (p < len && s[p] == '-') {
        p++;
        if (p < len && (s[p] == 'W' || s[p] == 'w')) {
            /* YYYY-Www[-D] */
            p++;
            int week = 0, dow = 1;
            if (!dt_parse_digits(s, len, p, 2, &week)) return false;
            p += 2;
            if (p < len && s[p] == '-') {
                p++;
                if (!dt_parse_digits(s, len, p, 1, &dow)) return false;
                p += 1;
            }
            if (week < 1 || week > 53 || dow < 1 || dow > 7) return false;
            int64_t jan4 = dt_ymd_to_ord(y, 1, 4);
            int64_t week1_mon = jan4 - ((jan4 - 1) % 7);
            int64_t ord = week1_mon + (int64_t)(week - 1) * 7 + (dow - 1);
            dt_ord_to_ymd(ord, &y, &m, &d);
            *oy = y; *om = m; *od = d; *pos_io = p;
            return true;
        }
        if (!dt_parse_digits(s, len, p, 2, &m)) return false;
        p += 2;
        if (p >= len || s[p] != '-') return false;
        p++;
        if (!dt_parse_digits(s, len, p, 2, &d)) return false;
        p += 2;
    } else if (p < len && (s[p] == 'W' || s[p] == 'w')) {
        /* YYYYWww[D] */
        p++;
        int week = 0, dow = 1;
        if (!dt_parse_digits(s, len, p, 2, &week)) return false;
        p += 2;
        if (p < len && s[p] >= '1' && s[p] <= '7') {
            dow = s[p] - '0';
            p++;
        }
        if (week < 1 || week > 53 || dow < 1 || dow > 7) return false;
        int64_t jan4 = dt_ymd_to_ord(y, 1, 4);
        int64_t week1_mon = jan4 - ((jan4 - 1) % 7);
        int64_t ord = week1_mon + (int64_t)(week - 1) * 7 + (dow - 1);
        dt_ord_to_ymd(ord, &y, &m, &d);
        *oy = y; *om = m; *od = d; *pos_io = p;
        return true;
    } else {
        /* YYYYMMDD */
        if (!dt_parse_digits(s, len, p, 2, &m)) return false;
        p += 2;
        if (!dt_parse_digits(s, len, p, 2, &d)) return false;
        p += 2;
    }
    *oy = y; *om = m; *od = d; *pos_io = p;
    return true;
}

static bool dt_parse_iso_time(CvmVM *vm, const char *s, uint32_t len, uint32_t pos,
                              int *oh, int *omi, int *os, int *ous, CvmValue *otz) {
    int h = 0, mi = 0, sec = 0, us = 0;
    *otz = CVM_NONE;
    if (!dt_parse_digits(s, len, pos, 2, &h)) return false;
    pos += 2;
    bool has_colon = false;
    if (pos < len && s[pos] == ':') {
        has_colon = true;
        pos++;
        if (!dt_parse_digits(s, len, pos, 2, &mi)) return false;
        pos += 2;
        if (pos < len && s[pos] == ':') {
            pos++;
            if (!dt_parse_digits(s, len, pos, 2, &sec)) return false;
            pos += 2;
        }
    } else if (pos < len && s[pos] >= '0' && s[pos] <= '9') {
        if (!dt_parse_digits(s, len, pos, 2, &mi)) return false;
        pos += 2;
        if (pos < len && s[pos] >= '0' && s[pos] <= '9') {
            if (!dt_parse_digits(s, len, pos, 2, &sec)) return false;
            pos += 2;
        }
    }
    (void)has_colon;

    /* Fractional seconds (.ffffff or ,ffffff) */
    if (pos < len && (s[pos] == '.' || s[pos] == ',')) {
        pos++;
        uint32_t fstart = pos;
        int mult = 100000;
        while (pos < len && s[pos] >= '0' && s[pos] <= '9') {
            if (mult > 0) {
                us += (s[pos] - '0') * mult;
                mult /= 10;
            }
            pos++;
        }
        if (pos == fstart) return false;
    }

    /* Optional timezone suffix: Z / z / ±HH[:MM[:SS[.ffffff]]] */
    if (pos < len) {
        if (s[pos] == 'Z' || s[pos] == 'z') {
            pos++;
            if (pos != len) return false;
            CvmValue td0 = dt_timedelta_make(vm, vm->type_timedelta, 0, 0, 0);
            *otz = dt_timezone_make(vm, vm->type_timezone, td0, CVM_NONE);
            cvm_decref(vm, td0);
            if (*otz == CVM_UNBOUND) return false;
        } else if (s[pos] == '+' || s[pos] == '-') {
            int sign = (s[pos] == '-') ? -1 : 1;
            pos++;
            int tzh = 0, tzm = 0, tzs = 0, tzu = 0;
            if (!dt_parse_digits(s, len, pos, 2, &tzh)) return false;
            pos += 2;
            if (pos < len && s[pos] == ':') {
                pos++;
                if (!dt_parse_digits(s, len, pos, 2, &tzm)) return false;
                pos += 2;
                if (pos < len && s[pos] == ':') {
                    pos++;
                    if (!dt_parse_digits(s, len, pos, 2, &tzs)) return false;
                    pos += 2;
                    if (pos < len && (s[pos] == '.' || s[pos] == ',')) {
                        pos++;
                        uint32_t fstart = pos;
                        int mult = 100000;
                        while (pos < len && s[pos] >= '0' && s[pos] <= '9') {
                            if (mult > 0) { tzu += (s[pos] - '0') * mult; mult /= 10; }
                            pos++;
                        }
                        if (pos == fstart) return false;
                    }
                }
            } else if (pos < len && s[pos] >= '0' && s[pos] <= '9') {
                if (!dt_parse_digits(s, len, pos, 2, &tzm)) return false;
                pos += 2;
                if (pos < len && s[pos] >= '0' && s[pos] <= '9') {
                    if (!dt_parse_digits(s, len, pos, 2, &tzs)) return false;
                    pos += 2;
                    if (pos < len && (s[pos] == '.' || s[pos] == ',')) {
                        pos++;
                        uint32_t fstart = pos;
                        int mult = 100000;
                        while (pos < len && s[pos] >= '0' && s[pos] <= '9') {
                            if (mult > 0) { tzu += (s[pos] - '0') * mult; mult /= 10; }
                            pos++;
                        }
                        if (pos == fstart) return false;
                    }
                }
            }
            if (pos != len) return false;
            if (tzh > 23 || tzm > 59 || tzs > 59) return false;
            int64_t off_s = (int64_t)sign * ((int64_t)tzh * 3600 + (int64_t)tzm * 60 + tzs);
            int64_t off_u = (int64_t)sign * tzu;
            CvmValue td = dt_timedelta_make(vm, vm->type_timedelta, 0, off_s, off_u);
            if (td == CVM_UNBOUND) return false;
            *otz = dt_timezone_make(vm, vm->type_timezone, td, CVM_NONE);
            cvm_decref(vm, td);
            if (*otz == CVM_UNBOUND) return false;
        } else {
            return false;
        }
    }

    *oh = h; *omi = mi; *os = sec; *ous = us;
    return true;
}

static void dt_raise_invalid_iso(CvmVM *vm, const char *s, uint32_t len) {
    char buf[256];
    snprintf(buf, sizeof(buf), "Invalid isoformat string: '%.*s'", (int)(len < 180 ? len : 180), s);
    cvm_set_exception(vm, "ValueError", buf);
}

/* ---------------- date ---------------- */

static CvmValue dt_date_make(CvmVM *vm, CvmType *tp, int y, int m, int d) {
    if (!dt_check_date(vm, y, m, d)) return CVM_UNBOUND;
    CvmInstance *inst = cvm_instance_new(vm, tp);
    CvmTuple *t = cvm_tuple_new(vm, 3);
    t->items[0] = cvm_from_smi(y);
    t->items[1] = cvm_from_smi(m);
    t->items[2] = cvm_from_smi(d);
    cvm_tuple_finalize_gc(vm, t);
    inst->base_val = cvm_from_obj(t);
    return cvm_from_obj(inst);
}

static inline void dt_date_unpack(CvmValue v, int *y, int *m, int *d) {
    const CvmTuple *t = NULL;
    if (!dt_base_tuple(v, 3, &t) && !dt_base_tuple(v, 9, &t)) {
        *y = 1; *m = 1; *d = 1; return;
    }
    *y = (int)cvm_as_smi(t->items[0]);
    *m = (int)cvm_as_smi(t->items[1]);
    *d = (int)cvm_as_smi(t->items[2]);
}

static CvmValue dt_date_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc >= 1 && (kw == NULL || kw->count == 0)) {
        const uint8_t *p = NULL;
        uint32_t n = 0;
        if (cvm_bytes_view(args[0], &p, &n) && n == 4) {
            int y = ((int)p[0] << 8) | (int)p[1];
            return dt_date_make(vm, (CvmType *)cvm_as_obj(cls), y, p[2], p[3]);
        }
    }
    CvmValue vy = CVM_UNBOUND, vm_v = CVM_UNBOUND, vd = CVM_UNBOUND;
    if (argc >= 1) vy = args[0];
    if (argc >= 2) vm_v = args[1];
    if (argc >= 3) vd = args[2];
    if (kw != NULL && kw->count > 0) {
        CvmValue kv = CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "year", &kv)) vy = kv;
        if (dt_kw_get(vm, kw, "month", &kv)) vm_v = kv;
        if (dt_kw_get(vm, kw, "day", &kv)) vd = kv;
    }
    if (vy == CVM_UNBOUND || vm_v == CVM_UNBOUND || vd == CVM_UNBOUND) {
        cvm_set_exception(vm, "TypeError", "date() requires year, month, and day");
        return CVM_UNBOUND;
    }
    int y = 0, m = 0, d = 0;
    if (!dt_val_to_int(vm, vy, &y, "year") ||
        !dt_val_to_int(vm, vm_v, &m, "month") ||
        !dt_val_to_int(vm, vd, &d, "day")) return CVM_UNBOUND;
    return dt_date_make(vm, (CvmType *)cvm_as_obj(cls), y, m, d);
}

static CvmValue dt_date_year(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc;
    int y, m, d; dt_date_unpack(args[0], &y, &m, &d); return cvm_from_smi(y);
}
static CvmValue dt_date_month(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc;
    int y, m, d; dt_date_unpack(args[0], &y, &m, &d); return cvm_from_smi(m);
}
static CvmValue dt_date_day(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc;
    int y, m, d; dt_date_unpack(args[0], &y, &m, &d); return cvm_from_smi(d);
}
static CvmValue dt_date_toordinal(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc;
    int y, m, d; dt_date_unpack(args[0], &y, &m, &d);
    return cvm_from_smi(dt_ymd_to_ord(y, m, d));
}
static void dt_dt_unpack(CvmValue v, int *y, int *m, int *d,
                         int *h, int *mi, int *s, int *us, CvmValue *tz, int *fold);

/* --- strftime (shared by date/time/datetime) --- */

typedef struct DtFields {
    int y, mo, d, h, mi, s, us;
    CvmValue tz;
} DtFields;

static void dt_appendf(char **buf, size_t *len, size_t *cap, const char *s, size_t n) {
    if (*len + n + 1 > *cap) {
        size_t ncap = *cap ? *cap : 64;
        while (*len + n + 1 > ncap) ncap *= 2;
        char *nb = (char *)realloc(*buf, ncap);
        if (!nb) abort();
        *buf = nb;
        *cap = ncap;
    }
    memcpy(*buf + *len, s, n);
    *len += n;
    (*buf)[*len] = '\0';
}

static void dt_appends(char **buf, size_t *len, size_t *cap, const char *s) {
    dt_appendf(buf, len, cap, s, strlen(s));
}

/* Format tz offset string (+HHMM[SS[.ffffff]) into buf; "" when naive. */
static void dt_format_offset(CvmVM *vm, CvmValue self, CvmValue tz, char sep, char *buf, size_t bufsz) {
    buf[0] = '\0';
    if (tz == CVM_NONE || tz == CVM_UNBOUND || !cvm_is_obj(tz)) return;
    CvmValue k = cvm_string_new(vm, "utcoffset", 9);
    CvmValue fn = cvm_getattr(vm, tz, k);
    cvm_decref(vm, k);
    if (fn == CVM_UNBOUND) { cvm_clear_exception(vm); return; }
    CvmValue r = cvm_call_value(vm, fn, &self, 1, NULL);
    cvm_decref(vm, fn);
    if (r == CVM_UNBOUND || r == CVM_NONE) {
        if (r != CVM_UNBOUND) cvm_decref(vm, r);
        return;
    }
    /* timedelta base tuple: (days, seconds, microseconds) normalized */
    const CvmTuple *t = NULL;
    if (!dt_base_tuple(r, 3, &t)) {
        cvm_decref(vm, r);
        return;
    }
    int64_t days = (int64_t)cvm_as_smi(t->items[0]);
    int64_t secs = (int64_t)cvm_as_smi(t->items[1]);
    int64_t usecs = (int64_t)cvm_as_smi(t->items[2]);
    int64_t total_us = (days * 86400 + secs) * 1000000 + usecs;
    char sign = '+';
    if (total_us < 0) { sign = '-'; total_us = -total_us; }
    int64_t total_s = total_us / 1000000;
    int64_t rem_us = total_us % 1000000;
    int hh = (int)(total_s / 3600);
    int mm = (int)((total_s % 3600) / 60);
    int ss = (int)(total_s % 60);
    if (ss || rem_us) {
        if (rem_us) {
            if (sep) snprintf(buf, bufsz, "%c%02d%c%02d%c%02d.%06lld", sign, hh, sep, mm, sep, ss, (long long)rem_us);
            else snprintf(buf, bufsz, "%c%02d%02d%02d.%06lld", sign, hh, mm, ss, (long long)rem_us);
        } else {
            if (sep) snprintf(buf, bufsz, "%c%02d%c%02d%c%02d", sign, hh, sep, mm, sep, ss);
            else snprintf(buf, bufsz, "%c%02d%02d%02d", sign, hh, mm, ss);
        }
    } else {
        if (sep) snprintf(buf, bufsz, "%c%02d%c%02d", sign, hh, sep, mm);
        else snprintf(buf, bufsz, "%c%02d%02d", sign, hh, mm);
    }
    cvm_decref(vm, r);
}

static void dt_format_tzname(CvmVM *vm, CvmValue self, CvmValue tz, char *buf, size_t bufsz) {
    buf[0] = '\0';
    if (tz == CVM_NONE || tz == CVM_UNBOUND || !cvm_is_obj(tz)) return;
    CvmValue k = cvm_string_new(vm, "tzname", 6);
    CvmValue fn = cvm_getattr(vm, tz, k);
    cvm_decref(vm, k);
    if (fn == CVM_UNBOUND) { cvm_clear_exception(vm); return; }
    CvmValue r = cvm_call_value(vm, fn, &self, 1, NULL);
    cvm_decref(vm, fn);
    if (r == CVM_UNBOUND || r == CVM_NONE) {
        if (r != CVM_UNBOUND) cvm_decref(vm, r);
        return;
    }
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (cvm_str_view(r, tmp, &p, &l)) {
        if (l >= bufsz) l = (uint32_t)bufsz - 1;
        memcpy(buf, p, l);
        buf[l] = '\0';
    }
    cvm_decref(vm, r);
}

static void dt_append_escaped(char **buf, size_t *len, size_t *cap, const char *s) {
    while (*s) {
        if (*s == '%') dt_appendf(buf, len, cap, "%%", 2);
        else dt_appendf(buf, len, cap, s, 1);
        s++;
    }
}

static CvmValue dt_strftime_impl(CvmVM *vm, CvmValue self, const DtFields *f, const char *fmt) {
    int64_t ord = dt_ymd_to_ord(f->y, f->mo, f->d);
    int wday_mon0 = (int)((ord + 6) % 7);
    int wday_sun0 = (wday_mon0 + 1) % 7;
    int64_t yday0 = ord - dt_ymd_to_ord(f->y, 1, 1);
    CvmValue tz_arg = dt_is_inst_of(self, vm->type_time) ? CVM_NONE : self;

    char *ffmt = NULL;
    size_t flen = 0, fcap = 0;
    const char *p = fmt;
    while (*p) {
        if (*p != '%') {
            dt_appendf(&ffmt, &flen, &fcap, p, 1);
            p++;
            continue;
        }
        if (p[1] == '\0') {
            dt_appendf(&ffmt, &flen, &fcap, "%", 1);
            break;
        }
        char c = p[1];
        if (c == 'f') {
            char nb[16];
            snprintf(nb, sizeof(nb), "%06d", f->us);
            dt_appends(&ffmt, &flen, &fcap, nb);
            p += 2;
        } else if (c == 'Y') {
            char nb[16];
            snprintf(nb, sizeof(nb), "%04d", f->y);
            dt_appends(&ffmt, &flen, &fcap, nb);
            p += 2;
        } else if (c == 'C') {
            char nb[16];
            snprintf(nb, sizeof(nb), "%02d", f->y / 100);
            dt_appends(&ffmt, &flen, &fcap, nb);
            p += 2;
        } else if (c == 'F') {
            char nb[32];
            snprintf(nb, sizeof(nb), "%04d-%02d-%02d", f->y, f->mo, f->d);
            dt_appends(&ffmt, &flen, &fcap, nb);
            p += 2;
        } else if (c == 'G') {
            int64_t thu = ord - wday_mon0 + 3;
            int iy = f->y, im = 0, id = 0;
            if (thu >= 1) {
                dt_ord_to_ymd(thu, &iy, &im, &id);
            } else {
                iy = 0;
            }
            (void)im; (void)id;
            char nb[16];
            snprintf(nb, sizeof(nb), "%04d", iy);
            dt_appends(&ffmt, &flen, &fcap, nb);
            p += 2;
        } else if (c == 'z') {
            char obuf[64];
            dt_format_offset(vm, tz_arg, f->tz, 0, obuf, sizeof(obuf));
            dt_append_escaped(&ffmt, &flen, &fcap, obuf);
            p += 2;
        } else if (c == ':') {
            if (p[2] == 'z') {
                char obuf[64];
                dt_format_offset(vm, tz_arg, f->tz, ':', obuf, sizeof(obuf));
                dt_append_escaped(&ffmt, &flen, &fcap, obuf);
                p += 3;
            } else if (p[2] != '\0') {
                dt_appendf(&ffmt, &flen, &fcap, p, 3);
                p += 3;
            } else {
                dt_appendf(&ffmt, &flen, &fcap, p, 2);
                break;
            }
        } else if (c == 'Z') {
            char zbuf[128];
            dt_format_tzname(vm, tz_arg, f->tz, zbuf, sizeof(zbuf));
            dt_append_escaped(&ffmt, &flen, &fcap, zbuf);
            p += 2;
        } else {
            dt_appendf(&ffmt, &flen, &fcap, p, 2);
            p += 2;
        }
        if (vm->exc_pending) {
            free(ffmt);
            return CVM_UNBOUND;
        }
    }

    struct tm tmv;
    memset(&tmv, 0, sizeof(tmv));
    tmv.tm_year = f->y - 1900;
    tmv.tm_mon = f->mo - 1;
    tmv.tm_mday = f->d;
    tmv.tm_hour = f->h;
    tmv.tm_min = f->mi;
    tmv.tm_sec = f->s;
    tmv.tm_wday = wday_sun0;
    tmv.tm_yday = (int)yday0;
    tmv.tm_isdst = -1;

    if (flen == 0) {
        free(ffmt);
        return cvm_string_new(vm, "", 0);
    }
    size_t outcap = flen * 4 + 256;
    char *out = NULL;
    size_t outlen = 0;
    for (;;) {
        out = (char *)malloc(outcap);
        if (!out) abort();
        outlen = strftime(out, outcap, ffmt ? ffmt : "", &tmv);
        if (outlen > 0) break;
        if (outcap >= 4096 && outcap >= flen * 32 + 256) {
            out[0] = '\0';
            outlen = 0;
            break;
        }
        free(out);
        out = NULL;
        if (outcap >= 1048576) {
            outcap = 1048576;
            out = (char *)malloc(outcap);
            if (!out) abort();
            outlen = strftime(out, outcap, ffmt ? ffmt : "", &tmv);
            if (outlen == 0) out[0] = '\0';
            break;
        }
        outcap *= 2;
    }
    CvmValue res = cvm_string_new(vm, out ? out : "", (uint32_t)outlen);
    free(out);
    free(ffmt);
    return res;
}

static bool dt_strftime_arg(CvmVM *vm, const CvmValue *args, uint32_t argc, char *tmp, const char **out_p, uint32_t *out_l) {
    if (argc != 2) {
        cvm_set_exception(vm, "TypeError", "strftime() takes exactly one argument");
        return false;
    }
    return cvm_str_view(args[1], tmp, &*out_p, &*out_l);
}

static CvmValue dt_date_strftime(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (!dt_strftime_arg(vm, args, argc, tmp, &p, &l)) return CVM_UNBOUND;
    /* format may exceed the tmp inline buffer only via cvm_str_view view:
     * p points into the string data (not tmp) for heap strings; copy to a
     * bounded stack buffer is unsafe for long formats, so format directly
     * from the view by NUL-terminating a heap copy. */
    char *fmt = (char *)malloc((size_t)l + 1);
    if (!fmt) abort();
    memcpy(fmt, p, l);
    fmt[l] = '\0';
    DtFields f;
    dt_date_unpack(args[0], &f.y, &f.mo, &f.d);
    f.h = 0; f.mi = 0; f.s = 0; f.us = 0; f.tz = CVM_NONE;
    CvmValue r = dt_strftime_impl(vm, args[0], &f, fmt);
    free(fmt);
    return r;
}

static CvmValue dt_time_strftime(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (!dt_strftime_arg(vm, args, argc, tmp, &p, &l)) return CVM_UNBOUND;
    char *fmt = (char *)malloc((size_t)l + 1);
    if (!fmt) abort();
    memcpy(fmt, p, l);
    fmt[l] = '\0';
    const CvmTuple *t = NULL;
    DtFields f;
    f.y = 1900; f.mo = 1; f.d = 1;
    f.h = 0; f.mi = 0; f.s = 0; f.us = 0; f.tz = CVM_NONE;
    int fold = 0;
    if (dt_base_tuple(args[0], 6, &t)) {
        f.h = (int)cvm_as_smi(t->items[0]);
        f.mi = (int)cvm_as_smi(t->items[1]);
        f.s = (int)cvm_as_smi(t->items[2]);
        f.us = (int)cvm_as_smi(t->items[3]);
        f.tz = t->items[4];
        fold = (int)cvm_as_smi(t->items[5]);
    }
    (void)fold;
    CvmValue r = dt_strftime_impl(vm, args[0], &f, fmt);
    free(fmt);
    return r;
}

static CvmValue dt_dt_strftime(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (!dt_strftime_arg(vm, args, argc, tmp, &p, &l)) return CVM_UNBOUND;
    char *fmt = (char *)malloc((size_t)l + 1);
    if (!fmt) abort();
    memcpy(fmt, p, l);
    fmt[l] = '\0';
    DtFields f;
    dt_dt_unpack(args[0], &f.y, &f.mo, &f.d, &f.h, &f.mi, &f.s, &f.us, &f.tz, &(int){0});
    CvmValue r = dt_strftime_impl(vm, args[0], &f, fmt);
    free(fmt);
    return r;
}

static CvmValue dt_date_weekday(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc;
    int y, m, d; dt_date_unpack(args[0], &y, &m, &d);
    return cvm_from_smi((dt_ymd_to_ord(y, m, d) + 6) % 7);
}
static CvmValue dt_date_isoweekday(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc;
    int y, m, d; dt_date_unpack(args[0], &y, &m, &d);
    return cvm_from_smi(((dt_ymd_to_ord(y, m, d) + 6) % 7) + 1);
}
__attribute__((noinline))
static CvmValue dt_date_isocalendar(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d; dt_date_unpack(args[0], &y, &m, &d);
    int64_t ord = dt_ymd_to_ord(y, m, d);
    int wday = (int)((ord + 6) % 7); /* Monday=0 */
    int64_t thu = ord - wday + 3;
    int iy, im, id;
    dt_ord_to_ymd(thu, &iy, &im, &id);
    (void)im; (void)id;
    int64_t jan1 = dt_ymd_to_ord(iy, 1, 1);
    int week = (int)((thu - jan1) / 7 + 1);
    CvmTuple *t = cvm_tuple_new(vm, 3);
    t->items[0] = cvm_from_smi(iy);
    t->items[1] = cvm_from_smi(week);
    t->items[2] = cvm_from_smi(wday + 1);
    cvm_tuple_finalize_gc(vm, t);
    return cvm_from_obj(t);
}

static CvmValue dt_date_isoformat(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d; dt_date_unpack(args[0], &y, &m, &d);
    char buf[32];
    snprintf(buf, sizeof(buf), "%04d-%02d-%02d", y, m, d);
    return cvm_string_new_ascii(vm, buf, (uint32_t)strlen(buf));
}
static CvmValue dt_date_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d; dt_date_unpack(args[0], &y, &m, &d);
    char nbuf[160];
    const char *tname = dt_repr_type_name(args[0], vm->type_date, "datetime.date", nbuf, sizeof(nbuf));
    char buf[256];
    snprintf(buf, sizeof(buf), "%s(%d, %d, %d)", tname, y, m, d);
    return cvm_string_new_ascii(vm, buf, (uint32_t)strlen(buf));
}
__attribute__((noinline))
static CvmValue dt_make_struct_time(CvmVM *vm, int y, int mo, int d, int h, int mi, int sec,
                                    int wday, int yday, int isdst) {
    CvmTuple *t = cvm_tuple_new(vm, 9);
    t->items[0] = cvm_from_smi(y);
    t->items[1] = cvm_from_smi(mo);
    t->items[2] = cvm_from_smi(d);
    t->items[3] = cvm_from_smi(h);
    t->items[4] = cvm_from_smi(mi);
    t->items[5] = cvm_from_smi(sec);
    t->items[6] = cvm_from_smi(wday);
    t->items[7] = cvm_from_smi(yday);
    t->items[8] = cvm_from_smi(isdst);
    cvm_tuple_finalize_gc(vm, t);
    CvmValue tupv = cvm_from_obj(t);
    CvmValue nm = cvm_string_new_ascii(vm, "time", 4);
    CvmValue tmod = cvm_import_name_ex(vm, nm, 0, true, NULL);
    cvm_decref(vm, nm);
    if (tmod != CVM_UNBOUND) {
        CvmValue k = cvm_string_new_ascii(vm, "struct_time", 11);
        CvmValue st = cvm_getattr(vm, tmod, k);
        cvm_decref(vm, k);
        cvm_decref(vm, tmod);
        if (st != CVM_UNBOUND) {
            CvmValue res = cvm_call_value(vm, st, &tupv, 1, NULL);
            cvm_decref(vm, st);
            if (res != CVM_UNBOUND) {
                cvm_decref(vm, tupv);
                return res;
            }
            if (vm->exc_pending) cvm_clear_exception(vm);
        } else if (vm->exc_pending) {
            cvm_clear_exception(vm);
        }
    } else if (vm->exc_pending) {
        cvm_clear_exception(vm);
    }
    return tupv;
}

__attribute__((noinline))
static CvmValue dt_date_timetuple(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d; dt_date_unpack(args[0], &y, &m, &d);
    int64_t ord = dt_ymd_to_ord(y, m, d);
    int wday = (int)((ord + 6) % 7);
    int yday = (int)(ord - dt_ymd_to_ord(y, 1, 1) + 1);
    return dt_make_struct_time(vm, y, m, d, 0, 0, 0, wday, yday, -1);
}
__attribute__((noinline))
static CvmValue dt_date_ctime(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d; dt_date_unpack(args[0], &y, &m, &d);
    static const char *const wd[7] = {"Mon","Tue","Wed","Thu","Fri","Sat","Sun"};
    static const char *const mn[13] = {"","Jan","Feb","Mar","Apr","May","Jun","Jul","Aug","Sep","Oct","Nov","Dec"};
    int wday = (int)((dt_ymd_to_ord(y, m, d) + 6) % 7);
    char buf[64];
    snprintf(buf, sizeof(buf), "%s %s %2d 00:00:00 %04d", wd[wday], mn[m], d, y);
    return cvm_string_new_ascii(vm, buf, (uint32_t)strlen(buf));
}

static CvmValue dt_date_fromordinal(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) { cvm_set_exception(vm, "TypeError", "fromordinal() takes exactly 1 argument"); return CVM_UNBOUND; }
    int64_t ord = 0;
    if (!cvm_val_as_i64(args[1], &ord) || ord < 1 || ord > 3652059) {
        cvm_set_exception(vm, "ValueError", "ordinal must be >= 1");
        return CVM_UNBOUND;
    }
    int y, m, d;
    dt_ord_to_ymd(ord, &y, &m, &d);
    return dt_date_make(vm, (CvmType *)cvm_as_obj(args[0]), y, m, d);
}
static CvmValue dt_date_today(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    time_t now = time(NULL);
    struct tm lt;
    localtime_r(&now, &lt);
    return dt_date_make(vm, (CvmType *)cvm_as_obj(args[0]), lt.tm_year + 1900, lt.tm_mon + 1, lt.tm_mday);
}
static CvmValue dt_date_fromisoformat(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) { cvm_set_exception(vm, "TypeError", "fromisoformat() takes exactly 1 argument"); return CVM_UNBOUND; }
    char tmp[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!cvm_str_view(args[1], tmp, &ps, &ls)) {
        cvm_set_exception(vm, "TypeError", "fromisoformat: argument must be str");
        return CVM_UNBOUND;
    }
    uint32_t pos = 0;
    int y = 0, m = 0, d = 0;
    if (!dt_parse_iso_date(ps, ls, &pos, &y, &m, &d) || pos != ls) {
        dt_raise_invalid_iso(vm, ps, ls);
        return CVM_UNBOUND;
    }
    return dt_date_make(vm, (CvmType *)cvm_as_obj(args[0]), y, m, d);
}
static CvmValue dt_date_replace(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    int y, m, d; dt_date_unpack(args[0], &y, &m, &d);
    if (argc >= 2 && !dt_val_to_int(vm, args[1], &y, "year")) return CVM_UNBOUND;
    if (argc >= 3 && !dt_val_to_int(vm, args[2], &m, "month")) return CVM_UNBOUND;
    if (argc >= 4 && !dt_val_to_int(vm, args[3], &d, "day")) return CVM_UNBOUND;
    if (kw != NULL && kw->count > 0) {
        CvmValue kv = CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "year", &kv) && !dt_val_to_int(vm, kv, &y, "year")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "month", &kv) && !dt_val_to_int(vm, kv, &m, "month")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "day", &kv) && !dt_val_to_int(vm, kv, &d, "day")) return CVM_UNBOUND;
    }
    CvmType *tp = ((CvmInstance *)cvm_as_obj(args[0]))->type;
    return dt_date_make(vm, tp, y, m, d);
}
static int dt_date_cmp_raw(CvmValue a, CvmValue b) {
    int y1, m1, d1, y2, m2, d2;
    dt_date_unpack(a, &y1, &m1, &d1);
    dt_date_unpack(b, &y2, &m2, &d2);
    if (y1 != y2) return (y1 < y2) ? -1 : 1;
    if (m1 != m2) return (m1 < m2) ? -1 : 1;
    if (d1 != d2) return (d1 < d2) ? -1 : 1;
    return 0;
}
static CvmValue dt_date_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_date) || dt_is_inst_of(args[1], vm->type_datetime)) return CVM_NOT_IMPL;
    return cvm_from_bool(dt_date_cmp_raw(args[0], args[1]) == 0);
}
static CvmValue dt_date_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_date) || dt_is_inst_of(args[1], vm->type_datetime)) return CVM_NOT_IMPL;
    return cvm_from_bool(dt_date_cmp_raw(args[0], args[1]) != 0);
}
static CvmValue dt_date_lt(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_date) || dt_is_inst_of(args[1], vm->type_datetime)) return CVM_NOT_IMPL;
    return cvm_from_bool(dt_date_cmp_raw(args[0], args[1]) < 0);
}
static CvmValue dt_date_le(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_date) || dt_is_inst_of(args[1], vm->type_datetime)) return CVM_NOT_IMPL;
    return cvm_from_bool(dt_date_cmp_raw(args[0], args[1]) <= 0);
}
static CvmValue dt_date_gt(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_date) || dt_is_inst_of(args[1], vm->type_datetime)) return CVM_NOT_IMPL;
    return cvm_from_bool(dt_date_cmp_raw(args[0], args[1]) > 0);
}
static CvmValue dt_date_ge(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_date) || dt_is_inst_of(args[1], vm->type_datetime)) return CVM_NOT_IMPL;
    return cvm_from_bool(dt_date_cmp_raw(args[0], args[1]) >= 0);
}
static CvmValue dt_date_add(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_timedelta)) return CVM_NOT_IMPL;
    int y, m, d; dt_date_unpack(args[0], &y, &m, &d);
    int64_t td, ts, tu; dt_td_unpack(args[1], &td, &ts, &tu);
    int64_t ord = dt_ymd_to_ord(y, m, d) + td;
    if (ord < 1 || ord > 3652059) {
        cvm_set_exception(vm, "OverflowError", "date value out of range");
        return CVM_UNBOUND;
    }
    dt_ord_to_ymd(ord, &y, &m, &d);
    CvmType *tp = ((CvmInstance *)cvm_as_obj(args[0]))->type;
    return dt_date_make(vm, tp, y, m, d);
}
static CvmValue dt_date_sub(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) return CVM_NOT_IMPL;
    int y, m, d; dt_date_unpack(args[0], &y, &m, &d);
    if (dt_is_inst_of(args[1], vm->type_timedelta)) {
        int64_t td, ts, tu; dt_td_unpack(args[1], &td, &ts, &tu);
        int64_t ord = dt_ymd_to_ord(y, m, d) - td;
        if (ord < 1 || ord > 3652059) {
            cvm_set_exception(vm, "OverflowError", "date value out of range");
            return CVM_UNBOUND;
        }
        dt_ord_to_ymd(ord, &y, &m, &d);
        CvmType *tp = ((CvmInstance *)cvm_as_obj(args[0]))->type;
        return dt_date_make(vm, tp, y, m, d);
    }
    if (dt_is_inst_of(args[1], vm->type_date) && !dt_is_inst_of(args[1], vm->type_datetime)) {
        int y2, m2, d2; dt_date_unpack(args[1], &y2, &m2, &d2);
        return dt_timedelta_make(vm, vm->type_timedelta, dt_ymd_to_ord(y, m, d) - dt_ymd_to_ord(y2, m2, d2), 0, 0);
    }
    return CVM_NOT_IMPL;
}
static CvmValue dt_date_hash(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    const CvmInstance *inst = (const CvmInstance *)cvm_as_obj(args[0]);
    return cvm_int_from_i64(vm, (int64_t)cvm_val_hash(inst->base_val));
}

/* ---------------- time ---------------- */

static CvmValue dt_time_make(CvmVM *vm, CvmType *tp, int h, int mi, int s, int us, CvmValue tz, int fold) {
    if (!dt_check_time(vm, h, mi, s, us, fold)) return CVM_UNBOUND;
    if (tz != CVM_NONE && !dt_is_tzinfo_compatible(vm, tz)) {
        cvm_set_exception(vm, "TypeError", "tzinfo argument must be None or of a tzinfo subclass");
        return CVM_UNBOUND;
    }
    CvmInstance *inst = cvm_instance_new(vm, tp);
    CvmTuple *t = cvm_tuple_new(vm, 6);
    t->items[0] = cvm_from_smi(h);
    t->items[1] = cvm_from_smi(mi);
    t->items[2] = cvm_from_smi(s);
    t->items[3] = cvm_from_smi(us);
    cvm_incref(tz);
    t->items[4] = tz;
    t->items[5] = cvm_from_smi(fold);
    cvm_tuple_finalize_gc(vm, t);
    inst->base_val = cvm_from_obj(t);
    return cvm_from_obj(inst);
}

static inline void dt_time_unpack(CvmValue v, int *h, int *mi, int *s, int *us, CvmValue *tz, int *fold) {
    const CvmTuple *t = NULL;
    if (!dt_base_tuple(v, 6, &t)) { *h = 0; *mi = 0; *s = 0; *us = 0; *tz = CVM_NONE; *fold = 0; return; }
    *h = (int)cvm_as_smi(t->items[0]);
    *mi = (int)cvm_as_smi(t->items[1]);
    *s = (int)cvm_as_smi(t->items[2]);
    *us = (int)cvm_as_smi(t->items[3]);
    *tz = t->items[4];
    *fold = (int)cvm_as_smi(t->items[5]);
}

static CvmValue dt_time_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc >= 1 && (kw == NULL || kw->count == 0)) {
        const uint8_t *p = NULL;
        uint32_t n = 0;
        if (cvm_bytes_view(args[0], &p, &n) && n == 6) {
            CvmValue tz = (argc >= 2) ? args[1] : CVM_NONE;
            int fold = 0;
            if (argc >= 3 && !dt_val_to_int(vm, args[2], &fold, "fold")) return CVM_UNBOUND;
            int us = ((int)p[3] << 16) | ((int)p[4] << 8) | (int)p[5];
            return dt_time_make(vm, (CvmType *)cvm_as_obj(cls), p[0], p[1], p[2], us, tz, fold);
        }
    }
    int h = 0, mi = 0, s = 0, us = 0, fold = 0;
    CvmValue tz = CVM_NONE;
    if (argc >= 1 && !dt_val_to_int(vm, args[0], &h, "hour")) return CVM_UNBOUND;
    if (argc >= 2 && !dt_val_to_int(vm, args[1], &mi, "minute")) return CVM_UNBOUND;
    if (argc >= 3 && !dt_val_to_int(vm, args[2], &s, "second")) return CVM_UNBOUND;
    if (argc >= 4 && !dt_val_to_int(vm, args[3], &us, "microsecond")) return CVM_UNBOUND;
    if (argc >= 5) tz = args[4];
    if (kw != NULL && kw->count > 0) {
        CvmValue kv = CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "hour", &kv) && !dt_val_to_int(vm, kv, &h, "hour")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "minute", &kv) && !dt_val_to_int(vm, kv, &mi, "minute")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "second", &kv) && !dt_val_to_int(vm, kv, &s, "second")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "microsecond", &kv) && !dt_val_to_int(vm, kv, &us, "microsecond")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "tzinfo", &kv)) tz = kv;
        if (dt_kw_get(vm, kw, "fold", &kv) && !dt_val_to_int(vm, kv, &fold, "fold")) return CVM_UNBOUND;
    }
    return dt_time_make(vm, (CvmType *)cvm_as_obj(cls), h, mi, s, us, tz, fold);
}

static CvmValue dt_time_hour(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc; int h, mi, s, us, f; CvmValue tz;
    dt_time_unpack(args[0], &h, &mi, &s, &us, &tz, &f); return cvm_from_smi(h);
}
static CvmValue dt_time_minute(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc; int h, mi, s, us, f; CvmValue tz;
    dt_time_unpack(args[0], &h, &mi, &s, &us, &tz, &f); return cvm_from_smi(mi);
}
static CvmValue dt_time_second(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc; int h, mi, s, us, f; CvmValue tz;
    dt_time_unpack(args[0], &h, &mi, &s, &us, &tz, &f); return cvm_from_smi(s);
}
static CvmValue dt_time_microsecond(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc; int h, mi, s, us, f; CvmValue tz;
    dt_time_unpack(args[0], &h, &mi, &s, &us, &tz, &f); return cvm_from_smi(us);
}
static CvmValue dt_time_tzinfo(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc; int h, mi, s, us, f; CvmValue tz;
    dt_time_unpack(args[0], &h, &mi, &s, &us, &tz, &f); cvm_incref(tz); return tz;
}
static CvmValue dt_time_fold(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc; int h, mi, s, us, f; CvmValue tz;
    dt_time_unpack(args[0], &h, &mi, &s, &us, &tz, &f); return cvm_from_smi(f);
}

__attribute__((noinline))
static CvmValue dt_time_utcoffset(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int h, mi, s, us, f; CvmValue tz;
    dt_time_unpack(args[0], &h, &mi, &s, &us, &tz, &f);
    if (tz == CVM_NONE) return CVM_NONE;
    if (dt_is_inst_of(tz, vm->type_timezone)) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(((const CvmInstance *)cvm_as_obj(tz))->base_val);
        cvm_incref(t->items[0]);
        return t->items[0];
    }
    CvmValue k = cvm_string_new_ascii(vm, "utcoffset", 9);
    CvmValue fn = cvm_getattr(vm, tz, k);
    cvm_decref(vm, k);
    if (fn == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue r = cvm_call_value(vm, fn, &(CvmValue){CVM_NONE}, 1, NULL);
    cvm_decref(vm, fn);
    return r;
}
__attribute__((noinline))
static CvmValue dt_time_dst(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int h, mi, s, us, f; CvmValue tz;
    dt_time_unpack(args[0], &h, &mi, &s, &us, &tz, &f);
    if (tz == CVM_NONE) return CVM_NONE;
    if (dt_is_inst_of(tz, vm->type_timezone)) return CVM_NONE;
    CvmValue k = cvm_string_new_ascii(vm, "dst", 3);
    CvmValue fn = cvm_getattr(vm, tz, k);
    cvm_decref(vm, k);
    if (fn == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue r = cvm_call_value(vm, fn, &(CvmValue){CVM_NONE}, 1, NULL);
    cvm_decref(vm, fn);
    return r;
}
__attribute__((noinline))
static CvmValue dt_time_tzname(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int h, mi, s, us, f; CvmValue tz;
    dt_time_unpack(args[0], &h, &mi, &s, &us, &tz, &f);
    if (tz == CVM_NONE) return CVM_NONE;
    if (dt_is_inst_of(tz, vm->type_timezone)) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(((const CvmInstance *)cvm_as_obj(tz))->base_val);
        if (t->items[1] != CVM_NONE) { cvm_incref(t->items[1]); return t->items[1]; }
        return dt_tz_format_offset(vm, dt_td_total_us(t->items[0]), true);
    }
    CvmValue k = cvm_string_new_ascii(vm, "tzname", 6);
    CvmValue fn = cvm_getattr(vm, tz, k);
    cvm_decref(vm, k);
    if (fn == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue r = cvm_call_value(vm, fn, &(CvmValue){CVM_NONE}, 1, NULL);
    cvm_decref(vm, fn);
    return r;
}
__attribute__((noinline))
static CvmValue dt_time_replace(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    int h, mi, s, us, f; CvmValue tz;
    dt_time_unpack(args[0], &h, &mi, &s, &us, &tz, &f);
    if (argc >= 2 && !dt_val_to_int(vm, args[1], &h, "hour")) return CVM_UNBOUND;
    if (argc >= 3 && !dt_val_to_int(vm, args[2], &mi, "minute")) return CVM_UNBOUND;
    if (argc >= 4 && !dt_val_to_int(vm, args[3], &s, "second")) return CVM_UNBOUND;
    if (argc >= 5 && !dt_val_to_int(vm, args[4], &us, "microsecond")) return CVM_UNBOUND;
    if (argc >= 6) tz = args[5];
    if (kw != NULL && kw->count > 0) {
        CvmValue kv = CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "hour", &kv) && !dt_val_to_int(vm, kv, &h, "hour")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "minute", &kv) && !dt_val_to_int(vm, kv, &mi, "minute")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "second", &kv) && !dt_val_to_int(vm, kv, &s, "second")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "microsecond", &kv) && !dt_val_to_int(vm, kv, &us, "microsecond")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "tzinfo", &kv)) tz = kv;
        if (dt_kw_get(vm, kw, "fold", &kv) && !dt_val_to_int(vm, kv, &f, "fold")) return CVM_UNBOUND;
    }
    CvmType *tp = ((CvmInstance *)cvm_as_obj(args[0]))->type;
    return dt_time_make(vm, tp, h, mi, s, us, tz, f);
}

static CvmValue dt_time_fromisoformat(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) { cvm_set_exception(vm, "TypeError", "fromisoformat() takes exactly 1 argument"); return CVM_UNBOUND; }
    char tmp[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!cvm_str_view(args[1], tmp, &ps, &ls)) {
        cvm_set_exception(vm, "TypeError", "fromisoformat: argument must be str");
        return CVM_UNBOUND;
    }
    uint32_t pos = 0;
    if (ls > 0 && (ps[0] == 'T' || ps[0] == 't')) pos = 1;
    int h = 0, mi = 0, s = 0, us = 0;
    CvmValue tz = CVM_NONE;
    if (!dt_parse_iso_time(vm, ps, ls, pos, &h, &mi, &s, &us, &tz)) {
        if (!vm->exc_pending) dt_raise_invalid_iso(vm, ps, ls);
        return CVM_UNBOUND;
    }
    CvmValue r = dt_time_make(vm, (CvmType *)cvm_as_obj(args[0]), h, mi, s, us, tz, 0);
    if (tz != CVM_NONE) cvm_decref(vm, tz);
    return r;
}

static CvmValue dt_time_isoformat(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int h, mi, s, us, f; CvmValue tz;
    dt_time_unpack(args[0], &h, &mi, &s, &us, &tz, &f);
    char buf[96];
    int pos = snprintf(buf, sizeof(buf), "%02d:%02d:%02d", h, mi, s);
    if (us != 0) pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, ".%06d", us);
    int64_t off_us = 0; bool err = false;
    if (dt_get_utcoffset_us(vm, tz, CVM_NONE, &off_us, &err)) {
        CvmValue os = dt_tz_format_offset(vm, off_us, false);
        char ot[8]; const char *op = NULL; uint32_t ol = 0;
        cvm_str_view(os, ot, &op, &ol);
        snprintf(buf + pos, sizeof(buf) - (size_t)pos, "%.*s", (int)ol, op);
        cvm_decref(vm, os);
    } else if (err) {
        return CVM_UNBOUND;
    }
    return cvm_string_new_ascii(vm, buf, (uint32_t)strlen(buf));
}

static CvmValue dt_time_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int h, mi, s, us, f; CvmValue tz;
    dt_time_unpack(args[0], &h, &mi, &s, &us, &tz, &f);
    char nbuf[160];
    const char *tname = dt_repr_type_name(args[0], vm->type_time, "datetime.time", nbuf, sizeof(nbuf));
    char buf[256];
    int pos = snprintf(buf, sizeof(buf), "%s(%d, %d", tname, h, mi);
    if (s != 0 || us != 0) pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, ", %d", s);
    if (us != 0) pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, ", %d", us);
    if (tz != CVM_NONE) {
        CvmValue tr = dt_is_inst_of(tz, vm->type_timezone)
            ? dt_tz_repr(vm, &tz, 1, NULL)
            : cvm_val_to_repr(vm, tz);
        if (tr != CVM_UNBOUND) {
            char tt[8]; const char *tp = NULL; uint32_t tl = 0;
            cvm_str_view(tr, tt, &tp, &tl);
            pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, ", tzinfo=%.*s", (int)tl, tp);
            cvm_decref(vm, tr);
        }
    }
    if (f != 0) pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, ", fold=%d", f);
    snprintf(buf + pos, sizeof(buf) - (size_t)pos, ")");
    return cvm_string_new(vm, buf, (uint32_t)strlen(buf));
}

static int dt_time_cmp(CvmVM *vm, CvmValue a, CvmValue b, bool eq_only, bool *out_err) {
    *out_err = false;
    int h1, m1, s1, u1, f1, h2, m2, s2, u2, f2;
    CvmValue tz1, tz2;
    dt_time_unpack(a, &h1, &m1, &s1, &u1, &tz1, &f1);
    dt_time_unpack(b, &h2, &m2, &s2, &u2, &tz2, &f2);
    int64_t off1 = 0, off2 = 0;
    bool err = false;
    bool aw1 = dt_get_utcoffset_us(vm, tz1, CVM_NONE, &off1, &err);
    if (err) { *out_err = true; return 0; }
    bool aw2 = dt_get_utcoffset_us(vm, tz2, CVM_NONE, &off2, &err);
    if (err) { *out_err = true; return 0; }
    if (aw1 != aw2) {
        if (eq_only) return 1;
        cvm_set_exception(vm, "TypeError", "can't compare offset-naive and offset-aware times");
        *out_err = true;
        return 0;
    }
    int64_t t1 = (((int64_t)h1 * 3600 + m1 * 60 + s1) * 1000000LL + u1) - (aw1 ? off1 : 0);
    int64_t t2 = (((int64_t)h2 * 3600 + m2 * 60 + s2) * 1000000LL + u2) - (aw2 ? off2 : 0);
    if (t1 != t2) return (t1 < t2) ? -1 : 1;
    return 0;
}

static CvmValue dt_time_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_time)) return CVM_NOT_IMPL;
    bool err = false; int c = dt_time_cmp(vm, args[0], args[1], true, &err);
    return err ? CVM_UNBOUND : cvm_from_bool(c == 0);
}
static CvmValue dt_time_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_time)) return CVM_NOT_IMPL;
    bool err = false; int c = dt_time_cmp(vm, args[0], args[1], true, &err);
    return err ? CVM_UNBOUND : cvm_from_bool(c != 0);
}
static CvmValue dt_time_lt(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_time)) return CVM_NOT_IMPL;
    bool err = false; int c = dt_time_cmp(vm, args[0], args[1], false, &err);
    return err ? CVM_UNBOUND : cvm_from_bool(c < 0);
}
static CvmValue dt_time_le(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_time)) return CVM_NOT_IMPL;
    bool err = false; int c = dt_time_cmp(vm, args[0], args[1], false, &err);
    return err ? CVM_UNBOUND : cvm_from_bool(c <= 0);
}
static CvmValue dt_time_gt(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_time)) return CVM_NOT_IMPL;
    bool err = false; int c = dt_time_cmp(vm, args[0], args[1], false, &err);
    return err ? CVM_UNBOUND : cvm_from_bool(c > 0);
}
static CvmValue dt_time_ge(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_time)) return CVM_NOT_IMPL;
    bool err = false; int c = dt_time_cmp(vm, args[0], args[1], false, &err);
    return err ? CVM_UNBOUND : cvm_from_bool(c >= 0);
}
static CvmValue dt_time_hash(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int h, mi, s, us, f; CvmValue tz;
    dt_time_unpack(args[0], &h, &mi, &s, &us, &tz, &f);
    int64_t off = 0; bool err = false;
    bool aw = dt_get_utcoffset_us(vm, tz, CVM_NONE, &off, &err);
    if (err) return CVM_UNBOUND;
    int64_t key = (((int64_t)h * 3600 + mi * 60 + s) * 1000000LL + us) - (aw ? off : 0);
    return cvm_int_from_i64(vm, key ^ (aw ? 0x55AA55AA : 0));
}

/* ---------------- datetime (subclass of date) ---------------- */

static CvmValue dt_datetime_make(CvmVM *vm, CvmType *tp, int y, int m, int d,
                                 int h, int mi, int s, int us, CvmValue tz, int fold) {
    if (!dt_check_date(vm, y, m, d)) return CVM_UNBOUND;
    if (!dt_check_time(vm, h, mi, s, us, fold)) return CVM_UNBOUND;
    if (tz != CVM_NONE && !dt_is_tzinfo_compatible(vm, tz)) {
        cvm_set_exception(vm, "TypeError", "tzinfo argument must be None or of a tzinfo subclass");
        return CVM_UNBOUND;
    }
    CvmInstance *inst = cvm_instance_new(vm, tp);
    CvmTuple *t = cvm_tuple_new(vm, 9);
    t->items[0] = cvm_from_smi(y);
    t->items[1] = cvm_from_smi(m);
    t->items[2] = cvm_from_smi(d);
    t->items[3] = cvm_from_smi(h);
    t->items[4] = cvm_from_smi(mi);
    t->items[5] = cvm_from_smi(s);
    t->items[6] = cvm_from_smi(us);
    cvm_incref(tz);
    t->items[7] = tz;
    t->items[8] = cvm_from_smi(fold);
    cvm_tuple_finalize_gc(vm, t);
    inst->base_val = cvm_from_obj(t);
    return cvm_from_obj(inst);
}

static inline void dt_dt_unpack(CvmValue v, int *y, int *m, int *d,
                                int *h, int *mi, int *s, int *us, CvmValue *tz, int *fold) {
    const CvmTuple *t = NULL;
    if (!dt_base_tuple(v, 9, &t)) {
        *y = 1; *m = 1; *d = 1; *h = 0; *mi = 0; *s = 0; *us = 0; *tz = CVM_NONE; *fold = 0;
        return;
    }
    *y = (int)cvm_as_smi(t->items[0]);
    *m = (int)cvm_as_smi(t->items[1]);
    *d = (int)cvm_as_smi(t->items[2]);
    *h = (int)cvm_as_smi(t->items[3]);
    *mi = (int)cvm_as_smi(t->items[4]);
    *s = (int)cvm_as_smi(t->items[5]);
    *us = (int)cvm_as_smi(t->items[6]);
    *tz = t->items[7];
    *fold = (int)cvm_as_smi(t->items[8]);
}

static CvmValue dt_dt_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc >= 1 && (kw == NULL || kw->count == 0)) {
        const uint8_t *p = NULL;
        uint32_t n = 0;
        if (cvm_bytes_view(args[0], &p, &n) && n == 10) {
            CvmValue tz = (argc >= 2) ? args[1] : CVM_NONE;
            int fold = 0;
            if (argc >= 3 && !dt_val_to_int(vm, args[2], &fold, "fold")) return CVM_UNBOUND;
            int y = ((int)p[0] << 8) | (int)p[1];
            int us = ((int)p[7] << 16) | ((int)p[8] << 8) | (int)p[9];
            return dt_datetime_make(vm, (CvmType *)cvm_as_obj(cls), y, p[2], p[3],
                                    p[4], p[5], p[6], us, tz, fold);
        }
    }
    CvmValue vy = CVM_UNBOUND, vmo = CVM_UNBOUND, vd = CVM_UNBOUND;
    int h = 0, mi = 0, s = 0, us = 0, fold = 0;
    CvmValue tz = CVM_NONE;
    if (argc >= 1) vy = args[0];
    if (argc >= 2) vmo = args[1];
    if (argc >= 3) vd = args[2];
    if (argc >= 4 && !dt_val_to_int(vm, args[3], &h, "hour")) return CVM_UNBOUND;
    if (argc >= 5 && !dt_val_to_int(vm, args[4], &mi, "minute")) return CVM_UNBOUND;
    if (argc >= 6 && !dt_val_to_int(vm, args[5], &s, "second")) return CVM_UNBOUND;
    if (argc >= 7 && !dt_val_to_int(vm, args[6], &us, "microsecond")) return CVM_UNBOUND;
    if (argc >= 8) tz = args[7];
    if (kw != NULL && kw->count > 0) {
        CvmValue kv = CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "year", &kv)) vy = kv;
        if (dt_kw_get(vm, kw, "month", &kv)) vmo = kv;
        if (dt_kw_get(vm, kw, "day", &kv)) vd = kv;
        if (dt_kw_get(vm, kw, "hour", &kv) && !dt_val_to_int(vm, kv, &h, "hour")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "minute", &kv) && !dt_val_to_int(vm, kv, &mi, "minute")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "second", &kv) && !dt_val_to_int(vm, kv, &s, "second")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "microsecond", &kv) && !dt_val_to_int(vm, kv, &us, "microsecond")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "tzinfo", &kv)) tz = kv;
        if (dt_kw_get(vm, kw, "fold", &kv) && !dt_val_to_int(vm, kv, &fold, "fold")) return CVM_UNBOUND;
    }
    if (vy == CVM_UNBOUND || vmo == CVM_UNBOUND || vd == CVM_UNBOUND) {
        cvm_set_exception(vm, "TypeError", "datetime() requires year, month, and day");
        return CVM_UNBOUND;
    }
    int y = 0, mo = 0, d = 0;
    if (!dt_val_to_int(vm, vy, &y, "year") ||
        !dt_val_to_int(vm, vmo, &mo, "month") ||
        !dt_val_to_int(vm, vd, &d, "day")) return CVM_UNBOUND;
    return dt_datetime_make(vm, (CvmType *)cvm_as_obj(cls), y, mo, d, h, mi, s, us, tz, fold);
}

static CvmValue dt_dt_hour(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc; int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f); return cvm_from_smi(h);
}
static CvmValue dt_dt_minute(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc; int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f); return cvm_from_smi(mi);
}
static CvmValue dt_dt_second(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc; int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f); return cvm_from_smi(s);
}
static CvmValue dt_dt_microsecond(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc; int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f); return cvm_from_smi(us);
}
static CvmValue dt_dt_tzinfo(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc; int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f); cvm_incref(tz); return tz;
}
static CvmValue dt_dt_fold(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)kw; (void)argc; int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f); return cvm_from_smi(f);
}

__attribute__((noinline))
static CvmValue dt_dt_fromordinal(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) { cvm_set_exception(vm, "TypeError", "fromordinal() takes exactly 1 argument"); return CVM_UNBOUND; }
    int64_t ordn = 0;
    if (!cvm_val_as_i64(args[1], &ordn) || ordn < 1 || ordn > 3652059) {
        cvm_set_exception(vm, "ValueError", "ordinal must be in range [1, 3652059]");
        return CVM_UNBOUND;
    }
    int y, m, d;
    dt_ord_to_ymd(ordn, &y, &m, &d);
    return dt_datetime_make(vm, (CvmType *)cvm_as_obj(args[0]), y, m, d, 0, 0, 0, 0, CVM_NONE, 0);
}
__attribute__((noinline))
static CvmValue dt_dt_timetuple(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    int64_t ord = dt_ymd_to_ord(y, m, d);
    int wday = (int)((ord + 6) % 7);
    int yday = (int)(ord - dt_ymd_to_ord(y, 1, 1) + 1);
    int isdst = -1;
    if (tz != CVM_NONE) {
        CvmValue k = cvm_string_new_ascii(vm, "dst", 3);
        CvmValue fn = cvm_getattr(vm, tz, k);
        cvm_decref(vm, k);
        if (fn != CVM_UNBOUND) {
            CvmValue dv = cvm_call_value(vm, fn, &args[0], 1, NULL);
            cvm_decref(vm, fn);
            if (dv == CVM_UNBOUND) return CVM_UNBOUND;
            if (dv != CVM_NONE && dt_is_inst_of(dv, vm->type_timedelta)) {
                isdst = dt_td_total_us(dv) != 0 ? 1 : 0;
            }
            cvm_decref(vm, dv);
        } else if (vm->exc_pending) cvm_clear_exception(vm);
    }
    return dt_make_struct_time(vm, y, m, d, h, mi, s, wday, yday, isdst);
}
__attribute__((noinline))
static CvmValue dt_dt_utctimetuple(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    int64_t off_us = 0; bool err = false;
    if (dt_get_utcoffset_us(vm, tz, args[0], &off_us, &err)) {
        int64_t wall_us = (((dt_ymd_to_ord(y, m, d) - 719163LL) * 86400LL +
                            (int64_t)h * 3600 + (int64_t)mi * 60 + s) * 1000000LL + us);
        int64_t utc_us = wall_us - off_us;
        int64_t days = utc_us / 86400000000LL;
        int64_t rem = utc_us - days * 86400000000LL;
        if (rem < 0) { rem += 86400000000LL; days--; }
        dt_ord_to_ymd(days + 719163LL, &y, &m, &d);
        h = (int)(rem / 3600000000LL);
        mi = (int)((rem / 60000000LL) % 60);
        s = (int)((rem / 1000000LL) % 60);
    } else if (err) {
        return CVM_UNBOUND;
    }
    int64_t ord = dt_ymd_to_ord(y, m, d);
    int wday = (int)((ord + 6) % 7);
    int yday = (int)(ord - dt_ymd_to_ord(y, 1, 1) + 1);
    return dt_make_struct_time(vm, y, m, d, h, mi, s, wday, yday, 0);
}

__attribute__((noinline))
static CvmValue dt_dt_ctime(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    static const char *const wd[7] = {"Mon","Tue","Wed","Thu","Fri","Sat","Sun"};
    static const char *const mn[13] = {"","Jan","Feb","Mar","Apr","May","Jun","Jul","Aug","Sep","Oct","Nov","Dec"};
    int wday = (int)((dt_ymd_to_ord(y, m, d) + 6) % 7);
    char buf[64];
    snprintf(buf, sizeof(buf), "%s %s %2d %02d:%02d:%02d %04d", wd[wday], mn[m], d, h, mi, s, y);
    return cvm_string_new_ascii(vm, buf, (uint32_t)strlen(buf));
}

static CvmValue dt_dt_fromisoformat(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "fromisoformat() takes exactly 1 argument");
        return CVM_UNBOUND;
    }
    char tmp[8]; const char *ps = NULL; uint32_t ls = 0;
    if (!cvm_str_view(args[1], tmp, &ps, &ls)) {
        cvm_set_exception(vm, "TypeError", "fromisoformat: argument must be str");
        return CVM_UNBOUND;
    }
    uint32_t pos = 0;
    int y = 0, m = 0, d = 0;
    if (!dt_parse_iso_date(ps, ls, &pos, &y, &m, &d)) {
        dt_raise_invalid_iso(vm, ps, ls);
        return CVM_UNBOUND;
    }
    int h = 0, mi = 0, s = 0, us = 0;
    CvmValue tz = CVM_NONE;
    if (pos < ls) {
        /* Separator character (T, t, space, etc.; must be single ASCII byte, not digit) */
        unsigned char sep = (unsigned char)ps[pos];
        if (sep >= 0x80 || (sep >= '0' && sep <= '9')) {
            dt_raise_invalid_iso(vm, ps, ls);
            return CVM_UNBOUND;
        }
        pos++;
        if (pos >= ls || !dt_parse_iso_time(vm, ps, ls, pos, &h, &mi, &s, &us, &tz)) {
            if (!vm->exc_pending) dt_raise_invalid_iso(vm, ps, ls);
            return CVM_UNBOUND;
        }
    }
    CvmValue r = dt_datetime_make(vm, (CvmType *)cvm_as_obj(args[0]), y, m, d, h, mi, s, us, tz, 0);
    if (tz != CVM_NONE) cvm_decref(vm, tz);
    return r;
}

static const char *const dt_st_mon_full[12] = {
    "january", "february", "march", "april", "may", "june",
    "july", "august", "september", "october", "november", "december"
};
static const char *const dt_st_mon_abbr[12] = {
    "jan", "feb", "mar", "apr", "may", "jun",
    "jul", "aug", "sep", "oct", "nov", "dec"
};
static const char *const dt_st_wday_full[7] = {
    "monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"
};
static const char *const dt_st_wday_abbr[7] = {
    "mon", "tue", "wed", "thu", "fri", "sat", "sun"
};

__attribute__((noinline))
static bool dt_st_match_ci(const char *s, uint32_t slen, uint32_t *pos, const char *word) {
    size_t wl = strlen(word);
    if ((uint32_t)(*pos) + (uint32_t)wl > slen) return false;
    for (size_t i = 0; i < wl; i++) {
        unsigned char a = (unsigned char)s[*pos + i];
        unsigned char b = (unsigned char)word[i];
        if (tolower(a) != tolower(b)) return false;
    }
    *pos += (uint32_t)wl;
    return true;
}

__attribute__((noinline))
static bool dt_st_parse_num(const char *s, uint32_t slen, uint32_t *pos,
                            int min_digits, int max_digits, int64_t *out) {
    uint32_t p = *pos;
    int64_t val = 0;
    int n = 0;
    while (n < max_digits && p + (uint32_t)n < slen && s[p + (uint32_t)n] >= '0' && s[p + (uint32_t)n] <= '9') {
        int d = s[p + (uint32_t)n] - '0';
        if (val < 1000000000000LL) val = val * 10 + d;
        n++;
    }
    if (n < min_digits) return false;
    *pos = p + (uint32_t)n;
    *out = val;
    return true;
}

__attribute__((noinline))
static bool dt_st_parse_name(const char *s, uint32_t slen, uint32_t *pos,
                             const char *const *names, int count, int *out) {
    for (int i = 0; i < count; i++) {
        uint32_t save = *pos;
        if (dt_st_match_ci(s, slen, pos, names[i])) {
            *out = i;
            return true;
        }
        *pos = save;
    }
    return false;
}

__attribute__((noinline))
static void dt_st_fail(CvmVM *vm, const char *s, uint32_t slen, const char *fmt, uint32_t flen) {
    char buf[256];
    snprintf(buf, sizeof(buf), "time data '%.*s' does not match format '%.*s'",
             (int)(slen < 80 ? slen : 80), s, (int)(flen < 80 ? flen : 80), fmt);
    cvm_set_exception(vm, "ValueError", buf);
}

__attribute__((noinline))
static CvmValue dt_dt_strptime(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "strptime() takes exactly 2 arguments");
        return CVM_UNBOUND;
    }
    char stmp[8], ftmp[8];
    const char *s = NULL, *fmt = NULL;
    uint32_t slen = 0, flen = 0;
    if (!cvm_str_view(args[1], stmp, &s, &slen)) {
        cvm_set_exception(vm, "TypeError", "strptime() argument 1 must be str");
        return CVM_UNBOUND;
    }
    CvmValue fv = CVM_UNBOUND;
    if (argc >= 3) fv = args[2];
    if (kw != NULL) {
        CvmValue kv = CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "format", &kv)) fv = kv;
    }
    if (fv == CVM_UNBOUND) {
        static const char def_fmt[] = "%a %b %d %H:%M:%S %Y";
        fmt = def_fmt;
        flen = (uint32_t)(sizeof(def_fmt) - 1);
    } else if (!cvm_str_view(fv, ftmp, &fmt, &flen)) {
        cvm_set_exception(vm, "TypeError", "strptime() argument 2 must be str");
        return CVM_UNBOUND;
    }
    int year = 1900, month = 1, day = 1, hour = 0, minute = 0, second = 0, usec = 0;
    int hour12 = -1, ampm = -1, yday = -1;
    bool has_year = false, has_day = false;
    int64_t tzoff_sec = 0;
    bool has_tzoff = false;
    uint32_t sp = 0, fp = 0;
    while (fp < flen) {
        if (fmt[fp] == '%') {
            fp++;
            if (fp >= flen) {
                dt_st_fail(vm, s, slen, fmt, flen);
                return CVM_UNBOUND;
            }
            char d = fmt[fp++];
            int64_t n = 0;
            switch (d) {
            case '%':
                if (sp >= slen || s[sp] != '%') {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                sp++;
                break;
            case 'Y':
                if (!dt_st_parse_num(s, slen, &sp, 4, 4, &n) || n < 1 || n > 9999) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                year = (int)n;
                has_year = true;
                break;
            case 'y': {
                if (!dt_st_parse_num(s, slen, &sp, 2, 2, &n)) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                year = (n <= 68) ? (int)(2000 + n) : (int)(1900 + n);
                has_year = true;
                break;
            }
            case 'm':
                if (!dt_st_parse_num(s, slen, &sp, 1, 2, &n) || n < 1 || n > 12) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                month = (int)n;
                break;
            case 'd':
                if (!dt_st_parse_num(s, slen, &sp, 1, 2, &n) || n < 1 || n > 31) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                day = (int)n;
                has_day = true;
                break;
            case 'H':
                if (!dt_st_parse_num(s, slen, &sp, 1, 2, &n) || n < 0 || n > 23) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                hour = (int)n;
                break;
            case 'I':
                if (!dt_st_parse_num(s, slen, &sp, 1, 2, &n) || n < 1 || n > 12) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                hour12 = (int)n;
                break;
            case 'M':
                if (!dt_st_parse_num(s, slen, &sp, 1, 2, &n) || n < 0 || n > 59) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                minute = (int)n;
                break;
            case 'S':
                if (!dt_st_parse_num(s, slen, &sp, 1, 2, &n) || n < 0 || n > 61) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                second = (int)n;
                break;
            case 'f': {
                uint32_t start = sp;
                if (!dt_st_parse_num(s, slen, &sp, 1, 6, &n)) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                int digits = (int)(sp - start);
                usec = (int)n;
                for (int i = digits; i < 6; i++) usec *= 10;
                break;
            }
            case 'j':
                if (!dt_st_parse_num(s, slen, &sp, 1, 3, &n) || n < 1 || n > 366) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                yday = (int)n;
                break;
            case 'b':
            case 'B': {
                int mon = -1;
                if (!dt_st_parse_name(s, slen, &sp, dt_st_mon_full, 12, &mon)) {
                    if (!dt_st_parse_name(s, slen, &sp, dt_st_mon_abbr, 12, &mon)) {
                        dt_st_fail(vm, s, slen, fmt, flen);
                        return CVM_UNBOUND;
                    }
                }
                month = mon + 1;
                break;
            }
            case 'a':
            case 'A': {
                int wd = -1;
                if (!dt_st_parse_name(s, slen, &sp, dt_st_wday_full, 7, &wd)) {
                    if (!dt_st_parse_name(s, slen, &sp, dt_st_wday_abbr, 7, &wd)) {
                        dt_st_fail(vm, s, slen, fmt, flen);
                        return CVM_UNBOUND;
                    }
                }
                break;
            }
            case 'p': {
                uint32_t save = sp;
                if (dt_st_match_ci(s, slen, &sp, "am")) ampm = 0;
                else if (dt_st_match_ci(s, slen, &sp, "pm")) ampm = 1;
                else {
                    sp = save;
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                break;
            }
            case 'z': {
                if (sp < slen && (s[sp] == 'Z' || s[sp] == 'z')) {
                    sp++; has_tzoff = true; tzoff_sec = 0; break;
                }
                if (sp >= slen || (s[sp] != '+' && s[sp] != '-')) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                int sign = (s[sp++] == '-') ? -1 : 1;
                int64_t hh = 0, mm = 0, ss = 0;
                if (!dt_st_parse_num(s, slen, &sp, 2, 2, &hh)) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                if (sp < slen && s[sp] == ':') sp++;
                if (!dt_st_parse_num(s, slen, &sp, 2, 2, &mm)) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                if (sp < slen && s[sp] == ':') {
                    sp++;
                    if (!dt_st_parse_num(s, slen, &sp, 2, 2, &ss)) {
                        dt_st_fail(vm, s, slen, fmt, flen);
                        return CVM_UNBOUND;
                    }
                }
                has_tzoff = true;
                tzoff_sec = sign * (hh * 3600 + mm * 60 + ss);
                break;
            }
            case 'Z': {
                uint32_t start = sp;
                while (sp < slen && ((s[sp] >= 'A' && s[sp] <= 'Z') || (s[sp] >= 'a' && s[sp] <= 'z'))) sp++;
                if (sp == start) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                uint32_t nl = sp - start;
                if ((nl == 3 && (tolower(s[start]) == 'u' && tolower(s[start+1]) == 't' && tolower(s[start+2]) == 'c')) ||
                    (nl == 3 && (tolower(s[start]) == 'g' && tolower(s[start+1]) == 'm' && tolower(s[start+2]) == 't'))) {
                    has_tzoff = true; tzoff_sec = 0;
                }
                break;
            }
            case 'w':
            case 'u':
                if (!dt_st_parse_num(s, slen, &sp, 1, 1, &n)) {
                    dt_st_fail(vm, s, slen, fmt, flen);
                    return CVM_UNBOUND;
                }
                break;
            default:
                dt_st_fail(vm, s, slen, fmt, flen);
                return CVM_UNBOUND;
            }
        } else if (isspace((unsigned char)fmt[fp])) {
            while (fp < flen && isspace((unsigned char)fmt[fp])) fp++;
            uint32_t wsp = sp;
            while (sp < slen && isspace((unsigned char)s[sp])) sp++;
            if (sp == wsp) {
                dt_st_fail(vm, s, slen, fmt, flen);
                return CVM_UNBOUND;
            }
        } else {
            if (sp >= slen || s[sp] != fmt[fp]) {
                dt_st_fail(vm, s, slen, fmt, flen);
                return CVM_UNBOUND;
            }
            sp++;
            fp++;
        }
    }
    if (sp != slen) {
        dt_st_fail(vm, s, slen, fmt, flen);
        return CVM_UNBOUND;
    }
    if (has_day && !has_year) {
        cvm_set_exception(vm, "ValueError",
            "Day of month directive '%d' may not be used without a year directive. Parsing dates involving a day of month without a year is ambiguous and fails to parse leap day. Add a year to the input and format. See https://github.com/python/cpython/issues/70647.");
        return CVM_UNBOUND;
    }
    if (hour12 >= 0) {
        int h = hour12 % 12;
        if (ampm == 1) h += 12;
        hour = h;
    }
    if (yday > 0) {
        int64_t ord = dt_ymd_to_ord(year, 1, 1) + yday - 1;
        if (ord < dt_ymd_to_ord(year, 1, 1) || ord > dt_ymd_to_ord(year, 12, 31)) {
            cvm_set_exception(vm, "ValueError", "day of year out of range");
            return CVM_UNBOUND;
        }
        dt_ord_to_ymd(ord, &year, &month, &day);
    }
    CvmValue tz = CVM_NONE;
    if (has_tzoff) {
        CvmValue secs = cvm_from_smi(tzoff_sec);
        CvmValue td = dt_timedelta_make(vm, vm->type_timedelta, 0, tzoff_sec, 0);
        (void)secs;
        if (td == CVM_UNBOUND) return CVM_UNBOUND;
        tz = dt_timezone_make(vm, vm->type_timezone, td, CVM_NONE);
        cvm_decref(vm, td);
        if (tz == CVM_UNBOUND) return CVM_UNBOUND;
    }
    CvmValue res = dt_datetime_make(vm, (CvmType *)cvm_as_obj(args[0]), year, month, day,
                                    hour, minute, second, usec, tz, 0);
    if (tz != CVM_NONE) cvm_decref(vm, tz);
    return res;
}

static CvmValue dt_dt_isoformat(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    const char *sep_ptr = "T";
    uint32_t sep_len = 1;
    bool sep_ascii = true;
    char st[8];
    CvmValue sep_v = CVM_UNBOUND;
    if (argc >= 2) sep_v = args[1];
    else if (kw != NULL) dt_kw_get(vm, kw, "sep", &sep_v);
    if (sep_v != CVM_UNBOUND) {
        const char *sp = NULL; uint32_t sl = 0;
        if (!cvm_str_view(sep_v, st, &sp, &sl)) {
            CvmType *stp = cvm_val_type(vm, sep_v);
            char nt[8]; const char *np = "object"; uint32_t nl = 6;
            if (stp != NULL) cvm_str_view(stp->name, nt, &np, &nl);
            char msg[128];
            snprintf(msg, sizeof(msg),
                     "isoformat() argument 'sep' must be a unicode character, not %.*s",
                     (int)nl, np);
            cvm_set_exception(vm, "TypeError", msg);
            return CVM_UNBOUND;
        }
        uint32_t cp_count = 0;
        for (uint32_t i = 0; i < sl; i++) {
            if (((uint8_t)sp[i] & 0xC0U) != 0x80U) cp_count++;
        }
        if (cp_count != 1) {
            char msg[128];
            snprintf(msg, sizeof(msg),
                     "isoformat(): argument 'sep' must be a unicode character, not a string of length %u",
                     cp_count);
            cvm_set_exception(vm, "TypeError", msg);
            return CVM_UNBOUND;
        }
        sep_ptr = sp;
        sep_len = sl;
        sep_ascii = (sl == 1 && (uint8_t)sp[0] < 0x80U);
    }
    char buf[96];
    int pos = snprintf(buf, sizeof(buf), "%04d-%02d-%02d", y, m, d);
    size_t sep_take = sep_len;
    size_t sep_room = sizeof(buf) - 1U - (size_t)pos;
    if (sep_take > sep_room) sep_take = sep_room;
    memcpy(buf + pos, sep_ptr, sep_take);
    pos += (int)sep_take;
    pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, "%02d:%02d:%02d", h, mi, s);
    if (us != 0) pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, ".%06d", us);
    int64_t off_us = 0; bool err = false;
    if (dt_get_utcoffset_us(vm, tz, args[0], &off_us, &err)) {
        CvmValue os = dt_tz_format_offset(vm, off_us, false);
        char ot[8]; const char *op = NULL; uint32_t ol = 0;
        cvm_str_view(os, ot, &op, &ol);
        pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, "%.*s", (int)ol, op);
        cvm_decref(vm, os);
    } else if (err) {
        return CVM_UNBOUND;
    }
    if (sep_ascii) {
        return cvm_string_new_ascii(vm, buf, (uint32_t)pos);
    }
    return cvm_string_new(vm, buf, (uint32_t)pos);
}

static CvmValue dt_dt_str(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    CvmValue sep = cvm_from_sstr(" ", 1);
    CvmValue cargs[2] = { args[0], sep };
    return dt_dt_isoformat(vm, cargs, 2, NULL);
}

static CvmValue dt_dt_repr(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    char nbuf[160];
    const char *tname = dt_repr_type_name(args[0], vm->type_datetime, "datetime.datetime", nbuf, sizeof(nbuf));
    char buf[320];
    int pos = snprintf(buf, sizeof(buf), "%s(%d, %d, %d, %d, %d", tname, y, m, d, h, mi);
    if (s != 0 || us != 0) pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, ", %d", s);
    if (us != 0) pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, ", %d", us);
    if (tz != CVM_NONE) {
        CvmValue tr = dt_is_inst_of(tz, vm->type_timezone)
            ? dt_tz_repr(vm, &tz, 1, NULL)
            : cvm_val_to_repr(vm, tz);
        if (tr != CVM_UNBOUND) {
            char tt[8]; const char *tp = NULL; uint32_t tl = 0;
            cvm_str_view(tr, tt, &tp, &tl);
            pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, ", tzinfo=%.*s", (int)tl, tp);
            cvm_decref(vm, tr);
        }
    }
    if (f != 0) pos += snprintf(buf + pos, sizeof(buf) - (size_t)pos, ", fold=%d", f);
    snprintf(buf + pos, sizeof(buf) - (size_t)pos, ")");
    return cvm_string_new(vm, buf, (uint32_t)strlen(buf));
}

static CvmValue dt_dt_timestamp(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    int64_t off_us = 0; bool err = false;
    bool aware = dt_get_utcoffset_us(vm, tz, args[0], &off_us, &err);
    if (err) return CVM_UNBOUND;
    if (aware) {
        /* Pure UTC epoch math (1970-01-01 = ordinal 719163) */
        int64_t days = dt_ymd_to_ord(y, m, d) - 719163LL;
        int64_t total_s = days * 86400LL + (int64_t)h * 3600 + (int64_t)mi * 60 + s;
        double ts = (double)total_s + (double)(us - off_us) / 1e6;
        return cvm_float_new(vm, ts);
    }
    struct tm tm_val;
    memset(&tm_val, 0, sizeof(tm_val));
    tm_val.tm_year = y - 1900;
    tm_val.tm_mon = m - 1;
    tm_val.tm_mday = d;
    tm_val.tm_hour = h;
    tm_val.tm_min = mi;
    tm_val.tm_sec = s;
    tm_val.tm_isdst = -1;
    time_t t = mktime(&tm_val);
    return cvm_float_new(vm, (double)t + (double)us / 1e6);
}

__attribute__((noinline))
static int64_t dt_naive_local_to_utc_us(int y, int m, int d, int h, int mi, int s, int us, int fold) {
    struct tm tm_dst, tm_std;
    memset(&tm_dst, 0, sizeof(tm_dst));
    tm_dst.tm_year = y - 1900;
    tm_dst.tm_mon = m - 1;
    tm_dst.tm_mday = d;
    tm_dst.tm_hour = h;
    tm_dst.tm_min = mi;
    tm_dst.tm_sec = s;
    tm_std = tm_dst;
    tm_dst.tm_isdst = 1;
    tm_std.tm_isdst = 0;
    time_t t_dst = mktime(&tm_dst);
    time_t t_std = mktime(&tm_std);
    bool dst_ok = (t_dst != (time_t)-1 && tm_dst.tm_year == y - 1900 && tm_dst.tm_mon == m - 1 &&
                   tm_dst.tm_mday == d && tm_dst.tm_hour == h && tm_dst.tm_min == mi && tm_dst.tm_sec == s);
    bool std_ok = (t_std != (time_t)-1 && tm_std.tm_year == y - 1900 && tm_std.tm_mon == m - 1 &&
                   tm_std.tm_mday == d && tm_std.tm_hour == h && tm_std.tm_min == mi && tm_std.tm_sec == s);
    time_t chosen;
    if (dst_ok && std_ok && t_dst != t_std) {
        time_t earlier = (t_dst < t_std) ? t_dst : t_std;
        time_t later = (t_dst < t_std) ? t_std : t_dst;
        chosen = (fold == 0) ? earlier : later;
    } else if (std_ok && !dst_ok) {
        chosen = t_std;
    } else if (dst_ok && !std_ok) {
        chosen = t_dst;
    } else {
        struct tm tm_val;
        memset(&tm_val, 0, sizeof(tm_val));
        tm_val.tm_year = y - 1900;
        tm_val.tm_mon = m - 1;
        tm_val.tm_mday = d;
        tm_val.tm_hour = h;
        tm_val.tm_min = mi;
        tm_val.tm_sec = s;
        tm_val.tm_isdst = -1;
        chosen = mktime(&tm_val);
    }
    return (int64_t)chosen * 1000000LL + us;
}

static CvmValue dt_dt_astimezone(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    int y, m, d, h, mi, s, us, f;
    CvmValue tz_self;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz_self, &f);
    CvmValue tz = CVM_NONE;
    if (argc >= 2) tz = args[1];
    if (kw != NULL) dt_kw_get(vm, kw, "tzinfo", &tz);
    if (tz != CVM_NONE && tz != CVM_UNBOUND && !dt_is_tzinfo_compatible(vm, tz)) {
        cvm_set_exception(vm, "TypeError", "tzinfo argument must be None or of a tzinfo subclass");
        return CVM_UNBOUND;
    }
    int64_t ord = dt_ymd_to_ord(y, m, d);
    int64_t wall_us = (((ord - 719163LL) * 86400LL + (int64_t)h * 3600 + (int64_t)mi * 60 + s) * 1000000LL + us);
    int64_t utc_us;
    int64_t self_off = 0;
    bool err = false;
    if (dt_get_utcoffset_us(vm, tz_self, args[0], &self_off, &err)) {
        utc_us = wall_us - self_off;
    } else if (err) {
        return CVM_UNBOUND;
    } else {
        utc_us = dt_naive_local_to_utc_us(y, m, d, h, mi, s, us, f);
    }
    if (tz == CVM_UNBOUND) tz = CVM_NONE;
    if (tz == CVM_NONE) {
        time_t tt = (time_t)(utc_us / 1000000LL);
        struct tm lt;
        localtime_r(&tt, &lt);
        int64_t off_secs = (int64_t)lt.tm_gmtoff;
        CvmValue td = dt_timedelta_make(vm, vm->type_timedelta, 0, off_secs, 0);
        CvmValue tz_name = CVM_NONE;
        if (lt.tm_zone != NULL && lt.tm_zone[0] != '\0') {
            tz_name = cvm_string_new(vm, lt.tm_zone, (uint32_t)strlen(lt.tm_zone));
        }
        tz = dt_timezone_make(vm, vm->type_timezone, td, tz_name);
        if (tz_name != CVM_NONE) cvm_decref(vm, tz_name);
        cvm_decref(vm, td);
        if (tz == CVM_UNBOUND) return CVM_UNBOUND;
    }
    CvmType *result_tp = cvm_val_type(vm, args[0]);
    if (result_tp == NULL) result_tp = vm->type_datetime;
    if (dt_is_inst_of(tz, vm->type_timezone)) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(((const CvmInstance *)cvm_as_obj(tz))->base_val);
        int64_t toff = dt_td_total_us(t->items[0]);
        int64_t new_wall = utc_us + toff;
        int64_t days = new_wall / 86400000000LL;
        int64_t rem = new_wall - days * 86400000000LL;
        if (rem < 0) { days -= 1; rem += 86400000000LL; }
        int ny, nm, nd;
        dt_ord_to_ymd(days + 719163LL, &ny, &nm, &nd);
        int nh = (int)(rem / 3600000000LL); rem %= 3600000000LL;
        int nmi = (int)(rem / 60000000LL); rem %= 60000000LL;
        int ns = (int)(rem / 1000000LL);
        int nus = (int)(rem % 1000000LL);
        return dt_datetime_make(vm, result_tp, ny, nm, nd, nh, nmi, ns, nus, tz, 0);
    }
    {
        int64_t days = utc_us / 86400000000LL;
        int64_t rem = utc_us - days * 86400000000LL;
        if (rem < 0) { days -= 1; rem += 86400000000LL; }
        int ny, nm, nd;
        dt_ord_to_ymd(days + 719163LL, &ny, &nm, &nd);
        int nh = (int)(rem / 3600000000LL); rem %= 3600000000LL;
        int nmi = (int)(rem / 60000000LL); rem %= 60000000LL;
        int ns = (int)(rem / 1000000LL);
        int nus = (int)(rem % 1000000LL);
        /* PEP 495 / CPython astimezone contract: the value passed to a
         * tzinfo subclass's fromutc() carries the target tzinfo while its
         * wall fields are UTC. Dateutil's _validate_fromutc_inputs checks
         * dt.tzinfo is self, so the previous UTC-tzinfo argument raised. */
        CvmValue utc_dt = dt_datetime_make(vm, vm->type_datetime, ny, nm, nd, nh, nmi, ns, nus, tz, 0);
        if (utc_dt == CVM_UNBOUND) return CVM_UNBOUND;
        CvmValue k = cvm_string_new_ascii(vm, "fromutc", 7);
        CvmValue fn = cvm_getattr(vm, tz, k);
        cvm_decref(vm, k);
        if (fn == CVM_UNBOUND) {
            cvm_clear_exception(vm);
            int64_t toff = 0;
            bool err2 = false;
            if (dt_get_utcoffset_us(vm, tz, utc_dt, &toff, &err2) || err2) {
                cvm_decref(vm, utc_dt);
                if (err2) return CVM_UNBOUND;
            }
            cvm_decref(vm, utc_dt);
            int64_t new_wall = utc_us + toff;
            int64_t d2 = new_wall / 86400000000LL;
            int64_t r2 = new_wall - d2 * 86400000000LL;
            if (r2 < 0) { d2 -= 1; r2 += 86400000000LL; }
            int y2, m2, dd2;
            dt_ord_to_ymd(d2 + 719163LL, &y2, &m2, &dd2);
            int h2 = (int)(r2 / 3600000000LL); r2 %= 3600000000LL;
            int mi2 = (int)(r2 / 60000000LL); r2 %= 60000000LL;
            int s2 = (int)(r2 / 1000000LL);
            int us2 = (int)(r2 % 1000000LL);
            return dt_datetime_make(vm, result_tp, y2, m2, dd2, h2, mi2, s2, us2, tz, 0);
        }
        CvmValue res = cvm_call_value(vm, fn, &utc_dt, 1, NULL);
        cvm_decref(vm, fn);
        cvm_decref(vm, utc_dt);
        return res;
    }
}

static CvmValue dt_dt_date(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    return dt_date_make(vm, vm->type_date, y, m, d);
}
static CvmValue dt_dt_time(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    return dt_time_make(vm, vm->type_time, h, mi, s, us, CVM_NONE, f);
}
static CvmValue dt_dt_timetz(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    return dt_time_make(vm, vm->type_time, h, mi, s, us, tz, f);
}
static CvmValue dt_dt_utcoffset(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    if (tz == CVM_NONE) return CVM_NONE;
    if (dt_is_inst_of(tz, vm->type_timezone)) {
        const CvmTuple *t = (const CvmTuple *)cvm_as_obj(((const CvmInstance *)cvm_as_obj(tz))->base_val);
        cvm_incref(t->items[0]);
        return t->items[0];
    }
    CvmValue k = cvm_string_new_ascii(vm, "utcoffset", 9);
    CvmValue fn = cvm_getattr(vm, tz, k);
    cvm_decref(vm, k);
    if (fn == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue r = cvm_call_value(vm, fn, &args[0], 1, NULL);
    cvm_decref(vm, fn);
    return r;
}
static CvmValue dt_dt_tzname(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    if (tz == CVM_NONE) return CVM_NONE;
    CvmValue k = cvm_string_new_ascii(vm, "tzname", 6);
    CvmValue fn = cvm_getattr(vm, tz, k);
    cvm_decref(vm, k);
    if (fn == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue r = cvm_call_value(vm, fn, &args[0], 1, NULL);
    cvm_decref(vm, fn);
    return r;
}
static CvmValue dt_dt_dst(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    if (tz == CVM_NONE) return CVM_NONE;
    CvmValue k = cvm_string_new_ascii(vm, "dst", 3);
    CvmValue fn = cvm_getattr(vm, tz, k);
    cvm_decref(vm, k);
    if (fn == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue r = cvm_call_value(vm, fn, &args[0], 1, NULL);
    cvm_decref(vm, fn);
    return r;
}
static CvmValue dt_dt_now(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    CvmValue tz = CVM_NONE;
    if (argc >= 2) tz = args[1];
    else if (kw != NULL) dt_kw_get(vm, kw, "tz", &tz);
    struct timespec ts;
    clock_gettime(CLOCK_REALTIME, &ts);
    int us = (int)(ts.tv_nsec / 1000);
    if (tz == CVM_NONE) {
        struct tm lt;
        localtime_r(&ts.tv_sec, &lt);
        return dt_datetime_make(vm, (CvmType *)cvm_as_obj(args[0]),
                                lt.tm_year + 1900, lt.tm_mon + 1, lt.tm_mday,
                                lt.tm_hour, lt.tm_min, lt.tm_sec, us, CVM_NONE, 0);
    }
    int64_t off_us = 0; bool err = false;
    bool aware = dt_get_utcoffset_us(vm, tz, CVM_NONE, &off_us, &err);
    if (err) return CVM_UNBOUND;
    int64_t total_us = (int64_t)ts.tv_sec * 1000000LL + us + (aware ? off_us : 0);
    int64_t total_s = dt_floor_div(total_us, 1000000LL);
    int rem_us = (int)dt_floor_mod(total_us, 1000000LL);
    int64_t days = dt_floor_div(total_s, 86400LL);
    int rem_s = (int)dt_floor_mod(total_s, 86400LL);
    int y, m, d;
    dt_ord_to_ymd(days + 719163LL, &y, &m, &d);
    return dt_datetime_make(vm, (CvmType *)cvm_as_obj(args[0]),
                            y, m, d, rem_s / 3600, (rem_s % 3600) / 60, rem_s % 60, rem_us, tz, 0);
}
static CvmValue dt_dt_today(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    return dt_dt_now(vm, args, 1, NULL);
}
__attribute__((noinline))
static CvmValue dt_dt_utcnow(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    struct timespec ts;
    clock_gettime(CLOCK_REALTIME, &ts);
    struct tm gt;
    gmtime_r(&ts.tv_sec, &gt);
    int us = (int)(ts.tv_nsec / 1000);
    return dt_datetime_make(vm, (CvmType *)cvm_as_obj(args[0]),
                            gt.tm_year + 1900, gt.tm_mon + 1, gt.tm_mday,
                            gt.tm_hour, gt.tm_min, gt.tm_sec, us, CVM_NONE, 0);
}
static CvmValue dt_dt_fromtimestamp(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 2) { cvm_set_exception(vm, "TypeError", "fromtimestamp() missing required argument 'timestamp'"); return CVM_UNBOUND; }
    double ts_f = 0.0;
    if (!dt_val_to_double(vm, args[1], &ts_f)) return CVM_UNBOUND;
    CvmValue tz = CVM_NONE;
    if (argc >= 3) tz = args[2];
    else if (kw != NULL) dt_kw_get(vm, kw, "tz", &tz);
    int64_t total_us = dt_round_even_i64(ts_f * 1e6);
    if (tz == CVM_NONE) {
        int64_t secs = dt_floor_div(total_us, 1000000LL);
        int us = (int)dt_floor_mod(total_us, 1000000LL);
        time_t tt = (time_t)secs;
        struct tm lt;
        localtime_r(&tt, &lt);
        return dt_datetime_make(vm, (CvmType *)cvm_as_obj(args[0]),
                                lt.tm_year + 1900, lt.tm_mon + 1, lt.tm_mday,
                                lt.tm_hour, lt.tm_min, lt.tm_sec, us, CVM_NONE, 0);
    }
    int64_t off_us = 0; bool err = false;
    bool aware = dt_get_utcoffset_us(vm, tz, CVM_NONE, &off_us, &err);
    if (err) return CVM_UNBOUND;
    total_us += (aware ? off_us : 0);
    int64_t total_s = dt_floor_div(total_us, 1000000LL);
    int rem_us = (int)dt_floor_mod(total_us, 1000000LL);
    int64_t days = dt_floor_div(total_s, 86400LL);
    int rem_s = (int)dt_floor_mod(total_s, 86400LL);
    int y, m, d;
    dt_ord_to_ymd(days + 719163LL, &y, &m, &d);
    return dt_datetime_make(vm, (CvmType *)cvm_as_obj(args[0]),
                            y, m, d, rem_s / 3600, (rem_s % 3600) / 60, rem_s % 60, rem_us, tz, 0);
}
static CvmValue dt_dt_combine(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 3 || !dt_is_inst_of(args[1], vm->type_date) || !dt_is_inst_of(args[2], vm->type_time)) {
        cvm_set_exception(vm, "TypeError", "combine() requires (date, time)");
        return CVM_UNBOUND;
    }
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_date_unpack(args[1], &y, &m, &d);
    dt_time_unpack(args[2], &h, &mi, &s, &us, &tz, &f);
    if (argc >= 4) tz = args[3];
    else if (kw != NULL) dt_kw_get(vm, kw, "tzinfo", &tz);
    return dt_datetime_make(vm, (CvmType *)cvm_as_obj(args[0]), y, m, d, h, mi, s, us, tz, f);
}
static CvmValue dt_dt_replace(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    if (argc >= 2 && !dt_val_to_int(vm, args[1], &y, "year")) return CVM_UNBOUND;
    if (argc >= 3 && !dt_val_to_int(vm, args[2], &m, "month")) return CVM_UNBOUND;
    if (argc >= 4 && !dt_val_to_int(vm, args[3], &d, "day")) return CVM_UNBOUND;
    if (argc >= 5 && !dt_val_to_int(vm, args[4], &h, "hour")) return CVM_UNBOUND;
    if (argc >= 6 && !dt_val_to_int(vm, args[5], &mi, "minute")) return CVM_UNBOUND;
    if (argc >= 7 && !dt_val_to_int(vm, args[6], &s, "second")) return CVM_UNBOUND;
    if (argc >= 8 && !dt_val_to_int(vm, args[7], &us, "microsecond")) return CVM_UNBOUND;
    if (argc >= 9) tz = args[8];
    if (kw != NULL && kw->count > 0) {
        CvmValue kv = CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "year", &kv) && !dt_val_to_int(vm, kv, &y, "year")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "month", &kv) && !dt_val_to_int(vm, kv, &m, "month")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "day", &kv) && !dt_val_to_int(vm, kv, &d, "day")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "hour", &kv) && !dt_val_to_int(vm, kv, &h, "hour")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "minute", &kv) && !dt_val_to_int(vm, kv, &mi, "minute")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "second", &kv) && !dt_val_to_int(vm, kv, &s, "second")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "microsecond", &kv) && !dt_val_to_int(vm, kv, &us, "microsecond")) return CVM_UNBOUND;
        if (dt_kw_get(vm, kw, "tzinfo", &kv)) tz = kv;
        if (dt_kw_get(vm, kw, "fold", &kv) && !dt_val_to_int(vm, kv, &f, "fold")) return CVM_UNBOUND;
    }
    CvmType *tp = ((CvmInstance *)cvm_as_obj(args[0]))->type;
    return dt_datetime_make(vm, tp, y, m, d, h, mi, s, us, tz, f);
}

/* PEP 495 cross-tzinfo equality veto: returns true if either side is
 * fold-ambiguous at its wall time (utcoffset differs when fold is flipped). */
__attribute__((noinline))
static bool dt_pep495_veto(CvmVM *vm,
                           int y1, int m1, int d1, int h1, int mi1, int s1, int u1, CvmValue tz1, int f1, int64_t off1,
                           int y2, int m2, int d2, int h2, int mi2, int s2, int u2, CvmValue tz2, int f2, int64_t off2,
                           bool *out_err) {
    *out_err = false;
    CvmValue fl1 = dt_datetime_make(vm, vm->type_datetime, y1, m1, d1, h1, mi1, s1, u1, tz1, f1 ^ 1);
    if (fl1 == CVM_UNBOUND) { *out_err = true; return false; }
    int64_t fo1 = 0;
    bool err = false;
    bool aw = dt_get_utcoffset_us(vm, tz1, fl1, &fo1, &err);
    cvm_decref(vm, fl1);
    if (err) { *out_err = true; return false; }
    if (aw && fo1 != off1) return true;

    CvmValue fl2 = dt_datetime_make(vm, vm->type_datetime, y2, m2, d2, h2, mi2, s2, u2, tz2, f2 ^ 1);
    if (fl2 == CVM_UNBOUND) { *out_err = true; return false; }
    int64_t fo2 = 0;
    aw = dt_get_utcoffset_us(vm, tz2, fl2, &fo2, &err);
    cvm_decref(vm, fl2);
    if (err) { *out_err = true; return false; }
    if (aw && fo2 != off2) return true;
    return false;
}

static int dt_dt_cmp(CvmVM *vm, CvmValue a, CvmValue b, bool eq_only, bool *out_err) {
    *out_err = false;
    int y1, m1, d1, h1, mi1, s1, u1, f1; CvmValue tz1;
    int y2, m2, d2, h2, mi2, s2, u2, f2; CvmValue tz2;
    dt_dt_unpack(a, &y1, &m1, &d1, &h1, &mi1, &s1, &u1, &tz1, &f1);
    dt_dt_unpack(b, &y2, &m2, &d2, &h2, &mi2, &s2, &u2, &tz2, &f2);
    int64_t off1 = 0, off2 = 0;
    bool err = false;
    bool aw1 = dt_get_utcoffset_us(vm, tz1, a, &off1, &err);
    if (err) { *out_err = true; return 0; }
    bool aw2 = dt_get_utcoffset_us(vm, tz2, b, &off2, &err);
    if (err) { *out_err = true; return 0; }
    if (aw1 != aw2) {
        if (eq_only) return 1;
        cvm_set_exception(vm, "TypeError", "can't compare offset-naive and offset-aware datetimes");
        *out_err = true;
        return 0;
    }
    if (!aw1 || off1 == off2 || (tz1 == tz2 && tz1 != CVM_NONE)) {
        if (y1 != y2) return (y1 < y2) ? -1 : 1;
        if (m1 != m2) return (m1 < m2) ? -1 : 1;
        if (d1 != d2) return (d1 < d2) ? -1 : 1;
        if (h1 != h2) return (h1 < h2) ? -1 : 1;
        if (mi1 != mi2) return (mi1 < mi2) ? -1 : 1;
        if (s1 != s2) return (s1 < s2) ? -1 : 1;
        if (u1 != u2) return (u1 < u2) ? -1 : 1;
        if (eq_only && aw1 && tz1 != tz2) {
            bool veto = dt_pep495_veto(vm, y1, m1, d1, h1, mi1, s1, u1, tz1, f1, off1,
                                       y2, m2, d2, h2, mi2, s2, u2, tz2, f2, off2, out_err);
            if (*out_err) return 0;
            if (veto) return 1;
        }
        return 0;
    }
    int64_t t1 = (dt_ymd_to_ord(y1, m1, d1) * 86400LL + (int64_t)h1 * 3600 + mi1 * 60 + s1) * 1000000LL + u1 - off1;
    int64_t t2 = (dt_ymd_to_ord(y2, m2, d2) * 86400LL + (int64_t)h2 * 3600 + mi2 * 60 + s2) * 1000000LL + u2 - off2;
    if (t1 != t2) return (t1 < t2) ? -1 : 1;
    if (eq_only && tz1 != tz2) {
        bool veto = dt_pep495_veto(vm, y1, m1, d1, h1, mi1, s1, u1, tz1, f1, off1,
                                   y2, m2, d2, h2, mi2, s2, u2, tz2, f2, off2, out_err);
        if (*out_err) return 0;
        if (veto) return 1;
    }
    return 0;
}

static CvmValue dt_dt_eq(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_datetime)) return CVM_NOT_IMPL;
    bool err = false; int c = dt_dt_cmp(vm, args[0], args[1], true, &err);
    return err ? CVM_UNBOUND : cvm_from_bool(c == 0);
}
static CvmValue dt_dt_ne(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_datetime)) return CVM_NOT_IMPL;
    bool err = false; int c = dt_dt_cmp(vm, args[0], args[1], true, &err);
    return err ? CVM_UNBOUND : cvm_from_bool(c != 0);
}
static CvmValue dt_dt_lt(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_datetime)) return CVM_NOT_IMPL;
    bool err = false; int c = dt_dt_cmp(vm, args[0], args[1], false, &err);
    return err ? CVM_UNBOUND : cvm_from_bool(c < 0);
}
static CvmValue dt_dt_le(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_datetime)) return CVM_NOT_IMPL;
    bool err = false; int c = dt_dt_cmp(vm, args[0], args[1], false, &err);
    return err ? CVM_UNBOUND : cvm_from_bool(c <= 0);
}
static CvmValue dt_dt_gt(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_datetime)) return CVM_NOT_IMPL;
    bool err = false; int c = dt_dt_cmp(vm, args[0], args[1], false, &err);
    return err ? CVM_UNBOUND : cvm_from_bool(c > 0);
}
static CvmValue dt_dt_ge(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_datetime)) return CVM_NOT_IMPL;
    bool err = false; int c = dt_dt_cmp(vm, args[0], args[1], false, &err);
    return err ? CVM_UNBOUND : cvm_from_bool(c >= 0);
}

static CvmValue dt_dt_add_td(CvmVM *vm, CvmValue dt_v, CvmValue td_v, int sign) {
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(dt_v, &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    int64_t dd, ds, du; dt_td_unpack(td_v, &dd, &ds, &du);
    int64_t total_us = (int64_t)us + (int64_t)sign * du;
    int64_t carry_s = dt_floor_div(total_us, 1000000LL);
    int new_us = (int)dt_floor_mod(total_us, 1000000LL);
    int64_t total_s = (int64_t)h * 3600 + (int64_t)mi * 60 + s + (int64_t)sign * ds + carry_s;
    int64_t carry_d = dt_floor_div(total_s, 86400LL);
    int rem_s = (int)dt_floor_mod(total_s, 86400LL);
    int64_t ord = dt_ymd_to_ord(y, m, d) + (int64_t)sign * dd + carry_d;
    if (ord < 1 || ord > 3652059) {
        cvm_set_exception(vm, "OverflowError", "date value out of range");
        return CVM_UNBOUND;
    }
    (void)f;
    dt_ord_to_ymd(ord, &y, &m, &d);
    /* CPython datetime arithmetic yields fold=0 (ignores the source fold) and
     * preserves the concrete subclass type of the left operand. */
    CvmType *tp = ((CvmInstance *)cvm_as_obj(dt_v))->type;
    return dt_datetime_make(vm, tp, y, m, d,
                            rem_s / 3600, (rem_s % 3600) / 60, rem_s % 60, new_us, tz, 0);
}

static CvmValue dt_dt_add(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2 || !dt_is_inst_of(args[1], vm->type_timedelta)) return CVM_NOT_IMPL;
    return dt_dt_add_td(vm, args[0], args[1], 1);
}
static CvmValue dt_dt_sub(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) return CVM_NOT_IMPL;
    if (dt_is_inst_of(args[1], vm->type_timedelta)) {
        return dt_dt_add_td(vm, args[0], args[1], -1);
    }
    if (dt_is_inst_of(args[1], vm->type_datetime)) {
        int y1, m1, d1, h1, mi1, s1, u1, f1; CvmValue tz1;
        int y2, m2, d2, h2, mi2, s2, u2, f2; CvmValue tz2;
        dt_dt_unpack(args[0], &y1, &m1, &d1, &h1, &mi1, &s1, &u1, &tz1, &f1);
        dt_dt_unpack(args[1], &y2, &m2, &d2, &h2, &mi2, &s2, &u2, &tz2, &f2);
        int64_t off1 = 0, off2 = 0; bool err = false;
        bool aw1 = dt_get_utcoffset_us(vm, tz1, args[0], &off1, &err);
        if (err) return CVM_UNBOUND;
        bool aw2 = dt_get_utcoffset_us(vm, tz2, args[1], &off2, &err);
        if (err) return CVM_UNBOUND;
        if (aw1 != aw2) {
            cvm_set_exception(vm, "TypeError", "can't subtract offset-naive and offset-aware datetimes");
            return CVM_UNBOUND;
        }
        int64_t dd = dt_ymd_to_ord(y1, m1, d1) - dt_ymd_to_ord(y2, m2, d2);
        int64_t ds = ((int64_t)h1 * 3600 + mi1 * 60 + s1) - ((int64_t)h2 * 3600 + mi2 * 60 + s2);
        bool same_tz = (tz1 == tz2 && tz1 != CVM_NONE);
        int64_t du = (int64_t)u1 - (int64_t)u2 - ((aw1 && !same_tz) ? (off1 - off2) : 0);
        return dt_timedelta_make(vm, vm->type_timedelta, dd, ds, du);
    }
    return CVM_NOT_IMPL;
}
static CvmValue dt_dt_hash(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw; (void)argc;
    int y, m, d, h, mi, s, us, f; CvmValue tz;
    dt_dt_unpack(args[0], &y, &m, &d, &h, &mi, &s, &us, &tz, &f);
    int64_t off = 0; bool err = false;
    bool aw = dt_get_utcoffset_us(vm, tz, args[0], &off, &err);
    if (err) return CVM_UNBOUND;
    int64_t key = (dt_ymd_to_ord(y, m, d) * 86400LL + (int64_t)h * 3600 + mi * 60 + s) * 1000000LL + us - (aw ? off : 0);
    return cvm_int_from_i64(vm, key ^ (aw ? 0x33CC33CC : 0));
}

/* ---------------- module & type initialization ---------------- */

static CvmType *dt_new_type(CvmVM *vm, const char *name, CvmType *base) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmTuple *bases = cvm_tuple_new(vm, 1);
    cvm_incref(cvm_from_obj(base));
    bases->items[0] = cvm_from_obj(base);
    CvmType *t = cvm_type_new(vm, nv, bases, NULL, vm->type_type, 0);
    cvm_decref(vm, nv);
    cvm_decref(vm, cvm_from_obj(bases));
    return t;
}

static void dt_set_attr(CvmVM *vm, CvmDict *d, const char *name, CvmValue val) {
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    cvm_dict_set(vm, d, k, val);
    cvm_decref(vm, k);
}

/* --- pickle/copy reconstruction -------------------------------------------
 * CPython date/time/datetime reconstruct from packed bytes via __new__:
 * date: 4 bytes (year BE16, month, day); time: 6 bytes (hour, minute,
 * second, microseconds BE24) + tzinfo + fold; datetime: 10 bytes + tzinfo
 * (+ fold). copyreg.__newobj__ calls cls.__new__(cls, state...) so these
 * handlers accept that form alongside the normal constructor shapes. */
static CvmValue dt_reduce_pack(CvmVM *vm, CvmType *tp, const uint8_t *buf, uint32_t n,
                               CvmValue x1, CvmValue x2, uint32_t n_extra) {
    CvmBytes *b = cvm_bytes_new(vm, buf, n);
    CvmTuple *rargs = cvm_tuple_new(vm, (1 + n_extra));
    rargs->items[0] = cvm_from_obj(b);
    if (n_extra > 0) { cvm_incref(x1); rargs->items[1] = x1; }
    if (n_extra > 1) { cvm_incref(x2); rargs->items[2] = x2; }
    CvmTuple *out = cvm_tuple_new(vm, 2);
    cvm_incref(cvm_from_obj(tp));
    out->items[0] = cvm_from_obj(tp);
    out->items[1] = cvm_from_obj(rargs);
    return cvm_from_obj(out);
}

static CvmValue dt_date_reduce(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    int y, m, d;
    dt_date_unpack(args[0], &y, &m, &d);
    uint8_t buf[4] = {(uint8_t)(y >> 8), (uint8_t)y, (uint8_t)m, (uint8_t)d};
    return dt_reduce_pack(vm, ((CvmInstance *)cvm_as_obj(args[0]))->type, buf, 4,
                          CVM_NONE, CVM_NONE, 0);
}

static CvmValue dt_date_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc >= 2) {
        const uint8_t *p = NULL;
        uint32_t n = 0;
        if (cvm_bytes_view(args[1], &p, &n) && n == 4) {
            int y = ((int)p[0] << 8) | (int)p[1];
            return dt_date_make(vm, (CvmType *)cvm_as_obj(args[0]), y, p[2], p[3]);
        }
    }
    if (argc < 1) { cvm_set_exception(vm, "TypeError", "date.__new__() missing class argument"); return CVM_UNBOUND; }
    return dt_date_ctor(vm, args[0], args + 1, argc - 1, kw);
}

static CvmValue dt_time_reduce(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    int h, mi, s, us, fold;
    CvmValue tz;
    dt_time_unpack(args[0], &h, &mi, &s, &us, &tz, &fold);
    uint8_t buf[6] = {(uint8_t)h, (uint8_t)mi, (uint8_t)s,
                      (uint8_t)(us >> 16), (uint8_t)(us >> 8), (uint8_t)us};
    (void)fold;
    return dt_reduce_pack(vm, ((CvmInstance *)cvm_as_obj(args[0]))->type, buf, 6,
                          tz, CVM_NONE, (tz == CVM_NONE) ? 0u : 1u);
}

static CvmValue dt_time_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc >= 2) {
        const uint8_t *p = NULL;
        uint32_t n = 0;
        if (cvm_bytes_view(args[1], &p, &n) && n == 6) {
            CvmValue tz = (argc >= 3) ? args[2] : CVM_NONE;
            int fold = 0;
            if (argc >= 4 && !dt_val_to_int(vm, args[3], &fold, "fold")) return CVM_UNBOUND;
            int us = ((int)p[3] << 16) | ((int)p[4] << 8) | (int)p[5];
            return dt_time_make(vm, (CvmType *)cvm_as_obj(args[0]), p[0], p[1], p[2], us,
                                tz, fold);
        }
    }
    if (argc < 1) { cvm_set_exception(vm, "TypeError", "time.__new__() missing class argument"); return CVM_UNBOUND; }
    return dt_time_ctor(vm, args[0], args + 1, argc - 1, kw);
}

static CvmValue dt_dt_reduce(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    int y, mo, d, h, mi, s, us, fold;
    CvmValue tz;
    dt_dt_unpack(args[0], &y, &mo, &d, &h, &mi, &s, &us, &tz, &fold);
    uint8_t buf[10] = {(uint8_t)(y >> 8), (uint8_t)y, (uint8_t)mo, (uint8_t)d,
                       (uint8_t)h, (uint8_t)mi, (uint8_t)s,
                       (uint8_t)(us >> 16), (uint8_t)(us >> 8), (uint8_t)us};
    return dt_reduce_pack(vm, ((CvmInstance *)cvm_as_obj(args[0]))->type, buf, 10,
                          tz, CVM_NONE, (tz == CVM_NONE) ? 0u : 1u);
}

static CvmValue dt_dt_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc >= 2) {
        const uint8_t *p = NULL;
        uint32_t n = 0;
        if (cvm_bytes_view(args[1], &p, &n) && n == 10) {
            CvmValue tz = (argc >= 3) ? args[2] : CVM_NONE;
            int fold = 0;
            if (argc >= 4 && !dt_val_to_int(vm, args[3], &fold, "fold")) return CVM_UNBOUND;
            int y = ((int)p[0] << 8) | (int)p[1];
            int us = ((int)p[7] << 16) | ((int)p[8] << 8) | (int)p[9];
            return dt_datetime_make(vm, (CvmType *)cvm_as_obj(args[0]), y, p[2], p[3],
                                    p[4], p[5], p[6], us, tz, fold);
        }
    }
    if (argc < 1) { cvm_set_exception(vm, "TypeError", "datetime.__new__() missing class argument"); return CVM_UNBOUND; }
    return dt_dt_ctor(vm, args[0], args + 1, argc - 1, kw);
}

static CvmValue dt_td_reduce(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    int64_t d, s, us;
    dt_td_unpack(args[0], &d, &s, &us);
    CvmTuple *rargs = cvm_tuple_new(vm, 3);
    rargs->items[0] = cvm_int_from_i64(vm, d);
    rargs->items[1] = cvm_from_smi(s);
    rargs->items[2] = cvm_from_smi(us);
    CvmTuple *out = cvm_tuple_new(vm, 2);
    CvmValue tpv = cvm_from_obj(((CvmInstance *)cvm_as_obj(args[0]))->type);
    cvm_incref(tpv);
    out->items[0] = tpv;
    out->items[1] = cvm_from_obj(rargs);
    return cvm_from_obj(out);
}

static CvmValue dt_td_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) { cvm_set_exception(vm, "TypeError", "timedelta.__new__() missing class argument"); return CVM_UNBOUND; }
    return dt_td_ctor(vm, args[0], args + 1, argc - 1, kw);
}

static CvmValue dt_tz_reduce(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) return CVM_UNBOUND;
    CvmValue offset = CVM_NONE, name = CVM_NONE;
    const CvmTuple *t = NULL;
    if (dt_base_tuple(args[0], 2, &t)) {
        offset = t->items[0];
        name = t->items[1];
    }
    CvmTuple *rargs = cvm_tuple_new(vm, 2);
    cvm_incref(offset);
    rargs->items[0] = offset;
    cvm_incref(name);
    rargs->items[1] = name;
    CvmTuple *out = cvm_tuple_new(vm, 2);
    CvmValue tpv = cvm_from_obj(((CvmInstance *)cvm_as_obj(args[0]))->type);
    cvm_incref(tpv);
    out->items[0] = tpv;
    out->items[1] = cvm_from_obj(rargs);
    return cvm_from_obj(out);
}

static CvmValue dt_tz_new(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) { cvm_set_exception(vm, "TypeError", "timezone.__new__() missing class argument"); return CVM_UNBOUND; }
    return dt_timezone_ctor(vm, args[0], args + 1, argc - 1, kw);
}

static void dt_ensure_types(CvmVM *vm) {
    if (vm->type_datetime != NULL) return;

    /* tzinfo */
    CvmType *tzinfo = dt_new_type(vm, "tzinfo", vm->type_object);
    dt_reg_method(vm, tzinfo, "utcoffset", dt_tzinfo_notimpl);
    dt_reg_method(vm, tzinfo, "tzname", dt_tzinfo_notimpl);
    dt_reg_method(vm, tzinfo, "dst", dt_tzinfo_notimpl);
    tzinfo->tp_flags |= CVM_TPFLAG_HAS_SLOTS; /* builtin tzinfo has no instance __dict__ */
    vm->type_tzinfo = tzinfo;

    /* timedelta */
    CvmType *td = dt_new_type(vm, "timedelta", vm->type_object);
    td->tp_call = dt_td_ctor;
    dt_reg_method(vm, td, "__new__", dt_td_new);
    dt_reg_method(vm, td, "__reduce__", dt_td_reduce);
    dt_reg_prop(vm, td, "days", dt_td_days);
    dt_reg_prop(vm, td, "seconds", dt_td_seconds);
    dt_reg_prop(vm, td, "microseconds", dt_td_microseconds);
    dt_reg_method(vm, td, "total_seconds", dt_td_total_seconds);
    dt_reg_method(vm, td, "__eq__", dt_td_eq);
    dt_reg_method(vm, td, "__ne__", dt_td_ne);
    dt_reg_method(vm, td, "__lt__", dt_td_lt);
    dt_reg_method(vm, td, "__le__", dt_td_le);
    dt_reg_method(vm, td, "__gt__", dt_td_gt);
    dt_reg_method(vm, td, "__ge__", dt_td_ge);
    dt_reg_method(vm, td, "__add__", dt_td_add);
    dt_reg_method(vm, td, "__radd__", dt_td_add);
    dt_reg_method(vm, td, "__sub__", dt_td_sub);
    dt_reg_method(vm, td, "__neg__", dt_td_neg);
    dt_reg_method(vm, td, "__pos__", dt_td_pos);
    dt_reg_method(vm, td, "__abs__", dt_td_abs);
    dt_reg_method(vm, td, "__mul__", dt_td_mul);
    dt_reg_method(vm, td, "__rmul__", dt_td_mul);
    dt_reg_method(vm, td, "__truediv__", dt_td_truediv);
    dt_reg_method(vm, td, "__floordiv__", dt_td_floordiv);
    dt_reg_method(vm, td, "__mod__", dt_td_mod);
    dt_reg_method(vm, td, "__divmod__", dt_td_divmod);
    dt_reg_method(vm, td, "__bool__", dt_td_bool);
    dt_reg_method(vm, td, "__hash__", dt_td_hash);
    dt_reg_method(vm, td, "__repr__", dt_td_repr);
    dt_reg_method(vm, td, "__str__", dt_td_str);
    td->tp_flags |= CVM_TPFLAG_HAS_SLOTS; /* builtin timedelta has no instance __dict__ */
    vm->type_timedelta = td;

    CvmValue td_min = dt_timedelta_make(vm, td, DT_MIN_DELTA_DAYS, 0, 0);
    CvmValue td_max = dt_timedelta_make(vm, td, DT_MAX_DELTA_DAYS, 86399, 999999);
    CvmValue td_res = dt_timedelta_make(vm, td, 0, 0, 1);
    dt_set_attr(vm, td->dict, "min", td_min);
    dt_set_attr(vm, td->dict, "max", td_max);
    dt_set_attr(vm, td->dict, "resolution", td_res);
    cvm_decref(vm, td_min); cvm_decref(vm, td_max); cvm_decref(vm, td_res);

    /* timezone (subclass of tzinfo) */
    CvmType *tz = dt_new_type(vm, "timezone", tzinfo);
    tz->tp_call = dt_timezone_ctor;
    dt_reg_method(vm, tz, "__new__", dt_tz_new);
    dt_reg_method(vm, tz, "__reduce__", dt_tz_reduce);
    dt_reg_method(vm, tz, "utcoffset", dt_tz_utcoffset);
    dt_reg_method(vm, tz, "tzname", dt_tz_tzname);
    dt_reg_method(vm, tz, "dst", dt_tz_dst);
    dt_reg_method(vm, tz, "__eq__", dt_tz_eq);
    dt_reg_method(vm, tz, "__ne__", dt_tz_ne);
    dt_reg_method(vm, tz, "__hash__", dt_tz_hash);
    dt_reg_method(vm, tz, "__repr__", dt_tz_repr);
    dt_reg_method(vm, tz, "__str__", dt_tz_str);
    tz->tp_flags |= CVM_TPFLAG_HAS_SLOTS; /* builtin timezone has no instance __dict__ */
    vm->type_timezone = tz;

    CvmValue td0 = dt_timedelta_make(vm, td, 0, 0, 0);
    CvmValue utc = dt_timezone_make(vm, tz, td0, CVM_NONE);
    CvmValue tzmin_td = dt_timedelta_make(vm, td, -1, 60, 0);
    CvmValue tzmax_td = dt_timedelta_make(vm, td, 0, 86340, 0);
    CvmValue tzmin = dt_timezone_make(vm, tz, tzmin_td, CVM_NONE);
    CvmValue tzmax = dt_timezone_make(vm, tz, tzmax_td, CVM_NONE);
    dt_set_attr(vm, tz->dict, "utc", utc);
    dt_set_attr(vm, tz->dict, "min", tzmin);
    dt_set_attr(vm, tz->dict, "max", tzmax);
    cvm_decref(vm, td0); cvm_decref(vm, utc);
    cvm_decref(vm, tzmin_td); cvm_decref(vm, tzmax_td);
    cvm_decref(vm, tzmin); cvm_decref(vm, tzmax);

    /* date */
    CvmType *date_tp = dt_new_type(vm, "date", vm->type_object);
    date_tp->tp_call = dt_date_ctor;
    dt_reg_method(vm, date_tp, "__new__", dt_date_new);
    dt_reg_method(vm, date_tp, "__reduce__", dt_date_reduce);
    dt_reg_prop(vm, date_tp, "year", dt_date_year);
    dt_reg_prop(vm, date_tp, "month", dt_date_month);
    dt_reg_prop(vm, date_tp, "day", dt_date_day);
    dt_reg_classmethod(vm, date_tp, "today", dt_date_today);
    dt_reg_classmethod(vm, date_tp, "fromordinal", dt_date_fromordinal);
    dt_reg_classmethod(vm, date_tp, "fromisoformat", dt_date_fromisoformat);
    dt_reg_method(vm, date_tp, "isoformat", dt_date_isoformat);
    dt_reg_method(vm, date_tp, "strftime", dt_date_strftime);
    dt_reg_method(vm, date_tp, "toordinal", dt_date_toordinal);
    dt_reg_method(vm, date_tp, "weekday", dt_date_weekday);
    dt_reg_method(vm, date_tp, "isoweekday", dt_date_isoweekday);
    dt_reg_method(vm, date_tp, "timetuple", dt_date_timetuple);
    dt_reg_method(vm, date_tp, "ctime", dt_date_ctime);
    dt_reg_method(vm, date_tp, "isocalendar", dt_date_isocalendar);
    dt_reg_method(vm, date_tp, "replace", dt_date_replace);
    dt_reg_method(vm, date_tp, "__eq__", dt_date_eq);
    dt_reg_method(vm, date_tp, "__ne__", dt_date_ne);
    dt_reg_method(vm, date_tp, "__lt__", dt_date_lt);
    dt_reg_method(vm, date_tp, "__le__", dt_date_le);
    dt_reg_method(vm, date_tp, "__gt__", dt_date_gt);
    dt_reg_method(vm, date_tp, "__ge__", dt_date_ge);
    dt_reg_method(vm, date_tp, "__add__", dt_date_add);
    dt_reg_method(vm, date_tp, "__radd__", dt_date_add);
    dt_reg_method(vm, date_tp, "__sub__", dt_date_sub);
    dt_reg_method(vm, date_tp, "__hash__", dt_date_hash);
    dt_reg_method(vm, date_tp, "__repr__", dt_date_repr);
    dt_reg_method(vm, date_tp, "__str__", dt_date_isoformat);
    date_tp->tp_flags |= CVM_TPFLAG_HAS_SLOTS; /* builtin date has no instance __dict__ */
    vm->type_date = date_tp;

    CvmValue dmin = dt_date_make(vm, date_tp, 1, 1, 1);
    CvmValue dmax = dt_date_make(vm, date_tp, 9999, 12, 31);
    CvmValue dres = dt_timedelta_make(vm, td, 1, 0, 0);
    dt_set_attr(vm, date_tp->dict, "min", dmin);
    dt_set_attr(vm, date_tp->dict, "max", dmax);
    dt_set_attr(vm, date_tp->dict, "resolution", dres);
    cvm_decref(vm, dmin); cvm_decref(vm, dmax); cvm_decref(vm, dres);

    /* time */
    CvmType *time_tp = dt_new_type(vm, "time", vm->type_object);
    time_tp->tp_call = dt_time_ctor;
    dt_reg_method(vm, time_tp, "__new__", dt_time_new);
    dt_reg_method(vm, time_tp, "__reduce__", dt_time_reduce);
    dt_reg_prop(vm, time_tp, "hour", dt_time_hour);
    dt_reg_prop(vm, time_tp, "minute", dt_time_minute);
    dt_reg_prop(vm, time_tp, "second", dt_time_second);
    dt_reg_prop(vm, time_tp, "microsecond", dt_time_microsecond);
    dt_reg_prop(vm, time_tp, "tzinfo", dt_time_tzinfo);
    dt_reg_prop(vm, time_tp, "fold", dt_time_fold);
    dt_reg_classmethod(vm, time_tp, "fromisoformat", dt_time_fromisoformat);
    dt_reg_method(vm, time_tp, "isoformat", dt_time_isoformat);
    dt_reg_method(vm, time_tp, "strftime", dt_time_strftime);
    dt_reg_method(vm, time_tp, "utcoffset", dt_time_utcoffset);
    dt_reg_method(vm, time_tp, "dst", dt_time_dst);
    dt_reg_method(vm, time_tp, "tzname", dt_time_tzname);
    dt_reg_method(vm, time_tp, "replace", dt_time_replace);
    dt_reg_method(vm, time_tp, "__eq__", dt_time_eq);
    dt_reg_method(vm, time_tp, "__ne__", dt_time_ne);
    dt_reg_method(vm, time_tp, "__lt__", dt_time_lt);
    dt_reg_method(vm, time_tp, "__le__", dt_time_le);
    dt_reg_method(vm, time_tp, "__gt__", dt_time_gt);
    dt_reg_method(vm, time_tp, "__ge__", dt_time_ge);
    dt_reg_method(vm, time_tp, "__hash__", dt_time_hash);
    dt_reg_method(vm, time_tp, "__repr__", dt_time_repr);
    dt_reg_method(vm, time_tp, "__str__", dt_time_isoformat);
    time_tp->tp_flags |= CVM_TPFLAG_HAS_SLOTS; /* builtin time has no instance __dict__ */
    vm->type_time = time_tp;

    CvmValue tmin = dt_time_make(vm, time_tp, 0, 0, 0, 0, CVM_NONE, 0);
    CvmValue tmax = dt_time_make(vm, time_tp, 23, 59, 59, 999999, CVM_NONE, 0);
    CvmValue tres = dt_timedelta_make(vm, td, 0, 0, 1);
    dt_set_attr(vm, time_tp->dict, "min", tmin);
    dt_set_attr(vm, time_tp->dict, "max", tmax);
    dt_set_attr(vm, time_tp->dict, "resolution", tres);
    cvm_decref(vm, tmin); cvm_decref(vm, tmax); cvm_decref(vm, tres);

    /* datetime (subclass of date) */
    CvmType *dt_tp = dt_new_type(vm, "datetime", date_tp);
    dt_tp->tp_call = dt_dt_ctor;
    dt_reg_method(vm, dt_tp, "__new__", dt_dt_new);
    dt_reg_method(vm, dt_tp, "__reduce__", dt_dt_reduce);
    dt_reg_prop(vm, dt_tp, "hour", dt_dt_hour);
    dt_reg_prop(vm, dt_tp, "minute", dt_dt_minute);
    dt_reg_prop(vm, dt_tp, "second", dt_dt_second);
    dt_reg_prop(vm, dt_tp, "microsecond", dt_dt_microsecond);
    dt_reg_prop(vm, dt_tp, "tzinfo", dt_dt_tzinfo);
    dt_reg_prop(vm, dt_tp, "fold", dt_dt_fold);
    dt_reg_classmethod(vm, dt_tp, "now", dt_dt_now);
    dt_reg_classmethod(vm, dt_tp, "utcnow", dt_dt_utcnow);
    dt_reg_classmethod(vm, dt_tp, "today", dt_dt_today);
    dt_reg_classmethod(vm, dt_tp, "fromtimestamp", dt_dt_fromtimestamp);
    dt_reg_classmethod(vm, dt_tp, "combine", dt_dt_combine);
    dt_reg_classmethod(vm, dt_tp, "fromordinal", dt_dt_fromordinal);
    dt_reg_classmethod(vm, dt_tp, "fromisoformat", dt_dt_fromisoformat);
    dt_reg_classmethod(vm, dt_tp, "strptime", dt_dt_strptime);
    dt_reg_method(vm, dt_tp, "timetuple", dt_dt_timetuple);
    dt_reg_method(vm, dt_tp, "utctimetuple", dt_dt_utctimetuple);
    dt_reg_method(vm, dt_tp, "ctime", dt_dt_ctime);
    dt_reg_method(vm, dt_tp, "isoformat", dt_dt_isoformat);
    dt_reg_method(vm, dt_tp, "strftime", dt_dt_strftime);
    dt_reg_method(vm, dt_tp, "timestamp", dt_dt_timestamp);
    dt_reg_method(vm, dt_tp, "astimezone", dt_dt_astimezone);
    dt_reg_method(vm, dt_tp, "date", dt_dt_date);
    dt_reg_method(vm, dt_tp, "time", dt_dt_time);
    dt_reg_method(vm, dt_tp, "timetz", dt_dt_timetz);
    dt_reg_method(vm, dt_tp, "replace", dt_dt_replace);
    dt_reg_method(vm, dt_tp, "utcoffset", dt_dt_utcoffset);
    dt_reg_method(vm, dt_tp, "tzname", dt_dt_tzname);
    dt_reg_method(vm, dt_tp, "dst", dt_dt_dst);
    dt_reg_method(vm, dt_tp, "__eq__", dt_dt_eq);
    dt_reg_method(vm, dt_tp, "__ne__", dt_dt_ne);
    dt_reg_method(vm, dt_tp, "__lt__", dt_dt_lt);
    dt_reg_method(vm, dt_tp, "__le__", dt_dt_le);
    dt_reg_method(vm, dt_tp, "__gt__", dt_dt_gt);
    dt_reg_method(vm, dt_tp, "__ge__", dt_dt_ge);
    dt_reg_method(vm, dt_tp, "__add__", dt_dt_add);
    dt_reg_method(vm, dt_tp, "__radd__", dt_dt_add);
    dt_reg_method(vm, dt_tp, "__sub__", dt_dt_sub);
    dt_reg_method(vm, dt_tp, "__hash__", dt_dt_hash);
    dt_reg_method(vm, dt_tp, "__repr__", dt_dt_repr);
    dt_reg_method(vm, dt_tp, "__str__", dt_dt_str);
    dt_tp->tp_flags |= CVM_TPFLAG_HAS_SLOTS; /* builtin datetime has no instance __dict__ */
    vm->type_datetime = dt_tp;

    CvmValue dtmin = dt_datetime_make(vm, dt_tp, 1, 1, 1, 0, 0, 0, 0, CVM_NONE, 0);
    CvmValue dtmax = dt_datetime_make(vm, dt_tp, 9999, 12, 31, 23, 59, 59, 999999, CVM_NONE, 0);
    CvmValue dtres = dt_timedelta_make(vm, td, 0, 0, 1);
    dt_set_attr(vm, dt_tp->dict, "min", dtmin);
    dt_set_attr(vm, dt_tp->dict, "max", dtmax);
    {
        CvmValue dmod = cvm_string_new_ascii(vm, "datetime", 8);
        dt_set_attr(vm, tzinfo->dict, "__module__", dmod);
        dt_set_attr(vm, td->dict, "__module__", dmod);
        dt_set_attr(vm, tz->dict, "__module__", dmod);
        dt_set_attr(vm, date_tp->dict, "__module__", dmod);
        dt_set_attr(vm, time_tp->dict, "__module__", dmod);
        dt_set_attr(vm, dt_tp->dict, "__module__", dmod);
        cvm_decref(vm, dmod);
    }
    cvm_type_modified(vm, tzinfo);
    cvm_type_modified(vm, td);
    cvm_type_modified(vm, tz);
    cvm_type_modified(vm, date_tp);
    cvm_type_modified(vm, time_tp);
    cvm_type_modified(vm, dt_tp);
    dt_set_attr(vm, dt_tp->dict, "resolution", dtres);
    cvm_decref(vm, dtmin); cvm_decref(vm, dtmax); cvm_decref(vm, dtres);
}

CvmValue cvm_datetime_module_new(CvmVM *vm) {
    dt_ensure_types(vm);
    CvmValue name = cvm_string_new_ascii(vm, "_datetime", 9);
    CvmModule *mod = cvm_module_new(vm, name);
    CvmDict *d = mod->dict;
    dt_set_attr(vm, d, "MINYEAR", cvm_from_smi(DT_MINYEAR));
    dt_set_attr(vm, d, "MAXYEAR", cvm_from_smi(DT_MAXYEAR));
    dt_set_attr(vm, d, "tzinfo", cvm_from_obj(vm->type_tzinfo));
    dt_set_attr(vm, d, "timezone", cvm_from_obj(vm->type_timezone));
    dt_set_attr(vm, d, "timedelta", cvm_from_obj(vm->type_timedelta));
    dt_set_attr(vm, d, "date", cvm_from_obj(vm->type_date));
    dt_set_attr(vm, d, "time", cvm_from_obj(vm->type_time));
    dt_set_attr(vm, d, "datetime", cvm_from_obj(vm->type_datetime));
    CvmValue k_utc = cvm_string_new_ascii(vm, "utc", 3);
    CvmValue utc_v = CVM_UNBOUND;
    if (cvm_dict_get(vm->type_timezone->dict, k_utc, &utc_v)) {
        dt_set_attr(vm, d, "UTC", utc_v);
    }
    cvm_decref(vm, k_utc);
    cvm_decref(vm, name);
    return cvm_from_obj(mod);
}
