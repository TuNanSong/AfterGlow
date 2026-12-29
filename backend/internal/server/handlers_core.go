package server

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/mail"
	"strings"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/decryptor"
	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/store"
	"github.com/google/uuid"
)

func (s *Server) handlePulseStatus(w http.ResponseWriter, r *http.Request) {
	ps, err := s.engine.GetPulseState(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "无法读取脉搏状态")
		return
	}
	var anchorCount, activeWitnessCount, activeRecipientCount, activeItemCount int64
	var publicPostCount, publishedPublicPostCount, enabledNotifyCount, activeExecutorCount int64
	// One snapshot for counters. Only active, non-vetoing confirmations count
	// towards quorum, as in engine.countValidConfirmedWitnessesTx.
	var confirmedVotes, vetoVotes int64
	err = s.store.DB().QueryRowContext(r.Context(), `
		WITH votes AS (SELECT witness_id, decision FROM verification_votes WHERE verification_round = ?)
		SELECT (SELECT COUNT(*) FROM anchor_peers WHERE enabled = 1),
		       (SELECT COUNT(*) FROM witnesses WHERE status = 'ACTIVE'),
		       (SELECT COUNT(*) FROM recipients WHERE status = 'ACTIVE'),
		       (SELECT COUNT(*) FROM vault_items WHERE status = 'ACTIVE'),
		       (SELECT COUNT(*) FROM public_legacy_posts WHERE status != 'REVOKED'),
		       (SELECT COUNT(*) FROM public_legacy_posts WHERE status = 'PUBLISHED'),
		       (SELECT COUNT(*) FROM notification_channels WHERE enabled = 1),
		       (SELECT COUNT(*) FROM agent_endpoints WHERE role = 'EXECUTOR' AND status = 'ACTIVE' AND expires_utc > ?),
		       (SELECT COUNT(DISTINCT v.witness_id) FROM votes v JOIN witnesses w ON w.id = v.witness_id
		          WHERE w.status = 'ACTIVE' AND v.decision = 'CONFIRMED'
		          AND NOT EXISTS (SELECT 1 FROM votes veto WHERE veto.witness_id = v.witness_id AND veto.decision = 'VETOED')),
		       (SELECT COUNT(DISTINCT witness_id) FROM votes WHERE decision = 'VETOED')
	`, ps.VerificationRound, s.engine.Clock().Now().UTC().Format(store.TimeFormatUTC)).Scan(
		&anchorCount, &activeWitnessCount, &activeRecipientCount, &activeItemCount, &publicPostCount,
		&publishedPublicPostCount, &enabledNotifyCount, &activeExecutorCount, &confirmedVotes, &vetoVotes)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "STATUS_UNAVAILABLE", "暂时无法核对交付状态")
		return
	}
	evStrength, evErr := s.engine.ComputeEvidenceStrength(r.Context())
	if evErr != nil {
		// An optional report must not block the owner's check-in action.
		log.Printf("afterglow: evidence summary unavailable")
	}

	resp := map[string]any{
		"pulse":                        ps,
		"solo_mode":                    ps.RequiredWitnessQuorum == 0 && ps.AllowNoWitnessRelease,
		"evidence_strength":            evStrength,
		"server_time_utc":              s.engine.Clock().Now().UTC().Format(store.TimeFormatUTC),
		"external_anchor_enabled":      anchorCount > 0,
		"external_anchor_count":        anchorCount,
		"active_witness_count":         activeWitnessCount,
		"active_recipient_count":       activeRecipientCount,
		"active_vault_item_count":      activeItemCount,
		"public_post_count":            publicPostCount,
		"published_public_post_count":  publishedPublicPostCount,
		"enabled_notify_channel_count": enabledNotifyCount,
		"active_executor_agent_count":  activeExecutorCount,
		"current_round_confirmed":      confirmedVotes,
		"current_round_vetoed":         vetoVotes,
		"debug_mode":                   s.cfg.DebugMode,
	}
	if s.cfg.AdjustableClk != nil {
		resp["clock_offset_sec"] = s.cfg.AdjustableClk.OffsetSeconds()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUpdatePolicy(w http.ResponseWriter, r *http.Request) {
	var req engine.PolicyUpdate
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "策略参数 JSON 无效")
		return
	}
	updated, err := s.engine.UpdatePolicy(r.Context(), req, "owner-1")
	if errors.Is(err, engine.ErrPolicyLocked) {
		writeErr(w, http.StatusConflict, "POLICY_LOCKED", "仅在 ACTIVE 状态下允许修改策略周期与见证人阈值")
		return
	}
	if errors.Is(err, engine.ErrNoWitnessRiskUnverified) {
		writeErr(w, http.StatusBadRequest, "CONFIRM_NO_WITNESS_RISK", "关闭见证人门禁属于高风险操作，须显式勾选风险确认")
		return
	}
	if errors.Is(err, engine.ErrInvalidPolicyValue) {
		writeErr(w, http.StatusBadRequest, "INVALID_POLICY", "策略时长须在 60 秒至 10 年之间，阈值不可为负")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "更新策略失败")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleOwnerCheckin(w http.ResponseWriter, r *http.Request) {
	updated, err := s.engine.OwnerActiveCheckin(r.Context(), "web_console", "owner-1")
	if errors.Is(err, engine.ErrAlreadyReleased) {
		writeErr(w, http.StatusConflict, "ALREADY_RELEASED", "交付已经开始释放，无法撤回")
		return
	}
	if errors.Is(err, engine.ErrAnomalyRequiresResolve) {
		writeErr(w, http.StatusConflict, "ANOMALY_REQUIRES_RESOLVE", "当前处于安全异常暂停态，请核查原因后通过显式异常解除入口恢复")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "CHECKIN_FAILED", "报平安未确认，请刷新后核对。")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleSetTravelSnooze(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ExtraDays int64  `json:"extra_days"`
		Reason    string `json:"reason"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	updated, err := s.engine.SetTravelSnooze(r.Context(), req.ExtraDays, req.Reason, "owner-1")
	if errors.Is(err, engine.ErrInvalidPolicyValue) {
		writeErr(w, http.StatusBadRequest, "INVALID_SNOOZE_DAYS", "行程延后天数须在 1 至 60 天之间")
		return
	}
	if errors.Is(err, engine.ErrPolicyLocked) {
		writeErr(w, http.StatusConflict, "POLICY_LOCKED", "仅在「平安在线」状态下可开启行程延期")
		return
	}
	if err != nil {
		log.Printf("afterglow: set travel snooze error: %v", err)
		writeErr(w, http.StatusInternalServerError, "SNOOZE_FAILED", "设置行程延期失败")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleClearTravelSnooze(w http.ResponseWriter, r *http.Request) {
	updated, err := s.engine.ClearTravelSnooze(r.Context(), "owner-1")
	if errors.Is(err, engine.ErrPolicyLocked) {
		writeErr(w, http.StatusConflict, "POLICY_LOCKED", "仅在「平安在线」状态下可取消行程延期")
		return
	}
	if err != nil {
		log.Printf("afterglow: clear travel snooze error: %v", err)
		writeErr(w, http.StatusInternalServerError, "SNOOZE_CLEAR_FAILED", "取消行程延期失败")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleAnomalyResolve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResolutionNote string `json:"resolution_note"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	updated, err := s.engine.ResolveAnomalyByOwner(r.Context(), "owner-1", req.ResolutionNote)
	if errors.Is(err, engine.ErrNotInExpectedState) {
		writeErr(w, http.StatusConflict, "NOT_PAUSED", "当前不处于安全异常暂停状态")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "RESOLVE_FAILED", "暂时无法恢复，请核对状态后再试。")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) pulseReceiptPayload(ps *engine.PulseState, alreadyApplied bool) map[string]any {
	nowUTC := s.engine.Clock().Now().UTC().Format(store.TimeFormatUTC)
	return map[string]any{
		"status":                  ps.Status,
		"state_epoch":             ps.StateEpoch,
		"last_alive_utc":          ps.LastAliveUTC,
		"last_active_checkin_utc": ps.LastActiveCheckinUTC,
		"next_deadline_utc":       engine.NextDeadlineUTC(ps),
		"heartbeat_interval_sec":  ps.HeartbeatIntervalSec,
		"server_time_utc":         nowUTC,
		"already_applied":         alreadyApplied,
	}
}

func extractIdempotencyKey(r *http.Request, bodyKey string) string {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" {
		key = strings.TrimSpace(bodyKey)
	}
	if len(key) > 128 {
		key = key[:128]
	}
	return key
}

