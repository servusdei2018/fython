package vm

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/servusdei2018/fython/pkg/stdlib"
	"github.com/servusdei2018/fython/pkg/val"
)

var stdlibModuleNamesOnce sync.Once
var stdlibModuleNamesVal val.Value

// stdlibModuleNames builds the sys.stdlib_module_names frozenset from
// the vendored Lib/ tree plus the Go builtin module registry. It is
// computed once and shared (frozensets are immutable).
func stdlibModuleNames() val.Value {
	stdlibModuleNamesOnce.Do(func() {
		names := make(map[string]bool)
		if entries, err := fs.ReadDir(stdlib.StdlibFS, "lib"); err == nil {
			for _, ent := range entries {
				nm := ent.Name()
				if ent.IsDir() {
					names[nm] = true
				} else if stem, ok := strings.CutSuffix(nm, ".py"); ok {
					names[stem] = true
				}
			}
		}
		names["sys"] = true
		names["builtins"] = true
		for mod := range builtinModuleLoaders {
			top := mod
			if idx := strings.Index(top, "."); idx >= 0 {
				top = top[:idx]
			}
			names[top] = true
		}
		items := make([]val.Value, 0, len(names))
		for nm := range names {
			items = append(items, val.InternString(nm))
		}
		stdlibModuleNamesVal = val.NewFrozenSetVal(items...)
	})
	return stdlibModuleNamesVal
}

// CompilerSingleflight ensures concurrent goroutines compiling the same module execute exactly once.
type compileCall struct {
	wg  sync.WaitGroup
	val *CodeObject
	err error
}

type CompilerSingleflight struct {
	mu sync.Mutex
	m  map[string]*compileCall
}

func (cs *CompilerSingleflight) Do(key string, fn func() (*CodeObject, error)) (*CodeObject, error) {
	cs.mu.Lock()
	if cs.m == nil {
		cs.m = make(map[string]*compileCall)
	}
	if c, ok := cs.m[key]; ok {
		cs.mu.Unlock()
		c.wg.Wait()
		return c.val, c.err
	}
	c := new(compileCall)
	c.wg.Add(1)
	cs.m[key] = c
	cs.mu.Unlock()

	c.val, c.err = fn()
	c.wg.Done()

	cs.mu.Lock()
	delete(cs.m, key)
	cs.mu.Unlock()

	return c.val, c.err
}

// Engine represents the shared runtime state across goroutines.
// It manages the thread-safe string intern table, root shape, builtins,
// code object cache, module singleflight compiler, and pools lightweight *VM execution contexts.
type Engine struct {
	internPool                 *val.InternPool
	rootShape                  *val.Shape
	builtins                   *val.PyDict
	vmPool                     sync.Pool
	frameSlabPool              sync.Pool
	codeCache                  sync.Map // maps canonical path or module name -> *CodeObject
	dirCache                   sync.Map // maps directory path -> *dirListing
	singleflight               CompilerSingleflight
	sharedModules              *val.PyDict
	isSharedModules            bool
	searchPaths                []string
	runtimeConfig              RuntimeConfig
	compileHook                func(src []byte) (*CodeObject, error)
	compileWithFilenameHook    func(src []byte, filename string) (*CodeObject, error)
	dynamicCompileHook         func(src []byte, filename string, mode int) (*CodeObject, error)
	dynamicCompileOptimizeHook func(src []byte, filename string, mode, optimize int) (*CodeObject, error)
	incompleteHook             func(src []byte) bool
	inputHook                  func(prompt string) (string, error)
	virtualModules             sync.Map
	asyncMode                  AsyncMode
	osPathMu                   sync.Mutex
	signals                    sigState
	stdStreams                 [3]atomic.Pointer[val.Value]
	// builtinModuleMu serialises the creation of the native modules, so
	// that two VMs sharing a module namespace cannot create two copies of
	// the same module.
	builtinModuleMu sync.Mutex
	monitoring      *monitoringState
}

// Close releases resources owned by this Engine.
func (e *Engine) Close() {}

var (
	defaultCompileHook                func(src []byte) (*CodeObject, error)
	defaultCompileWithFilenameHook    func(src []byte, filename string) (*CodeObject, error)
	defaultDynamicCompileHook         func(src []byte, filename string, mode int) (*CodeObject, error)
	defaultDynamicCompileOptimizeHook func(src []byte, filename string, mode, optimize int) (*CodeObject, error)
	defaultIncompleteHook             func(src []byte) bool
)

// SetDefaultCompileHook sets the global default callback for source compilation.
func SetDefaultCompileHook(fn func(src []byte) (*CodeObject, error)) {
	defaultCompileHook = fn
}

// SetDefaultCompileWithFilenameHook sets the global default callback for source compilation with filename.
func SetDefaultCompileWithFilenameHook(fn func(src []byte, filename string) (*CodeObject, error)) {
	defaultCompileWithFilenameHook = fn
}

// SetDynamicCompileHook sets the global default callback for dynamic eval/exec compilation.
func SetDynamicCompileHook(fn func(src []byte, filename string, mode int) (*CodeObject, error)) {
	defaultDynamicCompileHook = fn
}

// SetDynamicCompileOptimizeHook sets the global default callback for dynamic compilation with an optimization level.
func SetDynamicCompileOptimizeHook(fn func(src []byte, filename string, mode, optimize int) (*CodeObject, error)) {
	defaultDynamicCompileOptimizeHook = fn
}

// SetInputHook installs the hook used by input() when set (the REPL uses
// it to multiplex its line reader with the Python input builtin).
func (e *Engine) SetInputHook(fn func(prompt string) (string, error)) {
	e.inputHook = fn
}

// SetDefaultIncompleteHook sets the global callback reporting whether source
// is incomplete interactive input (used by compile() with
// PyCF_ALLOW_INCOMPLETE_INPUT, e.g. from codeop).
func SetDefaultIncompleteHook(fn func(src []byte) bool) {
	defaultIncompleteHook = fn
}

// IncompleteInput reports whether src needs more input before it can be
// compiled, per the registered hook (no hook means "never incomplete").
func (e *Engine) IncompleteInput(src []byte) bool {
	if e != nil && e.incompleteHook != nil {
		return e.incompleteHook(src)
	}
	if defaultIncompleteHook != nil {
		return defaultIncompleteHook(src)
	}
	return false
}

