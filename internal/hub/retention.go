package hub

import (
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

func (h *Hub) prune() {
	if _, e := h.db.Exec(`
 DELETE FROM activity WHERE at<unixepoch()-2592000;
 DELETE FROM outbound_ids WHERE created<unixepoch()-2678400;
 DELETE FROM receipts WHERE delivered<unixepoch()-2592000;
 DELETE FROM credentials WHERE expires>0 AND expires<=unixepoch();
 DELETE FROM subscriptions WHERE expires<=unixepoch();
 DELETE FROM sends WHERE created<unixepoch()-2592000 AND outcome IN ('sent','failed','rate_limited');
 DELETE FROM inbox WHERE unixepoch(received_at)<unixepoch()-2592000;`); e != nil {
		h.st.RecordDiagnostic("cleanup_error")
	}
	if h.cfg.MessageDays > 0 {
		if e := h.st.PruneMessages(h.cfg.MessageDays); e != nil {
			h.st.RecordDiagnostic("retention_error")
		}
	}
	if h.cfg.MediaDays <= 0 {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -h.cfg.MediaDays)
	entries, err := os.ReadDir(h.st.Dir())
	if err != nil {
		h.st.RecordDiagnostic("media_cleanup_error")
		return
	}
	for _, d := range entries {
		if !d.IsDir() || !chatRE.MatchString(d.Name()) {
			continue
		}
		err := filepath.WalkDir(filepath.Join(h.st.Dir(), d.Name()), func(p string, entry fs.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if entry.Type().IsRegular() {
				info, e := entry.Info()
				if e != nil {
					return e
				}
				if info.ModTime().Before(cutoff) {
					return os.Remove(p)
				}
			}
			return nil
		})
		if err != nil {
			h.st.RecordDiagnostic("media_cleanup_error")
		}
	}
}
