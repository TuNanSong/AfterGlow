package engine

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/store"
	"github.com/google/uuid"
)

const (
	clockBackwardTolerance  = 5 * time.Minute
	maxWitnessFailedTries   = 5
	witnessLockDuration     = 15 * time.Minute
	tokenGraceSlack         = 1 * time.Hour
	passiveEarlyWarnLeadSec = 14 * 24 * 3600
)

type Engine struct {
	store           *store.Store
	clock           Clock
	mailer          MailProvider
	anchor          AnchorClient
	webhook         WebhookDispatcher
	notifier        NotificationDispatcher
	publicPublisher PublicPublisher
	healthCfg       HealthProbeConfig
	tokenEncKey     []byte
}

func (e *Engine) SetHealthProbeConfig(cfg HealthProbeConfig) {
	e.healthCfg = cfg
}

func (e *Engine) actionURL(relPath string) string {
	base := strings.TrimRight(strings.TrimSpace(e.healthCfg.PublicBaseURL), "/")
	if base == "" {
		return relPath
	}
	return base + relPath
}

func New(st *store.Store, clk Clock, mailer MailProvider, anchor AnchorClient) *Engine {
	if clk == nil {
		clk = RealClock{}
	}
	if mailer == nil {
		mailer = &MockSMTPProvider{Store: st, Clock: clk}
	}
	defaultKey, err := agcrypto.RandomBytes(32)
	if err != nil {
		panic("engine: failed to generate default token encryption key: " + err.Error())
	}
	return &Engine{
		store:           st,
		clock:           clk,
		mailer:          mailer,
		anchor:          anchor,
		webhook:         NewHTTPWebhookDispatcher(false),
		notifier:        NewHTTPNotificationDispatcher(false),
		publicPublisher: NewHTTPPublicPublisher(false),
		tokenEncKey:     defaultKey,
	}
}

func (e *Engine) Store() *store.Store { return e.store }
func (e *Engine) Clock() Clock        { return e.clock }

func loadPulseStateTx(ctx context.Context, tx *sql.Tx) (*PulseState, error) {
	var ps PulseState
	var statusStr string
	var allowNoWit int
	err := tx.QueryRowContext(ctx, `
		SELECT status, state_epoch, verification_round, deployment_mode, runtime_profile,
		       heartbeat_interval_sec, warning_duration_sec,
		       grace_duration_sec, verification_timeout_sec, objection_duration_sec, max_passive_streak_sec,
		       max_tick_gap_sec, max_clock_jump_sec, provider_outage_pause_sec, required_witness_quorum,
		       allow_no_witness_release, last_alive_utc, last_active_checkin_utc, stage_entered_utc,
		       stage_notified_utc, last_observed_utc, emergency_bundle_revision, anomaly_reason,
		       notification_seq, last_alive_source, snooze_until_utc, snooze_reason
		FROM pulse_state WHERE id = 1
	`).Scan(
		&statusStr, &ps.StateEpoch, &ps.VerificationRound, &ps.DeploymentMode, &ps.RuntimeProfile,
		&ps.HeartbeatIntervalSec, &ps.WarningDurationSec,
		&ps.GraceDurationSec, &ps.VerificationTimeoutSec, &ps.ObjectionDurationSec, &ps.MaxPassiveStreakSec,
		&ps.MaxTickGapSec, &ps.MaxClockJumpSec, &ps.ProviderOutagePauseSec, &ps.RequiredWitnessQuorum,
		&allowNoWit, &ps.LastAliveUTC, &ps.LastActiveCheckinUTC, &ps.StageEnteredUTC,
		&ps.StageNotifiedUTC, &ps.LastObservedUTC, &ps.EmergencyBundleRevision, &ps.AnomalyReason,
		&ps.NotificationSeq, &ps.LastAliveSource, &ps.SnoozeUntilUTC, &ps.SnoozeReason,
	)
	if err != nil {
		return nil, err
	}
	if mode, prof, nErr := NormalizeDeploymentMode(ps.DeploymentMode); nErr == nil {
		ps.DeploymentMode = mode
		ps.RuntimeProfile = prof
	}
	ps.Status = Status(statusStr)
	ps.AllowNoWitnessRelease = allowNoWit != 0
	return &ps, nil
}

func (e *Engine) GetPulseState(ctx context.Context) (*PulseState, error) {
	var ps *PulseState
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		var loadErr error
		ps, loadErr = loadPulseStateTx(ctx, tx)
		return loadErr
	})
	return ps, err
}

func loadOwnerEmailTx(ctx context.Context, tx *sql.Tx) (string, string, error) {
	var email, name string
	err := tx.QueryRowContext(ctx, `SELECT email, display_name FROM owner_profile WHERE id = 1`).Scan(&email, &name)
	return email, name, err
}

func validateDurationRange(sec, minVal int64) bool {
	return sec >= minVal && sec <= MaxPolicyDurationSec
}

// ActivateOnSetupTx transitions UNINITIALIZED -> ACTIVE inside the owner setup transaction.
func (e *Engine) ActivateOnSetupTx(ctx context.Context, tx *sql.Tx, actorID string) error {
	return e.ActivateOnSetupWithModeTx(ctx, tx, actorID, false)
}

func monotonicObservedUTC(prev string, now time.Time) string {
	nowUTC := now.UTC()
	if prev != "" {
		if prevT, err := time.Parse(store.TimeFormatUTC, prev); err == nil && prevT.After(nowUTC) {
			return prevT.Format(store.TimeFormatUTC)
		}
	}
	return nowUTC.Format(store.TimeFormatUTC)
}

// ActivateOnSetupWithModeTx transitions UNINITIALIZED -> ACTIVE, optionally starting directly in Solo Mode (0 witnesses).
func (e *Engine) ActivateOnSetupWithModeTx(ctx context.Context, tx *sql.Tx, actorID string, soloMode bool) error {
	return e.ActivateOnSetupWithOptionsTx(ctx, tx, actorID, soloMode, DeploymentModeDualCore)
}

// ActivateOnSetupWithOptionsTx transitions UNINITIALIZED -> ACTIVE, setting solo mode and deployment_mode/runtime_profile atomically.
func (e *Engine) ActivateOnSetupWithOptionsTx(ctx context.Context, tx *sql.Tx, actorID string, soloMode bool, deploymentMode string) error {
	mode, profile, err := NormalizeDeploymentMode(deploymentMode)
	if err != nil {
		return err
	}
	ps, err := loadPulseStateTx(ctx, tx)
	if err != nil {
		return err
	}
	if ps.Status != StatusUninitialized {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, ps.Status, StatusActive)
	}
	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	nextEpoch := ps.StateEpoch + 1
	reqQuorum := ps.RequiredWitnessQuorum
	allowNoWit := 0
	if ps.AllowNoWitnessRelease {
		allowNoWit = 1
	}
	if soloMode {
		reqQuorum = 0
		allowNoWit = 1
	}
	maxTickGap, maxClockJump := DefaultClockGuardsForProfile(profile)
	res, err := tx.ExecContext(ctx, `
		UPDATE pulse_state
		SET status = 'ACTIVE', state_epoch = ?, verification_round = 1,
		    deployment_mode = ?, runtime_profile = ?,
		    max_tick_gap_sec = ?, max_clock_jump_sec = ?,
		    required_witness_quorum = ?, allow_no_witness_release = ?,
		    last_alive_utc = ?, last_active_checkin_utc = ?,
		    stage_entered_utc = ?, stage_notified_utc = '', last_observed_utc = ?, anomaly_reason = '',
		    last_alive_source = 'owner_setup'
		WHERE id = 1 AND state_epoch = ? AND status = ?
	`, nextEpoch, mode, profile, maxTickGap, maxClockJump, reqQuorum, allowNoWit, nowStr, nowStr, nowStr, nowStr, ps.StateEpoch, string(ps.Status))
	if err != nil {
		return err
	}
	if aff, _ := res.RowsAffected(); aff != 1 {
		return ErrConcurrentStateConflict
	}
	_, err = store.AppendAuditTx(ctx, tx, nextEpoch, "SYSTEM_INITIALIZED", "OWNER", actorID, map[string]any{
		"status":          "ACTIVE",
		"solo_mode":       soloMode,
		"deployment_mode": mode,
		"runtime_profile": profile,
	}, now)
	return err
}

