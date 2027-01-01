package webp

import (
	"bytes"
	"errors"
	"os"
	"testing"
)

// A stream can return a short read before its next read blocks or fails.
type headerStream struct {
	data []byte
}

func (r *headerStream) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, errors.New("stream not ready")
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestDecodeConfigFromAvailableHeader(t *testing.T) {
	data, err := os.ReadFile("../test_data/images/100x150_lossless.webp")
	if err != nil {
		t.Fatal(err)
	}
	// RIFF + WEBP + VP8L chunk header and five-byte frame header.
	const headerLen = 25
	want, err := DecodeConfig(bytes.NewReader(data), nil)
	if err != nil {
		t.Fatal(err)
	}
	stream := &headerStream{data: data[:headerLen]}
	got, err := DecodeConfig(stream, nil)
	if err != nil {
		t.Fatalf("DecodeConfig after complete header: %v", err)
	}
	if got.Width != want.Width || got.Height != want.Height {
		t.Fatalf("got %v want %v", got, want)
	}
}
