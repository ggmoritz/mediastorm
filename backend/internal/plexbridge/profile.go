package plexbridge

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"novastream/internal/jellyfinbridge/dto"
)

// What a client can play. Plex apps say it in X-Plex-Client-Profile-Extra, a
// list of directives such as
//
//	add-direct-play-profile(type=videoProfile&container=mp4&videoCodec=h264&audioCodec=aac)
//
// on top of a profile the server knows by name. The bridge knows no names: a
// client that says nothing gets H.264 with AAC, which every app plays.
type clientProfile struct {
	direct  []playable
	targets []target
	limits  []limitation
}

type playable struct{ container, video, audio []string }

type target struct {
	playable
	protocol string
}

type limitation struct {
	scope, scopeName, kind, name, value string
	list                                []string
	required                            bool
}

func names(v string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(strings.ToLower(v), func(r rune) bool { return r == ',' || r == '|' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseProfile(extra string) clientProfile {
	var p clientProfile
	for _, part := range strings.Split(extra, ")") {
		name, args, ok := strings.Cut(part, "(")
		if !ok {
			continue
		}
		// The directives are joined with a plus, which a query may have turned
		// into a space.
		name = strings.Trim(name, " +")
		v, err := url.ParseQuery(args)
		if err != nil {
			continue
		}
		if kind := v.Get("type"); name != "add-limitation" && kind != "" && !strings.EqualFold(kind, "videoProfile") {
			continue
		}
		pl := playable{names(v.Get("container")), names(v.Get("videoCodec")), names(v.Get("audioCodec"))}
		protocol := strings.ToLower(v.Get("protocol"))
		switch name {
		case "add-direct-play-profile":
			p.direct = append(p.direct, pl)
		case "add-transcode-target":
			p.targets = append(p.targets, target{pl, protocol})
		case "append-transcode-target-codec", "append-transcode-target-audio-codec":
			found := false
			for i := range p.targets {
				if t := &p.targets[i]; t.protocol == protocol || protocol == "" {
					t.video, t.audio, found = append(t.video, pl.video...), append(t.audio, pl.audio...), true
				}
			}
			if !found {
				t := defaultTarget(protocol)
				t.video, t.audio = append(t.video, pl.video...), append(t.audio, pl.audio...)
				p.targets = append(p.targets, t)
			}
		case "add-limitation":
			p.limits = append(p.limits, limitation{
				scope: v.Get("scope"), scopeName: strings.ToLower(v.Get("scopeName")), kind: v.Get("type"), name: v.Get("name"), value: v.Get("value"),
				list: names(v.Get("list")), required: v.Get("isRequired") == "true" || v.Get("isRequired") == "1",
			})
		}
	}
	return p
}

func defaultTarget(protocol string) target {
	t := target{playable{[]string{"mpegts"}, []string{"h264"}, []string{"aac"}}, protocol}
	if protocol == "dash" {
		t.container = []string{"mp4"}
	}
	return t
}

// target is what a conversion for the protocol may contain.
func (p clientProfile) target(protocol string) target {
	for _, t := range p.targets {
		if t.protocol == protocol {
			if len(t.video) == 0 {
				t.video = []string{"h264"}
			}
			if len(t.audio) == 0 {
				t.audio = []string{"aac"}
			}
			return t
		}
	}
	return defaultTarget(protocol)
}

func allows(list []string, v string) bool {
	return len(list) == 0 || slices.Contains(list, "*") || slices.Contains(list, v) || v == "mpegts" && slices.Contains(list, "ts")
}

// facts are a version's properties a profile speaks about.
type facts struct {
	container    string
	bitrate      int64 // kbit/s
	video, audio *dto.MediaStream
}

func factsOf(src dto.MediaSourceInfo) facts {
	f := facts{container: containerName(src.Container)}
	if src.Bitrate != nil {
		f.bitrate = int64(*src.Bitrate) / 1000
	}
	for i := range src.MediaStreams {
		switch st := &src.MediaStreams[i]; st.Type {
		case "Video":
			if f.video == nil {
				f.video = st
			}
		case "Audio":
			if f.audio == nil || chosen(*st, src.DefaultAudioStreamIndex) {
				f.audio = st
			}
		}
	}
	return f
}

func (f facts) videoCodec() string {
	if f.video == nil {
		return ""
	}
	return codecName(f.video.Codec)
}

func (f facts) audioCodec() string {
	if f.audio == nil {
		return ""
	}
	return codecName(f.audio.Codec)
}

// value looks a limitation's property up; ok is false when it is not known.
func (f facts) value(name string) (string, bool) {
	whole := func(n int) (string, bool) { return strconv.Itoa(n), n > 0 }
	if v := f.video; v != nil {
		switch name {
		case "video.height":
			return whole(deref(v.Height))
		case "video.width":
			return whole(deref(v.Width))
		case "video.bitDepth":
			return whole(deref(v.BitDepth))
		case "video.level":
			if v.Level != nil {
				return whole(int(*v.Level))
			}
		case "video.profile":
			return strings.ToLower(v.Profile), v.Profile != ""
		case "video.colorTrc":
			return strings.ToLower(v.ColorTransfer), v.ColorTransfer != ""
		case "video.bitrate":
			return whole(int(f.bitrate))
		case "video.frameRate":
			return strconv.FormatFloat(rate(*v), 'f', -1, 64), rate(*v) > 0
		}
	}
	if a := f.audio; a != nil {
		switch name {
		case "audio.channels":
			return whole(deref(a.Channels))
		case "audio.samplingRate":
			return whole(deref(a.SampleRate))
		case "audio.profile":
			return audioProfile(*a), a.Profile != ""
		}
	}
	return "", false
}

func (l limitation) about(f facts) bool {
	of := ""
	switch l.scope {
	case "videoCodec":
		of = f.videoCodec()
	case "videoAudioCodec", "audioCodec":
		of = f.audioCodec()
	case "videoContainer":
		of = f.container
	default:
		return false
	}
	return l.scopeName == "*" || l.scopeName == of
}

// broken names the limitation a version goes beyond.
func (p clientProfile) broken(f facts) string {
	for _, l := range p.limits {
		if !l.about(f) {
			continue
		}
		have, known := f.value(l.name)
		if !known {
			if l.required {
				return l.name + " is not known"
			}
			continue
		}
		want := l.list
		if len(want) == 0 {
			want = names(l.value)
		}
		bad := false
		switch l.kind {
		case "upperBound", "lowerBound":
			h, err1 := strconv.ParseFloat(have, 64)
			limit, err2 := strconv.ParseFloat(l.value, 64)
			bad = err1 == nil && err2 == nil && (l.kind == "upperBound" && h > limit || l.kind == "lowerBound" && h < limit)
		case "match":
			bad = len(want) > 0 && !slices.Contains(want, have)
		case "notMatch":
			bad = slices.Contains(want, have)
		}
		if bad {
			return l.name + " limitation applies: " + have
		}
	}
	return ""
}

// wish is what a decision or start request asks for.
type wish struct {
	profile    clientProfile
	protocol   string
	direct     bool // the client would take the file as it is
	decided    bool // the client has compared the file with its abilities itself
	copyVideo  bool
	copyAudio  bool
	maxBitrate int64 // kbit/s, 0: any
	width      int   // largest picture, 0: any
	height     int
	offset     float64 // seconds
	subtitles  string
	mediaIndex int
	session    string // of the stream
	key        string // of the playback
}

func wishOf(r *http.Request) wish {
	w := wish{
		profile:    parseProfile(param(r, "X-Plex-Client-Profile-Extra")),
		protocol:   strings.ToLower(param(r, "protocol")),
		direct:     flag(r, "directPlay"),
		decided:    flag(r, "hasMDE"),
		copyVideo:  param(r, "directStream") != "0",
		copyAudio:  param(r, "directStreamAudio") != "0",
		subtitles:  strings.ToLower(param(r, "subtitles")),
		mediaIndex: max(intParam(r, "mediaIndex", 0), 0),
		session:    param(r, "session"),
		key:        param(r, "X-Plex-Session-Identifier"),
	}
	if w.protocol == "" {
		w.protocol = "hls"
	}
	for _, name := range []string{"maxVideoBitrate", "videoBitrate", "peakBitrate"} {
		if n := intParam(r, name, 0); n > 0 && (w.maxBitrate == 0 || int64(n) < w.maxBitrate) {
			w.maxBitrate = int64(n)
		}
	}
	if a, b, ok := strings.Cut(strings.ToLower(param(r, "videoResolution")), "x"); ok {
		w.width, _ = strconv.Atoi(a)
		w.height, _ = strconv.Atoi(b)
	}
	w.offset, _ = strconv.ParseFloat(param(r, "offset"), 64)
	if w.session == "" {
		w.session = param(r, "transcodeSessionId")
	}
	if w.session == "" {
		w.session = w.key
	}
	return w
}

// verdict is how a version is delivered.
type verdict struct {
	direct     bool
	code       int
	text       string
	video      bool // copied, not encoded
	audio      bool
	burn       bool // the chosen subtitle becomes part of the picture
	width      int
	height     int
	videoCodec string
	audioCodec string
}

func (w wish) judge(f facts) verdict {
	v := verdict{code: 1000, text: "Direct play OK."}
	switch {
	case !w.direct:
		v.code, v.text = 3000, "App cannot direct play this item. Direct play is disabled."
	case w.decided:
	case w.maxBitrate > 0 && f.bitrate > w.maxBitrate:
		v.code, v.text = 3001, "Not enough bandwidth for direct play of this item. Required bandwidth is "+text(f.bitrate)+"kbps and only "+text(w.maxBitrate)+"kbps is available."
	case !slices.ContainsFunc(w.profile.direct, func(p playable) bool {
		return allows(p.container, f.container) && allows(p.video, f.videoCodec()) && allows(p.audio, f.audioCodec())
	}):
		v.code, v.text = 3000, "App cannot direct play this item. No direct play video profile exists for protocol http, with container "+f.container+", and video codec "+f.videoCodec()+"."
	default:
		if why := w.profile.broken(f); why != "" {
			v.code, v.text = 3000, "This app cannot play this item. The reason is: "+why+"."
		}
	}
	if v.code == 1000 {
		v.direct = true
		return v
	}
	t := w.profile.target(w.protocol)
	v.videoCodec, v.audioCodec = "h264", "aac"
	if f.video != nil {
		v.width, v.height = deref(f.video.Width), deref(f.video.Height)
		fits := (w.width == 0 || v.width <= w.width) && (w.height == 0 || v.height <= w.height)
		v.video = w.copyVideo && fits && allows(t.video, f.videoCodec()) && (w.maxBitrate == 0 || f.bitrate <= w.maxBitrate)
		if v.video {
			v.videoCodec = f.videoCodec()
		} else if !fits && v.width > 0 && v.height > 0 {
			scale := 1.0
			if w.width > 0 {
				scale = min(scale, float64(w.width)/float64(v.width))
			}
			if w.height > 0 {
				scale = min(scale, float64(w.height)/float64(v.height))
			}
			v.width, v.height = int(float64(v.width)*scale)&^1, int(float64(v.height)*scale)&^1
		}
	}
	if f.audio != nil {
		v.audio = w.copyAudio && allows(t.audio, f.audioCodec())
		for _, l := range w.profile.limits {
			if n, err := strconv.Atoi(l.value); err == nil && l.name == "audio.channels" && l.kind == "upperBound" && l.about(f) && deref(f.audio.Channels) > n {
				v.audio = false
			}
		}
		if v.audio {
			v.audioCodec = f.audioCodec()
		}
	}
	return v
}

// limit is the streaming limit for the core in bit/s. It picks the picture
// size by the bitrate, so a small picture lowers the limit.
func (w wish) limit() int64 {
	limit := w.maxBitrate * 1000
	lower := func(n int64) {
		if limit == 0 || limit > n {
			limit = n
		}
	}
	switch {
	case w.height == 0:
	case w.height <= 480:
		lower(1_500_000)
	case w.height <= 720:
		lower(3_000_000)
	case w.height <= 1080:
		lower(12_000_000)
	}
	return limit
}

// device describes the conversion's target to the core.
func (w wish) device() json.RawMessage {
	t := w.profile.target(w.protocol)
	jelly := func(list []string) string {
		out := make([]string, 0, len(list))
		for _, c := range list {
			switch c {
			case "dca":
				c = "dts"
			case "h265":
				c = "hevc"
			}
			if !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
		return strings.Join(out, ",")
	}
	profile := func(container string, video []string) map[string]any {
		return map[string]any{"Type": "Video", "Protocol": "hls", "Context": "Streaming", "Container": container, "VideoCodec": jelly(video), "AudioCodec": jelly(t.audio)}
	}
	var targets []map[string]any
	if w.protocol == "dash" || slices.Contains(t.container, "mp4") {
		// H.264 stays in MPEG-TS, which both protocols are made from.
		if slices.Contains(t.video, "h264") {
			targets = append(targets, profile("ts", []string{"h264"}))
		}
		targets = append(targets, profile("mp4", t.video))
	} else {
		targets = append(targets, profile("ts", t.video))
	}
	raw, _ := json.Marshal(map[string]any{
		"TranscodingProfiles": targets, "DirectPlayProfiles": []any{},
		"SubtitleProfiles": []map[string]any{{"Format": "ass", "Method": "External"}, {"Format": "ssa", "Method": "External"}},
		// An app that takes HEVC takes HDR with it: one that cannot show it
		// does not list HEVC as a target.
		"CodecProfiles": []map[string]any{{"Type": "Video", "Codec": "hevc,av1", "Conditions": []map[string]any{{
			"Condition": "EqualsAny", "Property": "VideoRangeType", "Value": "SDR|HDR10|HDR10Plus|HLG",
		}}}},
	})
	return raw
}
