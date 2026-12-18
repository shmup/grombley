package main

import (
	"bytes"
	"encoding/binary"
	"image/jpeg"
	"io"

	"github.com/gen2brain/h265/heic"
)

// heicMaxPixels caps the decoded image area; 8192x8192 still fits 48MP phone photos.
const heicMaxPixels = 8192 * 8192

// isHEIC checks the ftyp box for an HEVC brand. The generic mif1/msf1 brands
// don't count on their own because AVIF files use them too.
func isHEIC(header []byte) bool {
	if len(header) < 12 || string(header[4:8]) != "ftyp" {
		return false
	}
	size := int(binary.BigEndian.Uint32(header[:4]))
	if size < 12 {
		return false
	}
	end := min(size, len(header))

	// major brand at 8, minor version at 12, compatible brands from 16
	if isHEICBrand(header[8:12]) {
		return true
	}
	for i := 16; i+4 <= end; i += 4 {
		if isHEICBrand(header[i : i+4]) {
			return true
		}
	}
	return false
}

func isHEICBrand(brand []byte) bool {
	switch string(brand) {
	case "heic", "heix", "heim", "heis", "hevc", "hevx":
		return true
	}
	return false
}

func convertHEICToJPEG(src io.Reader) (io.Reader, error) {
	// HEIF keeps orientation in irot/imir boxes, which AutoRotate applies to the
	// pixels. The Exif orientation tag is not carried over, so nothing rotates twice.
	img, err := heic.Decode(src, heic.Options{AutoRotate: true, FrameSizeLimit: heicMaxPixels})
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		return nil, err
	}
	return &buf, nil
}
