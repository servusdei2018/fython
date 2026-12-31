package vm

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/capi"
	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

// ExtensionSuffixes returns the ordered platform native extension suffixes.
func ExtensionSuffixes() []string { return extensionSuffixes() }

// Extension suffixes per platform (CPython 3.15 + PEP 384 abi3).
func extensionSuffixes() []string {
	goos := runtime.GOOS
	triple := hostMultiarch()
	if goos == "windows" {
		return []string{".cpython-315-" + triple + ".pyd", ".pyd", ".abi3.pyd"}
	}
	if goos == "darwin" {
		return []string{".cpython-315-darwin.so", ".abi3-darwin.so", ".abi3.so",
			".abi3t-darwin.so", ".abi3t.so", ".so"}
	}
	return []string{".cpython-315-" + triple + ".so", ".abi3-" + triple + ".so", ".abi3.so",
		".abi3t-" + triple + ".so", ".abi3t.so", ".so"}
}

// Shim loading — singleton.
var (
	shimOnce   sync.Once
	shimHandle dynload.Handle
	shimLoaded bool
)

func ensureShim() (dynload.Handle, error) {
	shimOnce.Do(func() {
		capi.SetImportFunc(func(ctx *val.ExecContext, name string) (val.Value, error) {
			if ctx == nil {
				return val.NoneVal(), errors.New("no active execution context")
			}
			v, ok := ctx.VM.(*VM)
			if !ok || v == nil {
				return val.NoneVal(), errors.New("no active VM")
			}
			if v.hostImportHook != nil {
				if hv, ok := v.hostImportHook(name); ok && !hv.IsNone() {
					return hv, nil
				}
			}
			// Preserve any prior unhandled exception across speculative or failed
			// C-API imports so a later PyErr_Clear() does not leave a stale
			// unhandledException that aborts ImportNativeExtensionDirect.
			prevUnhandled := v.unhandledException
			var mod val.Value
			var err error
			func() {
				defer func() {
					if r := recover(); r != nil {
						v.unhandledException = prevUnhandled
						panic(r)
					}
				}()
				mod, err = v.ImportModule(name, 0, false, nil)
				if err != nil || ctx.HasException() {
					v.unhandledException = prevUnhandled
				}
			}()
			return mod, err
		})
		if runtime.GOOS == "linux" {
			// Make libm symbols (e.g. log2 for brotli) globally visible before loading extensions.
			_, _ = dynload.Open("libm.so.6")
		}
		candidates := shimCandidates()
		for _, p := range candidates {
			h, err := dynload.Open(p)
			if err == nil {
				shimHandle = h
				shimLoaded = true
				_ = capi.BindToShim(h)
				ensureExtensionTypeSlots()
				return
			}
		}
		// Shim not found — extension loading disabled. Not an error for pure Python.
		shimLoaded = false
	})
	if shimLoaded {
		return shimHandle, nil
	}
	return 0, errors.New("ImportError: cannot load C extension: Fython is running with CGO disabled and the ABI shim was not found; build shim/libfython_abi3.* or set FYTHON_SHIM to enable native extensions (pure-Python fallbacks are unaffected)")
}

func shimCandidates() []string {
	goos := runtime.GOOS
	goarch := runtime.GOARCH
	// Env override
	if v := os.Getenv("FYTHON_SHIM"); v != "" {
		return []string{v}
	}
	exe, _ := os.Executable()
	dir := ""
	if exe != "" {
		if idx := strings.LastIndex(exe, "/"); idx >= 0 {
			dir = exe[:idx]
		}
	}
	// Also allow cwd-relative shim/
	cwd, _ := os.Getwd()
	var names []string
	switch goos {
	case "linux":
		names = []string{"libfython_abi3.so"}
	case "darwin":
		names = []string{"libfython_abi3.dylib"}
	case "windows":
		names = []string{"python315.dll", "fython_abi3.dll", "libfython_abi3.dll"}
	default:
		names = []string{"libfython_abi3.so"}
	}
	var out []string
	for _, n := range names {
		if dir != "" {
			out = append(out, dir+"/"+n)
		}
		out = append(out, n)
		if cwd != "" {
			out = append(out, cwd+"/"+n, cwd+"/shim/"+n)
			out = append(out, cwd+"/../shim/"+n, cwd+"/../../shim/"+n)
		}
		out = append(out, "shim/"+n, "../shim/"+n)
	}
	_ = goarch
	return out
}

