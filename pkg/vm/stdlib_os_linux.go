//go:build linux

package vm

import (
	"os"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

func sysconfNamesMap() map[string]int64 {
	return map[string]int64{
		"SC_ARG_MAX":          0,
		"SC_CHILD_MAX":        1,
		"SC_CLK_TCK":          2,
		"SC_NGROUPS_MAX":      3,
		"SC_OPEN_MAX":         4,
		"SC_STREAM_MAX":       5,
		"SC_TZNAME_MAX":       6,
		"SC_JOB_CONTROL":      7,
		"SC_SAVED_IDS":        8,
		"SC_VERSION":          29,
		"SC_PAGESIZE":         30,
		"SC_PAGE_SIZE":        30,
		"SC_LINE_MAX":         43,
		"SC_LOGIN_NAME_MAX":   71,
		"SC_TTY_NAME_MAX":     72,
		"SC_NPROCESSORS_CONF": 83,
		"SC_NPROCESSORS_ONLN": 84,
		"SC_PHYS_PAGES":       85,
		"SC_AVPHYS_PAGES":     86,
		"SC_HOST_NAME_MAX":    180,
	}
}

func sysconfByCode(code int64) (int64, error) {
	switch code {
	case 0: // SC_ARG_MAX
		return 2097152, nil
	case 1: // SC_CHILD_MAX
		var rl unix.Rlimit
		if err := unix.Getrlimit(unix.RLIMIT_NPROC, &rl); err == nil && rl.Cur > 0 {
			return int64(rl.Cur), nil
		}
		return 65536, nil
	case 2: // SC_CLK_TCK
		return 100, nil
	case 3: // SC_NGROUPS_MAX
		return 65536, nil
	case 4: // SC_OPEN_MAX
		var rl syscall.Rlimit
		if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rl); err == nil && rl.Cur > 0 {
			return int64(rl.Cur), nil
		}
		return 1024, nil
	case 5: // SC_STREAM_MAX
		return 16, nil
	case 6: // SC_TZNAME_MAX
		return 6, nil
	case 7, 8: // SC_JOB_CONTROL, SC_SAVED_IDS
		return 1, nil
	case 29: // SC_VERSION
		return 200809, nil
	case 30: // SC_PAGESIZE / SC_PAGE_SIZE
		return int64(os.Getpagesize()), nil
	case 43: // SC_LINE_MAX
		return 2048, nil
	case 71: // SC_LOGIN_NAME_MAX
		return 256, nil
	case 72: // SC_TTY_NAME_MAX
		return 32, nil
	case 83, 84: // SC_NPROCESSORS_CONF, SC_NPROCESSORS_ONLN
		return int64(runtime.NumCPU()), nil
	case 85: // SC_PHYS_PAGES
		var si syscall.Sysinfo_t
		if err := syscall.Sysinfo(&si); err == nil {
			ps := uint64(os.Getpagesize())
			if ps > 0 {
				return int64(si.Totalram * uint64(si.Unit) / ps), nil
			}
		}
		return 0, syscall.EINVAL
	case 86: // SC_AVPHYS_PAGES
		var si syscall.Sysinfo_t
		if err := syscall.Sysinfo(&si); err == nil {
			ps := uint64(os.Getpagesize())
			if ps > 0 {
				return int64(si.Freeram * uint64(si.Unit) / ps), nil
			}
		}
		return 0, syscall.EINVAL
	case 180: // SC_HOST_NAME_MAX
		return 64, nil
	default:
		return 0, syscall.EINVAL
	}
}
