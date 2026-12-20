package vm

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

const (
	// FycMagic is the 4-byte magic signature for Fython bytecode files ("FYTH" in ASCII).
	FycMagic uint32 = 0x48545946
	// FycVersion is the current bytecode format version.
	FycVersion uint32 = 14
	// FycHeaderSize is the fixed size of the .fyc file header in bytes.
	FycHeaderSize = 64
)

// Constant serialization tags.
const (
	TagNone uint8 = iota
	TagFalse
	TagTrue
	TagInt64
	TagFloat64
	TagString
	TagTuple
	TagCode
	TagBytes
	TagComplex
	TagSet
	TagFrozenSet
	TagBigInt
)

// FycHeader represents the 64-byte deterministic header of a .fyc file.
type FycHeader struct {
	Magic           uint32
	Version         uint32
	Flags           uint32
	HeaderSize      uint32
	SourceSize      uint64
	SourceMTimeNano int64
	SourceHash      [32]byte
}

var (
	ErrInvalidFycMagic   = errors.New("fyc: invalid magic bytes (not a Fython bytecode file)")
	ErrUnsupportedFycVer = errors.New("fyc: unsupported bytecode format version")
	ErrCorruptFycData    = errors.New("fyc: unexpected EOF or corrupted bytecode data")
)

type stringCollector struct {
	indexMap map[string]uint32
	strings  []string
}

func newStringCollector() *stringCollector {
	return &stringCollector{
		indexMap: make(map[string]uint32),
		strings:  make([]string, 0, 32),
	}
}

func (sc *stringCollector) add(s string) uint32 {
	if idx, ok := sc.indexMap[s]; ok {
		return idx
	}
	idx := uint32(len(sc.strings))
	sc.indexMap[s] = idx
	sc.strings = append(sc.strings, s)
	return idx
}

func (sc *stringCollector) collectFromCodeObject(co *CodeObject) {
	if co == nil {
		return
	}
	sc.add(co.Name)
	sc.add(co.QualName)
	sc.add(co.FileName)

	for _, v := range co.ParamNames {
		sc.add(v.AsString())
	}
	for _, v := range co.VarNames {
		sc.add(v.AsString())
	}
	for _, v := range co.CellVars {
		sc.add(v.AsString())
	}
	for _, v := range co.FreeVars {
		sc.add(v.AsString())
	}

	sc.collectFromValue(co.Doc)

	for _, c := range co.Consts {
		sc.collectFromValue(c)
	}
}

func (sc *stringCollector) collectFromValue(v val.Value) {
	switch v.Kind() {
	case val.KindInlineStr, val.KindString:
		sc.add(v.AsString())
	case val.KindTuple:
		for _, item := range v.AsTuple().Items {
			sc.collectFromValue(item)
		}
	case val.KindSet:
		v.AsSet().ForEach(func(k val.Value) bool {
			sc.collectFromValue(k)
			return true
		})
	case val.KindBigInt:
		sc.add(v.AsBigInt().Val.String())
	case val.KindCode:
		sc.collectFromCodeObject(AsCodeObject(v))
	}
}

