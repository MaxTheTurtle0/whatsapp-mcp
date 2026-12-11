package store

import (
	"context"
	"time"
)

// Receipts can precede the send result. Preserve the earliest acknowledgement.
func (s *Store) RecordReceipt(id, kind string, at time.Time) {
	var read any
	switch kind {
	case "read", "played":
		read = at.Unix()
	case "", "delivered":
	default:
		return
	}
	if _, err := s.db.Exec(`INSERT INTO receipts(message_id,delivered,seen) VALUES(?,?,?)
 ON CONFLICT(message_id) DO UPDATE SET delivered=min(delivered,excluded.delivered),
 seen=coalesce(min(seen,excluded.seen),seen,excluded.seen)`, id, at.Unix(), read); err != nil {
		s.RecordDiagnostic("receipt_error")
	}
}
func (s *Store) RecordDiagnostic(kind string) {
	_, _ = s.db.Exec(`INSERT INTO diagnostics VALUES(?,1,unixepoch()) ON CONFLICT(kind) DO UPDATE SET count=count+1,last_at=unixepoch()`, kind)
}

// MediaVisible is the managed boundary for downloads and ranged reads.
func (s *Store) MediaVisible(ctx context.Context, id, chat string) bool {
	var n int
	return s.db.QueryRowContext(ctx, "SELECT 1 FROM messages WHERE id=? AND chat_jid=? AND media_type!='' AND "+archiveVisible, id, chat).Scan(&n) == nil
}

// PruneMessages removes expired cached content, never the owner's session,
// pairing state or deletion markers. Quotes must not preserve expired bodies.
func (s *Store) PruneMessages(days int) error {
	if days <= 0 {
		return nil
	}
	s.messageWriteMu.Lock()
	defer s.messageWriteMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cutoff := time.Now().AddDate(0, 0, -days).Unix()
	for _, stmt := range []string{
		"UPDATE messages SET quoted_text=NULL WHERE quoted_message_id IN (SELECT id FROM messages WHERE unixepoch(timestamp)<?)",
		"DELETE FROM inbox WHERE (message_id,chat_jid) IN (SELECT id,chat_jid FROM messages WHERE unixepoch(timestamp)<?)",
		"DELETE FROM transcripts WHERE (message_id,chat_jid) IN (SELECT id,chat_jid FROM messages WHERE unixepoch(timestamp)<?)",
		"DELETE FROM poll_votes WHERE (poll_message_id,poll_chat_jid) IN (SELECT id,chat_jid FROM messages WHERE unixepoch(timestamp)<?)",
		"DELETE FROM pending_poll_votes WHERE unixepoch(timestamp)<?",
		"DELETE FROM messages WHERE unixepoch(timestamp)<?",
	} {
		if _, err = tx.Exec(stmt, cutoff); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ManagedReads enables privacy defaults before any handlers start.
func (s *Store) ManagedReads() { s.managed = true }

// VisibleByID scopes event follow-up to the exact chat, even if another chat
// contains the same ID. messageInChat applies the normal visibility rules.
func (s *Store) VisibleByID(ctx context.Context, id, chat string) (*Message, error) {
	return s.messageInChat(ctx, id, chat)
}
