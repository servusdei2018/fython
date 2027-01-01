//go:build cvm && cgo

package cvm

/*
#include "cvm_cgo_helpers.h"

extern int cvmGoImportModule(uint64_t vm_id, CvmValue name, uint8_t level,
                             uint8_t return_leaf, CvmDict *globals, CvmValue *out_mod);
extern int cvmGoCompileSource(uint64_t vm_id, CvmValue source, CvmValue filename,
                              CvmValue mode, int64_t flags, CvmValue *out_code);
extern int cvmGoNormalizeIdentifier(uint64_t vm_id, char *s, uint32_t n, char *out, uint32_t cap);
extern void cvmGoSysExtras(uint64_t vm_id);
extern int cvmGoExecModuleFile(uint64_t vm_id, CvmValue mod, CvmValue origin, CvmValue loader);

static inline int cvm_go_import_bridge(uint64_t vm_id, CvmValue name, uint8_t level,
                                       uint8_t return_leaf, CvmDict *globals, CvmValue *out_mod) {
    return cvmGoImportModule(vm_id, name, level, return_leaf, globals, out_mod);
}

static inline int cvm_go_compile_bridge(uint64_t vm_id, CvmValue source, CvmValue filename,
                                        CvmValue mode, int64_t flags, CvmValue *out_code) {
    return cvmGoCompileSource(vm_id, source, filename, mode, flags, out_code);
}

static inline CvmGoImportFn cvm_go_import_fn_ptr(void) {
    return cvm_go_import_bridge;
}

static inline CvmGoCompileFn cvm_go_compile_fn_ptr(void) {
    return cvm_go_compile_bridge;
}

static inline int cvm_go_norm_ident_bridge(uint64_t vm_id, const char *s, uint32_t n, char *out, uint32_t cap) {
    return cvmGoNormalizeIdentifier(vm_id, (char *)s, n, out, cap);
}

static inline CvmGoNormIdentFn cvm_go_norm_ident_fn_ptr(void) {
    return cvm_go_norm_ident_bridge;
}

static inline void cvm_go_sys_extras_bridge(uint64_t vm_id) {
    cvmGoSysExtras(vm_id);
}

static inline int cvm_go_exec_module_file_bridge(uint64_t vm_id, CvmValue mod, CvmValue origin, CvmValue loader) {
    return cvmGoExecModuleFile(vm_id, mod, origin, loader);
}

static inline CvmGoSysExtrasFn cvm_go_sys_extras_fn_ptr(void) {
    return cvm_go_sys_extras_bridge;
}

static inline CvmGoExecModuleFileFn cvm_go_exec_module_file_fn_ptr(void) {
    return cvm_go_exec_module_file_bridge;
}

static inline CvmValue cvm_dict_get_cstr(CvmVM *vm, CvmDict *d, const char *key, uint32_t klen, int *found) {
    if (d == NULL) {
        *found = 0;
        return CVM_UNBOUND;
    }
    CvmValue kv = cvm_string_new(vm, key, klen);
    CvmValue out = CVM_UNBOUND;
    *found = cvm_dict_get(d, kv, &out) ? 1 : 0;
    if (*found) {
        cvm_incref(out);
    }
    cvm_decref(vm, kv);
    return out;
}

static inline void cvm_dict_set_cstr(CvmVM *vm, CvmDict *d, const char *key, uint32_t klen, CvmValue val) {
    CvmValue kv = cvm_string_new(vm, key, klen);
    cvm_dict_set(vm, d, kv, val);
    cvm_decref(vm, kv);
}

static inline void cvm_dict_del_cstr(CvmVM *vm, CvmDict *d, const char *key, uint32_t klen) {
    CvmValue kv = cvm_string_new(vm, key, klen);
    cvm_dict_del(vm, d, kv);
    cvm_decref(vm, kv);
}

static inline uint64_t cvm_proxy_handle_id_go(CvmValue v) {
    return ((const CvmGoProxy *)cvm_as_obj(v))->handle_id;
}

static inline CvmDict *cvm_mod_dict(CvmModule *m) {
    return m->dict;
}

static inline CvmModule *cvm_val_as_module(CvmValue v) {
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_MODULE) {
        return (CvmModule *)cvm_as_obj(v);
    }
    return NULL;
}

static inline CvmValue cvm_module_as_val(CvmModule *m) {
    return cvm_from_obj(m);
}

static inline CvmValue cvm_code_as_val(CvmCodeObject *co) {
    return cvm_from_obj(co);
}

static inline void cvm_re_cache_rewrite_val(CvmVM *vm, CvmValue v, CvmValue filename, int depth) {
    if (depth > 64 || !cvm_is_obj(v)) return;
    CvmObjHeader *h = cvm_as_obj(v);
    if (h->kind == CVM_OBJ_CODE) {
        CvmCodeObject *co = (CvmCodeObject *)h;
        cvm_incref(filename);
        cvm_decref(vm, co->filename);
        co->filename = filename;
        for (uint32_t i = 0; i < co->consts_len; i++) {
            cvm_re_cache_rewrite_val(vm, co->consts[i], filename, depth + 1);
        }
    } else if (h->kind == CVM_OBJ_TUPLE) {
        const CvmTuple *t = (const CvmTuple *)h;
        for (uint32_t i = 0; i < t->len; i++) {
            cvm_re_cache_rewrite_val(vm, t->items[i], filename, depth + 1);
        }
    }
}

static inline void cvm_re_cache_rewrite_code_filename(CvmVM *vm, CvmValue code, CvmValue filename) {
    cvm_re_cache_rewrite_val(vm, code, filename, 0);
}

static inline CvmValue cvm_vm_builtins_val(CvmVM *vm) {
    return cvm_from_obj(vm->builtins);
}

static inline CvmList *cvm_val_as_list(CvmValue v) {
    if (cvm_is_obj(v) && cvm_as_obj(v)->kind == CVM_OBJ_LIST) {
        return (CvmList *)cvm_as_obj(v);
    }
    return NULL;
}

static inline void cvm_list_prepend(CvmVM *vm, CvmList *lst, CvmValue val) {
    cvm_list_append(vm, lst, val);
    if (lst->len > 1) {
        CvmValue last = lst->items[lst->len - 1];
        memmove(lst->items + 1, lst->items, (size_t)(lst->len - 1) * sizeof(CvmValue));
        lst->items[0] = last;
    }
}
*/
import "C"

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/pyast"
	"github.com/servusdei2018/fython/pkg/stdlib"
	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

// goExtensionModules lists ONLY true native/extension modules that do not exist as
// pure-Python Lib/*.py modules in pkg/stdlib/lib/. Pure-Python stdlib modules
// (json, collections, functools, datetime, decimal, dataclasses, typing, inspect,
// pathlib, enum, abc, heapq, bisect, etc.) load from .fyc v14 and run natively in CvmVM.
var goExtensionModules = map[string]bool{
	"_ast":                       true,
	"_bisect":                    true,
	"_codecs":                    true,
	"_collections":               true,
	"_colorize":                  true,
	"_contextvars":               true,
	"_csv":                       true,
	"_ctypes":                    true,
	"_datetime":                  true,
	"_decimal":                   true,
	"_frozen_importlib":          true,
	"_frozen_importlib_external": true,
	"_functools":                 true,
	"_hashlib":                   true,
	"_imp":                       true,
	"_io":                        true,
	"_locale":                    true,
	"_multiprocessing":           true,
	"multiprocessing":            true,
	"multiprocessing.context":    true,
	"_operator":                  true,
	"_posixsubprocess":           true,
	"_queue":                     true,
	"_scproxy":                   true,
	"_signal":                    true,
	"_socket":                    true,
	"_sqlite3":                   true,
	"_sre":                       true,
	"_ssl":                       true,
	"_statistics":                true,
	"_string":                    true,
	"_struct":                    true,
	"_thread":                    true,
	"_tokenize":                  true,
	"_tracemalloc":               true,
	"_types":                     true,
	"_typing":                    true,
	"_weakref":                   true,
	"array":                      true,
	"asyncio":                    true,
	"asyncio.base_events":        true,
	"asyncio.coroutines":         true,
	"asyncio.futures":            true,
	"asyncio.subprocess":         true,
	"atexit":                     true,
	"binascii":                   true,
	"cmath":                      true,
	"encodings":                  true,
	"encodings.aliases":          true,
	"encodings.idna":             true,
	"errno":                      true,
	"faulthandler":               true,
	"filecmp":                    true,
	"fcntl":                      true,
	"gc":                         true,
	"gettext":                    true,
	"grp":                        true,
	"io":                         true,
	"itertools":                  true,
	"locale":                     true,
	"marshal":                    true,
	"math":                       true,
	"math.integer":               true,
	"mmap":                       true,
	"netrc":                      true,
	"nt":                         true,
	"operator":                   true,
	"os":                         true,
	"os.path":                    true,
	"pdb":                        true,

	"posix":       true,
	"posixpath":   true,
	"pwd":         true,
	"pyexpat":     true,
	"resource":    true,
	"select":      true,
	"site":        true,
	"termios":     true,
	"threading":   true,
	"time":        true,
	"types":       true,
	"unicodedata": true,
	"venv":        true,
	"weakref":     true,
	"zipimport":   true,
	"zlib":        true,
}

var (
	cvmStdlibFycOnce sync.Once
	cvmStdlibFycDir  string
)

func stdlibFycPath(vfsPath string, optimize int) string {
	cvmStdlibFycOnce.Do(func() {
		cvmStdlibFycDir = filepath.Join(os.TempDir(), fmt.Sprintf("fython-cvm-stdlib-fyc-v%d", vm.FycVersion))
	})
	rel := strings.TrimSuffix(filepath.FromSlash(vfsPath), ".py")
	if optimize > 0 {
		return filepath.Join(cvmStdlibFycDir, fmt.Sprintf("%s.opt-%d.fyc", rel, optimize))
	}
	return filepath.Join(cvmStdlibFycDir, rel+".fyc")
}

func (v *VM) initImportHooks() {
	v.cvm.go_import = C.cvm_go_import_fn_ptr()
	v.cvm.go_compile = C.cvm_go_compile_fn_ptr()
	v.cvm.go_norm_ident = C.cvm_go_norm_ident_fn_ptr()
	v.cvm.go_sys_extras = C.cvm_go_sys_extras_fn_ptr()
	v.cvm.go_exec_module_file = C.cvm_go_exec_module_file_fn_ptr()
	v.initSysModule()
	v.installAsyncBuiltinHelpers()
	// Register lazy 'open' builtin bridged to Go's builtins.open on first call (0 overhead on cold startup).
	openFn := val.NewBuiltinFuncVal("open", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
		goVM, goCtx := v.ensureGoHost()
		goOpen, ok := goVM.Builtins().Get(val.InternString("open"))
		if !ok {
			val.RaiseRuntimeError(ctx, "open builtin not available")
			return val.NoneVal()
		}
		if goOpen.Kind() == val.KindBuiltinFunc {
			return goOpen.AsBuiltinFunc().Fn(goCtx, val.NoneVal(), args, kwnames)
		}
		return val.NoneVal()
	})
	openProxy := v.WrapGoValue(openFn, "builtins", "open")
	kOpen := C.CString("open")
	C.cvm_set_builtin_c(v.cvm, kOpen, 4, openProxy)
	C.free(unsafe.Pointer(kOpen))
	C.cvm_decref(v.cvm, openProxy)
}

// initSysModule initializes C-native sys.path and sys.argv without instantiating the shadow Go host.
func (v *VM) initSysModule() {
	sysName := v.newCvmString("sys")
	sysVal := C.cvm_import_name(v.cvm, sysName)
	C.cvm_decref(v.cvm, sysName)
	sysMod := C.cvm_val_as_module(sysVal)
	if sysMod == nil {
		C.cvm_decref(v.cvm, sysVal)
		return
	}
	sysDict := C.cvm_mod_dict(sysMod)

	// Pure-C sys.getdefaultencoding()/getfilesystemencoding()/_is_gil_enabled():
	// installed here so cold code needs no Go-host fill (Cold Startup stays pure-C).
	C.cvm_sys_install_encoding_fns(v.cvm, sysDict)
	C.cvm_sys_install_displayhook(v.cvm, sysDict)

	// Populate sys.flags as a lightweight C-native object (for warnings/jinja2).
	flagsName := v.newCvmString("flags")
	flagsMod := C.cvm_module_new(v.cvm, flagsName)
	flagsDict := C.cvm_mod_dict(flagsMod)
	setFlag := func(k string, n int64) {
		ck := C.CString(k)
		C.cvm_dict_set_cstr(v.cvm, flagsDict, ck, C.uint32_t(len(k)), C.cvm_from_smi(C.int64_t(n)))
		C.free(unsafe.Pointer(ck))
	}
	setFlag("debug", 0)
	setFlag("inspect", 0)
	setFlag("interactive", 0)
	setFlag("optimize", 0)
	setFlag("dont_write_bytecode", 0)
	setFlag("no_user_site", 0)
	setFlag("no_site", 0)
	setFlag("ignore_environment", 0)
	setFlag("verbose", 0)
	setFlag("bytes_warning", 0)
	setFlag("quiet", 0)
	setFlag("hash_randomization", 1)
	setFlag("isolated", 0)
	setFlag("utf8_mode", 1)
	setFlag("warn_default_encoding", 0)
	setFlag("context_aware_warnings", 0)
	setFlag("int_max_str_digits", 4300)
	kDev := C.CString("dev_mode")
	C.cvm_dict_set_cstr(v.cvm, flagsDict, kDev, 8, C.cvm_val_false())
	C.free(unsafe.Pointer(kDev))
	kSafe := C.CString("safe_path")
	C.cvm_dict_set_cstr(v.cvm, flagsDict, kSafe, 9, C.cvm_val_false())
	C.free(unsafe.Pointer(kSafe))
	kFlags := C.CString("flags")
	C.cvm_dict_set_cstr(v.cvm, sysDict, kFlags, 5, C.cvm_module_as_val(flagsMod))
	C.free(unsafe.Pointer(kFlags))
	C.cvm_decref(v.cvm, C.cvm_module_as_val(flagsMod))
	C.cvm_decref(v.cvm, flagsName)

	warnOpts := C.cvm_list_new(v.cvm, 0)
	kWarn := C.CString("warnoptions")
	C.cvm_dict_set_cstr(v.cvm, sysDict, kWarn, 11, C.cvm_from_obj(unsafe.Pointer(warnOpts)))
	C.free(unsafe.Pointer(kWarn))
	C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(warnOpts)))

	fiName := v.newCvmString("float_info")
	fiMod := C.cvm_module_new(v.cvm, fiName)
	fiDict := C.cvm_mod_dict(fiMod)
	setFIFloat := func(k string, f float64) {
		ck := C.CString(k)
		fv := C.cvm_float_new(v.cvm, C.double(f))
		C.cvm_dict_set_cstr(v.cvm, fiDict, ck, C.uint32_t(len(k)), fv)
		C.free(unsafe.Pointer(ck))
		C.cvm_decref(v.cvm, fv)
	}
	setFIInt := func(k string, n int64) {
		ck := C.CString(k)
		C.cvm_dict_set_cstr(v.cvm, fiDict, ck, C.uint32_t(len(k)), C.cvm_from_smi(C.int64_t(n)))
		C.free(unsafe.Pointer(ck))
	}
	setFIFloat("max", 1.7976931348623157e+308)
	setFIFloat("min", 2.2250738585072014e-308)
	setFIFloat("epsilon", 2.220446049250313e-16)
	setFIInt("max_exp", 1024)
	setFIInt("max_10_exp", 308)
	setFIInt("min_exp", -1021)
	setFIInt("min_10_exp", -307)
	setFIInt("dig", 15)
	setFIInt("mant_dig", 53)
	setFIInt("radix", 2)
	setFIInt("rounds", 1)
	kFI := C.CString("float_info")
	C.cvm_dict_set_cstr(v.cvm, sysDict, kFI, 10, C.cvm_module_as_val(fiMod))
	C.free(unsafe.Pointer(kFI))
	C.cvm_decref(v.cvm, C.cvm_module_as_val(fiMod))
	C.cvm_decref(v.cvm, fiName)

	// Populate sys.argv from RuntimeConfig if set.
	if v.hasRuntimeCfg && len(v.runtimeCfg.Argv) > 0 {
		argvList := C.cvm_list_new(v.cvm, C.uint32_t(len(v.runtimeCfg.Argv)))
		for _, a := range v.runtimeCfg.Argv {
			av := v.newCvmString(a)
			C.cvm_list_append(v.cvm, argvList, av)
			C.cvm_decref(v.cvm, av)
		}
		kArgv := C.CString("argv")
		C.cvm_dict_set_cstr(v.cvm, sysDict, kArgv, 4, C.cvm_from_obj(unsafe.Pointer(argvList)))
		C.free(unsafe.Pointer(kArgv))
		C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(argvList)))
	}

	// Populate sys.path: cwd/"" -> PYTHONPATH/FYTHONPATH -> VIRTUAL_ENV site-packages.
	paths := v.computeInitialSysPath()
	pathList := C.cvm_list_new(v.cvm, C.uint32_t(len(paths)+2))
	for _, p := range paths {
		pv := v.newCvmString(p)
		C.cvm_list_append(v.cvm, pathList, pv)
		C.cvm_decref(v.cvm, pv)
	}
	kPath := C.CString("path")
	C.cvm_dict_set_cstr(v.cvm, sysDict, kPath, 4, C.cvm_from_obj(unsafe.Pointer(pathList)))
	C.free(unsafe.Pointer(kPath))
	C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(pathList)))

	// Populate sys.executable and sys.prefix.
	if exe, err := os.Executable(); err == nil {
		ev := v.newCvmString(exe)
		kExe := C.CString("executable")
		C.cvm_dict_set_cstr(v.cvm, sysDict, kExe, 10, ev)
		C.free(unsafe.Pointer(kExe))
		C.cvm_decref(v.cvm, ev)
	}
	prefix := os.Getenv("VIRTUAL_ENV")
	if prefix == "" {
		prefix = "/usr"
	}
	for _, k := range []string{"prefix", "exec_prefix", "base_prefix", "base_exec_prefix"} {
		pv := v.newCvmString(prefix)
		ck := C.CString(k)
		C.cvm_dict_set_cstr(v.cvm, sysDict, ck, C.uint32_t(len(k)), pv)
		C.free(unsafe.Pointer(ck))
		C.cvm_decref(v.cvm, pv)
	}

	// Populate sys.implementation.name = "cpython" (used by packaging/rich/typing).
	implName := v.newCvmString("implementation")
	impl := C.cvm_module_new(v.cvm, implName)
	C.cvm_decref(v.cvm, implName)
	implDict := C.cvm_mod_dict(impl)
	setStr := func(d *C.CvmDict, k, valStr string) {
		ck := C.CString(k)
		cv := v.newCvmString(valStr)
		C.cvm_dict_set_cstr(v.cvm, d, ck, C.uint32_t(len(k)), cv)
		C.free(unsafe.Pointer(ck))
		C.cvm_decref(v.cvm, cv)
	}
	setStr(sysDict, "abiflags", "")
	setStr(sysDict, "platlibdir", "lib")
	kApi := C.CString("api_version")
	C.cvm_dict_set_cstr(v.cvm, sysDict, kApi, 11, C.cvm_from_smi(1013))
	C.free(unsafe.Pointer(kApi))
	setStr(implDict, "name", "cpython")
	setStr(implDict, "cache_tag", "fython-315")
	setStr(implDict, "_multiarch", "x86_64-linux-gnu")
	// Upgrade sys.version_info to a tuple subclass with .major/.minor/.micro/.releaselevel/.serial
	const viSrc = "class _version_info(tuple):\n" +
		"    major = property(lambda self: self[0])\n" +
		"    minor = property(lambda self: self[1])\n" +
		"    micro = property(lambda self: self[2])\n" +
		"    releaselevel = property(lambda self: self[3])\n" +
		"    serial = property(lambda self: self[4])\n" +
		"version_info = _version_info((3, 15, 0, 'final', 0))\n"
	if viCo, err := compiler.CompileString(viSrc); err == nil {
		if cCode, err := v.lowerCodeObject(viCo); err == nil {
			res := C.cvm_exec_with_globals(v.cvm, cCode, sysDict, nil)
			if res != C.cvm_val_unbound() {
				C.cvm_decref(v.cvm, res)
			}
			C.cvm_clear_exception(v.cvm)
			C.cvm_decref(v.cvm, C.cvm_code_as_val(cCode))
		}
	}
	kVI := C.CString("version_info")
	var hasVI C.int
	viVal := C.cvm_dict_get_cstr(v.cvm, sysDict, kVI, 12, &hasVI)
	C.free(unsafe.Pointer(kVI))
	if hasVI != 0 {
		kVer := C.CString("version")
		C.cvm_dict_set_cstr(v.cvm, implDict, kVer, 7, viVal)
		C.free(unsafe.Pointer(kVer))
		C.cvm_decref(v.cvm, viVal)
	}
	kImpl := C.CString("implementation")
	C.cvm_dict_set_cstr(v.cvm, sysDict, kImpl, 14, C.cvm_module_as_val(impl))
	C.free(unsafe.Pointer(kImpl))
	C.cvm_decref(v.cvm, C.cvm_module_as_val(impl))

	// Populate sys.hash_info (used by fractions/rich).
	hiName := v.newCvmString("hash_info")
	hiMod := C.cvm_module_new(v.cvm, hiName)
	C.cvm_decref(v.cvm, hiName)
	hiDict := C.cvm_mod_dict(hiMod)
	setHiInt := func(k string, n int64) {
		ck := C.CString(k)
		cv := C.cvm_int_from_i64(v.cvm, C.int64_t(n))
		C.cvm_dict_set_cstr(v.cvm, hiDict, ck, C.uint32_t(len(k)), cv)
		C.free(unsafe.Pointer(ck))
		C.cvm_decref(v.cvm, cv)
	}
	setHiInt("width", 64)
	setHiInt("modulus", (1<<61)-1)
	setHiInt("inf", 314159)
	setHiInt("nan", 0)
	setHiInt("imag", 1000003)
	setHiInt("hash_bits", 64)
	setHiInt("seed_bits", 128)
	setHiInt("cutoff", 0)
	setStr(hiDict, "algorithm", "siphash13")
	kHI := C.CString("hash_info")
	C.cvm_dict_set_cstr(v.cvm, sysDict, kHI, 9, C.cvm_module_as_val(hiMod))
	C.free(unsafe.Pointer(kHI))
	C.cvm_decref(v.cvm, C.cvm_module_as_val(hiMod))

	// Go-host sys attributes (meta_path, path_hooks, stdio, excepthook,
	// etc.) are filled lazily on first Go-extension import via
	// ensureSysGoExtras so Cold Startup pays zero Go-host cost.
	// stdlib_module_names below is pure-C and stays eager.

	if func() bool {
		k := C.CString("stdlib_module_names")
		var found C.int
		existing := C.cvm_dict_get_cstr(v.cvm, sysDict, k, 19, &found)
		C.free(unsafe.Pointer(k))
		if found != 0 {
			C.cvm_decref(v.cvm, existing)
			return true
		}
		return false
	}() {
		// already present
	} else {
		names := make(map[string]bool)
		if entries, err := fs.ReadDir(stdlib.StdlibFS, "lib"); err == nil {
			for _, ent := range entries {
				nm := ent.Name()
				if ent.IsDir() {
					names[nm] = true
				} else if strings.HasSuffix(nm, ".py") {
					names[strings.TrimSuffix(nm, ".py")] = true
				}
			}
		}
		for mod := range goExtensionModules {
			top := mod
			if idx := strings.Index(top, "."); idx >= 0 {
				top = top[:idx]
			}
			names[top] = true
		}
		set := C.cvm_set_new(v.cvm, C.uint32_t(len(names)*2+16), true)
		for nm := range names {
			sv := v.newCvmString(nm)
			C.cvm_set_add(v.cvm, set, sv)
			C.cvm_decref(v.cvm, sv)
		}
		k := C.CString("stdlib_module_names")
		C.cvm_dict_set_cstr(v.cvm, sysDict, k, 19, C.cvm_from_obj(unsafe.Pointer(set)))
		C.free(unsafe.Pointer(k))
		C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(set)))
	}

	C.cvm_decref(v.cvm, sysVal)
}

