package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"encoding/xml"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/afterglow-project/afterglow/internal/agentclient"
	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/executor"
	"github.com/afterglow-project/afterglow/internal/tandem"
)

const (
	perCycleTimeout     = 2 * time.Minute
	postMortemExecLimit = 2*time.Hour + 5*time.Minute
	maxHeartbeatMetaCap = 3600 // Keep safely under server's 4096-byte metadata cap
	webhookDedupTTL     = 10 * time.Minute
	maxWebhookDedupKeys = 2048
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}
	loadLocalCompanionEnv()
	cmd := os.Args[1]
	args := os.Args[2:]

	switch cmd {
	case "run":
		runLoopCmd(args)
	case "sync-reminder":
		syncReminderCmd(args)
	case "status":
		statusCmd(args)
	case "webhook-serve":
		webhookServeCmd(args)
	case "sandbox-drill":
		sandboxDrillCmd(args)
	case "print-launchd":
		printLaunchdCmd(args)
	default:
		printUsage()
		os.Exit(2)
	}
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `afterglow-companion — Native macOS Companion & Dual-Track Post-Mortem Executor for AfterGlow

Usage:
  afterglow-companion run [flags]             Run periodic pulse poll, unlocked human-activity passive check-in, Tandem reminder sync, readiness probe & post-mortem executor
  afterglow-companion sync-reminder [flags]   One-shot Tandem Apple Reminders synchronization
  afterglow-companion status [flags]          Check AfterGlow control plane pulse, Tandem.app & local readiness status
  afterglow-companion webhook-serve [flags]   Listen on loopback for HMAC-SHA256 signed release webhooks to wake up immediately
  afterglow-companion sandbox-drill [flags]   Run a real end-to-end signed cleanup/handover drill inside an isolated sandbox directory
  afterglow-companion print-launchd [flags]   Print a hardened macOS launchd plist (Umask 0077) for auto-start across reboots

Environment Variables:
  AFTERGLOW_URL                   Control plane URL (default http://127.0.0.1:8080)
  AFTERGLOW_AGENT_TOKEN           Bearer token (agag_...) issued by /api/v1/agents
  AFTERGLOW_PASSIVE_TOKEN         Separate passive keep-alive token (ACTIVE-only, unlocked human check + server strong recheck cap; NEVER inherited by Track 2 subprocesses)
  AFTERGLOW_OWNER_SIGN_PUB        Pinned Owner Ed25519 public key (base64url) for fail-closed signature verification
  AFTERGLOW_AGENT_CLAIM_KEY       Local Agent ClaimKey (or prefer --claim-key-file pointing to a 0600 file)
  AFTERGLOW_AGENT_CLAIM_KEY_FILE  Path to a 0600 file containing the local Agent ClaimKey
  AFTERGLOW_AGENT_CLI_CONFIG      Path to a 0600 JSON file defining whitelisted Track 2 local Agent CLI presets
  AFTERGLOW_WEBHOOK_SECRET        HMAC-SHA256 secret (agwh_...) for webhook-serve verification
  TANDEM_BIN                      Optional override path to tandem CLI
`)
}

type commonFlags struct {
	baseURL            string
	agentToken         string
	consoleURL         string
	statePath          string
	tandemBin          string
	listID             string
	claimKeyFile       string
	agentCLIConfigPath string
	systemTCCRoots     string
	reminderDays       int
	reminderHour       int
	maxHumanIdleSec    int64
	enablePassive      bool
	enableReminders    bool
	enableWhitelistFS  bool
	enableSystemTCC    bool
	enableExternalCLI  bool
	dryRun             bool
}

func registerCommonFlags(fs *flag.FlagSet) *commonFlags {
	home, _ := os.UserHomeDir()
	c := &commonFlags{}
	fs.StringVar(&c.baseURL, "url", getenvDefault("AFTERGLOW_URL", "http://127.0.0.1:8080"), "Afterglow control plane URL")
	fs.StringVar(&c.agentToken, "token", os.Getenv("AFTERGLOW_AGENT_TOKEN"), "Agent Bearer token (agag_...)")
	fs.StringVar(&c.consoleURL, "console-url", os.Getenv("AFTERGLOW_CONSOLE_URL"), "Public console URL placed in reminder notes")
	fs.StringVar(&c.statePath, "state", getenvDefault("AFTERGLOW_STATE_PATH", filepath.Join(home, ".afterglow", "companion-state.json")), "Local companion state file path")
	fs.StringVar(&c.tandemBin, "tandem-bin", "", "Optional explicit path to afterglow-reminders or tandem CLI")
	fs.StringVar(&c.listID, "list-id", os.Getenv("AFTERGLOW_REMINDER_LIST_ID"), "Optional Apple Reminders list ID")
	fs.StringVar(&c.claimKeyFile, "claim-key-file", os.Getenv("AFTERGLOW_AGENT_CLAIM_KEY_FILE"), "Path to 0600 file containing local Agent ClaimKey")
	fs.StringVar(&c.agentCLIConfigPath, "agent-cli-config", os.Getenv("AFTERGLOW_AGENT_CLI_CONFIG"), "Path to 0600 JSON file defining Track 2 local Agent CLI presets")
	fs.StringVar(&c.systemTCCRoots, "system-tcc-roots", os.Getenv("AFTERGLOW_SYSTEM_TCC_ROOTS"), "Comma-separated whitelist for system_tcc_cleanup (Track 1 native only)")
	fs.IntVar(&c.reminderDays, "reminder-days", 15, "Days between routine check-in reminders")
	fs.IntVar(&c.reminderHour, "reminder-hour", 10, "Local daytime hour (7-22) for routine reminders")
	fs.Int64Var(&c.maxHumanIdleSec, "max-human-idle-sec", executor.DefaultMaxHumanIdleSec, "Max HID idle seconds to treat unlocked macOS session as human-active")
	fs.BoolVar(&c.enablePassive, "enable-passive-checkin", true, "Enable throttled (max 1/day) passive check-in when unlocked macOS human activity is detected (requires separate AFTERGLOW_PASSIVE_TOKEN)")
	fs.BoolVar(&c.enableReminders, "enable-reminders", true, "Enable Tandem Apple Reminders synchronization")
	fs.BoolVar(&c.enableWhitelistFS, "enable-whitelist-fs", false, "Opt-in: allow Track 1 media_export / local_cleanup inside --allowed-roots")
	fs.BoolVar(&c.enableSystemTCC, "enable-system-tcc", false, "Opt-in: allow Track 1 native system_tcc_cleanup inside --system-tcc-roots (requires macOS Full Disk Access)")
	fs.BoolVar(&c.enableExternalCLI, "enable-agent-cli", false, "Opt-in: allow Track 2 whitelisted external Agent CLI dispatch for STANDARD personalized tasks")
	fs.BoolVar(&c.dryRun, "dry-run", false, "Simulate Tandem & skip claiming production directives")
	return c
}

