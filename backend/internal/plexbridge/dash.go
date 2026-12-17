package plexbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DASH for Plex in the browser. The core makes HLS with picture and sound in
// one segment; DASH players want them apart. The manifest is made from the
// HLS playlist, and every segment is split on request: ffmpeg repacks one
// track of it, which takes no decoding.

type dashStream struct {
	names  []string  // HLS segment files
	starts []float64 // seconds
	total  float64
	header string // name of the HLS init segment, if any

	mu     sync.Mutex
	inits  [2][]byte
	prefix []byte // the HLS init segment
}

// parseSegments reads an HLS media playlist.
func parseSegments(body []byte) *dashStream {
	d := &dashStream{}
	length := 0.0
	for _, line := range strings.Split(string(relink(body, "")), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			if m := uriAttr.FindStringSubmatch(line); m != nil {
				d.header = m[1]
			}
		case strings.HasPrefix(line, "#EXTINF:"):
			v, _, _ := strings.Cut(strings.TrimPrefix(line, "#EXTINF:"), ",")
			length, _ = strconv.ParseFloat(v, 64)
		case line != "" && !strings.HasPrefix(line, "#"):
			d.names, d.starts = append(d.names, line), append(d.starts, d.total)
			d.total += length
		}
	}
	return d
}

func (s *Server) dashOf(r *http.Request, p *play) (*dashStream, error) {
	p.mu.Lock()
	d, file := p.dash, p.file
	p.mu.Unlock()
	if d != nil {
		return d, nil
	}
	body, code := s.fetch(r, p, file)
	if code == http.StatusOK && bytes.Contains(body, []byte("#EXT-X-STREAM-INF")) {
		for _, line := range strings.Split(string(relink(body, "")), "\n") {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
				body, code = s.fetch(r, p, line)
				break
			}
		}
	}
	if code != http.StatusOK {
		return nil, coreError(max(code, 500))
	}
	if d = parseSegments(body); len(d.names) == 0 {
		return nil, fmt.Errorf("the stream has no segments")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dash == nil {
		p.dash = d
	}
	return p.dash, nil
}

func (s *Server) sendManifest(w http.ResponseWriter, r *http.Request, p *play) {
	d, err := s.dashOf(r, p)
	if err != nil {
		s.refuse(w, err)
		return
	}
	// The codec names come from a real segment: the one the player will ask
	// for first, so that no encoder starts at a place nobody watches.
	first := 0
	for first < len(d.starts)-1 && d.starts[first+1] <= p.wish.offset {
		first++
	}
	var codecs [2]string
	for i := range codecs {
		init, _, err := s.track(r, p, d, first, i)
		if err != nil {
			s.refuse(w, err)
			return
		}
		codecs[i] = codecString(init)
	}
	length := fmt.Sprintf("PT%.3fS", d.total)
	var b bytes.Buffer
	fmt.Fprintf(&b, `<?xml version="1.0" encoding="utf-8"?>
<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" profiles="urn:mpeg:dash:profile:isoff-live:2011" type="static" mediaPresentationDuration="%s" minBufferTime="PT10S">
	<Period start="PT0S" id="0" duration="%s">
`, length, length)
	base := "session/" + url.PathEscape(p.session) + "/" + p.secret
	for i, kind := range []string{"video", "audio"} {
		fmt.Fprintf(&b, "\t\t<AdaptationSet segmentAlignment=\"true\" contentType=\"%s\">\n\t\t\t<SegmentTemplate timescale=\"1000\" initialization=\"%s/$RepresentationID$/header\" media=\"%s/$RepresentationID$/$Number$.m4s\" startNumber=\"0\">\n\t\t\t\t<SegmentTimeline>\n", kind, base, base)
		for n, start := range d.starts {
			end := d.total
			if n+1 < len(d.starts) {
				end = d.starts[n+1]
			}
			from, to := int64(start*1000+0.5), int64(end*1000+0.5)
			fmt.Fprintf(&b, "\t\t\t\t\t<S t=\"%d\" d=\"%d\"/>\n", from, to-from)
		}
		b.WriteString("\t\t\t\t</SegmentTimeline>\n\t\t\t</SegmentTemplate>\n")
		fmt.Fprintf(&b, "\t\t\t<Representation id=\"%d\" mimeType=\"%s/mp4\" codecs=\"%s\"", i, kind, codecs[i])
		if kind == "video" {
			fmt.Fprintf(&b, " bandwidth=\"%d\"", p.bandwidth())
			if p.verdict.width > 0 && p.verdict.height > 0 {
				fmt.Fprintf(&b, " width=\"%d\" height=\"%d\"", p.verdict.width, p.verdict.height)
			}
			b.WriteString("/>\n")
		} else {
			b.WriteString(" bandwidth=\"192000\" audioSamplingRate=\"48000\">\n\t\t\t\t<AudioChannelConfiguration schemeIdUri=\"urn:mpeg:dash:23003:3:audio_channel_configuration:2011\" value=\"2\"/>\n\t\t\t</Representation>\n")
		}
		b.WriteString("\t\t</AdaptationSet>\n")
	}
	b.WriteString("\t</Period>\n</MPD>\n")
	send(w, r, "application/dash+xml", b.Bytes())
}