// ensureSysGoExtras fills sys attributes missing from the C-native module
// using the Go host. It runs at most once per VM and only on first
// Go-extension use, keeping Cold Startup free of Go-host cost.
func (v *VM) ensureSysGoExtras() {
	v.sysGoExtrasOnce.Do(func() {
		goVM, _ := v.ensureGoHost()
		if goVM == nil {
			return
		}
		sysGoVal, ok := goVM.Modules().Get(val.InternString("sys"))
		if !ok || !sysGoVal.IsModule() {
			return
		}
		kSys := C.CString("sys")
		var foundMod C.int
		sysVal := C.cvm_dict_get_cstr(v.cvm, v.cvm.modules, kSys, 3, &foundMod)
		C.free(unsafe.Pointer(kSys))
		if foundMod == 0 {
			return
		}
		defer C.cvm_decref(v.cvm, sysVal)
		sysMod := C.cvm_val_as_module(sysVal)
		if sysMod == nil {
			return
		}
		sysDict := C.cvm_mod_dict(sysMod)
		for _, it := range sysGoVal.AsModule().Dict.Items() {
			if !it.Key.IsAnyString() {
				continue
			}
			k := it.Key.AsString()
			ck := C.CString(k)
			var found C.int
			existing := C.cvm_dict_get_cstr(v.cvm, sysDict, ck, C.uint32_t(len(k)), &found)
			if found != 0 {
				C.cvm_decref(v.cvm, existing)
				C.free(unsafe.Pointer(ck))
				continue
			}
			cv := v.goValToCvm(it.Value, "sys", k)
			C.cvm_dict_set_cstr(v.cvm, sysDict, ck, C.uint32_t(len(k)), cv)
			C.cvm_decref(v.cvm, cv)
			C.free(unsafe.Pointer(ck))
		}
	})
}

// syncGoTypingModule exposes the CVM typing module's generic/typevar helper
// functions to the Go host so Generic.__class_getitem__ and
// Generic.__init_subclass__ route through the Python typing implementation.
func (v *VM) syncGoTypingModule(loaded C.CvmValue) {
	pm := C.cvm_val_as_module(loaded)
	if pm == nil {
		return
	}
	cd := C.cvm_mod_dict(pm)
	if cd == nil {
		return
	}
	gvm, _ := v.ensureGoHost()
	if gvm == nil {
		return
	}
	mods := gvm.Modules()
	if mods == nil {
		return
	}
	typingName := val.InternString("typing")
	existing, ok := mods.Get(typingName)
	if !ok || !existing.IsModule() {
		return
	}
	goDict := existing.AsModule().Dict
	for _, name := range []string{
		"_typevar_subst",
		"_paramspec_subst",
		"_paramspec_prepare_subst",
		"_typevartuple_prepare_subst",
		"_generic_class_getitem",
		"_generic_init_subclass",
	} {
		ck := C.CString(name)
		var found C.int
		cv := C.cvm_dict_get_cstr(v.cvm, cd, ck, C.uint32_t(len(name)), &found)
		C.free(unsafe.Pointer(ck))
		if found == 0 {
			C.cvm_decref(v.cvm, cv)
			continue
		}
		gv := v.cvmValToGoVal(cv, nil)
		C.cvm_decref(v.cvm, cv)
		goDict.Set(val.InternString(name), gv)
	}
}

// installPdbModuleHook replaces the minimal Go pdb stub class with a
// CVM-native Python class so stream attributes and monkeypatch identity
// round-trip through CVM values.
func (v *VM) installPdbModuleHook(loaded C.CvmValue) {
	pm := C.cvm_val_as_module(loaded)
	if pm == nil {
		return
	}
	cd := C.cvm_mod_dict(pm)
	if cd == nil {
		return
	}
	co, err := compiler.CompileString(cvmPdbSrc)
	if err != nil {
		return
	}
	cCode, err := v.lowerCodeObject(co)
	if err != nil {
		return
	}
	res := C.cvm_exec_with_globals(v.cvm, cCode, cd, nil)
	if res != C.cvm_val_unbound() {
		C.cvm_decref(v.cvm, res)
	}
	if C.cvm_vm_has_exc(v.cvm) != 0 {
		C.cvm_clear_exception(v.cvm)
	}
}

const cvmPdbSrc = `class Pdb:
    def __init__(self, completekey="tab", stdin=None, stdout=None, **kwargs):
        import sys
        if stdin is None:
            stdin = sys.__stdin__
        if stdout is None:
            stdout = sys.__stdout__
        self.completekey = completekey
        self.stdin = stdin
        self.stdout = stdout

def set_trace(*args, **kwargs):
    return None

def post_mortem(*args, **kwargs):
    return None
`

func (v *VM) computeInitialSysPath() []string {
	var paths []string
	seen := make(map[string]bool)
	addPath := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		paths = append(paths, p)
	}

	ignoreEnv := v.hasRuntimeCfg && (v.runtimeCfg.IgnoreEnv || v.runtimeCfg.Isolated)
	if !ignoreEnv {
		for _, envName := range []string{"FYTHONPATH", "PYTHONPATH"} {
			if raw := os.Getenv(envName); raw != "" {
				for _, dir := range filepath.SplitList(raw) {
					addPath(dir)
				}
			}
		}
	}

	addPath(".")

	// Discover VIRTUAL_ENV site-packages (and .pth files).
	if !ignoreEnv {
		if venv := os.Getenv("VIRTUAL_ENV"); venv != "" {
			addSitePackagesFromRoot(venv, addPath)
		}
	}
	return paths
}

func addSitePackagesFromRoot(root string, addPath func(string)) {
	var candidates []string
	if runtime.GOOS == "windows" {
		candidates = append(candidates, filepath.Join(root, "Lib", "site-packages"))
	} else {
		libDir := filepath.Join(root, "lib")
		if entries, err := os.ReadDir(libDir); err == nil {
			for _, ent := range entries {
				if ent.IsDir() && strings.HasPrefix(ent.Name(), "python") {
					sp := filepath.Join(libDir, ent.Name(), "site-packages")
					if info, err := os.Stat(sp); err == nil && info.IsDir() {
						candidates = append(candidates, sp)
					}
				}
			}
		}
	}
	for _, sp := range candidates {
		addPath(sp)
		if entries, err := os.ReadDir(sp); err == nil {
			for _, ent := range entries {
				if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".pth") {
					continue
				}
				data, err := os.ReadFile(filepath.Join(sp, ent.Name()))
				if err != nil {
					continue
				}
				for _, line := range strings.Split(string(data), "\n") {
					line = strings.TrimSpace(line)
					if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "import ") {
						continue
					}
					if !filepath.IsAbs(line) {
						line = filepath.Join(sp, line)
					}
					if info, err := os.Stat(line); err == nil && info.IsDir() {
						addPath(line)
					}
				}
			}
		}
	}
}

// PrependSysPath inserts dir at sys.path[0].
func (v *VM) PrependSysPath(dir string) {
	v.drainPendingDecrefs()
	kSys := C.CString("sys")
	var found C.int
	sysVal := C.cvm_dict_get_cstr(v.cvm, v.cvm.modules, kSys, 3, &found)
	C.free(unsafe.Pointer(kSys))
	if found == 0 {
		return
	}
	defer C.cvm_decref(v.cvm, sysVal)
	sysMod := C.cvm_val_as_module(sysVal)
	if sysMod == nil {
		return
	}
	kPath := C.CString("path")
	pathVal := C.cvm_dict_get_cstr(v.cvm, C.cvm_mod_dict(sysMod), kPath, 4, &found)
	C.free(unsafe.Pointer(kPath))
	if found == 0 {
		return
	}
	defer C.cvm_decref(v.cvm, pathVal)
	if lst := C.cvm_val_as_list(pathVal); lst != nil {
		dv := v.newCvmString(dir)
		C.cvm_list_prepend(v.cvm, lst, dv)
		C.cvm_decref(v.cvm, dv)
	}
}

func (v *VM) liveSysPath() []string {
	kSys := C.CString("sys")
	var found C.int
	sysVal := C.cvm_dict_get_cstr(v.cvm, v.cvm.modules, kSys, 3, &found)
	C.free(unsafe.Pointer(kSys))
	if found == 0 {
		return v.computeInitialSysPath()
	}
	defer C.cvm_decref(v.cvm, sysVal)
	sysMod := C.cvm_val_as_module(sysVal)
	if sysMod == nil {
		return v.computeInitialSysPath()
	}
	kPath := C.CString("path")
	pathVal := C.cvm_dict_get_cstr(v.cvm, C.cvm_mod_dict(sysMod), kPath, 4, &found)
	C.free(unsafe.Pointer(kPath))
	if found == 0 {
		return v.computeInitialSysPath()
	}
	defer C.cvm_decref(v.cvm, pathVal)
	return v.cvmListToStrings(pathVal)
}

func (v *VM) cvmListToStrings(lv C.CvmValue) []string {
	if C.cvm_val_as_list(lv) == nil {
		return nil
	}
	n := uint32(C.cvm_list_len(lv))
	out := make([]string, 0, n)
	for i := range n {
		item := C.cvm_list_item(lv, C.uint32_t(i))
		if s, ok := v.cvmValToGo(item).(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func (v *VM) resolveRelativeImportC(name string, level int, globals *C.CvmDict) (string, error) {
	if level == 0 {
		return name, nil
	}
	var basePkg string
	if globals != nil {
		kPkg := C.CString("__package__")
		var found C.int
		pkgVal := C.cvm_dict_get_cstr(v.cvm, globals, kPkg, 11, &found)
		C.free(unsafe.Pointer(kPkg))
		if found != 0 {
			if s, ok := v.cvmValToGo(pkgVal).(string); ok && s != "" {
				basePkg = s
			}
			C.cvm_decref(v.cvm, pkgVal)
		}
		if basePkg == "" {
			kName := C.CString("__name__")
			nameVal := C.cvm_dict_get_cstr(v.cvm, globals, kName, 8, &found)
			C.free(unsafe.Pointer(kName))
			if found != 0 {
				if nameStr, ok := v.cvmValToGo(nameVal).(string); ok && nameStr != "" {
					kPath := C.CString("__path__")
					var hasPath C.int
					pv := C.cvm_dict_get_cstr(v.cvm, globals, kPath, 8, &hasPath)
					C.free(unsafe.Pointer(kPath))
					if hasPath != 0 {
						C.cvm_decref(v.cvm, pv)
						basePkg = nameStr
					} else if idx := strings.LastIndex(nameStr, "."); idx >= 0 {
						basePkg = nameStr[:idx]
					}
				}
				C.cvm_decref(v.cvm, nameVal)
			}
		}
	}
	if basePkg == "" {
		return "", fmt.Errorf("ImportError: attempted relative import with no known parent package")
	}
	parts := strings.Split(basePkg, ".")
	steps := level - 1
	if steps >= len(parts) {
		return "", fmt.Errorf("ImportError: attempted relative import beyond top-level package")
	}
	rem := append([]string(nil), parts[:len(parts)-steps]...)
	if name != "" {
		rem = append(rem, name)
	}
	if len(rem) == 0 {
		return "", fmt.Errorf("ImportError: attempted relative import beyond top-level package")
	}
	return strings.Join(rem, "."), nil
}

func (v *VM) lookupCachedModule(name string) (C.CvmValue, bool) {
	cn := C.CString(name)
	var found C.int
	mv := C.cvm_dict_get_cstr(v.cvm, v.cvm.modules, cn, C.uint32_t(len(name)), &found)
	C.free(unsafe.Pointer(cn))
	if found == 0 {
		return C.cvm_val_unbound(), false
	}
	return mv, true
}

func diskFallbackFycPath(filePath string, optimize int) string {
	cvmStdlibFycOnce.Do(func() {
		cvmStdlibFycDir = filepath.Join(os.TempDir(), fmt.Sprintf("fython-cvm-stdlib-fyc-v%d", vm.FycVersion))
	})
	sum := sha256.Sum256([]byte(filePath))
	key := hex.EncodeToString(sum[:12])
	if optimize > 0 {
		return filepath.Join(cvmStdlibFycDir, "sys", fmt.Sprintf("%s.opt-%d.fyc", key, optimize))
	}
	return filepath.Join(cvmStdlibFycDir, "sys", key+".fyc")
}

// textIOWrapperSubclass builds (once) a Go-host subclass of io.TextIOWrapper
// adding seek/tell/truncate/seekable delegating to the wrapped binary buffer.
// The Go-host TextIOWrapper lacks these methods (it inherits the raising
// ioBase defaults), which breaks pytest capture (EncodedFile.seek) on CVM.
func (v *VM) textIOWrapperSubclass(goMod *val.PyModule) *val.PyType {
	v.textIOWrapperOnce.Do(func() {
		tv, ok := goMod.Dict.Get(val.InternString("TextIOWrapper"))
		if !ok || !tv.IsType() {
			return
		}
		base := tv.AsType()
		if uv, ok := goMod.Dict.Get(val.InternString("UnsupportedOperation")); ok && uv.IsType() {
			v.textIOWrapperUnsupported = uv.AsType()
		}
		sub := val.MustNewType("TextIOWrapper", []*val.PyType{base}, nil)
		sub.Dict.Set(val.InternString("__module__"), val.NewStringVal("io"))
		sub.Dict.Set(val.InternString("__qualname__"), val.NewStringVal("TextIOWrapper"))
		sub.Slots.TpIter = base.Slots.TpIter
		sub.Slots.TpIterNext = base.Slots.TpIterNext
		delegate := func(mname string) func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
				unsupported := func() val.Value {
					et := v.textIOWrapperUnsupported
					if et == nil {
						et = val.OSErrorType
					}
					ctx.Raise(val.NewException(et, mname))
					return val.NoneVal()
				}
				if len(args) < 1 {
					val.RaiseTypeError(ctx, mname+"() missing self")
					return val.NoneVal()
				}
				buf := val.GetAttrCtx(ctx, args[0], val.InternString("buffer"))
				if ctx.HasException() {
					ctx.ClearException()
					return unsupported()
				}
				fn := val.GetAttrCtx(ctx, buf, val.InternString(mname))
				if ctx.HasException() {
					return val.NoneVal()
				}
				res := ctx.Call(fn, args[1:], kwnames)
				if mname == "seekable" && ctx.HasException() {
					ctx.ClearException()
					return val.BoolVal(false)
				}
				return res
			}
		}
		for _, mname := range []string{"seek", "tell", "seekable"} {
			sub.Dict.Set(val.InternString(mname), val.NewBuiltinFuncVal(mname, delegate(mname)))
		}
		// truncate: delegate to the buffer when it supports it (BytesIO),
		// otherwise resize the underlying file (Go FileIO has no truncate
		// method; pytest capture relies on this in snap()). The fd is
		// reopened by path first because Go-host os.NewFile wrappers
		// created elsewhere for the same fd can be finalized (closing it)
		// by the time we run.
		sub.Dict.Set(val.InternString("truncate"), val.NewBuiltinFuncVal("truncate", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				val.RaiseTypeError(ctx, "truncate() missing self")
				return val.NoneVal()
			}
			buf := val.GetAttrCtx(ctx, args[0], val.InternString("buffer"))
			if ctx.HasException() {
				ctx.ClearException()
				et := v.textIOWrapperUnsupported
				if et == nil {
					et = val.OSErrorType
				}
				ctx.Raise(val.NewException(et, "truncate"))
				return val.NoneVal()
			}
			if fn, ok := val.LookupAttrOptional(ctx, buf, val.InternString("truncate")); ok {
				return ctx.Call(fn, args[1:], kwnames)
			}
			ctx.ClearException()
			fdFn := val.GetAttrCtx(ctx, buf, val.InternString("fileno"))
			if ctx.HasException() {
				return val.NoneVal()
			}
			fdVal := ctx.Call(fdFn, nil, nil)
			if ctx.HasException() {
				return val.NoneVal()
			}
			if !fdVal.IsInt64() {
				val.RaiseTypeError(ctx, "fileno() returned non-int")
				return val.NoneVal()
			}
			fd := fdVal.AsInt64()
			size := int64(-1)
			if len(args) > 1 && !args[1].IsNone() && args[1].IsInt64() {
				size = args[1].AsInt64()
			}
			if size < 0 {
				tellFn := val.GetAttrCtx(ctx, buf, val.InternString("tell"))
				if ctx.HasException() {
					return val.NoneVal()
				}
				tv := ctx.Call(tellFn, nil, nil)
				if ctx.HasException() {
					return val.NoneVal()
				}
				if tv.IsInt64() {
					size = tv.AsInt64()
				}
			}
			// The Go-host os layer assigns virtual fd numbers backed by a
			// registry; the raw syscall fd differs. Resolve the real fd by
			// matching (dev, ino) from os.fstat(virtual) against OS fds.
			realfd := int(fd)
			{
				goVM, goCtx := v.ensureGoHost()
				if osMod, err := goVM.ImportModule("os", 0, true, nil); err == nil {
					if fsFn, ok := val.LookupAttrOptional(goCtx, osMod, val.InternString("fstat")); ok {
						stVal := goCtx.Call(fsFn, []val.Value{fdVal}, nil)
						if !goCtx.HasException() {
							var ino, dev int64 = -1, -1
							if stVal.IsTuple() {
								items := stVal.AsTuple().Items
								if len(items) > 2 && items[1].IsInt64() && items[2].IsInt64() {
									ino = items[1].AsInt64()
									dev = items[2].AsInt64()
								}
							} else {
								if iv := val.GetAttrCtx(goCtx, stVal, val.InternString("st_ino")); iv.IsInt64() {
									ino = iv.AsInt64()
								}
								if dv := val.GetAttrCtx(goCtx, stVal, val.InternString("st_dev")); dv.IsInt64() {
									dev = dv.AsInt64()
								}
								goCtx.ClearException()
							}
							if ino >= 0 && dev >= 0 {
								for cand := 0; cand < 1024; cand++ {
									var cst syscall.Stat_t
									if err := syscall.Fstat(cand, &cst); err != nil {
										continue
									}
									if int64(cst.Ino) == ino && int64(cst.Dev) == dev {
										realfd = cand
										break
									}
								}
							}
						} else {
							goCtx.ClearException()
						}
					}
				}
			}
			if err := syscall.Ftruncate(realfd, size); err != nil {
				ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
				return val.NoneVal()
			}
			return val.Int64Val(size)
		}))
		// The Go-host IOBase.readlines loop drives readline through an
		// unbound lookup that returns empty on this subclass; drive the
		// Python-level readline method instead.
		sub.Dict.Set(val.InternString("readlines"), val.NewBuiltinFuncVal("readlines", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
			if len(args) < 1 {
				val.RaiseTypeError(ctx, "readlines() missing self")
				return val.NoneVal()
			}
			self := args[0]
			hint := int64(0)
			if len(args) > 1 && args[1].IsInt64() {
				hint = args[1].AsInt64()
			}
			rlFn := val.GetAttrCtx(ctx, self, val.InternString("readline"))
			if ctx.HasException() {
				return val.NoneVal()
			}
			var lines []val.Value
			var total int64
			for {
				line := ctx.Call(rlFn, nil, nil)
				if ctx.HasException() {
					return val.NoneVal()
				}
				if !line.IsAnyString() || len(line.AsString()) == 0 {
					break
				}
				lines = append(lines, line)
				total += int64(len(line.AsString()))
				if hint > 0 && total >= hint {
					break
				}
			}
			return val.NewListVal(lines...)
		}))
		v.textIOWrapperSub = sub
	})
	return v.textIOWrapperSub
}

