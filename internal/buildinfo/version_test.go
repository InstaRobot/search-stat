package buildinfo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersion(t *testing.T) {
	if Version != "0.1.0" {
		t.Fatalf("Version = %q, want 0.1.0", Version)
	}
}

func TestFormatCheckRejectsUnformattedFile(t *testing.T) {
	dir := t.TempDir()
	makefile, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), makefile, 0600); err != nil {
		t.Fatal(err)
	}
	const source = "package sample\n\nconst x=1\n"
	if err := os.WriteFile(filepath.Join(dir, "sample.go"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}

	// Run only the prerequisite so the test never invokes itself.
	cmd := exec.Command("make", "format-check")
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(output), "gofmt required:") || !strings.Contains(string(output), "sample.go") {
		t.Fatalf("expected formatting failure for sample.go, got %v: %s", err, output)
	}
}
