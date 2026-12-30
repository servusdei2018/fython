package capi

import (
	"runtime"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

// HandlerBind associates shim dispatch slots with Go callbacks.
// Shim defines int fython_abi3_bind(void** table, int n); Go fills table with callback pointers.
// Table order is defined in shim/fython_abi3_shim.h (FythonSlot enum). Keep in sync.
type BindFunc func(table unsafe.Pointer, n int32) int32

var (
	bound              bool
	shimTypeNamePinner runtime.Pinner
)

// BuildDispatchTable returns Go slice of callback uintptr values in shim slot order.
// This is used by pkg/vm loader after dlopen(shim) to fill shim table.
func BuildDispatchTable() []uintptr {
	cb := dynload.NewCallback
	// Order must match shim header exactly. Count = FYTHON_SLOT_COUNT (see shim).
	// Slots:
	// 0 PyLong_FromLong
	// 1 PyLong_FromLongLong
	// 2 PyLong_FromUnsignedLongLong
	// 3 PyLong_FromSsize_t
	// 4 PyLong_AsLong
	// 5 PyLong_AsLongLong
	// 6 PyLong_AsSsize_t
	// 7 PyBool_FromLong
	// 8 PyFloat_FromDouble
	// 9 PyFloat_AsDouble
	// 10 PyComplex_FromDoubles
	// 11 PyUnicode_FromString
	// 12 PyUnicode_FromStringAndSize
	// 13 PyUnicode_AsUTF8
	// 14 PyUnicode_AsUTF8AndSize
	// 15 PyBytes_FromStringAndSize
	// 16 PyBytes_AsString
	// 17 PyBytes_Size
	// 18 PyTuple_New
	// 19 PyTuple_Pack (via shim array)
	// 20 PyTuple_GetItem
	// 21 PyTuple_SetItem
	// 22 PyTuple_Size
	// 23 PyList_New
	// 24 PyList_Append
	// 25 PyList_GetItem
	// 26 PyList_SetItem
	// 27 PyList_Size
	// 28 PyDict_New
	// 29 PyDict_SetItemString
	// 30 PyDict_GetItemString
	// 31 PyDict_SetItem
	// 32 PyDict_GetItemWithError
	// 33 PyDict_Next
	// 34 PyObject_Call
	// 35 PyObject_CallNoArgs
	// 36 PyObject_Vectorcall
	// 37 PyObject_GetAttrString
	// 38 PyObject_SetAttrString
	// 39 PyArg_ParseTuple
	// 40 PyArg_ParseTupleAndKeywords
	// 41 PyArg_UnpackTuple
	// 42 Py_BuildValue
	// 43 PyModule_Create2
	// 44 PyModuleDef_Init
	// 45 PyModule_AddObject
	// 46 PyModule_AddObjectRef
	// 47 PyModule_AddIntConstant
	// 48 PyModule_AddStringConstant
	// 49 PyModule_GetState
	// 50 PyCapsule_New
	// 51 PyCapsule_GetPointer
	// 52 PyCapsule_Import
	// 53 PyErr_SetString
	// 54 PyErr_SetObject
	// 55 PyErr_Occurred
	// 56 PyErr_Clear
	// 57 PyErr_Format (internal: shim packs args, Go formats + raises)
	// 58 PyGILState_Ensure
	// 59 PyGILState_Release
	// 60 PyEval_SaveThread
	// 61 PyEval_RestoreThread
	// 62 _Py_Dealloc
	// 63 PyType_IsSubtype
	// 64 PyType_Ready
	// 65 PyObject_Type (PyObject_Type internal)
	// 66 PyCFunction_NewEx
	// 67 PyErr_NormalizeException
	// 68 PyErr_GetCause
	// 69 PyErr_GetContext
	// 70 PyType_FromSpec
	// 71 PyType_FromSpecWithBases
	// 72 PyType_FromModuleAndSpec
	// 73 PyObject_GetBuffer
	// 74 PyBuffer_Release
	// 75 PyObject_CheckBuffer
	// 76 PyBuffer_SizeFromFormat
	// 77 PyBuffer_FillContiguousStrides
	// 78 PyBuffer_FillInfo
	// 79 PyBuffer_IsContiguous
	// To keep table in sync, shim header defines FYTHON_SLOT_COUNT=80

	table := []uintptr{
		cb(PyLong_FromLong),
		cb(PyLong_FromLongLong),
		cb(PyLong_FromUnsignedLongLong),
		cb(PyLong_FromSsize_t),
		cb(PyLong_AsLong),
		cb(PyLong_AsLongLong),
		cb(PyLong_AsSsize_t),
		cb(PyBool_FromLong),
		cb(PyFloat_FromDouble),
		cb(PyFloat_AsDoublePtr),
		cb(PyComplex_FromDoubles),
		cb(PyUnicode_FromString),
		cb(PyUnicode_FromStringAndSize),
		cb(PyUnicode_AsUTF8),
		cb(PyUnicode_AsUTF8AndSize),
		cb(PyBytes_FromStringAndSize),
		cb(PyBytes_AsString),
		cb(PyBytes_Size),
		cb(PyTuple_New),
		cb(PyTuple_Pack),
		cb(PyTuple_GetItem),
		cb(PyTuple_SetItem),
		cb(PyTuple_Size),
		cb(PyList_New),
		cb(PyList_Append),
		cb(PyList_GetItem),
		cb(PyList_SetItem),
		cb(PyList_Size),
		cb(PyDict_New),
		cb(PyDict_SetItemString),
		cb(PyDict_GetItemString),
		cb(PyDict_SetItem),
		cb(PyDict_GetItemWithError),
		cb(PyDict_Next),
		cb(PyObject_Call),
		cb(PyObject_CallNoArgs),
		cb(PyObject_Vectorcall),
		cb(PyObject_GetAttrString),
		cb(PyObject_SetAttrString),
		cb(PyArg_ParseTuple),
		cb(PyArg_ParseTupleAndKeywords),
		cb(PyArg_UnpackTuple),
		cb(Py_BuildValue),
		cb(PyModule_Create2),
		cb(PyModuleDef_Init),
		cb(PyModule_AddObject),
		cb(PyModule_AddObjectRef),
		cb(PyModule_AddIntConstant),
		cb(PyModule_AddStringConstant),
		cb(PyModule_GetState),
		cb(PyCapsule_New),
		cb(PyCapsule_GetPointer),
		cb(PyCapsule_Import),
		cb(PyErr_SetString),
		cb(PyErr_SetObject),
		cb(PyErr_Occurred),
		cb(PyErr_Clear),
		cb(PyErr_Format),
		cb(PyGILState_Ensure),
		cb(PyGILState_Release),
		cb(PyEval_SaveThread),
		cb(PyEval_RestoreThread),
		cb(_Py_Dealloc),
		cb(PyType_IsSubtype),
		cb(PyType_Ready),
		cb(PyObject_Type),
		cb(PyCFunction_NewEx),
		cb(PyErr_NormalizeException),
		cb(PyErr_GetCause),
		cb(PyErr_GetContext),
		cb(PyType_FromSpec),
		cb(PyType_FromSpecWithBases),
		cb(PyType_FromModuleAndSpec),
		cb(PyObject_GetBuffer),
		cb(PyBuffer_Release),
		cb(PyObject_CheckBuffer),
		cb(PyBuffer_SizeFromFormat),
		cb(PyBuffer_FillContiguousStrides),
		cb(PyBuffer_FillInfo),
		cb(PyBuffer_IsContiguous),
		cb(PyCMethod_New),
		cb(PyDict_Size),
		cb(PyErr_GetRaisedException),
		cb(PyErr_GivenExceptionMatches),
		cb(PyErr_NewExceptionWithDoc),
		cb(PyErr_PrintEx),
		cb(PyErr_SetRaisedException),
		cb(PyErr_WriteUnraisable),
		cb(PyException_GetTraceback),
		cb(Py_GetConstantBorrowed),
		cb(PyImport_Import),
		cb(_Py_IncRef),
		cb(_Py_DecRef),
		cb(PyInterpreterState_Get),
		cb(PyInterpreterState_GetID),
		cb(Py_IsFinalizing),
		cb(Py_IsInitialized),
		cb(Py_IS_TYPE),
		cb(Py_TYPE),
		cb(PyLong_AsUnsignedLongLong),
		cb(PyModule_Exec),
		cb(PyModule_FromSlotsAndSpec),
		cb(PyModule_GetDict),
		cb(PyModule_GetNameObject),
		cb(PyNumber_Index),
		cb(PyObject_GetAttr),
		cb(PyObject_SetAttr),
		cb(PyObject_SetItem),
		cb(PyObject_VectorcallMethod),
		cb(PyTraceBack_Print),
		cb(PySeqIter_New),
		cb(PyType_GetModuleName),
		cb(PyType_GetName),
		cb(PyType_GetQualName),
		cb(PyType_GetSlot),
		cb(PyUnicode_AsEncodedString),
		cb(PyUnicodeDecodeError_Create),
		cb(PyUnicode_EqualToUTF8AndSize),
		cb(PyUnicode_InternInPlace),
		cb(PyObject_Repr),
		cb(PyObject_Str),
		cb(PyException_GetCause),
		cb(PyException_SetCause),
		cb(PyException_SetTraceback),
		cb(PyFrozenSet_New),
		cb(PyImport_ImportModule),
		cb(PyLong_FromUnsignedLong),
		cb(PyLong_FromVoidPtr),
		cb(PyNumber_And),
		cb(PyNumber_FloorDivide),
		cb(PyNumber_Multiply),
		cb(PyNumber_Power),
		cb(PyObject_DelItem),
		cb(PyObject_GetItem),
		cb(PyObject_GetIter),
		cb(PyObject_Hash),
		cb(PyObject_IsInstance),
		cb(PyObject_IsSubclass),
		cb(PyObject_IsTrue),
		cb(PyObject_RichCompare),
		cb(PyObject_Size),
		cb(PySequence_Check),
		cb(PySequence_Contains),
		cb(PySequence_GetSlice),
		cb(PySequence_Size),
		cb(PySet_Add),
		cb(PySlice_AdjustIndices),
		cb(PySlice_Unpack),
		cb(PyCallable_Check),
		cb(PyErr_NoMemory),
		cb(PyList_AsTuple),
		cb(PyModule_Add),
		cb(PyUnicode_AsUTF8String),
		cb(PyUnicode_FromEncodedObject),
		cb(PyByteArray_AsString),
		cb(PyByteArray_Size),
		cb(PyDict_GetItemRef),
		cb(PyIter_NextItem),
		cb(PyList_GetItemRef),
		cb(PyMemoryView_FromObject),
		cb(PyUnicode_New),
		cb(PyObject_CallMethod),
		cb(PyObject_CallMethodObjArgs),
		cb(PyObject_CallFunction),
		cb(PyObject_GenericGetDict),
		cb(PyObject_GenericSetDict),
		cb(PyObject_GetTypeData),
		cb(PyObject_GetTypeData_DuringGC),
		cb(PyType_Freeze),
		cb(PyType_FromSlots),
		cb(Py_GenericAlias),
		cb(PyComplex_RealAsDoublePtr),
		cb(PyComplex_ImagAsDoublePtr),
		cb(PyDict_Clear),
		cb(PyDict_Contains),
		cb(PyDict_Copy),
		cb(PyDict_DelItem),
		cb(PyDict_Keys),
		cb(PyDict_Update),
		cb(PyFrozenDict_New),
		cb(PyMapping_Items),
		cb(PySet_New),
		cb(PySet_Contains),
		cb(PyList_GetSlice),
		cb(PyIter_Check),
		cb(PyNumber_Remainder),
		cb(PyNumber_TrueDivide),
		cb(PyLong_FromInt32),
		cb(PyLong_FromUInt32),
		cb(PyLong_AsNativeBytes),
		cb(PyLong_FromNativeBytes),
		cb(PyLong_ExportMeta),
		cb(PyLong_ExportDigits),
		cb(PyLong_FromBase30),
		cb(PyObject_CallOneArg),
		cb(PyObject_VectorcallDict),
		cb(PyObject_Dir),
		cb(PyObject_GenericSetAttr),
		cb(PyObject_GetOptionalAttr),
		cb(PyObject_HasAttrWithError),
		cb(PyObject_LengthHint),
		cb(PyObject_Init),
		cb(PyType_GenericAlloc),
		cb(Py_GetConstant),
		cb(PyErr_NewException),
		cb(PyMapping_GetItemString),
		cb(PyObject_HasAttr),
		cb(PyType_GetDict),
		cb(PyUnicode_InternFromString),
		cb(Py_HashBuffer),
		cb(PyBytes_Resize),
		cb(PyDict_NewPresized),
		cb(PyDict_SetItemKnownHashLockHeld),
		cb(PyLong_AsByteArray),
		cb(PyUnicode_FromFormat),
		cb(PyObject_RichCompareBool),
		cb(PyTuple_GetSlice),
		cb(PyBytes_FromObject),
		cb(PyDict_GetItem),
		cb(PyList_Reverse),
		cb(PyLong_AsSize_t),
		cb(PyLong_AsUnsignedLong),
		cb(PyLong_FromString),
		cb(PyLong_FromUnicodeObject),
		cb(PyMapping_Keys),
		cb(PyMapping_Values),
		cb(PyObject_CallObject),
		cb(PyUnicode_FromKindAndData),
		cb(PyUnicode_FromObject),
		cb(PyUnicode_GetLength),
		cb(PyUnicode_Join),
		cb(PyUnicode_Substring),
		cb(PyArg_ValidateKeywordArguments),
		cb(PyDict_Pop),
		cb(PyDict_SetDefault),
		cb(PyDict_SetDefaultRef),
		cb(PyDict_GetItemKnownHash),
		cb(PyImport_AddModuleRef),
		cb(PyImport_GetModule),
		cb(PyImport_GetModuleDict),
		cb(PyImport_ImportModuleLevelObject),
		cb(PyMethod_New),
		cb(PyModule_GetName),
		cb(PyModule_NewObject),
		cb(PyNumber_InPlaceAdd),
		cb(PyObject_ClearManagedDict),
		cb(PyObject_VisitManagedDict),
		cb(PyObject_GetDictPtr),
		cb(PyType_FromMetaclass),
		cb(PyType_Lookup),
		cb(PyUnicode_Concat),
		cb(PyUnicode_DecodeLatin1),
		cb(PyUnicode_DecodeUTF8),
		cb(PyLong_AsInt),
		cb(PyObject_Format),
		cb(PyUnicode_CopyCharacters),
		cb(PyUnicode_FindChar),
		cb(PyUnicode_Format),
		cb(PyUnicode_FromOrdinal),
		cb(PyMemoryView_FromMemory),
		cb(PyByteArray_Resize),
		cb(PyType_GetModuleByDef),
		cb(PyContext_CopyCurrent),
		cb(PyContext_Enter),
		cb(PyContext_Exit),
		cb(PyMemoryView_GetContiguous),
		cb(PyDictProxy_New),
		cb(PyDict_Merge),
		cb(PyLong_AsLongAndOverflow),
		cb(PyLong_AsLongLongAndOverflow),
		cb(PyNumber_Add),
		cb(PyNumber_InPlaceMultiply),
		cb(PyContextVar_New),
		cb(PyContextVar_Get),
		cb(PyContextVar_Set),
		cb(PyVectorcall_Call),
		cb(PyUnstable_Object_IsUniqueReferencedTemporary),
	}
	overrideHotDispatchSlots(table)
	return table
}

// BindToShim fills shim's table by calling fython_abi3_bind(table, n).
func BindToShim(shimHandle dynload.Handle) error {
	if bound {
		return nil
	}
	EnableGIL()
	if shimHandle == 0 {
		return nil
	}
	sym, err := dynload.Sym(shimHandle, "fython_abi3_bind")
	if err != nil {
		return err
	}
	table := BuildDispatchTable()
	if len(table) == 0 {
		return nil
	}
	var bindFn func(table unsafe.Pointer, n int32) int32
	dynload.RegisterFunc(&bindFn, sym)
	_ = bindFn(unsafe.Pointer(&table[0]), int32(len(table)))

	// Share the shim's interpreter sentinel with Go callers without calling back
	// through PyInterpreterState_Get.
	if interpreterSym, err := dynload.Sym(shimHandle, "fython_abi3_main_interpreter"); err == nil {
		if hasDirectCgoCalls {
			mainInterpreterFn = func() unsafe.Pointer { return cCallUintptrPtr0(interpreterSym) }
		} else {
			dynload.RegisterFunc(&mainInterpreterFn, interpreterSym)
		}
	} else {
		mainInterpreterFn = nil
	}

	if getExcSym, err := dynload.Sym(shimHandle, "fython_abi3_get_tstate_exc"); err == nil {
		if hasDirectCgoCalls {
			getTstateExcFn = func() unsafe.Pointer { return cCallUintptrPtr0(getExcSym) }
		} else {
			var getFn func() unsafe.Pointer
			dynload.RegisterFunc(&getFn, getExcSym)
			getTstateExcFn = getFn
		}
	}
	// Mirror every Go error set/clear into the shim's dummy PyThreadState so
	// Cython 3.x, which reads tstate->current_exception directly, observes the
	// same exception object as the C-API error indicator.
	if syncSym, err := dynload.Sym(shimHandle, "fython_abi3_sync_exc"); err == nil {
		var syncFn func(exc unsafe.Pointer)
		if hasDirectCgoCalls {
			syncFn = func(exc unsafe.Pointer) { cCallUintptrPtr1Void(syncSym, exc) }
		} else {
			dynload.RegisterFunc(&syncFn, syncSym)
		}
		val.ExceptionSyncHook = func(exc val.Value) {
			if exc.HeaderPtr() == nil || exc.IsNone() || exc.IsUnbound() {
				if CurrentContext() != nil {
					syncFn(nil)
					return
				}
				if getTstateExcFn != nil && getTstateExcFn() != nil {
					rel := AcquireGIL(nil)
					syncFn(nil)
					rel()
				}
				return
			}
			if CurrentContext() == nil {
				return
			}
			syncFn(val.ArenaToStub(exc))
		}
	}

	// Initialize shim's PyExc_* data variables to shadow exception types.
	excMap := map[string]*val.PyType{
		"PyExc_BaseException":          val.BaseExceptionType,
		"PyExc_Exception":              val.ExceptionType,
		"PyExc_ArithmeticError":        val.ArithmeticErrorType,
		"PyExc_AssertionError":         val.AssertionErrorType,
		"PyExc_AttributeError":         val.AttributeErrorType,
		"PyExc_BufferError":            val.BufferErrorType,
		"PyExc_ImportError":            val.ImportErrorType,
		"PyExc_ImportWarning":          val.ImportWarningType,
		"PyExc_IndexError":             val.IndexErrorType,
		"PyExc_KeyError":               val.KeyErrorType,
		"PyExc_LookupError":            val.LookupErrorType,
		"PyExc_MemoryError":            val.MemoryErrorType,
		"PyExc_NameError":              val.NameErrorType,
		"PyExc_OverflowError":          val.OverflowErrorType,
		"PyExc_RuntimeError":           val.RuntimeErrorType,
		"PyExc_SyntaxError":            val.SyntaxErrorType,
		"PyExc_SystemError":            val.SystemErrorType,
		"PyExc_TypeError":              val.TypeErrorType,
		"PyExc_ValueError":             val.ValueErrorType,
		"PyExc_ZeroDivisionError":      val.ZeroDivisionErrorType,
		"PyExc_OSError":                val.OSErrorType,
		"PyExc_StopIteration":          val.StopIterationType,
		"PyExc_KeyboardInterrupt":      val.KeyboardInterruptType,
		"PyExc_SystemExit":             val.SystemExitType,
		"PyExc_NotImplementedError":    val.NotImplementedErrorType,
		"PyExc_RecursionError":         val.RecursionErrorType,
		"PyExc_ReferenceError":         val.ReferenceErrorType,
		"PyExc_UnboundLocalError":      val.UnboundLocalErrorType,
		"PyExc_ModuleNotFoundError":    val.ModuleNotFoundErrorType,
		"PyExc_UnicodeError":           val.UnicodeErrorType,
		"PyExc_UnicodeDecodeError":     val.UnicodeDecodeErrorType,
		"PyExc_UnicodeEncodeError":     val.UnicodeEncodeErrorType,
		"PyExc_Warning":                val.WarningType,
		"PyExc_UserWarning":            val.UserWarningType,
		"PyExc_DeprecationWarning":     val.DeprecationWarningType,
		"PyExc_BaseExceptionGroup":     val.BaseExceptionGroupType,
		"PyExc_TimeoutError":           val.TimeoutErrorType,
		"PyExc_RuntimeWarning":         val.RuntimeWarningType,
		"PyExc_BlockingIOError":        val.BlockingIOErrorType,
		"PyExc_BrokenPipeError":        val.BrokenPipeErrorType,
		"PyExc_ConnectionAbortedError": val.ConnectionAbortedErrorType,
		"PyExc_ConnectionRefusedError": val.ConnectionRefusedErrorType,
		"PyExc_ConnectionResetError":   val.ConnectionResetErrorType,
		"PyExc_FileExistsError":        val.FileExistsErrorType,
		"PyExc_FileNotFoundError":      val.FileNotFoundErrorType,
		"PyExc_InterruptedError":       val.InterruptedErrorType,
		"PyExc_IsADirectoryError":      val.IsADirectoryErrorType,
		"PyExc_PermissionError":        val.PermissionErrorType,
		"PyExc_ProcessLookupError":     val.ProcessLookupErrorType,
		"PyExc_ResourceWarning":        val.ResourceWarningType,
	}
	for name, t := range excMap {
		if t == nil {
			continue
		}
		addr, err := dynload.Sym(shimHandle, name)
		if err != nil || addr == 0 {
			continue
		}
		shadow := val.ArenaShadowType(t)
		populateShadowTypeCallbacks(t)
		// addr is a C data symbol address (uintptr from dlsym). Convert to unsafe.Pointer via memory reinterpret.
		ptr := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
		storeCPtr(ptr, shadow)
	}

	// Alias builtin type objects in deterministic order so ArenaShadowType(t) never
	// varies run-to-run due to Go map iteration order. Every entry maps a unique
	// *val.PyType so 32-byte stubs of one type can never masquerade as a larger
	// C struct layout (such as PyMethodDescrObject or PyWrapperDescrObject).
	type typeAliasEntry struct {
		name string
		typ  *val.PyType
	}
	typeAlias := []typeAliasEntry{
		{"PyModule_Type", val.ModuleType},
		{"PyType_Type", val.TypeType},
		{"PyLong_Type", val.IntType},
		{"PyFloat_Type", val.FloatType},
		{"PyUnicode_Type", val.StrType},
		{"PyBytes_Type", val.BytesType},
		{"PyTuple_Type", val.TupleType},
		{"PyList_Type", val.ListType},
		{"PyDict_Type", val.DictType},
		{"PyCFunction_Type", val.BuiltinFuncType},
		{"PyComplex_Type", val.ComplexType},
		{"PyBool_Type", val.BoolType},
		{"PyBaseObject_Type", val.ObjectType},
		{"PyByteArray_Type", val.ByteArrayType},
		{"PyMemoryView_Type", val.MemoryViewType},
		{"PySlice_Type", val.SliceType},
		{"PySet_Type", val.SetType},
		{"PyFrozenSet_Type", val.FrozenSetType},
		{"PyFunction_Type", val.FunctionType},
		{"PyMethod_Type", val.BoundMethodType},
		{"PyFrozenDict_Type", val.FrozenDictType},
		{"PyCapsule_Type", getCapsuleType()},
		{"PyDictProxy_Type", val.MappingProxyType},
		{"PyRange_Type", val.RangeType},
		{"PyGen_Type", val.GeneratorType},
		{"PyCoro_Type", val.CoroutineType},
		{"PyTraceBack_Type", val.TracebackType},
		{"PyDictItems_Type", val.DictItemsType},
		{"PyDictKeys_Type", val.DictKeysType},
		{"PyMethodDescr_Type", getMethodDescrShimType()},
		{"PyWrapperDescr_Type", getWrapperDescrShimType()},
		{"PyGetSetDescr_Type", getGetSetDescrShimType()},
		{"PyMemberDescr_Type", getMemberDescrShimType()},
	}
	// Initialize PyType_Type first so all other shim type blocks receive a non-NULL ob_type.
	if addr, err := dynload.Sym(shimHandle, "PyType_Type"); err == nil && addr != 0 {
		arena := val.GetDefaultArena()
		ptr := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
		val.AliasShadowType(arena, val.TypeType, ptr)
		initShimTypeBlock(val.TypeType, ptr)
	}
	for _, entry := range typeAlias {
		if entry.typ == nil || entry.name == "PyType_Type" {
			continue
		}
		addr, err := dynload.Sym(shimHandle, entry.name)
		if err != nil || addr == 0 {
			continue
		}
		// Register shim address as this type's shadow (keep arena map in sync).
		arena := val.GetDefaultArena()
		ptr := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
		val.AliasShadowType(arena, entry.typ, ptr)
		// Initialize tp_name / basicsize in shim block (mirrors arena init).
		initShimTypeBlock(entry.typ, ptr)
	}

	// Alias singleton objects (_Py_NoneStruct etc.) to immortal stubs so C code can
	// return/compare Py_None, Py_True, Py_False, Py_NotImplemented, Py_Ellipsis.
	{
		arena := val.GetDefaultArena()
		singletons := []struct {
			name string
			v    val.Value
		}{
			{"_Py_NoneStruct", val.NoneVal()},
			{"_Py_TrueStruct", val.BoolVal(true)},
			{"_Py_FalseStruct", val.BoolVal(false)},
			{"_Py_NotImplementedStruct", val.NotImplementedVal()},
			{"_Py_EllipsisStruct", val.EllipsisVal()},
			{"_Py_EllipsisObject", val.EllipsisVal()},
		}
		for _, entry := range singletons {
			addr, err := dynload.Sym(shimHandle, entry.name)
			if err != nil || addr == 0 {
				continue
			}
			ptr := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
			val.AliasShadowStub(arena, entry.v, ptr)
		}
	}
	// Pre-create shadow types for all builtin types to populate typeMap.
	if val.BoundMethodType != nil && val.BoundMethodType.Basicsize < 48 {
		val.BoundMethodType.Basicsize = 48
	}
	if val.BuiltinFuncType != nil && val.BuiltinFuncType.Basicsize < 48 {
		val.BuiltinFuncType.Basicsize = 48
	}
	if addr, err := dynload.Sym(shimHandle, "_fython_builtin_ml"); err == nil && addr != 0 {
		ptr := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
		val.SetBuiltinFuncMLPtr(ptr)
	}
	if addr, err := dynload.Sym(shimHandle, "PyObject_GenericGetAttr"); err == nil && addr != 0 {
		genericGetAttrAddr = addr
	}
	if addr, err := dynload.Sym(shimHandle, "PyObject_GenericSetAttr"); err == nil && addr != 0 {
		genericSetAttrAddr = addr
	}
	if addr, err := dynload.Sym(shimHandle, "PyVectorcall_Call"); err == nil && addr != 0 {
		vectorcallCallAddr = addr
	}
	for _, t := range allBuiltinTypes() {
		populateShadowTypeCallbacks(t)
	}
	bound = true
	return nil
}

var (
	genericGetAttrAddr uintptr
	genericSetAttrAddr uintptr
	vectorcallCallAddr uintptr
)

func initShimTypeBlock(t *val.PyType, blk unsafe.Pointer) {
	// Same layout as val shadow: refcnt @0, type @8, size @16, tp_name @24
	*(*int64)(blk) = val.ImmortalRefcnt
	// tp_flags @168 (unsigned long) for PyType_FastSubclass checks (PyLong_Check etc.).
	var cflags uint64
	switch t {
	case val.IntType, val.BoolType:
		cflags |= 1 << 24 // Py_TPFLAGS_LONG_SUBCLASS
	case val.ListType:
		cflags |= 1 << 25
	case val.TupleType:
		cflags |= 1 << 26
	case val.BytesType, val.ByteArrayType:
		cflags |= 1 << 27
	case val.StrType:
		cflags |= 1 << 28
	case val.DictType:
		cflags |= 1 << 29
	case val.BaseExceptionType:
		cflags |= 1 << 30
	case val.TypeType:
		cflags |= 1 << 31
	}
	// Py_TPFLAGS_BASETYPE (1<<10) to indicate subclassing allowed for heap types.
	cflags |= 1 << 10
	*(*uint64)(unsafe.Add(blk, 168)) = cflags
	// ob_type for TypeType points to self, others to TypeType's shadow
	if t == val.TypeType {
		storeCPtr(unsafe.Add(blk, 8), blk)
	} else {
		// Use shim PyType_Type address if available? For now leave as arena shadow of TypeType.
		if mt := val.ArenaShadowType(val.TypeType); mt != nil {
			storeCPtr(unsafe.Add(blk, 8), mt)
		}
	}
	// tp_name: need stable C string. Allocate Go bytes, pin with a package-level
	// Pinner for cgocheck2, and keep alive via global pool.
	nameBytes := append([]byte(t.Name), 0)
	// Keep alive forever
	shimTypeNamePool = append(shimTypeNamePool, nameBytes)
	shimTypeNamePinner.Pin(&nameBytes[0])
	storeCPtr(unsafe.Add(blk, 24), unsafe.Pointer(&nameBytes[0]))
	bs := int64(32)
	switch t.Name {
	case "str", "bytes", "bytearray":
		bs = 64
	case "list", "dict", "tuple", "set", "module":
		bs = 64
	}
	if explicit, ok := val.ExplicitTypeBasicsize(t); ok {
		bs = int64(max(explicit, 16))
	}
	if t == val.TypeType && bs < 944 {
		bs = 944
	}
	*(*int64)(unsafe.Add(blk, 32)) = bs
	populateShadowTypeCallbacks(t)
}

var (
	shimTypeNamePool     [][]byte
	methodDescrShimType  *val.PyType
	wrapperDescrShimType *val.PyType
)

func getMethodDescrShimType() *val.PyType {
	if methodDescrShimType == nil {
		methodDescrShimType = val.MustNewType("method_descriptor", []*val.PyType{val.ObjectType}, nil)
	}
	return methodDescrShimType
}

func getWrapperDescrShimType() *val.PyType {
	if wrapperDescrShimType == nil {
		wrapperDescrShimType = val.MustNewType("wrapper_descriptor", []*val.PyType{val.ObjectType}, nil)
	}
	return wrapperDescrShimType
}

func newDescriptorShimType(name string) *val.PyType {
	t := val.MustNewType(name, []*val.PyType{val.ObjectType}, nil)
	// PyDescr_COMMON plus the payload pointer is 48 bytes.
	t.Basicsize = 48
	t.Native = &val.NativeTypeInfo{}
	t.RefreshInstanceFlags()
	return t
}

var (
	getSetDescrShimType *val.PyType
	memberDescrShimType *val.PyType
)

func getGetSetDescrShimType() *val.PyType {
	if getSetDescrShimType == nil {
		getSetDescrShimType = newDescriptorShimType("getset_descriptor")
	}
	return getSetDescrShimType
}

func getMemberDescrShimType() *val.PyType {
	if memberDescrShimType == nil {
		memberDescrShimType = newDescriptorShimType("member_descriptor")
	}
	return memberDescrShimType
}

func allBuiltinTypes() []*val.PyType {
	// Collect via builtinTypes? Not exported. Enumerate known exported vars.
	return []*val.PyType{
		val.ObjectType, val.TypeType, val.NoneType, val.BoolType, val.IntType, val.FloatType,
		val.StrType, val.ListType, val.DictType, val.TupleType, val.ModuleType, val.BytesType,
		val.ByteArrayType, val.MemoryViewType, val.ComplexType, val.SliceType, val.WarningType, val.UserWarningType,
		val.DeprecationWarningType, val.BaseExceptionGroupType, val.SetType, val.FrozenSetType,
		val.FunctionType, val.FrozenDictType, getCapsuleType(), val.MappingProxyType,
		getGetSetDescrShimType(), getMemberDescrShimType(),
	}
}
