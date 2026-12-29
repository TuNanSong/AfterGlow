package executor

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/engine"
)

const (
	LegacyPayloadSchemaV1 = "afterglow.legacy_payload.v1"

	SensitivityStandard          = "STANDARD"
	SensitivityHighSecretNoCloud = "HIGH_SECRET_NO_CLOUD_LLM"

	maxWebSnapshotBytes     = 5 * 1024 * 1024   // 5 MiB per archived page
	maxExportFileBytes      = 100 * 1024 * 1024 // 100 MiB per single exported file
	maxBundleTotalBytes     = 256 * 1024 * 1024 // 256 MiB aggregate output budget per bundle
	maxBundleTotalFiles     = 500
	maxSanitizedSubdirChars = 64
)

var (
	ErrPathOutsideAllowedRoot = errors.New("executor: target path escapes allowed_roots whitelist")
	ErrForbiddenSystemPath    = errors.New("executor: target path or allowed_root is a forbidden system/home root")
	ErrUnsafeBackupURL        = errors.New("executor: web backup URL must be public http(s) and non-private IP")
	ErrActionNotAllowed       = errors.New("executor: action kind is not permitted by agent allowed_actions")
	ErrBudgetExceeded         = errors.New("executor: bundle aggregate byte or file count budget exceeded")
)

type LegacyAction struct {
	ID          string         `json:"id"`
	Kind        string         `json:"kind"`               // handover_package | media_export | web_backup_snapshot | local_cleanup | agent_cli_task
	Priority    int            `json:"priority,omitempty"` // Lower runs earlier for Track 2 agent_cli_task (default 100)
	Description string         `json:"description,omitempty"`
	Params      map[string]any `json:"params,omitempty"`
}

// LocalPermissions models user-selectable granular macOS companion permissions (least privilege).
// When LocalExecutorConfig.Permissions is non-nil, every action must satisfy BOTH server AllowedActions AND local Permissions.
type LocalPermissions struct {
	PassiveCheckin   bool `json:"passive_checkin"`
	RemindersSync    bool `json:"reminders_sync"`
	WhitelistFS      bool `json:"whitelist_fs"`
	SystemTCCCleanup bool `json:"system_tcc_cleanup"`
	ExternalAgentCLI bool `json:"external_agent_cli"`
}

// ProgressFunc receives monotonic progress updates during long-running Track 2 executions so the companion
// can renew its directive lease via RUNNING heartbeats (bounded by server 2h absolute ceiling).
type ProgressFunc func(progressSeq int, step string)

type LegacyPayload struct {
	Schema          string         `json:"schema"`
	Category        string         `json:"category"`
	Title           string         `json:"title"`
	Disposition     string         `json:"disposition"`     // HANDOVER | BACKUP_THEN_HANDOVER | DESTROY | ARCHIVE_LOCAL
	ExecutorTarget  string         `json:"executor_target"` // HUMAN | AGENT | BOTH
	Sensitivity     string         `json:"sensitivity"`     // STANDARD | HIGH_SECRET_NO_CLOUD_LLM
	SummaryForAgent string         `json:"summary_for_agent,omitempty"`
	Actions         []LegacyAction `json:"actions,omitempty"`
	SensitiveFields map[string]any `json:"sensitive_fields,omitempty"`
	RawFallbackText string         `json:"raw_fallback_text,omitempty"`
}

type DecryptedBundle struct {
	BundleID    string        `json:"bundle_id"`
	ItemID      string        `json:"item_id"`
	ItemVersion int64         `json:"item_version"`
	ReleaseID   string        `json:"release_id"`
	Payload     LegacyPayload `json:"payload"`
}

