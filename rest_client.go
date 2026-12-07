package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	restResponseLimit = 2 << 20
	restSetLimit      = 128
)

type restStatusError struct{ status int }

func (e restStatusError) Error() string { return fmt.Sprintf("Mediux REST status %d", e.status) }

// restSet and restAssets deliberately model only the fields used by Silo. The
// new MediUX API does not expose the old global popularity rank, so callers
// keep its value at zero rather than treating download counts as a substitute.
type restSet struct {
	ID        json.Number `json:"id"`
	Title     string      `json:"title"`
	Creator   restCreator `json:"creator"`
	CreatedAt string      `json:"createdAt"`
	UpdatedAt string      `json:"updatedAt"`
}

type restCreator struct {
	Username string `json:"username"`
}

type restAssetSet struct {
	Kind string      `json:"kind"`
	ID   json.Number `json:"id"`
}

type restAsset struct {
	ID        string       `json:"id"`
	Extension string       `json:"extension"`
	Width     int          `json:"width"`
	Height    int          `json:"height"`
	Language  string       `json:"language"`
	Set       restAssetSet `json:"set"`
	Creator   restCreator  `json:"creator"`
	CreatedAt string       `json:"createdAt"`
	UpdatedAt string       `json:"updatedAt"`
}

type restAssets struct {
	Posters   []restAsset `json:"posters"`
	Backdrops []restAsset `json:"backdrops"`
	Logos     []restAsset `json:"logos"`
}

