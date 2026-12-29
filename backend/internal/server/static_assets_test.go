package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPublicAssetNegotiation(t *testing.T) {
	raw := bytes.Repeat([]byte("const value=42;"), 200)
	root := fstest.MapFS{"index.html": {Data: raw}, "practice.html": {Data: raw}, "assets/view.js": {Data: raw}, "assets/skin.css": {Data: raw}, "assets/.test.js": {Data: raw}}
	s := &Server{staticAssets: prepareAssets(root), cfg: Config{StaticFS: root}}
	get := func(url, encoding, tag, rng string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Accept-Encoding", encoding)
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		s.handleSPA(w, req)
		return w
	}
	for _, name := range []string{"/", "/vault", "/practice", "/practice.html", "/assets/view.js", "/assets/skin.css"} {
		identity := get(name, "gzip;q=0, *;q=1", "", "")
		if identity.Code != 200 || identity.Header().Get("Content-Encoding") != "" || !bytes.Equal(identity.Body.Bytes(), raw) {
			t.Fatalf("identity: %s", name)
		}
		w := get(name, "br, GZip; q=0.8", "", "")
		if w.Code != 200 || w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Vary") != "Accept-Encoding" || w.Body.Len() >= len(raw) {
			t.Fatalf("gzip: %s", name)
		}
		if strings.HasPrefix(name, "/practice") && !strings.Contains(w.Header().Get("Content-Security-Policy"), "connect-src 'none'") {
			t.Fatal("practice policy missing")
		}
		gz, err := gzip.NewReader(w.Body)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(gz)
		gz.Close()
		if err != nil || !bytes.Equal(body, raw) {
			t.Fatal("gzip content mismatch")
		}
		tag := w.Header().Get("ETag")
		if tag == "" || tag == identity.Header().Get("ETag") || get(name, "gzip", tag, "").Code != 304 || get(name, "", tag, "").Code != 200 {
			t.Fatal("etag variant error")
		}
	}
	if get("/assets/view.js", "gzip", "", "bytes=0-4").Code != 206 {
		t.Fatal("byte range lost")
	}
	for _, name := range []string{"/api/v1/missing", "/assets/.test.js", "/assets/missing.css", "/assets/view.js.map"} {
		if w := get(name, "gzip", "", ""); w.Code != 404 || w.Header().Get("Content-Encoding") != "" {
			t.Fatalf("not a public bundle: %s", name)
		}
	}
}
