package engine

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/store"
	"github.com/google/uuid"
)

const (
	NotifyKindBark            = "BARK"
	NotifyKindWeCom           = "WECOM"
	NotifyKindFeishu          = "FEISHU"
	NotifyKindDingTalk        = "DINGTALK"
	NotifyKindServerChan      = "SERVERCHAN"
	NotifyKindPushPlus        = "PUSHPLUS"
	NotifyKindSMSVoiceWebhook = "SMS_VOICE_WEBHOOK"
	NotifyKindCustomWebhook   = "CUSTOM_WEBHOOK"

	NotifyStageAll          = "ALL"
	NotifyStageWarning      = "WARNING"
	NotifyStageGrace        = "GRACE"
	NotifyStageUrgent       = "URGENT"
	NotifyStageHealth       = "HEALTH"
	NotifyStageHealthUrgent = "HEALTH_URGENT"

	NotifyDeliveryPending        = "PENDING"
	NotifyDeliveryInFlight       = "IN_FLIGHT"
	NotifyDeliveryDelivered      = "DELIVERED"
	NotifyDeliveryFailedRetrying = "FAILED_RETRYING"
	NotifyDeliveryDeadLetter     = "DEAD_LETTER"
	NotifyDeliveryCancelled      = "CANCELLED"

	notifyLeaseDuration    = 2 * time.Minute
	maxNotifyRetryWindow   = 7 * 24 * time.Hour
	maxNotifyResponseBytes = 32768
)

