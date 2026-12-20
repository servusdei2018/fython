package vm

import (
	"math"
	"math/big"

	"github.com/servusdei2018/fython/pkg/val"
)

func toBigInt(ctx *val.ExecContext, v val.Value) (*big.Int, bool) {
	if v.IsInt64() {
		return big.NewInt(v.AsInt64()), true
	}
	if v.Kind() == val.KindBigInt {
		return new(big.Int).Set(&v.AsBigInt().Val), true
	}
	if v.IsBool() {
		if v.AsBool() {
			return big.NewInt(1), true
		}
		return big.NewInt(0), true
	}
	ctx.Raise(val.NewException(val.TypeErrorType, "'"+typeNameOf(v)+"' object cannot be interpreted as an integer"))
	return nil, false
}

func bigIntToVal(bi *big.Int) val.Value {
	if bi.IsInt64() {
		return val.Int64Val(bi.Int64())
	}
	return val.NewBigIntVal(bi)
}

func toFloat(ctx *val.ExecContext, v val.Value) (float64, bool) {
	if v.IsFloat64() {
		return v.AsFloat64(), true
	}
	if v.IsInt64() {
		return float64(v.AsInt64()), true
	}
	if v.IsBigInt() {
		f, _ := new(big.Float).SetInt(&v.AsBigInt().Val).Float64()
		if math.IsInf(f, 0) {
			ctx.Raise(val.NewException(val.OverflowErrorType, "int too large to convert to float"))
			return 0, false
		}
		return f, true
	}
	if v.IsBool() {
		if v.AsBool() {
			return 1.0, true
		}
		return 0.0, true
	}
	ctx.Raise(val.NewException(val.TypeErrorType, "must be real number, not "+typeNameOf(v)))
	return 0, false
}

