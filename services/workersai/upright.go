package workersai

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"slices"
)

// mostTurned bounds the pixels of a picture that is turned, which takes four bytes for each.
const mostTurned = 64 << 20

// upright is p turned the way up its camera noted. Screens heed that note, but models may not, and would then look at a picture on its side and find things elsewhere than the screen shows them.
func upright(p Picture) Picture {
	turn := orientation(p.Data)
	if turn < 2 || p.Width*p.Height > mostTurned {
		return p
	}
	img, _, err := image.Decode(bytes.NewReader(p.Data))
	if err != nil {
		return p
	}
	from, ok := img.(image.RGBA64Image)
	if !ok {
		return p
	}
	min, w, h := img.Bounds().Min, img.Bounds().Dx(), img.Bounds().Dy()
	size := image.Rect(0, 0, w, h)
	if turn >= 5 {
		size = image.Rect(0, 0, h, w)
	}
	to := image.NewRGBA(size)
	for y := range size.Dy() {
		for x := range size.Dx() {
			// Where the pixel comes from: 5 to 8 lie on their side, and the rest are mirrored or upside down.
			i, j := x, y
			if turn >= 5 {
				i, j = y, x
			}
			if slices.Contains([]int{2, 3, 7, 8}, turn) {
				i = w - 1 - i
			}
			if slices.Contains([]int{3, 4, 6, 7}, turn) {
				j = h - 1 - j
			}
			to.SetRGBA64(x, y, from.RGBA64At(min.X+i, min.Y+j))
		}
	}
	var b bytes.Buffer
	if jpeg.Encode(&b, to, &jpeg.Options{Quality: 92}) != nil {
		return p
	}
	return pictureOf(b.Bytes())
}

// orientation is how a JPEG's camera was held, as the Exif standard counts: 1 is upright, which is also what a picture that does not say has.
func orientation(data []byte) int {
	if !bytes.HasPrefix(data, []byte("\xff\xd8")) {
		return 1
	}
	for at := 2; at+4 <= len(data) && data[at] == 0xff; {
		kind, size := data[at+1], int(binary.BigEndian.Uint16(data[at+2:]))
		// The picture itself starts at 0xda, and the notes stand before it.
		if kind == 0xda || size < 2 {
			break
		}
		if note, ok := bytes.CutPrefix(data[at+4:min(at+2+size, len(data))], []byte("Exif\x00\x00")); ok && kind == 0xe1 {
			return tiffOrientation(note)
		}
		at += 2 + size
	}
	return 1
}

// tiffOrientation reads the tag from the first directory of an Exif note, which is a TIFF file.
func tiffOrientation(note []byte) int {
	if len(note) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.BigEndian
	if note[0] == 'I' {
		order = binary.LittleEndian
	}
	at := int(order.Uint32(note[4:]))
	if at < 8 || at+2 > len(note) {
		return 1
	}
	const tag, entry = 0x0112, 12
	count := int(order.Uint16(note[at:]))
	for at += 2; count > 0 && at+entry <= len(note); count, at = count-1, at+entry {
		if order.Uint16(note[at:]) == tag {
			if v := int(order.Uint16(note[at+8:])); v >= 1 && v <= 8 {
				return v
			}
			break
		}
	}
	return 1
}
