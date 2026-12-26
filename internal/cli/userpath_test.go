package cli

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestAppendDirToPathList(t *testing.T) {
	t.Run("adds to empty list", func(t *testing.T) {
		got, added := AppendDirToPathList("", `C:\Users\alice\AppData\Local\nektar\`, ';', true)
		if !added || got != `C:\Users\alice\AppData\Local\nektar` {
			t.Fatalf("got=(%q, %v)", got, added)
		}
	})

	t.Run("deduplicates case-insensitively and ignores trailing slash on windows", func(t *testing.T) {
		existing := `C:\Windows\System32;c:\users\alice\appdata\local\nektar\;C:\Program Files\Git\cmd`
		got, added := AppendDirToPathList(existing, `C:\Users\alice\AppData\Local\nektar`, ';', true)
		if added || got != existing {
			t.Fatalf("expected no duplicate addition, got=(%q, %v)", got, added)
		}
	})

	t.Run("appends cleanly on unix", func(t *testing.T) {
		existing := "/usr/local/bin:/usr/bin:"
		got, added := AppendDirToPathList(existing, "/home/alice/.local/bin/", ':', false)
		if !added || got != "/usr/local/bin:/usr/bin:/home/alice/.local/bin" {
			t.Fatalf("got=(%q, %v)", got, added)
		}
	})
}

func TestShouldAutoRegisterBinaryDir(t *testing.T) {
	var fakeHome, stdExe, tmpDir string
	if runtime.GOOS == "windows" {
		fakeHome = `C:\Users\alice`
		stdExe = filepath.Join(fakeHome, "AppData", "Local", "nektar", "nektar.exe")
		tmpDir = `C:\Users\alice\AppData\Local\Temp`
	} else {
		fakeHome = "/home/alice"
		stdExe = filepath.Join(fakeHome, ".local", "bin", "nektar")
		tmpDir = "/tmp"
	}

	baseEnv := func(overrides map[string]string) func(string) string {
		return func(k string) string {
			if v, ok := overrides[k]; ok {
				return v
			}
			switch k {
			case "HOME", "USERPROFILE":
				return fakeHome
			case "LOCALAPPDATA":
				if runtime.GOOS == "windows" {
					return filepath.Join(fakeHome, "AppData", "Local")
				}
			case "TEMP", "TMP", "TMPDIR":
				return tmpDir
			}
			return ""
		}
	}

	dir, ok := ShouldAutoRegisterBinaryDir(stdExe, baseEnv(nil))
	if !ok || dir == "" {
		t.Fatalf("expected standard install binary %q to qualify, got (%q, %v)", stdExe, dir, ok)
	}

	if _, ok := ShouldAutoRegisterBinaryDir(stdExe, baseEnv(map[string]string{"NEKTAR_NO_PATH_MODIFY": "1"})); ok {
		t.Fatal("expected NEKTAR_NO_PATH_MODIFY=1 to disable auto PATH registration")
	}

	if _, ok := ShouldAutoRegisterBinaryDir(stdExe, baseEnv(map[string]string{"CI": "true"})); ok {
		t.Fatal("expected CI=true to disable auto PATH registration")
	}

	tmpExe := filepath.Join(tmpDir, "nektar-stage", filepath.Base(stdExe))
	if _, ok := ShouldAutoRegisterBinaryDir(tmpExe, baseEnv(nil)); ok {
		t.Fatalf("expected temp staging binary %q to be rejected", tmpExe)
	}

	testBin := filepath.Join(filepath.Dir(stdExe), "nektar.test.exe")
	if _, ok := ShouldAutoRegisterBinaryDir(testBin, baseEnv(nil)); ok {
		t.Fatalf("expected test binary %q to be rejected", testBin)
	}
}
