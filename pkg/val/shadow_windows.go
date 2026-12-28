//go:build windows

package val

import (
	"errors"

	"golang.org/x/sys/windows"
)

func arenaMmap(n int) (uintptr, error) {
	size := uintptr(n)
	base, err := windows.VirtualAlloc(0, size, windows.MEM_COMMIT|windows.MEM_RESERVE, windows.PAGE_READWRITE)
	if err != nil {
		return 0, err
	}
	if base == 0 {
		return 0, errors.New("VirtualAlloc failed")
	}
	return base, nil
}
