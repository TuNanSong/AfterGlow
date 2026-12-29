package tandem

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/store"
)

const (
	minDaytimeHour = 7
	maxDaytimeHour = 22
)

type SyncState struct {
	LastSyncedActiveCheckinUTC string `json:"last_synced_active_checkin_utc"`
	CheckinReminderID          string `json:"checkin_reminder_id"`
	CheckinReminderDue         string `json:"checkin_reminder_due"`
	UrgentReminderID           string `json:"urgent_reminder_id"`
	UrgentReminderEpoch        int64  `json:"urgent_reminder_epoch"`
	UpdatedUTC                 string `json:"updated_utc"`
}

type SyncConfig struct {
	StatePath    string
	ConsoleURL   string
	ListID       string
	IntervalDays int
	LocalHour    int // Strictly clamped to daytime [07:00..22:00] so routine reminders NEVER wake the user at night
	Location     *time.Location
	DryRun       bool
}

type SyncResult struct {
	Action        string    `json:"action"` // noop | created_checkin | updated_checkin | created_urgent | dry_run
	DryRun        bool      `json:"dry_run"`
	ReminderID    string    `json:"reminder_id,omitempty"`
	DueDate       string    `json:"due_date,omitempty"`
	Title         string    `json:"title,omitempty"`
	ClearedOldID  string    `json:"cleared_old_id,omitempty"`
	DeleteWarning string    `json:"delete_warning,omitempty"`
	State         SyncState `json:"state"`
	TandemRunning bool      `json:"tandem_running"`
	Message       string    `json:"message"`
}

type ReminderSyncer struct {
	Client *Client
	Cfg    SyncConfig
	NowFn  func() time.Time
}

func NewReminderSyncer(client *Client, cfg SyncConfig) *ReminderSyncer {
	if cfg.IntervalDays <= 0 {
		cfg.IntervalDays = 15
	}
	if cfg.LocalHour < minDaytimeHour || cfg.LocalHour > maxDaytimeHour {
		cfg.LocalHour = 10
	}
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	if cfg.StatePath == "" {
		home, _ := os.UserHomeDir()
		cfg.StatePath = filepath.Join(home, ".afterglow", "companion-state.json")
	}
	return &ReminderSyncer{
		Client: client,
		Cfg:    cfg,
		NowFn:  time.Now,
	}
}

func (s *ReminderSyncer) LoadState() SyncState {
	st, _ := s.loadStateStrict()
	return st
}

func (s *ReminderSyncer) loadStateStrict() (SyncState, error) {
	var st SyncState
	raw, err := os.ReadFile(s.Cfg.StatePath)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return st, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return SyncState{}, fmt.Errorf("tandem: corrupt state file %s: %w", s.Cfg.StatePath, err)
	}
	return st, nil
}

func (s *ReminderSyncer) SaveState(st SyncState) error {
	if s.Cfg.DryRun {
		return nil
	}
	dir := filepath.Dir(s.Cfg.StatePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(dir, ".companion-state-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmpFile.Write(raw); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, s.Cfg.StatePath)
}

func (s *ReminderSyncer) acquireLock() (func(), error) {
	dir := filepath.Dir(s.Cfg.StatePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	lockPath := s.Cfg.StatePath + ".lock"
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// ComputeNextDaytimeDue computes a daytime local-time reminder due date based on lastActiveCheckin + intervalDays,
// clamped to [07:00..22:00] (default 10:00) so routine reminders never disturb nighttime sleep.
func (s *ReminderSyncer) ComputeNextDaytimeDue(lastActiveUTC string) time.Time {
	loc := s.Cfg.Location
	nowLocal := s.NowFn().In(loc)
	base := nowLocal
	if lastActiveUTC != "" {
		if parsed, err := time.Parse(store.TimeFormatUTC, lastActiveUTC); err == nil {
			base = parsed.In(loc)
		}
	}
	target := base.AddDate(0, 0, s.Cfg.IntervalDays)
	due := time.Date(target.Year(), target.Month(), target.Day(), s.Cfg.LocalHour, 0, 0, 0, loc)
	if !due.After(nowLocal.Add(5 * time.Minute)) {
		todaySlot := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), s.Cfg.LocalHour, 0, 0, 0, loc)
		if todaySlot.After(nowLocal.Add(5 * time.Minute)) {
			due = todaySlot
		} else {
			tomorrow := nowLocal.AddDate(0, 0, 1)
			due = time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), s.Cfg.LocalHour, 0, 0, 0, loc)
		}
	}
	return due
}