// stripImportErrorPrefix removes a leading "ImportError: " so a caller that
// already raises an ImportError does not double the class name in the message.
func stripImportErrorPrefix(msg string) string {
	return strings.TrimSpace(strings.TrimPrefix(msg, "ImportError:"))
}

// isExtensionFile reports whether path ends with a known extension suffix.
func isExtensionFile(path string) bool {
	for _, s := range extensionSuffixes() {
		if strings.HasSuffix(path, s) {
			return true
		}
	}
	return false
}

// execExtensionModule dlopens path and initializes module via PyInit_<shortname> (single-phase)
// or PyModuleDef_Init (multi-phase exported as PyInit_<name> returning def? Actually multi-phase exports PyInit that returns def*? No: PEP 489 multi-phase exports an init function returning 0 with PyModuleDef_Init? Let's handle both:
//
// Single-phase: PyMODINIT_FUNC PyInit_mod(void) returns PyObject* module (via PyModule_Create2).
// Multi-phase: PyMODINIT_FUNC PyInit_mod(void) calls PyModuleDef_Init(&def) then returns 0/NULL? Actually it returns NULL and def is registered? No, pattern:
//   static struct PyModuleDef def = {...}; PyMODINIT_FUNC PyInit_mod(void) { return PyModuleDef_Init(&def); }
// In that case PyInit returns def pointer (as PyObject*). Loader detects return value that is a PyModuleDef (check via flag? We can't distinguish. Approach: if PyInit returns non-NULL and FromStub gives a Module Value, treat as single-phase; else treat returned pointer as PyModuleDef* and drive multi-phase: create module via PyModule_Create2(def) ??? But PyModule_Create2 already called by extension? Hmm.
//
// Correct multi-phase handling (PEP 489): PyModuleDef_Init(def) is called BY extension's PyInit, which registers def and returns NULL? Actually doc: PyModuleDef_Init returns def pointer, not module. Extension's PyInit returns that, importer then calls PyModule_Create2? The boilerplate is:
//   static struct PyModuleDef moddef = {...};
//   PyMODINIT_FUNC PyInit_mymod(void) { return PyModuleDef_Init(&moddef); }
// Importer: def = PyInit_mymod(); mod = PyModule_FromDefAndSpec(def, spec) — which calls Py_mod_create/exec slots.
// For fython, after PyModuleDef_Init we need to create module from def (via PyModule_Create2) then call slots.
//
// Our loader will:
//  1. GIL acquire + bind ctx
//  2. dlsym PyInit_<shortname>
//  3. call it (via purego) with GIL held, converting result:
//     - If HasError -> fail
//     - If result == nil -> import error
//     - Try FromStub(result): if it is a Module Value -> single-phase success, use that module
//     - Else treat result as PyModuleDef* -> read def to get name, create module via PyModule_Create2 handler (call capi.PyModule_Create2 directly), register exec slots, run exec slots.
//  4. Populate module dict with methods already added via PyModule_Create2/AddObject (done inside handlers).
//  5. Return module Value

// ensureExtensionTypeSlots installs general C-slot bridges on types reachable
// from the builtin hierarchy. Extensions may create new types during module
// init, so this is called both before and after each extension load.
func ensureExtensionTypeSlots() {
	capi.EnsureIteratorTypeCallbacks()
	capi.EnsureBoundMethodLayout()
	capi.EnsureCBufferSlots()
}

