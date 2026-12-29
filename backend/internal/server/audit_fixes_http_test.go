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

func TestRevokeAllSessionsRejectsMalformedJSONWithoutDeletingSessions(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	eng := engine.New(st, engine.RealClock{}, &engine.MockSMTPProvider{Store: st, Clock: engine.RealClock{}}, nil)
	srv := New(st, eng, Config{BootstrapToken: "AGBOOT-audit-test", DebugMode: true})
	handler := srv.Handler()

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
		) VALUES (1, 'inst-audit', 'Owner', 'owner@example.com', ?, 's', '{}', '{}', '{}', 'r', 'p', '{}', ?, ?, ?)
	`, passHash, ksHash, nowStr, nowStr); err != nil {
		t.Fatalf("seed owner: %v", err)
	}

	login := func() ([]*http.Cookie, string) {
		body := `{"email":"owner@example.com","login_password":"owner-login-password-12345"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
		}
		var env struct {
			OK   bool `json:"ok"`
			Data struct {
				CSRFToken string `json:"csrf_token"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode login: %v", err)
		}
		return rec.Result().Cookies(), env.Data.CSRFToken
	}

	cookies1, csrf1 := login()
	_, _ = login() // second active session

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/sessions/revoke-all", bytes.NewBufferString(`{"include_current":`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf1)
	for _, c := range cookies1 {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 INVALID_JSON, got %d: %s", rec.Code, rec.Body.String())
	}

	var count int
	if err := st.DB().QueryRow(`SELECT COUNT(1) FROM sessions`).Scan(&count); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if count != 2 {
		t.Fatalf("malformed JSON must NOT delete any sessions, expected 2 remaining, got %d", count)
	}
}

func TestExternalChannelTestUsesUnifiedErrorEnvelope(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Point channel to a local server that always returns HTTP 500
	badUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"errcode":500,"errmsg":"upstream rejected"}`))
	}))
	defer badUpstream.Close()

	eng := engine.New(st, engine.RealClock{}, &engine.MockSMTPProvider{Store: st, Clock: engine.RealClock{}}, nil)
	eng.SetNotificationDispatcher(engine.NewHTTPNotificationDispatcher(true))
	srv := New(st, eng, Config{BootstrapToken: "AGBOOT-audit-test-2", DebugMode: true})
	handler := srv.Handler()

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
		) VALUES (1, 'inst-audit2', 'Owner', 'owner@example.com', ?, 's', '{}', '{}', '{}', 'r', 'p', '{}', ?, ?, ?)
	`, passHash, ksHash, nowStr, nowStr); err != nil {
		t.Fatalf("seed owner: %v", err)
	}

	loginBody := `{"email":"owner@example.com","login_password":"owner-login-password-12345"}`
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(loginBody))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	handler.ServeHTTP(loginRec, loginReq)
	var loginEnv struct {
		Data struct {
			CSRFToken string `json:"csrf_token"`
		} `json:"data"`
	}
	_ = json.Unmarshal(loginRec.Body.Bytes(), &loginEnv)
	cookies := loginRec.Result().Cookies()

	// Create notification channel pointing to failing upstream
	createBody, _ := json.Marshal(map[string]any{
		"label":        "FailWebhook",
		"kind":         "CUSTOM_WEBHOOK",
		"stage_filter": "ALL",
		"endpoint_url": badUpstream.URL,
		"enabled":      true,
	})
	cReq := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/channels", bytes.NewReader(createBody))
	cReq.Header.Set("Content-Type", "application/json")
	cReq.Header.Set("X-CSRF-Token", loginEnv.Data.CSRFToken)
	for _, c := range cookies {
		cReq.AddCookie(c)
	}
	cRec := httptest.NewRecorder()
	handler.ServeHTTP(cRec, cReq)
	if cRec.Code != http.StatusCreated {
		t.Fatalf("create channel failed: %d %s", cRec.Code, cRec.Body.String())
	}
	var cEnv struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(cRec.Body.Bytes(), &cEnv)

	tReq := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/channels/"+cEnv.Data.ID+"/test", nil)
	tReq.Header.Set("X-CSRF-Token", loginEnv.Data.CSRFToken)
	for _, c := range cookies {
		tReq.AddCookie(c)
	}
	tRec := httptest.NewRecorder()
	handler.ServeHTTP(tRec, tReq)
	if tRec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d: %s", tRec.Code, tRec.Body.String())
	}
	var env struct {
		OK    bool `json:"ok"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(tRec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	if env.OK {
		t.Fatalf("expected unified error envelope ok=false, got body: %s", tRec.Body.String())
	}
	if env.Error == nil || env.Error.Code != "NOTIFY_TEST_FAILED" || env.Error.Message == "" {
		t.Fatalf("expected NOTIFY_TEST_FAILED with actionable message, got: %s", tRec.Body.String())
	}
}