func (e *Engine) createMathModule() val.Value {
	modVal := val.NewModuleVal("math", "")
	mod := modVal.AsModule()

	// Constants
	mod.Dict.Set(val.InternString("pi"), val.Float64Val(math.Pi))
	mod.Dict.Set(val.InternString("e"), val.Float64Val(math.E))
	mod.Dict.Set(val.InternString("tau"), val.Float64Val(2*math.Pi))
	mod.Dict.Set(val.InternString("inf"), val.Float64Val(math.Inf(1)))
	mod.Dict.Set(val.InternString("nan"), val.Float64Val(math.NaN()))

	// Unary functions
	registerUnary := func(name string, fn func(float64) float64) {
		mod.Dict.Set(val.InternString(name), val.NewBuiltinFuncVal(name, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, name+"() takes exactly one argument"))
				return val.NoneVal()
			}
			x, ok := toFloat(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			return val.Float64Val(fn(x))
		}))
	}

	registerUnary("sqrt", math.Sqrt)
	registerUnary("sin", math.Sin)
	registerUnary("cos", math.Cos)
	registerUnary("tan", math.Tan)
	registerUnary("asin", math.Asin)
	registerUnary("acos", math.Acos)
	registerUnary("atan", math.Atan)
	registerUnary("exp", math.Exp)
	registerUnary("log2", math.Log2)
	registerUnary("log10", math.Log10)
	registerUnary("fabs", math.Abs)

	mod.Dict.Set(val.InternString("floor"), val.NewBuiltinFuncVal("floor", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "floor() takes exactly one argument"))
			return val.NoneVal()
		}
		if fn, _, ok := args[0].Type().LookupMRO(val.InternString("__floor__")); ok {
			res := ctx.Invoke1(fn, args[0])
			if !res.IsNotImplemented() {
				return res
			}
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		return val.Int64Val(int64(math.Floor(x)))
	}))
	mod.Dict.Set(val.InternString("ceil"), val.NewBuiltinFuncVal("ceil", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "ceil() takes exactly one argument"))
			return val.NoneVal()
		}
		if fn, _, ok := args[0].Type().LookupMRO(val.InternString("__ceil__")); ok {
			res := ctx.Invoke1(fn, args[0])
			if !res.IsNotImplemented() {
				return res
			}
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		return val.Int64Val(int64(math.Ceil(x)))
	}))
	mod.Dict.Set(val.InternString("trunc"), val.NewBuiltinFuncVal("trunc", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "trunc() takes exactly one argument"))
			return val.NoneVal()
		}
		if fn, _, ok := args[0].Type().LookupMRO(val.InternString("__trunc__")); ok {
			res := ctx.Invoke1(fn, args[0])
			if !res.IsNotImplemented() {
				return res
			}
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		return val.Int64Val(int64(math.Trunc(x)))
	}))
	registerUnary("lgamma", func(x float64) float64 {
		lg, _ := math.Lgamma(x)
		return lg
	})
	registerUnary("gamma", math.Gamma)
	registerUnary("degrees", func(x float64) float64 { return x * 180 / math.Pi })
	registerUnary("radians", func(x float64) float64 { return x * math.Pi / 180 })

	registerBinary := func(name string, fn func(float64, float64) float64) {
		mod.Dict.Set(val.InternString(name), val.NewBuiltinFuncVal(name, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, name+"() takes exactly 2 arguments"))
				return val.NoneVal()
			}
			a, ok := toFloat(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			b, ok := toFloat(ctx, args[1])
			if !ok {
				return val.NoneVal()
			}
			return val.Float64Val(fn(a, b))
		}))
	}
	registerUnary("cosh", math.Cosh)
	registerUnary("sinh", math.Sinh)
	registerUnary("tanh", math.Tanh)
	registerBinary("hypot", math.Hypot)
	// erfc is the complementary error function. The Go standard library has
	// no counterpart, so it is evaluated with the standard rational
	// approximation of Numerical Recipes.
	registerUnary("erfc", mathErfc)
	registerBinary("fmod", math.Mod)
	registerBinary("remainder", math.Remainder)

	// fsum sums the values with a compensated summation, so that the result
	// is accurate even for a long series of inexact values.
	mod.Dict.Set(val.InternString("fsum"), val.NewBuiltinFuncVal("fsum", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "fsum() takes at least one argument"))
			return val.NoneVal()
		}
		res, ok := mathFsum(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		return val.Float64Val(res)
	}))

	// sumprod sums the products of the values taken from the iterables.
	mod.Dict.Set(val.InternString("sumprod"), val.NewBuiltinFuncVal("sumprod", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "sumprod() takes at least one argument"))
			return val.NoneVal()
		}
		res, ok := mathSumprod(ctx, args)
		if !ok {
			return val.NoneVal()
		}
		return val.Float64Val(res)
	}))

	// log(x[, base])
	mod.Dict.Set(val.InternString("log"), val.NewBuiltinFuncVal("log", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "log() takes at least 1 argument"))
			return val.NoneVal()
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if len(args) == 1 {
			return val.Float64Val(math.Log(x))
		}
		base, ok := toFloat(ctx, args[1])
		if !ok {
			return val.NoneVal()
		}
		return val.Float64Val(math.Log(x) / math.Log(base))
	}))

	// pow(x, y)
	mod.Dict.Set(val.InternString("pow"), val.NewBuiltinFuncVal("pow", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "pow() takes exactly 2 arguments"))
			return val.NoneVal()
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		y, ok := toFloat(ctx, args[1])
		if !ok {
			return val.NoneVal()
		}
		return val.Float64Val(math.Pow(x, y))
	}))

	// atan2(y, x)
	mod.Dict.Set(val.InternString("atan2"), val.NewBuiltinFuncVal("atan2", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "atan2() takes exactly 2 arguments"))
			return val.NoneVal()
		}
		y, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		x, ok := toFloat(ctx, args[1])
		if !ok {
			return val.NoneVal()
		}
		return val.Float64Val(math.Atan2(y, x))
	}))

	// copysign(x, y)
	mod.Dict.Set(val.InternString("copysign"), val.NewBuiltinFuncVal("copysign", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "copysign() takes exactly 2 arguments"))
			return val.NoneVal()
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		y, ok := toFloat(ctx, args[1])
		if !ok {
			return val.NoneVal()
		}
		return val.Float64Val(math.Copysign(x, y))
	}))

	// expm1(x)
	mod.Dict.Set(val.InternString("expm1"), val.NewBuiltinFuncVal("expm1", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) != 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "expm1() takes exactly one argument"))
			return val.NoneVal()
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		res := math.Expm1(x)
		if math.IsInf(res, 0) && !math.IsInf(x, 0) {
			ctx.Raise(val.NewException(val.OverflowErrorType, "math range error"))
			return val.NoneVal()
		}
		return val.Float64Val(res)
	}))

	// log1p(x)
	mod.Dict.Set(val.InternString("log1p"), val.NewBuiltinFuncVal("log1p", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) != 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "log1p() takes exactly one argument"))
			return val.NoneVal()
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if x <= -1.0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "math domain error"))
			return val.NoneVal()
		}
		return val.Float64Val(math.Log1p(x))
	}))

	// fmod(x, y)
	mod.Dict.Set(val.InternString("fmod"), val.NewBuiltinFuncVal("fmod", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "fmod() takes exactly 2 arguments"))
			return val.NoneVal()
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		y, ok := toFloat(ctx, args[1])
		if !ok {
			return val.NoneVal()
		}
		return val.Float64Val(math.Mod(x, y))
	}))

	// hypot(x, y)
	mod.Dict.Set(val.InternString("hypot"), val.NewBuiltinFuncVal("hypot", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "hypot() takes at least 2 arguments"))
			return val.NoneVal()
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		y, ok := toFloat(ctx, args[1])
		if !ok {
			return val.NoneVal()
		}
		return val.Float64Val(math.Hypot(x, y))
	}))

	// radians / degrees
	mod.Dict.Set(val.InternString("radians"), val.NewBuiltinFuncVal("radians", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "radians() takes exactly one argument"))
			return val.NoneVal()
		}
		deg, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		return val.Float64Val(deg * (math.Pi / 180.0))
	}))

	mod.Dict.Set(val.InternString("degrees"), val.NewBuiltinFuncVal("degrees", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "degrees() takes exactly one argument"))
			return val.NoneVal()
		}
		rad, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		return val.Float64Val(rad * (180.0 / math.Pi))
	}))

	// isinf, isnan, isfinite
	mod.Dict.Set(val.InternString("isinf"), val.NewBuiltinFuncVal("isinf", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "isinf() takes exactly one argument"))
			return val.NoneVal()
		}
		f, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		return val.BoolVal(math.IsInf(f, 0))
	}))

	mod.Dict.Set(val.InternString("isnan"), val.NewBuiltinFuncVal("isnan", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "isnan() takes exactly one argument"))
			return val.NoneVal()
		}
		f, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		return val.BoolVal(math.IsNaN(f))
	}))

	mod.Dict.Set(val.InternString("isfinite"), val.NewBuiltinFuncVal("isfinite", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "isfinite() takes exactly one argument"))
			return val.NoneVal()
		}
		f, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		return val.BoolVal(!math.IsNaN(f) && !math.IsInf(f, 0))
	}))

	// gcd(*integers)
	mod.Dict.Set(val.InternString("gcd"), val.NewBuiltinFuncVal("gcd", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			return val.Int64Val(0)
		}
		g, ok := toBigInt(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		g = new(big.Int).Abs(g)
		for i := 1; i < len(args); i++ {
			b, ok := toBigInt(ctx, args[i])
			if !ok {
				return val.NoneVal()
			}
			g.GCD(nil, nil, g, b)
		}
		return bigIntToVal(g)
	}))

	// lcm(*integers)
	mod.Dict.Set(val.InternString("lcm"), val.NewBuiltinFuncVal("lcm", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) == 0 {
			return val.Int64Val(1)
		}
		l, ok := toBigInt(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		l = new(big.Int).Abs(l)
		zero := big.NewInt(0)
		for i := 1; i < len(args); i++ {
			b, ok := toBigInt(ctx, args[i])
			if !ok {
				return val.NoneVal()
			}
			b = new(big.Int).Abs(b)
			if l.Cmp(zero) == 0 || b.Cmp(zero) == 0 {
				l = big.NewInt(0)
				continue
			}
			g := new(big.Int).GCD(nil, nil, l, b)
			l.Div(l, g)
			l.Mul(l, b)
		}
		return bigIntToVal(l)
	}))

	// isqrt(n)
	mod.Dict.Set(val.InternString("isqrt"), val.NewBuiltinFuncVal("isqrt", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "isqrt() takes exactly one argument"))
			return val.NoneVal()
		}
		n, ok := toBigInt(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if n.Sign() < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "isqrt() argument must be nonnegative"))
			return val.NoneVal()
		}
		res := new(big.Int).Sqrt(n)
		return bigIntToVal(res)
	}))

	// frexp(x)
	mod.Dict.Set(val.InternString("frexp"), val.NewBuiltinFuncVal("frexp", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "frexp() takes exactly one argument"))
			return val.NoneVal()
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		m, e := math.Frexp(x)
		return val.NewTupleVal(val.Float64Val(m), val.Int64Val(int64(e)))
	}))

	// ldexp(m, e)
	mod.Dict.Set(val.InternString("ldexp"), val.NewBuiltinFuncVal("ldexp", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "ldexp() takes exactly 2 arguments"))
			return val.NoneVal()
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		e := args[1].AsInt64()
		r := math.Ldexp(x, int(e))
		if math.IsInf(r, 0) && !math.IsInf(x, 0) {
			ctx.Raise(val.NewException(val.OverflowErrorType, "math range error"))
			return val.NoneVal()
		}
		return val.Float64Val(r)
	}))

	// modf(x)
	mod.Dict.Set(val.InternString("modf"), val.NewBuiltinFuncVal("modf", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "modf() takes exactly one argument"))
			return val.NoneVal()
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		intPart, fracPart := math.Modf(x)
		return val.NewTupleVal(val.Float64Val(fracPart), val.Float64Val(intPart))
	}))

	// nextafter(x, y)
	mod.Dict.Set(val.InternString("nextafter"), val.NewBuiltinFuncVal("nextafter", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "nextafter() takes exactly 2 arguments"))
			return val.NoneVal()
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		y, ok := toFloat(ctx, args[1])
		if !ok {
			return val.NoneVal()
		}
		return val.Float64Val(math.Nextafter(x, y))
	}))

	// ulp(x)
	mod.Dict.Set(val.InternString("ulp"), val.NewBuiltinFuncVal("ulp", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "ulp() takes exactly one argument"))
			return val.NoneVal()
		}
		x, ok := toFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if math.IsNaN(x) {
			return val.Float64Val(math.NaN())
		}
		if math.IsInf(x, 0) {
			return val.Float64Val(math.Inf(1))
		}
		x = math.Abs(x)
		if x == 0.0 {
			return val.Float64Val(math.Nextafter(0.0, 1.0))
		}
		x2 := math.Nextafter(x, math.Inf(1))
		if math.IsInf(x2, 1) {
			return val.Float64Val(x - math.Nextafter(x, -math.Inf(1)))
		}
		return val.Float64Val(x2 - x)
	}))

	// factorial(n)
	factorialTable := [21]int64{
		1, 1, 2, 6, 24, 120, 720, 5040, 40320, 362880, 3628800,
		39916800, 479001600, 6227020800, 87178291200, 1307674368000,
		20922789888000, 355687428096000, 6402373705728000,
		121645100408832000, 2432902008176640000,
	}
	mod.Dict.Set(val.InternString("factorial"), val.NewBuiltinFuncVal("factorial", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(kwnames) > 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "math.factorial() takes no keyword arguments"))
			return val.NoneVal()
		}
		if len(args) != 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "math.factorial() takes exactly one argument"))
			return val.NoneVal()
		}
		arg := args[0]
		if !arg.IsInt64() && !arg.IsBool() && arg.Kind() != val.KindBigInt {
			if tp := arg.Type(); tp != nil {
				if idxFn, _, ok := tp.LookupMRO(nameIndex); ok {
					arg = ctx.Invoke1(idxFn, arg)
					if ctx.HasException() {
						return val.NoneVal()
					}
				}
			}
		}
		var n int64
		switch {
		case arg.IsInt64():
			n = arg.AsInt64()
		case arg.IsBool():
			if arg.AsBool() {
				n = 1
			}
		case arg.Kind() == val.KindBigInt:
			bi := &arg.AsBigInt().Val
			if bi.Sign() < 0 {
				ctx.Raise(val.NewException(val.ValueErrorType, "factorial() not defined for negative values"))
				return val.NoneVal()
			}
			if !bi.IsInt64() {
				ctx.Raise(val.NewException(val.OverflowErrorType, "factorial() argument should not exceed 9223372036854775807"))
				return val.NoneVal()
			}
			n = bi.Int64()
		default:
			ctx.Raise(val.NewException(val.TypeErrorType, "'"+arg.Type().Name+"' object cannot be interpreted as an integer"))
			return val.NoneVal()
		}
		if n < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "factorial() not defined for negative values"))
			return val.NoneVal()
		}
		if n <= 20 {
			return val.Int64Val(factorialTable[n])
		}
		res := new(big.Int).MulRange(1, n)
		return val.NewBigIntVal(res)
	}))

	mathArgToBigInt := func(ctx *val.ExecContext, v val.Value) (*big.Int, bool) {
		arg := v
		if !arg.IsInt64() && !arg.IsBool() && arg.Kind() != val.KindBigInt {
			if tp := arg.Type(); tp != nil {
				if idxFn, _, ok := tp.LookupMRO(nameIndex); ok {
					arg = ctx.Invoke1(idxFn, arg)
					if ctx.HasException() {
						return nil, false
					}
					if !arg.IsInt64() && !arg.IsBool() && arg.Kind() != val.KindBigInt {
						ctx.Raise(val.NewException(val.TypeErrorType, "__index__ returned non-int (type "+arg.Type().Name+")"))
						return nil, false
					}
				}
			}
		}
		switch {
		case arg.IsInt64():
			return big.NewInt(arg.AsInt64()), true
		case arg.IsBool():
			if arg.AsBool() {
				return big.NewInt(1), true
			}
			return big.NewInt(0), true
		case arg.Kind() == val.KindBigInt:
			return new(big.Int).Set(&arg.AsBigInt().Val), true
		default:
			ctx.Raise(val.NewException(val.TypeErrorType, "'"+v.Type().Name+"' object cannot be interpreted as an integer"))
			return nil, false
		}
	}
	bigIntToVal := func(z *big.Int) val.Value {
		if z.IsInt64() {
			return val.Int64Val(z.Int64())
		}
		return val.NewBigIntVal(z)
	}

	mod.Dict.Set(val.InternString("comb"), val.NewBuiltinFuncVal("comb", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(kwnames) > 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "math.comb() takes no keyword arguments"))
			return val.NoneVal()
		}
		if len(args) != 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "comb expected 2 arguments"))
			return val.NoneVal()
		}
		n, ok := mathArgToBigInt(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		k, ok := mathArgToBigInt(ctx, args[1])
		if !ok {
			return val.NoneVal()
		}
		if n.Sign() < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "n must be a non-negative integer"))
			return val.NoneVal()
		}
		if k.Sign() < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "k must be a non-negative integer"))
			return val.NoneVal()
		}
		cmp := k.Cmp(n)
		if cmp > 0 {
			return val.Int64Val(0)
		}
		if k.Sign() == 0 || cmp == 0 {
			return val.Int64Val(1)
		}
		nMinusK := new(big.Int).Sub(n, k)
		if nMinusK.Cmp(k) < 0 {
			k = nMinusK
		}
		if n.IsInt64() && k.IsInt64() {
			return bigIntToVal(new(big.Int).Binomial(n.Int64(), k.Int64()))
		}
		if !k.IsInt64() {
			ctx.Raise(val.NewException(val.OverflowErrorType, "comb() result is too large"))
			return val.NoneVal()
		}
		ki := k.Int64()
		res := big.NewInt(1)
		term := new(big.Int)
		div := new(big.Int)
		for i := range ki {
			term.Sub(n, big.NewInt(i))
			res.Mul(res, term)
			div.SetInt64(i + 1)
			res.Quo(res, div)
		}
		return bigIntToVal(res)
	}))

	mod.Dict.Set(val.InternString("perm"), val.NewBuiltinFuncVal("perm", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(kwnames) > 0 {
			ctx.Raise(val.NewException(val.TypeErrorType, "math.perm() takes no keyword arguments"))
			return val.NoneVal()
		}
		if len(args) < 1 || len(args) > 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "perm expected 1 or 2 arguments"))
			return val.NoneVal()
		}
		n, ok := mathArgToBigInt(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if n.Sign() < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "n must be a non-negative integer"))
			return val.NoneVal()
		}
		if len(args) == 1 || args[1].IsNone() {
			if !n.IsInt64() {
				ctx.Raise(val.NewException(val.OverflowErrorType, "perm() argument is too large"))
				return val.NoneVal()
			}
			ni := n.Int64()
			if ni <= 20 {
				return val.Int64Val(factorialTable[ni])
			}
			return val.NewBigIntVal(new(big.Int).MulRange(1, ni))
		}
		k, ok := mathArgToBigInt(ctx, args[1])
		if !ok {
			return val.NoneVal()
		}
		if k.Sign() < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "k must be a non-negative integer"))
			return val.NoneVal()
		}
		if k.Cmp(n) > 0 {
			return val.Int64Val(0)
		}
		if k.Sign() == 0 {
			return val.Int64Val(1)
		}
		if n.IsInt64() && k.IsInt64() {
			ni := n.Int64()
			ki := k.Int64()
			return bigIntToVal(new(big.Int).MulRange(ni-ki+1, ni))
		}
		if !k.IsInt64() {
			ctx.Raise(val.NewException(val.OverflowErrorType, "perm() result is too large"))
			return val.NoneVal()
		}
		ki := k.Int64()
		res := big.NewInt(1)
		term := new(big.Int)
		for i := range ki {
			term.Sub(n, big.NewInt(i))
			res.Mul(res, term)
		}
		return bigIntToVal(res)
	}))

	return modVal
}

