package server

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/memorial"
)

func (s *Server) loadMemorialSiteMeta(r *http.Request) memorial.SiteMeta {
	var ownerName, ownerPub string
	_ = s.store.DB().QueryRowContext(r.Context(), `
		SELECT display_name, owner_sign_pub_b64url FROM owner_profile WHERE id = 1
	`).Scan(&ownerName, &ownerPub)
	fp := ""
	if pubBytes, err := agcrypto.DecodeBase64URL(ownerPub); err == nil {
		fp, _ = agcrypto.ComputePublicKeyFingerprint(pubBytes)
	}
	baseURL := strings.TrimRight(strings.TrimSpace(s.cfg.PublicBaseURL), "/")
	if baseURL == "" {
		baseURL = strings.TrimRight(strings.TrimSpace(s.cfg.WebAuthnOrigin), "/")
	}
	if baseURL == "" && s.cfg.DebugMode && r.Host != "" {
		scheme := "http"
		if isHTTPSRequest(r, s.cfg.TrustProxy) {
			scheme = "https"
		}
		baseURL = scheme + "://" + r.Host
	}
	return memorial.SiteMeta{
		OwnerName:              ownerName,
		OwnerPubFingerprintHex: fp,
		BaseURL:                baseURL,
	}
}

func toMemorialPostViews(posts []engine.PublicLegacyPost) []memorial.PostView {
	out := make([]memorial.PostView, 0, len(posts))
	for _, p := range posts {
		out = append(out, memorial.PostView{
			Slug:                 p.Slug,
			Title:                p.Title,
			AuthorDisplayName:    p.AuthorDisplayName,
			ContentMarkdown:      p.ContentMarkdown,
			Tags:                 p.Tags,
			PublishedUTC:         p.PublishedUTC,
			ExternalURLs:         p.ExternalURLs,
			OwnerSignatureB64URL: p.OwnerSignatureB64URL,
		})
	}
	return out
}

// Public Memorial HTML & Atom Feed handlers (no authentication; strictly serve PUBLISHED posts only).
func (s *Server) handlePublicMemorialIndex(w http.ResponseWriter, r *http.Request) {
	if !s.publicLimiter.Allow("memorial:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "访问过于频繁")
		return
	}
	posts, err := s.engine.ListPublicPosts(r.Context(), true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "无法加载公开纪念碑")
		return
	}
	htmlBytes, err := memorial.RenderIndexHTML(s.loadMemorialSiteMeta(r), toMemorialPostViews(posts))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "RENDER_FAILED", "渲染公开页失败")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(htmlBytes)
}

func (s *Server) handlePublicMemorialPost(w http.ResponseWriter, r *http.Request) {
	if !s.publicLimiter.Allow("memorial:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "访问过于频繁")
		return
	}
	slug := r.PathValue("slug")
	post, err := s.engine.GetPublishedPublicPostBySlug(r.Context(), slug)
	if errors.Is(err, engine.ErrPublicPostNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "无法加载公开遗言")
		return
	}
	views := toMemorialPostViews([]engine.PublicLegacyPost{*post})
	htmlBytes, err := memorial.RenderPostHTML(s.loadMemorialSiteMeta(r), views[0])
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "RENDER_FAILED", "渲染公开遗言失败")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(htmlBytes)
}

func (s *Server) handlePublicMemorialFeed(w http.ResponseWriter, r *http.Request) {
	if !s.publicLimiter.Allow("memorial:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "访问过于频繁")
		return
	}
	posts, err := s.engine.ListPublicPosts(r.Context(), true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "无法生成 RSS 订阅源")
		return
	}
	xmlBytes, err := memorial.RenderAtomFeedXML(s.loadMemorialSiteMeta(r), toMemorialPostViews(posts))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "RENDER_FAILED", "生成订阅源失败")
		return
	}
	w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(xmlBytes)
}

func (s *Server) handlePublicMemorialJSONIndex(w http.ResponseWriter, r *http.Request) {
	if !s.publicLimiter.Allow("memorial:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "访问过于频繁")
		return
	}
	posts, err := s.engine.ListPublicPosts(r.Context(), true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "无法读取公开遗言列表")
		return
	}
	meta := s.loadMemorialSiteMeta(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"owner_name":                meta.OwnerName,
		"owner_pub_fingerprint_hex": meta.OwnerPubFingerprintHex,
		"posts":                     posts,
	})
}