// UpdatePolicy updates state machine durations and witness quorum; allowed ONLY in ACTIVE state.
// Strictly bounds all durations between [60s, 10 years] to prevent time.Duration int64 overflow.
func (e *Engine) UpdatePolicy(ctx context.Context, p PolicyUpdate, actorID string) (*PulseState, error) {
	if !validateDurationRange(p.HeartbeatIntervalSec, MinPolicyDurationSec) ||
		!validateDurationRange(p.WarningDurationSec, MinPolicyDurationSec) ||
		!validateDurationRange(p.GraceDurationSec, MinPolicyDurationSec) ||
		!validateDurationRange(p.ObjectionDurationSec, MinPolicyDurationSec) ||
		!validateDurationRange(p.MaxPassiveStreakSec, MinPolicyDurationSec) ||
		p.RequiredWitnessQuorum < 0 {
		return nil, ErrInvalidPolicyValue
	}
	if p.VerificationTimeoutSec != 0 && !validateDurationRange(p.VerificationTimeoutSec, MinPolicyDurationSec) {
		return nil, ErrInvalidPolicyValue
	}
	if p.MaxTickGapSec != 0 && !validateDurationRange(p.MaxTickGapSec, MinPolicyDurationSec) {
		return nil, ErrInvalidPolicyValue
	}
	if p.MaxClockJumpSec != 0 && !validateDurationRange(p.MaxClockJumpSec, 300) {
		return nil, ErrInvalidPolicyValue
	}
	if p.ProviderOutagePauseSec != 0 && !validateDurationRange(p.ProviderOutagePauseSec, MinPolicyDurationSec) {
		return nil, ErrInvalidPolicyValue
	}
	if p.SoloMode {
		p.RequiredWitnessQuorum = 0
		p.ConfirmNoWitnessRisk = true
	}
	if p.RequiredWitnessQuorum == 0 && !p.ConfirmNoWitnessRisk {
		return nil, ErrNoWitnessRiskUnverified
	}
	var nextMode, nextProfile string
	modeRequested := strings.TrimSpace(p.DeploymentMode) != ""
	if modeRequested {
		var mErr error
		nextMode, nextProfile, mErr = NormalizeDeploymentMode(p.DeploymentMode)
		if mErr != nil {
			return nil, mErr
		}
	}
	var updated *PulseState
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if ps.Status != StatusActive {
			return ErrPolicyLocked
		}
		effMode := ps.DeploymentMode
		effProfile := ps.RuntimeProfile
		profileChanged := false
		if modeRequested {
			effMode = nextMode
			if nextProfile != ps.RuntimeProfile {
				profileChanged = true
			}
			effProfile = nextProfile
		}
		verTimeout := ps.VerificationTimeoutSec
		if p.VerificationTimeoutSec != 0 {
			verTimeout = p.VerificationTimeoutSec
		}
		maxGap := ps.MaxTickGapSec
		maxJump := ps.MaxClockJumpSec
		if profileChanged {
			// Atomically apply canonical clock guards when switching runtime profiles unless explicitly overridden.
			maxGap, maxJump = DefaultClockGuardsForProfile(effProfile)
		}
		if p.MaxTickGapSec != 0 {
			maxGap = p.MaxTickGapSec
		}
		if p.MaxClockJumpSec != 0 {
			maxJump = p.MaxClockJumpSec
		}
		if maxGap > maxJump {
			return ErrInvalidPolicyValue
		}
		if effProfile == RuntimeProfileDesktopSleepTolerant && maxJump > DesktopSleepMaxClockJumpLimitSec {
			return ErrInvalidPolicyValue
		}
		if effProfile == RuntimeProfileServer24x7 && maxJump > Server24x7MaxClockJumpLimitSec {
			return ErrInvalidPolicyValue
		}
		outagePause := ps.ProviderOutagePauseSec
		if p.ProviderOutagePauseSec != 0 {
			outagePause = p.ProviderOutagePauseSec
		}
		allowNoWit := 0
		if p.RequiredWitnessQuorum == 0 && p.ConfirmNoWitnessRisk {
			allowNoWit = 1
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE pulse_state
			SET deployment_mode = ?, runtime_profile = ?,
			    heartbeat_interval_sec = ?, warning_duration_sec = ?, grace_duration_sec = ?,
			    verification_timeout_sec = ?, objection_duration_sec = ?, max_passive_streak_sec = ?,
			    max_tick_gap_sec = ?, max_clock_jump_sec = ?, provider_outage_pause_sec = ?,
			    required_witness_quorum = ?, allow_no_witness_release = ?
			WHERE id = 1 AND state_epoch = ? AND status = 'ACTIVE'
		`, effMode, effProfile, p.HeartbeatIntervalSec, p.WarningDurationSec, p.GraceDurationSec, verTimeout,
			p.ObjectionDurationSec, p.MaxPassiveStreakSec, maxGap, maxJump, outagePause,
			p.RequiredWitnessQuorum, allowNoWit, ps.StateEpoch)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff != 1 {
			return ErrConcurrentStateConflict
		}
		now := e.clock.Now().UTC()
		if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, "POLICY_UPDATED", "OWNER", actorID, map[string]any{
			"deployment_mode":         effMode,
			"runtime_profile":         effProfile,
			"heartbeat_interval_sec":  p.HeartbeatIntervalSec,
			"warning_duration_sec":    p.WarningDurationSec,
			"grace_duration_sec":      p.GraceDurationSec,
			"objection_duration_sec":  p.ObjectionDurationSec,
			"max_passive_streak_sec":  p.MaxPassiveStreakSec,
			"max_tick_gap_sec":        maxGap,
			"max_clock_jump_sec":      maxJump,
			"required_witness_quorum": p.RequiredWitnessQuorum,
		}, now); err != nil {
			return err
		}
		updated, err = loadPulseStateTx(ctx, tx)
		return err
	})
	return updated, err
}

// ownerActiveCheckinTx executes an atomic proof-of-life reset inside an existing transaction.
// When allowClearAnomaly is false (e.g. quick-checkin links), PAUSED_ANOMALY is rejected so rollback/clock
// anomalies cannot be silently cleared without explicit Owner review via ResolveAnomalyByOwner.
func (e *Engine) ownerActiveCheckinTx(ctx context.Context, tx *sql.Tx, source, actorID string, allowClearAnomaly bool) (*PulseState, error) {
	ps, err := loadPulseStateTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	switch ps.Status {
	case StatusUninitialized:
		return nil, ErrNotInExpectedState
	case StatusReleasing, StatusReleaseSubmitted:
		return nil, ErrAlreadyReleased
	case StatusPausedAnomaly:
		if !allowClearAnomaly {
			return nil, ErrAnomalyRequiresResolve
		}
		// Irreversible release invariant: once STAGE_RELEASING has ever started, never revert back to ACTIVE.
		var relCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM audit_events WHERE event_type = 'STAGE_RELEASING'`).Scan(&relCount); err != nil {
			return nil, fmt.Errorf("engine: check irreversible release audit: %w", err)
		}
		if relCount > 0 {
			return nil, ErrAlreadyReleased
		}
	}

	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	wasAlerted := ps.Status != StatusActive
	notifyWitnessCancel := ps.Status == StatusVerification || ps.Status == StatusObjectionWindow || ps.Status == StatusReviewRequired
	if ps.Status == StatusPausedAnomaly {
		var activeWitTokens int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM verification_tokens WHERE consumed_utc = ''`).Scan(&activeWitTokens); err != nil {
			return nil, fmt.Errorf("engine: check pending witness tokens: %w", err)
		}
		if activeWitTokens > 0 {
			notifyWitnessCancel = true
		}
	}

	nextEpoch := ps.StateEpoch
	nextRound := ps.VerificationRound
	if wasAlerted {
		if !IsTransitionAllowed(ps.Status, StatusActive) {
			return nil, fmt.Errorf("%w: %s -> ACTIVE", ErrInvalidTransition, ps.Status)
		}
		nextEpoch = ps.StateEpoch + 1
		nextRound = ps.VerificationRound + 1
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE pulse_state
		SET status = 'ACTIVE', state_epoch = ?, verification_round = ?,
		    last_alive_utc = ?, last_active_checkin_utc = ?,
		    stage_entered_utc = ?, stage_notified_utc = '', last_observed_utc = ?,
		    anomaly_reason = '', last_alive_source = ?, snooze_until_utc = '', snooze_reason = ''
		WHERE id = 1 AND state_epoch = ? AND status = ?
	`, nextEpoch, nextRound, nowStr, nowStr, nowStr, nowStr, source, ps.StateEpoch, string(ps.Status))
	if err != nil {
		return nil, err
	}
	if aff, _ := res.RowsAffected(); aff != 1 {
		return nil, ErrConcurrentStateConflict
	}

	if wasAlerted {
		// Invalidate and scrub all unconsumed verification & quick-checkin tokens, plus cancel stale queued alerts.
		if _, err := tx.ExecContext(ctx, `
			UPDATE verification_tokens SET consumed_utc = ?, raw_token_ephemeral = '' WHERE consumed_utc = ''
		`, nowStr); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE quick_checkin_tokens SET consumed_utc = ?, raw_token_ephemeral = '' WHERE consumed_utc = ''
		`, nowStr); err != nil {
			return nil, err
		}
		if err := cancelStaleAlertOutboxTx(ctx, tx, now); err != nil {
			return nil, err
		}
	}

	if notifyWitnessCancel {
		if err := e.notifyWitnessesCancelledTx(ctx, tx, nextEpoch, now); err != nil {
			return nil, err
		}
	}

	if _, err := store.AppendAuditTx(ctx, tx, nextEpoch, "OWNER_ACTIVE_CHECKIN", "OWNER", actorID, map[string]any{
		"source":          source,
		"previous_status": string(ps.Status),
	}, now); err != nil {
		return nil, err
	}
	return loadPulseStateTx(ctx, tx)
}

// OwnerActiveCheckin records an authenticated Owner check-in (Web console or Kill-Switch).
// Does NOT silently clear PAUSED_ANOMALY; use ResolveAnomalyByOwner for explicit anomaly recovery.
func (e *Engine) OwnerActiveCheckin(ctx context.Context, source, actorID string) (*PulseState, error) {
	var updated *PulseState
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		updated, txErr = e.ownerActiveCheckinTx(ctx, tx, source, actorID, false)
		return txErr
	})
	return updated, err
}

// OwnerActiveCheckinTx executes an atomic proof-of-life check-in inside a caller-managed transaction
// (used by Passkey biometric check-in to consume WebAuthn challenge + check in atomically).
func (e *Engine) OwnerActiveCheckinTx(ctx context.Context, tx *sql.Tx, source, actorID string) (*PulseState, error) {
	return e.ownerActiveCheckinTx(ctx, tx, source, actorID, false)
}

// SetTravelSnooze extends the current ACTIVE check-in deadline by 1..60 days (for offline travel/medical leave)
// without changing the underlying heartbeat policy. Active check-in or ClearTravelSnooze ends it immediately.
func (e *Engine) SetTravelSnooze(ctx context.Context, extraDays int64, reason, actorID string) (*PulseState, error) {
	if extraDays < 1 || extraDays > 60 {
		return nil, ErrInvalidPolicyValue
	}
	reason = truncateUTF8Bytes(strings.TrimSpace(reason), 240)
	var updated *PulseState
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if ps.Status != StatusActive {
			return ErrPolicyLocked
		}
		now := e.clock.Now().UTC()
		base := now
		if lastAlive, pErr := time.Parse(store.TimeFormatUTC, ps.LastAliveUTC); pErr == nil {
			normalDeadline := lastAlive.Add(SafeDuration(ps.HeartbeatIntervalSec))
			if normalDeadline.After(base) {
				base = normalDeadline
			}
		}
		if ps.SnoozeUntilUTC != "" {
			if existingSnooze, sErr := time.Parse(store.TimeFormatUTC, ps.SnoozeUntilUTC); sErr == nil && existingSnooze.After(base) {
				base = existingSnooze
			}
		}
		target := base.Add(time.Duration(extraDays) * 24 * time.Hour)
		maxCap := now.Add(SafeDuration(ps.HeartbeatIntervalSec) + 60*24*time.Hour)
		if target.After(maxCap) {
			target = maxCap
		}
		targetStr := target.UTC().Format(store.TimeFormatUTC)
		res, err := tx.ExecContext(ctx, `
			UPDATE pulse_state
			SET snooze_until_utc = ?, snooze_reason = ?
			WHERE id = 1 AND state_epoch = ? AND status = 'ACTIVE'
		`, targetStr, reason, ps.StateEpoch)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff != 1 {
			return ErrConcurrentStateConflict
		}
		if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, "TRAVEL_SNOOZE_SET", "OWNER", actorID, map[string]any{
			"extra_days":       extraDays,
			"snooze_until_utc": targetStr,
			"reason":           reason,
		}, now); err != nil {
			return err
		}
		updated, err = loadPulseStateTx(ctx, tx)
		return err
	})
	return updated, err
}

// ClearTravelSnooze cancels an active travel extension and restores the normal heartbeat deadline.
func (e *Engine) ClearTravelSnooze(ctx context.Context, actorID string) (*PulseState, error) {
	var updated *PulseState
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if ps.Status != StatusActive {
			return ErrPolicyLocked
		}
		if ps.SnoozeUntilUTC == "" && ps.SnoozeReason == "" {
			updated = ps
			return nil
		}
		now := e.clock.Now().UTC()
		res, err := tx.ExecContext(ctx, `
			UPDATE pulse_state SET snooze_until_utc = '', snooze_reason = '' WHERE id = 1 AND state_epoch = ? AND status = 'ACTIVE'
		`, ps.StateEpoch)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff != 1 {
			return ErrConcurrentStateConflict
		}
		if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, "TRAVEL_SNOOZE_CLEARED", "OWNER", actorID, map[string]any{}, now); err != nil {
			return err
		}
		updated, err = loadPulseStateTx(ctx, tx)
		return err
	})
	return updated, err
}

// TruncateUTF8Bytes safely truncates s to at most maxBytes without splitting multi-byte UTF-8 runes.
func TruncateUTF8Bytes(s string, maxBytes int) string {
	return truncateUTF8Bytes(s, maxBytes)
}

// truncateUTF8Bytes safely truncates s to at most maxBytes without splitting multi-byte UTF-8 runes.
func truncateUTF8Bytes(s string, maxBytes int) string {
	s = strings.ToValidUTF8(s, "")
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for i := 0; i < len(s); {
		_, size := utf8.DecodeRuneInString(s[i:])
		if i+size > maxBytes {
			break
		}
		i += size
		n = i
	}
	return s[:n]
}

// ResolveAnomalyByOwner explicitly clears PAUSED_ANOMALY after the authenticated Owner confirms investigation.
func (e *Engine) ResolveAnomalyByOwner(ctx context.Context, actorID, resolutionNote string) (*PulseState, error) {
	resolutionNote = truncateUTF8Bytes(resolutionNote, MaxTextNoteBytes)
	var updated *PulseState
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if ps.Status != StatusPausedAnomaly {
			return ErrNotInExpectedState
		}
		now := e.clock.Now().UTC()
		if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, "ANOMALY_RESOLVED_BY_OWNER", "OWNER", actorID, map[string]any{
			"anomaly_reason": ps.AnomalyReason,
			"note":           resolutionNote,
		}, now); err != nil {
			return err
		}
		var txErr error
		updated, txErr = e.ownerActiveCheckinTx(ctx, tx, "anomaly_resolve", actorID, true)
		return txErr
	})
	return updated, err
}

// IssuePassiveToken creates a revocable, expiring low-privilege passive heartbeat token (e.g. Apple Watch Shortcut).
func (e *Engine) IssuePassiveToken(ctx context.Context, label string, ttl time.Duration, actorID string) (tokenID, rawToken string, err error) {
	if label == "" || ttl <= 0 || ttl > 365*24*time.Hour {
		return "", "", ErrInvalidPolicyValue
	}
	rawBytes, err := agcrypto.RandomBytes(32)
	if err != nil {
		return "", "", err
	}
	rawToken = "agpt_" + agcrypto.EncodeBase64URL(rawBytes)
	tokenID = uuid.NewString()
	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	expStr := now.Add(ttl).Format(store.TimeFormatUTC)
	err = e.store.WithTx(ctx, func(tx *sql.Tx) error {
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO passive_tokens (id, label, token_hash, expires_utc, created_utc)
			VALUES (?, ?, ?, ?, ?)
		`, tokenID, label, HashToken("passive", rawToken), expStr, nowStr); err != nil {
			return err
		}
		_, err = store.AppendAuditTx(ctx, tx, ps.StateEpoch, "PASSIVE_TOKEN_ISSUED", "OWNER", actorID, map[string]any{
			"token_id": tokenID,
			"label":    label,
		}, now)
		return err
	})
	return tokenID, rawToken, err
}

