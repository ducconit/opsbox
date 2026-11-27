//go:build !android

package log

import (
	"os"
	"path/filepath"
)

// logPath returns the desktop log location (~/.opsbox/opsbox.log).
func logPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "opsbox.log"
	}
	return filepath.Join(home, ".opsbox", "opsbox.log")
}
