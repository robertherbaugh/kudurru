package main

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/robertherbaugh/kudurru/ee/edge/dnsdist"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/blockpage"
	"github.com/robertherbaugh/kudurru/internal/cache"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/listfetcher"
	"github.com/robertherbaugh/kudurru/internal/querylog"
	"github.com/robertherbaugh/kudurru/internal/querylog/sqlitelog"
	blockingstage "github.com/robertherbaugh/kudurru/internal/stages/blocking"
	cachestage "github.com/robertherbaugh/kudurru/internal/stages/cache"
	"github.com/robertherbaugh/kudurru/internal/stages/control"
	"github.com/robertherbaugh/kudurru/internal/stages/ingress"
	"github.com/robertherbaugh/kudurru/internal/stages/postprocess"
	upstreamstage "github.com/robertherbaugh/kudurru/internal/stages/upstream"
	"github.com/robertherbaugh/kudurru/internal/updatecheck"
	"github.com/robertherbaugh/kudurru/internal/upstream"
)

// upstreamRetireGrace is how long a replaced upstream set stays open so
// exchanges in flight on it finish (longer than any group timeout).
const upstreamRetireGrace = 30 * time.Second

// reloadTargets are the components that apply cluster-scope settings
// without a restart (D25). Every key whose schema entry is not
// restartRequired must be handled here; config.TestRestartRequired pins
// the list.
type reloadTargets struct {
	completeAuth bool
	logger       *slog.Logger
	level        *slog.LevelVar
	upstreams    *upstreamstage.Stage
	upOpts       upstream.Options
	cache        *cache.Cache
	cacheStg     *cachestage.Stage
	control      *control.Stage
	blocking     *blockingstage.Stage
	blockPage    *blockpage.Server
	postprocess  *postprocess.Stage
	// edgeFlush empties the local edge's resolver cache when the block
	// answers change; nil skips it.
	edgeFlush    *dnsdist.CacheFlusher
	limiter      *ingress.RateLimiter
	qlAsync      *querylog.Async
	qlWriter     *sqlitelog.Writer
	listFetcher  *listfetcher.Fetcher
	listResolver *listfetcher.Resolver
	qlOwner      *querylogRuntime
	devices      *deviceRuntime
	updates      *updatecheck.Checker
	// overFile marks the first complete-serving pass, which applies the
	// cluster settings object (Kudurru/default) over the cluster keys of
	// kudurru.yaml the node started with. Its changes are not file edits
	// taking effect, so they are logged as what is in effect instead.
	overFile bool
}

// subscribeReload applies settings changes from r (the settings file
// watcher and PATCH /api/v1/settings) to the running components.
func subscribeReload(ctx context.Context, r *config.Reloadable, t reloadTargets) {
	r.Subscribe(func(_, next *config.Config, changed []string) {
		applyReload(ctx, t, next, changed)
	})
}

