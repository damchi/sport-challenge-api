package clock

import (
	"sync"
	"testing"
)

// TestZonesLoadOnce: a zone is loaded once, the same location then given to
// every caller; an invalid name fails every time and is never kept.
func TestZonesLoadOnce(t *testing.T) {
	zones := NewZones()
	first, err := zones.Load("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			if again, err := zones.Load("America/Toronto"); err != nil || again != first {
				t.Errorf("Load() = %p, %v, want the location loaded first (%p)", again, err, first)
			}
		})
	}
	group.Wait()
	if first.String() != "America/Toronto" || len(zones.loaded) != 1 {
		t.Fatalf("loaded %v, want America/Toronto once", zones.loaded)
	}
	for range 2 {
		if _, err := zones.Load("Mars/Olympus_Mons"); err == nil {
			t.Fatal("Load(invalid) = nil error")
		}
	}
	if len(zones.loaded) != 1 {
		t.Fatalf("loaded %v, want the invalid name not kept", zones.loaded)
	}
}
