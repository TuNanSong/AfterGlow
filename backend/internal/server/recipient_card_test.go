package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/store"
)

func TestRecipientCardAcknowledgement(t *testing.T) {
	const (
		mark   = `{"mark_card_printed":true,"expected_claim_key_id":"1111111111111111"}`
		legacy = `{"mark_card_printed":true}`
		rotate = `{"claim_key_id":"2222222222222222","wrapped_claim_key_owner_json":"new"}`
	)
	for _, tc := range []struct {
		name, body            string
		rotateFirst, conflict bool
	}{
		{"current card", mark, false, false},
		{"legacy client", legacy, false, false},
		{"stale window", mark, true, true},
		{"changed and already marked", `{"mark_card_printed":true,"expected_claim_key_id":"2222222222222222"}`, false, true},
		{"combined rotation", `{"mark_card_printed":true,"expected_claim_key_id":"1111111111111111","claim_key_id":"2222222222222222","label":"changed","wrapped_claim_key_owner_json":"new"}`, false, true},
		{"explicit null", `{"mark_card_printed":true,"expected_claim_key_id":null}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, err := store.Open(filepath.Join(t.TempDir(), "card.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			clock := NewAdjustableClock()
			srv := &Server{store: st, engine: engine.New(st, clock, nil, nil)}
			_, err = st.DB().Exec(`INSERT INTO recipients
				(id, label, email, claim_key_id, wrapped_claim_key_owner_json, created_utc, updated_utc)
				VALUES ('r', 'original', 'card@example.invalid', '1111111111111111', 'old', '', '')`)
			if err != nil {
				t.Fatal(err)
			}
			type row struct{ label, key, wrap, printed, updated string }
			read := func() row {
				t.Helper()
				var got row
				err := st.DB().QueryRow(`SELECT label, claim_key_id, wrapped_claim_key_owner_json,
					card_printed_utc, updated_utc FROM recipients WHERE id='r'`).
					Scan(&got.label, &got.key, &got.wrap, &got.printed, &got.updated)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			patch := func(body string, status int) {
				t.Helper()
				clock.Advance(time.Hour)
				req := httptest.NewRequest(http.MethodPatch, "/api/v1/recipients/r", strings.NewReader(body))
				req.SetPathValue("id", "r")
				res := httptest.NewRecorder()
				srv.handleUpdateRecipient(res, req)
				var reply apiEnvelope
				if res.Code != status || json.Unmarshal(res.Body.Bytes(), &reply) != nil {
					t.Fatalf("want HTTP %d, got %d: %s", status, res.Code, res.Body)
				}
				if status == http.StatusConflict {
					if reply.OK || reply.Error == nil || reply.Error.Code != "RECIPIENT_CARD_CHANGED" ||
						reply.Error.Message != "纸卡已更换，请刷新后重新打开" {
						t.Fatalf("unexpected conflict response: %s", res.Body)
					}
				} else if data, ok := reply.Data.(map[string]any); !reply.OK || !ok || data["updated"] != true {
					t.Fatalf("unexpected success response: %s", res.Body)
				}
			}
			if tc.conflict {
				patch(mark, http.StatusOK)
				if tc.rotateFirst {
					patch(rotate, http.StatusOK)
					if got := read(); got.key != "2222222222222222" || got.printed != "" {
						t.Fatalf("rotation did not clear the old acknowledgement: %+v", got)
					}
				}
				before := read()
				patch(tc.body, http.StatusConflict)
				if got := read(); got != before {
					t.Fatalf("conflict changed recipient: %+v -> %+v", before, got)
				}
				return
			}
			patch(tc.body, http.StatusOK)
			first := read()
			if first.printed == "" || first.printed != first.updated {
				t.Fatalf("missing first acknowledgement: %+v", first)
			}
			patch(tc.body, http.StatusOK)
			if got := read(); got != first {
				t.Fatalf("repeat acknowledgement changed recipient: %+v -> %+v", first, got)
			}
		})
	}
}
