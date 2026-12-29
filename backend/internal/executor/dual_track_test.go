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

func TestDefaultDenyRedactionCoversLettersAndAllSensitiveFields(t *testing.T) {
	// Even if someone mistakenly labels a personal letter as STANDARD, Default-Deny MUST still redact it!
	letter := LegacyPayload{
		Schema:          LegacyPayloadSchemaV1,
		Category:        "letter",
		Title:           "My Private Farewell Letter",
		Disposition:     "HANDOVER",
		ExecutorTarget:  "AGENT",
		Sensitivity:     SensitivityStandard,
		SummaryForAgent: "Tell Alice the secret passphrase XYZ",
		Actions: []LegacyAction{{
			ID:          "l1",
			Kind:        "handover_package",
			Description: "Secret description",
			Params:      map[string]any{"secret_note": "TOP_SECRET_123"},
		}},
		SensitiveFields: map[string]any{"note": "NEVER_LEAK"},
	}
	redacted := RedactForCloudLLM(letter)
	raw, _ := json.Marshal(redacted)
	for _, leak := range []string{"Farewell", "Alice", "XYZ", "Secret description", "TOP_SECRET_123", "NEVER_LEAK"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("Default-Deny leaked %q in letter category: %s", leak, string(raw))
		}
	}

	// STANDARD non-sensitive category (memories_media) still strips sensitive_fields & raw_fallback_text unconditionally.
	std := LegacyPayload{
		Schema:          LegacyPayloadSchemaV1,
		Category:        "memories_media",
		Title:           "Public Photos Export",
		Disposition:     "HANDOVER",
		ExecutorTarget:  "AGENT",
		Sensitivity:     SensitivityStandard,
		SummaryForAgent: "Archive public travel album",
		SensitiveFields: map[string]any{"hidden": "MUST_STRIP"},
		RawFallbackText: "RAW_MUST_STRIP",
	}
	redStd := RedactForCloudLLM(std)
	rawStd, _ := json.Marshal(redStd)
	if strings.Contains(string(rawStd), "MUST_STRIP") || strings.Contains(string(rawStd), "RAW_MUST_STRIP") {
		t.Fatalf("expected unconditional stripping of sensitive_fields/raw_fallback_text: %s", string(rawStd))
	}
}

func TestMacIORegActivityParsingAndDailyThrottle(t *testing.T) {
	unlockedRoot := `"IOConsoleUsers" = ({"kCGSSessionOnConsoleKey"=Yes,"kCGSessionLoginDoneKey"=Yes,"kCGSSessionUserNameKey"="alice"})`
	lockedRoot := `"IOConsoleUsers" = ({"kCGSSessionOnConsoleKey"=Yes,"kCGSessionLoginDoneKey"=Yes,"CGSSessionScreenIsLocked"=Yes})`
	activeHID := `| | "HIDIdleTime" = 42000000000` // 42s
	idleHID := `| | "HIDIdleTime" = 3600000000000` // 3600s

	if s := ParseMacIORegActivity(lockedRoot, activeHID, 900); s.Active || !s.ScreenLocked {
		t.Fatalf("locked screen must never be active: %+v", s)
	}
	if s := ParseMacIORegActivity(unlockedRoot, idleHID, 900); s.Active {
		t.Fatalf("idle session must not be active: %+v", s)
	}
	if s := ParseMacIORegActivity(unlockedRoot, activeHID, 900); !s.Active || s.IdleSeconds != 42 {
		t.Fatalf("expected unlocked active sample (42s), got %+v", s)
	}

	tmpDir := t.TempDir()
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	if HasRecentLocalHumanActivity(tmpDir, now, 30*time.Minute) {
		t.Fatal("expected no recent activity before recording")
	}
	if err := RecordLocalHumanActivity(tmpDir, now); err != nil {
		t.Fatal(err)
	}
	if !HasRecentLocalHumanActivity(tmpDir, now.Add(15*time.Minute), 30*time.Minute) {
		t.Fatal("expected recent activity within 30m")
	}
	if HasRecentLocalHumanActivity(tmpDir, now.Add(45*time.Minute), 30*time.Minute) {
		t.Fatal("expected stale activity past 30m to expire")
	}
	if ShouldThrottleDailyPassiveCheckin(tmpDir, now) {
		t.Fatal("should not throttle before first daily check-in")
	}
	if err := MarkDailyPassiveCheckin(tmpDir, now); err != nil {
		t.Fatal(err)
	}
	if !ShouldThrottleDailyPassiveCheckin(tmpDir, now.Add(2*time.Hour)) {
		t.Fatal("expected same-day check-in to be throttled")
	}
	if ShouldThrottleDailyPassiveCheckin(tmpDir, now.Add(25*time.Hour)) {
		t.Fatal("expected next-day check-in after 25h not to be throttled")
	}
}

