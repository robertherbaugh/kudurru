package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/apiclient"
	"github.com/robertherbaugh/kudurru/internal/store/replication"
	"github.com/robertherbaugh/kudurru/internal/store/sqlite"
)

func removalReview(t *testing.T, f *servingHTTPFixture, revoked bool) api.ClusterRemoveMemberCommand {
	t.Helper()
	w := f.call(t, "GET", "/cluster/enrollment", "", f.token, nil, "")
	expectServingHTTPStatus(t, w, http.StatusOK)
	var info api.ClusterEnrollmentInfo
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil || len(info.Members) != 2 || info.Mode != string(replication.Primary) {
		t.Fatal("missing enrolled primary roster", err)
	}
	for _, member := range info.Members {
		if member.Name == "peer" && member.MemberID != info.MemberID && member.Revoked == revoked {
			return api.ClusterRemoveMemberCommand{ClusterEnrollmentReview: info.ClusterEnrollmentReview,
				TargetMemberID: member.MemberID, ConfirmNode: member.Name, Reason: "retire isolated follower"}
		}
	}
	t.Fatal("missing expected reviewed follower")
	return api.ClusterRemoveMemberCommand{}
}

func TestClusterRemoveMemberCLIActualRouter(t *testing.T) {
	f := newJoinTokenFixture(t)
	in := removalReview(t, f, false)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); f.server.ServeHTTP(w, r) }))
	defer srv.Close()
	run := func(args ...string) (string, error) {
		var out strings.Builder
		cmd := newRoot()
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(append([]string{"--server", srv.URL, "--token", f.token, "-o", "json", "cluster", "remove-member"}, args...))
		err := cmd.ExecuteContext(t.Context())
		return out.String(), err
	}
	args := []string{"--cluster-id", in.ClusterID, "--member-id", in.MemberID, "--source-digest", in.SourceDigest,
		"--owner-digest", in.OwnerDigest, "--target-member-id", in.TargetMemberID, "--reason", in.Reason}
	if _, err := run(args...); err == nil || requests.Load() != 0 {
		t.Fatal("missing confirmation performed I/O")
	}
	output, err := run(append(args, "--confirm-node", in.ConfirmNode)...)
	if err != nil || requests.Load() != 1 {
		t.Fatal("retirement failed or repeated", err, output)
	}
	var receipt api.ClusterRemoveMemberReceipt
	if json.Unmarshal([]byte(output), &receipt) != nil || !receipt.Committed || receipt.TargetMemberID != in.TargetMemberID {
		t.Fatal("missing committed retirement receipt")
	}
	a, owner, err := f.s.opts.Store.ReadMemberEnrollment(t.Context())
	if err != nil || a.MemberID != in.MemberID || owner.Digest() == in.OwnerDigest {
		t.Fatal("incorrect durable owner after retirement", err)
	}
	for _, member := range owner.State().Members() {
		if member.ID == in.MemberID {
			if peers, err := memberListenerPeers(owner, member.Trust); err != nil || len(peers) != 0 {
				t.Fatal("retired follower remained eligible for member TLS", err)
			}
		} else if _, err := memberListenerPeers(owner, member.Trust); err == nil {
			t.Fatal("retired follower permitted as listener identity")
		}
	}
	localUsersFresh(t, f)
	awaitServingWakesPublished(t, f.s)
	retired := removalReview(t, f, true)
	c, err := apiclient.New(srv.URL, apiclient.Options{Token: f.token})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []api.ClusterRemoveMemberCommand{in, retired} {
		if err := c.RemoveClusterMember(t.Context(), q, nil); !apiclient.IsKey(err, "conflict") {
			t.Fatal("replayed or already retired command did not conflict", err)
		}
	}
	entries, err := f.s.opts.Store.ReadAudit(t.Context(), sqlite.AuditQuery{Kind: "ClusterMember", Name: in.TargetMemberID})
	if err != nil || len(entries) != 1 || entries[0].Action != "cluster.remove-member" || entries[0].Actor == "" || entries[0].Authz == "" || entries[0].Reason != in.Reason {
		t.Fatal("missing attributed retirement audit", err)
	}
	if err := f.s.opts.Store.VerifyAudit(t.Context()); err != nil {
		t.Fatal(err)
	}
	next := joinTokenReview(t, f)
	next.Name, next.Address = "peer", "127.0.0.2:8082"
	var invitation api.ClusterJoinTokenReceipt
	if err := c.IssueClusterJoinToken(t.Context(), next, &invitation); err != nil {
		t.Fatal("reuse refused", err)
	}
	checkJoinToken(t, f, next, invitation)
}

