package enroll

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	internalv1 "github.com/robertherbaugh/kudurru/api/internalkinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/auth"
	"github.com/robertherbaugh/kudurru/internal/auth/authtest"
	"github.com/robertherbaugh/kudurru/internal/auth/session"
	"github.com/robertherbaugh/kudurru/internal/store"
)

type clock struct{ now time.Time }

func setup(t *testing.T) (*Enrollments, *clock, store.Store) {
	t.Helper()
	c := &clock{time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)}
	st := authtest.Memory(t)
	sealed, err := session.NewSealed(session.Options{Key: make([]byte, 32), Now: func() time.Time { return c.now }})
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(Options{Store: st, Sealed: sealed, Now: func() time.Time { return c.now },
		Parse: func(id string) (Identity, error) {
			p := strings.Split(id, "|")
			if len(p) != 3 {
				return Identity{}, errors.New("local")
			}
			return Identity{Provider: p[0], Issuer: p[1], Subject: p[2]}, nil
		},
		Format: func(i Identity) string { return i.Provider + "|" + i.Issuer + "|" + i.Subject }})
	if err != nil {
		t.Fatal(err)
	}
	return e, c, st
}

func issue(t *testing.T, e *Enrollments, id, uid string) string {
	t.Helper()
	v, err := e.Issue(t.Context(), auth.Session{Principal: auth.Principal{Kind: auth.KindUser, ID: id, AccountUID: uid}})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func stored(t *testing.T, st store.Store) int {
	t.Helper()
	l, err := st.List(t.Context(), internalv1.KindSession, store.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return len(l.Items)
}

func TestReapKeepsSessionsInUse(t *testing.T) {
	e, c, st := setup(t)
	busy, idle := issue(t, e, "local:a", "u"), issue(t, e, "local:a", "u")
	_ = idle
	// One browser works for two hours, with the activity recorded.
	for range 24 {
		c.now = c.now.Add(5 * time.Minute)
		s, err := e.Load(t.Context(), busy)
		if err != nil {
			t.Fatal(err)
		}
		v, changed, err := e.Touch(t.Context(), &s)
		if err != nil {
			t.Fatal(err)
		}
		if changed {
			busy = v
		}
		select {
		case x := <-e.touch:
			e.recordTouch(t.Context(), x)
			if err := e.Prime(t.Context()); err != nil {
				t.Fatal(err)
			}
		default:
		}
		e.reap(t.Context())
	}
	if n := stored(t, st); n != 1 {
		t.Fatalf("%d records, want the session in use", n)
	}
	if _, err := e.Load(t.Context(), busy); err != nil {
		t.Fatalf("the session in use: %v", err)
	}
	if got := e.Sessions("local:a"); len(got) != 1 || !got[0].IdleExpiresAt.After(c.now) {
		t.Fatalf("list: %+v", got)
	}
	c.now = c.now.Add(12 * time.Hour)
	e.reap(t.Context())
	if n := stored(t, st); n != 0 {
		t.Fatalf("%d records after the lifetime", n)
	}
}

func TestActivityDoesNotRestoreARevokedSession(t *testing.T) {
	e, c, st := setup(t)
	cookie := issue(t, e, "local:a", "u")
	s, err := e.Load(t.Context(), cookie)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Revoke(t.Context(), s.ID); err != nil {
		t.Fatal(err)
	}
	e.recordTouch(t.Context(), touch{internalv1.SessionName(s.ID), c.now.Add(time.Hour)})
	if stored(t, st) != 0 {
		t.Fatal("late activity created the record again")
	}
	if _, err := e.Load(t.Context(), cookie); !errors.Is(err, session.ErrRevoked) {
		t.Fatalf("revoked cookie: %v", err)
	}
	if err := e.Revoke(t.Context(), s.ID); err != nil {
		t.Fatalf("a second sign-out: %v", err)
	}
}

func TestSessionLimitEndsTheLongestIdle(t *testing.T) {
	e, c, st := setup(t)
	first := issue(t, e, "local:a", "u")
	other := issue(t, e, "local:b", "u")
	for range MaxSessions {
		c.now = c.now.Add(time.Second)
		issue(t, e, "local:a", "u")
	}
	if n := stored(t, st); n != MaxSessions+1 {
		t.Fatalf("%d records", n)
	}
	if _, err := e.Load(t.Context(), first); !errors.Is(err, session.ErrRevoked) {
		t.Fatalf("the longest idle session: %v", err)
	}
	if _, err := e.Load(t.Context(), other); err != nil {
		t.Fatalf("a session of a different account: %v", err)
	}
}

// Two logouts in one second must also end the session issued between them,
// whose issue time is one second after the first floor.
func TestFloorCoversASessionOfTheSameSecond(t *testing.T) {
	e, _, _ := setup(t)
	id := Identity{Provider: "corp", Issuer: "https://i", Subject: "s"}
	logout := func() {
		t.Helper()
		a := e.Accounts()[0]
		if err := e.Administer(t.Context(), a.Digest(), a.Spec.UID, Revision(a), "logout"); err != nil {
			t.Fatal(err)
		}
	}
	signIn := func() auth.Principal {
		t.Helper()
		uid, from, err := e.SignIn(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return auth.Principal{Kind: auth.KindUser, ID: "corp|https://i|s", AccountUID: uid, CredentialIssuedAt: from}
	}
	signIn()
	logout()
	p := signIn()
	if _, err := e.LoadPrincipal(t.Context(), p); err != nil {
		t.Fatalf("sign-in right after a logout: %v", err)
	}
	logout()
	if _, err := e.LoadPrincipal(t.Context(), p); err == nil {
		t.Fatal("the second logout in the same second missed the session")
	}
}

func TestSignInRefreshesTheProfileAndKeepsTheState(t *testing.T) {
	e, _, _ := setup(t)
	id := Identity{Provider: "corp", Issuer: "https://i", Subject: "s", Username: "old", Email: "old@example.com"}
	uid, _, err := e.SignIn(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	id.Username, id.Email = "new", "new@example.com"
	again, _, err := e.SignIn(context.Background(), id)
	a := e.Accounts()
	if err != nil || again != uid || len(a) != 1 || a[0].Spec.Username != "new" || a[0].Spec.Email != "new@example.com" {
		t.Fatalf("%v %s %s %+v", err, uid, again, a[0].Spec)
	}
	if err := e.Administer(t.Context(), a[0].Digest(), uid, Revision(a[0]), "disable"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.SignIn(t.Context(), id); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled: %v", err)
	}
}
