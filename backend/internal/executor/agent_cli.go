package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	defaultAgentCLIIdleTimeout = 10 * time.Minute
	defaultAgentCLIMaxTotal    = 2 * time.Hour
	defaultProgressInterval    = 2 * time.Minute
	maxAgentPromptRunes        = 1500 // Minimal context budget per sliced task to save user quota
	maxAgentOutputCaptureBytes = 4096
	maxSecretConfigFileBytes   = 256 * 1024
)

var (
	ErrAgentCLIConfigUnsafe = errors.New("executor: secret/config file must be owner-only (0600) regular non-symlink")
	ErrAgentCLITemplateBad  = errors.New("executor: agent CLI template must specify an existing executable absolute non-shell binary path")
	ErrHighSecretBlocked    = errors.New("executor: refusing to pass high-secret payload to Track 2 external Agent CLI")
)

// AgentCLITemplate defines a locally-pinned, non-shell executable preset (e.g. codex, traecli-personal, agy).
// The control plane can NEVER supply binary paths or shell commands — it may only select a preset name and
// pass an Owner-signed minimal task prompt via stdin.
type AgentCLITemplate struct {
	BinaryPath     string   `json:"binary_path"`
	Args           []string `json:"args"`
	IdleTimeoutSec int      `json:"idle_timeout_sec,omitempty"`
	MaxTotalSec    int      `json:"max_total_sec,omitempty"`
}

type AgentCLIConfig struct {
	DefaultPreset string                      `json:"default_preset,omitempty"`
	Presets       map[string]AgentCLITemplate `json:"presets"`
}

// ReadOwnerOnlySecretFile opens a secret/config file with O_NOFOLLOW and verifies on the open fd
// (zero Lstat->ReadFile TOCTOU) that it is a regular file owned by current UID with 0600-compatible permissions.
func ReadOwnerOnlySecretFile(path string, maxBytes int64) ([]byte, error) {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return nil, ErrAgentCLIConfigUnsafe
	}
	f, err := os.OpenFile(clean, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, ErrAgentCLIConfigUnsafe
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%w: got mode %04o (run chmod 600)", ErrAgentCLIConfigUnsafe, fi.Mode().Perm())
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		if int(st.Uid) != os.Getuid() {
			return nil, fmt.Errorf("%w: file uid %d != current uid %d", ErrAgentCLIConfigUnsafe, st.Uid, os.Getuid())
		}
	}
	if maxBytes <= 0 {
		maxBytes = maxSecretConfigFileBytes
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxBytes {
		return nil, fmt.Errorf("%w: file exceeds %d byte limit", ErrAgentCLIConfigUnsafe, maxBytes)
	}
	return raw, nil
}

// LoadAgentCLIConfigStrict loads a 0600, owner-owned, non-symlink JSON config defining allowed local Agent CLI presets.
func LoadAgentCLIConfigStrict(path string) (*AgentCLIConfig, error) {
	raw, err := ReadOwnerOnlySecretFile(path, maxSecretConfigFileBytes)
	if err != nil {
		return nil, err
	}
	var cfg AgentCLIConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	for name, tpl := range cfg.Presets {
		if err := ValidateAgentCLITemplate(tpl); err != nil {
			return nil, fmt.Errorf("preset %q: %w", name, err)
		}
	}
	return &cfg, nil
}

func isDisallowedShellOrInterpreter(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "sh", "bash", "zsh", "dash", "fish", "csh", "tcsh", "ksh", "osascript", "env":
		return true
	}
	return false
}

// ValidateAgentCLITemplate verifies that the preset references a concrete absolute regular executable binary
// (resolved past symlinks) that is not a generic shell and not group/world-writable.
func ValidateAgentCLITemplate(tpl AgentCLITemplate) error {
	bin := strings.TrimSpace(tpl.BinaryPath)
	if bin == "" || !filepath.IsAbs(bin) {
		return ErrAgentCLITemplateBad
	}
	if isDisallowedShellOrInterpreter(filepath.Base(bin)) {
		return fmt.Errorf("%w: generic shell %q is disallowed as Track 2 preset", ErrAgentCLITemplateBad, filepath.Base(bin))
	}
	resolved, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return fmt.Errorf("%w: cannot resolve %s", ErrAgentCLITemplateBad, filepath.Base(bin))
	}
	if isDisallowedShellOrInterpreter(filepath.Base(resolved)) {
		return fmt.Errorf("%w: symlink target %q is disallowed as Track 2 preset", ErrAgentCLITemplateBad, filepath.Base(resolved))
	}
	fi, err := os.Stat(resolved)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("%w: %s is not an executable regular file", ErrAgentCLITemplateBad, filepath.Base(bin))
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%w: %s must not be group/world-writable", ErrAgentCLITemplateBad, filepath.Base(bin))
	}
	return nil
}

