//go:build cvm && cgo

#include "../cvm_val.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static bool is_c_native_module(const CvmVM *vm, const char *name, uint32_t len) {
    return (len == 3 && memcmp(name, "sys", 3) == 0) ||
           (vm->go_import == NULL && len == 4 && memcmp(name, "time", 4) == 0) ||
           (len == 8 && memcmp(name, "builtins", 8) == 0);
}

static void cvm_module_link_child(CvmVM *vm, CvmValue parent, CvmValue child,
                                  const char *leaf, uint32_t leaf_len) {
    if (!cvm_is_obj(parent)) return;
    CvmValue kl = cvm_string_new(vm, leaf, leaf_len);
    if (cvm_as_obj(parent)->kind == CVM_OBJ_MODULE) {
        CvmModule *pm = (CvmModule *)cvm_as_obj(parent);
        CvmValue existing = CVM_UNBOUND;
        if (!cvm_dict_get(pm->dict, kl, &existing)) {
            cvm_dict_set(vm, pm->dict, kl, child);
        }
        cvm_decref(vm, kl);
        return;
    }
    CvmValue existing = cvm_getattr(vm, parent, kl);
    if (existing != CVM_UNBOUND) {
        cvm_decref(vm, existing);
    } else {
        if (vm->exc_pending) cvm_clear_exception(vm);
        cvm_setattr(vm, parent, kl, child);
        if (vm->exc_pending) cvm_clear_exception(vm);
    }
    cvm_decref(vm, kl);
}

static CvmValue cvm_module_path_attr(CvmVM *vm, CvmValue parent) {
    /* Read __path__ straight from a native module dict: packages always store
     * it there, and probing through a lazy Go-hosted module's PEP 562
     * __getattr__ would cost a CGO crossing for every non-package fromlist. */
    if (cvm_is_obj(parent) && cvm_as_obj(parent)->kind == CVM_OBJ_MODULE) {
        CvmModule *pm = (CvmModule *)cvm_as_obj(parent);
        CvmValue kp = cvm_string_new_ascii(vm, "__path__", 8);
        CvmValue pv = CVM_UNBOUND;
        bool found = cvm_dict_get(pm->dict, kp, &pv);
        cvm_decref(vm, kp);
        if (!found || pv == CVM_NONE) return CVM_NONE;
        cvm_incref(pv);
        return pv;
    }
    CvmValue kp = cvm_string_new_ascii(vm, "__path__", 8);
    CvmValue pv = cvm_getattr(vm, parent, kp);
    cvm_decref(vm, kp);
    if (pv == CVM_UNBOUND) {
        if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") == 0) {
            cvm_clear_exception(vm);
        }
        return CVM_NONE;
    }
    if (pv == CVM_NONE) return CVM_NONE;
    return pv;
}

__attribute__((noinline))
static int cvm_meta_path_exec_loader(CvmVM *vm, CvmValue name, CvmValue spec,
                                     CvmValue loader, CvmValue *out_mod) {
    /* Prefer create_module/exec_module (PEP 451) when present. */
    CvmValue kem = cvm_string_new_ascii(vm, "exec_module", 11);
    CvmValue em = cvm_getattr(vm, loader, kem);
    cvm_decref(vm, kem);
    if (em != CVM_UNBOUND && em != CVM_NONE) {
        CvmValue modv = CVM_UNBOUND;
        CvmValue kcm = cvm_string_new_ascii(vm, "create_module", 13);
        CvmValue cm = cvm_getattr(vm, loader, kcm);
        cvm_decref(vm, kcm);
        if (cm != CVM_UNBOUND && cm != CVM_NONE) {
            CvmValue ca[1] = { spec };
            modv = cvm_call_value(vm, cm, ca, 1, NULL);
            cvm_decref(vm, cm);
            if (modv == CVM_UNBOUND) {
                cvm_decref(vm, em);
                return vm->exc_pending ? -1 : 0;
            }
            if (modv == CVM_NONE) {
                cvm_decref(vm, modv);
                modv = CVM_UNBOUND;
            }
        } else if (vm->exc_pending) {
            cvm_clear_exception(vm);
        }
        if (modv == CVM_UNBOUND) {
            CvmModule *nm = cvm_module_new(vm, name);
            modv = cvm_from_obj(nm);
        } else if (!cvm_is_obj(modv) || cvm_as_obj(modv)->kind != CVM_OBJ_MODULE) {
            cvm_decref(vm, modv);
            cvm_decref(vm, em);
            cvm_set_exception(vm, "ImportError", "loader returned a non-module object");
            return -1;
        }
        CvmModule *m = (CvmModule *)cvm_as_obj(modv);
        CvmValue kname = cvm_string_new_ascii(vm, "__name__", 8);
        cvm_dict_set(vm, m->dict, kname, name);
        cvm_decref(vm, kname);
        CvmValue kldr = cvm_string_new_ascii(vm, "__loader__", 10);
        cvm_dict_set(vm, m->dict, kldr, loader);
        cvm_decref(vm, kldr);
        CvmValue kspec = cvm_string_new_ascii(vm, "__spec__", 8);
        cvm_dict_set(vm, m->dict, kspec, spec);
        cvm_decref(vm, kspec);
        CvmValue kbi = cvm_string_new_ascii(vm, "__builtins__", 12);
        cvm_dict_set(vm, m->dict, kbi, cvm_from_obj(vm->builtins));
        cvm_decref(vm, kbi);
        /* Mirror importlib._init_module_attrs so rewritten pure-Python
         * modules have __file__, __package__ and package __path__. */
        CvmValue korigin = cvm_string_new_ascii(vm, "origin", 6);
        CvmValue origin = cvm_getattr(vm, spec, korigin);
        cvm_decref(vm, korigin);
        if (origin != CVM_UNBOUND && origin != CVM_NONE) {
            char otmp[8];
            const char *op = NULL;
            uint32_t ol = 0;
            if (cvm_str_view(origin, otmp, &op, &ol)) {
                CvmValue kfile = cvm_string_new_ascii(vm, "__file__", 8);
                cvm_dict_set(vm, m->dict, kfile, origin);
                cvm_decref(vm, kfile);
            }
        }
        if (origin == CVM_UNBOUND && vm->exc_pending) cvm_clear_exception(vm);
        CvmValue ksl = cvm_string_new_ascii(vm, "submodule_search_locations", 26);
        CvmValue sl = cvm_getattr(vm, spec, ksl);
        cvm_decref(vm, ksl);
        bool is_pkg = false;
        if (sl != CVM_UNBOUND && sl != CVM_NONE) {
            is_pkg = true;
            if (cvm_is_obj(sl) && cvm_as_obj(sl)->kind == CVM_OBJ_LIST) {
                CvmList *src = (CvmList *)cvm_as_obj(sl);
                CvmList *dst = cvm_list_new(vm, src->len);
                for (uint32_t si = 0; si < src->len; si++) {
                    cvm_list_append(vm, dst, src->items[si]);
                }
                CvmValue kpath = cvm_string_new_ascii(vm, "__path__", 8);
                cvm_dict_set(vm, m->dict, kpath, cvm_from_obj(dst));
                cvm_decref(vm, kpath);
                cvm_decref(vm, cvm_from_obj(dst));
            }
        }
        if (sl != CVM_UNBOUND) cvm_decref(vm, sl);
        else if (vm->exc_pending) cvm_clear_exception(vm);
        {
            char pkgbuf[256];
            char ntmp[8];
            const char *np = NULL;
            uint32_t nl = 0;
            bool have_name = cvm_str_view(name, ntmp, &np, &nl);
            const char *pkg = "";
            uint32_t pkg_len = 0;
            if (have_name) {
                uint32_t lim = nl < 200U ? nl : 200U;
                memcpy(pkgbuf, np, lim);
                pkgbuf[lim] = '\0';
                if (is_pkg) {
                    pkg = pkgbuf;
                    pkg_len = lim;
                } else {
                    char *dotp = strrchr(pkgbuf, '.');
                    if (dotp != NULL) {
                        *dotp = '\0';
                        pkg = pkgbuf;
                        pkg_len = (uint32_t)(dotp - pkgbuf);
                    }
                }
            }
            CvmValue kpkg = cvm_string_new_ascii(vm, "__package__", 11);
            CvmValue pkgv = cvm_string_new(vm, pkg, pkg_len);
            cvm_dict_set(vm, m->dict, kpkg, pkgv);
            cvm_decref(vm, pkgv);
            cvm_decref(vm, kpkg);
        }
        cvm_dict_set(vm, vm->modules, name, modv);
        /* Go-proxy source loaders cannot execute a CVM module directly;
         * execute the origin file in CvmVM instead (pytest hooks and
         * custom finders returning spec_from_file_location specs). */
        bool loader_go_backed = cvm_is_obj(loader) &&
            (cvm_as_obj(loader)->kind == CVM_OBJ_GO_PROXY ||
             (cvm_as_obj(loader)->kind == CVM_OBJ_INSTANCE &&
              ((CvmInstance *)cvm_as_obj(loader))->base_val != CVM_UNBOUND &&
              cvm_is_obj(((CvmInstance *)cvm_as_obj(loader))->base_val) &&
              cvm_as_obj(((CvmInstance *)cvm_as_obj(loader))->base_val)->kind == CVM_OBJ_GO_PROXY));
        if (loader_go_backed &&
            vm->go_exec_module_file != NULL && origin != CVM_UNBOUND && origin != CVM_NONE) {
            int frc = vm->go_exec_module_file(vm->vm_id, modv, origin, loader);
            if (frc > 0) {
                if (origin != CVM_UNBOUND) cvm_decref(vm, origin);
                cvm_decref(vm, em);
                *out_mod = modv;
                return 1;
            }
            if (frc < 0) {
                if (origin != CVM_UNBOUND) cvm_decref(vm, origin);
                cvm_decref(vm, em);
                cvm_dict_del(vm, vm->modules, name);
                cvm_decref(vm, modv);
                return -1;
            }
        }
        CvmValue ea[1] = { modv };
        CvmValue er = cvm_call_value(vm, em, ea, 1, NULL);
        if (origin != CVM_UNBOUND) cvm_decref(vm, origin);
        cvm_decref(vm, em);
        if (er == CVM_UNBOUND) {
            cvm_dict_del(vm, vm->modules, name);
            cvm_decref(vm, modv);
            return -1;
        }
        cvm_decref(vm, er);
        *out_mod = modv;
        return 1;
    }
    if (vm->exc_pending) cvm_clear_exception(vm);
    CvmValue klm = cvm_string_new_ascii(vm, "load_module", 11);
    CvmValue lm = cvm_getattr(vm, loader, klm);
    cvm_decref(vm, klm);
    if (lm != CVM_UNBOUND && lm != CVM_NONE) {
        CvmValue la[1] = { name };
        CvmValue modv = cvm_call_value(vm, lm, la, 1, NULL);
        cvm_decref(vm, lm);
        if (modv == CVM_UNBOUND) {
            return vm->exc_pending ? -1 : 0;
        }
        if (modv == CVM_NONE) {
            CvmValue cached = CVM_UNBOUND;
            if (!cvm_dict_get(vm->modules, name, &cached) || cached == CVM_NONE) {
                cvm_decref(vm, modv);
                cvm_set_exception(vm, "ImportError", "loader did not return a module");
                return -1;
            }
            cvm_incref(cached);
            cvm_decref(vm, modv);
            modv = cached;
        }
        cvm_dict_set(vm, vm->modules, name, modv);
        *out_mod = modv;
        return 1;
    }
    if (vm->exc_pending) cvm_clear_exception(vm);
    return 0;
}