// SerializeCodeObject serializes a CodeObject tree and source file metadata into a deterministic .fyc byte slice.
func SerializeCodeObject(co *CodeObject, srcSize uint64, srcMTimeNano int64, srcHash [32]byte) ([]byte, error) {
	// 1. Collect all strings across the CodeObject tree into a deduplicated table
	sc := newStringCollector()
	sc.collectFromCodeObject(co)

	// Pre-calculate string table blob size
	totalBlobSize := 0
	for _, s := range sc.strings {
		totalBlobSize += len(s)
	}

	// 2. Encode header
	buf := make([]byte, 0, FycHeaderSize+len(sc.strings)*4+totalBlobSize+len(co.Code)*4+512)
	headerBytes := make([]byte, FycHeaderSize)
	binary.LittleEndian.PutUint32(headerBytes[0:4], FycMagic)
	binary.LittleEndian.PutUint32(headerBytes[4:8], FycVersion)
	binary.LittleEndian.PutUint32(headerBytes[8:12], 0) // Flags
	binary.LittleEndian.PutUint32(headerBytes[12:16], FycHeaderSize)
	binary.LittleEndian.PutUint64(headerBytes[16:24], srcSize)
	binary.LittleEndian.PutUint64(headerBytes[24:32], uint64(srcMTimeNano))
	copy(headerBytes[32:64], srcHash[:])
	buf = append(buf, headerBytes...)

	// 3. Encode string table
	var tmp4 [4]byte
	binary.LittleEndian.PutUint32(tmp4[:], uint32(len(sc.strings)))
	buf = append(buf, tmp4[:]...)

	binary.LittleEndian.PutUint32(tmp4[:], uint32(totalBlobSize))
	buf = append(buf, tmp4[:]...)

	for _, s := range sc.strings {
		binary.LittleEndian.PutUint32(tmp4[:], uint32(len(s)))
		buf = append(buf, tmp4[:]...)
	}
	for _, s := range sc.strings {
		buf = append(buf, s...)
	}

	// 4. Encode CodeObject tree
	buf = encodeCodeObject(buf, co, sc)
	return buf, nil
}

