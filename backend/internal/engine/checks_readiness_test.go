package engine

import (
	"context"
	"strings"
	"testing"
)

func TestHealthNeverClaimsMissingSafetyDataReady(t *testing.T) {
	for _, tc := range []struct {
		name, setup, key, message string
	}{
		{"inconsistent witness policy", "UPDATE pulse_state SET required_witness_quorum=0, allow_no_witness_release=0 WHERE id=1", "witness_quorum", "见证人数为零"},
		{"invalid check-in timestamp", "UPDATE pulse_state SET last_active_checkin_utc='bad-timestamp' WHERE id=1", "passive_streak", "无法读取上次签到时间"},
		{"unavailable solo evidence", "ALTER TABLE passive_tokens RENAME TO missing_signal_fixture", "witness_quorum", "无法核对独居模式"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			ctx := context.Background()
			if _, err := h.eng.UpdatePolicy(ctx, PolicyUpdate{
				HeartbeatIntervalSec: 3600, WarningDurationSec: 1800,
				GraceDurationSec: 1800, ObjectionDurationSec: 1800,
				MaxPassiveStreakSec: 7200, MaxTickGapSec: 600, SoloMode: true,
			}, "owner-1"); err != nil {
				t.Fatal(err)
			}
			if _, err := h.st.DB().ExecContext(ctx, tc.setup); err != nil {
				t.Fatal(err)
			}
			report, err := h.eng.RunHealthCheck(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range report.Items {
				if item.Key != tc.key {
					continue
				}
				if report.OverallStatus != "CRITICAL" || item.Status != "FAIL" || !strings.Contains(item.Details, tc.message) {
					t.Fatalf("expected critical actionable finding, got %s %+v", report.OverallStatus, item)
				}
				return
			}
			t.Fatalf("missing health finding: %s", tc.key)
		})
	}
}