func (c *commonFlags) permissions() executor.LocalPermissions {
	return executor.LocalPermissions{
		PassiveCheckin:   c.enablePassive,
		RemindersSync:    c.enableReminders,
		WhitelistFS:      c.enableWhitelistFS,
		SystemTCCCleanup: c.enableSystemTCC,
		ExternalAgentCLI: c.enableExternalCLI,
	}
}

func (c *commonFlags) client() *agentclient.Client {
	return agentclient.New(c.baseURL, c.agentToken, os.Getenv("AFTERGLOW_PASSIVE_TOKEN"))
}

func (c *commonFlags) tandemClient() *tandem.Client {
	tc, err := tandem.NewClient(c.tandemBin)
	if err != nil {
		log.Printf("companion: tandem CLI unavailable (%v); continuing without reminder sync", err)
		return nil
	}
	return tc
}

func (c *commonFlags) syncer(tc *tandem.Client) *tandem.ReminderSyncer {
	cu := c.consoleURL
	if cu == "" {
		cu = c.baseURL
	}
	return tandem.NewReminderSyncer(tc, tandem.SyncConfig{
		StatePath:    c.statePath,
		ConsoleURL:   cu,
		ListID:       c.listID,
		IntervalDays: c.reminderDays,
		LocalHour:    c.reminderHour,
		Location:     time.Local,
		DryRun:       c.dryRun,
	})
}

func runLoopCmd(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	cf := registerCommonFlags(fs)
	interval := fs.Duration("interval", 15*time.Minute, "Polling interval")
	once := fs.Bool("once", false, "Run a single cycle and exit")
	armed := fs.Bool("armed", false, "Enable real execution of post-mortem directives (default false = safety lock)")
	home, _ := os.UserHomeDir()
	outputRoot := fs.String("output-root", getenvDefault("AFTERGLOW_OUTPUT_ROOT", filepath.Join(home, ".afterglow", "postmortem-output")), "Directory for handover & backup output")
	allowedRoots := fs.String("allowed-roots", os.Getenv("AFTERGLOW_ALLOWED_ROOTS"), "Comma-separated whitelist of directories permitted for media_export / local_cleanup")
	_ = fs.Parse(args)

	ownerPub, claimKey := loadLocalCryptoKeys(cf.claimKeyFile)
	perms := cf.permissions()
	var cliCfg *executor.AgentCLIConfig
	if perms.ExternalAgentCLI && strings.TrimSpace(cf.agentCLIConfigPath) != "" {
		loaded, lErr := executor.LoadAgentCLIConfigStrict(cf.agentCLIConfigPath)
		if lErr != nil {
			log.Printf("companion: Track 2 agent CLI config rejected (fail-closed): %v", lErr)
		} else {
			cliCfg = loaded
		}
	}
	execCfg := executor.LocalExecutorConfig{
		OutputRoot:     *outputRoot,
		AllowedRoots:   splitCSV(*allowedRoots),
		SystemTCCRoots: splitCSV(cf.systemTCCRoots),
		Permissions:    &perms,
		AgentCLIConfig: cliCfg,
		Armed:          *armed,
		DryRun:         cf.dryRun,
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	cycle := func() error {
		return runCompanionCycle(ctx, cf, execCfg, ownerPub, claimKey)
	}

	if err := cycle(); err != nil && *once {
		log.Fatalf("companion: cycle failed: %v", err)
	}
	if *once {
		return
	}
	ticker := time.NewTicker(*interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = cycle()
		}
	}
}

