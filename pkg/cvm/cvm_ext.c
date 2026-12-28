//go:build cvm && cgo

#include "cvm_val.h"
#include "cvm_opcodes.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static bool ext_val_eq_cstr(CvmValue v, const char *s) {
    char tmp[8];
    const char *p = NULL;
    uint32_t l = 0;
    return cvm_str_view(v, tmp, &p, &l) && strlen(s) == l && memcmp(p, s, l) == 0;
}

__attribute__((noinline, cold)) CvmValue cvm_try_import_error_call(CvmVM *vm, CvmType *t,
                                                                   const CvmValue *args, uint32_t argc,
                                                                   CvmDict *kwargs) {
    if (vm->type_import_error != NULL && cvm_type_is_subclass(t, vm->type_import_error)) {
        return cvm_import_error_new(vm, t, args, argc, kwargs);
    }
    return CVM_NOT_IMPL;
}

__attribute__((noinline, cold)) static CvmTuple *cvm_collect_pep695_type_params(CvmVM *vm, CvmDict *ns) {
    if (ns == NULL) return NULL;
    CvmList *params = cvm_list_new(vm, 4);
    uint32_t n = cvm_dict_nentries(ns);
    for (uint32_t i = 0; i < n; i++) {
        CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
        if (!cvm_dict_entry_at_idx(ns, i, &k, &v)) continue;
        char kt[8]; const char *kp = NULL; uint32_t kl = 0;
        if (cvm_str_view(k, kt, &kp, &kl) && kl == 15 && memcmp(kp, "__firstlineno__", 15) == 0) break;
        if (!cvm_is_obj(v)) continue;
        CvmType *vt = cvm_val_type(vm, v);
        if (vt == vm->type_typing_typevar || vt == vm->type_typing_paramspec ||
            vt == vm->type_typing_typevartuple) {
            cvm_list_append(vm, params, v);
        }
    }
    if (params->len == 0) {
        cvm_decref(vm, cvm_from_obj(params));
        return NULL;
    }
    CvmTuple *tup = cvm_tuple_new(vm, params->len);
    for (uint32_t i = 0; i < params->len; i++) {
        cvm_incref(params->items[i]);
        tup->items[i] = params->items[i];
    }
    cvm_tuple_finalize_gc(vm, tup);
    cvm_decref(vm, cvm_from_obj(params));
    return tup;
}

__attribute__((noinline, cold)) static void cvm_set_pep695_type_params(CvmVM *vm, CvmDict *dict, CvmTuple *params) {
    if (dict == NULL || params == NULL) return;
    CvmValue ktp = cvm_string_new(vm, "__type_params__", 14);
    CvmValue kp = cvm_string_new(vm, "__parameters__", 14);
    cvm_dict_set(vm, dict, ktp, cvm_from_obj(params));
    cvm_dict_set(vm, dict, kp, cvm_from_obj(params));
    cvm_decref(vm, ktp);
    cvm_decref(vm, kp);
}

__attribute__((noinline, cold)) void cvm_apply_pep695_type_params(CvmVM *vm, CvmDict *ns, CvmDict *cls_dict) {
    CvmTuple *params = cvm_collect_pep695_type_params(vm, ns);
    if (params == NULL) return;
    cvm_set_pep695_type_params(vm, cls_dict, params);
    cvm_decref(vm, cvm_from_obj(params));
}

__attribute__((noinline, cold)) void cvm_module_missing_name_msg(CvmVM *vm, const char *name, uint32_t len, const char *msg) {
    CvmValue name_value = cvm_string_new(vm, name, len);
    cvm_set_import_exception(vm, "ModuleNotFoundError", msg, name_value, CVM_UNBOUND);
    cvm_decref(vm, name_value);
}

__attribute__((noinline, cold)) void cvm_module_missing_name(CvmVM *vm, const char *name, uint32_t len) {
    char msg[256];
    snprintf(msg, sizeof(msg), "No module named '%.*s'",
             (int)(len < 200U ? len : 200U), name);
    cvm_module_missing_name_msg(vm, name, len, msg);
}

__attribute__((noinline, cold)) void cvm_module_missing_value(CvmVM *vm, CvmValue name, const char *msg) {
    cvm_set_import_exception(vm, "ModuleNotFoundError", msg, name, CVM_UNBOUND);
}

