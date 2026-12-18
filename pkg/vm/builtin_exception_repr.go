package vm

import (
	"strings"

	"github.com/servusdei2018/fython/pkg/val"
)

// InstallExceptionRepr installs BaseException.__repr__ on the Go-hosted
// shadow types so proxy-wrapped exception instances (e.g. socket.gaierror)
// format like CPython instead of falling back to object.__repr__.
func InstallExceptionRepr() {
	reprName := val.InternString("__repr__")
	val.BaseExceptionType.Dict.Set(reprName, val.NewBuiltinFuncVal("BaseException.__repr__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			return val.NewStringVal("BaseException()")
		}
		self := args[0]
		name := "BaseException"
		if self.Type() != nil && self.Type().Name != "" {
			name = self.Type().Name
		}
		var items []string
		if self.IsInstance() {
			if av, ok := val.ExceptionArgs(self.AsInstance()); ok && av.IsTuple() {
				for _, it := range av.AsTuple().Items {
					items = append(items, val.PyRepr(ctx, it))
				}
			}
		}
		var sb strings.Builder
		sb.WriteString(name)
		sb.WriteByte('(')
		sb.WriteString(strings.Join(items, ", "))
		sb.WriteByte(')')
		return val.NewStringVal(sb.String())
	}))

	setstateName := val.InternString("__setstate__")
	val.BaseExceptionType.Dict.Set(setstateName, val.NewBuiltinFuncVal("BaseException.__setstate__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			val.RaiseTypeError(ctx, "__setstate__() takes exactly one argument")
			return val.NoneVal()
		}
		self := args[0]
		state := args[1]
		if !self.IsInstance() || !state.IsDict() {
			return val.NoneVal()
		}
		inst := self.AsInstance()
		for _, entry := range state.AsDict().ActiveEntries() {
			if entry.Key.IsUnbound() || entry.Key.IsNone() {
				continue
			}
			inst.SetAttr(entry.Key, entry.Value)
		}
		return val.NoneVal()
	}))
	val.BaseExceptionType.InvalidateVersion()
}

func init() {
	InstallExceptionRepr()
}