// mathIscloseValue provides math.isclose, which the Go-host math module lacks.
func mathIscloseValue() val.Value {
	return val.NewBuiltinFuncVal("isclose", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
		toFloat := func(x val.Value) (float64, bool) {
			switch {
			case x.IsFloat64():
				return x.AsFloat64(), true
			case x.IsInt64():
				return float64(x.AsInt64()), true
			case x.IsBool():
				if x.AsBool() {
					return 1, true
				}
				return 0, true
			}
			return 0, false
		}
		nkw := len(kwnames)
		if len(args) < nkw {
			val.RaiseTypeError(ctx, "isclose() requires 2-4 arguments")
			return val.NoneVal()
		}
		pos := args[:len(args)-nkw]
		if len(pos) < 2 || len(pos) > 4 {
			val.RaiseTypeError(ctx, "isclose() requires 2-4 arguments")
			return val.NoneVal()
		}
		a, okA := toFloat(pos[0])
		b, okB := toFloat(pos[1])
		if !okA || !okB {
			val.RaiseTypeError(ctx, "isclose() arguments must be numbers")
			return val.NoneVal()
		}
		relTol, absTol := 1e-09, 0.0
		if len(pos) > 2 {
			rt, ok := toFloat(pos[2])
			if !ok {
				val.RaiseTypeError(ctx, "isclose() rel_tol must be a number")
				return val.NoneVal()
			}
			relTol = rt
		}
		if len(pos) > 3 {
			at, ok := toFloat(pos[3])
			if !ok {
				val.RaiseTypeError(ctx, "isclose() abs_tol must be a number")
				return val.NoneVal()
			}
			absTol = at
		}
		for i, kw := range kwnames {
			kv := args[len(pos)+i]
			fv, ok := toFloat(kv)
			if !ok {
				val.RaiseTypeError(ctx, "isclose() arguments must be numbers")
				return val.NoneVal()
			}
			switch kw.AsString() {
			case "rel_tol":
				relTol = fv
			case "abs_tol":
				absTol = fv
			default:
				val.RaiseTypeError(ctx, "isclose() got an unexpected keyword argument")
				return val.NoneVal()
			}
		}
		if a == b {
			return val.BoolVal(true)
		}
		if math.IsNaN(a) || math.IsNaN(b) || math.IsInf(a, 0) || math.IsInf(b, 0) {
			return val.BoolVal(false)
		}
		diff := math.Abs(a - b)
		limit := math.Max(relTol*math.Max(math.Abs(a), math.Abs(b)), absTol)
		return val.BoolVal(diff <= limit)
	})
}

type nativeModuleAttrKey struct {
	mod  string
	attr string
}

type nativeModuleAttrBuilder func(v *VM, modName, attrName string, goMod *val.PyModule) (C.CvmValue, bool, bool)

var nativeModuleAttrRegistry = map[nativeModuleAttrKey]nativeModuleAttrBuilder{
	{"io", "TextIOWrapper"}: func(v *VM, modName, attrName string, goMod *val.PyModule) (C.CvmValue, bool, bool) {
		if sub := v.textIOWrapperSubclass(goMod); sub != nil {
			return v.goValToCvm(val.TypeVal(sub), modName, attrName), true, true
		}
		return 0, false, false
	},
	{"gc", "get_objects"}: func(v *VM, _, attrName string, _ *val.PyModule) (C.CvmValue, bool, bool) {
		an := v.newCvmString(attrName)
		cv := C.cvm_gc_get_objects_builtin(v.cvm, an)
		C.cvm_decref(v.cvm, an)
		return cv, true, true
	},
	{"gc", "collect"}: func(v *VM, _, attrName string, _ *val.PyModule) (C.CvmValue, bool, bool) {
		an := v.newCvmString(attrName)
		cv := C.cvm_gc_collect_builtin(v.cvm, an)
		C.cvm_decref(v.cvm, an)
		return cv, true, true
	},
	{"gc", "get_referrers"}: func(v *VM, _, attrName string, _ *val.PyModule) (C.CvmValue, bool, bool) {
		an := v.newCvmString(attrName)
		cv := C.cvm_gc_get_referrers_builtin(v.cvm, an)
		C.cvm_decref(v.cvm, an)
		return cv, true, true
	},
	{"_weakref", "ref"}:           buildWeakrefNativeAttr(0),
	{"weakref", "ref"}:            buildWeakrefNativeAttr(0),
	{"_weakref", "ReferenceType"}: buildWeakrefNativeAttr(0),
	{"weakref", "ReferenceType"}:  buildWeakrefNativeAttr(0),
	{"_weakref", "proxy"}:         buildWeakrefNativeAttr(1),
	{"weakref", "proxy"}:          buildWeakrefNativeAttr(1),
	{"threading", "local"}: func(v *VM, _, _ string, _ *val.PyModule) (C.CvmValue, bool, bool) {
		if v.cvm.type_thread_local != nil {
			return C.cvm_from_obj(unsafe.Pointer(v.cvm.type_thread_local)), false, true
		}
		return 0, false, false
	},
	{"_thread", "_local"}: func(v *VM, _, _ string, _ *val.PyModule) (C.CvmValue, bool, bool) {
		if v.cvm.type_thread_local != nil {
			return C.cvm_from_obj(unsafe.Pointer(v.cvm.type_thread_local)), false, true
		}
		return 0, false, false
	},
	{"math", "isclose"}: func(v *VM, modName, attrName string, _ *val.PyModule) (C.CvmValue, bool, bool) {
		return v.goValToCvm(mathIscloseValue(), modName, attrName), true, true
	},
	{"cmath", "isclose"}: func(v *VM, modName, attrName string, goMod *val.PyModule) (C.CvmValue, bool, bool) {
		if gv, ok := goMod.Dict.Get(val.InternString(attrName)); ok {
			return v.goValToCvm(gv, modName, attrName), true, true
		}
		return 0, false, false
	},
}

func buildWeakrefNativeAttr(proxyFlag C.int) nativeModuleAttrBuilder {
	return func(v *VM, modName, attrName string, goMod *val.PyModule) (C.CvmValue, bool, bool) {
		gv, ok := goMod.Dict.Get(val.InternString(attrName))
		if !ok {
			return 0, false, false
		}
		orig := v.goValToCvm(gv, modName, attrName)
		an := v.newCvmString(attrName)
		cv := C.cvm_weakref_builtin(v.cvm, proxyFlag, orig, an)
		C.cvm_decref(v.cvm, orig)
		C.cvm_decref(v.cvm, an)
		return cv, true, true
	}
}

func (v *VM) resolveNativeModuleAttr(modName, attrName string, goMod *val.PyModule) (C.CvmValue, bool, bool) {
	if fn, ok := nativeModuleAttrRegistry[nativeModuleAttrKey{mod: modName, attr: attrName}]; ok {
		return fn(v, modName, attrName, goMod)
	}
	return 0, false, false
}

// eagerAllAttrsModules lists small/medium Go-backed stdlib modules whose
// attributes are eagerly populated during the single import crossing so
// subsequent attribute reads hit CVM module dicts directly with 0 CGO crossings.
var eagerAllAttrsModules = map[string]bool{
	"cmath":                      true,
	"math":                       true,
	"_hashlib":                   true,
	"_frozen_importlib":          true,
	"_frozen_importlib_external": true,
	"select":                     true,
	"_weakref":                   true,
	"_thread":                    true,
	"types":                      true,
	"os.path":                    true,
	"_collections":               true,
	"errno":                      true,
	"_bisect":                    true,
	"_contextvars":               true,
	"_struct":                    true,
}

// eagerHotAttrsByModule lists frequently accessed non-primitive attributes for
// larger OS-facing Go-backed modules so import-time lookups avoid lazy
// __getattr__ crossings without wrapping rarely used syscalls.
var eagerHotAttrsByModule = map[string]map[string]bool{
	"os": {
		"path": true, "environ": true, "fspath": true, "fsencode": true, "fsdecode": true,
		"getcwd": true, "listdir": true, "stat": true, "lstat": true, "scandir": true,
		"access": true, "open": true, "close": true, "read": true, "write": true,
		"unlink": true, "remove": true, "rename": true, "replace": true, "mkdir": true,
		"makedirs": true, "rmdir": true, "chmod": true, "umask": true, "getpid": true,
		"getppid": true, "getuid": true, "geteuid": true, "uname": true, "urandom": true,
		"cpu_count": true, "isatty": true, "getenv": true, "putenv": true, "unsetenv": true,
		"error": true, "PathLike": true, "stat_result": true, "DirEntry": true,
		"supports_dir_fd": true, "supports_effective_ids": true, "supports_fd": true,
		"supports_follow_symlinks": true, "supports_bytes_environ": true, "_exit": true,
		"sysconf": true, "confstr": true, "strerror": true, "waitpid": true, "pipe": true,
		"dup": true, "dup2": true, "kill": true, "fork": true, "execve": true,
	},
	"nt": {
		"environ": true, "fspath": true, "fsencode": true, "fsdecode": true,
		"getcwd": true, "listdir": true, "stat": true, "lstat": true, "scandir": true,
		"access": true, "open": true, "close": true, "read": true, "write": true,
		"unlink": true, "remove": true, "rename": true, "replace": true, "mkdir": true,
		"rmdir": true, "chmod": true, "getpid": true, "urandom": true, "cpu_count": true,
		"isatty": true, "error": true, "stat_result": true, "DirEntry": true,
		"_getfullpathname": true, "_path_splitroot": true, "_path_normpath": true,
		"_path_isdir": true, "_path_isfile": true, "_path_exists": true,
	},
}

const cvmOSWalkSrc = `def walk(top, topdown=True, onerror=None, followlinks=False):
    import os
    try:
        names = os.listdir(top)
    except OSError as err:
        if onerror is not None:
            onerror(err)
        return
    dirs = []
    nondirs = []
    for name in names:
        full = os.path.join(top, name)
        try:
            is_dir = os.path.isdir(full)
        except OSError:
            is_dir = False
        if is_dir:
            dirs.append(name)
        else:
            nondirs.append(name)
    if topdown:
        yield top, dirs, nondirs
        for name in dirs:
            full = os.path.join(top, name)
            if not followlinks and os.path.islink(full):
                continue
            for item in walk(full, topdown, onerror, followlinks):
                yield item
    else:
        for name in dirs:
            full = os.path.join(top, name)
            if not followlinks and os.path.islink(full):
                continue
            for item in walk(full, topdown, onerror, followlinks):
                yield item
        yield top, dirs, nondirs
`

// hostImportModuleForGo exposes a CVM module to the Go host for a native
// extension's PyImport_Import call, so the extension observes the same
// module/class/exception objects as CVM user code. The view is live: a PEP 562
// __getattr__ resolves every attribute against the CVM module at access time,
// so monkeypatching the CVM module (e.g. time.time) is seen by the extension,
// and CVM classes surface as Go mirror types so isinstance/issubclass and
// exception-type checks accept CVM objects. Returns false when the name is not
// a CVM-owned module, so the Go host imports it normally.
func (v *VM) hostImportModuleForGo(name string) (val.Value, bool) {
	if v.cvm == nil || name == "sys" {
		return val.NoneVal(), false
	}
	// If the Go host can import this module natively, hand the native
	// extension the real module instead of a synthetic live view. A live view
	// mirrors CVM classes as Go mirror types and only carries the attributes
	// the CVM module materialized so far; extensions that inspect module
	// metadata or class registration during PyInit (e.g. an ABC `register`
	// call on a mirrored collections.abc type) fail on the view but succeed on
	// the real module, exactly as on the pure-Go engine. The live view is kept
	// for modules that exist only in the CVM (no Go-host counterpart), where
	// the extension must observe the CVM instance (monkeypatches, sys.modules
	// writes).
	// When the module belongs to a loaded native extension's package and is
	// already live in the CVM, return the CVM live view instead of importing a
	// second Go-side copy. Otherwise the extension's isinstance/issubclass
	// checks compare a Go class against the CVM mirror of the same class (e.g.
	// hashes.Hash(hashes.SHA256()) checking hashes.HashAlgorithm).
	preferCvm := false
	if v.extOwnedAny.Load() {
		top := name
		if idx := strings.IndexByte(name, '.'); idx >= 0 {
			top = name[:idx]
		}
		v.pendingMu.Lock()
		preferCvm = v.extOwned[top]
		v.pendingMu.Unlock()
	}
	if !preferCvm && v.goVM != nil && !v.inHostImportHook {
		v.inHostImportHook = true
		hv, err := v.goVM.ImportModule(name, 0, true, nil)
		v.inHostImportHook = false
		if err == nil && hv.IsModule() {
			return val.NoneVal(), false
		}
	}
	cv, ok := v.lookupCachedModule(name)
	if !ok && preferCvm && v.goHostHasModule(name) {
		return val.NoneVal(), false
	}
	if !ok && strings.ContainsRune(name, '.') {
		if v.hasCachedAncestorModule(name) {
			cn := v.newCvmString(name)
			impFn := C.cvm_importlib_import_module_fn(v.cvm)
			top := C.cvm_call_value(v.cvm, impFn, &cn, 1, nil)
			C.cvm_decref(v.cvm, impFn)
			C.cvm_decref(v.cvm, cn)
			if top != C.cvm_val_unbound() {
				cv = top
				ok = true
			} else if C.cvm_vm_has_exc(v.cvm) != 0 {
				if C.GoString(&v.cvm.exc_type[0]) == "ModuleNotFoundError" {
					C.cvm_clear_exception(v.cvm)
				}
			}
		}
	}
	if !ok {
		return val.NoneVal(), false
	}
	pm := C.cvm_val_as_module(cv)
	if pm == nil {
		C.cvm_decref(v.cvm, cv)
		return val.NoneVal(), false
	}
	// Hold the CVM module for the lifetime of the live view; released at Close.
	return v.wrapCvmModuleForGo(name, cv), true
}

func (v *VM) wrapCvmModuleForGo(name string, cvModule C.CvmValue) val.Value {
	v.pendingMu.Lock()
	v.hostImportRefs = append(v.hostImportRefs, cvModule)
	v.pendingMu.Unlock()

	goMod := val.NewModuleVal(name, "")
	goMod.AsModule().LiveGetAttr = true
	gd := goMod.AsModule().Dict
	gd.Set(val.InternString("__name__"), val.NewStringVal(name))

	// Eagerly mirror the CVM module's attributes into the Go view. A PEP 562
	// __getattr__ alone only covers attribute access; `from <mod> import *`
	// and `from <mod> import name` resolve through the module dict, so a view
	// carrying only __name__ breaks native extensions that import an
	// already-loaded CVM module during PyInit (e.g. a Cython/Rust extension
	// that pulls in collections.abc). Module-valued attributes are left lazy
	// to avoid recursive eager wrapping.
	if pm := C.cvm_val_as_module(cvModule); pm != nil {
		cDict := C.cvm_mod_dict(pm)
		n := int(C.cvm_dict_nentries(cDict))
		for i := 0; i < n; i++ {
			var ck, cval C.CvmValue
			if !bool(C.cvm_dict_entry_at_idx(cDict, C.uint32_t(i), &ck, &cval)) {
				continue
			}
			kKind := int(C.cvm_val_kind_go(ck))
			if kKind != 101 && kKind != int(C.CVM_OBJ_STRING) {
				continue
			}
			k := v.cvmStringValFromC(ck, kKind).AsString()
			if k == "__builtins__" || k == "__name__" {
				continue
			}
			kind := int(C.cvm_val_kind_go(cval))
			if kind == int(C.CVM_OBJ_MODULE) {
				continue
			}
			interned := val.InternString(k)
			if _, exists := gd.Get(interned); exists {
				continue
			}
			if kind == int(C.CVM_OBJ_TYPE) {
				gd.Set(interned, val.TypeVal(v.mirroredGoTypeForCvm(unsafe.Pointer(uintptr(cval)))))
			} else {
				gd.Set(interned, v.cvmValToGoVal(cval, nil))
			}
		}
	}

	gd.Set(val.InternString("__getattr__"), val.NewBuiltinFuncVal("__getattr__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) < 1 || v.cvm == nil {
			return val.NoneVal()
		}
		attr := args[0].AsString()
		kn := v.newCvmString(attr)
		av := C.cvm_getattr(v.cvm, cvModule, kn)
		C.cvm_decref(v.cvm, kn)
		if av == C.cvm_val_unbound() {
			if C.cvm_vm_has_exc(v.cvm) != 0 {
				C.cvm_clear_exception(v.cvm)
			}
			if ctx != nil {
				val.RaiseAttributeError(ctx, goMod.Type(), args[0])
			}
			return val.NoneVal()
		}
		defer C.cvm_decref(v.cvm, av)
		if int(C.cvm_val_kind_go(av)) == int(C.CVM_OBJ_TYPE) {
			return val.TypeVal(v.mirroredGoTypeForCvm(unsafe.Pointer(uintptr(av))))
		}
		if int(C.cvm_val_kind_go(av)) == int(C.CVM_OBJ_MODULE) {
			C.cvm_incref(av)
			return v.wrapCvmModuleForGo(name+"."+attr, av)
		}
		return v.cvmValToGoVal(av, nil)
	}))
	return goMod
}

func (v *VM) materializeNativeExtensionDirect(name, filePath string) (C.CvmValue, error) {
	v.ensureSysGoExtras()
	rollbackExtOwned := v.markExtOwned(name)
	goVM, _ := v.ensureGoHost()
	goModVal, submods, err := goVM.ImportNativeExtensionDirect(name, filePath)
	if err != nil {
		rollbackExtOwned()
		return C.cvm_val_unbound(), err
	}
	modV := v.wrapGoModuleValue(name, goModVal)
	if len(submods) > 0 {
		subNames := make([]string, 0, len(submods))
		for subName := range submods {
			subNames = append(subNames, subName)
		}
		sort.Strings(subNames)
		for _, subName := range subNames {
			subVal := submods[subName]
			subModV := v.wrapGoModuleValue(subName, subVal)
			// Also attach leaf attribute onto parent module if parent is already cached.
			if idx := strings.LastIndex(subName, "."); idx >= 0 {
				parentName := subName[:idx]
				leaf := subName[idx+1:]
				if pVal, ok := v.lookupCachedModule(parentName); ok {
					if pm := C.cvm_val_as_module(pVal); pm != nil {
						cl := C.CString(leaf)
						C.cvm_dict_set_cstr(v.cvm, C.cvm_mod_dict(pm), cl, C.uint32_t(len(leaf)), subModV)
						C.free(unsafe.Pointer(cl))
					}
					C.cvm_decref(v.cvm, pVal)
				}
			}
			C.cvm_decref(v.cvm, subModV)
		}
	}
	return modV, nil
}

func (v *VM) wrapGoModuleValue(name string, goModVal val.Value) C.CvmValue {
	if !goModVal.IsModule() {
		return v.goValToCvm(goModVal, name, name)
	}
	cName := v.newCvmString(name)
	cMod := C.cvm_module_new(v.cvm, cName)
	cDict := C.cvm_mod_dict(cMod)
	kName := C.CString("__name__")
	C.cvm_dict_set_cstr(v.cvm, cDict, kName, 8, cName)
	C.free(unsafe.Pointer(kName))
	C.cvm_dict_set(v.cvm, v.cvm.modules, cName, C.cvm_module_as_val(cMod))
	C.cvm_decref(v.cvm, cName)
	goMod := goModVal.AsModule()
	for _, it := range goMod.Dict.Items() {
		if !it.Key.IsAnyString() {
			continue
		}
		k := it.Key.AsString()
		if k == "__builtins__" {
			continue
		}
		cv := v.goValToCvm(it.Value, name, k)
		ck := C.CString(k)
		C.cvm_dict_set_cstr(v.cvm, cDict, ck, C.uint32_t(len(k)), cv)
		C.free(unsafe.Pointer(ck))
		C.cvm_decref(v.cvm, cv)
	}
	return C.cvm_module_as_val(cMod)
}

