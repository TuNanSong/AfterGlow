package engine

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
)

type Status string

const (
	StatusUninitialized    Status = "UNINITIALIZED"
	StatusActive           Status = "ACTIVE"
	StatusWarning          Status = "WARNING"
	StatusGrace            Status = "GRACE"
	StatusVerification     Status = "VERIFICATION"
	StatusObjectionWindow  Status = "OBJECTION_WINDOW"
	StatusReviewRequired   Status = "REVIEW_REQUIRED"
	StatusReleasing        Status = "RELEASING"
	StatusReleaseSubmitted Status = "RELEASE_SUBMITTED"
	StatusPausedAnomaly    Status = "PAUSED_ANOMALY"

	MinPolicyDurationSec = 60
	MaxPolicyDurationSec = 315360000 // 10 years — eliminates int64 time.Duration overflow completely
	MaxTextNoteBytes     = 512
)

var (
	ErrInvalidTransition       = errors.New("engine: illegal state machine transition")
	ErrPolicyLocked            = errors.New("engine: policy can only be modified in ACTIVE state")
	ErrNoWitnessRiskUnverified = errors.New("engine: disabling witnesses requires explicit risk confirmation")
	ErrAlreadyReleased         = errors.New("engine: release has already started and cannot be reverted")
	ErrActiveCheckinRequired   = errors.New("engine: passive streak limit reached; active owner check-in required")
	ErrPassiveOnlyInActive     = errors.New("engine: passive check-in is only accepted while in ACTIVE state")
	ErrInvalidToken            = errors.New("engine: token is invalid, expired, mismatched, or already consumed")
	ErrWitnessLocked           = errors.New("engine: witness verification temporarily locked due to failed attempts")
	ErrInvalidPassphrase       = errors.New("engine: witness verification passphrase mismatch")
	ErrNotInExpectedState      = errors.New("engine: current state does not allow this operation")
	ErrInvalidPolicyValue      = errors.New("engine: invalid policy duration or quorum")
	ErrAnomalyRequiresResolve  = errors.New("engine: PAUSED_ANOMALY must be explicitly resolved by owner via anomaly-resolve")
	ErrUnauthorizedExecutor    = errors.New("engine: invalid or missing executor authorization credential")
	ErrConcurrentStateConflict = errors.New("engine: concurrent state update conflict")
)

// SafeDuration converts a bounded second count into time.Duration without int64 wraparound.
func SafeDuration(sec int64) time.Duration {
	if sec < 0 {
		return 0
	}
	if sec > MaxPolicyDurationSec {
		sec = MaxPolicyDurationSec
	}
	return time.Duration(sec) * time.Second
}

// Process-wide semaphores serializing 64 MiB Argon2id derivations so concurrent unauthenticated requests
// cannot cause memory amplification / cgroup OOM kills. Emergency kill-switch has its own dedicated priority lane
// so login floods can never starve owner kill-switch verification.
var (
	argon2Sem     = make(chan struct{}, 2)
	argon2KillSem = make(chan struct{}, 2)
)

const argon2AcquireTimeout = 20 * time.Second

var ErrArgon2Busy = errors.New("engine: password verifier busy, retry shortly")

// HashSecretArgon2id creates a salted Argon2id password/passphrase hash ("ag-a2id-v1$<salt_b64url>$<key_b64url>").
func HashSecretArgon2id(secret string) (string, error) {
	if secret == "" {
		return "", agcrypto.ErrEmptyPassphrase
	}
	salt, err := agcrypto.RandomBytes(agcrypto.SaltSize)
	if err != nil {
		return "", err
	}
	select {
	case argon2Sem <- struct{}{}:
	case <-time.After(argon2AcquireTimeout):
		return "", ErrArgon2Busy
	}
	derived, err := agcrypto.DeriveArgon2idKey([]byte(secret), salt, agcrypto.DefaultArgon2idParams())
	<-argon2Sem
	if err != nil {
		return "", err
	}
	defer clear(derived)
	return fmt.Sprintf("ag-a2id-v1$%s$%s", agcrypto.EncodeBase64URL(salt), agcrypto.EncodeBase64URL(derived)), nil
}

