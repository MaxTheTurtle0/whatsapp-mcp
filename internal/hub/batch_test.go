package hub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/MaxTheTurtle0/whatsapp-mcp/internal/store"
	"go.mau.fi/whatsmeow/types"
)

func TestEventBatchBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		arrivals []int
		checks   []int
		expected []string
	}{
		{"self burst", []int{0, 1, 4, 13}, []int{13, 22, 23, 30}, []string{"[]", "[]", "[4]", "[4]"}},
		{"quiet gap", []int{0, 10, 11}, []int{15, 20, 21}, []string{"[1]", "[1]", "[1 2]"}},
		{"busy", []int{0, 8, 16, 24, 29, 31}, []int{29, 30, 31, 41}, []string{"[]", "[5]", "[5]", "[5 1]"}},
		{"size", []int{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, []int{0, 9, 10}, []string{"[10]", "[10]", "[10 2]"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a, key := fixture(t)
			ctx := t.Context()
			h.client.WA().Store.ID = &types.JID{User: "123", Server: types.DefaultUserServer, Device: 7}
			chat := "123@s.whatsapp.net"
			check(t, h.st.StoreChat(chat, "Self", time.Now()))
			var sizes []int
			seen := map[string]bool{}
			post := func(_ context.Context, _, _, _, id string, body []byte) ([]byte, error) {
				if strings.HasPrefix(id, "verify_") {
					return body, nil
				}
				var ev struct {
					Data struct {
						Messages []struct {
							Role string
							ID   string `json:"message_id"`
						}
					}
				}
				check(t, json.Unmarshal(body, &ev))
				for _, m := range ev.Data.Messages {
					if m.Role != "self" || seen[m.ID] || m.ID == "" {
						t.Fatal("wrong role or duplicate", m)
					}
					seen[m.ID] = true
				}
				sizes = append(sizes, len(ev.Data.Messages))
				return nil, nil
			}
			h.post = post
			sub := subscription{Name: eventName}
			sub.Delivery.Mode = "webhook"
			sub.Delivery.URL = "https://callback.example.org/test"
			sub.Delivery.Secret = "whsec_" + base64.StdEncoding.EncodeToString(secureBytes())
			_, err := h.eventRPC(ctx, a, "events/subscribe", encode(sub))
			check(t, err)
			base := time.Now().UTC().Truncate(time.Second)
			at := func(n int) time.Time { return base.Add(time.Duration(n) * time.Second) }
			insert := func(id string, sec int) {
				// Sender timestamps are intentionally unrelated to local arrival time.
				check(t, h.st.StoreMessage(ctx, store.Message{ID: id, ChatJID: chat, IsFromMe: true, Live: true, AuthoredText: true, Content: "note", Timestamp: base.Add(-time.Hour)}, nil, nil, nil, 0))
				_, err := h.db.Exec("UPDATE inbox SET received_at=? WHERE message_id=?", at(sec), id)
				check(t, err)
			}
			lookup := func(id string) string {
				return rpc(t, h, key, "tools/call", call{"get_message", object{"chat_jid": chat, "message_id": id}})
			}
			next := 0
			for i, sec := range tc.checks {
				for next < len(tc.arrivals) && tc.arrivals[next] <= sec {
					insert(fmt.Sprint(next), tc.arrivals[next])
					next++
				}
				if tc.name == "self burst" && i == 0 {
					if !strings.Contains(lookup("0"), `self_authored\":true`) {
						t.Fatal("self lookup", lookup("0"))
					}
					_, err := h.db.Exec("INSERT INTO outbound_ids VALUES('echo',unixepoch())")
					check(t, err)
					insert("echo", 19)
					if !strings.Contains(lookup("echo"), `self_authored\":false`) {
						t.Fatal("echo accepted")
					}
				}
				h.deliver(ctx, at(sec))
				if fmt.Sprint(sizes) != tc.expected[i] {
					t.Fatalf("at %d: %v, want %s", sec, sizes, tc.expected[i])
				}
				if i == 0 {
					h, err = New(h.st, h.client, h.mcp, h.cfg)
					check(t, err)
					h.post = post
				}
			}
			if len(seen) != len(tc.arrivals) {
				t.Fatal("missing messages", len(seen))
			}
		})
	}
}