func runCompanionCycle(
	rootCtx context.Context,
	cf *commonFlags,
	baseExecCfg executor.LocalExecutorConfig,
	ownerPub ed25519.PublicKey,
	claimKey []byte,
) error {
	pollCtx, pollCancel := context.WithTimeout(rootCtx, perCycleTimeout)
	defer pollCancel()

	cli := cf.client()
	view, err := cli.GetPulse(pollCtx)
	if err != nil {
		log.Printf("companion: pulse poll failed: %v", err)
		return err
	}
	log.Printf("companion: pulse=%s mode=%s/%s epoch=%d role=%s pending_directives=%d",
		view.Status, view.DeploymentMode, view.RuntimeProfile, view.StateEpoch, view.AgentRole, view.PendingDirectiveCount)

	stateDir := filepath.Dir(cf.statePath)
	now := time.Now()
	perms := cf.permissions()

	// 1. Unlocked macOS human-activity sensing (locked or idle machine NEVER extends Owner liveness).
	actSample := executor.DetectMacHumanActivity(pollCtx, cf.maxHumanIdleSec)
	if actSample.Active {
		_ = executor.RecordLocalHumanActivity(stateDir, now)
	}
	passiveStatus := "disabled"
	if perms.PassiveCheckin && !cf.dryRun {
		if view.AgentRole != engine.AgentRoleCompanion && view.AgentRole != engine.AgentRoleExecutor {
			passiveStatus = "blocked_unknown_role"
		} else if view.Status != engine.StatusActive {
			passiveStatus = "blocked_non_active"
		} else if strings.TrimSpace(os.Getenv("AFTERGLOW_PASSIVE_TOKEN")) == "" {
			passiveStatus = "no_passive_token"
		} else if !actSample.Active {
			passiveStatus = "idle_or_locked:" + actSample.Reason
		} else if executor.ShouldThrottleDailyPassiveCheckin(stateDir, now) {
			passiveStatus = "throttled_today"
		} else if pRes, pErr := cli.PassiveCheckin(pollCtx); pErr != nil {
			log.Printf("companion: passive check-in failed: %v", pErr)
			passiveStatus = "error"
		} else if pRes.Status != engine.StatusActive {
			log.Printf("companion: passive check-in returned non-ACTIVE status %s", pRes.Status)
			passiveStatus = "non_active:" + string(pRes.Status)
		} else {
			if mErr := executor.MarkDailyPassiveCheckin(stateDir, now); mErr != nil {
				log.Printf("companion: warning failed to persist daily throttle: %v", mErr)
			}
			passiveStatus = "checked_in"
			log.Printf("companion: passive check-in recorded (unlocked human activity, idle=%ds)", actSample.IdleSeconds)
		}
	}

	// 2. Tandem Apple Reminders synchronization (respects granular RemindersSync opt-in).
	var tc *tandem.Client
	syncMeta := map[string]any{
		"status":         string(view.Status),
		"passive_status": passiveStatus,
	}
	if perms.RemindersSync {
		tc = cf.tandemClient()
		if tc != nil {
			res, sErr := cf.syncer(tc).Sync(pollCtx, view)
			if sErr != nil {
				log.Printf("companion: tandem reminder sync skipped/error: %v", sErr)
				syncMeta["tandem_ok"] = false
			} else {
				log.Printf("companion: tandem sync action=%s msg=%s", res.Action, res.Message)
				syncMeta["tandem_ok"] = true
				syncMeta["tandem_action"] = res.Action
				syncMeta["tandem_due"] = res.DueDate
			}
		}
	}

	// 3. Non-destructive readiness probe reported alongside heartbeat (NEVER runs external CLIs, bounded < 4 KiB).
	readiness := executor.RunReadinessProbe(pollCtx, executor.ReadinessConfig{
		Armed:               baseExecCfg.Armed,
		OwnerPub:            ownerPub,
		ExpectedOwnerPubB64: view.OwnerSignPubB64URL,
		ClaimKey:            claimKey,
		Permissions:         perms,
		AllowedRoots:        baseExecCfg.AllowedRoots,
		SystemTCCRoots:      baseExecCfg.SystemTCCRoots,
		AgentCLIConfigPath:  cf.agentCLIConfigPath,
		TandemAvailable:     tc != nil,
		TokenExpiresUTC:     view.TokenExpiresUTC,
		Now:                 now.UTC(),
	})
	syncMeta["readiness"] = readiness
	if rawMeta, mErr := json.Marshal(syncMeta); mErr == nil && len(rawMeta) > maxHeartbeatMetaCap {
		// Compact fallback so heartbeat NEVER gets rejected with 400 METADATA_TOO_LARGE
		syncMeta["readiness"] = map[string]any{
			"checked_utc":          readiness.CheckedUTC,
			"armed":                readiness.Armed,
			"owner_pub_configured": readiness.OwnerPubConfigured,
			"owner_pub_matches":    readiness.OwnerPubMatches,
			"claim_key_ready":      readiness.ClaimKeyConfigured,
			"permissions":          readiness.Permissions,
			"roots_ok":             readiness.AllowedRootsOK,
			"roots_total":          readiness.AllowedRootsTotal,
			"agent_cli_ready":      readiness.AgentCLIReady,
			"agent_cli_presets":    readiness.AgentCLIPresets,
			"filevault_enabled":    readiness.FileVaultEnabled,
			"token_days_left":      readiness.TokenDaysRemaining,
			"warnings_count":       len(readiness.Warnings),
			"truncated_for_limit":  true,
		}
	}

	if hbErr := cli.SendHeartbeat(pollCtx, syncMeta); hbErr != nil {
		log.Printf("companion: heartbeat failed: %v", hbErr)
		return hbErr
	}

	// Always process harmless Owner-triggered DRY_RUN_TEST self-check pings for COMPANION in any state,
	// and for EXECUTOR whenever not actively running post-mortem armed claims.
	isPostMortem := view.Status == engine.StatusReleasing || view.Status == engine.StatusReleaseSubmitted
	if view.PendingDirectiveCount > 0 && (view.AgentRole != engine.AgentRoleExecutor || !isPostMortem) {
		processDryRunDirectives(pollCtx, cli, baseExecCfg, ownerPub, claimKey, tc != nil)
	}

	// Post-mortem execution path: decoupled from 2m poll timeout so Track 2 tasks can run up to the 2h hard ceiling!
	if view.AgentRole == engine.AgentRoleExecutor && isPostMortem {
		if cf.dryRun || !baseExecCfg.Armed {
			log.Printf("companion: post-mortem directives ready (pending=%d), skipping claim because dry_run=%v armed=%v",
				view.PendingDirectiveCount, cf.dryRun, baseExecCfg.Armed)
			return nil
		}
		execCtx, execCancel := context.WithTimeout(rootCtx, postMortemExecLimit)
		defer execCancel()
		processClaimedDirectives(execCtx, cli, baseExecCfg, ownerPub, claimKey)
	}
	return nil
}

