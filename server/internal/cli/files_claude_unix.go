//go:build !windows

package cli

import (
	"os"
	"path/filepath"
)

func readClaudeSettings(path string) ([]byte, error) { return os.ReadFile(filepath.Clean(path)) }

func writeClaudeSettings(path string, data, _ []byte, action string) error {
	if action == actionDelete {
		return os.Remove(filepath.Clean(path))
	}
	return writeFileAtomic(path, data, 0o644)
}
