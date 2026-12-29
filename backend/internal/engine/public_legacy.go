package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/store"
	"github.com/google/uuid"
)

const (
	PublicPostStatusDraft     = "DRAFT"
	PublicPostStatusScheduled = "SCHEDULED"
	PublicPostStatusPublished = "PUBLISHED"
	PublicPostStatusRevoked   = "REVOKED"

	PublishTargetGitHubGist    = "GITHUB_GIST"
	PublishTargetTelegraph     = "TELEGRAPH"
	PublishTargetCustomWebhook = "CUSTOM_WEBHOOK"

	PublishJobPending        = "PENDING"
	PublishJobInFlight       = "IN_FLIGHT"
	PublishJobPublished      = "PUBLISHED"
	PublishJobFailedRetrying = "FAILED_RETRYING"
	PublishJobDeadLetter     = "DEAD_LETTER"
	PublishJobCancelled      = "CANCELLED"

	maxPublicPostMarkdownBytes = 256 * 1024
	publishJobLeaseDuration    = 3 * time.Minute
	maxPublishRetryWindow      = 14 * 24 * time.Hour
	maxPublishResponseBytes    = 65536
)

var (
	ErrInvalidPublicPost     = errors.New("engine: invalid public legacy post parameters")
	ErrPublicPostNotFound    = errors.New("engine: public legacy post not found")
	ErrInvalidPublishTarget  = errors.New("engine: invalid external publish target configuration")
	ErrPublishTargetMissing  = errors.New("engine: external publish target not found")
	ErrPublishTargetDisabled = errors.New("engine: external publish target disabled")
	ErrPublishTargetBusy     = errors.New("engine: prior publication still in flight")

	publicSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}[a-z0-9]$`)
)

type PublicLegacyPost struct {
	ID                   string   `json:"id"`
	Slug                 string   `json:"slug"`
	Title                string   `json:"title"`
	AuthorDisplayName    string   `json:"author_display_name"`
	ContentMarkdown      string   `json:"content_markdown"`
	Tags                 []string `json:"tags"`
	PublishOnRelease     bool     `json:"publish_on_release"`
	Status               string   `json:"status"`
	PublishedReleaseID   string   `json:"published_release_id"`
	PublishedUTC         string   `json:"published_utc"`
	OwnerSignatureB64URL string   `json:"owner_signature_b64url"`
	ExternalURLs         []string `json:"external_urls,omitempty"`
	CreatedUTC           string   `json:"created_utc"`
	UpdatedUTC           string   `json:"updated_utc"`
}

type PublicPublishTarget struct {
	ID            string          `json:"id"`
	Label         string          `json:"label"`
	Kind          string          `json:"kind"`
	EndpointURL   string          `json:"endpoint_url"`
	TargetMasked  string          `json:"target_masked"`
	HasToken      bool            `json:"has_token"`
	Config        json.RawMessage `json:"config"`
	Enabled       bool            `json:"enabled"`
	LastTestedUTC string          `json:"last_tested_utc"`
	LastStatus    string          `json:"last_status"`
	LastError     string          `json:"last_error"`
	CreatedUTC    string          `json:"created_utc"`
	UpdatedUTC    string          `json:"updated_utc"`
}

type PublicPublishJob struct {
	ID           string `json:"id"`
	StateEpoch   int64  `json:"state_epoch"`
	ReleaseID    string `json:"release_id"`
	PostID       string `json:"post_id"`
	PostSlug     string `json:"post_slug,omitempty"`
	PostTitle    string `json:"post_title,omitempty"`
	TargetID     string `json:"target_id"`
	TargetLabel  string `json:"target_label,omitempty"`
	TargetKind   string `json:"target_kind,omitempty"`
	Status       string `json:"status"`
	AttemptCount int64  `json:"attempt_count"`
	NextRetryUTC string `json:"next_retry_utc"`
	ExternalURL  string `json:"external_url"`
	PublishedUTC string `json:"published_utc"`
	LastError    string `json:"last_error"`
	CreatedUTC   string `json:"created_utc"`
	UpdatedUTC   string `json:"updated_utc"`
}

type PublishRequest struct {
	JobID       string
	ReleaseID   string
	TargetKind  string
	EndpointURL string
	AccessToken string
	Config      map[string]any
	Post        PublicLegacyPost
	Timestamp   int64
}

type PublishResult struct {
	HTTPStatus  int
	ExternalURL string
	Message     string
}

type PublicPublisher interface {
	Publish(ctx context.Context, req PublishRequest) (*PublishResult, error)
}

type HTTPPublicPublisher struct {
	Client        *http.Client
	AllowInsecure bool
}

func NewHTTPPublicPublisher(allowInsecure bool) *HTTPPublicPublisher {
	return &HTTPPublicPublisher{
		Client:        newSSRFSafeHTTPClient(allowInsecure, 15*time.Second),
		AllowInsecure: allowInsecure,
	}
}

func (e *Engine) SetPublicPublisher(p PublicPublisher) {
	if p != nil {
		e.publicPublisher = p
	}
}

func NormalizePublishTargetKind(raw string) (string, bool) {
	k := strings.ToUpper(strings.TrimSpace(raw))
	switch k {
	case PublishTargetGitHubGist, PublishTargetTelegraph, PublishTargetCustomWebhook:
		return k, true
	default:
		return "", false
	}
}

func NormalizePublicSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 60 {
			break
		}
	}
	res := strings.Trim(b.String(), "-")
	if len(res) < 3 {
		res = "letter-" + uuid.NewString()[:8]
	}
	return res
}

func (p *HTTPPublicPublisher) Publish(ctx context.Context, req PublishRequest) (*PublishResult, error) {
	switch req.TargetKind {
	case PublishTargetGitHubGist:
		return p.publishGitHubGist(ctx, req)
	case PublishTargetTelegraph:
		return p.publishTelegraph(ctx, req)
	case PublishTargetCustomWebhook:
		return p.publishCustomWebhook(ctx, req)
	default:
		return nil, ErrInvalidPublishTarget
	}
}

func sanitizeExternalResultURL(raw string, allowHTTP bool) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "https" || (allowHTTP && scheme == "http") {
		return u.String()
	}
	return ""
}

func (p *HTTPPublicPublisher) publishGitHubGist(ctx context.Context, req PublishRequest) (*PublishResult, error) {
	apiURL := strings.TrimSpace(req.EndpointURL)
	if apiURL == "" {
		apiURL = "https://api.github.com/gists"
	}
	if err := ValidateWebhookURL(apiURL, p.AllowInsecure); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.AccessToken) == "" {
		return nil, errors.New("GitHub Gist 发布需要 Personal Access Token（需具备 gist 权限）")
	}
	isPublic := true
	if v, ok := req.Config["public"].(bool); ok {
		isPublic = v
	}
	filename := req.Post.Slug + ".md"
	fullMarkdown := fmt.Sprintf("# %s\n\n> Author: %s | Published UTC: %s | Afterglow Memorial\n\n%s\n",
		req.Post.Title, req.Post.AuthorDisplayName, req.Post.PublishedUTC, req.Post.ContentMarkdown)
	payload, _ := json.Marshal(map[string]any{
		"description": fmt.Sprintf("[Afterglow] %s", req.Post.Title),
		"public":      isPublic,
		"files": map[string]any{
			filename: map[string]any{
				"content": fullMarkdown,
			},
		},
	})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json; charset=utf-8")
	httpReq.Header.Set("Accept", "application/vnd.github+json")
	httpReq.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	httpReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(req.AccessToken))
	httpReq.Header.Set("User-Agent", "Afterglow-Publisher/0.3")

	resp, err := p.Client.Do(httpReq)
	if err != nil {
		return nil, sanitizeOutboundHTTPError(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxPublishResponseBytes))
	res := &PublishResult{HTTPStatus: resp.StatusCode}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return res, fmt.Errorf("GitHub Gist API 返回 HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		HTMLURL string `json:"html_url"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return res, errors.New("GitHub Gist 响应格式无效")
	}
	safeURL := sanitizeExternalResultURL(parsed.HTMLURL, p.AllowInsecure)
	if safeURL == "" {
		return res, errors.New("GitHub Gist 响应缺少有效的 HTTPS html_url")
	}
	res.ExternalURL = safeURL
	res.Message = "已发布至 GitHub Gist"
	return res, nil
}

