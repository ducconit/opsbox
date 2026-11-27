//go:build server

package main

import (
	"path/filepath"

	"github.com/ys-ll/uniterm/backend/credentials"
	"github.com/ys-ll/uniterm/backend/store"
)

// syncKeychainFile is the sync keychain's encrypted backing blob inside the
// tenant data dir. Registered in store.SecretFiles so credential reset blanks
// it and the setup guard counts its ciphertext like any other secret blob.
const syncKeychainFile = "sync-keychain.json"

// newFileSecretStore builds the server-build replacement for the OS keychain
// used by the sync service. Desktop builds have no counterpart (see
// server_desktop_stub.go).
func newFileSecretStore(dataDir string, cred *credentials.Store) secretRekeyer {
	fs := credentials.NewFileSecretStore(filepath.Join(dataDir, syncKeychainFile), cred)
	fs.SetBlobIO(
		func() ([]byte, error) { return store.ReadRawBlob(dataDir, syncKeychainFile) },
		func(raw []byte) error { return store.WriteRawBlob(dataDir, syncKeychainFile, raw) },
	)
	return fs
}
