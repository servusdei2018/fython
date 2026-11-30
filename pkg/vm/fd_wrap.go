//go:build unix

package vm

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// wrapUnownedFD returns a Go *os.File for a descriptor number that fython's
// synthetic descriptor table does not own.
//
// The synthetic table is the Python-visible namespace, but a few callers hand
// over a raw number instead: socket.fileno(), mmap.fileno(), a fd passed to
// os.fdopen(), or a fd inherited by a child process. os.NewFile accepts any
// number without validating it, and Go closes a wrapper's descriptor when the
// File is closed or finalized. Wrapping a number that is not open therefore
// makes fython close whatever has since been allocated at that number, which
// on darwin includes the runtime's os/signal note pipe: the single signal
// receiver blocks in read() on its read end, and destroying it makes the read
// fail and signal_recv throw "signal_recv: inconsistent state".
//
// So the number is verified to be a live descriptor first; an unopen number
// fails with EBADF exactly as it does in CPython, and a live one is wrapped
// with its existing ownership semantics (duping is deliberately avoided here,
// because an extra reference in the parent would keep the write end of a pipe
// alive and stall readers waiting for EOF).
func wrapUnownedFD(fd int, name string) (*os.File, error) {
	if fd < 0 {
		return nil, syscall.EBADF
	}
	// The standard descriptors keep their ownership semantics: closing an
	// os.Stdin/os.Stdout/os.Stderr wrapper must still close fd 0/1/2, and
	// those numbers are never recycled into the runtime's descriptor range.
	if fd <= 2 {
		return os.NewFile(uintptr(fd), name), nil
	}
	// fython owns the number: hand back its existing wrapper untouched.
	if f, ok := pyFileForFD(fd); ok && f != nil {
		return f, nil
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}
