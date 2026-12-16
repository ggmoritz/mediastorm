package localmedia

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

// SubtitleFile is a text subtitle lying next to a video: "Film.mkv" has
// "Film.srt", "Film.de.srt" or "Film.en.forced.ass".
type SubtitleFile struct {
	Path     string
	Name     string
	Codec    string // subrip, ass, ssa or webvtt
	Language string // ISO 639-2, "" when the name does not say
	Title    string // what else the name says
	Forced   bool
	SDH      bool
}

var subtitleCodecs = map[string]string{".srt": "subrip", ".ass": "ass", ".ssa": "ssa", ".vtt": "webvtt"}

// SubtitleFiles lists the subtitle files of the local item a stream path
// names, in a stable order.
func (s *Service) SubtitleFiles(ctx context.Context, streamPath string) []SubtitleFile {
	id, ok := ParseStreamPath(streamPath)
	if !ok {
		return nil
	}
	item, err := s.GetItem(ctx, id)
	if err != nil {
		return nil
	}
	return subtitleFiles(item.FilePath)
}

func subtitleFiles(video string) []SubtitleFile {
	entries, err := os.ReadDir(filepath.Dir(video)) // sorted by name
	if err != nil {
		return nil
	}
	base := filepath.Base(video)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	var out []SubtitleFile
	for _, e := range entries {
		name := e.Name()
		ext := filepath.Ext(name)
		codec := subtitleCodecs[strings.ToLower(ext)]
		stem := strings.TrimSuffix(name, ext)
		if codec == "" || !e.Type().IsRegular() || len(stem) < len(base) || !strings.EqualFold(stem[:len(base)], base) {
			continue
		}
		rest := stem[len(base):]
		if rest != "" && rest[0] != '.' { // "Film 2.srt" is not Film's
			continue
		}
		f := SubtitleFile{Path: filepath.Join(filepath.Dir(video), name), Name: name, Codec: codec}
		var title []string
		for _, part := range strings.Split(strings.TrimPrefix(rest, "."), ".") {
			switch word := strings.ToLower(strings.TrimSpace(part)); {
			case word == "":
			case word == "forced" || word == "foreign":
				f.Forced = true
			case word == "sdh" || word == "cc" || word == "hi" && f.Language != "":
				f.SDH = true
			case word == "default":
			case f.Language == "" && subtitleLanguage(word) != "":
				f.Language = subtitleLanguage(word)
			default:
				title = append(title, strings.TrimSpace(part))
			}
		}
		f.Title = strings.Join(title, " ")
		out = append(out, f)
	}
	return out
}

// subtitleLanguage reads a code ("de", "ger", "pt-BR") or an English name.
func subtitleLanguage(word string) string {
	if tag, err := language.Parse(word); err == nil && len(strings.SplitN(word, "-", 2)[0]) <= 3 {
		if base, confidence := tag.Base(); confidence != language.No {
			return base.ISO3()
		}
	}
	i := slices.IndexFunc(display.Supported.Tags(), func(t language.Tag) bool {
		_, script, region := t.Raw()
		return script.String() == "Zzzz" && region.String() == "ZZ" && strings.EqualFold(display.English.Languages().Name(t), word)
	})
	if i < 0 {
		return ""
	}
	base, _ := display.Supported.Tags()[i].Base()
	return base.ISO3()
}