func encodeCodeObject(buf []byte, co *CodeObject, sc *stringCollector) []byte {
	var tmp4 [4]byte

	// Metadata
	nameIdx := sc.add(co.Name)
	binary.LittleEndian.PutUint32(tmp4[:], nameIdx)
	buf = append(buf, tmp4[:]...)

	qualNameIdx := sc.add(co.QualName)
	binary.LittleEndian.PutUint32(tmp4[:], qualNameIdx)
	buf = append(buf, tmp4[:]...)

	fileNameIdx := sc.add(co.FileName)
	binary.LittleEndian.PutUint32(tmp4[:], fileNameIdx)
	buf = append(buf, tmp4[:]...)

	binary.LittleEndian.PutUint32(tmp4[:], uint32(co.FirstLineNo))
	buf = append(buf, tmp4[:]...)

	binary.LittleEndian.PutUint32(tmp4[:], uint32(co.PosOnlyArgCount))
	buf = append(buf, tmp4[:]...)

	binary.LittleEndian.PutUint32(tmp4[:], uint32(co.KWOnlyArgCount))
	buf = append(buf, tmp4[:]...)

	binary.LittleEndian.PutUint32(tmp4[:], uint32(co.NumLocals))
	buf = append(buf, tmp4[:]...)

	binary.LittleEndian.PutUint32(tmp4[:], uint32(co.NumParams))
	buf = append(buf, tmp4[:]...)

	binary.LittleEndian.PutUint32(tmp4[:], uint32(co.MaxStackSize))
	buf = append(buf, tmp4[:]...)

	flags := co.Flags
	if co.IsGenerator {
		flags |= CO_GENERATOR
	}
	if co.IsCoroutine {
		flags |= CO_COROUTINE
	}
	if co.IsAsyncGenerator {
		flags |= CO_ASYNC_GENERATOR
	}
	binary.LittleEndian.PutUint32(tmp4[:], flags)
	buf = append(buf, tmp4[:]...)

	// Doc
	buf = encodeValue(buf, co.Doc, sc)

	// Instructions
	binary.LittleEndian.PutUint32(tmp4[:], uint32(len(co.Code)))
	buf = append(buf, tmp4[:]...)
	if len(co.Code) > 0 {
		rawCode := unsafe.Slice((*byte)(unsafe.Pointer(unsafe.SliceData(co.Code))), len(co.Code)*4)
		buf = append(buf, rawCode...)
	}

	// Constants
	binary.LittleEndian.PutUint32(tmp4[:], uint32(len(co.Consts)))
	buf = append(buf, tmp4[:]...)
	for _, c := range co.Consts {
		buf = encodeValue(buf, c, sc)
	}

	// ParamNames
	binary.LittleEndian.PutUint32(tmp4[:], uint32(len(co.ParamNames)))
	buf = append(buf, tmp4[:]...)
	for _, v := range co.ParamNames {
		binary.LittleEndian.PutUint32(tmp4[:], sc.add(v.AsString()))
		buf = append(buf, tmp4[:]...)
	}

	// VarNames
	binary.LittleEndian.PutUint32(tmp4[:], uint32(len(co.VarNames)))
	buf = append(buf, tmp4[:]...)
	for _, v := range co.VarNames {
		binary.LittleEndian.PutUint32(tmp4[:], sc.add(v.AsString()))
		buf = append(buf, tmp4[:]...)
	}

	// CellVars
	binary.LittleEndian.PutUint32(tmp4[:], uint32(len(co.CellVars)))
	buf = append(buf, tmp4[:]...)
	for _, v := range co.CellVars {
		binary.LittleEndian.PutUint32(tmp4[:], sc.add(v.AsString()))
		buf = append(buf, tmp4[:]...)
	}

	// FreeVars
	binary.LittleEndian.PutUint32(tmp4[:], uint32(len(co.FreeVars)))
	buf = append(buf, tmp4[:]...)
	for _, v := range co.FreeVars {
		binary.LittleEndian.PutUint32(tmp4[:], sc.add(v.AsString()))
		buf = append(buf, tmp4[:]...)
	}
	binary.LittleEndian.PutUint32(tmp4[:], uint32(co.DirectCaptureBase))
	buf = append(buf, tmp4[:]...)
	binary.LittleEndian.PutUint32(tmp4[:], uint32(co.DirectCaptureCount))
	buf = append(buf, tmp4[:]...)

	// ExceptionTable
	binary.LittleEndian.PutUint32(tmp4[:], uint32(len(co.ExceptionTable)))
	buf = append(buf, tmp4[:]...)
	for _, entry := range co.ExceptionTable {
		binary.LittleEndian.PutUint32(tmp4[:], uint32(entry.StartIP))
		buf = append(buf, tmp4[:]...)
		binary.LittleEndian.PutUint32(tmp4[:], uint32(entry.EndIP))
		buf = append(buf, tmp4[:]...)
		binary.LittleEndian.PutUint32(tmp4[:], uint32(entry.TargetIP))
		buf = append(buf, tmp4[:]...)
		binary.LittleEndian.PutUint32(tmp4[:], uint32(entry.TargetStackDepth))
		buf = append(buf, tmp4[:]...)
		pushByte := uint8(0)
		if entry.PushLasti {
			pushByte = 1
		}
		buf = append(buf, pushByte)
	}

	// LineSpans
	binary.LittleEndian.PutUint32(tmp4[:], uint32(len(co.LineSpans)))
	buf = append(buf, tmp4[:]...)
	for _, sp := range co.LineSpans {
		binary.LittleEndian.PutUint32(tmp4[:], sp.StartIP)
		buf = append(buf, tmp4[:]...)
		binary.LittleEndian.PutUint32(tmp4[:], sp.EndIP)
		buf = append(buf, tmp4[:]...)
		binary.LittleEndian.PutUint32(tmp4[:], sp.Line)
		buf = append(buf, tmp4[:]...)
		binary.LittleEndian.PutUint32(tmp4[:], sp.Col)
		buf = append(buf, tmp4[:]...)
	}

	return buf
}