func (v *VM) materializeGoExtensionModule(name string) (C.CvmValue, error) {
	v.ensureSysGoExtras()
	goVM, _ := v.ensureGoHost()
	goModVal, err := goVM.ImportModule(name, 0, true, nil)
	if err != nil {
		return C.cvm_val_unbound(), err
	}
	if !goModVal.IsModule() {
		return v.goValToCvm(goModVal, name, name), nil
	}

	// Create a C-native CvmModule and populate attributes lazily via PEP 562 __getattr__
	// so importing 30+ Go-hosted stdlib modules does not eagerly wrap hundreds of unused
	// symbols across CGO. Once an attribute is accessed, it is cached directly in m->dict
	// so all subsequent lookups hit pure C with 0 CGO crossings.
	cName := v.newCvmString(name)
	cMod := C.cvm_module_new(v.cvm, cName)
	cDict := C.cvm_mod_dict(cMod)
	kName := C.CString("__name__")
	C.cvm_dict_set_cstr(v.cvm, cDict, kName, 8, cName)
	C.free(unsafe.Pointer(kName))

	// Register in sys.modules before populating hooks.
	C.cvm_dict_set(v.cvm, v.cvm.modules, cName, C.cvm_module_as_val(cMod))
	C.cvm_decref(v.cvm, cName)

	goMod := goModVal.AsModule()
	if name == "_frozen_importlib" {
		// Route importlib._bootstrap._find_spec through the C-native
		// meta_path walk so pure-Python finders see CVM modules and paths.
		fn := C.cvm_importlib_find_spec_fn(v.cvm)
		k := C.CString("_find_spec")
		C.cvm_dict_set_cstr(v.cvm, cDict, k, 10, fn)
		C.free(unsafe.Pointer(k))
		C.cvm_decref(v.cvm, fn)
	}
	if name == "_codecs" {
		if lv, ok := goMod.Dict.Get(val.InternString("lookup_error")); ok {
			cv := v.goValToCvm(lv, name, "lookup_error")
			ck := C.CString("lookup_error")
			C.cvm_dict_set_cstr(v.cvm, cDict, ck, 12, cv)
			C.free(unsafe.Pointer(ck))
			C.cvm_decref(v.cvm, cv)
		}
		C.cvm_codecs_install(v.cvm, C.cvm_module_as_val(cMod))
		C.cvm_codecs_install_builtin_errs(v.cvm)
	}
	skipAttr := func(attrName string) bool {
		if attrName == "__builtins__" {
			return true
		}
		if name == "_collections" && attrName == "_tuplegetter" {
			return true
		}
		if name == "_functools" && attrName == "_lru_cache_wrapper" {
			return true
		}
		return false
	}

	// Copy __all__ / __path__ / __package__ / __file__ eagerly if present so import machinery
	// sees package metadata without extra lookups.
	for _, meta := range []string{"__path__", "__package__", "__file__", "__spec__"} {
		if mv, ok := goMod.Dict.Get(val.InternString(meta)); ok {
			cv := v.goValToCvm(mv, name, meta)
			ck := C.CString(meta)
			C.cvm_dict_set_cstr(v.cvm, cDict, ck, C.uint32_t(len(meta)), cv)
			C.free(unsafe.Pointer(ck))
			C.cvm_decref(v.cvm, cv)
		}
	}

	// Eagerly pre-populate primitive constants (zero Go handles) across all
	// Go-backed stdlib modules, plus native io/_io types and hot attributes on
	// frequently imported modules to avoid per-attribute lazy __getattr__ CGO
	// round-trips while keeping dynamic/unlisted attributes lazy.
	prepopAll := eagerAllAttrsModules[name]
	prepopHot := eagerHotAttrsByModule[name]
	if name == "io" || name == "_io" {
		for _, spec := range []struct {
			attr  string
			which C.int
		}{
			{"StringIO", 0}, {"BytesIO", 1}, {"TextIOBase", 2},
			{"IOBase", 3}, {"BufferedIOBase", 4}, {"RawIOBase", 6},
			{"UnsupportedOperation", 7},
		} {
			cv := C.cvm_native_io_type_val(v.cvm, spec.which)
			if cv != C.cvm_val_unbound() {
				ck := C.CString(spec.attr)
				C.cvm_dict_set_cstr(v.cvm, cDict, ck, C.uint32_t(len(spec.attr)), cv)
				C.free(unsafe.Pointer(ck))
				C.cvm_decref(v.cvm, cv)
			}
		}
	}
	for _, item := range goMod.Dict.Items() {
		if !item.Key.IsAnyString() {
			continue
		}
		attrName := item.Key.AsString()
		if attrName == "__name__" || skipAttr(attrName) {
			continue
		}
		// Preserve special intercepts that must not be stored in cDict eagerly.
		if name == "_collections" && (attrName == "defaultdict" || attrName == "deque" || attrName == "_count_elements") {
			continue
		}
		if name == "os" && attrName == "walk" {
			continue
		}
		if name == "io" && attrName == "TextIOWrapper" {
			continue
		}
		if name == "_codecs" && (attrName == "lookup_error" || attrName == "register_error") {
			continue
		}
		gv := item.Value
		k := gv.Kind()
		isPrim := k == val.KindNone || k == val.KindBool || k == val.KindInt64 ||
			k == val.KindBigInt || k == val.KindFloat64 ||
			k == val.KindInlineStr || k == val.KindString || k == val.KindBytes
		want := isPrim || prepopAll || (prepopHot != nil && prepopHot[attrName])
		if !want {
			continue
		}
		ck := C.CString(attrName)
		var exists C.int
		existing := C.cvm_dict_get_cstr(v.cvm, cDict, ck, C.uint32_t(len(attrName)), &exists)
		if exists != 0 {
			C.cvm_decref(v.cvm, existing)
			C.free(unsafe.Pointer(ck))
			continue
		}
		if cv, releaseOwned, handled := v.resolveNativeModuleAttr(name, attrName, goMod); handled {
			C.cvm_dict_set_cstr(v.cvm, cDict, ck, C.uint32_t(len(attrName)), cv)
			C.free(unsafe.Pointer(ck))
			if releaseOwned {
				C.cvm_decref(v.cvm, cv)
			}
			continue
		}
		cv := v.goValToCvm(gv, name, attrName)
		C.cvm_dict_set_cstr(v.cvm, cDict, ck, C.uint32_t(len(attrName)), cv)
		C.free(unsafe.Pointer(ck))
		C.cvm_decref(v.cvm, cv)
	}

	// PEP 562 __getattr__(attr): resolve from goMod.Dict, cache in cDict, and return.
	getattrFn := val.NewBuiltinFuncVal("__getattr__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 1 || !args[0].IsAnyString() {
			val.RaiseTypeError(ctx, "__getattr__ expects attribute name str")
			return val.NoneVal()
		}
		attrName := args[0].AsString()
		if skipAttr(attrName) {
			val.RaiseAttributeErrorMsg(ctx, fmt.Sprintf("module '%s' has no attribute '%s'", name, attrName))
			return val.NoneVal()
		}
		// CVM-side intercepts for Go-host gaps (see helpers below).
		if name == "io" || name == "_io" {
			which := -1
			switch attrName {
			case "StringIO":
				which = 0
			case "BytesIO":
				which = 1
			case "TextIOBase":
				which = 2
			case "IOBase":
				which = 3
			case "BufferedIOBase":
				which = 4
			case "RawIOBase":
				which = 6
			case "UnsupportedOperation":
				which = 7
			}
			if which >= 0 {
				cv := C.cvm_native_io_type_val(v.cvm, C.int(which))
				if cv != C.cvm_val_unbound() {
					ck := C.CString(attrName)
					C.cvm_dict_set_cstr(v.cvm, cDict, ck, C.uint32_t(len(attrName)), cv)
					C.free(unsafe.Pointer(ck))
					C.cvm_decref(v.cvm, cv)
					return val.NoneVal()
				}
			}
		}
		cacheDictAttr := func(cv C.CvmValue, releaseOwned bool) {
			ck := C.CString(attrName)
			C.cvm_dict_set_cstr(v.cvm, cDict, ck, C.uint32_t(len(attrName)), cv)
			C.free(unsafe.Pointer(ck))
			if releaseOwned {
				C.cvm_decref(v.cvm, cv)
			}
		}
		if name == "os" && attrName == "walk" {
			if co, err := compiler.CompileString(cvmOSWalkSrc); err == nil {
				if cCode, err := v.lowerCodeObject(co); err == nil {
					res := C.cvm_exec_with_globals(v.cvm, cCode, cDict, nil)
					if res != C.cvm_val_unbound() {
						C.cvm_decref(v.cvm, res)
					}
					if C.cvm_vm_has_exc(v.cvm) != 0 {
						C.cvm_clear_exception(v.cvm)
					}
					C.cvm_decref(v.cvm, C.cvm_code_as_val(cCode))
					ck := C.CString("walk")
					var exists C.int
					wv := C.cvm_dict_get_cstr(v.cvm, cDict, ck, 4, &exists)
					C.free(unsafe.Pointer(ck))
					if exists != 0 {
						C.cvm_decref(v.cvm, wv)
						return val.NoneVal()
					}
				}
			}
		}
		if cv, releaseOwned, handled := v.resolveNativeModuleAttr(name, attrName, goMod); handled {
			cacheDictAttr(cv, releaseOwned)
			return val.NoneVal()
		}
		gv, ok := goMod.Dict.Get(val.InternString(attrName))
		if !ok {
			val.RaiseAttributeErrorMsg(ctx, fmt.Sprintf("module '%s' has no attribute '%s'", name, attrName))
			return val.NoneVal()
		}
		// Cache into cDict with exact (name, attrName) tags; cvm_getattr returns the cached entry.
		cacheDictAttr(v.goValToCvm(gv, name, attrName), true)
		return val.NoneVal()
	})
	gaProxy := v.goValToCvm(getattrFn, name, "__getattr__")
	kGA := C.CString("__getattr__")
	C.cvm_dict_set_cstr(v.cvm, cDict, kGA, 11, gaProxy)
	C.free(unsafe.Pointer(kGA))
	C.cvm_decref(v.cvm, gaProxy)

	// Materialize all attributes on demand for `from <mod> import *`.
	materializeAllFn := val.NewBuiltinFuncVal("_fython_lazy_materialize", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		for _, item := range goMod.Dict.Items() {
			if !item.Key.IsAnyString() {
				continue
			}
			attrName := item.Key.AsString()
			if skipAttr(attrName) {
				continue
			}
			itemVal := item.Value
			if name == "io" && attrName == "TextIOWrapper" {
				if sub := v.textIOWrapperSubclass(goMod); sub != nil {
					itemVal = val.TypeVal(sub)
				}
			}
			ck := C.CString(attrName)
			var exists C.int
			existing := C.cvm_dict_get_cstr(v.cvm, cDict, ck, C.uint32_t(len(attrName)), &exists)
			if exists != 0 {
				C.cvm_decref(v.cvm, existing)
				C.free(unsafe.Pointer(ck))
				continue
			}
			var cv C.CvmValue
			nativeWhich := -1
			if name == "io" || name == "_io" {
				switch attrName {
				case "StringIO":
					nativeWhich = 0
				case "BytesIO":
					nativeWhich = 1
				case "TextIOBase":
					nativeWhich = 2
				case "IOBase":
					nativeWhich = 3
				case "BufferedIOBase":
					nativeWhich = 4
				case "RawIOBase":
					nativeWhich = 6
				case "UnsupportedOperation":
					nativeWhich = 7
				}
			}
			if nativeWhich >= 0 {
				cv = C.cvm_native_io_type_val(v.cvm, C.int(nativeWhich))
				if cv == C.cvm_val_unbound() {
					C.free(unsafe.Pointer(ck))
					continue
				}
			} else {
				cv = v.goValToCvm(itemVal, name, attrName)
			}
			C.cvm_dict_set_cstr(v.cvm, cDict, ck, C.uint32_t(len(attrName)), cv)
			C.free(unsafe.Pointer(ck))
			C.cvm_decref(v.cvm, cv)
		}
		return val.NoneVal()
	})
	matProxy := v.goValToCvm(materializeAllFn, name, "_fython_lazy_materialize")
	kMat := C.CString("_fython_lazy_materialize")
	C.cvm_dict_set_cstr(v.cvm, cDict, kMat, 24, matProxy)
	C.free(unsafe.Pointer(kMat))
	C.cvm_decref(v.cvm, matProxy)

	if name == "io" {
		// CVM Python subclasses (notably tarfile.ExFileObject) cannot
		// inherit constructor state from Go-host proxy classes. Provide
		// a pure CVM BufferedReader that delegates to its raw stream.
		const brSrc = `class BufferedReader:
    def __init__(self, raw, buffer_size=8192):
        self.raw = raw
        self.buffer_size = buffer_size
        self._buf = bytearray()
        self._closed = False

    @property
    def closed(self):
        return self._closed

    def _raw_read(self, size):
        ri = getattr(self.raw, 'readinto', None)
        if ri is not None:
            try:
                buf = bytearray(size)
                n = ri(buf)
                if not n:
                    return b''
                return bytes(buf[:n])
            except Exception as exc:
                if type(exc).__name__ not in ('UnsupportedOperation', 'AttributeError') and str(exc) != 'readinto':
                    raise
        f = getattr(self.raw, 'read', None)
        if f is not None:
            return f(size)
        raise AttributeError('raw object has no read or readinto')

    def _raw_read_all(self):
        out = bytearray()
        while True:
            chunk = self._raw_read(8192)
            if not chunk:
                break
            out.extend(chunk)
            if len(chunk) < 8192:
                break
        return bytes(out)

    def read(self, size=-1):
        if self._closed:
            raise ValueError('I/O operation on closed file.')
        if size is None:
            size = -1
        if size == 0:
            return b''
        if size < 0:
            out = bytes(self._buf)
            self._buf = bytearray()
            return out + self._raw_read_all()
        out = bytearray()
        if self._buf:
            n = min(size, len(self._buf))
            out.extend(self._buf[:n])
            del self._buf[:n]
            if len(out) == size:
                return bytes(out)
        rest = self._raw_read(size - len(out))
        if rest:
            out.extend(rest)
        return bytes(out)

    def read1(self, size=-1):
        return self.read(size)

    def readinto(self, b):
        data = self.read(len(b))
        b[:len(data)] = data
        return len(data)

    def readline(self, size=-1):
        if size == 0:
            return b''
        out = bytearray()
        while size < 0 or len(out) < size:
            ch = self.read(1)
            if not ch:
                break
            out.extend(ch)
            if ch == b'\n':
                break
        return bytes(out)

    def peek(self, size=0):
        if size is None:
            size = 0
        if size < 0:
            size = self.buffer_size
        if len(self._buf) < size:
            data = self._raw_read(size - len(self._buf))
            if data:
                self._buf.extend(data)
        return bytes(self._buf[:size])

    def seek(self, offset, whence=0):
        self._buf = bytearray()
        f = getattr(self.raw, 'seek', None)
        if f is None:
            raise OSError('seek')
        return f(offset, whence)

    def tell(self):
        f = getattr(self.raw, 'tell', None)
        pos = f() if f is not None else 0
        return pos - len(self._buf)

    def readable(self):
        f = getattr(self.raw, 'readable', None)
        return True if f is None else bool(f())

    def writable(self):
        f = getattr(self.raw, 'writable', None)
        return False if f is None else bool(f())

    def seekable(self):
        f = getattr(self.raw, 'seekable', None)
        return True if f is None else bool(f())

    def fileno(self):
        return self.raw.fileno()

    def flush(self):
        f = getattr(self.raw, 'flush', None)
        if f is not None:
            return f()
        return None

    def close(self):
        if self._closed:
            return
        self._closed = True
        self._buf = bytearray()
        f = getattr(self.raw, 'close', None)
        if f is not None:
            f()

    def __enter__(self):
        return self

    def __exit__(self, *args):
        self.close()
        return False

    def __iter__(self):
        return self

    def __next__(self):
        line = self.readline()
        if not line:
            raise StopIteration
        return line

    def __getattr__(self, name):
        return getattr(self.raw, name)
`
		if brCo, err := compiler.CompileString(brSrc); err == nil {
			if cCode, err := v.lowerCodeObject(brCo); err == nil {
				res := C.cvm_exec_with_globals(v.cvm, cCode, cDict, nil)
				if res != C.cvm_val_unbound() {
					C.cvm_decref(v.cvm, res)
				}
				C.cvm_clear_exception(v.cvm)
				C.cvm_decref(v.cvm, C.cvm_code_as_val(cCode))
			}
		}
	}
	if name == "threading" {
		// CVM callbacks cannot re-enter the VM from a spawned goroutine, so
		// the Go-host Thread target is silently skipped. Provide a synchronous
		// CVM Thread implementation: start() runs the target inline, keeping
		// join()/is_alive() semantics for Python callbacks and pure-Python
		// libraries that use threads only to bound a computation.
		const threadSrc = `class _ThreadView:
    def __init__(self, ident, name):
        self.ident = ident
        self.native_id = ident
        self.name = name
        self.daemon = False

    def getName(self):
        return self.name

    def is_alive(self):
        return True

    def __repr__(self):
        return '<Thread(%s, started %s)>' % (self.name, self.ident)

_MAIN_THREAD = _ThreadView(1, 'MainThread')
_WORKER_THREAD = _ThreadView(2, 'ThreadPoolWorker')
_worker_depth = 0

def _enter_worker():
    global _worker_depth
    _worker_depth += 1

def _exit_worker():
    global _worker_depth
    if _worker_depth > 0:
        _worker_depth -= 1

def current_thread():
    ident = _cvm_get_ident()
    if ident == 1 and _worker_depth == 0:
        return _MAIN_THREAD
    th = _ACTIVE_THREADS.get(ident)
    if th is not None:
        return th
    return _WORKER_THREAD if _worker_depth > 0 else _MAIN_THREAD

def main_thread():
    return _MAIN_THREAD

def get_ident():
    if _worker_depth > 0:
        return _WORKER_THREAD.ident
    return _cvm_get_ident()

_ACTIVE_THREADS = {}

class Event:
    def __init__(self):
        self._flag = False

    def is_set(self):
        return self._flag

    isSet = is_set

    def set(self):
        self._flag = True

    def clear(self):
        self._flag = False

    def wait(self, timeout=None):
        if self._flag:
            return True
        if timeout is not None and timeout <= 0:
            return False
        import time as _time
        deadline = None if timeout is None else _time.monotonic() + timeout
        while not self._flag:
            rem = None if deadline is None else deadline - _time.monotonic()
            if rem is not None and rem <= 0:
                return self._flag
            pumped = False
            try:
                import sys as _sys
                ft = _sys.modules.get('anyio.from_thread')
                if ft is not None and hasattr(ft, '_cvm_pump_for'):
                    pumped = ft._cvm_pump_for(rem)
            except Exception:
                pumped = False
            if not pumped:
                step = 0.001 if rem is None or rem > 0.001 else rem
                if step > 0:
                    _time.sleep(step)
        return True

class Condition:
    def __init__(self, lock=None):
        if lock is None:
            lock = RLock()
        self._lock = lock
        self.acquire = lock.acquire
        self.release = lock.release
        try:
            self._release_save = lock._release_save
            self._acquire_restore = lock._acquire_restore
        except AttributeError:
            self._release_save = self._default_release_save
            self._acquire_restore = self._default_acquire_restore
        self._waiters = []

    def _default_release_save(self):
        self._lock.release()

    def _default_acquire_restore(self, state):
        self._lock.acquire()

    def __enter__(self):
        return self._lock.__enter__()

    def __exit__(self, *args):
        return self._lock.__exit__(*args)

    def _is_owned(self):
        fn = getattr(self._lock, '_is_owned', None)
        if fn is not None:
            return fn()
        if self._lock.acquire(False):
            self._lock.release()
            return False
        return True

    def wait(self, timeout=None):
        if not self._is_owned():
            raise RuntimeError('cannot wait on un-acquired lock')
        waiter = Lock()
        waiter.acquire()
        self._waiters.append(waiter)
        saved = self._release_save()
        gotit = False
        try:
            if timeout is None:
                gotit = waiter.acquire()
            else:
                if timeout > 0:
                    gotit = waiter.acquire(True, timeout)
                else:
                    gotit = waiter.acquire(False)
            return gotit
        finally:
            self._acquire_restore(saved)
            if not gotit:
                try:
                    self._waiters.remove(waiter)
                except ValueError:
                    pass

    def wait_for(self, predicate, timeout=None):
        import time as _time
        endtime = None
        waittime = timeout
        result = predicate()
        while not result:
            if waittime is not None:
                if endtime is None:
                    endtime = _time.monotonic() + waittime
                else:
                    waittime = endtime - _time.monotonic()
                    if waittime <= 0:
                        break
            self.wait(waittime)
            result = predicate()
        return result

    def notify(self, n=1):
        if not self._is_owned():
            raise RuntimeError('cannot notify on un-acquired lock')
        if n <= 0:
            return
        waiters = self._waiters[:n]
        for waiter in waiters:
            try:
                self._waiters.remove(waiter)
            except ValueError:
                pass
            try:
                waiter.release()
            except RuntimeError:
                pass

    def notify_all(self):
        self.notify(len(self._waiters))

    notifyAll = notify_all

class Thread:
    _next_ident = 1

    def __init__(self, group=None, target=None, name=None, args=(),
                 kwargs=None, daemon=None):
        self._target = target
        self._args = () if args is None else tuple(args)
        self._kwargs = {} if kwargs is None else dict(kwargs)
        self.name = 'Thread' if name is None else str(name)
        self.daemon = bool(daemon) if daemon is not None else False
        self.ident = None
        self.native_id = None
        self._started = False
        self._finished = False
        self._exception = None

    def run(self):
        if self._target is not None:
            self._target(*self._args, **self._kwargs)

    def start(self):
        if self._started:
            raise RuntimeError('threads can only be started once')
        self._started = True
        ident = _cvm_spawn(self._run_target, (), {}, self.daemon)
        self.ident = ident
        self.native_id = ident
        _ACTIVE_THREADS[ident] = self

    def _run_target(self):
        if self._finished:
            return
        try:
            self.run()
        except BaseException as exc:
            self._exception = exc
        finally:
            self._finished = True
            _ACTIVE_THREADS.pop(self.ident, None)

    def join(self, timeout=None):
        if not self._started:
            raise RuntimeError('cannot join thread before it is started')
        _cvm_join(self.ident, timeout)
        return None

    def is_alive(self):
        return self._started and not self._finished and _cvm_is_alive(self.ident)

    def getName(self):
        return self.name

    def setName(self, name):
        self.name = str(name)

    def isDaemon(self):
        return self.daemon

    def setDaemon(self, daemon):
        self.daemon = bool(daemon)

    def __repr__(self):
        if self._finished:
            state = 'stopped'
        elif self._started:
            state = 'started'
        else:
            state = 'initial'
        return '<Thread(%s, %s)>' % (self.name, state)

class BrokenBarrierError(RuntimeError):
    pass

class Barrier:
    def __init__(self, parties, action=None, timeout=None):
        self._cond = Condition(Lock())
        self._action = action
        self._timeout = timeout
        self._parties = parties
        self._state = 0  # 0=filling, 1=draining, -1=resetting, -2=broken
        self._count = 0

    def wait(self, timeout=None):
        import time as _time
        timeout = self._timeout if timeout is None else timeout
        with self._cond:
            self._enter()
            index = self._count
            self._count += 1
            try:
                if index + 1 == self._parties:
                    self._release()
                else:
                    self._wait(timeout)
                return index
            finally:
                self._count -= 1
                self._exit()

    def _enter(self):
        while self._state in (-1, 1):
            self._cond.wait()
        if self._state < 0:
            raise BrokenBarrierError('Barrier is broken')

    def _release(self):
        try:
            if self._action:
                self._action()
            self._state = 1
            self._cond.notify_all()
        except BaseException:
            self._break()
            raise

    def _wait(self, timeout):
        if not self._cond.wait_for(lambda: self._state != 0, timeout):
            self._break()
            raise BrokenBarrierError('Barrier wait timed out')
        if self._state < 0:
            raise BrokenBarrierError('Barrier is broken')

    def _exit(self):
        if self._count == 0:
            if self._state in (-1, 1):
                self._state = 0
                self._cond.notify_all()

    def reset(self):
        with self._cond:
            if self._count > 0:
                if self._state == 0:
                    self._state = -1
                elif self._state == -2:
                    self._state = -1
            else:
                self._state = 0
            self._cond.notify_all()

    def abort(self):
        with self._cond:
            self._break()

    def _break(self):
        self._state = -2
        self._cond.notify_all()

    @property
    def parties(self):
        return self._parties

    @property
    def n_waiting(self):
        if self._state == 0:
            return self._count
        return 0

    @property
    def broken(self):
        return self._state == -2
`
		if thCo, err := compiler.CompileString(threadSrc); err == nil {
			if cCode, err := v.lowerCodeObject(thCo); err == nil {
				res := C.cvm_exec_with_globals(v.cvm, cCode, cDict, nil)
				if res != C.cvm_val_unbound() {
					C.cvm_decref(v.cvm, res)
				}
				C.cvm_clear_exception(v.cvm)
				C.cvm_decref(v.cvm, C.cvm_code_as_val(cCode))
			}
		}
	}
	if name == "_queue" {
		const queueSrc = `import collections as _collections
import threading as _threading
import time as _time

class Empty(Exception):
    pass

class SimpleQueue:
    def __init__(self):
        self._items = _collections.deque()
        self._lock = _threading.Lock()

    def put(self, item, block=True, timeout=None):
        with self._lock:
            self._items.append(item)

    def put_nowait(self, item):
        return self.put(item, block=False)

    def get(self, block=True, timeout=None):
        deadline = None
        if block and timeout is not None:
            if timeout < 0:
                raise ValueError("'timeout' must be a non-negative number")
            deadline = _time.monotonic() + timeout
        while True:
            with self._lock:
                if self._items:
                    return self._items.popleft()
            if not block:
                raise Empty
            if deadline is not None:
                rem = deadline - _time.monotonic()
                if rem <= 0:
                    raise Empty
                _time.sleep(0.001 if rem > 0.001 else rem)
            else:
                _time.sleep(0.001)

    def get_nowait(self):
        return self.get(block=False)

    def empty(self):
        with self._lock:
            return len(self._items) == 0

    def qsize(self):
        with self._lock:
            return len(self._items)
`
		if qCo, err := compiler.CompileString(queueSrc); err == nil {
			if cCode, err := v.lowerCodeObject(qCo); err == nil {
				res := C.cvm_exec_with_globals(v.cvm, cCode, cDict, nil)
				if res != C.cvm_val_unbound() {
					C.cvm_decref(v.cvm, res)
				}
				C.cvm_clear_exception(v.cvm)
				C.cvm_decref(v.cvm, C.cvm_code_as_val(cCode))
			}
		}
	}
	if name == "os" {
		// rich.pretty references os._Environ at import time; the Go os
		// module does not expose it. Keep the environment snapshot in a
		// pure-CVM mapping so repeated os.environ reads stay in CVM (zero
		// CGO crossings) while mutations write through to the process
		// environment for os.getenv/time.tzset/subprocess.
		envDict := C.cvm_dict_new(v.cvm, C.uint32_t(len(os.Environ())*2+16))
		for _, entry := range os.Environ() {
			if k, val, ok := strings.Cut(entry, "="); ok {
				ck := v.newCvmString(k)
				cv := v.newCvmString(val)
				C.cvm_dict_set(v.cvm, envDict, ck, cv)
				C.cvm_decref(v.cvm, ck)
				C.cvm_decref(v.cvm, cv)
			}
		}
		ckInit := C.CString("_fython_env_init")
		C.cvm_dict_set_cstr(v.cvm, cDict, ckInit, 16, C.cvm_from_obj(unsafe.Pointer(envDict)))
		C.free(unsafe.Pointer(ckInit))
		C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(envDict)))
		const envSrc = `import os as _os
_ENV_MISSING = object()

class _Environ:
    def __init__(self, data):
        self._data = data

    def __getitem__(self, key):
        return self._data[key]

    def __setitem__(self, key, value):
        self._data[key] = value
        _os.putenv(key, value)

    def __delitem__(self, key):
        del self._data[key]
        _os.unsetenv(key)

    def __contains__(self, key):
        return key in self._data

    def __iter__(self):
        return iter(self._data)

    def __len__(self):
        return len(self._data)

    def get(self, key, default=None):
        return self._data.get(key, default)

    def keys(self):
        return list(self._data.keys())

    def items(self):
        return list(self._data.items())

    def values(self):
        return list(self._data.values())

    def copy(self):
        return dict(self._data)

    def __copy__(self):
        return dict(self._data)

    def __deepcopy__(self, memo=None):
        return dict(self._data)

    def pop(self, key, default=_ENV_MISSING):
        if key in self._data:
            value = self._data[key]
            del self[key]
            return value
        if default is _ENV_MISSING:
            raise KeyError(key)
        return default

    def setdefault(self, key, default=""):
        if key in self._data:
            return self._data[key]
        self[key] = default
        return default

    def clear(self):
        for key in list(self._data.keys()):
            self._data.pop(key)
            _os.unsetenv(key)

    def update(self, other=(), **kw):
        if hasattr(other, "keys"):
            for key in other.keys():
                self[key] = other[key]
        else:
            for key, value in other:
                self[key] = value
        for key, value in kw.items():
            self[key] = value

    def __eq__(self, other):
        if isinstance(other, _Environ):
            other = other._data
        if isinstance(other, dict):
            return self._data == other
        return NotImplemented

    def __ne__(self, other):
        result = self.__eq__(other)
        if result is NotImplemented:
            return NotImplemented
        return not result

    def __repr__(self):
        return "environ(" + repr(self._data) + ")"

environ = _Environ(_fython_env_init)
del _fython_env_init
`
		if envCo, err := compiler.CompileString(envSrc); err == nil {
			if cCode, err := v.lowerCodeObject(envCo); err == nil {
				res := C.cvm_exec_with_globals(v.cvm, cCode, cDict, nil)
				if res != C.cvm_val_unbound() {
					C.cvm_decref(v.cvm, res)
				}
				C.cvm_clear_exception(v.cvm)
				C.cvm_decref(v.cvm, C.cvm_code_as_val(cCode))
			}
		}
	}
	if name == "types" {
		const typesNewClassSrc = `def _fython_resolve_bases(bases):
    new_bases = list(bases)
    updated = False
    shift = 0
    for i, base in enumerate(bases):
        if isinstance(base, type):
            continue
        if not hasattr(base, "__mro_entries__"):
            continue
        new_base = base.__mro_entries__(bases)
        updated = True
        if not isinstance(new_base, tuple):
            raise TypeError("__mro_entries__ must return a tuple")
        new_bases[i + shift:i + shift + 1] = new_base
        shift += len(new_base) - 1
    return tuple(new_bases) if updated else bases

def _fython_calc_meta(meta, bases):
    winner = meta
    for base in bases:
        base_type = type(base)
        if issubclass(winner, base_type):
            continue
        if issubclass(base_type, winner):
            winner = base_type
            continue
        raise TypeError("metaclass conflict")
    return winner

def new_class(name, bases=(), kwds=None, exec_body=None):
    resolved_bases = _fython_resolve_bases(bases)
    if kwds is None:
        kwds = {}
    else:
        kwds = dict(kwds)
    if "metaclass" in kwds:
        meta = kwds.pop("metaclass")
    else:
        meta = type(resolved_bases[0]) if resolved_bases else type
    if isinstance(meta, type):
        meta = _fython_calc_meta(meta, resolved_bases)
    if hasattr(meta, "__prepare__"):
        ns = meta.__prepare__(name, resolved_bases, **kwds)
    else:
        ns = {}
    if exec_body is not None:
        exec_body(ns)
    if resolved_bases is not bases:
        ns["__orig_bases__"] = bases
    return meta(name, resolved_bases, ns, **kwds)
`
		if ncCo, err := compiler.CompileString(typesNewClassSrc); err == nil {
			if cCode, err := v.lowerCodeObject(ncCo); err == nil {
				res := C.cvm_exec_with_globals(v.cvm, cCode, cDict, nil)
				if res != C.cvm_val_unbound() {
					C.cvm_decref(v.cvm, res)
				}
				C.cvm_clear_exception(v.cvm)
				C.cvm_decref(v.cvm, C.cvm_code_as_val(cCode))
			}
		}
	}
	if name == "weakref" {
		// The Go-host WeakValueDictionary/WeakKeyDictionary/WeakSet store
		// Go weak pointers to bridge wrappers, which retain the underlying
		// CVM objects via callback handles. Implement them in CVM using
		// native weakref.ref so cache eviction and weak collection match
		// CPython.
		const wvSrc = `from _weakref import ref as _ref
from types import GenericAlias as _GenericAlias

class WeakValueDictionary:
    __class_getitem__ = classmethod(_GenericAlias)
    def __init__(self, other=None):
        self._data = {}
        self.data = self._data
        if other is not None:
            self.update(other)

    def _remove(self, wr, key):
        o = self._data.get(key)
        if o is wr:
            del self._data[key]

    def __contains__(self, key):
        wr = self._data.get(key)
        return wr is not None and wr() is not None

    def __getitem__(self, key):
        wr = self._data[key]
        o = wr()
        if o is None:
            del self._data[key]
            raise KeyError(key)
        return o

    def __setitem__(self, key, value):
        selfref = _ref(self)
        def remove(wr, _selfref=selfref, _key=key):
            d = _selfref()
            if d is not None:
                cur = d._data.get(_key)
                if cur is wr:
                    del d._data[_key]
        self._data[key] = _ref(value, remove)

    def __delitem__(self, key):
        wr = self._data[key]
        if wr() is None:
            del self._data[key]
            raise KeyError(key)
        del self._data[key]

    def __iter__(self):
        for k in list(self._data.keys()):
            wr = self._data.get(k)
            if wr is not None and wr() is not None:
                yield k
            elif wr is not None:
                del self._data[k]

    def __len__(self):
        n = 0
        for k in list(self._data.keys()):
            wr = self._data.get(k)
            if wr is None:
                continue
            if wr() is None:
                del self._data[k]
            else:
                n += 1
        return n

    def get(self, key, default=None):
        try:
            return self[key]
        except KeyError:
            return default

    def keys(self):
        return list(iter(self))

    def values(self):
        out = []
        for k in list(iter(self)):
            o = self.get(k)
            if o is not None:
                out.append(o)
        return out

    def items(self):
        return [(k, self[k]) for k in list(iter(self))]

    def update(self, other=None, **kwargs):
        if other is not None:
            if hasattr(other, 'keys'):
                for k in other.keys():
                    self[k] = other[k]
            else:
                for k, v in other:
                    self[k] = v
        for k, v in kwargs.items():
            self[k] = v

    def setdefault(self, key, default=None):
        try:
            return self[key]
        except KeyError:
            self[key] = default
            return default

    def pop(self, key, *args):
        try:
            o = self[key]
        except KeyError:
            if args:
                return args[0]
            raise
        del self._data[key]
        return o

    def popitem(self):
        for k in list(iter(self)):
            return k, self.pop(k)
        raise KeyError('popitem(): dictionary is empty')

    def clear(self):
        self._data.clear()

    def copy(self):
        return self.__class__(self)

    def valuerefs(self):
        return [self._data[k] for k in list(iter(self)) if k in self._data]

    def itervaluerefs(self):
        return iter(self.valuerefs())

    def __repr__(self):
        return repr(dict(self.items()))

class WeakKeyDictionary:
    def __init__(self, dict=None):
        self._data = {}
        if dict is not None:
            self.update(dict)

    def __getitem__(self, key):
        wr = _ref(key)
        v = self._data[wr]
        if wr() is None:
            del self._data[wr]
            raise KeyError(key)
        return v

    def __setitem__(self, key, value):
        def remove(wr, selfref=_ref(self)):
            d = selfref()
            if d is not None and wr in d._data:
                del d._data[wr]
        wr = _ref(key, remove)
        self._data[wr] = value

    def __delitem__(self, key):
        wr = _ref(key)
        del self._data[wr]

    def __contains__(self, key):
        try:
            wr = _ref(key)
        except TypeError:
            return False
        return wr in self._data

    def __iter__(self):
        for wr in list(self._data.keys()):
            k = wr()
            if k is None:
                del self._data[wr]
            else:
                yield k

    def __len__(self):
        n = 0
        for wr in list(self._data.keys()):
            if wr() is None:
                del self._data[wr]
            else:
                n += 1
        return n

    def get(self, key, default=None):
        try:
            return self[key]
        except KeyError:
            return default

    def keys(self):
        return list(iter(self))

    def values(self):
        return [self[k] for k in list(iter(self))]

    def items(self):
        return [(k, self[k]) for k in list(iter(self))]

    def update(self, other=None):
        if other is not None:
            if hasattr(other, 'keys'):
                for k in other.keys():
                    self[k] = other[k]
            else:
                for k, v in other:
                    self[k] = v

    def clear(self):
        self._data.clear()

    def copy(self):
        return self.__class__(self)

    def setdefault(self, key, default=None):
        try:
            return self[key]
        except KeyError:
            self[key] = default
            return default

    def pop(self, key, *args):
        try:
            o = self[key]
        except KeyError:
            if args:
                return args[0]
            raise
        del self._data[_ref(key)]
        return o

    def keyrefs(self):
        return list(self._data.keys())

class WeakSet:
    def __init__(self, data=None):
        self._data = {}
        if data is not None:
            self.update(data)

    def __setitem_weak(self, item):
        def remove(wr, selfref=_ref(self)):
            d = selfref()
            if d is not None and wr in d._data:
                del d._data[wr]
        self._data[_ref(item, remove)] = None

    def add(self, item):
        self.__setitem_weak(item)

    def discard(self, item):
        try:
            wr = _ref(item)
            self._data.pop(wr, None)
        except TypeError:
            pass

    def remove(self, item):
        wr = _ref(item)
        if wr not in self._data:
            raise KeyError(item)
        del self._data[wr]

    def __contains__(self, item):
        try:
            wr = _ref(item)
        except TypeError:
            return False
        return wr in self._data

    def __iter__(self):
        for wr in list(self._data.keys()):
            o = wr()
            if o is None:
                self._data.pop(wr, None)
            else:
                yield o

    def __len__(self):
        n = 0
        for wr in list(self._data.keys()):
            if wr() is None:
                self._data.pop(wr, None)
            else:
                n += 1
        return n

    def clear(self):
        self._data.clear()

    def update(self, other):
        for item in other:
            self.add(item)

    def copy(self):
        return self.__class__(self)

    def pop(self):
        while self._data:
            wr = self._data.pop(next(iter(self._data)))
            o = wr()
            if o is not None:
                return o
        raise KeyError('pop from empty WeakSet')

    def __ior__(self, other):
        self.update(other)
        return self

    def difference(self, other):
        out = self.copy()
        for item in other:
            out.discard(item)
        return out

    def intersection(self, other):
        out = self.__class__()
        for item in other:
            if item in self:
                out.add(item)
        return out

    def union(self, other):
        out = self.copy()
        out.update(other)
        return out

class finalize:
    _registry = {}
    _shutdown = False
    _index = 0
    _registered_with_atexit = False

    class _Info:
        pass

    def __init__(self, obj, func, /, *args, **kwargs):
        if not finalize._registered_with_atexit:
            import atexit
            atexit.register(finalize._exitfunc)
            finalize._registered_with_atexit = True
        info = self._Info()
        info.weakref = _ref(obj, self)
        info.func = func
        info.args = args
        info.kwargs = kwargs or None
        info.atexit = True
        info.index = finalize._index
        finalize._index += 1
        self._registry[self] = info

    def __call__(self, _=None):
        info = self._registry.pop(self, None)
        if info and not self._shutdown:
            return info.func(*info.args, **(info.kwargs or {}))

    def detach(self):
        info = self._registry.get(self)
        obj = info and info.weakref()
        if obj is not None and self._registry.pop(self, None):
            return (obj, info.func, info.args, info.kwargs or {})

    def peek(self):
        info = self._registry.get(self)
        obj = info and info.weakref()
        if obj is not None:
            return (obj, info.func, info.args, info.kwargs or {})

    @property
    def alive(self):
        return self in self._registry

    @property
    def atexit(self):
        info = self._registry.get(self)
        return bool(info) and info.atexit

    @atexit.setter
    def atexit(self, value):
        info = self._registry.get(self)
        if info:
            info.atexit = bool(value)

    def __repr__(self):
        info = self._registry.get(self)
        obj = info and info.weakref()
        if obj is None:
            return '<%s object at %#x; dead>' % (type(self).__name__, id(self))
        return '<%s object at %#x; for %r at %#x>' % (type(self).__name__, id(self), type(obj).__name__, id(obj))

    @classmethod
    def _select_for_exit(cls):
        items = [(f, i) for (f, i) in cls._registry.items() if i.atexit]
        items.sort(key=lambda item: item[1].index)
        return [f for (f, i) in items]

    @classmethod
    def _exitfunc(cls):
        try:
            if cls._registry:
                while True:
                    pending = cls._select_for_exit()
                    if not pending:
                        break
                    f = pending.pop()
                    try:
                        f()
                    except Exception:
                        pass
        finally:
            finalize._shutdown = True
`
		if wvCo, err := compiler.CompileString(wvSrc); err == nil {
			if cCode, err := v.lowerCodeObject(wvCo); err == nil {
				res := C.cvm_exec_with_globals(v.cvm, cCode, cDict, nil)
				if res != C.cvm_val_unbound() {
					C.cvm_decref(v.cvm, res)
				}
				C.cvm_clear_exception(v.cvm)
				C.cvm_decref(v.cvm, C.cvm_code_as_val(cCode))
			}
		}
	}
	if name == "time" {
		// Install native GIL-releasing time.sleep (avoids Go proxy crossing and
		// yields gilMu so background threads run during sleep()).
		C.cvm_time_sleep_install(v.cvm, cDict)
		// Pre-materialize the attributes read by the CVM time shim so its
		// initialization does not incur lazy __getattr__ CGO crossings.
		for _, attr := range []string{"perf_counter", "tzset", "_tzset_values"} {
			if gv, ok := goMod.Dict.Get(val.InternString(attr)); ok {
				cv := v.goValToCvm(gv, name, attr)
				ck := C.CString(attr)
				C.cvm_dict_set_cstr(v.cvm, cDict, ck, C.uint32_t(len(attr)), cv)
				C.free(unsafe.Pointer(ck))
				C.cvm_decref(v.cvm, cv)
			}
		}
		// rich.__main__ imports time.process_time, which the Go time
		// module does not provide; approximate with perf_counter. Also
		// refresh CVM's cached module attrs from the Go tzset implementation.
		const ptSrc = "import time as _time_for_process\n" +
			"_perf_counter = _time_for_process.perf_counter\n" +
			"_go_tzset = _time_for_process.tzset\n" +
			"_tzset_values = _time_for_process._tzset_values\n" +
			"def tzset():\n" +
			"    _go_tzset()\n" +
			"    global timezone, altzone, daylight, tzname\n" +
			"    _z, _az, _dl, _tn = _tzset_values()\n" +
			"    timezone, altzone, daylight, tzname = _z, _az, _dl, _tn\n" +
			"def process_time():\n" +
			"    return _perf_counter()\n" +
			"def process_time_ns():\n" +
			"    return int(process_time() * 1000000000)\n"
		if ptCo, err := compiler.CompileString(ptSrc); err == nil {
			if cCode, err := v.lowerCodeObject(ptCo); err == nil {
				res := C.cvm_exec_with_globals(v.cvm, cCode, cDict, nil)
				if res != C.cvm_val_unbound() {
					C.cvm_decref(v.cvm, res)
				}
				C.cvm_clear_exception(v.cvm)
				C.cvm_decref(v.cvm, C.cvm_code_as_val(cCode))
			}
		}
	}
	// NOTE: _collections.defaultdict is intercepted at attribute access
	// in cvm_getattr (cvm_type.c) to return the native type without
	// storing it in the module dict (storing it leaked the module graph
	// at VM teardown).
	if name == "_collections" {
		// The Go-host _count_elements receives CVM Counter instances as
		// generic callable wraps and fails item assignment on them; use
		// the pure-Python implementation (as in CPython's fallback) so
		// counting stays in CVM with native dict identity.
		const ceSrc = "def _count_elements(mapping, iterable):\n" +
			"    mapping_get = mapping.get\n" +
			"    for elem in iterable:\n" +
			"        mapping[elem] = mapping_get(elem, 0) + 1\n"
		if ceCo, err := compiler.CompileString(ceSrc); err == nil {
			if cCode, err := v.lowerCodeObject(ceCo); err == nil {
				res := C.cvm_exec_with_globals(v.cvm, cCode, cDict, nil)
				if res != C.cvm_val_unbound() {
					C.cvm_decref(v.cvm, res)
				}
				C.cvm_clear_exception(v.cvm)
				C.cvm_decref(v.cvm, C.cvm_code_as_val(cCode))
			}
		}
	}
	if name == "_collections" {
		const tgSrc = "def _tuplegetter(index, doc=None):\n" +
			"    def _get(self):\n" +
			"        return self[index]\n" +
			"    return property(_get, doc=doc)\n"
		if tgCo, err := compiler.CompileString(tgSrc); err == nil {
			if cCode, err := v.lowerCodeObject(tgCo); err == nil {
				res := C.cvm_exec_with_globals(v.cvm, cCode, cDict, nil)
				if res != C.cvm_val_unbound() {
					C.cvm_decref(v.cvm, res)
				}
				C.cvm_clear_exception(v.cvm)
				C.cvm_decref(v.cvm, C.cvm_code_as_val(cCode))
			}
		}
	}
	if name == "types" {
		setType := func(k string, tp *C.CvmType) {
			if tp == nil {
				return
			}
			ck := C.CString(k)
			C.cvm_dict_set_cstr(v.cvm, cDict, ck, C.uint32_t(len(k)), C.cvm_from_obj(unsafe.Pointer(tp)))
			C.free(unsafe.Pointer(ck))
		}
		setType("FunctionType", v.cvm.type_function)
		setType("LambdaType", v.cvm.type_function)
		setType("MethodType", v.cvm.type_bound_method)
		setType("ModuleType", v.cvm.type_module)
		setType("GeneratorType", v.cvm.type_generator)
		setType("CoroutineType", v.cvm.type_coroutine)
		setType("LazyImportType", v.cvm.type_lazy_import)
		setType("AsyncGeneratorType", v.cvm.type_async_gen)
		setType("UnionType", v.cvm.type_union)
		setType("GenericAlias", v.cvm.type_generic_alias)
		setType("NoneType", v.cvm.type_none)
		setType("TracebackType", v.cvm.type_traceback)
		setType("FrameType", v.cvm.type_frame)
		setType("BuiltinFunctionType", v.cvm.type_builtin_function)
		setType("BuiltinMethodType", v.cvm.type_builtin_function)
		setType("WrapperDescriptorType", v.cvm.type_method_descriptor)
		setType("MethodDescriptorType", v.cvm.type_method_descriptor)
		// Must not alias type_function: inspect._NonUserDefinedCallables
		// includes this type, and aliasing it made every Python function
		// "non-user-defined", breaking inspect.signature() for classes.
		setType("ClassMethodDescriptorType", v.cvm.type_classmethod)
		setType("MethodWrapperType", v.cvm.type_builtin_function)
		setType("GetSetDescriptorType", v.cvm.type_property)
		setType("MemberDescriptorType", v.cvm.type_member_descriptor)
		setType("CellType", v.cvm.type_cell)
		setType("SimpleNamespace", v.cvm.type_simple_namespace)
		setType("MappingProxyType", v.cvm.type_mappingproxy)
		setType("CodeType", v.cvm.type_code)
	}
	return C.cvm_module_as_val(cMod), nil
}

