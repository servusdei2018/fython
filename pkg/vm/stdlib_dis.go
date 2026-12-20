package vm

import "github.com/servusdei2018/fython/pkg/val"

// createDisModule provides a minimal dis module exposing opmap/opname/get_instructions
// so packages such as hypothesis.internal.lambda_sources can import dis cleanly.
func (e *Engine) createDisModule() val.Value {
	modVal := val.NewModuleVal("dis", "Minimal disassembler metadata.")
	mod := modVal.AsModule()

	opmap := val.NewDictVal(16).AsDict()
	opmap.Set(val.InternString("CACHE"), val.Int64Val(0))
	opmap.Set(val.InternString("NOP"), val.Int64Val(30))
	opmap.Set(val.InternString("LOAD_FAST"), val.Int64Val(85))
	opmap.Set(val.InternString("LOAD_FAST_BORROW"), val.Int64Val(86))
	opmap.Set(val.InternString("LOAD_FAST_LOAD_FAST"), val.Int64Val(89))
	opmap.Set(val.InternString("LOAD_FAST_BORROW_LOAD_FAST_BORROW"), val.Int64Val(87))
	opmap.Set(val.InternString("LOAD_CONST"), val.Int64Val(83))
	opmap.Set(val.InternString("RETURN_VALUE"), val.Int64Val(36))
	mod.Dict.Set(val.InternString("opmap"), val.DictVal(opmap))

	opname := make([]val.Value, 256)
	for i := range opname {
		opname[i] = val.NewStringVal("")
	}
	for _, it := range opmap.Items() {
		idx := int(it.Value.AsInt64())
		if idx >= 0 && idx < len(opname) {
			opname[idx] = it.Key
		}
	}
	mod.Dict.Set(val.InternString("opname"), val.NewListVal(opname...))

	mod.Dict.Set(val.InternString("get_instructions"), val.NewBuiltinFuncVal("get_instructions", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewListVal()
	}))
	return modVal
}
