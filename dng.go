package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

const (
	tagImageWidth                  = 256
	tagImageLength                 = 257
	tagBitsPerSample               = 258
	tagCompression                 = 259
	tagPhotometric                 = 262
	tagStripOffsets                = 273
	tagOrientation                 = 274
	tagStripByteCounts             = 279
	tagTileOffsets                 = 324
	tagTileByteCounts              = 325
	tagSubIFDs                     = 330
	tagJPEGInterchangeFormat       = 513
	tagJPEGInterchangeFormatLength = 514
	tagDNGVersion                  = 50706
)

// dngSniffLen is how much of a TIFF upload is read to look for DNGVersion,
// since IFD0 can run past the usual 512 sniffed bytes.
const dngSniffLen = 64 << 10

// dngMaxIFDs bounds the SubIFD walk.
const dngMaxIFDs = 32

type tiffEntry struct {
	typ   uint16
	count uint32
	value []byte
}

type tiffFile struct {
	data  []byte
	order binary.ByteOrder
}

func isTIFF(header []byte) bool {
	_, err := newTIFF(header)
	return err == nil
}

// isDNG reports whether header is a TIFF whose IFD0 has a DNGVersion tag.
// header may be a prefix of the file.
func isDNG(header []byte) bool {
	t, err := newTIFF(header)
	if err != nil {
		return false
	}
	ifd, err := t.readIFD(t.order.Uint32(header[4:8]))
	if err != nil {
		return false
	}
	_, ok := ifd[tagDNGVersion]
	return ok
}

// detectDNG reads further into a TIFF upload and accepts it only if it is a
// DNG.
func detectDNG(header []byte, file io.Reader) (string, io.Reader, error) {
	rest, err := io.ReadAll(io.LimitReader(file, dngSniffLen-int64(len(header))))
	if err != nil {
		return "", nil, err
	}
	header = append(header, rest...)
	if !isDNG(header) {
		return "", nil, errors.New("unsupported type: image/tiff")
	}
	return ".dng", io.MultiReader(bytes.NewReader(header), file), nil
}

func newTIFF(data []byte) (*tiffFile, error) {
	if len(data) < 8 {
		return nil, errors.New("not a TIFF file")
	}
	switch string(data[:4]) {
	case "MM\x00*":
		return &tiffFile{data, binary.BigEndian}, nil
	case "II*\x00":
		return &tiffFile{data, binary.LittleEndian}, nil
	}
	return nil, errors.New("not a TIFF file")
}

// readIFD returns the IFD's integer entries. Entries whose values fall outside
// the data are left out, so a header prefix still yields the inline ones.
func (t *tiffFile) readIFD(offset uint32) (map[uint16]tiffEntry, error) {
	start := uint64(offset) + 2
	if start > uint64(len(t.data)) {
		return nil, errors.New("IFD offset out of range")
	}
	n := uint64(t.order.Uint16(t.data[offset:]))
	if start+n*12 > uint64(len(t.data)) {
		return nil, errors.New("IFD out of range")
	}

	ifd := make(map[uint16]tiffEntry, n)
	for i := range n {
		e := t.data[start+i*12 : start+i*12+12]
		typ := t.order.Uint16(e[2:])
		count := t.order.Uint32(e[4:])

		var size uint64
		switch typ {
		case 1: // BYTE
			size = 1
		case 3: // SHORT
			size = 2
		case 4, 13: // LONG, IFD
			size = 4
		default:
			continue
		}
		total := size * uint64(count)

		value := e[8 : 8+min(total, 4)]
		if total > 4 {
			valueOffset := uint64(t.order.Uint32(e[8:]))
			if valueOffset+total > uint64(len(t.data)) {
				continue
			}
			value = t.data[valueOffset : valueOffset+total]
		}
		ifd[t.order.Uint16(e)] = tiffEntry{typ, count, value}
	}
	return ifd, nil
}

func (t *tiffFile) at(e tiffEntry, i int) uint32 {
	switch e.typ {
	case 1:
		return uint32(e.value[i])
	case 3:
		return uint32(t.order.Uint16(e.value[2*i:]))
	default:
		return t.order.Uint32(e.value[4*i:])
	}
}

