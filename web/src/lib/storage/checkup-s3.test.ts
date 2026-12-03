import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import type { CheckFinding } from '#lib/api/types.ts';
import { checkupText, DISK_FREE_BACKENDS, KNOWN_REASONS, textKeys } from './checkup.ts';

function load(locale: string): Record<string, unknown> {
	const url = new URL(`../../../messages/${locale}.json`, import.meta.url);
	return JSON.parse(readFileSync(url, 'utf8')) as Record<string, unknown>;
}
const LOCALES = { en: load('en'), fr: load('fr') };

const GiB = 1024 ** 3;
const diskFree = (backend: string, reason: string): CheckFinding => ({
	id: 'disk.free',
	status: reason === 'ok' ? 'ok' : reason === 'low' ? 'warning' : 'problem',
	reason,
	params: {
		backend,
		lowBytes: 8 * GiB,
		veryLowBytes: 2 * GiB,
		freeBytes: 3 * GiB,
		totalBytes: 20 * GiB,
		freePercent: 15
	}
});

describe('disk.free, by backend', () => {
	for (const [locale, messages] of Object.entries(LOCALES)) {
		describe(locale, () => {
			it('has a text for every reason and backend, and what to do unless it is ok', () => {
				for (const backend of DISK_FREE_BACKENDS) {
					for (const reason of KNOWN_REASONS['disk.free']) {
						const finding = diskFree(backend, reason);
						const key = textKeys(finding).find((candidate) => candidate in messages);
						expect(key, `${backend} ${reason}`).toBeDefined();
						expect(key, `${backend} ${reason}`).not.toBe('checkup_unknown');
						if (finding.status !== 'ok')
							expect(messages, `${key}_todo`).toHaveProperty(`${key}_todo`);
					}
				}
			});

			it('with S3, says the disk keeps the uploads whole before they go to S3', () => {
				for (const reason of ['ok', 'low', 'very_low']) {
					const key = textKeys(diskFree('s3', reason)).find(
						(candidate) => candidate in messages
					);
					expect(key, reason).toBe(`checkup_disk_free_${reason}_s3`);
					expect(String(messages[key as string]), reason).toMatch(/S3/);
				}
			});

			it('on a local disk, keeps the plain texts', () => {
				for (const reason of ['ok', 'low', 'very_low']) {
					const key = textKeys(diskFree('local', reason)).find(
						(candidate) => candidate in messages
					);
					expect(key, reason).toBe(`checkup_disk_free_${reason}`);
				}
			});
		});
	}

	it('writes the thresholds and the numbers in the sentence, never "undefined"', () => {
		for (const reason of ['ok', 'low', 'very_low']) {
			const { text, todo } = checkupText(diskFree('s3', reason));
			expect(text, reason).toMatch(/S3/);
			expect(`${text} ${todo ?? ''}`, reason).not.toMatch(/undefined|\{/);
		}
		expect(checkupText(diskFree('s3', 'low')).text).toMatch(/8/);
	});
});
