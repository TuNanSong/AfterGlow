package server

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/decryptor"
	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/store"
	"github.com/google/uuid"
)

const (
	sessionTTL           = 12 * time.Hour
	rememberSlidingTTL   = 7 * 24 * time.Hour
	rememberAbsoluteTTL  = 30 * 24 * time.Hour
	slidingWriteThrottle = 30 * time.Minute
	reauthFreshWindow    = 15 * time.Minute
)

func parseDeviceLabel(ua string) string {
	low := strings.ToLower(ua)
	osName := "未知设备"
	switch {
	case strings.Contains(low, "iphone"):
		osName = "iPhone"
	case strings.Contains(low, "ipad"):
		osName = "iPad"
	case strings.Contains(low, "android"):
		osName = "Android"
	case strings.Contains(low, "mac os x") || strings.Contains(low, "macintosh"):
		osName = "Mac"
	case strings.Contains(low, "windows"):
		osName = "Windows"
	case strings.Contains(low, "linux"):
		osName = "Linux"
	}
	browser := "浏览器"
	switch {
	case strings.Contains(low, "edg/"):
		browser = "Edge"
	case strings.Contains(low, "chrome/") && !strings.Contains(low, "edg/"):
		browser = "Chrome"
	case strings.Contains(low, "firefox/"):
		browser = "Firefox"
	case strings.Contains(low, "safari/") && !strings.Contains(low, "chrome/"):
		browser = "Safari"
	}
	return osName + " · " + browser
}

var (
	dummyArgonOnce sync.Once
	dummyArgonHash string
)

func getDummyArgonHash() string {
	dummyArgonOnce.Do(func() {
		salt := make([]byte, agcrypto.SaltSize)
		for i := range salt {
			salt[i] = byte(i + 1)
		}
		derived, err := agcrypto.DeriveArgon2idKey([]byte("afterglow-dummy-timing-equalizer-secret"), salt, agcrypto.DefaultArgon2idParams())
		if err == nil {
			dummyArgonHash = "ag-a2id-v1$" + agcrypto.EncodeBase64URL(salt) + "$" + agcrypto.EncodeBase64URL(derived)
		}
	})
	return dummyArgonHash
}

// validateKeyWrapEnvelope ensures AES-256-GCM wrapped 32-byte key envelopes have exact valid Base64URL lengths.
func validateKeyWrapEnvelope(env agcrypto.KeyWrapEnvelope) bool {
	nonce, err := agcrypto.DecodeBase64URL(env.NonceB64URL)
	if err != nil || len(nonce) != agcrypto.AESGCMNonceSize {
		return false
	}
	ct, err := agcrypto.DecodeBase64URL(env.CiphertextB64URL)
	if err != nil || len(ct) != agcrypto.KeySize256+agcrypto.AESGCMTagSize {
		return false
	}
	return true
}

func (s *Server) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	if !s.publicLimiter.Allow("bootstrap:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁")
		return
	}
	var statusStr string
	if err := s.store.DB().QueryRowContext(r.Context(), `SELECT status FROM pulse_state WHERE id = 1`).Scan(&statusStr); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "无法读取系统状态")
		return
	}
	initialized := engine.Status(statusStr) != engine.StatusUninitialized
	resp := map[string]any{
		"initialized":              initialized,
		"version":                  AppVersion,
		"offline_decryptor_sha256": decryptor.SHA256Hex(),
	}
	if strings.TrimSpace(s.cfg.MaintainerWeChat) != "" {
		resp["maintainer_wechat"] = strings.TrimSpace(s.cfg.MaintainerWeChat)
	}
	if initialized {
		var ownerPub, authPriority string
		var recRequireKS int
		if err := s.store.DB().QueryRowContext(r.Context(), `
			SELECT owner_sign_pub_b64url, auth_priority, recovery_require_kill_switch FROM owner_profile WHERE id = 1
		`).Scan(&ownerPub, &authPriority, &recRequireKS); err == nil {
			resp["owner_sign_pub_b64url"] = ownerPub
			if pubBytes, decErr := agcrypto.DecodeBase64URL(ownerPub); decErr == nil {
				if fp, fpErr := agcrypto.ComputePublicKeyFingerprint(pubBytes); fpErr == nil {
					resp["owner_pub_fingerprint_hex"] = fp
				}
			}
			if authPriority == "" {
				authPriority = "PASSKEY_FIRST"
			}
			resp["auth_priority"] = authPriority
			resp["recovery_require_kill_switch"] = recRequireKS != 0
		}
		var passkeyCount int64
		_ = s.store.DB().QueryRowContext(r.Context(), `SELECT COUNT(1) FROM owner_passkeys`).Scan(&passkeyCount)
		resp["passkey_count"] = passkeyCount
		resp["passkey_available"] = passkeyCount > 0
	}
	writeJSON(w, http.StatusOK, resp)
}

