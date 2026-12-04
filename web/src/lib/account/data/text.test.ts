import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import {
	addonLine,
	archiveErrorText,
	archiveReasonText,
	countsText,
	exportErrorText,
	fileErrorText,
	filesLine,
	filesState,
	importTaskErrorText,
	lostText,
	skipReasonText,
	unitText,
	whyText
} from './text.ts';
import { readReport } from './rules.ts';

/*
 * The sentence of each refusal and of each part of a summary, and a check
 * against the Go files: a code or a word the server writes without words
 * here fails this test.
 */
const read = (path: string) =>
	readFileSync(new URL(`../../../../../${path}`, import.meta.url), 'utf8');
const IMPORT = read('internal/api/account_import.go');
const EXPORT = read('internal/api/account_export.go');
const DATAPORT = read('internal/addon/dataport/dataport.go');

const generic = () => m.my_data_err_generic();
/** The message `my_data_<prefix>_<word>`: the word has its own sentence (it may read the same in English). */
const words = m as unknown as Record<string, (() => string) | undefined>;
const own = (prefix: string, word: string) => words[`my_data_${prefix}_${word}`]?.();

describe('the sentences of a refusal', () => {
	it('says every code of POST /account/export, and the 503 as a plain message', () => {
		expect(exportErrorText({ code: 'busy' })).toBe(m.my_data_err_busy());
		for (const code of [
			'passphrase_too_short',
			'passphrase_invalid',
			'export_running',
			'export_disabled',
			'zip_too_large'
		]) {
			expect(exportErrorText({ code }), code).not.toBe(generic());
		}
		expect(exportErrorText({ code: 'internal' })).toBe(generic());
	});

	it('says every code the server writes for POST /account/export', () => {
		const codes = [...EXPORT.matchAll(/code: "(\w+)"/g)].map((match) => match[1]);
		expect(codes).toContain('passphrase_too_short');
		for (const code of codes) expect(exportErrorText({ code }), code).not.toBe(generic());
		const written = [...EXPORT.matchAll(/StatusServiceUnavailable, "(\w+)"/g)].map((x) => x[1]);
		expect(written).toEqual(['busy', 'busy']);
	});

	it('says every code and reason the server writes for POST /account/import', () => {
		const codes = [...IMPORT.matchAll(/code: "(\w+)"/g)].map((match) => match[1]);
		expect(codes.length).toBeGreaterThanOrEqual(3);
		for (const code of codes) {
			if (code === 'import_over_quota' || code === 'import_invalid') continue;
			expect(archiveErrorText({ code }), code).not.toBe(generic());
		}
		const reasons = [...IMPORT.matchAll(/importInvalid\{Reason: "(\w+)"\}/g)].map((x) => x[1]);
		expect(reasons).toContain('encryption');
		const doc = /Valeurs de `reason`[^\n]*/.exec(IMPORT)?.[0];
		for (const reason of [
			...reasons,
			'not_zip',
			'too_many_entries',
			'too_large',
			'compression',
			'no_manifest',
			'manifest',
			'format',
			'encrypted_unsupported'
		]) {
			expect(archiveReasonText(reason), `${reason} ${doc ?? ''}`).not.toBe('');
		}
		expect(archiveReasonText('something_new')).toBe('');
	});

	it('gives the numbers of an archive that does not fit, or has no room', () => {
		const text = archiveErrorText({
			code: 'import_over_quota',
			details: { need: 5 * 1024 ** 3, used: 8 * 1024 ** 3, limit: 10 * 1024 ** 3 }
		});
		expect(text.replace(/\u00a0|\u202f/g, ' ')).toMatch(/5.*Go|5.*GB/);
		expect(text.replace(/\u00a0|\u202f/g, ' ')).toMatch(/2.*Go|2.*GB/);
		expect(archiveErrorText({ code: 'no_room', details: { need: 1024 ** 3 } })).toMatch(/1/);
	});

	it('says the refusals of a component, with the numbers of import_over_limit', () => {
		for (const code of [
			'import_invalid',
			'import_too_large',
			'import_running',
			'addon_in_error'
		]) {
			expect(fileErrorText('notes', { code }), code).not.toBe(generic());
		}
		const text = fileErrorText('calendar', {
			code: 'import_over_limit',
			details: { unit: 'events', existing: 9990, adding: 20, limit: 10000 }
		});
		expect(text).toContain(m.my_data_unit_events());
		for (const n of ['9990', '20', '10000'])
			expect(text.replace(/\u00a0|\u202f/g, '')).toContain(n);
		expect(fileErrorText('notes', { code: 'whatever' })).toBe(generic());
	});

	it('names the units, the skip reasons and the lost details the server writes', () => {
		const units = {
			notes: m.my_data_unit_notes(),
			bytes: m.my_data_unit_bytes(),
			events: m.my_data_unit_events(),
			reminders: m.my_data_unit_reminders(),
			notebooks: m.my_data_unit_notebooks(),
			tags: m.my_data_unit_tags()
		};
		for (const [unit, text] of Object.entries(units)) expect(unitText(unit), unit).toBe(text);
		expect(unitText('new_unit')).toBe('new_unit');
		const goConst = (name: string) =>
			new RegExp(`${name}\\s*=\\s*"(\\w+)"`).exec(DATAPORT)?.[1];
		for (const name of ['TooLarge', 'Invalid', 'Empty', 'Duplicate']) {
			const word = goConst(name)!;
			expect(own('skip', word), word).toBeDefined();
			expect(skipReasonText(word), word).toBe(own('skip', word));
		}
		for (const name of [
			'LostAlarm',
			'LostAttendees',
			'LostRepeat',
			'LostTimezone',
			'LostAttachment',
			'LostPriority',
			'LostSubtasks',
			'LostList'
		]) {
			const word = goConst(name)!;
			expect(own('lost', word), word).toBeDefined();
			expect(lostText(word), word).toBe(own('lost', word));
		}
		expect(lostText('nested_folder')).toBe(own('lost', 'nested_folder'));
		expect(skipReasonText('not_markdown')).toBe(own('skip', 'not_markdown'));
		for (const word of [
			'unsafe_name',
			'invalid_name',
			'too_deep',
			'name_taken',
			'type_refused',
			'failed'
		]) {
			expect(own('skip', word), word).toBeDefined();
			expect(skipReasonText(word), word).toBe(own('skip', word));
		}
	});
});

