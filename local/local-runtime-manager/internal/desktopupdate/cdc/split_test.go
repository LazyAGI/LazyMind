package cdc

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"math/rand/v2"
	"slices"
	"testing"
	"testing/iotest"
)

func sample(n int) []byte {
	data := make([]byte, n)
	rand.NewChaCha8([32]byte{1, 7, 9}).Read(data)
	return data
}

func partitions(t *testing.T, s *Splitter, input io.Reader, want []byte) []int {
	t.Helper()
	var sizes []int
	offset := 0
	err := s.Split(input, func(part []byte) error {
		end := offset + len(part)
		if len(part) == 0 || len(part) > 128<<10 || end > len(want) ||
			(end < len(want) && len(part) < 8<<10) || !bytes.Equal(part, want[offset:end]) {
			t.Fatalf("invalid chunk at %d, size %d, file size %d", offset, len(part), len(want))
		}
		sizes = append(sizes, len(part))
		offset = end
		return nil
	})
	if err != nil || offset != len(want) {
		t.Fatalf("split consumed %d out of %d bytes: %v", offset, len(want), err)
	}
	return sizes
}

func TestSplitIndependentOfReadsAndPriorFiles(t *testing.T) {
	var s Splitter
	for _, data := range [][]byte{nil, {1}, sample(8 << 10), make([]byte, 128<<10),
		make([]byte, 1<<20+1), sample(2<<20 + 123)} {
		want := partitions(t, &s, bytes.NewReader(data), data)
		got := partitions(t, &s, iotest.DataErrReader(iotest.HalfReader(bytes.NewReader(data))), data)
		if !slices.Equal(got, want) {
			t.Fatalf("different boundaries after short reads: %v vs %v", got, want)
		}
	}
}

func TestSplitResynchronizesAfterEdits(t *testing.T) {
	original := sample(8 << 20)
	var s Splitter
	have := make(map[[32]byte]bool)
	if err := s.Split(bytes.NewReader(original), func(part []byte) error {
		have[sha256.Sum256(part)] = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// An offset-based splitter loses almost all reuse after the first insertion.
	changed := bytes.Join([][]byte{[]byte("new header"), original[:2<<20], original[2<<20+37:],
		[]byte("new trailer")}, nil)
	missing := 0
	offset := 0
	for _, size := range partitions(t, &s, bytes.NewReader(changed), changed) {
		if !have[sha256.Sum256(changed[offset:offset+size])] {
			missing += size
		}
		offset += size
	}
	if missing == 0 || missing > len(changed)/4 {
		t.Fatalf("changed %d of %d bytes after small edits", missing, len(changed))
	}
}

func TestSplitPropagatesErrorsAndCanRestart(t *testing.T) {
	var s Splitter
	input := sample(1 << 20)
	for _, fault := range []error{io.ErrUnexpectedEOF, errors.New("read failure")} {
		src := io.MultiReader(bytes.NewReader(input), iotest.ErrReader(fault))
		if err := s.Split(src, func([]byte) error { return nil }); !errors.Is(err, fault) {
			t.Fatalf("wanted %v, got %v", fault, err)
		}
	}
	calls := 0
	err := s.Split(bytes.NewReader(input), func([]byte) error {
		calls++
		return io.ErrClosedPipe
	})
	if !errors.Is(err, io.ErrClosedPipe) || calls != 1 {
		t.Fatalf("visitor called %d times: %v", calls, err)
	}
	partitions(t, &s, bytes.NewReader(input), input)
}
