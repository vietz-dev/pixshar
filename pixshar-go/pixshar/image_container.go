package pixshar

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
)

var errNoDecodedImage = errors.New("image converter returned no image")

func confirmPhotoTruncation(err error, kind, input string) error {
	if !errors.Is(err, errNoDecodedImage) {
		return err
	}
	var truncated func(*os.File, int64) bool
	switch kind {
	case "png":
		truncated = truncatedPNG
	case "heic":
		truncated = truncatedHEIC
	default:
		return err
	}
	file, openErr := os.Open(input)
	if openErr != nil {
		return err
	}
	defer file.Close()
	info, statErr := file.Stat()
	if statErr != nil {
		return err
	}
	// Verify the local file's framing instead of trusting an ambiguous decoder failure.
	if truncated(file, info.Size()) {
		return fmt.Errorf("%w: truncated %s data", invalidImage, kind)
	}
	return err
}

func truncatedPNG(file *os.File, size int64) bool {
	var header [8]byte
	for offset := int64(8); offset <= size; {
		// Every chunk includes its length, type and CRC, and a complete PNG ends with IEND.
		if size-offset < 12 {
			return true
		}
		if _, err := file.ReadAt(header[:], offset); err != nil {
			return false
		}
		length := int64(binary.BigEndian.Uint32(header[:4]))
		if length > size-offset-12 {
			return true
		}
		if string(header[4:]) == "IEND" {
			return false
		}
		offset += length + 12
	}
	return false
}

func truncatedHEIC(file *os.File, size int64) bool {
	var header [8]byte
	for offset := int64(0); size-offset >= 8; {
		if _, err := file.ReadAt(header[:], offset); err != nil {
			return false
		}
		length := uint64(binary.BigEndian.Uint32(header[:4]))
		minimum := uint64(8)
		switch length {
		case 0:
			// A box with no explicit size legally extends to EOF.
			return false
		case 1:
			minimum = 16
			if size-offset < int64(minimum) {
				return true
			}
			if _, err := file.ReadAt(header[:], offset+8); err != nil {
				return false
			}
			length = binary.BigEndian.Uint64(header[:])
		}
		if length < minimum {
			return false
		}
		if length > uint64(size-offset) {
			return true
		}
		offset += int64(length)
	}
	return false
}
