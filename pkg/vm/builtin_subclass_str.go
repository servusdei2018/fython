package vm

import (
	"sync"

	"github.com/servusdei2018/fython/pkg/val"
)

var installBuiltinSubclassStrOnce sync.Once

// InstallBuiltinSubclassStrDispatch aligns builtin-subclass str() dispatch
// with CPython: int inherits object.__str__ (so a subclass __repr__ governs
// str()), while bytes has its own __str__ that ignores subclass __repr__.
func InstallBuiltinSubclassStrDispatch() {
	installBuiltinSubclassStrOnce.Do(func() {
		strName := val.InternString("__str__")
		val.IntType.Dict.Set(strName, val.NewBuiltinFuncVal("int.__str__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewStringVal("")
			}
			return val.NewStringVal(val.PyRepr(ctx, args[0]))
		}))
		val.BytesType.Dict.Set(strName, val.NewBuiltinFuncVal("bytes.__str__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				return val.NewStringVal("")
			}
			v := args[0]
			for v.IsInstance() {
				slots := v.AsInstance().Slots
				if len(slots) == 0 {
					break
				}
				v = slots[0]
			}
			return val.NewStringVal(val.NativeRepr(ctx, v))
		}))
	})
}

func init() {
	InstallBuiltinSubclassStrDispatch()
}