__attribute__((noinline))
static int cvm_meta_path_import(CvmVM *vm, CvmValue name, CvmValue path_arg, CvmValue *out_mod) {
    *out_mod = CVM_UNBOUND;
    if (vm->modules == NULL) return 0;
    CvmValue ksys = cvm_string_new_ascii(vm, "sys", 3);
    CvmValue sysv = CVM_UNBOUND;
    bool has_sys = cvm_dict_get(vm->modules, ksys, &sysv);
    cvm_decref(vm, ksys);
    if (!has_sys || !cvm_is_obj(sysv) || cvm_as_obj(sysv)->kind != CVM_OBJ_MODULE) {
        return 0;
    }
    CvmModule *sm = (CvmModule *)cvm_as_obj(sysv);
    if (sm->dict == NULL) return 0;
    CvmValue kmp = cvm_string_new_ascii(vm, "meta_path", 9);
    CvmValue mp = CVM_UNBOUND;
    bool has_mp = cvm_dict_get(sm->dict, kmp, &mp);
    cvm_decref(vm, kmp);
    if (!has_mp || !cvm_is_obj(mp) || cvm_as_obj(mp)->kind != CVM_OBJ_LIST) {
        return 0;
    }
    CvmList *mlist = (CvmList *)cvm_as_obj(mp);
    uint32_t count = mlist->len;
    bool any_custom = false;
    for (uint32_t i = 0; i < count; i++) {
        CvmValue f = mlist->items[i];
        if (!cvm_is_obj(f)) continue;
        if (cvm_as_obj(f)->kind == CVM_OBJ_GO_PROXY) continue;
        any_custom = true;
        break;
    }
    if (!any_custom) return 0;
    CvmValue *finders = NULL;
    if (count > 0) {
        finders = (CvmValue *)malloc((size_t)count * sizeof(CvmValue));
        if (finders == NULL) abort();
        for (uint32_t i = 0; i < count; i++) {
            finders[i] = mlist->items[i];
            cvm_incref(finders[i]);
        }
    }
    int result = 0;
    for (uint32_t i = 0; i < count; i++) {
        CvmValue finder = finders[i];
        if (!cvm_is_obj(finder)) continue;
        /* Default Go-host meta_path finders are native importers handled
         * below; skip them without a proxy crossing. */
        if (cvm_as_obj(finder)->kind == CVM_OBJ_GO_PROXY) continue;
        bool skip = false;
        {
            CvmValue kn = cvm_string_new_ascii(vm, "__name__", 8);
            CvmValue nv = cvm_getattr(vm, finder, kn);
            cvm_decref(vm, kn);
            if (nv != CVM_UNBOUND) {
                char tmp[8];
                const char *np = NULL;
                uint32_t nl = 0;
                if (cvm_str_view(nv, tmp, &np, &nl)) {
                    if ((nl == 15 && memcmp(np, "BuiltinImporter", 15) == 0) ||
                        (nl == 14 && memcmp(np, "FrozenImporter", 14) == 0) ||
                        (nl == 10 && memcmp(np, "PathFinder", 10) == 0)) {
                        skip = true;
                    }
                }
                cvm_decref(vm, nv);
            } else if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") == 0) {
                cvm_clear_exception(vm);
            }
        }
        if (skip) continue;
        CvmValue kfs = cvm_string_new_ascii(vm, "find_spec", 9);
        CvmValue fs = cvm_getattr(vm, finder, kfs);
        cvm_decref(vm, kfs);
        if (fs != CVM_UNBOUND && fs != CVM_NONE) {
            CvmValue fa[3] = { name, path_arg, CVM_NONE };
            CvmValue spec = cvm_call_value(vm, fs, fa, 3, NULL);
            cvm_decref(vm, fs);
            if (spec == CVM_UNBOUND) {
                if (vm->exc_pending) { result = -1; break; }
                continue;
            }
            if (spec == CVM_NONE) { cvm_decref(vm, spec); continue; }
            CvmValue kld = cvm_string_new_ascii(vm, "loader", 6);
            CvmValue loader = cvm_getattr(vm, spec, kld);
            cvm_decref(vm, kld);
            int rc = 0;
            if (loader != CVM_UNBOUND && loader != CVM_NONE) {
                rc = cvm_meta_path_exec_loader(vm, name, spec, loader, out_mod);
            } else if (vm->exc_pending) {
                cvm_clear_exception(vm);
            }
            if (loader != CVM_UNBOUND) cvm_decref(vm, loader);
            cvm_decref(vm, spec);
            if (rc != 0) { result = rc; break; }
            continue;
        }
        if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") == 0) {
            cvm_clear_exception(vm);
        } else if (vm->exc_pending) {
            result = -1;
            break;
        }
        CvmValue kfm = cvm_string_new_ascii(vm, "find_module", 11);
        CvmValue fm = cvm_getattr(vm, finder, kfm);
        cvm_decref(vm, kfm);
        if (fm != CVM_UNBOUND && fm != CVM_NONE) {
            CvmValue ma[2] = { name, path_arg };
            CvmValue loader = cvm_call_value(vm, fm, ma, 2, NULL);
            cvm_decref(vm, fm);
            if (loader == CVM_UNBOUND) {
                if (vm->exc_pending) { result = -1; break; }
                continue;
            }
            if (loader == CVM_NONE) { cvm_decref(vm, loader); continue; }
            int rc = cvm_meta_path_exec_loader(vm, name, CVM_NONE, loader, out_mod);
            cvm_decref(vm, loader);
            if (rc != 0) { result = rc; break; }
            continue;
        }
        if (vm->exc_pending) cvm_clear_exception(vm);
    }
    for (uint32_t i = 0; i < count; i++) {
        cvm_decref(vm, finders[i]);
    }
    free(finders);
    if (result == 0 && *out_mod == CVM_UNBOUND && vm->exc_pending) {
        /* Preserve finder-raised exceptions. */
        return -1;
    }
    return result;
}

static CvmModule *ensure_builtins_module(CvmVM *vm) {
    CvmValue nv = cvm_string_new(vm, "builtins", 8);
    CvmValue existing = CVM_UNBOUND;
    if (cvm_dict_get(vm->modules, nv, &existing) && cvm_is_obj(existing) &&
        cvm_as_obj(existing)->kind == CVM_OBJ_MODULE) {
        cvm_incref(existing);
        cvm_decref(vm, nv);
        return (CvmModule *)cvm_as_obj(existing);
    }
    CvmModule *m = cvm_module_new(vm, nv);
    /* Point builtins.__dict__ directly at vm->builtins so mutations stay in sync. */
    if (m->dict != NULL) {
        cvm_decref(vm, cvm_from_obj(m->dict));
    }
    cvm_incref(cvm_from_obj(vm->builtins));
    m->dict = vm->builtins;
    cvm_dict_set(vm, vm->modules, nv, cvm_from_obj(m));
    cvm_decref(vm, nv);
    return m;
}

/* Pure cache-hit fast path for relative imports (level > 0, non-empty name).
 * Returns CVM_UNBOUND without setting an exception on any miss, None entry,
 * missing/non-str package metadata, or level beyond top-level so vm->go_import
 * retains exact error messages and edge-case semantics. */
__attribute__((noinline))
static CvmValue cvm_import_relative_cached(CvmVM *vm, const char *p, uint32_t l,
                                           uint8_t level, bool return_leaf, CvmDict *globals) {
    if (globals == NULL || level == 0 || l == 0) {
        return CVM_UNBOUND;
    }

    char btmp[8];
    const char *base_p = NULL;
    uint32_t base_l = 0;

    CvmValue k_pkg = cvm_string_new(vm, "__package__", 11);
    CvmValue pkg_v = CVM_UNBOUND;
    bool has_pkg = cvm_dict_get(globals, k_pkg, &pkg_v);
    cvm_decref(vm, k_pkg);
    if (has_pkg && cvm_str_view(pkg_v, btmp, &base_p, &base_l) && base_l > 0) {
        /* use __package__ */
    } else {
        base_p = NULL;
        base_l = 0;
        CvmValue k_name = cvm_string_new(vm, "__name__", 8);
        CvmValue name_v = CVM_UNBOUND;
        bool has_name = cvm_dict_get(globals, k_name, &name_v);
        cvm_decref(vm, k_name);
        if (!has_name || !cvm_str_view(name_v, btmp, &base_p, &base_l) || base_l == 0) {
            return CVM_UNBOUND;
        }
        CvmValue k_path = cvm_string_new(vm, "__path__", 8);
        CvmValue path_v = CVM_UNBOUND;
        bool has_path = cvm_dict_get(globals, k_path, &path_v);
        cvm_decref(vm, k_path);
        if (!has_path) {
            /* Non-package module: strip last component after '.'. */
            uint32_t last_dot = base_l;
            for (uint32_t i = base_l; i > 0; i--) {
                if (base_p[i - 1U] == '.') {
                    last_dot = i - 1U;
                    break;
                }
            }
            if (last_dot == base_l || last_dot == 0) {
                return CVM_UNBOUND;
            }
            base_l = last_dot;
        }
    }

    /* Walk up (level - 1) dot-separated components from base_pkg. */
    uint32_t steps = (uint32_t)level - 1U;
    uint32_t eff_l = base_l;
    while (steps > 0) {
        uint32_t dot_pos = eff_l;
        for (uint32_t i = eff_l; i > 0; i--) {
            if (base_p[i - 1U] == '.') {
                dot_pos = i - 1U;
                break;
            }
        }
        if (dot_pos == eff_l || dot_pos == 0) {
            return CVM_UNBOUND;
        }
        eff_l = dot_pos;
        steps--;
    }

    uint32_t canon_l = eff_l + 1U + l;
    if (canon_l >= 256U) {
        return CVM_UNBOUND;
    }
    char canon_buf[256];
    memcpy(canon_buf, base_p, eff_l);
    canon_buf[eff_l] = '.';
    memcpy(canon_buf + eff_l + 1U, p, l);

    CvmValue canon_key = cvm_string_new(vm, canon_buf, canon_l);
    CvmValue cached = CVM_UNBOUND;
    bool found = cvm_dict_get(vm->modules, canon_key, &cached);
    cvm_decref(vm, canon_key);
    if (!found || cached == CVM_NONE) {
        return CVM_UNBOUND;
    }

    if (return_leaf) {
        cvm_incref(cached);
        return cached;
    }
    const char *dot = (const char *)memchr(canon_buf, '.', canon_l);
    if (dot == NULL) {
        cvm_incref(cached);
        return cached;
    }
    uint32_t top_len = (uint32_t)(dot - canon_buf);
    CvmValue top_key = cvm_string_new(vm, canon_buf, top_len);
    CvmValue top_mod = CVM_UNBOUND;
    bool ok_top = cvm_dict_get(vm->modules, top_key, &top_mod);
    cvm_decref(vm, top_key);
    if (ok_top && top_mod != CVM_NONE) {
        cvm_incref(top_mod);
        return top_mod;
    }
    return CVM_UNBOUND;
}

