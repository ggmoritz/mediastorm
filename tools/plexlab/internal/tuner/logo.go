package tuner

// Logos lists a logo for each channel. mediastorm fetches channel logos only
// from public addresses, as it does for any IPTV list, so they come from the
// open collection IPTV lists commonly use rather than from the tuner.
var Logos = map[string]string{
	"1": logoBase + "das-erste-de.png",
	"2": logoBase + "zdf-de.png",
	"3": logoBase + "3sat-de.png",
	"4": logoBase + "arte-de.png",
}

const logoBase = "https://raw.githubusercontent.com/tv-logo/tv-logos/main/countries/germany/"
