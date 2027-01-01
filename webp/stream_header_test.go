package webp

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
	"testing/iotest"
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

// A reader can make no progress without returning EOF.
type emptyHeaderReader struct{}

func (emptyHeaderReader) Read([]byte) (int, error) { return 0, nil }

func TestFeaturesNoProgress(t *testing.T) {
	if _, err := GetFeatures(emptyHeaderReader{}); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("GetFeatures: got %v, want io.ErrNoProgress", err)
	}
	if _, err := DecodeConfig(emptyHeaderReader{}, nil); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("DecodeConfig: got %v, want io.ErrNoProgress", err)
	}
}

func TestFeaturesOneByteReader(t *testing.T) {
	for _, name := range []string{"100x150_lossless.webp", "100x150_lossy.webp", "webp-logo-lossy.webp"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile("../test_data/images/" + name)
			if err != nil {
				t.Fatal(err)
			}
			want, err := GetFeatures(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			got, err := GetFeatures(iotest.OneByteReader(bytes.NewReader(data)))
			if err != nil || got != want {
				t.Fatalf("GetFeatures: got %+v, %v; want %+v", got, err, want)
			}
		})
	}
}
