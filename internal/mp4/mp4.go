// Package mp4 makes the videos that a browser writes ready for players.
package mp4

import (
	"encoding/binary"
	"io"
	"os"
	"time"
)

// A fragmented mp4 file is a list of boxes: its size in 4 bytes, a name in 4 bytes, and the
// content. After "ftyp" and "moov" come the parts, each a "moof" that describes the pictures
// in the "mdat" behind it.

// File is what Finish has found.
type File struct {
	Parts int // how many complete parts

	// The browser ends a video with its last picture once more, with the time of the end. Still is
	// how long that picture was there by then, or 0 when the file does not tell. In a video of a
	// few 100 ms it can be less than the truth, see spreadPictures.
	Still time.Duration

	Width, Height int           // of the picture
	Duration      time.Duration // of all pictures
}

// Finish makes the file that a browser has written ready for players. Half a part at the end
// is cut off, because a player stumbles over it. rate is how many pictures in one second the browser
// has taken at most.
func Finish(f *os.File, rate int) (v File, err error) {
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return v, err
	}
	scale, sum := uint32(0), uint64(0)
	var last, before uint32 // how long the last two pictures take
	whole := int64(0)       // where the last complete part ends
	for at := int64(0); at < end; {
		name, start, next := BoxAt(f, at, end)
		if next == 0 {
			break // cut off
		}
		switch name {
		case "moov":
			scale = timeScale(f, start, next)
			v.Width, v.Height = size(f, start, next)
			whole = next
		case "moof":
			times, err := spreadPictures(f, start, next, scale, scale/uint32(rate)) //nolint:gosec // 1 to 60
			if err != nil {
				return v, err
			}
			for _, t := range times {
				before, last = last, t
				sum += uint64(t)
			}
		case "mdat":
			v.Parts++
			whole = next
		default:
			whole = next
		}
		at = next
	}
	if scale > 0 {
		v.Still = time.Duration(before) * time.Second / time.Duration(scale)
		v.Duration = time.Duration(float64(sum) / float64(scale) * float64(time.Second))
	}
	return v, f.Truncate(whole)
}

// timeScale returns how many units of time a second has in the first track, or 0.
func timeScale(f *os.File, at, end int64) uint32 {
	for at < end {
		name, start, next := BoxAt(f, at, end)
		switch {
		case next == 0:
			return 0
		case name == "trak", name == "mdia":
			return timeScale(f, start, next)
		case name == "mdhd":
			header := make([]byte, 24)
			if n, _ := f.ReadAt(header, start); n < len(header) {
				return 0
			}
			if header[0] == 1 { // with times of 8 bytes
				return binary.BigEndian.Uint32(header[20:])
			}
			return binary.BigEndian.Uint32(header[12:])
		}
		at = next
	}
	return 0
}

// size returns that of the first track.
func size(f *os.File, at, end int64) (width, height int) {
	for at < end {
		name, start, next := BoxAt(f, at, end)
		switch {
		case next == 0:
			return 0, 0
		case name == "trak":
			return size(f, start, next)
		case name == "tkhd": // they are the last, as whole numbers of 16 bits with a fraction of 16
			sides := make([]byte, 8)
			if n, _ := f.ReadAt(sides, next-8); n < len(sides) {
				return 0, 0
			}
			return int(binary.BigEndian.Uint16(sides)), int(binary.BigEndian.Uint16(sides[4:]))
		}
		at = next
	}
	return 0, 0
}

// BoxAt reads the start of a box. next is 0 when the box is not complete.
func BoxAt(f *os.File, at, end int64) (name string, start, next int64) {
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

// spreadPictures gives every picture of a part a moment of its own. The browser counts the time of
// the first picture from the start of the recording, and that of all others from the first one. So
// the pictures that come next have the same time as the first, for as long as that one took to
// come: 20 ms, or some 100 ms on a slow machine. A player shows only the first of pictures that are
// less than a millisecond apart, often the empty page, and that until the page changes again.
//
// It returns how long each picture took before. scale is the number of units in a second, and period
// the time between two pictures that the browser takes one after the other.
func spreadPictures(f *os.File, at, end int64, scale, period uint32) (times []uint32, err error) {
	for at < end {
		name, start, next := BoxAt(f, at, end)
		switch {
		case next == 0:
			return nil, nil
		case name == "traf":
			return spreadPictures(f, start, next, scale, period)
		case name == "trun":
			run := make([]byte, next-start)
			if _, err := f.ReadAt(run, start); err != nil {
				return nil, err
			}
			times, changed := spreadRun(run, max(scale/1000, 1), period)
			if changed {
				_, err = f.WriteAt(run, start)
			}
			return times, err
		}
		at = next
	}
	return nil, nil
}

// spreadRun shares the time of a picture with those right before it that have less than least. Each
// gets a period, or less when there is not enough. It returns the times from before, and reports
// whether it has changed something.
func spreadRun(run []byte, least, period uint32) (times []uint32, changed bool) {
	const (
		offset, firstFlags       = 0x1, 0x4 // stand before the list
		duration                 = 0x100    // begins each entry
		size, flags, composition = 0x200, 0x400, 0x800
	)
	if len(run) < 8 {
		return nil, false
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
		return nil, false
	}
	set := func(i int, lasts uint32) { binary.BigEndian.PutUint32(list[i*entry:], lasts) }
	first, sum := 0, uint32(0) // of the pictures that share their time
	for i := 0; (i+1)*entry <= len(list); i++ {
		lasts := binary.BigEndian.Uint32(list[i*entry:])
		times = append(times, lasts)
		sum += lasts
		n := uint32(i - first + 1) //nolint:gosec // small
		if sum < n*least {
			continue
		}
		if n > 1 {
			changed = true
			share := min(period, sum/n)
			for ; first < i; first++ {
				set(first, share)
				sum -= share
			}
			set(i, sum)
		}
		first, sum = i+1, 0
	}
	// The next part begins with the time that these ones have.
	for ; first < len(times); first++ {
		if times[first] == 0 {
			set(first, 1)
			changed = true
		}
	}
	return times, changed
}