var (
	ErrInvalidNotifyChannel = errors.New("engine: invalid notification channel configuration")
	ErrNotifyChannelMissing = errors.New("engine: notification channel not found")

	plainNotifyKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{6,160}$`)
	serverChan3Re    = regexp.MustCompile(`^sctp(\d+)t[A-Za-z0-9_-]+$`)
)

type NotificationChannel struct {
	ID            string          `json:"id"`
	Label         string          `json:"label"`
	Kind          string          `json:"kind"`
	StageFilter   string          `json:"stage_filter"`
	TargetMasked  string          `json:"target_masked"`
	HasSecret     bool            `json:"has_secret"`
	ExtraConfig   json.RawMessage `json:"extra_config"`
	Enabled       bool            `json:"enabled"`
	LastTestedUTC string          `json:"last_tested_utc"`
	LastStatus    string          `json:"last_status"`
	LastError     string          `json:"last_error"`
	CreatedUTC    string          `json:"created_utc"`
	UpdatedUTC    string          `json:"updated_utc"`
}

type NotificationDelivery struct {
	ID             string `json:"id"`
	StateEpoch     int64  `json:"state_epoch"`
	Stage          string `json:"stage"`
	ChannelID      string `json:"channel_id"`
	ChannelLabel   string `json:"channel_label,omitempty"`
	Kind           string `json:"kind"`
	Title          string `json:"title"`
	Priority       string `json:"priority"`
	Status         string `json:"status"`
	AttemptCount   int64  `json:"attempt_count"`
	NextRetryUTC   string `json:"next_retry_utc"`
	DeliveredUTC   string `json:"delivered_utc"`
	LastHTTPStatus int    `json:"last_http_status"`
	LastError      string `json:"last_error"`
	CreatedUTC     string `json:"created_utc"`
	UpdatedUTC     string `json:"updated_utc"`
}

type NotificationMessage struct {
	DeliveryID  string
	ChannelID   string
	Kind        string
	Stage       string
	Priority    string
	EndpointURL string
	SecretToken string
	ExtraConfig map[string]any
	Title       string
	Body        string
	Timestamp   int64
}

type NotificationResult struct {
	HTTPStatus int
	Message    string
}

type NotificationDispatcher interface {
	Send(ctx context.Context, msg NotificationMessage) (*NotificationResult, error)
}

func newSSRFSafeHTTPClient(allowInsecure bool, timeout time.Duration) *http.Client {
	baseDialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ipAddr := range ips {
				if isAlwaysBlockedMetadataIP(ipAddr.IP) {
					return nil, fmt.Errorf("outbound request blocked metadata/link-local IP %s", ipAddr.IP.String())
				}
				if !allowInsecure && IsNonPublicIP(ipAddr.IP) {
					return nil, fmt.Errorf("outbound request blocked non-public IP %s", ipAddr.IP.String())
				}
			}
			var lastErr error
			for _, ipAddr := range ips {
				conn, err := baseDialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = fmt.Errorf("could not resolve host %s", host)
			}
			return nil, lastErr
		},
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type HTTPNotificationDispatcher struct {
	Client        *http.Client
	AllowInsecure bool
}

func NewHTTPNotificationDispatcher(allowInsecure bool) *HTTPNotificationDispatcher {
	return &HTTPNotificationDispatcher{
		Client:        newSSRFSafeHTTPClient(allowInsecure, 12*time.Second),
		AllowInsecure: allowInsecure,
	}
}

func NormalizeNotifyKind(raw string) (string, bool) {
	k := strings.ToUpper(strings.TrimSpace(raw))
	switch k {
	case NotifyKindBark, NotifyKindWeCom, NotifyKindFeishu, NotifyKindDingTalk,
		NotifyKindServerChan, NotifyKindPushPlus, NotifyKindSMSVoiceWebhook, NotifyKindCustomWebhook:
		return k, true
	default:
		return "", false
	}
}

func NormalizeNotifyStageFilter(raw string) (string, bool) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return NotifyStageAll, true
	}
	switch s {
	case NotifyStageAll, NotifyStageWarning, NotifyStageGrace, NotifyStageUrgent:
		return s, true
	default:
		return "", false
	}
}

// MaskNotificationTarget masks stored endpoint URLs and tokens strictly without leaking URL suffix keys.
func MaskNotificationTarget(kind, endpointURL, secretToken string) string {
	val := strings.TrimSpace(endpointURL)
	if val == "" {
		val = strings.TrimSpace(secretToken)
	}
	if val == "" {
		return ""
	}
	if strings.HasPrefix(val, "https://") || strings.HasPrefix(val, "http://") {
		u, err := url.Parse(val)
		if err == nil && u.Hostname() != "" {
			return fmt.Sprintf("%s://%s/***", u.Scheme, u.Hostname())
		}
		return "https://***"
	}
	if len(val) <= 12 {
		return "***"
	}
	return val[:2] + "***" + val[len(val)-2:]
}

func validateNotifyChannelInputs(kind, endpointURL, secretToken string, allowInsecure bool) error {
	ep := strings.TrimSpace(endpointURL)
	sec := strings.TrimSpace(secretToken)
	switch kind {
	case NotifyKindBark:
		// Accept either a bare Bark device key (in endpoint_url or secret_token) or a full HTTPS Bark URL.
		target := ep
		if target == "" {
			target = sec
		}
		if target == "" {
			return fmt.Errorf("%w: Bark 需要提供设备 Key 或完整 HTTPS 地址", ErrInvalidNotifyChannel)
		}
		if plainNotifyKeyRe.MatchString(target) {
			return nil
		}
		return ValidateWebhookURL(target, allowInsecure)

	case NotifyKindServerChan, NotifyKindPushPlus:
		tok := sec
		if tok == "" {
			tok = ep
		}
		if tok == "" {
			return fmt.Errorf("%w: %s 需要提供有效的 Token / SendKey", ErrInvalidNotifyChannel, kind)
		}
		if ep != "" && (strings.HasPrefix(ep, "http://") || strings.HasPrefix(ep, "https://")) {
			return ValidateWebhookURL(ep, allowInsecure)
		}
		if len(tok) < 6 || len(tok) > 160 || strings.ContainsAny(tok, " \t\r\n") {
			return fmt.Errorf("%w: Token / SendKey 格式无效", ErrInvalidNotifyChannel)
		}
		return nil

	case NotifyKindWeCom, NotifyKindFeishu, NotifyKindDingTalk:
		// Accept either full webhook URL in endpoint_url OR bare robot key/token in endpoint_url.
		if ep == "" {
			return fmt.Errorf("%w: %s 需要提供 Webhook 地址或机器人 Key/Token", ErrInvalidNotifyChannel, kind)
		}
		if plainNotifyKeyRe.MatchString(ep) {
			return nil
		}
		return ValidateWebhookURL(ep, allowInsecure)

	case NotifyKindSMSVoiceWebhook, NotifyKindCustomWebhook:
		if ep == "" {
			return fmt.Errorf("%w: Webhook 通道必须提供目标 URL", ErrInvalidNotifyChannel)
		}
		return ValidateWebhookURL(ep, allowInsecure)

	default:
		return ErrInvalidNotifyChannel
	}
}

// buildNotificationRequest constructs the exact vendor URL, JSON payload, headers, and response checker.
func (d *HTTPNotificationDispatcher) buildNotificationRequest(msg NotificationMessage) (targetURL string, payload []byte, headers map[string]string, err error) {
	cleanTitle := TruncateUTF8Bytes(strings.TrimSpace(msg.Title), 140)
	if cleanTitle == "" {
		cleanTitle = "[Afterglow] 存活确认提醒"
	}
	cleanBody := TruncateUTF8Bytes(strings.TrimSpace(msg.Body), 1800)
	headers = map[string]string{
		"Content-Type": "application/json; charset=utf-8",
		"User-Agent":   "Afterglow-Notifier/0.3",
	}
	ep := strings.TrimSpace(msg.EndpointURL)
	sec := strings.TrimSpace(msg.SecretToken)

	switch msg.Kind {
	case NotifyKindBark:
		raw := ep
		if raw == "" {
			raw = sec
		}
		if plainNotifyKeyRe.MatchString(raw) {
			targetURL = "https://api.day.app/" + url.PathEscape(raw)
		} else {
			targetURL = strings.TrimRight(raw, "/")
		}
		level := "timeSensitive"
		if msg.Priority == "URGENT" || msg.Stage == NotifyStageUrgent || msg.Stage == NotifyStageGrace {
			level = "critical"
		}
		bodyMap := map[string]any{
			"title": cleanTitle,
			"body":  cleanBody,
			"group": "Afterglow",
			"level": level,
		}
		if sound, ok := msg.ExtraConfig["sound"].(string); ok && strings.TrimSpace(sound) != "" {
			bodyMap["sound"] = strings.TrimSpace(sound)
		}
		payload, _ = json.Marshal(bodyMap)

	case NotifyKindWeCom:
		if plainNotifyKeyRe.MatchString(ep) {
			targetURL = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=" + url.QueryEscape(ep)
		} else {
			targetURL = ep
		}
		payload, _ = json.Marshal(map[string]any{
			"msgtype": "text",
			"text": map[string]any{
				"content": cleanTitle + "\n" + cleanBody,
			},
		})

	case NotifyKindFeishu:
		if plainNotifyKeyRe.MatchString(ep) {
			targetURL = "https://open.feishu.cn/open-apis/bot/v2/hook/" + url.PathEscape(ep)
		} else {
			targetURL = ep
		}
		bodyMap := map[string]any{
			"msg_type": "text",
			"content": map[string]any{
				"text": cleanTitle + "\n" + cleanBody,
			},
		}
		if sec != "" {
			ts := fmt.Sprintf("%d", msg.Timestamp)
			strToSign := ts + "\n" + sec
			mac := hmac.New(sha256.New, []byte(strToSign))
			bodyMap["timestamp"] = ts
			bodyMap["sign"] = base64.StdEncoding.EncodeToString(mac.Sum(nil))
		}
		payload, _ = json.Marshal(bodyMap)

	case NotifyKindDingTalk:
		if plainNotifyKeyRe.MatchString(ep) {
			targetURL = "https://oapi.dingtalk.com/robot/send?access_token=" + url.QueryEscape(ep)
		} else {
			targetURL = ep
		}
		if sec != "" {
			tsMs := fmt.Sprintf("%d", msg.Timestamp*1000)
			strToSign := tsMs + "\n" + sec
			mac := hmac.New(sha256.New, []byte(sec))
			mac.Write([]byte(strToSign))
			sign := url.QueryEscape(base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			sep := "?"
			if strings.Contains(targetURL, "?") {
				sep = "&"
			}
			targetURL = fmt.Sprintf("%s%stimestamp=%s&sign=%s", targetURL, sep, tsMs, sign)
		}
		payload, _ = json.Marshal(map[string]any{
			"msgtype": "text",
			"text": map[string]any{
				"content": cleanTitle + "\n" + cleanBody,
			},
		})

	case NotifyKindServerChan:
		sendKey := sec
		if sendKey == "" {
			sendKey = ep
		}
		if ep != "" && (strings.HasPrefix(ep, "http://") || strings.HasPrefix(ep, "https://")) {
			targetURL = ep
		} else if m := serverChan3Re.FindStringSubmatch(sendKey); len(m) == 2 {
			// ServerChan³ format from daybyday: sctp{uid}t... -> https://{uid}.push.ft07.com/send/{sendkey}.send
			targetURL = fmt.Sprintf("https://%s.push.ft07.com/send/%s.send", m[1], url.PathEscape(sendKey))
		} else {
			targetURL = fmt.Sprintf("https://sctapi.ftqq.com/%s.send", url.PathEscape(sendKey))
		}
		payload, _ = json.Marshal(map[string]any{
			"title": cleanTitle,
			"desp":  cleanBody,
		})

	case NotifyKindPushPlus:
		tok := sec
		if tok == "" {
			tok = ep
		}
		if ep != "" && (strings.HasPrefix(ep, "http://") || strings.HasPrefix(ep, "https://")) {
			targetURL = ep
		} else {
			targetURL = "https://www.pushplus.plus/send"
		}
		bodyMap := map[string]any{
			"token":    tok,
			"title":    cleanTitle,
			"content":  cleanBody,
			"template": "txt",
		}
		if topic, ok := msg.ExtraConfig["topic"].(string); ok && strings.TrimSpace(topic) != "" {
			bodyMap["topic"] = strings.TrimSpace(topic)
		}
		payload, _ = json.Marshal(bodyMap)

	case NotifyKindSMSVoiceWebhook, NotifyKindCustomWebhook:
		targetURL = ep
		eventName := "NOTIFICATION_" + msg.Stage
		bodyMap := map[string]any{
			"source":       "afterglow",
			"delivery_id":  msg.DeliveryID,
			"event":        eventName,
			"channel_kind": msg.Kind,
			"stage":        msg.Stage,
			"priority":     msg.Priority,
			"title":        cleanTitle,
			"body":         cleanBody,
			"timestamp":    msg.Timestamp,
		}
		if phone, ok := msg.ExtraConfig["phone"].(string); ok && strings.TrimSpace(phone) != "" {
			bodyMap["phone"] = strings.TrimSpace(phone)
		}
		if callMode, ok := msg.ExtraConfig["call_mode"].(string); ok && strings.TrimSpace(callMode) != "" {
			bodyMap["call_mode"] = strings.TrimSpace(callMode)
		}
		payload, _ = json.Marshal(bodyMap)
		headers["X-Afterglow-Event"] = eventName
		headers["X-Afterglow-Delivery-ID"] = msg.DeliveryID
		headers["X-Afterglow-Timestamp"] = fmt.Sprintf("%d", msg.Timestamp)
		if sec != "" {
			headers["X-Afterglow-Signature-256"] = SignWebhookPayload(sec, msg.Timestamp, payload)
		}

	default:
		return "", nil, nil, ErrInvalidNotifyChannel
	}

	if err := ValidateWebhookURL(targetURL, d.AllowInsecure); err != nil {
		return "", nil, nil, err
	}
	return targetURL, payload, headers, nil
}

func (d *HTTPNotificationDispatcher) Send(ctx context.Context, msg NotificationMessage) (*NotificationResult, error) {
	targetURL, payload, headers, err := d.buildNotificationRequest(msg)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := d.Client.Do(req)
	if err != nil {
		return nil, sanitizeOutboundHTTPError(err)
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, maxNotifyResponseBytes))
	res := &NotificationResult{HTTPStatus: resp.StatusCode}

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return res, fmt.Errorf("出于安全防护，通知目标不支持 HTTP 重定向（%d）", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return res, fmt.Errorf("通知通道返回 HTTP %d", resp.StatusCode)
	}

	// Strict vendor-specific JSON response validation: reject empty/non-JSON/missing-code HTTP 200
	// so captive portals or misconfigured proxies can NEVER falsely advance stage_notified_utc!
	var parsed map[string]any
	unmarshalErr := json.Unmarshal(rawResp, &parsed)
	switch msg.Kind {
	case NotifyKindBark:
		if unmarshalErr != nil || parsed == nil {
			return res, errors.New("Bark 返回非 JSON 响应")
		}
		code, ok := jsonInt(parsed["code"])
		if !ok || code != 200 {
			return res, fmt.Errorf("Bark 返回异常 code=%v", parsed["code"])
		}
		res.Message = "Bark 已受理测试消息"
	case NotifyKindPushPlus:
		if unmarshalErr != nil || parsed == nil {
			return res, errors.New("PushPlus 返回非 JSON 响应")
		}
		code, ok := jsonInt(parsed["code"])
		if !ok || code != 200 {
			return res, fmt.Errorf("PushPlus 发送失败 code=%v", parsed["code"])
		}
		res.Message = "PushPlus 已受理测试消息"
	case NotifyKindServerChan:
		if unmarshalErr != nil || parsed == nil {
			return res, errors.New("Server酱返回非 JSON 响应")
		}
		code, ok := jsonInt(parsed["code"])
		if !ok || code != 0 {
			return res, fmt.Errorf("Server酱发送失败 code=%v", parsed["code"])
		}
		res.Message = "Server酱已受理测试消息"
	case NotifyKindWeCom, NotifyKindDingTalk:
		if unmarshalErr != nil || parsed == nil {
			return res, errors.New("群机器人返回非 JSON 响应")
		}
		errcode, ok := jsonInt(parsed["errcode"])
		if !ok || errcode != 0 {
			return res, fmt.Errorf("群机器人拒绝推送 errcode=%v", parsed["errcode"])
		}
		res.Message = "群机器人已受理测试消息"
	case NotifyKindFeishu:
		if unmarshalErr != nil || parsed == nil {
			return res, errors.New("飞书机器人返回非 JSON 响应")
		}
		code, hasCode := jsonInt(parsed["code"])
		stCode, hasStatusCode := jsonInt(parsed["StatusCode"])
		if (!hasCode && !hasStatusCode) || (hasCode && code != 0) || (hasStatusCode && stCode != 0) {
			return res, fmt.Errorf("飞书机器人拒绝推送 code=%v status=%v", parsed["code"], parsed["StatusCode"])
		}
		res.Message = "飞书已受理测试消息"
	default:
		res.Message = "Webhook 已受理测试消息"
	}
	return res, nil
}

// sanitizeOutboundHTTPError strips full target URLs (which may embed Bark keys, WeCom/DingTalk tokens,
// or ServerChan SendKeys) from *url.Error before persisting to SQLite or returning in API responses.
func sanitizeOutboundHTTPError(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return fmt.Errorf("请求外部服务失败: %s", ue.Err.Error())
	}
	return errors.New("请求外部服务失败")
}

func jsonInt(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	default:
		return 0, false
	}
}

func (e *Engine) SetNotificationDispatcher(d NotificationDispatcher) {
	if d != nil {
		e.notifier = d
	}
}

type CreateNotifyChannelParams struct {
	Label         string
	Kind          string
	StageFilter   string
	EndpointURL   string
	SecretToken   string
	ExtraConfig   map[string]any
	Enabled       bool
	AllowInsecure bool
}

type UpdateNotifyChannelParams struct {
	Label         *string
	StageFilter   *string
	EndpointURL   *string
	SecretToken   *string
	ExtraConfig   map[string]any
	Enabled       *bool
	AllowInsecure bool
}

func (e *Engine) CreateNotificationChannel(ctx context.Context, p CreateNotifyChannelParams, actorID string) (*NotificationChannel, error) {
	label := TruncateUTF8Bytes(strings.TrimSpace(p.Label), 120)
	kind, ok := NormalizeNotifyKind(p.Kind)
	if !ok || label == "" {
		return nil, ErrInvalidNotifyChannel
	}
	stageFilter, ok := NormalizeNotifyStageFilter(p.StageFilter)
	if !ok {
		return nil, ErrInvalidNotifyChannel
	}
	ep := strings.TrimSpace(p.EndpointURL)
	sec := strings.TrimSpace(p.SecretToken)
	if err := validateNotifyChannelInputs(kind, ep, sec, p.AllowInsecure); err != nil {
		return nil, err
	}
	extraMap := p.ExtraConfig
	if extraMap == nil {
		extraMap = map[string]any{}
	}
	extraRaw, err := json.Marshal(extraMap)
	if err != nil || len(extraRaw) > 4096 {
		return nil, ErrInvalidNotifyChannel
	}

	id := uuid.NewString()
	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	enabledInt := 0
	if p.Enabled {
		enabledInt = 1
	}

	err = e.store.WithTx(ctx, func(tx *sql.Tx) error {
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO notification_channels (
				id, label, kind, stage_filter, endpoint_url, secret_token, extra_config_json,
				enabled, created_utc, updated_utc
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, id, label, kind, stageFilter, ep, sec, string(extraRaw), enabledInt, nowStr, nowStr); err != nil {
			return err
		}
		_, err = store.AppendAuditTx(ctx, tx, ps.StateEpoch, "NOTIFY_CHANNEL_CREATED", "OWNER", actorID, map[string]any{
			"channel_id":   id,
			"kind":         kind,
			"stage_filter": stageFilter,
		}, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &NotificationChannel{
		ID:           id,
		Label:        label,
		Kind:         kind,
		StageFilter:  stageFilter,
		TargetMasked: MaskNotificationTarget(kind, ep, sec),
		HasSecret:    sec != "",
		ExtraConfig:  json.RawMessage(extraRaw),
		Enabled:      p.Enabled,
		CreatedUTC:   nowStr,
		UpdatedUTC:   nowStr,
	}, nil
}

func (e *Engine) ListNotificationChannels(ctx context.Context) ([]NotificationChannel, error) {
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT id, label, kind, stage_filter, endpoint_url, secret_token, extra_config_json,
		       enabled, last_tested_utc, last_status, last_error, created_utc, updated_utc
		FROM notification_channels
		ORDER BY created_utc DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]NotificationChannel, 0)
	for rows.Next() {
		var c NotificationChannel
		var ep, sec, extra string
		var en int
		if err := rows.Scan(&c.ID, &c.Label, &c.Kind, &c.StageFilter, &ep, &sec, &extra,
			&en, &c.LastTestedUTC, &c.LastStatus, &c.LastError, &c.CreatedUTC, &c.UpdatedUTC); err != nil {
			return nil, err
		}
		c.Enabled = en != 0
		c.HasSecret = sec != ""
		c.TargetMasked = MaskNotificationTarget(c.Kind, ep, sec)
		if extra == "" {
			extra = "{}"
		}
		c.ExtraConfig = json.RawMessage(extra)
		list = append(list, c)
	}
	return list, rows.Err()
}

func (e *Engine) UpdateNotificationChannel(ctx context.Context, id string, p UpdateNotifyChannelParams, actorID string) (*NotificationChannel, error) {
	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	var out *NotificationChannel
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		var label, kind, stageFilter, ep, sec, extra, lastTested, lastStatus, lastErr, created string
		var en int
		err := tx.QueryRowContext(ctx, `
			SELECT label, kind, stage_filter, endpoint_url, secret_token, extra_config_json,
			       enabled, last_tested_utc, last_status, last_error, created_utc
			FROM notification_channels WHERE id = ?
		`, id).Scan(&label, &kind, &stageFilter, &ep, &sec, &extra, &en, &lastTested, &lastStatus, &lastErr, &created)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotifyChannelMissing
		}
		if err != nil {
			return err
		}
		if p.Label != nil && strings.TrimSpace(*p.Label) != "" {
			label = TruncateUTF8Bytes(strings.TrimSpace(*p.Label), 120)
		}
		if p.StageFilter != nil {
			sf, ok := NormalizeNotifyStageFilter(*p.StageFilter)
			if !ok {
				return ErrInvalidNotifyChannel
			}
			stageFilter = sf
		}
		configChanged := false
		if p.EndpointURL != nil && strings.TrimSpace(*p.EndpointURL) != ep {
			ep = strings.TrimSpace(*p.EndpointURL)
			configChanged = true
		}
		if p.SecretToken != nil && strings.TrimSpace(*p.SecretToken) != sec {
			sec = strings.TrimSpace(*p.SecretToken)
			configChanged = true
		}
		if p.ExtraConfig != nil {
			raw, mErr := json.Marshal(p.ExtraConfig)
			if mErr != nil || len(raw) > 4096 {
				return ErrInvalidNotifyChannel
			}
			if string(raw) != extra {
				extra = string(raw)
				configChanged = true
			}
		}
		if p.Enabled != nil {
			newEn := 0
			if *p.Enabled {
				newEn = 1
			}
			if newEn != en {
				en = newEn
				configChanged = true
			}
		}
		if err := validateNotifyChannelInputs(kind, ep, sec, p.AllowInsecure); err != nil {
			return err
		}
		if configChanged {
			lastTested, lastStatus, lastErr = "", "", ""
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE notification_channels
			SET label = ?, stage_filter = ?, endpoint_url = ?, secret_token = ?, extra_config_json = ?,
			    enabled = ?, last_tested_utc = ?, last_status = ?, last_error = ?, updated_utc = ?
			WHERE id = ?
		`, label, stageFilter, ep, sec, extra, en, lastTested, lastStatus, lastErr, nowStr, id); err != nil {
			return err
		}
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := store.AppendAuditTx(ctx, tx, ps.StateEpoch, "NOTIFY_CHANNEL_UPDATED", "OWNER", actorID, map[string]any{
			"channel_id": id,
			"enabled":    en != 0,
		}, now); err != nil {
			return err
		}
		out = &NotificationChannel{
			ID:            id,
			Label:         label,
			Kind:          kind,
			StageFilter:   stageFilter,
			TargetMasked:  MaskNotificationTarget(kind, ep, sec),
			HasSecret:     sec != "",
			ExtraConfig:   json.RawMessage(extra),
			Enabled:       en != 0,
			LastTestedUTC: lastTested,
			LastStatus:    lastStatus,
			LastError:     lastErr,
			CreatedUTC:    created,
			UpdatedUTC:    nowStr,
		}
		return nil
	})
	return out, err
}

