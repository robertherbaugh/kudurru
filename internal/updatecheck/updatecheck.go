// Package updatecheck asks GitHub once a day whether a newer release of
// kudurru exists, for the Diagnosis page (GET /info/messages). It only
// reports: it never downloads or installs anything. The request carries
// no version, name or identifier of this installation.
package updatecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"
)

// LatestReleaseURL answers the newest release that is neither a draft nor
// a pre-release.
const LatestReleaseURL = "https://api.github.com/repos/robertherbaugh/kudurru/releases/latest"

const (
	// startDelay lets DNS come up first (the node may be its own resolver)
	// and the cluster settings load, which can turn the check off.
	startDelay = time.Minute
	interval   = 24 * time.Hour
	// retryAfter is the delay after a failed attempt. GitHub allows 60
	// requests per hour and address without a token.
	retryAfter   = time.Hour
	httpTimeout  = 30 * time.Second
	maxBodyBytes = 1 << 20
	maxTagBytes  = 64
)

// Options configure a Checker.
type Options struct {
	// Current is the version of this binary (version.Version).
	Current string
	// Enabled is updateCheck.enabled at start; SetEnabled changes it.
	Enabled bool
	// URL defaults to LatestReleaseURL, Client to one with a timeout.
	URL    string
	Client *http.Client
	Logger *slog.Logger
}

// Checker keeps the result of the last successful check.
type Checker struct {
	opts    Options
	current string // semantic version, "" for a development build
	log     *slog.Logger
	wake    chan struct{}

	mu      sync.Mutex
	enabled bool
	latest  string
}

// New returns a Checker. It does no I/O.
func New(opts Options) *Checker {
	if opts.URL == "" {
		opts.URL = LatestReleaseURL
	}
	if opts.Client == nil {
		opts.Client = &http.Client{Timeout: httpTimeout}
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Checker{opts: opts, current: release(opts.Current), log: opts.Logger.With("component", "updatecheck"),
		wake: make(chan struct{}, 1), enabled: opts.Enabled}
}

// SetEnabled applies updateCheck.enabled. Turning the check on runs it at
// once; turning it off also hides an earlier result.
func (c *Checker) SetEnabled(on bool) {
	c.mu.Lock()
	changed := c.enabled != on
	c.enabled = on
	c.mu.Unlock()
	if changed && on {
		select {
		case c.wake <- struct{}{}:
		default:
		}
	}
}

func (c *Checker) isEnabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enabled
}

// Available returns the tag of a release that is newer than this binary,
// such as v0.3.0. It does no I/O.
func (c *Checker) Available() (tag string, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled || c.current == "" || semver.Compare(c.latest, c.current) <= 0 {
		return "", false
	}
	return c.latest, true
}

// Run checks until ctx ends. A failure is only logged: a node without
// internet access is a supported installation, not a problem to report.
func (c *Checker) Run(ctx context.Context) error {
	if c.current == "" {
		<-ctx.Done() // a development build has no release to compare with
		return nil
	}
	t := time.NewTimer(startDelay)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-c.wake:
		case <-t.C:
		}
		next := interval
		if c.isEnabled() {
			if err := c.check(ctx); err != nil && ctx.Err() == nil {
				next = retryAfter
				c.log.Info("cannot check for a new version", "err", err)
			}
		}
		t.Reset(next)
	}
}

func (c *Checker) check(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.opts.URL, nil)
	if err != nil {
		return err
	}
	// GitHub refuses requests without a User-Agent.
	req.Header.Set("User-Agent", "kudurru")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.opts.Client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", c.opts.URL, resp.Status)
	}
	var body struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBodyBytes)).Decode(&body); err != nil {
		return fmt.Errorf("GET %s: %w", c.opts.URL, err)
	}
	// The tag ends up in a message and a link, so only a version passes.
	if len(body.TagName) > maxTagBytes || !semver.IsValid(body.TagName) {
		return errors.New("the latest release has no version tag")
	}
	c.mu.Lock()
	found := body.TagName != c.latest && semver.Compare(body.TagName, c.current) > 0
	c.latest = body.TagName
	c.mu.Unlock()
	if found {
		c.log.Info("a new version is available", "version", body.TagName, "current", c.current)
	}
	return nil
}

// buildSuffix is what a build between two releases appends to the version it
// follows: `git describe --dirty`, and -dev.<PR> of the preview images. As
// pre-releases they would sort before that version.
var buildSuffix = regexp.MustCompile(`(-dev\.\d+|-\d+-g[0-9a-f]+)?(-dirty)?$`)

// release returns the semantic version, with its leading v, of the release
// v was built from, and "" when v names none ("dev").
func release(v string) string {
	v = "v" + strings.TrimPrefix(buildSuffix.ReplaceAllString(v, ""), "v")
	if !semver.IsValid(v) {
		return ""
	}
	return v
}
