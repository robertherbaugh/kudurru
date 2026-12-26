package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/robertherbaugh/kudurru/ee/edge"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/license"
)

// licenseInstaller stores the license key of this node in <node.dataDir>/license.key and
// makes the manager read its sources again: PUT /api/v1/license
// (dev-docs/device-agent.md 8.1). A nil *licenseInstaller is no installer: the caller
// leaves api.Options.LicenseInstaller unset on a node that keeps no files of its own.
type licenseInstaller struct {
	manager *license.Manager
	path    string
	// sources is what the manager reads, in the order of their priority.
	sources []license.Source
	logger  *slog.Logger

	mu sync.Mutex // one key at a time, from the check of the sources to the reload
}

// newLicenseInstaller returns the installer for the key file of dataDir. sources is what
// lic.Run reads.
func newLicenseInstaller(lic *license.Manager, sources []license.Source, dataDir string, logger *slog.Logger) *licenseInstaller {
	return &licenseInstaller{manager: lic, path: filepath.Join(dataDir, license.FileName), sources: sources, logger: logger.With("component", "license")}
}

var _ api.LicenseInstaller = (*licenseInstaller)(nil)

// InstallLicenseKey implements api.LicenseInstaller. No error, log line or status that
// leaves it contains the key.
func (l *licenseInstaller) InstallLicenseKey(ctx context.Context, key string) (license.Status, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if name := l.lockedBy(); name != "" {
		return license.Status{}, api.LicenseSourceLocked(name)
	}
	status, err := l.manager.Evaluate(key)
	if err != nil {
		return license.Status{}, refusedLicense(err.Error())
	}
	switch status.State {
	case license.StateExpired:
		return license.Status{}, refusedLicense(fmt.Sprintf("the license %s expired on %s and its grace period is over", status.ID, day(status.ExpiresAt)))
	case license.StateInvalid, license.StateCommunity:
		reason := status.Error
		if reason == "" {
			reason = "the key grants nothing now"
		}
		return license.Status{}, refusedLicense(reason)
	}
	if err := ctx.Err(); err != nil {
		return license.Status{}, err
	}
	if err := edge.WriteFileAtomic(l.path, []byte(strings.TrimSpace(key)+"\n"), 0o600); err != nil {
		l.logger.Error("the license key was not stored", "path", l.path, "error", err)
		return license.Status{}, &api.Error{Status: http.StatusInternalServerError, Body: api.ErrorBody{Key: api.KeyInternal,
			Message: "the license key could not be written to " + l.path, Hint: "check that the data directory of the node is writable and not full"}}
	}
	if err := l.manager.Load(l.sources); err != nil {
		// Verified a moment ago: only another source that got a key meanwhile ends here.
		l.logger.Error("the stored license key is not in use", "error", err)
		return license.Status{}, &api.Error{Status: http.StatusInternalServerError, Body: api.ErrorBody{Key: api.KeyInternal,
			Message: "the license key was stored in " + l.path + " but is not in use", Hint: "GET /license names the source that is in use and what is wrong with it"}}
	}
	current := l.manager.Status()
	l.logger.Info("license key stored", "id", current.ID, "plan", current.Plan, "path", l.path)
	return current, nil
}

// lockedBy returns the name of a source that wins over the key file, or "". A source that
// cannot be read wins as well: the manager stops at it.
func (l *licenseInstaller) lockedBy() string {
	for _, src := range l.sources {
		if src.Name == "file "+l.path {
			// Also when KUDURRU_LICENSE_KEY_FILE names this very file.
			return ""
		}
		if raw, err := src.Read(); err != nil || strings.TrimSpace(raw) != "" {
			if strings.HasPrefix(src.Name, "file ") {
				return src.Name + " (" + license.EnvKeyFile + ")"
			}
			return src.Name
		}
	}
	return ""
}

func refusedLicense(reason string) error {
	return &api.Error{Status: http.StatusBadRequest, Body: api.ErrorBody{Key: api.KeyInvalid, Message: "key: " + strings.TrimPrefix(reason, "license: "),
		Hint: "paste the whole key as it was sent; `kudurru license verify` shows what a key grants"}}
}

func day(t *time.Time) string {
	if t == nil {
		return "an unknown day"
	}
	return t.UTC().Format(time.DateOnly)
}
