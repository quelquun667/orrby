import { readFileSync } from 'node:fs';
import { afterEach, describe, expect, it } from 'vitest';
import type { CheckFinding } from '#lib/api/types.ts';
import { overwriteGetLocale, type Locale } from '#lib/paraglide/runtime.js';
import { checkupText } from './checkup.ts';
import { setup_summary_password } from '#lib/paraglide/messages.js';

/*
 * A count in a text agrees with its noun, in both languages: "1 file and 1
 * folder indexed", not "1 files and 1 folders". The numbers reach the text as
 * numbers (checkupParams), and the text writes them itself.
 */

const indexed = (files: number, dirs: number): CheckFinding => ({
	id: 'mount.7.indexed',
	status: 'ok',
	params: { spaceId: 7, name: 'Photos', files, dirs, bytes: 1024 }
});

const inLocale = (locale: Locale) => overwriteGetLocale(() => locale);
afterEach(() => inLocale('en'));

describe('plurals in the bilan, English', () => {
	it('agrees files and folders with their numbers', () => {
		expect(checkupText(indexed(4, 1)).text).toContain('4 files and 1 folder indexed');
		expect(checkupText(indexed(1, 1)).text).toContain('1 file and 1 folder indexed');
		expect(checkupText(indexed(1, 12)).text).toContain('1 file and 12 folders indexed');
		expect(checkupText(indexed(0, 0)).text).toContain('0 files and 0 folders indexed');
		expect(checkupText(indexed(18432, 2)).text).toContain('18,432 files and 2 folders');
	});

	it('agrees the files of a scan in progress and of a scan that left items out', () => {
		const scanning = checkupText({
			id: 'mount.7.indexed',
			status: 'unchecked',
			reason: 'scanning',
			params: { name: 'Photos', files: 1 }
		});
		expect(scanning.text).toContain('1 file so far');
		const skipped = checkupText({
			id: 'mount.7.indexed',
			status: 'warning',
			reason: 'skipped',
			params: { name: 'Photos', files: 1, skipped: { hidden: 2 } }
		});
		expect(skipped.text).toContain('1 file indexed');
	});

	it('agrees the days left of a certificate, from the daysLeft the server sends', () => {
		const days = (daysLeft: number) =>
			checkupText({
				id: 'https.certificate',
				status: 'warning',
				reason: 'expires_soon',
				params: { host: 'orrby.example', daysLeft }
			}).text;
		expect(days(1)).toBe('The certificate of orrby.example expires in 1 day.');
		expect(days(10)).toBe('The certificate of orrby.example expires in 10 days.');
	});

	it('agrees the characters of the password in the summary', () => {
		expect(setup_summary_password({ count: 1 })).toBe('1 character, hidden');
		expect(setup_summary_password({ count: 14 })).toBe('14 characters, hidden');
	});
});

describe('plurals in the bilan, French', () => {
	it('agrees files and folders with their numbers (0 and 1 are singular)', () => {
		inLocale('fr');
		expect(checkupText(indexed(4, 1)).text).toContain('4 fichiers et 1 dossier indexés');
		expect(checkupText(indexed(1, 1)).text).toContain('1 fichier et 1 dossier indexés');
		expect(checkupText(indexed(0, 3)).text).toContain('0 fichier et 3 dossiers indexés');
	});

	it('agrees the days left and the characters of the password', () => {
		inLocale('fr');
		const text = checkupText({
			id: 'https.certificate',
			status: 'warning',
			reason: 'expires_soon',
			params: { host: 'orrby.example', daysLeft: 1 }
		}).text;
		expect(text).toBe('Le certificat de orrby.example expire dans 1 jour.');
		expect(setup_summary_password({ count: 1 })).toBe('1 caractère, masqué');
		expect(setup_summary_password({ count: 12 })).toBe('12 caractères, masqués');
	});
});

describe('the messages that show a count are plural in both languages', () => {
	const load = (locale: string) =>
		JSON.parse(
			readFileSync(new URL(`../../../messages/${locale}.json`, import.meta.url), 'utf8')
		) as Record<string, unknown>;
	const KEYS = [
		'checkup_mount_indexed_ok',
		'checkup_mount_indexed_scanning',
		'checkup_mount_indexed_skipped',
		'checkup_mount_watch_partial',
		'checkup_https_certificate_expires_soon',
		'setup_summary_password'
	];
	for (const locale of ['en', 'fr']) {
		it(`has a plural form of each, in ${locale}`, () => {
			const messages = load(locale);
			for (const key of KEYS) expect(Array.isArray(messages[key]), key).toBe(true);
		});
	}
});
