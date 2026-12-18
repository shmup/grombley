package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestServeImageHandlerRange(t *testing.T) {
	imgData, err := os.ReadFile("tests/images/test.jpg")
	if err != nil {
		t.Fatalf("failed to read test image: %v", err)
	}
	if err := os.WriteFile("uploads/range.jpg", imgData, 0644); err != nil {
		t.Fatalf("failed to copy test image: %v", err)
	}
	defer os.Remove("uploads/range.jpg")

	config.UploadPath = "uploads"
	mimeTypeHandler = *newMimeTypeHandler()

	req := httptest.NewRequest("GET", "/i/range.jpg", nil)
	req.Header.Set("Range", "bytes=10-19")
	rr := httptest.NewRecorder()

	serveImageHandler(rr, req)

	resp := rr.Result()
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected status 206, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("expected Content-Type image/jpeg, got %s", ct)
	}
	body, _ := io.ReadAll(resp.Body)
	if !bytes.Equal(body, imgData[10:20]) {
		t.Errorf("range body mismatch: got %d bytes", len(body))
	}
}