func TestDualTrackOrderingIdempotentCleanupEnvIsolationAndWatchdog(t *testing.T) {
	baseDir := t.TempDir()
	allowedDir := filepath.Join(baseDir, "allowed")
	outputDir := filepath.Join(baseDir, "output")
	orderFile := filepath.Join(baseDir, "order.log")
	_ = os.MkdirAll(allowedDir, 0o700)

	// Create a harmless executable stub (python3 is non-shell; we create a standalone executable binary script via env python3)
	// Note: ValidateAgentCLITemplate rejects shells (sh/bash/zsh), so a compiled-style or python3 script executable works cleanly.
	stubPath := filepath.Join(baseDir, "mock-agent-cli")
	stubCode := `#!/usr/bin/env python3
import os, sys, time
prompt = sys.stdin.read()
if "AFTERGLOW_AGENT_TOKEN" in os.environ or "AFTERGLOW_AGENT_CLAIM_KEY" in os.environ:
    sys.stderr.write("LEAKED_AFTERGLOW_ENV")
    sys.exit(99)
mode = sys.argv[1] if len(sys.argv) > 1 else "ok"
if mode == "stall":
    time.sleep(30)
    sys.exit(0)
order_file = sys.argv[2]
with open(order_file, "a") as f:
    for line in prompt.splitlines():
        if line.startswith("ActionID:"):
            f.write(line.strip() + "\n")
print("step completed", flush=True)
`
	if err := os.WriteFile(stubPath, []byte(stubCode), 0o700); err != nil {
		t.Fatal(err)
	}

	// Verify 0644 config file is rejected (fail-closed)
	badCfgPath := filepath.Join(baseDir, "bad-cli.json")
	cfgObj := AgentCLIConfig{
		DefaultPreset: "mock",
		Presets: map[string]AgentCLITemplate{
			"mock":  {BinaryPath: stubPath, Args: []string{"ok", orderFile}, IdleTimeoutSec: 5, MaxTotalSec: 30},
			"stall": {BinaryPath: stubPath, Args: []string{"stall", orderFile}, IdleTimeoutSec: 1, MaxTotalSec: 10},
		},
	}
	rawCfg, _ := json.Marshal(cfgObj)
	if err := os.WriteFile(badCfgPath, rawCfg, 0o600); err != nil {
		t.Fatal(err)
	}
	// The synthetic config must have the intended mode even with a private umask.
	if err := os.Chmod(badCfgPath, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAgentCLIConfigStrict(badCfgPath); err == nil {
		t.Fatal("expected 0644 CLI config to be rejected")
	}

	// Verify shell binary is rejected
	if err := ValidateAgentCLITemplate(AgentCLITemplate{BinaryPath: "/bin/sh", Args: []string{"-c", "echo hi"}}); err == nil {
		t.Fatal("expected /bin/sh preset to be rejected")
	}

	goodCfgPath := filepath.Join(baseDir, "good-cli.json")
	_ = os.WriteFile(goodCfgPath, rawCfg, 0o600)
	loadedCfg, err := LoadAgentCLIConfigStrict(goodCfgPath)
	if err != nil {
		t.Fatalf("LoadAgentCLIConfigStrict failed on 0600 config: %v", err)
	}

	// Inject sensitive env vars into parent process to prove Track 2 strips them completely!
	t.Setenv("AFTERGLOW_AGENT_TOKEN", "agag_must_not_leak")
	t.Setenv("AFTERGLOW_AGENT_CLAIM_KEY", "AGCK-MUST-NOT-LEAK")

	targetFile := filepath.Join(allowedDir, "old-cache.tmp")
	_ = os.WriteFile(targetFile, []byte("tmp"), 0o600)

	// Build a STANDARD non-sensitive bundle with mixed Track 2 (listed FIRST!) and Track 1 actions + priorities
	bundle := &DecryptedBundle{
		BundleID: "bnd-dual", ItemID: "item-dual", ItemVersion: 1, ReleaseID: "rel-dual",
		Payload: LegacyPayload{
			Schema:         LegacyPayloadSchemaV1,
			Category:       "memories_media",
			Title:          "Cleanup and Social Archive",
			Disposition:    "HANDOVER",
			ExecutorTarget: "AGENT",
			Sensitivity:    SensitivityStandard,
			Actions: []LegacyAction{
				{ID: "cli-low", Kind: "agent_cli_task", Priority: 200, Params: map[string]any{"cli_preset": "mock", "instruction": "low priority task"}},
				{ID: "cli-high", Kind: "agent_cli_task", Priority: 10, Params: map[string]any{"cli_preset": "mock", "instruction": "high priority task"}},
				{ID: "clean-1", Kind: "local_cleanup", Params: map[string]any{"target_path": targetFile}},
				{ID: "clean-absent", Kind: "local_cleanup", Params: map[string]any{"target_path": filepath.Join(allowedDir, "already-gone.tmp")}},
			},
		},
	}

	// Track 2 must be blocked if ExternalAgentCLI permission is false!
	permsNoCLI := LocalPermissions{WhitelistFS: true, ExternalAgentCLI: false}
	execNoCLI := NewLocalExecutor(LocalExecutorConfig{
		OutputRoot:     outputDir,
		AllowedRoots:   []string{allowedDir},
		AllowedActions: []string{"local_cleanup", "agent_cli_task"},
		Permissions:    &permsNoCLI,
		AgentCLIConfig: loadedCfg,
		Armed:          true,
	})
	repNoCLI := execNoCLI.ExecuteBundle(context.Background(), bundle)
	if repNoCLI.AllSucceeded {
		t.Fatalf("expected agent_cli_task to fail when ExternalAgentCLI=false: %+v", repNoCLI)
	}
	// Track 1 cleanups still ran first and succeeded (including idempotent already-gone target)!
	if repNoCLI.Actions[0].Kind != "local_cleanup" || repNoCLI.Actions[0].Status != "SUCCEEDED" || repNoCLI.Actions[1].Status != "SUCCEEDED" {
		t.Fatalf("expected Track 1 cleanups to run first and succeed idempotently: %+v", repNoCLI.Actions)
	}

	// Now enable ExternalAgentCLI -> Track 1 runs first, then cli-high (prio 10), then cli-low (prio 200), with sanitized env!
	permsFull := LocalPermissions{WhitelistFS: true, ExternalAgentCLI: true}
	execFull := NewLocalExecutor(LocalExecutorConfig{
		OutputRoot:     outputDir,
		AllowedRoots:   []string{allowedDir},
		AllowedActions: []string{"local_cleanup", "agent_cli_task"},
		Permissions:    &permsFull,
		AgentCLIConfig: loadedCfg,
		Armed:          true,
	})
	repFull := execFull.ExecuteBundle(context.Background(), bundle)
	if !repFull.AllSucceeded {
		t.Fatalf("expected dual-track execution to succeed: %+v", repFull)
	}
	orderRaw, err := os.ReadFile(orderFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(orderRaw)), "\n")
	if len(lines) != 2 || lines[0] != "ActionID: cli-high" || lines[1] != "ActionID: cli-low" {
		t.Fatalf("expected priority order [cli-high, cli-low], got %v", lines)
	}

	// High-secret payload MUST be blocked from Track 2 even when armed & permitted!
	secretBundle := *bundle
	secretBundle.Payload.Sensitivity = SensitivityHighSecretNoCloud
	secretBundle.Payload.Actions = []LegacyAction{{ID: "cli-sec", Kind: "agent_cli_task", Params: map[string]any{"cli_preset": "mock", "instruction": "nope"}}}
	repSec := execFull.ExecuteBundle(context.Background(), &secretBundle)
	if repSec.AllSucceeded || repSec.Actions[0].Status != "FAILED" {
		t.Fatalf("expected high-secret bundle to be blocked from Track 2: %+v", repSec)
	}

	// Stalled Track 2 process MUST be killed promptly by idle watchdog (1s idle timeout)
	stallBundle := *bundle
	stallBundle.Payload.Actions = []LegacyAction{{ID: "cli-stall", Kind: "agent_cli_task", Params: map[string]any{"cli_preset": "stall", "instruction": "hang"}}}
	start := time.Now()
	repStall := execFull.ExecuteBundle(context.Background(), &stallBundle)
	elapsed := time.Since(start)
	if repStall.AllSucceeded || repStall.Actions[0].Status != "FAILED" || !strings.Contains(repStall.Actions[0].Detail, "stalled") {
		t.Fatalf("expected stalled CLI to be killed by idle watchdog: %+v", repStall)
	}
	if elapsed > 6*time.Second {
		t.Fatalf("watchdog took too long to terminate stalled CLI: %v", elapsed)
	}

	// Verify RunReadinessProbe checks config & key match without executing CLIs
	pub, _, _ := agcrypto.GenerateOwnerSignKeyPair()
	ck, _ := agcrypto.RandomBytes(32)
	rRep := RunReadinessProbe(context.Background(), ReadinessConfig{
		Armed:               false,
		OwnerPub:            pub,
		ExpectedOwnerPubB64: agcrypto.EncodeBase64URL(pub),
		ClaimKey:            ck,
		Permissions:         permsFull,
		AllowedRoots:        []string{allowedDir},
		AgentCLIConfigPath:  goodCfgPath,
		TokenExpiresUTC:     time.Now().UTC().Add(10 * 24 * time.Hour).Format("2006-01-02T15:04:05Z"),
	})
	if !rRep.OwnerPubMatches || !rRep.AgentCLIReady || rRep.AgentCLIPresets != 2 {
		t.Fatalf("unexpected readiness report: %+v", rRep)
	}
	if rRep.TokenDaysRemaining == nil || *rRep.TokenDaysRemaining > 10 {
		t.Fatalf("expected token expiry warning <= 10d, got %+v", rRep)
	}

	// Verify symlink to /bin/sh is rejected even with innocent basename
	fakeAgentLink := filepath.Join(baseDir, "codex-fake")
	_ = os.Symlink("/bin/sh", fakeAgentLink)
	if err := ValidateAgentCLITemplate(AgentCLITemplate{BinaryPath: fakeAgentLink}); err == nil {
		t.Fatal("expected symlink pointing to /bin/sh to be rejected")
	}

	// Verify multi-user console UID isolation and max HIDIdleTime selection
	multiRoot := `"IOConsoleUsers" = ({"kCGSSessionOnConsoleKey"=Yes,"kCGSessionLoginDoneKey"=Yes,"kCGSSessionUserIDKey"=502},{"kCGSSessionOnConsoleKey"=No,"kCGSessionLoginDoneKey"=Yes,"kCGSSessionUserIDKey"=501,"CGSSessionScreenIsLocked"=Yes})`
	multiHID := `"HIDIdleTime" = 5000000000` + "\n" + `"HIDIdleTime" = 2000000000000` // 5s and 2000s -> max 2000s > 900s
	if s := ParseMacIORegActivityForUID(multiRoot, `"HIDIdleTime" = 5000000000`, 900, 501); s.Active {
		t.Fatalf("expected different on-console UID 502 not to authenticate UID 501: %+v", s)
	}
	if s := ParseMacIORegActivityForUID(multiRoot, multiHID, 900, 502); s.Active {
		t.Fatalf("expected max HIDIdleTime 2000s to fail closed over 5s entry: %+v", s)
	}

	// Verify unknown/empty executor_target fails closed with HadPolicyFailure
	badTarget := *bundle
	badTarget.Payload.ExecutorTarget = ""
	repBadTarget := execFull.ExecuteBundle(context.Background(), &badTarget)
	if !repBadTarget.HadPolicyFailure || repBadTarget.AllSucceeded {
		t.Fatalf("expected empty executor_target to fail closed with HadPolicyFailure: %+v", repBadTarget)
	}

	// Verify final-component symlink inside allowedDir is REJECTED rather than deleting its target inside allowedDir!
	preciousInside := filepath.Join(allowedDir, "keep-me.txt")
	_ = os.WriteFile(preciousInside, []byte("precious"), 0o600)
	intraLink := filepath.Join(allowedDir, "intra-link")
	_ = os.Symlink(preciousInside, intraLink)
	symBundle := *bundle
	symBundle.Payload.Actions = []LegacyAction{{ID: "sym-del", Kind: "local_cleanup", Params: map[string]any{"target_path": intraLink}}}
	repSym := execFull.ExecuteBundle(context.Background(), &symBundle)
	if repSym.AllSucceeded || repSym.Actions[0].Status != "FAILED" {
		t.Fatalf("expected intra-root final symlink cleanup to be rejected: %+v", repSym)
	}
	if _, err := os.Stat(preciousInside); err != nil {
		t.Fatal("preciousInside target was deleted via final symlink!")
	}

	// Verify 50 roots readiness report stays bounded well under 4 KiB and NEVER leaks folder names!
	manyRoots := make([]string, 0, 50)
	for i := 0; i < 50; i++ {
		d := filepath.Join(baseDir, "SensitiveBankFolderName_"+string(rune('A'+(i%26))))
		_ = os.MkdirAll(d, 0o700)
		manyRoots = append(manyRoots, d)
	}
	bigRep := RunReadinessProbe(context.Background(), ReadinessConfig{
		Armed:        false,
		Permissions:  LocalPermissions{WhitelistFS: true},
		AllowedRoots: manyRoots,
	})
	bigJSON, _ := json.Marshal(bigRep)
	if len(bigJSON) > 3000 {
		t.Fatalf("expected bounded readiness JSON (<3000B), got %dB", len(bigJSON))
	}
	if strings.Contains(string(bigJSON), "SensitiveBankFolderName") {
		t.Fatalf("readiness report leaked folder basename: %s", string(bigJSON))
	}
}