func markdownToTelegraphNodes(md string) []map[string]any {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	nodes := make([]map[string]any, 0, len(lines))
	var para []string
	flushPara := func() {
		if len(para) == 0 {
			return
		}
		text := strings.TrimSpace(strings.Join(para, "\n"))
		para = nil
		if text != "" {
			nodes = append(nodes, map[string]any{
				"tag":      "p",
				"children": []any{text},
			})
		}
	}
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			flushPara()
			continue
		}
		switch {
		case strings.HasPrefix(line, "### "):
			flushPara()
			nodes = append(nodes, map[string]any{"tag": "h4", "children": []any{strings.TrimSpace(line[4:])}})
		case strings.HasPrefix(line, "## "):
			flushPara()
			nodes = append(nodes, map[string]any{"tag": "h3", "children": []any{strings.TrimSpace(line[3:])}})
		case strings.HasPrefix(line, "# "):
			flushPara()
			nodes = append(nodes, map[string]any{"tag": "h3", "children": []any{strings.TrimSpace(line[2:])}})
		case strings.HasPrefix(line, "> "):
			flushPara()
			nodes = append(nodes, map[string]any{"tag": "blockquote", "children": []any{strings.TrimSpace(line[2:])}})
		default:
			para = append(para, line)
		}
	}
	flushPara()
	if len(nodes) == 0 {
		nodes = append(nodes, map[string]any{"tag": "p", "children": []any{"(空正文)"}})
	}
	return nodes
}