func verifySecretWithSemChecked(sem chan struct{}, secret, stored string) (bool, error) {
	parts := strings.Split(stored, "$")
	if len(parts) != 3 || parts[0] != "ag-a2id-v1" || secret == "" {
		return false, nil
	}
	salt, err := agcrypto.DecodeBase64URL(parts[1])
	if err != nil || len(salt) != agcrypto.SaltSize {
		return false, nil
	}
	want, err := agcrypto.DecodeBase64URL(parts[2])
	if err != nil || len(want) != agcrypto.KeySize256 {
		return false, nil
	}
	select {
	case sem <- struct{}{}:
	case <-time.After(argon2AcquireTimeout):
		return false, ErrArgon2Busy
	}
	got, err := agcrypto.DeriveArgon2idKey([]byte(secret), salt, agcrypto.DefaultArgon2idParams())
	<-sem
	if err != nil {
		return false, err
	}
	defer clear(got)
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// VerifySecretArgon2idChecked verifies a secret and distinguishes ErrArgon2Busy timeout from invalid secret.
func VerifySecretArgon2idChecked(secret, stored string) (bool, error) {
	return verifySecretWithSemChecked(argon2Sem, secret, stored)
}

// VerifySecretArgon2idPriorityChecked verifies an emergency kill-switch code on its isolated priority lane.
func VerifySecretArgon2idPriorityChecked(secret, stored string) (bool, error) {
	return verifySecretWithSemChecked(argon2KillSem, secret, stored)
}

// VerifySecretArgon2id verifies a secret against a salted Argon2id hash in constant time.
func VerifySecretArgon2id(secret, stored string) bool {
	ok, err := verifySecretWithSemChecked(argon2Sem, secret, stored)
	return err == nil && ok
}

// VerifySecretArgon2idPriority verifies an emergency kill-switch code on its own isolated priority lane.
func VerifySecretArgon2idPriority(secret, stored string) bool {
	ok, err := verifySecretWithSemChecked(argon2KillSem, secret, stored)
	return err == nil && ok
}

// AllowedTransitions strictly defines the ONLY valid state machine edges.
var AllowedTransitions = map[Status]map[Status]bool{
	StatusUninitialized: {
		StatusActive: true,
	},
	StatusActive: {
		StatusWarning:       true,
		StatusPausedAnomaly: true,
	},
	StatusWarning: {
		StatusActive:        true,
		StatusGrace:         true,
		StatusPausedAnomaly: true,
	},
	StatusGrace: {
		StatusActive:          true,
		StatusVerification:    true,
		StatusObjectionWindow: true,
		StatusPausedAnomaly:   true,
	},
	StatusVerification: {
		StatusActive:          true,
		StatusReviewRequired:  true,
		StatusObjectionWindow: true,
		StatusPausedAnomaly:   true,
	},
	StatusObjectionWindow: {
		StatusActive:         true,
		StatusReviewRequired: true,
		StatusReleasing:      true,
		StatusPausedAnomaly:  true,
	},
	StatusReviewRequired: {
		StatusActive:          true,
		StatusObjectionWindow: true,
		StatusPausedAnomaly:   true,
	},
	StatusReleasing: {
		StatusReleaseSubmitted: true,
	},
	StatusReleaseSubmitted: {},
	StatusPausedAnomaly: {
		StatusActive:         true,
		StatusReviewRequired: true,
	},
}

func IsTransitionAllowed(from, to Status) bool {
	if from == to {
		return false
	}
	return AllowedTransitions[from][to]
}

type Clock interface {
	Now() time.Time
}

type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now().UTC() }

const (
	DeploymentModeDualCore      = "DUAL_CORE"
	DeploymentModeMacStandalone = "MAC_STANDALONE"
	DeploymentModeCloudOnly     = "CLOUD_ONLY"

	RuntimeProfileServer24x7           = "SERVER_24X7"
	RuntimeProfileDesktopSleepTolerant = "DESKTOP_SLEEP_TOLERANT"

	Server24x7DefaultTickGapSec      int64 = 3600    // 1 hour
	Server24x7DefaultClockJumpSec    int64 = 86400   // 24 hours
	Server24x7MaxClockJumpLimitSec   int64 = 604800  // 7 days hard cap for 24x7 server profile
	DesktopSleepDefaultTickGapSec    int64 = 3600    // 1 hour (buffer sleep pause threshold)
	DesktopSleepDefaultClockJumpSec  int64 = 2592000 // 30 days (ACTIVE sleep/shutdown tolerance)
	DesktopSleepMaxClockJumpLimitSec int64 = 2592000 // 30 days hard cap for desktop sleep profile
)

// NormalizeDeploymentMode validates and normalizes deployment_mode (empty defaults to DUAL_CORE)
// and deterministically derives its coupled runtime_profile.
func NormalizeDeploymentMode(raw string) (mode string, profile string, err error) {
	m := strings.ToUpper(strings.TrimSpace(raw))
	if m == "" {
		m = DeploymentModeDualCore
	}
	switch m {
	case DeploymentModeDualCore, DeploymentModeCloudOnly:
		return m, RuntimeProfileServer24x7, nil
	case DeploymentModeMacStandalone:
		return m, RuntimeProfileDesktopSleepTolerant, nil
	default:
		return "", "", fmt.Errorf("%w: invalid deployment_mode %q", ErrInvalidPolicyValue, raw)
	}
}

