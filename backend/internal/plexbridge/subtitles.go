package plexbridge

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"novastream/internal/jellyfinbridge/dto"
)

// Next to a conversion, Plex sends every text subtitle as ASS, whatever it
// was, and apps parse it as that. Styled tracks are passed on; the others come
// from the core as SubRip.

const (
	assBegin = "[Script Info]\n"
	assHead  = `ScriptType: v4.00+
PlayResX: 384
PlayResY: 288
ScaledBorderAndShadow: yes

[V4+ Styles]
Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding
Style: Default,Arial,16,&H00FFFFFF,&H00FFFFFF,&H00000000,&H00000000,0,0,0,0,100,100,0,0,1,1,0,2,10,10,10,1

[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text
`
)

func (s *Server) subtitleRequest(r *http.Request, p *play, index int, format string) *http.Request {
	p.mu.Lock()
	guid, core, source := p.item.ID, p.coreID, p.source.ID
	p.mu.Unlock()
	if source == "" {
		source = guid
	}
	path := fmt.Sprintf("/videos/%s/%s/subtitles/%d/stream.%s", guid, source, index, format)
	return s.coreRequest(r, http.MethodGet, path, url.Values{"PlaySessionId": {core}}, nil)
}

func (s *Server) sendSubtitle(w http.ResponseWriter, r *http.Request, p *play, index int, format string) {
	rec := httptest.NewRecorder()
	s.deps.Core.ServeAs(rec, s.subtitleRequest(r, p, index, format), p.caller)
	if rec.Code != http.StatusOK {
		log.Printf("[plex-bridge] subtitle %d: core answered %d", index, rec.Code)
		fail(w, http.StatusNotFound)
		return
	}
	kind := "text/" + format
	if format == "ass" || format == "ssa" {
		kind = "text/x-ssa"
	}
	send(w, r, kind+"; charset=utf-8", rec.Body.Bytes())
}

// handleSubtitles sends the chosen subtitle of a conversion.
func (s *Server) handleSubtitles(w http.ResponseWriter, r *http.Request) {
	p := s.plays.find(who(r), param(r, "session"))
	if p == nil || p.coreID == "" {
		var err error
		if p, err = s.decide(r); err != nil {
			s.refuse(w, err)
			return
		}
	}
	p.mu.Lock()
	index, streams := p.source.DefaultSubtitleStreamIndex, p.source.MediaStreams
	p.mu.Unlock()
	if index == nil || *index < 0 {
		fail(w, http.StatusNotFound)
		return
	}
	styled := slices.ContainsFunc(streams, func(st dto.MediaStream) bool {
		return st.Type == "Subtitle" && st.Index == *index && (strings.EqualFold(st.Codec, "ass") || strings.EqualFold(st.Codec, "ssa"))
	})
	if styled {
		s.sendSubtitle(w, r, p, *index, "ass")
		return
	}
	a := &assWriter{to: w, header: http.Header{}}
	s.deps.Core.ServeAs(a, s.subtitleRequest(r, p, *index, "srt"), p.caller)
	a.finish()
}

// assWriter turns the core's SubRip answer into ASS. For a remote file the
// core sends blank lines while it reads, which may take minutes; they are
// passed on as comments, so that the app keeps waiting.
type assWriter struct {
	to     http.ResponseWriter
	header http.Header
	code   int
	begun  bool
	text   bytes.Buffer
}

func (a *assWriter) Header() http.Header { return a.header }

func (a *assWriter) WriteHeader(code int) {
	if a.code == 0 {
		a.code = code
	}
}

func (a *assWriter) Write(b []byte) (int, error) {
	a.WriteHeader(http.StatusOK)
	if a.code != http.StatusOK {
		return len(b), nil
	}
	a.text.Write(b)
	if len(bytes.TrimSpace(b)) == 0 {
		a.begin()
		if _, err := a.to.Write([]byte(";\n")); err != nil {
			return 0, err
		}
	}
	return len(b), nil
}

func (a *assWriter) Flush() {
	if f, ok := a.to.(http.Flusher); ok && a.begun {
		f.Flush()
	}
}

func (a *assWriter) begin() {
	if !a.begun {
		a.begun = true
		a.to.Header().Set("Content-Type", "text/x-ssa; charset=utf-8")
		_, _ = a.to.Write([]byte(assBegin))
	}
}

func (a *assWriter) finish() {
	if a.code != http.StatusOK {
		log.Printf("[plex-bridge] subtitle: core answered %d", a.code)
		fail(a.to, http.StatusNotFound)
		return
	}
	a.begin()
	_, _ = a.to.Write([]byte(assHead + dialogue(a.text.String())))
}

var (
	cueTimes = regexp.MustCompile(`^\s*(?:(\d+):)?(\d{1,2}):(\d{2})[,.](\d{2})\d?\s*-->\s*(?:(\d+):)?(\d{1,2}):(\d{2})[,.](\d{2})\d?`)
	cueStyle = regexp.MustCompile(`(?i)<(/?)([biu])>`)
	cueTags  = regexp.MustCompile(`</?[A-Za-z][^<>]*>`)
)

// dialogue turns SubRip cues into ASS lines.
func dialogue(srt string) string {
	var b strings.Builder
	srt = strings.ReplaceAll(strings.TrimPrefix(srt, "\xef\xbb\xbf"), "\r", "")
	lines := strings.Split(srt, "\n")
	for i := 0; i < len(lines); i++ {
		m := cueTimes.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		var text []string
		for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
			i++
			text = append(text, strings.TrimSpace(lines[i]))
		}
		if len(text) == 0 {
			continue
		}
		line := cueStyle.ReplaceAllStringFunc(strings.Join(text, `\N`), func(tag string) string {
			on := "1"
			if tag[1] == '/' {
				on = "0"
			}
			return `{\` + strings.ToLower(tag[len(tag)-2:len(tag)-1]) + on + `}`
		})
		at := func(h, min, sec, hundredths string) string {
			if h = strings.TrimLeft(h, "0"); h == "" {
				h = "0"
			}
			return fmt.Sprintf("%s:%02s:%s.%s", h, min, sec, hundredths)
		}
		fmt.Fprintf(&b, "Dialogue: 0,%s,%s,Default,,0,0,0,,%s\n", at(m[1], m[2], m[3], m[4]), at(m[5], m[6], m[7], m[8]), cueTags.ReplaceAllString(line, ""))
	}
	return b.String()
}
