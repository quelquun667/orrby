import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

// The app manifest and its icons are static files of the build (static/): a
// browser installs Orrby only when they are complete and agree with each other.
const read = (path: string) => readFileSync(new URL(`../../../${path}`, import.meta.url));

type Icon = { src: string; sizes: string; type: string; purpose?: string };
const manifest = JSON.parse(read('static/manifest.webmanifest').toString('utf8')) as {
	id: string;
	name: string;
	short_name: string;
	start_url: string;
	scope: string;
	display: string;
	background_color: string;
	theme_color: string;
	icons: Icon[];
};

/** Width and height of a PNG file, read from its IHDR chunk. */
function pngSize(file: Buffer): string {
	expect(file.subarray(0, 8).toString('hex')).toBe('89504e470d0a1a0a');
	return `${file.readUInt32BE(16)}x${file.readUInt32BE(20)}`;
}

describe('app manifest', () => {
	it('opens the whole app in its own window', () => {
		expect(manifest.name).toBe('Orrby');
		expect(manifest.short_name).toBe('Orrby');
		expect(manifest.start_url).toBe('/');
		expect(manifest.scope).toBe('/');
		expect(manifest.display).toBe('standalone');
	});

	it('takes its colours from the light theme tokens', () => {
		const tokens = read('src/lib/styles/tokens.css').toString('utf8');
		const light = /--background:\s*(#[0-9a-f]{6});/i.exec(tokens)?.[1];
		expect(manifest.background_color).toBe(light);
		expect(manifest.theme_color).toBe(light);
	});

	it('lists real icons of the sizes it announces, with a maskable one', () => {
		for (const icon of manifest.icons) {
			expect(icon.type).toBe('image/png');
			expect(icon.src.startsWith('/icons/')).toBe(true);
			expect(pngSize(read(`static${icon.src}`))).toBe(icon.sizes);
		}
		const sizes = manifest.icons
			.filter((i) => (i.purpose ?? 'any') === 'any')
			.map((i) => i.sizes);
		expect(sizes).toContain('192x192');
		expect(sizes).toContain('512x512');
		expect(manifest.icons.some((i) => i.purpose === 'maskable' && i.sizes === '512x512')).toBe(
			true
		);
	});

	it('has the 180 px icon iOS asks for', () => {
		expect(pngSize(read('static/icons/apple-touch-icon.png'))).toBe('180x180');
	});
});

describe('app shell', () => {
	const shell = read('src/app.html').toString('utf8');

	it('links the manifest and the iOS icon from the page head, without a script', () => {
		expect(shell).toContain('<link rel="manifest" href="/manifest.webmanifest" />');
		expect(shell).toContain(
			'<link rel="apple-touch-icon" href="/icons/apple-touch-icon.png" />'
		);
	});

	it('registers no service worker: nothing is kept for offline use', () => {
		expect(shell).not.toContain('serviceWorker');
		expect(read('static/theme-init.js').toString('utf8')).not.toContain('serviceWorker');
	});
});
