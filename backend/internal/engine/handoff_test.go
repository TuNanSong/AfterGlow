package engine

import (
	"context"
	"testing"
	"time"

	"github.com/afterglow-project/afterglow/internal/store"
)

func TestHandoffCountsCurrentFamilyOnly(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	seedDeliveryDrill(t, h, h.eng.DrillChannelID())
	now := h.clk.Now().Format(store.TimeFormatUTC)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := h.st.DB().Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	verify := func(people, assigned, cards, confirmed int) {
		t.Helper()
		summary, err := h.eng.Handoff(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if summary.People != people || summary.Assigned != assigned || summary.Cards != cards || summary.Confirmed != confirmed {
			t.Fatalf("wrong handoff counts: %+v, want %v", summary, []int{people, assigned, cards, confirmed})
		}
		rows, err := h.eng.OwnerRecipients(ctx, true)
		if err != nil || len(rows) != 1 {
			t.Fatalf("failed detailed handoff: %v, %d rows", err, len(rows))
		}
		row := rows[0]
		switch {
		case row.Status != "ACTIVE":
			if row.Handoff != nil {
				t.Fatal("retired recipient has a progress summary")
			}
		case row.RecipientKind == "AGENT":
			if row.Handoff == nil || row.Handoff.ItemCount != 1 || row.Handoff.Confirmed {
				t.Fatal("local task counted as a human rehearsal or missing")
			}
		default:
			if row.Handoff == nil || row.Handoff.ItemCount != assigned || row.Handoff.Confirmed != (confirmed == 1) {
				t.Fatalf("per-recipient progress disagrees with summary: %+v", row.Handoff)
			}
		}
		check := h.eng.annualRehearsal(ctx)
		if (check.Status == "OK") != (assigned > 0 && confirmed == assigned) {
			t.Fatalf("unexpected health status %+v", check)
		}
	}
	verify(1, 0, 0, 0)
	exec(`INSERT INTO vault_items (id,category,item_version,schema_version,crypto_suite,payload_nonce_b64url,
    payload_ciphertext_b64url,payload_aad_b64url,payload_sha256_b64url,wrapped_dek_owner_json,created_utc,updated_utc)
    VALUES ('note','letter',1,'v1','v1','x','x','x','x','{}',?1,?1);
    INSERT INTO vault_item_grants (id,item_id,item_version,recipient_id,bundle_id,wrapped_dek_recipient_json,
    bundle_manifest_json,owner_signature_b64url,created_utc) VALUES ('g','note',1,'r1','note-v1','{}','{}','x',?1)`, now)
	verify(1, 1, 0, 0)
	exec(`UPDATE recipients SET card_printed_utc=?1, decryptor_verified_utc=?1;
 UPDATE rehearsal_runs SET status='CONFIRMED', confirmed_utc=?1;
 UPDATE outbox_deliveries SET status='ACCEPTED_BY_PROVIDER', provider_message_id='mock-fixture'`, now)
	verify(1, 1, 1, 0)
	exec("UPDATE outbox_deliveries SET provider_message_id='<receipt@test.invalid>'")
	verify(1, 1, 1, 1)
	mock := New(h.st, h.clk, &MockSMTPProvider{Store: h.st, Clock: h.clk}, h.anchor)
	if got := mock.annualRehearsal(ctx); got.Status == "OK" {
		t.Fatal("mock provider reported a passed real drill")
	}
	for _, tc := range []struct {
		q, undo string
		a, c    int
	}{
		{"UPDATE recipients SET email='changed@example.invalid'", "UPDATE recipients SET email='family@example.com'", 1, 1},
		{"UPDATE recipients SET claim_key_id='fedcba9876543210'", "UPDATE recipients SET claim_key_id='0123456789abcdef'", 1, 1},
		{"UPDATE vault_items SET item_version=2", "UPDATE vault_items SET item_version=1", 0, 0},
		{"UPDATE vault_items SET status='DELETED'", "UPDATE vault_items SET status='ACTIVE'", 0, 0},
		{"UPDATE vault_items SET ownership_mode='SELF_ONLY'", "UPDATE vault_items SET ownership_mode='RECIPIENTS'", 0, 0},
		{"UPDATE vault_item_grants SET status='SUPERSEDED'", "UPDATE vault_item_grants SET status='ACTIVE'", 0, 0},
		{"UPDATE outbox_deliveries SET status='DEAD_LETTER'", "UPDATE outbox_deliveries SET status='ACCEPTED_BY_PROVIDER'", 1, 1},
	} {
		exec(tc.q)
		verify(1, tc.a, tc.c, 0)
		exec(tc.undo)
		verify(1, 1, 1, 1)
	}
	exec("UPDATE recipients SET recipient_kind='AGENT'")
	verify(0, 0, 0, 0)
	exec("UPDATE recipients SET recipient_kind='HUMAN'")
	h.clk.Advance(365 * 24 * time.Hour)
	verify(1, 1, 1, 1)
	h.clk.Advance(time.Second)
	verify(1, 1, 1, 0)
	exec("UPDATE recipients SET status='REVOKED'")
	verify(0, 0, 0, 0)
}

func TestRehearsalEligibilityUsesDeliveryReceipt(t *testing.T) {
	h := newHarness(t)
	seedDeliveryDrill(t, h, h.eng.DrillChannelID())
	for _, tc := range []struct {
		state, receipt string
		ok, mock       bool
	}{
		{"PENDING", "", false, false}, {"IN_FLIGHT", "", false, false}, {"CANCELLED", "", false, false},
		{"SENT_AFTER_CANCEL", "<m@invalid>", false, false}, {"DEAD_LETTER", "", false, false},
		{"ACCEPTED_BY_PROVIDER", "", false, false}, {"ACCEPTED_BY_PROVIDER", "mock-fixture", true, true},
		{"ACCEPTED_BY_PROVIDER", "<m@test.invalid>", true, false},
	} {
		_, err := h.st.DB().Exec("UPDATE outbox_deliveries SET status=?,provider_message_id=?", tc.state, tc.receipt)
		if err != nil {
			t.Fatal(err)
		}
		got, err := h.eng.RehearsalByID(context.Background(), nil, "run1")
		if err != nil || got.CanConfirm != tc.ok || got.Mock != tc.mock || got.DeliveryStatus != tc.state {
			t.Fatalf("bad receipt %+v err=%v", got, err)
		}
	}
	if _, err := h.st.DB().Exec("UPDATE outbox_deliveries SET attachment_json='invalid'"); err != nil {
		t.Fatal(err)
	}
	got, err := h.eng.RehearsalByID(context.Background(), nil, "run1")
	if err != nil || got.CanConfirm || got.CurrentRecipient {
		t.Fatal("an unavailable original card must not be treated as current")
	}
}