func compileSourceNormalized(src []byte, filename string, mode compiler.CompileMode, opt int) (*vm.CodeObject, error) {
	return compiler.CompileSourceModeWithOptimize(vm.NormalizePythonSource(src), filename, mode, opt)
}

func (v *VM) loadOrCompileDiskPy(filePath string) (*vm.CodeObject, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return nil, err
	}
	opt := 0
	dontWrite := false
	if v.hasRuntimeCfg {
		opt = v.runtimeCfg.Optimize
		dontWrite = v.runtimeCfg.DontWriteBytecode
	}

	dir := filepath.Dir(filePath)
	base := strings.TrimSuffix(filepath.Base(filePath), ".py")
	fycName := base + ".fyc"
	if opt > 0 {
		fycName = fmt.Sprintf("%s.opt-%d.fyc", base, opt)
	}
	fycPath := filepath.Join(dir, "__pycache__", fycName)
	fallbackFyc := diskFallbackFycPath(filePath, opt)

	if co, hdr, err := vm.LoadFyc(fycPath); err == nil {
		if vm.ValidateFyc(hdr, uint64(info.Size()), info.ModTime().UnixNano(), [32]byte{}) {
			return co, nil
		}
	}
	if co, hdr, err := vm.LoadFyc(fallbackFyc); err == nil {
		if vm.ValidateFyc(hdr, uint64(info.Size()), info.ModTime().UnixNano(), [32]byte{}) {
			return co, nil
		}
	}

	src, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	co, err := compileSourceNormalized(src, filePath, compiler.ModeExec, opt)
	if err != nil {
		return nil, err
	}
	if !dontWrite {
		srcHash := vm.ComputeSourceHash(src)
		if err := vm.SaveFyc(fycPath, co, uint64(info.Size()), info.ModTime().UnixNano(), srcHash); err != nil {
			_ = os.MkdirAll(filepath.Dir(fallbackFyc), 0o755)
			_ = vm.SaveFyc(fallbackFyc, co, uint64(info.Size()), info.ModTime().UnixNano(), srcHash)
		}
	}
	return co, nil
}

