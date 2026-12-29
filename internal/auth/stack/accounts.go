package stack

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	internalv1 "github.com/robertherbaugh/kudurru/api/internalkinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/auth"
	"github.com/robertherbaugh/kudurru/internal/auth/enroll"
)

// SessionInfo is a browser session as its owner sees it.
type SessionInfo struct {
	ID            string    `json:"id"`
	IssuedAt      time.Time `json:"issuedAt"`
	ExpiresAt     time.Time `json:"expiresAt"`
	IdleExpiresAt time.Time `json:"idleExpiresAt"`
	Current       bool      `json:"current"`
	// Revoked is always false: a revoked session has no record here.
	Revoked bool `json:"revoked"`
}

func (s *Stack) handleListSessions(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFrom(r.Context())
	current := ""
	sess, cookie := auth.SessionFrom(r.Context())
	if cookie {
		current = internalv1.SessionName(sess.ID)
	}
	items := []SessionInfo{}
	for _, i := range s.enrolled.Sessions(p.ID) {
		row := SessionInfo{ID: i.ID, IssuedAt: i.IssuedAt, ExpiresAt: i.ExpiresAt, IdleExpiresAt: i.IdleExpiresAt, Current: i.ID == current}
		if row.Current {
			row.IdleExpiresAt = sess.IdleExpiresAt.UTC() // the exact one
		}
		items = append(items, row)
	}
	writeList(w, r, items, nil)
}

func (s *Stack) handleRevokeSession(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFrom(r.Context())
	id := r.PathValue("id")
	switch err := s.enrolled.RevokeOwn(r.Context(), p.ID, id); {
	case errors.Is(err, enroll.ErrNotFound):
		writeErr(w, r, &auth.Error{Status: http.StatusNotFound, Key: "not_found", Message: "no such session of this account"})
		return
	case err != nil:
		writeErr(w, r, &auth.Error{Status: http.StatusServiceUnavailable, Key: "unavailable", Message: "the session could not be ended; try again", Err: err})
		return
	}
	if sess, ok := auth.SessionFrom(r.Context()); ok && internalv1.SessionName(sess.ID) == id {
		s.cookie.Clear(w, r)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// ExternalUserInfo is the account of an OIDC user. Name is a digest of the
// identity, never a username.
type ExternalUserInfo struct {
	Name        string     `json:"name"`
	UID         string     `json:"uid"`
	Revision    string     `json:"revision"`
	Provider    string     `json:"provider"`
	ProviderUID string     `json:"providerUID"`
	Origin      string     `json:"origin"`
	Issuer      string     `json:"issuer"`
	Subject     string     `json:"subject"`
	Username    string     `json:"username"`
	DisplayName string     `json:"displayName"`
	Email       string     `json:"email"`
	Groups      []string   `json:"groups"`
	Disabled    bool       `json:"disabled"`
	CreatedAt   time.Time  `json:"createdAt"`
	ValidAfter  *time.Time `json:"validAfter,omitempty"`
}

func (s *Stack) externalUserInfo(a *internalv1.ExternalAccount) ExternalUserInfo {
	out := ExternalUserInfo{Name: a.Digest(), UID: a.Spec.UID, Revision: enroll.Revision(a), Provider: a.Spec.Provider, Issuer: a.Spec.Issuer, Subject: a.Spec.Subject,
		Username: a.Spec.Username, DisplayName: a.Spec.DisplayName, Email: a.Spec.Email, Groups: append([]string{}, a.Spec.Groups...), Disabled: a.Spec.Disabled, CreatedAt: a.Spec.CreatedAt.UTC()}
	for _, c := range s.configIDPs {
		if c.Name == a.Spec.Provider {
			out.Origin = "config"
		}
	}
	if out.Origin == "" {
		out.Origin = "object"
		for _, idp := range s.idps.List() {
			if idp.Name == a.Spec.Provider {
				out.ProviderUID = string(idp.UID)
			}
		}
	}
	if at := a.Spec.ValidAfter; at != nil {
		v := at.UTC()
		out.ValidAfter = &v
	}
	return out
}

var (
	digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	uidPattern    = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// accountPage reads limit (1 to 100, default 50) and continue, the name of
// the last account of the previous page.
func accountPage(r *http.Request) (limit int, after string, ok bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, "", false
	}
	for k, v := range q {
		if (k != "limit" && k != "continue") || len(v) != 1 {
			return 0, "", false
		}
	}
	limit = 50
	if q.Has("limit") {
		if limit, err = strconv.Atoi(q.Get("limit")); err != nil || limit < 1 || limit > 100 {
			return 0, "", false
		}
	}
	after = q.Get("continue")
	return limit, after, after == "" || digestPattern.MatchString(after)
}

func (s *Stack) handleListExternalUsers(w http.ResponseWriter, r *http.Request) {
	limit, after, ok := accountPage(r)
	if !ok {
		writeErr(w, r, &auth.Error{Status: http.StatusBadRequest, Key: "invalid", Message: "invalid account page"})
		return
	}
	page := listEnvelope{TookMS: auth.TookMS(r)}
	items := []ExternalUserInfo{}
	for _, a := range s.enrolled.Accounts() {
		if a.Digest() <= after {
			continue
		}
		if len(items) == limit {
			page.Continue = items[limit-1].Name
			break
		}
		items = append(items, s.externalUserInfo(a))
	}
	page.Items = items
	writeJSON(w, http.StatusOK, page)
}

func (s *Stack) handleGetExternalUser(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	a, ok := s.enrolled.Account(name)
	if !ok || !digestPattern.MatchString(name) {
		writeErr(w, r, &auth.Error{Status: http.StatusNotFound, Key: "not_found", Message: "no such external account"})
		return
	}
	writeJSON(w, http.StatusOK, s.externalUserInfo(a))
}

// externalUserCommand names the account exactly as the operator reviewed it.
type externalUserCommand struct {
	UID      string `json:"uid"`
	Revision string `json:"revision"`
}

func (s *Stack) handleExternalUserAction(action string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		var req externalUserCommand
		if e := decode(r, &req); e != nil {
			writeErr(w, r, e)
			return
		}
		if !digestPattern.MatchString(name) || !uidPattern.MatchString(req.UID) || !digestPattern.MatchString(req.Revision) {
			writeErr(w, r, &auth.Error{Status: http.StatusBadRequest, Key: "invalid", Message: "the exact name, uid and revision of the reviewed account are required"})
			return
		}
		switch err := s.enrolled.Administer(r.Context(), name, req.UID, req.Revision, action); {
		case errors.Is(err, enroll.ErrNotFound):
			writeErr(w, r, &auth.Error{Status: http.StatusNotFound, Key: "not_found", Message: "no such external account"})
			return
		case errors.Is(err, enroll.ErrConflict):
			writeErr(w, r, &auth.Error{Status: http.StatusConflict, Key: "conflict", Message: "the external account changed; refresh before making a new request"})
			return
		case err != nil:
			writeErr(w, r, &auth.Error{Status: http.StatusServiceUnavailable, Key: "unavailable", Message: "the account could not be changed", Err: err})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	})
}
