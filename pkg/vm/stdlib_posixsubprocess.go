//go:build unix

package vm

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/servusdei2018/fython/pkg/val"
)

//go:noinline
func forkExecToStr(v val.Value) string {
	if v.IsBytes() {
		return string(v.AsBytes().Data)
	}
	if v.IsByteArray() {
		return string(v.AsByteArray().Data)
	}
	if v.IsAnyString() {
		return v.AsString()
	}
	return ""
}

//go:noinline
func forkExecPyFDs(items []val.Value) []int {
	out := make([]int, 0, len(items))
	for _, it := range items {
		if it.IsInt64() || it.IsBool() {
			out = append(out, int(it.AsInt64()))
		}
	}
	return out
}

//go:noinline
func forkExecFdsToKeep(args []val.Value) []int {
	if len(args) <= 3 {
		return nil
	}
	v := args[3]
	var items []val.Value
	switch {
	case v.IsTuple():
		items = v.AsTuple().Items
	case v.IsList():
		items = v.AsList().Items
	default:
		return nil
	}
	return forkExecPyFDs(items)
}

//go:noinline
func forkExecCloseFds(args []val.Value) bool {
	if len(args) <= 2 {
		return true
	}
	return args[2].IsTruthy()
}

//go:noinline
func wrapBorrowedForkFD(pyFD int, name string, temps *[]*os.File) (*os.File, error) {
	if f, ok := pyFileForFD(pyFD); ok && f != nil {
		return f, nil
	}
	if pyFD < 0 {
		return nil, syscall.EBADF
	}
	// Dup into a temporary descriptor owned by this call. The parent's
	// original number may be backed by a CVM-owned file outside fdMap, and a
	// borrowed os.NewFile wrapper would close that number from its finalizer
	// after fork, potentially clobbering a later reused descriptor.
	nfd, err := syscall.Dup(pyFD)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(nfd), name)
	*temps = append(*temps, f)
	return f, nil
}

//go:noinline
func resolveChildStdFile(pyFD int, stdFile *os.File, stdName string, temps *[]*os.File) (*os.File, error) {
	if pyFD < 0 {
		if pyFD == -3 {
			f, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
			if err == nil && f != nil {
				*temps = append(*temps, f)
				return f, nil
			}
			return stdFile, nil
		}
		return stdFile, nil
	}
	if f, ok := pyFileForFD(pyFD); ok && f != nil {
		return f, nil
	}
	return wrapBorrowedForkFD(pyFD, stdName, temps)
}

//go:noinline
func resolveChildKeepFile(pyFD int, temps *[]*os.File) (*os.File, error) {
	if pyFD < 0 {
		if pyFD == -3 {
			f, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
			if err == nil && f != nil {
				*temps = append(*temps, f)
				return f, nil
			}
		}
		return nil, nil
	}
	if f, ok := pyFileForFD(pyFD); ok && f != nil {
		return f, nil
	}
	return wrapBorrowedForkFD(pyFD, "passfd", temps)
}

