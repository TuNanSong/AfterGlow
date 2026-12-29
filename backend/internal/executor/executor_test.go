package executor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
)

func TestDecryptVerifyRedactionAllowlistAllowedActionsAndPathSafety(t *testing.T) {
	ownerPub, ownerPriv, _ := agcrypto.GenerateOwnerSignKeyPair()
	wrongPub, _, _ := agcrypto.GenerateOwnerSignKeyPair()
	claimKey, _ := agcrypto.RandomBytes(32)

	payload := LegacyPayload{
		Schema:          LegacyPayloadSchemaV1,
		Category:        "asset_finance",
		Title:           "CMB Card PIN 778899",
		Disposition:     "HANDOVER",
		ExecutorTarget:  "AGENT",
		Sensitivity:     SensitivityHighSecretNoCloud,
		SummaryForAgent: "Use secret 112233 to open vault",
		Actions: []LegacyAction{
			{
				ID:          "a1",
				Kind:        "handover_package",
				Description: "Secret desc 445566",
				Params:      map[string]any{"output_subdir": "finance", "notes": "secret_param_9900"},
			},
		},
		SensitiveFields: map[string]any{
			"bank_pin": "952700",
			"card":     "6225-****-8842",
		},
	}
	rawPT, _ := json.Marshal(payload)

	created, err := agcrypto.CreateSignedBundle(agcrypto.BundleCreateParams{
		BundleID: "bnd-exec-1", ReleaseID: "rel-1", ItemID: "item-1", ItemVersion: 1,
		CreatedAt: time.Now().UTC(), RecipientID: "rcpt-agent", RecipientLabel: "Agent",
		OwnerSignPriv: ownerPriv, ClaimKey: claimKey, Plaintext: rawPT,
	})
	if err != nil {
		t.Fatal(err)
	}
	bundleJSON, _ := json.Marshal(created.SignedBundle)

	// 1. Wrong Owner public key MUST fail-closed (forged server bundle defense!)
	if _, err := DecryptAndVerifyBundle(wrongPub, claimKey, bundleJSON); err == nil {
		t.Fatal("expected signature verification failure with wrong owner pubkey")
	}

	// 2. Valid verification + decryption
	dec, err := DecryptAndVerifyBundle(ownerPub, claimKey, bundleJSON)
	if err != nil {
		t.Fatalf("DecryptAndVerifyBundle failed: %v", err)
	}
	if dec.Payload.SensitiveFields["bank_pin"] != "952700" {
		t.Fatalf("expected local plaintext bank_pin intact, got %+v", dec.Payload.SensitiveFields)
	}

	// 3. Cloud LLM redaction MUST strip ALL free-text, titles, descriptions, param values, and sensitive_fields!
	redacted := RedactForCloudLLM(dec.Payload)
	redactedJSON, _ := json.Marshal(redacted)
	for _, secret := range []string{"952700", "8842", "778899", "112233", "445566", "secret_param_9900"} {
		if strings.Contains(string(redactedJSON), secret) {
			t.Fatalf("HIGH_SECRET_NO_CLOUD_LLM leaked %q into LLM output: %s", secret, string(redactedJSON))
		}
	}

	// 4. LocalExecutor path whitelist, armed lock, allowed_actions, broad-root block, and os.Root symlink protection
	baseDir := t.TempDir()
	allowedDir := filepath.Join(baseDir, "allowed")
	outsideDir := filepath.Join(baseDir, "outside")
	outputDir := filepath.Join(baseDir, "output")
	_ = os.MkdirAll(allowedDir, 0o700)
	_ = os.MkdirAll(outsideDir, 0o700)

	secretFile := filepath.Join(allowedDir, "temp-traces.txt")
	outsideFile := filepath.Join(outsideDir, "precious.txt")
	_ = os.WriteFile(secretFile, []byte("browser traces"), 0o600)
	_ = os.WriteFile(outsideFile, []byte("do not delete"), 0o600)

	symlinkEscape := filepath.Join(allowedDir, "escape-link")
	_ = os.Symlink(outsideFile, symlinkEscape)

	// Unarmed executor MUST keep ALL mutating actions DRY_RUN and AllSucceeded MUST be false!
	unarmed := NewLocalExecutor(LocalExecutorConfig{
		OutputRoot:     outputDir,
		AllowedRoots:   []string{allowedDir},
		AllowedActions: []string{"handover_package", "local_cleanup"},
		Armed:          false,
		DryRun:         false,
	})
	dec.Payload.Actions = []LegacyAction{
		{ID: "a1", Kind: "handover_package", Params: map[string]any{"output_subdir": "finance"}},
		{ID: "a2", Kind: "local_cleanup", Params: map[string]any{"target_path": secretFile}},
		{ID: "a3", Kind: "local_cleanup", Params: map[string]any{"target_path": symlinkEscape}},
		{ID: "a4", Kind: "local_cleanup", Params: map[string]any{"target_path": "/System"}},
	}
	repUnarmed := unarmed.ExecuteBundle(context.Background(), dec)
	if repUnarmed.AllSucceeded || !repUnarmed.HadDryRun {
		t.Fatalf("unarmed execution must NOT report AllSucceeded: %+v", repUnarmed)
	}
	if repUnarmed.Actions[0].Status != "DRY_RUN" || repUnarmed.Actions[1].Status != "DRY_RUN" {
		t.Fatalf("expected unarmed actions to stay DRY_RUN, got %+v", repUnarmed.Actions)
	}
	if repUnarmed.Actions[2].Status != "FAILED" || repUnarmed.Actions[3].Status != "FAILED" {
		t.Fatalf("expected symlink escape and /System to be FAILED, got %+v", repUnarmed.Actions)
	}
	if _, err := os.Stat(secretFile); err != nil {
		t.Fatal("unarmed executor deleted file!")
	}

	// AllowedActions enforcement: agent with ONLY handover_package MUST fail local_cleanup even when armed!
	handoverOnly := NewLocalExecutor(LocalExecutorConfig{
		OutputRoot:     outputDir,
		AllowedRoots:   []string{allowedDir},
		AllowedActions: []string{"handover_package"},
		Armed:          true,
		DryRun:         false,
	})
	repRestricted := handoverOnly.ExecuteBundle(context.Background(), dec)
	if repRestricted.Actions[0].Status != "SUCCEEDED" || repRestricted.Actions[1].Status != "FAILED" || repRestricted.AllSucceeded {
		t.Fatalf("allowed_actions failed to block local_cleanup: %+v", repRestricted)
	}
	if _, err := os.Stat(secretFile); err != nil {
		t.Fatal("restricted executor deleted file!")
	}

	// Broad AllowedRoots ("/") must be rejected!
	broadExec := NewLocalExecutor(LocalExecutorConfig{
		OutputRoot:     outputDir,
		AllowedRoots:   []string{"/"},
		AllowedActions: []string{"local_cleanup"},
		Armed:          true,
	})
	decCleanOnly := *dec
	decCleanOnly.Payload.Actions = []LegacyAction{{ID: "b1", Kind: "local_cleanup", Params: map[string]any{"target_path": secretFile}}}
	repBroad := broadExec.ExecuteBundle(context.Background(), &decCleanOnly)
	if repBroad.Actions[0].Status != "FAILED" {
		t.Fatalf("expected AllowedRoots=['/'] to be rejected, got %+v", repBroad.Actions[0])
	}

	// Properly armed & authorized executor deletes ONLY the whitelisted real file, NEVER outsideFile!
	armed := NewLocalExecutor(LocalExecutorConfig{
		OutputRoot:     outputDir,
		AllowedRoots:   []string{allowedDir},
		AllowedActions: []string{"handover_package", "local_cleanup"},
		Armed:          true,
		DryRun:         false,
	})
	decValid := *dec
	decValid.Payload.Actions = []LegacyAction{
		{ID: "a1", Kind: "handover_package", Params: map[string]any{"output_subdir": "finance"}},
		{ID: "a2", Kind: "local_cleanup", Params: map[string]any{"target_path": secretFile}},
	}
	repArmed := armed.ExecuteBundle(context.Background(), &decValid)
	if !repArmed.AllSucceeded {
		t.Fatalf("expected AllSucceeded=true for valid armed execution, got %+v", repArmed)
	}
	if _, err := os.Stat(secretFile); !os.IsNotExist(err) {
		t.Fatal("expected whitelisted secretFile to be deleted when armed")
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatal("outsideFile must remain untouched!")
	}
}
