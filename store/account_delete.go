package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/wangning19940904/AgentMux/core"
)

// Deleting an account.
//
// What an account owns is its devices (and pairing codes not yet used), its
// Agent Network cards and the contacts made through them, and the mailbox
// conversations of its person address. Deleting the account always ends its
// sign-ins, links and push subscriptions. The rest is either kept, and passes
// to the administrators as a device with no owner does, or deleted with the
// account.

// ErrDeleteSelf is returned when an administrator deletes their own account.
var ErrDeleteSelf = errors.New("you cannot delete the account you are signed in with")

// AccountData counts what an account owns, so an administrator can decide
// whether to keep it when the account is deleted.
type AccountData struct {
	Devices      int `json:"devices"`
	PairingCodes int `json:"pairing_codes"`
	NetworkCards int `json:"network_cards"`
	Messages     int `json:"messages"`
}

// DeletedAccount is what DeleteAccount removed.
type DeletedAccount struct {
	Account core.Account `json:"account"`
	// RemovedDevices are the devices unpaired with the account's data. The
	// caller drops their live connections.
	RemovedDevices []string `json:"removed_devices,omitempty"`
}

// accountMailAddresses are the addresses a person's mail is kept under on
// their own hub.
func accountMailAddresses(login string) []any {
	person := core.MailAddress{Kind: core.MailPartyPerson, ID: login}
	hub := core.MailAddress{Kind: core.MailPartyPerson, ID: login, Machine: core.MailHub}
	return []any{person.String(), hub.String()}
}

// AccountData counts what an account owns.
func (s *Store) AccountData(ctx context.Context, id string) (*AccountData, error) {
	account, err := s.GetAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	if account == nil {
		return nil, ErrAccountNotFound
	}
	addresses := accountMailAddresses(account.Login)
	var data AccountData
	for _, count := range []struct {
		into  *int
		query string
		args  []any
	}{
		{&data.Devices, `SELECT COUNT(*) FROM devices WHERE owner_account_id=?`, []any{id}},
		{&data.PairingCodes, `SELECT COUNT(*) FROM device_pairing_codes WHERE owner_account_id=? AND used_at IS NULL`, []any{id}},
		{&data.NetworkCards, `SELECT COUNT(*) FROM network_cards WHERE owner_account_id=?`, []any{id}},
		{&data.Messages, `SELECT COUNT(*) FROM mail_messages WHERE from_address IN (?,?) OR to_address IN (?,?)`,
			append(append([]any{}, addresses...), addresses...)},
	} {
		if err := s.db.QueryRowContext(ctx, count.query, count.args...).Scan(count.into); err != nil {
			return nil, err
		}
	}
	return &data, nil
}

// DeleteAccount deletes an account, its sign-ins and its push
// subscriptions. With deleteData it also unpairs the account's devices and
// deletes its pairing codes, Agent Network cards and contacts, and mailbox
// conversations; otherwise devices and cards pass to the administrators and
// the conversations stay. The last active administrator cannot be deleted.
func (s *Store) DeleteAccount(ctx context.Context, id string, deleteData bool) (*DeletedAccount, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if s.dialect == DialectPostgres {
		if _, err := tx.ExecContext(ctx, `LOCK TABLE accounts IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return nil, err
		}
	}
	account, _, err := scanAccount(tx.QueryRowContext(ctx, `SELECT `+accountColumns+` FROM accounts WHERE id=?`, id))
	if err == sql.ErrNoRows {
		return nil, ErrAccountNotFound
	}
	if err != nil {
		return nil, err
	}
	if account.IsAdmin() && account.Active() {
		var others int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE role=? AND status=? AND id<>?`,
			core.AccountRoleAdmin, core.AccountStatusActive, id).Scan(&others); err != nil {
			return nil, err
		}
		if others == 0 {
			return nil, ErrLastAdmin
		}
	}
	deleted := &DeletedAccount{Account: account}
	if deleteData {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM devices WHERE owner_account_id=? ORDER BY id`, id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var device string
			if err := rows.Scan(&device); err != nil {
				rows.Close()
				return nil, err
			}
			deleted.RemovedDevices = append(deleted.RemovedDevices, device)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		for _, device := range deleted.RemovedDevices {
			for _, query := range []string{
				`DELETE FROM device_resources WHERE device_id=?`,
				`DELETE FROM device_collections WHERE device_id=?`,
				`DELETE FROM device_passive_links WHERE device_id=?`,
				`DELETE FROM devices WHERE id=?`,
			} {
				if _, err := tx.ExecContext(ctx, query, device); err != nil {
					return nil, err
				}
			}
		}
		addresses := accountMailAddresses(account.Login)
		both := append(append([]any{}, addresses...), addresses...)
		for _, statement := range []struct {
			query string
			args  []any
		}{
			{`DELETE FROM device_pairing_codes WHERE owner_account_id=?`, []any{id}},
			{`DELETE FROM network_contacts WHERE owner_account_id=?`, []any{id}},
			{`DELETE FROM network_cards WHERE owner_account_id=?`, []any{id}},
			{`DELETE FROM mail_messages WHERE from_address IN (?,?) OR to_address IN (?,?)`, both},
			{`DELETE FROM mail_contacts WHERE a_address IN (?,?) OR b_address IN (?,?)`, both},
		} {
			if _, err := tx.ExecContext(ctx, statement.query, statement.args...); err != nil {
				return nil, err
			}
		}
	} else {
		for _, query := range []string{
			`UPDATE devices SET owner_account_id=NULL WHERE owner_account_id=?`,
			`UPDATE device_pairing_codes SET owner_account_id=NULL WHERE owner_account_id=?`,
			`UPDATE network_contacts SET owner_account_id=NULL WHERE owner_account_id=?`,
		} {
			if _, err := tx.ExecContext(ctx, query, id); err != nil {
				return nil, err
			}
		}
		if err := handNetworkCardsToAdmins(ctx, tx, id); err != nil {
			return nil, err
		}
	}
	for _, statement := range []struct {
		query string
		arg   string
	}{
		{`DELETE FROM account_sessions WHERE account_id=?`, id},
		{`DELETE FROM account_tokens WHERE account_id=?`, id},
		{`DELETE FROM push_subscriptions WHERE subscriber=?`, "account:" + id},
		{`DELETE FROM accounts WHERE id=?`, id},
	} {
		if _, err := tx.ExecContext(ctx, statement.query, statement.arg); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return deleted, nil
}

// handNetworkCardsToAdmins gives an account's cards to the administrators.
// A card is kept whole as JSON, so its owner changes there too.
func handNetworkCardsToAdmins(ctx context.Context, tx *dbTx, accountID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id,card FROM network_cards WHERE owner_account_id=?`, accountID)
	if err != nil {
		return err
	}
	type owned struct{ id, card string }
	var cards []owned
	for rows.Next() {
		var item owned
		if err := rows.Scan(&item.id, &item.card); err != nil {
			rows.Close()
			return err
		}
		cards = append(cards, item)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, item := range cards {
		var card core.Card
		if err := json.Unmarshal([]byte(item.card), &card); err != nil {
			return err
		}
		card.OwnerAccountID = ""
		encoded, err := json.Marshal(card)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE network_cards SET owner_account_id=NULL, card=? WHERE id=?`, string(encoded), item.id); err != nil {
			return err
		}
	}
	return nil
}
