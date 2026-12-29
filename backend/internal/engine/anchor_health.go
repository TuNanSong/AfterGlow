package engine

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/afterglow-project/afterglow/internal/store"
	"github.com/google/uuid"
)

type HealthProbeConfig struct {
	DBPath           string
	PublicBaseURL    string
	BackupMarkerPath string
	SMTPHost         string
	SMTPPort         string
	DebugMode        bool
}

// BumpEmergencyBundleRevisionTx atomically increments emergency_bundle_revision inside a vault mutation transaction.
func BumpEmergencyBundleRevisionTx(ctx context.Context, tx *sql.Tx) (int64, error) {
	if _, err := tx.ExecContext(ctx, `UPDATE pulse_state SET emergency_bundle_revision = emergency_bundle_revision + 1 WHERE id = 1`); err != nil {
		return 0, err
	}
	var rev int64
	if err := tx.QueryRowContext(ctx, `SELECT emergency_bundle_revision FROM pulse_state WHERE id = 1`).Scan(&rev); err != nil {
		return 0, err
	}
	return rev, nil
}

// ReconcileAnchorsOnStartup performs fail-closed anti-rollback verification against all enabled external anchors:
// - Fail-closed if enabled anchors exist while AnchorClient is nil or ALL anchors fail/return wiped state
// - Checks remote InstanceID mismatch
// - Checks remote StateEpoch > local, AuditSeq > local, EmergencyBundleRevision > local
// - Checks same (StateEpoch, AuditSeq) with DIFFERENT ChainHeadHashB64URL (fork / full-chain rewrite detection!)
func (e *Engine) ReconcileAnchorsOnStartup(ctx context.Context) (rollbackOrAnomaly bool, err error) {
	rows, err := e.store.DB().QueryContext(ctx, `
		SELECT id, label, endpoint_url, shared_secret, last_synced_epoch FROM anchor_peers WHERE enabled = 1
	`)
	if err != nil {
		return false, err
	}
	type peer struct {
		id, label, url, secret string
		lastSyncedEpoch        int64
	}
	var peers []peer
	for rows.Next() {
		var p peer
		if err := rows.Scan(&p.id, &p.label, &p.url, &p.secret, &p.lastSyncedEpoch); err != nil {
			rows.Close()
			return false, err
		}
		peers = append(peers, p)
	}
	rows.Close()
	if len(peers) == 0 {
		return false, nil
	}
	if e.anchor == nil {
		return true, e.freezeAnomalyIfNotPaused(ctx, "ANCHOR_CLIENT_UNAVAILABLE")
	}

	ps, err := e.GetPulseState(ctx)
	if err != nil {
		return false, err
	}
	var localInstanceID string
	_ = e.store.DB().QueryRowContext(ctx, `SELECT instance_id FROM owner_profile WHERE id = 1`).Scan(&localInstanceID)
	localAuditSeq, localHeadHash, err := e.store.VerifyAuditChain(ctx)
	if err != nil {
		return true, e.freezeAnomalyIfNotPaused(ctx, "AUDIT_CHAIN_CORRUPTED_ON_STARTUP")
	}

	reachableCount := 0
	for _, p := range peers {
		remote, fetchErr := e.anchor.FetchLatest(ctx, p.url, p.secret)
		if fetchErr != nil {
			_, _ = e.store.DB().ExecContext(ctx, `UPDATE anchor_peers SET last_error = ? WHERE id = ?`, fetchErr.Error(), p.id)
			continue
		}
		if remote == nil {
			if p.lastSyncedEpoch > 0 {
				// Anchor previously held a synced checkpoint but now returned empty -> suspicious reset!
				_, _ = e.store.DB().ExecContext(ctx, `UPDATE anchor_peers SET last_error = 'anchor returned empty after prior sync' WHERE id = ?`, p.id)
				continue
			}
			reachableCount++
			continue
		}
		reachableCount++
		if localInstanceID != "" && remote.InstanceID != "" && remote.InstanceID != localInstanceID {
			reason := fmt.Sprintf("ANCHOR_INSTANCE_MISMATCH:peer=%s", p.id)
			return true, e.freezeAnomalyIfNotPaused(ctx, reason)
		}
		rollback := remote.StateEpoch > ps.StateEpoch ||
			remote.AuditSeq > localAuditSeq ||
			remote.EmergencyBundleRevision > ps.EmergencyBundleRevision
		forked := remote.StateEpoch == ps.StateEpoch &&
			remote.AuditSeq == localAuditSeq &&
			remote.ChainHeadHashB64URL != "" &&
			remote.ChainHeadHashB64URL != localHeadHash
		if rollback || forked {
			kind := "SNAPSHOT_ROLLBACK_DETECTED"
			if forked && !rollback {
				kind = "AUDIT_CHAIN_FORK_DETECTED"
			}
			reason := fmt.Sprintf("%s:peer=%s(rEpoch=%d/lEpoch=%d,rSeq=%d/lSeq=%d,rRev=%d/lRev=%d)",
				kind, p.id, remote.StateEpoch, ps.StateEpoch, remote.AuditSeq, localAuditSeq,
				remote.EmergencyBundleRevision, ps.EmergencyBundleRevision)
			return true, e.freezeAnomalyIfNotPaused(ctx, reason)
		}
	}

	if reachableCount == 0 {
		anyPreviouslySynced := false
		for _, p := range peers {
			if p.lastSyncedEpoch > 0 {
				anyPreviouslySynced = true
				break
			}
		}
		if anyPreviouslySynced {
			return true, e.freezeAnomalyIfNotPaused(ctx, "ANCHOR_ALL_UNREACHABLE_ON_STARTUP")
		}
	}
	return false, nil
}

func (e *Engine) freezeAnomalyIfNotPaused(ctx context.Context, reason string) error {
	now := e.clock.Now().UTC()
	return e.store.WithTx(ctx, func(tx *sql.Tx) error {
		cur, err := loadPulseStateTx(ctx, tx)
		if err != nil {
			return err
		}
		if cur.Status == StatusPausedAnomaly || cur.Status == StatusUninitialized || cur.Status == StatusReleasing || cur.Status == StatusReleaseSubmitted {
			return nil
		}
		return e.enterAnomalyTx(ctx, tx, cur, reason, now)
	})
}

// PushAnchorCheckpoints pushes monotonic state_epoch, audit chain head, and emergency bundle revision to all enabled anchors.
func (e *Engine) PushAnchorCheckpoints(ctx context.Context) error {
	_, err := e.SyncAnchors(ctx)
	return err
}