func (p *HTTPPublicPublisher) publishTelegraph(ctx context.Context, req PublishRequest) (*PublishResult, error) {
	apiURL := strings.TrimSpace(req.EndpointURL)
	if apiURL == "" {
		apiURL = "https://api.telegra.ph/createPage"
	}
	if err := ValidateWebhookURL(apiURL, p.AllowInsecure); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.AccessToken) == "" {
		return nil, errors.New("Telegraph 发布需要 access_token")
	}
	author := req.Post.AuthorDisplayName
	if author == "" {
		author = "Afterglow"
	}
	payload, _ := json.Marshal(map[string]any{
		"access_token":   strings.TrimSpace(req.AccessToken),
		"title":          TruncateUTF8Bytes(req.Post.Title, 200),
		"author_name":    TruncateUTF8Bytes(author, 100),
		"content":        markdownToTelegraphNodes(req.Post.ContentMarkdown),
		"return_content": false,
	})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json; charset=utf-8")
	httpReq.Header.Set("User-Agent", "Afterglow-Publisher/0.3")

	resp, err := p.Client.Do(httpReq)
	if err != nil {
		return nil, sanitizeOutboundHTTPError(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxPublishResponseBytes))
	res := &PublishResult{HTTPStatus: resp.StatusCode}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return res, fmt.Errorf("Telegraph API 返回 HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		OK     bool   `json:"ok"`
		Error  string `json:"error"`
		Result struct {
			URL string `json:"url"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || !parsed.OK {
		return res, fmt.Errorf("Telegraph 发布失败: %s", parsed.Error)
	}
	safeURL := sanitizeExternalResultURL(parsed.Result.URL, p.AllowInsecure)
	if safeURL == "" {
		return res, errors.New("Telegraph 响应缺少有效的 HTTPS 文章链接")
	}
	res.ExternalURL = safeURL
	res.Message = "已发布至 Telegraph"
	return res, nil
}

func (p *HTTPPublicPublisher) publishCustomWebhook(ctx context.Context, req PublishRequest) (*PublishResult, error) {
	apiURL := strings.TrimSpace(req.EndpointURL)
	if apiURL == "" {
		return nil, ErrInvalidPublishTarget
	}
	if err := ValidateWebhookURL(apiURL, p.AllowInsecure); err != nil {
		return nil, err
	}
	payload, _ := json.Marshal(map[string]any{
		"source":        "afterglow",
		"event":         "PUBLIC_LEGACY_PUBLISHED",
		"job_id":        req.JobID,
		"release_id":    req.ReleaseID,
		"published_utc": req.Post.PublishedUTC,
		"post": map[string]any{
			"id":                  req.Post.ID,
			"slug":                req.Post.Slug,
			"title":               req.Post.Title,
			"author_display_name": req.Post.AuthorDisplayName,
			"content_markdown":    req.Post.ContentMarkdown,
			"tags":                req.Post.Tags,
		},
	})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json; charset=utf-8")
	httpReq.Header.Set("User-Agent", "Afterglow-Publisher/0.3")
	httpReq.Header.Set("X-Afterglow-Event", "PUBLIC_LEGACY_PUBLISHED")
	httpReq.Header.Set("X-Afterglow-Delivery-ID", req.JobID)
	httpReq.Header.Set("X-Afterglow-Timestamp", fmt.Sprintf("%d", req.Timestamp))
	if tok := strings.TrimSpace(req.AccessToken); tok != "" {
		httpReq.Header.Set("X-Afterglow-Signature-256", SignWebhookPayload(tok, req.Timestamp, payload))
	}

	resp, err := p.Client.Do(httpReq)
	if err != nil {
		return nil, sanitizeOutboundHTTPError(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxPublishResponseBytes))
	res := &PublishResult{HTTPStatus: resp.StatusCode}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return res, fmt.Errorf("自定义发布 Webhook 返回 HTTP %d", resp.StatusCode)
	}
	var parsed map[string]any
	if json.Unmarshal(body, &parsed) == nil && parsed != nil {
		for _, k := range []string{"url", "external_url", "html_url"} {
			if u, ok := parsed[k].(string); ok {
				if safe := sanitizeExternalResultURL(u, p.AllowInsecure); safe != "" {
					res.ExternalURL = safe
					break
				}
			}
		}
	}
	res.Message = "已推送至自定义发布 Webhook"
	return res, nil
}

type UpsertPublicPostParams struct {
	ID                   string
	Slug                 string
	Title                string
	AuthorDisplayName    string
	ContentMarkdown      string
	Tags                 []string
	PublishOnRelease     bool
	Status               string // DRAFT | SCHEDULED
	OwnerSignatureB64URL string
}

func (e *Engine) UpsertPublicPost(ctx context.Context, p UpsertPublicPostParams, actorID string) (*PublicLegacyPost, error) {
	title := TruncateUTF8Bytes(strings.TrimSpace(p.Title), 200)
	content := strings.TrimSpace(p.ContentMarkdown)
	if title == "" || content == "" || len(content) > maxPublicPostMarkdownBytes {
		return nil, ErrInvalidPublicPost
	}
	slug := strings.ToLower(strings.TrimSpace(p.Slug))
	if slug == "" {
		slug = NormalizePublicSlug(title)
	}
	if !publicSlugRe.MatchString(slug) {
		return nil, fmt.Errorf("%w: slug 仅支持 3~64 位小写字母、数字和短横线", ErrInvalidPublicPost)
	}
	status := strings.ToUpper(strings.TrimSpace(p.Status))
	if status == "" {
		if p.PublishOnRelease {
			status = PublicPostStatusScheduled
		} else {
			status = PublicPostStatusDraft
		}
	}
	if status != PublicPostStatusDraft && status != PublicPostStatusScheduled {
		return nil, fmt.Errorf("%w: 保存时状态仅允许 DRAFT 或 SCHEDULED（正式发布由系统触发）", ErrInvalidPublicPost)
	}
	// Keep publish_on_release strictly synchronized with status (SCHEDULED <=> publish_on_release=true).
	effectivePublishOnRelease := status == PublicPostStatusScheduled
	pubOnRel := 0
	if effectivePublishOnRelease {
		pubOnRel = 1
	}
	cleanTags := make([]string, 0, len(p.Tags))
	for _, t := range p.Tags {
		t = TruncateUTF8Bytes(strings.TrimSpace(t), 32)
		if t != "" && len(cleanTags) < 12 {
			cleanTags = append(cleanTags, t)
		}
	}
	tagsRaw, _ := json.Marshal(cleanTags)

	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	id := strings.TrimSpace(p.ID)
	if id == "" {
		id = uuid.NewString()
	}

	var out *PublicLegacyPost
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		author := TruncateUTF8Bytes(strings.TrimSpace(p.AuthorDisplayName), 80)
		if author == "" {
			_, ownerName, _ := loadOwnerEmailTx(ctx, tx)
			author = ownerName
		}

		var existingStatus, createdUTC string
		prevErr := tx.QueryRowContext(ctx, `SELECT status, created_utc FROM public_legacy_posts WHERE id = ?`, id).Scan(&existingStatus, &createdUTC)
		if prevErr == nil {
			if existingStatus == PublicPostStatusPublished || existingStatus == PublicPostStatusRevoked {
				return fmt.Errorf("%w: 已公开发布或已撤销的遗言不可直接覆盖或复活", ErrInvalidPublicPost)
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE public_legacy_posts
				SET slug = ?, title = ?, author_display_name = ?, content_markdown = ?, tags_json = ?,
				    publish_on_release = ?, status = ?, owner_signature_b64url = ?, updated_utc = ?
				WHERE id = ?
			`, slug, title, author, content, string(tagsRaw), pubOnRel, status, strings.TrimSpace(p.OwnerSignatureB64URL), nowStr, id); err != nil {
				return err
			}
		} else if errors.Is(prevErr, sql.ErrNoRows) {
			createdUTC = nowStr
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO public_legacy_posts (
					id, slug, title, author_display_name, content_markdown, tags_json,
					publish_on_release, status, owner_signature_b64url, created_utc, updated_utc
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			`, id, slug, title, author, content, string(tagsRaw), pubOnRel, status, strings.TrimSpace(p.OwnerSignatureB64URL), nowStr, nowStr); err != nil {
				return err
			}
		} else {
			return prevErr
		}

		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, "PUBLIC_LEGACY_POST_SAVED", "OWNER", actorID, map[string]any{
			"post_id":            id,
			"slug":               slug,
			"status":             status,
			"publish_on_release": p.PublishOnRelease,
		}, now); err != nil {
			return err
		}
		out = &PublicLegacyPost{
			ID:                   id,
			Slug:                 slug,
			Title:                title,
			AuthorDisplayName:    author,
			ContentMarkdown:      content,
			Tags:                 cleanTags,
			PublishOnRelease:     effectivePublishOnRelease,
			Status:               status,
			OwnerSignatureB64URL: strings.TrimSpace(p.OwnerSignatureB64URL),
			CreatedUTC:           createdUTC,
			UpdatedUTC:           nowStr,
		}
		return nil
	})
	return out, err
}

func (e *Engine) ListPublicPosts(ctx context.Context, publishedOnly bool) ([]PublicLegacyPost, error) {
	query := `
		SELECT id, slug, title, author_display_name, content_markdown, tags_json,
		       publish_on_release, status, published_release_id, published_utc,
		       owner_signature_b64url, created_utc, updated_utc
		FROM public_legacy_posts
	`
	if publishedOnly {
		query += ` WHERE status = 'PUBLISHED' ORDER BY published_utc DESC, created_utc DESC`
	} else {
		query += ` WHERE status != 'REVOKED' ORDER BY updated_utc DESC`
	}
	rows, err := e.store.DB().QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]PublicLegacyPost, 0)
	for rows.Next() {
		var p PublicLegacyPost
		var tagsRaw string
		var pubOnRel int
		if err := rows.Scan(&p.ID, &p.Slug, &p.Title, &p.AuthorDisplayName, &p.ContentMarkdown, &tagsRaw,
			&pubOnRel, &p.Status, &p.PublishedReleaseID, &p.PublishedUTC,
			&p.OwnerSignatureB64URL, &p.CreatedUTC, &p.UpdatedUTC); err != nil {
			return nil, err
		}
		p.PublishOnRelease = pubOnRel != 0
		_ = json.Unmarshal([]byte(tagsRaw), &p.Tags)
		if p.Tags == nil {
			p.Tags = []string{}
		}
		list = append(list, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Attach external URLs for published posts
	for i := range list {
		if list[i].Status != PublicPostStatusPublished {
			continue
		}
		uRows, uErr := e.store.DB().QueryContext(ctx, `
			SELECT external_url FROM public_publish_jobs
			WHERE post_id = ? AND status = 'PUBLISHED' AND external_url != ''
			ORDER BY published_utc DESC
		`, list[i].ID)
		if uErr == nil {
			for uRows.Next() {
				var u string
				if uRows.Scan(&u) == nil && u != "" {
					list[i].ExternalURLs = append(list[i].ExternalURLs, u)
				}
			}
			uRows.Close()
		}
	}
	return list, nil
}

func (e *Engine) GetPublishedPublicPostBySlug(ctx context.Context, slug string) (*PublicLegacyPost, error) {
	var p PublicLegacyPost
	var tagsRaw string
	var pubOnRel int
	err := e.store.DB().QueryRowContext(ctx, `
		SELECT id, slug, title, author_display_name, content_markdown, tags_json,
		       publish_on_release, status, published_release_id, published_utc,
		       owner_signature_b64url, created_utc, updated_utc
		FROM public_legacy_posts
		WHERE slug = ? AND status = 'PUBLISHED'
	`, strings.ToLower(strings.TrimSpace(slug))).Scan(
		&p.ID, &p.Slug, &p.Title, &p.AuthorDisplayName, &p.ContentMarkdown, &tagsRaw,
		&pubOnRel, &p.Status, &p.PublishedReleaseID, &p.PublishedUTC,
		&p.OwnerSignatureB64URL, &p.CreatedUTC, &p.UpdatedUTC,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPublicPostNotFound
	}
	if err != nil {
		return nil, err
	}
	p.PublishOnRelease = pubOnRel != 0
	_ = json.Unmarshal([]byte(tagsRaw), &p.Tags)
	if p.Tags == nil {
		p.Tags = []string{}
	}
	uRows, uErr := e.store.DB().QueryContext(ctx, `
		SELECT external_url FROM public_publish_jobs
		WHERE post_id = ? AND status = 'PUBLISHED' AND external_url != ''
		ORDER BY published_utc DESC
	`, p.ID)
	if uErr == nil {
		for uRows.Next() {
			var u string
			if uRows.Scan(&u) == nil && u != "" {
				p.ExternalURLs = append(p.ExternalURLs, u)
			}
		}
		uRows.Close()
	}
	return &p, nil
}

func (e *Engine) DeletePublicPost(ctx context.Context, id, actorID string) error {
	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	return e.store.WithTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE public_legacy_posts SET status = 'REVOKED', updated_utc = ? WHERE id = ? AND status != 'REVOKED'
		`, nowStr, id)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff == 0 {
			return ErrPublicPostNotFound
		}
		_, _ = tx.ExecContext(ctx, `
			UPDATE public_publish_jobs SET status = 'CANCELLED', last_error = 'post revoked by owner', updated_utc = ?
			WHERE post_id = ? AND status IN ('PENDING','FAILED_RETRYING','IN_FLIGHT')
		`, nowStr, id)
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		_, err = store.AppendAuditTx(ctx, tx, ps.StateEpoch, "PUBLIC_LEGACY_POST_REVOKED", "OWNER", actorID, map[string]any{
			"post_id": id,
		}, now)
		return err
	})
}

