package server

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/store"
)

const AppVersion = "0.3.4"

// AdjustableClock supports optional debug time-offset shifts so users can safely test the full
// multi-week life-pulse workflow inside the web workbench when DebugMode is enabled.
type AdjustableClock struct {
	mu     sync.RWMutex
	offset time.Duration
}

func NewAdjustableClock() *AdjustableClock { return &AdjustableClock{} }

func (c *AdjustableClock) Now() time.Time {
	c.mu.RLock()
	off := c.offset
	c.mu.RUnlock()
	return time.Now().UTC().Add(off)
}

func (c *AdjustableClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.offset += d
	c.mu.Unlock()
}

func (c *AdjustableClock) Reset() {
	c.mu.Lock()
	c.offset = 0
	c.mu.Unlock()
}

func (c *AdjustableClock) OffsetSeconds() int64 {
	c.mu.RLock()
	off := c.offset
	c.mu.RUnlock()
	return int64(off.Seconds())
}

type Config struct {
	// WakeOutbox nudges the single dispatcher after a commit. It must not block.
	WakeOutbox            func()
	BootstrapToken        string
	DebugMode             bool
	TrustProxy            bool
	AllowInsecureWebhooks bool
	WebAuthnRPID          string
	WebAuthnOrigin        string
	PublicBaseURL         string
	MaintainerWeChat      string
	StaticFS              fs.FS
	AdjustableClk         *AdjustableClock
}

type Server struct {
	staticAssets          map[string]staticAsset
	store                 *store.Store
	engine                *engine.Engine
	cfg                   Config
	bootstrapMu           sync.Mutex
	bootstrapToken        string
	authLimiter           *ipRateLimiter
	passkeyPubLimiter     *ipRateLimiter
	verifyLimiter         *ipRateLimiter
	passiveLimiter        *ipRateLimiter
	killSwitchLimiter     *ipRateLimiter
	quickCheckinLimiter   *ipRateLimiter
	passkeyCheckinLimiter *ipRateLimiter
	publicLimiter         *ipRateLimiter
	agentLimiter          *ipRateLimiter
	mux                   *http.ServeMux
}

