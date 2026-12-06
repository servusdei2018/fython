//go:build !cvm || !cgo

package cli

import "github.com/servusdei2018/fython/pkg/vm"

func runWithCVM(_ Invocation, _ vm.RuntimeConfig) (bool, error) {
	return false, nil
}