// DecryptAndVerifyBundle enforces Owner Ed25519 signature verification BEFORE decrypting ciphertext.
func DecryptAndVerifyBundle(ownerPub ed25519.PublicKey, claimKey []byte, rawBundleJSON []byte) (*DecryptedBundle, error) {
	bundle, err := agcrypto.ParseSignedBundleStrict(rawBundleJSON)
	if err != nil {
		return nil, fmt.Errorf("executor: strict bundle parse failed: %w", err)
	}
	if bundle.Manifest.IsDrill {
		return nil, errors.New("executor: refusing to execute drill bundle as production directive")
	}
	pt, err := agcrypto.DecryptSignedBundle(ownerPub, claimKey, bundle)
	if err != nil {
		return nil, fmt.Errorf("executor: verify/decrypt failed: %w", err)
	}
	defer clear(pt)

	var lp LegacyPayload
	if err := json.Unmarshal(pt, &lp); err != nil || lp.Schema == "" {
		// Fail-closed: treat unstructured legacy text as local-only high secret
		lp = LegacyPayload{
			Schema:          "afterglow.raw_text.v1",
			Category:        "instructions",
			Title:           bundle.Manifest.ItemID,
			Disposition:     "HANDOVER",
			ExecutorTarget:  "BOTH",
			Sensitivity:     SensitivityHighSecretNoCloud,
			RawFallbackText: string(pt),
		}
	}
	return &DecryptedBundle{
		BundleID:    bundle.Manifest.BundleID,
		ItemID:      bundle.Manifest.ItemID,
		ItemVersion: bundle.Manifest.ItemVersion,
		ReleaseID:   bundle.Manifest.ReleaseID,
		Payload:     lp,
	}, nil
}

// IsHighSecretForExternalLLM returns true if this payload MUST be strictly redacted under Default-Deny
// before ever touching MCP LLM tools or Track 2 external Agent CLIs.
func IsHighSecretForExternalLLM(in LegacyPayload) bool {
	cat := strings.ToLower(strings.TrimSpace(in.Category))
	if strings.ToUpper(strings.TrimSpace(in.Sensitivity)) != SensitivityStandard {
		return true
	}
	switch cat {
	case "asset_finance", "cleanup_directive", "membership_accounts", "accounts",
		"letter", "instructions", "attachment_bundle":
		return true
	}
	return false
}

