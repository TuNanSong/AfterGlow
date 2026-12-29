package server

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/store"
	"github.com/afterglow-project/afterglow/internal/webauthn"
)

func testCBORUint(major byte, n uint64) []byte {
	var b bytes.Buffer
	m := major << 5
	switch {
	case n < 24:
		b.WriteByte(m | byte(n))
	case n <= 0xFF:
		b.WriteByte(m | 24)
		b.WriteByte(byte(n))
	default:
		b.WriteByte(m | 25)
		_ = binary.Write(&b, binary.BigEndian, uint16(n))
	}
	return b.Bytes()
}

func testCBORInt(n int64) []byte {
	if n >= 0 {
		return testCBORUint(0, uint64(n))
	}
	return testCBORUint(1, uint64(-1-n))
}

func testCBORBytes(p []byte) []byte {
	return append(testCBORUint(2, uint64(len(p))), p...)
}

func testCBORText(s string) []byte {
	return append(testCBORUint(3, uint64(len(s))), []byte(s)...)
}

func TestPasskeyPRFVaultUnlockBiometricCheckinAndAgentHTTPFlow(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "afterglow-passkey-agent.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	adjClk := NewAdjustableClock()
	eng := engine.New(st, adjClk, &engine.MockSMTPProvider{Store: st, Clock: adjClk}, nil)
	srv := New(st, eng, Config{
		BootstrapToken: "AGBOOT-passkey-test-1",
		DebugMode:      true,
		AdjustableClk:  adjClk,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	u, _ := url.Parse(ts.URL)
	rpID := u.Hostname()
	origin := ts.URL

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	// 1. Setup Owner
	ownerPub, ownerPriv, _ := agcrypto.GenerateOwnerSignKeyPair()
	vaultKEK, _ := agcrypto.RandomBytes(32)
	masterSalt, _ := agcrypto.RandomBytes(32)
	masterKEK, _ := agcrypto.DeriveArgon2idKey([]byte("StrongVaultMasterPassphrase!2026"), masterSalt, agcrypto.DefaultArgon2idParams())
	recCode, _ := agcrypto.RandomBytes(32)
	recAuth, recKEK, _ := agcrypto.DeriveRecoverySubkeys(recCode)
	kekAAD := agcrypto.LenPrefix([]byte("afterglow-vault-kek-v1"))
	wrapMaster, _ := agcrypto.WrapKeyWithKEK(masterKEK, vaultKEK, kekAAD)
	wrapRec, _ := agcrypto.WrapKeyWithKEK(recKEK, vaultKEK, kekAAD)
	signPrivNonce, signPrivCT, _ := agcrypto.SealAES256GCM(vaultKEK, ownerPriv.Seed(), agcrypto.LenPrefix([]byte("afterglow-sign-priv-v1")))

	resp, setupOut := postJSON(t, client, ts.URL+"/api/v1/auth/setup", "", map[string]any{
		"bootstrap_token":            "AGBOOT-passkey-test-1",
		"display_name":               "测试用户",
		"email":                      "owner@afterglow.dev",
		"login_password":             "StrongLoginPassword!2026",
		"vault_kdf_salt_b64url":      agcrypto.EncodeBase64URL(masterSalt),
		"vault_kdf_params":           agcrypto.DefaultArgon2idParams(),
		"wrapped_vault_kek_master":   wrapMaster,
		"wrapped_vault_kek_recovery": wrapRec,
		"recovery_auth_key_b64url":   agcrypto.EncodeBase64URL(recAuth),
		"owner_sign_pub_b64url":      agcrypto.EncodeBase64URL(ownerPub),
		"wrapped_sign_priv_owner": agcrypto.KeyWrapEnvelope{
			NonceB64URL:      agcrypto.EncodeBase64URL(signPrivNonce),
			CiphertextB64URL: agcrypto.EncodeBase64URL(signPrivCT),
		},
		"kill_switch_code": "AGKS-high-entropy-kill-switch-99",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup failed: %d %+v", resp.StatusCode, setupOut)
	}
	csrf := setupOut["data"].(map[string]any)["csrf_token"].(string)

	// 2. Register a Passkey with WebAuthn PRF wrapping Owner_Vault_KEK!
	resp, optOut := postJSON(t, client, ts.URL+"/api/v1/auth/passkeys/register/options", csrf, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("passkey register options failed: %d %+v", resp.StatusCode, optOut)
	}
	optData := optOut["data"].(map[string]any)
	regChal := optData["challenge"].(string)
	prfSaltB64 := optData["prf_salt_b64url"].(string)
	prfSalt, _ := agcrypto.DecodeBase64URL(prfSaltB64)

	// Simulate authenticator Touch ID + WebAuthn PRF output (32 bytes deterministic local secret)
	ecPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	xb, yb := make([]byte, 32), make([]byte, 32)
	ecPriv.X.FillBytes(xb)
	ecPriv.Y.FillBytes(yb)
	var cose bytes.Buffer
	cose.Write(testCBORUint(5, 5))
	cose.Write(testCBORInt(1))
	cose.Write(testCBORInt(2))
	cose.Write(testCBORInt(3))
	cose.Write(testCBORInt(-7))
	cose.Write(testCBORInt(-1))
	cose.Write(testCBORInt(1))
	cose.Write(testCBORInt(-2))
	cose.Write(testCBORBytes(xb))
	cose.Write(testCBORInt(-3))
	cose.Write(testCBORBytes(yb))

	credIDBytes := []byte("macbook-touchid-cred-001")
	credID := agcrypto.EncodeBase64URL(credIDBytes)
	rpHash := sha256.Sum256([]byte(rpID))
	var authData bytes.Buffer
	authData.Write(rpHash[:])
	authData.WriteByte(webauthn.FlagUserPresent | webauthn.FlagUserVerified | webauthn.FlagAttestedData)
	_ = binary.Write(&authData, binary.BigEndian, uint32(0))
	authData.Write(make([]byte, 16))
	_ = binary.Write(&authData, binary.BigEndian, uint16(len(credIDBytes)))
	authData.Write(credIDBytes)
	authData.Write(cose.Bytes())
	var att bytes.Buffer
	att.Write(testCBORUint(5, 2))
	att.Write(testCBORText("fmt"))
	att.Write(testCBORText("none"))
	att.Write(testCBORText("authData"))
	att.Write(testCBORBytes(authData.Bytes()))

	cdRegRaw, _ := json.Marshal(map[string]any{"type": "webauthn.create", "challenge": regChal, "origin": origin, "crossOrigin": false})
	prfOutput, _ := agcrypto.RandomBytes(32)
	passkeyKEK, err := agcrypto.DerivePasskeyKEK(prfOutput, prfSalt)
	if err != nil {
		t.Fatal(err)
	}
	wrappedVaultKEKByPasskey, err := agcrypto.WrapKeyWithKEK(passkeyKEK, vaultKEK, agcrypto.BuildPasskeyVaultKEKAAD(credID))
	if err != nil {
		t.Fatal(err)
	}

	resp, regVerifyOut := postJSON(t, client, ts.URL+"/api/v1/auth/passkeys/register/verify", csrf, map[string]any{
		"challenge":                 regChal,
		"id":                        credID,
		"label":                     "MacBook Pro Touch ID",
		"transports":                []string{"internal", "hybrid"},
		"prf_enabled":               true,
		"wrapped_vault_kek_passkey": wrappedVaultKEKByPasskey,
		"response": map[string]any{
			"clientDataJSON":    agcrypto.EncodeBase64URL(cdRegRaw),
			"attestationObject": agcrypto.EncodeBase64URL(att.Bytes()),
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("passkey register verify failed: %d %+v", resp.StatusCode, regVerifyOut)
	}

	// Bootstrap must now advertise passkey_available = true!
	resp, bootOut := getJSON(t, client, ts.URL+"/api/v1/system/bootstrap")
	if bootOut["data"].(map[string]any)["passkey_available"] != true {
		t.Fatalf("expected bootstrap passkey_available=true, got %+v", bootOut)
	}

	// 3. Logout and perform ONE-TAP PASSKEY LOGIN + PRF VAULT UNLOCK on a fresh unauthenticated client!
	jar2, _ := cookiejar.New(nil)
	freshClient := &http.Client{Jar: jar2}
	resp, loginOptOut := postJSON(t, freshClient, ts.URL+"/api/v1/auth/passkeys/login/options", "", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("passkey login options failed: %d", resp.StatusCode)
	}
	loginChal := loginOptOut["data"].(map[string]any)["challenge"].(string)

	signAssertion := func(chal string) map[string]any {
		cdRaw, _ := json.Marshal(map[string]any{"type": "webauthn.get", "challenge": chal, "origin": origin, "crossOrigin": false})
		cdHash := sha256.Sum256(cdRaw)
		var ad bytes.Buffer
		ad.Write(rpHash[:])
		ad.WriteByte(webauthn.FlagUserPresent | webauthn.FlagUserVerified)
		_ = binary.Write(&ad, binary.BigEndian, uint32(0))
		signed := append(append([]byte{}, ad.Bytes()...), cdHash[:]...)
		digest := sha256.Sum256(signed)
		sig, _ := ecdsa.SignASN1(rand.Reader, ecPriv, digest[:])
		return map[string]any{
			"challenge": chal,
			"id":        credID,
			"response": map[string]any{
				"clientDataJSON":    agcrypto.EncodeBase64URL(cdRaw),
				"authenticatorData": agcrypto.EncodeBase64URL(ad.Bytes()),
				"signature":         agcrypto.EncodeBase64URL(sig),
			},
		}
	}

	resp, loginRes := postJSON(t, freshClient, ts.URL+"/api/v1/auth/passkeys/login/verify", "", signAssertion(loginChal))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("passkey login verify failed: %d %+v", resp.StatusCode, loginRes)
	}
	loginData := loginRes["data"].(map[string]any)
	csrf2 := loginData["csrf_token"].(string)
	if loginData["passkey_prf_enabled"] != true {
		t.Fatalf("expected passkey_prf_enabled=true")
	}

	// Verify browser can unwrap Owner_Vault_KEK locally with ZERO typed password!
	wrapBytes, _ := json.Marshal(loginData["wrapped_vault_kek_passkey"])
	var gotWrap agcrypto.KeyWrapEnvelope
	_ = json.Unmarshal(wrapBytes, &gotWrap)
	gotSalt, _ := agcrypto.DecodeBase64URL(loginData["passkey_prf_salt_b64url"].(string))
	derivedKEK, _ := agcrypto.DerivePasskeyKEK(prfOutput, gotSalt)
	unwrappedVaultKEK, err := agcrypto.UnwrapKeyWithKEK(derivedKEK, gotWrap, agcrypto.BuildPasskeyVaultKEKAAD(credID))
	if err != nil || !bytes.Equal(unwrappedVaultKEK, vaultKEK) {
		t.Fatalf("PRF Vault KEK unwrap mismatch: err=%v", err)
	}

	// 3b. Verify biometric Passkey Step-Up Reauth (/api/v1/auth/passkeys/reauth/*) refreshes fresh-auth window
	resp, reauthOpt := postJSON(t, freshClient, ts.URL+"/api/v1/auth/passkeys/reauth/options", csrf2, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("passkey reauth options failed: %d %+v", resp.StatusCode, reauthOpt)
	}
	reauthChal := reauthOpt["data"].(map[string]any)["challenge"].(string)
	resp, reauthRes := postJSON(t, freshClient, ts.URL+"/api/v1/auth/passkeys/reauth/verify", csrf2, signAssertion(reauthChal))
	if resp.StatusCode != http.StatusOK || reauthRes["data"].(map[string]any)["reauthenticated"] != true || reauthRes["data"].(map[string]any)["method"] != "passkey" {
		t.Fatalf("passkey reauth verify failed: %d %+v", resp.StatusCode, reauthRes)
	}

	// 4. Advance into WARNING and perform ONE-TAP BIOMETRIC PASSKEY CHECK-IN (no login/password needed!)
	resp, _ = putJSON(t, freshClient, ts.URL+"/api/v1/pulse/policy", csrf2, map[string]any{
		"heartbeat_interval_sec":  60,
		"warning_duration_sec":    60,
		"grace_duration_sec":      60,
		"objection_duration_sec":  60,
		"max_passive_streak_sec":  300,
		"required_witness_quorum": 0,
		"confirm_no_witness_risk": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("policy update failed: %d", resp.StatusCode)
	}
	resp, _ = postJSON(t, freshClient, ts.URL+"/api/v1/debug/advance-clock", csrf2, map[string]any{"seconds": 90})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("advance clock failed: %d", resp.StatusCode)
	}

	anonClient := &http.Client{}
	// Verify /healthz lightweight liveness probe
	hResp, err := anonClient.Get(ts.URL + "/healthz")
	if err != nil || hResp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz failed: resp=%v err=%v", hResp, err)
	}
	hResp.Body.Close()

	resp, chkOpt := postJSON(t, anonClient, ts.URL+"/api/v1/pulse/passkey-checkin/options", "", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("passkey checkin options failed: %d", resp.StatusCode)
	}
	chkData := chkOpt["data"].(map[string]any)
	// Verify prf_salt_b64url is NOT leaked on check-in options!
	allowCreds := chkData["allowCredentials"].([]any)
	if _, leaked := allowCreds[0].(map[string]any)["prf_salt_b64url"]; leaked {
		t.Fatalf("passkey-checkin/options must NOT expose prf_salt_b64url")
	}
	chkChal := chkData["challenge"].(string)

	// Verify a failed assertion permanently consumes the challenge (anti-rollback single-use)!
	badAssertion := signAssertion(chkChal)
	badAssertion["response"].(map[string]any)["signature"] = agcrypto.EncodeBase64URL([]byte("forged-signature"))
	resp, _ = postJSON(t, anonClient, ts.URL+"/api/v1/pulse/passkey-checkin/verify", "", badAssertion)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on forged passkey signature, got %d", resp.StatusCode)
	}
	// Replaying the SAME challenge with a valid signature MUST now fail as CHALLENGE_EXPIRED!
	resp, replayRes := postJSON(t, anonClient, ts.URL+"/api/v1/pulse/passkey-checkin/verify", "", signAssertion(chkChal))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected consumed challenge replay to fail 401, got %d %+v", resp.StatusCode, replayRes)
	}

	// Now fetch a fresh challenge and complete one-tap biometric check-in cleanly!
	resp, chkOpt2 := postJSON(t, anonClient, ts.URL+"/api/v1/pulse/passkey-checkin/options", "", map[string]any{})
	chkChal2 := chkOpt2["data"].(map[string]any)["challenge"].(string)
	resp, chkRes := postJSON(t, anonClient, ts.URL+"/api/v1/pulse/passkey-checkin/verify", "", signAssertion(chkChal2))
	if resp.StatusCode != http.StatusOK || chkRes["data"].(map[string]any)["status"] != "ACTIVE" {
		t.Fatalf("biometric passkey checkin failed: %d %+v", resp.StatusCode, chkRes)
	}

	// Verify production mode (DebugMode=false, WebAuthnOrigin="") fails closed with 503 WEBAUTHN_NOT_CONFIGURED!
	prodSrv := New(st, eng, Config{BootstrapToken: "", DebugMode: false})
	prodTS := httptest.NewServer(prodSrv.Handler())
	t.Cleanup(prodTS.Close)
	resp, prodOpt := postJSON(t, anonClient, prodTS.URL+"/api/v1/auth/passkeys/login/options", "", map[string]any{})
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 WEBAUTHN_NOT_CONFIGURED in production without WebAuthnOrigin, got %d %+v", resp.StatusCode, prodOpt)
	}

	// 5. Verify new AGENT recipient + new asset_finance category + Agent REST API flow
	agentCK, _ := agcrypto.RandomBytes(32)
	agentCKID, _ := agcrypto.ComputeClaimKeyID(agentCK)
	resp, rcptRes := postJSON(t, freshClient, ts.URL+"/api/v1/recipients", csrf2, map[string]any{
		"label":          "Local Mac Agent",
		"recipient_kind": "AGENT",
		"claim_key_id":   agentCKID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create AGENT recipient failed: %d %+v", resp.StatusCode, rcptRes)
	}
	agentRcptID := rcptRes["data"].(map[string]any)["id"].(string)

	resp, agentRes := postJSON(t, freshClient, ts.URL+"/api/v1/agents", csrf2, map[string]any{
		"label":              "Mac Executor",
		"role":               "EXECUTOR",
		"bound_recipient_id": agentRcptID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create agent failed: %d %+v", resp.StatusCode, agentRes)
	}
	agentBearer := agentRes["data"].(map[string]any)["bearer_token"].(string)
	agentID := agentRes["data"].(map[string]any)["endpoint"].(map[string]any)["id"].(string)

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/agent/pulse", nil)
	req.Header.Set("Authorization", "Bearer "+agentBearer)
	pResp, err := anonClient.Do(req)
	if err != nil || pResp.StatusCode != http.StatusOK {
		t.Fatalf("agent pulse failed: status=%v err=%v", pResp, err)
	}
	pResp.Body.Close()

	// 6. Verify Owner-triggered harmless DRY_RUN_TEST works while ACTIVE (without touching real bundles or pulse state)
	resp, dryRes := postJSON(t, freshClient, ts.URL+"/api/v1/agents/"+agentID+"/dry-run", csrf2, map[string]any{})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("trigger dry-run failed: %d %+v", resp.StatusCode, dryRes)
	}
	dryDirID := dryRes["data"].(map[string]any)["id"].(string)

	claimReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/agent/directives/claim", bytes.NewReader([]byte(`{"limit":1}`)))
	claimReq.Header.Set("Authorization", "Bearer "+agentBearer)
	claimReq.Header.Set("Content-Type", "application/json")
	cResp, err := anonClient.Do(claimReq)
	if err != nil || cResp.StatusCode != http.StatusOK {
		t.Fatalf("claim dry-run failed: status=%v err=%v", cResp, err)
	}
	var cBody map[string]any
	_ = json.NewDecoder(cResp.Body).Decode(&cBody)
	cResp.Body.Close()
	claimedDirs := cBody["data"].(map[string]any)["directives"].([]any)
	if len(claimedDirs) != 1 {
		t.Fatalf("expected 1 dry-run directive claimed, got %d", len(claimedDirs))
	}
	claimedOne := claimedDirs[0].(map[string]any)
	if claimedOne["id"] != dryDirID || claimedOne["kind"] != "DRY_RUN_TEST" {
		t.Fatalf("unexpected dry-run directive: %+v", claimedOne)
	}
	reportPayload, _ := json.Marshal(map[string]any{
		"claim_token":    claimedOne["claim_token"],
		"status":         "SUCCEEDED",
		"result_summary": map[string]any{"kind": "DRY_RUN_TEST", "ok": true},
	})
	repReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/agent/directives/"+dryDirID+"/report", bytes.NewReader(reportPayload))
	repReq.Header.Set("Authorization", "Bearer "+agentBearer)
	repReq.Header.Set("Content-Type", "application/json")
	rResp, err := anonClient.Do(repReq)
	if err != nil || rResp.StatusCode != http.StatusOK {
		t.Fatalf("report dry-run failed: status=%v err=%v", rResp, err)
	}
	rResp.Body.Close()
}
