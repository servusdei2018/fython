package vm

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/servusdei2018/fython/pkg/val"
)

type venvConfig struct {
	SystemSitePackages bool
	Clear              bool
	Symlinks           bool
	Upgrade            bool
	WithPip            bool
	Prompt             string
	UpgradeDeps        bool
}

var (
	venvTypesOnce  sync.Once
	EnvBuilderType *val.PyType
)

func initVenvTypes() {
	venvTypesOnce.Do(func() {
		EnvBuilderType = val.MustNewType("EnvBuilder", []*val.PyType{val.ObjectType}, nil)
		EnvBuilderType.Dict.Set(val.InternString("__module__"), val.InternString("venv"))
		EnvBuilderType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 || !args[0].IsInstance() {
				ctx.Raise(val.NewException(val.TypeErrorType, "EnvBuilder.__init__() requires self"))
				return val.NoneVal()
			}
			self := args[0].AsInstance()
			cfg := parseVenvKwargs(ctx, args[1:], kwnames, false)
			if ctx.HasException() {
				return val.NoneVal()
			}
			self.SetAttr(val.InternString("system_site_packages"), val.BoolVal(cfg.SystemSitePackages))
			self.SetAttr(val.InternString("clear"), val.BoolVal(cfg.Clear))
			self.SetAttr(val.InternString("symlinks"), val.BoolVal(cfg.Symlinks))
			self.SetAttr(val.InternString("upgrade"), val.BoolVal(cfg.Upgrade))
			self.SetAttr(val.InternString("with_pip"), val.BoolVal(cfg.WithPip))
			if cfg.Prompt != "" {
				self.SetAttr(val.InternString("prompt"), val.NewStringVal(cfg.Prompt))
			} else {
				self.SetAttr(val.InternString("prompt"), val.NoneVal())
			}
			self.SetAttr(val.InternString("upgrade_deps"), val.BoolVal(cfg.UpgradeDeps))
			return val.NoneVal()
		}))
		EnvBuilderType.Dict.Set(val.InternString("create"), val.NewBuiltinFuncVal("create", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 || !args[0].IsInstance() {
				ctx.Raise(val.NewException(val.TypeErrorType, "EnvBuilder.create() requires env_dir"))
				return val.NoneVal()
			}
			self := args[0].AsInstance()
			envDir := pathArg(ctx, args[1])
			if ctx.HasException() {
				return val.NoneVal()
			}
			cfg := venvConfigFromBuilder(self)
			vmInstance := ctx.VM.(*VM)
			if err := createVenv(vmInstance, envDir, cfg, nil); err != nil {
				ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
				return val.NoneVal()
			}
			return val.NoneVal()
		}))
		EnvBuilderType.InvalidateVersion()
	})
}

func venvConfigFromBuilder(inst *val.PyInstance) venvConfig {
	getBool := func(name string) bool {
		if v, ok := inst.GetAttr(val.InternString(name)); ok {
			return v.IsTruthy()
		}
		return false
	}
	var prompt string
	if v, ok := inst.GetAttr(val.InternString("prompt")); ok && v.IsAnyString() {
		prompt = v.AsString()
	}
	return venvConfig{
		SystemSitePackages: getBool("system_site_packages"),
		Clear:              getBool("clear"),
		Symlinks:           getBool("symlinks"),
		Upgrade:            getBool("upgrade"),
		WithPip:            getBool("with_pip"),
		Prompt:             prompt,
		UpgradeDeps:        getBool("upgrade_deps"),
	}
}