/* C-native sys.modules fast path: 0 CGO crossings on cache hits. */
CvmValue cvm_import_name_ex(CvmVM *vm, CvmValue name, uint8_t level, bool return_leaf, CvmDict *globals) {
    char tmp[8];
    const char *p = NULL;
    uint32_t l = 0;
    if (!cvm_str_view(name, tmp, &p, &l)) {
        cvm_set_exception(vm, "ImportError", "module name must be str");
        return CVM_UNBOUND;
    }
    if (memchr(p, '/', l) != NULL) {
        char msg[256];
        snprintf(msg, sizeof(msg), "No module named '%.*s'",
                 (int)(l < 200U ? l : 200U), p);
        cvm_set_exception(vm, "ModuleNotFoundError", msg);
        return CVM_UNBOUND;
    }

    if (level > 0 && l > 0 && globals != NULL) {
        CvmValue rel = cvm_import_relative_cached(vm, p, l, level, return_leaf, globals);
        if (rel != CVM_UNBOUND) {
            return rel;
        }
    }

    if (level == 0 && l > 0) {
        /* 1. Fast path: exact match in vm->modules (0 CGO crossings). */
        CvmValue cached = CVM_UNBOUND;
        if (cvm_dict_get(vm->modules, name, &cached)) {
            if (cached == CVM_NONE) {
                char nbuf[160];
                const char *pre = "import of ";
                const char *post = " halted; None in sys.modules";
                uint32_t nl = l < 96U ? l : 96U;
                memcpy(nbuf, pre, 10);
                memcpy(nbuf + 10, p, nl);
                memcpy(nbuf + 10 + nl, post, strlen(post) + 1);
                cvm_set_exception(vm, "ModuleNotFoundError", nbuf);
                return CVM_UNBOUND;
            }
            if (return_leaf) {
                cvm_incref(cached);
                return cached;
            }
            const char *dot = (const char *)memchr(p, '.', l);
            if (dot == NULL) {
                cvm_incref(cached);
                return cached;
            }
            uint32_t top_len = (uint32_t)(dot - p);
            CvmValue top_key = cvm_string_new(vm, p, top_len);
            CvmValue top_mod = CVM_UNBOUND;
            bool ok = cvm_dict_get(vm->modules, top_key, &top_mod);
            cvm_decref(vm, top_key);
            if (ok) {
                cvm_incref(top_mod);
                return top_mod;
            }
            cvm_incref(cached);
            return cached;
        }

        /* 2. Built-in C-native modules (sys, time, builtins). */
        if (is_c_native_module(vm, p, l)) {
            if (l == 8 && memcmp(p, "builtins", 8) == 0) {
                return cvm_from_obj(ensure_builtins_module(vm));
            }
            return cvm_import_name(vm, name);
        }
    }

    /* 2b. Custom sys.meta_path finders on cache miss, for every missing
     * dotted component (top-level and submodules). Default Go-proxy finders
     * are skipped in C so ordinary imports add zero CGO crossings. */
    if (level == 0 && l > 0 && vm->go_import != NULL) {
        uint32_t comp_start = 0;
        while (comp_start < l) {
            uint32_t comp_end = comp_start;
            while (comp_end < l && p[comp_end] != '.') comp_end++;
            CvmValue curr_name = cvm_string_new(vm, p, comp_end);
            CvmValue cached_curr = CVM_UNBOUND;
            if (cvm_dict_get(vm->modules, curr_name, &cached_curr)) {
                cvm_decref(vm, curr_name);
                if (cached_curr == CVM_NONE) break;
                comp_start = comp_end + 1U;
                continue;
            }
            CvmValue parent = CVM_UNBOUND;
            CvmValue path_arg = CVM_NONE;
            bool path_owned = false;
            if (comp_start > 0) {
                CvmValue parent_name = cvm_string_new(vm, p, comp_start - 1U);
                CvmValue pv = CVM_UNBOUND;
                if (cvm_dict_get(vm->modules, parent_name, &pv) && pv != CVM_NONE) {
                    cvm_incref(pv);
                    parent = pv;
                }
                cvm_decref(vm, parent_name);
                if (parent != CVM_UNBOUND) {
                    path_arg = cvm_module_path_attr(vm, parent);
                    path_owned = (path_arg != CVM_NONE);
                }
            }
            CvmValue handled = CVM_UNBOUND;
            int mrc = cvm_meta_path_import(vm, curr_name, path_arg, &handled);
            if (path_owned) cvm_decref(vm, path_arg);
            if (mrc < 0) {
                if (parent != CVM_UNBOUND) cvm_decref(vm, parent);
                cvm_decref(vm, curr_name);
                return CVM_UNBOUND;
            }
            if (mrc == 0) {
                if (parent != CVM_UNBOUND) cvm_decref(vm, parent);
                cvm_decref(vm, curr_name);
                break;
            }
            if (parent != CVM_UNBOUND) {
                cvm_module_link_child(vm, parent, handled, p + comp_start, comp_end - comp_start);
            }
            if (comp_end == l) {
                if (parent != CVM_UNBOUND) cvm_decref(vm, parent);
                cvm_decref(vm, curr_name);
                if (return_leaf) return handled;
                uint32_t top_len = 0;
                while (top_len < l && p[top_len] != '.') top_len++;
                if (top_len == l) return handled;
                cvm_decref(vm, handled);
                CvmValue top_key = cvm_string_new(vm, p, top_len);
                CvmValue top_mod = CVM_UNBOUND;
                bool ok = cvm_dict_get(vm->modules, top_key, &top_mod);
                cvm_decref(vm, top_key);
                if (ok) {
                    cvm_incref(top_mod);
                    return top_mod;
                }
                cvm_set_exception(vm, "ImportError", "top-level package not found");
                return CVM_UNBOUND;
            }
            if (parent != CVM_UNBOUND) cvm_decref(vm, parent);
            cvm_decref(vm, handled);
            cvm_decref(vm, curr_name);
            comp_start = comp_end + 1U;
        }
    }

    /* 3. Cache miss: delegate to Go import loader (sys.path, .venv, embedded Lib/, .fyc v14, Go extensions). */
    if (vm->go_import != NULL) {
        CvmValue out = CVM_UNBOUND;
        int rc = vm->go_import(vm->vm_id, name, level, return_leaf ? 1U : 0U, globals, &out);
        if (rc != 0) {
            if (!vm->exc_pending) {
                cvm_set_exception(vm, "ModuleNotFoundError", "No module named");
            }
            return CVM_UNBOUND;
        }
        return out;
    }

    return cvm_import_name(vm, name);
}

/* Native CVM-bound get_resource_reader for Go-host SourceFileLoader
 * instances. The Go-host implementation imports importlib.resources.readers
 * in the Go host VM, yielding a pathlib.Path from a duplicate module graph
 * (certifi/importlib.resources singledispatch breaks on class identity).
 * Instantiating the CVM-loaded FileReader keeps everything in CVM modules. */
__attribute__((noinline))
static CvmValue cvm_loader_get_resource_reader(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "get_resource_reader() missing loader");
        return CVM_UNBOUND;
    }
    CvmValue self = args[0];
    CvmValue modname = cvm_string_new_ascii(vm, "importlib.resources.readers", 27);
    CvmValue mod = cvm_import_name_ex(vm, modname, 0, true, NULL);
    cvm_decref(vm, modname);
    if (mod == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue k = cvm_string_new_ascii(vm, "FileReader", 10);
    CvmValue cls = cvm_getattr(vm, mod, k);
    cvm_decref(vm, k);
    cvm_decref(vm, mod);
    if (cls == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue largs[1] = { self };
    CvmValue r = cvm_call_value(vm, cls, largs, 1, NULL);
    cvm_decref(vm, cls);
    return r;
}

void cvm_module_attach_loader_reader(CvmVM *vm, CvmValue loader) {
    if (!cvm_is_obj(loader)) return;
    CvmValue k_grr = cvm_string_new_ascii(vm, "get_resource_reader", 19);
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, cvm_loader_get_resource_reader, k_grr);
    CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(bf), loader);
    cvm_setattr(vm, loader, k_grr, cvm_from_obj(bm));
    if (vm->exc_pending) cvm_clear_exception(vm);
    cvm_decref(vm, cvm_from_obj(bm));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, k_grr);
}

/* Lazily construct __spec__/__loader__/__cached__ for a module on first
 * access (importlib.resources, packaging lazy globs). Uses the already
 * loaded importlib.machinery classes; fails soft (returns false) when
 * machinery is unavailable or the module has no __file__. */
