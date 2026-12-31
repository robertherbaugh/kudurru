package devicegate

import (
	"container/list"
	"sync"
)

// table is a map with a limited number of entries; the one that was not used for the
// longest time makes room for a new one.
type table[K comparable, V any] struct {
	mu    sync.Mutex
	limit int
	byKey map[K]*list.Element
	order list.List // *entry[K, V], the last used in front
}

type entry[K comparable, V any] struct {
	key   K
	value V
}

func newTable[K comparable, V any](limit int) *table[K, V] {
	return &table[K, V]{limit: limit, byKey: map[K]*list.Element{}}
}

// update calls change with the value of k while the table is locked. isNew is true
// for a zero value that was just added.
func (t *table[K, V]) update(k K, change func(v *V, isNew bool)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if el, ok := t.byKey[k]; ok {
		t.order.MoveToFront(el)
		change(&el.Value.(*entry[K, V]).value, false)
		return
	}
	e := &entry[K, V]{key: k}
	if len(t.byKey) >= t.limit {
		// Reuse the element and its entry: a table that is full stays without garbage.
		el := t.order.Back()
		e = el.Value.(*entry[K, V])
		delete(t.byKey, e.key)
		*e = entry[K, V]{key: k}
		t.order.MoveToFront(el)
		t.byKey[k] = el
	} else {
		t.byKey[k] = t.order.PushFront(e)
	}
	change(&e.value, true)
}

func (t *table[K, V]) len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.byKey)
}
