package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/textproto"
	"strings"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/store"
	"github.com/google/uuid"
)

const (
	OutboxStatusPending            = "PENDING"
	OutboxStatusInFlight           = "IN_FLIGHT"
	OutboxStatusAcceptedByProvider = "ACCEPTED_BY_PROVIDER"
	OutboxStatusSentAfterCancel    = "SENT_AFTER_CANCEL"
	OutboxStatusFailedRetrying     = "FAILED_RETRYING"
	OutboxStatusDeadLetter         = "DEAD_LETTER"
	OutboxStatusCancelled          = "CANCELLED"

	ActionTokenPlaceholder = "{{ACTION_TOKEN}}"
	outboxLeaseDuration    = 2 * time.Minute
	maxOutboxRetryWindow   = 14 * 24 * time.Hour
)

var retryBackoffSchedule = []time.Duration{
	1 * time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	1 * time.Hour,
	6 * time.Hour,
	12 * time.Hour,
}

type OutboxEnqueueParams struct {
	StateEpoch      int64
	ReleaseID       string
	BundleID        string
	ItemID          string
	ItemVersion     int64
	RecipientID     string
	TargetID        string
	TokenRefTable   string // "quick_checkin_tokens" or "verification_tokens"
	TokenRefID      string
	NotificationSeq int64
	Kind            string
	ChannelID       string
	TargetEmail     string
	Subject         string
	BodyText        string
	AttachmentName  string
	AttachmentJSON  string
	Now             time.Time
}