func normalizeAuthPriority(raw string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "", "PASSKEY_FIRST":
		return "PASSKEY_FIRST", true
	case "PASSWORD_FIRST":
		return "PASSWORD_FIRST", true
	case "BALANCED":
		return "BALANCED", true
	default:
		return "", false
	}
}

type setupRequest struct {
	BootstrapToken            string                   `json:"bootstrap_token"`
	DisplayName               string                   `json:"display_name"`
	Email                     string                   `json:"email"`
	LoginPassword             string                   `json:"login_password"`
	VaultKDFSaltB64URL        string                   `json:"vault_kdf_salt_b64url"`
	VaultKDFParams            agcrypto.Argon2idParams  `json:"vault_kdf_params"`
	WrappedVaultKEKMaster     agcrypto.KeyWrapEnvelope `json:"wrapped_vault_kek_master"`
	WrappedVaultKEKRecovery   agcrypto.KeyWrapEnvelope `json:"wrapped_vault_kek_recovery"`
	RecoveryAuthKeyB64URL     string                   `json:"recovery_auth_key_b64url"`
	OwnerSignPubB64URL        string                   `json:"owner_sign_pub_b64url"`
	WrappedSignPrivOwner      agcrypto.KeyWrapEnvelope `json:"wrapped_sign_priv_owner"`
	KillSwitchCode            string                   `json:"kill_switch_code"`
	ExecutorID                string                   `json:"executor_id"`
	ExecutorEmail             string                   `json:"executor_email"`
	ExecutorSecret            string                   `json:"executor_secret"`
	SoloMode                  bool                     `json:"solo_mode"`
	DeploymentMode            string                   `json:"deployment_mode"`
	AuthPriority              string                   `json:"auth_priority"`
	RecoveryRequireKillSwitch *bool                    `json:"recovery_require_kill_switch"`
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	if !s.authLimiter.Allow("setup:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁，请稍后再试")
		return
	}
	var req setupRequest
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体 JSON 格式无效")
		return
	}

	s.bootstrapMu.Lock()
	expectedBoot := s.bootstrapToken
	s.bootstrapMu.Unlock()
	if expectedBoot == "" || !constantTimeStringEqual(strings.TrimSpace(req.BootstrapToken), expectedBoot) {
		writeErr(w, http.StatusForbidden, "INVALID_BOOTSTRAP_TOKEN", "首次初始化令牌无效，请查看服务端启动日志中的 BOOTSTRAP_TOKEN")
		return
	}

	if strings.TrimSpace(req.DisplayName) == "" || !isValidBareEmail(req.Email) || len(req.LoginPassword) < 12 {
		writeErr(w, http.StatusBadRequest, "INVALID_PARAMS", "请提供昵称、有效邮箱与至少 12 位独立登录密码")
		return
	}
	ksCode := strings.TrimSpace(req.KillSwitchCode)
	if len(ksCode) < 16 {
		writeErr(w, http.StatusBadRequest, "WEAK_KILL_SWITCH", "紧急撤回码必须为高熵随机串（至少 16 字符）")
		return
	}
	if err := req.VaultKDFParams.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_KDF_PARAMS", "Vault Argon2id 参数超出安全上下界")
		return
	}
	saltBytes, err := agcrypto.DecodeBase64URL(req.VaultKDFSaltB64URL)
	if err != nil || len(saltBytes) != agcrypto.SaltSize {
		writeErr(w, http.StatusBadRequest, "INVALID_SALT", "Vault KDF 盐值须为 32 字节无填充 Base64URL")
		return
	}
	pubBytes, err := agcrypto.DecodeBase64URL(req.OwnerSignPubB64URL)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		writeErr(w, http.StatusBadRequest, "INVALID_OWNER_PUB", "Owner Ed25519 公钥格式无效")
		return
	}
	recAuthBytes, err := agcrypto.DecodeBase64URL(req.RecoveryAuthKeyB64URL)
	if err != nil || len(recAuthBytes) != agcrypto.KeySize256 {
		writeErr(w, http.StatusBadRequest, "INVALID_RECOVERY_AUTH", "RecoveryAuthKey 须为 32 字节 Base64URL（严禁直接上传原始恢复码）")
		return
	}
	if !validateKeyWrapEnvelope(req.WrappedVaultKEKMaster) ||
		!validateKeyWrapEnvelope(req.WrappedVaultKEKRecovery) ||
		!validateKeyWrapEnvelope(req.WrappedSignPrivOwner) {
		writeErr(w, http.StatusBadRequest, "INVALID_WRAPPED_KEYS", "客户端包裹的 KEK 或签名私钥格式/长度非法（须为 12 字节 nonce + 48 字节密文）")
		return
	}

	loginHash, err := engine.HashSecretArgon2id(req.LoginPassword)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "密码哈希失败")
		return
	}
	recAuthHash, err := engine.HashSecretArgon2id(req.RecoveryAuthKeyB64URL)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "恢复认证哈希失败")
		return
	}
	ksHash, err := engine.HashSecretArgon2id(ksCode)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "撤回码哈希失败")
		return
	}
	execHash := ""
	if strings.TrimSpace(req.ExecutorSecret) != "" {
		if len(req.ExecutorSecret) < 16 || strings.TrimSpace(req.ExecutorID) == "" || !isValidBareEmail(req.ExecutorEmail) {
			writeErr(w, http.StatusBadRequest, "INVALID_EXECUTOR", "配置非受益执行人时须提供标识、邮箱与至少 16 位高熵密钥")
			return
		}
		execHash, err = engine.HashSecretArgon2id(req.ExecutorSecret)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "执行人密钥哈希失败")
			return
		}
	}

	deployMode, _, modeErr := engine.NormalizeDeploymentMode(req.DeploymentMode)
	if modeErr != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_DEPLOYMENT_MODE", "部署形态仅支持 DUAL_CORE / MAC_STANDALONE / CLOUD_ONLY")
		return
	}
	authPriority, prioOK := normalizeAuthPriority(req.AuthPriority)
	if !prioOK {
		writeErr(w, http.StatusBadRequest, "INVALID_AUTH_PRIORITY", "认证优先级仅支持 PASSKEY_FIRST / PASSWORD_FIRST / BALANCED")
		return
	}
	recRequireKS := 1
	if req.RecoveryRequireKillSwitch != nil && !*req.RecoveryRequireKillSwitch {
		if !s.cfg.DebugMode {
			writeErr(w, http.StatusBadRequest, "SPLIT_RECOVERY_REQUIRED", "生产环境必须启用双钥匙恢复保护，不可降级关闭")
			return
		}
		recRequireKS = 0
	}

	kdfParamsJSON, _ := json.Marshal(req.VaultKDFParams)
	wrapMasterJSON, _ := json.Marshal(req.WrappedVaultKEKMaster)
	wrapRecJSON, _ := json.Marshal(req.WrappedVaultKEKRecovery)
	wrapSignPrivJSON, _ := json.Marshal(req.WrappedSignPrivOwner)
	now := s.engine.Clock().Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	realNow := time.Now().UTC()
	instanceID := uuid.NewString()

	var sessToken, csrfToken string
	err = s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		var existing int
		_ = tx.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM owner_profile`).Scan(&existing)
		if existing > 0 {
			return engine.ErrNotInExpectedState
		}
		if _, err := tx.ExecContext(r.Context(), `
			INSERT INTO owner_profile (
				id, instance_id, display_name, email, login_password_hash,
				vault_kdf_salt_b64url, vault_kdf_params_json, wrapped_vault_kek_master_json,
				wrapped_vault_kek_recovery_json, recovery_auth_key_hash, owner_sign_pub_b64url,
				wrapped_sign_priv_owner_json, kill_switch_hash, executor_id, executor_email, executor_auth_hash,
				auth_priority, recovery_require_kill_switch, created_utc, updated_utc
			) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, instanceID, strings.TrimSpace(req.DisplayName), strings.TrimSpace(strings.ToLower(req.Email)),
			loginHash, req.VaultKDFSaltB64URL, string(kdfParamsJSON), string(wrapMasterJSON),
			string(wrapRecJSON), recAuthHash, req.OwnerSignPubB64URL, string(wrapSignPrivJSON),
			ksHash, strings.TrimSpace(req.ExecutorID), strings.TrimSpace(strings.ToLower(req.ExecutorEmail)),
			execHash, authPriority, recRequireKS, nowStr, nowStr); err != nil {
			return err
		}
		if err := s.engine.ActivateOnSetupWithOptionsTx(r.Context(), tx, "owner-1", req.SoloMode, deployMode); err != nil {
			return err
		}
		var sessErr error
		sessToken, csrfToken, sessErr = s.createSessionTx(r.Context(), tx, realNow)
		return sessErr
	})
	if errors.Is(err, engine.ErrNotInExpectedState) {
		writeErr(w, http.StatusConflict, "ALREADY_INITIALIZED", "系统已完成初始化，不可重复设置")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "SETUP_FAILED", "初始化失败")
		return
	}

	s.bootstrapMu.Lock()
	s.bootstrapToken = ""
	s.bootstrapMu.Unlock()

	s.setSessionCookie(w, r, sessToken, realNow.Add(sessionTTL))
	writeJSON(w, http.StatusCreated, map[string]any{
		"instance_id": instanceID,
		"csrf_token":  csrfToken,
	})
}

