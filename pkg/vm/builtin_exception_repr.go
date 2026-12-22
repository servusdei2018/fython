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
	val.BaseExceptionType.Dict.Set(val.InternString("__reduce__"), val.NewBuiltinFuncVal("BaseException.__reduce__", exceptionReduceBuiltin))
	val.BaseExceptionType.InvalidateVersion()
}

func exceptionInternalAttr(name string) bool {
	switch name {
	case "args", "__traceback__", "__cause__", "__context__", "__suppress_context__", "__weakref__":
		return true
	}
	return false
}

func exceptionSlotNames(tp *val.PyType) map[string]bool {
	out := map[string]bool{}
	if tp == nil {
		return out
	}
	for _, b := range tp.MRO {
		if b == nil || b.Dict == nil {
			continue
		}
		sv, ok := b.Dict.Get(val.InternString("__slots__"))
		if !ok {
			continue
		}
		switch {
		case sv.IsAnyString():
			out[sv.AsString()] = true
		case sv.IsTuple():
			for _, it := range sv.AsTuple().Items {
				if it.IsAnyString() {
					out[it.AsString()] = true
				}
			}
		case sv.IsList():
			for _, it := range sv.AsList().Items {
				if it.IsAnyString() {
					out[it.AsString()] = true
				}
			}
		case sv.IsSet():
			for _, it := range sv.AsSet().Items() {
				if it.IsAnyString() {
					out[it.AsString()] = true
				}
			}
		}
	}
	return out
}

func exceptionDictState(self val.Value) val.Value {
	if !self.IsInstance() {
		return val.NoneVal()
	}
	inst := self.AsInstance()
	if inst.Shape == nil {
		return val.NoneVal()
	}
	slots := exceptionSlotNames(self.Type())
	d := val.NewDictVal(4).AsDict()
	for _, a := range inst.Shape.Attrs {
		if !a.Name.IsAnyString() {
			continue
		}
		n := a.Name.AsString()
		if exceptionInternalAttr(n) || slots[n] {
			continue
		}
		if v, ok := inst.GetSlot(a.Index); ok && !v.IsUnbound() {
			d.Set(a.Name, v)
		}
	}
	if d.Len() == 0 {
		return val.NoneVal()
	}
	return val.DictVal(d)
}

func exceptionReduceBuiltin(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
	if len(args) < 1 || args[0].Type() == nil {
		return val.NoneVal()
	}
	self := args[0]
	argsVal := val.NewTupleVal()
	if self.IsInstance() {
		if av, ok := val.ExceptionArgs(self.AsInstance()); ok && av.IsTuple() {
			argsVal = av
		}
	}
	state := exceptionDictState(self)
	if !state.IsNone() {
		return val.NewTupleVal(val.TypeVal(self.Type()), argsVal, state)
	}
	return val.NewTupleVal(val.TypeVal(self.Type()), argsVal)
}

func init() {
	InstallExceptionRepr()
}
