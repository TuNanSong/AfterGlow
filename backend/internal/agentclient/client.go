package agentclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/afterglow-project/afterglow/internal/engine"
)

const maxResponseBytes = 40 * 1024 * 1024 // 40 MiB to accommodate signed vault bundles

type Client struct {
	BaseURL      string
	AgentToken   string
	PassiveToken string
	HTTP         *http.Client
}

func New(baseURL, agentToken, passiveToken string) *Client {
	return &Client{
		BaseURL:      strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		AgentToken:   strings.TrimSpace(agentToken),
		PassiveToken: strings.TrimSpace(passiveToken),
		HTTP: &http.Client{
			Timeout: 20 * time.Second,
		},
	}
}

type apiEnvelope struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type APIError struct {
	HTTPStatus int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("afterglow api HTTP %d (%s): %s", e.HTTPStatus, e.Code, e.Message)
}

func (c *Client) doJSON(ctx context.Context, method, path, bearer string, reqBody any, out any) error {
	if c.BaseURL == "" {
		return fmt.Errorf("agentclient: AFTERGLOW_URL is required")
	}
	if bearer == "" {
		return fmt.Errorf("agentclient: bearer token is required for %s", path)
	}
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return err
	}
	var env apiEnvelope
	if err := json.Unmarshal(rawResp, &env); err != nil {
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("afterglow api HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawResp)))
		}
		return fmt.Errorf("agentclient: decode envelope: %w", err)
	}
	if !env.OK || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		code, msg := "HTTP_ERROR", resp.Status
		if env.Error != nil {
			code = env.Error.Code
			msg = env.Error.Message
		}
		return &APIError{HTTPStatus: resp.StatusCode, Code: code, Message: msg}
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("agentclient: decode data: %w", err)
		}
	}
	return nil
}

func (c *Client) GetPulse(ctx context.Context) (*engine.AgentPulseView, error) {
	var view engine.AgentPulseView
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/agent/pulse", c.AgentToken, nil, &view); err != nil {
		return nil, err
	}
	return &view, nil
}

func (c *Client) SendHeartbeat(ctx context.Context, metadata map[string]any) error {
	payload := map[string]any{"metadata": metadata}
	return c.doJSON(ctx, http.MethodPost, "/api/v1/agent/heartbeat", c.AgentToken, payload, nil)
}

type ClaimDirectivesResponse struct {
	PulseStatus engine.Status           `json:"pulse_status"`
	Directives  []engine.AgentDirective `json:"directives"`
}

func (c *Client) ClaimDirectives(ctx context.Context, limit int) (*ClaimDirectivesResponse, error) {
	payload := map[string]any{"limit": limit}
	var res ClaimDirectivesResponse
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/agent/directives/claim", c.AgentToken, payload, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) ReportDirective(ctx context.Context, directiveID, claimToken, status string, summary map[string]any, errMsg string) (*engine.AgentDirective, error) {
	payload := map[string]any{
		"claim_token":    claimToken,
		"status":         status,
		"result_summary": summary,
		"error":          errMsg,
	}
	var updated engine.AgentDirective
	path := "/api/v1/agent/directives/" + directiveID + "/report"
	if err := c.doJSON(ctx, http.MethodPost, path, c.AgentToken, payload, &updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

type PassiveCheckinResponse struct {
	Status       engine.Status `json:"status"`
	LastAliveUTC string        `json:"last_alive_utc"`
}

func (c *Client) PassiveCheckin(ctx context.Context) (*PassiveCheckinResponse, error) {
	if c.PassiveToken == "" {
		return nil, fmt.Errorf("agentclient: AFTERGLOW_PASSIVE_TOKEN is not configured")
	}
	var res PassiveCheckinResponse
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/pulse/passive-checkin", c.PassiveToken, nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}
