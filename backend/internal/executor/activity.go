package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/afterglow-project/afterglow/internal/store"
)

const (
	DefaultMaxHumanIdleSec   = 900 // 15 minutes
	DefaultDailyThrottleSpan = 20 * time.Hour
)

var (
	reConsoleUserDict = regexp.MustCompile(`\{[^{}]*\}`)
	reHIDIdleTime     = regexp.MustCompile(`"HIDIdleTime"\s*=\s*(\d+)`)
	reScreenLocked    = regexp.MustCompile(`"CGSSessionScreenIsLocked"\s*=\s*Yes`)
	reOnConsole       = regexp.MustCompile(`"kCGSSessionOnConsoleKey"\s*=\s*Yes`)
	reLoginDone       = regexp.MustCompile(`"kCGSessionLoginDoneKey"\s*=\s*Yes`)
	reConsoleUserUID  = regexp.MustCompile(`"kCGSSessionUserIDKey"\s*=\s*(\d+)`)
)

type LocalActivityState struct {
	LastHumanActiveUTC     string `json:"last_human_active_utc,omitempty"`
	LastPassiveCheckinUTC  string `json:"last_passive_checkin_utc,omitempty"`
	LastPassiveCheckinDate string `json:"last_passive_checkin_date,omitempty"`
}

type HumanActivitySample struct {
	Active       bool   `json:"active"`
	ScreenLocked bool   `json:"screen_locked"`
	IdleSeconds  int64  `json:"idle_seconds"`
	Reason       string `json:"reason"`
}

// ParseMacIORegActivityForUID parses raw `ioreg -n Root -d1` (rootOut) and `ioreg -c IOHIDSystem -d 4` (hidOut) output
// scoped to a specific console user UID (when expectedUID >= 0).
// Fail-closed: if no matching on-console logged-in unlocked session exists for expectedUID, or max HIDIdleTime > maxIdleSec,
// Active is strictly false.
func ParseMacIORegActivityForUID(rootOut, hidOut string, maxIdleSec int64, expectedUID int) HumanActivitySample {
	if maxIdleSec <= 0 {
		maxIdleSec = DefaultMaxHumanIdleSec
	}

	// Find the specific IOConsoleUsers dictionary matching on-console + login done (+ UID if present/expected).
	dicts := reConsoleUserDict.FindAllString(rootOut, -1)
	matchedSession := ""
	sawConsoleSession := false
	for _, d := range dicts {
		if !reOnConsole.MatchString(d) || !reLoginDone.MatchString(d) {
			continue
		}
		sawConsoleSession = true
		if expectedUID >= 0 {
			if uidMatch := reConsoleUserUID.FindStringSubmatch(d); len(uidMatch) >= 2 {
				uid, err := strconv.Atoi(uidMatch[1])
				if err != nil || uid != expectedUID {
					continue
				}
			}
		}
		matchedSession = d
		break
	}
	if matchedSession == "" {
		if sawConsoleSession && expectedUID >= 0 {
			return HumanActivitySample{Active: false, ScreenLocked: true, Reason: "different_console_user_uid"}
		}
		return HumanActivitySample{Active: false, ScreenLocked: true, Reason: "no_logged_in_console_session"}
	}
	if reScreenLocked.MatchString(matchedSession) {
		return HumanActivitySample{Active: false, ScreenLocked: true, Reason: "screen_locked"}
	}

	// Take the MAXIMUM idle time across all matched HIDIdleTime entries to fail closed against stale sub-devices.
	matches := reHIDIdleTime.FindAllStringSubmatch(hidOut, -1)
	if len(matches) == 0 {
		return HumanActivitySample{Active: false, ScreenLocked: false, Reason: "hid_idle_unavailable"}
	}
	var maxIdleSecFound int64 = -1
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		ns, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || ns < 0 {
			continue
		}
		sec := ns / 1_000_000_000
		if sec > maxIdleSecFound {
			maxIdleSecFound = sec
		}
	}
	if maxIdleSecFound < 0 {
		return HumanActivitySample{Active: false, ScreenLocked: false, Reason: "hid_idle_parse_error"}
	}
	if maxIdleSecFound > maxIdleSec {
		return HumanActivitySample{
			Active:       false,
			ScreenLocked: false,
			IdleSeconds:  maxIdleSecFound,
			Reason:       fmt.Sprintf("idle_%ds_exceeds_%ds", maxIdleSecFound, maxIdleSec),
		}
	}
	return HumanActivitySample{
		Active:       true,
		ScreenLocked: false,
		IdleSeconds:  maxIdleSecFound,
		Reason:       "unlocked_human_hid_active",
	}
}

// ParseMacIORegActivity keeps backward compatibility for tests without explicit UID pinning (expectedUID = -1).
func ParseMacIORegActivity(rootOut, hidOut string, maxIdleSec int64) HumanActivitySample {
	return ParseMacIORegActivityForUID(rootOut, hidOut, maxIdleSec, -1)
}