func (p *provider) restRequest(ctx context.Context, requestPath string, target any) error {
	relative, err := url.Parse(requestPath)
	if err != nil || !strings.HasPrefix(requestPath, "/") || relative.IsAbs() || relative.Host != "" || relative.RawQuery != "" || relative.Fragment != "" || path.Clean(relative.Path) != relative.Path {
		return errors.New("invalid Mediux REST path")
	}
	base, err := url.Parse(p.endpoint)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return errors.New("invalid Mediux REST endpoint")
	}
	base.RawQuery, base.Fragment = "", ""
	base.Path = strings.TrimRight(base.Path, "/") + relative.Path
	base.RawPath = ""

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil {
		return errors.New("Mediux REST request unavailable")
	}
	req.Header.Set("Accept", "application/json")
	buildVersion := strings.TrimSpace(version)
	if buildVersion == "" {
		buildVersion = "dev"
	}
	req.Header.Set("User-Agent", "Silo-Mediux/"+buildVersion)

	select {
	case p.sem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-p.sem }()
	client := *p.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("Mediux REST request unavailable")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, restResponseLimit+1))
	if err != nil || len(raw) > restResponseLimit {
		return errors.New("invalid Mediux REST response")
	}
	if response.StatusCode < http.StatusOK || response.StatusCode > 299 {
		return restStatusError{status: response.StatusCode}
	}
	var envelope struct {
		Data  json.RawMessage `json:"data"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Error != nil || len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return errors.New("invalid Mediux REST response")
	}
	if err := json.Unmarshal(envelope.Data, target); err != nil {
		return errors.New("invalid Mediux REST response")
	}
	return nil
}

func restID(value json.Number) (string, bool) {
	text := value.String()
	if text == "" || !numericID(text) || len(text) > 20 {
		return "", false
	}
	parsed, err := strconv.ParseUint(text, 10, 64)
	return text, err == nil && parsed > 0
}

func restModified(asset restAsset) time.Time {
	for _, value := range []string{asset.UpdatedAt, asset.CreatedAt} {
		if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
			return parsed
		}
	}
	return time.Time{}
}

func parseRESTBundle(sets []restSet, assets restAssets) (bundle, error) {
	byID := make(map[string]*set, len(sets))
	order := make([]string, 0, len(sets))
	for _, row := range sets {
		id, ok := restID(row.ID)
		if !ok || strings.TrimSpace(row.Creator.Username) == "" {
			return bundle{}, errors.New("invalid Mediux REST set")
		}
		if _, exists := byID[id]; exists {
			return bundle{}, errors.New("duplicate Mediux REST set")
		}
		byID[id] = &set{ID: id, Title: strings.TrimSpace(row.Title), Creator: strings.TrimSpace(row.Creator.Username)}
		order = append(order, id)
	}
	for _, group := range []struct {
		kind   string
		assets []restAsset
	}{{"poster", assets.Posters}, {"backdrop", assets.Backdrops}, {"logo", assets.Logos}} {
		for _, asset := range group.assets {
			setID, ok := restID(asset.Set.ID)
			if !ok || !assetID.MatchString(asset.ID) {
				continue
			}
			if byID[setID] == nil {
				if asset.Set.Kind != "collectionSet" || strings.TrimSpace(asset.Creator.Username) == "" {
					continue
				}
				byID[setID] = &set{ID: setID, Title: "Mediux collection set " + setID, Creator: strings.TrimSpace(asset.Creator.Username)}
				order = append(order, setID)
			}
			creator := strings.TrimSpace(asset.Creator.Username)
			if creator == "" {
				creator = byID[setID].Creator
			}
			byID[setID].Art = append(byID[setID].Art, artwork{
				ID: asset.ID, Kind: group.kind, SetID: setID, Creator: creator,
				Language: normalizeLanguage(asset.Language), Modified: restModified(asset), Extension: asset.Extension,
			})
		}
	}
	out := bundle{Sets: make([]set, 0, len(order))}
	for _, id := range order {
		out.Sets = append(out.Sets, *byID[id])
	}
	return out, nil
}

type restDetailAsset struct {
	ID        string `json:"id"`
	Extension string `json:"extension"`
	Language  string `json:"language"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

type restMovieSetDetail struct {
	ID      json.Number `json:"id"`
	Creator restCreator `json:"creator"`
	Movie   struct {
		ID       json.Number      `json:"id"`
		Poster   *restDetailAsset `json:"poster"`
		Backdrop *restDetailAsset `json:"backdrop"`
		Logo     *restDetailAsset `json:"logo"`
	} `json:"movie"`
}

type restShowSetDetail struct {
	ID      json.Number `json:"id"`
	Creator restCreator `json:"creator"`
	Show    struct {
		ID       json.Number      `json:"id"`
		Poster   *restDetailAsset `json:"poster"`
		Backdrop *restDetailAsset `json:"backdrop"`
		Logo     *restDetailAsset `json:"logo"`
		Seasons  []struct {
			Number   int              `json:"seasonNumber"`
			Poster   *restDetailAsset `json:"poster"`
			Episodes []struct {
				Number    int              `json:"episodeNumber"`
				Titlecard *restDetailAsset `json:"titlecard"`
			} `json:"episodes"`
		} `json:"seasons"`
	} `json:"show"`
}

func detailArtwork(asset *restDetailAsset, creator, kind, setID string, season, episode int) (artwork, bool) {
	if asset == nil || !assetID.MatchString(asset.ID) {
		return artwork{}, false
	}
	return artwork{ID: asset.ID, Kind: kind, SetID: setID, Creator: creator, Season: season, Episode: episode, Language: normalizeLanguage(asset.Language), Extension: asset.Extension, Modified: restModified(restAsset{CreatedAt: asset.CreatedAt, UpdatedAt: asset.UpdatedAt})}, true
}

func appendRESTDetails(out *bundle, typ, expectedID string, detailIDs []string, details []any) error {
	if len(detailIDs) != len(details) {
		return errors.New("invalid Mediux REST set details")
	}
	byID := make(map[string]*set, len(out.Sets))
	for index := range out.Sets {
		byID[out.Sets[index].ID] = &out.Sets[index]
	}
	for index, raw := range details {
		switch detail := raw.(type) {
		case restMovieSetDetail:
			setID, ok := restID(detail.ID)
			if !ok || setID != detailIDs[index] || byID[setID] == nil {
				return errors.New("Mediux REST set identity mismatch")
			}
			movieID, ok := restID(detail.Movie.ID)
			if !ok || movieID != expectedID {
				return errors.New("Mediux REST movie identity mismatch")
			}
			creator := strings.TrimSpace(detail.Creator.Username)
			if creator == "" {
				creator = byID[setID].Creator
			}
			for _, row := range []struct {
				asset *restDetailAsset
				kind  string
			}{{detail.Movie.Poster, "poster"}, {detail.Movie.Backdrop, "backdrop"}, {detail.Movie.Logo, "logo"}} {
				if art, ok := detailArtwork(row.asset, creator, row.kind, setID, 0, 0); ok {
					byID[setID].Art = append(byID[setID].Art, art)
				}
			}
		case restShowSetDetail:
			setID, ok := restID(detail.ID)
			if !ok || setID != detailIDs[index] || byID[setID] == nil {
				return errors.New("Mediux REST set identity mismatch")
			}
			showID, ok := restID(detail.Show.ID)
			if !ok || showID != expectedID {
				return errors.New("Mediux REST show identity mismatch")
			}
			creator := strings.TrimSpace(detail.Creator.Username)
			if creator == "" {
				creator = byID[setID].Creator
			}
			for _, row := range []struct {
				asset *restDetailAsset
				kind  string
			}{{detail.Show.Poster, "poster"}, {detail.Show.Backdrop, "backdrop"}, {detail.Show.Logo, "logo"}} {
				if art, ok := detailArtwork(row.asset, creator, row.kind, setID, 0, 0); ok {
					byID[setID].Art = append(byID[setID].Art, art)
				}
			}
			for _, season := range detail.Show.Seasons {
				if season.Number < 0 {
					return errors.New("invalid Mediux REST season")
				}
				if art, ok := detailArtwork(season.Poster, creator, "season", setID, season.Number, 0); ok {
					byID[setID].Art = append(byID[setID].Art, art)
				}
				for _, episode := range season.Episodes {
					if episode.Number < 1 {
						return errors.New("invalid Mediux REST episode")
					}
					if art, ok := detailArtwork(episode.Titlecard, creator, "still", setID, season.Number, episode.Number); ok {
						byID[setID].Art = append(byID[setID].Art, art)
					}
				}
			}
		default:
			return errors.New("invalid Mediux REST set detail")
		}
	}
	for index := range out.Sets {
		seen := map[string]bool{}
		art := out.Sets[index].Art[:0]
		for _, candidate := range out.Sets[index].Art {
			key := candidate.Kind + ":" + candidate.ID
			if !seen[key] {
				seen[key] = true
				art = append(art, candidate)
			}
		}
		out.Sets[index].Art = art
	}
	return nil
}

func (p *provider) fetchREST(ctx context.Context, typ, id string) (bundle, error) {
	if !numericID(id) || len(id) > 20 || (typ != "movie" && typ != "series") {
		return bundle{}, errors.New("invalid Mediux identity")
	}
	resource, setResource := "movies", "movie-set"
	if typ == "series" {
		resource, setResource = "shows", "show-set"
	}
	var sets []restSet
	var assets restAssets
	if err := p.restRequest(ctx, "/"+resource+"/"+id+"/sets", &sets); err != nil {
		var status restStatusError
		if errors.As(err, &status) && status.status == http.StatusNotFound {
			return bundle{Sets: []set{}}, nil
		}
		return bundle{}, err
	}
	if err := p.restRequest(ctx, "/"+resource+"/"+id+"/assets", &assets); err != nil {
		return bundle{}, err
	}
	if len(sets) > restSetLimit {
		return bundle{}, errors.New("Mediux REST set limit exceeded")
	}
	out, err := parseRESTBundle(sets, assets)
	if err != nil {
		return bundle{}, err
	}
	detailIDs := make([]string, 0, len(sets))
	for _, row := range sets {
		if setID, ok := restID(row.ID); ok {
			detailIDs = append(detailIDs, setID)
		}
	}
	details := make([]any, len(detailIDs))
	errs := make(chan error, len(detailIDs))
	jobs := make(chan int)
	workers := 4
	if len(detailIDs) < workers {
		workers = len(detailIDs)
	}
	var group sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for index := range jobs {
				if typ == "movie" {
					var detail restMovieSetDetail
					if err := p.restRequest(ctx, "/"+setResource+"/"+detailIDs[index], &detail); err != nil {
						errs <- err
						continue
					}
					details[index] = detail
				} else {
					var detail restShowSetDetail
					if err := p.restRequest(ctx, "/"+setResource+"/"+detailIDs[index], &detail); err != nil {
						errs <- err
						continue
					}
					details[index] = detail
				}
			}
		}()
	}
	for index := range detailIDs {
		jobs <- index
	}
	close(jobs)
	group.Wait()
	close(errs)
	for err := range errs {
		return bundle{}, err
	}
	if len(detailIDs) > 0 {
		for _, detail := range details {
			if detail == nil {
				return bundle{}, errors.New("Mediux REST set detail unavailable")
			}
		}
		if err := appendRESTDetails(&out, typ, id, detailIDs, details); err != nil {
			return bundle{}, err
		}
	}
	return out, nil
}