// PassiveCheckin validates a bearer passive token against passive_tokens (expiry + revocation), enforces
// monotonic clock guards and max_passive_streak_sec, deduplicates limit alerts, and sends 14-day early warnings.
func (e *Engine) PassiveCheckin(ctx context.Context, rawToken, clientIPMasked string) (*PulseState, error) {
	if rawToken == "" {
		return nil, ErrInvalidToken
	}
	var updated *PulseState
	var limitErr error
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		var tokID, label, expStr, revokedStr, lastUsedStr string
		err := tx.QueryRowContext(ctx, `
			SELECT id, label, expires_utc, revoked_utc, last_used_utc FROM passive_tokens WHERE token_hash = ?
		`, HashToken("passive", rawToken)).Scan(&tokID, &label, &expStr, &revokedStr, &lastUsedStr)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidToken
		}
		if err != nil {
			return err
		}
		now := e.clock.Now().UTC()
		nowStr := now.Format(store.TimeFormatUTC)
		exp, expErr := time.Parse(store.TimeFormatUTC, expStr)
		if revokedStr != "" || expErr != nil || now.After(exp) {
			return ErrInvalidToken
		}

		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if ps.Status != StatusActive {
			return ErrPassiveOnlyInActive
		}

		// Monotonic clock guard: passive check-in must NEVER write last_observed_utc backwards!
		lastObs, obsErr := time.Parse(store.TimeFormatUTC, ps.LastObservedUTC)
		if obsErr != nil {
			if err := e.enterAnomalyTx(ctx, tx, ps, "INVALID_OBSERVED_CLOCK", now); err != nil {
				return err
			}
			updated, err = loadPulseStateTx(ctx, tx)
			return err
		}
		if now.Add(clockBackwardTolerance).Before(lastObs) {
			if err := e.enterAnomalyTx(ctx, tx, ps, "CLOCK_BACKWARD_PASSIVE", now); err != nil {
				return err
			}
			updated, err = loadPulseStateTx(ctx, tx)
			return err
		}

		lastActive, err := time.Parse(store.TimeFormatUTC, ps.LastActiveCheckinUTC)
		if err != nil {
			if err := e.enterAnomalyTx(ctx, tx, ps, "INVALID_LAST_ACTIVE_TIME", now); err != nil {
				return err
			}
			updated, err = loadPulseStateTx(ctx, tx)
			return err
		}
		snoozeActive := false
		if ps.SnoozeUntilUTC != "" {
			if snoozeUntil, sErr := time.Parse(store.TimeFormatUTC, ps.SnoozeUntilUTC); sErr == nil && now.Before(snoozeUntil) {
				snoozeActive = true
			}
		}

		streak := now.Sub(lastActive)
		maxStreak := SafeDuration(ps.MaxPassiveStreakSec)

		if !snoozeActive && streak >= maxStreak {
			ownerEmail, ownerName, oErr := loadOwnerEmailTx(ctx, tx)
			if oErr == nil && ownerEmail != "" {
				// Deduplicate by TargetID bound to last_active_checkin_utc so repeated adapter calls NEVER spam email!
				if _, _, err := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
					StateEpoch:      ps.StateEpoch,
					TargetID:        "owner-passive-limit-" + ps.LastActiveCheckinUTC,
					NotificationSeq: 1,
					Kind:            "OWNER_PASSIVE_LIMIT",
					TargetEmail:     ownerEmail,
					Subject:         fmt.Sprintf("[Afterglow] %s 请完成一次主动人工签到", ownerName),
					BodyText:        "你的被动保活已达到最大连续天数上限，为防止旧设备或他人佩戴设备永久续签，请登录控制台完成一次主动人工签到。",
					Now:             now,
				}); err != nil {
					return err
				}
			}
			if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, "PASSIVE_STREAK_LIMIT_REJECTED", "ADAPTER", tokID, map[string]any{
				"source": label,
			}, now); err != nil {
				return err
			}
			limitErr = ErrActiveCheckinRequired
			return nil
		}

		// 14-day early heads-up before hitting max passive streak (deduplicated once per active cycle)
		earlyLead := SafeDuration(passiveEarlyWarnLeadSec)
		if !snoozeActive && maxStreak > earlyLead && streak >= maxStreak-earlyLead {
			if ownerEmail, ownerName, oErr := loadOwnerEmailTx(ctx, tx); oErr == nil && ownerEmail != "" {
				_, _, _ = enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
					StateEpoch:      ps.StateEpoch,
					TargetID:        "owner-passive-early-" + ps.LastActiveCheckinUTC,
					NotificationSeq: 1,
					Kind:            "OWNER_PASSIVE_LIMIT",
					TargetEmail:     ownerEmail,
					Subject:         fmt.Sprintf("[Afterglow 提醒] %s 请在 14 天内完成一次主动签到", ownerName),
					BodyText:        "你的被动保活即将达到最大连续天数上限，请在方便时登录控制台点一次主动签到。",
					Now:             now,
				})
			}
		}

		// Server-side daily deduplication per token: prevents high-frequency triggers (e.g. iOS "open WeChat")
		// from bloating the O(N) audit hash chain while still returning an idempotent success receipt.
		if lastUsedStr != "" {
			if lastUsed, luErr := time.Parse(store.TimeFormatUTC, lastUsedStr); luErr == nil {
				if !now.Before(lastUsed) && now.Sub(lastUsed) < 12*time.Hour && lastUsed.In(time.Local).Format("2006-01-02") == now.In(time.Local).Format("2006-01-02") {
					updated = ps
					return nil
				}
			}
		}

		// Only advance last_observed_utc monotonically
		nextObsStr := ps.LastObservedUTC
		if now.After(lastObs) {
			nextObsStr = nowStr
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE passive_tokens SET last_used_utc = ?, last_ip_masked = ? WHERE id = ?
		`, nowStr, clientIPMasked, tokID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE pulse_state SET last_alive_utc = ?, last_observed_utc = ?, last_alive_source = ?
			WHERE id = 1 AND state_epoch = ? AND status = 'ACTIVE'
		`, nowStr, nextObsStr, "passive:"+label, ps.StateEpoch); err != nil {
			return err
		}
		if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, "PASSIVE_CHECKIN", "ADAPTER", tokID, map[string]any{
			"source": label,
		}, now); err != nil {
			return err
		}
		updated, err = loadPulseStateTx(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	if limitErr != nil {
		return nil, limitErr
	}
	return updated, nil
}

