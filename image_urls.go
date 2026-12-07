package main

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"
)

// Originals retain the source extension; converted artwork has a fixed JPG
// endpoint. Restrict extensions to raster formats the plugin can serve safely.
func validImageExtension(extension string) bool {
	switch extension {
	case "jpg", "jpeg", "png", "webp", "avif", "gif":
		return true
	default:
		return false
	}
}

type cachedImageExtension struct {
	extension string
	until     time.Time
}

// Old persisted mediux:// references predate extension metadata. Fetch the
// extension only for original-quality references so old logos keep alpha.
func (s *server) resolveImage(ctx context.Context, reference, variant string) (string, error) {
	fallback := resolve(reference, variant)
	if fallback == "" || s.p == nil {
		return fallback, nil
	}
	u, _ := url.Parse(reference)
	if u.Query().Get("quality") != "original" || u.Query().Get("ext") != "" {
		return fallback, nil
	}
	id := u.Host
	if id == "" {
		id = strings.TrimPrefix(u.Path, "/")
	}
	s.p.mu.Lock()
	cached, found := s.p.imageExtensions[id]
	s.p.mu.Unlock()
	if !found || !time.Now().Before(cached.until) {
		var asset restAsset
		if err := s.p.restRequest(ctx, "/assets/"+id, &asset); err != nil {
			return "", err
		}
		if asset.ID != id || !validImageExtension(asset.Extension) {
			return "", errors.New("Invalid Mediux image identity or extension")
		}
		cached = cachedImageExtension{extension: asset.Extension, until: time.Now().Add(time.Hour)}
		s.p.mu.Lock()
		if s.p.imageExtensions == nil || len(s.p.imageExtensions) >= 1024 {
			s.p.imageExtensions = map[string]cachedImageExtension{}
		}
		s.p.imageExtensions[id] = cached
		s.p.mu.Unlock()
	}
	q := u.Query()
	q.Set("ext", cached.extension)
	u.RawQuery = q.Encode()
	return resolve(u.String(), variant), nil
}