type CreatePublishTargetParams struct {
	Label         string
	Kind          string
	EndpointURL   string
	AccessToken   string
	Config        map[string]any
	Enabled       bool
	AllowInsecure bool
}

type UpdatePublishTargetParams struct {
	Label         *string
	EndpointURL   *string
	AccessToken   *string
	Config        map[string]any
	Enabled       *bool
	AllowInsecure bool
}

func validatePublishTargetInputs(kind, endpointURL, accessToken string, allowInsecure bool) error {
	ep := strings.TrimSpace(endpointURL)
	tok := strings.TrimSpace(accessToken)
	switch kind {
	case PublishTargetGitHubGist:
		if tok == "" {
			return fmt.Errorf("%w: GitHub Gist 需要提供具备 gist 权限的 Token", ErrInvalidPublishTarget)
		}
		if ep != "" {
			return ValidateWebhookURL(ep, allowInsecure)
		}
		return nil
	case PublishTargetTelegraph:
		if tok == "" {
			return fmt.Errorf("%w: Telegraph 需要提供 access_token", ErrInvalidPublishTarget)
		}
		if ep != "" {
			return ValidateWebhookURL(ep, allowInsecure)
		}
		return nil
	case PublishTargetCustomWebhook:
		if ep == "" {
			return fmt.Errorf("%w: 自定义发布 Webhook 需要提供目标 URL", ErrInvalidPublishTarget)
		}
		return ValidateWebhookURL(ep, allowInsecure)
	default:
		return ErrInvalidPublishTarget
	}
}

