package vm

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/servusdei2018/fython/pkg/val"
)

// resolveExecutable returns the invoked interpreter path preserving symlinks.
// When os.Args[0] is a bare command name (PATH lookup), it is resolved via
// exec.LookPath and then absolutized without evaluating symlinks, so a
// `.venv/bin/python` symlink accessed via PATH keeps its venv identity.
func resolveExecutable() string {
	if len(os.Args) == 0 || os.Args[0] == "" {
		if exe, err := os.Executable(); err == nil && exe != "" {
			return filepath.Clean(exe)
		}
		return "fython"
	}
	arg0 := os.Args[0]
	if !strings.ContainsRune(arg0, filepath.Separator) && !strings.ContainsRune(arg0, '/') {
		if resolved, err := exec.LookPath(arg0); err == nil && resolved != "" {
			if abs, err := filepath.Abs(filepath.Clean(resolved)); err == nil {
				return abs
			}
			return filepath.Clean(resolved)
		}
	}
	if abs, err := filepath.Abs(filepath.Clean(arg0)); err == nil {
		return abs
	}
	return filepath.Clean(arg0)
}

// baseExecutableFor returns the resolved target for sys._base_executable.
func baseExecutableFor(invoked string) string {
	if resolved, err := filepath.EvalSymlinks(invoked); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			return filepath.Clean(resolved)
		}
		return filepath.Clean(exe)
	}
	return invoked
}

// RuntimeConfig holds the CPython-compatible command-line flags and process configuration.
type RuntimeConfig struct {
	Argv              []string
	OrigArgv          []string
	Executable        string
	Optimize          int
	DontWriteBytecode bool
	Unbuffered        bool
	IgnoreEnv         bool
	NoUserSite        bool
	NoSite            bool
	Isolated          bool
	Interactive       bool
	Quiet             bool
	WarnOptions       []string
	XOptions          map[string]string // "" value means boolean True
	LazyImports       string            // "", "normal", or "all"
}

// Validate checks runtime configuration invariants matching CPython 3.15.2.
func (cfg RuntimeConfig) Validate() error {
	if cfg.LazyImports != "" && cfg.LazyImports != "all" && cfg.LazyImports != "normal" {
		return fmt.Errorf("config_init_lazy_imports: invalid value %q; expected 'all' or 'normal'", cfg.LazyImports)
	}
	return nil
}

// EffectiveRuntimeConfig merges explicit RuntimeConfig settings with PYTHON* environment variables
// (unless IgnoreEnv or Isolated is set).
func (cfg RuntimeConfig) Effective() RuntimeConfig {
	out := cfg
	if out.Isolated {
		out.IgnoreEnv = true
		out.NoUserSite = true
	}
	if !out.IgnoreEnv {
		if !out.DontWriteBytecode && os.Getenv("PYTHONDONTWRITEBYTECODE") != "" {
			out.DontWriteBytecode = true
		}
		if !out.Unbuffered && os.Getenv("PYTHONUNBUFFERED") != "" {
			out.Unbuffered = true
		}
		if !out.NoUserSite && os.Getenv("PYTHONNOUSERSITE") != "" {
			out.NoUserSite = true
		}
		if !out.Interactive && os.Getenv("PYTHONINSPECT") != "" {
			out.Interactive = true
		}
		if out.Optimize == 0 {
			if optEnv := os.Getenv("PYTHONOPTIMIZE"); optEnv != "" {
				if n, err := strconv.Atoi(optEnv); err == nil && n > 0 {
					if n > 2 {
						n = 2
					}
					out.Optimize = n
				} else {
					out.Optimize = 1
				}
			}
		}
		if warnEnv := os.Getenv("PYTHONWARNINGS"); warnEnv != "" {
			for part := range strings.SplitSeq(warnEnv, ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					out.WarnOptions = append(out.WarnOptions, trimmed)
				}
			}
		}
		if out.LazyImports == "" {
			if liEnv := os.Getenv("PYTHON_LAZY_IMPORTS"); liEnv != "" {
				out.LazyImports = liEnv
			}
		}
	}
	if v, ok := out.XOptions["lazy_imports"]; ok {
		if v == "" {
			out.LazyImports = "<empty>"
		} else {
			out.LazyImports = v
		}
	}
	if out.Executable == "" {
		out.Executable = resolveExecutable()
	}
	return out
}

type startEntryPoint struct {
	file string
	spec string
}

