package server

import (
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/store"
	"github.com/google/uuid"
)

func (s *Server) handleHandoff(w http.ResponseWriter, r *http.Request) {
	summary, err := s.engine.Handoff(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "HANDOFF_UNAVAILABLE", "交接进度暂时无法核对，请刷新后重试")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		engine.HandoffSummary
		DebugMailbox bool `json:"debug_mailbox"`
	}{summary, summary.MockMail && s.cfg.DebugMode})
}

func (s *Server) handleListRehearsals(w http.ResponseWriter, r *http.Request) {
	list, err := s.engine.Rehearsals(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "查询演练记录失败")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// Return only this drill's test attachment. Never expose a real delivery or
// the remainder of the development inbox to the rehearsal UI.
func (s *Server) handleRehearsalSample(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.DebugMode || !s.engine.UsesMockMail() {
		http.NotFound(w, r)
		return
	}
	var raw string
	err := s.store.DB().QueryRowContext(r.Context(), `
		SELECT m.attachment_json FROM mock_mailbox m
		JOIN outbox_deliveries o ON o.id=m.outbox_id AND o.provider_message_id=m.provider_message_id
		JOIN rehearsal_runs h ON o.idempotency_key='drill-' || h.id AND o.release_id=h.id
		  AND o.bundle_id=h.bundle_id AND o.recipient_id=h.recipient_id
		WHERE h.id=? AND o.status='ACCEPTED_BY_PROVIDER' AND o.kind='DRILL_BUNDLE'
		  AND o.provider_message_id LIKE 'mock-%' AND m.attachment_json=o.attachment_json
	`, r.PathValue("id")).Scan(&raw)
	if err != nil || raw == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="afterglow-drill.agbundle.json"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(raw))
}

