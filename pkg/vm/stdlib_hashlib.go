package vm

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash"
	"strings"
	"sync"

	"github.com/servusdei2018/fython/pkg/val"
)

var (
	hashlibOnce                   sync.Once
	hashType                      *val.PyType
	hmacType                      *val.PyType
	unsupportedDigestmodErrorType *val.PyType
)

type hashConstructor func() hash.Hash

type hashAlgorithmInfo struct {
	name        string
	constructor hashConstructor
	digestSize  int
	blockSize   int
}

var supportedHashAlgorithms = map[string]hashAlgorithmInfo{
	"md5": {
		name:        "md5",
		constructor: md5.New,
		digestSize:  16,
		blockSize:   64,
	},
	"sha1": {
		name:        "sha1",
		constructor: sha1.New,
		digestSize:  20,
		blockSize:   64,
	},
	"sha224": {
		name:        "sha224",
		constructor: sha256.New224,
		digestSize:  28,
		blockSize:   64,
	},
	"sha256": {
		name:        "sha256",
		constructor: sha256.New,
		digestSize:  32,
		blockSize:   64,
	},
	"sha384": {
		name:        "sha384",
		constructor: sha512.New384,
		digestSize:  48,
		blockSize:   128,
	},
	"sha512": {
		name:        "sha512",
		constructor: sha512.New,
		digestSize:  64,
		blockSize:   128,
	},
	"sha3_224": {
		name:        "sha3_224",
		constructor: func() hash.Hash { return sha3.New224() },
		digestSize:  28,
		blockSize:   144,
	},
	"sha3_256": {
		name:        "sha3_256",
		constructor: func() hash.Hash { return sha3.New256() },
		digestSize:  32,
		blockSize:   136,
	},
	"sha3_384": {
		name:        "sha3_384",
		constructor: func() hash.Hash { return sha3.New384() },
		digestSize:  48,
		blockSize:   104,
	},
	"sha3_512": {
		name:        "sha3_512",
		constructor: func() hash.Hash { return sha3.New512() },
		digestSize:  64,
		blockSize:   72,
	},
	"shake_128": {
		name:        "shake_128",
		constructor: nil,
		digestSize:  0,
		blockSize:   168,
	},
	"shake_256": {
		name:        "shake_256",
		constructor: nil,
		digestSize:  0,
		blockSize:   136,
	},
}

func normalizeHashName(name string) string {
	lower := strings.ToLower(name)
	lower = strings.ReplaceAll(lower, "-", "")
	lower = strings.ReplaceAll(lower, "_", "")
	switch lower {
	case "md5":
		return "md5"
	case "sha1":
		return "sha1"
	case "sha224":
		return "sha224"
	case "sha256":
		return "sha256"
	case "sha384":
		return "sha384"
	case "sha512":
		return "sha512"
	case "sha3224":
		return "sha3_224"
	case "sha3256":
		return "sha3_256"
	case "sha3384":
		return "sha3_384"
	case "sha3512":
		return "sha3_512"
	case "shake128":
		return "shake_128"
	case "shake256":
		return "shake_256"
	}
	return lower
}

type pyHash struct {
	inst   val.PyInstance
	info   hashAlgorithmInfo
	h      hash.Hash
	shake  *sha3.SHAKE
	chunks [][]byte
}

func (ph *pyHash) write(p []byte) {
	if ph.shake != nil {
		ph.shake.Write(p)
		return
	}
	ph.h.Write(p)
}

func newHashVal(info hashAlgorithmInfo, initialData []byte) val.Value {
	initHashlibTypes()
	ph := &pyHash{
		inst: val.PyInstance{
			Header: val.ObjectHeader{Kind: val.KindInstance, Type: hashType},
			Shape:  hashType.RootShape,
		},
		info: info,
	}
	switch info.name {
	case "shake_128":
		ph.shake = sha3.NewSHAKE128()
	case "shake_256":
		ph.shake = sha3.NewSHAKE256()
	default:
		ph.h = info.constructor()
	}
	if len(initialData) > 0 {
		dataCopy := make([]byte, len(initialData))
		copy(dataCopy, initialData)
		ph.write(dataCopy)
		ph.chunks = [][]byte{dataCopy}
	}
	return val.ObjectVal(&ph.inst.Header)
}

