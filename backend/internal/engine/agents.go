package engine

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/store"
	"github.com/google/uuid"
)

const (
	AgentRoleCompanion = "COMPANION"
	AgentRoleExecutor  = "EXECUTOR"

	DirectiveStatusPending   = "PENDING"
	DirectiveStatusClaimed   = "CLAIMED"
	DirectiveStatusRunning   = "RUNNING"
	DirectiveStatusSucceeded = "SUCCEEDED"
	DirectiveStatusFailed    = "FAILED"
	DirectiveStatusCancelled = "CANCELLED"
	DirectiveStatusRetry     = "RETRY" // Transient report action -> returns directive to PENDING cleanly

	DirectiveKindDryRunTest = "DRY_RUN_TEST"

	WebhookStatusPending        = "PENDING"
	WebhookStatusInFlight       = "IN_FLIGHT"
	WebhookStatusDelivered      = "DELIVERED"
	WebhookStatusFailedRetrying = "FAILED_RETRYING"
	WebhookStatusDeadLetter     = "DEAD_LETTER"
	WebhookStatusCancelled      = "CANCELLED"

	directiveLeaseDuration    = 10 * time.Minute
	maxTotalDirectiveLease    = 2 * time.Hour // Unbreakable server-side absolute lease ceiling per directive (never reset on re-claim/RETRY)
	webhookLeaseDuration      = 2 * time.Minute
	maxWebhookRetryWindow     = 14 * 24 * time.Hour
	maxAgentMetadataBytes     = 4096
	maxDirectiveSummaryBytes  = 16384
	maxDirectiveClaimLimit    = 5 // Conservative claim batch to keep HTTP responses well under memory caps
	defaultAgentReminderDays  = 15
	maxWebhookResponseDiscard = 8192
)

var (
	ErrAgentUnauthorized    = errors.New("engine: agent token invalid, expired, or revoked")
	ErrAgentForbiddenRole   = errors.New("engine: agent role is not permitted for this operation")
	ErrInvalidWebhookURL    = errors.New("engine: webhook_url must be a public https URL (loopback/private requires explicit local opt-in)")
	ErrDirectiveNotFound    = errors.New("engine: agent directive not found or not owned by agent")
	ErrDirectiveLeaseDenied = errors.New("engine: directive claim_token mismatch, lease expired, or directive already finalized")
	ErrRecipientNotActive   = errors.New("engine: bound_recipient_id does not reference an active AGENT recipient")
	ErrDryRunQuotaExceeded  = errors.New("engine: too many pending dry-run checks for this agent")
)

var nonPublicCIDRs = func() []*net.IPNet {
	cidrs := []string{
		"0.0.0.0/8",
		"10.0.0.0/8",
		"100.64.0.0/10", // CGNAT / Tailscale / Alibaba Cloud metadata (100.100.100.200)
		"127.0.0.0/8",
		"169.254.0.0/16", // Link-local / AWS & GCP metadata
		"172.16.0.0/12",
		"192.0.0.0/24",
		"192.0.2.0/24",
		"192.168.0.0/16",
		"198.18.0.0/15",
		"198.51.100.0/24",
		"203.0.113.0/24",
		"224.0.0.0/4",
		"240.0.0.0/4",
		"::/128",
		"::1/128",
		"64:ff9b::/96",   // NAT64 well-known prefix
		"64:ff9b:1::/48", // NAT64 local-use prefix
		"fc00::/7",
		"fe80::/10",
		"ff00::/8",
		"2001:db8::/32",
	}
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		if _, ipNet, err := net.ParseCIDR(c); err == nil {
			out = append(out, ipNet)
		}
	}
	return out
}()

// IsNonPublicIP returns true for any non-global-unicast, private, loopback, ULA, CGNAT, metadata, or reserved IP.
func IsNonPublicIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, n := range nonPublicCIDRs {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func isAlwaysBlockedMetadataIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		if (v4[0] == 169 && v4[1] == 254) || (v4[0] == 100 && v4[1] == 100 && v4[2] == 100 && v4[3] == 200) || v4[0] == 0 {
			return true
		}
	}
	return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
}

type AgentEndpoint struct {
	ID               string          `json:"id"`
	Label            string          `json:"label"`
	Role             string          `json:"role"`
	BoundRecipientID string          `json:"bound_recipient_id"`
	WebhookURL       string          `json:"webhook_url"`
	HasWebhookSecret bool            `json:"has_webhook_secret"`
	AllowedActions   []string        `json:"allowed_actions"`
	Status           string          `json:"status"`
	ExpiresUTC       string          `json:"expires_utc"`
	LastSeenUTC      string          `json:"last_seen_utc"`
	LastIPMasked     string          `json:"last_ip_masked"`
	LastMetadata     json.RawMessage `json:"last_metadata"`
	RevokedUTC       string          `json:"revoked_utc"`
	CreatedUTC       string          `json:"created_utc"`
	UpdatedUTC       string          `json:"updated_utc"`
}

type RegisterAgentParams struct {
	Label            string
	Role             string
	BoundRecipientID string
	WebhookURL       string
	AllowedActions   []string
	TTL              time.Duration
	AllowInsecureURL bool
}

type RegisteredAgent struct {
	Endpoint      AgentEndpoint `json:"endpoint"`
	BearerToken   string        `json:"bearer_token"`
	WebhookSecret string        `json:"webhook_secret,omitempty"`
}

type AgentPulseView struct {
	AgentID                   string   `json:"agent_id"`
	AgentLabel                string   `json:"agent_label"`
	AgentRole                 string   `json:"agent_role"`
	AllowedActions            []string `json:"allowed_actions"`
	TokenExpiresUTC           string   `json:"token_expires_utc"`
	DeploymentMode            string   `json:"deployment_mode"`
	RuntimeProfile            string   `json:"runtime_profile"`
	Status                    Status   `json:"status"`
	StateEpoch                int64    `json:"state_epoch"`
	HeartbeatIntervalSec      int64    `json:"heartbeat_interval_sec"`
	WarningDurationSec        int64    `json:"warning_duration_sec"`
	GraceDurationSec          int64    `json:"grace_duration_sec"`
	ObjectionDurationSec      int64    `json:"objection_duration_sec"`
	MaxPassiveStreakSec       int64    `json:"max_passive_streak_sec"`
	LastAliveUTC              string   `json:"last_alive_utc"`
	LastActiveCheckinUTC      string   `json:"last_active_checkin_utc"`
	StageEnteredUTC           string   `json:"stage_entered_utc"`
	NextDeadlineUTC           string   `json:"next_deadline_utc"`
	NextRecommendedCheckinUTC string   `json:"next_recommended_checkin_utc"`
	NextStrongCheckinDueUTC   string   `json:"next_strong_checkin_due_utc"`
	ServerTimeUTC             string   `json:"server_time_utc"`
	OwnerSignPubB64URL        string   `json:"owner_sign_pub_b64url"`
	PendingDirectiveCount     int64    `json:"pending_directive_count"`
}

type AgentDirective struct {
	ID             string          `json:"id"`
	StateEpoch     int64           `json:"state_epoch"`
	ReleaseID      string          `json:"release_id"`
	AgentID        string          `json:"agent_id"`
	Kind           string          `json:"kind"`
	AllowedActions []string        `json:"allowed_actions,omitempty"`
	Bundles        json.RawMessage `json:"bundles,omitempty"`
	BundleCount    int64           `json:"bundle_count"`
	Status         string          `json:"status"`
	ClaimToken     string          `json:"claim_token,omitempty"`
	LeaseUntilUTC  string          `json:"lease_until_utc"`
	AttemptCount   int64           `json:"attempt_count"`
	ResultSummary  json.RawMessage `json:"result_summary"`
	LastError      string          `json:"last_error"`
	CreatedUTC     string          `json:"created_utc"`
	UpdatedUTC     string          `json:"updated_utc"`
	CompletedUTC   string          `json:"completed_utc"`
}

type AgentWebhookDelivery struct {
	ID             string `json:"id"`
	StateEpoch     int64  `json:"state_epoch"`
	ReleaseID      string `json:"release_id"`
	AgentID        string `json:"agent_id"`
	DirectiveID    string `json:"directive_id"`
	EventType      string `json:"event_type"`
	TargetURL      string `json:"target_url"`
	Status         string `json:"status"`
	AttemptCount   int64  `json:"attempt_count"`
	NextRetryUTC   string `json:"next_retry_utc"`
	DeliveredUTC   string `json:"delivered_utc"`
	LastHTTPStatus int    `json:"last_http_status"`
	LastError      string `json:"last_error"`
	CreatedUTC     string `json:"created_utc"`
	UpdatedUTC     string `json:"updated_utc"`
}

