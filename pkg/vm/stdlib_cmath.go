package vm

import (
	"math"
	"math/big"
	"math/cmplx"

	"github.com/servusdei2018/fython/pkg/val"
)

func cmathValueError(ctx *val.ExecContext, msg string) {
	ctx.Raise(val.NewException(val.ValueErrorType, msg))
}

func cmathOverflowError(ctx *val.ExecContext, msg string) {
	ctx.Raise(val.NewException(val.OverflowErrorType, msg))
}

func cmathTypeError(ctx *val.ExecContext, msg string) {
	ctx.Raise(val.NewException(val.TypeErrorType, msg))
}

func cmathBigIntToFloat(ctx *val.ExecContext, bi *big.Int) (float64, bool) {
	f, _ := new(big.Float).SetInt(bi).Float64()
	if math.IsInf(f, 0) {
		cmathOverflowError(ctx, "int too large to convert to float")
		return 0, false
	}
	return f, true
}

func cmathLookupSpecial(ctx *val.ExecContext, v val.Value, name string) (val.Value, bool, bool) {
	tp := v.Type()
	if tp == nil {
		return val.NoneVal(), false, false
	}
	nv := val.InternString(name)
	if fn, _, ok := tp.LookupMRO(nv); ok {
		return fn, false, true
	}
	if tp.Slots.TpGetAttr != nil {
		fn := tp.Slots.TpGetAttr(ctx, v, nv)
		if ctx.HasException() {
			if val.IsInstance(ctx.ActiveException, val.AttributeErrorType) {
				ctx.ClearException()
			}
			return val.NoneVal(), false, false
		}
		return fn, true, true
	}
	return val.NoneVal(), false, false
}

func cmathCallSpecial(ctx *val.ExecContext, v val.Value, name string) (val.Value, bool, bool) {
	fn, bound, ok := cmathLookupSpecial(ctx, v, name)
	if !ok {
		return val.NoneVal(), false, !ctx.HasException()
	}
	var res val.Value
	if bound {
		res = ctx.Call(fn, nil, nil)
	} else {
		res = ctx.Invoke1(fn, v)
	}
	if ctx.HasException() {
		return val.NoneVal(), false, false
	}
	return res, true, true
}

func cmathToFloat(ctx *val.ExecContext, v val.Value) (float64, bool) {
	switch {
	case v.IsFloat64():
		return v.AsFloat64(), true
	case v.IsInt64():
		return float64(v.AsInt64()), true
	case v.IsBigInt():
		return cmathBigIntToFloat(ctx, &v.AsBigInt().Val)
	case v.IsBool():
		if v.AsBool() {
			return 1.0, true
		}
		return 0.0, true
	}
	if tp := v.Type(); tp != nil {
		if val.IsSubclass(tp, val.FloatType) && v.IsFloat64() {
			return v.AsFloat64(), true
		}
		if res, found, ok := cmathCallSpecial(ctx, v, "__float__"); !ok {
			return 0, false
		} else if found {
			if res.IsFloat64() {
				return res.AsFloat64(), true
			}
			cmathTypeError(ctx, "__float__ returned non-float (type "+typeNameOf(res)+")")
			return 0, false
		}
		if res, found, ok := cmathCallSpecial(ctx, v, "__index__"); !ok {
			return 0, false
		} else if found {
			switch {
			case res.IsInt64():
				return float64(res.AsInt64()), true
			case res.IsBigInt():
				return cmathBigIntToFloat(ctx, &res.AsBigInt().Val)
			case res.IsBool():
				if res.AsBool() {
					return 1.0, true
				}
				return 0.0, true
			}
			cmathTypeError(ctx, "__index__ returned non-int (type "+typeNameOf(res)+")")
			return 0, false
		}
	}
	cmathTypeError(ctx, "must be real number, not "+typeNameOf(v))
	return 0, false
}