// AnchorSyncResult counts confirmed writes from this invocation only.
type AnchorSyncResult struct {
	Total  int `json:"total"`
	Synced int `json:"succeeded"`
}

func (e *Engine) SyncAnchors(ctx context.Context) (AnchorSyncResult, error) {
	var result AnchorSyncResult
	if e.anchor == nil {
		return result, nil
	}
	var instanceID string
	if err := e.store.DB().QueryRowContext(ctx, `SELECT instance_id FROM owner_profile WHERE id = 1`).Scan(&instanceID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return result, nil
		}
		return result, err
	}
	ps, err := e.GetPulseState(ctx)
	if err != nil {
		return result, err
	}
	auditSeq, headHash, err := e.store.VerifyAuditChain(ctx)
	if err != nil {
		return result, err
	}
	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	cp := AnchorCheckpoint{
		InstanceID:              instanceID,
		StateEpoch:              ps.StateEpoch,
		Status:                  ps.Status,
		AuditSeq:                auditSeq,
		ChainHeadHashB64URL:     headHash,
		ObservedUTC:             nowStr,
		EmergencyBundleRevision: ps.EmergencyBundleRevision,
	}

	rows, err := e.store.DB().QueryContext(ctx, `SELECT id, endpoint_url, shared_secret FROM anchor_peers WHERE enabled = 1`)
	if err != nil {
		return result, err
	}
	type peer struct{ id, url, secret string }
	var peers []peer
	for rows.Next() {
		var p peer
		if err := rows.Scan(&p.id, &p.url, &p.secret); err != nil {
			rows.Close()
			return result, err
		}
		peers = append(peers, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return result, err
	}
	result.Total = len(peers)

	if len(peers) == 0 {
		return result, nil
	}
	for _, p := range peers {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if pushErr := e.anchor.PushCheckpoint(ctx, p.url, p.secret, cp); pushErr != nil {
			// Client errors can contain a private endpoint URL. Store only a safe message.
			if _, err := e.store.DB().ExecContext(ctx,
				`UPDATE anchor_peers SET last_error = ? WHERE id = ? AND last_synced_epoch <= ? AND last_synced_audit_seq <= ?`,
				"未收到节点确认，请检查地址、密钥和连接。", p.id, cp.StateEpoch, cp.AuditSeq); err != nil {
				return result, err
			}
			continue
		}
		res, err := e.store.DB().ExecContext(ctx, `
			UPDATE anchor_peers
			SET last_synced_epoch = ?, last_synced_audit_seq = ?, last_synced_revision = ?, last_sync_utc = ?, last_error = ''
			WHERE id = ? AND enabled = 1 AND last_synced_epoch <= ? AND last_synced_audit_seq <= ? AND last_synced_revision <= ?
		`, cp.StateEpoch, cp.AuditSeq, cp.EmergencyBundleRevision, nowStr, p.id, cp.StateEpoch, cp.AuditSeq, cp.EmergencyBundleRevision)
		if err != nil {
			return result, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return result, err
		}
		if n == 1 {
			result.Synced++
		}
	}
	if result.Synced == 0 {
		return result, fmt.Errorf("engine: no confirmation for %d enabled anchors", result.Total)
	}
	return result, nil
}

type HealthCheckItem struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Status  string `json:"status"` // OK | WARN | FAIL
	Details string `json:"details"`
}

type HealthReport struct {
	ID            string            `json:"id"`
	CheckedUTC    string            `json:"checked_utc"`
	OverallStatus string            `json:"overall_status"` // HEALTHY | DEGRADED | CRITICAL
	Items         []HealthCheckItem `json:"items"`
}

var ErrInvalidRenewalDate = errors.New("engine: invalid renewal date format")

type InfraRenewalMeta struct {
	DomainName        string `json:"domain_name"`
	DomainExpiresDate string `json:"domain_expires_date"` // YYYY-MM-DD
	DomainAutoRenew   bool   `json:"domain_auto_renew"`
	ServerProvider    string `json:"server_provider"`
	ServerExpiresDate string `json:"server_expires_date"` // YYYY-MM-DD
	ServerAutoRenew   bool   `json:"server_auto_renew"`
	Notes             string `json:"notes"`
	UpdatedUTC        string `json:"updated_utc"`
}

func (e *Engine) GetInfraRenewalMeta(ctx context.Context) (*InfraRenewalMeta, error) {
	var m InfraRenewalMeta
	var domAuto, srvAuto int
	err := e.store.DB().QueryRowContext(ctx, `
		SELECT domain_name, domain_expires_date, domain_auto_renew,
		       server_provider, server_expires_date, server_auto_renew, notes, updated_utc
		FROM infra_renewal_meta WHERE id = 1
	`).Scan(
		&m.DomainName, &m.DomainExpiresDate, &domAuto,
		&m.ServerProvider, &m.ServerExpiresDate, &srvAuto, &m.Notes, &m.UpdatedUTC,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return &InfraRenewalMeta{}, nil
	}
	if err != nil {
		return nil, err
	}
	m.DomainAutoRenew = domAuto != 0
	m.ServerAutoRenew = srvAuto != 0
	return &m, nil
}