type WebhookRequest struct {
	DeliveryID string
	EventType  string
	URL        string
	Secret     string
	Payload    []byte
	Timestamp  int64
}

type WebhookResult struct {
	HTTPStatus int
}

type WebhookDispatcher interface {
	Dispatch(ctx context.Context, req WebhookRequest) (*WebhookResult, error)
}

// SignWebhookPayload computes "sha256=<hex>" HMAC-SHA256 over "<timestamp>.<payload>".
func SignWebhookPayload(secret string, timestamp int64, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(fmt.Sprintf("%d.", timestamp)))
	mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyWebhookSignature validates X-Afterglow-Signature-256 in constant time.
func VerifyWebhookSignature(secret string, timestamp int64, payload []byte, gotHeader string) bool {
	if secret == "" || gotHeader == "" {
		return false
	}
	want := SignWebhookPayload(secret, timestamp, payload)
	return subtle.ConstantTimeCompare([]byte(want), []byte(gotHeader)) == 1
}

// ValidateWebhookURL strictly requires public https:// targets in production.
// Loopback / local HTTP targets are permitted ONLY when allowInsecure is explicitly enabled.
func ValidateWebhookURL(rawURL string, allowInsecure bool) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || u.User != nil {
		return ErrInvalidWebhookURL
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ErrInvalidWebhookURL
	}
	if ip := net.ParseIP(host); ip != nil {
		if isAlwaysBlockedMetadataIP(ip) {
			return ErrInvalidWebhookURL
		}
		if !allowInsecure && IsNonPublicIP(ip) {
			return ErrInvalidWebhookURL
		}
	}
	if !allowInsecure && (host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal")) {
		return ErrInvalidWebhookURL
	}
	switch scheme {
	case "https":
		return nil
	case "http":
		if allowInsecure {
			return nil
		}
		return ErrInvalidWebhookURL
	default:
		return ErrInvalidWebhookURL
	}
}

// HTTPWebhookDispatcher sends HMAC-SHA256 signed POST notifications with redirect disabled and dial-time SSRF guard.
type HTTPWebhookDispatcher struct {
	Client        *http.Client
	AllowInsecure bool
}

func NewHTTPWebhookDispatcher(allowInsecure bool) *HTTPWebhookDispatcher {
	baseDialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy: nil, // Ignore ambient proxy env to prevent SSRF/exfiltration redirection
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ipAddr := range ips {
				if isAlwaysBlockedMetadataIP(ipAddr.IP) {
					return nil, fmt.Errorf("webhook blocked metadata/link-local IP %s", ipAddr.IP.String())
				}
				if !allowInsecure && IsNonPublicIP(ipAddr.IP) {
					return nil, fmt.Errorf("webhook blocked non-public IP %s", ipAddr.IP.String())
				}
			}
			var lastErr error
			for _, ipAddr := range ips {
				conn, err := baseDialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = fmt.Errorf("webhook could not resolve host %s", host)
			}
			return nil, lastErr
		},
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}
	return &HTTPWebhookDispatcher{
		AllowInsecure: allowInsecure,
		Client: &http.Client{
			Timeout:   12 * time.Second,
			Transport: tr,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (d *HTTPWebhookDispatcher) Dispatch(ctx context.Context, req WebhookRequest) (*WebhookResult, error) {
	if err := ValidateWebhookURL(req.URL, d.AllowInsecure); err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, req.URL, bytes.NewReader(req.Payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "Afterglow-ControlPlane/0.2")
	httpReq.Header.Set("X-Afterglow-Event", req.EventType)
	httpReq.Header.Set("X-Afterglow-Delivery-ID", req.DeliveryID)
	httpReq.Header.Set("X-Afterglow-Timestamp", fmt.Sprintf("%d", req.Timestamp))
	if req.Secret != "" {
		httpReq.Header.Set("X-Afterglow-Signature-256", SignWebhookPayload(req.Secret, req.Timestamp, req.Payload))
	}
	resp, err := d.Client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxWebhookResponseDiscard))
	res := &WebhookResult{HTTPStatus: resp.StatusCode}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return res, fmt.Errorf("webhook endpoint returned HTTP %d", resp.StatusCode)
	}
	return res, nil
}

func (e *Engine) SetWebhookDispatcher(d WebhookDispatcher) {
	if d != nil {
		e.webhook = d
	}
}

