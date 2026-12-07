package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

type creatorOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type restUserManifest struct {
	Path string `json:"path"`
}
type restUser struct {
	incomplete bool
	ID         string `json:"id"`
	Username   string `json:"username"`
}

var creatorDirectory publicDirectoryCache[restUser]

type creatorResults struct {
	Partial bool            `json:"partial,omitempty"`
	Items   []creatorOption `json:"items"`
	HasMore bool            `json:"has_more"`
}

func (p *provider) creators(ctx context.Context, query string) (creatorResults, error) {
	out := creatorResults{Items: []creatorOption{}}
	needle := strings.ToLower(strings.TrimSpace(query))
	rows, err := creatorDirectory.load(ctx, p.endpoint, func() ([]restUser, error) {
		var manifest []restUserManifest
		if err := p.restRequest(ctx, "/users", &manifest); err != nil {
			return nil, fmt.Errorf("Mediux creator lookup unavailable: %w", err)
		}
		if len(manifest) == 0 || len(manifest) > 256 {
			return nil, errors.New("invalid Mediux creator directory")
		}
		paths := make([]string, 0, len(manifest))
		for _, entry := range manifest {
			if !strings.HasPrefix(entry.Path, "/users/chunks/") || strings.ContainsAny(entry.Path, "?#") {
				return nil, errors.New("invalid Mediux creator directory")
			}
			paths = append(paths, entry.Path)
		}
		pages := make([][]restUser, len(paths))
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
		rows := []restUser{}
		for index, page := range pages {
			if errorsByPage[index] != nil {
				var status restStatusError
				if errors.As(errorsByPage[index], &status) && status.status == http.StatusNotFound {
					// Public manifests can briefly reference a deleted bucket.
					// Keep usable creators while reporting the missing portion.
					rows = append(rows, restUser{incomplete: true})
					continue
				}
				return nil, fmt.Errorf("Mediux creator directory %s: %w", paths[index], errorsByPage[index])
			}
			rows = append(rows, page...)
			if len(rows) > 100000 {
				return nil, errors.New("invalid Mediux creator directory")
			}
		}
		return rows, nil
	})
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		if row.incomplete {
			out.Partial = true
			break
		}
	}
	if out.Partial {
		creatorDirectory.Lock()
		retryAt := time.Now().Add(time.Minute)
		if creatorDirectory.endpoint == p.endpoint && creatorDirectory.until.After(retryAt) {
			creatorDirectory.until = retryAt
		}
		creatorDirectory.Unlock()
	}
	seen := map[string]bool{}
	for _, c := range rows {
		name := strings.TrimSpace(c.Username)
		key := strings.ToLower(name)
		if name == "" || !strings.Contains(key, needle) || len(name) > 128 || strings.ContainsAny(name, ",\r\n") || seen[key] {
			continue
		}
		seen[key] = true
		if len(out.Items) == 50 {
			out.HasMore = true
			break
		}
		out.Items = append(out.Items, creatorOption{Value: name, Label: name})
	}
	return out, nil
}

// Handle exposes only creator names; authentication and the saved token stay
// behind Silo's admin-only plugin route.
func (s *server) Handle(ctx context.Context, r *pluginv1.HandleHTTPRequest) (*pluginv1.HandleHTTPResponse, error) {
	respond := func(status int, data any) (*pluginv1.HandleHTTPResponse, error) {
		body, err := json.Marshal(data)
		return &pluginv1.HandleHTTPResponse{StatusCode: int32(status), Body: body, Headers: map[string]string{"Content-Type": "application/json", "Cache-Control": "no-store"}}, err
	}
	if r.GetHeaders()["X-Silo-User-Role"] != "admin" {
		return respond(403, map[string]string{"error": "Administrator access required"})
	}
	if r.GetMethod() == "GET" {
		switch r.GetPath() {
		case "/brand/mediux.svg":
			return brandAsset(mediuxLogo, "image/svg+xml"), nil
		case "/brand/baloo-2.woff2":
			return brandAsset(mediuxFont, "font/woff2"), nil
		}
	}
	if r.GetPath() == "/artwork" {
		return s.handleArtworkManager(ctx, r)
	}
	if r.GetPath() == "/sets/plan" || r.GetPath() == "/sets/apply" {
		return s.handleSetApply(ctx, r)
	}
	if r.GetPath() == "/sets/items" || r.GetPath() == "/sets/item" {
		return s.handleSetLibrary(ctx, r)
	}
	if r.GetPath() == "/sets" || r.GetPath() == "/sets/catalog" || r.GetPath() == "/sets/preferences" {
		return s.handleSets(ctx, r)
	}
	if r.GetPath() == "/collections/discover" {
		return s.handleCollectionDiscovery(ctx, r)
	}
	if r.GetPath() == "/collection-artwork" {
		return s.handleCollectionCovers(ctx, r)
	}
	if r.GetPath() == "/collections" || r.GetPath() == "/collections/catalog" || r.GetPath() == "/collections/item" || r.GetPath() == "/collections/cover" || r.GetPath() == "/ui.css" {
		return s.handleCollections(ctx, r)
	}
	if r.GetPath() == "/settings" || r.GetPath() == "/settings/config" {
		return s.handleSettings(ctx, r)
	}
	if r.GetMethod() != "GET" || r.GetPath() != "/creators" {
		return respond(404, map[string]string{"error": "Not found"})
	}
	query := strings.TrimSpace(r.GetQuery().GetFields()["q"].GetStringValue())
	if len([]rune(query)) < 2 || len([]rune(query)) > 80 {
		return respond(400, map[string]string{"error": "Search must contain 2 to 80 characters"})
	}
	out, err := s.p.creators(ctx, query)
	if err != nil {
		return respond(502, map[string]string{"error": "Creator lookup failed. Check Mediux availability or try again."})
	}
	return respond(200, out)
}
