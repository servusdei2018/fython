package vm

import (
	"reflect"
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

// TestDecimalDirectNbSlots proves the native numeric slots are installed after
// initDecimalTypes (i.e. not overwritten by the final InvalidateVersion /
// syncDunderSlots), and that the PIC-hostile attribute flags are cleared.
func TestDecimalDirectNbSlots(t *testing.T) {
	initDecimalTypes()
	ptr := func(f any) uintptr { return reflect.ValueOf(f).Pointer() }

	cases := []struct {
		name string
		got  any
		want any
	}{
		{"NbAdd", decimalType.Slots.NbAdd, decimalNbAdd},
		{"NbSub", decimalType.Slots.NbSub, decimalNbSub},
		{"NbMul", decimalType.Slots.NbMul, decimalNbMul},
		{"NbAbs", decimalType.Slots.NbAbs, decimalNbAbs},
	}
	for _, c := range cases {
		if c.got == nil {
			t.Fatalf("Decimal.Slots.%s is nil", c.name)
		}
		if got, want := ptr(c.got), ptr(c.want); got != want {
			t.Fatalf("Decimal.Slots.%s is not the native slot (got %x want %x)", c.name, got, want)
		}
	}

	if decimalType.Flags&val.FlagCustomGetAttribute != 0 {
		t.Fatalf("FlagCustomGetAttribute still set on Decimal")
	}
	if decimalType.Flags&val.FlagCustomSetAttr != 0 {
		t.Fatalf("FlagCustomSetAttr still set on Decimal")
	}
	if decimalType.Flags&val.FlagForbidDynamicAttrs == 0 {
		t.Fatalf("FlagForbidDynamicAttrs not set on Decimal")
	}
}
