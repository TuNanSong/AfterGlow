package memorial

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"html"
	"html/template"
	"regexp"
	"strings"
	"time"
)

type PostView struct {
	Slug                 string
	Title                string
	AuthorDisplayName    string
	ContentMarkdown      string
	Excerpt              string
	Tags                 []string
	PublishedUTC         string
	ExternalURLs         []string
	OwnerSignatureB64URL string
}

type SiteMeta struct {
	OwnerName              string
	OwnerPubFingerprintHex string
	BaseURL                string
	PreviewMode            bool
}

var (
	inlineCodeRe = regexp.MustCompile("`([^`]+)`")
	inlineBoldRe = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	inlineLinkRe = regexp.MustCompile(`\[([^\]]+)\]\((https://[^)\s]+)\)`)
)

// RenderSafeMarkdown converts plain Markdown into sanitized HTML.
// ALL input is HTML-escaped FIRST, guaranteeing zero raw HTML or script/XSS injection.
func RenderSafeMarkdown(md string) template.HTML {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var out strings.Builder
	var para []string
	inList := false

	formatInline := func(s string) string {
		esc := html.EscapeString(s)
		esc = inlineCodeRe.ReplaceAllString(esc, "<code>$1</code>")
		esc = inlineBoldRe.ReplaceAllString(esc, "<strong>$1</strong>")
		esc = inlineLinkRe.ReplaceAllString(esc, `<a href="$2" target="_blank" rel="noopener noreferrer">$1</a>`)
		return esc
	}
	flushPara := func() {
		if len(para) == 0 {
			return
		}
		out.WriteString("<p>")
		out.WriteString(strings.Join(para, "<br/>"))
		out.WriteString("</p>\n")
		para = nil
	}
	closeList := func() {
		if inList {
			out.WriteString("</ul>\n")
			inList = false
		}
	}

	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			flushPara()
			closeList()
			continue
		}
		switch {
		case line == "---" || line == "***":
			flushPara()
			closeList()
			out.WriteString("<hr/>\n")
		case strings.HasPrefix(line, "### "):
			flushPara()
			closeList()
			out.WriteString("<h3>" + formatInline(strings.TrimSpace(line[4:])) + "</h3>\n")
		case strings.HasPrefix(line, "## "):
			flushPara()
			closeList()
			out.WriteString("<h2>" + formatInline(strings.TrimSpace(line[3:])) + "</h2>\n")
		case strings.HasPrefix(line, "# "):
			flushPara()
			closeList()
			out.WriteString("<h1>" + formatInline(strings.TrimSpace(line[2:])) + "</h1>\n")
		case strings.HasPrefix(line, "> "):
			flushPara()
			closeList()
			out.WriteString("<blockquote>" + formatInline(strings.TrimSpace(line[2:])) + "</blockquote>\n")
		case strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* "):
			flushPara()
			if !inList {
				out.WriteString("<ul>\n")
				inList = true
			}
			out.WriteString("<li>" + formatInline(strings.TrimSpace(line[2:])) + "</li>\n")
		default:
			closeList()
			para = append(para, formatInline(line))
		}
	}
	flushPara()
	closeList()
	return template.HTML(out.String())
}

