package engine

import (
	"context"
	"testing"
	"time"

	"github.com/afterglow-project/afterglow/internal/store"
)

func TestOutboxHealthSeparatesDelayedAndTerminalMail(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := h.clk.Now().UTC()
	stamp := now.Format(store.TimeFormatUTC)
	late := now.Add(-16 * time.Minute).Format(store.TimeFormatUTC)
	future := now.Add(1 * time.Minute).Format(store.TimeFormatUTC)
	_, err := h.st.DB().ExecContext(ctx, `INSERT INTO outbox_deliveries(
 id,idempotency_key,state_epoch,kind,channel_id,target_email,rfc_message_id,subject,body_text,next_retry_utc,created_utc,updated_utc)
 VALUES ('fixture','fixture',1,'OWNER_WARNING','local','owner@example.invalid','id','test','test',?,?,?)`, stamp, stamp, stamp)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ status, created, lease, want string }{
		{"PENDING", stamp, "", "OK"},
		{"PENDING", late, "", "WARN"},
		{"FAILED_RETRYING", stamp, "", "WARN"},
		{"IN_FLIGHT", late, future, "OK"},
		{"IN_FLIGHT", late, stamp, "WARN"},
		{"IN_FLIGHT", late, "", "WARN"},
		{"DEAD_LETTER", stamp, "", "FAIL"},
		{"SENT_AFTER_CANCEL", stamp, "", "FAIL"},
		{"CANCELLED", late, "", "OK"},
		{"ACCEPTED_BY_PROVIDER", late, "", "OK"},
	} {
		_, err := h.st.DB().ExecContext(ctx, "UPDATE outbox_deliveries SET status=?,created_utc=?,lease_until_utc=? WHERE id='fixture'", c.status, c.created, c.lease)
		if err != nil {
			t.Fatal(err)
		}
		rep, err := h.eng.RunHealthCheck(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, item := range rep.Items {
			if item.Key == "outbox_health" {
				got = item.Status
			}
		}
		if got != c.want {
			t.Fatalf("outbox %s / %s: got %s want %s", c.status, c.lease, got, c.want)
		}
	}
}
