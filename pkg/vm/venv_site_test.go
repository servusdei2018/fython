package vm_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVenvModuleCLIAndLayout(t *testing.T) {
	fythonBin := buildFythonBinary(t)
	resolvedFython, err := filepath.EvalSymlinks(fythonBin)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("create venv with --without-pip and --prompt", func(t *testing.T) {
		venvDir := filepath.Join(t.TempDir(), "myenv")
		stdout, stderr, code := runFythonCLI(t, "", nil, "-m", "venv", "--without-pip", "--prompt", "myproj", venvDir)
		if code != 0 {
			t.Fatalf("fython -m venv failed (exit %d)\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		if strings.TrimSpace(stderr) != "" {
			t.Fatalf("expected clean stderr with --without-pip, got: %s", stderr)
		}

		// Verify pyvenv.cfg fields.
		cfgRaw, err := os.ReadFile(filepath.Join(venvDir, "pyvenv.cfg"))
		if err != nil {
			t.Fatalf("missing pyvenv.cfg: %v", err)
		}
		cfg := string(cfgRaw)
		for _, want := range []string{
			"home = " + filepath.Dir(resolvedFython),
			"include-system-site-packages = false",
			"version = 3.15.0",
			"executable = " + resolvedFython,
			"command = ",
			"prompt = myproj",
		} {
			if !strings.Contains(cfg, want) {
				t.Errorf("pyvenv.cfg missing %q:\n%s", want, cfg)
			}
		}

		// Verify bin/ executables and activate scripts.
		binDir := filepath.Join(venvDir, "bin")
		for _, exe := range []string{"python", "python3", "python3.15", "fython"} {
			p := filepath.Join(binDir, exe)
			fi, err := os.Lstat(p)
			if err != nil {
				t.Fatalf("missing %s: %v", p, err)
			}
			if runtime.GOOS != "windows" && fi.Mode()&os.ModeSymlink == 0 {
				t.Errorf("expected %s to be a symlink by default", p)
			}
		}
		for _, script := range []string{"activate", "activate.csh", "activate.fish"} {
			raw, err := os.ReadFile(filepath.Join(binDir, script))
			if err != nil {
				t.Fatalf("missing %s: %v", script, err)
			}
			if !strings.Contains(string(raw), venvDir) || !strings.Contains(string(raw), "myproj") {
				t.Errorf("%s missing venv dir or prompt:\n%s", script, string(raw))
			}
		}

		// Install a synthetic pure-Python package + dist-info into site-packages.
		siteDir := filepath.Join(venvDir, "lib", "python3.15", "site-packages")
		pkgDir := filepath.Join(siteDir, "sample_pkg")
		distDir := filepath.Join(siteDir, "sample_pkg-1.2.3.dist-info")
		if err := os.MkdirAll(pkgDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(distDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pkgDir, "__init__.py"), []byte("VALUE = 42\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(distDir, "METADATA"), []byte("Metadata-Version: 2.1\nName: sample-pkg\nVersion: 1.2.3\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		// Run <venv>/bin/python even while a different VIRTUAL_ENV is set in the environment:
		// pyvenv.cfg adjacent to symlink-preserved sys.executable must take precedence.
		otherVenv := t.TempDir()
		venvPython := filepath.Join(binDir, "python")
		checkCode := `
import importlib.metadata as md
import os
import site
import sys
import sample_pkg

assert sys.executable == ` + quotePy(venvPython) + `, f"sys.executable={sys.executable}"
assert sys._base_executable == ` + quotePy(resolvedFython) + `, f"sys._base_executable={sys._base_executable}"
assert sys.prefix == ` + quotePy(venvDir) + `, f"sys.prefix={sys.prefix}"
assert sys.base_prefix != sys.prefix, f"base_prefix should differ from prefix: {sys.base_prefix}"
assert ` + quotePy(siteDir) + ` in sys.path, f"site-packages missing from sys.path: {sys.path}"
assert sample_pkg.VALUE == 42
assert md.version("sample-pkg") == "1.2.3"
names = [d.metadata["Name"] for d in md.distributions()]
assert "sample-pkg" in names, f"sample-pkg missing from distributions: {names}"
assert site.ENABLE_USER_SITE is False
print("VENV_RUN_OK")
`
		cmd := exec.Command(venvPython, "-c", checkCode)
		cmd.Env = append(os.Environ(), "VIRTUAL_ENV="+otherVenv)
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		if err := cmd.Run(); err != nil {
			t.Fatalf("venv python failed: %v\nstdout: %s\nstderr: %s", err, outBuf.String(), errBuf.String())
		}
		if strings.TrimSpace(outBuf.String()) != "VENV_RUN_OK" {
			t.Fatalf("unexpected stdout: %q", outBuf.String())
		}
	})

	t.Run("default without --without-pip prints actionable hint and exits 0", func(t *testing.T) {
		venvDir := filepath.Join(t.TempDir(), "env_hint")
		stdout, stderr, code := runFythonCLI(t, "", nil, "-m", "venv", venvDir)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		if !strings.Contains(stderr, "--without-pip") || !strings.Contains(stderr, "uv pip install") {
			t.Fatalf("expected actionable stderr hint mentioning --without-pip and uv pip install, got:\n%s", stderr)
		}
		if _, err := os.Stat(filepath.Join(venvDir, "pyvenv.cfg")); err != nil {
			t.Fatalf("expected working venv with pyvenv.cfg: %v", err)
		}
	})

	t.Run("--copies, --clear, --upgrade, and --system-site-packages", func(t *testing.T) {
		venvDir := filepath.Join(t.TempDir(), "env_flags")
		if err := os.MkdirAll(venvDir, 0o755); err != nil {
			t.Fatal(err)
		}
		staleFile := filepath.Join(venvDir, "stale.txt")
		if err := os.WriteFile(staleFile, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}

		_, stderr, code := runFythonCLI(t, "", nil, "-m", "venv", "--without-pip", "--copies", "--clear", "--system-site-packages", venvDir)
		if code != 0 {
			t.Fatalf("--copies --clear failed (exit %d): %s", code, stderr)
		}
		if _, err := os.Stat(staleFile); !os.IsNotExist(err) {
			t.Fatalf("expected --clear to remove stale.txt")
		}
		fi, err := os.Lstat(filepath.Join(venvDir, "bin", "python"))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			t.Errorf("expected --copies to create a regular executable copy, not a symlink")
		}
		cfgRaw, err := os.ReadFile(filepath.Join(venvDir, "pyvenv.cfg"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(cfgRaw), "include-system-site-packages = true") {
			t.Errorf("expected include-system-site-packages = true in pyvenv.cfg:\n%s", string(cfgRaw))
		}

		// --upgrade on existing venv should succeed.
		_, stderr, code = runFythonCLI(t, "", nil, "-m", "venv", "--without-pip", "--upgrade", venvDir)
		if code != 0 {
			t.Fatalf("--upgrade failed (exit %d): %s", code, stderr)
		}
	})

	t.Run("venv Python API create and EnvBuilder", func(t *testing.T) {
		dir1 := filepath.Join(t.TempDir(), "api_create")
		dir2 := filepath.Join(t.TempDir(), "api_builder")
		code := `
import os, venv
venv.create(` + quotePy(dir1) + `, with_pip=False, symlinks=True)
assert os.path.isfile(os.path.join(` + quotePy(dir1) + `, "pyvenv.cfg"))
b = venv.EnvBuilder(with_pip=False, symlinks=True, prompt="builder_prompt")
b.create(` + quotePy(dir2) + `)
with open(os.path.join(` + quotePy(dir2) + `, "pyvenv.cfg")) as f:
    assert "prompt = builder_prompt" in f.read()
print("VENV_API_OK")
`
		stdout, stderr, exitCode := runFythonCLI(t, "", nil, "-c", code)
		if exitCode != 0 {
			t.Fatalf("venv API failed (exit %d)\nstdout: %s\nstderr: %s", exitCode, stdout, stderr)
		}
		if strings.TrimSpace(stdout) != "VENV_API_OK" {
			t.Fatalf("unexpected stdout: %q", stdout)
		}
	})
}

func TestStandaloneUserSiteAndIsolation(t *testing.T) {
	fythonBin := buildFythonBinary(t)

	// Set up a synthetic HOME with ~/.local/lib/python3.15/site-packages
	homeDir := t.TempDir()
	userSite := filepath.Join(homeDir, ".local", "lib", "python3.15", "site-packages")
	if err := os.MkdirAll(userSite, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userSite, "user_only_mod.py"), []byte("MARKER = 'FROM_USER_SITE'\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Custom PYTHONUSERBASE
	customBase := t.TempDir()
	customSite := filepath.Join(customBase, "lib", "python3.15", "site-packages")
	if err := os.MkdirAll(customSite, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customSite, "custom_base_mod.py"), []byte("MARKER = 'FROM_CUSTOM_BASE'\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runIsolated := func(env []string, workdir string, args ...string) (string, string, int) {
		t.Helper()
		cmd := exec.Command(fythonBin, args...)
		cmd.Dir = workdir
		cmd.Env = env
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		err := cmd.Run()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				t.Fatalf("exec failed: %v", err)
			}
		}
		return outBuf.String(), errBuf.String(), code
	}

	cleanWorkDir := t.TempDir()
	baseEnv := []string{"HOME=" + homeDir, "PATH=/usr/bin:/bin"}

	// 1. Default standalone fython discovers ~/.local/lib/python3.15/site-packages
	stdout, stderr, code := runIsolated(baseEnv, cleanWorkDir, "-c", `
import site, sys, user_only_mod
assert site.ENABLE_USER_SITE is True
assert site.getusersitepackages() == `+quotePy(userSite)+`
assert user_only_mod.MARKER == "FROM_USER_SITE"
print("USER_SITE_OK")
`)
	if code != 0 || strings.TrimSpace(stdout) != "USER_SITE_OK" {
		t.Fatalf("default user site failed (code %d)\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}

	// 2. -s, -S, and -I must exclude user site-packages
	for _, flag := range []string{"-s", "-S", "-I"} {
		stdout, stderr, code = runIsolated(baseEnv, cleanWorkDir, flag, "-c", `
import sys
assert `+quotePy(userSite)+` not in sys.path, f"user site leaked under `+flag+`: {sys.path}"
try:
    import user_only_mod
    raise AssertionError("user_only_mod should not be importable under `+flag+`")
except ImportError:
    pass
print("ISOLATED_OK")
`)
		if code != 0 || strings.TrimSpace(stdout) != "ISOLATED_OK" {
			t.Fatalf("flag %s isolation failed (code %d)\nstdout: %s\nstderr: %s", flag, code, stdout, stderr)
		}
	}

	// 3. PYTHONUSERBASE honored by default, ignored under -E and -I
	envWithUserBase := append(append([]string(nil), baseEnv...), "PYTHONUSERBASE="+customBase)
	stdout, stderr, code = runIsolated(envWithUserBase, cleanWorkDir, "-c", `
import custom_base_mod
assert custom_base_mod.MARKER == "FROM_CUSTOM_BASE"
print("USERBASE_OK")
`)
	if code != 0 || strings.TrimSpace(stdout) != "USERBASE_OK" {
		t.Fatalf("PYTHONUSERBASE failed (code %d)\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	for _, flag := range []string{"-E", "-I"} {
		stdout, stderr, code = runIsolated(envWithUserBase, cleanWorkDir, flag, "-c", `
import sys
assert `+quotePy(customSite)+` not in sys.path, f"PYTHONUSERBASE leaked under `+flag+`: {sys.path}"
print("USERBASE_IGNORED_OK")
`)
		if code != 0 || strings.TrimSpace(stdout) != "USERBASE_IGNORED_OK" {
			t.Fatalf("PYTHONUSERBASE ignore under %s failed (code %d)\nstdout: %s\nstderr: %s", flag, code, stdout, stderr)
		}
	}

	// 4. Dev checkout directory (with go.mod and ./lib/) must not become sys.prefix or pollute sys.path
	devRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(devRepo, "go.mod"), []byte("module example.com/dev\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(devRepo, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(devRepo, "lib", "python3.15", "site-packages"), 0o755); err != nil {
		t.Fatal(err)
	}
	devBin := filepath.Join(devRepo, "bin", "fython")
	if err := os.Symlink(fythonBin, devBin); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(devBin, "-c", `
import site, sys
assert sys.prefix != `+quotePy(devRepo)+`, f"dev checkout became sys.prefix: {sys.prefix}"
assert all(`+quotePy(filepath.Join(devRepo, "lib"))+` not in p for p in sys.path), f"dev ./lib leaked into sys.path: {sys.path}"
assert all(`+quotePy(filepath.Join(devRepo, "lib"))+` not in p for p in site.getsitepackages()), f"dev ./lib leaked into getsitepackages: {site.getsitepackages()}"
print("DEV_TREE_CLEAN")
`)
	cmd.Dir = devRepo
	cmd.Env = baseEnv
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		t.Fatalf("dev tree check failed: %v\nstdout: %s\nstderr: %s", err, outBuf.String(), errBuf.String())
	}
	if strings.TrimSpace(outBuf.String()) != "DEV_TREE_CLEAN" {
		t.Fatalf("unexpected stdout: %q", outBuf.String())
	}
}

func quotePy(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}
