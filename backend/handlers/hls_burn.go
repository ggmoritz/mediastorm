package handlers

import "fmt"

// Picture subtitles (PGS, VobSub, DVB) have no text form. A client that
// cannot draw them gets them as part of the picture, which needs an encode.

// burnSubtitleInput returns the input pad of the subtitle to draw into the
// video, "" for none.
func burnSubtitleInput(probe *UnifiedProbeResult, caps *HLSClientCaps) string {
	if probe == nil || caps == nil || caps.BurnSubtitle <= 0 {
		return ""
	}
	for _, st := range probe.SubtitleStreams {
		if st.Index == caps.BurnSubtitle && !isTextSubtitleCodec(st.Codec) {
			return fmt.Sprintf("[0:%d]", st.Index)
		}
	}
	return ""
}

// burnSubtitleFilter draws the subtitle onto the source picture and hands the
// result to the encoder's own filters. The subtitle's canvas is fitted into
// the picture: it is taller when the video's black bars were cut off.
func burnSubtitleFilter(probe *UnifiedProbeResult, subtitle, encode string) string {
	fit := ""
	if probe.VideoWidth > 0 && probe.VideoHeight > 0 {
		fit = fmt.Sprintf("%sscale=%d:%d:force_original_aspect_ratio=decrease[sub];", subtitle, probe.VideoWidth, probe.VideoHeight)
		subtitle = "[sub]"
	}
	if encode == "" {
		encode = "null"
	}
	return fmt.Sprintf("%s[%s]%soverlay=x=(W-w)/2:y=H-h:eof_action=pass:format=auto,%s[vburned]", fit, probe.videoMapSpec(), subtitle, encode)
}
