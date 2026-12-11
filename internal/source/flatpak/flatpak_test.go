package flatpak_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/source"
	"github.com/adystag/crumb/internal/source/flatpak"
)

func writeFakeFlatpak(t *testing.T, dir, scriptBody string) string {
	t.Helper()
	bin := filepath.Join(dir, "flatpak")
	if err := os.WriteFile(bin, []byte(scriptBody), 0o755); err != nil {
		t.Fatalf("write fake flatpak: %v", err)
	}
	return bin
}

func TestSourceReturnsErrUnavailableWhenBinaryMissing(t *testing.T) {
	emptyDir := t.TempDir()
	src := flatpak.New(flatpak.Options{
		PathEnv: emptyDir,
	})

	if src.Name() != "flatpak" {
		t.Fatalf("Name() = %q, want %q", src.Name(), "flatpak")
	}

	entries, err := src.Discover(t.Context())
	if !errors.Is(err, source.ErrUnavailable) {
		t.Fatalf("Discover() error = %v, want source.ErrUnavailable", err)
	}
	if len(entries) != 0 {
		t.Errorf("Discover() entries = %v, want empty", entries)
	}

	// Also verify default PathEnv="" uses process PATH via exec.LookPath.
	t.Setenv("PATH", emptyDir)
	srcEnv := flatpak.New(flatpak.Options{})
	if _, err := srcEnv.Discover(t.Context()); !errors.Is(err, source.ErrUnavailable) {
		t.Fatalf("Discover() via PATH env error = %v, want source.ErrUnavailable", err)
	}
}

