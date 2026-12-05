package cli

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
	"github.com/servusdei2018/fython/pkg/vm"
)

// Magic constants for the standalone binary trailer.
const (
	BundleTrailerMagic = "FYTHBNDL"
	BundleFooterSize   = 16
	VirtualBundleRoot  = "<bundled_app>"
)

// BundleManifest describes the embedded payload inside a standalone binary.
type BundleManifest struct {
	Entry        string   `json:"entry,omitempty"`
	IsPackage    bool     `json:"is_package,omitempty"`
	EntryModule  string   `json:"entry_module,omitempty"`
	EntryPoint   string   `json:"entry_point,omitempty"`
	ScriptName   string   `json:"script_name,omitempty"`
	SitePackages string   `json:"site_packages,omitempty"`
	Optimize     int      `json:"optimize"`
	Wheels       []string `json:"wheels,omitempty"`
}

// BuildOptions contains options for constructing a standalone native executable.
type BuildOptions struct {
	Entry       string
	Output      string
	Wheels      []string
	Includes    []string
	Venv        string
	EntryPoint  string
	Script      string
	AllowNative bool
	Optimize    int
	BaseFython  string // Optional path to base fython executable (defaults to running binary)
}

// DetectBundleTrailer checks whether r contains the "FYTHBNDL" trailer.
func DetectBundleTrailer(r io.ReaderAt, size int64) (uint64, bool, error) {
	if size < BundleFooterSize {
		return 0, false, nil
	}
	footer := make([]byte, BundleFooterSize)
	if _, err := r.ReadAt(footer, size-BundleFooterSize); err != nil {
		return 0, false, err
	}
	if string(footer[8:]) != BundleTrailerMagic {
		return 0, false, nil
	}
	offset := binary.LittleEndian.Uint64(footer[:8])
	if offset >= uint64(size-BundleFooterSize) {
		return 0, false, fmt.Errorf("corrupt bundle: invalid offset %d (file size %d)", offset, size)
	}
	return offset, true, nil
}

// IsBundledExecutable reports whether the current process binary contains an embedded bundle.
func IsBundledExecutable() bool {
	exePath, err := os.Executable()
	if err != nil {
		return false
	}
	exePath, err = filepath.EvalSymlinks(exePath)
	if err != nil {
		return false
	}
	f, err := os.Open(exePath)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return false
	}
	_, ok, _ := DetectBundleTrailer(f, fi.Size())
	return ok
}

