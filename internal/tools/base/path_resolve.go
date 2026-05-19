package base

import (
	"path/filepath"
	"strings"
)

func resolveAllowedFilePath(workDir string, allowedRoots []string, inputPath string) (string, error) {
	inputPath = strings.TrimSpace(inputPath)
	if filepath.IsAbs(inputPath) {
		fullPath := filepath.Clean(inputPath)
		return fullPath, ensureAllowedProjectPath(fullPath, workDir, allowedRoots)
	}

	// Repair models sometimes drop the leading slash from /Users/...
	// Prefer the real absolute project path over creating a shadow path under
	// the harness workspace.
	slashPath := filepath.ToSlash(inputPath)
	if strings.HasPrefix(slashPath, "Users/") {
		fullPath := filepath.Clean(string(filepath.Separator) + inputPath)
		if err := ensureAllowedProjectPath(fullPath, workDir, allowedRoots); err == nil {
			return fullPath, nil
		}
	}

	fullPath := filepath.Join(workDir, inputPath)
	return fullPath, ensureAllowedProjectPath(fullPath, workDir, allowedRoots)
}
