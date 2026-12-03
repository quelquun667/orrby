/*
 * The previews part of the in-memory API (mock.ts): what the thumbnail and
 * content links of a demo file point to. Nothing here is a real file: each
 * link is a blob made on the spot (a drawn scene for an image, a two-page
 * PDF, a few lines of text), so the grid and the viewer work in `dev:mock`.
 */

const cache = new Map<string, string>();

/** A number from a name, so the same file always gets the same colours. */
function hash(text: string): number {
	let h = 0;
	for (const char of text) h = (h * 31 + char.codePointAt(0)!) >>> 0;
	return h;
}

function xmlEscape(text: string): string {
	return text.replace(/[&<>"]/g, (c) => `&#${c.codePointAt(0)};`);
}

/** A landscape drawn from the name: a sky, a sun, two hills and the name in a corner. */
function scene(name: string): string {
	const hue = hash(name) % 360;
	return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1600 1000" width="1600" height="1000">
<defs><linearGradient id="s" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="hsl(${hue} 70% 78%)"/><stop offset="1" stop-color="hsl(${(hue + 40) % 360} 80% 92%)"/></linearGradient></defs>
<rect width="1600" height="1000" fill="url(#s)"/>
<circle cx="1180" cy="260" r="110" fill="hsl(${(hue + 160) % 360} 90% 70%)"/>
<ellipse cx="400" cy="1060" rx="900" ry="420" fill="hsl(${hue} 45% 42%)"/>
<ellipse cx="1250" cy="1100" rx="900" ry="380" fill="hsl(${(hue + 20) % 360} 50% 30%)"/>
<text x="64" y="104" font-family="sans-serif" font-size="56" fill="hsl(${hue} 40% 22%)">${xmlEscape(name)}</text>
</svg>`;
}

/** A two-page PDF with a line of text on each page, offsets computed so it is valid. */
export function demoPdf(name: string): string {
	const text = (line: string) => line.replace(/[\\()]/g, '').replace(/[^\x20-\x7e]/g, '?');
	const stream = (line: string) =>
		`BT /F1 24 Tf 72 700 Td (${text(line)}) Tj ET\nBT /F1 12 Tf 72 660 Td (Demo page, drawn by the mock API.) Tj ET`;
	const objects = [
		'<< /Type /Catalog /Pages 2 0 R >>',
		'<< /Type /Pages /Kids [3 0 R 5 0 R] /Count 2 >>',
		'<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 7 0 R >> >> >>',
		`<< /Length ${stream(name).length} >>\nstream\n${stream(name)}\nendstream`,
		'<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 6 0 R /Resources << /Font << /F1 7 0 R >> >> >>',
		`<< /Length ${stream('Page 2').length} >>\nstream\n${stream('Page 2')}\nendstream`,
		'<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>'
	];
	let out = '%PDF-1.4\n';
	const offsets: number[] = [];
	objects.forEach((body, index) => {
		offsets.push(out.length);
		out += `${index + 1} 0 obj\n${body}\nendobj\n`;
	});
	const xref = out.length;
	out += `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n`;
	for (const offset of offsets) out += `${String(offset).padStart(10, '0')} 00000 n \n`;
	out += `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`;
	return out;
}

const GO = `package main

import (
	"fmt"
	"net/http"
)

// handler answers every request with a short greeting.
func handler(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, "Hello, %s\\n", r.URL.Query().Get("name"))
}

func main() {
	http.HandleFunc("/", handler)
	if err := http.ListenAndServe(":8080", nil); err != nil {
		panic(err)
	}
}
`;

const MARKDOWN = `# Meeting notes

- Review the **Phase 4** previews
- Decide where the thumbnails live

\`\`\`go
fmt.Println("shown as coloured text, never rendered")
\`\`\`

> Markdown is shown as text: nothing in it can run.
`;

/** Lines long enough to exercise the limit of the viewer. */
function longText(): string {
	return Array.from({ length: 40_000 }, (_, i) => `line ${i + 1}: the quick brown fox`).join(
		'\n'
	);
}

function sampleText(name: string): string {
	const ext = name.includes('.') ? name.split('.').pop()!.toLowerCase() : '';
	if (ext === 'go') return GO;
	if (ext === 'md') return MARKDOWN;
	if (ext === 'json')
		return '{\n\t"name": "orrby",\n\t"previews": [1, 2, 3],\n\t"ready": true\n}\n';
	if (ext === 'log') return longText();
	return `${name}\n\nDemo text from the mock API.\n`;
}

/** A one-second 440 Hz tone as a 16-bit mono WAV, the sound of every demo audio file. */
export function demoTone(): Uint8Array<ArrayBuffer> {
	const rate = 8000;
	const samples = rate;
	const bytes = new Uint8Array(44 + samples * 2);
	const view = new DataView(bytes.buffer);
	const text = (at: number, value: string) =>
		[...value].forEach((c, i) => view.setUint8(at + i, c.charCodeAt(0)));
	text(0, 'RIFF');
	view.setUint32(4, 36 + samples * 2, true);
	text(8, 'WAVEfmt ');
	view.setUint32(16, 16, true);
	view.setUint16(20, 1, true);
	view.setUint16(22, 1, true);
	view.setUint32(24, rate, true);
	view.setUint32(28, rate * 2, true);
	view.setUint16(32, 2, true);
	view.setUint16(34, 16, true);
	text(36, 'data');
	view.setUint32(40, samples * 2, true);
	for (let i = 0; i < samples; i++) {
		view.setInt16(
			44 + i * 2,
			Math.round(Math.sin((2 * Math.PI * 440 * i) / rate) * 8000),
			true
		);
	}
	return bytes;
}

/** The type and the parts of a demo file's content. */
export function demoContent(
	name: string,
	mime: string,
	as?: 'svg'
): { type: string; parts: BlobPart[] } {
	const ext = name.includes('.') ? name.split('.').pop()!.toLowerCase() : '';
	// ?as=svg: the server answers an SVG as a picture, not as text.
	if (as === 'svg') return { type: 'image/svg+xml', parts: [scene(name)] };
	if (mime.startsWith('audio/')) return { type: 'audio/wav', parts: [demoTone()] };
	if (mime === 'application/pdf') return { type: mime, parts: [demoPdf(name)] };
	if (mime.startsWith('image/') && mime !== 'image/svg+xml') {
		return { type: 'image/svg+xml', parts: [scene(name)] };
	}
	if (ext === 'svg') {
		return { type: 'text/plain; charset=utf-8', parts: [scene(name)] };
	}
	if (mime.startsWith('text/') || ['md', 'json', 'go', 'log'].includes(ext)) {
		return { type: 'text/plain; charset=utf-8', parts: [sampleText(name)] };
	}
	return { type: 'application/octet-stream', parts: ['demo'] };
}

/** A blob link for a demo file, made once per file and kind of link. */
export function mockPreviewUrl(
	node: { id: string; name: string; mime: string } | undefined,
	kind: 'thumbnail' | 'content' | 'svg'
): string {
	if (!node || typeof URL.createObjectURL !== 'function') return '';
	const key = `${kind}:${node.id}:${node.name}`;
	let url = cache.get(key);
	if (!url) {
		const { type, parts } = demoContent(
			node.name,
			node.mime,
			kind === 'svg' ? 'svg' : undefined
		);
		url = URL.createObjectURL(new Blob(parts, { type }));
		cache.set(key, url);
	}
	return url;
}
