package workersai

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

// corners is a JPEG of 64 by 32 whose top left quarter alone is light, with an Exif note of how the camera was held.
func corners(t *testing.T, order binary.ByteOrder, held int) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 64, 32))
	for y := range 16 {
		for x := range 32 {
			img.SetGray(x, y, color.Gray{Y: 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	note := []byte("Exif\x00\x00II*\x00")
	if order == binary.BigEndian {
		note = []byte("Exif\x00\x00MM\x00*")
	}
	add16 := func(v uint16) { note = append(note, 0, 0); order.PutUint16(note[len(note)-2:], v) }
	add32 := func(v uint32) { note = append(note, 0, 0, 0, 0); order.PutUint32(note[len(note)-4:], v) }
	add32(8)
	add16(2)
	// The width, and the way the camera was held.
	for _, tag := range [][2]uint16{{0x0100, 64}, {0x0112, uint16(held)}} {
		add16(tag[0])
		add16(3)
		add32(1)
		add16(tag[1])
		add16(0)
	}
	add32(0)
	out := append([]byte{0xff, 0xd8, 0xff, 0xe1}, binary.BigEndian.AppendUint16(nil, uint16(len(note)+2))...)
	return append(append(out, note...), b.Bytes()[2:]...)
}

func TestUpright(t *testing.T) {
	// Where the light quarter belongs: whether to the right, and whether at the bottom.
	for held, want := range map[int][2]bool{1: {}, 2: {true, false}, 3: {true, true}, 4: {false, true}, 5: {}, 6: {true, false}, 7: {true, true}, 8: {false, true}} {
		for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
			p := upright(pictureOf(corners(t, order, held)))
			if wide := held < 5; wide != (p.Width == 64) || wide != (p.Height == 32) {
				t.Errorf("held %d: %d by %d", held, p.Width, p.Height)
				continue
			}
			img, _, err := image.Decode(bytes.NewReader(p.Data))
			if err != nil {
				t.Fatal(err)
			}
			for _, corner := range [][2]bool{{false, false}, {true, false}, {false, true}, {true, true}} {
				x, y := p.Width/4, p.Height/4
				if corner[0] {
					x = p.Width - x
				}
				if corner[1] {
					y = p.Height - y
				}
				r, _, _, _ := img.At(x, y).RGBA()
				if light := r > 0x8000; light != (corner == want) {
					t.Errorf("held %d: the corner %v is light: %v", held, corner, light)
				}
			}
			if held > 1 && orientation(p.Data) != 1 {
				t.Errorf("held %d: the turned picture asks to be turned again", held)
			}
		}
	}
}

// TestOrientationCutOff reads what is there of a note that ends early.
func TestOrientationCutOff(t *testing.T) {
	whole := corners(t, binary.LittleEndian, 6)
	for n := range 80 {
		if got := orientation(whole[:n]); got != 1 && got != 6 {
			t.Fatalf("%d bytes: %d", n, got)
		}
	}
	if orientation(whole) != 6 {
		t.Fatal("the note is not read")
	}
}
