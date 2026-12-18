// Package media generates the lab's synthetic library: small files that cover
// the container, codec, audio and subtitle combinations Plex clients treat
// differently. The content identifies itself, so a test can tell from a
// screenshot or a decoded segment what is really playing:
//
//   - a bar of 12 cells at the top shows the playback second in binary
//     (leftmost cell = 2048, rightmost = 1; white = 1), see SecondBits;
//   - every audio track is a sine of its own frequency (AudioHz);
//   - every subtitle cue names its track and second ("SUB eng 83").
//
// Titles are real ones, so that PMS and mediastorm match the same metadata.
package media

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// SecondBits is the number of cells in the binary second bar.
const SecondBits = 12

// AudioHz is the sine frequency of the n-th audio track of a file (0-based).
func AudioHz(n int) int { return 440 * (n + 1) }

// Audio is one audio track.
type Audio struct {
	Codec, Lang, Title string
	Channels           int
}

// Sub is one subtitle track. Codec "srt-ext" writes an external .srt file.
type Sub struct {
	Codec, Lang, Title string
	Forced, Default    bool
}

// Spec is one file of the library.
type Spec struct {
	Path     string // below the library root, "/" separated
	Seconds  int
	Size     string // WxH
	Video    []string
	Audio    []Audio
	Subs     []Sub
	Chapters int
	Why      string // what the file is for
}

func h264(extra ...string) []string {
	return append([]string{"-c:v", "libx264", "-preset", "veryfast", "-crf", "30", "-pix_fmt", "yuv420p", "-g", "48"}, extra...)
}

func hevc10(x265 string) []string {
	return []string{"-c:v", "libx265", "-preset", "ultrafast", "-crf", "34", "-pix_fmt", "yuv420p10le", "-g", "48", "-tag:v", "hvc1",
		"-x265-params", "log-level=error:keyint=48" + x265}
}

const hdr10 = ":hdr10=1:repeat-headers=1:colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc" +
	":master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,1):max-cll=1000,400"

func aac(lang string) Audio { return Audio{Codec: "aac", Lang: lang, Channels: 2} }