func (t *tiffFile) value(ifd map[uint16]tiffEntry, tag uint16) uint32 {
	e, ok := ifd[tag]
	if !ok || e.count == 0 {
		return 0
	}
	return t.at(e, 0)
}

// previewJPEG returns the IFD's image if it is an 8-bit RGB or YCbCr JPEG
// stored in one piece. Raw data is also JPEG-compressed in DNGs, but its
// Linear Raw or CFA photometric keeps it from matching.
func (t *tiffFile) previewJPEG(ifd map[uint16]tiffEntry) ([]byte, bool) {
	switch t.value(ifd, tagCompression) {
	case 6, 7:
	default:
		return nil, false
	}
	switch t.value(ifd, tagPhotometric) {
	case 2, 6: // RGB, YCbCr
	default:
		return nil, false
	}
	bits, ok := ifd[tagBitsPerSample]
	if !ok || bits.count == 0 {
		return nil, false
	}
	for i := range int(bits.count) {
		if t.at(bits, i) != 8 {
			return nil, false
		}
	}

	locations := [][2]uint16{
		{tagStripOffsets, tagStripByteCounts},
		{tagTileOffsets, tagTileByteCounts},
		{tagJPEGInterchangeFormat, tagJPEGInterchangeFormatLength},
	}
	for _, loc := range locations {
		offsets, ok1 := ifd[loc[0]]
		lengths, ok2 := ifd[loc[1]]
		if !ok1 || !ok2 || offsets.count != 1 || lengths.count != 1 {
			continue
		}
		start := uint64(t.at(offsets, 0))
		end := start + uint64(t.at(lengths, 0))
		if end > uint64(len(t.data)) || end-start < 4 {
			continue
		}
		jpg := t.data[start:end]
		if jpg[0] != 0xFF || jpg[1] != 0xD8 {
			continue
		}
		return jpg, true
	}
	return nil, false
}

// findDNGPreview returns the largest JPEG preview in IFD0 and its SubIFDs,
// along with the IFD0 orientation.
func findDNGPreview(data []byte) ([]byte, uint16, error) {
	t, err := newTIFF(data)
	if err != nil {
		return nil, 0, err
	}
	first := t.order.Uint32(data[4:8])
	ifd0, err := t.readIFD(first)
	if err != nil {
		return nil, 0, err
	}
	if _, ok := ifd0[tagDNGVersion]; !ok {
		return nil, 0, errors.New("not a DNG file")
	}

	orientation := uint16(1)
	if o := t.value(ifd0, tagOrientation); o >= 1 && o <= 8 {
		orientation = uint16(o)
	}

	var best []byte
	var bestArea uint64
	visited := map[uint32]bool{first: true}
	queue := []map[uint16]tiffEntry{ifd0}
	for len(queue) > 0 {
		ifd := queue[0]
		queue = queue[1:]

		if jpg, ok := t.previewJPEG(ifd); ok {
			area := uint64(t.value(ifd, tagImageWidth)) * uint64(t.value(ifd, tagImageLength))
			if best == nil || area > bestArea {
				best, bestArea = jpg, area
			}
		}

		subIFDs, ok := ifd[tagSubIFDs]
		if !ok {
			continue
		}
		for i := range int(subIFDs.count) {
			offset := t.at(subIFDs, i)
			if len(visited) >= dngMaxIFDs {
				break
			}
			if visited[offset] {
				continue
			}
			visited[offset] = true
			if sub, err := t.readIFD(offset); err == nil {
				queue = append(queue, sub)
			}
		}
	}

	if best == nil {
		return nil, 0, errors.New("no JPEG preview found in DNG")
	}
	return best, orientation, nil
}

// extractDNGPreview returns the DNG's embedded JPEG preview in place of the raw
// file.
func extractDNGPreview(src io.Reader) (io.Reader, error) {
	data, err := io.ReadAll(src)
	if err != nil {
		return nil, err
	}
	jpg, orientation, err := findDNGPreview(data)
	if err != nil {
		return nil, err
	}

	// DNG previews may leave rotation to the IFD0 Orientation tag. A preview
	// with an orientation of its own already describes its pixels.
	if orientation != 1 && getImageOrientation(jpg) == 1 {
		jpg, err = addOrientationTag(jpg, orientation)
		if err != nil {
			return nil, err
		}
	}
	return bytes.NewReader(jpg), nil
}
