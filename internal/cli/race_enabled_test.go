//go:build race

package cli_test

import "time"

// bundledExecBudget is the wall-clock ceiling for executing the standalone
// bundled binary produced by TestStandaloneBinaryBundler. Widened under -race
// because the race detector plus GODEBUG=gccheckmark=1 instrumentation adds a
// fixed overhead to the bundled binary's startup/exit path; real bundling
// regressions are still caught at this looser bar.
const bundledExecBudget = 100 * time.Millisecond
