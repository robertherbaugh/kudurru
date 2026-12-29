package listfetcher

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/blocking"
	"github.com/robertherbaugh/kudurru/internal/blocking/matcher"
	"github.com/robertherbaugh/kudurru/internal/listdata/catalogue"
)

// ErrIncomplete means a complete candidate cannot yet be compiled. The caller
// retains its previous WHOLE serving bundle, never individual old list results.
var ErrIncomplete = errors.New("listfetcher: complete candidate bodies unavailable")

// CompleteOptions bounds one candidate's list preparation. Catalogue must be
// the exact immutable catalogue used by that candidate's policy/blocking owners.
// Public objects must already have passed the local image/schema validator.
type CompleteOptions struct {
	Cache                  *DiskCache
	Catalogue              *catalogue.Catalogue
	Compile                blocking.CompileOptions
	MaxLists, MaxSources   int
	MaxBodyBytes, MaxBytes int64
	// MaxProgramBytes bounds reserved expression storage across all lists,
	// independently of the source-body byte budget. Zero uses 128 MiB;
	// explicit values cannot exceed that ceiling. This is not total RSS.
	MaxProgramBytes int64
	// Last keeps what the previous candidates of this node loaded. Nil keeps
	// nothing: a list that fails has no previous version.
	Last *LastLists
}

// PreparedLists contains an immutable exact-input compilation. Preparation
// performs local disk reads only; the background fetcher supplies missing bodies.
type PreparedLists struct {
	Snapshot *blocking.Snapshot
	Identity string
	// Failed names, sorted, the lists whose stored version did not load
	// completely: a source is not a list, or its expressions do not fit. Each
	// is in Snapshot with its previous version or with what did load, and
	// Snapshot.LoadErrors gives the reason.
	Failed []string
}

// PrepareComplete compiles all enabled lists from one captured object cut.
// External text sources require their explicitly published digest and matching
// bytes at the configured source key. Empty/mismatched digests never authorize
// a cache fallback. File descriptors stay pinned across verification and parsing.
// RPZ remains an explicit external-policy list, with its own captured owner.
//
// The content of lists never refuses the candidate (#333, #335): a list whose
// verified content is not a list, or whose expressions do not fit into
// MaxProgramBytes next to the other lists, keeps its previous version
// (opts.Last). Without one, it applies the sources that did load, or nothing.
// It is in Failed. A user can store such a list, and must not stop every later
// configuration change with it, or the lists that already apply.
func PrepareComplete(ctx context.Context, objects []*public.BlockList, opts CompleteOptions) (*PreparedLists, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.Cache == nil || opts.Catalogue == nil || opts.Compile.RegexHardCap < 0 {
		return nil, ErrIncomplete
	}
	if opts.MaxLists == 0 {
		opts.MaxLists = 4096
	}
	if opts.MaxSources == 0 {
		opts.MaxSources = 16384
	}
	if opts.MaxBodyBytes == 0 {
		opts.MaxBodyBytes = DefaultMaxHTTPSize
	}
	if opts.MaxBytes == 0 {
		opts.MaxBytes = 256 << 20
	}
	if opts.MaxProgramBytes == 0 {
		opts.MaxProgramBytes = 128 << 20
	}
	if opts.MaxProgramBytes < 1 || opts.MaxProgramBytes > 128<<20 {
		return nil, ErrTooLarge
	}
	opts.Compile.ProgramBudget = opts.Compile.ProgramBudget.Child(opts.MaxProgramBytes)
	retained := false
	defer func() {
		if !retained {
			opts.Compile.ProgramBudget.Rewind(0)
		}
	}()
	if opts.MaxLists < 1 || opts.MaxLists > 10000 || opts.MaxSources < 1 || opts.MaxSources > 100000 || opts.MaxBodyBytes < 1 || opts.MaxBodyBytes > 256<<20 || opts.MaxBytes < 1 || opts.MaxBytes > 1<<30 || len(objects) > opts.MaxLists {
		return nil, ErrTooLarge
	}
	left := opts.MaxBytes
	count := 0
	seen := map[string]bool{}
	cloned := make([]*public.BlockList, 0, len(objects))
	for _, object := range objects {
		if object == nil || object.Name == "" {
			return nil, ErrIncomplete
		}
		name := ListName(object.Namespace, object.Name)
		if seen[name] {
			return nil, ErrIncomplete
		}
		seen[name] = true
		count += len(object.Spec.Sources)
		if count > opts.MaxSources {
			return nil, ErrTooLarge
		}
		raw, err := json.Marshal(object)
		if err != nil || int64(len(raw)) > left {
			return nil, ErrTooLarge
		}
		left -= int64(len(raw))
		cloned = append(cloned, object.DeepCopy())
	}
	slices.SortFunc(cloned, func(a, b *public.BlockList) int {
		return strings.Compare(ListName(a.Namespace, a.Name), ListName(b.Namespace, b.Name))
	})
	compileOptions := []string{fmt.Sprint(opts.Compile.RegexHardCap), fmt.Sprint(opts.Compile.ProgramBytes), fmt.Sprint(opts.MaxProgramBytes)}
	fingerprint := &fpBuilder{}
	fingerprint.add(append([]string{"complete-lists/v3-last-version", opts.Catalogue.Fingerprint()}, compileOptions...)...)
	var plans []*plannedList
	for _, object := range cloned {
		if !public.IsDisabled(object) && object.DeletionTimestamp == nil {
			pl := plan(object, DefaultRefreshInterval, DefaultMinRefreshInterval)
			plans = append(plans, &pl)
		}
	}
	specs := opts.Catalogue.Specs()
	if len(plans)+len(specs) > opts.MaxLists {
		return nil, ErrTooLarge
	}
	// The service catalog first: no BlockList takes its space.
	var compiled []*blocking.List
	for _, spec := range specs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		list, err := blocking.Compile(contextSpec(ctx, spec, nil), nil, opts.Compile)
		if err != nil {
			if errors.Is(err, matcher.ErrProgramBudget) {
				return nil, errors.Join(ErrIncomplete, err)
			}
			return nil, ErrIncomplete
		}
		compiled = append(compiled, list)
	}
	loader := newListLoader(opts, strings.Join(compileOptions, " "), left)
	loaded, err := loader.load(ctx, plans)
	if err != nil {
		return nil, err
	}
	var failedNames []string
	loadErrors := map[string]string{}
	for _, pl := range plans {
		l := loaded[pl.name]
		if l.failure != "" {
			failedNames = append(failedNames, pl.name)
			loadErrors[pl.name] = l.failure
		}
		compiled = append(compiled, l.list)
		fingerprint.add(l.identity, l.marker)
	}
	snapshot, err := blocking.NewSnapshot(1, compiled...)
	if err != nil {
		return nil, ErrIncomplete
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(fingerprint.String()))
	retained = true
	loader.commit(loaded)
	return &PreparedLists{Snapshot: snapshot.WithLoadErrors(loadErrors), Identity: hex.EncodeToString(digest[:]), Failed: failedNames}, nil
}

