package main

import (
	"bytes"
	"image/jpeg"
	"io"

	"github.com/gen2brain/h265/heic"
)

// heicMaxPixels caps the decoded image area; 8192x8192 still fits 48MP phone photos.
const heicMaxPixels = 8192 * 8192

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
