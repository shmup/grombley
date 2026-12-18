package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type testEntry struct {
	tag, typ uint16
	values   []uint32
}

type testByteOrder interface {
	binary.ByteOrder
	binary.AppendByteOrder
}

// testDNG lays out header, JPEG data, SubIFD, then IFD0.
type testDNG struct {
	order          testByteOrder
	preview, sub   []byte
	subPhotometric uint32
	subBits        uint32
	orientation    uint32
	plainTIFF      bool
}

func (d testDNG) build(t testing.TB) (data []byte, ifd0, subIFD uint32) {
	t.Helper()
	o := d.order
	if o == binary.BigEndian {
		data = []byte("MM\x00*\x00\x00\x00\x00")
	} else {
		data = []byte("II*\x00\x00\x00\x00\x00")
	}

	previewOffset := uint32(len(data))
	data = append(data, d.preview...)
	subOffset := uint32(len(data))
	data = append(data, d.sub...)

	writeIFD := func(entries []testEntry) uint32 {
		slices.SortFunc(entries, func(a, b testEntry) int { return int(a.tag) - int(b.tag) })
		offset := uint32(len(data))
		tailOffset := offset + 2 + 12*uint32(len(entries)) + 4
		var tail []byte
		data = o.AppendUint16(data, uint16(len(entries)))
		for _, e := range entries {
			var value []byte
			for _, v := range e.values {
				switch e.typ {
				case 1:
					value = append(value, byte(v))
				case 3:
					value = o.AppendUint16(value, uint16(v))
				default:
					value = o.AppendUint32(value, v)
				}
			}
			data = o.AppendUint16(data, e.tag)
			data = o.AppendUint16(data, e.typ)
			data = o.AppendUint32(data, uint32(len(e.values)))
			if len(value) <= 4 {
				data = append(data, append(value, make([]byte, 4-len(value))...)...)
			} else {
				data = o.AppendUint32(data, tailOffset+uint32(len(tail)))
				tail = append(tail, value...)
			}
		}
		data = o.AppendUint32(data, 0)
		data = append(data, tail...)
		return offset
	}

	size := func(jpg []byte) (uint32, uint32) {
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(jpg))
		if err != nil {
			t.Fatalf("failed to decode test JPEG: %v", err)
		}
		return uint32(cfg.Width), uint32(cfg.Height)
	}

	subW, subH := size(d.sub)
	subIFD = writeIFD([]testEntry{
		{254, 4, []uint32{0}},
		{tagImageWidth, 4, []uint32{subW}},
		{tagImageLength, 4, []uint32{subH}},
		{tagBitsPerSample, 3, []uint32{d.subBits, d.subBits, d.subBits}},
		{tagCompression, 3, []uint32{7}},
		{tagPhotometric, 3, []uint32{d.subPhotometric}},
		{tagStripOffsets, 4, []uint32{subOffset}},
		{tagStripByteCounts, 4, []uint32{uint32(len(d.sub))}},
	})

	w, h := size(d.preview)
	entries := []testEntry{
		{254, 4, []uint32{1}},
		{tagImageWidth, 4, []uint32{w}},
		{tagImageLength, 4, []uint32{h}},
		{tagBitsPerSample, 3, []uint32{8, 8, 8}},
		{tagCompression, 3, []uint32{7}},
		{tagPhotometric, 3, []uint32{6}},
		{tagStripOffsets, 4, []uint32{previewOffset}},
		{tagOrientation, 3, []uint32{max(d.orientation, 1)}},
		{tagStripByteCounts, 4, []uint32{uint32(len(d.preview))}},
		{tagSubIFDs, 4, []uint32{subIFD}},
	}
	if !d.plainTIFF {
		entries = append(entries, testEntry{tagDNGVersion, 1, []uint32{1, 4, 0, 0}})
	}
	ifd0 = writeIFD(entries)
	o.PutUint32(data[4:], ifd0)
	return data, ifd0, subIFD
}