func parseVenvKwargs(ctx *val.ExecContext, args []val.Value, kwnames []val.Value, forCreate bool) venvConfig {
	cfg := venvConfig{}
	posCount := max(len(args)-len(kwnames), 0)
	posNames := []string{"system_site_packages", "clear", "symlinks", "upgrade", "with_pip", "prompt", "upgrade_deps"}
	if forCreate {
		posNames = []string{"system_site_packages", "clear", "symlinks", "with_pip", "prompt", "upgrade_deps"}
	}
	apply := func(name string, v val.Value) {
		switch name {
		case "system_site_packages":
			cfg.SystemSitePackages = v.IsTruthy()
		case "clear":
			cfg.Clear = v.IsTruthy()
		case "symlinks":
			cfg.Symlinks = v.IsTruthy()
		case "upgrade":
			cfg.Upgrade = v.IsTruthy()
		case "with_pip":
			cfg.WithPip = v.IsTruthy()
		case "prompt":
			if !v.IsNone() {
				if v.IsAnyString() {
					cfg.Prompt = v.AsString()
				} else {
					cfg.Prompt = val.PyStr(ctx, v)
				}
			}
		case "upgrade_deps":
			cfg.UpgradeDeps = v.IsTruthy()
		default:
			ctx.Raise(val.NewException(val.TypeErrorType, fmt.Sprintf("unexpected keyword argument %q", name)))
		}
	}
	for i := 0; i < posCount && i < len(posNames); i++ {
		apply(posNames[i], args[i])
	}
	for i, kw := range kwnames {
		apply(kw.AsString(), args[posCount+i])
		if ctx.HasException() {
			return cfg
		}
	}
	return cfg
}

func (e *Engine) createVenvModule() val.Value {
	initVenvTypes()
	modVal := val.NewModuleVal("venv", "Creation of virtual environments.")
	mod := modVal.AsModule()

	mod.Dict.Set(val.InternString("EnvBuilder"), val.TypeVal(EnvBuilderType))

	mod.Dict.Set(val.InternString("create"), val.NewBuiltinFuncVal("create", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		posCount := len(args) - len(kwnames)
		if posCount < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "create() missing required positional argument: 'env_dir'"))
			return val.NoneVal()
		}
		envDir := pathArg(ctx, args[0])
		if ctx.HasException() {
			return val.NoneVal()
		}
		cfg := parseVenvKwargs(ctx, args[1:], kwnames, true)
		if ctx.HasException() {
			return val.NoneVal()
		}
		vmInstance := ctx.VM.(*VM)
		if err := createVenv(vmInstance, envDir, cfg, nil); err != nil {
			ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
			return val.NoneVal()
		}
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("main"), val.NewBuiltinFuncVal("main", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		vmInstance := ctx.VM.(*VM)
		var cliArgs []string
		if len(args) > 0 && !args[0].IsNone() {
			seq := args[0]
			switch {
			case seq.IsList():
				for _, it := range seq.AsList().Items {
					cliArgs = append(cliArgs, val.PyStr(ctx, it))
				}
			case seq.IsTuple():
				for _, it := range seq.AsTuple().Items {
					cliArgs = append(cliArgs, val.PyStr(ctx, it))
				}
			default:
				ctx.Raise(val.NewException(val.TypeErrorType, "args must be a sequence of strings or None"))
				return val.NoneVal()
			}
		} else if sysVal, ok := vmInstance.modules.Get(nameSys); ok && sysVal.IsModule() {
			if argvVal, ok := sysVal.AsModule().Dict.Get(val.InternString("argv")); ok && argvVal.IsList() {
				items := argvVal.AsList().Items
				for i := 1; i < len(items); i++ {
					cliArgs = append(cliArgs, val.PyStr(ctx, items[i]))
				}
			}
		}
		code := runVenvCLI(vmInstance, cliArgs)
		return val.Int64Val(int64(code))
	}))

	return modVal
}

const venvUsage = `usage: fython -m venv [-h] [--system-site-packages] [--symlinks | --copies]
                      [--clear] [--upgrade] [--without-pip] [--prompt PROMPT]
                      [--upgrade-deps]
                      ENV_DIR [ENV_DIR ...]

Creates virtual Python environments in one or more target directories.

positional arguments:
  ENV_DIR               A directory to create the environment in.

options:
  -h, --help            show this help message and exit
  --system-site-packages
                        Give the virtual environment access to the system
                        site-packages dir.
  --symlinks            Try to use symlinks rather than copies, when symlinks
                        are not the default for the platform.
  --copies              Try to use copies rather than symlinks, even when
                        symlinks are the default for the platform.
  --clear               Delete the contents of the environment directory if it
                        already exists, before environment creation.
  --upgrade             Upgrade the environment directory to use this version
                        of Python, assuming Python has been upgraded in-place.
  --without-pip         Skips installing or upgrading pip in the virtual
                        environment.
  --prompt PROMPT       Provides an alternative prompt prefix for this
                        environment.
  --upgrade-deps        Upgrade core dependencies to the latest version in PyPI.
`

