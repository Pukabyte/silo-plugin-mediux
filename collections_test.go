package main

import "testing"

func TestRESTMovieAssetsRetainCollectionSetArtwork(t *testing.T) {
	sets := []restSet{{ID: "1", Title: "Movie", Creator: restCreator{Username: "movie-maker"}}}
	assets := restAssets{
		Posters: []restAsset{
			{ID: "11111111-1111-4111-8111-111111111111", Set: restAssetSet{Kind: "movieSet", ID: "1"}, Creator: restCreator{Username: "movie-maker"}},
			{ID: "22222222-2222-4222-8222-222222222222", Set: restAssetSet{Kind: "collectionSet", ID: "2"}, Creator: restCreator{Username: "collection-maker"}},
		},
		Backdrops: []restAsset{{ID: "33333333-3333-4333-8333-333333333333", Set: restAssetSet{Kind: "collectionSet", ID: "2"}, Creator: restCreator{Username: "collection-maker"}}},
	}
	b, err := parseRESTBundle(sets, assets)
	if err != nil || len(b.Sets) != 2 {
		t.Fatalf("bundle=%#v err=%v", b, err)
	}
	collection := b.Sets[1]
	if collection.ID != "2" || collection.Creator != "collection-maker" || collection.GlobalRank != 0 || len(collection.Art) != 2 {
		t.Fatalf("collection set=%#v", collection)
	}
}
