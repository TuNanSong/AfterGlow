package webui

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

func TestEmbeddedWebConsoleIsBuilt(t *testing.T) {
	distFS, err := DistFS()
	if err != nil {
		t.Fatalf("DistFS failed: %v", err)
	}
	raw, err := fs.ReadFile(distFS, "index.html")
	if err != nil {
		t.Fatalf("embedded index.html missing: %v", err)
	}
	html := string(raw)
	if strings.Contains(html, "Web Console placeholder") {
		t.Fatal("embedded webui/dist/index.html is still the placeholder page; run frontend build and sync into backend/internal/webui/dist")
	}
	if !strings.Contains(html, `<div id="root"></div>`) {
		t.Fatalf("embedded index.html does not look like built React SPA: %s", html)
	}
	letter, err := fs.ReadFile(distFS, "practice.html")
	if err != nil {
		t.Fatal("practice page missing: run the frontend build")
	}
	if !strings.Contains(string(letter), "connect-src 'none'") || strings.Contains(string(letter), "/src/") {
		t.Fatal("practice page is not a standalone production page")
	}
	js := regexp.MustCompile(`<script src="/(assets/practice-([a-f0-9]{16})\.js)"`).FindSubmatch(letter)
	if len(js) != 3 {
		t.Fatal("missing sample app script")
	}
	source, err := fs.ReadFile(distFS, string(js[1]))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(source))[:16] != string(js[2]) {
		t.Fatal("sample app and hashed asset disagree")
	}
	for _, f := range []string{"LICENSE.txt", "Fraunces-OFL.txt", "ThirdPartyNotices.txt"} {
		if d, err := fs.ReadFile(distFS, f); err != nil || len(d) < 100 {
			t.Fatalf("license %s missing", f)
		}
	}
	assets, err := fs.ReadDir(distFS, "assets")
	if err != nil || len(assets) == 0 {
		t.Fatalf("embedded assets directory missing or empty: %v", err)
	}
}