// NewEngine creates and initializes a shared Engine instance.
func NewEngine() *Engine {
	searchPaths := []string{"."}
	if p := os.Getenv("FYTHONPATH"); p != "" {
		for _, dir := range filepath.SplitList(p) {
			if dir != "" {
				searchPaths = append(searchPaths, dir)
			}
		}
	} else if p := os.Getenv("PYTHONPATH"); p != "" {
		for _, dir := range filepath.SplitList(p) {
			if dir != "" {
				searchPaths = append(searchPaths, dir)
			}
		}
	}

	e := &Engine{
		internPool:                 val.NewInternPool(256),
		rootShape:                  val.NewRootShape(),
		builtins:                   val.NewDictVal(64).AsDict(),
		searchPaths:                searchPaths,
		asyncMode:                  AsyncModeSingleThread,
		compileHook:                defaultCompileHook,
		compileWithFilenameHook:    defaultCompileWithFilenameHook,
		dynamicCompileHook:         defaultDynamicCompileHook,
		dynamicCompileOptimizeHook: defaultDynamicCompileOptimizeHook,
		incompleteHook:             defaultIncompleteHook,
		monitoring:                 newMonitoringState(),
	}
	// Temporary bootstrap VM to populate e.builtins
	bootVM := &VM{
		builtins: e.builtins,
		globals:  val.NewDictVal(16).AsDict(),
	}
	bootVM.initBuiltins()
	builtinsDict := e.builtins
	// Every VM of the engine shares the builtins dictionary, so it always
	// takes its lock.
	builtinsDict.MarkShared()
	val.FunctionBuiltinsHook = func() val.Value { return val.DictVal(builtinsDict) }

	// The builtins module carries the loader and the spec of the builtins
	// dictionary. It is installed once, because that dictionary is shared
	// by every VM of the engine.
	initImportlibTypes()
	initLazyTypingHooks()
	builtinsModVal := val.NewModuleVal("builtins", "")
	builtinsModVal.AsModule().Dict = e.builtins
	finalizeBuiltinModule(builtinsModVal)

	// The shared module namespace is built lazily: by default every VM gets
	// its own sys.modules, so building it here would be wasted work.
	e.sharedModules = nil

	e.vmPool = sync.Pool{
		New: func() any {
			return e.newVMInternal(DefaultStackSize, DefaultFrameSlabSize)
		},
	}
	return e
}

func (e *Engine) newSysModules() *val.PyDict {
	modules, _, _ := e.newSysModulesWithDiscovery()
	return modules
}

