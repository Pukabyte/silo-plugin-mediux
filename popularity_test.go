package main

import (
	"strings"
	"testing"
)

func TestRESTSetsRemainUnrankedAndSelectionIsDeterministic(t *testing.T) {
	b, err := parseRESTBundle([]restSet{
		{ID: "2", Creator: restCreator{Username: "maker"}},
		{ID: "1", Creator: restCreator{Username: "maker"}},
	}, restAssets{Posters: []restAsset{
		{ID: "11111111-1111-4111-8111-111111111111", Set: restAssetSet{ID: "2"}, Creator: restCreator{Username: "maker"}},
		{ID: "22222222-2222-4222-8222-222222222222", Set: restAssetSet{ID: "1"}, Creator: restCreator{Username: "maker"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, set := range b.Sets {
		if set.GlobalRank != 0 {
			t.Fatalf("rank=%v", set.GlobalRank)
		}
	}
	got := newProvider().selectArt(b, settings{}, "poster", 0, 0, true)
	if ids := []string{got[0].ID, got[1].ID}; strings.Join(ids, ",") != "11111111-1111-4111-8111-111111111111,22222222-2222-4222-8222-222222222222" {
		t.Fatalf("order=%v", ids)
	}
}

func TestCreatorPriorityPrecedesRESTSetIDTieBreak(t *testing.T) {
	p := newProvider()
	p.configure(map[string]any{"priority_creators": "preferred"})
	b := bundle{Sets: []set{
		{ID: "1", Creator: "other", Art: []artwork{{ID: "11111111-1111-4111-8111-111111111111", Kind: "poster", SetID: "1"}}},
		{ID: "9", Creator: "preferred", Art: []artwork{{ID: "22222222-2222-4222-8222-222222222222", Kind: "poster", SetID: "9"}}},
	}}
	got := p.selectArt(b, p.snapshot(), "poster", 0, 0, false)
	if len(got) != 1 || got[0].SetID != "9" {
		t.Fatalf("selected=%#v", got)
	}
}
