package memorial

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestRenderSafeMarkdownBlocksXSS(t *testing.T) {
	md := "# Hello <script>alert(1)</script>\n\n" +
		"Click [evil](javascript:alert(2)) and [safe](https://example.com/ok).\n\n" +
		"> Quote with <img src=x onerror=alert(3)>\n\n" +
		"- **Bold** and `<code>` item"

	out := string(RenderSafeMarkdown(md))
	if strings.Contains(out, "<script>") || strings.Contains(out, "<img ") || strings.Contains(out, `href="javascript:`) {
		t.Fatalf("XSS payload leaked unescaped: %s", out)
	}
	if !strings.Contains(out, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("expected escaped script text, got: %s", out)
	}
	if !strings.Contains(out, `<a href="https://example.com/ok" target="_blank" rel="noopener noreferrer">safe</a>`) {
		t.Fatalf("expected safe https link, got: %s", out)
	}
	if !strings.Contains(out, "<strong>Bold</strong>") {
		t.Fatalf("expected bold rendering, got: %s", out)
	}
}

func TestRenderIndexPostAndAtomFeed(t *testing.T) {
	meta := SiteMeta{
		OwnerName:              "林渊 <test>",
		OwnerPubFingerprintHex: "abcd1234",
		BaseURL:                "https://afterglow.example.com",
	}
	posts := []PostView{
		{
			Slug:              "farewell-world",
			Title:             "致世界的一封信 <script>",
			AuthorDisplayName: "林渊",
			ContentMarkdown:   "## 谢谢大家\n\n如果看到这封信，我已去往远方。",
			Tags:              []string{"遗言", "公开信"},
			PublishedUTC:      "2026-12-23T12:00:00Z",
			ExternalURLs:      []string{"https://gist.github.com/u/123"},
		},
	}

	idx, err := RenderIndexHTML(meta, posts)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(idx), "<script>") || !strings.Contains(string(idx), "/p/farewell-world") {
		t.Fatalf("unexpected index html: %s", string(idx))
	}

	postHTML, err := RenderPostHTML(meta, posts[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(postHTML), "<script>") || !strings.Contains(string(postHTML), "https://gist.github.com/u/123") {
		t.Fatalf("unexpected post html: %s", string(postHTML))
	}

	feedXML, err := RenderAtomFeedXML(meta, posts)
	if err != nil {
		t.Fatal(err)
	}
	var parsed atomFeed
	if err := xml.Unmarshal(feedXML, &parsed); err != nil {
		t.Fatalf("invalid Atom XML: %v\n%s", err, string(feedXML))
	}
	if len(parsed.Entries) != 1 || parsed.Entries[0].Link.Href != "https://afterglow.example.com/p/farewell-world" {
		t.Fatalf("unexpected feed entries: %+v", parsed.Entries)
	}
}
