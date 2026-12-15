package instance

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/dana-team/studio/internal/adapters/store/sqlite"
)

func store(t *testing.T) *sqlite.Store {
	st, err := sqlite.Open(sqlite.Options{Path: filepath.Join(t.TempDir(), "s.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// An instance that started after a clean shutdown runs rounds at once; one
// that took over from a live (or crashed) instance waits for it to stop.
func TestClaim_Grace(t *testing.T) {
	st := store(t)
	ctx := context.Background()
	a, err := Claim(ctx, st)
	if err != nil || a.Grace() != 0 {
		t.Fatalf("first: %v grace %v", err, a.Grace())
	}
	b, _ := Claim(ctx, st)
	if b.Grace() != TakeoverGrace {
		t.Fatalf("takeover grace %v", b.Grace())
	}
	if err := b.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if c, _ := Claim(ctx, st); c.Grace() != 0 {
		t.Fatalf("after release grace %v", c.Grace())
	}
}

// The older instance notices a newer one and stops.
func TestWatch_LostCallsOnLost(t *testing.T) {
	st := store(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, _ := Claim(ctx, st)
	lost := make(chan struct{})
	go a.Watch(ctx, 10*time.Millisecond, func() { close(lost) })
	if _, err := Claim(ctx, st); err != nil {
		t.Fatal(err)
	}
	select {
	case <-lost:
	case <-time.After(2 * time.Second):
		t.Fatal("older instance kept running")
	}
}
