package vm

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
)

// scryptParams holds validated scrypt parameters.
type scryptParams struct {
	n, r, p int
}

func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	const hashLen = 32
	numBlocks := (keyLen + hashLen - 1) / hashLen
	dk := make([]byte, 0, numBlocks*hashLen)
	u := make([]byte, hashLen)
	block := make([]byte, hashLen)
	var ibuf [4]byte
	for blockIndex := 1; blockIndex <= numBlocks; blockIndex++ {
		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		binary.BigEndian.PutUint32(ibuf[:], uint32(blockIndex))
		mac.Write(ibuf[:])
		u = mac.Sum(u[:0])
		copy(block, u)
		for j := 2; j <= iter; j++ {
			mac.Reset()
			mac.Write(u)
			u = mac.Sum(u[:0])
			for k := range block {
				block[k] ^= u[k]
			}
		}
		dk = append(dk, block...)
	}
	return dk[:keyLen]
}

func salsa20EightXOR(tmp *[16]uint32, inp, out []uint32) {
	w0 := tmp[0] ^ inp[0]
	w1 := tmp[1] ^ inp[1]
	w2 := tmp[2] ^ inp[2]
	w3 := tmp[3] ^ inp[3]
	w4 := tmp[4] ^ inp[4]
	w5 := tmp[5] ^ inp[5]
	w6 := tmp[6] ^ inp[6]
	w7 := tmp[7] ^ inp[7]
	w8 := tmp[8] ^ inp[8]
	w9 := tmp[9] ^ inp[9]
	w10 := tmp[10] ^ inp[10]
	w11 := tmp[11] ^ inp[11]
	w12 := tmp[12] ^ inp[12]
	w13 := tmp[13] ^ inp[13]
	w14 := tmp[14] ^ inp[14]
	w15 := tmp[15] ^ inp[15]
	x0, x1, x2, x3 := w0, w1, w2, w3
	x4, x5, x6, x7 := w4, w5, w6, w7
	x8, x9, x10, x11 := w8, w9, w10, w11
	x12, x13, x14, x15 := w12, w13, w14, w15
	for i := 0; i < 8; i += 2 {
		x4 ^= rotl32(x0+x12, 7)
		x8 ^= rotl32(x4+x0, 9)
		x12 ^= rotl32(x8+x4, 13)
		x0 ^= rotl32(x12+x8, 18)

		x9 ^= rotl32(x5+x1, 7)
		x13 ^= rotl32(x9+x5, 9)
		x1 ^= rotl32(x13+x9, 13)
		x5 ^= rotl32(x1+x13, 18)

		x14 ^= rotl32(x10+x6, 7)
		x2 ^= rotl32(x14+x10, 9)
		x6 ^= rotl32(x2+x14, 13)
		x10 ^= rotl32(x6+x2, 18)

		x3 ^= rotl32(x15+x11, 7)
		x7 ^= rotl32(x3+x15, 9)
		x11 ^= rotl32(x7+x3, 13)
		x15 ^= rotl32(x11+x7, 18)

		x1 ^= rotl32(x0+x3, 7)
		x2 ^= rotl32(x1+x0, 9)
		x3 ^= rotl32(x2+x1, 13)
		x0 ^= rotl32(x3+x2, 18)

		x6 ^= rotl32(x5+x4, 7)
		x7 ^= rotl32(x6+x5, 9)
		x4 ^= rotl32(x7+x6, 13)
		x5 ^= rotl32(x4+x7, 18)

		x11 ^= rotl32(x10+x9, 7)
		x8 ^= rotl32(x11+x10, 9)
		x9 ^= rotl32(x8+x11, 13)
		x10 ^= rotl32(x9+x8, 18)

		x12 ^= rotl32(x15+x14, 7)
		x13 ^= rotl32(x12+x15, 9)
		x14 ^= rotl32(x13+x12, 13)
		x15 ^= rotl32(x14+x13, 18)
	}
	x0 += w0
	x1 += w1
	x2 += w2
	x3 += w3
	x4 += w4
	x5 += w5
	x6 += w6
	x7 += w7
	x8 += w8
	x9 += w9
	x10 += w10
	x11 += w11
	x12 += w12
	x13 += w13
	x14 += w14
	x15 += w15
	tmp[0], tmp[1], tmp[2], tmp[3] = x0, x1, x2, x3
	tmp[4], tmp[5], tmp[6], tmp[7] = x4, x5, x6, x7
	tmp[8], tmp[9], tmp[10], tmp[11] = x8, x9, x10, x11
	tmp[12], tmp[13], tmp[14], tmp[15] = x12, x13, x14, x15
	copy(out[:16], tmp[:])
}