// RedactForCloudLLM enforces a strict Default-Deny structural allowlist for any non-STANDARD item
// and for all inherently sensitive categories (financial, credentials, cleanup, personal letters/instructions/attachments).
// SensitiveFields and RawFallbackText are ALWAYS stripped unconditionally.
func RedactForCloudLLM(in LegacyPayload) LegacyPayload {
	mustRedact := IsHighSecretForExternalLLM(in)

	if !mustRedact {
		// Deep copy Actions and ALWAYS strip sensitive_fields / raw fallback text before returning to any cloud LLM.
		out := in
		out.RawFallbackText = ""
		if len(in.SensitiveFields) > 0 {
			out.SensitiveFields = map[string]any{"_redacted": "[REDACTED_LOCAL_ONLY]"}
		} else {
			out.SensitiveFields = nil
		}
		if len(in.Actions) > 0 {
			out.Actions = make([]LegacyAction, len(in.Actions))
			for i, a := range in.Actions {
				cp := a
				if len(a.Params) > 0 {
					cp.Params = make(map[string]any, len(a.Params))
					for k, v := range a.Params {
						cp.Params[k] = v
					}
				}
				out.Actions[i] = cp
			}
		}
		return out
	}

	// Strict structural digest allowlist only
	redactedActions := make([]LegacyAction, 0, len(in.Actions))
	for _, a := range in.Actions {
		keys := make([]string, 0, len(a.Params))
		for k := range a.Params {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var paramSummary map[string]any
		if len(keys) > 0 {
			paramSummary = map[string]any{"_param_keys": keys}
		}
		redactedActions = append(redactedActions, LegacyAction{
			ID:     a.ID,
			Kind:   a.Kind,
			Params: paramSummary,
		})
	}
	return LegacyPayload{
		Schema:          in.Schema,
		Category:        in.Category,
		Title:           "[REDACTED_LOCAL_ONLY]",
		Disposition:     in.Disposition,
		ExecutorTarget:  in.ExecutorTarget,
		Sensitivity:     SensitivityHighSecretNoCloud,
		SummaryForAgent: "[REDACTED_LOCAL_ONLY: execute locally via armed companion; free text withheld from external LLMs]",
		Actions:         redactedActions,
		SensitiveFields: map[string]any{
			"_redacted": "[REDACTED_LOCAL_ONLY]",
		},
	}
}

type LocalExecutorConfig struct {
	OutputRoot       string            // Base directory where handover/media/web backups are written (0700)
	AllowedRoots     []string          // Explicit whitelist of directories allowed for local_cleanup or media_export reads
	SystemTCCRoots   []string          // Separate whitelist for system_tcc_cleanup (Track 1 native only, never exposed to Track 2)
	AllowedActions   []string          // Agent's allowed_actions from control plane (fail-closed if empty -> handover_package only)
	Permissions      *LocalPermissions // Optional granular user-selected local permissions; Track 2 always requires ExternalAgentCLI=true
	AgentCLIConfig   *AgentCLIConfig   // Preset 0600 local CLI templates for Track 2 (no shell interpolation)
	ProgressCallback ProgressFunc      // Optional monotonic progress heartbeat callback for lease renewal
	Armed            bool              // Must be explicitly true to execute ANY mutating/networked/CLI action; otherwise DRY_RUN!
	DryRun           bool              // If true, simulates all actions without modifying filesystem or making web requests
	WebClient        *http.Client
}

type ActionExecutionResult struct {
	ActionID string `json:"action_id"`
	Kind     string `json:"kind"`
	Status   string `json:"status"` // SUCCEEDED | DRY_RUN | SKIPPED | FAILED
	Detail   string `json:"detail"`
}

type BundleExecutionReport struct {
	BundleID          string                  `json:"bundle_id"`
	ItemID            string                  `json:"item_id"`
	Category          string                  `json:"category"`
	Actions           []ActionExecutionResult `json:"actions"`
	HadFailure        bool                    `json:"had_failure"`
	HadPolicyFailure  bool                    `json:"had_policy_failure,omitempty"`
	HadDryRun         bool                    `json:"had_dry_run"`
	HadSkipped        bool                    `json:"had_skipped"`
	TerminalHumanSkip bool                    `json:"terminal_human_skip,omitempty"`
	AllSucceeded      bool                    `json:"all_succeeded"`
}

type LocalExecutor struct {
	Cfg LocalExecutorConfig
}

func NewLocalExecutor(cfg LocalExecutorConfig) *LocalExecutor {
	if cfg.WebClient == nil {
		cfg.WebClient = newSafeWebBackupClient()
	}
	return &LocalExecutor{Cfg: cfg}
}

func newSafeWebBackupClient() *http.Client {
	dialer := &net.Dialer{Timeout: 8 * time.Second}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ipAddr := range ips {
				if engine.IsNonPublicIP(ipAddr.IP) {
					return nil, fmt.Errorf("%w: resolved non-public IP %s", ErrUnsafeBackupURL, ipAddr.IP.String())
				}
			}
			for _, ipAddr := range ips {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
				if err == nil {
					return conn, nil
				}
			}
			return nil, fmt.Errorf("failed to dial %s", host)
		},
	}
	return &http.Client{
		Timeout:   15 * time.Second,
		Transport: tr,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type executionBudget struct {
	bytesWritten int64
	filesWritten int
}

func (b *executionBudget) reserve(nBytes int64, nFiles int) error {
	if b.bytesWritten+nBytes > maxBundleTotalBytes || b.filesWritten+nFiles > maxBundleTotalFiles {
		return ErrBudgetExceeded
	}
	b.bytesWritten += nBytes
	b.filesWritten += nFiles
	return nil
}

func (x *LocalExecutor) isActionAllowed(kind string) bool {
	norm := strings.ToLower(strings.TrimSpace(kind))
	if norm == "web_backup_snapshot" {
		norm = "web_backup"
	}
	// Check local granular permissions first (fail-closed for Track 2 external CLI).
	if norm == "agent_cli_task" {
		if x.Cfg.Permissions == nil || !x.Cfg.Permissions.ExternalAgentCLI {
			return false
		}
	} else if x.Cfg.Permissions != nil {
		switch norm {
		case "media_export":
			if !x.Cfg.Permissions.WhitelistFS {
				return false
			}
		case "local_cleanup":
			if !x.Cfg.Permissions.WhitelistFS && !x.Cfg.Permissions.SystemTCCCleanup {
				return false
			}
		}
	}

	allowed := x.Cfg.AllowedActions
	if len(allowed) == 0 {
		// Fail-closed least privilege if caller did not populate AllowedActions
		return norm == "handover_package"
	}
	for _, a := range allowed {
		an := strings.ToLower(strings.TrimSpace(a))
		if an == "web_backup_snapshot" {
			an = "web_backup"
		}
		if an == norm {
			return true
		}
	}
	return false
}

// ExecuteBundle runs all structured actions inside a verified, decrypted LegacyPayload with strict safety rails:
// Track 1 (deterministic 0-token Go actions) ALWAYS executes to completion before Track 2 (external Agent CLI tasks),
// and Track 2 tasks are sliced and sorted by explicit Priority to conserve token quota.
func (x *LocalExecutor) ExecuteBundle(ctx context.Context, db *DecryptedBundle) BundleExecutionReport {
	rep := BundleExecutionReport{
		BundleID: db.BundleID,
		ItemID:   db.ItemID,
		Category: db.Payload.Category,
		Actions:  make([]ActionExecutionResult, 0, len(db.Payload.Actions)+1),
	}

	target := strings.ToUpper(strings.TrimSpace(db.Payload.ExecutorTarget))
	switch target {
	case "AGENT", "BOTH":
		// Authorized for local agent execution
	case "HUMAN":
		rep.HadSkipped = true
		rep.TerminalHumanSkip = true
		rep.Actions = append(rep.Actions, ActionExecutionResult{
			ActionID: "target-human",
			Kind:     "none",
			Status:   "SKIPPED",
			Detail:   "executor_target is HUMAN; acknowledged without agent action",
		})
		return rep
	default:
		rep.HadFailure = true
		rep.HadPolicyFailure = true
		rep.Actions = append(rep.Actions, ActionExecutionResult{
			ActionID: "target-invalid",
			Kind:     "none",
			Status:   "FAILED",
			Detail:   "executor_target must explicitly be AGENT or BOTH (fail-closed)",
		})
		return rep
	}

	actions := db.Payload.Actions
	if len(actions) == 0 && (db.Payload.Disposition == "HANDOVER" || db.Payload.Disposition == "ARCHIVE_LOCAL") {
		actions = []LegacyAction{{
			ID:          "auto-handover",
			Kind:        "handover_package",
			Description: "Persist decrypted legacy record into protected local handover directory",
			Params:      map[string]any{"output_subdir": sanitizeSubdir(db.Payload.Category)},
		}}
	}
	if len(actions) == 0 {
		rep.HadSkipped = true
		rep.Actions = append(rep.Actions, ActionExecutionResult{
			ActionID: "none",
			Kind:     "none",
			Status:   "SKIPPED",
			Detail:   "no executable actions defined for disposition " + db.Payload.Disposition,
		})
		return rep
	}

	// Partition into Track 1 (deterministic 0-token native Go) and Track 2 (external Agent CLI tasks).
	// Track 1 ALWAYS runs first; Track 2 runs after Track 1 sorted by Priority ascending (default 100).
	var track1 []LegacyAction
	var track2 []LegacyAction
	for _, act := range actions {
		if strings.ToLower(strings.TrimSpace(act.Kind)) == "agent_cli_task" {
			track2 = append(track2, act)
		} else {
			track1 = append(track1, act)
		}
	}
	sort.SliceStable(track2, func(i, j int) bool {
		pi := track2[i].Priority
		if pi == 0 {
			pi = 100
		}
		pj := track2[j].Priority
		if pj == 0 {
			pj = 100
		}
		return pi < pj
	})

	ordered := make([]LegacyAction, 0, len(track1)+len(track2))
	ordered = append(ordered, track1...)
	ordered = append(ordered, track2...)

	budget := &executionBudget{}
	for _, act := range ordered {
		res := x.executeSingleAction(ctx, db, act, budget)
		switch res.Status {
		case "FAILED":
			rep.HadFailure = true
			if strings.Contains(res.Detail, ErrActionNotAllowed.Error()) ||
				strings.Contains(res.Detail, ErrHighSecretBlocked.Error()) ||
				strings.Contains(res.Detail, ErrForbiddenSystemPath.Error()) ||
				strings.Contains(res.Detail, ErrPathOutsideAllowedRoot.Error()) ||
				strings.Contains(res.Detail, ErrAgentCLITemplateBad.Error()) {
				rep.HadPolicyFailure = true
			}
		case "DRY_RUN":
			rep.HadDryRun = true
		case "SKIPPED":
			rep.HadSkipped = true
		}
		rep.Actions = append(rep.Actions, res)
	}
	rep.AllSucceeded = !rep.HadFailure && !rep.HadDryRun && !rep.HadSkipped && len(rep.Actions) > 0
	return rep
}

func (x *LocalExecutor) executeSingleAction(ctx context.Context, db *DecryptedBundle, act LegacyAction, budget *executionBudget) ActionExecutionResult {
	kind := strings.ToLower(strings.TrimSpace(act.Kind))
	switch kind {
	case "handover_package", "media_export", "web_backup_snapshot", "web_backup", "local_cleanup", "agent_cli_task":
	default:
		return ActionExecutionResult{
			ActionID: act.ID,
			Kind:     act.Kind,
			Status:   "SKIPPED",
			Detail:   "unsupported action kind",
		}
	}
	if !x.isActionAllowed(kind) {
		return ActionExecutionResult{
			ActionID: act.ID,
			Kind:     act.Kind,
			Status:   "FAILED",
			Detail:   ErrActionNotAllowed.Error(),
		}
	}
	switch kind {
	case "handover_package":
		return x.execHandoverPackage(db, act, budget)
	case "media_export":
		return x.execMediaExport(act, budget)
	case "web_backup_snapshot", "web_backup":
		return x.execWebBackup(ctx, act, budget)
	case "local_cleanup":
		return x.execLocalCleanup(act)
	case "agent_cli_task":
		return x.execAgentCLITask(ctx, db, act)
	default:
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "SKIPPED", Detail: "unsupported action kind"}
	}
}

