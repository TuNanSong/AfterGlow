package executor

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/store"
)

const maxReportedRoots = 12

type RootProbeResult struct {
	RootTag  string `json:"root_tag"`
	Readable bool   `json:"readable"`
	Error    string `json:"error,omitempty"`
}

type ReadinessConfig struct {
	Armed               bool
	OwnerPub            ed25519.PublicKey
	ExpectedOwnerPubB64 string
	ClaimKey            []byte
	Permissions         LocalPermissions
	AllowedRoots        []string
	SystemTCCRoots      []string
	AgentCLIConfigPath  string
	TandemAvailable     bool
	TokenExpiresUTC     string
	Now                 time.Time
}

type ReadinessReport struct {
	CheckedUTC          string            `json:"checked_utc"`
	Armed               bool              `json:"armed"`
	OwnerPubConfigured  bool              `json:"owner_pub_configured"`
	OwnerPubMatches     bool              `json:"owner_pub_matches"`
	ClaimKeyConfigured  bool              `json:"claim_key_configured"`
	Permissions         LocalPermissions  `json:"permissions"`
	AllowedRootsTotal   int               `json:"allowed_roots_total"`
	AllowedRootsOK      int               `json:"allowed_roots_ok"`
	AllowedRootsChecked []RootProbeResult `json:"allowed_roots_checked,omitempty"`
	AgentCLIReady       bool              `json:"agent_cli_ready"`
	AgentCLIPresets     int               `json:"agent_cli_presets"`
	TandemAvailable     bool              `json:"tandem_available"`
	FileVaultEnabled    *bool             `json:"filevault_enabled,omitempty"`
	TokenDaysRemaining  *int              `json:"token_days_remaining,omitempty"`
	Warnings            []string          `json:"warnings,omitempty"`
}

func appendUniqueWarning(list []string, warn string) []string {
	for _, w := range list {
		if w == warn {
			return list
		}
	}
	return append(list, warn)
}

func anonymizedRootTag(idx int, cleanPath string) string {
	sum := sha256.Sum256([]byte(cleanPath))
	return fmt.Sprintf("root-%d-%s", idx+1, hex.EncodeToString(sum[:])[:6])
}

// probeDirAccessible checks directory readability without loading the entire directory listing into memory.
func probeDirAccessible(dirPath string) error {
	f, err := os.Open(dirPath)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("not a directory")
	}
	_, err = f.Readdirnames(1)
	if err != nil && err.Error() != "EOF" {
		// Readdirnames(1) returns io.EOF on empty directories, which is completely healthy.
		if !strings.Contains(strings.ToLower(err.Error()), "eof") {
			return err
		}
	}
	return nil
}