type venvDiscovery struct {
	prefix                    string
	basePrefix                string
	venvRoot                  string
	includeSystemSitePackages bool
	paths                     []string
	pthImports                []string
	startEntries              []startEntryPoint
}

type pyvenvCfgInfo struct {
	home                      string
	includeSystemSitePackages bool
}

// standaloneBasePrefix computes the fallback sys.base_prefix for a standalone
// interpreter without mistaking a Go source checkout (containing go.mod) for
// a Python installation prefix.
func standaloneBasePrefix(executable string) string {
	if executable != "" {
		exeDir := filepath.Dir(executable)
		base := filepath.Base(exeDir)
		if base == "bin" || base == "Scripts" {
			parent := filepath.Dir(exeDir)
			if parent != "" && parent != "." && !fileExists(filepath.Join(parent, "go.mod")) {
				return parent
			}
		}
	}
	return "/usr/local"
}

func userBaseDir(eff RuntimeConfig) string {
	if !eff.IgnoreEnv && !eff.Isolated {
		if ub := os.Getenv("PYTHONUSERBASE"); ub != "" {
			return filepath.Clean(ub)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".local")
	}
	return ""
}

func userSiteDir(eff RuntimeConfig) string {
	base := userBaseDir(eff)
	if base == "" {
		return ""
	}
	return filepath.Join(base, "lib", "python3.15", "site-packages")
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// discoverVenvAndPaths resolves sys.prefix, sys.base_prefix, FYTHONPATH/PYTHONPATH,
// virtualenv site-packages directories, user site-packages, and .pth/.start files.
func discoverVenvAndPaths(cfg RuntimeConfig, baseSearchPaths []string) venvDiscovery {
	eff := cfg.Effective()
	basePrefix := standaloneBasePrefix(eff.Executable)
	prefix := basePrefix

	var paths []string
	seen := make(map[string]bool)
	addPath := func(p string) {
		if p == "" {
			return
		}
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}

	// 1. Initial script/cwd search path unless Isolated (-I)
	if !eff.Isolated {
		if len(baseSearchPaths) > 0 {
			addPath(baseSearchPaths[0])
		} else {
			addPath(".")
		}
	}

	// 2. FYTHONPATH and PYTHONPATH (unless -E or -I)
	if !eff.IgnoreEnv && !eff.Isolated {
		for _, envName := range []string{"FYTHONPATH", "PYTHONPATH"} {
			if envVal := os.Getenv(envName); envVal != "" {
				for _, entry := range filepath.SplitList(envVal) {
					if entry != "" {
						addPath(entry)
					}
				}
			}
		}
	}

	// 3. Remaining explicit engine search paths
	if !eff.Isolated && len(baseSearchPaths) > 1 {
		for _, p := range baseSearchPaths[1:] {
			addPath(p)
		}
	}

	// 4. Detect virtualenv root
	venvRoot := detectVenvRoot(eff)
	var cfgInfo pyvenvCfgInfo
	if venvRoot != "" {
		prefix = venvRoot
		cfgInfo = parsePyvenvCfg(filepath.Join(venvRoot, "pyvenv.cfg"))
		if cfgInfo.home != "" {
			basePrefix = filepath.Dir(cfgInfo.home)
		}
	}

	// 5. Discover site-packages and process .pth and .start files unless -S (NoSite) is passed
	var pthImports []string
	var startEntries []startEntryPoint
	if !eff.NoSite {
		if venvRoot != "" {
			siteDirs := findSitePackagesDirs(venvRoot)
			for _, sdir := range siteDirs {
				addPath(sdir)
				extraPaths, imports, starts := processSiteDirectory(sdir)
				for _, ep := range extraPaths {
					addPath(ep)
				}
				pthImports = append(pthImports, imports...)
				startEntries = append(startEntries, starts...)
			}
		}

		// User site-packages (~/.local/lib/python3.15/site-packages or PYTHONUSERBASE),
		// respecting -s, -S, -I, -E, and pyvenv.cfg include-system-site-packages.
		if !eff.NoUserSite && !eff.Isolated && (venvRoot == "" || cfgInfo.includeSystemSitePackages) {
			if uSite := userSiteDir(eff); uSite != "" && dirExists(uSite) {
				addPath(uSite)
				extraPaths, imports, starts := processSiteDirectory(uSite)
				for _, ep := range extraPaths {
					addPath(ep)
				}
				pthImports = append(pthImports, imports...)
				startEntries = append(startEntries, starts...)
			}
		}
	}

	return venvDiscovery{
		prefix:                    prefix,
		basePrefix:                basePrefix,
		venvRoot:                  venvRoot,
		includeSystemSitePackages: cfgInfo.includeSystemSitePackages,
		paths:                     paths,
		pthImports:                pthImports,
		startEntries:              startEntries,
	}
}

func detectVenvRoot(eff RuntimeConfig) string {
	// 1. Check pyvenv.cfg adjacent to or one directory above the unresolved
	// invoked executable (sys.executable). Takes precedence over VIRTUAL_ENV
	// and applies even under -E/-I, matching CPython 3.15.
	if eff.Executable != "" {
		exeDir := filepath.Dir(eff.Executable)
		for _, cand := range []string{exeDir, filepath.Dir(exeDir)} {
			if cand == "" || cand == "." || cand == "/" {
				continue
			}
			if fileExists(filepath.Join(cand, "pyvenv.cfg")) {
				return filepath.Clean(cand)
			}
		}
	}

	// 2. Check VIRTUAL_ENV environment variable (unless -E or -I)
	if !eff.IgnoreEnv && !eff.Isolated {
		if venv := os.Getenv("VIRTUAL_ENV"); venv != "" {
			if info, err := os.Stat(venv); err == nil && info.IsDir() {
				return filepath.Clean(venv)
			}
		}
	}

	// 3. Check pyvenv.cfg or .venv/pyvenv.cfg in current working directory (unless -I)
	if !eff.Isolated {
		if cwd, err := os.Getwd(); err == nil {
			if fileExists(filepath.Join(cwd, "pyvenv.cfg")) {
				return filepath.Clean(cwd)
			}
			dotVenv := filepath.Join(cwd, ".venv")
			if fileExists(filepath.Join(dotVenv, "pyvenv.cfg")) {
				return filepath.Clean(dotVenv)
			}
		}
	}

	return ""
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func parsePyvenvCfg(cfgPath string) pyvenvCfgInfo {
	var info pyvenvCfgInfo
	f, err := os.Open(cfgPath)
	if err != nil {
		return info
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		key := strings.TrimSpace(strings.ToLower(parts[0]))
		valStr := strings.TrimSpace(parts[1])
		switch key {
		case "home":
			info.home = valStr
		case "include-system-site-packages":
			info.includeSystemSitePackages = strings.EqualFold(valStr, "true")
		}
	}
	return info
}

// findSitePackagesDirs locates <venv>/lib/python3.*/site-packages (and lib64 / Lib / direct site-packages).
func findSitePackagesDirs(venvRoot string) []string {
	var dirs []string
	seen := make(map[string]bool)
	addDir := func(d string) {
		clean := filepath.Clean(d)
		if seen[clean] {
			return
		}
		if info, err := os.Stat(clean); err == nil && info.IsDir() {
			seen[clean] = true
			dirs = append(dirs, clean)
		}
	}

	// Preferred Python versions in descending order
	preferredPy := []string{"python3.15", "python3.14", "python3.13", "python3.12", "python3.11", "python3"}
	for _, libDir := range []string{"lib", "lib64"} {
		for _, pyVer := range preferredPy {
			addDir(filepath.Join(venvRoot, libDir, pyVer, "site-packages"))
		}
		if matches, err := filepath.Glob(filepath.Join(venvRoot, libDir, "python*", "site-packages")); err == nil {
			sort.Sort(sort.Reverse(sort.StringSlice(matches)))
			for _, m := range matches {
				addDir(m)
			}
		}
	}
	addDir(filepath.Join(venvRoot, "Lib", "site-packages"))
	addDir(filepath.Join(venvRoot, "site-packages"))
	return dirs
}

// processSiteDirectory reads all non-hidden *.pth and *.start files in siteDir
// in sorted order per PEP 829. When <name>.start exists alongside <name>.pth,
// import lines in <name>.pth are suppressed while path entries are preserved.
func processSiteDirectory(siteDir string) ([]string, []string, []startEntryPoint) {
	entries, err := os.ReadDir(siteDir)
	if err != nil {
		return nil, nil, nil
	}
	var pthNames []string
	var startNames []string
	startStems := make(map[string]bool)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if strings.HasSuffix(name, ".pth") {
			pthNames = append(pthNames, name)
		} else if strings.HasSuffix(name, ".start") {
			startNames = append(startNames, name)
			startStems[strings.TrimSuffix(name, ".start")] = true
		}
	}
	sort.Strings(pthNames)
	sort.Strings(startNames)

	var addedPaths []string
	var importLines []string
	for _, name := range pthNames {
		stem := strings.TrimSuffix(name, ".pth")
		suppressImports := startStems[stem]
		pPaths, pImports := parseSinglePthFile(siteDir, filepath.Join(siteDir, name), suppressImports)
		addedPaths = append(addedPaths, pPaths...)
		importLines = append(importLines, pImports...)
	}

	var startEntries []startEntryPoint
	for _, name := range startNames {
		fullPath := filepath.Join(siteDir, name)
		specs := parseSingleStartFile(fullPath)
		for _, spec := range specs {
			startEntries = append(startEntries, startEntryPoint{file: fullPath, spec: spec})
		}
	}
	return addedPaths, importLines, startEntries
}

func parseSinglePthFile(siteDir, pthPath string, suppressImports bool) ([]string, []string) {
	f, err := os.Open(pthPath)
	if err != nil {
		return nil, nil
	}
	defer func() { _ = f.Close() }()

	var addedPaths []string
	var importLines []string
	sc := bufio.NewScanner(f)
	first := true
	for sc.Scan() {
		raw := sc.Text()
		if first {
			raw = strings.TrimPrefix(raw, "\ufeff")
			first = false
		}
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "import ") || strings.HasPrefix(line, "import\t") {
			if !suppressImports {
				importLines = append(importLines, line)
			}
			continue
		}
		resolved := line
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Join(siteDir, resolved)
		}
		resolved = filepath.Clean(resolved)
		if _, err := os.Stat(resolved); err == nil {
			addedPaths = append(addedPaths, resolved)
		}
	}
	return addedPaths, importLines
}

