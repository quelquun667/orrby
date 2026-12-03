import { describe, expect, it } from 'vitest';
import type { AddedAddon } from '#lib/api/types.ts';
import { canOfferConvert, convertReady, familyOf } from './menu.ts';

const running: AddedAddon[] = [{ id: 'convert', state: 'added', menu: [] }];
const photo = { kind: 'image', mime: 'image/jpeg' };
const png = { kind: 'image', mime: 'image/png' };
const film = { kind: 'video', mime: 'video/mp4' };
const song = { kind: 'doc', mime: 'audio/wav' };
const note = { kind: 'doc', mime: 'text/plain' };

describe('familyOf', () => {
	it('knows the pictures the server reads, and nothing else under image/', () => {
		for (const type of ['image/jpeg', 'image/png', 'image/webp', 'image/gif', 'IMAGE/PNG']) {
			expect(familyOf(type)).toBe('image');
		}
		expect(familyOf('image/svg+xml')).toBeNull();
		expect(familyOf('image/heic')).toBeNull();
	});

	it('takes any video and any sound but an MP3, which is never offered', () => {
		expect(familyOf('video/quicktime')).toBe('video');
		expect(familyOf('audio/flac; codecs=flac')).toBe('audio');
		expect(familyOf('audio/mpeg')).toBeNull();
		expect(familyOf('audio/mp3')).toBeNull();
	});

	it('knows no document', () => {
		expect(familyOf('application/pdf')).toBeNull();
		expect(familyOf('')).toBeNull();
	});
});

describe('canOfferConvert', () => {
	it('offers a picture, a video and a sound when the component runs', () => {
		expect(canOfferConvert([photo], running)).toBe(true);
		expect(canOfferConvert([film], running)).toBe(true);
		expect(canOfferConvert([song], running)).toBe(true);
	});

	it('does not offer anything without the component', () => {
		expect(canOfferConvert([photo], [])).toBe(false);
		expect(canOfferConvert([photo], [{ id: 'notes', state: 'added', menu: [] }])).toBe(false);
	});

	it('does not offer anything while the component waits for the Tools service or is in error', () => {
		for (const state of ['waiting_tools', 'error'] as const) {
			const added: AddedAddon[] = [{ id: 'convert', state, menu: [] }];
			expect(convertReady(added)).toBe(false);
			expect(canOfferConvert([photo], added)).toBe(false);
		}
	});

	it('offers a selection of one family', () => {
		expect(canOfferConvert([photo, png], running)).toBe(true);
	});

	it('does not offer a mixed selection, nor one with a file no conversion reads', () => {
		expect(canOfferConvert([photo, film], running)).toBe(false);
		expect(canOfferConvert([photo, note], running)).toBe(false);
		expect(canOfferConvert([note], running)).toBe(false);
	});

	it('does not offer a folder, nor an empty selection', () => {
		expect(canOfferConvert([{ kind: 'folder', mime: '' }], running)).toBe(false);
		expect(canOfferConvert([photo, { kind: 'folder', mime: 'image/png' }], running)).toBe(
			false
		);
		expect(canOfferConvert([], running)).toBe(false);
	});
});
