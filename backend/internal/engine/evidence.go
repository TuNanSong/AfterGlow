package engine

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/store"
	"github.com/google/uuid"
)

const (
	PassiveSourceIOSShortcut    = "IOS_SHORTCUT"
	PassiveSourceAndroidAuto    = "ANDROID_AUTO"
	PassiveSourceMacDaemon      = "MAC_DAEMON"
	PassiveSourceWindowsDaemon  = "WINDOWS_DAEMON"
	PassiveSourceGitHubActivity = "GITHUB_ACTIVITY"
	PassiveSourceRSSFeed        = "RSS_FEED"
	PassiveSourceBilibiliPublic = "BILIBILI_PUBLIC"
	PassiveSourceCustom         = "CUSTOM"
)

// NormalizePassiveSourceKind validates and normalizes a passive heartbeat source kind.
func NormalizePassiveSourceKind(raw string) (string, bool) {
	k := strings.ToUpper(strings.TrimSpace(raw))
	if k == "" {
		return PassiveSourceCustom, true
	}
	switch k {
	case PassiveSourceIOSShortcut, PassiveSourceAndroidAuto, PassiveSourceMacDaemon,
		PassiveSourceWindowsDaemon, PassiveSourceGitHubActivity, PassiveSourceRSSFeed,
		PassiveSourceBilibiliPublic, PassiveSourceCustom:
		return k, true
	default:
		return "", false
	}
}

// IssuePassiveTokenWithSource creates a revocable, expiring passive heartbeat token tagged with its source kind.
func (e *Engine) IssuePassiveTokenWithSource(ctx context.Context, label, sourceKind string, ttl time.Duration, actorID string) (tokenID, rawToken string, err error) {
	return e.IssuePassiveTokenForAgent(ctx, label, sourceKind, "", ttl, actorID)
}

func (e *Engine) IssuePassiveTokenForAgent(ctx context.Context, label, sourceKind, agentID string, ttl time.Duration, actorID string) (tokenID, rawToken string, err error) {
	label = strings.TrimSpace(label)
	agentID = strings.TrimSpace(agentID)
	normKind, ok := NormalizePassiveSourceKind(sourceKind)
	if !ok || label == "" || ttl <= 0 || ttl > 365*24*time.Hour {
		return "", "", ErrInvalidPolicyValue
	}
	rawBytes, err := agcrypto.RandomBytes(32)
	if err != nil {
		return "", "", err
	}
	rawToken = "agpt_" + agcrypto.EncodeBase64URL(rawBytes)
	tokenID = uuid.NewString()
	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	expStr := now.Add(ttl).Format(store.TimeFormatUTC)
	err = e.store.WithTx(ctx, func(tx *sql.Tx) error {
		if agentID != "" {
			var cnt int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM agent_endpoints WHERE id = ? AND status = 'ACTIVE'`, agentID).Scan(&cnt); err != nil {
				return err
			}
			if cnt == 0 {
				return store.ErrNotFound
			}
		}
		ps, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO passive_tokens (id, label, source_kind, agent_id, token_hash, expires_utc, created_utc)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`, tokenID, label, normKind, agentID, HashToken("passive", rawToken), expStr, nowStr); err != nil {
			return err
		}
		auditMeta := map[string]any{
			"token_id":    tokenID,
			"label":       label,
			"source_kind": normKind,
		}
		if agentID != "" {
			auditMeta["agent_id"] = agentID
		}
		_, err = store.AppendAuditTx(ctx, tx, ps.StateEpoch, "PASSIVE_TOKEN_ISSUED", "OWNER", actorID, auditMeta, now)
		return err
	})
	return tokenID, rawToken, err
}

type EvidenceDimension struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Score    int    `json:"score"`
	MaxScore int    `json:"max_score"`
	Status   string `json:"status"` // STRONG | MODERATE | WEAK
	Summary  string `json:"summary"`
}

