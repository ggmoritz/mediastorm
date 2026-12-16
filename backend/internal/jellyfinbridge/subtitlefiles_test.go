package jellyfinbridge

import (
	"strings"
	"testing"
)

func TestConvertSubtitleFiles(t *testing.T) {
	srt := "1\n00:00:01,500 --> 00:00:02,000\nGrüße\n\n"
	ass := "[Script Info]\nTitle: x\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n" +
		"Dialogue: 0,0:00:01.50,0:00:02.00,Default,,0,0,0,,{\\i1}One, two{\\i0}\\Nthree\n"
	for _, c := range []struct{ text, codec, want, contains string }{
		{srt, "subrip", "srt", "00:00:01,500 --> 00:00:02,000\nGrüße"},
		{srt, "subrip", "vtt", "WEBVTT\n\n1\n00:00:01.500 --> 00:00:02.000\nGrüße"},
		{srt, "subrip", "js", "Grüße"},
		{ass, "ass", "ass", "{\\i1}"},
		{ass, "ass", "vtt", "00:00:01.500 --> 00:00:02.000\nOne, two\nthree"},
		{ass, "ass", "srt", "00:00:01,500 --> 00:00:02,000\nOne, two\nthree"},
	} {
		got, ok := convertSubtitle(c.text, c.codec, c.want)
		if !ok || !strings.Contains(string(got), c.contains) {
			t.Errorf("%s as %s: got %q, want it to contain %q", c.codec, c.want, got, c.contains)
		}
	}
	if _, ok := convertSubtitle(srt, "subrip", "ass"); ok {
		t.Error("a SubRip file has no ASS form")
	}
	if got := subtitleText([]byte("Gr\xfc\xdfe\r\n")); got != "Grüße\n" {
		t.Errorf("Windows-1252 text decodes to %q", got)
	}
	if got := subtitleText([]byte("\xff\xfea\x00\xfc\x00")); got != "aü" {
		t.Errorf("UTF-16 text decodes to %q", got)
	}
}
