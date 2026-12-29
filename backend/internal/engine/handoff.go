package engine

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/afterglow-project/afterglow/internal/store"
)

// UsesMockMail reflects the installed provider. A debug server can use real
// SMTP, and a private staging server can explicitly install the mock provider.
func (e *Engine) UsesMockMail() bool {
	_, mock := e.mailer.(*MockSMTPProvider)
	return mock
}

// rehearsalFrom links a run to its own delivery, never to another attempt for
// the same recipient. SENT is a legacy flag for creation, not a mail receipt.
const rehearsalFrom = `
 FROM rehearsal_runs h
 LEFT JOIN outbox_deliveries o ON o.idempotency_key = 'drill-' || h.id
    AND o.kind = 'DRILL_BUNDLE' AND o.release_id = h.id AND o.bundle_id = h.bundle_id
    AND o.recipient_id = h.recipient_id AND o.target_email = h.target_email
 LEFT JOIN recipients r ON r.id = h.recipient_id AND r.status = 'ACTIVE' AND r.recipient_kind = 'HUMAN'
    AND r.email = h.target_email
    AND r.claim_key_id = CASE WHEN json_valid(o.attachment_json)
         THEN json_extract(o.attachment_json, '$.manifest.wrapped_dek.claim_key_id') END
`

type RehearsalReceipt struct {
	ID               string `json:"id"`
	RecipientID      string `json:"recipient_id"`
	RecipientLabel   string `json:"recipient_label"`
	TargetEmail      string `json:"target_email"`
	BundleID         string `json:"bundle_id"`
	Status           string `json:"status"`
	CreatedUTC       string `json:"created_utc"`
	ConfirmedUTC     string `json:"confirmed_utc"`
	DeliveryStatus   string `json:"delivery_status"`
	NextRetryUTC     string `json:"next_retry_utc,omitempty"`
	Mock             bool   `json:"mock"`
	CurrentRecipient bool   `json:"current_recipient"`
	CanConfirm       bool   `json:"can_confirm"`
}

const rehearsalSelect = `
 SELECT h.id, h.recipient_id, h.recipient_label, h.target_email, h.bundle_id,
        h.status, h.created_utc, h.confirmed_utc, COALESCE(o.status,'UNKNOWN'),
        CASE WHEN o.status='FAILED_RETRYING' THEN o.next_retry_utc ELSE '' END,
        COALESCE(o.provider_message_id LIKE 'mock-%',0), r.id IS NOT NULL,
        COALESCE(o.provider_message_id <> '',0)
` + rehearsalFrom

func (e *Engine) readReceipt(row interface{ Scan(...any) error }) (RehearsalReceipt, error) {
	var rec RehearsalReceipt
	var providerRecorded bool
	err := row.Scan(&rec.ID, &rec.RecipientID, &rec.RecipientLabel, &rec.TargetEmail, &rec.BundleID, &rec.Status,
		&rec.CreatedUTC, &rec.ConfirmedUTC, &rec.DeliveryStatus, &rec.NextRetryUTC, &rec.Mock, &rec.CurrentRecipient, &providerRecorded)
	if err != nil {
		return rec, err
	}
	if rec.DeliveryStatus != OutboxStatusAcceptedByProvider && e.UsesMockMail() {
		rec.Mock = true
	}
	rec.CanConfirm = providerRecorded && rec.Status == "SENT" && rec.CurrentRecipient && rec.DeliveryStatus == OutboxStatusAcceptedByProvider
	return rec, nil
}

