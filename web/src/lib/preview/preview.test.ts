import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { createHttpApi } from '#lib/api/client.ts';
import { createMockApi, MOCK_SETUP_CODE } from '#lib/api/mock.ts';
import { demoContent, demoPdf } from '#lib/api/mock-previews.ts';
import { FilesStore } from '#lib/files/files.svelte.ts';
import { fromNode, type FileEntry } from '#lib/files/model.ts';
import { clampPage, clampPdfZoom } from './pdf.ts';
import { languageFor, neighbours, previewable, readerFor } from './reader.ts';
import { MAX_TEXT_BYTES, rangeHeader, readLimited } from './text.ts';
import { ViewerState } from './viewer.svelte.ts';
import {
	FIT,
	MAX_SCALE,
	clampPan,
	pinchFactor,
	swipeDirection,
	wheelFactor,
	zoomAt
} from './zoom.ts';

describe('readerFor', () => {
	it('shows the images a browser can show, by their detected type', () => {
		for (const mime of ['image/png', 'image/jpeg', 'image/gif', 'image/webp', 'image/avif']) {
			expect(readerFor('whatever', mime), mime).toBe('image');
		}
	});

	it('sends HEIC and the rest to the fallback', () => {
		expect(readerFor('IMG_4821.heic', 'image/heic')).toBe('fallback');
		expect(readerFor('sheet.xlsx', 'application/vnd.ms-excel')).toBe('fallback');
	});

	it('lists the ZIP, TAR and TAR.GZ archives, as the server does', () => {
		expect(readerFor('backup.zip', 'application/zip')).toBe('archive');
		expect(readerFor('old.zip', 'application/x-zip-compressed')).toBe('archive');
		expect(readerFor('site.tar', 'application/x-tar')).toBe('archive');
		expect(readerFor('site.tar.gz', 'application/gzip')).toBe('archive');
		expect(readerFor('site.TGZ', 'application/x-gzip')).toBe('archive');
		// Without a type, the name decides.
		expect(readerFor('export.zip', 'application/octet-stream')).toBe('archive');
		expect(readerFor('site.tar', '')).toBe('archive');
		expect(readerFor('site.tar.gz', '')).toBe('archive');
	});

	it('leaves the other archives and the lone gzip files to the fallback', () => {
		// One compressed file, not a list.
		expect(readerFor('data.csv.gz', 'application/gzip')).toBe('fallback');
		expect(readerFor('site.7z', 'application/x-7z-compressed')).toBe('fallback');
		expect(readerFor('site.rar', 'application/vnd.rar')).toBe('fallback');
		// A type that says something else wins over the name.
		expect(readerFor('photo.zip', 'image/heic')).toBe('fallback');
	});

	it('plays the video and the sound that browsers play, by their detected type', () => {
		for (const mime of ['video/mp4', 'video/webm', 'video/ogg', 'video/mp4; codecs=avc1']) {
			expect(readerFor('clip', mime), mime).toBe('video');
		}
		for (const mime of [
			'audio/mpeg',
			'audio/mp4',
			'audio/ogg',
			'audio/flac',
			'audio/wav',
			'audio/wave',
			'audio/aac'
		]) {
			expect(readerFor('song', mime), mime).toBe('audio');
		}
	});

	it('sends the video and the sound that browsers do not play to the fallback', () => {
		expect(readerFor('movie.mkv', 'video/x-matroska')).toBe('fallback');
		expect(readerFor('clip.mov', 'video/quicktime')).toBe('fallback');
		expect(readerFor('old.avi', 'video/x-msvideo')).toBe('fallback');
		expect(readerFor('song.aiff', 'audio/aiff')).toBe('fallback');
		expect(readerFor('tune.mid', 'audio/midi')).toBe('fallback');
	});

	it('does not play a file because of its name', () => {
		// The server reads the content: a name says nothing about what plays.
		expect(readerFor('clip.mp4', 'application/octet-stream')).toBe('fallback');
		expect(readerFor('song.mp3', '')).toBe('fallback');
		expect(readerFor('notes.mp3', 'text/plain')).toBe('text');
	});

	it('picks the PDF reader by type, or by name when the type says nothing', () => {
		expect(readerFor('a.pdf', 'application/pdf')).toBe('pdf');
		expect(readerFor('a.PDF', 'application/octet-stream')).toBe('pdf');
		expect(readerFor('a.pdf', '')).toBe('pdf');
	});

	it('reads any text as text, with or without a charset', () => {
		expect(readerFor('main.go', 'text/x-go')).toBe('text');
		expect(readerFor('notes.md', 'text/markdown; charset=utf-8')).toBe('text');
		expect(readerFor('data.json', 'application/json')).toBe('text');
		expect(readerFor('feed.atom', 'application/atom+xml')).toBe('text');
		expect(readerFor('page.html', 'text/html')).toBe('text');
	});

	it('shows an SVG as an image of its own, whatever type the server detected', () => {
		expect(readerFor('logo.svg', 'image/svg+xml')).toBe('svg');
		expect(readerFor('logo.svg', 'text/plain; charset=utf-8')).toBe('svg');
		expect(readerFor('logo.svg', 'application/octet-stream')).toBe('svg');
	});

	it('lets the extension decide only when the type says nothing', () => {
		expect(readerFor('photo.jpg', 'application/octet-stream')).toBe('image');
		expect(readerFor('main.go', '')).toBe('text');
		expect(readerFor('Makefile', 'application/octet-stream')).toBe('text');
		// A zip named .txt is still a zip.
		expect(readerFor('readme.txt', 'application/zip')).toBe('archive');
		expect(readerFor('mystery.bin', 'application/octet-stream')).toBe('fallback');
	});
});

