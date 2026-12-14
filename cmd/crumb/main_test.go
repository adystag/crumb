package main_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/adystag/crumb/internal/baseline"
)

func TestCrumbBinaryIntegration(t *testing.T) {
	binPath := filepath.Join(t.TempDir(), "crumb")
	build := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}

	root := t.TempDir()
	usrBin := filepath.Join(root, "usr", "bin")
	localBin := filepath.Join(root, "usr", "local", "bin")
	if err := os.MkdirAll(usrBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	binLink := filepath.Join(root, "bin")
	if err := os.Symlink(usrBin, binLink); err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{
		filepath.Join(usrBin, "python3"),
		filepath.Join(localBin, "python3"),
	} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	isolatedEnv := func(t *testing.T, pathEnv string) []string {
		t.Helper()
		base := t.TempDir()
		return []string{
			"HOME=" + filepath.Join(base, "home"),
			"XDG_CONFIG_HOME=" + filepath.Join(base, "config"),
			"XDG_STATE_HOME=" + filepath.Join(base, "state"),
			"XDG_DATA_HOME=" + filepath.Join(base, "data"),
			"NVM_DIR=" + filepath.Join(base, "missing-nvm"),
			"PATH=" + pathEnv,
		}
	}

	t.Run("default audit", func(t *testing.T) {
		cmd := exec.Command(binPath)
		cmd.Env = isolatedEnv(t, binLink+":"+localBin+":"+usrBin)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("crumb failed: %v (stderr=%q)", err, stderr.String())
		}

		wantNotice := "crumb: no baseline found; listing all discovered entries (run 'crumb init' to create one)\n"
		if stderr.String() != wantNotice {
			t.Errorf("stderr = %q, want %q", stderr.String(), wantNotice)
		}
		lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
		if len(lines) != 2 {
			t.Fatalf("got %d lines, want 2:\n%s", len(lines), stdout.String())
		}
	})

	t.Run("version flag", func(t *testing.T) {
		cmd := exec.Command(binPath, "--version")
		cmd.Env = isolatedEnv(t, "")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("crumb --version failed: %v", err)
		}
		if !strings.HasPrefix(string(out), "crumb ") {
			t.Errorf("version output = %q, want prefix 'crumb '", string(out))
		}
	})

	t.Run("invalid concurrency exits 1", func(t *testing.T) {
		cmd := exec.Command(binPath, "-j", "0")
		cmd.Env = isolatedEnv(t, "")
		err := cmd.Run()
		if err == nil {
			t.Fatalf("expected non-zero exit for -j 0")
		}
		exitErr, ok := err.(*exec.ExitError)
		if !ok || exitErr.ExitCode() != 1 {
			t.Errorf("exit = %v, want exit code 1", err)
		}
	})

	t.Run("baseline init status and diff lifecycle", func(t *testing.T) {
		env := isolatedEnv(t, binLink+":"+localBin+":"+usrBin)
		stateDir := strings.TrimPrefix(env[2], "XDG_STATE_HOME=")

		// status before init
		statusCmd := exec.Command(binPath, "status")
		statusCmd.Env = env
		statusOut, err := statusCmd.Output()
		if err != nil {
			t.Fatalf("crumb status (before init) failed: %v", err)
		}
		if !strings.Contains(string(statusOut), filepath.Join(stateDir, "crumb", "baseline.json")) {
			t.Errorf("status output = %q, want default XDG baseline path", string(statusOut))
		}

		// init
		initCmd := exec.Command(binPath, "init")
		initCmd.Env = env
		if out, err := initCmd.CombinedOutput(); err != nil {
			t.Fatalf("crumb init failed: %v\n%s", err, out)
		}

		// audit after init shows nothing
		auditCmd := exec.Command(binPath)
		auditCmd.Env = env
		var stdout, stderr bytes.Buffer
		auditCmd.Stdout = &stdout
		auditCmd.Stderr = &stderr
		if err := auditCmd.Run(); err != nil {
			t.Fatalf("crumb audit failed: %v (stderr=%q)", err, stderr.String())
		}
		if stdout.Len() != 0 || stderr.Len() != 0 {
			t.Errorf("expected empty stdout/stderr after init, got stdout=%q stderr=%q", stdout.String(), stderr.String())
		}

		// add new executable and verify only it appears
		addedBin := filepath.Join(localBin, "rg")
		if err := os.WriteFile(addedBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Remove(addedBin) }()

		stdout.Reset()
		stderr.Reset()
		audit2 := exec.Command(binPath)
		audit2.Env = env
		audit2.Stdout = &stdout
		audit2.Stderr = &stderr
		if err := audit2.Run(); err != nil {
			t.Fatalf("crumb audit2 failed: %v (stderr=%q)", err, stderr.String())
		}
		if !strings.Contains(stdout.String(), addedBin) || strings.Contains(stdout.String(), "python3") {
			t.Errorf("audit2 stdout = %q, want only %q", stdout.String(), addedBin)
		}

		// status after init shows 2 baselined entries
		status2 := exec.Command(binPath, "status")
		status2.Env = env
		status2Out, err := status2.Output()
		if err != nil {
			t.Fatalf("crumb status (after init) failed: %v", err)
		}
		if !strings.Contains(string(status2Out), "Entries:  2") {
			t.Errorf("status2 output = %q, want 'Entries:  2'", string(status2Out))
		}
	})

	t.Run("json output populated and empty", func(t *testing.T) {
		cmd := exec.Command(binPath, "--json")
		cmd.Env = isolatedEnv(t, binLink+":"+localBin+":"+usrBin)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("crumb --json failed: %v (stderr=%q)", err, stderr.String())
		}
		var items []map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &items); err != nil {
			t.Fatalf("stdout invalid JSON: %v\n%s", err, stdout.String())
		}
		if len(items) != 2 {
			t.Fatalf("got %d JSON items, want 2", len(items))
		}
		if !strings.Contains(stderr.String(), "no baseline found") {
			t.Errorf("expected notice on stderr, got %q", stderr.String())
		}

		emptyCmd := exec.Command(binPath, "--json")
		emptyCmd.Env = isolatedEnv(t, t.TempDir())
		var emptyOut, emptyErr bytes.Buffer
		emptyCmd.Stdout = &emptyOut
		emptyCmd.Stderr = &emptyErr
		if err := emptyCmd.Run(); err != nil {
			t.Fatalf("crumb --json (empty) failed: %v (stderr=%q)", err, emptyErr.String())
		}
		if strings.TrimSpace(emptyOut.String()) != "[]" {
			t.Errorf("empty --json stdout = %q, want []", emptyOut.String())
		}
	})

	t.Run("plain output", func(t *testing.T) {
		cmd := exec.Command(binPath, "--plain")
		cmd.Env = isolatedEnv(t, binLink+":"+localBin+":"+usrBin)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("crumb --plain failed: %v (stderr=%q)", err, stderr.String())
		}
		lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
		if len(lines) != 2 {
			t.Fatalf("got %d lines, want 2:\n%s", len(lines), stdout.String())
		}
		for _, line := range lines {
			if strings.Contains(line, " ") || strings.Contains(line, "[path]") {
				t.Errorf("unexpected extra formatting in plain line %q", line)
			}
		}
		if !strings.Contains(stderr.String(), "no baseline found") {
			t.Errorf("expected notice on stderr, got %q", stderr.String())
		}
	})

	t.Run("json and plain conflict exits 1", func(t *testing.T) {
		cmd := exec.Command(binPath, "--json", "--plain")
		cmd.Env = isolatedEnv(t, binLink)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		if err == nil {
			t.Fatalf("expected non-zero exit for --json --plain")
		}
		exitErr, ok := err.(*exec.ExitError)
		if !ok || exitErr.ExitCode() != 1 {
			t.Errorf("exit = %v, want exit code 1", err)
		}
		if stdout.Len() != 0 {
			t.Errorf("expected empty stdout, got %q", stdout.String())
		}
		if stderr.Len() == 0 {
			t.Errorf("expected error on stderr")
		}
	})
}