func (x *LocalExecutor) execHandoverPackage(db *DecryptedBundle, act LegacyAction, budget *executionBudget) ActionExecutionResult {
	if x.Cfg.OutputRoot == "" {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: "output_root not configured"}
	}
	subdir, _ := act.Params["output_subdir"].(string)
	subdir = sanitizeSubdir(subdir)
	relFile := filepath.Join("handover", subdir, sanitizeSubdir(db.ItemID)+"-v"+fmt.Sprintf("%d", db.ItemVersion)+".json")
	if x.Cfg.DryRun || !x.Cfg.Armed {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "DRY_RUN", Detail: "safety lock active: would write handover dossier " + relFile}
	}
	raw, err := json.MarshalIndent(db.Payload, "", "  ")
	if err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: err.Error()}
	}
	if err := budget.reserve(int64(len(raw)), 1); err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: err.Error()}
	}
	if err := writeNoFollowInOutputRoot(x.Cfg.OutputRoot, relFile, raw); err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: "write handover failed"}
	}
	return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "SUCCEEDED", Detail: "wrote protected local handover dossier (0600)"}
}

func (x *LocalExecutor) execMediaExport(act LegacyAction, budget *executionBudget) ActionExecutionResult {
	srcRaw, _ := act.Params["source_path"].(string)
	rootDir, relTarget, err := x.resolveWhitelistedRootAndRel(srcRaw)
	if err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: err.Error()}
	}
	if x.Cfg.OutputRoot == "" {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: "output_root not configured"}
	}
	if x.Cfg.DryRun || !x.Cfg.Armed {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "DRY_RUN", Detail: "safety lock active: would export whitelisted media"}
	}
	copied, err := copyPathWithOSRoot(rootDir, relTarget, x.Cfg.OutputRoot, filepath.Join("media-export", sanitizeSubdir(act.ID)), budget)
	if err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: err.Error()}
	}
	return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "SUCCEEDED", Detail: fmt.Sprintf("exported %d file(s)", copied)}
}

