// Package cdc splits file contents into reusable byte ranges.
package cdc

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"io"
)

const (
	minSize    = 8 << 10
	targetSize = 32 << 10
	maxSize    = 128 << 10
)

// Derive a deterministic Gear table without embedding 256 random constants.
var gear = func() [256]uint64 {
	var table [256]uint64
	for i := range table {
		sum := sha256.Sum256([]byte{byte(i)})
		table[i] = binary.LittleEndian.Uint64(sum[:])
	}
	return table
}()

// FastCDC skips the minimum prefix, then relaxes the cut condition at the
// target size. High bits retain more history than the low bits of the shift.
func cut(data []byte) int {
	var hash uint64
	for i := minSize; i < len(data); i++ {
		hash = (hash << 1) + gear[data[i]]
		if hash>>(64-16) == 0 || (i >= targetSize && hash>>(64-14) == 0) {
			return i + 1
		}
	}
	return len(data)
}

// Splitter reuses its buffer across files. Its zero value is ready for use.
type Splitter struct {
	reader *bufio.Reader
}

// Split visits each chunk in order. The slice is valid only during the call.
func (s *Splitter) Split(r io.Reader, visit func([]byte) error) error {
	if s.reader == nil {
		s.reader = bufio.NewReaderSize(nil, 2*maxSize)
	}
	s.reader.Reset(r)
	defer s.reader.Reset(nil)
	for {
		data, err := s.reader.Peek(maxSize)
		if err != nil && err != io.EOF {
			return err
		}
		if len(data) == 0 {
			return nil
		}
		n := cut(data)
		if err := visit(data[:n:n]); err != nil {
			return err
		}
		s.reader.Discard(n)
	}
}