func (s *Server) handleQuickCheckin(w http.ResponseWriter, r *http.Request) {
	if !s.quickCheckinLimiter.Allow("quick:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁")
		return
	}
	var req struct {
		Token          string `json:"token"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	idemKey := extractIdempotencyKey(r, req.IdempotencyKey)
	ps, alreadyApplied, err := s.engine.ConsumeQuickCheckinTokenIdempotent(r.Context(), strings.TrimSpace(req.Token), idemKey)
	if errors.Is(err, engine.ErrInvalidToken) {
		writeErr(w, http.StatusUnauthorized, "INVALID_TOKEN", "快签令牌无效、已过期或已被使用")
		return
	}
	if errors.Is(err, engine.ErrAnomalyRequiresResolve) {
		writeErr(w, http.StatusConflict, "ANOMALY_REQUIRES_RESOLVE", "系统处于异常暂停态，需登录控制台核查后显式解除")
		return
	}
	if errors.Is(err, engine.ErrAlreadyReleased) {
		writeErr(w, http.StatusConflict, "ALREADY_RELEASED", "流程已进入释放阶段")
		return
	}
	if err != nil {
		log.Printf("afterglow: quick-checkin error: %v", err)
		writeErr(w, http.StatusBadRequest, "QUICK_CHECKIN_FAILED", "快签操作未能完成，请登录控制台确认")
		return
	}
	writeJSON(w, http.StatusOK, s.pulseReceiptPayload(ps, alreadyApplied))
}

func (s *Server) handleKillSwitch(w http.ResponseWriter, r *http.Request) {
	if !s.killSwitchLimiter.Allow("killswitch:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁，请稍后再试")
		return
	}
	var req struct {
		KillSwitchCode string `json:"kill_switch_code"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	var ksHash string
	if err := s.store.DB().QueryRowContext(r.Context(), `SELECT kill_switch_hash FROM owner_profile WHERE id = 1`).Scan(&ksHash); err != nil {
		writeErr(w, http.StatusUnauthorized, "INVALID_KILL_SWITCH", "紧急撤回码无效")
		return
	}
	ksOK, ksErr := engine.VerifySecretArgon2idPriorityChecked(strings.TrimSpace(req.KillSwitchCode), ksHash)
	if errors.Is(ksErr, engine.ErrArgon2Busy) {
		writeErr(w, http.StatusServiceUnavailable, "SERVICE_BUSY", "紧急撤回通道繁忙，请立即重试")
		return
	}
	if !ksOK {
		writeErr(w, http.StatusUnauthorized, "INVALID_KILL_SWITCH", "紧急撤回码无效")
		return
	}

	idemKey := extractIdempotencyKey(r, req.IdempotencyKey)
	nowReal := time.Now().UTC()
	var payload map[string]any
	err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		if idemKey != "" {
			keyHash := engine.HashToken("killswitch-idem", idemKey)
			var respJSON, expStr string
			qErr := tx.QueryRowContext(r.Context(), `
				SELECT response_json, expires_utc FROM action_idempotency WHERE key_hash = ? AND action = 'kill_switch'
			`, keyHash).Scan(&respJSON, &expStr)
			if qErr == nil {
				if exp, pErr := time.Parse(store.TimeFormatUTC, expStr); pErr == nil && nowReal.Before(exp) {
					saved := make(map[string]any)
					if json.Unmarshal([]byte(respJSON), &saved) == nil {
						saved["already_applied"] = true
						payload = saved
						return nil
					}
				}
			} else if !errors.Is(qErr, sql.ErrNoRows) {
				return qErr
			}
		}

		ps, txErr := s.engine.OwnerActiveCheckinTx(r.Context(), tx, "kill_switch", "owner-killswitch")
		if txErr != nil {
			return txErr
		}
		payload = s.pulseReceiptPayload(ps, false)
		if idemKey != "" {
			keyHash := engine.HashToken("killswitch-idem", idemKey)
			rawResp, mErr := json.Marshal(payload)
			if mErr != nil {
				return mErr
			}
			if _, dErr := tx.ExecContext(r.Context(), `DELETE FROM action_idempotency WHERE expires_utc < ?`, nowReal.Format(store.TimeFormatUTC)); dErr != nil {
				return dErr
			}
			if _, iErr := tx.ExecContext(r.Context(), `
				INSERT OR REPLACE INTO action_idempotency (key_hash, action, response_json, created_utc, expires_utc)
				VALUES (?, 'kill_switch', ?, ?, ?)
			`, keyHash, string(rawResp), nowReal.Format(store.TimeFormatUTC), nowReal.Add(10*time.Minute).Format(store.TimeFormatUTC)); iErr != nil {
				return iErr
			}
		}
		return nil
	})
	if err != nil {
		log.Printf("afterglow: kill-switch error: %v", err)
		writeErr(w, http.StatusConflict, "KILL_SWITCH_REJECTED", "当前状态不允许执行撤回")
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handlePassiveCheckin(w http.ResponseWriter, r *http.Request) {
	if !s.passiveLimiter.Allow("passive:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁")
		return
	}
	authz := r.Header.Get("Authorization")
	if !strings.HasPrefix(authz, "Bearer ") {
		writeErr(w, http.StatusUnauthorized, "MISSING_BEARER", "缺少 Bearer 被动保活令牌")
		return
	}
	rawTok := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
	ps, err := s.engine.PassiveCheckin(r.Context(), rawTok, maskIP(normalizedClientKey(r, s.cfg.TrustProxy)))
	if errors.Is(err, engine.ErrInvalidToken) {
		writeErr(w, http.StatusUnauthorized, "INVALID_TOKEN", "被动保活令牌无效、已过期或已吊销")
		return
	}
	if errors.Is(err, engine.ErrActiveCheckinRequired) {
		writeErr(w, http.StatusForbidden, "ACTIVE_CHECKIN_REQUIRED", "已达到被动保活连续上限，请登录控制台完成一次主动人工签到")
		return
	}
	if errors.Is(err, engine.ErrPassiveOnlyInActive) {
		writeErr(w, http.StatusConflict, "NOT_ACTIVE", "系统已离开 ACTIVE 状态，被动适配器无法自动解除预警，请主动签到")
		return
	}
	if err != nil {
		log.Printf("afterglow: passive-checkin error: %v", err)
		writeErr(w, http.StatusInternalServerError, "PASSIVE_FAILED", "被动保活处理失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         ps.Status,
		"last_alive_utc": ps.LastAliveUTC,
	})
}

func (s *Server) handleListPassiveTokens(w http.ResponseWriter, r *http.Request) {
	rows, err := s.store.DB().QueryContext(r.Context(), `
		SELECT id, label, source_kind, agent_id, expires_utc, last_used_utc, last_ip_masked, revoked_utc, created_utc
		FROM passive_tokens ORDER BY created_utc DESC
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "查询失败")
		return
	}
	defer rows.Close()
	type item struct {
		ID           string `json:"id"`
		Label        string `json:"label"`
		SourceKind   string `json:"source_kind"`
		AgentID      string `json:"agent_id,omitempty"`
		ExpiresUTC   string `json:"expires_utc"`
		LastUsedUTC  string `json:"last_used_utc"`
		LastIPMasked string `json:"last_ip_masked"`
		RevokedUTC   string `json:"revoked_utc"`
		CreatedUTC   string `json:"created_utc"`
	}
	list := make([]item, 0)
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ID, &it.Label, &it.SourceKind, &it.AgentID, &it.ExpiresUTC, &it.LastUsedUTC, &it.LastIPMasked, &it.RevokedUTC, &it.CreatedUTC); err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取失败")
			return
		}
		list = append(list, it)
	}
	if rows.Err() != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "设备未读取完整，请重试")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreatePassiveToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label      string `json:"label"`
		SourceKind string `json:"source_kind"`
		AgentID    string `json:"agent_id"`
		TTLDays    int64  `json:"ttl_days"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if req.TTLDays == 0 {
		req.TTLDays = 90
	}
	if req.TTLDays < 1 || req.TTLDays > 365 {
		writeErr(w, http.StatusBadRequest, "INVALID_PARAMS", "标签不可为空且有效期须在 1~365 天之间")
		return
	}
	normKind, ok := engine.NormalizePassiveSourceKind(req.SourceKind)
	if !ok {
		writeErr(w, http.StatusBadRequest, "INVALID_SOURCE_KIND", "不支持的保活来源类型")
		return
	}
	id, rawTok, err := s.engine.IssuePassiveTokenForAgent(r.Context(), strings.TrimSpace(req.Label), normKind, strings.TrimSpace(req.AgentID), time.Duration(req.TTLDays)*24*time.Hour, "owner-1")
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "AGENT_NOT_FOUND", "关联的伴侣设备不存在或已吊销")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_PARAMS", "标签不可为空且有效期须在 1~365 天之间")
		return
	}
	scheme := "http"
	if isHTTPSRequest(r, s.cfg.TrustProxy) {
		scheme = "https"
	}
	endpoint := "/api/v1/pulse/passive-checkin"
	if r.Host != "" {
		endpoint = scheme + "://" + r.Host + endpoint
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":           id,
		"label":        strings.TrimSpace(req.Label),
		"source_kind":  normKind,
		"agent_id":     strings.TrimSpace(req.AgentID),
		"bearer_token": rawTok,
		"endpoint_url": endpoint,
		"curl_example": fmt.Sprintf("curl -fsS -X POST %s -H 'Authorization: Bearer %s'", endpoint, rawTok),
		"note":         "此令牌仅展示一次，可用于 iOS 快捷指令（充电/解锁自动触发）、安卓自动化或 Mac/Windows 常驻脚本",
	})
}

func (s *Server) handleRevokePassiveToken(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	nowStr := s.engine.Clock().Now().UTC().Format(store.TimeFormatUTC)
	res, err := s.store.DB().ExecContext(r.Context(), `UPDATE passive_tokens SET revoked_utc = ? WHERE id = ? AND revoked_utc = ''`, nowStr, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "吊销失败")
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "令牌不存在或已吊销")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