func TestSourceParsesMultiInstallationTSVAndSizes(t *testing.T) {
	binDir := t.TempDir()
	argsFile := filepath.Join(t.TempDir(), "args.txt")
	tsv := "" +
		"org.mozilla.firefox\tx86_64\tstable\tflathub\tuser\tFirefox\t133.0.3\t248.3 MB\n" +
		"\n" +
		"org.gimp.GIMP\tx86_64\tstable\tflathub\tsystem\tGNU Image Manipulation Program\t2.10.38\t12.4 kB\n" +
		"org.gnome.Calculator\taarch64\tbeta\tflathub-beta\tsystem (extra)\tCalculator\t\t512 bytes\n" +
		"com.example.NoSize\tx86_64\tmaster\tlocal\tuser\tExample App\t0.1\tunknown\n" +
		"com.example.IEC\tx86_64\tstable\tflathub\tuser\tIEC App\t1.0\t1.5\u00a0GiB\n"

	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" > %q
cat <<'EOF'
%sEOF
`, argsFile, tsv)
	writeFakeFlatpak(t, binDir, script)

	src := flatpak.New(flatpak.Options{PathEnv: binDir})
	entries, err := src.Discover(t.Context())
	if err != nil {
		t.Fatalf("Discover() unexpected error: %v", err)
	}

	gotArgs, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read argsFile: %v", err)
	}
	wantArgs := "list --app --columns=application,arch,branch,origin,installation,name,version,size\n"
	if string(gotArgs) != wantArgs {
		t.Errorf("flatpak args = %q, want %q", string(gotArgs), wantArgs)
	}

	if len(entries) != 5 {
		t.Fatalf("got %d entries, want 5: %+v", len(entries), entries)
	}

	assertEntry := func(idx int, wantID, wantName string, wantSize *int64, wantMeta map[string]string) {
		t.Helper()
		e := entries[idx]
		if e.Source != "flatpak" {
			t.Errorf("entries[%d].Source = %q, want %q", idx, e.Source, "flatpak")
		}
		if e.ID != wantID {
			t.Errorf("entries[%d].ID = %q, want %q", idx, e.ID, wantID)
		}
		if e.Name != wantName {
			t.Errorf("entries[%d].Name = %q, want %q", idx, e.Name, wantName)
		}
		if e.Path != "" {
			t.Errorf("entries[%d].Path = %q, want empty", idx, e.Path)
		}
		switch {
		case wantSize == nil && e.Size != nil:
			t.Errorf("entries[%d].Size = %d, want nil", idx, *e.Size)
		case wantSize != nil && e.Size == nil:
			t.Errorf("entries[%d].Size = nil, want %d", idx, *wantSize)
		case wantSize != nil && e.Size != nil && *e.Size != *wantSize:
			t.Errorf("entries[%d].Size = %d, want %d", idx, *e.Size, *wantSize)
		}
		for k, wv := range wantMeta {
			if got := e.Metadata[k]; got != wv {
				t.Errorf("entries[%d].Metadata[%q] = %q, want %q", idx, k, got, wv)
			}
		}
	}

	int64Ptr := func(v int64) *int64 { return &v }
	var _ model.Entry

	assertEntry(0, "user/org.mozilla.firefox/x86_64/stable", "org.mozilla.firefox", int64Ptr(248300000), map[string]string{
		"installation": "user",
		"arch":         "x86_64",
		"branch":       "stable",
		"origin":       "flathub",
		"version":      "133.0.3",
		"display_name": "Firefox",
	})
	assertEntry(1, "system/org.gimp.GIMP/x86_64/stable", "org.gimp.GIMP", int64Ptr(12400), map[string]string{
		"installation": "system",
		"arch":         "x86_64",
		"branch":       "stable",
		"origin":       "flathub",
		"version":      "2.10.38",
		"display_name": "GNU Image Manipulation Program",
	})
	assertEntry(2, "system (extra)/org.gnome.Calculator/aarch64/beta", "org.gnome.Calculator", int64Ptr(512), map[string]string{
		"installation": "system (extra)",
		"arch":         "aarch64",
		"branch":       "beta",
		"origin":       "flathub-beta",
		"version":      "",
		"display_name": "Calculator",
	})
	assertEntry(3, "user/com.example.NoSize/x86_64/master", "com.example.NoSize", nil, map[string]string{
		"installation": "user",
		"arch":         "x86_64",
		"branch":       "master",
		"origin":       "local",
		"version":      "0.1",
		"display_name": "Example App",
	})
	assertEntry(4, "user/com.example.IEC/x86_64/stable", "com.example.IEC", int64Ptr(1610612736), map[string]string{
		"installation": "user",
		"arch":         "x86_64",
		"branch":       "stable",
		"origin":       "flathub",
		"version":      "1.0",
		"display_name": "IEC App",
	})
}

func TestSourceHandlesEmptyMalformedAndFailingOutput(t *testing.T) {
	t.Run("empty output yields zero entries", func(t *testing.T) {
		binDir := t.TempDir()
		writeFakeFlatpak(t, binDir, "#!/bin/sh\nexit 0\n")

		entries, err := flatpak.New(flatpak.Options{PathEnv: binDir}).Discover(t.Context())
		if err != nil {
			t.Fatalf("Discover() unexpected error: %v", err)
		}
		if len(entries) != 0 {
			t.Errorf("got %d entries, want 0", len(entries))
		}
	})

	t.Run("malformed TSV returns line-numbered error", func(t *testing.T) {
		binDir := t.TempDir()
		writeFakeFlatpak(t, binDir, "#!/bin/sh\nprintf 'org.ok\\tx86_64\\tstable\\tflathub\\tuser\\tOK\\t1.0\\t10 MB\\nbad\\trow\\n'\n")

		_, err := flatpak.New(flatpak.Options{PathEnv: binDir}).Discover(t.Context())
		if err == nil {
			t.Fatal("Discover() error = nil, want parse error")
		}
		if !strings.Contains(err.Error(), "line 2") {
			t.Errorf("error = %q, want line 2 reference", err.Error())
		}
	})

	t.Run("non-zero exit reports stderr", func(t *testing.T) {
		binDir := t.TempDir()
		writeFakeFlatpak(t, binDir, "#!/bin/sh\necho 'dbus unavailable' >&2\nexit 1\n")

		_, err := flatpak.New(flatpak.Options{PathEnv: binDir}).Discover(t.Context())
		if err == nil {
			t.Fatal("Discover() error = nil, want failure")
		}
		if !strings.Contains(err.Error(), "dbus unavailable") {
			t.Errorf("error = %q, want stderr text", err.Error())
		}
	})

	t.Run("timeout kills flatpak process group", func(t *testing.T) {
		binDir := t.TempDir()
		pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
		script := fmt.Sprintf("#!/bin/sh\nsleep 30 &\necho $! > %q\nwait\n", pidFile)
		writeFakeFlatpak(t, binDir, script)

		src := flatpak.New(flatpak.Options{
			PathEnv: binDir,
			Timeout: 150 * time.Millisecond,
		})
		_, err := src.Discover(t.Context())
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Discover() error = %v, want context.DeadlineExceeded", err)
		}

		raw, readErr := os.ReadFile(pidFile)
		if readErr != nil {
			t.Fatalf("read pidFile: %v", readErr)
		}
		pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw)))
		if convErr != nil {
			t.Fatalf("parse pid: %v", convErr)
		}

		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			if sigErr := syscall.Kill(pid, 0); errors.Is(sigErr, syscall.ESRCH) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("grandchild pid %d survived flatpak timeout", pid)
	})
}

func TestSourceOwnedPaths(t *testing.T) {
	var _ source.PathOwner = (*flatpak.Source)(nil)

	t.Run("default system, XDG user, and installations.d conf files", func(t *testing.T) {
		root := t.TempDir()
		home := filepath.Join(root, "home")
		xdgData := filepath.Join(root, "xdg-data")
		instDir := filepath.Join(root, "installations.d")
		if err := os.MkdirAll(instDir, 0o755); err != nil {
			t.Fatal(err)
		}

		// Write two .conf files and one non-.conf file that must be ignored.
		conf1 := `# extra flatpak installation
[Installation "extra1"]
Path=/opt/flatpak-extra1
DisplayName=Extra 1

[OtherSection]
Path=/should/not/be/included

[Installation "extra2"]
Path=/mnt/games-flatpak/
`
		conf2 := `; another conf
[Installation "work"]
Path=/srv/work-flatpak
`
		if err := os.WriteFile(filepath.Join(instDir, "01-extra.conf"), []byte(conf1), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(instDir, "02-work.conf"), []byte(conf2), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(instDir, "ignored.txt"), []byte("[Installation \"x\"]\nPath=/nope\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		t.Setenv("HOME", home)
		t.Setenv("XDG_DATA_HOME", xdgData)
		t.Setenv("FLATPAK_USER_DIR", "")
		t.Setenv("FLATPAK_SYSTEM_DIR", "")

		src := flatpak.New(flatpak.Options{InstallationsDir: instDir})
		got := src.OwnedPaths()
		want := []string{
			"/var/lib/flatpak/exports/bin",
			filepath.Join(xdgData, "flatpak", "exports", "bin"),
			"/opt/flatpak-extra1/exports/bin",
			"/mnt/games-flatpak/exports/bin",
			"/srv/work-flatpak/exports/bin",
		}
		if !slices.Equal(got, want) {
			t.Errorf("OwnedPaths() = %v, want %v", got, want)
		}
	})

	t.Run("FLATPAK_SYSTEM_DIR, FLATPAK_USER_DIR, and HOME fallback", func(t *testing.T) {
		root := t.TempDir()
		home := filepath.Join(root, "home")
		t.Setenv("HOME", home)
		t.Setenv("XDG_DATA_HOME", "")
		t.Setenv("FLATPAK_USER_DIR", "")
		t.Setenv("FLATPAK_SYSTEM_DIR", "")

		// HOME fallback when XDG_DATA_HOME and FLATPAK_*_DIR are unset.
		srcDefault := flatpak.New(flatpak.Options{InstallationsDir: filepath.Join(root, "missing")})
		gotDefault := srcDefault.OwnedPaths()
		wantDefault := []string{
			"/var/lib/flatpak/exports/bin",
			filepath.Join(home, ".local", "share", "flatpak", "exports", "bin"),
		}
		if !slices.Equal(gotDefault, wantDefault) {
			t.Errorf("default OwnedPaths() = %v, want %v", gotDefault, wantDefault)
		}

		// Explicit FLATPAK_SYSTEM_DIR and FLATPAK_USER_DIR override defaults and XDG_DATA_HOME.
		sysOverride := filepath.Join(root, "custom-sys")
		userOverride := filepath.Join(root, "custom-user")
		t.Setenv("FLATPAK_SYSTEM_DIR", sysOverride)
		t.Setenv("FLATPAK_USER_DIR", userOverride)
		t.Setenv("XDG_DATA_HOME", filepath.Join(root, "ignored-xdg"))

		srcEnv := flatpak.New(flatpak.Options{InstallationsDir: filepath.Join(root, "missing")})
		gotEnv := srcEnv.OwnedPaths()
		wantEnv := []string{
			filepath.Join(sysOverride, "exports", "bin"),
			filepath.Join(userOverride, "exports", "bin"),
		}
		if !slices.Equal(gotEnv, wantEnv) {
			t.Errorf("env override OwnedPaths() = %v, want %v", gotEnv, wantEnv)
		}
	})
}