const baseCSS = `
:root {
  --bg: #f9f6f0;
  --paper: #fffefb;
  --paper-soft: #f3eee5;
  --ink: #14161f;
  --ink-soft: #373a46;
  --muted: #646875;
  --line: rgba(20, 22, 31, 0.09);
  --line-strong: rgba(20, 22, 31, 0.16);
  --accent: #8c4516;
  --accent-soft: #fbf2e8;
  --accent-border: #eed7be;
}
* { box-sizing: border-box; }
body {
  margin: 0;
  min-height: 100vh;
  background-color: var(--bg);
  background-image:
    radial-gradient(ellipse 76% 46% at 50% -10%, rgba(251, 214, 162, 0.36), transparent 72%),
    radial-gradient(ellipse 46% 32% at 86% 2%, rgba(196, 206, 252, 0.22), transparent 72%);
  background-size: 100% 620px;
  background-repeat: no-repeat;
  color: var(--ink);
  font-family: -apple-system, BlinkMacSystemFont, "SF Pro Text", "SF Pro Display", "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", sans-serif;
  line-height: 1.85;
  -webkit-font-smoothing: antialiased;
}
.preview-banner {
  background: rgba(20, 22, 31, 0.92);
  color: #f5efe5;
  font-size: 12.5px;
  text-align: center;
  padding: 9px 16px;
  letter-spacing: 0.01em;
}
.preview-banner strong {
  color: #f4d3a1;
  font-weight: 600;
}
.wrap {
  max-width: 680px;
  margin: 0 auto;
  padding: 36px 22px 88px;
}
.topbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 44px;
}
.topbar a.brand-link {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  text-decoration: none;
  color: var(--ink);
  font-weight: 600;
  font-size: 14px;
  letter-spacing: -0.015em;
}
.topbar a.brand-link:hover { opacity: 0.85; }
.wordmark {
  font-family: Georgia, "Times New Roman", serif;
  font-size: 18px;
  font-weight: 600;
  letter-spacing: -0.025em;
  color: var(--ink);
}
.wordmark-glow {
  background: linear-gradient(125deg, #2f5bea 0%, #7c6bf5 48%, #de7428 84%, #f59e0b 100%);
  -webkit-background-clip: text;
  -webkit-text-fill-color: transparent;
}
.pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  font-weight: 500;
  padding: 5px 12px;
  border-radius: 999px;
  background: rgba(255, 254, 251, 0.85);
  border: 1px solid var(--line-strong);
  color: var(--ink-soft);
  text-decoration: none;
  transition: border-color 160ms ease, background-color 160ms ease;
}
a.pill:hover {
  border-color: var(--ink);
  background: var(--paper);
}
.pill-warm {
  background: var(--accent-soft);
  border-color: var(--accent-border);
  color: var(--accent);
}
.hero {
  text-align: center;
  padding: 12px 16px 40px;
}
.hero-emblem {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  margin-bottom: 18px;
}
.hero h1 {
  margin: 0;
  font-family: "Songti SC", "STSong", "Noto Serif SC", "Source Han Serif SC", "PingFang SC", Georgia, serif;
  font-size: 30px;
  font-weight: 600;
  line-height: 1.32;
  letter-spacing: -0.01em;
  color: var(--ink);
}
.hero-rule {
  width: 36px;
  height: 1px;
  background: rgba(20, 22, 31, 0.18);
  margin: 16px auto;
}
.hero p {
  margin: 0 auto;
  max-width: 440px;
  font-size: 13.5px;
  line-height: 1.7;
  color: var(--muted);
}
.post-list {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.card {
  display: block;
  text-decoration: none;
  color: inherit;
  background: var(--paper);
  border: 1px solid var(--line);
  border-radius: 14px;
  padding: 26px 28px;
  box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.9), 0 14px 32px -26px rgba(20, 22, 31, 0.22);
  transition: transform 220ms cubic-bezier(0.22, 1, 0.36, 1), border-color 180ms ease, box-shadow 220ms ease;
}
a.card:hover {
  transform: translateY(-2px);
  border-color: var(--line-strong);
  box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.95), 0 22px 42px -28px rgba(20, 22, 31, 0.28);
}
.card-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  font-size: 12px;
  color: var(--muted);
  margin-bottom: 10px;
}
.card h2 {
  margin: 0;
  font-family: "Songti SC", "STSong", "Noto Serif SC", "Source Han Serif SC", "PingFang SC", Georgia, serif;
  font-size: 21px;
  font-weight: 600;
  line-height: 1.4;
  color: var(--ink);
}
.excerpt {
  margin: 10px 0 0;
  font-size: 14.5px;
  line-height: 1.8;
  color: var(--ink-soft);
}
.card-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-top: 18px;
  padding-top: 14px;
  border-top: 1px solid rgba(20, 22, 31, 0.06);
}
.read-more {
  font-size: 12.5px;
  font-weight: 500;
  color: var(--accent);
  white-space: nowrap;
}
.tags {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.tag {
  font-size: 11.5px;
  padding: 2px 9px;
  border-radius: 6px;
  background: var(--paper-soft);
  color: #5b544b;
}
.article-sheet {
  background: var(--paper);
  border: 1px solid var(--line);
  border-radius: 16px;
  padding: 36px 38px 40px;
  box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.9), 0 18px 40px -30px rgba(20, 22, 31, 0.22);
}
.article-head {
  padding-bottom: 22px;
  margin-bottom: 26px;
  border-bottom: 1px solid var(--line);
}
.article-head h1 {
  margin: 0;
  font-family: "Songti SC", "STSong", "Noto Serif SC", "Source Han Serif SC", "PingFang SC", Georgia, serif;
  font-size: 28px;
  font-weight: 600;
  line-height: 1.38;
}
.meta {
  font-size: 13px;
  color: var(--muted);
  display: flex;
  flex-wrap: wrap;
  gap: 6px 14px;
  margin-top: 12px;
}
.article-body h1 { font-size: 22px; font-weight: 600; margin: 28px 0 12px; }
.article-body h2 { font-size: 19px; font-weight: 600; margin: 26px 0 10px; }
.article-body h3 { font-size: 16.5px; font-weight: 600; margin: 22px 0 8px; }
.article-body p { margin: 0 0 16px; font-size: 15.5px; line-height: 1.9; color: #242630; }
.article-body blockquote {
  margin: 20px 0;
  padding: 12px 18px;
  border-left: 3px solid #c86d2d;
  background: var(--accent-soft);
  color: #4a3b31;
  border-radius: 0 10px 10px 0;
}
.article-body code {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 13.5px;
  background: var(--paper-soft);
  padding: 2px 6px;
  border-radius: 5px;
}
.article-body hr { border: 0; border-top: 1px solid var(--line); margin: 24px 0; }
.article-body ul { padding-left: 20px; margin: 0 0 16px; }
.article-body li { margin-bottom: 6px; font-size: 15.5px; color: #242630; }
.article-body a { color: var(--accent); word-break: break-all; }
.external-box {
  margin-top: 26px;
  padding-top: 18px;
  border-top: 1px solid var(--line);
  font-size: 13px;
  color: var(--muted);
}
.external-box a {
  display: inline-block;
  margin-top: 6px;
  margin-right: 12px;
  color: var(--accent);
  text-decoration: none;
  border-bottom: 1px solid var(--accent-border);
}
.footer {
  margin-top: 48px;
  text-align: center;
  font-size: 12px;
  color: var(--muted);
  line-height: 1.7;
}
.fp-details {
  display: inline-block;
  margin-top: 10px;
}
.fp-details summary {
  cursor: pointer;
  color: var(--muted);
  font-size: 11.5px;
  list-style: none;
}
.fp-details summary::-webkit-details-marker { display: none; }
.fp {
  display: inline-block;
  margin-top: 6px;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 11.5px;
  background: var(--paper-soft);
  padding: 3px 8px;
  border-radius: 6px;
  color: var(--ink-soft);
  word-break: break-all;
}
@media (max-width: 600px) {
  .wrap { padding: 24px 16px 64px; }
  .card { padding: 22px 20px; }
  .article-sheet { padding: 26px 20px 30px; }
  .hero h1 { font-size: 24px; }
}
`

const brandSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 120 120" width="28" height="28" style="border-radius:7px;flex-shrink:0;box-shadow:0 2px 8px rgba(23,25,35,0.07);"><defs><linearGradient id="mbTile" x1="0" y1="0" x2="0.85" y2="1"><stop offset="0%" stop-color="#FFFFFF"/><stop offset="100%" stop-color="#F6F7FB"/></linearGradient><linearGradient id="mbArch" x1="0.5" y1="0" x2="0.5" y2="1"><stop offset="0%" stop-color="#3B82F6"/><stop offset="38%" stop-color="#7C6BF5"/><stop offset="72%" stop-color="#F59E0B"/><stop offset="100%" stop-color="#FDA4AF"/></linearGradient><radialGradient id="mbSun" cx="50%" cy="88%" r="48%"><stop offset="0%" stop-color="#FFF7ED" stop-opacity="0.95"/><stop offset="46%" stop-color="#FDE68A" stop-opacity="0.58"/><stop offset="100%" stop-color="#F59E0B" stop-opacity="0"/></radialGradient></defs><rect x="1.5" y="1.5" width="117" height="117" rx="27" fill="url(#mbTile)" stroke="#E5E7EB" stroke-width="2.5"/><path d="M35 93 V54 A25 25 0 0 1 85 54 V93 Z" fill="url(#mbArch)"/><path d="M35 93 V54 A25 25 0 0 1 85 54 V93 Z" fill="url(#mbSun)"/><rect x="28" y="93" width="64" height="3.5" rx="1.75" fill="#E2E8F0"/></svg>`

const heroBrandSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 120 120" width="52" height="52" style="border-radius:14px;box-shadow:0 12px 28px -14px rgba(23,25,35,0.22);"><defs><linearGradient id="hbTile" x1="0" y1="0" x2="0.85" y2="1"><stop offset="0%" stop-color="#FFFFFF"/><stop offset="100%" stop-color="#F6F7FB"/></linearGradient><linearGradient id="hbArch" x1="0.5" y1="0" x2="0.5" y2="1"><stop offset="0%" stop-color="#3B82F6"/><stop offset="38%" stop-color="#7C6BF5"/><stop offset="72%" stop-color="#F59E0B"/><stop offset="100%" stop-color="#FDA4AF"/></linearGradient><radialGradient id="hbSun" cx="50%" cy="88%" r="48%"><stop offset="0%" stop-color="#FFF7ED" stop-opacity="0.95"/><stop offset="46%" stop-color="#FDE68A" stop-opacity="0.58"/><stop offset="100%" stop-color="#F59E0B" stop-opacity="0"/></radialGradient></defs><rect x="1.5" y="1.5" width="117" height="117" rx="27" fill="url(#hbTile)" stroke="#E5E7EB" stroke-width="2.5"/><path d="M35 93 V54 A25 25 0 0 1 85 54 V93 Z" fill="url(#hbArch)"/><path d="M35 93 V54 A25 25 0 0 1 85 54 V93 Z" fill="url(#hbSun)"/><rect x="28" y="93" width="64" height="3.5" rx="1.75" fill="#E2E8F0"/></svg>`