// Recipients
func (s *Server) handleListRecipients(w http.ResponseWriter, r *http.Request) {
	list, err := s.engine.OwnerRecipients(r.Context(), r.URL.Query().Get("handoff") == "1")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "接收人未读取完整，请重试")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func isValidClaimKeyID(s string) bool {
	if len(s) != 16 {
		return false
	}
	for i := 0; i < 16; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (s *Server) handleCreateRecipient(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID                     string `json:"id"`
		Label                  string `json:"label"`
		Email                  string `json:"email"`
		RecipientKind          string `json:"recipient_kind"`
		ClaimKeyID             string `json:"claim_key_id"`
		WrappedClaimKeyOwnerJS string `json:"wrapped_claim_key_owner_json"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	kind := strings.ToUpper(strings.TrimSpace(req.RecipientKind))
	if kind == "" {
		kind = "HUMAN"
	}
	if kind != "HUMAN" && kind != "AGENT" {
		writeErr(w, http.StatusBadRequest, "INVALID_PARAMS", "recipient_kind 仅支持 HUMAN 或 AGENT")
		return
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = uuid.NewString()
	}
	email := strings.TrimSpace(strings.ToLower(req.Email))
	if kind == "AGENT" && email == "" {
		email = "agent-" + id + "@agent.afterglow.internal"
	}
	// Apply the signed bundle's byte limit before storing a name that could
	// not later be used for a handoff. Do not silently shorten an identity.
	label := strings.TrimSpace(req.Label)
	if len(label) > agcrypto.MaxRecipientLabelBytes {
		writeErr(w, http.StatusBadRequest, "RECIPIENT_LABEL_TOO_LONG", "接收人称呼过长，请缩短后再试")
		return
	}
	if label == "" || !isValidBareEmail(email) || !isValidClaimKeyID(req.ClaimKeyID) {
		writeErr(w, http.StatusBadRequest, "INVALID_PARAMS", "请提供接收人标签、有效邮箱与 16 位小写十六进制 ClaimKeyID")
		return
	}
	now := s.engine.Clock().Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)

	err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		// Prevent adding the non-beneficiary executor as a beneficiary!
		var execEmail, execID string
		_ = tx.QueryRowContext(r.Context(), `SELECT executor_id, executor_email FROM owner_profile WHERE id = 1`).Scan(&execID, &execEmail)
		if (execID != "" && id == execID) || (execEmail != "" && strings.EqualFold(email, execEmail)) {
			return engine.ErrUnauthorizedExecutor
		}
		if _, err := tx.ExecContext(r.Context(), `
			INSERT INTO recipients (id, label, email, recipient_kind, claim_key_id, wrapped_claim_key_owner_json, status, created_utc, updated_utc)
			VALUES (?, ?, ?, ?, ?, ?, 'ACTIVE', ?, ?)
		`, id, label, email, kind, req.ClaimKeyID, req.WrappedClaimKeyOwnerJS, nowStr, nowStr); err != nil {
			return err
		}
		var epoch int64
		_ = tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err := store.AppendAuditTx(r.Context(), tx, epoch, "RECIPIENT_CREATED", "OWNER", "owner-1", map[string]any{
			"recipient_id":   id,
			"recipient_kind": kind,
			"claim_key_id":   req.ClaimKeyID,
		}, now)
		return err
	})
	if errors.Is(err, engine.ErrUnauthorizedExecutor) {
		writeErr(w, http.StatusConflict, "EXECUTOR_CONFLICT", "接收人不能与非受益执行人相同")
		return
	}
	if err != nil {
		writeErr(w, http.StatusConflict, "CREATE_RECIPIENT_FAILED", "创建接收人失败（邮箱可能已存在）")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "recipient_kind": kind, "claim_key_id": req.ClaimKeyID})
}

func (s *Server) handleUpdateRecipient(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Label                  *string         `json:"label"`
		Email                  *string         `json:"email"`
		ClaimKeyID             *string         `json:"claim_key_id"`
		ExpectedClaimKeyID     json.RawMessage `json:"expected_claim_key_id"`
		WrappedClaimKeyOwnerJS *string         `json:"wrapped_claim_key_owner_json"`
		MarkCardPrinted        bool            `json:"mark_card_printed"`
		MarkDecryptorVerified  bool            `json:"mark_decryptor_verified"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if req.Label != nil && len(strings.TrimSpace(*req.Label)) > agcrypto.MaxRecipientLabelBytes {
		writeErr(w, http.StatusBadRequest, "RECIPIENT_LABEL_TOO_LONG", "接收人称呼过长，请缩短后再试")
		return
	}
	if req.Email != nil && !isValidBareEmail(strings.TrimSpace(strings.ToLower(*req.Email))) {
		writeErr(w, http.StatusBadRequest, "INVALID_EMAIL", "邮箱地址格式无效，请填写标准纯邮箱地址")
		return
	}
	errCardChanged := errors.New("recipient card changed")
	nowStr := s.engine.Clock().Now().UTC().Format(store.TimeFormatUTC)
	err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		var label, email, ckID, wrapJS, printed, verified string
		err := tx.QueryRowContext(r.Context(), `
			SELECT label, email, claim_key_id, wrapped_claim_key_owner_json, card_printed_utc, decryptor_verified_utc
			FROM recipients WHERE id = ? AND status = 'ACTIVE'
		`, id).Scan(&label, &email, &ckID, &wrapJS, &printed, &verified)
		if err != nil {
			return err
		}
		if req.MarkCardPrinted {
			// Only an omitted key ID opts into legacy behavior. Explicit null must not bypass the check.
			if req.ExpectedClaimKeyID != nil {
				var expected string
				if json.Unmarshal(req.ExpectedClaimKeyID, &expected) != nil || expected == "" || expected != ckID ||
					(req.ClaimKeyID != nil && *req.ClaimKeyID != ckID) {
					return errCardChanged
				}
			}
			if printed != "" && req.Label == nil && req.Email == nil && req.ClaimKeyID == nil && req.WrappedClaimKeyOwnerJS == nil {
				return nil
			}
		}
		previousEmail, previousCard := email, ckID
		if req.Label != nil && strings.TrimSpace(*req.Label) != "" {
			label = strings.TrimSpace(*req.Label)
		}
		if req.Email != nil {
			newEmail := strings.TrimSpace(strings.ToLower(*req.Email))
			var execEmail string
			if err := tx.QueryRowContext(r.Context(), `SELECT executor_email FROM owner_profile WHERE id = 1`).Scan(&execEmail); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if execEmail != "" && strings.EqualFold(newEmail, execEmail) {
				return engine.ErrUnauthorizedExecutor
			}
			email = newEmail
		}
		if req.ClaimKeyID != nil && *req.ClaimKeyID != ckID {
			if !isValidClaimKeyID(*req.ClaimKeyID) {
				return errors.New("claim_key_id must be 16 lowercase hex characters")
			}
			var activeGrants int
			if err := tx.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM vault_item_grants WHERE recipient_id = ? AND status = 'ACTIVE'`, id).Scan(&activeGrants); err != nil {
				return err
			}
			if activeGrants > 0 {
				return errors.New("recipient still has ACTIVE vault grants; re-key items before rotating claim_key_id")
			}
			ckID = *req.ClaimKeyID
		}
		if req.WrappedClaimKeyOwnerJS != nil {
			wrapJS = *req.WrappedClaimKeyOwnerJS
		}
		if previousCard != ckID {
			printed = ""
		}
		if previousCard != ckID || previousEmail != email {
			verified = ""
			// A later return to the same address must not revive an obsolete challenge.
			if _, err = tx.ExecContext(r.Context(), `UPDATE rehearsal_runs SET status='FAILED'
				WHERE recipient_id=? AND status='SENT'`, id); err != nil {
				return err
			}
			if _, err = tx.ExecContext(r.Context(), `UPDATE outbox_deliveries SET status='CANCELLED', updated_utc=?,
				last_error='recipient address or card changed' WHERE recipient_id=? AND kind='DRILL_BUNDLE'
				AND status IN ('PENDING','FAILED_RETRYING','IN_FLIGHT')`, nowStr, id); err != nil {
				return err
			}
		}
		if req.MarkCardPrinted && previousCard == ckID && printed == "" {
			printed = nowStr
		}
		// Legacy clients may still send mark_decryptor_verified. Only a completed
		// non-mock rehearsal can establish this timestamp.
		_, err = tx.ExecContext(r.Context(), `
			UPDATE recipients
			SET label = ?, email = ?, claim_key_id = ?, wrapped_claim_key_owner_json = ?,
			    card_printed_utc = ?, decryptor_verified_utc = ?, updated_utc = ?
			WHERE id = ?
		`, label, email, ckID, wrapJS, printed, verified, nowStr, id)
		return err
	})
	if errors.Is(err, errCardChanged) {
		writeErr(w, http.StatusConflict, "RECIPIENT_CARD_CHANGED", "纸卡已更换，请刷新后重新打开")
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "接收人不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "UPDATE_FAILED", "更新接收人失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"updated": true})
}

var (
	errRecipientRekeyRequired = errors.New("recipient still has active vault item grants")
	errVaultItemChanged       = errors.New("vault item has changed")
	errVaultRecipientChanged  = errors.New("vault recipient has changed")
)

type soloDeletion struct {
	ID          string `json:"id"`
	ItemVersion int64  `json:"item_version"`
}

func (s *Server) handleRevokeRecipient(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var removal struct {
		DeleteSolo []soloDeletion `json:"delete_solo_items"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSONBody(w, r, maxJSONBodyBytes, &removal); err != nil {
			writeErr(w, http.StatusBadRequest, "INVALID_JSON", "无法确认要删除的内容")
			return
		}
	}
	now := s.engine.Clock().Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	var cancelledOutbox int64
	err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM recipients WHERE id = ? AND status='ACTIVE'`, id).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return sql.ErrNoRows
		}
		// Only versions explicitly selected by the owner can be removed. Do the
		// deletions and final revocation in one transaction. Stale, extra,
		// shared or missing items roll it all back.
		for _, item := range removal.DeleteSolo {
			if item.ID == "" || item.ItemVersion < 1 {
				return errVaultItemChanged
			}
			err := deleteVaultItemTx(r.Context(), tx, item.ID, fmt.Sprintf(`"%d"`, item.ItemVersion), id, now)
			if errors.Is(err, sql.ErrNoRows) {
				return errVaultItemChanged
			}
			if err != nil {
				return err
			}
		}
		// CRYPTO_SPEC §4 fail-closed enforcement: do not allow revoking a recipient while any ACTIVE vault item
		// still carries an ACTIVE grant for them; caller must re-key shared items (new DEK + item_version+1) or delete solo items first.
		var activeGrants int
		if err := tx.QueryRowContext(r.Context(), `
			SELECT COUNT(1)
			FROM vault_item_grants g
			JOIN vault_items i ON i.id = g.item_id
			WHERE g.recipient_id = ? AND g.status = 'ACTIVE' AND i.status = 'ACTIVE'
		`, id).Scan(&activeGrants); err != nil {
			return err
		}
		if activeGrants > 0 {
			return errRecipientRekeyRequired
		}
		n, err := engine.CancelPendingOutboxForRecipientItemTx(r.Context(), tx, id, "", now)
		if err != nil {
			return err
		}
		cancelledOutbox = n
		if _, err := tx.ExecContext(r.Context(), `UPDATE outbox_deliveries SET status='CANCELLED', updated_utc=?,
			last_error='recipient revoked' WHERE recipient_id=? AND kind='DRILL_BUNDLE' AND status='IN_FLIGHT'`, nowStr, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `UPDATE recipients SET status = 'REVOKED', updated_utc = ? WHERE id = ?`, nowStr, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `UPDATE vault_item_grants SET status = 'REVOKED' WHERE recipient_id = ? AND status = 'ACTIVE'`, id); err != nil {
			return err
		}
		if _, err := engine.BumpEmergencyBundleRevisionTx(r.Context(), tx); err != nil {
			return err
		}
		var epoch int64
		_ = tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err = store.AppendAuditTx(r.Context(), tx, epoch, "RECIPIENT_REVOKED", "OWNER", "owner-1", map[string]any{
			"recipient_id":     id,
			"cancelled_outbox": cancelledOutbox,
			"solo_deleted":     len(removal.DeleteSolo),
		}, now)
		return err
	})
	if errors.Is(err, errVaultItemChanged) {
		writeErr(w, http.StatusConflict, "VAULT_ITEM_CHANGED", "关联内容已变化，请刷新后重新核对。")
		return
	}
	if errors.Is(err, errRecipientRekeyRequired) {
		writeErr(w, http.StatusConflict, "REKEY_REQUIRED", "仍有关联内容，请刷新后重新核对。")
		return
	}
	if errors.Is(err, engine.ErrAlreadyReleased) {
		writeErr(w, http.StatusConflict, "ALREADY_RELEASED", "释放已开始，无法撤销接收人")
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "接收人不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "REVOKE_FAILED", "暂时无法移除，请刷新后核对。")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true, "cancelled_outbox": cancelledOutbox, "solo_deleted": len(removal.DeleteSolo)})
}

// Vault Items (Zero-Knowledge ciphertext + mandatory Owner Ed25519 signature verification before persistence!)
func (s *Server) handleListVaultItems(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("view") == "summary" {
		s.handleVaultSummary(w, r)
		return
	}
	// Both queries must see the same item versions, even if another device
	// edits a recipient while this page is loading.
	tx, err := s.store.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "暂时无法读取信匣")
		return
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(r.Context(), `
		SELECT id, category, title_label, ownership_mode, item_version, schema_version, crypto_suite,
		       payload_nonce_b64url, payload_ciphertext_b64url, payload_aad_b64url, payload_sha256_b64url,
		       wrapped_dek_owner_json, created_utc, updated_utc
		FROM vault_items WHERE status = 'ACTIVE' ORDER BY updated_utc DESC, id
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "查询保险箱失败")
		return
	}
	defer rows.Close()
	type grantOut struct {
		BundleID     string          `json:"bundle_id"`
		RecipientID  string          `json:"recipient_id"`
		DeliveryMode string          `json:"delivery_mode"`
		Manifest     json.RawMessage `json:"manifest"`
		Signature    string          `json:"owner_signature_b64url"`
	}
	type itemOut struct {
		ID              string                    `json:"id"`
		Category        string                    `json:"category"`
		TitleLabel      string                    `json:"title_label"`
		OwnershipMode   string                    `json:"ownership_mode"`
		ItemVersion     int64                     `json:"item_version"`
		SchemaVersion   string                    `json:"schema_version"`
		CryptoSuite     string                    `json:"crypto_suite"`
		Payload         agcrypto.EncryptedPayload `json:"payload"`
		WrappedDEKOwner json.RawMessage           `json:"wrapped_dek_owner"`
		Grants          []grantOut                `json:"grants"`
		CreatedUTC      string                    `json:"created_utc"`
		UpdatedUTC      string                    `json:"updated_utc"`
	}
	items := make([]itemOut, 0)
	index := make(map[string]int)
	for rows.Next() {
		var it itemOut
		var wrapOwner string
		if err := rows.Scan(&it.ID, &it.Category, &it.TitleLabel, &it.OwnershipMode, &it.ItemVersion, &it.SchemaVersion, &it.CryptoSuite,
			&it.Payload.NonceB64URL, &it.Payload.CiphertextB64URL, &it.Payload.AADB64URL, &it.Payload.CiphertextSHA256B64URL,
			&wrapOwner, &it.CreatedUTC, &it.UpdatedUTC); err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取条目失败")
			return
		}
		if !json.Valid([]byte(wrapOwner)) {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "信匣条目格式异常")
			return
		}
		index[it.ID] = len(items)
		it.WrappedDEKOwner = json.RawMessage(wrapOwner)
		it.Grants = make([]grantOut, 0)
		items = append(items, it)
	}
	if rows.Err() != nil || rows.Close() != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "信匣条目未读取完整")
		return
	}

	// Load all active grants in one query. A failed grant lookup must never
	// look like a private item, particularly when editing or revoking access.
	grants, err := tx.QueryContext(r.Context(), `
		SELECT g.item_id, g.bundle_id, g.recipient_id, g.delivery_mode, g.bundle_manifest_json, g.owner_signature_b64url
		FROM vault_item_grants g JOIN vault_items i ON i.id=g.item_id AND i.item_version=g.item_version
		WHERE g.status='ACTIVE' AND i.status='ACTIVE' ORDER BY g.rowid
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "暂时无法读取收信人")
		return
	}
	defer grants.Close()
	for grants.Next() {
		var g grantOut
		var id, manifest string
		if err := grants.Scan(&id, &g.BundleID, &g.RecipientID, &g.DeliveryMode, &manifest, &g.Signature); err != nil || !json.Valid([]byte(manifest)) {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "收信资料格式异常")
			return
		}
		i, ok := index[id]
		if !ok {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "信件和收信人不匹配")
			return
		}
		g.Manifest = json.RawMessage(manifest)
		items[i].Grants = append(items[i].Grants, g)
	}
	if grants.Err() != nil || grants.Close() != nil || tx.Commit() != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "收信资料未读取完整")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

type upsertVaultItemRequest struct {
	ID              string                    `json:"id"`
	Category        string                    `json:"category"`
	TitleLabel      string                    `json:"title_label"`
	OwnershipMode   string                    `json:"ownership_mode"` // RECIPIENTS | SELF_ONLY
	ItemVersion     int64                     `json:"item_version"`
	WrappedDEKOwner agcrypto.KeyWrapEnvelope  `json:"wrapped_dek_owner"`
	Payload         agcrypto.EncryptedPayload `json:"payload"`
	Grants          []agcrypto.SignedBundle   `json:"grants"`
}

func validateEncryptedPayloadStructure(p agcrypto.EncryptedPayload, itemID string, itemVersion int64) bool {
	nonce, err := agcrypto.DecodeBase64URL(p.NonceB64URL)
	if err != nil || len(nonce) != agcrypto.AESGCMNonceSize {
		return false
	}
	ct, err := agcrypto.DecodeBase64URL(p.CiphertextB64URL)
	if err != nil || len(ct) < agcrypto.AESGCMTagSize || len(ct) > agcrypto.MaxPayloadCiphertextSize {
		return false
	}
	aad, err := agcrypto.DecodeBase64URL(p.AADB64URL)
	if err != nil {
		return false
	}
	expectedAAD := agcrypto.BuildPayloadAAD(agcrypto.BundleSchemaVersion, itemID, itemVersion)
	if subtle.ConstantTimeCompare(aad, expectedAAD) != 1 {
		return false
	}
	wantHash, err := agcrypto.DecodeBase64URL(p.CiphertextSHA256B64URL)
	if err != nil || len(wantHash) != sha256.Size {
		return false
	}
	gotHash := sha256.Sum256(ct)
	return subtle.ConstantTimeCompare(gotHash[:], wantHash) == 1
}

func (s *Server) handleUpsertVaultItem(w http.ResponseWriter, r *http.Request) {
	var req upsertVaultItemRequest
	if err := decodeJSONBody(w, r, maxVaultBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "上传体积超过 38 MiB 上限，请缩小附件或减少单条接收人数量后重试")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if pathID := r.PathValue("id"); pathID != "" {
		req.ID = pathID
	}
	if req.ID == "" {
		req.ID = uuid.NewString()
	}
	if req.Category == "" {
		req.Category = "letter"
	}
	switch req.Category {
	case "letter", "accounts", "instructions", "attachment_bundle",
		"asset_finance", "membership_accounts", "memories_media", "cleanup_directive":
	default:
		writeErr(w, http.StatusBadRequest, "INVALID_CATEGORY", "不支持的遗愿/遗物分类")
		return
	}
	ownershipMode := strings.ToUpper(strings.TrimSpace(req.OwnershipMode))
	if ownershipMode == "" {
		if len(req.Grants) == 0 {
			ownershipMode = "SELF_ONLY"
		} else {
			ownershipMode = "RECIPIENTS"
		}
	}
	if ownershipMode != "RECIPIENTS" && ownershipMode != "SELF_ONLY" {
		writeErr(w, http.StatusBadRequest, "INVALID_OWNERSHIP_MODE", "ownership_mode 仅支持 RECIPIENTS 或 SELF_ONLY")
		return
	}
	if req.ItemVersion <= 0 {
		writeErr(w, http.StatusBadRequest, "INVALID_ITEM", "条目版本号须大于 0")
		return
	}
	if ownershipMode == "RECIPIENTS" && len(req.Grants) == 0 {
		writeErr(w, http.StatusBadRequest, "INVALID_ITEM", "指定接收人模式至少需要包含 1 份已签名的接收人密文包（如需仅自己封存备忘，请选择 SELF_ONLY）")
		return
	}
	if ownershipMode == "SELF_ONLY" && len(req.Grants) > 0 {
		writeErr(w, http.StatusBadRequest, "INVALID_ITEM", "仅自己封存（SELF_ONLY）条目不应携带接收人授权包")
		return
	}
	if !validateEncryptedPayloadStructure(req.Payload, req.ID, req.ItemVersion) {
		writeErr(w, http.StatusBadRequest, "INVALID_PAYLOAD", "密文载荷结构、长度、AAD 或 SHA-256 摘要校验失败")
		return
	}

	// Load Owner Ed25519 public key and strictly verify EVERY signed bundle before touching SQLite!
	var ownerPubB64 string
	if err := s.store.DB().QueryRowContext(r.Context(), `SELECT owner_sign_pub_b64url FROM owner_profile WHERE id = 1`).Scan(&ownerPubB64); err != nil {
		writeErr(w, http.StatusPreconditionFailed, "NOT_INITIALIZED", "系统尚未初始化")
		return
	}
	ownerPub, err := agcrypto.DecodeBase64URL(ownerPubB64)
	if err != nil || len(ownerPub) != ed25519.PublicKeySize {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Owner 公钥异常")
		return
	}
	for _, g := range req.Grants {
		if g.Manifest.IsDrill {
			writeErr(w, http.StatusBadRequest, "DRILL_NOT_ALLOWED_IN_VAULT", "演练包（is_drill=true）禁止存入正式遗愿保险箱")
			return
		}
		if g.Manifest.ItemID != req.ID || g.Manifest.ItemVersion != req.ItemVersion {
			writeErr(w, http.StatusBadRequest, "GRANT_MISMATCH", "授权包中的 item_id 或 item_version 与主条目不匹配")
			return
		}
		if g.Manifest.Payload != req.Payload {
			writeErr(w, http.StatusBadRequest, "PAYLOAD_MISMATCH", "授权包密文与主条目密文不一致")
			return
		}
		if err := agcrypto.ValidateAndVerifySignedBundle(ed25519.PublicKey(ownerPub), g); err != nil {
			writeErr(w, http.StatusBadRequest, "SIGNATURE_OR_SCHEMA_INVALID", "交付包 Ed25519 验签或密文结构校验失败："+err.Error())
			return
		}
	}
	if !validateKeyWrapEnvelope(req.WrappedDEKOwner) {
		writeErr(w, http.StatusBadRequest, "INVALID_OWNER_WRAP", "wrapped_dek_owner 格式或长度非法")
		return
	}

	wrapOwnerJSON, _ := json.Marshal(req.WrappedDEKOwner)
	now := s.engine.Clock().Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	var newRev int64

	err = s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		var prevVersion int64
		var prevStatus string
		prevErr := tx.QueryRowContext(r.Context(), `SELECT item_version, status FROM vault_items WHERE id = ?`, req.ID).Scan(&prevVersion, &prevStatus)
		if prevErr == nil {
			if prevStatus == "DELETED" {
				return errVaultItemChanged
			}
			if req.ItemVersion <= prevVersion {
				return errVaultItemChanged
			}
		}
		if prevErr != nil && !errors.Is(prevErr, sql.ErrNoRows) {
			return prevErr
		}
		// Verify EVERY grant targets an ACTIVE recipient with matching claim_key_id inside the same transaction!
		for _, g := range req.Grants {
			var rcptClaimKeyID string
			if err := tx.QueryRowContext(r.Context(), `
				SELECT claim_key_id FROM recipients WHERE id = ? AND status = 'ACTIVE'
			`, g.Manifest.RecipientID).Scan(&rcptClaimKeyID); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return errVaultRecipientChanged
				}
				return err
			}
			if rcptClaimKeyID != g.Manifest.WrappedDEK.ClaimKeyID {
				return errVaultRecipientChanged
			}
		}
		// Cancel any unsent outbox deliveries for superseded item versions
		if _, err := engine.CancelPendingOutboxForRecipientItemTx(r.Context(), tx, "", req.ID, now); err != nil {
			return err
		}

		if errors.Is(prevErr, sql.ErrNoRows) {
			if _, err := tx.ExecContext(r.Context(), `
				INSERT INTO vault_items (
					id, category, title_label, ownership_mode, item_version, schema_version, crypto_suite,
					payload_nonce_b64url, payload_ciphertext_b64url, payload_aad_b64url, payload_sha256_b64url,
					wrapped_dek_owner_json, status, created_utc, updated_utc
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'ACTIVE', ?, ?)
			`, req.ID, req.Category, strings.TrimSpace(req.TitleLabel), ownershipMode, req.ItemVersion,
				agcrypto.BundleSchemaVersion, agcrypto.CryptoSuiteV1,
				req.Payload.NonceB64URL, req.Payload.CiphertextB64URL, req.Payload.AADB64URL, req.Payload.CiphertextSHA256B64URL,
				string(wrapOwnerJSON), nowStr, nowStr); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(r.Context(), `
				UPDATE vault_items
				SET category = ?, title_label = ?, ownership_mode = ?, item_version = ?,
				    payload_nonce_b64url = ?, payload_ciphertext_b64url = ?, payload_aad_b64url = ?, payload_sha256_b64url = ?,
				    wrapped_dek_owner_json = ?, status = 'ACTIVE', updated_utc = ?
				WHERE id = ?
			`, req.Category, strings.TrimSpace(req.TitleLabel), ownershipMode, req.ItemVersion,
				req.Payload.NonceB64URL, req.Payload.CiphertextB64URL, req.Payload.AADB64URL, req.Payload.CiphertextSHA256B64URL,
				string(wrapOwnerJSON), nowStr, req.ID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(r.Context(), `
				UPDATE vault_item_grants SET status = 'SUPERSEDED' WHERE item_id = ? AND status = 'ACTIVE'
			`, req.ID); err != nil {
				return err
			}
		}

		for _, g := range req.Grants {
			mCanon, err := agcrypto.MarshalCanonicalJSON(g.Manifest)
			if err != nil {
				return err
			}
			wrapRcptJSON, _ := json.Marshal(g.Manifest.WrappedDEK)
			if _, err := tx.ExecContext(r.Context(), `
				INSERT INTO vault_item_grants (
					id, item_id, item_version, recipient_id, delivery_mode, bundle_id,
					wrapped_dek_recipient_json, bundle_manifest_json, owner_signature_b64url, status, created_utc
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'ACTIVE', ?)
			`, uuid.NewString(), req.ID, req.ItemVersion, g.Manifest.RecipientID, g.Manifest.WrappedDEK.Mode,
				g.Manifest.BundleID, string(wrapRcptJSON), string(mCanon), g.OwnerSignatureB64URL, nowStr); err != nil {
				return err
			}
		}

		var revErr error
		newRev, revErr = engine.BumpEmergencyBundleRevisionTx(r.Context(), tx)
		if revErr != nil {
			return revErr
		}
		var epoch int64
		_ = tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err := store.AppendAuditTx(r.Context(), tx, epoch, "VAULT_ITEM_SAVED", "OWNER", "owner-1", map[string]any{
			"item_id":                   req.ID,
			"ownership_mode":            ownershipMode,
			"item_version":              req.ItemVersion,
			"grants_count":              len(req.Grants),
			"emergency_bundle_revision": newRev,
		}, now)
		return err
	})
	if err != nil {
		switch {
		case errors.Is(err, errVaultItemChanged):
			writeErr(w, http.StatusConflict, "VAULT_SAVE_FAILED", "内容已在别处更改。请先留存本次编辑，再刷新核对。")
		case errors.Is(err, errVaultRecipientChanged):
			writeErr(w, http.StatusConflict, "VAULT_SAVE_FAILED", "收信人或纸卡已变更，请刷新后重新选择。")
		case errors.Is(err, engine.ErrAlreadyReleased):
			writeErr(w, http.StatusConflict, "ALREADY_RELEASED", "交付已开始，无法修改。")
		default:
			writeErr(w, http.StatusInternalServerError, "VAULT_SAVE_FAILED", "暂时无法保存，请保留编辑并刷新核对。")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":                        req.ID,
		"ownership_mode":            ownershipMode,
		"item_version":              req.ItemVersion,
		"emergency_bundle_revision": newRev,
	})
}

// A normal delete can use If-Match to reject stale UI actions. A delete as
// part of revocation additionally needs an exact, exclusive active grant.
func deleteVaultItemTx(ctx context.Context, tx *sql.Tx, id, ifMatch, soleRecipient string, now time.Time) error {
	var version int64
	if err := tx.QueryRowContext(ctx, `SELECT item_version FROM vault_items WHERE id=? AND status='ACTIVE'`, id).Scan(&version); err != nil {
		return err
	}
	if ifMatch != "" && ifMatch != fmt.Sprintf(`"%d"`, version) {
		return errVaultItemChanged
	}
	if soleRecipient != "" {
		var total, matching int
		err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(CASE WHEN recipient_id=? AND item_version=? THEN 1 END)
			FROM vault_item_grants WHERE item_id=? AND status='ACTIVE'`, soleRecipient, version, id).Scan(&total, &matching)
		if err != nil {
			return err
		}
		if total != 1 || matching != 1 {
			return errVaultItemChanged
		}
	}
	if _, err := engine.CancelPendingOutboxForRecipientItemTx(ctx, tx, "", id, now); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE vault_items SET status='DELETED',updated_utc=?
		WHERE id=? AND status='ACTIVE' AND item_version=?`, now.Format(store.TimeFormatUTC), id, version)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errVaultItemChanged
	}
	if _, err := tx.ExecContext(ctx, `UPDATE vault_item_grants SET status='REVOKED' WHERE item_id=? AND status='ACTIVE'`, id); err != nil {
		return err
	}
	if _, err := engine.BumpEmergencyBundleRevisionTx(ctx, tx); err != nil {
		return err
	}
	var epoch int64
	if err := tx.QueryRowContext(ctx, `SELECT state_epoch FROM pulse_state WHERE id=1`).Scan(&epoch); err != nil {
		return err
	}
	_, err = store.AppendAuditTx(ctx, tx, epoch, "VAULT_ITEM_DELETED", "OWNER", "owner-1", map[string]any{"item_id": id, "item_version": version}, now)
	return err
}

func (s *Server) handleDeleteVaultItem(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	now := s.engine.Clock().Now().UTC()
	err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		return deleteVaultItemTx(r.Context(), tx, id, r.Header.Get("If-Match"), "", now)
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "条目不存在")
	case errors.Is(err, errVaultItemChanged):
		writeErr(w, http.StatusConflict, "VAULT_ITEM_CHANGED", "内容已在别处更改。请刷新确认后再删除。")
	case errors.Is(err, engine.ErrAlreadyReleased):
		writeErr(w, http.StatusConflict, "ALREADY_RELEASED", "交付已开始，无法删除。")
	case err != nil:
		writeErr(w, http.StatusConflict, "DELETE_FAILED", "暂时无法删除，请刷新后核对。")
	default:
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
	}
}

func (s *Server) handleEmergencyArchive(w http.ResponseWriter, r *http.Request) {
	tx, err := s.store.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "无法打开归档")
		return
	}
	defer tx.Rollback()
	var revision int64
	if err := tx.QueryRowContext(r.Context(), "SELECT emergency_bundle_revision FROM pulse_state WHERE id = 1").Scan(&revision); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "无法读取归档版本")
		return
	}
	rows, err := tx.QueryContext(r.Context(), `
		SELECT g.bundle_id, g.item_id, g.item_version, r.label, r.email, g.bundle_manifest_json, g.owner_signature_b64url
		FROM vault_item_grants g
		JOIN vault_items i ON i.id = g.item_id AND i.item_version = g.item_version AND i.status = 'ACTIVE'
		JOIN recipients r ON r.id = g.recipient_id AND r.status = 'ACTIVE'
		WHERE g.status = 'ACTIVE'
		ORDER BY g.created_utc ASC
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "导出失败")
		return
	}
	defer rows.Close()
	type entry struct {
		BundleID       string          `json:"bundle_id"`
		ItemID         string          `json:"item_id"`
		ItemVersion    int64           `json:"item_version"`
		RecipientLabel string          `json:"recipient_label"`
		RecipientEmail string          `json:"recipient_email"`
		SignedBundle   json.RawMessage `json:"signed_bundle"`
	}
	bundles := make([]entry, 0)
	for rows.Next() {
		var e entry
		var mJSON, sig string
		if err := rows.Scan(&e.BundleID, &e.ItemID, &e.ItemVersion, &e.RecipientLabel, &e.RecipientEmail, &mJSON, &sig); err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取归档失败")
			return
		}
		if !json.Valid([]byte(mJSON)) {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "密文包格式异常，未导出归档")
			return
		}
		e.SignedBundle = json.RawMessage(fmt.Sprintf(`{"manifest":%s,"owner_signature_b64url":%q}`, mJSON, sig))
		bundles = append(bundles, e)
	}
	if rows.Err() != nil || rows.Close() != nil || tx.Commit() != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "未完整读取归档，请重试")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"exported_utc":              s.engine.Clock().Now().UTC().Format(store.TimeFormatUTC),
		"emergency_bundle_revision": revision,
		"offline_decryptor_sha256":  decryptor.SHA256Hex(),
		"warning":                   "请仅将此加密应急归档托管在接收人生前无法访问的非受益执行人存储域中",
		"bundles":                   bundles,
	})
}