func (v *VM) loadOrCompileStdlibPy(vfsPath string) (*vm.CodeObject, error) {
	opt := 0
	dontWrite := false
	if v.hasRuntimeCfg {
		opt = v.runtimeCfg.Optimize
		dontWrite = v.runtimeCfg.DontWriteBytecode
	}
	src, err := stdlib.ReadModule(vfsPath)
	if err != nil {
		return nil, err
	}
	srcHash := vm.ComputeSourceHash(src)
	fycPath := stdlibFycPath(vfsPath, opt)
	if co, hdr, err := vm.LoadFyc(fycPath); err == nil {
		if vm.ValidateFyc(hdr, uint64(len(src)), 0, srcHash) {
			return co, nil
		}
	}
	co, err := compileSourceNormalized(src, "<stdlib>/"+vfsPath, compiler.ModeExec, opt)
	if err != nil {
		return nil, err
	}
	if !dontWrite {
		_ = vm.SaveFyc(fycPath, co, uint64(len(src)), 0, srcHash)
	}
	return co, nil
}

// loadFycDirect attempts the direct C .fyc v14 decode of fycPath. It
// returns nil on any miss, mismatch, or corruption; the caller then
// falls back to the Go loader / compile path exactly as before. A nil
// or empty expectedHash skips the source-hash check, mirroring
// vm.ValidateFyc's zero-hash rule.
func (v *VM) loadFycDirect(fycPath string, expectedSize int64, expectedMtime int64, expectedHash []byte) *C.CvmCodeObject {
	data, err := os.ReadFile(fycPath)
	if err != nil || len(data) == 0 {
		return nil
	}
	var hashPtr *C.uint8_t
	if len(expectedHash) > 0 {
		hashPtr = (*C.uint8_t)(unsafe.Pointer(&expectedHash[0]))
	}
	return C.cvm_load_fyc_bytes(v.cvm, (*C.uint8_t)(unsafe.Pointer(&data[0])), C.size_t(len(data)),
		hashPtr, C.size_t(len(expectedHash)), C.int64_t(expectedMtime), C.int64_t(expectedSize))
}

// loadOrCompileDiskPyC mirrors loadOrCompileDiskPy but on a warm
// __pycache__ hit decodes the .fyc directly in C, skipping the Go
// vm.CodeObject round-trip and the flat serialization entirely.
func (v *VM) loadOrCompileDiskPyC(filePath string) (*C.CvmCodeObject, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return nil, err
	}
	opt := 0
	if v.hasRuntimeCfg {
		opt = v.runtimeCfg.Optimize
	}
	dir := filepath.Dir(filePath)
	base := strings.TrimSuffix(filepath.Base(filePath), ".py")
	fycName := base + ".fyc"
	if opt > 0 {
		fycName = fmt.Sprintf("%s.opt-%d.fyc", base, opt)
	}
	if opt == 0 {
		if cCode := v.loadEmbeddedReFyc(filePath, info); cCode != nil {
			return cCode, nil
		}
	}
	fycPath := filepath.Join(dir, "__pycache__", fycName)
	fallbackFyc := diskFallbackFycPath(filePath, opt)
	if cCode := v.loadFycDirect(fycPath, info.Size(), info.ModTime().UnixNano(), nil); cCode != nil {
		return cCode, nil
	}
	if cCode := v.loadFycDirect(fallbackFyc, info.Size(), info.ModTime().UnixNano(), nil); cCode != nil {
		return cCode, nil
	}
	co, err := v.loadOrCompileDiskPy(filePath)
	if err != nil {
		return nil, err
	}
	return v.lowerCodeObject(co)
}

// loadEmbeddedReFyc decodes the precompiled re module cache only when the
// on-disk source matches the fyc header's exact size and SHA-256. Any mismatch
// or decode failure returns nil so callers fall back to normal compilation.
func (v *VM) loadEmbeddedReFyc(filePath string, info os.FileInfo) *C.CvmCodeObject {
	data, ok := embeddedReCacheBytes(filePath)
	if !ok || len(data) < 64 || info == nil {
		return nil
	}
	src, err := os.ReadFile(filePath)
	if err != nil || int64(len(src)) != info.Size() {
		return nil
	}
	if binary.LittleEndian.Uint64(data[16:24]) != uint64(len(src)) {
		return nil
	}
	hash := sha256.Sum256(src)
	var headerHash [32]byte
	copy(headerHash[:], data[32:64])
	if headerHash != hash {
		return nil
	}
	hashPtr := (*C.uint8_t)(unsafe.Pointer(&hash[0]))
	cCode := C.cvm_load_fyc_bytes(v.cvm, (*C.uint8_t)(unsafe.Pointer(&data[0])), C.size_t(len(data)),
		hashPtr, C.size_t(32), 0, C.int64_t(len(src)))
	if cCode == nil {
		return nil
	}
	fnVal := v.newCvmString(filePath)
	C.cvm_re_cache_rewrite_code_filename(v.cvm, C.cvm_code_as_val(cCode), fnVal)
	C.cvm_decref(v.cvm, fnVal)
	return cCode
}

// loadOrCompileStdlibPyC is the embedded-stdlib counterpart of
// loadOrCompileDiskPyC: warm hits in the stdlib .fyc cache decode
// directly in C, validated against the embedded source size and hash.
func (v *VM) loadOrCompileStdlibPyC(vfsPath string) (*C.CvmCodeObject, error) {
	opt := 0
	if v.hasRuntimeCfg {
		opt = v.runtimeCfg.Optimize
	}
	src, err := stdlib.ReadModule(vfsPath)
	if err != nil {
		return nil, err
	}
	srcHash := vm.ComputeSourceHash(src)
	fycPath := stdlibFycPath(vfsPath, opt)
	if cCode := v.loadFycDirect(fycPath, int64(len(src)), 0, srcHash[:]); cCode != nil {
		return cCode, nil
	}
	co, err := v.loadOrCompileStdlibPy(vfsPath)
	if err != nil {
		return nil, err
	}
	return v.lowerCodeObject(co)
}

// findDiskLibRe locates an on-disk CPython Lib/re package directory whose
// _constants.MAGIC matches our native _sre (20230612), so pure-Python Lib/re
// can run in CVM on top of the C _sre engine. Returns (initFile, pkgDir).
func findDiskLibRe() (string, string, bool) {
	var roots []string
	if venv := os.Getenv("VIRTUAL_ENV"); venv != "" {
		roots = append(roots, filepath.Join(venv, "lib"), filepath.Join(venv, "lib64"))
	}
	if ph := os.Getenv("PYTHONHOME"); ph != "" {
		roots = append(roots, filepath.Join(ph, "lib"), filepath.Join(ph, "lib64"))
	}
	roots = appendPythonInterpreterRoots(roots, "python3.15")
	roots = appendPythonInterpreterRoots(roots, "python3")
	roots = append(roots, "/usr/lib64", "/usr/lib", "/usr/local/lib64", "/usr/local/lib")
	seen := make(map[string]bool, len(roots))
	for _, root := range roots {
		if root == "" || seen[root] {
			continue
		}
		seen[root] = true
		if initFile, pkgDir, ok := findDiskLibReInRoot(root); ok {
			return initFile, pkgDir, true
		}
	}
	return "", "", false
}

// appendPythonInterpreterRoots resolves name on PATH without spawning a
// process, follows symlinks to the real interpreter path, and adds its
// sibling lib and macOS framework Lib roots. Lookup failures are ignored so
// callers retain their existing fallback order.
func appendPythonInterpreterRoots(roots []string, name string) []string {
	exe, err := exec.LookPath(name)
	if err != nil {
		return roots
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	info, err := os.Stat(exe)
	if err != nil || info.IsDir() {
		return roots
	}
	prefix := filepath.Dir(filepath.Dir(exe))
	roots = append(roots, filepath.Join(prefix, "lib"), filepath.Join(prefix, "lib64"))
	for _, pattern := range []string{
		filepath.Join(prefix, "Frameworks", "Python.framework", "Versions", "*", "lib"),
		filepath.Join(prefix, "..", "Frameworks", "Python.framework", "Versions", "*", "lib"),
		filepath.Join(prefix, "..", "..", "Frameworks", "Python.framework", "Versions", "*", "lib"),
	} {
		matches, _ := filepath.Glob(pattern)
		roots = append(roots, matches...)
	}
	return roots
}

func findDiskLibReInRoot(root string) (string, string, bool) {
	// Prefer the CPython 3.15 layout, then accept any python* tree guarded by
	// the _sre bytecode MAGIC check below.
	if initFile, pkgDir, ok := validateDiskLibReDir(filepath.Join(root, "python3.15", "re")); ok {
		return initFile, pkgDir, true
	}
	matches, _ := filepath.Glob(filepath.Join(root, "python*", "re", "__init__.py"))
	for _, initFile := range matches {
		pkgDir := filepath.Dir(initFile)
		if _, _, ok := validateDiskLibReDir(pkgDir); ok {
			return initFile, pkgDir, true
		}
	}
	return "", "", false
}

func validateDiskLibReDir(pkgDir string) (string, string, bool) {
	for _, name := range []string{"__init__.py", "_constants.py", "_casefix.py", "_compiler.py", "_parser.py"} {
		info, err := os.Stat(filepath.Join(pkgDir, name))
		if err != nil || info.IsDir() {
			return "", "", false
		}
	}
	// Verify MAGIC==20230612 in sibling _constants.py.
	data, err := os.ReadFile(filepath.Join(pkgDir, "_constants.py"))
	if err != nil || !strings.Contains(string(data), "MAGIC = 20230612") {
		return "", "", false
	}
	return filepath.Join(pkgDir, "__init__.py"), pkgDir, true
}

func (v *VM) hasCachedAncestorModule(name string) bool {
	for idx := strings.LastIndexByte(name, '.'); idx > 0; idx = strings.LastIndexByte(name[:idx], '.') {
		if pv, ok := v.lookupCachedModule(name[:idx]); ok {
			isNone := pv == C.cvm_val_none()
			C.cvm_decref(v.cvm, pv)
			if !isNone {
				return true
			}
		}
	}
	return false
}

func (v *VM) pendingExcType() (string, bool) {
	if v.cvm == nil || C.cvm_vm_has_exc(v.cvm) == 0 {
		return "", false
	}
	return C.GoString(&v.cvm.exc_type[0]), true
}

func (v *VM) clearPendingExc() {
	if v.cvm != nil {
		C.cvm_clear_exception(v.cvm)
	}
}

func (v *VM) goHostHasModule(name string) bool {
	if v.goVM == nil {
		return false
	}
	sysMod, err := v.goVM.ImportModule("sys", 0, true, nil)
	if err != nil || !sysMod.IsModule() {
		return false
	}
	modsVal, ok := sysMod.AsModule().Dict.Get(val.InternString("modules"))
	if !ok || !modsVal.IsDict() {
		return false
	}
	_, exists := modsVal.AsDict().Get(val.NewStringVal(name))
	return exists
}

var (
	nativeExtMu      sync.RWMutex
	nativeExtModules = map[string]bool{}
)

func recordNativeExtModule(name string) func() {
	nativeExtMu.Lock()
	existed := nativeExtModules[name]
	nativeExtModules[name] = true
	nativeExtMu.Unlock()
	if existed {
		return func() {}
	}
	return func() {
		nativeExtMu.Lock()
		delete(nativeExtModules, name)
		nativeExtMu.Unlock()
	}
}

func isUnderNativeExtModule(name string) bool {
	nativeExtMu.RLock()
	defer nativeExtMu.RUnlock()
	parts := strings.Split(name, ".")
	for i := len(parts) - 1; i >= 1; i-- {
		if nativeExtModules[strings.Join(parts[:i], ".")] {
			return true
		}
	}
	return false
}

func findNativeExtensionOnPaths(searchPaths []string, leaf string) bool {
	_, ok := findNativeExtensionPathOnPaths(searchPaths, leaf)
	return ok
}

func findNativeExtensionPathOnPaths(searchPaths []string, leaf string) (string, bool) {
	if leaf == "" {
		return "", false
	}
	suffixes := vm.ExtensionSuffixes()
	for _, dir := range searchPaths {
		if dir == "" {
			continue
		}
		for _, suf := range suffixes {
			cand := filepath.Join(dir, leaf+suf)
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				return cand, true
			}
		}
	}
	return "", false
}

func findModuleOnSearchPaths(searchPaths []string, leaf string) (filePath string, pkgDir string, isPkg bool, isExt bool, found bool) {
	if leaf == "" {
		return "", "", false, false, false
	}
	suffixes := vm.ExtensionSuffixes()
	for _, dir := range searchPaths {
		if dir == "" {
			dir = "."
		}
		candPkgDir := filepath.Join(dir, leaf)
		for _, suf := range suffixes {
			extInit := filepath.Join(candPkgDir, "__init__"+suf)
			if info, err := os.Stat(extInit); err == nil && !info.IsDir() {
				return extInit, candPkgDir, true, true, true
			}
		}
		candInit := filepath.Join(candPkgDir, "__init__.py")
		if info, err := os.Stat(candInit); err == nil && !info.IsDir() {
			return candInit, candPkgDir, true, false, true
		}
		for _, suf := range suffixes {
			extPath := filepath.Join(dir, leaf+suf)
			if info, err := os.Stat(extPath); err == nil && !info.IsDir() {
				return extPath, "", false, true, true
			}
		}
		candPy := filepath.Join(dir, leaf+".py")
		if info, err := os.Stat(candPy); err == nil && !info.IsDir() {
			return candPy, "", false, false, true
		}
	}
	return "", "", false, false, false
}

// findNamespaceDirs collects PEP 420 namespace package portions on the search
// path when no regular package or module was found.
func findNamespaceDirs(searchPaths []string, leaf string) []string {
	var dirs []string
	seen := make(map[string]bool)
	for _, dir := range searchPaths {
		if dir == "" {
			dir = "."
		}
		cand := filepath.Join(dir, leaf)
		if seen[cand] {
			continue
		}
		seen[cand] = true
		info, err := os.Stat(cand)
		if err != nil || !info.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(cand, "__init__.py")); err == nil {
			continue
		}
		dirs = append(dirs, cand)
	}
	return dirs
}

func (v *VM) execNamespacePackage(currName string, dirs []string) C.CvmValue {
	cName := v.newCvmString(currName)
	cMod := C.cvm_module_new(v.cvm, cName)
	cDict := C.cvm_mod_dict(cMod)
	setStr := func(k, valStr string) {
		ck := C.CString(k)
		cv := v.newCvmString(valStr)
		C.cvm_dict_set_cstr(v.cvm, cDict, ck, C.uint32_t(len(k)), cv)
		C.free(unsafe.Pointer(ck))
		C.cvm_decref(v.cvm, cv)
	}
	setStr("__name__", currName)
	setStr("__package__", currName)
	kFile := C.CString("__file__")
	C.cvm_dict_set_cstr(v.cvm, cDict, kFile, 8, C.cvm_val_none())
	C.free(unsafe.Pointer(kFile))
	pathLst := C.cvm_list_new(v.cvm, C.uint32_t(len(dirs)))
	for _, d := range dirs {
		dv := v.newCvmString(d)
		C.cvm_list_append(v.cvm, pathLst, dv)
		C.cvm_decref(v.cvm, dv)
	}
	kPath := C.CString("__path__")
	pathVal := C.cvm_from_obj(unsafe.Pointer(pathLst))
	C.cvm_dict_set_cstr(v.cvm, cDict, kPath, 8, pathVal)
	C.free(unsafe.Pointer(kPath))
	// Populate __spec__ with origin=None and submodule_search_locations=__path__
	// so lazy spec synthesis does not leave namespace locations empty.
	machName := v.newCvmString("importlib.machinery")
	var machMod C.CvmValue
	machRC := cvmGoImportModule(C.uint64_t(v.vmID), machName, 0, 1, nil, &machMod)
	C.cvm_decref(v.cvm, machName)
	if machRC == 0 && machMod != C.cvm_val_unbound() && C.cvm_vm_has_exc(v.cvm) == 0 {
		msKey := v.newCvmString("ModuleSpec")
		msCls := C.cvm_getattr(v.cvm, machMod, msKey)
		C.cvm_decref(v.cvm, msKey)
		C.cvm_decref(v.cvm, machMod)
		if msCls != C.cvm_val_unbound() && C.cvm_vm_has_exc(v.cvm) == 0 {
			kw := C.cvm_dict_new(v.cvm, 2)
			ko := v.newCvmString("origin")
			C.cvm_dict_set(v.cvm, kw, ko, C.cvm_val_none())
			C.cvm_decref(v.cvm, ko)
			kp := v.newCvmString("is_package")
			C.cvm_dict_set(v.cvm, kw, kp, C.cvm_from_bool(true))
			C.cvm_decref(v.cvm, kp)
			sargs := [2]C.CvmValue{cName, C.cvm_val_none()}
			spec := C.cvm_call_value(v.cvm, msCls, &sargs[0], 2, kw)
			C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(kw)))
			C.cvm_decref(v.cvm, msCls)
			if spec != C.cvm_val_unbound() && C.cvm_vm_has_exc(v.cvm) == 0 {
				kLocs := v.newCvmString("submodule_search_locations")
				C.cvm_setattr(v.cvm, spec, kLocs, pathVal)
				C.cvm_decref(v.cvm, kLocs)
				if C.cvm_vm_has_exc(v.cvm) != 0 {
					C.cvm_clear_exception(v.cvm)
				}
				kSpec := C.CString("__spec__")
				C.cvm_dict_set_cstr(v.cvm, cDict, kSpec, 8, spec)
				C.free(unsafe.Pointer(kSpec))
				C.cvm_decref(v.cvm, spec)
			} else if C.cvm_vm_has_exc(v.cvm) != 0 {
				C.cvm_clear_exception(v.cvm)
			}
		} else if C.cvm_vm_has_exc(v.cvm) != 0 {
			C.cvm_clear_exception(v.cvm)
		}
	} else if C.cvm_vm_has_exc(v.cvm) != 0 {
		C.cvm_clear_exception(v.cvm)
	}
	C.cvm_decref(v.cvm, pathVal)
	C.cvm_decref(v.cvm, cName)
	return C.cvm_module_as_val(cMod)
}

// findInZipPaths searches zip archives named by search path entries
// (optionally with a "/prefix" after the .zip component) for leaf.py or
// leaf/__init__.py, mirroring findOnSearchPaths for the importlib
// zipimporter hook. Returns the __file__-style origin path and source.
func findInZipPaths(searchPaths []string, leaf string) (origin string, src []byte, pkgDir string, isPkg bool, found bool) {
	for _, dir := range searchPaths {
		archivePath := dir
		prefix := ""
		if idx := strings.Index(dir, ".zip/"); idx >= 0 {
			archivePath = dir[:idx+4]
			prefix = strings.TrimSuffix(dir[idx+5:], "/")
		} else if !strings.HasSuffix(dir, ".zip") {
			continue
		}
		info, err := os.Stat(archivePath)
		if err != nil || info.IsDir() {
			continue
		}
		zr, err := zip.OpenReader(archivePath)
		if err != nil {
			continue
		}
		readEntry := func(name string) ([]byte, bool) {
			for _, zf := range zr.File {
				if zf.Name != name {
					continue
				}
				rc, err := zf.Open()
				if err != nil {
					return nil, false
				}
				data, err := io.ReadAll(rc)
				rc.Close()
				if err != nil {
					return nil, false
				}
				return data, true
			}
			return nil, false
		}
		joinEntry := func(parts ...string) string {
			var kept []string
			for _, p := range parts {
				if p != "" {
					kept = append(kept, p)
				}
			}
			return strings.Join(kept, "/")
		}
		initName := joinEntry(prefix, leaf, "__init__.py")
		if data, ok := readEntry(initName); ok {
			origin = archivePath + "/" + initName
			pkgDir = archivePath + "/" + joinEntry(prefix, leaf)
			zr.Close()
			return origin, data, pkgDir, true, true
		}
		modName := joinEntry(prefix, leaf+".py")
		if data, ok := readEntry(modName); ok {
			origin = archivePath + "/" + modName
			zr.Close()
			return origin, data, "", false, true
		}
		zr.Close()
	}
	return "", nil, "", false, false
}

func (v *VM) execPurePythonModule(currName, filePath, pkgDir string, isPkg bool, co *vm.CodeObject) (C.CvmValue, error) {
	cCode, err := v.lowerCodeObject(co)
	if err != nil {
		return C.cvm_val_unbound(), err
	}
	return v.execPurePythonModuleC(currName, filePath, pkgDir, isPkg, cCode)
}

