package main

import (
	"context"
	"fmt"
	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestApplyOnlyAcceptsMediuxImageDeliveryURLs(t *testing.T) {
	id := "295df690-c7c9-42f5-8496-0d2088c521f1"
	for _, source := range []string{
		"https://img.mediux.io/assets/jpg/" + id + ".jpg",
		"https://img.mediux.io/assets/original/" + id + ".png",
	} {
		if !fixedMediuxHTTPS(source, id) {
			t.Errorf("rejected new image URL %s", source)
		}
	}
	for _, source := range []string{
		"https://images.mediux.io/assets/" + id + "?v=1",
		"https://api.mediux.io/assets/" + id,
		"https://img.mediux.io.evil.example/assets/jpg/" + id + ".jpg",
		"https://user@img.mediux.io/assets/jpg/" + id + ".jpg",
		"http://img.mediux.io/assets/jpg/" + id + ".jpg",
		"https://img.mediux.io/assets/jpg/" + id + ".jpg?token=secret",
		"https://img.mediux.io/assets/jpg/" + id + ".jpg?",
		"https://img.mediux.io/assets/jpg/" + id + ".jpg#fragment",
		"https://img.mediux.io/assets/original/" + id + ".svg",
		"https://img.mediux.io/assets/original/" + id + ".png/../other",
		"https://img.mediux.io/assets/jpg/" + id + "%2ejpg",
	} {
		if fixedMediuxHTTPS(source, id) {
			t.Errorf("accepted unsafe or obsolete URL %s", source)
		}
	}
}

func TestOriginalAndLegacyImagesUseNewDeliveryHost(t *testing.T) {
	id := "295df690-c7c9-42f5-8496-0d2088c521f1"
	path := canonical(artwork{ID: id, Extension: "png", Kind: "logo"}, "optimized")
	if got := resolve(path, ""); got != "https://img.mediux.io/assets/original/"+id+".png" {
		t.Fatalf("original URL = %s", got)
	}
	if got := resolve("mediux://"+id+"?v=20261009120000&quality=jpg", ""); got != "https://img.mediux.io/assets/jpg/"+id+".jpg" {
		t.Fatalf("legacy optimized URL = %s", got)
	}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/assets/"+id || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected legacy metadata request %s", r.URL.Path)
		}
		_, _ = fmt.Fprintf(w, `{"data":{"id":%q,"extension":"png"}}`, id)
	}))
	defer upstream.Close()
	p := newProvider()
	p.endpoint = upstream.URL
	s := &server{p: p}
	for i := 0; i < 2; i++ {
		got, err := s.ResolveImageURL(context.Background(), &pluginv1.ResolveImageURLRequest{Path: "mediux://" + id + "?v=1&quality=original"})
		if err != nil || got.GetUrl() != "https://img.mediux.io/assets/original/"+id+".png" {
			t.Fatalf("legacy original URL = %v, %v", got, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("legacy extension was not cached: %d requests", calls.Load())
	}
}

func TestLegacyImageRejectsWrongAssetIdentity(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"id":"wrong","extension":"png"}}`))
	}))
	defer upstream.Close()
	p := newProvider()
	p.endpoint = upstream.URL
	s := &server{p: p}
	_, err := s.resolveImage(context.Background(), "mediux://295df690-c7c9-42f5-8496-0d2088c521f1?quality=original", "")
	if err == nil {
		t.Fatal("accepted different asset identity")
	}
}