// applyReload applies an already accepted configuration to operational consumers.
// Complete serving uses only consumers that do not replace captured DNS owners.
func applyReload(ctx context.Context, t reloadTargets, next *config.Config, changed []string) {
	log := t.logger.With("component", "settings")
	var applied, restart []string
	for _, p := range changed {
		if k, ok := config.Lookup(p); ok && config.RequiresRestart(k, t.completeAuth) {
			restart = append(restart, p)
		} else {
			applied = append(applied, p)
		}
	}
	if config.ChangedUnder(changed, "log.level") && t.level != nil {
		t.level.Set(parseLevel(next.Log.Level))
	}
	if config.ChangedUnder(changed, "control") && t.control != nil {
		view, err := control.ViewFromConfig(next.Control)
		if err == nil {
			err = t.control.Replace(view)
		}
		if err != nil {
			log.Error("control settings not applied", "err", err)
		} else if t.edgeFlush != nil {
			t.edgeFlush.BlockResponsesChanged()
		}
	}
	if config.ChangedUnder(changed, "upstreams", "dnssec") && t.upstreams != nil {
		validation, err := next.DNSSEC.Validator(nil)
		var set *upstream.Set
		if err == nil {
			set, err = buildUpstreams(next, changed, t.upOpts)
		}
		var prev *upstream.Set
		if err == nil {
			prev, err = t.upstreams.Replace(set, validation, next.DNSSEC.Enabled)
		}
		if err != nil {
			if set != nil {
				_ = set.Close()
			}
			log.Error("resolution settings not applied", "err", err)
		} else {
			go func() {
				select {
				case <-time.After(upstreamRetireGrace):
				case <-ctx.Done():
				}
				_ = prev.CloseReplacedBy(set)
			}()
			// Answers cached from the old upstreams (and conditional
			// routes) must not outlive them.
			if t.cache != nil {
				t.cache.Flush()
			}
			log.Info("resolution settings reloaded", "groups", set.Groups(), "dnssec", next.DNSSEC.Enabled)
		}
	}
	if config.ChangedUnder(changed, "cache") && t.cache != nil && t.cacheStg != nil {
		t.cache.Reconfigure(cache.OptionsFrom(next.Cache, nil))
		t.cacheStg.SetSettings(cachestage.SettingsFrom(next.Cache))
		off := next.Cache.MaxEntries == 0
		if off && !t.cacheStg.Disabled() {
			t.cache.Flush()
		}
		t.cacheStg.SetDisabled(off)
	}
	if config.ChangedUnder(changed, "response") && t.postprocess != nil {
		settings, err := next.Response.Compile()
		if err != nil {
			log.Error("response settings not applied", "err", err)
		} else {
			t.postprocess.SetSettings(settings)
			if t.edgeFlush != nil {
				t.edgeFlush.BlockResponsesChanged()
			}
		}
	}
	if config.ChangedUnder(changed, "blocking", "blockPage") && t.blocking != nil {
		t.blocking.Reconfigure(blockingstage.OptionsFromConfig(next))
		if t.edgeFlush != nil && config.ChangedUnder(changed, "blocking.defaultResponse", "blocking.blockTTL", "blocking.customIP", "blockPage.ipv4", "blockPage.ipv6") {
			t.edgeFlush.BlockResponsesChanged()
		}
	}
	if config.ChangedUnder(changed, "blocking.refreshInterval") && t.listFetcher != nil {
		t.listFetcher.Reconfigure(next.Blocking.RefreshInterval.Std())
	}
	if config.ChangedUnder(changed, "blocking.refreshInterval", "blocking.allowDegraded") && t.listResolver != nil {
		t.listResolver.Reconfigure(next.Blocking.RefreshInterval.Std(), next.Blocking.AllowDegraded)
	}
	if config.ChangedUnder(changed, "blockPage", "listeners.api", "unblockRequests", "blocking.blockTTL") && t.blockPage != nil {
		t.blockPage.Reconfigure(blockpage.SettingsFrom(next))
	}
	if config.ChangedUnder(changed, "ratelimit") && t.limiter != nil {
		rlc, err := ingress.RateLimitFromConfig(next.RateLimit)
		if err == nil {
			err = t.limiter.Reconfigure(rlc)
		}
		if err != nil {
			log.Error("ratelimit settings not applied", "err", err)
		}
	}
	if config.ChangedUnder(changed, "devices") && t.devices != nil {
		t.devices.apply(next)
	}
	if config.ChangedUnder(changed, "updateCheck") && t.updates != nil {
		t.updates.SetEnabled(next.UpdateCheck.Enabled)
	}
	if config.ChangedUnder(changed, "querylog") && t.qlOwner != nil {
		if err := t.qlOwner.reload(ctx, next.Querylog); err != nil {
			log.Error("querylog settings not applied", "err", err)
		}
	}
	if t.qlOwner == nil && config.ChangedUnder(changed, "querylog.privacy", "querylog.anonymize", "querylog.exclude") && t.qlAsync != nil {
		p, err := querylog.PrivacyFrom(next.Querylog)
		if err != nil {
			log.Error("querylog privacy not applied", "err", err)
		} else {
			t.qlAsync.SetPrivacy(p)
			if t.qlWriter != nil {
				t.qlWriter.SetPrivacy(p.Mode())
			}
		}
	}
	if config.ChangedUnder(changed, "querylog.retention") && t.qlWriter != nil {
		t.qlWriter.SetRetention(next.Querylog.Retention.Raw.Std(), int64(next.Querylog.Retention.MaxDBBytes))
	}
	if t.overFile {
		logOverFile(log, next, applied, restart)
		return
	}
	if len(applied) > 0 {
		log.Info("settings applied", "keys", applied)
	}
	if len(restart) > 0 {
		log.Warn("settings changed that take effect after a restart", "keys", restart)
	}
}

