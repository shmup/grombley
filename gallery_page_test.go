package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

func TestGalleryPage(t *testing.T) {
	config.UploadPath = t.TempDir()
	config.ServePath = "/i/"
	mimeTypeHandler = *newMimeTypeHandler()
	for _, name := range []string{"b.png", "a.jpg", `x"onerror="y.jpg`, "notes.txt"} {
		if err := os.WriteFile(filepath.Join(config.UploadPath, name), nil, 0644); err != nil {
			t.Fatal(err)
		}
	}

	req := httptest.NewRequest("GET", "/g/", nil)
	req.URL.Path = `/g/b.png,missing.jpg,../a.jpg,notes.txt,a.jpg,x"onerror="y.jpg`
	rr := httptest.NewRecorder()
	galleryPageHandler(rr, req)

	var got []string
	for _, m := range regexp.MustCompile(`<img src="([^"]*)"`).FindAllStringSubmatch(rr.Body.String(), -1) {
		got = append(got, m[1])
	}
	want := []string{"/t/b.png", "/t/a.jpg", "/t/x%22onerror=%22y.jpg"}
	if !slices.Equal(got, want) {
		t.Errorf("expected thumbnails %q, got %q", want, got)
	}
}