// RegisterAgent registers a COMPANION or EXECUTOR agent endpoint and issues a one-time high-entropy bearer token.
func (e *Engine) RegisterAgent(ctx context.Context, p RegisterAgentParams, actorID string) (*RegisteredAgent, error) {
	label := strings.TrimSpace(p.Label)
	role := strings.ToUpper(strings.TrimSpace(p.Role))
	if label == "" || len(label) > 128 {
		return nil, ErrInvalidPolicyValue
	}
	if role != AgentRoleCompanion && role != AgentRoleExecutor {
		return nil, ErrInvalidPolicyValue
	}
	if p.TTL <= 0 {
		p.TTL = 365 * 24 * time.Hour
	}
	if p.TTL > 5*365*24*time.Hour {
		return nil, ErrInvalidPolicyValue
	}
	webhookURL := strings.TrimSpace(p.WebhookURL)
	if err := ValidateWebhookURL(webhookURL, p.AllowInsecureURL); err != nil {
		return nil, err
	}
	boundRcpt := strings.TrimSpace(p.BoundRecipientID)
	if role == AgentRoleCompanion && boundRcpt != "" {
		return nil, ErrAgentForbiddenRole
	}

	allowed, err := sanitizeAllowedActionsStrict(role, p.AllowedActions)
	if err != nil {
		return nil, err
	}
	allowedJSON, err := json.Marshal(allowed)
	if err != nil {
		return nil, err
	}

	rawTokBytes, err := agcrypto.RandomBytes(32)
	if err != nil {
		return nil, err
	}
	bearerToken := "agag_" + agcrypto.EncodeBase64URL(rawTokBytes)

	webhookSecret := ""
	if webhookURL != "" {
		secBytes, err := agcrypto.RandomBytes(32)
		if err != nil {
			return nil, err
		}
		webhookSecret = "agwh_" + agcrypto.EncodeBase64URL(secBytes)
	}

	id := uuid.NewString()
	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	expStr := now.Add(p.TTL).Format(store.TimeFormatUTC)

	err = e.store.WithTx(ctx, func(tx *sql.Tx) error {
		if boundRcpt != "" {
			var cnt int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM recipients WHERE id = ? AND status = 'ACTIVE' AND recipient_kind = 'AGENT'`, boundRcpt).Scan(&cnt); err != nil {
				return err
			}
			if cnt == 0 {
				return ErrRecipientNotActive
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO agent_endpoints (
				id, label, role, token_hash, bound_recipient_id, webhook_url, webhook_secret,
				allowed_actions_json, status, expires_utc, created_utc, updated_utc
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'ACTIVE', ?, ?, ?)
		`, id, label, role, HashToken("agent", bearerToken), boundRcpt, webhookURL, webhookSecret,
			string(allowedJSON), expStr, nowStr, nowStr); err != nil {
			return err
		}
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		_, err = store.AppendAuditTx(ctx, tx, ps.StateEpoch, "AGENT_REGISTERED", "OWNER", actorID, map[string]any{
			"agent_id":           id,
			"label":              label,
			"role":               role,
			"bound_recipient_id": boundRcpt,
			"allowed_actions":    allowed,
			"has_webhook":        webhookURL != "",
		}, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &RegisteredAgent{
		Endpoint: AgentEndpoint{
			ID:               id,
			Label:            label,
			Role:             role,
			BoundRecipientID: boundRcpt,
			WebhookURL:       webhookURL,
			HasWebhookSecret: webhookSecret != "",
			AllowedActions:   allowed,
			Status:           "ACTIVE",
			ExpiresUTC:       expStr,
			LastMetadata:     json.RawMessage(`{}`),
			CreatedUTC:       nowStr,
			UpdatedUTC:       nowStr,
		},
		BearerToken:   bearerToken,
		WebhookSecret: webhookSecret,
	}, nil
}

// sanitizeAllowedActionsStrict fails closed on unknown action names and defaults EXECUTOR to least-privilege
// (handover_package only; local_cleanup/web_backup/media_export require explicit opt-in).
func sanitizeAllowedActionsStrict(role string, in []string) ([]string, error) {
	validSet := map[string]bool{
		"pulse_read":       true,
		"tandem_reminder":  true,
		"handover_package": true,
		"web_backup":       true,
		"media_export":     true,
		"local_cleanup":    true,
		"agent_cli_task":   true,
	}
	if role == AgentRoleCompanion {
		validSet = map[string]bool{
			"pulse_read":      true,
			"tandem_reminder": true,
		}
	}
	if len(in) == 0 {
		if role == AgentRoleCompanion {
			return []string{"pulse_read", "tandem_reminder"}, nil
		}
		return []string{"pulse_read", "handover_package"}, nil
	}
	seen := make(map[string]bool)
	out := make([]string, 0, len(in))
	for _, raw := range in {
		a := strings.TrimSpace(strings.ToLower(raw))
		if a == "web_backup_snapshot" {
			a = "web_backup"
		}
		if !validSet[a] {
			return nil, fmt.Errorf("%w: unsupported action %q for role %s", ErrInvalidPolicyValue, raw, role)
		}
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out, nil
}

func agentAllowsBundleExecution(actions []string) bool {
	for _, a := range actions {
		switch a {
		case "handover_package", "web_backup", "media_export", "local_cleanup", "agent_cli_task":
			return true
		}
	}
	return false
}

func (e *Engine) ListAgents(ctx context.Context) ([]AgentEndpoint, error) {
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT id, label, role, bound_recipient_id, webhook_url, webhook_secret, allowed_actions_json,
		       status, expires_utc, last_seen_utc, last_ip_masked, last_metadata_json, revoked_utc, created_utc, updated_utc
		FROM agent_endpoints ORDER BY created_utc DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]AgentEndpoint, 0)
	for rows.Next() {
		var a AgentEndpoint
		var whSec, allowedRaw, metaRaw string
		if err := rows.Scan(
			&a.ID, &a.Label, &a.Role, &a.BoundRecipientID, &a.WebhookURL, &whSec, &allowedRaw,
			&a.Status, &a.ExpiresUTC, &a.LastSeenUTC, &a.LastIPMasked, &metaRaw, &a.RevokedUTC, &a.CreatedUTC, &a.UpdatedUTC,
		); err != nil {
			return nil, err
		}
		a.HasWebhookSecret = whSec != ""
		_ = json.Unmarshal([]byte(allowedRaw), &a.AllowedActions)
		if a.AllowedActions == nil {
			a.AllowedActions = []string{}
		}
		if metaRaw == "" {
			metaRaw = "{}"
		}
		a.LastMetadata = json.RawMessage(metaRaw)
		list = append(list, a)
	}
	return list, rows.Err()
}

// RevokeAgent revokes an agent and cancels ALL non-terminal directives (PENDING/CLAIMED/RUNNING)
// and ALL non-terminal webhooks (PENDING/FAILED_RETRYING/IN_FLIGHT).
func (e *Engine) RevokeAgent(ctx context.Context, agentID, actorID string) error {
	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	return e.store.WithTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE agent_endpoints
			SET status = 'REVOKED', revoked_utc = ?, updated_utc = ?
			WHERE id = ? AND status = 'ACTIVE'
		`, nowStr, nowStr, agentID)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff == 0 {
			return store.ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE agent_directives
			SET status = 'CANCELLED', claim_token = '', lease_until_utc = '', last_error = 'agent revoked', updated_utc = ?, completed_utc = ?
			WHERE agent_id = ? AND status IN ('PENDING','CLAIMED','RUNNING')
		`, nowStr, nowStr, agentID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE agent_webhook_deliveries
			SET status = 'CANCELLED', lease_until_utc = '', last_error = 'agent revoked', updated_utc = ?
			WHERE agent_id = ? AND status IN ('PENDING','FAILED_RETRYING','IN_FLIGHT')
		`, nowStr, agentID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE passive_tokens
			SET revoked_utc = ?
			WHERE agent_id = ? AND revoked_utc = ''
		`, nowStr, agentID); err != nil {
			return err
		}
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		_, err = store.AppendAuditTx(ctx, tx, ps.StateEpoch, "AGENT_REVOKED", "OWNER", actorID, map[string]any{
			"agent_id": agentID,
		}, now)
		return err
	})
}

// AuthenticateAgent validates an agag_ bearer token against active, unexpired agent_endpoints.
func (e *Engine) AuthenticateAgent(ctx context.Context, rawToken string) (*AgentEndpoint, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil, ErrAgentUnauthorized
	}
	var a AgentEndpoint
	var whSec, allowedRaw, metaRaw string
	err := e.store.DB().QueryRowContext(ctx, `
		SELECT id, label, role, bound_recipient_id, webhook_url, webhook_secret, allowed_actions_json,
		       status, expires_utc, last_seen_utc, last_ip_masked, last_metadata_json, revoked_utc, created_utc, updated_utc
		FROM agent_endpoints WHERE token_hash = ?
	`, HashToken("agent", rawToken)).Scan(
		&a.ID, &a.Label, &a.Role, &a.BoundRecipientID, &a.WebhookURL, &whSec, &allowedRaw,
		&a.Status, &a.ExpiresUTC, &a.LastSeenUTC, &a.LastIPMasked, &metaRaw, &a.RevokedUTC, &a.CreatedUTC, &a.UpdatedUTC,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentUnauthorized
	}
	if err != nil {
		return nil, err
	}
	now := e.clock.Now().UTC()
	exp, expErr := time.Parse(store.TimeFormatUTC, a.ExpiresUTC)
	if a.Status != "ACTIVE" || a.RevokedUTC != "" || expErr != nil || now.After(exp) {
		return nil, ErrAgentUnauthorized
	}
	a.HasWebhookSecret = whSec != ""
	_ = json.Unmarshal([]byte(allowedRaw), &a.AllowedActions)
	if metaRaw == "" {
		metaRaw = "{}"
	}
	a.LastMetadata = json.RawMessage(metaRaw)
	return &a, nil
}