type loginRequest struct {
	Email          string `json:"email"`
	LoginPassword  string `json:"login_password"`
	RememberDevice bool   `json:"remember_device"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.authLimiter.Allow("login:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "登录尝试过于频繁，请 5 分钟后再试")
		return
	}
	var req loginRequest
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}

	var email, displayName, passHash, kdfSalt, kdfParams, wrapMaster, ownerPub, wrapSignPriv string
	err := s.store.DB().QueryRowContext(r.Context(), `
		SELECT email, display_name, login_password_hash, vault_kdf_salt_b64url, vault_kdf_params_json,
		       wrapped_vault_kek_master_json, owner_sign_pub_b64url, wrapped_sign_priv_owner_json
		FROM owner_profile WHERE id = 1
	`).Scan(&email, &displayName, &passHash, &kdfSalt, &kdfParams, &wrapMaster, &ownerPub, &wrapSignPriv)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusPreconditionFailed, "NOT_INITIALIZED", "系统尚未初始化")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "登录查询失败")
		return
	}

	// Timing-equalized authentication: ALWAYS run Argon2id even when email mismatches (eliminates email enumeration oracle).
	emailOK := strings.EqualFold(strings.TrimSpace(req.Email), email)
	targetHash := passHash
	if !emailOK {
		targetHash = getDummyArgonHash()
	}
	passOK, passErr := engine.VerifySecretArgon2idChecked(req.LoginPassword, targetHash)
	if errors.Is(passErr, engine.ErrArgon2Busy) {
		writeErr(w, http.StatusServiceUnavailable, "SERVICE_BUSY", "登录验证队列繁忙，请几秒后重试")
		return
	}
	if !emailOK || !passOK {
		writeErr(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "邮箱或登录密码错误")
		return
	}

	realNow := time.Now().UTC()
	auditNow := s.engine.Clock().Now().UTC()
	var sessToken, csrfToken string
	var cookieExp time.Time
	deviceLabel := parseDeviceLabel(r.UserAgent())
	maskedIP := maskIP(normalizedClientKey(r, s.cfg.TrustProxy))
	// P0-1 FIX: Read state_epoch INSIDE tx via tx.QueryRowContext — NEVER call engine.GetPulseState() inside WithTx!
	if err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		var sErr error
		sessToken, csrfToken, cookieExp, sErr = s.createSessionWithOptionsTx(r.Context(), tx, realNow, req.RememberDevice, deviceLabel, maskedIP)
		if sErr != nil {
			return sErr
		}
		var epoch int64
		if err := tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch); err != nil {
			return err
		}
		_, err := store.AppendAuditTx(r.Context(), tx, epoch, "OWNER_LOGIN", "OWNER", "owner-1", map[string]any{
			"ip":              maskedIP,
			"device":          deviceLabel,
			"remember_device": req.RememberDevice,
		}, auditNow)
		return err
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "创建会话失败")
		return
	}

	s.setSessionCookie(w, r, sessToken, cookieExp)
	writeJSON(w, http.StatusOK, map[string]any{
		"csrf_token":               csrfToken,
		"display_name":             displayName,
		"email":                    email,
		"vault_kdf_salt_b64url":    kdfSalt,
		"vault_kdf_params":         json.RawMessage(kdfParams),
		"wrapped_vault_kek_master": json.RawMessage(wrapMaster),
		"owner_sign_pub_b64url":    ownerPub,
		"wrapped_sign_priv_owner":  json.RawMessage(wrapSignPriv),
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromCtx(r.Context())
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r, s.cfg.TrustProxy),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	if _, err := s.store.DB().ExecContext(r.Context(), `DELETE FROM sessions WHERE id = ?`, sess.SessionID); err != nil {
		log.Printf("afterglow: logout delete session failed: %v", err)
		writeErr(w, http.StatusInternalServerError, "LOGOUT_FAILED", "服务端清除会话失败，请重试或在设备管理中下线")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logged_out": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromCtx(r.Context())
	var email, displayName, kdfSalt, kdfParams, wrapMaster, ownerPub, wrapSignPriv, execID, execEmail, authPriority string
	var recRequireKS int
	if err := s.store.DB().QueryRowContext(r.Context(), `
		SELECT email, display_name, vault_kdf_salt_b64url, vault_kdf_params_json,
		       wrapped_vault_kek_master_json, owner_sign_pub_b64url, wrapped_sign_priv_owner_json,
		       executor_id, executor_email, auth_priority, recovery_require_kill_switch
		FROM owner_profile WHERE id = 1
	`).Scan(&email, &displayName, &kdfSalt, &kdfParams, &wrapMaster, &ownerPub, &wrapSignPriv, &execID, &execEmail, &authPriority, &recRequireKS); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "无法读取账户信息")
		return
	}
	if authPriority == "" {
		authPriority = "PASSKEY_FIRST"
	}
	fp := ""
	if pubBytes, err := agcrypto.DecodeBase64URL(ownerPub); err == nil {
		fp, _ = agcrypto.ComputePublicKeyFingerprint(pubBytes)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"csrf_token":                   sess.CSRFToken,
		"display_name":                 displayName,
		"email":                        email,
		"vault_kdf_salt_b64url":        kdfSalt,
		"vault_kdf_params":             json.RawMessage(kdfParams),
		"wrapped_vault_kek_master":     json.RawMessage(wrapMaster),
		"owner_sign_pub_b64url":        ownerPub,
		"owner_pub_fingerprint_hex":    fp,
		"wrapped_sign_priv_owner":      json.RawMessage(wrapSignPriv),
		"executor_id":                  execID,
		"executor_email":               execEmail,
		"auth_priority":                authPriority,
		"recovery_require_kill_switch": recRequireKS != 0,
	})
}

func (s *Server) handleUpdateSecurityPolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AuthPriority string `json:"auth_priority"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	priority, ok := normalizeAuthPriority(req.AuthPriority)
	if !ok || strings.TrimSpace(req.AuthPriority) == "" {
		writeErr(w, http.StatusBadRequest, "INVALID_AUTH_PRIORITY", "认证优先级仅支持 PASSKEY_FIRST / PASSWORD_FIRST / BALANCED")
		return
	}
	now := s.engine.Clock().Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	if err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `
			UPDATE owner_profile SET auth_priority = ?, updated_utc = ? WHERE id = 1
		`, priority, nowStr); err != nil {
			return err
		}
		var epoch int64
		_ = tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err := store.AppendAuditTx(r.Context(), tx, epoch, "OWNER_SECURITY_POLICY_UPDATED", "OWNER", "owner-1", map[string]any{
			"auth_priority": priority,
		}, now)
		return err
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "更新安全认证优先级失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"auth_priority": priority})
}

