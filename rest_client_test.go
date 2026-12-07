package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestRESTRequestIsBoundedRedactedAndNeverFollowsRedirects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			w.Header().Set("Location", "/secret")
			w.WriteHeader(http.StatusFound)
		case "/large":
			_, _ = w.Write([]byte(`{"data":"` + strings.Repeat("x", restResponseLimit) + `"}`))
		default:
			t.Fatalf("redirect followed to %s", r.URL.Path)
		}
	}))
	defer server.Close()
	p := newProvider()
	p.endpoint, p.client = server.URL, server.Client()
	var target any
	if err := p.restRequest(context.Background(), "/redirect", &target); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("redirect error=%v", err)
	}
	if err := p.restRequest(context.Background(), "/large", &target); err == nil {
		t.Fatal("accepted oversized response")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.restRequest(ctx, "/large", &target); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation=%v", err)
	}
}

func TestRESTRequestReadsPublicEnvelopeWithoutToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/movies/550/assets" {
			t.Fatalf("request = %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("Accept") != "application/json" || !strings.HasPrefix(r.Header.Get("User-Agent"), "Silo-Mediux/") {
			t.Fatalf("headers = %#v", r.Header)
		}
		_, _ = w.Write([]byte(`{"data":{"posters":[]}}`))
	}))
	defer server.Close()
	p := newProvider()
	p.endpoint, p.client = server.URL, server.Client()
	p.configure(map[string]any{"api_token": "must-not-send"})
	var assets restAssets
	if err := p.restRequest(context.Background(), "/movies/550/assets", &assets); err != nil || assets.Posters == nil {
		t.Fatalf("request = %#v, %v", assets, err)
	}
}

func TestRESTRequestRejectsInvalidEnvelopeAndPath(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":null,"error":{"code":"route.invalid"}}`))
	}))
	defer server.Close()
	p := newProvider()
	p.endpoint, p.client = server.URL, server.Client()
	var target restAssets
	if err := p.restRequest(context.Background(), "/movies/550/assets", &target); err == nil {
		t.Fatal("accepted API error envelope")
	}
	for _, requestPath := range []string{"movies/550", "https://evil.example/x", "/movies/550?x=1", "/movies/../assets"} {
		if err := p.restRequest(context.Background(), requestPath, &target); err == nil {
			t.Fatalf("accepted path %q", requestPath)
		}
	}
}

func TestParseRESTBundleGroupsOnlyKnownBaseAssets(t *testing.T) {
	sets := []restSet{{ID: "12", Title: "Main", Creator: restCreator{Username: "Creator"}}}
	assets := restAssets{
		Posters:   []restAsset{{ID: "11111111-1111-4111-8111-111111111111", Set: restAssetSet{ID: "12"}, Creator: restCreator{Username: "Creator"}, Language: "English", UpdatedAt: "2026-12-07T01:00:00Z"}},
		Backdrops: []restAsset{{ID: "22222222-2222-4222-8222-222222222222", Set: restAssetSet{ID: "12"}, Creator: restCreator{Username: "Creator"}, Language: "de"}},
		Logos:     []restAsset{{ID: "33333333-3333-4333-8333-333333333333", Set: restAssetSet{ID: "12"}}},
	}
	bundle, err := parseRESTBundle(sets, assets)
	if err != nil || len(bundle.Sets) != 1 || len(bundle.Sets[0].Art) != 3 {
		t.Fatalf("bundle=%#v err=%v", bundle, err)
	}
	if bundle.Sets[0].GlobalRank != 0 || bundle.Sets[0].Art[0].Language != "en" || bundle.Sets[0].Art[0].Modified.IsZero() {
		t.Fatalf("parsed art = %#v", bundle.Sets[0].Art[0])
	}
	unknown := assets
	unknown.Posters = append(unknown.Posters, restAsset{ID: "44444444-4444-4444-8444-444444444444", Set: restAssetSet{ID: "99"}})
	if parsed, err := parseRESTBundle(sets, unknown); err != nil || len(parsed.Sets[0].Art) != 3 {
		t.Fatalf("unknown set handling: %#v %v", parsed, err)
	}
}