func (e *Engine) newSysModulesWithDiscovery() (*val.PyDict, []string, []startEntryPoint) {
	initImportlibTypes()
	initZipImportTypes()
	initLazyTypingHooks()

	modules := val.NewDictVal(64).AsDict()
	eff := e.runtimeConfig.Effective()
	disc := discoverVenvAndPaths(e.runtimeConfig, e.searchPaths)

	// 1. Built-in sys module
	sysModVal := val.NewModuleVal("sys", "")
	sysMod := sysModVal.AsModule()
	sysMod.Dict.Set(val.InternString("modules"), val.ObjectVal(&modules.Header))
	sysMod.Dict.Set(val.InternString("stdlib_module_names"), stdlibModuleNames())

	// Search paths list
	pathItems := make([]val.Value, len(disc.paths))
	for i, p := range disc.paths {
		pathItems[i] = val.NewStringVal(p)
	}
	sysMod.Dict.Set(val.InternString("path"), val.NewListVal(pathItems...))

	// sys.argv and sys.orig_argv
	argv := eff.Argv
	if len(argv) == 0 {
		argv = []string{""}
	}
	argvItems := make([]val.Value, len(argv))
	for i, a := range argv {
		argvItems[i] = val.NewStringVal(a)
	}
	sysMod.Dict.Set(val.InternString("argv"), val.NewListVal(argvItems...))

	origArgv := eff.OrigArgv
	if len(origArgv) == 0 {
		origArgv = os.Args
	}
	origArgvItems := make([]val.Value, len(origArgv))
	for i, a := range origArgv {
		origArgvItems[i] = val.NewStringVal(a)
	}
	sysMod.Dict.Set(val.InternString("orig_argv"), val.NewListVal(origArgvItems...))

	sysMod.Dict.Set(val.InternString("executable"), val.NewStringVal(eff.Executable))
	sysMod.Dict.Set(val.InternString("_base_executable"), val.NewStringVal(baseExecutableFor(eff.Executable)))
	sysMod.Dict.Set(val.InternString("prefix"), val.NewStringVal(disc.prefix))
	sysMod.Dict.Set(val.InternString("exec_prefix"), val.NewStringVal(disc.prefix))
	sysMod.Dict.Set(val.InternString("base_prefix"), val.NewStringVal(disc.basePrefix))
	sysMod.Dict.Set(val.InternString("base_exec_prefix"), val.NewStringVal(disc.basePrefix))
	sysMod.Dict.Set(val.InternString("platlibdir"), val.NewStringVal("lib"))

	sysMod.Dict.Set(val.InternString("version"), val.NewStringVal("3.15.0 (main, fython) [Go]"))
	verInfo := newVersionInfoTuple(3, 15, 0, "final", 0)
	sysMod.Dict.Set(val.InternString("version_info"), verInfo)
	sysMod.Dict.Set(val.InternString("hexversion"), val.Int64Val(0x030f00f0))
	sysMod.Dict.Set(val.InternString("api_version"), val.Int64Val(1013))
	sysMod.Dict.Set(val.InternString("platform"), val.InternString(runtime.GOOS))
	sysMod.Dict.Set(val.InternString("_framework"), val.InternString(""))
	sysMod.Dict.Set(val.InternString("abiflags"), val.InternString(""))
	sysMod.Dict.Set(val.InternString("winver"), val.NoneVal())
	sysMod.Dict.Set(val.InternString("byteorder"), val.InternString("little"))
	sysMod.Dict.Set(val.InternString("maxsize"), val.Int64Val(9223372036854775807))
	sysMod.Dict.Set(val.InternString("maxunicode"), val.Int64Val(1114111))
	sysMod.Dict.Set(val.InternString("float_info"), newFloatInfo())
	sysMod.Dict.Set(val.InternString("hash_info"), newHashInfo())
	sysMod.Dict.Set(val.InternString("dont_write_bytecode"), val.BoolVal(eff.DontWriteBytecode))
	sysMod.Dict.Set(val.InternString("pycache_prefix"), val.NoneVal())

	warnItems := make([]val.Value, len(eff.WarnOptions))
	for i, w := range eff.WarnOptions {
		warnItems[i] = val.NewStringVal(w)
	}
	sysMod.Dict.Set(val.InternString("warnoptions"), val.NewListVal(warnItems...))

	xoptsDict := val.NewDictVal(len(eff.XOptions)).AsDict()
	for k, v := range eff.XOptions {
		if v == "" {
			xoptsDict.Set(val.NewStringVal(k), val.BoolVal(true))
		} else {
			xoptsDict.Set(val.NewStringVal(k), val.NewStringVal(v))
		}
	}
	sysMod.Dict.Set(val.InternString("_xoptions"), val.DictVal(xoptsDict))

	sysMod.Dict.Set(val.InternString("implementation"), implementationModule(verInfo))

	sysMod.Dict.Set(val.InternString("flags"), newSysFlags(eff))
	sysMod.Dict.Set(val.InternString("get_lazy_imports"), val.NewBuiltinFuncVal("get_lazy_imports", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if ctx != nil && ctx.VM != nil {
			if vmInst, ok := ctx.VM.(*VM); ok && vmInst.lazyImportsMode == "all" {
				return val.InternString("all")
			}
		}
		return val.InternString("normal")
	}))
	sysMod.Dict.Set(val.InternString("set_lazy_imports"), val.NewBuiltinFuncVal("set_lazy_imports", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) != 1 || !args[0].IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "set_lazy_imports() takes exactly one str argument"))
			return val.NoneVal()
		}
		mode := args[0].AsString()
		if mode != "normal" && mode != "all" {
			ctx.Raise(val.NewException(val.ValueErrorType, "mode must be 'normal' or 'all'"))
			return val.NoneVal()
		}
		if ctx != nil && ctx.VM != nil {
			if vmInst, ok := ctx.VM.(*VM); ok {
				vmInst.lazyImportsMode = mode
			}
		}
		return val.NoneVal()
	}))
	sysMod.Dict.Set(val.InternString("get_int_max_str_digits"), val.NewBuiltinFuncVal("get_int_max_str_digits", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) != 0 || len(kwnames) != 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "get_int_max_str_digits() takes no arguments"))
			return val.NoneVal()
		}
		if ctx != nil && ctx.VM != nil {
			if vmInst, ok := ctx.VM.(*VM); ok && vmInst.intMaxStrDigitsSet {
				return val.Int64Val(vmInst.intMaxStrDigits)
			}
		}
		return val.Int64Val(4300)
	}))
	sysMod.Dict.Set(val.InternString("set_int_max_str_digits"), val.NewBuiltinFuncVal("set_int_max_str_digits", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) != 1 || len(kwnames) != 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "set_int_max_str_digits() takes exactly one argument"))
			return val.NoneVal()
		}
		var v int64
		switch {
		case args[0].IsInt64():
			v = args[0].AsInt64()
		case args[0].IsBool():
			if args[0].AsBool() {
				v = 1
			}
		default:
			ctx.Raise(val.NewException(val.TypeErrorType, "set_int_max_str_digits() argument must be an integer"))
			return val.NoneVal()
		}
		if v > 2147483647 {
			ctx.Raise(val.NewException(val.OverflowErrorType, "int_max_str_digits is too large"))
			return val.NoneVal()
		}
		if v < 0 || (v != 0 && v < 640) {
			ctx.Raise(val.NewException(val.ValueErrorType, "int_max_str_digits must be either 0 or >= 640"))
			return val.NoneVal()
		}
		if ctx != nil && ctx.VM != nil {
			if vmInst, ok := ctx.VM.(*VM); ok {
				vmInst.intMaxStrDigits = v
				vmInst.intMaxStrDigitsSet = true
			}
		}
		return val.NoneVal()
	}))

	// PEP 451 / 302 import hooks
	sysMod.Dict.Set(nameMetaPath, val.NewListVal(
		val.TypeVal(BuiltinImporterType),
		val.TypeVal(FrozenImporterType),
		val.TypeVal(PathFinderType),
	))
	fileFinderHook, _ := FileFinderType.Dict.Get(namePathHook)
	ffHookCallable := val.TypeVal(FileFinderType)
	if fileFinderHook.IsBuiltinFunc() {
		ffHookCallable = fileFinderHook.AsBuiltinFunc().Fn(nil, fileFinderHook, nil, nil)
	}
	sysMod.Dict.Set(val.InternString("path_hooks"), val.NewListVal(
		val.TypeVal(ZipImporterType),
		ffHookCallable,
	))
	sysMod.Dict.Set(val.InternString("path_importer_cache"), val.NewDictVal(8))

	// Builtin module names
	builtinNames := []val.Value{
		val.InternString("sys"), val.InternString("builtins"), val.InternString("_imp"),
		val.InternString("_frozen_importlib"), val.InternString("_frozen_importlib_external"),
		val.InternString("zipimport"), val.InternString("site"), val.InternString("venv"), val.InternString("_abc"),
		val.InternString("_collections"), val.InternString("itertools"), val.InternString("_functools"),
		val.InternString("_operator"), val.InternString("operator"), val.InternString("_sre"),
		val.InternString("re"), val.InternString("_types"), val.InternString("types"),
		val.InternString("_io"), val.InternString("io"), val.InternString("os"),
		val.InternString("time"), val.InternString("math"), val.InternString("json"),
		val.InternString("gc"), val.InternString("_weakref"), val.InternString("weakref"),
		val.InternString("inspect"), val.InternString("asyncio"),
		val.InternString("_thread"), val.InternString("_typing"), val.InternString("_colorize"),
		val.InternString("_contextvars"), val.InternString("unicodedata"), val.InternString("_datetime"),
		val.InternString("binascii"), val.InternString("_hashlib"), val.InternString("_struct"),
		val.InternString("_csv"), val.InternString("_heapq"), val.InternString("_bisect"),
		val.InternString("_queue"), val.InternString("atexit"), val.InternString("errno"),
		val.InternString("zlib"), val.InternString("posix"), val.InternString("nt"),
		val.InternString("_signal"), val.InternString("select"), val.InternString("_string"),
		val.InternString("_codecs"), val.InternString("_socket"), val.InternString("_ssl"),
		val.InternString("_sqlite3"), val.InternString("_random"), val.InternString("_ast"),
		val.InternString("locale"), val.InternString("_locale"), val.InternString("gettext"),
		val.InternString("pdb"), val.InternString("marshal"),
	}
	sysMod.Dict.Set(val.InternString("builtin_module_names"), val.NewTupleVal(builtinNames...))

	// sys.intern(string)
	sysMod.Dict.Set(val.InternString("getdefaultencoding"), val.NewBuiltinFuncVal("getdefaultencoding", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewStringVal("utf-8")
	}))
	sysMod.Dict.Set(val.InternString("getfilesystemencoding"), val.NewBuiltinFuncVal("getfilesystemencoding", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewStringVal("utf-8")
	}))
	sysMod.Dict.Set(val.InternString("audit"), val.NewBuiltinFuncVal("audit", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))
	sysMod.Dict.Set(val.InternString("intern"), val.NewBuiltinFuncVal("intern", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "intern() requires 1 argument"))
			return val.NoneVal()
		}
		return val.InternString(args[0].AsString())
	}))

	// sys.exit([code])
	sysMod.Dict.Set(val.InternString("exit"), val.NewBuiltinFuncVal("exit", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		code := val.NoneVal()
		var items []val.Value
		if len(args) > 0 {
			code = args[0]
			items = []val.Value{code}
		}
		if code.IsInstance() && code.Type() != nil && (code.Type().Flags&val.FlagIsIntSub) != 0 {
			inst := code.AsInstance()
			if inst.Shape != nil {
				if idx, ok := inst.Shape.Lookup(val.InternString("\x00prim")); ok {
					if prim, ok := inst.GetSlot(idx); ok && prim.IsInt64() {
						code = prim
					}
				}
			}
		}
		exc := val.NewException(val.SystemExitType, "")
		inst := exc.AsInstance()
		inst.SetAttr(nameArgs, val.NewTupleVal(items...))
		inst.SetAttr(nameAttrCode, code)
		ctx.Raise(exc)
		return val.NoneVal()
	}))

	// sys.stdout, stderr, stdin
	outStream := e.stdStream(1)
	errStream := e.stdStream(2)
	inStream := e.stdStream(0)
	sysMod.Dict.Set(val.InternString("stdout"), outStream)
	sysMod.Dict.Set(val.InternString("stderr"), errStream)
	sysMod.Dict.Set(val.InternString("stdin"), inStream)
	sysMod.Dict.Set(val.InternString("__stdout__"), outStream)
	sysMod.Dict.Set(val.InternString("__stderr__"), errStream)
	sysMod.Dict.Set(val.InternString("__stdin__"), inStream)

	// sys._getframe([depth=0])
	sysMod.Dict.Set(val.InternString("_getframe"), val.NewBuiltinFuncVal("_getframe", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		depth := 0
		if len(args) > 0 && args[0].IsInt64() {
			depth = int(args[0].AsInt64())
		}
		if depth < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "call stack is not deep enough"))
			return val.NoneVal()
		}
		vmInstance := ctx.VM.(*VM)
		targetIdx := vmInstance.activeFrameIdx - depth
		if targetIdx < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "call stack is not deep enough"))
			return val.NoneVal()
		}
		fVal := vmInstance.materializeFrame(targetIdx)
		if fVal.IsNone() {
			ctx.Raise(val.NewException(val.ValueErrorType, "call stack is not deep enough"))
			return val.NoneVal()
		}
		return fVal
	}))

	// sys.exc_info() -> (type, value, traceback)
	sysMod.Dict.Set(val.InternString("exc_info"), val.NewBuiltinFuncVal("exc_info", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		vmInstance := ctx.VM.(*VM)
		lastExc := vmInstance.lastException
		val.ClearEphemeral(lastExc)
		if lastExc.IsNone() || lastExc.HeaderPtr() == nil {
			return val.NewTupleVal(val.NoneVal(), val.NoneVal(), val.NoneVal())
		}
		tb := val.NoneVal()
		if lastExc.IsInstance() {
			vmInstance.materializeDeferredTB(lastExc)
			tb, _ = lastExc.AsInstance().GetAttr(nameTraceback)
		}
		return val.NewTupleVal(val.TypeVal(lastExc.Type()), lastExc, tb)
	}))

	// sys.exception() -> value
	sysMod.Dict.Set(val.InternString("exception"), val.NewBuiltinFuncVal("exception", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		vmInstance := ctx.VM.(*VM)
		lastExc := vmInstance.lastException
		val.ClearEphemeral(lastExc)
		if lastExc.IsNone() || lastExc.HeaderPtr() == nil {
			return val.NoneVal()
		}
		vmInstance.materializeDeferredTB(lastExc)
		return lastExc
	}))

	sysMod.Dict.Set(val.InternString("getrecursionlimit"), val.NewBuiltinFuncVal("getrecursionlimit", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.Int64Val(1000)
	}))
	sysMod.Dict.Set(val.InternString("setrecursionlimit"), val.NewBuiltinFuncVal("setrecursionlimit", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))
	sysMod.Dict.Set(val.InternString("getrefcount"), val.NewBuiltinFuncVal("getrefcount", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) != 1 || len(kwnames) != 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "sys.getrefcount() takes exactly one argument"))
			return val.NoneVal()
		}
		// Pure-Go runtime is tracing-GC managed (no exact refcounts).
		// Return 2 for bare object() sentinels and 3 for other objects so
		// callers comparing against a fresh-object() baseline do not treat
		// live objects as unreferenced temporaries.
		if args[0].Type() == val.ObjectType {
			return val.Int64Val(2)
		}
		return val.Int64Val(3)
	}))
	sysMod.Dict.Set(val.InternString("getsizeof"), val.NewBuiltinFuncVal("getsizeof", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(kwnames) != 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getsizeof() takes no keyword arguments"))
			return val.NoneVal()
		}
		if len(args) < 1 || len(args) > 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "getsizeof() expected 1 or 2 arguments"))
			return val.NoneVal()
		}
		obj := args[0]
		hasDefault := len(args) == 2
		var defVal val.Value
		if hasDefault {
			defVal = args[1]
		}
		tp := obj.Type()
		if tp == nil {
			if hasDefault {
				return defVal
			}
			ctx.Raise(val.NewException(val.TypeErrorType, "Type does not define __sizeof__"))
			return val.NoneVal()
		}
		sizeofAttr := val.InternString("__sizeof__")
		method, owner, ok := tp.LookupMRO(sizeofAttr)
		if !ok {
			if hasDefault {
				return defVal
			}
			ctx.Raise(val.NewException(val.TypeErrorType, "Type does not define __sizeof__"))
			return val.NoneVal()
		}
		var res val.Value
		if owner == val.ObjectType && tp.Basicsize > 0 {
			sz := int64(tp.Basicsize)
			if tp.Itemsize > 0 {
				var n int64
				switch obj.Kind() {
				case val.KindList:
					n = int64(len(obj.AsList().Items))
				case val.KindTuple:
					n = int64(len(obj.AsTuple().Items))
				case val.KindDict:
					n = int64(obj.AsDict().Len())
				case val.KindSet:
					n = int64(obj.AsSet().Len())
				case val.KindBytes:
					n = int64(len(obj.AsBytes().Data))
				case val.KindString, val.KindInlineStr:
					n = int64(obj.StringLen())
				}
				sz += int64(tp.Itemsize) * n
			}
			res = val.Int64Val(sz)
		} else {
			res = ctx.Call(method, []val.Value{obj}, nil)
			if ctx.HasException() {
				exc := ctx.ActiveException
				if hasDefault && exc.Type() != nil && val.IsSubclass(exc.Type(), val.TypeErrorType) {
					ctx.ClearException()
					return defVal
				}
				return val.NoneVal()
			}
		}
		num := res
		if res.IsInstance() {
			inst := res.AsInstance()
			if inst.Header.Type != nil && (inst.Header.Type.Flags&val.FlagIsIntSub) != 0 && len(inst.Slots) > 0 {
				num = inst.Slots[0]
			} else {
				if hasDefault {
					return defVal
				}
				ctx.Raise(val.NewException(val.TypeErrorType, "an integer is required"))
				return val.NoneVal()
			}
		}
		var szInt int64
		var isNeg bool
		switch {
		case num.IsInt64():
			szInt = num.AsInt64()
			isNeg = szInt < 0
		case num.IsBool():
			if num.AsBool() {
				szInt = 1
			}
		case num.IsBigInt():
			bi := &num.AsBigInt().Val
			switch {
			case bi.Sign() < 0:
				isNeg = true
			case bi.IsInt64():
				szInt = bi.Int64()
			default:
				return num
			}
		default:
			if hasDefault {
				return defVal
			}
			ctx.Raise(val.NewException(val.TypeErrorType, "an integer is required"))
			return val.NoneVal()
		}
		if isNeg {
			ctx.Raise(val.NewException(val.ValueErrorType, "__sizeof__() should return >= 0"))
			return val.NoneVal()
		}
		// Add GC header overhead for GC-tracked containers and user instances.
		switch obj.Kind() {
		case val.KindList, val.KindDict, val.KindSet, val.KindInstance:
			szInt += 16
		}
		return val.Int64Val(szInt)
	}))
	sysMod.Dict.Set(val.InternString("gettrace"), val.NewBuiltinFuncVal("gettrace", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))
	asyncgenHooksType := val.MustNewType("asyncgen_hooks", []*val.PyType{val.TupleType}, nil)
	firstiterAttr := val.InternString("firstiter")
	finalizerAttr := val.InternString("finalizer")
	asyncgenHooksType.Dict.Set(firstiterAttr, val.NewPropertyVal(
		val.NewBuiltinFuncVal("asyncgen_hooks.firstiter", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) > 0 && args[0].IsTuple() && len(args[0].AsTuple().Items) >= 1 {
				return args[0].AsTuple().Items[0]
			}
			return val.NoneVal()
		}), val.NoneVal(), val.NoneVal()))
	asyncgenHooksType.Dict.Set(finalizerAttr, val.NewPropertyVal(
		val.NewBuiltinFuncVal("asyncgen_hooks.finalizer", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) > 0 && args[0].IsTuple() && len(args[0].AsTuple().Items) >= 2 {
				return args[0].AsTuple().Items[1]
			}
			return val.NoneVal()
		}), val.NoneVal(), val.NoneVal()))
	asyncgenFirstiter := val.NoneVal()
	asyncgenFinalizer := val.NoneVal()
	makeAsyncgenHooks := func(fi, fin val.Value) val.Value {
		tv := val.NewTupleVal(fi, fin)
		tv.AsTuple().Header.Type = asyncgenHooksType
		return tv
	}
	sysMod.Dict.Set(val.InternString("get_asyncgen_hooks"), val.NewBuiltinFuncVal("get_asyncgen_hooks", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) != 0 || len(kwnames) != 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "sys.get_asyncgen_hooks() takes no arguments"))
			return val.NoneVal()
		}
		return makeAsyncgenHooks(asyncgenFirstiter, asyncgenFinalizer)
	}))
	sysMod.Dict.Set(val.InternString("set_asyncgen_hooks"), val.NewBuiltinFuncVal("set_asyncgen_hooks", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		posCount := len(args) - len(kwnames)
		if posCount > 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "set_asyncgen_hooks() takes at most 2 positional arguments"))
			return val.NoneVal()
		}
		newFI := asyncgenFirstiter
		newFin := asyncgenFinalizer
		fiSet := false
		finSet := false
		if posCount >= 1 {
			newFI = args[0]
			fiSet = true
		}
		if posCount >= 2 {
			newFin = args[1]
			finSet = true
		}
		for i, kn := range kwnames {
			kv := args[posCount+i]
			switch kn.AsString() {
			case "firstiter":
				if fiSet {
					ctx.Raise(val.NewException(val.TypeErrorType, "set_asyncgen_hooks() got multiple values for argument 'firstiter'"))
					return val.NoneVal()
				}
				newFI = kv
				fiSet = true
			case "finalizer":
				if finSet {
					ctx.Raise(val.NewException(val.TypeErrorType, "set_asyncgen_hooks() got multiple values for argument 'finalizer'"))
					return val.NoneVal()
				}
				newFin = kv
				finSet = true
			default:
				ctx.Raise(val.NewException(val.TypeErrorType, "set_asyncgen_hooks() got an unexpected keyword argument '"+kn.AsString()+"'"))
				return val.NoneVal()
			}
		}
		if !newFI.IsNone() && !val.IsCallable(newFI) {
			ctx.Raise(val.NewException(val.TypeErrorType, "callable firstiter expected"))
			return val.NoneVal()
		}
		if !newFin.IsNone() && !val.IsCallable(newFin) {
			ctx.Raise(val.NewException(val.TypeErrorType, "callable finalizer expected"))
			return val.NoneVal()
		}
		asyncgenFirstiter = newFI
		asyncgenFinalizer = newFin
		return val.NoneVal()
	}))
	sysMod.Dict.Set(val.InternString("getfilesystemencoding"), val.NewBuiltinFuncVal("getfilesystemencoding", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewStringVal("utf-8")
	}))
	sysMod.Dict.Set(val.InternString("getfilesystemencodeerrors"), val.NewBuiltinFuncVal("getfilesystemencodeerrors", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewStringVal("surrogateescape")
	}))

	excepthook := val.NewBuiltinFuncVal("excepthook", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		vmInstance, ok := ctx.VM.(*VM)
		if !ok {
			return val.NoneVal()
		}
		var exc val.Value
		if len(args) >= 2 && !args[1].IsNone() && args[1].HeaderPtr() != nil {
			exc = args[1]
		} else {
			exc = vmInstance.lastException
		}
		text := vmInstance.FormatException(exc)
		if text == "" {
			return val.NoneVal()
		}
		if sysVal, ok := vmInstance.modules.Get(nameSys); ok && sysVal.IsModule() {
			if stderrVal, ok := sysVal.AsModule().Dict.Get(nameStderr); ok && !stderrVal.IsNone() {
				write := val.GetAttrCtx(ctx, stderrVal, nameWrite)
				if !write.IsUnbound() && !write.IsNone() {
					ctx.Invoke1(write, val.NewStringVal(text))
					return val.NoneVal()
				}
				ctx.ClearException()
			}
		}
		fmt.Fprint(os.Stderr, text)
		return val.NoneVal()
	})
	sysMod.Dict.Set(val.InternString("excepthook"), excepthook)
	sysMod.Dict.Set(val.InternString("__excepthook__"), excepthook)

	displayhook := val.NewBuiltinFuncVal("displayhook", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.NoneVal()
		}
		v := args[0]
		if v.IsNone() || v.HeaderPtr() == nil {
			return val.NoneVal()
		}
		if vmInstance, ok := ctx.VM.(*VM); ok && vmInstance.builtins != nil {
			vmInstance.builtins.Set(nameUnderscore, v)
		}
		text := val.PyRepr(ctx, v) + "\n"
		if vmInstance, ok := ctx.VM.(*VM); ok {
			if sysVal, ok := vmInstance.modules.Get(nameSys); ok && sysVal.IsModule() {
				if stdoutVal, ok := sysVal.AsModule().Dict.Get(nameStdout); ok && !stdoutVal.IsNone() {
					write := val.GetAttrCtx(ctx, stdoutVal, nameWrite)
					if !write.IsUnbound() && !write.IsNone() {
						ctx.Invoke1(write, val.NewStringVal(text))
						return val.NoneVal()
					}
					ctx.ClearException()
				}
			}
		}
		_, _ = fmt.Fprint(os.Stdout, text)
		return val.NoneVal()
	})
	sysMod.Dict.Set(val.InternString("displayhook"), displayhook)
	sysMod.Dict.Set(val.InternString("__displayhook__"), displayhook)
	sysMod.Dict.Set(val.InternString("ps1"), val.NewStringVal(">>> "))
	sysMod.Dict.Set(val.InternString("ps2"), val.NewStringVal("... "))
	sysMod.Dict.Set(val.InternString("unraisablehook"), val.NewBuiltinFuncVal("unraisablehook", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))

	unraisableHookArgsType := val.MustNewType("UnraisableHookArgs", []*val.PyType{val.ObjectType}, nil)
	unraisableHookArgsType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			return val.NoneVal()
		}
		self := args[0]
		if self.IsInstance() {
			inst := self.AsInstance()
			posArgs := args[1:]
			if len(kwnames) > 0 {
				posArgs = args[1 : len(args)-len(kwnames)]
				kwStart := len(args) - len(kwnames)
				for i, kn := range kwnames {
					inst.SetAttr(kn, args[kwStart+i])
				}
			}
			for i, arg := range posArgs {
				if i < len(unraisableHookFields) {
					inst.SetAttr(unraisableHookFields[i], arg)
				}
			}
		}
		return val.NoneVal()
	}))
	unraisableHookArgsType.SyncDunderSlots()
	sysMod.Dict.Set(val.InternString("UnraisableHookArgs"), val.TypeVal(unraisableHookArgsType))

	// sys.monitoring
	sysMod.Dict.Set(val.InternString("monitoring"), e.newMonitoringModule())

	modules.Set(nameSys, sysModVal)

	// 2. Built-in builtins module
	builtinsModVal := val.NewModuleVal("builtins", "")
	builtinsMod := builtinsModVal.AsModule()
	builtinsMod.Dict = e.builtins
	modules.Set(nameBuiltins, builtinsModVal)

	// 3. Native standard library modules are created on first import, see
	//    builtinModuleLoaders.
	//
	// The builtins module is not finalized here: its dictionary is shared
	// by every VM of the engine, so the engine finalizes it once, when the
	// engine is created.
	if m, ok := modules.Get(nameSys); ok && m.IsModule() {
		finalizeBuiltinModule(m)
	}

	return modules, disc.pthImports, disc.startEntries
}