func runVenvCLI(vm *VM, args []string) int {
	cfg := venvConfig{
		Symlinks: runtime.GOOS != "windows",
		WithPip:  true,
	}
	var setSymlinks, setCopies bool
	var dirs []string
	endOfFlags := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOfFlags && arg == "--" {
			endOfFlags = true
			continue
		}
		if !endOfFlags && strings.HasPrefix(arg, "-") && arg != "-" {
			switch {
			case arg == "-h" || arg == "--help":
				_, _ = fmt.Fprint(os.Stdout, venvUsage)
				return 0
			case arg == "--system-site-packages":
				cfg.SystemSitePackages = true
			case arg == "--symlinks":
				setSymlinks = true
				cfg.Symlinks = true
			case arg == "--copies":
				setCopies = true
				cfg.Symlinks = false
			case arg == "--clear":
				cfg.Clear = true
			case arg == "--upgrade":
				cfg.Upgrade = true
			case arg == "--without-pip":
				cfg.WithPip = false
			case arg == "--upgrade-deps":
				cfg.UpgradeDeps = true
			case arg == "--prompt":
				if i+1 >= len(args) {
					fmt.Fprintln(os.Stderr, "venv: error: argument --prompt: expected one argument")
					return 2
				}
				i++
				cfg.Prompt = args[i]
			case strings.HasPrefix(arg, "--prompt="):
				cfg.Prompt = strings.TrimPrefix(arg, "--prompt=")
			default:
				fmt.Fprintf(os.Stderr, "venv: error: unrecognized arguments: %s\n", arg)
				return 2
			}
			continue
		}
		dirs = append(dirs, arg)
	}

	if setSymlinks && setCopies {
		fmt.Fprintln(os.Stderr, "venv: error: argument --copies: not allowed with argument --symlinks")
		return 2
	}
	if cfg.Clear && cfg.Upgrade {
		fmt.Fprintln(os.Stderr, "venv: error: you cannot supply --upgrade and --clear together.")
		return 2
	}
	if len(dirs) == 0 {
		fmt.Fprintln(os.Stderr, "venv: error: the following arguments are required: ENV_DIR")
		return 2
	}

	for _, d := range dirs {
		if err := createVenv(vm, d, cfg, args); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
	}
	return 0
}

