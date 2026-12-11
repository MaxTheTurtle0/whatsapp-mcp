package store

import (
	"context"
	"testing"
	"time"
)

func TestLiveAtomicDedupAndVisibility(t *testing.T) {
	s := inboxStore(t)
	ctx := context.Background()
	chat := "123@s.whatsapp.net"
	if err := s.StoreChat(chat, "A", time.Now()); err != nil {
		t.Fatal(err)
	}
	m := Message{ID: "first", Live: true, ChatJID: chat, Timestamp: time.Now(), Content: "one", Filename: "a.pdf", MediaType: "document"}
	save := func() error { return s.StoreMessage(ctx, m, nil, nil, nil, 0) }
	for range 2 {
		if err := save(); err != nil {
			t.Fatal(err)
		}
	}
	p, e := s.ReadInbox(ctx, InboxQuery{})
	if e != nil || len(p.Messages) != 1 || p.Messages[0].Filename != "a.pdf" {
		t.Fatal(p, e)
	}
	if _, e = s.MarkDeletedForMe(ctx, chat, m.ID, time.Now()); e != nil {
		t.Fatal(e)
	}
	p, e = s.ReadInbox(ctx, InboxQuery{})
	if e != nil || len(p.Messages) != 0 {
		t.Fatal(p, e)
	}
	if _, e = s.db.Exec("CREATE TRIGGER broken BEFORE INSERT ON inbox BEGIN SELECT RAISE(FAIL,'blocked'); END"); e != nil {
		t.Fatal(e)
	}
	m.ID = "rollback"
	if save() == nil {
		t.Fatal("missing failure")
	}
	if got, e := s.messageInChat(ctx, m.ID, chat); got != nil || e != nil {
		t.Fatal(got, e)
	}
}
func TestOverlappingWindows(t *testing.T) {
	s := inboxStore(t)
	for _, id := range []string{"1", "2", "3"} {
		addLive(t, s, id, "123@s.whatsapp.net", id, false)
	}
	msgs, e := s.ListMessages(context.Background(), ListMessagesParams{IncludeContext: true})
	if e != nil || len(msgs) != 3 {
		t.Fatal(e, msgs)
	}
}

// Simulate an existing linked device's inbox before the unique index existed.
// Keep the original cursor position, including when an ID occurs in two chats.
func TestLegacyInboxMigration(t *testing.T) {
	s := inboxStore(t)
	ctx := t.Context()
	if _, err := s.db.Exec("DROP INDEX inbox_once; ALTER TABLE inbox DROP COLUMN authored_hash"); err != nil {
		t.Fatal(err)
	}
	for _, chat := range []string{"123@g.us", "123@g.us", "456@g.us", "123@g.us", "456@g.us"} {
		if err := s.AppendInbox(ctx, "shared", chat); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := applyInboxSchema(s.db); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AppendInbox(ctx, "shared", "123@g.us"); err != nil {
		t.Fatal(err)
	}
	if !columnExists(t, s.db, "inbox", "authored_hash") {
		t.Fatal("missing authored_hash after upgrade")
	}
	if s.HasOriginalText(ctx, Message{ID: "shared", ChatJID: "123@g.us", Content: "old", IsFromMe: true}) {
		t.Fatal("legacy row trusted")
	}
	var seq string
	if err := s.db.QueryRow("SELECT group_concat(seq, ',') FROM (SELECT seq FROM inbox ORDER BY seq)").Scan(&seq); err != nil || seq != "1,3" {
		t.Fatalf("surviving cursors %q, err %v", seq, err)
	}
	if err := s.AppendInbox(ctx, "next", "123@g.us"); err != nil {
		t.Fatal(err)
	}
	if cur, err := s.InboxCursor(ctx); err != nil || cur <= 5 {
		t.Fatalf("cursor reused after migration: %d, err %v", cur, err)
	}
}
