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
	"github.com/robertherbaugh/kudurru/internal/blocking/parser"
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
}

// PreparedLists contains an immutable exact-input compilation. Preparation
// performs local disk reads only; the background fetcher supplies missing bodies.
type PreparedLists struct {
	Snapshot *blocking.Snapshot
	Identity string
	// Failed names, sorted, the lists with a source that is not a list, or
	// that exceed their own program limit. Each is in Snapshot without what
	// failed, and Snapshot.Failed gives the reason.
	Failed []string
}

// PrepareComplete compiles all enabled lists from one captured object cut.
// External text sources require their explicitly published digest and matching
// bytes at the configured source key. Empty/mismatched digests never authorize
// a cache fallback. File descriptors stay pinned across verification and parsing.
// RPZ remains an explicit external-policy list, with its own captured owner.
//
// The content of one list never refuses the candidate (#333): a verified body
// that is not a list contributes nothing, like a source that was never
// downloaded, and the list is in Failed. A user can store such a list, and
// must not stop every later configuration change with it.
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
	fingerprint := &fpBuilder{}
	fingerprint.add("complete-lists/v2-lazy-dfa", opts.Catalogue.Fingerprint(), fmt.Sprint(opts.Compile.RegexHardCap), fmt.Sprint(opts.Compile.ProgramBytes), fmt.Sprint(opts.MaxProgramBytes))
	var compiled []*blocking.List
	var failedNames []string
	failed := map[string]string{}
	for _, object := range cloned {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if public.IsDisabled(object) || object.DeletionTimestamp != nil {
			continue
		}
		pl := plan(object, DefaultRefreshInterval, DefaultMinRefreshInterval)
		list, identity, failure, err := compileComplete(ctx, pl, opts, &left)
		if err != nil {
			return nil, err
		}
		if failure != "" {
			failedNames = append(failedNames, pl.name)
			failed[pl.name] = failure
		}
		compiled = append(compiled, list)
		fingerprint.add(identity)
	}
	for _, spec := range opts.Catalogue.Specs() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(compiled) >= opts.MaxLists {
			return nil, ErrTooLarge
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
	snapshot, err := blocking.NewSnapshot(1, compiled...)
	if err != nil {
		return nil, ErrIncomplete
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(fingerprint.String()))
	retained = true
	return &PreparedLists{Snapshot: snapshot.WithFailed(failed), Identity: hex.EncodeToString(digest[:]), Failed: failedNames}, nil
}

// compileComplete returns the compiled list, its identity and, when its
// content failed, the reason. An error refuses the whole candidate.
func compileComplete(ctx context.Context, pl plannedList, opts CompleteOptions, left *int64) (list *blocking.List, identity, failure string, err error) {
	var opened openedSources
	defer opened.close()
	spec := blocking.Spec{Name: pl.name, Mode: pl.mode, ExternalPolicy: pl.externalPolicy()}
	fp := &fpBuilder{}
	fp.add(pl.name, string(pl.mode))
	// Duplicate source/status names are ambiguous even if a map would select
	// one. The canonical image must identify every digest unambiguously.
	seen := map[string]bool{}
	for _, status := range pl.obj.Status.Sources {
		if status.Name == "" || seen[status.Name] {
			return nil, "", "", ErrIncomplete
		}
		seen[status.Name] = true
	}
	seen = map[string]bool{}
	for i := range pl.sources {
		ps := &pl.sources[i]
		if seen[ps.name] {
			return nil, "", "", ErrIncomplete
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
				return nil, "", "", ErrIncomplete
			}
			file, entry, err := opts.Cache.Open(ps.key)
			if err != nil {
				return nil, "", "", ErrIncomplete
			}
			// Register the descriptor before any validation can return.
			source := opened.fileSource(ps.name, ps, file, entry.Size)
			if entry.Digest != ps.status.Digest || entry.Size < 0 || entry.Size > opts.MaxBodyBytes || entry.Size > *left {
				return nil, "", "", ErrIncomplete
			}
			info, err := file.Stat()
			if err != nil || info.Size() != entry.Size || !info.Mode().IsRegular() {
				return nil, "", "", ErrIncomplete
			}
			hash := sha256.New()
			n, err := io.Copy(hash, contextReader{ctx, io.NewSectionReader(file, 0, entry.Size)})
			if err != nil {
				return nil, "", "", err
			}
			if n != entry.Size || hex.EncodeToString(hash.Sum(nil)) != entry.Digest {
				return nil, "", "", ErrDigestMismatch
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
	var readErr error
	list, err = blocking.Compile(contextSpec(ctx, spec, &readErr), nil, opts.Compile)
	if ctx.Err() != nil {
		return nil, "", "", ctx.Err()
	}
	if err != nil {
		switch {
		case readErr != nil:
			// A pinned body could not be read: that says nothing about the list.
			return nil, "", "", ErrIncomplete
		case errors.Is(err, matcher.ErrProgramBudget):
			if !exceedsOwnBudget(ctx, spec, opts) {
				return nil, "", "", errors.Join(ErrIncomplete, err)
			}
		case !errors.Is(err, parser.ErrHTML) && !errors.Is(err, parser.ErrBinary):
			return nil, "", "", ErrIncomplete
		}
		failure = failureText(&pl, err)
		// The marker keeps the identity different from that of an empty list.
		fp.add("failed")
		if list == nil {
			// Nothing is left of the list. It stays in the candidate, empty,
			// and one with an RPZ source still requires its feed (D390).
			spec.Sources = []blocking.Source{emptySource()}
			if list, err = blocking.Compile(spec, nil, opts.Compile); err != nil {
				return nil, "", "", ErrIncomplete
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, "", "", err
	}
	return list, fp.String(), failure, nil
}

// exceedsOwnBudget reports whether a list that did not fit into the
// candidate's program budget does not fit alone either. Otherwise the sum of
// the lists is too large, and no single list is at fault.
func exceedsOwnBudget(ctx context.Context, spec blocking.Spec, opts CompleteOptions) bool {
	alone := opts.Compile
	alone.ProgramBudget = matcher.NewProgramBudget(opts.MaxProgramBytes)
	_, err := blocking.Compile(contextSpec(ctx, spec, nil), nil, alone)
	return errors.Is(err, matcher.ErrProgramBudget)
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