func (e *Engine) DeleteNotificationChannel(ctx context.Context, id, actorID string) error {
	now := e.clock.Now().UTC()
	return e.store.WithTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM notification_channels WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff == 0 {
			return ErrNotifyChannelMissing
		}
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		_, err = store.AppendAuditTx(ctx, tx, ps.StateEpoch, "NOTIFY_CHANNEL_DELETED", "OWNER", actorID, map[string]any{
			"channel_id": id,
		}, now)
		return err
	})
}

// TestNotificationChannel sends an immediate live verification ping outside any SQLite transaction
// and records last_tested_utc / last_status so the evidence strength indicator reflects real reachability.
func (e *Engine) TestNotificationChannel(ctx context.Context, id, actorID string) (*NotificationResult, error) {
	var label, kind, ep, sec, extra string
	var enabled int
	err := e.store.DB().QueryRowContext(ctx, `
		SELECT label, kind, endpoint_url, secret_token, extra_config_json, enabled
		FROM notification_channels WHERE id = ?
	`, id).Scan(&label, &kind, &ep, &sec, &extra, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotifyChannelMissing
	}
	if err != nil {
		return nil, err
	}
	extraMap := map[string]any{}
	_ = json.Unmarshal([]byte(extra), &extraMap)

	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	res, sendErr := e.notifier.Send(ctx, NotificationMessage{
		DeliveryID:  "test-" + uuid.NewString(),
		ChannelID:   id,
		Kind:        kind,
		Stage:       "TEST",
		Priority:    "NORMAL",
		EndpointURL: ep,
		SecretToken: sec,
		ExtraConfig: extraMap,
		Title:       fmt.Sprintf("[AfterGlow 提醒测试] %s", label),
		Body:        fmt.Sprintf("这是你在 AfterGlow 发起的测试提醒（%s）。收到后请确认设备通知已开启。此次测试不会改变报平安时间。", nowStr),
		Timestamp:   now.Unix(),
	})

	return res, e.recordEndpointTest(ctx, actorID, testedEndpoint{
		id: id, kind: kind, endpoint: ep, secret: sec, config: extra, enabled: enabled,
	}, sendErr)
}