// patchEntry overwrites the first inline value of tag in the IFD at offset.
func patchEntry(t *testing.T, data []byte, o binary.ByteOrder, offset uint32, tag uint16, value uint32) {
	t.Helper()
	n := uint32(o.Uint16(data[offset:]))
	for i := range n {
		e := data[offset+2+12*i:]
		if o.Uint16(e) != tag {
			continue
		}
		if o.Uint16(e[2:]) == 3 {
			o.PutUint16(e[8:], uint16(value))
		} else {
			o.PutUint32(e[8:], value)
		}
		return
	}
	t.Fatalf("tag %d not found", tag)
}

func testJPEG(t testing.TB, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{uint8(x * 4), uint8(y * 4), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("failed to encode test JPEG: %v", err)
	}
	return buf.Bytes()
}

// newTestDNG has a 64x48 YCbCr preview in IFD0 and a larger Linear Raw
// SubIFD that is JPEG data too, so only the photometric and bit depth checks
// keep it from being picked.
func newTestDNG(t testing.TB, order testByteOrder) testDNG {
	return testDNG{
		order:          order,
		preview:        testJPEG(t, 64, 48),
		sub:            testJPEG(t, 128, 96),
		subPhotometric: 34892,
		subBits:        10,
	}
}

var byteOrders = []testByteOrder{binary.BigEndian, binary.LittleEndian}

func TestFindDNGPreview(t *testing.T) {
	for _, order := range byteOrders {
		t.Run(order.String(), func(t *testing.T) {
			d := newTestDNG(t, order)
			d.orientation = 6
			data, _, _ := d.build(t)

			if !isDNG(data) {
				t.Errorf("isDNG = false")
			}
			jpg, orientation, err := findDNGPreview(data)
			if err != nil {
				t.Fatalf("findDNGPreview failed: %v", err)
			}
			if !bytes.Equal(jpg, d.preview) {
				t.Errorf("returned %d bytes, not the IFD0 preview", len(jpg))
			}
			if orientation != 6 {
				t.Errorf("orientation is %d; want 6", orientation)
			}

			// a YCbCr preview in a SubIFD wins when it is larger
			d.subPhotometric, d.subBits = 6, 8
			data, _, _ = d.build(t)
			jpg, _, err = findDNGPreview(data)
			if err != nil || !bytes.Equal(jpg, d.sub) {
				t.Errorf("larger SubIFD preview not picked: %v", err)
			}

			// either check alone keeps the raw SubIFD out
			d.subBits = 10
			data, _, _ = d.build(t)
			jpg, _, err = findDNGPreview(data)
			if err != nil || !bytes.Equal(jpg, d.preview) {
				t.Errorf("10-bit SubIFD was not skipped: %v", err)
			}
			d.subPhotometric, d.subBits = 34892, 8
			data, _, _ = d.build(t)
			jpg, _, err = findDNGPreview(data)
			if err != nil || !bytes.Equal(jpg, d.preview) {
				t.Errorf("8-bit Linear Raw SubIFD was not skipped: %v", err)
			}
		})
	}
}