func processDryRunDirectives(
	ctx context.Context,
	cli *agentclient.Client,
	baseExecCfg executor.LocalExecutorConfig,
	ownerPub ed25519.PublicKey,
	claimKey []byte,
	tandemAvailable bool,
) {
	res, err := cli.ClaimDirectives(ctx, 2)
	if err != nil {
		log.Printf("companion: dry-run claim skipped/error: %v", err)
		return
	}
	host, _ := os.Hostname()
	for _, d := range res.Directives {
		if d.Kind != engine.DirectiveKindDryRunTest {
			continue
		}
		if _, repErr := cli.ReportDirective(ctx, d.ID, d.ClaimToken, engine.DirectiveStatusSucceeded, map[string]any{
			"kind":                 engine.DirectiveKindDryRunTest,
			"hostname":             host,
			"owner_pub_configured": len(ownerPub) == ed25519.PublicKeySize,
			"claim_key_configured": len(claimKey) == agcrypto.KeySize256,
			"allowed_roots_count":  len(baseExecCfg.AllowedRoots),
			"armed":                baseExecCfg.Armed,
			"tandem_available":     tandemAvailable,
			"note":                 "本机伴侣安全试跑连通成功（零文件改动，生前零密文访问）",
		}, ""); repErr != nil {
			log.Printf("companion: dry-run report failed for %s: %v", d.ID, repErr)
		}
	}
}