describe('languageFor', () => {
	it('names the language of a file, plain text when it has none', () => {
		expect(languageFor('main.go')).toBe('go');
		expect(languageFor('App.SVELTE')).toBe('svelte');
		expect(languageFor('Makefile')).toBe('make');
		expect(languageFor('notes.txt')).toBe('text');
		expect(languageFor('.bashrc')).toBe('text');
	});
});

describe('neighbours', () => {
	const ids = ['a', 'b', 'c'];

	it('gives the file on each side', () => {
		expect(neighbours(ids, 'b')).toEqual({ previous: 'a', next: 'c' });
	});

	it('stops at the edges of the folder: no wrapping', () => {
		expect(neighbours(ids, 'a')).toEqual({ previous: null, next: 'b' });
		expect(neighbours(ids, 'c')).toEqual({ previous: 'b', next: null });
		expect(neighbours(['only'], 'only')).toEqual({ previous: null, next: null });
	});

	it('has none for a file that is not in the list', () => {
		expect(neighbours(ids, 'zzz')).toEqual({ previous: null, next: null });
	});

	it('skips folders', () => {
		const list = [{ kind: 'folder' }, { kind: 'pdf' }, { kind: 'image' }];
		expect(previewable(list)).toEqual([{ kind: 'pdf' }, { kind: 'image' }]);
	});
});

describe('the 1 MiB limit of the text reader', () => {
	const bytes = (n: number) => new Uint8Array(n).fill(97);

	it('asks for the first MiB with a Range', () => {
		expect(MAX_TEXT_BYTES).toBe(1024 * 1024);
		expect(rangeHeader(MAX_TEXT_BYTES)).toBe('bytes=0-1048575');
	});

	it('reads a short file whole', async () => {
		const read = await readLimited(new Response('hello'), MAX_TEXT_BYTES, 5);
		expect(read).toEqual({ text: 'hello', truncated: false });
	});

	it('stops at the limit when the server ignored the Range and sent everything', async () => {
		const read = await readLimited(new Response(bytes(5000)), 1000);
		expect(read.text.length).toBe(1000);
		expect(read.truncated).toBe(true);
	});

	it('knows a file is longer from its size, even when the body stops at the limit', async () => {
		const read = await readLimited(new Response(bytes(1000), { status: 206 }), 1000, 5000);
		expect(read.truncated).toBe(true);
		const exact = await readLimited(new Response(bytes(1000)), 1000, 1000);
		expect(exact.truncated).toBe(false);
	});

	it('never shows half a character at the cut', async () => {
		// "é" is two bytes: a cut after the first byte must not leave a replacement character.
		const text = 'a'.repeat(9) + 'é';
		const read = await readLimited(new Response(new TextEncoder().encode(text)), 10);
		expect(read.truncated).toBe(true);
		expect(read.text).toBe('a'.repeat(9));
	});
});