// logOverFile reports the cluster keys whose kudurru.yaml value differs from
// the cluster settings object. After the first start of a complete-serving
// node that object owns them (D373): a file edit of a cluster key changes
// nothing, so "settings applied" would mislead.
//
// The hot keys (applied) were just reconfigured to the stored value, so the
// warning names that value as in effect. The restart-required keys were not
// reconfigured: the components that read them at startup keep the value they
// were built with, which this pass cannot name per key, so they are logged
// by name only and without a claim about which value is in effect.
//
// Values are logged for scalar keys only. List and object values (bindings,
// identity providers, sinks, upstream groups) are left to `kudurru settings
// get` and GET /api/v1/settings, the way the neighboring lines log key names.
func logOverFile(log *slog.Logger, next *config.Config, applied, restart []string) {
	if len(applied) > 0 {
		flat := config.Flatten(next)
		effective := make(map[string]any, len(applied))
		for _, p := range applied {
			switch v := flat[p].(type) {
			case string, bool, float64:
				effective[p] = v
			}
		}
		log.Warn("cluster settings in kudurru.yaml are not in effect: the cluster settings object (Kudurru/default) owns them after the first start, and its values are in effect",
			"keys", applied, "effective", effective)
	}
	if len(restart) > 0 {
		log.Warn("cluster settings in kudurru.yaml differ from the cluster settings object (Kudurru/default), which owns them after the first start; they are read at startup, so this process does not reload them and keeps the values it started with",
			"keys", restart)
	}
}

// parseLevel maps log.level (its first element: "info,dns=debug") onto a
// slog level.
func parseLevel(s string) slog.Level {
	switch strings.SplitN(s, ",", 2)[0] {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	return slog.LevelInfo
}

// settingsWriter persists PATCH /api/v1/settings: into the settings file
// (Docker, systemd) or nowhere in Kubernetes, where the kudurru-settings
// ConfigMap owns the cluster settings. Without a settings file the change
// stays in memory (persisted: false).
func settingsWriter(cfg *config.Config) api.SettingsWriter {
	switch {
	case cfg.Store.Driver == "kube":
		return api.SettingsFunc(func(context.Context, *config.Config, []string) error {
			return api.ErrSettingsManaged("Kubernetes (the kudurru-settings ConfigMap)",
				"set config.settings in the Helm values (or edit the ConfigMap); every pod reloads it without a restart")
		})
	case cfg.SettingsFile == "":
		return nil
	}
	path := cfg.SettingsFile
	return api.SettingsFunc(func(_ context.Context, next *config.Config, changed []string) error {
		flat := config.Flatten(next)
		values := make(map[string]any, len(changed))
		for _, p := range changed {
			values[p] = flat[p]
		}
		return config.WriteSettingsFile(path, values)
	})
}

// buildUpstreams builds the upstream set for next and, when the recursion
// settings changed, applies them to the shared resolver, in that order:
// a reload that fails leaves the running set and the resolver as they
// were, so the two never disagree.
func buildUpstreams(next *config.Config, changed []string, opts upstream.Options) (*upstream.Set, error) {
	rc := upstream.RecursionFrom(next.Upstreams.Recursion)
	reconf := opts.Recursor != nil && config.ChangedUnder(changed, "upstreams.recursion")
	if reconf {
		if err := rc.Validate(); err != nil {
			return nil, err
		}
	}
	set, err := upstream.New(upstream.ConfigFrom(next.Upstreams), opts)
	if err != nil {
		return nil, err
	}
	if reconf {
		if err := opts.Recursor.Reconfigure(rc); err != nil {
			_ = set.Close()
			return nil, err
		}
	}
	return set, nil
}