bool cvm_module_make_spec(CvmVM *vm, CvmModule *m) {
    CvmValue mach = CVM_UNBOUND;
    {
        CvmValue k = cvm_string_new(vm, "importlib.machinery", 19);
        bool ok = cvm_dict_get(vm->modules, k, &mach);
        if (ok) {
            cvm_incref(mach); /* dict_get is borrowed; own a local ref */
        } else {
            mach = cvm_import_name_ex(vm, k, 0, true, NULL);
            if (vm->exc_pending) cvm_clear_exception(vm);
        }
        cvm_decref(vm, k);
        if (mach == CVM_UNBOUND) return false;
    }
    if (!cvm_is_obj(mach) || cvm_as_obj(mach)->kind != CVM_OBJ_MODULE) {
        cvm_decref(vm, mach);
        return false;
    }
    bool made = false;
    CvmValue filev = CVM_UNBOUND;
    bool has_file = false;
    bool is_pkg = false;
    {
        CvmValue kf = cvm_string_new(vm, "__file__", 8);
        has_file = cvm_dict_get(m->dict, kf, &filev);
        if (has_file) cvm_incref(filev); /* borrowed from the module dict */
        cvm_decref(vm, kf);
        CvmValue kp2 = cvm_string_new(vm, "__path__", 8);
        CvmValue pv = CVM_UNBOUND;
        if (cvm_dict_get(m->dict, kp2, &pv)) {
            is_pkg = true; /* borrowed presence check only; do not decref */
        }
        cvm_decref(vm, kp2);
    }
    CvmValue loader = CVM_UNBOUND;
    CvmValue spec = CVM_UNBOUND;
    if (has_file) {
        CvmValue k_sfl = cvm_string_new(vm, "SourceFileLoader", 16);
        CvmValue sfl = cvm_getattr(vm, mach, k_sfl);
        cvm_decref(vm, k_sfl);
        if (sfl != CVM_UNBOUND) {
            CvmValue largs[2] = { m->name, filev };
            loader = cvm_call_value(vm, sfl, largs, 2, NULL);
            cvm_decref(vm, sfl);
            if (loader != CVM_UNBOUND) {
                CvmValue k_grr = cvm_string_new_ascii(vm, "get_resource_reader", 19);
                CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, cvm_loader_get_resource_reader, k_grr);
                CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(bf), loader);
                cvm_setattr(vm, loader, k_grr, cvm_from_obj(bm));
                if (vm->exc_pending) cvm_clear_exception(vm);
                cvm_decref(vm, cvm_from_obj(bm));
                cvm_decref(vm, cvm_from_obj(bf));
                cvm_decref(vm, k_grr);
            }
        }
        if (loader != CVM_UNBOUND) {
            CvmValue k_ms = cvm_string_new(vm, "ModuleSpec", 10);
            CvmValue ms = cvm_getattr(vm, mach, k_ms);
            cvm_decref(vm, k_ms);
            if (ms != CVM_UNBOUND) {
                CvmDict *kw = cvm_dict_new(vm, 4);
                CvmValue ko = cvm_string_new(vm, "origin", 6);
                cvm_dict_set(vm, kw, ko, filev);
                cvm_decref(vm, ko);
                CvmValue kp = cvm_string_new(vm, "is_package", 10);
                cvm_dict_set(vm, kw, kp, is_pkg ? CVM_TRUE : CVM_FALSE);
                cvm_decref(vm, kp);
                CvmValue sargs[2] = { m->name, loader };
                spec = cvm_call_value(vm, ms, sargs, 2, kw);
                cvm_decref(vm, cvm_from_obj(kw));
                cvm_decref(vm, ms);
            }
        }
    }
    if (spec != CVM_UNBOUND) {
        if (has_file && filev != CVM_NONE && filev != CVM_UNBOUND) {
            CvmValue khl = cvm_string_new_ascii(vm, "has_location", 12);
            cvm_setattr(vm, spec, khl, CVM_TRUE);
            cvm_decref(vm, khl);
            if (vm->exc_pending) cvm_clear_exception(vm);
        }
        if (is_pkg) {
            char ftmp[8];
            const char *fp = NULL;
            uint32_t fl = 0;
            CvmValue dirv = CVM_UNBOUND;
            if (cvm_str_view(filev, ftmp, &fp, &fl)) {
                const char *slash = NULL;
                for (uint32_t i = 0; i < fl; i++) {
                    if (fp[i] == '/') slash = fp + i;
                }
                if (slash != NULL) {
                    dirv = cvm_string_new(vm, fp, (uint32_t)(slash - fp));
                    if (dirv != CVM_UNBOUND && slash == fp) {
                        cvm_decref(vm, dirv);
                        dirv = cvm_string_new(vm, "/", 1);
                    }
                }
                if (dirv == CVM_UNBOUND) dirv = cvm_string_new(vm, ".", 1);
            }
            if (dirv != CVM_UNBOUND) {
                CvmList *locs = cvm_list_new(vm, 1);
                cvm_list_append(vm, locs, dirv);
                cvm_decref(vm, dirv);
                CvmValue ka = cvm_string_new(vm, "submodule_search_locations", 26);
                cvm_setattr(vm, spec, ka, cvm_from_obj(locs));
                cvm_decref(vm, ka);
                cvm_decref(vm, cvm_from_obj(locs));
                if (vm->exc_pending) cvm_clear_exception(vm);
            }
        }
        CvmValue ks = cvm_string_new(vm, "__spec__", 8);
        cvm_dict_set(vm, m->dict, ks, spec);
        cvm_decref(vm, ks);
        CvmValue kl = cvm_string_new(vm, "__loader__", 10);
        cvm_dict_set(vm, m->dict, kl, loader);
        cvm_decref(vm, kl);
        CvmValue kc = cvm_string_new(vm, "__cached__", 10);
        cvm_dict_set(vm, m->dict, kc, filev);
        cvm_decref(vm, kc);
        made = true;
    }
    if (spec != CVM_UNBOUND) cvm_decref(vm, spec);
    if (loader != CVM_UNBOUND) cvm_decref(vm, loader);
    if (has_file) cvm_decref(vm, filev);
    cvm_decref(vm, mach);
    if (vm->exc_pending) cvm_clear_exception(vm);
    return made;
}

CvmValue cvm_import_from_ex(CvmVM *vm, CvmValue mod, CvmValue sym, CvmDict *globals) {
    CvmValue v = cvm_getattr(vm, mod, sym);
    if (v != CVM_UNBOUND || !vm->exc_pending) {
        return v;
    }
    if (strcmp(vm->exc_type, "AttributeError") != 0) {
        return CVM_UNBOUND;
    }
    cvm_clear_exception(vm);

    /* Fallback: if mod is a package (has __name__), try importing submodule "<pkg>.<sym>". */
    CvmValue k_name = cvm_string_new(vm, "__name__", 8);
    CvmValue mod_name = cvm_getattr(vm, mod, k_name);
    cvm_decref(vm, k_name);
    if (mod_name == CVM_UNBOUND) {
        cvm_clear_exception(vm);
        char st[8];
        const char *sp = NULL;
        uint32_t sl = 0;
        if (cvm_str_view(sym, st, &sp, &sl)) {
            char msg[256];
            snprintf(msg, sizeof(msg), "cannot import name '%.*s'", (int)sl, sp);
            cvm_set_exception(vm, "ImportError", msg);
        } else {
            cvm_set_exception(vm, "ImportError", "cannot import name");
        }
        return CVM_UNBOUND;
    }

    char t1[8], t2[8];
    const char *p1 = NULL, *p2 = NULL;
    uint32_t l1 = 0, l2 = 0;
    if (cvm_str_view(mod_name, t1, &p1, &l1) && cvm_str_view(sym, t2, &p2, &l2)) {
        uint32_t full_len = l1 + 1U + l2;
        char *buf = (char *)malloc((size_t)full_len + 1U);
        if (!buf) abort();
        memcpy(buf, p1, l1);
        buf[l1] = '.';
        memcpy(buf + l1 + 1U, p2, l2);
        buf[full_len] = '\0';
        CvmValue full_name = cvm_string_new(vm, buf, full_len);

        CvmValue sub = cvm_import_name_ex(vm, full_name, 0, true, globals);
        cvm_decref(vm, full_name);
        if (sub != CVM_UNBOUND) {
            free(buf);
            cvm_decref(vm, mod_name);
            return sub;
        }
        if (vm->exc_pending && strcmp(vm->exc_type, "ModuleNotFoundError") == 0) {
            /* Only rewrite to "cannot import name" when the missing module is
             * the submodule itself; preserve nested ModuleNotFoundError messages. */
            char expected[256];
            snprintf(expected, sizeof(expected), "No module named '%s'", buf);
            if (strcmp(vm->exc_msg, expected) == 0) {
                cvm_clear_exception(vm);
                char msg[384];
                snprintf(msg, sizeof(msg), "cannot import name '%.*s' from '%.*s'",
                         (int)l2, p2, (int)l1, p1);
                cvm_set_exception(vm, "ImportError", msg);
            }
        }
        free(buf);
        cvm_decref(vm, mod_name);
        return CVM_UNBOUND;
    }
    cvm_decref(vm, mod_name);
    cvm_set_exception(vm, "ImportError", "cannot import name");
    return CVM_UNBOUND;
}

bool cvm_import_star_ex(CvmVM *vm, CvmValue mod, CvmDict *globals) {
    if (globals == NULL) {
        globals = vm->globals;
    }
    /* Check __all__ first. */
    CvmValue k_all = cvm_string_new(vm, "__all__", 7);
    CvmValue all_val = cvm_getattr(vm, mod, k_all);
    cvm_decref(vm, k_all);
    if (all_val != CVM_UNBOUND) {
        CvmValue it = cvm_get_iter(vm, all_val);
        cvm_decref(vm, all_val);
        if (it == CVM_UNBOUND) return false;
        for (;;) {
            bool ex = false;
            CvmValue name = cvm_iter_next(vm, it, &ex);
            if (ex) break;
            if (name == CVM_UNBOUND && vm->exc_pending) {
                cvm_decref(vm, it);
                return false;
            }
            CvmValue val = cvm_getattr(vm, mod, name);
            if (val == CVM_UNBOUND && vm->exc_pending) {
                cvm_decref(vm, name);
                cvm_decref(vm, it);
                return false;
            }
            cvm_dict_set(vm, globals, name, val);
            cvm_decref(vm, val);
            cvm_decref(vm, name);
        }
        cvm_decref(vm, it);
        return true;
    }
    if (vm->exc_pending) {
        if (strcmp(vm->exc_type, "AttributeError") != 0) {
            return false;
        }
        cvm_clear_exception(vm);
    }

    /* Otherwise copy all public (non-'_') attributes from module __dict__. */
    if (cvm_is_obj(mod) && cvm_as_obj(mod)->kind == CVM_OBJ_MODULE) {
        CvmDict *md = ((CvmModule *)cvm_as_obj(mod))->dict;
        /* If this is a lazy Go extension module, materialize its full dict once. */
        CvmValue k_mat = cvm_string_new_ascii(vm, "_fython_lazy_materialize", 24);
        CvmValue mat_fn = CVM_UNBOUND;
        bool has_mat = cvm_dict_get_str(md, k_mat, &mat_fn);
        if (has_mat && mat_fn != CVM_UNBOUND) {
            cvm_incref(mat_fn);
            cvm_dict_del(vm, md, k_mat);
            CvmValue r = cvm_call_value(vm, mat_fn, NULL, 0, NULL);
            cvm_decref(vm, mat_fn);
            if (r == CVM_UNBOUND && vm->exc_pending) {
                cvm_decref(vm, k_mat);
                return false;
            }
            if (r != CVM_UNBOUND) cvm_decref(vm, r);
        }
        cvm_decref(vm, k_mat);
        uint32_t n = cvm_dict_nentries(md);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(md, i, &k, &v)) continue;
            char tmp[8];
            const char *p = NULL;
            uint32_t l = 0;
            if (cvm_str_view(k, tmp, &p, &l) && l > 0 && p[0] == '_') {
                continue;
            }
            cvm_dict_set(vm, globals, k, v);
        }
        return true;
    }

    /* Fallback for Go proxy modules: read __dict__. */
    CvmValue k_dict = cvm_string_new(vm, "__dict__", 8);
    CvmValue md_val = cvm_getattr(vm, mod, k_dict);
    cvm_decref(vm, k_dict);
    if (md_val == CVM_UNBOUND) return false;
    if (cvm_is_obj(md_val) && cvm_as_obj(md_val)->kind == CVM_OBJ_DICT) {
        CvmDict *md = (CvmDict *)cvm_as_obj(md_val);
        uint32_t n = cvm_dict_nentries(md);
        for (uint32_t i = 0; i < n; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!cvm_dict_entry_at_idx(md, i, &k, &v)) continue;
            char tmp[8];
            const char *p = NULL;
            uint32_t l = 0;
            if (cvm_str_view(k, tmp, &p, &l) && l > 0 && p[0] == '_') {
                continue;
            }
            cvm_dict_set(vm, globals, k, v);
        }
    }
    cvm_decref(vm, md_val);
    return true;
}

/* --- Builtins: compile, exec, eval, __import__ --- */

__attribute__((noinline))
static bool mod_kw_get(CvmVM *vm, CvmDict *kw, const char *name, CvmValue *out) {
    if (kw == NULL || kw->count == 0) return false;
    CvmValue k = cvm_string_new(vm, name, (uint32_t)strlen(name));
    bool found = cvm_dict_get(kw, k, out);
    cvm_decref(vm, k);
    return found;
}

