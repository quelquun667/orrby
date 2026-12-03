import { describe, expect, it } from 'vitest';
import { formatBytes } from '#lib/i18n/format.ts';
import type { User } from '#lib/api/types.ts';
import { bytesFromGb, gbFromBytes, GB, listedQuota } from './quotas.ts';

describe('quotas typed in gigabytes', () => {
	it('uses the unit of the gauges: 1024^3 bytes', () => {
		expect(GB).toBe(1024 * 1024 * 1024);
	});

	it('shows what was typed, from the input to the bytes to the gauge', () => {
		for (const typed of ['50', '1', '2,5', '0.5', '1024']) {
			const bytes = bytesFromGb(typed);
			expect(bytes).not.toBeNull();
			const shown = typed.replace(',', '.');
			expect(gbFromBytes(bytes)).toBe(shown);
		}
		expect(formatBytes(bytesFromGb('50') ?? 0, 'fr')).toMatch(/^50\s+Go$/u);
		expect(formatBytes(bytesFromGb('50') ?? 0, 'en')).toMatch(/^50\s+GB$/u);
		expect(formatBytes(bytesFromGb('2,5') ?? 0, 'en')).toMatch(/^2.5\s+GB$/u);
	});

	it('refuses what is not a size', () => {
		for (const typed of ['', '-1', 'abc', '1e3', '1.2.3']) {
			expect(bytesFromGb(typed)).toBeNull();
		}
		expect(gbFromBytes(null)).toBe('');
	});
});

describe("gigabytes in the reader's language", () => {
	it('writes the French decimal comma, and reads it back', () => {
		const bytes = Math.round(0.098 * GB);
		expect(gbFromBytes(bytes, 'fr')).toBe('0,098');
		expect(gbFromBytes(bytes, 'en')).toBe('0.098');
		expect(gbFromBytes(1500 * GB, 'fr')).toBe('1500');
		expect(bytesFromGb(gbFromBytes(bytes, 'fr'))).toBe(bytes);
	});
});

describe('the quota of a person in the Users list', () => {
	const person = (over: Partial<User>): User =>
		({ id: 2, username: 'alex', quotaBytes: null, usedBytes: 0, ...over }) as User;
	const effective = (limitBytes: number | null, source: 'own' | 'group' | 'server' | 'none') => ({
		limitBytes,
		source,
		alertPercent: 90,
		fullMode: 'block' as const,
		usedBytes: 0,
		state: 'ok' as const
	});

	it('shows the limit that applies, with where it comes from', () => {
		expect(listedQuota(person({ effectiveQuota: effective(5 * GB, 'group') }))).toEqual({
			bytes: 5 * GB,
			source: 'group'
		});
		expect(listedQuota(person({ effectiveQuota: effective(GB, 'server') }))).toEqual({
			bytes: GB,
			source: 'server'
		});
		expect(
			listedQuota(person({ quotaBytes: 2 * GB, effectiveQuota: effective(2 * GB, 'own') }))
		).toEqual({ bytes: 2 * GB, source: 'own' });
		expect(listedQuota(person({ effectiveQuota: effective(null, 'none') }))).toEqual({
			bytes: null,
			source: 'none'
		});
	});

	it("falls back on the person's own limit without an effective quota", () => {
		expect(listedQuota(person({ quotaBytes: 3 * GB }))).toEqual({
			bytes: 3 * GB,
			source: 'own'
		});
		expect(listedQuota(person({}))).toEqual({ bytes: null, source: 'none' });
	});
});
