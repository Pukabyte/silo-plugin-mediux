package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

func TestDirectoryRefreshIsSharedAndWaitersCanCancel(t *testing.T) {
	var cache publicDirectoryCache[string]
	var reads atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	read := func() ([]string, error) { reads.Add(1); close(started); <-release; return []string{"creator"}, nil }
	result := make(chan error, 12)
	go func() { _, err := cache.load(context.Background(), "https://api.example", read); result <- err }()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cache.load(ctx, "https://api.example", read); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter cancellation=%v", err)
	}
	var group sync.WaitGroup
	for i := 0; i < 10; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			rows, err := cache.load(context.Background(), "https://api.example", read)
			if err == nil && (len(rows) != 1 || rows[0] != "creator") {
				err = errors.New("directory data missing")
			}
			result <- err
		}()
	}
	close(release)
	group.Wait()
	for i := 0; i < 11; i++ {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	if reads.Load() != 1 {
		t.Fatalf("duplicate directory reads=%d", reads.Load())
	}
	if _, err := cache.load(context.Background(), "https://other.example", func() ([]string, error) { reads.Add(1); return []string{"other"}, nil }); err != nil {
		t.Fatal(err)
	}
	if reads.Load() != 2 {
		t.Fatal("directory cache crossed endpoint")
	}
}

func TestDirectoryRefreshDoesNotCacheFailure(t *testing.T) {
	var cache publicDirectoryCache[string]
	failed := errors.New("incomplete directory")
	if _, err := cache.load(context.Background(), "endpoint", func() ([]string, error) { return nil, failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	rows, err := cache.load(context.Background(), "endpoint", func() ([]string, error) { return []string{"ok"}, nil })
	if err != nil || len(rows) != 1 {
		t.Fatalf("failed refill was cached: %v %v", rows, err)
	}
}