func buildTestBinary(t *testing.T) string {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "crumb")
	build := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}
	return binPath
}

func exitCodeFromErr(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("unexpected non-ExitError: %v", err)
	}
	return exitErr.ExitCode()
}

func TestCrumbMultiSourceAndFailureModesBinaryIntegration(t *testing.T) {
	binPath := buildTestBinary(t)

	root := t.TempDir()
	homeDir := filepath.Join(root, "home")
	usrBin := filepath.Join(root, "usr", "bin")
	cargoBin := filepath.Join(root, "cargo", "bin")
	nvmDir := filepath.Join(root, ".nvm")
	nvmV22Bin := filepath.Join(nvmDir, "versions", "node", "v22.14.0", "bin")
	flatpakUserDir := filepath.Join(root, "user-flatpak")
	exportsBin := filepath.Join(flatpakUserDir, "exports", "bin")
	flatpakSysDir := filepath.Join(root, "sys-flatpak")
	xdgConfig := filepath.Join(root, "xdg-config")
	xdgState := filepath.Join(root, "xdg-state")

	for _, d := range []string{homeDir, usrBin, cargoBin, nvmV22Bin, exportsBin, flatpakSysDir, xdgConfig, xdgState} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeExec := func(p, body string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeExec(filepath.Join(usrBin, "rg"), "#!/bin/sh\n")
	writeExec(filepath.Join(nvmV22Bin, "node"), "#!/bin/sh\n")
	writeExec(filepath.Join(cargoBin, "bat"), "#!/bin/sh\n")
	writeExec(filepath.Join(exportsBin, "org.mozilla.firefox"), "#!/bin/sh\n")

	catBin, err := exec.LookPath("cat")
	if err != nil {
		t.Fatalf("LookPath(cat): %v", err)
	}

	flatpakMode := filepath.Join(root, "flatpak.mode")
	flatpakTSV := filepath.Join(root, "flatpak.tsv")
	if err := os.WriteFile(flatpakTSV, []byte("org.mozilla.firefox\tx86_64\tstable\tflathub\tuser\tFirefox\t133.0\t240.0 MB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flatpakMode, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	flatpakBin := filepath.Join(usrBin, "flatpak")
	writeExec(flatpakBin, "#!/bin/sh\nif [ \"$("+catBin+" '"+flatpakMode+"')\" = 'fail' ]; then\n  echo 'flatpak binary error' >&2\n  exit 1\nfi\n"+catBin+" '"+flatpakTSV+"'\n")

	cargoNDJSON := filepath.Join(root, "cargo.ndjson")
	if err := os.WriteFile(cargoNDJSON, []byte("{\"path\":\""+filepath.Join(cargoBin, "bat")+"\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cargoScript := filepath.Join(root, "cargo-plugin.sh")
	writeExec(cargoScript, "#!/bin/sh\n"+catBin+" '"+cargoNDJSON+"'\n")

	brokenScript := filepath.Join(root, "broken-plugin.sh")
	writeExec(brokenScript, "#!/bin/sh\necho 'broken plugin stderr' >&2\nexit 5\n")

	healthyCfg := filepath.Join(root, "healthy.jsonc")
	if err := os.WriteFile(healthyCfg, []byte(`{
		"concurrency": 2,
		"plugins": [{"name": "cargo", "command": ["`+cargoScript+`"]}]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	partialCfg := filepath.Join(root, "partial.jsonc")
	if err := os.WriteFile(partialCfg, []byte(`{
		"concurrency": 2,
		"plugins": [
			{"name": "cargo", "command": ["`+cargoScript+`"]},
			{"name": "broken", "command": ["`+brokenScript+`"]}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	totalFailCfg := filepath.Join(root, "totalfail.jsonc")
	if err := os.WriteFile(totalFailCfg, []byte(`{
		"sources": {"path": {"enabled": false}, "nvm": {"enabled": false}},
		"plugins": [{"name": "broken", "command": ["`+brokenScript+`"]}]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	pathEnv := strings.Join([]string{usrBin, cargoBin, nvmV22Bin, exportsBin}, ":")
	baseEnv := []string{
		"HOME=" + homeDir,
		"PATH=" + pathEnv,
		"NVM_DIR=" + nvmDir,
		"FLATPAK_USER_DIR=" + flatpakUserDir,
		"FLATPAK_SYSTEM_DIR=" + flatpakSysDir,
		"XDG_CONFIG_HOME=" + xdgConfig,
		"XDG_STATE_HOME=" + xdgState,
	}

	baselinePath := filepath.Join(xdgState, "crumb", "baseline.json")

	runCmd := func(env []string, args ...string) (int, string, string) {
		t.Helper()
		cmd := exec.Command(binPath, args...)
		cmd.Env = env
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		code := exitCodeFromErr(t, cmd.Run())
		return code, stdout.String(), stderr.String()
	}

	// 1. Healthy init records only baselined sources (cargo + path), skipping live built-ins (nvm, flatpak).
	code, _, stderr := runCmd(baseEnv, "init", "--config", healthyCfg)
	if code != 0 {
		t.Fatalf("healthy init exit = %d, want 0 (stderr=%q)", code, stderr)
	}
	b, err := baseline.Load(baselinePath)
	if err != nil {
		t.Fatalf("baseline.Load() error: %v", err)
	}
	if strings.Join(b.Sources, ",") != "cargo,path" {
		t.Errorf("baseline sources = %v, want [cargo path]", b.Sources)
	}

	// Post-init audit exits 0 and emits live flatpak + nvm version + active $NVM_DIR path binary (no stderr).
	nvmV22Dir := filepath.Dir(nvmV22Bin)
	code, stdout, stderr := runCmd(baseEnv, "--config", healthyCfg)
	if code != 0 || stderr != "" {
		t.Fatalf("post-init audit got code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	for _, want := range []string{"[flatpak]", "org.mozilla.firefox (user, stable)", "[nvm]", nvmV22Dir, "[path]", filepath.Join(nvmV22Bin, "node")} {
		if !strings.Contains(stdout, want) {
			t.Errorf("post-init audit stdout missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "[exempt]") {
		t.Errorf("post-init audit stdout must not contain [exempt]:\n%s", stdout)
	}

	// Drift across all 4 ecosystems surfaces in canonical (source, id) order.
	writeExec(filepath.Join(usrBin, "fd"), "#!/bin/sh\n")
	writeExec(filepath.Join(nvmV22Bin, "tsc"), "#!/bin/sh\n")
	writeExec(filepath.Join(cargoBin, "eza"), "#!/bin/sh\n")
	if err := os.WriteFile(cargoNDJSON, []byte(
		"{\"path\":\""+filepath.Join(cargoBin, "bat")+"\"}\n"+
			"{\"path\":\""+filepath.Join(cargoBin, "eza")+"\"}\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flatpakTSV, []byte(
		"org.mozilla.firefox\tx86_64\tstable\tflathub\tuser\tFirefox\t133.0\t240.0 MB\n"+
			"org.gimp.GIMP\tx86_64\tstable\tflathub\tsystem\tGIMP\t2.10.38\t12.0 kB\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr = runCmd(baseEnv, "--config", healthyCfg, "--json")
	if code != 0 {
		t.Fatalf("healthy drift audit exit = %d, want 0 (stderr=%q)", code, stderr)
	}
	var driftItems []map[string]any
	if err := json.Unmarshal([]byte(stdout), &driftItems); err != nil {
		t.Fatalf("drift stdout invalid JSON: %v\n%s", err, stdout)
	}
	if len(driftItems) != 7 {
		t.Fatalf("drift items = %d (%+v), want 7", len(driftItems), driftItems)
	}

	// 2. ErrUnavailable: absent nvm and flatpak omitted from baseline on init without error.
	unavailBaseline := filepath.Join(root, "unavail-baseline.json")
	unavailEnv := []string{
		"HOME=" + homeDir,
		"PATH=" + strings.Join([]string{cargoBin}, ":"), // no flatpak binary
		"NVM_DIR=" + filepath.Join(root, "missing-nvm"),
		"XDG_CONFIG_HOME=" + xdgConfig,
		"XDG_STATE_HOME=" + xdgState,
	}
	code, _, stderr = runCmd(unavailEnv, "init", "--config", healthyCfg, "--baseline", unavailBaseline)
	if code != 0 || stderr != "" {
		t.Fatalf("ErrUnavailable init got code=%d stderr=%q, want 0 empty", code, stderr)
	}
	ub, err := baseline.Load(unavailBaseline)
	if err != nil {
		t.Fatalf("Load(unavailBaseline) error: %v", err)
	}
	if strings.Join(ub.Sources, ",") != "cargo,path" {
		t.Errorf("unavail baseline sources = %v, want [cargo path]", ub.Sources)
	}

	// 3. All-or-nothing init: failing broken plugin aborts init and leaves baseline.json untouched.
	origBytes, err := os.ReadFile(baselinePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flatpakMode, []byte("fail"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = runCmd(baseEnv, "init", "--force", "--config", partialCfg)
	if code != 1 {
		t.Fatalf("failing init exit = %d, want 1", code)
	}
	if stdout != "" {
		t.Errorf("failing init stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "broken plugin stderr") {
		t.Errorf("failing init stderr = %q, want broken plugin stderr", stderr)
	}
	afterBytes, err := os.ReadFile(baselinePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterBytes) != string(origBytes) {
		t.Errorf("baseline.json was modified despite failing init")
	}

	// 4. Partial failure audit exits 2, prints failing errors to stderr, emits deduplicated/diffed entries,
	//    and never leaks flatpak exports/bin into [path].
	code, stdout, stderr = runCmd(baseEnv, "--config", partialCfg)
	if code != 2 {
		t.Fatalf("partial failure audit exit = %d, want 2 (stderr=%q)", code, stderr)
	}
	if !strings.Contains(stderr, "flatpak binary error") || !strings.Contains(stderr, "broken plugin stderr") {
		t.Errorf("partial failure stderr = %q, want both source errors", stderr)
	}
	for _, want := range []string{"[cargo]", "[nvm]", "[path]", filepath.Join(usrBin, "fd"), filepath.Join(nvmV22Bin, "tsc"), filepath.Join(cargoBin, "eza")} {
		if !strings.Contains(stdout, want) {
			t.Errorf("partial failure stdout missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, filepath.Join(exportsBin, "org.mozilla.firefox")) {
		t.Errorf("exports/bin wrapper leaked into [path] during flatpak failure:\n%s", stdout)
	}

	// 5. Total failure audit exits 1 with completely empty stdout (even --json).
	code, stdout, stderr = runCmd(baseEnv, "--config", totalFailCfg, "--json")
	if code != 1 {
		t.Fatalf("total failure audit exit = %d, want 1 (stderr=%q)", code, stderr)
	}
	if stdout != "" {
		t.Errorf("total failure stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "flatpak binary error") || !strings.Contains(stderr, "broken plugin stderr") {
		t.Errorf("total failure stderr = %q, want both source errors", stderr)
	}
}

func TestCrumbSignalCancellationBinaryIntegration(t *testing.T) {
	binPath := buildTestBinary(t)

	for _, tc := range []struct {
		name     string
		sig      syscall.Signal
		wantCode int
	}{
		{name: "SIGINT", sig: syscall.SIGINT, wantCode: 130},
		{name: "SIGTERM", sig: syscall.SIGTERM, wantCode: 143},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			homeDir := filepath.Join(root, "home")
			stateDir := filepath.Join(root, "state")
			cfgDir := filepath.Join(root, "config")
			pathDir := filepath.Join(root, "bin")
			for _, d := range []string{homeDir, stateDir, cfgDir, pathDir} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}

			baselineDir := filepath.Join(stateDir, "crumb")
			if err := os.MkdirAll(baselineDir, 0o755); err != nil {
				t.Fatal(err)
			}
			baselinePath := filepath.Join(baselineDir, "baseline.json")
			origContent := []byte(`{"schema_version":1,"created_at":"2026-12-10T00:00:00Z","crumb_version":"0.1.0","sources":["path"],"items":[]}` + "\n")
			if err := os.WriteFile(baselinePath, origContent, 0o600); err != nil {
				t.Fatal(err)
			}

			readyTmp := filepath.Join(root, "ready.tmp")
			readyFile := filepath.Join(root, "ready.pid")
			slowPlugin := filepath.Join(root, "slow-plugin.sh")
			script := "#!/bin/sh\nsleep 30 &\nchild=$!\nprintf '%s\\n' \"$child\" > '" + readyTmp + "'\nmv '" + readyTmp + "' '" + readyFile + "'\nwait \"$child\"\n"
			if err := os.WriteFile(slowPlugin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}

			cfgPath := filepath.Join(root, "config.jsonc")
			cfgBody := `{
				"sources": {"nvm": {"enabled": false}, "flatpak": {"enabled": false}},
				"plugins": [{"name": "slow", "command": ["` + slowPlugin + `"], "timeout": "30s"}]
			}`
			if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command(binPath, "init", "--force", "--config", cfgPath, "--baseline", baselinePath)
			cmd.Env = []string{
				"HOME=" + homeDir,
				"PATH=" + os.Getenv("PATH"),
				"XDG_CONFIG_HOME=" + cfgDir,
				"XDG_STATE_HOME=" + stateDir,
			}
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr

			if err := cmd.Start(); err != nil {
				t.Fatalf("cmd.Start() error: %v", err)
			}

			var childPID int
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if raw, err := os.ReadFile(readyFile); err == nil {
					pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw)))
					if convErr == nil && pid > 0 {
						childPID = pid
						break
					}
				}
				time.Sleep(10 * time.Millisecond)
			}
			if childPID == 0 {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				t.Fatalf("slow plugin did not become ready within 5s (stderr=%q)", stderr.String())
			}

			if err := cmd.Process.Signal(tc.sig); err != nil {
				t.Fatalf("Signal(%v) error: %v", tc.sig, err)
			}

			code := exitCodeFromErr(t, cmd.Wait())
			if code != tc.wantCode {
				t.Errorf("exit code = %d, want %d (stdout=%q stderr=%q)", code, tc.wantCode, stdout.String(), stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("expected empty stdout on signal cancel, got %q", stdout.String())
			}

			afterBytes, err := os.ReadFile(baselinePath)
			if err != nil {
				t.Fatal(err)
			}
			if string(afterBytes) != string(origContent) {
				t.Errorf("existing baseline modified after %v", tc.sig)
			}
			dirEntries, err := os.ReadDir(baselineDir)
			if err != nil {
				t.Fatal(err)
			}
			if len(dirEntries) != 1 || dirEntries[0].Name() != "baseline.json" {
				t.Errorf("unexpected leftover files in baseline dir: %v", dirEntries)
			}

			// Verify the grandchild sleep process in the plugin's process group was killed.
			killDeadline := time.Now().Add(2 * time.Second)
			for {
				err := syscall.Kill(childPID, 0)
				if errors.Is(err, syscall.ESRCH) {
					break
				}
				if time.Now().After(killDeadline) {
					_ = syscall.Kill(childPID, syscall.SIGKILL)
					t.Fatalf("plugin child process %d survived %v cancellation", childPID, tc.sig)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}
