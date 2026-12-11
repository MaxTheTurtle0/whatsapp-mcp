package media

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MaxUploadBytes caps media_base64 after decoding. 16 MB matches WhatsApp's
// limit for photos and videos and keeps the JSON request (base64 adds a
// third) far below the gateway's 64 MB body cap.
const MaxUploadBytes = 16 << 20

// DecodeBase64 decodes standard or URL-safe base64, with or without padding
// and line breaks, and an optional `data:<mime>;base64,` prefix. It returns
// the bytes and the MIME type from a data URL, if there was one. Input whose
// decoded size would exceed maxBytes is refused before decoding.
func DecodeBase64(s string, maxBytes int64) ([]byte, string, error) {
	s = strings.TrimSpace(s)
	var dataMime string
	if strings.HasPrefix(s, "data:") {
		comma := strings.IndexByte(s, ',')
		if comma < 0 || !strings.HasSuffix(s[:comma], ";base64") {
			return nil, "", errors.New("media_base64: data URL must be base64 encoded (data:<mime>;base64,...)")
		}
		dataMime = strings.TrimSuffix(strings.TrimPrefix(s[:comma], "data:"), ";base64")
		s = s[comma+1:]
	}
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\n', '\r', '\t':
			return -1
		}
		return r
	}, s)
	s = strings.TrimRight(s, "=")
	if s == "" {
		return nil, "", errors.New("media_base64 is empty")
	}
	if int64(len(s))*3/4 > maxBytes {
		return nil, "", fmt.Errorf("media_base64 is larger than the %d MB limit (about %.1f MB decoded)", maxBytes>>20, float64(len(s))*3/4/(1<<20))
	}
	enc := base64.RawStdEncoding
	if strings.ContainsAny(s, "-_") {
		enc = base64.RawURLEncoding
	}
	data, err := enc.DecodeString(s)
	if err != nil {
		return nil, "", fmt.Errorf("media_base64 is not valid base64: %v", err)
	}
	return data, dataMime, nil
}

// SaveUpload writes data into a new private directory under root, named from
// filename (sanitised: no directories, no leading dots, no control bytes).
// When the name has no known extension, mimeType and then content sniffing
// supply one, because the sender picks photo/video/document by extension.
// The returned cleanup removes the directory.
func SaveUpload(data []byte, root, filename, mimeType string) (string, func(), error) {
	name := fetchName(filename, "", mimeType, data)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", nil, fmt.Errorf("media root: %w", err)
	}
	dir, err := os.MkdirTemp(root, ".upload-")
	if err != nil {
		return "", nil, fmt.Errorf("media temp dir: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("write media: %w", err)
	}
	return p, cleanup, nil
}