func (e *Engine) ListNotificationDeliveries(ctx context.Context, limit int) ([]NotificationDelivery, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT d.id, d.state_epoch, d.stage, d.channel_id, COALESCE(c.label, ''), d.kind,
		       d.title, d.priority, d.status, d.attempt_count, d.next_retry_utc,
		       d.delivered_utc, d.last_http_status, d.last_error, d.created_utc, d.updated_utc
		FROM notification_deliveries d
		LEFT JOIN notification_channels c ON c.id = d.channel_id
		ORDER BY d.created_utc DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]NotificationDelivery, 0)
	for rows.Next() {
		var it NotificationDelivery
		if err := rows.Scan(&it.ID, &it.StateEpoch, &it.Stage, &it.ChannelID, &it.ChannelLabel, &it.Kind,
			&it.Title, &it.Priority, &it.Status, &it.AttemptCount, &it.NextRetryUTC,
			&it.DeliveredUTC, &it.LastHTTPStatus, &it.LastError, &it.CreatedUTC, &it.UpdatedUTC); err != nil {
			return nil, err
		}
		list = append(list, it)
	}
	return list, rows.Err()
}

func stageMatchesFilter(stage, filter string) bool {
	if filter == NotifyStageAll {
		return true
	}
	if stage == filter {
		return true
	}
	// Health alerts route to WARNING/GRACE channels without polluting stage_notified_utc countdowns.
	if stage == NotifyStageHealth && filter == NotifyStageWarning {
		return true
	}
	if stage == NotifyStageHealthUrgent && (filter == NotifyStageGrace || filter == NotifyStageUrgent) {
		return true
	}
	// GRACE channels also fire on URGENT escalations so nothing critical is ever dropped.
	if stage == NotifyStageUrgent && filter == NotifyStageGrace {
		return true
	}
	return false
}