type pyHmac struct {
	inst   val.PyInstance
	info   hashAlgorithmInfo
	key    []byte
	h      hash.Hash
	chunks [][]byte
}

func newHmacVal(info hashAlgorithmInfo, key, initialData []byte) val.Value {
	initHashlibTypes()
	keyCopy := make([]byte, len(key))
	copy(keyCopy, key)
	ph := &pyHmac{
		inst: val.PyInstance{
			Header: val.ObjectHeader{Kind: val.KindInstance, Type: hmacType},
			Shape:  hmacType.RootShape,
		},
		info: info,
		key:  keyCopy,
		h:    hmac.New(info.constructor, keyCopy),
	}
	if len(initialData) > 0 {
		dataCopy := make([]byte, len(initialData))
		copy(dataCopy, initialData)
		ph.h.Write(dataCopy)
		ph.chunks = [][]byte{dataCopy}
	}
	return val.ObjectVal(&ph.inst.Header)
}

func initHashlibTypes() {
	hashlibOnce.Do(func() {
		unsupportedDigestmodErrorType = val.MustNewType("UnsupportedDigestmodError", []*val.PyType{val.ValueErrorType}, nil)
		unsupportedDigestmodErrorType.Dict.Set(val.InternString("__module__"), val.InternString("_hashlib"))

		hashType = val.MustNewType("HASH", []*val.PyType{val.ObjectType}, nil)
		hashType.Dict.Set(val.InternString("__module__"), val.InternString("_hashlib"))

		hashType.Slots.TpGetAttr = func(ctx *val.ExecContext, obj, name val.Value) val.Value {
			ph := (*pyHash)(val.AsPointer(obj))
			switch name.AsString() {
			case "name":
				return val.InternString(ph.info.name)
			case "digest_size":
				return val.Int64Val(int64(ph.info.digestSize))
			case "block_size":
				return val.Int64Val(int64(ph.info.blockSize))
			}
			return val.ObjectGetAttr(ctx, obj, name)
		}

		hashType.Dict.Set(val.InternString("update"), val.NewBuiltinFuncVal("update", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "update() takes 1 positional argument"))
				return val.NoneVal()
			}
			ph := (*pyHash)(val.AsPointer(args[0]))
			data, ok := getBytesFromValue(args[1])
			if !ok {
				ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
				return val.NoneVal()
			}
			dataCopy := make([]byte, len(data))
			copy(dataCopy, data)
			ph.write(dataCopy)
			ph.chunks = append(ph.chunks, dataCopy)
			return val.NoneVal()
		}))

		hashType.Dict.Set(val.InternString("digest"), val.NewBuiltinFuncVal("digest", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "digest() takes no arguments"))
				return val.NoneVal()
			}
			ph := (*pyHash)(val.AsPointer(args[0]))
			if ph.shake != nil {
				if len(args) < 2 || !args[1].IsInt64() {
					ctx.Raise(val.NewException(val.TypeErrorType, "digest() missing required argument 'length' (pos 1)"))
					return val.NoneVal()
				}
				n := int(args[1].AsInt64())
				if n < 0 {
					ctx.Raise(val.NewException(val.ValueErrorType, "length must be non-negative"))
					return val.NoneVal()
				}
				sh := *ph.shake
				res := make([]byte, n)
				sh.Read(res)
				return val.NewBytesVal(res)
			}
			res := ph.h.Sum(nil)
			return val.NewBytesVal(res)
		}))

		hashType.Dict.Set(val.InternString("hexdigest"), val.NewBuiltinFuncVal("hexdigest", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "hexdigest() takes no arguments"))
				return val.NoneVal()
			}
			ph := (*pyHash)(val.AsPointer(args[0]))
			if ph.shake != nil {
				if len(args) < 2 || !args[1].IsInt64() {
					ctx.Raise(val.NewException(val.TypeErrorType, "hexdigest() missing required argument 'length' (pos 1)"))
					return val.NoneVal()
				}
				n := int(args[1].AsInt64())
				if n < 0 {
					ctx.Raise(val.NewException(val.ValueErrorType, "length must be non-negative"))
					return val.NoneVal()
				}
				sh := *ph.shake
				res := make([]byte, n)
				sh.Read(res)
				return val.NewStringVal(hex.EncodeToString(res))
			}
			res := ph.h.Sum(nil)
			return val.NewStringVal(hex.EncodeToString(res))
		}))

		hashType.Dict.Set(val.InternString("copy"), val.NewBuiltinFuncVal("copy", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "copy() takes no arguments"))
				return val.NoneVal()
			}
			ph := (*pyHash)(val.AsPointer(args[0]))
			clone := newHashVal(ph.info, nil)
			clonePh := (*pyHash)(val.AsPointer(clone))
			for _, chunk := range ph.chunks {
				chunkCopy := make([]byte, len(chunk))
				copy(chunkCopy, chunk)
				clonePh.write(chunkCopy)
				clonePh.chunks = append(clonePh.chunks, chunkCopy)
			}
			return clone
		}))

		// HMAC Type
		hmacType = val.MustNewType("HMAC", []*val.PyType{val.ObjectType}, nil)
		hmacType.Dict.Set(val.InternString("__module__"), val.InternString("_hashlib"))

		hmacType.Slots.TpGetAttr = func(ctx *val.ExecContext, obj, name val.Value) val.Value {
			ph := (*pyHmac)(val.AsPointer(obj))
			switch name.AsString() {
			case "name":
				return val.InternString("hmac-" + ph.info.name)
			case "digest_size":
				return val.Int64Val(int64(ph.info.digestSize))
			case "block_size":
				return val.Int64Val(int64(ph.info.blockSize))
			}
			return val.ObjectGetAttr(ctx, obj, name)
		}

		hmacType.Dict.Set(val.InternString("update"), val.NewBuiltinFuncVal("update", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 2 {
				ctx.Raise(val.NewException(val.TypeErrorType, "update() takes 1 positional argument"))
				return val.NoneVal()
			}
			ph := (*pyHmac)(val.AsPointer(args[0]))
			data, ok := getBytesFromValue(args[1])
			if !ok {
				ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
				return val.NoneVal()
			}
			dataCopy := make([]byte, len(data))
			copy(dataCopy, data)
			ph.h.Write(dataCopy)
			ph.chunks = append(ph.chunks, dataCopy)
			return val.NoneVal()
		}))

		hmacType.Dict.Set(val.InternString("digest"), val.NewBuiltinFuncVal("digest", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "digest() takes no arguments"))
				return val.NoneVal()
			}
			ph := (*pyHmac)(val.AsPointer(args[0]))
			res := ph.h.Sum(nil)
			return val.NewBytesVal(res)
		}))

		hmacType.Dict.Set(val.InternString("hexdigest"), val.NewBuiltinFuncVal("hexdigest", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "hexdigest() takes no arguments"))
				return val.NoneVal()
			}
			ph := (*pyHmac)(val.AsPointer(args[0]))
			res := ph.h.Sum(nil)
			return val.NewStringVal(hex.EncodeToString(res))
		}))

		hmacType.Dict.Set(val.InternString("copy"), val.NewBuiltinFuncVal("copy", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "copy() takes no arguments"))
				return val.NoneVal()
			}
			ph := (*pyHmac)(val.AsPointer(args[0]))
			clone := newHmacVal(ph.info, ph.key, nil)
			clonePh := (*pyHmac)(val.AsPointer(clone))
			for _, chunk := range ph.chunks {
				chunkCopy := make([]byte, len(chunk))
				copy(chunkCopy, chunk)
				clonePh.h.Write(chunkCopy)
				clonePh.chunks = append(clonePh.chunks, chunkCopy)
			}
			return clone
		}))
	})
}

