package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
)

// The list is independent of attachment size. A single query observes the
// owner item and its active grants at the same version in one SQLite snapshot.
func (s *Server) handleVaultSummary(w http.ResponseWriter, r *http.Request) {
	type grant struct {
		RecipientID string `json:"recipient_id"`
	}
	type summary struct {
		ID            string  `json:"id"`
		Category      string  `json:"category"`
		Title         string  `json:"title_label"`
		OwnershipMode string  `json:"ownership_mode"`
		ItemVersion   int64   `json:"item_version"`
		Created       string  `json:"created_utc"`
		Updated       string  `json:"updated_utc"`
		Grants        []grant `json:"grants"`
	}
	rows, err := s.store.DB().QueryContext(r.Context(), `
		SELECT i.id,i.category,i.title_label,i.ownership_mode,i.item_version,i.created_utc,i.updated_utc,g.recipient_id,g.item_version
		FROM vault_items i
		LEFT JOIN vault_item_grants g ON g.item_id=i.id AND g.status='ACTIVE'
		WHERE i.status='ACTIVE' ORDER BY i.updated_utc DESC, i.id, g.rowid`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "暂时无法读取信匣。")
		return
	}
	defer rows.Close()
	items := make([]summary, 0)
	for rows.Next() {
		var item summary
		var recipient sql.NullString
		var version sql.NullInt64
		if err := rows.Scan(&item.ID, &item.Category, &item.Title, &item.OwnershipMode, &item.ItemVersion,
			&item.Created, &item.Updated, &recipient, &version); err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "暂时无法读取信匣。")
			return
		}
		if len(items) == 0 || items[len(items)-1].ID != item.ID {
			item.Grants = []grant{}
			items = append(items, item)
		}
		if recipient.Valid || version.Valid {
			if !version.Valid || version.Int64 != item.ItemVersion || recipient.String == "" {
				writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "信件与收信资料版本不一致，请核查。")
				return
			}
			last := &items[len(items)-1]
			last.Grants = append(last.Grants, grant{RecipientID: recipient.String})
		}
	}
	if rows.Err() != nil || rows.Close() != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "信匣列表读取不完整。")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

// Read a single owner envelope. Never return the per-recipient manifests
// (which would repeat the same ciphertext once per recipient).
func (s *Server) handleOwnerEnvelope(w http.ResponseWriter, r *http.Request) {
	var payload agcrypto.EncryptedPayload
	var wrap string
	var version int64
	id := r.PathValue("id")
	err := s.store.DB().QueryRowContext(r.Context(), `
		SELECT item_version,wrapped_dek_owner_json,payload_nonce_b64url,payload_ciphertext_b64url,
		       payload_aad_b64url,payload_sha256_b64url
		FROM vault_items WHERE id=? AND status='ACTIVE'`, id).Scan(&version, &wrap,
		&payload.NonceB64URL, &payload.CiphertextB64URL, &payload.AADB64URL, &payload.CiphertextSHA256B64URL)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "NOT_FOUND", "这份内容已移除，请刷新列表。")
		return
	}
	if err != nil || !json.Valid([]byte(wrap)) {
		writeErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", "无法读取这份内容，请重试。")
		return
	}
	if match := r.Header.Get("If-Match"); match != "" && match != fmt.Sprintf(`"%d"`, version) {
		writeErr(w, http.StatusConflict, "VAULT_ITEM_CHANGED", "内容已在别处更改，请刷新列表后重试。")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "item_version": version, "wrapped_dek_owner": json.RawMessage(wrap), "payload": payload,
	})
}
