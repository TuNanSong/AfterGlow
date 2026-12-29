package engine

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/afterglow-project/afterglow/internal/store"
)

func TestDeploymentModeProfileDerivationAndSleepTolerance(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	clk := &fakeClock{now: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)}
	eng := New(st, clk, &MockSMTPProvider{Store: st, Clock: clk}, nil)

	// Seed owner_profile so notifications/outbox can resolve owner email.
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO owner_profile (
			id, instance_id, display_name, email, login_password_hash,
			vault_kdf_salt_b64url, vault_kdf_params_json, wrapped_vault_kek_master_json,
			wrapped_vault_kek_recovery_json, recovery_auth_key_hash, owner_sign_pub_b64url,
			wrapped_sign_priv_owner_json, kill_switch_hash, created_utc, updated_utc
		) VALUES (1, 'inst-mac-1', 'Mac Owner', 'owner@example.com', 'h', 's', '{}', '{}', '{}', 'r', 'p', '{}', 'k', ?, ?)
	`, clk.Now().Format(store.TimeFormatUTC), clk.Now().Format(store.TimeFormatUTC)); err != nil {
		t.Fatal(err)
	}

	// Activate directly in MAC_STANDALONE mode -> derives DESKTOP_SLEEP_TOLERANT (1h buffer gap, 30d active clock jump)
	if err := st.WithTx(ctx, func(tx *sql.Tx) error {
		return eng.ActivateOnSetupWithOptionsTx(ctx, tx, "owner-1", true, DeploymentModeMacStandalone)
	}); err != nil {
		t.Fatalf("ActivateOnSetupWithOptionsTx failed: %v", err)
	}

	ps, err := eng.GetPulseState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ps.DeploymentMode != DeploymentModeMacStandalone || ps.RuntimeProfile != RuntimeProfileDesktopSleepTolerant {
		t.Fatalf("unexpected mode/profile: %s / %s", ps.DeploymentMode, ps.RuntimeProfile)
	}
	if ps.MaxTickGapSec != DesktopSleepDefaultTickGapSec || ps.MaxClockJumpSec != DesktopSleepDefaultClockJumpSec {
		t.Fatalf("unexpected default clock guards: gap=%d jump=%d", ps.MaxTickGapSec, ps.MaxClockJumpSec)
	}

	// Set 14-day heartbeat, 3-day warning/grace
	if _, err := eng.UpdatePolicy(ctx, PolicyUpdate{
		HeartbeatIntervalSec:  14 * 86400,
		WarningDurationSec:    3 * 86400,
		GraceDurationSec:      3 * 86400,
		ObjectionDurationSec:  1 * 86400,
		MaxPassiveStreakSec:   90 * 86400,
		RequiredWitnessQuorum: 0,
		ConfirmNoWitnessRisk:  true,
		SoloMode:              true,
	}, "owner-1"); err != nil {
		t.Fatalf("UpdatePolicy failed: %v", err)
	}

	// Simulate Mac shut down / asleep for 29 days (<= 30 days desktop limit):
	// First tick absorbs sleep without PAUSED_ANOMALY and without skipping straight to RELEASING.
	clk.Advance(29 * 24 * time.Hour)
	ps, err = eng.Tick(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ps.Status != StatusActive {
		t.Fatalf("expected first wake tick to absorb gap while staying ACTIVE, got %s (reason=%s)", ps.Status, ps.AnomalyReason)
	}

	// Second tick (1 minute later) single-steps into WARNING (never straight to RELEASING!)
	clk.Advance(1 * time.Minute)
	ps, err = eng.Tick(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ps.Status != StatusWarning {
		t.Fatalf("expected single-step transition into WARNING, got %s", ps.Status)
	}
	// Dispatch warning mail so stage_notified_utc gets stamped
	if _, err := eng.ProcessOutboxOnce(ctx); err != nil {
		t.Fatal(err)
	}
	ps, _ = eng.GetPulseState(ctx)
	if ps.StageNotifiedUTC == "" {
		t.Fatalf("expected stage_notified_utc to be populated after WARNING mail dispatch")
	}

	// While in WARNING buffer under DESKTOP_SLEEP_TOLERANT, sleeping 8 hours PAUSES the timer by shifting
	// stage_entered_utc & stage_notified_utc forward by 8h (never letting sleep consume countdown, yet never
	// deadlocking multi-day progress back to zero across nightly sleeps).
	prevNotified := ps.StageNotifiedUTC
	clk.Advance(8 * time.Hour)
	ps, err = eng.Tick(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ps.Status != StatusWarning {
		t.Fatalf("expected WARNING to stay in WARNING after 8h sleep shift, got %s", ps.Status)
	}
	if ps.StageNotifiedUTC == "" || ps.StageNotifiedUTC == prevNotified {
		t.Fatalf("expected DESKTOP_SLEEP_TOLERANT to shift stage_notified_utc forward across sleep, prev=%q cur=%q", prevNotified, ps.StageNotifiedUTC)
	}

	// Prove liveness across nightly 8h sleeps: advance 72h of actual online time (with two more 8h sleeps) -> MUST reach GRACE!
	for day := 0; day < 3; day++ {
		for h := 0; h < 24; h++ {
			clk.Advance(1 * time.Hour)
			ps, err = eng.Tick(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if ps.Status == StatusGrace {
				break
			}
		}
		if ps.Status == StatusGrace {
			break
		}
		clk.Advance(8 * time.Hour)
		ps, err = eng.Tick(ctx)
		if err != nil {
			t.Fatal(err)
		}
	}
	if ps.Status != StatusGrace {
		t.Fatalf("expected DESKTOP_SLEEP_TOLERANT to progress WARNING -> GRACE across nightly sleeps, got %s", ps.Status)
	}

	// Non-ACTIVE policy switch MUST be rejected
	if _, err := eng.UpdatePolicy(ctx, PolicyUpdate{
		DeploymentMode:        DeploymentModeCloudOnly,
		HeartbeatIntervalSec:  14 * 86400,
		WarningDurationSec:    3 * 86400,
		GraceDurationSec:      3 * 86400,
		ObjectionDurationSec:  1 * 86400,
		MaxPassiveStreakSec:   90 * 86400,
		RequiredWitnessQuorum: 0,
		ConfirmNoWitnessRisk:  true,
	}, "owner-1"); !errors.Is(err, ErrPolicyLocked) {
		t.Fatalf("expected ErrPolicyLocked when switching mode outside ACTIVE, got %v", err)
	}

	// Owner returns and checks in -> back to ACTIVE
	if _, err := eng.OwnerActiveCheckin(ctx, "passkey_biometric", "owner-1"); err != nil {
		t.Fatal(err)
	}

	// Simulate > 30 days jump in MAC_STANDALONE ACTIVE -> MUST trip PAUSED_ANOMALY
	clk.Advance(31 * 24 * time.Hour)
	ps, err = eng.Tick(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ps.Status != StatusPausedAnomaly || ps.AnomalyReason != "CLOCK_JUMP_FORWARD" {
		t.Fatalf("expected PAUSED_ANOMALY/CLOCK_JUMP_FORWARD after 31d jump, got %s/%s", ps.Status, ps.AnomalyReason)
	}

	// Resolve anomaly back to ACTIVE and switch to DUAL_CORE -> atomically restores SERVER_24X7 guards (1h/24h)
	if _, err := eng.ResolveAnomalyByOwner(ctx, "owner-1", "verified wake"); err != nil {
		t.Fatal(err)
	}
	ps, err = eng.UpdatePolicy(ctx, PolicyUpdate{
		DeploymentMode:        DeploymentModeDualCore,
		HeartbeatIntervalSec:  14 * 86400,
		WarningDurationSec:    3 * 86400,
		GraceDurationSec:      3 * 86400,
		ObjectionDurationSec:  1 * 86400,
		MaxPassiveStreakSec:   90 * 86400,
		RequiredWitnessQuorum: 0,
		ConfirmNoWitnessRisk:  true,
	}, "owner-1")
	if err != nil {
		t.Fatalf("switch to DUAL_CORE failed: %v", err)
	}
	if ps.DeploymentMode != DeploymentModeDualCore || ps.RuntimeProfile != RuntimeProfileServer24x7 {
		t.Fatalf("expected DUAL_CORE/SERVER_24X7, got %s/%s", ps.DeploymentMode, ps.RuntimeProfile)
	}
	if ps.MaxClockJumpSec != Server24x7DefaultClockJumpSec {
		t.Fatalf("expected server default max_clock_jump_sec=%d, got %d", Server24x7DefaultClockJumpSec, ps.MaxClockJumpSec)
	}

	// Verify UpdatePolicy rejects max_tick_gap_sec > max_clock_jump_sec and SERVER_24X7 > 7d jump cap.
	if _, err := eng.UpdatePolicy(ctx, PolicyUpdate{
		DeploymentMode:        DeploymentModeDualCore,
		HeartbeatIntervalSec:  14 * 86400,
		WarningDurationSec:    3 * 86400,
		GraceDurationSec:      3 * 86400,
		ObjectionDurationSec:  1 * 86400,
		MaxPassiveStreakSec:   90 * 86400,
		MaxTickGapSec:         7200,
		MaxClockJumpSec:       3600,
		RequiredWitnessQuorum: 0,
		ConfirmNoWitnessRisk:  true,
	}, "owner-1"); !errors.Is(err, ErrInvalidPolicyValue) {
		t.Fatalf("expected ErrInvalidPolicyValue when max_tick_gap_sec > max_clock_jump_sec, got %v", err)
	}
	if _, err := eng.UpdatePolicy(ctx, PolicyUpdate{
		DeploymentMode:        DeploymentModeDualCore,
		HeartbeatIntervalSec:  14 * 86400,
		WarningDurationSec:    3 * 86400,
		GraceDurationSec:      3 * 86400,
		ObjectionDurationSec:  1 * 86400,
		MaxPassiveStreakSec:   90 * 86400,
		MaxClockJumpSec:       10 * 86400, // > 7d SERVER_24X7 cap
		RequiredWitnessQuorum: 0,
		ConfirmNoWitnessRisk:  true,
	}, "owner-1"); !errors.Is(err, ErrInvalidPolicyValue) {
		t.Fatalf("expected ErrInvalidPolicyValue when SERVER_24X7 max_clock_jump_sec > 7d, got %v", err)
	}

	// Verify DB-level trigger blocks mismatched deployment_mode/runtime_profile writes even via raw SQL.
	if _, sqlErr := st.DB().ExecContext(ctx, `UPDATE pulse_state SET deployment_mode = 'MAC_STANDALONE', runtime_profile = 'SERVER_24X7' WHERE id = 1`); sqlErr == nil {
		t.Fatalf("expected DB constraint/trigger to reject mismatched deployment_mode/runtime_profile")
	}

	// Under SERVER_24X7, a 25-hour jump MUST trip PAUSED_ANOMALY
	clk.Advance(25 * time.Hour)
	ps, err = eng.Tick(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ps.Status != StatusPausedAnomaly {
		t.Fatalf("expected SERVER_24X7 to trip PAUSED_ANOMALY after 25h jump, got %s", ps.Status)
	}
}

func TestMonotonicLastObservedBlocksSlowBackwardSkew(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// Advance normally to establish high-water mark
	h.clk.Advance(10 * time.Minute)
	ps, err := h.eng.Tick(ctx)
	if err != nil {
		t.Fatal(err)
	}
	highWater := ps.LastObservedUTC

	// Step backward 4 minutes (below 5m single-step tolerance): last_observed_utc MUST NOT regress!
	h.clk.Advance(-4 * time.Minute)
	ps, err = h.eng.Tick(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ps.Status != StatusActive {
		t.Fatalf("expected 4m jitter to stay ACTIVE, got %s", ps.Status)
	}
	if ps.LastObservedUTC != highWater {
		t.Fatalf("last_observed_utc regressed from %s to %s", highWater, ps.LastObservedUTC)
	}

	// Another 2-minute backward step (cumulative 6m behind high-water mark) MUST trip CLOCK_BACKWARD!
	h.clk.Advance(-2 * time.Minute)
	ps, err = h.eng.Tick(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ps.Status != StatusPausedAnomaly || ps.AnomalyReason != "CLOCK_BACKWARD" {
		t.Fatalf("expected cumulative slow backward skew to trip PAUSED_ANOMALY/CLOCK_BACKWARD, got %s/%s", ps.Status, ps.AnomalyReason)
	}
}

func TestAgentDirectiveAbsoluteLeaseCeilingAndAgentCLITaskAction(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// Verify agent_cli_task is allowed ONLY for EXECUTOR, rejected for COMPANION
	if _, err := h.eng.RegisterAgent(ctx, RegisterAgentParams{
		Label:          "Bad Companion",
		Role:           AgentRoleCompanion,
		AllowedActions: []string{"pulse_read", "agent_cli_task"},
	}, "owner-1"); !errors.Is(err, ErrInvalidPolicyValue) {
		t.Fatalf("expected COMPANION with agent_cli_task to be rejected, got %v", err)
	}

	reg, err := h.eng.RegisterAgent(ctx, RegisterAgentParams{
		Label:          "Mac Dual-Track Executor",
		Role:           AgentRoleExecutor,
		AllowedActions: []string{"pulse_read", "handover_package", "local_cleanup", "agent_cli_task"},
		TTL:            365 * 24 * time.Hour,
	}, "owner-1")
	if err != nil {
		t.Fatalf("RegisterAgent with agent_cli_task failed: %v", err)
	}
	agent, err := h.eng.AuthenticateAgent(ctx, reg.BearerToken)
	if err != nil {
		t.Fatal(err)
	}

	// Verify GetAgentPulseView returns deployment_mode, runtime_profile, and token_expires_utc
	view, err := h.eng.GetAgentPulseView(ctx, agent, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if view.DeploymentMode != DeploymentModeDualCore || view.RuntimeProfile != RuntimeProfileServer24x7 || view.TokenExpiresUTC == "" {
		t.Fatalf("unexpected AgentPulseView fields: mode=%s profile=%s exp=%s", view.DeploymentMode, view.RuntimeProfile, view.TokenExpiresUTC)
	}

	// Trigger a dry-run directive and verify RUNNING lease renewal hits the 2h hard ceiling
	if _, err := h.eng.TriggerAgentDryRun(ctx, agent.ID, "owner-1"); err != nil {
		t.Fatal(err)
	}
	claimed, _, err := h.eng.ClaimAgentDirectives(ctx, agent, 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim failed: len=%d err=%v", len(claimed), err)
	}
	d := claimed[0]

	// Renew every 8 minutes for 14 times (112 min < 120 min) -> must succeed
	for i := 1; i <= 14; i++ {
		h.clk.Advance(8 * time.Minute)
		rep, err := h.eng.ReportAgentDirective(ctx, agent, d.ID, d.ClaimToken, DirectiveStatusRunning, map[string]any{
			"progress_seq": i,
			"step":         "working",
		}, "")
		if err != nil {
			t.Fatalf("expected renewal #%d at %dm to succeed, got %v", i, i*8, err)
		}
		if i == 14 {
			// At 112m, lease_until must be capped at 120m (not 122m)
			leaseExp, _ := time.Parse(store.TimeFormatUTC, rep.LeaseUntilUTC)
			if leaseExp.Sub(h.clk.Now()) > 8*time.Minute+time.Second {
				t.Fatalf("expected lease to be capped at 2h absolute ceiling, got remaining %v", leaseExp.Sub(h.clk.Now()))
			}
		}
	}

	// Advance past the 2-hour hard ceiling -> RUNNING renewal MUST be denied AND re-claim MUST auto-fail the directive!
	h.clk.Advance(8 * time.Minute)
	if _, err := h.eng.ReportAgentDirective(ctx, agent, d.ID, d.ClaimToken, DirectiveStatusRunning, map[string]any{
		"progress_seq": 15,
		"step":         "infinite-loop",
	}, ""); !errors.Is(err, ErrDirectiveLeaseDenied) {
		t.Fatalf("expected ErrDirectiveLeaseDenied past 2h absolute ceiling, got %v", err)
	}

	// Attempting to re-claim after hitting 2h absolute ceiling MUST NOT reset lease_started_utc and MUST mark directive FAILED.
	reclaimed, _, err := h.eng.ClaimAgentDirectives(ctx, agent, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 0 {
		t.Fatalf("expected expired-ceiling directive not to be re-claimed, got %d", len(reclaimed))
	}
	var finalStatus, finalErr string
	if err := h.eng.Store().DB().QueryRowContext(ctx, `SELECT status, last_error FROM agent_directives WHERE id = ?`, d.ID).Scan(&finalStatus, &finalErr); err != nil {
		t.Fatal(err)
	}
	if finalStatus != DirectiveStatusFailed {
		t.Fatalf("expected directive past 2h ceiling to auto-fail, got status=%s err=%s", finalStatus, finalErr)
	}
}