__attribute__((noinline, cold)) void cvm_module_import_from_error(CvmVM *vm, CvmValue mod, CvmValue mod_name, CvmValue sym) {
    CvmValue kfile = cvm_string_new(vm, "__file__", 8);
    CvmValue file = cvm_getattr(vm, mod, kfile);
    cvm_decref(vm, kfile);
    if (file == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        file = CVM_NONE;
    }
    if (vm->exc_pending) cvm_clear_exception(vm);

    char ntmp[8], stmp[8], ftmp[8];
    const char *np = NULL, *sp = NULL, *fp = NULL;
    uint32_t nl = 0, sl = 0, fl = 0;
    bool have_name = mod_name != CVM_UNBOUND && mod_name != CVM_NONE &&
                     cvm_str_view(mod_name, ntmp, &np, &nl);
    bool have_sym = cvm_str_view(sym, stmp, &sp, &sl);
    bool have_file = file != CVM_NONE && file != CVM_UNBOUND &&
                     cvm_str_view(file, ftmp, &fp, &fl) && fl > 0;
    char msg[384];
    if (have_name && have_sym && have_file) {
        snprintf(msg, sizeof(msg), "cannot import name '%.*s' from '%.*s' (%.*s)",
                 (int)(sl < 80U ? sl : 80U), sp,
                 (int)(nl < 100U ? nl : 100U), np,
                 (int)(fl < 150U ? fl : 150U), fp);
    } else if (have_name && have_sym) {
        snprintf(msg, sizeof(msg), "cannot import name '%.*s' from '%.*s'",
                 (int)(sl < 80U ? sl : 80U), sp,
                 (int)(nl < 100U ? nl : 100U), np);
    } else if (have_sym) {
        snprintf(msg, sizeof(msg), "cannot import name '%.*s'", (int)(sl < 100U ? sl : 100U), sp);
    } else {
        snprintf(msg, sizeof(msg), "cannot import name");
    }
    CvmValue name_value = have_name ? mod_name : CVM_UNBOUND;
    CvmValue path_value = have_file ? file : CVM_UNBOUND;
    cvm_set_import_exception(vm, "ImportError", msg, name_value, path_value);
    if (file != CVM_NONE && file != CVM_UNBOUND) cvm_decref(vm, file);
}

__attribute__((noinline, cold)) static void cvm_exc_set_dict_value(CvmVM *vm, CvmException *exc, const char *key, CvmValue value) {
    if (exc->dict == NULL) exc->dict = cvm_dict_new(vm, 4);
    CvmValue k = cvm_string_new(vm, key, (uint32_t)strlen(key));
    cvm_dict_set(vm, exc->dict, k, value);
    cvm_decref(vm, k);
}

__attribute__((noinline, cold)) static CvmException *cvm_import_exception_new_values(CvmVM *vm, CvmType *cls,
                                                                                     const CvmValue *args, uint32_t argc,
                                                                                     CvmValue msg, bool has_msg,
                                                                                     CvmValue name, CvmValue path) {
    CvmTuple *arg_tup = cvm_tuple_new(vm, argc);
    for (uint32_t i = 0; i < argc; i++) {
        cvm_incref(args[i]);
        arg_tup->items[i] = args[i];
    }
    CvmException *exc = cvm_exception_new(vm, cls, arg_tup);
    cvm_decref(vm, cvm_from_obj(arg_tup));

    cvm_exc_set_dict_value(vm, exc, "msg", has_msg ? msg : CVM_NONE);
    cvm_exc_set_dict_value(vm, exc, "name", name == CVM_UNBOUND ? CVM_NONE : name);
    cvm_exc_set_dict_value(vm, exc, "path", path == CVM_UNBOUND ? CVM_NONE : path);
    return exc;
}