describe('zoom', () => {
	const frame = { width: 1000, height: 600 };
	const content = { width: 800, height: 600 };

	it('zooms around the pointer, which stays where it is', () => {
		const point = { x: 100, y: -50 };
		const view = zoomAt(FIT, 2, point);
		expect(view.scale).toBe(2);
		// The spot under the pointer: (point - translate) / scale is unchanged.
		expect((point.x - view.x) / view.scale).toBeCloseTo(point.x);
		expect((point.y - view.y) / view.scale).toBeCloseTo(point.y);
	});

	it('stays between the fitted size and the maximum', () => {
		expect(zoomAt({ scale: 2, x: 30, y: 30 }, 0.1, { x: 0, y: 0 })).toEqual(FIT);
		expect(zoomAt({ scale: 7, x: 0, y: 0 }, 5, { x: 0, y: 0 }).scale).toBe(MAX_SCALE);
	});

	it('keeps the picture inside the frame when it is moved', () => {
		expect(clampPan({ scale: 1, x: 400, y: 400 }, frame, content)).toEqual(FIT);
		const moved = clampPan({ scale: 2, x: 5000, y: -5000 }, frame, content);
		expect(moved.x).toBe((800 * 2 - 1000) / 2);
		expect(moved.y).toBe(-(600 * 2 - 600) / 2);
	});

	it('turns two fingers moving apart into a factor', () => {
		const a = [
			{ x: 0, y: 0 },
			{ x: 100, y: 0 }
		];
		const b = [
			{ x: 0, y: 0 },
			{ x: 200, y: 0 }
		];
		expect(pinchFactor(a, b)).toBe(2);
		expect(pinchFactor(b, a)).toBe(0.5);
		expect(wheelFactor(-100)).toBeGreaterThan(1);
		expect(wheelFactor(100)).toBeLessThan(1);
	});

	it('reads a long, mostly horizontal swipe as next or previous', () => {
		expect(swipeDirection(-120, 10)).toBe('next');
		expect(swipeDirection(120, -10)).toBe('previous');
		expect(swipeDirection(-30, 0)).toBeNull();
		expect(swipeDirection(-100, 90)).toBeNull();
	});

	it('keeps the PDF zoom and page in range', () => {
		expect(clampPdfZoom(10)).toBe(4);
		expect(clampPdfZoom(0.1)).toBe(0.5);
		expect(clampPage(0, 5, 2)).toBe(1);
		expect(clampPage(99, 5, 2)).toBe(5);
		expect(clampPage(Number.NaN, 5, 2)).toBe(2);
	});
});

describe('the viewer state', () => {
	const entry = (id: string, kind: FileEntry['kind'] = 'image'): FileEntry => ({
		id,
		spaceId: 1,
		parentId: null,
		mime: '',
		thumbnail: 'none',
		kind,
		name: id,
		bytes: 1,
		format: '',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	});

	function setup(ready = true) {
		const store = new FilesStore(
			[entry('a.png'), entry('b.png'), entry('c.png'), entry('dir', 'folder')],
			() => 'en'
		);
		const state = new ViewerState(store, () => ready);
		return { store, state };
	}

	it('walks the files of the folder in the order on screen, folders left out', () => {
		const { state } = setup();
		state.open('a.png');
		expect(state.nav).toEqual({ previous: null, next: 'b.png' });
		expect(state.step('next')).toBe(true);
		expect(state.openId).toBe('b.png');
		expect(state.step('next')).toBe(true);
		// The folder is not a stop: c.png is the last.
		expect(state.step('next')).toBe(false);
		expect(state.openId).toBe('c.png');
		expect(state.step('previous')).toBe(true);
		expect(state.index).toBe(1);
	});

	it('selects the file it shows, so the row is the one to come back to', () => {
		const { state, store } = setup();
		state.open('b.png');
		state.step('next');
		expect(store.selectedId).toBe('c.png');
	});

	it('hands over to the neighbour when the file is deleted, and closes when none is left', () => {
		const { state, store } = setup();
		state.open('b.png');
		state.follow();
		store.setEntries(store.entries.filter((e) => e.id !== 'b.png'));
		state.follow();
		expect(state.openId).toBe('c.png');
		state.follow();
		store.setEntries([entry('dir', 'folder')]);
		state.follow();
		expect(state.openId).toBeNull();
	});

	it('does not take a list that is still loading for a deleted file', () => {
		const { state, store } = setup(false);
		state.open('a.png');
		store.setEntries([]);
		state.follow();
		expect(state.openId).toBe('a.png');
	});
});