describe('the summary of an import in words', () => {
	it('counts what was added, already there, updated and skipped, and says when there is nothing', () => {
		const text = countsText({ added: 42, unchanged: 3, updated: 1, skipped: 2 });
		expect(text).toBe(
			[
				m.my_data_n_added({ n: 42 }),
				m.my_data_n_unchanged({ n: 3 }),
				m.my_data_n_updated({ n: 1 }),
				m.my_data_n_skipped({ n: 2 })
			].join(', ')
		);
		expect(countsText({ added: 0, unchanged: 0, updated: 0, skipped: 0 })).toBe(
			m.my_data_report_nothing()
		);
	});

	it('says each state of a component and each reason it stopped', () => {
		const report = readReport({
			files: { state: 'partial', reason: 'over_quota', added: 1, trashed: 4, replaced: 2 },
			addons: [
				{ id: 'notes', state: 'imported', added: 4 },
				{
					id: 'calendar',
					state: 'error',
					reason: 'import_over_limit',
					error: {
						code: 'import_over_limit',
						unit: 'events',
						existing: 1,
						adding: 2,
						limit: 3
					}
				},
				{ id: 'reminders', state: 'not_added' },
				{ id: 'x', state: 'not_in_archive' },
				{ id: 'y', state: 'not_done', reason: 'interrupted' },
				{ id: 'z', state: 'error', reason: 'http_502' }
			]
		})!;
		expect(filesState(report.files)).toContain(m.my_data_why_over_quota());
		expect(filesLine(report.files)).toContain(m.my_data_n_trashed({ n: 4 }));
		expect(filesLine(report.files)).toContain(m.my_data_n_replaced({ n: 2 }));
		const lines = report.addons.map(addonLine);
		expect(lines[0]).toBe(m.my_data_n_added({ n: 4 }));
		expect(lines[1]).toContain(m.my_data_unit_events());
		expect(lines[2]).toBe(m.my_data_addon_state_not_added());
		expect(lines[3]).toBe(m.my_data_addon_state_not_in_archive());
		expect(lines[4]).toContain(m.my_data_why_interrupted());
		expect(lines[5]).toContain('502');
	});

	it('says every reason the files part and a component can stop for', () => {
		for (const reason of [
			'over_quota',
			'no_room',
			'cancelled',
			'interrupted',
			'access_lost',
			'failed',
			'addon_in_error',
			'import_over_limit',
			'import_invalid',
			'import_too_large',
			'import_running',
			'too_large'
		]) {
			expect(whyText(reason), reason).not.toBe(m.my_data_why_unknown());
		}
		expect(whyText('http_503')).toContain('503');
		expect(whyText('brand_new')).toBe(m.my_data_why_unknown());
	});

	it('says the failures an import task ends with, and only those', () => {
		for (const code of [
			'import_interrupted',
			'passphrase_needed',
			'archive_gone',
			'import_invalid'
		]) {
			expect(importTaskErrorText(code), code).not.toBe('');
		}
		expect(importTaskErrorText('failed')).toBe('');
		expect(importTaskErrorText(null)).toBe('');
		for (const code of ['import_interrupted', 'passphrase_needed', 'archive_gone']) {
			expect(IMPORT, code).toContain(`"${code}"`);
		}
	});
});
