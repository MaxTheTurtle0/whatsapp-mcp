package media

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var pngBytes = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

func TestFetchNamesByContentType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/img":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("jpegdata"))
		case "/sniff":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(pngBytes)
		case "/a/report.pdf":
			_, _ = w.Write([]byte("%PDF-1.4"))
		case "/big":
			_, _ = w.Write(make([]byte, 2048))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	root := t.TempDir()
	f := Fetcher{AllowPrivate: true}
	for _, tc := range []struct{ path, filename, want string }{
		{"/img", "", "img.jpg"},
		{"/sniff", "", "sniff.png"},
		{"/a/report.pdf", "", "report.pdf"},
		{"/img", "../../photo", "photo.jpg"},
		{"/a/report.pdf", "Q3 numbers.pdf", "Q3 numbers.pdf"},
	} {
		p, cleanup, err := f.Fetch(context.Background(), srv.URL+tc.path, root, tc.filename)
		if err != nil {
			t.Fatalf("%s: %v", tc.path, err)
		}
		if filepath.Base(p) != tc.want {
			t.Errorf("%s: name %q, want %q", tc.path, filepath.Base(p), tc.want)
		}
		if !strings.HasPrefix(p, root+string(filepath.Separator)) {
			t.Errorf("%s: %q escaped root", tc.path, p)
		}
		cleanup()
		if _, err := os.Stat(filepath.Dir(p)); !os.IsNotExist(err) {
			t.Errorf("cleanup left %s", filepath.Dir(p))
		}
	}
	if _, _, err := f.Fetch(context.Background(), srv.URL+"/missing", root, ""); err == nil {
		t.Error("404 should fail")
	}
	small := Fetcher{AllowPrivate: true, MaxBytes: 1024}
	if _, _, err := small.Fetch(context.Background(), srv.URL+"/big", root, ""); err == nil {
		t.Error("oversize should fail")
	}
}

func TestFetchBlocksLocalAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(pngBytes) }))
	defer srv.Close()
	for _, u := range []string{srv.URL + "/x.png", "http://localhost:" + strings.Split(srv.URL, ":")[2] + "/x.png", "file:///etc/passwd", "ftp://example.com/a"} {
		if _, _, err := (Fetcher{}).Fetch(context.Background(), u, t.TempDir(), ""); err == nil {
			t.Errorf("%s: expected refusal", u)
		}
	}
}

func TestDecodeBase64AndSaveUpload(t *testing.T) {
	img := append(append([]byte{}, pngBytes...), make([]byte, 300<<10)...) // ~300 KB PNG-shaped payload
	b64 := base64.StdEncoding.EncodeToString(img)
	for name, in := range map[string]string{
		"std":      b64,
		"wrapped":  b64[:76] + "\n" + b64[76:],
		"data url": "data:image/png;base64," + b64,
		"urlsafe":  base64.RawURLEncoding.EncodeToString(img),
	} {
		got, _, err := DecodeBase64(in, MaxUploadBytes)
		if err != nil || len(got) != len(img) {
			t.Fatalf("%s: len %d err %v", name, len(got), err)
		}
	}
	if _, m, _ := DecodeBase64("data:image/png;base64,"+b64, MaxUploadBytes); m != "image/png" {
		t.Errorf("data url mime = %q", m)
	}
	if _, _, err := DecodeBase64(b64, 100<<10); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("oversize: %v", err)
	}
	if _, _, err := DecodeBase64("not base64!!", MaxUploadBytes); err == nil {
		t.Error("garbage accepted")
	}

	root := t.TempDir()
	for _, tc := range []struct{ filename, mime, want string }{
		{"../../../etc/passwd.png", "", "passwd.png"},
		{"..\\..\\evil.png", "", "evil.png"},
		{".hidden.png", "", "hidden.png"},
		{"", "", "file.png"},                 // sniffed
		{"chart", "image/jpeg", "chart.jpg"}, // mime fills the extension
	} {
		p, cleanup, err := SaveUpload(img, root, tc.filename, tc.mime)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(p) != tc.want || !strings.HasPrefix(p, root+string(filepath.Separator)) {
			t.Errorf("%q -> %q", tc.filename, p)
		}
		cleanup()
	}
}
