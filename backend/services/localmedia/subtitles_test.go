package localmedia

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSubtitleFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"Film.mkv", "Film.srt", "Film.de.srt", "film.EN.forced.ass", "Film.english.sdh.srt", "Film.pt-BR.vtt", "Film.ger.Commentary.srt",
		"Film 2.srt", "Film.nfo", "Other.de.srt", "Film.sup",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]SubtitleFile{}
	for _, f := range subtitleFiles(filepath.Join(dir, "Film.mkv")) {
		f.Path = ""
		got[f.Name] = f
	}
	want := []SubtitleFile{
		{Name: "Film.srt", Codec: "subrip"},
		{Name: "Film.de.srt", Codec: "subrip", Language: "deu"},
		{Name: "film.EN.forced.ass", Codec: "ass", Language: "eng", Forced: true},
		{Name: "Film.english.sdh.srt", Codec: "subrip", Language: "eng", SDH: true},
		{Name: "Film.pt-BR.vtt", Codec: "webvtt", Language: "por"},
		{Name: "Film.ger.Commentary.srt", Codec: "subrip", Language: "deu", Title: "Commentary"},
	}
	for _, w := range want {
		if got[w.Name] != w {
			t.Errorf("%s: got %+v, want %+v", w.Name, got[w.Name], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("found %d files, want %d: %v", len(got), len(want), got)
	}
}