// RunBundledExecutable mounts and runs the embedded application bundle.
func RunBundledExecutable() error {
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	exePath, err = filepath.EvalSymlinks(exePath)
	if err != nil {
		return err
	}
	f, err := os.Open(exePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return err
	}
	bundleOffset, ok, err := DetectBundleTrailer(f, fi.Size())
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("not a bundled executable")
	}

	payloadSize := fi.Size() - BundleFooterSize - int64(bundleOffset)
	payloadReader := io.NewSectionReader(f, int64(bundleOffset), payloadSize)
	payloadBytes, err := io.ReadAll(payloadReader)
	if err != nil {
		return fmt.Errorf("failed to read bundle payload: %w", err)
	}

	zr, err := zip.NewReader(bytes.NewReader(payloadBytes), payloadSize)
	if err != nil {
		return fmt.Errorf("failed to open bundle zip archive: %w", err)
	}

	// 1. Read manifest
	manifestFile, err := zr.Open("__bundle_manifest__.json")
	if err != nil {
		return fmt.Errorf("bundle missing manifest: %w", err)
	}
	var manifest BundleManifest
	if err := json.NewDecoder(manifestFile).Decode(&manifest); err != nil {
		_ = manifestFile.Close()
		return fmt.Errorf("corrupt bundle manifest: %w", err)
	}
	_ = manifestFile.Close()

	// 2. Mount bundle zip in-memory
	if _, err := vm.RegisterVirtualZipArchive(VirtualBundleRoot, payloadBytes); err != nil {
		return fmt.Errorf("failed to mount bundle root: %w", err)
	}

	// 3. Mount embedded site-packages archive (if present) and wheels in-memory
	var siteVirtPath string
	if manifest.SitePackages != "" {
		sf, err := zr.Open(manifest.SitePackages)
		if err != nil {
			return fmt.Errorf("failed to open embedded site-packages %s: %w", manifest.SitePackages, err)
		}
		rawSite, err := io.ReadAll(sf)
		_ = sf.Close()
		if err != nil {
			return fmt.Errorf("failed to read embedded site-packages %s: %w", manifest.SitePackages, err)
		}
		siteVirtPath = VirtualBundleRoot + "/" + manifest.SitePackages
		if _, err := vm.RegisterVirtualZipArchive(siteVirtPath, rawSite); err != nil {
			return fmt.Errorf("failed to mount embedded site-packages %s: %w", manifest.SitePackages, err)
		}
	}

	var wheelPaths []string
	for _, wheelRel := range manifest.Wheels {
		wf, err := zr.Open(wheelRel)
		if err != nil {
			return fmt.Errorf("failed to open embedded wheel %s: %w", wheelRel, err)
		}
		rawWheel, err := io.ReadAll(wf)
		_ = wf.Close()
		if err != nil {
			return fmt.Errorf("failed to read embedded wheel %s: %w", wheelRel, err)
		}
		virtPath := VirtualBundleRoot + "/" + wheelRel
		if _, err := vm.RegisterVirtualZipArchive(virtPath, rawWheel); err != nil {
			return fmt.Errorf("failed to mount embedded wheel %s: %w", wheelRel, err)
		}
		wheelPaths = append(wheelPaths, virtPath)
	}

	// 4. Set up engine and runtime config with full standalone isolation
	// (no host PYTHONPATH, VIRTUAL_ENV, cwd .venv/pyvenv.cfg, or ~/.local).
	var argv []string
	if manifest.EntryPoint != "" {
		argv = append([]string{os.Args[0]}, os.Args[1:]...)
	} else {
		argv = append([]string{manifest.Entry}, os.Args[1:]...)
	}
	rtCfg := vm.RuntimeConfig{
		Argv:       argv,
		OrigArgv:   append([]string(nil), os.Args...),
		Optimize:   manifest.Optimize,
		Isolated:   true,
		IgnoreEnv:  true,
		NoUserSite: true,
		NoSite:     true,
	}

	prevOpt := compiler.DefaultOptimizeLevel()
	compiler.SetDefaultOptimizeLevel(manifest.Optimize)
	defer compiler.SetDefaultOptimizeLevel(prevOpt)

	eng := vm.DefaultEngine()
	prevCfg := eng.RuntimeConfig()
	eng.SetRuntimeConfig(rtCfg)
	defer eng.SetRuntimeConfig(prevCfg)

	v := eng.NewVM()

	// Replace sys.path exclusively with mounted virtual bundle paths so host
	// packages never leak into the standalone executable.
	sysModVal, ok := v.GetModule("sys")
	if ok && sysModVal.IsModule() {
		if pathVal, ok := sysModVal.AsModule().Dict.Get(val.InternString("path")); ok && pathVal.IsList() {
			list := pathVal.AsList()
			bundledPaths := make([]val.Value, 0, 2+len(wheelPaths))
			bundledPaths = append(bundledPaths, val.NewStringVal(VirtualBundleRoot))
			if siteVirtPath != "" {
				bundledPaths = append(bundledPaths, val.NewStringVal(siteVirtPath))
			}
			for _, wp := range wheelPaths {
				bundledPaths = append(bundledPaths, val.NewStringVal(wp))
			}
			list.Items = bundledPaths
		}
	}

	// Honor .pth and PEP 829 .start files inside bundled site-packages.
	if siteVirtPath != "" {
		vm.ProcessVirtualSiteArchive(v, siteVirtPath)
	}

	// 5. Execute entry point
	if manifest.EntryPoint != "" {
		modPart, attrPart, ok := strings.Cut(manifest.EntryPoint, ":")
		if !ok || !isValidEntryPointSpec(manifest.EntryPoint) {
			return fmt.Errorf("invalid bundled entry point %q", manifest.EntryPoint)
		}
		stmt := fmt.Sprintf(
			"import importlib, sys\n_m = importlib.import_module(%q)\n_fn = _m\nfor _a in %q.split('.'):\n    _fn = getattr(_fn, _a)\nsys.exit(_fn())\n",
			modPart, attrPart,
		)
		co, err := compiler.CompileSourceModeWithOptimize([]byte(stmt), "<entry_point>", compiler.ModeExec, manifest.Optimize)
		if err != nil {
			return err
		}
		v.SetGlobal("__name__", val.NewStringVal("__main__"))
		v.RunCode(co)
		return unhandledError(v)
	}

	if manifest.IsPackage {
		stmt := "import runpy\nrunpy._run_module_as_main('__main__', False)\n"
		co, err := compiler.CompileSourceModeWithOptimize([]byte(stmt), "<runpy>", compiler.ModeExec, manifest.Optimize)
		if err != nil {
			return err
		}
		v.RunCode(co)
		return unhandledError(v)
	}

	entryFile, err := zr.Open(manifest.Entry)
	if err != nil {
		return fmt.Errorf("failed to open bundled entry file %s: %w", manifest.Entry, err)
	}
	src, err := io.ReadAll(entryFile)
	_ = entryFile.Close()
	if err != nil {
		return fmt.Errorf("failed to read bundled entry file %s: %w", manifest.Entry, err)
	}

	co, err := compiler.CompileSourceModeWithOptimize(src, manifest.Entry, compiler.ModeExec, manifest.Optimize)
	if err != nil {
		return err
	}
	v.SetGlobal("__name__", val.NewStringVal("__main__"))
	v.SetGlobal("__file__", val.NewStringVal(manifest.Entry))
	v.RunCode(co)
	return unhandledError(v)
}

