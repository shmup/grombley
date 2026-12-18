package main

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// useUploadTestConfig points uploads at a temp dir and restores globals afterwards
func useUploadTestConfig(t *testing.T, maxUploadMB, maxDimension int) string {
	t.Helper()
	oldConfig, oldHashes, oldMime := config, hashes, mimeTypeHandler
	t.Cleanup(func() {
		config, hashes, mimeTypeHandler = oldConfig, oldHashes, oldMime
	})

	uploadDir := t.TempDir()
	config = defaultConfig()
	config.UploadPath = uploadDir
	config.MaxUploadMB = maxUploadMB
	config.MaxDimension = maxDimension
	hashes = make(map[string]string)
	mimeTypeHandler = *newMimeTypeHandler()
	return uploadDir
}

func multipartUploadRequest(t *testing.T, data []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "upload")
	if err != nil {
		t.Fatalf("failed to create form file: %v", err)
	}
	part.Write(data)
	mw.Close()

	req := httptest.NewRequest("POST", "/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

func urlUploadRequest(url string) *http.Request {
	return httptest.NewRequest("POST", "/url", strings.NewReader(`{"url": "`+url+`"}`))
}

func assertNoUploads(t *testing.T, uploadDir string) {
	t.Helper()
	entries, err := os.ReadDir(uploadDir)
	if err != nil {
		t.Fatalf("failed to read upload dir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("expected no stored files, found %d", len(entries))
	}
}

func TestMultipartUploadSizeLimit(t *testing.T) {
	imgData, err := os.ReadFile("tests/images/test.jpg")
	if err != nil {
		t.Fatalf("failed to read test image: %v", err)
	}

	t.Run("over limit is rejected", func(t *testing.T) {
		uploadDir := useUploadTestConfig(t, 1, 0)
		big := append(append([]byte{}, imgData...), make([]byte, 1<<20)...)

		rr := httptest.NewRecorder()
		uploadHandler(rr, multipartUploadRequest(t, big))

		if rr.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected status 413, got %d: %s", rr.Code, rr.Body.String())
		}
		assertNoUploads(t, uploadDir)
	})

	t.Run("under limit is stored", func(t *testing.T) {
		useUploadTestConfig(t, 1, 0)

		rr := httptest.NewRecorder()
		uploadHandler(rr, multipartUploadRequest(t, imgData))

		if rr.Code != http.StatusOK {
			t.Fatalf("expected status 200, got %d: %s", rr.Code, rr.Body.String())
		}
	})
}

func TestURLUploadSizeLimit(t *testing.T) {
	big := make([]byte, 2<<20)

	t.Run("Content-Length over limit is rejected", func(t *testing.T) {
		uploadDir := useUploadTestConfig(t, 1, 0)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write(big)
		}))
		defer srv.Close()

		rr := httptest.NewRecorder()
		urlUploadHandler(rr, urlUploadRequest(srv.URL))

		if rr.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected status 413, got %d: %s", rr.Code, rr.Body.String())
		}
		assertNoUploads(t, uploadDir)
	})

	t.Run("body over limit without Content-Length is rejected", func(t *testing.T) {
		uploadDir := useUploadTestConfig(t, 1, 0)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Flushing before writing forces a chunked response with no Content-Length
			w.(http.Flusher).Flush()
			w.Write(big)
		}))
		defer srv.Close()

		rr := httptest.NewRecorder()
		urlUploadHandler(rr, urlUploadRequest(srv.URL))

		if rr.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected status 413, got %d: %s", rr.Code, rr.Body.String())
		}
		assertNoUploads(t, uploadDir)
	})
}
