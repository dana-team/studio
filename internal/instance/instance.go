// Package instance keeps one studio process in charge of the Store. Studio
// runs one replica (spec D12), but a Knative upgrade starts the new revision
// before the old one stops: the newest process claims the Store, the older
// one notices and goes on standby (it serves nothing until Knative stops
// it), and the newer one holds back rounds until the older one has had time
// to stop its own.
package instance

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"
)

// TakeoverGrace is how long a process that took the Store from a live (or
// crashed) one waits before running rounds: the older one notices within
// its watch interval and has 30 s to stop.
const TakeoverGrace = 40 * time.Second

// Store is the part of ports.Store this package uses.
type Store interface {
	ClaimInstance(ctx context.Context, holder string) (string, error)
	ReleaseInstance(ctx context.Context, holder string) error
	InstanceHolder(ctx context.Context) (string, error)
}

// Instance is this process's claim on the Store.
type Instance struct {
	store    Store
	id       string
	previous string
}

// Claim makes this process the Store's owner.
func Claim(ctx context.Context, st Store) (*Instance, error) {
	b := make([]byte, 8)
	rand.Read(b)
	in := &Instance{store: st, id: hex.EncodeToString(b)}
	prev, err := st.ClaimInstance(ctx, in.id)
	in.previous = prev
	return in, err
}

// Grace is how long to hold back rounds: zero after a clean shutdown.
func (in *Instance) Grace() time.Duration {
	if in.previous == "" {
		return 0
	}
	return TakeoverGrace
}

// Watch calls onLost once another process has claimed the Store, then
// returns; it also returns when ctx ends.
func (in *Instance) Watch(ctx context.Context, interval time.Duration, onLost func()) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if h, err := in.store.InstanceHolder(ctx); err == nil && h != in.id {
			onLost()
			return
		}
	}
}

// Release frees the Store on a clean shutdown, unless another process has
// claimed it since.
func (in *Instance) Release(ctx context.Context) error { return in.store.ReleaseInstance(ctx, in.id) }