func parseSingleStartFile(startPath string) []string {
	f, err := os.Open(startPath)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()

	var specs []string
	sc := bufio.NewScanner(f)
	first := true
	for sc.Scan() {
		raw := sc.Text()
		if first {
			raw = strings.TrimPrefix(raw, "\ufeff")
			first = false
		}
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		specs = append(specs, line)
	}
	return specs
}

func isValidDottedIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for part := range strings.SplitSeq(s, ".") {
		if part == "" {
			return false
		}
		for i, r := range part {
			isLetter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || r >= 0x80
			isDigit := r >= '0' && r <= '9'
			if i == 0 && !isLetter {
				return false
			}
			if i > 0 && !isLetter && !isDigit {
				return false
			}
		}
	}
	return true
}

func (vm *VM) runStartEntryPoint(ep startEntryPoint) {
	modPart, attrPart, ok := strings.Cut(ep.spec, ":")
	if !ok || !isValidDottedIdentifier(modPart) || !isValidDottedIdentifier(attrPart) {
		fmt.Fprintf(os.Stderr, "Invalid entry point syntax in %s: %q\n", ep.file, ep.spec)
		return
	}
	modVal, err := vm.ImportModule(modPart, 0, true, vm.globals)
	if err != nil || !vm.unhandledException.IsNone() || vm.execCtx.HasException() {
		fmt.Fprintf(os.Stderr, "Error resolving entry point %s from %s\n", ep.spec, ep.file)
		vm.unhandledException = val.NoneVal()
		vm.execCtx.ClearException()
		return
	}
	cur := modVal
	for attr := range strings.SplitSeq(attrPart, ".") {
		next := val.GetAttrCtx(&vm.execCtx, cur, val.InternString(attr))
		if vm.execCtx.HasException() || !vm.unhandledException.IsNone() {
			fmt.Fprintf(os.Stderr, "Error resolving entry point %s from %s\n", ep.spec, ep.file)
			vm.unhandledException = val.NoneVal()
			vm.execCtx.ClearException()
			return
		}
		cur = next
	}
	_ = vm.execCtx.Invoke0(cur)
	if vm.execCtx.HasException() || !vm.unhandledException.IsNone() {
		fmt.Fprintf(os.Stderr, "Error in entry point %s from %s\n", ep.spec, ep.file)
		vm.unhandledException = val.NoneVal()
		vm.execCtx.ClearException()
	}
}

