package hub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MaxTheTurtle0/whatsapp-mcp/internal/client"
	wa "github.com/MaxTheTurtle0/whatsapp-mcp/internal/mcp"
	"github.com/MaxTheTurtle0/whatsapp-mcp/internal/store"
)

func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func fixture(t *testing.T) (*Hub, Agent, string) {
	t.Helper()
	dir := t.TempDir()
	s, e := store.Open(dir)
	check(t, e)
	t.Cleanup(func() { s.Close() })
	c, e := client.New(t.Context(), client.Config{Store: s, StoreDir: dir, OfflineInit: true})
	check(t, e)
	t.Cleanup(c.Disconnect)
	h, e := New(s, c, wa.NewServer(c, nil, false), Config{Origin: "https://wa.example.org", Redirects: "https://chatgpt.com/connector_platform_oauth_redirect", CallbackHosts: "callback.example.org"})
	check(t, e)
	tok, e := h.saveAgent(Agent{Name: "Test", Role: "messenger", Writes: true, Events: true})
	check(t, e)
	a, e := h.authenticate(tok)
	check(t, e)
	return h, a, tok
}
func rpc(t *testing.T, h *Hub, tok, method string, params any) string {
	t.Helper()
	r := httptest.NewRequest("POST", "/mcp", bytes.NewReader(encode(object{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})))
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.Public().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	return w.Body.String()
}
func TestBoundariesAndRead(t *testing.T) {
	h, a, key := fixture(t)
	for _, path := range []string{"/pair", "/", "/api/status", "/pair/qr.png"} {
		w := httptest.NewRecorder()
		h.Public().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 404 {
			t.Fatal(path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.Public().ServeHTTP(w, httptest.NewRequest("POST", "/mcp", nil))
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
	res := rpc(t, h, key, "tools/list", object{})
	for _, term := range []string{"media_base64", "request_id", "get_send_status", "cursor", "read_attachment"} {
		if !strings.Contains(res, term) {
			t.Fatal(term)
		}
	}
	for _, term := range []string{"pairing_status", "delete_message", "output_path", "media_path"} {
		if strings.Contains(res, `"name":"`+term+`"`) {
			t.Fatal(term)
		}
	}
	res = rpc(t, h, key, "tools/call", call{"get_status", object{}})
	if !strings.Contains(res, "paired") {
		t.Fatal(res)
	}
	save := func(id, chat string) {
		check(t, h.st.StoreChat(chat, "A", time.Now()))
		check(t, h.st.StoreMessage(t.Context(), store.Message{ID: id, ChatJID: chat, Sender: "123", Content: "privatebody" + id, Timestamp: time.Now(), Live: true}, nil, nil, nil, 0))
	}
	save("one", "123@s.whatsapp.net")
	save("two", "456@s.whatsapp.net")
	a.Chats = "123"
	a.Role = "reader"
	_, e := h.saveAgent(a)
	check(t, e)
	for _, name := range []string{"send_message", "get_message_context", "list_chats", "search_contacts"} {
		if !strings.Contains(rpc(t, h, key, "tools/call", call{name, object{}}), "unavailable") {
			t.Fatal(name)
		}
	}
	for _, jid := range []string{"", "456", "nonsense"} {
		if !strings.Contains(rpc(t, h, key, "tools/call", call{"list_messages", object{"chat_jid": jid}}), "unavailable") {
			t.Fatal(jid)
		}
	}
	get := func() string { return rpc(t, h, key, "tools/call", call{"list_messages", object{"chat_jid": "123"}}) }
	res = get()
	if !strings.Contains(res, "privatebodyone") || strings.Contains(res, "privatebodytwo") {
		t.Fatal(res)
	}
	_, e = h.db.Exec("UPDATE messages SET revoked_at=CURRENT_TIMESTAMP")
	check(t, e)
	if strings.Contains(get(), "privatebody") {
		t.Fatal("revoked content")
	}
	_, e = h.db.Exec("DELETE FROM agents")
	check(t, e)
	if _, e = h.authenticate(key); e == nil {
		t.Fatal("revoked key accepted")
	}
}
func TestSubscriptionRetryRestartAndPause(t *testing.T) {
	h, a, _ := fixture(t)
	ctx := t.Context()
	secret := "whsec_" + base64.StdEncoding.EncodeToString(secureBytes())
	sub := subscription{Name: eventName}
	sub.Delivery.Mode = "webhook"
	sub.Delivery.URL = "https://callback.example.org/notify"
	sub.Delivery.Secret = secret
	var payload []byte
	var attempts int
	post := func(ctx context.Context, uri, secret, sid, id string, data []byte) ([]byte, error) {
		if strings.HasPrefix(id, "verify_") {
			return data, nil
		}
		attempts++
		if attempts == 1 {
			payload = data
			return nil, errors.New("retry")
		}
		if !bytes.Equal(data, payload) {
			t.Fatal("retry changed payload")
		}
		return nil, nil
	}
	h.post = post
	_, e := h.eventRPC(ctx, a, "events/subscribe", encode(sub))
	check(t, e)
	chat := "123@s.whatsapp.net"
	check(t, h.st.StoreChat(chat, "A", time.Now()))
	for _, id := range []string{"incoming1", "incoming2", "outgoing", "history"} {
		check(t, h.st.StoreMessage(ctx, store.Message{ID: id, ChatJID: chat, IsFromMe: id == "outgoing", Live: id != "history", Timestamp: time.Now(), Content: "untrusted"}, nil, nil, nil, 0))
	}
	h.deliver(ctx, time.Now().Add(batchQuiet))
	if attempts != 1 || bytes.Contains(payload, []byte("untrusted")) || bytes.Contains(payload, []byte("outgoing")) || bytes.Contains(payload, []byte("history")) || bytes.Count(payload, []byte("incoming")) != 2 {
		t.Fatal(string(payload))
	}
	h, e = New(h.st, h.client, h.mcp, h.cfg)
	check(t, e)
	h.post = post
	_, e = h.db.Exec("UPDATE subscriptions SET due=0")
	check(t, e)
	h.deliver(ctx, time.Now().Add(batchQuiet))
	h.deliver(ctx, time.Now().Add(batchQuiet))
	if attempts != 2 {
		t.Fatal(attempts)
	}
	a.Events = false
	_, e = h.saveAgent(a)
	check(t, e)
	var n int
	check(t, h.db.QueryRow("SELECT count(*) FROM subscriptions").Scan(&n))
	if n != 0 {
		t.Fatal(n)
	}
}
func TestSendLedger(t *testing.T) {
	h, a, key := fixture(t)
	args := object{"recipient": "123@s.whatsapp.net", "message": "hello"}
	c := call{"send_message", args}
	fp := hash(string(encode(c)))
	_, e := h.db.Exec("INSERT INTO sends VALUES(?,?,?,'sent','abc',unixepoch(),0)", a.ID, "req", fp)
	check(t, e)
	h.st.RecordReceipt("abc", "read", time.Now())
	args["request_id"] = "req"
	res := rpc(t, h, key, "tools/call", c)
	if !strings.Contains(res, "read_at") || !strings.Contains(res, "abc") {
		t.Fatal(res)
	}
	args["message"] = "different"
	if !strings.Contains(rpc(t, h, key, "tools/call", c), "different arguments") {
		t.Fatal("request collision")
	}
	_, e = h.db.Exec("UPDATE sends SET outcome='dispatching'")
	check(t, e)
	h, e = New(h.st, h.client, h.mcp, h.cfg)
	check(t, e)
	args["message"] = "hello"
	if !strings.Contains(rpc(t, h, key, "tools/call", c), "uncertain") {
		t.Fatal("uncertain send replayed")
	}
	res = rpc(t, h, key, "tools/call", call{"send_message", object{"recipient": "123", "message": "test"}})
	if !strings.Contains(res, "failed") {
		t.Fatal(res)
	}
}
func TestOAuth(t *testing.T) {
	h, a, _ := fixture(t)
	req := func(path string, data url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(data.Encode()))
		r.Header.Set("Origin", h.cfg.Origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.Public().ServeHTTP(w, r)
		return w
	}
	grant, e := h.connectCode(a.ID)
	check(t, e)
	verifier := random()
	clientID := hash(h.cfg.Redirects)
	q := url.Values{"client_id": {clientID}, "redirect_uri": {h.cfg.Redirects}, "code_challenge": {hash(verifier)}, "code_challenge_method": {"S256"}, "response_type": {"code"}, "resource": {h.cfg.Origin + "/mcp"}, "state": {"xyz"}}
	path := "/authorize?" + q.Encode()
	page := httptest.NewRecorder()
	h.Public().ServeHTTP(page, httptest.NewRequest("GET", path, nil))
	if page.Code != 200 || page.Header().Get("Referrer-Policy") != "same-origin" {
		t.Fatal("authorization form policy")
	}
	form := url.Values{"grant": {grant}}
	for _, origin := range []string{"null", "", "https://different.example.org"} {
		r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.Public().ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("untrusted form origin accepted")
		}
	}
	w := req(path, form)
	if w.Code != 303 || req(path, form).Code != 403 {
		t.Fatal(w.Code)
	}
	u, e := url.Parse(w.Header().Get("Location"))
	check(t, e)
	if u.Query().Get("iss") != h.cfg.Origin || u.Query().Get("state") != "xyz" {
		t.Fatal("redirect mismatch")
	}
	q.Set("code", u.Query().Get("code"))
	q.Set("grant_type", "authorization_code")
	q.Set("code_verifier", random())
	if req("/token", q).Code != 400 {
		t.Fatal("wrong proof accepted")
	}
	q.Set("code_verifier", verifier)
	w = req("/token", q)
	if w.Code != 200 || req("/token", q).Code != 400 {
		t.Fatal("code replay", w.Code)
	}
	var pair object
	check(t, json.Unmarshal(w.Body.Bytes(), &pair))
	_, e = h.authenticate(textArg(pair, "access_token"))
	check(t, e)
	q.Set("grant_type", "refresh_token")
	q.Set("refresh_token", textArg(pair, "refresh_token"))
	if req("/token", q).Code != 200 || req("/token", q).Code != 400 {
		t.Fatal("refresh rotation")
	}
}
func TestChunkAndRetention(t *testing.T) {
	h, _, _ := fixture(t)
	chat := "123@s.whatsapp.net"
	check(t, h.st.StoreChat(chat, "A", time.Now()))
	check(t, h.st.StoreMessage(t.Context(), store.Message{ChatJID: chat, ID: "old", Live: true, Timestamp: time.Now().Add(-72 * time.Hour), Content: "expired"}, nil, nil, nil, 0))
	check(t, h.st.PruneMessages(1))
	p, e := h.st.ReadInbox(t.Context(), store.InboxQuery{})
	check(t, e)
	if len(p.Messages) != 0 {
		t.Fatal("expired inbox row")
	}
	path := filepath.Join(t.TempDir(), "file")
	check(t, os.WriteFile(path, bytes.Repeat([]byte{7}, 11<<20), 0600))
	res, status := chunk(path, "file", (11<<20)-2)
	if status != "ok" || !strings.Contains(string(encode(res)), "Bwc=") {
		t.Fatal(status)
	}
}

func TestEventLookupAndAuthority(t *testing.T) {
	h, a, key := fixture(t)
	ctx := t.Context()
	for _, chat := range []string{"123@s.whatsapp.net", "456@s.whatsapp.net"} {
		check(t, h.st.StoreChat(chat, "A", time.Now()))
		check(t, h.st.StoreMessage(ctx, store.Message{ID: "same", ChatJID: chat, Timestamp: time.Now(), Content: "only-" + chat}, nil, nil, nil, 0))
	}
	a.Chats = "123"
	_, e := h.saveAgent(a)
	check(t, e)
	get := func(chat string) string {
		return rpc(t, h, key, "tools/call", call{"get_message", object{"chat_jid": chat, "message_id": "same"}})
	}
	if got := get("123"); !strings.Contains(got, "only-123") || strings.Contains(got, "only-456") {
		t.Fatal(got)
	}
	if got := get("456"); !strings.Contains(got, "unavailable") {
		t.Fatal(got)
	}
	_, e = h.st.MarkDeletedForMe(ctx, "123@s.whatsapp.net", "same", time.Now())
	check(t, e)
	if strings.Contains(get("123"), "only-123") {
		t.Fatal("hidden message returned")
	}
	h.cfg.Unavailable = func() bool { return true }
	w := httptest.NewRecorder()
	h.Public().ServeHTTP(w, httptest.NewRequest("POST", "/mcp", nil))
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
}
func TestWebhookSignature(t *testing.T) {
	data := []byte("sample")
	secret := "whsec_" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	hdr, e := signedHeaders(secret, "sub", "evt", data, time.Unix(1600000000, 0))
	check(t, e)
	if hdr.Get("webhook-signature") != "v1,Di3iA/u2Wlv7HS78UyiyNy1vb0LtlhgAXXmFjFRgahQ=" || hdr.Get("X-MCP-Subscription-Id") != "sub" {
		t.Fatal("wrong standard webhook signature")
	}
}

func TestEchoAfterCrash(t *testing.T) {
	h, _, _ := fixture(t)
	_, err := h.db.Exec("INSERT INTO outbound_ids VALUES('reserved',unixepoch())")
	check(t, err)
	h, err = New(h.st, h.client, h.mcp, h.cfg)
	check(t, err)
	for _, id := range []string{"reserved", "phone"} {
		sent, err := h.agentSent(t.Context(), id)
		check(t, err)
		if sent != (id == "reserved") {
			t.Fatal(id, sent)
		}
	}
}

func TestLegacyMigrationIsolation(t *testing.T) {
	h, a, _ := fixture(t)
	legacy := strings.Repeat("a", 64)
	bearer := strings.Repeat("b", 64)
	for cred, kind := range map[string]string{legacy: "legacy_url", bearer: "key"} {
		_, err := h.db.Exec("INSERT INTO credentials VALUES(?,?,?,0,'','','')", hash(cred), a.ID, kind)
		check(t, err)
	}
	request := func(host, token, auth string) int {
		r := httptest.NewRequest("POST", "https://"+host+"/mcp/"+token, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		h.Public().ServeHTTP(w, r)
		return w.Code
	}
	const host = "wa.example.org"
	if request(host, legacy, "") != 404 {
		t.Fatal("enabled by default")
	}
	h.cfg.LegacyURLs = true
	if request(host, legacy, "") != 200 || request(host, bearer, "") != 401 || request(host, legacy, bearer) != 404 || request("other.example.org", legacy, "") != 404 {
		t.Fatal("legacy endpoint isolation")
	}
	if _, err := h.authenticate(legacy); err == nil {
		t.Fatal("accepted URL secret as bearer")
	}
	_, err := h.db.Exec("DELETE FROM agents WHERE id=?", a.ID)
	check(t, err)
	if request(host, legacy, "") != 401 {
		t.Fatal("revoked credential accepted")
	}
}

func TestPrivateOriginAndPairTicket(t *testing.T) {
	h, _, _ := fixture(t)
	h.cfg.OperatorOrigin = "https://private.example.org:8444"
	mux := h.Private(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	key, err := os.ReadFile(filepath.Join(h.st.Dir(), "admin.key"))
	check(t, err)
	req := func(path, token, origin string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, bytes.NewReader(encode(object{"key": string(key)})))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	origin := h.cfg.OperatorOrigin
	if req("/api/login", "", h.cfg.Origin, nil).Code != 403 {
		t.Fatal("wrong origin")
	}
	w := req("/api/login", "", origin, nil)
	var data object
	check(t, json.Unmarshal(w.Body.Bytes(), &data))
	token := textArg(data, "session")
	if token == "" || len(w.Result().Cookies()) != 0 {
		t.Fatal("admin session in cookie or missing")
	}
	w = req("/api/pair", token, origin, nil)
	if len(w.Result().Cookies()) != 1 {
		t.Fatal("pair ticket missing")
	}
	ticket := w.Result().Cookies()[0]
	if !ticket.Secure || ticket.Path != "/pair" || req("/pair", "", origin, ticket).Code != 204 || req("/api/save", "", origin, ticket).Code != 401 {
		t.Fatal("pair auth")
	}
	if req("/api/logout", token, origin, nil).Code != 200 || req("/pair", "", origin, ticket).Code != 401 {
		t.Fatal("session still valid")
	}
}
