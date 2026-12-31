package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/store/replication"
	"github.com/robertherbaugh/kudurru/internal/store/sqlite"
)

// Fail the explicit pull and keep the request open at that point. Only the
// scheduled worker can install the committed change. Checking before the
// response also covers sign-out, which does not wait for local publication.
func TestRootMemberSelfReleasesPullHoldAfterCommit(t *testing.T) {
	var attempts atomic.Int32
	f := newMemberForwardHTTPFixture(t, false, func(f *memberForwardHTTPFixture) {
		f.scheduledPull, f.pullInterval = true, 20*time.Millisecond
		f.configureFollower = func(s *servingRuntime) {
			s.memberSelfPull = func(context.Context) error {
				attempt := attempts.Add(1)
				committed := installedRevision(f.primary.s.opts.Store)
				if !kudurrutestEventually(10*time.Second, func() bool {
					return installedRevision(s.opts.Store) >= committed
				}) {
					t.Errorf("scheduled pull could not install revision %d during explicit pull %d", committed, attempt)
				}
				return errors.New("explicit pull failed")
			}
		}
	})
	tickFixtureClock(t, f.primary)
	const first, second = "follower-pull-password-1", "follower-pull-password-2"
	setFollowerFixturePassword(t, f, first)
	browser := followerSignIn(t, f, first)
	attempts.Store(0)
	check := func(operation string, status, want int) {
		t.Helper()
		if calls := attempts.Swap(0); status != want || calls != 1 {
			t.Fatalf("%s: status %d, explicit pulls %d, want %d and 1", operation, status, calls, want)
		}
	}
	change := f.request(t, browser.client, http.MethodPost, "/auth/password", "", api.PasswordChangeRequest{
		CurrentPassword: first, NewPassword: second,
	}, "X-Kudurru-CSRF", browser.csrf)
	check("password", change.status, http.StatusOK)
	var info api.SessionInfo
	if json.Unmarshal(change.raw, &info) != nil || info.CSRF == "" {
		t.Fatal("missing replacement session")
	}
	create := f.request(t, nil, http.MethodPost, "/auth/tokens", f.primary.token, api.CreateTokenRequest{Description: "pull hold", ExpiresIn: "1h"})
	check("create token", create.status, http.StatusCreated)
	var minted api.CreatedToken
	if json.Unmarshal(create.raw, &minted) != nil || minted.ID == "" || minted.Token == "" {
		t.Fatal("missing token")
	}
	revoke := f.request(t, nil, http.MethodDelete, "/auth/tokens/"+minted.ID, minted.Token, nil)
	check("revoke token", revoke.status, http.StatusNoContent)
	signOut := f.request(t, browser.client, http.MethodPost, "/auth/logout", "", nil, "X-Kudurru-CSRF", info.CSRF)
	check("sign out", signOut.status, http.StatusNoContent)
}

// Interpose a primary commit after the follower captured its source but
// before it has read the blocking command. Unlike an explicit pull, the
// scheduled worker must let this request finish on its original source.
func TestRootMemberBlockingHoldsScheduledPull(t *testing.T) {
	f := newMemberForwardHTTPFixture(t, false, func(f *memberForwardHTTPFixture) {
		f.scheduledPull, f.pullInterval = true, 20*time.Millisecond
	})
	primary, follower := f.primary.s.opts.Store, f.follower.opts.Store
	held := &memberForwardBodyHold{entered: make(chan struct{}), release: make(chan struct{})}
	f.hold.Store(held)
	release := sync.OnceFunc(func() { close(held.release) })
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	done := make(chan memberForwardAnswer, 1)
	go func() {
		done <- f.exchange(ctx, http.MethodPost, "/dns/blocking", map[string]bool{"blocking": false})
	}()
	select {
	case <-held.entered:
	case got := <-done:
		t.Fatalf("blocking answered before the body read: status=%d err=%v", got.status, got.err)
	case <-ctx.Done():
		t.Fatal("blocking never reached its body read")
	}
	before := follower.Authority().InstallSequence
	writer, err := primary.WriterToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := primary.Command(sqlite.WithWriterToken(ctx, writer), writer.Term(), func(ctx context.Context, tx *sqlite.CommandTx) error {
		return tx.PutSection(ctx, "dedup", replication.Entry{Key: "blocking-hold-interposition", Data: []byte(`{"changed":true}`)})
	}); err != nil {
		t.Fatal(err)
	}
	if kudurrutestEventually(time.Second, func() bool { return follower.Authority().InstallSequence != before }) {
		t.Error("scheduled pull superseded the held blocking request")
	}
	release()
	select {
	case got := <-done:
		var receipt blockingReceipt
		if got.err != nil || got.status != http.StatusAccepted || json.Unmarshal(got.body, &receipt) != nil || !receipt.Committed || !receipt.Disabled {
			t.Fatalf("blocking command did not commit: status=%d err=%v body=%s", got.status, got.err, got.body)
		}
	case <-ctx.Done():
		t.Fatal("blocking command never finished")
	}
	if !kudurrutestEventually(20*time.Second, func() bool { return installedRevision(follower) == installedRevision(primary) }) {
		t.Fatal("scheduled pull did not install the primary's changes after the blocking request")
	}
}