func TestParseRESTBundleRejectsBadSet(t *testing.T) {
	if _, err := parseRESTBundle([]restSet{{ID: "0", Creator: restCreator{Username: "creator"}}}, restAssets{}); err == nil {
		t.Fatal("accepted zero set ID")
	}
}

func TestAppendRESTDetailsAddsSeasonsAndTitlecards(t *testing.T) {
	base := bundle{Sets: []set{{ID: "12", Creator: "creator"}}}
	poster := restDetailAsset{ID: "11111111-1111-4111-8111-111111111111", Extension: "jpg", Language: "en"}
	card := restDetailAsset{ID: "22222222-2222-4222-8222-222222222222", Extension: "png", Language: "English", UpdatedAt: "2026-12-07T01:00:00Z"}
	detail := restShowSetDetail{ID: "12", Creator: restCreator{Username: "creator"}}
	detail.Show.ID = "66732"
	detail.Show.Seasons = []struct {
		Number   int              `json:"seasonNumber"`
		Poster   *restDetailAsset `json:"poster"`
		Episodes []struct {
			Number    int              `json:"episodeNumber"`
			Titlecard *restDetailAsset `json:"titlecard"`
		} `json:"episodes"`
	}{{Number: 1, Poster: &poster, Episodes: []struct {
		Number    int              `json:"episodeNumber"`
		Titlecard *restDetailAsset `json:"titlecard"`
	}{{Number: 2, Titlecard: &card}}}}
	if err := appendRESTDetails(&base, "series", "66732", []string{"12"}, []any{detail}); err != nil {
		t.Fatal(err)
	}
	if len(base.Sets[0].Art) != 2 || base.Sets[0].Art[0].Kind != "season" || base.Sets[0].Art[1].Kind != "still" || base.Sets[0].Art[1].Extension != "png" {
		t.Fatalf("art=%#v", base.Sets[0].Art)
	}
}

func TestRESTDetailsRejectForeignSetAndSetBudget(t *testing.T) {
	base := bundle{Sets: []set{{ID: "12", Creator: "creator"}}}
	detail := restMovieSetDetail{ID: "13", Creator: restCreator{Username: "creator"}}
	detail.Movie.ID = "7"
	if err := appendRESTDetails(&base, "movie", "7", []string{"12"}, []any{detail}); err == nil {
		t.Fatal("accepted foreign set detail")
	}
	sets := make([]restSet, restSetLimit+1)
	for i := range sets {
		sets[i] = restSet{ID: json.Number(strconv.Itoa(i + 1)), Creator: restCreator{Username: "creator"}}
	}
	p := newProvider()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/sets") {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": sets})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": restAssets{}})
	}))
	defer server.Close()
	p.endpoint, p.client = server.URL, server.Client()
	if _, err := p.fetchREST(context.Background(), "movie", "7"); err == nil {
		t.Fatal("accepted excessive set count")
	}
}

func TestRESTTVDBAcceptsOnlySameOriginCanonicalRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/shows/tvdb/305288" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		w.Header().Set("Location", "http://"+r.Host+"/shows/66732")
		w.WriteHeader(http.StatusFound)
	}))
	defer server.Close()
	p := newProvider()
	p.endpoint, p.client = server.URL, server.Client()
	got, err := p.restTVDB(context.Background(), "/shows/tvdb/305288", "shows")
	if err != nil || got != "66732" {
		t.Fatalf("got=%q err=%v", got, err)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://evil.example/shows/66732")
		w.WriteHeader(http.StatusFound)
	}))
	defer bad.Close()
	p.endpoint, p.client = bad.URL, bad.Client()
	if _, err := p.restTVDB(context.Background(), "/shows/tvdb/305288", "shows"); err == nil {
		t.Fatal("accepted cross-origin redirect")
	}
}