func encodeValue(buf []byte, v val.Value, sc *stringCollector) []byte {
	var tmp4 [4]byte
	var tmp8 [8]byte

	switch v.Kind() {
	case val.KindNone:
		buf = append(buf, TagNone)

	case val.KindBool:
		if v.AsBool() {
			buf = append(buf, TagTrue)
		} else {
			buf = append(buf, TagFalse)
		}

	case val.KindInt64:
		buf = append(buf, TagInt64)
		binary.LittleEndian.PutUint64(tmp8[:], uint64(v.AsInt64()))
		buf = append(buf, tmp8[:]...)

	case val.KindBigInt:
		buf = append(buf, TagBigInt)
		strIdx := sc.add(v.AsBigInt().Val.String())
		binary.LittleEndian.PutUint32(tmp4[:], strIdx)
		buf = append(buf, tmp4[:]...)

	case val.KindFloat64:
		buf = append(buf, TagFloat64)
		binary.LittleEndian.PutUint64(tmp8[:], math.Float64bits(v.AsFloat64()))
		buf = append(buf, tmp8[:]...)

	case val.KindComplex:
		buf = append(buf, TagComplex)
		binary.LittleEndian.PutUint64(tmp8[:], math.Float64bits(v.AsComplex().Real))
		buf = append(buf, tmp8[:]...)
		binary.LittleEndian.PutUint64(tmp8[:], math.Float64bits(v.AsComplex().Imag))
		buf = append(buf, tmp8[:]...)

	case val.KindInlineStr, val.KindString:
		buf = append(buf, TagString)
		strIdx := sc.add(v.AsString())
		binary.LittleEndian.PutUint32(tmp4[:], strIdx)
		buf = append(buf, tmp4[:]...)

	case val.KindTuple:
		buf = append(buf, TagTuple)
		items := v.AsTuple().Items
		binary.LittleEndian.PutUint32(tmp4[:], uint32(len(items)))
		buf = append(buf, tmp4[:]...)
		for _, item := range items {
			buf = encodeValue(buf, item, sc)
		}

	case val.KindCode:
		buf = append(buf, TagCode)
		buf = encodeCodeObject(buf, AsCodeObject(v), sc)

	case val.KindBytes:
		buf = append(buf, TagBytes)
		data := v.AsBytes().Data
		binary.LittleEndian.PutUint32(tmp4[:], uint32(len(data)))
		buf = append(buf, tmp4[:]...)
		buf = append(buf, data...)

	case val.KindSet:
		if v.Type() == val.FrozenSetType {
			buf = append(buf, TagFrozenSet)
		} else {
			buf = append(buf, TagSet)
		}
		s := v.AsSet()
		binary.LittleEndian.PutUint32(tmp4[:], uint32(s.Len()))
		buf = append(buf, tmp4[:]...)
		s.ForEach(func(k val.Value) bool {
			buf = encodeValue(buf, k, sc)
			return true
		})

	default:
		// Fallback for sentinels
		buf = append(buf, TagNone)
	}
	return buf
}

// BinaryReader provides fast, allocation-free slice reading.
type binaryReader struct {
	data []byte
	pos  int
}

func (r *binaryReader) has(n int) bool {
	return r.pos+n <= len(r.data)
}

func (r *binaryReader) readUint8() (uint8, error) {
	if !r.has(1) {
		return 0, ErrCorruptFycData
	}
	b := r.data[r.pos]
	r.pos++
	return b, nil
}

func (r *binaryReader) readUint32() (uint32, error) {
	if !r.has(4) {
		return 0, ErrCorruptFycData
	}
	v := binary.LittleEndian.Uint32(r.data[r.pos : r.pos+4])
	r.pos += 4
	return v, nil
}

func (r *binaryReader) readUint64() (uint64, error) {
	if !r.has(8) {
		return 0, ErrCorruptFycData
	}
	v := binary.LittleEndian.Uint64(r.data[r.pos : r.pos+8])
	r.pos += 8
	return v, nil
}

func (r *binaryReader) readBytes(n int) ([]byte, error) {
	if !r.has(n) {
		return nil, ErrCorruptFycData
	}
	b := r.data[r.pos : r.pos+n]
	r.pos += n
	return b, nil
}

