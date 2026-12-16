package localfile

import (
	"io"
	"os"
	"path/filepath"
)

func Write(path string, body []byte, mode os.FileMode) error {
	return write(path, mode, func(f *os.File) error {
		_, err := f.Write(body)
		return err
	})
}

// WriteExecutable publishes a complete copy without overwriting a running image in place.
func WriteExecutable(path string, source io.Reader) error {
	return write(path, 0700, func(f *os.File) error {
		if _, err := io.Copy(f, source); err != nil {
			return err
		}
		return f.Sync()
	})
}

func write(path string, mode os.FileMode, save func(*os.File) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".lazymind-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(mode); err == nil {
		err = save(f)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return Replace(f.Name(), path)
}