func cmathToComplex(ctx *val.ExecContext, v val.Value) (complex128, bool) {
	if v.IsComplex() {
		c := v.AsComplex()
		return complex(c.Real, c.Imag), true
	}
	switch {
	case v.IsFloat64():
		return complex(v.AsFloat64(), 0.0), true
	case v.IsInt64():
		return complex(float64(v.AsInt64()), 0.0), true
	case v.IsBigInt():
		f, ok := cmathBigIntToFloat(ctx, &v.AsBigInt().Val)
		if !ok {
			return 0, false
		}
		return complex(f, 0.0), true
	case v.IsBool():
		if v.AsBool() {
			return complex(1.0, 0.0), true
		}
		return complex(0.0, 0.0), true
	}
	if res, found, ok := cmathCallSpecial(ctx, v, "__complex__"); !ok {
		return 0, false
	} else if found {
		if res.IsComplex() {
			c := res.AsComplex()
			return complex(c.Real, c.Imag), true
		}
		cmathTypeError(ctx, "__complex__ returned non-complex (type "+typeNameOf(res)+")")
		return 0, false
	}
	f, ok := cmathToFloat(ctx, v)
	if !ok {
		return 0, false
	}
	return complex(f, 0.0), true
}

func cmathIsFiniteFloat(x float64) bool {
	return !math.IsInf(x, 0) && !math.IsNaN(x)
}

func cmathCheckUnaryResult(ctx *val.ExecContext, z, r complex128) (complex128, bool) {
	zr, zi := real(z), imag(z)
	rr, ri := real(r), imag(r)
	if cmathIsFiniteFloat(zr) && cmathIsFiniteFloat(zi) && (math.IsInf(rr, 0) || math.IsInf(ri, 0)) {
		cmathOverflowError(ctx, "math range error")
		return 0, false
	}
	return r, true
}

func cmathQuot(a, b complex128) complex128 {
	ar, ai := real(a), imag(a)
	br, bi := real(b), imag(b)
	absBr := math.Abs(br)
	absBi := math.Abs(bi)
	if absBr >= absBi {
		if absBr == 0.0 {
			return complex(ar/br, ai/br)
		}
		ratio := bi / br
		denom := br + bi*ratio
		return complex((ar+ai*ratio)/denom, (ai-ar*ratio)/denom)
	}
	ratio := br / bi
	denom := br*ratio + bi
	return complex((ar*ratio+ai)/denom, (ai*ratio-ar)/denom)
}

func cmathSqrtImpl(z complex128) complex128 {
	x, y := real(z), imag(z)
	if x == 0.0 && y == 0.0 {
		return complex(0.0, y)
	}
	if math.IsInf(y, 0) {
		return complex(math.Inf(1), y)
	}
	if math.IsNaN(x) {
		return complex(math.NaN(), math.NaN())
	}
	if math.IsInf(x, 0) {
		if x < 0 {
			if math.IsNaN(y) {
				return complex(math.NaN(), math.Inf(1))
			}
			return complex(0.0, math.Copysign(math.Inf(1), y))
		}
		return complex(x, math.Copysign(0.0, y))
	}
	if math.IsNaN(y) {
		return complex(math.NaN(), math.NaN())
	}
	ax, ay := math.Abs(x), math.Abs(y)
	var s float64
	if ax >= ay {
		r := ay / ax
		s = math.Sqrt(ax) * math.Sqrt(0.5*(1.0+math.Hypot(1.0, r)))
	} else {
		r := ax / ay
		s = math.Sqrt(ay) * math.Sqrt(0.5*(r+math.Hypot(1.0, r)))
	}
	if x >= 0.0 {
		return complex(s, y/(2.0*s))
	}
	return complex(ay/(2.0*s), math.Copysign(s, y))
}

func cmathLogImpl(ctx *val.ExecContext, z complex128) (complex128, bool) {
	x, y := real(z), imag(z)
	if x == 0.0 && y == 0.0 {
		cmathValueError(ctx, "math domain error")
		return 0, false
	}
	im := math.Atan2(y, x)
	if math.IsInf(x, 0) || math.IsInf(y, 0) {
		return complex(math.Inf(1), im), true
	}
	if math.IsNaN(x) || math.IsNaN(y) {
		return complex(math.NaN(), math.NaN()), true
	}
	re := math.Log(math.Hypot(x, y))
	return complex(re, im), true
}