static CvmValue bi_compile(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc > 3) {
        /* Extra positional arguments are handled by go_compile/standard
         * call validation only for flags; reject beyond supported arity. */
        if (argc > 6) {
            cvm_set_exception(vm, "TypeError", "compile() takes at most 6 positional arguments");
            return CVM_UNBOUND;
        }
    }
    CvmValue source = (argc >= 1) ? args[0] : CVM_UNBOUND;
    CvmValue filename = (argc >= 2) ? args[1] : CVM_UNBOUND;
    CvmValue mode = (argc >= 3) ? args[2] : CVM_UNBOUND;
    int64_t flags = 0;
    if (argc >= 4) {
        cvm_val_as_i64(args[3], &flags);
    }
    CvmValue v;
    if (mod_kw_get(vm, kw, "source", &v)) source = v;
    if (mod_kw_get(vm, kw, "filename", &v)) filename = v;
    if (mod_kw_get(vm, kw, "mode", &v)) mode = v;
    if (mod_kw_get(vm, kw, "flags", &v)) {
        cvm_val_as_i64(v, &flags);
    }
    if (source == CVM_UNBOUND) {
        cvm_set_exception(vm, "TypeError", "compile() missing required argument 'source' (pos 1)");
        return CVM_UNBOUND;
    }
    if (filename == CVM_UNBOUND) {
        cvm_set_exception(vm, "TypeError", "compile() missing required argument 'filename' (pos 2)");
        return CVM_UNBOUND;
    }
    if (mode == CVM_UNBOUND) {
        cvm_set_exception(vm, "TypeError", "compile() missing required argument 'mode' (pos 3)");
        return CVM_UNBOUND;
    }
    /* Fast path: PyCF_ONLY_AST (0x400) in mode="eval" on str source -> native C literal parser (0 CGO). */
    if ((flags & 0x400) != 0 && (flags & ~0x8400LL) == 0) {
        char mtmp[8];
        const char *mp = NULL;
        uint32_t ml = 0;
        if (cvm_str_view(mode, mtmp, &mp, &ml) && ml == 4 && memcmp(mp, "eval", 4) == 0) {
            char stmp[8];
            const char *sp = NULL;
            uint32_t sl = 0;
            if (cvm_str_view(source, stmp, &sp, &sl)) {
                CvmValue ast_out = CVM_UNBOUND;
                if (cvm_ast_try_parse_literal_eval(vm, sp, sl, &ast_out)) {
                    return ast_out;
                }
            }
        }
    }
    if (vm->go_compile == NULL) {
        cvm_set_exception(vm, "RuntimeError", "compiler bridge not initialized");
        return CVM_UNBOUND;
    }
    CvmValue out = CVM_UNBOUND;
    int rc = vm->go_compile(vm->vm_id, source, filename, mode, flags, &out);
    if (rc != 0) {
        if (!vm->exc_pending) {
            cvm_set_exception(vm, "SyntaxError", "compile failed");
        }
        return CVM_UNBOUND;
    }
    return out;
}

__attribute__((noinline))
static CvmValue bi_exec_or_eval(CvmVM *vm, const CvmValue *args, uint32_t argc, bool is_eval, CvmDict *kw) {
    if (argc > 3) {
        cvm_set_exception(vm, "TypeError", is_eval ? "eval() takes 1 to 3 arguments" : "exec() takes 1 to 3 arguments");
        return CVM_UNBOUND;
    }
    CvmValue src = (argc >= 1) ? args[0] : CVM_UNBOUND;
    CvmValue gv = (argc >= 2) ? args[1] : CVM_NONE;
    CvmValue lv = (argc >= 3) ? args[2] : CVM_NONE;
    CvmValue v;
    if (mod_kw_get(vm, kw, "source", &v) ||
        mod_kw_get(vm, kw, is_eval ? "expression" : "code", &v)) {
        src = v;
    }
    if (mod_kw_get(vm, kw, "globals", &v)) gv = v;
    if (mod_kw_get(vm, kw, "locals", &v)) lv = v;
    if (src == CVM_UNBOUND) {
        cvm_set_exception(vm, "TypeError", is_eval ? "eval() missing required argument 'source'" : "exec() missing required argument 'source'");
        return CVM_UNBOUND;
    }
    CvmCodeObject *co = NULL;
    bool owns_co = false;
    if (cvm_is_obj(src) && cvm_as_obj(src)->kind == CVM_OBJ_CODE) {
        co = (CvmCodeObject *)cvm_as_obj(src);
    } else {
        if (vm->go_compile == NULL) {
            cvm_set_exception(vm, "RuntimeError", "compiler bridge not initialized");
            return CVM_UNBOUND;
        }
        CvmValue fname = cvm_string_new(vm, "<string>", 8);
        CvmValue mode = cvm_string_new(vm, is_eval ? "eval" : "exec", 4);
        CvmValue code_v = CVM_UNBOUND;
        int rc = vm->go_compile(vm->vm_id, src, fname, mode, 0, &code_v);
        cvm_decref(vm, fname);
        cvm_decref(vm, mode);
        if (rc != 0 || code_v == CVM_UNBOUND) {
            if (!vm->exc_pending) cvm_set_exception(vm, "SyntaxError", "compile failed");
            return CVM_UNBOUND;
        }
        co = (CvmCodeObject *)cvm_as_obj(code_v);
        owns_co = true;
    }

    CvmDict *g = (vm->fp > 0 && vm->frames[vm->fp - 1].globals != NULL)
                     ? vm->frames[vm->fp - 1].globals
                     : vm->globals;
    CvmDict *l = NULL;
    CvmValue locals_snap = CVM_UNBOUND;
    CvmValue locals_mapping = CVM_UNBOUND;
    if (gv != CVM_NONE) {
        if (cvm_is_obj(gv) && cvm_as_obj(gv)->kind == CVM_OBJ_DICT) {
            g = (CvmDict *)cvm_as_obj(gv);
            l = g;
        } else {
            if (owns_co) cvm_decref(vm, cvm_from_obj(co));
            cvm_set_exception(vm, "TypeError", "globals must be a dict");
            return CVM_UNBOUND;
        }
    }
    if (lv != CVM_NONE) {
        if (cvm_is_obj(lv) && cvm_as_obj(lv)->kind == CVM_OBJ_DICT) {
            l = (CvmDict *)cvm_as_obj(lv);
        } else if (cvm_is_obj(lv) && cvm_as_obj(lv)->kind == CVM_OBJ_INSTANCE) {
            locals_mapping = lv;
        } else {
            if (owns_co) cvm_decref(vm, cvm_from_obj(co));
            cvm_set_exception(vm, "TypeError", "locals must be a mapping");
            return CVM_UNBOUND;
        }
    } else if (gv == CVM_NONE) {
        /* exec/eval with no explicit namespaces see the current frame's
         * locals (matching CPython's f_locals snapshot for function frames). */
        locals_snap = cvm_from_obj(cvm_frame_locals_dict(vm));
        if (locals_snap != CVM_UNBOUND && cvm_is_obj(locals_snap) &&
            cvm_as_obj(locals_snap)->kind == CVM_OBJ_DICT) {
            l = (CvmDict *)cvm_as_obj(locals_snap);
        } else if (locals_snap != CVM_UNBOUND) {
            cvm_decref(vm, locals_snap);
            locals_snap = CVM_UNBOUND;
        }
    }

    CvmValue res = cvm_exec_with_globals_mapping(vm, co, g, l, locals_mapping);
    if (locals_snap != CVM_UNBOUND) {
        cvm_decref(vm, locals_snap);
    }
    if (owns_co) {
        cvm_decref(vm, cvm_from_obj(co));
    }
    if (res == CVM_UNBOUND && vm->exc_pending) {
        return CVM_UNBOUND;
    }
    if (!is_eval) {
        cvm_decref(vm, res);
        return CVM_NONE;
    }
    return res;
}

static CvmValue bi_exec(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return bi_exec_or_eval(vm, args, argc, false, kw);
}

static CvmValue bi_eval(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    return bi_exec_or_eval(vm, args, argc, true, kw);
}

/* importlib.import_module routed through the native CVM import hook so
 * modules execute in CvmVM (the stock bootstrap loaders are Go-proxied
 * and would return Go-executed proxy modules). */
/* Resolve importlib.import_module(name, package) relative names before
 * crossing into the native CVM importer. Passing a leading-dot name with
 * level=0 made the Go bridge fail and fall back to the stock importlib
 * loader, which returns an unregistered proxy module whose classes are
 * disconnected from the real module graph (dateutil.tz / warnings). */
__attribute__((noinline))
static CvmValue bi_importlib_import_module(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "import_module() missing required argument 'name'");
        return CVM_UNBOUND;
    }
    if (vm->go_import == NULL) {
        cvm_set_exception(vm, "RuntimeError", "import bridge not initialized");
        return CVM_UNBOUND;
    }
    char ntmp[8]; const char *np = NULL; uint32_t nlen = 0;
    if (!cvm_str_view(args[0], ntmp, &np, &nlen)) {
        cvm_set_exception(vm, "TypeError", "import_module() argument 'name' must be str");
        return CVM_UNBOUND;
    }
    CvmValue pkg_v = CVM_UNBOUND;
    if (argc >= 2) pkg_v = args[1];
    if (kw != NULL && kw->count > 0) {
        CvmValue k = cvm_string_new(vm, "package", 7);
        CvmValue kv = CVM_UNBOUND;
        if (cvm_dict_get(kw, k, &kv)) pkg_v = kv;
        cvm_decref(vm, k);
    }
    uint32_t level = 0;
    while (level < nlen && np[level] == '.') level++;
    if (level == 0) {
        CvmValue out = cvm_import_name_ex(vm, args[0], 0, true, NULL);
        if (out != CVM_UNBOUND) return out;
    } else {
        char ptmp[8]; const char *pp = NULL; uint32_t plen = 0;
        if (pkg_v == CVM_UNBOUND || pkg_v == CVM_NONE ||
            !cvm_str_view(pkg_v, ptmp, &pp, &plen) || plen == 0) {
            cvm_set_exception(vm, "TypeError",
                              "the 'package' argument is required to perform a relative import");
            return CVM_UNBOUND;
        }
        if (level > nlen || (level == nlen && plen == 0)) {
            cvm_set_exception(vm, "ValueError", "Empty module name");
            return CVM_UNBOUND;
        }
        /* Drop level-1 trailing components from package, then append rest. */
        uint32_t keep = plen;
        uint32_t drop = level - 1;
        while (drop > 0) {
            if (keep == 0) break;
            if (pp[keep - 1] == '.') {
                cvm_set_exception(vm, "ImportError", "attempted relative import beyond top-level package");
                return CVM_UNBOUND;
            }
            keep--;
            while (keep > 0 && pp[keep - 1] != '.') keep--;
            if (keep == 0) break;
            keep--; /* remove dot separator */
            drop--;
        }
        if (drop > 0) {
            cvm_set_exception(vm, "ImportError", "attempted relative import beyond top-level package");
            return CVM_UNBOUND;
        }
        uint32_t rest_len = nlen - level;
        uint32_t clen = keep + (keep > 0 && rest_len > 0 ? 1u : 0u) + rest_len;
        char *canon = (char *)malloc((size_t)clen + 1);
        if (!canon) abort();
        uint32_t cp = 0;
        if (keep > 0) { memcpy(canon, pp, keep); cp = keep; }
        if (keep > 0 && rest_len > 0) canon[cp++] = '.';
        if (rest_len > 0) { memcpy(canon + cp, np + level, rest_len); cp += rest_len; }
        canon[cp] = '\0';
        CvmValue modname = cvm_string_new(vm, canon, cp);
        free(canon);
        CvmValue out = cvm_import_name_ex(vm, modname, 0, true, NULL);
        cvm_decref(vm, modname);
        if (out != CVM_UNBOUND) return out;
    }
    /* Propagate the native loader's exception instead of retrying through
     * the stock Go loader: missing submodules of non-packages and module
     * execution errors must surface as their original Python exceptions. */
    if (vm->exc_pending) return CVM_UNBOUND;
    cvm_set_exception(vm, "ModuleNotFoundError", "No module named");
    return CVM_UNBOUND;
}