func execExtensionModule(ctx *val.ExecContext, modVal val.Value, filePath string) error {
	var vm *VM
	if ctx != nil {
		if v, ok := ctx.VM.(*VM); ok {
			vm = v
		}
	}
	if vm != nil && vm.sandboxBlocksNative() {
		return errors.New("PermissionError: native extensions and ctypes are disabled by sandbox policy")
	}
	ensureExtensionTypeSlots()
	// Materialize in-zip extensions to a dlopen-able path before shim handling.
	if resolved, ok, err := resolveExtensionPath(filePath); err != nil {
		return fmt.Errorf("ImportError: %v", err)
	} else if ok {
		filePath = resolved
	}
	shimHandle, err := ensureShim()
	if err != nil {
		return err
	}
	_ = shimHandle
	// Short name = leaf without suffix, per CPython: module name is last component of fullname (e.g., pkg.mod -> PyInit_mod)
	mod := modVal.AsModule()
	fullName := mod.Name
	short := fullName
	if idx := strings.LastIndex(fullName, "."); idx >= 0 {
		short = fullName[idx+1:]
	}
	initName := "PyInit_" + short

	if vm != nil {
		vm.chargeNative()
	}
	release := capi.AcquireGIL(ctx)
	defer func() {
		release()
		if vm != nil {
			vm.checkLimitsContext()
		}
	}()
	// Ensure ctx saved GIL (AcquireGIL already bound).
	h, err := dynload.Open(filePath)
	if err != nil {
		return fmt.Errorf("ImportError: %v", err)
	}
	// Prefer PEP 793 PyModExport_<short> when present; fall back to legacy PyInit_<short>.
	exportName := "PyModExport_" + short
	if sym, err := dynload.Sym(h, exportName); err == nil && sym != 0 {
		var pyModExport func() unsafe.Pointer
		dynload.RegisterFunc(&pyModExport, sym)
		var slots unsafe.Pointer
		var panicked any
		if vm != nil {
			vm.chargeNative()
		}
		func() {
			defer func() { panicked = recover() }()
			slots = pyModExport()
		}()
		if vm != nil {
			if e, ok := panicked.(error); ok && (errors.Is(e, ErrTimeoutExceeded) || errors.Is(e, ErrStepLimitExceeded)) {
				panic(e)
			}
			vm.checkLimitsContext()
		}
		if panicked != nil {
			if ctx != nil && ctx.HasException() {
				return errors.New("exception during import")
			}
			return fmt.Errorf("ImportError: panic in %s: %v", exportName, panicked)
		}
		if ctx != nil && ctx.HasException() {
			return errors.New("exception during import")
		}
		if slots == nil {
			return fmt.Errorf("ImportError: %s returned NULL", exportName)
		}
		var specStub unsafe.Pointer
		if specVal, ok := mod.Dict.Get(val.InternString("__spec__")); ok && !specVal.IsNone() {
			specStub = val.ArenaBorrowStub(specVal)
		}
		modStub := capi.PyModule_FromSlotsAndSpec(slots, specStub)
		if modStub == nil {
			if ctx != nil && ctx.HasException() {
				return errors.New("exception during import")
			}
			return fmt.Errorf("ImportError: PyModule_FromSlotsAndSpec failed for %s", fullName)
		}
		createdVal := val.ArenaFromStub(modStub)
		if createdVal.IsModule() {
			copyModuleMetadata(createdVal, modVal)
			src := createdVal.AsModule()
			for _, it := range src.Dict.Items() {
				mod.Dict.Set(it.Key, it.Value)
			}
			if mod.File == "" {
				mod.File = filePath
			}
		}
		// Register the created module before running Py_mod_exec so re-entrant
		// imports during exec observe attributes set so far (circular imports).
		prevMod, hadPrevMod := registerCreatedModule(vm, fullName, createdVal)
		if vm != nil {
			vm.chargeNative()
		}
		execRet := capi.PyModule_Exec(modStub)
		if vm != nil {
			vm.checkLimitsContext()
		}
		if execRet != 0 || (ctx != nil && ctx.HasException()) {
			restoreModuleOnFailure(vm, fullName, prevMod, hadPrevMod)
			if ctx != nil && ctx.HasException() {
				return errors.New("exception during import")
			}
			return fmt.Errorf("ImportError: PyModule_Exec failed for %s", fullName)
		}
		if createdVal.IsModule() {
			src := createdVal.AsModule()
			for _, it := range src.Dict.Items() {
				mod.Dict.Set(it.Key, it.Value)
			}
			if mod.File == "" {
				mod.File = filePath
			}
		}
		ensureExtensionTypeSlots()
		return nil
	}

	// Do not Dlclose — keep loaded for process lifetime (modules stay).
	sym, err := dynload.Sym(h, initName)
	if err != nil {
		return fmt.Errorf("ImportError: %v (no %s entry point)", err, initName)
	}
	var pyInit func() unsafe.Pointer
	dynload.RegisterFunc(&pyInit, sym)
	// Call PyInit
	// Use recover to catch unexpected Go panics from handlers (handlers shouldn't panic, they set errors).
	var result unsafe.Pointer
	var panicked any
	if vm != nil {
		vm.chargeNative()
	}
	func() {
		defer func() { panicked = recover() }()
		result = pyInit()
	}()
	if vm != nil {
		if e, ok := panicked.(error); ok && (errors.Is(e, ErrTimeoutExceeded) || errors.Is(e, ErrStepLimitExceeded)) {
			panic(e)
		}
		vm.checkLimitsContext()
	}
	if panicked != nil {
		if ctx != nil && ctx.HasException() {
			return errors.New("exception during import")
		}
		return fmt.Errorf("ImportError: panic in %s: %v", initName, panicked)
	}
	if ctx != nil && ctx.HasException() {
		return errors.New("exception during import")
	}
	if result == nil {
		return fmt.Errorf("ImportError: %s returned NULL", initName)
	}
	// Check if result is module (single-phase)
	// Use arena reverse lookup: if FromStub gives Module kind, it's single-phase.
	v := val.ArenaFromStub(result)
	if v.IsModule() {
		// Single-phase: extension already created module and added methods via PyModule_AddObject.
		// fython's module dict is v's dict; merge into modVal's dict (loader expects modVal to be used).
		// Instead, copy dict entries from v into modVal? Or replace modVal reference in sys.modules with v?
		// Loader's caller (ImportModule fast-path) already registered modVal before exec. For extension, we need to ensure sys.modules points to the module returned by PyInit (v), not the placeholder modVal.
		// So we signal caller via mod.Dict replacement: copy all entries from v into modVal, and update modVal.Name/File.
		// Simpler: caller will check if exec returned a different module? Our execExtensionModule mutates modVal in place.
		src := v.AsModule()
		for _, it := range src.Dict.Items() {
			mod.Dict.Set(it.Key, it.Value)
		}
		// Preserve file/loader info
		if mod.File == "" {
			mod.File = filePath
		}
		ensureExtensionTypeSlots()
		return nil
	}
	// Else treat as PyModuleDef* (multi-phase)
	// Read def
	name, _, size, _, slots, _ := capi.ReadModuleDef(result)
	// If name empty, fall back to short
	_ = name
	// Create module from def via handler
	modStub := capi.PyModule_Create2(result, 0)
	if modStub == nil {
		return errors.New("ImportError: PyModule_Create2 failed")
	}
	createdVal := val.ArenaFromStub(modStub)
	// Merge created module dict into modVal? Or replace?
	// multi-phase createdVal may be a fresh module; copy into modVal and run exec slots.
	if createdVal.IsModule() {
		// Ensure PEP 489 exec sees the loader-provided module metadata
		// (__name__, __package__, __file__, __spec__, __loader__).
		copyModuleMetadata(createdVal, modVal)
		src := createdVal.AsModule()
		for _, it := range src.Dict.Items() {
			mod.Dict.Set(it.Key, it.Value)
		}
		if mod.File == "" {
			mod.File = filePath
		}
		// Register the created module before running Py_mod_exec so re-entrant
		// imports during exec observe attributes set so far (circular imports).
		prevMod, hadPrevMod := registerCreatedModule(vm, fullName, createdVal)
		if slots != nil {
			// Py_mod_exec signature is int (*)(PyObject *module) — one arg.
			execFn := findExecSlot(slots)
			if execFn != nil {
				var exec func(mod unsafe.Pointer) int32
				dynload.RegisterFunc(&exec, uintptr(execFn))
				if vm != nil {
					vm.chargeNative()
				}
				ret := exec(modStub)
				if vm != nil {
					vm.checkLimitsContext()
				}
				if ret != 0 || (ctx != nil && ctx.HasException()) {
					restoreModuleOnFailure(vm, fullName, prevMod, hadPrevMod)
					if ctx != nil && ctx.HasException() {
						return errors.New("exception during import")
					}
					return errors.New("ImportError: module exec failed")
				}
				// exec may have added attributes to modStub (createdVal's dict).
				// Copy again after exec (exec uses createdVal's dict via PyModule_Add*).
				// Since modStub is createdVal's stub, its dict now holds exec additions; re-copy.
				for _, it := range createdVal.AsModule().Dict.Items() {
					mod.Dict.Set(it.Key, it.Value)
				}
			}
		}
		_ = size
		ensureExtensionTypeSlots()
		return nil
	}
	return errors.New("ImportError: PyInit returned non-module/invalid def")
}

