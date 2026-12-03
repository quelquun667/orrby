import { describe, expect, it } from 'vitest';
import { HISTORY_UNQUOTED_MAX_BYTES, HISTORY_UNQUOTED_MIN_BYTES } from '#lib/api/types.ts';
import {
	bodyOf,
	bytesToGb,
	CAP_MAX_GB,
	CAP_MIN_GB,
	changed,
	draftOf,
	readSettings,
	validate,
	type SettingsDraft
} from './settings.ts';

const draft = (patch: Partial<SettingsDraft> = {}): SettingsDraft => ({
	retentionDays: '30',
	capDefault: true,
	capGb: '',
	...patch
});

describe('reading the stored settings', () => {
	it('gives the defaults while nothing was ever set', () => {
		expect(readSettings({})).toEqual({ retentionDays: 30, unquotedMaxBytes: null });
	});

	it('keeps what is stored', () => {
		expect(readSettings({ retentionDays: 90, unquotedMaxBytes: 50_000_000_000 })).toEqual({
			retentionDays: 90,
			unquotedMaxBytes: 50_000_000_000
		});
	});

	it('replaces a value that is out of bounds or of another type by its default', () => {
		expect(readSettings({ retentionDays: 0, unquotedMaxBytes: 5 })).toEqual({
			retentionDays: 30,
			unquotedMaxBytes: null
		});
		expect(readSettings({ retentionDays: '7', unquotedMaxBytes: '1e10' })).toEqual({
			retentionDays: 30,
			unquotedMaxBytes: null
		});
		expect(readSettings({ retentionDays: 366 }).retentionDays).toBe(30);
		expect(readSettings({ retentionDays: 1.5 }).retentionDays).toBe(30);
	});
});

describe('gigabytes are decimal', () => {
	it('converts both ways', () => {
		expect(CAP_MIN_GB).toBe(1);
		expect(CAP_MAX_GB).toBe(1_000_000);
		expect(bytesToGb(50_000_000_000)).toBe('50');
		expect(bytesToGb(1_500_000_000)).toBe('1.5');
		expect(bodyOf(draft({ capDefault: false, capGb: '50' })).unquotedMaxBytes).toBe(
			50_000_000_000
		);
		expect(bodyOf(draft({ capDefault: false, capGb: '1,5' })).unquotedMaxBytes).toBe(
			1_500_000_000
		);
	});

	it('draws the draft of the settings, the box ticked without a cap', () => {
		expect(draftOf({ retentionDays: 30, unquotedMaxBytes: null })).toEqual(draft());
		expect(draftOf({ retentionDays: 7, unquotedMaxBytes: 2_000_000_000 })).toEqual({
			retentionDays: '7',
			capDefault: false,
			capGb: '2'
		});
	});
});

describe('the checks, with the bounds of the server', () => {
	it('accepts the bounds and what lies between', () => {
		expect(validate(draft({ retentionDays: '1' }))).toEqual({});
		expect(validate(draft({ retentionDays: '365' }))).toEqual({});
		expect(validate(draft({ capDefault: false, capGb: '1' }))).toEqual({});
		expect(validate(draft({ capDefault: false, capGb: '1000000' }))).toEqual({});
		expect(HISTORY_UNQUOTED_MIN_BYTES).toBe(CAP_MIN_GB * 1e9);
		expect(HISTORY_UNQUOTED_MAX_BYTES).toBe(CAP_MAX_GB * 1e9);
	});

	it('refuses a duration out of 1 to 365 or not a whole number', () => {
		for (const bad of ['0', '366', '', ' ', '-3', '1.5', 'abc', '3 jours']) {
			expect(validate(draft({ retentionDays: bad })), bad).toEqual({
				retentionDays: 'addon_history_settings_retention_range'
			});
		}
	});

	it('refuses a cap out of 1 to 1 000 000 GB or not a number, only when it is set', () => {
		for (const bad of ['0', '0.5', '1000001', '', 'x', '-1']) {
			expect(validate(draft({ capDefault: false, capGb: bad })), bad).toEqual({
				unquotedMaxBytes: 'addon_history_settings_cap_range'
			});
		}
		// With the default box ticked, what is typed is ignored.
		expect(validate(draft({ capDefault: true, capGb: 'x' }))).toEqual({});
	});

	it('reports both fields at once', () => {
		expect(validate(draft({ retentionDays: '0', capDefault: false, capGb: '' }))).toEqual({
			retentionDays: 'addon_history_settings_retention_range',
			unquotedMaxBytes: 'addon_history_settings_cap_range'
		});
	});
});

describe('the body of the PUT', () => {
	it('is the whole object, the cap null for the default', () => {
		expect(bodyOf(draft())).toEqual({ retentionDays: 30, unquotedMaxBytes: null });
		expect(bodyOf(draft({ retentionDays: ' 90 ', capDefault: false, capGb: '120' }))).toEqual({
			retentionDays: 90,
			unquotedMaxBytes: 120_000_000_000
		});
	});
});

describe('what changed', () => {
	const saved = { retentionDays: 30, unquotedMaxBytes: null };

	it('is nothing for the draft of the saved settings', () => {
		expect(changed(draftOf(saved), saved)).toBe(false);
		// A cap typed behind the ticked box is not a change.
		expect(changed(draft({ capGb: '12' }), saved)).toBe(false);
	});

	it('sees each field', () => {
		expect(changed(draft({ retentionDays: '31' }), saved)).toBe(true);
		expect(changed(draft({ capDefault: false, capGb: '10' }), saved)).toBe(true);
		const withCap = { retentionDays: 30, unquotedMaxBytes: 10_000_000_000 };
		expect(changed(draftOf(withCap), withCap)).toBe(false);
		expect(changed(draft({ capDefault: false, capGb: '11' }), withCap)).toBe(true);
		expect(changed(draft(), withCap)).toBe(true);
	});
});
