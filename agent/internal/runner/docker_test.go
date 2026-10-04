package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func TestCheckoutExactApprovedSHA(t *testing.T) {
	source := t.TempDir()
	gitOutput(t, source, "init")
	gitOutput(t, source, "config", "user.email", "test@example.invalid")
	gitOutput(t, source, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(source, "file.txt"), []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, source, "add", "file.txt")
	gitOutput(t, source, "commit", "-m", "first")
	approved := gitOutput(t, source, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(source, "file.txt"), []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, source, "commit", "-am", "second")
	work := t.TempDir()
	if err := checkoutExact(context.Background(), work, source, approved); err != nil {
		t.Fatal(err)
	}
	if actual := gitOutput(t, work, "rev-parse", "HEAD"); actual != approved {
		t.Fatalf("HEAD %s, approved %s", actual, approved)
	}
	other := t.TempDir()
	if err := checkoutExact(context.Background(), other, source, strings.Repeat("0", 40)); err == nil {
		t.Fatal("unavailable SHA was accepted")
	}
}