func (s *Server) handleCreateRehearsal(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RecipientID   string                `json:"recipient_id"`
		ExpectedEmail *string               `json:"expected_email"`
		ExpectedMock  *bool                 `json:"expected_mock"`
		ExpectedCode  string                `json:"expected_code"`
		DrillBundle   agcrypto.SignedBundle `json:"drill_bundle"`
	}
	if err := decodeJSONBody(w, r, maxVaultBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "演练包超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if req.ExpectedMock != nil && *req.ExpectedMock != s.engine.UsesMockMail() {
		writeErr(w, http.StatusConflict, "MAILER_CHANGED", "发信模式已更改，请刷新后重新确认")
		return
	}
	if !req.DrillBundle.Manifest.IsDrill {
		writeErr(w, http.StatusBadRequest, "NOT_DRILL_BUNDLE", "年度演练交付包必须显式标记 is_drill=true")
		return
	}
	if req.DrillBundle.Manifest.RecipientID != req.RecipientID {
		writeErr(w, http.StatusBadRequest, "RECIPIENT_MISMATCH", "演练密文包的 recipient_id 必须与目标接收人一致")
		return
	}
	if strings.TrimSpace(req.ExpectedCode) == "" {
		writeErr(w, http.StatusBadRequest, "MISSING_CODE", "缺少演练核验暗号")
		return
	}
	var ownerPubB64 string
	if err := s.store.DB().QueryRowContext(r.Context(), `SELECT owner_sign_pub_b64url FROM owner_profile WHERE id = 1`).Scan(&ownerPubB64); err != nil {
		writeErr(w, http.StatusInternalServerError, "OWNER_UNAVAILABLE", "无法核实发件人")
		return
	}
	ownerPub, decodeErr := agcrypto.DecodeBase64URL(ownerPubB64)
	if decodeErr != nil || len(ownerPub) != ed25519.PublicKeySize {
		writeErr(w, http.StatusInternalServerError, "OWNER_UNAVAILABLE", "无法核实发件人")
		return
	}
	if err := agcrypto.ValidateAndVerifySignedBundle(ed25519.PublicKey(ownerPub), req.DrillBundle); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_DRILL_BUNDLE", "演练密文包验签失败："+err.Error())
		return
	}

	channel := s.engine.DrillChannelID()
	runID := uuid.NewString()
	errChanged := errors.New("recipient information changed")
	errConflictingDrill := errors.New("conflicting rehearsal bundle")
	replay := false
	now := s.engine.Clock().Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	bundleRaw, encodeErr := json.Marshal(req.DrillBundle)
	if encodeErr != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_DRILL_BUNDLE", "演练包无效")
		return
	}
	if len(bundleRaw) > 20*1024*1024 {
		writeErr(w, http.StatusRequestEntityTooLarge, "DRILL_TOO_LARGE", "演练密文包超过 20 MiB，多数 SMTP 服务商拒收，请减小附件后演练")
		return
	}

	err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		var existingID, previousCode string
		var sameBundle bool
		err := tx.QueryRowContext(r.Context(), `SELECT h.id, h.expected_code_hash, COALESCE(o.attachment_json = ?, 0)
			FROM rehearsal_runs h LEFT JOIN outbox_deliveries o ON o.idempotency_key='drill-' || h.id AND o.kind='DRILL_BUNDLE'
			WHERE h.bundle_id=? AND h.recipient_id=? LIMIT 1`,
			string(bundleRaw), req.DrillBundle.Manifest.BundleID, req.RecipientID).Scan(&existingID, &previousCode, &sameBundle)
		if err == nil {
			if !sameBundle || !constantTimeStringEqual(previousCode, engine.HashToken("drill", strings.TrimSpace(req.ExpectedCode))) {
				return errConflictingDrill
			}
			runID, replay = existingID, true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var rcptLabel, rcptEmail, rcptClaimKeyID string
		if err := tx.QueryRowContext(r.Context(), `
			SELECT label, email, claim_key_id FROM recipients WHERE id = ? AND status = 'ACTIVE' AND recipient_kind='HUMAN'
		`, req.RecipientID).Scan(&rcptLabel, &rcptEmail, &rcptClaimKeyID); err != nil {
			return err
		}
		if (req.ExpectedEmail != nil && *req.ExpectedEmail != rcptEmail) || rcptClaimKeyID != req.DrillBundle.Manifest.WrappedDEK.ClaimKeyID {
			return errChanged
		}
		if _, err := tx.ExecContext(r.Context(), `
			INSERT INTO rehearsal_runs (id, recipient_id, recipient_label, target_email, bundle_id, expected_code_hash, status, created_utc)
			VALUES (?, ?, ?, ?, ?, ?, 'SENT', ?)
		`, runID, req.RecipientID, rcptLabel, rcptEmail, req.DrillBundle.Manifest.BundleID,
			engine.HashToken("drill", strings.TrimSpace(req.ExpectedCode)), nowStr); err != nil {
			return err
		}
		var epoch int64
		if err := tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `
			INSERT INTO outbox_deliveries (
				id, idempotency_key, state_epoch, release_id, bundle_id, item_id, item_version,
				recipient_id, kind, channel_id, target_email, rfc_message_id, subject, body_text,
				attachment_name, attachment_json, status, next_retry_utc, created_utc, updated_utc
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'DRILL_BUNDLE', ?, ?, ?, ?, ?, ?, ?, 'PENDING', ?, ?, ?)
		`, uuid.NewString(), "drill-"+runID, epoch, runID, req.DrillBundle.Manifest.BundleID,
			req.DrillBundle.Manifest.ItemID, req.DrillBundle.Manifest.ItemVersion, req.RecipientID, channel,
			rcptEmail, fmt.Sprintf("<ag-drill-%s@afterglow.local>", runID),
			fmt.Sprintf("AfterGlow · 收信演练（%s）", rcptLabel),
			"本次仅供演练。请用事先保存的离线工具和应急纸卡打开附件。通过约好的方式告诉发起人暗号，切勿发送纸卡或密钥。若未约定演练，请忽略附件并向本人核实。",
			fmt.Sprintf("afterglow-drill-%s.agbundle.json", req.DrillBundle.Manifest.BundleID),
			string(bundleRaw), nowStr, nowStr, nowStr); err != nil {
			return err
		}
		_, err = store.AppendAuditTx(r.Context(), tx, epoch, "REHEARSAL_STARTED", "OWNER", "owner-1", map[string]any{
			"rehearsal_id": runID,
			"recipient_id": req.RecipientID,
		}, now)
		return err
	})
	if errors.Is(err, errChanged) {
		writeErr(w, http.StatusConflict, "RECIPIENT_CHANGED", "邮箱或纸卡已更改，请刷新后重新确认")
		return
	}
	if errors.Is(err, errConflictingDrill) {
		writeErr(w, http.StatusConflict, "DUPLICATE_REHEARSAL", "此演练包已使用，请刷新演练记录")
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusConflict, "INACTIVE_RECIPIENT", "请重新选择有效的亲友接收人")
		return
	}
	if err != nil {
		log.Printf("afterglow: create rehearsal error: %v", err)
		writeErr(w, http.StatusInternalServerError, "REHEARSAL_FAILED", "创建演练包失败，请确认接收人状态有效")
		return
	}
	// Production SMTP is owned by the background worker. A slow provider or
	// another queued delivery must not turn a committed POST into a timeout.
	if !replay && s.engine.UsesMockMail() {
		if _, err := s.engine.ProcessOutboxOnce(r.Context()); err != nil {
			log.Printf("afterglow: mock rehearsal dispatch deferred")
		}
	}
	receipt, err := s.engine.RehearsalByID(r.Context(), nil, runID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "REHEARSAL_COMMITTED", "演练已创建，暂时无法读取结果。请刷新记录，无需重复发起。")
		return
	}
	if !replay && !s.engine.UsesMockMail() && s.cfg.WakeOutbox != nil {
		s.cfg.WakeOutbox()
	}
	status := http.StatusCreated
	if replay {
		status = http.StatusOK
	}
	writeJSON(w, status, receipt)
}

