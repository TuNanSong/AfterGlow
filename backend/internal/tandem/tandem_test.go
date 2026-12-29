package tandem

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/afterglow-project/afterglow/internal/engine"
)

type fakeRunner struct {
	running   bool
	calls     [][]string
	nextID    int
	reminders map[string]bool
}

func (f *fakeRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	cp := append([]string(nil), args...)
	f.calls = append(f.calls, cp)
	if f.reminders == nil {
		f.reminders = make(map[string]bool)
	}
	if len(args) > 0 && args[0] == "status" {
		return []byte(fmt.Sprintf(`{"output":{"running":%v},"success":true}`, f.running)), nil
	}
	if len(args) >= 2 && args[0] == "reminder" && args[1] == "create" {
		f.nextID++
		id := fmt.Sprintf("rem-%d", f.nextID)
		f.reminders[id] = true
		return []byte(fmt.Sprintf(`{"output":{"id":%q,"title":"ok"},"success":true}`, id)), nil
	}
	if len(args) >= 2 && args[0] == "reminder" && args[1] == "info" {
		ids := make([]string, 0, len(f.reminders))
		for id := range f.reminders {
			ids = append(ids, fmt.Sprintf(`{"id":%q}`, id))
		}
		return []byte(fmt.Sprintf(`{"output":[%s],"success":true}`, strings.Join(ids, ","))), nil
	}
	if len(args) >= 2 && args[0] == "reminder" && args[1] == "delete" {
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "--reminder-id" {
				delete(f.reminders, args[i+1])
			}
		}
		return []byte(`{"output":{"deleted":true},"success":true}`), nil
	}
	return []byte(`{"output":{},"success":true}`), nil
}

func TestParseEnvelopeHandlesProseBareJSONAndStringWrappedJSON(t *testing.T) {
	raw := []byte("Warning: something\n{\"success\":true,\"output\":\"Created ok: {\\\"id\\\":\\\"rem-99\\\"}\"}")
	payload, err := ParseEnvelope(raw)
	if err != nil {
		t.Fatalf("ParseEnvelope failed: %v", err)
	}
	if id := extractReminderID(payload); id != "rem-99" {
		t.Fatalf("expected rem-99, got %q (payload=%s)", id, string(payload))
	}
	// Bare JSON without success field should be accepted cleanly
	bare, err := ParseEnvelope([]byte(`{"running":true}`))
	if err != nil || !strings.Contains(string(bare), `"running":true`) {
		t.Fatalf("bare JSON envelope failed: %v %s", err, string(bare))
	}
}