func (s *Server) handleOfflineDecryptor(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Afterglow-SHA256", decryptor.SHA256Hex())
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="afterglow-decrypt.html"`)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(decryptor.HTMLBytes())
}

// Witnesses & Public Verification
func (s *Server) handleListWitnesses(w http.ResponseWriter, r *http.Request) {
	rows, err := s.store.DB().QueryContext(r.Context(), `
		SELECT id, display_name, email, status, failed_attempts, locked_until_utc, last_contact_verified_utc, created_utc
		FROM witnesses ORDER BY created_utc DESC
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "查询见证人失败")
		return
	}
	defer rows.Close()
	type wit struct {
		ID                     string `json:"id"`
		DisplayName            string `json:"display_name"`
		Email                  string `json:"email"`
		Status                 string `json:"status"`
		FailedAttempts         int64  `json:"failed_attempts"`
		LockedUntilUTC         string `json:"locked_until_utc"`
		LastContactVerifiedUTC string `json:"last_contact_verified_utc"`
		CreatedUTC             string `json:"created_utc"`
	}
	list := make([]wit, 0)
	for rows.Next() {
		var x wit
		if err := rows.Scan(&x.ID, &x.DisplayName, &x.Email, &x.Status, &x.FailedAttempts, &x.LockedUntilUTC, &x.LastContactVerifiedUTC, &x.CreatedUTC); err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取失败")
			return
		}
		list = append(list, x)
	}
	if rows.Err() != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "见证人未读取完整，请重试")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateWitness(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
		Passphrase  string `json:"passphrase"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if strings.TrimSpace(req.DisplayName) == "" || !isValidBareEmail(req.Email) {
		writeErr(w, http.StatusBadRequest, "INVALID_PARAMS", "请提供见证人称呼与有效邮箱")
		return
	}
	passphrase := strings.TrimSpace(req.Passphrase)
	generated := false
	if passphrase == "" {
		raw, err := agcrypto.RandomBytes(16)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "生成高熵核实码失败")
			return
		}
		passphrase = "AGWT-" + agcrypto.EncodeBase64URL(raw)
		generated = true
	} else if len(passphrase) < 12 {
		writeErr(w, http.StatusBadRequest, "WEAK_PASSPHRASE", "见证人核实码长度不得少于 12 位（留空将自动生成 128-bit 高熵核实码）")
		return
	}

	hash, err := engine.HashSecretArgon2id(passphrase)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "口令哈希失败")
		return
	}
	id := uuid.NewString()
	now := s.engine.Clock().Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	err = s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `
			INSERT INTO witnesses (id, display_name, email, passphrase_hash, status, created_utc, updated_utc)
			VALUES (?, ?, ?, ?, 'ACTIVE', ?, ?)
		`, id, strings.TrimSpace(req.DisplayName), strings.TrimSpace(strings.ToLower(req.Email)), hash, nowStr, nowStr); err != nil {
			return err
		}
		var epoch int64
		_ = tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err := store.AppendAuditTx(r.Context(), tx, epoch, "WITNESS_CREATED", "OWNER", "owner-1", map[string]any{"witness_id": id}, now)
		return err
	})
	if err != nil {
		writeErr(w, http.StatusConflict, "CREATE_WITNESS_FAILED", "添加见证人失败（邮箱可能已存在）")
		return
	}
	resp := map[string]any{"id": id}
	if generated {
		resp["generated_passphrase"] = passphrase
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleRevokeWitness(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	now := s.engine.Clock().Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `UPDATE witnesses SET status = 'REVOKED', updated_utc = ? WHERE id = ?`, nowStr, id)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff == 0 {
			return sql.ErrNoRows
		}
		_, _ = tx.ExecContext(r.Context(), `UPDATE verification_tokens SET consumed_utc = ?, raw_token_ephemeral = '' WHERE witness_id = ? AND consumed_utc = ''`, nowStr, id)
		var epoch int64
		_ = tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err = store.AppendAuditTx(r.Context(), tx, epoch, "WITNESS_REVOKED", "OWNER", "owner-1", map[string]any{"witness_id": id}, now)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "见证人不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "REVOKE_FAILED", "暂时无法移除，请刷新后核对。")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

func (s *Server) handleVerifyInspect(w http.ResponseWriter, r *http.Request) {
	if !s.verifyLimiter.Allow("verify-inspect:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁")
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	info, err := s.engine.InspectWitnessToken(r.Context(), strings.TrimSpace(req.Token))
	if errors.Is(err, engine.ErrInvalidToken) || errors.Is(err, engine.ErrNotInExpectedState) {
		writeErr(w, http.StatusUnauthorized, "INVALID_TOKEN", "核实链接已失效、过期或当前阶段已变更")
		return
	}
	if err != nil {
		log.Printf("afterglow: verify inspect error: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "核实查询失败")
		return
	}
	// Minimize pre-auth metadata disclosure: expose only allowed decisions for this link without leaking internal epoch or owner identity.
	allowedDecisions := []string{}
	switch info.ActionScope {
	case "OBJECTION_VETO":
		allowedDecisions = []string{"VETOED"}
	case "VERIFY_STAGE":
		if info.Status == engine.StatusReviewRequired {
			allowedDecisions = []string{"CONFIRMED"}
		} else {
			allowedDecisions = []string{"CONFIRMED", "VETOED"}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"witness_name":      info.WitnessName,
		"action_scope":      info.ActionScope,
		"allowed_decisions": allowedDecisions,
		"expires_utc":       info.ExpiresUTC,
	})
}

func (s *Server) handleVerifySubmit(w http.ResponseWriter, r *http.Request) {
	if !s.verifyLimiter.Allow("verify-submit:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "提交过于频繁，请稍后再试")
		return
	}
	var req struct {
		Token      string `json:"token"`
		Passphrase string `json:"passphrase"`
		Decision   string `json:"decision"`
		Note       string `json:"note"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	ps, err := s.engine.SubmitWitnessDecision(r.Context(), strings.TrimSpace(req.Token), strings.TrimSpace(req.Passphrase), req.Decision, req.Note, nil)
	if errors.Is(err, engine.ErrArgon2Busy) {
		writeErr(w, http.StatusServiceUnavailable, "SERVICE_BUSY", "核实队列繁忙，请几秒后重试")
		return
	}
	if errors.Is(err, engine.ErrInvalidPassphrase) {
		writeErr(w, http.StatusUnauthorized, "INVALID_PASSPHRASE", "核实码不正确，请核对生前约定核实码")
		return
	}
	if errors.Is(err, engine.ErrWitnessLocked) {
		writeErr(w, http.StatusTooManyRequests, "WITNESS_LOCKED", "确认尝试错误次数过多，已临时锁定 15 分钟（否决操作不受锁定限制）")
		return
	}
	if errors.Is(err, engine.ErrInvalidToken) || errors.Is(err, engine.ErrNotInExpectedState) {
		writeErr(w, http.StatusConflict, "TOKEN_OR_STATE_INVALID", "令牌已失效或当前阶段不允许该操作")
		return
	}
	if err != nil {
		log.Printf("afterglow: verify submit error: %v", err)
		writeErr(w, http.StatusInternalServerError, "SUBMIT_FAILED", "提交核实失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": ps.Status, "state_epoch": ps.StateEpoch})
}