type EvidenceStrengthReport struct {
	Score                  int                 `json:"score"`
	Level                  string              `json:"level"` // LOW | MEDIUM | HIGH
	LevelLabel             string              `json:"level_label"`
	Mode                   string              `json:"mode"` // SOLO | WITNESS
	SoloMode               bool                `json:"solo_mode"`
	ActivePassiveTokens    int64               `json:"active_passive_tokens"`
	DistinctSourceKinds    []string            `json:"distinct_source_kinds"`
	RecentHeartbeatCount   int64               `json:"recent_heartbeat_count"`
	EnabledNotifyChannels  int64               `json:"enabled_notify_channels"`
	VerifiedNotifyChannels int64               `json:"verified_notify_channels"`
	ActiveWitnessCount     int64               `json:"active_witness_count"`
	PasskeyCount           int64               `json:"passkey_count"`
	Dimensions             []EvidenceDimension `json:"dimensions"`
	Recommendations        []string            `json:"recommendations"`
}

// ComputeEvidenceStrength evaluates multi-source device heartbeats, China instant reachability ladder,
// and anti-false-trigger safety barriers into a clear LOW / MEDIUM / HIGH confidence score.
func (e *Engine) ComputeEvidenceStrength(ctx context.Context) (*EvidenceStrengthReport, error) {
	ps, err := e.GetPulseState(ctx)
	if err != nil {
		return nil, err
	}
	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	recentCutoff := now.Add(-14 * 24 * time.Hour).Format(store.TimeFormatUTC)

	soloMode := ps.RequiredWitnessQuorum == 0 && ps.AllowNoWitnessRelease
	mode := "WITNESS"
	if soloMode {
		mode = "SOLO"
	}

	// 1. Passive multi-source heartbeat signals (max 35 pts)
	var activePassive int64
	var recentPassive int64
	sourceSet := make(map[string]bool)
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT source_kind, last_used_utc
		FROM passive_tokens
		WHERE revoked_utc = '' AND expires_utc > ?
	`, nowStr)
	if err != nil {
		return nil, fmt.Errorf("engine: read passive evidence: %w", err)
	}
	for rows.Next() {
		var sk, lastUsed string
		if scanErr := rows.Scan(&sk, &lastUsed); scanErr != nil {
			rows.Close()
			return nil, fmt.Errorf("engine: scan passive evidence: %w", scanErr)
		}
		activePassive++
		if sk == "" {
			sk = PassiveSourceCustom
		}
		sourceSet[sk] = true
		if lastUsed != "" && lastUsed >= recentCutoff {
			recentPassive++
		}
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("engine: close passive evidence: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("engine: iterate passive evidence: %w", err)
	}

	// Active Companion agents (not post-mortem EXECUTOR agents) also act as desktop/device heartbeat sources.
	var activeAgents, recentAgents int64
	if err := e.store.DB().QueryRowContext(ctx, `
		SELECT
			COUNT(1),
			COALESCE(SUM(CASE WHEN last_seen_utc != '' AND last_seen_utc >= ? THEN 1 ELSE 0 END), 0)
		FROM agent_endpoints
		WHERE role = 'COMPANION' AND status = 'ACTIVE' AND expires_utc > ?
	`, recentCutoff, nowStr).Scan(&activeAgents, &recentAgents); err != nil {
		return nil, fmt.Errorf("engine: read companion evidence: %w", err)
	}
	if activeAgents > 0 {
		sourceSet["AGENT_COMPANION"] = true
	}

	distinctSources := make([]string, 0, len(sourceSet))
	for k := range sourceSet {
		distinctSources = append(distinctSources, k)
	}
	sort.Strings(distinctSources)
	totalRecentSignals := recentPassive + recentAgents

	passiveScore := 0
	if activePassive > 0 || activeAgents > 0 {
		passiveScore += 15
	}
	if totalRecentSignals > 0 {
		passiveScore += 10
		if len(distinctSources) >= 2 {
			passiveScore += 10
		}
	}
	passiveStatus := "WEAK"
	passiveSummary := "尚未配置无感设备保活（仅靠手动签到）"
	if totalRecentSignals > 0 && passiveScore >= 25 {
		passiveStatus = "STRONG"
		passiveSummary = fmt.Sprintf("已接入 %d 类无感保活来源，近 14 天收到 %d 路活跃心跳", len(distinctSources), totalRecentSignals)
	} else if passiveScore >= 15 {
		passiveStatus = "MODERATE"
		passiveSummary = fmt.Sprintf("已配置 %d 个保活源，尚无近期真实心跳上报，请先触发一次自动保活测试", len(distinctSources))
	}

	// 2. Configured routes are not receipts. Only provider-accepted routes
	// earn delivery credit; duplicates of one kind do not add redundancy.
	var enabledCh, verifiedCh, verifiedKinds, urgentCh int64
	if err := e.store.DB().QueryRowContext(ctx, `
		SELECT
			COUNT(1),
			COUNT(CASE WHEN last_status = 'OK' THEN 1 END),
			COUNT(DISTINCT CASE WHEN last_status = 'OK' THEN kind END),
			COUNT(CASE WHEN last_status = 'OK' AND stage_filter IN ('ALL','GRACE','URGENT') THEN 1 END)
		FROM notification_channels
		WHERE enabled = 1
	`).Scan(&enabledCh, &verifiedCh, &verifiedKinds, &urgentCh); err != nil {
		return nil, fmt.Errorf("engine: read notification evidence: %w", err)
	}

	notifyScore := 0
	if enabledCh >= 1 {
		notifyScore += 5
	}
	if verifiedCh >= 1 {
		notifyScore += 14
	}
	if verifiedKinds >= 2 {
		notifyScore += 11
	}
	if urgentCh >= 1 {
		notifyScore += 5
	}
	notifyStatus := "WEAK"
	notifySummary := "未启用手机提醒"
	if verifiedCh > 0 {
		notifyStatus = "MODERATE"
		if verifiedKinds >= 2 && urgentCh > 0 {
			notifyStatus = "STRONG"
		}
		notifySummary = fmt.Sprintf("%d 条通道有成功回执，覆盖 %d 种服务", verifiedCh, verifiedKinds)
	} else if enabledCh > 0 {
		notifySummary = fmt.Sprintf("已启用 %d 条通道，暂无成功回执", enabledCh)
	}

	// 3. Anti-false-trigger barriers (max 30 pts)
	var activeWits, passkeyCnt, anchorCnt int64
	if err := e.store.DB().QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(1) FROM witnesses WHERE status = 'ACTIVE'),
			(SELECT COUNT(1) FROM owner_passkeys),
			(SELECT COUNT(1) FROM anchor_peers WHERE enabled = 1)
	`).Scan(&activeWits, &passkeyCnt, &anchorCnt); err != nil {
		return nil, fmt.Errorf("engine: read safety barrier evidence: %w", err)
	}

	bufferSec := ps.WarningDurationSec + ps.GraceDurationSec + ps.ObjectionDurationSec
	barrierScore := 0
	if bufferSec >= 7*24*3600 {
		barrierScore += 12
	} else if bufferSec >= 24*3600 {
		barrierScore += 6
	}
	if soloMode {
		// Solo mode rewards Passkey quick biometric check-in + multi-channel defense instead of penalizing 0 witnesses.
		barrierScore += 8
		if passkeyCnt > 0 {
			barrierScore += 5
		}
		if anchorCnt > 0 {
			barrierScore += 5
		}
	} else {
		if activeWits >= ps.RequiredWitnessQuorum && ps.RequiredWitnessQuorum > 0 {
			barrierScore += 12
		}
		if passkeyCnt > 0 || anchorCnt > 0 {
			barrierScore += 6
		}
	}
	if barrierScore > 30 {
		barrierScore = 30
	}
	barrierStatus := "WEAK"
	barrierSummary := "冷静期或安全屏障偏弱，建议加长预警冷静期"
	if barrierScore >= 22 {
		barrierStatus = "STRONG"
		if soloMode {
			barrierSummary = fmt.Sprintf("独居防误触屏障完备（总缓冲 %.1f 天，通行密钥 %d 把）", float64(bufferSec)/86400.0, passkeyCnt)
		} else {
			barrierSummary = fmt.Sprintf("亲友见证门禁就绪（%d/%d 位见证人，总缓冲 %.1f 天）", activeWits, ps.RequiredWitnessQuorum, float64(bufferSec)/86400.0)
		}
	} else if barrierScore >= 12 {
		barrierStatus = "MODERATE"
		if soloMode {
			barrierSummary = fmt.Sprintf("独居模式已开启（总缓冲 %.1f 天），绑定面容/指纹通行密钥可进一步提速撤回", float64(bufferSec)/86400.0)
		} else {
			barrierSummary = fmt.Sprintf("当前活跃见证人 %d 位（需要 %d 位），如独居可切换独居无见证人模式", activeWits, ps.RequiredWitnessQuorum)
		}
	}

	total := passiveScore + notifyScore + barrierScore
	level := "LOW"
	levelLabel := "低（容易误触，建议立即补强）"
	if total >= 75 {
		level = "HIGH"
		levelLabel = "高（配置较完善）"
	} else if total >= 40 {
		level = "MEDIUM"
		levelLabel = "中（基础可用，补齐双端保活与推送可达高强度）"
	}

	recs := make([]string, 0, 5)
	if enabledCh == 0 {
		recs = append(recs, "添加至少 1 条国内强提醒通道（如 Bark iOS 强通知、企业微信、飞书、钉钉或 PushPlus），避免单靠邮件漏看")
	} else if verifiedCh == 0 {
		recs = append(recs, "在「手机提醒」点「发送测试」，到接收端确认。")
	} else if urgentCh == 0 {
		recs = append(recs, "请为紧急提醒选择一条可用通道。")
	} else if verifiedKinds < 2 {
		recs = append(recs, "建议再接入并测试另一种提醒服务。")
	}
	if activePassive == 0 && activeAgents == 0 {
		recs = append(recs, "创建 1 个 iOS 快捷指令或电脑常驻保活令牌，平时充电/解锁自动续期，完全无感")
	} else if len(distinctSources) < 2 {
		recs = append(recs, "建议同时配置手机端（iOS/安卓）与电脑端两类保活信号，提高失联证据置信度")
	}
	if passkeyCnt == 0 {
		recs = append(recs, "绑定触控ID / 面容ID 通行密钥，收到预警时一键验证确认撤回")
	}
	if !soloMode && ps.RequiredWitnessQuorum > 0 && activeWits < ps.RequiredWitnessQuorum {
		recs = append(recs, "当前见证人不足阈值：若你是独居或不便找人见证，可直接在设置中一键切换为「独居无见证人模式」")
	}

	return &EvidenceStrengthReport{
		Score:                  total,
		Level:                  level,
		LevelLabel:             levelLabel,
		Mode:                   mode,
		SoloMode:               soloMode,
		ActivePassiveTokens:    activePassive,
		DistinctSourceKinds:    distinctSources,
		RecentHeartbeatCount:   totalRecentSignals,
		EnabledNotifyChannels:  enabledCh,
		VerifiedNotifyChannels: verifiedCh,
		ActiveWitnessCount:     activeWits,
		PasskeyCount:           passkeyCnt,
		Dimensions: []EvidenceDimension{
			{Key: "passive_signals", Label: "多源无感设备保活", Score: passiveScore, MaxScore: 35, Status: passiveStatus, Summary: passiveSummary},
			{Key: "notify_ladder", Label: "手机提醒", Score: notifyScore, MaxScore: 35, Status: notifyStatus, Summary: notifySummary},
			{Key: "safety_barriers", Label: "冷静期与防误触屏障", Score: barrierScore, MaxScore: 30, Status: barrierStatus, Summary: barrierSummary},
		},
		Recommendations: recs,
	}, nil
}