// GetAgentPulseView returns read-only life-pulse summary for an authenticated agent and records agent liveness
// WITHOUT touching pulse_state.last_alive_utc (agents can never extend Owner liveness via read endpoints).
func (e *Engine) GetAgentPulseView(ctx context.Context, agent *AgentEndpoint, clientIPMasked string) (*AgentPulseView, error) {
	if agent == nil {
		return nil, ErrAgentUnauthorized
	}
	var view *AgentPulseView
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		now := e.clock.Now().UTC()
		nowStr := now.Format(store.TimeFormatUTC)
		if _, err := tx.ExecContext(ctx, `
			UPDATE agent_endpoints SET last_seen_utc = ?, last_ip_masked = ?, updated_utc = ? WHERE id = ?
		`, nowStr, clientIPMasked, nowStr, agent.ID); err != nil {
			return err
		}
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		var ownerPub string
		_ = tx.QueryRowContext(ctx, `SELECT owner_sign_pub_b64url FROM owner_profile WHERE id = 1`).Scan(&ownerPub)

		var pendingCount int64
		if agent.Role == AgentRoleExecutor && (ps.Status == StatusReleasing || ps.Status == StatusReleaseSubmitted) {
			_ = tx.QueryRowContext(ctx, `
				SELECT COUNT(1) FROM agent_directives
				WHERE agent_id = ?
				  AND (status = 'PENDING' OR (status IN ('CLAIMED','RUNNING') AND lease_until_utc <= ?))
			`, agent.ID, nowStr).Scan(&pendingCount)
		} else {
			_ = tx.QueryRowContext(ctx, `
				SELECT COUNT(1) FROM agent_directives
				WHERE agent_id = ? AND kind = 'DRY_RUN_TEST'
				  AND (status = 'PENDING' OR (status IN ('CLAIMED','RUNNING') AND lease_until_utc <= ?))
			`, agent.ID, nowStr).Scan(&pendingCount)
		}

		nextRec := ""
		nextStrongDue := ""
		if ps.LastActiveCheckinUTC != "" {
			if lastAct, parseErr := time.Parse(store.TimeFormatUTC, ps.LastActiveCheckinUTC); parseErr == nil {
				recInterval := defaultAgentReminderDays * 24 * time.Hour
				hbHalf := SafeDuration(ps.HeartbeatIntervalSec) / 2
				if hbHalf > 0 && hbHalf < recInterval {
					recInterval = hbHalf
				}
				recTime := lastAct.Add(recInterval).UTC()
				if ps.SnoozeUntilUTC != "" {
					if snoozeT, sErr := time.Parse(store.TimeFormatUTC, ps.SnoozeUntilUTC); sErr == nil && snoozeT.After(recTime) {
						recTime = snoozeT.UTC()
					}
				}
				nextRec = recTime.Format(store.TimeFormatUTC)
				if strongDur := SafeDuration(ps.MaxPassiveStreakSec); strongDur > 0 {
					strongTime := lastAct.Add(strongDur).UTC()
					if ps.SnoozeUntilUTC != "" {
						if snoozeT, sErr := time.Parse(store.TimeFormatUTC, ps.SnoozeUntilUTC); sErr == nil && snoozeT.After(now) && snoozeT.After(strongTime) {
							strongTime = snoozeT.UTC()
						}
					}
					nextStrongDue = strongTime.Format(store.TimeFormatUTC)
				}
			}
		}

		view = &AgentPulseView{
			AgentID:                   agent.ID,
			AgentLabel:                agent.Label,
			AgentRole:                 agent.Role,
			AllowedActions:            agent.AllowedActions,
			TokenExpiresUTC:           agent.ExpiresUTC,
			DeploymentMode:            ps.DeploymentMode,
			RuntimeProfile:            ps.RuntimeProfile,
			Status:                    ps.Status,
			StateEpoch:                ps.StateEpoch,
			HeartbeatIntervalSec:      ps.HeartbeatIntervalSec,
			WarningDurationSec:        ps.WarningDurationSec,
			GraceDurationSec:          ps.GraceDurationSec,
			ObjectionDurationSec:      ps.ObjectionDurationSec,
			MaxPassiveStreakSec:       ps.MaxPassiveStreakSec,
			LastAliveUTC:              ps.LastAliveUTC,
			LastActiveCheckinUTC:      ps.LastActiveCheckinUTC,
			StageEnteredUTC:           ps.StageEnteredUTC,
			NextDeadlineUTC:           NextDeadlineUTC(ps),
			NextRecommendedCheckinUTC: nextRec,
			NextStrongCheckinDueUTC:   nextStrongDue,
			ServerTimeUTC:             nowStr,
			OwnerSignPubB64URL:        ownerPub,
			PendingDirectiveCount:     pendingCount,
		}
		return nil
	})
	return view, err
}

// RecordAgentHeartbeat records companion/executor online metadata without extending Owner liveness.
func (e *Engine) RecordAgentHeartbeat(ctx context.Context, agent *AgentEndpoint, clientIPMasked string, metadata map[string]any) error {
	if agent == nil {
		return ErrAgentUnauthorized
	}
	merged := make(map[string]any, len(metadata)+5)
	for k, v := range metadata {
		merged[k] = v
	}
	// Preserve companion telemetry (readiness / tandem / passive_status) when a lightweight MCP heartbeat arrives.
	if clientName, _ := merged["client"].(string); clientName == "afterglow-mcp" && len(agent.LastMetadata) > 0 {
		var prevMeta map[string]any
		if json.Unmarshal(agent.LastMetadata, &prevMeta) == nil && len(prevMeta) > 0 {
			for _, k := range []string{"readiness", "tandem_ok", "tandem_action", "tandem_due", "passive_status"} {
				if _, exists := merged[k]; !exists {
					if prev, ok := prevMeta[k]; ok {
						merged[k] = prev
					}
				}
			}
		}
	}
	rawMeta, err := json.Marshal(merged)
	if err != nil {
		return ErrInvalidPolicyValue
	}
	if len(rawMeta) > maxAgentMetadataBytes {
		// Fall back to incoming metadata alone if merging exceeded cap; fail closed if incoming itself is too large.
		if metadata == nil {
			metadata = map[string]any{}
		}
		rawMeta, err = json.Marshal(metadata)
		if err != nil || len(rawMeta) > maxAgentMetadataBytes {
			return ErrInvalidPolicyValue
		}
	}
	nowStr := e.clock.Now().UTC().Format(store.TimeFormatUTC)
	_, err = e.store.DB().ExecContext(ctx, `
		UPDATE agent_endpoints
		SET last_seen_utc = ?, last_ip_masked = ?, last_metadata_json = ?, updated_utc = ?
		WHERE id = ? AND status = 'ACTIVE'
	`, nowStr, clientIPMasked, string(rawMeta), nowStr, agent.ID)
	return err
}