func (s *Server) handleExecutorEscalate(w http.ResponseWriter, r *http.Request) {
	if !s.verifyLimiter.Allow("exec:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁")
		return
	}
	var req struct {
		ExecutorID     string `json:"executor_id"`
		ExecutorSecret string `json:"executor_secret"`
		Justification  string `json:"justification"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	ps, err := s.engine.EscalateAnomalyToReview(r.Context(), req.ExecutorID, req.ExecutorSecret, req.Justification)
	if errors.Is(err, engine.ErrUnauthorizedExecutor) {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED_EXECUTOR", "非受益执行人凭据校验失败")
		return
	}
	if err != nil {
		log.Printf("afterglow: executor escalate error: %v", err)
		writeErr(w, http.StatusConflict, "ESCALATE_FAILED", "当前状态无法升级人工复核")
		return
	}
	writeJSON(w, http.StatusOK, ps)
}

func (s *Server) handleExecutorResolveReview(w http.ResponseWriter, r *http.Request) {
	if !s.verifyLimiter.Allow("exec-resolve:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁")
		return
	}
	var req struct {
		ExecutorID     string `json:"executor_id"`
		ExecutorSecret string `json:"executor_secret"`
		Justification  string `json:"justification"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	ps, err := s.engine.ResolveReviewToObjectionWindow(r.Context(), req.ExecutorID, req.ExecutorSecret, req.Justification)
	if errors.Is(err, engine.ErrUnauthorizedExecutor) {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED_EXECUTOR", "非受益执行人凭据校验失败")
		return
	}
	if err != nil {
		log.Printf("afterglow: executor resolve error: %v", err)
		writeErr(w, http.StatusConflict, "RESOLVE_REVIEW_FAILED", "当前争议状态尚不满足解除条件")
		return
	}
	writeJSON(w, http.StatusOK, ps)
}

