package engine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSoloModeEvidenceStrengthAndNotifications(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// Switch to Solo Mode (0 witnesses) via PolicyUpdate.SoloMode
	ps, err := h.eng.UpdatePolicy(ctx, PolicyUpdate{
		HeartbeatIntervalSec: 3600,
		WarningDurationSec:   1800,
		GraceDurationSec:     1800,
		ObjectionDurationSec: 1800,
		MaxPassiveStreakSec:  7200,
		MaxTickGapSec:        600,
		SoloMode:             true,
	}, "owner-1")
	if err != nil {
		t.Fatalf("solo mode policy update failed: %v", err)
	}
	if ps.RequiredWitnessQuorum != 0 || !ps.AllowNoWitnessRelease {
		t.Fatalf("expected solo mode enabled, got quorum=%d allow=%v", ps.RequiredWitnessQuorum, ps.AllowNoWitnessRelease)
	}

	// Initially LOW evidence strength (short timers, 0 passive sources, 0 notify channels)
	ev1, err := h.eng.ComputeEvidenceStrength(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !ev1.SoloMode || ev1.Level != "LOW" {
		t.Fatalf("expected SoloMode LOW initially, got %+v", ev1)
	}

	// Health check should NOT report witness_quorum FAIL in Solo Mode (WARN when LOW, OK when >= MEDIUM)
	rep1, err := h.eng.RunHealthCheck(ctx)
	if err != nil || len(rep1.Items) < 10 {
		t.Fatalf("unexpected health report: %+v (%v)", rep1, err)
	}
	for _, it := range rep1.Items {
		if it.Key == "witness_quorum" && it.Status == "FAIL" {
			t.Fatalf("Solo Mode must not emit red FAIL on witness_quorum: %+v", it)
		}
	}

	// Add 2 distinct passive heartbeat sources & send 1 real passive heartbeat
	_, tokIOS, err := h.eng.IssuePassiveTokenWithSource(ctx, "iPhone 快捷指令", PassiveSourceIOSShortcut, 90*24*time.Hour, "owner-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.eng.IssuePassiveTokenWithSource(ctx, "MacBook 常驻", PassiveSourceMacDaemon, 90*24*time.Hour, "owner-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.PassiveCheckin(ctx, tokIOS, "127.0.0.x"); err != nil {
		t.Fatal(err)
	}

	// Start a mock China push receiver verifying Bark, Feishu HMAC, DingTalk HMAC, WeCom, ServerChan, PushPlus & Custom Webhook
	var receivedBark, receivedFeishu, receivedDing, receivedWebhook atomic.Int32
	mockPush := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/bark"):
			receivedBark.Add(1)
			_, _ = w.Write([]byte(`{"code":200,"message":"success"}`))
		case strings.HasPrefix(r.URL.Path, "/feishu"):
			var p map[string]any
			_ = json.Unmarshal(body, &p)
			if p["sign"] == nil || p["timestamp"] == nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			receivedFeishu.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"StatusCode":0}`))
		case strings.HasPrefix(r.URL.Path, "/ding"):
			if r.URL.Query().Get("sign") == "" || r.URL.Query().Get("timestamp") == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			receivedDing.Add(1)
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
		case strings.HasPrefix(r.URL.Path, "/sms"):
			if r.Header.Get("X-Afterglow-Signature-256") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			receivedWebhook.Add(1)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockPush.Close()

	// Strict SSRF check: default production dispatcher MUST reject loopback URL!
	if _, err := h.eng.CreateNotificationChannel(ctx, CreateNotifyChannelParams{
		Label: "Blocked Local", Kind: NotifyKindCustomWebhook, EndpointURL: mockPush.URL + "/sms", Enabled: true, AllowInsecure: false,
	}, "owner-1"); err == nil {
		t.Fatal("expected SSRF rejection for loopback URL when AllowInsecure=false")
	}

	h.eng.SetNotificationDispatcher(NewHTTPNotificationDispatcher(true))

	chBark, err := h.eng.CreateNotificationChannel(ctx, CreateNotifyChannelParams{
		Label: "我的 iPhone Bark", Kind: NotifyKindBark, StageFilter: NotifyStageAll,
		EndpointURL: mockPush.URL + "/bark/device123", Enabled: true, AllowInsecure: true,
	}, "owner-1")
	if err != nil {
		t.Fatal(err)
	}
	chFeishu, err := h.eng.CreateNotificationChannel(ctx, CreateNotifyChannelParams{
		Label: "飞书预警群", Kind: NotifyKindFeishu, StageFilter: NotifyStageAll,
		EndpointURL: mockPush.URL + "/feishu", SecretToken: "feishu-sec-123", Enabled: true, AllowInsecure: true,
	}, "owner-1")
	if err != nil {
		t.Fatal(err)
	}
	chDing, err := h.eng.CreateNotificationChannel(ctx, CreateNotifyChannelParams{
		Label: "钉钉冷静期", Kind: NotifyKindDingTalk, StageFilter: NotifyStageGrace,
		EndpointURL: mockPush.URL + "/ding", SecretToken: "SECding123", Enabled: true, AllowInsecure: true,
	}, "owner-1")
	if err != nil {
		t.Fatal(err)
	}
	chSMS, err := h.eng.CreateNotificationChannel(ctx, CreateNotifyChannelParams{
		Label: "紧急语音电话", Kind: NotifyKindSMSVoiceWebhook, StageFilter: NotifyStageUrgent,
		EndpointURL: mockPush.URL + "/sms", SecretToken: "sms-hmac-secret", Enabled: true, AllowInsecure: true,
	}, "owner-1")
	if err != nil {
		t.Fatal(err)
	}

	// Test delivery for all 4 channels
	for _, id := range []string{chBark.ID, chFeishu.ID, chDing.ID, chSMS.ID} {
		if _, err := h.eng.TestNotificationChannel(ctx, id, "owner-1"); err != nil {
			t.Fatalf("channel %s test failed: %v", id, err)
		}
	}
	if receivedBark.Load() != 1 || receivedFeishu.Load() != 1 || receivedDing.Load() != 1 || receivedWebhook.Load() != 1 {
		t.Fatalf("expected 1 test hit each, got bark=%d feishu=%d ding=%d sms=%d",
			receivedBark.Load(), receivedFeishu.Load(), receivedDing.Load(), receivedWebhook.Load())
	}

	// Raise total buffer >= 7 days so score hits HIGH (>= 75)
	if _, err := h.eng.UpdatePolicy(ctx, PolicyUpdate{
		HeartbeatIntervalSec: 3600,
		WarningDurationSec:   4 * 24 * 3600,
		GraceDurationSec:     3 * 24 * 3600,
		ObjectionDurationSec: 2 * 24 * 3600,
		MaxPassiveStreakSec:  14 * 24 * 3600,
		MaxTickGapSec:        600,
		SoloMode:             true,
	}, "owner-1"); err != nil {
		t.Fatal(err)
	}
	evHigh, err := h.eng.ComputeEvidenceStrength(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if evHigh.Level != "HIGH" || evHigh.Score < 75 {
		t.Fatalf("expected HIGH evidence strength (>=75), got %+v", evHigh)
	}

	// Health check witness_quorum should now be OK!
	rep2, err := h.eng.RunHealthCheck(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range rep2.Items {
		if it.Key == "witness_quorum" && it.Status != "OK" {
			t.Fatalf("expected OK witness_quorum in strong Solo Mode, got %+v", it)
		}
	}
}

func TestPublicLegacyPostAutoPublishOnReleaseAndDebugSimulate(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.setShortPolicy(t, 0) // Solo mode (0 witnesses)

	// Mock GitHub Gist, Telegraph, and Custom Webhook endpoints
	var gistHits, telegraphHits, webhookHits atomic.Int32
	mockPub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/gists":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			gistHits.Add(1)
			_, _ = w.Write([]byte(`{"html_url":"https://gist.github.com/tester/abc123"}`))
		case "/createPage":
			telegraphHits.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"result":{"url":"https://telegra.ph/Afterglow-Test-12-23"}}`))
		case "/blog-hook":
			if r.Header.Get("X-Afterglow-Signature-256") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			webhookHits.Add(1)
			_, _ = w.Write([]byte(`{"external_url":"https://blog.example.com/posts/goodbye"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockPub.Close()

	h.eng.SetPublicPublisher(NewHTTPPublicPublisher(true))

	// Create 1 SCHEDULED post and 1 DRAFT post
	post, err := h.eng.UpsertPublicPost(ctx, UpsertPublicPostParams{
		Slug:             "goodbye-friends",
		Title:            "给朋友们的一封公开信",
		ContentMarkdown:  "## 感谢相遇\n\n如果这封信公开了，说明我已离开。",
		Tags:             []string{"公开信", "纪念"},
		PublishOnRelease: true,
		Status:           PublicPostStatusScheduled,
	}, "owner-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.UpsertPublicPost(ctx, UpsertPublicPostParams{
		Slug:             "private-draft",
		Title:            "未完成草稿",
		ContentMarkdown:  "不应发布",
		PublishOnRelease: false,
		Status:           PublicPostStatusDraft,
	}, "owner-1"); err != nil {
		t.Fatal(err)
	}

	// Strictly invisible before release!
	if _, err := h.eng.GetPublishedPublicPostBySlug(ctx, post.Slug); err != ErrPublicPostNotFound {
		t.Fatalf("expected ErrPublicPostNotFound before release, got %v", err)
	}

	// Configure all 3 external publish targets
	if _, err := h.eng.CreatePublishTarget(ctx, CreatePublishTargetParams{
		Label: "GitHub Gist", Kind: PublishTargetGitHubGist, EndpointURL: mockPub.URL + "/gists",
		AccessToken: "ghp_testtoken123", Enabled: true, AllowInsecure: true,
	}, "owner-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.CreatePublishTarget(ctx, CreatePublishTargetParams{
		Label: "Telegraph", Kind: PublishTargetTelegraph, EndpointURL: mockPub.URL + "/createPage",
		AccessToken: "tg_access_token_123", Enabled: true, AllowInsecure: true,
	}, "owner-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.CreatePublishTarget(ctx, CreatePublishTargetParams{
		Label: "个人博客 Webhook", Kind: PublishTargetCustomWebhook, EndpointURL: mockPub.URL + "/blog-hook",
		AccessToken: "blog-secret-xyz", Enabled: true, AllowInsecure: true,
	}, "owner-1"); err != nil {
		t.Fatal(err)
	}

	// Dry-run debug simulation does NOT publish
	simDry, err := h.eng.SimulatePublicReleaseDebug(ctx, true, "owner-1")
	if err != nil || simDry.PublishedPostCount != 1 || simDry.ExternalJobsQueued != 3 {
		t.Fatalf("unexpected dry-run result: %+v (%v)", simDry, err)
	}
	if _, err := h.eng.GetPublishedPublicPostBySlug(ctx, post.Slug); err != ErrPublicPostNotFound {
		t.Fatalf("dry-run must not publish post, got %v", err)
	}

	// Advance state machine all the way through Solo Mode release!
	h.advanceStepByStep(t, 65*time.Minute, 5*time.Minute) // WARNING
	h.advanceStepByStep(t, 35*time.Minute, 5*time.Minute) // GRACE
	h.advanceStepByStep(t, 35*time.Minute, 5*time.Minute) // OBJECTION_WINDOW
	h.advanceStepByStep(t, 35*time.Minute, 5*time.Minute) // RELEASING -> RELEASE_SUBMITTED

	nJobs, err := h.eng.ProcessPublicPublishJobsOnce(ctx)
	if err != nil || nJobs != 3 {
		t.Fatalf("expected 3 external publish jobs processed, got %d (%v)", nJobs, err)
	}
	if gistHits.Load() != 1 || telegraphHits.Load() != 1 || webhookHits.Load() != 1 {
		t.Fatalf("expected 1 hit per target, got gist=%d tg=%d hook=%d",
			gistHits.Load(), telegraphHits.Load(), webhookHits.Load())
	}

	// Published post is now visible with all 3 external mirror URLs; draft remains 404!
	pubPost, err := h.eng.GetPublishedPublicPostBySlug(ctx, "goodbye-friends")
	if err != nil {
		t.Fatalf("expected published post, got %v", err)
	}
	if len(pubPost.ExternalURLs) != 3 {
		t.Fatalf("expected 3 external URLs, got %+v", pubPost.ExternalURLs)
	}
	if _, err := h.eng.GetPublishedPublicPostBySlug(ctx, "private-draft"); err != ErrPublicPostNotFound {
		t.Fatalf("draft post must remain unpublished, got %v", err)
	}
}

func TestNotificationStrictResponseAndErrorSanitization(t *testing.T) {
	// 1. Captive-portal / non-JSON HTTP 200 MUST be rejected for Bark/WeCom/Feishu/PushPlus/ServerChan
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/html200":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>captive portal</html>"))
		case "/emptyjson":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		case "/evilgist":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"html_url":"javascript:alert(1)"}`))
		}
	}))
	defer badSrv.Close()

	disp := NewHTTPNotificationDispatcher(true)
	for _, path := range []string{"/html200", "/emptyjson"} {
		if _, err := disp.Send(context.Background(), NotificationMessage{
			Kind: NotifyKindBark, EndpointURL: badSrv.URL + path, Title: "t", Body: "b", Timestamp: time.Now().Unix(),
		}); err == nil {
			t.Fatalf("expected Bark to reject invalid 200 response on %s", path)
		}
	}

	// 2. Network error MUST NEVER leak embedded token from URL
	secretTok := "SUPER_SECRET_BARK_TOKEN_999"
	_, err := disp.Send(context.Background(), NotificationMessage{
		Kind: NotifyKindBark, EndpointURL: "http://127.0.0.1:1/" + secretTok, Title: "t", Body: "b", Timestamp: time.Now().Unix(),
	})
	if err == nil {
		t.Fatal("expected network error")
	}
	if strings.Contains(err.Error(), secretTok) {
		t.Fatalf("outbound error leaked embedded secret token: %v", err)
	}

	// 3. Compromised publisher returning javascript: URL MUST be rejected
	pub := NewHTTPPublicPublisher(true)
	if _, err := pub.Publish(context.Background(), PublishRequest{
		TargetKind: PublishTargetGitHubGist, EndpointURL: badSrv.URL + "/evilgist", AccessToken: "ghp_x",
		Post: PublicLegacyPost{Slug: "s", Title: "t", ContentMarkdown: "m"},
	}); err == nil {
		t.Fatal("expected javascript: html_url to be rejected")
	}
}