// DetectMacHumanActivity queries macOS IOKit via /usr/sbin/ioreg to verify an unlocked console session
// owned by the current OS user UID with recent real keyboard/mouse activity. Fails closed on non-macOS or error.
func DetectMacHumanActivity(ctx context.Context, maxIdleSec int64) HumanActivitySample {
	if runtime.GOOS != "darwin" {
		return HumanActivitySample{Active: false, Reason: "non_darwin_os"}
	}
	pCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	minEnv := sanitizedProbeEnv()
	rootCmd := exec.CommandContext(pCtx, "/usr/sbin/ioreg", "-n", "Root", "-d1")
	rootCmd.Env = minEnv
	rootOut, err := rootCmd.Output()
	if err != nil {
		return HumanActivitySample{Active: false, Reason: "ioreg_root_failed"}
	}
	hidCmd := exec.CommandContext(pCtx, "/usr/sbin/ioreg", "-c", "IOHIDSystem", "-d", "4")
	hidCmd.Env = minEnv
	hidOut, err := hidCmd.Output()
	if err != nil {
		return HumanActivitySample{Active: false, Reason: "ioreg_hid_failed"}
	}
	return ParseMacIORegActivityForUID(string(rootOut), string(hidOut), maxIdleSec, os.Getuid())
}

func sanitizedProbeEnv() []string {
	allowed := []string{"PATH", "HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "TMPDIR"}
	out := make([]string, 0, len(allowed))
	for _, k := range allowed {
		if v, ok := os.LookupEnv(k); ok {
			out = append(out, k+"="+v)
		}
	}
	return out
}

func activityStateFilePath(stateDir string) string {
	dir := strings.TrimSpace(stateDir)
	if dir == "" || dir == "." {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			dir = filepath.Join(home, ".afterglow")
		} else {
			return ""
		}
	}
	return filepath.Join(dir, "activity-state.json")
}

// withActivityLock serializes cross-process read-modify-write between afterglow-companion and afterglow-mcp via flock.
func withActivityLock(stateDir string, fn func(statePath string) error) error {
	p := activityStateFilePath(stateDir)
	if p == "" {
		return fmt.Errorf("executor: cannot determine activity state directory")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	lockPath := p + ".lock"
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer func() { _ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN) }()
	return fn(p)
}

func readActivityStateUnlocked(p string) LocalActivityState {
	raw, err := os.ReadFile(p)
	if err != nil {
		return LocalActivityState{}
	}
	var st LocalActivityState
	_ = json.Unmarshal(raw, &st)
	return st
}

func writeActivityStateUnlocked(p string, st LocalActivityState) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), "activity-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, p)
}

func LoadLocalActivityState(stateDir string) LocalActivityState {
	var out LocalActivityState
	_ = withActivityLock(stateDir, func(p string) error {
		out = readActivityStateUnlocked(p)
		return nil
	})
	return out
}

func RecordLocalHumanActivity(stateDir string, now time.Time) error {
	return withActivityLock(stateDir, func(p string) error {
		st := readActivityStateUnlocked(p)
		st.LastHumanActiveUTC = now.UTC().Format(store.TimeFormatUTC)
		return writeActivityStateUnlocked(p, st)
	})
}

func HasRecentLocalHumanActivity(stateDir string, now time.Time, maxAge time.Duration) bool {
	if maxAge <= 0 {
		maxAge = 30 * time.Minute
	}
	st := LoadLocalActivityState(stateDir)
	if st.LastHumanActiveUTC == "" {
		return false
	}
	t, err := time.Parse(store.TimeFormatUTC, st.LastHumanActiveUTC)
	if err != nil {
		return false
	}
	diff := now.UTC().Sub(t)
	return diff >= -2*time.Minute && diff <= maxAge
}

// ShouldThrottleDailyPassiveCheckin returns true if a passive check-in already succeeded today (local calendar day)
// OR within the last DefaultDailyThrottleSpan (or if clock moved backwards relative to last check-in).
func ShouldThrottleDailyPassiveCheckin(stateDir string, now time.Time) bool {
	st := LoadLocalActivityState(stateDir)
	today := now.Local().Format("2006-01-02")
	if st.LastPassiveCheckinDate == today {
		return true
	}
	if st.LastPassiveCheckinUTC != "" {
		if lastT, err := time.Parse(store.TimeFormatUTC, st.LastPassiveCheckinUTC); err == nil {
			if now.UTC().Sub(lastT) < DefaultDailyThrottleSpan {
				return true
			}
		}
	}
	return false
}

func MarkDailyPassiveCheckin(stateDir string, now time.Time) error {
	return withActivityLock(stateDir, func(p string) error {
		st := readActivityStateUnlocked(p)
		st.LastPassiveCheckinUTC = now.UTC().Format(store.TimeFormatUTC)
		st.LastPassiveCheckinDate = now.Local().Format("2006-01-02")
		return writeActivityStateUnlocked(p, st)
	})
}