// Official Legacy Checklist
func (s *Server) handleListChecklist(w http.ResponseWriter, r *http.Request) {
	rows, err := s.store.DB().QueryContext(r.Context(), `
		SELECT key, title, provider, status, notes, last_reviewed_utc, updated_utc
		FROM official_legacy_checklist ORDER BY key ASC
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取清单失败")
		return
	}
	defer rows.Close()
	type item struct {
		Key             string `json:"key"`
		Title           string `json:"title"`
		Provider        string `json:"provider"`
		Status          string `json:"status"`
		Notes           string `json:"notes"`
		LastReviewedUTC string `json:"last_reviewed_utc"`
		UpdatedUTC      string `json:"updated_utc"`
	}
	list := make([]item, 0)
	for rows.Next() {
		var x item
		if err := rows.Scan(&x.Key, &x.Title, &x.Provider, &x.Status, &x.Notes, &x.LastReviewedUTC, &x.UpdatedUTC); err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "清单未读取完整，请重试")
			return
		}
		list = append(list, x)
	}
	if rows.Err() != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "清单未读取完整，请重试")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleUpdateChecklist(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	var req struct {
		Status string `json:"status"`
		Notes  string `json:"notes"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	nowStr := s.engine.Clock().Now().UTC().Format(store.TimeFormatUTC)
	res, err := s.store.DB().ExecContext(r.Context(), `
		UPDATE official_legacy_checklist SET status = ?, notes = ?, last_reviewed_utc = ?, updated_utc = ? WHERE key = ?
	`, req.Status, req.Notes, nowStr, nowStr, key)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "UPDATE_FAILED", "状态值无效")
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "清单项不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"updated": true})
}

