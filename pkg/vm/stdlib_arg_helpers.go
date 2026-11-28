package vm

import "github.com/servusdei2018/fython/pkg/val"

// pyInt extracts a Python integer argument.
func pyInt(ctx *val.ExecContext, args []val.Value, i int, name string) (int, bool) {
	if len(args) <= i {
		ctx.Raise(val.NewException(val.TypeErrorType, name+"() takes more arguments"))
		return 0, false
	}
	if !args[i].IsInt64() {
		ctx.Raise(val.NewException(val.TypeErrorType, name+"() argument must be an integer"))
		return 0, false
	}
	return int(args[i].AsInt64()), true
}

// pySeqItems returns the elements of a list or a tuple.
func pySeqItems(v val.Value) []val.Value {
	if v.IsList() {
		return v.AsList().Items
	}
	if v.IsTuple() {
		return v.AsTuple().Items
	}
	return nil
}
