//go:build unix && !linux

package vm

import (
	"os"
	"runtime"
	"syscall"
)

func sysconfNamesMap() map[string]int64 {
	return map[string]int64{
		"SC_ARG_MAX":          1,
		"SC_CHILD_MAX":        2,
		"SC_CLK_TCK":          3,
		"SC_NGROUPS_MAX":      4,
		"SC_OPEN_MAX":         5,
		"SC_JOB_CONTROL":      6,
		"SC_SAVED_IDS":        7,
		"SC_VERSION":          8,
		"SC_PAGESIZE":         29,
		"SC_PAGE_SIZE":        29,
		"SC_NPROCESSORS_CONF": 57,
		"SC_NPROCESSORS_ONLN": 58,
		"SC_LINE_MAX":         15,
		"SC_LOGIN_NAME_MAX":   73,
		"SC_TTY_NAME_MAX":     101,
		"SC_HOST_NAME_MAX":    72,
	}
}

func sysconfByCode(code int64) (int64, error) {
	switch code {
	case 1: // SC_ARG_MAX
		return 1048576, nil
	case 2: // SC_CHILD_MAX
		return 4096, nil
	case 3: // SC_CLK_TCK
		return 100, nil
	case 4: // SC_NGROUPS_MAX
		return 16, nil
	case 5: // SC_OPEN_MAX
		var rl syscall.Rlimit
		if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rl); err == nil && rl.Cur > 0 {
			return int64(rl.Cur), nil
		}
		return 1024, nil
	case 6, 7: // SC_JOB_CONTROL, SC_SAVED_IDS
		return 1, nil
	case 8: // SC_VERSION
		return 200809, nil
	case 29: // SC_PAGESIZE / SC_PAGE_SIZE
		return int64(os.Getpagesize()), nil
	case 57, 58: // SC_NPROCESSORS_CONF, SC_NPROCESSORS_ONLN
		return int64(runtime.NumCPU()), nil
	case 15: // SC_LINE_MAX
		return 2048, nil
	case 72: // SC_HOST_NAME_MAX
		return 255, nil
	case 73: // SC_LOGIN_NAME_MAX
		return 255, nil
	case 101: // SC_TTY_NAME_MAX
		return 260, nil
	default:
		return 0, syscall.EINVAL
	}
}