func TestClusterRemoveMemberRefusals(t *testing.T) {
	f := newJoinTokenFixture(t)
	in := removalReview(t, f, false)
	before := roleBindingImage(t, f.s.opts.Store)
	for _, mode := range []string{"owner", "source", "cluster", "member", "self", "missing", "confirmation", "blank", "unknown-field", "duplicate", "anonymous", "audit-failed"} {
		t.Run(mode, func(t *testing.T) {
			q := in
			want := http.StatusConflict
			switch mode {
			case "owner":
				q.OwnerDigest = strings.Repeat("a", 64)
			case "source":
				q.SourceDigest = strings.Repeat("a", 64)
			case "cluster":
				q.ClusterID = uuid.NewString()
			case "member":
				q.MemberID = uuid.NewString()
			case "self":
				q.TargetMemberID, q.ConfirmNode, want = q.MemberID, "primary", http.StatusBadRequest
			case "missing":
				q.TargetMemberID = uuid.NewString()
			case "confirmation":
				q.ConfirmNode = "other"
			case "blank":
				q.Reason, want = " ", http.StatusBadRequest
			case "unknown-field", "duplicate":
				want = http.StatusBadRequest
			case "anonymous":
				want = http.StatusUnauthorized
			case "audit-failed":
				db, err := sql.Open("sqlite", f.s.opts.Store.Path())
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = db.Close() }()
				if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER refuse_member_audit BEFORE INSERT ON audit WHEN NEW.action='cluster.remove-member' BEGIN SELECT RAISE(ABORT,'member-audit-test'); END`); err != nil {
					t.Fatal(err)
				}
			}
			raw := roleBindingBody(t, q)
			if mode == "duplicate" {
				raw = strings.Replace(raw, `"confirmNode":"peer"`, `"confirmNode":"other","confirmNode":"peer"`, 1)
			}
			if mode == "unknown-field" {
				raw = strings.Replace(raw, `"confirmNode":"peer"`, `"extra":true,"confirmNode":"peer"`, 1)
			}
			r := httptest.NewRequest("POST", "/api/v1/cluster/remove-member", strings.NewReader(raw))
			r.Header.Set("Content-Type", "application/json")
			if mode != "anonymous" {
				r.Header.Set("Authorization", "Bearer "+f.token)
			}
			w := &joinTokenWriter{ResponseRecorder: httptest.NewRecorder()}
			f.server.ServeHTTP(w, r)
			if mode == "audit-failed" {
				if w.Code < 500 {
					t.Fatal("audit failure did not abort retirement", w.Code)
				}
			} else {
				expectServingHTTPStatus(t, w.ResponseRecorder, want)
			}
			roleBindingUnchanged(t, f.s.opts.Store, before)
		})
	}
}

// A second spelling must not replace any of the seven reviewed fields.
// Put the valid value last so case-insensitive decoding would really retire
// the follower, not merely reject a mismatched ID or name at a later stage.
func TestClusterRemoveMemberRequiresExactFields(t *testing.T) {
	f := newJoinTokenFixture(t)
	in := removalReview(t, f, false)
	valid := roleBindingBody(t, in)
	before := roleBindingImage(t, f.s.opts.Store)
	for _, key := range []string{"clusterID", "memberID", "sourceDigest", "ownerDigest", "targetMemberID", "confirmNode", "reason"} {
		original := `"` + key + `":`
		alias := `"` + strings.ToUpper(key) + `":`
		for mode, replacement := range map[string]string{"wrong-case": alias, "duplicate-alias": alias + `"other",` + original} {
			t.Run(key+"/"+mode, func(t *testing.T) {
				raw := strings.Replace(valid, original, replacement, 1)
				if raw == valid {
					t.Fatal("fixture missing field")
				}
				r := httptest.NewRequest("POST", "/api/v1/cluster/remove-member", strings.NewReader(raw))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Authorization", "Bearer "+f.token)
				w := &joinTokenWriter{ResponseRecorder: httptest.NewRecorder()}
				f.server.ServeHTTP(w, r)
				expectServingHTTPStatus(t, w.ResponseRecorder, http.StatusBadRequest)
				roleBindingUnchanged(t, f.s.opts.Store, before)
			})
		}
	}
}

func TestClusterRemoveMemberSourceCapturedBeforeBody(t *testing.T) {
	f := newJoinTokenFixture(t)
	in := removalReview(t, f, false)
	interposed := false
	body := &clusterActivationBody{Reader: strings.NewReader(roleBindingBody(t, in)), before: func() {
		interposed = true
		writer, err := f.s.opts.Store.WriterToken()
		if err != nil {
			t.Fatal(err)
		}
		if err := f.s.opts.Store.Command(sqlite.WithWriterToken(t.Context(), writer), writer.Term(), func(ctx context.Context, tx *sqlite.CommandTx) error {
			return tx.PutSection(ctx, "dedup", replication.Entry{Key: "interposed", Data: []byte(`{}`)})
		}); err != nil {
			t.Fatal(err)
		}
	}}
	r := httptest.NewRequest("POST", "/api/v1/cluster/remove-member", nil)
	r.Body = body
	r.Header.Set("Authorization", "Bearer "+f.token)
	r.Header.Set("Content-Type", "application/json")
	w := &joinTokenWriter{ResponseRecorder: httptest.NewRecorder()}
	f.server.ServeHTTP(w, r)
	if !interposed || w.Code < 400 {
		t.Fatal("late source rescued original command")
	}
	_, owner, err := f.s.opts.Store.ReadMemberEnrollment(t.Context())
	if err != nil || owner.Digest() != in.OwnerDigest {
		t.Fatal("refused operation changed owner", err)
	}
}

func TestClusterRemoveMemberCLIRequiresConfirmedReceipt(t *testing.T) {
	target := uuid.NewString()
	valid := `{"committed":true,"targetMemberID":"` + target + `"}`
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"empty", http.StatusOK, ""},
		{"no-content", http.StatusNoContent, ""},
		{"missing", http.StatusOK, "{}"},
		{"uncommitted", http.StatusOK, strings.Replace(valid, "true", "false", 1)},
		{"different-member", http.StatusOK, strings.Replace(valid, target, uuid.NewString(), 1)},
		{"duplicate", http.StatusOK, strings.Replace(valid, `"committed":`, `"committed":false,"committed":`, 1)},
		{"case-alias", http.StatusOK, strings.Replace(valid, `"committed":`, `"Committed":false,"committed":`, 1)},
		{"trailing", http.StatusOK, valid + "{}"},
		{"redirect", http.StatusTemporaryRedirect, ""},
		{"completion-unknown", http.StatusServiceUnavailable, `{"error":{"key":"completion_unknown"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/cluster/remove-member" {
					t.Errorf("unexpected retirement request: %s %s", r.Method, r.URL.Path)
				}
				if tc.status == http.StatusTemporaryRedirect {
					w.Header().Set("Location", "/unexpected")
				}
				w.WriteHeader(tc.status)
				if tc.body != "" {
					_, _ = w.Write([]byte(tc.body))
				}
			}))
			defer srv.Close()
			var out strings.Builder
			cmd := newRoot()
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"--server", srv.URL, "--token", "test-token", "-o", "json", "cluster", "remove-member",
				"--cluster-id", uuid.NewString(), "--member-id", uuid.NewString(), "--source-digest", strings.Repeat("a", 64),
				"--owner-digest", strings.Repeat("b", 64), "--target-member-id", target, "--confirm-node", "peer", "--reason", "retire isolated follower"})
			err := cmd.ExecuteContext(t.Context())
			if err == nil || !strings.Contains(err.Error(), "completion is unknown") || !strings.Contains(err.Error(), "Do not replay") || calls.Load() != 1 || strings.Contains(out.String(), `"committed":true`) {
				t.Fatalf("unconfirmed receipt returned success or replayed: calls=%d err=%v output=%s", calls.Load(), err, out.String())
			}
		})
	}
}