CvmValue cvm_importlib_import_module_fn(CvmVM *vm) {
    CvmValue nv = cvm_string_new(vm, "import_module", 13);
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, bi_importlib_import_module, nv);
    cvm_decref(vm, nv);
    return cvm_from_obj(bf);
}

static CvmValue bi_find_spec(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "_find_spec() missing required argument 'name'");
        return CVM_UNBOUND;
    }
    CvmValue name = args[0];
    CvmValue path_arg = (argc >= 2) ? args[1] : CVM_NONE;
    CvmValue target = (argc >= 3) ? args[2] : CVM_NONE;
    if (vm->modules == NULL) return CVM_NONE;
    CvmValue ksys = cvm_string_new_ascii(vm, "sys", 3);
    CvmValue sysv = CVM_UNBOUND;
    bool has_sys = cvm_dict_get(vm->modules, ksys, &sysv);
    cvm_decref(vm, ksys);
    if (!has_sys || !cvm_is_obj(sysv) || cvm_as_obj(sysv)->kind != CVM_OBJ_MODULE) {
        return CVM_NONE;
    }
    CvmModule *sm = (CvmModule *)cvm_as_obj(sysv);
    if (sm->dict == NULL) return CVM_NONE;
    CvmValue kmp = cvm_string_new_ascii(vm, "meta_path", 9);
    CvmValue mp = CVM_UNBOUND;
    bool has_mp = cvm_dict_get(sm->dict, kmp, &mp);
    cvm_decref(vm, kmp);
    if (!has_mp || !cvm_is_obj(mp) || cvm_as_obj(mp)->kind != CVM_OBJ_LIST) {
        return CVM_NONE;
    }
    CvmList *mlist = (CvmList *)cvm_as_obj(mp);
    uint32_t count = mlist->len;
    CvmValue *finders = NULL;
    if (count > 0) {
        finders = (CvmValue *)malloc((size_t)count * sizeof(CvmValue));
        if (finders == NULL) abort();
        for (uint32_t i = 0; i < count; i++) {
            finders[i] = mlist->items[i];
            cvm_incref(finders[i]);
        }
    }
    CvmValue result = CVM_NONE;
    for (uint32_t i = 0; i < count; i++) {
        CvmValue finder = finders[i];
        CvmValue kfs = cvm_string_new_ascii(vm, "find_spec", 9);
        CvmValue fs = cvm_getattr(vm, finder, kfs);
        cvm_decref(vm, kfs);
        if (fs == CVM_UNBOUND) {
            if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") == 0) {
                cvm_clear_exception(vm);
                continue;
            }
            if (vm->exc_pending) { result = CVM_UNBOUND; break; }
            continue;
        }
        if (fs == CVM_NONE) continue;
        CvmValue fa[3] = { name, path_arg, target };
        CvmValue spec = cvm_call_value(vm, fs, fa, 3, NULL);
        cvm_decref(vm, fs);
        if (spec == CVM_UNBOUND) {
            if (vm->exc_pending) { result = CVM_UNBOUND; break; }
            continue;
        }
        if (spec == CVM_NONE) continue;
        result = spec;
        break;
    }
    for (uint32_t i = 0; i < count; i++) cvm_decref(vm, finders[i]);
    free(finders);
    return result;
}

CvmValue cvm_importlib_find_spec_fn(CvmVM *vm) {
    CvmValue nv = cvm_string_new(vm, "_find_spec", 10);
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, bi_find_spec, nv);
    cvm_decref(vm, nv);
    return cvm_from_obj(bf);
}

/* PathFinder.find_distributions override: the Go-host shim receives the
 * CVM-born DistributionFinder.Context across the bridge and fails (its
 * exception is swallowed into an empty iterator), so importlib.metadata
 * discovery found nothing. Intercept the attribute on Go proxies in
 * cvm_proxy_getattr and delegate to the CVM-native MetadataPathFinder,
 * keeping the context object native. A native bound method is created
 * per access, so no CVM objects are retained by the Go host. */
static CvmValue cx_find_distributions(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    CvmValue context = CVM_UNBOUND;
    bool owned_ctx = false;
    if (argc >= 2 && args[1] != CVM_NONE) context = args[1];
    CvmValue modname = cvm_string_new(vm, "importlib.metadata", 18);
    CvmValue mod = cvm_import_name(vm, modname);
    cvm_decref(vm, modname);
    if (mod == CVM_UNBOUND) return CVM_UNBOUND;
    if (context == CVM_UNBOUND) {
        CvmValue kdf = cvm_string_new(vm, "DistributionFinder", 18);
        CvmValue dfc = cvm_getattr(vm, mod, kdf);
        cvm_decref(vm, kdf);
        if (dfc == CVM_UNBOUND) { cvm_decref(vm, mod); return CVM_UNBOUND; }
        CvmValue kctx = cvm_string_new(vm, "Context", 7);
        CvmValue ctxcls = cvm_getattr(vm, dfc, kctx);
        cvm_decref(vm, dfc);
        if (ctxcls == CVM_UNBOUND) { cvm_decref(vm, mod); return CVM_UNBOUND; }
        context = cvm_call_value(vm, ctxcls, NULL, 0, (kw != NULL && kw->count > 0) ? kw : NULL);
        cvm_decref(vm, ctxcls);
        if (context == CVM_UNBOUND) { cvm_decref(vm, mod); return CVM_UNBOUND; }
        owned_ctx = true;
    }
    CvmValue kmpf = cvm_string_new(vm, "MetadataPathFinder", 18);
    CvmValue mpf = cvm_getattr(vm, mod, kmpf);
    cvm_decref(vm, kmpf);
    cvm_decref(vm, mod);
    if (mpf == CVM_UNBOUND) {
        if (owned_ctx) cvm_decref(vm, context);
        return CVM_UNBOUND;
    }
    CvmValue kfd = cvm_string_new(vm, "find_distributions", 18);
    CvmValue fdist = cvm_getattr(vm, mpf, kfd);
    cvm_decref(vm, kfd);
    cvm_decref(vm, mpf);
    if (fdist == CVM_UNBOUND) {
        if (owned_ctx) cvm_decref(vm, context);
        return CVM_UNBOUND;
    }
    CvmValue callargs[1] = { context };
    CvmValue r = cvm_call_value(vm, fdist, callargs, 1, NULL);
    cvm_decref(vm, fdist);
    if (owned_ctx) cvm_decref(vm, context);
    return r;
}

CvmValue cvm_pathfinder_find_distributions_bound(CvmVM *vm, CvmValue name, CvmValue proxy) {
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, cx_find_distributions, name);
    CvmBoundMethod *bm = cvm_bound_method_new(vm, cvm_from_obj(bf), proxy);
    cvm_decref(vm, cvm_from_obj(bf));
    return cvm_from_obj(bm);
}

/* Pure-C sys encoding/metadata builtins. Installed eagerly at VM init so
 * cold code (no Go-host import yet) sees getdefaultencoding() etc. without
 * triggering the lazy Go-host sys fill. The GIL is always enabled in this
 * runtime, so _is_gil_enabled() returns True. */
static CvmValue bi_sys_getdefaultencoding(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)args; (void)argc; (void)kw;
    return cvm_string_new(vm, "utf-8", 5);
}

static CvmValue bi_sys_is_gil_enabled(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)vm; (void)args; (void)argc; (void)kw;
    return CVM_TRUE;
}

static CvmValue bi_displayhook(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1 || args[0] == CVM_NONE) return CVM_NONE;
    CvmValue v = args[0];
    CvmValue ku = cvm_string_new_ascii(vm, "_", 1);
    cvm_dict_set(vm, vm->builtins, ku, v);
    cvm_decref(vm, ku);
    CvmValue rep = cvm_val_to_repr(vm, v);
    if (rep == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue ksys = cvm_string_new_ascii(vm, "sys", 3);
    CvmValue sysmod = CVM_UNBOUND;
    bool has_sys = (vm->modules != NULL && cvm_dict_get(vm->modules, ksys, &sysmod));
    cvm_decref(vm, ksys);
    CvmValue r = CVM_NONE;
    if (has_sys && cvm_is_obj(sysmod) && cvm_as_obj(sysmod)->kind == CVM_OBJ_MODULE) {
        CvmValue kout = cvm_string_new_ascii(vm, "stdout", 6);
        CvmValue out = cvm_getattr(vm, sysmod, kout);
        cvm_decref(vm, kout);
        if (out != CVM_UNBOUND && out != CVM_NONE) {
            CvmValue kwrite = cvm_string_new_ascii(vm, "write", 5);
            CvmValue wfn = cvm_getattr(vm, out, kwrite);
            cvm_decref(vm, kwrite);
            if (wfn != CVM_UNBOUND && wfn != CVM_NONE) {
                CvmValue nl = cvm_string_new_ascii(vm, "\n", 1);
                CvmValue wargs[1] = { rep };
                CvmValue wr = cvm_call_value(vm, wfn, wargs, 1, NULL);
                if (!(wr == CVM_UNBOUND && vm->exc_pending)) {
                    if (wr != CVM_UNBOUND) cvm_decref(vm, wr);
                    wargs[0] = nl;
                    wr = cvm_call_value(vm, wfn, wargs, 1, NULL);
                    if (wr == CVM_UNBOUND && vm->exc_pending) r = CVM_UNBOUND;
                    else if (wr != CVM_UNBOUND) cvm_decref(vm, wr);
                } else {
                    r = CVM_UNBOUND;
                }
                cvm_decref(vm, nl);
            } else if (vm->exc_pending) {
                cvm_clear_exception(vm);
            }
            if (wfn != CVM_UNBOUND && wfn != CVM_NONE) cvm_decref(vm, wfn);
        } else if (vm->exc_pending) {
            cvm_clear_exception(vm);
        }
        if (out != CVM_UNBOUND && out != CVM_NONE) cvm_decref(vm, out);
    }
    cvm_decref(vm, rep);
    return r;
}

