package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func box(boxType string, payload ...[]byte) []byte {
	p := bytes.Join(payload, nil)
	b := make([]byte, 8, 8+len(p))
	binary.BigEndian.PutUint32(b, uint32(8+len(p)))
	copy(b[4:], boxType)
	return append(b, p...)
}

func largeBox(boxType string, payload ...[]byte) []byte {
	p := bytes.Join(payload, nil)
	b := make([]byte, 16, 16+len(p))
	binary.BigEndian.PutUint32(b, 1)
	copy(b[4:], boxType)
	binary.BigEndian.PutUint64(b[8:], uint64(16+len(p)))
	return append(b, p...)
}

func neutralized(b []byte, header int) []byte {
	c := bytes.Clone(b)
	copy(c[4:8], "free")
	clear(c[header:])
	return c
}

type testBox struct {
	boxType string
	offset  int
	size    int
}

// listTestBoxes walks the same containers as stripVideoMetadata. Fixtures
// only use 32-bit box sizes.
func listTestBoxes(t *testing.T, data []byte, offset, depth int) []testBox {
	var boxes []testBox
	for len(data) >= 8 {
		size := int(binary.BigEndian.Uint32(data))
		if size < 8 || size > len(data) {
			t.Fatalf("unexpected box size %d at offset %d", size, offset)
		}
		b := testBox{string(data[4:8]), offset, size}
		boxes = append(boxes, b)
		if depth < len(videoContainerBoxes) && b.boxType == videoContainerBoxes[depth] {
			boxes = append(boxes, listTestBoxes(t, data[8:size], offset+8, depth+1)...)
		}
		data = data[size:]
		offset += size
	}
	return boxes
}

func TestStripVideoMetadataFixtures(t *testing.T) {
	testCases := []struct {
		file    string
		secrets []string
	}{
		{"tests/videos/location.mp4", []string{"+40.7128-074.0060", "40,42.768N", "GPSLatitude"}},
		{"tests/videos/location.mov", []string{"+40.7128-074.0060", "com.apple.quicktime.location", "iPhone 15 Pro"}},
	}

	for _, tc := range testCases {
		t.Run(filepath.Base(tc.file), func(t *testing.T) {
			original, err := os.ReadFile(tc.file)
			if err != nil {
				t.Fatalf("failed to read fixture: %v", err)
			}
			for _, s := range tc.secrets {
				if !bytes.Contains(original, []byte(s)) {
					t.Fatalf("fixture is missing %q", s)
				}
			}

			data := bytes.Clone(original)
			if err := stripVideoMetadata(data); err != nil {
				t.Fatalf("stripVideoMetadata failed: %v", err)
			}

			for _, s := range tc.secrets {
				if bytes.Contains(data, []byte(s)) {
					t.Errorf("%q still present after stripping", s)
				}
			}

			// Every box keeps its offset and size; only metadata boxes change.
			want := bytes.Clone(original)
			stripped := 0
			for _, b := range listTestBoxes(t, original, 0, 0) {
				if b.boxType == "udta" || b.boxType == "meta" || b.boxType == "uuid" {
					copy(want[b.offset:], neutralized(original[b.offset:b.offset+b.size], 8))
					stripped++
				}
			}
			if stripped == 0 {
				t.Fatal("fixture has no metadata boxes")
			}
			if !bytes.Equal(data, want) {
				t.Error("stripped data differs outside metadata boxes")
			}

			ffprobe, err := exec.LookPath("ffprobe")
			if err != nil {
				t.Skip("ffprobe not found")
			}
			out := filepath.Join(t.TempDir(), filepath.Base(tc.file))
			if err := os.WriteFile(out, data, 0644); err != nil {
				t.Fatalf("failed to write stripped file: %v", err)
			}
			cmd := exec.Command(ffprobe, "-v", "error", "-count_frames",
				"-show_entries", "stream=nb_read_frames", "-of", "csv=p=0", out)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			frames, err := cmd.Output()
			if err != nil || stderr.Len() > 0 {
				t.Fatalf("ffprobe failed: %v %s", err, stderr.String())
			}
			if strings.TrimSpace(string(frames)) != "10" {
				t.Errorf("expected 10 decoded frames, got %q", frames)
			}
		})
	}
}

