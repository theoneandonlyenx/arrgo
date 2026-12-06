package subtitles

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

const movieHashChunkBytes = 64 << 10

// MovieHash is the OSDb checksum OpenSubtitles identifies a media file by: the
// file size plus every little-endian uint64 of the first and last 64 KiB, with
// wrapping arithmetic. An unreadable file, or one under 128 KiB, has no hash.
func MovieHash(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() < 2*movieHashChunkBytes {
		return ""
	}
	sum := uint64(info.Size())
	chunk := make([]byte, movieHashChunkBytes)
	for _, offset := range []int64{0, info.Size() - movieHashChunkBytes} {
		if _, err := io.ReadFull(io.NewSectionReader(file, offset, movieHashChunkBytes), chunk); err != nil {
			return ""
		}
		for i := 0; i < len(chunk); i += 8 {
			sum += binary.LittleEndian.Uint64(chunk[i:])
		}
	}
	return fmt.Sprintf("%016x", sum)
}