func (e *Engine) CreatePublishTarget(ctx context.Context, p CreatePublishTargetParams, actorID string) (*PublicPublishTarget, error) {
	label := TruncateUTF8Bytes(strings.TrimSpace(p.Label), 120)
	kind, ok := NormalizePublishTargetKind(p.Kind)
	if !ok || label == "" {
		return nil, ErrInvalidPublishTarget
	}
	ep := strings.TrimSpace(p.EndpointURL)
	tok := strings.TrimSpace(p.AccessToken)
	if err := validatePublishTargetInputs(kind, ep, tok, p.AllowInsecure); err != nil {
		return nil, err
	}
	cfgMap := p.Config
	if cfgMap == nil {
		cfgMap = map[string]any{}
	}
	cfgRaw, err := json.Marshal(cfgMap)
	if err != nil || len(cfgRaw) > 4096 {
		return nil, ErrInvalidPublishTarget
	}
	id := uuid.NewString()
	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	en := 0
	if p.Enabled {
		en = 1
	}

	err = e.store.WithTx(ctx, func(tx *sql.Tx) error {
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO public_publish_targets (
				id, label, kind, endpoint_url, access_token, config_json, enabled, created_utc, updated_utc
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, id, label, kind, ep, tok, string(cfgRaw), en, nowStr, nowStr); err != nil {
			return err
		}
		_, err = store.AppendAuditTx(ctx, tx, ps.StateEpoch, "PUBLISH_TARGET_CREATED", "OWNER", actorID, map[string]any{
			"target_id": id,
			"kind":      kind,
		}, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &PublicPublishTarget{
		ID:           id,
		Label:        label,
		Kind:         kind,
		EndpointURL:  MaskNotificationTarget(kind, ep, ""),
		TargetMasked: MaskNotificationTarget(kind, ep, tok),
		HasToken:     tok != "",
		Config:       json.RawMessage(cfgRaw),
		Enabled:      p.Enabled,
		CreatedUTC:   nowStr,
		UpdatedUTC:   nowStr,
	}, nil
}

func (e *Engine) ListPublishTargets(ctx context.Context) ([]PublicPublishTarget, error) {
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT id, label, kind, endpoint_url, access_token, config_json, enabled,
		       last_tested_utc, last_status, last_error, created_utc, updated_utc
		FROM public_publish_targets ORDER BY created_utc DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]PublicPublishTarget, 0)
	for rows.Next() {
		var t PublicPublishTarget
		var ep, tok, cfg string
		var en int
		if err := rows.Scan(&t.ID, &t.Label, &t.Kind, &ep, &tok, &cfg, &en,
			&t.LastTestedUTC, &t.LastStatus, &t.LastError, &t.CreatedUTC, &t.UpdatedUTC); err != nil {
			return nil, err
		}
		t.Enabled = en != 0
		t.HasToken = tok != ""
		t.EndpointURL = MaskNotificationTarget(t.Kind, ep, "")
		t.TargetMasked = MaskNotificationTarget(t.Kind, ep, tok)
		if cfg == "" {
			cfg = "{}"
		}
		t.Config = json.RawMessage(cfg)
		list = append(list, t)
	}
	return list, rows.Err()
}

func (e *Engine) UpdatePublishTarget(ctx context.Context, id string, p UpdatePublishTargetParams, actorID string) (*PublicPublishTarget, error) {
	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	var out *PublicPublishTarget
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		var label, kind, ep, tok, cfg, lastTested, lastStatus, lastErr, created string
		var en int
		err := tx.QueryRowContext(ctx, `
			SELECT label, kind, endpoint_url, access_token, config_json, enabled,
			       last_tested_utc, last_status, last_error, created_utc
			FROM public_publish_targets WHERE id = ?
		`, id).Scan(&label, &kind, &ep, &tok, &cfg, &en, &lastTested, &lastStatus, &lastErr, &created)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrPublishTargetMissing
		}
		if err != nil {
			return err
		}
		if p.Label != nil && strings.TrimSpace(*p.Label) != "" {
			label = TruncateUTF8Bytes(strings.TrimSpace(*p.Label), 120)
		}
		configChanged := false
		if p.EndpointURL != nil && strings.TrimSpace(*p.EndpointURL) != ep {
			ep = strings.TrimSpace(*p.EndpointURL)
			configChanged = true
		}
		if p.AccessToken != nil && strings.TrimSpace(*p.AccessToken) != tok {
			tok = strings.TrimSpace(*p.AccessToken)
			configChanged = true
		}
		if p.Config != nil {
			raw, mErr := json.Marshal(p.Config)
			if mErr != nil || len(raw) > 4096 {
				return ErrInvalidPublishTarget
			}
			if string(raw) != cfg {
				cfg = string(raw)
				configChanged = true
			}
		}
		previouslyEnabled := en
		if p.Enabled != nil {
			newEn := 0
			if *p.Enabled {
				newEn = 1
			}
			if newEn != en {
				en = newEn
				configChanged = true
			}
		}
		if err := validatePublishTargetInputs(kind, ep, tok, p.AllowInsecure); err != nil {
			return err
		}
		if configChanged {
			lastTested, lastStatus, lastErr = "", "", ""
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE public_publish_targets
			SET label = ?, endpoint_url = ?, access_token = ?, config_json = ?, enabled = ?,
			    last_tested_utc = ?, last_status = ?, last_error = ?, updated_utc = ?
			WHERE id = ?
		`, label, ep, tok, cfg, en, lastTested, lastStatus, lastErr, nowStr, id); err != nil {
			return err
		}
		if en != previouslyEnabled {
			// Disable cancels unsent work in the same transaction. Do not re-enable
			// until a worker has recorded any late receipt (or its lease expires).
			if en != 0 {
				var inFlight bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public_publish_jobs WHERE target_id = ? AND status = 'IN_FLIGHT')`, id).Scan(&inFlight); err != nil {
					return err
				}
				if inFlight {
					return ErrPublishTargetBusy
				}
			}
			// Also clear pending jobs on a platform disabled by an earlier release.
			if _, err := tx.ExecContext(ctx, `
				UPDATE public_publish_jobs SET status = 'CANCELLED', last_error = '', updated_utc = ?
				WHERE target_id = ? AND status IN ('PENDING','FAILED_RETRYING')`, nowStr, id); err != nil {
				return err
			}
		}
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, "PUBLISH_TARGET_UPDATED", "OWNER", actorID, map[string]any{
			"target_id": id, "enabled": en != 0,
		}, now); err != nil {
			return err
		}
		out = &PublicPublishTarget{
			ID:            id,
			Label:         label,
			Kind:          kind,
			EndpointURL:   MaskNotificationTarget(kind, ep, ""),
			TargetMasked:  MaskNotificationTarget(kind, ep, tok),
			HasToken:      tok != "",
			Config:        json.RawMessage(cfg),
			Enabled:       en != 0,
			LastTestedUTC: lastTested,
			LastStatus:    lastStatus,
			LastError:     lastErr,
			CreatedUTC:    created,
			UpdatedUTC:    nowStr,
		}
		return nil
	})
	return out, err
}

