package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/afterglow-project/afterglow/internal/store"
)

var (
	ErrEndpointTestChanged = errors.New("engine: endpoint changed during test")
	ErrEndpointTestStorage = errors.New("engine: could not save endpoint test result")
)

// Match all delivery inputs instead of updated_utc. The database clock has
// second precision and a channel can be edited while an HTTP call is pending.
// This snapshot stays in memory and must never appear in audit metadata.
type testedEndpoint struct {
	id, kind, endpoint, secret, config string
	enabled                            int
	publication                        bool
}

func (e *Engine) recordEndpointTest(ctx context.Context, actorID string, target testedEndpoint, sendErr error) error {
	finished := e.clock.Now().UTC()
	stamp := finished.Format(store.TimeFormatUTC)
	status, detail := "OK", ""
	if sendErr != nil {
		status, detail = "ERROR", TruncateUTF8Bytes(sendErr.Error(), 300)
	}

	// A browser disconnect after the provider replied cannot undo the request.
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var changed bool
	err := e.store.WithTx(dbCtx, func(tx *sql.Tx) error {
		event, field := "NOTIFY_CHANNEL_TESTED", "channel_id"
		stmt := `UPDATE notification_channels
			SET last_tested_utc = ?, last_status = ?, last_error = ?, updated_utc = ?
			WHERE id = ? AND kind = ? AND endpoint_url = ? AND secret_token = ? AND extra_config_json = ? AND enabled = ?`
		if target.publication {
			event, field = "PUBLISH_TARGET_TESTED", "target_id"
			stmt = `UPDATE public_publish_targets
				SET last_tested_utc = ?, last_status = ?, last_error = ?, updated_utc = ?
				WHERE id = ? AND kind = ? AND endpoint_url = ? AND access_token = ? AND config_json = ? AND enabled = ?`
		}
		res, err := tx.ExecContext(dbCtx, stmt, stamp, status, detail, stamp,
			target.id, target.kind, target.endpoint, target.secret, target.config, target.enabled)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		changed = n != 1
		ps, err := loadPulseStateTx(dbCtx, tx)
		if err != nil {
			return err
		}
		_, err = store.AppendAuditTx(dbCtx, tx, ps.StateEpoch, event, "OWNER", actorID, map[string]any{
			field: target.id, "kind": target.kind, "status": status, "superseded": changed,
		}, finished)
		return err
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrEndpointTestStorage, err)
	}
	if changed {
		return ErrEndpointTestChanged
	}
	return sendErr
}
