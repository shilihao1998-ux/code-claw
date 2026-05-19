package base

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadFileReturnsHintForDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	tool := NewReadFileTool(dir, nil)
	args, err := json.Marshal(readFileArgs{Path: dir})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}

	out, err := tool.Execute(context.Background(), args)
	if err != nil {
		t.Fatalf("directory read should be recoverable, got error: %v", err)
	}
	if !strings.Contains(out, "read_file 收到的是目录，不是文件") {
		t.Fatalf("missing directory hint:\n%s", out)
	}
	if !strings.Contains(out, "main.go") {
		t.Fatalf("missing directory entries:\n%s", out)
	}
}

func TestReadFileReadsRegularFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "main.go")
	if err := os.WriteFile(file, []byte("package main\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	tool := NewReadFileTool(dir, nil)
	args, err := json.Marshal(readFileArgs{Path: file})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}

	out, err := tool.Execute(context.Background(), args)
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	if out != "package main\n" {
		t.Fatalf("unexpected output: %q", out)
	}
}
