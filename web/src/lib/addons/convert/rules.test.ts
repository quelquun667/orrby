import { describe, expect, it } from 'vitest';
import type { ConvertOffer } from './client.ts';
import { commonOffers, formatName, parseSize, SIZE_DEFAULT, SIZE_MAX, SIZE_MIN } from './rules.ts';

const offer = (id: string, needsSize = false): ConvertOffer => ({
	id,
	family: 'image',
	ext: `.${id.split('.')[1]}`,
	resize: true,
	needsSize
});

describe('commonOffers', () => {
	it('is the list of a single file', () => {
		const list = [offer('image.jpg'), offer('image.png')];
		expect(commonOffers([list])).toEqual(list);
	});

	it('keeps what every file can be given, in the first file order', () => {
		const a = [offer('image.jpg'), offer('image.png'), offer('image.webp')];
		const b = [offer('image.webp'), offer('image.png')];
		expect(commonOffers([a, b]).map((o) => o.id)).toEqual(['image.png', 'image.webp']);
	});

	it('asks for a size when one file keeps its format', () => {
		const jpg = [offer('image.jpg', true), offer('image.png')];
		const png = [offer('image.jpg'), offer('image.png', true)];
		const out = commonOffers([jpg, png]);
		expect(out.map((o) => [o.id, o.needsSize])).toEqual([
			['image.jpg', true],
			['image.png', true]
		]);
	});

	it('is empty when a file has nothing, or when there is no file', () => {
		expect(commonOffers([[offer('image.jpg')], []])).toEqual([]);
		expect(commonOffers([])).toEqual([]);
	});
});

describe('formatName', () => {
	it('names the formats', () => {
		expect(formatName('.jpg')).toBe('JPG');
		expect(formatName('.webp')).toBe('WebP');
		expect(formatName('.mp4')).toBe('MP4');
		expect(formatName('mp3')).toBe('MP3');
	});
});

describe('parseSize', () => {
	it('accepts a whole number of pixels within the bounds', () => {
		expect(parseSize(String(SIZE_DEFAULT))).toBe(1600);
		expect(parseSize(' 800 ')).toBe(800);
		expect(parseSize(String(SIZE_MIN))).toBe(SIZE_MIN);
		expect(parseSize(String(SIZE_MAX))).toBe(SIZE_MAX);
	});

	it('refuses the rest', () => {
		for (const text of ['', 'abc', '15', '8193', '12.5', '-100', '1e3', '0x20', '100000']) {
			expect(parseSize(text), text).toBeNull();
		}
	});

	it('starts from a size inside the bounds', () => {
		expect(SIZE_DEFAULT).toBeGreaterThanOrEqual(SIZE_MIN);
		expect(SIZE_DEFAULT).toBeLessThanOrEqual(SIZE_MAX);
	});
});