// DeserializeCodeObject deserializes a compiled CodeObject tree and FycHeader from a little-endian binary buffer.
func DeserializeCodeObject(data []byte) (*CodeObject, *FycHeader, error) {
	if len(data) < FycHeaderSize {
		return nil, nil, ErrCorruptFycData
	}

	magic := binary.LittleEndian.Uint32(data[0:4])
	if magic != FycMagic {
		return nil, nil, ErrInvalidFycMagic
	}

	version := binary.LittleEndian.Uint32(data[4:8])
	if version != FycVersion {
		return nil, nil, ErrUnsupportedFycVer
	}

	header := &FycHeader{
		Magic:           magic,
		Version:         version,
		Flags:           binary.LittleEndian.Uint32(data[8:12]),
		HeaderSize:      binary.LittleEndian.Uint32(data[12:16]),
		SourceSize:      binary.LittleEndian.Uint64(data[16:24]),
		SourceMTimeNano: int64(binary.LittleEndian.Uint64(data[24:32])),
	}
	copy(header.SourceHash[:], data[32:64])

	r := &binaryReader{data: data, pos: int(header.HeaderSize)}

	// 1. Read string table
	stringCount, err := r.readUint32()
	if err != nil {
		return nil, nil, err
	}
	totalBlobSize, err := r.readUint32()
	if err != nil {
		return nil, nil, err
	}

	lengthsBytes, err := r.readBytes(int(stringCount) * 4)
	if err != nil {
		return nil, nil, err
	}

	blob, err := r.readBytes(int(totalBlobSize))
	if err != nil {
		return nil, nil, err
	}

	// Bulk-intern all strings directly from byte slices (0 intermediate string allocations)
	stringTable := make([]val.Value, stringCount)
	blobOff := 0
	for i := range int(stringCount) {
		l := int(binary.LittleEndian.Uint32(lengthsBytes[i*4 : i*4+4]))
		if l < 0 || blobOff+l > len(blob) {
			return nil, nil, ErrCorruptFycData
		}
		stringTable[i] = val.InternBytes(blob[blobOff : blobOff+l])
		blobOff += l
	}

	// 2. Decode root CodeObject
	co, err := decodeCodeObject(r, stringTable)
	if err != nil {
		return nil, nil, err
	}

	return co, header, nil
}

