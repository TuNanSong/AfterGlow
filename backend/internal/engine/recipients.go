package engine

import "context"

// RecipientHandoff is only returned on the owner's explicit request. It
// contains no titles or message bodies. A saved card is not proof of receipt.
type RecipientHandoff struct {
	ItemCount int  `json:"item_count"`
	Confirmed bool `json:"confirmed"`
	MockMail  bool `json:"mock_mail"`
}

type OwnerRecipient struct {
	ID                     string            `json:"id"`
	Label                  string            `json:"label"`
	Email                  string            `json:"email"`
	RecipientKind          string            `json:"recipient_kind"`
	ClaimKeyID             string            `json:"claim_key_id"`
	WrappedClaimKeyOwnerJS string            `json:"wrapped_claim_key_owner_json"`
	CardPrintedUTC         string            `json:"card_printed_utc"`
	DecryptorVerifiedUTC   string            `json:"decryptor_verified_utc"`
	Status                 string            `json:"status"`
	CreatedUTC             string            `json:"created_utc"`
	UpdatedUTC             string            `json:"updated_utc"`
	Handoff                *RecipientHandoff `json:"handoff,omitempty"`
}

// OwnerRecipients reads a consistent snapshot in one query, without loading
// encrypted item payloads or paying for the joins on unrelated screens.
func (e *Engine) OwnerRecipients(ctx context.Context, withHandoff bool) ([]OwnerRecipient, error) {
	const fields = `SELECT p.id, p.label, p.email, p.recipient_kind, p.claim_key_id, p.wrapped_claim_key_owner_json,
        p.card_printed_utc, p.decryptor_verified_utc, p.status, p.created_utc, p.updated_utc`
	const order = " ORDER BY p.created_utc DESC, p.rowid DESC"
	q := fields + ", 0, 0 FROM recipients p" + order
	var args []any
	if withHandoff {
		q = handoffCTE + fields + `, COALESCE(a.item_count,0), a.id IS NOT NULL AND v.id IS NOT NULL
            FROM recipients p
            LEFT JOIN assigned a ON a.id=p.id
            LEFT JOIN verified v ON v.id=p.id` + order
		args = e.handoffWindow()
	}
	rows, err := e.store.DB().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]OwnerRecipient, 0)
	for rows.Next() {
		var x OwnerRecipient
		var progress RecipientHandoff
		if err := rows.Scan(&x.ID, &x.Label, &x.Email, &x.RecipientKind, &x.ClaimKeyID, &x.WrappedClaimKeyOwnerJS,
			&x.CardPrintedUTC, &x.DecryptorVerifiedUTC, &x.Status, &x.CreatedUTC, &x.UpdatedUTC,
			&progress.ItemCount, &progress.Confirmed); err != nil {
			return nil, err
		}
		if withHandoff && x.Status == "ACTIVE" {
			progress.MockMail = e.UsesMockMail()
			x.Handoff = &progress
		}
		list = append(list, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, nil
}