// External Anchors
func (s *Server) handleListAnchors(w http.ResponseWriter, r *http.Request) {
	rows, err := s.store.DB().QueryContext(r.Context(), `
		SELECT id, label, kind, endpoint_url, last_synced_epoch, last_synced_audit_seq, last_synced_revision, last_sync_utc, last_error, enabled, created_utc
		FROM anchor_peers ORDER BY created_utc DESC
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取锚点失败")
		return
	}
	defer rows.Close()
	type peer struct {
		ID                 string `json:"id"`
		Label              string `json:"label"`
		Kind               string `json:"kind"`
		EndpointURL        string `json:"endpoint_url"`
		LastSyncedEpoch    int64  `json:"last_synced_epoch"`
		LastSyncedAuditSeq int64  `json:"last_synced_audit_seq"`
		LastSyncedRevision int64  `json:"last_synced_revision"`
		LastSyncUTC        string `json:"last_sync_utc"`
		LastError          string `json:"last_error"`
		Enabled            bool   `json:"enabled"`
		CreatedUTC         string `json:"created_utc"`
	}
	list := make([]peer, 0)
	for rows.Next() {
		var p peer
		var en int
		if err := rows.Scan(&p.ID, &p.Label, &p.Kind, &p.EndpointURL, &p.LastSyncedEpoch, &p.LastSyncedAuditSeq, &p.LastSyncedRevision, &p.LastSyncUTC, &p.LastError, &en, &p.CreatedUTC); err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "节点未读取完整，请重试")
			return
		}
		p.Enabled = en != 0
		list = append(list, p)
	}
	if rows.Err() != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "节点未读取完整，请重试")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateAnchor(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label        string `json:"label"`
		Kind         string `json:"kind"`
		EndpointURL  string `json:"endpoint_url"`
		SharedSecret string `json:"shared_secret"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if strings.TrimSpace(req.Label) == "" || strings.TrimSpace(req.EndpointURL) == "" {
		writeErr(w, http.StatusBadRequest, "INVALID_PARAMS", "请提供节点名称和同步端点")
		return
	}
	if req.Kind == "" {
		req.Kind = "VPS_WATCHDOG"
	}
	switch req.Kind {
	case "VPS_WATCHDOG", "FREE_EDGE", "OBJECT_STORAGE", "LOCAL_MOCK":
	default:
		writeErr(w, http.StatusBadRequest, "INVALID_ANCHOR_KIND", "锚点类型仅限 VPS_WATCHDOG / FREE_EDGE / OBJECT_STORAGE / LOCAL_MOCK")
		return
	}
	if err := engine.ValidateWebhookURL(req.EndpointURL, s.cfg.DebugMode); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_ANCHOR_URL", "生产环境外部锚点必须使用公网 HTTPS 地址（防明文泄露 SharedSecret 与 SSRF）")
		return
	}
	id := uuid.NewString()
	now := s.engine.Clock().Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	labelTrimmed := strings.TrimSpace(req.Label)
	endpointTrimmed := strings.TrimSpace(req.EndpointURL)
	if err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `
			INSERT INTO anchor_peers (id, label, kind, endpoint_url, shared_secret, enabled, created_utc)
			VALUES (?, ?, ?, ?, ?, 1, ?)
		`, id, labelTrimmed, req.Kind, endpointTrimmed, req.SharedSecret, nowStr); err != nil {
			return err
		}
		var epoch int64
		_ = tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err := store.AppendAuditTx(r.Context(), tx, epoch, "ANCHOR_ADDED", "OWNER", "owner-1", map[string]any{
			"anchor_id": id,
			"label":     labelTrimmed,
			"kind":      req.Kind,
		}, now)
		return err
	}); err != nil {
		writeErr(w, http.StatusBadRequest, "CREATE_ANCHOR_FAILED", "创建锚点失败（类型仅限 VPS_WATCHDOG / FREE_EDGE / OBJECT_STORAGE / LOCAL_MOCK）")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) handleDeleteAnchor(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	now := s.engine.Clock().Now().UTC()
	errNotFound := errors.New("anchor not found")
	if err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		var label, kind string
		if err := tx.QueryRowContext(r.Context(), `SELECT label, kind FROM anchor_peers WHERE id = ?`, id).Scan(&label, &kind); errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		} else if err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM anchor_peers WHERE id = ?`, id); err != nil {
			return err
		}
		var epoch int64
		_ = tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err := store.AppendAuditTx(r.Context(), tx, epoch, "ANCHOR_REMOVED", "OWNER", "owner-1", map[string]any{
			"anchor_id": id,
			"label":     label,
			"kind":      kind,
		}, now)
		return err
	}); errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "锚点不存在")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "删除失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleSyncAnchors(w http.ResponseWriter, r *http.Request) {
	result, err := s.engine.SyncAnchors(r.Context())
	if err != nil {
		log.Printf("afterglow: sync anchors error: %v", err)
		writeErr(w, http.StatusBadGateway, "ANCHOR_SYNC_FAILED", "外部锚点同步失败，请检查节点地址与密钥后重试")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"synced": result.Total > 0 && result.Synced == result.Total,
		"total":  result.Total, "succeeded": result.Synced,
	})
}

// Health Reports
func (s *Server) handleListHealthReports(w http.ResponseWriter, r *http.Request) {
	rows, err := s.store.DB().QueryContext(r.Context(), `SELECT report_json FROM health_checks ORDER BY checked_utc DESC LIMIT 10`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "查询体检报告失败")
		return
	}
	defer rows.Close()
	list := make([]json.RawMessage, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil || !json.Valid([]byte(raw)) {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "体检报告未读取完整，请重试")
			return
		}
		list = append(list, json.RawMessage(raw))
	}
	if rows.Err() != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "体检报告未读取完整，请重试")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleRunHealthCheck(w http.ResponseWriter, r *http.Request) {
	rep, err := s.engine.RunHealthCheck(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "HEALTH_CHECK_FAILED", "体检未完成，请稍后重试。")
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleGetInfraRenewal(w http.ResponseWriter, r *http.Request) {
	meta, err := s.engine.GetInfraRenewalMeta(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取域名与服务器续费信息失败")
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

func (s *Server) handleUpdateInfraRenewal(w http.ResponseWriter, r *http.Request) {
	var req engine.InfraRenewalMeta
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	saved, err := s.engine.SaveInfraRenewalMeta(r.Context(), req, "owner-1")
	if err != nil {
		if errors.Is(err, engine.ErrInvalidRenewalDate) {
			writeErr(w, http.StatusBadRequest, "INVALID_RENEWAL_DATE", "到期日期格式需为 YYYY-MM-DD")
			return
		}
		log.Printf("afterglow: save infra renewal meta error: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "保存域名与服务器续费信息失败")
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func isValidBareEmail(raw string) bool {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n<>,;") {
		return false
	}
	addr, err := mail.ParseAddress(raw)
	if err != nil || addr.Address != raw || !strings.Contains(addr.Address, "@") {
		return false
	}
	parts := strings.Split(addr.Address, "@")
	return len(parts) == 2 && parts[0] != "" && parts[1] != ""
}

// Audit & Outbox (redacted, never leaks tokens)
func (s *Server) handleListAuditEvents(w http.ResponseWriter, r *http.Request) {
	var maxSeq int64
	var headHash string
	var chainErr error
	if r.URL.Query().Get("full") == "1" {
		maxSeq, headHash, chainErr = s.store.VerifyAuditChain(r.Context())
	} else {
		maxSeq, headHash, chainErr = s.store.VerifyAuditChainIncremental(r.Context())
	}
	rows, err := s.store.DB().QueryContext(r.Context(), `
		SELECT seq, state_epoch, event_type, actor_type, actor_id, payload_canonical_json, prev_hash_b64url, event_hash_b64url, created_utc
		FROM audit_events ORDER BY seq DESC LIMIT 100
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取审计日志失败")
		return
	}
	defer rows.Close()
	events := make([]store.AuditEvent, 0)
	for rows.Next() {
		var e store.AuditEvent
		if err := rows.Scan(&e.Seq, &e.StateEpoch, &e.EventType, &e.ActorType, &e.ActorID, &e.PayloadCanonicalJSON, &e.PrevHashB64URL, &e.EventHashB64URL, &e.CreatedUTC); err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "操作日志未读取完整，请重试")
			return
		}
		events = append(events, e)
	}
	if rows.Err() != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "操作日志未读取完整，请重试")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"chain_valid":     chainErr == nil,
		"chain_max_seq":   maxSeq,
		"chain_head_hash": headHash,
		"events":          events,
	})
}