func cmathLogBaseImpl(ctx *val.ExecContext, z, base complex128) (complex128, bool) {
	zx, zy := real(z), imag(z)
	bx, by := real(base), imag(base)
	if (bx == 0.0 && by == 0.0) || (bx == 1.0 && by == 0.0) {
		cmathValueError(ctx, "math domain error")
		return 0, false
	}
	var lz complex128
	if zx == 0.0 && zy == 0.0 {
		lz = complex(math.Inf(-1), math.Atan2(zy, zx))
	} else {
		var ok bool
		lz, ok = cmathLogImpl(ctx, z)
		if !ok {
			return 0, false
		}
	}
	lb, ok := cmathLogImpl(ctx, base)
	if !ok {
		return 0, false
	}
	return cmathQuot(lz, lb), true
}

func cmathLog10Impl(ctx *val.ExecContext, z complex128) (complex128, bool) {
	lz, ok := cmathLogImpl(ctx, z)
	if !ok {
		return 0, false
	}
	return complex(real(lz)/math.Ln10, imag(lz)/math.Ln10), true
}

func cmathExpImpl(ctx *val.ExecContext, z complex128) (complex128, bool) {
	x, y := real(z), imag(z)
	if math.IsInf(x, 0) {
		if x < 0 {
			if cmathIsFiniteFloat(y) {
				return complex(math.Copysign(0.0, math.Cos(y)), math.Copysign(0.0, math.Sin(y))), true
			}
			return complex(0.0, 0.0), true
		}
		if y == 0.0 {
			return complex(math.Inf(1), y), true
		}
		if math.IsNaN(y) {
			return complex(math.Inf(1), math.NaN()), true
		}
		if math.IsInf(y, 0) {
			cmathValueError(ctx, "math domain error")
			return 0, false
		}
		return complex(math.Copysign(math.Inf(1), math.Cos(y)), math.Copysign(math.Inf(1), math.Sin(y))), true
	}
	if math.IsNaN(x) && y == 0.0 {
		return complex(math.NaN(), y), true
	}
	if math.IsInf(y, 0) {
		cmathValueError(ctx, "math domain error")
		return 0, false
	}
	if math.IsNaN(x) || math.IsNaN(y) {
		return complex(math.NaN(), math.NaN()), true
	}
	l := math.Exp(x)
	if math.IsInf(l, 0) {
		cmathOverflowError(ctx, "math range error")
		return 0, false
	}
	sn, cs := math.Sincos(y)
	return complex(l*cs, l*sn), true
}

func cmathCoshImpl(ctx *val.ExecContext, z complex128) (complex128, bool) {
	x, y := real(z), imag(z)
	if cmathIsFiniteFloat(x) && cmathIsFiniteFloat(y) {
		if math.Abs(x) > 710.0 {
			cmathOverflowError(ctx, "math range error")
			return 0, false
		}
		r := cmplx.Cosh(z)
		return cmathCheckUnaryResult(ctx, z, r)
	}
	if math.IsInf(x, 0) && math.IsInf(y, 0) {
		cmathValueError(ctx, "math domain error")
		return 0, false
	}
	if cmathIsFiniteFloat(x) && math.IsInf(y, 0) {
		cmathValueError(ctx, "math domain error")
		return 0, false
	}
	return cmplx.Cosh(z), true
}

func cmathSinhImpl(ctx *val.ExecContext, z complex128) (complex128, bool) {
	x, y := real(z), imag(z)
	if cmathIsFiniteFloat(x) && cmathIsFiniteFloat(y) {
		if math.Abs(x) > 710.0 {
			cmathOverflowError(ctx, "math range error")
			return 0, false
		}
		r := cmplx.Sinh(z)
		return cmathCheckUnaryResult(ctx, z, r)
	}
	if math.IsInf(x, 0) && math.IsInf(y, 0) {
		cmathValueError(ctx, "math domain error")
		return 0, false
	}
	if cmathIsFiniteFloat(x) && math.IsInf(y, 0) {
		cmathValueError(ctx, "math domain error")
		return 0, false
	}
	return cmplx.Sinh(z), true
}

func cmathCosImpl(ctx *val.ExecContext, z complex128) (complex128, bool) {
	return cmathCoshImpl(ctx, complex(-imag(z), real(z)))
}

