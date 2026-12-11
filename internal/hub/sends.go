package hub

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"io"
	"math"
	"os"
	"time"

	"github.com/MaxTheTurtle0/whatsapp-mcp/internal/client"
)

func (h *Hub) sendStatus(a Agent, id string) (object, string) {
	var state, msg string
	var delivered, seen sql.NullInt64
	var retry int64
	err := h.db.QueryRow(`SELECT outcome,message,coalesce(delivered,0),coalesce(seen,0),max(0,retry-unixepoch()) FROM sends LEFT JOIN receipts ON message_id=message WHERE agent=? AND request=?`, a.ID, id).Scan(&state, &msg, &delivered, &seen, &retry)
	if err != nil {
		return denied("unknown request"), "failed"
	}
	data := object{"request_id": id, "outcome": state, "message_id": msg, "Success": state == "sent", "ID": msg}
	if retry > 0 {
		data["retry_after_seconds"] = retry
	}
	if delivered.Int64 > 0 {
		data["delivered_at"] = time.Unix(delivered.Int64, 0).UTC()
	}
	if seen.Int64 > 0 {
		data["read_at"] = time.Unix(seen.Int64, 0).UTC()
	}
	return result(data, state != "sent"), state
}
func (h *Hub) send(ctx context.Context, a Agent, c call) (object, string) {
	id := textArg(c.Args, "request_id")
	if _, ok := c.Args["request_id"]; ok && (len(id) < 1 || len(id) > 128) {
		return denied("invalid request_id"), "failed"
	}
	delete(c.Args, "request_id")
	fingerprint := hash(string(encode(c)))
	automatic := id == ""
	if automatic {
		id = "auto_" + fingerprint
	}
	// One durable reservation wins even across concurrent requests. Never
	// recycle an uncertain send or leave a stale claim retryable on restart.
	res, e := h.db.Exec(`INSERT INTO sends(agent,request,fingerprint,outcome,message,created)
 VALUES(?,?,?,'dispatching','',unixepoch())
 ON CONFLICT(agent,request) DO UPDATE SET outcome='dispatching',message='',created=unixepoch(),retry=0
 WHERE fingerprint=excluded.fingerprint AND
 ((outcome IN ('rate_limited','failed') AND retry<=unixepoch()) OR
  (outcome='sent' AND ? AND created<unixepoch()-600))`, a.ID, id, fingerprint, automatic)
	if e != nil {
		return denied("cannot reserve send"), "failed"
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var prior string
		if e = h.db.QueryRow("SELECT fingerprint FROM sends WHERE agent=? AND request=?", a.ID, id).Scan(&prior); e != nil || prior != fingerprint {
			return denied("request_id already used with different arguments"), "refused"
		}
		return h.sendStatus(a, id)
	}
	// Keep IDs separately from the request ledger. A later intentional
	// repeat of an automatic request must not erase the first echo guard.
	var reserved string
	attempt := client.Attempt{Reserve: func(mid string) error {
		_, err := h.db.ExecContext(ctx, "INSERT INTO outbound_ids VALUES(?,unixepoch())", mid)
		if err != nil {
			return errors.New("outbound identifier unavailable")
		}
		reserved = mid
		return nil
	}}
	original, _ := h.dispatch(client.WithAttempt(ctx, &attempt), c)
	state := "failed"
	switch {
	case attempt.ID != "":
		state = "sent"
	case attempt.Dispatched:
		state = "uncertain"
		attempt.ID = reserved
	case attempt.Retry > 0:
		state = "rate_limited"
	}
	_, e = h.db.Exec("UPDATE sends SET outcome=?,message=?,retry=unixepoch()+? WHERE agent=? AND request=?", state, attempt.ID, int64(math.Ceil(attempt.Retry.Seconds())), a.ID, id)
	if e != nil {
		return result(object{"request_id": id, "outcome": "uncertain"}, true), "uncertain"
	}
	if state == "failed" {
		return result(object{"outcome": state, "request_id": id, "details": original["content"]}, true), state
	}
	return h.sendStatus(a, id)
}

func (h *Hub) attachment(ctx context.Context, args object) (object, string) {
	id, chat := textArg(args, "message_id"), textArg(args, "chat_jid")
	off, _ := args["offset"].(float64)
	if off < 0 || off > 512<<20 || math.Trunc(off) != off {
		return denied("invalid offset"), "failed"
	}
	r := h.client.DownloadWithMediaRetry(ctx, id, chat, "")
	if !r.Success {
		return denied("download failed"), "failed"
	}
	return chunk(r.Path, r.Filename, int64(off))
}
func chunk(path, name string, offset int64) (object, string) {
	f, e := os.Open(path)
	if e != nil {
		return denied("unavailable"), "failed"
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || offset < 0 || offset > info.Size() {
		return denied("invalid file or offset"), "failed"
	}
	data := make([]byte, 256<<10)
	n, e := f.ReadAt(data, offset)
	if e != nil && e != io.EOF {
		return denied("unavailable"), "failed"
	}
	next := offset + int64(n)
	return result(object{"filename": name, "size": info.Size(), "offset": offset, "next_offset": next, "eof": next == info.Size(), "base64": base64.StdEncoding.EncodeToString(data[:n])}, false), "ok"
}
