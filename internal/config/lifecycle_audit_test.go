package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNoMissionProcessLifecycleCode(t *testing.T) {
	root := filepath.Clean("../..")
	forbidden := []string{
		"systemctl",
		"syscall.Kill",
		".Signal(",
		"/api/v1/process",
	}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "bin" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(b)
		for _, bad := range forbidden {
			if bad == "systemctl" && strings.Contains(path, "internal/power/") || bad == "systemctl" && strings.Contains(path, "cmd/host-control-power/") {
				continue
			}
			if strings.Contains(text, bad) {
				t.Fatalf("forbidden mission lifecycle code %q found in %s", bad, path)
			}
		}
		if strings.Contains(path, "internal/power/") || strings.Contains(path, "cmd/host-control-power/") {
			return nil
		}
		if strings.Contains(text, "exec.CommandContext") && !strings.Contains(text, `"journalctl"`) {
			t.Fatalf("exec.CommandContext outside journalctl reader found in %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
