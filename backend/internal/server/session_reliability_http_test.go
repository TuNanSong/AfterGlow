package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/store"
)

func TestRememberDeviceSessionManagementReauthAndKillSwitchIdempotency(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	eng := engine.New(st, engine.RealClock{}, &engine.MockSMTPProvider{Store: st, Clock: engine.RealClock{}}, nil)
	srv := New(st, eng, Config{BootstrapToken: "AGBOOT-test-step3", DebugMode: true})
	handler := srv.Handler()

	// 1. Setup owner account
	nowStr := time.Now().UTC().Format(store.TimeFormatUTC)
	passHash, err := engine.HashSecretArgon2id("owner-login-password-12345")
	if err != nil {
		t.Fatal(err)
	}
	ksHash, err := engine.HashSecretArgon2id("AGKS-1234567890abcdef123456")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`
		INSERT INTO owner_profile (
			id, instance_id, display_name, email, login_password_hash,
			vault_kdf_salt_b64url, vault_kdf_params_json, wrapped_vault_kek_master_json,
			wrapped_vault_kek_recovery_json, recovery_auth_key_hash, owner_sign_pub_b64url,
			wrapped_sign_priv_owner_json, kill_switch_hash, created_utc, updated_utc
		) VALUES (1, 'inst-s3', 'Owner', 'owner@example.com', ?, 's', '{}', '{}', '{}', 'r', 'p', '{}', ?, ?, ?)
	`, passHash, ksHash, nowStr, nowStr); err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	if _, err := st.DB().Exec(`
		UPDATE pulse_state SET status = 'WARNING', state_epoch = 1, last_alive_utc = ?, last_active_checkin_utc = ?, heartbeat_interval_sec = 86400
		WHERE id = 1
	`, nowStr, nowStr); err != nil {
		t.Fatalf("seed pulse: %v", err)
	}

	// 2. Login with remember_device=true from iPhone UA
	loginBody := `{"email":"owner@example.com","login_password":"owner-login-password-12345","remember_device":true}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(loginBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Safari/604.1")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected session cookie")
	}
	sessCookie := cookies[0]
	var loginEnv struct {
		OK   bool `json:"ok"`
		Data struct {
			CSRFToken string `json:"csrf_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &loginEnv); err != nil || !loginEnv.OK {
		t.Fatalf("decode login: %v", err)
	}

	// 3. List sessions returns current remember_device iPhone session
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/sessions", nil)
	listReq.AddCookie(sessCookie)
	listRec := httptest.NewRecorder()
	handler.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list sessions failed: %d %s", listRec.Code, listRec.Body.String())
	}
	var listEnv struct {
		OK   bool `json:"ok"`
		Data []struct {
			ID             string `json:"id"`
			IsCurrent      bool   `json:"is_current"`
			RememberDevice bool   `json:"remember_device"`
			DeviceLabel    string `json:"device_label"`
		} `json:"data"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listEnv); err != nil || len(listEnv.Data) != 1 {
		t.Fatalf("unexpected sessions payload: %s", listRec.Body.String())
	}
	if !listEnv.Data[0].RememberDevice || !listEnv.Data[0].IsCurrent || listEnv.Data[0].DeviceLabel != "iPhone · Safari" {
		t.Fatalf("unexpected session metadata: %+v", listEnv.Data[0])
	}

	// 4. Simulate stale last_reauth_utc (> 15m ago) -> high-sensitivity policy change must require REAUTH_REQUIRED
	staleReauth := time.Now().UTC().Add(-30 * time.Minute).Format(store.TimeFormatUTC)
	if _, err := st.DB().Exec(`UPDATE sessions SET last_reauth_utc = ? WHERE id = ?`, staleReauth, listEnv.Data[0].ID); err != nil {
		t.Fatal(err)
	}
	polReq := httptest.NewRequest(http.MethodPut, "/api/v1/pulse/policy", bytes.NewBufferString(`{"heartbeat_interval_sec":86400}`))
	polReq.Header.Set("Content-Type", "application/json")
	polReq.Header.Set("X-CSRF-Token", loginEnv.Data.CSRFToken)
	polReq.AddCookie(sessCookie)
	polRec := httptest.NewRecorder()
	handler.ServeHTTP(polRec, polReq)
	if polRec.Code != http.StatusForbidden || !bytes.Contains(polRec.Body.Bytes(), []byte("REAUTH_REQUIRED")) {
		t.Fatalf("expected 403 REAUTH_REQUIRED, got %d %s", polRec.Code, polRec.Body.String())
	}

	// 5. Reauth refreshes last_reauth_utc
	reauthReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/reauth", bytes.NewBufferString(`{"login_password":"owner-login-password-12345"}`))
	reauthReq.Header.Set("Content-Type", "application/json")
	reauthReq.Header.Set("X-CSRF-Token", loginEnv.Data.CSRFToken)
	reauthReq.AddCookie(sessCookie)
	reauthRec := httptest.NewRecorder()
	handler.ServeHTTP(reauthRec, reauthReq)
	if reauthRec.Code != http.StatusOK {
		t.Fatalf("reauth failed: %d %s", reauthRec.Code, reauthRec.Body.String())
	}

	// 6. Kill-switch idempotency + full receipt (next_deadline_utc & already_applied on retry)
	ksPayload := `{"kill_switch_code":"AGKS-1234567890abcdef123456"}`
	for attempt := 1; attempt <= 2; attempt++ {
		ksReq := httptest.NewRequest(http.MethodPost, "/api/v1/pulse/kill-switch", bytes.NewBufferString(ksPayload))
		ksReq.Header.Set("Content-Type", "application/json")
		ksReq.Header.Set("Idempotency-Key", "ks-mobile-retry-001")
		ksRec := httptest.NewRecorder()
		handler.ServeHTTP(ksRec, ksReq)
		if ksRec.Code != http.StatusOK {
			t.Fatalf("kill-switch attempt %d failed: %d %s", attempt, ksRec.Code, ksRec.Body.String())
		}
		var ksEnv struct {
			OK   bool `json:"ok"`
			Data struct {
				Status          string `json:"status"`
				NextDeadlineUTC string `json:"next_deadline_utc"`
				AlreadyApplied  bool   `json:"already_applied"`
			} `json:"data"`
		}
		if err := json.Unmarshal(ksRec.Body.Bytes(), &ksEnv); err != nil {
			t.Fatal(err)
		}
		if ksEnv.Data.Status != "ACTIVE" || ksEnv.Data.NextDeadlineUTC == "" {
			t.Fatalf("unexpected kill-switch receipt on attempt %d: %+v", attempt, ksEnv.Data)
		}
		if attempt == 2 && !ksEnv.Data.AlreadyApplied {
			t.Fatalf("expected already_applied=true on second attempt with same Idempotency-Key")
		}
	}
}
