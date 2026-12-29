package server

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/store"
	"github.com/afterglow-project/afterglow/internal/webauthn"
)

const (
	maxOwnerPasskeys      = 10
	webAuthnChallengeTTL  = 5 * time.Minute
	maxPasskeyLabelBytes  = 64
	maxCredentialIDLen    = 512
	defaultWebAuthnRPName = "Afterglow"
)

var errWebAuthnNotConfigured = errors.New("server: AFTERGLOW_WEBAUTHN_ORIGIN must be explicitly configured in production mode")

func isLocalhostDomain(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "localhost" || strings.HasSuffix(h, ".localhost")
}

func (s *Server) resolveWebAuthnRP(r *http.Request) (rpID, origin string, err error) {
	if s.cfg.WebAuthnRPID != "" && s.cfg.WebAuthnOrigin == "" {
		return "", "", errWebAuthnNotConfigured
	}
	if s.cfg.WebAuthnOrigin != "" {
		trimmedOrigin := strings.TrimRight(s.cfg.WebAuthnOrigin, "/")
		u, uErr := url.Parse(trimmedOrigin)
		if uErr != nil || u.Scheme == "" || u.Hostname() == "" || u.Path != "" || u.User != nil {
			return "", "", errWebAuthnNotConfigured
		}
		originHost := strings.ToLower(u.Hostname())
		// WebAuthn forbids bare IP literals as RP IDs in real browsers; localhost over HTTP is a valid W3C Secure Context.
		if !s.cfg.DebugMode && net.ParseIP(originHost) != nil {
			return "", "", errWebAuthnNotConfigured
		}
		if !s.cfg.DebugMode && !strings.EqualFold(u.Scheme, "https") && !isLocalhostDomain(originHost) {
			return "", "", errWebAuthnNotConfigured
		}
		rp := strings.ToLower(strings.TrimSpace(s.cfg.WebAuthnRPID))
		if rp == "" {
			rp = originHost
		} else if originHost != rp && !strings.HasSuffix(originHost, "."+rp) {
			return "", "", errWebAuthnNotConfigured
		}
		if !s.cfg.DebugMode && net.ParseIP(rp) != nil {
			return "", "", errWebAuthnNotConfigured
		}
		return rp, trimmedOrigin, nil
	}
	// Fail closed in production: never derive WebAuthn RP ID / Origin from untrusted Host headers!
	if !s.cfg.DebugMode {
		return "", "", errWebAuthnNotConfigured
	}
	scheme := "http"
	if isHTTPSRequest(r, s.cfg.TrustProxy) {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		host = "localhost:8080"
	}
	hostname := host
	if h, _, splitErr := net.SplitHostPort(host); splitErr == nil {
		hostname = h
	}
	return strings.Trim(hostname, "[]"), scheme + "://" + host, nil
}

func (s *Server) issueWebAuthnChallenge(r *http.Request, purpose string, withPRFSalt bool) (challenge, prfSalt string, err error) {
	cBytes, err := agcrypto.RandomBytes(32)
	if err != nil {
		return "", "", err
	}
	challenge = agcrypto.EncodeBase64URL(cBytes)
	if withPRFSalt {
		sBytes, err := agcrypto.RandomBytes(32)
		if err != nil {
			return "", "", err
		}
		prfSalt = agcrypto.EncodeBase64URL(sBytes)
	}
	realNow := time.Now().UTC()
	nowStr := realNow.Format(store.TimeFormatUTC)
	expStr := realNow.Add(webAuthnChallengeTTL).Format(store.TimeFormatUTC)

	err = s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		// Prune expired challenges opportunistically to keep SQLite tiny.
		_, _ = tx.ExecContext(r.Context(), `DELETE FROM webauthn_challenges WHERE expires_utc <= ?`, nowStr)
		_, err := tx.ExecContext(r.Context(), `
			INSERT INTO webauthn_challenges (challenge_hash, purpose, prf_salt_b64url, expires_utc, created_utc)
			VALUES (?, ?, ?, ?, ?)
		`, engine.HashToken("webauthn-chal", challenge), purpose, prfSalt, expStr, nowStr)
		return err
	})
	return challenge, prfSalt, err
}

// consumeWebAuthnChallengeAtomic permanently consumes a single-use challenge in its OWN committed transaction
// BEFORE verifying signatures or executing state transitions, ensuring downstream failures can NEVER roll back consumption.
func (s *Server) consumeWebAuthnChallengeAtomic(r *http.Request, challenge, purpose string) (prfSalt string, ok bool, err error) {
	if strings.TrimSpace(challenge) == "" {
		return "", false, nil
	}
	err = s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		var txErr error
		prfSalt, ok, txErr = consumeWebAuthnChallengeTx(r, tx, challenge, purpose)
		return txErr
	})
	return prfSalt, ok, err
}

