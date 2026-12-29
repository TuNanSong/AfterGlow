package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/store"
)

type ctxKeyAgent struct{}

func agentFromCtx(ctx context.Context) *engine.AgentEndpoint {
	v, _ := ctx.Value(ctxKeyAgent{}).(*engine.AgentEndpoint)
	return v
}

func (s *Server) requireAgentAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.agentLimiter.Allow("agent:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
			writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "Agent 请求过于频繁，请稍后重试")
			return
		}
		authz := r.Header.Get("Authorization")
		if !strings.HasPrefix(authz, "Bearer ") {
			writeErr(w, http.StatusUnauthorized, "MISSING_BEARER", "缺少 Agent Bearer 令牌")
			return
		}
		rawTok := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
		ag, err := s.engine.AuthenticateAgent(r.Context(), rawTok)
		if errors.Is(err, engine.ErrAgentUnauthorized) {
			writeErr(w, http.StatusUnauthorized, "INVALID_AGENT_TOKEN", "Agent 令牌无效、已过期或已吊销")
			return
		}
		if err != nil {
			log.Printf("afterglow: agent auth error: %v", err)
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Agent 鉴权失败")
			return
		}
		ctx := context.WithValue(r.Context(), ctxKeyAgent{}, ag)
		next(w, r.WithContext(ctx))
	}
}

// Owner Admin Endpoints for Agents & Post-Mortem Directives

func (s *Server) handleListAgents(w http.ResponseWriter, r *http.Request) {
	list, err := s.engine.ListAgents(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "查询 Agent 列表失败")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateAgent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label            string   `json:"label"`
		Role             string   `json:"role"`
		BoundRecipientID string   `json:"bound_recipient_id"`
		WebhookURL       string   `json:"webhook_url"`
		AllowedActions   []string `json:"allowed_actions"`
		TTLDays          int64    `json:"ttl_days"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if req.TTLDays == 0 {
		req.TTLDays = 365
	}
	if req.TTLDays < 1 || req.TTLDays > 1825 {
		writeErr(w, http.StatusBadRequest, "INVALID_TTL", "Agent 令牌有效期须在 1 至 1825 天之间")
		return
	}
	if req.Role == "" {
		req.Role = engine.AgentRoleCompanion
	}
	reg, err := s.engine.RegisterAgent(r.Context(), engine.RegisterAgentParams{
		Label:            req.Label,
		Role:             req.Role,
		BoundRecipientID: req.BoundRecipientID,
		WebhookURL:       req.WebhookURL,
		AllowedActions:   req.AllowedActions,
		TTL:              time.Duration(req.TTLDays) * 24 * time.Hour,
		AllowInsecureURL: s.cfg.DebugMode || s.cfg.AllowInsecureWebhooks,
	}, "owner-1")
	if errors.Is(err, engine.ErrInvalidWebhookURL) {
		writeErr(w, http.StatusBadRequest, "INVALID_WEBHOOK_URL", "Webhook 地址必须使用 HTTPS（本机测试允许 http://127.0.0.1 或 localhost）")
		return
	}
	if errors.Is(err, engine.ErrAgentForbiddenRole) {
		writeErr(w, http.StatusBadRequest, "INVALID_ROLE_BINDING", "COMPANION 伴侣角色遵循最小权限原则，不可绑定加密遗物接收人")
		return
	}
	if errors.Is(err, engine.ErrRecipientNotActive) {
		writeErr(w, http.StatusBadRequest, "RECIPIENT_NOT_ACTIVE", "bound_recipient_id 必须指向一个活跃的接收人")
		return
	}
	if errors.Is(err, engine.ErrInvalidPolicyValue) {
		writeErr(w, http.StatusBadRequest, "INVALID_PARAMS", "请提供有效 Agent 名称、角色（COMPANION/EXECUTOR）与有效期（1~1825 天）")
		return
	}
	if err != nil {
		log.Printf("afterglow: create agent error: %v", err)
		writeErr(w, http.StatusInternalServerError, "CREATE_AGENT_FAILED", "创建 Agent 失败")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"endpoint":       reg.Endpoint,
		"bearer_token":   reg.BearerToken,
		"webhook_secret": reg.WebhookSecret,
		"note":           "bearer_token 与 webhook_secret 仅展示一次，请妥善保存到本机伴侣或 MCP 客户端配置中",
	})
}

func (s *Server) handleRevokeAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.engine.RevokeAgent(r.Context(), id, "owner-1")
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "Agent 不存在或已吊销")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "REVOKE_FAILED", "吊销 Agent 失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

func (s *Server) handleTriggerAgentDryRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir, err := s.engine.TriggerAgentDryRun(r.Context(), id, "owner-1")
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "Agent 不存在、已过期或已吊销")
		return
	}
	if errors.Is(err, engine.ErrDryRunQuotaExceeded) {
		writeErr(w, http.StatusTooManyRequests, "DRY_RUN_QUOTA_EXCEEDED", "该 Agent 已有过多待处理试跑指令，请等待本机伴侣执行后再试")
		return
	}
	if err != nil {
		log.Printf("afterglow: trigger agent dry-run error: %v", err)
		writeErr(w, http.StatusInternalServerError, "DRY_RUN_FAILED", "发起安全试跑演练失败")
		return
	}
	writeJSON(w, http.StatusCreated, dir)
}

func (s *Server) handleListAgentDirectives(w http.ResponseWriter, r *http.Request) {
	directives, err := s.engine.ListAgentDirectives(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "查询 Agent 指令失败")
		return
	}
	webhooks, err := s.engine.ListAgentWebhooks(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "查询 Agent Webhook 记录失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"directives": directives,
		"webhooks":   webhooks,
	})
}

// Agent-Authenticated Endpoints (Bearer agag_..., never Cookie/CSRF)

func (s *Server) handleAgentPulse(w http.ResponseWriter, r *http.Request) {
	ag := agentFromCtx(r.Context())
	ipMasked := maskIP(normalizedClientKey(r, s.cfg.TrustProxy))
	view, err := s.engine.GetAgentPulseView(r.Context(), ag, ipMasked)
	if err != nil {
		log.Printf("afterglow: agent pulse error: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取脉搏状态失败")
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleAgentHeartbeat(w http.ResponseWriter, r *http.Request) {
	ag := agentFromCtx(r.Context())
	var req struct {
		Metadata map[string]any `json:"metadata"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "INVALID_JSON", "心跳元数据 JSON 无效")
			return
		}
	}
	ipMasked := maskIP(normalizedClientKey(r, s.cfg.TrustProxy))
	if err := s.engine.RecordAgentHeartbeat(r.Context(), ag, ipMasked, req.Metadata); err != nil {
		if errors.Is(err, engine.ErrInvalidPolicyValue) {
			writeErr(w, http.StatusBadRequest, "METADATA_TOO_LARGE", "心跳元数据超过 4 KiB 上限")
			return
		}
		writeErr(w, http.StatusInternalServerError, "HEARTBEAT_FAILED", "记录 Agent 心跳失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"agent_id":        ag.ID,
		"recorded_utc":    s.engine.Clock().Now().UTC().Format(store.TimeFormatUTC),
		"owner_alive_ext": false,
	})
}

