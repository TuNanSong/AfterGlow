package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/store"
)

func TestDeploymentModeSetupAndPolicySwitchHTTP(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	clk := NewAdjustableClock()
	eng := engine.New(st, clk, &engine.MockSMTPProvider{Store: st, Clock: clk}, nil)
	srv := New(st, eng, Config{
		BootstrapToken:        "AGBOOT-DEPLOY-MODE-HTTP",
		DebugMode:             true,
		AllowInsecureWebhooks: true,
		AdjustableClk:         clk,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	salt, _ := agcrypto.RandomBytes(agcrypto.SaltSize)
	kek, _ := agcrypto.RandomBytes(agcrypto.KeySize256)
	recCode, _ := agcrypto.RandomBytes(agcrypto.KeySize256)
	recAuth, recWrapKey, _ := agcrypto.DeriveRecoverySubkeys(recCode)
	masterKEK, _ := agcrypto.DeriveArgon2idKey([]byte("MacStandalonePass-2026!"), salt, agcrypto.DefaultArgon2idParams())
	wrapMaster, _ := agcrypto.WrapKeyWithKEK(masterKEK, kek, []byte("wrap-master"))
	wrapRec, _ := agcrypto.WrapKeyWithKEK(recWrapKey, kek, []byte("wrap-rec"))
	pub, priv, _ := agcrypto.GenerateOwnerSignKeyPair()
	wrapPriv, _ := agcrypto.WrapKeyWithKEK(kek, priv.Seed(), []byte("wrap-sign-priv"))

	makeSetupBody := func(mode string) []byte {
		b, _ := json.Marshal(map[string]any{
			"bootstrap_token":            "AGBOOT-DEPLOY-MODE-HTTP",
			"display_name":               "Mac Owner",
			"email":                      "mac-owner@example.com",
			"login_password":             "StrongLoginPass-2026!",
			"vault_kdf_salt_b64url":      agcrypto.EncodeBase64URL(salt),
			"vault_kdf_params":           agcrypto.DefaultArgon2idParams(),
			"wrapped_vault_kek_master":   wrapMaster,
			"wrapped_vault_kek_recovery": wrapRec,
			"recovery_auth_key_b64url":   agcrypto.EncodeBase64URL(recAuth),
			"owner_sign_pub_b64url":      agcrypto.EncodeBase64URL(pub),
			"wrapped_sign_priv_owner":    wrapPriv,
			"kill_switch_code":           "AGKS-1234567890ABCDEF",
			"solo_mode":                  true,
			"deployment_mode":            mode,
		})
		return b
	}

	// 1. Invalid deployment_mode must be rejected with 400
	badResp, err := http.Post(ts.URL+"/api/v1/auth/setup", "application/json", bytes.NewReader(makeSetupBody("INVALID_MODE")))
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid deployment_mode, got %d", badResp.StatusCode)
	}

	// 2. Setup directly in MAC_STANDALONE mode
	setupResp, err := http.Post(ts.URL+"/api/v1/auth/setup", "application/json", bytes.NewReader(makeSetupBody("MAC_STANDALONE")))
	if err != nil {
		t.Fatal(err)
	}
	defer setupResp.Body.Close()
	if setupResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 on MAC_STANDALONE setup, got %d", setupResp.StatusCode)
	}
	var setupPayload struct {
		OK   bool `json:"ok"`
		Data struct {
			CSRFToken string `json:"csrf_token"`
		} `json:"data"`
	}
	if err := json.NewDecoder(setupResp.Body).Decode(&setupPayload); err != nil {
		t.Fatal(err)
	}
	cookies := setupResp.Cookies()

	// 3. Verify GET /api/v1/pulse/status exposes MAC_STANDALONE + DESKTOP_SLEEP_TOLERANT + active_executor_agent_count
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/pulse/status", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	stResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer stResp.Body.Close()
	var statusBody struct {
		OK   bool `json:"ok"`
		Data struct {
			Pulse struct {
				DeploymentMode  string `json:"deployment_mode"`
				RuntimeProfile  string `json:"runtime_profile"`
				MaxClockJumpSec int64  `json:"max_clock_jump_sec"`
			} `json:"pulse"`
			ActiveExecutorAgentCount int64 `json:"active_executor_agent_count"`
		} `json:"data"`
	}
	if err := json.NewDecoder(stResp.Body).Decode(&statusBody); err != nil {
		t.Fatal(err)
	}
	if statusBody.Data.Pulse.DeploymentMode != engine.DeploymentModeMacStandalone ||
		statusBody.Data.Pulse.RuntimeProfile != engine.RuntimeProfileDesktopSleepTolerant ||
		statusBody.Data.Pulse.MaxClockJumpSec != engine.DesktopSleepDefaultClockJumpSec {
		t.Fatalf("unexpected pulse status after setup: %+v", statusBody.Data.Pulse)
	}

	// 4. Switch to CLOUD_ONLY via PUT /api/v1/pulse/policy -> atomically flips to SERVER_24X7 (24h jump guard)
	polBytes, _ := json.Marshal(map[string]any{
		"deployment_mode":         "CLOUD_ONLY",
		"heartbeat_interval_sec":  14 * 86400,
		"warning_duration_sec":    3 * 86400,
		"grace_duration_sec":      3 * 86400,
		"objection_duration_sec":  1 * 86400,
		"max_passive_streak_sec":  90 * 86400,
		"required_witness_quorum": 0,
		"confirm_no_witness_risk": true,
		"solo_mode":               true,
	})
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/pulse/policy", bytes.NewReader(polBytes))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.Header.Set("X-CSRF-Token", setupPayload.Data.CSRFToken)
	for _, c := range cookies {
		putReq.AddCookie(c)
	}
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatal(err)
	}
	defer putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on policy deployment_mode switch, got %d", putResp.StatusCode)
	}
	var updatedBody struct {
		OK   bool              `json:"ok"`
		Data engine.PulseState `json:"data"`
	}
	if err := json.NewDecoder(putResp.Body).Decode(&updatedBody); err != nil {
		t.Fatal(err)
	}
	if updatedBody.Data.DeploymentMode != engine.DeploymentModeCloudOnly ||
		updatedBody.Data.RuntimeProfile != engine.RuntimeProfileServer24x7 ||
		updatedBody.Data.MaxClockJumpSec != engine.Server24x7DefaultClockJumpSec {
		t.Fatalf("unexpected pulse after CLOUD_ONLY switch: %+v", updatedBody.Data)
	}
}