var (
	versionInfoTypeOnce sync.Once
	versionInfoType     *val.PyType
)

func newVersionInfoTuple(major, minor, micro int64, releaselevel string, serial int64) val.Value {
	versionInfoTypeOnce.Do(func() {
		versionInfoType = val.MustNewType("version_info", []*val.PyType{val.TupleType}, nil)
		versionInfoType.InvalidateVersion()
	})
	tupVal := val.NewTupleVal(
		val.Int64Val(major),
		val.Int64Val(minor),
		val.Int64Val(micro),
		val.InternString(releaselevel),
		val.Int64Val(serial),
	)
	tup := tupVal.AsTuple()
	tup.Header.Type = versionInfoType
	tup.Attrs = val.NewDictVal(5).AsDict()
	tup.Attrs.Set(val.InternString("major"), val.Int64Val(major))
	tup.Attrs.Set(val.InternString("minor"), val.Int64Val(minor))
	tup.Attrs.Set(val.InternString("micro"), val.Int64Val(micro))
	tup.Attrs.Set(val.InternString("releaselevel"), val.InternString(releaselevel))
	tup.Attrs.Set(val.InternString("serial"), val.Int64Val(serial))
	return tupVal
}

func boolToInt64(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

var (
	sysFlagsTypeOnce sync.Once
	sysFlagsType     *val.PyType
)

var sysFlagsSeqNames = [...]string{
	"debug",
	"inspect",
	"interactive",
	"optimize",
	"dont_write_bytecode",
	"no_user_site",
	"no_site",
	"ignore_environment",
	"verbose",
	"bytes_warning",
	"quiet",
	"hash_randomization",
	"isolated",
	"dev_mode",
	"utf8_mode",
	"warn_default_encoding",
	"safe_path",
	"int_max_str_digits",
}

func initSysFlagsType() {
	sysFlagsTypeOnce.Do(func() {
		t := val.MustNewType("flags", []*val.PyType{val.TupleType}, nil)
		t.Dict.Set(val.InternString("__module__"), val.InternString("sys"))
		t.Dict.Set(val.InternString("n_sequence_fields"), val.Int64Val(int64(len(sysFlagsSeqNames))))
		t.Dict.Set(val.InternString("n_fields"), val.Int64Val(22))
		t.Dict.Set(val.InternString("n_unnamed_fields"), val.Int64Val(0))
		t.Slots.TpRepr = func(ctx *val.ExecContext, o val.Value) val.Value {
			items := o.AsTuple().Items
			var b strings.Builder
			b.WriteString("sys.flags(")
			for i, name := range sysFlagsSeqNames {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(name)
				b.WriteByte('=')
				if i < len(items) {
					b.WriteString(val.PyRepr(ctx, items[i]))
				} else {
					b.WriteString("0")
				}
			}
			b.WriteByte(')')
			return val.NewStringVal(b.String())
		}
		t.Dict.Set(val.InternString("__repr__"), val.NewBuiltinFuncVal("__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 || !args[0].IsTuple() {
				return val.NewStringVal("sys.flags()")
			}
			return t.Slots.TpRepr(ctx, args[0])
		}))
		t.InvalidateVersion()
		sysFlagsType = t
	})
}

