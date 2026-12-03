package actions

// Sounds to MP3. An MP3 is not offered: it would only lose quality.

var audioInputs = []string{
	"audio/wav", "audio/x-wav", "audio/wave", "audio/flac", "audio/x-flac", "audio/ogg", "audio/aac",
	"audio/mp4", "audio/x-m4a", "audio/webm", "audio/opus", "audio/aiff", "audio/x-aiff",
}

func init() {
	add(Action{
		ID: "audio.mp3", Family: Audio, Ext: ".mp3", MIME: "audio/mpeg",
		Inputs: audioInputs, Stream: "audio", Demuxers: mediaDemuxers,
		MaxInput: 2 << 30, MaxDuration: 6 * 3600,
		output: func(Options, Media) []string {
			return []string{
				"-map", "0:a:0", "-vn", "-sn", "-dn", "-threads", "1",
				"-t", seconds(6 * 3600), // the header may lie (video.go)
				"-c:a", "libmp3lame", "-q:a", "2",
				"-f", "mp3", "pipe:1",
			}
		},
	})
}