// copyModuleMetadata copies loader-provided module metadata onto a module
// created by an extension (PEP 793 or legacy multi-phase init).
func copyModuleMetadata(dst, src val.Value) {
	if !dst.IsModule() || !src.IsModule() {
		return
	}
	dm := dst.AsModule()
	sm := src.AsModule()
	if sm.Name != "" {
		dm.Name = sm.Name
	}
	if sm.Package != "" {
		dm.Package = sm.Package
	}
	if sm.File != "" {
		dm.File = sm.File
	}
	for _, key := range []string{"__name__", "__package__", "__file__", "__spec__", "__loader__", "__path__"} {
		ik := val.InternString(key)
		if mv, ok := sm.Dict.Get(ik); ok {
			dm.Dict.Set(ik, mv)
		}
	}
}

// registerCreatedModule installs the extension-created module in sys.modules
// before Py_mod_exec runs so re-entrant imports see the same module object and
// its partially populated attributes. It returns the previous entry so callers
// can restore it if module execution fails.
func registerCreatedModule(vm *VM, fullName string, createdVal val.Value) (val.Value, bool) {
	if vm == nil || vm.modules == nil || !createdVal.IsModule() {
		return val.NoneVal(), false
	}
	interned := val.InternString(fullName)
	prev, hadPrev := vm.modules.Get(interned)
	vm.modules.Set(interned, createdVal)
	return prev, hadPrev
}

