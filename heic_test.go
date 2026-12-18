package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ftypHeader(major string, compatible ...string) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(16+4*len(compatible)))
	b = append(b, "ftyp"+major+"\x00\x00\x00\x00"...)
	for _, brand := range compatible {
		b = append(b, brand...)
	}
	return b
}

func TestDetectHEIC(t *testing.T) {
	m := newMimeTypeHandler()

	files := map[string]string{
		"tests/images/test.heic":    ".heic",
		"tests/images/rotated.heic": ".heic",
		"tests/images/test.jpg":     ".jpg",
		"tests/images/slimer.png":   ".png",
	}
	for file, want := range files {
		f, err := os.Open(file)
		if err != nil {
			t.Fatalf("failed to open %s: %v", file, err)
		}
		ext, _, err := m.detectContentType(f)
		f.Close()
		if err != nil || ext != want {
			t.Errorf("%s: got %q, %v; want %q", file, ext, err, want)
		}
	}

	ext, _, err := m.detectContentType(strings.NewReader("GIF89a\x01\x00\x01\x00\x00\x00\x00"))
	if err != nil || ext != ".gif" {
		t.Errorf("gif: got %q, %v; want .gif", ext, err)
	}

	headers := []struct {
		name   string
		header []byte
		want   bool
	}{
		{"heic major", ftypHeader("heic", "mif1", "heic"), true},
		{"mif1 major with heic compatible", ftypHeader("mif1", "MiHE", "heic"), true},
		{"heix major", ftypHeader("heix", "mif1"), true},
		{"avif", ftypHeader("avif", "avif", "mif1", "miaf"), false},
		{"mif1 only", ftypHeader("mif1", "mif1", "miaf"), false},
		{"msf1 only", ftypHeader("msf1", "msf1", "iso8"), false},
		{"mp4", ftypHeader("isom", "isom", "mp41"), false},
		{"too short", []byte("\x00\x00\x00\x18ftyp"), false},
	}
	for _, tc := range headers {
		if got := isHEIC(tc.header); got != tc.want {
			t.Errorf("%s: isHEIC = %v; want %v", tc.name, got, tc.want)
		}
	}

	// brands past the end of the ftyp box belong to another box
	outside := append(ftypHeader("mif1", "mif1"), "heic"...)
	if isHEIC(outside) {
		t.Errorf("isHEIC matched a brand outside the ftyp box")
	}
}

func uploadFile(t *testing.T, path string) image.Image {
	t.Helper()

	oldConfig, oldHashes, oldHandler := config, hashes, mimeTypeHandler
	t.Cleanup(func() { config, hashes, mimeTypeHandler = oldConfig, oldHashes, oldHandler })
	config.UploadPath = t.TempDir()
	config.ServePath = "/i/"
	hashes = map[string]string{}
	mimeTypeHandler = *newMimeTypeHandler()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read %s: %v", path, err)
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, _ := mw.CreateFormFile("file", filepath.Base(path))
	part.Write(data)
	mw.Close()

	req := httptest.NewRequest("POST", "/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rr := httptest.NewRecorder()
	uploadHandler(rr, req)

	resp := rr.Result()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload returned %d: %s", resp.StatusCode, respBody)
	}
	url := strings.TrimSpace(string(respBody))
	if !strings.HasSuffix(url, ".jpg") {
		t.Fatalf("expected a .jpg URL, got %q", url)
	}

	stored, err := os.ReadFile(filepath.Join(config.UploadPath, filepath.Base(url)))
	if err != nil {
		t.Fatalf("failed to read stored file: %v", err)
	}
	if orientation := getImageOrientation(stored); orientation != 1 {
		t.Errorf("stored orientation is %d; want 1", orientation)
	}
	img, format, err := image.Decode(bytes.NewReader(stored))
	if err != nil {
		t.Fatalf("failed to decode stored file: %v", err)
	}
	if format != "jpeg" {
		t.Errorf("stored format is %q; want jpeg", format)
	}
	return img
}

func TestUploadHEIC(t *testing.T) {
	img := uploadFile(t, "tests/images/test.heic")
	if b := img.Bounds(); b.Dx() != 284 || b.Dy() != 213 {
		t.Errorf("stored image has dimensions %d,%d; want 284,213", b.Dx(), b.Dy())
	}
}

func TestUploadHEICOrientation(t *testing.T) {
	// rotated.heic stores a portrait picture sideways with an irot box and
	// an Exif orientation of 6, the way iPhones write them.
	img := uploadFile(t, "tests/images/rotated.heic")
	b := img.Bounds()
	if b.Dx() != 64 || b.Dy() != 96 {
		t.Fatalf("stored image has dimensions %d,%d; want 64,96", b.Dx(), b.Dy())
	}

	corners := []struct {
		name string
		x, y int
		want color.RGBA
	}{
		{"top left", 16, 24, color.RGBA{255, 0, 0, 255}},
		{"top right", 48, 24, color.RGBA{0, 255, 0, 255}},
		{"bottom left", 16, 72, color.RGBA{0, 0, 255, 255}},
		{"bottom right", 48, 72, color.RGBA{255, 255, 0, 255}},
	}
	for _, c := range corners {
		r, g, bl, _ := img.At(c.x, c.y).RGBA()
		got := color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(bl >> 8), 255}
		if !closeColor(got, c.want) {
			t.Errorf("%s is %v; want about %v", c.name, got, c.want)
		}
	}
}

func closeColor(a, b color.RGBA) bool {
	near := func(x, y uint8) bool { d := int(x) - int(y); return d > -40 && d < 40 }
	return near(a.R, b.R) && near(a.G, b.G) && near(a.B, b.B)
}
