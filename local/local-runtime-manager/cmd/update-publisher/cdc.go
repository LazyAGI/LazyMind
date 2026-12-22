package main

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate/cdc"
)

// The release builder supplies the already selected inventory and pins any
// historical indexes. A previous release can supply locations, never file data.
type cdcPlan struct {
	Root                string           `json:"root"`
	Platform            string           `json:"platform"`
	Arch                string           `json:"arch"`
	TargetReleaseID     string           `json:"targetReleaseId"`
	TargetPackageSHA256 string           `json:"targetPackageSHA256"`
	Files               []update.CDCFile `json:"files"`
	Previous            []struct {
		Path   string `json:"path"`
		Size   int64  `json:"size"`
		SHA256 string `json:"sha256"`
	} `json:"previous"`
}

type packWriter struct {
	dir         string
	chunks      map[string]update.CDCSpan
	prior       map[string]update.CDCSpan
	pending     []string
	pack, block bytes.Buffer
	z           *zlib.Writer
}

func (w *packWriter) flush() error {
	if len(w.pending) == 0 {
		return nil
	}
	id := update.CDCDigest(w.pack.Bytes())
	if err := writeNew(filepath.Join(w.dir, id+".pack"), w.pack.Bytes()); err != nil {
		return err
	}
	for _, key := range w.pending {
		s := w.chunks[key]
		s.Pack, s.PackSize = id, int64(w.pack.Len())
		w.chunks[key] = s
	}
	w.pending = w.pending[:0]
	w.pack.Reset()
	return nil
}

func (w *packWriter) add(id string, data []byte) error {
	if _, ok := w.chunks[id]; ok {
		return nil
	}
	if s, ok := w.prior[id]; ok {
		if s.Size != int64(len(data)) {
			return errors.New("inconsistent historical CDC chunk")
		}
		w.chunks[id] = s
		return nil
	}
	w.block.Reset()
	w.z.Reset(&w.block)
	if _, err := w.z.Write(data); err != nil {
		return err
	}
	if err := w.z.Close(); err != nil {
		return err
	}
	if w.pack.Len()+w.block.Len() > update.MaxCDCPackBytes {
		if err := w.flush(); err != nil {
			return err
		}
	}
	w.chunks[id] = update.CDCSpan{Offset: int64(w.pack.Len()), Length: int64(w.block.Len()), Size: int64(len(data))}
	w.pending = append(w.pending, id)
	w.pack.Write(w.block.Bytes())
	return nil
}

func (w *packWriter) addFile(root *os.Root, splitter *cdc.Splitter, file *update.CDCFile) error {
	f, err := update.OpenCDCFile(root, file.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	if file.Chunks != nil {
		return errors.New("plan must not supply CDC boundaries")
	}
	h := sha256.New()
	var size int64
	file.Chunks = []string{}
	err = splitter.Split(io.TeeReader(io.LimitReader(f, file.Size+1), h), func(data []byte) error {
		size += int64(len(data))
		id := update.CDCDigest(data)
		file.Chunks = append(file.Chunks, id)
		return w.add(id, data)
	})
	if err != nil {
		return err
	}
	if size != file.Size || hex.EncodeToString(h.Sum(nil)) != file.SHA256 {
		return fmt.Errorf("CDC input changed: %s", file.Path)
	}
	return nil
}

func buildCDC(name, output string) error {
	var p cdcPlan
	if err := readJSONLimit(name, &p, update.MaxCDCJSONBytes); err != nil {
		return err
	}
	m := update.CDCManifest{Version: 1, TargetReleaseID: p.TargetReleaseID, TargetPackageSHA256: p.TargetPackageSHA256,
		Platform: p.Platform, Arch: p.Arch, Files: p.Files, Chunks: map[string]update.CDCSpan{}}
	if _, err := m.ValidateInventory(); err != nil {
		return err
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	w := packWriter{chunks: m.Chunks, prior: map[string]update.CDCSpan{}, z: zlib.NewWriter(io.Discard)}
	for _, pin := range p.Previous {
		old, _, err := update.ReadCDCManifest(pin.Path, pin.Size, pin.SHA256)
		if err != nil {
			return err
		}
		if old.Platform != m.Platform || old.Arch != m.Arch {
			return errors.New("historical CDC platform mismatch")
		}
		for id, span := range old.Chunks {
			w.prior[id] = span
		}
	}
	if _, err := os.Lstat(output); !os.IsNotExist(err) {
		return errors.New("CDC output must be a new directory")
	}
	temp, err := os.MkdirTemp(filepath.Dir(output), ".cdc-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	w.dir = filepath.Join(temp, "packs")
	if err := os.Mkdir(w.dir, 0700); err != nil {
		return err
	}
	var splitter cdc.Splitter
	for i := range m.Files {
		if err := w.addFile(root, &splitter, &m.Files[i]); err != nil {
			return err
		}
		if m.Platform == "windows" && m.Files[i].Path == "resources/runtime/python-runtime.zip" {
			pin, err := update.CDCPythonDigest(root, m.Files[i])
			if err != nil {
				return err
			}
			if pin != "" {
				if err := writeNew(filepath.Join(temp, "python-inventory.sha256"), []byte(pin)); err != nil {
					return err
				}
			}
		}
	}
	if err := w.flush(); err != nil {
		return err
	}
	if _, err := m.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(&m)
	if err != nil || len(raw) > update.MaxCDCJSONBytes {
		return errors.New("invalid or oversized CDC manifest")
	}
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	if _, err := z.Write(raw); err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	if compressed.Len() > update.MaxCDCIndexBytes {
		return errors.New("compressed CDC manifest too large")
	}
	if err := writeNew(filepath.Join(temp, "cdc-manifest.json.gz"), compressed.Bytes()); err != nil {
		return err
	}
	return os.Rename(temp, output)
}
