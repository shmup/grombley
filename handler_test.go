package main

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

func TestUploadVideo(t *testing.T) {
	testCases := map[string]string{
		"tests/videos/location.mp4": "video/mp4",
		"tests/videos/location.mov": "video/quicktime",
	}

	for file, wantType := range testCases {
		t.Run(filepath.Base(file), func(t *testing.T) {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("failed to read fixture: %v", err)
			}

			config.UploadPath = t.TempDir()
			config.ServePath = "/i/"
			hashes = map[string]string{}
			mimeTypeHandler = *newMimeTypeHandler()

			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			part, _ := mw.CreateFormFile("file", filepath.Base(file))
			part.Write(data)
			mw.Close()

			req := httptest.NewRequest("POST", "/upload", &body)
			req.Header.Set("Content-Type", mw.FormDataContentType())
			rr := httptest.NewRecorder()
			uploadHandler(rr, req)

			if rr.Code != http.StatusOK {
				t.Fatalf("expected status 200, got %d: %s", rr.Code, rr.Body.String())
			}
			url := strings.TrimSpace(rr.Body.String())
			if filepath.Ext(url) != filepath.Ext(file) {
				t.Fatalf("expected %s URL, got %s", filepath.Ext(file), url)
			}

			req = httptest.NewRequest("GET", "/i/"+filepath.Base(url), nil)
			rr = httptest.NewRecorder()
			serveImageHandler(rr, req)

			if ct := rr.Header().Get("Content-Type"); ct != wantType {
				t.Errorf("expected Content-Type %s, got %s", wantType, ct)
			}
			served := rr.Body.Bytes()
			if len(served) != len(data) {
				t.Errorf("expected %d bytes, got %d", len(data), len(served))
			}
			if bytes.Contains(served, []byte("+40.7128-074.0060")) {
				t.Error("served video still contains location")
			}
		})
	}
}
