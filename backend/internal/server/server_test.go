package server

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/store"
)

func postJSON(t *testing.T, client *http.Client, url, csrf string, body any) (*http.Response, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if csrf != "" {
		req.Header.Set(csrfHeaderName, csrf)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func putJSON(t *testing.T, client *http.Client, url, csrf string, body any) (*http.Response, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPut, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if csrf != "" {
		req.Header.Set(csrfHeaderName, csrf)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func getJSON(t *testing.T, client *http.Client, url string) (*http.Response, map[string]any) {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func TestEndToEndHTTPFlowSetupVaultVerifyReleaseAndRehearsal(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "afterglow-http.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	adjClk := NewAdjustableClock()
	eng := engine.New(st, adjClk, &engine.MockSMTPProvider{Store: st, Clock: adjClk}, nil)
	srv := New(st, eng, Config{
		BootstrapToken: "AGBOOT-test-secret-token-1234",
		DebugMode:      true,
		AdjustableClk:  adjClk,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	// 1. Check security headers on bootstrap
	resp, bootData := getJSON(t, client, ts.URL+"/api/v1/system/bootstrap")
	csp := resp.Header.Get("Content-Security-Policy")
	if resp.StatusCode != 200 || resp.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(csp, "script-src 'self' 'wasm-unsafe-eval'") || strings.Contains(csp, "'unsafe-eval'") {
		t.Fatalf("missing strict security headers: status=%d csp=%q", resp.StatusCode, csp)
	}
	if bootData["data"].(map[string]any)["initialized"] != false {
		t.Fatal("expected initialized=false")
	}

	// Prepare client-side zero-knowledge keys
	ownerPub, ownerPriv, _ := agcrypto.GenerateOwnerSignKeyPair()
	vaultKEK, _ := agcrypto.RandomBytes(32)
	masterSalt, _ := agcrypto.RandomBytes(32)
	masterKEK, _ := agcrypto.DeriveArgon2idKey([]byte("correct-horse-battery-staple-vault"), masterSalt, agcrypto.DefaultArgon2idParams())
	recCode, _ := agcrypto.RandomBytes(32)
	recAuth, recKEK, _ := agcrypto.DeriveRecoverySubkeys(recCode)
	kekAAD := agcrypto.LenPrefix([]byte("afterglow-vault-kek-v1"))
	wrapMaster, _ := agcrypto.WrapKeyWithKEK(masterKEK, vaultKEK, kekAAD)
	wrapRec, _ := agcrypto.WrapKeyWithKEK(recKEK, vaultKEK, kekAAD)
	signPrivNonce, signPrivCT, _ := agcrypto.SealAES256GCM(vaultKEK, ownerPriv.Seed(), agcrypto.LenPrefix([]byte("afterglow-sign-priv-v1")))

	setupPayload := map[string]any{
		"bootstrap_token":            "WRONG-TOKEN",
		"display_name":               "林远辰",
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
		"executor_id":      "exec-trusted",
		"executor_email":   "executor@afterglow.dev",
		"executor_secret":  "AGEX-high-entropy-executor-secret",
	}

	// Wrong bootstrap token rejected (anti-hijack)
	resp, _ = postJSON(t, client, ts.URL+"/api/v1/auth/setup", "", setupPayload)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong bootstrap token, got %d", resp.StatusCode)
	}

	// Correct bootstrap token initializes and establishes session + CSRF
	setupPayload["bootstrap_token"] = "AGBOOT-test-secret-token-1234"
	resp, setupOut := postJSON(t, client, ts.URL+"/api/v1/auth/setup", "", setupPayload)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 setup, got %d: %+v", resp.StatusCode, setupOut)
	}
	csrf := setupOut["data"].(map[string]any)["csrf_token"].(string)

	// Missing CSRF on mutating request MUST fail with 403
	resp, _ = postJSON(t, client, ts.URL+"/api/v1/pulse/checkin", "", map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 missing CSRF, got %d", resp.StatusCode)
	}

	// P0-1 regression test: Logout -> real POST /api/v1/auth/login MUST succeed without SQLite single-conn deadlock!
	resp, _ = postJSON(t, client, ts.URL+"/api/v1/auth/logout", csrf, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logout failed: %d", resp.StatusCode)
	}
	resp, loginOut := postJSON(t, client, ts.URL+"/api/v1/auth/login", "", map[string]any{
		"email":          "owner@afterglow.dev",
		"login_password": "StrongLoginPassword!2026",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login regression test failed: %d %+v", resp.StatusCode, loginOut)
	}
	csrf = loginOut["data"].(map[string]any)["csrf_token"].(string)

	// 2. Create recipient & witness
	claimKey, _ := agcrypto.RandomBytes(32)
	claimKeyID, _ := agcrypto.ComputeClaimKeyID(claimKey)
	longName := strings.Repeat("陈", agcrypto.MaxRecipientLabelBytes/3) + "AB"
	if len(longName) != agcrypto.MaxRecipientLabelBytes+1 {
		t.Fatal("invalid name boundary fixture")
	}
	resp, tooLong := postJSON(t, client, ts.URL+"/api/v1/recipients", csrf, map[string]any{
		"id": "rcpt-mom", "label": longName, "email": "mom@afterglow.dev", "claim_key_id": claimKeyID,
	})
	if resp.StatusCode != http.StatusBadRequest || tooLong["ok"] != false {
		t.Fatal("accepted a name too long for a signed bundle")
	}
	resp, rcptOut := postJSON(t, client, ts.URL+"/api/v1/recipients", csrf, map[string]any{
		"id":           "rcpt-mom",
		"label":        "母亲",
		"email":        "mom@afterglow.dev",
		"claim_key_id": claimKeyID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create recipient failed: %d %+v", resp.StatusCode, rcptOut)
	}
	// The same byte limit applies to renaming. Rejected input must preserve
	// the previous identity. Mark-only updates do not rewrite existing names.
	nameAtLimit := strings.TrimSuffix(longName, "B")
	for _, tc := range []struct {
		name   string
		want   string
		status int
	}{
		{" " + nameAtLimit + " ", nameAtLimit, http.StatusOK},
		{longName, nameAtLimit, http.StatusBadRequest},
		{"母亲", "母亲", http.StatusOK},
	} {
		payload, _ := json.Marshal(map[string]string{"label": tc.name})
		patch, err := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/recipients/rcpt-mom", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		patch.Header.Set(csrfHeaderName, csrf)
		patch.Header.Set("Content-Type", "application/json")
		updated, err := client.Do(patch)
		if err != nil {
			t.Fatal(err)
		}
		updated.Body.Close()
		var stored string
		err = st.DB().QueryRow("SELECT label FROM recipients WHERE id='rcpt-mom'").Scan(&stored)
		if err != nil || updated.StatusCode != tc.status || stored != tc.want {
			t.Fatalf("rename for %d bytes: status %d, stored %d bytes, err %v", len(tc.name), updated.StatusCode, len(stored), err)
		}
	}
	resp, witOut := postJSON(t, client, ts.URL+"/api/v1/witnesses", csrf, map[string]any{
		"display_name": "挚友老陈",
		"email":        "chen@afterglow.dev",
		"passphrase":   "witness-passphrase-1234",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create witness failed: %d %+v", resp.StatusCode, witOut)
	}

	// 3. Vault item signed by attacker MUST be rejected by server Ed25519 verification!
	_, attackerPriv, _ := agcrypto.GenerateOwnerSignKeyPair()
	badCreated, _ := agcrypto.CreateSignedBundle(agcrypto.BundleCreateParams{
		BundleID:         "bnd-bad-1",
		ReleaseID:        "rel-pending",
		ItemID:           "item-1",
		ItemVersion:      1,
		CreatedAt:        adjClk.Now(),
		RecipientID:      "rcpt-mom",
		RecipientLabel:   "母亲",
		OwnerSignPriv:    attackerPriv,
		IncludeOwnerWrap: true,
		OwnerVaultKEK:    vaultKEK,
		ClaimKey:         claimKey,
		Plaintext:        []byte("forged"),
	})
	resp, _ = postJSON(t, client, ts.URL+"/api/v1/vault/items", csrf, map[string]any{
		"id":                "item-1",
		"category":          "letter",
		"title_label":       "伪造测试",
		"item_version":      1,
		"wrapped_dek_owner": badCreated.WrappedDEKOwner,
		"payload":           badCreated.SignedBundle.Manifest.Payload,
		"grants":            []agcrypto.SignedBundle{badCreated.SignedBundle},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting attacker-signed bundle, got %d", resp.StatusCode)
	}

	// Drill bundle MUST be rejected by formal Vault endpoint
	drillForVault, _ := agcrypto.CreateSignedBundle(agcrypto.BundleCreateParams{
		BundleID:         "bnd-drill-reject",
		ReleaseID:        "rel-1",
		IsDrill:          true,
		ItemID:           "item-drill-reject",
		ItemVersion:      1,
		CreatedAt:        adjClk.Now(),
		RecipientID:      "rcpt-mom",
		RecipientLabel:   "母亲",
		OwnerSignPriv:    ownerPriv,
		IncludeOwnerWrap: true,
		OwnerVaultKEK:    vaultKEK,
		ClaimKey:         claimKey,
		Plaintext:        []byte("drill"),
	})
	resp, _ = postJSON(t, client, ts.URL+"/api/v1/vault/items", csrf, map[string]any{
		"id":                "item-drill-reject",
		"category":          "letter",
		"item_version":      1,
		"wrapped_dek_owner": drillForVault.WrappedDEKOwner,
		"payload":           drillForVault.SignedBundle.Manifest.Payload,
		"grants":            []agcrypto.SignedBundle{drillForVault.SignedBundle},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting drill bundle in formal vault, got %d", resp.StatusCode)
	}

	// Valid Owner-signed vault item succeeds
	secretText := "妈妈：所有家庭账户与保单清单都在这份离线加密文件中。"
	goodCreated, err := agcrypto.CreateSignedBundle(agcrypto.BundleCreateParams{
		BundleID:         "bnd-good-1",
		ReleaseID:        "rel-pending",
		ItemID:           "item-1",
		ItemVersion:      1,
		CreatedAt:        adjClk.Now(),
		RecipientID:      "rcpt-mom",
		RecipientLabel:   "母亲",
		OwnerSignPriv:    ownerPriv,
		IncludeOwnerWrap: true,
		OwnerVaultKEK:    vaultKEK,
		ClaimKey:         claimKey,
		Plaintext:        []byte(secretText),
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, saveOut := postJSON(t, client, ts.URL+"/api/v1/vault/items", csrf, map[string]any{
		"id":                "item-1",
		"category":          "letter",
		"title_label":       "给家人的信",
		"item_version":      1,
		"wrapped_dek_owner": goodCreated.WrappedDEKOwner,
		"payload":           goodCreated.SignedBundle.Manifest.Payload,
		"grants":            []agcrypto.SignedBundle{goodCreated.SignedBundle},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save valid vault item failed: %d %+v", resp.StatusCode, saveOut)
	}

	t.Run("vault summary, single owner read and legacy list", func(t *testing.T) {
		get := func(c *http.Client, path, match string, want int) string {
			t.Helper()
			req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/vault/items"+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if match != "" {
				req.Header.Set("If-Match", match)
			}
			r, err := c.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Body.Close()
			result, err := io.ReadAll(r.Body)
			if err != nil || r.StatusCode != want {
				t.Fatalf("read %s: expected HTTP %d got %d, %v", path, want, r.StatusCode, err)
			}
			return string(result)
		}
		legacy := get(client, "", "", 200)
		summary := get(client, "?view=summary", "", 200)
		body := get(client, "/item-1", `"1"`, 200)
		if !strings.Contains(legacy, `"manifest"`) || !strings.Contains(legacy, `"payload"`) {
			t.Fatal("legacy client lost the complete envelope")
		}
		if strings.Contains(summary, "payload") || strings.Contains(summary, "wrapped_dek") ||
			strings.Contains(summary, "manifest") || !strings.Contains(summary, `"recipient_id":"rcpt-mom"`) ||
			!strings.Contains(summary, `"item_version":1`) || !strings.Contains(summary, "给家人的信") {
			t.Fatal("summary missing grant metadata or returning sealed content")
		}
		if !strings.Contains(body, goodCreated.SignedBundle.Manifest.Payload.CiphertextB64URL) ||
			strings.Contains(body, "manifest") || strings.Contains(body, "rcpt-mom") || !strings.Contains(body, "wrapped_dek_owner") {
			t.Fatal("single read must return one owner envelope")
		}
		for _, fail := range []string{
			get(client, "/item-1", `"8"`, 409),
			get(client, "/missing", `"1"`, 404),
			get(ts.Client(), "/item-1", "", 401),
			get(ts.Client(), "?view=summary", "", 401),
		} {
			if strings.Contains(fail, "ciphertext") || strings.Contains(fail, "给家人的信") {
				t.Fatal("item contents in failed request")
			}
		}
	})

	// 3b. CRYPTO_SPEC §4 fail-closed revocation enforcement: revoking a recipient with ACTIVE vault grants MUST return 409 REKEY_REQUIRED.
	tempClaimKey, _ := agcrypto.RandomBytes(32)
	tempClaimKeyID, _ := agcrypto.ComputeClaimKeyID(tempClaimKey)
	resp, _ = postJSON(t, client, ts.URL+"/api/v1/recipients", csrf, map[string]any{
		"id":           "rcpt-temp",
		"label":        "临时接收人",
		"email":        "temp@afterglow.dev",
		"claim_key_id": tempClaimKeyID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create temp recipient failed: %d", resp.StatusCode)
	}
	tempCreated, err := agcrypto.CreateSignedBundle(agcrypto.BundleCreateParams{
		BundleID:         "bnd-temp-1",
		ReleaseID:        "rel-temp-1",
		ItemID:           "item-temp-1",
		ItemVersion:      1,
		CreatedAt:        adjClk.Now(),
		RecipientID:      "rcpt-temp",
		RecipientLabel:   "临时接收人",
		OwnerSignPriv:    ownerPriv,
		ClaimKey:         tempClaimKey,
		OwnerVaultKEK:    vaultKEK,
		IncludeOwnerWrap: true,
		Plaintext:        []byte("temp secret"),
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, _ = postJSON(t, client, ts.URL+"/api/v1/vault/items", csrf, map[string]any{
		"id":                "item-temp-1",
		"category":          "letter",
		"title_label":       "临时测试条目",
		"item_version":      1,
		"wrapped_dek_owner": tempCreated.WrappedDEKOwner,
		"payload":           tempCreated.SignedBundle.Manifest.Payload,
		"grants":            []agcrypto.SignedBundle{tempCreated.SignedBundle},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save temp vault item failed: %d", resp.StatusCode)
	}
	reqDelRec, _ := http.NewRequest("DELETE", ts.URL+"/api/v1/recipients/rcpt-temp", nil)
	reqDelRec.Header.Set("X-CSRF-Token", csrf)
	respDelRec, err := client.Do(reqDelRec)
	if err != nil {
		t.Fatal(err)
	}
	var delRecBody map[string]any
	_ = json.NewDecoder(respDelRec.Body).Decode(&delRecBody)
	respDelRec.Body.Close()
	if respDelRec.StatusCode != http.StatusConflict || delRecBody["error"].(map[string]any)["code"] != "REKEY_REQUIRED" {
		t.Fatalf("expected 409 REKEY_REQUIRED when revoking recipient with active grant, got %d %+v", respDelRec.StatusCode, delRecBody)
	}
	// The displayed version is a precondition for deletion. An attempt to
	// delete the wrong version must leave the newer owner original intact.
	reqStale, _ := http.NewRequest("DELETE", ts.URL+"/api/v1/vault/items/item-temp-1", nil)
	reqStale.Header.Set("X-CSRF-Token", csrf)
	reqStale.Header.Set("If-Match", `"2"`)
	resStale, err := client.Do(reqStale)
	if err != nil {
		t.Fatal(err)
	}
	resStale.Body.Close()
	if resStale.StatusCode != http.StatusConflict {
		t.Fatalf("stale delete: %d", resStale.StatusCode)
	}
	for _, batch := range []string{
		`[{"id":"item-temp-1","item_version":2}]`,
		`[{"id":"item-temp-1","item_version":1},{"id":"missing","item_version":1}]`,
		`[{"id":"item-temp-1","item_version":1},{"id":"item-temp-1","item_version":1}]`,
	} {
		req, _ := http.NewRequest("DELETE", ts.URL+"/api/v1/recipients/rcpt-temp", strings.NewReader(`{"delete_solo_items":`+batch+`}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusConflict {
			t.Fatalf("unsafe removal: %d", res.StatusCode)
		}
		var n int
		err = st.DB().QueryRow(`SELECT COUNT(*) FROM vault_items i JOIN vault_item_grants g ON i.id = g.item_id
			JOIN recipients r ON r.id=g.recipient_id WHERE i.id='item-temp-1' AND i.status='ACTIVE' AND g.status='ACTIVE' AND r.status='ACTIVE'`).Scan(&n)
		if err != nil || n != 1 {
			t.Fatalf("partial removal was not rolled back: %d (%v)", n, err)
		}
	}
	reqDelItem, _ := http.NewRequest("DELETE", ts.URL+"/api/v1/vault/items/item-temp-1", nil)
	reqDelItem.Header.Set("X-CSRF-Token", csrf)
	respDelItem, err := client.Do(reqDelItem)
	if err != nil {
		t.Fatal(err)
	}
	respDelItem.Body.Close()
	if respDelItem.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 deleting temp vault item, got %d", respDelItem.StatusCode)
	}
	reqDelRec2, _ := http.NewRequest("DELETE", ts.URL+"/api/v1/recipients/rcpt-temp", nil)
	reqDelRec2.Header.Set("X-CSRF-Token", csrf)
	respDelRec2, err := client.Do(reqDelRec2)
	if err != nil {
		t.Fatal(err)
	}
	respDelRec2.Body.Close()
	if respDelRec2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 revoking temp recipient after clearing active grants, got %d", respDelRec2.StatusCode)
	}

	// 4. Annual Rehearsal (Drill Mode) end-to-end
	drillCreated, _ := agcrypto.CreateSignedBundle(agcrypto.BundleCreateParams{
		BundleID:       "bnd-drill-1",
		ReleaseID:      "drill-1",
		IsDrill:        true,
		ItemID:         "item-drill-1",
		ItemVersion:    1,
		CreatedAt:      adjClk.Now(),
		RecipientID:    "rcpt-mom",
		RecipientLabel: "母亲",
		OwnerSignPriv:  ownerPriv,
		ClaimKey:       claimKey,
		Plaintext:      []byte("年度演练测试暗号：星海-2026"),
	})
	resp, _ = postJSON(t, client, ts.URL+"/api/v1/rehearsals", csrf, map[string]any{
		"recipient_id": "rcpt-mom", "expected_email": "changed@example.invalid",
		"expected_code": "星海-2026", "drill_bundle": drillCreated.SignedBundle,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("changed destination should not enqueue a drill: %d", resp.StatusCode)
	}
	resp, drillOut := postJSON(t, client, ts.URL+"/api/v1/rehearsals", csrf, map[string]any{
		"recipient_id":  "rcpt-mom",
		"expected_code": "星海-2026",
		"drill_bundle":  drillCreated.SignedBundle,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create rehearsal failed: %d %+v", resp.StatusCode, drillOut)
	}
	rehearsalID := drillOut["data"].(map[string]any)["id"].(string)
	receipt := drillOut["data"].(map[string]any)
	if receipt["mock"] != true || receipt["can_confirm"] != true || receipt["delivery_status"] != "ACCEPTED_BY_PROVIDER" {
		t.Fatal("mock delivery was not reflected correctly")
	}
	for _, entry := range []struct {
		name string
		body map[string]any
		want int
	}{
		{"repeat", map[string]any{}, 200},
		{"mail mode changed", map[string]any{"expected_mock": false}, 409},
		{"different challenge", map[string]any{"expected_code": "other"}, 409},
	} {
		body := map[string]any{"recipient_id": "rcpt-mom", "expected_code": "星海-2026", "drill_bundle": drillCreated.SignedBundle}
		for k, v := range entry.body {
			body[k] = v
		}
		res, reply := postJSON(t, client, ts.URL+"/api/v1/rehearsals", csrf, body)
		if res.StatusCode != entry.want {
			t.Fatalf("%s returned %d", entry.name, res.StatusCode)
		}
		if entry.want == 200 && reply["data"].(map[string]any)["id"] != rehearsalID {
			t.Fatal("replay created a second challenge")
		}
	}
	var jobs int
	if err := st.DB().QueryRow("SELECT count(*) FROM outbox_deliveries WHERE kind='DRILL_BUNDLE'").Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("duplicate outbox entries: %d", jobs)
	}
	sampleURL := ts.URL + "/api/v1/rehearsals/" + rehearsalID + "/sample"
	sampleResp, sampleErr := client.Get(sampleURL)
	if sampleErr != nil {
		t.Fatal(sampleErr)
	}
	buf, readErr := io.ReadAll(sampleResp.Body)
	sampleResp.Body.Close()
	var sample agcrypto.SignedBundle
	if readErr != nil || sampleResp.StatusCode != 200 || json.Unmarshal(buf, &sample) != nil || sample.Manifest.BundleID != "bnd-drill-1" || !sample.Manifest.IsDrill || bytes.Contains(buf, []byte("星海-2026")) {
		t.Fatal("invalid mock attachment")
	}
	anon, _ := getJSON(t, &http.Client{}, sampleURL)
	if anon.StatusCode != http.StatusUnauthorized {
		t.Fatal("attachment requires an owner session")
	}
	resp, _ = postJSON(t, client, ts.URL+"/api/v1/rehearsals/"+rehearsalID+"/confirm", csrf, map[string]any{"code": "wrong"})
	if resp.StatusCode != 400 {
		t.Fatal("incorrect code was not rejected")
	}
	resp, _ = postJSON(t, client, ts.URL+"/api/v1/rehearsals/"+rehearsalID+"/confirm", csrf, map[string]any{"code": "星海-2026"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("confirm rehearsal failed: %d", resp.StatusCode)
	}

	resp, _ = postJSON(t, client, ts.URL+"/api/v1/rehearsals/"+rehearsalID+"/confirm", csrf, map[string]any{"code": "星海-2026"})
	if resp.StatusCode != 409 {
		t.Fatal("same challenge confirmed twice")
	}
	var verified string
	if err := st.DB().QueryRow("SELECT decryptor_verified_utc FROM recipients WHERE id='rcpt-mom'").Scan(&verified); err != nil || verified != "" {
		t.Fatal("mock rehearsal marked a real handoff")
	}
	_, summaryBody := getJSON(t, client, ts.URL+"/api/v1/health/handoff")
	summary := summaryBody["data"].(map[string]any)
	if summary["confirmed"] != float64(0) || summary["mock_mail"] != true || summary["debug_mailbox"] != true || summary["assigned"] != float64(1) {
		t.Fatalf("unexpected handoff summary: %v", summary)
	}

	for _, query := range []string{"", "?handoff=1"} {
		resp, body := getJSON(t, client, ts.URL+"/api/v1/recipients"+query)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("list recipients: %d", resp.StatusCode)
		}
		sawOwner := false
		for _, entry := range body["data"].([]any) {
			row := entry.(map[string]any)
			value, exists := row["handoff"]
			if query == "" || row["status"] != "ACTIVE" {
				if exists {
					t.Fatal("unexpected progress on default list or retired recipient")
				}
				continue
			}
			if row["id"] == "rcpt-mom" {
				sawOwner = true
				p, ok := value.(map[string]any)
				if !ok || p["mock_mail"] != true || p["confirmed"] != false || p["item_count"].(float64) < 1 || len(p) != 3 {
					t.Fatalf("wrong per-person progress %v", p)
				}
			}
		}
		if query != "" && !sawOwner {
			t.Fatal("missing current recipient")
		}
	}
	// 5. Set short policy via API, simulate full progression through Debug Workbench endpoints -> release -> offline decrypt
	resp, _ = putJSON(t, client, ts.URL+"/api/v1/pulse/policy", csrf, engine.PolicyUpdate{
		HeartbeatIntervalSec:  3600,
		WarningDurationSec:    1800,
		GraceDurationSec:      1800,
		ObjectionDurationSec:  1800,
		MaxPassiveStreakSec:   7200,
		RequiredWitnessQuorum: 1,
		MaxTickGapSec:         600,
		MaxClockJumpSec:       3600,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update policy failed: %d", resp.StatusCode)
	}

	// Advance 145m in 5m steps -> reaches VERIFICATION
	resp, advOut := postJSON(t, client, ts.URL+"/api/v1/debug/advance-clock", csrf, map[string]any{
		"seconds":       int64((145 * time.Minute).Seconds()),
		"auto_step_sec": int64((5 * time.Minute).Seconds()),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("advance clock failed: %d %+v", resp.StatusCode, advOut)
	}
	pulseStatus := advOut["data"].(map[string]any)["pulse"].(map[string]any)["status"].(string)
	if pulseStatus != string(engine.StatusVerification) {
		t.Fatalf("expected VERIFICATION, got %s", pulseStatus)
	}

	// Read mock mailbox via Debug API to get witness verification token
	_, mailOut := getJSON(t, client, ts.URL+"/api/v1/debug/mailbox")
	mails := mailOut["data"].([]any)
	var witToken string
	for _, rawM := range mails {
		m := rawM.(map[string]any)
		if m["to_email"] == "chen@afterglow.dev" {
			body := m["body_text"].(string)
			if idx := strings.Index(body, "#token="); idx >= 0 {
				witToken = strings.TrimSpace(body[idx+len("#token="):])
				break
			}
		}
	}
	if witToken == "" {
		t.Fatal("failed to find witness token in debug mailbox")
	}

	// Public witness inspect & submit (no owner cookie needed!)
	pubClient := &http.Client{}
	resp, _ = postJSON(t, pubClient, ts.URL+"/api/v1/verify/inspect", "", map[string]any{"token": witToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("verify inspect failed: %d", resp.StatusCode)
	}
	resp, subOut := postJSON(t, pubClient, ts.URL+"/api/v1/verify/submit", "", map[string]any{
		"token":      witToken,
		"passphrase": "witness-passphrase-1234",
		"decision":   "CONFIRMED",
		"note":       "offline confirmed",
	})
	if resp.StatusCode != http.StatusOK || subOut["data"].(map[string]any)["status"] != string(engine.StatusObjectionWindow) {
		t.Fatalf("witness submit failed: %d %+v", resp.StatusCode, subOut)
	}

	// Advance past objection window -> RELEASE_SUBMITTED
	resp, advOut = postJSON(t, client, ts.URL+"/api/v1/debug/advance-clock", csrf, map[string]any{
		"seconds":       int64((40 * time.Minute).Seconds()),
		"auto_step_sec": int64((5 * time.Minute).Seconds()),
	})
	if resp.StatusCode != http.StatusOK || advOut["data"].(map[string]any)["pulse"].(map[string]any)["status"] != string(engine.StatusReleaseSubmitted) {
		t.Fatalf("expected RELEASE_SUBMITTED, got %d %+v", resp.StatusCode, advOut)
	}

	// Fetch delivered bundle for mom from debug mailbox and verify + decrypt OFFLINE!
	_, mailOut = getJSON(t, client, ts.URL+"/api/v1/debug/mailbox")
	var deliveredAtt string
	for _, rawM := range mailOut["data"].([]any) {
		m := rawM.(map[string]any)
		if m["to_email"] == "mom@afterglow.dev" && strings.Contains(m["subject"].(string), "加密交付包") {
			deliveredAtt = m["attachment_json"].(string)
			break
		}
	}
	if deliveredAtt == "" {
		t.Fatal("missing delivered encrypted bundle for mom@afterglow.dev")
	}
	parsedBundle, err := agcrypto.ParseSignedBundleStrict([]byte(deliveredAtt))
	if err != nil {
		t.Fatalf("parse delivered bundle: %v", err)
	}
	plain, err := agcrypto.DecryptSignedBundle(ed25519.PublicKey(ownerPub), claimKey, parsedBundle)
	if err != nil || string(plain) != secretText {
		t.Fatalf("decrypt delivered bundle failed: err=%v plain=%q", err, string(plain))
	}

	// 6. Verify B1 dual-factor zero-knowledge recovery: single-factor (missing kill_switch_code) MUST fail closed (401)
	resp, _ = postJSON(t, pubClient, ts.URL+"/api/v1/auth/recover/challenge", "", map[string]any{
		"email":                    "owner@afterglow.dev",
		"recovery_auth_key_b64url": agcrypto.EncodeBase64URL(recAuth),
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when kill_switch_code is omitted in B1 recovery mode, got %d", resp.StatusCode)
	}
	resp, _ = postJSON(t, pubClient, ts.URL+"/api/v1/auth/recover/challenge", "", map[string]any{
		"email":                    "owner@afterglow.dev",
		"recovery_auth_key_b64url": agcrypto.EncodeBase64URL(recAuth),
		"kill_switch_code":         "AGKS-wrong-kill-switch-000000",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when kill_switch_code is wrong, got %d", resp.StatusCode)
	}
	resp, recOut := postJSON(t, pubClient, ts.URL+"/api/v1/auth/recover/challenge", "", map[string]any{
		"email":                    "owner@afterglow.dev",
		"recovery_auth_key_b64url": agcrypto.EncodeBase64URL(recAuth),
		"kill_switch_code":         "AGKS-high-entropy-kill-switch-99",
	})
	if resp.StatusCode != http.StatusOK || recOut["data"].(map[string]any)["wrapped_vault_kek_recovery"] == nil {
		t.Fatalf("B1 dual-factor recovery challenge failed: %d %+v", resp.StatusCode, recOut)
	}

	// 6b. Verify security-policy auth_priority update + bootstrap reflection
	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/auth/security-policy", bytes.NewReader([]byte(`{"auth_priority":"BALANCED"}`)))
	patchReq.Header.Set("Content-Type", "application/json")
	patchReq.Header.Set("X-CSRF-Token", csrf)
	patchResp, err := client.Do(patchReq)
	if err != nil {
		t.Fatalf("patch security-policy failed: %v", err)
	}
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 updating security-policy, got %d", patchResp.StatusCode)
	}
	resp, bootAfter := getJSON(t, pubClient, ts.URL+"/api/v1/system/bootstrap")
	if resp.StatusCode != http.StatusOK || bootAfter["data"].(map[string]any)["auth_priority"] != "BALANCED" || bootAfter["data"].(map[string]any)["recovery_require_kill_switch"] != true {
		t.Fatalf("bootstrap missing security policy fields: %d %+v", resp.StatusCode, bootAfter)
	}

	// 7. Health check & Audit chain endpoint check
	resp, _ = postJSON(t, client, ts.URL+"/api/v1/health/run", csrf, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health run failed: %d", resp.StatusCode)
	}
	resp, auditOut := getJSON(t, client, ts.URL+"/api/v1/audit/events")
	if resp.StatusCode != http.StatusOK || auditOut["data"].(map[string]any)["chain_valid"] != true {
		t.Fatalf("audit events chain invalid: %d %+v", resp.StatusCode, auditOut)
	}
}

func TestRateLimiterPerKeyDoesNotExhaustGlobalAndXFFUsesRightmost(t *testing.T) {
	lim := newIPRateLimiter(2, 4, time.Minute)
	// IP A spams 10 requests: only first 2 should be allowed, and rejected requests MUST NOT consume global quota.
	for i := 0; i < 10; i++ {
		allowed := lim.Allow("ipA")
		if i < 2 && !allowed {
			t.Fatalf("expected ipA request %d to be allowed", i)
		}
		if i >= 2 && allowed {
			t.Fatalf("expected ipA request %d to be rejected", i)
		}
	}
	// IP B must still have its full quota available because global count is only 2 of 4.
	if !lim.Allow("ipB") || !lim.Allow("ipB") {
		t.Fatal("ipA per-key rejections erroneously exhausted global rate limit bucket for ipB")
	}
	// Now global count is 4 of 4; IP C should be globally rate-limited.
	if lim.Allow("ipC") {
		t.Fatal("expected ipC to hit global limit after 4 total allowed requests")
	}

	// XFF with TrustProxy=true must use rightmost hop appended by the trusted reverse proxy, never client-spoofed leftmost IP.
	req := httptest.NewRequest("GET", "/api/v1/system/bootstrap", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.9")
	if got := normalizedClientKey(req, true); got != "203.0.113.9" {
		t.Fatalf("expected rightmost XFF hop 203.0.113.9, got %q", got)
	}
	if got := normalizedClientKey(req, false); got != "127.0.0.1" {
		t.Fatalf("expected RemoteAddr 127.0.0.1 when TrustProxy=false, got %q", got)
	}
}
