package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/afterglow-project/afterglow/internal/agentclient"
	"github.com/afterglow-project/afterglow/internal/tandem"
)

const (
	ServerName      = "afterglow-mcp"
	ServerVersion   = "0.3.0"
	ProtocolVersion = "2024-11-05"
)

var supportedProtocolVersions = map[string]bool{
	"2024-11-05": true,
	"2025-03-26": true,
}

type Config struct {
	Client                 *agentclient.Client
	TandemClient           *tandem.Client
	StatePath              string
	ConsoleURL             string
	DefaultDays            int
	DefaultHour            int
	IncludePostMortemTools bool
}

type Server struct {
	cfg Config
}

func NewServer(cfg Config) *Server {
	if cfg.DefaultDays <= 0 {
		cfg.DefaultDays = 15
	}
	if cfg.DefaultHour < 0 || cfg.DefaultHour > 23 {
		cfg.DefaultHour = 10
	}
	return &Server{cfg: cfg}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ServeStdio reads newline-delimited JSON-RPC 2.0 MCP messages from r and writes responses to w.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	// Allow up to 40 MiB JSON-RPC frames for encrypted vault bundles.
	scanner.Buffer(make([]byte, 64*1024), 40*1024*1024)
	enc := json.NewEncoder(w)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
			})
			continue
		}
		resp := s.HandleRequest(ctx, req)
		if resp != nil {
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

func (s *Server) HandleRequest(ctx context.Context, req rpcRequest) *rpcResponse {
	// JSON-RPC 2.0: notifications carry no ID and MUST NOT receive a response.
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"
	if isNotification {
		return nil
	}

	switch req.Method {
	case "initialize":
		var initParams struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &initParams)
		pv := ProtocolVersion
		if supportedProtocolVersions[initParams.ProtocolVersion] {
			pv = initParams.ProtocolVersion
		}
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": pv,
				"capabilities": map[string]any{
					"tools":     map[string]any{"listChanged": false},
					"resources": map[string]any{"subscribe": false, "listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    ServerName,
					"version": ServerVersion,
				},
			},
		}

	case "notifications/initialized":
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}

	case "ping":
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}

	case "tools/list":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": toolDefinitions(s.cfg.IncludePostMortemTools),
			},
		}

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid params"}}
		}
		result, isErr := s.callTool(ctx, params.Name, params.Arguments)
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": result},
				},
				"isError": isErr,
			},
		}

	case "resources/list":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"resources": []map[string]any{
					{
						"uri":         "afterglow://pulse/status",
						"name":        "Afterglow Life-Pulse Status",
						"description": "Current Afterglow state machine status, check-in timestamps, and recommended next check-in date.",
						"mimeType":    "application/json",
					},
				},
			},
		}

	case "resources/read":
		var params struct {
			URI string `json:"uri"`
		}
		_ = json.Unmarshal(req.Params, &params)
		if params.URI != "afterglow://pulse/status" {
			return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32002, Message: "unknown resource URI"}}
		}
		if s.cfg.Client == nil {
			return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32603, Message: "Afterglow client not configured"}}
		}
		view, err := s.cfg.Client.GetPulse(ctx)
		if err != nil {
			return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32603, Message: err.Error()}}
		}
		raw, _ := json.MarshalIndent(view, "", "  ")
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"contents": []map[string]any{
					{"uri": params.URI, "mimeType": "application/json", "text": string(raw)},
				},
			},
		}

	default:
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (s *Server) callTool(ctx context.Context, name string, rawArgs json.RawMessage) (string, bool) {
	if s.cfg.Client == nil {
		return "error: AFTERGLOW_URL and AFTERGLOW_AGENT_TOKEN must be configured", true
	}
	switch name {
	case "afterglow_pulse_status":
		view, err := s.cfg.Client.GetPulse(ctx)
		if err != nil {
			return "error: " + err.Error(), true
		}
		return marshalPretty(view), false

	case "afterglow_sync_tandem_reminder":
		var args struct {
			IntervalDays int    `json:"interval_days"`
			LocalHour    *int   `json:"local_hour"`
			ListID       string `json:"list_id"`
			DryRun       bool   `json:"dry_run"`
		}
		_ = json.Unmarshal(rawArgs, &args)
		view, err := s.cfg.Client.GetPulse(ctx)
		if err != nil {
			return "error fetching pulse: " + err.Error(), true
		}
		days := args.IntervalDays
		if days <= 0 {
			days = s.cfg.DefaultDays
		}
		hour := s.cfg.DefaultHour
		if args.LocalHour != nil {
			hour = *args.LocalHour
		}
		consoleURL := s.cfg.ConsoleURL
		if consoleURL == "" {
			consoleURL = s.cfg.Client.BaseURL
		}
		syncer := tandem.NewReminderSyncer(s.cfg.TandemClient, tandem.SyncConfig{
			StatePath:    s.cfg.StatePath,
			ConsoleURL:   consoleURL,
			ListID:       args.ListID,
			IntervalDays: days,
			LocalHour:    hour,
			Location:     time.Local,
			DryRun:       args.DryRun,
		})
		res, err := syncer.Sync(ctx, view)
		if err != nil {
			return "error syncing tandem reminder: " + err.Error(), true
		}
		return marshalPretty(res), false

	case "afterglow_poll_directives":
		if !s.cfg.IncludePostMortemTools {
			return "error: tool afterglow_poll_directives is disabled in daily mode (set AFTERGLOW_MCP_INCLUDE_POSTMORTEM=true for post-mortem executor)", true
		}
		var args struct {
			Limit int `json:"limit"`
		}
		_ = json.Unmarshal(rawArgs, &args)
		res, err := s.cfg.Client.ClaimDirectives(ctx, args.Limit)
		if err != nil {
			return "error claiming directives: " + err.Error(), true
		}
		return marshalPretty(res), false

	case "afterglow_report_directive":
		if !s.cfg.IncludePostMortemTools {
			return "error: tool afterglow_report_directive is disabled in daily mode (set AFTERGLOW_MCP_INCLUDE_POSTMORTEM=true for post-mortem executor)", true
		}
		var args struct {
			DirectiveID   string         `json:"directive_id"`
			ClaimToken    string         `json:"claim_token"`
			Status        string         `json:"status"`
			ResultSummary map[string]any `json:"result_summary"`
			Error         string         `json:"error"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || args.DirectiveID == "" || args.ClaimToken == "" {
			return "error: directive_id, claim_token, and status are required", true
		}
		updated, err := s.cfg.Client.ReportDirective(ctx, args.DirectiveID, args.ClaimToken, args.Status, args.ResultSummary, args.Error)
		if err != nil {
			return "error reporting directive: " + err.Error(), true
		}
		return marshalPretty(updated), false

	default:
		return "error: unknown tool " + name, true
	}
}

func marshalPretty(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return `{"error":"response serialization failed"}`
	}
	return string(b)
}

func toolDefinitions(includePostMortem bool) []map[string]any {
	tools := []map[string]any{
		{
			"name":        "afterglow_pulse_status",
			"description": "Query Afterglow life-pulse state machine status, check-in timestamps, next recommended check-in date, and strong re-check deadline.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "afterglow_sync_tandem_reminder",
			"description": "Synchronize a rolling check-in reminder (default every 15 days at 10:00 local time) or urgent stage alert into macOS Apple Reminders via the bundled AfterGlow Reminders helper (or Tandem CLI fallback).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"interval_days": map[string]any{"type": "integer", "description": "Days between routine check-in reminders (default 15)."},
					"local_hour":    map[string]any{"type": "integer", "description": "Local hour (0-23, default 10) to avoid nighttime alerts."},
					"list_id":       map[string]any{"type": "string", "description": "Optional Apple Reminders list ID."},
					"dry_run":       map[string]any{"type": "boolean", "description": "If true, simulate without modifying Apple Reminders."},
				},
			},
		},
	}
	if includePostMortem {
		tools = append(tools,
			map[string]any{
				"name":        "afterglow_poll_directives",
				"description": "Claim post-mortem directives authorized for this EXECUTOR agent. Always returns an empty list while the Owner is alive (only populated in RELEASING or RELEASE_SUBMITTED).",
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"limit": map[string]any{"type": "integer", "description": "Maximum directives to claim (1-20, default 5)."},
					},
				},
			},
			map[string]any{
				"name":        "afterglow_report_directive",
				"description": "Report execution progress (RUNNING with monotonic progress_seq/step to renew lease up to the 2h hard ceiling) or final outcome (SUCCEEDED/FAILED) for a claimed directive back to Afterglow's immutable audit log.",
				"inputSchema": map[string]any{
					"type":     "object",
					"required": []string{"directive_id", "claim_token", "status"},
					"properties": map[string]any{
						"directive_id":   map[string]any{"type": "string"},
						"claim_token":    map[string]any{"type": "string"},
						"status":         map[string]any{"type": "string", "enum": []string{"RUNNING", "SUCCEEDED", "FAILED"}},
						"result_summary": map[string]any{"type": "object", "description": "Redacted execution summary JSON (optional progress_seq & step for RUNNING renewals; never include plaintext secrets)."},
						"error":          map[string]any{"type": "string"},
					},
				},
			},
		)
	}
	return tools
}