func (e *Engine) createMathIntegerModule(mathMod *val.PyModule) val.Value {
	modVal := val.NewModuleVal("math.integer", "Integer-specific mathematics functions")
	mod := modVal.AsModule()
	for _, name := range []string{"comb", "factorial", "gcd", "isqrt", "lcm", "perm"} {
		if fn, ok := mathMod.Dict.Get(val.InternString(name)); ok {
			mod.Dict.Set(val.InternString(name), fn)
		}
	}
	return modVal
}

// mathErfc evaluates the complementary error function 1 - erf(x).
func mathErfc(x float64) float64 {
	if math.IsNaN(x) {
		return math.NaN()
	}
	if x >= 0 {
		return mathErfcPositive(x)
	}
	return 2 - mathErfcPositive(-x)
}

// mathErfcPositive evaluates the complementary error function for x >= 0.
//
// The complementary error function is the regularized upper incomplete gamma
// function Q(1/2, x*x), which is evaluated with the series and continued
// fraction representations of the incomplete gamma function.
func mathErfcPositive(x float64) float64 {
	if x == 0 {
		return 1
	}
	return mathGammaQ(0.5, x*x)
}

// mathGammaQ evaluates the regularized upper incomplete gamma function.
func mathGammaQ(a, x float64) float64 {
	if x < a+1 {
		return 1 - mathGammaPSeries(a, x)
	}
	return mathGammaQContinuedFraction(a, x)
}

