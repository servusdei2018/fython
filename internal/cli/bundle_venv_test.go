package cli_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildVenvConsoleScriptAndPthStart(t *testing.T) {
	fythonBin := getFythonBinary(t)

	// 1. Create a real venv with `fython -m venv --without-pip`
	venvDir := filepath.Join(t.TempDir(), "app_venv")
	mkVenv := exec.Command(fythonBin, "-m", "venv", "--without-pip", venvDir)
	if out, err := mkVenv.CombinedOutput(); err != nil {
		t.Fatalf("fython -m venv failed: %v\n%s", err, string(out))
	}

	siteDir := filepath.Join(venvDir, "lib", "python3.15", "site-packages")

	// 2. Install a pure-Python CLI package with *.dist-info/entry_points.txt
	pkgDir := filepath.Join(siteDir, "greeter_cli")
	distDir := filepath.Join(siteDir, "greeter_cli-2.1.0.dist-info")
	extraDir := filepath.Join(siteDir, "extra_vendor")
	pycacheDir := filepath.Join(pkgDir, "__pycache__")
	for _, d := range []string{pkgDir, distDir, extraDir, pycacheDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Junk bytecode that should be filtered out by the bundler.
	if err := os.WriteFile(filepath.Join(pycacheDir, "cli.fython-315.pyc"), []byte("JUNK"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Extra module discovered via .pth path entry.
	if err := os.WriteFile(filepath.Join(extraDir, "vendor_helper.py"), []byte("TAG = 'VENDOR_PTH_OK'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// .pth file with both a relative path entry and an import line.
	if err := os.WriteFile(filepath.Join(siteDir, "vendor.pth"), []byte("extra_vendor\nimport builtins; builtins._PTH_RAN = True\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// PEP 829 .start file + paired .pth whose import line must be suppressed.
	if err := os.WriteFile(filepath.Join(siteDir, "startup_hook.py"), []byte(`
import builtins

def activate():
    builtins._START_RAN = "PEP829_ACTIVE"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siteDir, "startup_hook.start"), []byte("startup_hook:activate\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siteDir, "startup_hook.pth"), []byte("import builtins; builtins._SUPPRESSED_PTH_RAN = True\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Package source + metadata + console_scripts entry point.
	if err := os.WriteFile(filepath.Join(pkgDir, "__init__.py"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "cli.py"), []byte(`
import builtins
import importlib.metadata as md
import sys
import vendor_helper

def main():
    assert getattr(builtins, "_PTH_RAN", False) is True, "vendor.pth import did not run"
    assert getattr(builtins, "_START_RAN", None) == "PEP829_ACTIVE", "startup_hook.start did not run"
    assert not hasattr(builtins, "_SUPPRESSED_PTH_RAN"), "paired .pth import should be suppressed by PEP 829 .start"

    # Verify PEP 503 normalized importlib.metadata queries over virtual site-packages.zip
    v1 = md.version("greeter-cli")
    v2 = md.version("GREETER.CLI")
    assert v1 == "2.1.0" and v2 == "2.1.0", f"unexpected versions: {v1}, {v2}"

    eps = md.entry_points(group="console_scripts")
    ep_names = [ep.name for ep in eps]
    assert "greet" in ep_names, f"greet missing from console_scripts: {ep_names}"

    # Verify host decoy package is NOT importable (full standalone isolation)
    try:
        import host_decoy_pkg
        raise AssertionError("host_decoy_pkg leaked into standalone binary!")
    except ImportError:
        pass

    target = sys.argv[1] if len(sys.argv) > 1 else "none"
    print(f"GREET:{target}:{vendor_helper.TAG}:{v1}:{sys.argv[0]}")
    return 0
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "METADATA"), []byte("Metadata-Version: 2.1\nName: Greeter_CLI\nVersion: 2.1.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "entry_points.txt"), []byte("[console_scripts]\ngreet = greeter_cli.cli:main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Build standalone binaries via --script and --entry-point
	buildDir := t.TempDir()
	scriptBin := filepath.Join(buildDir, "greet_script_bin")
	epBin := filepath.Join(buildDir, "greet_ep_bin")

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"--script", []string{"build", "--venv", venvDir, "--script", "greet", "-o", scriptBin}},
		{"--entry-point", []string{"build", "--venv", venvDir, "--entry-point", "greeter_cli.cli:main", "-o", epBin}},
	} {
		cmd := exec.Command(fythonBin, tc.args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fython %s build failed: %v\n%s", tc.name, err, string(out))
		}
	}

	// 4. Copy binaries into an isolated directory with hostile host env (PYTHONPATH, VIRTUAL_ENV, cwd .venv)
	isolatedDir := t.TempDir()
	decoyDir := filepath.Join(isolatedDir, "decoy_pypath")
	decoyVenv := filepath.Join(isolatedDir, ".venv")
	decoySite := filepath.Join(decoyVenv, "lib", "python3.15", "site-packages")
	for _, d := range []string{decoyDir, decoySite} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(decoyDir, "host_decoy_pkg.py"), []byte("LEAKED = True\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(decoyVenv, "pyvenv.cfg"), []byte("home = /usr/bin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(decoySite, "host_decoy_pkg.py"), []byte("LEAKED = True\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	emptyHome := t.TempDir()
	for _, tc := range []struct {
		src  string
		name string
		arg  string
	}{
		{scriptBin, "greet_from_script", "world"},
		{epBin, "greet_from_ep", "fython"},
	} {
		raw, err := os.ReadFile(tc.src)
		if err != nil {
			t.Fatal(err)
		}
		deployed := filepath.Join(isolatedDir, tc.name)
		if err := os.WriteFile(deployed, raw, 0o755); err != nil {
			t.Fatal(err)
		}

		runCmd := exec.Command(deployed, tc.arg)
		runCmd.Dir = isolatedDir
		runCmd.Env = []string{
			"HOME=" + emptyHome,
			"PATH=",
			"PYTHONPATH=" + decoyDir,
			"VIRTUAL_ENV=" + decoyVenv,
		}
		var stdout, stderr bytes.Buffer
		runCmd.Stdout = &stdout
		runCmd.Stderr = &stderr
		if err := runCmd.Run(); err != nil {
			t.Fatalf("%s execution failed: %v\nstdout: %s\nstderr: %s", tc.name, err, stdout.String(), stderr.String())
		}
		want := "GREET:" + tc.arg + ":VENDOR_PTH_OK:2.1.0:" + deployed
		if got := strings.TrimSpace(stdout.String()); got != want {
			t.Fatalf("%s stdout = %q, want %q", tc.name, got, want)
		}
	}
}

func TestBuildVenvNativeExtensionGuardrail(t *testing.T) {
	fythonBin := getFythonBinary(t)

	venvDir := filepath.Join(t.TempDir(), "native_venv")
	siteDir := filepath.Join(venvDir, "lib", "python3.15", "site-packages")
	if err := os.MkdirAll(siteDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(venvDir, "pyvenv.cfg"), []byte("home = /usr/bin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siteDir, "pure_app.py"), []byte("def run():\n    print('FALLBACK_OK')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siteDir, "_speedups.cpython-315-x86_64-linux-gnu.so"), []byte("ELF_STUB"), 0o644); err != nil {
		t.Fatal(err)
	}

	outBin := filepath.Join(t.TempDir(), "native_test_bin")

	// Default build must fail with an actionable error listing the .so and --allow-native.
	failCmd := exec.Command(fythonBin, "build", "--venv", venvDir, "--entry-point", "pure_app:run", "-o", outBin)
	out, err := failCmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected build to fail on native .so without --allow-native, output:\n%s", string(out))
	}
	if !strings.Contains(string(out), "_speedups.cpython-315-x86_64-linux-gnu.so") || !strings.Contains(string(out), "--allow-native") {
		t.Fatalf("expected actionable error mentioning .so and --allow-native, got:\n%s", string(out))
	}

	// With --allow-native, build must warn and produce a working standalone binary.
	okCmd := exec.Command(fythonBin, "build", "--venv", venvDir, "--entry-point", "pure_app:run", "--allow-native", "-o", outBin)
	var okOut, okErr bytes.Buffer
	okCmd.Stdout = &okOut
	okCmd.Stderr = &okErr
	if err := okCmd.Run(); err != nil {
		t.Fatalf("build with --allow-native failed: %v\nstderr: %s", err, okErr.String())
	}
	if !strings.Contains(okErr.String(), "Warning: skipping") {
		t.Errorf("expected warning on stderr with --allow-native, got: %s", okErr.String())
	}

	runCmd := exec.Command(outBin)
	runCmd.Dir = t.TempDir()
	runCmd.Env = []string{"HOME=" + t.TempDir(), "PATH="}
	runOut, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("built binary failed: %v\n%s", err, string(runOut))
	}
	if strings.TrimSpace(string(runOut)) != "FALLBACK_OK" {
		t.Fatalf("got %q, want FALLBACK_OK", string(runOut))
	}
}