func (e *Engine) DeletePublishTarget(ctx context.Context, id, actorID string) error {
	now := e.clock.Now().UTC()
	return e.store.WithTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM public_publish_targets WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff == 0 {
			return ErrPublishTargetMissing
		}
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		_, err = store.AppendAuditTx(ctx, tx, ps.StateEpoch, "PUBLISH_TARGET_DELETED", "OWNER", actorID, map[string]any{
			"target_id": id,
		}, now)
		return err
	})
}

func (e *Engine) TestPublishTarget(ctx context.Context, id, actorID string) (*PublishResult, error) {
	var label, kind, ep, tok, cfg string
	var enabled int
	err := e.store.DB().QueryRowContext(ctx, `
		SELECT label, kind, endpoint_url, access_token, config_json, enabled FROM public_publish_targets WHERE id = ?
	`, id).Scan(&label, &kind, &ep, &tok, &cfg, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPublishTargetMissing
	}
	if err != nil {
		return nil, err
	}
	if enabled == 0 {
		return nil, ErrPublishTargetDisabled
	}
	cfgMap := map[string]any{}
	_ = json.Unmarshal([]byte(cfg), &cfgMap)
	// For Gist test pings, default to secret gist unless user explicitly forced public.
	if kind == PublishTargetGitHubGist {
		cfgMap["public"] = false
	}
	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	res, pubErr := e.publicPublisher.Publish(ctx, PublishRequest{
		JobID:       "test-" + uuid.NewString(),
		ReleaseID:   "test-ping",
		TargetKind:  kind,
		EndpointURL: ep,
		AccessToken: tok,
		Config:      cfgMap,
		Post: PublicLegacyPost{
			ID:                "test-post",
			Slug:              "afterglow-connectivity-test",
			Title:             fmt.Sprintf("Afterglow 发布通道连通性测试（%s）", label),
			AuthorDisplayName: "Afterglow Connectivity Test",
			ContentMarkdown:   fmt.Sprintf("这是一条用于验证外部自动发布目标连通性的测试记录（UTC %s）。可随时删除。", nowStr),
			Tags:              []string{"afterglow", "connectivity-test"},
			PublishedUTC:      nowStr,
		},
		Timestamp: now.Unix(),
	})

	return res, e.recordEndpointTest(ctx, actorID, testedEndpoint{
		id: id, kind: kind, endpoint: ep, secret: tok, config: cfg, enabled: enabled, publication: true,
	}, pubErr)
}

func (e *Engine) ListPublishJobs(ctx context.Context, limit int) ([]PublicPublishJob, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT j.id, j.state_epoch, j.release_id, j.post_id, COALESCE(p.slug, ''), COALESCE(p.title, ''),
		       j.target_id, COALESCE(t.label, ''), COALESCE(t.kind, ''), j.status, j.attempt_count,
		       j.next_retry_utc, j.external_url, j.published_utc, j.last_error, j.created_utc, j.updated_utc
		FROM public_publish_jobs j
		LEFT JOIN public_legacy_posts p ON p.id = j.post_id
		LEFT JOIN public_publish_targets t ON t.id = j.target_id
		ORDER BY j.created_utc DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]PublicPublishJob, 0)
	for rows.Next() {
		var it PublicPublishJob
		if err := rows.Scan(&it.ID, &it.StateEpoch, &it.ReleaseID, &it.PostID, &it.PostSlug, &it.PostTitle,
			&it.TargetID, &it.TargetLabel, &it.TargetKind, &it.Status, &it.AttemptCount,
			&it.NextRetryUTC, &it.ExternalURL, &it.PublishedUTC, &it.LastError, &it.CreatedUTC, &it.UpdatedUTC); err != nil {
			return nil, err
		}
		list = append(list, it)
	}
	return list, rows.Err()
}