func consumeWebAuthnChallengeTx(r *http.Request, tx *sql.Tx, challenge, purpose string) (prfSalt string, ok bool, err error) {
	if strings.TrimSpace(challenge) == "" {
		return "", false, nil
	}
	realNowStr := time.Now().UTC().Format(store.TimeFormatUTC)
	hash := engine.HashToken("webauthn-chal", strings.TrimSpace(challenge))
	var salt string
	err = tx.QueryRowContext(r.Context(), `
		SELECT prf_salt_b64url FROM webauthn_challenges
		WHERE challenge_hash = ? AND purpose = ? AND consumed_utc = '' AND expires_utc > ?
	`, hash, purpose, realNowStr).Scan(&salt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	res, err := tx.ExecContext(r.Context(), `
		UPDATE webauthn_challenges SET consumed_utc = ?
		WHERE challenge_hash = ? AND purpose = ? AND consumed_utc = '' AND expires_utc > ?
	`, realNowStr, hash, purpose, realNowStr)
	if err != nil {
		return "", false, err
	}
	aff, _ := res.RowsAffected()
	return salt, aff == 1, nil
}

type passkeyListItem struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	PRFEnabled  bool     `json:"prf_enabled"`
	PRFSalt     string   `json:"prf_salt_b64url,omitempty"`
	SignCount   int64    `json:"sign_count"`
	Transports  []string `json:"transports"`
	LastUsedUTC string   `json:"last_used_utc"`
	CreatedUTC  string   `json:"created_utc"`
}