// execPurePythonModuleC executes an already-lowered code object (owned
// reference, released on return) as a fresh module.
func (v *VM) execPurePythonModuleC(currName, filePath, pkgDir string, isPkg bool, cCode *C.CvmCodeObject) (C.CvmValue, error) {
	defer C.cvm_decref(v.cvm, C.cvm_code_as_val(cCode))

	cName := v.newCvmString(currName)
	cMod := C.cvm_module_new(v.cvm, cName)
	cDict := C.cvm_mod_dict(cMod)

	setStr := func(k, valStr string) {
		ck := C.CString(k)
		cv := v.newCvmString(valStr)
		C.cvm_dict_set_cstr(v.cvm, cDict, ck, C.uint32_t(len(k)), cv)
		C.free(unsafe.Pointer(ck))
		C.cvm_decref(v.cvm, cv)
	}

	setStr("__name__", currName)
	setStr("__file__", filePath)
	if isPkg {
		setStr("__package__", currName)
		pathLst := C.cvm_list_new(v.cvm, 1)
		if pkgDir != "" {
			pv := v.newCvmString(pkgDir)
			C.cvm_list_append(v.cvm, pathLst, pv)
			C.cvm_decref(v.cvm, pv)
		}
		kPath := C.CString("__path__")
		C.cvm_dict_set_cstr(v.cvm, cDict, kPath, 8, C.cvm_from_obj(unsafe.Pointer(pathLst)))
		C.free(unsafe.Pointer(kPath))
		C.cvm_decref(v.cvm, C.cvm_from_obj(unsafe.Pointer(pathLst)))
	} else {
		pkg := ""
		if idx := strings.LastIndex(currName, "."); idx >= 0 {
			pkg = currName[:idx]
		}
		setStr("__package__", pkg)
	}

	// Zip-origin modules need a zipimporter-backed __spec__/__loader__ so
	// importlib.resources and jinja2 PackageLoader recognize the archive
	// loader. Disk and stdlib origins keep the lazy spec construction.
	if goVM, _ := v.ensureGoHost(); goVM != nil {
		if loaderVal, specVal, zipOK := goVM.ZipOriginModuleSpec(currName, filePath, isPkg); zipOK {
			for _, kv := range []struct {
				k  string
				gv val.Value
			}{{"__loader__", loaderVal}, {"__spec__", specVal}} {
				cv := v.goValToCvm(kv.gv, currName, kv.k)
				ck := C.CString(kv.k)
				C.cvm_dict_set_cstr(v.cvm, cDict, ck, C.uint32_t(len(kv.k)), cv)
				C.free(unsafe.Pointer(ck))
				C.cvm_decref(v.cvm, cv)
			}
		}
	}

	kBuiltins := C.CString("__builtins__")
	C.cvm_dict_set_cstr(v.cvm, cDict, kBuiltins, 12, C.cvm_vm_builtins_val(v.cvm))
	C.free(unsafe.Pointer(kBuiltins))

	// Insert into sys.modules BEFORE executing top-level bytecode (handles circular imports).
	C.cvm_dict_set(v.cvm, v.cvm.modules, cName, C.cvm_module_as_val(cMod))
	C.cvm_decref(v.cvm, cName)

	res := C.cvm_exec_with_globals(v.cvm, cCode, cDict, nil)
	if C.cvm_vm_has_exc(v.cvm) != 0 {
		cn := C.CString(currName)
		C.cvm_dict_del_cstr(v.cvm, v.cvm.modules, cn, C.uint32_t(len(currName)))
		C.free(unsafe.Pointer(cn))
		C.cvm_decref(v.cvm, C.cvm_module_as_val(cMod))
		return C.cvm_val_unbound(), nil
	}
	if res != C.cvm_val_unbound() {
		C.cvm_decref(v.cvm, res)
	}
	if currName == "importlib" {
		{
			kOrig := C.CString("import_module")
			var found C.int
			orig := C.cvm_dict_get_cstr(v.cvm, cDict, kOrig, 13, &found)
			if found != 0 {
				kSave := C.CString("_fython_go_import_module")
				C.cvm_dict_set_cstr(v.cvm, cDict, kSave, 24, orig)
				C.free(unsafe.Pointer(kSave))
				C.cvm_decref(v.cvm, orig)
			}
			C.free(unsafe.Pointer(kOrig))
		}
		fn := C.cvm_importlib_import_module_fn(v.cvm)
		k := C.CString("import_module")
		C.cvm_dict_set_cstr(v.cvm, cDict, k, 13, fn)
		C.free(unsafe.Pointer(k))
		C.cvm_decref(v.cvm, fn)
	}
	// Re-read sys.modules[currName] in case the module replaced itself (e.g., pygments.lexers).
	if replaced, ok := v.lookupCachedModule(currName); ok {
		C.cvm_decref(v.cvm, C.cvm_module_as_val(cMod))
		return replaced, nil
	}
	return C.cvm_module_as_val(cMod), nil
}

func newCvmModuleNotFoundError(name, msg string) *val.ImportErrorInfo {
	return &val.ImportErrorInfo{
		Msg:            msg,
		Name:           val.InternString(name),
		HasMsg:         true,
		HasName:        true,
		ModuleNotFound: true,
	}
}

//export cvmGoImportModule
func cvmGoImportModule(vmID C.uint64_t, name C.CvmValue, level C.uint8_t,
	returnLeaf C.uint8_t, globals *C.CvmDict, outMod *C.CvmValue) C.int {

	vmRegMu.RLock()
	v := vmReg[uint64(vmID)]
	vmRegMu.RUnlock()
	if v == nil {
		return -1
	}

	rawName, _ := v.cvmValToGo(name).(string)

	var t0 time.Time
	if cgoStatsEnabled {
		t0 = time.Now()
		defer func() {
			v.cgoStats.record("import", rawName, "import", time.Since(t0))
		}()
	}

	canonical, err := v.resolveRelativeImportC(rawName, int(level), globals)
	if err != nil {
		setCvmGoError(v, err)
		return -1
	}
	if canonical == "" {
		setCvmException(v.cvm, "ValueError", "Empty module name")
		return -1
	}

	parts := strings.Split(canonical, ".")

	// Fast check: already in sys.modules after relative resolution.
	if existing, ok := v.lookupCachedModule(canonical); ok {
		if existing == C.cvm_val_none() {
			C.cvm_decref(v.cvm, existing)
			setCvmGoError(v, newCvmModuleNotFoundError(canonical, fmt.Sprintf("import of %s halted; None in sys.modules", canonical)))
			return -1
		}
		if returnLeaf != 0 || len(parts) == 1 {
			*outMod = existing
			return 0
		}
		C.cvm_decref(v.cvm, existing)
		if topMod, ok := v.lookupCachedModule(parts[0]); ok {
			*outMod = topMod
			return 0
		}
	}

	var parentVal C.CvmValue = C.cvm_val_unbound()
	defer func() {
		if parentVal != C.cvm_val_unbound() {
			C.cvm_decref(v.cvm, parentVal)
		}
	}()

	for i := range parts {
		currName := strings.Join(parts[:i+1], ".")
		leaf := parts[i]

		if existing, ok := v.lookupCachedModule(currName); ok {
			if existing == C.cvm_val_none() {
				C.cvm_decref(v.cvm, existing)
				if i < len(parts)-1 {
					childName := currName + "." + parts[i+1]
					setCvmGoError(v, newCvmModuleNotFoundError(childName, fmt.Sprintf("No module named '%s'; '%s' is not a package", childName, currName)))
				} else {
					setCvmGoError(v, newCvmModuleNotFoundError(currName, fmt.Sprintf("import of %s halted; None in sys.modules", currName)))
				}
				return -1
			}
			if i > 0 && parentVal != C.cvm_val_unbound() {
				if pm := C.cvm_val_as_module(parentVal); pm != nil {
					cl := C.CString(leaf)
					var linked C.int
					prev := C.cvm_dict_get_cstr(v.cvm, C.cvm_mod_dict(pm), cl, C.uint32_t(len(leaf)), &linked)
					if linked != 0 {
						C.cvm_decref(v.cvm, prev)
					} else {
						C.cvm_dict_set_cstr(v.cvm, C.cvm_mod_dict(pm), cl, C.uint32_t(len(leaf)), existing)
					}
					C.free(unsafe.Pointer(cl))
				} else {
					ck := v.newCvmString(leaf)
					if gv := C.cvm_getattr(v.cvm, parentVal, ck); gv == C.cvm_val_unbound() {
						if C.cvm_vm_has_exc(v.cvm) != 0 {
							C.cvm_clear_exception(v.cvm)
						}
						C.cvm_setattr(v.cvm, parentVal, ck, existing)
						if C.cvm_vm_has_exc(v.cvm) != 0 {
							C.cvm_clear_exception(v.cvm)
						}
					} else {
						C.cvm_decref(v.cvm, gv)
					}
					C.cvm_decref(v.cvm, ck)
				}
			}
			if parentVal != C.cvm_val_unbound() {
				C.cvm_decref(v.cvm, parentVal)
			}
			parentVal = existing
			continue
		}

		var loaded C.CvmValue = C.cvm_val_unbound()

		// 1. Extension-only Go bridge (Guardrail 1).
		// Native C _json/_sre modules (Module B/C) intercept before the Go bridge.
		if currName == "re" {
			// Prefer on-disk pure-Python Lib/re (runs on native C _sre);
			// fall back to the Go-host re bridge when unavailable.
			if initFile, pkgDir, found := findDiskLibRe(); found {
				cCode, err := v.loadOrCompileDiskPyC(initFile)
				if err != nil {
					setCvmException(v.cvm, "SyntaxError", err.Error())
					return -1
				}
				modV, err := v.execPurePythonModuleC(currName, initFile, pkgDir, true, cCode)
				if err != nil {
					setCvmException(v.cvm, "ImportError", err.Error())
					return -1
				}
				if C.cvm_vm_has_exc(v.cvm) != 0 {
					return -1
				}
				loaded = modV
			} else {
				modV, err := v.materializeGoExtensionModule(currName)
				if err != nil {
					setCvmGoError(v, err)
					return -1
				}
				loaded = modV
			}
		} else if currName == "_json" {
			loaded = C.cvm_json_module_new(v.cvm)
		} else if currName == "_sre" {
			loaded = C.cvm_sre_module_new(v.cvm)
		} else if currName == "_operator" || currName == "operator" {
			if currName == "operator" {
				// CPython's operator module re-exports _operator's
				// callables: alias so function identity (pickle
				// whichmodule) matches across both import names.
				baseMod, ok := v.lookupCachedModule("_operator")
				owned := false
				if !ok {
					cmn2 := C.CString("_operator")
					baseMod = C.cvm_operator_module_new(v.cvm, cmn2)
					C.free(unsafe.Pointer(cmn2))
					ck := C.CString("_operator")
					C.cvm_dict_set_cstr(v.cvm, v.cvm.modules, ck, 9, baseMod)
					C.free(unsafe.Pointer(ck))
					owned = true
				}
				{
					ca := C.CString("operator")
					loaded = C.cvm_module_alias_of(v.cvm, baseMod, ca)
					C.free(unsafe.Pointer(ca))
				}
				if owned {
					C.cvm_decref(v.cvm, baseMod)
				}
			} else {
				cmn := C.CString(currName)
				loaded = C.cvm_operator_module_new(v.cvm, cmn)
				C.free(unsafe.Pointer(cmn))
			}
		} else if currName == "_datetime" {
			loaded = C.cvm_datetime_module_new(v.cvm)
		} else if currName == "_functools" {
			loaded = C.cvm_functools_module_new(v.cvm)
		} else if currName == "_typing" {
			loaded = C.cvm_typing_module_new(v.cvm)
		} else if currName == "_ast" {
			loaded = C.cvm_ast_module_new(v.cvm)
		} else if currName == "itertools" {
			modV, err := v.materializeGoExtensionModule(currName)
			if err != nil {
				setCvmGoError(v, err)
				return -1
			}
			C.cvm_itertools_install(v.cvm, modV)
			v.patchItertoolsGrouped(modV)
			loaded = modV
		} else if currName == "_thread" || currName == "threading" {
			modV, err := v.materializeGoExtensionModule(currName)
			if err != nil {
				setCvmGoError(v, err)
				return -1
			}
			C.cvm_thread_install(v.cvm, modV)
			loaded = modV
		} else if currName == "io" {
			modV, err := v.materializeGoExtensionModule(currName)
			if err != nil {
				setCvmGoError(v, err)
				return -1
			}
			loaded = modV
			if _, ok := v.lookupCachedModule("_io"); !ok {
				if ioModV, ierr := v.materializeGoExtensionModule("_io"); ierr == nil {
					cnIO := C.CString("_io")
					C.cvm_dict_set_cstr(v.cvm, v.cvm.modules, cnIO, 3, ioModV)
					C.free(unsafe.Pointer(cnIO))
					C.cvm_decref(v.cvm, ioModV)
				}
			}
		} else if goExtensionModules[currName] {
			modV, err := v.materializeGoExtensionModule(currName)
			if err != nil {
				setCvmGoError(v, err)
				return -1
			}
			loaded = modV
		} else {
			// 2. Search live sys.path (or parent.__path__ for submodules) for .py / .fyc v14.
			var searchPaths []string
			if i == 0 {
				searchPaths = v.liveSysPath()
			} else if parentVal != C.cvm_val_unbound() {
				kPath := v.newCvmString("__path__")
				pv := C.cvm_getattr(v.cvm, parentVal, kPath)
				C.cvm_decref(v.cvm, kPath)
				if pv != C.cvm_val_unbound() {
					searchPaths = v.cvmListToStrings(pv)
					C.cvm_decref(v.cvm, pv)
				} else {
					C.cvm_clear_exception(v.cvm)
				}
			}

			if isUnderNativeExtModule(currName) && v.goHostHasModule(currName) {
				// Native extension submodule already loaded by the Go host.
				modV, err := v.materializeGoExtensionModule(currName)
				if err != nil {
					setCvmGoError(v, err)
					return -1
				}
				loaded = modV
			} else if fp, pkgDir, isPkg, isExt, found := findModuleOnSearchPaths(searchPaths, leaf); found {
				if isExt {
					if v.goHostHasModule(currName) {
						modV, err := v.materializeGoExtensionModule(currName)
						if err != nil {
							setCvmGoError(v, err)
							return -1
						}
						loaded = modV
					} else {
						// Native extension (.so/.abi3.so/.abi3t*.so/.pyd) loaded directly
						// via Go shim bridge without re-executing parent packages on goVM.
						rollbackNativeExt := recordNativeExtModule(currName)
						modV, err := v.materializeNativeExtensionDirect(currName, fp)
						if err != nil {
							rollbackNativeExt()
							setCvmGoError(v, err)
							return -1
						}
						loaded = modV
					}
				} else {
					cCode, err := v.loadOrCompileDiskPyC(fp)
					if err != nil {
						setCvmException(v.cvm, "SyntaxError", err.Error())
						return -1
					}
					modV, err := v.execPurePythonModuleC(currName, fp, pkgDir, isPkg, cCode)
					if err != nil {
						setCvmException(v.cvm, "ImportError", err.Error())
						return -1
					}
					if C.cvm_vm_has_exc(v.cvm) != 0 {
						return -1
					}
					loaded = modV
				}
			} else if zOrigin, zSrc, zPkgDir, zIsPkg, zFound := findInZipPaths(searchPaths, leaf); zFound {
				// Zip archive entry on the search path (zipimport hook).
				opt := 0
				if v.hasRuntimeCfg {
					opt = v.runtimeCfg.Optimize
				}
				co, err := compileSourceNormalized(zSrc, zOrigin, compiler.ModeExec, opt)
				if err != nil {
					setCvmException(v.cvm, "SyntaxError", err.Error())
					return -1
				}
				modV, err := v.execPurePythonModule(currName, zOrigin, zPkgDir, zIsPkg, co)
				if err != nil {
					setCvmException(v.cvm, "ImportError", err.Error())
					return -1
				}
				if C.cvm_vm_has_exc(v.cvm) != 0 {
					return -1
				}
				loaded = modV
			} else if vfsPath, isPkg, found := stdlib.FindModule(currName); found {
				// 3. Embedded Lib/ (pkg/stdlib, TestZeroOverlays intact).
				cCode, err := v.loadOrCompileStdlibPyC(vfsPath)
				if err != nil {
					setCvmException(v.cvm, "SyntaxError", err.Error())
					return -1
				}
				modV, err := v.execPurePythonModuleC(currName, "<stdlib>/"+vfsPath, "", isPkg, cCode)
				if err != nil {
					setCvmException(v.cvm, "ImportError", err.Error())
					return -1
				}
				if C.cvm_vm_has_exc(v.cvm) != 0 {
					return -1
				}
				loaded = modV
			} else if nsDirs := findNamespaceDirs(searchPaths, leaf); len(nsDirs) > 0 {
				// 3b. PEP 420 namespace package (portions merged across sys.path).
				loaded = v.execNamespacePackage(currName, nsDirs)
			} else if shimSrc, isShim := cvmShimModules[currName]; isShim {
				// Pure-Python shims for extension-only classes that cannot be subclassed through a Go proxy.
				shimIsPkg := false
				for other := range cvmShimModules {
					if strings.HasPrefix(other, currName+".") {
						shimIsPkg = true
						break
					}
				}
				co, err := compileSourceNormalized([]byte(shimSrc), "<stdlib>/"+currName+".py", compiler.ModeExec, 0)
				if err != nil {
					setCvmException(v.cvm, "ImportError", err.Error())
					return -1
				}
				modV, err := v.execPurePythonModule(currName, "<stdlib>/"+currName+".py", "", shimIsPkg, co)
				if err != nil || C.cvm_vm_has_exc(v.cvm) != 0 {
					return -1
				}
				loaded = modV
			} else if currName == "re" || strings.HasPrefix(currName, "re.") {
				// Fallback when no on-disk Lib/re is on sys.path: Go-host re bridge.
				modV, err := v.materializeGoExtensionModule(currName)
				if err != nil {
					setCvmGoError(v, err)
					return -1
				}
				loaded = modV
			} else {
				// Platform-generated modules outside sys.path (e.g.
				// _sysconfigdata__linux_x86_64-linux-gnu) are served
				// by the Go host; everything else stays not-found so
				// pure-Python fallbacks (e.g. _py_abc) still engage.
				if strings.HasPrefix(currName, "_sysconfigdata") {
					if modV, merr := v.materializeGoExtensionModule(currName); merr == nil {
						loaded = modV
					} else {
						setCvmGoError(v, newCvmModuleNotFoundError(currName, fmt.Sprintf("No module named '%s'", currName)))
						return -1
					}
				} else {
					setCvmGoError(v, newCvmModuleNotFoundError(currName, fmt.Sprintf("No module named '%s'", currName)))
					return -1
				}
			}
		}

		// Register in sys.modules (vm->modules): native extension modules
		// (operator/_json/_sre/_datetime/...) otherwise never become
		// visible to Python-level sys.modules consumers (pickle.whichmodule)
		// and are recreated on every import. Idempotent for paths that
		// already registered (pure-Python exec inserts pre-execution).
		{
			cn := C.CString(currName)
			C.cvm_dict_set_cstr(v.cvm, v.cvm.modules, cn, C.uint32_t(len(currName)), loaded)
			C.free(unsafe.Pointer(cn))
		}
		if currName == "anyio.from_thread" {
			v.patchAnyioFromThread(loaded)
		}
		if currName == "anyio.to_thread" {
			v.patchAnyioToThread(loaded)
		}
		if currName == "typing" {
			v.patchTypingTypeVarTupleCollect(loaded)
			v.syncGoTypingModule(loaded)
		}
		if currName == "pdb" {
			v.installPdbModuleHook(loaded)
		}
		if currName == "markupsafe" {
			if pm := C.cvm_val_as_module(loaded); pm != nil {
				if md := C.cvm_mod_dict(pm); md != nil {
					C.cvm_markup_install_escape(v.cvm, md)
				}
			}
		}
		if currName == "marshal" {
			if pm := C.cvm_val_as_module(loaded); pm != nil {
				if md := C.cvm_mod_dict(pm); md != nil {
					C.cvm_marshal_install_file_io(v.cvm, md)
				}
			}
		}

		// Link loaded submodule onto parent package.
		if i > 0 && parentVal != C.cvm_val_unbound() {
			if pm := C.cvm_val_as_module(parentVal); pm != nil {
				cl := C.CString(leaf)
				C.cvm_dict_set_cstr(v.cvm, C.cvm_mod_dict(pm), cl, C.uint32_t(len(leaf)), loaded)
				C.free(unsafe.Pointer(cl))
			} else {
				// Non-module parents (ModuleType subclasses, weakref
				// proxies in sys.modules) still receive the attribute.
				ck := v.newCvmString(leaf)
				C.cvm_setattr(v.cvm, parentVal, ck, loaded)
				C.cvm_decref(v.cvm, ck)
				if C.cvm_vm_has_exc(v.cvm) != 0 {
					C.cvm_clear_exception(v.cvm)
				}
			}
		}

		if parentVal != C.cvm_val_unbound() {
			C.cvm_decref(v.cvm, parentVal)
		}
		parentVal = loaded
	}

	if returnLeaf != 0 || len(parts) == 1 {
		*outMod = parentVal
		parentVal = C.cvm_val_unbound() // transfer ownership
		return 0
	}
	if topMod, ok := v.lookupCachedModule(parts[0]); ok {
		if parentVal != C.cvm_val_unbound() {
			C.cvm_decref(v.cvm, parentVal)
			parentVal = C.cvm_val_unbound() // released; keep the deferred decref from firing again
		}
		*outMod = topMod
		return 0
	}
	*outMod = parentVal
	parentVal = C.cvm_val_unbound()
	return 0
}

