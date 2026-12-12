package app

import (
	"github.com/downmygo/downmygo/internal/model"
	"os"
	"path/filepath"
	"testing"
)

func TestTorrentDeletionDoesNotTrustDisplayNames(t *testing.T) {
	a := demoApp(t)
	dir := t.TempDir()
	keep := filepath.Join(dir, "notes")
	if err := os.WriteFile(keep, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".", "notes", ""} {
		a.removeTorrent(&model.Download{Dir: dir, FileName: name}, true)
	}
	file := filepath.Join(dir, "item")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	removeTorrentFiles(dir, []string{dir, file})
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("torrent file remains")
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "keep" {
		t.Fatal("unrelated file changed")
	}
}