// Two-step Zero-Knowledge Recovery: client sends ONLY RecoveryAuthKey (derived via HKDF from 256-bit RecoveryCode),
// and when B1 split-factor recovery is enabled (default), MUST ALSO present the separately stored Kill Switch code.
func (s *Server) handleRecoverChallenge(w http.ResponseWriter, r *http.Request) {
	if !s.authLimiter.Allow("recover:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "恢复尝试过于频繁，请稍后再试")
		return
	}
	var req struct {
		Email                 string `json:"email"`
		RecoveryAuthKeyB64URL string `json:"recovery_auth_key_b64url"`
		KillSwitchCode        string `json:"kill_switch_code"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	var email, recAuthHash, ksHash, wrapRec string
	var recRequireKS int
	if err := s.store.DB().QueryRowContext(r.Context(), `
		SELECT email, recovery_auth_key_hash, kill_switch_hash, recovery_require_kill_switch, wrapped_vault_kek_recovery_json
		FROM owner_profile WHERE id = 1
	`).Scan(&email, &recAuthHash, &ksHash, &recRequireKS, &wrapRec); err != nil {
		writeErr(w, http.StatusUnauthorized, "RECOVERY_DENIED", "恢复凭据无效")
		return
	}
	emailOK := strings.EqualFold(strings.TrimSpace(req.Email), email)
	targetRecHash := recAuthHash
	if !emailOK {
		targetRecHash = getDummyArgonHash()
	}
	authOK, authErr := engine.VerifySecretArgon2idChecked(req.RecoveryAuthKeyB64URL, targetRecHash)
	if errors.Is(authErr, engine.ErrArgon2Busy) {
		writeErr(w, http.StatusServiceUnavailable, "SERVICE_BUSY", "验证队列繁忙，请几秒后重试")
		return
	}
	ksOK := true
	if recRequireKS != 0 {
		targetKSHash := ksHash
		if !emailOK {
			targetKSHash = getDummyArgonHash()
		}
		var ksErr error
		ksOK, ksErr = engine.VerifySecretArgon2idChecked(strings.TrimSpace(req.KillSwitchCode), targetKSHash)
		if errors.Is(ksErr, engine.ErrArgon2Busy) {
			writeErr(w, http.StatusServiceUnavailable, "SERVICE_BUSY", "验证队列繁忙，请几秒后重试")
			return
		}
	}
	if !emailOK || !authOK || !ksOK {
		writeErr(w, http.StatusUnauthorized, "RECOVERY_DENIED", "邮箱、恢复码或紧急撤回码核验未通过")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"wrapped_vault_kek_recovery":   json.RawMessage(wrapRec),
		"recovery_require_kill_switch": recRequireKS != 0,
	})
}

func (s *Server) handleRecoverComplete(w http.ResponseWriter, r *http.Request) {
	if !s.authLimiter.Allow("recover-complete:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "恢复尝试过于频繁，请稍后再试")
		return
	}
	var req struct {
		Email                      string                   `json:"email"`
		RecoveryAuthKeyB64URL      string                   `json:"recovery_auth_key_b64url"`
		KillSwitchCode             string                   `json:"kill_switch_code"`
		NewLoginPassword           string                   `json:"new_login_password"`
		NewVaultKDFSaltB64URL      string                   `json:"new_vault_kdf_salt_b64url"`
		NewVaultKDFParams          agcrypto.Argon2idParams  `json:"new_vault_kdf_params"`
		NewWrappedVaultKEK         agcrypto.KeyWrapEnvelope `json:"new_wrapped_vault_kek_master"`
		NewRecoveryAuthKeyB64URL   string                   `json:"new_recovery_auth_key_b64url"`
		NewWrappedVaultKEKRecovery agcrypto.KeyWrapEnvelope `json:"new_wrapped_vault_kek_recovery"`
		NewKillSwitchCode          string                   `json:"new_kill_switch_code"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if len(req.NewLoginPassword) < 12 || req.NewVaultKDFParams.Validate() != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_PARAMS", "新登录密码至少 12 位且 Argon2id 参数需满足安全基线")
		return
	}
	if strings.TrimSpace(req.NewKillSwitchCode) != "" && len(strings.TrimSpace(req.NewKillSwitchCode)) < 16 {
		writeErr(w, http.StatusBadRequest, "WEAK_KILL_SWITCH", "新紧急撤回码至少 16 个字符")
		return
	}
	saltBytes, err := agcrypto.DecodeBase64URL(req.NewVaultKDFSaltB64URL)
	if err != nil || len(saltBytes) != agcrypto.SaltSize {
		writeErr(w, http.StatusBadRequest, "INVALID_SALT", "新盐值无效")
		return
	}
	newRecAuthBytes, err := agcrypto.DecodeBase64URL(req.NewRecoveryAuthKeyB64URL)
	if err != nil || len(newRecAuthBytes) != agcrypto.KeySize256 {
		writeErr(w, http.StatusBadRequest, "INVALID_NEW_RECOVERY_AUTH", "完成恢复时必须同时轮换新的 32 字节 RecoveryAuthKey")
		return
	}
	if !validateKeyWrapEnvelope(req.NewWrappedVaultKEK) || !validateKeyWrapEnvelope(req.NewWrappedVaultKEKRecovery) {
		writeErr(w, http.StatusBadRequest, "INVALID_WRAPPED_KEYS", "新的主密钥包裹体或恢复包裹体长度非法")
		return
	}

	var email, recAuthHash, ksHash string
	var recRequireKS int
	if err := s.store.DB().QueryRowContext(r.Context(), `
		SELECT email, recovery_auth_key_hash, kill_switch_hash, recovery_require_kill_switch FROM owner_profile WHERE id = 1
	`).Scan(&email, &recAuthHash, &ksHash, &recRequireKS); err != nil {
		writeErr(w, http.StatusUnauthorized, "RECOVERY_DENIED", "恢复凭据无效")
		return
	}
	emailOK := strings.EqualFold(strings.TrimSpace(req.Email), email)
	targetRecHash := recAuthHash
	if !emailOK {
		targetRecHash = getDummyArgonHash()
	}
	authOK, authErr := engine.VerifySecretArgon2idChecked(req.RecoveryAuthKeyB64URL, targetRecHash)
	if errors.Is(authErr, engine.ErrArgon2Busy) {
		writeErr(w, http.StatusServiceUnavailable, "SERVICE_BUSY", "验证队列繁忙，请几秒后重试")
		return
	}
	ksOK := true
	if recRequireKS != 0 {
		targetKSHash := ksHash
		if !emailOK {
			targetKSHash = getDummyArgonHash()
		}
		var ksErr error
		ksOK, ksErr = engine.VerifySecretArgon2idChecked(strings.TrimSpace(req.KillSwitchCode), targetKSHash)
		if errors.Is(ksErr, engine.ErrArgon2Busy) {
			writeErr(w, http.StatusServiceUnavailable, "SERVICE_BUSY", "验证队列繁忙，请几秒后重试")
			return
		}
	}
	if !emailOK || !authOK || !ksOK {
		writeErr(w, http.StatusUnauthorized, "RECOVERY_DENIED", "恢复认证失败")
		return
	}
	trimmedNewKS := strings.TrimSpace(req.NewKillSwitchCode)
	if recRequireKS != 0 && len(trimmedNewKS) < 16 {
		writeErr(w, http.StatusBadRequest, "NEW_KILL_SWITCH_REQUIRED", "双钥匙恢复完成时必须同步轮换新的紧急撤回码（至少 16 位）")
		return
	}

	newLoginHash, err := engine.HashSecretArgon2id(req.NewLoginPassword)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "密码哈希失败")
		return
	}
	newRecHash, err := engine.HashSecretArgon2id(req.NewRecoveryAuthKeyB64URL)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "恢复密钥哈希失败")
		return
	}
	nextKSHash := ksHash
	ksRotated := false
	if trimmedNewKS != "" {
		nextKSHash, err = engine.HashSecretArgon2id(trimmedNewKS)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "新撤回码哈希失败")
			return
		}
		ksRotated = true
	}
	kdfJSON, _ := json.Marshal(req.NewVaultKDFParams)
	wrapMasterJSON, _ := json.Marshal(req.NewWrappedVaultKEK)
	wrapRecJSON, _ := json.Marshal(req.NewWrappedVaultKEKRecovery)
	now := s.engine.Clock().Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)

	if err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `
			UPDATE owner_profile
			SET login_password_hash = ?, vault_kdf_salt_b64url = ?, vault_kdf_params_json = ?,
			    wrapped_vault_kek_master_json = ?, wrapped_vault_kek_recovery_json = ?,
			    recovery_auth_key_hash = ?, kill_switch_hash = ?, updated_utc = ?
			WHERE id = 1 AND recovery_auth_key_hash = ?
		`, newLoginHash, req.NewVaultKDFSaltB64URL, string(kdfJSON), string(wrapMasterJSON),
			string(wrapRecJSON), newRecHash, nextKSHash, nowStr, recAuthHash)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff != 1 {
			return engine.ErrConcurrentStateConflict
		}
		// Revoke all sessions, passkeys, challenges, passive tokens, quick-checkin tokens, agents, and executor secret on recovery
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM sessions`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM owner_passkeys`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM webauthn_challenges`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `UPDATE passive_tokens SET revoked_utc = ? WHERE revoked_utc = ''`, nowStr); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `UPDATE quick_checkin_tokens SET consumed_utc = ?, raw_token_ephemeral = '' WHERE consumed_utc = ''`, nowStr); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `UPDATE verification_tokens SET consumed_utc = ?, raw_token_ephemeral = '' WHERE consumed_utc = ''`, nowStr); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `
			UPDATE agent_endpoints SET status = 'REVOKED', revoked_utc = ?, updated_utc = ? WHERE status = 'ACTIVE'
		`, nowStr, nowStr); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `
			UPDATE agent_directives
			SET status = 'CANCELLED', claim_token = '', lease_until_utc = '', last_error = 'owner recovery', updated_utc = ?, completed_utc = ?
			WHERE status IN ('PENDING','CLAIMED','RUNNING')
		`, nowStr, nowStr); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `
			UPDATE agent_webhook_deliveries
			SET status = 'CANCELLED', lease_until_utc = '', last_error = 'owner recovery', updated_utc = ?
			WHERE status IN ('PENDING','IN_FLIGHT','FAILED_RETRYING')
		`, nowStr); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `
			UPDATE owner_profile SET executor_auth_hash = '', updated_utc = ? WHERE id = 1
		`, nowStr); err != nil {
			return err
		}
		// If the pulse state is in an alerted pre-release stage, zero-knowledge recovery proves owner control and halts pending release!
		var curStatus string
		if err := tx.QueryRowContext(r.Context(), `SELECT status FROM pulse_state WHERE id = 1`).Scan(&curStatus); err == nil {
			switch engine.Status(curStatus) {
			case engine.StatusWarning, engine.StatusGrace, engine.StatusVerification, engine.StatusObjectionWindow, engine.StatusReviewRequired:
				if _, cErr := s.engine.OwnerActiveCheckinTx(r.Context(), tx, "account_recovery", "owner-1"); cErr != nil {
					return cErr
				}
			}
		}
		var epoch int64
		_ = tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err = store.AppendAuditTx(r.Context(), tx, epoch, "OWNER_ZERO_KNOWLEDGE_RECOVERY", "OWNER", "owner-1", map[string]any{
			"ip": maskIP(normalizedClientKey(r, s.cfg.TrustProxy)),
		}, now)
		return err
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "RECOVERY_FAILED", "恢复更新失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"recovered":             true,
		"recovery_code_rotated": true,
		"kill_switch_rotated":   ksRotated,
	})
}

func (s *Server) createSessionTx(ctx context.Context, tx *sql.Tx, realNow time.Time) (rawToken, csrfToken string, err error) {
	rawToken, csrfToken, _, err = s.createSessionWithOptionsTx(ctx, tx, realNow, false, "初始化设备", "")
	return rawToken, csrfToken, err
}

func (s *Server) createSessionWithOptionsTx(
	ctx context.Context,
	tx *sql.Tx,
	realNow time.Time,
	rememberDevice bool,
	deviceLabel string,
	ipMasked string,
) (rawToken, csrfToken string, expiresAt time.Time, err error) {
	tBytes, err := agcrypto.RandomBytes(32)
	if err != nil {
		return "", "", time.Time{}, err
	}
	cBytes, err := agcrypto.RandomBytes(24)
	if err != nil {
		return "", "", time.Time{}, err
	}
	rawToken = agcrypto.EncodeBase64URL(tBytes)
	csrfToken = agcrypto.EncodeBase64URL(cBytes)
	nowStr := realNow.Format(store.TimeFormatUTC)
	rememberInt := 0
	expiresAt = realNow.Add(sessionTTL)
	absExpires := expiresAt
	if rememberDevice {
		rememberInt = 1
		expiresAt = realNow.Add(rememberSlidingTTL)
		absExpires = realNow.Add(rememberAbsoluteTTL)
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO sessions (
			id, token_hash, csrf_token, remember_device, expires_utc,
			absolute_expires_utc, last_seen_utc, last_reauth_utc, device_label, ip_masked, created_utc
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, uuid.NewString(), engine.HashToken("session", rawToken), csrfToken, rememberInt,
		expiresAt.Format(store.TimeFormatUTC), absExpires.Format(store.TimeFormatUTC),
		nowStr, nowStr, engine.TruncateUTF8Bytes(strings.TrimSpace(deviceLabel), 64), ipMasked, nowStr)
	return rawToken, csrfToken, expiresAt, err
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	current := sessionFromCtx(r.Context())
	nowStr := time.Now().UTC().Format(store.TimeFormatUTC)
	_, _ = s.store.DB().ExecContext(r.Context(), `DELETE FROM sessions WHERE expires_utc < ?`, nowStr)
	rows, err := s.store.DB().QueryContext(r.Context(), `
		SELECT id, remember_device, expires_utc, absolute_expires_utc, last_seen_utc, last_reauth_utc, device_label, ip_masked, created_utc
		FROM sessions ORDER BY last_seen_utc DESC, created_utc DESC
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "查询登录设备失败")
		return
	}
	defer rows.Close()
	type sessionView struct {
		ID                 string `json:"id"`
		IsCurrent          bool   `json:"is_current"`
		RememberDevice     bool   `json:"remember_device"`
		ExpiresUTC         string `json:"expires_utc"`
		AbsoluteExpiresUTC string `json:"absolute_expires_utc"`
		LastSeenUTC        string `json:"last_seen_utc"`
		LastReauthUTC      string `json:"last_reauth_utc"`
		DeviceLabel        string `json:"device_label"`
		IPMasked           string `json:"ip_masked"`
		CreatedUTC         string `json:"created_utc"`
	}
	list := make([]sessionView, 0)
	for rows.Next() {
		var sv sessionView
		var rem int
		if err := rows.Scan(&sv.ID, &rem, &sv.ExpiresUTC, &sv.AbsoluteExpiresUTC, &sv.LastSeenUTC, &sv.LastReauthUTC, &sv.DeviceLabel, &sv.IPMasked, &sv.CreatedUTC); err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取会话失败")
			return
		}
		sv.RememberDevice = rem != 0
		sv.IsCurrent = sv.ID == current.SessionID
		if sv.DeviceLabel == "" {
			sv.DeviceLabel = "浏览器设备"
		}
		list = append(list, sv)
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleRevokeSession(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "INVALID_PARAMS", "缺少会话 ID")
		return
	}
	res, err := s.store.DB().ExecContext(r.Context(), `DELETE FROM sessions WHERE id = ?`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "吊销会话失败")
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "会话不存在或已下线")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