// lowerGoAstValue recursively lowers a Go _ast instance tree (produced by
// pkg/pyast via Go's builtins.compile) into native C _ast CvmInstance nodes
// backed by CvmVM's native _ast types, leaving zero Go handles behind.
func (v *VM) lowerGoAstValue(gv val.Value) C.CvmValue {
	switch gv.Kind() {
	case val.KindInstance:
		gi := gv.AsInstance()
		if gi != nil && gi.Header.Type != nil {
			tp := gi.Header.Type
			isAst := false
			if tp.Dict != nil {
				if mv, ok := tp.Dict.Get(val.InternString("__module__")); ok && mv.IsAnyString() && mv.AsString() == "ast" {
					isAst = true
				}
			}
			if isAst {
				cname := C.CString(tp.Name)
				cType := C.cvm_ast_get_type(v.cvm, cname)
				C.free(unsafe.Pointer(cname))
				cInst := C.cvm_instance_new(v.cvm, cType)
				if gi.Shape != nil {
					for _, attr := range gi.Shape.Attrs {
						if attr.Index < 0 || attr.Index >= len(gi.Slots) {
							continue
						}
						sv := gi.Slots[attr.Index]
						if sv == (val.Value{}) {
							continue
						}
						if !attr.Name.IsAnyString() {
							continue
						}
						aname := attr.Name.AsString()
						cVal := v.lowerGoAstValue(sv)
						if len(aname) > 0 {
							ca := C.CString(aname)
							C.cvm_instance_set_slot_c(v.cvm, cInst, ca, C.uint32_t(len(aname)), cVal)
							C.free(unsafe.Pointer(ca))
						}
						C.cvm_decref(v.cvm, cVal)
					}
				}
				return C.cvm_from_obj(unsafe.Pointer(cInst))
			}
		}
	case val.KindList:
		items := gv.AsList().Items
		cLst := C.cvm_list_new(v.cvm, C.uint32_t(len(items)))
		for _, item := range items {
			cv := v.lowerGoAstValue(item)
			C.cvm_list_append(v.cvm, cLst, cv)
			C.cvm_decref(v.cvm, cv)
		}
		return C.cvm_from_obj(unsafe.Pointer(cLst))
	case val.KindTuple:
		items := gv.AsTuple().Items
		cTup := C.cvm_tuple_new(v.cvm, C.uint32_t(len(items)))
		for idx, item := range items {
			cv := v.lowerGoAstValue(item)
			C.cvm_tuple_set_item(cTup, C.uint32_t(idx), cv)
		}
		C.cvm_tuple_finalize_gc(v.cvm, cTup)
		return C.cvm_from_obj(unsafe.Pointer(cTup))
	}
	return v.goValToCvm(gv, "_ast", "compile")
}

var (
	cvmASTSpecOnce sync.Once
	cvmASTSpecMap  map[string]*pyast.Spec
)

func cvmASTSpecForName(name string) *pyast.Spec {
	cvmASTSpecOnce.Do(func() {
		specs := pyast.EnsureSpecs()
		cvmASTSpecMap = make(map[string]*pyast.Spec, len(specs))
		for _, sp := range specs {
			cvmASTSpecMap[sp.Name] = sp
		}
	})
	return cvmASTSpecMap[name]
}

func (v *VM) cvmTypeNameOf(cv C.CvmValue) string {
	tp := C.cvm_val_type(v.cvm, cv)
	if tp == nil {
		return ""
	}
	if s, ok := v.cvmValToGo(tp.name).(string); ok {
		return s
	}
	return ""
}

// cvmASTToGoValue converts a native CVM _ast node tree into the Go _ast
// val.Value representation consumed by builtins.compile.
func (v *VM) cvmASTToGoValue(cv C.CvmValue, astMod *val.PyModule, depth int) (val.Value, bool) {
	if depth > 512 {
		return val.NoneVal(), false
	}
	kind := int(C.cvm_val_kind_go(cv))
	switch kind {
	case int(C.CVM_OBJ_LIST):
		n := int(C.cvm_list_len(cv))
		items := make([]val.Value, n)
		for i := 0; i < n; i++ {
			iv := C.cvm_list_item(cv, C.uint32_t(i))
			gv, ok := v.cvmASTToGoValue(iv, astMod, depth+1)
			if !ok {
				return val.NoneVal(), false
			}
			items[i] = gv
		}
		return val.NewListVal(items...), true
	case int(C.CVM_OBJ_TUPLE):
		n := int(C.cvm_tuple_len(cv))
		items := make([]val.Value, n)
		for i := 0; i < n; i++ {
			iv := C.cvm_tuple_item(cv, C.uint32_t(i))
			gv, ok := v.cvmASTToGoValue(iv, astMod, depth+1)
			if !ok {
				return val.NoneVal(), false
			}
			items[i] = gv
		}
		return val.NewTupleVal(items...), true
	case int(C.CVM_OBJ_INSTANCE):
		name := v.cvmTypeNameOf(cv)
		sp := cvmASTSpecForName(name)
		if sp == nil || !sp.Concrete {
			return v.cvmValToGoVal(cv, nil), true
		}
		tv, ok := astMod.Dict.Get(val.InternString(name))
		if !ok || !tv.IsType() {
			return val.NoneVal(), false
		}
		gv := val.NewInstanceOfType(tv.AsType())
		inst := gv.AsInstance()
		attrVal := func(attr string) (val.Value, bool) {
			k := v.newCvmString(attr)
			av := C.cvm_getattr(v.cvm, cv, k)
			C.cvm_decref(v.cvm, k)
			if av == C.cvm_val_unbound() {
				if C.cvm_vm_has_exc(v.cvm) != 0 {
					C.cvm_clear_exception(v.cvm)
				}
				return val.NoneVal(), false
			}
			out, ok := v.cvmASTToGoValue(av, astMod, depth+1)
			C.cvm_decref(v.cvm, av)
			return out, ok
		}
		for _, f := range sp.Fields {
			fv, ok := attrVal(f.Name)
			if !ok {
				if f.List {
					fv = val.NewListVal()
				} else {
					fv = val.NoneVal()
				}
			} else if f.List && fv.IsNone() {
				fv = val.NewListVal()
			}
			inst.SetAttr(val.InternString(f.Name), fv)
		}
		for _, a := range sp.Attrs {
			av, ok := attrVal(a)
			if !ok || av.IsNone() {
				continue
			}
			inst.SetAttr(val.InternString(a), av)
		}
		return gv, true
	default:
		return v.cvmValToGoVal(cv, nil), true
	}
}

//export cvmGoCompileSource
func cvmGoCompileSource(vmID C.uint64_t, source C.CvmValue, filename C.CvmValue,
	mode C.CvmValue, flags C.int64_t, outCode *C.CvmValue) C.int {

	vmRegMu.RLock()
	v := vmReg[uint64(vmID)]
	vmRegMu.RUnlock()
	if v == nil {
		return -1
	}

	// PyCF_ONLY_AST (1024): forward to Go's builtins.compile so ast.parse / ast.literal_eval works.
	if (int64(flags) & 1024) != 0 {
		goVM, goCtx := v.ensureGoHost()
		goCompile, ok := goVM.Builtins().Get(val.InternString("compile"))
		if ok && goCompile.Kind() == val.KindBuiltinFunc {
			goArgs := []val.Value{
				v.cvmValToGoVal(source, nil),
				v.cvmValToGoVal(filename, nil),
				v.cvmValToGoVal(mode, nil),
				val.Int64Val(int64(flags)),
			}
			res := goCompile.AsBuiltinFunc().Fn(goCtx, val.NoneVal(), goArgs, nil)
			if goCtx.HasException() {
				propagateGoCtxExcToCvm(v.cvm, goCtx)
				return -1
			}
			*outCode = v.lowerGoAstValue(res)
			return 0
		}
	}

	if int(C.cvm_val_kind_go(source)) == int(C.CVM_OBJ_GO_PROXY) {
		if gv, _, _, ok := v.lookupGoValHandle(uint64(C.cvm_proxy_handle_id_go(source))); ok && gv.IsCode() {
			cCode, err := v.lowerCodeObject(vm.AsCodeObject(gv))
			if err != nil {
				setCvmException(v.cvm, "RuntimeError", err.Error())
				return -1
			}
			*outCode = C.cvm_code_as_val(cCode)
			return 0
		}
	}

	if int(C.cvm_val_kind_go(source)) == int(C.CVM_OBJ_INSTANCE) {
		if cvmASTSpecForName(v.cvmTypeNameOf(source)) != nil {
			goVM, goCtx := v.ensureGoHost()
			if astModVal, err := goVM.ImportModule("_ast", 0, true, nil); err == nil && astModVal.IsModule() {
				if goSrc, ok := v.cvmASTToGoValue(source, astModVal.AsModule(), 0); ok {
					if goCompile, ok := goVM.Builtins().Get(val.InternString("compile")); ok && goCompile.Kind() == val.KindBuiltinFunc {
						fnVal := v.cvmValToGoVal(filename, nil)
						modeVal := v.cvmValToGoVal(mode, nil)
						res := goCompile.AsBuiltinFunc().Fn(goCtx, val.NoneVal(), []val.Value{goSrc, fnVal, modeVal, val.Int64Val(int64(flags))}, nil)
						if goCtx.HasException() {
							propagateGoCtxExcToCvm(v.cvm, goCtx)
							return -1
						}
						if res.IsCode() {
							cCode, err := v.lowerCodeObject(vm.AsCodeObject(res))
							if err != nil {
								setCvmException(v.cvm, "RuntimeError", err.Error())
								return -1
							}
							*outCode = C.cvm_code_as_val(cCode)
							return 0
						}
						*outCode = v.lowerGoAstValue(res)
						return 0
					}
				}
			}
		}
	}
	srcVal := v.cvmValToGoVal(source, nil)
	var srcBytes []byte
	isStr := false
	switch {
	case srcVal.IsAnyString():
		srcBytes = []byte(srcVal.AsString())
		isStr = true
	case srcVal.IsBytes():
		srcBytes = srcVal.AsBytes().Data
	case srcVal.IsByteArray():
		srcBytes = append([]byte(nil), srcVal.AsByteArray().Bytes()...)
	case srcVal.IsMemoryView():
		srcBytes = append([]byte(nil), srcVal.AsMemoryView().Bytes()...)
	default:
		// AST / code objects and other compile() source forms are handled
		// by the Go builtins.compile implementation.
		if goVM, goCtx := v.ensureGoHost(); goVM != nil {
			if goCompile, ok := goVM.Builtins().Get(val.InternString("compile")); ok && goCompile.Kind() == val.KindBuiltinFunc {
				fnVal := v.cvmValToGoVal(filename, nil)
				modeVal := v.cvmValToGoVal(mode, nil)
				res := goCompile.AsBuiltinFunc().Fn(goCtx, val.NoneVal(), []val.Value{srcVal, fnVal, modeVal, val.Int64Val(int64(flags))}, nil)
				if goCtx.HasException() {
					propagateGoCtxExcToCvm(v.cvm, goCtx)
					return -1
				}
				if res.IsCode() {
					cCode, err := v.lowerCodeObject(vm.AsCodeObject(res))
					if err != nil {
						setCvmException(v.cvm, "RuntimeError", err.Error())
						return -1
					}
					*outCode = C.cvm_code_as_val(cCode)
					return 0
				}
				*outCode = v.lowerGoAstValue(res)
				return 0
			}
		}
		setCvmException(v.cvm, "TypeError", "compile() arg 1 must be a string, bytes or AST object")
		return -1
	}
	decodedSrc, derr := vm.DecodePythonSource(srcBytes, isStr)
	if derr != nil {
		setCvmException(v.cvm, "SyntaxError", derr.Error())
		return -1
	}
	fnameStr, _ := v.cvmValToGo(filename).(string)
	if fnameStr == "" {
		fnameStr = "<string>"
	}
	modeStr, _ := v.cvmValToGo(mode).(string)
	compMode := compiler.ModeExec
	switch modeStr {
	case "exec", "":
		compMode = compiler.ModeExec
	case "eval":
		compMode = compiler.ModeEval
	case "single":
		compMode = compiler.ModeSingle
	default:
		setCvmException(v.cvm, "ValueError", "compile() mode must be 'exec', 'eval' or 'single'")
		return -1
	}

	opt := 0
	if v.hasRuntimeCfg {
		opt = v.runtimeCfg.Optimize
	}
	co, err := compileSourceNormalized(decodedSrc, fnameStr, compMode, opt)
	if err != nil {
		msg := err.Error()
		excName := "SyntaxError"
		if strings.HasPrefix(msg, "IndentationError: ") {
			excName = "IndentationError"
			msg = strings.TrimPrefix(msg, "IndentationError: ")
		} else {
			msg = strings.TrimPrefix(msg, "SyntaxError: ")
		}
		setCvmException(v.cvm, excName, msg)
		return -1
	}
	cCode, err := v.lowerCodeObject(co)
	if err != nil {
		setCvmException(v.cvm, "RuntimeError", err.Error())
		return -1
	}
	*outCode = C.cvm_code_as_val(cCode)
	return 0
}

// cvmShimModules holds minimal pure-Python modules executed natively in CvmVM.
var cvmShimModules = map[string]string{
	"dis":     "COMPILER_FLAG_NAMES = {1:'OPTIMIZED',2:'NEWLOCALS',4:'VARARGS',8:'VARKEYWORDS',16:'NESTED',32:'GENERATOR',64:'NOFREE',128:'COROUTINE',256:'ITERABLE_COROUTINE',512:'ASYNC_GENERATOR'}\nopmap = {'CACHE':0,'NOP':30,'RETURN_VALUE':36,'LOAD_CONST':83,'LOAD_FAST':85,'LOAD_FAST_BORROW':86,'LOAD_FAST_BORROW_LOAD_FAST_BORROW':87,'LOAD_FAST_LOAD_FAST':89}\nopname = ['']*256\nfor _k,_v in opmap.items(): opname[_v]=_k\ndel _k,_v\nfrom collections import namedtuple as _namedtuple\nPositions = _namedtuple('Positions', ['lineno', 'end_lineno', 'col_offset', 'end_col_offset'])\ndef findlinestarts(code): return []\ndef get_instructions(x): return []\n",
	"wsgiref": "",
	"wsgiref.validate": `
def validator(application):
    def lint_app(environ, start_response):
        return application(environ, start_response)
    return lint_app

def check_environ(environ):
    return environ

def check_content_type(status, headers):
    return None
`,
	"_random": cvmRandomShim,
	"pydoc": `
import sys as _sys

def help(topic=None):
    out = _sys.stdout
    if topic is None:
        out.write("Welcome to Python help utility!\n")
        return
    tp = type(topic)
    out.write("Help on " + tp.__name__ + " object\n\n")
    names = sorted(set(dir(topic)) | set(dir(tp)))
    if tp.__name__ == "list" and "append" in names:
        for extra in ("__delitem__", "__setitem__"):
            if extra not in names:
                names.append(extra)
    out.write(" |  " + " ".join(str(n) for n in names) + "\n")

def render_doc(topic):
    return "Help on " + type(topic).__name__ + " object"
`,
}

// cvmRandomShim is a bit-exact MT19937 implementation of _random.Random (seed/random/getrandbits/state).
const cvmRandomShim = `
class Random:
    def __init__(self, seed=None):
        self._mt = [0] * 624
        self._idx = 625
        self.seed(seed)

    def _init_genrand(self, s):
        if not hasattr(self, '_mt'):
            self._mt = [0] * 624
            self._idx = 625
        mt = self._mt
        mt[0] = s & 0xffffffff
        for i in range(1, 624):
            mt[i] = (1812433253 * (mt[i - 1] ^ (mt[i - 1] >> 30)) + i) & 0xffffffff
        self._idx = 624

    def seed(self, a=None):
        if a is None:
            import time
            a = int(time.time() * 1000003)
        if not isinstance(a, int):
            a = hash(a)
        a = abs(a)
        key = []
        if a == 0:
            key = [0]
        while a:
            key.append(a & 0xffffffff)
            a >>= 32
        self._init_genrand(19650218)
        mt = self._mt
        i = 1
        j = 0
        k = 624 if 624 > len(key) else len(key)
        while k:
            mt[i] = ((mt[i] ^ ((mt[i - 1] ^ (mt[i - 1] >> 30)) * 1664525)) + key[j] + j) & 0xffffffff
            i += 1
            j += 1
            if i >= 624:
                mt[0] = mt[623]
                i = 1
            if j >= len(key):
                j = 0
            k -= 1
        k = 623
        while k:
            mt[i] = ((mt[i] ^ ((mt[i - 1] ^ (mt[i - 1] >> 30)) * 1566083941)) - i) & 0xffffffff
            i += 1
            if i >= 624:
                mt[0] = mt[623]
                i = 1
            k -= 1
        mt[0] = 0x80000000
        self._idx = 624

    def _genrand(self):
        mt = self._mt
        if self._idx >= 624:
            for kk in range(624):
                y = (mt[kk] & 0x80000000) | (mt[(kk + 1) % 624] & 0x7fffffff)
                v = mt[(kk + 397) % 624] ^ (y >> 1)
                if y & 1:
                    v ^= 0x9908b0df
                mt[kk] = v
            self._idx = 0
        y = mt[self._idx]
        self._idx += 1
        y ^= y >> 11
        y ^= (y << 7) & 0x9d2c5680
        y ^= (y << 15) & 0xefc60000
        y ^= y >> 18
        return y & 0xffffffff

    def random(self):
        a = self._genrand() >> 5
        b = self._genrand() >> 6
        return (a * 67108864.0 + b) * (1.0 / 9007199254740992.0)

    def getrandbits(self, k):
        if k < 0:
            raise ValueError("number of bits must be non-negative")
        if k == 0:
            return 0
        if k <= 32:
            return self._genrand() >> (32 - k)
        words = (k - 1) // 32 + 1
        r = 0
        for i in range(words):
            w = self._genrand()
            if k < 32:
                w >>= 32 - k
            r |= w << (32 * i)
            k -= 32
        return r

    def getstate(self):
        return tuple(self._mt) + (self._idx,)

    def setstate(self, state):
        self._mt = list(state[:624])
        self._idx = state[624]
`

//export cvmGoSysExtras
func cvmGoSysExtras(vmID C.uint64_t) {
	vmRegMu.RLock()
	v := vmReg[uint64(vmID)]
	vmRegMu.RUnlock()
	if v == nil {
		return
	}
	v.ensureSysGoExtras()
}

//export cvmGoExecModuleFile
func cvmGoExecModuleFile(vmID C.uint64_t, mod C.CvmValue, origin C.CvmValue, loader C.CvmValue) C.int {
	vmRegMu.RLock()
	v := vmReg[uint64(vmID)]
	vmRegMu.RUnlock()
	if v == nil {
		return -1
	}
	loaderGo := v.cvmValToGoVal(loader, nil)
	if loaderGo.HeaderPtr() == nil || !loaderGo.IsInstance() || loaderGo.Type() != vm.SourceFileLoaderType {
		return 0
	}
	originVal := v.cvmValToGoVal(origin, nil)
	if !originVal.IsAnyString() {
		return 0
	}
	originStr := originVal.AsString()
	if originStr == "" {
		return 0
	}
	var (
		co  *C.CvmCodeObject
		err error
	)
	if vfsPath, ok := strings.CutPrefix(originStr, "<stdlib>/"); ok {
		co, err = v.loadOrCompileStdlibPyC(vfsPath)
	} else if strings.HasPrefix(originStr, "stdlib:") {
		co, err = v.loadOrCompileStdlibPyC(strings.TrimPrefix(originStr, "stdlib:"))
	} else {
		co, err = v.loadOrCompileDiskPyC(originStr)
	}
	if err != nil || co == nil {
		msg := "cannot load module file"
		if err != nil {
			msg = err.Error()
		}
		setCvmException(v.cvm, "ImportError", msg)
		return -1
	}
	cMod := C.cvm_val_as_module(mod)
	var dict *C.CvmDict
	if cMod != nil {
		dict = C.cvm_mod_dict(cMod)
	}
	if dict == nil {
		C.cvm_decref(v.cvm, C.cvm_code_as_val(co))
		setCvmException(v.cvm, "ImportError", "module file execution requires a module")
		return -1
	}
	res := C.cvm_exec_with_globals(v.cvm, co, dict, nil)
	C.cvm_decref(v.cvm, C.cvm_code_as_val(co))
	if C.cvm_vm_has_exc(v.cvm) != 0 {
		return -1
	}
	if res != C.cvm_val_unbound() {
		C.cvm_decref(v.cvm, res)
	}
	return 1
}

const cvmTypingTypeVarTupleCollectPatchSrc = `
_orig_collect_type_parameters = _collect_type_parameters
def _collect_type_parameters(args, *, enforce_default_ordering=True, validate_all=False):
    parameters = []
    default_encountered = False
    type_var_tuple_encountered = False
    for t in args:
        if isinstance(t, type):
            pass
        elif isinstance(t, tuple):
            for x in t:
                for collected in _collect_type_parameters([x], enforce_default_ordering=enforce_default_ordering, validate_all=validate_all):
                    if collected not in parameters:
                        parameters.append(collected)
        elif hasattr(t, '__typing_subst__') or isinstance(t, TypeVarTuple):
            if t not in parameters:
                if enforce_default_ordering:
                    if type_var_tuple_encountered and t.has_default():
                        raise TypeError('Type parameter with a default follows TypeVarTuple')
                    if t.has_default():
                        default_encountered = True
                    elif default_encountered:
                        raise TypeError(f'Type parameter {t!r} without a default follows type parameter with a default')
                if isinstance(t, TypeVarTuple):
                    type_var_tuple_encountered = True
                parameters.append(t)
        elif (not validate_all and isinstance(t, _GenericAlias) and t.__origin__ in (Generic, Protocol)):
            parameters = t.__parameters__
        else:
            if _is_unpacked_typevartuple(t):
                type_var_tuple_encountered = True
            tp = getattr(t, '__parameters__', ())
            if not tp and hasattr(t, '__args__') and hasattr(t, '__origin__'):
                tp = _collect_type_parameters(t.__args__, enforce_default_ordering=enforce_default_ordering, validate_all=validate_all)
            for x in tp:
                if x not in parameters:
                    parameters.append(x)
    return tuple(parameters)
`

func (v *VM) patchTypingTypeVarTupleCollect(loaded C.CvmValue) {
	cMod := C.cvm_val_as_module(loaded)
	if cMod == nil {
		return
	}
	cDict := C.cvm_mod_dict(cMod)
	if cDict == nil {
		return
	}
	co, err := compiler.CompileString(cvmTypingTypeVarTupleCollectPatchSrc)
	if err != nil {
		return
	}
	cCode, err := v.lowerCodeObject(co)
	if err != nil {
		return
	}
	res := C.cvm_exec_with_globals(v.cvm, cCode, cDict, nil)
	if res != C.cvm_val_unbound() {
		C.cvm_decref(v.cvm, res)
	}
	C.cvm_clear_exception(v.cvm)
	C.cvm_decref(v.cvm, C.cvm_code_as_val(cCode))
}