// verifyComplete checks that each published body of pl is exactly the one in the
// cache, and returns the spec to compile and the identity of the content. The
// bodies are in opened. An error refuses the whole candidate.
func verifyComplete(ctx context.Context, pl *plannedList, opts CompleteOptions, left *int64, opened *openedSources) (blocking.Spec, string, error) {
	spec := blocking.Spec{Name: pl.name, Mode: pl.mode, ExternalPolicy: pl.externalPolicy()}
	fp := &fpBuilder{}
	fp.add(pl.name, string(pl.mode))
	// Duplicate source/status names are ambiguous even if a map would select
	// one. The canonical image must identify every digest unambiguously.
	seen := map[string]bool{}
	for _, status := range pl.obj.Status.Sources {
		if status.Name == "" || seen[status.Name] {
			return blocking.Spec{}, "", ErrIncomplete
		}
		seen[status.Name] = true
	}
	seen = map[string]bool{}
	for i := range pl.sources {
		ps := &pl.sources[i]
		if seen[ps.name] {
			return blocking.Spec{}, "", ErrIncomplete
		}
		seen[ps.name] = true
		switch {
		case ps.disabled:
			fp.add(ps.name, "disabled")
		case ps.external:
			fp.add(ps.name, "rpz")
		case ps.key == "":
			spec.Sources = append(spec.Sources, ps.compileSource())
			fp.add(ps.fp(inlineDigest(ps.inline))...)
		case notDownloaded(ps):
			// No body of the source was ever published: the fetcher has not
			// finished a first download (it may be waiting on a URL that
			// never answers), or it tried and failed. The source
			// contributes nothing until a download publishes its digest,
			// which changes the object and so prepares a new candidate. A
			// failed attempt is reported on the list (Degraded); while the
			// first download is still running nothing is reported, until
			// the attempts end ("pending" below). Waiting
			// for the body instead would publish no serving generation at
			// all, for as long as the URL stays unreachable or silent
			// (D373). The cache is not consulted: a body without a
			// published digest never authorizes itself.
			if ps.status != nil && ps.status.Error != "" {
				fp.add(ps.name, "unavailable")
			} else {
				fp.add(ps.name, "pending")
			}
		case isHexName(ps.status.Digest) && strings.ToLower(ps.status.Digest) == ps.status.Digest && opts.Cache.AwaitBody(ps.key):
			// A digest is published, but this node holds no body for the
			// source as it is configured now: its first download here has
			// not finished (a cache lost or never filled, a URL changed
			// after the last download, a follower that has not pulled the
			// body yet). The source contributes nothing until the body is
			// stored, which wakes the serving publisher to prepare again
			// (DiskCache.AwaitBody). Waiting for the body instead would
			// publish no serving generation at all for as long as the URL
			// stays unreachable or silent (D373). A body this node holds
			// under another digest (a refresh not yet published) still
			// holds back the candidate below.
			fp.add(ps.name, "awaiting", ps.status.Digest)
		default:
			if !isHexName(ps.status.Digest) || strings.ToLower(ps.status.Digest) != ps.status.Digest {
				return blocking.Spec{}, "", ErrIncomplete
			}
			file, entry, err := opts.Cache.Open(ps.key)
			if err != nil {
				return blocking.Spec{}, "", ErrIncomplete
			}
			// Register the descriptor before any validation can return.
			source := opened.fileSource(ps.name, ps, file, entry.Size)
			if entry.Digest != ps.status.Digest || entry.Size < 0 || entry.Size > opts.MaxBodyBytes || entry.Size > *left {
				return blocking.Spec{}, "", ErrIncomplete
			}
			info, err := file.Stat()
			if err != nil || info.Size() != entry.Size || !info.Mode().IsRegular() {
				return blocking.Spec{}, "", ErrIncomplete
			}
			hash := sha256.New()
			n, err := io.Copy(hash, contextReader{ctx, io.NewSectionReader(file, 0, entry.Size)})
			if err != nil {
				return blocking.Spec{}, "", err
			}
			if n != entry.Size || hex.EncodeToString(hash.Sum(nil)) != entry.Digest {
				return blocking.Spec{}, "", ErrDigestMismatch
			}
			*left -= entry.Size
			spec.Sources = append(spec.Sources, source)
			fp.add(ps.key)
			fp.add(ps.fp(entry.Digest)...)
		}
	}
	if len(spec.Sources) == 0 && !spec.ExternalPolicy {
		spec.Sources = []blocking.Source{emptySource()}
	}
	return spec, fp.String(), nil
}

