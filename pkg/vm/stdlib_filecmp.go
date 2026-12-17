package vm

import (
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/servusdei2018/fython/pkg/val"
)

var (
	filecmpMu    sync.Mutex
	filecmpCache = make(map[filecmpKey]bool)
)

type filecmpKey struct {
	p1, p2     string
	sig1, sig2 string
	shallow    bool
}

func filecmpSig(info os.FileInfo) string {
	mod := info.ModTime().UnixNano()
	return info.Mode().String() + ":" + itoaFilecmp(info.Size()) + ":" + itoaFilecmp(mod)
}

func itoaFilecmp(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [32]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func filecmpPath(args []val.Value, idx int, fn string) (string, bool) {
	if idx >= len(args) || !args[idx].IsAnyString() {
		return "", false
	}
	p := args[idx].AsString()
	if p == "" {
		return "", false
	}
	return p, true
}

func filecmpSameContent(p1, p2 string) (bool, error) {
	f1, err := os.Open(p1)
	if err != nil {
		return false, err
	}
	defer func() { _ = f1.Close() }()
	f2, err := os.Open(p2)
	if err != nil {
		return false, err
	}
	defer func() { _ = f2.Close() }()
	b1 := make([]byte, 64*1024)
	b2 := make([]byte, 64*1024)
	for {
		n1, e1 := f1.Read(b1)
		n2, e2 := f2.Read(b2)
		if n1 != n2 {
			return false, nil
		}
		for i := range n1 {
			if b1[i] != b2[i] {
				return false, nil
			}
		}
		if e1 != nil || e2 != nil {
			if e1 != nil && e1 != io.EOF {
				return false, e1
			}
			if e2 != nil && e2 != io.EOF {
				return false, e2
			}
			if n1 == 0 || e1 == io.EOF || e2 == io.EOF {
				return true, nil
			}
		}
	}
}

func filecmpCompare(p1, p2 string, shallow bool) (bool, error) {
	st1, err := os.Stat(p1)
	if err != nil {
		return false, err
	}
	st2, err := os.Stat(p2)
	if err != nil {
		return false, err
	}
	sig1, sig2 := filecmpSig(st1), filecmpSig(st2)
	key := filecmpKey{p1: p1, p2: p2, sig1: sig1, sig2: sig2, shallow: shallow}
	filecmpMu.Lock()
	cached, ok := filecmpCache[key]
	filecmpMu.Unlock()
	if ok {
		return cached, nil
	}
	var res bool
	switch {
	case shallow && (sig1 == sig2 || (os.SameFile(st1, st2) && st1.Mode() == st2.Mode())):
		res = true
	case st1.IsDir() && st2.IsDir():
		res = sig1 == sig2
	default:
		res, err = filecmpSameContent(p1, p2)
		if err != nil {
			return false, err
		}
	}
	filecmpMu.Lock()
	filecmpCache[key] = res
	filecmpMu.Unlock()
	return res, nil
}

func (e *Engine) createFilecmpModule() val.Value {
	modVal := val.NewModuleVal("filecmp", "Common filesystem operations for file comparison.")
	mod := modVal.AsModule()

	mod.Dict.Set(val.InternString("clear_cache"), val.NewBuiltinFuncVal("clear_cache", func(ctx *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		filecmpMu.Lock()
		filecmpCache = make(map[filecmpKey]bool)
		filecmpMu.Unlock()
		return val.NoneVal()
	}))

	mod.Dict.Set(val.InternString("cmp"), val.NewBuiltinFuncVal("cmp", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
		shallow := true
		numPos := len(args) - len(kwnames)
		if numPos > 3 {
			shallow = args[2].IsTruthy()
		}
		for i := range kwnames {
			if kwnames[i].IsAnyString() && kwnames[i].AsString() == "shallow" {
				shallow = args[numPos+i].IsTruthy()
			}
		}
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "cmp() missing required arguments"))
			return val.NoneVal()
		}
		p1, ok1 := filecmpPath(args, 0, "cmp")
		p2, ok2 := filecmpPath(args, 1, "cmp")
		if !ok1 || !ok2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "cmp() arguments must be path-like strings"))
			return val.NoneVal()
		}
		res, err := filecmpCompare(p1, p2, shallow)
		if err != nil {
			ctx.Raise(val.NewException(val.OSErrorType, err.Error()))
			return val.NoneVal()
		}
		return val.BoolVal(res)
	}))

	mod.Dict.Set(val.InternString("cmpfiles"), val.NewBuiltinFuncVal("cmpfiles", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
		shallow := true
		numPos := len(args) - len(kwnames)
		if numPos > 4 {
			shallow = args[3].IsTruthy()
		}
		for i := range kwnames {
			if kwnames[i].IsAnyString() && kwnames[i].AsString() == "shallow" {
				shallow = args[numPos+i].IsTruthy()
			}
		}
		if len(args) < 3 {
			ctx.Raise(val.NewException(val.TypeErrorType, "cmpfiles() missing required arguments"))
			return val.NoneVal()
		}
		p1, ok1 := filecmpPath(args, 0, "cmpfiles")
		p2, ok2 := filecmpPath(args, 1, "cmpfiles")
		if !ok1 || !ok2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "cmpfiles() arguments must be path-like strings"))
			return val.NoneVal()
		}
		common := val.ExtractIterableItems(ctx, args[2])
		if ctx.HasException() {
			return val.NoneVal()
		}
		match := make([]val.Value, 0)
		mismatch := make([]val.Value, 0)
		errors := make([]val.Value, 0)
		for _, nameVal := range common {
			if !nameVal.IsAnyString() {
				continue
			}
			name := nameVal.AsString()
			f1 := filepath.Join(p1, name)
			f2 := filepath.Join(p2, name)
			_, e1 := os.Stat(f1)
			_, e2 := os.Stat(f2)
			if e1 != nil || e2 != nil {
				errors = append(errors, val.NewStringVal(name))
				continue
			}
			same, err := filecmpCompare(f1, f2, shallow)
			switch {
			case err != nil:
				errors = append(errors, val.NewStringVal(name))
			case same:
				match = append(match, val.NewStringVal(name))
			default:
				mismatch = append(mismatch, val.NewStringVal(name))
			}
		}
		return val.NewTupleVal(val.NewListVal(match...), val.NewListVal(mismatch...), val.NewListVal(errors...))
	}))

	return modVal
}