void cvm_sys_install_displayhook(CvmVM *vm, CvmDict *sys_dict) {
    if (vm == NULL || sys_dict == NULL) return;
    CvmValue nm1 = cvm_string_new_ascii(vm, "displayhook", 11);
    CvmValue nm2 = cvm_string_new_ascii(vm, "__displayhook__", 13);
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, bi_displayhook, nm1);
    cvm_dict_set(vm, sys_dict, nm1, cvm_from_obj(bf));
    cvm_dict_set(vm, sys_dict, nm2, cvm_from_obj(bf));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, nm1);
    cvm_decref(vm, nm2);
}

void cvm_sys_install_encoding_fns(CvmVM *vm, CvmDict *sys_dict) {
    struct { const char *name; CvmNativeFn fn; } fns[] = {
        { "getdefaultencoding", bi_sys_getdefaultencoding },
        { "getfilesystemencoding", bi_sys_getdefaultencoding },
        { "_is_gil_enabled", bi_sys_is_gil_enabled },
    };
    for (uint32_t i = 0; i < sizeof(fns) / sizeof(fns[0]); i++) {
        CvmValue nv = cvm_string_new(vm, fns[i].name, (uint32_t)strlen(fns[i].name));
        CvmBuiltinFn *b = cvm_builtin_fn_new(vm, fns[i].fn, nv);
        cvm_dict_set(vm, sys_dict, nv, cvm_from_obj(b));
        cvm_decref(vm, cvm_from_obj(b));
        cvm_decref(vm, nv);
    }
}

static bool cvm_exc_missing_named(CvmVM *vm, const char *name, uint32_t nlen) {
    if (!vm->exc_pending) return false;
    if (strcmp(vm->exc_type, "ModuleNotFoundError") != 0) return false;
    char expected[256];
    int m = snprintf(expected, sizeof(expected), "No module named '%.*s'",
                     (int)(nlen < 180U ? nlen : 180U), name);
    if (m <= 0) return false;
    size_t el = (size_t)m;
    if (el >= sizeof(expected)) el = sizeof(expected) - 1U;
    return strncmp(vm->exc_msg, expected, el) == 0 &&
           (vm->exc_msg[el] == '\0' || vm->exc_msg[el] == ';');
}

static bool cvm_import_handle_fromlist(CvmVM *vm, CvmValue mod, CvmValue fromlist, CvmDict *g) {
    CvmValue kp = cvm_string_new_ascii(vm, "__path__", 8);
    CvmValue pv = cvm_getattr(vm, mod, kp);
    cvm_decref(vm, kp);
    if (pv == CVM_UNBOUND) {
        if (vm->exc_pending && strcmp(vm->exc_type, "AttributeError") == 0) {
            cvm_clear_exception(vm);
            return true;
        }
        return !vm->exc_pending;
    }
    cvm_decref(vm, pv);

    CvmValue kn = cvm_string_new_ascii(vm, "__name__", 8);
    CvmValue mname = cvm_getattr(vm, mod, kn);
    cvm_decref(vm, kn);
    if (mname == CVM_UNBOUND) {
        if (vm->exc_pending) cvm_clear_exception(vm);
        mname = cvm_string_new(vm, "", 0);
    }
    CvmValue it = cvm_get_iter(vm, fromlist);
    if (it == CVM_UNBOUND) {
        cvm_decref(vm, mname);
        return false;
    }
    bool ok = true;
    for (;;) {
        bool exhausted = false;
        CvmValue item = cvm_iter_next(vm, it, &exhausted);
        if (exhausted) break;
        if (item == CVM_UNBOUND) { ok = false; break; }
        char itmp[8];
        const char *ip = NULL;
        uint32_t il = 0;
        if (!cvm_str_view(item, itmp, &ip, &il)) {
            CvmType *itp = cvm_val_type(vm, item);
            char tbuf[64];
            const char *tp = "object";
            uint32_t tl = 6;
            if (itp != NULL) cvm_str_view(itp->name, tbuf, &tp, &tl);
            char msg[192];
            snprintf(msg, sizeof(msg), "Item in ``from list'' must be str, not %.*s",
                     (int)(tl < 80U ? tl : 80U), tp);
            cvm_set_exception(vm, "TypeError", msg);
            cvm_decref(vm, item);
            ok = false;
            break;
        }
        if (il == 1 && ip[0] == '*') {
            cvm_decref(vm, item);
            continue;
        }
        CvmValue attr = cvm_getattr(vm, mod, item);
        if (attr != CVM_UNBOUND) {
            cvm_decref(vm, attr);
            cvm_decref(vm, item);
            continue;
        }
        if (vm->exc_pending) {
            if (strcmp(vm->exc_type, "AttributeError") == 0) {
                cvm_clear_exception(vm);
            } else {
                cvm_decref(vm, item);
                ok = false;
                break;
            }
        }
        CvmValue full = CVM_UNBOUND;
        char mtmp[8];
        const char *mp = NULL;
        uint32_t ml = 0;
        if (cvm_str_view(mname, mtmp, &mp, &ml) && ml > 0) {
            CvmValue dot = cvm_string_new(vm, ".", 1);
            CvmValue prefix = cvm_string_concat(vm, mname, dot);
            cvm_decref(vm, dot);
            full = cvm_string_concat(vm, prefix, item);
            cvm_decref(vm, prefix);
        } else {
            cvm_incref(item);
            full = item;
        }
        CvmValue res = cvm_import_name_ex(vm, full, 0, true, g);
        char ftmp[8];
        const char *fp = NULL;
        uint32_t fl = 0;
        bool fview = cvm_str_view(full, ftmp, &fp, &fl);
        if (res != CVM_UNBOUND) {
            cvm_decref(vm, res);
            cvm_decref(vm, full);
            cvm_decref(vm, item);
            continue;
        }
        if (vm->exc_pending && fview && cvm_exc_missing_named(vm, fp, fl)) {
            cvm_clear_exception(vm);
            cvm_decref(vm, full);
            cvm_decref(vm, item);
            continue;
        }
        cvm_decref(vm, full);
        cvm_decref(vm, item);
        ok = false;
        break;
    }
    cvm_decref(vm, it);
    cvm_decref(vm, mname);
    return ok;
}

static CvmValue bi_dunder_import(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "__import__() missing required argument 'name'");
        return CVM_UNBOUND;
    }
    CvmValue name = args[0];
    CvmDict *g = (vm->fp > 0 && vm->frames[vm->fp - 1].globals != NULL)
                     ? vm->frames[vm->fp - 1].globals
                     : vm->globals;
    if (argc >= 2 && cvm_is_obj(args[1]) && cvm_as_obj(args[1])->kind == CVM_OBJ_DICT) {
        g = (CvmDict *)cvm_as_obj(args[1]);
    }
    CvmValue fromlist = CVM_NONE;
    if (argc >= 4) fromlist = args[3];
    uint8_t level = 0;
    if (argc >= 5) {
        int64_t lv = 0;
        if (cvm_val_as_i64(args[4], &lv) && lv >= 0 && lv < 128) {
            level = (uint8_t)lv;
        }
    }
    if (kw != NULL) {
        CvmValue k_fl = cvm_string_new(vm, "fromlist", 8);
        CvmValue fl = CVM_UNBOUND;
        if (cvm_dict_get(kw, k_fl, &fl)) {
            fromlist = fl;
        }
        cvm_decref(vm, k_fl);
        CvmValue k_lv = cvm_string_new(vm, "level", 5);
        CvmValue lv_v = CVM_UNBOUND;
        if (cvm_dict_get(kw, k_lv, &lv_v)) {
            int64_t lv = 0;
            if (cvm_val_as_i64(lv_v, &lv) && lv >= 0 && lv < 128) {
                level = (uint8_t)lv;
            }
        }
        cvm_decref(vm, k_lv);
    }
    bool has_fromlist = (fromlist != CVM_NONE && cvm_val_truthy(fromlist));
    CvmValue mod = cvm_import_name_ex(vm, name, level, has_fromlist, g);
    if (mod == CVM_UNBOUND) return CVM_UNBOUND;
    if (has_fromlist) {
        if (!cvm_import_handle_fromlist(vm, mod, fromlist, g)) {
            cvm_decref(vm, mod);
            return CVM_UNBOUND;
        }
    }
    return mod;
}

bool cvm_val_is_lazy_import(CvmValue v) {
    return cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_LAZY_IMPORT;
}

CvmValue cvm_lazy_import_new(CvmVM *vm, CvmValue module, CvmValue symbol, int32_t level,
                             CvmValue package, bool return_leaf) {
    uint8_t cls = 0;
    size_t total = sizeof(CvmGCHead) + sizeof(CvmLazyImport);
    CvmGCHead *gc = (CvmGCHead *)cvm_raw_alloc(&vm->alloc, total, &cls);
    gc->gc_next = NULL;
    gc->gc_prev_gen = 0;
    CvmLazyImport *li = (CvmLazyImport *)cvm_gc_to_obj(gc);
    memset(li, 0, sizeof(*li));
    cvm_hdr_init(&li->hdr, CVM_OBJ_LAZY_IMPORT, 0, cls, 0);
    li->module = module;
    li->symbol = symbol;
    li->package = package;
    li->level = level;
    li->return_leaf = return_leaf ? 1U : 0U;
    cvm_incref(module);
    cvm_incref(symbol);
    cvm_incref(package);
    cvm_gc_track(vm, &li->hdr);
    return cvm_from_obj(li);
}

static bool lazy_dict_get_cstr(CvmVM *vm, CvmDict *d, const char *name, CvmValue *out) {
    CvmValue k = cvm_string_new_ascii(vm, name, (uint32_t)strlen(name));
    bool ok = (d != NULL) && cvm_dict_get_str(d, k, out);
    cvm_decref(vm, k);
    return ok;
}

static CvmValue lazy_owner_package(CvmVM *vm, CvmDict *g) {
    CvmValue v = CVM_UNBOUND;
    char tmp[8]; const char *p = NULL; uint32_t l = 0;
    if (g != NULL) {
        if (lazy_dict_get_cstr(vm, g, "__package__", &v) && cvm_str_view(v, tmp, &p, &l)) {
            return v;
        }
        if (lazy_dict_get_cstr(vm, g, "__name__", &v) && cvm_str_view(v, tmp, &p, &l)) {
            return v;
        }
    }
    return CVM_UNBOUND;
}

