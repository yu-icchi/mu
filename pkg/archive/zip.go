package archive

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"path/filepath"
)

var errIllegalFilePath = errors.New("illegal file path")

// dirPerm is the mode for directories created while decompressing.
const dirPerm = 0o750

type zipArchiver struct{}

func NewZipArchiver() Archive {
	return &zipArchiver{}
}

func (z *zipArchiver) Decompress(dest, src string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer func() {
		_ = r.Close()
	}()

	for _, file := range r.File {
		if err := z.unzip(dest, file); err != nil {
			return err
		}
	}
	return nil
}

func (z *zipArchiver) unzip(dest string, src *zip.File) error {
	r, err := src.Open()
	if err != nil {
		return err
	}
	defer func() {
		_ = r.Close()
	}()

	// Reject absolute paths and entries that escape dest (e.g. "../x") lexically,
	// so that dest itself may be "." or any other relative path.
	if !filepath.IsLocal(src.Name) {
		return errIllegalFilePath
	}
	path := filepath.Join(dest, src.Name) // #nosec G305 -- src.Name is validated by filepath.IsLocal

	// Directories get a fixed mode instead of the entry's mode: a file mode such as 0644
	// lacks the execute bit, which would make it impossible to create files inside.
	if src.FileInfo().IsDir() {
		if err := os.MkdirAll(path, dirPerm); err != nil {
			return err
		}
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return err
	}

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, src.Mode())
	if err != nil {
		return err
	}
	defer func() {
		_ = file.Close()
	}()

	_, err = io.Copy(file, r) // #nosec G110
	return err
}
