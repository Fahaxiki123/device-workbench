package mapping

import (
	"sort"
	"sync"
)

const maxProfiles = 64

// Registry retains active mappings only. Historic readings must carry their
// originating profile revision; this object is deliberately not a database.
type Registry struct {
	mu     sync.RWMutex
	active map[string]Profile
}

func NewRegistry() *Registry { return &Registry{active: make(map[string]Profile)} }

// NewRegistryFromActive accepts a complete, already committed store snapshot.
// It is for startup restoration, not an update shortcut.
func NewRegistryFromActive(profiles []Profile) (*Registry, error) {
	r := NewRegistry()
	if len(profiles) > maxProfiles {
		return nil, ErrStorageLimit
	}
	for _, p := range profiles {
		if err := p.Check(); err != nil {
			return nil, err
		}
		if _, exists := r.active[p.ID]; exists {
			return nil, ErrProfile
		}
		r.active[p.ID] = p.Clone()
	}
	return r, nil
}

// CheckUpdate shares the registry's stable-field transition rules with the
// persistent store. The caller must still compare against its committed row.
func CheckUpdate(old, next Profile) error {
	if old.ID != next.ID || old.Check() != nil || next.Check() != nil || !compatible(old, next) {
		return ErrProfile
	}
	if old.Revision == ^uint64(0) || next.Revision != old.Revision+1 {
		return ErrConflict
	}
	return nil
}
func (r *Registry) Get(id string) (Profile, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.active[id]
	return p.Clone(), ok
}
func (r *Registry) List() []Profile {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Profile, 0, len(r.active))
	for _, p := range r.active {
		out = append(out, p.Clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Put uses compare-and-swap. An existing field's ID and wire meaning are
// immutable; labels/ordering can change. Add a new ID for changed semantics.
func (r *Registry) Put(p Profile, expected uint64) error {
	p = p.Clone()
	if err := p.Check(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	old, ok := r.active[p.ID]
	if old.Revision != expected || expected == ^uint64(0) || p.Revision != expected+1 {
		return ErrConflict
	}
	if !ok && len(r.active) >= maxProfiles {
		return ErrStorageLimit
	}
	if ok {
		if err := CheckUpdate(old, p); err != nil {
			return err
		}
	}
	r.active[p.ID] = p
	return nil
}

func compatible(old, next Profile) bool {
	if old.Command != next.Command || old.Words != next.Words {
		return false
	}
	previous := make(map[string]Field, len(old.Fields))
	for _, f := range old.Fields {
		previous[f.ID] = f
	}
	hits := 0
	for _, f := range next.Fields {
		if prev, ok := previous[f.ID]; ok {
			if prev.Word != f.Word || prev.Kind != f.Kind || prev.Unit != f.Unit || prev.Offset != f.Offset || scale(prev) != scale(f) {
				return false
			}
			hits++
		}
	}
	// No removal in the trial: otherwise an old ID could later be reintroduced with a new meaning.
	return hits == len(previous)
}

func scale(f Field) float64 {
	if f.Scale == nil {
		return 1
	}
	return *f.Scale
}
