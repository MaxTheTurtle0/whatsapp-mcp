package hub

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"

	wa "github.com/MaxTheTurtle0/whatsapp-mcp/internal/mcp"
)

//go:embed web/*
var assets embed.FS

func (h *Hub) Private(pair http.Handler) http.Handler {
	static, _ := fs.Sub(assets, "web")
	files := http.FileServer(http.FS(static))
	var mu sync.Mutex
	sessions := map[string]time.Time{}
	type pairTicket struct {
		session string
		until   time.Time
	}
	tickets := map[string]pairTicket{}
	protection := http.NewCrossOriginProtection()
	if h.cfg.OperatorOrigin != "" {
		_ = protection.AddTrustedOrigin(h.cfg.OperatorOrigin)
	}
	return protection.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		path := r.URL.Path
		if path == "/healthz" || path == "/readyz" {
			pair.ServeHTTP(w, r)
			return
		}
		if path == "/" || path == "/app.js" || path == "/style.css" || path == "/icon.svg" {
			w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'; style-src 'self' 'unsafe-inline'")
			files.ServeHTTP(w, r)
			return
		}
		if r.Method == "POST" && strings.HasPrefix(path, "/api/") && r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "JSON required", 415)
			return
		}
		if path == "/api/login" && r.Method == "POST" {
			var data struct{ Key string }
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&data) != nil || subtle.ConstantTimeCompare([]byte(hash(strings.TrimSpace(data.Key))), []byte(h.admin)) != 1 {
				http.Error(w, "invalid administrator key", 401)
				return
			}
			token := random()
			mu.Lock()
			for k, t := range sessions {
				if time.Now().After(t) {
					delete(sessions, k)
				}
			}
			sessions[hash(token)] = time.Now().Add(8 * time.Hour)
			mu.Unlock()
			// A cookie alone would also be sent to unrelated services on
			// other ports of the same tailnet hostname.
			jsonOut(w, 200, object{"ok": true, "session": token})
			return
		}
		pairing := path == "/pair" || strings.HasPrefix(path, "/pair/")
		session, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		id := hash(session)
		if !bearer {
			id = ""
		}
		mu.Lock()
		for k, v := range tickets {
			if time.Now().After(v.until) {
				delete(tickets, k)
			}
		}
		if pairing {
			id = ""
			if c, e := r.Cookie("wa_pair"); e == nil {
				id = tickets[hash(c.Value)].session
			}
		}
		valid := time.Now().Before(sessions[id])
		if path == "/api/logout" && r.Method == "POST" {
			delete(sessions, id)
		}
		if valid && path == "/api/pair" && r.Method == "POST" {
			pin := random()
			tickets[hash(pin)] = pairTicket{id, time.Now().Add(5 * time.Minute)}
			mu.Unlock()
			http.SetCookie(w, &http.Cookie{Name: "wa_pair", Value: pin, Path: "/pair", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || strings.HasPrefix(r.Header.Get("Origin"), "https://"), MaxAge: 300})
			jsonOut(w, 200, object{"ok": true})
			return
		}
		mu.Unlock()
		if !valid {
			http.Error(w, "login required", 401)
			return
		}
		if pairing {
			pair.ServeHTTP(w, r)
			return
		}
		if path == "/api/status" && r.Method == "GET" {
			h.status(w)
			return
		}
		if r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		var a Agent
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&a) != nil {
			http.Error(w, "invalid JSON", 400)
			return
		}
		var e error
		var token string
		switch path {
		case "/api/logout":
		case "/api/save":
			token, e = h.saveAgent(a)
		case "/api/connect":
			token, e = h.connectCode(a.ID)
		case "/api/revoke":
			_, e = h.db.Exec("DELETE FROM agents WHERE id=?", a.ID)
		default:
			http.NotFound(w, r)
			return
		}
		if e != nil {
			http.Error(w, "Check the name, role and chat IDs. Names must be unique.", 400)
			return
		}
		h.log("Operator", strings.TrimPrefix(path, "/api/"), "ok", time.Now())
		jsonOut(w, 200, object{"token": token})
	}))
}

func (h *Hub) status(w http.ResponseWriter) {
	agents := []Agent{}
	rows, err := h.db.Query("SELECT id,name,role,chats,events,writes FROM agents ORDER BY name")
	if err != nil {
		http.Error(w, "data unavailable", 503)
		return
	}
	for rows.Next() {
		var a Agent
		if rows.Scan(&a.ID, &a.Name, &a.Role, &a.Chats, &a.Events, &a.Writes) == nil {
			agents = append(agents, a)
		}
	}
	rows.Close()
	data := object{"agents": agents, "version": wa.Version, "origin": h.cfg.Origin, "readonly": h.cfg.ReadOnly, "events": h.cfg.CallbackHosts != "", "message_days": h.cfg.MessageDays, "media_days": h.cfg.MediaDays}
	if h.client != nil {
		data["connected"] = h.client.IsConnected()
		data["paired"] = h.client.IsLoggedIn()
		data["connection"] = h.client.ConnectionStatus()
	}
	for k, query := range map[string]string{
		"activity":      "SELECT at,agent,action,outcome,ms FROM activity ORDER BY rowid DESC LIMIT 50",
		"traffic":       "SELECT at/3600 AS hour,count(*) AS total FROM activity WHERE at>=unixepoch()-86400 GROUP BY hour",
		"diagnostics":   "SELECT kind,count,last_at FROM diagnostics ORDER BY last_at DESC",
		"subscriptions": "SELECT agent,expires,attempts FROM subscriptions WHERE expires>unixepoch()",
	} {
		entries := []object{}
		rows, e := h.db.Query(query)
		if e != nil {
			http.Error(w, "status unavailable", 503)
			return
		}
		keys, _ := rows.Columns()
		for rows.Next() {
			values := make([]any, len(keys))
			for i := range values {
				values[i] = new(any)
			}
			if rows.Scan(values...) != nil {
				continue
			}
			item := object{}
			for i, key := range keys {
				item[key] = *values[i].(*any)
			}
			entries = append(entries, item)
		}
		rows.Close()
		data[k] = entries
	}
	jsonOut(w, 200, data)
}
