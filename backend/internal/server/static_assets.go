package server

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
)

// Only public, build-time content goes into this cache. Never compress a
// response containing account details, private data or request parameters.
type staticAsset struct {
	raw, zipped []byte
	mime, etag  string
}

func prepareAssets(root fs.FS) map[string]staticAsset {
	if root == nil {
		return nil
	}
	out := make(map[string]staticAsset)
	names := []string{"index.html", "practice.html"}
	entries, _ := fs.ReadDir(root, "assets")
	for _, item := range entries {
		if !item.IsDir() {
			names = append(names, "assets/"+item.Name())
		}
	}
	// Construct at startup, never once per request. If optimization fails the
	// ordinary file handler below still serves the original bytes.
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	for _, name := range names {
		if !isAllowedStaticAsset(name) {
			continue
		}
		var mime string
		switch path.Ext(name) {
		case ".js":
			mime = "text/javascript; charset=utf-8"
		case ".css":
			mime = "text/css; charset=utf-8"
		case ".html":
			mime = "text/html; charset=utf-8"
		default:
			continue
		}
		data, err := fs.ReadFile(root, name)
		if err != nil {
			continue
		}
		hash := sha256.Sum256(data)
		entry := staticAsset{raw: data, mime: mime, etag: fmt.Sprintf("%x", hash[:16])}
		if len(data) >= 768 {
			b.Reset()
			zw.Reset(&b)
			if _, err := zw.Write(data); err == nil && zw.Close() == nil && b.Len() < len(data) {
				entry.zipped = bytes.Clone(b.Bytes())
			}
		}
		out[name] = entry
	}
	return out
}

func acceptsGzip(encodings string) bool {
	wildcard := false
	for _, part := range strings.Split(encodings, ",") {
		name, params, _ := strings.Cut(part, ";")
		name = strings.ToLower(strings.TrimSpace(name))
		if name != "gzip" && name != "*" {
			continue
		}
		accept := true
		for _, param := range strings.Split(params, ";") {
			key, val, ok := strings.Cut(param, "=")
			if ok && strings.EqualFold(strings.TrimSpace(key), "q") {
				q, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
				accept = err == nil && q > 0 && q <= 1
			}
		}
		if name == "gzip" {
			return accept
		}
		wildcard = accept
	}
	return wildcard
}

func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request, name string) bool {
	entry, ok := s.staticAssets[name]
	if !ok {
		return false
	}
	h := w.Header()
	h.Set("Content-Type", entry.mime)
	if strings.HasPrefix(name, "assets/") {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	data, tag := entry.raw, entry.etag
	if len(entry.zipped) > 0 {
		h.Add("Vary", "Accept-Encoding")
		if r.Header.Get("Range") == "" && acceptsGzip(strings.Join(r.Header.Values("Accept-Encoding"), ",")) {
			h.Set("Content-Encoding", "gzip")
			data, tag = entry.zipped, tag+"-gz"
		}
	}
	h.Set("ETag", `"`+tag+`"`)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	return true
}