// enqueueAgentDirectivesOnReleaseTx creates ONE directive per active signed bundle (preventing 40 MiB response blowup!)
// for every ACTIVE, unexpired EXECUTOR agent, enforces allowed_actions, and reports uncovered AGENT recipients.
func (e *Engine) enqueueAgentDirectivesOnReleaseTx(ctx context.Context, tx *sql.Tx, releaseID string, epoch int64, now time.Time) (int, []string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, label, bound_recipient_id, webhook_url, allowed_actions_json, expires_utc
		FROM agent_endpoints
		WHERE role = 'EXECUTOR' AND status = 'ACTIVE'
		ORDER BY created_utc ASC
	`)
	if err != nil {
		return 0, nil, err
	}
	type execAgent struct {
		id, label, boundRecipientID, webhookURL, expiresUTC string
		allowedActions                                      []string
	}
	var agents []execAgent
	coveredRecipients := make(map[string]bool)
	for rows.Next() {
		var a execAgent
		var allowedRaw string
		if err := rows.Scan(&a.id, &a.label, &a.boundRecipientID, &a.webhookURL, &allowedRaw, &a.expiresUTC); err != nil {
			rows.Close()
			return 0, nil, err
		}
		if exp, parseErr := time.Parse(store.TimeFormatUTC, a.expiresUTC); parseErr != nil || now.After(exp) {
			continue
		}
		_ = json.Unmarshal([]byte(allowedRaw), &a.allowedActions)
		agents = append(agents, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}

	nowStr := now.Format(store.TimeFormatUTC)
	createdCount := 0
	for _, ag := range agents {
		type bundleItem struct {
			bundleID string
			rawJSON  json.RawMessage
		}
		var perBundle []bundleItem
		if ag.boundRecipientID != "" && agentAllowsBundleExecution(ag.allowedActions) {
			bRows, err := tx.QueryContext(ctx, `
				SELECT g.bundle_id, g.bundle_manifest_json, g.owner_signature_b64url
				FROM vault_item_grants g
				JOIN vault_items i ON i.id = g.item_id AND i.item_version = g.item_version AND i.status = 'ACTIVE'
				JOIN recipients r ON r.id = g.recipient_id AND r.status = 'ACTIVE'
				WHERE g.recipient_id = ? AND g.status = 'ACTIVE'
				ORDER BY g.created_utc ASC
			`, ag.boundRecipientID)
			if err != nil {
				return createdCount, nil, err
			}
			for bRows.Next() {
				var bid, mJSON, sig string
				if err := bRows.Scan(&bid, &mJSON, &sig); err != nil {
					bRows.Close()
					return createdCount, nil, err
				}
				perBundle = append(perBundle, bundleItem{
					bundleID: bid,
					rawJSON:  json.RawMessage(fmt.Sprintf(`{"manifest":%s,"owner_signature_b64url":%q}`, mJSON, sig)),
				})
			}
			bRows.Close()
			if err := bRows.Err(); err != nil {
				return createdCount, nil, err
			}
			coveredRecipients[ag.boundRecipientID] = true
		}

		firstDirID := ""
		if len(perBundle) > 0 {
			for _, b := range perBundle {
				dirIdem := computeAgentIdempotencyKey("directive-bundle:"+b.bundleID, epoch, releaseID, ag.id)
				var existingDirID string
				err = tx.QueryRowContext(ctx, `SELECT id FROM agent_directives WHERE idempotency_key = ?`, dirIdem).Scan(&existingDirID)
				if err == nil {
					if firstDirID == "" {
						firstDirID = existingDirID
					}
					continue
				}
				if !errors.Is(err, sql.ErrNoRows) {
					return createdCount, nil, err
				}
				arrBytes, err := json.Marshal([]json.RawMessage{b.rawJSON})
				if err != nil {
					return createdCount, nil, err
				}
				dirID := uuid.NewString()
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO agent_directives (
						id, idempotency_key, state_epoch, release_id, agent_id, kind,
						bundles_json, bundle_count, status, created_utc, updated_utc
					) VALUES (?, ?, ?, ?, ?, 'SIGNED_BUNDLES', ?, 1, 'PENDING', ?, ?)
				`, dirID, dirIdem, epoch, releaseID, ag.id, string(arrBytes), nowStr, nowStr); err != nil {
					return createdCount, nil, err
				}
				if firstDirID == "" {
					firstDirID = dirID
				}
				createdCount++
			}
		} else {
			dirIdem := computeAgentIdempotencyKey("directive-signal", epoch, releaseID, ag.id)
			var existingDirID string
			err = tx.QueryRowContext(ctx, `SELECT id FROM agent_directives WHERE idempotency_key = ?`, dirIdem).Scan(&existingDirID)
			if errors.Is(err, sql.ErrNoRows) {
				dirID := uuid.NewString()
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO agent_directives (
						id, idempotency_key, state_epoch, release_id, agent_id, kind,
						bundles_json, bundle_count, status, created_utc, updated_utc
					) VALUES (?, ?, ?, ?, ?, 'RELEASE_SIGNAL', '[]', 0, 'PENDING', ?, ?)
				`, dirID, dirIdem, epoch, releaseID, ag.id, nowStr, nowStr); err != nil {
					return createdCount, nil, err
				}
				firstDirID = dirID
				createdCount++
			} else if err != nil {
				return createdCount, nil, err
			} else {
				firstDirID = existingDirID
			}
		}

		if ag.webhookURL != "" && firstDirID != "" {
			whIdem := computeAgentIdempotencyKey("webhook", epoch, releaseID, ag.id)
			dirKind := "RELEASE_SIGNAL"
			if len(perBundle) > 0 {
				dirKind = "SIGNED_BUNDLES"
			}
			whPayload, err := json.Marshal(map[string]any{
				"event":          "release.directives_ready",
				"release_id":     releaseID,
				"state_epoch":    epoch,
				"agent_id":       ag.id,
				"directive_id":   firstDirID,
				"directive_kind": dirKind,
				"bundle_count":   len(perBundle),
				"claim_endpoint": "/api/v1/agent/directives/claim",
				"emitted_utc":    nowStr,
			})
			if err != nil {
				return createdCount, nil, err
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT OR IGNORE INTO agent_webhook_deliveries (
					id, idempotency_key, state_epoch, release_id, agent_id, directive_id,
					event_type, target_url, payload_json, status, next_retry_utc, created_utc, updated_utc
				) VALUES (?, ?, ?, ?, ?, ?, 'release.directives_ready', ?, ?, 'PENDING', ?, ?, ?)
			`, uuid.NewString(), whIdem, epoch, releaseID, ag.id, firstDirID, ag.webhookURL, string(whPayload), nowStr, nowStr, nowStr); err != nil {
				return createdCount, nil, err
			}
		}
	}

	// Detect any active AGENT recipient that has active grants but NO live bound EXECUTOR covering it!
	uRows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT r.id
		FROM recipients r
		JOIN vault_item_grants g ON g.recipient_id = r.id AND g.status = 'ACTIVE'
		JOIN vault_items i ON i.id = g.item_id AND i.item_version = g.item_version AND i.status = 'ACTIVE'
		WHERE r.status = 'ACTIVE' AND r.recipient_kind = 'AGENT'
	`)
	if err != nil {
		return createdCount, nil, err
	}
	var uncovered []string
	for uRows.Next() {
		var rid string
		if err := uRows.Scan(&rid); err == nil && !coveredRecipients[rid] {
			uncovered = append(uncovered, rid)
		}
	}
	uRows.Close()
	return createdCount, uncovered, uRows.Err()
}

func computeAgentIdempotencyKey(kind string, epoch int64, releaseID, agentID string) string {
	raw := agcrypto.LenPrefix(
		[]byte("afterglow-agent-idem-v1"),
		[]byte(kind),
		[]byte(fmt.Sprintf("%d", epoch)),
		[]byte(releaseID),
		[]byte(agentID),
	)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// TriggerAgentDryRun enqueues a harmless DRY_RUN_TEST self-check directive for an ACTIVE agent.
// It never mutates pulse_state and never attaches real encrypted vault bundles.
func (e *Engine) TriggerAgentDryRun(ctx context.Context, agentID, actorID string) (*AgentDirective, error) {
	var out *AgentDirective
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		now := e.clock.Now().UTC()
		nowStr := now.Format(store.TimeFormatUTC)
		var status, expStr, label, role string
		err := tx.QueryRowContext(ctx, `
			SELECT status, expires_utc, label, role FROM agent_endpoints WHERE id = ?
		`, agentID).Scan(&status, &expStr, &label, &role)
		if errors.Is(err, sql.ErrNoRows) {
			return store.ErrNotFound
		}
		if err != nil {
			return err
		}
		exp, expErr := time.Parse(store.TimeFormatUTC, expStr)
		if status != "ACTIVE" || expErr != nil || now.After(exp) {
			return store.ErrNotFound
		}
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		var pendingDry int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(1) FROM agent_directives
			WHERE agent_id = ? AND kind = 'DRY_RUN_TEST' AND status IN ('PENDING','CLAIMED','RUNNING')
		`, agentID).Scan(&pendingDry); err != nil {
			return err
		}
		if pendingDry >= 3 {
			return ErrDryRunQuotaExceeded
		}
		dirID := uuid.NewString()
		relID := "dry-run-" + dirID[:8]
		idem := computeAgentIdempotencyKey("dry-run:"+dirID, ps.StateEpoch, relID, agentID)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO agent_directives (
				id, idempotency_key, state_epoch, release_id, agent_id, kind,
				bundles_json, bundle_count, status, created_utc, updated_utc
			) VALUES (?, ?, ?, ?, ?, 'DRY_RUN_TEST', '[]', 0, 'PENDING', ?, ?)
		`, dirID, idem, ps.StateEpoch, relID, agentID, nowStr, nowStr); err != nil {
			return err
		}
		if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, "AGENT_DRY_RUN_TRIGGERED", "OWNER", actorID, map[string]any{
			"agent_id":     agentID,
			"agent_label":  label,
			"agent_role":   role,
			"directive_id": dirID,
		}, now); err != nil {
			return err
		}
		out = &AgentDirective{
			ID:            dirID,
			StateEpoch:    ps.StateEpoch,
			ReleaseID:     relID,
			AgentID:       agentID,
			Kind:          DirectiveKindDryRunTest,
			BundleCount:   0,
			Status:        DirectiveStatusPending,
			ResultSummary: json.RawMessage(`{}`),
			CreatedUTC:    nowStr,
			UpdatedUTC:    nowStr,
		}
		return nil
	})
	return out, err
}

// ClaimAgentDirectives atomically leases PENDING (or expired-lease) directives.
// Pre-mortem hard gate: real post-mortem directives (SIGNED_BUNDLES / RELEASE_SIGNAL) can ONLY be claimed
// by an EXECUTOR when pulse_state is RELEASING or RELEASE_SUBMITTED.
// While alive, only Owner-triggered DRY_RUN_TEST connectivity self-check directives may be claimed.
func (e *Engine) ClaimAgentDirectives(ctx context.Context, agent *AgentEndpoint, limit int) ([]AgentDirective, Status, error) {
	if agent == nil {
		return nil, StatusUninitialized, ErrAgentUnauthorized
	}
	if limit <= 0 {
		limit = 1 // Default 1 directive per claim so large encrypted bundles never exceed HTTP response limits
	}
	if limit > maxDirectiveClaimLimit {
		limit = maxDirectiveClaimLimit
	}

	claimed := make([]AgentDirective, 0)
	var pulseStatus Status
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		now := e.clock.Now().UTC()
		nowStr := now.Format(store.TimeFormatUTC)

		const maxDirectiveAttempts = 96
		ceilingCutoff := now.Add(-maxTotalDirectiveLease).Format(store.TimeFormatUTC)
		// Auto-fail any expired-lease directives that exhausted max attempts OR exceeded the 2h absolute directive lease ceiling.
		var exhaustedCount int64
		_ = tx.QueryRowContext(ctx, `
			SELECT COUNT(1) FROM agent_directives
			WHERE agent_id = ? AND kind IN ('SIGNED_BUNDLES','RELEASE_SIGNAL')
			  AND (
			      (attempt_count >= ? AND (status = 'PENDING' OR (status IN ('CLAIMED','RUNNING') AND lease_until_utc <= ?)))
			      OR (lease_started_utc != '' AND lease_started_utc <= ? AND status IN ('PENDING','CLAIMED','RUNNING'))
			  )
		`, agent.ID, maxDirectiveAttempts, nowStr, ceilingCutoff).Scan(&exhaustedCount)
		if _, err := tx.ExecContext(ctx, `
			UPDATE agent_directives
			SET status = 'FAILED', claim_token = '', lease_until_utc = '',
			    last_error = CASE
			        WHEN lease_started_utc != '' AND lease_started_utc <= ? THEN 'absolute lease ceiling exceeded'
			        ELSE 'max attempts exhausted'
			    END,
			    completed_utc = ?, updated_utc = ?
			WHERE agent_id = ?
			  AND (
			      (attempt_count >= ? AND (status = 'PENDING' OR (status IN ('CLAIMED','RUNNING') AND lease_until_utc <= ?)))
			      OR (lease_started_utc != '' AND lease_started_utc <= ? AND status IN ('PENDING','CLAIMED','RUNNING'))
			  )
		`, ceilingCutoff, nowStr, nowStr, agent.ID, maxDirectiveAttempts, nowStr, ceilingCutoff); err != nil {
			return err
		}
		if exhaustedCount > 0 {
			if ownerEmail, _, oErr := loadOwnerEmailTx(ctx, tx); oErr == nil && ownerEmail != "" {
				_, _, _ = enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
					StateEpoch:      ps.StateEpoch,
					TargetID:        "agent-dir-failed-" + agent.ID,
					NotificationSeq: 1,
					Kind:            "HEALTH_ALERT",
					TargetEmail:     ownerEmail,
					Subject:         "[AfterGlow 告警] 本机 Agent 执行器指令重试耗尽失败",
					BodyText:        "部分死后 Agent 指令因多次执行失败或超时已置为 FAILED，需要人工介入核查。",
					Now:             now,
				})
			}
		}

		pulseStatus = ps.Status
		isPostMortem := ps.Status == StatusReleasing || ps.Status == StatusReleaseSubmitted
		if agent.Role != AgentRoleExecutor {
			var dryCnt int
			if err := tx.QueryRowContext(ctx, `
				SELECT COUNT(1) FROM agent_directives
				WHERE agent_id = ? AND kind = 'DRY_RUN_TEST' AND attempt_count < ?
				  AND (status = 'PENDING' OR (status IN ('CLAIMED','RUNNING') AND lease_until_utc <= ?))
			`, agent.ID, maxDirectiveAttempts, nowStr).Scan(&dryCnt); err != nil {
				return err
			}
			if dryCnt == 0 {
				return ErrAgentForbiddenRole
			}
		}

		// Re-check agent is still ACTIVE & unexpired inside the claim transaction.
		var agStatus, agExp, allowedRaw string
		if err := tx.QueryRowContext(ctx, `SELECT status, expires_utc, allowed_actions_json FROM agent_endpoints WHERE id = ?`, agent.ID).Scan(&agStatus, &agExp, &allowedRaw); err != nil {
			return ErrAgentUnauthorized
		}
		if exp, pErr := time.Parse(store.TimeFormatUTC, agExp); agStatus != "ACTIVE" || pErr != nil || now.After(exp) {
			return ErrAgentUnauthorized
		}
		var allowedActions []string
		if allowedRaw != "" {
			if err := json.Unmarshal([]byte(allowedRaw), &allowedActions); err != nil {
				return err
			}
		}

		query := `
			SELECT id, state_epoch, release_id, agent_id, kind, bundles_json, bundle_count,
			       attempt_count, result_summary_json, last_error, created_utc
			FROM agent_directives
			WHERE agent_id = ?
			  AND kind = 'DRY_RUN_TEST'
			  AND attempt_count < ?
			  AND (status = 'PENDING' OR (status IN ('CLAIMED','RUNNING') AND lease_until_utc <= ?))
			ORDER BY created_utc ASC
			LIMIT ?
		`
		if isPostMortem && agent.Role == AgentRoleExecutor {
			query = `
				SELECT id, state_epoch, release_id, agent_id, kind, bundles_json, bundle_count,
				       attempt_count, result_summary_json, last_error, created_utc
				FROM agent_directives
				WHERE agent_id = ?
				  AND attempt_count < ?
				  AND (status = 'PENDING' OR (status IN ('CLAIMED','RUNNING') AND lease_until_utc <= ?))
				ORDER BY created_utc ASC
				LIMIT ?
			`
		}
		rows, err := tx.QueryContext(ctx, query, agent.ID, maxDirectiveAttempts, nowStr, limit)
		if err != nil {
			return err
		}
		type cand struct {
			d          AgentDirective
			bundlesRaw string
			summaryRaw string
		}
		var cands []cand
		for rows.Next() {
			var c cand
			if err := rows.Scan(
				&c.d.ID, &c.d.StateEpoch, &c.d.ReleaseID, &c.d.AgentID, &c.d.Kind, &c.bundlesRaw, &c.d.BundleCount,
				&c.d.AttemptCount, &c.summaryRaw, &c.d.LastError, &c.d.CreatedUTC,
			); err != nil {
				rows.Close()
				return err
			}
			cands = append(cands, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		for _, c := range cands {
			tokBytes, err := agcrypto.RandomBytes(24)
			if err != nil {
				return err
			}
			claimTok := "agclm_" + agcrypto.EncodeBase64URL(tokBytes)
			// Never reset lease_started_utc across re-claims or RETRY deferrals, and cap lease_until_utc at lease_started_utc + 2h.
			var existingLeaseStart string
			_ = tx.QueryRowContext(ctx, `SELECT lease_started_utc FROM agent_directives WHERE id = ?`, c.d.ID).Scan(&existingLeaseStart)
			effStart := now
			if existingLeaseStart != "" {
				parsedStart, pErr := time.Parse(store.TimeFormatUTC, existingLeaseStart)
				if pErr != nil || parsedStart.After(now.Add(clockBackwardTolerance)) {
					continue
				}
				effStart = parsedStart
			}
			hardDeadline := effStart.Add(maxTotalDirectiveLease)
			if !now.Before(hardDeadline) {
				continue
			}
			effLeaseUntil := now.Add(directiveLeaseDuration)
			if effLeaseUntil.After(hardDeadline) {
				effLeaseUntil = hardDeadline
			}
			effLeaseUntilStr := effLeaseUntil.Format(store.TimeFormatUTC)
			res, err := tx.ExecContext(ctx, `
				UPDATE agent_directives
				SET status = 'CLAIMED', claim_token = ?,
				    lease_started_utc = CASE WHEN lease_started_utc = '' THEN ? ELSE lease_started_utc END,
				    lease_until_utc = ?,
				    attempt_count = attempt_count + 1, updated_utc = ?
				WHERE id = ? AND agent_id = ?
				  AND (status = 'PENDING' OR (status IN ('CLAIMED','RUNNING') AND lease_until_utc <= ?))
			`, claimTok, nowStr, effLeaseUntilStr, nowStr, c.d.ID, agent.ID, nowStr)
			if err != nil {
				return err
			}
			if aff, _ := res.RowsAffected(); aff != 1 {
				continue
			}
			c.d.Status = DirectiveStatusClaimed
			c.d.AllowedActions = allowedActions
			c.d.ClaimToken = claimTok
			c.d.LeaseUntilUTC = effLeaseUntilStr
			c.d.AttemptCount++
			c.d.UpdatedUTC = nowStr
			if c.bundlesRaw == "" {
				c.bundlesRaw = "[]"
			}
			if c.summaryRaw == "" {
				c.summaryRaw = "{}"
			}
			c.d.Bundles = json.RawMessage(c.bundlesRaw)
			c.d.ResultSummary = json.RawMessage(c.summaryRaw)

			if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, "AGENT_DIRECTIVE_CLAIMED", "AGENT", agent.ID, map[string]any{
				"directive_id":  c.d.ID,
				"release_id":    c.d.ReleaseID,
				"attempt_count": c.d.AttemptCount,
			}, now); err != nil {
				return err
			}
			claimed = append(claimed, c.d)
		}
		return nil
	})
	return claimed, pulseStatus, err
}

// ReportAgentDirective records execution progress (RUNNING), transient retry deferral (RETRY -> PENDING),
// or terminal outcome (SUCCEEDED / FAILED) with strict lease expiry, active agent check, and claim_token fencing.
// Never echoes Bundles back to prevent response memory amplification.
func (e *Engine) ReportAgentDirective(
	ctx context.Context,
	agent *AgentEndpoint,
	directiveID, claimToken, newStatus string,
	summary map[string]any,
	errMsg string,
) (*AgentDirective, error) {
	if agent == nil {
		return nil, ErrAgentUnauthorized
	}
	newStatus = strings.ToUpper(strings.TrimSpace(newStatus))
	if newStatus != DirectiveStatusRunning && newStatus != DirectiveStatusSucceeded && newStatus != DirectiveStatusFailed && newStatus != DirectiveStatusRetry {
		return nil, ErrInvalidPolicyValue
	}
	if summary == nil {
		summary = map[string]any{}
	}
	summaryBytes, err := json.Marshal(summary)
	if err != nil {
		return nil, ErrInvalidPolicyValue
	}
	if len(summaryBytes) > maxDirectiveSummaryBytes {
		summaryBytes = []byte(fmt.Sprintf(`{"_truncated":true,"_original_bytes":%d}`, len(summaryBytes)))
	}
	errMsg = truncateUTF8Bytes(strings.TrimSpace(errMsg), MaxTextNoteBytes)

	var out *AgentDirective
	err = e.store.WithTx(ctx, func(tx *sql.Tx) error {
		now := e.clock.Now().UTC()
		nowStr := now.Format(store.TimeFormatUTC)

		// Re-verify agent is still ACTIVE & unexpired inside transaction.
		var agStatus, agExp string
		if err := tx.QueryRowContext(ctx, `SELECT status, expires_utc FROM agent_endpoints WHERE id = ?`, agent.ID).Scan(&agStatus, &agExp); err != nil {
			return ErrAgentUnauthorized
		}
		if exp, pErr := time.Parse(store.TimeFormatUTC, agExp); agStatus != "ACTIVE" || pErr != nil || now.After(exp) {
			return ErrAgentUnauthorized
		}

		var curStatus, curClaimTok, curLeaseStarted, curLeaseUntil, createdUTC, releaseID, kind string
		var stateEpoch, bundleCount, attemptCount int64
		err := tx.QueryRowContext(ctx, `
			SELECT status, claim_token, lease_started_utc, lease_until_utc, state_epoch, release_id, kind, bundle_count, attempt_count, created_utc
			FROM agent_directives WHERE id = ? AND agent_id = ?
		`, directiveID, agent.ID).Scan(
			&curStatus, &curClaimTok, &curLeaseStarted, &curLeaseUntil, &stateEpoch, &releaseID, &kind, &bundleCount, &attemptCount, &createdUTC,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrDirectiveNotFound
		}
		if err != nil {
			return err
		}
		if agent.Role != AgentRoleExecutor && kind != DirectiveKindDryRunTest {
			return ErrAgentForbiddenRole
		}
		// Only CLAIMED or RUNNING directives can accept reports; SUCCEEDED/FAILED/CANCELLED are strictly terminal.
		if curStatus != DirectiveStatusClaimed && curStatus != DirectiveStatusRunning {
			return ErrDirectiveLeaseDenied
		}
		if curClaimTok == "" || subtle.ConstantTimeCompare([]byte(curClaimTok), []byte(strings.TrimSpace(claimToken))) != 1 {
			return ErrDirectiveLeaseDenied
		}
		// Enforce lease freshness (aligned with SQL lease_until_utc <= now) and unbreakable absolute ceiling.
		if curLeaseUntil == "" || curLeaseStarted == "" {
			return ErrDirectiveLeaseDenied
		}
		leaseExp, leaseErr := time.Parse(store.TimeFormatUTC, curLeaseUntil)
		if leaseErr != nil || !now.Before(leaseExp) {
			return ErrDirectiveLeaseDenied
		}
		leaseStart, lsErr := time.Parse(store.TimeFormatUTC, curLeaseStarted)
		if lsErr != nil || leaseStart.After(now.Add(clockBackwardTolerance)) {
			return ErrDirectiveLeaseDenied
		}
		hardDeadline := leaseStart.Add(maxTotalDirectiveLease)
		if !now.Before(hardDeadline) {
			return ErrDirectiveLeaseDenied
		}

		storedStatus := newStatus
		nextClaimTok := curClaimTok
		leaseUntil := ""
		completedUTC := ""
		auditType := "AGENT_DIRECTIVE_REPORTED"

		switch newStatus {
		case DirectiveStatusRunning:
			nextLease := now.Add(directiveLeaseDuration)
			if nextLease.After(hardDeadline) {
				nextLease = hardDeadline
			}
			leaseUntil = nextLease.Format(store.TimeFormatUTC)
		case DirectiveStatusRetry:
			storedStatus = DirectiveStatusPending
			nextClaimTok = ""
			leaseUntil = ""
			auditType = "AGENT_DIRECTIVE_DEFERRED"
		case DirectiveStatusSucceeded, DirectiveStatusFailed:
			nextClaimTok = ""
			leaseUntil = ""
			completedUTC = nowStr
		}

		res, err := tx.ExecContext(ctx, `
			UPDATE agent_directives
			SET status = ?, claim_token = ?, lease_until_utc = ?, result_summary_json = ?, last_error = ?,
			    updated_utc = ?, completed_utc = ?
			WHERE id = ? AND agent_id = ? AND claim_token = ? AND status IN ('CLAIMED','RUNNING')
		`, storedStatus, nextClaimTok, leaseUntil, string(summaryBytes), errMsg, nowStr, completedUTC, directiveID, agent.ID, curClaimTok)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff != 1 {
			return ErrDirectiveLeaseDenied
		}

		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, auditType, "AGENT", agent.ID, map[string]any{
			"directive_id": directiveID,
			"release_id":   releaseID,
			"status":       storedStatus,
			"has_error":    errMsg != "",
		}, now); err != nil {
			return err
		}
		out = &AgentDirective{
			ID:            directiveID,
			StateEpoch:    stateEpoch,
			ReleaseID:     releaseID,
			AgentID:       agent.ID,
			Kind:          kind,
			BundleCount:   bundleCount,
			Status:        storedStatus,
			LeaseUntilUTC: leaseUntil,
			AttemptCount:  attemptCount,
			ResultSummary: json.RawMessage(summaryBytes),
			LastError:     errMsg,
			CreatedUTC:    createdUTC,
			UpdatedUTC:    nowStr,
			CompletedUTC:  completedUTC,
		}
		return nil
	})
	return out, err
}

func (e *Engine) ListAgentDirectives(ctx context.Context) ([]AgentDirective, error) {
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT id, state_epoch, release_id, agent_id, kind, bundle_count, status,
		       lease_until_utc, attempt_count, result_summary_json, last_error, created_utc, updated_utc, completed_utc
		FROM agent_directives ORDER BY created_utc DESC LIMIT 100
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]AgentDirective, 0)
	for rows.Next() {
		var d AgentDirective
		var sumRaw string
		if err := rows.Scan(
			&d.ID, &d.StateEpoch, &d.ReleaseID, &d.AgentID, &d.Kind, &d.BundleCount, &d.Status,
			&d.LeaseUntilUTC, &d.AttemptCount, &sumRaw, &d.LastError, &d.CreatedUTC, &d.UpdatedUTC, &d.CompletedUTC,
		); err != nil {
			return nil, err
		}
		if sumRaw == "" {
			sumRaw = "{}"
		}
		d.ResultSummary = json.RawMessage(sumRaw)
		list = append(list, d)
	}
	return list, rows.Err()
}

func (e *Engine) ListAgentWebhooks(ctx context.Context) ([]AgentWebhookDelivery, error) {
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT id, state_epoch, release_id, agent_id, directive_id, event_type, target_url,
		       status, attempt_count, next_retry_utc, delivered_utc, last_http_status, last_error, created_utc, updated_utc
		FROM agent_webhook_deliveries ORDER BY created_utc DESC LIMIT 100
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]AgentWebhookDelivery, 0)
	for rows.Next() {
		var w AgentWebhookDelivery
		if err := rows.Scan(
			&w.ID, &w.StateEpoch, &w.ReleaseID, &w.AgentID, &w.DirectiveID, &w.EventType, &w.TargetURL,
			&w.Status, &w.AttemptCount, &w.NextRetryUTC, &w.DeliveredUTC, &w.LastHTTPStatus, &w.LastError, &w.CreatedUTC, &w.UpdatedUTC,
		); err != nil {
			return nil, err
		}
		list = append(list, w)
	}
	return list, rows.Err()
}

type claimedWebhook struct {
	id, agentID, directiveID, eventType, targetURL, secret, payloadJSON, createdUTC string
	stateEpoch, attempts                                                            int64
}

// ProcessAgentWebhooksOnce dispatches due post-mortem agent webhooks outside DB transactions using lease ownership.
func (e *Engine) ProcessAgentWebhooksOnce(ctx context.Context) (processed int, err error) {
	if e.webhook == nil {
		return 0, nil
	}
	workerID := "wh-" + uuid.NewString()
	for i := 0; i < 8; i++ {
		if ctx.Err() != nil {
			break
		}
		now := e.clock.Now().UTC()
		nowStr := now.Format(store.TimeFormatUTC)
		leaseUntil := now.Add(webhookLeaseDuration).Format(store.TimeFormatUTC)

		var claimed *claimedWebhook
		claimErr := e.store.WithTx(ctx, func(tx *sql.Tx) error {
			var row struct {
				id, agentID, directiveID, eventType, targetURL, payloadJSON, createdUTC string
				stateEpoch, attempts                                                    int64
			}
			err := tx.QueryRowContext(ctx, `
				SELECT id, state_epoch, agent_id, directive_id, event_type, target_url, payload_json, attempt_count, created_utc
				FROM agent_webhook_deliveries
				WHERE (status IN ('PENDING','FAILED_RETRYING') AND next_retry_utc <= ?)
				   OR (status = 'IN_FLIGHT' AND lease_until_utc <= ?)
				ORDER BY created_utc ASC
				LIMIT 1
			`, nowStr, nowStr).Scan(
				&row.id, &row.stateEpoch, &row.agentID, &row.directiveID, &row.eventType,
				&row.targetURL, &row.payloadJSON, &row.attempts, &row.createdUTC,
			)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}

			var agentStatus, agentExp, whSecret, currentURL string
			err = tx.QueryRowContext(ctx, `SELECT status, expires_utc, webhook_secret, webhook_url FROM agent_endpoints WHERE id = ?`, row.agentID).Scan(&agentStatus, &agentExp, &whSecret, &currentURL)
			expTime, expErr := time.Parse(store.TimeFormatUTC, agentExp)
			if err != nil || agentStatus != "ACTIVE" || expErr != nil || now.After(expTime) || currentURL != row.targetURL {
				if _, uErr := tx.ExecContext(ctx, `
					UPDATE agent_webhook_deliveries SET status = 'CANCELLED', lease_until_utc = '', last_error = 'agent inactive, expired, or webhook_url changed at dispatch', updated_utc = ? WHERE id = ?
				`, nowStr, row.id); uErr != nil {
					return uErr
				}
				return nil
			}

			res, err := tx.ExecContext(ctx, `
				UPDATE agent_webhook_deliveries
				SET status = 'IN_FLIGHT', worker_id = ?, lease_until_utc = ?, updated_utc = ?
				WHERE id = ? AND (status IN ('PENDING','FAILED_RETRYING') OR (status = 'IN_FLIGHT' AND lease_until_utc <= ?))
			`, workerID, leaseUntil, nowStr, row.id, nowStr)
			if err != nil {
				return err
			}
			if aff, _ := res.RowsAffected(); aff != 1 {
				return nil
			}
			claimed = &claimedWebhook{
				id:          row.id,
				agentID:     row.agentID,
				directiveID: row.directiveID,
				eventType:   row.eventType,
				targetURL:   row.targetURL,
				secret:      whSecret,
				payloadJSON: row.payloadJSON,
				createdUTC:  row.createdUTC,
				stateEpoch:  row.stateEpoch,
				attempts:    row.attempts,
			}
			return nil
		})
		if claimErr != nil {
			return processed, claimErr
		}
		if claimed == nil {
			break
		}

		res, sendErr := e.webhook.Dispatch(ctx, WebhookRequest{
			DeliveryID: claimed.id,
			EventType:  claimed.eventType,
			URL:        claimed.targetURL,
			Secret:     claimed.secret,
			Payload:    []byte(claimed.payloadJSON),
			Timestamp:  now.Unix(),
		})
		processed++

		finishNow := e.clock.Now().UTC()
		finishStr := finishNow.Format(store.TimeFormatUTC)
		httpStatus := 0
		if res != nil {
			httpStatus = res.HTTPStatus
		}

		dbCtx, dbCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		txErr := e.store.WithTx(dbCtx, func(tx *sql.Tx) error {
			var curStatus, curWorker string
			if err := tx.QueryRowContext(dbCtx, `SELECT status, worker_id FROM agent_webhook_deliveries WHERE id = ?`, claimed.id).Scan(&curStatus, &curWorker); err != nil {
				return err
			}
			if curStatus == WebhookStatusCancelled || curWorker != workerID {
				return nil
			}
			if sendErr == nil {
				upd, err := tx.ExecContext(dbCtx, `
					UPDATE agent_webhook_deliveries
					SET status = 'DELIVERED', attempt_count = attempt_count + 1, delivered_utc = ?,
					    lease_until_utc = '', last_http_status = ?, last_error = '', updated_utc = ?
					WHERE id = ? AND status = 'IN_FLIGHT' AND worker_id = ?
				`, finishStr, httpStatus, finishStr, claimed.id, workerID)
				if err != nil {
					return err
				}
				if aff, _ := upd.RowsAffected(); aff != 1 {
					return nil
				}
				_, err = store.AppendAuditTx(dbCtx, tx, claimed.stateEpoch, "AGENT_WEBHOOK_DELIVERED", "SYSTEM", workerID, map[string]any{
					"delivery_id":  claimed.id,
					"agent_id":     claimed.agentID,
					"directive_id": claimed.directiveID,
					"http_status":  httpStatus,
				}, finishNow)
				return err
			}

			createdAt, parseErr := time.Parse(store.TimeFormatUTC, claimed.createdUTC)
			nextStatus := WebhookStatusFailedRetrying
			idx := int(claimed.attempts)
			if idx >= len(retryBackoffSchedule) {
				idx = len(retryBackoffSchedule) - 1
			}
			nextRetry := finishNow.Add(retryBackoffSchedule[idx])
			if parseErr == nil && finishNow.Sub(createdAt) >= maxWebhookRetryWindow {
				nextStatus = WebhookStatusDeadLetter
			}
			errText := truncateUTF8Bytes(sendErr.Error(), MaxTextNoteBytes)
			upd, err := tx.ExecContext(dbCtx, `
				UPDATE agent_webhook_deliveries
				SET status = ?, attempt_count = attempt_count + 1, next_retry_utc = ?,
				    lease_until_utc = '', last_http_status = ?, last_error = ?, updated_utc = ?
				WHERE id = ? AND status = 'IN_FLIGHT' AND worker_id = ?
			`, nextStatus, nextRetry.Format(store.TimeFormatUTC), httpStatus, errText, finishStr, claimed.id, workerID)
			if err != nil {
				return err
			}
			if aff, _ := upd.RowsAffected(); aff != 1 {
				return nil
			}
			_, err = store.AppendAuditTx(dbCtx, tx, claimed.stateEpoch, "AGENT_WEBHOOK_FAILED", "SYSTEM", workerID, map[string]any{
				"delivery_id":   claimed.id,
				"agent_id":      claimed.agentID,
				"next_status":   nextStatus,
				"attempt_count": claimed.attempts + 1,
				"http_status":   httpStatus,
			}, finishNow)
			return err
		})
		dbCancel()
		if txErr != nil {
			return processed, txErr
		}
	}
	return processed, nil
}
