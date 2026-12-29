package server

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/afterglow-project/afterglow/internal/engine"
)

func (s *Server) handleEvidenceStrength(w http.ResponseWriter, r *http.Request) {
	rep, err := s.engine.ComputeEvidenceStrength(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "无法评估存活证据强度")
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleListNotificationChannels(w http.ResponseWriter, r *http.Request) {
	list, err := s.engine.ListNotificationChannels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取通知通道失败")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateNotificationChannel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label       string         `json:"label"`
		Kind        string         `json:"kind"`
		StageFilter string         `json:"stage_filter"`
		EndpointURL string         `json:"endpoint_url"`
		SecretToken string         `json:"secret_token"`
		ExtraConfig map[string]any `json:"extra_config"`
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
	ch, err := s.engine.CreateNotificationChannel(r.Context(), engine.CreateNotifyChannelParams{
		Label:         req.Label,
		Kind:          req.Kind,
		StageFilter:   req.StageFilter,
		EndpointURL:   req.EndpointURL,
		SecretToken:   req.SecretToken,
		ExtraConfig:   req.ExtraConfig,
		Enabled:       enabled,
		AllowInsecure: s.cfg.DebugMode,
	}, "owner-1")
	if errors.Is(err, engine.ErrInvalidNotifyChannel) || errors.Is(err, engine.ErrInvalidWebhookURL) {
		writeErr(w, http.StatusBadRequest, "INVALID_CHANNEL", err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "CREATE_CHANNEL_FAILED", "创建通知通道失败")
		return
	}
	writeJSON(w, http.StatusCreated, ch)
}

func (s *Server) handleUpdateNotificationChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Label       *string        `json:"label"`
		StageFilter *string        `json:"stage_filter"`
		EndpointURL *string        `json:"endpoint_url"`
		SecretToken *string        `json:"secret_token"`
		ExtraConfig map[string]any `json:"extra_config"`
		Enabled     *bool          `json:"enabled"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	ch, err := s.engine.UpdateNotificationChannel(r.Context(), id, engine.UpdateNotifyChannelParams{
		Label:         req.Label,
		StageFilter:   req.StageFilter,
		EndpointURL:   req.EndpointURL,
		SecretToken:   req.SecretToken,
		ExtraConfig:   req.ExtraConfig,
		Enabled:       req.Enabled,
		AllowInsecure: s.cfg.DebugMode,
	}, "owner-1")
	if errors.Is(err, engine.ErrNotifyChannelMissing) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "通知通道不存在")
		return
	}
	if errors.Is(err, engine.ErrInvalidNotifyChannel) || errors.Is(err, engine.ErrInvalidWebhookURL) {
		writeErr(w, http.StatusBadRequest, "INVALID_CHANNEL", err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "UPDATE_CHANNEL_FAILED", "更新通知通道失败")
		return
	}
	writeJSON(w, http.StatusOK, ch)
}

func (s *Server) handleDeleteNotificationChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.engine.DeleteNotificationChannel(r.Context(), id, "owner-1")
	if errors.Is(err, engine.ErrNotifyChannelMissing) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "通知通道不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "DELETE_CHANNEL_FAILED", "删除通知通道失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// Tests may already have reached the provider when the local result is lost.
// Keep those outcomes distinct from a provider rejection to avoid duplicate sends.
func writeEndpointTestError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, engine.ErrEndpointTestChanged):
		writeErr(w, http.StatusConflict, "TEST_TARGET_CHANGED", "测试期间配置已变更。此次结果只对应原目标，请刷新后核对当前配置。")
	case errors.Is(err, engine.ErrEndpointTestStorage):
		writeErr(w, http.StatusInternalServerError, "TEST_RESULT_UNSAVED", "测试结果未能保存，请先检查目标端是否已收到，避免重复发送。")
	default:
		return false
	}
	return true
}

func (s *Server) handleTestNotificationChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, err := s.engine.TestNotificationChannel(r.Context(), id, "owner-1")
	if writeEndpointTestError(w, err) {
		return
	}
	if errors.Is(err, engine.ErrNotifyChannelMissing) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "通知通道不存在")
		return
	}
	if err != nil {
		msg := strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(err.Error()))
		if len(msg) > 220 {
			msg = engine.TruncateUTF8Bytes(msg, 220) + "…"
		}
		if res != nil && res.HTTPStatus > 0 && (res.HTTPStatus < 200 || res.HTTPStatus >= 300) {
			msg = fmt.Sprintf("通知服务返回 HTTP %d，请检查通道地址和服务状态。", res.HTTPStatus)
		} else if msg == "" {
			msg = "外部通知通道测试失败，请检查目标地址与密钥配置"
		}
		writeErr(w, http.StatusBadGateway, "NOTIFY_TEST_FAILED", msg)
		return
	}
	msg := "通知服务已受理测试消息"
	httpStatus := 200
	if res != nil {
		if res.Message != "" {
			msg = res.Message
		}
		if res.HTTPStatus != 0 {
			httpStatus = res.HTTPStatus
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"http_status": httpStatus,
		"message":     msg,
	})
}

func (s *Server) handleListNotificationDeliveries(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	list, err := s.engine.ListNotificationDeliveries(r.Context(), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取推送投递记录失败")
		return
	}
	writeJSON(w, http.StatusOK, list)
}