// Sync aligns Apple Reminders via Tandem with the current Afterglow life-pulse state under a file lock.
// Always creates the new reminder & persists state BEFORE deleting superseded reminders so crashes never leave 0 reminders.
func (s *ReminderSyncer) Sync(ctx context.Context, pulse *engine.AgentPulseView) (*SyncResult, error) {
	if pulse == nil {
		return nil, fmt.Errorf("tandem: pulse view is nil")
	}
	if !s.Cfg.DryRun {
		unlock, err := s.acquireLock()
		if err != nil {
			return nil, fmt.Errorf("tandem: acquire state lock: %w", err)
		}
		defer unlock()
	}

	st, stateErr := s.loadStateStrict()
	if stateErr != nil {
		// Quarantine corrupted state instead of silently looping forever
		st = SyncState{}
	}
	now := s.NowFn().UTC()
	nowStr := now.Format(store.TimeFormatUTC)

	tandemRunning := false
	if s.Client != nil {
		if statusInfo, err := s.Client.Status(ctx); err == nil {
			tandemRunning = statusInfo.Running
		}
	}

	// Non-ACTIVE alert stages: create a single high-priority urgent reminder per state_epoch
	switch pulse.Status {
	case engine.StatusWarning, engine.StatusGrace, engine.StatusVerification, engine.StatusObjectionWindow, engine.StatusPausedAnomaly:
		if st.UrgentReminderEpoch == pulse.StateEpoch && st.UrgentReminderID != "" {
			exists := true
			if s.Client != nil && tandemRunning && !s.Cfg.DryRun {
				ok, err := s.Client.ReminderExists(ctx, s.Cfg.ListID, st.UrgentReminderID)
				if err != nil {
					return nil, fmt.Errorf("tandem: verify urgent reminder existence: %w", err)
				}
				exists = ok
			}
			if exists {
				return &SyncResult{
					Action:        "noop",
					DryRun:        s.Cfg.DryRun,
					ReminderID:    st.UrgentReminderID,
					State:         st,
					TandemRunning: tandemRunning,
					Message:       fmt.Sprintf("已存在当前阶段（%s, epoch %d）的紧急提醒，无需重复创建", pulse.Status, pulse.StateEpoch),
				}, nil
			}
		}
		due := s.NowFn().In(s.Cfg.Location).Add(15 * time.Minute).Truncate(time.Second)
		dueStr := due.Format(time.RFC3339)
		title := fmt.Sprintf("【紧急】Afterglow 进入 %s，请立即确认安全签到", pulse.Status)
		notes := fmt.Sprintf(
			"[AfterglowTag:urgent-epoch-%d] Afterglow 生命脉搏当前处于 %s。如你本人安全，请立即访问控制台完成主动签到或撤回：%s",
			pulse.StateEpoch, pulse.Status, s.Cfg.ConsoleURL,
		)
		if s.Cfg.DryRun {
			return &SyncResult{
				Action:        "dry_run",
				DryRun:        true,
				DueDate:       dueStr,
				Title:         title,
				State:         st,
				TandemRunning: tandemRunning,
				Message:       "dry-run：将通过 Tandem 创建高优先级紧急签到提醒",
			}, nil
		}
		if s.Client == nil || !tandemRunning {
			return nil, ErrAppNotRunning
		}
		// Create new urgent reminder FIRST, save state, THEN delete old urgent reminder!
		oldUrgent := st.UrgentReminderID
		created, err := s.Client.CreateReminder(ctx, CreateReminderParams{
			Title:       title,
			DueDate:     dueStr,
			EnableAlarm: true,
			ListID:      s.Cfg.ListID,
			Notes:       notes,
			Priority:    1,
		})
		if err != nil {
			return nil, err
		}
		st.UrgentReminderID = created.ID
		st.UrgentReminderEpoch = pulse.StateEpoch
		st.UpdatedUTC = nowStr
		if err := s.SaveState(st); err != nil {
			return nil, err
		}
		delWarn := ""
		if oldUrgent != "" && oldUrgent != created.ID {
			if err := s.Client.DeleteReminder(ctx, oldUrgent, "Superseded by newer Afterglow stage alert"); err != nil {
				delWarn = err.Error()
			}
		}
		return &SyncResult{
			Action:        "created_urgent",
			ReminderID:    created.ID,
			DueDate:       dueStr,
			Title:         title,
			ClearedOldID:  oldUrgent,
			DeleteWarning: delWarn,
			State:         st,
			TandemRunning: tandemRunning,
			Message:       "已通过 Tandem 写入紧急阶段签到提醒",
		}, nil

	case engine.StatusReleasing, engine.StatusReleaseSubmitted, engine.StatusUninitialized:
		return &SyncResult{
			Action:        "noop",
			DryRun:        s.Cfg.DryRun,
			State:         st,
			TandemRunning: tandemRunning,
			Message:       fmt.Sprintf("当前状态为 %s，无需创建日常签到提醒", pulse.Status),
		}, nil
	}

	// ACTIVE state: ensure exactly one rolling check-in reminder exists for LastActiveCheckinUTC
	due := s.ComputeNextDaytimeDue(pulse.LastActiveCheckinUTC)
	dueStr := due.Format(time.RFC3339)

	if st.LastSyncedActiveCheckinUTC == pulse.LastActiveCheckinUTC &&
		st.CheckinReminderID != "" &&
		st.CheckinReminderDue == dueStr &&
		st.UrgentReminderID == "" {
		exists := true
		if s.Client != nil && tandemRunning && !s.Cfg.DryRun {
			ok, err := s.Client.ReminderExists(ctx, s.Cfg.ListID, st.CheckinReminderID)
			if err != nil {
				return nil, fmt.Errorf("tandem: verify checkin reminder existence: %w", err)
			}
			exists = ok
		}
		if exists {
			return &SyncResult{
				Action:        "noop",
				DryRun:        s.Cfg.DryRun,
				ReminderID:    st.CheckinReminderID,
				DueDate:       st.CheckinReminderDue,
				State:         st,
				TandemRunning: tandemRunning,
				Message:       "日常签到提醒已是最新，无需重复创建",
			}, nil
		}
	}

	title := fmt.Sprintf("Afterglow %d天例行生命签到提醒", s.Cfg.IntervalDays)
	notes := fmt.Sprintf(
		"[AfterglowTag:checkin-%s]\n上次主动签到：%s\n请访问 Afterglow 控制台完成一次主动签到以重置生命脉搏倒计时：%s",
		pulse.LastActiveCheckinUTC, pulse.LastActiveCheckinUTC, s.Cfg.ConsoleURL,
	)

	if s.Cfg.DryRun {
		return &SyncResult{
			Action:        "dry_run",
			DryRun:        true,
			DueDate:       dueStr,
			Title:         title,
			ClearedOldID:  st.CheckinReminderID,
			State:         st,
			TandemRunning: tandemRunning,
			Message:       fmt.Sprintf("dry-run：将通过 Tandem 创建 %s 到期的例行签到提醒", dueStr),
		}, nil
	}
	if s.Client == nil || !tandemRunning {
		return nil, ErrAppNotRunning
	}

	// Create-before-delete: guarantee the user always has an active reminder even if creation/network fails!
	oldUrgent := st.UrgentReminderID
	oldCheckin := st.CheckinReminderID

	created, err := s.Client.CreateReminder(ctx, CreateReminderParams{
		Title:       title,
		DueDate:     dueStr,
		EnableAlarm: true,
		ListID:      s.Cfg.ListID,
		Notes:       notes,
		Priority:    5,
	})
	if err != nil {
		return nil, err
	}

	st.LastSyncedActiveCheckinUTC = pulse.LastActiveCheckinUTC
	st.CheckinReminderID = created.ID
	st.CheckinReminderDue = dueStr
	st.UrgentReminderID = ""
	st.UrgentReminderEpoch = 0
	st.UpdatedUTC = nowStr
	if err := s.SaveState(st); err != nil {
		return nil, err
	}

	cleared := ""
	delWarn := ""
	if oldUrgent != "" && oldUrgent != created.ID {
		cleared = oldUrgent
		if err := s.Client.DeleteReminder(ctx, oldUrgent, "Owner returned to ACTIVE state"); err != nil {
			delWarn = err.Error()
		}
	}
	if oldCheckin != "" && oldCheckin != created.ID {
		if cleared == "" {
			cleared = oldCheckin
		}
		if err := s.Client.DeleteReminder(ctx, oldCheckin, "Rolling check-in reminder refreshed"); err != nil && delWarn == "" {
			delWarn = err.Error()
		}
	}

	action := "created_checkin"
	if cleared != "" {
		action = "updated_checkin"
	}
	return &SyncResult{
		Action:        action,
		ReminderID:    created.ID,
		DueDate:       dueStr,
		Title:         title,
		ClearedOldID:  cleared,
		DeleteWarning: delWarn,
		State:         st,
		TandemRunning: tandemRunning,
		Message:       fmt.Sprintf("已同步下一次签到提醒至 Apple Reminders（到期：%s）", dueStr),
	}, nil
}
