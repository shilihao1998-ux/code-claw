package runrecord

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunRecordWritesArtifacts(t *testing.T) {
	workDir := t.TempDir()
	run, err := NewRunRecord(workDir)
	if err != nil {
		t.Fatal(err)
	}
	if run.ID == "" {
		t.Fatal("expected run id")
	}
	if run.ArtifactsDir == "" {
		t.Fatal("expected artifacts dir")
	}

	if err := run.SavePrompt("hello"); err != nil {
		t.Fatal(err)
	}
	if err := run.AppendEvent("test", "message", map[string]string{"k": "v"}); err != nil {
		t.Fatal(err)
	}

	assertFileExists(t, filepath.Join(run.ArtifactsDir, "run.json"))
	assertFileExists(t, filepath.Join(run.ArtifactsDir, "prompt.txt"))
	assertFileExists(t, filepath.Join(run.ArtifactsDir, "events.jsonl"))
}

func TestSafeArtifactNameRejectsParentTraversal(t *testing.T) {
	if got := safeArtifactName("../bad.txt"); got != "" {
		t.Fatalf("expected traversal to be rejected, got %q", got)
	}
}

func assertFileExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected file %s to exist: %v", path, err)
	}
}
