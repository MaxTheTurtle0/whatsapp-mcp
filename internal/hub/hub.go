// Package hub provides the managed server, sharing a store and WhatsApp
// connection with the daemon. Public RPC and operator HTTP use separate muxes.
package hub

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/MaxTheTurtle0/whatsapp-mcp/internal/client"
	wa "github.com/MaxTheTurtle0/whatsapp-mcp/internal/mcp"
	"github.com/MaxTheTurtle0/whatsapp-mcp/internal/store"
)

type object = map[string]any
type Config struct {
	Unavailable                      func() bool
	Origin, CallbackHosts, Redirects string
	MessageDays, MediaDays           int
	ReadOnly                         bool
	OperatorOrigin                   string
	LegacyURLs                       bool
}
type Hub struct {
	cfg    Config
	st     *store.Store
	db     *sql.DB
	client *client.Client
	mcp    *wa.Server
	admin  string
	post   webhookPost
}
type Agent struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Role    string `json:"role"`
	Chats   string `json:"chats"`
	Events  bool   `json:"events"`
	Writes  bool   `json:"writes"`
	Expires int64  `json:"-"`
}

const schema = `
CREATE TABLE IF NOT EXISTS agents(id TEXT PRIMARY KEY, name TEXT UNIQUE NOT NULL,role TEXT NOT NULL,chats TEXT NOT NULL,events INTEGER NOT NULL,writes INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS credentials(hash TEXT PRIMARY KEY,agent TEXT REFERENCES agents(id) ON DELETE CASCADE,kind TEXT,expires INTEGER,client TEXT,redirect TEXT,challenge TEXT);
CREATE TABLE IF NOT EXISTS activity(at INTEGER,agent TEXT,action TEXT,outcome TEXT,ms INTEGER);
CREATE INDEX IF NOT EXISTS activity_time ON activity(at);
CREATE TABLE IF NOT EXISTS outbound_ids(message TEXT PRIMARY KEY, created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS sends(agent TEXT,request TEXT,fingerprint TEXT,outcome TEXT,message TEXT,created INTEGER,retry INTEGER DEFAULT 0,PRIMARY KEY(agent,request));
CREATE TABLE IF NOT EXISTS subscriptions(id TEXT PRIMARY KEY,agent TEXT REFERENCES agents(id) ON DELETE CASCADE,uri TEXT,secret TEXT,chat TEXT,expires INTEGER,cursor INTEGER,attempts INTEGER DEFAULT 0,due INTEGER DEFAULT 0,verified INTEGER DEFAULT 0,pending BLOB);
UPDATE sends SET outcome='uncertain' WHERE outcome='dispatching';
`

func random() string { return base64.RawURLEncoding.EncodeToString(secureBytes()) }
func secureBytes() []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}
func hash(s string) string {
	b := sha256.Sum256([]byte(s))
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func jsonOut(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func New(st *store.Store, c *client.Client, s *wa.Server, cfg Config) (*Hub, error) {
	for _, origin := range []string{cfg.Origin, cfg.OperatorOrigin} {
		if origin == "" {
			continue
		}
		u, e := url.Parse(origin)
		if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || origin != "https://"+u.Host {
			return nil, errors.New("Each configured origin must be an HTTPS origin without a trailing slash")
		}
	}
	if cfg.OperatorOrigin != "" && cfg.OperatorOrigin == cfg.Origin {
		return nil, errors.New("use a separate private origin for the dashboard")
	}
	if cfg.MessageDays < 0 || cfg.MediaDays < 0 {
		return nil, errors.New("invalid retention")
	}
	if _, err := st.DB().Exec(schema); err != nil {
		return nil, err
	}
	p := filepath.Join(st.Dir(), "admin.key")
	key, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		key = []byte(random() + "\n")
		err = os.WriteFile(p, key, 0600)
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(key))) < 40 {
		return nil, errors.New("invalid admin.key")
	}
	h := &Hub{cfg: cfg, db: st.DB(), st: st, client: c, mcp: s, admin: hash(strings.TrimSpace(string(key)))}
	st.ManagedReads()
	h.post = h.postWebhook
	return h, nil
}
func (h *Hub) log(agent, action, outcome string, start time.Time) {
	if _, e := h.db.Exec("INSERT INTO activity VALUES(unixepoch(),?,?,?,?)", agent, action, outcome, time.Since(start).Milliseconds()); e != nil {
		h.st.RecordDiagnostic("audit_error")
	}
}