func (x *LocalExecutor) execWebBackup(ctx context.Context, act LegacyAction, budget *executionBudget) ActionExecutionResult {
	rawURL, _ := act.Params["url"].(string)
	rawURL = strings.TrimSpace(rawURL)
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: ErrUnsafeBackupURL.Error()}
	}
	if x.Cfg.OutputRoot == "" {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: "output_root not configured"}
	}
	if x.Cfg.DryRun || !x.Cfg.Armed {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "DRY_RUN", Detail: "safety lock active: would snapshot remote web page"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: err.Error()}
	}
	req.Header.Set("User-Agent", "Afterglow-LegacyBackup/0.2")
	resp, err := x.Cfg.WebClient.Do(req)
	if err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxWebSnapshotBytes+1))
	if err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: err.Error()}
	}
	if int64(len(data)) > maxWebSnapshotBytes {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: fmt.Sprintf("web snapshot exceeds %d byte limit", maxWebSnapshotBytes)}
	}
	if err := budget.reserve(int64(len(data)), 1); err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: err.Error()}
	}
	relFile := filepath.Join("web-backups", sanitizeSubdir(act.ID)+"-snapshot.bin")
	if err := writeNoFollowInOutputRoot(x.Cfg.OutputRoot, relFile, data); err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: "write web snapshot failed"}
	}
	return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "SUCCEEDED", Detail: fmt.Sprintf("archived %d bytes", len(data))}
}