func (e *Engine) createSiteModule() val.Value {
	modVal := val.NewModuleVal("site", "Append module search paths for third-party packages to sys.path")
	mod := modVal.AsModule()

	eff := e.runtimeConfig.Effective()
	disc := discoverVenvAndPaths(e.runtimeConfig, e.searchPaths)
	uBase := userBaseDir(eff)
	uSite := userSiteDir(eff)
	enableUserSite := !eff.NoUserSite && !eff.Isolated && (disc.venvRoot == "" || disc.includeSystemSitePackages)

	mod.Dict.Set(val.InternString("ENABLE_USER_SITE"), val.BoolVal(enableUserSite))
	if uBase != "" {
		mod.Dict.Set(val.InternString("USER_BASE"), val.NewStringVal(uBase))
	} else {
		mod.Dict.Set(val.InternString("USER_BASE"), val.NoneVal())
	}
	if uSite != "" {
		mod.Dict.Set(val.InternString("USER_SITE"), val.NewStringVal(uSite))
	} else {
		mod.Dict.Set(val.InternString("USER_SITE"), val.NoneVal())
	}
	mod.Dict.Set(val.InternString("PREFIXES"), val.NewListVal(val.NewStringVal(disc.prefix), val.NewStringVal(disc.prefix)))

	mod.Dict.Set(val.InternString("getuserbase"), val.NewBuiltinFuncVal("getuserbase", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if uBase == "" {
			return val.NoneVal()
		}
		return val.NewStringVal(uBase)
	}))

	mod.Dict.Set(val.InternString("getusersitepackages"), val.NewBuiltinFuncVal("getusersitepackages", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if uSite == "" {
			return val.NoneVal()
		}
		return val.NewStringVal(uSite)
	}))

	mod.Dict.Set(val.InternString("addsitedir"), val.NewBuiltinFuncVal("addsitedir", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "addsitedir() requires sitedir"))
			return val.NoneVal()
		}
		sitedir := pathArg(ctx, args[0])
		vmInstance := ctx.VM.(*VM)
		vmInstance.addSiteDir(sitedir)
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("getsitepackages"), val.NewBuiltinFuncVal("getsitepackages", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		vmInstance := ctx.VM.(*VM)
		prefix := "/usr/local"
		if sysVal, ok := vmInstance.modules.Get(nameSys); ok && sysVal.IsModule() {
			if p, ok := sysVal.AsModule().Dict.Get(namePrefix); ok && p.IsAnyString() {
				prefix = p.AsString()
			}
		}
		dirs := findSitePackagesDirs(prefix)
		if len(dirs) == 0 {
			dirs = []string{filepath.Join(prefix, "lib", "python3.15", "site-packages")}
		}
		items := make([]val.Value, len(dirs))
		for i, d := range dirs {
			items[i] = val.NewStringVal(d)
		}
		return val.NewListVal(items...)
	}))

	mod.Dict.Set(val.InternString("main"), val.NewBuiltinFuncVal("main", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))

	return modVal
}