func processClaimedDirectives(
	ctx context.Context,
	cli *agentclient.Client,
	baseExecCfg executor.LocalExecutorConfig,
	ownerPub ed25519.PublicKey,
	claimKey []byte,
) {
	res, err := cli.ClaimDirectives(ctx, 1)
	if err != nil {
		log.Printf("companion: claim directives failed: %v", err)
		return
	}
	for _, d := range res.Directives {
		if _, rErr := cli.ReportDirective(ctx, d.ID, d.ClaimToken, engine.DirectiveStatusRunning, map[string]any{
			"phase": "starting_local_verification",
		}, ""); rErr != nil {
			log.Printf("companion: failed to acknowledge RUNNING for directive %s: %v", d.ID, rErr)
			continue
		}

		if d.Kind == engine.DirectiveKindDryRunTest {
			host, _ := os.Hostname()
			_, _ = cli.ReportDirective(ctx, d.ID, d.ClaimToken, engine.DirectiveStatusSucceeded, map[string]any{
				"kind":                 engine.DirectiveKindDryRunTest,
				"hostname":             host,
				"owner_pub_configured": len(ownerPub) == ed25519.PublicKeySize,
				"claim_key_configured": len(claimKey) == agcrypto.KeySize256,
				"allowed_roots_count":  len(baseExecCfg.AllowedRoots),
				"armed":                baseExecCfg.Armed,
				"note":                 "本机执行器安全试跑连通成功",
			}, "")
			continue
		}

		if d.Kind == "RELEASE_SIGNAL" {
			_, _ = cli.ReportDirective(ctx, d.ID, d.ClaimToken, engine.DirectiveStatusSucceeded, map[string]any{
				"kind":       "RELEASE_SIGNAL",
				"release_id": d.ReleaseID,
				"note":       "release signal acknowledged by companion",
			}, "")
			continue
		}

		if len(ownerPub) != ed25519.PublicKeySize || len(claimKey) != agcrypto.KeySize256 {
			// Missing local keys is recoverable once configured — defer via RETRY instead of permanent FAILED!
			_, _ = cli.ReportDirective(ctx, d.ID, d.ClaimToken, engine.DirectiveStatusRetry, map[string]any{
				"reason": "missing_local_keys",
			}, "AFTERGLOW_OWNER_SIGN_PUB or AFTERGLOW_AGENT_CLAIM_KEY not configured on local executor")
			continue
		}

		var rawBundles []json.RawMessage
		if err := json.Unmarshal(d.Bundles, &rawBundles); err != nil {
			_, _ = cli.ReportDirective(ctx, d.ID, d.ClaimToken, engine.DirectiveStatusFailed, nil, "invalid bundles_json: "+err.Error())
			continue
		}

		cfg := baseExecCfg
		cfg.AllowedActions = d.AllowedActions
		dirID := d.ID
		claimTok := d.ClaimToken
		cfg.ProgressCallback = func(progressSeq int, step string) {
			pCtx, pCancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer pCancel()
			if _, pErr := cli.ReportDirective(pCtx, dirID, claimTok, engine.DirectiveStatusRunning, map[string]any{
				"progress_seq": progressSeq,
				"step":         step,
			}, ""); pErr != nil {
				log.Printf("companion: progress heartbeat renewal failed for %s: %v", dirID, pErr)
			}
		}
		localExec := executor.NewLocalExecutor(cfg)

		reports := make([]executor.BundleExecutionReport, 0, len(rawBundles))
		allSucceeded := len(rawBundles) > 0
		hadCryptoOrPolicyErr := false
		hadTransientOrUnarmed := false

		for _, rawB := range rawBundles {
			db, decErr := executor.DecryptAndVerifyBundle(ownerPub, claimKey, rawB)
			if decErr != nil {
				allSucceeded = false
				hadCryptoOrPolicyErr = true
				reports = append(reports, executor.BundleExecutionReport{
					HadFailure:       true,
					HadPolicyFailure: true,
					Actions: []executor.ActionExecutionResult{{
						Kind:   "verify_decrypt",
						Status: "FAILED",
						Detail: decErr.Error(),
					}},
				})
				continue
			}
			rep := localExec.ExecuteBundle(ctx, db)
			if rep.TerminalHumanSkip {
				// Deterministic HUMAN-only bundle: acknowledge cleanly without retrying 96 times.
				reports = append(reports, rep)
				continue
			}
			if !rep.AllSucceeded {
				allSucceeded = false
				if rep.HadPolicyFailure {
					hadCryptoOrPolicyErr = true
				} else if rep.HadDryRun {
					hadTransientOrUnarmed = true
				}
			}
			reports = append(reports, rep)
		}

		// Cap action details in summary so report payload always fits well under server 16 KiB limit.
		for i := range reports {
			if len(reports[i].Actions) > 20 {
				omitted := len(reports[i].Actions) - 20
				reports[i].Actions = append(reports[i].Actions[:20], executor.ActionExecutionResult{
					ActionID: "-",
					Kind:     "truncated",
					Status:   "SKIPPED",
					Detail:   fmt.Sprintf("+%d more actions omitted", omitted),
				})
			}
			for j := range reports[i].Actions {
				if len(reports[i].Actions[j].Detail) > 200 {
					reports[i].Actions[j].Detail = reports[i].Actions[j].Detail[:200] + "..."
				}
			}
		}

		// Always report outcome on an uncanceled short-timeout context so lease/status updates succeed even after shutdown/timeout.
		repCtx, repCancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		var repErr error
		switch {
		case allSucceeded:
			_, repErr = cli.ReportDirective(repCtx, d.ID, d.ClaimToken, engine.DirectiveStatusSucceeded, map[string]any{
				"bundles_processed": len(rawBundles),
				"reports":           reports,
			}, "")
		case hadCryptoOrPolicyErr:
			_, repErr = cli.ReportDirective(repCtx, d.ID, d.ClaimToken, engine.DirectiveStatusFailed, map[string]any{
				"bundles_processed": len(rawBundles),
				"reports":           reports,
			}, "signature verification, decryption, or policy authorization failed")
		case hadTransientOrUnarmed:
			_, repErr = cli.ReportDirective(repCtx, d.ID, d.ClaimToken, engine.DirectiveStatusRetry, map[string]any{
				"bundles_processed": len(rawBundles),
				"reports":           reports,
			}, "directive contains dry-run actions; deferred for armed execution")
		default:
			_, repErr = cli.ReportDirective(repCtx, d.ID, d.ClaimToken, engine.DirectiveStatusRetry, map[string]any{
				"bundles_processed": len(rawBundles),
				"reports":           reports,
			}, "one or more actions failed transiently; deferred for retry")
		}
		repCancel()
		if repErr != nil {
			log.Printf("companion: report directive %s failed: %v", d.ID, repErr)
		}
	}
}

func syncReminderCmd(args []string) {
	fs := flag.NewFlagSet("sync-reminder", flag.ExitOnError)
	cf := registerCommonFlags(fs)
	_ = fs.Parse(args)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	view, err := cf.client().GetPulse(ctx)
	if err != nil {
		log.Fatalf("sync-reminder: failed to fetch pulse: %v", err)
	}
	res, err := cf.syncer(cf.tandemClient()).Sync(ctx, view)
	if err != nil {
		log.Fatalf("sync-reminder: %v", err)
	}
	out, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(out))
}

func statusCmd(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	cf := registerCommonFlags(fs)
	_ = fs.Parse(args)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	out := map[string]any{
		"control_plane_url": cf.baseURL,
	}
	if view, err := cf.client().GetPulse(ctx); err != nil {
		out["pulse_error"] = err.Error()
	} else {
		out["pulse"] = view
	}
	if tc := cf.tandemClient(); tc != nil {
		if st, err := tc.Status(ctx); err != nil {
			out["tandem_error"] = err.Error()
		} else {
			out["tandem"] = st
		}
		out["local_sync_state"] = cf.syncer(tc).LoadState()
	} else {
		out["tandem_error"] = "tandem CLI not found"
	}
	raw, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(raw))
}

type deliveryDedupCache struct {
	mu      sync.Mutex
	entries map[string]time.Time
}

func (c *deliveryDedupCache) seenOrRecord(id string) bool {
	now := time.Now().UTC()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]time.Time)
	}
	for k, exp := range c.entries {
		if now.After(exp) {
			delete(c.entries, k)
		}
	}
	if exp, ok := c.entries[id]; ok && now.Before(exp) {
		return true
	}
	if len(c.entries) >= maxWebhookDedupKeys {
		// Evict oldest entry to guarantee strict memory bound
		var oldK string
		var oldT time.Time
		for k, t := range c.entries {
			if oldK == "" || t.Before(oldT) {
				oldK, oldT = k, t
			}
		}
		if oldK != "" {
			delete(c.entries, oldK)
		}
	}
	c.entries[id] = now.Add(webhookDedupTTL)
	return false
}

