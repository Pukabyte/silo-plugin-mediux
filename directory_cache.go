package main

import (
	"context"
	"sync"
	"time"
)

type directoryFlight[T any] struct {
	done chan struct{}
	rows []T
	err  error
}

// Public directories have no user-specific state. Coalesce cold refreshes by
// API endpoint so overlapping searches share one bounded download.
type publicDirectoryCache[T any] struct {
	sync.Mutex
	endpoint string
	until    time.Time
	rows     []T
	flights  map[string]*directoryFlight[T]
}

func (c *publicDirectoryCache[T]) load(ctx context.Context, endpoint string, read func() ([]T, error)) ([]T, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.Lock()
	if c.endpoint == endpoint && time.Now().Before(c.until) {
		rows := append([]T(nil), c.rows...)
		c.Unlock()
		return rows, nil
	}
	if f := c.flights[endpoint]; f != nil {
		c.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-f.done:
			return append([]T(nil), f.rows...), f.err
		}
	}
	if c.flights == nil {
		c.flights = map[string]*directoryFlight[T]{}
	}
	f := &directoryFlight[T]{done: make(chan struct{})}
	c.flights[endpoint] = f
	c.Unlock()
	rows, err := read()
	c.Lock()
	f.rows, f.err = rows, err
	if err == nil {
		c.endpoint, c.rows, c.until = endpoint, append([]T(nil), rows...), time.Now().Add(time.Hour)
	}
	delete(c.flights, endpoint)
	close(f.done)
	c.Unlock()
	return append([]T(nil), rows...), err
}