// ComputeOutboxIdempotencyKey includes channel_id, bundle_id, and notification_seq to avoid accidental deduplication
// of multi-channel notifications, repeated reminders, or distinct bundle grants.
func ComputeOutboxIdempotencyKey(p OutboxEnqueueParams) string {
	raw := agcrypto.LenPrefix(
		[]byte(fmt.Sprintf("%d", p.StateEpoch)),
		[]byte(p.Kind),
		[]byte(p.ChannelID),
		[]byte(p.TargetID),
		[]byte(p.ItemID),
		[]byte(fmt.Sprintf("%d", p.ItemVersion)),
		[]byte(p.BundleID),
		[]byte(fmt.Sprintf("%d", p.NotificationSeq)),
	)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func enqueueOutboxTx(ctx context.Context, tx *sql.Tx, p OutboxEnqueueParams) (string, bool, error) {
	if p.ChannelID == "" {
		p.ChannelID = "default-mock-smtp"
	}
	if p.TargetID == "" {
		if p.RecipientID != "" {
			p.TargetID = p.RecipientID
		} else {
			p.TargetID = p.TargetEmail
		}
	}
	idemKey := ComputeOutboxIdempotencyKey(p)
	var existingID string
	err := tx.QueryRowContext(ctx, `SELECT id FROM outbox_deliveries WHERE idempotency_key = ?`, idemKey).Scan(&existingID)
	if err == nil {
		return existingID, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, fmt.Errorf("engine: check outbox idempotency: %w", err)
	}

	id := uuid.NewString()
	rfcMsgID := fmt.Sprintf("<ag-%s@afterglow.local>", id)
	nowStr := p.Now.UTC().Format(store.TimeFormatUTC)

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO outbox_deliveries (
			id, idempotency_key, state_epoch, release_id, bundle_id, item_id, item_version,
			recipient_id, token_ref_table, token_ref_id, kind, channel_id, target_email,
			rfc_message_id, subject, body_text, attachment_name, attachment_json,
			status, next_retry_utc, created_utc, updated_utc
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'PENDING', ?, ?, ?)
	`, id, idemKey, p.StateEpoch, p.ReleaseID, p.BundleID, p.ItemID, p.ItemVersion,
		p.RecipientID, p.TokenRefTable, p.TokenRefID, p.Kind, p.ChannelID, p.TargetEmail,
		rfcMsgID, p.Subject, p.BodyText, p.AttachmentName, p.AttachmentJSON,
		nowStr, nowStr, nowStr); err != nil {
		return "", false, fmt.Errorf("engine: enqueue outbox: %w", err)
	}
	return id, true, nil
}

// CancelPendingOutboxForRecipientItemTx cancels ONLY unclaimed (PENDING/FAILED_RETRYING) deliveries
// and forbids silent cancellation once RELEASING has already started for RECIPIENT_BUNDLE.
func CancelPendingOutboxForRecipientItemTx(ctx context.Context, tx *sql.Tx, recipientID, itemID string, now time.Time) (int64, error) {
	ps, err := loadPulseStateTx(ctx, tx)
	if err != nil {
		return 0, err
	}
	if ps.Status == StatusReleasing || ps.Status == StatusReleaseSubmitted {
		return 0, ErrAlreadyReleased
	}
	nowStr := now.UTC().Format(store.TimeFormatUTC)
	var res sql.Result
	switch {
	case recipientID != "" && itemID != "":
		res, err = tx.ExecContext(ctx, `
			UPDATE outbox_deliveries
			SET status = 'CANCELLED', last_error = 'superseded or revoked before dispatch', updated_utc = ?
			WHERE recipient_id = ? AND item_id = ? AND status IN ('PENDING', 'FAILED_RETRYING')
		`, nowStr, recipientID, itemID)
	case recipientID != "":
		res, err = tx.ExecContext(ctx, `
			UPDATE outbox_deliveries
			SET status = 'CANCELLED', last_error = 'recipient revoked before dispatch', updated_utc = ?
			WHERE recipient_id = ? AND status IN ('PENDING', 'FAILED_RETRYING')
		`, nowStr, recipientID)
	case itemID != "":
		res, err = tx.ExecContext(ctx, `
			UPDATE outbox_deliveries
			SET status = 'CANCELLED', last_error = 'item superseded or deleted before dispatch', updated_utc = ?
			WHERE item_id = ? AND status IN ('PENDING', 'FAILED_RETRYING')
		`, nowStr, itemID)
	default:
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("engine: cancel outbox: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// cancelStaleAlertOutboxTx cancels pending/retrying/expired-lease warning/grace/witness alert tasks when Owner safely checks in.
func cancelStaleAlertOutboxTx(ctx context.Context, tx *sql.Tx, now time.Time) error {
	nowStr := now.UTC().Format(store.TimeFormatUTC)
	if _, err := tx.ExecContext(ctx, `
		UPDATE outbox_deliveries
		SET status = 'CANCELLED', lease_until_utc = '', last_error = 'owner confirmed safe before dispatch', updated_utc = ?
		WHERE kind IN ('OWNER_WARNING','OWNER_GRACE','WITNESS_REQUEST','WITNESS_OBJECTION_NOTICE')
		  AND (status IN ('PENDING', 'FAILED_RETRYING') OR (status = 'IN_FLIGHT' AND lease_until_utc <= ?))
	`, nowStr, nowStr); err != nil {
		return err
	}
	return cancelPendingNotificationsTx(ctx, tx, now)
}

func scrubEphemeralTokenTx(ctx context.Context, tx *sql.Tx, refTable, refID string) error {
	if refID == "" {
		return nil
	}
	switch refTable {
	case "quick_checkin_tokens":
		_, err := tx.ExecContext(ctx, `UPDATE quick_checkin_tokens SET raw_token_ephemeral = '' WHERE id = ?`, refID)
		return err
	case "verification_tokens":
		_, err := tx.ExecContext(ctx, `UPDATE verification_tokens SET raw_token_ephemeral = '' WHERE id = ?`, refID)
		return err
	default:
		return nil
	}
}

// Only dispatch a link that still belongs to the active reminder or
// verification round. A witness in REVIEW_REQUIRED can still confirm a
// VERIFY_STAGE invitation from the same round even though the epoch changed.
// Mail without an action link (including release bundles) never enters here.
func pendingMailTokenTx(ctx context.Context, tx *sql.Tx, table, id string, now time.Time) (token, cancelReason string, err error) {
	var consumed, expires string
	var current bool
	switch table {
	case "quick_checkin_tokens":
		err = tx.QueryRowContext(ctx, `
			SELECT t.raw_token_ephemeral, t.consumed_utc, t.expires_utc, t.state_epoch = p.state_epoch
			FROM quick_checkin_tokens t JOIN pulse_state p ON p.id = 1
			WHERE t.id = ?
		`, id).Scan(&token, &consumed, &expires, &current)
	case "verification_tokens":
		err = tx.QueryRowContext(ctx, `
			SELECT t.raw_token_ephemeral, t.consumed_utc, t.expires_utc,
			       t.verification_round = p.verification_round AND w.status = 'ACTIVE' AND (
			           (t.action_scope = 'VERIFY_STAGE' AND p.status IN ('VERIFICATION','REVIEW_REQUIRED'))
			           OR (t.action_scope = 'OBJECTION_VETO' AND p.status = 'OBJECTION_WINDOW')
			       )
			FROM verification_tokens t JOIN witnesses w ON w.id = t.witness_id
			JOIN pulse_state p ON p.id = 1 WHERE t.id = ?
		`, id).Scan(&token, &consumed, &expires, &current)
	default:
		return "", "无法确认操作链接类型", nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", "操作链接已移除", nil
	}
	if err != nil {
		return "", "", err
	}
	if consumed != "" || token == "" {
		return "", "操作链接已使用或已撤销", nil
	}
	if !current {
		return "", "本次提醒已失效", nil
	}
	deadline, err := time.Parse(store.TimeFormatUTC, expires)
	if err != nil || !now.Before(deadline) {
		return "", "操作链接已过期或有效期无效", nil
	}
	return token, "", nil
}

// MockSMTPProvider stores sent messages into the SQLite mock_mailbox table for UI debugging and tests.
type MockSMTPProvider struct {
	Store *store.Store
	Clock Clock
}

func (m *MockSMTPProvider) Send(ctx context.Context, msg MailMessage) (*MailSendResult, error) {
	now := time.Now().UTC()
	if m.Clock != nil {
		now = m.Clock.Now().UTC()
	}
	providerID := "mock-" + uuid.NewString()
	id := uuid.NewString()
	_, err := m.Store.DB().ExecContext(ctx, `
		INSERT INTO mock_mailbox (
			id, outbox_id, rfc_message_id, provider_message_id, to_email,
			subject, body_text, attachment_name, attachment_json, received_utc
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, msg.OutboxID, msg.RFCMessageID, providerID, msg.ToEmail,
		msg.Subject, msg.BodyText, msg.AttachmentName, msg.AttachmentJSON, now.Format(store.TimeFormatUTC))
	if err != nil {
		return nil, err
	}
	return &MailSendResult{ProviderMessageID: providerID}, nil
}

type OutboxItem struct {
	ID                string `json:"id"`
	IdempotencyKey    string `json:"idempotency_key"`
	StateEpoch        int64  `json:"state_epoch"`
	ReleaseID         string `json:"release_id"`
	BundleID          string `json:"bundle_id"`
	ItemID            string `json:"item_id"`
	ItemVersion       int64  `json:"item_version"`
	RecipientID       string `json:"recipient_id"`
	Kind              string `json:"kind"`
	ChannelID         string `json:"channel_id"`
	TargetEmail       string `json:"target_email"`
	RFCMessageID      string `json:"rfc_message_id"`
	Subject           string `json:"subject"`
	BodyText          string `json:"body_text"`
	AttachmentName    string `json:"attachment_name"`
	Status            string `json:"status"`
	ProviderMessageID string `json:"provider_message_id"`
	AttemptCount      int64  `json:"attempt_count"`
	NextRetryUTC      string `json:"next_retry_utc"`
	AcceptedUTC       string `json:"accepted_utc"`
	LastError         string `json:"last_error"`
	CreatedUTC        string `json:"created_utc"`
	UpdatedUTC        string `json:"updated_utc"`
}

type claimedDelivery struct {
	id, kind, targetEmail, rfcMsgID, subject, renderedBody, attName, attJSON, createdUTC string
	tokenRefTable, tokenRefID                                                            string
	stateEpoch, attempts                                                                 int64
}

// A drill created in a simulated mailbox must never reach a real mailbox on
// restart. Historical channel IDs did not identify the provider in use.
func (e *Engine) DrillChannelID() string {
	if e.UsesMockMail() {
		return "drill-mock-v1"
	}
	return "drill-smtp-v1"
}

// Recheck the saved drill just before each send, including retries and expired
// leases. Never redirect an existing attachment when its recipient changes.
func drillDestinationCurrentTx(ctx context.Context, tx *sql.Tx, outboxID, attachment string) (bool, error) {
	// Only decode the routing fields; avoid allocating another full copy of
	// the encoded payload while holding the write transaction.
	var envelope struct {
		Manifest struct {
			IsDrill     bool   `json:"is_drill"`
			BundleID    string `json:"bundle_id"`
			RecipientID string `json:"recipient_id"`
			WrappedDEK  struct {
				ClaimKeyID string `json:"claim_key_id"`
			} `json:"wrapped_dek"`
		} `json:"manifest"`
	}
	if err := json.Unmarshal([]byte(attachment), &envelope); err != nil || !envelope.Manifest.IsDrill {
		return false, nil
	}
	m := envelope.Manifest
	if m.BundleID == "" || m.RecipientID == "" || m.WrappedDEK.ClaimKeyID == "" {
		return false, nil
	}
	var current bool
	err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM outbox_deliveries d
			JOIN rehearsal_runs h ON h.id = d.release_id AND d.idempotency_key = 'drill-' || h.id
			JOIN recipients r ON r.id = h.recipient_id AND r.id = d.recipient_id
			WHERE d.id = ? AND d.bundle_id = ? AND h.bundle_id = d.bundle_id
			  AND r.id = ? AND r.claim_key_id = ? AND r.status = 'ACTIVE' AND r.recipient_kind = 'HUMAN'
			  AND r.email != '' AND d.target_email = r.email AND h.target_email = r.email
			  AND h.status = 'SENT'
		)
	`, outboxID, m.BundleID, m.RecipientID, m.WrappedDEK.ClaimKeyID).Scan(&current)
	return current, err
}

// ProcessOutboxOnce atomically claims due tasks into IN_FLIGHT with a lease, validates recipient/grant liveness
// BEFORE calling external SMTP, renders ephemeral action tokens only in memory (scrubbing them upon completion),
// and records SENT_AFTER_CANCEL if a concurrent cancellation occurred mid-flight.
func (e *Engine) ProcessOutboxOnce(ctx context.Context) (processed int, err error) {
	workerID := "w-" + uuid.NewString()[:8]
	drillChannel := e.DrillChannelID()
	for i := 0; i < 32; i++ {
		if ctx.Err() != nil {
			break
		}
		now := e.clock.Now().UTC()
		nowStr := now.Format(store.TimeFormatUTC)
		leaseUntil := now.Add(outboxLeaseDuration).Format(store.TimeFormatUTC)

		var claimed *claimedDelivery
		skipped := false
		claimErr := e.store.WithTx(ctx, func(tx *sql.Tx) error {
			var row struct {
				id, kind, targetEmail, rfcMsgID, subject, bodyText, attName, attJSON, createdUTC string
				bundleID, recipientID, tokenRefTable, tokenRefID, channelID                      string
				stateEpoch, attempts                                                             int64
			}
			err := tx.QueryRowContext(ctx, `
				SELECT id, state_epoch, kind, target_email, rfc_message_id, subject, body_text,
				       attachment_name, attachment_json, attempt_count, created_utc,
				       bundle_id, recipient_id, token_ref_table, token_ref_id, channel_id
				FROM outbox_deliveries
				WHERE ((status IN ('PENDING', 'FAILED_RETRYING') AND
				          (next_retry_utc <= ? OR (kind = 'DRILL_BUNDLE' AND channel_id <> ?)))
				   OR (status = 'IN_FLIGHT' AND lease_until_utc <= ?))
				  -- Keep same-round witness invitations on hold until an owner
				  -- cancels the pause or the executor opens a manual review.
				  AND NOT (kind = 'WITNESS_REQUEST' AND EXISTS (
					SELECT 1 FROM pulse_state WHERE id = 1 AND status = 'PAUSED_ANOMALY'
				  ))
				ORDER BY created_utc ASC
				LIMIT 1
			`, nowStr, drillChannel, nowStr).Scan(
				&row.id, &row.stateEpoch, &row.kind, &row.targetEmail, &row.rfcMsgID,
				&row.subject, &row.bodyText, &row.attName, &row.attJSON, &row.attempts, &row.createdUTC,
				&row.bundleID, &row.recipientID, &row.tokenRefTable, &row.tokenRefID, &row.channelID,
			)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}

			if row.kind == "DRILL_BUNDLE" {
				reason := ""
				if row.channelID != drillChannel {
					reason = "发信模式未知或已变更，请重新演练。"
				} else {
					current, err := drillDestinationCurrentTx(ctx, tx, row.id, row.attJSON)
					if err != nil {
						return err
					}
					if !current {
						reason = "演练或收信资料已变更，请核对邮箱和交接卡后重新演练。"
					}
				}
				if reason != "" {
					if _, err := tx.ExecContext(ctx, `
						UPDATE outbox_deliveries SET status = 'CANCELLED', lease_until_utc = '', next_retry_utc = '',
						    last_error = ?, updated_utc = ?
						WHERE id = ?
					`, reason, nowStr, row.id); err != nil {
						return err
					}
					skipped = true
					_, err = store.AppendAuditTx(ctx, tx, row.stateEpoch, "OUTBOX_DRILL_CANCELLED", "SYSTEM", workerID, map[string]any{
						"outbox_id": row.id, "recipient_id": row.recipientID, "bundle_id": row.bundleID,
						"reason": reason,
					}, now)
					return err
				}
			}

			// Re-validate recipient and grant liveness BEFORE claiming RECIPIENT_BUNDLE for dispatch,
			// and lazily materialize the signed bundle JSON here (outside the 20s Tick release transaction).
			if row.kind == "RECIPIENT_BUNDLE" && row.bundleID != "" {
				var manifestJSON, ownerSig string
				err := tx.QueryRowContext(ctx, `
					SELECT g.bundle_manifest_json, g.owner_signature_b64url
					FROM vault_item_grants g
					JOIN recipients r ON r.id = g.recipient_id AND r.status = 'ACTIVE'
					JOIN vault_items i ON i.id = g.item_id AND i.item_version = g.item_version AND i.status = 'ACTIVE'
					WHERE g.bundle_id = ? AND g.status = 'ACTIVE'
					LIMIT 1
				`, row.bundleID).Scan(&manifestJSON, &ownerSig)
				if errors.Is(err, sql.ErrNoRows) {
					if _, err := tx.ExecContext(ctx, `
						UPDATE outbox_deliveries
						SET status = 'CANCELLED', last_error = 'recipient or grant no longer active at dispatch claim', updated_utc = ?
						WHERE id = ?
					`, nowStr, row.id); err != nil {
						return err
					}
					_, err = store.AppendAuditTx(ctx, tx, row.stateEpoch, "OUTBOX_BLOCKED_INACTIVE_GRANT", "SYSTEM", workerID, map[string]any{
						"outbox_id": row.id,
						"bundle_id": row.bundleID,
					}, now)
					if err != nil {
						return err
					}
					skipped = true
					return e.maybeFinalizeReleasingTx(ctx, tx, now)
				}
				if err != nil {
					return err
				}
				if row.attJSON == "" {
					assembled, mErr := json.Marshal(struct {
						Manifest             json.RawMessage `json:"manifest"`
						OwnerSignatureB64URL string          `json:"owner_signature_b64url"`
					}{
						Manifest:             json.RawMessage(manifestJSON),
						OwnerSignatureB64URL: ownerSig,
					})
					if mErr != nil {
						errMsg := "marshal lazy recipient bundle failed: " + TruncateUTF8Bytes(mErr.Error(), 240)
						if _, uErr := tx.ExecContext(ctx, `
							UPDATE outbox_deliveries
							SET status = 'DEAD_LETTER', lease_until_utc = '', last_error = ?, updated_utc = ?
							WHERE id = ?
						`, errMsg, nowStr, row.id); uErr != nil {
							return uErr
						}
						if _, aErr := store.AppendAuditTx(ctx, tx, row.stateEpoch, "OUTBOX_BUNDLE_MARSHAL_FAILED", "SYSTEM", workerID, map[string]any{
							"outbox_id": row.id,
							"bundle_id": row.bundleID,
							"error":     errMsg,
						}, now); aErr != nil {
							return aErr
						}
						if ownerEmail, ownerName, oErr := loadOwnerEmailTx(ctx, tx); oErr == nil && ownerEmail != "" {
							if _, _, hErr := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
								StateEpoch:      row.stateEpoch,
								TargetID:        "health-deadletter-" + row.id,
								NotificationSeq: 1,
								Kind:            "HEALTH_ALERT",
								TargetEmail:     ownerEmail,
								Subject:         fmt.Sprintf("[Afterglow 投递死信告警] %s 的交付包序列化异常需人工处理", ownerName),
								BodyText:        fmt.Sprintf("交付任务 %s（Bundle %s）的签名包序列化失败，已转入 DEAD_LETTER，需人工或非受益执行人介入。", row.id, row.bundleID),
								Now:             now,
							}); hErr != nil {
								return hErr
							}
						}
						skipped = true
						return e.maybeFinalizeReleasingTx(ctx, tx, now)
					}
					row.attJSON = string(assembled)
				}
			}

			// Render ephemeral action token in memory ONLY (never stored in outbox_deliveries.body_text)
			renderedBody := row.bodyText
			if strings.Contains(renderedBody, ActionTokenPlaceholder) && row.tokenRefID != "" {
				storedTok, reason, tokErr := pendingMailTokenTx(ctx, tx, row.tokenRefTable, row.tokenRefID, now)
				if tokErr != nil {
					return fmt.Errorf("engine: lookup ephemeral action token: %w", tokErr)
				}
				if reason != "" {
					if err := scrubEphemeralTokenTx(ctx, tx, row.tokenRefTable, row.tokenRefID); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, `
						UPDATE outbox_deliveries
						SET status = 'CANCELLED', lease_until_utc = '', next_retry_utc = '', last_error = ?, updated_utc = ?
						WHERE id = ?
					`, reason, nowStr, row.id); err != nil {
						return err
					}
					skipped = true
					_, err := store.AppendAuditTx(ctx, tx, row.stateEpoch, "OUTBOX_REMINDER_CANCELLED", "SYSTEM", workerID, map[string]any{
						"outbox_id": row.id, "kind": row.kind, "reason": reason,
					}, now)
					return err
				}
				rawTok, openErr := e.openEphemeralToken(storedTok)
				if openErr != nil {
					// Avoid head-of-line poison-pill deadlock (e.g. .token.key mismatch after restore):
					// mark this delivery DEAD_LETTER and continue processing remaining outbox items.
					errMsg := "decrypt ephemeral action token failed: " + TruncateUTF8Bytes(openErr.Error(), 240)
					if _, uErr := tx.ExecContext(ctx, `
						UPDATE outbox_deliveries
						SET status = 'DEAD_LETTER', lease_until_utc = '', last_error = ?, updated_utc = ?
						WHERE id = ?
					`, errMsg, nowStr, row.id); uErr != nil {
						return uErr
					}
					_, aErr := store.AppendAuditTx(ctx, tx, row.stateEpoch, "OUTBOX_TOKEN_DECRYPT_FAILED", "SYSTEM", workerID, map[string]any{
						"outbox_id": row.id,
						"kind":      row.kind,
						"error":     errMsg,
					}, now)
					if aErr != nil {
						return aErr
					}
					skipped = true
					return nil
				}
				renderedBody = strings.ReplaceAll(renderedBody, ActionTokenPlaceholder, rawTok)
			}

			// Atomic lease claim
			res, err := tx.ExecContext(ctx, `
				UPDATE outbox_deliveries
				SET status = 'IN_FLIGHT', worker_id = ?, lease_until_utc = ?, updated_utc = ?
				WHERE id = ? AND (status IN ('PENDING','FAILED_RETRYING') OR (status = 'IN_FLIGHT' AND lease_until_utc <= ?))
			`, workerID, leaseUntil, nowStr, row.id, nowStr)
			if err != nil {
				return err
			}
			aff, _ := res.RowsAffected()
			if aff != 1 {
				return nil
			}
			claimed = &claimedDelivery{
				id:            row.id,
				kind:          row.kind,
				targetEmail:   row.targetEmail,
				rfcMsgID:      row.rfcMsgID,
				subject:       row.subject,
				renderedBody:  renderedBody,
				attName:       row.attName,
				attJSON:       row.attJSON,
				createdUTC:    row.createdUTC,
				tokenRefTable: row.tokenRefTable,
				tokenRefID:    row.tokenRefID,
				stateEpoch:    row.stateEpoch,
				attempts:      row.attempts,
			}
			return nil
		})
		if claimErr != nil {
			return processed, claimErr
		}
		if claimed == nil {
			if skipped {
				continue
			}
			break
		}

		// External SMTP/provider call happens outside SQLite write transaction.
		sendRes, sendErr := e.mailer.Send(ctx, MailMessage{
			OutboxID:       claimed.id,
			RFCMessageID:   claimed.rfcMsgID,
			ToEmail:        claimed.targetEmail,
			Subject:        claimed.subject,
			BodyText:       claimed.renderedBody,
			AttachmentName: claimed.attName,
			AttachmentJSON: claimed.attJSON,
		})
		processed++

		finishNow := e.clock.Now().UTC()
		finishStr := finishNow.Format(store.TimeFormatUTC)
		dbCtx, dbCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		txErr := e.store.WithTx(dbCtx, func(tx *sql.Tx) error {
			var curStatus, curWorker string
			if err := tx.QueryRowContext(dbCtx, `SELECT status, worker_id FROM outbox_deliveries WHERE id = ?`, claimed.id).Scan(&curStatus, &curWorker); err != nil {
				return err
			}
			// Enforce lease ownership: if another worker reclaimed after lease expiry, do NOT clobber its state!
			if curStatus != OutboxStatusCancelled && curWorker != workerID {
				return nil
			}

			if sendErr == nil {
				provID := ""
				if sendRes != nil {
					provID = sendRes.ProviderMessageID
				}
				// Scrub ephemeral plaintext action token immediately; fail tx if scrub fails!
				if err := scrubEphemeralTokenTx(dbCtx, tx, claimed.tokenRefTable, claimed.tokenRefID); err != nil {
					return fmt.Errorf("engine: scrub ephemeral token failed: %w", err)
				}

				finalStatus := OutboxStatusAcceptedByProvider
				auditType := "OUTBOX_ACCEPTED"
				if curStatus == OutboxStatusCancelled {
					finalStatus = OutboxStatusSentAfterCancel
					auditType = "OUTBOX_SENT_AFTER_CANCEL"
				}
				res, err := tx.ExecContext(dbCtx, `
					UPDATE outbox_deliveries
					SET status = ?, provider_message_id = ?, attempt_count = attempt_count + 1,
					    accepted_utc = ?, lease_until_utc = '', last_error = '', updated_utc = ?
					WHERE id = ? AND ((status = 'IN_FLIGHT' AND worker_id = ?) OR status = 'CANCELLED')
				`, finalStatus, provID, finishStr, finishStr, claimed.id, workerID)
				if err != nil {
					return err
				}
				if aff, _ := res.RowsAffected(); aff != 1 {
					return nil
				}

				ps, err := loadPulseStateTx(dbCtx, tx)
				if err != nil {
					return err
				}
				if finalStatus == OutboxStatusAcceptedByProvider && ps.StateEpoch == claimed.stateEpoch && ps.StageNotifiedUTC == "" {
					if (ps.Status == StatusWarning && claimed.kind == "OWNER_WARNING") ||
						(ps.Status == StatusGrace && claimed.kind == "OWNER_GRACE") {
						if _, err := tx.ExecContext(dbCtx, `UPDATE pulse_state SET stage_notified_utc = ? WHERE id = 1`, finishStr); err != nil {
							return err
						}
					}
				}
				if _, err := store.AppendAuditTx(dbCtx, tx, claimed.stateEpoch, auditType, "SYSTEM", workerID, map[string]any{
					"outbox_id":           claimed.id,
					"kind":                claimed.kind,
					"provider_message_id": provID,
				}, finishNow); err != nil {
					return err
				}
				return e.maybeFinalizeReleasingTx(dbCtx, tx, finishNow)
			}

			// Failed attempt
			if curStatus == OutboxStatusCancelled {
				return scrubEphemeralTokenTx(dbCtx, tx, claimed.tokenRefTable, claimed.tokenRefID)
			}
			createdAt, parseErr := time.Parse(store.TimeFormatUTC, claimed.createdUTC)
			nextStatus := OutboxStatusFailedRetrying
			idx := int(claimed.attempts)
			if idx >= len(retryBackoffSchedule) {
				idx = len(retryBackoffSchedule) - 1
			}
			nextRetry := finishNow.Add(retryBackoffSchedule[idx])
			var tpErr *textproto.Error
			isPermanentSMTP := errors.As(sendErr, &tpErr) && tpErr.Code >= 500 && tpErr.Code <= 599
			if isPermanentSMTP || (parseErr == nil && finishNow.Sub(createdAt) >= maxOutboxRetryWindow) {
				nextStatus = OutboxStatusDeadLetter
				if err := scrubEphemeralTokenTx(dbCtx, tx, claimed.tokenRefTable, claimed.tokenRefID); err != nil {
					return err
				}
			}
			res, err := tx.ExecContext(dbCtx, `
				UPDATE outbox_deliveries
				SET status = ?, attempt_count = attempt_count + 1, next_retry_utc = ?, lease_until_utc = '',
				    last_error = ?, updated_utc = ?
				WHERE id = ? AND status = 'IN_FLIGHT' AND worker_id = ?
			`, nextStatus, nextRetry.Format(store.TimeFormatUTC), sendErr.Error(), finishStr, claimed.id, workerID)
			if err != nil {
				return err
			}
			if aff, _ := res.RowsAffected(); aff != 1 {
				return nil
			}
			if _, err := store.AppendAuditTx(dbCtx, tx, claimed.stateEpoch, "OUTBOX_ATTEMPT_FAILED", "SYSTEM", workerID, map[string]any{
				"outbox_id":     claimed.id,
				"kind":          claimed.kind,
				"next_status":   nextStatus,
				"attempt_count": claimed.attempts + 1,
				"error":         sendErr.Error(),
			}, finishNow); err != nil {
				return err
			}
			if nextStatus == OutboxStatusDeadLetter && claimed.kind == "RECIPIENT_BUNDLE" {
				if ownerEmail, ownerName, oErr := loadOwnerEmailTx(dbCtx, tx); oErr == nil && ownerEmail != "" {
					if _, _, hErr := enqueueOutboxTx(dbCtx, tx, OutboxEnqueueParams{
						StateEpoch:      claimed.stateEpoch,
						TargetID:        "health-deadletter-" + claimed.id,
						NotificationSeq: 1,
						Kind:            "HEALTH_ALERT",
						TargetEmail:     ownerEmail,
						Subject:         fmt.Sprintf("[Afterglow 投递死信告警] %s 的交付包进入死信需人工处理", ownerName),
						BodyText:        fmt.Sprintf("交付任务 %s 无法被发信通道接受（%s），已转入 DEAD_LETTER，需人工或非受益执行人介入。", claimed.id, TruncateUTF8Bytes(sendErr.Error(), 180)),
						Now:             finishNow,
					}); hErr != nil {
						return hErr
					}
				}
			}
			return e.maybeFinalizeReleasingTx(dbCtx, tx, finishNow)
		})
		dbCancel()
		if txErr != nil {
			return processed, txErr
		}
	}
	return processed, nil
}

// maybeFinalizeReleasingTx advances RELEASING -> RELEASE_SUBMITTED only when no PENDING/IN_FLIGHT/FAILED_RETRYING
// RECIPIENT_BUNDLE tasks remain for the current release epoch. If any bundle ended in DEAD_LETTER or CANCELLED,
// the audit event explicitly flags manual_intervention_required.
func (e *Engine) maybeFinalizeReleasingTx(ctx context.Context, tx *sql.Tx, now time.Time) error {
	ps, err := loadPulseStateTx(ctx, tx)
	if err != nil {
		return err
	}
	if ps.Status != StatusReleasing {
		return nil
	}
	var remaining, deadCount, cancelledCount int64
	if err := tx.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN status IN ('PENDING','IN_FLIGHT','FAILED_RETRYING') THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'DEAD_LETTER' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'CANCELLED' THEN 1 ELSE 0 END), 0)
		FROM outbox_deliveries
		WHERE state_epoch = ? AND kind = 'RECIPIENT_BUNDLE'
	`, ps.StateEpoch).Scan(&remaining, &deadCount, &cancelledCount); err != nil {
		return err
	}
	if remaining > 0 {
		return nil
	}
	var failedAgentDirectives int64
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM agent_directives
		WHERE state_epoch = ? AND kind IN ('SIGNED_BUNDLES','RELEASE_SIGNAL') AND status IN ('FAILED','CANCELLED')
	`, ps.StateEpoch).Scan(&failedAgentDirectives); err != nil {
		return fmt.Errorf("engine: count failed agent directives: %w", err)
	}
	if !IsTransitionAllowed(ps.Status, StatusReleaseSubmitted) {
		return ErrInvalidTransition
	}
	nowStr := now.Format(store.TimeFormatUTC)
	obsStr := monotonicObservedUTC(ps.LastObservedUTC, now)
	nextEpoch := ps.StateEpoch + 1
	res, err := tx.ExecContext(ctx, `
		UPDATE pulse_state SET status = ?, state_epoch = ?, stage_entered_utc = ?, last_observed_utc = ?
		WHERE id = 1 AND state_epoch = ? AND status = ?
	`, string(StatusReleaseSubmitted), nextEpoch, nowStr, obsStr, ps.StateEpoch, string(ps.Status))
	if err != nil {
		return err
	}
	if aff, _ := res.RowsAffected(); aff != 1 {
		return ErrConcurrentStateConflict
	}
	_, err = store.AppendAuditTx(ctx, tx, nextEpoch, "RELEASE_SUBMITTED", "SYSTEM", "outbox-worker", map[string]any{
		"dead_letter_count":            deadCount,
		"cancelled_count":              cancelledCount,
		"failed_agent_directive_count": failedAgentDirectives,
		"manual_intervention_required": deadCount > 0 || cancelledCount > 0 || failedAgentDirectives > 0,
	}, now)
	return err
}
