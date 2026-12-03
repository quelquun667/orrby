package preview

import "testing"

// Starts of real files of each kind (the bytes browsers and players look at).
var mediaHeads = map[string]string{
	"isom":      "\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isomiso2avc1mp41",
	"mp42":      "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom",
	"qt":        "\x00\x00\x00\x14ftypqt  \x00\x00\x02\x00qt  \x00\x00\x00\x08wide",
	"m4a":       "\x00\x00\x00\x18ftypM4A \x00\x00\x00\x00M4A mp42isom",
	"webm":      "\x1aE\xdf\xa3\x9fB\x86\x81\x01B\xf7\x81\x01B\xf2\x81\x04B\xf3\x81\x08B\x82\x84webmB\x87\x81\x04",
	"mkv":       "\x1aE\xdf\xa3\xa3B\x86\x81\x01B\xf7\x81\x01B\xf2\x81\x04B\xf3\x81\x08B\x82\x88matroskaB\x87\x81\x04",
	"oggopus":   "OggS\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x01\x13OpusHead\x01\x02",
	"oggvorbis": "OggS\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x01\x1e\x01vorbis\x00\x00",
	"oggtheora": "OggS\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x01\x2a\x80theora\x03\x02",
	"flac":      "fLaC\x00\x00\x00\x22\x10\x00\x10\x00",
	"wav":       "RIFF\x24\x08\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00",
	"mp3":       "\xff\xfb\x90\x64\x00\x00\x00\x00",
	"mp3id3":    "ID3\x04\x00\x00\x00\x00\x0f\x76TIT2\x00\x00",
	"aac":       "\xff\xf1\x50\x80\x1c\x40\x00\xfc",
}

func TestDetectMedia(t *testing.T) {
	tests := []struct {
		kind, name, want string
	}{
		{"isom", "holiday.mp4", MP4},
		{"isom", "renamed.bin", MP4},
		{"mp42", "clip.mp4", MP4},
		{"qt", "fractal.mov", QuickTime},
		{"qt", "no-extension", QuickTime},
		{"m4a", "song.m4a", M4A},
		{"isom", "book.m4b", M4A},
		{"isom", "song.m4a", M4A},
		{"webm", "clip.webm", WebM},
		{"mkv", "movie.mkv", Matroska},
		{"mkv", "movie.webm", Matroska},
		{"oggopus", "a.ogg", OggAudio},
		{"oggvorbis", "a.oga", OggAudio},
		{"oggtheora", "a.ogv", OggVideo},
		{"flac", "a.flac", FLAC},
		{"wav", "a.wav", WAV},
		{"mp3", "a.mp3", MP3},
		{"mp3id3", "a.mp3", MP3},
		{"aac", "a.aac", AAC},
	}
	for _, tt := range tests {
		if got := Detect(tt.name, []byte(mediaHeads[tt.kind])); got != tt.want {
			t.Errorf("Detect(%q, %s) = %q, want %q", tt.name, tt.kind, got, tt.want)
		}
	}
}

// The name never makes a file a video: only its content does.
func TestDetectMediaNeedsTheContent(t *testing.T) {
	for _, name := range []string{"fake.mp4", "fake.mp3", "fake.webm", "fake.flac", "fake.wav"} {
		if got := Detect(name, []byte("this is only some text")); got != Text {
			t.Errorf("text named %s = %q, want %q", name, got, Text)
		}
		if got := Detect(name, []byte("\x00\x01\x02\x03\x04\x05\x06\x07\x08\x09")); Playable(got) {
			t.Errorf("binary named %s = %q, playable", name, got)
		}
	}
	// An ID3 tag of a version no one wrote (0xff) is not an MP3.
	for _, head := range []string{"ID3\xff\x00\x00\x00\x00\x0f\x76TIT2", "ID3\x04\xff\x00\x00\x00\x0f\x76TIT2"} {
		if got := Detect("a.mp3", []byte(head)); Playable(got) {
			t.Errorf("Detect(%q) = %q, playable", head, got)
		}
	}
	// An Ogg file whose codec is unknown, and truncated headers, are not played.
	for _, head := range []string{"OggS\x00\x02", "\xff\xfb", "RIFF\x00\x00\x00\x00AVI LIST", "\x1aE\xdf"} {
		if got := Detect("x.ogg", []byte(head)); Playable(got) {
			t.Errorf("Detect(%q) = %q, playable", head, got)
		}
	}
}

func TestViewMedia(t *testing.T) {
	for _, mime := range []string{MP4, WebM, OggVideo, MP3, M4A, OggAudio, FLAC, WAV, AAC} {
		ct, inline := View(mime)
		if ct != mime || !inline {
			t.Errorf("View(%q) = %q, %v; want itself, inline", mime, ct, inline)
		}
	}
	// What earlier versions stored, and a type with parameters.
	if ct, inline := View("audio/wave"); ct != WAV || !inline {
		t.Errorf("View(audio/wave) = %q, %v", ct, inline)
	}
	if ct, inline := View("video/mp4; codecs=avc1"); ct != MP4 || !inline {
		t.Errorf("View with parameters = %q, %v", ct, inline)
	}
	for _, mime := range []string{Matroska, "video/quicktime", "audio/aiff", "video/x-msvideo", "application/ogg"} {
		if ct, inline := View(mime); ct != Octet || inline {
			t.Errorf("View(%q) = %q, %v; want an attachment", mime, ct, inline)
		}
	}
}
