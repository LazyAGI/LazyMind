package doc

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestValidateReaderText(t *testing.T) {
	const block = 64 << 10
	bom := "\xef\xbb\xbf"
	check := func(text string, want bool) {
		t.Helper()
		hash := sha256.New()
		valid, err := validateReaderText(io.TeeReader(iotest.HalfReader(strings.NewReader(text)), hash), int64(len(text)))
		if err != nil || valid != want {
			t.Fatalf("len=%d valid=%v err=%v", len(text), valid, err)
		}
		wantDigest := sha256.Sum256([]byte(text))
		if valid && !bytes.Equal(hash.Sum(nil), wantDigest[:]) {
			t.Fatal("hash lost bytes across block boundary")
		}
	}
	check("", false)
	check(bom+"\t\n \u3000", false)
	check(bom+"readable", true)
	check(strings.Repeat(" ", block*2)+"ok", true)
	check(strings.Repeat("a", block*2)+"\x00", false)
	check(strings.Repeat("a", block)+"\xff", false)
	for _, r := range []string{"á", "研", "𠮷"} {
		for i := 1; i < len(r); i++ {
			prefix := strings.Repeat(" ", block-i)
			check(prefix+r+strings.Repeat(" ", block), true)
			check(prefix+r[:i], false)
			check(prefix+r[:i]+"x", false)
		}
	}
	_, err := validateReaderText(strings.NewReader("abc"), 4)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("short read: %v", err)
	}
}