func (e *Engine) createPosixSubprocessModule() val.Value {
	modVal := val.NewModuleVal("_posixsubprocess", "Subprocess execution support")
	mod := modVal.AsModule()

	mod.Dict.Set(val.InternString("fork_exec"), val.NewModuleFuncVal("fork_exec", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 14 {
			ctx.Raise(val.NewException(val.TypeErrorType, "fork_exec() takes at least 14 arguments"))
			return val.NoneVal()
		}

		// 0: args
		var argv []string
		if args[0].IsList() {
			for _, item := range args[0].AsList().Items {
				argv = append(argv, forkExecToStr(item))
			}
		} else if args[0].IsTuple() {
			for _, item := range args[0].AsTuple().Items {
				argv = append(argv, forkExecToStr(item))
			}
		}

		// 1: executable_list
		var executables []string
		if args[1].IsList() {
			for _, item := range args[1].AsList().Items {
				executables = append(executables, forkExecToStr(item))
			}
		} else if args[1].IsTuple() {
			for _, item := range args[1].AsTuple().Items {
				executables = append(executables, forkExecToStr(item))
			}
		}

		targetExe := ""
		for _, exe := range executables {
			if exe == "" {
				continue
			}
			if fi, err := os.Stat(exe); err == nil && !fi.IsDir() && (fi.Mode()&0111 != 0) {
				targetExe = exe
				break
			}
		}
		if targetExe == "" {
			if len(argv) > 0 {
				targetExe = argv[0]
			}
		}

		resolvedExe, err := exec.LookPath(targetExe)
		if err != nil {
			resolvedExe = targetExe
		}

		closeFds := forkExecCloseFds(args)
		fdsToKeep := forkExecFdsToKeep(args)

		// 4: cwd
		cwd := ""
		if len(args) > 4 && !args[4].IsNone() {
			cwd = forkExecToStr(args[4])
		}

		// 5: env_list
		var envList []string
		if len(args) > 5 && !args[5].IsNone() {
			if args[5].IsList() {
				for _, item := range args[5].AsList().Items {
					envList = append(envList, forkExecToStr(item))
				}
			} else if args[5].IsTuple() {
				for _, item := range args[5].AsTuple().Items {
					envList = append(envList, forkExecToStr(item))
				}
			}
		} else {
			envList = os.Environ()
		}

		// 6..13: file descriptors
		p2cread := int(args[6].AsInt64())
		c2pwrite := int(args[9].AsInt64())
		errwrite := int(args[11].AsInt64())

		errpipeRead := -1
		errpipeWrite := -1
		if len(args) > 12 {
			errpipeRead = int(args[12].AsInt64())
		}
		if len(args) > 13 {
			errpipeWrite = int(args[13].AsInt64())
		}

		startNewSession := len(args) > 15 && args[15].IsTruthy()

		var temps []*os.File
		// Build sparse Files so child FD numbers are preserved:
		// Files[k] becomes child FD k (nil entries are closed).
		maxFD := 2
		keepSet := make(map[int]bool)
		for _, fd := range fdsToKeep {
			if fd == errpipeRead || fd == errpipeWrite {
				continue
			}
			if fd < 0 {
				continue
			}
			if fd > maxFD {
				maxFD = fd
			}
			keepSet[fd] = true
		}
		if !closeFds {
			fdMutex.Lock()
			keys := make([]int, 0, len(fdMap))
			for k := range fdMap {
				keys = append(keys, k)
			}
			fdMutex.Unlock()
			for _, k := range keys {
				if k < 0 || k == errpipeRead || k == errpipeWrite {
					continue
				}
				if k > maxFD {
					maxFD = k
				}
				keepSet[k] = true
			}
		}
		closeTemps := func() {
			for _, tf := range temps {
				_ = tf.Close()
			}
		}
		files := make([]*os.File, maxFD+1)
		childStdin, err := resolveChildStdFile(p2cread, os.Stdin, "stdin", &temps)
		if err != nil {
			closeTemps()
			return raiseOSError(ctx, err, "")
		}
		files[0] = childStdin
		childStdout, err := resolveChildStdFile(c2pwrite, os.Stdout, "stdout", &temps)
		if err != nil {
			closeTemps()
			return raiseOSError(ctx, err, "")
		}
		files[1] = childStdout
		if errwrite == c2pwrite && c2pwrite >= 0 {
			files[2] = files[1]
		} else {
			childStderr, err := resolveChildStdFile(errwrite, os.Stderr, "stderr", &temps)
			if err != nil {
				closeTemps()
				return raiseOSError(ctx, err, "")
			}
			files[2] = childStderr
		}
		for fd := range keepSet {
			if fd <= 2 {
				continue
			}
			if fd < len(files) && files[fd] != nil {
				continue
			}
			keepFile, err := resolveChildKeepFile(fd, &temps)
			if err != nil {
				closeTemps()
				return raiseOSError(ctx, err, "")
			}
			files[fd] = keepFile
		}

		attr := &os.ProcAttr{
			Dir:   cwd,
			Env:   envList,
			Files: files,
			Sys:   &syscall.SysProcAttr{Setsid: startNewSession},
		}

		proc, startErr := os.StartProcess(resolvedExe, argv, attr)
		for _, tf := range temps {
			_ = tf.Close()
		}
		if startErr != nil {
			filename := targetExe
			if cwd != "" {
				if perr, ok := startErr.(*os.PathError); ok && perr.Op == "chdir" {
					filename = cwd
				} else if en := errnoOf(startErr); en == syscall.ENOENT && cwd != "" {
					// Heuristic: StartProcess reports chdir failures as ENOENT.
					filename = cwd
				}
			}
			return raiseOSError(ctx, startErr, filename)
		}
		// fython reaps children with raw waitpid, so the Go *os.Process handle
		// (a pidfd on Linux) is never waited on. Release it here instead of
		// leaving the descriptor to the finalizer. Release clears Pid on Unix,
		// so capture it first.
		pid := proc.Pid
		_ = proc.Release()

		return val.Int64Val(int64(pid))
	}))

	return modVal
}
