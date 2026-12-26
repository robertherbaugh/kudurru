package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	devicekinds "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	integration "github.com/robertherbaugh/kudurru/api/integrationkinds/v1alpha1"
	internals "github.com/robertherbaugh/kudurru/api/internalkinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/runtimekinds"
	tsigkinds "github.com/robertherbaugh/kudurru/api/tsigkinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	zonekinds "github.com/robertherbaugh/kudurru/api/zonekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/store"
	"github.com/robertherbaugh/kudurru/internal/store/replication"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func imageOf(t *testing.T, s *Store) *replication.Image {
	t.Helper()
	i, err := s.ReadGeneration(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return i
}
func mirror(t *testing.T, primary *Store) *Store {
	t.Helper()
	s := openTemp(t, internalOptions, func(o *Options) { o.InitialMode = replication.Follower })
	if err := s.Enroll(context.Background(), primary.Authority().Term); err != nil {
		t.Fatal(err)
	}
	return s
}

// Capture before source acquisition, including exact no-ops. The helper only
// binds committed receiver evidence and retains one finite original operation.
func captureReplica(t *testing.T, s *Store) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	if s.Authority().Writable() {
		token, err := s.WriterToken()
		if err != nil {
			t.Fatal(err)
		}
		ctx = WithWriterToken(ctx, token)
	}
	if _, err := s.BindAnchorLifecycle(ctx); err != nil {
		t.Fatal(err)
	}
	captured, err := s.CaptureAnchorInstall(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return captured
}

func install(ctx context.Context, t *testing.T, s *Store, image *replication.Image) replication.Generation {
	t.Helper()
	v, err := s.ValidateImage(ctx, *image)
	if err != nil {
		t.Fatal(err)
	}
	cell, ok := ctx.Value(anchorInstallKey{}).(*anchorInstall)
	if !ok {
		t.Fatal("fixture did not retain original install capture")
	}
	g, err := s.InstallReplica(ctx, v, replication.InstallOptions{ExpectedTerm: image.Term, ExpectedInstalled: cell.installed})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func copyReplica(t *testing.T, receiver, primary *Store) replication.Generation {
	t.Helper()
	ctx := captureReplica(t, receiver)
	image, err := primary.ReadGeneration(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return install(ctx, t, receiver, image)
}

func TestReplicaCompleteReplacementPreservesPrivateStatusAndMetadata(t *testing.T) {
	ctx := context.Background()
	p := openTemp(t, internalOptions)
	z := mustApply(t, p, zone("home", "home.example."), store.ManagerFile("objects.yaml")).(*v1alpha1.DNSZone)
	z.Status.Serial = 2026101401
	if err := p.UpdateStatus(ctx, z); err != nil {
		t.Fatal(err)
	}
	u := &internals.LocalUser{ObjectMeta: metav1.ObjectMeta{Name: "alice"}, Spec: internals.LocalUserSpec{PasswordHash: "$argon2id$v=19$m=19456,t=2,p=1$c2FsdA$aGFzaA", TOTPSecret: "sealed-owner-ciphertext"}} // #nosec G101 -- Synthetic hash/ciphertext fixtures verify private image preservation; no real credentials.
	mustApply(t, p, u, store.ManagerSystem)
	_, err := p.ApplyCluster(ctx, nil, store.ApplyOptions{}, []SectionChange{{Section: "runtime", Key: "blocking", Data: json.RawMessage(`{"mode":"disabled"}`)}, {Section: "security", Key: "revocation", Data: json.RawMessage(`{"sealed":"opaque"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	s := mirror(t, p)
	first := imageOf(t, p)
	copyReplica(t, s, p)
	got := imageOf(t, s)
	left, _ := json.Marshal(got.Payload)
	right, _ := json.Marshal(first.Payload)
	var leftJSON, rightJSON any
	_ = json.Unmarshal(left, &leftJSON)
	_ = json.Unmarshal(right, &rightJSON)
	if !got.Generation().Same(first.Generation()) || !reflect.DeepEqual(leftJSON, rightJSON) {
		t.Fatal("source image changed in mirror")
	}
	if err := p.Delete(ctx, store.Key{Kind: "LocalUser", Name: "alice"}, store.DeleteOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	_, err = p.ApplyCluster(ctx, nil, store.ApplyOptions{}, []SectionChange{{Section: "security", Key: "revocation", Delete: true}})
	if err != nil {
		t.Fatal(err)
	}
	copyReplica(t, s, p)
	var gone internals.LocalUser
	if err := s.Get(ctx, store.Key{Kind: "LocalUser", Name: "alice"}, &gone); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted user survived: %v", err)
	}
	if len(imageOf(t, s).Payload.Security) != 0 {
		t.Fatal("deleted security row survived")
	}
	var back v1alpha1.DNSZone
	if err := s.Get(ctx, store.Key{Kind: "DNSZone", Name: "home"}, &back); err != nil {
		t.Fatal(err)
	}
	if back.Status.Serial != 2026101401 || store.ManagedBy(&back) != "file:objects.yaml" || back.UID != z.UID {
		t.Fatal("source metadata/status changed")
	}
}

func TestReplicaPublicIAMWithoutStatusSubresource(t *testing.T) {
	ctx := context.Background()
	primary := openTemp(t, internalOptions)
	binding := mustApply(t, primary, &v1alpha1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "operators", Namespace: "default"},
		Spec:       v1alpha1.RoleBindingSpec{Role: "admin", Subjects: []v1alpha1.BindingSubject{{Kind: "User", Name: "alice"}}},
	}, store.ManagerAPI)
	account := mustApply(t, primary, &v1alpha1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Name: "automation", Namespace: "default"},
	}, store.ManagerAPI).(*v1alpha1.ServiceAccount)
	account.Status.TokenID = "issued-token"
	if err := primary.UpdateStatus(ctx, account); err != nil {
		t.Fatal(err)
	}
	follower := mirror(t, primary)
	source := imageOf(t, primary)
	copyReplica(t, follower, primary)
	var got v1alpha1.RoleBinding
	if err := follower.Get(ctx, store.KeyOf(binding), &got); err != nil || got.UID != binding.GetUID() || got.Spec.Role != "admin" {
		t.Fatalf("binding lost across replica installation: %v", err)
	}
	var gotAccount v1alpha1.ServiceAccount
	if err := follower.Get(ctx, store.KeyOf(account), &gotAccount); err != nil || gotAccount.Status.TokenID != "issued-token" {
		t.Fatalf("account status lost across replica installation: %v", err)
	}
	for _, change := range []string{"invalid spec", "unexpected status"} {
		t.Run(change, func(t *testing.T) {
			bad := imageOf(t, primary)
			for n, raw := range bad.Payload.Objects {
				var doc map[string]any
				if err := json.Unmarshal(raw, &doc); err != nil {
					t.Fatal(err)
				}
				if doc["kind"] != "RoleBinding" {
					continue
				}
				if change == "invalid spec" {
					doc["spec"].(map[string]any)["subjects"] = []any{}
				} else {
					doc["status"] = map[string]any{"admin": true}
				}
				bad.Payload.Objects[n], _ = json.Marshal(doc)
			}
			if err := replication.Seal(bad); err != nil {
				t.Fatal(err)
			}
			if _, err := follower.ValidateImage(ctx, *bad); err == nil {
				t.Fatal("malformed IAM image accepted")
			}
			if !imageOf(t, follower).Generation().Same(source.Generation()) {
				t.Fatal("validation failure changed installed image")
			}
		})
	}
}

func TestReplicaInstallRollbackCASIdempotenceAndWatchLineage(t *testing.T) {
	ctx := context.Background()
	p := openTemp(t, internalOptions)
	s := mirror(t, p)
	mustApply(t, p, zone("home", "home.example."), store.ManagerAPI)
	first := imageOf(t, p)
	copyReplica(t, s, p)
	w, err := s.Watch(ctx, "DNSZone", store.WatchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	_ = next(t, w)
	bookmark := next(t, w)
	if !strings.Contains(bookmark.Object.GetResourceVersion(), ":") || bookmark.Cursor != bookmark.Object.GetResourceVersion() {
		t.Fatal("HA bookmark is not lineage-qualified")
	}
	a := s.Authority()
	beforeSeq := a.InstallSequence
	copyReplica(t, s, p)
	if s.Authority().InstallSequence != beforeSeq {
		t.Fatal("idempotent install advanced local sequence")
	}
	mustApply(t, p, zone("new", "new.example."), store.ManagerAPI)
	missingCtx := captureReplica(t, s)
	faultCtx := captureReplica(t, s)
	second := imageOf(t, p)
	v, err := s.ValidateImage(missingCtx, *second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallReplica(missingCtx, v, replication.InstallOptions{ExpectedTerm: a.Term, ExpectedInstalled: replication.Generation{}}); !errors.Is(err, replication.ErrCAS) {
		t.Fatalf("missing CAS accepted: %v", err)
	}
	if _, err := s.w.Exec(`CREATE TRIGGER reject_replica BEFORE INSERT ON objects WHEN NEW.name='new' BEGIN SELECT RAISE(ABORT,'injected'); END`); err != nil {
		t.Fatal(err)
	}
	_, err = s.InstallReplica(faultCtx, v, replication.InstallOptions{ExpectedTerm: a.Term, ExpectedInstalled: first.Generation()})
	var constraint interface{ Code() int }
	if !errors.As(err, &constraint) || constraint.Code() != 1811 {
		t.Fatal("install did not reach actual injected SQL constraint", err)
	}
	if !imageOf(t, s).Generation().Same(first.Generation()) || !reflect.DeepEqual(s.Authority(), a) {
		t.Fatal("failed install changed rows/authority")
	}
	if _, err := s.w.Exec(`DROP TRIGGER reject_replica`); err != nil {
		t.Fatal(err)
	}
	copyReplica(t, s, p)
	select {
	case <-w.(*watcher).exited:
	case <-time.After(time.Second):
		t.Fatal("old watch survived branch replacement")
	}
	if _, err := s.Watch(ctx, "DNSZone", store.WatchOptions{ResourceVersion: bookmark.Cursor}); !errors.Is(err, ErrWatchLineage) {
		t.Fatalf("old cursor accepted: %v", err)
	}
	if _, err := s.Watch(ctx, "DNSZone", store.WatchOptions{ResourceVersion: "1"}); !errors.Is(err, ErrWatchLineage) {
		t.Fatalf("unqualified HA cursor accepted: %v", err)
	}
}

func TestFencedWritesNoopsAndPersistedAuthority(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), FileName)
	s := openAt(t, path, internalOptions)
	z := mustApply(t, s, zone("home", "home.example."), store.ManagerAPI)
	token, err := s.WriterToken()
	if err != nil {
		t.Fatal(err)
	}
	newTerm := s.Authority().Term
	newTerm.Epoch++
	newTerm.PrimaryID = "successor"
	newTerm.PromotionID = "new-term"
	if _, err := s.ObserveAuthority(ctx, newTerm); err != nil {
		t.Fatal(err)
	}
	old := WithWriterToken(ctx, token)
	for _, operation := range []func() error{
		func() error {
			_, e := s.Apply(old, z, store.ApplyOptions{Manager: store.ManagerAPI, Force: true})
			return e
		},
		func() error { return s.UpdateStatus(old, z) },
		func() error { return s.Delete(old, store.KeyOf(z), store.DeleteOptions{Force: true}) },
		func() error { return s.DeleteMany(old, nil) },
		func() error { _, e := s.ApplyCluster(old, nil, store.ApplyOptions{}, nil); return e },
	} {
		if err := operation(); !errors.Is(err, replication.ErrFenced) {
			t.Fatalf("old writer accepted: %v", err)
		}
	}
	if s.Elector("controller").IsLeader() {
		t.Fatal("fenced elector leads")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	back := openAt(t, path, internalOptions, func(o *Options) { o.InitialMode = replication.Primary })
	if back.Authority().Mode != replication.Fenced || !back.Authority().Term.Same(newTerm) {
		t.Fatal("startup options erased persisted fence")
	}
}

func TestFenceDuringOptimisticPlanIncludingNoop(t *testing.T) {
	for _, noop := range []bool{false, true} {
		t.Run(map[bool]string{false: "mutation", true: "noop"}[noop], func(t *testing.T) {
			ctx := context.Background()
			s := openTemp(t)
			z := mustApply(t, s, zone("home", "home.example."), store.ManagerAPI).(*v1alpha1.DNSZone)
			ki := s.kinds.byKind["DNSZone"]
			reached, resume := make(chan struct{}), make(chan struct{})
			result := make(chan error, 1)
			go func() {
				_, err := s.mutate(ctx, false, func(q queryer) (*mutation, error) {
					prev, err := s.load(ctx, q, ki, store.KeyOf(z))
					if err != nil {
						return nil, err
					}
					changed := z.DeepCopy()
					if !noop {
						changed.Spec.DefaultTTL++
					}
					m, err := s.planApply(ctx, ki, store.KeyOf(z), changed, prev, store.ApplyOptions{Manager: store.ManagerAPI})
					close(reached)
					<-resume
					return m, err
				})
				result <- err
			}()
			<-reached
			term := s.Authority().Term
			term.Epoch++
			term.PrimaryID = "other"
			term.PromotionID = "other-term"
			if _, err := s.ObserveAuthority(ctx, term); err != nil {
				t.Fatal(err)
			}
			close(resume)
			if err := <-result; !errors.Is(err, replication.ErrFenced) {
				t.Fatalf("planned write crossed fence: %v", err)
			}
		})
	}
}

func TestAtomicObjectsAndOwnedSectionsRollback(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t)
	before := imageOf(t, s)
	_, err := s.ApplyCluster(ctx, []store.Object{zone("home", "home.example.")}, store.ApplyOptions{Manager: store.ManagerAPI}, []SectionChange{{Section: "settings", Key: "bad", Data: json.RawMessage(`{}`)}})
	if !errors.Is(err, replication.ErrInvalid) {
		t.Fatalf("duplicate settings authority accepted: %v", err)
	}
	if !imageOf(t, s).Generation().Same(before.Generation()) {
		t.Fatal("partial transaction committed")
	}
	out, err := s.ApplyCluster(ctx, []store.Object{zone("home", "home.example.")}, store.ApplyOptions{Manager: store.ManagerAPI}, []SectionChange{{Section: "runtime", Key: "blocking", Data: json.RawMessage(`{"mode":"disabled"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || imageOf(t, s).Revision != before.Revision+1 {
		t.Fatal("transaction did not own one source revision")
	}
}

func TestPromotionConflictDynamicElectionAndCAS(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := openTemp(t, internalOptions)
	s := mirror(t, p)
	copyReplica(t, s, p)
	e := s.Elector("controller")
	started, stopped := make(chan context.Context, 1), make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- e.Run(ctx, func(term context.Context) { started <- term; <-term.Done() }, func() { stopped <- struct{}{} })
	}()
	parent := imageOf(t, s).Generation()
	req := replication.PromoteRequest{ExpectedTerm: s.Authority().Term, ExpectedInstalled: parent, RequestID: "promote-once"}
	a, err := s.Promote(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Writable() || a.Parent == nil || !a.Parent.Same(parent) {
		t.Fatal("promotion lost base")
	}
	again, err := s.Promote(ctx, req)
	if err != nil || !again.Term.Same(a.Term) {
		t.Fatal("promotion retry allocated a new epoch")
	}
	var term context.Context
	select {
	case term = <-started:
	case <-time.After(time.Second):
		t.Fatal("dynamic elector did not start")
	}
	mustApply(t, s, zone("new", "new.example."), store.ManagerAPI)
	other := a.Term
	other.PrimaryID = "competing"
	other.PromotionID = "competing-term"
	if _, err := s.ObserveAuthority(ctx, other); !errors.Is(err, replication.ErrPromotionConflict) {
		t.Fatalf("same-epoch promotion accepted: %v", err)
	}
	select {
	case <-term.Done():
	case <-time.After(time.Second):
		t.Fatal("leader term was not cancelled")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("leader group did not stop")
	}
	if s.Authority().Mode != replication.Conflict || e.IsLeader() {
		t.Fatal("conflicted node remains writable")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestReplicationRejectsWrongClusterStaleAndFutureSchemas(t *testing.T) {
	ctx := context.Background()
	p := openTemp(t, internalOptions)
	s := mirror(t, p)
	mustApply(t, p, zone("home", "home.example."), store.ManagerAPI)
	first := imageOf(t, p)
	copyReplica(t, s, p)
	mustApply(t, p, zone("new", "new.example."), store.ManagerAPI)
	copyReplica(t, s, p)
	staleCtx := captureReplica(t, s)
	v, err := s.ValidateImage(staleCtx, *first)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.InstallReplica(staleCtx, v, replication.InstallOptions{ExpectedTerm: s.Authority().Term, ExpectedInstalled: imageOf(t, s).Generation()})
	if !errors.Is(err, replication.ErrStale) {
		t.Fatalf("stale: %v", err)
	}
	wrong := s.Authority().Term
	wrong.ClusterID = "different"
	if _, err := s.ObserveAuthority(ctx, wrong); !errors.Is(err, replication.ErrWrongCluster) {
		t.Fatalf("wrong cluster: %v", err)
	}
	future := *imageOf(t, p)
	future.StoreSchemaVersion++
	if _, err := s.ValidateImage(ctx, future); !errors.Is(err, replication.ErrIncompatible) {
		t.Fatalf("future schema: %v", err)
	}
}

// sinceCursor are the private kinds of the release that added
// IntegrationEventCursor (D379) and of those after it.
var sinceCursor = append([]string{integration.KindIntegrationEventCursor}, devicekinds.Kinds...)

// runtimeOptions registers the server's kinds as root does. With preCursor
// it registers them as a release before IntegrationEventCursor did: every
// kind but those of sinceCursor.
func runtimeOptions(preCursor bool) func(*Options) {
	return func(o *Options) {
		scheme, err := runtimekinds.NewScheme()
		if preCursor {
			scheme, err = internals.NewScheme()
			for _, add := range []func(*runtime.Scheme) error{zonekinds.AddToScheme, tsigkinds.AddToScheme, integration.AddSourceToScheme} {
				if err == nil {
					err = add(scheme)
				}
			}
			if err == nil {
				scheme.AddKnownTypes(v1alpha1.GroupVersion, &integration.IntegrationLedger{}, &integration.IntegrationLedgerList{}, &integration.IntegrationOperation{}, &integration.IntegrationOperationList{}, &integration.IntegrationBudget{}, &integration.IntegrationBudgetList{}, &integration.IntegrationDelivery{}, &integration.IntegrationDeliveryList{})
			}
		}
		if err != nil {
			panic(err)
		}
		o.Scheme = scheme
		o.InternalKinds = nil
		for _, kind := range runtimekinds.Private() {
			if !preCursor || !slices.Contains(sinceCursor, kind) {
				o.InternalKinds = append(o.InternalKinds, store.Kind(kind))
			}
		}
	}
}

// TestReplicationRefusesImageWithoutIntegrationEventCursor is the mixed-version
// check of the private kind D379 added (#132). An image of a primary from
// before the kind lacks it in its manifest and payload. A follower from
// before the kind installs such an image, and a follower of this release
// installs this release's image with its cursor. Each one refuses the
// other release's image as incompatible and keeps its installed generation.
func TestReplicationRefusesImageWithoutIntegrationEventCursor(t *testing.T) {
	ctx := context.Background()
	p := openTemp(t, runtimeOptions(false))
	mustApply(t, p, zone("home", "home.example."), store.ManagerAPI)
	owner := integration.Owner{ClusterID: p.Authority().Term.ClusterID, Namespace: "dns", Name: "sink", UID: "uid-sink"}
	cursor := &integration.IntegrationEventCursor{ObjectMeta: metav1.ObjectMeta{Name: integration.EventCursorName(owner)}, Spec: integration.IntegrationEventCursorSpec{FormatVersion: integration.FormatVersion, Owner: owner, Positions: map[string]string{"zone": "1"}, UpdatedAt: time.Unix(1000, 0).UTC()}}
	mustApply(t, p, cursor, "integration-ledger")
	follower := func(mutate func(*Options)) *Store {
		s := openTemp(t, mutate, func(o *Options) { o.InitialMode = replication.Follower })
		if err := s.Enroll(ctx, p.Authority().Term); err != nil {
			t.Fatal(err)
		}
		return s
	}
	// older is the primary's current image as a release before the kind
	// read it: no manifest entry and no cursor row.
	older := func() *replication.Image {
		t.Helper()
		i := imageOf(t, p)
		objects := len(i.Payload.Objects)
		i.KindManifest = slices.DeleteFunc(i.KindManifest, func(k replication.Kind) bool { return slices.Contains(sinceCursor, k.Kind) })
		i.Payload.Objects = slices.DeleteFunc(i.Payload.Objects, func(raw json.RawMessage) bool {
			return strings.Contains(string(raw), `"kind":"`+integration.KindIntegrationEventCursor+`"`)
		})
		if len(i.Payload.Objects) != objects-1 {
			t.Fatal("the older image still carries the cursor row")
		}
		if err := replication.Seal(i); err != nil {
			t.Fatal(err)
		}
		return i
	}
	refused := func(s *Store, image *replication.Image, what string) {
		t.Helper()
		before := imageOf(t, s).Generation()
		if _, err := s.ValidateImage(ctx, *image); !errors.Is(err, replication.ErrIncompatible) {
			t.Fatalf("%s: %v", what, err)
		}
		if after := imageOf(t, s).Generation(); after != before {
			t.Fatalf("%s moved the installed generation: %v -> %v", what, before, after)
		}
	}
	if !slices.ContainsFunc(imageOf(t, p).KindManifest, func(k replication.Kind) bool {
		return k.Kind == integration.KindIntegrationEventCursor && k.Count == 1
	}) {
		t.Fatal("the primary's manifest lacks its cursor")
	}

	// Positive controls: each release installs an image of its own.
	old := follower(runtimeOptions(true))
	install(captureReplica(t, old), t, old, older())
	newer := follower(runtimeOptions(false))
	copyReplica(t, newer, p)
	var got integration.IntegrationEventCursor
	if err := newer.Get(ctx, store.Key{Kind: integration.KindIntegrationEventCursor, Name: cursor.Name}, &got); err != nil || got.Spec.Positions["zone"] != "1" || got.Spec.Owner != owner {
		t.Fatal("the installed image lacks the cursor", got, err)
	}

	mustApply(t, p, zone("new", "new.example."), store.ManagerAPI)
	refused(newer, older(), "an image without IntegrationEventCursor")
	refused(old, imageOf(t, p), "an image with an unknown IntegrationEventCursor")
}

func TestReplicaRejectsIncompleteMetadataAndSameTermCounterRollback(t *testing.T) {
	ctx := context.Background()
	p := openTemp(t, internalOptions)
	mustApply(t, p, zone("home", "home.example."), store.ManagerAPI)
	s := mirror(t, p)
	image := imageOf(t, p)
	copyReplica(t, s, p)
	for _, field := range []string{"uid", "generation", "creationTimestamp"} {
		bad := *imageOf(t, p)
		var doc map[string]any
		if err := json.Unmarshal(bad.Payload.Objects[0], &doc); err != nil {
			t.Fatal(err)
		}
		delete(doc["metadata"].(map[string]any), field)
		bad.Payload.Objects[0], _ = json.Marshal(doc)
		if err := replication.Seal(&bad); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ValidateImage(ctx, bad); !errors.Is(err, replication.ErrInvalid) {
			t.Fatalf("missing %s: %v", field, err)
		}
	}
	staleCtx := captureReplica(t, s)
	bad := *imageOf(t, p)
	bad.Revision++
	bad.ObjectResourceVersion = 0
	bad.Payload.Objects = nil
	if err := replication.Seal(&bad); err != nil {
		t.Fatal(err)
	}
	v, err := s.ValidateImage(ctx, bad)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallReplica(staleCtx, v, replication.InstallOptions{ExpectedTerm: image.Term, ExpectedInstalled: image.Generation()}); !errors.Is(err, replication.ErrStale) {
		t.Fatalf("source rv rolled back within term: %v", err)
	}
}