// publishScheduledPostsOnReleaseTx atomically flips SCHEDULED posts (publish_on_release=1) to PUBLISHED
// and queues external publication jobs for every enabled target.
func (e *Engine) publishScheduledPostsOnReleaseTx(ctx context.Context, tx *sql.Tx, releaseID string, stateEpoch int64, now time.Time) (int, int, error) {
	nowStr := now.UTC().Format(store.TimeFormatUTC)
	rows, err := tx.QueryContext(ctx, `
		SELECT id, slug FROM public_legacy_posts
		WHERE status = 'SCHEDULED' AND publish_on_release = 1
		ORDER BY created_utc ASC
	`)
	if err != nil {
		return 0, 0, err
	}
	type postRef struct{ id, slug string }
	var posts []postRef
	for rows.Next() {
		var p postRef
		if scanErr := rows.Scan(&p.id, &p.slug); scanErr != nil {
			rows.Close()
			return 0, 0, scanErr
		}
		posts = append(posts, p)
	}
	rows.Close()
	if len(posts) == 0 {
		return 0, 0, nil
	}

	tRows, err := tx.QueryContext(ctx, `SELECT id FROM public_publish_targets WHERE enabled = 1 ORDER BY created_utc ASC`)
	if err != nil {
		return 0, 0, err
	}
	var targetIDs []string
	for tRows.Next() {
		var tid string
		if scanErr := tRows.Scan(&tid); scanErr != nil {
			tRows.Close()
			return 0, 0, scanErr
		}
		targetIDs = append(targetIDs, tid)
	}
	tRows.Close()

	jobsQueued := 0
	for _, p := range posts {
		if _, err := tx.ExecContext(ctx, `
			UPDATE public_legacy_posts
			SET status = 'PUBLISHED', published_release_id = ?, published_utc = ?, updated_utc = ?
			WHERE id = ? AND status = 'SCHEDULED'
		`, releaseID, nowStr, nowStr, p.id); err != nil {
			return 0, 0, err
		}
		for _, tid := range targetIDs {
			idemRaw := agcrypto.LenPrefix([]byte("pubjob-v1"), []byte(releaseID), []byte(p.id), []byte(tid))
			sum := sha256.Sum256(idemRaw)
			idemKey := hex.EncodeToString(sum[:])
			res, err := tx.ExecContext(ctx, `
				INSERT OR IGNORE INTO public_publish_jobs (
					id, idempotency_key, state_epoch, release_id, post_id, target_id,
					status, next_retry_utc, created_utc, updated_utc
				) VALUES (?, ?, ?, ?, ?, ?, 'PENDING', ?, ?, ?)
			`, uuid.NewString(), idemKey, stateEpoch, releaseID, p.id, tid, nowStr, nowStr, nowStr)
			if err != nil {
				return 0, 0, err
			}
			if aff, _ := res.RowsAffected(); aff == 1 {
				jobsQueued++
			}
		}
	}

	if _, err := store.AppendAuditTx(ctx, tx, stateEpoch, "PUBLIC_LEGACY_PUBLISHED", "SYSTEM", "scheduler", map[string]any{
		"release_id":      releaseID,
		"published_posts": len(posts),
		"external_jobs":   jobsQueued,
	}, now); err != nil {
		return 0, 0, err
	}
	return len(posts), jobsQueued, nil
}

// ProcessPublicPublishJobsOnce claims due external public publish jobs with a lease and dispatches them outside SQLite tx.
func (e *Engine) ProcessPublicPublishJobsOnce(ctx context.Context) (int, error) {
	if e.publicPublisher == nil {
		return 0, nil
	}
	workerID := "pw-" + uuid.NewString()[:8]
	processed := 0

	for i := 0; i < 20; i++ {
		if ctx.Err() != nil {
			break
		}
		now := e.clock.Now().UTC()
		nowStr := now.Format(store.TimeFormatUTC)
		leaseUntil := now.Add(publishJobLeaseDuration).Format(store.TimeFormatUTC)

		type claimedJob struct {
			id, releaseID, targetKind, ep, tok, cfg, createdUTC string
			stateEpoch, attempts                                int64
			post                                                PublicLegacyPost
		}
		var claimed *claimedJob

		err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
			var row claimedJob
			var tagsRaw, postStatus string
			var enabled int
			err := tx.QueryRowContext(ctx, `
				SELECT j.id, j.state_epoch, j.release_id, j.attempt_count, j.created_utc,
				       t.kind, t.endpoint_url, t.access_token, t.config_json, t.enabled,
				       p.id, p.slug, p.title, p.author_display_name, p.content_markdown, p.tags_json,
				       p.status, p.published_utc
				FROM public_publish_jobs j
				JOIN public_publish_targets t ON t.id = j.target_id
				JOIN public_legacy_posts p ON p.id = j.post_id
				WHERE (j.status IN ('PENDING','FAILED_RETRYING') AND j.next_retry_utc <= ?)
				   OR (j.status = 'IN_FLIGHT' AND j.lease_until_utc <= ?)
				ORDER BY j.created_utc ASC
				LIMIT 1
			`, nowStr, nowStr).Scan(
				&row.id, &row.stateEpoch, &row.releaseID, &row.attempts, &row.createdUTC,
				&row.targetKind, &row.ep, &row.tok, &row.cfg, &enabled,
				&row.post.ID, &row.post.Slug, &row.post.Title, &row.post.AuthorDisplayName,
				&row.post.ContentMarkdown, &tagsRaw, &postStatus, &row.post.PublishedUTC,
			)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if enabled == 0 || postStatus != PublicPostStatusPublished {
				_, err = tx.ExecContext(ctx, `
					UPDATE public_publish_jobs
					SET status = 'CANCELLED', last_error = CASE WHEN status='IN_FLIGHT' THEN '停用或下线前已在途，请到外部平台核对。' ELSE '' END, updated_utc = ?
					WHERE id = ?
				`, nowStr, row.id)
				return err
			}
			res, err := tx.ExecContext(ctx, `
				UPDATE public_publish_jobs
				SET status = 'IN_FLIGHT', worker_id = ?, lease_until_utc = ?, updated_utc = ?
				WHERE id = ? AND (status IN ('PENDING','FAILED_RETRYING') OR (status = 'IN_FLIGHT' AND lease_until_utc <= ?))
			`, workerID, leaseUntil, nowStr, row.id, nowStr)
			if err != nil {
				return err
			}
			if aff, _ := res.RowsAffected(); aff != 1 {
				return nil
			}
			_ = json.Unmarshal([]byte(tagsRaw), &row.post.Tags)
			if row.post.Tags == nil {
				row.post.Tags = []string{}
			}
			claimed = &row
			return nil
		})
		if err != nil {
			return processed, err
		}
		if claimed == nil {
			break
		}

		cfgMap := map[string]any{}
		_ = json.Unmarshal([]byte(claimed.cfg), &cfgMap)
		pubRes, pubErr := e.publicPublisher.Publish(ctx, PublishRequest{
			JobID:       claimed.id,
			ReleaseID:   claimed.releaseID,
			TargetKind:  claimed.targetKind,
			EndpointURL: claimed.ep,
			AccessToken: claimed.tok,
			Config:      cfgMap,
			Post:        claimed.post,
			Timestamp:   now.Unix(),
		})
		processed++

		finishNow := e.clock.Now().UTC()
		finishStr := finishNow.Format(store.TimeFormatUTC)
		dbCtx, dbCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		txErr := e.store.WithTx(dbCtx, func(tx *sql.Tx) error {
			var curStatus, curWorker string
			if err := tx.QueryRowContext(dbCtx, `SELECT status, worker_id FROM public_publish_jobs WHERE id = ?`, claimed.id).Scan(&curStatus, &curWorker); err != nil {
				return err
			}
			if curStatus != PublishJobInFlight || curWorker != workerID {
				return nil
			}
			if pubErr == nil {
				extURL := ""
				if pubRes != nil {
					extURL = pubRes.ExternalURL
				}
				if _, err := tx.ExecContext(dbCtx, `
					UPDATE public_publish_jobs
					SET status = 'PUBLISHED', attempt_count = attempt_count + 1, external_url = ?,
					    published_utc = ?, lease_until_utc = '', last_error = '', updated_utc = ?
					WHERE id = ? AND status = 'IN_FLIGHT' AND worker_id = ?
				`, extURL, finishStr, finishStr, claimed.id, workerID); err != nil {
					return err
				}
				_, err := store.AppendAuditTx(dbCtx, tx, claimed.stateEpoch, "PUBLIC_POST_EXTERNAL_PUBLISHED", "SYSTEM", workerID, map[string]any{
					"job_id":       claimed.id,
					"post_slug":    claimed.post.Slug,
					"target_kind":  claimed.targetKind,
					"external_url": extURL,
				}, finishNow)
				return err
			}

			createdAt, parseErr := time.Parse(store.TimeFormatUTC, claimed.createdUTC)
			nextStatus := PublishJobFailedRetrying
			idx := int(claimed.attempts)
			if idx >= len(retryBackoffSchedule) {
				idx = len(retryBackoffSchedule) - 1
			}
			nextRetry := finishNow.Add(retryBackoffSchedule[idx])
			if parseErr == nil && finishNow.Sub(createdAt) >= maxPublishRetryWindow {
				nextStatus = PublishJobDeadLetter
			}
			var enabled bool
			if err := tx.QueryRowContext(dbCtx, `SELECT t.enabled FROM public_publish_targets t JOIN public_publish_jobs j ON j.target_id = t.id WHERE j.id = ?`, claimed.id).Scan(&enabled); err != nil {
				return err
			}
			errMsg := TruncateUTF8Bytes(pubErr.Error(), 300)
			if !enabled {
				nextStatus = PublishJobCancelled
				errMsg = "停用前已在途，请到外部平台核对。"
			}
			_, err := tx.ExecContext(dbCtx, `
				UPDATE public_publish_jobs
				SET status = ?, attempt_count = attempt_count + 1, next_retry_utc = ?, lease_until_utc = '',
				    last_error = ?, updated_utc = ?
				WHERE id = ? AND status = 'IN_FLIGHT' AND worker_id = ?
			`, nextStatus, nextRetry.Format(store.TimeFormatUTC), errMsg, finishStr, claimed.id, workerID)
			return err
		})
		dbCancel()
		if txErr != nil {
			return processed, txErr
		}
	}
	return processed, nil
}

