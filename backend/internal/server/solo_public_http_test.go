package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/store"
)

func TestSoloModeSelfOnlyVaultAndPublicMemorialHTTP(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	clk := NewAdjustableClock()
	eng := engine.New(st, clk, &engine.MockSMTPProvider{Store: st, Clock: clk}, nil)

	mockExt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/bark/mykey":
			_, _ = w.Write([]byte(`{"code":200}`))
		case "/gists":
			_, _ = w.Write([]byte(`{"html_url":"https://gist.github.com/solo/999"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockExt.Close()

	eng.SetNotificationDispatcher(engine.NewHTTPNotificationDispatcher(true))
	eng.SetPublicPublisher(engine.NewHTTPPublicPublisher(true))

	srv := New(st, eng, Config{
		BootstrapToken:        "AGBOOT-SOLO-HTTP",
		DebugMode:             true,
		AllowInsecureWebhooks: true,
		AdjustableClk:         clk,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Setup directly in Solo Mode (0 witnesses!)
	salt, _ := agcrypto.RandomBytes(agcrypto.SaltSize)
	kek, _ := agcrypto.RandomBytes(agcrypto.KeySize256)
	recCode, _ := agcrypto.RandomBytes(agcrypto.KeySize256)
	recAuth, recWrapKey, _ := agcrypto.DeriveRecoverySubkeys(recCode)
	masterKEK, _ := agcrypto.DeriveArgon2idKey([]byte("SoloMasterPass-2026!"), salt, agcrypto.DefaultArgon2idParams())
	wrapMaster, _ := agcrypto.WrapKeyWithKEK(masterKEK, kek, []byte("wrap-master"))
	wrapRec, _ := agcrypto.WrapKeyWithKEK(recWrapKey, kek, []byte("wrap-rec"))
	pub, priv, _ := agcrypto.GenerateOwnerSignKeyPair()
	wrapPriv, _ := agcrypto.WrapKeyWithKEK(kek, priv.Seed(), []byte("wrap-sign"))

	setupBody, _ := json.Marshal(map[string]any{
		"bootstrap_token":            "AGBOOT-SOLO-HTTP",
		"display_name":               "独居测试者",
		"email":                      "solo@example.com",
		"login_password":             "SoloLoginPass-2026!",
		"vault_kdf_salt_b64url":      agcrypto.EncodeBase64URL(salt),
		"vault_kdf_params":           agcrypto.DefaultArgon2idParams(),
		"wrapped_vault_kek_master":   wrapMaster,
		"wrapped_vault_kek_recovery": wrapRec,
		"recovery_auth_key_b64url":   agcrypto.EncodeBase64URL(recAuth),
		"owner_sign_pub_b64url":      agcrypto.EncodeBase64URL(pub),
		"wrapped_sign_priv_owner":    wrapPriv,
		"kill_switch_code":           "KILL-SOLO-CODE-1234567890",
		"solo_mode":                  true,
	})
	resp, err := http.Post(ts.URL+"/api/v1/auth/setup", "application/json", bytes.NewReader(setupBody))
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup failed: status=%v err=%v", resp.StatusCode, err)
	}
	var setupEnv struct {
		Data struct {
			CSRFToken string `json:"csrf_token"`
		} `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&setupEnv)
	setupOut := setupEnv.Data
	cookies := resp.Cookies()
	resp.Body.Close()

	doAuth := func(method, path string, body any) *http.Response {
		var rdr *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, ts.URL+path, rdr)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", setupOut.CSRFToken)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	// 2. Verify pulse status reports solo_mode=true & evidence_strength
	res := doAuth(http.MethodGet, "/api/v1/pulse/status", nil)
	var statusEnv struct {
		Data struct {
			SoloMode         bool                          `json:"solo_mode"`
			EvidenceStrength engine.EvidenceStrengthReport `json:"evidence_strength"`
		} `json:"data"`
	}
	_ = json.NewDecoder(res.Body).Decode(&statusEnv)
	statusResp := statusEnv.Data
	res.Body.Close()
	if !statusResp.SoloMode || statusResp.EvidenceStrength.Mode != "SOLO" {
		t.Fatalf("expected solo_mode=true on pulse/status, got %+v", statusResp)
	}

	// 3. Save a SELF_ONLY Zero-Knowledge vault item with ZERO recipients!
	selfItemID := "item-self-only-test-001"
	dek, _ := agcrypto.RandomBytes(agcrypto.KeySize256)
	aad := agcrypto.BuildPayloadAAD(agcrypto.BundleSchemaVersion, selfItemID, 1)
	nonce, ct, err := agcrypto.SealAES256GCM(dek, []byte("仅自己封存的零知识加密笔记"), aad)
	if err != nil {
		t.Fatal(err)
	}
	ctHash := sha256.Sum256(ct)
	wrapOwner, _ := agcrypto.WrapKeyWithKEK(kek, dek, []byte("owner-dek-wrap"))

	res = doAuth(http.MethodPost, "/api/v1/vault/items", map[string]any{
		"id":                selfItemID,
		"category":          "letter",
		"title_label":       "我的私密备忘",
		"ownership_mode":    "SELF_ONLY",
		"item_version":      1,
		"wrapped_dek_owner": wrapOwner,
		"payload": agcrypto.EncryptedPayload{
			NonceB64URL:            agcrypto.EncodeBase64URL(nonce),
			CiphertextB64URL:       agcrypto.EncodeBase64URL(ct),
			AADB64URL:              agcrypto.EncodeBase64URL(aad),
			CiphertextSHA256B64URL: agcrypto.EncodeBase64URL(ctHash[:]),
		},
		"grants": []any{},
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 saving SELF_ONLY item, got %d", res.StatusCode)
	}
	res.Body.Close()

	// 4. Create Bark channel, verify target masking, and run Test ping
	res = doAuth(http.MethodPost, "/api/v1/notifications/channels", map[string]any{
		"label":        "iPhone Bark",
		"kind":         "BARK",
		"stage_filter": "ALL",
		"endpoint_url": mockExt.URL + "/bark/mykey",
	})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating Bark channel, got %d", res.StatusCode)
	}
	var chEnv struct {
		Data engine.NotificationChannel `json:"data"`
	}
	_ = json.NewDecoder(res.Body).Decode(&chEnv)
	chOut := chEnv.Data
	res.Body.Close()
	if strings.Contains(chOut.TargetMasked, "/bark/mykey") {
		t.Fatalf("channel endpoint must be masked, got %q", chOut.TargetMasked)
	}

	res = doAuth(http.MethodPost, "/api/v1/notifications/channels/"+chOut.ID+"/test", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 testing Bark channel, got %d", res.StatusCode)
	}
	res.Body.Close()

	// 5. Create Public Legacy Post & External GitHub Gist target
	res = doAuth(http.MethodPost, "/api/v1/public-posts", map[string]any{
		"slug":               "hello-future",
		"title":              "给未来世界的一段话",
		"content_markdown":   "## 谢谢路过\n\n这是自动公开发布的赛博纪念碑内容。",
		"tags":               []string{"纪念碑"},
		"publish_on_release": true,
		"status":             "SCHEDULED",
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 saving public post, got %d", res.StatusCode)
	}
	res.Body.Close()

	res = doAuth(http.MethodPost, "/api/v1/publish-targets", map[string]any{
		"label":        "GitHub Gist",
		"kind":         "GITHUB_GIST",
		"endpoint_url": mockExt.URL + "/gists",
		"access_token": "ghp_secret123456",
	})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating publish target, got %d", res.StatusCode)
	}
	res.Body.Close()

	// Before simulation, /p/hello-future MUST return 404!
	pubBefore, _ := http.Get(ts.URL + "/p/hello-future")
	if pubBefore.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 before release, got %d", pubBefore.StatusCode)
	}
	pubBefore.Body.Close()

	// Unauthenticated callers MUST NOT access owner-only memorial preview!
	for _, previewPath := range []string{"/api/v1/public-posts/memorial-preview", "/api/v1/public-posts/hello-future/preview"} {
		unauthPrev, err := http.Get(ts.URL + previewPath)
		if err != nil || unauthPrev.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauthenticated %s, got %v (%v)", previewPath, unauthPrev.StatusCode, err)
		}
		unauthPrev.Body.Close()
	}

	// Authenticated owner CAN preview scheduled memorial & single post before release!
	for _, previewPath := range []string{"/api/v1/public-posts/memorial-preview", "/api/v1/public-posts/hello-future/preview"} {
		authPrev := doAuth(http.MethodGet, previewPath, nil)
		bodyBytes, _ := io.ReadAll(authPrev.Body)
		authPrev.Body.Close()
		if authPrev.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for owner preview %s, got %d", previewPath, authPrev.StatusCode)
		}
		bodyStr := string(bodyBytes)
		if !strings.Contains(bodyStr, "本人预览模式") || !strings.Contains(bodyStr, "给未来世界的一段话") {
			t.Fatalf("expected owner preview content in %s, got: %s", previewPath, bodyStr[:min(len(bodyStr), 240)])
		}
	}

	// 6. Trigger Debug Simulate Public Release -> /memorial, /p/hello-future, /memorial/feed.xml all go live!
	res = doAuth(http.MethodPost, "/api/v1/debug/simulate-public-release", map[string]any{"dry_run": false})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 simulating public release, got %d", res.StatusCode)
	}
	var simEnv struct {
		Data engine.PublicReleaseSimulationResult `json:"data"`
	}
	_ = json.NewDecoder(res.Body).Decode(&simEnv)
	simOut := simEnv.Data
	res.Body.Close()
	if simOut.PublishedPostCount != 1 || simOut.ExternalJobsRun != 1 {
		t.Fatalf("unexpected simulate output: %+v", simOut)
	}

	for _, path := range []string{"/memorial", "/p/hello-future", "/memorial/feed.xml", "/api/v1/public/memorial/hello-future"} {
		r, err := http.Get(ts.URL + path)
		if err != nil || r.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for %s after publish, got %v (%v)", path, r.StatusCode, err)
		}
		r.Body.Close()
	}

	// 7. Verify production server (DebugMode=false) strictly forbids simulate endpoint with 403!
	prodSrv := New(st, eng, Config{DebugMode: false})
	prodTS := httptest.NewServer(prodSrv.Handler())
	defer prodTS.Close()
	req, _ := http.NewRequest(http.MethodPost, prodTS.URL+"/api/v1/debug/simulate-public-release", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", setupOut.CSRFToken)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	prodResp, err := http.DefaultClient.Do(req)
	if err != nil || prodResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on prod simulate endpoint, got %v (%v)", prodResp.StatusCode, err)
	}
	prodResp.Body.Close()
}
