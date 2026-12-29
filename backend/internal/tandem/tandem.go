package tandem

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	defaultCLITimeout = 20 * time.Second
	maxCLIOutputBytes = 1 * 1024 * 1024 // 1 MiB bounded stdout/stderr cap
)

var (
	ErrBinaryNotFound  = errors.New("tandem: CLI binary not found")
	ErrAppNotRunning   = errors.New("tandem: Tandem.app is not running")
	ErrInvalidArgument = errors.New("tandem: unsafe CLI argument")

	safeListIDRegexp = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

type Runner interface {
	Run(ctx context.Context, args ...string) ([]byte, error)
}

type ExecRunner struct {
	BinPath string
	Timeout time.Duration
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	rem := l.limit - l.buf.Len()
	if rem <= 0 {
		l.truncated = true
		return len(p), nil
	}
	if len(p) > rem {
		_, _ = l.buf.Write(p[:rem])
		l.truncated = true
		return len(p), nil
	}
	return l.buf.Write(p)
}

func isSafeExecutable(path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	st, err := os.Stat(resolved)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	perm := st.Mode().Perm()
	if perm&0o111 == 0 || perm&0o022 != 0 {
		return false
	}
	return true
}

func sanitizedSubprocessEnv() []string {
	allow := []string{"PATH", "HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "TMPDIR", "TERM"}
	env := make([]string, 0, len(allow))
	for _, k := range allow {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// ResolveBinary locates the native AfterGlow Apple Reminders helper first (bundled in AfterGlow Companion.app
// or sibling to the current executable), then falls back to the Tandem CLI (~/.local/bin/tandem, PATH, or Tandem.app).
// Explicit override or env paths fail closed if invalid instead of silently executing another binary.
func ResolveBinary(override string) (string, error) {
	if override = strings.TrimSpace(override); override != "" {
		if isSafeExecutable(override) {
			return override, nil
		}
		return "", fmt.Errorf("%w: %s", ErrBinaryNotFound, override)
	}
	for _, envKey := range []string{"AFTERGLOW_REMINDERS_BIN", "TANDEM_BIN"} {
		if envBin := strings.TrimSpace(os.Getenv(envKey)); envBin != "" {
			if isSafeExecutable(envBin) {
				return envBin, nil
			}
			return "", fmt.Errorf("%w: %s=%s is not a safe executable", ErrBinaryNotFound, envKey, envBin)
		}
	}
	home, _ := os.UserHomeDir()
	candidates := make([]string, 0, 10)
	if selfPath, err := os.Executable(); err == nil && selfPath != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(selfPath), "afterglow-reminders"))
	}
	candidates = append(candidates,
		"/Applications/AfterGlow Companion.app/Contents/Helpers/afterglow-reminders",
		filepath.Join(home, "Applications", "AfterGlow Companion.app", "Contents", "Helpers", "afterglow-reminders"),
		filepath.Join(home, ".local", "bin", "afterglow-reminders"),
	)
	for _, c := range candidates {
		if isSafeExecutable(c) {
			return c, nil
		}
	}
	if p, err := exec.LookPath("afterglow-reminders"); err == nil && isSafeExecutable(p) {
		return p, nil
	}
	tandemCandidates := []string{
		filepath.Join(home, ".local", "bin", "tandem"),
		filepath.Join(home, "Applications", "Tandem.app", "Contents", "Helpers", "tandem"),
		"/Applications/Tandem.app/Contents/Helpers/tandem",
	}
	for _, c := range tandemCandidates {
		if isSafeExecutable(c) {
			return c, nil
		}
	}
	if p, err := exec.LookPath("tandem"); err == nil && isSafeExecutable(p) {
		return p, nil
	}
	return "", ErrBinaryNotFound
}

func (r *ExecRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	bin := r.BinPath
	if bin == "" {
		var err error
		bin, err = ResolveBinary("")
		if err != nil {
			return nil, err
		}
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = defaultCLITimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.Env = sanitizedSubprocessEnv()
	stdout := &limitedBuffer{limit: maxCLIOutputBytes}
	stderr := &limitedBuffer{limit: maxCLIOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	if err != nil {
		subcmd := "tandem"
		if len(args) >= 2 {
			subcmd = args[0] + " " + args[1]
		} else if len(args) == 1 {
			subcmd = args[0]
		}
		msg := strings.TrimSpace(stderr.buf.String())
		if len(msg) > 256 {
			msg = msg[:256]
		}
		return stdout.buf.Bytes(), fmt.Errorf("tandem %s failed: %w (%s)", subcmd, err, msg)
	}
	if stdout.truncated {
		return nil, fmt.Errorf("tandem output exceeded %d byte limit", maxCLIOutputBytes)
	}
	return stdout.buf.Bytes(), nil
}

type Client struct {
	Runner Runner
}

func NewClient(binOverride string) (*Client, error) {
	bin, err := ResolveBinary(binOverride)
	if err != nil {
		return nil, err
	}
	return &Client{Runner: &ExecRunner{BinPath: bin, Timeout: defaultCLITimeout}}, nil
}

type rawEnvelope struct {
	Success *bool           `json:"success"`
	Output  json.RawMessage `json:"output"`
	Error   any             `json:"error,omitempty"`
}

// ParseEnvelope extracts the JSON payload from Tandem CLI --json output, stripping any leading prose
// before the first '{' or '[' and distinguishing absent "success" from explicit "success": false.
func ParseEnvelope(raw []byte) (json.RawMessage, error) {
	s := strings.TrimSpace(string(raw))
	idxObj := strings.IndexByte(s, '{')
	idxArr := strings.IndexByte(s, '[')
	start := -1
	if idxObj >= 0 && (idxArr < 0 || idxObj < idxArr) {
		start = idxObj
	} else if idxArr >= 0 {
		start = idxArr
	}
	if start < 0 {
		return nil, fmt.Errorf("tandem: no JSON found in output")
	}
	trimmed := []byte(s[start:])
	if trimmed[0] == '[' && json.Valid(trimmed) {
		return json.RawMessage(trimmed), nil
	}
	var env rawEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, fmt.Errorf("tandem: decode envelope: %w", err)
	}
	if env.Success != nil && !*env.Success {
		return env.Output, fmt.Errorf("tandem: command reported success=false")
	}
	payload := env.Output
	if env.Success == nil && len(payload) == 0 {
		// Bare JSON object with no envelope wrapper
		return json.RawMessage(trimmed), nil
	}
	var asStr string
	if err := json.Unmarshal(payload, &asStr); err == nil {
		inner := strings.TrimSpace(asStr)
		iObj := strings.IndexByte(inner, '{')
		iArr := strings.IndexByte(inner, '[')
		iStart := -1
		if iObj >= 0 && (iArr < 0 || iObj < iArr) {
			iStart = iObj
		} else if iArr >= 0 {
			iStart = iArr
		}
		if iStart >= 0 {
			candidate := json.RawMessage(inner[iStart:])
			if json.Valid(candidate) {
				return candidate, nil
			}
		}
	}
	return payload, nil
}

type StatusInfo struct {
	Running bool            `json:"running"`
	Raw     json.RawMessage `json:"raw,omitempty"`
}

func (c *Client) Status(ctx context.Context) (*StatusInfo, error) {
	out, err := c.Runner.Run(ctx, "status", "--json")
	if err != nil {
		return nil, err
	}
	payload, err := ParseEnvelope(out)
	if err != nil {
		return nil, err
	}
	var st StatusInfo
	if err := json.Unmarshal(payload, &st); err != nil {
		return nil, fmt.Errorf("tandem: decode status payload: %w", err)
	}
	st.Raw = payload
	return &st, nil
}

type CreateReminderParams struct {
	Title       string
	DueDate     string // YYYY-MM-DD or whole-second ISO 8601
	EnableAlarm bool
	ListID      string
	Notes       string
	Priority    int // 0 none, 1 high, 5 medium, 9 low
}

type CreatedReminder struct {
	ID    string          `json:"id"`
	Title string          `json:"title"`
	Raw   json.RawMessage `json:"raw,omitempty"`
}

func validateNoLeadingDash(field, val string) error {
	if strings.HasPrefix(strings.TrimSpace(val), "-") {
		return fmt.Errorf("%w: %s must not start with '-'", ErrInvalidArgument, field)
	}
	return nil
}

func (c *Client) CreateReminder(ctx context.Context, p CreateReminderParams) (*CreatedReminder, error) {
	title := strings.TrimSpace(p.Title)
	if title == "" {
		return nil, fmt.Errorf("%w: reminder title is required", ErrInvalidArgument)
	}
	if err := validateNoLeadingDash("title", title); err != nil {
		return nil, err
	}
	if err := validateNoLeadingDash("notes", p.Notes); err != nil {
		return nil, err
	}
	if p.ListID != "" {
		if !safeListIDRegexp.MatchString(p.ListID) || strings.HasPrefix(p.ListID, "-") {
			return nil, fmt.Errorf("%w: invalid list_id", ErrInvalidArgument)
		}
	}

	args := []string{"reminder", "create", "--title", title}
	if p.DueDate != "" {
		if err := validateNoLeadingDash("due_date", p.DueDate); err != nil {
			return nil, err
		}
		args = append(args, "--due-date", p.DueDate)
		if p.EnableAlarm {
			args = append(args, "--enable-alarm")
		}
	}
	if p.ListID != "" {
		args = append(args, "--list-id", p.ListID)
	}
	if p.Notes != "" {
		args = append(args, "--notes", p.Notes)
	}
	if p.Priority > 0 {
		args = append(args, "--priority", strconv.Itoa(p.Priority))
	}
	args = append(args, "--json")

	out, err := c.Runner.Run(ctx, args...)
	if err != nil {
		return nil, err
	}
	payload, err := ParseEnvelope(out)
	if err != nil {
		return nil, err
	}
	res := &CreatedReminder{Title: title, Raw: payload}
	res.ID = extractReminderID(payload)
	if res.ID == "" {
		return nil, fmt.Errorf("tandem: create reminder returned empty ID; refusing to persist ambiguous state")
	}
	return res, nil
}

func extractReminderID(payload json.RawMessage) string {
	var obj map[string]any
	if err := json.Unmarshal(payload, &obj); err != nil {
		return ""
	}
	for _, k := range []string{"id", "reminder_id", "reminderId", "calendarItemIdentifier"} {
		if v, ok := obj[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	if nested, ok := obj["reminder"].(map[string]any); ok {
		for _, k := range []string{"id", "reminder_id", "reminderId"} {
			if v, ok := nested[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}

func (c *Client) ListReminderLists(ctx context.Context) (json.RawMessage, error) {
	out, err := c.Runner.Run(ctx, "reminder", "info", "--type", "lists", "--json")
	if err != nil {
		return nil, err
	}
	return ParseEnvelope(out)
}

func (c *Client) ListReminders(ctx context.Context, listID string, includeCompleted bool) (json.RawMessage, error) {
	if listID != "" && (!safeListIDRegexp.MatchString(listID) || strings.HasPrefix(listID, "-")) {
		return nil, fmt.Errorf("%w: invalid list_id", ErrInvalidArgument)
	}
	args := []string{"reminder", "info", "--type", "reminders"}
	if listID != "" {
		args = append(args, "--list-id", listID)
	}
	if !includeCompleted {
		args = append(args, "--status", "false")
	}
	args = append(args, "--json")
	out, err := c.Runner.Run(ctx, args...)
	if err != nil {
		return nil, err
	}
	return ParseEnvelope(out)
}

// ReminderExists probes Apple Reminders via Tandem to verify whether reminderID is still active/incomplete.
func (c *Client) ReminderExists(ctx context.Context, listID, reminderID string) (bool, error) {
	targetID := strings.TrimSpace(reminderID)
	if targetID == "" {
		return false, nil
	}
	raw, err := c.ListReminders(ctx, listID, false)
	if err != nil {
		return false, err
	}
	return payloadContainsReminderID(raw, targetID), nil
}

func payloadContainsReminderID(raw json.RawMessage, targetID string) bool {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return false
	}
	var walk func(v any) bool
	walk = func(v any) bool {
		switch node := v.(type) {
		case []any:
			for _, item := range node {
				if walk(item) {
					return true
				}
			}
		case map[string]any:
			for _, k := range []string{"id", "reminder_id", "reminderId", "calendarItemIdentifier"} {
				if s, ok := node[k].(string); ok && strings.TrimSpace(s) == targetID {
					return true
				}
			}
			for _, k := range []string{"reminders", "items", "data", "reminder"} {
				if child, exists := node[k]; exists && walk(child) {
					return true
				}
			}
		}
		return false
	}
	return walk(parsed)
}

func (c *Client) DeleteReminder(ctx context.Context, reminderID, reason string) error {
	reminderID = strings.TrimSpace(reminderID)
	if reminderID == "" || strings.HasPrefix(reminderID, "-") {
		return fmt.Errorf("%w: valid reminder_id is required", ErrInvalidArgument)
	}
	if strings.TrimSpace(reason) == "" || strings.HasPrefix(strings.TrimSpace(reason), "-") {
		reason = "Afterglow reminder superseded"
	}
	out, err := c.Runner.Run(ctx, "reminder", "delete",
		"--reminder-id", reminderID,
		"--confirm",
		"--reason", reason,
		"--json",
	)
	if err != nil {
		return err
	}
	_, err = ParseEnvelope(out)
	return err
}
