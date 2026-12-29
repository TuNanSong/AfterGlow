package engine

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEvidenceSourcesAreSortedAndDeduplicated(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	for _, source := range []string{PassiveSourceMacDaemon, PassiveSourceIOSShortcut, PassiveSourceMacDaemon, ""} {
		if _, _, err := h.eng.IssuePassiveTokenWithSource(ctx, "fixture", source, time.Hour, "owner-1"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.eng.RegisterAgent(ctx, RegisterAgentParams{Label: "fixture", Role: AgentRoleCompanion}, "owner-1"); err != nil {
		t.Fatal(err)
	}
	want := []string{"AGENT_COMPANION", PassiveSourceCustom, PassiveSourceIOSShortcut, PassiveSourceMacDaemon}
	for i := 0; i < 8; i++ {
		report, err := h.eng.ComputeEvidenceStrength(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if report.ActivePassiveTokens != 4 || !slices.Equal(report.DistinctSourceKinds, want) {
			t.Fatalf("sources=%q active=%d", report.DistinctSourceKinds, report.ActivePassiveTokens)
		}
	}
}

func TestEvidenceReadFailureDoesNotReturnPartialScore(t *testing.T) {
	// Temporary views only shadow the fixture connection. No production schema changes.
	for _, tc := range []struct{ name, table, definition, want string }{
		{"passive", "passive_tokens", "SELECT * FROM missing_fixture", "read passive"},
		{"malformed second signal", "passive_tokens", `SELECT 'CUSTOM' AS source_kind, '' AS last_used_utc, '' AS revoked_utc, '2999' AS expires_utc
			UNION ALL SELECT NULL, '', '', '2999'`, "scan passive"},
		{"interrupted after first signal", "passive_tokens", `SELECT 'CUSTOM' AS source_kind, '' AS last_used_utc, '' AS revoked_utc, '2999' AS expires_utc
			UNION ALL SELECT abs(-9223372036854775808), '', '', '2999'`, "iterate passive"},
		{"companion", "agent_endpoints", "SELECT * FROM missing_fixture", "read companion"},
		{"notification", "notification_channels", "SELECT * FROM missing_fixture", "read notification"},
		{"witness", "witnesses", "SELECT * FROM missing_fixture", "read safety barrier"},
		{"passkey", "owner_passkeys", "SELECT * FROM missing_fixture", "read safety barrier"},
		{"anchor", "anchor_peers", "SELECT * FROM missing_fixture", "read safety barrier"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			db := h.st.DB()
			db.SetMaxOpenConns(1)
			if _, err := db.ExecContext(t.Context(), "CREATE TEMP VIEW "+tc.table+" AS "+tc.definition); err != nil {
				t.Fatal(err)
			}
			report, err := h.eng.ComputeEvidenceStrength(t.Context())
			if report != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("report=%+v err=%v, want %s failure", report, err, tc.want)
			}
		})
	}
}