func (e *Engine) SaveInfraRenewalMeta(ctx context.Context, m InfraRenewalMeta, actorID string) (*InfraRenewalMeta, error) {
	m.DomainName = TruncateUTF8Bytes(strings.TrimSpace(m.DomainName), 160)
	m.DomainExpiresDate = strings.TrimSpace(m.DomainExpiresDate)
	m.ServerProvider = TruncateUTF8Bytes(strings.TrimSpace(m.ServerProvider), 120)
	m.ServerExpiresDate = strings.TrimSpace(m.ServerExpiresDate)
	m.Notes = TruncateUTF8Bytes(strings.TrimSpace(m.Notes), 400)

	for _, rawDate := range []string{m.DomainExpiresDate, m.ServerExpiresDate} {
		if rawDate != "" {
			if _, err := time.Parse("2006-01-02", rawDate); err != nil {
				return nil, fmt.Errorf("%w: %q", ErrInvalidRenewalDate, rawDate)
			}
		}
	}

	now := e.clock.Now().UTC()
	m.UpdatedUTC = now.Format(store.TimeFormatUTC)
	domAuto := 0
	if m.DomainAutoRenew {
		domAuto = 1
	}
	srvAuto := 0
	if m.ServerAutoRenew {
		srvAuto = 1
	}
	if err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO infra_renewal_meta (
				id, domain_name, domain_expires_date, domain_auto_renew,
				server_provider, server_expires_date, server_auto_renew, notes, updated_utc
			) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				domain_name = excluded.domain_name,
				domain_expires_date = excluded.domain_expires_date,
				domain_auto_renew = excluded.domain_auto_renew,
				server_provider = excluded.server_provider,
				server_expires_date = excluded.server_expires_date,
				server_auto_renew = excluded.server_auto_renew,
				notes = excluded.notes,
				updated_utc = excluded.updated_utc
		`, m.DomainName, m.DomainExpiresDate, domAuto, m.ServerProvider, m.ServerExpiresDate, srvAuto, m.Notes, m.UpdatedUTC); err != nil {
			return err
		}
		var epoch int64
		_ = tx.QueryRowContext(ctx, `SELECT state_epoch FROM pulse_state WHERE id = 1`).Scan(&epoch)
		_, err := store.AppendAuditTx(ctx, tx, epoch, "INFRA_RENEWAL_UPDATED", "OWNER", actorID, map[string]any{
			"domain_expires_date": m.DomainExpiresDate,
			"domain_auto_renew":   m.DomainAutoRenew,
			"server_expires_date": m.ServerExpiresDate,
			"server_auto_renew":   m.ServerAutoRenew,
		}, now)
		return err
	}); err != nil {
		return nil, err
	}
	return &m, nil
}

func evaluateRenewalDeadline(label, dateStr string, autoRenew bool, now time.Time) (string, string) {
	if strings.TrimSpace(dateStr) == "" {
		return "", ""
	}
	exp, err := time.Parse("2006-01-02", strings.TrimSpace(dateStr))
	if err != nil {
		return "WARN", fmt.Sprintf("%s到期日格式无效（%s）", label, dateStr)
	}
	localNow := now.In(time.Local)
	today := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.UTC)
	days := int(exp.Sub(today).Hours() / 24)
	renewTag := "未开启自动续费"
	if autoRenew {
		renewTag = "已开自动续费"
	}
	switch {
	case days < 0:
		return "FAIL", fmt.Sprintf("%s已过期 %d 天（%s，%s），请立即核查续费避免服务失联", label, -days, dateStr, renewTag)
	case days == 0:
		if autoRenew {
			return "WARN", fmt.Sprintf("%s今日到期（%s，%s），请确认自动扣费已成功", label, dateStr, renewTag)
		}
		return "FAIL", fmt.Sprintf("%s今日到期（%s，%s），请立即续费避免服务失联", label, dateStr, renewTag)
	case days <= 7:
		if autoRenew {
			return "WARN", fmt.Sprintf("%s还有 %d 天到期（%s，%s），请确认扣款方式余额充足", label, days, dateStr, renewTag)
		}
		return "FAIL", fmt.Sprintf("%s仅剩 %d 天到期（%s，%s），请尽快续费", label, days, dateStr, renewTag)
	case days <= 30:
		if autoRenew {
			return "OK", fmt.Sprintf("%s剩余 %d 天（%s，%s，建议核对扣款余额）", label, days, dateStr, renewTag)
		}
		return "WARN", fmt.Sprintf("%s还有 %d 天到期（%s，%s），建议提前续费或开启自动续费", label, days, dateStr, renewTag)
	default:
		if !autoRenew && days <= 90 {
			return "OK", fmt.Sprintf("%s剩余 %d 天（%s，%s，建议开启自动续费或多年预付）", label, days, dateStr, renewTag)
		}
		return "OK", fmt.Sprintf("%s剩余 %d 天（%s，%s）", label, days, dateStr, renewTag)
	}
}

// RunHealthCheck executes fire-equipment-grade dependency health checks (never silently swallowing DB errors)
// and persists both the report and an audit event.
func (e *Engine) RunHealthCheck(ctx context.Context) (*HealthReport, error) {
	now := e.clock.Now().UTC()
	nowStr := now.Format(store.TimeFormatUTC)
	items := make([]HealthCheckItem, 0, 8)
	overall := "HEALTHY"
	bump := func(sev string) {
		if sev == "CRITICAL" {
			overall = "CRITICAL"
		} else if sev == "DEGRADED" && overall == "HEALTHY" {
			overall = "DEGRADED"
		}
	}

	// 1 & 2. SQLite integrity & incremental audit chain check
	// Use a dedicated read-only connection when backed by a concrete file so health checks never block quick-checkin/kill-switch on the main single SQLite connection.
	var (
		integrityErr error
		auditMaxSeq  int64
		auditErr     error
	)
	if e.healthCfg.DBPath != "" && e.healthCfg.DBPath != ":memory:" && !strings.HasPrefix(e.healthCfg.DBPath, "file:") {
		if ro, roErr := store.OpenReadOnly(e.healthCfg.DBPath); roErr == nil {
			integrityErr = ro.IntegrityCheck(ctx)
			auditMaxSeq, _, auditErr = ro.VerifyAuditChainIncremental(ctx)
			_ = ro.Close()
		} else {
			integrityErr = e.store.IntegrityCheck(ctx)
			auditMaxSeq, _, auditErr = e.store.VerifyAuditChainIncremental(ctx)
		}
	} else {
		integrityErr = e.store.IntegrityCheck(ctx)
		auditMaxSeq, _, auditErr = e.store.VerifyAuditChainIncremental(ctx)
	}

	if integrityErr != nil {
		items = append(items, HealthCheckItem{Key: "sqlite_integrity", Label: "SQLite 数据库完整性", Status: "FAIL", Details: integrityErr.Error()})
		bump("CRITICAL")
	} else {
		items = append(items, HealthCheckItem{Key: "sqlite_integrity", Label: "SQLite 数据库完整性", Status: "OK", Details: "PRAGMA integrity_check 通过"})
	}

	if auditErr != nil {
		items = append(items, HealthCheckItem{Key: "audit_chain", Label: "本地审计哈希链", Status: "FAIL", Details: auditErr.Error()})
		bump("CRITICAL")
	} else {
		items = append(items, HealthCheckItem{Key: "audit_chain", Label: "本地审计哈希链", Status: "OK", Details: fmt.Sprintf("已校验 %d 条不可变事件，序号连续完整", auditMaxSeq)})
	}

	// 3. A fresh queue entry is normal. Distinguish retries and expired leases
	// from permanent failures, including post-cancellation acceptance.
	var deadCount, sentAfterCancel, aged, expired, retrying int64
	backlogCutoff := now.Add(-15 * time.Minute).Format(store.TimeFormatUTC)
	outbox := HealthCheckItem{Key: "outbox_health", Label: "邮件队列"}
	if err := e.store.DB().QueryRowContext(ctx, `
		SELECT
			COUNT(CASE WHEN status='DEAD_LETTER' THEN 1 END),
			COUNT(CASE WHEN status='SENT_AFTER_CANCEL' THEN 1 END),
			COUNT(CASE WHEN status='PENDING' AND created_utc < ? THEN 1 END),
			COUNT(CASE WHEN status='IN_FLIGHT' AND lease_until_utc <= ? THEN 1 END),
			COUNT(CASE WHEN status='FAILED_RETRYING' THEN 1 END)
		FROM outbox_deliveries
	`, backlogCutoff, nowStr).Scan(&deadCount, &sentAfterCancel, &aged, &expired, &retrying); err != nil {
		outbox.Status, outbox.Details = "FAIL", "暂时无法读取发件记录。"
		bump("CRITICAL")
	} else if deadCount > 0 || sentAfterCancel > 0 {
		outbox.Status, outbox.Details = "FAIL", fmt.Sprintf("发送失败 %d 条，撤销时已发出 %d 条，请立即核查。", deadCount, sentAfterCancel)
		bump("CRITICAL")
	} else if aged+expired+retrying > 0 {
		outbox.Status, outbox.Details = "WARN", fmt.Sprintf("排队超 15 分钟 %d 条，发送超时 %d 条，等待重试 %d 条。请查看发件记录。", aged, expired, retrying)
		bump("DEGRADED")
	} else {
		outbox.Status, outbox.Details = "OK", "暂无积压或失败记录。"
	}
	items = append(items, outbox)

	// 4. External rollback anchor coverage & sync error check
	var anchorCount, anchorErrCount int64
	if err := e.store.DB().QueryRowContext(ctx, `
		SELECT COUNT(1), COALESCE(SUM(CASE WHEN last_error != '' THEN 1 ELSE 0 END), 0)
		FROM anchor_peers WHERE enabled = 1
	`).Scan(&anchorCount, &anchorErrCount); err != nil {
		items = append(items, HealthCheckItem{Key: "external_anchor", Label: "外部抗回滚锚点与应急镜像", Status: "FAIL", Details: err.Error()})
		bump("CRITICAL")
	} else if anchorCount == 0 {
		items = append(items, HealthCheckItem{Key: "external_anchor", Label: "外部抗回滚锚点与应急镜像", Status: "WARN", Details: "当前为单机模式，未配置独立外部锚点（无法自动检测完整快照回滚）"})
		bump("DEGRADED")
	} else if anchorErrCount > 0 {
		items = append(items, HealthCheckItem{Key: "external_anchor", Label: "外部抗回滚锚点与应急镜像", Status: "WARN", Details: fmt.Sprintf("共 %d 个锚点，其中 %d 个最近同步报错", anchorCount, anchorErrCount)})
		bump("DEGRADED")
	} else {
		items = append(items, HealthCheckItem{Key: "external_anchor", Label: "外部抗回滚锚点与应急镜像", Status: "OK", Details: fmt.Sprintf("已配置 %d 个独立外部锚点且同步正常", anchorCount)})
	}

	// 5. Active witness readiness (Solo Mode cleanly reports OK instead of red FAIL)
	ps, psErr := e.GetPulseState(ctx)
	var activeWits int64
	if err := e.store.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM witnesses WHERE status = 'ACTIVE'`).Scan(&activeWits); err != nil || psErr != nil {
		items = append(items, HealthCheckItem{Key: "witness_quorum", Label: "见证与防误触", Status: "FAIL", Details: "无法读取见证人或状态机数据"})
		bump("CRITICAL")
	} else if ps.RequiredWitnessQuorum == 0 && ps.AllowNoWitnessRelease {
		ev, evErr := e.ComputeEvidenceStrength(ctx)
		if evErr != nil || ev == nil {
			items = append(items, HealthCheckItem{Key: "witness_quorum", Label: "见证与防误触", Status: "FAIL", Details: "无法核对独居模式的防误触条件，请检查数据后重试。"})
			bump("CRITICAL")
		} else if ev.Level == "LOW" {
			items = append(items, HealthCheckItem{Key: "witness_quorum", Label: "见证与防误触", Status: "WARN", Details: fmt.Sprintf("独居模式下防误触证据较弱（%d/100），建议添加设备签到和手机提醒。", ev.Score)})
			bump("DEGRADED")
		} else {
			items = append(items, HealthCheckItem{Key: "witness_quorum", Label: "见证与防误触", Status: "OK", Details: fmt.Sprintf("独居模式，防误触评分 %d/100。", ev.Score)})
		}
	} else if ps.RequiredWitnessQuorum == 0 {
		items = append(items, HealthCheckItem{Key: "witness_quorum", Label: "见证与防误触", Status: "FAIL", Details: "见证人数为零，且未启用独居模式。请重新设置见证人数。"})
		bump("CRITICAL")
	} else if ps.RequiredWitnessQuorum > 0 && activeWits < ps.RequiredWitnessQuorum {
		items = append(items, HealthCheckItem{Key: "witness_quorum", Label: "见证与防误触", Status: "WARN", Details: fmt.Sprintf("已有 %d 位见证人，至少需要 %d 位。请添加见证人或调整设置。", activeWits, ps.RequiredWitnessQuorum)})
		bump("DEGRADED")
	} else {
		items = append(items, HealthCheckItem{Key: "witness_quorum", Label: "见证与防误触", Status: "OK", Details: fmt.Sprintf("已有 %d 位见证人，人数达标。", activeWits)})
	}

	// 6. Passive adapter streak freshness
	if psErr == nil && ps.LastActiveCheckinUTC != "" {
		if lastAct, err := time.Parse(store.TimeFormatUTC, ps.LastActiveCheckinUTC); err == nil {
			rem := SafeDuration(ps.MaxPassiveStreakSec) - now.Sub(lastAct)
			if rem <= SafeDuration(passiveEarlyWarnLeadSec) {
				detail := "本人签到期限已到，请立即签到。"
				if rem > 0 {
					detail = fmt.Sprintf("请在 %d 小时内本人签到。", int((rem-1)/time.Hour)+1)
				}
				items = append(items, HealthCheckItem{Key: "passive_streak", Label: "主动签到复核周期", Status: "WARN", Details: detail})
				bump("DEGRADED")
			} else {
				items = append(items, HealthCheckItem{Key: "passive_streak", Label: "主动签到复核周期", Status: "OK", Details: fmt.Sprintf("本人签到期限还剩 %d 天。", int(rem.Hours()/24))})
			}
		} else {
			items = append(items, HealthCheckItem{Key: "passive_streak", Label: "主动签到复核周期", Status: "FAIL", Details: "无法读取上次签到时间。"})
			bump("CRITICAL")
		}
	}

	// 7. Count only current human recipients with active grants and real, recent confirmations.
	annual := e.annualRehearsal(ctx)
	items = append(items, annual)
	if annual.Status == "FAIL" {
		bump("CRITICAL")
	} else if annual.Status == "WARN" {
		bump("DEGRADED")
	}

	// 8. Agent / Companion / Webhook readiness (including uncovered AGENT recipients & expiring tokens)
	var activeAgents, deadWebhooks, expiringSoon, uncoveredAgentRcpts int64
	if err := e.store.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM agent_endpoints WHERE status = 'ACTIVE' AND expires_utc > ?`, nowStr).Scan(&activeAgents); err != nil {
		items = append(items, HealthCheckItem{Key: "agent_readiness", Label: "Agent / 本机伴侣接入状态", Status: "FAIL", Details: err.Error()})
		bump("CRITICAL")
	} else {
		soonStr := now.Add(30 * 24 * time.Hour).Format(store.TimeFormatUTC)
		var qErr error
		if err := e.store.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM agent_webhook_deliveries WHERE status = 'DEAD_LETTER'`).Scan(&deadWebhooks); err != nil {
			qErr = err
		} else if err := e.store.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM agent_endpoints WHERE status = 'ACTIVE' AND expires_utc > ? AND expires_utc <= ?`, nowStr, soonStr).Scan(&expiringSoon); err != nil {
			qErr = err
		} else if err := e.store.DB().QueryRowContext(ctx, `
			SELECT COUNT(DISTINCT r.id)
			FROM recipients r
			JOIN vault_item_grants g ON g.recipient_id = r.id AND g.status = 'ACTIVE'
			JOIN vault_items i ON i.id = g.item_id AND i.item_version = g.item_version AND i.status = 'ACTIVE'
			WHERE r.status = 'ACTIVE' AND r.recipient_kind = 'AGENT'
			  AND NOT EXISTS (
				SELECT 1 FROM agent_endpoints a
				WHERE a.role = 'EXECUTOR' AND a.status = 'ACTIVE' AND a.expires_utc > ? AND a.bound_recipient_id = r.id
			  )
		`, nowStr).Scan(&uncoveredAgentRcpts); err != nil {
			qErr = err
		}
		if qErr != nil {
			items = append(items, HealthCheckItem{Key: "agent_readiness", Label: "Agent / 本机伴侣接入状态", Status: "FAIL", Details: "查询 Agent 队列失败：" + qErr.Error()})
			bump("CRITICAL")
		} else if deadWebhooks > 0 {
			items = append(items, HealthCheckItem{Key: "agent_readiness", Label: "Agent / 本机伴侣接入状态", Status: "FAIL", Details: fmt.Sprintf("存在 %d 条 Agent Webhook 死信，需人工核查", deadWebhooks)})
			bump("CRITICAL")
		} else if uncoveredAgentRcpts > 0 {
			items = append(items, HealthCheckItem{Key: "agent_readiness", Label: "Agent / 本机伴侣接入状态", Status: "WARN", Details: fmt.Sprintf("有 %d 个 AGENT 接收人存在活跃遗物授权但缺少未过期的 EXECUTOR 节点", uncoveredAgentRcpts)})
			bump("DEGRADED")
		} else if expiringSoon > 0 {
			items = append(items, HealthCheckItem{Key: "agent_readiness", Label: "Agent / 本机伴侣接入状态", Status: "WARN", Details: fmt.Sprintf("已接入 %d 个活跃 Agent，其中 %d 个令牌将在 30 天内过期", activeAgents, expiringSoon)})
			bump("DEGRADED")
		} else if activeAgents == 0 {
			items = append(items, HealthCheckItem{Key: "agent_readiness", Label: "Agent / 本机伴侣接入状态", Status: "OK", Details: "尚未绑定 Agent 或本机伴侣（可选扩展能力）"})
		} else {
			items = append(items, HealthCheckItem{Key: "agent_readiness", Label: "Agent / 本机伴侣接入状态", Status: "OK", Details: fmt.Sprintf("已接入 %d 个活跃 Agent 节点，无死信或覆盖缺口", activeAgents)})
		}
	}

	// 9. China ladder notification channels dead-letter & backlog check (enabled channels only + stale IN_FLIGHT leases)
	var notifDead, notifBacklog, notifEnabled int64
	if err := e.store.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM notification_channels WHERE enabled = 1`).Scan(&notifEnabled); err != nil {
		items = append(items, HealthCheckItem{Key: "notification_channels_health", Label: "国内强提醒通道投递状态", Status: "FAIL", Details: err.Error()})
		bump("CRITICAL")
	} else if err := e.store.DB().QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN d.status = 'DEAD_LETTER' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN (d.status IN ('PENDING','FAILED_RETRYING') AND d.created_utc < ?) OR (d.status = 'IN_FLIGHT' AND d.lease_until_utc != '' AND d.lease_until_utc < ?) THEN 1 ELSE 0 END), 0)
		FROM notification_deliveries d
		JOIN notification_channels c ON c.id = d.channel_id
		WHERE c.enabled = 1
	`, backlogCutoff, nowStr).Scan(&notifDead, &notifBacklog); err != nil {
		items = append(items, HealthCheckItem{Key: "notification_channels_health", Label: "国内强提醒通道投递状态", Status: "FAIL", Details: "查询通知队列失败：" + err.Error()})
		bump("CRITICAL")
	} else if notifDead > 0 {
		items = append(items, HealthCheckItem{Key: "notification_channels_health", Label: "国内强提醒通道投递状态", Status: "FAIL", Details: fmt.Sprintf("发现 %d 条强提醒通道投递死信（另有 %d 条积压），请立即检查通道 Token 或网络", notifDead, notifBacklog)})
		bump("CRITICAL")
	} else if notifBacklog > 0 {
		items = append(items, HealthCheckItem{Key: "notification_channels_health", Label: "国内强提醒通道投递状态", Status: "WARN", Details: fmt.Sprintf("有 %d 条强提醒消息超过 15 分钟仍在重试或租约过期积压，建议在「提醒与保活」页实测通道", notifBacklog)})
		bump("DEGRADED")
	} else if notifEnabled == 0 {
		items = append(items, HealthCheckItem{Key: "notification_channels_health", Label: "国内强提醒通道投递状态", Status: "WARN", Details: "尚未启用任何国内即时强提醒通道（Bark/企业微信/飞书/钉钉），建议至少配置 1 条防邮件漏看"})
		bump("DEGRADED")
	} else {
		items = append(items, HealthCheckItem{Key: "notification_channels_health", Label: "国内强提醒通道投递状态", Status: "OK", Details: fmt.Sprintf("已启用 %d 条国内强提醒通道，无死信或投递积压", notifEnabled)})
	}

	// 10. Public legacy external publish jobs dead-letter & backlog check (including stale IN_FLIGHT leases)
	var pubDead, pubBacklog, pubTargets int64
	if err := e.store.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM public_publish_targets WHERE enabled = 1`).Scan(&pubTargets); err != nil {
		items = append(items, HealthCheckItem{Key: "public_publish_health", Label: "公开遗言外部发布队列", Status: "FAIL", Details: err.Error()})
		bump("CRITICAL")
	} else if err := e.store.DB().QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN status = 'DEAD_LETTER' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN (status IN ('PENDING','FAILED_RETRYING') AND created_utc < ?) OR (status = 'IN_FLIGHT' AND lease_until_utc != '' AND lease_until_utc < ?) THEN 1 ELSE 0 END), 0)
		FROM public_publish_jobs
	`, backlogCutoff, nowStr).Scan(&pubDead, &pubBacklog); err != nil {
		items = append(items, HealthCheckItem{Key: "public_publish_health", Label: "公开遗言外部发布队列", Status: "FAIL", Details: "查询公开发布队列失败：" + err.Error()})
		bump("CRITICAL")
	} else if pubDead > 0 {
		items = append(items, HealthCheckItem{Key: "public_publish_health", Label: "公开遗言外部发布队列", Status: "FAIL", Details: fmt.Sprintf("存在 %d 条公开遗言外部发布死信，请检查 GitHub Gist / Telegraph / Webhook 令牌", pubDead)})
		bump("CRITICAL")
	} else if pubBacklog > 0 {
		items = append(items, HealthCheckItem{Key: "public_publish_health", Label: "公开遗言外部发布队列", Status: "WARN", Details: fmt.Sprintf("有 %d 条公开发布任务超过 15 分钟仍在重试或租约过期积压", pubBacklog)})
		bump("DEGRADED")
	} else if pubTargets == 0 {
		items = append(items, HealthCheckItem{Key: "public_publish_health", Label: "公开遗言外部发布队列", Status: "OK", Details: "未配置外部公开发布平台（可选能力），无积压任务"})
	} else {
		items = append(items, HealthCheckItem{Key: "public_publish_health", Label: "公开遗言外部发布队列", Status: "OK", Details: fmt.Sprintf("已配置 %d 个外部公开发布平台，队列无死信或积压", pubTargets)})
	}

	// 11. Disk free space & encrypted backup freshness (never swallow Statfs or malformed marker errors)
	if e.healthCfg.DBPath != "" && e.healthCfg.DBPath != ":memory:" {
		availBytes, dErr := availableDiskBytes(e.healthCfg.DBPath)
		markerPath := strings.TrimSpace(e.healthCfg.BackupMarkerPath)
		if markerPath == "" {
			markerPath = filepath.Join(filepath.Dir(e.healthCfg.DBPath), ".last-backup.json")
		}
		backupNote := "未检测到定时加密备份标记（建议配置 deploy/backup-sqlite.sh 定时加密热备）"
		backupSeverity := "OK"
		if rawMarker, mErr := os.ReadFile(markerPath); mErr == nil {
			var marker struct {
				CreatedUTC string `json:"created_utc"`
				Encrypted  bool   `json:"encrypted"`
				SHA256     string `json:"sha256"`
			}
			if jErr := json.Unmarshal(rawMarker, &marker); jErr != nil || marker.CreatedUTC == "" {
				backupNote = "备份标记文件格式损坏（非法 JSON），请立即检查并重新执行加密热备"
				backupSeverity = "FAIL"
			} else if !marker.Encrypted {
				backupNote = "警告：最近备份标记显示未加密，请立刻切换为加密热备"
				backupSeverity = "FAIL"
			} else if ts, pErr := time.Parse(store.TimeFormatUTC, marker.CreatedUTC); pErr != nil {
				backupNote = "备份标记时间戳无效，请重新执行加密热备"
				backupSeverity = "FAIL"
			} else {
				ageDays := int(now.Sub(ts).Hours() / 24)
				if ageDays > 7 {
					backupNote = fmt.Sprintf("最近加密备份已过期（%d 天前：%s），建议检查备份定时任务", ageDays, marker.CreatedUTC)
					backupSeverity = "WARN"
				} else {
					backupNote = fmt.Sprintf("最近加密备份正常（%s，%d 天前）", marker.CreatedUTC, ageDays)
				}
			}
		} else if !os.IsNotExist(mErr) {
			backupNote = "读取备份标记失败：" + mErr.Error()
			backupSeverity = "FAIL"
		} else if !e.healthCfg.DebugMode {
			backupSeverity = "WARN"
		}

		const (
			minCriticalBytes = 200 * 1024 * 1024
			minWarnBytes     = 1024 * 1024 * 1024
		)
		if dErr != nil {
			items = append(items, HealthCheckItem{
				Key:     "storage_backup",
				Label:   "磁盘空间与加密备份新鲜度",
				Status:  "FAIL",
				Details: fmt.Sprintf("磁盘空间检测失败（%s）；%s", dErr.Error(), backupNote),
			})
			bump("CRITICAL")
		} else if availBytes < minCriticalBytes || backupSeverity == "FAIL" {
			items = append(items, HealthCheckItem{
				Key:     "storage_backup",
				Label:   "磁盘空间与加密备份新鲜度",
				Status:  "FAIL",
				Details: fmt.Sprintf("磁盘剩余约 %d MiB；%s", availBytes/(1024*1024), backupNote),
			})
			bump("CRITICAL")
		} else if availBytes < minWarnBytes || backupSeverity == "WARN" {
			items = append(items, HealthCheckItem{
				Key:     "storage_backup",
				Label:   "磁盘空间与加密备份新鲜度",
				Status:  "WARN",
				Details: fmt.Sprintf("磁盘剩余约 %.1f GiB；%s", float64(availBytes)/(1024*1024*1024), backupNote),
			})
			bump("DEGRADED")
		} else {
			items = append(items, HealthCheckItem{
				Key:     "storage_backup",
				Label:   "磁盘空间与加密备份新鲜度",
				Status:  "OK",
				Details: fmt.Sprintf("磁盘空间充足（约 %.1f GiB 可用）；%s", float64(availBytes)/(1024*1024*1024), backupNote),
			})
		}
	}

	// 12. Production TLS certificate expiry & SMTP TCP reachability probe (best-effort, bounded timeout)
	if !e.healthCfg.DebugMode && (e.healthCfg.PublicBaseURL != "" || e.healthCfg.SMTPHost != "") {
		var notes []string
		probeStatus := "OK"
		if strings.HasPrefix(strings.ToLower(e.healthCfg.PublicBaseURL), "https://") {
			if u, uErr := url.Parse(e.healthCfg.PublicBaseURL); uErr == nil && u.Hostname() != "" && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" {
				hostPort := u.Host
				if !strings.Contains(hostPort, ":") {
					hostPort = net.JoinHostPort(u.Hostname(), "443")
				}
				dialCtx, dialCancel := context.WithTimeout(ctx, 4*time.Second)
				rawConn, dErr := (&net.Dialer{Timeout: 4 * time.Second}).DialContext(dialCtx, "tcp", hostPort)
				dialCancel()
				if dErr != nil {
					notes = append(notes, "HTTPS 公网自检连接超时/不可达（云服务器未开 Hairpin NAT 时属常见现象）："+TruncateUTF8Bytes(dErr.Error(), 60))
					if probeStatus == "OK" {
						probeStatus = "WARN"
					}
				} else {
					tlsConn := tls.Client(rawConn, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
					hsCtx, hsCancel := context.WithTimeout(ctx, 4*time.Second)
					hsErr := tlsConn.HandshakeContext(hsCtx)
					hsCancel()
					if hsErr != nil {
						_ = tlsConn.Close()
						var certErr *tls.CertificateVerificationError
						if errors.As(hsErr, &certErr) {
							notes = append(notes, "HTTPS 证书校验失败："+TruncateUTF8Bytes(hsErr.Error(), 80))
							probeStatus = "FAIL"
						} else {
							notes = append(notes, "HTTPS 公网自检握手超时/中断（可能为 Hairpin NAT 或中间链路限制）："+TruncateUTF8Bytes(hsErr.Error(), 60))
							if probeStatus == "OK" {
								probeStatus = "WARN"
							}
						}
					} else {
						certs := tlsConn.ConnectionState().PeerCertificates
						_ = tlsConn.Close()
						if len(certs) > 0 {
							remDays := int(time.Until(certs[0].NotAfter).Hours() / 24)
							if remDays < 7 {
								notes = append(notes, fmt.Sprintf("HTTPS 证书即将过期（剩余 %d 天）", remDays))
								probeStatus = "FAIL"
							} else if remDays < 14 {
								notes = append(notes, fmt.Sprintf("HTTPS 证书剩余 %d 天，请关注 Caddy 自动续签", remDays))
								if probeStatus == "OK" {
									probeStatus = "WARN"
								}
							} else {
								notes = append(notes, fmt.Sprintf("HTTPS 证书有效（剩余 %d 天）", remDays))
							}
						}
					}
				}
			}
		}
		if e.healthCfg.SMTPHost != "" {
			port := e.healthCfg.SMTPPort
			if port == "" {
				port = "587"
			}
			conn, sErr := net.DialTimeout("tcp", net.JoinHostPort(e.healthCfg.SMTPHost, port), 4*time.Second)
			if sErr != nil {
				notes = append(notes, fmt.Sprintf("SMTP(%s:%s) 端口不可达：%s", e.healthCfg.SMTPHost, port, TruncateUTF8Bytes(sErr.Error(), 60)))
				if probeStatus == "OK" {
					probeStatus = "WARN"
				}
			} else {
				_ = conn.Close()
				notes = append(notes, fmt.Sprintf("SMTP(%s:%s) TCP 连通正常", e.healthCfg.SMTPHost, port))
			}
		}
		if len(notes) > 0 {
			items = append(items, HealthCheckItem{
				Key:     "tls_smtp_probe",
				Label:   "HTTPS 证书与 SMTP 连通性",
				Status:  probeStatus,
				Details: strings.Join(notes, "；"),
			})
			if probeStatus == "FAIL" {
				bump("CRITICAL")
			} else if probeStatus == "WARN" {
				bump("DEGRADED")
			}
		}
	}

	// 13. Domain & server renewal expiry check (advisory when unset so upgraded instances aren't spammed)
	if meta, mErr := e.GetInfraRenewalMeta(ctx); mErr != nil {
		items = append(items, HealthCheckItem{
			Key:     "infra_renewal",
			Label:   "域名与服务器续费到期",
			Status:  "WARN",
			Details: "读取域名与服务器续费记录失败：" + mErr.Error(),
		})
		bump("DEGRADED")
	} else if meta.DomainExpiresDate == "" && meta.ServerExpiresDate == "" {
		tip := "尚未登记域名与服务器到期日；建议在上方登记并开启自动续费或多年预付，防止失联期间因欠费停机"
		if e.healthCfg.DebugMode {
			tip = "当前为本机调试模式，上线后建议在此登记域名与服务器续费到期日"
		}
		items = append(items, HealthCheckItem{
			Key:     "infra_renewal",
			Label:   "域名与服务器续费到期",
			Status:  "OK",
			Details: tip,
		})
	} else {
		var parts []string
		renewalStatus := "OK"
		raise := func(st string) {
			if st == "FAIL" {
				renewalStatus = "FAIL"
			} else if st == "WARN" && renewalStatus == "OK" {
				renewalStatus = "WARN"
			}
		}
		domLabel := "域名"
		if meta.DomainName != "" {
			domLabel = "域名(" + meta.DomainName + ")"
		}
		if st, msg := evaluateRenewalDeadline(domLabel, meta.DomainExpiresDate, meta.DomainAutoRenew, now); msg != "" {
			raise(st)
			parts = append(parts, msg)
		} else {
			parts = append(parts, domLabel+"到期日未登记")
		}
		srvLabel := "服务器"
		if meta.ServerProvider != "" {
			srvLabel = "服务器(" + meta.ServerProvider + ")"
		}
		if st, msg := evaluateRenewalDeadline(srvLabel, meta.ServerExpiresDate, meta.ServerAutoRenew, now); msg != "" {
			raise(st)
			parts = append(parts, msg)
		} else {
			parts = append(parts, srvLabel+"到期日未登记")
		}
		items = append(items, HealthCheckItem{
			Key:     "infra_renewal",
			Label:   "域名与服务器续费到期",
			Status:  renewalStatus,
			Details: strings.Join(parts, "；"),
		})
		if renewalStatus == "FAIL" {
			bump("CRITICAL")
		} else if renewalStatus == "WARN" {
			bump("DEGRADED")
		}
	}

	report := &HealthReport{
		ID:            uuid.NewString(),
		CheckedUTC:    nowStr,
		OverallStatus: overall,
		Items:         items,
	}
	raw, _ := json.Marshal(report)
	if err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO health_checks (id, checked_utc, overall_status, report_json) VALUES (?, ?, ?, ?)
		`, report.ID, report.CheckedUTC, report.OverallStatus, string(raw)); err != nil {
			return err
		}
		epoch := int64(0)
		if ps != nil {
			epoch = ps.StateEpoch
		}
		_, err := store.AppendAuditTx(ctx, tx, epoch, "HEALTH_CHECK_RUN", "SYSTEM", "health-checker", map[string]any{
			"report_id":      report.ID,
			"overall_status": report.OverallStatus,
		}, now)
		return err
	}); err != nil {
		return nil, err
	}
	return report, nil
}