// ProcessVirtualSiteArchive processes top-level non-hidden *.pth and PEP 829
// *.start files inside a mounted virtual zip archive (such as a bundled app's
// site-packages.zip), adding resolved virtual subdirectories to sys.path and
// executing import lines and .start entry points.
func ProcessVirtualSiteArchive(v *VM, virtualRoot string) {
	if v == nil || virtualRoot == "" {
		return
	}
	_, innerPrefix, arch, ok := splitZipArchivePath(virtualRoot)
	if !ok || arch == nil {
		return
	}

	var pthNames []string
	var startNames []string
	startStems := make(map[string]bool)
	prefixSlash := ""
	if innerPrefix != "" {
		prefixSlash = strings.TrimSuffix(innerPrefix, "/") + "/"
	}

	for name := range arch.files {
		rel := name
		if prefixSlash != "" {
			if !strings.HasPrefix(name, prefixSlash) {
				continue
			}
			rel = strings.TrimPrefix(name, prefixSlash)
		}
		if strings.Contains(rel, "/") || strings.HasPrefix(rel, ".") {
			continue
		}
		if strings.HasSuffix(rel, ".pth") {
			pthNames = append(pthNames, rel)
		} else if strings.HasSuffix(rel, ".start") {
			startNames = append(startNames, rel)
			startStems[strings.TrimSuffix(rel, ".start")] = true
		}
	}
	sort.Strings(pthNames)
	sort.Strings(startNames)

	var extraPaths []string
	var importLines []string
	for _, rel := range pthNames {
		fullKey := prefixSlash + rel
		raw, exists := arch.files[fullKey]
		if !exists {
			continue
		}
		stem := strings.TrimSuffix(rel, ".pth")
		suppressImports := startStems[stem]
		pPaths, pImports := parsePthBytes(raw, suppressImports)
		for _, p := range pPaths {
			if filepath.IsAbs(p) {
				continue
			}
			joined := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(filepath.Join(innerPrefix, p))), "/")
			if joined == "." || joined == "" {
				extraPaths = append(extraPaths, virtualRoot)
			} else if arch.dirs[joined] {
				extraPaths = append(extraPaths, strings.TrimSuffix(virtualRoot, "/")+"/"+strings.TrimPrefix(filepath.ToSlash(filepath.Clean(p)), "/"))
			}
		}
		importLines = append(importLines, pImports...)
	}

	var startEntries []startEntryPoint
	for _, rel := range startNames {
		fullKey := prefixSlash + rel
		raw, exists := arch.files[fullKey]
		if !exists {
			continue
		}
		specs := parseStartBytes(raw)
		displayFile := strings.TrimSuffix(virtualRoot, "/") + "/" + rel
		for _, spec := range specs {
			startEntries = append(startEntries, startEntryPoint{file: displayFile, spec: spec})
		}
	}

	if len(extraPaths) > 0 {
		if sysVal, ok := v.modules.Get(nameSys); ok && sysVal.IsModule() {
			if pathVal, ok := sysVal.AsModule().Dict.Get(nameAttrPath); ok && pathVal.IsList() {
				list := pathVal.AsList()
				existing := make(map[string]bool, len(list.Items))
				for _, it := range list.Items {
					if it.IsAnyString() {
						existing[filepath.Clean(it.AsString())] = true
					}
				}
				for _, p := range extraPaths {
					if !existing[filepath.Clean(p)] {
						existing[filepath.Clean(p)] = true
						list.Items = append(list.Items, val.NewStringVal(p))
					}
				}
			}
		}
	}

	for _, impLine := range importLines {
		if impLine == "import _virtualenv" {
			v.pendingVirtualenvPth = true
			continue
		}
		co, err := v.engine.CompileDynamic([]byte(impLine+"\n"), "<pth>", 0)
		if err == nil && co != nil {
			v.RunCode(co)
			v.unhandledException = val.NoneVal()
		}
	}

	for _, ep := range startEntries {
		v.runStartEntryPoint(ep)
	}
}

