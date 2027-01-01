package listfetcher

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	"k8s.io/apimachinery/pkg/types"

	"github.com/robertherbaugh/kudurru/internal/blocking"
	"github.com/robertherbaugh/kudurru/internal/blocking/matcher"
	"github.com/robertherbaugh/kudurru/internal/blocking/parser"
)

// LastLists keeps, in memory, the lists of the last candidate that
// PrepareComplete finished. A list whose new version does not load keeps the
// version that applied, and a list that did not change is not compiled again.
// The zero value is ready to use, also by concurrent preparations.
type LastLists struct{ cut atomic.Pointer[lastCut] }

type lastCut struct {
	options string // the compile options of the lists
	lists   map[string]*loadedList
}

// loadedList is what one stored version of a BlockList loaded as.
type loadedList struct {
	uid types.UID
	// identity is the identity of the stored content (verifyComplete), marker
	// what makes list different from it: "", or how the content failed.
	identity, marker string
	list             *blocking.List
	// version is the identity of the content of list when list is a complete
	// version: the stored one, or a previous one that stays in use. It is ""
	// when list has only what did load.
	version string
	failure string
	// full says that the content did not fit. It can fit into a later
	// candidate, so unlike the other failures this one is tried again.
	full  bool
	bytes int64 // body bytes the content charged
}

// Limits of the work for expressions that do not fit. A compile stops where
// its list exceeds the space, so each failure costs at most that much. After
// wastedLimits times the space of the candidate, a list can use only
// smallProgramBytes. Without a limit, many lists that do not fit would use up
// the time of the preparation, and no candidate would be finished.
const (
	wastedLimits      = 8
	smallProgramBytes = 256 << 10
)

// listLoader loads the lists of one candidate.
type listLoader struct {
	opts    CompleteOptions
	options string
	left    int64
	last    map[string]*loadedList
	// done has the lists that the first pass loaded.
	done map[string]*loadedList
	// held has the lists of the last candidate whose space is reserved.
	held   map[string]*loadedList
	wasted int64
}

func newListLoader(opts CompleteOptions, options string, left int64) *listLoader {
	l := &listLoader{opts: opts, options: options, left: left, done: map[string]*loadedList{}, held: map[string]*loadedList{}}
	if opts.Last != nil {
		if cut := opts.Last.cut.Load(); cut != nil && cut.options == options {
			l.last = cut.lists
		}
	}
	return l
}

func (l *listLoader) commit(lists map[string]*loadedList) {
	if l.opts.Last != nil {
		l.opts.Last.cut.Store(&lastCut{options: l.options, lists: lists})
	}
}

// load returns what each list loads as. Usually all fit, and the order does
// not matter. When they do not, a second pass chooses:
//
//   - a list that applies now keeps its space, so that neither a new list nor a
//     change of another list takes it away;
//   - for the rest of the space, the oldest list is first. Without a previous
//     candidate, as after a restart, that decides alone, and the result is the
//     same on each node. The creation time is not under the control of a user.
func (l *listLoader) load(ctx context.Context, plans []*plannedList) (map[string]*loadedList, error) {
	budget, mark, left := l.opts.Compile.ProgramBudget, l.opts.Compile.ProgramBudget.Used(), l.left
	full := false
	for _, pl := range plans {
		got, err := l.one(ctx, pl)
		if err != nil {
			return nil, err
		}
		if got.full {
			full = true
			break
		}
		l.done[pl.name] = got
	}
	if !full {
		return l.done, nil
	}
	budget.Rewind(mark)
	l.left = left
	for _, pl := range plans {
		if last := l.previous(pl); last != nil && budget.Reserve(last.list.ProgramBytes()) == nil {
			l.held[pl.name] = last
		}
	}
	ordered := slices.Clone(plans)
	slices.SortFunc(ordered, func(a, b *plannedList) int {
		return cmp.Or(a.obj.CreationTimestamp.Compare(b.obj.CreationTimestamp.Time), strings.Compare(a.name, b.name))
	})
	out := make(map[string]*loadedList, len(plans))
	for _, pl := range ordered {
		got, err := l.one(ctx, pl)
		if err != nil {
			return nil, err
		}
		out[pl.name] = got
	}
	return out, nil
}