func (x *LocalExecutor) execLocalCleanup(act LegacyAction) ActionExecutionResult {
	targetRaw, _ := act.Params["target_path"].(string)
	scope, _ := act.Params["scope"].(string)
	useTCCScope := strings.EqualFold(strings.TrimSpace(scope), "system_tcc")
	var roots []string
	if useTCCScope {
		if x.Cfg.Permissions != nil && !x.Cfg.Permissions.SystemTCCCleanup {
			return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: ErrActionNotAllowed.Error()}
		}
		roots = x.Cfg.SystemTCCRoots
	} else {
		if x.Cfg.Permissions != nil && !x.Cfg.Permissions.WhitelistFS {
			return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: ErrActionNotAllowed.Error()}
		}
		roots = x.Cfg.AllowedRoots
	}
	rootDir, relTarget, err := resolveWhitelistedParentAndBaseIn(targetRaw, roots)
	if err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: err.Error()}
	}
	if x.Cfg.DryRun || !x.Cfg.Armed {
		return ActionExecutionResult{
			ActionID: act.ID,
			Kind:     act.Kind,
			Status:   "DRY_RUN",
			Detail:   fmt.Sprintf("safety lock active (armed=%v, dry_run=%v): would remove whitelisted target", x.Cfg.Armed, x.Cfg.DryRun),
		}
	}
	// Use Go 1.26 os.OpenRoot for TOCTOU-free, symlink-proof containment inside the whitelisted directory fd!
	// Because only the parent directory was symlink-resolved, a final-component symlink is rejected rather than
	// following it to delete another target inside the root.
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: "cannot open allowed root"}
	}
	defer root.Close()
	fi, statErr := root.Lstat(relTarget)
	if os.IsNotExist(statErr) {
		// Action-level idempotency: already deleted targets count as succeeded across retries/reboots.
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "SUCCEEDED", Detail: "target already absent (idempotent)"}
	}
	if statErr != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: "cannot inspect cleanup target"}
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: ErrPathOutsideAllowedRoot.Error()}
	}
	if err := root.RemoveAll(relTarget); err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: "remove failed"}
	}
	return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "SUCCEEDED", Detail: "removed whitelisted target path"}
}

// IsForbiddenRoot returns true for OS system roots or the user's bare home directory.
func IsForbiddenRoot(cleanPath string) bool {
	return isForbiddenRoot(cleanPath)
}

func isForbiddenRoot(cleanPath string) bool {
	home, _ := os.UserHomeDir()
	forbiddenExact := []string{
		"/", "/System", "/usr", "/bin", "/sbin", "/etc", "/var", "/Library",
		"/Applications", "/Users", "/private", "/private/var", "/private/etc",
		"/tmp", "/private/tmp", "/opt", "/srv", "/mnt", "/Volumes", "/home", "/root",
	}
	if home != "" {
		forbiddenExact = append(forbiddenExact, filepath.Clean(home))
	}
	for _, f := range forbiddenExact {
		if cleanPath == f {
			return true
		}
	}
	// Forbid any path nested directly under OS system roots (including macOS /private/etc & /private/var system dirs,
	// while preserving legitimate user subdirectories and /var/folders temp dirs).
	forbiddenPrefixes := []string{
		"/System/", "/usr/", "/bin/", "/sbin/", "/etc/", "/Library/", "/Applications/",
		"/private/etc/", "/private/var/db/", "/private/var/root/", "/private/var/run/",
		"/private/var/log/", "/private/var/spool/", "/private/var/lib/", "/private/var/vm/",
		"/var/db/", "/var/root/", "/var/run/", "/var/log/", "/var/spool/", "/var/lib/", "/var/vm/",
		"/proc/", "/sys/", "/dev/", "/boot/", "/run/",
	}
	for _, p := range forbiddenPrefixes {
		if strings.HasPrefix(cleanPath, p) {
			return true
		}
	}
	return false
}

