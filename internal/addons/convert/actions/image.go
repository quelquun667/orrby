package actions

// Pictures to JPEG, PNG or WebP, with an optional resize.

// imageInputs are the picture types the image actions read.
var imageInputs = []string{"image/jpeg", "image/png", "image/webp", "image/gif", "image/bmp", "image/tiff"}

// imageDemuxers read one picture from its content (the *_pipe readers),
// never a file name pattern (image2).
const imageDemuxers = "png_pipe,jpeg_pipe,webp_pipe,bmp_pipe,tiff_pipe,gif"

func imageOutput(codec []string) func(o Options, m Media) []string {
	return func(o Options, _ Media) []string {
		args := []string{"-map", "0:v:0", "-frames:v", "1", "-an", "-sn", "-dn", "-threads", "1", "-filter_threads", "1"}
		if o.MaxSide > 0 {
			args = append(args, "-vf", fitInside(o.MaxSide))
		}
		return append(args, codec...)
	}
}

// The memory of a picture's conversion, in bytes per decoded pixel, plain
// and deep (Action.PixelCost). Measured on 2026-11-20 with the ffmpeg of
// the Tools image (8.1.3, "busybox time -v", one thread, as the Tools
// server runs it) on PNG pictures of random pixels (the largest file and
// the worst case for the encoders) in rgb24, rgba, rgb48 and rgba64, and
// JPEG in 4:4:4, at 8.4 and 16.8 Mpixels: the slope between the two sizes,
// with about 10% more. The fixed part (40 to 63 MB) is in PictureOverhead.
// A photo is far below this (a 4:2:0 JPEG to WebP: 4 bytes per pixel).
//   - WebP: 27.2 plain (rgb24), 43.4 deep (rgba64);
//   - JPEG: 15.7 plain (rgb24), 24.0 deep;
//   - PNG: 14.1 plain (a 4:4:4 JPEG), 24.5 deep.
//
// Made smaller (maxSide) the cost is the decoder's, about the JPEG one, but
// the larger is kept.
const (
	webpCost, webpDeepCost = 30, 48
	jpegCost, jpegDeepCost = 18, 27
	pngCost, pngDeepCost   = 16, 27
)

func init() {
	for _, a := range []struct {
		id, ext, mime string
		codec         []string
		cost, deep    int64
	}{
		{"image.jpg", ".jpg", "image/jpeg", []string{"-c:v", "mjpeg", "-q:v", "2", "-pix_fmt", "yuvj420p", "-f", "image2pipe", "pipe:1"}, jpegCost, jpegDeepCost},
		{"image.png", ".png", "image/png", []string{"-c:v", "png", "-f", "image2pipe", "pipe:1"}, pngCost, pngDeepCost},
		{"image.webp", ".webp", "image/webp", []string{"-c:v", "libwebp", "-quality", "82", "-f", "webp", "pipe:1"}, webpCost, webpDeepCost},
	} {
		add(Action{
			ID: a.id, Family: Image, Ext: a.ext, MIME: a.mime,
			Inputs: imageInputs, Same: []string{a.mime}, Resize: true,
			Stream: "video", Demuxers: imageDemuxers, MaxInput: 200 << 20,
			PixelCost: a.cost, DeepPixelCost: a.deep,
			output: imageOutput(a.codec),
		})
	}
}
