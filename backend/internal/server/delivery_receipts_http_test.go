package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/afterglow-project/afterglow/internal/engine"
)

func TestEndpointTestConflictAndStorageResponses(t *testing.T) {
	for _, tc := range []struct {
		cause  error
		status int
		code   string
	}{
		{engine.ErrEndpointTestChanged, http.StatusConflict, "TEST_TARGET_CHANGED"},
		{engine.ErrEndpointTestStorage, http.StatusInternalServerError, "TEST_RESULT_UNSAVED"},
	} {
		w := httptest.NewRecorder()
		if !writeEndpointTestError(w, fmt.Errorf("simulation detail: %w", tc.cause)) {
			t.Fatalf("unhandled error: %v", tc.cause)
		}
		var envelope struct {
			OK    bool `json:"ok"`
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		err := json.Unmarshal(w.Body.Bytes(), &envelope)
		if err != nil || envelope.OK || w.Code != tc.status || envelope.Error.Code != tc.code || envelope.Error.Message == "" || strings.Contains(envelope.Error.Message, "simulation detail") {
			t.Fatalf("unexpected response: %d %s", w.Code, w.Body)
		}
	}
}