// Library is the full set of files.
func Library() []Spec {
	lib := []Spec{
		{Path: "movies/Big Buck Bunny (2008) {tmdb-10378}/Big Buck Bunny (2008) {tmdb-10378}.mp4", Seconds: 600, Size: "1280x720",
			Video: h264("-profile:v", "high", "-level", "4.0"), Audio: []Audio{aac("eng")}, Chapters: 5,
			Why: "direct play everywhere: MP4, H.264 high, AAC stereo, chapters"},
		{Path: "movies/Sintel (2010) {tmdb-45745}/Sintel (2010) {tmdb-45745} - 1080p.mkv", Seconds: 600, Size: "1920x1080",
			Video: h264("-profile:v", "high", "-level", "4.1"),
			Audio: []Audio{{Codec: "ac3", Lang: "deu", Title: "Deutsch 5.1", Channels: 6}, {Codec: "aac", Lang: "eng", Title: "English", Channels: 2}, {Codec: "aac", Lang: "eng", Title: "Commentary", Channels: 2}},
			Subs:  []Sub{{Codec: "srt", Lang: "deu", Title: "Forced", Forced: true, Default: true}, {Codec: "srt", Lang: "deu"}, {Codec: "srt", Lang: "eng"}, {Codec: "ass", Lang: "eng", Title: "Styled"}}, Chapters: 8,
			Why: "MKV remux, several audio tracks and text subtitles, forced + default flags; first version of two"},
		{Path: "movies/Sintel (2010) {tmdb-45745}/Sintel (2010) {tmdb-45745} - 2160p HDR.mkv", Seconds: 120, Size: "3840x2160",
			Video: hevc10(hdr10), Audio: []Audio{{Codec: "eac3", Lang: "deu", Title: "Deutsch DD+ 5.1", Channels: 6}, {Codec: "aac", Lang: "eng", Channels: 2}},
			Subs: []Sub{{Codec: "srt", Lang: "eng"}},
			Why:  "second version of the same movie: 4K HEVC 10 bit HDR10, E-AC-3"},
		{Path: "movies/Tears of Steel (2012) {tmdb-133701}/Tears of Steel (2012) {tmdb-133701}.mkv", Seconds: 300, Size: "1920x1080",
			Video: hevc10(""), Audio: []Audio{{Codec: "dts", Lang: "eng", Title: "DTS 5.1", Channels: 6}, {Codec: "truehd", Lang: "eng", Title: "TrueHD 5.1", Channels: 6}},
			Subs: []Sub{{Codec: "pgs", Lang: "eng", Title: "Bitmap"}, {Codec: "srt-ext", Lang: "deu"}},
			Why:  "audio most clients cannot decode (DTS, TrueHD), bitmap subtitle (burn-in), external SRT"},
		{Path: "movies/Night of the Living Dead (1968) {tmdb-10331}/Night of the Living Dead (1968) {tmdb-10331}.mp4", Seconds: 180, Size: "1280x720",
			Video: []string{"-c:v", "libsvtav1", "-preset", "10", "-crf", "45", "-g", "48", "-pix_fmt", "yuv420p10le"}, Audio: []Audio{{Codec: "aac", Lang: "eng", Channels: 6}},
			Subs: []Sub{{Codec: "mov_text", Lang: "eng"}},
			Why:  "AV1 10 bit, AAC 5.1, mov_text"},
		{Path: "movies/Nosferatu (1922) {tmdb-653}/Nosferatu (1922) {tmdb-653}.ts", Seconds: 180, Size: "720x576",
			Video: []string{"-c:v", "mpeg2video", "-q:v", "6", "-g", "25", "-r", "25"}, Audio: []Audio{{Codec: "mp2", Lang: "deu", Channels: 2}},
			Why: "a recording: MPEG-TS, MPEG-2 video, MP2 audio"},
	}
	// A show with specials, two seasons and one double episode.
	ep := func(season, number, seconds int, name string) Spec {
		dir := fmt.Sprintf("Season %02d", season)
		if season == 0 {
			dir = "Specials"
		}
		return Spec{Path: fmt.Sprintf("shows/Pioneer One (2010)/%s/Pioneer One (2010) - %s.mkv", dir, name), Seconds: seconds, Size: "1280x720",
			Video: h264("-profile:v", "high"), Audio: []Audio{aac("deu"), aac("eng")}, Subs: []Sub{{Codec: "srt", Lang: "deu"}, {Codec: "srt", Lang: "eng"}}, Chapters: 3,
			Why: fmt.Sprintf("season %d episode %d: next episode, watched state, season lists", season, number)}
	}
	lib = append(lib, ep(0, 1, 60, "s00e01"))
	for e := 1; e <= 4; e++ {
		lib = append(lib, ep(1, e, 180, fmt.Sprintf("s01e%02d", e)))
	}
	lib = append(lib, ep(1, 5, 240, "s01e05-e06"), ep(2, 1, 180, "s02e01"), ep(2, 2, 180, "s02e02"))
	return lib
}

// secondBar draws the playback second as SecondBits black/white cells. The
// bar is a tenth of the picture's height, with a grey frame around each cell.
func secondBar(offset int) string {
	parts := []string{"drawbox=x=0:y=0:w=iw:h=ih/10:color=gray:t=fill"}
	for i := 0; i < SecondBits; i++ {
		x := fmt.Sprintf("iw*%d/%d+iw/200", i, SecondBits)
		geo := fmt.Sprintf("x=%s:y=ih/100:w=iw/%d-iw/100:h=ih/10-ih/50", x, SecondBits)
		parts = append(parts, "drawbox="+geo+":color=black:t=fill",
			fmt.Sprintf("drawbox=%s:color=white:t=fill:enable='mod(floor((t+%d)/%d),2)'", geo, offset, 1<<(SecondBits-1-i)))
	}
	return strings.Join(parts, ",")
}

func srt(track string, seconds int) string {
	var b strings.Builder
	ts := func(s int, ms int) string {
		return fmt.Sprintf("%02d:%02d:%02d,%03d", s/3600, s/60%60, s%60, ms)
	}
	for s, n := 0, 1; s < seconds; s, n = s+2, n+1 {
		fmt.Fprintf(&b, "%d\n%s --> %s\nSUB %s %d\n\n", n, ts(s, 0), ts(s+1, 900), track, s)
	}
	return b.String()
}

func chapters(n, seconds int) string {
	var b strings.Builder
	b.WriteString(";FFMETADATA1\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "[CHAPTER]\nTIMEBASE=1/1\nSTART=%d\nEND=%d\ntitle=Chapter %d\n", seconds*i/n, seconds*(i+1)/n, i+1)
	}
	return b.String()
}

