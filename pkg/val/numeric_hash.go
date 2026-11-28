package val

import (
	"math"
	"math/big"
	"math/bits"
	"slices"
)

// CPython 3.15.2 64-bit numeric hash constants (matching sys.hash_info).
const (
	PyHashBits          = 61
	PyHashModulus       = (uint64(1) << PyHashBits) - 1 // 2305843009213693951
	pyHashModulusSigned = int64(PyHashModulus)
	PyHashInf           = int64(314159)
	PyHashImag          = uint64(1000003)
)

// HashInt64 computes CPython's 64-bit signed hash for an int64 value.
// Fast path handles |n| < 2**61 - 1 inline; larger magnitudes delegate to
// hashInt64Reduce to keep callers compact.
func HashInt64(n int64) int64 {
	if n > -pyHashModulusSigned && n < pyHashModulusSigned {
		if n == -1 {
			return -2
		}
		return n
	}
	return hashInt64Reduce(n)
}

//go:noinline
func hashInt64Reduce(n int64) int64 {
	var u uint64
	if n < 0 {
		u = uint64(-n)
	} else {
		u = uint64(n)
	}
	u = (u & PyHashModulus) + (u >> PyHashBits)
	if u >= PyHashModulus {
		u -= PyHashModulus
	}
	h := int64(u)
	if n < 0 {
		h = -h
	}
	if h == -1 {
		return -2
	}
	return h
}

// HashBigInt computes CPython's 64-bit signed hash for an arbitrary-precision
// integer modulo 2**61 - 1 with zero heap allocations.
//
//go:noinline
func HashBigInt(bi *big.Int) int64 {
	if bi == nil || bi.Sign() == 0 {
		return 0
	}
	words := bi.Bits()
	var rem uint64
	if bits.UintSize == 64 {
		for _, word := range slices.Backward(words) {
			// Invariant: rem < PyHashModulus < 2^61, so rem << 3 < 2^64.
			rem <<= 3
			rem = (rem & PyHashModulus) + (rem >> PyHashBits)
			w := uint64(word)
			wMod := (w & PyHashModulus) + (w >> PyHashBits)
			rem += wMod
			rem = (rem & PyHashModulus) + (rem >> PyHashBits)
			if rem >= PyHashModulus {
				rem -= PyHashModulus
			}
		}
	} else {
		for _, word := range slices.Backward(words) {
			rem = ((rem << 32) & PyHashModulus) + (rem >> 29) + uint64(word)
			rem = (rem & PyHashModulus) + (rem >> PyHashBits)
			if rem >= PyHashModulus {
				rem -= PyHashModulus
			}
		}
	}
	h := int64(rem)
	if bi.Sign() < 0 {
		h = -h
	}
	if h == -1 {
		return -2
	}
	return h
}

// HashDouble implements CPython's _Py_HashDouble for 64-bit IEEE-754 floats.
// For NaN, returns 0 (matching sys.hash_info.nan) because Fython represents
// float64 as an inline unboxed Value without a per-instance heap address.
//
//go:noinline
func HashDouble(v float64) int64 {
	if math.IsInf(v, 0) {
		if v > 0 {
			return PyHashInf
		}
		return -PyHashInf
	}
	if math.IsNaN(v) {
		return 0
	}
	sign := int64(1)
	if v < 0 {
		sign = -1
		v = -v
	}
	if v == 0 {
		return 0
	}
	m, e := math.Frexp(v)
	var x uint64
	for m != 0 {
		x = ((x << 28) & PyHashModulus) | (x >> (PyHashBits - 28))
		m *= 268435456.0 // 2^28
		e -= 28
		y := uint64(m)
		m -= float64(y)
		x += y
		if x >= PyHashModulus {
			x -= PyHashModulus
		}
	}
	if e >= 0 {
		e %= PyHashBits
	} else {
		e = PyHashBits - 1 - ((-1 - e) % PyHashBits)
	}
	x = ((x << uint(e)) & PyHashModulus) | (x >> uint(PyHashBits-e))
	h := int64(x) * sign
	if h == -1 {
		return -2
	}
	return h
}

// HashComplex implements CPython's complex_hash using _PyHASH_IMAG = 1000003
// and 64-bit wrapping unsigned arithmetic.
//
//go:noinline
func HashComplex(r, i float64) int64 {
	hr := HashDouble(r)
	if i == 0 {
		return hr
	}
	hi := HashDouble(i)
	h := int64(uint64(hr) + PyHashImag*uint64(hi))
	if h == -1 {
		return -2
	}
	return h
}
