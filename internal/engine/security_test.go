package engine

import (
	"github.com/downmygo/downmygo/internal/model"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestInvalidNetworkOptionsFailClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("direct connection") }))
	defer srv.Close()
	for _, o := range []RequestOptions{{DNS: "doh:bad"}, {Proxy: "bad"}, {BindIP: "bad"}, {BindIP: "0.0.0.0"}} {
		resp, err := NewClient(o).Get(srv.URL)
		if err == nil {
			resp.Body.Close()
			t.Errorf("accepted %+v", o)
		}
	}
}
func TestRedirectCredentialsStayAtOrigin(t *testing.T) {
	end := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, key := range []string{"Authorization", "Cookie", "Referer"} {
			if r.Header.Get(key) != "" {
				t.Errorf("forwarded %s", key)
			}
		}
	}))
	defer end.Close()
	start := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, end.URL, http.StatusFound) }))
	defer start.Close()
	req, _ := http.NewRequest("GET", start.URL, nil)
	req.Header.Set("Cookie", "a=b")
	req.Header.Set("Authorization", "Bearer test")
	req.Header.Set("Referer", start.URL)
	resp, err := NewClient(RequestOptions{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}
func TestDownloadRespectsExistingFiles(t *testing.T) {
	dir := t.TempDir()
	d := model.Download{Dir: dir, FileName: "file"}
	j := job{d: d, size: 40}
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(d.Path(), d.PartPath()); err != nil {
		t.Skip(err)
	}
	if err := j.openPart(); err == nil {
		t.Fatal("followed partial link")
	}
	if err := j.finishFile(); err == nil {
		t.Fatal("replaced destination")
	}
	if b, err := os.ReadFile(d.Path()); err != nil || string(b) != "keep" {
		t.Fatal("changed destination")
	}
}