func createVenv(vm *VM, envDir string, cfg venvConfig, cliArgs []string) error {
	if strings.TrimSpace(envDir) == "" {
		return errors.New("empty environment directory")
	}
	absEnvDir, err := filepath.Abs(filepath.Clean(envDir))
	if err != nil {
		return fmt.Errorf("cannot resolve %q: %w", envDir, err)
	}

	// Guard against creating a venv over a regular file.
	if info, statErr := os.Stat(absEnvDir); statErr == nil && !info.IsDir() {
		return fmt.Errorf("unable to create directory %q: file exists", absEnvDir)
	}

	if cfg.Clear {
		if err := clearDirectoryContents(absEnvDir); err != nil {
			return fmt.Errorf("failed to clear %q: %w", absEnvDir, err)
		}
	}

	binDirName := "bin"
	siteRel := filepath.Join("lib", "python3.15", "site-packages")
	incRel := filepath.Join("include", "python3.15")
	exeNames := []string{"python", "python3", "python3.15", "fython"}
	if runtime.GOOS == "windows" {
		binDirName = "Scripts"
		siteRel = filepath.Join("Lib", "site-packages")
		incRel = "Include"
		exeNames = []string{"python.exe", "python3.exe", "python3.15.exe", "fython.exe"}
	}

	binDir := filepath.Join(absEnvDir, binDirName)
	siteDir := filepath.Join(absEnvDir, siteRel)
	incDir := filepath.Join(absEnvDir, incRel)

	for _, dir := range []string{absEnvDir, binDir, siteDir, incDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("failed to create directory %q: %w", dir, err)
		}
	}

	// Resolve invoked executable (symlink-preserving) and base executable (resolved target).
	eff := vm.engine.runtimeConfig.Effective()
	invokedExe := eff.Executable
	baseExe := baseExecutableFor(invokedExe)
	homeDir := filepath.Dir(baseExe)

	// Resolve prompt display name.
	resolvedPrompt := cfg.Prompt
	if resolvedPrompt == "." {
		if cwd, err := os.Getwd(); err == nil {
			resolvedPrompt = filepath.Base(cwd)
		}
	}
	activatePrompt := resolvedPrompt
	if activatePrompt == "" {
		activatePrompt = filepath.Base(absEnvDir)
	}

	// Build command line recorded in pyvenv.cfg.
	cmdParts := []string{invokedExe, "-m", "venv"}
	if len(cliArgs) > 0 {
		cmdParts = append(cmdParts, cliArgs...)
	} else {
		cmdParts = append(cmdParts, absEnvDir)
	}
	var cfgBuf strings.Builder
	fmt.Fprintf(&cfgBuf, "home = %s\n", homeDir)
	if cfg.SystemSitePackages {
		cfgBuf.WriteString("include-system-site-packages = true\n")
	} else {
		cfgBuf.WriteString("include-system-site-packages = false\n")
	}
	cfgBuf.WriteString("version = 3.15.0\n")
	fmt.Fprintf(&cfgBuf, "executable = %s\n", baseExe)
	fmt.Fprintf(&cfgBuf, "command = %s\n", strings.Join(cmdParts, " "))
	if resolvedPrompt != "" {
		fmt.Fprintf(&cfgBuf, "prompt = %s\n", resolvedPrompt)
	}

	pyvenvCfgPath := filepath.Join(absEnvDir, "pyvenv.cfg")
	if err := os.WriteFile(pyvenvCfgPath, []byte(cfgBuf.String()), 0o644); err != nil {
		return fmt.Errorf("failed to write %q: %w", pyvenvCfgPath, err)
	}

	// Populate bin/python, python3, python3.15, fython.
	for _, name := range exeNames {
		dst := filepath.Join(binDir, name)
		_ = os.Remove(dst)
		if cfg.Symlinks {
			if err := os.Symlink(baseExe, dst); err != nil {
				return fmt.Errorf("failed to symlink %q -> %q: %w", dst, baseExe, err)
			}
		} else {
			if err := copyExecutableFile(baseExe, dst); err != nil {
				return fmt.Errorf("failed to copy %q to %q: %w", baseExe, dst, err)
			}
		}
	}

	// Write activation scripts.
	if err := writeActivateScripts(binDir, absEnvDir, activatePrompt); err != nil {
		return err
	}

	// Pip handling when --without-pip was not passed.
	if cfg.WithPip && !cfg.Upgrade {
		if !tryBootstrapEnsurepip(vm, absEnvDir) {
			venvPython := filepath.Join(binDir, exeNames[0])
			fmt.Fprintf(os.Stderr,
				"Note: pip is not bundled with standalone fython; created virtual environment without pip.\n"+
					"Pass --without-pip to silence this message, or install packages with:\n"+
					"  uv pip install --python %s <package>\n",
				venvPython,
			)
		}
	}

	return nil
}

func tryBootstrapEnsurepip(vm *VM, envDir string) bool {
	if vm == nil {
		return false
	}
	modVal, err := vm.ImportModule("ensurepip", 0, true, nil)
	if err != nil || !modVal.IsModule() {
		vm.unhandledException = val.NoneVal()
		vm.execCtx.ClearException()
		return false
	}
	fn, ok := modVal.AsModule().Dict.Get(val.InternString("_bootstrap"))
	if !ok {
		return false
	}
	_ = vm.execCtx.Call(fn, []val.Value{val.NewStringVal(envDir)}, []val.Value{val.InternString("root")})
	if vm.execCtx.HasException() || !vm.unhandledException.IsNone() {
		vm.unhandledException = val.NoneVal()
		vm.execCtx.ClearException()
		return false
	}
	return true
}

