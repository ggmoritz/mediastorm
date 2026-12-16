package jellyfinbridge

import (
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"

	"novastream/internal/jellyfinbridge/dto"
	"novastream/services/localmedia"
)

// Subtitle files next to a local video are streams of it, as on the server:
// external ones, with the indexes after the file's own.

// maxSubtitleFile bounds a subtitle file read into memory.
const maxSubtitleFile = 20 << 20

func (s *Server) addSubtitleFiles(r *http.Request, p *principal, sess *playSession, streamPath string, source *dto.MediaSourceInfo) {
	if s.deps.SubtitleFiles == nil {
		return
	}
	files := s.deps.SubtitleFiles(r.Context(), streamPath)
	if len(files) == 0 || len(source.MediaStreams) == 0 {
		return
	}
	next := 0
	for _, st := range source.MediaStreams {
		next = max(next, st.Index+1)
	}
	byIndex := map[int]localmedia.SubtitleFile{}
	q := url.Values{"ApiKey": {p.Session.Token}, "PlaySessionId": {sess.ID}}
	for i, f := range files {
		index := next + i
		byIndex[index] = f
		attrs := []string{languageName(f.Language)}
		if f.SDH {
			attrs = append(attrs, "Hearing Impaired")
		}
		if f.Forced {
			attrs = append(attrs, "Forced")
		}
		ext := map[string]string{"ass": "ass", "ssa": "ssa"}[f.Codec]
		if ext == "" {
			ext = "vtt"
		}
		source.MediaStreams = append(source.MediaStreams, dto.MediaStream{
			Type: "Subtitle", Index: index, Codec: f.Codec, Language: f.Language, Title: f.Title,
			DisplayTitle: streamTitle(f.Title, append(attrs, subtitleFormatName(f.Codec), "External")),
			IsForced:     f.Forced, IsHearingImpaired: f.SDH, IsExternal: true, IsTextSubtitleStream: true, SupportsExternalStream: true,
			DeliveryMethod: "External", Path: f.Name,
			IsDefault:   source.DefaultSubtitleStreamIndex != nil && *source.DefaultSubtitleStreamIndex == index,
			DeliveryURL: fmt.Sprintf("/Videos/%s/%s/Subtitles/%d/0/Stream.%s?%s", sess.ItemID, sess.MediaSourceID, index, ext, q.Encode()),
		})
	}
	sess.mu.Lock()
	sess.subtitleFiles = byIndex
	sess.mu.Unlock()
}

// serveSubtitleFile answers a subtitle request for one of these files.
func serveSubtitleFile(w http.ResponseWriter, f localmedia.SubtitleFile, want string) {
	info, err := os.Stat(f.Path)
	if err != nil || info.Size() > maxSubtitleFile {
		writeError(w, http.StatusNotFound, "Subtitles not available")
		return
	}
	raw, err := os.ReadFile(f.Path)
	if err != nil {
		writeError(w, http.StatusNotFound, "Subtitles not available")
		return
	}
	body, ok := convertSubtitle(subtitleText(raw), f.Codec, want)
	if !ok {
		writeError(w, http.StatusNotFound, "Subtitle stream not available in this format")
		return
	}
	newSubtitleTrickle(w, want).finish(body)
}

// subtitleText decodes a file: UTF-8, UTF-16 with its mark, else the Windows
// code page of Western Europe, which old files use.
func subtitleText(raw []byte) string {
	switch {
	case bytes.HasPrefix(raw, []byte{0xFF, 0xFE}), bytes.HasPrefix(raw, []byte{0xFE, 0xFF}):
		if out, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder().Bytes(raw); err == nil {
			raw = out
		}
	case !utf8.Valid(raw):
		if out, err := charmap.Windows1252.NewDecoder().Bytes(raw); err == nil {
			raw = out
		}
	}
	text := strings.TrimPrefix(string(raw), "\xef\xbb\xbf")
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

var (
	srtTimes = regexp.MustCompile(`(?m)^\s*(\d{1,2}:\d{2}:\d{2})[,.](\d{3})\s*-->\s*(\d{1,2}:\d{2}:\d{2})[,.](\d{3}).*$`)
	assTags  = regexp.MustCompile(`\{[^}]*\}`)
)

func convertSubtitle(text, codec, want string) ([]byte, bool) {
	styled := codec == "ass" || codec == "ssa"
	if want == "ass" || want == "ssa" {
		return []byte(text), styled
	}
	vtt := text
	switch {
	case styled:
		vtt = assToVTT(text)
	case codec == "subrip":
		vtt = "WEBVTT\n\n" + srtTimes.ReplaceAllString(text, "$1.$2 --> $3.$4")
	}
	switch want {
	case "vtt":
		return []byte(vtt), true
	case "srt":
		if codec == "subrip" {
			return []byte(text), true
		}
		return []byte(vttToSRT(vtt)), true
	case "js":
		return subtitleJSON(vtt), true
	}
	return nil, false
}

// assToVTT keeps the text and times of an ASS file.
func assToVTT(text string) string {
	var b strings.Builder
	b.WriteString("WEBVTT\n\n")
	start, end, line, fields := 1, 2, 9, 10
	stamp := func(v string) string { // 0:01:02.34
		v = strings.TrimSpace(v)
		if len(v) > 1 && v[1] == ':' {
			v = "0" + v
		}
		return v + "0"
	}
	events := false
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			events = strings.EqualFold(l, "[Events]")
			continue
		}
		if !events {
			continue
		}
		if names, ok := strings.CutPrefix(l, "Format:"); ok {
			list := strings.Split(names, ",")
			fields = len(list)
			for i, name := range list {
				switch strings.ToLower(strings.TrimSpace(name)) {
				case "start":
					start = i
				case "end":
					end = i
				case "text":
					line = i
				}
			}
			continue
		}
		event, ok := strings.CutPrefix(l, "Dialogue:")
		if !ok {
			continue
		}
		parts := strings.SplitN(event, ",", fields)
		if len(parts) <= max(start, end, line) {
			continue
		}
		words := assTags.ReplaceAllString(parts[line], "")
		words = strings.NewReplacer(`\N`, "\n", `\n`, "\n", `\h`, " ").Replace(words)
		if strings.TrimSpace(words) != "" {
			fmt.Fprintf(&b, "%s --> %s\n%s\n\n", stamp(parts[start]), stamp(parts[end]), words)
		}
	}
	return b.String()
}
