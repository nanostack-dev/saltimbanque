package saltimbanque

import (
	"encoding/binary"
	"io"
	"os"
)

// A fragmented mp4 file is a list of boxes: its size in 4 bytes, a name in 4 bytes, and the
// content. After "ftyp" and "moov" come the parts, each a "moof" that describes the pictures
// in the "mdat" behind it.

// finishVideo makes the file that a browser has written ready for players, and returns how many
// parts it has. Half a part at the end is cut off, because a player stumbles over it.
func finishVideo(f *os.File) (parts int, err error) {
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}
	whole := int64(0) // where the last complete part ends
	for at := int64(0); at < end; {
		name, start, next := boxAt(f, at, end)
		if next == 0 {
			break // cut off
		}
		switch name {
		case "moof":
			if err := spreadPictures(f, start, next); err != nil {
				return 0, err
			}
		case "mdat":
			parts++
			whole = next
		default:
			whole = next
		}
		at = next
	}
	return parts, f.Truncate(whole)
}

// boxAt reads the start of a box. next is 0 when the box is not complete.
func boxAt(f *os.File, at, end int64) (name string, start, next int64) {
	header := make([]byte, 16)
	n, _ := f.ReadAt(header, at) // the end of the file is no error here
	if n < 8 {
		return "", 0, 0
	}
	size, start := int64(binary.BigEndian.Uint32(header)), at+8
	if size == 1 && n == len(header) { // too large for 4 bytes
		size, start = int64(binary.BigEndian.Uint64(header[8:])), at+16
	}
	if size < start-at || size > end-at {
		return "", 0, 0
	}
	return string(header[4:8]), start, at + size
}

// spreadPictures gives every picture of a part a moment of its own. A busy browser gives the
// first ones of a video the same time. Of those a player shows only one, often the empty page
// from before, and that until the page changes again.
func spreadPictures(f *os.File, at, end int64) error {
	for at < end {
		name, start, next := boxAt(f, at, end)
		switch {
		case next == 0:
			return nil
		case name == "traf":
			return spreadPictures(f, start, next)
		case name == "trun":
			run := make([]byte, next-start)
			if _, err := f.ReadAt(run, start); err != nil {
				return err
			}
			if spreadRun(run) {
				_, err := f.WriteAt(run, start)
				return err
			}
			return nil
		}
		at = next
	}
	return nil
}

// spreadRun takes the time for pictures that have none from the next one that has some. It
// reports whether it has changed something.
func spreadRun(run []byte) (changed bool) {
	const (
		offset, firstFlags       = 0x1, 0x4 // stand before the list
		duration                 = 0x100    // begins each entry
		size, flags, composition = 0x200, 0x400, 0x800
	)
	if len(run) < 8 {
		return false
	}
	has := binary.BigEndian.Uint32(run)
	list, entry := run[8:], 0
	for _, flag := range []uint32{offset, firstFlags} {
		if has&flag != 0 && len(list) >= 4 {
			list = list[4:]
		}
	}
	for _, flag := range []uint32{duration, size, flags, composition} {
		if has&flag != 0 {
			entry += 4
		}
	}
	if has&duration == 0 {
		return false
	}
	owed := uint32(0)
	for ; len(list) >= entry; list = list[entry:] {
		lasts := binary.BigEndian.Uint32(list)
		switch {
		case lasts == 0:
			owed++
			binary.BigEndian.PutUint32(list, 1)
			changed = true
		case owed > 0:
			taken := min(owed, lasts-1)
			owed -= taken
			binary.BigEndian.PutUint32(list, lasts-taken)
		}
	}
	return changed
}