var indexTmpl = template.Must(template.New("memorial-index").Parse(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8"/>
<meta name="viewport" content="width=device-width, initial-scale=1"/>
<link rel="icon" type="image/svg+xml" href="/favicon.svg"/>
<link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png"/>
<title>{{.Meta.OwnerName}}的纪念页 · AfterGlow</title>
<link rel="alternate" type="application/atom+xml" title="AfterGlow Memorial Feed" href="/memorial/feed.xml"/>
<style>` + baseCSS + `</style>
</head>
<body>
{{if .Meta.PreviewMode}}
<div class="preview-banner"><strong>本人预览模式</strong> · 触发前对外完全隐藏，只有你能看到此页面</div>
{{end}}
<div class="wrap">
  <header class="topbar">
    <a class="brand-link" href="{{if .Meta.PreviewMode}}/api/v1/public-posts/memorial-preview{{else}}/memorial{{end}}">` + brandSVG + `<span class="wordmark">After<span class="wordmark-glow">Glow</span></span></a>
    {{if .Meta.PreviewMode}}
    <span class="pill pill-warm">仅本人预览</span>
    {{else}}
    <a class="pill" href="/memorial/feed.xml">RSS 订阅</a>
    {{end}}
  </header>
  <section class="hero">
    <div class="hero-emblem">` + heroBrandSVG + `</div>
    <h1>{{.Meta.OwnerName}}的纪念页</h1>
    <div class="hero-rule"></div>
    <p>生前留给世界与朋友的公开文字。私密信匣内容与此页面完全隔离。</p>
  </section>
  {{if .Posts}}
  <div class="post-list">
    {{range .Posts}}
    <a class="card" href="{{if $.Meta.PreviewMode}}/api/v1/public-posts/{{.Slug}}/preview{{else}}/p/{{.Slug}}{{end}}">
      <div class="card-top">
        <span>{{.AuthorDisplayName}}</span>
        <span>{{if .PublishedUTC}}{{.PublishedUTC}}{{else}}待触发后自动公开{{end}}</span>
      </div>
      <h2>{{.Title}}</h2>
      {{if .Excerpt}}<p class="excerpt">{{.Excerpt}}</p>{{end}}
      <div class="card-foot">
        <div class="tags">
          {{range .Tags}}<span class="tag">{{.}}</span>{{end}}
        </div>
        <span class="read-more">阅读全文 →</span>
      </div>
    </a>
    {{end}}
  </div>
  {{else}}
    <section class="card" style="text-align:center;">
      <h2>尚无已公开的文字</h2>
      <p class="excerpt" style="color:var(--muted);">这里只在触发正式发布后对外开放展示。</p>
    </section>
  {{end}}
  <footer class="footer">
    <div>由 AfterGlow 按主人生前意愿自动发布</div>
    {{if .Meta.OwnerPubFingerprintHex}}
    <details class="fp-details">
      <summary>校验来源指纹</summary>
      <div class="fp">{{.Meta.OwnerPubFingerprintHex}}</div>
    </details>
    {{end}}
  </footer>
</div>
</body>
</html>`))

var postTmpl = template.Must(template.New("memorial-post").Parse(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8"/>
<meta name="viewport" content="width=device-width, initial-scale=1"/>
<link rel="icon" type="image/svg+xml" href="/favicon.svg"/>
<link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png"/>
<title>{{.Post.Title}} · {{.Post.AuthorDisplayName}} · AfterGlow</title>
<style>` + baseCSS + `</style>
</head>
<body>
{{if .Meta.PreviewMode}}
<div class="preview-banner"><strong>本人预览模式</strong> · 仅登录态本人可见，触发前对外返回 404</div>
{{end}}
<div class="wrap">
  <header class="topbar">
    <a class="brand-link" href="{{if .Meta.PreviewMode}}/api/v1/public-posts/memorial-preview{{else}}/memorial{{end}}">` + brandSVG + `<span>← 返回纪念页</span></a>
    <span class="pill {{if .Meta.PreviewMode}}pill-warm{{end}}">{{if .Meta.PreviewMode}}单篇预览{{else}}公开信{{end}}</span>
  </header>
  <article class="article-sheet">
    <header class="article-head">
      <h1>{{.Post.Title}}</h1>
      <div class="meta">
        <span>署名：{{.Post.AuthorDisplayName}}</span>
        <span>{{if .Post.PublishedUTC}}发布于 {{.Post.PublishedUTC}}{{else}}待触发后自动公开{{end}}</span>
      </div>
      {{if .Post.Tags}}
      <div class="tags" style="margin-top:14px;">{{range .Post.Tags}}<span class="tag">{{.}}</span>{{end}}</div>
      {{end}}
    </header>
    <div class="article-body">
      {{.BodyHTML}}
    </div>
    {{if .Post.ExternalURLs}}
    <div class="external-box">
      <div><strong>外部公共网络存档</strong></div>
      {{range .Post.ExternalURLs}}
      <a href="{{.}}" target="_blank" rel="noopener noreferrer">{{.}}</a>
      {{end}}
    </div>
    {{end}}
  </article>
  <footer class="footer">
    <div>本公开信由 AfterGlow 按主人生前预设自动发布</div>
    {{if .Meta.OwnerPubFingerprintHex}}
    <details class="fp-details">
      <summary>校验来源指纹</summary>
      <div class="fp">{{.Meta.OwnerPubFingerprintHex}}</div>
    </details>
    {{end}}
  </footer>
</div>
</body>
</html>`))