type PublicReleaseSimulationResult struct {
	DryRun             bool               `json:"dry_run"`
	ReleaseID          string             `json:"release_id"`
	MemorialIndexPath  string             `json:"memorial_index_path"`
	MemorialFeedPath   string             `json:"memorial_feed_path"`
	PublishedPostCount int                `json:"published_post_count"`
	ExternalJobsQueued int                `json:"external_jobs_queued"`
	ExternalJobsRun    int                `json:"external_jobs_run"`
	Posts              []PublicLegacyPost `json:"posts"`
	Jobs               []PublicPublishJob `json:"jobs"`
}

// SimulatePublicReleaseDebug lets owners in Debug Mode preview or immediately trigger public legacy publication
// without irreversibly locking the main state machine into RELEASING.
func (e *Engine) SimulatePublicReleaseDebug(ctx context.Context, dryRun bool, actorID string) (*PublicReleaseSimulationResult, error) {
	now := e.clock.Now().UTC()
	releaseID := "debug-sim-" + uuid.NewString()[:8]

	if dryRun {
		allPosts, err := e.ListPublicPosts(ctx, false)
		if err != nil {
			return nil, err
		}
		scheduled := make([]PublicLegacyPost, 0)
		for _, p := range allPosts {
			if p.Status == PublicPostStatusScheduled && p.PublishOnRelease {
				scheduled = append(scheduled, p)
			}
		}
		targets, err := e.ListPublishTargets(ctx)
		if err != nil {
			return nil, err
		}
		enabledTargets := 0
		for _, t := range targets {
			if t.Enabled {
				enabledTargets++
			}
		}
		return &PublicReleaseSimulationResult{
			DryRun:             true,
			ReleaseID:          releaseID,
			MemorialIndexPath:  "/memorial",
			MemorialFeedPath:   "/memorial/feed.xml",
			PublishedPostCount: len(scheduled),
			ExternalJobsQueued: len(scheduled) * enabledTargets,
			Posts:              scheduled,
			Jobs:               []PublicPublishJob{},
		}, nil
	}

	var pubCnt, jobCnt int
	if err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		pubCnt, jobCnt, err = e.publishScheduledPostsOnReleaseTx(ctx, tx, releaseID, ps.StateEpoch, now)
		if err != nil {
			return err
		}
		_, err = store.AppendAuditTx(ctx, tx, ps.StateEpoch, "DEBUG_SIMULATE_PUBLIC_RELEASE", "OWNER", actorID, map[string]any{
			"release_id":      releaseID,
			"published_posts": pubCnt,
			"external_jobs":   jobCnt,
		}, now)
		return err
	}); err != nil {
		return nil, err
	}

	jobsRun, _ := e.ProcessPublicPublishJobsOnce(ctx)
	publishedPosts, _ := e.ListPublicPosts(ctx, true)
	jobs, _ := e.ListPublishJobs(ctx, 50)
	return &PublicReleaseSimulationResult{
		DryRun:             false,
		ReleaseID:          releaseID,
		MemorialIndexPath:  "/memorial",
		MemorialFeedPath:   "/memorial/feed.xml",
		PublishedPostCount: pubCnt,
		ExternalJobsQueued: jobCnt,
		ExternalJobsRun:    jobsRun,
		Posts:              publishedPosts,
		Jobs:               jobs,
	}, nil
}