func decodeCodeObject(r *binaryReader, stringTable []val.Value) (*CodeObject, error) {
	nameIdx, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	if int(nameIdx) >= len(stringTable) {
		return nil, ErrCorruptFycData
	}
	name := stringTable[nameIdx].AsString()

	qualNameIdx, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	if int(qualNameIdx) >= len(stringTable) {
		return nil, ErrCorruptFycData
	}
	qualName := stringTable[qualNameIdx].AsString()

	fileNameIdx, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	if int(fileNameIdx) >= len(stringTable) {
		return nil, ErrCorruptFycData
	}
	fileName := stringTable[fileNameIdx].AsString()

	firstLineNo, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	posOnlyArgCount, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	kwOnlyArgCount, err := r.readUint32()
	if err != nil {
		return nil, err
	}

	numLocals, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	numParams, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	maxStackSize, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	flags, err := r.readUint32()
	if err != nil {
		return nil, err
	}

	// Doc
	docVal, err := decodeValue(r, stringTable)
	if err != nil {
		return nil, err
	}

	// Instructions
	codeLen, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	codeBytes, err := r.readBytes(int(codeLen) * 4)
	if err != nil {
		return nil, err
	}
	code := make([]uint32, codeLen)
	if codeLen > 0 {
		copy(unsafe.Slice((*byte)(unsafe.Pointer(unsafe.SliceData(code))), int(codeLen)*4), codeBytes)
	}

	// Constants
	constsLen, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	consts := make([]val.Value, constsLen)
	for i := range constsLen {
		v, err := decodeValue(r, stringTable)
		if err != nil {
			return nil, err
		}
		consts[i] = v
	}

	// ParamNames
	paramLen, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	paramNames := make([]val.Value, paramLen)
	for i := range paramLen {
		idx, err := r.readUint32()
		if err != nil {
			return nil, err
		}
		if int(idx) >= len(stringTable) {
			return nil, ErrCorruptFycData
		}
		paramNames[i] = stringTable[idx]
	}

	// VarNames
	varLen, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	varNames := make([]val.Value, varLen)
	for i := range varLen {
		idx, err := r.readUint32()
		if err != nil {
			return nil, err
		}
		if int(idx) >= len(stringTable) {
			return nil, ErrCorruptFycData
		}
		varNames[i] = stringTable[idx]
	}

	// CellVars
	cellLen, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	cellVars := make([]val.Value, cellLen)
	for i := range cellLen {
		idx, err := r.readUint32()
		if err != nil {
			return nil, err
		}
		if int(idx) >= len(stringTable) {
			return nil, ErrCorruptFycData
		}
		cellVars[i] = stringTable[idx]
	}

	// FreeVars
	freeLen, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	freeVars := make([]val.Value, freeLen)
	for i := range freeLen {
		idx, err := r.readUint32()
		if err != nil {
			return nil, err
		}
		if int(idx) >= len(stringTable) {
			return nil, ErrCorruptFycData
		}
		freeVars[i] = stringTable[idx]
	}
	directCaptureBase, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	directCaptureCount, err := r.readUint32()
	if err != nil {
		return nil, err
	}

	// ExceptionTable
	excLen, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	var excTable []ExceptionEntry
	if excLen > 0 {
		excTable = make([]ExceptionEntry, excLen)
		for i := range excLen {
			sIP, err := r.readUint32()
			if err != nil {
				return nil, err
			}
			eIP, err := r.readUint32()
			if err != nil {
				return nil, err
			}
			tIP, err := r.readUint32()
			if err != nil {
				return nil, err
			}
			depth, err := r.readUint32()
			if err != nil {
				return nil, err
			}
			pushB, err := r.readUint8()
			if err != nil {
				return nil, err
			}
			excTable[i] = ExceptionEntry{
				StartIP:          int(sIP),
				EndIP:            int(eIP),
				TargetIP:         int(tIP),
				TargetStackDepth: int(depth),
				PushLasti:        pushB != 0,
			}
		}
	}

	// LineSpans
	lineSpansLen, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	var lineSpans []LineSpanEntry
	if lineSpansLen > 0 {
		lineSpans = make([]LineSpanEntry, lineSpansLen)
		for i := range lineSpansLen {
			sIP, err := r.readUint32()
			if err != nil {
				return nil, err
			}
			eIP, err := r.readUint32()
			if err != nil {
				return nil, err
			}
			line, err := r.readUint32()
			if err != nil {
				return nil, err
			}
			col, err := r.readUint32()
			if err != nil {
				return nil, err
			}
			lineSpans[i] = LineSpanEntry{
				StartIP: sIP,
				EndIP:   eIP,
				Line:    line,
				Col:     col,
			}
		}
	}

	co := &CodeObject{
		Name:               name,
		QualName:           qualName,
		FileName:           fileName,
		FirstLineNo:        int(firstLineNo),
		PosOnlyArgCount:    int(posOnlyArgCount),
		KWOnlyArgCount:     int(kwOnlyArgCount),
		Code:               code,
		Consts:             consts,
		ParamNames:         paramNames,
		VarNames:           varNames,
		CellVars:           cellVars,
		FreeVars:           freeVars,
		NumLocals:          int(numLocals),
		NumParams:          int(numParams),
		DirectCaptureBase:  int(directCaptureBase),
		DirectCaptureCount: int(directCaptureCount),
		MaxStackSize:       int(maxStackSize),
		Flags:              flags,
		Doc:                docVal,
		IsGenerator:        (flags & CO_GENERATOR) != 0,
		IsCoroutine:        (flags & CO_COROUTINE) != 0,
		IsAsyncGenerator:   (flags & CO_ASYNC_GENERATOR) != 0,
		ExceptionTable:     excTable,
		LineSpans:          lineSpans,
	}
	return co.Init(), nil
}

