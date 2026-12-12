package web

import "context"

// KeyFunc is the search key as it is now; "" when none is set.
type KeyFunc func() (string, error)

// Auto searches with Brave while key gives a key and with the key-free
// backend otherwise. The key is read at each search, so a key the owner
// stores while the node runs is used from the next search (ADR-0125). A
// key that cannot be read (a locked store) counts as none: the key-free
// search still answers, and its errors name the remedy.
type Auto struct {
	key   KeyFunc
	brave *Brave
	free  Searcher
}

// NewAuto returns the search that picks Brave by key, free otherwise.
// opts are Brave's.
func NewAuto(key KeyFunc, free Searcher, opts ...SearchOption) *Auto {
	return &Auto{key: key, brave: NewBrave("", opts...), free: free}
}

// Search implements Searcher.
func (a *Auto) Search(ctx context.Context, q string, n int) ([]Hit, error) {
	if k, err := a.key(); err == nil && k != "" {
		return a.brave.search(ctx, k, q, n)
	}
	return a.free.Search(ctx, q, n)
}
