import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import {
	actionable,
	cleanName,
	expiryOf,
	fateOf,
	guessDeviceName,
	maySaveAt,
	percent,
	reconnectDelay,
	refusalOf,
	RECONNECT_MAX_MS
} from './rules.ts';

const MIN = 60_000;
const HOUR = 60 * MIN;
const now = Date.parse('2026-11-22T10:00:00Z');
const at = (ms: number) => new Date(now + ms).toISOString();

describe('the wait before reconnecting', () => {
	it('doubles from one second and stops at thirty', () => {
		expect([0, 1, 2, 3, 4, 5, 6, 40].map(reconnectDelay)).toEqual([
			1000,
			2000,
			4000,
			8000,
			16_000,
			RECONNECT_MAX_MS,
			RECONNECT_MAX_MS,
			RECONNECT_MAX_MS
		]);
	});
});

describe('the expiry of a send', () => {
	it('tells a send just made 24 hours, not 25', () => {
		expect(expiryOf(at(24 * HOUR), now)).toEqual({ kind: 'hours', hours: 24 });
		expect(expiryOf(at(24 * HOUR - 10 * MIN), now)).toEqual({ kind: 'hours', hours: 24 });
	});
	it('counts minutes under an hour, then "soon", then over', () => {
		expect(expiryOf(at(59 * MIN), now)).toEqual({ kind: 'minutes', minutes: 59 });
		expect(expiryOf(at(30_000), now)).toEqual({ kind: 'soon' });
		expect(expiryOf(at(0), now)).toEqual({ kind: 'over' });
		expect(expiryOf(at(-HOUR), now)).toEqual({ kind: 'over' });
		expect(expiryOf('not a date', now)).toEqual({ kind: 'over' });
	});
	it('never says 0 hours', () => {
		expect(expiryOf(at(HOUR), now)).toEqual({ kind: 'hours', hours: 1 });
	});
});

describe('what a send may still do', () => {
	it('lets the target act on a pending or downloaded send only', () => {
		expect(actionable({ state: 'pending' })).toBe(true);
		expect(actionable({ state: 'downloaded' })).toBe(true);
		for (const state of ['uploading', 'saved', 'declined', 'cancelled', 'expired'] as const) {
			expect(actionable({ state }), state).toBe(false);
		}
	});
	it('gives the sender the fate of a send', () => {
		expect(fateOf('uploading')).toBe('waiting');
		expect(fateOf('pending')).toBe('waiting');
		expect(fateOf('saved')).toBe('saved');
		expect(fateOf('expired')).toBe('expired');
	});
});

describe('progress, names and refusals', () => {
	it('keeps the percent between 0 and 100, and 100 for an empty file', () => {
		expect(percent(0, 10)).toBe(0);
		expect(percent(5, 10)).toBe(50);
		expect(percent(99, 10)).toBe(100);
		expect(percent(0, 0)).toBe(100);
	});
	it('guesses a name from the user agent', () => {
		expect(
			guessDeviceName('Mozilla/5.0 (iPhone; CPU iPhone OS 17_0) AppleWebKit Safari/604')
		).toBe('iPhone');
		expect(
			guessDeviceName('Mozilla/5.0 (Windows NT 10.0; Win64) Gecko/20100101 Firefox/130.0')
		).toBe('Firefox on Windows');
		expect(
			guessDeviceName('Mozilla/5.0 (Linux; Android 14) Chrome/120.0 Mobile Safari/537')
		).toBe('Chrome on Android');
		expect(guessDeviceName('Mozilla/5.0 (Windows NT 10.0) Chrome/120 Safari/537 Edg/120')).toBe(
			'Edge on Windows'
		);
		expect(guessDeviceName('')).toBe('Browser');
	});
	it('guesses the name in the language it is given', () => {
		const fr = { on: (b: string, s: string) => `${b} sur ${s}`, browser: 'Navigateur' };
		expect(guessDeviceName('Mozilla/5.0 (X11; Linux x86_64) Chrome/130 Safari/537', fr)).toBe(
			'Chrome sur Linux'
		);
		expect(guessDeviceName('Mozilla/5.0 (Windows NT 10.0) Gecko Firefox/130', fr)).toBe(
			'Firefox sur Windows'
		);
		expect(guessDeviceName('', fr)).toBe('Navigateur');
		expect(guessDeviceName('Mozilla/5.0 (iPhone) Safari/604', fr)).toBe('iPhone');
	});
	it('lets "Save here" save in a folder, and at the root of the own space only', () => {
		expect(maySaveAt({ kind: 'personal' }, 'folder-1')).toBe(true);
		expect(maySaveAt({ kind: 'shared' }, 'folder-1')).toBe(true);
		expect(maySaveAt({ kind: 'personal' }, null)).toBe(true);
		expect(maySaveAt({ kind: 'shared' }, null)).toBe(false);
		expect(maySaveAt({ kind: 'mounted' }, null)).toBe(false);
		expect(maySaveAt(null, null)).toBe(false);
	});
	it('accepts a name of 1 to 60 characters, trimmed', () => {
		expect(cleanName('  Salon  ')).toBe('Salon');
		expect(cleanName('   ')).toBeNull();
		expect(cleanName('x'.repeat(60))).not.toBeNull();
		expect(cleanName('x'.repeat(61))).toBeNull();
	});
	it('reads a refusal from its code', () => {
		expect(refusalOf(new ApiError(413, 'quota_exceeded', ''))).toBe('quota');
		expect(refusalOf(new ApiError(507, 'devices_disk_full', ''))).toBe('disk_full');
		expect(refusalOf(new ApiError(410, 'devices_send_gone', ''))).toBe('gone');
		expect(refusalOf(new ApiError(408, 'devices_upload_stalled', ''))).toBe('stalled');
		// Any other 408 (a proxy's own timeout) is not this cut.
		expect(refusalOf(new ApiError(408, 'unknown', ''))).toBe('other');
		expect(refusalOf(new ApiError(0, 'network', ''))).toBe('network');
		expect(refusalOf(new ApiError(500, 'internal', ''))).toBe('other');
		expect(refusalOf(new Error('x'))).toBe('other');
	});
});
