package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

func TestResolveImageURLsDeduplicatesLegacyOriginalsAndBoundsConcurrency(t *testing.T) {
	ids := []string{
		"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222",
		"33333333-3333-4333-8333-333333333333", "44444444-4444-4444-8444-444444444444",
		"55555555-5555-4555-8555-555555555555", "66666666-6666-4666-8666-666666666666",
	}
	var calls, active, peak atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		now := active.Add(1)
		for {
			old := peak.Load()
			if now <= old || peak.CompareAndSwap(old, now) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		active.Add(-1)
		_, _ = fmt.Fprintf(w, `{"data":{"id":%q,"extension":"png"}}`, r.URL.Path[len("/assets/"):])
	}))
	defer upstream.Close()
	p := newProvider()
	p.endpoint, p.client = upstream.URL, upstream.Client()
	s := &server{p: p}
	paths := make([]string, 0, len(ids)*2)
	for _, id := range ids {
		paths = append(paths, "mediux://"+id+"?quality=original&v=1", "mediux://"+id+"?v=2&quality=original")
	}
	response, err := s.ResolveImageURLs(context.Background(), &pluginv1.ResolveImageURLsRequest{Paths: paths})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != int32(len(ids)) || peak.Load() > 4 {
		t.Fatalf("calls=%d peak=%d", calls.Load(), peak.Load())
	}
	for _, path := range paths {
		if response.GetUrls()[path] == "" {
			t.Fatalf("missing %s", path)
		}
	}
}

func TestResolveImageURLsCancellationAndInputLimit(t *testing.T) {
	id := "11111111-1111-4111-8111-111111111111"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer upstream.Close()
	p := newProvider()
	p.endpoint, p.client = upstream.URL, upstream.Client()
	s := &server{p: p}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.ResolveImageURLs(ctx, &pluginv1.ResolveImageURLsRequest{Paths: []string{"mediux://" + id + "?quality=original"}}); err == nil {
		t.Fatal("cancellation accepted")
	}
	paths := make([]string, 257)
	for i := range paths {
		paths[i] = "mediux://" + id + "?quality=jpg&v=" + fmt.Sprint(i)
	}
	if _, err := s.ResolveImageURLs(context.Background(), &pluginv1.ResolveImageURLsRequest{Paths: paths}); err == nil {
		t.Fatal("input budget accepted")
	}
}
