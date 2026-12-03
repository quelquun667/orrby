import { describe, expect, it } from 'vitest';
import { countSettingChanges, settingsPatch } from './settings-pending.ts';

describe('settings pending', () => {
	const off = { homeDiskForQuotaUsers: false };
	const on = { homeDiskForQuotaUsers: true };

	it('counts nothing while the switches are as saved', () => {
		expect(countSettingChanges(off, off)).toBe(0);
		expect(countSettingChanges(on, on)).toBe(0);
		expect(settingsPatch(off, off)).toEqual({});
	});

	it('counts a flipped switch as one change and sends only that field', () => {
		expect(countSettingChanges(off, on)).toBe(1);
		expect(settingsPatch(off, on)).toEqual({ homeDiskForQuotaUsers: true });
		expect(settingsPatch(on, off)).toEqual({ homeDiskForQuotaUsers: false });
	});

	it('flipping a switch back leaves nothing pending', () => {
		expect(countSettingChanges(off, { ...off })).toBe(0);
	});

	it('counts nothing before the settings are loaded', () => {
		expect(countSettingChanges(null, on)).toBe(0);
	});
});