func newSysFlags(eff RuntimeConfig) val.Value {
	initSysFlagsType()
	seqVals := []val.Value{
		val.Int64Val(0), // debug
		val.Int64Val(boolToInt64(eff.Interactive)),       // inspect
		val.Int64Val(boolToInt64(eff.Interactive)),       // interactive
		val.Int64Val(int64(eff.Optimize)),                // optimize
		val.Int64Val(boolToInt64(eff.DontWriteBytecode)), // dont_write_bytecode
		val.Int64Val(boolToInt64(eff.NoUserSite)),        // no_user_site
		val.Int64Val(boolToInt64(eff.NoSite)),            // no_site
		val.Int64Val(boolToInt64(eff.IgnoreEnv)),         // ignore_environment
		val.Int64Val(0),                                  // verbose
		val.Int64Val(0),                                  // bytes_warning
		val.Int64Val(boolToInt64(eff.Quiet)),             // quiet
		val.Int64Val(1),                                  // hash_randomization
		val.Int64Val(boolToInt64(eff.Isolated)),          // isolated
		val.BoolVal(false),                               // dev_mode
		val.Int64Val(1),                                  // utf8_mode
		val.Int64Val(0),                                  // warn_default_encoding
		val.BoolVal(eff.Isolated),                        // safe_path
		val.Int64Val(4300),                               // int_max_str_digits
	}
	tupVal := val.NewTupleVal(seqVals...)
	tup := tupVal.AsTuple()
	tup.Header.Type = sysFlagsType
	tup.Attrs = val.NewDictVal(24).AsDict()
	for i, name := range sysFlagsSeqNames {
		tup.Attrs.Set(val.InternString(name), seqVals[i])
	}
	// Non-sequence fields matching CPython 3.15.2 sys.flags.
	tup.Attrs.Set(val.InternString("gil"), val.Int64Val(1))
	tup.Attrs.Set(val.InternString("thread_inherit_context"), val.Int64Val(0))
	tup.Attrs.Set(val.InternString("context_aware_warnings"), val.Int64Val(0))
	lazyFlag := int64(-1)
	if eff.LazyImports == "all" {
		lazyFlag = 1
	}
	tup.Attrs.Set(val.InternString("lazy_imports"), val.Int64Val(lazyFlag))
	tup.Attrs.Set(val.InternString("unbuffered"), val.Int64Val(boolToInt64(eff.Unbuffered)))
	return tupVal
}