func (s *Server) handleAgentClaimDirectives(w http.ResponseWriter, r *http.Request) {
	ag := agentFromCtx(r.Context())
	var req struct {
		Limit int `json:"limit"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
			return
		}
	}
	directives, pulseStatus, err := s.engine.ClaimAgentDirectives(r.Context(), ag, req.Limit)
	if errors.Is(err, engine.ErrAgentForbiddenRole) {
		writeErr(w, http.StatusForbidden, "FORBIDDEN_ROLE", "仅 EXECUTOR 角色可认领死后执行指令")
		return
	}
	if errors.Is(err, engine.ErrAgentUnauthorized) {
		writeErr(w, http.StatusUnauthorized, "INVALID_AGENT_TOKEN", "Agent 令牌无效、已过期或已吊销")
		return
	}
	if err != nil {
		log.Printf("afterglow: claim directives error: %v", err)
		writeErr(w, http.StatusInternalServerError, "CLAIM_FAILED", "认领执行指令失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pulse_status": pulseStatus,
		"directives":   directives,
	})
}

func (s *Server) handleAgentReportDirective(w http.ResponseWriter, r *http.Request) {
	ag := agentFromCtx(r.Context())
	directiveID := r.PathValue("id")
	var req struct {
		ClaimToken    string         `json:"claim_token"`
		Status        string         `json:"status"`
		ResultSummary map[string]any `json:"result_summary"`
		Error         string         `json:"error"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "回执请求体格式无效")
		return
	}
	updated, err := s.engine.ReportAgentDirective(r.Context(), ag, directiveID, req.ClaimToken, req.Status, req.ResultSummary, req.Error)
	if errors.Is(err, engine.ErrAgentForbiddenRole) {
		writeErr(w, http.StatusForbidden, "FORBIDDEN_ROLE", "仅 EXECUTOR 角色可提交指令回执")
		return
	}
	if errors.Is(err, engine.ErrDirectiveNotFound) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "指令不存在或不属于当前 Agent")
		return
	}
	if errors.Is(err, engine.ErrDirectiveLeaseDenied) {
		writeErr(w, http.StatusConflict, "LEASE_DENIED", "claim_token 校验失败或该指令已处于终态")
		return
	}
	if errors.Is(err, engine.ErrInvalidPolicyValue) {
		writeErr(w, http.StatusBadRequest, "INVALID_REPORT", "状态仅限 RUNNING/RETRY/SUCCEEDED/FAILED 且摘要不得超过 16 KiB")
		return
	}
	if err != nil {
		log.Printf("afterglow: report directive error: %v", err)
		writeErr(w, http.StatusInternalServerError, "REPORT_FAILED", "提交指令回执失败")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