func (s *Server) handleListOutbox(w http.ResponseWriter, r *http.Request) {
	rows, err := s.store.DB().QueryContext(r.Context(), `
		SELECT id, state_epoch, release_id, bundle_id, item_id, item_version, recipient_id,
		       kind, channel_id, target_email, rfc_message_id, subject, attachment_name,
		       status, provider_message_id, attempt_count, next_retry_utc, accepted_utc, last_error, created_utc, updated_utc
		FROM outbox_deliveries ORDER BY created_utc DESC LIMIT 100
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取发件箱失败")
		return
	}
	defer rows.Close()
	list := make([]engine.OutboxItem, 0)
	for rows.Next() {
		var o engine.OutboxItem
		if err := rows.Scan(&o.ID, &o.StateEpoch, &o.ReleaseID, &o.BundleID, &o.ItemID, &o.ItemVersion, &o.RecipientID,
			&o.Kind, &o.ChannelID, &o.TargetEmail, &o.RFCMessageID, &o.Subject, &o.AttachmentName,
			&o.Status, &o.ProviderMessageID, &o.AttemptCount, &o.NextRetryUTC, &o.AcceptedUTC, &o.LastError, &o.CreatedUTC, &o.UpdatedUTC); err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "发件记录未读取完整，请重试")
			return
		}
		list = append(list, o)
	}
	if rows.Err() != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "发件记录未读取完整，请重试")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// Controlled Debug & Workbench endpoints (only enabled when cfg.DebugMode == true)
func (s *Server) handleDebugMailbox(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.DebugMode {
		writeErr(w, http.StatusForbidden, "DEBUG_DISABLED", "调试工作台已关闭")
		return
	}
	rows, err := s.store.DB().QueryContext(r.Context(), `
		SELECT id, outbox_id, rfc_message_id, provider_message_id, to_email, subject, body_text, attachment_name, attachment_json, received_utc
		FROM mock_mailbox ORDER BY rowid DESC LIMIT 50
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取模拟收件箱失败")
		return
	}
	defer rows.Close()
	type mail struct {
		ID                string `json:"id"`
		OutboxID          string `json:"outbox_id"`
		RFCMessageID      string `json:"rfc_message_id"`
		ProviderMessageID string `json:"provider_message_id"`
		ToEmail           string `json:"to_email"`
		Subject           string `json:"subject"`
		BodyText          string `json:"body_text"`
		AttachmentName    string `json:"attachment_name"`
		AttachmentJSON    string `json:"attachment_json"`
		ReceivedUTC       string `json:"received_utc"`
	}
	list := make([]mail, 0)
	for rows.Next() {
		var m mail
		if err := rows.Scan(&m.ID, &m.OutboxID, &m.RFCMessageID, &m.ProviderMessageID, &m.ToEmail, &m.Subject, &m.BodyText, &m.AttachmentName, &m.AttachmentJSON, &m.ReceivedUTC); err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "模拟邮箱未读取完整，请重试")
			return
		}
		list = append(list, m)
	}
	if rows.Err() != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "模拟邮箱未读取完整，请重试")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleDebugTick(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.DebugMode {
		writeErr(w, http.StatusForbidden, "DEBUG_DISABLED", "调试工作台已关闭")
		return
	}
	ps, err := s.engine.Tick(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "TICK_FAILED", err.Error())
		return
	}
	dispatched, err := s.engine.ProcessOutboxOnce(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "OUTBOX_FAILED", err.Error())
		return
	}
	whDispatched, _ := s.engine.ProcessAgentWebhooksOnce(r.Context())
	notifDispatched, _ := s.engine.ProcessNotificationDeliveriesOnce(r.Context())
	pubDispatched, _ := s.engine.ProcessPublicPublishJobsOnce(r.Context())
	ps, _ = s.engine.GetPulseState(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"pulse":                   ps,
		"outbox_dispatched":       dispatched,
		"webhook_dispatched":      whDispatched,
		"notification_dispatched": notifDispatched,
		"public_jobs_dispatched":  pubDispatched,
		"server_time_utc":         s.engine.Clock().Now().UTC().Format(store.TimeFormatUTC),
	})
}

func (s *Server) handleDebugAdvanceClock(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.DebugMode || s.cfg.AdjustableClk == nil {
		writeErr(w, http.StatusForbidden, "DEBUG_DISABLED", "时间模拟仅在调试模式下可用")
		return
	}
	var req struct {
		Seconds     int64 `json:"seconds"`
		AutoStepSec int64 `json:"auto_step_sec"` // optional: step incrementally to simulate normal online passage
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if req.Seconds == 0 || req.Seconds > 365*24*3600 || req.Seconds < -30*24*3600 {
		writeErr(w, http.StatusBadRequest, "INVALID_OFFSET", "单次推进步长须在 -30 天 至 +365 天 之间")
		return
	}
	if req.AutoStepSec > 0 && req.Seconds > 0 {
		steps := req.Seconds / req.AutoStepSec
		if steps > 200 {
			writeErr(w, http.StatusBadRequest, "TOO_MANY_STEPS", "自动分步次数不能超过 200 步")
			return
		}
		rem := req.Seconds % req.AutoStepSec
		for i := int64(0); i < steps; i++ {
			s.cfg.AdjustableClk.Advance(time.Duration(req.AutoStepSec) * time.Second)
			_, _ = s.engine.Tick(r.Context())
			_, _ = s.engine.ProcessOutboxOnce(r.Context())
			_, _ = s.engine.ProcessNotificationDeliveriesOnce(r.Context())
			_, _ = s.engine.ProcessAgentWebhooksOnce(r.Context())
			_, _ = s.engine.ProcessPublicPublishJobsOnce(r.Context())
		}
		if rem > 0 {
			s.cfg.AdjustableClk.Advance(time.Duration(rem) * time.Second)
			_, _ = s.engine.Tick(r.Context())
			_, _ = s.engine.ProcessOutboxOnce(r.Context())
			_, _ = s.engine.ProcessNotificationDeliveriesOnce(r.Context())
			_, _ = s.engine.ProcessAgentWebhooksOnce(r.Context())
			_, _ = s.engine.ProcessPublicPublishJobsOnce(r.Context())
		}
	} else {
		s.cfg.AdjustableClk.Advance(time.Duration(req.Seconds) * time.Second)
		_, _ = s.engine.Tick(r.Context())
		_, _ = s.engine.ProcessOutboxOnce(r.Context())
		_, _ = s.engine.ProcessNotificationDeliveriesOnce(r.Context())
		_, _ = s.engine.ProcessAgentWebhooksOnce(r.Context())
		_, _ = s.engine.ProcessPublicPublishJobsOnce(r.Context())
	}
	ps, _ := s.engine.GetPulseState(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"pulse":            ps,
		"server_time_utc":  s.engine.Clock().Now().UTC().Format(store.TimeFormatUTC),
		"clock_offset_sec": s.cfg.AdjustableClk.OffsetSeconds(),
	})
}

func (s *Server) handleDebugResetClock(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.DebugMode || s.cfg.AdjustableClk == nil {
		writeErr(w, http.StatusForbidden, "DEBUG_DISABLED", "调试模式未启用")
		return
	}
	s.cfg.AdjustableClk.Reset()
	writeJSON(w, http.StatusOK, map[string]any{
		"server_time_utc":  s.engine.Clock().Now().UTC().Format(store.TimeFormatUTC),
		"clock_offset_sec": 0,
	})
}
