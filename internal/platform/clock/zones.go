package clock

import (
	"sync"
	"time"
)

// Zones loads each time zone once: Go keeps none in memory but UTC and Local,
// so time.LoadLocation reads the zone database on every call. A name that
// fails to load is not kept, and fails again. Safe for concurrent use.
type Zones struct {
	mu     sync.Mutex
	loaded map[string]*time.Location
}

// NewZones returns an empty Zones.
func NewZones() *Zones {
	return &Zones{loaded: make(map[string]*time.Location)}
}

// Load returns the time zone of name, as time.LoadLocation does.
func (z *Zones) Load(name string) (*time.Location, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if location, ok := z.loaded[name]; ok {
		return location, nil
	}
	location, err := time.LoadLocation(name)
	if err != nil {
		return nil, err
	}
	z.loaded[name] = location
	return location, nil
}