func TestArgumentInjectionRejectedAndNighttimeHourClamped(t *testing.T) {
	c := &Client{Runner: &fakeRunner{running: true}}
	if _, err := c.CreateReminder(context.Background(), CreateReminderParams{Title: "--confirm"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for leading dash title, got %v", err)
	}
	if _, err := c.CreateReminder(context.Background(), CreateReminderParams{Title: "ok", ListID: "--evil"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for bad list_id, got %v", err)
	}
	s := NewReminderSyncer(c, SyncConfig{LocalHour: 3})
	if s.Cfg.LocalHour != 10 {
		t.Fatalf("nighttime hour 3 must be clamped to daytime 10, got %d", s.Cfg.LocalHour)
	}
}

func TestReminderSyncerDaytimeSchedulingReconciliationAndCreateBeforeDelete(t *testing.T) {
	runner := &fakeRunner{running: true}
	client := &Client{Runner: runner}
	statePath := filepath.Join(t.TempDir(), "companion-state.json")
	loc := time.FixedZone("CST", 8*3600)

	syncer := NewReminderSyncer(client, SyncConfig{
		StatePath:    statePath,
		ConsoleURL:   "https://afterglow.local",
		IntervalDays: 15,
		LocalHour:    10,
		Location:     loc,
		DryRun:       false,
	})
	// Simulate 02:30 AM local time so we verify the reminder is ALWAYS clamped to daytime 10:00!
	syncer.NowFn = func() time.Time {
		return time.Date(2026, 12, 23, 2, 30, 0, 0, loc)
	}

	pulse := &engine.AgentPulseView{
		Status:               engine.StatusActive,
		StateEpoch:           1,
		LastActiveCheckinUTC: "2026-12-22T18:30:00Z", // 2026-12-23 02:30 CST
	}

	// 1. First sync creates a 15-day reminder at 10:00 CST
	res1, err := syncer.Sync(context.Background(), pulse)
	if err != nil || res1.Action != "created_checkin" || res1.ReminderID != "rem-1" {
		t.Fatalf("first sync unexpected: res=%+v err=%v", res1, err)
	}
	if !strings.Contains(res1.DueDate, "2027-01-07T10:00:00+08:00") {
		t.Fatalf("expected daytime 10:00 due date 15 days later, got %q", res1.DueDate)
	}

	// 2. Second sync with reminder still present is idempotent noop
	res2, err := syncer.Sync(context.Background(), pulse)
	if err != nil || res2.Action != "noop" {
		t.Fatalf("expected noop on repeat sync, got res=%+v err=%v", res2, err)
	}

	// 3. If user manually deletes rem-1 in Apple Reminders, reconciliation detects absence and recreates it!
	delete(runner.reminders, "rem-1")
	resHeal, err := syncer.Sync(context.Background(), pulse)
	if err != nil || resHeal.Action != "updated_checkin" || resHeal.ReminderID != "rem-2" {
		t.Fatalf("expected self-healing recreation after manual delete, got res=%+v err=%v", resHeal, err)
	}

	// 4. Entering WARNING creates a high-priority urgent reminder once per epoch
	warnPulse := &engine.AgentPulseView{
		Status:               engine.StatusWarning,
		StateEpoch:           2,
		LastActiveCheckinUTC: pulse.LastActiveCheckinUTC,
	}
	res3, err := syncer.Sync(context.Background(), warnPulse)
	if err != nil || res3.Action != "created_urgent" || res3.ReminderID != "rem-3" {
		t.Fatalf("expected urgent reminder creation, got res=%+v err=%v", res3, err)
	}
	res3b, err := syncer.Sync(context.Background(), warnPulse)
	if err != nil || res3b.Action != "noop" {
		t.Fatalf("expected noop for same WARNING epoch, got res=%+v err=%v", res3b, err)
	}

	// 5. Owner checks in: creates rem-4 FIRST, then deletes rem-3 & rem-2!
	callsBeforeRecover := len(runner.calls)
	activePulse2 := &engine.AgentPulseView{
		Status:               engine.StatusActive,
		StateEpoch:           3,
		LastActiveCheckinUTC: "2026-12-24T02:00:00Z",
	}
	res4, err := syncer.Sync(context.Background(), activePulse2)
	if err != nil || res4.Action != "updated_checkin" || res4.ReminderID != "rem-4" {
		t.Fatalf("expected updated_checkin after owner recovery, got res=%+v err=%v", res4, err)
	}
	// Verify create happened BEFORE delete in runner.calls!
	createIdx, firstDelIdx := -1, -1
	for i := callsBeforeRecover; i < len(runner.calls); i++ {
		if len(runner.calls[i]) >= 2 && runner.calls[i][0] == "reminder" {
			if runner.calls[i][1] == "create" && createIdx == -1 {
				createIdx = i
			}
			if runner.calls[i][1] == "delete" && firstDelIdx == -1 {
				firstDelIdx = i
			}
		}
	}
	if createIdx < 0 || firstDelIdx < 0 || createIdx > firstDelIdx {
		t.Fatalf("expected create-before-delete ordering, got createIdx=%d firstDelIdx=%d", createIdx, firstDelIdx)
	}
}

func TestResolveBinaryPrefersNativeAfterglowRemindersOverTandem(t *testing.T) {
	dir := t.TempDir()
	nativeBin := filepath.Join(dir, "afterglow-reminders")
	tandemBin := filepath.Join(dir, "tandem")
	if err := os.WriteFile(nativeBin, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tandemBin, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AFTERGLOW_REMINDERS_BIN", nativeBin)
	t.Setenv("TANDEM_BIN", tandemBin)

	got, err := ResolveBinary("")
	if err != nil {
		t.Fatalf("ResolveBinary failed: %v", err)
	}
	if got != nativeBin {
		t.Fatalf("expected AFTERGLOW_REMINDERS_BIN (%s) to take precedence over TANDEM_BIN, got %s", nativeBin, got)
	}

	t.Setenv("AFTERGLOW_REMINDERS_BIN", "")
	got2, err := ResolveBinary("")
	if err != nil {
		t.Fatalf("ResolveBinary fallback failed: %v", err)
	}
	if got2 != tandemBin {
		t.Fatalf("expected TANDEM_BIN fallback (%s), got %s", tandemBin, got2)
	}

	// Non-executable or world-writable explicit env MUST fail closed
	nonExec := filepath.Join(dir, "not-exec")
	if err := os.WriteFile(nonExec, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AFTERGLOW_REMINDERS_BIN", nonExec)
	if _, err := ResolveBinary(""); !errors.Is(err, ErrBinaryNotFound) {
		t.Fatalf("expected non-executable AFTERGLOW_REMINDERS_BIN to fail closed, got %v", err)
	}

	worldWritable := filepath.Join(dir, "world-writable")
	if err := os.WriteFile(worldWritable, []byte("#!/bin/sh\n"), 0o777); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(worldWritable, 0o777)
	t.Setenv("AFTERGLOW_REMINDERS_BIN", worldWritable)
	if _, err := ResolveBinary(""); !errors.Is(err, ErrBinaryNotFound) {
		t.Fatalf("expected world-writable AFTERGLOW_REMINDERS_BIN to fail closed, got %v", err)
	}
}

func TestExecRunnerStripsAfterglowSecretsFromSubprocessEnv(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "check-env.sh")
	body := `#!/bin/sh
if [ -n "$AFTERGLOW_AGENT_TOKEN" ] || [ -n "$AFTERGLOW_PASSIVE_TOKEN" ] || [ -n "$AFTERGLOW_AGENT_CLAIM_KEY" ]; then
  echo "LEAKED_SECRET" >&2
  exit 9
fi
echo '{"success":true,"output":{"running":true}}'
`
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AFTERGLOW_AGENT_TOKEN", "agag_secret")
	t.Setenv("AFTERGLOW_PASSIVE_TOKEN", "agpt_secret")
	t.Setenv("AFTERGLOW_AGENT_CLAIM_KEY", "AGCK1-secret")

	c := &Client{Runner: &ExecRunner{BinPath: script, Timeout: 5 * time.Second}}
	st, err := c.Status(context.Background())
	if err != nil || !st.Running {
		t.Fatalf("expected clean sanitized env execution, got st=%+v err=%v", st, err)
	}
}
