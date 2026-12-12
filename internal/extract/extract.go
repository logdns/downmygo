// Package extract unpacks downloads inside a bounded filesystem root.
package extract

import (
	"archive/zip"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func Supported(name string) bool {
	_, ok := kindOf(name)
	return ok
}

type Options struct {
	Dir        string // default: a folder beside the archive
	Overwrite  bool
	MaxBytes   int64 // zero uses the 8 GiB default
	MaxEntries int   // zero uses the 50,000 entry default
}

type Result struct {
	Dir            string
	Files, Skipped int
	Bytes          int64
}

type output struct {
	*os.Root
	Options
	result  Result
	entries int
}

// Use the actual streamed size, not just the header. Keep an existing file
// intact on decoder errors and never truncate an existing hard link.
func (o *output) entry(name string, mode os.FileMode, size int64, open func() (io.ReadCloser, error)) error {
	o.entries++
	if o.entries > o.MaxEntries {
		return errors.New("archive entry limit exceeded")
	}
	name = filepath.FromSlash(strings.ReplaceAll(name, `\`, "/"))
	if !filepath.IsLocal(name) || strings.Contains(name, ":") || strings.Contains("/"+filepath.ToSlash(name)+"/", "/../") {
		return fmt.Errorf("unsafe archive path: %q", name)
	}
	name = filepath.Clean(name)
	if mode.IsDir() {
		return o.MkdirAll(name, 0755)
	}
	if !mode.IsRegular() || open == nil {
		o.result.Skipped++
		return nil
	}
	left := o.MaxBytes - o.result.Bytes
	if size > left {
		return errors.New("archive output limit exceeded")
	}
	if err := o.MkdirAll(filepath.Dir(name), 0755); err != nil {
		return err
	}
	if stat, err := o.Lstat(name); err == nil {
		if !stat.Mode().IsRegular() {
			return fmt.Errorf("unsafe archive destination: %q", name)
		}
		if !o.Overwrite {
			o.result.Skipped++
			return nil
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	r, err := open()
	if err != nil {
		return err
	}
	defer r.Close()
	target := name
	if o.Overwrite {
		target = filepath.Join(filepath.Dir(name), ".extract-"+rand.Text())
	}
	out, err := o.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(r, left+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if n > left {
		err = errors.New("archive output limit exceeded")
	}
	if err == nil && o.Overwrite {
		err = o.Rename(target, name)
	}
	if err != nil {
		_ = o.Remove(target)
		return err
	}
	o.result.Files++
	o.result.Bytes += n
	return nil
}

func extractZip(archive string, o *output) error {
	zr, err := zip.OpenReader(archive)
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