// Tick evaluates the life-pulse state machine once with strict single-step progression,
// monotonic clock guard, mid-stage downtime timer & token reset, and delivery-gated countdowns.
func (e *Engine) Tick(ctx context.Context) (*PulseState, error) {
	var updated *PulseState
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		switch ps.Status {
		case StatusUninitialized, StatusReviewRequired, StatusReleasing, StatusReleaseSubmitted, StatusPausedAnomaly:
			updated = ps
			return nil
		}

		now := e.clock.Now().UTC()
		nowStr := now.Format(store.TimeFormatUTC)

		lastObs, err := time.Parse(store.TimeFormatUTC, ps.LastObservedUTC)
		if err != nil {
			if err := e.enterAnomalyTx(ctx, tx, ps, "INVALID_OBSERVED_CLOCK", now); err != nil {
				return err
			}
			updated, err = loadPulseStateTx(ctx, tx)
			return err
		}

		// 1. Validate current stage timestamp integrity BEFORE downtime reset can overwrite corruption!
		if ps.StageEnteredUTC != "" {
			if _, parseErr := time.Parse(store.TimeFormatUTC, ps.StageEnteredUTC); parseErr != nil {
				if err := e.enterAnomalyTx(ctx, tx, ps, "INVALID_STAGE_ENTERED_TIME", now); err != nil {
					return err
				}
				updated, err = loadPulseStateTx(ctx, tx)
				return err
			}
		}
		if ps.StageNotifiedUTC != "" {
			if _, parseErr := time.Parse(store.TimeFormatUTC, ps.StageNotifiedUTC); parseErr != nil {
				if err := e.enterAnomalyTx(ctx, tx, ps, "INVALID_STAGE_NOTIFIED_TIME", now); err != nil {
					return err
				}
				updated, err = loadPulseStateTx(ctx, tx)
				return err
			}
		}

		// 2. Backward clock detection
		if now.Add(clockBackwardTolerance).Before(lastObs) {
			if err := e.enterAnomalyTx(ctx, tx, ps, "CLOCK_BACKWARD", now); err != nil {
				return err
			}
			updated, err = loadPulseStateTx(ctx, tx)
			return err
		}

		// 2b. Forward Clock Jump Guard (checked independently of maxTickGap so a large tick gap can never mask clock jump detection)
		gap := now.Sub(lastObs)
		maxTickGap := SafeDuration(ps.MaxTickGapSec)
		maxClockJump := SafeDuration(ps.MaxClockJumpSec)
		if ps.Status == StatusActive && gap > maxClockJump {
			if err := e.enterAnomalyTx(ctx, tx, ps, "CLOCK_JUMP_FORWARD", now); err != nil {
				return err
			}
			updated, err = loadPulseStateTx(ctx, tx)
			return err
		}

		// 2c. Tick Gap / Downtime Guard
		if gap > maxTickGap {
			// NEVER advance stage on first tick after downtime!
			if ps.Status == StatusWarning || ps.Status == StatusGrace || ps.Status == StatusVerification || ps.Status == StatusObjectionWindow {
				nextSeq := ps.NotificationSeq + 1
				nextStageEntered := nowStr
				stageNotified := ps.StageNotifiedUTC
				auditEvent := "DOWNTIME_STAGE_RESET"

				if ps.RuntimeProfile == RuntimeProfileDesktopSleepTolerant {
					// Desktop sleep-tolerant profile: PAUSE buffer timer across sleep by shifting stage timestamps
					// forward by the offline gap (offline sleep never consumes countdown, and nightly sleep never
					// deadlocks progress back to zero).
					auditEvent = "DOWNTIME_STAGE_PAUSED_SHIFT"
					if prevEnt, pErr := time.Parse(store.TimeFormatUTC, ps.StageEnteredUTC); pErr == nil {
						shifted := prevEnt.Add(gap)
						if shifted.After(now) {
							shifted = now
						}
						nextStageEntered = shifted.Format(store.TimeFormatUTC)
					}
					if ps.StageNotifiedUTC != "" {
						if prevNot, pErr := time.Parse(store.TimeFormatUTC, ps.StageNotifiedUTC); pErr == nil {
							shiftedNot := prevNot.Add(gap)
							if shiftedNot.After(now) {
								shiftedNot = now
							}
							stageNotified = shiftedNot.Format(store.TimeFormatUTC)
						} else {
							stageNotified = ""
						}
					}
				} else if ps.Status == StatusWarning || ps.Status == StatusGrace {
					stageNotified = ""
				}

				if _, err := tx.ExecContext(ctx, `
					UPDATE pulse_state
					SET stage_entered_utc = ?, stage_notified_utc = ?, last_observed_utc = ?, notification_seq = ?
					WHERE id = 1 AND state_epoch = ? AND status = ?
				`, nextStageEntered, stageNotified, monotonicObservedUTC(ps.LastObservedUTC, now), nextSeq, ps.StateEpoch, string(ps.Status)); err != nil {
					return err
				}
				if err := e.enqueueStageReminderAfterDowntimeTx(ctx, tx, ps, nextSeq, now); err != nil {
					return err
				}
				// Reissue fresh tokens so witnesses aren't locked out by expired tokens across sleep/downtime.
				if ps.Status == StatusVerification {
					if err := e.issueVerificationTokensAndNotifyTx(ctx, tx, ps.StateEpoch, ps.VerificationRound, nextSeq, SafeDuration(ps.VerificationTimeoutSec), now); err != nil {
						return err
					}
				}
				if ps.Status == StatusObjectionWindow {
					if err := e.issueObjectionVetoTokensAndNotifyTx(ctx, tx, ps.StateEpoch, ps.VerificationRound, nextSeq, SafeDuration(ps.ObjectionDurationSec), now); err != nil {
						return err
					}
				}
				if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, auditEvent, "SYSTEM", "scheduler", map[string]any{
					"status":          string(ps.Status),
					"runtime_profile": ps.RuntimeProfile,
					"gap_seconds":     int64(gap.Seconds()),
				}, now); err != nil {
					return err
				}
			} else {
				if _, err := tx.ExecContext(ctx, `UPDATE pulse_state SET last_observed_utc = ? WHERE id = 1`, monotonicObservedUTC(ps.LastObservedUTC, now)); err != nil {
					return err
				}
				if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, "TICK_GAP_ABSORBED", "SYSTEM", "scheduler", map[string]any{
					"status":      string(ps.Status),
					"gap_seconds": int64(gap.Seconds()),
				}, now); err != nil {
					return err
				}
			}
			updated, err = loadPulseStateTx(ctx, tx)
			return err
		}

		// Record monotonic wall-clock high-water mark (never move last_observed_utc backwards on sub-threshold skew)
		nextObsStr := nowStr
		if now.Before(lastObs) {
			nextObsStr = lastObs.Format(store.TimeFormatUTC)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE pulse_state SET last_observed_utc = ? WHERE id = 1`, nextObsStr); err != nil {
			return err
		}

		// 3. Single-step stage progression (explicitly catches invalid timestamps -> PAUSED_ANOMALY)
		switch ps.Status {
		case StatusActive:
			lastAlive, err := time.Parse(store.TimeFormatUTC, ps.LastAliveUTC)
			if err != nil {
				if err := e.enterAnomalyTx(ctx, tx, ps, "INVALID_LAST_ALIVE_TIME", now); err != nil {
					return err
				}
			} else {
				snoozed := false
				if ps.SnoozeUntilUTC != "" {
					snoozeUntil, sErr := time.Parse(store.TimeFormatUTC, ps.SnoozeUntilUTC)
					if sErr != nil {
						if err := e.enterAnomalyTx(ctx, tx, ps, "INVALID_SNOOZE_UNTIL_TIME", now); err != nil {
							return err
						}
						updated, err = loadPulseStateTx(ctx, tx)
						return err
					}
					if now.Before(snoozeUntil) {
						snoozed = true
					}
				}
				if !snoozed && now.Sub(lastAlive) >= SafeDuration(ps.HeartbeatIntervalSec) {
					if err := e.transitionToWarningTx(ctx, tx, ps, now); err != nil {
						return err
					}
				}
			}

		case StatusWarning:
			entered, err := time.Parse(store.TimeFormatUTC, ps.StageEnteredUTC)
			if err != nil {
				if err := e.enterAnomalyTx(ctx, tx, ps, "INVALID_STAGE_ENTERED_TIME", now); err != nil {
					return err
				}
			} else if ps.StageNotifiedUTC == "" {
				if now.Sub(entered) >= SafeDuration(ps.ProviderOutagePauseSec) {
					if err := e.enterAnomalyTx(ctx, tx, ps, "PROVIDER_OUTAGE_WARNING", now); err != nil {
						return err
					}
				}
			} else {
				notified, err := time.Parse(store.TimeFormatUTC, ps.StageNotifiedUTC)
				if err != nil {
					if err := e.enterAnomalyTx(ctx, tx, ps, "INVALID_STAGE_NOTIFIED_TIME", now); err != nil {
						return err
					}
				} else if now.Sub(notified) >= SafeDuration(ps.WarningDurationSec) {
					if err := e.transitionToGraceTx(ctx, tx, ps, now); err != nil {
						return err
					}
				}
			}

		case StatusGrace:
			entered, err := time.Parse(store.TimeFormatUTC, ps.StageEnteredUTC)
			if err != nil {
				if err := e.enterAnomalyTx(ctx, tx, ps, "INVALID_STAGE_ENTERED_TIME", now); err != nil {
					return err
				}
			} else if ps.StageNotifiedUTC == "" {
				if now.Sub(entered) >= SafeDuration(ps.ProviderOutagePauseSec) {
					if err := e.enterAnomalyTx(ctx, tx, ps, "PROVIDER_OUTAGE_GRACE", now); err != nil {
						return err
					}
				}
			} else {
				notified, err := time.Parse(store.TimeFormatUTC, ps.StageNotifiedUTC)
				if err != nil {
					if err := e.enterAnomalyTx(ctx, tx, ps, "INVALID_STAGE_NOTIFIED_TIME", now); err != nil {
						return err
					}
				} else if now.Sub(notified) >= SafeDuration(ps.GraceDurationSec) {
					if ps.RequiredWitnessQuorum > 0 {
						if err := e.transitionToVerificationTx(ctx, tx, ps, now); err != nil {
							return err
						}
					} else if ps.AllowNoWitnessRelease {
						if err := e.transitionToObjectionWindowTx(ctx, tx, ps, now, "no_witness_explicit_policy"); err != nil {
							return err
						}
					} else {
						if err := e.enterAnomalyTx(ctx, tx, ps, "NO_WITNESS_POLICY_UNCONFIRMED", now); err != nil {
							return err
						}
					}
				}
			}

		case StatusVerification:
			entered, err := time.Parse(store.TimeFormatUTC, ps.StageEnteredUTC)
			if err != nil {
				if err := e.enterAnomalyTx(ctx, tx, ps, "INVALID_STAGE_ENTERED_TIME", now); err != nil {
					return err
				}
			} else if now.Sub(entered) >= SafeDuration(ps.VerificationTimeoutSec) {
				if err := e.enterAnomalyTx(ctx, tx, ps, "VERIFICATION_TIMEOUT", now); err != nil {
					return err
				}
			}

		case StatusObjectionWindow:
			entered, err := time.Parse(store.TimeFormatUTC, ps.StageEnteredUTC)
			if err != nil {
				if err := e.enterAnomalyTx(ctx, tx, ps, "INVALID_STAGE_ENTERED_TIME", now); err != nil {
					return err
				}
			} else if now.Sub(entered) >= SafeDuration(ps.ObjectionDurationSec) {
				if err := e.transitionToReleasingTx(ctx, tx, ps, now); err != nil {
					return err
				}
			}
		}

		updated, err = loadPulseStateTx(ctx, tx)
		return err
	})
	return updated, err
}

func (e *Engine) enterAnomalyTx(ctx context.Context, tx *sql.Tx, ps *PulseState, reason string, now time.Time) error {
	if !IsTransitionAllowed(ps.Status, StatusPausedAnomaly) {
		return fmt.Errorf("%w: %s -> PAUSED_ANOMALY", ErrInvalidTransition, ps.Status)
	}
	nowStr := now.Format(store.TimeFormatUTC)
	obsStr := monotonicObservedUTC(ps.LastObservedUTC, now)
	nextEpoch := ps.StateEpoch + 1
	nextSeq := ps.NotificationSeq + 1
	res, err := tx.ExecContext(ctx, `
		UPDATE pulse_state
		SET status = 'PAUSED_ANOMALY', state_epoch = ?, stage_entered_utc = ?, last_observed_utc = ?,
		    anomaly_reason = ?, notification_seq = ?
		WHERE id = 1 AND state_epoch = ? AND status = ?
	`, nextEpoch, nowStr, obsStr, reason, nextSeq, ps.StateEpoch, string(ps.Status))
	if err != nil {
		return err
	}
	if aff, _ := res.RowsAffected(); aff != 1 {
		return ErrConcurrentStateConflict
	}
	ownerEmail, ownerName, oErr := loadOwnerEmailTx(ctx, tx)
	if oErr == nil && ownerEmail != "" {
		if _, _, err := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
			StateEpoch:      nextEpoch,
			TargetID:        "owner",
			NotificationSeq: nextSeq,
			Kind:            "OWNER_ANOMALY",
			TargetEmail:     ownerEmail,
			Subject:         fmt.Sprintf("[Afterglow 安全暂停告警] %s 检测到异常：%s", ownerName, reason),
			BodyText:        fmt.Sprintf("Afterglow 检测到异常 (%s)，已自动暂停状态机推进，绝不会自动释放遗愿。请登录控制台核查后显式解除。", reason),
			Now:             now,
		}); err != nil {
			return err
		}
	}
	if err := e.enqueueStageNotificationsTx(
		ctx, tx, nextEpoch, nextSeq, NotifyStageUrgent,
		fmt.Sprintf("[Afterglow 安全暂停] 检测到异常：%s", reason),
		"状态机已自动暂停推进，绝不会误发遗愿。请登录 Afterglow 控制台核查并手动恢复。",
		"URGENT", now,
	); err != nil {
		return err
	}
	_, err = store.AppendAuditTx(ctx, tx, nextEpoch, "ENTERED_PAUSED_ANOMALY", "SYSTEM", "scheduler", map[string]any{
		"previous_status": string(ps.Status),
		"reason":          reason,
	}, now)
	return err
}

func (e *Engine) transitionToWarningTx(ctx context.Context, tx *sql.Tx, ps *PulseState, now time.Time) error {
	if !IsTransitionAllowed(ps.Status, StatusWarning) {
		return ErrInvalidTransition
	}
	nowStr := now.Format(store.TimeFormatUTC)
	obsStr := monotonicObservedUTC(ps.LastObservedUTC, now)
	nextEpoch := ps.StateEpoch + 1
	nextSeq := ps.NotificationSeq + 1
	res, err := tx.ExecContext(ctx, `
		UPDATE pulse_state
		SET status = 'WARNING', state_epoch = ?, stage_entered_utc = ?, stage_notified_utc = '',
		    last_observed_utc = ?, notification_seq = ?
		WHERE id = 1 AND state_epoch = ? AND status = ?
	`, nextEpoch, nowStr, obsStr, nextSeq, ps.StateEpoch, string(ps.Status))
	if err != nil {
		return err
	}
	if aff, _ := res.RowsAffected(); aff != 1 {
		return ErrConcurrentStateConflict
	}
	tokTTL := SafeDuration(ps.WarningDurationSec) + SafeDuration(ps.GraceDurationSec) + tokenGraceSlack
	tokID, err := e.issueQuickCheckinTokenTx(ctx, tx, nextEpoch, now.Add(tokTTL), now)
	if err != nil {
		return err
	}
	ownerEmail, ownerName, oErr := loadOwnerEmailTx(ctx, tx)
	if oErr == nil && ownerEmail != "" {
		if _, _, err := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
			StateEpoch:      nextEpoch,
			TargetID:        "owner",
			TokenRefTable:   "quick_checkin_tokens",
			TokenRefID:      tokID,
			NotificationSeq: nextSeq,
			Kind:            "OWNER_WARNING",
			TargetEmail:     ownerEmail,
			Subject:         fmt.Sprintf("[Afterglow 心跳预警] %s 请确认安全签到", ownerName),
			BodyText:        fmt.Sprintf("你已超过心跳周期未签到。请打开控制台确认安全，或访问快签页点击确认（GET 不生效）：%s", e.actionURL("/quick-checkin#token="+ActionTokenPlaceholder)),
			Now:             now,
		}); err != nil {
			return err
		}
	}
	if err := e.enqueueStageNotificationsTx(
		ctx, tx, nextEpoch, nextSeq, NotifyStageWarning,
		fmt.Sprintf("[Afterglow 预警] %s 请确认平安签到", ownerName),
		"你的心跳周期已到期。请打开 Afterglow 控制台或使用面容/指纹通行密钥一键签到，以免进入冷静期。",
		"NORMAL", now,
	); err != nil {
		return err
	}
	_, err = store.AppendAuditTx(ctx, tx, nextEpoch, "STAGE_WARNING", "SYSTEM", "scheduler", map[string]any{
		"notification_seq": nextSeq,
	}, now)
	return err
}

func (e *Engine) transitionToGraceTx(ctx context.Context, tx *sql.Tx, ps *PulseState, now time.Time) error {
	if !IsTransitionAllowed(ps.Status, StatusGrace) {
		return ErrInvalidTransition
	}
	nowStr := now.Format(store.TimeFormatUTC)
	obsStr := monotonicObservedUTC(ps.LastObservedUTC, now)
	nextEpoch := ps.StateEpoch + 1
	nextSeq := ps.NotificationSeq + 1
	res, err := tx.ExecContext(ctx, `
		UPDATE pulse_state
		SET status = 'GRACE', state_epoch = ?, stage_entered_utc = ?, stage_notified_utc = '',
		    last_observed_utc = ?, notification_seq = ?
		WHERE id = 1 AND state_epoch = ? AND status = ?
	`, nextEpoch, nowStr, obsStr, nextSeq, ps.StateEpoch, string(ps.Status))
	if err != nil {
		return err
	}
	if aff, _ := res.RowsAffected(); aff != 1 {
		return ErrConcurrentStateConflict
	}
	tokID, err := e.issueQuickCheckinTokenTx(ctx, tx, nextEpoch, now.Add(SafeDuration(ps.GraceDurationSec)+tokenGraceSlack), now)
	if err != nil {
		return err
	}
	ownerEmail, ownerName, oErr := loadOwnerEmailTx(ctx, tx)
	if oErr == nil && ownerEmail != "" {
		if _, _, err := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
			StateEpoch:      nextEpoch,
			TargetID:        "owner",
			TokenRefTable:   "quick_checkin_tokens",
			TokenRefID:      tokID,
			NotificationSeq: nextSeq,
			Kind:            "OWNER_GRACE",
			TargetEmail:     ownerEmail,
			Subject:         fmt.Sprintf("[AfterGlow 冷静期提醒] %s 请尽快报平安", ownerName),
			BodyText:        fmt.Sprintf("系统已进入冷静期。如你本人安全，请立即点击快签确认或使用紧急撤回码撤回：%s", e.actionURL("/quick-checkin#token="+ActionTokenPlaceholder)),
			Now:             now,
		}); err != nil {
			return err
		}
	}
	if err := e.enqueueStageNotificationsTx(
		ctx, tx, nextEpoch, nextSeq, NotifyStageGrace,
		fmt.Sprintf("[Afterglow 冷静期强提醒] %s 请立即确认安全", ownerName),
		"系统已进入冷静期，如继续未响应将进入最终释放前窗口。请立即打开 Afterglow 签到或使用紧急撤回码撤回。",
		"URGENT", now,
	); err != nil {
		return err
	}
	_, err = store.AppendAuditTx(ctx, tx, nextEpoch, "STAGE_GRACE", "SYSTEM", "scheduler", map[string]any{
		"notification_seq": nextSeq,
	}, now)
	return err
}

func (e *Engine) transitionToVerificationTx(ctx context.Context, tx *sql.Tx, ps *PulseState, now time.Time) error {
	if !IsTransitionAllowed(ps.Status, StatusVerification) {
		return ErrInvalidTransition
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, display_name, email FROM witnesses WHERE status = 'ACTIVE' ORDER BY created_utc ASC`)
	if err != nil {
		return err
	}
	type wit struct{ id, name, email string }
	var activeWits []wit
	for rows.Next() {
		var w wit
		if err := rows.Scan(&w.id, &w.name, &w.email); err != nil {
			rows.Close()
			return err
		}
		activeWits = append(activeWits, w)
	}
	rows.Close()

	if int64(len(activeWits)) < ps.RequiredWitnessQuorum {
		return e.enterAnomalyTx(ctx, tx, ps, "INSUFFICIENT_ACTIVE_WITNESSES", now)
	}

	nowStr := now.Format(store.TimeFormatUTC)
	obsStr := monotonicObservedUTC(ps.LastObservedUTC, now)
	nextEpoch := ps.StateEpoch + 1
	nextSeq := ps.NotificationSeq + 1
	res, err := tx.ExecContext(ctx, `
		UPDATE pulse_state
		SET status = 'VERIFICATION', state_epoch = ?, stage_entered_utc = ?, stage_notified_utc = '',
		    last_observed_utc = ?, notification_seq = ?
		WHERE id = 1 AND state_epoch = ? AND status = ?
	`, nextEpoch, nowStr, obsStr, nextSeq, ps.StateEpoch, string(ps.Status))
	if err != nil {
		return err
	}
	if aff, _ := res.RowsAffected(); aff != 1 {
		return ErrConcurrentStateConflict
	}
	_, ownerName, _ := loadOwnerEmailTx(ctx, tx)
	tokExp := now.Add(SafeDuration(ps.VerificationTimeoutSec) + tokenGraceSlack)
	for _, w := range activeWits {
		tokID, err := e.issueVerificationTokenTx(ctx, tx, nextEpoch, ps.VerificationRound, w.id, "VERIFY_STAGE", tokExp, now)
		if err != nil {
			return err
		}
		if _, _, err := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
			StateEpoch:      nextEpoch,
			TargetID:        w.id,
			TokenRefTable:   "verification_tokens",
			TokenRefID:      tokID,
			NotificationSeq: nextSeq,
			Kind:            "WITNESS_REQUEST",
			TargetEmail:     w.email,
			Subject:         fmt.Sprintf("[Afterglow 见证人线下核实请求] 请核实 %s 的近况", ownerName),
			BodyText:        fmt.Sprintf("你好 %s：%s 已连续失联超过预警与冷静期。请先通过电话或线下方式核实其状况，再打开核实页并凭生前约定核实码提交“确认”或“否决”：%s", w.name, ownerName, e.actionURL("/verify#token="+ActionTokenPlaceholder)),
			Now:             now,
		}); err != nil {
			return err
		}
	}
	_, err = store.AppendAuditTx(ctx, tx, nextEpoch, "STAGE_VERIFICATION", "SYSTEM", "scheduler", map[string]any{
		"active_witness_count": len(activeWits),
		"required_quorum":      ps.RequiredWitnessQuorum,
	}, now)
	return err
}