func (e *Engine) sysPrefix() (string, string) {
	disc := discoverVenvAndPaths(e.runtimeConfig, e.searchPaths)
	return disc.prefix, disc.basePrefix
}

func (e *Engine) createLocaleModule() val.Value {
	modVal := val.NewModuleVal("locale", "Locale support")
	mod := modVal.AsModule()
	mod.Dict.Set(val.InternString("getencoding"), val.NewBuiltinFuncVal("getencoding", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewStringVal("UTF-8")
	}))
	mod.Dict.Set(val.InternString("getpreferredencoding"), val.NewBuiltinFuncVal("getpreferredencoding", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewStringVal("UTF-8")
	}))
	mod.Dict.Set(val.InternString("getlocale"), val.NewBuiltinFuncVal("getlocale", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewTupleVal(val.NewStringVal("en_US"), val.NewStringVal("UTF-8"))
	}))
	mod.Dict.Set(val.InternString("getdefaultlocale"), val.NewBuiltinFuncVal("getdefaultlocale", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewTupleVal(val.NewStringVal("en_US"), val.NewStringVal("UTF-8"))
	}))
	mod.Dict.Set(val.InternString("setlocale"), val.NewBuiltinFuncVal("setlocale", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewStringVal("C")
	}))
	mod.Dict.Set(val.InternString("normalize"), val.NewBuiltinFuncVal("normalize", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			return args[0]
		}
		return val.NewStringVal("")
	}))
	mod.Dict.Set(val.InternString("strcoll"), val.NewBuiltinFuncVal("strcoll", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) >= 2 {
			s1, s2 := args[0].AsString(), args[1].AsString()
			if s1 < s2 {
				return val.Int64Val(-1)
			} else if s1 > s2 {
				return val.Int64Val(1)
			}
		}
		return val.Int64Val(0)
	}))
	mod.Dict.Set(val.InternString("strxfrm"), val.NewBuiltinFuncVal("strxfrm", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			return args[0]
		}
		return val.NewStringVal("")
	}))
	mod.Dict.Set(val.InternString("localeconv"), val.NewBuiltinFuncVal("localeconv", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		d := val.NewDictVal(16).AsDict()
		d.Set(val.InternString("decimal_point"), val.NewStringVal("."))
		d.Set(val.InternString("thousands_sep"), val.NewStringVal(""))
		return val.DictVal(d)
	}))
	mod.Dict.Set(val.InternString("format_string"), val.NewBuiltinFuncVal("format_string", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) > 0 {
			return args[0]
		}
		return val.NewStringVal("")
	}))
	mod.Dict.Set(val.InternString("CHAR_MAX"), val.Int64Val(127))
	mod.Dict.Set(val.InternString("LC_ALL"), val.Int64Val(0))
	mod.Dict.Set(val.InternString("LC_CTYPE"), val.Int64Val(1))
	mod.Dict.Set(val.InternString("LC_NUMERIC"), val.Int64Val(2))
	mod.Dict.Set(val.InternString("LC_TIME"), val.Int64Val(3))
	mod.Dict.Set(val.InternString("LC_COLLATE"), val.Int64Val(4))
	mod.Dict.Set(val.InternString("LC_MONETARY"), val.Int64Val(5))
	mod.Dict.Set(val.InternString("LC_MESSAGES"), val.Int64Val(6))
	mod.Dict.Set(val.InternString("Error"), val.TypeVal(val.ValueErrorType))
	return modVal
}