// failureText is the compile error for Diagnosis. It names the list, the
// source and the reason, never the content. A source without a name is called
// by its URL, which can contain a token.
func failureText(pl *plannedList, err error) string {
	text := strings.ReplaceAll(err.Error(), "\n", "; ")
	for i := range pl.sources {
		if ps := &pl.sources[i]; ps.cm == nil && ps.key != "" && ps.name == ps.key {
			text = strings.ReplaceAll(text, strconv.Quote(ps.name), strconv.Quote(redact(ps.name)))
		}
	}
	return truncate(text, maxStatusError)
}

// notDownloaded reports a downloaded source (URL or ConfigMap) for which no
// body was ever published: no status entry yet (the first download has not
// finished), or an entry without a digest (with the error of a failed
// download, or none while the first one is still running). A source whose
// status has a digest is compiled from that verified body and waits while
// this node's cache does not hold it.
func notDownloaded(ps *plannedSource) bool {
	return ps.key != "" && (ps.status == nil || ps.status.Digest == "")
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

type contextReadCloser struct {
	contextReader
	io.Closer
}

// recordingReader keeps the first read error other than the end of the body.
type recordingReader struct {
	io.ReadCloser
	failed *error
}

func (r recordingReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && *r.failed == nil {
		*r.failed = err
	}
	return n, err
}

// contextSpec stops the reads of spec with ctx. A failure to open or read a
// source, as opposed to its content, goes to readErr when that is not nil.
func contextSpec(ctx context.Context, spec blocking.Spec, readErr *error) blocking.Spec {
	if readErr == nil {
		readErr = new(error)
	}
	spec.Sources = slices.Clone(spec.Sources)
	for i := range spec.Sources {
		open := spec.Sources[i].Open
		spec.Sources[i].Open = func() (io.ReadCloser, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			reader, err := open()
			if err != nil {
				*readErr = err
				return nil, err
			}
			return recordingReader{contextReadCloser{contextReader{ctx, reader}, reader}, readErr}, nil
		}
	}
	return spec
}