func parsePthBytes(raw []byte, suppressImports bool) ([]string, []string) {
	var paths []string
	var imports []string
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			line = strings.TrimPrefix(line, "\ufeff")
			first = false
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "import ") || strings.HasPrefix(line, "import\t") {
			if !suppressImports {
				imports = append(imports, line)
			}
			continue
		}
		paths = append(paths, line)
	}
	return paths, imports
}

func parseStartBytes(raw []byte) []string {
	var specs []string
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			line = strings.TrimPrefix(line, "\ufeff")
			first = false
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		specs = append(specs, line)
	}
	return specs
}

func (vm *VM) addSiteDir(siteDir string) {
	cleanDir := filepath.Clean(siteDir)
	extraPaths, imports, startEntries := processSiteDirectory(cleanDir)
	allNew := append([]string{cleanDir}, extraPaths...)

	if sysVal, ok := vm.modules.Get(nameSys); ok && sysVal.IsModule() {
		if pathVal, ok := sysVal.AsModule().Dict.Get(nameAttrPath); ok && pathVal.IsList() {
			list := pathVal.AsList()
			existing := make(map[string]bool, len(list.Items))
			for _, it := range list.Items {
				if it.IsAnyString() {
					existing[filepath.Clean(it.AsString())] = true
				}
			}
			for _, p := range allNew {
				if !existing[filepath.Clean(p)] {
					existing[filepath.Clean(p)] = true
					list.Items = append(list.Items, val.NewStringVal(p))
				}
			}
		}
	}

	for _, impLine := range imports {
		if impLine == "import _virtualenv" {
			vm.pendingVirtualenvPth = true
			continue
		}
		co, err := vm.engine.CompileDynamic([]byte(impLine+"\n"), "<pth>", 0)
		if err == nil && co != nil {
			vm.RunCode(co)
			vm.unhandledException = val.NoneVal()
		}
	}

	for _, ep := range startEntries {
		vm.runStartEntryPoint(ep)
	}
}
