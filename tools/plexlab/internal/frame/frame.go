// Package frame reads the marks the synthetic library carries (package
// media), so a check can tell what a stream or a screenshot really shows.
package frame

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"math"
	"os/exec"
	"strings"

	"plexlab/internal/media"
)

// FFmpeg is the binary used for decoding.
var FFmpeg = "ffmpeg"

// Second reads the playback second from the bar at the top of a picture that
// shows exactly the video frame.
func Second(img image.Image) (int, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 120 || h < 60 {
		return 0, fmt.Errorf("picture too small (%dx%d)", w, h)
	}
	sec := 0
	for i := 0; i < media.SecondBits; i++ {
		x := b.Min.X + int((float64(i)+0.5)*float64(w)/media.SecondBits)
		lum := luma(img, x, b.Min.Y+h/20, max(1, w/200))
		switch {
		case lum > 180:
			sec |= 1 << (media.SecondBits - 1 - i)
		case lum > 75:
			return 0, fmt.Errorf("cell %d is neither black nor white (%.0f)", i, lum)
		}
	}
	// The frame around the cells is grey (light grey once HDR was turned into
	// SDR); without it this is no lab video.
	if g := luma(img, b.Min.X+w/media.SecondBits, b.Min.Y+h/20, 0); g < 70 || g > 240 {
		return 0, fmt.Errorf("no second bar (edge %.0f)", g)
	}
	return sec, nil
}

// SubtitleBox reports whether the white box of the bitmap subtitle track is
// burned into the picture.
func SubtitleBox(img image.Image) bool {
	b := img.Bounds()
	for _, dx := range []float64{0.36, 0.5, 0.64} {
		if luma(img, b.Min.X+int(dx*float64(b.Dx())), b.Min.Y+int(0.833*float64(b.Dy())), 2) < 200 {
			return false
		}
	}
	return true
}

func luma(img image.Image, x, y, r int) float64 {
	sum, n := 0.0, 0
	for dy := -r; dy <= r; dy++ {
		for dx := -r; dx <= r; dx++ {
			R, G, B, _ := img.At(x+dx, y+dy).RGBA()
			sum += (0.299*float64(R) + 0.587*float64(G) + 0.114*float64(B)) / 257
			n++
		}
	}
	return sum / float64(n)
}

// Decode returns the frame `at` seconds into the data.
func Decode(ctx context.Context, data []byte, at float64) (image.Image, error) {
	out, err := run(ctx, data, "-i", "pipe:0", "-ss", fmt.Sprint(at), "-frames:v", "1", "-map", "0:v:0", "-f", "image2pipe", "-c:v", "png", "pipe:1")
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no video frame at %.1fs", at)
	}
	return png.Decode(bytes.NewReader(out))
}

// AudioTrack returns the number (0-based) of the library's audio track that
// the data plays, told by its sine frequency.
func AudioTrack(ctx context.Context, data []byte) (int, error) {
	const rate = 48000
	out, err := run(ctx, data, "-i", "pipe:0", "-map", "0:a:0", "-t", "1.5", "-ac", "1", "-ar", fmt.Sprint(rate), "-f", "s16le", "pipe:1")
	if err != nil {
		return 0, err
	}
	if len(out) < rate {
		return 0, fmt.Errorf("only %d bytes of audio", len(out))
	}
	samples := make([]float64, len(out)/2)
	for i := range samples {
		samples[i] = float64(int16(binary.LittleEndian.Uint16(out[2*i:])))
	}
	samples = samples[len(samples)/4:] // skip encoder priming
	best, bestPower, total := -1, 0.0, 0.0
	for t := 0; t < 4; t++ {
		p := goertzel(samples, float64(media.AudioHz(t)), rate)
		total += p
		if p > bestPower {
			best, bestPower = t, p
		}
	}
	if bestPower < 1e3 || bestPower < 0.8*total {
		return 0, fmt.Errorf("no clear tone (strongest track %d)", best)
	}
	return best, nil
}

func goertzel(s []float64, f, rate float64) float64 {
	k := 2 * math.Cos(2*math.Pi*f/rate)
	var a, b float64
	for _, x := range s {
		a, b = x+k*a-b, a
	}
	return (a*a + b*b - k*a*b) / float64(len(s))
}

func run(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, FFmpeg, append([]string{"-hide_banner", "-loglevel", "error"}, args...)...)
	cmd.Stdin = bytes.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	// ffmpeg may stop reading before the input ends; only its result counts.
	if err := cmd.Run(); err != nil && out.Len() == 0 {
		return nil, fmt.Errorf("ffmpeg: %w: %.300s", err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}

// Find reads the second from a screenshot in which the video is somewhere
// below other things, at the full width or centred with bars at its sides.
func Find(img image.Image) (int, error) {
	b := img.Bounds()
	widths := []int{b.Dx()}
	if w := b.Dy() * 16 / 9; w < b.Dx() {
		widths = append(widths, w)
	}
	for _, w := range widths {
		x0 := b.Min.X + (b.Dx()-w)/2
		for y := b.Min.Y + 2; y < b.Max.Y-2; y += 3 {
			if sec, ok := bar(img, x0, y, w); ok {
				// A second row rules out a chance hit.
				if again, ok := bar(img, x0, y+3, w); ok && again == sec {
					return sec, nil
				}
			}
		}
	}
	return 0, fmt.Errorf("no second bar on the screen")
}

// bar reads the cells on one row; every cell has to be black or white and
// every edge between two cells grey.
func bar(img image.Image, x0, y, w int) (int, bool) {
	sec := 0
	for i := 0; i < media.SecondBits; i++ {
		if i > 0 {
			if g := luma(img, x0+i*w/media.SecondBits, y, 0); g < 90 || g > 180 {
				return 0, false
			}
		}
		l := luma(img, x0+(2*i+1)*w/(2*media.SecondBits), y, 1)
		if l > 200 {
			sec |= 1 << (media.SecondBits - 1 - i)
		} else if l > 50 {
			return 0, false
		}
	}
	return sec, true
}
