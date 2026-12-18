package frame

import (
	"image"
	"image/color"
	"image/draw"
	"testing"

	"plexlab/internal/media"
)

func fill(img draw.Image, r image.Rectangle, v uint8) {
	draw.Draw(img, r, image.NewUniform(color.Gray{Y: v}), image.Point{}, draw.Src)
}

// paint draws the lab's second bar as a player at (x, y) would show it.
func paint(img draw.Image, x, y, w, sec int) {
	h := w * 9 / 16
	fill(img, image.Rect(x, y, x+w, y+h), 60)
	fill(img, image.Rect(x, y, x+w, y+h/10), 128)
	for i := 0; i < media.SecondBits; i++ {
		v := uint8(0)
		if sec&(1<<(media.SecondBits-1-i)) != 0 {
			v = 255
		}
		fill(img, image.Rect(x+i*w/media.SecondBits+4, y+5, x+(i+1)*w/media.SecondBits-4, y+h/10-5), v)
	}
}

func TestFind(t *testing.T) {
	for _, c := range []struct{ sw, sh, x, y, w, sec int }{{1080, 2400, 0, 1003, 1080, 54}, {1080, 2400, 0, 0, 1080, 0}, {1920, 1080, 0, 0, 1920, 4095}, {2400, 1080, 240, 0, 1920, 300}} {
		img := image.NewRGBA(image.Rect(0, 0, c.sw, c.sh))
		if _, err := Find(img); err == nil {
			t.Error("found a second on an empty screen")
		}
		paint(img, c.x, c.y, c.w, c.sec)
		if got, err := Find(img); err != nil || got != c.sec {
			t.Errorf("%+v: got %d, %v", c, got, err)
		}
	}
}