func (s *Server) handlePublicMemorialJSONPost(w http.ResponseWriter, r *http.Request) {
	if !s.publicLimiter.Allow("memorial:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "访问过于频繁")
		return
	}
	slug := r.PathValue("slug")
	post, err := s.engine.GetPublishedPublicPostBySlug(r.Context(), slug)
	if errors.Is(err, engine.ErrPublicPostNotFound) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "该公开遗言不存在或尚未达到发布条件")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取失败")
		return
	}
	writeJSON(w, http.StatusOK, post)
}

// Owner management APIs for isolated Public Legacy Posts & External Publish Targets.
func (s *Server) handleListPublicPosts(w http.ResponseWriter, r *http.Request) {
	list, err := s.engine.ListPublicPosts(r.Context(), false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取公开遗言失败")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleOwnerMemorialPreviewIndex(w http.ResponseWriter, r *http.Request) {
	allPosts, err := s.engine.ListPublicPosts(r.Context(), false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "无法加载公开纪念页预览")
		return
	}
	previewPosts := make([]engine.PublicLegacyPost, 0, len(allPosts))
	for _, p := range allPosts {
		if p.Status == "PUBLISHED" || p.Status == "SCHEDULED" {
			previewPosts = append(previewPosts, p)
		}
	}
	if len(previewPosts) == 0 {
		previewPosts = allPosts
	}
	meta := s.loadMemorialSiteMeta(r)
	meta.PreviewMode = true
	htmlBytes, err := memorial.RenderIndexHTML(meta, toMemorialPostViews(previewPosts))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "RENDER_FAILED", "渲染公开纪念页预览失败")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(htmlBytes)
}

func (s *Server) handleOwnerMemorialPreviewPost(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSpace(r.PathValue("slug"))
	allPosts, err := s.engine.ListPublicPosts(r.Context(), false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "无法加载公开遗言预览")
		return
	}
	var matched *engine.PublicLegacyPost
	for i := range allPosts {
		if allPosts[i].Slug == slug {
			matched = &allPosts[i]
			break
		}
	}
	if matched == nil {
		http.NotFound(w, r)
		return
	}
	meta := s.loadMemorialSiteMeta(r)
	meta.PreviewMode = true
	views := toMemorialPostViews([]engine.PublicLegacyPost{*matched})
	htmlBytes, err := memorial.RenderPostHTML(meta, views[0])
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "RENDER_FAILED", "渲染公开遗言预览失败")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(htmlBytes)
}

func (s *Server) handleUpsertPublicPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID                   string   `json:"id"`
		Slug                 string   `json:"slug"`
		Title                string   `json:"title"`
		AuthorDisplayName    string   `json:"author_display_name"`
		ContentMarkdown      string   `json:"content_markdown"`
		Tags                 []string `json:"tags"`
		PublishOnRelease     *bool    `json:"publish_on_release"`
		Status               string   `json:"status"`
		OwnerSignatureB64URL string   `json:"owner_signature_b64url"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if pathID := r.PathValue("id"); pathID != "" {
		req.ID = pathID
	}
	pubOnRel := true
	if req.PublishOnRelease != nil {
		pubOnRel = *req.PublishOnRelease
	}
	post, err := s.engine.UpsertPublicPost(r.Context(), engine.UpsertPublicPostParams{
		ID:                   req.ID,
		Slug:                 req.Slug,
		Title:                req.Title,
		AuthorDisplayName:    req.AuthorDisplayName,
		ContentMarkdown:      req.ContentMarkdown,
		Tags:                 req.Tags,
		PublishOnRelease:     pubOnRel,
		Status:               req.Status,
		OwnerSignatureB64URL: req.OwnerSignatureB64URL,
	}, "owner-1")
	if errors.Is(err, engine.ErrInvalidPublicPost) {
		writeErr(w, http.StatusBadRequest, "INVALID_PUBLIC_POST", err.Error())
		return
	}
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErr(w, http.StatusConflict, "SLUG_TAKEN", "该公开路径 slug 已被使用，请换一个短链接名")
			return
		}
		writeErr(w, http.StatusInternalServerError, "SAVE_PUBLIC_POST_FAILED", "保存公开遗言失败")
		return
	}
	writeJSON(w, http.StatusOK, post)
}

func (s *Server) handleDeletePublicPost(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.engine.DeletePublicPost(r.Context(), id, "owner-1")
	if errors.Is(err, engine.ErrPublicPostNotFound) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "公开遗言不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "DELETE_FAILED", "撤销公开遗言失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

func (s *Server) handleListPublishTargets(w http.ResponseWriter, r *http.Request) {
	list, err := s.engine.ListPublishTargets(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取外部发布目标失败")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreatePublishTarget(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label       string         `json:"label"`
		Kind        string         `json:"kind"`
		EndpointURL string         `json:"endpoint_url"`
		AccessToken string         `json:"access_token"`
		Config      map[string]any `json:"config"`
		Enabled     *bool          `json:"enabled"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	target, err := s.engine.CreatePublishTarget(r.Context(), engine.CreatePublishTargetParams{
		Label:         req.Label,
		Kind:          req.Kind,
		EndpointURL:   req.EndpointURL,
		AccessToken:   req.AccessToken,
		Config:        req.Config,
		Enabled:       enabled,
		AllowInsecure: s.cfg.DebugMode,
	}, "owner-1")
	if errors.Is(err, engine.ErrInvalidPublishTarget) || errors.Is(err, engine.ErrInvalidWebhookURL) {
		writeErr(w, http.StatusBadRequest, "INVALID_PUBLISH_TARGET", err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "CREATE_TARGET_FAILED", "创建外部发布目标失败")
		return
	}
	writeJSON(w, http.StatusCreated, target)
}