func (s *Server) listPasskeyRows(r *http.Request) ([]passkeyListItem, error) {
	rows, err := s.store.DB().QueryContext(r.Context(), `
		SELECT id, label, prf_enabled, prf_salt_b64url, sign_count, transports_json, last_used_utc, created_utc
		FROM owner_passkeys ORDER BY created_utc DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]passkeyListItem, 0)
	for rows.Next() {
		var it passkeyListItem
		var prfInt int
		var transRaw string
		if err := rows.Scan(&it.ID, &it.Label, &prfInt, &it.PRFSalt, &it.SignCount, &transRaw, &it.LastUsedUTC, &it.CreatedUTC); err != nil {
			return nil, err
		}
		it.PRFEnabled = prfInt != 0
		_ = json.Unmarshal([]byte(transRaw), &it.Transports)
		if it.Transports == nil {
			it.Transports = []string{}
		}
		list = append(list, it)
	}
	return list, rows.Err()
}

// Authenticated Owner Passkey Management

func (s *Server) handleListPasskeys(w http.ResponseWriter, r *http.Request) {
	list, err := s.listPasskeyRows(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "查询通行密钥失败")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handlePasskeyRegisterOptions(w http.ResponseWriter, r *http.Request) {
	if !s.authLimiter.Allow("pk-reg-opt:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁，请稍后再试")
		return
	}
	existing, err := s.listPasskeyRows(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取已有通行密钥失败")
		return
	}
	if len(existing) >= maxOwnerPasskeys {
		writeErr(w, http.StatusBadRequest, "PASSKEY_LIMIT_REACHED", "最多绑定 10 枚通行密钥，请先移除旧设备")
		return
	}

	var instanceID, displayName, email string
	if err := s.store.DB().QueryRowContext(r.Context(), `
		SELECT instance_id, display_name, email FROM owner_profile WHERE id = 1
	`).Scan(&instanceID, &displayName, &email); err != nil {
		writeErr(w, http.StatusPreconditionFailed, "NOT_INITIALIZED", "系统尚未初始化")
		return
	}

	rpID, origin, rpErr := s.resolveWebAuthnRP(r)
	if rpErr != nil {
		writeErr(w, http.StatusServiceUnavailable, "WEBAUTHN_NOT_CONFIGURED", "生产环境需先配置 AFTERGLOW_WEBAUTHN_ORIGIN 与 AFTERGLOW_WEBAUTHN_RP_ID 才能启用通行密钥")
		return
	}
	challenge, prfSalt, err := s.issueWebAuthnChallenge(r, "register", true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "生成通行密钥挑战失败")
		return
	}
	userHandle := sha256.Sum256([]byte("afterglow-owner:" + instanceID))

	exclude := make([]map[string]any, 0, len(existing))
	for _, it := range existing {
		exclude = append(exclude, map[string]any{
			"id":         it.ID,
			"type":       "public-key",
			"transports": it.Transports,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"challenge":       challenge,
		"prf_salt_b64url": prfSalt,
		"expected_origin": origin,
		"rp": map[string]any{
			"id":   rpID,
			"name": defaultWebAuthnRPName,
		},
		"user": map[string]any{
			"id":          agcrypto.EncodeBase64URL(userHandle[:]),
			"name":        email,
			"displayName": displayName,
		},
		"pubKeyCredParams": []map[string]any{
			{"type": "public-key", "alg": -7},
			{"type": "public-key", "alg": -8},
			{"type": "public-key", "alg": -257},
		},
		"authenticatorSelection": map[string]any{
			"residentKey":      "preferred",
			"userVerification": "required",
		},
		"attestation":        "none",
		"excludeCredentials": exclude,
	})
}

func (s *Server) handlePasskeyRegisterVerify(w http.ResponseWriter, r *http.Request) {
	if !s.authLimiter.Allow("pk-reg-ver:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁")
		return
	}
	var req struct {
		Challenge              string                    `json:"challenge"`
		ID                     string                    `json:"id"`
		Label                  string                    `json:"label"`
		Transports             []string                  `json:"transports"`
		PRFEnabled             bool                      `json:"prf_enabled"`
		WrappedVaultKEKPasskey *agcrypto.KeyWrapEnvelope `json:"wrapped_vault_kek_passkey"`
		Response               struct {
			ClientDataJSON    string `json:"clientDataJSON"`
			AttestationObject string `json:"attestationObject"`
		} `json:"response"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	credID := strings.TrimSpace(req.ID)
	if credID == "" || len(credID) > maxCredentialIDLen {
		writeErr(w, http.StatusBadRequest, "INVALID_CREDENTIAL_ID", "凭证 ID 无效")
		return
	}
	if _, err := agcrypto.DecodeBase64URL(credID); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_CREDENTIAL_ID", "凭证 ID 必须为无填充 Base64URL")
		return
	}
	wrapJSON := ""
	if req.PRFEnabled {
		if req.WrappedVaultKEKPasskey == nil || !validateKeyWrapEnvelope(*req.WrappedVaultKEKPasskey) {
			writeErr(w, http.StatusBadRequest, "INVALID_WRAPPED_KEY", "启用 PRF 保险箱免密解锁时必须提供有效的 wrapped_vault_kek_passkey")
			return
		}
		raw, _ := json.Marshal(req.WrappedVaultKEKPasskey)
		wrapJSON = string(raw)
	}

	rpID, origin, rpErr := s.resolveWebAuthnRP(r)
	if rpErr != nil {
		writeErr(w, http.StatusServiceUnavailable, "WEBAUTHN_NOT_CONFIGURED", "生产环境需先配置 AFTERGLOW_WEBAUTHN_ORIGIN 与 AFTERGLOW_WEBAUTHN_RP_ID 才能启用通行密钥")
		return
	}
	label := strings.TrimSpace(req.Label)
	if label == "" {
		label = "Face ID / Touch ID 通行密钥"
	}
	label = engine.TruncateUTF8Bytes(label, maxPasskeyLabelBytes)

	var sanitizedTransports []string
	for _, t := range req.Transports {
		switch t {
		case "internal", "hybrid", "usb", "nfc", "ble":
			sanitizedTransports = append(sanitizedTransports, t)
		}
	}
	if sanitizedTransports == nil {
		sanitizedTransports = []string{}
	}
	transJSON, _ := json.Marshal(sanitizedTransports)

	// Permanently consume challenge BEFORE verification so failed registration attempts cannot replay it.
	registeredPRFSalt, chalOK, chalErr := s.consumeWebAuthnChallengeAtomic(r, req.Challenge, "register")
	if chalErr != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "校验注册挑战失败")
		return
	}
	if !chalOK {
		writeErr(w, http.StatusBadRequest, "CHALLENGE_EXPIRED", "通行密钥注册挑战已过期或已使用，请重试")
		return
	}

	reg, vErr := webauthn.VerifyRegistration(webauthn.RegistrationInput{
		ExpectedChallenge: strings.TrimSpace(req.Challenge),
		ExpectedOrigin:    origin,
		ExpectedRPID:      rpID,
		CredentialID:      credID,
		ClientDataJSONB64: req.Response.ClientDataJSON,
		AttestationObjB64: req.Response.AttestationObject,
	})
	if vErr != nil {
		if errors.Is(vErr, webauthn.ErrUserNotVerified) {
			writeErr(w, http.StatusBadRequest, "USER_VERIFICATION_REQUIRED", "必须通过本人生物验证（Face ID / Touch ID / PIN）才能绑定通行密钥")
			return
		}
		log.Printf("afterglow: passkey register verify error: %v", vErr)
		writeErr(w, http.StatusBadRequest, "WEBAUTHN_VERIFY_FAILED", "通行密钥签名校验失败，请重试")
		return
	}

	now := s.engine.Clock().Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		var cnt int
		if err := tx.QueryRowContext(r.Context(), `SELECT COUNT(1) FROM owner_passkeys`).Scan(&cnt); err != nil {
			return err
		}
		if cnt >= maxOwnerPasskeys {
			return errors.New("passkey limit reached")
		}
		pubJSON, err := json.Marshal(reg.PublicKey)
		if err != nil {
			return err
		}
		prfInt := 0
		if req.PRFEnabled {
			prfInt = 1
		}
		if _, err := tx.ExecContext(r.Context(), `
			INSERT INTO owner_passkeys (
				id, label, public_key_json, sign_count, prf_enabled, prf_salt_b64url,
				wrapped_vault_kek_passkey_json, transports_json, created_utc, updated_utc
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, reg.CredentialID, label, string(pubJSON), reg.SignCount, prfInt, registeredPRFSalt,
			wrapJSON, string(transJSON), nowStr, nowStr); err != nil {
			return err
		}

		var epoch int64
		_ = tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err = store.AppendAuditTx(r.Context(), tx, epoch, "OWNER_PASSKEY_REGISTERED", "OWNER", "owner-1", map[string]any{
			"credential_id": reg.CredentialID,
			"label":         label,
			"prf_enabled":   req.PRFEnabled,
			"alg":           reg.PublicKey.Alg,
		}, now)
		return err
	})
	if err != nil {
		log.Printf("afterglow: passkey register error: %v", err)
		writeErr(w, http.StatusConflict, "REGISTER_PASSKEY_FAILED", "绑定通行密钥失败（可能已存在或已达上限）")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":              credID,
		"label":           label,
		"prf_enabled":     req.PRFEnabled,
		"prf_salt_b64url": registeredPRFSalt,
		"created_utc":     nowStr,
	})
}

// handlePasskeyUpdateVaultWrap allows an authenticated Owner to attach or rotate wrapped_vault_kek_passkey
// for an existing Passkey (e.g., enabling PRF Vault Unlock after registration or after Vault KEK rotation).
func (s *Server) handlePasskeyUpdateVaultWrap(w http.ResponseWriter, r *http.Request) {
	if !s.authLimiter.Allow("pk-wrap:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁")
		return
	}
	credID := r.PathValue("id")
	var req struct {
		PRFSaltB64URL          string                   `json:"prf_salt_b64url"`
		WrappedVaultKEKPasskey agcrypto.KeyWrapEnvelope `json:"wrapped_vault_kek_passkey"`
	}
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	if !validateKeyWrapEnvelope(req.WrappedVaultKEKPasskey) {
		writeErr(w, http.StatusBadRequest, "INVALID_WRAPPED_KEY", "wrapped_vault_kek_passkey 格式非法")
		return
	}
	if req.PRFSaltB64URL != "" {
		saltBytes, err := agcrypto.DecodeBase64URL(req.PRFSaltB64URL)
		if err != nil || len(saltBytes) != agcrypto.SaltSize {
			writeErr(w, http.StatusBadRequest, "INVALID_SALT", "prf_salt_b64url 必须为 32 字节 Base64URL")
			return
		}
	}
	wrapJSON, _ := json.Marshal(req.WrappedVaultKEKPasskey)
	now := s.engine.Clock().Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	committedSalt := ""

	err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		var existingSalt string
		if err := tx.QueryRowContext(r.Context(), `SELECT prf_salt_b64url FROM owner_passkeys WHERE id = ?`, credID).Scan(&existingSalt); err != nil {
			return err
		}
		salt := existingSalt
		if req.PRFSaltB64URL != "" {
			salt = req.PRFSaltB64URL
		}
		if salt == "" {
			return errors.New("prf salt required")
		}
		committedSalt = salt
		if _, err := tx.ExecContext(r.Context(), `
			UPDATE owner_passkeys
			SET prf_enabled = 1, prf_salt_b64url = ?, wrapped_vault_kek_passkey_json = ?, updated_utc = ?
			WHERE id = ?
		`, salt, string(wrapJSON), nowStr, credID); err != nil {
			return err
		}
		var epoch int64
		_ = tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err := store.AppendAuditTx(r.Context(), tx, epoch, "OWNER_PASSKEY_VAULT_WRAP_UPDATED", "OWNER", "owner-1", map[string]any{
			"credential_id": credID,
		}, now)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "通行密钥不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "UPDATE_FAILED", "更新通行密钥保险箱绑定失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"updated": true, "prf_enabled": true, "prf_salt_b64url": committedSalt})
}

func (s *Server) handleDeletePasskey(w http.ResponseWriter, r *http.Request) {
	credID := r.PathValue("id")
	now := s.engine.Clock().Now().UTC()
	err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `DELETE FROM owner_passkeys WHERE id = ?`, credID)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff == 0 {
			return sql.ErrNoRows
		}
		var epoch int64
		_ = tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err = store.AppendAuditTx(r.Context(), tx, epoch, "OWNER_PASSKEY_DELETED", "OWNER", "owner-1", map[string]any{
			"credential_id": credID,
		}, now)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "通行密钥不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "DELETE_FAILED", "移除通行密钥失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// Public Passwordless Passkey Login (+ One-Tap PRF Vault Unlock)

func (s *Server) buildAssertionOptions(w http.ResponseWriter, r *http.Request, purpose string) {
	rpID, origin, rpErr := s.resolveWebAuthnRP(r)
	if rpErr != nil {
		writeErr(w, http.StatusServiceUnavailable, "WEBAUTHN_NOT_CONFIGURED", "生产环境需先配置 AFTERGLOW_WEBAUTHN_ORIGIN 与 AFTERGLOW_WEBAUTHN_RP_ID 才能启用通行密钥")
		return
	}
	list, err := s.listPasskeyRows(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "读取通行密钥失败")
		return
	}
	if len(list) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"available": false})
		return
	}
	challenge, _, err := s.issueWebAuthnChallenge(r, purpose, false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "生成挑战失败")
		return
	}
	allow := make([]map[string]any, 0, len(list))
	for _, it := range list {
		entry := map[string]any{
			"id":         it.ID,
			"type":       "public-key",
			"transports": it.Transports,
		}
		// Only include PRF salt on login options (where browser needs evalByCredential for 1-tap vault unlock);
		// check-in options never unlock the vault so omit prf_salt_b64url to minimize metadata exposure.
		if purpose == "auth" && it.PRFEnabled && it.PRFSalt != "" {
			entry["prf_enabled"] = true
			entry["prf_salt_b64url"] = it.PRFSalt
		}
		allow = append(allow, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"available":        true,
		"rp_id":            rpID,
		"expected_origin":  origin,
		"challenge":        challenge,
		"userVerification": "required",
		"allowCredentials": allow,
	})
}

func (s *Server) handlePasskeyLoginOptions(w http.ResponseWriter, r *http.Request) {
	if !s.passkeyPubLimiter.Allow("pk-auth-opt:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁")
		return
	}
	s.buildAssertionOptions(w, r, "auth")
}

type passkeyAssertionRequest struct {
	Challenge      string `json:"challenge"`
	ID             string `json:"id"`
	RememberDevice bool   `json:"remember_device"`
	Response       struct {
		ClientDataJSON    string `json:"clientDataJSON"`
		AuthenticatorData string `json:"authenticatorData"`
		Signature         string `json:"signature"`
	} `json:"response"`
}

func (s *Server) verifyPasskeyAssertionTx(r *http.Request, tx *sql.Tx, rpID, origin string, req passkeyAssertionRequest) (credID string, prfEnabled bool, prfSalt, wrappedKEKPasskey string, err error) {
	credID = strings.TrimSpace(req.ID)
	if credID == "" || len(credID) > maxCredentialIDLen {
		return "", false, "", "", webauthn.ErrInvalidSignature
	}
	if _, decErr := agcrypto.DecodeBase64URL(credID); decErr != nil {
		return "", false, "", "", webauthn.ErrInvalidSignature
	}

	var pubJSON string
	var signCount int64
	var prfInt int
	err = tx.QueryRowContext(r.Context(), `
		SELECT public_key_json, sign_count, prf_enabled, prf_salt_b64url, wrapped_vault_kek_passkey_json
		FROM owner_passkeys WHERE id = ?
	`, credID).Scan(&pubJSON, &signCount, &prfInt, &prfSalt, &wrappedKEKPasskey)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, "", "", webauthn.ErrInvalidSignature
	}
	if err != nil {
		return "", false, "", "", err
	}
	var pub webauthn.PublicKey
	if err := json.Unmarshal([]byte(pubJSON), &pub); err != nil {
		return "", false, "", "", webauthn.ErrInvalidSignature
	}

	res, err := webauthn.VerifyAssertion(webauthn.AssertionInput{
		ExpectedChallenge: strings.TrimSpace(req.Challenge),
		ExpectedOrigin:    origin,
		ExpectedRPID:      rpID,
		StoredPublicKey:   pub,
		StoredSignCount:   uint32(signCount),
		ClientDataJSONB64: req.Response.ClientDataJSON,
		AuthDataB64:       req.Response.AuthenticatorData,
		SignatureB64:      req.Response.Signature,
	})
	if err != nil {
		return "", false, "", "", err
	}

	nowStr := time.Now().UTC().Format(store.TimeFormatUTC)
	if _, err := tx.ExecContext(r.Context(), `
		UPDATE owner_passkeys SET sign_count = ?, last_used_utc = ?, updated_utc = ? WHERE id = ?
	`, res.NewSignCount, nowStr, nowStr, credID); err != nil {
		return "", false, "", "", err
	}
	return credID, prfInt != 0, prfSalt, wrappedKEKPasskey, nil
}

func (s *Server) handlePasskeyLoginVerify(w http.ResponseWriter, r *http.Request) {
	if !s.passkeyPubLimiter.Allow("pk-auth-ver:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "登录尝试过于频繁，请稍后再试")
		return
	}
	rpID, origin, rpErr := s.resolveWebAuthnRP(r)
	if rpErr != nil {
		writeErr(w, http.StatusServiceUnavailable, "WEBAUTHN_NOT_CONFIGURED", "生产环境需先配置 AFTERGLOW_WEBAUTHN_ORIGIN 与 AFTERGLOW_WEBAUTHN_RP_ID 才能启用通行密钥")
		return
	}
	var req passkeyAssertionRequest
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	// Permanently consume single-use challenge BEFORE assertion verification so failures cannot roll back consumption.
	_, chalOK, chalErr := s.consumeWebAuthnChallengeAtomic(r, req.Challenge, "auth")
	if chalErr != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "挑战状态检查失败")
		return
	}
	if !chalOK {
		writeErr(w, http.StatusUnauthorized, "CHALLENGE_EXPIRED", "通行密钥挑战已过期或已使用，请重新验证")
		return
	}

	realNow := time.Now().UTC()
	auditNow := s.engine.Clock().Now().UTC()
	deviceLabel := parseDeviceLabel(r.UserAgent())
	maskedIP := maskIP(normalizedClientKey(r, s.cfg.TrustProxy))
	var (
		credID, sessToken, csrfToken                                 string
		cookieExp                                                    time.Time
		email, displayName, kdfSalt, kdfParams, wrapMaster, ownerPub string
		wrapSignPriv, prfSalt, wrappedKEKPasskey                     string
		prfEnabled                                                   bool
	)

	err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		var vErr error
		credID, prfEnabled, prfSalt, wrappedKEKPasskey, vErr = s.verifyPasskeyAssertionTx(r, tx, rpID, origin, req)
		if vErr != nil {
			return vErr
		}
		if err := tx.QueryRowContext(r.Context(), `
			SELECT email, display_name, vault_kdf_salt_b64url, vault_kdf_params_json,
			       wrapped_vault_kek_master_json, owner_sign_pub_b64url, wrapped_sign_priv_owner_json
			FROM owner_profile WHERE id = 1
		`).Scan(&email, &displayName, &kdfSalt, &kdfParams, &wrapMaster, &ownerPub, &wrapSignPriv); err != nil {
			return err
		}
		var sErr error
		sessToken, csrfToken, cookieExp, sErr = s.createSessionWithOptionsTx(r.Context(), tx, realNow, req.RememberDevice, deviceLabel, maskedIP)
		if sErr != nil {
			return sErr
		}
		var epoch int64
		_ = tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err := store.AppendAuditTx(r.Context(), tx, epoch, "OWNER_PASSKEY_LOGIN", "OWNER", "owner-1", map[string]any{
			"credential_id":   credID,
			"prf_enabled":     prfEnabled,
			"remember_device": req.RememberDevice,
			"device":          deviceLabel,
			"ip":              maskedIP,
		}, auditNow)
		return err
	})
	if errors.Is(err, webauthn.ErrSignCountRegression) {
		writeErr(w, http.StatusForbidden, "SIGN_COUNT_ANOMALY", "通行密钥计数器异常（疑似复制设备），请改用主密码或恢复码登录")
		return
	}
	if errors.Is(err, webauthn.ErrInvalidSignature) || errors.Is(err, webauthn.ErrUserNotVerified) ||
		errors.Is(err, webauthn.ErrRPIDMismatch) || errors.Is(err, webauthn.ErrInvalidClientData) ||
		errors.Is(err, webauthn.ErrInvalidAuthData) {
		writeErr(w, http.StatusUnauthorized, "PASSKEY_AUTH_FAILED", "通行密钥验证未通过")
		return
	}
	if err != nil {
		log.Printf("afterglow: passkey login error: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "通行密钥登录失败")
		return
	}

	s.setSessionCookie(w, r, sessToken, cookieExp)
	resp := map[string]any{
		"csrf_token":               csrfToken,
		"display_name":             displayName,
		"email":                    email,
		"vault_kdf_salt_b64url":    kdfSalt,
		"vault_kdf_params":         json.RawMessage(kdfParams),
		"wrapped_vault_kek_master": json.RawMessage(wrapMaster),
		"owner_sign_pub_b64url":    ownerPub,
		"wrapped_sign_priv_owner":  json.RawMessage(wrapSignPriv),
		"passkey_id":               credID,
		"passkey_prf_enabled":      prfEnabled,
		"passkey_prf_salt_b64url":  prfSalt,
	}
	if prfEnabled && wrappedKEKPasskey != "" {
		resp["wrapped_vault_kek_passkey"] = json.RawMessage(wrappedKEKPasskey)
	}
	writeJSON(w, http.StatusOK, resp)
}

// One-Tap Biometric Owner Active Check-In (dedicated rate-limiter bucket isolated from killSwitchLimiter!)

func (s *Server) handlePasskeyCheckinOptions(w http.ResponseWriter, r *http.Request) {
	if !s.passkeyCheckinLimiter.Allow("pk-chk-opt:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁")
		return
	}
	s.buildAssertionOptions(w, r, "checkin")
}

func (s *Server) handlePasskeyCheckinVerify(w http.ResponseWriter, r *http.Request) {
	if !s.passkeyCheckinLimiter.Allow("pk-chk-ver:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁")
		return
	}
	rpID, origin, rpErr := s.resolveWebAuthnRP(r)
	if rpErr != nil {
		writeErr(w, http.StatusServiceUnavailable, "WEBAUTHN_NOT_CONFIGURED", "生产环境需先配置 AFTERGLOW_WEBAUTHN_ORIGIN 与 AFTERGLOW_WEBAUTHN_RP_ID 才能启用通行密钥")
		return
	}
	var req passkeyAssertionRequest
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	_, chalOK, chalErr := s.consumeWebAuthnChallengeAtomic(r, req.Challenge, "checkin")
	if chalErr != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "挑战状态检查失败")
		return
	}
	if !chalOK {
		writeErr(w, http.StatusUnauthorized, "CHALLENGE_EXPIRED", "签到验证挑战已过期或已使用，请重试")
		return
	}

	var updated *engine.PulseState
	err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		credID, _, _, _, err := s.verifyPasskeyAssertionTx(r, tx, rpID, origin, req)
		if err != nil {
			return err
		}
		var txErr error
		updated, txErr = s.engine.OwnerActiveCheckinTx(r.Context(), tx, "passkey_biometric", "passkey:"+credID)
		return txErr
	})
	if errors.Is(err, webauthn.ErrSignCountRegression) {
		writeErr(w, http.StatusForbidden, "SIGN_COUNT_ANOMALY", "通行密钥计数器异常，请改用控制台或紧急撤回码")
		return
	}
	if errors.Is(err, webauthn.ErrInvalidSignature) || errors.Is(err, webauthn.ErrUserNotVerified) ||
		errors.Is(err, webauthn.ErrRPIDMismatch) || errors.Is(err, webauthn.ErrInvalidClientData) ||
		errors.Is(err, webauthn.ErrInvalidAuthData) {
		writeErr(w, http.StatusUnauthorized, "PASSKEY_AUTH_FAILED", "通行密钥验证未通过")
		return
	}
	if errors.Is(err, engine.ErrAnomalyRequiresResolve) {
		writeErr(w, http.StatusConflict, "ANOMALY_REQUIRES_RESOLVE", "系统处于异常暂停态，需登录控制台核查后显式解除")
		return
	}
	if errors.Is(err, engine.ErrAlreadyReleased) {
		writeErr(w, http.StatusConflict, "ALREADY_RELEASED", "流程已进入释放阶段，无法撤回")
		return
	}
	if err != nil {
		log.Printf("afterglow: passkey checkin error: %v", err)
		writeErr(w, http.StatusConflict, "PASSKEY_CHECKIN_FAILED", "通行密钥签到未能完成")
		return
	}
	writeJSON(w, http.StatusOK, s.pulseReceiptPayload(updated, false))
}

// Authenticated Biometric Step-Up Reauthentication (15-minute fresh-auth window via Face ID / Touch ID)

func (s *Server) handlePasskeyReauthOptions(w http.ResponseWriter, r *http.Request) {
	if !s.authLimiter.Allow("pk-reauth-opt:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁")
		return
	}
	s.buildAssertionOptions(w, r, "reauth")
}

func (s *Server) handlePasskeyReauthVerify(w http.ResponseWriter, r *http.Request) {
	if !s.authLimiter.Allow("pk-reauth-ver:" + normalizedClientKey(r, s.cfg.TrustProxy)) {
		writeErr(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁")
		return
	}
	rpID, origin, rpErr := s.resolveWebAuthnRP(r)
	if rpErr != nil {
		writeErr(w, http.StatusServiceUnavailable, "WEBAUTHN_NOT_CONFIGURED", "生产环境需先配置 AFTERGLOW_WEBAUTHN_ORIGIN 与 AFTERGLOW_WEBAUTHN_RP_ID 才能启用通行密钥")
		return
	}
	var req passkeyAssertionRequest
	if err := decodeJSONBody(w, r, maxJSONBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", "请求体格式无效")
		return
	}
	_, chalOK, chalErr := s.consumeWebAuthnChallengeAtomic(r, req.Challenge, "reauth")
	if chalErr != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "挑战状态检查失败")
		return
	}
	if !chalOK {
		writeErr(w, http.StatusUnauthorized, "CHALLENGE_EXPIRED", "生物复核挑战已过期或已使用，请重试")
		return
	}

	current := sessionFromCtx(r.Context())
	realNowStr := time.Now().UTC().Format(store.TimeFormatUTC)
	auditNow := s.engine.Clock().Now().UTC()
	maskedIP := maskIP(normalizedClientKey(r, s.cfg.TrustProxy))
	var credID string

	errSessionGone := errors.New("session gone")
	err := s.store.WithTx(r.Context(), func(tx *sql.Tx) error {
		var vErr error
		credID, _, _, _, vErr = s.verifyPasskeyAssertionTx(r, tx, rpID, origin, req)
		if vErr != nil {
			return vErr
		}
		res, err := tx.ExecContext(r.Context(), `
			UPDATE sessions SET last_reauth_utc = ?, last_seen_utc = ? WHERE id = ?
		`, realNowStr, realNowStr, current.SessionID)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff == 0 {
			return errSessionGone
		}
		var epoch int64
		_ = tx.QueryRowContext(r.Context(), `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err = store.AppendAuditTx(r.Context(), tx, epoch, "OWNER_PASSKEY_REAUTH", "OWNER", "owner-1", map[string]any{
			"credential_id": credID,
			"ip":            maskedIP,
		}, auditNow)
		return err
	})
	if errors.Is(err, errSessionGone) {
		writeErr(w, http.StatusUnauthorized, "SESSION_EXPIRED", "当前会话已失效，请重新登录")
		return
	}
	if errors.Is(err, webauthn.ErrSignCountRegression) {
		writeErr(w, http.StatusForbidden, "SIGN_COUNT_ANOMALY", "通行密钥计数器异常（疑似复制设备），请改用登录密码复核")
		return
	}
	if errors.Is(err, webauthn.ErrInvalidSignature) || errors.Is(err, webauthn.ErrUserNotVerified) ||
		errors.Is(err, webauthn.ErrRPIDMismatch) || errors.Is(err, webauthn.ErrInvalidClientData) ||
		errors.Is(err, webauthn.ErrInvalidAuthData) {
		writeErr(w, http.StatusUnauthorized, "PASSKEY_AUTH_FAILED", "通行密钥生物复核未通过")
		return
	}
	if err != nil {
		log.Printf("afterglow: passkey reauth error: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "通行密钥复核失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"reauthenticated": true,
		"method":          "passkey",
		"credential_id":   credID,
		"last_reauth_utc": realNowStr,
	})
}
