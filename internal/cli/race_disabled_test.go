//go:build !race

package cli_test

import "time"

// bundledExecBudget is the wall-clock ceiling for executing the standalone
// bundled binary produced by TestStandaloneBinaryBundler. Strict on the default
// build: any regression that slows the bundled app is caught here.
const bundledExecBudget = 25 * time.Millisecond