CVM_COLD_HELPER CvmValue cvm_resolve_lazy_import(CvmVM *vm, CvmValue lazy, CvmDict *owner,
                                                 CvmValue key) {
    if (!cvm_val_is_lazy_import(lazy)) {
        cvm_set_exception(vm, "TypeError", "expected lazy import placeholder");
        return CVM_UNBOUND;
    }
    cvm_incref(lazy);
    const CvmLazyImport *li = (const CvmLazyImport *)cvm_as_obj(lazy);
    char mt[8], st[8], pt[8];
    const char *mp = NULL, *sp = NULL, *pp = NULL;
    uint32_t ml = 0, sl = 0, pl = 0;
    bool mok = cvm_str_view(li->module, mt, &mp, &ml);
    bool sok = cvm_str_view(li->symbol, st, &sp, &sl);
    bool pok = cvm_str_view(li->package, pt, &pp, &pl);
    if (!mok) { mp = ""; ml = 0; }
    if (!sok) { sp = ""; sl = 0; }
    if (!pok) { pp = ""; pl = 0; }
    char pktmp[8];
    if (li->level > 0 && pl == 0 && owner != NULL) {
        CvmValue pv = lazy_owner_package(vm, owner);
        const char *xp = NULL; uint32_t xl = 0;
        if (pv != CVM_UNBOUND && cvm_str_view(pv, pktmp, &xp, &xl)) {
            pp = xp; pl = xl;
        }
    }
    char *target = NULL;
    uint32_t tl = 0;
    if (li->level > 0) {
        uint32_t remove = (uint32_t)li->level - 1U;
        uint32_t cut = pl;
        for (uint32_t n = 0; n < remove; n++) {
            if (cut == 0) { cut = 0; break; }
            uint32_t i = cut;
            while (i > 0 && pp[i - 1] != '.') i--;
            if (i == 0) { cut = 0; break; }
            cut = i - 1U;
        }
        if (pl > 0 && cut == 0) {
            cvm_decref(vm, lazy);
            cvm_set_exception(vm, "ImportError", "attempted relative import beyond top-level package");
            return CVM_UNBOUND;
        }
        tl = cut + (ml > 0 ? (1U + ml) : 0U);
        target = (char *)malloc((size_t)tl + 1U);
        if (!target) abort();
        if (cut > 0) memcpy(target, pp, cut);
        if (ml > 0) {
            target[cut] = '.';
            memcpy(target + cut + 1U, mp, ml);
        }
        target[tl] = '\0';
    } else {
        tl = ml;
        target = (char *)malloc((size_t)tl + 1U);
        if (!target) abort();
        if (ml > 0) memcpy(target, mp, ml);
        target[tl] = '\0';
    }
    if (tl == 0) {
        free(target);
        cvm_decref(vm, lazy);
        cvm_set_exception(vm, "ValueError", "Empty module name");
        return CVM_UNBOUND;
    }
    CvmValue target_name = cvm_string_new(vm, target, tl);
    free(target);
    bool has_sym = sl > 0;
    CvmValue mod = cvm_import_name_ex(vm, target_name, 0, has_sym, owner);
    cvm_decref(vm, target_name);
    if (mod == CVM_UNBOUND) {
        cvm_decref(vm, lazy);
        return CVM_UNBOUND;
    }
    CvmValue result = mod;
    if (has_sym) {
        CvmValue sym = cvm_string_new(vm, sp, sl);
        result = cvm_import_from_ex(vm, mod, sym, owner);
        cvm_decref(vm, sym);
        cvm_decref(vm, mod);
        if (result == CVM_UNBOUND) {
            cvm_decref(vm, lazy);
            return CVM_UNBOUND;
        }
    }
    if (owner != NULL && key != CVM_UNBOUND) {
        cvm_dict_set(vm, owner, key, result);
    }
    cvm_decref(vm, lazy);
    return result;
}

static CvmValue bi_build_lazy_import(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 3) {
        cvm_set_exception(vm, "TypeError", "__build_lazy_import__ requires 3 arguments");
        return CVM_UNBOUND;
    }
    int64_t lv = 0;
    cvm_val_as_i64(args[2], &lv);
    uint8_t level = (lv >= 0 && lv < 128) ? (uint8_t)lv : 0U;
    char stmp[8]; const char *sp = NULL; uint32_t sl = 0;
    bool has_sym = cvm_str_view(args[1], stmp, &sp, &sl) && sl > 0;
    CvmValue package = CVM_UNBOUND;
    CvmDict *g = (vm->fp > 0 && vm->frames[vm->fp - 1].globals != NULL)
                     ? vm->frames[vm->fp - 1].globals
                     : vm->globals;
    if (g != NULL) {
        CvmValue pv = CVM_UNBOUND;
        char ptmp[8]; const char *pp = NULL; uint32_t pl = 0;
        if (lazy_dict_get_cstr(vm, g, "__package__", &pv) &&
            cvm_str_view(pv, ptmp, &pp, &pl)) {
            package = pv;
        } else if (lazy_dict_get_cstr(vm, g, "__name__", &pv) &&
                   cvm_str_view(pv, ptmp, &pp, &pl)) {
            package = pv;
        }
    }
    CvmValue pkg_copy;
    if (package != CVM_UNBOUND) {
        char pt[8]; const char *pp = NULL; uint32_t pl = 0;
        if (cvm_str_view(package, pt, &pp, &pl)) {
            pkg_copy = cvm_string_new(vm, pp, pl);
        } else {
            pkg_copy = cvm_string_new(vm, "", 0);
        }
    } else {
        pkg_copy = cvm_string_new(vm, "", 0);
    }
    CvmValue out = cvm_lazy_import_new(vm, args[0], args[1], (int32_t)level,
                                      pkg_copy, has_sym);
    cvm_decref(vm, pkg_copy);
    return out;
}

static void reg_mod_bi(CvmVM *vm, const char *name, CvmNativeFn fn) {
    CvmValue nv = cvm_string_new(vm, name, (uint32_t)strlen(name));
    CvmBuiltinFn *b = cvm_builtin_fn_new(vm, fn, nv);
    cvm_dict_set(vm, vm->builtins, nv, cvm_from_obj(b));
    cvm_decref(vm, cvm_from_obj(b));
    cvm_decref(vm, nv);
}

void cvm_module_register_builtins(CvmVM *vm) {
    reg_mod_bi(vm, "compile", bi_compile);
    reg_mod_bi(vm, "exec", bi_exec);
    reg_mod_bi(vm, "eval", bi_eval);
    reg_mod_bi(vm, "__import__", bi_dunder_import);
    reg_mod_bi(vm, "__build_lazy_import__", bi_build_lazy_import);
}

/* Native marshal.dump/load intercepts: the Go-host implementations reach
 * file objects through Go attribute lookup, which cannot invoke Python
 * __getattr__ on CVM instances (e.g. tempfile._TemporaryFileWrapper).
 * Route through the CVM-side getattr/call instead; (de)serialization
 * itself still goes through the Go-host marshal builtins. */
static CvmValue marshal_m_dump(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 2) {
        cvm_set_exception(vm, "TypeError", "dump() takes at least 2 arguments");
        return CVM_UNBOUND;
    }
    CvmValue dumps = CVM_UNBOUND;
    {
        CvmValue km = cvm_string_new(vm, "marshal", 7);
        CvmValue mm = CVM_UNBOUND;
        if (cvm_dict_get(vm->modules, km, &mm) && cvm_is_obj(mm)) {
            CvmValue kd = cvm_string_new(vm, "dumps", 5);
            dumps = cvm_getattr(vm, mm, kd);
            cvm_decref(vm, kd);
            if (dumps == CVM_UNBOUND) cvm_clear_exception(vm);
        }
        cvm_decref(vm, km);
    }
    if (dumps == CVM_UNBOUND) {
        cvm_set_exception(vm, "TypeError", "dump() requires marshal.dumps");
        return CVM_UNBOUND;
    }
    CvmValue data = cvm_call_value(vm, dumps, args, 1, NULL);
    cvm_decref(vm, dumps);
    if (data == CVM_UNBOUND) return CVM_UNBOUND;
    CvmValue kw2 = cvm_string_new(vm, "write", 5);
    CvmValue write = cvm_getattr(vm, args[1], kw2);
    cvm_decref(vm, kw2);
    if (write == CVM_UNBOUND) {
        cvm_decref(vm, data);
        return CVM_UNBOUND;
    }
    CvmValue r = cvm_call_value(vm, write, &data, 1, NULL);
    cvm_decref(vm, write);
    cvm_decref(vm, data);
    if (r == CVM_UNBOUND) return CVM_UNBOUND;
    cvm_decref(vm, r);
    return CVM_NONE;
}

static CvmValue marshal_m_load(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kw) {
    (void)kw;
    if (argc < 1) {
        cvm_set_exception(vm, "TypeError", "load() takes at least 1 argument");
        return CVM_UNBOUND;
    }
    CvmValue loads = CVM_UNBOUND;
    {
        CvmValue km = cvm_string_new(vm, "marshal", 7);
        CvmValue mm = CVM_UNBOUND;
        if (cvm_dict_get(vm->modules, km, &mm) && cvm_is_obj(mm)) {
            CvmValue kd = cvm_string_new(vm, "loads", 5);
            loads = cvm_getattr(vm, mm, kd);
            cvm_decref(vm, kd);
            if (loads == CVM_UNBOUND) cvm_clear_exception(vm);
        }
        cvm_decref(vm, km);
    }
    if (loads == CVM_UNBOUND) {
        cvm_set_exception(vm, "TypeError", "load() requires marshal.loads");
        return CVM_UNBOUND;
    }
    CvmValue kr = cvm_string_new(vm, "read", 4);
    CvmValue read = cvm_getattr(vm, args[0], kr);
    cvm_decref(vm, kr);
    if (read == CVM_UNBOUND) {
        cvm_decref(vm, loads);
        return CVM_UNBOUND;
    }
    CvmValue data = cvm_call_value(vm, read, NULL, 0, NULL);
    cvm_decref(vm, read);
    if (data == CVM_UNBOUND) {
        cvm_decref(vm, loads);
        return CVM_UNBOUND;
    }
    CvmValue r = cvm_call_value(vm, loads, &data, 1, NULL);
    cvm_decref(vm, loads);
    cvm_decref(vm, data);
    return r;
}

void cvm_marshal_install_file_io(CvmVM *vm, CvmDict *mod_dict) {
    if (mod_dict == NULL) return;
    CvmValue kh = cvm_string_new(vm, "__fython_dumps__", 17);
    CvmValue existing = CVM_UNBOUND;
    if (cvm_dict_get(mod_dict, kh, &existing)) {
        cvm_decref(vm, kh);
        return;
    }
    CvmValue kd = cvm_string_new(vm, "dumps", 5);
    CvmValue dv = CVM_UNBOUND;
    if (cvm_dict_get(mod_dict, kd, &dv)) {
        cvm_dict_set(vm, mod_dict, kh, dv);
    }
    cvm_decref(vm, kd);
    cvm_decref(vm, kh);
    CvmValue kh2 = cvm_string_new(vm, "__fython_loads__", 17);
    CvmValue kl = cvm_string_new(vm, "loads", 5);
    CvmValue lv = CVM_UNBOUND;
    if (cvm_dict_get(mod_dict, kl, &lv)) {
        cvm_dict_set(vm, mod_dict, kh2, lv);
    }
    cvm_decref(vm, kl);
    cvm_decref(vm, kh2);
    CvmValue kdump = cvm_string_new(vm, "dump", 4);
    CvmBuiltinFn *bf = cvm_builtin_fn_new(vm, marshal_m_dump, kdump);
    cvm_dict_set(vm, mod_dict, kdump, cvm_from_obj(bf));
    cvm_decref(vm, cvm_from_obj(bf));
    cvm_decref(vm, kdump);
    CvmValue kload = cvm_string_new(vm, "load", 4);
    CvmBuiltinFn *bl = cvm_builtin_fn_new(vm, marshal_m_load, kload);
    cvm_dict_set(vm, mod_dict, kload, cvm_from_obj(bl));
    cvm_decref(vm, cvm_from_obj(bl));
    cvm_decref(vm, kload);
}