func cmathSinImpl(ctx *val.ExecContext, z complex128) (complex128, bool) {
	s, ok := cmathSinhImpl(ctx, complex(-imag(z), real(z)))
	if !ok {
		return 0, false
	}
	return complex(imag(s), -real(s)), true
}

func cmathTanhImpl(ctx *val.ExecContext, z complex128) (complex128, bool) {
	x, y := real(z), imag(z)
	if cmathIsFiniteFloat(x) && math.IsInf(y, 0) {
		cmathValueError(ctx, "math domain error")
		return 0, false
	}
	if math.IsInf(x, 0) {
		if math.IsInf(y, 0) || math.IsNaN(y) {
			return complex(math.Copysign(1.0, x), math.Copysign(0.0, y)), true
		}
		return complex(math.Copysign(1.0, x), math.Copysign(0.0, math.Sin(2*y))), true
	}
	return cmplx.Tanh(z), true
}

func cmathTanImpl(ctx *val.ExecContext, z complex128) (complex128, bool) {
	s, ok := cmathTanhImpl(ctx, complex(-imag(z), real(z)))
	if !ok {
		return 0, false
	}
	return complex(imag(s), -real(s)), true
}

func cmathAcoshImpl(ctx *val.ExecContext, z complex128) complex128 {
	// CPython / Hull-Fairgrieve-Tang branch cuts with exact signed zeros.
	s1 := cmathSqrtImpl(complex(real(z)-1.0, imag(z)))
	s2 := cmathSqrtImpl(complex(real(z)+1.0, imag(z)))
	// acosh(z) = log(z + sqrt(z-1)*sqrt(z+1))
	// Use C99-style formulation matching CPython's signed-zero conventions.
	if real(z) == -1.0 && imag(z) == 0.0 {
		return complex(0.0, math.Copysign(math.Pi, imag(z)))
	}
	if real(z) == 1.0 && imag(z) == 0.0 {
		return complex(0.0, imag(z))
	}
	if math.IsInf(real(z), 0) || math.IsInf(imag(z), 0) {
		return cmplx.Acosh(z)
	}
	if math.IsNaN(real(z)) || math.IsNaN(imag(z)) {
		return complex(math.NaN(), math.NaN())
	}
	_ = s1
	_ = s2
	r := cmplx.Acosh(z)
	if imag(z) == 0.0 && real(z) < 1.0 {
		return complex(math.Abs(real(r)), math.Copysign(math.Abs(imag(r)), imag(z)))
	}
	return r
}

func cmathAcosImpl(ctx *val.ExecContext, z complex128) complex128 {
	x, y := real(z), imag(z)
	if x == -1.0 && y == 0.0 {
		return complex(math.Pi, math.Copysign(0.0, -y))
	}
	if x == 1.0 && y == 0.0 {
		return complex(0.0, math.Copysign(0.0, -y))
	}
	if math.IsNaN(x) || math.IsNaN(y) {
		return cmplx.Acos(z)
	}
	if math.IsInf(x, 0) || math.IsInf(y, 0) {
		return cmplx.Acos(z)
	}
	r := cmplx.Acos(z)
	if y == 0.0 && math.Abs(x) <= 1.0 {
		return complex(real(r), math.Copysign(0.0, -y))
	}
	return r
}

func cmathAsinImpl(ctx *val.ExecContext, z complex128) complex128 {
	x, y := real(z), imag(z)
	if x == -1.0 && y == 0.0 {
		return complex(-math.Pi/2, y)
	}
	if x == 1.0 && y == 0.0 {
		return complex(math.Pi/2, y)
	}
	if math.IsNaN(x) || math.IsNaN(y) {
		return cmplx.Asin(z)
	}
	if math.IsInf(x, 0) || math.IsInf(y, 0) {
		return cmplx.Asin(z)
	}
	r := cmplx.Asin(z)
	if y == 0.0 && math.Abs(x) <= 1.0 {
		return complex(real(r), math.Copysign(0.0, y))
	}
	return r
}

