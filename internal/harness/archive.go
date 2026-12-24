package harness

import (
	"archive/zip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// A work archive contains regular work files only. Session records, command
// logs, links and device files are never included.
func Archive(dir string, w io.Writer) error {
	f, err := lock(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	work := filepath.Join(dir, "work")
	zw := zip.NewWriter(w)
	var size int64
	var count int
	err = filepath.WalkDir(work, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		size += info.Size()
		count++
		if size > 256<<20 || count > 20000 {
			return fmt.Errorf("工作区过大，无法打包")
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			file.Close()
			return err
		}
		header.Name, err = filepath.Rel(work, path)
		if err != nil {
			file.Close()
			return err
		}
		header.Method = zip.Deflate
		dest, err := zw.CreateHeader(header)
		if err != nil {
			file.Close()
			return err
		}
		_, err = io.CopyN(dest, file, info.Size())
		closeErr := file.Close()
		if err != nil {
			return err
		}
		return closeErr
	})
	if err != nil {
		return err
	}
	return zw.Close()
}