// Generate writes every missing file of specs below root. A file is written
// under a temporary name first, so an interrupted run leaves no broken one.
func Generate(ctx context.Context, ffmpeg, root string, specs []Spec, logf func(string, ...any)) error {
	for _, s := range specs {
		dst := filepath.Join(root, filepath.FromSlash(s.Path))
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		logf("generating %s", s.Path)
		if err := generate(ctx, ffmpeg, dst, s); err != nil {
			return fmt.Errorf("%s: %w", s.Path, err)
		}
	}
	return nil
}

func generate(ctx context.Context, ffmpeg, dst string, s Spec) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "plexlab-media-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	ext := filepath.Ext(dst)
	base := strings.TrimSuffix(dst, ext)
	args := []string{"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=%s:rate=24:duration=%d", s.Size, s.Seconds)}
	in := 1
	for i := range s.Audio {
		args = append(args, "-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=%d:sample_rate=48000:duration=%d", AudioHz(i), s.Seconds))
		in++
	}
	var embedded []Sub
	for i, sub := range s.Subs {
		track := sub.Lang
		if sub.Forced {
			track += " forced"
		}
		text := srt(track, s.Seconds)
		if sub.Codec == "srt-ext" {
			if err := os.WriteFile(base+"."+sub.Lang[:2]+".srt", []byte(text), 0o644); err != nil {
				return err
			}
			continue
		}
		f := filepath.Join(work, fmt.Sprintf("sub%d.srt", i))
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			return err
		}
		if sub.Codec == "pgs" { // a bitmap track, written by hand
			f = filepath.Join(work, "bitmap.sup")
			if err := os.WriteFile(f, pgs(s.Seconds), 0o644); err != nil {
				return err
			}
		}
		args = append(args, "-i", f)
		embedded = append(embedded, sub)
		in++
	}
	if s.Chapters > 0 {
		f := filepath.Join(work, "chapters.txt")
		if err := os.WriteFile(f, []byte(chapters(s.Chapters, s.Seconds)), 0o644); err != nil {
			return err
		}
		args = append(args, "-f", "ffmetadata", "-i", f, "-map_chapters", fmt.Sprint(in))
	}

	args = append(args, "-map", "0:v", "-vf", secondBar(0))
	args = append(args, s.Video...)
	for i, a := range s.Audio {
		codec := a.Codec
		if codec == "dts" {
			codec = "dca"
		}
		args = append(args, "-map", fmt.Sprintf("%d:a", i+1), fmt.Sprintf("-c:a:%d", i), codec, fmt.Sprintf("-ac:a:%d", i), fmt.Sprint(a.Channels),
			fmt.Sprintf("-metadata:s:a:%d", i), "language="+a.Lang)
		if a.Title != "" {
			args = append(args, fmt.Sprintf("-metadata:s:a:%d", i), "title="+a.Title)
		}
		args = append(args, fmt.Sprintf("-disposition:a:%d", i), map[bool]string{true: "default", false: "0"}[i == 0])
	}
	for i, sub := range embedded {
		codec := sub.Codec
		if codec == "pgs" {
			codec = "copy"
		}
		var disp []string
		if sub.Default {
			disp = append(disp, "default")
		}
		if sub.Forced {
			disp = append(disp, "forced")
		}
		if len(disp) == 0 {
			disp = []string{"0"}
		}
		args = append(args, "-map", fmt.Sprintf("%d:s", 1+len(s.Audio)+i), fmt.Sprintf("-c:s:%d", i), codec,
			fmt.Sprintf("-metadata:s:s:%d", i), "language="+sub.Lang, fmt.Sprintf("-disposition:s:%d", i), strings.Join(disp, "+"))
		if sub.Title != "" {
			args = append(args, fmt.Sprintf("-metadata:s:s:%d", i), "title="+sub.Title)
		}
	}
	args = append(args, "-strict", "-2", "-shortest")
	if ext == ".mp4" {
		args = append(args, "-movflags", "+faststart")
	}
	tmp := base + ".tmp" + ext
	args = append(args, tmp)
	if out, err := exec.CommandContext(ctx, ffmpeg, args...).CombinedOutput(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return os.Rename(tmp, dst)
}

// LiveInput is the endless input of a live channel: the test picture, its
// second bar starting at the given second, and the tone of audio track 0.
func LiveInput(second int) []string {
	return []string{"-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=25,format=yuv420p," + secondBar(second), "-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=%d:sample_rate=48000", AudioHz(0))}
}