func cmathAsinhImpl(ctx *val.ExecContext, z complex128) complex128 {
	x, y := real(z), imag(z)
	if math.IsNaN(x) || math.IsNaN(y) {
		return cmplx.Asinh(z)
	}
	if math.IsInf(x, 0) || math.IsInf(y, 0) {
		return cmplx.Asinh(z)
	}
	r := cmplx.Asinh(z)
	if y == 0.0 {
		return complex(real(r), math.Copysign(0.0, y))
	}
	return r
}

func cmathAtanhImpl(ctx *val.ExecContext, z complex128) (complex128, bool) {
	x, y := real(z), imag(z)
	if y == 0.0 && math.Abs(x) == 1.0 {
		cmathValueError(ctx, "math domain error")
		return 0, false
	}
	if x == 0.0 && y == 0.0 {
		return z, true
	}
	if math.IsNaN(x) || math.IsNaN(y) {
		return cmplx.Atanh(z), true
	}
	if math.IsInf(x, 0) || math.IsInf(y, 0) {
		return cmplx.Atanh(z), true
	}
	r := cmplx.Atanh(z)
	if y == 0.0 && math.Abs(x) < 1.0 {
		return complex(real(r), math.Copysign(0.0, y)), true
	}
	return r, true
}

func cmathAtanImpl(ctx *val.ExecContext, z complex128) (complex128, bool) {
	x, y := real(z), imag(z)
	if x == 0.0 && math.Abs(y) == 1.0 {
		cmathValueError(ctx, "math domain error")
		return 0, false
	}
	if x == 0.0 && y == 0.0 {
		return z, true
	}
	if math.IsNaN(x) || math.IsNaN(y) {
		return cmplx.Atan(z), true
	}
	if math.IsInf(x, 0) || math.IsInf(y, 0) {
		return cmplx.Atan(z), true
	}
	r := cmplx.Atan(z)
	if y == 0.0 {
		return complex(real(r), math.Copysign(0.0, y)), true
	}
	return r, true
}

func cmathRectImpl(ctx *val.ExecContext, r, phi float64) (complex128, bool) {
	if !cmathIsFiniteFloat(r) || !cmathIsFiniteFloat(phi) {
		if math.IsInf(phi, 0) {
			if r == 0.0 {
				return complex(0.0, 0.0), true
			}
			cmathValueError(ctx, "math domain error")
			return 0, false
		}
		if math.IsNaN(phi) {
			if r == 0.0 {
				return complex(0.0, 0.0), true
			}
			if math.IsInf(r, 0) {
				return complex(r, math.NaN()), true
			}
			cmathValueError(ctx, "math domain error")
			return 0, false
		}
		if phi == 0.0 {
			return complex(r, 0.0), true
		}
		if math.IsInf(r, 0) {
			sn, cs := math.Sincos(phi)
			return complex(r*cs, r*sn), true
		}
		return complex(math.NaN(), math.NaN()), true
	}
	if r == 0.0 {
		return complex(0.0, 0.0), true
	}
	sn, cs := math.Sincos(phi)
	return complex(r*cs, r*sn), true
}

func cmathPolarImpl(ctx *val.ExecContext, z complex128) (float64, float64, bool) {
	x, y := real(z), imag(z)
	phi := math.Atan2(y, x)
	if math.IsInf(x, 0) || math.IsInf(y, 0) {
		return math.Inf(1), phi, true
	}
	if math.IsNaN(x) || math.IsNaN(y) {
		return math.NaN(), math.NaN(), true
	}
	r := math.Hypot(x, y)
	if math.IsInf(r, 0) {
		cmathOverflowError(ctx, "math range error")
		return 0, 0, false
	}
	return r, phi, true
}

func cmathCheckNoKw(ctx *val.ExecContext, name string, kwnames []val.Value) bool {
	if len(kwnames) > 0 {
		cmathTypeError(ctx, "cmath."+name+"() takes no keyword arguments")
		return false
	}
	return true
}