func (e *Engine) Rehearsals(ctx context.Context) ([]RehearsalReceipt, error) {
	rows, err := e.store.DB().QueryContext(ctx, rehearsalSelect+` ORDER BY h.created_utc DESC, h.rowid DESC LIMIT 30`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]RehearsalReceipt, 0)
	for rows.Next() {
		item, err := e.readReceipt(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

// Pass the current transaction during confirmation: the address, card and
// delivery could otherwise change between a successful check and the write.
func (e *Engine) RehearsalByID(ctx context.Context, tx *sql.Tx, id string) (RehearsalReceipt, error) {
	q := rehearsalSelect + ` WHERE h.id = ?`
	if tx != nil {
		return e.readReceipt(tx.QueryRowContext(ctx, q, id))
	}
	return e.readReceipt(e.store.DB().QueryRowContext(ctx, q, id))
}

// HandoffSummary intentionally contains no names, destinations, message text,
// dates, or identifiers. A personal note or agent grant is not a family plan.
type HandoffSummary struct {
	MockMail         bool `json:"mock_mail"`
	People           int  `json:"people"`
	Assigned         int  `json:"assigned"`
	Cards            int  `json:"cards"`
	Confirmed        int  `json:"confirmed"`
	AcceptedChannels int  `json:"accepted_channels"`
}

// Both views use the same active item version, current card, address and
// acknowledged delivery. The 30 most recent receipts alone cannot establish
// whether a person completed a rehearsal during the last year.
const handoffCTE = `
	WITH assigned AS (
	  SELECT g.recipient_id AS id, COUNT(DISTINCT g.item_id) AS item_count
	  FROM vault_item_grants g
	  JOIN vault_items i ON i.id=g.item_id AND i.item_version=g.item_version
	  WHERE g.status='ACTIVE' AND i.status='ACTIVE' AND i.ownership_mode='RECIPIENTS'
	  GROUP BY g.recipient_id
	), verified AS (
	  SELECT DISTINCT h.recipient_id AS id ` + rehearsalFrom + `
	  WHERE h.status='CONFIRMED' AND r.id IS NOT NULL
	    AND r.decryptor_verified_utc = h.confirmed_utc
	    AND h.confirmed_utc BETWEEN ? AND ? AND h.created_utc <= h.confirmed_utc
	    AND o.status='ACCEPTED_BY_PROVIDER' AND o.provider_message_id <> ''
	    AND o.provider_message_id NOT LIKE 'mock-%'
	)
`

func (e *Engine) handoffWindow() []any {
	now := e.clock.Now().UTC()
	return []any{now.Add(-365 * 24 * time.Hour).Format(store.TimeFormatUTC), now.Format(store.TimeFormatUTC)}
}

func (e *Engine) Handoff(ctx context.Context) (HandoffSummary, error) {
	summary := HandoffSummary{MockMail: e.UsesMockMail()}
	err := e.store.DB().QueryRowContext(ctx, handoffCTE+`
    SELECT COUNT(*), COUNT(a.id),
	       COUNT(CASE WHEN a.id IS NOT NULL AND p.card_printed_utc <> '' THEN 1 END),
	       COUNT(CASE WHEN a.id IS NOT NULL AND v.id IS NOT NULL THEN 1 END),
	       (SELECT COUNT(1) FROM notification_channels WHERE enabled=1 AND last_status='OK')
	FROM recipients p LEFT JOIN assigned a ON p.id=a.id LEFT JOIN verified v ON v.id=p.id
	WHERE p.status='ACTIVE' AND p.recipient_kind='HUMAN'`, e.handoffWindow()...).
		Scan(&summary.People, &summary.Assigned, &summary.Cards, &summary.Confirmed, &summary.AcceptedChannels)
	return summary, err
}

func (e *Engine) annualRehearsal(ctx context.Context) HealthCheckItem {
	s, err := e.Handoff(ctx)
	item := HealthCheckItem{Key: "annual_rehearsal", Label: "亲友演练（近 365 天）", Status: "WARN"}
	switch {
	case err != nil:
		item.Status, item.Details = "FAIL", "无法核对当前收信人与演练记录，请稍后重试"
	case s.MockMail:
		item.Details = "当前为模拟邮箱，演练仅在本机进行，不能计作真实亲友回报"
	case s.Assigned == 0:
		item.Details = "尚无指定亲友收取的有效信件。仅自己可见的笔记与自动任务不计入。"
	default:
		item.Details = fmt.Sprintf("当前有信件的 %d 位亲友中，%d 位已核对演练暗号。换卡或换邮箱后请重新演练。", s.Assigned, s.Confirmed)
		if s.Assigned == s.Confirmed {
			item.Status = "OK"
		}
	}
	return item
}