func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func webhookServeCmd(args []string) {
	fs := flag.NewFlagSet("webhook-serve", flag.ExitOnError)
	cf := registerCommonFlags(fs)
	listenAddr := fs.String("listen", "127.0.0.1:9191", "Loopback address to listen for signed webhooks")
	allowNonLoopback := fs.Bool("allow-non-loopback", false, "Explicitly permit binding webhook-serve to non-loopback address")
	secret := fs.String("webhook-secret", os.Getenv("AFTERGLOW_WEBHOOK_SECRET"), "Webhook HMAC-SHA256 secret (agwh_...)")
	armed := fs.Bool("armed", false, "Allow real post-mortem execution on verified webhook wake-up")
	home, _ := os.UserHomeDir()
	outputRoot := fs.String("output-root", getenvDefault("AFTERGLOW_OUTPUT_ROOT", filepath.Join(home, ".afterglow", "postmortem-output")), "Output directory")
	allowedRoots := fs.String("allowed-roots", os.Getenv("AFTERGLOW_ALLOWED_ROOTS"), "Comma-separated whitelist")
	_ = fs.Parse(args)

	if strings.TrimSpace(*secret) == "" {
		log.Fatalf("webhook-serve: --webhook-secret or AFTERGLOW_WEBHOOK_SECRET is required")
	}
	if !isLoopbackListen(*listenAddr) && !*allowNonLoopback {
		log.Fatalf("webhook-serve: refusing non-loopback listen address %q without --allow-non-loopback", *listenAddr)
	}

	ownerPub, claimKey := loadLocalCryptoKeys(cf.claimKeyFile)
	perms := cf.permissions()
	var cliCfg *executor.AgentCLIConfig
	if perms.ExternalAgentCLI && strings.TrimSpace(cf.agentCLIConfigPath) != "" {
		if loaded, lErr := executor.LoadAgentCLIConfigStrict(cf.agentCLIConfigPath); lErr == nil {
			cliCfg = loaded
		} else {
			log.Printf("webhook-serve: Track 2 agent CLI config rejected (fail-closed): %v", lErr)
		}
	}
	execCfg := executor.LocalExecutorConfig{
		OutputRoot:     *outputRoot,
		AllowedRoots:   splitCSV(*allowedRoots),
		SystemTCCRoots: splitCSV(cf.systemTCCRoots),
		Permissions:    &perms,
		AgentCLIConfig: cliCfg,
		Armed:          *armed,
		DryRun:         cf.dryRun,
	}

	dedup := &deliveryDedupCache{}
	var cycleMu sync.Mutex
	var cycleWG sync.WaitGroup
	var pendingWake atomic.Bool

	rootCtx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhook", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1*1024*1024))
		if err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		deliveryID := strings.TrimSpace(r.Header.Get("X-Afterglow-Delivery-ID"))
		tsStr := r.Header.Get("X-Afterglow-Timestamp")
		sig := r.Header.Get("X-Afterglow-Signature-256")
		ts, err := strconv.ParseInt(tsStr, 10, 64)
		if err != nil || deliveryID == "" {
			http.Error(w, "missing delivery id or timestamp", http.StatusUnauthorized)
			return
		}
		skew := time.Since(time.Unix(ts, 0))
		if skew > 5*time.Minute || skew < -5*time.Minute {
			http.Error(w, "timestamp outside replay window", http.StatusUnauthorized)
			return
		}
		if !engine.VerifyWebhookSignature(*secret, ts, body, sig) {
			http.Error(w, "invalid signature", http.StatusUnauthorized)
			return
		}
		if dedup.seenOrRecord(deliveryID) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"accepted":true,"duplicate":true}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":true}`))

		cycleWG.Add(1)
		go func() {
			defer cycleWG.Done()
			// Serialize concurrent wake-ups without dropping an arrival while a cycle is already running.
			if !cycleMu.TryLock() {
				pendingWake.Store(true)
				return
			}
			defer cycleMu.Unlock()
			for {
				pendingWake.Store(false)
				runCompanionCycle(rootCtx, cf, execCfg, ownerPub, claimKey)
				if !pendingWake.Load() || rootCtx.Err() != nil {
					return
				}
			}
		}()
	})

	srv := &http.Server{
		Addr:              *listenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
	}
	go func() {
		log.Printf("afterglow-companion webhook listener on http://%s/webhook", *listenAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("webhook-serve: %v", err)
		}
	}()

	<-rootCtx.Done()
	log.Printf("webhook-serve: shutting down gracefully...")
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutCancel()
	_ = srv.Shutdown(shutCtx)
	cycleWG.Wait()
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func runSandboxDrillInternal(sandboxBase string) (map[string]any, bool, error) {
	home, hErr := os.UserHomeDir()
	if hErr != nil || strings.TrimSpace(home) == "" {
		return nil, false, fmt.Errorf("cannot resolve home dir: %w", hErr)
	}
	cleanBase, err := filepath.Abs(strings.TrimSpace(sandboxBase))
	if err != nil {
		return nil, false, fmt.Errorf("invalid sandbox path: %w", err)
	}
	cleanBase = filepath.Clean(cleanBase)
	if executor.IsForbiddenRoot(cleanBase) {
		return nil, false, fmt.Errorf("refusing unsafe sandbox path %q", cleanBase)
	}
	if err := os.MkdirAll(cleanBase, 0o700); err != nil {
		return nil, false, fmt.Errorf("mkdir failed: %w", err)
	}
	runDir, err := os.MkdirTemp(cleanBase, "run-*")
	if err != nil {
		return nil, false, fmt.Errorf("create temp run dir: %w", err)
	}

	cleanupRunDir := func() bool {
		return os.RemoveAll(runDir) == nil
	}

	allowedDir := filepath.Join(runDir, "target-files")
	outputDir := filepath.Join(runDir, "handover-out")
	_ = os.MkdirAll(allowedDir, 0o700)
	sampleFile := filepath.Join(allowedDir, "drill-secret-trace.txt")
	if err := os.WriteFile(sampleFile, []byte("harmless drill trace"), 0o600); err != nil {
		_ = cleanupRunDir()
		return nil, false, fmt.Errorf("write sample file: %w", err)
	}

	pub, priv, err := agcrypto.GenerateOwnerSignKeyPair()
	if err != nil {
		_ = cleanupRunDir()
		return nil, false, fmt.Errorf("keygen: %w", err)
	}
	claimKey, err := agcrypto.RandomBytes(agcrypto.KeySize256)
	if err != nil {
		_ = cleanupRunDir()
		return nil, false, fmt.Errorf("claim key: %w", err)
	}
	payload := executor.LegacyPayload{
		Schema:         executor.LegacyPayloadSchemaV1,
		Category:       "cleanup_directive",
		Title:          "Sandbox Cleanup & Handover Drill",
		Disposition:    "HANDOVER",
		ExecutorTarget: "AGENT",
		Sensitivity:    executor.SensitivityHighSecretNoCloud,
		Actions: []executor.LegacyAction{
			{ID: "drill-1", Kind: "handover_package", Params: map[string]any{"output_subdir": "drill"}},
			{ID: "drill-2", Kind: "local_cleanup", Params: map[string]any{"target_path": sampleFile}},
		},
	}
	rawPT, _ := json.Marshal(payload)
	created, err := agcrypto.CreateSignedBundle(agcrypto.BundleCreateParams{
		BundleID: "sandbox-drill-bundle", ReleaseID: "sandbox-drill", ItemID: "drill-item", ItemVersion: 1,
		CreatedAt: time.Now().UTC(), RecipientID: "drill-agent", RecipientLabel: "Drill",
		OwnerSignPriv: priv, ClaimKey: claimKey, Plaintext: rawPT,
	})
	if err != nil {
		_ = cleanupRunDir()
		return nil, false, fmt.Errorf("sign bundle: %w", err)
	}
	rawBundle, _ := json.Marshal(created.SignedBundle)
	dec, err := executor.DecryptAndVerifyBundle(pub, claimKey, rawBundle)
	if err != nil {
		_ = cleanupRunDir()
		return nil, false, fmt.Errorf("verify/decrypt failed: %w", err)
	}
	perms := executor.LocalPermissions{WhitelistFS: true}
	localExec := executor.NewLocalExecutor(executor.LocalExecutorConfig{
		OutputRoot:     outputDir,
		AllowedRoots:   []string{allowedDir},
		AllowedActions: []string{"handover_package", "local_cleanup"},
		Permissions:    &perms,
		Armed:          true,
	})
	rep := localExec.ExecuteBundle(context.Background(), dec)
	_, sampleStatErr := os.Stat(sampleFile)
	cleaned := cleanupRunDir()
	ok := rep.AllSucceeded && os.IsNotExist(sampleStatErr) && cleaned
	summary := map[string]any{
		"ok":                  ok,
		"sandbox_cleaned_up":  cleaned,
		"sample_file_deleted": os.IsNotExist(sampleStatErr),
		"report":              rep,
	}
	return summary, ok, nil
}