func plainExcerpt(md string, maxRunes int) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var parts []string
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || line == "---" || line == "***" {
			continue
		}
		line = strings.TrimLeft(line, "#>* -")
		line = strings.TrimSpace(line)
		line = strings.ReplaceAll(line, "**", "")
		line = strings.ReplaceAll(line, "`", "")
		if line != "" {
			parts = append(parts, line)
		}
	}
	joined := strings.Join(parts, " ")
	runes := []rune(joined)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return joined
}

func RenderIndexHTML(meta SiteMeta, posts []PostView) ([]byte, error) {
	if meta.OwnerName == "" {
		meta.OwnerName = "AfterGlow"
	}
	prepared := make([]PostView, len(posts))
	for i, p := range posts {
		if p.Excerpt == "" {
			p.Excerpt = plainExcerpt(p.ContentMarkdown, 140)
		}
		prepared[i] = p
	}
	var buf bytes.Buffer
	if err := indexTmpl.Execute(&buf, struct {
		Meta  SiteMeta
		Posts []PostView
	}{Meta: meta, Posts: prepared}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func RenderPostHTML(meta SiteMeta, post PostView) ([]byte, error) {
	var buf bytes.Buffer
	if err := postTmpl.Execute(&buf, struct {
		Meta     SiteMeta
		Post     PostView
		BodyHTML template.HTML
	}{
		Meta:     meta,
		Post:     post,
		BodyHTML: RenderSafeMarkdown(post.ContentMarkdown),
	}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type atomFeed struct {
	XMLName xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	Title   string      `xml:"title"`
	ID      string      `xml:"id"`
	Updated string      `xml:"updated"`
	Link    []atomLink  `xml:"link"`
	Entries []atomEntry `xml:"entry"`
}

type atomLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr,omitempty"`
}

type atomEntry struct {
	Title   string   `xml:"title"`
	ID      string   `xml:"id"`
	Updated string   `xml:"updated"`
	Link    atomLink `xml:"link"`
	Author  struct {
		Name string `xml:"name"`
	} `xml:"author"`
	Summary string `xml:"summary"`
}

func RenderAtomFeedXML(meta SiteMeta, posts []PostView) ([]byte, error) {
	base := strings.TrimRight(meta.BaseURL, "/")
	if base == "" {
		base = "http://localhost:8080"
	}
	updated := time.Now().UTC().Format(time.RFC3339)
	if len(posts) > 0 && posts[0].PublishedUTC != "" {
		updated = posts[0].PublishedUTC
	}
	entries := make([]atomEntry, 0, len(posts))
	for _, p := range posts {
		e := atomEntry{
			Title:   p.Title,
			ID:      fmt.Sprintf("%s/p/%s", base, p.Slug),
			Updated: p.PublishedUTC,
			Link:    atomLink{Href: fmt.Sprintf("%s/p/%s", base, p.Slug)},
			Summary: p.ContentMarkdown,
		}
		e.Author.Name = p.AuthorDisplayName
		entries = append(entries, e)
	}
	title := "Afterglow Public Memorial"
	if meta.OwnerName != "" {
		title = meta.OwnerName + " · Afterglow Public Memorial"
	}
	feed := atomFeed{
		Title:   title,
		ID:      base + "/memorial",
		Updated: updated,
		Link: []atomLink{
			{Href: base + "/memorial/feed.xml", Rel: "self"},
			{Href: base + "/memorial", Rel: "alternate"},
		},
		Entries: entries,
	}
	raw, err := xml.MarshalIndent(feed, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), raw...), nil
}