func (s *Server) handleRevokeAllSessions(w http.ResponseWriter, r *http.Request) {
	current := sessionFromCtx(r.Context())
	var req struct {
		IncludeCurrent bool `json:"include_current"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil && !errors.Is(err, io.EOF) {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体超出大小上限")
			return
		}
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	var (
		res sql.Result
		err error
	)
	if req.IncludeCurrent {
		res, err = s.store.DB().ExecContext(r.Context(), `DELETE FROM sessions`)
	} else {
		res, err = s.store.DB().ExecContext(r.Context(), `DELETE FROM sessions WHERE id != ?`, current.SessionID)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "批量下线设备失败")
		return
	}
	revoked, _ := res.RowsAffected()
	if req.IncludeCurrent {
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			Secure:   isHTTPSRequest(r, s.cfg.TrustProxy),
			SameSite: http.SameSiteStrictMode,
			MaxAge:   -1,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked_count": revoked, "logged_out_current": req.IncludeCurrent})
}

func (s *Server) handleReauth(w http.ResponseWriter, r *http.Request) {
	if !s.authLimiter.Allow("reauth:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "验证过于频繁，请稍后再试")
		return
	}
	var req struct {
		LoginPassword string `json:"login_password"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	var passHash string
	if err := s.store.DB().QueryRowContext(r.Context(), `SELECT login_password_hash FROM owner_profile WHERE id = 1`).Scan(&passHash); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取账户失败")
		return
	}
	passOK, passErr := engine.VerifySecretArgon2idChecked(req.LoginPassword, passHash)
	if errors.Is(passErr, engine.ErrArgon2Busy) {
		writeErr(w, http.StatusServiceUnavailable, "SERVICE_BUSY", "验证队列繁忙，请几秒后重试")
		return
	}
	if !passOK {
		writeErr(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "登录密码错误")
		return
	}
	current := sessionFromCtx(r.Context())
	nowStr := time.Now().UTC().Format(store.TimeFormatUTC)
	if _, err := s.store.DB().ExecContext(r.Context(), `
		UPDATE sessions SET last_reauth_utc = ?, last_seen_utc = ? WHERE id = ?
	`, nowStr, nowStr, current.SessionID); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "更新验证状态失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reauthenticated": true, "last_reauth_utc": nowStr})
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, rawToken string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    rawToken,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   isHTTPSRequest(r, s.cfg.TrustProxy),
		SameSite: http.SameSiteStrictMode,
	})
}
