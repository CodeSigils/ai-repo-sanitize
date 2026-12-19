package sanitize

import (
	"bytes"
	"testing"
)

func TestStripAttributionPreservesUTF8NBSPLikePython(t *testing.T) {
	// Python bytes.strip() removes only ASCII whitespace; UTF-8 NBSP (U+00A0)
	// is preserved. Go bytes.TrimSpace would remove it.
	msg := []byte("subject\n\n\xc2\xa0\n")
	got := stripAttribution(msg)
	want := []byte("subject\n\n\xc2\xa0\n")
	if !bytes.Equal(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
}