func (s *Server) handleUpdatePublishTarget(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Label       *string        `json:"label"`
		EndpointURL *string        `json:"endpoint_url"`
		AccessToken *string        `json:"access_token"`
		Config      map[string]any `json:"config"`
		Enabled     *bool          `json:"enabled"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	target, err := s.engine.UpdatePublishTarget(r.Context(), id, engine.UpdatePublishTargetParams{
		Label:         req.Label,
		EndpointURL:   req.EndpointURL,
		AccessToken:   req.AccessToken,
		Config:        req.Config,
		Enabled:       req.Enabled,
		AllowInsecure: s.cfg.DebugMode,
	}, "owner-1")
	if errors.Is(err, engine.ErrPublishTargetBusy) {
		writeErr(w, http.StatusConflict, "PUBLISH_TARGET_BUSY", "仍有在途发布，请稍后核对同步记录再启用。")
		return
	}
	if errors.Is(err, engine.ErrPublishTargetMissing) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "发布目标不存在")
		return
	}
	if errors.Is(err, engine.ErrInvalidPublishTarget) || errors.Is(err, engine.ErrInvalidWebhookURL) {
		writeErr(w, http.StatusBadRequest, "INVALID_PUBLISH_TARGET", err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "UPDATE_TARGET_FAILED", "更新发布目标失败")
		return
	}
	writeJSON(w, http.StatusOK, target)
}

func (s *Server) handleDeletePublishTarget(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.engine.DeletePublishTarget(r.Context(), id, "owner-1")
	if errors.Is(err, engine.ErrPublishTargetMissing) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "发布目标不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "DELETE_TARGET_FAILED", "删除发布目标失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleTestPublishTarget(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, err := s.engine.TestPublishTarget(r.Context(), id, "owner-1")
	if errors.Is(err, engine.ErrPublishTargetDisabled) {
		writeErr(w, http.StatusConflict, "PUBLISH_TARGET_DISABLED", "平台已停用，请刷新后核对。")
		return
	}
	if writeEndpointTestError(w, err) {
		return
	}
	if errors.Is(err, engine.ErrPublishTargetMissing) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "发布目标不存在")
		return
	}
	if err != nil {
		msg := strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(err.Error()))
		if len(msg) > 220 {
			msg = engine.TruncateUTF8Bytes(msg, 220) + "…"
		}
		if msg == "" {
			msg = "外部发布目标测试失败，请检查端点与访问令牌"
		}
		writeErr(w, http.StatusBadGateway, "PUBLISH_TEST_FAILED", msg)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"external_url": res.ExternalURL,
		"message":      res.Message,
	})
}

func (s *Server) handleListPublishJobs(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	list, err := s.engine.ListPublishJobs(r.Context(), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取发布任务记录失败")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleDebugSimulatePublicRelease(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.DebugMode {
		writeErr(w, http.StatusForbidden, "DEBUG_DISABLED", "模拟公开发布仅在调试模式下可用")
		return
	}
	var req struct {
		DryRun *bool `json:"dry_run"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	// Fail-safe default: dry_run=true when omitted so malformed/empty requests never accidentally live-publish.
	dryRun := true
	if req.DryRun != nil {
		dryRun = *req.DryRun
	}
	res, err := s.engine.SimulatePublicReleaseDebug(r.Context(), dryRun, "owner-1")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "SIMULATE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}
