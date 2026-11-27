package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ys-ll/uniterm/backend/serverpolicy"
	"github.com/ys-ll/uniterm/backend/session"
	"github.com/ys-ll/uniterm/backend/utils"
)

// requireServerGroup enforces operator policy in -tags server builds while
// leaving desktop builds completely unchanged.
func (a *App) requireServerGroup(g serverpolicy.Group) error {
	if !serverMode {
		return nil
	}
	if serverpolicy.Current().Allows(g) {
		return nil
	}
	return fmt.Errorf("server mode: %s is disabled by server policy", g)
}

// denyServerAdmin permanently blocks shared-worker admin operations in server builds.
func (a *App) denyServerAdmin(op string) error {
	if !serverMode {
		return nil
	}
	return fmt.Errorf("server mode: %s is permanently disabled", op)
}

func (a *App) tenantRoots() []string {
	var roots []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		roots = append(roots,
			home,
			filepath.Join(home, ".cache", "uniterm-web-staging"),
			filepath.Join(home, "Documents", "OpsBox", "records"),
			filepath.Join(home, "Documents", "uniTerm", "records"),
		)
	}
	if a.dataDir != "" {
		roots = append(roots, a.dataDir, filepath.Join(a.dataDir, "records"))
	}
	return roots
}

// confineServerPath ensures local file paths passed from a browser tenant
// resolve inside the tenant's isolated roots unless localFilesystem is opted in.
func (a *App) confineServerPath(rawPath string) (string, error) {
	if !serverMode || serverpolicy.Current().Allows(serverpolicy.GroupLocalFilesystem) {
		return rawPath, nil
	}
	expanded := utils.ExpandHomePath(strings.TrimSpace(rawPath))
	return serverpolicy.ConfineLocalPath(expanded, a.tenantRoots())
}

// confineConnectionConfig ensures key file paths inside a connection config
// resolve inside the tenant's isolated roots in server mode.
func (a *App) confineConnectionConfig(cfg *session.ConnectionConfig) error {
	if !serverMode || cfg == nil || strings.TrimSpace(cfg.KeyPath) == "" {
		return nil
	}
	confined, err := a.confineServerPath(cfg.KeyPath)
	if err != nil {
		return err
	}
	cfg.KeyPath = confined
	return nil
}