func TestFindDNGPreviewMalformed(t *testing.T) {
	for _, order := range byteOrders {
		t.Run(order.String(), func(t *testing.T) {
			d := newTestDNG(t, order)
			good, ifd0, _ := d.build(t)

			for n := range len(good) {
				if _, _, err := findDNGPreview(good[:n]); err == nil {
					t.Fatalf("no error for file truncated to %d bytes", n)
				}
			}

			cases := []struct {
				name  string
				patch func(data []byte)
			}{
				{"IFD0 past EOF", func(data []byte) { order.PutUint32(data[4:], uint32(len(data))) }},
				{"IFD0 entry count past EOF", func(data []byte) { order.PutUint16(data[ifd0:], 0xFFFF) }},
				{"preview offset past EOF", func(data []byte) {
					patchEntry(t, data, order, ifd0, tagStripOffsets, uint32(len(data)))
				}},
				{"preview length past EOF", func(data []byte) {
					patchEntry(t, data, order, ifd0, tagStripByteCounts, 0xFFFFFFFF)
				}},
				{"preview offset wraps", func(data []byte) {
					patchEntry(t, data, order, ifd0, tagStripOffsets, 0xFFFFFFF0)
				}},
				{"preview not a JPEG", func(data []byte) {
					patchEntry(t, data, order, ifd0, tagStripOffsets, 0)
				}},
				{"IFD loop", func(data []byte) {
					patchEntry(t, data, order, ifd0, tagSubIFDs, ifd0)
					patchEntry(t, data, order, ifd0, tagCompression, 1)
				}},
				{"SubIFD past EOF", func(data []byte) {
					patchEntry(t, data, order, ifd0, tagSubIFDs, 0xFFFFFFFF)
					patchEntry(t, data, order, ifd0, tagCompression, 1)
				}},
			}
			for _, tc := range cases {
				data := bytes.Clone(good)
				tc.patch(data)
				if _, _, err := findDNGPreview(data); err == nil {
					t.Errorf("%s: no error", tc.name)
				}
			}

			d.plainTIFF = true
			plain, _, _ := d.build(t)
			if isDNG(plain) {
				t.Errorf("plain TIFF: isDNG = true")
			}
			if _, _, err := findDNGPreview(plain); err == nil {
				t.Errorf("plain TIFF: no error")
			}

			// a SubIFD pointing back at IFD0 still finds the preview
			data := bytes.Clone(good)
			patchEntry(t, data, order, ifd0, tagSubIFDs, ifd0)
			if jpg, _, err := findDNGPreview(data); err != nil || !bytes.Equal(jpg, d.preview) {
				t.Errorf("IFD loop with a preview: %v", err)
			}
		})
	}
}

func TestExtractDNGPreviewOrientation(t *testing.T) {
	d := newTestDNG(t, binary.BigEndian)

	tests := []struct {
		name           string
		dngOrientation uint32
		jpegOrient     uint16
		want           uint16
	}{
		{"from IFD0", 6, 0, 6},
		{"preview's own", 6, 3, 3},
		{"upright", 1, 0, 1},
	}
	for _, tc := range tests {
		d.orientation = tc.dngOrientation
		d.preview = testJPEG(t, 64, 48)
		if tc.jpegOrient != 0 {
			var err error
			d.preview, err = addOrientationTag(d.preview, tc.jpegOrient)
			if err != nil {
				t.Fatalf("failed to tag preview: %v", err)
			}
		}
		data, _, _ := d.build(t)

		r, err := extractDNGPreview(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s: extractDNGPreview failed: %v", tc.name, err)
		}
		jpg, _ := io.ReadAll(r)
		if got := getImageOrientation(jpg); got != tc.want {
			t.Errorf("%s: orientation is %d; want %d", tc.name, got, tc.want)
		}
		if _, err := jpeg.Decode(bytes.NewReader(jpg)); err != nil {
			t.Errorf("%s: result does not decode: %v", tc.name, err)
		}
	}
}

