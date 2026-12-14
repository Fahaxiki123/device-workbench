package lab

import (
	"context"
	"errors"
	"time"

	"github.com/Fahaxiki123/device-workbench/mapping"
)

// saveActiveProfile is the internal operator action. It is not exposed to
// HTTP until an authenticated operator path is in place.
func (b *Bench) saveActiveProfile(ctx context.Context, next mapping.Profile, expect uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-b.closing:
		return errors.New("closed bench")
	default:
	}
	if b.pg == nil || b.storageErr != nil {
		return errors.New("healthy PostgreSQL lab required")
	}
	old, ok := b.profiles.Get(next.ID)
	if !ok || old.Revision != expect {
		return mapping.ErrConflict
	}
	if err := mapping.CheckUpdate(old, next); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := b.pg.SaveProfile(ctx, next, expect); err != nil {
		// A transport error near commit can leave the outcome unknown.
		// Stop accepting telemetry until reopening reconciles active state.
		if !errors.Is(err, mapping.ErrConflict) && !errors.Is(err, mapping.ErrProfile) {
			b.storageErr = err
		}
		return err
	}
	if err := b.profiles.Put(next, expect); err != nil {
		b.storageErr = err
		return err
	}
	return nil
}