// sanitizeChildEnv constructs a minimal allowlist environment stripped of ALL AfterGlow secrets/tokens.
func sanitizeChildEnv(workDir string) []string {
	allowKeys := []string{"PATH", "HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "TERM", "XDG_CONFIG_HOME", "XDG_CACHE_HOME"}
	env := make([]string, 0, len(allowKeys)+2)
	for _, k := range allowKeys {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	env = append(env, "TMPDIR="+workDir)
	return env
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

// buildMinimalTaskPrompt builds a UTF-8 safe, quota-efficient prompt scoped strictly to ONE action slice.
// Returns "" if both instruction and description are empty so empty tasks never invoke external CLIs.
func buildMinimalTaskPrompt(act LegacyAction) string {
	instruction, _ := act.Params["instruction"].(string)
	instruction = strings.TrimSpace(instruction)
	if instruction == "" {
		instruction = strings.TrimSpace(act.Description)
	}
	if instruction == "" {
		return ""
	}
	scope, _ := act.Params["target_app_or_site"].(string)
	scope = truncateRunes(strings.TrimSpace(scope), 160)
	instruction = truncateRunes(instruction, maxAgentPromptRunes)

	var b strings.Builder
	b.WriteString("AfterGlow Post-Mortem Task (single slice, stay concise and minimize token usage):\n")
	if scope != "" {
		b.WriteString("Target: ")
		b.WriteString(scope)
		b.WriteString("\n")
	}
	b.WriteString("ActionID: ")
	b.WriteString(act.ID)
	b.WriteString("\nInstruction:\n")
	b.WriteString(instruction)
	b.WriteString("\nConstraints: Execute only this single task; do not inspect ~/.afterglow or unrelated local secrets; print short progress lines as steps complete.\n")
	return b.String()
}

type activityWriter struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	lastBeat *atomic.Int64
}

func (w *activityWriter) Write(p []byte) (int, error) {
	w.lastBeat.Store(time.Now().UnixNano())
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.buf.Len() < maxAgentOutputCaptureBytes {
		remain := maxAgentOutputCaptureBytes - w.buf.Len()
		if len(p) <= remain {
			w.buf.Write(p)
		} else {
			w.buf.Write(p[:remain])
		}
	}
	return len(p), nil
}

func (w *activityWriter) LastLineSnippet(maxChars int) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := strings.TrimSpace(w.buf.String())
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	return truncateRunes(last, maxChars)
}

func (x *LocalExecutor) execAgentCLITask(ctx context.Context, db *DecryptedBundle, act LegacyAction) ActionExecutionResult {
	// Hard Default-Deny barrier: NEVER pass high-secret bundles or letters/finance/credentials to Track 2!
	if IsHighSecretForExternalLLM(db.Payload) {
		return ActionExecutionResult{
			ActionID: act.ID,
			Kind:     act.Kind,
			Status:   "FAILED",
			Detail:   ErrHighSecretBlocked.Error(),
		}
	}
	if x.Cfg.AgentCLIConfig == nil || len(x.Cfg.AgentCLIConfig.Presets) == 0 {
		return ActionExecutionResult{
			ActionID: act.ID,
			Kind:     act.Kind,
			Status:   "FAILED",
			Detail:   "no local agent CLI presets configured",
		}
	}
	presetName, _ := act.Params["cli_preset"].(string)
	presetName = strings.TrimSpace(presetName)
	if presetName == "" {
		presetName = strings.TrimSpace(x.Cfg.AgentCLIConfig.DefaultPreset)
	}
	tpl, ok := x.Cfg.AgentCLIConfig.Presets[presetName]
	if !ok {
		return ActionExecutionResult{
			ActionID: act.ID,
			Kind:     act.Kind,
			Status:   "FAILED",
			Detail:   fmt.Sprintf("unknown local agent CLI preset %q", presetName),
		}
	}
	if err := ValidateAgentCLITemplate(tpl); err != nil {
		return ActionExecutionResult{
			ActionID: act.ID,
			Kind:     act.Kind,
			Status:   "FAILED",
			Detail:   err.Error(),
		}
	}
	prompt := buildMinimalTaskPrompt(act)
	if prompt == "" {
		return ActionExecutionResult{
			ActionID: act.ID,
			Kind:     act.Kind,
			Status:   "FAILED",
			Detail:   "empty task instruction",
		}
	}

	if x.Cfg.DryRun || !x.Cfg.Armed {
		return ActionExecutionResult{
			ActionID: act.ID,
			Kind:     act.Kind,
			Status:   "DRY_RUN",
			Detail:   fmt.Sprintf("safety lock active (armed=%v, dry_run=%v): would dispatch preset %q (%d bytes prompt)", x.Cfg.Armed, x.Cfg.DryRun, presetName, len(prompt)),
		}
	}

	workParent := x.Cfg.OutputRoot
	if strings.TrimSpace(workParent) == "" {
		workParent = os.TempDir()
	}
	if err := os.MkdirAll(workParent, 0o700); err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: "cannot prepare workdir"}
	}
	workDir, err := os.MkdirTemp(workParent, "agent-task-*")
	if err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: "cannot create isolated task workdir"}
	}
	_ = os.Chmod(workDir, 0o700)
	defer os.RemoveAll(workDir)

	idleTimeout := defaultAgentCLIIdleTimeout
	if tpl.IdleTimeoutSec > 0 {
		idleTimeout = time.Duration(tpl.IdleTimeoutSec) * time.Second
	}
	maxTotal := defaultAgentCLIMaxTotal
	if tpl.MaxTotalSec > 0 && time.Duration(tpl.MaxTotalSec)*time.Second < maxTotal {
		maxTotal = time.Duration(tpl.MaxTotalSec) * time.Second
	}

	runCtx, cancel := context.WithTimeout(ctx, maxTotal)
	defer cancel()

	// Strict non-shell exec: fixed absolute binary + preset argv only; prompt delivered via stdin.
	// WaitDelay guarantees cmd.Wait() can NEVER deadlock forever even if a detached descendant keeps stdout open.
	cmd := exec.CommandContext(runCtx, tpl.BinaryPath, tpl.Args...)
	cmd.Dir = workDir
	cmd.Env = sanitizeChildEnv(workDir)
	cmd.Stdin = strings.NewReader(prompt)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 5 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process != nil && cmd.Process.Pid > 0 {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}

	var lastBeat atomic.Int64
	lastBeat.Store(time.Now().UnixNano())
	outCap := &activityWriter{lastBeat: &lastBeat}
	cmd.Stdout = outCap
	cmd.Stderr = outCap

	if err := cmd.Start(); err != nil {
		return ActionExecutionResult{ActionID: act.ID, Kind: act.Kind, Status: "FAILED", Detail: "failed to start agent CLI"}
	}

	pid := cmd.Process.Pid
	killGroup := func() {
		if pid > 0 {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	waitWithGrace := func() error {
		select {
		case err := <-waitCh:
			return err
		case <-time.After(8 * time.Second):
			return errors.New("process group did not exit within grace window")
		}
	}

	// Progress-aware watchdog: checks idle stall AND fires non-blocking monotonic lease renewals while output flows.
	pollStep := idleTimeout / 4
	if pollStep < 25*time.Millisecond {
		pollStep = 25 * time.Millisecond
	}
	if pollStep > 5*time.Second {
		pollStep = 5 * time.Second
	}
	ticker := time.NewTicker(pollStep)
	defer ticker.Stop()

	progressSeq := 0
	lastReportedBeat := lastBeat.Load()
	lastReportTime := time.Now()
	stalled := false

	var waitErr error
	done := false
	for !done {
		select {
		case waitErr = <-waitCh:
			// Also clean up any lingering background children in the process group after leader exit.
			killGroup()
			done = true
		case <-runCtx.Done():
			killGroup()
			waitErr = waitWithGrace()
			done = true
		case now := <-ticker.C:
			beat := lastBeat.Load()
			if now.Sub(time.Unix(0, beat)) >= idleTimeout {
				stalled = true
				killGroup()
				waitErr = waitWithGrace()
				done = true
				break
			}
			if x.Cfg.ProgressCallback != nil && beat > lastReportedBeat && now.Sub(lastReportTime) >= defaultProgressInterval {
				progressSeq++
				lastReportedBeat = beat
				lastReportTime = now
				seq := progressSeq
				step := fmt.Sprintf("agent_cli:%s:active", presetName)
				go x.Cfg.ProgressCallback(seq, step)
			}
		}
	}

	if stalled {
		return ActionExecutionResult{
			ActionID: act.ID,
			Kind:     act.Kind,
			Status:   "FAILED",
			Detail:   fmt.Sprintf("agent CLI preset %q stalled with no output for %s (terminated)", presetName, idleTimeout),
		}
	}
	if ctx.Err() != nil {
		return ActionExecutionResult{
			ActionID: act.ID,
			Kind:     act.Kind,
			Status:   "FAILED",
			Detail:   fmt.Sprintf("agent CLI preset %q interrupted by host shutdown/cancel", presetName),
		}
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return ActionExecutionResult{
			ActionID: act.ID,
			Kind:     act.Kind,
			Status:   "FAILED",
			Detail:   fmt.Sprintf("agent CLI preset %q exceeded hard max duration %s (terminated)", presetName, maxTotal),
		}
	}
	if waitErr != nil {
		snip := outCap.LastLineSnippet(80)
		if snip != "" {
			return ActionExecutionResult{
				ActionID: act.ID,
				Kind:     act.Kind,
				Status:   "FAILED",
				Detail:   fmt.Sprintf("agent CLI preset %q failed (%v): %s", presetName, waitErr, snip),
			}
		}
		return ActionExecutionResult{
			ActionID: act.ID,
			Kind:     act.Kind,
			Status:   "FAILED",
			Detail:   fmt.Sprintf("agent CLI preset %q exited with error: %v", presetName, waitErr),
		}
	}
	return ActionExecutionResult{
		ActionID: act.ID,
		Kind:     act.Kind,
		Status:   "SUCCEEDED",
		Detail:   fmt.Sprintf("agent CLI preset %q completed cleanly", presetName),
	}
}