// mathGammaPSeries evaluates the regularized lower incomplete gamma function
// with its series representation.
func mathGammaPSeries(a, x float64) float64 {
	const eps = 3e-16
	const itmax = 1000
	ap := a
	sum := 1.0 / a
	del := sum
	for range itmax {
		ap++
		del *= x / ap
		sum += del
		if math.Abs(del) < math.Abs(sum)*eps {
			break
		}
	}
	lgamma, _ := math.Lgamma(a)
	return sum * math.Exp(-x+a*math.Log(x)-lgamma)
}

// mathGammaQContinuedFraction evaluates the regularized upper incomplete
// gamma function with its continued fraction representation.
func mathGammaQContinuedFraction(a, x float64) float64 {
	const eps = 3e-16
	const itmax = 1000
	const tiny = 1e-300
	b := x + 1 - a
	c := 1 / tiny
	d := 1 / b
	h := d
	for i := 1; i <= itmax; i++ {
		an := -float64(i) * (float64(i) - a)
		b += 2
		d = an*d + b
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = b + an/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		del := d * c
		h *= del
		if math.Abs(del-1) < eps {
			break
		}
	}
	lgamma, _ := math.Lgamma(a)
	return math.Exp(-x+a*math.Log(x)-lgamma) * h
}

// mathFsum sums the values of an iterable with a compensated summation.
func mathFsum(ctx *val.ExecContext, v val.Value) (float64, bool) {
	it := iterFor(ctx, v)
	if ctx.HasException() || it == nil {
		return 0, false
	}
	total := 0.0
	comp := 0.0
	for {
		item, ok := it.Next()
		if !ok {
			if ctx.HasException() {
				return 0, false
			}
			break
		}
		x, ok := toFloat(ctx, item)
		if !ok {
			return 0, false
		}
		y := x - comp
		t := total + y
		comp = (t - total) - y
		total = t
	}
	return total, true
}

// mathSumprod sums the products of the values taken from the iterables.
func mathSumprod(ctx *val.ExecContext, args []val.Value) (float64, bool) {
	iterables := make([][]val.Value, 0, len(args))
	length := -1
	for _, a := range args {
		it := iterFor(ctx, a)
		if ctx.HasException() || it == nil {
			return 0, false
		}
		items := make([]val.Value, 0, 8)
		for {
			item, ok := it.Next()
			if !ok {
				if ctx.HasException() {
					return 0, false
				}
				break
			}
			items = append(items, item)
		}
		if length >= 0 && len(items) != length {
			ctx.Raise(val.NewException(val.ValueErrorType, "sumprod() arguments have different lengths"))
			return 0, false
		}
		length = len(items)
		iterables = append(iterables, items)
	}
	total := 0.0
	for i := range length {
		product := 1.0
		for _, items := range iterables {
			f, ok := toFloat(ctx, items[i])
			if !ok {
				return 0, false
			}
			product *= f
		}
		total += product
	}
	return total, true
}
