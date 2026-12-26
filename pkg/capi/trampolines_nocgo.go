//go:build !cgo

package capi

import (
	"github.com/ebitengine/purego"

	"github.com/servusdei2018/fython/pkg/dynload"
)

const hasDirectCgoTrampolines = false

// overrideHotDispatchSlots is a no-op when cgo is disabled; all dispatch slots
// continue to route through purego.NewCallback.
func overrideHotDispatchSlots(_ []uintptr) {}

func initGenericTpCallbackPtrs() (alloc, free, tpNew, tpInit, dealloc, repr, str, hash, iterNext, descrGet uintptr) {
	return dynload.NewCallback(goTpAlloc),
		dynload.NewCallback(goTpFree),
		dynload.NewCallback(goTpNew),
		dynload.NewCallback(goTpInit),
		dynload.NewCallback(goTpDealloc),
		dynload.NewCallback(PyObject_Repr),
		dynload.NewCallback(PyObject_Str),
		dynload.NewCallback(PyObject_Hash),
		dynload.NewCallback(goTpIterNext),
		dynload.NewCallback(goTpDescrGet)
}

func initDateTimeCAPICallbackPtrs() (dateFromDate, dtFromDT, timeFromTime, deltaFromDelta, tzFromTZ, dtFromTS, dateFromTS, dtFromDTFold, timeFromTimeFold uintptr) {
	return purego.NewCallback(dtDateFromDate),
		purego.NewCallback(dtDateTimeFromDateAndTime),
		purego.NewCallback(dtTimeFromTime),
		purego.NewCallback(dtDeltaFromDelta),
		purego.NewCallback(dtTimeZoneFromTimeZone),
		purego.NewCallback(dtDateTimeFromTimestamp),
		purego.NewCallback(dtDateFromTimestamp),
		purego.NewCallback(dtDateTimeFromDateAndTimeAndFold),
		purego.NewCallback(dtTimeFromTimeAndFold)
}