func (e *Engine) issueVerificationTokensAndNotifyTx(ctx context.Context, tx *sql.Tx, epoch, round, notifSeq int64, timeoutDur time.Duration, now time.Time) error {
	nowStr := now.UTC().Format(store.TimeFormatUTC)
	if _, err := tx.ExecContext(ctx, `
		UPDATE verification_tokens
		SET consumed_utc = ?, raw_token_ephemeral = ''
		WHERE verification_round = ? AND action_scope = 'VERIFY_STAGE' AND consumed_utc = ''
	`, nowStr, round); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, display_name, email FROM witnesses WHERE status = 'ACTIVE' ORDER BY created_utc ASC`)
	if err != nil {
		return err
	}
	type wit struct{ id, name, email string }
	var activeWits []wit
	for rows.Next() {
		var w wit
		if err := rows.Scan(&w.id, &w.name, &w.email); err != nil {
			rows.Close()
			return err
		}
		activeWits = append(activeWits, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	_, ownerName, _ := loadOwnerEmailTx(ctx, tx)
	tokExp := now.Add(timeoutDur + tokenGraceSlack)
	for _, w := range activeWits {
		tokID, err := e.issueVerificationTokenTx(ctx, tx, epoch, round, w.id, "VERIFY_STAGE", tokExp, now)
		if err != nil {
			return err
		}
		if _, _, err := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
			StateEpoch:      epoch,
			TargetID:        w.id,
			TokenRefTable:   "verification_tokens",
			TokenRefID:      tokID,
			NotificationSeq: notifSeq,
			Kind:            "WITNESS_REQUEST",
			TargetEmail:     w.email,
			Subject:         fmt.Sprintf("[Afterglow 见证人核实提醒（已延期）] 请核实 %s 的近况", ownerName),
			BodyText:        fmt.Sprintf("你好 %s：服务器在停机恢复后已重新计算核实倒计时并签发新的一次性核实链接。请先线下核实 %s 的近况后提交确认或否决：%s", w.name, ownerName, e.actionURL("/verify#token="+ActionTokenPlaceholder)),
			Now:             now,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) transitionToObjectionWindowTx(ctx context.Context, tx *sql.Tx, ps *PulseState, now time.Time, reason string) error {
	if !IsTransitionAllowed(ps.Status, StatusObjectionWindow) {
		return ErrInvalidTransition
	}
	nowStr := now.Format(store.TimeFormatUTC)
	obsStr := monotonicObservedUTC(ps.LastObservedUTC, now)
	nextEpoch := ps.StateEpoch + 1
	nextSeq := ps.NotificationSeq + 1
	res, err := tx.ExecContext(ctx, `
		UPDATE pulse_state
		SET status = 'OBJECTION_WINDOW', state_epoch = ?, stage_entered_utc = ?, stage_notified_utc = '',
		    last_observed_utc = ?, notification_seq = ?
		WHERE id = 1 AND state_epoch = ? AND status = ?
	`, nextEpoch, nowStr, obsStr, nextSeq, ps.StateEpoch, string(ps.Status))
	if err != nil {
		return err
	}
	if aff, _ := res.RowsAffected(); aff != 1 {
		return ErrConcurrentStateConflict
	}

	objDur := SafeDuration(ps.ObjectionDurationSec)
	ownerEmail, ownerName, oErr := loadOwnerEmailTx(ctx, tx)
	if oErr == nil && ownerEmail != "" {
		tokID, err := e.issueQuickCheckinTokenTx(ctx, tx, nextEpoch, now.Add(objDur+tokenGraceSlack), now)
		if err != nil {
			return err
		}
		if _, _, err := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
			StateEpoch:      nextEpoch,
			TargetID:        "owner",
			TokenRefTable:   "quick_checkin_tokens",
			TokenRefID:      tokID,
			NotificationSeq: nextSeq,
			Kind:            "OWNER_GRACE",
			TargetEmail:     ownerEmail,
			Subject:         fmt.Sprintf("[Afterglow 最终异议窗口] %s 将在窗口期满后释放加密遗愿", ownerName),
			BodyText:        fmt.Sprintf("核实已达成，现进入最终异议窗口。如你本人安全，请立即撤回：%s", e.actionURL("/quick-checkin#token="+ActionTokenPlaceholder)),
			Now:             now,
		}); err != nil {
			return err
		}
	}

	if err := e.issueObjectionVetoTokensAndNotifyTx(ctx, tx, nextEpoch, ps.VerificationRound, nextSeq, objDur, now); err != nil {
		return err
	}
	if err := e.enqueueStageNotificationsTx(
		ctx, tx, nextEpoch, nextSeq, NotifyStageUrgent,
		fmt.Sprintf("[Afterglow 最终异议窗口] %s 即将自动释放遗愿与公开信", ownerName),
		"系统已进入最终异议窗口，倒计时结束后将自动交付加密遗愿并公开发布公开遗言。如你本人安全，请立即撤回！",
		"URGENT", now,
	); err != nil {
		return err
	}

	_, err = store.AppendAuditTx(ctx, tx, nextEpoch, "STAGE_OBJECTION_WINDOW", "SYSTEM", "scheduler", map[string]any{
		"reason": reason,
	}, now)
	return err
}

// issueObjectionVetoTokensAndNotifyTx invalidates any prior unconsumed OBJECTION_VETO tokens and issues fresh ones
// with expiry = now + objectionDuration + 1h slack (used both on entry and after downtime timer resets!).
func (e *Engine) issueObjectionVetoTokensAndNotifyTx(ctx context.Context, tx *sql.Tx, epoch, round, seq int64, objDur time.Duration, now time.Time) error {
	nowStr := now.Format(store.TimeFormatUTC)
	if _, err := tx.ExecContext(ctx, `
		UPDATE verification_tokens
		SET consumed_utc = ?, raw_token_ephemeral = ''
		WHERE action_scope = 'OBJECTION_VETO' AND consumed_utc = ''
	`, nowStr); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, display_name, email FROM witnesses WHERE status = 'ACTIVE' ORDER BY created_utc ASC`)
	if err != nil {
		return err
	}
	type wit struct{ id, name, email string }
	var wits []wit
	for rows.Next() {
		var w wit
		if err := rows.Scan(&w.id, &w.name, &w.email); err != nil {
			rows.Close()
			return err
		}
		wits = append(wits, w)
	}
	rows.Close()
	_, ownerName, _ := loadOwnerEmailTx(ctx, tx)
	for _, w := range wits {
		tokID, err := e.issueVerificationTokenTx(ctx, tx, epoch, round, w.id, "OBJECTION_VETO", now.Add(objDur+tokenGraceSlack), now)
		if err != nil {
			return err
		}
		if _, _, err := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
			StateEpoch:      epoch,
			TargetID:        w.id,
			TokenRefTable:   "verification_tokens",
			TokenRefID:      tokID,
			NotificationSeq: seq,
			Kind:            "WITNESS_OBJECTION_NOTICE",
			TargetEmail:     w.email,
			Subject:         fmt.Sprintf("[Afterglow 异议窗口通知] 如发现 %s 实际安全请立即否决", ownerName),
			BodyText:        fmt.Sprintf("你好 %s：系统当前处于最终异议窗口。如你核实到 %s 仍安全或存在争议，请立即点击提交异议否决：%s", w.name, ownerName, e.actionURL("/verify#token="+ActionTokenPlaceholder)),
			Now:             now,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) transitionToReleasingTx(ctx context.Context, tx *sql.Tx, ps *PulseState, now time.Time) error {
	if !IsTransitionAllowed(ps.Status, StatusReleasing) {
		return ErrInvalidTransition
	}
	// Pre-release audit chain verification (P1-11): refuse release if local audit chain is damaged!
	if _, _, err := store.VerifyAuditChainTx(ctx, tx); err != nil {
		return e.enterAnomalyTx(ctx, tx, ps, "AUDIT_CHAIN_BROKEN_BEFORE_RELEASE", now)
	}

	nowStr := now.Format(store.TimeFormatUTC)
	obsStr := monotonicObservedUTC(ps.LastObservedUTC, now)
	nextEpoch := ps.StateEpoch + 1
	releaseID := uuid.NewString()
	res, err := tx.ExecContext(ctx, `
		UPDATE pulse_state
		SET status = 'RELEASING', state_epoch = ?, stage_entered_utc = ?, stage_notified_utc = '', last_observed_utc = ?
		WHERE id = 1 AND state_epoch = ? AND status = ?
	`, nextEpoch, nowStr, obsStr, ps.StateEpoch, string(ps.Status))
	if err != nil {
		return err
	}
	if aff, _ := res.RowsAffected(); aff != 1 {
		return ErrConcurrentStateConflict
	}

	// Select ONLY lightweight metadata inside the release tick transaction so large encrypted
	// vault attachments (up to 32 MiB each) never cause 20s tick timeouts or OOM livelocks.
	// ProcessOutboxOnce loads and serializes each bundle lazily one-by-one at dispatch time.
	rows, err := tx.QueryContext(ctx, `
		SELECT g.item_id, g.item_version, g.recipient_id, g.bundle_id,
		       r.label, r.email, r.recipient_kind
		FROM vault_item_grants g
		JOIN vault_items i ON i.id = g.item_id AND i.item_version = g.item_version AND i.status = 'ACTIVE'
		JOIN recipients r ON r.id = g.recipient_id AND r.status = 'ACTIVE'
		WHERE g.status = 'ACTIVE'
		ORDER BY g.created_utc ASC
	`)
	if err != nil {
		return err
	}
	type grantRow struct {
		itemID, recipientID, bundleID, rcptLabel, rcptEmail, rcptKind string
		itemVersion                                                   int64
	}
	var grants []grantRow
	for rows.Next() {
		var g grantRow
		if err := rows.Scan(&g.itemID, &g.itemVersion, &g.recipientID, &g.bundleID, &g.rcptLabel, &g.rcptEmail, &g.rcptKind); err != nil {
			rows.Close()
			return err
		}
		grants = append(grants, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	_, ownerName, _ := loadOwnerEmailTx(ctx, tx)
	emailBundlesEnqueued := 0
	for _, g := range grants {
		// Pure AGENT recipients receive signed bundles via agent_directives instead of SMTP email.
		if g.rcptKind == "AGENT" {
			continue
		}
		attName := fmt.Sprintf("afterglow-%s-v%d.agbundle.json", g.bundleID, g.itemVersion)
		body := fmt.Sprintf(
			"你好 %s：\n\n这是来自 %s 的 Afterglow 加密数字遗产交付包。\nRelease ID: %s\nBundle ID: %s\n条目版本: v%d\n\n请使用你在年度彩排时本地保存的可信离线解密器（afterglow-decrypt.html）和纸质应急卡打开本附件，系统会先验证 Owner Ed25519 来源签名再本地解密。\n（提示：若因网络重试收到多封相同 Bundle ID 邮件，任选其一即可。）",
			g.rcptLabel, ownerName, releaseID, g.bundleID, g.itemVersion,
		)
		if _, _, err := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
			StateEpoch:      nextEpoch,
			ReleaseID:       releaseID,
			BundleID:        g.bundleID,
			ItemID:          g.itemID,
			ItemVersion:     g.itemVersion,
			RecipientID:     g.recipientID,
			TargetID:        g.recipientID,
			NotificationSeq: 1,
			Kind:            "RECIPIENT_BUNDLE",
			TargetEmail:     g.rcptEmail,
			Subject:         fmt.Sprintf("[Afterglow 加密交付包] %s 留给你的重要文件（Bundle %s）", ownerName, g.bundleID),
			BodyText:        body,
			AttachmentName:  attName,
			AttachmentJSON:  "",
			Now:             now,
		}); err != nil {
			return err
		}
		emailBundlesEnqueued++
	}

	agentDirectivesCount, uncoveredAgentRcpts, err := e.enqueueAgentDirectivesOnReleaseTx(ctx, tx, releaseID, nextEpoch, now)
	if err != nil {
		return err
	}
	publicPostsPublished, publicJobsQueued, err := e.publishScheduledPostsOnReleaseTx(ctx, tx, releaseID, nextEpoch, now)
	if err != nil {
		return err
	}
	if len(uncoveredAgentRcpts) > 0 {
		if _, err := store.AppendAuditTx(ctx, tx, nextEpoch, "AGENT_RECIPIENT_UNCOVERED", "SYSTEM", "scheduler", map[string]any{
			"release_id":              releaseID,
			"uncovered_recipient_ids": uncoveredAgentRcpts,
		}, now); err != nil {
			return err
		}
		if ownerEmail, ownerName, oErr := loadOwnerEmailTx(ctx, tx); oErr == nil && ownerEmail != "" {
			_, _, _ = enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
				StateEpoch:      nextEpoch,
				ReleaseID:       releaseID,
				TargetID:        "uncovered-agent-" + releaseID,
				NotificationSeq: 1,
				Kind:            "HEALTH_ALERT",
				TargetEmail:     ownerEmail,
				Subject:         fmt.Sprintf("[Afterglow 人工介入提示] %s 存在未绑定活跃执行器的 Agent 遗物包", ownerName),
				BodyText:        fmt.Sprintf("释放批次 %s 中有 %d 个 AGENT 接收人未找到活跃且未过期的 EXECUTOR 节点，请由非受益执行人通过离线应急归档人工移交。", releaseID, len(uncoveredAgentRcpts)),
				Now:             now,
			})
		}
	}

	if _, err := store.AppendAuditTx(ctx, tx, nextEpoch, "STAGE_RELEASING", "SYSTEM", "scheduler", map[string]any{
		"release_id":               releaseID,
		"bundles_count":            emailBundlesEnqueued,
		"agent_directives_count":   agentDirectivesCount,
		"uncovered_agent_rcpt_cnt": len(uncoveredAgentRcpts),
		"public_posts_published":   publicPostsPublished,
		"public_publish_jobs":      publicJobsQueued,
	}, now); err != nil {
		return err
	}
	if emailBundlesEnqueued == 0 {
		return e.maybeFinalizeReleasingTx(ctx, tx, now)
	}
	return nil
}

