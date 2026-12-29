package engine

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/afterglow-project/afterglow/internal/store"
)

// A callback can perform an ordinary owner edit while a simulated provider
// request is pending, without races, sleeps, credentials, or external traffic.
type notificationFunc func(context.Context, NotificationMessage) (*NotificationResult, error)

func (f notificationFunc) Send(ctx context.Context, msg NotificationMessage) (*NotificationResult, error) {
	return f(ctx, msg)
}

type publicationFunc func(context.Context, PublishRequest) (*PublishResult, error)

func (f publicationFunc) Publish(ctx context.Context, msg PublishRequest) (*PublishResult, error) {
	return f(ctx, msg)
}

func newDeliveryChannel(t *testing.T, h *testHarness) *NotificationChannel {
	t.Helper()
	ch, err := h.eng.CreateNotificationChannel(t.Context(), CreateNotifyChannelParams{
		Label: "测试手机", Kind: NotifyKindBark, EndpointURL: "fixture-device-01", Enabled: true,
	}, "owner-1")
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func tickWithoutDelivery(t *testing.T, h *testHarness, total time.Duration) {
	t.Helper()
	for elapsed := time.Duration(0); elapsed < total; elapsed += 5 * time.Minute {
		h.clk.Advance(5 * time.Minute)
		if _, err := h.eng.Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSupersededWarningRetryOnlySendsCurrentStageMail(t *testing.T) {
	h := newHarness(t)
	h.setShortPolicy(t, 1)
	newDeliveryChannel(t, h)
	h.eng.SetNotificationDispatcher(notificationFunc(func(context.Context, NotificationMessage) (*NotificationResult, error) {
		return &NotificationResult{HTTPStatus: 200}, nil
	}))

	// Mail fails, a second channel accepts the alert and the owner enters GRACE.
	// When SMTP recovers, mailing yesterday's WARNING as well would be misleading.
	tickWithoutDelivery(t, h, time.Hour)
	h.mailer.alwaysFail = true
	if n, err := h.eng.ProcessOutboxOnce(t.Context()); err != nil || n != 1 {
		t.Fatalf("failed SMTP attempt: n=%d err=%v", n, err)
	}
	if n, err := h.eng.ProcessNotificationDeliveriesOnce(t.Context()); err != nil || n != 1 {
		t.Fatalf("push: n=%d err=%v", n, err)
	}
	tickWithoutDelivery(t, h, 30*time.Minute)
	h.mailer.alwaysFail = false
	if n, err := h.eng.ProcessOutboxOnce(t.Context()); err != nil || n != 1 {
		t.Fatalf("current stage must be the only SMTP attempt: n=%d err=%v", n, err)
	}
	var status, token string
	if err := h.st.DB().QueryRow(`
		SELECT d.status, t.raw_token_ephemeral FROM outbox_deliveries d
		JOIN quick_checkin_tokens t ON t.id = d.token_ref_id WHERE d.kind = 'OWNER_WARNING'
	`).Scan(&status, &token); err != nil || status != OutboxStatusCancelled || token != "" {
		t.Fatalf("stale warning: status=%q token_scrubbed=%v err=%v", status, token == "", err)
	}
	ps, err := h.eng.GetPulseState(t.Context())
	if err != nil || ps.Status != StatusGrace || ps.StageNotifiedUTC == "" {
		t.Fatalf("current grace notification must still be recorded: %v %v", ps, err)
	}
}

func TestExpiredMailDoesNotBlockHealthOrStartCountdown(t *testing.T) {
	h := newHarness(t)
	h.setShortPolicy(t, 1)
	tickWithoutDelivery(t, h, time.Hour)
	ctx := t.Context()
	if err := h.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE quick_checkin_tokens SET expires_utc = ?`,
			h.clk.Now().Add(-time.Minute).Format(store.TimeFormatUTC)); err != nil {
			return err
		}
		_, _, err := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
			StateEpoch: 1, Kind: "HEALTH_ALERT", TargetEmail: "owner@example.com", Subject: "Health", Now: h.clk.Now(),
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := h.eng.ProcessOutboxOnce(ctx); err != nil || n != 1 || h.mailer.delivered[0].Subject != "Health" {
		t.Fatalf("expected one health message only, got %d, err=%v", n, err)
	}
	ps, err := h.eng.GetPulseState(ctx)
	if err != nil || ps.Status != StatusWarning || ps.StageNotifiedUTC != "" {
		t.Fatalf("expired warning must not start countdown: %v %v", ps, err)
	}
}

func TestReviewKeepsSameRoundWitnessMailAcrossEpoch(t *testing.T) {
	h := newHarness(t)
	h.setShortPolicy(t, 1)
	h.addWitness(t, "wit-1", "Witness", "witness@example.com", "witness-test-passphrase")
	h.advanceStepByStep(t, 115*time.Minute, 5*time.Minute)
	tickWithoutDelivery(t, h, 5*time.Minute)
	if _, err := h.st.DB().Exec(`UPDATE pulse_state SET status = 'PAUSED_ANOMALY', state_epoch = state_epoch + 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if n, err := h.eng.ProcessOutboxOnce(t.Context()); err != nil || n != 0 {
		t.Fatalf("do not mail a temporarily unusable invitation during a pause: n=%d, err=%v", n, err)
	}
	if _, err := h.st.DB().Exec(`UPDATE pulse_state SET status = 'REVIEW_REQUIRED', state_epoch = state_epoch + 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if n, err := h.eng.ProcessOutboxOnce(t.Context()); err != nil || n != 1 {
		t.Fatalf("review must retain same-round witness invitation: n=%d, err=%v", n, err)
	}
	raw := h.extractLatestMailToken(t, "witness@example.com")
	info, err := h.eng.InspectWitnessToken(t.Context(), raw)
	if err != nil || info.Status != StatusReviewRequired {
		t.Fatalf("witness invitation must be usable during review: %v %v", info, err)
	}
}

func TestChannelTestResultBoundToConfiguration(t *testing.T) {
	h := newHarness(t)
	ch := newDeliveryChannel(t, h)
	h.eng.SetNotificationDispatcher(notificationFunc(func(ctx context.Context, msg NotificationMessage) (*NotificationResult, error) {
		replacement := "fixture-device-02"
		if _, err := h.eng.UpdateNotificationChannel(ctx, msg.ChannelID, UpdateNotifyChannelParams{EndpointURL: &replacement}, "owner-1"); err != nil {
			t.Fatal(err)
		}
		return &NotificationResult{HTTPStatus: 200}, nil
	}))
	if _, err := h.eng.TestNotificationChannel(t.Context(), ch.ID, "owner-1"); !errors.Is(err, ErrEndpointTestChanged) {
		t.Fatal("a test of the old endpoint must not verify the new endpoint")
	}
	channels, err := h.eng.ListNotificationChannels(t.Context())
	if err != nil || len(channels) != 1 || channels[0].LastStatus != "" || channels[0].LastTestedUTC != "" {
		t.Fatalf("obsolete test should leave updated endpoint unverified: %+v err=%v", channels, err)
	}
}

func TestPublishTestResultBoundToConfiguration(t *testing.T) {
	h := newHarness(t)
	target, err := h.eng.CreatePublishTarget(t.Context(), CreatePublishTargetParams{
		Kind: PublishTargetCustomWebhook, Label: "测试目标", Enabled: true,
		EndpointURL: "http://127.0.0.1:18091/test", AllowInsecure: true,
	}, "owner-1")
	if err != nil {
		t.Fatal(err)
	}
	h.eng.SetPublicPublisher(publicationFunc(func(ctx context.Context, _ PublishRequest) (*PublishResult, error) {
		replacement := "fixture-token-02"
		if _, err := h.eng.UpdatePublishTarget(ctx, target.ID, UpdatePublishTargetParams{AccessToken: &replacement, AllowInsecure: true}, "owner-1"); err != nil {
			t.Fatal(err)
		}
		return &PublishResult{}, nil
	}))
	if _, err := h.eng.TestPublishTarget(t.Context(), target.ID, "owner-1"); !errors.Is(err, ErrEndpointTestChanged) {
		t.Fatal("an obsolete publishing test must not report success for a different target")
	}
	targets, err := h.eng.ListPublishTargets(t.Context())
	if err != nil || len(targets) != 1 || targets[0].LastStatus != "" || targets[0].LastTestedUTC != "" {
		t.Fatalf("obsolete test should leave updated target unverified: %+v err=%v", targets, err)
	}
}

func TestChannelTestPersistsAfterDisconnectAndReportsWriteFailure(t *testing.T) {
	h := newHarness(t)
	ch := newDeliveryChannel(t, h)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.eng.SetNotificationDispatcher(notificationFunc(func(context.Context, NotificationMessage) (*NotificationResult, error) {
		h.clk.Advance(3 * time.Second)
		cancel()
		return &NotificationResult{HTTPStatus: 200}, nil
	}))
	if _, err := h.eng.TestNotificationChannel(ctx, ch.ID, "owner-1"); err != nil {
		t.Fatalf("provider receipt must outlive request cancellation: %v", err)
	}
	channels, err := h.eng.ListNotificationChannels(t.Context())
	if err != nil || len(channels) != 1 || channels[0].LastStatus != "OK" || channels[0].LastTestedUTC != h.clk.Now().Format(store.TimeFormatUTC) {
		t.Fatalf("receipt must reflect completion time: %+v err=%v", channels, err)
	}
	if _, err := h.st.DB().Exec(`CREATE TRIGGER simulate_write_error BEFORE UPDATE ON notification_channels BEGIN SELECT RAISE(ABORT,'test write error'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.TestNotificationChannel(t.Context(), ch.ID, "owner-1"); !errors.Is(err, ErrEndpointTestStorage) {
		t.Fatal("failed local writes must not look like confirmed tests")
	}
}

func TestLateNotificationResponseDoesNotSetNewChannelStatus(t *testing.T) {
	for _, failed := range []bool{false, true} {
		name := "accepted"
		if failed {
			name = "failed"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.setShortPolicy(t, 1)
			newDeliveryChannel(t, h)
			tickWithoutDelivery(t, h, time.Hour)
			h.eng.SetNotificationDispatcher(notificationFunc(func(ctx context.Context, msg NotificationMessage) (*NotificationResult, error) {
				replacement := "fixture-device-02"
				if _, err := h.eng.UpdateNotificationChannel(ctx, msg.ChannelID, UpdateNotifyChannelParams{EndpointURL: &replacement}, "owner-1"); err != nil {
					t.Fatal(err)
				}
				if failed {
					return nil, errors.New("provider busy")
				}
				return &NotificationResult{HTTPStatus: 200}, nil
			}))
			if n, err := h.eng.ProcessNotificationDeliveriesOnce(t.Context()); err != nil || n != 1 {
				t.Fatalf("notification processing: n=%d, err=%v", n, err)
			}
			channels, err := h.eng.ListNotificationChannels(t.Context())
			if err != nil || len(channels) != 1 || channels[0].LastStatus != "" || channels[0].LastError != "" {
				t.Fatalf("old result must not apply to new channel: %+v err=%v", channels, err)
			}
			deliveries, err := h.eng.ListNotificationDeliveries(t.Context(), 10)
			if err != nil || len(deliveries) != 1 || deliveries[0].AttemptCount != 1 {
				t.Fatalf("retain actual attempt history: %+v err=%v", deliveries, err)
			}
			ps, err := h.eng.GetPulseState(t.Context())
			if err != nil || ps.StageNotifiedUTC != "" {
				t.Fatalf("receipt for old configuration must not start countdown: %+v err=%v", ps, err)
			}
		})
	}
}

func TestChannelFilterHonouredOnRetryAndHealthAlertPreserved(t *testing.T) {
	h := newHarness(t)
	h.setShortPolicy(t, 1)
	ctx := t.Context()
	ch := newDeliveryChannel(t, h)
	tickWithoutDelivery(t, h, time.Hour)
	h.eng.SetNotificationDispatcher(notificationFunc(func(context.Context, NotificationMessage) (*NotificationResult, error) {
		return &NotificationResult{HTTPStatus: 503}, errors.New("temporarily busy")
	}))
	if n, err := h.eng.ProcessNotificationDeliveriesOnce(ctx); err != nil || n != 1 {
		t.Fatalf("initial failed attempt: n=%d, err=%v", n, err)
	}
	log, err := h.eng.ListNotificationDeliveries(ctx, 10)
	if err != nil || len(log) != 1 || log[0].Status != NotifyDeliveryFailedRetrying || log[0].NextRetryUTC != h.clk.Now().Add(time.Minute).Format(store.TimeFormatUTC) {
		t.Fatalf("expected one retry scheduled in one minute: %+v err=%v", log, err)
	}
	urgent := NotifyStageUrgent
	if _, err := h.eng.UpdateNotificationChannel(ctx, ch.ID, UpdateNotifyChannelParams{StageFilter: &urgent}, "owner-1"); err != nil {
		t.Fatal(err)
	}
	h.clk.Advance(time.Minute)
	if n, err := h.eng.ProcessNotificationDeliveriesOnce(ctx); err != nil || n != 0 {
		t.Fatalf("do not retry warning after unsubscribing: n=%d err=%v", n, err)
	}
	log, err = h.eng.ListNotificationDeliveries(ctx, 10)
	if err != nil || len(log) != 1 || log[0].Status != NotifyDeliveryCancelled || log[0].NextRetryUTC != "" {
		t.Fatalf("cancelled warning must not promise a new retry: %+v err=%v", log, err)
	}
	ps, err := h.eng.GetPulseState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.WithTx(ctx, func(tx *sql.Tx) error {
		return h.eng.enqueueStageNotificationsTx(ctx, tx, ps.StateEpoch, 2, NotifyStageHealthUrgent, "Health", "Disk full", "URGENT", h.clk.Now())
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.OwnerActiveCheckin(ctx, "web", "owner-1"); err != nil {
		t.Fatal(err)
	}
	h.eng.SetNotificationDispatcher(notificationFunc(func(_ context.Context, m NotificationMessage) (*NotificationResult, error) {
		if m.Stage != NotifyStageHealthUrgent {
			t.Fatalf("unexpected stage %q", m.Stage)
		}
		return &NotificationResult{HTTPStatus: 200}, nil
	}))
	if n, err := h.eng.ProcessNotificationDeliveriesOnce(ctx); err != nil || n != 1 {
		t.Fatalf("a check-in does not resolve an infrastructure alert: n=%d err=%v", n, err)
	}
	ps, err = h.eng.GetPulseState(ctx)
	if err != nil || ps.Status != StatusActive || ps.StageNotifiedUTC != "" {
		t.Fatalf("a health alert must not affect the stage countdown: %+v err=%v", ps, err)
	}
}

func seedDeliveryDrill(t *testing.T, h *testHarness, channel string) {
	t.Helper()
	stamp := h.clk.Now().Format(store.TimeFormatUTC)
	if _, err := h.st.DB().Exec(`
		INSERT INTO recipients (id, label, email, claim_key_id, created_utc, updated_utc)
			VALUES ('r1', 'Family', 'family@example.com', '0123456789abcdef', ?1, ?1);
		INSERT INTO rehearsal_runs (id, recipient_id, recipient_label, target_email, bundle_id, expected_code_hash, created_utc)
			VALUES ('run1', 'r1', 'Family', 'family@example.com', 'b1', 'fixture', ?1);
		INSERT INTO outbox_deliveries (id, idempotency_key, state_epoch, release_id, bundle_id, recipient_id,
			kind, channel_id, target_email, rfc_message_id, subject, body_text, attachment_json, next_retry_utc, created_utc, updated_utc)
			VALUES ('d1', 'drill-run1', 1, 'run1', 'b1', 'r1', 'DRILL_BUNDLE', ?2,
				'family@example.com', '<fixture@afterglow.test>', 'Drill', 'Test',
				'{"manifest":{"is_drill":true,"bundle_id":"b1","recipient_id":"r1","wrapped_dek":{"claim_key_id":"0123456789abcdef"}}}',
				?1, ?1, ?1);
	`, stamp, channel); err != nil {
		t.Fatal(err)
	}
}

func TestDrillRetryRechecksHumanRecipientAndOriginalDestination(t *testing.T) {
	for _, tc := range []struct{ name, edit string }{
		{"unchanged", ""},
		{"email", `UPDATE recipients SET email = 'changed@example.com'`},
		{"revoked", `UPDATE recipients SET status = 'REVOKED'`},
		{"agent", `UPDATE recipients SET recipient_kind = 'AGENT'`},
		{"new_card", `UPDATE recipients SET claim_key_id = '0011223344556677'`},
		{"different_run", `UPDATE rehearsal_runs SET bundle_id = 'other-bundle'`},
		{"finished", `UPDATE rehearsal_runs SET status = 'CONFIRMED'`},
		{"invalid_attachment", `UPDATE outbox_deliveries SET attachment_json = 'incomplete'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			seedDeliveryDrill(t, h, h.eng.DrillChannelID())
			h.mailer.alwaysFail = true
			if n, err := h.eng.ProcessOutboxOnce(t.Context()); err != nil || n != 1 {
				t.Fatalf("expected a failed first attempt: n=%d err=%v", n, err)
			}
			h.mailer.alwaysFail = false
			wantN, wantState := 1, OutboxStatusAcceptedByProvider
			if tc.edit != "" {
				if _, err := h.st.DB().Exec(tc.edit); err != nil {
					t.Fatal(err)
				}
				wantN, wantState = 0, OutboxStatusCancelled
			}
			h.clk.Advance(time.Minute)
			if n, err := h.eng.ProcessOutboxOnce(t.Context()); err != nil || n != wantN || len(h.mailer.delivered) != wantN {
				t.Fatalf("unexpected drill retry: n=%d want=%d err=%v", n, wantN, err)
			}
			var status string
			if err := h.st.DB().QueryRow(`SELECT status FROM outbox_deliveries WHERE id = 'd1'`).Scan(&status); err != nil || status != wantState {
				t.Fatalf("drill status=%s, want %s, err=%v", status, wantState, err)
			}
		})
	}
}

func TestNotifyScoreNeedsReceiptsDistinctServicesAndUrgentCoverage(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	check := func(wantScore int, wantStatus string, verified int64) {
		t.Helper()
		r, err := h.eng.ComputeEvidenceStrength(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, dim := range r.Dimensions {
			if dim.Key == "notify_ladder" {
				if dim.Score != wantScore || dim.Status != wantStatus || r.VerifiedNotifyChannels != verified {
					t.Fatalf("unexpected score: %+v, verified %d", dim, r.VerifiedNotifyChannels)
				}
				return
			}
		}
		t.Fatal("missing notification dimension")
	}
	check(0, "WEAK", 0)
	a := newDeliveryChannel(t, h)
	b := newDeliveryChannel(t, h)
	update := func(id, kind, filter, status string, enabled int) {
		t.Helper()
		if _, err := h.st.DB().Exec(`UPDATE notification_channels SET kind = ?, stage_filter = ?, last_status = ?, enabled = ? WHERE id = ?`, kind, filter, status, enabled, id); err != nil {
			t.Fatal(err)
		}
	}
	update(a.ID, NotifyKindBark, NotifyStageWarning, "ERROR", 1)
	update(b.ID, NotifyKindBark, NotifyStageUrgent, "ERROR", 1)
	check(5, "WEAK", 0)
	update(a.ID, NotifyKindBark, NotifyStageWarning, "OK", 1)
	check(19, "MODERATE", 1)
	update(b.ID, NotifyKindBark, NotifyStageUrgent, "OK", 1)
	check(24, "MODERATE", 2)
	update(b.ID, NotifyKindFeishu, NotifyStageWarning, "OK", 1)
	check(30, "MODERATE", 2)
	update(b.ID, NotifyKindFeishu, NotifyStageAll, "OK", 1)
	check(35, "STRONG", 2)
	update(b.ID, NotifyKindFeishu, NotifyStageAll, "OK", 0)
	check(19, "MODERATE", 1)
}

func TestDrillsCannotCrossMailModes(t *testing.T) {
	for _, tc := range []struct {
		name, original, state string
		mock, send            bool
	}{
		{"legacy_smtp", "default-mock-smtp", "PENDING", false, false},
		{"legacy_mock", "default-mock-smtp", "PENDING", true, false},
		{"mock_to_smtp", "drill-mock-v1", "FAILED_RETRYING", false, false},
		{"smtp_to_mock", "drill-smtp-v1", "PENDING", true, false},
		{"expired_lease", "drill-mock-v1", "IN_FLIGHT", false, false},
		{"mock", "drill-mock-v1", "PENDING", true, true},
		{"smtp", "drill-smtp-v1", "PENDING", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.mailer.mockFallback = nil // synthetic provider accepted via the real-mode code path
			if tc.mock {
				h.eng.mailer = &MockSMTPProvider{Store: h.st, Clock: h.clk}
			}
			seedDeliveryDrill(t, h, tc.original)
			if _, err := h.st.DB().Exec(`UPDATE outbox_deliveries SET status=?,
				next_retry_utc=CASE WHEN ?='FAILED_RETRYING' THEN '2099-01-01T00:00:00Z' ELSE next_retry_utc END,
				lease_until_utc='2000-01-01T00:00:00Z' WHERE id='d1'`, tc.state, tc.state); err != nil {
				t.Fatal(err)
			}
			n, err := h.eng.ProcessOutboxOnce(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			var status, lastErr, next string
			var mocks int
			if err := h.st.DB().QueryRow(`SELECT status,last_error,next_retry_utc,(SELECT COUNT(*) FROM mock_mailbox) FROM outbox_deliveries WHERE id='d1'`).Scan(&status, &lastErr, &next, &mocks); err != nil {
				t.Fatal(err)
			}
			if tc.send {
				if n != 1 || status != OutboxStatusAcceptedByProvider || (tc.mock && mocks != 1) || (!tc.mock && len(h.mailer.delivered) != 1) {
					t.Fatalf("unexpected accepted drill: processed=%d state=%q mock=%d smtp=%d", n, status, mocks, len(h.mailer.delivered))
				}
			} else if n != 0 || mocks != 0 || len(h.mailer.delivered) != 0 || status != OutboxStatusCancelled || !strings.Contains(lastErr, "重新演练") || next != "" {
				t.Fatalf("ambiguous drill must cancel without a send: processed=%d state=%q detail=%q", n, status, lastErr)
			}
		})
	}
}
