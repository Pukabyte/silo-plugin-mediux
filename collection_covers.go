package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

var collectionCoverSetID = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

type collectionCover struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	URL          string `json:"url"`
	SetID        string `json:"set_id"`
	SetTitle     string `json:"set_title"`
	CollectionID string `json:"collection_id"`
	Creator      string `json:"creator"`
	Title        string `json:"title"`
	SourceURL    string `json:"source_url"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
}

type collectionCoverResults struct {
	Items   []collectionCover `json:"items"`
	HasMore bool              `json:"has_more"`
}

type restCollection struct {
	ID      json.Number `json:"id"`
	Title   string      `json:"title"`
	HasSets bool        `json:"hasSets"`
}

type restCollectionManifest struct {
	Path string `json:"path"`
}

type restCollectionSetDetail struct {
	ID         json.Number `json:"id"`
	Collection struct {
		ID json.Number `json:"id"`
	} `json:"collection"`
}

type restMovieDetail struct {
	Collection *struct {
		ID json.Number `json:"id"`
	} `json:"collection"`
}

var collectionDirectory publicDirectoryCache[restCollection]

// collectionRESTResults accepts only collection-owned asset groups. The public
// API's collection assets do not include movie artwork, unlike the retired
// GraphQL relation, so no member artwork is eligible here.
func collectionRESTResults(sets []restSet, assets restAssets, collectionID, title string, cfg settings) collectionCoverResults {
	type candidate struct {
		cover    collectionCover
		priority int
	}
	candidates := []candidate{}
	setByID := map[string]restSet{}
	for _, row := range sets {
		if id, ok := restID(row.ID); ok {
			setByID[id] = row
		}
	}
	priority, excluded := splitSet(cfg.Priority), splitSet(cfg.Excluded)
	for _, group := range []struct {
		kind  string
		items []restAsset
	}{{"poster", assets.Posters}, {"backdrop", assets.Backdrops}} {
		for _, asset := range group.items {
			if asset.Set.Kind != "collectionSet" {
				continue
			}
			setID, ok := restID(asset.Set.ID)
			if !ok || !assetID.MatchString(asset.ID) {
				continue
			}
			row, ok := setByID[setID]
			if !ok {
				continue
			}
			creator := strings.TrimSpace(asset.Creator.Username)
			if creator == "" {
				creator = strings.TrimSpace(row.Creator.Username)
			}
			if creator == "" {
				continue
			}
			key := strings.ToLower(creator)
			if _, skip := excluded[key]; skip {
				continue
			}
			priorityIndex, preferred := priority[key]
			if cfg.OnlyPriority {
				if !preferred {
					continue
				}
			}
			if !preferred {
				priorityIndex = len(priority)
			}
			a := artwork{ID: asset.ID, Kind: group.kind, SetID: setID, Creator: creator, Language: normalizeLanguage(asset.Language), Modified: restModified(asset), Extension: asset.Extension}
			candidates = append(candidates, candidate{cover: collectionCover{ID: asset.ID, Kind: group.kind, URL: resolve(canonical(a, cfg.Quality), ""), SetID: setID, SetTitle: row.Title, CollectionID: collectionID, Creator: creator, Title: title, SourceURL: "https://mediux.io/collection-set/" + setID, Width: asset.Width, Height: asset.Height}, priority: priorityIndex})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].priority != candidates[j].priority {
			return candidates[i].priority < candidates[j].priority
		}
		return candidates[i].cover.ID < candidates[j].cover.ID
	})
	out := collectionCoverResults{Items: make([]collectionCover, 0, min(len(candidates), 60))}
	for _, item := range candidates {
		if len(out.Items) == 60 {
			out.HasMore = true
			break
		}
		out.Items = append(out.Items, item.cover)
	}
	return out
}

func (p *provider) collectionCovers(ctx context.Context, query string) (collectionCoverResults, error) {
	rows, err := collectionDirectory.load(ctx, p.endpoint, func() ([]restCollection, error) {
		var manifest []restCollectionManifest
		if err := p.restRequest(ctx, "/collections", &manifest); err != nil {
			return nil, err
		}
		if len(manifest) == 0 || len(manifest) > 256 {
			return nil, errors.New("invalid Mediux collection directory")
		}
		paths := make([]string, 0, len(manifest))
		for _, entry := range manifest {
			if !strings.HasPrefix(entry.Path, "/collections/chunks/") || strings.ContainsAny(entry.Path, "?#") {
				return nil, errors.New("invalid Mediux collection directory")
			}
			paths = append(paths, entry.Path)
		}
		pages := make([][]restCollection, len(paths))
		errorsByPage := make([]error, len(paths))
		jobs := make(chan int)
		var workers sync.WaitGroup
		for n := 0; n < 4; n++ {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for index := range jobs {
					errorsByPage[index] = p.restRequest(ctx, paths[index], &pages[index])
				}
			}()
		}
		for index := range paths {
			jobs <- index
		}
		close(jobs)
		workers.Wait()
		rows := []restCollection{}
		for index, page := range pages {
			if errorsByPage[index] != nil {
				return nil, errors.New("Mediux collection lookup unavailable")
			}
			rows = append(rows, page...)
			if len(rows) > 100000 {
				return nil, errors.New("invalid Mediux collection directory")
			}
		}
		return rows, nil
	})
	if err != nil {
		return collectionCoverResults{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	matches := []restCollection{}
	for _, item := range rows {
		if item.HasSets && strings.Contains(strings.ToLower(item.Title), needle) {
			matches = append(matches, item)
		}
	}
	sort.Slice(matches, func(i, j int) bool { return strings.ToLower(matches[i].Title) < strings.ToLower(matches[j].Title) })
	out := collectionCoverResults{Items: []collectionCover{}, HasMore: len(matches) > 10}
	for i, item := range matches {
		if i >= 10 {
			break
		}
		id, ok := restID(item.ID)
		if !ok {
			continue
		}
		part, err := p.collectionTMDBCovers(ctx, id)
		if err != nil {
			return collectionCoverResults{}, err
		}
		out.HasMore = out.HasMore || part.HasMore
		for _, cover := range part.Items {
			if len(out.Items) == 60 {
				out.HasMore = true
				return out, nil
			}
			out.Items = append(out.Items, cover)
		}
	}
	return out, nil
}

func (p *provider) collectionTMDBCovers(ctx context.Context, id string) (collectionCoverResults, error) {
	var detail restCollection
	var sets []restSet
	var assets restAssets
	if err := p.restRequest(ctx, "/collections/"+id, &detail); err != nil {
		return collectionCoverResults{}, err
	}
	got, ok := restID(detail.ID)
	if !ok || got != id {
		return collectionCoverResults{}, errors.New("Mediux collection identity mismatch")
	}
	if err := p.restRequest(ctx, "/collections/"+id+"/sets", &sets); err != nil {
		return collectionCoverResults{}, err
	}
	if err := p.restRequest(ctx, "/collections/"+id+"/assets", &assets); err != nil {
		return collectionCoverResults{}, err
	}
	return collectionRESTResults(sets, assets, id, detail.Title, p.snapshot()), nil
}

func (p *provider) collectionMovieCovers(ctx context.Context, id string) (collectionCoverResults, error) {
	var movie restMovieDetail
	if err := p.restRequest(ctx, "/movies/"+id, &movie); err != nil {
		return collectionCoverResults{}, err
	}
	if movie.Collection == nil {
		return collectionCoverResults{Items: []collectionCover{}}, nil
	}
	collectionID, ok := restID(movie.Collection.ID)
	if !ok {
		return collectionCoverResults{}, errors.New("invalid Mediux collection identity")
	}
	return p.collectionTMDBCovers(ctx, collectionID)
}

func (p *provider) collectionSetCovers(ctx context.Context, setID string) (collectionCoverResults, error) {
	var detail restCollectionSetDetail
	if err := p.restRequest(ctx, "/collection-set/"+setID, &detail); err != nil {
		return collectionCoverResults{}, err
	}
	got, ok := restID(detail.ID)
	if !ok || got != setID {
		return collectionCoverResults{}, errors.New("Mediux set identity mismatch")
	}
	collectionID, ok := restID(detail.Collection.ID)
	if !ok {
		return collectionCoverResults{}, errors.New("invalid Mediux collection identity")
	}
	var collection restCollection
	var sets []restSet
	var assets restAssets
	if err := p.restRequest(ctx, "/collections/"+collectionID, &collection); err != nil {
		return collectionCoverResults{}, err
	}
	if got, ok := restID(collection.ID); !ok || got != collectionID {
		return collectionCoverResults{}, errors.New("Mediux collection identity mismatch")
	}
	if err := p.restRequest(ctx, "/collections/"+collectionID+"/sets", &sets); err != nil {
		return collectionCoverResults{}, err
	}
	if err := p.restRequest(ctx, "/collections/"+collectionID+"/assets", &assets); err != nil {
		return collectionCoverResults{}, err
	}
	selected := []restSet{}
	for _, set := range sets {
		if got, ok := restID(set.ID); ok && got == setID {
			selected = append(selected, set)
		}
	}
	return collectionRESTResults(selected, assets, collectionID, collection.Title, p.snapshot()), nil
}

func parseCollectionSetID(value string) (string, bool) {
	if collectionCoverSetID.MatchString(value) {
		return value, true
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Host != "mediux.io" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 || parts[0] != "collection-set" || !collectionCoverSetID.MatchString(parts[1]) {
		return "", false
	}
	return parts[1], true
}

func (s *server) handleCollectionCovers(ctx context.Context, request *pluginv1.HandleHTTPRequest) (*pluginv1.HandleHTTPResponse, error) {
	if request.GetMethod() != "GET" {
		return settingsError(405, "Method not allowed")
	}
	query := request.GetQuery().GetFields()
	values := map[string]string{}
	for _, key := range []string{"q", "tmdb", "movie", "set"} {
		values[key] = strings.TrimSpace(query[key].GetStringValue())
	}
	count := 0
	for _, value := range values {
		if value != "" {
			count++
		}
	}
	if count != 1 {
		return settingsError(400, "Provide exactly one collection selector")
	}
	var out collectionCoverResults
	var err error
	switch {
	case values["q"] != "":
		if len([]rune(values["q"])) < 2 || len([]rune(values["q"])) > 100 || strings.ContainsAny(values["q"], "\r\n\x00") {
			return settingsError(400, "Search must contain 2 to 100 characters")
		}
		out, err = s.p.collectionCovers(ctx, values["q"])
	case values["tmdb"] != "":
		if !collectionCoverSetID.MatchString(values["tmdb"]) {
			return settingsError(400, "Collection TMDB ID is invalid")
		}
		out, err = s.p.collectionTMDBCovers(ctx, values["tmdb"])
	case values["movie"] != "":
		if !collectionCoverSetID.MatchString(values["movie"]) {
			return settingsError(400, "Movie TMDB ID is invalid")
		}
		out, err = s.p.collectionMovieCovers(ctx, values["movie"])
	default:
		setID, ok := parseCollectionSetID(values["set"])
		if !ok {
			return settingsError(400, "Mediux set ID or URL is invalid")
		}
		out, err = s.p.collectionSetCovers(ctx, setID)
	}
	if err != nil {
		return settingsError(502, "Collection artwork lookup failed. Check Mediux access or try again.")
	}
	body, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return settingsResponse(200, body, "application/json"), nil
}