// previous returns what pl loaded as in the last candidate. A list that was
// deleted and created again, or that now has the other mode, has no previous
// version.
func (l *listLoader) previous(pl *plannedList) *loadedList {
	if last := l.last[pl.name]; last != nil && last.uid == pl.obj.UID && last.list.Mode() == pl.mode {
		return last
	}
	return nil
}

// one loads one list. The space of the result is reserved, and the space that
// load held for the list is not any more.
func (l *listLoader) one(ctx context.Context, pl *plannedList) (*loadedList, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	budget, last := l.opts.Compile.ProgramBudget, l.previous(pl)
	if held := l.held[pl.name]; held != nil {
		budget.Rewind(budget.Used() - held.list.ProgramBytes())
		delete(l.held, pl.name)
	}
	if done := l.done[pl.name]; done != nil && budget.Reserve(done.list.ProgramBytes()) == nil {
		if done.bytes > l.left {
			return nil, ErrIncomplete
		}
		l.left -= done.bytes
		return done, nil
	}

	var opened openedSources
	defer opened.close()
	before := l.left
	spec, identity, err := verifyComplete(ctx, pl, l.opts, &l.left, &opened)
	if err != nil {
		return nil, err
	}
	got := &loadedList{uid: pl.obj.UID, identity: identity, version: identity, bytes: before - l.left}
	if last != nil && last.identity == identity && !last.full && budget.Reserve(last.list.ProgramBytes()) == nil {
		return last, nil
	}

	compile := l.opts.Compile
	if l.wasted > wastedLimits*l.opts.MaxProgramBytes && (compile.ProgramBytes == 0 || compile.ProgramBytes > smallProgramBytes) {
		compile.ProgramBytes = smallProgramBytes
	}
	used := budget.Used()
	var readErr error
	got.list, err = blocking.Compile(contextSpec(ctx, spec, &readErr), nil, compile)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err == nil:
		return got, nil
	case readErr != nil:
		// A pinned body could not be read: that says nothing about the list.
		return nil, ErrIncomplete
	case errors.Is(err, matcher.ErrProgramBudget):
		l.wasted += min(l.opts.MaxProgramBytes-used, programLimit(compile))
		got.full, got.marker = true, "full"
		got.failure = fmt.Sprintf("the expressions of list %q do not fit: all lists together can use %d MiB, and other lists use %d MiB", pl.name, l.opts.MaxProgramBytes>>20, used>>20)
	case errors.Is(err, parser.ErrHTML) || errors.Is(err, parser.ErrBinary):
		got.marker = "failed"
		got.failure = failureText(pl, err)
	default:
		return nil, ErrIncomplete
	}

	if last != nil && last.version != "" {
		if got.list != nil {
			budget.Rewind(used) // the sources that did load
		}
		if budget.Reserve(last.list.ProgramBytes()) == nil {
			got.list, got.version = last.list, last.version
			got.marker += " previous " + last.version
			got.failure += blocking.PreviousInUse
			return got, nil
		}
		// Only the first pass, which holds no space, gets here, unless the
		// service catalog grew. The second pass, or a later candidate, tries
		// again.
		got.list, got.full = nil, true
		got.marker += " previous full"
	}
	got.version = ""
	if got.list == nil {
		// Nothing is left of the list. It stays in the candidate, empty, and
		// one with an RPZ source still requires its feed (D390).
		spec.Sources = []blocking.Source{emptySource()}
		if got.list, err = blocking.Compile(spec, nil, l.opts.Compile); err != nil {
			return nil, ErrIncomplete
		}
	}
	return got, nil
}

func programLimit(o blocking.CompileOptions) int64 {
	if o.ProgramBytes == 0 {
		return matcher.DefaultProgramBytes
	}
	return o.ProgramBytes
}