// SetRuntimeConfig configures CLI flags and runtime options on this Engine.
func (e *Engine) SetRuntimeConfig(cfg RuntimeConfig) {
	e.runtimeConfig = cfg
}

// RuntimeConfig returns the configured CLI flags and runtime options on this Engine.
func (e *Engine) RuntimeConfig() RuntimeConfig {
	return e.runtimeConfig
}

// SetAsyncMode sets the coroutine scheduling strategy for this Engine.
func (e *Engine) SetAsyncMode(mode AsyncMode) {
	e.asyncMode = mode
}

// AsyncMode returns the current coroutine scheduling strategy.
func (e *Engine) AsyncMode() AsyncMode {
	return e.asyncMode
}

// newVMInternal allocates a new isolated VM attached to this Engine.
func (e *Engine) newVMInternal(stackCap, frameCap int) *VM {
	if stackCap <= 0 {
		stackCap = DefaultStackSize
	}
	if frameCap <= 0 {
		frameCap = DefaultFrameSlabSize
	}
	modules := e.sharedModules
	var pthImports []string
	var startEntries []startEntryPoint
	if !e.isSharedModules || modules == nil {
		modules, pthImports, startEntries = e.newSysModulesWithDiscovery()
	}
	v := &VM{
		engine:       e,
		stack:        make([]val.Value, stackCap),
		frames:       e.acquireFrameSlab(frameCap),
		internPool:   e.internPool,
		globals:      val.NewDictVal(64).AsDict(),
		builtins:     e.builtins,
		modules:      modules,
		context:      val.NewPyContext(),
		builtinRange: val.TypeVal(val.RangeType),
		strBuildBuf:  make([]byte, 0, 1024),
	}
	v.genResumeHook = v.resumeGenerator
	v.genReleaseHook = v.releaseGeneratorStack
	v.genCloseHook = v.closeGenerator
	v.genRunningHook = v.isGeneratorRunning
	v.coroResumeHook = v.resumeCoroutine
	v.coroReleaseHook = v.releaseCoroutineStack
	if lenVal, ok := e.builtins.Get(nameLen); ok {
		v.builtinLen = lenVal
	}
	if openVal, ok := e.builtins.Get(nameOpen); ok {
		v.builtinOpen = openVal
	}
	if isInstVal, ok := e.builtins.Get(nameIsInstance); ok {
		v.builtinIsInstance = isInstVal
	}
	if nextVal, ok := e.builtins.Get(nameBuiltinNext); ok {
		v.builtinNext = nextVal
	}
	if anyVal, ok := e.builtins.Get(val.InternString("any")); ok {
		v.builtinAny = anyVal
	}
	if allVal, ok := e.builtins.Get(val.InternString("all")); ok {
		v.builtinAll = allVal
	}
	if sumVal, ok := e.builtins.Get(val.InternString("sum")); ok {
		v.builtinSum = sumVal
	}
	if minVal, ok := e.builtins.Get(val.InternString("min")); ok {
		v.builtinMin = minVal
	}
	if maxVal, ok := e.builtins.Get(val.InternString("max")); ok {
		v.builtinMax = maxVal
	}
	if superVal, ok := e.builtins.Get(nameSuper); ok {
		v.builtinSuper = superVal
	}
	if hasattrVal, ok := e.builtins.Get(nameHasattr); ok {
		v.builtinHasattr = hasattrVal
	}
	if getattrVal, ok := e.builtins.Get(nameGetattr); ok {
		v.builtinGetattr = getattrVal
	}
	v.execCtx.Stack = v.stack
	v.execCtx.CallHook = v.callFromHook
	v.execCtx.VM = v
	if eff := e.runtimeConfig.Effective(); eff.LazyImports == "all" {
		v.lazyImportsMode = "all"
	} else {
		v.lazyImportsMode = "normal"
	}
	if !e.isSharedModules {
		mainModVal := val.NewModuleVal("__main__", "")
		mainModVal.AsModule().Dict = v.globals
		v.globals.Set(nameDunderName, nameMain)
		v.globals.Set(nameDunderDoc, val.NoneVal())
		v.globals.Set(namePackage, val.NoneVal())
		v.globals.Set(nameLoader, val.NoneVal())
		v.globals.Set(nameSpec, val.NoneVal())
		modules.Set(nameMain, mainModVal)
	}
	for _, impLine := range pthImports {
		if impLine == "import _virtualenv" {
			v.pendingVirtualenvPth = true
			continue
		}
		co, err := e.CompileDynamic([]byte(impLine+"\n"), "<pth>", 0)
		if err == nil && co != nil {
			v.RunCode(co)
			v.unhandledException = val.NoneVal()
		}
	}
	for _, ep := range startEntries {
		v.runStartEntryPoint(ep)
	}
	return v
}

type frameSlab struct {
	frames []CallFrame
}

func (e *Engine) acquireFrameSlab(minCap int) []CallFrame {
	if e != nil {
		if raw := e.frameSlabPool.Get(); raw != nil {
			slab := raw.(*frameSlab)
			if cap(slab.frames) >= minCap {
				recordFrameSlabPool(true)
				return slab.frames[:cap(slab.frames)]
			}
		}
	}
	recordFrameSlabPool(false)
	return make([]CallFrame, minCap)
}

func (e *Engine) releaseFrameSlab(slab []CallFrame) {
	if e == nil || cap(slab) < DefaultFrameSlabSize || cap(slab) > 8192 {
		return
	}
	clear(slab[:cap(slab)])
	e.frameSlabPool.Put(&frameSlab{frames: slab[:cap(slab)]})
}

// AcquireVM retrieves a lightweight *VM from the Engine's sync.Pool.
func (e *Engine) AcquireVM() *VM {
	return e.vmPool.Get().(*VM)
}

// ReleaseVM resets a *VM and returns it to the Engine's sync.Pool.
func (e *Engine) ReleaseVM(v *VM) {
	e.signals.owner.CompareAndSwap(v, nil)
	v.Reset()
	e.vmPool.Put(v)
}

// NewVM creates a new unpooled *VM attached to this Engine.
func (e *Engine) NewVM() *VM {
	return e.newVMInternal(DefaultStackSize, DefaultFrameSlabSize)
}

