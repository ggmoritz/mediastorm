package media

import "encoding/binary"

// pgs returns a Blu-ray bitmap subtitle stream (.sup): a white box in the
// lower third, shown for two seconds out of every four. ffmpeg cannot turn
// text into bitmap subtitles, and the lab only has to see whether the box is
// burned in, so it is drawn here.
func pgs(seconds int) []byte {
	const (
		videoW, videoH = 1920, 1080
		w, h           = 640, 80
		x, y           = (videoW - w) / 2, 860
	)
	var out []byte
	seg := func(pts uint32, kind byte, body []byte) {
		out = append(out, 'P', 'G')
		out = binary.BigEndian.AppendUint32(out, pts)
		out = binary.BigEndian.AppendUint32(out, 0)
		out = append(out, kind)
		out = binary.BigEndian.AppendUint16(out, uint16(len(body)))
		out = append(out, body...)
	}
	u16 := func(v ...int) []byte {
		var b []byte
		for _, n := range v {
			b = binary.BigEndian.AppendUint16(b, uint16(n))
		}
		return b
	}

	// One line: 640 pixels of colour 1, then end of line.
	line := []byte{0x00, 0xC0 | byte(w>>8), byte(w & 0xFF), 0x01, 0x00, 0x00}
	var rle []byte
	for i := 0; i < h; i++ {
		rle = append(rle, line...)
	}
	window := append([]byte{1, 0}, u16(x, y, w, h)...)
	palette := []byte{0, 0, 1, 235, 128, 128, 255} // colour 1: opaque white
	size := len(rle) + 4
	object := append([]byte{0, 0, 0, 0xC0, byte(size >> 16), byte(size >> 8), byte(size)}, u16(w, h)...)
	object = append(object, rle...)

	composition := 0
	for s := 0; s < seconds; s += 4 {
		on, off := uint32(s*90000), uint32((s+2)*90000)
		show := append(u16(videoW, videoH), 0x10)
		show = append(show, u16(composition)...)
		show = append(show, 0x80, 0, 0, 1, 0, 0, 0, 0)
		show = append(show, u16(x, y)...)
		seg(on, 0x16, show)
		seg(on, 0x17, window)
		seg(on, 0x14, palette)
		seg(on, 0x15, object)
		seg(on, 0x80, nil)

		hide := append(u16(videoW, videoH), 0x10)
		hide = append(hide, u16(composition+1)...)
		hide = append(hide, 0, 0, 0, 0)
		seg(off, 0x16, hide)
		seg(off, 0x17, window)
		seg(off, 0x80, nil)
		composition += 2
	}
	return out
}