// BuildStandaloneBinary builds a self-contained zero-toolchain executable from opts.
func BuildStandaloneBinary(opts BuildOptions) error {
	basePath := opts.BaseFython
	if basePath == "" {
		basePath = os.Getenv("FYTHON_EXECUTABLE")
	}
	if basePath == "" {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("failed to resolve current executable: %w", err)
		}
		basePath = exe
	}
	basePath, err := filepath.EvalSymlinks(basePath)
	if err != nil {
		return fmt.Errorf("failed to resolve symlinks for %s: %w", basePath, err)
	}

	baseBytes, err := os.ReadFile(basePath)
	if err != nil {
		return fmt.Errorf("failed to read base fython executable %s: %w", basePath, err)
	}

	// If the base binary is already bundled, strip the trailer and payload to recover the pristine base.
	if len(baseBytes) >= BundleFooterSize && string(baseBytes[len(baseBytes)-8:]) == BundleTrailerMagic {
		oldOffset := binary.LittleEndian.Uint64(baseBytes[len(baseBytes)-16 : len(baseBytes)-8])
		if oldOffset < uint64(len(baseBytes)-BundleFooterSize) {
			baseBytes = baseBytes[:oldOffset]
		}
	}

	// Validate target mode: exactly one of Entry, --entry-point, or --script.
	targetModes := 0
	if opts.Entry != "" {
		targetModes++
	}
	if opts.EntryPoint != "" {
		targetModes++
	}
	if opts.Script != "" {
		targetModes++
	}
	if targetModes == 0 {
		return errors.New("must specify an entry script/package, --entry-point <pkg.mod:func>, or --script <console_script>")
	}
	if targetModes > 1 {
		return errors.New("entry script/package, --entry-point, and --script are mutually exclusive")
	}
	if opts.EntryPoint != "" && !isValidEntryPointSpec(opts.EntryPoint) {
		return fmt.Errorf("invalid --entry-point %q: expected format 'pkg.mod:callable'", opts.EntryPoint)
	}

	// Determine output path
	outputPath := resolveDefaultOutputPath(opts)

	// Build in-memory ZIP bundle
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)

	manifest := BundleManifest{
		Optimize:   opts.Optimize,
		EntryPoint: opts.EntryPoint,
	}

	if opts.Entry != "" {
		entryStat, err := os.Stat(opts.Entry)
		if err != nil {
			return fmt.Errorf("can't stat entry %s: %w", opts.Entry, err)
		}
		if entryStat.IsDir() {
			manifest.IsPackage = true
			manifest.Entry = "__main__.py"
			err := filepath.Walk(opts.Entry, func(p string, info os.FileInfo, err error) error {
				if err != nil || info.IsDir() {
					return err
				}
				rel, err := filepath.Rel(opts.Entry, p)
				if err != nil {
					return err
				}
				if isCachePath(rel) {
					return nil
				}
				data, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				w, err := zw.Create(filepath.ToSlash(rel))
				if err != nil {
					return err
				}
				_, err = w.Write(data)
				return err
			})
			if err != nil {
				return fmt.Errorf("failed to bundle entry directory %s: %w", opts.Entry, err)
			}
		} else {
			manifest.IsPackage = false
			entryBase := filepath.Base(opts.Entry)
			manifest.Entry = entryBase
			data, err := os.ReadFile(opts.Entry)
			if err != nil {
				return fmt.Errorf("failed to read entry script %s: %w", opts.Entry, err)
			}
			w, err := zw.Create(entryBase)
			if err != nil {
				return err
			}
			if _, err := w.Write(data); err != nil {
				return err
			}

			// Also bundle any sibling .py files in the entry's directory if imported
			entryDir := filepath.Dir(opts.Entry)
			if entryDir != "." && entryDir != "" {
				entries, _ := os.ReadDir(entryDir)
				for _, de := range entries {
					if de.IsDir() || de.Name() == entryBase || !strings.HasSuffix(de.Name(), ".py") {
						continue
					}
					siblingData, err := os.ReadFile(filepath.Join(entryDir, de.Name()))
					if err == nil {
						sw, err := zw.Create(de.Name())
						if err == nil {
							_, _ = sw.Write(siblingData)
						}
					}
				}
			}
		}
	}

	// Process additional includes
	for _, inc := range opts.Includes {
		incStat, err := os.Stat(inc)
		if err != nil {
			return fmt.Errorf("can't include %s: %w", inc, err)
		}
		if incStat.IsDir() {
			incBase := filepath.Base(inc)
			err := filepath.Walk(inc, func(p string, info os.FileInfo, err error) error {
				if err != nil || info.IsDir() {
					return err
				}
				rel, err := filepath.Rel(inc, p)
				if err != nil {
					return err
				}
				data, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				targetPath := filepath.ToSlash(filepath.Join(incBase, rel))
				w, err := zw.Create(targetPath)
				if err != nil {
					return err
				}
				_, err = w.Write(data)
				return err
			})
			if err != nil {
				return fmt.Errorf("failed to bundle include dir %s: %w", inc, err)
			}
		} else {
			data, err := os.ReadFile(inc)
			if err != nil {
				return fmt.Errorf("failed to read include file %s: %w", inc, err)
			}
			w, err := zw.Create(filepath.Base(inc))
			if err != nil {
				return err
			}
			if _, err := w.Write(data); err != nil {
				return err
			}
		}
	}

	// Collect console_scripts from bundled venv and wheels for --script resolution.
	consoleScripts := make(map[string]string)

	// Process --venv site-packages
	if opts.Venv != "" {
		siteZipBytes, scripts, err := packVenvSitePackages(opts.Venv, opts.AllowNative)
		if err != nil {
			return err
		}
		maps.Copy(consoleScripts, scripts)
		siteRel := "venv/site-packages.zip"
		sw, err := zw.Create(siteRel)
		if err != nil {
			return err
		}
		if _, err := sw.Write(siteZipBytes); err != nil {
			return err
		}
		manifest.SitePackages = siteRel
	}

	// Process wheels
	for _, whl := range opts.Wheels {
		whlData, err := os.ReadFile(whl)
		if err != nil {
			return fmt.Errorf("failed to read wheel %s: %w", whl, err)
		}
		for k, v := range extractConsoleScriptsFromZip(whlData) {
			if _, exists := consoleScripts[k]; !exists {
				consoleScripts[k] = v
			}
		}
		whlBase := filepath.Base(whl)
		whlRel := "wheels/" + whlBase
		w, err := zw.Create(whlRel)
		if err != nil {
			return err
		}
		if _, err := w.Write(whlData); err != nil {
			return err
		}
		manifest.Wheels = append(manifest.Wheels, whlRel)
	}

	// Resolve --script against discovered console_scripts entry points.
	if opts.Script != "" {
		spec, ok := consoleScripts[opts.Script]
		if !ok {
			var avail []string
			for k := range consoleScripts {
				avail = append(avail, k)
			}
			sort.Strings(avail)
			if len(avail) == 0 {
				return fmt.Errorf("console script %q not found (no console_scripts entry points found in bundled --venv/--wheel)", opts.Script)
			}
			return fmt.Errorf("console script %q not found; available scripts: %s", opts.Script, strings.Join(avail, ", "))
		}
		if !isValidEntryPointSpec(spec) {
			return fmt.Errorf("console script %q resolved to invalid entry point %q", opts.Script, spec)
		}
		manifest.EntryPoint = spec
		manifest.ScriptName = opts.Script
	}

	// Write manifest to zip
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	mw, err := zw.Create("__bundle_manifest__.json")
	if err != nil {
		return err
	}
	if _, err := mw.Write(manifestBytes); err != nil {
		return err
	}

	if err := zw.Close(); err != nil {
		return fmt.Errorf("failed to finalize zip archive: %w", err)
	}

	// Assemble standalone executable:
	// [Base Binary Bytes] + [Zip Bytes] + [8-byte BundleOffset LE] + [8-byte "FYTHBNDL"]
	out, err := os.OpenFile(outputPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return fmt.Errorf("failed to create output executable %s: %w", outputPath, err)
	}
	defer func() { _ = out.Close() }()

	if _, err := out.Write(baseBytes); err != nil {
		return fmt.Errorf("failed to write base binary: %w", err)
	}

	bundleOffset := uint64(len(baseBytes))
	zipBytes := zipBuf.Bytes()
	if _, err := out.Write(zipBytes); err != nil {
		return fmt.Errorf("failed to write bundle payload: %w", err)
	}

	footer := make([]byte, BundleFooterSize)
	binary.LittleEndian.PutUint64(footer[:8], bundleOffset)
	copy(footer[8:], BundleTrailerMagic)
	if _, err := out.Write(footer); err != nil {
		return fmt.Errorf("failed to write bundle trailer: %w", err)
	}

	_ = out.Sync()
	return nil
}