func restoreModuleOnFailure(vm *VM, fullName string, prev val.Value, hadPrev bool) {
	if vm == nil || vm.modules == nil {
		return
	}
	interned := val.InternString(fullName)
	if hadPrev {
		vm.modules.Set(interned, prev)
	} else {
		vm.modules.Delete(interned)
	}
}

func formatExceptionError(exc val.Value) error {
	excType := "RuntimeError"
	if tp := exc.Type(); tp != nil && tp.Name != "" {
		excType = tp.Name
	}
	var msg string
	if exc.IsInstance() {
		if argsVal, ok := val.ExceptionArgs(exc.AsInstance()); ok && argsVal.IsTuple() {
			items := argsVal.AsTuple().Items
			if len(items) == 1 && items[0].IsAnyString() {
				msg = items[0].AsString()
			} else if len(items) > 0 {
				msg = argsVal.String()
			}
		}
	}
	if msg == "" {
		msg = exc.String()
	}
	return fmt.Errorf("%s: %s", excType, msg)
}

func findExecSlot(slots unsafe.Pointer) unsafe.Pointer {
	for i := range 16 {
		slotAddr := unsafe.Add(slots, i*16)
		slotID := *(*int32)(slotAddr)
		valPtr := *(*unsafe.Pointer)(unsafe.Add(slotAddr, 8))
		if slotID == 0 {
			break
		}
		if slotID == 2 || slotID == 85 { // exec
			return valPtr
		}
	}
	return nil
}

// ImportNativeExtensionDirect loads a native extension module directly from
// filePath and registers it under name without re-executing parent packages.
// Returns the initialized module and any submodules (prefixed with name+".")
// registered in sys.modules during initialization.
func (vm *VM) ImportNativeExtensionDirect(name, filePath string) (val.Value, map[string]val.Value, error) {
	if vm.sandboxBlocksNative() {
		return val.NoneVal(), nil, errors.New("PermissionError: native extensions and ctypes are disabled by sandbox policy")
	}
	internedName := val.InternString(name)
	modVal := val.NewModuleVal(name, filePath)
	mod := modVal.AsModule()
	if idx := strings.LastIndex(name, "."); idx >= 0 {
		mod.Package = name[:idx]
	}
	mod.Dict.Set(val.InternString("__package__"), val.NewStringVal(mod.Package))
	loaderVal := newExtensionFileLoaderVal(name, filePath)
	specVal := newModuleSpecVal(name, loaderVal, filePath, false, nil)
	mod.Dict.Set(val.InternString("__loader__"), loaderVal)
	mod.Dict.Set(val.InternString("__spec__"), specVal)
	vm.modules.Set(internedName, modVal)
	if err := execExtensionModule(&vm.execCtx, modVal, filePath); err != nil {
		vm.modules.Delete(internedName)
		if vm.execCtx.HasException() {
			exc := vm.execCtx.ActiveException
			vm.execCtx.ClearException()
			return val.NoneVal(), nil, formatExceptionError(exc)
		}
		return val.NoneVal(), nil, err
	}
	if !vm.unhandledException.IsNone() && vm.unhandledException.HeaderPtr() != nil {
		exc := vm.unhandledException
		vm.unhandledException = val.NoneVal()
		vm.modules.Delete(internedName)
		return val.NoneVal(), nil, formatExceptionError(exc)
	}
	if replaced, ok := vm.modules.Get(internedName); ok && !replaced.IsNone() {
		modVal = replaced
	}
	prefix := name + "."
	var submods map[string]val.Value
	for _, it := range vm.modules.Items() {
		if !it.Key.IsAnyString() {
			continue
		}
		k := it.Key.AsString()
		if strings.HasPrefix(k, prefix) && !it.Value.IsNone() {
			if submods == nil {
				submods = make(map[string]val.Value)
			}
			submods[k] = it.Value
		}
	}
	return modVal, submods, nil
}
