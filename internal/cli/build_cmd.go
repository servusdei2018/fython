package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/alecthomas/kong"
)

// BuildCLI defines the command-line grammar for `fython build`.
type BuildCLI struct {
	Entry       string   `arg:"" optional:"" placeholder:"<entry.py | package_dir>" help:"Entry point Python script or package directory."`
	Output      string   `short:"o" name:"output" placeholder:"<output_binary>" help:"Output standalone binary path."`
	Wheels      []string `name:"wheel" placeholder:"<path.whl>" help:"Wheel archives (.whl) to bundle."`
	Includes    []string `name:"include" placeholder:"<dir>" help:"Additional directories to bundle."`
	Venv        string   `name:"venv" placeholder:"<venv_dir>" help:"Virtualenv (or site-packages) directory to bundle."`
	EntryPoint  string   `name:"entry-point" placeholder:"<pkg.mod:func>" help:"Console entry point (module:callable) to invoke as main."`
	Script      string   `name:"script" placeholder:"<console_script>" help:"Console script name resolved from bundled *.dist-info/entry_points.txt."`
	AllowNative bool     `name:"allow-native" help:"Warn and skip native .so/.pyd/.dylib extensions inside --venv instead of failing."`
	Optimize    int      `short:"O" name:"optimize" type:"counter" help:"Optimization level (removes assert statements)."`
}

// RunBuild parses arguments and runs the build command.
func RunBuild(args []string) error {
	var b BuildCLI
	parser, err := kong.New(
		&b,
		kong.Name("fython build"),
		kong.Description("Compile a Python application and its wheel or venv dependencies into a standalone native binary."),
	)
	if err != nil {
		return err
	}
	_, err = parser.Parse(args)
	if err != nil {
		return err
	}

	opts := BuildOptions{
		Entry:       b.Entry,
		Output:      b.Output,
		Wheels:      b.Wheels,
		Includes:    b.Includes,
		Venv:        b.Venv,
		EntryPoint:  b.EntryPoint,
		Script:      b.Script,
		AllowNative: b.AllowNative,
		Optimize:    b.Optimize,
	}

	if err := BuildStandaloneBinary(opts); err != nil {
		return fmt.Errorf("build failed: %w", err)
	}

	outPath := resolveDefaultOutputPath(opts)
	fmt.Fprintf(os.Stderr, "Successfully built standalone binary %s\n", outPath)
	return nil
}

func resolveDefaultOutputPath(opts BuildOptions) string {
	if opts.Output != "" {
		return opts.Output
	}
	if opts.Script != "" {
		return opts.Script
	}
	if opts.EntryPoint != "" {
		modPart, _, _ := strings.Cut(opts.EntryPoint, ":")
		parts := strings.Split(modPart, ".")
		if last := parts[len(parts)-1]; last != "" {
			return last
		}
		return "app"
	}
	base := filepath.Base(opts.Entry)
	return strings.TrimSuffix(base, ".py")
}
