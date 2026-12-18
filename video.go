package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

// Containers descended into, by depth: top level, moov, trak, mdia.
// mdat is never descended into.
var videoContainerBoxes = []string{"moov", "trak", "mdia"}

// BE7ACFCB-97A9-42E8-9C71-999491E3AFAC
var xmpUUID = []byte{0xbe, 0x7a, 0xcf, 0xcb, 0x97, 0xa9, 0x42, 0xe8, 0x9c, 0x71, 0x99, 0x94, 0x91, 0xe3, 0xaf, 0xac}

// stripVideoMetadata neutralizes udta, meta, and XMP uuid boxes in MP4 and
// QuickTime data in place by renaming them to "free" and zeroing their
// payload. Box sizes never change, so chunk offsets into mdat stay valid.
// Malformed box structures return an error.
func stripVideoMetadata(data []byte) error {
	return stripVideoBoxes(data, 0)
}

func stripVideoBoxes(data []byte, depth int) error {
	// Fewer than 8 trailing bytes can't hold a box; QuickTime may pad
	// containers with a 4-byte zero terminator.
	for len(data) >= 8 {
		size := uint64(binary.BigEndian.Uint32(data[0:4]))
		boxType := string(data[4:8])
		header := uint64(8)
		switch size {
		case 0:
			size = uint64(len(data))
		case 1:
			if len(data) < 16 {
				return fmt.Errorf("truncated %q box header", boxType)
			}
			size = binary.BigEndian.Uint64(data[8:16])
			header = 16
		}
		if size < header || size > uint64(len(data)) {
			return fmt.Errorf("invalid %q box size %d", boxType, size)
		}
		box := data[:size]
		payload := box[header:]

		isXMP := boxType == "uuid" && len(payload) >= 16 && bytes.Equal(payload[:16], xmpUUID)
		if boxType == "udta" || boxType == "meta" || isXMP {
			copy(box[4:8], "free")
			clear(payload)
		} else if depth < len(videoContainerBoxes) && boxType == videoContainerBoxes[depth] {
			if err := stripVideoBoxes(payload, depth+1); err != nil {
				return err
			}
		}
		data = data[size:]
	}
	return nil
}