// RunPeriodicHealthCheckIfDue executes scheduled health checks at the configured interval (default 7d)
// and dispatches anti-storm alerts (cooldown 24h) via email + enabled ladder channels when DEGRADED/CRITICAL.
func (e *Engine) RunPeriodicHealthCheckIfDue(ctx context.Context, interval time.Duration) (*HealthReport, bool, error) {
	if interval <= 0 {
		interval = 7 * 24 * time.Hour
	}
	ps, err := e.GetPulseState(ctx)
	if err != nil {
		return nil, false, err
	}
	if ps.Status == StatusUninitialized {
		return nil, false, nil
	}

	now := e.clock.Now().UTC()
	var lastCheckedStr string
	_ = e.store.DB().QueryRowContext(ctx, `SELECT checked_utc FROM health_checks ORDER BY checked_utc DESC LIMIT 1`).Scan(&lastCheckedStr)
	if lastCheckedStr != "" {
		if lastChecked, pErr := time.Parse(store.TimeFormatUTC, lastCheckedStr); pErr == nil {
			if now.Sub(lastChecked) < interval {
				return nil, false, nil
			}
		}
	}

	report, err := e.RunHealthCheck(ctx)
	if err != nil {
		return nil, true, err
	}
	if report.OverallStatus == "HEALTHY" {
		return report, true, nil
	}

	// Dispatch health alert with severity-aware 24h anti-storm cooldown (CRITICAL always escalates over earlier DEGRADED).
	cooldownCutoff := now.Add(-24 * time.Hour).Format(store.TimeFormatUTC)
	var recentSameOrHigher int64
	if report.OverallStatus == "CRITICAL" {
		if qErr := e.store.DB().QueryRowContext(ctx, `
			SELECT COUNT(1) FROM outbox_deliveries
			WHERE kind = 'HEALTH_ALERT' AND created_utc >= ? AND subject LIKE '%CRITICAL%'
		`, cooldownCutoff).Scan(&recentSameOrHigher); qErr != nil {
			return report, true, fmt.Errorf("health alert cooldown check: %w", qErr)
		}
	} else {
		if qErr := e.store.DB().QueryRowContext(ctx, `
			SELECT COUNT(1) FROM outbox_deliveries
			WHERE kind = 'HEALTH_ALERT' AND created_utc >= ?
		`, cooldownCutoff).Scan(&recentSameOrHigher); qErr != nil {
			return report, true, fmt.Errorf("health alert cooldown check: %w", qErr)
		}
	}
	if recentSameOrHigher > 0 {
		return report, true, nil
	}

	var badLines []string
	for _, item := range report.Items {
		if item.Status != "OK" {
			badLines = append(badLines, fmt.Sprintf("- [%s] %s：%s", item.Status, item.Label, item.Details))
		}
	}
	if len(badLines) == 0 {
		return report, true, nil
	}
	subject := fmt.Sprintf("AfterGlow 自动体检提醒（%s）", report.OverallStatus)
	body := "AfterGlow 后台自动健康巡检发现以下需关注或异常项：\n\n" +
		strings.Join(badLines, "\n") +
		"\n\n请登录 AfterGlow 控制台「系统与部署 → 安全与体检」查看详情并及时处理。"

	if alertErr := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		curPS, pErr := loadPulseStateTx(ctx, tx)
		if pErr != nil {
			return pErr
		}
		ownerEmail, _, eErr := loadOwnerEmailTx(ctx, tx)
		if eErr != nil || ownerEmail == "" {
			return eErr
		}
		// Bump notification_seq atomically so recurring health alerts on later days get a fresh unique idempotency key in notification_deliveries.
		nextSeq := curPS.NotificationSeq + 1
		if _, err := tx.ExecContext(ctx, `UPDATE pulse_state SET notification_seq = ? WHERE id = 1`, nextSeq); err != nil {
			return err
		}
		dayBucket := now.Format("2006-01-02")
		_, _, err := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
			StateEpoch:      curPS.StateEpoch,
			TargetID:        "health-alert-" + dayBucket + "-" + report.OverallStatus,
			NotificationSeq: nextSeq,
			Kind:            "HEALTH_ALERT",
			TargetEmail:     ownerEmail,
			Subject:         subject,
			BodyText:        body,
			Now:             now,
		})
		if err != nil {
			return err
		}
		priority := "NORMAL"
		stage := NotifyStageHealth
		if report.OverallStatus == "CRITICAL" {
			priority = "URGENT"
			stage = NotifyStageHealthUrgent
		}
		return e.enqueueStageNotificationsTx(ctx, tx, curPS.StateEpoch, nextSeq, stage, subject, body, priority, now)
	}); alertErr != nil {
		return report, true, fmt.Errorf("enqueue health alert: %w", alertErr)
	}

	return report, true, nil
}