func decodeValue(r *binaryReader, stringTable []val.Value) (val.Value, error) {
	tag, err := r.readUint8()
	if err != nil {
		return val.NoneVal(), err
	}

	switch tag {
	case TagNone:
		return val.NoneVal(), nil

	case TagFalse:
		return val.BoolVal(false), nil

	case TagTrue:
		return val.BoolVal(true), nil

	case TagInt64:
		bits, err := r.readUint64()
		if err != nil {
			return val.NoneVal(), err
		}
		return val.Int64Val(int64(bits)), nil

	case TagFloat64:
		bits, err := r.readUint64()
		if err != nil {
			return val.NoneVal(), err
		}
		return val.Float64Val(math.Float64frombits(bits)), nil

	case TagComplex:
		re, err := r.readUint64()
		if err != nil {
			return val.NoneVal(), err
		}
		im, err := r.readUint64()
		if err != nil {
			return val.NoneVal(), err
		}
		return val.NewComplexVal(math.Float64frombits(re), math.Float64frombits(im)), nil

	case TagString:
		idx, err := r.readUint32()
		if err != nil {
			return val.NoneVal(), err
		}
		if int(idx) >= len(stringTable) {
			return val.NoneVal(), ErrCorruptFycData
		}
		return stringTable[idx], nil

	case TagTuple:
		count, err := r.readUint32()
		if err != nil {
			return val.NoneVal(), err
		}
		items := make([]val.Value, count)
		for i := range count {
			item, err := decodeValue(r, stringTable)
			if err != nil {
				return val.NoneVal(), err
			}
			items[i] = item
		}
		return val.NewTupleVal(items...), nil

	case TagCode:
		subCO, err := decodeCodeObject(r, stringTable)
		if err != nil {
			return val.NoneVal(), err
		}
		return NewCodeVal(subCO), nil

	case TagBytes:
		count, err := r.readUint32()
		if err != nil {
			return val.NoneVal(), err
		}
		data, err := r.readBytes(int(count))
		if err != nil {
			return val.NoneVal(), err
		}
		res := make([]byte, count)
		copy(res, data)
		return val.NewBytesVal(res), nil

	case TagSet:
		count, err := r.readUint32()
		if err != nil {
			return val.NoneVal(), err
		}
		items := make([]val.Value, count)
		for i := range count {
			item, err := decodeValue(r, stringTable)
			if err != nil {
				return val.NoneVal(), err
			}
			items[i] = item
		}
		return val.NewSetVal(items...), nil

	case TagFrozenSet:
		count, err := r.readUint32()
		if err != nil {
			return val.NoneVal(), err
		}
		items := make([]val.Value, count)
		for i := range count {
			item, err := decodeValue(r, stringTable)
			if err != nil {
				return val.NoneVal(), err
			}
			items[i] = item
		}
		return val.NewFrozenSetVal(items...), nil

	case TagBigInt:
		strIdx, err := r.readUint32()
		if err != nil {
			return val.NoneVal(), err
		}
		if int(strIdx) >= len(stringTable) {
			return val.NoneVal(), ErrCorruptFycData
		}
		bi, ok := new(big.Int).SetString(stringTable[strIdx].AsString(), 10)
		if !ok {
			return val.NoneVal(), ErrCorruptFycData
		}
		return val.NewBigIntVal(bi), nil

	default:
		return val.NoneVal(), fmt.Errorf("fyc: unknown constant tag %d", tag)
	}
}

// SaveFyc atomically writes serialized CodeObject bytecode to fycPath.
func SaveFyc(fycPath string, co *CodeObject, srcSize uint64, srcMTimeNano int64, srcHash [32]byte) error {
	data, err := SerializeCodeObject(co, srcSize, srcMTimeNano, srcHash)
	if err != nil {
		return err
	}
	dir := filepath.Dir(fycPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmpFile := fmt.Sprintf("%s.%d.tmp", fycPath, os.Getpid())
	if err := os.WriteFile(tmpFile, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmpFile, fycPath)
}

// LoadFyc reads and deserializes a .fyc file from fycPath.
func LoadFyc(fycPath string) (*CodeObject, *FycHeader, error) {
	data, err := os.ReadFile(fycPath)
	if err != nil {
		return nil, nil, err
	}
	return DeserializeCodeObject(data)
}

// ValidateFyc checks whether header matches the current source file attributes.
func ValidateFyc(header *FycHeader, srcSize uint64, srcMTimeNano int64, srcHash [32]byte) bool {
	if header == nil {
		return false
	}
	if header.Magic != FycMagic || header.Version != FycVersion {
		return false
	}
	if header.SourceSize != srcSize {
		return false
	}
	if header.SourceMTimeNano != srcMTimeNano {
		return false
	}
	// Verify SHA-256 hash if non-zero
	var zeroHash [32]byte
	if srcHash != zeroHash && header.SourceHash != zeroHash && header.SourceHash != srcHash {
		return false
	}
	return true
}

// ComputeSourceHash returns the SHA-256 hash of the source buffer.
func ComputeSourceHash(src []byte) [32]byte {
	return sha256.Sum256(src)
}