__attribute__((noinline, cold)) CvmValue cvm_import_error_new(CvmVM *vm, CvmType *cls, const CvmValue *args,
                                                              uint32_t argc, CvmDict *kwargs) {
    CvmValue name = CVM_UNBOUND;
    CvmValue path = CVM_UNBOUND;
    if (kwargs != NULL && kwargs->keys != NULL) {
        for (uint32_t i = 0; i < kwargs->keys->dk_nentries; i++) {
            CvmDictKeyEntry *entry = &kwargs->keys->dk_entries[i];
            if (entry->key == CVM_UNBOUND) continue;
            CvmValue value = kwargs->values != NULL ? kwargs->values[i] : entry->val;
            if (ext_val_eq_cstr(entry->key, "name")) {
                name = value;
            } else if (ext_val_eq_cstr(entry->key, "path")) {
                path = value;
            } else {
                char key_tmp[8];
                const char *key_ptr = NULL;
                uint32_t key_len = 0;
                if (cvm_str_view(entry->key, key_tmp, &key_ptr, &key_len)) {
                    char message[192];
                    snprintf(message, sizeof(message),
                             "ImportError() got an unexpected keyword argument '%.*s'",
                             (int)(key_len < 120U ? key_len : 120U), key_ptr);
                    cvm_set_exception(vm, "TypeError", message);
                } else {
                    cvm_set_exception(vm, "TypeError",
                                      "ImportError() got an unexpected keyword argument");
                }
                return CVM_UNBOUND;
            }
        }
    }
    bool has_msg = argc == 1;
    CvmValue msg = has_msg ? args[0] : CVM_NONE;
    return cvm_from_obj(cvm_import_exception_new_values(vm, cls, args, argc,
                                                         msg, has_msg, name, path));
}

__attribute__((noinline, cold)) void cvm_set_import_exception(CvmVM *vm, const char *exc_type, const char *msg,
                                                              CvmValue name, CvmValue path) {
    CvmType *tp = cvm_exc_type_by_name(vm, exc_type);
    if (tp == NULL) {
        cvm_set_exception(vm, exc_type, msg);
        return;
    }
    CvmValue msg_value = CVM_NONE;
    if (msg != NULL) msg_value = cvm_string_new(vm, msg, (uint32_t)strlen(msg));
    bool has_msg = msg != NULL;
    CvmException *exc = cvm_import_exception_new_values(vm, tp, &msg_value,
                                                         has_msg ? 1U : 0U,
                                                         msg_value, has_msg, name, path);
    if (msg != NULL) cvm_decref(vm, msg_value);
    if (vm->active_exc != CVM_UNBOUND && vm->active_exc != CVM_NONE) {
        cvm_incref(vm->active_exc);
        cvm_decref(vm, exc->context);
        exc->context = vm->active_exc;
    }
    cvm_set_exception_val(vm, cvm_from_obj(exc), exc_type, msg != NULL ? msg : "");
}

__attribute__((noinline, cold)) CvmValue cvm_bytes_from_proxy(CvmVM *vm, CvmValue arg, bool as_ba) {
    CvmValue bv = cvm_proxy_tobytes(vm, (CvmGoProxy *)cvm_as_obj(arg));
    if (bv == CVM_UNBOUND) return CVM_UNBOUND;
    if (bv == CVM_NOT_IMPL) return CVM_NOT_IMPL;
    if (!as_ba) return bv;
    const uint8_t *bp = NULL;
    uint32_t blen = 0;
    if (cvm_bytes_view(bv, &bp, &blen)) {
        CvmValue res = cvm_from_obj(cvm_bytearray_new(vm, bp, blen));
        cvm_decref(vm, bv);
        return res;
    }
    cvm_decref(vm, bv);
    return CVM_NOT_IMPL;
}

__attribute__((noinline, cold)) static CvmValue ext_type_m_base_get(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    (void)kwargs;
    if (argc != 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_TYPE) {
        cvm_set_exception(vm, "TypeError", "descriptor '__base__' requires a 'type' object");
        return CVM_UNBOUND;
    }
    CvmType *tp = (CvmType *)cvm_as_obj(args[0]);
    if (tp->base != NULL) {
        cvm_incref(cvm_from_obj(tp->base));
        return cvm_from_obj(tp->base);
    }
    if (tp->bases != NULL && tp->bases->len > 0) {
        CvmValue bv = tp->bases->items[0];
        cvm_incref(bv);
        return bv;
    }
    return CVM_NONE;
}

