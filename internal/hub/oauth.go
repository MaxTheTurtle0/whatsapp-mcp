package hub

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Public clients use S256 PKCE and an operator-issued, single-use grant.
// No long-lived bearer token is sent through a browser redirect.
const scope = "whatsapp"

var challengeRE = regexp.MustCompile("^[a-zA-Z0-9_-]{43}$")
var verifierRE = regexp.MustCompile("^[a-zA-Z0-9._~-]{43,128}$")
var consent = template.Must(template.New("connect").Parse(`<!doctype html><meta name="viewport" content="width=device-width"><title>Connect WhatsApp</title>
<style>body{max-width:28rem;margin:10vh auto;padding:24px;font:17px/1.5 sans-serif;color:#142e26;background:#f3f6f1}input,button{box-sizing:border-box;width:100%;padding:14px;border:1px solid #87978f;border-radius:8px;font:inherit;margin-top:8px}button{background:#145842;color:white}</style>
<h1>Connect WhatsApp</h1><p>Grant the agent's permissions to <b>{{.}}</b>. Only continue if you started this connection.</p>
<form method="post"><label>One-time code from the private dashboard<input type="password" name="grant" required autocomplete="off"></label><button>Authorise connection</button></form>`))

func (h *Hub) oauthRoutes(m *http.ServeMux) {
	base := h.cfg.Origin
	resource := func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, object{"resource": base + "/mcp", "authorization_servers": []string{base}, "scopes_supported": []string{scope}, "bearer_methods_supported": []string{"header"}})
	}
	m.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", resource)
	m.HandleFunc("GET /.well-known/oauth-protected-resource", resource)
	m.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, object{"issuer": base, "authorization_endpoint": base + "/authorize", "registration_endpoint": base + "/register", "token_endpoint": base + "/token", "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "token_endpoint_auth_methods_supported": []string{"none"}, "code_challenge_methods_supported": []string{"S256"}, "authorization_response_iss_parameter_supported": true, "scopes_supported": []string{scope}})
	})
	m.Handle("POST /register", http.MaxBytesHandler(http.HandlerFunc(h.register), 16384))
	m.Handle("GET /authorize", http.HandlerFunc(h.authorize))
	m.Handle("POST /authorize", http.MaxBytesHandler(http.HandlerFunc(h.authorize), 8192))
	m.Handle("POST /token", http.MaxBytesHandler(http.HandlerFunc(h.exchange), 8192))
}
func (h *Hub) validRedirect(redirect string) bool {
	u, e := url.Parse(redirect)
	return e == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.Fragment == "" && slices.Contains(strings.Split(h.cfg.Redirects, ","), redirect)
}
func (h *Hub) register(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Redirects []string `json:"redirect_uris"`
		Method    string   `json:"token_endpoint_auth_method"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Redirects) != 1 || !h.validRedirect(body.Redirects[0]) || (body.Method != "" && body.Method != "none") {
		jsonOut(w, 400, object{"error": "invalid_client_metadata"})
		return
	}
	// A deterministic public client identifier is bound to the exact approved URI.
	jsonOut(w, 201, object{"client_id": hash(body.Redirects[0]), "redirect_uris": body.Redirects, "token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}})
}
func (h *Hub) authorize(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// no-referrer makes browsers send Origin: null on the form POST.
	// Keep the same-origin check and suppress the external callback Referer.
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	q := r.URL.Query()
	redirect, client, challenge := q.Get("redirect_uri"), q.Get("client_id"), q.Get("code_challenge")
	if !h.validRedirect(redirect) || client != hash(redirect) || !challengeRE.MatchString(challenge) || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" || q.Get("resource") != h.cfg.Origin+"/mcp" || (q.Get("scope") != "" && q.Get("scope") != scope) {
		http.Error(w, "invalid authorization request", 400)
		return
	}
	dest, _ := url.Parse(redirect)
	if r.Method == "GET" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = consent.Execute(w, dest.Host)
		return
	}
	if r.Header.Get("Origin") != h.cfg.Origin || r.ParseForm() != nil {
		http.Error(w, "invalid origin", 403)
		return
	}
	code := random()
	res, e := h.db.Exec(`UPDATE credentials SET hash=?,kind='code',expires=unixepoch()+90,client=?,redirect=?,challenge=? WHERE kind='grant' AND hash=? AND expires>unixepoch()`, hash(code), client, redirect, challenge, hash(r.PostForm.Get("grant")))
	if e != nil {
		http.Error(w, "unavailable", 503)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		http.Error(w, "code expired or invalid", 403)
		return
	}
	args := dest.Query()
	args.Set("code", code)
	args.Set("iss", h.cfg.Origin)
	args.Set("state", q.Get("state"))
	dest.RawQuery = args.Encode()
	http.Redirect(w, r, dest.String(), 303)
}
func (h *Hub) connectCode(agent string) (string, error) {
	code := random()
	_, e := h.db.Exec("INSERT INTO credentials VALUES(?,?,'grant',unixepoch()+300,'','','')", hash(code), agent)
	return code, e
}
func (h *Hub) exchange(w http.ResponseWriter, r *http.Request) {
	reject := func() { jsonOut(w, 400, object{"error": "invalid_grant"}) }
	if r.ParseForm() != nil {
		reject()
		return
	}
	form := r.PostForm
	if form.Get("resource") != h.cfg.Origin+"/mcp" || form.Get("client_id") == "" {
		reject()
		return
	}
	kind, secret := "code", form.Get("code")
	switch form.Get("grant_type") {
	case "authorization_code":
	case "refresh_token":
		kind = "refresh"
		secret = form.Get("refresh_token")
	default:
		reject()
		return
	}
	tx, err := h.db.BeginTx(r.Context(), &sql.TxOptions{})
	if err != nil {
		reject()
		return
	}
	defer tx.Rollback()
	var agent, redirect, challenge string
	err = tx.QueryRow("DELETE FROM credentials WHERE hash=? AND client=? AND kind=? AND expires>unixepoch() RETURNING agent,redirect,challenge", hash(secret), form.Get("client_id"), kind).Scan(&agent, &redirect, &challenge)
	verifier := form.Get("code_verifier")
	if err != nil || !h.validRedirect(redirect) || (kind == "code" && (redirect != form.Get("redirect_uri") || !verifierRE.MatchString(verifier) || subtle.ConstantTimeCompare([]byte(hash(verifier)), []byte(challenge)) != 1)) {
		reject()
		return
	}
	access, refresh := random(), random()
	for k, token := range map[string]string{"access": access, "refresh": refresh} {
		ttl := time.Hour
		if k == "refresh" {
			ttl = 30 * 24 * time.Hour
		}
		if _, err = tx.Exec("INSERT INTO credentials VALUES(?,?,?,?,?,?,'')", hash(token), agent, k, time.Now().Add(ttl).Unix(), form.Get("client_id"), redirect); err != nil {
			reject()
			return
		}
	}
	if tx.Commit() != nil {
		reject()
		return
	}
	jsonOut(w, 200, object{"token_type": "Bearer", "access_token": access, "refresh_token": refresh, "scope": scope, "expires_in": 3600})
}