func (e *Engine) enqueueStageReminderAfterDowntimeTx(ctx context.Context, tx *sql.Tx, ps *PulseState, nextSeq int64, now time.Time) error {
	ownerEmail, ownerName, oErr := loadOwnerEmailTx(ctx, tx)
	if oErr != nil || ownerEmail == "" {
		return nil
	}
	kind := "OWNER_WARNING"
	if ps.Status == StatusGrace || ps.Status == StatusObjectionWindow || ps.Status == StatusVerification {
		kind = "OWNER_GRACE"
	}
	tokID, err := e.issueQuickCheckinTokenTx(ctx, tx, ps.StateEpoch, now.Add(7*24*time.Hour), now)
	if err != nil {
		return err
	}
	_, _, err = enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
		StateEpoch:      ps.StateEpoch,
		TargetID:        "owner",
		TokenRefTable:   "quick_checkin_tokens",
		TokenRefID:      tokID,
		NotificationSeq: nextSeq,
		Kind:            kind,
		TargetEmail:     ownerEmail,
		Subject:         fmt.Sprintf("[Afterglow 停机恢复提醒] %s 当前阶段（%s）已重置完整倒计时", ownerName, ps.Status),
		BodyText:        fmt.Sprintf("服务器在停机恢复后已自动为你重新计算 %s 阶段的完整倒计时。如你本人安全，请立即撤回：%s", ps.Status, e.actionURL("/quick-checkin#token="+ActionTokenPlaceholder)),
		Now:             now,
	})
	if err != nil {
		return err
	}
	stage := NotifyStageWarning
	priority := "NORMAL"
	if ps.Status == StatusGrace || ps.Status == StatusObjectionWindow || ps.Status == StatusVerification {
		stage = NotifyStageGrace
		priority = "URGENT"
	}
	return e.enqueueStageNotificationsTx(
		ctx, tx, ps.StateEpoch, nextSeq, stage,
		fmt.Sprintf("[Afterglow 停机恢复提醒] %s 倒计时已重置", ownerName),
		fmt.Sprintf("服务器恢复在线后已重置 %s 阶段完整倒计时。如你本人安全，请尽快登录 Afterglow 签到。", ps.Status),
		priority, now,
	)
}