__attribute__((noinline, cold)) void cvm_typing_register_builtins(CvmVM *vm) {
    cvm_typing_init_types(vm);
    if (vm->builtins == NULL) return;
    if (vm->type_type != NULL) {
        CvmValue kb = cvm_string_new(vm, "__base__", 8);
        CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, ext_type_m_base_get, kb);
        CvmProperty *pr = cvm_property_new(vm, cvm_from_obj(bf), CVM_NONE, CVM_NONE, CVM_NONE);
        cvm_dict_set(vm, vm->type_type->dict, kb, cvm_from_obj(pr));
        cvm_decref(vm, cvm_from_obj(pr));
        cvm_decref(vm, cvm_from_obj(bf));
        cvm_decref(vm, kb);
    }
    if (vm->type_typing_typevar != NULL) {
        CvmValue k = cvm_string_new(vm, "TypeVar", 7);
        CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, cvm_builtin_typevar_ctor, k);
        cvm_dict_set(vm, vm->builtins, k, cvm_from_obj(bf));
        cvm_decref(vm, cvm_from_obj(bf));
        cvm_decref(vm, k);
    }
    struct { const char *name; uint32_t len; CvmType *tp; } entries[] = {
        {"TypeVarTuple", 12, vm->type_typing_typevartuple},
        {"ParamSpec", 9, vm->type_typing_paramspec},
        {"TypeAliasType", 13, vm->type_typing_typealias},
    };
    for (size_t i = 0; i < sizeof(entries) / sizeof(entries[0]); i++) {
        if (entries[i].tp == NULL) continue;
        CvmValue k = cvm_string_new(vm, entries[i].name, entries[i].len);
        cvm_dict_set(vm, vm->builtins, k, cvm_from_obj(entries[i].tp));
        cvm_decref(vm, k);
    }
}

static void ext_typing_set_attr_cstr(CvmVM *vm, CvmValue obj, const char *name, CvmValue val) {
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    cvm_setattr(vm, obj, k, val);
    cvm_decref(vm, k);
}

static CvmValue ext_typing_caller_module(CvmVM *vm) {
    CvmDict *g = (vm->fp > 0 && vm->frames[vm->fp - 1].globals != NULL)
                     ? vm->frames[vm->fp - 1].globals
                     : vm->globals;
    if (g != NULL) {
        CvmValue k = cvm_string_new(vm, "__name__", 8);
        CvmValue mv = CVM_UNBOUND;
        bool ok = cvm_dict_get(g, k, &mv);
        cvm_decref(vm, k);
        if (ok && mv != CVM_UNBOUND) {
            char tmp[8]; const char *p = NULL; uint32_t l = 0;
            if (cvm_str_view(mv, tmp, &p, &l) && l > 0) {
                cvm_incref(mv);
                return mv;
            }
        }
    }
    return cvm_string_new(vm, "typing", 6);
}

__attribute__((noinline, cold))
__attribute__((noinline, cold)) static CvmValue typevar_ctor_impl(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw, bool allow_single) {
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "TypeVar() missing required argument 'name'");
        return CVM_UNBOUND;
    }
    char tmp[8]; const char *np = NULL; uint32_t nl = 0;
    if (!cvm_str_view(args[0], tmp, &np, &nl)) {
        cvm_set_exception(vm, "TypeError", "TypeVar() name must be a str");
        return CVM_UNBOUND;
    }
    CvmValue bound = CVM_NONE;
    bool covariant = false;
    bool contravariant = false;
    bool infer_variance = false;
    CvmValue defval = vm->typing_nodefault;
    if (kw != NULL && kw->count > 0) {
        uint32_t nk = cvm_dict_nentries(kw);
        for (uint32_t i = 0; i < nk; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(kw, i, &k, &v)) continue;
            char kt[8]; const char *kp = NULL; uint32_t kl = 0;
            if (!cvm_str_view(k, kt, &kp, &kl)) continue;
            if (kl == 5 && memcmp(kp, "bound", 5) == 0) {
                bound = v;
            } else if (kl == 9 && memcmp(kp, "covariant", 9) == 0) {
                covariant = cvm_val_truthy_full(vm, v);
                if (vm->exc_pending) return CVM_UNBOUND;
            } else if (kl == 13 && memcmp(kp, "contravariant", 13) == 0) {
                contravariant = cvm_val_truthy_full(vm, v);
                if (vm->exc_pending) return CVM_UNBOUND;
            } else if (kl == 14 && memcmp(kp, "infer_variance", 14) == 0) {
                infer_variance = cvm_val_truthy_full(vm, v);
                if (vm->exc_pending) return CVM_UNBOUND;
            } else if (kl == 7 && memcmp(kp, "default", 7) == 0) {
                defval = v;
            } else {
                cvm_set_exception(vm, "TypeError", "TypeVar() got an unexpected keyword argument");
                return CVM_UNBOUND;
            }
        }
    }
    if (covariant && contravariant) {
        cvm_set_exception(vm, "ValueError", "Bivariant types are not supported.");
        return CVM_UNBOUND;
    }
    if (infer_variance && (covariant || contravariant)) {
        cvm_set_exception(vm, "ValueError", "Variance cannot be specified with infer_variance.");
        return CVM_UNBOUND;
    }
    uint32_t ncons = argc - 1;
    if (ncons == 1 && !allow_single) {
        cvm_set_exception(vm, "TypeError", "A single constraint is not allowed");
        return CVM_UNBOUND;
    }
    if (ncons > 0 && bound != CVM_NONE) {
        cvm_set_exception(vm, "TypeError", "Constraints cannot be combined with bound=...");
        return CVM_UNBOUND;
    }

    CvmTuple *cons = cvm_tuple_new(vm, ncons);
    for (uint32_t i = 0; i < ncons; i++) {
        CvmValue c = (args[i + 1] == CVM_NONE) ? cvm_from_obj(vm->type_none) : args[i + 1];
        cvm_incref(c);
        cons->items[i] = c;
    }
    cvm_tuple_finalize_gc(vm, cons);

    CvmType *t = (CvmType *)cvm_as_obj(cls);
    CvmInstance *inst = cvm_instance_new(vm, t);
    CvmValue self = cvm_from_obj(inst);
    CvmValue mod = ext_typing_caller_module(vm);
    ext_typing_set_attr_cstr(vm, self, "__name__", args[0]);
    ext_typing_set_attr_cstr(vm, self, "__bound__", bound);
    ext_typing_set_attr_cstr(vm, self, "__constraints__", cvm_from_obj(cons));
    ext_typing_set_attr_cstr(vm, self, "__covariant__", cvm_from_bool(covariant));
    ext_typing_set_attr_cstr(vm, self, "__contravariant__", cvm_from_bool(contravariant));
    ext_typing_set_attr_cstr(vm, self, "__infer_variance__", cvm_from_bool(infer_variance));
    ext_typing_set_attr_cstr(vm, self, "__default__", defval);
    ext_typing_set_attr_cstr(vm, self, "__module__", mod);
    cvm_decref(vm, mod);
    cvm_decref(vm, cvm_from_obj(cons));
    return self;
}

