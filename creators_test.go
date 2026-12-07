package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"google.golang.org/protobuf/types/known/structpb"
)

func resetCreatorDirectory() {
	creatorDirectory.Lock()
	defer creatorDirectory.Unlock()
	creatorDirectory.endpoint = ""
	creatorDirectory.rows = nil
	creatorDirectory.until = time.Time{}
}

func TestCreatorRESTDirectorySearchAndCache(t *testing.T) {
	resetCreatorDirectory()
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "" {
			t.Fatal("public request sent token")
		}
		switch r.URL.Path {
		case "/users":
			_, _ = w.Write([]byte(`{"data":[{"path":"/users/chunks/aa"}]}`))
		case "/users/chunks/aa":
			_, _ = w.Write([]byte(`{"data":[{"id":"aa000000-0000-4000-8000-000000000000","username":"WillTong93"},{"id":"aa000000-0000-4000-8000-000000000001","username":"willtong93"},{"id":"aa000000-0000-4000-8000-000000000002","username":"Willow"}]}`))
		default:
			t.Fatalf("unexpected %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	p := newProvider()
	p.endpoint, p.client = upstream.URL, upstream.Client()
	first, err := p.creators(context.Background(), "will")
	if err != nil || len(first.Items) != 2 || first.Items[0].Value != "WillTong93" {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	second, err := p.creators(context.Background(), "will")
	if err != nil || len(second.Items) != 2 || calls != 2 {
		t.Fatalf("second=%+v calls=%d err=%v", second, calls, err)
	}
}

func TestCreatorRESTRejectsInvalidDirectory(t *testing.T) {
	resetCreatorDirectory()
	for _, manifest := range []string{`{"data":[{"path":"https://evil.example/users"}]}`, `{"data":[]}`} {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(manifest)) }))
		p := newProvider()
		p.endpoint, p.client = upstream.URL, upstream.Client()
		if _, err := p.creators(context.Background(), "will"); err == nil {
			t.Fatal("accepted invalid directory")
		}
		upstream.Close()
	}
}

func TestCreatorRouteAccessValidation(t *testing.T) {
	for _, tc := range []struct {
		role, q string
		status  int
	}{{"user", "will", 403}, {"admin", "w", 400}, {"admin", strings.Repeat("x", 81), 400}} {
		q, _ := structpb.NewStruct(map[string]any{"q": tc.q})
		r, err := (&server{p: newProvider()}).Handle(context.Background(), &pluginv1.HandleHTTPRequest{Method: "GET", Path: "/creators", Query: q, Headers: map[string]string{"X-Silo-User-Role": tc.role}})
		if err != nil || int(r.StatusCode) != tc.status {
			t.Fatalf("%+v: %v %v", tc, r, err)
		}
	}
}

func TestCreatorDirectoryMissingBucketKeepsUsableResults(t *testing.T) {
	resetCreatorDirectory()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users":
			_, _ = w.Write([]byte(`{"data":[{"path":"/users/chunks/aa"},{"path":"/users/chunks/5e"}]}`))
		case "/users/chunks/aa":
			_, _ = w.Write([]byte(`{"data":[{"username":"willtong93"}]}`))
		case "/users/chunks/5e":
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"data":null,"error":{"code":"resource.notFound"}}`))
		}
	}))
	defer upstream.Close()
	p := newProvider()
	p.endpoint = upstream.URL
	result, err := p.creators(context.Background(), "will")
	if err != nil || !result.Partial || len(result.Items) != 1 {
		t.Fatalf("missing bucket response=%+v error=%v", result, err)
	}
	creatorDirectory.Lock()
	until := creatorDirectory.until
	creatorDirectory.Unlock()
	if time.Until(until) > time.Minute+time.Second {
		t.Fatal("partial directory cached too long")
	}
}
