package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const restPosterID = "11111111-1111-4111-8111-111111111111"
const restMoviePosterID = "22222222-2222-4222-8222-222222222222"

func resetCollectionDirectory() {
	collectionDirectory.Lock()
	defer collectionDirectory.Unlock()
	collectionDirectory.endpoint = ""
	collectionDirectory.rows = nil
	collectionDirectory.until = time.Time{}
}

func TestCollectionRESTFiltersAndSelectedSet(t *testing.T) {
	resetCollectionDirectory()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Fatal("public request sent token")
		}
		switch r.URL.Path {
		case "/collections/10":
			_, _ = w.Write([]byte(`{"data":{"id":10,"title":"Collection"}}`))
		case "/collections/10/sets":
			_, _ = w.Write([]byte(`{"data":[{"id":7,"title":"Good","creator":{"username":"Wanted"}},{"id":8,"title":"Excluded","creator":{"username":"Bad"}}]}`))
		case "/collections/10/assets":
			_, _ = w.Write([]byte(`{"data":{"posters":[{"id":"` + restPosterID + `","extension":"png","width":2000,"height":3000,"set":{"kind":"collectionSet","id":7},"creator":{"username":"Wanted"}},{"id":"` + restMoviePosterID + `","extension":"jpg","set":{"kind":"collectionSet","id":8},"creator":{"username":"Bad"}},{"id":"33333333-3333-4333-8333-333333333333","extension":"jpg","set":{"kind":"movieSet","id":7},"creator":{"username":"Wanted"}}],"backdrops":[]}}`))
		case "/collection-set/7":
			_, _ = w.Write([]byte(`{"data":{"id":7,"collection":{"id":10}}}`))
		default:
			t.Fatalf("unexpected %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	p := newProvider()
	p.endpoint, p.client = upstream.URL, upstream.Client()
	p.configure(map[string]any{"excluded_creators": "bad", "quality": "original"})
	all, err := p.collectionTMDBCovers(context.Background(), "10")
	if err != nil || len(all.Items) != 1 || all.Items[0].ID != restPosterID || all.Items[0].SetID != "7" || all.Items[0].URL != "https://img.mediux.io/assets/original/"+restPosterID+".png" || all.Items[0].Width != 2000 || all.Items[0].Height != 3000 {
		t.Fatalf("covers=%+v err=%v", all, err)
	}
	one, err := p.collectionSetCovers(context.Background(), "7")
	if err != nil || len(one.Items) != 1 || one.Items[0].SetID != "7" {
		t.Fatalf("selected=%+v err=%v", one, err)
	}
}

func TestCollectionRESTDirectoryIncompleteFails(t *testing.T) {
	resetCollectionDirectory()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/collections":
			_, _ = w.Write([]byte(`{"data":[{"path":"/collections/chunks/0"},{"path":"/collections/chunks/1"}]}`))
		case "/collections/chunks/0":
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			http.Error(w, "no", 500)
		}
	}))
	defer upstream.Close()
	p := newProvider()
	p.endpoint, p.client = upstream.URL, upstream.Client()
	if _, err := p.collectionCovers(context.Background(), "star"); err == nil {
		t.Fatal("accepted incomplete directory")
	}
}

func TestCollectionRESTPrioritizesConfiguredCreators(t *testing.T) {
	sets := []restSet{{ID: "7", Title: "First", Creator: restCreator{Username: "first"}}, {ID: "8", Title: "Second", Creator: restCreator{Username: "second"}}}
	assets := restAssets{Posters: []restAsset{
		{ID: restPosterID, Set: restAssetSet{Kind: "collectionSet", ID: "7"}, Creator: restCreator{Username: "first"}},
		{ID: restMoviePosterID, Set: restAssetSet{Kind: "collectionSet", ID: "8"}, Creator: restCreator{Username: "second"}},
	}}
	result := collectionRESTResults(sets, assets, "10", "Collection", settings{Priority: "second,first"})
	if len(result.Items) != 2 || result.Items[0].Creator != "second" || result.Items[1].Creator != "first" {
		t.Fatalf("priority order = %+v", result.Items)
	}
}

func TestCollectionRESTMovieUsesCollection(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/movies/55":
			_, _ = w.Write([]byte(`{"data":{"collection":{"id":10}}}`))
		case "/collections/10":
			_, _ = w.Write([]byte(`{"data":{"id":10,"title":"C"}}`))
		case "/collections/10/sets":
			_, _ = w.Write([]byte(`{"data":[{"id":7,"title":"S","creator":{"username":"C"}}]}`))
		case "/collections/10/assets":
			_, _ = w.Write([]byte(`{"data":{"posters":[{"id":"` + restPosterID + `","set":{"kind":"collectionSet","id":7},"creator":{"username":"C"}}],"backdrops":[]}}`))
		default:
			t.Fatalf("unexpected %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	p := newProvider()
	p.endpoint, p.client = upstream.URL, upstream.Client()
	r, err := p.collectionMovieCovers(context.Background(), "55")
	if err != nil || len(r.Items) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestCollectionCoverResultJSONNoToken(t *testing.T) {
	raw, _ := json.Marshal(collectionCoverResults{Items: []collectionCover{}})
	if string(raw) != "{\"items\":[],\"has_more\":false}" {
		t.Fatal(string(raw))
	}
}

func TestSelectedCollectionSetFiltersBeforeResultLimit(t *testing.T) {
	for _, count := range []int{2, 65} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			assets := restAssets{Posters: []restAsset{}}
			for i := 0; i < 65+count; i++ {
				setID := "1"
				if i >= 65 {
					setID = "99"
				}
				assets.Posters = append(assets.Posters, restAsset{ID: fmt.Sprintf("%08x-1111-4111-8111-%012x", i+1, i+1), Extension: "png", Set: restAssetSet{Kind: "collectionSet", ID: json.Number(setID)}, Creator: restCreator{Username: "creator"}})
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/collection-set/99":
					_, _ = w.Write([]byte(`{"data":{"id":99,"collection":{"id":10}}}`))
				case "/collections/10":
					_, _ = w.Write([]byte(`{"data":{"id":10,"title":"Collection"}}`))
				case "/collections/10/sets":
					_, _ = w.Write([]byte(`{"data":[{"id":1,"creator":{"username":"creator"}},{"id":99,"creator":{"username":"creator"}}]}`))
				case "/collections/10/assets":
					_ = json.NewEncoder(w).Encode(map[string]any{"data": assets})
				default:
					w.WriteHeader(404)
				}
			}))
			defer upstream.Close()
			p := newProvider()
			p.endpoint = upstream.URL
			got, err := p.collectionSetCovers(context.Background(), "99")
			if err != nil || len(got.Items) != min(count, 60) || got.HasMore != (count > 60) {
				t.Fatalf("selection=%+v error=%v", got, err)
			}
			for _, item := range got.Items {
				if item.SetID != "99" {
					t.Fatal("other set leaked into selection")
				}
			}
		})
	}
}