func TestStripVideoMetadataBoxes(t *testing.T) {
	otherUUID := bytes.Repeat([]byte{0x11}, 16)
	build := func(strip func(b []byte, header int) []byte) []byte {
		return bytes.Join([][]byte{
			box("ftyp", []byte("isom\x00\x00\x02\x00isommp41")),
			largeBox("moov",
				box("mvhd", make([]byte, 20)),
				box("trak",
					box("tkhd", make([]byte, 20)),
					strip(box("udta", []byte("secret trak udta")), 8),
					box("mdia",
						box("mdhd", make([]byte, 20)),
						strip(largeBox("meta", []byte("secret mdia meta")), 16),
					),
				),
				strip(box("uuid", xmpUUID, []byte("secret xmp")), 8),
				box("uuid", otherUUID, []byte("keep other uuid")),
				strip(box("udta", []byte("secret moov udta")), 8),
				[]byte{0, 0, 0, 0},
			),
			// size 0 extends to the end of the file
			{0, 0, 0, 0, 'm', 'd', 'a', 't'},
			box("udta", []byte("keep mdat")),
		}, nil)
	}

	data := build(func(b []byte, header int) []byte { return b })
	want := build(neutralized)

	if err := stripVideoMetadata(data); err != nil {
		t.Fatalf("stripVideoMetadata failed: %v", err)
	}
	if bytes.Contains(data, []byte("secret")) {
		t.Error("metadata still present after stripping")
	}
	if !bytes.Equal(data, want) {
		t.Errorf("unexpected result:\n got %q\nwant %q", data, want)
	}
}

func TestStripVideoMetadataMalformed(t *testing.T) {
	tooLarge := box("moov", box("udta", []byte("secret")))
	binary.BigEndian.PutUint32(tooLarge, uint32(len(tooLarge)+1))

	childTooLarge := box("moov", box("trak", box("udta", []byte("secret"))))
	binary.BigEndian.PutUint32(childTooLarge[8:], uint32(len(childTooLarge)))

	smallLargesize := largeBox("moov")
	binary.BigEndian.PutUint64(smallLargesize[8:], 8)

	hugeLargesize := largeBox("moov")
	binary.BigEndian.PutUint64(hugeLargesize[8:], 1<<63)

	testCases := map[string][]byte{
		"size past end":         tooLarge,
		"child past parent":     childTooLarge,
		"size below header":     {0, 0, 0, 4, 'm', 'o', 'o', 'v'},
		"truncated largesize":   {0, 0, 0, 1, 'm', 'o', 'o', 'v', 0, 0, 0, 0},
		"largesize below 16":    smallLargesize,
		"largesize past end":    hugeLargesize,
		"uuid past end of file": {0, 0, 0, 40, 'u', 'u', 'i', 'd', 0xbe, 0x7a},
	}

	for name, data := range testCases {
		t.Run(name, func(t *testing.T) {
			if err := stripVideoMetadata(data); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func FuzzStripVideoMetadata(f *testing.F) {
	for _, file := range []string{"tests/videos/location.mp4", "tests/videos/location.mov"} {
		data, err := os.ReadFile(file)
		if err != nil {
			f.Fatalf("failed to read fixture: %v", err)
		}
		f.Add(data)
	}
	f.Add(largeBox("moov", box("trak", box("udta"))))

	f.Fuzz(func(t *testing.T, data []byte) {
		stripVideoMetadata(data)
	})
}

func TestDetectContentTypeVideo(t *testing.T) {
	mp4, err := os.ReadFile("tests/videos/location.mp4")
	if err != nil {
		t.Fatalf("failed to read fixture: %v", err)
	}
	mov, err := os.ReadFile("tests/videos/location.mov")
	if err != nil {
		t.Fatalf("failed to read fixture: %v", err)
	}
	webm := []byte("\x1a\x45\xdf\xa3\x9f\x42\x86\x81\x01\x42\xf7\x81\x01\x42\xf2\x81\x04\x42\xf3\x81\x08\x42\x82\x84webm")

	testCases := map[string][]byte{".mp4": mp4, ".mov": mov, ".webm": webm}
	for want, data := range testCases {
		t.Run(want, func(t *testing.T) {
			ext, reader, err := newMimeTypeHandler().detectContentType(bytes.NewReader(data))
			if err != nil {
				t.Fatalf("detectContentType failed: %v", err)
			}
			if ext != want {
				t.Errorf("expected %s, got %s", want, ext)
			}
			got, _ := io.ReadAll(reader)
			if !bytes.Equal(got, data) {
				t.Error("returned reader doesn't yield the original data")
			}
		})
	}
}