func isCachePath(rel string) bool {
	slash := filepath.ToSlash(rel)
	for part := range strings.SplitSeq(slash, "/") {
		if part == "__pycache__" {
			return true
		}
	}
	lower := strings.ToLower(slash)
	return strings.HasSuffix(lower, ".pyc") || strings.HasSuffix(lower, ".pyo") || strings.HasSuffix(lower, ".fyc")
}

func isNativeExtensionFile(rel string) bool {
	lower := strings.ToLower(filepath.Base(rel))
	if strings.HasSuffix(lower, ".so") || strings.HasSuffix(lower, ".pyd") || strings.HasSuffix(lower, ".dylib") {
		return true
	}
	return strings.Contains(lower, ".so.")
}

func isValidEntryPointSpec(spec string) bool {
	modPart, attrPart, ok := strings.Cut(spec, ":")
	if !ok || modPart == "" || attrPart == "" {
		return false
	}
	return isDottedIdent(modPart) && isDottedIdent(attrPart)
}

func isDottedIdent(s string) bool {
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

func resolveVenvSitePackagesDirs(venvPath string) ([]string, error) {
	info, err := os.Stat(venvPath)
	if err != nil {
		return nil, fmt.Errorf("can't stat --venv %q: %w", venvPath, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("--venv %q is not a directory", venvPath)
	}

	var dirs []string
	seen := make(map[string]bool)
	addDir := func(d string) {
		clean := filepath.Clean(d)
		if seen[clean] {
			return
		}
		if fi, err := os.Stat(clean); err == nil && fi.IsDir() {
			// Deduplicate symlinks such as lib64 -> lib on Linux.
			if real, err := filepath.EvalSymlinks(clean); err == nil {
				if seen[real] {
					return
				}
				seen[real] = true
			}
			seen[clean] = true
			dirs = append(dirs, clean)
		}
	}

	preferredPy := []string{"python3.15", "python3.14", "python3.13", "python3.12", "python3.11", "python3"}
	for _, libDir := range []string{"lib", "lib64"} {
		for _, pyVer := range preferredPy {
			addDir(filepath.Join(venvPath, libDir, pyVer, "site-packages"))
		}
		if matches, err := filepath.Glob(filepath.Join(venvPath, libDir, "python*", "site-packages")); err == nil {
			sort.Sort(sort.Reverse(sort.StringSlice(matches)))
			for _, m := range matches {
				addDir(m)
			}
		}
	}
	addDir(filepath.Join(venvPath, "Lib", "site-packages"))
	addDir(filepath.Join(venvPath, "site-packages"))

	// If no nested site-packages was found and venvPath itself is not a venv root
	// (no pyvenv.cfg), allow passing a site-packages directory directly.
	if len(dirs) == 0 {
		if _, statErr := os.Stat(filepath.Join(venvPath, "pyvenv.cfg")); os.IsNotExist(statErr) {
			return []string{filepath.Clean(venvPath)}, nil
		}
		return nil, fmt.Errorf("no site-packages directory found inside venv %q", venvPath)
	}
	return dirs, nil
}

func packVenvSitePackages(venvPath string, allowNative bool) ([]byte, map[string]string, error) {
	siteDirs, err := resolveVenvSitePackagesDirs(venvPath)
	if err != nil {
		return nil, nil, err
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	addedEntries := make(map[string]bool)
	var nativeFiles []string
	consoleScripts := make(map[string]string)

	for _, siteDir := range siteDirs {
		walkErr := filepath.Walk(siteDir, func(p string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				if info.Name() == "__pycache__" {
					return filepath.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(siteDir, p)
			if err != nil {
				return err
			}
			if isCachePath(rel) {
				return nil
			}
			slashRel := filepath.ToSlash(rel)
			if isNativeExtensionFile(slashRel) {
				nativeFiles = append(nativeFiles, slashRel)
				return nil
			}
			if addedEntries[slashRel] {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			// Extract [console_scripts] from *.dist-info/entry_points.txt.
			if strings.HasSuffix(slashRel, ".dist-info/entry_points.txt") {
				maps.Copy(consoleScripts, parseEntryPointsTxt(data))
			}
			w, err := zw.Create(slashRel)
			if err != nil {
				return err
			}
			if _, err := w.Write(data); err != nil {
				return err
			}
			addedEntries[slashRel] = true
			return nil
		})
		if walkErr != nil {
			return nil, nil, fmt.Errorf("failed to bundle venv site-packages %q: %w", siteDir, walkErr)
		}
	}

	if len(nativeFiles) > 0 {
		sort.Strings(nativeFiles)
		if !allowNative {
			return nil, nil, fmt.Errorf(
				"cannot bundle native C extensions in CGO_ENABLED=0 standalone binary (%d found): %s\n"+
					"Pass --allow-native to warn and skip native extensions (for packages with pure-Python fallbacks)",
				len(nativeFiles), strings.Join(nativeFiles, ", "),
			)
		}
		fmt.Fprintf(os.Stderr, "Warning: skipping %d native extension(s) in --venv: %s\n", len(nativeFiles), strings.Join(nativeFiles, ", "))
	}

	if err := zw.Close(); err != nil {
		return nil, nil, fmt.Errorf("failed to finalize bundled site-packages archive: %w", err)
	}
	return buf.Bytes(), consoleScripts, nil
}

func parseEntryPointsTxt(raw []byte) map[string]string {
	out := make(map[string]string)
	guiFallback := make(map[string]string)
	section := ""
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		if section != "console_scripts" && section != "gui_scripts" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		name := strings.TrimSpace(k)
		spec := strings.TrimSpace(v)
		// Strip optional extras suffix, e.g. "pkg.mod:main [extra]".
		if idx := strings.IndexByte(spec, '['); idx >= 0 {
			spec = strings.TrimSpace(spec[:idx])
		}
		if name == "" || spec == "" {
			continue
		}
		if section == "console_scripts" {
			out[name] = spec
		} else {
			guiFallback[name] = spec
		}
	}
	for k, v := range guiFallback {
		if _, exists := out[k]; !exists {
			out[k] = v
		}
	}
	return out
}

func extractConsoleScriptsFromZip(raw []byte) map[string]string {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil
	}
	out := make(map[string]string)
	for _, f := range zr.File {
		name := strings.TrimPrefix(filepath.ToSlash(f.Name), "/")
		if !strings.HasSuffix(name, ".dist-info/entry_points.txt") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			continue
		}
		maps.Copy(out, parseEntryPointsTxt(data))
	}
	return out
}