// handleDash serves a track's init segment ("header") or one of its segments.
func (s *Server) handleDash(w http.ResponseWriter, r *http.Request) {
	p, _ := s.streaming(w, r)
	if p == nil {
		return
	}
	track := 0
	if pathVar(r, "track") == "1" {
		track = 1
	}
	if p.live != nil {
		s.sendLiveSegment(w, p.as(r), p, track, pathVar(r, "file"))
		return
	}
	d, err := s.dashOf(r, p)
	if err != nil {
		failWith(w, err)
		return
	}
	var body []byte
	if file := pathVar(r, "file"); file == "header" {
		d.mu.Lock()
		body = d.inits[track]
		d.mu.Unlock()
		if body == nil {
			body, _, err = s.track(r, p, d, 0, track)
		}
	} else {
		n, perr := strconv.Atoi(strings.TrimSuffix(file, ".m4s"))
		if perr != nil || n < 0 || n >= len(d.names) {
			fail(w, http.StatusNotFound)
			return
		}
		_, body, err = s.track(r, p, d, n, track)
	}
	if err != nil {
		if r.Context().Err() == nil {
			log.Printf("[plex-bridge] dash %s: %v", r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:], err)
		}
		failWith(w, err)
		return
	}
	send(w, r, []string{"video/mp4", "audio/mp4"}[track], body)
}

// track repacks one track of an HLS segment as fragmented MP4 and returns its
// init part and its fragments.
func (s *Server) track(r *http.Request, p *play, d *dashStream, n, track int) (init, media []byte, err error) {
	data, code := s.fetch(r, p, d.names[n])
	if code != http.StatusOK {
		return nil, nil, coreError(max(code, 500))
	}
	if d.header != "" {
		d.mu.Lock()
		prefix := d.prefix
		d.mu.Unlock()
		if prefix == nil {
			if prefix, code = s.fetch(r, p, d.header); code != http.StatusOK {
				return nil, nil, coreError(max(code, 500))
			}
			d.mu.Lock()
			d.prefix = prefix
			d.mu.Unlock()
		}
		data = append(append(make([]byte, 0, len(prefix)+len(data)), prefix...), data...)
	}
	init, media, err = s.repack(r, p, data, track, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("repack segment %d: %w", n, err)
	}
	d.mu.Lock()
	if d.inits[track] == nil {
		d.inits[track] = init
	}
	d.mu.Unlock()
	return init, media, nil
}