func (e *Engine) createCmathModule() val.Value {
	modVal := val.NewModuleVal("cmath", "This module provides access to mathematical functions for complex numbers.")
	mod := modVal.AsModule()

	// Constants (7)
	mod.Dict.Set(val.InternString("pi"), val.Float64Val(math.Pi))
	mod.Dict.Set(val.InternString("e"), val.Float64Val(math.E))
	mod.Dict.Set(val.InternString("tau"), val.Float64Val(2*math.Pi))
	mod.Dict.Set(val.InternString("inf"), val.Float64Val(math.Inf(1)))
	mod.Dict.Set(val.InternString("infj"), val.NewComplexVal(0.0, math.Inf(1)))
	mod.Dict.Set(val.InternString("nan"), val.Float64Val(math.NaN()))
	mod.Dict.Set(val.InternString("nanj"), val.NewComplexVal(0.0, math.NaN()))

	registerUnaryComplex := func(name string, fn func(*val.ExecContext, complex128) (complex128, bool)) {
		mod.Dict.Set(val.InternString(name), val.NewBuiltinFuncVal(name, func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if !cmathCheckNoKw(ctx, name, kwnames) {
				return val.NoneVal()
			}
			if len(args) != 1 {
				cmathTypeError(ctx, "cmath."+name+"() takes exactly one argument")
				return val.NoneVal()
			}
			z, ok := cmathToComplex(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			r, ok := fn(ctx, z)
			if !ok {
				return val.NoneVal()
			}
			return val.NewComplexVal(real(r), imag(r))
		}))
	}

	registerUnaryPredicate := func(name string, fn func(complex128) bool) {
		mod.Dict.Set(val.InternString(name), val.NewBuiltinFuncVal(name, func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if !cmathCheckNoKw(ctx, name, kwnames) {
				return val.NoneVal()
			}
			if len(args) != 1 {
				cmathTypeError(ctx, "cmath."+name+"() takes exactly one argument")
				return val.NoneVal()
			}
			z, ok := cmathToComplex(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			return val.BoolVal(fn(z))
		}))
	}

	registerUnaryComplex("acos", func(ctx *val.ExecContext, z complex128) (complex128, bool) { return cmathAcosImpl(ctx, z), true })
	registerUnaryComplex("acosh", func(ctx *val.ExecContext, z complex128) (complex128, bool) { return cmathAcoshImpl(ctx, z), true })
	registerUnaryComplex("asin", func(ctx *val.ExecContext, z complex128) (complex128, bool) { return cmathAsinImpl(ctx, z), true })
	registerUnaryComplex("asinh", func(ctx *val.ExecContext, z complex128) (complex128, bool) { return cmathAsinhImpl(ctx, z), true })
	registerUnaryComplex("atan", cmathAtanImpl)
	registerUnaryComplex("atanh", cmathAtanhImpl)
	registerUnaryComplex("cos", cmathCosImpl)
	registerUnaryComplex("cosh", cmathCoshImpl)
	registerUnaryComplex("exp", cmathExpImpl)
	registerUnaryComplex("log10", cmathLog10Impl)
	registerUnaryComplex("sin", cmathSinImpl)
	registerUnaryComplex("sinh", cmathSinhImpl)
	registerUnaryComplex("sqrt", func(_ *val.ExecContext, z complex128) (complex128, bool) { return cmathSqrtImpl(z), true })
	registerUnaryComplex("tan", cmathTanImpl)
	registerUnaryComplex("tanh", cmathTanhImpl)

	registerUnaryPredicate("isfinite", func(z complex128) bool {
		return cmathIsFiniteFloat(real(z)) && cmathIsFiniteFloat(imag(z))
	})
	registerUnaryPredicate("isinf", func(z complex128) bool {
		return math.IsInf(real(z), 0) || math.IsInf(imag(z), 0)
	})
	registerUnaryPredicate("isnan", func(z complex128) bool {
		return math.IsNaN(real(z)) || math.IsNaN(imag(z))
	})

	mod.Dict.Set(val.InternString("phase"), val.NewBuiltinFuncVal("phase", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !cmathCheckNoKw(ctx, "phase", kwnames) {
			return val.NoneVal()
		}
		if len(args) != 1 {
			cmathTypeError(ctx, "cmath.phase() takes exactly one argument")
			return val.NoneVal()
		}
		z, ok := cmathToComplex(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		return val.Float64Val(math.Atan2(imag(z), real(z)))
	}))

	mod.Dict.Set(val.InternString("polar"), val.NewBuiltinFuncVal("polar", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !cmathCheckNoKw(ctx, "polar", kwnames) {
			return val.NoneVal()
		}
		if len(args) != 1 {
			cmathTypeError(ctx, "cmath.polar() takes exactly one argument")
			return val.NoneVal()
		}
		z, ok := cmathToComplex(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		r, phi, ok := cmathPolarImpl(ctx, z)
		if !ok {
			return val.NoneVal()
		}
		return val.NewTupleVal(val.Float64Val(r), val.Float64Val(phi))
	}))

	mod.Dict.Set(val.InternString("rect"), val.NewBuiltinFuncVal("rect", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !cmathCheckNoKw(ctx, "rect", kwnames) {
			return val.NoneVal()
		}
		if len(args) != 2 {
			cmathTypeError(ctx, "cmath.rect() takes exactly 2 arguments")
			return val.NoneVal()
		}
		r, ok := cmathToFloat(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		phi, ok := cmathToFloat(ctx, args[1])
		if !ok {
			return val.NoneVal()
		}
		res, ok := cmathRectImpl(ctx, r, phi)
		if !ok {
			return val.NoneVal()
		}
		return val.NewComplexVal(real(res), imag(res))
	}))

	mod.Dict.Set(val.InternString("log"), val.NewBuiltinFuncVal("log", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if !cmathCheckNoKw(ctx, "log", kwnames) {
			return val.NoneVal()
		}
		if len(args) < 1 || len(args) > 2 {
			cmathTypeError(ctx, "log expected at least 1 argument")
			return val.NoneVal()
		}
		z, ok := cmathToComplex(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if len(args) == 1 {
			res, ok := cmathLogImpl(ctx, z)
			if !ok {
				return val.NoneVal()
			}
			return val.NewComplexVal(real(res), imag(res))
		}
		base, ok := cmathToComplex(ctx, args[1])
		if !ok {
			return val.NoneVal()
		}
		res, ok := cmathLogBaseImpl(ctx, z, base)
		if !ok {
			return val.NoneVal()
		}
		return val.NewComplexVal(real(res), imag(res))
	}))

	mod.Dict.Set(val.InternString("isclose"), val.NewBuiltinFuncVal("isclose", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
		nkw := len(kwnames)
		if len(args) < nkw {
			cmathTypeError(ctx, "isclose() missing required positional arguments")
			return val.NoneVal()
		}
		pos := args[:len(args)-nkw]
		if len(pos) != 2 {
			cmathTypeError(ctx, "isclose() takes 2 positional arguments")
			return val.NoneVal()
		}
		a, ok := cmathToComplex(ctx, pos[0])
		if !ok {
			return val.NoneVal()
		}
		b, ok := cmathToComplex(ctx, pos[1])
		if !ok {
			return val.NoneVal()
		}
		relTol := 1e-09
		absTol := 0.0
		for i, kw := range kwnames {
			kv := args[len(pos)+i]
			switch kw.AsString() {
			case "rel_tol":
				f, ok := cmathToFloat(ctx, kv)
				if !ok {
					return val.NoneVal()
				}
				relTol = f
			case "abs_tol":
				f, ok := cmathToFloat(ctx, kv)
				if !ok {
					return val.NoneVal()
				}
				absTol = f
			default:
				cmathTypeError(ctx, "'"+kw.AsString()+"' is an invalid keyword argument for isclose()")
				return val.NoneVal()
			}
		}
		if relTol < 0.0 || absTol < 0.0 {
			cmathValueError(ctx, "tolerances must be non-negative")
			return val.NoneVal()
		}
		if a == b {
			return val.BoolVal(true)
		}
		if math.IsInf(real(a), 0) || math.IsInf(imag(a), 0) || math.IsInf(real(b), 0) || math.IsInf(imag(b), 0) {
			return val.BoolVal(false)
		}
		if math.IsNaN(real(a)) || math.IsNaN(imag(a)) || math.IsNaN(real(b)) || math.IsNaN(imag(b)) {
			return val.BoolVal(false)
		}
		diff := cmplx.Abs(b - a)
		limit := math.Max(relTol*math.Max(cmplx.Abs(a), cmplx.Abs(b)), absTol)
		return val.BoolVal(diff <= limit)
	}))

	return modVal
}
