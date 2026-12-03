import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import type { CheckFinding, CheckStatus } from '#lib/api/types.ts';
import {
	checkupText,
	countByStatus,
	hasProblem,
	KNOWN_REASONS,
	sortBySeverity,
	summaryText,
	textKeys
} from './checkup.ts';

function load(locale: string): Record<string, unknown> {
	const url = new URL(`../../../messages/${locale}.json`, import.meta.url);
	return JSON.parse(readFileSync(url, 'utf8')) as Record<string, unknown>;
}
const LOCALES = { en: load('en'), fr: load('fr') };

const finding = (id: CheckFinding['id'], status: CheckStatus, reason?: string): CheckFinding => ({
	id,
	status,
	...(reason ? { reason } : {})
});

describe('order', () => {
	it('lists the most serious first and keeps the server order inside a level', () => {
		const sorted = sortBySeverity([
			finding('disk.size', 'ok'),
			finding('https.certificate', 'unchecked', 'plain_http'),
			finding('disk.free', 'warning', 'low'),
			finding('data.writable', 'problem', 'not_writable'),
			finding('secrets.key', 'warning', 'backup'),
			finding('s3.reach', 'problem', 'dns')
		]);
		expect(sorted.map((f) => f.id)).toEqual([
			'data.writable',
			's3.reach',
			'disk.free',
			'secrets.key',
			'https.certificate',
			'disk.size'
		]);
	});

	it('does not change the list it is given', () => {
		const list = [finding('disk.size', 'ok'), finding('disk.free', 'problem', 'very_low')];
		sortBySeverity(list);
		expect(list.map((f) => f.id)).toEqual(['disk.size', 'disk.free']);
	});

	it('counts by status and tells a problem from a warning', () => {
		const list = [finding('disk.size', 'ok'), finding('disk.free', 'warning', 'low')];
		expect(countByStatus(list)).toEqual({ ok: 1, warning: 1, problem: 0, unchecked: 0 });
		expect(hasProblem(list)).toBe(false);
		expect(hasProblem([...list, finding('s3.reach', 'problem', 'dns')])).toBe(true);
	});
});

describe('texts', () => {
	const OK_REASONS = new Set(['ok', 'saved', 'direct', 'declared']);

	for (const [locale, messages] of Object.entries(LOCALES)) {
		describe(locale, () => {
			it('has a title for every check', () => {
				for (const id of Object.keys(KNOWN_REASONS)) {
					expect(messages, id).toHaveProperty(`checkup_${id.replaceAll('.', '_')}_title`);
				}
			});

			it('has a text for every reason the server can send, and what to do unless it is ok', () => {
				for (const [id, reasons] of Object.entries(KNOWN_REASONS)) {
					for (const reason of reasons) {
						const status = OK_REASONS.has(reason) ? 'ok' : 'problem';
						const keys = textKeys(finding(id as CheckFinding['id'], status, reason));
						const key = keys.find((candidate) => candidate in messages);
						expect(key, `${id} ${reason}`).toBeDefined();
						expect(key, `${id} ${reason}`).not.toBe('checkup_unknown');
						if (status !== 'ok')
							expect(messages, `${key}_todo`).toHaveProperty(`${key}_todo`);
					}
				}
			});

			it('has a text for the generic findings', () => {
				for (const key of [
					'checkup_skipped',
					'checkup_not_implemented',
					'checkup_unknown',
					'checkup_status_ok',
					'checkup_status_warning',
					'checkup_status_problem',
					'checkup_status_unchecked'
				]) {
					expect(messages, key).toHaveProperty(key);
				}
			});
		});
	}

	it('writes the numbers in the sentence, never "undefined"', () => {
		const low = checkupText({
			id: 'disk.free',
			status: 'warning',
			reason: 'low',
			params: {
				freeBytes: 8 * 1024 ** 3,
				totalBytes: 120 * 1024 ** 3,
				freePercent: 6.7,
				path: '/data'
			}
		});
		expect(low.text).toMatch(/8/);
		expect(low.text).toMatch(/120/);
		expect(low.text).toMatch(/7/);
		expect(low.text).not.toMatch(/undefined|NaN/);
		expect(low.todo).toBeTruthy();
	});

	it('writes the clock gap in minutes and says which side is ahead', () => {
		const ahead = checkupText({
			id: 's3.clock',
			status: 'warning',
			reason: 'skewed',
			params: { skewSeconds: 150 }
		});
		const behind = checkupText({
			id: 's3.clock',
			status: 'problem',
			reason: 'skewed',
			params: { skewSeconds: -720 }
		});
		expect(ahead.text).toMatch(/3/);
		expect(behind.text).toMatch(/12/);
		expect(ahead.text).not.toBe(behind.text);
	});

	it('shows a dash when a number is missing', () => {
		const text = checkupText({
			id: 'https.certificate',
			status: 'warning',
			reason: 'expires_soon'
		});
		expect(text.text).not.toMatch(/undefined/);
	});

	it('gives no "what to do" for a plain ok', () => {
		expect(checkupText(finding('disk.free', 'ok')).todo).toBeNull();
	});

	it('shares the S3 reasons between steps and names the step', () => {
		const read = checkupText(finding('s3.read', 'problem', 'denied'));
		const write = checkupText(finding('s3.write', 'problem', 'denied'));
		expect(read.text).not.toBe(write.text);
	});

	it('does not break on a reason it does not know', () => {
		const odd = checkupText(finding('disk.free', 'problem', 'from_the_future'));
		expect(odd.text).toMatch(/from_the_future/);
		expect(odd.todo).toBeTruthy();
	});

	it('says a skipped step was not checked', () => {
		const skipped = checkupText(finding('s3.write', 'unchecked', 'skipped'));
		expect(skipped.todo).toBeTruthy();
	});

	it('sums up the whole report in one sentence', () => {
		const text = (list: CheckFinding[]) => summaryText(list);
		expect(text([finding('disk.size', 'ok')])).not.toBe(
			text([finding('disk.size', 'ok'), finding('disk.free', 'warning', 'low')])
		);
		expect(
			text([finding('disk.free', 'problem', 'very_low'), finding('disk.size', 'ok')])
		).toMatch(/1/);
	});
});
