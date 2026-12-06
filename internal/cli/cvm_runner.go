//go:build cvm && cgo

package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/cvm"
	"github.com/servusdei2018/fython/pkg/vm"
)

func runWithCVM(inv Invocation, eff vm.RuntimeConfig) (bool, error) {
	if inv.Interactive || inv.Mode == ModeREPL {
		return false, nil
	}

	prevOpt := compiler.DefaultOptimizeLevel()
	compiler.SetDefaultOptimizeLevel(eff.Optimize)
	defer compiler.SetDefaultOptimizeLevel(prevOpt)

	v := cvm.NewVMWithConfig(eff)
	defer v.Close()

	switch inv.Mode {
	case ModeCommand:
		if inv.Command == "" {
			return true, nil
		}
		co, err := compiler.CompileSourceModeWithOptimize([]byte(inv.Command), "<string>", compiler.ModeExec, eff.Optimize)
		if err != nil {
			return true, err
		}
		_ = v.SetGlobal("__name__", "__main__")
		h, err := v.Exec(co)
		if h != nil {
			h.Release()
		}
		return true, err

	case ModeStdin:
		src, err := io.ReadAll(os.Stdin)
		if err != nil {
			return true, err
		}
		if len(src) == 0 {
			return true, nil
		}
		co, err := compiler.CompileSourceModeWithOptimize(src, "<stdin>", compiler.ModeExec, eff.Optimize)
		if err != nil {
			return true, err
		}
		_ = v.SetGlobal("__name__", "__main__")
		_ = v.SetGlobal("__file__", "<stdin>")
		h, err := v.Exec(co)
		if h != nil {
			h.Release()
		}
		return true, err

	case ModeModule:
		if inv.Module == "" {
			return true, nil
		}
		if !eff.Isolated {
			if cwd, err := os.Getwd(); err == nil {
				v.PrependSysPath(cwd)
			}
		}
		stmt := fmt.Sprintf("import runpy\nrunpy._run_module_as_main(%q, True)\n", inv.Module)
		co, err := compiler.CompileSourceModeWithOptimize([]byte(stmt), "<runpy>", compiler.ModeExec, eff.Optimize)
		if err != nil {
			return true, err
		}
		h, err := v.Exec(co)
		if h != nil {
			h.Release()
		}
		return true, err

	case ModeScript:
		if inv.Script == "" {
			return true, nil
		}
		info, err := os.Stat(inv.Script)
		if err != nil {
			return true, fmt.Errorf("fython: can't open file %q: %v", inv.Script, err)
		}
		if info.IsDir() || isZipArchiveFile(inv.Script) {
			v.PrependSysPath(inv.Script)
			stmt := "import runpy\nrunpy._run_module_as_main('__main__', False)\n"
			co, err := compiler.CompileSourceModeWithOptimize([]byte(stmt), "<runpy>", compiler.ModeExec, eff.Optimize)
			if err != nil {
				return true, err
			}
			h, err := v.Exec(co)
			if h != nil {
				h.Release()
			}
			return true, err
		}

		scriptDir := filepath.Dir(inv.Script)
		if absDir, err := filepath.Abs(scriptDir); err == nil {
			scriptDir = absDir
		}
		if !eff.Isolated {
			v.PrependSysPath(scriptDir)
		}

		var co *vm.CodeObject
		dir := filepath.Dir(inv.Script)
		base := filepath.Base(inv.Script)
		fycName := strings.TrimSuffix(base, ".py") + ".fyc"
		fycPath := filepath.Join(dir, "__pycache__", fycName)
		if fycCO, fycHdr, err := vm.LoadFyc(fycPath); err == nil {
			if vm.ValidateFyc(fycHdr, uint64(info.Size()), info.ModTime().UnixNano(), [32]byte{}) {
				co = fycCO
			}
		}
		if co == nil {
			src, err := os.ReadFile(inv.Script)
			if err != nil {
				return true, fmt.Errorf("fython: can't open file %q: %v", inv.Script, err)
			}
			co, err = compiler.CompileSourceModeWithOptimize(src, inv.Script, compiler.ModeExec, eff.Optimize)
			if err != nil {
				return true, err
			}
			if !eff.DontWriteBytecode {
				srcHash := vm.ComputeSourceHash(src)
				_ = vm.SaveFyc(fycPath, co, uint64(info.Size()), info.ModTime().UnixNano(), srcHash)
			}
		}

		_ = v.SetGlobal("__name__", "__main__")
		_ = v.SetGlobal("__file__", inv.Script)
		h, err := v.Exec(co)
		if h != nil {
			h.Release()
		}
		return true, err
	}

	return false, nil
}
