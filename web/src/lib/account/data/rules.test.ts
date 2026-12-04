import { describe, expect, it } from 'vitest';
import {
	archiveIsProtected,
	canExportProtected,
	contentTypeOf,
	fileFitsAddon,
	importableAddons,
	isArchiveName,
	latestImportTask,
	lostDetails,
	modeChoices,
	passphraseLength,
	passphraseProblem,
	readAddonResult,
	readReport
} from './rules.ts';

describe('the passphrase, counted as the server counts it', () => {
	it('trims the spaces at both ends and counts a letter with its accent once', () => {
		expect(passphraseLength('  abc  ')).toBe(3);
		// "e" followed by a combining acute accent is one character once normalized.
		expect(passphraseLength('éé')).toBe(2);
		expect(passphraseLength('😀😀')).toBe(2);
	});

	it('is too short under 12 characters, however many spaces surround it', () => {
		expect(passphraseProblem('a'.repeat(11), '')).toBe('too_short');
		expect(passphraseProblem(`  ${'a'.repeat(11)}  `, '')).toBe('too_short');
		expect(passphraseProblem('a'.repeat(12), '')).toBeNull();
	});

	it('is too short when it is only spaces or invisible characters', () => {
		expect(passphraseProblem(' '.repeat(20), '')).toBe('too_short');
		expect(passphraseProblem('​'.repeat(20), '')).toBe('too_short');
	});

	it('refuses a control character', () => {
		expect(passphraseProblem(`${'a'.repeat(12)}\u0000`, '')).toBe('invalid');
	});

	it('waits for the confirmation, then compares it', () => {
		const good = 'une phrase assez longue';
		expect(passphraseProblem('', '')).toBeNull();
		expect(passphraseProblem(good, '')).toBeNull();
		expect(passphraseProblem(good, `${good}!`)).toBe('mismatch');
		expect(canExportProtected(good, '')).toBe(false);
		expect(canExportProtected(good, `${good}!`)).toBe(false);
		expect(canExportProtected(good, good)).toBe(true);
		expect(canExportProtected('court', 'court')).toBe(false);
	});
});

describe('the import buttons', () => {
	it('offers one button when there is nothing to merge with, two otherwise', () => {
		expect(modeChoices(false)).toBe('single');
		expect(modeChoices(true)).toEqual(['merge', 'replace']);
		// Calendar cannot tell: both choices, never a "Replace" hidden by mistake.
		expect(modeChoices(null)).toEqual(['merge', 'replace']);
	});

	it('knows an archive by its name, and a protected one by .age', () => {
		expect(isArchiveName('orrby-alex-2026-12-04.zip')).toBe(true);
		expect(isArchiveName('orrby-alex-2026-12-04.zip.age')).toBe(true);
		expect(isArchiveName('photo.png')).toBe(false);
		expect(isArchiveName('notes.age')).toBe(false);
		expect(archiveIsProtected('a.zip.age')).toBe(true);
		expect(archiveIsProtected('A.ZIP.AGE')).toBe(true);
		expect(archiveIsProtected('a.zip')).toBe(false);
	});

	it('takes the file each component reads, and sends its type', () => {
		expect(fileFitsAddon('notes', 'notes.ZIP')).toBe(true);
		expect(fileFitsAddon('notes', 'a.ics')).toBe(false);
		expect(fileFitsAddon('calendar', 'a.ics')).toBe(true);
		expect(fileFitsAddon('reminders', 'a.zip')).toBe(false);
		expect(contentTypeOf('notes')).toBe('application/zip');
		expect(contentTypeOf('calendar')).toBe('text/calendar');
	});

	it('lists only the components that are added and running, in a fixed order', () => {
		expect(
			importableAddons([
				{ id: 'reminders', state: 'added' },
				{ id: 'history', state: 'added' },
				{ id: 'calendar', state: 'error' },
				{ id: 'notes', state: 'added' }
			])
		).toEqual(['notes', 'reminders']);
		expect(importableAddons([])).toEqual([]);
	});
});

describe('the summary of an import', () => {
	it('is read whatever the server sent, never assumed whole', () => {
		expect(readReport(null)).toBeNull();
		expect(readReport({ mode: 'merge' })).toBeNull();
		const report = readReport({
			mode: 'replace',
			cancelled: true,
			files: {
				state: 'partial',
				reason: 'over_quota',
				added: 2,
				skipped: [{ name: 'a', reason: 'x' }]
			},
			addons: [
				{
					id: 'notes',
					state: 'imported',
					added: 4,
					simplified: [{ name: 'n', lost: ['alarm', 7] }]
				},
				{
					id: 'x',
					state: 'weird',
					error: { code: 'import_over_limit', unit: 'events', limit: 5 }
				}
			]
		})!;
		expect(report.mode).toBe('replace');
		expect(report.cancelled).toBe(true);
		expect(report.interrupted).toBe(false);
		expect(report.unknown).toBe(false);
		expect(report.files).toMatchObject({
			state: 'partial',
			reason: 'over_quota',
			added: 2,
			replaced: 0
		});
		expect(report.addons[0].simplified).toEqual([{ name: 'n', lost: ['alarm'] }]);
		expect(report.addons[1].state).toBe('not_done');
		expect(report.addons[1].error).toMatchObject({
			code: 'import_over_limit',
			unit: 'events',
			limit: 5
		});
	});

	it('reads the bilan of a crash: interrupted and unknown, nothing else known', () => {
		const report = readReport({
			interrupted: true,
			unknown: true,
			files: { state: 'not_done', reason: 'interrupted' }
		})!;
		expect(report.interrupted).toBe(true);
		expect(report.unknown).toBe(true);
		expect(report.files.state).toBe('not_done');
		expect(report.addons).toEqual([]);
	});

	it('reads the answer of a component', () => {
		expect(readAddonResult({ added: 42, unchanged: 3, more: 2 })).toEqual({
			added: 42,
			updated: 0,
			unchanged: 3,
			skipped: [],
			simplified: [],
			more: 2
		});
		expect(readAddonResult('nope').added).toBe(0);
	});

	it('lists each lost detail once', () => {
		expect(
			lostDetails([
				{ name: 'a', lost: ['alarm', 'attendees'] },
				{ name: 'b', lost: ['alarm'] }
			])
		).toEqual(['alarm', 'attendees']);
	});

	it('shows the newest import task of the person', () => {
		const tasks = [
			{ id: 3, kind: 'convert.image' },
			{ id: 2, kind: 'account.import' },
			{ id: 1, kind: 'account.import' }
		];
		expect(latestImportTask(tasks)?.id).toBe(2);
		expect(latestImportTask([{ id: 1, kind: 'convert.image' }])).toBeNull();
	});
});
