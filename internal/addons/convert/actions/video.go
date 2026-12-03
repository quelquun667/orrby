package actions

// Videos to MP4 (H.264 and AAC), which every browser and phone plays.

var videoInputs = []string{
	"video/mp4", "video/quicktime", "video/webm", "video/x-matroska", "video/x-msvideo", "video/avi",
	"video/mpeg", "video/3gpp", "video/3gpp2", "video/x-flv", "video/ogg", "video/x-ms-wmv", "video/x-m4v",
}

// mediaDemuxers are the container formats of videos and sounds; a crafted
// file that names another (an HLS playlist, a concat script) is refused
// before it is parsed. The probes' list of internal/tools, with ADTS AAC
// and AIFF for the sounds.
const mediaDemuxers = "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,asf,flv,mpegts,mpeg,mpegvideo,ogg,ogv,ogm,wav,mp3,flac,m4v,h264,hevc,gif,ivf,nut,dv,mxf,rm,aac,aiff"

func init() {
	add(Action{
		ID: "video.mp4", Family: Video, Ext: ".mp4", MIME: "video/mp4",
		Inputs: videoInputs, Stream: "video", Demuxers: mediaDemuxers,
		MaxInput: 8 << 30, MaxDuration: 2 * 3600,
		output: func(Options, Media) []string {
			return []string{
				// The first video stream, the one the Tools server measured,
				// and the first sound stream when there is one.
				"-map", "0:v:0", "-map", "0:a:0?", "-sn", "-dn",
				// The header may lie about the duration: the output stops
				// at the limit whatever the file says.
				"-t", seconds(2 * 3600),
				"-threads", "2", "-filter_threads", "1",
				// H.264 needs even sides and 4:2:0 to play everywhere.
				"-vf", "scale=w='trunc(iw/2)*2':h='trunc(ih/2)*2',format=yuv420p",
				"-c:v", "libx264", "-preset", "veryfast", "-crf", "23",
				"-c:a", "aac", "-b:a", "160k",
				// A pipe cannot seek back to write the index at the start:
				// a fragmented MP4 carries it in each fragment.
				"-movflags", "frag_keyframe+empty_moov+default_base_moof",
				"-f", "mp4", "pipe:1",
			}
		},
	})
}