__attribute__((noinline, cold)) CvmValue cvm_typevar_ctor(CvmVM *vm, CvmValue cls, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return typevar_ctor_impl(vm, cls, args, argc, kw, false);
}

__attribute__((noinline, cold)) CvmValue cvm_builtin_typevar_ctor(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return typevar_ctor_impl(vm, cvm_from_obj(vm->type_typing_typevar), args, argc, kw, true);
}

__attribute__((noinline, cold)) CvmValue cvm_matmul_proxy(CvmVM *vm, CvmValue a, CvmValue b) {
    if ((cvm_is_obj(a) && cvm_as_obj(a)->kind == CVM_OBJ_GO_PROXY) ||
        (cvm_is_obj(b) && cvm_as_obj(b)->kind == CVM_OBJ_GO_PROXY)) {
        return cvm_proxy_binop_try(vm, a, b, CVM_OP_BINARY_MATMUL, "@");
    }
    return CVM_NOT_IMPL;
}

__attribute__((noinline, cold)) void cvm_module_import_halted_error(CvmVM *vm, const char *p, uint32_t l) {
    char nbuf[160];
    const char *pre = "import of ";
    const char *post = " halted; None in sys.modules";
    uint32_t nl = l < 96U ? l : 96U;
    memcpy(nbuf, pre, 10);
    memcpy(nbuf + 10, p, nl);
    memcpy(nbuf + 10 + nl, post, strlen(post) + 1);
    cvm_module_missing_name_msg(vm, p, l, nbuf);
}

CVM_COLD_HELPER static CvmValue cvm_matmul_impl(CvmVM *vm, CvmValue a, CvmValue b) {
    CvmValue r = cvm_instance_binop(vm, a, b, "__matmul__", "__rmatmul__");
    if (r == CVM_NOT_IMPL) {
        r = cvm_matmul_proxy(vm, a, b);
    }
    return r;
}

CVM_COLD_HELPER CvmValue cvm_matmul_slow(CvmVM *vm, CvmValue a, CvmValue b) {
    CvmValue r = cvm_matmul_impl(vm, a, b);
    cvm_decref(vm, a);
    cvm_decref(vm, b);
    if (r != CVM_NOT_IMPL) return r;
    cvm_set_exception(vm, "TypeError", "unsupported operand type(s) for @");
    return CVM_UNBOUND;
}
