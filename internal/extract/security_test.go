package extract

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pack(t *testing.T, name string, paths ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, p := range paths {
		w, err := z.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte("data")); err != nil {
			t.Fatal(err)
		}
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}
func TestArchiveBudgets(t *testing.T) {
	path := pack(t, "test.zip", "a", "b")
	for _, opts := range []Options{{MaxBytes: 7}, {MaxEntries: 1}} {
		opts.Dir = t.TempDir()
		res, err := Extract(path, opts)
		if err == nil || res.Files != 1 || res.Bytes != 4 {
			t.Fatalf("budget: %+v %v", res, err)
		}
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	o := output{Root: root, Options: Options{MaxEntries: 2, MaxBytes: 3}}
	if err := o.entry("stream", 0644, 0, func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("long")), nil }); err == nil {
		t.Fatal("streamed bytes not bounded")
	}
	if _, err := root.Stat("stream"); !os.IsNotExist(err) {
		t.Fatal("partial file still present")
	}
}
func TestArchiveRootAndLinks(t *testing.T) {
	for _, name := range []string{".zip", "..zip", "...zip"} {
		if _, err := Extract(pack(t, name, "item"), Options{}); err == nil {
			t.Fatal(name)
		}
	}
	path := pack(t, "test.zip", "sub/file")
	outside := t.TempDir()
	target := filepath.Join(outside, "file")
	if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{"out", "out/sub", "out/sub/file"} {
		dir := filepath.Join(t.TempDir(), "out")
		dest := filepath.Join(filepath.Dir(dir), link)
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			t.Fatal(err)
		}
		to := outside
		if link == "out/sub/file" {
			to = target
		}
		if err := os.Symlink(to, dest); err != nil {
			t.Skip(err)
		}
		if _, err := Extract(path, Options{Dir: dir, Overwrite: true}); err == nil {
			t.Errorf("followed %s", link)
		}
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "old" {
		t.Fatal("external file changed")
	}
}
