import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import type { CheckFinding, CheckStatus } from '#lib/api/types.ts';
import { textKeys } from './checkup.ts';

/*
 * The safety net of the bilan: internal/checkup/emitted_test.go runs every
 * check of the Go checkup over the inputs that change what it says and
 * writes each (id, status, reason) it can emit to testdata/emitted.json (it
 * fails when that file is out of date). Here, each of them must get a text
 * in both languages, and what to do unless it is fine: none may fall back to
 * "Unknown finding ()".
 */

interface Emitted {
	id: CheckFinding['id'];
	status: CheckStatus;
	reason: string;
	backend?: string;
}

const readJson = <T>(path: string): T =>
	JSON.parse(readFileSync(new URL(path, import.meta.url), 'utf8')) as T;

const EMITTED = readJson<Emitted[]>('../../../../internal/checkup/testdata/emitted.json');
const LOCALES = {
	en: readJson<Record<string, unknown>>('../../../messages/en.json'),
	fr: readJson<Record<string, unknown>>('../../../messages/fr.json')
};

describe('every finding the Go checkup can emit has a text', () => {
	it('lists a real number of combinations', () => {
		expect(EMITTED.length).toBeGreaterThan(100);
		// The combination that once read "Unknown finding ()".
		expect(EMITTED).toContainEqual({ id: 'mount.7.data_dir', status: 'ok', reason: '' });
	});

	for (const [locale, messages] of Object.entries(LOCALES)) {
		it(`has its text and its "what to do" in ${locale}`, () => {
			const missing: string[] = [];
			for (const e of EMITTED) {
				const finding: CheckFinding = {
					id: e.id,
					status: e.status,
					...(e.reason ? { reason: e.reason } : {}),
					...(e.backend ? { params: { backend: e.backend } } : {})
				};
				const label =
					`${e.id} ${e.status} ${e.reason || '(no reason)'} ${e.backend ?? ''}`.trim();
				const key = textKeys(finding).find((candidate) => candidate in messages);
				if (key === undefined || key === 'checkup_unknown')
					missing.push(`${label}: no text`);
				else if (
					(e.status === 'problem' || e.status === 'warning') &&
					!(`${key}_todo` in messages)
				)
					missing.push(`${label}: no "what to do" (${key}_todo)`);
			}
			expect(missing).toEqual([]);
		});
	}
});