// RunReadinessProbe performs a bounded, non-destructive pre-mortem readiness inspection
// without EVER executing external Agent CLIs, leaking directory names, or exceeding heartbeat metadata caps.
func RunReadinessProbe(ctx context.Context, cfg ReadinessConfig) ReadinessReport {
	now := cfg.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	rep := ReadinessReport{
		CheckedUTC:         now.Format(store.TimeFormatUTC),
		Armed:              cfg.Armed,
		OwnerPubConfigured: len(cfg.OwnerPub) == ed25519.PublicKeySize,
		ClaimKeyConfigured: len(cfg.ClaimKey) == agcrypto.KeySize256,
		Permissions:        cfg.Permissions,
		TandemAvailable:    cfg.TandemAvailable,
	}

	if rep.OwnerPubConfigured && strings.TrimSpace(cfg.ExpectedOwnerPubB64) != "" {
		rep.OwnerPubMatches = agcrypto.EncodeBase64URL(cfg.OwnerPub) == strings.TrimSpace(cfg.ExpectedOwnerPubB64)
		if !rep.OwnerPubMatches {
			rep.Warnings = appendUniqueWarning(rep.Warnings, "owner_pub_mismatch")
		}
	}

	if !cfg.Armed && (cfg.Permissions.WhitelistFS || cfg.Permissions.SystemTCCCleanup || cfg.Permissions.ExternalAgentCLI) {
		rep.Warnings = appendUniqueWarning(rep.Warnings, "safety_lock_armed_false")
	}
	if !rep.ClaimKeyConfigured && (cfg.Permissions.WhitelistFS || cfg.Permissions.SystemTCCCleanup || cfg.Permissions.ExternalAgentCLI) {
		rep.Warnings = appendUniqueWarning(rep.Warnings, "claim_key_missing")
	}

	if cfg.Permissions.WhitelistFS || cfg.Permissions.SystemTCCCleanup {
		roots := make([]string, 0, len(cfg.AllowedRoots)+len(cfg.SystemTCCRoots))
		if cfg.Permissions.WhitelistFS {
			roots = append(roots, cfg.AllowedRoots...)
		}
		if cfg.Permissions.SystemTCCCleanup {
			roots = append(roots, cfg.SystemTCCRoots...)
		}
		for idx, r := range roots {
			rClean := strings.TrimSpace(r)
			if rClean == "" {
				continue
			}
			if strings.HasPrefix(rClean, "~/") {
				if home, err := os.UserHomeDir(); err == nil && home != "" {
					rClean = filepath.Join(home, rClean[2:])
				}
			}
			rClean = filepath.Clean(rClean)
			rep.AllowedRootsTotal++
			probe := RootProbeResult{RootTag: anonymizedRootTag(idx, rClean)}
			if IsForbiddenRoot(rClean) {
				probe.Error = "forbidden_system_root"
				rep.Warnings = appendUniqueWarning(rep.Warnings, "forbidden_root_configured")
			} else if err := probeDirAccessible(rClean); err != nil {
				probe.Error = "unreadable_or_tcc_denied"
				rep.Warnings = appendUniqueWarning(rep.Warnings, "root_permission_denied")
			} else {
				probe.Readable = true
				rep.AllowedRootsOK++
			}
			if len(rep.AllowedRootsChecked) < maxReportedRoots {
				rep.AllowedRootsChecked = append(rep.AllowedRootsChecked, probe)
			}
		}
	}

	// Track 2 CLI readiness: check config 0600 + binary stat/executable bit ONLY; NEVER execute external CLIs during probe!
	if cfg.Permissions.ExternalAgentCLI {
		if strings.TrimSpace(cfg.AgentCLIConfigPath) == "" {
			rep.Warnings = appendUniqueWarning(rep.Warnings, "agent_cli_config_missing")
		} else if cliCfg, err := LoadAgentCLIConfigStrict(cfg.AgentCLIConfigPath); err != nil {
			rep.Warnings = appendUniqueWarning(rep.Warnings, "agent_cli_config_invalid")
		} else {
			rep.AgentCLIPresets = len(cliCfg.Presets)
			rep.AgentCLIReady = len(cliCfg.Presets) > 0
			if !rep.AgentCLIReady {
				rep.Warnings = appendUniqueWarning(rep.Warnings, "agent_cli_no_presets")
			}
		}
	}

	if strings.TrimSpace(cfg.TokenExpiresUTC) != "" {
		if exp, err := time.Parse(store.TimeFormatUTC, strings.TrimSpace(cfg.TokenExpiresUTC)); err == nil {
			days := int(exp.Sub(now).Hours() / 24)
			rep.TokenDaysRemaining = &days
			if days <= 30 {
				rep.Warnings = appendUniqueWarning(rep.Warnings, fmt.Sprintf("executor_token_expiring_in_%dd", days))
			}
		}
	}

	if runtime.GOOS == "darwin" {
		if fv, ok := probeFileVaultStatus(ctx); ok {
			rep.FileVaultEnabled = &fv
			if !fv {
				rep.Warnings = appendUniqueWarning(rep.Warnings, "filevault_disabled")
			}
		}
	}
	return rep
}

func probeFileVaultStatus(ctx context.Context) (bool, bool) {
	pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pCtx, "/usr/bin/fdesetup", "status")
	cmd.Env = sanitizedProbeEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return false, false
	}
	s := strings.ToLower(string(out))
	if strings.Contains(s, "filevault is on") {
		return true, true
	}
	if strings.Contains(s, "filevault is off") {
		return false, true
	}
	return false, false
}