func clearDirectoryContents(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func copyExecutableFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func writeActivateScripts(binDir, envDir, prompt string) error {
	qDir := shellSingleQuote(envDir)
	qPrompt := shellSingleQuote(prompt)

	posixScript := fmt.Sprintf(`# This file must be used with "source bin/activate" *from bash*
# You cannot run it directly

deactivate () {
    if [ -n "${_OLD_VIRTUAL_PATH:-}" ] ; then
        PATH="${_OLD_VIRTUAL_PATH:-}"
        export PATH
        unset _OLD_VIRTUAL_PATH
    fi
    if [ -n "${_OLD_VIRTUAL_PYTHONHOME:-}" ] ; then
        PYTHONHOME="${_OLD_VIRTUAL_PYTHONHOME:-}"
        export PYTHONHOME
        unset _OLD_VIRTUAL_PYTHONHOME
    fi
    hash -r 2> /dev/null
    if [ -n "${_OLD_VIRTUAL_PS1:-}" ] ; then
        PS1="${_OLD_VIRTUAL_PS1:-}"
        export PS1
        unset _OLD_VIRTUAL_PS1
    fi
    unset VIRTUAL_ENV
    unset VIRTUAL_ENV_PROMPT
    if [ ! "${1:-}" = "nondestructive" ] ; then
        unset -f deactivate
    fi
}

deactivate nondestructive

VIRTUAL_ENV=%s
export VIRTUAL_ENV

_OLD_VIRTUAL_PATH="$PATH"
PATH="$VIRTUAL_ENV/bin:$PATH"
export PATH

if [ -n "${PYTHONHOME:-}" ] ; then
    _OLD_VIRTUAL_PYTHONHOME="${PYTHONHOME:-}"
    unset PYTHONHOME
fi

if [ -z "${VIRTUAL_ENV_DISABLE_PROMPT:-}" ] ; then
    _OLD_VIRTUAL_PS1="${PS1:-}"
    PS1="(%s) ${PS1:-}"
    export PS1
    VIRTUAL_ENV_PROMPT=%s
    export VIRTUAL_ENV_PROMPT
fi

hash -r 2> /dev/null
`, qDir, prompt, qPrompt)

	cshScript := fmt.Sprintf(`# This file must be used with "source bin/activate.csh" *from csh*.
alias deactivate 'test $?_OLD_VIRTUAL_PATH != 0 && setenv PATH "$_OLD_VIRTUAL_PATH" && unset _OLD_VIRTUAL_PATH; rehash; test $?_OLD_VIRTUAL_PROMPT != 0 && set prompt="$_OLD_VIRTUAL_PROMPT" && unset _OLD_VIRTUAL_PROMPT; unsetenv VIRTUAL_ENV; unsetenv VIRTUAL_ENV_PROMPT; test "\!:*" != "nondestructive" && unalias deactivate'

deactivate nondestructive

setenv VIRTUAL_ENV %s
set _OLD_VIRTUAL_PATH="$PATH"
setenv PATH "$VIRTUAL_ENV/bin:$PATH"
if (! $?VIRTUAL_ENV_DISABLE_PROMPT) then
    set _OLD_VIRTUAL_PROMPT="$prompt"
    set prompt = "(%s) $prompt"
    setenv VIRTUAL_ENV_PROMPT %s
endif
rehash
`, qDir, prompt, qPrompt)

	fishScript := fmt.Sprintf(`# This file must be used with "source bin/activate.fish" *from fish*.
function deactivate -d "Exit virtual environment and return to normal shell environment"
    if set -q _OLD_VIRTUAL_PATH
        set -gx PATH $_OLD_VIRTUAL_PATH
        set -e _OLD_VIRTUAL_PATH
    end
    if set -q _OLD_VIRTUAL_PYTHONHOME
        set -gx PYTHONHOME $_OLD_VIRTUAL_PYTHONHOME
        set -e _OLD_VIRTUAL_PYTHONHOME
    end
    set -e VIRTUAL_ENV
    set -e VIRTUAL_ENV_PROMPT
    if test "$argv[1]" != "nondestructive"
        functions -e deactivate
    end
end

deactivate nondestructive

set -gx VIRTUAL_ENV %s
set -gx _OLD_VIRTUAL_PATH $PATH
set -gx PATH "$VIRTUAL_ENV/bin" $PATH
if set -q PYTHONHOME
    set -gx _OLD_VIRTUAL_PYTHONHOME $PYTHONHOME
    set -e PYTHONHOME
end
if test -z "$VIRTUAL_ENV_DISABLE_PROMPT"
    set -gx VIRTUAL_ENV_PROMPT %s
end
`, qDir, qPrompt)

	scripts := map[string]string{
		"activate":      posixScript,
		"activate.csh":  cshScript,
		"activate.fish": fishScript,
	}
	for name, content := range scripts {
		p := filepath.Join(binDir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return fmt.Errorf("failed to write %q: %w", p, err)
		}
	}
	return nil
}
