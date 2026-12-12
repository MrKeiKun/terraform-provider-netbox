package providerstate

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Writes of one resource type wait for each other. Writes of another type do not wait for them.
func TestLockWrites(t *testing.T) {
	s := &State{}
	var active, most atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer s.LockWrites("netbox_cable")()
			most.Store(max(most.Load(), active.Add(1)))
			time.Sleep(time.Millisecond)
			active.Add(-1)
		}()
	}
	wg.Wait()
	if most.Load() != 1 {
		t.Errorf("%d cables were written at the same moment, want 1", most.Load())
	}

	defer s.LockWrites("netbox_cable")()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.LockWrites("netbox_site")()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("a site waited for a cable")
	}
}
