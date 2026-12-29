package engine

import (
	"context"
	"testing"

	"github.com/afterglow-project/afterglow/internal/store"
)

func TestAnchorResultDistinguishesAbsentPartialFailedAndComplete(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	check := func(total, ok int, fail bool) {
		t.Helper()
		got, err := h.eng.SyncAnchors(ctx)
		if got.Total != total || got.Synced != ok || (err != nil) != fail {
			t.Fatalf("expected %d/%d, fail=%t; got %+v, err=%v", ok, total, fail, got, err)
		}
	}
	check(0, 0, false)
	for _, name := range []string{"one", "two"} {
		_, err := h.st.DB().ExecContext(ctx, `
    INSERT INTO anchor_peers(id,label,kind,endpoint_url,shared_secret,enabled,created_utc)
    VALUES(?,?,'VPS_WATCHDOG',?,'test-only',1,?)`, name, name, "https://"+name+".invalid", h.clk.Now().Format(store.TimeFormatUTC))
		if err != nil {
			t.Fatal(err)
		}
	}
	check(2, 2, false)
	h.anchor.latest["https://two.invalid"].StateEpoch++
	check(2, 1, false)
	h.anchor.unreachable = true
	check(2, 0, true)
	h.anchor.unreachable = false
	delete(h.anchor.latest, "https://two.invalid")
	check(2, 2, false)
	var left int
	if err := h.st.DB().QueryRow(`SELECT COUNT(*) FROM anchor_peers WHERE last_error!=''`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("stale errors: %d %v", left, err)
	}
}