func (p *provider) restTVDB(ctx context.Context, requestPath, resource string) (string, error) {
	base, err := url.Parse(p.endpoint)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return "", errors.New("invalid Mediux REST endpoint")
	}
	base.Path = strings.TrimRight(base.Path, "/") + requestPath
	base.RawPath, base.RawQuery, base.Fragment = "", "", ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil {
		return "", errors.New("Mediux REST request unavailable")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Silo-Mediux/"+func() string {
		if version != "" {
			return version
		}
		return "dev"
	}())
	client := *p.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	select {
	case p.sem <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-p.sem }()
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("Mediux REST request unavailable")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return "", nil
	}
	if response.StatusCode != http.StatusFound && response.StatusCode != http.StatusMovedPermanently {
		return "", fmt.Errorf("Mediux REST status %d", response.StatusCode)
	}
	location, err := url.Parse(response.Header.Get("Location"))
	if err != nil || location.RawQuery != "" || location.Fragment != "" {
		return "", errors.New("invalid Mediux REST redirect")
	}
	if location.IsAbs() && (location.Scheme != base.Scheme || location.Host != base.Host || location.User != nil) {
		return "", errors.New("invalid Mediux REST redirect")
	}
	if !location.IsAbs() && location.Host != "" {
		return "", errors.New("invalid Mediux REST redirect")
	}
	parts := strings.Split(strings.Trim(location.Path, "/"), "/")
	if len(parts) != 2 || parts[0] != resource || !numericID(parts[1]) {
		return "", errors.New("invalid Mediux REST redirect")
	}
	return parts[1], nil
}
