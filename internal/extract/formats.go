package extract

import (
	"archive/tar"
	"compress/bzip2"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"
	"github.com/ulikunitz/xz"
)

// kindOf says how a file is packed, from its name.
func kindOf(name string) (string, bool) {
	n := strings.ToLower(name)
	switch {
	case strings.HasSuffix(n, ".zip"):
		return "zip", true
	case strings.HasSuffix(n, ".7z"):
		return "7z", true
	case strings.HasSuffix(n, ".rar"):
		return "rar", true
	case strings.HasSuffix(n, ".tar.gz"), strings.HasSuffix(n, ".tgz"):
		return "targz", true
	case strings.HasSuffix(n, ".tar.bz2"), strings.HasSuffix(n, ".tbz2"):
		return "tarbz2", true
	case strings.HasSuffix(n, ".tar.xz"), strings.HasSuffix(n, ".txz"):
		return "tarxz", true
	case strings.HasSuffix(n, ".tar"):
		return "tar", true
	}
	return "", false
}

// Extract unpacks archive into opts.Dir.
func Extract(archive string, opts Options) (Result, error) {
	kind, ok := kindOf(archive)
	if !ok {
		return Result{}, fmt.Errorf("%s is not an archive this app opens", filepath.Base(archive))
	}
	dir := opts.Dir
	if dir == "" {
		base := filepath.Base(archive)
		base = strings.TrimSuffix(base, filepath.Ext(base))
		if strings.HasPrefix(kind, "tar") && kind != "tar" && strings.HasSuffix(strings.ToLower(base), ".tar") {
			base = base[:len(base)-4]
		}
		if !filepath.IsLocal(base) || strings.Trim(base, ". ") == "" {
			return Result{}, errors.New("invalid archive folder name")
		}
		dir = filepath.Join(filepath.Dir(archive), base)
	}
	dir = filepath.Clean(dir)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return Result{}, err
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return Result{}, errors.New("archive destination must be a real directory")
	}
	parent, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return Result{}, err
	}
	defer parent.Close()
	root, err := parent.OpenRoot(filepath.Base(dir))
	if err != nil {
		return Result{}, err
	}
	defer root.Close()
	if opts.MaxBytes <= 0 || opts.MaxBytes > 8<<30 {
		opts.MaxBytes = 8 << 30
	}
	if opts.MaxEntries <= 0 || opts.MaxEntries > 50000 {
		opts.MaxEntries = 50000
	}
	out := &output{Root: root, Options: opts, result: Result{Dir: dir}}
	switch kind {
	case "zip":
		err = extractZip(archive, out)
	case "7z":
		err = extractSevenZip(archive, out)
	case "rar":
		err = extractRar(archive, out)
	default:
		err = extractTar(archive, kind, out)
	}
	return out.result, err
}

func extractSevenZip(archive string, o *output) error {
	zr, err := sevenzip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if err := o.entry(f.Name, f.Mode(), f.FileInfo().Size(), f.Open); err != nil {
			return err
		}
	}
	return nil
}

func extractRar(archive string, o *output) error {
	rr, err := rardecode.OpenReader(archive)
	if err != nil {
		return err
	}
	defer rr.Close()
	for {
		h, err := rr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := o.entry(h.Name, h.Mode(), h.UnPackedSize, func() (io.ReadCloser, error) { return io.NopCloser(rr), nil }); err != nil {
			return err
		}
	}
}

func extractTar(archive, kind string, o *output) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	var r io.Reader = f
	switch kind {
	case "targz":
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gz.Close()
		r = gz
	case "tarbz2":
		r = bzip2.NewReader(f)
	case "tarxz":
		xr, err := xz.NewReader(f)
		if err != nil {
			return err
		}
		r = xr
	}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		var open func() (io.ReadCloser, error)
		if h.Typeflag == tar.TypeReg {
			open = func() (io.ReadCloser, error) { return io.NopCloser(tr), nil }
		}
		if err := o.entry(h.Name, h.FileInfo().Mode(), h.Size, open); err != nil {
			return err
		}
	}
}