func New(st *store.Store, eng *engine.Engine, cfg Config) *Server {
	s := &Server{
		staticAssets:          prepareAssets(cfg.StaticFS),
		store:                 st,
		engine:                eng,
		cfg:                   cfg,
		bootstrapToken:        cfg.BootstrapToken,
		authLimiter:           newIPRateLimiter(15, 300, 5*time.Minute),
		passkeyPubLimiter:     newIPRateLimiter(20, 300, 5*time.Minute),  // Isolated from auth/verify so unauth Passkey probes cannot starve login or witness veto
		verifyLimiter:         newIPRateLimiter(20, 1200, 5*time.Minute), // Isolated high-ceiling bucket for witness inspect/submit/veto & executor actions
		passiveLimiter:        newIPRateLimiter(60, 1200, 5*time.Minute), // Isolated from public memorial traffic so passive keepalive is never starved
		killSwitchLimiter:     newIPRateLimiter(30, 3000, 5*time.Minute), // Isolated with high global ceiling so kill-switch is never starved by external probes
		quickCheckinLimiter:   newIPRateLimiter(40, 2000, 5*time.Minute), // Isolated from public memorial traffic so owner quick-checkin is never starved
		passkeyCheckinLimiter: newIPRateLimiter(30, 300, 5*time.Minute),  // Isolated from kill-switch so public probes cannot exhaust kill-switch quota
		publicLimiter:         newIPRateLimiter(40, 400, 5*time.Minute),
		agentLimiter:          newIPRateLimiter(120, 1200, 5*time.Minute),
		mux:                   http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return securityHeadersMiddleware(s.cfg.TrustProxy, s.mux)
}

func (s *Server) registerRoutes() {
	// Lightweight non-rate-limited zero-DB liveness probe for Docker HEALTHCHECK
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"status":"alive"}`))
	})
	// Readiness probe: fails closed (503) if DB is unreadable or state machine froze into PAUSED_ANOMALY.
	s.mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ps, err := s.engine.GetPulseState(r.Context())
		if err != nil {
			writeErr(w, http.StatusServiceUnavailable, "DB_UNREADY", "状态存储不可用")
			return
		}
		if ps.Status == engine.StatusPausedAnomaly {
			writeErr(w, http.StatusServiceUnavailable, "PAUSED_ANOMALY", "服务当前未就绪")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ready": true})
	})

	// Public system & authentication endpoints
	s.mux.HandleFunc("GET /api/v1/system/bootstrap", s.handleBootstrap)
	s.mux.HandleFunc("POST /api/v1/auth/setup", s.handleSetup)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.requireAuth(s.handleLogout))
	s.mux.HandleFunc("GET /api/v1/auth/me", s.requireAuth(s.handleMe))
	s.mux.HandleFunc("GET /api/v1/auth/sessions", s.requireAuth(s.handleListSessions))
	s.mux.HandleFunc("DELETE /api/v1/auth/sessions/{id}", s.requireFreshAuth(s.handleRevokeSession))
	s.mux.HandleFunc("POST /api/v1/auth/sessions/revoke-all", s.requireFreshAuth(s.handleRevokeAllSessions))
	s.mux.HandleFunc("POST /api/v1/auth/reauth", s.requireAuth(s.handleReauth))
	s.mux.HandleFunc("PATCH /api/v1/auth/security-policy", s.requireFreshAuth(s.handleUpdateSecurityPolicy))
	s.mux.HandleFunc("POST /api/v1/auth/recover/challenge", s.handleRecoverChallenge)
	s.mux.HandleFunc("POST /api/v1/auth/recover/complete", s.handleRecoverComplete)

	// WebAuthn Passkey authentication, PRF vault unlock, and one-tap biometric check-in
	// Passkey mutations require fresh auth (15m window) so stale stolen sessions cannot persist attacker keys.
	s.mux.HandleFunc("GET /api/v1/auth/passkeys", s.requireAuth(s.handleListPasskeys))
	s.mux.HandleFunc("POST /api/v1/auth/passkeys/register/options", s.requireFreshAuth(s.handlePasskeyRegisterOptions))
	s.mux.HandleFunc("POST /api/v1/auth/passkeys/register/verify", s.requireFreshAuth(s.handlePasskeyRegisterVerify))
	s.mux.HandleFunc("PATCH /api/v1/auth/passkeys/{id}/vault-wrap", s.requireFreshAuth(s.handlePasskeyUpdateVaultWrap))
	s.mux.HandleFunc("DELETE /api/v1/auth/passkeys/{id}", s.requireFreshAuth(s.handleDeletePasskey))
	s.mux.HandleFunc("POST /api/v1/auth/passkeys/login/options", s.handlePasskeyLoginOptions)
	s.mux.HandleFunc("POST /api/v1/auth/passkeys/login/verify", s.handlePasskeyLoginVerify)
	s.mux.HandleFunc("POST /api/v1/auth/passkeys/reauth/options", s.requireAuth(s.handlePasskeyReauthOptions))
	s.mux.HandleFunc("POST /api/v1/auth/passkeys/reauth/verify", s.requireAuth(s.handlePasskeyReauthVerify))
	s.mux.HandleFunc("POST /api/v1/pulse/passkey-checkin/options", s.handlePasskeyCheckinOptions)
	s.mux.HandleFunc("POST /api/v1/pulse/passkey-checkin/verify", s.handlePasskeyCheckinVerify)

	// Public action endpoints (strictly rate-limited, POST-only state mutation)
	s.mux.HandleFunc("POST /api/v1/pulse/quick-checkin", s.handleQuickCheckin)
	s.mux.HandleFunc("POST /api/v1/pulse/kill-switch", s.handleKillSwitch)
	s.mux.HandleFunc("POST /api/v1/pulse/passive-checkin", s.handlePassiveCheckin)
	s.mux.HandleFunc("POST /api/v1/verify/inspect", s.handleVerifyInspect)
	s.mux.HandleFunc("POST /api/v1/verify/submit", s.handleVerifySubmit)
	s.mux.HandleFunc("POST /api/v1/pulse/executor/escalate", s.handleExecutorEscalate)
	s.mux.HandleFunc("POST /api/v1/pulse/executor/resolve-review", s.handleExecutorResolveReview)

	// Public Memorial & Atom RSS feed (strictly PUBLISHED posts only, zero auth, strict CSP)
	s.mux.HandleFunc("GET /memorial", s.handlePublicMemorialIndex)
	s.mux.HandleFunc("GET /memorial/feed.xml", s.handlePublicMemorialFeed)
	s.mux.HandleFunc("GET /p/{slug}", s.handlePublicMemorialPost)
	s.mux.HandleFunc("GET /api/v1/public/memorial", s.handlePublicMemorialJSONIndex)
	s.mux.HandleFunc("GET /api/v1/public/memorial/{slug}", s.handlePublicMemorialJSONPost)

	// Authenticated owner pulse & policy endpoints
	s.mux.HandleFunc("GET /api/v1/pulse/status", s.requireAuth(s.handlePulseStatus))
	s.mux.HandleFunc("GET /api/v1/pulse/evidence-strength", s.requireAuth(s.handleEvidenceStrength))
	s.mux.HandleFunc("PUT /api/v1/pulse/policy", s.requireFreshAuth(s.handleUpdatePolicy))
	s.mux.HandleFunc("POST /api/v1/pulse/checkin", s.requireAuth(s.handleOwnerCheckin))
	s.mux.HandleFunc("POST /api/v1/pulse/snooze", s.requireAuth(s.handleSetTravelSnooze))
	s.mux.HandleFunc("DELETE /api/v1/pulse/snooze", s.requireAuth(s.handleClearTravelSnooze))
	s.mux.HandleFunc("POST /api/v1/pulse/anomaly-resolve", s.requireFreshAuth(s.handleAnomalyResolve))

	// China ladder notification channels & delivery log (channel mutations require fresh auth)
	s.mux.HandleFunc("GET /api/v1/notifications/channels", s.requireAuth(s.handleListNotificationChannels))
	s.mux.HandleFunc("POST /api/v1/notifications/channels", s.requireFreshAuth(s.handleCreateNotificationChannel))
	s.mux.HandleFunc("PATCH /api/v1/notifications/channels/{id}", s.requireFreshAuth(s.handleUpdateNotificationChannel))
	s.mux.HandleFunc("DELETE /api/v1/notifications/channels/{id}", s.requireFreshAuth(s.handleDeleteNotificationChannel))
	s.mux.HandleFunc("POST /api/v1/notifications/channels/{id}/test", s.requireFreshAuth(s.handleTestNotificationChannel))
	s.mux.HandleFunc("GET /api/v1/notifications/deliveries", s.requireAuth(s.handleListNotificationDeliveries))

	// Isolated Public Legacy Posts & External Auto-Publish Targets (mutations & publish tests require fresh auth)
	s.mux.HandleFunc("GET /api/v1/public-posts", s.requireAuth(s.handleListPublicPosts))
	s.mux.HandleFunc("GET /api/v1/public-posts/memorial-preview", s.requireAuth(s.handleOwnerMemorialPreviewIndex))
	s.mux.HandleFunc("GET /api/v1/public-posts/{slug}/preview", s.requireAuth(s.handleOwnerMemorialPreviewPost))
	s.mux.HandleFunc("POST /api/v1/public-posts", s.requireFreshAuth(s.handleUpsertPublicPost))
	s.mux.HandleFunc("PUT /api/v1/public-posts/{id}", s.requireFreshAuth(s.handleUpsertPublicPost))
	s.mux.HandleFunc("DELETE /api/v1/public-posts/{id}", s.requireFreshAuth(s.handleDeletePublicPost))
	s.mux.HandleFunc("GET /api/v1/publish-targets", s.requireAuth(s.handleListPublishTargets))
	s.mux.HandleFunc("POST /api/v1/publish-targets", s.requireFreshAuth(s.handleCreatePublishTarget))
	s.mux.HandleFunc("PATCH /api/v1/publish-targets/{id}", s.requireFreshAuth(s.handleUpdatePublishTarget))
	s.mux.HandleFunc("DELETE /api/v1/publish-targets/{id}", s.requireFreshAuth(s.handleDeletePublishTarget))
	s.mux.HandleFunc("POST /api/v1/publish-targets/{id}/test", s.requireFreshAuth(s.handleTestPublishTarget))
	s.mux.HandleFunc("GET /api/v1/publish-jobs", s.requireAuth(s.handleListPublishJobs))

	// Passive heartbeat tokens
	s.mux.HandleFunc("GET /api/v1/passive-tokens", s.requireAuth(s.handleListPassiveTokens))
	s.mux.HandleFunc("POST /api/v1/passive-tokens", s.requireFreshAuth(s.handleCreatePassiveToken))
	s.mux.HandleFunc("DELETE /api/v1/passive-tokens/{id}", s.requireFreshAuth(s.handleRevokePassiveToken))

	// Recipients & Zero-Knowledge Vault
	s.mux.HandleFunc("GET /api/v1/recipients", s.requireAuth(s.handleListRecipients))
	s.mux.HandleFunc("POST /api/v1/recipients", s.requireFreshAuth(s.handleCreateRecipient))
	s.mux.HandleFunc("PATCH /api/v1/recipients/{id}", s.requireFreshAuth(s.handleUpdateRecipient))
	s.mux.HandleFunc("DELETE /api/v1/recipients/{id}", s.requireFreshAuth(s.handleRevokeRecipient))

	s.mux.HandleFunc("GET /api/v1/vault/items", s.requireAuth(s.handleListVaultItems))
	s.mux.HandleFunc("GET /api/v1/vault/items/{id}", s.requireAuth(s.handleOwnerEnvelope))
	s.mux.HandleFunc("POST /api/v1/vault/items", s.requireFreshAuth(s.handleUpsertVaultItem))
	s.mux.HandleFunc("PUT /api/v1/vault/items/{id}", s.requireFreshAuth(s.handleUpsertVaultItem))
	s.mux.HandleFunc("DELETE /api/v1/vault/items/{id}", s.requireFreshAuth(s.handleDeleteVaultItem))
	s.mux.HandleFunc("GET /api/v1/vault/emergency-archive", s.requireAuth(s.handleEmergencyArchive))
	s.mux.HandleFunc("GET /api/v1/vault/offline-decryptor", s.handleOfflineDecryptor)

	// Witnesses
	s.mux.HandleFunc("GET /api/v1/witnesses", s.requireAuth(s.handleListWitnesses))
	s.mux.HandleFunc("POST /api/v1/witnesses", s.requireFreshAuth(s.handleCreateWitness))
	s.mux.HandleFunc("DELETE /api/v1/witnesses/{id}", s.requireFreshAuth(s.handleRevokeWitness))

	// Official legacy checklist, external anchors, health checks, rehearsals, audit & outbox
	s.mux.HandleFunc("GET /api/v1/checklist/official", s.requireAuth(s.handleListChecklist))
	s.mux.HandleFunc("PUT /api/v1/checklist/official/{key}", s.requireAuth(s.handleUpdateChecklist))

	s.mux.HandleFunc("GET /api/v1/anchors", s.requireAuth(s.handleListAnchors))
	s.mux.HandleFunc("POST /api/v1/anchors", s.requireFreshAuth(s.handleCreateAnchor))
	s.mux.HandleFunc("DELETE /api/v1/anchors/{id}", s.requireFreshAuth(s.handleDeleteAnchor))
	s.mux.HandleFunc("POST /api/v1/anchors/sync", s.requireFreshAuth(s.handleSyncAnchors))

	s.mux.HandleFunc("GET /api/v1/health/reports", s.requireAuth(s.handleListHealthReports))
	s.mux.HandleFunc("POST /api/v1/health/run", s.requireAuth(s.handleRunHealthCheck))
	s.mux.HandleFunc("GET /api/v1/health/infra-renewal", s.requireAuth(s.handleGetInfraRenewal))
	s.mux.HandleFunc("PUT /api/v1/health/infra-renewal", s.requireAuth(s.handleUpdateInfraRenewal))

	s.mux.HandleFunc("GET /api/v1/health/handoff", s.requireAuth(s.handleHandoff))
	s.mux.HandleFunc("GET /api/v1/rehearsals", s.requireAuth(s.handleListRehearsals))
	s.mux.HandleFunc("POST /api/v1/rehearsals", s.requireFreshAuth(s.handleCreateRehearsal))
	s.mux.HandleFunc("GET /api/v1/rehearsals/{id}/sample", s.requireAuth(s.handleRehearsalSample))
	s.mux.HandleFunc("POST /api/v1/rehearsals/{id}/confirm", s.requireFreshAuth(s.handleConfirmRehearsal))

	s.mux.HandleFunc("GET /api/v1/audit/events", s.requireAuth(s.handleListAuditEvents))
	s.mux.HandleFunc("GET /api/v1/outbox", s.requireAuth(s.handleListOutbox))

	// Agent / MCP endpoints (Owner administration requires fresh auth; isolated Bearer-authenticated Agent plane)
	s.mux.HandleFunc("GET /api/v1/agents", s.requireAuth(s.handleListAgents))
	s.mux.HandleFunc("POST /api/v1/agents", s.requireFreshAuth(s.handleCreateAgent))
	s.mux.HandleFunc("POST /api/v1/agents/{id}/dry-run", s.requireFreshAuth(s.handleTriggerAgentDryRun))
	s.mux.HandleFunc("DELETE /api/v1/agents/{id}", s.requireFreshAuth(s.handleRevokeAgent))
	s.mux.HandleFunc("GET /api/v1/agent-directives", s.requireAuth(s.handleListAgentDirectives))

	s.mux.HandleFunc("GET /api/v1/agent/pulse", s.requireAgentAuth(s.handleAgentPulse))
	s.mux.HandleFunc("POST /api/v1/agent/heartbeat", s.requireAgentAuth(s.handleAgentHeartbeat))
	s.mux.HandleFunc("POST /api/v1/agent/directives/claim", s.requireAgentAuth(s.handleAgentClaimDirectives))
	s.mux.HandleFunc("POST /api/v1/agent/directives/{id}/report", s.requireAgentAuth(s.handleAgentReportDirective))

	// Controlled Debug & Workbench endpoints (authenticated Owner only, active only when DebugMode=true)
	s.mux.HandleFunc("GET /api/v1/debug/mailbox", s.requireAuth(s.handleDebugMailbox))
	s.mux.HandleFunc("POST /api/v1/debug/tick", s.requireAuth(s.handleDebugTick))
	s.mux.HandleFunc("POST /api/v1/debug/advance-clock", s.requireAuth(s.handleDebugAdvanceClock))
	s.mux.HandleFunc("POST /api/v1/debug/reset-clock", s.requireAuth(s.handleDebugResetClock))
	s.mux.HandleFunc("POST /api/v1/debug/simulate-public-release", s.requireAuth(s.handleDebugSimulatePublicRelease))

	// SPA Static UI fallback
	s.mux.HandleFunc("/", s.handleSPA)
}

type authSession struct {
	SessionID      string
	CSRFToken      string
	RememberDevice bool
	LastReauthUTC  string
}

type ctxKeySession struct{}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookieName)
		if err != nil || cookie.Value == "" {
			writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", "请先登录管理控制台")
			return
		}
		var sess authSession
		var expStr, absExpStr, lastSeenStr, createdStr string
		var remInt int
		err = s.store.DB().QueryRowContext(r.Context(), `
			SELECT id, csrf_token, remember_device, expires_utc, absolute_expires_utc, last_seen_utc, last_reauth_utc, created_utc
			FROM sessions WHERE token_hash = ?
		`, engine.HashToken("session", cookie.Value)).Scan(
			&sess.SessionID, &sess.CSRFToken, &remInt, &expStr, &absExpStr, &lastSeenStr, &sess.LastReauthUTC, &createdStr,
		)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", "会话无效或已退出")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "会话校验失败")
			return
		}
		sess.RememberDevice = remInt != 0
		if sess.LastReauthUTC == "" {
			sess.LastReauthUTC = createdStr
		}
		realNow := time.Now().UTC()
		exp, parseErr := time.Parse(store.TimeFormatUTC, expStr)
		// Session expiry ALWAYS uses real wall-clock UTC (never adjustable debug clock!)
		if parseErr != nil || realNow.After(exp) {
			_, _ = s.store.DB().ExecContext(r.Context(), `DELETE FROM sessions WHERE id = ?`, sess.SessionID)
			writeErr(w, http.StatusUnauthorized, "SESSION_EXPIRED", "会话已过期，请重新登录")
			return
		}
		var absExp time.Time
		if sess.RememberDevice {
			parsedAbs, aErr := time.Parse(store.TimeFormatUTC, absExpStr)
			if aErr != nil || realNow.After(parsedAbs) {
				_, _ = s.store.DB().ExecContext(r.Context(), `DELETE FROM sessions WHERE id = ?`, sess.SessionID)
				writeErr(w, http.StatusUnauthorized, "SESSION_EXPIRED", "长期登录已达 30 天上限或状态异常，请重新登录")
				return
			}
			absExp = parsedAbs
		} else if absExpStr != "" {
			if parsedAbs, aErr := time.Parse(store.TimeFormatUTC, absExpStr); aErr == nil && realNow.After(parsedAbs) {
				_, _ = s.store.DB().ExecContext(r.Context(), `DELETE FROM sessions WHERE id = ?`, sess.SessionID)
				writeErr(w, http.StatusUnauthorized, "SESSION_EXPIRED", "会话已过期，请重新登录")
				return
			}
		}
		// Require X-CSRF-Token on all state-changing requests
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			gotCSRF := r.Header.Get(csrfHeaderName)
			if !constantTimeStringEqual(gotCSRF, sess.CSRFToken) {
				writeErr(w, http.StatusForbidden, "CSRF_INVALID", "CSRF 校验失败，请刷新页面重试")
				return
			}
		}
		// Throttled sliding renewal for remember_device sessions (write at most once every 30m; refresh cookie ONLY if DB update succeeds)
		if sess.RememberDevice {
			shouldTouch := true
			if lastSeenStr != "" {
				if lastSeen, lErr := time.Parse(store.TimeFormatUTC, lastSeenStr); lErr == nil && realNow.Sub(lastSeen) < slidingWriteThrottle {
					shouldTouch = false
				}
			}
			if shouldTouch {
				nextExp := realNow.Add(rememberSlidingTTL)
				if !absExp.IsZero() && nextExp.After(absExp) {
					nextExp = absExp
				}
				if res, uErr := s.store.DB().ExecContext(r.Context(), `
					UPDATE sessions SET expires_utc = ?, last_seen_utc = ? WHERE id = ?
				`, nextExp.Format(store.TimeFormatUTC), realNow.Format(store.TimeFormatUTC), sess.SessionID); uErr == nil {
					if aff, _ := res.RowsAffected(); aff == 1 {
						s.setSessionCookie(w, r, cookie.Value, nextExp)
					}
				}
			}
		}
		ctx := context.WithValue(r.Context(), ctxKeySession{}, sess)
		next(w, r.WithContext(ctx))
	}
}

// requireFreshAuth enforces fail-closed step-up re-authentication (recent login/reauth within 15 minutes)
// across ALL sessions (12h standard, 7d remember-device, and Passkey sessions) for high-sensitivity mutations.
func (s *Server) requireFreshAuth(next http.HandlerFunc) http.HandlerFunc {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		sess := sessionFromCtx(r.Context())
		reauthAt, err := time.Parse(store.TimeFormatUTC, sess.LastReauthUTC)
		if err != nil || time.Now().UTC().Sub(reauthAt) > reauthFreshWindow {
			writeErr(w, http.StatusForbidden, "REAUTH_REQUIRED", "为保护高敏变更，请先验证登录密码后再继续操作")
			return
		}
		next(w, r)
	})
}

func sessionFromCtx(ctx context.Context) authSession {
	v, _ := ctx.Value(ctxKeySession{}).(authSession)
	return v
}

func isAllowedStaticAsset(cleanPath string) bool {
	for _, seg := range strings.Split(cleanPath, "/") {
		if strings.HasPrefix(seg, ".") {
			return false
		}
	}
	switch strings.ToLower(path.Ext(cleanPath)) {
	case ".html", ".js", ".css", ".svg", ".png", ".jpg", ".jpeg", ".webp", ".gif", ".ico", ".woff", ".woff2", ".ttf", ".json", ".webmanifest", ".txt":
		return true
	default:
		return false
	}
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "接口不存在")
		return
	}
	if s.cfg.StaticFS == nil {
		writeErr(w, http.StatusNotFound, "UI_NOT_BUILT", "前端静态资源尚未构建")
		return
	}
	cleanPath := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if cleanPath == "practice" || cleanPath == "practice.html" {
		// The trial has its own entry point. It never mounts the console or reads a session.
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		if s.serveAsset(w, r, "practice.html") {
			return
		}
		page, err := fs.ReadFile(s.cfg.StaticFS, "practice.html")
		if err != nil {
			writeErr(w, http.StatusNotFound, "PRACTICE_NOT_BUILT", "样信页面尚未构建")
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page)
		return
	}
	if cleanPath == "" || cleanPath == "." {
		cleanPath = "index.html"
	}
	if s.serveAsset(w, r, cleanPath) {
		return
	}
	if isAllowedStaticAsset(cleanPath) {
		if f, err := s.cfg.StaticFS.Open(cleanPath); err == nil {
			stat, _ := f.Stat()
			_ = f.Close()
			if stat != nil && !stat.IsDir() {
				if strings.HasPrefix(cleanPath, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else if cleanPath == "manifest.webmanifest" {
					w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
					w.Header().Set("Cache-Control", "no-cache")
				} else if cleanPath == "index.html" {
					w.Header().Set("Cache-Control", "no-cache")
				} else {
					w.Header().Set("Cache-Control", "public, max-age=3600")
				}
				http.FileServer(http.FS(s.cfg.StaticFS)).ServeHTTP(w, r)
				return
			}
		}
	}
	// Do not return 200 text/html for missing static asset files with explicit extensions (e.g. .ico, .map, .txt).
	if ext := path.Ext(cleanPath); ext != "" && ext != ".html" {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "静态资源不存在")
		return
	}
	// SPA client-side route fallback -> serve index.html
	if s.serveAsset(w, r, "index.html") {
		return
	}
	data, err := fs.ReadFile(s.cfg.StaticFS, "index.html")
	if err != nil {
		writeErr(w, http.StatusNotFound, "UI_NOT_FOUND", "index.html 不存在")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