describe('the viewer against the contract', () => {
	const TYPES = readFileSync(new URL('../api/types.ts', import.meta.url), 'utf8');

	/** "GET /nodes/{id}/thumbnail?size=256|1024 thumbnailUrl": the route table of types.ts. */
	function route(name: string): string {
		const line = TYPES.split('\n').find((l) =>
			new RegExp(`^ \\*\\s{2}GET\\s+\\S+\\s+${name}\\b`).test(l)
		);
		return line!.trim().split(/\s+/)[2];
	}

	it('documents the thumbnail states and the two sizes of the contract', () => {
		expect(
			/type ThumbnailState = 'none' \| 'pending' \| 'ready' \| 'failed';/.test(TYPES)
		).toBe(true);
		expect(/type ThumbnailSize = 256 \| 1024;/.test(TYPES)).toBe(true);
	});

	it('builds the thumbnail and content links of the documented routes', () => {
		const api = createHttpApi(async () => new Response('{}'), '/api/v1');
		expect(route('thumbnailUrl')).toBe('/nodes/{id}/thumbnail?size=256|1024');
		expect(route('contentUrl')).toBe('/nodes/{id}/content');
		expect(api.thumbnailUrl('n1', 256)).toBe('/api/v1/nodes/n1/thumbnail?size=256');
		expect(api.thumbnailUrl('n1', 1024)).toBe('/api/v1/nodes/n1/thumbnail?size=1024');
		expect(api.contentUrl('n1')).toBe('/api/v1/nodes/n1/content');
		expect(api.contentUrl('a b/c')).toBe('/api/v1/nodes/a%20b%2Fc/content');
	});

	it('has the mock say which files have a thumbnail, as the server does', async () => {
		const kept = new Map<string, string>();
		const mock = createMockApi({
			storage: {
				getItem: (key) => kept.get(key) ?? null,
				setItem: (key, value) => void kept.set(key, value)
			},
			latencyMs: 0
		});
		await mock.setup(MOCK_SETUP_CODE, {
			admin: { username: 'alex', password: 'correct-horse-9' },
			audience: 'personal',
			storage: { mode: 'managed', backend: 'local', mounts: [] }
		});
		const space = (await mock.listSpaces()).spaces[0];
		const nodes = (await mock.listRoot(space.id)).children;
		for (const node of nodes) {
			expect(['none', 'pending', 'ready', 'failed']).toContain(node.thumbnail);
			if (node.isDir) expect(node.thumbnail).toBe('none');
		}
		const photos = (await mock.listFolder(nodes.find((n) => n.name === 'Photos Lisbonne')!.id))
			.children;
		const byName = (name: string) => photos.find((n) => n.name === name)!;
		expect(byName('tramway.jpg').thumbnail).toBe('ready');
		expect(byName('IMG_4821.heic').thumbnail).toBe('none');
		// And it maps to what the grid shows.
		expect(fromNode(byName('tramway.jpg')).thumbnail).toBe('ready');
		// A link for the viewer exists for a file of the tree.
		expect(mock.contentUrl(byName('tramway.jpg').id)).toMatch(/^blob:/);
	});

	it('serves demo content the readers can open', () => {
		expect(demoPdf('x.pdf').startsWith('%PDF-1.4')).toBe(true);
		expect(demoContent('a.go', 'text/x-go').type).toBe('text/plain; charset=utf-8');
		expect(demoContent('a.png', 'image/png').type).toBe('image/svg+xml');
	});
});