func (s *Server) handleConfirmRehearsal(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	var expectedHash, rcptID string
	if err := s.store.DB().QueryRowContext(r.Context(), `
		SELECT expected_code_hash, recipient_id FROM rehearsal_runs WHERE id = ?
	`, id).Scan(&expectedHash, &rcptID); err != nil {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "演练记录不存在")
		return
	}
	if !constantTimeStringEqual(engine.HashToken("drill", strings.TrimSpace(req.Code)), expectedHash) {
		writeErr(w, http.StatusBadRequest, "CODE_MISMATCH", "暗号核对不一致，请让接收人重新确认解密正文")
		return
	}
	now := s.engine.Clock().Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	errAlready := errors.New("already confirmed")
	errUnavailable := errors.New("confirmation unavailable")
	err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		receipt, err := s.engine.RehearsalByID(r.Context(), tx, id)
		if err != nil {
			return err
		}
		if receipt.Status == "CONFIRMED" {
			return errAlready
		}
		if !receipt.CanConfirm || rcptID != receipt.RecipientID {
			return errUnavailable
		}
		res, err := tx.ExecContext(r.Context(), `UPDATE rehearsal_runs SET status='CONFIRMED',confirmed_utc=? WHERE id=? AND status='SENT'`, nowStr, id)
		if err != nil {
			return err
		}
		if affected, _ := res.RowsAffected(); affected != 1 {
			return errUnavailable
		}
		if !receipt.Mock {
			if _, err := tx.ExecContext(r.Context(), `UPDATE recipients SET decryptor_verified_utc = ?, updated_utc = ? WHERE id = ? AND status = 'ACTIVE'`, nowStr, nowStr, rcptID); err != nil {
				return err
			}
		}
		var epoch int64
		if err := tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch); err != nil {
			return err
		}
		_, err = store.AppendAuditTx(r.Context(), tx, epoch, "REHEARSAL_CONFIRMED", "OWNER", "owner-1", map[string]any{
			"rehearsal_id": id,
			"recipient_id": rcptID,
			"mock":         receipt.Mock,
		}, now)
		return err
	})
	if errors.Is(err, errAlready) {
		writeErr(w, http.StatusConflict, "REHEARSAL_ALREADY_CONFIRMED", "该演练已核对完成，无需重复提交")
		return
	}
	if errors.Is(err, errUnavailable) {
		writeErr(w, http.StatusConflict, "REHEARSAL_NOT_CONFIRMABLE", "请先核对投递状态、当前邮箱与纸卡。仅在服务商受理且收信资料未变更时可核对暗号。")
		return
	}
	if err != nil {
		log.Printf("afterglow: confirm rehearsal error: %v", err)
		writeErr(w, http.StatusInternalServerError, "CONFIRM_FAILED", "确认演练结果失败，请稍后重试")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"confirmed": true})
}