func rotl32(v uint32, n uint) uint32 {
	return (v << n) | (v >> (32 - n))
}

func scryptBlockMix(tmp *[16]uint32, in, out []uint32, r int) {
	copy(tmp[:], in[(2*r-1)*16:])
	for i := 0; i < 2*r; i += 2 {
		salsa20EightXOR(tmp, in[i*16:], out[i*8:])
		salsa20EightXOR(tmp, in[i*16+16:], out[i*8+r*16:])
	}
}

func scryptSMix(b []byte, r, n int, v, xy []uint32) {
	blockWords := 32 * r
	x := xy[:blockWords]
	y := xy[blockWords:]
	var tmp [16]uint32
	j := 0
	for i := range blockWords {
		x[i] = binary.LittleEndian.Uint32(b[j:])
		j += 4
	}
	for i := 0; i < n; i += 2 {
		copy(v[i*blockWords:], x)
		scryptBlockMix(&tmp, x, y, r)
		copy(v[(i+1)*blockWords:], y)
		scryptBlockMix(&tmp, y, x, r)
	}
	for i := 0; i < n; i += 2 {
		j := int(x[blockWords-16]) & (n - 1)
		vj := v[j*blockWords:]
		for k := range blockWords {
			x[k] ^= vj[k]
		}
		scryptBlockMix(&tmp, x, y, r)
		j = int(y[blockWords-16]) & (n - 1)
		vj = v[j*blockWords:]
		for k := range blockWords {
			y[k] ^= vj[k]
		}
		scryptBlockMix(&tmp, y, x, r)
	}
	j = 0
	for _, word := range x {
		binary.LittleEndian.PutUint32(b[j:], word)
		j += 4
	}
}

func scryptValidate(n, r, p, dklen, maxmem int) (*scryptParams, error) {
	if n <= 1 || n&(n-1) != 0 {
		return nil, errors.New("n must be a power of 2")
	}
	if dklen < 1 || dklen > 0x7fffffff {
		return nil, errors.New("dklen must be at least 1 and at most 2147483647")
	}
	if r <= 0 || p <= 0 {
		return nil, errors.New("invalid parameter combination for n, r, p, and maxmem")
	}
	// OpenSSL rejects requests whose scratch memory exceeds maxmem.
	if maxmem < 0 {
		return nil, errors.New("invalid parameter combination for n, r, p, and maxmem")
	}
	if maxmem == 0 {
		maxmem = 32 * 1024 * 1024
	}
	need := int64(128) * int64(r) * (int64(n) + 2)
	if need > int64(maxmem) || int64(128)*int64(r)*int64(p) > int64(maxmem) {
		return nil, errors.New("[digital envelope routines] memory limit exceeded")
	}
	if int64(p)*128*int64(r) > 0x7fffffff {
		return nil, errors.New("invalid parameter combination for n, r, p, and maxmem")
	}
	return &scryptParams{n: n, r: r, p: p}, nil
}

func scryptDeriveKey(password, salt []byte, params *scryptParams, dklen int) []byte {
	r, n, p := params.r, params.n, params.p
	b := pbkdf2SHA256(password, salt, 1, p*128*r)
	v := make([]uint32, 32*n*r)
	xy := make([]uint32, 64*r)
	for i := range p {
		scryptSMix(b[i*128*r:(i+1)*128*r], r, n, v, xy)
	}
	return pbkdf2SHA256(password, b, 1, dklen)
}