func resolveWhitelistedParentAndBaseIn(raw string, allowedRoots []string) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", ErrPathOutsideAllowedRoot
	}
	if strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			raw = filepath.Join(home, raw[2:])
		}
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", "", err
	}
	clean := filepath.Clean(abs)
	if isForbiddenRoot(clean) {
		return "", "", ErrForbiddenSystemPath
	}
	parentResolved, err := filepath.EvalSymlinks(filepath.Dir(clean))
	if err != nil {
		return "", "", ErrPathOutsideAllowedRoot
	}
	base := filepath.Base(clean)
	if base == "" || base == "." || base == ".." {
		return "", "", ErrPathOutsideAllowedRoot
	}
	candidate := filepath.Join(parentResolved, base)
	if isForbiddenRoot(candidate) {
		return "", "", ErrForbiddenSystemPath
	}
	if fi, lErr := os.Lstat(candidate); lErr == nil && fi.Mode()&os.ModeSymlink != 0 {
		return "", "", ErrPathOutsideAllowedRoot
	}
	if len(allowedRoots) == 0 {
		return "", "", ErrPathOutsideAllowedRoot
	}
	for _, root := range allowedRoots {
		trimmedRoot := strings.TrimSpace(root)
		if strings.HasPrefix(trimmedRoot, "~/") {
			if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
				trimmedRoot = filepath.Join(home, trimmedRoot[2:])
			}
		}
		rootAbs, err := filepath.Abs(trimmedRoot)
		if err != nil {
			continue
		}
		rootClean := filepath.Clean(rootAbs)
		if isForbiddenRoot(rootClean) {
			continue
		}
		rootResolved, err := filepath.EvalSymlinks(rootClean)
		if err != nil || isForbiddenRoot(rootResolved) {
			continue
		}
		rel, err := filepath.Rel(rootResolved, candidate)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return rootResolved, rel, nil
		}
	}
	return "", "", ErrPathOutsideAllowedRoot
}

func (x *LocalExecutor) resolveWhitelistedRootAndRel(raw string) (string, string, error) {
	return resolveWhitelistedRootAndRelIn(raw, x.Cfg.AllowedRoots)
}

// resolveWhitelistedRootAndRelIn validates both the AllowedRoot and target path against forbidden system roots
// and returns (resolvedRootDir, relativePathInsideRoot) suitable for os.OpenRoot.
func resolveWhitelistedRootAndRelIn(raw string, allowedRoots []string) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", ErrPathOutsideAllowedRoot
	}
	if strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			raw = filepath.Join(home, raw[2:])
		}
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", "", err
	}
	clean := filepath.Clean(abs)
	if isForbiddenRoot(clean) {
		return "", "", ErrForbiddenSystemPath
	}

	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		if os.IsNotExist(err) {
			parentResolved, pErr := filepath.EvalSymlinks(filepath.Dir(clean))
			if pErr != nil {
				return "", "", ErrPathOutsideAllowedRoot
			}
			resolved = filepath.Join(parentResolved, filepath.Base(clean))
		} else {
			return "", "", err
		}
	}
	if isForbiddenRoot(resolved) {
		return "", "", ErrForbiddenSystemPath
	}

	if len(allowedRoots) == 0 {
		return "", "", ErrPathOutsideAllowedRoot
	}
	for _, root := range allowedRoots {
		trimmedRoot := strings.TrimSpace(root)
		if strings.HasPrefix(trimmedRoot, "~/") {
			if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
				trimmedRoot = filepath.Join(home, trimmedRoot[2:])
			}
		}
		rootAbs, err := filepath.Abs(trimmedRoot)
		if err != nil {
			continue
		}
		rootClean := filepath.Clean(rootAbs)
		if isForbiddenRoot(rootClean) {
			continue // Never trust overly broad system/home allowed_roots
		}
		rootResolved, err := filepath.EvalSymlinks(rootClean)
		if err != nil {
			continue
		}
		if isForbiddenRoot(rootResolved) {
			continue
		}
		rel, err := filepath.Rel(rootResolved, resolved)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return rootResolved, rel, nil
		}
	}
	return "", "", ErrPathOutsideAllowedRoot
}