func (e *Engine) notifyWitnessesCancelledTx(ctx context.Context, tx *sql.Tx, epoch int64, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, display_name, email FROM witnesses WHERE status = 'ACTIVE'`)
	if err != nil {
		return err
	}
	type wit struct{ id, name, email string }
	var wits []wit
	for rows.Next() {
		var w wit
		if err := rows.Scan(&w.id, &w.name, &w.email); err != nil {
			rows.Close()
			return err
		}
		wits = append(wits, w)
	}
	rows.Close()
	_, ownerName, _ := loadOwnerEmailTx(ctx, tx)
	for _, w := range wits {
		if _, _, err := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
			StateEpoch:      epoch,
			TargetID:        w.id,
			NotificationSeq: 1,
			Kind:            "WITNESS_CANCELLED",
			TargetEmail:     w.email,
			Subject:         fmt.Sprintf("[Afterglow 安全解除通知] %s 已确认安全，核实流程取消", ownerName),
			BodyText:        fmt.Sprintf("你好 %s：%s 已通过本人认证确认安全，先前的失联核实与异议流程已全部取消，无需任何操作。", w.name, ownerName),
			Now:             now,
		}); err != nil {
			return err
		}
	}
	return nil
}

// HashToken returns domain-separated hex SHA-256 of a high-entropy bearer/one-time token (256-bit random tokens only;
// human passphrases MUST use HashSecretArgon2id instead).
func HashToken(domain, raw string) string {
	sum := sha256.Sum256([]byte("afterglow-tok-v1:" + domain + ":" + raw))
	return hex.EncodeToString(sum[:])
}

func (e *Engine) issueQuickCheckinTokenTx(ctx context.Context, tx *sql.Tx, epoch int64, expires, now time.Time) (string, error) {
	rawBytes, err := agcrypto.RandomBytes(32)
	if err != nil {
		return "", err
	}
	rawTok := agcrypto.EncodeBase64URL(rawBytes)
	sealedTok, err := e.sealEphemeralToken(rawTok)
	if err != nil {
		return "", err
	}
	tokID := uuid.NewString()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO quick_checkin_tokens (id, state_epoch, token_hash, raw_token_ephemeral, expires_utc, created_utc)
		VALUES (?, ?, ?, ?, ?, ?)
	`, tokID, epoch, HashToken("quick", rawTok), sealedTok, expires.UTC().Format(store.TimeFormatUTC), now.UTC().Format(store.TimeFormatUTC))
	if err != nil {
		return "", err
	}
	return tokID, nil
}

func (e *Engine) issueVerificationTokenTx(ctx context.Context, tx *sql.Tx, epoch, round int64, witnessID, scope string, expires, now time.Time) (string, error) {
	rawBytes, err := agcrypto.RandomBytes(32)
	if err != nil {
		return "", err
	}
	rawTok := agcrypto.EncodeBase64URL(rawBytes)
	sealedTok, err := e.sealEphemeralToken(rawTok)
	if err != nil {
		return "", err
	}
	tokID := uuid.NewString()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO verification_tokens (id, state_epoch, verification_round, witness_id, action_scope, token_hash, raw_token_ephemeral, expires_utc, created_utc)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, tokID, epoch, round, witnessID, scope, HashToken("witness", rawTok), sealedTok, expires.UTC().Format(store.TimeFormatUTC), now.UTC().Format(store.TimeFormatUTC))
	if err != nil {
		return "", err
	}
	return tokID, nil
}

const quickCheckinIdempotencyWindow = 10 * time.Minute

// NextDeadlineUTC computes the effective next check-in deadline (max of normal heartbeat window and active travel snooze).
func NextDeadlineUTC(ps *PulseState) string {
	if ps == nil {
		return ""
	}
	var normalTime time.Time
	hasNormal := false
	if ps.LastAliveUTC != "" && ps.HeartbeatIntervalSec > 0 {
		if t, err := time.Parse(store.TimeFormatUTC, ps.LastAliveUTC); err == nil {
			normalTime = t.UTC().Add(SafeDuration(ps.HeartbeatIntervalSec))
			hasNormal = true
		}
	}
	if ps.SnoozeUntilUTC != "" {
		if s, err := time.Parse(store.TimeFormatUTC, ps.SnoozeUntilUTC); err == nil {
			if !hasNormal || s.UTC().After(normalTime) {
				return s.UTC().Format(store.TimeFormatUTC)
			}
		}
	}
	if hasNormal {
		return normalTime.Format(store.TimeFormatUTC)
	}
	return ""
}

// ConsumeQuickCheckinToken atomically validates & consumes the one-time token AND resets state to ACTIVE
// inside a SINGLE SQLite transaction (fixes P0-5 two-transaction race). Rejects PAUSED_ANOMALY and RELEASING.
func (e *Engine) ConsumeQuickCheckinToken(ctx context.Context, rawToken string) (*PulseState, error) {
	ps, _, err := e.ConsumeQuickCheckinTokenIdempotent(ctx, rawToken, "")
	return ps, err
}

// ConsumeQuickCheckinTokenIdempotent extends ConsumeQuickCheckinToken with bounded retry idempotency:
// if a weak-network retry presents the same token and idempotency key within 10 minutes of consumption,
// it succeeds with alreadyApplied=true instead of misleadingly failing with INVALID_TOKEN.
func (e *Engine) ConsumeQuickCheckinTokenIdempotent(ctx context.Context, rawToken, idempotencyKey string) (*PulseState, bool, error) {
	if rawToken == "" {
		return nil, false, ErrInvalidToken
	}
	idemKey := strings.TrimSpace(idempotencyKey)
	if len(idemKey) > 128 {
		idemKey = idemKey[:128]
	}
	idemHash := ""
	if idemKey != "" {
		idemHash = HashToken("quick-idem", idemKey)
	}

	var updated *PulseState
	alreadyApplied := false
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		switch ps.Status {
		case StatusUninitialized:
			return ErrNotInExpectedState
		case StatusReleasing, StatusReleaseSubmitted:
			return ErrAlreadyReleased
		case StatusPausedAnomaly:
			return ErrAnomalyRequiresResolve
		}
		var tokenID, expiresStr, consumedStr, consumedIdemHash string
		err = tx.QueryRowContext(ctx, `
			SELECT id, expires_utc, consumed_utc, consumed_idempotency_key
			FROM quick_checkin_tokens WHERE token_hash = ?
		`, HashToken("quick", rawToken)).Scan(&tokenID, &expiresStr, &consumedStr, &consumedIdemHash)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidToken
		}
		if err != nil {
			return err
		}
		now := e.clock.Now().UTC()
		if consumedStr != "" {
			if idemHash != "" && consumedIdemHash != "" && consumedIdemHash == idemHash {
				if consumedAt, parseErr := time.Parse(store.TimeFormatUTC, consumedStr); parseErr == nil {
					age := now.Sub(consumedAt)
					if age >= -5*time.Minute && age <= quickCheckinIdempotencyWindow {
						alreadyApplied = true
						updated = ps
						return nil
					}
				}
			}
			return ErrInvalidToken
		}
		exp, expErr := time.Parse(store.TimeFormatUTC, expiresStr)
		if expErr != nil || now.After(exp) {
			return ErrInvalidToken
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE quick_checkin_tokens
			SET consumed_utc = ?, raw_token_ephemeral = '', consumed_idempotency_key = ?
			WHERE id = ?
		`, now.Format(store.TimeFormatUTC), idemHash, tokenID); err != nil {
			return err
		}
		var txErr error
		updated, txErr = e.ownerActiveCheckinTx(ctx, tx, "quick_checkin_link", tokenID, false)
		return txErr
	})
	return updated, alreadyApplied, err
}

type WitnessTokenInfo struct {
	WitnessName string `json:"witness_name"`
	OwnerName   string `json:"owner_name"`
	ActionScope string `json:"action_scope"`
	Status      Status `json:"status"`
	StateEpoch  int64  `json:"state_epoch"`
	ExpiresUTC  string `json:"expires_utc"`
}

// InspectWitnessToken validates a witness token + scope/status compatibility without consuming it.
func (e *Engine) InspectWitnessToken(ctx context.Context, rawToken string) (*WitnessTokenInfo, error) {
	if rawToken == "" {
		return nil, ErrInvalidToken
	}
	var info *WitnessTokenInfo
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		var witName, scope, expStr, consumedStr string
		var round int64
		err = tx.QueryRowContext(ctx, `
			SELECT w.display_name, t.action_scope, t.verification_round, t.expires_utc, t.consumed_utc
			FROM verification_tokens t
			JOIN witnesses w ON w.id = t.witness_id AND w.status = 'ACTIVE'
			WHERE t.token_hash = ?
		`, HashToken("witness", rawToken)).Scan(&witName, &scope, &round, &expStr, &consumedStr)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidToken
		}
		if err != nil {
			return err
		}
		exp, expErr := time.Parse(store.TimeFormatUTC, expStr)
		if consumedStr != "" || round != ps.VerificationRound || expErr != nil || e.clock.Now().UTC().After(exp) {
			return ErrInvalidToken
		}
		if scope == "VERIFY_STAGE" && ps.Status != StatusVerification && ps.Status != StatusReviewRequired {
			return ErrNotInExpectedState
		}
		if scope == "OBJECTION_VETO" && ps.Status != StatusObjectionWindow {
			return ErrNotInExpectedState
		}
		_, ownerName, _ := loadOwnerEmailTx(ctx, tx)
		info = &WitnessTokenInfo{
			WitnessName: witName,
			OwnerName:   ownerName,
			ActionScope: scope,
			Status:      ps.Status,
			StateEpoch:  ps.StateEpoch,
			ExpiresUTC:  expStr,
		}
		return nil
	})
	return info, err
}

// VerifyPassphraseFunc allows custom verification (defaults to salted Argon2id constant-time VerifySecretArgon2id).
type VerifyPassphraseFunc func(passphrase, storedHash string) bool

// countValidConfirmedWitnessesTx counts distinct ACTIVE witnesses who voted CONFIRMED in the current
// verification round AND have NOT voted VETOED in that same round.
func countValidConfirmedWitnessesTx(ctx context.Context, tx *sql.Tx, round int64) (int64, error) {
	var cnt int64
	err := tx.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT v.witness_id)
		FROM verification_votes v
		JOIN witnesses w ON w.id = v.witness_id AND w.status = 'ACTIVE'
		WHERE v.verification_round = ?
		  AND v.decision = 'CONFIRMED'
		  AND v.witness_id NOT IN (
			SELECT witness_id FROM verification_votes
			WHERE verification_round = ? AND decision = 'VETOED'
		  )
	`, round, round).Scan(&cnt)
	return cnt, err
}