func sandboxDrillCmd(args []string) {
	fs := flag.NewFlagSet("sandbox-drill", flag.ExitOnError)
	home, _ := os.UserHomeDir()
	sandboxBase := fs.String("dir", filepath.Join(home, ".afterglow", "drill-sandbox"), "Isolated sandbox directory for armed self-test")
	_ = fs.Parse(args)

	summary, ok, err := runSandboxDrillInternal(*sandboxBase)
	if err != nil {
		log.Fatalf("sandbox-drill: %v", err)
	}
	out, _ := json.MarshalIndent(summary, "", "  ")
	fmt.Println(string(out))
	if !ok {
		os.Exit(1)
	}
}

func printLaunchdCmd(args []string) {
	fs := flag.NewFlagSet("print-launchd", flag.ExitOnError)
	binPath := fs.String("bin", "/usr/local/bin/afterglow-companion", "Installed path to afterglow-companion binary")
	baseURL := fs.String("url", getenvDefault("AFTERGLOW_URL", "http://127.0.0.1:8080"), "Afterglow URL")
	intervalSec := fs.Int("interval-sec", 900, "launchd StartInterval in seconds (60..86400, default 900 = 15m)")
	_ = fs.Parse(args)

	if *intervalSec < 60 || *intervalSec > 86400 {
		log.Fatalf("print-launchd: --interval-sec must be between 60 and 86400 (got %d)", *intervalSec)
	}
	home, hErr := os.UserHomeDir()
	if hErr != nil || strings.TrimSpace(home) == "" {
		log.Fatalf("print-launchd: cannot resolve user home directory: %v", hErr)
	}
	absBin, err := filepath.Abs(strings.TrimSpace(*binPath))
	if err != nil {
		absBin = "/usr/local/bin/afterglow-companion"
	}
	envFile := filepath.Join(home, ".afterglow", "companion.env")
	claimKeyFile := filepath.Join(home, ".afterglow", "agent-claim-key.txt")
	logDir := filepath.Join(home, ".afterglow", "logs")
	// Keep XML comments strictly static and free of double-hyphens (XML 1.0 requirement), and enforce Umask 0077 (63).
	fmt.Printf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!--
  AfterGlow macOS Companion LaunchAgent (safety-locked by default; enable armed flag only after readiness check)
  1. Save connection settings in a chmod 600 file at ~/.afterglow/companion.env (including optional AFTERGLOW_PASSIVE_TOKEN)
  2. Save your AgentClaimKey ONLY in a chmod 600 file at ~/.afterglow/agent-claim-key.txt
  3. Save this plist to ~/Library/LaunchAgents/com.afterglow.companion.plist (chmod 600)
  4. Keep AFTERGLOW_PASSIVE_TOKEN separate (never passed to Track 2 subprocesses; bounded by strong re-verification deadline)
-->
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.afterglow.companion</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>run</string>
    <string>--once</string>
    <string>--url</string>
    <string>%s</string>
    <string>--claim-key-file</string>
    <string>%s</string>
  </array>
  <key>WorkingDirectory</key>
  <string>%s</string>
  <key>Umask</key>
  <integer>63</integer>
  <key>EnvironmentVariables</key>
  <dict>
    <key>AFTERGLOW_ENV_FILE</key>
    <string>%s</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>StartInterval</key>
  <integer>%d</integer>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`,
		xmlEscape(absBin),
		xmlEscape(*baseURL),
		xmlEscape(claimKeyFile),
		xmlEscape(filepath.Join(home, ".afterglow")),
		xmlEscape(envFile),
		*intervalSec,
		xmlEscape(filepath.Join(logDir, "afterglow-companion.out.log")),
		xmlEscape(filepath.Join(logDir, "afterglow-companion.err.log")),
	)
}

var allowedEnvFileKeys = map[string]bool{
	"AFTERGLOW_URL":                  true,
	"AFTERGLOW_CONSOLE_URL":          true,
	"AFTERGLOW_AGENT_TOKEN":          true,
	"AFTERGLOW_PASSIVE_TOKEN":        true,
	"AFTERGLOW_OWNER_SIGN_PUB":       true,
	"AFTERGLOW_WEBHOOK_SECRET":       true,
	"AFTERGLOW_ALLOWED_ROOTS":        true,
	"AFTERGLOW_SYSTEM_TCC_ROOTS":     true,
	"AFTERGLOW_AGENT_CLI_CONFIG":     true,
	"AFTERGLOW_AGENT_CLAIM_KEY_FILE": true,
	"AFTERGLOW_REMINDER_DAYS":        true,
	"AFTERGLOW_REMINDER_HOUR":        true,
	"AFTERGLOW_REMINDER_LIST_ID":     true,
	"AFTERGLOW_REMINDERS_BIN":        true,
	"TANDEM_BIN":                     true,
}

func loadLocalCompanionEnv() {
	envPath := strings.TrimSpace(os.Getenv("AFTERGLOW_ENV_FILE"))
	if envPath == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return
		}
		envPath = filepath.Join(home, ".afterglow", "companion.env")
	}
	raw, err := executor.ReadOwnerOnlySecretFile(envPath, 64*1024)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("companion: skipped env file %s (%v)", envPath, err)
		}
		return
	}
	for _, rawLine := range strings.Split(string(raw), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		if !allowedEnvFileKeys[key] || strings.TrimSpace(os.Getenv(key)) != "" {
			continue
		}
		val := strings.TrimSpace(line[idx+1:])
		if len(val) >= 2 && val[0] == '\'' && val[len(val)-1] == '\'' {
			val = strings.ReplaceAll(val[1:len(val)-1], `'\''`, `'`)
		} else if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
			val = val[1 : len(val)-1]
		}
		_ = os.Setenv(key, val)
	}
}