func (e *Engine) createHashlibModule() val.Value {
	initHashlibTypes()
	modVal := val.NewModuleVal("_hashlib", "Accelerated hashing module")
	mod := modVal.AsModule()

	mod.Dict.Set(val.InternString("HASH"), val.TypeVal(hashType))
	mod.Dict.Set(val.InternString("HMAC"), val.TypeVal(hmacType))
	mod.Dict.Set(val.InternString("UnsupportedDigestmodError"), val.TypeVal(unsupportedDigestmodErrorType))

	methNames := []val.Value{
		val.InternString("md5"), val.InternString("MD5"),
		val.InternString("sha1"), val.InternString("SHA1"),
		val.InternString("sha224"), val.InternString("SHA224"),
		val.InternString("sha256"), val.InternString("SHA256"),
		val.InternString("sha384"), val.InternString("SHA384"),
		val.InternString("sha512"), val.InternString("SHA512"),
		val.InternString("sha3_224"), val.InternString("sha3_256"),
		val.InternString("sha3_384"), val.InternString("sha3_512"),
	}
	mod.Dict.Set(val.InternString("openssl_md_meth_names"), val.NewSetVal(methNames...))

	set := func(name string, fn val.VectorcallFunc) {
		mod.Dict.Set(val.InternString(name), val.NewModuleFuncVal(name, fn))
	}

	createNamedHashFunc := func(name string, info hashAlgorithmInfo) val.VectorcallFunc {
		return func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			pa := posArgs(args, kwnames)
			var data []byte
			if len(pa) > 0 && !pa[0].IsNone() {
				b, ok := getBytesFromValue(pa[0])
				if !ok {
					ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
					return val.NoneVal()
				}
				data = b
			}
			return newHashVal(info, data)
		}
	}

	for name, info := range supportedHashAlgorithms {
		set("openssl_"+name, createNamedHashFunc(name, info))
	}

	// new(name, data=b'', *, usedforsecurity=True)
	set("new", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "new() takes at least 1 argument"))
			return val.NoneVal()
		}
		if !pa[0].IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "new() argument 'name' must be str, not"+pa[0].Type().Name))
			return val.NoneVal()
		}
		norm := normalizeHashName(pa[0].AsString())
		info, ok := supportedHashAlgorithms[norm]
		if !ok {
			ctx.Raise(val.NewException(val.ValueErrorType, "unsupported hash algorithm"+pa[0].AsString()))
			return val.NoneVal()
		}
		var data []byte
		if len(pa) > 1 && !pa[1].IsNone() {
			b, ok := getBytesFromValue(pa[1])
			if !ok {
				ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
				return val.NoneVal()
			}
			data = b
		}
		return newHashVal(info, data)
	})

	// compare_digest(a, b)
	set("compare_digest", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "compare_digest() takes exactly 2 arguments"))
			return val.NoneVal()
		}
		a, b := pa[0], pa[1]
		if a.IsAnyString() && b.IsAnyString() {
			sa, sb := a.AsString(), b.AsString()
			return val.BoolVal(subtle.ConstantTimeCompare([]byte(sa), []byte(sb)) == 1)
		}
		ba, aOk := getBytesFromValue(a)
		bb, bOk := getBytesFromValue(b)
		if aOk && bOk {
			return val.BoolVal(subtle.ConstantTimeCompare(ba, bb) == 1)
		}
		ctx.Raise(val.NewException(val.TypeErrorType, fmt.Sprintf("unsupported operand types(s) or combination of types for compare_digest(): '%s' and '%s'", a.Type().Name, b.Type().Name)))
		return val.NoneVal()
	})

	// hmac_digest(key, msg, digest)
	set("hmac_digest", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 3 {
			ctx.Raise(val.NewException(val.TypeErrorType, "hmac_digest() takes exactly 3 arguments"))
			return val.NoneVal()
		}
		key, ok := getBytesFromValue(pa[0])
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "key must be bytes-like"))
			return val.NoneVal()
		}
		msg, ok := getBytesFromValue(pa[1])
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "msg must be bytes-like"))
			return val.NoneVal()
		}
		var algName string
		switch {
		case pa[2].IsAnyString():
			algName = pa[2].AsString()
		case pa[2].IsBuiltinFunc():
			algName = pa[2].AsBuiltinFunc().Name
			algName = strings.TrimPrefix(algName, "openssl_")
		default:
			algName = pa[2].Type().Name
		}
		norm := normalizeHashName(algName)
		info, exists := supportedHashAlgorithms[norm]
		if !exists {
			exc := val.NewException(unsupportedDigestmodErrorType, "Unsupported digestmod "+algName)
			ctx.Raise(exc)
			return val.NoneVal()
		}
		mac := hmac.New(info.constructor, key)
		mac.Write(msg)
		return val.NewBytesVal(mac.Sum(nil))
	})

	// hmac_new(key, msg=None, digestmod=None)
	set("hmac_new", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "hmac_new() takes at least 1 argument"))
			return val.NoneVal()
		}
		key, ok := getBytesFromValue(pa[0])
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "key must be bytes-like"))
			return val.NoneVal()
		}
		var msg []byte
		if len(pa) > 1 && !pa[1].IsNone() {
			b, ok := getBytesFromValue(pa[1])
			if !ok {
				ctx.Raise(val.NewException(val.TypeErrorType, "msg must be bytes-like"))
				return val.NoneVal()
			}
			msg = b
		}
		var dmodVal val.Value
		if v, ok := kwArg(args, kwnames, "digestmod"); ok {
			dmodVal = v
		} else if len(pa) > 2 {
			dmodVal = pa[2]
		}
		var algName string
		switch {
		case dmodVal.IsAnyString():
			algName = dmodVal.AsString()
		case dmodVal.IsBuiltinFunc():
			algName = dmodVal.AsBuiltinFunc().Name
			algName = strings.TrimPrefix(algName, "openssl_")
		default:
			algName = dmodVal.Type().Name
		}
		norm := normalizeHashName(algName)
		info, exists := supportedHashAlgorithms[norm]
		if !exists {
			exc := val.NewException(unsupportedDigestmodErrorType, "Unsupported digestmod "+algName)
			ctx.Raise(exc)
			return val.NoneVal()
		}
		return newHmacVal(info, key, msg)
	})

	// pbkdf2_hmac(hash_name, password, salt, iterations, dklen=None)
	set("pbkdf2_hmac", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 4 {
			ctx.Raise(val.NewException(val.TypeErrorType, "pbkdf2_hmac() takes at least 4 arguments"))
			return val.NoneVal()
		}
		if !pa[0].IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "hash_name must be a string"))
			return val.NoneVal()
		}
		norm := normalizeHashName(pa[0].AsString())
		info, ok := supportedHashAlgorithms[norm]
		if !ok {
			ctx.Raise(val.NewException(val.ValueErrorType, "unsupported hash algorithm"+pa[0].AsString()))
			return val.NoneVal()
		}
		password, ok := getBytesFromValue(pa[1])
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "password must be bytes-like"))
			return val.NoneVal()
		}
		salt, ok := getBytesFromValue(pa[2])
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "salt must be bytes-like"))
			return val.NoneVal()
		}
		if !pa[3].IsInt64() {
			ctx.Raise(val.NewException(val.TypeErrorType, "iterations must be an integer"))
			return val.NoneVal()
		}
		iter := int(pa[3].AsInt64())
		if iter < 1 {
			ctx.Raise(val.NewException(val.ValueErrorType, "iterations must be positive"))
			return val.NoneVal()
		}
		dklen := info.digestSize
		if len(pa) > 4 && !pa[4].IsNone() {
			if !pa[4].IsInt64() {
				ctx.Raise(val.NewException(val.TypeErrorType, "dklen must be an integer"))
				return val.NoneVal()
			}
			dklen = int(pa[4].AsInt64())
			if dklen < 1 {
				ctx.Raise(val.NewException(val.ValueErrorType, "dklen must be positive"))
				return val.NoneVal()
			}
		} else if v, ok := kwArg(args, kwnames, "dklen"); ok && !v.IsNone() {
			if !v.IsInt64() {
				ctx.Raise(val.NewException(val.TypeErrorType, "dklen must be an integer"))
				return val.NoneVal()
			}
			dklen = int(v.AsInt64())
			if dklen < 1 {
				ctx.Raise(val.NewException(val.ValueErrorType, "dklen must be positive"))
				return val.NoneVal()
			}
		}

		// Standard PKCS#5 PBKDF2 implementation
		numBlocks := (dklen + info.digestSize - 1) / info.digestSize
		dk := make([]byte, 0, numBlocks*info.digestSize)
		u := make([]byte, info.digestSize)
		block := make([]byte, info.digestSize)

		for i := 1; i <= numBlocks; i++ {
			// U_1 = PRF(password, salt || INT_32_BE(i))
			mac := hmac.New(info.constructor, password)
			mac.Write(salt)
			var ibuf [4]byte
			binary.BigEndian.PutUint32(ibuf[:], uint32(i))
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

		return val.NewBytesVal(dk[:dklen])
	})

	// scrypt(password, *, salt, n, r, p, maxmem=0, dklen=64)
	set("scrypt", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		pa := posArgs(args, kwnames)
		if len(pa) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "scrypt() missing required argument 'password'"))
			return val.NoneVal()
		}
		if pa[0].IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "password must be bytes-like object"))
			return val.NoneVal()
		}
		password, ok := getBytesFromValue(pa[0])
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "password must be bytes-like object"))
			return val.NoneVal()
		}
		saltVal, hasSalt := kwArg(args, kwnames, "salt")
		if !hasSalt {
			if len(pa) > 1 {
				saltVal = pa[1]
			} else {
				ctx.Raise(val.NewException(val.TypeErrorType, "scrypt() missing required argument 'salt'"))
				return val.NoneVal()
			}
		}
		if saltVal.IsAnyString() {
			ctx.Raise(val.NewException(val.TypeErrorType, "salt must be bytes-like object"))
			return val.NoneVal()
		}
		salt, ok := getBytesFromValue(saltVal)
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "salt must be bytes-like object"))
			return val.NoneVal()
		}
		getInt := func(name string, pos int, def int) (int, bool) {
			if v, has := kwArg(args, kwnames, name); has {
				if !v.IsInt64() && !v.IsBool() {
					ctx.Raise(val.NewException(val.TypeErrorType, name+" must be an integer"))
					return 0, false
				}
				return int(v.AsInt64()), true
			}
			if len(pa) > pos {
				v := pa[pos]
				if !v.IsInt64() && !v.IsBool() {
					ctx.Raise(val.NewException(val.TypeErrorType, name+" must be an integer"))
					return 0, false
				}
				return int(v.AsInt64()), true
			}
			if def < 0 {
				ctx.Raise(val.NewException(val.TypeErrorType, "scrypt() missing required argument '"+name+"'"))
				return 0, false
			}
			return def, true
		}
		n, ok := getInt("n", 2, -1)
		if !ok {
			return val.NoneVal()
		}
		r, ok := getInt("r", 3, -1)
		if !ok {
			return val.NoneVal()
		}
		p, ok := getInt("p", 4, -1)
		if !ok {
			return val.NoneVal()
		}
		maxmem, ok := getInt("maxmem", 5, 0)
		if !ok {
			return val.NoneVal()
		}
		dklen, ok := getInt("dklen", 6, 64)
		if !ok {
			return val.NoneVal()
		}
		if len(pa) > 7 {
			ctx.Raise(val.NewException(val.TypeErrorType, "scrypt() takes at most 7 positional arguments"))
			return val.NoneVal()
		}
		params, err := scryptValidate(n, r, p, dklen, maxmem)
		if err != nil {
			ctx.Raise(val.NewException(val.ValueErrorType, err.Error()))
			return val.NoneVal()
		}
		return val.NewBytesVal(scryptDeriveKey(password, salt, params, dklen))
	})

	return modVal
}