func TestDetectDNG(t *testing.T) {
	m := newMimeTypeHandler()
	detect := func(r io.Reader) (string, []byte) {
		t.Helper()
		ext, reader, err := m.detectContentType(r)
		if err != nil {
			return "", nil
		}
		rest, _ := io.ReadAll(reader)
		return ext, rest
	}

	for _, order := range byteOrders {
		d := newTestDNG(t, order)
		data, ifd0, _ := d.build(t)
		if ifd0 < 512 {
			t.Fatalf("IFD0 at %d; the test wants it past the first 512 bytes", ifd0)
		}
		ext, rest := detect(bytes.NewReader(data))
		if ext != ".dng" {
			t.Errorf("%s DNG: got %q; want .dng", order, ext)
		}
		if !bytes.Equal(rest, data) {
			t.Errorf("%s DNG: reader returned %d of %d bytes", order, len(rest), len(data))
		}

		d.plainTIFF = true
		data, _, _ = d.build(t)
		if ext, _ := detect(bytes.NewReader(data)); ext != "" {
			t.Errorf("%s plain TIFF: got %q; want unsupported", order, ext)
		}
	}

	files := map[string]string{
		"tests/images/test.jpg":   ".jpg",
		"tests/images/slimer.png": ".png",
	}
	for file, want := range files {
		f, err := os.Open(file)
		if err != nil {
			t.Fatalf("failed to open %s: %v", file, err)
		}
		ext, _ := detect(f)
		f.Close()
		if ext != want {
			t.Errorf("%s: got %q; want %q", file, ext, want)
		}
	}
	if ext, _ := detect(strings.NewReader("GIF89a\x01\x00\x01\x00\x00\x00\x00")); ext != ".gif" {
		t.Errorf("gif: got %q; want .gif", ext)
	}
}

func uploadBytes(t *testing.T, data []byte) *http.Response {
	t.Helper()

	oldConfig, oldHashes, oldHandler := config, hashes, mimeTypeHandler
	t.Cleanup(func() { config, hashes, mimeTypeHandler = oldConfig, oldHashes, oldHandler })
	config.UploadPath = t.TempDir()
	config.ServePath = "/i/"
	hashes = map[string]string{}
	mimeTypeHandler = *newMimeTypeHandler()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, _ := mw.CreateFormFile("file", "upload")
	part.Write(data)
	mw.Close()

	req := httptest.NewRequest("POST", "/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rr := httptest.NewRecorder()
	uploadHandler(rr, req)
	return rr.Result()
}

func TestUploadDNG(t *testing.T) {
	for _, order := range byteOrders {
		d := newTestDNG(t, order)
		d.orientation = 6
		data, _, _ := d.build(t)

		resp := uploadBytes(t, data)
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: upload returned %d: %s", order, resp.StatusCode, body)
		}
		url := strings.TrimSpace(string(body))
		if !strings.HasSuffix(url, ".jpg") {
			t.Fatalf("%s: expected a .jpg URL, got %q", order, url)
		}

		stored, err := os.ReadFile(filepath.Join(config.UploadPath, filepath.Base(url)))
		if err != nil {
			t.Fatalf("%s: failed to read stored file: %v", order, err)
		}
		img, err := jpeg.Decode(bytes.NewReader(stored))
		if err != nil {
			t.Fatalf("%s: stored file does not decode: %v", order, err)
		}
		if b := img.Bounds(); b.Dx() != 64 || b.Dy() != 48 {
			t.Errorf("%s: stored image is %dx%d; want 64x48", order, b.Dx(), b.Dy())
		}
		if o := getImageOrientation(stored); o != 6 {
			t.Errorf("%s: stored orientation is %d; want 6", order, o)
		}
	}
}

func TestUploadDNGWithoutPreview(t *testing.T) {
	d := newTestDNG(t, binary.LittleEndian)
	data, ifd0, _ := d.build(t)
	patchEntry(t, data, binary.LittleEndian, ifd0, tagCompression, 1)

	resp := uploadBytes(t, data)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("upload returned %d; want 400", resp.StatusCode)
	}
	if files, _ := os.ReadDir(config.UploadPath); len(files) != 0 {
		t.Errorf("%d files stored; want none", len(files))
	}
}

func FuzzFindDNGPreview(f *testing.F) {
	for _, order := range byteOrders {
		data, _, _ := newTestDNG(f, order).build(f)
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		isDNG(data)
		jpg, _, err := findDNGPreview(data)
		if err == nil && (len(jpg) < 4 || jpg[0] != 0xFF || jpg[1] != 0xD8) {
			t.Errorf("returned a preview without a JPEG header")
		}
	})
}