// SubmitWitnessDecision consumes a scoped one-time witness token, verifies salted Argon2id passphrase,
// appends to verification_votes (preserving full history), and transitions cleanly without deadlock.
// Fixes:
// - P0-2: VERIFY_STAGE tokens remain valid for CONFIRMED in REVIEW_REQUIRED so other witnesses can finish quorum
// - P1-4: Lockout resets counter upon expiry and never permanently suppresses VETOED (fail-safe)
// - P1-3 / DeepSeek #7: Quorum excludes REVOKED witnesses and any witness who voted VETOED in the same round.
func (e *Engine) SubmitWitnessDecision(
	ctx context.Context,
	rawToken, passphrase, decision, note string,
	verifyFn VerifyPassphraseFunc,
) (*PulseState, error) {
	if rawToken == "" || (decision != "CONFIRMED" && decision != "VETOED") {
		return nil, ErrInvalidToken
	}
	note = truncateUTF8Bytes(note, MaxTextNoteBytes)

	// Pre-fetch witness passphrase hash and verify Argon2id OUTSIDE SQLite write transaction so the single
	// SQLite connection is never blocked during 64 MiB KDF derivation.
	var snapPassHash string
	if err := e.store.DB().QueryRowContext(ctx, `
		SELECT w.passphrase_hash
		FROM verification_tokens t
		JOIN witnesses w ON w.id = t.witness_id AND w.status = 'ACTIVE'
		WHERE t.token_hash = ?
	`, HashToken("witness", rawToken)).Scan(&snapPassHash); errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvalidToken
	} else if err != nil {
		return nil, err
	}
	var passValid bool
	if verifyFn == nil {
		var vErr error
		passValid, vErr = VerifySecretArgon2idChecked(passphrase, snapPassHash)
		if errors.Is(vErr, ErrArgon2Busy) {
			return nil, ErrArgon2Busy
		}
	} else {
		passValid = verifyFn(passphrase, snapPassHash)
	}

	var updated *PulseState
	var authErr error
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		var tokID, witID, scope, expStr, consumedStr, passHash, lockedUntilStr string
		var round, failedAttempts int64
		err = tx.QueryRowContext(ctx, `
			SELECT t.id, t.witness_id, t.action_scope, t.verification_round, t.expires_utc, t.consumed_utc,
			       w.passphrase_hash, w.failed_attempts, w.locked_until_utc
			FROM verification_tokens t
			JOIN witnesses w ON w.id = t.witness_id AND w.status = 'ACTIVE'
			WHERE t.token_hash = ?
		`, HashToken("witness", rawToken)).Scan(&tokID, &witID, &scope, &round, &expStr, &consumedStr, &passHash, &failedAttempts, &lockedUntilStr)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidToken
		}
		if err != nil {
			return err
		}

		now := e.clock.Now().UTC()
		nowStr := now.Format(store.TimeFormatUTC)
		exp, expErr := time.Parse(store.TimeFormatUTC, expStr)
		if consumedStr != "" || round != ps.VerificationRound || expErr != nil || now.After(exp) {
			return ErrInvalidToken
		}

		// Scope enforcement: VERIFY_STAGE allowed in VERIFICATION or REVIEW_REQUIRED (for CONFIRMED);
		// OBJECTION_VETO allowed in OBJECTION_WINDOW (for VETOED only).
		if scope == "VERIFY_STAGE" {
			if ps.Status == StatusReviewRequired && decision != "CONFIRMED" {
				return ErrNotInExpectedState
			}
			if ps.Status != StatusVerification && ps.Status != StatusReviewRequired {
				return ErrNotInExpectedState
			}
		}
		if scope == "OBJECTION_VETO" && (ps.Status != StatusObjectionWindow || decision != "VETOED") {
			return ErrNotInExpectedState
		}

		// Lockout check (for CONFIRMED path; resets failed_attempts once lock expires; VETOED is fail-safe against lockout DoS)
		if lockedUntilStr != "" {
			lockedUntil, _ := time.Parse(store.TimeFormatUTC, lockedUntilStr)
			if now.Before(lockedUntil) {
				if decision == "CONFIRMED" {
					return ErrWitnessLocked
				}
			} else {
				// Lock expired: reset failure counter so next single mistake does not re-lock immediately.
				failedAttempts = 0
				lockedUntilStr = ""
			}
		}

		verified := passValid && subtle.ConstantTimeCompare([]byte(passHash), []byte(snapPassHash)) == 1
		if !verified {
			failedAttempts++
			newLock := ""
			if failedAttempts >= maxWitnessFailedTries {
				newLock = now.Add(witnessLockDuration).Format(store.TimeFormatUTC)
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE witnesses SET failed_attempts = ?, locked_until_utc = ?, updated_utc = ? WHERE id = ?
			`, failedAttempts, newLock, nowStr, witID); err != nil {
				return err
			}
			_, _ = store.AppendAuditTx(ctx, tx, ps.StateEpoch, "WITNESS_AUTH_FAILED", "WITNESS", witID, map[string]any{
				"failed_attempts": failedAttempts,
			}, now)
			authErr = ErrInvalidPassphrase
			return nil
		}

		// Consume token and scrub ephemeral plaintext
		if _, err := tx.ExecContext(ctx, `
			UPDATE verification_tokens SET consumed_utc = ?, raw_token_ephemeral = '' WHERE id = ?
		`, nowStr, tokID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE witnesses SET failed_attempts = 0, locked_until_utc = '', updated_utc = ? WHERE id = ?
		`, nowStr, witID); err != nil {
			return err
		}
		// Refresh monotonic last_observed_utc
		if _, err := tx.ExecContext(ctx, `UPDATE pulse_state SET last_observed_utc = ? WHERE id = 1`, nowStr); err != nil {
			return err
		}

		// Append-only vote record (never overwrites prior history)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO verification_votes (id, state_epoch, verification_round, witness_id, action_scope, decision, decided_utc, note)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, uuid.NewString(), ps.StateEpoch, ps.VerificationRound, witID, scope, decision, nowStr, note); err != nil {
			return err
		}
		if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, "WITNESS_DECISION", "WITNESS", witID, map[string]any{
			"decision": decision,
			"scope":    scope,
		}, now); err != nil {
			return err
		}

		if decision == "VETOED" {
			if !IsTransitionAllowed(ps.Status, StatusReviewRequired) {
				return ErrInvalidTransition
			}
			nextEpoch := ps.StateEpoch + 1
			res, err := tx.ExecContext(ctx, `
				UPDATE pulse_state
				SET status = 'REVIEW_REQUIRED', state_epoch = ?, stage_entered_utc = ?, last_observed_utc = ?, anomaly_reason = ?
				WHERE id = 1 AND state_epoch = ? AND status = ?
			`, nextEpoch, nowStr, nowStr, "WITNESS_VETO:"+witID, ps.StateEpoch, string(ps.Status))
			if err != nil {
				return err
			}
			if aff, _ := res.RowsAffected(); aff != 1 {
				return ErrConcurrentStateConflict
			}
			if _, err := store.AppendAuditTx(ctx, tx, nextEpoch, "ENTERED_REVIEW_REQUIRED", "WITNESS", witID, map[string]any{
				"previous_status": string(ps.Status),
				"note":            note,
			}, now); err != nil {
				return err
			}
			updated, err = loadPulseStateTx(ctx, tx)
			return err
		}

		// Only auto-advance from VERIFICATION when quorum is reached; in REVIEW_REQUIRED, confirmations are recorded
		// and await explicit executor resolution via ResolveReviewToObjectionWindow.
		if ps.Status == StatusVerification {
			confirmedCount, err := countValidConfirmedWitnessesTx(ctx, tx, ps.VerificationRound)
			if err != nil {
				return err
			}
			if confirmedCount >= ps.RequiredWitnessQuorum {
				if err := e.transitionToObjectionWindowTx(ctx, tx, ps, now, "witness_quorum_reached"); err != nil {
					return err
				}
			}
		}
		updated, err = loadPulseStateTx(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	if authErr != nil {
		return nil, authErr
	}
	return updated, nil
}

// verifyExecutorCredentialOutsideTx verifies Argon2id OUTSIDE any SQLite write transaction so the
// single SQLite connection is never blocked by 64 MiB KDF work; returns the verified hash snapshot.
func (e *Engine) verifyExecutorCredentialOutsideTx(ctx context.Context, executorID, executorSecret string) (string, error) {
	if executorID == "" || executorSecret == "" {
		return "", ErrUnauthorizedExecutor
	}
	var storedID, storedHash string
	if err := e.store.DB().QueryRowContext(ctx, `SELECT executor_id, executor_auth_hash FROM owner_profile WHERE id = 1`).Scan(&storedID, &storedHash); err != nil {
		return "", ErrUnauthorizedExecutor
	}
	if storedHash == "" || storedID == "" || executorID != storedID {
		return "", ErrUnauthorizedExecutor
	}
	if !VerifySecretArgon2id(executorSecret, storedHash) {
		return "", ErrUnauthorizedExecutor
	}
	return storedHash, nil
}

func confirmExecutorNonBeneficiaryTx(ctx context.Context, tx *sql.Tx, executorID, verifiedHash string) error {
	var storedID, storedEmail, storedHash string
	if err := tx.QueryRowContext(ctx, `SELECT executor_id, executor_email, executor_auth_hash FROM owner_profile WHERE id = 1`).Scan(&storedID, &storedEmail, &storedHash); err != nil {
		return err
	}
	if storedHash == "" || storedID == "" || executorID != storedID || subtle.ConstantTimeCompare([]byte(storedHash), []byte(verifiedHash)) != 1 {
		return ErrUnauthorizedExecutor
	}
	// Verify executor is strictly a NON-BENEFICIARY (must not match any ACTIVE recipient id or email).
	var beneficiaryMatches int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM recipients
		WHERE status = 'ACTIVE' AND (id = ? OR (email != '' AND LOWER(email) = LOWER(?)))
	`, executorID, storedEmail).Scan(&beneficiaryMatches); err != nil {
		return err
	}
	if beneficiaryMatches > 0 {
		return fmt.Errorf("%w: configured executor conflicts with active beneficiary", ErrUnauthorizedExecutor)
	}
	return nil
}

// EscalateAnomalyToReview transitions PAUSED_ANOMALY -> REVIEW_REQUIRED with authenticated non-beneficiary executor credential.
func (e *Engine) EscalateAnomalyToReview(ctx context.Context, executorID, executorSecret, justification string) (*PulseState, error) {
	justification = truncateUTF8Bytes(justification, MaxTextNoteBytes)
	verifiedHash, err := e.verifyExecutorCredentialOutsideTx(ctx, executorID, executorSecret)
	if err != nil {
		return nil, err
	}
	var updated *PulseState
	err = e.store.WithTx(ctx, func(tx *sql.Tx) error {
		if err := confirmExecutorNonBeneficiaryTx(ctx, tx, executorID, verifiedHash); err != nil {
			return err
		}
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if ps.Status != StatusPausedAnomaly {
			return ErrNotInExpectedState
		}
		now := e.clock.Now().UTC()
		nowStr := now.Format(store.TimeFormatUTC)
		nextEpoch := ps.StateEpoch + 1
		res, err := tx.ExecContext(ctx, `
			UPDATE pulse_state SET status = 'REVIEW_REQUIRED', state_epoch = ?, stage_entered_utc = ?, last_observed_utc = ?
			WHERE id = 1 AND state_epoch = ? AND status = 'PAUSED_ANOMALY'
		`, nextEpoch, nowStr, nowStr, ps.StateEpoch)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff != 1 {
			return ErrConcurrentStateConflict
		}
		if _, err := store.AppendAuditTx(ctx, tx, nextEpoch, "ANOMALY_ESCALATED_TO_REVIEW", "EXECUTOR", executorID, map[string]any{
			"anomaly_reason": ps.AnomalyReason,
			"justification":  justification,
		}, now); err != nil {
			return err
		}
		updated, err = loadPulseStateTx(ctx, tx)
		return err
	})
	return updated, err
}

// ResolveReviewToObjectionWindow requires authenticated non-beneficiary executor credential AND
// verified non-vetoing ACTIVE witness quorum (or explicit offline verification when no witnesses required).
func (e *Engine) ResolveReviewToObjectionWindow(ctx context.Context, executorID, executorSecret, justification string) (*PulseState, error) {
	justification = truncateUTF8Bytes(justification, MaxTextNoteBytes)
	verifiedHash, err := e.verifyExecutorCredentialOutsideTx(ctx, executorID, executorSecret)
	if err != nil {
		return nil, err
	}
	var updated *PulseState
	err = e.store.WithTx(ctx, func(tx *sql.Tx) error {
		if err := confirmExecutorNonBeneficiaryTx(ctx, tx, executorID, verifiedHash); err != nil {
			return err
		}
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if ps.Status != StatusReviewRequired {
			return ErrNotInExpectedState
		}
		if ps.RequiredWitnessQuorum > 0 {
			confirmedCount, err := countValidConfirmedWitnessesTx(ctx, tx, ps.VerificationRound)
			if err != nil {
				return err
			}
			if confirmedCount < ps.RequiredWitnessQuorum {
				return fmt.Errorf("%w: non-vetoing active confirmations (%d) below quorum (%d)", ErrNotInExpectedState, confirmedCount, ps.RequiredWitnessQuorum)
			}
		}
		now := e.clock.Now().UTC()
		if err := e.transitionToObjectionWindowTx(ctx, tx, ps, now, "manual_review_resolved:"+justification); err != nil {
			return err
		}
		nextPS, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := store.AppendAuditTx(ctx, tx, nextPS.StateEpoch, "REVIEW_RESOLVED_TO_OBJECTION", "EXECUTOR", executorID, map[string]any{
			"justification": justification,
		}, now); err != nil {
			return err
		}
		updated = nextPS
		return nil
	})
	return updated, err
}