var nameRE = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_. -]{0,47}$")
var chatRE = regexp.MustCompile("^[0-9]+(@s[.]whatsapp[.]net|@lid|(-[0-9]+)?@g[.]us)$")

func chatID(raw string) string {
	id, e := client.NormalizeRecipient(raw)
	if e != nil {
		return ""
	}
	if !strings.Contains(id, "@") {
		id += "@s.whatsapp.net"
	}
	if !chatRE.MatchString(id) {
		return ""
	}
	return id
}
func (a Agent) allows(jid string) bool {
	return a.Chats == "" || (jid != "" && strings.Contains(","+a.Chats+",", ","+jid+","))
}
func (h *Hub) saveAgent(a Agent) (string, error) {
	if !nameRE.MatchString(a.Name) || (a.Role != "reader" && a.Role != "messenger" && a.Role != "admin") {
		return "", errors.New("invalid name or role")
	}
	if a.Chats != "" {
		list := strings.Split(a.Chats, ",")
		for i, s := range list {
			list[i] = chatID(s)
			if list[i] == "" {
				return "", errors.New("invalid chat ID")
			}
		}
		a.Chats = strings.Join(list, ",")
	}
	if a.Role == "reader" || h.cfg.ReadOnly {
		a.Writes = false
	}
	tx, e := h.db.Begin()
	if e != nil {
		return "", e
	}
	defer tx.Rollback()
	var token string
	if a.ID == "" {
		a.ID = random()
		token = random()
		_, e = tx.Exec("INSERT INTO agents VALUES(?,?,?,?,?,?)", a.ID, a.Name, a.Role, a.Chats, a.Events, a.Writes)
		if e == nil {
			_, e = tx.Exec("INSERT INTO credentials VALUES(?,?,'key',0,'','','')", hash(token), a.ID)
		}
	} else {
		var res sql.Result
		res, e = tx.Exec("UPDATE agents SET name=?,role=?,chats=?,events=?,writes=? WHERE id=?", a.Name, a.Role, a.Chats, a.Events, a.Writes, a.ID)
		if e == nil {
			if n, _ := res.RowsAffected(); n == 0 {
				return "", errors.New("unknown agent")
			}
		}
		if e == nil {
			_, e = tx.Exec("DELETE FROM subscriptions WHERE agent=? AND (?=0 OR EXISTS (SELECT 1 FROM agents WHERE id=? AND chats!='' AND instr(','||chats||',',','||chat||',')=0))", a.ID, a.Events, a.ID)
		}
	}
	if e != nil {
		return "", e
	}
	return token, tx.Commit()
}
func (h *Hub) authenticate(token string) (Agent, error) {
	return h.lookup(token, "key", "access")
}
func (h *Hub) lookup(token, first, second string) (Agent, error) {
	var a Agent
	e := h.db.QueryRow(`SELECT a.id,a.name,a.role,a.chats,a.events,a.writes,c.expires FROM credentials c JOIN agents a ON a.id=c.agent WHERE c.hash=? AND c.kind IN (?,?) AND (c.expires=0 OR c.expires>unixepoch())`, hash(token), first, second).Scan(&a.ID, &a.Name, &a.Role, &a.Chats, &a.Events, &a.Writes, &a.Expires)
	return a, e
}
func (h *Hub) blocked() bool { return h.cfg.Unavailable != nil && h.cfg.Unavailable() }
func (h *Hub) Public() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mcp", h.rpc)
	// Only explicitly migrated URL credentials can use this transitional route.
	// Never allow a normal bearer or OAuth token in a URL.
	if h.cfg.LegacyURLs {
		mux.HandleFunc("POST /mcp/{legacy}", h.rpc)
	}
	mux.HandleFunc("GET /mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			h.challenge(w)
			return
		}
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
	if h.cfg.Origin != "" {
		h.oauthRoutes(mux)
	}
	return http.MaxBytesHandler(mux, 24<<20)
}
func (h *Hub) Run(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	cleanup := time.NewTicker(time.Hour)
	defer cleanup.Stop()
	h.prune()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			h.deliver(ctx, time.Now())
		case <-cleanup.C:
			h.prune()
		}
	}
}