func loadLocalCryptoKeys(claimKeyFile string) (ed25519.PublicKey, []byte) {
	var pub ed25519.PublicKey
	if raw := strings.TrimSpace(os.Getenv("AFTERGLOW_OWNER_SIGN_PUB")); raw != "" {
		if b, err := agcrypto.DecodeBase64URL(raw); err == nil && len(b) == ed25519.PublicKeySize {
			pub = ed25519.PublicKey(b)
		}
	}
	rawCK := strings.TrimSpace(os.Getenv("AFTERGLOW_AGENT_CLAIM_KEY"))
	if rawCK == "" && strings.TrimSpace(claimKeyFile) != "" {
		if data, err := executor.ReadOwnerOnlySecretFile(strings.TrimSpace(claimKeyFile), 4096); err == nil {
			rawCK = strings.TrimSpace(string(data))
		} else {
			log.Printf("companion: refusing claim key file %q (must be regular 0600 owner-only file): %v", claimKeyFile, err)
		}
	}
	var ck []byte
	if rawCK != "" {
		if b, err := agcrypto.DecodePaperKey(agcrypto.ClaimKeyPrefix, rawCK); err == nil {
			ck = b
		} else if b2, err2 := agcrypto.DecodeBase64URL(rawCK); err2 == nil && len(b2) == agcrypto.KeySize256 {
			ck = b2
		}
	}
	return pub, ck
}

func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func getenvDefault(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}