// enqueueStageNotificationsTx queues push notifications for all enabled China notification channels matching stage.
// IMPORTANT: Never include raw quick_checkin_token secrets in third-party push notifications!
func (e *Engine) enqueueStageNotificationsTx(ctx context.Context, tx *sql.Tx, stateEpoch, notifSeq int64, stage, title, body, priority string, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, kind, stage_filter FROM notification_channels WHERE enabled = 1 ORDER BY created_utc ASC
	`)
	if err != nil {
		return err
	}
	type ch struct{ id, kind, filter string }
	var channels []ch
	for rows.Next() {
		var c ch
		if scanErr := rows.Scan(&c.id, &c.kind, &c.filter); scanErr != nil {
			rows.Close()
			return scanErr
		}
		if stageMatchesFilter(stage, c.filter) {
			channels = append(channels, c)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	nowStr := now.UTC().Format(store.TimeFormatUTC)
	for _, c := range channels {
		idemRaw := agcrypto.LenPrefix(
			[]byte("notif-v1"),
			[]byte(fmt.Sprintf("%d", stateEpoch)),
			[]byte(fmt.Sprintf("%d", notifSeq)),
			[]byte(stage),
			[]byte(c.id),
		)
		sum := sha256.Sum256(idemRaw)
		idemKey := hex.EncodeToString(sum[:])
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO notification_deliveries (
				id, idempotency_key, state_epoch, stage, channel_id, kind, title, body_text,
				priority, status, next_retry_utc, created_utc, updated_utc
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'PENDING', ?, ?, ?)
		`, uuid.NewString(), idemKey, stateEpoch, stage, c.id, c.kind, title, body, priority, nowStr, nowStr, nowStr); err != nil {
			return err
		}
	}
	return nil
}