// NewVMWithCapacity creates a new unpooled *VM with specified stack and frame capacities.
func (e *Engine) NewVMWithCapacity(stackCap, frameCap int) *VM {
	return e.newVMInternal(stackCap, frameCap)
}

// RunCode executes a *CodeObject on a pooled VM from this Engine.
func (e *Engine) RunCode(co *CodeObject) val.Value {
	v := e.AcquireVM()
	defer e.ReleaseVM(v)
	return v.RunCode(co)
}

// RegisterGlobal registers a named global variable in the Engine's shared builtins.
func (e *Engine) RegisterGlobal(name string, v val.Value) {
	e.builtins.Set(val.InternString(name), v)
}

// RegisterFunc registers a named callable into the Engine's shared builtins.
func (e *Engine) RegisterFunc(name string, fn val.Value) {
	e.builtins.Set(val.InternString(name), fn)
}

// SetSharedModules configures whether VMs attached to this Engine share a single sys.modules
// dictionary or each maintain an isolated namespace.
func (e *Engine) SetSharedModules(enabled bool) {
	e.isSharedModules = enabled
	if enabled && e.sharedModules == nil {
		e.sharedModules = e.newSysModules()
		// Every VM of the engine reaches this namespace, so it always takes
		// its lock.
		e.sharedModules.MarkShared()
	}
}

// SetSearchPaths sets the directory search paths for module resolution.
func (e *Engine) SetSearchPaths(paths []string) {
	e.searchPaths = append([]string(nil), paths...)
	if e.sharedModules != nil {
		if sysVal, ok := e.sharedModules.Get(nameSys); ok && sysVal.IsModule() {
			disc := discoverVenvAndPaths(e.runtimeConfig, e.searchPaths)
			pathItems := make([]val.Value, len(disc.paths))
			for i, p := range disc.paths {
				pathItems[i] = val.NewStringVal(p)
			}
			sysVal.AsModule().Dict.Set(nameAttrPath, val.NewListVal(pathItems...))
		}
	}
}

// NewFileStream wraps f as a text file Value (for stream substitution).
func (e *Engine) NewFileStream(f *os.File, name string, writable bool) val.Value {
	return newStdStream(f, name, writable)
}

// SearchPaths returns the active directory search paths.
func (e *Engine) SearchPaths() []string {
	return e.searchPaths
}

func setCodeFilenameRecursive(co *CodeObject, filename string) {
	if co == nil || filename == "" {
		return
	}
	if co.FileName == "" || co.FileName == "<string>" {
		co.FileName = filename
	}
	for _, c := range co.Consts {
		if c.IsCode() {
			if child := AsCodeObject(c); child != nil {
				setCodeFilenameRecursive(child, filename)
			}
		}
	}
}

// SetCompileHook sets the source compilation callback.
func (e *Engine) SetCompileHook(fn func(src []byte) (*CodeObject, error)) {
	e.compileHook = fn
	if fn == nil {
		e.compileWithFilenameHook = nil
	} else {
		e.compileWithFilenameHook = func(src []byte, filename string) (*CodeObject, error) {
			co, err := fn(src)
			if err == nil && co != nil {
				setCodeFilenameRecursive(co, filename)
			}
			return co, err
		}
	}
}

// SetCompileWithFilenameHook sets the source compilation callback with filename.
func (e *Engine) SetCompileWithFilenameHook(fn func(src []byte, filename string) (*CodeObject, error)) {
	e.compileWithFilenameHook = fn
}

// SetDynamicCompileHook sets the source compilation callback for eval/exec.
func (e *Engine) SetDynamicCompileHook(fn func(src []byte, filename string, mode int) (*CodeObject, error)) {
	e.dynamicCompileHook = fn
}

// SetDynamicCompileOptimizeHook sets the source compilation callback for eval/exec/compile with optimize.
func (e *Engine) SetDynamicCompileOptimizeHook(fn func(src []byte, filename string, mode, optimize int) (*CodeObject, error)) {
	e.dynamicCompileOptimizeHook = fn
}

// CompileDynamic compiles Python source bytes dynamically using the configured hook.
func (e *Engine) CompileDynamic(src []byte, filename string, mode int) (*CodeObject, error) {
	if e.dynamicCompileHook != nil {
		return e.dynamicCompileHook(normalizePythonSource(src), filename, mode)
	}
	if defaultDynamicCompileHook != nil {
		return defaultDynamicCompileHook(normalizePythonSource(src), filename, mode)
	}
	return nil, errors.New("Engine: dynamic compilation hook not set")
}

// CompileDynamicWithOptimize compiles Python source bytes dynamically with an explicit optimize level.
func (e *Engine) CompileDynamicWithOptimize(src []byte, filename string, mode, optimize int) (*CodeObject, error) {
	if e.dynamicCompileOptimizeHook != nil {
		return e.dynamicCompileOptimizeHook(normalizePythonSource(src), filename, mode, optimize)
	}
	if defaultDynamicCompileOptimizeHook != nil {
		return defaultDynamicCompileOptimizeHook(normalizePythonSource(src), filename, mode, optimize)
	}
	return e.CompileDynamic(src, filename, mode)
}

// RegisterVirtualModule registers in-memory source code under the given module name.
func (e *Engine) RegisterVirtualModule(name string, src string) {
	e.virtualModules.Store(name, src)
}

// stdStream returns the shared sys.stdin/stdout/stderr file object for fd.
func (e *Engine) stdStream(fd int) val.Value {
	if p := e.stdStreams[fd].Load(); p != nil {
		return *p
	}
	files := [3]*os.File{os.Stdin, os.Stdout, os.Stderr}
	names := [3]string{"<stdin>", "<stdout>", "<stderr>"}
	v := newStdStream(files[fd], names[fd], fd != 0)
	if e.stdStreams[fd].CompareAndSwap(nil, &v) {
		return v
	}
	return *e.stdStreams[fd].Load()
}

// newFloatInfo builds sys.float_info (IEEE 754 double).
func newFloatInfo() val.Value {
	info := val.NewInstanceOfType(val.ObjectType)
	inst := info.AsInstance()
	set := func(name string, v val.Value) { inst.SetAttr(val.InternString(name), v) }
	set("max", val.Float64Val(math.MaxFloat64))
	set("max_exp", val.Int64Val(1024))
	set("max_10_exp", val.Int64Val(308))
	set("min", val.Float64Val(2.2250738585072014e-308))
	set("min_exp", val.Int64Val(-1021))
	set("min_10_exp", val.Int64Val(-307))
	set("dig", val.Int64Val(15))
	set("mant_dig", val.Int64Val(53))
	set("epsilon", val.Float64Val(2.220446049250313e-16))
	set("radix", val.Int64Val(2))
	set("rounds", val.Int64Val(1))
	return info
}

func newHashInfo() val.Value {
	info := val.NewInstanceOfType(val.ObjectType)
	inst := info.AsInstance()
	set := func(name string, v val.Value) { inst.SetAttr(val.InternString(name), v) }
	set("width", val.Int64Val(64))
	set("modulus", val.Int64Val(2305843009213693951))
	set("inf", val.Int64Val(314159))
	set("nan", val.Int64Val(0))
	set("imag", val.Int64Val(1000003))
	set("algorithm", val.InternString("siphash13"))
	set("hash_bits", val.Int64Val(64))
	set("seed_bits", val.Int64Val(128))
	set("cutoff", val.Int64Val(0))
	return info
}
