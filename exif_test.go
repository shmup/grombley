package main

import (
	"bytes"
	"image/jpeg"
	"image/png"
	"os"
	"testing"
)

func TestImageOrientationPreserved(t *testing.T) {
	testCases := []struct {
		name string
		file string
	}{
		{"PNG", "tests/images/slimer.png"},
		{"JPEG", "tests/images/test.jpg"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Read test image
			data, err := os.ReadFile(tc.file)
			if err != nil {
				t.Skip("Test image not found")
			}

			// Get original orientation
			originalOrientation := getImageOrientation(data)
			t.Logf("Original orientation: %d", originalOrientation)

			// Process the image
			processed, err := stripExifButKeepOrientation(data)
			if err != nil {
				t.Fatalf("Error processing image: %v", err)
			}

			// Get processed orientation - should always match original
			processedOrientation := getImageOrientation(processed)
			if processedOrientation != originalOrientation {
				t.Errorf("Orientation mismatch: expected %d, got %d", originalOrientation, processedOrientation)
			} else {
				t.Logf("Orientation preserved: %d", processedOrientation)
			}
		})
	}
}

func TestThumbnailOrientationPreserved(t *testing.T) {
	// Read test image with orientation
	data, err := os.ReadFile("tests/images/slimer.png")
	if err != nil {
		t.Skip("Test image not found")
	}

	// Get original orientation (could be 1 or any other value)
	originalOrientation := getImageOrientation(data)
	t.Logf("Original orientation: %d", originalOrientation)

	// Simulate thumbnail generation
	dst, format, err := shrinkImage(bytes.NewReader(data), 4)
	if err != nil {
		t.Fatalf("Failed to shrink image: %v", err)
	}

	// Encode thumbnail
	var buf bytes.Buffer
	if format == "png" {
		err = png.Encode(&buf, dst)
	} else {
		err = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 85})
	}
	if err != nil {
		t.Fatalf("Failed to encode thumbnail: %v", err)
	}

	// Add orientation tag
	thumbnailData, err := addOrientationTag(buf.Bytes(), originalOrientation)
	if err != nil {
		t.Fatalf("Failed to add orientation tag: %v", err)
	}

	// Check orientation in thumbnail
	thumbnailOrientation := getImageOrientation(thumbnailData)
	if thumbnailOrientation != originalOrientation {
		t.Errorf("Thumbnail orientation mismatch: expected %d, got %d", originalOrientation, thumbnailOrientation)
	} else {
		t.Logf("Thumbnail orientation preserved: %d", thumbnailOrientation)
	}
}

// jpegSegment encodes a marker segment with its length prefix
func jpegSegment(marker byte, payload string) []byte {
	n := len(payload) + 2
	return append([]byte{0xFF, marker, byte(n >> 8), byte(n)}, payload...)
}

func TestStripJpegMetadataSegments(t *testing.T) {
	data, err := os.ReadFile("tests/images/test.jpg")
	if err != nil {
		t.Fatalf("failed to read test image: %v", err)
	}

	leaks := []string{
		"http://ns.adobe.com/xap/1.0/\x00<x:xmpmeta><exif:GPSLatitude>XMPLEAK</exif:GPSLatitude></x:xmpmeta>",
		"http://ns.adobe.com/xmp/extension/\x00EXTLEAK",
		"Photoshop 3.0\x008BIMIPTCLEAK",
		"JFXX\x00\x10THUMBLEAK",
	}
	markers := []byte{0xE1, 0xE1, 0xED, 0xE0}
	var injected []byte
	for i, payload := range leaks {
		injected = append(injected, jpegSegment(markers[i], payload)...)
	}
	injected = append(injected, jpegSegment(0xFE, "COMMENTLEAK")...)
	injected = append(injected, jpegSegment(0xE2, "ICC_PROFILE\x00\x01\x01KEEPICC")...)

	withMetadata := append(append(append([]byte{}, data[:2]...), injected...), data[2:]...)

	processed, err := stripExifButKeepOrientation(withMetadata)
	if err != nil {
		t.Fatalf("Error processing image: %v", err)
	}

	for _, leak := range []string{"XMPLEAK", "EXTLEAK", "IPTCLEAK", "THUMBLEAK", "COMMENTLEAK"} {
		if bytes.Contains(processed, []byte(leak)) {
			t.Errorf("%s survived stripping", leak)
		}
	}
	if !bytes.Contains(processed, []byte("KEEPICC")) {
		t.Error("ICC profile was removed")
	}
	if _, err := jpeg.Decode(bytes.NewReader(processed)); err != nil {
		t.Errorf("processed image does not decode: %v", err)
	}
}

func TestReencodeImageFailsClosed(t *testing.T) {
	if _, err := reencodeImage([]byte("\xFF\xD8not a jpeg GPSLEAK")); err == nil {
		t.Error("expected an error for undecodable data")
	}

	data, err := os.ReadFile("tests/images/test.jpg")
	if err != nil {
		t.Fatalf("failed to read test image: %v", err)
	}
	withXmp := append(append(append([]byte{}, data[:2]...),
		jpegSegment(0xE1, "http://ns.adobe.com/xap/1.0/\x00XMPLEAK")...), data[2:]...)

	processed, err := reencodeImage(withXmp)
	if err != nil {
		t.Fatalf("Error re-encoding image: %v", err)
	}
	if bytes.Contains(processed, []byte("XMPLEAK")) || bytes.Contains(processed, []byte("Exif\x00")) {
		t.Error("re-encoded image still has metadata")
	}
}