func cancelPendingNotificationsTx(ctx context.Context, tx *sql.Tx, now time.Time) error {
	nowStr := now.UTC().Format(store.TimeFormatUTC)
	_, err := tx.ExecContext(ctx, `
		UPDATE notification_deliveries
		SET status = 'CANCELLED', lease_until_utc = '', next_retry_utc = '', last_error = 'owner confirmed safe before dispatch', updated_utc = ?
		WHERE stage NOT IN ('HEALTH','HEALTH_URGENT')
		  AND (status IN ('PENDING','FAILED_RETRYING')
		   OR (status = 'IN_FLIGHT' AND lease_until_utc <= ?))
	`, nowStr, nowStr)
	return err
}

// ProcessNotificationDeliveriesOnce claims due notification tasks with an atomic lease, dispatches outside SQLite tx,
// updates channel health, and sets pulse_state.stage_notified_utc when a WARNING or GRACE push lands.
func (e *Engine) ProcessNotificationDeliveriesOnce(ctx context.Context) (int, error) {
	if e.notifier == nil {
		return 0, nil
	}
	workerID := "nw-" + uuid.NewString()[:8]
	processed := 0

	for i := 0; i < 32; i++ {
		if ctx.Err() != nil {
			break
		}
		now := e.clock.Now().UTC()
		nowStr := now.Format(store.TimeFormatUTC)
		leaseUntil := now.Add(notifyLeaseDuration).Format(store.TimeFormatUTC)

		type claimedNotif struct {
			id, stage, channelID, kind, title, body, priority, createdUTC string
			ep, sec, extra, filter                                        string
			stateEpoch, attempts                                          int64
		}
		var claimed *claimedNotif
		skipped := false

		err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
			var row claimedNotif
			var enabled int
			err := tx.QueryRowContext(ctx, `
				SELECT d.id, d.state_epoch, d.stage, d.channel_id, d.kind, d.title, d.body_text,
				       d.priority, d.attempt_count, d.created_utc,
				       c.endpoint_url, c.secret_token, c.extra_config_json, c.enabled, c.stage_filter
				FROM notification_deliveries d
				JOIN notification_channels c ON c.id = d.channel_id
				WHERE (d.status IN ('PENDING','FAILED_RETRYING') AND d.next_retry_utc <= ?)
				   OR (d.status = 'IN_FLIGHT' AND d.lease_until_utc <= ?)
				ORDER BY d.created_utc ASC
				LIMIT 1
			`, nowStr, nowStr).Scan(
				&row.id, &row.stateEpoch, &row.stage, &row.channelID, &row.kind, &row.title, &row.body,
				&row.priority, &row.attempts, &row.createdUTC,
				&row.ep, &row.sec, &row.extra, &enabled, &row.filter,
			)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			// Check stage and routing again at dispatch. Infrastructure failures
			// are unrelated to the owner's check-in cycle.
			ps, pErr := loadPulseStateTx(ctx, tx)
			if pErr != nil {
				return pErr
			}
			reason := ""
			switch {
			case enabled == 0:
				reason = "channel disabled before dispatch"
			case !stageMatchesFilter(row.stage, row.filter):
				reason = "channel no longer subscribes to this stage"
			case row.stateEpoch < ps.StateEpoch && row.stage != NotifyStageHealth && row.stage != NotifyStageHealthUrgent:
				reason = "superseded by newer state epoch"
			}
			if reason != "" {
				if _, err = tx.ExecContext(ctx, `
					UPDATE notification_deliveries
					SET status = 'CANCELLED', lease_until_utc = '', next_retry_utc = '', last_error = ?, updated_utc = ?
					WHERE id = ?
				`, reason, nowStr, row.id); err != nil {
					return err
				}
				skipped = true
				return nil
			}
			res, err := tx.ExecContext(ctx, `
				UPDATE notification_deliveries
				SET status = 'IN_FLIGHT', worker_id = ?, lease_until_utc = ?, updated_utc = ?
				WHERE id = ? AND (status IN ('PENDING','FAILED_RETRYING') OR (status = 'IN_FLIGHT' AND lease_until_utc <= ?))
			`, workerID, leaseUntil, nowStr, row.id, nowStr)
			if err != nil {
				return err
			}
			if aff, _ := res.RowsAffected(); aff != 1 {
				return nil
			}
			claimed = &row
			return nil
		})
		if err != nil {
			return processed, err
		}
		if claimed == nil {
			if skipped {
				continue
			}
			break
		}

		extraMap := map[string]any{}
		_ = json.Unmarshal([]byte(claimed.extra), &extraMap)
		sendRes, sendErr := e.notifier.Send(ctx, NotificationMessage{
			DeliveryID:  claimed.id,
			ChannelID:   claimed.channelID,
			Kind:        claimed.kind,
			Stage:       claimed.stage,
			Priority:    claimed.priority,
			EndpointURL: claimed.ep,
			SecretToken: claimed.sec,
			ExtraConfig: extraMap,
			Title:       claimed.title,
			Body:        claimed.body,
			Timestamp:   now.Unix(),
		})
		processed++

		finishNow := e.clock.Now().UTC()
		finishStr := finishNow.Format(store.TimeFormatUTC)
		httpCode := 0
		if sendRes != nil {
			httpCode = sendRes.HTTPStatus
		}

		dbCtx, dbCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		txErr := e.store.WithTx(dbCtx, func(tx *sql.Tx) error {
			var curStatus, curWorker string
			if err := tx.QueryRowContext(dbCtx, `SELECT status, worker_id FROM notification_deliveries WHERE id = ?`, claimed.id).Scan(&curStatus, &curWorker); err != nil {
				// Deleting a channel also deletes its delivery rows. Retain the
				// result in the audit log without stopping unrelated deliveries.
				if errors.Is(err, sql.ErrNoRows) {
					_, err = store.AppendAuditTx(dbCtx, tx, claimed.stateEpoch, "NOTIFICATION_AFTER_CHANNEL_REMOVAL", "SYSTEM", workerID, map[string]any{
						"delivery_id": claimed.id, "channel_id": claimed.channelID, "accepted": sendErr == nil,
					}, finishNow)
				}
				return err
			}
			if curStatus != NotifyDeliveryInFlight || curWorker != workerID {
				return nil
			}

			// A late provider response belongs to the original destination, not
			// a replacement configured while the request was in flight.
			channelStatus, errMsg := "OK", ""
			if sendErr != nil {
				channelStatus, errMsg = "ERROR", TruncateUTF8Bytes(sendErr.Error(), 300)
			}
			updated, err := tx.ExecContext(dbCtx, `
				UPDATE notification_channels
				SET last_status = ?, last_error = ?, updated_utc = ?
				WHERE id = ? AND enabled = 1 AND endpoint_url = ? AND secret_token = ? AND extra_config_json = ? AND stage_filter = ?
			`, channelStatus, errMsg, finishStr, claimed.channelID, claimed.ep, claimed.sec, claimed.extra, claimed.filter)
			if err != nil {
				return err
			}
			matched, err := updated.RowsAffected()
			if err != nil {
				return err
			}

			if sendErr == nil {
				if _, err := tx.ExecContext(dbCtx, `
					UPDATE notification_deliveries
					SET status = 'DELIVERED', attempt_count = attempt_count + 1, delivered_utc = ?,
					    lease_until_utc = '', next_retry_utc = '', last_http_status = ?, last_error = '', updated_utc = ?
					WHERE id = ? AND status = 'IN_FLIGHT' AND worker_id = ?
				`, finishStr, httpCode, finishStr, claimed.id, workerID); err != nil {
					return err
				}
				// A stale receipt is still recorded, but cannot start a countdown
				// on behalf of a replacement or disabled destination.
				ps, err := loadPulseStateTx(dbCtx, tx)
				if err != nil {
					return err
				}
				if matched == 1 && ps.StateEpoch == claimed.stateEpoch && ps.StageNotifiedUTC == "" {
					if (ps.Status == StatusWarning && claimed.stage == NotifyStageWarning) ||
						(ps.Status == StatusGrace && claimed.stage == NotifyStageGrace) {
						if _, err := tx.ExecContext(dbCtx, `UPDATE pulse_state SET stage_notified_utc = ? WHERE id = 1`, finishStr); err != nil {
							return err
						}
					}
				}
				_, err = store.AppendAuditTx(dbCtx, tx, claimed.stateEpoch, "NOTIFICATION_DELIVERED", "SYSTEM", workerID, map[string]any{
					"delivery_id": claimed.id,
					"channel_id":  claimed.channelID,
					"kind":        claimed.kind,
					"stage":       claimed.stage,
					"superseded":  matched != 1 || ps.StateEpoch != claimed.stateEpoch,
				}, finishNow)
				return err
			}

			createdAt, parseErr := time.Parse(store.TimeFormatUTC, claimed.createdUTC)
			nextStatus := NotifyDeliveryFailedRetrying
			idx := int(claimed.attempts)
			if idx >= len(retryBackoffSchedule) {
				idx = len(retryBackoffSchedule) - 1
			}
			nextRetry := finishNow.Add(retryBackoffSchedule[idx]).Format(store.TimeFormatUTC)
			if parseErr == nil && finishNow.Sub(createdAt) >= maxNotifyRetryWindow {
				nextStatus = NotifyDeliveryDeadLetter
				nextRetry = ""
			}
			if _, err := tx.ExecContext(dbCtx, `
				UPDATE notification_deliveries
				SET status = ?, attempt_count = attempt_count + 1, next_retry_utc = ?, lease_until_utc = '',
				    last_http_status = ?, last_error = ?, updated_utc = ?
				WHERE id = ? AND status = 'IN_FLIGHT' AND worker_id = ?
			`, nextStatus, nextRetry, httpCode, errMsg, finishStr, claimed.id, workerID); err != nil {
				return err
			}
			_, err = store.AppendAuditTx(dbCtx, tx, claimed.stateEpoch, "NOTIFICATION_ATTEMPT_FAILED", "SYSTEM", workerID, map[string]any{
				"delivery_id": claimed.id, "channel_id": claimed.channelID, "attempt_count": claimed.attempts + 1,
				"next_status": nextStatus, "http_status": httpCode, "superseded": matched != 1,
			}, finishNow)
			return err
		})
		dbCancel()
		if txErr != nil {
			return processed, txErr
		}
	}
	return processed, nil
}
