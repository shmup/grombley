package main

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// uploadAndReadStored uploads data through the multipart handler and returns the stored bytes
func uploadAndReadStored(t *testing.T, uploadDir string, data []byte) []byte {
	t.Helper()
	rr := httptest.NewRecorder()
	uploadHandler(rr, multipartUploadRequest(t, data))
	if rr.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rr.Code, rr.Body.String())
	}

	entries, err := os.ReadDir(uploadDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected one stored file, got %d (err %v)", len(entries), err)
	}
	stored, err := os.ReadFile(filepath.Join(uploadDir, entries[0].Name()))
	if err != nil {
		t.Fatalf("failed to read stored file: %v", err)
	}
	return stored
}

func TestMaxDimensionDownscales(t *testing.T) {
	testCases := []struct {
		name   string
		file   string
		format string
		maxDim int
		wantW  int
		wantH  int
	}{
		{"JPEG", "tests/images/test.jpg", "jpeg", 1000, 1000, 750},
		{"PNG", "tests/images/slimer.png", "png", 360, 360, 150},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			uploadDir := useUploadTestConfig(t, 0, tc.maxDim)
			data, err := os.ReadFile(tc.file)
			if err != nil {
				t.Fatalf("failed to read test image: %v", err)
			}
			// A non-default orientation so losing the tag can't pass as the default of 1
			data, err = addOrientationTag(data, 6)
			if err != nil || getImageOrientation(data) != 6 {
				t.Fatalf("failed to tag test image with orientation 6")
			}

			stored := uploadAndReadStored(t, uploadDir, data)

			cfg, format, err := image.DecodeConfig(bytes.NewReader(stored))
			if err != nil {
				t.Fatalf("failed to decode stored image: %v", err)
			}
			if format != tc.format {
				t.Errorf("expected format %s, got %s", tc.format, format)
			}
			if cfg.Width != tc.wantW || cfg.Height != tc.wantH {
				t.Errorf("stored image is %dx%d; want %dx%d", cfg.Width, cfg.Height, tc.wantW, tc.wantH)
			}
			if orientation := getImageOrientation(stored); orientation != 6 {
				t.Errorf("expected orientation 6 to be preserved, got %d", orientation)
			}
		})
	}
}

func TestMaxDimensionLeavesSmallerImagesUnchanged(t *testing.T) {
	data, err := os.ReadFile("tests/images/test.jpg")
	if err != nil {
		t.Fatalf("failed to read test image: %v", err)
	}

	unlimitedDir := useUploadTestConfig(t, 0, 0)
	want := uploadAndReadStored(t, unlimitedDir, data)

	// test.jpg is 2272 pixels wide, so this limit is exactly at its longest side
	limitedDir := useUploadTestConfig(t, 0, 2272)
	got := uploadAndReadStored(t, limitedDir, data)

	if !bytes.Equal(got, want) {
		t.Errorf("image at the limit was stored differently than with no limit")
	}
}

func TestMaxDimensionRejectsLargeGIF(t *testing.T) {
	uploadDir := useUploadTestConfig(t, 0, 100)

	var buf bytes.Buffer
	img := image.NewPaletted(image.Rect(0, 0, 200, 50), []color.Color{color.Black, color.White})
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatalf("failed to encode test GIF: %v", err)
	}

	rr := httptest.NewRecorder()
	uploadHandler(rr, multipartUploadRequest(t, buf.Bytes()))

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected status 413, got %d: %s", rr.Code, rr.Body.String())
	}
	assertNoUploads(t, uploadDir)
}

func TestMaxDimensionSkipsVideo(t *testing.T) {
	uploadDir := useUploadTestConfig(t, 0, 100)

	data, err := os.ReadFile("tests/videos/location.mp4")
	if err != nil {
		t.Fatalf("failed to read fixture: %v", err)
	}

	stored := uploadAndReadStored(t, uploadDir, data)
	if len(stored) != len(data) {
		t.Errorf("expected %d bytes stored, got %d", len(data), len(stored))
	}
}