func sanitizeSubdir(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "default"
	}
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= maxSanitizedSubdirChars {
			break
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "default"
	}
	return out
}

// writeNoFollowInOutputRoot writes bytes inside outputRoot using Go 1.26 os.OpenRoot + O_NOFOLLOW to prevent symlink redirection.
func writeNoFollowInOutputRoot(outputRoot, relPath string, data []byte) error {
	if err := os.MkdirAll(outputRoot, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(outputRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := filepath.Dir(relPath)
	if dir != "." && dir != "" {
		if err := root.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	f, err := root.OpenFile(relPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, wErr := f.Write(data)
	cErr := f.Close()
	if wErr != nil {
		return wErr
	}
	return cErr
}

func copyPathWithOSRoot(srcRootDir, relSrc, dstOutputRoot, relDstDir string, budget *executionBudget) (int, error) {
	srcRoot, err := os.OpenRoot(srcRootDir)
	if err != nil {
		return 0, err
	}
	defer srcRoot.Close()

	info, err := srcRoot.Lstat(relSrc)
	if err != nil {
		return 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return 0, errors.New("refusing to follow symlink during media export")
	}
	if err := os.MkdirAll(dstOutputRoot, 0o700); err != nil {
		return 0, err
	}
	dstRoot, err := os.OpenRoot(dstOutputRoot)
	if err != nil {
		return 0, err
	}
	defer dstRoot.Close()
	if err := dstRoot.MkdirAll(relDstDir, 0o700); err != nil {
		return 0, err
	}

	copyOne := func(srcRel, dstRel string, fi os.FileInfo) error {
		if fi.Size() > maxExportFileBytes {
			return fmt.Errorf("file exceeds %d byte single-file export limit", maxExportFileBytes)
		}
		if err := budget.reserve(fi.Size(), 1); err != nil {
			return err
		}
		in, err := srcRoot.OpenFile(srcRel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return err
		}
		defer in.Close()
		inStat, err := in.Stat()
		if err != nil || !os.SameFile(fi, inStat) || !inStat.Mode().IsRegular() {
			return errors.New("file changed or became non-regular during copy")
		}
		if parent := filepath.Dir(dstRel); parent != "." && parent != "" {
			if err := dstRoot.MkdirAll(parent, 0o700); err != nil {
				return err
			}
		}
		out, err := dstRoot.OpenFile(dstRel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return err
		}
		_, cErr := io.Copy(out, io.LimitReader(in, maxExportFileBytes))
		clErr := out.Close()
		if cErr != nil {
			return cErr
		}
		return clErr
	}

	if !info.IsDir() {
		if err := copyOne(relSrc, filepath.Join(relDstDir, filepath.Base(relSrc)), info); err != nil {
			return 0, err
		}
		return 1, nil
	}

	count := 0
	var walkDir func(curRel string) error
	walkDir = func(curRel string) error {
		df, err := srcRoot.Open(curRel)
		if err != nil {
			return err
		}
		entries, err := df.ReadDir(-1)
		_ = df.Close()
		if err != nil {
			return err
		}
		for _, ent := range entries {
			if ent.Type()&os.ModeSymlink != 0 {
				continue
			}
			childSrc := filepath.Join(curRel, ent.Name())
			subRel, err := filepath.Rel(relSrc, childSrc)
			if err != nil {
				return err
			}
			childDst := filepath.Join(relDstDir, subRel)
			if ent.IsDir() {
				if err := dstRoot.MkdirAll(childDst, 0o700); err != nil {
					return err
				}
				if err := walkDir(childSrc); err != nil {
					return err
				}
				continue
			}
			fi, err := srcRoot.Lstat(childSrc)
			if err != nil || !fi.Mode().IsRegular() {
				continue
			}
			if err := copyOne(childSrc, childDst, fi); err != nil {
				return err
			}
			count++
		}
		return nil
	}
	if err := walkDir(relSrc); err != nil {
		return count, err
	}
	return count, nil
}
