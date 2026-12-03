import { describe, expect, it } from 'vitest';
import { demoContent, demoTone } from '#lib/api/mock-previews.ts';
import { isSoundOnly, mediaFailure, stepForKey } from './media.ts';

describe('mediaFailure', () => {
	it('retries only a network failure', () => {
		expect(mediaFailure(2)).toBe('network');
	});

	it('offers the download for a codec the browser lacks, a decode error, or no error object', () => {
		expect(mediaFailure(4)).toBe('unsupported');
		expect(mediaFailure(3)).toBe('unsupported');
		expect(mediaFailure(1)).toBe('unsupported');
		expect(mediaFailure(0)).toBe('unsupported');
	});
});

describe('isSoundOnly', () => {
	it('is a file with no picture but a real duration', () => {
		expect(isSoundOnly(0, 6)).toBe(true);
		expect(isSoundOnly(0, Number.NaN)).toBe(false);
		expect(isSoundOnly(0, Number.POSITIVE_INFINITY)).toBe(false);
		expect(isSoundOnly(0, 0)).toBe(false);
		expect(isSoundOnly(640, 6)).toBe(false);
	});
});

describe('stepForKey', () => {
	it('gives the arrows to the neighbours, and to the player when it has the focus', () => {
		expect(stepForKey('ArrowLeft', false)).toBe('previous');
		expect(stepForKey('ArrowRight', false)).toBe('next');
		expect(stepForKey('ArrowLeft', true)).toBeNull();
		expect(stepForKey('ArrowRight', true)).toBeNull();
	});

	it('moves with Page Up and Page Down only from a player (a PDF scrolls with them)', () => {
		expect(stepForKey('PageUp', true)).toBe('previous');
		expect(stepForKey('PageDown', true)).toBe('next');
		expect(stepForKey('PageUp', false)).toBeNull();
		expect(stepForKey('PageDown', false)).toBeNull();
	});
});

describe('the demo sound of the mock API', () => {
	it('is a valid one-second WAV, served for every audio file', () => {
		const bytes = demoTone();
		const text = (at: number, n: number) => String.fromCharCode(...bytes.slice(at, at + n));
		expect(text(0, 4)).toBe('RIFF');
		expect(text(8, 4)).toBe('WAVE');
		const view = new DataView(bytes.buffer);
		expect(view.getUint32(4, true)).toBe(bytes.length - 8);
		expect(view.getUint32(40, true)).toBe(bytes.length - 44);
		expect(demoContent('song.mp3', 'audio/mpeg').type).toBe('audio/wav');
	});
});
