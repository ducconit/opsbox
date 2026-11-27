package update

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/minio/selfupdate"
	"github.com/ys-ll/uniterm/backend/log"
)

// Apply installs the staged update in place and reports progress. The caller
// is responsible for relaunching/restarting the app afterwards. The
// platform-specific logic lives in apply_<os>.go (applyPlatform).
func (m *Manager) Apply(onProgress func(Progress)) error {
	pend := m.Pending()
	if pend == nil {
		return errors.New("no staged update")
	}
	return m.applyPlatform(pend, onProgress)
}

// verifyStagedFile re-hashes path against expectedSHA256 immediately before
// privileged/binary apply so tampering in the staging dir is caught.
func verifyStagedFile(path, expectedSHA256 string) error {
	if !isValidSHA256(expectedSHA256) {
		return errors.New("staged update missing valid sha256")
	}
	got, err := sha256File(path)
	if err != nil {
		return fmt.Errorf("re-hash %s: %w", path, err)
	}
	if !strings.EqualFold(got, expectedSHA256) {
		return fmt.Errorf("staged file sha256 mismatch: got %s want %s", got, expectedSHA256)
	}
	return nil
}

// applyBinary replaces the running executable with newBinary using
// minio/selfupdate (which handles the Windows locked-file rename dance and
// Unix permission semantics). A backup copy of the current binary is kept at
// <exe>.opsbox-old and removed on success or used for a best-effort rollback.
func applyBinary(newBinary, expectedSHA256 string, onProgress func(Progress)) error {
	if err := verifyStagedFile(newBinary, expectedSHA256); err != nil {
		return err
	}
	if onProgress != nil {
		onProgress(Progress{Phase: "applying", Total: -1})
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}

	backupPath := exe + ".opsbox-old"
	backedUp := false
	if data, err := os.ReadFile(exe); err == nil {
		if werr := os.WriteFile(backupPath, data, 0755); werr == nil {
			backedUp = true
		}
	}

	f, err := os.Open(newBinary)
	if err != nil {
		return err
	}
	defer f.Close()

	if err := selfupdate.Apply(f, selfupdate.Options{}); err != nil {
		log.Writef("[update] apply failed: %v", err)
		// Best-effort rollback: selfupdate may have already renamed the
		// running exe away, so restoring the backup makes the app runnable.
		if backedUp {
			if rerr := os.Rename(backupPath, exe); rerr == nil {
				log.Writef("[update] rolled back from backup")
			}
		}
		return err
	}

	if backedUp {
		_ = os.Remove(backupPath)
	}
	log.Writef("[update] binary replaced: %s", exe)
	return nil
}