// DefaultClockGuardsForProfile returns the canonical (max_tick_gap_sec, max_clock_jump_sec) pair for a runtime profile.
func DefaultClockGuardsForProfile(profile string) (int64, int64) {
	if profile == RuntimeProfileDesktopSleepTolerant {
		return DesktopSleepDefaultTickGapSec, DesktopSleepDefaultClockJumpSec
	}
	return Server24x7DefaultTickGapSec, Server24x7DefaultClockJumpSec
}

type PulseState struct {
	Status                  Status `json:"status"`
	StateEpoch              int64  `json:"state_epoch"`
	VerificationRound       int64  `json:"verification_round"`
	DeploymentMode          string `json:"deployment_mode"`
	RuntimeProfile          string `json:"runtime_profile"`
	HeartbeatIntervalSec    int64  `json:"heartbeat_interval_sec"`
	WarningDurationSec      int64  `json:"warning_duration_sec"`
	GraceDurationSec        int64  `json:"grace_duration_sec"`
	VerificationTimeoutSec  int64  `json:"verification_timeout_sec"`
	ObjectionDurationSec    int64  `json:"objection_duration_sec"`
	MaxPassiveStreakSec     int64  `json:"max_passive_streak_sec"`
	MaxTickGapSec           int64  `json:"max_tick_gap_sec"`
	MaxClockJumpSec         int64  `json:"max_clock_jump_sec"`
	ProviderOutagePauseSec  int64  `json:"provider_outage_pause_sec"`
	RequiredWitnessQuorum   int64  `json:"required_witness_quorum"`
	AllowNoWitnessRelease   bool   `json:"allow_no_witness_release"`
	LastAliveUTC            string `json:"last_alive_utc"`
	LastActiveCheckinUTC    string `json:"last_active_checkin_utc"`
	StageEnteredUTC         string `json:"stage_entered_utc"`
	StageNotifiedUTC        string `json:"stage_notified_utc"`
	LastObservedUTC         string `json:"last_observed_utc"`
	EmergencyBundleRevision int64  `json:"emergency_bundle_revision"`
	AnomalyReason           string `json:"anomaly_reason"`
	NotificationSeq         int64  `json:"notification_seq"`
	LastAliveSource         string `json:"last_alive_source"`
	SnoozeUntilUTC          string `json:"snooze_until_utc"`
	SnoozeReason            string `json:"snooze_reason"`
}

type PolicyUpdate struct {
	DeploymentMode         string `json:"deployment_mode,omitempty"`
	HeartbeatIntervalSec   int64  `json:"heartbeat_interval_sec"`
	WarningDurationSec     int64  `json:"warning_duration_sec"`
	GraceDurationSec       int64  `json:"grace_duration_sec"`
	VerificationTimeoutSec int64  `json:"verification_timeout_sec,omitempty"`
	ObjectionDurationSec   int64  `json:"objection_duration_sec"`
	MaxPassiveStreakSec    int64  `json:"max_passive_streak_sec"`
	RequiredWitnessQuorum  int64  `json:"required_witness_quorum"`
	ConfirmNoWitnessRisk   bool   `json:"confirm_no_witness_risk"`
	SoloMode               bool   `json:"solo_mode,omitempty"`
	MaxTickGapSec          int64  `json:"max_tick_gap_sec,omitempty"`
	MaxClockJumpSec        int64  `json:"max_clock_jump_sec,omitempty"`
	ProviderOutagePauseSec int64  `json:"provider_outage_pause_sec,omitempty"`
}

type MailMessage struct {
	OutboxID       string
	RFCMessageID   string
	ToEmail        string
	Subject        string
	BodyText       string
	AttachmentName string
	AttachmentJSON string
}

type MailSendResult struct {
	ProviderMessageID string
}

type MailProvider interface {
	Send(ctx context.Context, msg MailMessage) (*MailSendResult, error)
}

type AnchorCheckpoint struct {
	InstanceID              string `json:"instance_id"`
	StateEpoch              int64  `json:"state_epoch"`
	Status                  Status `json:"status"`
	AuditSeq                int64  `json:"audit_seq"`
	ChainHeadHashB64URL     string `json:"chain_head_hash_b64url"`
	ObservedUTC             string `json:"observed_utc"`
	EmergencyBundleRevision int64  `json:"emergency_bundle_revision"`
}

type AnchorPeerState struct {
	PeerID                  string `json:"peer_id"`
	InstanceID              string `json:"instance_id"`
	StateEpoch              int64  `json:"state_epoch"`
	AuditSeq                int64  `json:"audit_seq"`
	ChainHeadHashB64URL     string `json:"chain_head_hash_b64url"`
	EmergencyBundleRevision int64  `json:"emergency_bundle_revision"`
}

type AnchorClient interface {
	PushCheckpoint(ctx context.Context, endpoint, secret string, cp AnchorCheckpoint) error
	FetchLatest(ctx context.Context, endpoint, secret string) (*AnchorPeerState, error)
}