// repack makes one track of a segment fragmented MP4, its times moved by
// shift seconds.
func (s *Server) repack(r *http.Request, p *play, data []byte, track int, shift float64) (init, media []byte, err error) {
	args := []string{"-v", "error", "-nostdin", "-copyts", "-i", "pipe:0", "-map", []string{"0:v:0", "0:a:0"}[track], "-c", "copy",
		"-avoid_negative_ts", "disabled", "-muxdelay", "0", "-muxpreload", "0",
		"-f", "mp4", "-movflags", "+frag_keyframe+empty_moov+default_base_moof+delay_moov+frag_discont", "-use_editlist", "0", "-bitexact"}
	if shift != 0 {
		args = append(args, "-output_ts_offset", strconv.FormatFloat(shift, 'f', 6, 64))
	}
	if track == 1 && p.verdict.audioCodec == "aac" {
		args = append(args, "-bsf:a", "aac_adtstoasc") // sound from MPEG-TS
	}
	if track == 0 {
		args = append(args, "-video_track_timescale", "90000")
		if p.verdict.videoCodec == "hevc" {
			args = append(args, "-tag:v", "hvc1")
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.ffmpeg(), append(args, "pipe:1")...)
	var out, problem bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(data), &out, &problem
	err = cmd.Run()
	if init, media = splitInit(out.Bytes()); err != nil && len(media) == 0 {
		return nil, nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(problem.String()))
	}
	if len(init) == 0 {
		return nil, nil, fmt.Errorf("no track")
	}
	return init, media, nil
}

func (s *Server) ffmpeg() string {
	if s.deps.FFmpeg != nil {
		if path := strings.TrimSpace(s.deps.FFmpeg()); path != "" {
			return path
		}
	}
	return "ffmpeg"
}

// splitInit divides a fragmented MP4 after its moov box and drops the random
// access index at its end.
func splitInit(b []byte) (init, media []byte) {
	from := 0
	for off := 0; off+8 <= len(b); {
		size := int(binary.BigEndian.Uint32(b[off:]))
		if size < 8 || off+size > len(b) {
			return nil, nil
		}
		switch string(b[off+4 : off+8]) {
		case "moov":
			from = off + size
		case "mfra":
			b = b[:off]
			continue
		}
		off += size
	}
	return b[:from], b[from:]
}

// codecString reads the RFC 6381 name of an init segment's codec.
func codecString(init []byte) string {
	at := func(box string, need int) []byte {
		if i := bytes.Index(init, []byte(box)); i >= 0 && i+4+need <= len(init) {
			return init[i+4:]
		}
		return nil
	}
	if c := at("avcC", 4); c != nil {
		return fmt.Sprintf("avc1.%02X%02X%02X", c[1], c[2], c[3])
	}
	if c := at("hvcC", 13); c != nil {
		space := []string{"", "A", "B", "C"}[c[1]>>6]
		tier := "L"
		if c[1]&0x20 != 0 {
			tier = "H"
		}
		compat, flags := binary.BigEndian.Uint32(c[2:6]), uint32(0)
		for i := 0; i < 32; i++ { // written with its bits reversed
			flags |= (compat >> i & 1) << (31 - i)
		}
		out := fmt.Sprintf("hvc1.%s%d.%X.%s%d", space, c[1]&0x1f, flags, tier, c[12])
		constraints := bytes.TrimRight(c[6:12], "\x00")
		for _, x := range constraints {
			out += fmt.Sprintf(".%X", x)
		}
		return out
	}
	if c := at("av1C", 4); c != nil {
		tier, depth := "M", 8
		if c[2]&0x80 != 0 {
			tier = "H"
		}
		if c[2]&0x40 != 0 {
			depth = 10
		}
		return fmt.Sprintf("av01.%d.%02d%s.%02d", c[1]>>5, c[1]&0x1f, tier, depth)
	}
	if at("dec3", 0) != nil {
		return "ec-3"
	}
	if at("dac3", 0) != nil {
		return "ac-3"
	}
	return "mp4a.40.2"
}
